package cmd

import (
	"errors"
	"testing"

	"github.com/qoryai/qory/internal/render"
	"github.com/qoryai/qory/internal/runtimelist"
)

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
		return runtimelist.Read([]byte(`{"version":1,"runtimes":[{"name":"claude","title":"Claude"}]}`))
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
