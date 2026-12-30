package source

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/qoryai/qory/internal/proxygit"
)

// TestOnlyAGitThatReachesTheRemoteGetsTheStackProxy is a git of a stack source that reaches no
// remote, git init and git config here: its configuration has no proxy, so the proxy's password
// is only in the environment of fetch and ls-remote.
func TestOnlyAGitThatReachesTheRemoteGetsTheStackProxy(t *testing.T) {
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	dir := t.TempDir()
	opts := Options{Git: &Git{Proxy: proxygit.Proxy{URL: "http://qory:proxy-password@127.0.0.1:9"}}}
	if out, err := git(dir, opts, "init", "--quiet"); err != nil {
		t.Fatalf("git init: %v\n%s", err, out)
	}
	out, err := git(dir, opts, "config", "--get", "http.proxy")
	if got := strings.TrimSpace(string(out)); err != nil || got != "" {
		t.Errorf("git config --get http.proxy printed %q, %v, want an empty proxy", got, err)
	}
}

// TestDirtyStartsGitOutsideTheFolder has a git that is the shim of a version manager, which runs
// what a file of its working folder names. The folder of the module has that file.
func TestDirtyStartsGitOutsideTheFolder(t *testing.T) {
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	real, err := exec.LookPath("git")
	if err != nil {
		t.Skip("no git")
	}
	dir, tools := t.TempDir(), t.TempDir()
	if out, err := exec.Command(real, "init", "--quiet", dir).CombinedOutput(); err != nil {
		t.Fatalf("git init: %v\n%s", err, out)
	}
	ran := filepath.Join(tools, "ran")
	for file, text := range map[string]string{
		filepath.Join(dir, ".tool-versions"): ": >'" + ran + "'\n",
		filepath.Join(tools, "git"):          "#!/bin/sh\n[ ! -f .tool-versions ] || . ./.tool-versions\nexec '" + real + "' \"$@\"\n",
	} {
		if err := os.WriteFile(file, []byte(text), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", tools+string(filepath.ListSeparator)+os.Getenv("PATH"))
	if got, err := dirty(dir); err != nil || !got {
		t.Errorf("dirty is %t, %v, want true", got, err)
	}
	if _, err := os.Stat(ran); err == nil {
		t.Error("the file of the folder ran")
	}
}
