package runtimeinstall_test

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/qoryai/qory/internal/runtimeinstall"
	rt "github.com/qoryai/qory/internal/runtimeinstall/runtimeinstalltest"
)

// TestTheShippedInstallBlocksGiveTodaysPackages: the install blocks of Forager's
// runtimes.json give, for Claude Code and Codex on each platform, the package and
// version that npm signs that the table in qory gave before them, and list the
// platforms amd64 first, then arm64.
func TestTheShippedInstallBlocksGiveTodaysPackages(t *testing.T) {
	if got := runtimeinstall.Runtimes(); !slices.Equal(got, []string{"claude", "codex"}) {
		t.Fatalf("Runtimes() = %q", got)
	}
	for _, c := range []struct{ runtime, arch, want string }{
		{"claude", "amd64", "@anthropic-ai/claude-code-linux-x64@2.1.320"},
		{"claude", "arm64", "@anthropic-ai/claude-code-linux-arm64@2.1.320"},
		{"codex", "amd64", "@openai/codex@2.1.320-linux-x64"},
		{"codex", "arm64", "@openai/codex@2.1.320-linux-arm64"},
	} {
		if got, ok := runtimeinstall.SignedName(c.runtime, "2.1.320", c.arch); !ok || got != c.want {
			t.Errorf("%s %s: %q, %v; want %q", c.runtime, c.arch, got, ok, c.want)
		}
	}
	for _, runtime := range []string{"claude", "codex"} {
		if got := runtimeinstall.PlatformsOf(runtime); !slices.Equal(got, []string{"linux/amd64", "linux/arm64"}) {
			t.Errorf("%s lists the platforms %q", runtime, got)
		}
	}
	for _, c := range []struct{ runtime, arch, program, folder string }{
		{"claude", "amd64", "package/claude", ""},
		{"claude", "arm64", "package/claude", ""},
		{"codex", "amd64", "bin/codex", "package/vendor/x86_64-unknown-linux-musl/"},
		{"codex", "arm64", "bin/codex", "package/vendor/aarch64-unknown-linux-musl/"},
	} {
		program, folder, files := runtimeinstall.LayoutOf(c.runtime, c.arch)
		want := []string(nil)
		if c.runtime == "codex" {
			want = []string{"codex-resources/bwrap", "codex-path/rg", "bin/codex-code-mode-host"}
		}
		if program != c.program || folder != c.folder || !slices.Equal(files, want) {
			t.Errorf("%s %s: program %q, folder %q, files %q", c.runtime, c.arch, program, folder, files)
		}
	}
}

// otterList is a runtimes.json with one runtime that no qory code names, otter: npm
// publishes it as @example/otter, whose dist-tag stable is the newest version; its
// arm64 build is a version of @example/otter-arm64 with no suffix, listed first, and its
// amd64 build a version of @example/otter itself with the suffix -amd64. Its program is
// libexec/otter-run in the folder pkg/<arch>/, beside share/otter.dat.
const otterList = `{"version": 1, "runtimes": [{"name": "otter", "title": "Otter", "install": {
	"source": {"kind": "npm", "package": "@example/otter", "dist_tag": "stable"},
	"platforms": [
		{"os": "linux", "arch": "arm64", "package": "@example/otter-arm64", "suffix": ""},
		{"os": "linux", "arch": "amd64", "package": "@example/otter", "suffix": "-amd64"}],
	"layout": {"program": "libexec/otter-run",
		"folder": {"linux/arm64": "pkg/arm64/", "linux/amd64": "pkg/amd64/"},
		"files": ["share/otter.dat"]}}}]}`

// TestARuntimeInstallsFromItsInstallBlockAlone installs otter, a runtime known only from
// its install block in runtimes.json, from npm for each platform: the fetch reads the
// dist-tag the block names, the document of the platform's package and version, and
// its tarball, and the install keeps the platform's folder whole, with the program and
// its file runnable. The program is the block's, not bin/otter.
func TestARuntimeInstallsFromItsInstallBlockAlone(t *testing.T) {
	restore, err := runtimeinstall.SetInstalls([]byte(otterList))
	if err != nil {
		t.Fatal(err)
	}
	defer restore()
	if got := runtimeinstall.Runtimes(); !slices.Equal(got, []string{"otter"}) {
		t.Fatalf("Runtimes() = %q", got)
	}
	for _, c := range []struct{ arch, doc, docVersion, signed string }{
		{"arm64", "/@example/otter-arm64/1.4.0", "1.4.0", "@example/otter-arm64@1.4.0"},
		{"amd64", "/@example/otter/1.4.0-amd64", "1.4.0-amd64", "@example/otter@1.4.0-amd64"},
	} {
		t.Run(c.arch, func(t *testing.T) {
			tarball := rt.Tarball(t,
				rt.Entry{Name: "pkg/" + c.arch + "/libexec/otter-run", Body: "otter " + c.arch, Mode: 0o755},
				rt.Entry{Name: "pkg/" + c.arch + "/share/otter.dat", Body: "data"},
				rt.Entry{Name: "pkg/other/libexec/otter-run", Body: "not this one", Mode: 0o755})
			integrity := rt.Integrity(tarball)
			var paths []string
			var srv *httptest.Server
			srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				paths = append(paths, req.URL.Path)
				switch req.URL.Path {
				case "/-/package/@example/otter/dist-tags":
					_ = json.NewEncoder(w).Encode(map[string]string{"latest": "0.1.0", "stable": "1.4.0"})
				case c.doc:
					_ = json.NewEncoder(w).Encode(map[string]any{"version": c.docVersion, "dist": map[string]any{
						"integrity": integrity, "tarball": srv.URL + "/otter.tgz", "signatures": rt.Signatures(c.signed, integrity)}})
				case "/otter.tgz":
					_, _ = w.Write(tarball)
				default:
					http.NotFound(w, req)
				}
			}))
			defer srv.Close()
			got, err := runtimeinstall.Install(context.Background(), runtimeinstall.Options{Keys: rt.Keys(),
				Fetch: runtimeinstall.NpmFetch(srv.Client(), srv.URL, c.arch), Runtime: "otter", Folder: t.TempDir()})
			if err != nil {
				t.Fatal(err)
			}
			defer got.Release()
			if want := []string{"/-/package/@example/otter/dist-tags", c.doc, "/otter.tgz"}; !slices.Equal(paths, want) {
				t.Fatalf("the requests: %q\nwant %q", paths, want)
			}
			if got.Version != "1.4.0" || got.Program() != filepath.Join(got.Dir, "libexec", "otter-run") {
				t.Fatalf("installed %+v, program %s", got, got.Program())
			}
			for _, name := range []string{"libexec/otter-run", "share/otter.dat"} {
				info, err := os.Stat(filepath.Join(got.Dir, filepath.FromSlash(name)))
				if err != nil || info.Mode().Perm() != 0o755 {
					t.Errorf("%s: %v, %v", name, info, err)
				}
			}
			if b, _ := os.ReadFile(got.Program()); string(b) != "otter "+c.arch {
				t.Errorf("the program is %q", b)
			}
		})
	}
	_, err = runtimeinstall.NpmFetch(http.DefaultClient, "https://registry.example", "riscv64")(context.Background(), "otter", "")
	want := "Run on an arm64 or amd64 machine\nnpm has otter for linux/arm64 and linux/amd64, and this machine is riscv64"
	if err == nil || err.Error() != want {
		t.Errorf("riscv64: %v\nwant %s", err, want)
	}
}

// TestAnOlderVersionOfARuntimeWithAFolderProgramIsRemoved installs otter 1.4.0 and, once
// no run holds it, 1.5.0, both for arm64: the second install removes the folder of
// 1.4.0, whose program is libexec/otter-run, not bin/otter.
func TestAnOlderVersionOfARuntimeWithAFolderProgramIsRemoved(t *testing.T) {
	restore, err := runtimeinstall.SetInstalls([]byte(otterList))
	if err != nil {
		t.Fatal(err)
	}
	defer restore()
	stable := "1.4.0"
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		version, ok := strings.CutPrefix(req.URL.Path, "/@example/otter-arm64/")
		switch {
		case req.URL.Path == "/-/package/@example/otter/dist-tags":
			_ = json.NewEncoder(w).Encode(map[string]string{"stable": stable})
		case ok && !strings.HasSuffix(version, ".tgz"):
			tarball := otterTarball(t, version)
			integrity := rt.Integrity(tarball)
			_ = json.NewEncoder(w).Encode(map[string]any{"version": version, "dist": map[string]any{
				"integrity": integrity, "tarball": srv.URL + "/otter-" + version + ".tgz",
				"signatures": rt.Signatures("@example/otter-arm64@"+version, integrity)}})
		case strings.HasPrefix(req.URL.Path, "/otter-"):
			_, _ = w.Write(otterTarball(t, strings.TrimSuffix(strings.TrimPrefix(req.URL.Path, "/otter-"), ".tgz")))
		default:
			http.NotFound(w, req)
		}
	}))
	defer srv.Close()
	folder := t.TempDir()
	install := func() runtimeinstall.Installed {
		t.Helper()
		got, err := runtimeinstall.Install(context.Background(), runtimeinstall.Options{Keys: rt.Keys(),
			Fetch: runtimeinstall.NpmFetch(srv.Client(), srv.URL, "arm64"), Runtime: "otter", Folder: folder})
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	first := install()
	first.Release()
	stable = "1.5.0"
	second := install()
	defer second.Release()
	if _, err := os.Lstat(first.Dir); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the folder of 1.4.0 is still there: %v", err)
	}
	if _, err := os.Stat(second.Program()); err != nil {
		t.Errorf("1.5.0: %v", err)
	}
}

// otterTarball is the tarball of otter's arm64 build of version, the same bytes for the
// same version.
func otterTarball(t *testing.T, version string) []byte {
	t.Helper()
	return rt.Tarball(t,
		rt.Entry{Name: "pkg/arm64/libexec/otter-run", Body: "otter " + version, Mode: 0o755},
		rt.Entry{Name: "pkg/arm64/share/otter.dat", Body: "data"})
}

// TestAPlatformWithNoBuildIsRefusedAsBefore fetches Claude Code and Codex for riscv64,
// from npm and from the registry: each refusal names the platforms of the runtime's
// install block, amd64 first, as qory's table named them.
func TestAPlatformWithNoBuildIsRefusedAsBefore(t *testing.T) {
	for _, runtime := range []string{"claude", "codex"} {
		for from, fetch := range map[string]runtimeinstall.Fetch{
			"npm":          runtimeinstall.NpmFetch(http.DefaultClient, "https://registry.example", "riscv64"),
			"The registry": runtimeinstall.RegistryFetch(http.DefaultClient, "registry.example", "riscv64", ""),
		} {
			_, err := fetch(context.Background(), runtime, "")
			want := "Run on an amd64 or arm64 machine\n" + from + " has " + runtime + " for linux/amd64 and linux/arm64, and this machine is riscv64"
			if err == nil || err.Error() != want {
				t.Errorf("%s from %s: %v\nwant %s", runtime, from, err, want)
			}
		}
	}
}
