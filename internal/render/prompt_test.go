package render_test

import (
	"testing"

	"github.com/qoryai/qory/internal/render"
	"github.com/qoryai/qory/internal/render/opencode"
)

// TestPromptCommandReadsTheFirstWordOfThePrompt is PromptCommand with the mark / and the
// flag --add-dir that takes one value: the name of the command at the start of the first
// argument that is no flag and no flag's value, or of the argument after --, up to the
// first white space.
func TestPromptCommandReadsTheFirstWordOfThePrompt(t *testing.T) {
	for _, c := range []struct {
		name string
		args []string
		want string
	}{
		{"no arguments", nil, ""},
		{"a command", []string{"/workflow-x"}, "workflow-x"},
		{"a space", []string{"/workflow-x 123"}, "workflow-x"},
		{"a line break", []string{"/workflow-x\n123"}, "workflow-x"},
		{"a tab", []string{"/workflow-x\t123"}, "workflow-x"},
		{"a flag before it", []string{"-p", "/workflow-x"}, "workflow-x"},
		{"the value of a value flag", []string{"--add-dir", "/in", "/workflow-x"}, "workflow-x"},
		{"after --", []string{"--", "/workflow-x"}, "workflow-x"},
		{"-- at the end", []string{"-p", "--"}, ""},
		{"a mark alone", []string{"/ 123"}, ""},
		{"a white space first", []string{" /workflow-x"}, ""},
		{"no command first", []string{"fix", "/workflow-x"}, ""},
		{"another mark", []string{"$workflow-x"}, ""},
	} {
		got, ok := render.PromptCommand(c.args, "/", render.Flags{"--add-dir": render.One})
		if got != c.want || ok != (c.want != "") {
			t.Errorf("%s: %q gives %q, %v, want %q", c.name, c.args, got, ok, c.want)
		}
	}
}

// TestPromptCommandSkipsFlagValuesByArity is PromptCommand with a flag of each arity
// before the prompt: a value in the same word takes no further word, a flag that takes
// several words also takes a command right after its values, an optional value is a word
// that is no flag, a lone - is a value, and the value of a prompt flag is the prompt, in
// each form. In a group of short flags, the first one of the table takes the value.
func TestPromptCommandSkipsFlagValuesByArity(t *testing.T) {
	flags := render.Flags{
		"--one": render.One, "-o": render.One, "--many": render.Many,
		"--optional": render.Optional, "-p": render.Prompt, "--prompt": render.Prompt,
	}
	for _, c := range []struct {
		name string
		args []string
		want string
	}{
		{"one value", []string{"--one", "x", "/workflow-x"}, "workflow-x"},
		{"one value that starts with -", []string{"--one", "-x", "/workflow-x"}, "workflow-x"},
		{"one value after =", []string{"--one=x", "/workflow-x"}, "workflow-x"},
		{"a short flag with its value", []string{"-ox", "/workflow-x"}, "workflow-x"},
		{"a short flag with = and its value", []string{"-o=x", "/workflow-x"}, "workflow-x"},
		{"many values up to a flag", []string{"--many", "a", "b", "-q", "/workflow-x"}, "workflow-x"},
		{"many values that take the command", []string{"--many", "a", "/workflow-x"}, ""},
		{"many values after =", []string{"--many=a", "/workflow-x"}, "workflow-x"},
		{"an optional value", []string{"--optional", "id", "/workflow-x"}, "workflow-x"},
		{"an optional value left out", []string{"--optional", "-q", "/workflow-x"}, "workflow-x"},
		{"an optional value that takes the command", []string{"--optional", "/workflow-x"}, ""},
		{"a prompt flag", []string{"--one", "x", "-p", "/workflow-x 1"}, "workflow-x"},
		{"a prompt flag with a prompt that starts with -", []string{"-p", "-x", "/workflow-x"}, ""},
		{"a prompt flag last", []string{"-p"}, ""},
		{"a prompt flag after =", []string{"--prompt=/workflow-x 1"}, "workflow-x"},
		{"a short prompt flag with its prompt", []string{"-p/workflow-x"}, "workflow-x"},
		{"a short prompt flag with = and its prompt", []string{"-p=/workflow-x"}, "workflow-x"},
		{"a flag with no value", []string{"--verbose", "/workflow-x"}, "workflow-x"},
		{"an optional value left out before a flag with a value", []string{"--optional", "--one", "x", "/workflow-x"}, "workflow-x"},
		{"many values with a lone -", []string{"--many", "a", "-", "/workflow-x"}, ""},
		{"a group of short flags that ends with a flag with a value", []string{"-yo", "x", "/workflow-x"}, "workflow-x"},
		{"a group of short flags with a value after the flag", []string{"-yox", "/workflow-x"}, "workflow-x"},
		{"a group of short flags that ends with a prompt flag", []string{"-yp", "/workflow-x"}, "workflow-x"},
		{"a group of short flags with a prompt after the prompt flag", []string{"-yp/workflow-x"}, "workflow-x"},
		{"a group of short flags with no flag of the table", []string{"-yz", "/workflow-x"}, "workflow-x"},
	} {
		got, ok := render.PromptCommand(c.args, "/", flags)
		if got != c.want || ok != (c.want != "") {
			t.Errorf("%s: %q gives %q, %v, want %q", c.name, c.args, got, ok, c.want)
		}
	}
}

// TestOpenCodeReadsTheValueOfCommand is OpenCode's PromptAddress: the value of --command,
// in either form, before any --, and no command for an empty or a missing value.
func TestOpenCodeReadsTheValueOfCommand(t *testing.T) {
	rt, err := render.Lookup(opencode.Runtime)
	if err != nil {
		t.Fatal(err)
	}
	reader, ok := rt.(render.PromptReader)
	if !ok {
		t.Fatal("OpenCode has no PromptReader")
	}
	for _, c := range []struct {
		name string
		args []string
		want string
	}{
		{"the headless start", []string{"run", "--format", "json", "--command", "workflow-x", "1"}, "workflow-x"},
		{"with =", []string{"run", "--command=workflow-x"}, "workflow-x"},
		{"-- before --command", []string{"run", "--", "--command", "workflow-x"}, ""},
		{"--command last", []string{"run", "--command"}, ""},
		{"an empty --command=", []string{"run", "--command="}, ""},
		{"an empty value", []string{"run", "--command", ""}, ""},
		{"no --command", []string{"run", "/workflow-x"}, ""},
	} {
		got, ok := reader.PromptAddress(c.args)
		if got != c.want || ok != (c.want != "") {
			t.Errorf("%s: %q gives %q, %v, want %q", c.name, c.args, got, ok, c.want)
		}
	}
}

// TestEachHeadlessStartReadsBack is every registered runtime with a headless start: it is
// a PromptReader, and for each kind it starts, its PromptAddress reads its HeadlessArgs of
// the entry workflow-x back as workflow-x, so a runtime added with a headless start and no
// reader, or a reader that does not match its start, fails here.
func TestEachHeadlessStartReadsBack(t *testing.T) {
	for _, name := range render.Names() {
		rt, err := render.Lookup(name)
		if err != nil {
			t.Fatal(err)
		}
		h, ok := rt.(render.Headless)
		if !ok {
			continue
		}
		reader, ok := rt.(render.PromptReader)
		if !ok {
			t.Errorf("%s has a headless start and no PromptReader", name)
			continue
		}
		for _, kind := range []string{"skills", "commands"} {
			args, ok := h.HeadlessArgs(kind, "workflow-x", "1", "/in")
			if !ok {
				continue
			}
			if got, ok := reader.PromptAddress(args); got != "workflow-x" || !ok {
				t.Errorf("%s %s: %q reads back as %q, %v, want workflow-x", name, kind, args, got, ok)
			}
		}
	}
}
