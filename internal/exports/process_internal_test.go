package exports

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// TestParseProcessReadsTheStages is a qory.process/v1 document with a work stage, a stage
// with no id and a stage that is no object: parseProcess returns one process with no id,
// with each stage in the order of process.stages, and work_stage, "" for a document with
// none. A qory.process/v2 document is read as its processes, each with its id and stages.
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
	want := []processRead{{Stages: []processStage{{ID: "st_0000000001"}, {ID: "st_0000000002"}, {}, {}}}}
	if !reflect.DeepEqual(got.Processes, want) || got.WorkStage != "st_0000000001" {
		t.Errorf("processes %+v, work_stage %q; want %+v, st_0000000001", got.Processes, got.WorkStage, want)
	}
	got, err = e.parseProcess(file, []byte(strings.Replace(body, "  work_stage: st_0000000001\n", "", 1)))
	if err != nil {
		t.Fatal(err)
	}
	if got.WorkStage != "" || !reflect.DeepEqual(got.Processes, want) {
		t.Errorf("no work_stage: processes %+v, work_stage %q", got.Processes, got.WorkStage)
	}
	v2 := body[:strings.Index(body, "process:")] + `process:
  schema: qory.process/v2
  processes:
    - id: pr_0000000001
      name: Answer
      start: {take_in: true}
      stages:
        - {id: st_0000000001, name: Answer, sequence: [{workflow: draft-an-answer}]}
        - {name: Send}
    - id: pr_0000000002
      name: Check
      start: {event: case.replied}
      stages: [{id: st_0000000002, name: Check}]
`
	got, err = e.parseProcess(file, []byte(v2))
	if err != nil {
		t.Fatal(err)
	}
	want = []processRead{
		{ID: "pr_0000000001", Stages: []processStage{{ID: "st_0000000001"}, {}}},
		{ID: "pr_0000000002", Stages: []processStage{{ID: "st_0000000002"}}},
	}
	if !reflect.DeepEqual(got.Processes, want) || got.WorkStage != "" {
		t.Errorf("v2: processes %+v, work_stage %q; want %+v", got.Processes, got.WorkStage, want)
	}
}
