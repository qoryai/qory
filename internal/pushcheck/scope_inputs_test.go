package pushcheck_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/qoryai/qory/internal/preparation"
	"github.com/qoryai/qory/internal/pushcheck"
)

// TestScopeInputsSetsOnlyThePathsOfTheChecksContainer is an inputs.json with two entries of
// start_commits and a member that qory does not write: the copy has the work path for the entry
// of the checked folder and the files path for start_artifacts, and every other value is
// unchanged. Data that is no inputs.json comes back as it is.
func TestScopeInputsSetsOnlyThePathsOfTheChecksContainer(t *testing.T) {
	const data = `{"qory":{"start_commits":[{"path":"/run/app","commit":"a","more":1},{"path":"/run/lib","commit":"b"}],` +
		`"start_artifacts":"/run/start-artifacts","branch_base":{"commit":"c","tree":"d"}},"track":"fast-track"}`
	var got struct {
		Qory struct {
			StartCommits   []map[string]any `json:"start_commits"`
			StartArtifacts string           `json:"start_artifacts"`
			BranchBase     map[string]any   `json:"branch_base"`
		} `json:"qory"`
		Track string `json:"track"`
	}
	if err := json.Unmarshal(pushcheck.ScopeInputs([]byte(data), "/run/lib", "e", "/in/artifacts", "/in/files"), &got); err != nil {
		t.Fatal(err)
	}
	q := got.Qory
	if q.StartArtifacts != "/in/files" || len(q.StartCommits) != 2 || q.StartCommits[0]["path"] != "/run/app" || q.StartCommits[0]["more"] != float64(1) ||
		q.StartCommits[1]["path"] != "/in/artifacts" || q.StartCommits[1]["commit"] != "b" || q.BranchBase["tree"] != "d" || got.Track != "fast-track" {
		t.Errorf("the copy is %+v, want the paths of the container for lib and the artifacts and the rest as it was", got)
	}
	for _, bad := range []string{``, `[]`, `{}`, `{"qory":{}}`, `{"qory":{"start_commits":{}}}`} {
		if out := pushcheck.ScopeInputs([]byte(bad), "/run/lib", "e", "/in/artifacts", "/in/files"); string(out) != bad {
			t.Errorf("pushcheck.ScopeInputs(%q) is %q, want it unchanged", bad, out)
		}
	}
}

// TestScopeInputsSinceStartsAtTheCommit has an entry for the folder with another commit.
func TestScopeInputsSinceStartsAtTheCommit(t *testing.T) {
	const data = `{"qory":{"start_commits":[{"commit":"a","path":"/run/app"},{"commit":"b","path":"/run/lib"}],"branch_base":{"commit":"c","tree":"d"}}}`
	const want = `{"qory":{"branch_base":{"commit":"f","tree":"g"},"merge_start":"h","start_commits":[{"commit":"a","path":"/run/app"},{"commit":"e","path":"/clone"}]}}`
	if got := pushcheck.ScopeInputsSince([]byte(`{"qory":{"start_commits":[]}}`), "/run/lib", "e", "/clone", "/files", map[string]any{"merge_start": "h"}); string(got) !=
		`{"qory":{"merge_start":"h","start_commits":[{"commit":"e","path":"/clone"}]}}` {
		t.Errorf("with no entry the copy is %s", got)
	}
	if got := pushcheck.ScopeInputsSince([]byte(data), "/run/lib", "e", "/clone", "/files", map[string]any{"branch_base": map[string]string{"commit": "f", "tree": "g"}, "merge_start": "h"}); string(got) != want {
		t.Errorf("the copy is\n%s\nwant\n%s", got, want)
	}
}

// TestScopeInputsFindsTheCheckedFolderThroughALink is a folder that the inputs list by its real
// path and that qory reaches through a link: the entry of that folder gets the work path, and
// the entry of another folder keeps its path.
func TestScopeInputsFindsTheCheckedFolderThroughALink(t *testing.T) {
	top, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	real, other, link := filepath.Join(top, "real"), filepath.Join(top, "other"), filepath.Join(top, "link")
	for _, dir := range []string{real, other} {
		if err := os.Mkdir(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(real, link); err != nil {
		t.Skipf("no links here: %v", err)
	}
	data := `{"qory":{"start_commits":[{"path":"` + other + `","commit":"a"},{"path":"` + real + `","commit":"b"}],"start_artifacts":"` + top + `"}}`
	var got struct {
		Qory struct {
			StartCommits []struct{ Path, Commit string } `json:"start_commits"`
		} `json:"qory"`
	}
	if err := json.Unmarshal(pushcheck.ScopeInputs([]byte(data), link, "e", "/in/artifacts", "/in/files"), &got); err != nil {
		t.Fatal(err)
	}
	if c := got.Qory.StartCommits; len(c) != 2 || c[0].Path != other || c[1].Path != "/in/artifacts" || c[1].Commit != "b" {
		t.Errorf("the entries are %+v, want %s unchanged and the entry of %s, reached as %s, at /in/artifacts", c, other, real, link)
	}
}

// TestScopeInputsKeepsAnEmptyStartArtifacts is a run with no launch snapshot, whose
// start_artifacts is "": the copy keeps it, since the check has no snapshot to read.
func TestScopeInputsKeepsAnEmptyStartArtifacts(t *testing.T) {
	const data = `{"qory":{"start_commits":[{"path":"/run/app","commit":"a"}],"start_artifacts":""}}`
	var got struct {
		Qory struct {
			StartCommits   []struct{ Path string } `json:"start_commits"`
			StartArtifacts *string                 `json:"start_artifacts"`
		} `json:"qory"`
	}
	if err := json.Unmarshal(pushcheck.ScopeInputs([]byte(data), "/run/app", "e", "/in/artifacts", "/in/files"), &got); err != nil {
		t.Fatal(err)
	}
	if got.Qory.StartArtifacts == nil || *got.Qory.StartArtifacts != "" || len(got.Qory.StartCommits) != 1 || got.Qory.StartCommits[0].Path != "/in/artifacts" {
		t.Errorf("the copy is %+v, want start_artifacts \"\" and the entry at /in/artifacts", got)
	}
}

// TestScopeInputsAddsTheEntryOfTheCheckedFolder is an inputs.json whose start_commits has no
// entry for the checked folder, with an entry of another folder and with none: the copy adds
// the entry of the checked folder, with the work path and the commit the check starts from, and
// keeps the other entry.
func TestScopeInputsAddsTheEntryOfTheCheckedFolder(t *testing.T) {
	for name, c := range map[string]struct {
		data string
		want []map[string]string
	}{
		"an entry of another folder": {`{"qory":{"start_commits":[{"path":"/run/app","commit":"a"}],"start_artifacts":"/run/s"}}`,
			[]map[string]string{{"path": "/run/app", "commit": "a"}, {"path": "/in/artifacts", "commit": "e"}}},
		"no entry": {`{"qory":{"start_commits":[],"start_artifacts":"/run/s"}}`,
			[]map[string]string{{"path": "/in/artifacts", "commit": "e"}}},
	} {
		t.Run(name, func(t *testing.T) {
			var got struct {
				Qory struct {
					StartCommits []map[string]string `json:"start_commits"`
				} `json:"qory"`
			}
			if err := json.Unmarshal(pushcheck.ScopeInputs([]byte(c.data), "/run/lib", "e", "/in/artifacts", "/in/files"), &got); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got.Qory.StartCommits, c.want) {
				t.Errorf("the entries are %v, want %v", got.Qory.StartCommits, c.want)
			}
		})
	}
}

// TestTheHarnessScopeVerbAcceptsTheCopyOfTheInputs runs the scope verb of the harness
// checkout that QORY_TEST_HARNESS_DIR names, with node, on a fresh clone of a push of a plan type:
// with the inputs as [pushcheck.ScopeInputs] rewrites them for the folders that the verb runs in and
// reads, it exits 0 for a commit in the plan, and exits 3 for the inputs as qory wrote them,
// whose paths are the run's. The verb only reads the harness folder. It runs only with
// QORY_TEST_HARNESS_DIR set and node and git on the PATH.
func TestTheHarnessScopeVerbAcceptsTheCopyOfTheInputs(t *testing.T) {
	harness := os.Getenv("QORY_TEST_HARNESS_DIR")
	if harness == "" {
		t.Skip("QORY_TEST_HARNESS_DIR names no harness folder")
	}
	for _, tool := range []string{"node", "git"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("no %s command", tool)
		}
	}
	program := filepath.Join(harness, "modules/software-factory/skills/running-a-software-workflow/workflow-checks.cjs")
	if _, err := os.Stat(program); err != nil {
		t.Fatalf("QORY_TEST_HARNESS_DIR has no scope verb: %v", err)
	}
	top, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	write := func(path, text string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	git := func(dir string, args ...string) string {
		t.Helper()
		out, err := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@example.com"}, args...)...).CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	plan := strings.Join([]string{"## Summary", "", "One deliverable.", "", "## Deliverables", "",
		"| Id | Change | Criteria | Files | Check |", "|---|---|---|---|---|",
		"| d-1 | Add the sum. | ac-1 | `src/a.js` | `tests/a.test.js` |", "",
		"## Commands", "", "| Kind | Command | Test files | Result file | Result format | Source |",
		"|---|---|---|---|---|---|",
		"| targeted | `node tool/runner.js` | `tests/**` | `out/junit.xml` | `junit` | repository: `package.json` |",
		"| lint | `node tool/lint.js` | none | none | none | repository: `package.json` |",
		"| types | none | none | none | none | The repository has no types. |",
		"| build | none | none | none | none | The repository has no build. |",
		"| full | `node tool/runner.js` | none | `out/junit.xml` | `junit` | repository: `package.json` |",
		"| locked | `node tool/runner.js` | none | `out/junit.xml` | `junit` | repository: `package.json` |", ""}, "\n")
	index := `{"artifacts":[{"type":"build-plan","name":"main","approved_version":null,"newest_version":1,` +
		`"versions":[{"id":"ver_1","number":1,"writer":{"kind":"run","run_id":"run_1"},"files":[]}]}]}` + "\n"
	runSnapshot, files := filepath.Join(top, "run", "start-artifacts"), filepath.Join(top, "check", "files")
	for _, dir := range []string{runSnapshot, files} {
		write(filepath.Join(dir, "build-plan/main/v1/build-plan.md"), plan)
		write(filepath.Join(dir, "index.json"), index)
	}
	work := filepath.Join(top, "run", "app")
	write(filepath.Join(work, "src/a.js"), "exports.add = (a, b) => a + b;\n")
	git(work, "init", "--quiet")
	git(work, "add", "-A")
	git(work, "commit", "--quiet", "-m", "start")
	start := git(work, "rev-parse", "HEAD")
	write(filepath.Join(work, "src/a.js"), "exports.add = (a, b) => b + a;\n")
	git(work, "commit", "--quiet", "-am", "change")
	clone := filepath.Join(top, "check", "artifacts")
	if err := preparation.ScopeClone(context.Background(), os.Environ(), work, clone, preparation.WorkRepository{Commit: start}, git(work, "rev-parse", "HEAD")); err != nil {
		t.Fatal(err)
	}
	original, err := json.Marshal(map[string]any{"qory": map[string]any{"harness_extensions": map[string]any{},
		"start_commits": []any{map[string]any{"path": work, "commit": start}}, "start_artifacts": runSnapshot}})
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name string
		data []byte
		exit int
	}{
		{"the copy", pushcheck.ScopeInputs(original, work, start, clone, files), 0},
		{"the inputs as qory wrote them", original, 3},
	} {
		t.Run(c.name, func(t *testing.T) {
			inputs := filepath.Join(t.TempDir(), "inputs.json")
			write(inputs, string(c.data))
			cmd := exec.Command("node", program, "scope", "--plan", "--inputs", inputs, "--base", start, "--artifacts", files)
			cmd.Dir = clone
			out, err := cmd.CombinedOutput()
			exit := 0
			var ee *exec.ExitError
			if errors.As(err, &ee) {
				exit = ee.ExitCode()
			} else if err != nil {
				t.Fatal(err)
			}
			if exit != c.exit {
				t.Errorf("exit %d, want %d\n%s", exit, c.exit, out)
			}
		})
	}
}

// TestFolderInputsTakesTheMergeMembersOfTheFolder is the inputs of a run with a change request
// in a folder: the folder's check reads the merge start, the unfinished commits and the
// branch base of the folder's entry, and none of the working folder's where its entry has
// none. Another name leaves the inputs as they are.
func TestFolderInputsTakesTheMergeMembersOfTheFolder(t *testing.T) {
	data := []byte(`{"qory":{"merge_start":"aaaa","unfinished_merge_commits":["bbbb"],"branch_base":{"commit":"cccc","tree":"dddd"},` +
		`"change_requests":[{"name":"r-35","merge_start":"eeee","branch_base":{"commit":"ffff","tree":"0000"}}]}}`)
	var got struct {
		Qory map[string]any `json:"qory"`
	}
	if err := json.Unmarshal(pushcheck.FolderInputs(data, "r-35"), &got); err != nil {
		t.Fatal(err)
	}
	if got.Qory["merge_start"] != "eeee" || got.Qory["unfinished_merge_commits"] != nil ||
		got.Qory["branch_base"].(map[string]any)["commit"] != "ffff" {
		t.Errorf("the inputs are %v", got.Qory)
	}
	if out := pushcheck.FolderInputs(data, "r-36"); string(out) != string(data) {
		t.Errorf("another name changed the inputs to %s", out)
	}
	// The copy that the check of r-35 reads lists no checkout below its clone: the harness
	// would take such an entry as a session's checkout of the folder and run there.
	listed := []byte(`{"qory":{"start_commits":[{"path":"/run/app","commit":"a"},{"path":"/run/app/.qory/change-requests/r-35","commit":"b"}],` +
		`"change_requests":[{"name":"r-35","folder":".qory/change-requests/r-35"}]}}`)
	var copied struct {
		Qory struct {
			StartCommits []map[string]string `json:"start_commits"`
		} `json:"qory"`
	}
	out := pushcheck.ScopeInputs(pushcheck.FolderInputs(listed, "r-35"), "/run/app/.qory/change-requests/r-35", "b", pushcheck.WorkDir, pushcheck.FilesDir)
	if err := json.Unmarshal(out, &copied); err != nil {
		t.Fatal(err)
	}
	for _, e := range copied.Qory.StartCommits {
		if strings.HasPrefix(e["path"], pushcheck.WorkDir+"/") {
			t.Errorf("the copy lists %s below the clone %s", e["path"], pushcheck.WorkDir)
		}
	}
}
