package preparation

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"
)

// TestAStopHasALineForEachKindOfRun is each stop of the fetch whose line contains "run
// again", with a value for each of its verbs: a run with no code has the line as it is,
// and a run from a run code has the cause alone, with the code being used at its end.
func TestAStopHasALineForEachKindOfRun(t *testing.T) {
	const (
		used = "; the code is used"
		tree = "start the run in a new empty git working tree"
	)
	for _, c := range []struct {
		text        string
		args        []any
		plain, code string
	}{
		{textNotFetched, []any{"p", "h", "c"},
			"add a credential for h that reads p to the run configuration, then run again. The fetch of p through the run's gateway failed: c",
			"The fetch of p from h through the run's gateway failed: c" + used},
		{textNotReached, []any{"p", "h", "c"},
			"check that the run's policy allows h and that h is reachable, then run again. The fetch of p through the run's gateway failed: c",
			"The fetch of p from h through the run's gateway failed: c" + used},
		{textNoBranch, []any{"p", "h", "c"},
			"give p on h a default branch with a commit, then run again. The fetch through the run's gateway failed: c",
			"The fetch of p from h through the run's gateway failed: c" + used},
		{textTreeFailed, []any{"c"},
			"check git on this machine, the working folder's .git, and each repository and .git above it, then run again. git failed: c",
			"A git command in the run's working folder failed: c" + used},
		{textAboveFailed, []any{"c"},
			"check git on this machine, the working folder, and each repository and .git above it, then run again. git failed: c",
			"A git command in the run's working folder failed: c" + used},
		{textGitFailed, []any{"c"},
			"check that git on this machine can read the working folder, then run again. git failed: c",
			"A git command in the run's working folder failed: c" + used},
		{textLocal, []any{"c"},
			"check that this machine can read and write the working folder, then run again. The step failed: c",
			"A file operation of the run on the machine failed: c" + used},
		{textConfigKey, []any{"k", "f"},
			tree + ", or remove k from f, then run again. qory fetches only into a repository whose configuration has only the keys git init writes, since git on this machine would use any other key, such as a filter, a proxy or http.sslVerify",
			"The working folder's repository has k in f, and qory fetches only into a repository whose configuration has only the keys git init writes" + used},
		{textConfigNotFile, []any{"f"},
			tree + ", then run again: the working folder's f is not a regular file, and qory fetches only into a repository whose configuration it can read",
			"The working folder's f is not a regular file, and qory fetches only into a repository whose configuration it can read" + used},
		{textAlternates, []any{"f"},
			tree + ", then run again: the working folder's .git has f, which makes git read objects from outside the working folder",
			"The working folder's .git has f, which makes git read objects from outside the working folder" + used},
		{textGitLink, []any{"l"},
			tree + ", or remove the link l, then run again: git would read and write through that link",
			"The working folder has the link l, and git would read and write through that link" + used},
		{textHardLink, []any{"l"},
			tree + ", or remove the hard link l, then run again: a write to it would change another file",
			"The working folder has the hard link l, and a write to that link would change another file" + used},
		{textGrafts, nil,
			tree + ", then run again: the working folder's .git has info/grafts, which gives commits other parents",
			"The working folder's .git has info/grafts, which gives commits other parents" + used},
		{textCommonDir, nil,
			tree + ", then run again: the working folder's .git has a commondir file, which can point git at another repository",
			"The working folder's .git has a commondir file, which can point git at another repository" + used},
	} {
		err := lineOf(c.text, c.args...)
		for _, form := range []struct {
			at   Target
			want string
		}{
			{Target{}, c.plain},
			{Target{Version: "v"}, c.plain},
			{Target{FromCode: true}, c.code},
		} {
			if got := form.at.stop(err).Error(); got != "qory run: "+form.want {
				t.Errorf("%+v:\n got %q\nwant %q", form.at, got, "qory run: "+form.want)
			}
		}
	}
	if len(fromCodeLines) != 14 {
		t.Errorf("fromCodeLines has %d lines; this test covers 14", len(fromCodeLines))
	}
	// A line with no form for a run from a run code stays, and so does an error of no line.
	for _, err := range []error{lineOf(textNotEmpty), errors.New(textNotEmpty)} {
		if got := (Target{FromCode: true}).stop(err); got != err {
			t.Errorf("%v became %v", err, got)
		}
	}
	if (Target{FromCode: true}).stop(nil) != nil {
		t.Error("no stop became a stop")
	}
}

// TestAFetchFromARunCodeStopsWithTheLineOfAUsedCode is [RunAt] for a run from a run code,
// with no version and with one: a repository the host does not have, git that fails to
// read the folder's repository through the stop of [safeRepository], and a failure on
// the machine. Each line is the cause alone; the same stop of a run from
// no run code keeps its line.
func TestAFetchFromARunCodeStopsWithTheLineOfAUsedCode(t *testing.T) {
	needGit(t)
	base := t.TempDir()
	remote(t, base, "acme/shop", "main", nil)
	first := run(t, filepath.Join(base, "acme", "shop.git"), "rev-parse", "main")
	const (
		noRepository = "add a credential for git.example.com that reads acme/gone to the run configuration, then "
		fetchFailed  = "qory run: The fetch of acme/gone from git.example.com through the run's gateway failed: "
	)
	fetch := func(at Target, list string, dir string) error {
		_, err := fetchListAt(t, dir, list, at)
		return err
	}
	shop := Target{System: "git.example.com", Path: "acme/shop"}
	code := shop
	code.FromCode = true
	code.Reads = []Read{{System: "git.example.com", Path: "acme/gone"}}
	atCommit := code
	atCommit.Version = first
	for name, at := range map[string]Target{"no version": code, "a version": atCommit} {
		// The variable lists no repository: a run from a run code fetches the documents' list.
		err := fetch(at, "", emptyFolder(t))
		if err == nil || !strings.HasPrefix(err.Error(), fetchFailed) || !strings.HasSuffix(err.Error(), "; the code is used") {
			t.Errorf("%s: %v", name, err)
		}
	}
	if err := fetch(shop, "acme/shop,acme/gone", emptyFolder(t)); err == nil || !strings.HasPrefix(err.Error(), "qory run: "+noRepository+"run again. The fetch of acme/gone") {
		t.Errorf("no run code: %v", err)
	}
	common := emptyFolder(t)
	write(t, filepath.Join(common, ".git", "commondir"), t.TempDir()+"\n")
	want := "qory run: The working folder's .git has a commondir file, which can point git at another repository; the code is used"
	if err := fetch(code, "acme/shop", common); err == nil || err.Error() != want {
		t.Errorf("a commondir file: %v", err)
	}
	gone := filepath.Join(t.TempDir(), "gone")
	err := fetch(code, "acme/shop", gone)
	if err == nil || !strings.HasPrefix(err.Error(), "qory run: A file operation of the run on the machine failed: ") || !strings.HasSuffix(err.Error(), "; the code is used") {
		t.Errorf("no working folder: %v", err)
	}
}

// TestASwitchThatFailsHasTheLineOfAUsedCode is a work branch, which only a run from a run
// code has, whose target commit the repository does not have: the check of .qory stops
// with the cause alone.
func TestASwitchThatFailsHasTheLineOfAUsedCode(t *testing.T) {
	dir, b := onBranch(t, "acme/shop")
	head := run(t, dir, "rev-parse", "HEAD")
	b.Ref = "qory/other"
	b.Version = []Repository{{System: "git.example.com", Path: "acme/shop", Commit: head}}
	b.Repositories[0].Commit = strings.Repeat("1", 40)
	_, err := switchTo(dir, b)
	if err == nil || !strings.HasPrefix(err.Error(), "qory run: A git command in the run's working folder failed: ") || !strings.HasSuffix(err.Error(), "; the code is used") {
		t.Errorf("%v", err)
	}
}
