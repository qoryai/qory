package pushcheck_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/qoryai/forager/mask"
)

// keysPlan is a build plan whose deliverable lists src/a.js, with the commands table of the
// harness that reads qory.key_shapes.
var keysPlan = strings.Join([]string{"## Summary", "", "One deliverable.", "", "## Deliverables", "",
	"| Id | Change | Criteria | Files | Check |", "|---|---|---|---|---|",
	"| d-1 | Add the sum. | ac-1 | `src/a.js` | `tests/a.test.js` |", "",
	"## Commands", "", "| Kind | Command | Test files | Result file | Result format | Source |", "|---|---|---|---|---|---|",
	"| targeted | `node tool/runner.js` | `**` | `out/junit.xml` | junit | repository: `package.json` |",
	"| full | `node tool/runner.js` | none | `out/junit.xml` | junit | repository: `package.json` |",
	"| lint | none | none | none | none | The repository has no linter. |",
	"| types | none | none | none | none | The repository has no types. |",
	"| build | none | none | none | none | The repository has no build. |",
	"| serve | none | none | none | none | The repository has no app. |", ""}, "\n")

// TestTheHarnessScanFindsAKeyOfAShapeThatTheMachineAdds runs the scope check of build-plan
// in a container, as [TestTheHarnessScopeCheckRunsOnAFreshClone] does, from a home with a
// copy of the modules core and software-factory of the harness checkout that
// QORY_TEST_HARNESS names; the image that QORY_TEST_GIT_IMAGE names needs git and node. A
// commit in the plan has a key of a shape that no default shape has. With key-shapes.json
// of that shape in the home, as qory run writes it from mask.shapes of forager.yaml, and
// inputs.json naming it in qory.key_shapes, the check exits 1 and names the shape. With no
// file and no member, the same commit passes. It runs only with QORY_TEST_DOCKER=1,
// QORY_TEST_GIT_IMAGE and QORY_TEST_HARNESS set and docker present.
func TestTheHarnessScanFindsAKeyOfAShapeThatTheMachineAdds(t *testing.T) {
	r := newHarnessRig(t)
	harness := r.c.Home
	snapshot := filepath.Join(r.top, "snapshot")
	r.write(snapshot, "build-plan/main/v1/build-plan.md", keysPlan)
	r.write(snapshot, "index.json", `{"artifacts":[{"type":"build-plan","name":"main","approved_version":null,"newest_version":1,`+
		`"versions":[{"id":"ver_1","number":1,"writer":{"kind":"run","run_id":"run_1"},"files":[]}]}]}`+"\n")
	work := filepath.Join(r.top, "work")
	r.write(work, "src/a.js", "exports.add = (a, b) => a + b;\n")
	r.git(work, "init", "--quiet")
	r.git(work, "add", "-A")
	r.git(work, "commit", "--quiet", "-m", "start")
	start := r.git(work, "rev-parse", "HEAD")
	r.commit(work, "src/a.js", "const k = 'ck_"+strings.Repeat("aB3dE5fG7h", 3)+"';\n", "a key")
	shape := mask.Shape{Name: "cloud-token", Prefix: "ck_", WordStart: true, Alphabet: "A-Za-z0-9", Min: 20, Max: 64}
	for i, step := range []struct {
		name, inputs string
		shapes       []mask.Shape
		exit         int
	}{
		{"no shape added", `{"qory":{"credential_variables":[]}}`, nil, 0},
		{"a shape added", `{"qory":{"credential_variables":[],"key_shapes":"key-shapes.json"}}`, []mask.Shape{shape}, 1},
	} {
		// Each step gets a new home folder, home-a or home-b: the harness takes as the home the
		// folder above the plugin folder that has modules/core/qory-module.yaml, with no .git
		// above it.
		home := filepath.Join(r.top, "home-"+string(rune('a'+i)))
		for _, module := range []string{"core", "software-factory"} {
			if err := os.CopyFS(filepath.Join(home, "modules", module), os.DirFS(filepath.Join(harness, "modules", module))); err != nil {
				t.Fatal(err)
			}
		}
		r.c.Home = home
		r.program = filepath.Join(home, "modules/software-factory/skills/running-a-software-workflow/workflow-checks.cjs")
		r.write(home, "inputs.json", step.inputs+"\n")
		if step.shapes != nil {
			r.write(home, "key-shapes.json", string(mask.ShapesJSON(step.shapes)))
		}
		end := r.scope(step.name, work, "keys-clone-"+string(rune('a'+i)), snapshot, start)
		lines := strings.Join(end.Lines, "\n")
		if end.NotStarted != "" || end.ExitCode != step.exit || strings.Contains(lines, "cloud-token") != (step.exit == 1) {
			t.Errorf("%s: %+v, want exit %d, and the shape cloud-token named when it fails", step.name, end, step.exit)
		}
	}
}
