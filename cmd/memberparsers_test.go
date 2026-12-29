package cmd_test

import (
	"context"
	"errors"
	"io"
	"testing"

	"github.com/qoryai/qory/cmd"
	"github.com/qoryai/qory/internal/parserfetch"
)

// TestAMembersParsers has the inputs name the folders of the parsers in a session that writes,
// and none in one that reads or when they are not there: the workflow starts then too, the member
// reads why, and the next take tries again.
func TestAMembersParsers(t *testing.T) {
	m := newMemberProject(t)
	calls := 0
	var err error
	t.Cleanup(cmd.SetMemberParsers(func(context.Context, io.Writer) (parserfetch.Folder, error) {
		calls++
		if err != nil {
			return parserfetch.Folder{}, err
		}
		return parserfetch.Folder{Packages: "/cache/node_modules", Grammars: "/cache/grammars"}, nil
	}))
	none := map[string]any{"parsers_path": "", "code_grammars": ""}
	const without = "Otherwise a small change may need the standard track."

	m.takes(1, "build", "notes")
	m.open("claude-code")
	err = parserfetch.ErrNoNpm
	has(t, m.ready("build", "\nOutputs: notes", onBranch+"\nShow the user: Install npm before the next workflow. "+without), none)
	err = errors.New("npm failed with\nENOTFOUND")
	has(t, m.ready("build", "\nOutputs: notes", onBranch+
		"\nShow the user: Check the network and npm's settings before the next workflow: npm failed with ENOTFOUND. "+without), none)
	err = nil
	has(t, m.ready("build", "\nOutputs: notes", onBranch), map[string]any{"parsers_path": "/cache/node_modules", "code_grammars": "/cache/grammars"})
	if calls != 3 {
		t.Errorf("the parsers are fetched %d times, want 3", calls)
	}

	m.takes(2, "explore", "notes")
	has(t, m.ready("explore", "\nOutputs: notes", onBranch), none)
	if calls != 3 {
		t.Error("a workflow that reads fetches the parsers")
	}
}
