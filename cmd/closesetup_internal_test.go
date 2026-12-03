package cmd

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/qoryai/forager/event"
)

// storeCase is a checkout with a store that the setup filled: a record under .reports, the
// store's .gitignore, and a work item beside the store, which stays.
func storeCase(t *testing.T) (root, planted string) {
	t.Helper()
	root = t.TempDir()
	planted = filepath.Join(root, ".qory", "artifacts", ".reports", "runs", "run-1.json")
	writeTestFile(t, planted, `{"passed": true}`)
	writeTestFile(t, filepath.Join(root, ".qory", "artifacts", ".gitignore"), "*\n")
	writeTestFile(t, filepath.Join(root, ".qory", "work-item.json"), "{}")
	return root, planted
}

// writeTestFile writes content to path, with the folders on the way.
func writeTestFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// wantEmptyStore checks that the store of the checkout at root is an empty folder.
func wantEmptyStore(t *testing.T, root string) {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join(root, ".qory", "artifacts"))
	if err != nil {
		t.Fatalf("the store: %v", err)
	}
	if len(entries) != 0 {
		t.Errorf("the store has %d entries after the call, want none", len(entries))
	}
}

// wantPresent checks that path is there.
func wantPresent(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Lstat(path); err != nil {
		t.Errorf("%s: %v, want it kept", path, err)
	}
}

// TestClosingTheSetupRemovesTheContainerThenEmptiesTheStore is a before_session run: the
// setup container is removed through removeSetup, once, while the file that the setup
// planted under .qory/artifacts is still there, and after the call the file is gone, the
// store is an empty folder, and the work item beside it stays.
func TestClosingTheSetupRemovesTheContainerThenEmptiesTheStore(t *testing.T) {
	root, planted := storeCase(t)
	var steps []*hookStep
	removed := 0
	run := hookFakeRun{steps: &steps, removed: &removed, remove: func(context.Context) error {
		if _, err := os.Lstat(planted); err != nil {
			t.Errorf("the store was emptied before the setup container's removal: %v", err)
		}
		return nil
	}}
	remove := func() error { return removeSetup(context.Background(), run) }
	if err := closeSetup(true, remove, root); err != nil {
		t.Fatalf("closeSetup: %v", err)
	}
	if removed != 1 {
		t.Errorf("RemoveSetup was called %d times, want 1", removed)
	}
	if _, err := os.Lstat(planted); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the planted file after the call: %v, want it gone", err)
	}
	wantEmptyStore(t, root)
	wantPresent(t, filepath.Join(root, ".qory", "work-item.json"))
}

// TestClosingTheSetupOfAnotherWorkflowDoesNothing is a run whose workflow does not declare
// before_session: no removal, and the store keeps its files.
func TestClosingTheSetupOfAnotherWorkflowDoesNothing(t *testing.T) {
	root, planted := storeCase(t)
	called := false
	if err := closeSetup(false, func() error { called = true; return nil }, root); err != nil {
		t.Fatalf("closeSetup: %v", err)
	}
	if called {
		t.Error("the setup container was removed")
	}
	wantPresent(t, planted)
}

// TestClosingTheSetupStopsWhenTheContainerStays is a before_session run whose RemoveSetup
// fails: the error of removeSetup comes back unchanged, read_needs_setup_removed, and the
// store keeps its files.
func TestClosingTheSetupStopsWhenTheContainerStays(t *testing.T) {
	root, planted := storeCase(t)
	var steps []*hookStep
	removed := 0
	run := hookFakeRun{steps: &steps, removed: &removed, remove: func(context.Context) error {
		return errors.New("the removal failed")
	}}
	err := closeSetup(true, func() error { return removeSetup(context.Background(), run) }, root)
	var stop *reasonError
	if !errors.As(err, &stop) || stop.code != event.ReasonReadNeedsSetupRemoved {
		t.Fatalf("closeSetup returned %v, want the stop read_needs_setup_removed", err)
	}
	if !strings.Contains(err.Error(), "the removal failed") {
		t.Errorf("the line %q lacks the removal's error", err)
	}
	wantPresent(t, planted)
}

// TestEmptyingACheckoutWithNoStoreMakesNone is a checkout with no .qory, and one with .qory
// and no store: nothing to empty, and no folder is made.
func TestEmptyingACheckoutWithNoStoreMakesNone(t *testing.T) {
	for name, made := range map[string]string{"no .qory": "", "no store": ".qory"} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			if made != "" {
				if err := os.Mkdir(filepath.Join(root, made), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			if err := emptyArtifactStore(root); err != nil {
				t.Fatalf("emptyArtifactStore: %v", err)
			}
			if _, err := os.Lstat(filepath.Join(root, ".qory", "artifacts")); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("the store after the call: %v, want none", err)
			}
		})
	}
}

// TestEmptyingTheStoreRemovesALinkInIt is a store with a link to a folder outside the
// checkout, a relative link to a file of the checkout, and a relative link to a folder of
// the checkout with a file in it: the links are gone, and what they point to stays.
func TestEmptyingTheStoreRemovesALinkInIt(t *testing.T) {
	root, _ := storeCase(t)
	outside := t.TempDir()
	kept := filepath.Join(outside, "kept.txt")
	writeTestFile(t, kept, "outside")
	source := filepath.Join(root, "main.txt")
	writeTestFile(t, source, "source")
	folder := filepath.Join(root, "src", "lib.txt")
	writeTestFile(t, folder, "library")
	store := filepath.Join(root, ".qory", "artifacts")
	for link, target := range map[string]string{
		"out": outside,
		"in":  filepath.Join("..", "..", "main.txt"),
		"src": filepath.Join("..", "..", "src"),
	} {
		if err := os.Symlink(target, filepath.Join(store, link)); err != nil {
			t.Fatal(err)
		}
	}
	if err := emptyArtifactStore(root); err != nil {
		t.Fatalf("emptyArtifactStore: %v", err)
	}
	wantEmptyStore(t, root)
	wantPresent(t, kept)
	wantPresent(t, source)
	wantPresent(t, folder)
}

// wantFirstLine checks that err is a stop whose first line is first, which qory run prints
// after "qory run: " in at most 100 characters, and returns the line after it.
func wantFirstLine(t *testing.T, err error, first string) string {
	t.Helper()
	var line *runLineError
	if !errors.As(err, &line) {
		t.Fatalf("emptyArtifactStore returned %v, want a stop", err)
	}
	got, rest, _ := strings.Cut(err.Error(), "\n")
	if got != first {
		t.Errorf("the first line %q, want %q", got, first)
	}
	if n := len([]rune("qory run: " + got)); n > 100 {
		t.Errorf("the first line has %d characters with qory run's prefix, want at most 100", n)
	}
	return rest
}

// wantStoreStop checks that err is the stop of [storeStop] with fix, whose second line
// starts with action, so the test shows which step failed.
func wantStoreStop(t *testing.T, err error, fix, action, root string) {
	t.Helper()
	rest := wantFirstLine(t, err, fix)
	if want := "  " + action + " failed in the checkout " + root + ": "; !strings.HasPrefix(rest, want) {
		t.Errorf("the second line %q, want it to start with %q", rest, want)
	}
}

// TestEmptyingAMissingCheckoutStops is a checkout folder that is not there: the stop is
// that of the checkout folder.
func TestEmptyingAMissingCheckoutStops(t *testing.T) {
	root := filepath.Join(t.TempDir(), "gone")
	wantStoreStop(t, emptyArtifactStore(root), "Make sure the checkout folder exists and qory's user can read it, then run again.", "Opening it", root)
}

// TestEmptyingAStoreThatQoryCannotChangeStops is a checkout of mode 0600, which opens but
// lets no name in it be checked, a .qory of mode 0, a .qory of mode 0600,
// which opens but cannot be read, a store of mode 0300, and a planted folder of
// mode 0555 with a file in it: each stops with its fix and the step that failed, and the
// planted file stays. Root reads and removes past a mode, so the test skips under root.
func TestEmptyingAStoreThatQoryCannotChangeStops(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads and removes past a mode")
	}
	const access = "Let qory's user open .qory and .qory/artifacts in the checkout, then run again."
	for name, c := range map[string]struct {
		locked      string
		mode        os.FileMode
		fix, action string
	}{
		"a checkout at mode 0600":   {".", 0o600, access, "Checking .qory"},
		".qory at mode 0":           {".qory", 0, access, "Opening .qory"},
		".qory at mode 0600":        {".qory", 0o600, access, "Reading .qory"},
		"a store it cannot read":    {filepath.Join(".qory", "artifacts"), 0o300, access, "Opening .qory/artifacts"},
		"a folder it cannot change": {filepath.Join(".qory", "artifacts", ".reports", "runs"), 0o555, "Make every folder in .qory/artifacts in the checkout writable, then run again.", "Emptying .qory/artifacts"},
	} {
		t.Run(name, func(t *testing.T) {
			root, planted := storeCase(t)
			locked := filepath.Join(root, c.locked)
			if err := os.Chmod(locked, c.mode); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.Chmod(locked, 0o755) })
			wantStoreStop(t, emptyArtifactStore(root), c.fix, c.action, root)
			_ = os.Chmod(locked, 0o755)
			wantPresent(t, planted)
		})
	}
}

// TestEmptyingAStoreThatCannotBeListedStops is a store whose list of entries fails: the
// stop has the fix [textStoreCheck] and the listing as the step that failed, and the
// planted file stays.
func TestEmptyingAStoreThatCannotBeListedStops(t *testing.T) {
	root, planted := storeCase(t)
	list := storeNames
	storeNames = func(*os.File) ([]string, error) { return nil, errors.New("the list failed") }
	t.Cleanup(func() { storeNames = list })
	wantStoreStop(t, emptyArtifactStore(root), "Check .qory/artifacts in the checkout, then run again.", "Listing .qory/artifacts", root)
	wantPresent(t, planted)
}

// TestTheStopOfAPlantedNameIsPrintable is a planted folder of mode 0555 whose name has an
// escape sequence and a newline, with a file in it: the stop has two lines, with neither
// character, so the setup cannot colour the terminal or add a line.
func TestTheStopOfAPlantedNameIsPrintable(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root removes past a mode")
	}
	root, _ := storeCase(t)
	planted := filepath.Join(root, ".qory", "artifacts", "x\x1b[31mRED\nqory run: forged")
	writeTestFile(t, filepath.Join(planted, "file"), "planted")
	if err := os.Chmod(planted, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(planted, 0o755) })
	err := emptyArtifactStore(root)
	wantStoreStop(t, err, "Make every folder in .qory/artifacts in the checkout writable, then run again.", "Emptying .qory/artifacts", root)
	if strings.Contains(err.Error(), "\x1b") || strings.Count(err.Error(), "\n") != 1 {
		t.Errorf("the stop %q has an escape sequence or a third line", err)
	}
	if !strings.Contains(err.Error(), "x?[31mRED?qory run: forged") {
		t.Errorf("the stop %q lacks the planted name as a printable line shows it", err)
	}
}

// TestEmptyingTheStoreRefusesALinkOrAFileOnTheWay is a checkout with a link at .qory and a
// link at .qory/artifacts, each to a folder with files outside the checkout and, relative,
// to a folder in the checkout, which an os.Root alone follows, and a file at .qory and at
// .qory/artifacts: each stops with a line that starts with its fix, names the part, and has
// a first line of at most 100 characters with qory run's prefix, and nothing is removed.
func TestEmptyingTheStoreRefusesALinkOrAFileOnTheWay(t *testing.T) {
	for name, c := range map[string]struct {
		part string
		// link is the link's target relative to the link's folder, "outside" for a folder
		// outside the checkout, and "" for a file in place of a link.
		link string
	}{
		"a link at .qory":                       {".qory", "outside"},
		"a link at .qory to checkout":           {".qory", "elsewhere"},
		"a link at .qory/artifacts":             {".qory/artifacts", "outside"},
		"a link at .qory/artifacts to checkout": {".qory/artifacts", "../elsewhere"},
		"a file at .qory":                       {".qory", ""},
		"a file at .qory/artifacts":             {".qory/artifacts", ""},
	} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			at := filepath.Join(root, filepath.FromSlash(c.part))
			if err := os.MkdirAll(filepath.Dir(at), 0o755); err != nil {
				t.Fatal(err)
			}
			kept := at
			if c.link != "" {
				target, made := c.link, filepath.Join(root, "elsewhere")
				if c.link == "outside" {
					target = t.TempDir()
					made = target
				}
				kept = filepath.Join(made, "artifacts", "plan", "main", "v1", "plan.md")
				if c.part != ".qory" {
					kept = filepath.Join(made, "plan", "main", "v1", "plan.md")
				}
				writeTestFile(t, kept, "plan")
				if err := os.Symlink(target, at); err != nil {
					t.Fatal(err)
				}
			} else {
				writeTestFile(t, at, "a file")
			}
			rest := wantFirstLine(t, emptyArtifactStore(root), "Remove the link or file at "+c.part+" from the change or its setup, then run again.")
			if want := "  .qory and .qory/artifacts in " + root + " must be folders: qory empties .qory/artifacts before the session."; rest != want {
				t.Errorf("the second line %q, want %q", rest, want)
			}
			wantPresent(t, kept)
		})
	}
}

// TestEmptyingTheStoreRefusesALinkThatTakesThePlaceOfQoryAfterItsCheck is a .qory that the
// test moves away after its check, with a relative link in its place to a folder of the
// checkout that has a store with a file: the stop is that of a link at .qory, and the
// folder's file, the moved .qory and its planted file all stay.
func TestEmptyingTheStoreRefusesALinkThatTakesThePlaceOfQoryAfterItsCheck(t *testing.T) {
	root, _ := storeCase(t)
	kept := filepath.Join(root, "elsewhere", "artifacts", "plan", "main", "v1", "plan.md")
	writeTestFile(t, kept, "plan")
	moved := filepath.Join(root, "moved")
	checked := storeChecked
	storeChecked = func(part string) {
		if part != ".qory" {
			return
		}
		if err := os.Rename(filepath.Join(root, ".qory"), moved); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink("elsewhere", filepath.Join(root, ".qory")); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() { storeChecked = checked })
	rest := wantFirstLine(t, emptyArtifactStore(root), "Remove the link or file at .qory from the change or its setup, then run again.")
	if want := "  .qory and .qory/artifacts in " + root + " must be folders: qory empties .qory/artifacts before the session."; rest != want {
		t.Errorf("the second line %q, want %q", rest, want)
	}
	wantPresent(t, kept)
	wantPresent(t, filepath.Join(moved, "artifacts", ".reports", "runs", "run-1.json"))
}
