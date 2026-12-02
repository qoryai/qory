package source

import (
	"os"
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
