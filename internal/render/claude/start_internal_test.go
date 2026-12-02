package claude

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
		{[]string{"--model", "opus", "/workflow-x"}, "workflow-x"},
		{[]string{"--model=opus", "/workflow-x"}, "workflow-x"}, // passes before the flag tables
		{[]string{"--model", "--add-dir", "/workflow-x"}, "workflow-x"},
		{[]string{"--betas", "x", "--verbose", "/workflow-x"}, "workflow-x"},
		{[]string{"--add-dir", "a", "b", "-p", "/workflow-x"}, "workflow-x"},
		{[]string{"--resume", "id", "/workflow-x"}, "workflow-x"},
		{[]string{"-r", "id", "/workflow-x"}, "workflow-x"},
		{[]string{"--resume", "--model", "x", "/workflow-x"}, "workflow-x"},
		{[]string{"--resume", "-p", "/workflow-x"}, "workflow-x"}, // passes before the flag tables
		{[]string{"--add-dir", "a", "/workflow-x"}, ""},
		{[]string{"--add-dir", "a", "-", "/workflow-x"}, ""},
		{[]string{"--resume", "/workflow-x"}, ""},
	} {
		got, ok := claude{}.PromptAddress(c.args)
		if got != c.want || ok != (c.want != "") {
			t.Errorf("%q gives %q, %v, want %q", c.args, got, ok, c.want)
		}
	}
}

// TestHeadlessArgsFlagsAreInTheTable is each flag that HeadlessArgs passes, with its
// arity in flags, 0 for a flag with no value. A flag that HeadlessArgs passes and the test
// does not list fails, so each new flag of the start gets its arity checked.
func TestHeadlessArgsFlagsAreInTheTable(t *testing.T) {
	want := map[string]render.Arity{"--output-format": render.One, "--verbose": 0, "--add-dir": render.Many, "-p": 0}
	for _, kind := range []string{"skills", "commands"} {
		args, ok := claude{}.HeadlessArgs(kind, "workflow-x", "1", "/in")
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
