package claude

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	foragerclaude "github.com/qoryai/forager/session/runtimes/claude"
)

// envAPIKey is the variable Claude Code reads an API key from.
const envAPIKey = "ANTHROPIC_API_KEY"

// PrepareHome writes .claude.json into home with the approval of Forager's stand-in as
// Claude Code's API key, when getenv sets ANTHROPIC_API_KEY to a stand-in, and does
// nothing otherwise. The stand-in of a model key has the key's name in it, and every
// stand-in ends in [foragerclaude.ApprovedKey], the part of a key Claude Code keeps as
// its approval. The file gets that constant, never a part of the variable's value.
// Forager writes the same approval for an interactive walled run, but before qory run
// agent-env makes the home, so that write finds no folder; without the approval, Claude
// Code asks the person to approve the stand-in. A file already at the path is an error
// that is [fs.ErrExist]. Any other failure leaves no file, as Forager's script does, and
// Claude Code then asks for the approval.
func (claude) PrepareHome(home string, getenv func(string) string) error {
	if !strings.HasSuffix(getenv(envAPIKey), foragerclaude.ApprovedKey()) {
		return nil
	}
	data := `{"customApiKeyResponses":{"approved":["` + foragerclaude.ApprovedKey() + `"],"rejected":[]}}`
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
