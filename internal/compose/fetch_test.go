package compose_test

import (
	"slices"
	"testing"

	"github.com/qoryai/qory/internal/stack"
)

// TestTheFetchCommandsComeInComposeOrder is a stack of two modules that each declare fetch
// commands: the result has the second module's after the first's, each in the order of its
// manifest. With no module that declares one, the result has none.
func TestTheFetchCommandsComeInComposeOrder(t *testing.T) {
	const twoModules = "apiVersion: qory.dev/v1alpha1\nmodules:\n  - name: web\n    source: {path: modules/web}\n  - name: core\n    source: {path: modules/core}\n"
	files := map[string]string{
		stack.FileName:                   twoModules,
		"modules/web/skills/a/SKILL.md":  "text\n",
		"modules/web/qory-module.yaml":   "apiVersion: qory.dev/v1alpha1\nname: web\nfetch:\n  - pnpm exec playwright install chromium\n  - echo web\n",
		"modules/core/skills/b/SKILL.md": "text\n",
		"modules/core/qory-module.yaml":  "apiVersion: qory.dev/v1alpha1\nname: core\nfetch: [make tools]\n",
	}
	res, err := composeTree(t, files)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Close()
	if want := []string{"pnpm exec playwright install chromium", "echo web", "make tools"}; !slices.Equal(res.Fetch, want) {
		t.Errorf("fetch %q, want %q", res.Fetch, want)
	}
	files["modules/web/qory-module.yaml"] = "apiVersion: qory.dev/v1alpha1\nname: web\n"
	files["modules/core/qory-module.yaml"] = "apiVersion: qory.dev/v1alpha1\nname: core\n"
	none, err := composeTree(t, files)
	if err != nil {
		t.Fatal(err)
	}
	defer none.Close()
	if none.Fetch != nil {
		t.Errorf("fetch %q with no module that declares one, want none", none.Fetch)
	}
}
