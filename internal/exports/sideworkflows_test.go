package exports_test

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"gopkg.in/yaml.v3"

	"github.com/qoryai/qory/internal/exports"
)

// sideWorkflows is a valid side-workflows.yaml for the factory of process: an event entry
// and a feedback entry that run workflows the stack support declares, and an event entry
// with no workflow.
const sideWorkflows = `schema: qory.side-workflows/v1
side_workflows:
  - id: answer-a-reply
    workflow: draft-an-answer
    when: {event: case.replied}
  - id: check-again
    workflow: check-the-tone
    when: {feedback: new}
    round_limit: 2
    machine: large
    access: read
  - id: note-a-reopen
    when: {event: case.reopened}
`

// sideFactory is factory with the process process and, beside it, the side-workflows.yaml
// body; it returns the exports read and the path of the side-workflows.yaml.
func sideFactory(t *testing.T, root, body string) (*exports.Exports, string) {
	t.Helper()
	e := factoryIn(t, root, process)
	file := filepath.Join(e.Root, "modules", "desk", exports.SideWorkflowsFileName)
	if err := os.WriteFile(file, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return e, file
}

// sideSchema is side-workflows.schema.json compiled.
func sideSchema(t *testing.T) *jsonschema.Schema {
	t.Helper()
	schema, err := jsonschema.NewCompiler().Compile("../../contracts/harness/v1/side-workflows.schema.json")
	if err != nil {
		t.Fatal(err)
	}
	return schema
}

// sideSchemaPasses reports whether the YAML body passes schema, as JSON.
func sideSchemaPasses(t *testing.T, schema *jsonschema.Schema, body string) bool {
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
	return schema.Validate(doc) == nil
}

// entries is a side-workflows.yaml with n event entries, each with its id and its kind.
func entries(n int) string {
	var b strings.Builder
	b.WriteString("schema: qory.side-workflows/v1\nside_workflows:\n")
	for i := 1; i <= n; i++ {
		fmt.Fprintf(&b, "  - {id: e%d, when: {event: k%d}}\n", i, i)
	}
	return b.String()
}

// withEntry is sideWorkflows with the entry, written in flow style, added at the end.
func withEntry(entry string) string { return sideWorkflows + "  - " + entry + "\n" }

// TestVerifyPassesWithoutSideWorkflows is a factory with no side-workflows.yaml, which has
// no side workflows, and one with a valid file: both pass.
func TestVerifyPassesWithoutSideWorkflows(t *testing.T) {
	if err := factory(t, process).Verify(); err != nil {
		t.Errorf("no side-workflows.yaml: %v", err)
	}
	e, _ := sideFactory(t, t.TempDir(), sideWorkflows)
	if err := e.Verify(); err != nil {
		t.Errorf("a valid side-workflows.yaml: %v", err)
	}
}

// TestVerifyRefusesSideWorkflowsWithoutProcess is a module with a side-workflows.yaml and
// no process.yaml: the file is refused fix first, with the file on the last line.
func TestVerifyRefusesSideWorkflowsWithoutProcess(t *testing.T) {
	e, file := sideFactory(t, t.TempDir(), sideWorkflows)
	if err := os.Remove(filepath.Join(filepath.Dir(file), exports.ProcessFileName)); err != nil {
		t.Fatal(err)
	}
	want := "Add process.yaml beside side-workflows.yaml, or remove side-workflows.yaml.\n  The module has side-workflows.yaml and no process.yaml.\n  The file is " + file + "."
	if err := e.Verify(); err == nil || err.Error() != want {
		t.Errorf("%v\nwant:\n%s", err, want)
	}
}

// TestSideWorkflowsSchemaMatchesTheReader keeps side-workflows.schema.json and the reader
// in step: each document is accepted or refused by both.
func TestSideWorkflowsSchemaMatchesTheReader(t *testing.T) {
	schema := sideSchema(t)
	for _, c := range []struct {
		body  string
		valid bool
	}{
		{sideWorkflows, true},
		{"schema: qory.side-workflows/v1\nside_workflows: []\n", true},
		{entries(20), true},
		{entries(21), false},
		{"", false},
		{"[a]\n", false},
		{"side_workflows: []\n", false},
		{"schema: qory.side-workflows/v2\nside_workflows: []\n", false},
		{"schema: ~\nside_workflows: []\n", false},
		{"schema: qory.side-workflows/v1\n", false},
		{"schema: qory.side-workflows/v1\nside_workflows: {}\n", false},
		{"schema: qory.side-workflows/v1\nside_workflows: ~\n", false},
		{sideWorkflows + "owner: acme\n", false},
		{withEntry("fix-checks"), false},
		{withEntry("{id: fix-checks, when: {event: change.checks_failed}, owner: acme}"), false},
		{withEntry("{id: fix-checks, when: {event: change.checks_failed}, stage: st_0000000001}"), false},
		{withEntry("{when: {event: change.checks_failed}}"), false},
		{withEntry("{id: Fix, when: {event: change.checks_failed}}"), false},
		{withEntry("{id: fix--checks, when: {event: change.checks_failed}}"), false},
		{withEntry("{id: fix-, when: {event: change.checks_failed}}"), false},
		{withEntry("{id: 1fix, when: {event: change.checks_failed}}"), false},
		{withEntry("{id: 123, when: {event: change.checks_failed}}"), false},
		{withEntry("{id: true, when: {event: change.checks_failed}}"), false},
		{withEntry("{id: fix-checks, when: {event: true}}"), false},
		{withEntry("{id: fix-checks, when: {event: change.checks_failed}, machine: true}"), false},
		{"schema: qory.side-workflows/v1\nside_workflows:\n  - {id: triage, workflow: draft-an-answer, when: {feedback: new}}\n  - {id: on-new, when: {event: new}}\n", true},
		{withEntry("{id: " + strings.Repeat("a", 40) + ", when: {event: change.checks_failed}}"), true},
		{withEntry("{id: " + strings.Repeat("a", 41) + ", when: {event: change.checks_failed}}"), false},
		{withEntry("{id: fix-checks}"), false},
		{withEntry("{id: fix-checks, when: ~}"), false},
		{withEntry("{id: fix-checks, when: change.checks_failed}"), false},
		{withEntry("{id: fix-checks, when: {}}"), false},
		{withEntry("{id: fix-checks, workflow: draft-an-answer, when: {event: change.checks_failed, feedback: new}}"), false},
		{withEntry("{id: fix-checks, when: {track: fast}}"), false},
		{withEntry("{id: fix-checks, when: {event: Change.checks_failed}}"), false},
		{withEntry("{id: fix-checks, when: {event: change..checks_failed}}"), false},
		{withEntry("{id: fix-checks, when: {event: change.checks_failed.}}"), false},
		{withEntry("{id: fix-checks, when: {event: change.1checks}}"), false},
		{withEntry("{id: fix-checks, when: {event: change-checks}}"), false},
		{withEntry("{id: fix-checks, when: {event: 3}}"), false},
		{withEntry("{id: fix-checks, when: {event: a" + strings.Repeat("b", 63) + "}}"), true},
		{withEntry("{id: fix-checks, when: {event: a" + strings.Repeat("b", 64) + "}}"), false},
		{withEntry("{id: fix-checks, when: {event: change.checks_failed}}"), true},
		{withEntry("{id: fix-checks, workflow: draft-an-answer, when: {event: change.checks_failed}}"), true},
		{"schema: qory.side-workflows/v1\nside_workflows:\n  - {id: triage, when: {feedback: new}}\n", false},
		{"schema: qory.side-workflows/v1\nside_workflows:\n  - {id: triage, workflow: draft-an-answer, when: {feedback: old}}\n", false},
		{"schema: qory.side-workflows/v1\nside_workflows:\n  - {id: triage, workflow: draft-an-answer, when: {feedback: true}}\n", false},
		{withEntry("{id: fix-checks, workflow: \"\", when: {event: change.checks_failed}}"), false},
		{withEntry("{id: fix-checks, workflow: \" \", when: {event: change.checks_failed}}"), false},
		{withEntry("{id: fix-checks, workflow: ~, when: {event: change.checks_failed}}"), false},
		{withEntry("{id: fix-checks, workflow: 123, when: {event: change.checks_failed}}"), false},
		{withEntry("{id: fix-checks, workflow: [a], when: {event: change.checks_failed}}"), false},
		{withEntry("{id: fix-checks, workflow: \"a\\nb\", when: {event: change.checks_failed}}"), false},
		{withEntry("{id: fix-checks, workflow: \"a\\u200bb\", when: {event: change.checks_failed}}"), false},
		{withEntry("{id: fix-checks, when: {event: change.checks_failed}, round_limit: 1}"), true},
		{withEntry("{id: fix-checks, when: {event: change.checks_failed}, round_limit: 10}"), true},
		{withEntry("{id: fix-checks, when: {event: change.checks_failed}, round_limit: 3.0}"), true},
		{withEntry("{id: fix-checks, when: {event: change.checks_failed}, round_limit: 0}"), false},
		{withEntry("{id: fix-checks, when: {event: change.checks_failed}, round_limit: 11}"), false},
		{withEntry("{id: fix-checks, when: {event: change.checks_failed}, round_limit: 2.5}"), false},
		{withEntry("{id: fix-checks, when: {event: change.checks_failed}, round_limit: \"3\"}"), false},
		{withEntry("{id: fix-checks, when: {event: change.checks_failed}, round_limit: true}"), false},
		{withEntry("{id: fix-checks, when: {event: change.checks_failed}, round_limit: ~}"), false},
		{withEntry("{id: fix-checks, when: {event: change.checks_failed}, machine: default}"), true},
		{withEntry("{id: fix-checks, when: {event: change.checks_failed}, machine: a" + strings.Repeat("b", 63) + "}"), true},
		{withEntry("{id: fix-checks, when: {event: change.checks_failed}, machine: a" + strings.Repeat("b", 64) + "}"), false},
		{withEntry("{id: fix-checks, when: {event: change.checks_failed}, machine: Large}"), false},
		{withEntry("{id: fix-checks, when: {event: change.checks_failed}, machine: 3}"), false},
		{withEntry("{id: fix-checks, when: {event: change.checks_failed}, access: write}"), false},
		{withEntry("{id: fix-checks, when: {event: change.checks_failed}, access: ~}"), false},
		{withEntry("{id: fix-checks, when: {event: change.checks_failed}, access: write-no-push}"), true},
		{withEntry("{id: fix-checks, when: {event: change.checks_failed}, access: 3}"), false},
	} {
		if got := sideSchemaPasses(t, schema, c.body); got != c.valid {
			t.Errorf("schema: %q valid=%v, want %v", c.body, got, c.valid)
		}
		e, _ := sideFactory(t, t.TempDir(), c.body)
		if err := e.Verify(); (err == nil) != c.valid {
			t.Errorf("reader: %q valid=%v err=%v", c.body, c.valid, err)
		}
	}
}

// TestVerifyRefusesSideWorkflowsFixFirst is each refusal of a side-workflows.yaml that
// the schema states too: the fix, the cause, and the file on the last line.
func TestVerifyRefusesSideWorkflowsFixFirst(t *testing.T) {
	const top = "schema: qory.side-workflows/v1\nside_workflows:\n"
	for _, c := range []struct{ body, fix, cause string }{
		{"", "Add schema: qory.side-workflows/v1 to side-workflows.yaml.", "The file has no schema."},
		{"[a]\n", "Set side-workflows.yaml to an object with schema and side_workflows.", "The file is a list."},
		{sideWorkflows + "owner: acme\n", "Remove the unknown key from side-workflows.yaml.", `The file has the key "owner", and it has only schema and side_workflows.`},
		{"side_workflows: []\n", "Add schema: qory.side-workflows/v1 to side-workflows.yaml.", "The file has no schema."},
		{"schema: qory.side-workflows/v2\nside_workflows: []\n", "Set schema in side-workflows.yaml to qory.side-workflows/v1.", `schema is "qory.side-workflows/v2".`},
		{"schema: qory.side-workflows/v1\n", "Add side_workflows to side-workflows.yaml, a list of at most 20 entries.", "The file has no side_workflows."},
		{top[:len(top)-1] + " {}\n", "Set side_workflows to a list of entries, each with id and when.", "side_workflows is an object."},
		{entries(21), "Remove entries from side_workflows until it has at most 20.", "side_workflows has 21 entries."},
		{withEntry("fix-checks"), "Set entry 4 of side_workflows to an object with id and when.", "Entry 4 of side_workflows is a string."},
		{withEntry("{id: fix-checks, when: {event: change.checks_failed}, stage: st_0000000001}"), "Remove the unknown key from entry 4 of side_workflows.",
			`Entry 4 of side_workflows has the key "stage", and an entry has only id, when, workflow, round_limit, machine and access.`},
		{withEntry("{when: {event: change.checks_failed}}"), "Add id to entry 4 of side_workflows, such as fix-failed-checks.", "Entry 4 of side_workflows has no id."},
		{withEntry("{id: Fix, when: {event: change.checks_failed}}"), "Set id of entry 4 of side_workflows to lower-case words and hyphens, such as fix-failed-checks.",
			`id is "Fix"; an id has lower-case letters, digits and single hyphens, starts with a letter, and has at most 40 characters.`},
		{withEntry("{id: ~, when: {event: change.checks_failed}}"), "Set id of entry 4 of side_workflows to lower-case words and hyphens, such as fix-failed-checks.",
			"id is null; an id has lower-case letters, digits and single hyphens, starts with a letter, and has at most 40 characters."},
		{withEntry("{id: true, when: {event: change.checks_failed}}"), "Set id of entry 4 of side_workflows to lower-case words and hyphens, such as fix-failed-checks.",
			"id is a boolean; an id has lower-case letters, digits and single hyphens, starts with a letter, and has at most 40 characters."},
		{withEntry("{id: !foo fix-checks, when: {event: change.checks_failed}}"), "Set id of entry 4 of side_workflows to lower-case words and hyphens, such as fix-failed-checks.",
			"id is a value with a YAML tag; an id has lower-case letters, digits and single hyphens, starts with a letter, and has at most 40 characters."},
		{withEntry("{id: fix-checks, when: {event: true}}"), "Set the event of entry 4 of side_workflows to an event kind, such as case.replied.",
			"The event is a boolean; a kind is groups of lower-case letters, digits and underscores, each starting with a letter, joined by dots, at most 64 characters."},
		{"schema: 3\nside_workflows: []\n", "Set schema in side-workflows.yaml to qory.side-workflows/v1.", "schema is a number."},
		{withEntry("{id: fix-checks}"), "Add when to entry 4 of side_workflows: {event: <kind>} or {feedback: new}.", "Entry 4 of side_workflows has no when."},
		{withEntry("{id: fix-checks, when: change.checks_failed}"), "Set when of entry 4 of side_workflows to {event: <kind>} or {feedback: new}.", "when of entry 4 of side_workflows is a string."},
		{withEntry("{id: fix-checks, when: {}}"), "Set when of entry 4 of side_workflows to {event: <kind>} or {feedback: new}.", "when takes exactly one key, and when of entry 4 of side_workflows has 0."},
		{withEntry("{id: fix-checks, when: {track: fast}}"), "Set when of entry 4 of side_workflows to {event: <kind>} or {feedback: new}.", `when of entry 4 of side_workflows has the key "track".`},
		{withEntry("{id: fix-checks, when: {event: Change.failed}}"), "Set the event of entry 4 of side_workflows to an event kind, such as case.replied.",
			`The event is "Change.failed"; a kind is groups of lower-case letters, digits and underscores, each starting with a letter, joined by dots, at most 64 characters.`},
		{top + "  - {id: triage, workflow: draft-an-answer, when: {feedback: old}}\n", "Set feedback in when of entry 1 of side_workflows to new.", `feedback is "old".`},
		{top + "  - {id: triage, when: {feedback: new}}\n", "Add workflow to entry 1 of side_workflows, a workflow the stack declares.", "Only an entry whose when is an event may leave out workflow."},
		{withEntry("{id: fix-checks, workflow: \"\", when: {event: change.checks_failed}}"), "Set workflow of entry 4 of side_workflows to a workflow id.", "The workflow is empty."},
		{withEntry("{id: fix-checks, when: {event: change.checks_failed}, round_limit: 11}"), "Set round_limit of entry 4 of side_workflows to a whole number from 1 to 10.", "round_limit is 11."},
		{withEntry("{id: fix-checks, when: {event: change.checks_failed}, round_limit: \"3\"}"), "Set round_limit of entry 4 of side_workflows to a whole number from 1 to 10.", "round_limit is a string."},
		{withEntry("{id: fix-checks, when: {event: change.checks_failed}, round_limit: true}"), "Set round_limit of entry 4 of side_workflows to a whole number from 1 to 10.", "round_limit is a boolean."},
		// A value with the tag !!bool that is no boolean fails the decode of the whole file, so
		// no refusal of round_limit or of a text calls it a boolean.
		{withEntry("{id: fix-checks, when: {event: change.checks_failed}, round_limit: !!bool yes}"), "Correct side-workflows.yaml.", "Cannot decode !!str `yes` as a !!bool."},
		{withEntry("{id: !!bool yes, when: {event: change.checks_failed}}"), "Correct side-workflows.yaml.", "Cannot decode !!str `yes` as a !!bool."},
		{withEntry("{id: fix-checks, when: {event: change.checks_failed}, machine: Large}"), "Set machine of entry 4 of side_workflows to a machine type key, such as large.",
			`machine is "Large"; a key has lower-case letters, digits and hyphens, starts with a letter, and has at most 64 characters.`},
		{withEntry("{id: fix-checks, when: {event: change.checks_failed}, machine: true}"), "Set machine of entry 4 of side_workflows to a machine type key, such as large.",
			"machine is a boolean; a key has lower-case letters, digits and hyphens, starts with a letter, and has at most 64 characters."},
		{withEntry("{id: fix-checks, when: {event: change.checks_failed}, access: ~}"), "Set access of entry 4 of side_workflows to read or write-no-push, or remove it.",
			"access is null; an entry can only lower the stack's access to read or write-no-push."},
		{withEntry("{id: fix-checks, when: {event: change.checks_failed}, access: 3}"), "Set access of entry 4 of side_workflows to read or write-no-push, or remove it.",
			"access is a number; an entry can only lower the stack's access to read or write-no-push."},
		{withEntry("{id: fix-checks, when: {event: change.checks_failed}, access: write}"), "Set access of entry 4 of side_workflows to read or write-no-push, or remove it.",
			`access is "write"; an entry can only lower the stack's access to read or write-no-push.`},
	} {
		e, file := sideFactory(t, t.TempDir(), c.body)
		want := c.fix + "\n  " + c.cause + "\n  The file is " + file + "."
		if err := e.Verify(); err == nil || err.Error() != want {
			t.Errorf("%q: %v\nwant:\n%s", c.body, err, want)
		}
	}
}

// TestVerifyRefusesWhatTheSideWorkflowsSchemaCannotState is a duplicate id, a duplicate
// when, an event kind that starts no run, and workflows the stack does not declare: the
// schema passes each document, and the reader refuses it fix first. A key written twice
// is refused as in every file.
func TestVerifyRefusesWhatTheSideWorkflowsSchemaCannotState(t *testing.T) {
	schema := sideSchema(t)
	stackFile := filepath.Join("stacks", "support", exports.StackFileName)
	for _, c := range []struct {
		body string
		want func(file string) string
	}{
		{withEntry("{id: check-again, when: {event: change.checks_failed}}"), func(file string) string {
			return "Change the id of entry 4 of side_workflows, or remove the entry.\n  Entries 2 and 4 both have the id check-again; each id may appear in one entry only.\n  The file is " + file + "."
		}},
		{withEntry("{id: fix-checks, when: {event: case.replied}}"), func(file string) string {
			return "Change when of entry 4 of side_workflows, or remove the entry.\n  Entries 1 and 4 both have when {event: case.replied}; each when may appear in one entry only.\n  The file is " + file + "."
		}},
		{withEntry("{id: triage-again, workflow: draft-an-answer, when: {feedback: new}}"), func(file string) string {
			return "Change when of entry 4 of side_workflows, or remove the entry.\n  Entries 2 and 4 both have when {feedback: new}; each when may appear in one entry only.\n  The file is " + file + "."
		}},
		{withEntry("{id: answer-comments, workflow: draft-an-answer, when: {event: change.review_commented}}"), func(file string) string {
			return "Remove entry 4 of side_workflows, or set its event to a kind that starts a run.\n  An event of kind change.review_commented starts no run.\n  The file is " + file + "."
		}},
		{withEntry("{id: fix-base, when: {event: change.base_failed}}"), func(file string) string {
			return "Remove entry 4 of side_workflows, or set its event to a kind that starts a run.\n  An event of kind change.base_failed holds runs while the base's checks fail; it starts none.\n  The file is " + file + "."
		}},
		{"schema: qory.side-workflows/v1\nside_workflows:\n  - {id: a, workflow: draft-an-answer, when: {event: case.replied}}\n  - {id: b, when: {event: case.reopened}}\n" +
			"  - {id: c, workflow: check-the-tone, when: {event: case.moved}}\n" +
			"  - {id: send, workflow: send-a-reply, when: {event: case.closed}}\n  - {id: close, workflow: close-a-ticket, when: {event: case.reopened.twice}}\n" +
			"  - {id: escalate, workflow: hand-over, when: {feedback: new}}\n", func(file string) string {
			return "Declare send-a-reply in stack support, or change or remove the workflow of entry 4.\n" +
				"  Entry 4 of " + file + " runs send-a-reply, and stack support does not declare it under workflows.\n" +
				"  The stack is in " + stackFile + ".\n" +
				"Declare close-a-ticket in stack support, or change or remove the workflow of entry 5.\n" +
				"  Entry 5 of " + file + " runs close-a-ticket, and stack support does not declare it under workflows.\n" +
				"  The stack is in " + stackFile + ".\n" +
				"Declare hand-over in stack support, or change the workflow of entry 6.\n" +
				"  Entry 6 of " + file + " runs hand-over, and stack support does not declare it under workflows.\n" +
				"  The stack is in " + stackFile + "."
		}},
	} {
		if !sideSchemaPasses(t, schema, c.body) {
			t.Errorf("schema: %q failed; want it to pass", c.body)
		}
		e, file := sideFactory(t, t.TempDir(), c.body)
		if err := e.Verify(); err == nil || err.Error() != c.want(file) {
			t.Errorf("%q: %v\nwant:\n%s", c.body, err, c.want(file))
		}
	}
	e, _ := sideFactory(t, t.TempDir(), "schema: qory.side-workflows/v1\nschema: qory.side-workflows/v1\nside_workflows: []\n")
	if err := e.Verify(); err == nil || !strings.HasPrefix(err.Error(), "Remove the key that is written twice.\n") {
		t.Errorf("a key written twice: %v", err)
	}
}

// TestVerifyKeepsTheSideWorkflowsFixLineShort is a refusal of a side-workflows.yaml under
// a long path, and of an undeclared workflow with a long name: the first line has at most
// 100 characters, and the path is below it.
func TestVerifyKeepsTheSideWorkflowsFixLineShort(t *testing.T) {
	long := "w" + strings.Repeat("x", 90)
	for name, body := range map[string]string{
		"a schema missing":        "side_workflows: []\n",
		"an id twice":             withEntry("{id: check-again, when: {event: change.checks_failed}}"),
		"a kind that starts none": withEntry("{id: fix-base, when: {event: change.base_failed}}"),
		"an undeclared workflow":  withEntry("{id: send, workflow: " + long + ", when: {event: case.closed}}"),
	} {
		root := filepath.Join(t.TempDir(), strings.Repeat("d", 150))
		e, _ := sideFactory(t, root, body)
		err := e.Verify()
		if err == nil {
			t.Errorf("%s: no refusal", name)
			continue
		}
		lines := strings.Split(err.Error(), "\n")
		if n := utf8.RuneCountInString(lines[0]); n > 100 {
			t.Errorf("%s: the first line has %d characters, past 100: %s", name, n, lines[0])
		}
		if strings.Contains(lines[0], root) || !strings.Contains(err.Error(), root) {
			t.Errorf("%s: want the path below the first line: %v", name, err)
		}
		if name == "an undeclared workflow" && !strings.Contains(err.Error(), long) {
			t.Errorf("%s: no line has the whole name: %v", name, err)
		}
	}
}

// TestVerifyRefusesASideWorkflowsLinkOutside is a side-workflows.yaml that is a link to a
// file outside the module's folder, by an absolute path and by a relative one: each is
// refused fix first, and no line contains the target's content or its path. A link to a
// file inside the folder is read as the file, and a link inside the folder to a file that
// is not there is no side-workflows.yaml.
func TestVerifyRefusesASideWorkflowsLinkOutside(t *testing.T) {
	e, file := sideFactory(t, t.TempDir(), sideWorkflows)
	folder := filepath.Dir(file)
	outside := filepath.Join(t.TempDir(), "elsewhere.yaml")
	if err := os.WriteFile(outside, []byte("owner: TARGET-CONTENT\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	link := func(target string) {
		t.Helper()
		if err := os.Remove(file); err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
		if err := os.Symlink(target, file); err != nil {
			t.Fatal(err)
		}
	}
	want := "Replace side-workflows.yaml with a file inside the module.\n  It is a link to a place outside the module.\n  The file is " + file + "."
	for _, target := range []string{outside, "../../../gone.yaml", "/gone.yaml"} {
		link(target)
		err := e.Verify()
		if err == nil || err.Error() != want {
			t.Errorf("a link to %s: %v\nwant %s", target, err, want)
		}
		if err != nil && (strings.Contains(err.Error(), "TARGET-CONTENT") || strings.Contains(err.Error(), "elsewhere") || strings.Contains(err.Error(), "gone")) {
			t.Errorf("a link to %s: the refusal contains the target: %v", target, err)
		}
	}
	if err := os.WriteFile(filepath.Join(folder, "real.yaml"), []byte(sideWorkflows), 0o644); err != nil {
		t.Fatal(err)
	}
	link("real.yaml")
	if err := e.Verify(); err != nil {
		t.Errorf("a link inside the module: %v", err)
	}
	link("missing.yaml")
	if err := e.Verify(); err != nil {
		t.Errorf("a dangling link inside the module: %v", err)
	}
}
