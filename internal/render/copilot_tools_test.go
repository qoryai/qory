package render_test

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/qoryai/qory/internal/compose"
	"github.com/qoryai/qory/internal/config"
	"github.com/qoryai/qory/internal/render"
	"github.com/qoryai/qory/internal/stack"
)

// buildExplorer copies the tiers-three-agents fixture with the agent explorer's file
// written as text, composes it for runtime and builds it into a new home, which it
// returns.
func buildExplorer(t *testing.T, runtime, text string) string {
	t.Helper()
	hermetic(t)
	src, err := filepath.Abs("../../contracts/harness/v1/fixtures/tiers-three-agents")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := os.CopyFS(dir, os.DirFS(src)); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "modules", "example", "agents", "explorer.md"), []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	p, err := config.Compose(filepath.Join(dir, "qory.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	p.Target.Runtimes = stack.Runtimes{runtime}
	res, err := compose.ComposeWith(p, compose.Options{Tiers: threeTiers})
	if err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(t.TempDir(), ".qory", "harness")
	if err := render.Build(res, home, lookup(t, runtime)); err != nil {
		t.Fatal(err)
	}
	return home
}

// frontOf is the frontmatter of the agent file at path, as YAML decodes it.
func frontOf(t *testing.T, path string) map[string]any {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	m := claudeFront.FindStringSubmatch(string(data))
	var front map[string]any
	if m == nil || yaml.Unmarshal([]byte(m[1]), &front) != nil {
		t.Fatalf("%s has no frontmatter:\n%s", path, data)
	}
	return front
}

// noTools stands for an agent file with no tools key.
const noTools = "no tools key"

// TestCopilotAgentThatWritesNoFileGetsNoEditTool builds an explorer for copilot with
// each form of tools and writes, and checks the tools of both agent files: an agent with
// writes: [] loses every tool that Copilot CLI maps to its edit tools, in any case, keeps
// the others in their order and form, and gets an empty list when none is left. A tools
// key that is missing, null or *, a string with no edit tool, and the tools of an agent
// with no writes key or one that lists a folder stay as written. writes reaches neither
// file.
func TestCopilotAgentThatWritesNoFileGetsNoEditTool(t *testing.T) {
	for name, c := range map[string]struct {
		front string
		want  any
	}{
		"a string":            {"tools: Read, Grep, Glob, Skill, Write\nwrites: []\n", "Read, Grep, Glob, Skill"},
		"a list":              {"tools:\n  - Read\n  - Write\n  - Grep\nwrites: []\n", []any{"Read", "Grep"}},
		"Edit":                {"tools: Edit, Read, MultiEdit\nwrites: []\n", "Read"},
		"only edit tools":     {"tools: Write, Edit, MultiEdit, NotebookEdit, edit\nwrites: []\n", []any{}},
		"only edit, a list":   {"tools: [Write, edit]\nwrites: []\n", []any{}},
		"a rule kept":         {"tools: Read, Write(src/**)\nwrites: []\n", "Read, Write(src/**)"},
		"a number kept":       {"tools: [Read, 3, Write]\nwrites: []\n", []any{"Read", 3}},
		"odd spacing":         {"tools: \"Read ,Grep,  Glob\"\nwrites: []\n", "Read ,Grep,  Glob"},
		"any case":            {"tools: Read, write, EDIT\nwrites: []\n", "Read"},
		"the Copilot names":   {"tools: [create, Read, apply_patch, str_replace_editor]\nwrites: []\n", []any{"Read"}},
		"no tools":            {"writes: []\n", noTools},
		"null tools":          {"tools:\nwrites: []\n", nil},
		"all tools":           {"tools: \"*\"\nwrites: []\n", "*"},
		"no writes":           {"tools: Read, Grep, Write\n", "Read, Grep, Write"},
		"writes a folder":     {"tools: Read, Grep, Write\nwrites: [reports]\n", "Read, Grep, Write"},
		"writes with no list": {"tools: Read, Write\nwrites:\n", "Read, Write"},
	} {
		t.Run(name, func(t *testing.T) {
			home := buildExplorer(t, "copilot", "---\nname: explorer\ndescription: Finds files.\n"+c.front+"---\n\nFind the files.\n")
			for _, rel := range []string{"copilot/agents/explorer.agent.md", "copilot/workspace/.github/agents/explorer.agent.md"} {
				front := frontOf(t, filepath.Join(home, filepath.FromSlash(rel)))
				got, ok := front["tools"]
				if !ok {
					got = noTools
				}
				if !reflect.DeepEqual(got, c.want) {
					t.Errorf("%s: tools is %#v, want %#v", rel, got, c.want)
				}
				if _, ok := front["writes"]; ok {
					t.Errorf("%s has writes", rel)
				}
			}
		})
	}
}
