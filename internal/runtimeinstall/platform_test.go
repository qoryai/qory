package runtimeinstall_test

import (
	"context"
	"errors"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/qoryai/qory/internal/runtimeinstall"
	rt "github.com/qoryai/qory/internal/runtimeinstall/runtimeinstalltest"
)

// installFor installs runtime for platform from npm into folder.
func installFor(npm *rt.Npm, runtime, platform, folder string) (runtimeinstall.Installed, error) {
	return runtimeinstall.Install(context.Background(), runtimeinstall.Options{Keys: rt.Keys(),
		Fetch: runtimeinstall.NpmFetch(http.DefaultClient, npm.URL(), platform), Runtime: runtime, Folder: folder})
}

// TestAMacGetsTheMacBuild installs Claude Code and Codex from npm for each Mac platform:
// qory reads the document and the tarball of the darwin build, and keeps the version in
// <runtime>_darwin_<arch>. Codex's Mac build has no codex-resources/bwrap, and its
// install needs none.
func TestAMacGetsTheMacBuild(t *testing.T) {
	for arch, cpu := range map[string]string{"amd64": "x64", "arm64": "arm64"} {
		for _, c := range []struct {
			runtime string
			npm     *rt.Npm
			program func(string) string
			paths   []string
		}{
			{"claude", rt.StartNpm(t), rt.Program, []string{
				"/-/package/@anthropic-ai/claude-code/dist-tags", "/@anthropic-ai/claude-code-darwin-" + cpu + "/1.2.3",
				"/@anthropic-ai/claude-code-darwin-" + cpu + "/-/claude-code-darwin-" + cpu + "-1.2.3.tgz"}},
			{"codex", rt.StartCodexNpm(t), rt.CodexProgram, []string{
				"/-/package/@openai/codex/dist-tags", "/@openai/codex/1.2.3-darwin-" + cpu,
				"/@openai/codex/-/codex-1.2.3-darwin-" + cpu + ".tgz"}},
		} {
			t.Run(c.runtime+" "+arch, func(t *testing.T) {
				c.npm.Publish("1.2.3")
				c.npm.PublishMac("1.2.3")
				folder := t.TempDir()
				got, err := installFor(c.npm, c.runtime, "darwin/"+arch, folder)
				if err != nil {
					t.Fatal(err)
				}
				defer got.Release()
				if want := filepath.Join(folder, c.runtime+"_darwin_"+arch, "1.2.3", "bin", c.runtime); got.Program() != want {
					t.Errorf("the program is %s, want %s", got.Program(), want)
				}
				if b, _ := os.ReadFile(got.Program()); string(b) != c.program("1.2.3 darwin/"+arch) {
					t.Errorf("the program is %q", b)
				}
				if p := c.npm.Paths(); !slices.Equal(p, c.paths) {
					t.Errorf("the requests: %q\nwant %q", p, c.paths)
				}
			})
		}
	}
}

// TestTwoPlatformsOfOneVersionLieSideBySide installs one version for linux/arm64 and
// darwin/arm64 into one runtimes folder, as a walled and an unwalled run on one Mac do:
// each finds its build again and reads no second tarball, and an install of a newer
// version for the Mac removes the Mac's older one alone.
func TestTwoPlatformsOfOneVersionLieSideBySide(t *testing.T) {
	npm, folder := rt.StartNpm(t), t.TempDir()
	npm.Publish("2.1.320")
	npm.PublishMac("2.1.320")
	programs := map[string]string{
		"linux/arm64":  filepath.Join(folder, "claude", "2.1.320", "bin", "claude"),
		"darwin/arm64": filepath.Join(folder, "claude_darwin_arm64", "2.1.320", "bin", "claude"),
	}
	texts := map[string]string{"linux/arm64": rt.Program("2.1.320 arm64"), "darwin/arm64": rt.Program("2.1.320 darwin/arm64")}
	for round := range 2 {
		for platform, program := range programs {
			got, err := installFor(npm, "claude", platform, folder)
			if err != nil {
				t.Fatal(err)
			}
			got.Release()
			if b, _ := os.ReadFile(got.Program()); got.Program() != program || string(b) != texts[platform] || got.Downloaded != (round == 0) {
				t.Errorf("round %d, %s: %s is %q, downloaded %v", round+1, platform, got.Program(), b, got.Downloaded)
			}
		}
	}
	npm.PublishMac("2.1.321")
	got, err := installFor(npm, "claude", "darwin/arm64", folder)
	if err != nil {
		t.Fatal(err)
	}
	defer got.Release()
	if _, err := os.Lstat(programs["darwin/arm64"]); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the Mac's older version is still there: %v", err)
	}
	if _, err := os.Lstat(programs["linux/arm64"]); err != nil {
		t.Errorf("the Linux version: %v", err)
	}
}

// TestAMacBuildThatIsNotNpmsIsRefused publishes a Mac build whose tarball is not the one
// of its checksum, and one whose signature is npm's of the Linux build: the install
// refuses each, and leaves no version's folder.
func TestAMacBuildThatIsNotNpmsIsRefused(t *testing.T) {
	good := rt.PlainTarball(t, "2.1.320 darwin/arm64")
	for name, c := range map[string]struct {
		tarball []byte
		sign    func(signed, integrity string) any
		want    string
	}{
		"a changed tarball": {rt.PlainTarball(t, "changed"), nil,
			"Check the source of claude's releases.\n  The tarball of claude 2.1.320 does not match the checksum\n  " + rt.Integrity(good)},
		"the signature of the Linux build": {good, func(_, integrity string) any {
			return rt.Signatures("@anthropic-ai/claude-code-linux-arm64@2.1.320", integrity)
		}, "Check the source of claude's releases.\n  npm's signature of claude 2.1.320 does not verify."},
	} {
		t.Run(name, func(t *testing.T) {
			npm, folder := rt.StartNpm(t), t.TempDir()
			npm.PublishBuild("darwin-arm64", "2.1.320", c.tarball, rt.Integrity(good), "")
			npm.SetLatest("2.1.320")
			npm.SignWith(c.sign)
			_, err := installFor(npm, "claude", "darwin/arm64", folder)
			if err == nil || !strings.HasPrefix(err.Error(), c.want) {
				t.Fatalf("err = %v\nwant it to start with %s", err, c.want)
			}
			if _, err := os.Lstat(filepath.Join(folder, "claude_darwin_arm64", "2.1.320")); !errors.Is(err, fs.ErrNotExist) {
				t.Errorf("the version's folder: %v", err)
			}
		})
	}
}
