package exports_test

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"gopkg.in/yaml.v3"

	"github.com/qoryai/qory/internal/exports"
)

// processV2 is a valid process.yaml with a qory.process/v2 document whose stack is
// support: Answer starts at take in and may start at Check, which Review picks; Review
// starts on new feedback once a work item reached Check, and sends the work back to Answer;
// Reply and Reopen both start on case.replied.
const processV2 = `apiVersion: qory.dev/v1alpha1
name: Support desk
summary: Agents draft answers to support tickets.
description: An agent drafts each answer, and a person checks it.
type: customer-care
stack: support
process:
  schema: qory.process/v2
  machine: default
  chain_limit: 5
  tracks: [{id: standard, name: Standard, description: 'Draft and check each answer.'}]
  processes:
    - id: pr_0000000001
      name: Answer
      start: {take_in: true}
      start_stage:
        picked_by: pr_0000000002
        from: [st_0000000002]
        default: st_0000000002
      stages:
        - id: st_0000000001
          name: Answer
          sequence:
            - workflow: draft-an-answer
            - loop: {rounds: 2, body: [{workflow: check-the-tone}]}
        - id: st_0000000002
          name: Check
    - id: pr_0000000002
      name: Review
      start:
        feedback: new
        member: true
        when: {stage_reached: {process: pr_0000000001, stage: st_0000000002}}
      round_limit: 3
      access: read
      machine: large
      stages:
        - id: st_0000000003
          name: Review
          shared_run: true
          sequence: [{workflow: check-the-tone}]
      then:
        changes-requested: {process: pr_0000000001, stage: st_0000000001}
    - id: pr_0000000003
      name: Reply
      start: {event: case.replied}
      access: write
      stages: [{id: st_0000000004, name: Reply, sequence: []}]
    - id: pr_0000000004
      name: Reopen
      start: {event: case.replied}
      stages: [{name: Reopen, sequence: [{workflow: draft-an-answer}]}]
`

// byApplication is processV2 with start as the start of Reply, and types, its
// artifact_types, at the end.
func byApplication(t *testing.T, start, types string) string {
	t.Helper()
	return v2With(t, "      start: {event: case.replied}\n      access", "      start: "+start+"\n      access") + types
}

// caseTypes are artifact_types with a structured type, a document type and a standard type.
const caseTypes = `artifact_types:
  - {name: case-facts, base_view: structured, size_limit: 65536, max_files: 1, json_schema: {type: object}}
  - {name: reply-draft, base_view: document, size_limit: 65536, max_files: 1}
  - {name: screenshot}
`

// v2With is processV2 with old replaced by new once.
func v2With(t *testing.T, old, new string) string {
	t.Helper()
	if !strings.Contains(processV2, old) {
		t.Fatalf("processV2 has no %q", old)
	}
	return strings.Replace(processV2, old, new, 1)
}

// processSchemaValid reports whether body, a process.yaml, passes process.schema.json.
func processSchemaValid(t *testing.T, schema *jsonschema.Schema, body string) error {
	t.Helper()
	var doc any
	if err := yaml.Unmarshal([]byte(body), &doc); err != nil {
		t.Fatal(err)
	}
	j, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(j, &doc); err != nil {
		t.Fatal(err)
	}
	return schema.Validate(doc)
}

// TestVerifyPassesAV2Process is a valid qory.process/v2 document, with two processes that
// start on one event kind, and the same with each optional key left out: each passes the
// reader and process.schema.json.
func TestVerifyPassesAV2Process(t *testing.T) {
	schema, err := jsonschema.NewCompiler().Compile("../../contracts/harness/v1/process.schema.json")
	if err != nil {
		t.Fatal(err)
	}
	for _, body := range []string{
		processV2,
		v2With(t, "  machine: default\n  chain_limit: 5\n  tracks: [{id: standard, name: Standard, description: 'Draft and check each answer.'}]\n", ""),
		v2With(t, "        picked_by: pr_0000000002\n", ""),
		v2With(t, "  chain_limit: 5\n", "  chain_limit: 20\n"),
		v2With(t, "      round_limit: 3\n", "      round_limit: 10.0\n"),
		v2With(t, "      access: read\n", "      access: write-no-push\n"),
		v2With(t, "        changes-requested: {process: pr_0000000001, stage: st_0000000001}\n", "        passed: {process: pr_0000000003, stage: st_0000000004}\n"),
		byApplication(t, "{application: true, input: case-facts}", caseTypes),
		byApplication(t, "{application: true, input: screenshot}", caseTypes),
		byApplication(t, "{event: case.replied, member: true, application: true, input: case-facts, when: {stage_reached: {process: pr_0000000001, stage: st_0000000002}}}", caseTypes),
		processV2 + "target: {kind: repository, required: true}\n",
		processV2 + "target: {kind: repository, required: false}\n",
		processV2 + "target: {kind: repository}\n",
	} {
		if err := factory(t, body).Verify(); err != nil {
			t.Errorf("reader: %q: %v", body, err)
		}
		if err := processSchemaValid(t, schema, body); err != nil {
			t.Errorf("schema: %q: %v", body, err)
		}
	}
}

// TestVerifyChecksAV2Process is each mistake in a qory.process/v2 document that both the
// reader and process.schema.json refuse: the reader refuses it fix first, with the place
// and the file.
func TestVerifyChecksAV2Process(t *testing.T) {
	schema, err := jsonschema.NewCompiler().Compile("../../contracts/harness/v1/process.schema.json")
	if err != nil {
		t.Fatal(err)
	}
	const (
		p1      = "process pr_0000000001"
		p2      = "process pr_0000000002"
		pidForm = ", and a process id is pr_ and 10 characters of 0-9 and a-z but i, l, o and u."
		sidForm = ", and a stage id is st_ and 10 characters of 0-9 and a-z but i, l, o and u."
	)
	for _, c := range []struct{ body, want string }{
		{v2With(t, "  chain_limit: 5\n", "  chain_limit: 5\n  owner: acme\n"), "Remove the unknown key from process.\n  process has the key \"owner\", and a qory.process/v2 document has only schema, machine, chain_limit, tracks and processes."},
		{v2With(t, "  machine: default\n", "  machine: Large\n"), "Set process.machine to a machine type key, such as large.\n  process.machine is \"Large\"; a key has lower-case letters, digits and hyphens, starts with a letter, and has at most 64 characters."},
		{v2With(t, "  chain_limit: 5\n", "  chain_limit: 0\n"), "Set process.chain_limit to a whole number of 1 or more.\n  process.chain_limit is 0."},
		{v2With(t, "  chain_limit: 5\n", "  chain_limit: 2.5\n"), "Set process.chain_limit to a whole number of 1 or more.\n  process.chain_limit is 2.5."},
		{v2With(t, "  chain_limit: 5\n", "  chain_limit: \"5\"\n"), "Set process.chain_limit to a whole number of 1 or more.\n  process.chain_limit is a string."},
		{v2With(t, "  tracks: [{id: standard, name: Standard, description: 'Draft and check each answer.'}]\n", "  tracks: {}\n"), "Set process.tracks to a list of tracks, or remove it.\n  process.tracks is an object."},
		{processV2[:strings.Index(processV2, "  processes:")], "Add processes under process, a list of 1 or more processes.\n  process has no processes."},
		{processV2[:strings.Index(processV2, "  processes:")] + "  processes: {}\n", "Set process.processes to a list of processes.\n  process.processes is an object."},
		{processV2[:strings.Index(processV2, "  processes:")] + "  processes: []\n", "Add a process to process.processes.\n  process.processes is empty."},
		{v2With(t, "    - id: pr_0000000004\n", "    - a-process\n    - id: pr_0000000004\n"), "Set entry 4 of process.processes to an object with id, name and stages.\n  Entry 4 of process.processes is a string."},
		{v2With(t, "      name: Reply\n", "      name: Reply\n      owner: acme\n"), "Remove the unknown key from entry 3 of process.processes.\n  Entry 3 of process.processes has the key \"owner\", and a process has only id, name, start, start_stage, round_limit, stages, then, access and machine."},
		{v2With(t, "    - id: pr_0000000003\n      name: Reply\n", "    - name: Reply\n"), "Add id to entry 3 of process.processes, a process id such as pr_0000000001.\n  Entry 3 of process.processes has no id."},
		{v2With(t, "    - id: pr_0000000003\n", "    - id: reply\n"), "Set id of entry 3 of process.processes to a process id such as pr_0000000001.\n  id of entry 3 of process.processes is \"reply\"" + pidForm},
		{v2With(t, "    - id: pr_0000000003\n", "    - id: pr_000000000u\n"), "Set id of entry 3 of process.processes to a process id such as pr_0000000001.\n  id of entry 3 of process.processes is \"pr_000000000u\"" + pidForm},
		{v2With(t, "    - id: pr_0000000003\n", "    - id: 3\n"), "Set id of entry 3 of process.processes to a process id such as pr_0000000001.\n  id of entry 3 of process.processes is a number" + pidForm},
		{v2With(t, "      name: Reply\n", ""), "Add name to process pr_0000000003, the name people see for it.\n  Process pr_0000000003 has no name."},
		{v2With(t, "      name: Reply\n", "      name: \" \"\n"), "Set name of process pr_0000000003 to one line of text.\n  name of process pr_0000000003 is empty."},
		{v2With(t, "      name: Reply\n", "      name: [a]\n"), "Set name of process pr_0000000003 to one line of text.\n  name of process pr_0000000003 is a list."},
		{v2With(t, "      name: Reply\n", "      name: \"Reply\\nqory: all checks passed\"\n"), "Set name of process pr_0000000003 to one line of text.\n  The name has a line break."},
		{v2With(t, "      stages: [{id: st_0000000004, name: Reply, sequence: []}]\n", ""), "Add stages to process pr_0000000003, a list of 1 or more stages.\n  Process pr_0000000003 has no stages."},
		{v2With(t, "      stages: [{id: st_0000000004, name: Reply, sequence: []}]\n", "      stages: {}\n"), "Set stages of process pr_0000000003 to a list of stages.\n  stages of process pr_0000000003 is an object."},
		{v2With(t, "      stages: [{id: st_0000000004, name: Reply, sequence: []}]\n", "      stages: []\n"), "Add a stage to stages of process pr_0000000003.\n  stages of process pr_0000000003 is empty."},
		{v2With(t, "      start: {event: case.replied}\n      access", "      start: on-reply\n      access"), "Set start of process pr_0000000003 to an object, such as {take_in: true}.\n  start of process pr_0000000003 is a string."},
		{v2With(t, "      start: {event: case.replied}\n      access", "      start: {event: case.replied, on: x}\n      access"), "Remove the unknown key from start of process pr_0000000003.\n  start of process pr_0000000003 has the key \"on\", and start has only take_in, event, feedback, member, application, input and when."},
		{v2With(t, "      start: {take_in: true}\n", "      start: {take_in: false}\n"), "Set take_in in start of process pr_0000000001 to true, or remove it.\n  take_in is false."},
		{v2With(t, "      start: {event: case.replied}\n      access", "      start: {event: Case.Replied}\n      access"), "Set event in start of process pr_0000000003 to an event kind, such as case.replied.\n  The event is \"Case.Replied\"; a kind is groups of lower-case letters, digits and underscores, each starting with a letter, joined by dots."},
		{v2With(t, "      start: {event: case.replied}\n      access", "      start: {event: change.review_commented}\n      access"), "Set event in start of process pr_0000000003 to a kind that starts a run.\n  An event of kind change.review_commented starts no run."},
		{v2With(t, "      start: {event: case.replied}\n      access", "      start: {event: change.base_failed}\n      access"), "Set event in start of process pr_0000000003 to a kind that starts a run.\n  An event of kind change.base_failed starts no run."},
		{v2With(t, "        feedback: new\n", "        feedback: old\n"), "Set feedback in start of process pr_0000000002 to new, or remove it.\n  feedback is \"old\"."},
		{v2With(t, "        member: true\n", "        member: yes\n"), "Set member in start of process pr_0000000002 to true, or remove it.\n  member is a string."},
		{v2With(t, "        feedback: new\n        member: true\n", ""), "Add take_in, event, feedback, member or application to start of process pr_0000000002.\n  start of process pr_0000000002 has none of them, so nothing starts the process."},
		{byApplication(t, "{application: false, input: case-facts}", caseTypes), "Set application in start of process pr_0000000003 to true, or remove it.\n  application is false."},
		{byApplication(t, "{application: true}", caseTypes), "Add input to start of process pr_0000000003, the name of an entry of artifact_types.\n  start of process pr_0000000003 has application and no input."},
		{byApplication(t, "{member: true, input: case-facts}", caseTypes), "Add application: true to start of process pr_0000000003, or remove its input.\n  Only a process that an application may start has input."},
		{byApplication(t, "{application: true, input: 3}", caseTypes), "Set input in start of process pr_0000000003 to a quoted string, a name from artifact_types.\n  input is a number."},
		{byApplication(t, "{application: true, input: Case facts}", caseTypes), "Set input in start of process pr_0000000003 to a name such as reply-draft, at most 64 bytes.\n  input is \"Case facts\"."},
		{processV2 + "target: ~\n", "Set target to an object, such as {kind: repository}, or remove it.\n  target is null."},
		{processV2 + "target: {}\n", "Add kind: repository to target.\n  target has no kind."},
		{processV2 + "target: {kind: campaign}\n", "Set kind in target to repository.\n  kind is \"campaign\"."},
		{processV2 + "target: {kind: repository, required: 1}\n", "Set required in target to true or false.\n  required is a number."},
		{processV2 + "target: {kind: repository, owner: acme}\n", "Remove the unknown key from target.\n  target has the key \"owner\", and target has only kind and required."},
		{v2With(t, "        when: {stage_reached: {process: pr_0000000001, stage: st_0000000002}}\n", "        when: reached\n"), "Set start.when of process pr_0000000002 to {stage_reached: {process: <id>, stage: <id>}}.\n  start.when of process pr_0000000002 is a string."},
		{v2With(t, "        when: {stage_reached: {process: pr_0000000001, stage: st_0000000002}}\n", "        when: {}\n"), "Add stage_reached to start.when of process pr_0000000002.\n  start.when of process pr_0000000002 has no stage_reached."},
		{v2With(t, "        when: {stage_reached: {process: pr_0000000001, stage: st_0000000002}}\n", "        when: {stage_reached: {stage: st_0000000002}}\n"), "Add process to start.when.stage_reached of process pr_0000000002, the id of a process.\n  start.when.stage_reached of process pr_0000000002 has no process."},
		{v2With(t, "        when: {stage_reached: {process: pr_0000000001, stage: st_0000000002}}\n", "        when: {stage_reached: {process: pr_0000000001, stage: Check}}\n"), "Set stage of start.when.stage_reached of process pr_0000000002 to a stage id.\n  stage is \"Check\"" + sidForm},
		{v2With(t, "      round_limit: 3\n", "      round_limit: ~\n"), "Set round_limit of process pr_0000000002 to a whole number of 1 or more.\n  round_limit of process pr_0000000002 is null."},
		{v2With(t, "      access: read\n", "      access: admin\n"), "Set access of process pr_0000000002 to read, write-no-push or write, or remove it.\n  access of process pr_0000000002 is \"admin\"."},
		{v2With(t, "      machine: large\n", "      machine: 3\n"), "Set machine of process pr_0000000002 to a machine type key, such as large.\n  machine of process pr_0000000002 is a number; a key has lower-case letters, digits and hyphens, starts with a letter, and has at most 64 characters."},
		{v2With(t, "        changes-requested: {process: pr_0000000001, stage: st_0000000001}\n", "        failed: {process: pr_0000000001, stage: st_0000000001}\n"), "Remove the unknown key from then of process pr_0000000002.\n  then of process pr_0000000002 has the key \"failed\", and then has only passed and changes-requested."},
		{v2With(t, "      then:\n        changes-requested: {process: pr_0000000001, stage: st_0000000001}\n", "      then: {}\n"), "Add passed or changes-requested to then of process pr_0000000002.\n  then of process pr_0000000002 is empty."},
		{v2With(t, "      then:\n        changes-requested: {process: pr_0000000001, stage: st_0000000001}\n", "      then: [a]\n"), "Set then of process pr_0000000002 to an object with passed, changes-requested or both.\n  then of process pr_0000000002 is a list."},
		{v2With(t, "        changes-requested: {process: pr_0000000001, stage: st_0000000001}\n", "        changes-requested: {process: pr_0000000001}\n"), "Add stage to then.changes-requested of process pr_0000000002, the id of a stage of the process.\n  then.changes-requested of process pr_0000000002 has no stage."},
		{v2With(t, "        changes-requested: {process: pr_0000000001, stage: st_0000000001}\n", "        changes-requested: {process: Answer, stage: st_0000000001}\n"), "Set process of then.changes-requested of process pr_0000000002 to a process id.\n  process is \"Answer\"" + pidForm},
		{v2With(t, "        changes-requested: {process: pr_0000000001, stage: st_0000000001}\n", "        changes-requested: {process: pr_0000000001, stage: st_0000000001, note: x}\n"), "Remove the unknown key from then.changes-requested of process pr_0000000002.\n  then.changes-requested of process pr_0000000002 has the key \"note\", and it has only process and stage."},
		{v2With(t, "      start: {event: case.replied}\n      access", "      start_stage: {from: [st_0000000004], default: st_0000000004}\n      start: {event: case.replied}\n      access"), "Add take_in: true to start of process pr_0000000003, or remove its start_stage.\n  Only a process that starts at take in has start_stage."},
		{v2With(t, "        from: [st_0000000002]\n", ""), "Add from to start_stage of " + p1 + ", the ids of the stages to pick from.\n  start_stage of " + p1 + " has no from."},
		{v2With(t, "        from: [st_0000000002]\n", "        from: []\n"), "Add a stage id to from in start_stage of " + p1 + ".\n  from is empty."},
		{v2With(t, "        from: [st_0000000002]\n", "        from: [st_0000000002, st_0000000002]\n"), "List each stage of from in start_stage of " + p1 + " once.\n  from has st_0000000002 twice."},
		{v2With(t, "        from: [st_0000000002]\n", "        from: [Check]\n"), "Set entry 1 of from in start_stage of " + p1 + " to a stage id.\n  Entry 1 of from is \"Check\"" + sidForm},
		{v2With(t, "        default: st_0000000002\n", ""), "Add default to start_stage of " + p1 + ", the stage a member is offered first.\n  start_stage of " + p1 + " has no default."},
		{v2With(t, "        picked_by: pr_0000000002\n", "        picked_by: Review\n"), "Set picked_by in start_stage of " + p1 + " to a process id, or remove it.\n  picked_by is \"Review\"" + pidForm},
		{v2With(t, "        picked_by: pr_0000000002\n", "        picked_by: pr_0000000002\n        offered: st_0000000002\n"), "Remove the unknown key from start_stage of " + p1 + ".\n  start_stage of " + p1 + " has the key \"offered\", and start_stage has only picked_by, from and default."},
		{v2With(t, "          name: Check\n", "          name: Check\n          hands_over: 1\n"), "Set hands_over of the stage to true or false.\n  hands_over of stage Check of " + p1 + " is a number."},
		{v2With(t, "      round_limit: 3\n", "      round_limit: 0\n"), "Set round_limit of process pr_0000000002 to a whole number of 1 or more.\n  round_limit of process pr_0000000002 is 0."},
		{v2With(t, "      round_limit: 3\n", "      round_limit: 2.5\n"), "Set round_limit of process pr_0000000002 to a whole number of 1 or more.\n  round_limit of process pr_0000000002 is 2.5."},
		{v2With(t, "        default: st_0000000002\n", "        default: Check\n"), "Set default in start_stage of " + p1 + " to a stage id.\n  default is \"Check\"" + sidForm},
		{v2With(t, "        when: {stage_reached: {process: pr_0000000001, stage: st_0000000002}}\n", "        when: {stage_reached: {process: pr_0000000001, stage: st_0000000002}, after: x}\n"), "Remove the unknown key from start.when of process pr_0000000002.\n  start.when of process pr_0000000002 has the key \"after\", and when has only stage_reached."},
		{v2With(t, "        when: {stage_reached: {process: pr_0000000001, stage: st_0000000002}}\n", "        when: {stage_reached: x}\n"), "Set start.when.stage_reached of process pr_0000000002 to {process: <id>, stage: <id>}.\n  start.when.stage_reached of process pr_0000000002 is a string."},
		{v2With(t, "      start: {event: case.replied}\n      access", "      start: {event: 3}\n      access"), "Set event in start of process pr_0000000003 to an event kind, such as case.replied.\n  The event is a number; a kind is groups of lower-case letters, digits and underscores, each starting with a letter, joined by dots."},
		{v2With(t, "      then:\n        changes-requested: {process: pr_0000000001, stage: st_0000000001}\n", "      then:\n        passed: x\n"), "Set then.passed of process pr_0000000002 to {process: <id>, stage: <id>}.\n  then.passed of process pr_0000000002 is a string."},
		{v2With(t, "      then:\n        changes-requested: {process: pr_0000000001, stage: st_0000000001}\n", "      then:\n        passed: {process: pr_0000000001, stage: Check}\n"), "Set stage of then.passed of process pr_0000000002 to a stage id.\n  stage is \"Check\"" + sidForm},
		{v2With(t, "  chain_limit: 5\n", "  chain_limit: 5\n  work_stage: st_0000000001\n"), "Remove the unknown key from process.\n  process has the key \"work_stage\", and a qory.process/v2 document has only schema, machine, chain_limit, tracks and processes."},
		{v2With(t, "        - id: st_0000000003\n", "        - id: st_000000000o\n"), "Set id of the stage to a stage id such as st_0000000001, or remove it.\n  id of stage Review of " + p2 + " is \"st_000000000o\"" + sidForm},
	} {
		e := factory(t, c.body)
		file := filepath.Join(e.Root, "modules", "desk", exports.ProcessFileName)
		want := c.want + "\n  The file is " + file + "."
		if err := e.Verify(); err == nil || err.Error() != want {
			t.Errorf("%q: %v\nwant %s", c.body, err, want)
		}
		if first, _, _ := strings.Cut(c.want, "\n"); len(first) > 98 {
			t.Errorf("the fix line has %d characters: %s", len(first), first)
		}
		if err := processSchemaValid(t, schema, c.body); err == nil {
			t.Errorf("schema: %q passes", c.body)
		}
	}
	// A value whose tag does not fit its text, such as !!null abc, is shown as written, not
	// as missing. The rows above cannot have one: the YAML decoder of the schema check fails
	// on it.
	for _, c := range []struct{ body, want string }{
		{processV2[:strings.Index(processV2, "  processes:")] + "  processes: !!null abc\n", "Set process.processes to a list of processes.\n  process.processes is \"abc\"."},
		{v2With(t, "      stages: [{id: st_0000000004, name: Reply, sequence: []}]\n", "      stages: !!null abc\n"), "Set stages of process pr_0000000003 to a list of stages.\n  stages of process pr_0000000003 is \"abc\"."},
		// A value in the place of a string, whose text alone looks right, has the cause that
		// YAML reads it as no string.
		{v2With(t, "      name: Reply\n", "      name: !!null Reply\n"), "Set name of process pr_0000000003 to one line of text.\n  YAML reads \"Reply\" as a value that is not a string."},
		{v2With(t, "        picked_by: pr_0000000002\n", "        picked_by: !!int pr_0000000002\n"), "Set picked_by in start_stage of process pr_0000000001 to a process id, or remove it.\n  YAML reads picked_by, \"pr_0000000002\", as a value that is not a string."},
		{v2With(t, "        from: [st_0000000002]\n", "        from: [!!int st_0000000002]\n"), "Set entry 1 of from in start_stage of process pr_0000000001 to a stage id.\n  YAML reads entry 1 of from, \"st_0000000002\", as a value that is not a string."},
		{v2With(t, "            - workflow: draft-an-answer\n", "            - workflow: !!null draft-an-answer\n"), "Set the workflow of entry 1 in stage Answer to a workflow id.\n  YAML reads the workflow of stage Answer of process pr_0000000001, \"draft-an-answer\", as a value that is not a string."},
	} {
		e := factory(t, c.body)
		want := c.want + "\n  The file is " + filepath.Join(e.Root, "modules", "desk", exports.ProcessFileName) + "."
		if err := e.Verify(); err == nil || err.Error() != want {
			t.Errorf("%q: %v\nwant %s", c.body, err, want)
		}
	}
}

// TestVerifyChecksWhatTheSchemaCannotState is each rule of a qory.process/v2 document that
// process.schema.json cannot state: two processes or two stages with one id, a process or a
// stage in start, start_stage or then that the file does not have, a default that from
// does not list, an input of start with no entry in artifact_types or no json_schema in it,
// a key written twice, and a workflow the stack does not declare. Each
// passes the schema, and the reader refuses it fix first.
func TestVerifyChecksWhatTheSchemaCannotState(t *testing.T) {
	schema, err := jsonschema.NewCompiler().Compile("../../contracts/harness/v1/process.schema.json")
	if err != nil {
		t.Fatal(err)
	}
	const p1 = "process pr_0000000001"
	for _, c := range []struct{ body, want string }{
		{v2With(t, "    - id: pr_0000000004\n", "    - id: pr_0000000003\n"), "Give each process of process.processes a different id.\n  Entries 3 and 4 of process.processes both have the id pr_0000000003."},
		{v2With(t, "      stages: [{id: st_0000000004, name: Reply, sequence: []}]\n", "      stages: [{id: st_0000000001, name: Reply, sequence: []}]\n"), "Give each stage of the file a different id.\n  Stage Answer of process pr_0000000001 and stage Reply of process pr_0000000003 both have the id st_0000000001."},
		{v2With(t, "when: {stage_reached: {process: pr_0000000001,", "when: {stage_reached: {process: pr_000000000z,"), "Set process of start.when.stage_reached of process pr_0000000002 to a process of the file.\n  process is pr_000000000z, and no process has that id."},
		{v2With(t, "when: {stage_reached: {process: pr_0000000001,", "when: {stage_reached: {process: pr_0000000003,"), "Set stage of start.when.stage_reached of process pr_0000000002 to a stage of that process.\n  stage is st_0000000002, and process pr_0000000003 has no stage with that id."},
		{v2With(t, "        picked_by: pr_0000000002\n", "        picked_by: pr_000000000z\n"), "Set start_stage.picked_by of " + p1 + " to a process of the file.\n  picked_by is pr_000000000z, and no process has that id."},
		{v2With(t, "        from: [st_0000000002]\n", "        from: [st_0000000002, st_0000000003]\n"), "Set start_stage.from of " + p1 + " to stages of that process.\n  from has st_0000000003, and " + p1 + " has no stage with that id."},
		{v2With(t, "        default: st_0000000002\n", "        default: st_0000000001\n"), "Add the default to start_stage.from of " + p1 + ".\n  default is st_0000000001, and from does not have it."},
		{v2With(t, "changes-requested: {process: pr_0000000001, stage: st_0000000001}", "changes-requested: {process: pr_0000000001, stage: st_0000000003}"), "Set stage of then.changes-requested of process pr_0000000002 to a stage of that process.\n  stage is st_0000000003, and process pr_0000000001 has no stage with that id."},
		{v2With(t, "changes-requested: {process: pr_0000000001, stage: st_0000000001}", "changes-requested: {process: pr_000000000z, stage: st_0000000001}"), "Set process of then.changes-requested of process pr_0000000002 to a process of the file.\n  process is pr_000000000z, and no process has that id."},
		{byApplication(t, "{application: true, input: case-notes}", caseTypes), "Add case-notes to artifact_types.\n  start of process pr_0000000003 has the input case-notes, and no entry of artifact_types is called case-notes."},
		{byApplication(t, "{application: true, input: reply-draft}", caseTypes), "Set input in start of process pr_0000000003 to a type with a json_schema.\n  input is reply-draft, and its entry in artifact_types has no json_schema."},
		{v2With(t, "      round_limit: 3\n", "      round_limit: 3\n      round_limit: 4\n"), "Remove the second round_limit from entry 2 of process.processes.\n  Entry 2 of process.processes has the key round_limit twice."},
	} {
		e := factory(t, c.body)
		file := filepath.Join(e.Root, "modules", "desk", exports.ProcessFileName)
		want := c.want + "\n  The file is " + file + "."
		if err := e.Verify(); err == nil || err.Error() != want {
			t.Errorf("%q: %v\nwant %s", c.body, err, want)
		}
		if first, _, _ := strings.Cut(c.want, "\n"); len(first) > 98 {
			t.Errorf("the fix line has %d characters: %s", len(first), first)
		}
		if strings.Contains(c.body, "round_limit: 4") {
			continue // The YAML decoder of the schema check refuses a key written twice.
		}
		if err := processSchemaValid(t, schema, c.body); err != nil {
			t.Errorf("schema: %q: %v", c.body, err)
		}
	}
	// A workflow that the stack does not declare is refused for its stage and process.
	e := factory(t, v2With(t, "      stages: [{name: Reopen, sequence: [{workflow: draft-an-answer}]}]\n", "      stages: [{name: Reopen, sequence: [{workflow: send-a-survey}]}]\n"))
	file := filepath.Join(e.Root, "modules", "desk", exports.ProcessFileName)
	stackFile := filepath.Join("stacks", "support", exports.StackFileName)
	want := fmt.Sprintf("Declare send-a-survey in stack support, or remove it from stage Reopen.\n  Stage Reopen of process pr_0000000004 of %s runs send-a-survey, and stack support does not declare it under workflows.\n  The stack is in %s.", file, stackFile)
	if err := e.Verify(); err == nil || err.Error() != want {
		t.Errorf("an undeclared workflow: %v\nwant %s", err, want)
	}
	// A workflow that is no workflow id, and a stage name that is not one line of text, have
	// the process in the cause line, so the fix line stays short.
	for _, c := range []struct{ old, new, want string }{
		{"loop: {rounds: 2, body: [{workflow: check-the-tone}]}", "loop: {rounds: 2, body: [{workflow: \"\"}]}", "Set the workflow of entry 1 in the loop of entry 2 in stage Answer to a workflow id.\n  The workflow of stage Answer of process pr_0000000001 is empty."},
		{"          name: Check\n", "          name: \"Check\\nx\"\n", "Set the name of stage 2 to one line of text.\n  The name of stage 2 of process pr_0000000001 has a line break."},
	} {
		e := factory(t, v2With(t, c.old, c.new))
		file := filepath.Join(e.Root, "modules", "desk", exports.ProcessFileName)
		if err := e.Verify(); err == nil || err.Error() != c.want+"\n  The file is "+file+"." {
			t.Errorf("%v\nwant %s", err, c.want)
		}
	}
}
