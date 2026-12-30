package membersession

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/qoryai/qory/internal/foragerdir"
)

const (
	runA = "0191f2a4-3c5e-7b8d-9e0f-1a2b3c4d5e6f"
	runB = "0191f2a4-3c5e-7b8d-9e0f-1a2b3c4d5e70"
)

// folder is a folder to work in, with an empty cache.
func folder(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CACHE_HOME", filepath.Join(home, ".cache"))
	return t.TempDir()
}

func open(t *testing.T, root string) *Folder {
	t.Helper()
	f, err := Open(root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(f.Close)
	return f
}

func item(number int64) WorkItem {
	id := fmt.Sprintf("wi_%d", number)
	return WorkItem{Server: "https://apiary.example", Workspace: "example-org/example", ID: id, Number: number, URL: "https://apiary.example/work-items/" + id}
}

// start takes the work item number with the run id and starts its session in f.
func start(f *Folder, number int64, id string, session int) (*Run, error) {
	w := item(number)
	if err := f.Put(w); err != nil {
		return nil, err
	}
	return f.Start(w, id, session)
}

func write(t *testing.T, root, name, text string) {
	t.Helper()
	p := filepath.Join(root, ".qory", name)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

// tree is the text of each file in .qory by its path.
func tree(t *testing.T, root string) map[string]string {
	t.Helper()
	got := map[string]string{}
	dir := filepath.Join(root, ".qory")
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, _ := filepath.Rel(dir, p)
		b, err := os.ReadFile(p)
		got[filepath.ToSlash(rel)] = string(b)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func wantTree(t *testing.T, root string, want map[string]string) {
	t.Helper()
	got := tree(t, root)
	for name, text := range want {
		if got[name] != text {
			t.Errorf(".qory/%s is %q, want %q", name, got[name], text)
		}
	}
	if len(got) != len(want) {
		t.Errorf(".qory has %v, want %v", got, want)
	}
}

func TestStart(t *testing.T) {
	root := folder(t)
	write(t, root, "artifacts/proposal/a.md", "before")
	write(t, root, "compose.json", "kept")
	f := open(t, root)
	run, err := start(f, 341, runA, 1)
	if err != nil {
		t.Fatal(err)
	}
	if run.ID != runA || run.Session != 1 || run.Step != StepFolder || run.Folder != root || run.WorkItem.Number != 341 || !f.ReadyFor(runA) || f.WorkItems()[0].Run != runA {
		t.Errorf("the run is %+v and the work item %+v", run, f.WorkItems())
	}
	wantTree(t, root, map[string]string{
		"compose.json":                                     "kept",
		"runs/" + runA + "/.gitignore":                     "*\n",
		"runs/before-" + runA + "/.gitignore":              "*\n",
		"runs/before-" + runA + "/artifacts/proposal/a.md": "before",
	})

	cache, _ := os.UserCacheDir()
	err = filepath.WalkDir(filepath.Join(cache, "qory", "member"), func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := d.Info()
		if want := map[bool]fs.FileMode{true: 0o700, false: 0o600}[d.IsDir()]; err == nil && info.Mode().Perm() != want {
			t.Errorf("%s has the mode %v, want %v", p, info.Mode().Perm(), want)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}

// TestAStopAtEachPoint stops a start before each of its changes, as a program that closes,
// and starts again: the end is that of a start that nothing stopped.
func TestAStopAtEachPoint(t *testing.T) {
	stopped := errors.New("stopped")
	t.Cleanup(func() { change = func() error { return nil } })
	for at := 0; ; at++ {
		root := folder(t)
		change = func() error { return nil }
		f := open(t, root)
		if _, err := start(f, 341, runA, 1); err != nil {
			t.Fatal(err)
		}
		write(t, root, "artifacts/a.md", "of A")
		write(t, root, "outbox/b.json", "of A")
		f.Close()

		f = open(t, root)
		n := 0
		change = func() error {
			if n++; n > at {
				return stopped
			}
			return nil
		}
		_, err := start(f, 342, runB, 1)
		f.Close()
		change = func() error { return nil }
		if err != nil && !errors.Is(err, stopped) {
			t.Fatal(err)
		}

		f = open(t, root)
		run, again := start(f, 342, runB, 1)
		if again != nil || run.Step != StepFolder || !f.ReadyFor(runB) || last(f).Number != 342 {
			t.Fatalf("after a stop before change %d: %+v, %v", at, run, again)
		}
		wantTree(t, root, map[string]string{
			"runs/" + runA + "/.gitignore":     "*\n",
			"runs/" + runA + "/artifacts/a.md": "of A",
			"runs/" + runA + "/outbox/b.json":  "of A",
			"runs/" + runB + "/.gitignore":     "*\n",
		})
		f.Close()
		if err == nil {
			if at < 6 {
				t.Errorf("a start has %d changes", at)
			}
			return
		}
	}
}

func TestStartAgain(t *testing.T) {
	root := folder(t)
	f := open(t, root)
	if _, err := start(f, 341, runA, 1); err != nil {
		t.Fatal(err)
	}
	write(t, root, "artifacts/a.md", "work")
	for _, session := range []int{1, 2} {
		f.Close()
		f = open(t, root)
		run, err := start(f, 341, runA, session)
		if err != nil || run.Session != session || run.Step != StepFolder {
			t.Errorf("session %d: %+v, %v", session, run, err)
		}
		wantTree(t, root, map[string]string{"artifacts/a.md": "work", "runs/" + runA + "/.gitignore": "*\n"})
	}
}

// TestTheCheckoutOfARun has what the run knows of the checkout: a new session keeps it, but not
// the read targets after another run had the folder, and the run in another folder has none.
func TestTheCheckoutOfARun(t *testing.T) {
	root := folder(t)
	f := open(t, root)
	want := func(id string, session int, checkout *Checkout, step Step) *Run {
		t.Helper()
		run, err := start(f, 341, id, session)
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(run.Checkout, checkout) || run.Step != step {
			t.Errorf("session %d of %s is at %s with %+v, want %s and %+v", session, id, run.Step, run.Checkout, step, checkout)
		}
		return run
	}
	run := want(runA, 1, nil, StepFolder)
	run.Step, run.Checkout = StepReady, &Checkout{Branch: "qory/a", Merged: true, Reads: true}
	if err := f.Save(*run); err != nil {
		t.Fatal(err)
	}
	want(runA, 1, run.Checkout, StepReady)
	want(runA, 2, run.Checkout, StepFolder)
	want(runB, 1, nil, StepFolder)
	want(runA, 2, &Checkout{Branch: "qory/a", Merged: true}, StepFolder)
	f.Close()
	f = open(t, folder(t))
	want(runA, 2, nil, StepFolder)
}

// TestTheSessionBefore is what a session knows of the one before it on this computer: none that
// was not pushed, and none after a gap. The work after a session starts anew with the next.
func TestTheSessionBefore(t *testing.T) {
	f := open(t, folder(t))
	want := func(session int, before *Previous) *Run {
		t.Helper()
		run, err := start(f, 341, runA, session)
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(run.Previous, before) || run.Done.Pushed != nil || run.Suite.Commit != "c1" && session > 1 {
			t.Errorf("session %d has %+v, want the session %+v before it", session, run, before)
		}
		return run
	}
	run := want(1, nil)
	run.Workflow, run.Began, run.Suite = "build", time.Now().Add(-time.Minute), Suite{Commit: "c1", Path: "s.json"}
	run.Done = Done{Pushed: &Pushed{At: run.Began.Add(time.Minute)}, Stored: []string{"notes"}}
	if err := f.Save(*run); err != nil {
		t.Fatal(err)
	}
	before := &Previous{Session: 1, Workflow: "build", Took: time.Minute}
	want(2, before)
	want(2, before)
	want(3, nil)
	want(5, nil)
}

// TestEndRun ends a run whose work item stays: its clones go, and another program can have it.
func TestEndRun(t *testing.T) {
	f := open(t, folder(t))
	if _, err := start(f, 341, runA, 1); err != nil {
		t.Fatal(err)
	}
	clone := f.RunDir(runA).Path(clones)
	if err := os.MkdirAll(filepath.Join(clone, "acme"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := f.EndRun(f.WorkItems()[0]); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(clone); err == nil {
		t.Error("the clones are there")
	}
	if live := f.WorkItems(); len(live) != 1 || live[0].Number != 341 || live[0].Run != "" {
		t.Errorf("the work items are %+v", live)
	}
	if _, err := start(f, 341, runB, 1); err != nil {
		t.Error(err)
	}
}

// TestThePushOfARun has the state of a push after a stop, in a later session, and in another folder.
func TestThePushOfARun(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	root := folder(t)
	saved := Push{Reported: "b", Merged: "c", Unsent: "{}", Pushed: "h", Pulled: "g", Conflict: "d", Opened: "e", MergeStart: "f", Conflicts: "a\x00b\x00"}
	f := open(t, root)
	run, err := start(f, 1, "run-1", 1)
	if err != nil {
		t.Fatal(err)
	}
	run.Push = saved
	if err := f.Save(*run); err != nil {
		t.Fatal(err)
	}
	f.Close()
	f = open(t, root)
	for _, session := range []int{1, 2} {
		if run, err = start(f, 1, "run-1", session); err != nil || run.Push != saved || run.Session != session {
			t.Errorf("session %d has %+v, %v", session, run, err)
		}
	}
	f.Close()
	f = open(t, folder(t))
	if run, err = start(f, 1, "run-1", 2); err != nil || run.Push != (Push{}) {
		t.Errorf("another folder has %+v, %v", run, err)
	}
}

// TestReturnToAnOlderRun has two work items in one folder, in turn: each finds its drafts.
func TestReturnToAnOlderRun(t *testing.T) {
	root := folder(t)
	f := open(t, root)
	for i, id := range []string{runA, runB, runA, runB} {
		if _, err := start(f, int64(341+i%2), id, 1); err != nil {
			t.Fatal(err)
		}
		if i < 2 {
			write(t, root, "outbox/a.json", id)
		}
		if got := tree(t, root)["outbox/a.json"]; got != id {
			t.Errorf("start %d of %s has the draft of %s", i, id, got)
		}
	}
}

// TestTheClonesOfAWorkItem has two work items in one folder, in turn, and a second run of the first
// one: each finds the clones of its change requests, and nothing of them is lost at a stop.
func TestTheClonesOfAWorkItem(t *testing.T) {
	t.Cleanup(func() { change = func() error { return nil } })
	root := folder(t)
	f := open(t, root)
	before := ""
	for i, id := range []string{runA, runB, runA, "run-c", runB} {
		item := "341"
		if id == runB {
			item = "342"
		}
		for stop := 0; ; stop++ {
			left := stop
			change = func() error {
				if left--; left < 0 {
					return errors.New("stopped")
				}
				return nil
			}
			run, err := start(f, map[string]int64{"341": 341, "342": 342}[item], id, 1)
			if err == nil {
				if run.Foreign {
					t.Errorf("start %d of %s: the clones are not qory's", i, id)
				}
				kept := ""
				if run.Kept != nil {
					kept = strconv.FormatInt(run.Kept.WorkItem, 10)
					if got := tree(t, root)[strings.TrimPrefix(run.Kept.Folder, ".qory/")+"/a/a.txt"]; got != kept {
						t.Errorf("start %d of %s: the folder of the kept clones has those of %q, want %s", i, id, got, kept)
					}
				}
				if want := strings.TrimPrefix(before, item); kept != want {
					t.Errorf("start %d of %s: the kept clones are of %q, want %q", i, id, kept, want)
				}
				before = item
				break
			}
			f.Close()
			f = open(t, root)
		}
		if i < 2 {
			write(t, root, "change-requests/a/a.txt", item)
		}
		if got := tree(t, root)["change-requests/a/a.txt"]; got != item {
			t.Errorf("start %d of %s has the clones of %q", i, id, got)
		}
	}
}

// TestClonesOfTheMember is a folder at the place of the clones that qory did not make.
func TestClonesOfTheMember(t *testing.T) {
	root := folder(t)
	write(t, root, "change-requests/mine.txt", "mine")
	f := open(t, root)
	for i, id := range []string{runA, runB} {
		run, err := start(f, int64(341+i), id, 1)
		if err != nil || !run.Foreign || tree(t, root)["change-requests/mine.txt"] != "mine" {
			t.Errorf("%s: %+v, %v", id, run, err)
		}
	}
}

func TestTwoPrograms(t *testing.T) {
	root := folder(t)
	other := t.TempDir()
	f := open(t, root)
	if _, err := start(f, 341, runA, 1); err != nil {
		t.Fatal(err)
	}
	var inUse *InUseError
	if _, err := Open(root); !errors.As(err, &inUse) || inUse.Folder != root {
		t.Errorf("the same folder: %v", err)
	}
	g := open(t, other)
	if _, err := start(g, 341, runA, 1); !errors.As(err, &inUse) || inUse.Folder != root {
		t.Errorf("the same run: %v", err)
	}
	// The run goes on in the other folder once the first program is closed, and the first
	// folder has no work item then.
	f.Close()
	if run, err := start(g, 341, runA, 1); err != nil || run.Folder != other {
		t.Errorf("the run in the other folder: %+v, %v", run, err)
	}
	if got := open(t, root).WorkItems(); len(got) != 0 {
		t.Errorf("the first folder still has %+v", got)
	}
}

// last is the work item that f took last.
func last(f *Folder) WorkItem {
	all := f.WorkItems()
	return all[len(all)-1]
}

func TestWorkItems(t *testing.T) {
	root := folder(t)
	f := open(t, root)
	want := func(numbers ...int64) {
		t.Helper()
		f.Close()
		f = open(t, root)
		var got []int64
		for _, w := range f.WorkItems() {
			got = append(got, w.Number)
		}
		if !slices.Equal(got, numbers) {
			t.Errorf("the folder has %v, want %v", got, numbers)
		}
	}
	for _, number := range []int64{341, 342, 341} {
		if err := f.Put(item(number)); err != nil {
			t.Fatal(err)
		}
	}
	want(342, 341)
	for _, number := range []int64{341, 341, 342} {
		if err := f.Remove(item(number)); err != nil {
			t.Fatal(err)
		}
	}
	want()
}

// TestALinkOutOfTheFolder has .qory as a link to another folder: nothing there changes.
func TestALinkOutOfTheFolder(t *testing.T) {
	root, outside := folder(t), t.TempDir()
	if err := os.Mkdir(filepath.Join(outside, "artifacts"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, ".qory")); err != nil {
		t.Fatal(err)
	}
	if _, err := start(open(t, root), 341, runA, 1); err == nil {
		t.Error("a link out of the folder was followed")
	}
	if entries, _ := os.ReadDir(outside); len(entries) != 1 {
		t.Errorf("the other folder has %v", entries)
	}
}

// TestAWorkItemOfTwoFolders has a work item with no run that two folders take in turn: the
// folder that took it last has it, also for a program that has the first one open.
func TestAWorkItemOfTwoFolders(t *testing.T) {
	first, second := open(t, folder(t)), open(t, t.TempDir())
	for _, f := range []*Folder{first, second, first} {
		if err := f.Put(item(341)); err != nil {
			t.Fatal(err)
		}
		for _, g := range []*Folder{first, second} {
			if err := g.Reload(); err != nil {
				t.Fatal(err)
			}
			if got := len(g.WorkItems()) == 1; got != (f == g) {
				t.Errorf("%s has the work item: %v", g.Root(), got)
			}
		}
	}
	if run, err := first.State(runA); run.Step != "" || err != nil {
		t.Errorf("a run is here: %+v, %v", run, err)
	}
	if _, err := start(first, 341, runA, 1); err != nil {
		t.Fatal(err)
	}
	if run, err := second.State(runA); run.Session != 1 || err != nil {
		t.Errorf("the run is not here: %+v, %v", run, err)
	}
}

// TestAWorkItemForAnotherFolder has a work item that two folders refuse: each has it until a
// folder takes it, and the one that worked on it before keeps it.
func TestAWorkItemForAnotherFolder(t *testing.T) {
	right, first, second := open(t, folder(t)), open(t, t.TempDir()), open(t, t.TempDir())
	want := func(live, refused int) {
		t.Helper()
		for _, f := range []*Folder{right, first, second} {
			if err := f.Reload(); err != nil {
				t.Fatal(err)
			}
		}
		if n := len(right.WorkItems()); n != live {
			t.Errorf("the right folder has %d work items, want %d", n, live)
		}
		for _, f := range []*Folder{first, second} {
			if len(f.WorkItems()) != 0 || len(f.Elsewhere()) != refused {
				t.Errorf("%s has %v and refused %v, want %d refused", f.Root(), f.WorkItems(), f.Elsewhere(), refused)
			}
		}
	}
	if err := right.Put(item(341)); err != nil {
		t.Fatal(err)
	}
	for _, f := range []*Folder{first, second, first} {
		if err := f.Refuse(item(341)); err != nil {
			t.Fatal(err)
		}
	}
	want(1, 1)
	liveIn := func(want string) {
		t.Helper()
		if got, err := first.LiveIn(item(341)); got != want || err != nil {
			t.Errorf("another folder has it: %q, %v, want %q", got, err, want)
		}
	}
	liveIn(right.Root())
	if err := right.Put(item(341)); err != nil {
		t.Fatal(err)
	}
	want(1, 0)
	liveIn(right.Root())
	if got, err := right.LiveIn(item(341)); got != "" || err != nil {
		t.Errorf("a folder besides the right one has it: %q, %v", got, err)
	}
	if err := right.Remove(item(341)); err != nil {
		t.Fatal(err)
	}
	liveIn("")
}

// TestLinksInTheFolder has links of an agent in .qory that lead to folders of the checkout
// which the agent may not write: nothing is written or moved there.
func TestLinksInTheFolder(t *testing.T) {
	for name, link := range map[string]struct{ at, to string }{
		"the runs":        {".qory/runs", "../.git"},
		"the run":         {".qory/runs/" + runA, "../../.git"},
		"the older run":   {".qory/runs/before-" + runA, "../../.git"},
		"the folder":      {".qory", ".git"},
		"the ignore file": {".qory/runs/" + runA + "/.gitignore", "../../../.git/config"},
	} {
		t.Run(name, func(t *testing.T) {
			root := folder(t)
			if err := os.RemoveAll(filepath.Join(root, ".qory")); err != nil {
				t.Fatal(err)
			}
			git := filepath.Join(root, ".git")
			if err := os.Mkdir(git, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(git, "config"), []byte("kept"), 0o644); err != nil {
				t.Fatal(err)
			}
			at := filepath.Join(root, link.at)
			if err := os.MkdirAll(filepath.Dir(at), 0o755); err != nil {
				t.Fatal(err)
			}
			if link.at != ".qory" {
				write(t, root, "artifacts/a.md", "draft")
			}
			if err := os.Symlink(link.to, at); err != nil {
				t.Fatal(err)
			}
			_, err := start(open(t, root), 341, runA, 1)
			if (err == nil) != (name == "the ignore file") {
				t.Errorf("got %v", err)
			}
			entries, _ := os.ReadDir(git)
			if b, _ := os.ReadFile(filepath.Join(git, "config")); len(entries) != 1 || string(b) != "kept" {
				t.Errorf(".git has %v, and its config is %q", entries, b)
			}
		})
	}
}

// TestLiveRun has two folders, and a run that goes from one to the other.
func TestLiveRun(t *testing.T) {
	first, second := folder(t), folder(t)
	want := func(root string, dir foragerdir.Dir, home string) {
		t.Helper()
		if gotDir, gotHome, err := LiveRun(root); err != nil || gotDir != dir || gotHome != home {
			t.Errorf("LiveRun is %q, %q, %v, want %q, %q", gotDir, gotHome, err, dir, home)
		}
	}
	take := func(f *Folder, run, home string) {
		t.Helper()
		if _, err := start(f, 341, run, 1); err != nil {
			t.Fatal(err)
		}
		want(f.Root(), "", "")
		if err := f.RecordHome(home); err != nil {
			t.Fatal(err)
		}
	}
	want(first, "", "")
	f := open(t, first)
	take(f, runA, "/home/a")
	want(first, f.RunDir(runA), "/home/a")
	want(second, "", "")

	// A program that was killed: the file stays, the locks do not.
	f.Close()
	want(first, "", "")
	g := open(t, second)
	take(g, runA, "/home/b")
	want(second, g.RunDir(runA), "/home/b")
	want(first, "", "")
	if err := g.ForgetHome(); err != nil {
		t.Fatal(err)
	}
	want(second, "", "")
}
