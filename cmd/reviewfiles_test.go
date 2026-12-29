package cmd_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/qoryai/qory/cmd"
)

// TestReviewFilesIsHidden is the MCP server that Codex starts in a session whose
// files qory limits: in the tree, hidden from the help, and taking folders.
func TestReviewFilesIsHidden(t *testing.T) {
	if c, _, _ := cmd.Root().Find([]string{"review-files"}); c == nil || c.Name() != "review-files" || !c.Hidden {
		t.Fatal("qory review-files is not a hidden verb")
	}
	out, err := run(t, "--help")
	if err != nil {
		t.Fatal(err)
	}
	lacks(t, out, "review-files")
	if _, err := run(t, "review-files"); err == nil || cmd.ExitCode(err) != cmd.ExitInput {
		t.Errorf("no folder: %v, want an input error", err)
	}
}

// TestReviewFilesServesTheFolders runs the server on two folders, one not there: standard output
// has the responses alone, one JSON line each.
func TestReviewFilesServesTheFolders(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("one\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	in := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}
{"jsonrpc":"2.0","method":"notifications/initialized"}
{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"read_file","arguments":{"path":"` + dir + `/README.md"}}}
{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"read_file","arguments":{"path":"` + dir + `/.env"}}}
`
	out, err := runIn(t, in, "review-files", "--exclude", ".env*", dir, "/no/folder")
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSuffix(out, "\n"), "\n")
	if len(lines) != 3 || !strings.Contains(lines[0], `"name":"qory_review"`) ||
		!strings.Contains(lines[1], `"text":"1\tone\n"`) || !strings.Contains(lines[2], "Leave this file out") {
		t.Errorf("the output is %q", out)
	}
}
