// Package runtemp makes the temporary folders of a run that grow with its repositories or
// its installs: the run's inputs, the step clones, and the git folders that qory fetches
// commits into. They go in qory's folder in the user's cache folder, on the disk of the
// user's home, and never in the system's temporary folder, which on some systems is in
// memory and holds only a few GiB.
//
// A run that is killed leaves its folders. [Sweep] removes them once they are older than
// [MaxAge]: a process keeps each folder it made fresh until the folder is gone, so only a
// folder whose process ended gets that old.
package runtemp

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

// prefixes are the patterns that [MkdirTemp] takes: [Sweep] removes only folders whose
// names start with one of them.
var prefixes = []string{"qory-inputs-", "qory-merge-", "qory-merge-file-", "qory-source-", "qory-record-", "qory-history-"}

// MaxAge is how long a folder of [Dir] stays unchanged before [Sweep] removes it. A run
// can last longer, as qory run has no time limit by default, so each process sets the
// time of the folders it made every [touchEvery].
const MaxAge = 24 * time.Hour

// touchEvery is how often a process sets the time of the folders it made.
const touchEvery = time.Hour

var (
	// mu guards live, the folders that this process made and that were there at the
	// last touch.
	mu       sync.Mutex
	live     = map[string]bool{}
	touching sync.Once
)

// Dir is the folder of the temporary folders, <cache>/qory/tmp: ~/Library/Caches/qory/tmp
// on macOS, and $XDG_CACHE_HOME/qory/tmp or ~/.cache/qory/tmp on Linux. A relative cache
// folder is taken from the working directory.
func Dir() (string, error) {
	base, err := os.UserCacheDir()
	if err == nil {
		base, err = filepath.Abs(base)
	}
	if err != nil {
		return "", fmt.Errorf("set HOME: qory keeps the temporary files of a run in the cache folder, and the lookup of that folder failed: %w", err)
	}
	return filepath.Join(base, "qory", "tmp"), nil
}

// MkdirTemp makes a new folder in [Dir], mode 0700, whose name starts with pattern, one of
// [prefixes], as [os.MkdirTemp] does, and returns its path. It makes [Dir] first, mode
// 0700, when it does not exist. The process keeps the folder fresh for [Sweep] until the
// caller removes it.
func MkdirTemp(pattern string) (string, error) {
	if !slices.Contains(prefixes, pattern) {
		return "", fmt.Errorf("qory has no temporary folder named %s*", pattern)
	}
	dir, err := Dir()
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return "", err
	}
	made, err := os.MkdirTemp(dir, pattern)
	if err != nil {
		return "", err
	}
	mu.Lock()
	live[made] = true
	mu.Unlock()
	touching.Do(func() {
		go func() {
			for now := range time.Tick(touchEvery) {
				touchLive(now)
			}
		}()
	})
	return made, nil
}

// touchLive sets the time of each folder in live to now, and forgets each one that is
// gone.
func touchLive(now time.Time) {
	mu.Lock()
	defer mu.Unlock()
	for dir := range live {
		if err := os.Chtimes(dir, now, now); errors.Is(err, fs.ErrNotExist) {
			delete(live, dir)
		}
	}
}

// Sweep removes each folder of [Dir] whose name starts with one of [prefixes] and that
// was last changed more than [MaxAge] before now. It leaves every other entry, and skips
// a folder that it cannot read or remove.
func Sweep(now time.Time) {
	dir, err := Dir()
	if err != nil {
		return
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, e := range entries {
		if !e.IsDir() || !slices.ContainsFunc(prefixes, func(p string) bool { return strings.HasPrefix(e.Name(), p) }) {
			continue
		}
		if info, err := e.Info(); err == nil && now.Sub(info.ModTime()) > MaxAge {
			_ = os.RemoveAll(filepath.Join(dir, e.Name()))
		}
	}
}
