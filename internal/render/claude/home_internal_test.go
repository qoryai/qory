package claude

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/qoryai/forager/link"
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

// standIn is Forager's stand-in for a model key named model.
var standIn = link.KeyPlaceholder("model")

// TestPrepareHomeWritesTheApproval is a walled run of Claude Code whose API key is a
// stand-in of Forager's, with a model key's name or without one, interactive or not: the
// fresh home gets .claude.json with the approval alone, mode 0600, whatever the umask.
func TestPrepareHomeWritesTheApproval(t *testing.T) {
	for _, key := range []string{standIn, link.Placeholder} {
		home := t.TempDir()
		if err := (claude{}).PrepareHome(home, keyFor(key)); err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(home, ".claude.json")
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		const want = `{"customApiKeyResponses":{"approved":["utside-the-enclosure"],"rejected":[]}}`
		if string(data) != want {
			t.Errorf("%s: .claude.json is %s, want %s", key, data, want)
		}
		if fi, err := os.Lstat(path); err != nil || !fi.Mode().IsRegular() || fi.Mode().Perm() != 0o600 {
			t.Errorf("%s: .claude.json is %v (%v), want a file of mode 0600", key, fi, err)
		}
	}
}

// TestPrepareHomeWritesNoPartOfARealKey is a run whose API key is a real one, an unset
// one, or a stand-in with anything after it: no file is written, so none has a part of
// the key.
func TestPrepareHomeWritesNoPartOfARealKey(t *testing.T) {
	home := t.TempDir()
	for _, key := range []string{"sk-ant-api03-example-0123456789abcdefghij", "", standIn + " ", standIn + "-0123456789abcdefghij"} {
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
	if err := (claude{}).PrepareHome(home, keyFor(standIn)); !errors.Is(err, fs.ErrExist) {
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
	if err := (claude{}).PrepareHome(home, keyFor(standIn)); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(home); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the home was made: %v", err)
	}
}
