package cmd

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/qoryai/forager/session"
	"github.com/qoryai/forager/wall"

	"github.com/qoryai/qory/internal/checkout"
	"github.com/qoryai/qory/internal/config"
	"github.com/qoryai/qory/internal/exports"
	"github.com/qoryai/qory/internal/foragerdir"
	"github.com/qoryai/qory/internal/integration"
	"github.com/qoryai/qory/internal/render"
)

// homeLockSuffix is appended to a home's path for its lock file, beside the home, so the
// compose that replaces the home folder leaves the lock alone.
const homeLockSuffix = ".lock"

// The lines of [homeInUse]: the first line is the fix, the second says which run holds the
// home.
const (
	textHomeInUse = "Wait for the run that uses this home to end, or set another --home or harness.home.\n" +
		"%s uses the home %s"
	textHomeLockFailed = "Make the folder of the home writable, or set another --home or harness.home, then run again.\n" +
		"Taking the lock on the home %s failed: %s"
	textHolderUnknown = "Another run"
)

// homeLockText is what a run writes into its home's lock file: its run id, when known, its
// process id and its start time, one per line.
func homeLockText(runID string) string {
	run := ""
	if runID != "" {
		run = "run " + runID + "\n"
	}
	return fmt.Sprintf("%spid %d\nstarted %s\n", run, os.Getpid(), time.Now().UTC().Format(time.RFC3339))
}

// holderOf is the phrase for the run that wrote text into a home's lock file, as
// "run <id>, pid <n>, started <time>"; "Another run" when the text is empty.
func holderOf(text string) string {
	var parts []string
	for _, line := range strings.Split(text, "\n") {
		if line = integration.Printable(strings.TrimSpace(line)); line != "" {
			parts = append(parts, line)
		}
	}
	if len(parts) == 0 {
		return textHolderUnknown
	}
	phrase := strings.Join(parts, ", ")
	return strings.ToUpper(phrase[:1]) + phrase[1:]
}

// homeInUse is the error of a run that finds the home at home held by the run that wrote
// text into its lock file. It is no mistake in the input, so the exit status is 1.
func homeInUse(home, text string) error {
	return fmt.Errorf(textHomeInUse, holderOf(text), exports.Value(home, false))
}

// lockHomeAt is [lockHome] for the home of at. A home inside the checkout, .qory/harness,
// is kept out of git first, so the lock file that creates the qory directory shows as no
// untracked file when the run stops before its compose.
func lockHomeAt(at places, runID string) (*foragerdir.Lock, error) {
	if at.dir != "" {
		if err := render.Exclude(at.root, "/"+checkout.Dir); err != nil {
			return nil, err
		}
	}
	return lockHome(at.home, runID)
}

// lockHome takes the lock on the composed home at home for the run runID, before the
// compose replaces the home, and holds it until Release. A second run of the same home
// stops with [homeInUse] instead of composing over the home the first run reads, and of
// deleting its copy of inputs.json. The lock is a flock on home+".lock", beside the home
// and not in it; the file stays after the run, and the flock, not the file, is the lock.
// A home inside a link is left to the compose, which stops the run there.
func lockHome(home, runID string) (*foragerdir.Lock, error) {
	dir := filepath.Dir(home)
	if info, err := os.Lstat(dir); err == nil && info.Mode()&fs.ModeSymlink != 0 {
		return nil, nil
	}
	path := home + homeLockSuffix
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, fmt.Errorf(textHomeLockFailed, exports.Value(home, false), shownError(err))
	}
	lock, err := foragerdir.LockFileText(path, homeLockText(runID))
	switch {
	case errors.Is(err, foragerdir.ErrLocked):
		return nil, homeInUse(home, foragerdir.LockText(path))
	case err != nil:
		return nil, fmt.Errorf(textHomeLockFailed, exports.Value(home, false), shownError(err))
	}
	return lock, nil
}

// homeRunSuffix is appended to a home's path for the file that contains the id of the walled
// run that holds the home, beside the home's lock file.
const homeRunSuffix = ".run"

// The lines of a run that found the id of an earlier run of its home: what it removed, and
// the fix first when the removal failed, with that run's id in the label to look for.
const (
	textLeftReaped = "removed %d containers and networks that the earlier run %s left"
	textLeftFailed = "remove the containers and networks with the label dev.qory.run=%s: the removal of what that earlier run left failed: %s"
)

// leftRun is the file <home>.run of a home whose lock the run holds. A walled run writes
// its id there once the id is known and removes the file when it ends, so a file that the
// next run of the home finds is of a run that was killed. A nil leftRun, of a run that
// holds no lock, reads and writes nothing.
type leftRun struct {
	path string
	// wrote is true once note wrote this run's id, which forget removes.
	wrote bool
}

// leftRunOf is the leftRun of home for the run that holds lock, nil when lock is nil.
func leftRunOf(lock *foragerdir.Lock, home string) *leftRun {
	if lock == nil {
		return nil
	}
	return &leftRun{path: home + homeRunSuffix}
}

// leftReaper is what removes the containers and networks an earlier run left: the wall
// of this run when it has one that can, else a Docker wall with the command of the wall
// section of r, as [reapWall] uses. It is nil for a run with neither.
func leftReaper(w wall.Wall, r *config.Forager) wall.Reaper {
	if reaper, ok := w.(wall.Reaper); ok {
		return reaper
	}
	if r != nil && r.Wall != nil {
		return &wall.Docker{Command: r.Wall.Command}
	}
	return nil
}

// reap removes the containers and networks of the run whose id the file contains, with
// reaper, and then the file. It prints [textLeftReaped] when it removed any and
// [textLeftFailed] when the removal failed; the run goes on after a failure, as qory run
// resend does. A file that is not a run id alone, or that cannot be read, is removed with
// nothing reaped. The file stays, and nothing is reaped, when reaper is nil, so that a
// later run with a wall reaps, and when the run lock of that id in dir cannot be taken:
// a run with that id is running, in another home, and has the same label.
func (l *leftRun) reap(ctx context.Context, reaper wall.Reaper, dir foragerdir.Dir, report func(string)) {
	if l == nil {
		return
	}
	id := strings.TrimSpace(foragerdir.LockText(l.path))
	if session.CheckRunID(id) != nil {
		os.Remove(l.path)
		return
	}
	if reaper == nil {
		return
	}
	if dir != "" {
		// The lock is held for the removal, so no run with the id starts during it. A
		// directory that takes no lock is one whose runs take none either.
		lock, err := dir.LockRun(id, true)
		if errors.Is(err, foragerdir.ErrLocked) {
			return
		}
		defer lock.Release()
	}
	n, err := reaper.Reap(ctx, id)
	if err != nil {
		report(fmt.Sprintf(textLeftFailed, id, shownError(err)))
	}
	if n > 0 {
		report(fmt.Sprintf(textLeftReaped, n, id))
	}
	os.Remove(l.path)
}

// note writes the id of a walled run into the file, mode 0600, in place of what is there
// and never through a link. An unwalled run starts no container, so it writes nothing,
// and so does a run whose id is not known yet. A file that cannot be written does not
// stop the run: the run then leaves nothing for the next run to reap.
func (l *leftRun) note(runID string, walled bool) {
	if l == nil || runID == "" || !walled {
		return
	}
	os.Remove(l.path)
	f, err := os.OpenFile(l.path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return
	}
	l.wrote = true
	f.WriteString(runID + "\n")
	f.Close()
}

// forget removes the file that note wrote, as the run ends. A file that reap kept stays.
func (l *leftRun) forget() {
	if l != nil && l.wrote {
		os.Remove(l.path)
	}
}
