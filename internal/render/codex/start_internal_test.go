package codex

import (
	"slices"
	"strings"
	"testing"

	"github.com/qoryai/qory/internal/render"
)

// TestMentionByPath is each form of a prompt: one that starts with $<name> of a skill
// mentions the skill by its path in the walled home, and a $<name> that is no skill, a
// plugin's name, a bare $, a name followed by no space and a prompt with no $ stay as
// given.
func TestMentionByPath(t *testing.T) {
	for _, c := range []struct{ prompt, want string }{
		{"$explore x", "[$explore](/var/lib/qory-codex-home/skills/explore/SKILL.md) x"},
		{"$workflow-explore", "[$workflow-explore](/var/lib/qory-codex-home/skills/workflow-explore/SKILL.md)"},
		{"$pack:review x", "$pack:review x"},
		{"$ x", "$ x"},
		{"$explore,x", "$explore,x"},
		{"$HOME is unset", "$HOME is unset"},
		{"explore x", "explore x"},
	} {
		isSkill := func(name string) bool { return name == "explore" || name == "workflow-explore" }
		if got := mentionByPath(c.prompt, isSkill); got != c.want {
			t.Errorf("mentionByPath(%q) = %q, want %q", c.prompt, got, c.want)
		}
	}
}

// TestStartDirs is each form of -C and --cd: every value before -- is returned in order,
// in the forms -C <dir>, -C<dir>, -C=<dir>, --cd <dir> and --cd=<dir>, before exec and
// after it; a value after --, an empty value and a flag with no argument after it add
// none.
func TestStartDirs(t *testing.T) {
	for _, c := range []struct {
		args, want []string
	}{
		{[]string{"exec", "-C", "a", "-Cb", "-C=c", "--cd", "d", "--cd=e", "x"}, []string{"a", "b", "c", "d", "e"}},
		{[]string{"-C", "/abs", "exec", "--cd", "../up", "x"}, []string{"/abs", "../up"}},
		{[]string{"exec", "-C=", "--cd=", "--", "-C", "after", "x"}, nil},
		{[]string{"exec", "x", "-C"}, nil},
		{[]string{"exec", "--cdx", "--add-dir", "y", "x"}, nil},
	} {
		if got := StartDirs(c.args); !slices.Equal(got, c.want) {
			t.Errorf("StartDirs(%q) = %q, want %q", c.args, got, c.want)
		}
	}
}

// TestPromptAddressReadsTheCommandAfterFlags is each form of a flag before the command:
// the values that the runtime reads for the flag are skipped and the command is read, and
// a value that the runtime reads as the command leaves no command. A row marked "passes
// before the flag tables" passes on the reader without them and pins that behaviour.
func TestPromptAddressReadsTheCommandAfterFlags(t *testing.T) {
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"-c", "k=v", "exec", "$workflow-x"}, "workflow-x"},
		{[]string{"-m", "o3", "e", "$workflow-x"}, "workflow-x"},
		{[]string{"exec", "-m", "o3", "$workflow-x"}, "workflow-x"},
		{[]string{"exec", "-mo3", "$workflow-x"}, "workflow-x"}, // passes before the flag tables
		{[]string{"--model=o3", "exec", "$workflow-x 1"}, "workflow-x"},
		{[]string{"-m", "o3", "$workflow-x"}, "workflow-x"},
		{[]string{"exec", "-i", "a.png", "--json", "$workflow-x"}, "workflow-x"},
		{[]string{"exec", "-i", "a.png", "$workflow-x"}, ""}, // passes before the flag tables
		{[]string{"--", "exec", "$workflow-x"}, ""},          // passes before the flag tables
		{[]string{"exec", "review", "$workflow-x"}, "workflow-x"},
		{[]string{"-m", "o3", "exec", "--json", "review", "$workflow-x"}, "workflow-x"},
		{[]string{"exec", "resume", "id", "$workflow-x 1"}, "workflow-x"},
		{[]string{"exec", "resume", "--last", "$workflow-x 1"}, "workflow-x"},
		{[]string{"exec", "resume", "--last", "id", "$workflow-x"}, "workflow-x"},
		{[]string{"e", "resume", "-i", "a.png", "id", "$workflow-x"}, "workflow-x"},
		{[]string{"exec", "fork", "id", "$workflow-x"}, "workflow-x"},
		{[]string{"exec", "resume", "$workflow-x"}, ""},            // passes before the flag tables
		{[]string{"exec", "resume", "id", "-", "$workflow-x"}, ""}, // passes before the flag tables
	} {
		got, ok := codex{}.PromptAddress(c.args)
		if got != c.want || ok != (c.want != "") {
			t.Errorf("%q gives %q, %v, want %q", c.args, got, ok, c.want)
		}
	}
}

// TestHeadlessArgsFlagsAreInTheTable is each flag that HeadlessArgs passes, with its
// arity in flags, 0 for a flag with no value. A flag that HeadlessArgs passes and the test
// does not list fails, so each new flag of the start gets its arity checked.
func TestHeadlessArgsFlagsAreInTheTable(t *testing.T) {
	want := map[string]render.Arity{"--json": 0, "--skip-git-repo-check": 0, "--add-dir": render.One}
	for _, kind := range []string{"skills", "commands"} {
		args, ok := codex{}.HeadlessArgs(kind, "workflow-x", "1", "/in")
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
