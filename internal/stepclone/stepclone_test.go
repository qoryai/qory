package stepclone

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/qoryai/forager/wall"

	"github.com/qoryai/qory/internal/preparation"
	"github.com/qoryai/qory/internal/reviewcopy"
	"github.com/qoryai/qory/internal/stepmanifest"
)

// TestMain runs the tests with a check of the volume that reports that it compares case:
// the temporary folders of some machines ignore case, which would stop every clone.
func TestMain(m *testing.M) {
	caseOf = comparesCase
	os.Exit(m.Run())
}

// comparesCase is the check of a volume that compares case.
func comparesCase(string) (bool, error) { return false, nil }

// withCase sets the check of the volume to check for the test t.
func withCase(t *testing.T, check func(string) (bool, error)) {
	caseOf = check
	t.Cleanup(func() { caseOf = comparesCase })
}

// runName and apiName are the names of the run's repository and of a further one.
const (
	runName = "example-org/web"
	apiName = "example-org/api"
	apiDir  = ".qory/repositories/example-org/api"
)

// gitIn runs git in dir with no system or global configuration and returns its output.
func gitIn(t *testing.T, dir string, args ...string) string {
	t.Helper()
	c := exec.Command("git", args...)
	c.Dir = dir
	c.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_TERMINAL_PROMPT=0",
		"GIT_AUTHOR_NAME=Example", "GIT_AUTHOR_EMAIL=example@example.com", "GIT_COMMITTER_NAME=Example",
		"GIT_COMMITTER_EMAIL=example@example.com")
	out, err := c.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// files is a commit's files: a path with its text, with "-> " and a link's target, or with
// "@ " and the commit id of a submodule entry.
type files map[string]string

// commitFiles leaves exactly fs in the working tree of dir, besides .git, and commits it.
func commitFiles(t *testing.T, dir string, fs files) string {
	t.Helper()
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
	var gitlinks []string
	for p, text := range fs {
		if id, ok := strings.CutPrefix(text, "@ "); ok {
			gitlinks = append(gitlinks, "160000,"+id+","+p)
			continue
		}
		at := filepath.Join(dir, filepath.FromSlash(p))
		if err := os.MkdirAll(filepath.Dir(at), 0o755); err != nil {
			t.Fatal(err)
		}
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
	for _, entry := range gitlinks {
		gitIn(t, dir, "update-index", "--add", "--cacheinfo", entry)
	}
	gitIn(t, dir, "commit", "--quiet", "--allow-empty", "-m", "commit")
	return gitIn(t, dir, "rev-parse", "HEAD")
}

// history is a repository with a base commit and a head commit, and its private source,
// which has both.
type history struct {
	base, head, source string
}

// newHistory commits base, then head, in a new repository, and copies both commits into
// a private source.
func newHistory(t *testing.T, base, head files) history {
	t.Helper()
	return newHistoryIn(t, "sha1", base, head)
}

// newHistoryIn is [newHistory] for a repository with the object format format.
func newHistoryIn(t *testing.T, format string, base, head files) history {
	t.Helper()
	dir := t.TempDir()
	gitIn(t, dir, "init", "--quiet", "--object-format="+format)
	h := history{base: commitFiles(t, dir, base), head: commitFiles(t, dir, head)}
	h.source = filepath.Join(t.TempDir(), "source.git")
	if err := reviewcopy.CopyObjects(t.Context(), filepath.Join(dir, ".git"), h.source, h.head, h.base); err != nil {
		t.Fatal(err)
	}
	return h
}

// readTree is the files of the repository at dir, outside every .git and the folders in
// skip, as [files] has them.
func readTree(t *testing.T, dir string, skip ...string) files {
	t.Helper()
	out := files{}
	err := filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(dir, p)
		rel = filepath.ToSlash(rel)
		if d.Name() == ".git" || slices.Contains(skip, rel) {
			return filepath.SkipDir
		}
		switch {
		case d.Type()&os.ModeSymlink != 0:
			link, err := os.Readlink(p)
			out[rel] = "-> " + link
			return err
		case d.Type().IsRegular():
			data, err := os.ReadFile(p)
			out[rel] = string(data)
			return err
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// checkTree fails t unless the files at dir, outside skip, are want.
func checkTree(t *testing.T, dir string, want files, skip ...string) {
	t.Helper()
	got := readTree(t, dir, skip...)
	for p, text := range want {
		if got[p] != text {
			t.Errorf("%s is %q, want %q", p, got[p], text)
		}
	}
	for p := range got {
		if _, ok := want[p]; !ok {
			t.Errorf("%s is in the copy, with %q", p, got[p])
		}
	}
}

// webBase and webHead are the run's repository at its base commit and at the commit under
// review: a changed, an added and a deleted file, a locked file, a kept file, a folder
// that a link replaces, a link that a folder replaces, and a file outside the folders.
var (
	webBase = files{
		"checks/run.sh":   "locked base\n",
		"checks/data.txt": "data base\n",
		"checks/old.txt":  "old\n",
		"checks/keep.txt": "keep base\n",
		"linked/a.txt":    "a\n",
		"was-link":        "-> lib",
		"lib/code.txt":    "code base\n",
	}
	webHead = files{
		"checks/run.sh":        "locked head\n",
		"checks/data.txt":      "data head\n",
		"checks/new.txt":       "new\n",
		"checks/sub/added.txt": "added\n",
		"checks/keep.txt":      "keep head\n",
		"linked":               "-> lib",
		"was-link/b.txt":       "b\n",
		"lib/code.txt":         "code head\n",
	}
)

// manifest is a manifest with one step, build, whose read_only places are readOnly, which
// runs again in the put-back copy of folders with keep.
func manifest(readOnly []stepmanifest.Place, base []stepmanifest.Base, folders, keep []stepmanifest.Place) *stepmanifest.Manifest {
	return &stepmanifest.Manifest{
		Steps: []stepmanifest.Step{{ID: "build", Command: "sh checks/run.sh", ResultFile: "out/r.json", Minutes: 5,
			ReadOnly: readOnly}},
		PutBack: &stepmanifest.PutBack{Base: base, Folders: folders, Keep: keep, Steps: []string{"build"}},
	}
}

// TestSecondSetsTheFoldersBack makes the put-back copy for each case: in each folder, a
// changed and a deleted file have the base bytes again, an added file is removed with the
// folder it leaves empty, a locked and a kept file stay as under review, a link that
// replaces a folder is removed and the folder is checked out, and the reverse; a folder
// "." is the whole repository, a further repository is set back to its base alone, the
// locked files of another step stay. The index of each clone matches its work tree.
func TestSecondSetsTheFoldersBack(t *testing.T) {
	web := newHistory(t, webBase, merge(webHead, files{"checks/link.sh": "-> data.txt"}))
	api := newHistory(t, files{"checks/x.sh": "x base\n", "main.txt": "main base\n"},
		files{"checks/x.sh": "x head\n", "checks/y.sh": "y\n", "main.txt": "main head\n"})
	repos := []Repository{
		{Name: runName, Dir: ".", Commit: web.head, Source: web.source},
		{Name: apiName, Dir: apiDir, Commit: api.head, Source: api.source},
	}
	locked := []stepmanifest.Place{{Path: "checks/run.sh"}}
	kept := []stepmanifest.Place{{Path: "checks/keep.txt"}}
	folder := func(repo, p string) stepmanifest.Place { return stepmanifest.Place{Repository: repo, Path: p} }
	webBack := files{
		"checks/run.sh":   "locked head\n",
		"checks/data.txt": "data base\n",
		"checks/old.txt":  "old\n",
		"checks/keep.txt": "keep head\n",
		"lib/code.txt":    "code head\n",
	}
	apiHead := files{"checks/x.sh": "x head\n", "checks/y.sh": "y\n", "main.txt": "main head\n"}
	onWeb := []stepmanifest.Base{{Commit: web.base}}
	for _, c := range []struct {
		name    string
		folders []stepmanifest.Place
		base    []stepmanifest.Base
		other   []stepmanifest.Place // the read_only places of a second step
		web     files
		api     files
	}{
		{"the changed, added and deleted files of a folder", []stepmanifest.Place{folder("", "checks")}, onWeb, nil,
			merge(webBack, files{"linked": "-> lib", "was-link/b.txt": "b\n"}), apiHead},
		{"a link that replaces a folder, and a folder that replaces a link",
			[]stepmanifest.Place{folder("", "checks"), folder("", "linked"), folder("", "was-link")}, onWeb, nil,
			merge(webBack, files{"linked/a.txt": "a\n", "was-link": "-> lib"}), apiHead},
		{"the root folder", []stepmanifest.Place{folder("", ".")}, onWeb, nil,
			merge(webBack, files{"linked/a.txt": "a\n", "was-link": "-> lib", "lib/code.txt": "code base\n"}), apiHead},
		{"a further repository with a different base", []stepmanifest.Place{folder(apiName, "checks")},
			[]stepmanifest.Base{{Commit: web.base}, {Repository: apiName, Commit: api.base}}, nil,
			merge(webHead, files{"checks/link.sh": "-> data.txt"}), files{"checks/x.sh": "x base\n", "main.txt": "main head\n"}},
		{"the locked file of another step", []stepmanifest.Place{folder("", "checks")}, onWeb,
			[]stepmanifest.Place{{Path: "checks/data.txt"}},
			merge(webBack, files{"checks/data.txt": "data head\n", "linked": "-> lib", "was-link/b.txt": "b\n"}), apiHead},
	} {
		t.Run(c.name, func(t *testing.T) {
			m := manifest(locked, c.base, c.folders, kept)
			if c.other != nil {
				m.Steps = append(m.Steps, stepmanifest.Step{ID: "lint", Command: "true", ResultFile: "out/l.json",
					Minutes: 5, ReadOnly: c.other})
			}
			clones, err := New(m, repos)
			if err != nil {
				t.Fatal(err)
			}
			dir := filepath.Join(t.TempDir(), "copy")
			got, err := clones.Second(t.Context(), "build", dir)
			if err != nil {
				t.Fatal(err)
			}
			checkTree(t, dir, c.web, ".qory")
			checkTree(t, filepath.Join(dir, filepath.FromSlash(apiDir)), c.api)
			if _, err := os.Lstat(filepath.Join(dir, "checks", "sub")); c.folders[0].Repository == "" && !os.IsNotExist(err) {
				t.Errorf("the folder that the removal left empty stays: %v", err)
			}
			for _, d := range []string{dir, filepath.Join(dir, filepath.FromSlash(apiDir))} {
				if diff := gitIn(t, d, "diff", "--name-only"); diff != "" {
					t.Errorf("the index of %s differs from its work tree in\n%s", d, diff)
				}
			}
			real, err := filepath.EvalSymlinks(dir)
			if err != nil {
				t.Fatal(err)
			}
			want := []wall.Mount{{Path: filepath.Join(real, "checks")}, readOnly(filepath.Join(real, "checks", "run.sh"))}
			if !slices.Equal(got.Binds, want) {
				t.Errorf("binds %+v, want %+v", got.Binds, want)
			}
		})
	}
}

// merge is a copy of a with each file of b.
func merge(a, b files) files {
	out := files{}
	for _, fs := range []files{a, b} {
		for p, text := range fs {
			out[p] = text
		}
	}
	return out
}

// TestSecondStops makes no copy, and returns a stop whose first line starts with its fix,
// when a .gitattributes in a folder, below it or above it, or the .gitmodules at the top,
// is added, changed or deleted, in any case of the letters and in a further repository;
// a .gitattributes beside the folder, or a .gitmodules below the top, does not stop the
// second run. A locked file under a path where the base commit has a file, a locked
// place that is a link or has a link on its way, and a base commit with a file in or
// above the folder of a further repository, stop it too.
func TestSecondStops(t *testing.T) {
	const attributes = "Undo the change to .gitattributes or .gitmodules for a second run."
	const linkStop = "Replace the link at or above a read_only or put_back.keep place for a second run."
	plain := files{"checks/a/run.sh": "run\n", "other/x.txt": "x\n", "README.md": "readme\n",
		"checks/.gitattributes": "*.sh text\n"}
	for _, c := range []struct {
		name         string
		base, head   files
		folder, lock string
		api          bool // the case is in the further repository
		first, line2 string
	}{
		{"added in the folder", plain, files{"checks/a/.gitattributes": "* text\n"}, "checks/a", "", false,
			attributes, "checks/a/.gitattributes of the run's repository differs"},
		{"added below the folder", plain, files{"checks/a/b/.gitattributes": "* text\n"}, "checks/a", "", false,
			attributes, "checks/a/b/.gitattributes"},
		{"changed above the folder", plain, files{"checks/.gitattributes": "* -text\n"}, "checks/a", "", false,
			attributes, "checks/.gitattributes"},
		{"deleted above the folder", plain, files{"checks/.gitattributes": ""}, "checks/a", "", false,
			attributes, "checks/.gitattributes"},
		{"added at the top", plain, files{".gitattributes": "* text\n"}, "checks/a", "", false,
			attributes, ".gitattributes"},
		{"in capitals", plain, files{"checks/a/.GitAttributes": "* text\n"}, "checks/a", "", false,
			attributes, "checks/a/.GitAttributes"},
		{".gitmodules", plain, files{".gitmodules": "\n"}, "checks/a", "", false, attributes, ".gitmodules"},
		{"the root folder", plain, files{"other/.gitattributes": "* text\n"}, ".", "", false,
			attributes, "other/.gitattributes"},
		{"in a further repository", plain, files{"checks/a/.gitattributes": "* text\n"}, "checks/a", "", true,
			attributes, "checks/a/.gitattributes of repository example-org/api differs"},
		{"beside the folder", plain, files{"other/.gitattributes": "* text\n"}, "checks/a", "", false, "", ""},
		{".gitmodules below the top", plain, files{"checks/a/.gitmodules": "\n"}, "checks/a", "", false, "", ""},
		{"a locked file under a file of the base", plain, files{"checks/a/run.sh": "", "checks/a/run.sh/inner": "x\n"},
			"checks/a", "checks/a/run.sh/inner", false,
			"Remove the read_only or put_back.keep place under a file of the base commit.",
			"has a file at checks/a/run.sh, so the put-back copy cannot keep checks/a/run.sh/inner"},
		{"a locked link to a place under a file of the base",
			merge(plain, files{"checks/a/x": "x\n"}),
			files{"checks/a/x": "", "checks/a/x/y": "y\n", "checks/a/lnk": "-> x/y"}, "checks/a", "checks/a/lnk", false,
			linkStop, "The place checks/a/lnk of the run's repository is a link; " + stopLine},
		{"a link on the way to a locked file", plain,
			files{"checks/a/d": "-> ../d2", "checks/d2/run.sh": "run\n"}, "checks/a", "checks/a/d/run.sh", false,
			linkStop, "checks/a/d of the run's repository is a link on the way to the place checks/a/d/run.sh; " +
				stopLine},
		{"a file above the folder of a further repository",
			merge(plain, files{".qory/repositories/example-org": "f\n"}),
			files{".qory/repositories/example-org": ""}, ".", "", false,
			"Keep put_back.folders off the folder of a further repository.",
			"would set back .qory/repositories/example-org, at the folder of repository example-org/api"},
		{"the folder of a further repository", merge(plain, files{".qory/repositories/example-org/api/f.txt": "f\n"}),
			files{".qory/repositories/example-org/api/f.txt": ""}, ".", "", false, "Keep put_back.folders off the folder of a further repository.",
			"would set back .qory/repositories/example-org/api/f.txt, at the folder of repository example-org/api"},
	} {
		t.Run(c.name, func(t *testing.T) {
			head := merge(c.base, c.head)
			for p, text := range c.head {
				if text == "" {
					delete(head, p)
				}
			}
			changed := newHistory(t, c.base, head)
			same := newHistory(t, plain, plain)
			web, api := changed, same
			if c.api {
				web, api = same, changed
			}
			repo := ""
			if c.api {
				repo = apiName
			}
			lock := c.lock
			if lock == "" {
				lock = "checks/a/run.sh"
			}
			clones, err := New(manifest([]stepmanifest.Place{{Repository: repo, Path: lock}},
				[]stepmanifest.Base{{Commit: web.base}, {Repository: apiName, Commit: api.base}},
				[]stepmanifest.Place{{Repository: repo, Path: c.folder}}, nil),
				[]Repository{{Name: runName, Dir: ".", Commit: web.head, Source: web.source},
					{Name: apiName, Dir: apiDir, Commit: api.head, Source: api.source}})
			if err != nil {
				t.Fatal(err)
			}
			dir := filepath.Join(t.TempDir(), "copy")
			_, err = clones.Second(t.Context(), "build", dir)
			if c.first == "" {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			var stop *Stop
			if !errors.As(err, &stop) {
				t.Fatalf("error %v, want a stop", err)
			}
			first, rest, _ := strings.Cut(stop.Line, "\n")
			if first != c.first || !strings.Contains(rest, c.line2) {
				t.Errorf("stop\n%s\nwant the first line %q and %q after it", stop.Line, c.first, c.line2)
			}
			if len(first) > 100 {
				t.Errorf("the first line has %d characters", len(first))
			}
			if _, err := os.Lstat(dir); !os.IsNotExist(err) {
				t.Errorf("a copy was made: %v", err)
			}
		})
	}
}

// TestFirstLaysOutTheWorkingFolder makes a step's clone: the run's repository at the top
// and the further repository at its folder, each at its commit under review with a git
// folder whose log has that commit alone, every file writable, one bind for each path of
// a read_only place that exists, and none for a place that the clone lacks.
func TestFirstLaysOutTheWorkingFolder(t *testing.T) {
	web := newHistory(t, webBase, merge(webHead, files{"checks/link.sh": "-> run.sh"}))
	api := newHistory(t, files{"checks/x.sh": "x\n"}, files{"checks/x.sh": "x head\n"})
	repos := []Repository{
		{Name: runName, Dir: ".", Commit: web.head, Source: web.source},
		{Name: apiName, Dir: apiDir, Commit: api.head, Source: api.source},
	}
	m := &stepmanifest.Manifest{Steps: []stepmanifest.Step{{ID: "build", Command: "sh checks/run.sh",
		ResultFile: "out/r.json", Minutes: 5, ReadOnly: []stepmanifest.Place{
			{Path: "checks/run.sh"}, {Repository: apiName, Path: "checks/x.sh"}, {Path: "checks/run.sh"},
			{Path: "checks/missing.sh"}, {Repository: apiName, Path: "checks"},
		}}}}
	clones, err := New(m, repos)
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(t.TempDir(), "clone")
	got, err := clones.First(t.Context(), "build", dir)
	if err != nil {
		t.Fatal(err)
	}
	checkTree(t, dir, merge(webHead, files{"checks/link.sh": "-> run.sh"}), ".qory")
	checkTree(t, filepath.Join(dir, filepath.FromSlash(apiDir)), files{"checks/x.sh": "x head\n"})
	if head := gitIn(t, dir, "log", "--format=%H"); head != web.head {
		t.Errorf("the log of the run's clone is %q, want %s alone", head, web.head)
	}
	if head := gitIn(t, filepath.Join(dir, filepath.FromSlash(apiDir)), "rev-parse", "HEAD"); head != api.head {
		t.Errorf("HEAD of the further clone is %s, want %s", head, api.head)
	}
	if err := os.WriteFile(filepath.Join(dir, filepath.FromSlash(apiDir), "main.txt"), []byte("w\n"), 0o644); err != nil {
		t.Errorf("a write in the further repository: %v", err)
	}
	real, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	want := []wall.Mount{
		{Path: filepath.Join(real, "checks")},
		{Path: filepath.Join(real, ".qory")},
		{Path: filepath.Join(real, ".qory", "repositories")},
		{Path: filepath.Join(real, ".qory", "repositories", "example-org")},
		{Path: filepath.Join(real, filepath.FromSlash(apiDir))},
		readOnly(filepath.Join(real, "checks", "run.sh")),
		readOnly(filepath.Join(real, filepath.FromSlash(apiDir), "checks")),
	}
	if !slices.Equal(got.Binds, want) {
		t.Errorf("binds\n%+v\nwant\n%+v", got.Binds, want)
	}
	if len(got.Missing) != 1 || got.Missing[0].Path != "checks/missing.sh" {
		t.Errorf("missing %+v", got.Missing)
	}
}

// TestFirstChecksThePlacesOnTheClone returns an error, and leaves no folder, for a result
// file in a read_only place of the further repository, which only the clone's layout
// shows, for a further repository's step whose result file is in a read_only place of the
// run's repository, and for a commit of the run's repository with a file where the further
// repository goes, or a file or a link on its way there.
func TestFirstChecksThePlacesOnTheClone(t *testing.T) {
	web := newHistory(t, files{"a.txt": "a\n"}, files{"a.txt": "b\n"})
	api := newHistory(t, files{"checks/x.sh": "x\n"}, files{"checks/x.sh": "y\n"})
	repos := []Repository{
		{Name: runName, Dir: ".", Commit: web.head, Source: web.source},
		{Name: apiName, Dir: apiDir, Commit: api.head, Source: api.source},
	}
	m := &stepmanifest.Manifest{Steps: []stepmanifest.Step{{ID: "build", Command: "true",
		ResultFile: apiDir + "/checks/r.json", Minutes: 5,
		ReadOnly: []stepmanifest.Place{{Repository: apiName, Path: "checks"}}}}}
	clones, err := New(m, repos)
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(t.TempDir(), "clone")
	if _, err := clones.First(t.Context(), "build", dir); err == nil ||
		!strings.HasPrefix(err.Error(), "Move result_file of step build out of its read_only places.") {
		t.Errorf("a result file in a locked folder of the further repository: %v", err)
	}
	if _, err := os.Lstat(dir); !os.IsNotExist(err) {
		t.Errorf("the clone is left: %v", err)
	}

	// A step of the further repository, whose result file is in a read_only place of the
	// run's repository, whose folder holds the further repository's.
	m.Steps[0].Repository, m.Steps[0].ResultFile = apiName, "checks/r.json"
	m.Steps[0].ReadOnly = []stepmanifest.Place{{Path: apiDir + "/checks"}}
	if clones, err = New(m, repos); err != nil {
		t.Fatal(err)
	}
	if _, err := clones.First(t.Context(), "build", dir); err == nil ||
		!strings.HasPrefix(err.Error(), "Move result_file of step build out of its read_only places.") {
		t.Errorf("a result file in a locked folder of the run's repository: %v", err)
	}
	if _, err := os.Lstat(dir); !os.IsNotExist(err) {
		t.Errorf("the clone is left: %v", err)
	}

	m.Steps[0].Repository, m.Steps[0].ResultFile, m.Steps[0].ReadOnly = "", "r.json", nil
	for name, head := range map[string]files{
		"a file where the further repository goes": {".qory/repositories/example-org/api": "a file\n"},
		"a file on the way":                        {".qory/repositories": "a file\n"},
		"a link on the way":                        {".qory": "-> lib", "lib/repositories/example-org/a": "a\n"},
	} {
		taken := newHistory(t, files{"a.txt": "a\n"}, head)
		repos[0] = Repository{Name: runName, Dir: ".", Commit: taken.head, Source: taken.source}
		if clones, err = New(m, repos); err != nil {
			t.Fatal(err)
		}
		if _, err := clones.First(t.Context(), "build", dir); err == nil ||
			!strings.HasPrefix(err.Error(), "Remove the path of a further repository from the run's repository.") {
			t.Errorf("%s: %v", name, err)
		}
		if _, err := os.Lstat(dir); !os.IsNotExist(err) {
			t.Errorf("%s: the clone is left: %v", name, err)
		}
	}
}

// TestNewReturnsAnErrorForABadList returns an error for a put_back list with the run's
// repository both by its name and by no name, a repository that the run does not have, in
// a place or an install, a folder with no base, and repositories whose folders do not lay
// out one working folder.
func TestNewReturnsAnErrorForABadList(t *testing.T) {
	const id = "0123456789abcdef0123456789abcdef01234567"
	source := filepath.Join(t.TempDir(), "source.git")
	repos := []Repository{
		{Name: runName, Dir: ".", Commit: id, Source: source},
		{Name: apiName, Dir: apiDir, Commit: id, Source: source},
	}
	both := func(p string) []stepmanifest.Place {
		return []stepmanifest.Place{{Path: p}, {Repository: runName, Path: p + "-2"}}
	}
	run := []stepmanifest.Base{{Commit: id}}
	const further = "Give each further repository a name and a clean, relative folder outside .git."
	unknownInstall := manifest(nil, run, both("checks")[:1], nil)
	unknownInstall.Install = []stepmanifest.Install{{Repository: "example-org/other", Command: "c", Minutes: 1}}
	for _, c := range []struct {
		name  string
		m     *stepmanifest.Manifest
		repos []Repository
		first string
	}{
		{"put_back.base", manifest(nil, []stepmanifest.Base{{Commit: id}, {Repository: runName, Commit: id}},
			both("checks")[:1], nil), repos,
			"Name the run's repository in put_back.base one way: with no repository, or by name."},
		{"put_back.folders", manifest(nil, run, both("checks"), nil), repos,
			"Name the run's repository in put_back.folders one way: with no repository, or by name."},
		{"put_back.keep", manifest(nil, run, both("checks")[:1], both("checks/k")), repos,
			"Name the run's repository in put_back.keep one way: with no repository, or by name."},
		{"an unknown repository", manifest([]stepmanifest.Place{{Repository: "example-org/other", Path: "a"}}, run,
			both("checks")[:1], nil), repos, "Use a repository of the run for read_only[0] of step build."},
		{"an unknown install repository", unknownInstall, repos, "Use a repository of the run for install[0]."},
		{"a short base", manifest(nil, []stepmanifest.Base{{Commit: id[:12]}}, both("checks")[:1], nil), repos,
			"Write put_back.base[0] as a full commit id of 40 characters."},
		{"a folder with no base", manifest(nil, run, []stepmanifest.Place{{Repository: apiName, Path: "x"}}, nil), repos,
			"Add a put_back.base entry for the repository of put_back.folders[0]."},
		{"no run's repository", manifest(nil, run, nil, nil), repos[1:],
			`Give stepclone.New the run's repository: no repository has the folder ".".`},
		{"a folder in .git", manifest(nil, run, nil, nil),
			[]Repository{repos[0], {Name: apiName, Dir: ".git/api", Commit: id, Source: source}}, further},
		{"a folder with ..", manifest(nil, run, nil, nil),
			[]Repository{repos[0], {Name: apiName, Dir: "../api", Commit: id, Source: source}}, further},
		{"one folder twice", manifest(nil, run, nil, nil),
			[]Repository{repos[0], repos[1], {Name: "example-org/lib", Dir: apiDir, Commit: id, Source: source}},
			"Give each repository a different folder."},
	} {
		t.Run(c.name, func(t *testing.T) {
			_, err := New(c.m, c.repos)
			if err == nil {
				t.Fatal("no error; want one")
			}
			if first, _, _ := strings.Cut(err.Error(), "\n"); first != c.first {
				t.Errorf("first line %q, want %q", first, c.first)
			}
		})
	}
	if _, err := New(manifest(nil, run, both("checks")[:1], nil), repos); err != nil {
		t.Errorf("a manifest with one name for each repository: %v", err)
	}
}

// crName and crDir are the name and the folder of a change request folder of the run.
const (
	crName = "r-35-0a1b2c3d"
	crDir  = ".qory/change-requests/" + crName
)

// TestAStepRunsInAChangeRequestFolderAtItsBase runs a step of a change request folder,
// named by the folder's name, in a folder of the run's repository: the clone has the
// folder at its head, and the put-back copy sets the folder's check folder back to the
// folder's put_back.base, while the run's repository stays at its head. The locked file
// is bound read-only in the folder.
func TestAStepRunsInAChangeRequestFolderAtItsBase(t *testing.T) {
	web := newHistory(t, files{"app.txt": "web base\n"}, files{"app.txt": "web head\n"})
	crHead := files{"checks/run.sh": "locked\n", "checks/data.txt": "data head\n", "checks/new.txt": "new\n", "main.txt": "main head\n"}
	cr := newHistory(t, files{"checks/run.sh": "locked\n", "checks/data.txt": "data base\n", "main.txt": "main base\n"}, crHead)
	repos := []Repository{
		{Name: runName, Dir: ".", Commit: web.head, Source: web.source},
		{Name: crName, Path: runName, Dir: crDir, Commit: cr.head, Source: cr.source},
	}
	m := &stepmanifest.Manifest{
		Steps: []stepmanifest.Step{{ID: "build", Repository: crName, Command: "sh checks/run.sh", ResultFile: "out/r.json",
			Minutes: 5, ReadOnly: []stepmanifest.Place{{Repository: crName, Path: "checks/run.sh"}}}},
		PutBack: &stepmanifest.PutBack{Base: []stepmanifest.Base{{Repository: crName, Commit: cr.base}},
			Folders: []stepmanifest.Place{{Repository: crName, Path: "checks"}}, Keep: []stepmanifest.Place{}, Steps: []string{"build"}},
	}
	clones, err := New(m, repos)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		pass   string
		make   func(context.Context, string, string) (*Clone, error)
		folder files
	}{
		{"first", clones.First, crHead},
		{"second", clones.Second, files{"checks/run.sh": "locked\n", "checks/data.txt": "data base\n", "main.txt": "main head\n"}},
	} {
		t.Run(c.pass, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), c.pass)
			got, err := c.make(t.Context(), "build", dir)
			if err != nil {
				t.Fatal(err)
			}
			checkTree(t, dir, files{"app.txt": "web head\n"}, ".qory")
			checkTree(t, filepath.Join(dir, filepath.FromSlash(crDir)), c.folder)
			real, err := filepath.EvalSymlinks(dir)
			if err != nil {
				t.Fatal(err)
			}
			want := readOnly(filepath.Join(real, filepath.FromSlash(crDir), "checks", "run.sh"))
			if len(got.Binds) == 0 || got.Binds[len(got.Binds)-1] != want {
				t.Errorf("binds %+v, want %+v last", got.Binds, want)
			}
		})
	}
}

// TestNewStopsOnAMissingOrTwofoldFolderName stops a manifest whose repository is a change
// request folder's name that the run lacks, and one whose repository is both a folder's
// name and the path of a repository of the run: the folder's repository, a further
// repository or the repository of another folder, also in other letters. The path of the
// run's repository, which two folders share, passes.
func TestNewStopsOnAMissingOrTwofoldFolderName(t *testing.T) {
	const id = "0123456789abcdef0123456789abcdef01234567"
	source := filepath.Join(t.TempDir(), "source.git")
	run := Repository{Name: runName, Dir: ".", Commit: id, Source: source}
	folder := func(name, path string) Repository {
		return Repository{Name: name, Path: path, Dir: ".qory/change-requests/" + name, Commit: id, Source: source}
	}
	step := func(repo string) *stepmanifest.Manifest {
		return &stepmanifest.Manifest{Steps: []stepmanifest.Step{{ID: "build", Repository: repo, Command: "c",
			ResultFile: "r.json", Minutes: 1, ReadOnly: []stepmanifest.Place{}}}}
	}
	const both = "Use a repository of the run for step build.\n" +
		"%s is the name of a change request folder and the path of a repository of the run."
	for _, c := range []struct {
		name  string
		m     *stepmanifest.Manifest
		repos []Repository
		want  string
	}{
		{"a name the run lacks", step("r-36-0b0b0b0b"), []Repository{run, folder(crName, runName)},
			"Use a repository of the run for step build.\nThe run has no repository r-36-0b0b0b0b."},
		{"the folder's path", step("shop"), []Repository{run, folder("shop", "shop")}, fmt.Sprintf(both, "shop")},
		{"a further repository's path", step(crName), []Repository{run, folder(crName, runName),
			{Name: crName, Dir: apiDir, Commit: id, Source: source}}, fmt.Sprintf(both, crName)},
		{"another folder's path", step(crName), []Repository{run, folder(crName, runName), folder("r-37", crName)},
			fmt.Sprintf(both, crName)},
		{"a path in other letters", step(crName), []Repository{run, folder(crName, runName), folder("r-39", strings.ToUpper(crName))},
			fmt.Sprintf(both, crName)},
		{"the run's path", step(runName), []Repository{run, folder(crName, runName), folder("r-38", runName)}, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			_, err := New(c.m, c.repos)
			switch {
			case c.want == "" && err != nil:
				t.Errorf("a path of the run: %v", err)
			case c.want != "" && (err == nil || err.Error() != c.want):
				t.Errorf("error %v, want %q", err, c.want)
			}
		})
	}
}

// TestSecondReadsPathsAsWritten makes the put-back copy of a folder whose name and files
// have the characters of a git pattern, a quote and a space, with GIT_GLOB_PATHSPECS set:
// each path counts as written, so c1, whose files the patterns would match, stays as
// under review, and an added submodule entry is removed from the copy and the index.
func TestSecondReadsPathsAsWritten(t *testing.T) {
	t.Setenv("GIT_GLOB_PATHSPECS", "1")
	const folder = "c[1]*"
	both := func(state string) files {
		return files{
			folder + "/a*.txt":     "star " + state + "\n",
			folder + "/ab.txt":     "ab " + state + "\n",
			folder + "/it's a.txt": "quote " + state + "\n",
			"c1/ab.txt":            "c1 " + state + "\n",
			"c1/x.txt":             "x " + state + "\n",
		}
	}
	h := newHistory(t, both("base"), merge(both("head"), files{folder + "/new.txt": "new\n",
		folder + "/module": "@ 0123456789abcdef0123456789abcdef01234567"}))
	clones, err := New(manifest([]stepmanifest.Place{{Path: folder + "/ab.txt"}}, []stepmanifest.Base{{Commit: h.base}},
		[]stepmanifest.Place{{Path: folder}}, nil), []Repository{{Name: runName, Dir: ".", Commit: h.head, Source: h.source}})
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(t.TempDir(), "copy")
	if _, err := clones.Second(t.Context(), "build", dir); err != nil {
		t.Fatal(err)
	}
	checkTree(t, dir, merge(both("base"), files{folder + "/ab.txt": "ab head\n", "c1/ab.txt": "c1 head\n",
		"c1/x.txt": "x head\n"}))
	if _, err := os.Lstat(filepath.Join(dir, folder, "module")); !os.IsNotExist(err) {
		t.Errorf("the added submodule entry stays: %v", err)
	}
	if diff := gitIn(t, dir, "diff", "--name-only"); diff != "" {
		t.Errorf("the index differs from the work tree in\n%s", diff)
	}
}

// TestSecondChecksThePlacesAfterThePutBack is a base commit with checks/lnk, a link out of
// the repository, where the commit under review has a folder, and a result file in it:
// the clone of the commit under review passes the check of the places, and the put-back
// copy, with the link again, does not.
func TestSecondChecksThePlacesAfterThePutBack(t *testing.T) {
	h := newHistory(t, files{"checks/lnk": "-> ../../out", "checks/run.sh": "run\n"},
		files{"checks/lnk/f": "f\n", "checks/run.sh": "run\n"})
	m := manifest(nil, []stepmanifest.Base{{Commit: h.base}}, []stepmanifest.Place{{Path: "checks"}}, nil)
	m.Steps[0].ResultFile = "checks/lnk/r.json"
	clones, err := New(m, []Repository{{Name: runName, Dir: ".", Commit: h.head, Source: h.source}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := clones.First(t.Context(), "build", filepath.Join(t.TempDir(), "clone")); err != nil {
		t.Fatalf("the clone of the commit under review: %v", err)
	}
	dir := filepath.Join(t.TempDir(), "copy")
	_, err = clones.Second(t.Context(), "build", dir)
	var stop *Stop
	if err == nil || errors.As(err, &stop) || !strings.HasPrefix(err.Error(), "Fix result_file of step build") {
		t.Errorf("the put-back copy with a result file out of the repository: %v", err)
	}
	if _, err := os.Lstat(dir); !os.IsNotExist(err) {
		t.Errorf("the copy is left: %v", err)
	}
}

// TestGitErrorStartsWithTheSubcommand runs a git command that fails after a global option:
// the error starts with the subcommand; with options alone, it starts with "git failed".
func TestGitErrorStartsWithTheSubcommand(t *testing.T) {
	h := newHistory(t, files{"a.txt": "a\n"}, files{"a.txt": "b\n"})
	_, err := git(t.Context(), h.source, "", nil, "--literal-pathspecs", "cat-file", "-e", strings.Repeat("0", 40))
	if err == nil || !strings.HasPrefix(err.Error(), "git cat-file failed") {
		t.Errorf("the error of a failed git cat-file: %v", err)
	}
	_, err = git(t.Context(), h.source, "", nil, "--no-such-option")
	if err == nil || !strings.HasPrefix(err.Error(), "git failed") {
		t.Errorf("the error of a git with options alone: %v", err)
	}
}

// TestAGitThatCtxStoppedEndsWithItsCause stops a git, and the copy of the objects of a
// clone, with ctx: each error matches ctx's cause, as the time limit of a run is.
func TestAGitThatCtxStoppedEndsWithItsCause(t *testing.T) {
	h := newHistory(t, files{"a.txt": "a\n"}, files{"a.txt": "b\n"})
	// The first git checks git's version; it runs before ctx ends.
	if _, err := git(t.Context(), h.source, "", nil, "cat-file", "-e", h.head); err != nil {
		t.Fatal(err)
	}
	limit := errors.New("the time limit")
	ctx, cancel := context.WithCancelCause(t.Context())
	cancel(limit)
	_, err := git(ctx, h.source, "", nil, "cat-file", "-e", h.head)
	if !errors.Is(err, limit) || !strings.HasPrefix(err.Error(), "git cat-file failed") {
		t.Errorf("a git that ctx stopped: %v, want the cause", err)
	}
	m := &stepmanifest.Manifest{Steps: []stepmanifest.Step{{ID: "a", Command: "true", ResultFile: "r.xml",
		Minutes: 1, ReadOnly: []stepmanifest.Place{}}}}
	clones, err := New(m, []Repository{{Name: runName, Dir: ".", Commit: h.head, Source: h.source}})
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(t.TempDir(), "clone")
	if _, err := clones.First(ctx, "a", dir); !errors.Is(err, limit) {
		t.Errorf("a clone that ctx stopped: %v, want the cause", err)
	}
	if _, err := os.Lstat(dir); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the clone is left: %v", err)
	}
}

// TestNameStatusRefusesAnUnknownList reads a list of git diff with an odd number of
// fields, and one with an unknown status.
func TestNameStatusRefusesAnUnknownList(t *testing.T) {
	const fix = "Report a qory bug at github.com/qoryai/qory/issues: git diff gave an unknown list.\n"
	for _, c := range []struct{ out, line2 string }{
		{"M\x00a.txt\x00D\x00", "The list has an odd number of fields."},
		{"R100\x00a.txt\x00", "The list has the status R100."},
	} {
		_, err := nameStatus([]byte(c.out))
		if err == nil || err.Error() != fix+c.line2 {
			t.Errorf("%q: %v, want %q", c.out, err, fix+c.line2)
		}
	}
	got, err := nameStatus([]byte("A\x00new.txt\x00M\x00a.txt\x00"))
	if err != nil || len(got) != 2 || !got[0].added || got[1].added {
		t.Errorf("a known list: %+v, %v", got, err)
	}
}

// TestSHA256Repositories is the run's repository and a further one with SHA-256 ids: New
// takes the 64-character commits and base, First checks out each commit under review,
// and Second sets the put_back folder back to the base.
func TestSHA256Repositories(t *testing.T) {
	web := newHistoryIn(t, "sha256", files{"checks/a.txt": "a base\n", "checks/run.sh": "base\n"},
		files{"checks/a.txt": "a head\n", "checks/run.sh": "head\n", "checks/new.txt": "new\n"})
	api := newHistoryIn(t, "sha256", files{"x.txt": "x base\n"}, files{"x.txt": "x head\n"})
	if len(web.head) != 64 || len(web.base) != 64 || len(api.head) != 64 {
		t.Fatalf("the ids %s, %s and %s are no SHA-256 ids", web.head, web.base, api.head)
	}
	repos := []Repository{
		{Name: runName, Dir: ".", Commit: web.head, Source: web.source},
		{Name: apiName, Dir: apiDir, Commit: api.head, Source: api.source},
	}
	clones, err := New(manifest([]stepmanifest.Place{{Path: "checks/run.sh"}}, []stepmanifest.Base{{Commit: web.base}},
		[]stepmanifest.Place{{Path: "checks"}}, nil), repos)
	if err != nil {
		t.Fatal(err)
	}
	first := filepath.Join(t.TempDir(), "clone")
	if _, err := clones.First(t.Context(), "build", first); err != nil {
		t.Fatal(err)
	}
	checkTree(t, first, files{"checks/a.txt": "a head\n", "checks/run.sh": "head\n", "checks/new.txt": "new\n"}, ".qory")
	checkTree(t, filepath.Join(first, filepath.FromSlash(apiDir)), files{"x.txt": "x head\n"})
	if head := gitIn(t, first, "rev-parse", "HEAD"); head != web.head {
		t.Errorf("HEAD of the clone is %s, want %s", head, web.head)
	}
	second := filepath.Join(t.TempDir(), "copy")
	if _, err := clones.Second(t.Context(), "build", second); err != nil {
		t.Fatal(err)
	}
	checkTree(t, second, files{"checks/a.txt": "a base\n", "checks/run.sh": "head\n"}, ".qory")
}

// TestEachCloneHasTheBranchsBase makes the clones of both runs with the commit that the
// branch was cut from among [Repository.Bases]: git archive reads its files, the log of HEAD
// is HEAD alone, and each commit is in the clone once, also when the base is the commit
// under review or the put_back.base commit, and so is each of two bases. With no base, the
// clones have the commits that they had before.
func TestEachCloneHasTheBranchsBase(t *testing.T) {
	repo := t.TempDir()
	gitIn(t, repo, "init", "--quiet")
	baseFiles := files{"checks/a.txt": "a base\n", "main.txt": "main\n"}
	base := commitFiles(t, repo, baseFiles)
	lock := commitFiles(t, repo, files{"checks/a.txt": "a lock\n", "main.txt": "main\n"})
	head := commitFiles(t, repo, files{"checks/a.txt": "a head\n", "main.txt": "changed\n"})
	source := filepath.Join(t.TempDir(), "source.git")
	if err := reviewcopy.CopyObjects(t.Context(), filepath.Join(repo, ".git"), source, head, base, lock); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name          string
		bases         []string
		putBack       string
		first, second []string
	}{
		{"a base below the lock's commit", []string{base}, lock, []string{head, base}, []string{head, base, lock}},
		{"the put_back.base commit", []string{base}, base, []string{head, base}, []string{head, base}},
		{"two bases", []string{lock, base}, lock, []string{head, lock, base}, []string{head, lock, base}},
		{"the commit under review", []string{head}, lock, []string{head}, []string{head, lock}},
		{"no base", nil, lock, []string{head}, []string{head, lock}},
	} {
		t.Run(c.name, func(t *testing.T) {
			clones, err := New(manifest(nil, []stepmanifest.Base{{Commit: c.putBack}}, []stepmanifest.Place{{Path: "checks"}}, nil),
				[]Repository{{Name: runName, Dir: ".", Commit: head, Bases: c.bases, Source: source}})
			if err != nil {
				t.Fatal(err)
			}
			for _, pass := range []struct {
				name  string
				clone func(context.Context, string, string) (*Clone, error)
				want  []string
			}{{"first", clones.First, c.first}, {"second", clones.Second, c.second}} {
				dir := filepath.Join(t.TempDir(), pass.name)
				if _, err := pass.clone(t.Context(), "build", dir); err != nil {
					t.Fatalf("%s: %v", pass.name, err)
				}
				shallow, err := os.ReadFile(filepath.Join(dir, ".git", "shallow"))
				if err != nil {
					t.Fatal(err)
				}
				if got := strings.Fields(string(shallow)); !slices.Equal(got, pass.want) {
					t.Errorf("%s: the clone has the commits %q, want %q", pass.name, got, pass.want)
				}
				if log := gitIn(t, dir, "log", "--format=%H"); log != head {
					t.Errorf("%s: the log of HEAD is %q, want %s alone", pass.name, log, head)
				}
				if slices.Contains(c.bases, base) {
					out := t.TempDir()
					gitIn(t, dir, "archive", "--output="+filepath.Join(out, "base.tar"), base)
					tree := filepath.Join(out, "tree")
					if err := os.Mkdir(tree, 0o755); err != nil {
						t.Fatal(err)
					}
					if text, err := exec.Command("tar", "-xf", filepath.Join(out, "base.tar"), "-C", tree).CombinedOutput(); err != nil {
						t.Fatalf("%s: tar: %v\n%s", pass.name, err, text)
					}
					checkTree(t, tree, baseFiles)
				}
			}
		})
	}
}

// TestSecondStopsOnAKeepLink is a put_back.keep place that the commit under review adds as
// a link to a changed file beside it, or to its folder: the put-back copy would keep the
// changed files, so the second run stops and no copy is left.
func TestSecondStopsOnAKeepLink(t *testing.T) {
	for name, link := range map[string]string{"to a file": "-> conftest.py", "to its folder": "-> ."} {
		t.Run(name, func(t *testing.T) {
			h := newHistory(t,
				files{"tests/conftest.py": "base\n", "tests/locked.py": "locked\n", "tests/helper.py": "helper base\n"},
				files{"tests/conftest.py": "tampered\n", "tests/locked.py": "locked\n", "tests/helper.py": "helper head\n",
					"tests/added_helper.py": "added\n", "tests/test_new.py": link})
			m := manifest([]stepmanifest.Place{{Path: "tests/locked.py"}}, []stepmanifest.Base{{Commit: h.base}},
				[]stepmanifest.Place{{Path: "tests"}}, []stepmanifest.Place{{Path: "tests/test_new.py"}})
			clones, err := New(m, []Repository{{Name: runName, Dir: ".", Commit: h.head, Source: h.source}})
			if err != nil {
				t.Fatal(err)
			}
			dir := filepath.Join(t.TempDir(), "copy")
			_, err = clones.Second(t.Context(), "build", dir)
			var stop *Stop
			if !errors.As(err, &stop) || stop.Line != "Replace the link at or above a read_only or put_back.keep place "+
				"for a second run.\nThe place tests/test_new.py of the run's repository is a link; "+stopLine {
				t.Errorf("error %v, want the stop for a link", err)
			}
			if _, err := os.Lstat(dir); !os.IsNotExist(err) {
				t.Errorf("a copy was made: %v", err)
			}
		})
	}
}

// TestOutermostKeepsEachPlaceAsWritten drops a mount at the Path of an earlier one and one
// inside another's Path, and keeps "Tests" and "tests/x.sh", two places on a file system
// that compares case.
func TestOutermostKeepsEachPlaceAsWritten(t *testing.T) {
	m := func(p string) wall.Mount { return readOnly("/c/" + p) }
	got := outermost([]wall.Mount{m("checks/run.sh"), m("checks"), m("checks"), m("Tests"), m("tests/x.sh")})
	want := []wall.Mount{m("checks"), m("Tests"), m("tests/x.sh")}
	if !slices.Equal(got, want) {
		t.Errorf("outermost is %+v, want %+v", got, want)
	}
}

// TestFirstStopsOnALinkedPlace is a read_only place that is a link, and one with a link on
// its way, in a further repository: the step's clone stops, and no clone is left.
func TestFirstStopsOnALinkedPlace(t *testing.T) {
	web := newHistory(t, files{"a.txt": "a\n"}, files{"a.txt": "b\n"})
	api := newHistory(t, files{"checks/x.sh": "x\n"},
		files{"checks/x.sh": "x\n", "checks/link.sh": "-> x.sh", "real/y.sh": "y\n", "dir": "-> real"})
	repos := []Repository{
		{Name: runName, Dir: ".", Commit: web.head, Source: web.source},
		{Name: apiName, Dir: apiDir, Commit: api.head, Source: api.source},
	}
	const first = "Replace the link at or above a read_only place for the step."
	for place, line2 := range map[string]string{
		"checks/link.sh": "The place checks/link.sh of repository example-org/api is a link",
		"dir/y.sh":       "dir of repository example-org/api is a link on the way to the place dir/y.sh",
	} {
		m := &stepmanifest.Manifest{Steps: []stepmanifest.Step{{ID: "build", Command: "true", ResultFile: "r.json",
			Minutes: 5, ReadOnly: []stepmanifest.Place{{Repository: apiName, Path: place}}}}}
		clones, err := New(m, repos)
		if err != nil {
			t.Fatal(err)
		}
		dir := filepath.Join(t.TempDir(), "clone")
		_, err = clones.First(t.Context(), "build", dir)
		var stop *Stop
		if !errors.As(err, &stop) || stop.Line != first+"\n"+line2+"; qory removed the clone and ran no step." {
			t.Errorf("%s: error %v, want the stop for a link", place, err)
		}
		if _, err := os.Lstat(dir); !os.IsNotExist(err) {
			t.Errorf("%s: the clone is left: %v", place, err)
		}
	}
}

// TestSecondStopsOnALinkOnTheWayToARemovedFile is a commit under review that adds
// tests/L/x and tests/l, a link to ../checks, beside the locked checks/x. On a volume that
// ignores case, which the replaced check of the tests lets through, the clone has the link
// alone, and the removal of tests/L/x would remove checks/x through it: the second run
// stops. Elsewhere, checks/x stays.
func TestSecondStopsOnALinkOnTheWayToARemovedFile(t *testing.T) {
	repo := t.TempDir()
	gitIn(t, repo, "init", "--quiet", "--object-format=sha1")
	base := commitFiles(t, repo, files{"tests/a.txt": "a\n", "checks/x": "locked\n"})
	commitFiles(t, repo, files{"tests/a.txt": "a\n", "checks/x": "locked\n", "tests/L/x": "added\n"})
	// The link goes into the index alone: on a file system that ignores case, tests/L has
	// its name.
	link := filepath.Join(t.TempDir(), "link")
	if err := os.WriteFile(link, []byte("../checks"), 0o644); err != nil {
		t.Fatal(err)
	}
	blob := gitIn(t, repo, "hash-object", "-w", link)
	gitIn(t, repo, "-c", "core.ignorecase=false", "update-index", "--add", "--cacheinfo", "120000,"+blob+",tests/l")
	gitIn(t, repo, "-c", "core.ignorecase=false", "commit", "--quiet", "-m", "link")
	head := gitIn(t, repo, "rev-parse", "HEAD")
	source := filepath.Join(t.TempDir(), "source.git")
	if err := reviewcopy.CopyObjects(t.Context(), filepath.Join(repo, ".git"), source, head, base); err != nil {
		t.Fatal(err)
	}
	clones, err := New(manifest([]stepmanifest.Place{{Path: "checks/x"}}, []stepmanifest.Base{{Commit: base}},
		[]stepmanifest.Place{{Path: "tests"}}, nil), []Repository{{Name: runName, Dir: ".", Commit: head, Source: source}})
	if err != nil {
		t.Fatal(err)
	}
	parent := t.TempDir()
	dir := filepath.Join(parent, "copy")
	_, err = clones.Second(t.Context(), "build", dir)
	probe := filepath.Join(parent, "probe")
	if err := os.Mkdir(probe, 0o755); err != nil {
		t.Fatal(err)
	}
	folds, probeErr := foldsCase(probe)
	if probeErr != nil {
		t.Fatal(probeErr)
	}
	if !folds {
		if err != nil {
			t.Fatal(err)
		}
		if data, err := os.ReadFile(filepath.Join(dir, "checks", "x")); err != nil || string(data) != "locked\n" {
			t.Errorf("checks/x has %q, %v; want the locked bytes", data, err)
		}
		return
	}
	var stop *Stop
	if !errors.As(err, &stop) || stop.Line != "Remove the link on the way to a file that the put-back removes, for a "+
		"second run.\ntests/L of the run's repository is a link on the way to tests/L/x, which the commit under "+
		"review adds; "+stopLine {
		t.Errorf("error %v, want the stop for a link on the way", err)
	}
	if _, err := os.Lstat(dir); !os.IsNotExist(err) {
		t.Errorf("a copy was made: %v", err)
	}
}

// TestMountsBindTheFoldersOnTheWay: a place one name below the working folder gets its
// read-only bind alone; a deeper place, in the run's repository or a further one, gets a
// writable bind of each folder on its way first, each folder once, parents first. A place
// inside another read-only place is dropped, and so are the folders on its way inside it.
func TestMountsBindTheFoldersOnTheWay(t *testing.T) {
	const real = "/c"
	rw := func(p string) wall.Mount { return wall.Mount{Path: real + "/" + p} }
	ro := func(p string) wall.Mount { return readOnly(real + "/" + p) }
	for _, c := range []struct {
		name   string
		places []string
		want   []wall.Mount
	}{
		{"one name below", []string{"checks.sh"}, []wall.Mount{ro("checks.sh")}},
		{"two names below", []string{"checks/run.sh"}, []wall.Mount{rw("checks"), ro("checks/run.sh")}},
		{"a further repository", []string{apiDir + "/checks/x.sh"}, []wall.Mount{rw(".qory"), rw(".qory/repositories"),
			rw(".qory/repositories/example-org"), rw(apiDir), rw(apiDir + "/checks"), ro(apiDir + "/checks/x.sh")}},
		{"places that share folders", []string{"repo2/locked/checks.cjs", "repo2/locked/lib/deep/x.cjs",
			"repo2/locked/lib", "repo2/locked/checks.cjs"},
			[]wall.Mount{rw("repo2"), rw("repo2/locked"), ro("repo2/locked/checks.cjs"), ro("repo2/locked/lib")}},
	} {
		got, err := mounts(real, c.places)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if !slices.Equal(got, c.want) {
			t.Errorf("%s: mounts\n%+v\nwant\n%+v", c.name, got, c.want)
		}
	}
}

// TestCloneStopsOnAVolumeThatIgnoresCase is a check of the volume that finds the clone's
// name in another case, and one that fails: First and Second stop and leave no clone.
func TestCloneStopsOnAVolumeThatIgnoresCase(t *testing.T) {
	h := newHistory(t, files{"checks/run.sh": "base\n"}, files{"checks/run.sh": "head\n"})
	clones, err := New(manifest([]stepmanifest.Place{{Path: "checks/run.sh"}}, []stepmanifest.Base{{Commit: h.base}},
		[]stepmanifest.Place{{Path: "checks"}}, nil), []Repository{{Name: runName, Dir: ".", Commit: h.head,
		Source: h.source}})
	if err != nil {
		t.Fatal(err)
	}
	const first = "Run on Linux, or put the run folder on a case-sensitive volume, then run again.\n"
	for _, c := range []struct {
		name  string
		check func(string) (bool, error)
		line2 string
	}{
		{"ignores case", func(string) (bool, error) { return true, nil },
			"%s is on a volume that ignores case: case-probe and CASE-PROBE are one file; qory made no copy and ran " +
				"no step."},
		{"cannot tell", func(string) (bool, error) { return false, errors.New("lstat failed") },
			"The check of whether %s is on a volume that ignores case failed: lstat failed; qory made no copy and " +
				"ran no step."},
	} {
		withCase(t, c.check)
		for run, call := range map[string]func(string) (*Clone, error){
			"First":  func(dir string) (*Clone, error) { return clones.First(t.Context(), "build", dir) },
			"Second": func(dir string) (*Clone, error) { return clones.Second(t.Context(), "build", dir) },
		} {
			parent := t.TempDir()
			dir := filepath.Join(parent, "copy")
			_, err := call(dir)
			var stop *Stop
			if want := first + fmt.Sprintf(c.line2, parent); !errors.As(err, &stop) || stop.Line != want {
				t.Errorf("%s, %s: error %v, want\n%s", c.name, run, err, want)
			}
			if _, err := os.Lstat(dir); !os.IsNotExist(err) {
				t.Errorf("%s, %s: the clone is left: %v", c.name, run, err)
			}
		}
		// A cause that SetCaseCause sets is the stop's last line.
		const cause = "qory could not make a case-sensitive disk image for the step copies: hdiutil: create failed."
		clones.SetCaseCause(cause)
		parent := t.TempDir()
		_, err := clones.First(t.Context(), "build", filepath.Join(parent, "copy"))
		var stop *Stop
		if want := first + fmt.Sprintf(c.line2, parent) + "\n" + cause; !errors.As(err, &stop) || stop.Line != want {
			t.Errorf("%s, with a cause: error %v, want\n%s", c.name, err, want)
		}
		clones.SetCaseCause("")
	}
}

// TestFirstChecksTheVolumeOfThisMachine runs the check of the volume on a clone folder of
// this machine named with digits only: First stops where the volume ignores case, and
// runs elsewhere with no probe file left in the clone.
func TestFirstChecksTheVolumeOfThisMachine(t *testing.T) {
	withCase(t, foldsCase)
	ignores := ignoresCase(t)
	h := newHistory(t, files{"a.txt": "a\n"}, files{"a.txt": "b\n"})
	clones, err := New(&stepmanifest.Manifest{Steps: []stepmanifest.Step{{ID: "build", Command: "true",
		ResultFile: "r.json", Minutes: 5}}}, []Repository{{Name: runName, Dir: ".", Commit: h.head, Source: h.source}})
	if err != nil {
		t.Fatal(err)
	}
	parent := t.TempDir()
	dir := filepath.Join(parent, "20261127")
	_, err = clones.First(t.Context(), "build", dir)
	var stop *Stop
	switch {
	case !ignores && err != nil:
		t.Errorf("on a volume that compares case, First: %v", err)
	case !ignores:
		if _, err := os.Lstat(filepath.Join(dir, caseProbe)); !os.IsNotExist(err) {
			t.Errorf("the probe file is left: %v", err)
		}
	case !errors.As(err, &stop) || stop.Line != "Run on Linux, or put the run folder on a case-sensitive volume, "+
		"then run again.\n"+parent+" is on a volume that ignores case: case-probe and CASE-PROBE are one file; "+
		"qory made no copy and ran no step.":
		t.Errorf("on a volume that ignores case, First: %v", err)
	default:
		if _, err := os.Lstat(dir); !os.IsNotExist(err) {
			t.Errorf("the clone is left: %v", err)
		}
	}
}

// ignoresCase is whether a temporary folder of this machine finds a file by its name in
// another case, looked up without [foldsCase].
func ignoresCase(t *testing.T) bool {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "Probe"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	a, err := os.Lstat(filepath.Join(dir, "Probe"))
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.Lstat(filepath.Join(dir, "pROBE"))
	return err == nil && os.SameFile(a, b)
}

// TestFoldsCaseLeavesNoProbe is the check on an empty folder named with digits only, which
// matches a look-up in the other case and leaves the folder empty, and on a folder that
// has a file at the probe's name, which fails and leaves that file.
func TestFoldsCaseLeavesNoProbe(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "42")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if folds, err := foldsCase(dir); err != nil || folds != ignoresCase(t) {
		t.Errorf("foldsCase is %v, %v; want %v, nil", folds, err, ignoresCase(t))
	}
	if left, err := os.ReadDir(dir); err != nil || len(left) != 0 {
		t.Errorf("the folder has %v, %v; want it empty", left, err)
	}
	if err := os.WriteFile(filepath.Join(dir, caseProbe), []byte("kept\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := foldsCase(dir); err == nil {
		t.Error("foldsCase on a folder with a file at the probe's name: no error")
	}
	if data, err := os.ReadFile(filepath.Join(dir, caseProbe)); err != nil || string(data) != "kept\n" {
		t.Errorf("the file at the probe's name has %q, %v; want it kept", data, err)
	}
}

// TestAppCopyIsTheCommitOrThePutBackState makes the app copy of the first pass at the
// commit under review and that of the second pass in the put-back state, as the step
// clones have them, with no binds.
func TestAppCopyIsTheCommitOrThePutBackState(t *testing.T) {
	web := newHistory(t, webBase, webHead)
	clones, err := New(manifest([]stepmanifest.Place{{Path: "checks/run.sh"}}, []stepmanifest.Base{{Commit: web.base}},
		[]stepmanifest.Place{{Path: "checks"}}, []stepmanifest.Place{{Path: "checks/keep.txt"}}),
		[]Repository{{Name: runName, Dir: ".", Commit: web.head, Source: web.source}})
	if err != nil {
		t.Fatal(err)
	}
	back := files{
		"checks/run.sh":   "locked head\n",
		"checks/data.txt": "data base\n",
		"checks/old.txt":  "old\n",
		"checks/keep.txt": "keep head\n",
		"linked":          "-> lib",
		"was-link/b.txt":  "b\n",
		"lib/code.txt":    "code head\n",
	}
	for _, c := range []struct {
		name   string
		second bool
		want   files
	}{{"first", false, webHead}, {"second", true, back}} {
		dir := filepath.Join(t.TempDir(), "app")
		got, err := clones.AppCopy(t.Context(), dir, c.second, nil)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if got.Dir != dir || got.Binds != nil || got.Missing != nil {
			t.Errorf("%s: the copy is %+v; want the folder %s with no binds", c.name, got, dir)
		}
		checkTree(t, dir, c.want)
	}
}

// TestAppCopyStopsAsTheClones stops the app copy where the step clones stop: on a volume
// that ignores case for both passes, and on a changed .gitattributes for the second. It
// leaves no folder.
func TestAppCopyStopsAsTheClones(t *testing.T) {
	plain := files{"checks/run.sh": "run\n", "checks/.gitattributes": "*.sh text\n"}
	h := newHistory(t, plain, merge(plain, files{"checks/.gitattributes": "* -text\n"}))
	clones, err := New(manifest([]stepmanifest.Place{{Path: "checks/run.sh"}}, []stepmanifest.Base{{Commit: h.base}},
		[]stepmanifest.Place{{Path: "checks"}}, nil), []Repository{{Name: runName, Dir: ".", Commit: h.head,
		Source: h.source}})
	if err != nil {
		t.Fatal(err)
	}
	check := func(name string, second bool, first string) {
		t.Helper()
		dir := filepath.Join(t.TempDir(), "app")
		_, err := clones.AppCopy(t.Context(), dir, second, nil)
		var stop *Stop
		if !errors.As(err, &stop) || !strings.HasPrefix(stop.Line, first+"\n") {
			t.Errorf("%s: error %v; want a stop that starts %q", name, err, first)
		}
		if _, err := os.Lstat(dir); !os.IsNotExist(err) {
			t.Errorf("%s: the copy is left: %v", name, err)
		}
	}
	check("second, .gitattributes", true, "Undo the change to .gitattributes or .gitmodules for a second run.")
	withCase(t, func(string) (bool, error) { return true, nil })
	const caseFix = "Run on Linux, or put the run folder on a case-sensitive volume, then run again."
	check("first, case", false, caseFix)
}

// TestAppCopyStopsOnAPlaceThatAContainerUses refuses an app copy that is, lies inside or
// holds a place to avoid, also through a link to it, or a place that cannot be resolved,
// makes no copy, and makes one beside those places.
func TestAppCopyStopsOnAPlaceThatAContainerUses(t *testing.T) {
	h := newHistory(t, files{"run.sh": "base\n"}, files{"run.sh": "head\n"})
	clones, err := New(&stepmanifest.Manifest{Steps: []stepmanifest.Step{{ID: "build", Command: "true",
		ResultFile: "r.json", Minutes: 1, ReadOnly: []stepmanifest.Place{}}}},
		[]Repository{{Name: runName, Dir: ".", Commit: h.head, Source: h.source}})
	if err != nil {
		t.Fatal(err)
	}
	parent, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(parent, "app")
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(parent, link); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		place, how string
	}{
		{dir, "is"},
		{parent, "contains"},
		{filepath.Join(dir, "web"), "lies inside"},
		{link, "contains"},
	} {
		_, err := clones.AppCopy(t.Context(), dir, false, []string{filepath.Join(parent, "beside"), c.place})
		first, second, _ := strings.Cut(fmt.Sprint(err), "\n")
		if !strings.HasPrefix(first, "Report a qory bug at github.com/qoryai/qory/issues: ") ||
			second != fmt.Sprintf("%s %s the copy at %s.", cut(c.place), c.how, cut(dir)) {
			t.Errorf("%s: error %v; want the bug line and %q", c.place, err, c.how)
		}
		if len(first) > 100 {
			t.Errorf("the first line has %d characters", len(first))
		}
		if _, err := os.Lstat(dir); !os.IsNotExist(err) {
			t.Fatalf("%s: a copy was made: %v", c.place, err)
		}
	}
	// A place on a loop of links cannot be resolved: the copy is refused, not made.
	loop := t.TempDir()
	if err := os.Symlink("b", filepath.Join(loop, "a")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("a", filepath.Join(loop, "b")); err != nil {
		t.Fatal(err)
	}
	place := filepath.Join(loop, "a", "web")
	_, err = clones.AppCopy(t.Context(), dir, false, []string{place})
	if first, second, _ := strings.Cut(fmt.Sprint(err), "\n"); !strings.HasPrefix(first, "Report a qory bug") ||
		!strings.HasPrefix(second, "qory could not resolve "+cut(place)+": ") {
		t.Errorf("a place on a loop of links: error %v; want the bug line", err)
	}
	if _, err := os.Lstat(dir); !os.IsNotExist(err) {
		t.Fatalf("a copy was made beside a place on a loop of links: %v", err)
	}
	if _, err := clones.AppCopy(t.Context(), dir, false, []string{filepath.Join(parent, "beside")}); err != nil {
		t.Fatal(err)
	}
}

// passClones are the clones of a manifest with three steps: build locks checks/run.sh, film
// locks nothing, and linked locks a file behind a link of the commit under review. build and
// film run in the put-back copy too.
func passClones(t *testing.T) *Clones {
	t.Helper()
	web := newHistory(t, webBase, webHead)
	m := manifest([]stepmanifest.Place{{Path: "checks/run.sh"}}, []stepmanifest.Base{{Commit: web.base}},
		[]stepmanifest.Place{{Path: "checks"}}, nil)
	m.Steps = append(m.Steps, stepmanifest.Step{ID: "film", Command: "film", ResultFile: "r", Minutes: 1},
		stepmanifest.Step{ID: "linked", Command: "c", ResultFile: "r", Minutes: 1, ReadOnly: []stepmanifest.Place{{Path: "linked/code.txt"}}})
	m.PutBack.Steps = append(m.PutBack.Steps, "film")
	clones, err := New(m, []Repository{{Name: runName, Dir: ".", Commit: web.head, Bases: []string{web.base}, Source: web.source}})
	if err != nil {
		t.Fatal(err)
	}
	return clones
}

// TestPassLocksThePlacesOfEveryStep: the clone of the installs binds the places of every step
// that runs, each step has its places alone, and a step with a link on the way has its stop.
func TestPassLocksThePlacesOfEveryStep(t *testing.T) {
	clones := passClones(t)
	parent, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(parent, "clone")
	got, err := clones.Pass(t.Context(), dir, false)
	if err != nil {
		t.Fatal(err)
	}
	checkTree(t, dir, webHead)
	locked := []wall.Mount{{Path: filepath.Join(dir, "checks")}, {Path: filepath.Join(dir, "checks", "run.sh"), ReadOnly: true}}
	if got.Dir != dir || !slices.Equal(got.Binds, locked) || len(got.Steps) != 3 {
		t.Errorf("the pass has the binds %+v and %d steps, want %+v and 3", got.Binds, len(got.Steps), locked)
	}
	if one := got.Steps["build"].Clone; one == nil || one.Dir != dir || !slices.Equal(one.Binds, locked) {
		t.Errorf("build has %+v, want %+v", one, locked)
	}
	if one := got.Steps["film"].Clone; one == nil || len(one.Binds) != 0 {
		t.Errorf("film has %+v, want no bind", one)
	}
	if stop := got.Steps["linked"].Stop; stop == nil || !strings.HasPrefix(stop.Line, "Replace the link at or above a read_only place for the step.\n") {
		t.Errorf("linked has the stop %v, want that of the link", stop)
	}
}

// TestGitWorksInACopyOfThePassClone: in a copy of the clone of either pass, git finds no file
// changed without a read of its bytes, as in the clone, and diffs against the base commit.
func TestGitWorksInACopyOfThePassClone(t *testing.T) {
	for _, second := range []bool{false, true} {
		clones := passClones(t)
		if second {
			// The put-back stops on the link that the step linked has a place behind.
			clones.m.Steps = clones.m.Steps[:2]
		}
		dir := filepath.Join(t.TempDir(), "clone")
		if _, err := clones.Pass(t.Context(), dir, second); err != nil {
			t.Fatal(err)
		}
		status := gitIn(t, dir, "status", "--porcelain")
		to := filepath.Join(t.TempDir(), "copy")
		if err := preparation.CopyTree(t.Context(), dir, to); err != nil {
			t.Fatal(err)
		}
		if got := gitIn(t, to, "diff-files", "--name-only"); got != "" {
			t.Errorf("second %v: git finds changes in the copy:\n%s", second, got)
		}
		if got := gitIn(t, to, "status", "--porcelain"); got != status {
			t.Errorf("second %v: git status is %q in the copy and %q in the clone", second, got, status)
		}
		if got := gitIn(t, to, "diff", "--name-only", clones.base[0]); !strings.Contains(got, "lib/code.txt") {
			t.Errorf("second %v: the diff against the base has %q, want lib/code.txt", second, got)
		}
	}
}
