package exports

import (
	"fmt"
	"math"
	"regexp"
	"strings"
	"unicode/utf8"

	"gopkg.in/yaml.v3"
)

// The limits of a qory.process/v2 document: its processes, chain_limit, a process's
// round_limit, and the characters of an event kind.
const (
	maxProcesses  = 20
	minChainLimit = 1
	maxChainLimit = 20
	minRoundLimit = 1
	maxRoundLimit = 10
	maxEventKind  = 64
)

var (
	// processID is the form of a process id, as Qory Apiary makes it: pr_ and 10
	// characters of Crockford's base32 alphabet.
	processID = regexp.MustCompile(`^pr_[0-9a-hjkmnp-tv-z]{10}$`)
	// eventKind is the form of an event kind, as $defs/event_kind of the integration
	// contract has it.
	eventKind = regexp.MustCompile(`^[a-z][a-z0-9_]*(?:\.[a-z][a-z0-9_]*)*$`)
	// machineKey is the form of a machine type key, as process.schema.json has it.
	machineKey = regexp.MustCompile(`^[a-z][a-z0-9-]{0,63}$`)
)

// notStartable are the event kinds that start no run, so no process starts on them, each
// with the cause of its refusal.
var notStartable = map[string]string{
	"change.review_commented": "An event of kind change.review_commented starts no run.",
	"change.base_failed":      "An event of kind change.base_failed starts no run.",
}

// The keys of each object of a qory.process/v2 document, in the order a message lists them.
var (
	documentKeys   = []string{"schema", "machine", "chain_limit", "tracks", "processes"}
	processKeys    = []string{"id", "name", "start", "start_stage", "round_limit", "stages", "then", "access", "machine"}
	startKeys      = []string{"take_in", "event", "feedback", "member", "when"}
	startStageKeys = []string{"picked_by", "from", "default"}
	thenKeys       = []string{"passed", "changes-requested"}
	placeKeys      = []string{"process", "stage"}
)

// The keys a qory.process/v1 document may not have, because they belong to
// qory.process/v2.
var v2Keys = []string{"processes", "chain_limit", "start_stage"}

// processAccess are the values of access of a process. A process's access lowers the
// level the stack declares for each workflow of its stages, and a run takes the lower of
// the two, so no value raises it.
var processAccess = map[string]bool{"read": true, "write-no-push": true, "write": true}

// stageList is the stages of one process of a process document: the list, its process,
// its id, "" for a qory.process/v1 document, the words a message adds after a stage's
// label to say which process it is in, "" for a qory.process/v1 document, and the list as
// a message names it.
type stageList struct {
	stages  *yaml.Node
	process *yaml.Node
	id      string
	in      string
	list    string
}

// checkDocumentV1 checks process, a qory.process/v1 document, as [Exports.parseProcess]
// reads it: a list of stages, and no key of qory.process/v2. It returns its stages as one
// process, which starts at take in.
func checkDocumentV1(shown string, process *yaml.Node) ([]stageList, error) {
	for _, key := range v2Keys {
		if value(process, key) != nil {
			return nil, processRefusal(shown, "Set process.schema to "+ProcessSchema+", or remove process."+key+".", "process."+key+" is a key of "+ProcessSchema+", and process.schema is "+ProcessSchemaV1+".")
		}
	}
	stages := value(process, "stages")
	if stages == nil || stages.Tag == "!!null" {
		return nil, processRefusal(shown, "Add stages under process, the list of the process's stages.", "process has no stages.")
	}
	if stages.Kind != yaml.SequenceNode {
		return nil, processRefusal(shown, "Set process.stages to a list of stages.", "process.stages is "+nodeKind(stages)+".")
	}
	return []stageList{{stages: stages, process: process, list: "process.stages"}}, nil
}

// checkDocumentV2 checks process, a qory.process/v2 document, as process.schema.json has
// it, and that each process id is one that no other process has and that at most one
// process starts at take in. It returns the stages of each process. One event kind may
// start several processes. [checkPlaces] checks each process and stage in start.when,
// start_stage and then, once the stage ids are read.
func checkDocumentV2(shown string, process *yaml.Node) ([]stageList, error) {
	if err := checkKeys(shown, "process", process, documentKeys, "a "+ProcessSchema+" document"); err != nil {
		return nil, err
	}
	if err := checkMachine(shown, "process.machine", value(process, "machine")); err != nil {
		return nil, err
	}
	if limit := value(process, "chain_limit"); limit != nil && !wholeIn(limit, minChainLimit, maxChainLimit) {
		return nil, processRefusal(shown, fmt.Sprintf("Set process.chain_limit to a whole number from %d to %d.", minChainLimit, maxChainLimit), "process.chain_limit is "+numberText(limit)+".")
	}
	if tracks := value(process, "tracks"); tracks != nil && tracks.Kind != yaml.SequenceNode {
		return nil, processRefusal(shown, "Set process.tracks to a list of tracks, or remove it.", "process.tracks is "+nodeKind(tracks)+".")
	}
	list := value(process, "processes")
	switch {
	case list == nil || list.Tag == "!!null":
		return nil, processRefusal(shown, fmt.Sprintf("Add processes under process, a list of 1 to %d processes.", maxProcesses), "process has no processes.")
	case list.Kind != yaml.SequenceNode:
		return nil, processRefusal(shown, "Set process.processes to a list of processes.", "process.processes is "+nodeKind(list)+".")
	case len(list.Content) == 0:
		return nil, processRefusal(shown, "Add a process to process.processes.", "process.processes is empty.")
	case len(list.Content) > maxProcesses:
		return nil, processRefusal(shown, fmt.Sprintf("Remove processes from process.processes until it has at most %d.", maxProcesses), fmt.Sprintf("process.processes has %d entries.", len(list.Content)))
	}
	var lists []stageList
	ids := map[string]int{}
	takeIn := ""
	for i, p := range list.Content {
		n := i + 1
		entry := fmt.Sprintf("entry %d of process.processes", n)
		if p.Kind != yaml.MappingNode {
			return nil, processRefusal(shown, "Set "+entry+" to an object with id, name and stages.", capital(entry)+" is "+nodeKind(p)+".")
		}
		if err := checkKeys(shown, entry, p, processKeys, "a process"); err != nil {
			return nil, err
		}
		id := value(p, "id")
		switch {
		case id == nil:
			return nil, processRefusal(shown, "Add id to "+entry+", a process id such as pr_0000000001.", capital(entry)+" has no id.")
		case !isText(id) || !processID.MatchString(id.Value):
			return nil, processRefusal(shown, "Set id of "+entry+" to a process id such as pr_0000000001.", "id of "+entry+" is "+idText(id)+", and a process id is pr_ and 10 characters of 0-9 and a-z but i, l, o and u.")
		}
		if first, ok := ids[id.Value]; ok {
			return nil, processRefusal(shown, "Give each process of process.processes a different id.", fmt.Sprintf("Entries %d and %d of process.processes both have the id %s.", first, n, id.Value))
		}
		ids[id.Value] = n
		at := "process " + id.Value
		if err := checkProcessEntry(shown, at, p); err != nil {
			return nil, err
		}
		if start := value(p, "start"); start != nil && value(start, "take_in") != nil {
			if takeIn != "" {
				return nil, processRefusal(shown, "Start at most one process at take in.", "Processes "+takeIn+" and "+id.Value+" both have take_in in start.")
			}
			takeIn = id.Value
		}
		lists = append(lists, stageList{stages: value(p, "stages"), process: p, id: id.Value, in: " of " + at, list: "stages of " + at})
	}
	return lists, nil
}

// checkProcessEntry checks p, the process at of a qory.process/v2 document, whose keys
// and id [checkDocumentV2] has checked: its name, stages, start, start_stage, round_limit,
// then, access and machine.
func checkProcessEntry(shown, at string, p *yaml.Node) error {
	name := value(p, "name")
	switch {
	case name == nil:
		return processRefusal(shown, "Add name to "+at+", the name people see for it.", capital(at)+" has no name.")
	case !isText(name):
		return processRefusal(shown, "Set name of "+at+" to one line of text.", "name of "+at+" is "+nodeKind(name)+".")
	case strings.TrimSpace(name.Value) == "":
		return processRefusal(shown, "Set name of "+at+" to one line of text.", "name of "+at+" is empty.")
	}
	if why := NotOneLine(name.Value); why != "" {
		return processRefusal(shown, "Set name of "+at+" to one line of text.", "The name "+why+".")
	}
	stages := value(p, "stages")
	switch {
	case stages == nil || stages.Tag == "!!null":
		return processRefusal(shown, "Add stages to "+at+", a list of 1 or more stages.", capital(at)+" has no stages.")
	case stages.Kind != yaml.SequenceNode:
		return processRefusal(shown, "Set stages of "+at+" to a list of stages.", "stages of "+at+" is "+nodeKind(stages)+".")
	case len(stages.Content) == 0:
		return processRefusal(shown, "Add a stage to stages of "+at+".", "stages of "+at+" is empty.")
	}
	if err := checkStart(shown, at, value(p, "start")); err != nil {
		return err
	}
	if err := checkStartStage(shown, at, p); err != nil {
		return err
	}
	if limit := value(p, "round_limit"); limit != nil && !wholeIn(limit, minRoundLimit, maxRoundLimit) {
		return processRefusal(shown, fmt.Sprintf("Set round_limit of %s to a whole number from %d to %d.", at, minRoundLimit, maxRoundLimit), "round_limit of "+at+" is "+numberText(limit)+".")
	}
	if err := checkThen(shown, at, value(p, "then")); err != nil {
		return err
	}
	if access := value(p, "access"); access != nil && (!isText(access) || !processAccess[access.Value]) {
		return processRefusal(shown, "Set access of "+at+" to read, write-no-push or write, or remove it.", "access of "+at+" is "+textOrKind(access)+".")
	}
	return checkMachine(shown, "machine of "+at, value(p, "machine"))
}

// checkStart checks start of the process at, which may be left out: an object with one
// or more of take_in, event, feedback and member, and an optional when.
func checkStart(shown, at string, start *yaml.Node) error {
	if start == nil {
		return nil
	}
	where := "start of " + at
	if start.Kind != yaml.MappingNode {
		return processRefusal(shown, "Set "+where+" to an object, such as {take_in: true}.", where+" is "+nodeKind(start)+".")
	}
	if err := checkKeys(shown, where, start, startKeys, "start"); err != nil {
		return err
	}
	if v := value(start, "take_in"); v != nil && !isTrue(v) {
		return processRefusal(shown, "Set take_in in "+where+" to true, or remove it.", "take_in is "+trueText(v)+".")
	}
	if v := value(start, "event"); v != nil {
		if !isText(v) || !eventKind.MatchString(v.Value) || utf8.RuneCountInString(v.Value) > maxEventKind {
			return processRefusal(shown, "Set event in "+where+" to an event kind, such as case.replied.",
				fmt.Sprintf("The event is %s; a kind is groups of lower-case letters, digits and underscores, each starting with a letter, joined by dots, at most %d characters.", textOrKind(v), maxEventKind))
		}
		if cause := notStartable[v.Value]; cause != "" {
			return processRefusal(shown, "Set event in "+where+" to a kind that starts a run.", cause)
		}
	}
	if v := value(start, "feedback"); v != nil && (!isText(v) || v.Value != "new") {
		return processRefusal(shown, "Set feedback in "+where+" to new, or remove it.", "feedback is "+textOrKind(v)+".")
	}
	if v := value(start, "member"); v != nil && !isTrue(v) {
		return processRefusal(shown, "Set member in "+where+" to true, or remove it.", "member is "+trueText(v)+".")
	}
	if value(start, "take_in") == nil && value(start, "event") == nil && value(start, "feedback") == nil && value(start, "member") == nil {
		return processRefusal(shown, "Add take_in, event, feedback or member to "+where+".", opening(where)+" has none of them, so nothing starts the process.")
	}
	when := value(start, "when")
	if when == nil {
		return nil
	}
	whenAt := "start.when of " + at
	if when.Kind != yaml.MappingNode {
		return processRefusal(shown, "Set "+whenAt+" to {stage_reached: {process: <id>, stage: <id>}}.", whenAt+" is "+nodeKind(when)+".")
	}
	if err := checkKeys(shown, whenAt, when, []string{"stage_reached"}, "when"); err != nil {
		return err
	}
	reached := value(when, "stage_reached")
	if reached == nil {
		return processRefusal(shown, "Add stage_reached to "+whenAt+".", opening(whenAt)+" has no stage_reached.")
	}
	return checkPlace(shown, "start.when.stage_reached of "+at, reached)
}

// checkStartStage checks start_stage of p, the process at, which may be left out: only on
// the process that starts at take in, an object with from, a list of distinct stage ids,
// default, a stage id, and an optional picked_by, a process id. [checkPlaces] checks that
// the ids are in the file and that default is one of from.
func checkStartStage(shown, at string, p *yaml.Node) error {
	ss := value(p, "start_stage")
	if ss == nil {
		return nil
	}
	where := "start_stage of " + at
	if start := value(p, "start"); start == nil || value(start, "take_in") == nil {
		return processRefusal(shown, "Add take_in: true to start of "+at+", or remove its start_stage.", "Only the process that starts at take in has start_stage.")
	}
	if ss.Kind != yaml.MappingNode {
		return processRefusal(shown, "Set "+where+" to an object with from and default.", where+" is "+nodeKind(ss)+".")
	}
	if err := checkKeys(shown, where, ss, startStageKeys, "start_stage"); err != nil {
		return err
	}
	if v := value(ss, "picked_by"); v != nil && (!isText(v) || !processID.MatchString(v.Value)) {
		return processRefusal(shown, "Set picked_by in "+where+" to a process id, or remove it.", "picked_by is "+idText(v)+", and a process id is pr_ and 10 characters of 0-9 and a-z but i, l, o and u.")
	}
	from := value(ss, "from")
	switch {
	case from == nil:
		return processRefusal(shown, "Add from to "+where+", the ids of the stages to pick from.", opening(where)+" has no from.")
	case from.Kind != yaml.SequenceNode:
		return processRefusal(shown, "Set from in "+where+" to a list of stage ids.", "from is "+nodeKind(from)+".")
	case len(from.Content) == 0:
		return processRefusal(shown, "Add a stage id to from in "+where+".", "from is empty.")
	}
	once := map[string]bool{}
	for i, id := range from.Content {
		if !isStageID(id) {
			return processRefusal(shown, fmt.Sprintf("Set entry %d of from in %s to a stage id.", i+1, where), fmt.Sprintf("Entry %d of from is %s, and %s.", i+1, idText(id), stageIDForm))
		}
		if once[id.Value] {
			return processRefusal(shown, "List each stage of from in "+where+" once.", "from has "+id.Value+" twice.")
		}
		once[id.Value] = true
	}
	def := value(ss, "default")
	switch {
	case def == nil:
		return processRefusal(shown, "Add default to "+where+", the stage a member is offered first.", opening(where)+" has no default.")
	case !isStageID(def):
		return processRefusal(shown, "Set default in "+where+" to a stage id.", "default is "+idText(def)+", and "+stageIDForm+".")
	}
	return nil
}

// checkThen checks then of the process at, which may be left out: an object with passed,
// changes-requested or both, each a stage of a process, see [checkPlace].
func checkThen(shown, at string, then *yaml.Node) error {
	if then == nil {
		return nil
	}
	where := "then of " + at
	if then.Kind != yaml.MappingNode {
		return processRefusal(shown, "Set "+where+" to an object with passed, changes-requested or both.", where+" is "+nodeKind(then)+".")
	}
	if err := checkKeys(shown, where, then, thenKeys, "then"); err != nil {
		return err
	}
	if len(then.Content) == 0 {
		return processRefusal(shown, "Add passed or changes-requested to "+where+".", opening(where)+" is empty.")
	}
	for _, key := range thenKeys {
		if v := value(then, key); v != nil {
			if err := checkPlace(shown, "then."+key+" of "+at, v); err != nil {
				return err
			}
		}
	}
	return nil
}

// checkPlace checks place, the stage of a process at where: an object with process, a
// process id, and stage, a stage id. [checkPlaces] checks that both are in the file.
func checkPlace(shown, where string, place *yaml.Node) error {
	if place.Kind != yaml.MappingNode {
		return processRefusal(shown, "Set "+where+" to {process: <id>, stage: <id>}.", where+" is "+nodeKind(place)+".")
	}
	if err := checkKeys(shown, where, place, placeKeys, "it"); err != nil {
		return err
	}
	p, s := value(place, "process"), value(place, "stage")
	switch {
	case p == nil:
		return processRefusal(shown, "Add process to "+where+", the id of a process.", opening(where)+" has no process.")
	case !isText(p) || !processID.MatchString(p.Value):
		return processRefusal(shown, "Set process of "+where+" to a process id.", "process is "+idText(p)+", and a process id is pr_ and 10 characters of 0-9 and a-z but i, l, o and u.")
	case s == nil:
		return processRefusal(shown, "Add stage to "+where+", the id of a stage of the process.", opening(where)+" has no stage.")
	case !isStageID(s):
		return processRefusal(shown, "Set stage of "+where+" to a stage id.", "stage is "+idText(s)+", and "+stageIDForm+".")
	}
	return nil
}

// checkPlaces checks that each process and stage in start.when, start_stage and then of
// the processes of lists is in the file, and that start_stage.default is one of
// start_stage.from. read are the stages of each process, in the order of lists, as
// [checkStageIDs] read them. A stage in when or then is a stage of the process beside it,
// and a stage in start_stage.from is a stage of its process.
func checkPlaces(shown string, lists []stageList, read []processRead) error {
	stages := map[string]map[string]bool{}
	for i, l := range lists {
		ids := map[string]bool{}
		for _, s := range read[i].Stages {
			if s.ID != "" {
				ids[s.ID] = true
			}
		}
		stages[l.id] = ids
	}
	inFile := func(where string, place *yaml.Node) error {
		p, s := value(place, "process").Value, value(place, "stage").Value
		ids, ok := stages[p]
		if !ok {
			return processRefusal(shown, "Set process of "+where+" to a process of the file.", "process is "+p+", and no process has that id.")
		}
		if !ids[s] {
			return processRefusal(shown, "Set stage of "+where+" to a stage of that process.", "stage is "+s+", and process "+p+" has no stage with that id.")
		}
		return nil
	}
	for _, l := range lists {
		at := "process " + l.id
		if start := value(l.process, "start"); start != nil {
			if reached := value(value(start, "when"), "stage_reached"); reached != nil {
				if err := inFile("start.when.stage_reached of "+at, reached); err != nil {
					return err
				}
			}
		}
		if ss := value(l.process, "start_stage"); ss != nil {
			if v := value(ss, "picked_by"); v != nil && stages[v.Value] == nil {
				return processRefusal(shown, "Set start_stage.picked_by of "+at+" to a process of the file.", "picked_by is "+v.Value+", and no process has that id.")
			}
			from := map[string]bool{}
			for _, id := range value(ss, "from").Content {
				if !stages[l.id][id.Value] {
					return processRefusal(shown, "Set start_stage.from of "+at+" to stages of that process.", "from has "+id.Value+", and "+at+" has no stage with that id.")
				}
				from[id.Value] = true
			}
			if def := value(ss, "default").Value; !from[def] {
				return processRefusal(shown, "Add the default to start_stage.from of "+at+".", "default is "+def+", and from does not have it.")
			}
		}
		if then := value(l.process, "then"); then != nil {
			for _, key := range thenKeys {
				if v := value(then, key); v != nil {
					if err := inFile("then."+key+" of "+at, v); err != nil {
						return err
					}
				}
			}
		}
	}
	return nil
}

// checkKeys checks the keys of m, the object at where: each is one of keys and appears
// once. what is the object in the cause, such as "a process". The decode of the file
// leaves the process document as written, so a key written twice is refused here, not by
// the decoder.
func checkKeys(shown, where string, m *yaml.Node, keys []string, what string) error {
	seen := map[string]bool{}
	for i := 0; i+1 < len(m.Content); i += 2 {
		key := m.Content[i]
		if key.Kind != yaml.ScalarNode || key.Tag != "!!str" || !contains(keys, key.Value) {
			return processRefusal(shown, "Remove the unknown key from "+where+".", opening(where)+" has the key "+scalarText(key)+", and "+what+" has only "+listWords(keys)+".")
		}
		if seen[key.Value] {
			return processRefusal(shown, "Remove the second "+key.Value+" from "+where+".", opening(where)+" has the key "+key.Value+" twice.")
		}
		seen[key.Value] = true
	}
	return nil
}

// checkMachine checks machine, the value at where, which may be left out: a machine type
// key, or default.
func checkMachine(shown, where string, machine *yaml.Node) error {
	if machine == nil || isText(machine) && machineKey.MatchString(machine.Value) {
		return nil
	}
	return processRefusal(shown, "Set "+where+" to a machine type key, such as large.",
		where+" is "+textOrKind(machine)+"; a key has lower-case letters, digits and hyphens, starts with a letter, and has at most 64 characters.")
}

// listWords is words as a message lists them: "a, b and c".
func listWords(words []string) string {
	if len(words) < 2 {
		return strings.Join(words, "")
	}
	return strings.Join(words[:len(words)-1], ", ") + " and " + words[len(words)-1]
}

// isTrue reports whether n is the YAML boolean true.
func isTrue(n *yaml.Node) bool {
	return isBool(n) && boolValue(n)
}

// trueText is n, a value in the place of true, for a message: false as written, and any
// other value as [boolText] prints it.
func trueText(n *yaml.Node) string {
	if isBool(n) {
		return n.Value
	}
	return boolText(n)
}

// isText reports whether n is a string scalar.
func isText(n *yaml.Node) bool {
	return n.Kind == yaml.ScalarNode && n.Tag == "!!str"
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

// wholeIn reports whether n is a whole number from lo to hi. A number is judged by its
// value, so 3.0 is 3, as a JSON Schema judges it.
func wholeIn(n *yaml.Node, lo, hi float64) bool {
	if n.Kind != yaml.ScalarNode || n.Tag != "!!int" && n.Tag != "!!float" {
		return false
	}
	var f float64
	if n.Decode(&f) != nil || f != math.Trunc(f) {
		return false
	}
	return f >= lo && f <= hi
}

// opening is where, a place in a process document, at the start of a sentence: an entry or
// a process with a capital letter, and a key as it is written, such as start of process
// pr_0000000001.
func opening(where string) string {
	if strings.HasPrefix(where, "entry ") || strings.HasPrefix(where, "process ") {
		return capital(where)
	}
	return where
}
