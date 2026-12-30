package cmd

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/qoryai/qory/internal/checkout"
	"github.com/qoryai/qory/internal/preparation"
	"github.com/qoryai/qory/internal/pushcheck"
	"github.com/qoryai/qory/internal/render"
	"github.com/qoryai/qory/internal/stack"
)

// textNoCheckWriterGuard is the stop of the session that writes the locked checks on a
// runtime with no guard, see [render.CheckWriterGuardOf], with [guardedTitles] and the
// runtime's name.
const textNoCheckWriterGuard = "Use %[1]s for this workflow. Only on %[1]s can qory limit the commands of the session that writes the locked checks; %[2]s has no such limit."

// textCloneRefused is the cause of a push of a lock type whose clone the check refuses, see
// [runPushChecks.lockClone], with the repository and the clone's cause.
const textCloneRefused = "The check of repository %s failed: %s."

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
// guard, the runtime's guard, see [render.CheckWriterGuardOf]; locks, the types of [lockTypes];
// write, the folders of the checkout that the session edits; artifacts, the folders where
// artifact pull may write in the session; in, the run's inputs folder, at the same path in the
// wall; workflow, the session's workflow; and requests, the names of the run's change request
// folders other than ".", see [requestFolderNames].
type checkWriter struct {
	guard                             render.Guard
	locks, write, artifacts, requests []string
	in, workflow                      string
}

// checkWriterFoldersOf is the folders of the session of workflow that writes the locked
// checks of the types locks on rt, the runtime named runtime, whose checkout is at root on
// the machine and at [workspaceInWall] for a run whose policy names its image by its
// reference, whose inputs folder is in, and whose change request folders other than "." are
// requests, by name. A runtime with no guard, see
// [render.CheckWriterGuardOf], stops the session before it starts, with
// [textNoCheckWriterGuard]: qory cannot limit its commands.
//
// The artifact folders are those of [openArtifactStore] in the session: with readOnly, a
// checkout that the session cannot write, [tempStoreDir] alone; otherwise the checkout's
// .qory/artifacts at each path of the checkout, then [tempStoreDir], where a session that
// has pulled nothing writes its points. The session sees the checkout at [workspaceInWall]
// when the run's policy names its image by its reference, and at root otherwise. A
// checkout path with a *, which a rule reads as any text, gets no rules for its
// .qory/artifacts: there the session's report, points check and escalate are refused, as
// before the session got the checkout's store. The run still starts, and the rules of
// /workspace/.qory/artifacts and [tempStoreDir] stay.
func checkWriterFoldersOf(rt render.Runtime, runtime string, locks []string, root, in, workflow string,
	readOnly bool, requests []string) (*reviewFolders, error) {
	guard, ok := render.CheckWriterGuardOf(rt)
	if !ok {
		return nil, &runLineError{fmt.Errorf(textNoCheckWriterGuard, guardedTitles(render.CheckWriterGuardOf), runtime)}
	}
	write := []string{root}
	if root != workspaceInWall {
		write = append(write, workspaceInWall)
	}
	var artifacts []string
	for _, dir := range write {
		if !readOnly && !strings.Contains(dir, "*") {
			artifacts = append(artifacts, filepath.Join(checkout.QoryDir(dir), artifactsDir))
		}
	}
	artifacts = append(artifacts, tempStoreDir)
	writer := &checkWriter{guard: guard, locks: locks, write: write, artifacts: artifacts, requests: requests, in: in, workflow: workflow}
	return &reviewFolders{writer: writer}, nil
}

// places are the places of the session, with the harness's home at home.
func (w checkWriter) places(home string) render.CheckWriterPlaces {
	return render.CheckWriterPlaces{
		Home: home, Artifacts: w.artifacts, Locks: w.locks, Write: w.write,
		Inputs: w.in, Workflow: w.workflow, ChangeRequests: w.requests,
	}
}

// checkWriterRules is the settings of the session that writes the locked checks, the JSON
// that the guard of f.writer makes of object, the runtime's settings, see
// [render.CheckWriterGuard]: the session runs only its commands, reads and writes the
// artifact folders of f.writer, where artifact pull writes, see [checkWriterFoldersOf], and
// edits the folders of f.writer but no git folder. The error of the guard stops the run.
func checkWriterRules(object map[string]any, shown, home string, f reviewFolders) ([]byte, error) {
	data, err := f.writer.guard.CheckWriter.CheckWriterSettings(object, shown, f.writer.places(home))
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

// sessionClone, startClone and headClone make the clones of [runPushChecks.lockClone].
// Tests replace them.
var (
	sessionClone = preparation.SessionClone
	startClone   = preparation.StartClone
	headClone    = preparation.HeadCloneIn
)

// lockClone is [pushcheck.Checker.Clone]: for a push of a lock type of the session, a
// fresh clone at at of the head of the run's target, the first repository of the work
// branch, in the working folder, see [preparation.SessionClone], and in a member's session
// [preparation.MemberClone], and the target's folder.
// Each further repository is cloned in its folder in the clone: a read target, which no
// push moves, at its start commit, see [preparation.StartClone]; the folder of a listed
// change request that the session writes at its head, see [preparation.HeadCloneIn], and in a
// member's session [preparation.MemberCloneIn]. Both
// first stop on a link on the way to the folder. The push check then reads the session's
// commits from a clone that the agent cannot write, so it refuses a lock that the checks
// script's lock verb would refuse, whoever pushes it. Any other type, a run with no target
// and a read target get no clone: "", nil. A [preparation.Refusal] of a clone is a
// [pushcheck.Refused] with [textCloneRefused], so the push gets the check's line; any other
// error means the check could not run.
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
	top := sessionClone
	if p.byMember {
		top = preparation.MemberClone
	}
	if err := top(ctx, os.Environ(), folder, at, r); err != nil {
		return "", cloneRefused(r, r, err)
	}
	// A folder before those in it.
	further := slices.SortedFunc(slices.Values(l.branch.Repositories[1:]), func(a, b preparation.WorkRepository) int {
		return strings.Compare(a.Dir, b.Dir)
	})
	for _, f := range further {
		clone := startClone
		if f.Listed && !f.ReadOnly {
			clone = headClone
			if p.byMember {
				clone = preparation.MemberCloneIn
			}
		}
		if err := clone(ctx, os.Environ(), l.dir, filepath.Join(l.dir, filepath.FromSlash(f.Dir)), at, f.Dir, f); err != nil {
			return "", cloneRefused(r, f, err)
		}
	}
	return folder, nil
}

// cloneRefused is err, an error of the clone of r in the clone of target, as a
// [pushcheck.Refused] with [textCloneRefused] when it is a [preparation.Refusal], and err
// otherwise. The line names target when the cause is in its commit, see
// [preparation.Refusal.InTop], and r otherwise.
func cloneRefused(target, r preparation.WorkRepository, err error) error {
	if refusal := (*preparation.Refusal)(nil); errors.As(err, &refusal) {
		if refusal.InTop() {
			r = target
		}
		return &pushcheck.Refused{Cause: fmt.Sprintf(textCloneRefused, preparation.ShownPath(r.Path), refusal.Error())}
	}
	return err
}
