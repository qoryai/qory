package runtemp_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/qoryai/qory/internal/runtemp"
)

// TestMkdirTempMakesTheFolderInTheCacheFolder makes a folder with HOME and the cache folder
// in a test folder and TMPDIR in another: the folder is in <cache>/qory/tmp, mode 0700, as
// that folder is, and TMPDIR stays empty.
func TestMkdirTempMakesTheFolderInTheCacheFolder(t *testing.T) {
	home, tmp := t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CACHE_HOME", filepath.Join(home, ".cache"))
	t.Setenv("TMPDIR", tmp)
	base, err := os.UserCacheDir()
	if err != nil {
		t.Fatal(err)
	}
	got, err := runtemp.MkdirTemp("qory-inputs-")
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(base, "qory", "tmp")
	if filepath.Dir(got) != dir || !strings.HasPrefix(filepath.Base(got), "qory-inputs-") {
		t.Errorf("the folder is %s, want a qory-inputs- folder in %s", got, dir)
	}
	for _, p := range []string{dir, got} {
		info, err := os.Stat(p)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != 0o700 {
			t.Errorf("%s has mode %v, want 0700", p, info.Mode().Perm())
		}
	}
	if entries, err := os.ReadDir(tmp); err != nil || len(entries) != 0 {
		t.Errorf("TMPDIR has %v, %v, want nothing", entries, err)
	}
}

// TestMkdirTempWithNoCacheFolderFails makes no folder when HOME and XDG_CACHE_HOME are
// empty, so the cache folder has no path: the error starts with its fix.
func TestMkdirTempWithNoCacheFolderFails(t *testing.T) {
	t.Setenv("HOME", "")
	t.Setenv("XDG_CACHE_HOME", "")
	got, err := runtemp.MkdirTemp("qory-inputs-")
	if err == nil || !strings.HasPrefix(err.Error(), "set HOME: ") {
		t.Errorf("got %q, %v, want an error that starts with set HOME", got, err)
	}
}

// TestSweepRemovesOnlyOldFoldersOfQory sweeps a folder with an old and a fresh folder of
// qory, an old folder of another name and an old file with a name of qory: only the old
// folder of qory goes.
func TestSweepRemovesOnlyOldFoldersOfQory(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CACHE_HOME", filepath.Join(home, ".cache"))
	dir, err := runtemp.Dir()
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	old := now.Add(-runtemp.MaxAge - time.Minute)
	entries := map[string]time.Time{"qory-inputs-1": old, "qory-merge-2": now, "other-3": old}
	for name, at := range entries {
		made(t, filepath.Join(dir, name), true, at)
	}
	made(t, filepath.Join(dir, "qory-history-4"), false, old)
	runtemp.Sweep(now)
	for name, want := range map[string]bool{"qory-inputs-1": false, "qory-merge-2": true, "other-3": true, "qory-history-4": true} {
		if _, err := os.Lstat(filepath.Join(dir, name)); (err == nil) != want {
			t.Errorf("%s is there: %v, want %v", name, err == nil, want)
		}
	}
}

// TestMkdirTempRefusesAnotherName makes no folder whose name [runtemp.Sweep] would not
// know.
func TestMkdirTempRefusesAnotherName(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CACHE_HOME", filepath.Join(home, ".cache"))
	if got, err := runtemp.MkdirTemp("other-"); err == nil {
		t.Errorf("made %s, want an error", got)
	}
}

// made makes the folder, or with folder false the file, path, with a file in the folder,
// and sets its time to at.
func made(t *testing.T, path string, folder bool, at time.Time) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if folder {
		if err := os.Mkdir(path, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(path, "f"), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	} else if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, at, at); err != nil {
		t.Fatal(err)
	}
}
