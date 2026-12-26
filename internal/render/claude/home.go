package claude

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/qoryai/forager/session/runtimes"
)

// envAPIKey is the variable Claude Code reads an API key from.
const envAPIKey = "ANTHROPIC_API_KEY"

// approvedKey is the part of Forager's stand-in for a model key that Claude Code keeps
// as the key's approval: its last 20 characters, after the space around it is trimmed.
// It copies the rule of approved() in Forager's session/runtimes/claude/approve.go and
// becomes claude.ApprovedKey() once Forager exports it.
func approvedKey() string {
	s := strings.TrimSpace(runtimes.Placeholder)
	return s[len(s)-20:]
}

// PrepareHome writes .claude.json into home with the approval of Forager's stand-in as
// Claude Code's API key, when getenv sets ANTHROPIC_API_KEY to the stand-in, and does
// nothing otherwise. Forager writes the same approval for an interactive walled run, but
// before qory run agent-env makes the home, so that write finds no folder; without the
// approval, Claude Code asks the person to approve the stand-in. A file already at the
// path is an error that is [fs.ErrExist]. Any other failure leaves no file, as Forager's
// script does, and Claude Code then asks for the approval.
func (claude) PrepareHome(home string, getenv func(string) string) error {
	if getenv(envAPIKey) != runtimes.Placeholder {
		return nil
	}
	data := `{"customApiKeyResponses":{"approved":["` + approvedKey() + `"],"rejected":[]}}`
	path := filepath.Join(home, ".claude.json")
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if errors.Is(err, fs.ErrExist) {
		return err
	}
	if err != nil {
		return nil
	}
	_, err = f.WriteString(data)
	if err == nil {
		err = f.Chmod(0o600)
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		_ = os.Remove(path)
	}
	return nil
}
