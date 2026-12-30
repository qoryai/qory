// Package stepmanifest reads a step manifest: the steps that qory runs in step containers
// before a workflow's session, and the put-back copy that runs some of them again. The
// contract is contracts/harness/v1/step-manifest.schema.json. The manifest is generic
// data: a step is a shell command, a result file and the places it must not change,
// whatever language or tool the command runs.
package stepmanifest

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"math"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"github.com/santhosh-tekuri/jsonschema/v6/kind"
	"golang.org/x/text/unicode/norm"

	"github.com/qoryai/qory/internal/exports"
)

// Manifest is a step manifest.
type Manifest struct {
	// Steps are the steps of the first run, in the order they run.
	Steps []Step `json:"steps"`
	// PutBack is the put-back copy and the steps that run again in it, nil for none.
	PutBack *PutBack `json:"put_back,omitempty"`
	// Install are the install commands, at most one for each repository, which run in
	// this order once in each pass, before its first step; nil for none.
	Install []Install `json:"install,omitempty"`
	// Start is the app that the steps reach, nil for none.
	Start *Start `json:"start,omitempty"`
	// Inputs are the artifact types whose files each step's command reads, read-only;
	// nil for none.
	Inputs []string `json:"inputs,omitempty"`
}

// Start is the app that the steps reach: the command that starts it in a copy of the
// run's repositories, its port and its time limit.
type Start struct {
	// Command is the command that starts the app.
	Command string `json:"command"`
	// Port is the port that the app listens on, from 1 to 65535.
	Port int `json:"port"`
	// Minutes is the most minutes of the app's start, the image resolver's included.
	Minutes int `json:"minutes"`
	// Resolve is the image resolver's command, "" for none.
	Resolve string `json:"resolve,omitempty"`
}

// Install is a command that installs what the steps need, in one repository of a step's
// clone. Its time limit is separate from the step's.
type Install struct {
	// Repository is the repository whose folder the command runs in, "" for the run's
	// repository.
	Repository string `json:"repository,omitempty"`
	// Command is the command.
	Command string `json:"command"`
	// Minutes is the most minutes the command runs.
	Minutes int `json:"minutes"`
}

// Step is one step: a command that runs in a step container.
type Step struct {
	// ID is the step's id, unique in the manifest: 1 to 64 characters of a-z, 0-9 and -.
	ID string `json:"id"`
	// Repository is the repository of the step's check, whose folder the command runs in,
	// "" for the run's repository.
	Repository string `json:"repository,omitempty"`
	// Command is the command, which runs in the folder of Repository: the run's repository
	// at the top of the working folder, each further repository at its folder.
	Command string `json:"command"`
	// ResultFile is the file the command writes its result to, relative to the folder of
	// Repository.
	ResultFile string `json:"result_file"`
	// Minutes is the most minutes the step runs.
	Minutes int `json:"minutes"`
	// ReadOnly are the places that the step container binds read-only.
	ReadOnly []Place `json:"read_only"`
	// Harness is true when the command gets the composed harness home, read-only; its
	// installs never get it.
	Harness bool `json:"harness,omitempty"`
	// Variables is true when the command gets the run variables that the JSON files of the
	// step's inputs list in their top-level variables; its installs never get them.
	Variables bool `json:"variables,omitempty"`
}

// Place is a file or folder in a repository.
type Place struct {
	// Repository is the repository, "" for the run's repository.
	Repository string `json:"repository,omitempty"`
	// Path is relative to the repository's top folder, with / between names. In
	// PutBack.Folders, "." is the whole repository.
	Path string `json:"path"`
}

// PutBack is the put-back copy: each repository with a folder in Folders is set back to
// its commit in Base under those folders, except for the ReadOnly and Keep places, and
// the Steps run again in the copy.
type PutBack struct {
	// Base is one commit for each repository that has a folder in Folders.
	Base []Base `json:"base"`
	// Folders are the folders that are set back.
	Folders []Place `json:"folders"`
	// Keep are the places under Folders that keep the state of the commit under review.
	Keep []Place `json:"keep"`
	// Steps are the ids of the steps that run again in the copy.
	Steps []string `json:"steps"`
}

// Base is the commit that a repository's folders are set back to.
type Base struct {
	// Repository is the repository, "" for the run's repository.
	Repository string `json:"repository,omitempty"`
	// Commit is the commit's full id.
	Commit string `json:"commit"`
}

// contractPath is the contract's schema, as a message prints it.
const contractPath = "contracts/harness/v1/step-manifest.schema.json"

// schemaURL is the URL that the schema compiles under.
const schemaURL = "https://qory.dev/contracts/harness/v1/step-manifest.schema.json"

// manifestSchema is a copy of contracts/harness/v1/step-manifest.schema.json, byte for
// byte, which a test checks: go:embed does not reach a file above the package.
//
//go:embed step-manifest.schema.json
var manifestSchema []byte

// contract is the schema, compiled once.
var contract = sync.OnceValues(func() (*jsonschema.Schema, error) {
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(manifestSchema))
	if err != nil {
		return nil, err
	}
	c := jsonschema.NewCompiler()
	if err := c.AddResource(schemaURL, doc); err != nil {
		return nil, err
	}
	return c.Compile(schemaURL)
})

// maxBytes is the most bytes Parse decodes, far above a real manifest; the caller bounds
// the read.
const maxBytes = 8 << 20

// maxMinutes is the most minutes of a step: more do not fit in a [time.Duration].
const maxMinutes = math.MaxInt64 / int64(time.Minute)

// maxValue is the most characters of a value that a refusal prints, and maxText the most
// of an error text that it prints after the first line.
const (
	maxValue = 30
	maxText  = 300
)

// maxPlace is the most characters of a place in the first line of a number refusal.
const maxPlace = 60

// idForm is the form of a step id, as the schema has it.
var idForm = regexp.MustCompile(`^[a-z0-9-]{1,64}$`)

// keyForm is the form of a member name that a refusal prints as it is.
var keyForm = regexp.MustCompile(`^[A-Za-z0-9_-]{1,40}$`)

// quoted is a value in quotes in the text of a schema rule, after "at " for a place in
// the document. The library writes a quote inside it as \', and the text may end inside
// it.
var quoted = regexp.MustCompile(`(at )?'(?:[^'\\]|\\.)*'?`)

// Parse reads data, one step manifest in JSON, and refuses the whole manifest on the
// first rule it breaks: its size and encoding, the schema, then each rule the schema
// cannot state. runLimit is the run's time limit, which no step's minutes may exceed; 0
// is no limit, as qory run --timeout has it. The error's first line starts with the fix.
func Parse(data []byte, runLimit time.Duration) (*Manifest, error) {
	if len(data) > maxBytes {
		return nil, fmt.Errorf("Shorten the step manifest to at most %d bytes.\nThe step manifest has %d bytes.", maxBytes, len(data))
	}
	// The decoder turns bytes that are not UTF-8 into U+FFFD, so a place would no longer
	// be the bytes of the manifest. An escaped lone surrogate, such as \ud800, decodes to
	// U+FFFD too and is not refused: the place is then a name with U+FFFD, which
	// CheckPlaces and the file system compare byte for byte with the names on disk.
	if !utf8.Valid(data) {
		return nil, errors.New("Save the step manifest as UTF-8.\nThe step manifest has bytes that are not UTF-8.")
	}
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("Write the step manifest as one JSON object.\nThe step manifest is not one JSON object. Its format is %s: %s",
			contractPath, cut(exports.HideValues(err.Error()), maxText))
	}
	if err := checkNumbers(doc); err != nil {
		return nil, err
	}
	schema, err := contract()
	if err != nil {
		return nil, fmt.Errorf("Fix the copy of %s in internal/stepmanifest so that it compiles.\n%w", contractPath, err)
	}
	if err := schema.Validate(doc); err != nil {
		rules := quoted.ReplaceAllStringFunc(exports.SchemaRules(err), func(q string) string {
			if strings.HasPrefix(q, "at ") {
				return q
			}
			value := strings.ReplaceAll(strings.TrimSuffix(q[1:], "'"), `\'`, "'")
			return "'" + cut(value, maxValue) + "'"
		})
		place := schemaPlace(doc, err)
		return nil, fmt.Errorf("Fix %s.\n%s does not match %s: %s",
			place, strings.Replace(place, "the step manifest", "The step manifest", 1), contractPath, cut(rules, maxText))
	}
	if err := checkMinutes(doc, runLimit); err != nil {
		return nil, err
	}
	// The manifest is decoded from doc, which the schema checked, and not from data: for
	// a key given twice, doc has the last value, where encoding/json would merge both.
	checked, err := json.Marshal(doc)
	if err != nil {
		return nil, fmt.Errorf("Fix the step manifest to match %s.\n%s", contractPath, errText(err))
	}
	var m Manifest
	if err := json.Unmarshal(checked, &m); err != nil {
		return nil, fmt.Errorf("Fix the step manifest to match %s.\n%s", contractPath, errText(err))
	}
	for _, check := range []func() error{m.checkPaths, m.checkIDs, m.checkBase, m.checkResultFiles, m.checkInstalls} {
		if err := check(); err != nil {
			return nil, err
		}
	}
	return &m, nil
}

// schemaPlace is where in doc a rule of err, an error of the schema, is broken, as
// [placeName] names it. Of the rules broken, it names the first place in [lessPlace]
// order, so that one document gives one line.
func schemaPlace(doc any, err error) string {
	var broken *jsonschema.ValidationError
	if !errors.As(err, &broken) {
		return "the step manifest"
	}
	var places [][]string
	var leaves func(e *jsonschema.ValidationError)
	leaves = func(e *jsonschema.ValidationError) {
		for _, c := range e.Causes {
			leaves(c)
		}
		if len(e.Causes) > 0 {
			return
		}
		loc := slices.Clone(e.InstanceLocation)
		switch k := e.ErrorKind.(type) {
		case *kind.Required:
			loc = append(loc, slices.Min(k.Missing))
		case *kind.AdditionalProperties:
			if name := slices.Min(k.Properties); keyForm.MatchString(name) {
				loc = append(loc, name)
			}
		}
		places = append(places, loc)
	}
	leaves(broken)
	return placeName(doc, slices.MinFunc(places, lessPlace))
}

// placeName is loc, a place in doc by its member names and indexes, as the first line of
// a refusal names it: such as "result_file of step build", "put_back.folders[1].path",
// or "the step manifest" for the whole document. A step whose id is not of the id's form
// is steps[i].
func placeName(doc any, loc []string) string {
	step := ""
	if len(loc) >= 2 && loc[0] == "steps" {
		step = "steps[" + cut(loc[1], maxValue) + "]"
		object, _ := doc.(map[string]any)
		steps, _ := object["steps"].([]any)
		if i, err := strconv.Atoi(loc[1]); err == nil && i >= 0 && i < len(steps) {
			s, _ := steps[i].(map[string]any)
			if id, _ := s["id"].(string); idForm.MatchString(id) {
				step = "step " + cut(id, maxValue)
			}
		}
		loc = loc[2:]
	}
	var member strings.Builder
	for _, name := range loc {
		if _, err := strconv.Atoi(name); err == nil {
			member.WriteString("[" + name + "]")
			continue
		}
		if member.Len() > 0 {
			member.WriteString(".")
		}
		member.WriteString(cut(name, maxValue))
	}
	switch {
	case step != "" && member.Len() > 0:
		return member.String() + " of " + step
	case step != "":
		return step
	case member.Len() > 0:
		return member.String()
	}
	return "the step manifest"
}

// lessPlace orders two places in a document by their names, one by one: an index by its
// number, a member name by its text, and a place before the places inside it.
func lessPlace(a, b []string) int {
	for i := range min(len(a), len(b)) {
		x, errX := strconv.Atoi(a[i])
		y, errY := strconv.Atoi(b[i])
		if errX == nil && errY == nil && x != y {
			return x - y
		}
		if c := strings.Compare(a[i], b[i]); c != 0 {
			return c
		}
	}
	return len(a) - len(b)
}

// The bounds of a number in a manifest. The schema's check reads each number exactly,
// and its cost grows with the digits and the exponent: 200 numbers with the exponent
// 1000000 take seconds. A manifest's numbers are minutes, of at most 9 digits, and the
// app's port. A number written in more than [maxNumber] characters, such as `20.` and 100
// zeros, is refused although the schema takes it.
const (
	maxNumber   = 100
	maxExponent = 1000
)

// checkNumbers refuses each number in doc of more than [maxNumber] characters or with an
// exponent past ±[maxExponent], before the schema's check reads it.
func checkNumbers(doc any) error {
	// loc is the place of the value that walk reads: one stack, which a refusal copies.
	var loc []string
	var walk func(v any) error
	walk = func(v any) error {
		switch v := v.(type) {
		case map[string]any:
			for _, k := range slices.Sorted(maps.Keys(v)) {
				// A member name that a refusal does not print leaves the place at its
				// object.
				named := keyForm.MatchString(k)
				if named {
					loc = append(loc, k)
				}
				err := walk(v[k])
				if named {
					loc = loc[:len(loc)-1]
				}
				if err != nil {
					return err
				}
			}
		case []any:
			for i, item := range v {
				loc = append(loc, strconv.Itoa(i))
				err := walk(item)
				loc = loc[:len(loc)-1]
				if err != nil {
					return err
				}
			}
		case json.Number:
			if !numberInBounds(string(v)) {
				place := cut(placeName(doc, slices.Clone(loc)), maxPlace)
				return fmt.Errorf("Fix the number of %s.\nThe number of %s is %s. A number of the step manifest has "+
					"at most %d characters and an exponent from -%d to %d.",
					place, place, cut(string(v), maxValue), maxNumber, maxExponent, maxExponent)
			}
		}
		return nil
	}
	return walk(doc)
}

// numberInBounds reports whether number, a JSON number, has at most [maxNumber]
// characters and an exponent from -[maxExponent] to [maxExponent].
func numberInBounds(number string) bool {
	if len(number) > maxNumber {
		return false
	}
	i := strings.IndexAny(number, "eE")
	if i < 0 {
		return true
	}
	e, err := strconv.Atoi(strings.TrimPrefix(number[i+1:], "+"))
	return err == nil && e >= -maxExponent && e <= maxExponent
}

// checkMinutes checks the minutes of each step, each install and the start in doc, a
// manifest that passed the schema, before it is decoded: at most [maxMinutes], and at most
// runLimit in whole minutes unless runLimit is 0 or less. As in the schema, any number
// with no fraction is whole, such as 1.0 or 1e1; checkMinutes writes it back to doc as
// digits, which the decoder reads into an int, and the start's port too.
func checkMinutes(doc any, runLimit time.Duration) error {
	object := doc.(map[string]any)
	for _, s := range object["steps"].([]any) {
		step := s.(map[string]any)
		if err := checkEntryMinutes(step, "step "+cut(step["id"].(string), maxValue), runLimit); err != nil {
			return err
		}
	}
	installs, _ := object["install"].([]any)
	for i, in := range installs {
		if err := checkEntryMinutes(in.(map[string]any), fmt.Sprintf("install[%d]", i), runLimit); err != nil {
			return err
		}
	}
	if start, ok := object["start"].(map[string]any); ok {
		if err := checkEntryMinutes(start, "start", runLimit); err != nil {
			return err
		}
		// The schema has checked that the port is whole and from 1 to 65535.
		if n, ok := wholeNumber(string(start["port"].(json.Number))); ok {
			start["port"] = json.Number(strconv.FormatInt(n, 10))
		}
	}
	return nil
}

// checkEntryMinutes checks the minutes of entry, a step, an install or the start that a
// refusal names where, as [checkMinutes] says, and writes them back as digits.
func checkEntryMinutes(entry map[string]any, where string, runLimit time.Duration) error {
	limit := int64(runLimit / time.Minute)
	given := entry["minutes"].(json.Number)
	n, ok := wholeNumber(string(given))
	if !ok {
		return fmt.Errorf("Set minutes of %s to a whole number up to %d.\nminutes of %s is %s, and the most is %d.",
			where, maxMinutes, where, cut(string(given), maxValue), maxMinutes)
	}
	if runLimit > 0 && limit < 1 {
		return fmt.Errorf("Set the run's time limit to one minute or more for %s.\nThe run's time limit is %s, and the least minutes of %s is 1.",
			where, runLimit, where)
	}
	if runLimit > 0 && n > limit {
		return fmt.Errorf("Set minutes of %s to at most %d, the run's time limit.\nminutes of %s is %d, and the run's time limit is %d.",
			where, limit, where, n, limit)
	}
	entry["minutes"] = json.Number(strconv.FormatInt(n, 10))
	return nil
}

// maxDigits is the number of digits of [maxMinutes].
const maxDigits = 9

// wholeNumber is the value of number, a JSON number, when it is a whole number from 0 to
// [maxMinutes]; ok is false for a number with a fraction, a number with a minus sign,
// and a larger number. It counts digits, and multiplies no power of ten, so a large
// exponent, such as 1e400, costs no more than a small one.
func wholeNumber(number string) (n int64, ok bool) {
	mantissa, exponent, hasExponent := number, "", false
	if i := strings.IndexAny(number, "eE"); i >= 0 {
		mantissa, exponent, hasExponent = number[:i], number[i+1:], true
	}
	if strings.HasPrefix(mantissa, "-") {
		return 0, false
	}
	whole, fraction, _ := strings.Cut(mantissa, ".")
	digits := strings.TrimLeft(whole+fraction, "0")
	if digits == "" {
		return 0, true
	}
	// shift is the power of ten that digits, as a whole number, is multiplied by.
	shift := -int64(len(fraction))
	if hasExponent {
		e, err := strconv.ParseInt(strings.TrimPrefix(exponent, "+"), 10, 64)
		// With at most maxBytes digits, an exponent past ±2^30 makes a number far past
		// maxMinutes, or one with a fraction; the bound keeps shift from overflowing.
		// Parse has refused an exponent past ±maxExponent already.
		if err != nil || e > 1<<30 || e < -(1<<30) {
			return 0, false
		}
		shift += e
	}
	trimmed := strings.TrimRight(digits, "0")
	shift += int64(len(digits) - len(trimmed))
	digits = trimmed
	if shift < 0 || len(digits) > maxDigits || shift > int64(maxDigits-len(digits)) {
		return 0, false
	}
	n, err := strconv.ParseInt(digits+strings.Repeat("0", int(shift)), 10, 64)
	if err != nil || n > maxMinutes {
		return 0, false
	}
	return n, true
}

// checkPaths checks that each path is in its clean form, the form of git's paths, which
// places are compared with byte for byte: no empty name, such as checks//build.sh. The
// schema refuses the names . and .., and a / at either end; the folder . is allowed in
// put_back.folders.
func (m *Manifest) checkPaths() error {
	unclean := func(where, p string) error {
		if path.Clean(p) == p {
			return nil
		}
		return fmt.Errorf("Write %s in clean form.\n%s is %s; in clean form it is %s.",
			where, where, cut(p, maxValue), cut(path.Clean(p), maxValue))
	}
	for _, s := range m.Steps {
		id := cut(s.ID, maxValue)
		for i, p := range s.ReadOnly {
			if err := unclean(fmt.Sprintf("read_only[%d].path of step %s", i, id), p.Path); err != nil {
				return err
			}
		}
		if err := unclean("result_file of step "+id, s.ResultFile); err != nil {
			return err
		}
	}
	if m.PutBack == nil {
		return nil
	}
	for _, list := range m.putBackPlaces() {
		for i, p := range list.places {
			if err := unclean(fmt.Sprintf("%s[%d].path", list.name, i), p.Path); err != nil {
				return err
			}
		}
	}
	return nil
}

// checkIDs checks that each step id is used once, and that each id in put_back.steps is
// a step's and is listed once.
func (m *Manifest) checkIDs() error {
	ids := map[string]bool{}
	for _, s := range m.Steps {
		if ids[s.ID] {
			return fmt.Errorf("Rename one of the steps with id %[1]s.\nTwo steps have the id %[1]s.", cut(s.ID, maxValue))
		}
		ids[s.ID] = true
	}
	if m.PutBack == nil {
		return nil
	}
	again := map[string]bool{}
	for _, id := range m.PutBack.Steps {
		if !ids[id] {
			return fmt.Errorf("Remove %s from put_back.steps, or add a step with that id.\n"+
				"put_back.steps lists %s, and steps has no step with that id.", cut(id, maxValue), cut(id, maxValue))
		}
		if again[id] {
			return fmt.Errorf("Remove one %[1]s from put_back.steps.\nput_back.steps lists %[1]s twice.", cut(id, maxValue))
		}
		again[id] = true
	}
	return nil
}

// checkBase checks that put_back.base has one entry for each repository with a folder in
// put_back.folders, and none for a repository twice. An entry for a repository with no
// folder passes: the lock may list the commit of every repository of the run.
func (m *Manifest) checkBase() error {
	if m.PutBack == nil {
		return nil
	}
	base := map[string]bool{}
	for _, b := range m.PutBack.Base {
		if base[b.Repository] {
			return fmt.Errorf("Remove one put_back.base entry for %[1]s.\nput_back.base has two entries for %[1]s.", repositoryName(b.Repository))
		}
		base[b.Repository] = true
	}
	for _, f := range m.PutBack.Folders {
		if !base[f.Repository] {
			return fmt.Errorf("Add a put_back.base entry for %s.\nput_back.folders has folder %s of %s, and put_back.base has no entry for it.",
				repositoryName(f.Repository), cut(f.Path, maxValue), repositoryName(f.Repository))
		}
	}
	return nil
}

// checkInstalls checks that install has at most one entry for each repository, by name.
// [Manifest.CheckPlaces] checks the run's repository given both with no name and by its
// name.
func (m *Manifest) checkInstalls() error {
	seen := map[string]bool{}
	for _, in := range m.Install {
		if seen[in.Repository] {
			return fmt.Errorf("Remove one install entry for %[1]s.\ninstall has two entries for %[1]s.", repositoryName(in.Repository))
		}
		seen[in.Repository] = true
	}
	return nil
}

// checkResultFiles checks, by path, that the result file of each step lies outside each
// read_only place of the step in the step's repository, whatever the case of the letters.
// [Manifest.CheckPlaces] checks the same after links.
func (m *Manifest) checkResultFiles() error {
	for _, s := range m.Steps {
		for _, p := range s.ReadOnly {
			if p.Repository == s.Repository && within(s.ResultFile, p.Path) {
				return resultInReadOnly(s, p)
			}
		}
	}
	return nil
}

// within reports whether file is place or lies under it, whatever the case of the
// letters and the Unicode form of the names: on a file system that ignores both, such
// as the default of macOS, CHECKS/r.json is in checks. Comparing so refuses too much
// rather than too little.
func within(file, place string) bool {
	file, place = strings.ToLower(norm.NFC.String(file)), strings.ToLower(norm.NFC.String(place))
	return place == "" || file == place || strings.HasPrefix(file, place+"/")
}

// resultInReadOnly is the refusal of the result file of s in its read_only place p.
func resultInReadOnly(s Step, p Place) error {
	return fmt.Errorf("Move result_file of step %s out of its read_only places.\n"+
		"The result file %s is in read_only place %s, which the step cannot write.",
		cut(s.ID, maxValue), cut(s.ResultFile, maxValue), cut(p.Path, maxValue))
}

// unresolved is the refusal of place p, which where names, that err shows does not
// resolve inside its repository.
func unresolved(where string, p Place, err error) error {
	return fmt.Errorf("Fix %s: it does not resolve inside its repository.\nThe place is %s in %s: %s",
		where, cut(p.Path, maxValue), repositoryName(p.Repository), errText(err))
}

// placeList is a list of places of put_back with its name.
type placeList struct {
	name   string
	places []Place
}

// putBackPlaces are the folders and keep places of m's put_back, which is not nil.
func (m *Manifest) putBackPlaces() []placeList {
	return []placeList{{"put_back.folders", m.PutBack.Folders}, {"put_back.keep", m.PutBack.Keep}}
}

// CheckPlaces checks, on one clone of the run's repositories, that each read_only,
// folders and keep place, and each result_file, stays inside its repository after links,
// and that each result_file, after links, lies outside each read_only place of its step.
// It checks that each install's repository is one of the run's, and that no two installs
// are for one repository. roots has an [os.Root] for each repository of the run, "" for
// the run's repository, whose folder is the working folder; a result_file is in its
// step's repository. A repository whose root is the same folder as roots[""] is the run's
// repository too. dirs has the folder of each repository in the working folder, by the
// names of roots, with / between names and "." for the run's repository: a result_file is
// compared with the read_only places of a repository whose folder holds its own. A
// repository with no entry in dirs lies outside the folder of every other.
//
// A place that does not exist passes, such as a result file that the step has not
// written yet, when each link on its way leads to something that exists inside the
// repository; a link to nothing is refused, since its target could later be made to
// lead out. The check holds only until the clone changes: call it again after the
// put-back and right before the binds, skip or create a read_only place that does not
// exist before its bind, and read a result_file through an [os.Root]. The error's first
// line starts with the fix.
func (m *Manifest) CheckPlaces(roots map[string]*os.Root, dirs map[string]string) error {
	run := roots[""]
	if run == nil {
		return errors.New(`Give CheckPlaces the clone of the run's repository: roots has no "" entry.`)
	}
	rootFor := func(repo, where string) (*os.Root, error) {
		if r := roots[repo]; r != nil {
			return r, nil
		}
		return nil, fmt.Errorf("Use a repository of the run for %s.\nThe run has no repository %s.",
			where, cut(repo, maxValue))
	}
	// check refuses place p, which where names, unless it resolves inside its repository.
	check := func(p Place, where string) error {
		r, err := rootFor(p.Repository, where)
		if err != nil {
			return err
		}
		if err := inside(r, p.Path); err != nil {
			return unresolved(where, p, err)
		}
		return nil
	}
	for _, s := range m.Steps {
		id := cut(s.ID, maxValue)
		if _, err := rootFor(s.Repository, "step "+id); err != nil {
			return err
		}
		for i, p := range s.ReadOnly {
			if err := check(p, fmt.Sprintf("read_only[%d] of step %s", i, id)); err != nil {
				return err
			}
		}
		if err := check(Place{Repository: s.Repository, Path: s.ResultFile}, "result_file of step "+id); err != nil {
			return err
		}
	}
	if err := m.checkInstallRepositories(rootFor); err != nil {
		return err
	}
	if m.PutBack != nil {
		for i, b := range m.PutBack.Base {
			if _, err := rootFor(b.Repository, fmt.Sprintf("put_back.base[%d]", i)); err != nil {
				return err
			}
		}
		for _, list := range m.putBackPlaces() {
			for i, p := range list.places {
				if err := check(p, fmt.Sprintf("%s[%d]", list.name, i)); err != nil {
					return err
				}
			}
		}
	}
	return m.checkResolvedResultFiles(roots, dirs)
}

// checkInstallRepositories checks that the repository of each install is one of the
// run's, by rootFor, and that no two installs are for one repository, such as the run's
// repository given with no name and by its name: their roots are the same folder.
func (m *Manifest) checkInstallRepositories(rootFor func(repo, where string) (*os.Root, error)) error {
	var tops []fs.FileInfo
	for i, in := range m.Install {
		r, err := rootFor(in.Repository, fmt.Sprintf("install[%d]", i))
		if err != nil {
			return err
		}
		top, err := r.Stat(".")
		if err != nil {
			return fmt.Errorf("Fix the clone of %s: the stat of its folder failed.\n%w",
				repositoryName(in.Repository), err)
		}
		if j := slices.IndexFunc(tops, func(t fs.FileInfo) bool { return os.SameFile(t, top) }); j >= 0 {
			return fmt.Errorf("Remove install[%d] or install[%d]: both are for one repository.\n"+
				"They are for %s and %s, which are one repository.", j, i,
				repositoryName(m.Install[j].Repository), repositoryName(in.Repository))
		}
		tops = append(tops, top)
	}
	return nil
}

// checkResolvedResultFiles checks, after links and in any case, that each step's result
// file, in the folder of the step's repository, is outside its read_only places: the
// places of that repository, of a repository whose folder the result file's way passes,
// and of a repository whose folder holds the step's repository's folder, by dirs.
func (m *Manifest) checkResolvedResultFiles(roots map[string]*os.Root, dirs map[string]string) error {
	for _, s := range m.Steps {
		id := cut(s.ID, maxValue)
		home := roots[s.Repository]
		homeInfo, err := home.Stat(".")
		if err != nil {
			return fmt.Errorf("Fix the clone of %s: the stat of its folder failed.\n%w", repositoryName(s.Repository), err)
		}
		file, err := resolve(home, s.ResultFile)
		if err != nil {
			return unresolved("result_file of step "+id, Place{Repository: s.Repository, Path: s.ResultFile}, err)
		}
		for i, p := range s.ReadOnly {
			top, err := roots[p.Repository].Stat(".")
			if err != nil {
				return unresolved(fmt.Sprintf("read_only[%d] of step %s", i, id), p, err)
			}
			inRepo, ok := file, true
			if !os.SameFile(top, homeInfo) {
				inRepo, ok = below(home, file, top)
			}
			if !ok {
				inRepo, ok = enclosed(dirs, s.Repository, p.Repository, file)
			}
			if !ok {
				continue
			}
			place, err := resolve(roots[p.Repository], p.Path)
			if err != nil {
				return unresolved(fmt.Sprintf("read_only[%d] of step %s", i, id), p, err)
			}
			if within(inRepo, place) {
				return resultInReadOnly(s, p)
			}
		}
	}
	return nil
}

// enclosed is file, a path from the folder of repository inner, as a path from the folder
// of repository outer, when dirs shows that outer's folder holds inner's; ok is false when
// it does not, or when dirs lacks either repository. The folders have no link on their way:
// the clone makes each further repository's folder through folders only.
func enclosed(dirs map[string]string, inner, outer, file string) (rest string, ok bool) {
	in, okIn := dirs[inner]
	out, okOut := dirs[outer]
	switch {
	case !okIn || !okOut || in == out:
		return "", false
	case out == ".":
		return path.Join(in, file), true
	case strings.HasPrefix(in, out+"/"):
		return path.Join(strings.TrimPrefix(in, out+"/"), file), true
	}
	return "", false
}

// below is file, a path from root's folder with no link on its way, as a path from the
// folder top when a folder on file's way is top; ok is false when none is.
func below(root *os.Root, file string, top fs.FileInfo) (rest string, ok bool) {
	names := strings.Split(file, "/")
	for i := 1; i < len(names); i++ {
		fi, err := root.Lstat(filepath.FromSlash(path.Join(names[:i]...)))
		if err != nil {
			return "", false
		}
		if os.SameFile(fi, top) {
			return path.Join(names[i:]...), true
		}
	}
	return "", false
}

// maxLinks is the most links that [resolve] follows for one place.
const maxLinks = 40

// resolve is place, a path with / between names, with each link on it replaced by its
// target, as a path from root's folder; a name that does not exist, and each name after
// it, stays as it is. A link to an absolute path, a .. above root, or more than [maxLinks]
// links, is an error.
func resolve(root *os.Root, place string) (string, error) {
	todo := strings.Split(place, "/")
	var done []string
	missing := false
	links := 0
	for len(todo) > 0 {
		name := todo[0]
		todo = todo[1:]
		switch {
		case name == "" || name == ".":
			continue
		case name == "..":
			if len(done) == 0 {
				return "", fmt.Errorf("%s leads above the folder of its repository", cut(place, maxValue))
			}
			done = done[:len(done)-1]
			continue
		case missing:
			done = append(done, name)
			continue
		}
		at := path.Join(append(slices.Clone(done), name)...)
		fi, err := root.Lstat(filepath.FromSlash(at))
		switch {
		case errors.Is(err, fs.ErrNotExist):
			missing = true
			done = append(done, name)
			continue
		case err != nil:
			return "", err
		case fi.Mode()&fs.ModeSymlink == 0:
			done = append(done, name)
			continue
		}
		if links++; links > maxLinks {
			return "", fmt.Errorf("%s has more than %d links on its way", cut(place, maxValue), maxLinks)
		}
		target, err := root.Readlink(filepath.FromSlash(at))
		if err != nil {
			return "", err
		}
		target = filepath.ToSlash(target)
		if path.IsAbs(target) {
			return "", fmt.Errorf("%s is a link to an absolute path", cut(at, maxValue))
		}
		todo = append(strings.Split(target, "/"), todo...)
	}
	return path.Join(done...), nil
}

// inside returns nil when place, a path with / between names, resolves inside root after
// links. When a name of place does not exist, each name before it that is a link must
// resolve to something that exists inside root: [os.Root] stops at the first missing name,
// so a link such as missing/../../out would otherwise pass.
func inside(root *os.Root, place string) error {
	_, err := root.Stat(filepath.FromSlash(place))
	if err == nil || !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	prefix := ""
	for _, name := range strings.Split(place, "/") {
		prefix = path.Join(prefix, name)
		fi, err := root.Lstat(filepath.FromSlash(prefix))
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		if fi.Mode()&fs.ModeSymlink == 0 {
			continue
		}
		if _, err := root.Stat(filepath.FromSlash(prefix)); err != nil {
			return fmt.Errorf("%s is a link that does not resolve to anything inside: %s",
				cut(prefix, maxValue), errText(err))
		}
	}
	return nil
}

// repositoryName is repo as a message prints it.
func repositoryName(repo string) string {
	if repo == "" {
		return "the run's repository"
	}
	return "repository " + cut(repo, maxValue)
}

// errText is err as a refusal prints it, cut: the path of an [fs.PathError] to
// [maxValue] characters, and the whole text to [maxText].
func errText(err error) string {
	var pe *fs.PathError
	if errors.As(err, &pe) && err == error(pe) {
		return cut(pe.Op+" "+cut(pe.Path, maxValue)+": "+pe.Err.Error(), maxText)
	}
	return cut(err.Error(), maxText)
}

// cut is text, cut to at most limit characters with … after what is cut.
func cut(text string, limit int) string {
	if utf8.RuneCountInString(text) <= limit {
		return text
	}
	return string([]rune(text)[:limit]) + "…"
}
