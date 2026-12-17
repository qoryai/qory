package compose_test

import (
	"slices"
	"testing"

	"github.com/qoryai/qory/internal/compose"
)

// TestForAgentKeepsTheSkillsTheAgentReaches cuts a harness to the agent reviewer, which
// references the bound role skills/house-style and the group role skills/checks, whose
// member lint references the skill format. The cut keeps reviewer, the bound skill, both
// members and format; it drops the agent writer, the skill deploy, the command build and
// the output style terse, and keeps the hook guard.
func TestForAgentKeepsTheSkillsTheAgentReaches(t *testing.T) {
	res := &compose.Result{
		Entries: []compose.Entry{
			{Kind: "agents", Name: "reviewer", References: []string{"agents/writer", "skills/checks", "skills/house-style"}},
			{Kind: "agents", Name: "writer", References: []string{"skills/deploy"}},
			{Kind: "commands", Name: "build"},
			{Kind: "hooks", Name: "guard"},
			{Kind: "output-styles", Name: "terse"},
			{Kind: "skills", Name: "deploy"},
			{Kind: "skills", Name: "format"},
			{Kind: "skills", Name: "lint", References: []string{"skills/format"}},
			{Kind: "skills", Name: "style"},
			{Kind: "skills", Name: "types"},
		},
		Bind:   map[string]string{"skills/house-style": "style"},
		Groups: map[string][]string{"skills/checks": {"lint", "types"}},
	}
	got := res.ForAgent("reviewer")
	var keys []string
	for _, e := range got.Entries {
		keys = append(keys, e.Kind+"/"+e.Name)
	}
	want := []string{"agents/reviewer", "hooks/guard", "skills/format", "skills/lint", "skills/style", "skills/types"}
	if !slices.Equal(keys, want) || got.Agent != "reviewer" {
		t.Errorf("the cut has %v and the agent %q, want %v and reviewer", keys, got.Agent, want)
	}
	if len(res.Entries) != 10 || res.Agent != "" {
		t.Errorf("the harness changed: %d entries and the agent %q", len(res.Entries), res.Agent)
	}
}
