package runtemp

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// TestALiveFolderStaysFresh makes a folder, sets its time back past [MaxAge] and touches
// the live folders: [Sweep] then leaves it. Once the folder is gone, a touch forgets it.
func TestALiveFolderStaysFresh(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CACHE_HOME", filepath.Join(home, ".cache"))
	dir, err := MkdirTemp("qory-inputs-")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	old := now.Add(-MaxAge - time.Hour)
	if err := os.Chtimes(dir, old, old); err != nil {
		t.Fatal(err)
	}
	touchLive(now)
	Sweep(now)
	if _, err := os.Stat(dir); err != nil {
		t.Fatalf("the live folder is gone: %v", err)
	}
	if err := os.RemoveAll(dir); err != nil {
		t.Fatal(err)
	}
	touchLive(now)
	mu.Lock()
	defer mu.Unlock()
	if live[dir] {
		t.Errorf("%s is still live after its removal", dir)
	}
}
