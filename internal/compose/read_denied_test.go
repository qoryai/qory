package compose_test

import (
	"reflect"
	"testing"

	"github.com/qoryai/qory/internal/stack"
)

// TestReadDeniedCommandsAreTheUnionOfTheModules composes two modules with
// read_denied_commands: the result has each command once, in compose order.
func TestReadDeniedCommandsAreTheUnionOfTheModules(t *testing.T) {
	const twoModules = "apiVersion: qory.dev/v1alpha1\nmodules:\n  - name: web\n    source: {path: modules/web}\n  - name: core\n    source: {path: modules/core}\n"
	files := map[string]string{
		stack.FileName:                   twoModules,
		"modules/web/skills/a/SKILL.md":  "text\n",
		"modules/web/qory-module.yaml":   "apiVersion: qory.dev/v1alpha1\nname: web\nread_denied_commands:\n  - [git, push]\n  - [rm]\n",
		"modules/core/skills/b/SKILL.md": "text\n",
		"modules/core/qory-module.yaml":  "apiVersion: qory.dev/v1alpha1\nname: core\nread_denied_commands: [[rm], [git], [curl]]\n",
	}
	res, err := composeTree(t, files)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Close()
	if want := [][]string{{"git", "push"}, {"rm"}, {"git"}, {"curl"}}; !reflect.DeepEqual(res.ReadDeniedCommands, want) {
		t.Errorf("read_denied_commands %q, want %q", res.ReadDeniedCommands, want)
	}
}
