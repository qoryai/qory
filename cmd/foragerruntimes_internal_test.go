package cmd

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/qoryai/qory/internal/render"
)

// TestForagerRuntimesAreReadByTheRuleOfTheContract reads runtime lists: a runtime object
// with a member qory does not read loads, and a must_understand of members qory reads
// is met. A must_understand that lists another member is an error with the runtime's
// place. A fixed member in another case, before or after the defined one, never fills
// it.
func TestForagerRuntimesAreReadByTheRuleOfTheContract(t *testing.T) {
	for _, c := range []struct {
		name, runtime, want string
	}{
		{"an unknown member", `{"name":"claude","fixed":{"A":"1"},"zz":{"x":1}}`, ""},
		{"must understand what qory reads", `{"name":"claude","fixed":{"A":"1"},"must_understand":["/name","/fixed/A"]}`, ""},
		{"a variant before", `{"FIXED":{"A":"2"},"name":"claude","fixed":{"A":"1"}}`, ""},
		{"a variant after", `{"name":"claude","fixed":{"A":"1"},"Fixed":{"A":"2"}}`, ""},
		{"must understand an unknown member", `{"name":"claude","fixed":{"A":"1"},"zz":1,"must_understand":["/zz"]}`, `runtimes.json: runtime 2: use a reader that defines "/zz"`},
		{"must understand a scheme", `{"name":"claude","fixed":{"A":"1"},"model":{"keys":[{"auth":{"scheme":"zz"}}]},"must_understand":["/model/keys/0/auth/scheme"]}`, `runtime 2: use a reader that defines "/model/keys/0/auth/scheme"`},
		{"must_understand of another shape", `{"name":"claude","fixed":{"A":"1"},"must_understand":"/name"}`, "runtime 2: set must_understand to a list of JSON Pointers"},
	} {
		list, err := readForagerList([]byte(`{"version":1,"runtimes":[{"name":"codex"},` + c.runtime + `]}`))
		switch {
		case c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want)):
			t.Errorf("%s: %v, want %q", c.name, err, c.want)
		case c.want == "" && err != nil:
			t.Errorf("%s: %v", c.name, err)
		case c.want == "" && (len(list) != 2 || list[1].Name != "claude" || !slices.Equal(fixedOf(list[1]), []string{"A=1"})):
			t.Errorf("%s: %+v", c.name, list)
		}
	}
}

// TestARuntimesTitleIsItsDescriptorsOrItsRenderers names each runtime as a person reads
// it: by the title in Forager's runtime list when the list has one for the runtime, or
// else by the renderer's title, also when the list does not read. With Forager's list,
// every runtime keeps the title it had.
func TestARuntimesTitleIsItsDescriptorsOrItsRenderers(t *testing.T) {
	lookup := func(name string) render.Runtime {
		rt, err := render.Lookup(name)
		if err != nil {
			t.Fatal(err)
		}
		return rt
	}
	for name, want := range map[string]string{
		"claude": "Claude Code", "codex": "Codex", "gemini": "Gemini CLI", "opencode": "OpenCode",
		"cursor": "Cursor", "copilot": "Copilot CLI", "amp": "Amp", "goose": "Goose",
	} {
		if got := runtimeTitle(lookup(name)); got != want {
			t.Errorf("%s: title %q, want %q", name, got, want)
		}
	}
	list := func() ([]foragerRuntime, error) {
		return readForagerList([]byte(`{"version":1,"runtimes":[{"name":"claude","title":"Claude"}]}`))
	}
	unread := func() ([]foragerRuntime, error) { return nil, errors.New("unread") }
	for _, c := range []struct {
		name string
		list func() ([]foragerRuntime, error)
		rt   string
		want string
	}{
		{"a descriptor's title", list, "claude", "Claude"},
		{"a runtime with no descriptor", list, "gemini", "Gemini CLI"},
		{"a list that does not read", unread, "claude", "Claude Code"},
	} {
		if got := runtimeTitleIn(c.list, lookup(c.rt)); got != c.want {
			t.Errorf("%s: title %q, want %q", c.name, got, c.want)
		}
	}
}

// fixedOf is the fixed variables of rt, NAME=value sorted by name.
func fixedOf(rt foragerRuntime) []string {
	var out []string
	for n, v := range rt.Fixed {
		out = append(out, n+"="+v)
	}
	slices.Sort(out)
	return out
}
