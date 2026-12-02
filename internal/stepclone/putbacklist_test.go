package stepclone

import (
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/qoryai/qory/internal/stepmanifest"
)

// TestPutBackListHasTheChangedFilesOfEachRepository lists the change of two repositories.
// The run's repository has the check folder checks/unit: a file in it, a kept file, a
// binary file, a long text file with a NUL byte after its start, a removed file, a file
// that became a link, a .gitattributes, a submodule, a file directly in each folder above,
// and the top .gitmodules are listed, each with its members; the locked file, a file of
// another folder and a file two folders below a folder above are not. The further
// repository, whose check folder is its top folder, has each changed file in a check
// folder and no folder above. The files that the list sets back are the files that the
// put-back copy sets back.
func TestPutBackListHasTheChangedFilesOfEachRepository(t *testing.T) {
	long := strings.Repeat("text\n", 4000) + "\x00"
	sub := strings.Repeat("1", 40)
	web := newHistory(t, files{
		"checks/unit/run.sh": "locked base\n", "checks/unit/a.txt": "a base\n", "checks/unit/keep.txt": "keep base\n",
		"checks/unit/gone.txt": "gone\n", "checks/unit/type.txt": "type\n", "checks/helper.txt": "helper base\n",
		"top.txt": "top base\n", "other/z.txt": "z base\n", "checks/deep/more/q.txt": "q base\n",
	}, files{
		"checks/unit/run.sh": "locked head\n", "checks/unit/a.txt": "a head\n", "checks/unit/keep.txt": "keep head\n",
		"checks/unit/type.txt": "-> a.txt", "checks/helper.txt": "helper head\n",
		"top.txt": "top head\n", "other/z.txt": "z head\n", "checks/deep/more/q.txt": "q head\n",
		"checks/unit/new.bin": "a\x00b", "checks/unit/long.txt": long, "checks/unit/.gitattributes": "* text\n",
		"checks/unit/mod": "@ " + sub, ".gitmodules": "[submodule \"mod\"]\n",
	})
	api := newHistory(t, files{"x.sh": "x base\n", "lib/y.sh": "y base\n"}, files{"x.sh": "x head\n", "lib/y.sh": "y head\n"})
	repos := []Repository{
		{Name: runName, Dir: ".", Commit: web.head, Source: web.source},
		{Name: apiName, Dir: apiDir, Commit: api.head, Source: api.source},
	}
	m := manifest([]stepmanifest.Place{{Path: "checks/unit/run.sh"}},
		[]stepmanifest.Base{{Commit: web.base}, {Repository: apiName, Commit: api.base}},
		[]stepmanifest.Place{{Path: "checks/unit"}, {Repository: apiName, Path: "."}},
		[]stepmanifest.Place{{Path: "checks/unit/keep.txt"}})
	got, err := PutBackList(t.Context(), m, repos)
	if err != nil {
		t.Fatal(err)
	}
	check := func(p, status string) ListedFile {
		return ListedFile{Path: p, Status: status, Check: true, PutBack: true}
	}
	with := func(f ListedFile, set func(*ListedFile)) ListedFile { set(&f); return f }
	want := []ListedRepository{
		{Index: 0, Base: web.base, Commit: web.head, CheckFolders: []string{"checks/unit"}, FoldersAbove: []string{".", "checks"},
			Files: []ListedFile{
				{Path: ".gitmodules", Status: "A", TreeConfig: true},
				{Path: "checks/helper.txt", Status: "M"},
				with(check("checks/unit/.gitattributes", "A"), func(f *ListedFile) { f.TreeConfig = true }),
				check("checks/unit/a.txt", "M"),
				check("checks/unit/gone.txt", "D"),
				with(check("checks/unit/keep.txt", "M"), func(f *ListedFile) { f.PutBack = false }),
				check("checks/unit/long.txt", "A"),
				with(check("checks/unit/mod", "A"), func(f *ListedFile) { f.Binary, f.Unread = true, true }),
				with(check("checks/unit/new.bin", "A"), func(f *ListedFile) { f.Binary = true }),
				with(check("checks/unit/type.txt", "T"), func(f *ListedFile) { f.Unread = true }),
				{Path: "top.txt", Status: "M"},
			}},
		{Index: 1, Base: api.base, Commit: api.head, CheckFolders: []string{"."}, FoldersAbove: []string{},
			Files: []ListedFile{check("lib/y.sh", "M"), check("x.sh", "M")}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("the list is\n%+v\nwant\n%+v", got, want)
	}

	c, err := New(m, repos)
	if err != nil {
		t.Fatal(err)
	}
	plan, err := c.putBackPlan(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range got {
		var listed, set []string
		for _, f := range r.Files {
			if f.PutBack {
				listed = append(listed, f.Path)
			}
		}
		for _, ch := range plan[r.Index] {
			set = append(set, ch.path)
		}
		slices.Sort(set)
		if !slices.Equal(listed, set) {
			t.Errorf("repository %d: the list sets back %q, and the put-back copy %q", r.Index, listed, set)
		}
	}
}

// TestPutBackListOfAManifestWithNoPutBackIsEmpty: a manifest with no put_back has no
// repository, and the list is not nil, so that it is written as an empty array.
func TestPutBackListOfAManifestWithNoPutBackIsEmpty(t *testing.T) {
	web := newHistory(t, files{"a.txt": "a\n"}, files{"a.txt": "b\n"})
	m := manifest(nil, nil, nil, nil)
	m.PutBack = nil
	got, err := PutBackList(t.Context(), m, []Repository{{Name: runName, Dir: ".", Commit: web.head, Source: web.source}})
	if err != nil || got == nil || len(got) != 0 {
		t.Errorf("the list is %#v (%v), want an empty list", got, err)
	}
}

// TestPutBackListStopsWhenACommitCannotBeRead: a base commit that the private source does
// not have is an error whose first line is the fix, and no list.
func TestPutBackListStopsWhenACommitCannotBeRead(t *testing.T) {
	web := newHistory(t, files{"checks/a.txt": "a\n"}, files{"checks/a.txt": "b\n"})
	m := manifest(nil, []stepmanifest.Base{{Commit: strings.Repeat("9", 40)}}, []stepmanifest.Place{{Path: "checks"}}, nil)
	got, err := PutBackList(t.Context(), m, []Repository{{Name: runName, Dir: ".", Commit: web.head, Source: web.source}})
	if err == nil || got != nil || !strings.HasPrefix(err.Error(), "Make the private git source of the repository again: its diff failed.\n") {
		t.Errorf("the list is %v with the error %v, want the stop for the diff", got, err)
	}
}

// TestCheckFoldersListsTheFoldersAbove: the folders above are the top folder and each
// folder on the way to a check folder, without the check folders.
func TestCheckFoldersListsTheFoldersAbove(t *testing.T) {
	for _, c := range []struct {
		folders, checks, above []string
	}{
		{nil, []string{}, []string{"."}},
		{[]string{"tests/export"}, []string{"tests/export"}, []string{".", "tests"}},
		{[]string{"tests/export", "tests", "tests"}, []string{"tests", "tests/export"}, []string{"."}},
		{[]string{"."}, []string{"."}, []string{}},
		{[]string{"a/b/c", "d"}, []string{"a/b/c", "d"}, []string{".", "a", "a/b"}},
	} {
		checks, above := checkFolders(c.folders)
		if !reflect.DeepEqual(checks, c.checks) || !reflect.DeepEqual(above, c.above) {
			t.Errorf("checkFolders(%q) is %q and %q, want %q and %q", c.folders, checks, above, c.checks, c.above)
		}
	}
}

// TestPutBackListReadsEachPathAsGitHasIt lists a change whose paths have a line break, a
// quote, a leading dash and a character outside ASCII: each path is in the list as the
// commit has it. A .GitAttributes in another case of letters is a tree configuration file,
// and a .gitmodules below the top folder is none. A renamed file is a removed file and an
// added one. A read_only place that is a folder leaves out each file below it.
func TestPutBackListReadsEachPathAsGitHasIt(t *testing.T) {
	web := newHistory(t, files{
		"checks/old-name.txt": "the same text of a renamed file\n", "checks/locked/a.sh": "a base\n", "checks/locked/deep/b.sh": "b base\n",
		"checks/plain.txt": "plain base\n",
	}, files{
		"checks/new-name.txt": "the same text of a renamed file\n", "checks/locked/a.sh": "a head\n", "checks/locked/deep/b.sh": "b head\n",
		"checks/plain.txt": "plain head\n", "checks/line\nbreak.txt": "x\n", "checks/a \"quote\".txt": "x\n", "checks/-dash.txt": "x\n",
		"checks/grüße.txt": "x\n", "checks/.GitAttributes": "* text\n", "checks/sub/.gitmodules": "x\n",
	})
	repos := []Repository{{Name: runName, Dir: ".", Commit: web.head, Source: web.source}}
	m := manifest([]stepmanifest.Place{{Path: "checks/locked"}}, []stepmanifest.Base{{Commit: web.base}},
		[]stepmanifest.Place{{Path: "checks"}}, nil)
	got, err := PutBackList(t.Context(), m, repos)
	if err != nil || len(got) != 1 {
		t.Fatalf("the list is %+v (%v), want one repository", got, err)
	}
	type row struct {
		status     string
		treeConfig bool
	}
	want := map[string]row{
		"checks/-dash.txt": {"A", false}, "checks/.GitAttributes": {"A", true}, "checks/a \"quote\".txt": {"A", false},
		"checks/grüße.txt": {"A", false}, "checks/line\nbreak.txt": {"A", false}, "checks/new-name.txt": {"A", false},
		"checks/old-name.txt": {"D", false}, "checks/plain.txt": {"M", false}, "checks/sub/.gitmodules": {"A", false},
	}
	for _, f := range got[0].Files {
		w, ok := want[f.Path]
		if !ok || f.Status != w.status || f.TreeConfig != w.treeConfig || !f.Check || !f.PutBack || f.Binary || f.Unread {
			t.Errorf("the list has %+v, want it %v with the status %s and tree_config %v", f, ok, w.status, w.treeConfig)
		}
		delete(want, f.Path)
	}
	if len(want) != 0 {
		t.Errorf("the list lacks %v", want)
	}
}

// TestRawChangesRefusesAnUnknownList: the list of git diff --raw is read by its NUL
// bytes, and a list with a path and no line before it, a line with too few fields, a line
// with no colon or a status that --no-renames does not give is an error.
func TestRawChangesRefusesAnUnknownList(t *testing.T) {
	id := strings.Repeat("a", 40)
	line := ":100644 100644 " + id + " " + id + " "
	got, err := rawChanges([]byte(line + "M\x00a\nb.txt\x00" + ":000000 120000 " + id + " " + id + " A\x00-l\x00"))
	want := []rawChange{{status: "M", mode: "100644", id: id, path: "a\nb.txt"}, {status: "A", mode: "120000", id: id, path: "-l"}}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("the changes are %+v (%v), want %+v", got, err, want)
	}
	if got, err := rawChanges(nil); err != nil || got != nil {
		t.Errorf("an empty list is %+v (%v), want none", got, err)
	}
	for name, out := range map[string]string{
		"an odd number of fields": line + "M\x00a.txt\x00b.txt\x00",
		"a line with four fields": ":100644 100644 " + id + " M\x00a.txt\x00",
		"a line with no colon":    "100644 100644 " + id + " " + id + " M\x00a.txt\x00",
		"a rename":                line + "R100\x00a.txt\x00",
	} {
		if got, err := rawChanges([]byte(out)); err == nil || got != nil ||
			!strings.HasPrefix(err.Error(), "Report a qory bug at github.com/qoryai/qory/issues: git diff gave an unknown list.\n") {
			t.Errorf("%s: the changes are %+v with the error %v, want the stop for an unknown list", name, got, err)
		}
	}
}
