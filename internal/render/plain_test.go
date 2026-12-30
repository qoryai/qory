package render_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/qoryai/qory/internal/compose"
	"github.com/qoryai/qory/internal/config"
	"github.com/qoryai/qory/internal/render"
	"github.com/qoryai/qory/internal/stack"
)

// TestBuildPlainWritesPaths has a reference to an agent, a skill, a command and a role as the
// path of its file, and a home that the harness's scripts find, with nothing of a program's
// own.
func TestBuildPlainWritesPaths(t *testing.T) {
	res, _, home := composeFixtureNamed(t, "references-resolve", "claude")
	if err := render.BuildPlain(res, home, nil); err != nil {
		t.Fatal(err)
	}
	at := func(path string) string { return filepath.Join(home, filepath.FromSlash(path)) }
	coder, reviewer, test, ship := at("agents/rails-coder.md"), at("agents/reviewer.md"), at("skills/test/SKILL.md"), at("commands/ship.md")
	for _, path := range []string{coder, reviewer, test, ship, at("modules"), at(render.RoleNotesFile)} {
		if _, err := os.Stat(path); err != nil {
			t.Error(err)
		}
	}
	has(t, "SKILL.md", read(t, at("skills/deploy/SKILL.md")), "Dispatch "+coder+" for the code.", "Run "+test+", then dispatch "+reviewer+".")
	has(t, "checklist.md", read(t, at("skills/deploy/checklist.md")), ship+" is run once")
	has(t, "AGENTS.md", read(t, at("AGENTS.md")), "Product code goes to "+coder+"; a change is checked by "+test+".")
	for _, name := range []string{"claude", "hooks"} {
		if _, err := os.Lstat(at(name)); err == nil {
			t.Errorf("the home has %s", name)
		}
	}
}

// TestBuildPlainWritesTheModelOfTheProgram has each agent with the model of its tier, and
// with none for a program whose models qory does not know. A module's fixed model is of one
// program, so it is never written.
func TestBuildPlainWritesTheModelOfTheProgram(t *testing.T) {
	hermetic(t)
	file, err := filepath.Abs("../../contracts/harness/v1/fixtures/tiers-three-agents/qory.yaml")
	if err != nil {
		t.Fatal(err)
	}
	p, err := config.Compose(file)
	if err != nil {
		t.Fatal(err)
	}
	res, err := compose.ComposeWith(p, compose.Options{})
	if err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(t.TempDir(), "home")
	for _, c := range []struct {
		tiers             map[string]stack.Tier
		explorer, planner string
	}{
		{threeTiers, "model: example-small-model\n", "model: example-big-model\n"},
		{nil, "", ""},
	} {
		if err := render.BuildPlain(res, home, c.tiers); err != nil {
			t.Fatal(err)
		}
		for name, want := range map[string]string{
			"explorer": "---\ndescription: Finds the files a change touches.\n" + c.explorer + "name: explorer\n---\n\nFind the files the change touches.\n",
			"planner":  "---\ndescription: Plans a change.\n" + c.planner + "name: planner\n---\n\nPlan the change.\n",
			"writer":   "---\ndescription: Writes the change.\nname: writer\n---\n\nWrite the change.\n",
		} {
			if got := read(t, filepath.Join(home, "agents", name+".md")); got != want {
				t.Errorf("%s:\n%s\nwant:\n%s", name, got, want)
			}
		}
	}
}
