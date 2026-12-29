//go:build unix

package worktree

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"syscall"
	"testing"
	"time"
)

// putFile writes name with content below dir, with its folders.
func putFile(t *testing.T, dir, name, content string) {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := errors.Join(os.MkdirAll(filepath.Dir(path), 0o700), os.WriteFile(path, []byte(content), 0o600)); err != nil {
		t.Fatal(err)
	}
}

// TestACopyIntoEndsWithItsContext: a cancel during a folder ends the copy before its next file.
func TestACopyIntoEndsWithItsContext(t *testing.T) {
	from, to := t.TempDir(), t.TempDir()
	for _, name := range []string{"deps/a", "deps/b", "deps/c"} {
		putFile(t, from, name, name)
	}
	ctx, cancel := context.WithCancel(t.Context())
	_, err := CopyInto(ctx, to, []string{from}, []Path{{From: "deps", To: "deps"}}, func(text string) string {
		cancel()
		return text
	})
	entries, readErr := os.ReadDir(filepath.Join(to, "deps"))
	if !errors.Is(err, context.Canceled) || readErr != nil || len(entries) != 1 {
		t.Errorf("%v with the files %v, %v, want the cancel after the first", err, entries, readErr)
	}
}

// TestACopyIntoWritesNothingOutside has a link in the folder to on the way to a path: one of
// the commit, and one that a path of before brought.
func TestACopyIntoWritesNothingOutside(t *testing.T) {
	from, to, away := t.TempDir(), t.TempDir(), t.TempDir()
	putFile(t, from, "config/local.json", "{}")
	putFile(t, from, "b", "b")
	putFile(t, from, "a/file", "a")
	for _, link := range []string{filepath.Join(to, "config"), filepath.Join(from, "a", "l")} {
		if err := os.Symlink(away, link); err != nil {
			t.Fatal(err)
		}
	}
	paths := []Path{{From: "config/local.json", To: "config/local.json"}, {From: "a", To: "a"}, {From: "b", To: "a/l/x"}, {From: "b", To: "a/l/new/x"}}
	did, err := CopyInto(t.Context(), to, []string{from}, paths, nil)
	if err != nil || !slices.Equal(did.Copied, paths[1:2]) || !slices.Equal(did.Outside, append(paths[:1:1], paths[2:]...)) || did.Missing != nil {
		t.Errorf("got %+v, %v", did, err)
	}
	if entries, err := os.ReadDir(away); err != nil || len(entries) != 0 {
		t.Errorf("the folder outside has %v, %v", entries, err)
	}
}

// TestACopyIntoLeavesPipesOut: a pipe that no program writes to does not stop the copy.
func TestACopyIntoLeavesPipesOut(t *testing.T) {
	from, to := t.TempDir(), t.TempDir()
	putFile(t, from, "deps/file", "file")
	for _, name := range []string{"pipe", "deps/pipe"} {
		if err := syscall.Mkfifo(filepath.Join(from, name), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	paths := []Path{{From: "pipe", To: "pipe"}, {From: "deps", To: "deps"}}
	ended := make(chan struct{})
	go func() {
		defer close(ended)
		if did, err := CopyInto(t.Context(), to, []string{from}, paths, nil); err != nil || !slices.Equal(did.Copied, paths[1:]) {
			t.Errorf("got %+v, %v", did, err)
		}
		// One that took the place of a file since.
		root, err := os.OpenRoot(to)
		if err == nil {
			err = errors.Join(copier{ctx: t.Context()}.copyFile(filepath.Join(from, "pipe"), root, "late"), root.Close())
		}
		if err != nil {
			t.Error(err)
		}
	}()
	select {
	case <-ended:
	case <-time.After(20 * time.Second):
		t.Fatal("the copy does not end")
	}
	for dir, want := range map[string]string{to: "deps", filepath.Join(to, "deps"): "file"} {
		if entries, err := os.ReadDir(dir); err != nil || len(entries) != 1 || entries[0].Name() != want {
			t.Errorf("%s has %v, %v, want %s", dir, entries, err, want)
		}
	}
}

// TestACopyIntoFollowsALinkInside copies a file under a link of the folder to that leads to a
// folder of it, and a folder whose path ends in a slash, with its mode.
func TestACopyIntoFollowsALinkInside(t *testing.T) {
	from, to := t.TempDir(), t.TempDir()
	putFile(t, from, "config/local.json", "{}")
	putFile(t, to, "real/file", "file")
	if err := os.Symlink("real", filepath.Join(to, "config")); err != nil {
		t.Fatal(err)
	}
	putFile(t, from, "deps/file", "file")
	paths := []Path{{From: "config/local.json", To: "config/local.json"}, {From: "deps/", To: "deps/"}}
	if did, err := CopyInto(t.Context(), to, []string{from}, paths, nil); err != nil || !slices.Equal(did.Copied, paths) {
		t.Errorf("got %+v, %v", did, err)
	}
	for _, name := range []string{"real/local.json", "deps/file"} {
		if _, err := os.Lstat(filepath.Join(to, name)); err != nil {
			t.Error(err)
		}
	}
	if info, err := os.Stat(filepath.Join(to, "deps")); err != nil || info.Mode().Perm() != 0o700 {
		t.Errorf("deps is %v, %v", info, err)
	}
}

// TestAnEntryUnderALinkToNoFolder has entries under two links that lead to each other, under one
// that leads to nothing, and under one that leads to a file: CopyInto has them in Outside and copies the next one, and Add stops.
func TestAnEntryUnderALinkToNoFolder(t *testing.T) {
	hermetic(t)
	main := repository(t, "feature")
	putFile(t, main, "file", "file")
	a, err := Add(main, "feature", Options{Offline: true})
	if err != nil {
		t.Fatal(err)
	}
	for name, target := range map[string]string{"one": "two", "two": "one", "nowhere": "none", "plain": ".git"} {
		if err := os.Symlink(target, filepath.Join(a.Path, name)); err != nil {
			t.Fatal(err)
		}
	}
	paths := []Path{{"file", "one/file"}, {"file", "one/new/file"}, {"file", "nowhere/file"}, {"file", "plain/file"}, {"file", "file"}}
	did, err := CopyInto(t.Context(), a.Path, []string{main}, paths, nil)
	if err != nil || !slices.Equal(did.Outside, paths[:4]) || !slices.Equal(did.Copied, paths[4:]) {
		t.Errorf("got %+v, %v", did, err)
	}
	for _, p := range paths[:4] {
		for _, o := range []Options{{Offline: true, Link: []Path{p}}, {Offline: true, Copy: []Path{p}}} {
			if a, err := Add(main, "feature", o); err == nil {
				t.Errorf("%s: got %+v, want an error", p.To, a)
			}
		}
	}
}

// TestAddCopiesNoPipe links a pipe, and copies a folder that has one: the copy has the file, with
// the time of the copy. A pipe alone in worktree.copy is an error.
func TestAddCopiesNoPipe(t *testing.T) {
	hermetic(t)
	main := repository(t, "feature", "other")
	putFile(t, main, "deps/file", "file")
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(filepath.Join(main, "deps", "file"), old, old); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"pipe", "deps/pipe"} {
		if err := syscall.Mkfifo(filepath.Join(main, name), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	pipe, deps := []Path{{"pipe", "pipe"}}, []Path{{"deps", "deps"}}
	a, err := Add(main, "feature", Options{Offline: true, Link: pipe, Copy: deps})
	if err != nil || !slices.Equal(a.Linked, pipe) || !slices.Equal(a.Copied, deps) {
		t.Fatalf("got %+v, %v", a, err)
	}
	if entries, err := os.ReadDir(filepath.Join(a.Path, "deps")); err != nil || len(entries) != 1 {
		t.Errorf("deps has %v, %v", entries, err)
	}
	if info, err := os.Stat(filepath.Join(a.Path, "deps", "file")); err != nil || time.Since(info.ModTime()) > time.Hour/2 {
		t.Errorf("deps/file is %v, %v, want the time of the copy", info, err)
	}
	want := "copy " + filepath.Join(main, "pipe") + ": only a file or a folder can be copied"
	if _, err := Add(main, "other", Options{Offline: true, Copy: pipe}); err == nil || err.Error() != want {
		t.Errorf("got %v, want %q", err, want)
	}
}
