package render_test

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/qoryai/qory/internal/compose"
	"github.com/qoryai/qory/internal/config"
	"github.com/qoryai/qory/internal/render"
	"github.com/qoryai/qory/internal/render/codex"
)

// extendedSkills are a checkout's qory.yaml that extends the stack in stack/ and adds
// module app. The stack's module core ships the skills review and visuals and Claude
// Code settings that allow visuals, every harness skill and a skill of another plugin;
// app ships the skill my-skill and settings that allow it and the pattern app-*.
// allowed_skills of the stack file is the line it is given, none for "".
func extendedSkills(allowed string) map[string]string {
	files := map[string]string{
		"qory.yaml":                                        "apiVersion: qory.dev/v1alpha1\nharness:\n  extends: {path: stack}\n  target:\n    runtime: claude\n  modules:\n    - name: app\n",
		"stack/qory-stack.yaml":                            "apiVersion: qory.dev/v1alpha1\nname: core\nmodules:\n  - name: core\n    source: {path: modules/core}\nextending:\n  kinds: [skills]\n  settings: [permissions.allow]\n" + allowed,
		"stack/modules/core/qory-module.yaml":              "apiVersion: qory.dev/v1alpha1\nname: core\n",
		"stack/modules/core/settings/claude/settings.json": `{"permissions": {"allow": ["Read", "Skill(harness:visuals)", "Skill(harness:*)", "Skill(other:notes)"]}}`,
		"modules/app/qory-module.yaml":                     "apiVersion: qory.dev/v1alpha1\nname: app\n",
		"modules/app/skills/my-skill/SKILL.md":             "---\nname: my-skill\ndescription: my-skill\n---\n",
		"modules/app/settings/claude/settings.json":        `{"permissions": {"allow": ["Skill(harness:my-skill)", "Skill(harness:app-*)"]}}`,
	}
	for _, name := range []string{"review", "visuals"} {
		files["stack/modules/core/skills/"+name+"/SKILL.md"] = "---\nname: " + name + "\ndescription: " + name + "\n---\n"
	}
	return files
}

// composeExtended writes files to a fresh folder and composes its qory.yaml on the stack
// it extends for the runtimes, and returns the result and a home in a fresh checkout.
func composeExtended(t *testing.T, files map[string]string, runtimes ...string) (*compose.Result, string) {
	t.Helper()
	hermetic(t)
	dir := t.TempDir()
	for name, content := range files {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	p, err := config.Compose(filepath.Join(dir, "qory.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	p.Target.Runtimes = runtimes
	merged, base, err := compose.LoadBase(p, "", compose.Options{})
	if err != nil {
		t.Fatal(err)
	}
	res, err := compose.ComposeWith(merged, compose.Options{Base: base})
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	if out, err := exec.Command("git", "-C", root, "init", "-q").CombinedOutput(); err != nil {
		t.Fatalf("git init: %v\n%s", err, out)
	}
	return res, filepath.Join(root, ".qory", "harness")
}

// TestTheStacksAllowedSkillsReachEveryRuntime composes a checkout that extends a stack
// and adds a module. When the stack lists allowed_skills, the Codex list is that list
// and the skills of the checkout module's rules, without its pattern, and Claude Code's
// settings.json allows the listed skills in place of the stack module's
// Skill(harness:...) rules, then the checkout module's rules as written, with every
// other rule kept. When the stack leaves the key out, both take the merged Claude Code
// rules as before.
func TestTheStacksAllowedSkillsReachEveryRuntime(t *testing.T) {
	checkout := []any{"Skill(harness:my-skill)", "Skill(harness:app-*)"}
	for _, c := range []struct {
		name, line string
		codex      []string
		claude     []any
	}{
		{"names", "allowed_skills: [visuals, review]\n", []string{"my-skill", "review", "visuals"},
			append([]any{"Read", "Skill(other:notes)", "Skill(harness:visuals)", "Skill(harness:review)"}, checkout...)},
		{"every skill", "allowed_skills: [\"*\"]\n", []string{codex.AllSkills, "my-skill"},
			append([]any{"Read", "Skill(other:notes)", "Skill(harness:*)"}, checkout...)},
		{"no skill", "allowed_skills: []\n", []string{"my-skill"},
			append([]any{"Read", "Skill(other:notes)"}, checkout...)},
		{"left out", "", []string{codex.AllSkills, "my-skill", "visuals"},
			append([]any{"Read", "Skill(harness:visuals)", "Skill(harness:*)", "Skill(other:notes)"}, checkout...)},
	} {
		t.Run(c.name, func(t *testing.T) {
			res, home := composeExtended(t, extendedSkills(c.line), "claude", "codex")
			if got := codex.AllowedSkills(res); !reflect.DeepEqual(got, c.codex) {
				t.Errorf("Codex allows %#v, want %#v", got, c.codex)
			}
			if err := render.Build(res, home, lookup(t, "claude")); err != nil {
				t.Fatal(err)
			}
			var settings struct {
				Permissions struct {
					Allow []any `json:"allow"`
				} `json:"permissions"`
			}
			if err := json.Unmarshal([]byte(read(t, filepath.Join(home, "claude", "settings.json"))), &settings); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(settings.Permissions.Allow, c.claude) {
				t.Errorf("Claude Code allows %#v, want %#v", settings.Permissions.Allow, c.claude)
			}
		})
	}
}
