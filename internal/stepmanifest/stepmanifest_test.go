package stepmanifest

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

// contractFile is the contract's schema, from the package's folder.
const contractFile = "../../contracts/harness/v1/step-manifest.schema.json"

// fixtures is the folder of the contract's step-manifest fixtures.
const fixtures = "../../contracts/harness/v1/fixtures/step-manifest"

// fixVerbs are the verbs that a refusal's first line starts with.
var fixVerbs = []string{"Add", "Fix", "Give", "Move", "Remove", "Rename", "Save", "Set", "Shorten", "Use", "Write"}

// checkRefusal fails t unless err is a refusal whose first line starts with a verb of
// fixVerbs, has at most 100 characters, and contains each of names.
func checkRefusal(t *testing.T, err error, names ...string) {
	t.Helper()
	if err == nil {
		t.Fatal("no error; want a refusal")
	}
	first, _, _ := strings.Cut(err.Error(), "\n")
	if verb, _, _ := strings.Cut(first, " "); !slices.Contains(fixVerbs, verb) {
		t.Errorf("first line %q starts with %q; want one of %v", first, verb, fixVerbs)
	}
	if n := utf8.RuneCountInString(first); n > 100 {
		t.Errorf("first line %q has %d characters; want at most 100", first, n)
	}
	for _, name := range names {
		if !strings.Contains(first, name) {
			t.Errorf("first line %q does not contain %q", first, name)
		}
	}
}

// TestEmbeddedSchemaIsTheContract keeps the package's copy of the schema equal to the
// contract's file, byte for byte.
func TestEmbeddedSchemaIsTheContract(t *testing.T) {
	want, err := os.ReadFile(contractFile)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(manifestSchema, want) {
		t.Fatalf("internal/stepmanifest/step-manifest.schema.json differs from %s", contractFile)
	}
}

// TestParseFixtures parses each fixture of the contract: one whose name ends in
// -fails.json is refused for the schema, and any other is read.
func TestParseFixtures(t *testing.T) {
	files, err := filepath.Glob(filepath.Join(fixtures, "*.json"))
	if err != nil || len(files) == 0 {
		t.Fatalf("no fixtures under %s: %v", fixtures, err)
	}
	for _, f := range files {
		data, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		_, err = Parse(data, 30*time.Minute)
		if !strings.HasSuffix(f, "-fails.json") {
			if err != nil {
				t.Errorf("%s: %v", f, err)
			}
			continue
		}
		if err == nil {
			t.Errorf("%s was read; want a refusal", f)
			continue
		}
		first, second, _ := strings.Cut(err.Error(), "\n")
		const rules = " does not match contracts/harness/v1/step-manifest.schema.json: "
		if !strings.HasPrefix(first, "Fix ") || !strings.HasPrefix(strings.ToLower(second), strings.TrimSuffix(strings.TrimPrefix(first, "Fix "), ".")+rules) {
			t.Errorf("%s: %v; want Fix <place>., then <place>%q", f, err, rules)
		}
		checkRefusal(t, err)
	}
}

// TestParseReadsEachMember reads the contract's fixture valid.json into each member of
// the types.
func TestParseReadsEachMember(t *testing.T) {
	data, err := os.ReadFile(filepath.Join(fixtures, "valid.json"))
	if err != nil {
		t.Fatal(err)
	}
	m, err := Parse(data, 0)
	if err != nil {
		t.Fatal(err)
	}
	const api = "example-org/api"
	want := &Manifest{
		Steps: []Step{
			{ID: "build", Command: "sh checks/build.sh", ResultFile: "out/build.json", Minutes: 20,
				ReadOnly: []Place{{Path: "checks/build.sh"}}},
			{ID: "api-check", Repository: api, Command: "sh api/checks/run.sh",
				ResultFile: "out/api-check.json", Minutes: 10,
				ReadOnly: []Place{{Repository: api, Path: "checks/run.sh"}, {Path: "checks/support files/data.txt"}}},
		},
		PutBack: &PutBack{
			Base: []Base{
				{Commit: "0123456789abcdef0123456789abcdef01234567"},
				{Repository: api, Commit: strings.Repeat("0123456789abcdef", 4)},
			},
			Folders: []Place{{Path: "checks"}, {Repository: api, Path: "."}},
			Keep:    []Place{{Path: "checks/fixtures/input.txt"}},
			Steps:   []string{"build"},
		},
		Install: []Install{
			{Command: "sh checks/install.sh", Minutes: 10},
			{Repository: api, Command: "sh checks/install.sh", Minutes: 5},
		},
		Start: &Start{Command: "sh checks/start.sh", Port: 8080, Minutes: 5, Resolve: "sh checks/resolve-images.sh"},
	}
	if !reflect.DeepEqual(m, want) {
		t.Fatalf("got %+v\nwant %+v", m, want)
	}
}

// TestParseReadsTheInputs reads the contract's fixture valid-inputs.json: Inputs has the
// artifact types in the manifest's order.
func TestParseReadsTheInputs(t *testing.T) {
	data, err := os.ReadFile(filepath.Join(fixtures, "valid-inputs.json"))
	if err != nil {
		t.Fatal(err)
	}
	m, err := Parse(data, 0)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"demo-script", "design-spec"}; !slices.Equal(m.Inputs, want) {
		t.Fatalf("inputs %q, want %q", m.Inputs, want)
	}
}

// TestParseReadsTheHarness reads the contract's fixture valid-harness.json: Harness is true
// for the step that sets it, and false for the step that leaves it out.
func TestParseReadsTheHarness(t *testing.T) {
	data, err := os.ReadFile(filepath.Join(fixtures, "valid-harness.json"))
	if err != nil {
		t.Fatal(err)
	}
	m, err := Parse(data, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(m.Steps) != 2 || !m.Steps[0].Harness || m.Steps[1].Harness {
		t.Fatalf("steps %+v, want harness on film alone", m.Steps)
	}
}

// TestParseReadsTheVariables reads the contract's fixture valid-variables.json: Variables
// is true for the step that sets it, and false for the step that leaves it out.
func TestParseReadsTheVariables(t *testing.T) {
	data, err := os.ReadFile(filepath.Join(fixtures, "valid-variables.json"))
	if err != nil {
		t.Fatal(err)
	}
	m, err := Parse(data, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(m.Steps) != 2 || !m.Steps[0].Variables || m.Steps[1].Variables {
		t.Fatalf("steps %+v, want variables on film alone", m.Steps)
	}
}

// manifest is a step manifest with the steps, and with put_back when putBack is not "".
func manifest(putBack string, steps ...string) []byte {
	doc := `{"steps": [` + strings.Join(steps, ", ") + `]`
	if putBack != "" {
		doc += `, "put_back": ` + putBack
	}
	return []byte(doc + "}")
}

// step is a step with id and minutes, the result file out/<id>.json, and read_only.
func step(id, minutes, readOnly string) string {
	return `{"id": "` + id + `", "command": "sh run.sh", "result_file": "out/` + id + `.json", ` +
		`"minutes": ` + minutes + `, "read_only": [` + readOnly + `]}`
}

// withInstall is a step manifest with the step build and the install entries.
func withInstall(entries ...string) []byte {
	return []byte(`{"steps": [` + step("build", "5", "") + `], "install": [` + strings.Join(entries, ", ") + `]}`)
}

// withStart is a step manifest with the step build and start, a JSON object.
func withStart(start string) []byte {
	return []byte(`{"steps": [` + step("build", "5", "") + `], "start": ` + start + `}`)
}

// install is an install entry for repo, "" for the run's repository, with minutes.
func install(repo, minutes string) string {
	if repo == "" {
		return `{"command": "sh checks/install.sh", "minutes": ` + minutes + `}`
	}
	return `{"repository": "` + repo + `", "command": "sh checks/install.sh", "minutes": ` + minutes + `}`
}

// withResult is a step with id whose result file is file and whose read_only is readOnly.
func withResult(id, file, readOnly string) string {
	return `{"id": "` + id + `", "command": "sh run.sh", "result_file": "` + file + `", ` +
		`"minutes": 5, "read_only": [` + readOnly + `]}`
}

// commitA and commitB are two commit ids.
const (
	commitA = `"0123456789abcdef0123456789abcdef01234567"`
	commitB = `"89abcdef0123456789abcdef0123456789abcdef"`
)

// TestParseChecksTheRulesTheSchemaCannotState reads each manifest that passes the schema:
// it is read, or refused with a first line that starts with the fix and contains the
// step id or the place.
func TestParseChecksTheRulesTheSchemaCannotState(t *testing.T) {
	const thirty = 30 * time.Minute
	putBack := func(base, folders, steps string) string {
		return `{"base": [` + base + `], "folders": [` + folders + `], "keep": [], "steps": [` + steps + `]}`
	}
	for _, c := range []struct {
		name     string
		data     []byte
		runLimit time.Duration
		// first is the refusal's text, or its first line, "" when the manifest is read.
		first string
	}{
		{"minutes at the limit", manifest("", step("build", "30", "")), thirty, ""},
		{"minutes over the limit", manifest("", step("lint", "5", ""), step("build", "45", "")), thirty,
			"Set minutes of step build to at most 30, the run's time limit.\nminutes of step build is 45, and the run's time limit is 30."},
		{"a limit of whole minutes and seconds", manifest("", step("build", "31", "")), thirty + 30*time.Second,
			"Set minutes of step build to at most 30, the run's time limit.\nminutes of step build is 31, and the run's time limit is 30."},
		// 153722867 minutes is the most that a time.Duration holds.
		{"the most minutes and no limit", manifest("", step("build", "153722867", "")), 0, ""},
		{"minutes past a time.Duration and no limit", manifest("", step("build", "153722868", "")), 0,
			"Set minutes of step build to a whole number up to 153722867.\nminutes of step build is 153722868, and the most is 153722867."},
		{"the largest int64 minutes and no limit", manifest("", step("build", "9223372036854775807", "")), 0,
			"Set minutes of step build to a whole number up to 153722867.\nminutes of step build is 9223372036854775807, and the most is 153722867."},
		{"minutes past a time.Duration and a limit", manifest("", step("build", "153722868", "")), thirty,
			"Set minutes of step build to a whole number up to 153722867.\nminutes of step build is 153722868, and the most is 153722867."},
		{"minutes that do not fit", manifest("", step("build", "99999999999999999999", "")), 0,
			"Set minutes of step build to a whole number up to 153722867.\nminutes of step build is 99999999999999999999, and the most is 153722867."},
		{"minutes of a million digits", manifest("", step("build", strings.Repeat("9", 1<<20), "")), 0,
			"Fix the number of minutes of step build.\nThe number of minutes of step build is " + strings.Repeat("9", 30) + "…. A number of the step manifest has " +
				"at most 100 characters and an exponent from -1000 to 1000."},
		{"minutes with an exponent of a million", manifest("", step("build", "1e1000000", "")), 0,
			"Fix the number of minutes of step build.\nThe number of minutes of step build is 1e1000000. A number of the step manifest has " +
				"at most 100 characters and an exponent from -1000 to 1000."},
		{"minutes with an exponent of minus a million", manifest("", step("build", "1e-1000000", "")), 0,
			"Fix the number of minutes of step build."},
		{"minutes with an exponent of 1000", manifest("", step("build", "1e1000", "")), 0,
			"Set minutes of step build to a whole number up to 153722867.\nminutes of step build is 1e1000, and the most is 153722867."},
		{"a long number in a member of an odd name", manifest("", `{"id": "build", "command": "sh run.sh", `+
			`"result_file": "r.json", "minutes": 5, "read_only": [], "a\nb": 1e2000}`), 0,
			"Fix the number of step build."},
		{"minutes with a large exponent", manifest("", step("build", "1e400", "")), 0,
			"Set minutes of step build to a whole number up to 153722867.\nminutes of step build is 1e400, and the most is 153722867."},
		{"minutes of 1e20", manifest("", step("build", "1e20", "")), 0,
			"Set minutes of step build to a whole number up to 153722867.\nminutes of step build is 1e20, and the most is 153722867."},
		{"one more than the most minutes, with an exponent", manifest("", step("build", "1.53722868e8", "")), 0,
			"Set minutes of step build to a whole number up to 153722867.\nminutes of step build is 1.53722868e8, and the most is 153722867."},
		{"the most minutes, with an exponent", manifest("", step("build", "1.53722867E+8", "")), 0, ""},
		{"minutes with an exponent over the limit", manifest("", step("build", "4.5e1", "")), thirty,
			"Set minutes of step build to at most 30, the run's time limit.\nminutes of step build is 45, and the run's time limit is 30."},
		{"an id twice", manifest("", step("build", "5", ""), step("lint", "5", ""), step("build", "5", "")), thirty,
			"Rename one of the steps with id build.\nTwo steps have the id build."},
		{"put_back.steps lists a step", manifest(putBack(`{"commit": `+commitA+`}`, `{"path": "checks"}`, `"build"`),
			step("build", "5", "")), thirty, ""},
		{"put_back.steps lists no step", manifest(putBack(`{"commit": `+commitA+`}`, `{"path": "checks"}`, `"build", "lint"`),
			step("build", "5", "")), thirty,
			"Remove lint from put_back.steps, or add a step with that id.\nput_back.steps lists lint, and steps has no step with that id."},
		{"put_back.steps lists a step twice", manifest(putBack(`{"commit": `+commitA+`}`, `{"path": "checks"}`, `"build", "build"`),
			step("build", "5", "")), thirty,
			"Remove one build from put_back.steps.\nput_back.steps lists build twice."},
		{"no base for the run's repository", manifest(putBack(`{"repository": "example-org/api", "commit": `+commitA+`}`,
			`{"repository": "example-org/api", "path": "."}, {"path": "checks"}`, `"build"`), step("build", "5", "")), thirty,
			"Add a put_back.base entry for the run's repository.\nput_back.folders has folder checks of the run's repository, and put_back.base has no entry for it."},
		{"no base for a further repository", manifest(putBack(`{"commit": `+commitA+`}`,
			`{"path": "checks"}, {"repository": "example-org/api", "path": "tests"}`, `"build"`), step("build", "5", "")), thirty,
			"Add a put_back.base entry for repository example-org/api.\nput_back.folders has folder tests of repository example-org/api, and put_back.base has no entry for it."},
		{"the run's repository twice in base", manifest(putBack(`{"commit": `+commitA+`}, {"commit": `+commitB+`}`,
			`{"path": "checks"}`, `"build"`), step("build", "5", "")), thirty,
			"Remove one put_back.base entry for the run's repository.\nput_back.base has two entries for the run's repository."},
		{"a further repository twice in base", manifest(putBack(`{"commit": `+commitA+`}, `+
			`{"repository": "example-org/api", "commit": `+commitA+`}, {"repository": "example-org/api", "commit": `+commitB+`}`,
			`{"path": "checks"}`, `"build"`), step("build", "5", "")), thirty,
			"Remove one put_back.base entry for repository example-org/api.\nput_back.base has two entries for repository example-org/api."},
		{"a base for a repository with no folder", manifest(putBack(`{"commit": `+commitA+`}, `+
			`{"repository": "example-org/api", "commit": `+commitB+`}`, `{"path": "checks"}`, `"build"`),
			step("build", "5", "")), thirty, ""},
		{"a result file outside read_only", manifest("", withResult("build", "checks-out/r.json",
			`{"path": "checks"}, {"path": "out/build.json"}`)), thirty, ""},
		{"a result file that is a read_only place", manifest("", withResult("build", "out/r.json",
			`{"path": "checks"}, {"path": "out/r.json"}`)), thirty,
			"Move result_file of step build out of its read_only places.\nThe result file out/r.json is in read_only place out/r.json, which the step cannot write."},
		{"a result file in a read_only folder", manifest("", withResult("build", "checks/out/r.json",
			`{"path": "checks"}`)), thirty,
			"Move result_file of step build out of its read_only places.\nThe result file checks/out/r.json is in read_only place checks, which the step cannot write."},
		{"a result file in a read_only folder, in capitals", manifest("", withResult("build", "CHECKS/r.json",
			`{"path": "checks"}`)), thirty,
			"Move result_file of step build out of its read_only places.\nThe result file CHECKS/r.json is in read_only place checks, which the step cannot write."},
		{"a result file in a read_only folder, decomposed", manifest("", withResult("build", "che\u0301cks/r.json",
			`{"path": "ch\u00e9cks"}`)), thirty,
			"Move result_file of step build out of its read_only places.\nThe result file che\u0301cks/r.json is in read_only place ch\u00e9cks, which the step cannot write."},
		{"a result file with two slashes", manifest("", withResult("build", "out//r.json", "")), thirty,
			"Write result_file of step build in clean form.\nresult_file of step build is out//r.json; in clean form it is out/r.json."},
		{"a read_only place with two slashes", manifest("", withResult("build", "r.json", `{"path": "checks//a.sh"}`)), thirty,
			"Write read_only[0].path of step build in clean form.\nread_only[0].path of step build is checks//a.sh; in clean form it is checks/a.sh."},
		{"a folder with two slashes", manifest(putBack(`{"commit": `+commitA+`}`, `{"path": "checks//unit"}`, `"build"`),
			step("build", "5", "")), thirty,
			"Write put_back.folders[0].path in clean form.\nput_back.folders[0].path is checks//unit; in clean form it is checks/unit."},
		{"a keep place with two slashes", manifest(`{"base": [{"commit": `+commitA+`}], "folders": [{"path": "."}], `+
			`"keep": [{"path": "a//b"}], "steps": ["build"]}`, step("build", "5", "")), thirty,
			"Write put_back.keep[0].path in clean form.\nput_back.keep[0].path is a//b; in clean form it is a/b."},
		{"a long path with two slashes", manifest("", withResult("build", strings.Repeat("a", 50)+"//r.json", "")), thirty,
			"Write result_file of step build in clean form.\nresult_file of step build is " + strings.Repeat("a", 30) + "…; in clean form it is " + strings.Repeat("a", 30) + "…."},
		{"a result file and a read_only place of a further repository", manifest("", withResult("build", "checks/r.json",
			`{"repository": "example-org/api", "path": "checks"}`)), thirty, ""},
		{"a further repository's step with a result file in its read_only folder", manifest("",
			`{"id": "build", "repository": "example-org/api", "command": "sh run.sh", "result_file": "checks/r.json", `+
				`"minutes": 5, "read_only": [{"repository": "example-org/api", "path": "checks"}]}`), thirty,
			"Move result_file of step build out of its read_only places.\nThe result file checks/r.json is in read_only place checks, which the step cannot write."},
		{"a further repository's step and a read_only place of the run's repository", manifest("",
			`{"id": "build", "repository": "example-org/api", "command": "sh run.sh", "result_file": "checks/r.json", `+
				`"minutes": 5, "read_only": [{"path": "checks"}]}`), thirty, ""},
		{"a limit under one minute", manifest("", step("build", "1", "")), 30 * time.Second,
			"Set the run's time limit to one minute or more for step build.\nThe run's time limit is 30s, and the least minutes of step build is 1."},
		{"not JSON", []byte(`{"steps": [`), thirty, "Write the step manifest as one JSON object."},
		{"bytes that are not UTF-8", []byte(`{"steps": [` + withResult("build", "r\xff.json", "") + `]}`), thirty,
			"Save the step manifest as UTF-8.\nThe step manifest has bytes that are not UTF-8."},
		{"more bytes than the limit", append(manifest("", step("build", "5", "")), bytes.Repeat([]byte(" "), maxBytes)...), thirty,
			fmt.Sprintf("Shorten the step manifest to at most %d bytes.\nThe step manifest has %d bytes.", maxBytes,
				len(manifest("", step("build", "5", "")))+maxBytes)},
		{"bytes at the limit", append(manifest("", step("build", "5", "")),
			bytes.Repeat([]byte(" "), maxBytes-len(manifest("", step("build", "5", ""))))...), thirty, ""},
		{"two JSON values", append(manifest("", step("build", "5", "")), "{}"...), thirty,
			"Write the step manifest as one JSON object."},
		{"no install entry", withInstall(), thirty, ""},
		{"an install for each repository, at the limit", withInstall(install("", "30"), install("example-org/api", "5")),
			thirty, ""},
		{"install minutes over the limit", withInstall(install("", "5"), install("example-org/api", "45")), thirty,
			"Set minutes of install[1] to at most 30, the run's time limit.\nminutes of install[1] is 45, and the run's time limit is 30."},
		{"install minutes with an exponent over the limit", withInstall(install("", "4.5e1")), thirty,
			"Set minutes of install[0] to at most 30, the run's time limit.\nminutes of install[0] is 45, and the run's time limit is 30."},
		{"install minutes past a time.Duration and no limit", withInstall(install("", "153722868")), 0,
			"Set minutes of install[0] to a whole number up to 153722867.\nminutes of install[0] is 153722868, and the most is 153722867."},
		{"install minutes with an exponent of a million", withInstall(install("", "1e1000000")), 0,
			"Fix the number of install[0].minutes."},
		{"step minutes over the limit before install minutes", []byte(`{"steps": [` + step("build", "45", "") +
			`], "install": [` + install("", "50") + `]}`), thirty,
			"Set minutes of step build to at most 30, the run's time limit.\nminutes of step build is 45, and the run's time limit is 30."},
		{"the run's repository twice in install", withInstall(install("", "5"), install("", "10")), thirty,
			"Remove one install entry for the run's repository.\ninstall has two entries for the run's repository."},
		{"a further repository twice in install", withInstall(install("example-org/api", "5"), install("", "5"),
			install("example-org/api", "10")), thirty,
			"Remove one install entry for repository example-org/api.\ninstall has two entries for repository example-org/api."},
		{"start at the limit", withStart(`{"command": "sh start.sh", "port": 8080, "minutes": 30}`), thirty, ""},
		{"start minutes over the limit", withStart(`{"command": "sh start.sh", "port": 8080, "minutes": 45}`), thirty,
			"Set minutes of start to at most 30, the run's time limit.\nminutes of start is 45, and the run's time limit is 30."},
		{"start minutes past a time.Duration and no limit",
			withStart(`{"command": "sh start.sh", "port": 8080, "minutes": 153722868}`), 0,
			"Set minutes of start to a whole number up to 153722867.\nminutes of start is 153722868, and the most is 153722867."},
	} {
		t.Run(c.name, func(t *testing.T) {
			m, err := Parse(c.data, c.runLimit)
			if c.first == "" {
				if err != nil {
					t.Fatal(err)
				}
				if m == nil || len(m.Steps) == 0 {
					t.Fatalf("got %+v; want the manifest", m)
				}
				return
			}
			if m != nil {
				t.Errorf("got %+v; want no manifest", m)
			}
			checkRefusal(t, err)
			// want is the first line, or the whole text when it has two lines.
			got := err.Error()
			if !strings.Contains(c.first, "\n") {
				got, _, _ = strings.Cut(got, "\n")
			}
			if got != c.first {
				t.Errorf("error:\n%s\nwant:\n%s", got, c.first)
			}
		})
	}
}

// TestParseReadsWholeInstallMinutes reads install minutes written with a fraction of
// zeros or an exponent, as the schema takes them, into whole minutes.
func TestParseReadsWholeInstallMinutes(t *testing.T) {
	m, err := Parse(withInstall(install("", "1.0e1"), install("example-org/api", "5.00")), 30*time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	want := []Install{{Command: "sh checks/install.sh", Minutes: 10},
		{Repository: "example-org/api", Command: "sh checks/install.sh", Minutes: 5}}
	if !reflect.DeepEqual(m.Install, want) {
		t.Fatalf("install is %+v; want %+v", m.Install, want)
	}
}

// TestParseReadsAWholeStartPortAndMinutes reads the start's port and minutes written with
// a fraction of zeros or an exponent, as the schema takes them, into whole numbers.
func TestParseReadsAWholeStartPortAndMinutes(t *testing.T) {
	m, err := Parse(withStart(`{"command": "sh start.sh", "port": 8.08e3, "minutes": 1.0e1}`), 30*time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if want := (&Start{Command: "sh start.sh", Port: 8080, Minutes: 10}); !reflect.DeepEqual(m.Start, want) {
		t.Fatalf("start is %+v; want %+v", m.Start, want)
	}
}

// TestParseReadsTheLastOfAKeyGivenTwice reads a step whose read_only is given twice, the
// first time with a repository that the schema refuses: the step has the second value,
// which the schema checked, and not both merged.
func TestParseReadsTheLastOfAKeyGivenTwice(t *testing.T) {
	m, err := Parse(manifest("", `{"id": "build", "command": "sh run.sh", "result_file": "r.json", `+
		`"minutes": 5, "read_only": [{"repository": "..", "path": "p"}], "read_only": [{"path": "p"}]}`), 0)
	if err != nil {
		t.Fatal(err)
	}
	if want := []Place{{Path: "p"}}; !reflect.DeepEqual(m.Steps[0].ReadOnly, want) {
		t.Fatalf("read_only is %+v; want %+v", m.Steps[0].ReadOnly, want)
	}
}

// repoLayout makes in dir the files and links of a test repository whose folder sits
// beside the folder outside, which holds secret.txt.
func repoLayout(t *testing.T, dir string) {
	t.Helper()
	outside := filepath.Join(filepath.Dir(dir), "outside")
	for _, d := range []string{filepath.Join(dir, "checks"), outside} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, f := range []string{filepath.Join(dir, "checks", "build.sh"), filepath.Join(dir, "file.txt"),
		filepath.Join(outside, "secret.txt")} {
		if err := os.WriteFile(f, []byte("x\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for link, target := range map[string]string{
		"inside-link":   "checks",
		"out-link":      "../outside",
		"abs-link":      filepath.Join(outside, "secret.txt"),
		"dangling-abs":  filepath.Join(outside, "missing.txt"),
		"dangling-rel":  "../outside/missing.txt",
		"checks/up-out": "../../outside/secret.txt",
		"dangling-in":   "checks/missing.txt",
		"trap":          "missing/../../outside/secret.txt",
		"trap-dir":      "missing/../..",
		"loop":          "loop",
	} {
		if err := os.Symlink(target, filepath.Join(dir, link)); err != nil {
			t.Fatal(err)
		}
	}
}

// openRoot opens dir as an [os.Root] that t closes.
func openRoot(t *testing.T, dir string) *os.Root {
	t.Helper()
	r, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { r.Close() })
	return r
}

// TestCheckPlaces checks each kind of place, in the run's repository and in a further
// repository, a result_file in its step's: a file, a folder or a link that stays inside,
// and a place that does not exist, pass; a link that leads out of the repository, before
// or at the place's last name, a link to nothing, such as missing/../../outside, which
// would lead out once missing exists, a link loop, and a place under a file, are refused.
func TestCheckPlaces(t *testing.T) {
	base := t.TempDir()
	work := filepath.Join(base, "work", "repo")
	api := filepath.Join(base, "api", "repo")
	repoLayout(t, work)
	repoLayout(t, api)
	roots := map[string]*os.Root{"": openRoot(t, work), "example-org/api": openRoot(t, api)}
	// on makes a manifest whose one place of kind is p, in repository repo.
	on := func(kind, repo, p string) *Manifest {
		place := Place{Repository: repo, Path: p}
		s := Step{ID: "build", Command: "sh run.sh", ResultFile: "out/build.json", Minutes: 5}
		pb := &PutBack{Base: []Base{{Commit: "c"}, {Repository: "example-org/api", Commit: "c"}},
			Folders: []Place{{Path: "."}, {Repository: "example-org/api", Path: "."}}, Steps: []string{"build"}}
		switch kind {
		case "read_only":
			s.ReadOnly = []Place{place}
		case "result_file":
			s.Repository, s.ResultFile = repo, p
		case "put_back.folders":
			pb.Folders = append(pb.Folders, place)
		case "put_back.keep":
			pb.Keep = []Place{place}
		}
		return &Manifest{Steps: []Step{s}, PutBack: pb}
	}
	for _, c := range []struct {
		path string
		ok   bool
	}{
		{"checks/build.sh", true},
		{"checks", true},
		{"checks/missing.txt", true},
		{"new/folder/r.json", true},
		{"inside-link/build.sh", true},
		{"inside-link", true},
		{"out-link", false},
		{"out-link/secret.txt", false},
		{"out-link/missing.txt", false},
		{"out-link/new/r.json", false},
		{"abs-link", false},
		{"dangling-abs", false},
		{"dangling-rel", false},
		{"checks/up-out", false},
		{"file.txt/r.json", false},
		{"dangling-in", false},
		{"trap", false},
		{"trap-dir", false},
		{"trap-dir/outside", false},
		{"trap-dir/new/r.json", false},
		{"loop", false},
	} {
		for _, kind := range []string{"read_only", "result_file", "put_back.folders", "put_back.keep"} {
			for _, repo := range []string{"", "example-org/api"} {
				t.Run(kind+" "+repo+" "+c.path, func(t *testing.T) {
					err := on(kind, repo, c.path).CheckPlaces(roots, nil)
					if c.ok {
						if err != nil {
							t.Fatal(err)
						}
						return
					}
					member := map[string]string{"read_only": "read_only[0] of step build",
						"result_file": "result_file of step build", "put_back.folders": "put_back.folders[2]",
						"put_back.keep": "put_back.keep[0]"}[kind]
					checkRefusal(t, err, "Fix "+member+": ")
					if err != nil && !strings.Contains(err.Error(), "\nThe place is "+c.path+" in ") {
						t.Errorf("%v\nhas no line with the place %s", err, c.path)
					}
				})
			}
		}
	}
	if err := on("put_back.folders", "", ".").CheckPlaces(roots, nil); err != nil {
		t.Errorf("the folder .: %v", err)
	}
}

// TestCheckPlacesNeedsARootForEachRepository refuses a manifest that names a repository
// that roots has no root for, or a nil root for, in a step, a place or put_back.base,
// with a first line that names the step or the place.
func TestCheckPlacesNeedsARootForEachRepository(t *testing.T) {
	work := filepath.Join(t.TempDir(), "repo")
	if err := os.Mkdir(work, 0o755); err != nil {
		t.Fatal(err)
	}
	root := openRoot(t, work)
	const api = "example-org/api"
	s := Step{ID: "build", Command: "sh run.sh", ResultFile: "r.json", Minutes: 5}
	for _, c := range []struct {
		name  string
		m     *Manifest
		roots map[string]*os.Root
		first string
	}{
		{"the run's repository", &Manifest{Steps: []Step{s}}, map[string]*os.Root{api: root},
			`Give CheckPlaces the clone of the run's repository: roots has no "" entry.`},
		{"a nil root", &Manifest{Steps: []Step{s}}, map[string]*os.Root{"": nil},
			`Give CheckPlaces the clone of the run's repository: roots has no "" entry.`},
		{"a step's repository", &Manifest{Steps: []Step{{ID: "build", Repository: api, ResultFile: "r.json"}}},
			map[string]*os.Root{"": root},
			"Use a repository of the run for step build.\nThe run has no repository example-org/api."},
		{"a read_only place", &Manifest{Steps: []Step{{ID: "build", ResultFile: "r.json",
			ReadOnly: []Place{{Repository: api, Path: "a"}}}}}, map[string]*os.Root{"": root},
			"Use a repository of the run for read_only[0] of step build.\nThe run has no repository example-org/api."},
		{"put_back.base", &Manifest{Steps: []Step{s}, PutBack: &PutBack{Base: []Base{{Repository: api}}}},
			map[string]*os.Root{"": root},
			"Use a repository of the run for put_back.base[0].\nThe run has no repository example-org/api."},
		{"put_back.folders", &Manifest{Steps: []Step{s}, PutBack: &PutBack{Folders: []Place{{Repository: api, Path: "."}}}},
			map[string]*os.Root{"": root},
			"Use a repository of the run for put_back.folders[0].\nThe run has no repository example-org/api."},
		{"put_back.keep", &Manifest{Steps: []Step{s}, PutBack: &PutBack{Keep: []Place{{Repository: api, Path: "a"}}}},
			map[string]*os.Root{"": root},
			"Use a repository of the run for put_back.keep[0].\nThe run has no repository example-org/api."},
		{"install", &Manifest{Steps: []Step{s}, Install: []Install{{Command: "c", Minutes: 1},
			{Repository: api, Command: "c", Minutes: 1}}}, map[string]*os.Root{"": root},
			"Use a repository of the run for install[1].\nThe run has no repository example-org/api."},
	} {
		t.Run(c.name, func(t *testing.T) {
			err := c.m.CheckPlaces(c.roots, nil)
			if err == nil {
				t.Fatal("no error; want a refusal")
			}
			if err.Error() != c.first {
				t.Errorf("error:\n%s\nwant:\n%s", err, c.first)
			}
		})
	}
	if err := (&Manifest{Steps: []Step{s}}).CheckPlaces(map[string]*os.Root{"": root}, nil); err != nil {
		t.Errorf("a root for each repository: %v", err)
	}
}

// TestCheckPlacesComparesTheResultFileAfterLinks refuses a result file that lies in a
// read_only place of its step after links, whatever the case of the letters, and with the
// run's repository named by a name whose root is the same folder. A read_only place of a
// further repository whose folder lies outside the working folder is not compared.
func TestCheckPlacesComparesTheResultFileAfterLinks(t *testing.T) {
	base := t.TempDir()
	work := filepath.Join(base, "work", "repo")
	api := filepath.Join(base, "api", "repo")
	repoLayout(t, work)
	repoLayout(t, api)
	roots := map[string]*os.Root{"": openRoot(t, work), "example-org/web": openRoot(t, work),
		"example-org/api": openRoot(t, api)}
	for _, c := range []struct {
		name, result string
		readOnly     Place
		ok           bool
	}{
		{"a link to the read_only folder", "inside-link/r.json", Place{Path: "checks"}, false},
		{"a link to the read_only folder, missing below", "inside-link/new/r.json", Place{Path: "checks"}, false},
		{"a read_only place that is a link", "checks/r.json", Place{Path: "inside-link"}, false},
		{"capitals", "CHECKS/r.json", Place{Path: "checks"}, false},
		{"the run's repository by name", "checks/r.json", Place{Repository: "example-org/web", Path: "checks"}, false},
		{"a further repository", "checks/r.json", Place{Repository: "example-org/api", Path: "checks"}, true},
		{"beside the read_only folder", "out/r.json", Place{Path: "checks"}, true},
		{"a link beside the read_only file", "inside-link/r.json", Place{Path: "checks/build.sh"}, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			m := &Manifest{Steps: []Step{{ID: "build", ResultFile: c.result, ReadOnly: []Place{c.readOnly}}}}
			err := m.CheckPlaces(roots, nil)
			if c.ok {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			checkRefusal(t, err, "Move result_file of step build out of its read_only places.")
			if err != nil && !strings.Contains(err.Error(), " is in read_only place "+c.readOnly.Path+", ") {
				t.Errorf("%v\nhas no line with the place %s", err, c.readOnly.Path)
			}
		})
	}
}

// TestCheckPlacesTakesOneInstallForEachFolder refuses two installs whose repositories have
// one folder, such as the run's repository with no name and by its name, and reads an
// install for each repository.
func TestCheckPlacesTakesOneInstallForEachFolder(t *testing.T) {
	base := t.TempDir()
	work := filepath.Join(base, "work", "repo")
	api := filepath.Join(base, "api", "repo")
	repoLayout(t, work)
	repoLayout(t, api)
	roots := map[string]*os.Root{"": openRoot(t, work), "example-org/web": openRoot(t, work),
		"example-org/api": openRoot(t, api)}
	s := Step{ID: "build", Command: "sh run.sh", ResultFile: "r.json", Minutes: 5}
	for _, c := range []struct {
		name  string
		repos []string
		want  string
	}{
		{"each repository once", []string{"", "example-org/api"}, ""},
		{"the run's repository by name only", []string{"example-org/web", "example-org/api"}, ""},
		{"the run's repository with no name and by name", []string{"example-org/api", "", "example-org/web"},
			"Remove install[1] or install[2]: both are for one repository.\n" +
				"They are for the run's repository and repository example-org/web, which are one repository."},
	} {
		t.Run(c.name, func(t *testing.T) {
			m := &Manifest{Steps: []Step{s}}
			for _, repo := range c.repos {
				m.Install = append(m.Install, Install{Repository: repo, Command: "sh checks/install.sh", Minutes: 1})
			}
			err := m.CheckPlaces(roots, nil)
			if c.want == "" {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			checkRefusal(t, err)
			if err != nil && err.Error() != c.want {
				t.Errorf("error:\n%s\nwant:\n%s", err, c.want)
			}
		})
	}
}

// TestCheckPlacesRefusesAnInstallWhoseFolderFailsTheStat refuses an install whose
// repository's root is closed, so that the stat of its folder fails.
func TestCheckPlacesRefusesAnInstallWhoseFolderFailsTheStat(t *testing.T) {
	work := filepath.Join(t.TempDir(), "repo")
	if err := os.Mkdir(work, 0o755); err != nil {
		t.Fatal(err)
	}
	closed, err := os.OpenRoot(work)
	if err != nil {
		t.Fatal(err)
	}
	if err := closed.Close(); err != nil {
		t.Fatal(err)
	}
	m := &Manifest{Steps: []Step{{ID: "build", Command: "sh run.sh", ResultFile: "r.json", Minutes: 5}},
		Install: []Install{{Repository: "example-org/api", Command: "sh checks/install.sh", Minutes: 1}}}
	err = m.CheckPlaces(map[string]*os.Root{"": openRoot(t, work), "example-org/api": closed}, nil)
	checkRefusal(t, err)
	const want = "Fix the clone of repository example-org/api: the stat of its folder failed."
	if first, _, _ := strings.Cut(fmt.Sprint(err), "\n"); first != want {
		t.Errorf("first line %q; want %q", first, want)
	}
}

// TestCheckPlacesComparesAFurtherRepositoryInTheWorkingFolder is a further repository
// whose folder lies in the working folder, as in a step's clone: a result file in a
// read_only place of that repository is refused, also through a link of the run's
// repository and through a read_only place that is a link, whatever the case of the
// letters; a result file elsewhere in that repository passes.
func TestCheckPlacesComparesAFurtherRepositoryInTheWorkingFolder(t *testing.T) {
	work := filepath.Join(t.TempDir(), "work", "repo")
	repoLayout(t, work)
	api := filepath.Join(work, ".qory", "repositories", "example-org", "api")
	repoLayout(t, api)
	if err := os.Symlink(".qory/repositories/example-org/api/checks", filepath.Join(work, "api-checks")); err != nil {
		t.Fatal(err)
	}
	roots := map[string]*os.Root{"": openRoot(t, work), "example-org/api": openRoot(t, api)}
	dirs := map[string]string{"": ".", "example-org/api": ".qory/repositories/example-org/api"}
	const at = ".qory/repositories/example-org/api/"
	for _, c := range []struct {
		name, result, readOnly string
		ok                     bool
	}{
		{"in the read_only folder", at + "checks/r.json", "checks", false},
		{"the read_only file", at + "checks/build.sh", "checks/build.sh", false},
		{"capitals", at + "CHECKS/r.json", "checks", false},
		{"a link of the run's repository", "api-checks/r.json", "checks", false},
		{"a read_only place that is a link", at + "checks/r.json", "inside-link", false},
		{"a link of the further repository", at + "inside-link/r.json", "checks", false},
		{"beside the read_only folder", at + "out/r.json", "checks", true},
		{"in the run's repository", "checks/r.json", "checks", true},
	} {
		t.Run(c.name, func(t *testing.T) {
			m := &Manifest{Steps: []Step{{ID: "build", ResultFile: c.result,
				ReadOnly: []Place{{Repository: "example-org/api", Path: c.readOnly}}}}}
			err := m.CheckPlaces(roots, dirs)
			if c.ok {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			checkRefusal(t, err, "Move result_file of step build out of its read_only places.")
		})
	}
}

// TestCheckPlacesReadsTheResultFileInItsStepsRepository is a step of a further repository
// in the working folder: its result file resolves in that repository's folder, so a result
// file in a read_only place of that repository is refused, also through a link of it, and
// so is one in a read_only place of the run's repository that holds the further
// repository's folder or lies in it, by the same name or another case; a place of the
// same path in the run's repository is another file.
func TestCheckPlacesReadsTheResultFileInItsStepsRepository(t *testing.T) {
	work := filepath.Join(t.TempDir(), "work", "repo")
	repoLayout(t, work)
	api := filepath.Join(work, ".qory", "repositories", "example-org", "api")
	repoLayout(t, api)
	roots := map[string]*os.Root{"": openRoot(t, work), "example-org/web": openRoot(t, work),
		"example-org/api": openRoot(t, api)}
	dirs := map[string]string{"": ".", "example-org/web": ".", "example-org/api": ".qory/repositories/example-org/api"}
	const at = ".qory/repositories/example-org/api"
	for _, c := range []struct {
		name, result string
		readOnly     Place
		ok           bool
	}{
		{"in the read_only folder", "checks/r.json", Place{Repository: "example-org/api", Path: "checks"}, false},
		{"a link of the repository", "inside-link/r.json", Place{Repository: "example-org/api", Path: "checks"}, false},
		{"capitals", "CHECKS/r.json", Place{Repository: "example-org/api", Path: "checks"}, false},
		{"beside the read_only folder", "out/r.json", Place{Repository: "example-org/api", Path: "checks"}, true},
		{"the path of a place of the run's repository", "checks/r.json", Place{Path: "checks"}, true},
		{"a file place of the run's repository", "checks/build.sh", Place{Path: at + "/checks/build.sh"}, false},
		{"a folder place of the run's repository", "checks/r.json", Place{Path: at + "/checks"}, false},
		{"the folder of the repository", "out/r.json", Place{Path: at}, false},
		{"a place above the folder", "out/r.json", Place{Path: ".qory"}, false},
		{"the run's repository by name", "out/r.json", Place{Repository: "example-org/web", Path: at + "/out"}, false},
		{"capitals of the run's repository", "out/r.json", Place{Path: ".QORY/repositories/example-org/api/out"}, false},
		{"a place of the run's repository beside", "out/r.json", Place{Path: at + "/checks"}, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			m := &Manifest{Steps: []Step{{ID: "build", Repository: "example-org/api", ResultFile: c.result,
				ReadOnly: []Place{c.readOnly}}}}
			err := m.CheckPlaces(roots, dirs)
			if c.ok {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			checkRefusal(t, err, "Move result_file of step build out of its read_only places.")
		})
	}
	m := &Manifest{Steps: []Step{{ID: "build", Repository: "example-org/api", ResultFile: "out-link/r.json"}}}
	err := m.CheckPlaces(roots, nil)
	checkRefusal(t, err, "Fix result_file of step build: ")
	if err != nil && !strings.Contains(err.Error(), "\nThe place is out-link/r.json in repository example-org/api: ") {
		t.Errorf("%v\nhas no line with the step's repository", err)
	}
}

// TestCheckPlacesComparesAPlaceOfAnEnclosingRepository is a further repository at
// deps/lib in the run's repository, and another at deps/lib/sub in it: a step's result
// file in a read_only place of a repository whose folder holds the step's repository's
// folder is refused; with no folders given, such a place is not compared.
func TestCheckPlacesComparesAPlaceOfAnEnclosingRepository(t *testing.T) {
	work := filepath.Join(t.TempDir(), "repo")
	lib := filepath.Join(work, "deps", "lib")
	sub := filepath.Join(lib, "sub")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	roots := map[string]*os.Root{"": openRoot(t, work), "example-org/lib": openRoot(t, lib),
		"example-org/sub": openRoot(t, sub)}
	dirs := map[string]string{"": ".", "example-org/lib": "deps/lib", "example-org/sub": "deps/lib/sub"}
	for _, c := range []struct {
		name, repo, result string
		readOnly           Place
		dirs               map[string]string
		ok                 bool
	}{
		{"a file place of the run's repository", "example-org/lib", "out.xml", Place{Path: "deps/lib/out.xml"}, dirs, false},
		{"a folder place of the run's repository", "example-org/lib", "out/r.xml", Place{Path: "deps"}, dirs, false},
		{"a place of the run's repository two folders up", "example-org/sub", "out.xml",
			Place{Path: "deps/lib/sub/out.xml"}, dirs, false},
		{"a place of the repository between", "example-org/sub", "out.xml",
			Place{Repository: "example-org/lib", Path: "sub/out.xml"}, dirs, false},
		{"a place beside", "example-org/lib", "out.xml", Place{Path: "deps/lib/other.xml"}, dirs, true},
		{"a place of a repository inside the step's", "example-org/lib", "out.xml",
			Place{Repository: "example-org/sub", Path: "out.xml"}, dirs, true},
		{"no folders", "example-org/lib", "out.xml", Place{Path: "deps/lib/out.xml"}, nil, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			m := &Manifest{Steps: []Step{{ID: "build", Repository: c.repo, ResultFile: c.result,
				ReadOnly: []Place{c.readOnly}}}}
			err := m.CheckPlaces(roots, c.dirs)
			if c.ok {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			checkRefusal(t, err, "Move result_file of step build out of its read_only places.")
		})
	}
}

// TestParseNamesThePlaceOfASchemaRule refuses a manifest that breaks the schema with a
// first line that names the member and the step, or the place in put_back.
func TestParseNamesThePlaceOfASchemaRule(t *testing.T) {
	const suffix = "."
	for _, c := range []struct {
		data  []byte
		first string
	}{
		{manifest("", withResult("build", "/r.json", "")), "Fix result_file of step build" + suffix},
		{manifest("", `{"id": "build", "command": "sh run.sh", "result_file": "r.json", "minutes": 5}`),
			"Fix read_only of step build" + suffix},
		{manifest("", `{"id": "build", "command": "sh run.sh", "result_file": "r.json", "minutes": 5, `+
			`"read_only": [], "env": {}}`), "Fix env of step build" + suffix},
		{manifest("", step("build", "5", ""), `{"id": "Lint", "command": "sh run.sh", "result_file": "r.json", `+
			`"minutes": 5, "read_only": []}`), "Fix id of steps[1]" + suffix},
		{manifest("", withResult("build", "r.json", `{"path": "a/./b"}`)),
			"Fix read_only[0].path of step build" + suffix},
		{manifest("", withResult("build", "r.json", `{"repository": "", "path": "a"}`)),
			"Fix read_only[0].repository of step build" + suffix},
		{manifest(`{"base": [{"commit": `+commitA+`}], "folders": [{"path": "a/."}], "keep": [], "steps": ["build"]}`,
			step("build", "5", "")), "Fix put_back.folders[0].path" + suffix},
		{[]byte(`{"steps": []}`), "Fix steps" + suffix},
		{manifest("", step("build", "1.5", "")), "Fix minutes of step build" + suffix},
		{withInstall(install("", "5"), install("", "1.5")), "Fix install[1].minutes" + suffix},
		{withInstall(`{"command": "", "minutes": 5}`), "Fix install[0].command" + suffix},
		{withInstall(`{"minutes": 5}`), "Fix install[0].command" + suffix},
		{withInstall(install("../api", "5")), "Fix install[0].repository" + suffix},
		{withInstall(`{"command": "c", "minutes": 5, "env": {}}`), "Fix install[0].env" + suffix},
		{[]byte(`{"steps": [` + step("build", "5", "") + `], "install": {}}`), "Fix install" + suffix},
		{withStart(`{"command": "sh start.sh", "port": 0, "minutes": 5}`), "Fix start.port" + suffix},
		{withStart(`{"command": "sh start.sh", "port": 8080}`), "Fix start.minutes" + suffix},
		{withStart(`{"command": "sh start.sh", "port": 8080, "minutes": 5, "resolve": ""}`), "Fix start.resolve" + suffix},
		{[]byte(`{"steps": [` + step("build", "5", "") + `], "inputs": ["demo-script", "Demo"]}`), "Fix inputs[1]" + suffix},
		{[]byte(`{"steps": [` + step("build", "5", "") + `], "inputs": ["demo-script", "demo-script"]}`), "Fix inputs" + suffix},
		{[]byte(`[]`), "Fix the step manifest" + suffix},
	} {
		_, err := Parse(c.data, 0)
		checkRefusal(t, err)
		if err == nil {
			continue
		}
		if first, _, _ := strings.Cut(err.Error(), "\n"); first != c.first {
			t.Errorf("%s:\nfirst line %s\nwant       %s", c.data, first, c.first)
		}
	}
}

// TestParseCutsTheValuesOfASchemaRule refuses a manifest whose long values break the
// schema with a first line of at most 100 characters, also for a step id of 64
// characters and the last of 1,000 places, and with no value of more than 30 characters
// in the rules after it.
func TestParseCutsTheValuesOfASchemaRule(t *testing.T) {
	long := strings.Repeat("a", 900)
	places := strings.TrimSuffix(strings.Repeat(`{"path": "p"}, `, 999), ", ") + `, {"repository": "", "path": "p"}`
	for _, data := range [][]byte{
		manifest("", withResult("build", "/"+long, "")),
		manifest("", `{"id": "build", "command": "sh run.sh", "result_file": "r.json", "minutes": 5, `+
			`"read_only": [], "`+long+`": 1}`),
		manifest("", withResult(strings.Repeat("b", 64), "r.json", places)),
	} {
		_, err := Parse(data, 0)
		checkRefusal(t, err)
		if err != nil && strings.Contains(err.Error(), strings.Repeat("a", 31)) {
			t.Errorf("the refusal has a value of more than 30 characters:\n%v", err)
		}
	}
	_, err := Parse(manifest("", withResult(strings.Repeat("b", 64), "r.json", places)), 0)
	if err != nil && !strings.HasPrefix(err.Error(), "Fix read_only[999].repository of step "+strings.Repeat("b", 30)+"….") {
		t.Errorf("first line of %v", err)
	}
	if err != nil && !strings.Contains(err.Error(), "at '/steps/0/read_only/999/repository'") {
		t.Errorf("the rules do not have the place in full: %v", err)
	}
}

// TestParseNamesOnePlaceForOneDocument refuses a step that breaks two rules of the
// schema with the same first line each time: the member first in name order.
func TestParseNamesOnePlaceForOneDocument(t *testing.T) {
	data := manifest("", `{"id": "build", "command": "", "result_file": "/r.json", "minutes": 0, "read_only": []}`)
	for range 30 {
		_, err := Parse(data, 0)
		if err == nil {
			t.Fatal("no error; want a refusal")
		}
		if first, _, _ := strings.Cut(err.Error(), "\n"); first != "Fix command of step build." {
			t.Fatalf("first line %q; want %q", first, "Fix command of step build.")
		}
	}
}

// TestCheckPlacesCutsThePathsOfAnError refuses a long place under a file, and a long
// place under a link that leads out, with no path of more than 30 characters in the
// refusal.
func TestCheckPlacesCutsThePathsOfAnError(t *testing.T) {
	work := filepath.Join(t.TempDir(), "work", "repo")
	repoLayout(t, work)
	roots := map[string]*os.Root{"": openRoot(t, work)}
	long := strings.Repeat("a", 200)
	for _, p := range []string{"file.txt/" + long, "out-link/" + long, "dangling-in/" + long} {
		m := &Manifest{Steps: []Step{{ID: "build", ResultFile: "r.json", ReadOnly: []Place{{Path: p}}}}}
		err := m.CheckPlaces(roots, nil)
		checkRefusal(t, err)
		if err != nil && strings.Contains(err.Error(), strings.Repeat("a", 31)) {
			t.Errorf("%s: the refusal has a path of more than 30 characters:\n%v", p[:20], err)
		}
	}
}

// TestRefusalsStayShortWithLongValues refuses manifests with a step id of 64 characters
// and long paths and repositories, for each rule: the first line has at most 100
// characters, and no value of more than 30 characters is in the refusal.
func TestRefusalsStayShortWithLongValues(t *testing.T) {
	id := strings.Repeat("a", 64)
	long := strings.Repeat("a", 200)
	key := strings.Repeat("k", 40) // the longest member name that a refusal prints
	repo := "example-org/" + long
	longRepo := "example-org/" + long[:188] // 200 characters, the most that the schema takes
	limit := 30 * time.Minute
	parse := func(data []byte) error { _, err := Parse(data, limit); return err }
	pb := func(base, folders, steps string) string {
		return `{"base": [` + base + `], "folders": [` + folders + `], "keep": [], "steps": [` + steps + `]}`
	}
	work := filepath.Join(t.TempDir(), "work", "repo")
	repoLayout(t, work)
	roots := map[string]*os.Root{"": openRoot(t, work)}
	for name, err := range map[string]error{
		"minutes over the limit": parse(manifest("", step(id, "45", ""))),
		"minutes not whole":      parse(manifest("", step(id, strings.Repeat("9", 200), ""))),
		"an id twice":            parse(manifest("", step(id, "5", ""), step(id, "5", ""))),
		"put_back.steps lists no step": parse(manifest(pb(`{"commit": `+commitA+`}`, `{"path": "checks"}`, `"`+id+`b"`),
			step(id, "5", ""))),
		"put_back.steps lists a step twice": parse(manifest(pb(`{"commit": `+commitA+`}`, `{"path": "checks"}`,
			`"`+id+`", "`+id+`"`), step(id, "5", ""))),
		"no base": parse(manifest(pb(`{"commit": `+commitA+`}`, `{"repository": "`+repo+`", "path": "`+long+`"}`,
			`"`+id+`"`), step(id, "5", ""))),
		"a base twice": parse(manifest(pb(`{"commit": `+commitA+`}, {"repository": "`+repo+`", "commit": `+commitA+`}, `+
			`{"repository": "`+repo+`", "commit": `+commitB+`}`, `{"path": "checks"}`, `"`+id+`"`), step(id, "5", ""))),
		"a result file in read_only":            parse(manifest("", withResult(id, long+"/r.json", `{"path": "`+long+`"}`))),
		"a path not clean":                      parse(manifest("", withResult(id, long+"//r.json", ""))),
		"a value with a quote in a schema rule": parse(manifest("", withResult(id, "/a'"+long, ""))),
		"a number deep in objects": parse([]byte(strings.Repeat(`{"abc": `, 50) + "1e2000" +
			strings.Repeat("}", 50))),
		"a number deep in arrays": parse([]byte(strings.Repeat("[", 50) + "1e2000" + strings.Repeat("]", 50))),
		"a number under steps with long keys": parse([]byte(`{"steps": {"` + key + `": {"` + key +
			`": {"` + key + `": 1e2000}}}}`)),
		"no root": (&Manifest{Steps: []Step{{ID: id, ResultFile: "r.json",
			ReadOnly: []Place{{Repository: repo, Path: long}}}}}).CheckPlaces(roots, nil),
		"a place that leads out": (&Manifest{Steps: []Step{{ID: id, ResultFile: "r.json",
			ReadOnly: []Place{{Path: "out-link/" + long}}}}}).CheckPlaces(roots, nil),
		"a result file in read_only after links": (&Manifest{Steps: []Step{{ID: id, ResultFile: "inside-link/" + long,
			ReadOnly: []Place{{Path: "checks"}}}}}).CheckPlaces(roots, nil),
		"install minutes over the limit": parse(withInstall(install(longRepo, "45"))),
		"install minutes not whole":      parse(withInstall(install(longRepo, strings.Repeat("9", 200)))),
		"an install repository twice":    parse(withInstall(install(longRepo, "5"), install(longRepo, "5"))),
		"an install with no root": (&Manifest{Steps: []Step{{ID: id, ResultFile: "r.json"}},
			Install: []Install{{Repository: repo, Command: "c", Minutes: 1}}}).CheckPlaces(roots, nil),
		"two installs in one folder": (&Manifest{Steps: []Step{{ID: id, ResultFile: "r.json"}},
			Install: []Install{{Command: "c", Minutes: 1}, {Repository: repo, Command: "c", Minutes: 1}}}).CheckPlaces(
			map[string]*os.Root{"": roots[""], repo: roots[""]}, nil),
	} {
		t.Run(name, func(t *testing.T) {
			checkRefusal(t, err)
			if err != nil && strings.Contains(err.Error(), strings.Repeat("a", 31)) {
				t.Errorf("the refusal has a value of more than 30 characters:\n%v", err)
			}
		})
	}
}

// TestParseReadsMinutesAtTheLimitWithAnExponent reads 3e1 minutes under a limit of 30
// minutes as 30.
func TestParseReadsMinutesAtTheLimitWithAnExponent(t *testing.T) {
	m, err := Parse(manifest("", step("build", "3e1", "")), 30*time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if m.Steps[0].Minutes != 30 {
		t.Fatalf("minutes %d; want 30", m.Steps[0].Minutes)
	}
}

// TestParseReadsWholeMinutesInEachForm reads minutes that the schema takes as an
// integer, in each form of a JSON number with no fraction, as the whole number.
func TestParseReadsWholeMinutesInEachForm(t *testing.T) {
	for given, want := range map[string]int{
		"10": 10, "1.0": 1, "1e1": 10, "10.000": 10, "1E+1": 10, "0.1e2": 10, "100e-2": 1,
		"1.53722867e8": 153722867, "153722867.0": 153722867, "0.000010e6": 10,
	} {
		m, err := Parse(manifest("", step("build", given, "")), 0)
		if err != nil {
			t.Errorf("%s: %v", given, err)
			continue
		}
		if m.Steps[0].Minutes != want {
			t.Errorf("%s: minutes %d; want %d", given, m.Steps[0].Minutes, want)
		}
	}
}

// TestWholeNumber reads each JSON number that is a whole number from 0 to maxMinutes,
// and refuses a fraction, a minus sign, a larger number, and an exponent past int64.
func TestWholeNumber(t *testing.T) {
	if n := len(strconv.FormatInt(maxMinutes, 10)); n != maxDigits {
		t.Fatalf("maxMinutes has %d digits; maxDigits is %d", n, maxDigits)
	}
	for _, c := range []struct {
		number string
		n      int64
		ok     bool
	}{
		{"-0", 0, false}, {"0", 0, true}, {"0e999999999999999999999", 0, true}, {"7", 7, true}, {"7.00", 7, true},
		{"70e-1", 7, true}, {"0.07e2", 7, true}, {"153722867", 153722867, true},
		{"1537228.67e2", 153722867, true},
		{"153722868", 0, false}, {"1.5", 0, false}, {"15e-1", 0, false}, {"-1", 0, false},
		{"1e9", 0, false}, {"1e400", 0, false}, {"1e9223372036854775807", 0, false},
		{"1e99999999999999999999", 0, false}, {"1e-1", 0, false}, {"1e-9223372036854775808", 0, false},
		// The edge of the bound of ±2^30 on the exponent.
		{"10e1073741824", 0, false}, {"1.5e-1073741824", 0, false},
	} {
		n, ok := wholeNumber(c.number)
		if n != c.n || ok != c.ok {
			t.Errorf("%s: %d, %v; want %d, %v", c.number, n, ok, c.n, c.ok)
		}
	}
}

// TestParseBoundsNumbersInLinearTime reads three million numbers nested in 9000 arrays
// within seconds: checkNumbers keeps one stack of the place and copies it only to refuse.
func TestParseBoundsNumbersInLinearTime(t *testing.T) {
	data := []byte(strings.Repeat("[", 9000) + strings.TrimSuffix(strings.Repeat("0,", 3<<20), ",") +
		strings.Repeat("]", 9000))
	start := time.Now()
	_, err := Parse(data, 0)
	if err == nil || !strings.HasPrefix(err.Error(), "Fix the step manifest.") {
		t.Fatalf("err = %v; want the refusal of the schema check", err)
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Fatalf("Parse took %s; want under 5s", d)
	}
}
