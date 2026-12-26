package claude

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/qoryai/forager/session/runtimes"
)

// keyFor is a getenv with ANTHROPIC_API_KEY at key and no other variable.
func keyFor(key string) func(string) string {
	return func(name string) string {
		if name == envAPIKey {
			return key
		}
		return ""
	}
}

// TestTheApprovedKeyIsTheStandInsLast20 is the approval of Forager's stand-in: its last
// 20 characters once the space around it is trimmed, as approved() in Forager's
// session/runtimes/claude/approve.go has it.
func TestTheApprovedKeyIsTheStandInsLast20(t *testing.T) {
	got := approvedKey()
	if len(got) != 20 || !strings.HasSuffix(strings.TrimSpace(runtimes.Placeholder), got) {
		t.Errorf("the approved key is %q, want the last 20 characters of %q", got, runtimes.Placeholder)
	}
}

// TestPrepareHomeWritesTheApproval is a walled run of Claude Code whose API key is
// Forager's stand-in, interactive or not: the fresh home gets .claude.json with the
// approval alone, mode 0600, whatever the umask.
func TestPrepareHomeWritesTheApproval(t *testing.T) {
	home := t.TempDir()
	if err := (claude{}).PrepareHome(home, keyFor(runtimes.Placeholder)); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(home, ".claude.json")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"customApiKeyResponses":{"approved":["` + approvedKey() + `"],"rejected":[]}}`
	if string(data) != want {
		t.Errorf(".claude.json is %s, want %s", data, want)
	}
	if fi, err := os.Lstat(path); err != nil || !fi.Mode().IsRegular() || fi.Mode().Perm() != 0o600 {
		t.Errorf(".claude.json is %v (%v), want a file of mode 0600", fi, err)
	}
}

// TestPrepareHomeNeedsTheStandIn is a run whose API key is a real one, an unset one or
// the stand-in with space around it: no file is written.
func TestPrepareHomeNeedsTheStandIn(t *testing.T) {
	home := t.TempDir()
	for _, key := range []string{"real-key-example", "", " " + runtimes.Placeholder + " "} {
		if err := (claude{}).PrepareHome(home, keyFor(key)); err != nil {
			t.Errorf("%q: %v", key, err)
		}
	}
	if entries, err := os.ReadDir(home); err != nil || len(entries) != 0 {
		t.Errorf("the home has %d entries (%v)", len(entries), err)
	}
}

// TestPrepareHomeKeepsAFileThere is .claude.json in the home before the approval is
// written: the error is fs.ErrExist, and the file stays as it was.
func TestPrepareHomeKeepsAFileThere(t *testing.T) {
	home := t.TempDir()
	path := filepath.Join(home, ".claude.json")
	if err := os.WriteFile(path, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := (claude{}).PrepareHome(home, keyFor(runtimes.Placeholder)); !errors.Is(err, fs.ErrExist) {
		t.Errorf("err %v, want %v", err, fs.ErrExist)
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != "{}" {
		t.Errorf(".claude.json is %q (%v), want {}", data, err)
	}
}

// TestPrepareHomeWritesNothingWithoutAHome is a home that is not there: no file, and
// no error, as Forager's script leaves it; Claude Code then asks for the approval.
func TestPrepareHomeWritesNothingWithoutAHome(t *testing.T) {
	home := filepath.Join(t.TempDir(), "qory-agent-home")
	if err := (claude{}).PrepareHome(home, keyFor(runtimes.Placeholder)); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(home); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the home was made: %v", err)
	}
}
