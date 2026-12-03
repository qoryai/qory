package cmd

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/qoryai/qory/internal/preparation"
	"github.com/qoryai/qory/internal/render"
	"github.com/qoryai/qory/internal/stack"
)

// textNoCheckWriterGuard is the stop of the session that writes the locked checks on a
// runtime with no [render.CheckWriterGuard], with the runtime's name.
const textNoCheckWriterGuard = "Use Claude Code for this workflow. Only on Claude Code can qory limit the commands of the session that writes the locked checks; %s has no such limit."

// lockTypes is the before_session.artifact of each workflow of workflows whose
// before_session.pushed_by is name, sorted, each once; nil when no workflow names name. A
// session of name writes the locked checks: the versions of those types that it pushes
// select the steps that a later workflow runs before its session.
func lockTypes(workflows map[string]stack.Workflow, name string) []string {
	var types []string
	for _, w := range workflows {
		if b := w.BeforeSession; b != nil && b.PushedBy == name && !slices.Contains(types, b.Artifact) {
			types = append(types, b.Artifact)
		}
	}
	slices.Sort(types)
	return types
}

// checkWriter is what the settings of the session that writes the locked checks need:
// guard, the runtime's [render.CheckWriterGuard]; locks, the types of [lockTypes]; write,
// the folders of the checkout that the session edits; in, the run's inputs folder, at the
// same path in the wall; and workflow, the session's workflow.
type checkWriter struct {
	guard        render.CheckWriterGuard
	locks, write []string
	in, workflow string
}

// checkWriterFoldersOf is the folders of the session of workflow that writes the locked
// checks of the types locks on rt, the runtime named runtime, whose checkout is at root on
// the machine and at [workspaceInWall] for a run whose policy names its image by its
// reference, and whose inputs folder is in. A runtime with no [render.CheckWriterGuard],
// or one that inlines no settings, stops the session before it starts, with
// [textNoCheckWriterGuard]: qory cannot limit its commands.
func checkWriterFoldersOf(rt render.Runtime, runtime string, locks []string, root, in, workflow string) (*reviewFolders, error) {
	guard, ok := render.CheckWriterGuardOf(rt)
	if !ok {
		return nil, &runLineError{fmt.Errorf(textNoCheckWriterGuard, runtime)}
	}
	write := []string{root}
	if root != workspaceInWall {
		write = append(write, workspaceInWall)
	}
	return &reviewFolders{writer: &checkWriter{guard: guard, locks: locks, write: write, in: in, workflow: workflow}}, nil
}

// checkWriterRules is the settings of the session that writes the locked checks, the JSON
// that the guard of f.writer makes of object, the runtime's settings, see
// [render.CheckWriterGuard]: the session runs only its commands, reads and writes
// [tempStoreDir], where artifact pull writes, and edits the folders of f.writer but no git
// folder. The error of the guard stops the run.
func checkWriterRules(object map[string]any, shown, home string, f reviewFolders) ([]byte, error) {
	data, err := f.writer.guard.CheckWriterSettings(object, shown, render.CheckWriterPlaces{
		Home: home, Artifacts: tempStoreDir, Locks: f.writer.locks, Write: f.writer.write,
		Inputs: f.writer.in, Workflow: f.writer.workflow,
	})
	if err != nil {
		return nil, input(err)
	}
	return data, nil
}

// lockSession is the session that the push check of a lock type clones: types, the lock
// types of [lockTypes] of the session's workflow, nil for a session that writes no locked
// checks; branch, the branch of the run's work item; and dir, the working folder.
type lockSession struct {
	types  []string
	branch *preparation.WorkBranch
	dir    string
}

// setLocks sets the session that the next POST follows, see [runPushChecks.lockClone].
func (p *runPushChecks) setLocks(types []string, branch *preparation.WorkBranch, dir string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.locks = lockSession{types: types, branch: branch, dir: dir}
}

// sessionClone and startClone make the clones of [runPushChecks.lockClone]. Tests replace
// them.
var (
	sessionClone = preparation.SessionClone
	startClone   = preparation.StartClone
)

// lockClone is [pushcheck.Checker.Clone]: for a push of a lock type of the session, a
// fresh clone at at of the head of the run's target, the first repository of the work
// branch, in the working folder, see [preparation.SessionClone], and the target's folder.
// Each further repository, a read target that no push moves, is cloned at its start
// commit in its folder in the clone, .qory/repositories/<path>, see
// [preparation.StartClone], as the step clones place it. The push check then reads the
// session's commit from a clone that the agent cannot write, so it refuses a lock that the
// checks script's lock verb would refuse, whoever pushes it. Any other type, a run with no
// target and a read target get no clone: "", nil.
func (p *runPushChecks) lockClone(ctx context.Context, artifactType, at string) (string, error) {
	p.mu.Lock()
	l := p.locks
	p.mu.Unlock()
	if !slices.Contains(l.types, artifactType) || l.branch == nil || len(l.branch.Repositories) == 0 {
		return "", nil
	}
	r := l.branch.Repositories[0]
	if r.ReadOnly {
		return "", nil
	}
	folder := filepath.Join(l.dir, filepath.FromSlash(r.Dir))
	if err := sessionClone(ctx, os.Environ(), folder, at, r); err != nil {
		return "", err
	}
	// A folder before those in it.
	further := slices.SortedFunc(slices.Values(l.branch.Repositories[1:]), func(a, b preparation.WorkRepository) int {
		return strings.Compare(a.Dir, b.Dir)
	})
	for _, f := range further {
		if err := startClone(ctx, os.Environ(), filepath.Join(l.dir, filepath.FromSlash(f.Dir)), at, f.Dir, f); err != nil {
			return "", err
		}
	}
	return folder, nil
}
