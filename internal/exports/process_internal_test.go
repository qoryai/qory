package exports

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// TestParseProcessReadsTheStages is a process.yaml with a work stage, a stage with no id
// and a stage that is no object: parseProcess returns each stage in the order of
// process.stages, and work_stage, "" for a process with none.
func TestParseProcessReadsTheStages(t *testing.T) {
	root := t.TempDir()
	for name, body := range map[string]string{
		FileName: "apiVersion: qory.dev/v1alpha1\nexports:\n  stacks: [support]\n",
		filepath.Join("stacks", "support", StackFileName): "apiVersion: qory.dev/v1alpha1\nworkflows:\n  draft-an-answer: {name: Draft an answer}\n",
	} {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(root, name)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	e, err := Read(root)
	if err != nil {
		t.Fatal(err)
	}
	const body = `apiVersion: qory.dev/v1alpha1
name: Support desk
summary: Agents draft answers to support tickets.
description: An agent drafts each answer, and a person checks it.
type: customer-care
stack: support
process:
  schema: qory.process/v1
  work_stage: st_0000000001
  stages:
    - id: st_0000000001
      name: Answer
      sequence: [{workflow: draft-an-answer}]
    - id: st_0000000002
      name: Check
    - name: Send
    - a-stage
`
	file := filepath.Join("modules", "desk", ProcessFileName)
	got, err := e.parseProcess(file, []byte(body))
	if err != nil {
		t.Fatal(err)
	}
	want := []processStage{{ID: "st_0000000001"}, {ID: "st_0000000002"}, {}, {}}
	if !reflect.DeepEqual(got.Stages, want) || got.WorkStage != "st_0000000001" {
		t.Errorf("stages %+v, work_stage %q; want %+v, st_0000000001", got.Stages, got.WorkStage, want)
	}
	got, err = e.parseProcess(file, []byte(strings.Replace(body, "  work_stage: st_0000000001\n", "", 1)))
	if err != nil {
		t.Fatal(err)
	}
	if got.WorkStage != "" || !reflect.DeepEqual(got.Stages, want) {
		t.Errorf("no work_stage: stages %+v, work_stage %q", got.Stages, got.WorkStage)
	}
}
