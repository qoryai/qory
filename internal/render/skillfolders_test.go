package render_test

import (
	"slices"
	"testing"

	"github.com/qoryai/qory/internal/render"
)

// TestSkillFolders pins the folder each runtime's program reads skills from, as its
// links place them in a checkout.
func TestSkillFolders(t *testing.T) {
	want := map[string][]string{
		"amp":      {".agents/skills"},
		"any":      {".agents/skills"},
		"claude":   {".claude/skills"},
		"codex":    {".agents/skills"},
		"copilot":  {".agents/skills"},
		"cursor":   {".agents/skills"},
		"gemini":   {".gemini/skills"},
		"goose":    {".agents/skills"},
		"opencode": {".agents/skills"},
	}
	for _, name := range render.Names() {
		rt, err := render.Lookup(name)
		if err != nil {
			t.Fatal(err)
		}
		w, ok := want[name]
		if !ok {
			t.Fatalf("runtime %s has no expectation here", name)
		}
		if got := render.SkillFolders(rt); !slices.Equal(got, w) {
			t.Errorf("%s: skill folders %q, want %q", name, got, w)
		}
	}
}
