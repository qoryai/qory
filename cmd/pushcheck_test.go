package cmd_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	pathpkg "path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/qoryai/forager/event"
	"github.com/qoryai/forager/session"
	"github.com/qoryai/integrations/contracts"

	"github.com/qoryai/qory/cmd"
	"github.com/qoryai/qory/internal/checkout"
	"github.com/qoryai/qory/internal/compose"
	"github.com/qoryai/qory/internal/pushcheck"
)

// TestAPushCheckReadsTheNewestAndApprovedVersionsInThePullLayout is the working folder of
// a push check of spec that reads questions and design: index.json byte for byte as the
// run API returns it, notes.json with [] for a work item whose snapshot has no
// notes, the newest version of each artifact of the three types under
// <type>/<name>/v<N>/, v1 of spec/main too, the approved version, no folder for design,
// which has no version, and nothing of the artifact type notes, which the check does not
// read.
func TestAPushCheckReadsTheNewestAndApprovedVersionsInThePullLayout(t *testing.T) {
	root := inCheckout(t)
	server := startRunAPI(t)
	server.index = indexOf(
		artifactEntry("spec", "main", "av_1", 2,
			versionEntry("av_1", 1, fileEntry("spec.md", "old\n")),
			versionEntry("av_2", 2, fileEntry("spec.md", "new\n"), fileEntry("notes.md", "notes\n"))),
		artifactEntry("spec", "other", "", 1, versionEntry("av_3", 1, fileEntry("spec.md", "other\n"))),
		artifactEntry("questions", "main", "", 1, versionEntry("av_4", 1, fileEntry("questions.json", "{}\n"))),
		artifactEntry("design", "main", "", 0),
		artifactEntry("notes", "main", "", 1, versionEntry("av_5", 1, fileEntry("notes.md", "n\n"))),
	)
	server.files = map[string]string{
		"/artifacts/av_1/files/spec.md":        "old\n",
		"/artifacts/av_2/files/spec.md":        "new\n",
		"/artifacts/av_2/files/notes.md":       "notes\n",
		"/artifacts/av_3/files/spec.md":        "other\n",
		"/artifacts/av_4/files/questions.json": "{}\n",
		"/artifacts/av_5/files/notes.md":       "n\n",
	}
	fetch, err := cmd.ArtifactsForCheck(server.URL + "/v1/runs/run-1")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := fetch(context.Background(), dir, []string{"spec", "questions", "design"}); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"index.json":                       server.index,
		"notes.json":                       "[]",
		"spec/main/v1/spec.md":             "old\n",
		"spec/main/v2/spec.md":             "new\n",
		"spec/main/v2/notes.md":            "notes\n",
		"spec/other/v1/spec.md":            "other\n",
		"questions/main/v1/questions.json": "{}\n",
	}
	got := map[string]string{}
	filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, _ := filepath.Rel(dir, path)
		data, _ := os.ReadFile(path)
		got[filepath.ToSlash(rel)] = string(data)
		return nil
	})
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("the working folder has\n%v\nwant\n%v", got, want)
	}
	if _, err := os.Stat(filepath.Join(dir, "design")); !os.IsNotExist(err) {
		t.Errorf("design has a folder: %v", err)
	}
	if _, err := run(t, "artifact", "pull"); err != nil {
		t.Fatal(err)
	}
	pulled, err := os.ReadFile(filepath.Join(root, ".qory", "artifacts", "index.json"))
	if err != nil {
		t.Fatal(err)
	}
	if string(pulled) != got["index.json"] {
		t.Errorf("qory artifact pull writes index.json\n%s\nthe check's folder has\n%s", pulled, got["index.json"])
	}
}

// TestAPushCheckReadsTheApprovedVersionOnlyWhenItCounts is the working folder of a push
// check of spec for each approved version that adds no folder: the newest version, none, an
// id that no version has, a withdrawal, a version of a cancelled run, and a version with
// the newest version's number. The folder has the newest version alone, with no other
// folder, and index.json is the index byte for byte. For a withdrawn name, the folder has
// the version before the withdrawal and the approved version.
func TestAPushCheckReadsTheApprovedVersionOnlyWhenItCounts(t *testing.T) {
	inCheckout(t)
	one := versionEntry("av_1", 1, fileEntry("spec.md", "one\n"))
	two := versionEntry("av_2", 2, fileEntry("spec.md", "two\n"))
	three := versionEntry("av_3", 3, fileEntry("spec.md", "three\n"))
	for _, c := range []struct {
		name, approved string
		newest         int
		versions       []string
		want           map[string]string
	}{
		{"the newest version", "av_2", 2, []string{one, two},
			map[string]string{"spec/main/v2/spec.md": "two\n"}},
		{"none", "", 2, []string{one, two},
			map[string]string{"spec/main/v2/spec.md": "two\n"}},
		{"an id that no version has", "av_9", 2, []string{one, two},
			map[string]string{"spec/main/v2/spec.md": "two\n"}},
		{"a version with the newest version's number", "av_9", 2,
			[]string{one, two, versionEntry("av_9", 2, fileEntry("other.md", "other\n"))},
			map[string]string{"spec/main/v2/spec.md": "two\n"}},
		{"a withdrawal", "av_2", 3, []string{one, withdrawn(versionEntry("av_2", 2)), three},
			map[string]string{"spec/main/v3/spec.md": "three\n"}},
		{"a version of a cancelled run", "av_1", 2, []string{cancelled(one), two},
			map[string]string{"spec/main/v2/spec.md": "two\n"}},
		{"a version of a withdrawn name", "av_1", 3, []string{one, two, withdrawn(versionEntry("av_3", 3))},
			map[string]string{"spec/main/v1/spec.md": "one\n", "spec/main/v2/spec.md": "two\n"}},
	} {
		server := startRunAPI(t)
		server.index = indexOf(artifactEntry("spec", "main", c.approved, c.newest, c.versions...))
		server.files = map[string]string{
			"/artifacts/av_1/files/spec.md":  "one\n",
			"/artifacts/av_2/files/spec.md":  "two\n",
			"/artifacts/av_3/files/spec.md":  "three\n",
			"/artifacts/av_9/files/other.md": "other\n",
		}
		fetch, err := cmd.ArtifactsForCheck(server.URL + "/v1/runs/run-1")
		if err != nil {
			t.Fatal(err)
		}
		dir := t.TempDir()
		if err := fetch(context.Background(), dir, []string{"spec"}); err != nil {
			t.Fatalf("approved is %s: %v", c.name, err)
		}
		c.want["index.json"] = server.index
		c.want["notes.json"] = "[]"
		for name := range c.want {
			for parent := pathpkg.Dir(name); parent != "."; parent = pathpkg.Dir(parent) {
				c.want[parent+"/"] = ""
			}
		}
		got := map[string]string{}
		filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
			if err != nil || path == dir {
				return err
			}
			rel, _ := filepath.Rel(dir, path)
			if d.IsDir() {
				got[filepath.ToSlash(rel)+"/"] = ""
				return nil
			}
			data, _ := os.ReadFile(path)
			got[filepath.ToSlash(rel)] = string(data)
			return nil
		})
		if fmt.Sprint(got) != fmt.Sprint(c.want) {
			t.Errorf("approved is %s: the working folder has\n%v\nwant\n%v", c.name, got, c.want)
		}
	}
}

// TestAnApprovedVersionThatDoesNotDownloadStopsTheFetch is the fetch of a push check when
// the file of the approved version gets a 404: the fetch fails, as it does for the newest
// version.
func TestAnApprovedVersionThatDoesNotDownloadStopsTheFetch(t *testing.T) {
	inCheckout(t)
	server := startRunAPI(t)
	server.index = indexOf(artifactEntry("spec", "main", "av_1", 2,
		versionEntry("av_1", 1, fileEntry("spec.md", "one\n")),
		versionEntry("av_2", 2, fileEntry("spec.md", "two\n"))))
	server.files = map[string]string{"/artifacts/av_2/files/spec.md": "two\n"}
	fetch, err := cmd.ArtifactsForCheck(server.URL + "/v1/runs/run-1")
	if err != nil {
		t.Fatal(err)
	}
	err = fetch(context.Background(), t.TempDir(), []string{"spec"})
	if err == nil {
		t.Fatal("the fetch passed without the approved version's file")
	}
	wants(t, err.Error(), "av_1")
}

// TestAPushCheckReadsTheWorkItemsNotes is notes.json in the working folder of a push
// check: the notes of the work item's snapshot byte for byte as the run API returned
// them, and [] for a work item with none or with null.
func TestAPushCheckReadsTheWorkItemsNotes(t *testing.T) {
	inCheckout(t)
	given := `[{"kind":"answer","stage_id":"plan","by":{"name":"Dana"},"note":"Use the second option.",` +
		`"artifact_version_id":"av_1","at":"2026-11-16T09:00:00Z"},` +
		`{"kind":"check","stage_id":"plan","by":null,"note":"build-plan: no step","artifact_version_id":null,"at":"2026-11-16T10:00:00Z"}]`
	for _, c := range []struct{ notes, want string }{
		{`,"notes":` + given, given},
		{`,"notes":[]`, "[]"},
		{`,"notes":null`, "[]"},
		{"", "[]"},
	} {
		server := startRunAPI(t)
		server.snapshot = `{"version":1,"work_item":{"id":"wi_1","number":12},"inputs":[],"outputs":[]` + c.notes + `}`
		fetch, err := cmd.ArtifactsForCheck(server.URL + "/v1/runs/run-1")
		if err != nil {
			t.Fatal(err)
		}
		dir := t.TempDir()
		if err := fetch(context.Background(), dir, []string{"build-plan"}); err != nil {
			t.Fatalf("notes %q: %v", c.notes, err)
		}
		got, err := os.ReadFile(filepath.Join(dir, "notes.json"))
		if err != nil {
			t.Fatal(err)
		}
		if string(got) != c.want {
			t.Errorf("notes %q: notes.json is\n%s\nwant\n%s", c.notes, got, c.want)
		}
	}
}

// TestNotesThatAreNotAListStopTheFetch is a work item whose notes in the run API's
// response are not a JSON array: the fetch of a push check fails with its fix, and
// writes no notes.json.
func TestNotesThatAreNotAListStopTheFetch(t *testing.T) {
	inCheckout(t)
	server := startRunAPI(t)
	server.snapshot = `{"version":1,"work_item":{"id":"wi_1","number":12},"inputs":[],"outputs":[],"notes":{"note":"x"}}`
	fetch, err := cmd.ArtifactsForCheck(server.URL + "/v1/runs/run-1")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	err = fetch(context.Background(), dir, []string{"build-plan"})
	want := "The notes in the run API's response are not a JSON array."
	if err == nil || err.Error() != want {
		t.Errorf("the fetch = %v, want %q", err, want)
	}
	if _, err := os.Stat(filepath.Join(dir, "notes.json")); !os.IsNotExist(err) {
		t.Errorf("notes.json is there: %v", err)
	}
}

// TestAPushCheckReadsTheWorkItemsStage is stage.json in the working folder of a push
// check: the stage of the work item's snapshot byte for byte as the run API returned it,
// with members that qory does not read, also for a stage whose members are all null. A
// snapshot with no stage, with null, or with a member Stage in another letter case gets no
// stage.json.
func TestAPushCheckReadsTheWorkItemsStage(t *testing.T) {
	inCheckout(t)
	for _, c := range []struct{ stage, want string }{
		{`,"stage":{"criteria_locked":true, "id":"st_1","slug":"build","later":{"a":[1, 2]}}`,
			`{"criteria_locked":true, "id":"st_1","slug":"build","later":{"a":[1, 2]}}`},
		{`,"stage": {"slug":"plan","criteria_locked":false,"name":"Plan"} `,
			`{"slug":"plan","criteria_locked":false,"name":"Plan"}`},
		{`,"stage":{"id":null,"name":null,"slug":null,"round":null,"rounds":null,"state":null}`,
			`{"id":null,"name":null,"slug":null,"round":null,"rounds":null,"state":null}`},
		{`,"stage":null`, ""},
		{`,"Stage":{"id":"st_1"}`, ""},
		{"", ""},
	} {
		server := startRunAPI(t)
		server.snapshot = `{"version":1,"work_item":{"id":"wi_1","number":12},"inputs":[],"outputs":[]` + c.stage + `}`
		fetch, err := cmd.ArtifactsForCheck(server.URL + "/v1/runs/run-1")
		if err != nil {
			t.Fatal(err)
		}
		dir := t.TempDir()
		if err := fetch(context.Background(), dir, []string{"build-plan"}); err != nil {
			t.Fatalf("stage %q: %v", c.stage, err)
		}
		got, err := os.ReadFile(filepath.Join(dir, "stage.json"))
		if c.want == "" {
			if !os.IsNotExist(err) {
				t.Errorf("stage %q: stage.json is there: %q, %v", c.stage, got, err)
			}
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		if string(got) != c.want {
			t.Errorf("stage %q: stage.json is\n%s\nwant\n%s", c.stage, got, c.want)
		}
	}
}

// TestAStageThatIsNotAnObjectStopsTheFetch is a work item whose stage in the run API's
// response is not a JSON object: the read of the work item fails, so the fetch of a push
// check fails with the run API's error and writes neither stage.json nor notes.json.
func TestAStageThatIsNotAnObjectStopsTheFetch(t *testing.T) {
	inCheckout(t)
	for _, stage := range []string{`"build"`, `["build"]`, `3`, `true`} {
		server := startRunAPI(t)
		server.snapshot = `{"version":1,"work_item":{"id":"wi_1","number":12},"inputs":[],"outputs":[],"stage":` + stage + `}`
		fetch, err := cmd.ArtifactsForCheck(server.URL + "/v1/runs/run-1")
		if err != nil {
			t.Fatal(err)
		}
		dir := t.TempDir()
		err = fetch(context.Background(), dir, []string{"build-plan"})
		want := "Check the run's gateway. The response to GET /work-item is not the run API's JSON: "
		if err == nil || !strings.HasPrefix(err.Error(), want) {
			t.Errorf("stage %s: the fetch = %v, want %q and the cause", stage, err, want)
		}
		for _, name := range []string{"stage.json", "notes.json"} {
			if _, err := os.Stat(filepath.Join(dir, name)); !os.IsNotExist(err) {
				t.Errorf("stage %s: %s is there: %v", stage, name, err)
			}
		}
	}
}

// TestAPushCheckSkipsCancelledVersions is the working folder of a push check of spec
// when the index marks versions cancelled: spec/main has v2, its newest version that is
// not cancelled, and spec/other, whose versions are all cancelled, has no folder.
// index.json is the index byte for byte, cancelled versions included.
func TestAPushCheckSkipsCancelledVersions(t *testing.T) {
	inCheckout(t)
	server := startRunAPI(t)
	server.index = indexOf(
		artifactEntry("spec", "main", "", 3,
			versionEntry("av_1", 1, fileEntry("spec.md", "one\n")),
			versionEntry("av_2", 2, fileEntry("spec.md", "two\n")),
			cancelled(versionEntry("av_3", 3, fileEntry("spec.md", "three\n")))),
		artifactEntry("spec", "other", "", 2,
			cancelled(versionEntry("av_4", 1, fileEntry("spec.md", "four\n"))),
			cancelled(versionEntry("av_5", 2, fileEntry("spec.md", "five\n")))),
	)
	server.files = map[string]string{
		"/artifacts/av_1/files/spec.md": "one\n",
		"/artifacts/av_2/files/spec.md": "two\n",
		"/artifacts/av_3/files/spec.md": "three\n",
		"/artifacts/av_4/files/spec.md": "four\n",
		"/artifacts/av_5/files/spec.md": "five\n",
	}
	fetch, err := cmd.ArtifactsForCheck(server.URL + "/v1/runs/run-1")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := fetch(context.Background(), dir, []string{"spec"}); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"index.json":           server.index,
		"notes.json":           "[]",
		"spec/main/v2/spec.md": "two\n",
	}
	got := map[string]string{}
	filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, _ := filepath.Rel(dir, path)
		data, _ := os.ReadFile(path)
		got[filepath.ToSlash(rel)] = string(data)
		return nil
	})
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("the working folder has\n%v\nwant\n%v", got, want)
	}
	if _, err := os.Stat(filepath.Join(dir, "spec", "other")); !os.IsNotExist(err) {
		t.Errorf("spec/other has a folder: %v", err)
	}
}

// TestAPushCheckMountsTheVersionBeforeAWithdrawal is the working folder of a push check
// of demo-script when a name is withdrawn: demo-script/main has v1 with s-1 and s-2, v2
// that adds s-3, and v3, a withdrawal, so a push of v4 is checked against v2, and the
// folder has v2's files and index.json as the index is. A version of a cancelled run and a
// withdrawal in between are skipped. A name whose versions are all withdrawals or
// cancelled has no folder. qory artifact pull still leaves a withdrawn name out.
func TestAPushCheckMountsTheVersionBeforeAWithdrawal(t *testing.T) {
	root := inCheckout(t)
	server := startRunAPI(t)
	server.index = indexOf(
		artifactEntry("demo-script", "main", "", 3,
			versionEntry("av_1", 1, fileEntry("s-1.md", "s-1\ns-2\n")),
			versionEntry("av_2", 2, fileEntry("s-1.md", "s-1\ns-2\ns-3\n")),
			withdrawn(versionEntry("av_3", 3))),
		artifactEntry("demo-script", "other", "", 4,
			versionEntry("av_4", 1, fileEntry("s-1.md", "one\n")),
			withdrawn(versionEntry("av_5", 2)),
			cancelled(versionEntry("av_6", 3, fileEntry("s-1.md", "three\n"))),
			withdrawn(versionEntry("av_7", 4))),
		artifactEntry("demo-script", "gone", "", 1, withdrawn(versionEntry("av_8", 1))),
	)
	server.files = map[string]string{
		"/artifacts/av_1/files/s-1.md": "s-1\ns-2\n",
		"/artifacts/av_2/files/s-1.md": "s-1\ns-2\ns-3\n",
		"/artifacts/av_4/files/s-1.md": "one\n",
		"/artifacts/av_6/files/s-1.md": "three\n",
	}
	fetch, err := cmd.ArtifactsForCheck(server.URL + "/v1/runs/run-1")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := fetch(context.Background(), dir, []string{"demo-script"}); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"index.json":                  server.index,
		"notes.json":                  "[]",
		"demo-script/main/v2/s-1.md":  "s-1\ns-2\ns-3\n",
		"demo-script/other/v1/s-1.md": "one\n",
	}
	got := map[string]string{}
	filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, _ := filepath.Rel(dir, path)
		data, _ := os.ReadFile(path)
		got[filepath.ToSlash(rel)] = string(data)
		return nil
	})
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("the working folder has\n%v\nwant\n%v", got, want)
	}
	if _, err := os.Stat(filepath.Join(dir, "demo-script", "gone")); !os.IsNotExist(err) {
		t.Errorf("demo-script/gone has a folder: %v", err)
	}

	// The pull leaves each withdrawn name out.
	if _, err := run(t, "artifact", "pull"); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"main", "other", "gone"} {
		if _, err := os.Stat(filepath.Join(root, ".qory", "artifacts", "demo-script", name)); !os.IsNotExist(err) {
			t.Errorf("the pull made demo-script/%s: %v", name, err)
		}
	}
}

// checksModule is a module that declares a push check for pull-request and one for spec,
// which reads questions; its program's #! line is for node.
var checksModule = map[string]string{
	"modules/checks/qory-module.yaml": "apiVersion: qory.dev/v1alpha1\nname: checks\npush_checks:\n" +
		"  - type: pull-request\n    command: [bin/check, push, pull-request]\n" +
		"  - type: spec\n    command: [bin/check, push, spec]\n    reads: [questions]\n",
	"modules/checks/bin/check":         "#!/usr/bin/env node\n",
	"modules/checks/skills/c/SKILL.md": "---\nname: c\ndescription: c\n---\n",
}

// newCheckedRepo is [newPushRepoWith] whose harness has [checksModule] beside hello,
// for a walled run with the engine docker and a home outside the checkout, which it
// returns; with docker "", for a run with no wall section in forager.yaml.
func newCheckedRepo(t *testing.T, docker string) (*pushRepo, string) {
	t.Helper()
	files := map[string]string{}
	for name, content := range checksModule {
		files[name] = content
	}
	stack := "apiVersion: qory.dev/v1alpha1\ntarget:\n  runtime: claude\nmodules:\n  - name: hello\n    source: {path: modules/hello}\n" +
		"  - name: checks\n    source: {path: modules/checks}\nworkflows:\n  hello:\n    name: Hello\n    access: write\n" + helloPlan
	files["qory.yaml"] = ownStack(stack)
	p := newPushRepoWith(t, "write", files)
	if docker == "" {
		if err := os.Remove(filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "qory", "forager.yaml")); err != nil {
			t.Fatal(err)
		}
		p.flags = nil
		return p, ""
	}
	walledBy(t, docker)
	home := filepath.Join(tempDir(t), "home")
	p.flags = []string{"--home", home}
	return p, home
}

// checkDocker is the fake docker of [fakeDocker], with the commands of a push check's
// container: the create, the start, which prints out and exits code, the inspect,
// which reports that exit, and the removal. Each of those goes to the log it returns.
// A scope check's container, whose create has --base, goes to [fakeDocker], which has it
// exit 0.
func checkDocker(t *testing.T, code int, out string) (string, string) {
	t.Helper()
	docker, _ := fakeDocker(t)
	dir := tempDir(t)
	log := filepath.Join(dir, "checks.log")
	output := filepath.Join(dir, "output")
	writeFile(t, output, out)
	script := filepath.Join(dir, "docker")
	writeFile(t, script, `#!/bin/sh
case "$1 $*" in
"create "*" --base "*) : > `+dir+`/scope-$3 ;;
esac
case "$1" in
start) test -e `+dir+`/scope-$3 && exec `+docker+` "$@" ;;
inspect|rm) test -e `+dir+`/scope-$4 && exec `+docker+` "$@" ;;
esac
case "$*" in
*" --base "*) exec `+docker+` "$@" ;;
*qory-push-check-*)
	echo "$*" >> `+log+`
	case "$1" in
	create) echo c0ffee ;;
	start) cat `+output+`; exit `+strconv.Itoa(code)+` ;;
	inspect) echo '{"Status":"exited","ExitCode":`+strconv.Itoa(code)+`,"Error":""}' ;;
	esac
	exit 0 ;;
esac
exec `+docker+` "$@"
`)
	if err := os.Chmod(script, 0o755); err != nil {
		t.Fatal(err)
	}
	return script, log
}

// checkLog is the commands of the push checks' containers, "" for none.
func checkLog(t *testing.T, log string) string {
	t.Helper()
	data, err := os.ReadFile(log)
	if os.IsNotExist(err) {
		return ""
	}
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// specPush is the body of a push of the artifact spec with one file.
func specPush(t *testing.T) []byte {
	t.Helper()
	body, err := json.Marshal(map[string]any{"type": "spec", "name": "main", "files": []map[string]any{
		{"filename": "spec.md", "content_type": "text/markdown", "content_base64": []byte("# Spec\n")},
	}})
	if err != nil {
		t.Fatal(err)
	}
	return body
}

// TestTheAgentsPushIsCheckedBeforeItLeaves is a walled run whose harness declares a
// check for spec: the run's open gets the check, a push of spec from behind the wall
// gets 422 push_check_failed with the check's findings, a verdict passes unchecked, and
// the check's container starts from the wall's default image, as the wall's user, with
// the composed home read-only at its path, a copy of the run's inputs.json read-only at
// the file's path, --inputs, and the run's workflow in QORY_SESSION_WORKFLOW.
func TestTheAgentsPushIsCheckedBeforeItLeaves(t *testing.T) {
	docker, log := checkDocker(t, 1, "spec.md: the section Goal is missing\n")
	p, home := newCheckedRepo(t, docker)
	var check func(context.Context, session.RunAPIRequest) (*session.RunAPIRefusal, error)
	p.onSetCheck = func(c func(context.Context, session.RunAPIRequest) (*session.RunAPIRefusal, error)) error {
		check = c
		return nil
	}
	var refusal, verdict *session.RunAPIRefusal
	var checkErr, verdictErr error
	var parentMode fs.FileMode
	p.run(t, func(string) {
		if check == nil {
			t.Error("the walled run's open has no RunAPICheck")
			return
		}
		refusal, checkErr = check(context.Background(), session.RunAPIRequest{Path: "/artifacts", Body: specPush(t)})
		verdict, verdictErr = check(context.Background(), session.RunAPIRequest{Path: "/verdict", Body: []byte(`{"verdict":"passed"}`)})
		if info, err := os.Stat(filepath.Join(p.h.runDir, "push-checks")); err == nil {
			parentMode = info.Mode().Perm()
		}
	}, func() (*session.Result, error) { return &session.Result{State: event.StateFailed, ExitCode: 3}, nil })
	if checkErr != nil || refusal == nil {
		t.Fatalf("the push of spec got %+v, %v, want a refusal\n%s", refusal, checkErr, checkLog(t, log))
	}
	if refusal.Status != 422 || refusal.Code != "push_check_failed" || refusal.Message != "Fix each finding below and push again.\n  The check for spec failed:" ||
		len(refusal.Findings) != 1 || refusal.Findings[0] != "spec.md: the section Goal is missing" {
		t.Errorf("the refusal is %+v", refusal)
	}
	if verdict != nil || verdictErr != nil {
		t.Errorf("the verdict got %+v, %v, want nil, nil", verdict, verdictErr)
	}
	created := ""
	for _, line := range strings.Split(checkLog(t, log), "\n") {
		if strings.HasPrefix(line, "create ") {
			created = line
		}
	}
	// The run's home is the folder of its checkout under --home, mounted at its path.
	composed := regexp.MustCompile(`--mount type=bind,src=(\S+),dst=(\S+),readonly --mount`).FindStringSubmatch(created)
	if composed == nil || composed[1] != composed[2] || filepath.Dir(composed[1]) != home {
		t.Fatalf("the check's container does not mount the run's home under %s read-only at its path:\n%s", home, created)
	}
	program := filepath.Join(composed[1], "modules", "checks", "bin", "check")
	// The check's folders are in the run directory's push-checks, qory's user's alone, which
	// is gone after the run.
	parent := filepath.Join(p.h.runDir, "push-checks")
	for _, dst := range []string{"/qory-push-check/artifacts", "/qory-push-check/files"} {
		folder := regexp.MustCompile(`src=(\S+),dst=` + dst + `,readonly`).FindStringSubmatch(created)
		if folder == nil || filepath.Dir(folder[1]) != parent {
			t.Errorf("the folder at %s is not in %s:\n%s", dst, parent, created)
		}
	}
	if parentMode != 0o700 {
		t.Errorf("%s had mode %o during the check, want 700", parent, parentMode)
	}
	if _, err := os.Stat(parent); !os.IsNotExist(err) {
		t.Errorf("%s is left after the run: %v", parent, err)
	}
	// A copy of the run's inputs.json, in the run directory's push-checks, is mounted
	// read-only at the file's path, which follows --inputs.
	inputs := regexp.MustCompile(`--mount type=bind,src=(\S+),dst=(\S+/in/inputs\.json),readonly`).FindStringSubmatch(created)
	if inputs == nil || filepath.Dir(filepath.Dir(inputs[1])) != parent {
		t.Fatalf("the check's container does not mount a copy of the run's inputs.json from %s read-only at the file's path:\n%s", parent, created)
	}
	for _, want := range []string{
		"--label dev.qory.run=" + p.runID, "--pids-limit 512",
		"--network none", "--user 1000:1000", "--env QORY_SESSION_WORKFLOW=hello",
		"--entrypoint " + program + " example.com/agent:1 push spec --inputs " + inputs[2] + " /qory-push-check/files/spec.md",
	} {
		if !strings.Contains(created, want) {
			t.Errorf("the check's container lacks %q:\n%s", want, created)
		}
	}
}

// devcontainerImage is a run's image that a change to the repository's .devcontainer/
// built, in place of the wall's default image example.com/agent:1 of [walledBy].
const devcontainerImage = "example.com/devcontainer:1"

// imageCheckDocker is [checkDocker] for a check that exits 1 with out from a container
// of the wall's default image, and exits 0 and prints nothing from a container of
// [devcontainerImage], whose node is /bin/true. Each command of a check's container goes
// to the log it returns.
func imageCheckDocker(t *testing.T, out string) (string, string) {
	t.Helper()
	docker, _ := fakeDocker(t)
	dir := tempDir(t)
	log := filepath.Join(dir, "checks.log")
	output := filepath.Join(dir, "output")
	fromRun := filepath.Join(dir, "from-run-image")
	writeFile(t, output, out)
	script := filepath.Join(dir, "docker")
	writeFile(t, script, `#!/bin/sh
case "$*" in
*qory-push-check-*)
	echo "$*" >> `+log+`
	case "$1" in
	create)
		case "$*" in
		*" `+devcontainerImage+` "*) : > `+fromRun+` ;;
		*) rm -f `+fromRun+` ;;
		esac
		echo c0ffee ;;
	start) test -e `+fromRun+` && exit 0; cat `+output+`; exit 1 ;;
	inspect)
		code=1
		test -e `+fromRun+` && code=0
		echo '{"Status":"exited","ExitCode":'$code',"Error":""}' ;;
	esac
	exit 0 ;;
esac
exec `+docker+` "$@"
`)
	if err := os.Chmod(script, 0o755); err != nil {
		t.Fatal(err)
	}
	return script, log
}

// TestAPushCheckRunsInTheWallsDefaultImage is a walled run whose policy selects
// [devcontainerImage], whose node is /bin/true, as the run's image: the check of a push
// of spec runs in the wall's default image, so a push with a finding is still refused.
func TestAPushCheckRunsInTheWallsDefaultImage(t *testing.T) {
	docker, log := imageCheckDocker(t, "spec.md: the section Goal is missing\n")
	p, _ := newCheckedRepo(t, docker)
	p.policyImage = devcontainerImage
	var check func(context.Context, session.RunAPIRequest) (*session.RunAPIRefusal, error)
	p.onSetCheck = func(c func(context.Context, session.RunAPIRequest) (*session.RunAPIRefusal, error)) error {
		check = c
		return nil
	}
	var refusal *session.RunAPIRefusal
	var checkErr error
	p.run(t, func(string) {
		if check == nil {
			t.Error("the walled run's open has no RunAPICheck")
			return
		}
		refusal, checkErr = check(context.Background(), session.RunAPIRequest{Path: "/artifacts", Body: specPush(t)})
	}, func() (*session.Result, error) { return &session.Result{State: event.StateFailed, ExitCode: 3}, nil })
	if checkErr != nil || refusal == nil || refusal.Status != 422 || !slices.Equal(refusal.Findings, []string{"spec.md: the section Goal is missing"}) {
		t.Fatalf("the push of spec got %+v, %v, want 422 with the finding\n%s", refusal, checkErr, checkLog(t, log))
	}
	created := checkLog(t, log)
	if !strings.Contains(created, " example.com/agent:1 push spec ") || strings.Contains(created, devcontainerImage) {
		t.Errorf("the check's container does not start from example.com/agent:1 alone:\n%s", created)
	}
}

// TestAMissingDefaultImageStopsARunWithPushChecks is a walled run from a run code with
// push checks on an engine that does not have the wall's default image: the run stops
// before the setup and the agent, with exit 2 and the fix line, and sets no check.
func TestAMissingDefaultImageStopsARunWithPushChecks(t *testing.T) {
	docker, log := checkDocker(t, 0, "")
	script := filepath.Join(tempDir(t), "docker")
	writeFile(t, script, "#!/bin/sh\ncase \"$*\" in\n\"image inspect --format {{.Id}} example.com/agent:1\")\n\techo 'Error response from daemon: No such image: example.com/agent:1' >&2\n\texit 1 ;;\nesac\nexec "+docker+" \"$@\"\n")
	if err := os.Chmod(script, 0o755); err != nil {
		t.Fatal(err)
	}
	p, _ := newCheckedRepo(t, script)
	p.policyImage = devcontainerImage
	setUp, joined := false, false
	p.setup = func(string) { setUp = true }
	r := p.run(t, func(string) { joined = true }, nil)
	r.wantsClose(t, event.StateFailed, cmd.ExitInput)
	if setUp || joined || slices.Contains(r.calls, "set run API check") {
		t.Errorf("the run went on: %v, set up %v, joined %v", r.calls, setUp, joined)
	}
	wants(t, r.out, "qory run: Pull the wall's default image, then take the work item in again in Qory Apiary.\n  Push checks run in it, and the engine does not have the image example.com/agent:1; the code is used\n")
	if got := checkLog(t, log); got != "" {
		t.Errorf("a check's container ran:\n%s", got)
	}
}

// TestAWalledRunWithoutPushChecksChecksNothing is a walled run from a run code whose harness
// declares no push check and whose types mark no member that qory fills: it sets the run API
// check once, so its setup stores nothing before the session's inputs, and no container of
// a check starts.
func TestAWalledRunWithoutPushChecksChecksNothing(t *testing.T) {
	docker, log := checkDocker(t, 1, "a finding\n")
	unmarked := strings.NewReplacer(", x-qory-fill: pushed-commits", "", ", x-qory-fill: pushed-head", "",
		", x-qory-fill: pushed-base-branch", "", ", x-qory-fill: pushed-base", "", ", x-qory-fill: pushed-branch", "")
	process := unmarked.Replace(pullRequestProcess)
	if strings.Contains(process, "x-qory-fill") {
		t.Fatalf("the process.yaml still has a mark:\n%s", process)
	}
	p := newPushRepoWith(t, "write", map[string]string{"modules/hello/process.yaml": process})
	walledBy(t, docker)
	p.flags = []string{"--home", filepath.Join(tempDir(t), "home")}
	r := p.run(t, func(dir string) { writeFile(t, filepath.Join(dir, "left.txt"), "left\n") }, nil)
	r.wantsClose(t, event.StateSucceeded, 0)
	if set := slices.Index(r.calls, "set run API check"); set < 0 || slices.Index(r.calls[set+1:], "set run API check") >= 0 {
		t.Errorf("the run API check was set %v, want once", r.calls)
	}
	if got := checkLog(t, log); got != "" {
		t.Errorf("a check's container ran:\n%s", got)
	}
}

// TestAnUnwalledRunSetsNoCheck is a write run with no wall whose harness declares push
// checks: it stops before the join with write_needs_wall, sets no run API check, and
// posts no version.
func TestAnUnwalledRunSetsNoCheck(t *testing.T) {
	p, _ := newCheckedRepo(t, "")
	r := p.run(t, func(dir string) { writeFile(t, filepath.Join(dir, "left.txt"), "left\n") }, nil)
	r.wantsClose(t, event.StateFailed, 1)
	if want := []session.Outcome{{State: "failed", Reason: "write_needs_wall", ExitCode: -1}}; !slices.Equal(r.closes, want) {
		t.Errorf("the run closed with %v, want %v", r.closes, want)
	}
	if slices.Contains(r.calls, "set run API check") {
		t.Errorf("the unwalled run set a run API check: %v", r.calls)
	}
	if posts, _, stored := p.api.counts(); posts != 0 || stored != 0 {
		t.Errorf("%d POST and %d versions, want none\n%s", posts, stored, r.out)
	}
}

// TestTheCheckIsSetBeforeTheSetupAndTheJoin is a walled run from a run code whose harness
// declares a check for spec: the run sets its run API check once, before the image, the
// setup and the join. A push of spec from the setup container, which the check gets as the
// run's forwarder gives it, gets 422 before the session's inputs, with no container of the
// check; the same push from the session gets 422 with the check's finding.
func TestTheCheckIsSetBeforeTheSetupAndTheJoin(t *testing.T) {
	docker, _ := checkDocker(t, 1, "spec.md: a finding\n")
	p, _ := newCheckedRepo(t, docker)
	var check func(context.Context, session.RunAPIRequest) (*session.RunAPIRefusal, error)
	p.onSetCheck = func(c func(context.Context, session.RunAPIRequest) (*session.RunAPIRefusal, error)) error {
		check = c
		return nil
	}
	var fromSetup *session.RunAPIRefusal
	var setupErr error
	p.setup = func(string) {
		if check == nil {
			t.Error("the setup ran with no run API check set")
			return
		}
		fromSetup, setupErr = check(context.Background(), session.RunAPIRequest{Path: "/artifacts", Body: specPush(t)})
	}
	joined := false
	var fromSession *session.RunAPIRefusal
	var sessionErr error
	r := p.run(t, func(string) {
		joined = true
		if check == nil {
			t.Error("the session joined with no run API check set")
			return
		}
		fromSession, sessionErr = check(context.Background(), session.RunAPIRequest{Path: "/artifacts", Body: specPush(t)})
	}, func() (*session.Result, error) { return &session.Result{State: event.StateFailed, ExitCode: 3}, nil })
	if !joined {
		t.Error("the session did not join")
	}
	if setupErr != nil || fromSetup == nil || fromSetup.Status != 422 || len(fromSetup.Findings) != 0 ||
		!strings.HasPrefix(fromSetup.Message, "Run this from the session, not from a setup command or a hook at its start.\n") {
		t.Errorf("the setup container's push got %+v, %v, want 422 before the inputs", fromSetup, setupErr)
	}
	if sessionErr != nil || fromSession == nil || fromSession.Status != 422 || !slices.Equal(fromSession.Findings, []string{"spec.md: a finding"}) {
		t.Errorf("the session's push got %+v, %v, want 422 with the finding", fromSession, sessionErr)
	}
	set := slices.Index(r.calls, "set run API check")
	if set < 0 || slices.Index(r.calls[set+1:], "set run API check") >= 0 {
		t.Fatalf("the run API check was set %v, want once", r.calls)
	}
	// The join of this test is a stand-in, which the calls do not list; the agent's
	// check covers it.
	for _, later := range []string{"fetch image", "setup"} {
		if i := slices.Index(r.calls, later); i < 0 || i < set {
			t.Errorf("%s at %d, the check's set at %d, want the set first: %v", later, i, set, r.calls)
		}
	}
}

// TestACheckThatCannotBeSetStopsTheRun is a walled run with push checks whose
// SetRunAPICheck fails: the run stops before the setup and the join, with exit 1 and
// the fix line.
func TestACheckThatCannotBeSetStopsTheRun(t *testing.T) {
	docker, _ := checkDocker(t, 0, "")
	p, _ := newCheckedRepo(t, docker)
	p.onSetCheck = func(func(context.Context, session.RunAPIRequest) (*session.RunAPIRefusal, error)) error {
		return errors.New("Call SetRunAPICheck before Setup: the setup started.")
	}
	joined := false
	r := p.run(t, func(string) { joined = true }, nil)
	r.wantsClose(t, event.StateFailed, 1)
	if slices.Contains(r.calls, "setup") || joined {
		t.Errorf("the run went on after the failed set: %v, joined %v", r.calls, joined)
	}
	wants(t, r.out, "qory run: Take the work item in again in Qory Apiary.\n  Turning on the push checks for the POSTs from behind the wall failed, so the run stopped before the setup: Call SetRunAPICheck before Setup: the setup started; the code is used\n")
}

// TestThePushStepChecksItsVersion is a walled run whose harness declares a check for
// branch: a check that exits 1 stops the step before its POST, the step's lines have
// the fix line and the findings, and the run closes failed with the end code
// outputs_invalid, with the type as the close's outputs.
func TestThePushStepChecksItsVersion(t *testing.T) {
	docker, log := checkDocker(t, 1, "pull-request.json: the title is not the work item's\n")
	p, _ := newCheckedRepo(t, docker)
	r := p.run(t, func(dir string) { writeFile(t, filepath.Join(dir, "left.txt"), "left\n") }, nil)
	r.wantsClose(t, event.StateFailed, 1)
	r.wantsReason(t, string(contracts.EndCodeOutputsInvalid))
	if len(r.outputs) != 1 || !slices.Equal(r.outputs[0], []string{"pull-request"}) {
		t.Errorf("the run closed with the outputs %q, want [pull-request]", r.outputs)
	}
	if posts, _, _ := p.api.counts(); posts != 0 {
		t.Errorf("%d POST, want none", posts)
	}
	if _, state := r.step(); state != event.StateFailed {
		t.Errorf("the push step ended %s, want failed\n%s", state, r.out)
	}
	wants(t, r.log(),
		"qory run: "+notStoredFix+deleteBranch+"; qory pushed qory/"+workItem+", and the version of the artifact pull-request was not stored: the version did not pass the check for pull-request; the code is used\n"+
			"qory run: The check for pull-request failed:\nqory run: pull-request.json: the title is not the work item's\n")
	if strings.Contains(r.log(), "push again") || strings.Count(r.out, "The check for pull-request failed:") != 1 {
		t.Errorf("the step's lines have \"push again\", or the check's line not once:\n%s", r.out)
	}
	if !strings.Contains(checkLog(t, log), "/qory-push-check/files/pull-request.json") {
		t.Errorf("the check did not get pull-request.json:\n%s", checkLog(t, log))
	}
}

// TestThePushStepStoresAVersionThatPasses is a walled run whose check of pull-request exits 0:
// the step stores the version.
func TestThePushStepStoresAVersionThatPasses(t *testing.T) {
	docker, log := checkDocker(t, 0, "")
	p, _ := newCheckedRepo(t, docker)
	r := p.run(t, func(dir string) { writeFile(t, filepath.Join(dir, "left.txt"), "left\n") }, nil)
	r.wantsClose(t, event.StateSucceeded, 0)
	if posts, _, stored := p.api.counts(); posts != 1 || stored != 1 {
		t.Errorf("%d POST and %d versions, want 1 and 1\n%s", posts, stored, r.out)
	}
	if !strings.Contains(checkLog(t, log), "/qory-push-check/files/pull-request.json") {
		t.Errorf("the check did not run:\n%s", checkLog(t, log))
	}
}

// TestAPushCheckWhoseFetchFailsClosesRunAPIFailed is the run of
// [TestThePushStepStoresAVersionThatPasses] whose read of the artifact index gets a 500 once
// the session ran: the fetch of the check fails, the step stores nothing, and the run closes
// failed with run_api_failed.
func TestAPushCheckWhoseFetchFailsClosesRunAPIFailed(t *testing.T) {
	docker, _ := checkDocker(t, 0, "")
	p, _ := newCheckedRepo(t, docker)
	var ran atomic.Bool
	p.api.index = func(_ int, w http.ResponseWriter) bool {
		if !ran.Load() {
			return false
		}
		w.WriteHeader(http.StatusInternalServerError)
		return true
	}
	r := p.run(t, func(dir string) {
		writeFile(t, filepath.Join(dir, "left.txt"), "left\n")
		ran.Store(true)
	}, nil)
	r.wantsClose(t, event.StateFailed, 1)
	r.wantsReason(t, string(contracts.EndCodeRunAPIFailed))
	if posts, _, _ := p.api.counts(); posts != 0 {
		t.Errorf("%d POST, want none\n%s", posts, r.out)
	}
	wants(t, r.out, "the fetch of the artifacts for the check of pull-request failed")
}

// TestAHomeWhosePushChecksDoNotReadStopsTheRun is a walled run whose composed home has a
// push-checks.json that does not read: the run stops before the setup and the agent,
// with exit 2 and the fix line.
func TestAHomeWhosePushChecksDoNotReadStopsTheRun(t *testing.T) {
	docker, log := checkDocker(t, 0, "")
	p, _ := newCheckedRepo(t, docker)
	var file string
	t.Cleanup(cmd.SetLoadPushChecks(func(home string) ([]compose.PushCheck, error) {
		file = filepath.Join(home, "push-checks.json")
		if err := os.WriteFile(file, []byte("{"), 0o644); err != nil {
			return nil, err
		}
		return pushcheck.Load(home)
	}))
	setUp, joined := false, false
	p.setup = func(string) { setUp = true }
	r := p.run(t, func(string) { joined = true }, nil)
	r.wantsClose(t, event.StateFailed, cmd.ExitInput)
	if setUp || joined {
		t.Errorf("the setup ran %v, the agent ran %v, want neither", setUp, joined)
	}
	wants(t, r.out, "qory run: Take the work item in again in Qory Apiary, so that the new run composes the harness again.\n  The push checks in "+file+" could not be read: it is not JSON in the form the compose writes: unexpected end of JSON input; the code is used\n")
	if got := checkLog(t, log); got != "" {
		t.Errorf("a check's container ran:\n%s", got)
	}
}

// TestAHomeWhosePushChecksDoNotReadStopsARunWithNoCode is that stop in a person's walled
// run, given no run code and no run key: its fix is to run again, with exit 2.
func TestAHomeWhosePushChecksDoNotReadStopsARunWithNoCode(t *testing.T) {
	root := newCheckout(t)
	copyFixture(t, "two-modules", root)
	runGit(t, root, "add", "qory.yaml", "modules")
	runGit(t, root, "commit", "--quiet", "-m", "first")
	docker, _ := fakeDocker(t)
	walledBy(t, docker)
	t.Setenv("QORY_RUN_KEY", "")
	var file string
	t.Cleanup(cmd.SetLoadPushChecks(func(home string) ([]compose.PushCheck, error) {
		file = filepath.Join(home, "push-checks.json")
		if err := os.WriteFile(file, []byte("{"), 0o644); err != nil {
			return nil, err
		}
		return pushcheck.Load(home)
	}))
	joined := false
	agentInCopy(t, func(session.SessionSpec) { joined = true })
	out, err := run(t, "run", "claude", "--home", filepath.Join(tempDir(t), "home"), "--", "-p", "hi")
	if cmd.ExitCode(err) != cmd.ExitInput || joined {
		t.Errorf("exit %d (%v), the agent ran %v, want exit %d and no agent\n%s", cmd.ExitCode(err), err, joined, cmd.ExitInput, out)
	}
	wants(t, out, "qory run: Compose the harness again, and run again.\n  The push checks in "+file+" could not be read: it is not JSON in the form the compose writes: unexpected end of JSON input.\n")
}

// TestACheckThatDidNotFinishIsAStatusLine is a push whose check's container the engine
// did not create: the check returns an error, for which Forager returns 503, and qory
// run writes it as one status line.
func TestACheckThatDidNotFinishIsAStatusLine(t *testing.T) {
	docker, _ := fakeDocker(t)
	script := filepath.Join(tempDir(t), "docker")
	writeFile(t, script, "#!/bin/sh\ncase \"$*\" in\n*qory-push-check-*)\n\techo 'Cannot connect to the Docker daemon at unix:///var/run/docker.sock' >&2\n\texit 1 ;;\nesac\nexec "+docker+" \"$@\"\n")
	if err := os.Chmod(script, 0o755); err != nil {
		t.Fatal(err)
	}
	p, _ := newCheckedRepo(t, script)
	var check func(context.Context, session.RunAPIRequest) (*session.RunAPIRefusal, error)
	p.onSetCheck = func(c func(context.Context, session.RunAPIRequest) (*session.RunAPIRefusal, error)) error {
		check = c
		return nil
	}
	var checkErr error
	r := p.run(t, func(string) {
		_, checkErr = check(context.Background(), session.RunAPIRequest{Path: "/artifacts", Body: specPush(t)})
	}, func() (*session.Result, error) { return &session.Result{State: event.StateFailed, ExitCode: 3}, nil })
	if checkErr == nil {
		t.Fatal("the check returned no error")
	}
	line := "qory run: the check before a push did not finish, and the push was not stored (503 push_check_unavailable): the engine did not create the check's container: Cannot connect to the Docker daemon at unix:///var/run/docker.sock\n"
	if strings.Count(r.out, line) != 1 {
		t.Errorf("the output does not have the line %q once:\n%s", line, r.out)
	}
}

// TestTheFetchOfTwoFilesThatAreOneFileHereFails is a version whose files A.md and a.md,
// or café.md with its é as one character and as e and an accent, are one file on this
// machine's file system, which is insensitive to case or to the form of an accent: the
// fetch of a push check fails with both names. On a file system that keeps them apart,
// both are there.
func TestTheFetchOfTwoFilesThatAreOneFileHereFails(t *testing.T) {
	inCheckout(t)
	for _, pair := range [][2]string{{"A.md", "a.md"}, {"caf\u00e9.md", "cafe\u0301.md"}} {
		server := startRunAPI(t)
		server.index = indexOf(artifactEntry("spec", "main", "", 1, versionEntry("av_1", 1, fileEntry(pair[0], "one\n"), fileEntry(pair[1], "two\n"))))
		server.files = map[string]string{"/artifacts/av_1/files/" + pair[0]: "one\n", "/artifacts/av_1/files/" + pair[1]: "two\n"}
		fetch, err := cmd.ArtifactsForCheck(server.URL + "/v1/runs/run-1")
		if err != nil {
			t.Fatal(err)
		}
		probe := t.TempDir()
		writeFile(t, filepath.Join(probe, pair[0]), "")
		_, statErr := os.Stat(filepath.Join(probe, pair[1]))
		dir := t.TempDir()
		err = fetch(context.Background(), dir, []string{"spec"})
		if statErr != nil {
			if err != nil {
				t.Errorf("%q on a file system that keeps them apart: %v", pair, err)
			}
			continue
		}
		want := fmt.Sprintf("the files %q and %q of the version av_1 are one file on this machine, whose file system is insensitive to case or to the form of an accent", pair[0], pair[1])
		if err == nil || err.Error() != want {
			t.Errorf("%q: the fetch = %v, want %q", pair, err, want)
		}
	}
}

// TestARunAPIThatFailsStopsARunWithPushChecks is a walled run from a run code, which has
// a control plane, whose push checks cannot reach the run API: the run stops before the
// setup and the agent, with exit 2 and the fix line, and sets no check.
func TestARunAPIThatFailsStopsARunWithPushChecks(t *testing.T) {
	docker, _ := checkDocker(t, 0, "")
	p, home := newCheckedRepo(t, docker)
	// The run API works for the run's reads before the compose, and fails once the
	// compose wrote the home's push checks.
	p.runAPIErr = func() error {
		if composed, _ := filepath.Glob(filepath.Join(home, "*", "push-checks.json")); len(composed) > 0 {
			return errors.New("Open another run to reach the run API: this run is closed.")
		}
		return nil
	}
	joined := false
	r := p.run(t, func(string) { joined = true }, nil)
	r.wantsClose(t, event.StateFailed, cmd.ExitInput)
	if joined || slices.Contains(r.calls, "setup") || slices.Contains(r.calls, "set run API check") {
		t.Errorf("the run went on: %v, joined %v", r.calls, joined)
	}
	wants(t, r.out, "qory run: Take the work item in again in Qory Apiary, through a gateway that sends the run API address.\n  The push checks read the artifacts through the run API, which failed: Open another run to reach the run API: this run is closed; the code is used\n")
}

// TestAWritableMountInTheHomeStopsARunCodeWithPushChecks is a walled run from a run code
// with push checks and --home outside the cache directory, given a read-write --mount at
// or inside its home: the run stops at the compose, before the home is written, with
// exit 2 and the fix line, which ends with "; the code is used", and the agent does not
// start. A read-only mount inside the home starts the agent.
func TestAWritableMountInTheHomeStopsARunCodeWithPushChecks(t *testing.T) {
	docker, log := checkDocker(t, 0, "")
	p, homes := newCheckedRepo(t, docker)
	flags := p.flags
	for _, inside := range []bool{false, true} {
		p.again(t)
		home := filepath.Join(homes, checkout.Key(p.h.dir))
		mount := home
		if inside {
			mount = filepath.Join(home, "modules")
		}
		if err := os.MkdirAll(mount, 0o755); err != nil {
			t.Fatal(err)
		}
		p.flags = append(slices.Clone(flags), "--mount", mount)
		joined := false
		r := p.run(t, func(string) { joined = true }, nil)
		r.wantsClose(t, event.StateFailed, cmd.ExitInput)
		if joined || slices.Contains(r.calls, "setup") {
			t.Errorf("--mount %s: the run went on: %v, joined %v", mount, r.calls, joined)
		}
		want := "Mount " + mount + " read-only, or move it out of the harness home, for a walled run with push checks. The agent could change the push checks through it; the code is used"
		if r.err == nil || r.err.Error() != want {
			t.Errorf("--mount %s: %v, want %q\n%s", mount, r.err, want, r.out)
		}
		if _, err := os.Stat(filepath.Join(home, "push-checks.json")); !os.IsNotExist(err) {
			t.Errorf("--mount %s: the home has push-checks.json: %v", mount, err)
		}
	}
	if got := checkLog(t, log); got != "" {
		t.Errorf("a check's container ran:\n%s", got)
	}
	p.again(t)
	mount := filepath.Join(homes, checkout.Key(p.h.dir), "modules")
	if err := os.MkdirAll(mount, 0o755); err != nil {
		t.Fatal(err)
	}
	p.flags = append(slices.Clone(flags), "--mount", mount+":ro")
	joined := false
	r := p.run(t, func(string) { joined = true }, nil)
	if !joined || r.err != nil {
		t.Errorf("--mount %s:ro: joined %v, %v, want the agent started\n%s", mount, joined, r.err, r.out)
	}
}

// pullRequestPush is a POST body of /artifacts that pushes a version of pull-request with
// the file content.
func pullRequestPush(t *testing.T, content string) []byte {
	t.Helper()
	body, err := json.Marshal(map[string]any{"type": "pull-request", "name": "main", "files": []map[string]any{
		{"filename": "pull-request.json", "content_type": "application/json", "content_base64": []byte(content)},
	}})
	if err != nil {
		t.Fatal(err)
	}
	return body
}

// TestASessionCannotSetAMemberThatQoryFills is a walled write run whose harness declares
// no push check and whose workflow has no verdict limit: the run still sets its run API
// check. A push of pull-request that sets base, a member that qory fills, from the session
// gets 422 with the line of the outbox, and a push that sets none passes; from the setup
// container, before the session's inputs, a push and a verdict are refused. The session's outbox, a push that does not reach the check, is stored
// with base filled from the push.
func TestASessionCannotSetAMemberThatQoryFills(t *testing.T) {
	const line = "Remove base from the pull-request output: qory fills it at the push."
	p := newPushRepo(t, "write")
	p.noOutput = true
	var check func(context.Context, session.RunAPIRequest) (*session.RunAPIRefusal, error)
	p.onSetCheck = func(c func(context.Context, session.RunAPIRequest) (*session.RunAPIRefusal, error)) error {
		check = c
		return nil
	}
	post := func(content string) (*session.RunAPIRefusal, error) {
		if check == nil {
			t.Error("the run set no run API check")
			return nil, nil
		}
		return check(context.Background(), session.RunAPIRequest{Path: "/artifacts", Body: pullRequestPush(t, content)})
	}
	wantLine := func(where string, refusal *session.RunAPIRefusal, err error) {
		t.Helper()
		if err != nil || refusal == nil || refusal.Status != 422 || refusal.Code != "push_check_failed" || refusal.Message != line {
			t.Errorf("%s: the push of base got %+v, %v, want 422 with %q", where, refusal, err, line)
		}
	}
	// Before the session's inputs, the setup container stores nothing: the push and the
	// verdict get the line of that rule.
	const beforeInputs = "Run this from the session, not from a setup command or a hook at its start.\n" +
		"  qory checks what a run stores once the session's inputs.json exists, and it does not yet."
	p.setup = func(string) {
		refusal, err := post(`{"title":"Add a file","base":{"collection":"R_1001"}}`)
		if err != nil || refusal == nil || refusal.Message != beforeInputs {
			t.Errorf("the setup container: the push of base got %+v, %v, want %q", refusal, err, beforeInputs)
		}
		if check != nil {
			verdict, err := check(context.Background(), session.RunAPIRequest{Path: "/verdict", Body: []byte(`{"verdict":"passed"}`)})
			if err != nil || verdict == nil || verdict.Message != beforeInputs {
				t.Errorf("the verdict got %+v, %v, want %q", verdict, err, beforeInputs)
			}
		}
	}
	r := p.run(t, func(dir string) {
		writeFile(t, filepath.Join(dir, "committed.txt"), "committed\n")
		commitAll(t, dir, "Add a file")
		refusal, err := post(`{"title":"Add a file","base":{"collection":"R_1001"}}`)
		wantLine("the session", refusal, err)
		if refusal, err := post(`{"title":"Add a file"}`); refusal != nil || err != nil {
			t.Errorf("the push with no base got %+v, %v, want nil, nil", refusal, err)
		}
		writeFile(t, filepath.Join(dir, ".qory", "outbox", "pull-request", "pull-request.json"), `{"title":"Add a file"}`)
	}, nil)
	r.wantsClose(t, event.StateSucceeded, 0)
	if posts, _, stored := p.api.counts(); posts != 1 || stored != 1 {
		t.Fatalf("%d POST and %d versions, want 1 and 1\n%s", posts, stored, r.out)
	}
	if doc := p.api.document(t, 1); pathOf(doc["base"]) != p.first {
		t.Errorf("the stored base is %v, want the start commit %s that qory filled", doc["base"], p.first)
	}
}
