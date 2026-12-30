package cmd

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"

	"github.com/qoryai/qory/internal/preparation"
	"github.com/qoryai/qory/internal/runcopy"
	"github.com/qoryai/qory/internal/stepclone"
)

// passInstall is the installation of a pass: what the manifest's installs left in a clone
// and a home folder, which qory copies for each step. No step's container gets the kept
// folders. A nil one is that of a manifest with no install.
type passInstall struct {
	// dir is the kept copy of the clone, and dir with [stepHomeSuffix] that of the home
	// folder: both exist when done is true.
	dir  string
	done bool
	// needed is whether another step, or a second run of this one, may start from the copy.
	needed bool
	// clone is the clone that the installs run in, and before the hashes of the read_only
	// places of each step by its id, as [stepsRun.hashPlaces] found them before the installs.
	clone  *stepclone.PassClone
	before map[string][]string
	// ran is the record of each install, and log what install.log has.
	ran []installRecord
	log []byte
}

// passCloneSuffix and passKeptSuffix are the ends of the names of the clone that each step of
// a pass with an install works in, and of [passInstall.dir], after the pass, in the clones'
// folder: a step id has no dot, so no clone of a step has them.
const (
	passCloneSuffix = ".clone"
	passKeptSuffix  = ".installed"
)

// remove removes the kept folders.
func (k *passInstall) remove() error {
	if k == nil {
		return nil
	}
	return errors.Join(runcopy.RemoveFolder(k.dir), runcopy.RemoveFolder(k.dir+stepHomeSuffix))
}

// copyInstall copies the clone and the home folder of an installation. On an error, it leaves
// neither copy.
func copyInstall(ctx context.Context, clone, home, toClone, toHome string) error {
	err := preparation.CopyTree(ctx, clone, toClone)
	if err == nil {
		err = preparation.CopyTree(ctx, home, toHome)
	}
	if err == nil {
		return nil
	}
	_ = runcopy.RemoveFolder(toClone)
	_ = runcopy.RemoveFolder(toHome)
	err = fmt.Errorf(textStepPrepare, err)
	if errors.Is(err, syscall.ENOSPC) {
		return &stepOutOfDisk{err}
	}
	return err
}

// makeClone makes the clone of step id of pass at dir. With kept, the clone is one that the
// pass's installs can run in, or a copy of the installation, with its home folder at home,
// once kept has one.
func (s stepsRun) makeClone(ctx context.Context, pass, id, dir, home string, kept *passInstall) (*stepclone.Clone, error) {
	switch {
	case kept == nil && pass == passSecond:
		return s.clones.Second(ctx, id, dir)
	case kept == nil:
		return s.clones.First(ctx, id, dir)
	case kept.done:
		if stop := kept.clone.Steps[id].Stop; stop != nil {
			return nil, stop
		}
		if err := copyInstall(ctx, kept.dir, kept.dir+stepHomeSuffix, dir, home); err != nil {
			return nil, err
		}
		return kept.clone.Steps[id].Clone, nil
	}
	clone, err := s.clones.Pass(ctx, dir, pass == passSecond)
	if err != nil {
		return nil, err
	}
	if stop := clone.Steps[id].Stop; stop != nil {
		if err := runcopy.RemoveFolder(dir); err != nil {
			return nil, fmt.Errorf(textStepCopyRemove, pass, stepText(id), err)
		}
		return nil, stop
	}
	kept.clone = clone
	return clone.Steps[id].Clone, nil
}

// install writes install.log to out from kept, once kept has the installation. Before, it
// hashes the read_only places of every step in the new clone of kept, runs the installs in it
// and home, and keeps a copy of both unless an install failed or nothing needs one. failed and
// stopLine are as [stepsRun.runInstalls] returns them.
func (s stepsRun) install(ctx context.Context, pass, home, out string, kept *passInstall) (failed bool, stopLine string, err error) {
	file := filepath.Join(out, "install.log")
	if kept.done {
		if err := os.WriteFile(file, kept.log, 0o600); err != nil {
			return false, "", fmt.Errorf(textStepDisk+"qory could not write the log of a step.\n%w", err)
		}
		return false, "", nil
	}
	kept.before = map[string][]string{}
	for id := range kept.clone.Steps {
		step, _ := s.step(id)
		if kept.before[id], err = s.hashPlaces(kept.clone.Dir, step.ReadOnly); err != nil {
			return false, "", err
		}
	}
	kept.ran, failed, stopLine, err = s.runInstalls(ctx, pass, kept.clone.Clone, home, out)
	if err != nil || failed || stopLine != "" || !kept.needed {
		return failed, stopLine, err
	}
	if kept.log, err = os.ReadFile(file); err != nil {
		return false, "", fmt.Errorf(textStepPrepare, err)
	}
	if err := copyInstall(ctx, kept.clone.Dir, home, kept.dir, kept.dir+stepHomeSuffix); err != nil {
		if pastDeadline(ctx) && errors.Is(err, context.Cause(ctx)) {
			return false, textStepTimeDuring, nil
		}
		return false, "", err
	}
	kept.done = true
	return false, "", nil
}
