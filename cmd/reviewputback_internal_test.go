package cmd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/qoryai/forager/session"
	"github.com/qoryai/forager/wall"

	"github.com/qoryai/qory/internal/reviewcopy"
	"github.com/qoryai/qory/internal/stepclone"
	"github.com/qoryai/qory/internal/stepmanifest"
)

// putBackRepo is a repository of a put-back test: its base commit, its commit under
// review, and its private git source, which has both.
type putBackRepo struct{ base, head, source string }

// newPutBackRepo commits base, then head, each a set of paths with their text, in a new
// repository, and copies both commits into a private source. A text that starts with
// "-> " is a link to the rest.
func newPutBackRepo(t *testing.T, base, head map[string]string) putBackRepo {
	t.Helper()
	dir := t.TempDir()
	gitIn(t, dir, "init", "--quiet")
	commit := func(files map[string]string) string {
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range entries {
			if e.Name() != ".git" {
				if err := os.RemoveAll(filepath.Join(dir, e.Name())); err != nil {
					t.Fatal(err)
				}
			}
		}
		for p, text := range files {
			at := filepath.Join(dir, filepath.FromSlash(p))
			if err := os.MkdirAll(filepath.Dir(at), 0o755); err != nil {
				t.Fatal(err)
			}
			var err error
			if link, ok := strings.CutPrefix(text, "-> "); ok {
				err = os.Symlink(link, at)
			} else {
				err = os.WriteFile(at, []byte(text), 0o644)
			}
			if err != nil {
				t.Fatal(err)
			}
		}
		gitIn(t, dir, "add", "-A")
		gitIn(t, dir, "commit", "--quiet", "--allow-empty", "-m", "commit")
		return gitIn(t, dir, "rev-parse", "HEAD")
	}
	r := putBackRepo{base: commit(base), head: commit(head)}
	r.source = filepath.Join(t.TempDir(), "source.git")
	if err := reviewcopy.CopyObjects(t.Context(), filepath.Join(dir, ".git"), r.source, r.head, r.base); err != nil {
		t.Fatal(err)
	}
	return r
}

// putBackPlan is the plan of a review after Verify, as session 2, whose steps ran from m
// on repos: its step results have the sealed folder second, and each further repository
// of put_back.base has the folder of its copy. It returns the folder above them.
func putBackPlan(t *testing.T, m *stepmanifest.Manifest, repos []stepclone.Repository) (*reviewJoinPlan, string) {
	t.Helper()
	return putBackPlanWith(t, m, repos, nil)
}

// putBackPlanWith is [putBackPlan] with listed, the reviews of the change request folders.
func putBackPlanWith(t *testing.T, m *stepmanifest.Manifest, repos []stepclone.Repository, listed []listedReview) (*reviewJoinPlan, string) {
	t.Helper()
	was := runGitContainer
	t.Cleanup(func() { runGitContainer = was })
	RunGitSessionsOnHost()
	under := t.TempDir()
	results := stepResultsDir(under, 1)
	if m.PutBack != nil {
		if err := os.MkdirAll(filepath.Join(results, passSecond, "check"), 0o755); err != nil {
			t.Fatal(err)
		}
		for _, dir := range []string{filepath.Join(results, passSecond, "check"), filepath.Join(results, passSecond), results} {
			if err := os.Chmod(dir, 0o555); err != nil {
				t.Fatal(err)
			}
		}
		t.Cleanup(func() {
			_ = filepath.WalkDir(results, func(p string, d fs.DirEntry, err error) error {
				if err == nil && d.IsDir() {
					err = os.Chmod(p, 0o755)
				}
				return err
			})
		})
	} else if err := os.MkdirAll(results, 0o555); err != nil {
		t.Fatal(err)
	}
	p := &reviewJoinPlan{commit: repos[0].Commit, verify: true, stepResults: results, steps: &stepsPlan{manifest: m, repos: repos}, listed: listed}
	if err := p.planFurtherCopies(under, 2); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.removeCopy)
	return p, under
}

// writePutBackOf runs [reviewJoinPlan.writePutBack] of p and returns the file's bytes, nil
// when there is none.
func writePutBackOf(t *testing.T, p *reviewJoinPlan) ([]byte, error) {
	t.Helper()
	data, _, err := putBackOf(t, p)
	return data, err
}

// putBackOf is [writePutBackOf] with the agent files of the further repositories.
func putBackOf(t *testing.T, p *reviewJoinPlan) ([]byte, []agentFile, error) {
	t.Helper()
	spec := &runSpec{}
	spec.RunID = "r1"
	files, err := p.writePutBack(t.Context(), copyRun{}, spec, &bytes.Buffer{})
	data, readErr := os.ReadFile(filepath.Join(p.stepResults, passSecond, putBackName))
	if readErr != nil {
		data = nil
	}
	return data, files, err
}

// putBackListManifest is a manifest with the step check, whose read_only places are locked,
// which runs again in the put-back copy of folders from base, with keep.
func putBackListManifest(locked []stepmanifest.Place, base []stepmanifest.Base, folders, keep []stepmanifest.Place) *stepmanifest.Manifest {
	return &stepmanifest.Manifest{
		Steps:   []stepmanifest.Step{{ID: "check", Command: "sh run.sh", ResultFile: "out/check.json", Minutes: 5, ReadOnly: locked}},
		PutBack: &stepmanifest.PutBack{Base: base, Folders: folders, Keep: keep, Steps: []string{"check"}},
	}
}

// TestThePutBackFileListsTheChangeOfEachRepository is a review after Verify of a run with
// a further repository. put-back.json has one entry for each: the run's repository with a
// changed file of a check folder, a kept file, a binary file, a .gitattributes, a link, a
// removed file, a file that became a link and a file directly in a folder above, and
// without the locked file and the file of another folder; the further repository with
// its name and the path of its copy. The file and its folder are read-only, the copy of
// the further repository has the commit's files and no git folder, and the join mounts it
// read-only. A second review of the run replaces the file.
func TestThePutBackFileListsTheChangeOfEachRepository(t *testing.T) {
	web := newPutBackRepo(t, map[string]string{
		"checks/unit/run.sh": "locked base\n", "checks/unit/a.txt": "a base\n", "checks/unit/keep.txt": "keep base\n",
		"checks/unit/gone.txt": "gone\n", "checks/unit/type.txt": "type\n", "checks/helper.txt": "helper base\n",
		"other/z.txt": "z base\n",
	}, map[string]string{
		"checks/unit/run.sh": "locked head\n", "checks/unit/a.txt": "a head\n", "checks/unit/keep.txt": "keep head\n",
		"checks/unit/type.txt": "-> a.txt", "checks/helper.txt": "helper head\n", "other/z.txt": "z head\n",
		"checks/unit/new.bin": "a\x00b", "checks/unit/.gitattributes": "* text\n", "checks/unit/link": "-> a.txt",
	})
	api := newPutBackRepo(t, map[string]string{"x.sh": "x base\n", "lib/y.sh": "y\n"}, map[string]string{"x.sh": "x head\n", "lib/y.sh": "y\n"})
	const apiName = "example-org/api"
	repos := []stepclone.Repository{
		{Name: "example-org/web", Dir: ".", Commit: web.head, Source: web.source},
		{Name: apiName, Dir: ".qory/repositories/example-org/api", Commit: api.head, Source: api.source},
	}
	m := putBackListManifest([]stepmanifest.Place{{Path: "checks/unit/run.sh"}},
		[]stepmanifest.Base{{Commit: web.base}, {Repository: apiName, Commit: api.base}},
		[]stepmanifest.Place{{Path: "checks/unit"}, {Repository: apiName, Path: "."}},
		[]stepmanifest.Place{{Path: "checks/unit/keep.txt"}})
	p, under := putBackPlan(t, m, repos)
	data, err := writePutBackOf(t, p)
	if err != nil {
		t.Fatal(err)
	}
	copyOfAPI := filepath.Join(under, "review-copy-2-1", "commit")
	want := `{"repositories":[
	{"base":"` + web.base + `","commit":"` + web.head + `","check_folders":["checks/unit"],"folders_above":[".","checks"],"files":[
		{"path":"checks/helper.txt","status":"M","where":"above","binary":false,"put_back":false},
		{"path":"checks/unit/.gitattributes","status":"A","where":"check","binary":false,"put_back":true,"tree_config":true},
		{"path":"checks/unit/a.txt","status":"M","where":"check","binary":false,"put_back":true},
		{"path":"checks/unit/gone.txt","status":"D","where":"check","binary":false,"put_back":true},
		{"path":"checks/unit/keep.txt","status":"M","where":"check","binary":false,"put_back":false},
		{"path":"checks/unit/link","status":"A","where":"check","binary":false,"put_back":true,"unread":true},
		{"path":"checks/unit/new.bin","status":"A","where":"check","binary":true,"put_back":true},
		{"path":"checks/unit/type.txt","status":"T","where":"check","binary":false,"put_back":true,"unread":true}]},
	{"repository":"example-org/api","base":"` + api.base + `","commit":"` + api.head + `","review_copy":"` + copyOfAPI + `",
		"check_folders":["."],"folders_above":[],"files":[
		{"path":"x.sh","status":"M","where":"check","binary":false,"put_back":true}]}]}`
	var got, wanted any
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatalf("put-back.json is no JSON: %v\n%s", err, data)
	}
	if err := json.Unmarshal([]byte(want), &wanted); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, wanted) {
		t.Errorf("put-back.json is\n%s\nwant\n%s", data, want)
	}

	second := filepath.Join(p.stepResults, passSecond)
	file := filepath.Join(second, putBackName)
	if info, err := os.Lstat(file); err != nil || info.Mode() != 0o444 {
		t.Errorf("put-back.json has the mode %v (%v), want a file of mode 0444", info, err)
	}
	if info, err := os.Lstat(second); err != nil || info.Mode().Perm() != 0o555 {
		t.Errorf("the folder second has the mode %v (%v), want 0555", info, err)
	}
	if os.Geteuid() != 0 {
		if f, err := os.OpenFile(file, os.O_WRONLY, 0); err == nil {
			f.Close()
			t.Error("put-back.json opened for writing")
		}
		if f, err := os.Create(filepath.Join(second, "other.json")); err == nil {
			f.Close()
			t.Error("the folder second took a new file")
		}
	}
	if entries, err := os.ReadDir(second); err != nil || len(entries) != 2 {
		t.Errorf("the folder second has %v (%v), want the step's folder and put-back.json", entries, err)
	}

	if data, err := os.ReadFile(filepath.Join(copyOfAPI, "x.sh")); err != nil || string(data) != "x head\n" {
		t.Errorf("the copy's x.sh is %q (%v), want the commit's", data, err)
	}
	if data, err := os.ReadFile(filepath.Join(copyOfAPI, "lib", "y.sh")); err != nil || string(data) != "y\n" {
		t.Errorf("the copy's lib/y.sh is %q (%v), want the commit's file, which the change leaves as it was", data, err)
	}
	_ = filepath.WalkDir(copyOfAPI, func(path string, d fs.DirEntry, err error) error {
		if err == nil && d.Name() == ".git" {
			t.Errorf("the copy has %s", path)
		}
		return err
	})
	mounted := 0
	for _, m := range p.workspace().readOnly {
		if m.Path == copyOfAPI && m.ReadOnly && m.Target == "" {
			mounted++
		}
	}
	if mounted != 1 {
		t.Errorf("the join mounts the copy read-only %d times, want once: %+v", mounted, p.workspace().readOnly)
	}
	// The last check of the join needs the copy bound read-only, once.
	under2 := t.TempDir()
	p.work, p.reports = filepath.Join(under2, "work"), filepath.Join(under2, "reports")
	p.artifacts, p.home = filepath.Join(under2, "checkout", ".qory", "artifacts"), filepath.Join(under2, "home")
	for _, dir := range []string{p.work, p.reports, p.artifacts, p.home} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	runCopy, err := reviewcopy.New(filepath.Join(under2, "review-copy-2"))
	if err != nil {
		t.Fatal(err)
	}
	p.copy = runCopy
	t.Cleanup(func() { p.copy = reviewcopy.Folder{} })
	join := session.SessionSpec{WorkspaceReadOnly: true, Dir: p.work, Written: []string{p.reports},
		Mounts: []wall.Mount{{Path: p.work, ReadOnly: true}, {Path: runCopy.Commit(), ReadOnly: true}, {Path: p.reports}}}
	results := p.stepResults
	p.stepResults = ""
	if err := p.check(join); !hasStop(err, "Report a qory bug at github.com/qoryai/qory/issues: the review has no read-only copy of a further repository. "+
		"The copy is "+strconv.Quote(copyOfAPI)+", so the review did not start"+codeUsed) {
		t.Errorf("a join with no mount of the further copy returned %v", err)
	}
	join.Mounts = append(join.Mounts, wall.Mount{Path: copyOfAPI, ReadOnly: true})
	if err := p.check(join); err != nil {
		t.Errorf("a join that mounts the further copy read-only returned %v", err)
	}
	p.stepResults = results
	if got, want := p.readPlaces(), []string{p.stepResults, copyOfAPI}; !reflect.DeepEqual(got, want) {
		t.Errorf("the session reads %q beside the copy, want %q", got, want)
	}

	// A second review of the run, as session 3, writes the file again with its copy.
	again := &reviewJoinPlan{commit: web.head, verify: true, stepResults: p.stepResults, steps: p.steps}
	if err := again.planFurtherCopies(under, 3); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(again.removeCopy)
	data, err = writePutBackOf(t, again)
	if err != nil || !strings.Contains(string(data), filepath.Join(under, "review-copy-3-1", "commit")) {
		t.Errorf("the second review wrote %s (%v), want the path of its copy", data, err)
	}
}

// TestThePutBackFileOfARunWithOneRepository: a run with the run's repository alone gets
// the file, with one entry that has no repository and no review_copy, and empty lists as
// arrays.
func TestThePutBackFileOfARunWithOneRepository(t *testing.T) {
	web := newPutBackRepo(t, map[string]string{"a.txt": "a\n", "checks/c.txt": "c\n"}, map[string]string{"a.txt": "b\n", "checks/c.txt": "c\n"})
	repos := []stepclone.Repository{{Name: "example-org/web", Dir: ".", Commit: web.head, Source: web.source}}
	m := putBackListManifest(nil, []stepmanifest.Base{{Commit: web.base}}, []stepmanifest.Place{{Path: "checks/deep/unit"}}, nil)
	p, _ := putBackPlan(t, m, repos)
	data, err := writePutBackOf(t, p)
	want := `{"repositories":[{"base":"` + web.base + `","commit":"` + web.head +
		`","check_folders":["checks/deep/unit"],"folders_above":[".","checks","checks/deep"],"files":[` +
		`{"path":"a.txt","status":"M","where":"above","binary":false,"put_back":false}]}]}` + "\n"
	if err != nil || string(data) != want {
		t.Errorf("put-back.json is %s (%v), want %s", data, err, want)
	}
	m.PutBack.Folders = []stepmanifest.Place{{Path: "."}}
	p, _ = putBackPlan(t, m, repos)
	data, err = writePutBackOf(t, p)
	if err != nil || !strings.Contains(string(data), `"check_folders":["."],"folders_above":[],"files":[{"path":"a.txt"`) {
		t.Errorf("put-back.json is %s (%v), want the top folder as the check folder and no folder above", data, err)
	}
}

// TestThePutBackFileOfAChangeRequestFolderHasItsName is a review after Verify whose manifest
// has a put_back.base of a change request folder, by its name: the folder gets no further
// copy, since the review copies the folder anyway as its commit_folder, and put-back.json
// has the folder's name and no review_copy, with no agent file of a further copy. A folder
// at another commit than the steps ran on stops the review.
func TestThePutBackFileOfAChangeRequestFolderHasItsName(t *testing.T) {
	web := newPutBackRepo(t, map[string]string{"checks/a.txt": "a\n"}, map[string]string{"checks/a.txt": "a\n"})
	cr := newPutBackRepo(t, map[string]string{"checks/b.txt": "b\n"}, map[string]string{"checks/b.txt": "b2\n", "CLAUDE.md": "x\n"})
	const dir = ".qory/change-requests/r-35"
	repos := []stepclone.Repository{{Name: "example-org/web", Dir: ".", Commit: web.head, Source: web.source},
		{Name: "r-35", Path: "example-org/web", Dir: dir, Commit: cr.head, Source: cr.source}}
	m := putBackListManifest(nil, []stepmanifest.Base{{Commit: web.base}, {Repository: "r-35", Commit: cr.base}},
		[]stepmanifest.Place{{Path: "checks"}, {Repository: "r-35", Path: "checks"}}, nil)
	copyOf, err := reviewcopy.New(filepath.Join(t.TempDir(), "review-copy-2-cr-r-35"))
	if err != nil {
		t.Fatal(err)
	}
	listed := []listedReview{{name: "r-35", dir: dir, path: "example-org/web", commit: cr.head, source: cr.source, copy: copyOf}}
	p, _ := putBackPlanWith(t, m, repos, listed)
	if len(p.further) != 0 {
		t.Fatalf("further copies %+v, want none for the folder", p.further)
	}
	data, files, err := putBackOf(t, p)
	want := `{"repository":"r-35","base":"` + cr.base + `","commit":"` + cr.head +
		`","check_folders":["checks"],"folders_above":["."],"files":[` +
		`{"path":"CLAUDE.md","status":"A","where":"above","binary":false,"put_back":false},` +
		`{"path":"checks/b.txt","status":"M","where":"check","binary":false,"put_back":true}]}]}` + "\n"
	if err != nil || !strings.HasSuffix(string(data), want) || len(files) != 0 {
		t.Errorf("put-back.json is %s, agent files %+v (%v), want it to end %s", data, files, err, want)
	}
	listed[0].commit = web.head
	p, _ = putBackPlanWith(t, m, repos, listed)
	_, _, err = putBackOf(t, p)
	wantStop := "Start the stage again from the work item in Qory Apiary.\n  The steps before session 1 ran on commit " + cr.head +
		", and the review reads " + web.head + ", so the review did not start" + codeUsed
	if err == nil || err.Error() != wantStop {
		t.Errorf("a folder at another commit: %v, want %q", err, wantStop)
	}
}

// TestTheReviewStopsWhenThePutBackFileCannotBeWritten: a base commit that the private
// source lacks, a review that reads another commit than the steps ran on, and step
// results with no folder second each stop the review with the fix first and leave no
// file. A manifest with no put_back writes no file and stops nothing.
func TestTheReviewStopsWhenThePutBackFileCannotBeWritten(t *testing.T) {
	web := newPutBackRepo(t, map[string]string{"checks/a.txt": "a\n"}, map[string]string{"checks/a.txt": "b\n"})
	repos := []stepclone.Repository{{Name: "example-org/web", Dir: ".", Commit: web.head, Source: web.source}}
	folders := []stepmanifest.Place{{Path: "checks"}}
	const fix = "Start the stage again from the work item in Qory Apiary.\n  "
	const list = fix + "qory could not list the changed check files for the reviewers, so the review did not start: "

	p, _ := putBackPlan(t, putBackListManifest(nil, []stepmanifest.Base{{Commit: strings.Repeat("9", 40)}}, folders, nil), repos)
	data, err := writePutBackOf(t, p)
	if err == nil || data != nil || !strings.HasPrefix(err.Error(), list+"Repository example-org/web: git diff failed: ") ||
		strings.Contains(err.Error(), "Make the private git source") || !strings.HasSuffix(err.Error(), codeUsed) || strings.Count(err.Error(), "\n") != 1 {
		t.Errorf("a base commit that the source lacks returned %v with the file %s", err, data)
	}

	p, _ = putBackPlan(t, putBackListManifest(nil, []stepmanifest.Base{{Commit: web.base}}, folders, nil), repos)
	p.commit = web.base
	data, err = writePutBackOf(t, p)
	if want := fix + "The steps before session 1 ran on commit " + web.head + ", and the review reads " + web.base +
		", so the review did not start" + codeUsed; err == nil || data != nil || err.Error() != want {
		t.Errorf("a review of another commit returned %v with the file %s, want %s", err, data, want)
	}

	p, _ = putBackPlan(t, putBackListManifest(nil, []stepmanifest.Base{{Commit: web.base}}, folders, nil), repos)
	p.stepResults = filepath.Join(t.TempDir(), "none")
	data, err = writePutBackOf(t, p)
	if err == nil || data != nil || !strings.HasPrefix(err.Error(), list) {
		t.Errorf("step results with no folder second returned %v with the file %s", err, data)
	}

	// A write that fails twice keeps both causes; only an error of the list starts with a
	// fix that the stop leaves out.
	two := errors.Join(errors.New("rename failed"), errors.New("remove failed"))
	if got, want := putBackStop(two).Error(), list+"rename failed remove failed"+codeUsed; got != want {
		t.Errorf("a write that fails twice stops with %q, want %q", got, want)
	}

	none := putBackListManifest(nil, nil, nil, nil)
	none.PutBack = nil
	p, _ = putBackPlan(t, none, repos)
	if data, err := writePutBackOf(t, p); err != nil || data != nil || len(p.further) != 0 {
		t.Errorf("a manifest with no put_back returned %v with the file %s and %d copies, want none", err, data, len(p.further))
	}
}

// TestTheReviewSessionReadsTheStepResultsAndTheFurtherCopies: the settings of a review
// session whose plan has step results and the copy of a further repository allow it to
// read both folders and deny it an edit of each.
func TestTheReviewSessionReadsTheStepResultsAndTheFurtherCopies(t *testing.T) {
	dirs := reviewDirs
	dirs.read = []string{"/runs/step-results-1", "/runs/review-copy-2-1/commit"}
	data, err := reviewRules(map[string]any{}, "", "/work", "/h", dirs)
	if err != nil {
		t.Fatal(err)
	}
	var settings struct {
		Permissions struct {
			Allow, Deny           []string
			AdditionalDirectories []string `json:"additionalDirectories"`
		}
	}
	if err := json.Unmarshal(data, &settings); err != nil {
		t.Fatal(err)
	}
	plain, err := reviewRules(map[string]any{}, "", "/work", "/h", reviewDirs)
	if err != nil {
		t.Fatal(err)
	}
	for _, dir := range dirs.read {
		read := slices.Contains(settings.Permissions.Allow, "Read(/"+dir+"/**)")
		edit := slices.Contains(settings.Permissions.Deny, "Edit(/"+dir+"/**)")
		listed := slices.Contains(settings.Permissions.AdditionalDirectories, dir)
		if !read || !edit || !listed {
			t.Errorf("%s: allowed to read %v, denied an edit %v, an additional directory %v, want all three\n%s", dir, read, edit, listed, data)
		}
		if strings.Contains(string(plain), dir) {
			t.Errorf("the settings of a review with no such folder name %s", dir)
		}
	}
}

// TestAFurtherCopyGetsAgentFileFindings: the change of a further repository adds a
// CLAUDE.md, changes a file under .claude and removes a .mcp.json. Each is an agent file
// with the repository's name, a path that starts with the repository's folder in the
// checkout, and a key of that path, so that a member approves it as one of the run's
// repository; a file that the change leaves as it was is none. The text of the finding
// names the repository.
func TestAFurtherCopyGetsAgentFileFindings(t *testing.T) {
	web := newPutBackRepo(t, map[string]string{"a.txt": "a\n"}, map[string]string{"a.txt": "b\n"})
	api := newPutBackRepo(t, map[string]string{".claude/settings.json": "{}\n", ".mcp.json": "{}\n", "AGENTS.md": "same\n", "x.sh": "x\n"},
		map[string]string{".claude/settings.json": "{\"hooks\":{}}\n", "CLAUDE.md": "new\n", "AGENTS.md": "same\n", "x.sh": "x\n"})
	const apiName, apiDir = "example-org/api", ".qory/repositories/example-org/api"
	repos := []stepclone.Repository{
		{Name: "example-org/web", Dir: ".", Commit: web.head, Source: web.source},
		{Name: apiName, Dir: apiDir, Commit: api.head, Source: api.source},
	}
	m := putBackListManifest(nil, []stepmanifest.Base{{Commit: web.base}, {Repository: apiName, Commit: api.base}},
		[]stepmanifest.Place{{Path: "."}, {Repository: apiName, Path: "."}}, nil)
	p, _ := putBackPlan(t, m, repos)
	p.project = claudeGuard().ProjectPaths()
	_, files, err := putBackOf(t, p)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]agentFile{}
	for _, f := range files {
		got[f.path] = f
	}
	for path, removed := range map[string]bool{apiDir + "/.claude/settings.json": false, apiDir + "/CLAUDE.md": false, apiDir + "/.mcp.json": true} {
		f, ok := got[path]
		if !ok || f.removed != removed || f.repository != apiName || !strings.HasPrefix(f.key, "agent-file:"+path+":") {
			t.Errorf("%s: the agent file is %+v (%v), want one of %s with removed %v", path, f, ok, apiName, removed)
		}
	}
	if len(files) != 3 {
		t.Errorf("the agent files are %+v, want three", files)
	}
	text := agentFileText(got[apiDir+"/CLAUDE.md"], true)
	if !strings.Contains(text.problem, `The file is in the repository "example-org/api", which the reviewers also read.`) ||
		!strings.Contains(text.point, strconv.Quote(apiDir+"/CLAUDE.md")) {
		t.Errorf("the finding's text is %+v, want the repository and the path", text)
	}
	if plain := agentFileText(agentFile{path: "CLAUDE.md"}, true); strings.Contains(plain.problem, "The file is in the repository") {
		t.Errorf("a file of the run's repository names a repository: %s", plain.problem)
	}
}

// TestAFurtherCopyThatFailsStopsTheReview: the copy container of a further repository
// exits with a code, and the review stops with the stop of a copy, before any file is
// written.
func TestAFurtherCopyThatFailsStopsTheReview(t *testing.T) {
	web := newPutBackRepo(t, map[string]string{"a.txt": "a\n"}, map[string]string{"a.txt": "b\n"})
	api := newPutBackRepo(t, map[string]string{"x.sh": "x\n"}, map[string]string{"x.sh": "y\n"})
	const apiName = "example-org/api"
	repos := []stepclone.Repository{
		{Name: "example-org/web", Dir: ".", Commit: web.head, Source: web.source},
		{Name: apiName, Dir: ".qory/repositories/example-org/api", Commit: api.head, Source: api.source},
	}
	m := putBackListManifest(nil, []stepmanifest.Base{{Commit: web.base}, {Repository: apiName, Commit: api.base}},
		[]stepmanifest.Place{{Path: "."}, {Repository: apiName, Path: "."}}, nil)
	p, _ := putBackPlan(t, m, repos)
	var names []string
	runGitContainer = func(_ context.Context, c gitContainer) (int, error) {
		names = append(names, c.Name)
		return 3, nil
	}
	data, err := writePutBackOf(t, p)
	if !hasStop(err, "The session that copies the commit exited with 3, so the review did not start") || data != nil {
		t.Errorf("a failed copy returned %v with the file %s", err, data)
	}
	if !slices.Equal(names, []string{"qory-review-copy-r1-1"}) {
		t.Errorf("the copy containers are %q, want the one of the further repository", names)
	}
}
