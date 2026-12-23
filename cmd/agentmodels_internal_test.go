package cmd

import (
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/qoryai/qory/internal/compose"
	"github.com/qoryai/qory/internal/render"
	"github.com/qoryai/qory/internal/stack"
)

// TestAgentModelsAreTheModelsTheRuntimeWrites is qory.agent_models for a compose with an
// agent per mapped tier, one whose tier has no map and one with no tier: the agents of
// the mapped tiers with their models, for claude alone or beside codex and for codex
// alone, and {} for codex beside claude, which writes no tier, and for gemini, whose
// agents have no model.
func TestAgentModelsAreTheModelsTheRuntimeWrites(t *testing.T) {
	res := &compose.Result{
		Entries: []compose.Entry{
			{Kind: "agents", Name: "planner", Tier: "thinking"},
			{Kind: "agents", Name: "explorer", Tier: "light"},
			{Kind: "agents", Name: "reviewer", Tier: "balanced"},
			{Kind: "agents", Name: "writer"},
			{Kind: "skills", Name: "plan"},
		},
		Tiers: map[string]stack.Tier{
			"thinking": {Model: "example-big-model", Effort: "max"},
			"light":    {Model: "example-small-model"},
		},
	}
	mapped := map[string]string{"planner": "example-big-model", "explorer": "example-small-model"}
	for _, c := range []struct {
		runtime string
		home    []string
		want    map[string]string
	}{
		{"claude", []string{"claude"}, mapped},
		{"claude", []string{"claude", "codex"}, mapped},
		{"codex", []string{"codex"}, mapped},
		{"codex", []string{"claude", "codex"}, map[string]string{}},
		{"gemini", []string{"gemini"}, map[string]string{}},
	} {
		rt, err := render.Lookup(c.runtime)
		if err != nil {
			t.Fatal(err)
		}
		got, err := agentModels(res, rt, c.home)
		if err != nil || !maps.Equal(got, c.want) || got == nil {
			t.Errorf("%s in a home of %v: agent models %v (%v), want %v", c.runtime, c.home, got, err, c.want)
		}
	}
}

// TestTheInputsHaveTheSessionsRuntimeAndModels is the member qory with a session's runtime
// and models: runtime, model, agent_models, parsers_path and code_grammars after
// credential_variables, with no model member when the harness sets none, and
// agent_models {} for none.
func TestTheInputsHaveTheSessionsRuntimeAndModels(t *testing.T) {
	const before = `{"qory":{"run_id":"run_1","harness_extensions":{},"commands":{},"fetch":[],"install":"","start_commits":[],"start_artifacts":"","agent_variables":[],"session_env":"","credential_variables":[],`
	for _, c := range []struct {
		q    qoryInputs
		want string
	}{
		{qoryInputs{RunID: "run_1", Runtime: "claude", Model: "example-model", AgentModels: map[string]string{"planner": "example-big-model"}, ParsersPath: parsersPath, CodeGrammars: codeGrammars},
			`"runtime":"claude","model":"example-model","agent_models":{"planner":"example-big-model"},"parsers_path":"/opt/qory/parsers/node_modules","code_grammars":"/opt/qory/parsers/grammars"}}`},
		{qoryInputs{RunID: "run_1", Runtime: "codex", ParsersPath: parsersPath, CodeGrammars: codeGrammars},
			`"runtime":"codex","agent_models":{},"parsers_path":"/opt/qory/parsers/node_modules","code_grammars":"/opt/qory/parsers/grammars"}}`},
	} {
		got, err := withQoryMember([]byte(`{}`), c.q)
		if want := before + c.want + "\n"; err != nil || string(got) != want {
			t.Errorf("inputs.json is %s (%v), want %s", got, err, want)
		}
	}
}

// TestAHookHomeHasTheModelItsAgentStartsOn builds the home of an agent hook whose agent
// has a mapped tier, for the runtimes of a run: the home's model for a runtime is the one
// that its files give the agent, for claude and codex alone, and for claude but not codex
// in a home of both, where codex writes no tier. The copy of the session's inputs.json in
// the home has that model for the session's runtime, and the session's model otherwise.
func TestAHookHomeHasTheModelItsAgentStartsOn(t *testing.T) {
	hermeticHome(t)
	hook := compose.Hook{Workflow: "build", At: "after-build", PointAt: "end", Kind: "review", Name: "reviewer", Agent: "reviewer", Index: 0}
	for _, c := range []struct {
		runtimes []string
		want     map[string]string
	}{
		{[]string{"claude"}, map[string]string{"claude": "example-big-model"}},
		{[]string{"codex"}, map[string]string{"codex": "example-big-model"}},
		{[]string{"claude", "codex"}, map[string]string{"claude": "example-big-model"}},
	} {
		res := composeHookHarness(t, []compose.Hook{hook})
		for i, e := range res.Entries {
			if e.Kind == "agents" && e.Name == "reviewer" {
				res.Entries[i].Tier = "thinking"
			}
		}
		res.Tiers = map[string]stack.Tier{"thinking": {Model: "example-big-model"}}
		var runtimes []render.Runtime
		for _, name := range c.runtimes {
			rt, err := render.Lookup(name)
			if err != nil {
				t.Fatal(err)
			}
			runtimes = append(runtimes, rt)
		}
		homes, err := buildHookHomes(res, hookHomesOf{workflow: "build", under: t.TempDir(), number: 1}, runtimes)
		if err != nil || len(homes) != 1 {
			t.Fatalf("%v: homes %+v (%v)", c.runtimes, homes, err)
		}
		h := homes[0]
		if !maps.Equal(h.models, c.want) {
			t.Errorf("%v: the hook home's models are %v, want %v", c.runtimes, h.models, c.want)
		}
		for _, rt := range c.runtimes {
			file := filepath.Join(h.dir, "claude", "plugin", "agents", "reviewer.md")
			if rt == "codex" {
				file = filepath.Join(h.dir, "codex", "config.toml")
			}
			data, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			_, want := c.want[rt]
			if got := strings.Contains(string(data), "example-big-model"); got != want {
				t.Errorf("%v: %s names the tier's model: %t, want %t\n%s", c.runtimes, file, got, want, data)
			}
			q := qoryInputs{RunID: "run_1", Runtime: rt, Model: "example-model"}
			if err := (&codeRun{inputs: []byte(`{}`)}).writeHookInputs(h, q, "/tmp/reports/reviewer.json", "", "", nil, nil); err != nil {
				t.Fatal(err)
			}
			model := "example-model"
			if m, ok := c.want[rt]; ok {
				model = m
			}
			if got := hookModel(t, h.dir); got != model {
				t.Errorf("%v: the hook's inputs.json on %s has model %q, want %q", c.runtimes, rt, got, model)
			}
			for _, name := range []string{inputsFile, outputsFile} {
				if err := os.Remove(filepath.Join(h.dir, name)); err != nil {
					t.Fatal(err)
				}
			}
		}
	}
}

// hookModel is qory.model of the inputs.json in home.
func hookModel(t *testing.T, home string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(home, inputsFile))
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Qory struct {
			Model string `json:"model"`
		} `json:"qory"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	return doc.Qory.Model
}
