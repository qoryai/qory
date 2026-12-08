package cmd

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/qoryai/qory/internal/exports"
	"github.com/qoryai/qory/internal/primitives"
	"github.com/qoryai/qory/internal/report"
	"github.com/qoryai/qory/internal/runapi"
)

// stageRun is a run from a run code whose work item snapshot has the stage outputs.
func stageRun(outputs ...runapi.Output) *codeRun {
	return &codeRun{snapshot: &runapi.Snapshot{Outputs: outputs}}
}

// stageTypes is the artifact types of a composed home whose module factory's process.yaml
// defines reply with a $ref to the primitives.
func stageTypes(t *testing.T) []exports.ProcessType {
	t.Helper()
	home := t.TempDir()
	module := filepath.Join(home, "modules", "factory")
	if err := os.MkdirAll(module, 0o755); err != nil {
		t.Fatal(err)
	}
	process := "artifact_types:\n  - name: reply\n    base_view: structured\n    json_schema:\n      type: object\n      properties:\n        title: {$ref: \"" + primitives.URL + "#/$defs/title\"}\n"
	if err := os.WriteFile(filepath.Join(module, "process.yaml"), []byte(process), 0o600); err != nil {
		t.Fatal(err)
	}
	types, found := harnessTypes(report.Report{Home: home, Modules: []report.Module{{Name: "factory"}}})
	if !found {
		t.Fatal("no process.yaml found")
	}
	return types
}

// TestOutputsJSONListsTheStagesOutputsInOrderWithTheirSchemas is outputs.json for a stage
// with two outputs, the first required and defined in the composed process.yaml with a
// $ref to the primitives, the second not required and not defined there: the file lists
// both in the stage's order, each with required, the first with its schema with the
// primitive written out, the second with the schema null, and ends with a newline. A
// stage with no outputs, a run with no snapshot and a run with no run code write [].
func TestOutputsJSONListsTheStagesOutputsInOrderWithTheirSchemas(t *testing.T) {
	types := stageTypes(t)
	r := stageRun(runapi.Output{Type: "reply", Required: true}, runapi.Output{Type: "screenshot"})
	data, err := outputsJSON(r.outputs(types))
	if err != nil {
		t.Fatal(err)
	}
	var outs []struct {
		Type     string         `json:"type,case:strict"`
		Required bool           `json:"required,case:strict"`
		Schema   map[string]any `json:"schema,case:strict"`
	}
	if err := json.Unmarshal(data, &outs); err != nil {
		t.Fatal(err)
	}
	if len(outs) != 2 || outs[0].Type != "reply" || !outs[0].Required || outs[1].Type != "screenshot" || outs[1].Required {
		t.Fatalf("outputs are %+v\n%s", outs, data)
	}
	if outs[0].Schema == nil || strings.Contains(string(data), primitives.URL) || !strings.Contains(string(data), `"allOf"`) {
		t.Errorf("the reply schema does not have the primitive written out:\n%s", data)
	}
	if !strings.HasPrefix(string(data), `[{"type":"reply","required":true,"schema":{`) || !strings.HasSuffix(string(data), `,{"type":"screenshot","required":false,"schema":null}]`+"\n") {
		t.Errorf("outputs.json is not the list of the stage's outputs and a newline:\n%s", data)
	}
	for name, r := range map[string]*codeRun{"no outputs": stageRun(), "no snapshot": {}, "no run code": nil} {
		data, err := outputsJSON(r.outputs(types))
		if err != nil || string(data) != "[]\n" {
			t.Errorf("%s: %q, %v, want \"[]\\n\"", name, data, err)
		}
	}
}

// TestOutputsJSONIsBesideEachInputsJSON is a session of a stage with the output reply:
// writeInputs writes outputs.json beside inputs.json in the inputs folder, mode 0600, with
// the bytes it returns, and copyInputs writes the same bytes beside the copy of inputs.json
// in the home, mode 0644. Neither inputs.json has outputs in its member qory. A run with no
// outputs, such as a person's run, writes [] in both places.
func TestOutputsJSONIsBesideEachInputsJSON(t *testing.T) {
	types := stageTypes(t)
	withOutput := stageRun(runapi.Output{Type: "reply", Required: true})
	withOutput.inputs = []byte(`{"version":1}`)
	for name, c := range map[string]struct {
		r    *codeRun
		want string
	}{
		"a stage with an output": {withOutput, `[{"type":"reply","required":true,"schema":{`},
		"a person's run":         {nil, "[]\n"},
	} {
		in, home := t.TempDir(), t.TempDir()
		q := qoryInputs{RunID: "run_1", Outputs: c.r.outputs(types)}
		path, data, outputs, _, err := c.r.writeInputs(in, q, q)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := copyInputs(home, data, outputs); err != nil {
			t.Fatal(err)
		}
		if !strings.HasPrefix(string(outputs), c.want) {
			t.Errorf("%s: the outputs are %q, want them to start with %q", name, outputs, c.want)
		}
		for _, w := range []struct {
			dir  string
			mode os.FileMode
		}{{in, 0o600}, {home, 0o644}} {
			file := filepath.Join(w.dir, outputsFile)
			got, err := os.ReadFile(file)
			if err != nil || string(got) != string(outputs) {
				t.Errorf("%s: %s is %q, want %q (%v)", name, file, got, outputs, err)
			}
			if info, err := os.Stat(file); err != nil {
				t.Errorf("%s: %v", name, err)
			} else if info.Mode().Perm() != w.mode {
				t.Errorf("%s: %s has the mode %v, want %v", name, file, info.Mode().Perm(), w.mode)
			}
			inputs, err := os.ReadFile(filepath.Join(w.dir, inputsFile))
			if err != nil || filepath.Join(in, inputsFile) != path {
				t.Fatalf("%s: inputs.json in %s: %v", name, w.dir, err)
			}
			var member struct {
				Qory map[string]json.RawMessage `json:"qory"`
			}
			if err := json.Unmarshal(inputs, &member); err != nil || member.Qory == nil {
				t.Fatalf("%s: inputs.json in %s is %s (%v)", name, w.dir, inputs, err)
			}
			if _, ok := member.Qory["outputs"]; ok {
				t.Errorf("%s: inputs.json in %s has qory.outputs: %s", name, w.dir, inputs)
			}
		}
	}
}
