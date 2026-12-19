package cmd

import (
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/qoryai/qory/internal/compose"
	"github.com/qoryai/qory/internal/render"
	"github.com/qoryai/qory/internal/stack"
)

// composeHookHarness composes, for a walled run, a module with two agents, four skills
// and a command: the agent reviewer references the skill rules, which references the
// skill style, and the agent writer; the agent writer references the skill deploy. The
// checkout's hooks are set as the compose of a base with hook points would set them.
func composeHookHarness(t *testing.T, hooks []compose.Hook) *compose.Result {
	t.Helper()
	dir := t.TempDir()
	for path, text := range map[string]string{
		stack.FileName:                                "apiVersion: qory.dev/v1alpha1\nmodules:\n  - name: core\n    source: {path: modules/core}\n",
		"modules/core/qory-module.yaml":               "apiVersion: qory.dev/v1alpha1\nname: core\n",
		"modules/core/agents/reviewer.md":             "---\nname: reviewer\ndescription: Reviews.\n---\nFollow ${qory:skills/rules}, then hand over to ${qory:agents/writer}.\n",
		"modules/core/agents/writer.md":               "---\nname: writer\ndescription: Writes.\n---\nFollow ${qory:skills/deploy}.\n",
		"modules/core/skills/rules/SKILL.md":          "---\nname: rules\ndescription: d\n---\nSee ${qory:skills/style}.\n",
		"modules/core/skills/style/SKILL.md":          "---\nname: style\ndescription: d\n---\nStyle.\n",
		"modules/core/skills/deploy/SKILL.md":         "---\nname: deploy\ndescription: d\n---\nDeploy.\n",
		"modules/core/skills/workflow-build/SKILL.md": "---\nname: workflow-build\ndescription: d\n---\nBuild.\n",
		"modules/core/commands/build.md":              "---\ndescription: d\n---\nBuild.\n",
	} {
		full := filepath.Join(dir, path)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	real, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	p, err := stack.Load(filepath.Join(real, stack.FileName))
	if err != nil {
		t.Fatal(err)
	}
	p.Target = stack.Target{Runtimes: []string{"claude"}}
	res, err := compose.ComposeWith(p, compose.Options{Copies: func(string) bool { return true }, Walled: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(res.Close)
	res.Hooks = hooks
	return res
}

// names lists the entries of the folder dir.
func names(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range entries {
		out = append(out, e.Name())
	}
	return out
}

// TestAHookHomeHasOnlyTheHooksAgentAndItsSkills renders the hook homes of session 3 of the
// workflow build, a walled Claude Code run: only the agent hook at the end of build gets a
// home, hook-home-3-2. Its plugin has the agent reviewer and the skills rules and style,
// which reviewer reaches, and no other agent, skill or command. modules/core is a copy of
// the whole module, and the home has no link.
func TestAHookHomeHasOnlyTheHooksAgentAndItsSkills(t *testing.T) {
	hermeticHome(t)
	res := composeHookHarness(t, []compose.Hook{
		{Workflow: "build", At: "after-build", PointAt: "end", Kind: "check", Name: "lint", Run: []string{"lint.sh"}, Index: 0},
		{Workflow: "plan", At: "after-plan", PointAt: "end", Kind: "review", Name: "writer", Agent: "writer", Index: 1},
		{Workflow: "build", At: "after-build", PointAt: "end", Kind: "review", Name: "reviewer", Agent: "reviewer", Index: 2},
	})
	rt, err := render.Lookup("claude")
	if err != nil {
		t.Fatal(err)
	}
	under := t.TempDir()
	homes, err := buildHookHomes(res, hookHomesOf{workflow: "build", under: under, number: 3}, []render.Runtime{rt})
	if err != nil {
		t.Fatal(err)
	}
	if len(homes) != 1 || homes[0].hook.Index != 2 || homes[0].dir != filepath.Join(under, "hook-home-3-2") {
		t.Fatalf("homes are %+v, want one for the hook with the index 2 at hook-home-3-2", homes)
	}
	if got := names(t, under); !slices.Equal(got, []string{"hook-home-3-2"}) {
		t.Errorf("%s has %v, want only hook-home-3-2", under, got)
	}
	plugin := filepath.Join(homes[0].dir, "claude", "plugin")
	if got := names(t, filepath.Join(plugin, "agents")); !slices.Equal(got, []string{"reviewer.md"}) {
		t.Errorf("the plugin's agents are %v, want only reviewer.md", got)
	}
	if got := names(t, filepath.Join(plugin, "skills")); !slices.Equal(got, []string{"rules", "style"}) {
		t.Errorf("the plugin's skills are %v, want rules and style", got)
	}
	if got := names(t, filepath.Join(plugin, "commands")); len(got) > 0 {
		t.Errorf("the plugin's commands are %v, want none", got)
	}
	for _, path := range []string{"agents/writer.md", "skills/deploy/SKILL.md", "skills/workflow-build/SKILL.md", "commands/build.md"} {
		if _, err := os.Lstat(filepath.Join(homes[0].dir, "modules", "core", path)); err != nil {
			t.Errorf("modules/core/%s: %v", path, err)
		}
	}
	err = filepath.WalkDir(homes[0].dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.Type()&fs.ModeSymlink != 0 {
			t.Errorf("%s is a link, want a copy", path)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// TestOnlyAHookHomesInputsHaveTheHookSession writes a session's inputs, then the copy in
// the home of a hook after it: the session's inputs.json has no hook_session, and the
// hook's copy has the session's member qory with hook_session.report, and outputs.json.
func TestOnlyAHookHomesInputsHaveTheHookSession(t *testing.T) {
	r := &codeRun{inputs: []byte(`{"ticket":{"title":"Fix the cart"}}`)}
	q := qoryInputs{RunID: "run_1"}
	_, data, _, _, err := r.writeInputs(t.TempDir(), q, q)
	if err != nil {
		t.Fatal(err)
	}
	qoryOf := func(data []byte) map[string]json.RawMessage {
		t.Helper()
		var doc struct {
			Qory map[string]json.RawMessage `json:"qory"`
		}
		if err := json.Unmarshal(data, &doc); err != nil {
			t.Fatal(err)
		}
		return doc.Qory
	}
	if _, ok := qoryOf(data)["hook_session"]; ok {
		t.Errorf("the session's inputs.json has hook_session: %s", data)
	}
	home := t.TempDir()
	report := "/tmp/qory-inputs-1/review-reports-4/reviewer.json"
	if err := r.writeHookInputs(hookHome{dir: home}, q, report, "", "", nil, nil); err != nil {
		t.Fatal(err)
	}
	copied, err := os.ReadFile(filepath.Join(home, inputsFile))
	if err != nil {
		t.Fatal(err)
	}
	got := qoryOf(copied)
	if string(got["hook_session"]) != `{"report":"`+report+`"}` || string(got["run_id"]) != `"run_1"` {
		t.Errorf("the hook's inputs.json is %s, want the session's with hook_session.report %s", copied, report)
	}
	if outputs, err := os.ReadFile(filepath.Join(home, outputsFile)); err != nil || string(outputs) != "[]\n" {
		t.Errorf("the hook's outputs.json is %q (%v), want []", outputs, err)
	}
	// A hook with findings from before gets the path of its previous_findings.
	home = t.TempDir()
	previous := filepath.Join(home, hookPreviousFile)
	if err := r.writeHookInputs(hookHome{dir: home}, q, report, "", previous, nil, nil); err != nil {
		t.Fatal(err)
	}
	if copied, err = os.ReadFile(filepath.Join(home, inputsFile)); err != nil {
		t.Fatal(err)
	}
	if got := string(qoryOf(copied)["hook_session"]); got != `{"report":"`+report+`","previous_findings":"`+previous+`"}` {
		t.Errorf("hook_session is %s, want report and previous_findings %s", got, previous)
	}
}
