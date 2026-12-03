package gemini

import (
	"strings"
	"testing"

	"github.com/qoryai/qory/internal/render"
)

// TestPromptAddressReadsTheCommandAfterFlags is each form of a flag before the command:
// the values that the runtime reads for the flag are skipped and the command is read, and
// a value that the runtime reads as the command leaves no command. A row marked "passes
// before the flag tables" passes on the reader without them and pins that behaviour.
func TestPromptAddressReadsTheCommandAfterFlags(t *testing.T) {
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"-m", "x", "-p", "/workflow-x 1"}, "workflow-x"},
		{[]string{"--model", "x", "/workflow-x"}, "workflow-x"},
		{[]string{"-ym", "x", "/workflow-x"}, "workflow-x"},
		{[]string{"--prompt=/workflow-x 1"}, "workflow-x"},
		{[]string{"--session-id", "--prompt=/workflow-x"}, "workflow-x"},
		{[]string{"-i", "/workflow-x"}, "workflow-x"}, // passes before the flag tables
		{[]string{"-i=/workflow-x 1"}, "workflow-x"},
		{[]string{"--prompt-interactive=/workflow-x 1"}, "workflow-x"},
		{[]string{"-r", "id", "/workflow-x"}, "workflow-x"},
		{[]string{"--resume", "id", "/workflow-x"}, "workflow-x"},
		{[]string{"-w", "wt", "/workflow-x"}, "workflow-x"},
		{[]string{"--worktree", "wt", "/workflow-x"}, "workflow-x"},
		{[]string{"-r", "-m", "x", "/workflow-x"}, "workflow-x"},
		{[]string{"--resume", "-p", "/workflow-x"}, "workflow-x"}, // passes before the flag tables
		{[]string{"-p", "fix", "/workflow-x"}, ""},                // passes before the flag tables
	} {
		got, ok := gemini{}.PromptAddress(c.args)
		if got != c.want || ok != (c.want != "") {
			t.Errorf("%q gives %q, %v, want %q", c.args, got, ok, c.want)
		}
	}
}

// TestHeadlessArgsFlagsAreInTheTable is each flag that HeadlessArgs passes, with its
// arity in flags, 0 for a flag with no value. A flag that HeadlessArgs passes and the test
// does not list fails, so each new flag of the start gets its arity checked.
func TestHeadlessArgsFlagsAreInTheTable(t *testing.T) {
	want := map[string]render.Arity{"--output-format": render.Optional, "--include-directories": render.One, "-p": render.Prompt}
	for _, kind := range []string{"skills", "commands"} {
		args, ok := gemini{}.HeadlessArgs(kind, "workflow-x", "1", "/in")
		if !ok {
			continue
		}
		for _, a := range args {
			if !strings.HasPrefix(a, "-") {
				continue
			}
			arity, listed := want[a]
			if !listed {
				t.Errorf("%s: the test lists no arity for %s", kind, a)
			} else if flags[a] != arity {
				t.Errorf("%s: %s has the arity %d, want %d", kind, a, flags[a], arity)
			}
		}
	}
}
