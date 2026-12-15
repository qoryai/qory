package config_test

import (
	"reflect"
	"strings"
	"testing"

	"github.com/qoryai/qory/internal/config"
)

// TestExtensionsReadsTheFileAsLoadDoes is the extensions of a file's content: those under
// harness, {} for a file with none, its commands, and the refusal of a key that no file has, with the
// file's path; the qory key comes back for the caller's check, and the machine's keys are
// left out as in a checkout's file under extends.
func TestExtensionsReadsTheFileAsLoadDoes(t *testing.T) {
	const at = ".qory/change-requests/r-35/qory.yaml"
	got, commands, qory, err := config.Extensions(at, []byte("qory: \">=0.1.0\"\ncommands:\n  install: make deps\n  test: make test\nharness:\n  model: opus\n  extensions:\n    team: {lint: make lint}\n"))
	if err != nil {
		t.Fatal(err)
	}
	if want := map[string]any{"team": map[string]any{"lint": "make lint"}}; !reflect.DeepEqual(got, want) {
		t.Errorf("the extensions are %v", got)
	}
	if want := (config.Commands{Install: "make deps", Test: "make test"}); commands != want {
		t.Errorf("the commands are %+v", commands)
	}
	if qory.Empty() {
		t.Error("the qory key is empty")
	}
	for _, data := range []string{"", "worktree:\n  dir: ../trees\n", "harness:\n  extends: {path: ../base}\n"} {
		got, _, _, err := config.Extensions(at, []byte(data))
		if err != nil || got == nil || len(got) != 0 {
			t.Errorf("%q: %v, %v", data, got, err)
		}
	}
	_, _, _, err = config.Extensions(at, []byte("harness:\n  extension: {}\n"))
	if err == nil || !strings.Contains(err.Error(), at) {
		t.Errorf("an unknown key: %v", err)
	}
	// A tier that no module names is refused in the checkout's file, as Load refuses it.
	_, _, _, err = config.Extensions(at, []byte("harness:\n  tiers:\n    huge: opus\n"))
	if err == nil || !strings.Contains(err.Error(), at) {
		t.Errorf("an unknown tier: %v", err)
	}
	_, _, _, err = config.Extensions(at, []byte("harness:\n  extensions: [a]\n"))
	if err == nil || !strings.Contains(err.Error(), at) {
		t.Errorf("extensions that are no map: %v", err)
	}
}
