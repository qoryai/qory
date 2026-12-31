package exports

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"github.com/qoryai/forager/accesskey"
	"github.com/qoryai/integrations/contracts"
	"github.com/santhosh-tekuri/jsonschema/v6"
	"gopkg.in/yaml.v3"

	"github.com/qoryai/qory/internal/primitives"
	"github.com/qoryai/qory/internal/runapi"
)

// ProcessFileName is the process template a factory module has at its folder root: the
// texts, the workspace type, the stack and the process that a workspace made from it
// starts with. The compose composes it as one of the module's other files.
const ProcessFileName = "process.yaml"

// ProcessSchema is the schema the process document in a process.yaml declares: every
// process of the workspace, each with its stages and what starts it.
const ProcessSchema = "qory.process/v2"

// ProcessSchemaV1 is the schema of a process document with the stages of one process,
// which qory reads as one process that starts at take in.
const ProcessSchemaV1 = "qory.process/v1"

// The limits of a process template's texts, in characters, and of its description in
// words.
const (
	maxProcessName        = 60
	maxProcessSummary     = 200
	maxProcessDescription = 1200
	maxDescriptionWords   = 80
)

// processFile is a process.yaml as written: the texts a list of templates shows, the
// workspace type, the stack of the same repository its workflows run on, the process
// document, and optionally the target of the runs, the artifact types the workspaces use
// and the schema of a run's type settings. In the document, qory checks the schema, the
// processes as [checkDocumentV2], [checkStartInput] and [checkPlaces] have them, or the
// stages of a qory.process/v1 document as [checkDocumentV1] has them, that each workflow
// of a stage is a non-empty string of one line that the stack declares, that each stage
// name has no line break or other control character, that each stage's outputs are as
// [checkOutputs] has them, that each hands_over is true or false, and the stage ids and
// work_stage as [checkStageIDs] has them, and checks nothing else in it. In
// artifact_types, qory checks each entry as [checkArtifactType] has it, target as
// [checkTarget] has it, and type_settings as [checkTypeSettings] has it.
//
//	apiVersion: qory.dev/v1alpha1
//	name: Support desk
//	summary: Agents draft answers to support tickets.
//	description: An agent drafts each answer, and a person checks it.
//	type: customer-care
//	stack: support
//	target: {kind: repository, required: true}
//	process:
//	  schema: qory.process/v2
//	  processes:
//	    - id: pr_0000000001
//	      name: Answer
//	      start: {take_in: true}
//	      stages: [{name: Answer, sequence: [{workflow: draft-an-answer}]}]
//	artifact_types:
//	  - name: reply-draft
//	    base_view: document
//	    size_limit: 65536
//	    max_files: 1
//	type_settings:
//	  json_schema: {type: object, properties: {tone: {enum: [formal, friendly]}}}
type processFile struct {
	APIVersion    string    `yaml:"apiVersion"`
	Name          string    `yaml:"name"`
	Summary       string    `yaml:"summary"`
	Description   string    `yaml:"description"`
	Type          string    `yaml:"type"`
	Stack         string    `yaml:"stack"`
	Target        yaml.Node `yaml:"target"`
	Process       yaml.Node `yaml:"process"`
	ArtifactTypes yaml.Node `yaml:"artifact_types"`
	TypeSettings  yaml.Node `yaml:"type_settings"`

	// Processes and WorkStage are what [Exports.parseProcess] read from the process
	// document; a decode leaves them empty. A qory.process/v1 document is one process
	// with no id, and only it may have work_stage.
	Processes []processRead `yaml:"-"`
	WorkStage string        `yaml:"-"`
}

// processRead is a process of the process document, in the order of process.processes:
// its id, "" for the process of a qory.process/v1 document, and its stages.
type processRead struct {
	ID     string
	Stages []processStage
}

// processStage is a stage of a process, in the order of its stages: its id, "" for a
// stage with none.
type processStage struct {
	ID string
}

// typeKey is the form of a workspace type key in the integration contract. The type in
// process.schema.json has a copy, so that file refers to no other schema.
var typeKey = sync.OnceValues(func() (*jsonschema.Schema, error) {
	return contracts.Compile("definitions.schema.json#/$defs/type_key")
})

// stageID is the form of a stage id, as Qory Apiary makes it: st_ and 10 characters of
// Crockford's base32 alphabet.
var stageID = regexp.MustCompile(`^st_[0-9a-hjkmnp-tv-z]{10}$`)

// stageIDForm is the form of a stage id, for a message.
const stageIDForm = "a stage id is st_ and 10 characters of 0-9 and a-z but i, l, o and u"

// readProcess returns the process.yaml at the root of the module folder dir, relative to
// [Exports.Root], with its path: nil data when the folder has no such file. The file is
// read through the folder opened as an [os.Root], as the compose reads a module's files,
// so a link inside the folder is followed and a link that leads outside it is refused
// without reading its target.
func (e *Exports) readProcess(dir string) ([]byte, string, error) {
	folder := filepath.Join(e.Root, dir)
	path := filepath.Join(folder, ProcessFileName)
	root, err := os.OpenRoot(folder)
	if err != nil {
		return nil, path, HideError(err)
	}
	defer root.Close()
	info, err := root.Stat(ProcessFileName)
	if errors.Is(err, fs.ErrNotExist) || err == nil && info.IsDir() {
		return nil, path, nil
	}
	var data []byte
	if err == nil {
		data, err = root.ReadFile(ProcessFileName)
	}
	if escapes(root, err) {
		return nil, path, processRefusal(HidePath(path), "Replace "+ProcessFileName+" with a file inside the module.", ProcessFileName+" is a link to a place outside the module.")
	}
	if err != nil {
		return nil, path, HideError(err)
	}
	if data == nil {
		// An empty file is a file, which checkProcess refuses for its first field.
		data = []byte{}
	}
	return data, path, nil
}

// escapes reports whether err is the error root returns for a path that leads out of
// it, such as a link to a place outside the module. Package os does not export that
// error, so escapes takes it from a lookup of ".." in root, which fails with it before
// any file is read, as the render's copier does. A closed root fails that lookup with
// [os.ErrClosed], which is not the error escapes looks for.
func escapes(root *os.Root, err error) bool {
	if err == nil {
		return false
	}
	_, probe := root.Lstat("..")
	if errors.Is(probe, os.ErrClosed) {
		return false
	}
	sentinel := errors.Unwrap(probe)
	return sentinel != nil && errors.Is(err, sentinel)
}

// checkProcess checks data, the process.yaml at path in an exported module's folder, as
// [Exports.parseProcess] does.
func (e *Exports) checkProcess(path string, data []byte) error {
	_, err := e.parseProcess(path, data)
	return err
}

// parseProcess checks data, the process.yaml at path in an exported module's folder, field
// by field, and returns the file read, with its processes and work_stage: each field is
// set, the texts are within their limits, type is a workspace type key, stack is one of
// [Exports.Stacks], target, when it is set, is as [checkTarget] checks, process is an
// object with schema qory.process/v2, whose processes are as [checkDocumentV2],
// [checkStartInput] and [checkPlaces] check, or qory.process/v1, whose stages are as
// [checkDocumentV1] checks, every workflow of a stage's sequence, a loop's body included,
// is declared under workflows in the stack's qory-stack.yaml, as [Exports.checkWorkflows]
// checks, artifact_types, when it is set, is as [checkArtifactTypes] checks,
// type_settings, when it is set, is as [checkTypeSettings] checks, each hands_over is as
// [checkHandsOver] checks, and the stage ids and work_stage are as [checkStageIDs] checks.
// No object in the file has a key written twice or a YAML merge key. The JSON Schemas of
// the artifact types and of type_settings share one [patternBudget]. Each refusal has the
// file in it; for the workflows and the artifact types the error has one refusal for each
// entry.
func (e *Exports) parseProcess(path string, data []byte) (*processFile, error) {
	shown := HidePath(path)
	// The decode leaves process and artifact_types as written, so a merge key is refused here
	// and a key written twice at the end: qory's checks would miss the keys a merge key brings
	// in and read the first of two keys, where process.schema.json reads the others. The merge
	// key comes before the aliases, so <<: *base is refused once, as a merge key: the node
	// tree holds the alias unexpanded.
	var doc yaml.Node
	if yaml.Unmarshal(data, &doc) == nil {
		if k := mergeKey(&doc); k != nil {
			cause := fmt.Sprintf("<< at line %d is a YAML merge key, which %s may not contain.",
				k.Line, ProcessFileName)
			return nil, Refuse("Write the keys out in full in place of the YAML merge key.", cause,
				"The file is "+shown+".")
		}
	}
	if err := RefuseAliases(shown, data); err != nil {
		return nil, err
	}
	var t processFile
	dec := yaml.NewDecoder(strings.NewReader(string(data)))
	dec.KnownFields(true)
	if err := dec.Decode(&t); err != nil && !errors.Is(err, io.EOF) {
		// An unknown key is refused fix first; any other error as [DecodeError] has it.
		if m := UnknownKey.FindStringSubmatch(err.Error()); m != nil && !accesskey.ContainsSecret(m[2]) {
			at := ProcessFileName
			if line := strings.TrimSuffix(m[1], ": "); line != "" {
				at = line + " of " + ProcessFileName
			}
			return nil, fmt.Errorf("Remove the key %q from %s.\n  %s has no key `%s`.\n  The file is %s.", m[2], at, ProcessFileName, m[2], shown)
		}
		return nil, DecodeError(shown, err)
	}
	if strings.TrimSpace(t.APIVersion) == "" {
		return nil, processRefusal(shown, "Add apiVersion: "+APIVersion+" to "+ProcessFileName+".", "The file has no apiVersion.")
	}
	if _, err := ResolveAPIVersion(t.APIVersion); err != nil {
		return nil, HideValueError(AtPath(shown, err), "")
	}
	for _, f := range []struct {
		key, value string
		limit      int
	}{{"name", t.Name, maxProcessName}, {"summary", t.Summary, maxProcessSummary}, {"description", t.Description, maxProcessDescription}} {
		if strings.TrimSpace(f.value) == "" {
			return nil, fmt.Errorf("Add %s to %s, at most %d characters.\n  The file has no %s.\n  The file is %s.", f.key, ProcessFileName, f.limit, f.key, shown)
		}
		if n := utf8.RuneCountInString(f.value); n > f.limit {
			return nil, fmt.Errorf("Shorten %s in %s to at most %d characters.\n  The %s has %d characters.\n  The file is %s.", f.key, ProcessFileName, f.limit, f.key, n, shown)
		}
	}
	if n := len(strings.Fields(t.Description)); n > maxDescriptionWords {
		return nil, processRefusal(shown, fmt.Sprintf("Shorten description in %s to at most %d words.", ProcessFileName, maxDescriptionWords), fmt.Sprintf("The description has %d words.", n))
	}
	if strings.TrimSpace(t.Type) == "" {
		return nil, processRefusal(shown, "Add type to "+ProcessFileName+", the workspace type the template sets up.", "The file has no type.")
	}
	key, err := typeKey()
	if err != nil {
		return nil, err
	}
	if key.Validate(t.Type) != nil {
		return nil, processRefusal(shown, "Set type in "+ProcessFileName+" to a workspace type key, such as qory.software.", "The type is "+Value(t.Type, true)+"; a key is groups of lower-case letters, digits and hyphens, each starting with a letter, joined by single dots, and has at most 64 characters.")
	}
	if t.Stack == "" {
		return nil, processRefusal(shown, "Add stack to "+ProcessFileName+", a name that exports.stacks lists.", "The file has no stack.")
	}
	if why := NotOneLine(t.Stack); why != "" {
		// The refusal of a stack exports.stacks does not list prints the value, so a
		// value with a line break could start a line that looks like qory's.
		return nil, processRefusal(shown, "Set stack in "+ProcessFileName+" to one line of text.", "The value "+why+".")
	}
	if !contains(e.Stacks, t.Stack) {
		listed := "no stacks"
		if len(e.Stacks) > 0 {
			listed = strings.Join(accesskey.ShownNames(e.Stacks), ", ")
		}
		return nil, fmt.Errorf("Set stack in %s to a name that exports.stacks lists.\n  The value is %s, and exports.stacks lists %s.\n  The file is %s.", ProcessFileName, accesskey.ShownName(t.Stack, false), listed, shown)
	}
	if t.Process.Kind == 0 || isNull(&t.Process) {
		return nil, processRefusal(shown, "Add process to "+ProcessFileName+", the template's process document as an object.", "The file has no process.")
	}
	if t.Process.Kind != yaml.MappingNode {
		return nil, fmt.Errorf("Set process in %s to an object.\n  process is the template's process document, and the value is %s.\n  The file is %s.", ProcessFileName, nodeKind(&t.Process), shown)
	}
	if err := checkTarget(shown, &t.Target); err != nil {
		return nil, err
	}
	schema := value(&t.Process, "schema")
	if schema == nil || isNull(schema) {
		return nil, processRefusal(shown, "Add schema: "+ProcessSchema+" under process.", "process has no schema.")
	}
	known := schema.Value == ProcessSchema || schema.Value == ProcessSchemaV1
	if schema.Kind != yaml.ScalarNode || schema.Tag != "!!str" || !known {
		cause := "process.schema is " + scalarText(schema) + "."
		if schema.Kind == yaml.ScalarNode && known {
			// A schema with a tag such as !!null: its text alone looks right.
			cause = readsNoString("", schema)
		}
		return nil, processRefusal(shown, "Set process.schema to "+ProcessSchema+".", cause)
	}
	check := checkDocumentV2
	if schema.Value == ProcessSchemaV1 {
		check = checkDocumentV1
	}
	lists, err := check(shown, &t.Process)
	if err != nil {
		return nil, err
	}
	if err := e.checkWorkflows(shown, t.Stack, lists); err != nil {
		return nil, err
	}
	patterns := &patternBudget{counted: map[string]bool{}}
	if err := checkArtifactTypes(shown, &t.ArtifactTypes, patterns); err != nil {
		return nil, err
	}
	if err := checkTypeSettings(shown, &t.TypeSettings, patterns); err != nil {
		return nil, err
	}
	for _, l := range lists {
		if err := checkOutputs(shown, l, &t.ArtifactTypes); err != nil {
			return nil, err
		}
		if err := checkHandsOver(shown, l); err != nil {
			return nil, err
		}
	}
	if t.Processes, t.WorkStage, err = checkStageIDs(shown, &t.Process, lists); err != nil {
		return nil, err
	}
	if schema.Value == ProcessSchema {
		for _, l := range lists {
			if err := checkStartInput(shown, l, &t.ArtifactTypes); err != nil {
				return nil, err
			}
		}
		if err := checkPlaces(shown, lists, t.Processes); err != nil {
			return nil, err
		}
	}
	// The checks above refuse a key written twice where they name its place; this refuses
	// one anywhere else, as the decoder refuses one at the top of the file.
	if err := keyTwice(&doc); err != nil {
		return nil, DecodeError(shown, err)
	}
	return &t, nil
}

// mergeKey returns a YAML merge key under n, nil for none: a key that the decoder takes as
// one, a scalar << untagged, tagged ! or tagged !!merge. A quoted "<<" is no merge key.
func mergeKey(n *yaml.Node) *yaml.Node {
	if n.Kind == yaml.MappingNode {
		for i := 0; i < len(n.Content); i += 2 {
			k := n.Content[i]
			merge := k.Tag == "" || k.Tag == "!" || k.Tag == "!!merge" ||
				k.Tag == "tag:yaml.org,2002:merge"
			if k.Kind == yaml.ScalarNode && k.Value == "<<" && merge {
				return k
			}
		}
	}
	for _, c := range n.Content {
		if k := mergeKey(c); k != nil {
			return k
		}
	}
	return nil
}

// keyTwice returns the decoder's error for the first object under n that has a scalar key
// written twice, nil when none has. The decoder refuses such an object before it reads any
// of its values, so the error is about the keys alone.
func keyTwice(n *yaml.Node) error {
	if n.Kind == yaml.MappingNode {
		for i := 0; i < len(n.Content); i += 2 {
			for j := i + 2; j < len(n.Content); j += 2 {
				a, b := n.Content[i], n.Content[j]
				if a.Kind == yaml.ScalarNode && b.Kind == yaml.ScalarNode && a.Value == b.Value {
					var v any
					if err := n.Decode(&v); err != nil {
						return err
					}
				}
			}
		}
	}
	for _, c := range n.Content {
		if err := keyTwice(c); err != nil {
			return err
		}
	}
	return nil
}

// checkHandsOver checks hands_over of each stage of l: true or false, and false when left
// out.
func checkHandsOver(shown string, l stageList) error {
	for i, stage := range l.stages.Content {
		if v := value(stage, "hands_over"); v != nil && !isBool(v) {
			return processRefusal(shown, "Set hands_over of the stage to true or false.", "hands_over of stage "+stageLabel(i, stage)+l.in+" is "+nodeKind(v)+".")
		}
	}
	return nil
}

// checkTypeSettings checks type_settings in the process.yaml shown, which may be left out:
// an object with json_schema and no other key. json_schema is the JSON Schema of the
// type_settings of a run's documents, and [checkTypeSchema] checks it as it checks the
// json_schema of an artifact type, within patterns, the budget of the file's patterns.
// qory checks no run's type_settings against it. The error is fix first, with the file on
// the third line and, for a long key, the key's full name on a fourth, see [settingsRefusal].
func checkTypeSettings(shown string, settings *yaml.Node, patterns *patternBudget) error {
	if settings.Kind == 0 {
		return nil
	}
	if settings.Kind != yaml.MappingNode {
		return settingsRefusal(shown, "Set type_settings to an object with json_schema, or remove it.", "type_settings is "+nodeKind(settings)+".")
	}
	for j := 0; j+1 < len(settings.Content); j += 2 {
		key := settings.Content[j]
		if key.Kind != yaml.ScalarNode || key.Value != "json_schema" {
			return settingsRefusal(shown, "Remove the key "+scalarText(key)+" from type_settings.", "type_settings has only json_schema.")
		}
		if j > 0 {
			return settingsRefusal(shown, "Remove the second json_schema from type_settings.", "type_settings has the key twice.")
		}
	}
	schema := value(settings, "json_schema")
	if schema == nil {
		return settingsRefusal(shown, "Add json_schema to type_settings, the JSON Schema of a run's type settings.", "type_settings has no json_schema.")
	}
	if why := checkTypeSchema("type_settings", schema, patterns); why != "" {
		fix, cause, _ := strings.Cut(why, "\n  ")
		return settingsRefusal(shown, fix, cause)
	}
	return nil
}

// stageLabel is the stage at index i for a message: its name as a name is shown when it
// has a text one, else its number from 1.
func stageLabel(i int, stage *yaml.Node) string {
	if n := value(stage, "name"); n != nil && n.Kind == yaml.ScalarNode && strings.TrimSpace(n.Value) != "" {
		return accesskey.ShownName(n.Value, false)
	}
	return strconv.Itoa(i + 1)
}

// outputKeys are the keys of an entry of outputs.
var outputKeys = map[string]bool{"type": true, "required": true, "when": true, "unless": true, "check": true}

// checkOutputs checks outputs of each stage of l in the process.yaml shown: a list of
// objects with type, the name of an entry of types, the artifact_types that
// [checkArtifactTypes] passed or nothing, required, true or false, left out for false, and
// optional when, unless and check, whose values process.schema.json defines and qory does
// not check, and no other key. A stage without outputs passes. Any other key of a stage is
// left unchecked.
func checkOutputs(shown string, l stageList, types *yaml.Node) error {
	for i, stage := range l.stages.Content {
		outputs := value(stage, "outputs")
		if outputs == nil {
			continue
		}
		label := stageLabel(i, stage) + l.in
		if outputs.Kind != yaml.SequenceNode {
			return processRefusal(shown, "Set outputs of the stage to a list, or remove it.", "outputs of stage "+label+" is "+nodeKind(outputs)+".")
		}
		once := map[string]bool{}
		for j, entry := range outputs.Content {
			at := fmt.Sprintf("entry %d of outputs of stage %s", j+1, label)
			if entry.Kind != yaml.MappingNode {
				return processRefusal(shown, "Set the entry of outputs to an object with type and required.", capital(at)+" is "+nodeKind(entry)+".")
			}
			seen := map[string]bool{}
			for k := 0; k+1 < len(entry.Content); k += 2 {
				key := entry.Content[k]
				if key.Kind != yaml.ScalarNode || !outputKeys[key.Value] {
					return processRefusal(shown, "Remove the unknown key from the entry of outputs.", capital(at)+" has the key "+scalarText(key)+", and an output has only type, required, when, unless and check.")
				}
				if seen[key.Value] {
					return processRefusal(shown, "Remove the second "+key.Value+" from the entry of outputs.", capital(at)+" has the key "+key.Value+" twice.")
				}
				seen[key.Value] = true
			}
			typ := value(entry, "type")
			if typ == nil {
				return processRefusal(shown, "Add type to the entry of outputs, the name of an entry of artifact_types.", capital(at)+" has no type.")
			}
			if err := checkTypeName(shown, "type of the entry of outputs", "type of "+at, "Stage "+label+" has the output", typ, types); err != nil {
				return err
			}
			if req := value(entry, "required"); req != nil && !isBool(req) {
				return processRefusal(shown, "Set required of the entry of outputs to true or false.", "required of "+at+" is "+nodeKind(req)+".")
			}
			if once[typ.Value] {
				fix := fmt.Sprintf("List each output type of stage %s once: %s appears twice.", label, typ.Value)
				if len(fix) > 100 {
					fix = "List each output type of the stage once."
				}
				return processRefusal(shown, fix, capital(at)+" has the type "+typ.Value+", which an earlier entry has.")
			}
			once[typ.Value] = true
		}
	}
	return nil
}

// checkTypeName checks typ, a name of an entry of types, the artifact_types that
// [checkArtifactTypes] passed or nothing. set is the key in a fix, what is the key in a
// cause, and has is the start of the cause of a name that types does not list.
func checkTypeName(shown, set, what, has string, typ, types *yaml.Node) error {
	switch {
	case typ.Kind != yaml.ScalarNode || typ.Tag != "!!str":
		cause := what + " is " + nodeKind(typ) + "."
		if misfit(typ) {
			cause = readsNoString(what, typ)
		}
		return processRefusal(shown, "Set "+set+" to a quoted string, a name from artifact_types.", cause)
	case !runapi.ArtifactName(typ.Value):
		return processRefusal(shown, fmt.Sprintf("Set %s to a name such as reply-draft, at most %d bytes.", set, runapi.MaxArtifactName), what+" is "+scalarText(typ)+".")
	}
	for _, entry := range types.Content {
		if n := value(entry, "name"); n != nil && n.Value == typ.Value {
			return nil
		}
	}
	return processRefusal(shown, "Add "+typ.Value+" to artifact_types.", has+" "+typ.Value+", and no entry of artifact_types is called "+typ.Value+".")
}

// checkStageIDs checks the stage ids of lists, the stages of each process of process, the
// process document, in the process.yaml shown, and the work_stage of a qory.process/v1
// document, and returns the processes and work_stage. A stage's id, which may be left
// out, is a stage id, see [stageID], that no other stage of the file has; work_stage,
// which may be left out, is the id of a stage.
func checkStageIDs(shown string, process *yaml.Node, lists []stageList) ([]processRead, string, error) {
	var read []processRead
	at := map[string]string{}
	for _, l := range lists {
		p := processRead{ID: l.id}
		for i, stage := range l.stages.Content {
			var s processStage
			label := stageLabel(i, stage) + l.in
			if id := value(stage, "id"); id != nil {
				if !isStageID(id) {
					return nil, "", processRefusal(shown, "Set id of the stage to a stage id such as st_0000000001, or remove it.", idCause("id of stage "+label, id, stageIDForm))
				}
				if first, ok := at[id.Value]; ok {
					fix := "Give each stage of process.stages a different id."
					if l.id != "" {
						fix = "Give each stage of the file a different id."
					}
					return nil, "", processRefusal(shown, fix, "Stage "+first+" and stage "+label+" both have the id "+id.Value+".")
				}
				at[id.Value] = label
				s.ID = id.Value
			}
			p.Stages = append(p.Stages, s)
		}
		read = append(read, p)
	}
	work := value(process, "work_stage")
	if work == nil || lists[0].id != "" {
		return read, "", nil
	}
	const fix = "Set process.work_stage to the id of a stage in process.stages."
	if !isStageID(work) {
		return nil, "", processRefusal(shown, fix, idCause("process.work_stage", work, stageIDForm))
	}
	if _, ok := at[work.Value]; !ok {
		return nil, "", processRefusal(shown, fix, "process.work_stage is "+work.Value+", and no stage has that id.")
	}
	return read, work.Value, nil
}

// isStageID reports whether n is a string in the form of a stage id, see [stageID].
func isStageID(n *yaml.Node) bool {
	return n.Kind == yaml.ScalarNode && n.Tag == "!!str" && stageID.MatchString(n.Value)
}

// idCause is the cause line for n in the place of an id, what, such as "id of stage Check",
// with form, such as [stageIDForm]: n as [idText] has it and the form, or, for a value whose
// tag does not fit its text, as [readsNoString] has it.
func idCause(what string, n *yaml.Node, form string) string {
	if misfit(n) {
		return readsNoString(what, n)
	}
	return what + " is " + idText(n) + ", and " + form + "."
}

// idText is a value in the place of a stage id, for a message: a string quoted, as
// [scalarText] prints it, and any other value as [nodeKind] has it, so a number is not
// shown as the string it is written as.
func idText(n *yaml.Node) string {
	if n.Tag == "!!str" {
		return scalarText(n)
	}
	return nodeKind(n)
}

// processRefusal is a refusal of the process.yaml shown, fix first: the fix, the cause,
// and the file on the last line, so the first line stays within 100 characters whatever
// the path.
func processRefusal(shown, fix, cause string) error {
	return fmt.Errorf("%s\n  %s\n  The file is %s.", fix, cause, shown)
}

// settingsRefusal is a refusal of type_settings in the process.yaml shown, fix first: the
// fix, the cause, and the file, so the first line stays within 100 characters whatever the
// path. [Errorf] fits it: a long key in the fix is shortened, and a fourth line has its
// full name.
func settingsRefusal(shown, fix, cause string) error {
	return Errorf("%s\n  %s\n  type_settings is in %s.", fix, cause, shown)
}

// checkWorkflows checks that every workflow the stages of lists run is declared under
// workflows in the qory-stack.yaml of the exported stack: each workflow entry of a stage's
// sequence, and each of a loop's body. A workflow that is empty, null or not one line of
// text, and a stage name that is not one line of text, are refused too, so no line of the
// error is text from the file that a reader could take for a line of qory's. Any other
// shape, such as a loop's body that is not a list, is left unchecked. The error has one
// refusal for each workflow, each with shown, the process.yaml.
func (e *Exports) checkWorkflows(shown, stackName string, lists []stageList) error {
	dir, _ := e.Stack(stackName)
	stackFile := filepath.Join(dir, StackFileName)
	declared, err := e.stackWorkflows(stackFile)
	if err != nil {
		return err
	}
	var lines []string
	for _, l := range lists {
		for i, stage := range l.stages.Content {
			// The fix line has the stage alone, so it stays short; the cause line has the
			// process of a qory.process/v2 document, l.in.
			label := strconv.Itoa(i + 1)
			if n := value(stage, "name"); n != nil && n.Kind == yaml.ScalarNode {
				if why := NotOneLine(n.Value); why != "" {
					lines = append(lines, processRefusal(shown, fmt.Sprintf("Set the name of stage %d to one line of text.", i+1), causeIn("The name", fmt.Sprintf("stage %d", i+1), l.in, why)).Error())
				} else if strings.TrimSpace(n.Value) != "" {
					label = accesskey.ShownName(n.Value, false)
				}
			}
			seen := map[string]bool{}
			for _, ref := range stageWorkflows(stage) {
				if why := badWorkflow(ref.name); why != "" {
					cause := causeIn("The workflow", "stage "+label, l.in, why)
					if misfit(ref.name) {
						// The fix line places the workflow in a qory.process/v1 document.
						place := ""
						if l.in != "" {
							place = "the workflow of stage " + label + l.in
						}
						cause = readsNoString(place, ref.name)
					}
					fix := fmt.Sprintf("Set the workflow of %s in stage %s to a workflow id.",
						ref.where, label)
					lines = append(lines, processRefusal(shown, fix, cause).Error())
					continue
				}
				name := ref.name.Value
				if declared[name] || seen[name] {
					continue
				}
				seen[name] = true
				workflow := accesskey.ShownName(name, false)
				lines = append(lines, fmt.Sprintf("Declare %s in stack %s, or remove it from stage %s.\n  Stage %s%s of %s runs %s, and stack %s does not declare it under workflows.\n  The stack is in %s.",
					workflow, accesskey.ShownName(stackName, false), label, label, l.in, shown, workflow, accesskey.ShownName(stackName, false), HidePath(stackFile)))
			}
		}
	}
	if len(lines) > 0 {
		return errors.New(strings.Join(lines, "\n"))
	}
	return nil
}

// causeIn is the cause line of a refusal of what, such as "The workflow", in stage, with
// why, such as "is empty": "<what> <why>." in a qory.process/v1 document, where in is "",
// and "<what> of <stage><in> <why>." in a qory.process/v2 document.
func causeIn(what, stage, in, why string) string {
	if in == "" {
		return what + " " + why + "."
	}
	return what + " of " + stage + in + " " + why + "."
}

// badWorkflow is why the workflow value n is no workflow name, for a message: it is
// another kind of value, as [nodeKind] has it, not a string, empty, or not one line of
// text; "" for a value that is one. Null, a number or a boolean is not a string: a quoted
// "123" is one.
func badWorkflow(n *yaml.Node) string {
	switch {
	case n.Kind != yaml.ScalarNode,
		n.Tag == "!!null", n.Tag == "!!int", n.Tag == "!!float", n.Tag == "!!bool":
		return "is " + nodeKind(n)
	case n.Tag != "!!str":
		return "is not a string"
	case strings.TrimSpace(n.Value) == "":
		return "is empty"
	}
	return NotOneLine(n.Value)
}

// NotOneLine is why v is not one line of text, for a message: it has a line break, another
// control character, or a character that [primitives.StopsLine] stops, such as U+200B or a
// tag character, which the message writes as a code point; "" for one line.
func NotOneLine(v string) string {
	if strings.ContainsAny(v, "\n\r") {
		return "has a line break"
	}
	if strings.IndexFunc(v, unicode.IsControl) >= 0 {
		return "has a control character"
	}
	if i := strings.IndexFunc(v, primitives.StopsLine); i >= 0 {
		r, _ := utf8.DecodeRuneInString(v[i:])
		return fmt.Sprintf("has the character %U, which a line of text does not have", r)
	}
	return ""
}

// stackWorkflows returns the names under workflows in the stack file at file, relative to
// [Exports.Root]. The stack reader checks the rest of the file when a compose reads it.
func (e *Exports) stackWorkflows(file string) (map[string]bool, error) {
	shown := HidePath(file)
	data, err := os.ReadFile(filepath.Join(e.Root, file))
	if err != nil {
		return nil, HideError(err)
	}
	if err := RefuseAliases(shown, data); err != nil {
		return nil, err
	}
	var s struct {
		Workflows map[string]yaml.Node `yaml:"workflows"`
	}
	if err := yaml.Unmarshal(data, &s); err != nil {
		return nil, DecodeError(shown, err)
	}
	names := make(map[string]bool, len(s.Workflows))
	for name := range s.Workflows {
		names[name] = true
	}
	return names, nil
}

// workflowRef is one workflow entry of a stage: where it is in the stage, as a message
// writes it, and the value of its workflow key.
type workflowRef struct {
	where string
	name  *yaml.Node
}

// stageWorkflows returns the workflow entries a stage runs, in order: each entry of its
// sequence that has a workflow key, and each such entry of a loop's body. Entries are
// counted from 1.
func stageWorkflows(stage *yaml.Node) []workflowRef {
	var refs []workflowRef
	seq := value(stage, "sequence")
	if seq == nil || seq.Kind != yaml.SequenceNode {
		return nil
	}
	for i, entry := range seq.Content {
		if entry.Kind != yaml.MappingNode {
			continue
		}
		if w := value(entry, "workflow"); w != nil {
			refs = append(refs, workflowRef{"entry " + strconv.Itoa(i+1), w})
		}
		loop := value(entry, "loop")
		if loop == nil || loop.Kind != yaml.MappingNode {
			continue
		}
		body := value(loop, "body")
		if body == nil || body.Kind != yaml.SequenceNode {
			continue
		}
		for j, b := range body.Content {
			if b.Kind != yaml.MappingNode {
				continue
			}
			if w := value(b, "workflow"); w != nil {
				refs = append(refs, workflowRef{fmt.Sprintf("entry %d in the loop of entry %d", j+1, i+1), w})
			}
		}
	}
	return refs
}

// value returns the value of key in the mapping m, nil when m has no such key or is not a
// mapping, and for a nil m.
func value(m *yaml.Node, key string) *yaml.Node {
	if m == nil || m.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			return m.Content[i+1]
		}
	}
	return nil
}

// scalarText is a YAML value for a message: a scalar quoted, as [Value] prints it, and
// any other value by its kind.
func scalarText(n *yaml.Node) string {
	if n.Kind == yaml.ScalarNode {
		return Value(n.Value, true)
	}
	return nodeKind(n)
}

// nodeKind is what a YAML value is, for a message: an object, a list, null, a string, a
// number or a boolean. A scalar that is not written as a value of its tag, such as
// !!int abc, is shown as written, as [scalarText] prints it, since an explicit tag lets any
// text have that kind.
func nodeKind(n *yaml.Node) string {
	switch {
	case misfit(n):
		return scalarText(n)
	case n.Tag == "!!null":
		return "null"
	case n.Kind == yaml.MappingNode:
		return "an object"
	case n.Kind == yaml.SequenceNode:
		return "a list"
	case n.Tag == "!!int" || n.Tag == "!!float":
		return "a number"
	case n.Tag == "!!bool":
		return "a boolean"
	}
	return "a string"
}

// readsNoString is the cause line for n, a scalar in a place that takes a string, whose tag
// is not !!str, so its text alone looks like a string: "YAML reads <n> as a value that is not
// a string.", or with what, such as "type of entry 1 of outputs", for a fix line that does
// not place n, "YAML reads <what>, <n>, as a value that is not a string."
func readsNoString(what string, n *yaml.Node) string {
	if what == "" {
		return "YAML reads " + scalarText(n) + " as a value that is not a string."
	}
	return "YAML reads " + what + ", " + scalarText(n) + ", as a value that is not a string."
}

// misfit reports whether n is a scalar whose tag does not fit its text, see [fitsTag].
func misfit(n *yaml.Node) bool {
	return n.Kind == yaml.ScalarNode && !fitsTag(n)
}

// isNull reports whether n is null as written: the tag !!null, with a text that fits it,
// see [fitsTag]. !!null abc is no null.
func isNull(n *yaml.Node) bool {
	return n.Tag == "!!null" && fitsTag(n)
}

// fitsTag reports whether the scalar n decodes as a value of its tag, which a value with an
// explicit tag, such as !!int abc, may not. Any tag but !!null, !!bool, !!int and !!float
// fits any text.
func fitsTag(n *yaml.Node) bool {
	switch n.Tag {
	case "!!null", "!!bool", "!!int", "!!float":
		var v any
		return n.Decode(&v) == nil
	}
	return true
}
