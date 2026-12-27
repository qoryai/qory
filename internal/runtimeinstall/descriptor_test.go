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

// TestTheShippedInstallBlocksGiveNpmsPackages: the install blocks of Forager's
// runtimes.json give, for Claude Code and Codex on each platform, Linux and the Mac, the
// package and version that npm signs, the program's place and the files beside it.
func TestTheShippedInstallBlocksGiveNpmsPackages(t *testing.T) {
	if got := runtimeinstall.Runtimes(); !slices.Equal(got, []string{"claude", "codex"}) {
		t.Fatalf("Runtimes() = %q", got)
	}
	for _, c := range []struct{ runtime, platform, want string }{
		{"claude", "linux/amd64", "@anthropic-ai/claude-code-linux-x64@2.1.320"},
		{"claude", "linux/arm64", "@anthropic-ai/claude-code-linux-arm64@2.1.320"},
		{"claude", "darwin/amd64", "@anthropic-ai/claude-code-darwin-x64@2.1.320"},
		{"claude", "darwin/arm64", "@anthropic-ai/claude-code-darwin-arm64@2.1.320"},
		{"codex", "linux/amd64", "@openai/codex@2.1.320-linux-x64"},
		{"codex", "linux/arm64", "@openai/codex@2.1.320-linux-arm64"},
		{"codex", "darwin/amd64", "@openai/codex@2.1.320-darwin-x64"},
		{"codex", "darwin/arm64", "@openai/codex@2.1.320-darwin-arm64"},
	} {
		if got, ok := runtimeinstall.SignedName(c.runtime, "2.1.320", c.platform); !ok || got != c.want {
			t.Errorf("%s %s: %q, %v; want %q", c.runtime, c.platform, got, ok, c.want)
		}
	}
	for _, runtime := range []string{"claude", "codex"} {
		if got := runtimeinstall.PlatformsOf(runtime); !slices.Equal(got, []string{"linux/amd64", "linux/arm64", "darwin/arm64", "darwin/amd64"}) {
			t.Errorf("%s lists the platforms %q", runtime, got)
		}
	}
	linux := []string{"codex-resources/bwrap", "codex-path/rg", "bin/codex-code-mode-host"}
	mac := []string{"codex-path/rg", "bin/codex-code-mode-host"}
	for _, c := range []struct {
		runtime, platform, program, folder string
		files                              []string
	}{
		{"claude", "linux/amd64", "package/claude", "", nil},
		{"claude", "linux/arm64", "package/claude", "", nil},
		{"claude", "darwin/amd64", "package/claude", "", nil},
		{"claude", "darwin/arm64", "package/claude", "", nil},
		{"codex", "linux/amd64", "bin/codex", "package/vendor/x86_64-unknown-linux-musl/", linux},
		{"codex", "linux/arm64", "bin/codex", "package/vendor/aarch64-unknown-linux-musl/", linux},
		{"codex", "darwin/amd64", "bin/codex", "package/vendor/x86_64-apple-darwin/", mac},
		{"codex", "darwin/arm64", "bin/codex", "package/vendor/aarch64-apple-darwin/", mac},
	} {
		program, folder, files := runtimeinstall.LayoutOf(c.runtime, c.platform)
		if program != c.program || folder != c.folder || !slices.Equal(files, c.files) {
			t.Errorf("%s %s: program %q, folder %q, files %q", c.runtime, c.platform, program, folder, files)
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
				Fetch: runtimeinstall.NpmFetch(srv.Client(), srv.URL, "linux/"+c.arch), Runtime: "otter", Folder: t.TempDir()})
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
	_, err = runtimeinstall.NpmFetch(http.DefaultClient, "https://registry.example", "linux/riscv64")(context.Background(), "otter", "")
	want := "Run otter on one of linux/arm64, linux/amd64\nnpm has no otter for linux/riscv64, the platform of this run"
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
			Fetch: runtimeinstall.NpmFetch(srv.Client(), srv.URL, "linux/arm64"), Runtime: "otter", Folder: folder})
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

// TestAPlatformWithNoBuildIsRefused fetches Claude Code and Codex for linux/riscv64, from
// npm and from the registry: each refusal lists the platforms of the runtime's install
// block, in its order.
func TestAPlatformWithNoBuildIsRefused(t *testing.T) {
	for _, runtime := range []string{"claude", "codex"} {
		for from, fetch := range map[string]runtimeinstall.Fetch{
			"npm":          runtimeinstall.NpmFetch(http.DefaultClient, "https://registry.example", "linux/riscv64"),
			"The registry": runtimeinstall.RegistryFetch(http.DefaultClient, "registry.example", "linux/riscv64", ""),
		} {
			_, err := fetch(context.Background(), runtime, "")
			want := "Run " + runtime + " on one of linux/amd64, linux/arm64, darwin/arm64, darwin/amd64\n" + from + " has no " + runtime + " for linux/riscv64, the platform of this run"
			if err == nil || err.Error() != want {
				t.Errorf("%s from %s: %v\nwant %s", runtime, from, err, want)
			}
		}
	}
}
