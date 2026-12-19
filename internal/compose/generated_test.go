package compose_test

import (
	"slices"
	"testing"

	"github.com/qoryai/qory/internal/stack"
)

// TestTheGeneratedFoldersComeInComposeOrder is a stack of two modules that each declare generated
// folders: the result has the second module's after the first's. With no module that declares
// one, the result has none.
func TestTheGeneratedFoldersComeInComposeOrder(t *testing.T) {
	const twoModules = "apiVersion: qory.dev/v1alpha1\nmodules:\n  - name: web\n    source: {path: modules/web}\n  - name: core\n    source: {path: modules/core}\n"
	files := map[string]string{
		stack.FileName:                   twoModules,
		"modules/web/skills/a/SKILL.md":  "text\n",
		"modules/web/qory-module.yaml":   "apiVersion: qory.dev/v1alpha1\nname: web\ngenerated_folders: [.svelte-kit, .turbo]\n",
		"modules/core/skills/b/SKILL.md": "text\n",
		"modules/core/qory-module.yaml":  "apiVersion: qory.dev/v1alpha1\nname: core\ngenerated_folders: [obj]\n",
	}
	res, err := composeTree(t, files)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Close()
	if want := []string{".svelte-kit", ".turbo", "obj"}; !slices.Equal(res.GeneratedFolders, want) {
		t.Errorf("generated folders %q, want %q", res.GeneratedFolders, want)
	}
	files["modules/web/qory-module.yaml"] = "apiVersion: qory.dev/v1alpha1\nname: web\n"
	files["modules/core/qory-module.yaml"] = "apiVersion: qory.dev/v1alpha1\nname: core\n"
	none, err := composeTree(t, files)
	if err != nil {
		t.Fatal(err)
	}
	defer none.Close()
	if none.GeneratedFolders != nil {
		t.Errorf("generated folders %q with no module that declares one, want none", none.GeneratedFolders)
	}
}
