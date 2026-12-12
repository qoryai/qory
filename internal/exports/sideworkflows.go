package exports

import (
	"errors"
	"fmt"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/qoryai/forager/accesskey"
	"gopkg.in/yaml.v3"
)

// SideWorkflowsFileName is the file of the side workflows that a factory module may have
// beside its [ProcessFileName]: the workflows that run on a work item when an event opens or
// a member's feedback is new, apart from the stages' sequences. The compose composes it as
// one of the module's other files.
const SideWorkflowsFileName = "side-workflows.yaml"

// SideWorkflowsSchema is the schema a side-workflows.yaml declares.
const SideWorkflowsSchema = "qory.side-workflows/v1"

// The limits of a side-workflows.yaml: the entries of the list, the characters of an id
// and of an event kind, and the range of round_limit.
const (
	maxSideWorkflows = 20
	maxSideID        = 40
	maxEventKind     = 64
	minRoundLimit    = 1
	maxRoundLimit    = 10
)

var (
	// sideID is the form of an entry's id, as side-workflows.schema.json has it.
	sideID = regexp.MustCompile(`^[a-z][a-z0-9]*(-[a-z0-9]+)*$`)
	// eventKind is the form of an event kind, as $defs/event_kind of the integration
	// contract has it.
	eventKind = regexp.MustCompile(`^[a-z][a-z0-9_]*(?:\.[a-z][a-z0-9_]*)*$`)
	// machineKey is the form of a machine type key, as side-workflows.schema.json has it.
	machineKey = regexp.MustCompile(`^[a-z][a-z0-9-]{0,63}$`)
)

// sideEntryKeys are the keys of an entry of side_workflows.
var sideEntryKeys = map[string]bool{"id": true, "workflow": true, "when": true, "round_limit": true, "machine": true, "access": true}

// notStartable are the event kinds that start no run, so no entry starts on them, each with
// the cause of its refusal.
var notStartable = map[string]string{
	"change.review_commented": "An event of kind change.review_commented starts no run.",
	"change.base_failed":      "An event of kind change.base_failed holds runs while the base's checks fail; it starts none.",
}

// verifySideWorkflows checks the side-workflows.yaml at the root of the module folder dir,
// relative to [Exports.Root], whose process.yaml is process, which [Exports.checkProcess]
// passed: nil for a folder with no such file, which has no side workflows.
func (e *Exports) verifySideWorkflows(dir string, process []byte) error {
	data, file, err := e.readSideWorkflows(dir)
	if err != nil || data == nil {
		return err
	}
	var p struct {
		Stack string `yaml:"stack"`
	}
	if err := yaml.Unmarshal(process, &p); err != nil {
		return DecodeError(filepath.Join(e.Root, dir, ProcessFileName), err)
	}
	return e.checkSideWorkflows(file, data, p.Stack)
}

// refuseLoneSideWorkflows refuses the side-workflows.yaml at the root of the module folder
// dir, relative to [Exports.Root], which has no process.yaml: a list of side workflows
// belongs to a factory. It is nil for a folder with no side-workflows.yaml.
func (e *Exports) refuseLoneSideWorkflows(dir string) error {
	data, file, err := e.readSideWorkflows(dir)
	if err != nil || data == nil {
		return err
	}
	return sideRefusal(HidePath(file), "Add "+ProcessFileName+" beside "+SideWorkflowsFileName+", or remove "+SideWorkflowsFileName+".",
		"The module has "+SideWorkflowsFileName+" and no "+ProcessFileName+".")
}

// readSideWorkflows returns the side-workflows.yaml at the root of the module folder dir,
// relative to [Exports.Root], with its path: nil data when the folder has no such file. It
// reads the file as [Exports.readProcess] reads process.yaml: a link inside the folder is
// followed, and a link that leads outside it is refused without reading its target.
func (e *Exports) readSideWorkflows(dir string) ([]byte, string, error) {
	folder := filepath.Join(e.Root, dir)
	path := filepath.Join(folder, SideWorkflowsFileName)
	root, err := os.OpenRoot(folder)
	if err != nil {
		return nil, path, HideError(err)
	}
	defer root.Close()
	info, err := root.Stat(SideWorkflowsFileName)
	if errors.Is(err, fs.ErrNotExist) || err == nil && info.IsDir() {
		return nil, path, nil
	}
	var data []byte
	if err == nil {
		data, err = root.ReadFile(SideWorkflowsFileName)
	}
	if escapes(root, err) {
		return nil, path, sideRefusal(HidePath(path), "Replace "+SideWorkflowsFileName+" with a file inside the module.", "It is a link to a place outside the module.")
	}
	if err != nil {
		return nil, path, HideError(err)
	}
	if data == nil {
		// An empty file is a file, which checkSideWorkflows refuses for its schema.
		data = []byte{}
	}
	return data, path, nil
}

// checkSideWorkflows checks data, the side-workflows.yaml at path in an exported module's
// folder, as side-workflows.schema.json has it, and what the schema cannot state: each id
// and each when appears once in the list, no entry starts on an event kind that starts no
// run, and the stack stackName declares each workflow under workflows. The error is fix
// first, with the file on the last line; for workflows the stack does not declare it has
// one refusal for each.
func (e *Exports) checkSideWorkflows(path string, data []byte, stackName string) error {
	shown := HidePath(path)
	if err := RefuseAliases(shown, data); err != nil {
		return err
	}
	// A decode into a value refuses the syntax and a key written twice, as for every file.
	var plain any
	if err := yaml.Unmarshal(data, &plain); err != nil {
		return DecodeError(shown, err)
	}
	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return DecodeError(shown, err)
	}
	top := &doc
	if doc.Kind == yaml.DocumentNode && len(doc.Content) > 0 {
		top = doc.Content[0]
	}
	if top.Kind == 0 || top.Tag == "!!null" {
		return sideRefusal(shown, "Add schema: "+SideWorkflowsSchema+" to "+SideWorkflowsFileName+".", "The file has no schema.")
	}
	if top.Kind != yaml.MappingNode {
		return sideRefusal(shown, "Set "+SideWorkflowsFileName+" to an object with schema and side_workflows.", "The file is "+nodeKind(top)+".")
	}
	for i := 0; i+1 < len(top.Content); i += 2 {
		if key := top.Content[i]; key.Kind != yaml.ScalarNode || key.Value != "schema" && key.Value != "side_workflows" {
			return sideRefusal(shown, "Remove the unknown key from "+SideWorkflowsFileName+".", "The file has the key "+scalarText(key)+", and it has only schema and side_workflows.")
		}
	}
	schema, list := value(top, "schema"), value(top, "side_workflows")
	if schema == nil {
		return sideRefusal(shown, "Add schema: "+SideWorkflowsSchema+" to "+SideWorkflowsFileName+".", "The file has no schema.")
	}
	if schema.Kind != yaml.ScalarNode || schema.Tag != "!!str" || schema.Value != SideWorkflowsSchema {
		return sideRefusal(shown, "Set schema in "+SideWorkflowsFileName+" to "+SideWorkflowsSchema+".", "schema is "+textOrKind(schema)+".")
	}
	if list == nil {
		return sideRefusal(shown, "Add side_workflows to "+SideWorkflowsFileName+", a list of at most 20 entries.", "The file has no side_workflows.")
	}
	if list.Kind != yaml.SequenceNode {
		return sideRefusal(shown, "Set side_workflows to a list of entries, each with id and when.", "side_workflows is "+nodeKind(list)+".")
	}
	if n := len(list.Content); n > maxSideWorkflows {
		return sideRefusal(shown, fmt.Sprintf("Remove entries from side_workflows until it has at most %d.", maxSideWorkflows), fmt.Sprintf("side_workflows has %d entries.", n))
	}
	ids, whens := map[string]int{}, map[string]int{}
	for i, entry := range list.Content {
		n := i + 1
		if err := checkSideEntry(shown, n, entry); err != nil {
			return err
		}
		id := value(entry, "id").Value
		if first, ok := ids[id]; ok {
			return sideRefusal(shown, fmt.Sprintf("Change the id of entry %d of side_workflows, or remove the entry.", n), fmt.Sprintf("Entries %d and %d both have the id %s; each id may appear in one entry only.", first, n, id))
		}
		ids[id] = n
		kind, when := sideWhen(entry)
		if first, ok := whens[kind+" "+when]; ok {
			return sideRefusal(shown, fmt.Sprintf("Change when of entry %d of side_workflows, or remove the entry.", n), fmt.Sprintf("Entries %d and %d both have when {%s: %s}; each when may appear in one entry only.", first, n, kind, when))
		}
		whens[kind+" "+when] = n
		if kind == "event" && notStartable[when] != "" {
			return sideRefusal(shown, fmt.Sprintf("Remove entry %d of side_workflows, or set its event to a kind that starts a run.", n), notStartable[when])
		}
	}
	return e.checkSideWorkflowsDeclared(shown, stackName, list)
}

// checkSideEntry checks entry, entry n of side_workflows in the side-workflows.yaml shown,
// as $defs entry of side-workflows.schema.json has it.
func checkSideEntry(shown string, n int, entry *yaml.Node) error {
	at := fmt.Sprintf("entry %d of side_workflows", n)
	if entry.Kind != yaml.MappingNode {
		return sideRefusal(shown, "Set "+at+" to an object with id and when.", capital(at)+" is "+nodeKind(entry)+".")
	}
	for k := 0; k+1 < len(entry.Content); k += 2 {
		if key := entry.Content[k]; key.Kind != yaml.ScalarNode || !sideEntryKeys[key.Value] {
			return sideRefusal(shown, "Remove the unknown key from "+at+".", capital(at)+" has the key "+scalarText(key)+", and an entry has only id, when, workflow, round_limit, machine and access.")
		}
	}
	id := value(entry, "id")
	switch {
	case id == nil:
		return sideRefusal(shown, "Add id to "+at+", such as fix-failed-checks.", capital(at)+" has no id.")
	case !isText(id) || !sideID.MatchString(id.Value) || utf8.RuneCountInString(id.Value) > maxSideID:
		return sideRefusal(shown, "Set id of "+at+" to lower-case words and hyphens, such as fix-failed-checks.",
			fmt.Sprintf("id is %s; an id has lower-case letters, digits and single hyphens, starts with a letter, and has at most %d characters.", textOrKind(id), maxSideID))
	}
	if err := checkSideWhen(shown, at, value(entry, "when")); err != nil {
		return err
	}
	workflow := value(entry, "workflow")
	if kind, _ := sideWhen(entry); workflow == nil && kind != "event" {
		return sideRefusal(shown, "Add workflow to "+at+", a workflow the stack declares.", "Only an entry whose when is an event may leave out workflow.")
	}
	if workflow != nil {
		if why := badWorkflow(workflow); why != "" {
			return sideRefusal(shown, "Set workflow of "+at+" to a workflow id.", "The workflow "+why+".")
		}
	}
	if limit := value(entry, "round_limit"); limit != nil && !roundLimit(limit) {
		got := nodeKind(limit)
		if limit.Tag == "!!int" || limit.Tag == "!!float" {
			got = Value(limit.Value, false)
		}
		return sideRefusal(shown, fmt.Sprintf("Set round_limit of %s to a whole number from %d to %d.", at, minRoundLimit, maxRoundLimit), "round_limit is "+got+".")
	}
	if machine := value(entry, "machine"); machine != nil && (!isText(machine) || !machineKey.MatchString(machine.Value)) {
		return sideRefusal(shown, "Set machine of "+at+" to a machine type key, such as large.",
			"machine is "+textOrKind(machine)+"; a key has lower-case letters, digits and hyphens, starts with a letter, and has at most 64 characters.")
	}
	if access := value(entry, "access"); access != nil && (!isText(access) || access.Value != "read" && access.Value != "write-no-push") {
		return sideRefusal(shown, "Set access of "+at+" to read or write-no-push, or remove it.", "access is "+textOrKind(access)+"; an entry can only lower the stack's access to read or write-no-push.")
	}
	return nil
}

// checkSideWhen checks when, the when of the entry at of side_workflows in the
// side-workflows.yaml shown: an object with exactly one key, event with an event kind, or
// feedback with the value new.
func checkSideWhen(shown, at string, when *yaml.Node) error {
	fix := "Set when of " + at + " to {event: <kind>} or {feedback: new}."
	switch {
	case when == nil:
		return sideRefusal(shown, "Add when to "+at+": {event: <kind>} or {feedback: new}.", capital(at)+" has no when.")
	case when.Kind != yaml.MappingNode:
		return sideRefusal(shown, fix, "when of "+at+" is "+nodeKind(when)+".")
	case len(when.Content) != 2:
		return sideRefusal(shown, fix, fmt.Sprintf("when takes exactly one key, and when of %s has %d.", at, len(when.Content)/2))
	}
	key, val := when.Content[0], when.Content[1]
	switch {
	case key.Kind == yaml.ScalarNode && key.Value == "event":
		if !isText(val) || !eventKind.MatchString(val.Value) || utf8.RuneCountInString(val.Value) > maxEventKind {
			return sideRefusal(shown, "Set the event of "+at+" to an event kind, such as case.replied.",
				fmt.Sprintf("The event is %s; a kind is groups of lower-case letters, digits and underscores, each starting with a letter, joined by dots, at most %d characters.", textOrKind(val), maxEventKind))
		}
	case key.Kind == yaml.ScalarNode && key.Value == "feedback":
		if !isText(val) || val.Value != "new" {
			return sideRefusal(shown, "Set feedback in when of "+at+" to new.", "feedback is "+textOrKind(val)+".")
		}
	default:
		return sideRefusal(shown, fix, "when of "+at+" has the key "+scalarText(key)+".")
	}
	return nil
}

// sideWhen is the key and the value of the when of entry, which [checkSideEntry] passed.
func sideWhen(entry *yaml.Node) (string, string) {
	when := value(entry, "when")
	if when == nil || when.Kind != yaml.MappingNode || len(when.Content) != 2 {
		return "", ""
	}
	return when.Content[0].Value, when.Content[1].Value
}

// checkSideWorkflowsDeclared checks that the stack stackName declares each workflow of
// list, the side_workflows of the side-workflows.yaml shown, under workflows in its
// qory-stack.yaml, as [Exports.checkWorkflows] checks a stage's. The error has one refusal
// for each workflow the stack does not declare.
func (e *Exports) checkSideWorkflowsDeclared(shown, stackName string, list *yaml.Node) error {
	dir, _ := e.Stack(stackName)
	stackFile := filepath.Join(dir, StackFileName)
	declared, err := e.stackWorkflows(stackFile)
	if err != nil {
		return err
	}
	stack := accesskey.ShownName(stackName, false)
	var lines []string
	for i, entry := range list.Content {
		w := value(entry, "workflow")
		if w == nil || declared[w.Value] {
			continue
		}
		workflow := accesskey.ShownName(w.Value, false)
		change := "change"
		if kind, _ := sideWhen(entry); kind == "event" {
			// Only an event entry may leave out workflow.
			change = "change or remove"
		}
		lines = append(lines, Errorf("Declare %s in stack %s, or %s the workflow of entry %d.\n  Entry %d of %s runs %s, and stack %s does not declare it under workflows.\n  The stack is in %s.",
			workflow, stack, change, i+1, i+1, shown, workflow, stack, HidePath(stackFile)).Error())
	}
	if len(lines) > 0 {
		return errors.New(strings.Join(lines, "\n"))
	}
	return nil
}

// textOrKind is the value n for a message: a string quoted, as [Value] prints it, and any
// other value by its kind, so null, true or a value with a YAML tag such as !foo does not
// read as the text it is written with.
func textOrKind(n *yaml.Node) string {
	switch {
	case isText(n):
		return scalarText(n)
	case n.Kind == yaml.ScalarNode && !strings.HasPrefix(n.Tag, "!!"):
		return "a value with a YAML tag"
	}
	return nodeKind(n)
}

// isText reports whether n is a string scalar.
func isText(n *yaml.Node) bool {
	return n.Kind == yaml.ScalarNode && n.Tag == "!!str"
}

// roundLimit reports whether n is a whole number from [minRoundLimit] to [maxRoundLimit].
// A number is judged by its value, so 3.0 is 3, as a JSON Schema judges it.
func roundLimit(n *yaml.Node) bool {
	if n.Kind != yaml.ScalarNode || n.Tag != "!!int" && n.Tag != "!!float" {
		return false
	}
	var f float64
	if n.Decode(&f) != nil || f != math.Trunc(f) {
		return false
	}
	return f >= minRoundLimit && f <= maxRoundLimit
}

// sideRefusal is a refusal of the side-workflows.yaml shown, fix first: the fix, the cause,
// and the file on the last line, so the first line stays within 100 characters whatever
// the path.
func sideRefusal(shown, fix, cause string) error {
	return Errorf("%s\n  %s\n  The file is %s.", fix, cause, shown)
}
