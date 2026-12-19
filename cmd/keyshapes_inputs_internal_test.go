package cmd

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/qoryai/forager/mask"
	"github.com/qoryai/forager/session/runtimes"
	"github.com/qoryai/forager/session/runtimes/catalog"

	"github.com/qoryai/qory/internal/config"
)

// addedShape is a key shape that a forager.yaml adds, which no default shape has.
var addedShape = mask.Shape{Name: "cloud-token", Prefix: "ck_", WordStart: true, Alphabet: "A-Za-z0-9", Min: 20, Max: 64}

// TestTheKeyShapesFileHasTheAddedShapesAlone is key-shapes.json as qory writes it into the
// home: the added shapes alone, as Forager's key-shapes.json has them, mode 0444 whatever
// the umask. A file of that name in the home stops the write and stays as it was.
func TestTheKeyShapesFileHasTheAddedShapesAlone(t *testing.T) {
	home := t.TempDir()
	if err := writeKeyShapes(home, []mask.Shape{addedShape}); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(home, keyShapesFile)
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o444 {
		t.Errorf("the file's mode is %v, want 0444", info.Mode().Perm())
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != string(mask.ShapesJSON([]mask.Shape{addedShape})) {
		t.Errorf("the file is\n%s\nwant\n%s", data, mask.ShapesJSON([]mask.Shape{addedShape}))
	}
	var file struct {
		Shapes []mask.Shape `json:"shapes"`
	}
	if err := json.Unmarshal(data, &file); err != nil || !reflect.DeepEqual(file.Shapes, []mask.Shape{addedShape}) {
		t.Errorf("the file's shapes are %+v (%v), want the added shape alone", file.Shapes, err)
	}
	err = writeKeyShapes(home, []mask.Shape{addedShape, {Name: "other", Prefix: "ot_", Alphabet: "a-z", Min: 20, Max: 20}})
	if !errors.Is(err, fs.ErrExist) {
		t.Errorf("a write over the file returned %v, want %v", err, fs.ErrExist)
	}
	if again, _ := os.ReadFile(path); string(again) != string(data) {
		t.Errorf("the file in the home is %q after a second write, want it as it was", again)
	}
}

// TestAHookHomeGetsTheKeyShapesItsInputsName is the copy of a session's inputs in the home
// of an agent hook after it: a copy with qory.key_shapes has key-shapes.json beside it,
// mode 0444, with the added shapes; a copy without has no such file.
func TestAHookHomeGetsTheKeyShapesItsInputsName(t *testing.T) {
	r := &codeRun{inputs: []byte(`{}`)}
	shapes := []mask.Shape{addedShape}
	for _, named := range []string{keyShapesFile, ""} {
		home := t.TempDir()
		if err := r.writeHookInputs(hookHome{dir: home}, qoryInputs{RunID: "run_1", KeyShapes: named}, "/report.json", "", "", nil, shapes); err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(home, keyShapesFile)
		info, err := os.Stat(path)
		if named == "" {
			if !errors.Is(err, fs.ErrNotExist) {
				t.Errorf("a copy with no key_shapes left %s: %v", path, err)
			}
			continue
		}
		if err != nil || info.Mode().Perm() != 0o444 {
			t.Fatalf("the hook's key-shapes.json: %v, %v, want mode 0444", info, err)
		}
		if data, _ := os.ReadFile(path); string(data) != string(mask.ShapesJSON(shapes)) {
			t.Errorf("the hook's key-shapes.json is\n%s\nwant\n%s", data, mask.ShapesJSON(shapes))
		}
	}
}

// TestTheKeyShapesStopsAreTheInputsStops is the stops of a run whose key-shapes.json cannot
// be written into the home: a file of that name there, and any other failure, for a run from
// Qory Apiary and for a person's run. Each first line is the fix, the failure of the write
// names the path of key-shapes.json, and each exits 1, as the stops of inputs.json.
func TestTheKeyShapesStopsAreTheInputsStops(t *testing.T) {
	home := t.TempDir()
	path := filepath.Join(home, keyShapesFile)
	for name, c := range map[string]struct {
		got  error
		want string
	}{
		"Qory Apiary, a file in the home": {inputsNotCopied(home, keyShapesFile, os.ErrExist),
			"Remove key-shapes.json from the home or omit --home and harness.home, then take the work item in again.\n" +
				"The home " + home + " has key-shapes.json, where qory writes the run's files. With no --home or harness.home, a run gets a home for that run alone" + codeUsed},
		"Qory Apiary, the write failed": {inputsNotCopied(home, keyShapesFile, os.ErrPermission),
			"Make the run's home writable for qory, then take the work item in again in Qory Apiary.\n" +
				"Writing the run's files to " + path + " failed: permission denied" + codeUsed},
		"a person's run, a file in the home": {personsInputsNotCopied(home, keyShapesFile, os.ErrExist),
			"Remove key-shapes.json from the harness home, then run the command again.\n" +
				"The home " + home + " has key-shapes.json, where qory writes the run's files."},
		"a person's run, the write failed": {personsInputsNotCopied(home, keyShapesFile, os.ErrPermission),
			"Make the harness home writable for you, then run the command again.\n" +
				"Writing the run's files to " + path + " failed: permission denied"},
	} {
		if c.got.Error() != c.want {
			t.Errorf("%s:\n%s\nwant\n%s", name, c.got, c.want)
		}
		if ExitCode(c.got) != 1 {
			t.Errorf("%s: exit %d, want 1, as the stops of inputs.json", name, ExitCode(c.got))
		}
	}
	if got := keyedError(nil, inputsNotCopied(home, keyShapesFile, os.ErrExist)).Error(); strings.Contains(got, "the code is used") {
		t.Errorf("a run with no run code: %q ends with the code is used", got)
	}
}

// TestTheCredentialVariablesAreTheRuntimesAndTheMachines is qory.credential_variables: the
// variables of the runtime's credentials, those that forager.yaml adds and the run's session
// secrets, sorted, each once.
// A runtime that describes none with no forager.yaml, or none in it, has [] and never null,
// which the harness would read as a bad entry.
func TestTheCredentialVariablesAreTheRuntimesAndTheMachines(t *testing.T) {
	claude, err := catalog.Lookup("claude", "")
	if err != nil {
		t.Fatal(err)
	}
	machine := &config.Forager{CredentialVariables: []string{"CLOUD_*", "ANTHROPIC_API_KEY", "SHOP_TOKEN", "CLOUD_*"}}
	got := sessionCredentialVariables(claude, machine, nil)
	for _, want := range []string{"ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN", "CLAUDE_CODE_OAUTH_TOKEN", "CLOUD_*", "SHOP_TOKEN"} {
		if !slices.Contains(got, want) {
			t.Errorf("the names %v lack %s", got, want)
		}
	}
	if !slices.IsSorted(got) || len(slices.Compact(slices.Clone(got))) != len(got) {
		t.Errorf("the names %v are not sorted with each once", got)
	}
	runtimeAlone := sessionCredentialVariables(claude, nil, nil)
	if slices.Contains(runtimeAlone, "SHOP_TOKEN") || !slices.Contains(runtimeAlone, "ANTHROPIC_API_KEY") {
		t.Errorf("with no forager.yaml the names are %v, want the runtime's alone", runtimeAlone)
	}
	bare := runtimes.Bare("other")
	if got := sessionCredentialVariables(bare, machine, nil); !reflect.DeepEqual(got, []string{"ANTHROPIC_API_KEY", "CLOUD_*", "SHOP_TOKEN"}) {
		t.Errorf("a runtime that describes none: %v, want the machine's names alone", got)
	}
	if got := sessionCredentialVariables(bare, machine, []string{"SIGNING_KEY", "SHOP_TOKEN"}); !reflect.DeepEqual(got, []string{"ANTHROPIC_API_KEY", "CLOUD_*", "SHOP_TOKEN", "SIGNING_KEY"}) {
		t.Errorf("with session secrets: %v, want the machine's names and the secrets', each once", got)
	}
	for _, f := range []*config.Forager{nil, {}} {
		got := sessionCredentialVariables(bare, f, nil)
		data, err := withQoryMember([]byte(`{}`), qoryInputs{CredentialVariables: got})
		if err != nil || !strings.Contains(string(data), `"credential_variables":[]`) {
			t.Errorf("no name: %q (%v), want credential_variables []", data, err)
		}
	}
}

// TestTheInputsNameTheKeyShapesFileOnlyWithShapes is the member key_shapes of qory: the bare
// file name key-shapes.json when forager.yaml adds shapes, and no member when it adds none.
func TestTheInputsNameTheKeyShapesFileOnlyWithShapes(t *testing.T) {
	with, err := withQoryMember([]byte(`{}`), qoryInputs{KeyShapes: keyShapesFile})
	if err != nil || !strings.Contains(string(with), `"key_shapes":"key-shapes.json"`) {
		t.Errorf("with shapes: %q (%v), want key_shapes key-shapes.json", with, err)
	}
	without, err := withQoryMember([]byte(`{}`), qoryInputs{})
	if err != nil || strings.Contains(string(without), "key_shapes") {
		t.Errorf("with no shapes: %q (%v), want no member key_shapes", without, err)
	}
	if got := addedKeyShapes(nil); got != nil {
		t.Errorf("no forager.yaml adds %v, want none", got)
	}
}
