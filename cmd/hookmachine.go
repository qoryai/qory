package cmd

import (
	"context"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"time"

	"github.com/qoryai/forager/event"
	"github.com/qoryai/forager/wall"

	"github.com/qoryai/qory/internal/compose"
	"github.com/qoryai/qory/internal/hookrun"
	"github.com/qoryai/qory/internal/runcopy"
	"github.com/qoryai/qory/internal/stack"
)

// hookRestoreLimit is the longest the restore after one hook may take, all its rounds: the
// default limit of a hook, [stack.DefaultHookTimeout], reused. A test sets a shorter one. A
// second stop of qory run ends it sooner.
var hookRestoreLimit = stack.DefaultHookTimeout

// The causes of a restore that ended before it was done: no push follows.
const (
	causeRestoreLimit   = "the restore ran past its limit of %s"
	causeRestoreStopped = "a second stop of qory run ended the restore"
)

// hookRemoveWait is how long the removal of the setup container before a session's hooks may
// take.
const hookRemoveWait = removeSetupLimit

// runHookContainer runs the container of a program hook, [dockerGitContainer]; a test replaces it.
var runHookContainer = dockerGitContainer

// machineHooks runs the hooks of h for qory run: a program in a container of the run opened, see
// [machineHooks.container], and an agent as a session of it, see [machineHooks.agent].
type machineHooks struct {
	h      *sessionHooks
	opened openedRun
}

// read reads the program from git, see [hookrun.Program].
func (m machineHooks) read(ctx context.Context, path, commit, dest string) error {
	return hookrun.Program(ctx, m.h.s.checkout, commit, path, dest)
}

// settle removes the setup container, which can write the checkout.
func (m machineHooks) settle(ctx context.Context) error {
	removeCtx, cancel := context.WithTimeout(ctx, hookRemoveWait)
	defer cancel()
	if err := m.opened.RemoveSetup(removeCtx); err != nil {
		return err
	}
	return agentStopProof(true, m.opened.ContainerKept(), "no hook ran")
}

func (m machineHooks) snapshot(ctx context.Context) (func(context.Context) error, error) {
	snap, err := hookrun.Take(ctx, m.h.s.checkout, m.h.folder)
	if err != nil {
		return nil, err
	}
	return func(ctx context.Context) error { return m.restore(ctx, snap) }, nil
}

// restore restores the checkout from snap after a hook, see [hookrun.Snapshot.Restore], and
// returns the cause of a restore that failed as one line. The restore runs also after a stop,
// so a hook's change never reaches the push, for at most [hookRestoreLimit], and a second stop
// of qory run ends it; a restore that ended before it was done failed.
func (m machineHooks) restore(ctx context.Context, snap *hookrun.Snapshot) error {
	restoreCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), hookRestoreLimit)
	defer cancel()
	if m.h.s.again != nil {
		stop := context.AfterFunc(m.h.s.again, cancel)
		defer stop()
	}
	err := snap.Restore(restoreCtx)
	switch {
	case err == nil:
		return nil
	case m.h.s.again != nil && m.h.s.again.Err() != nil:
		return errors.New(causeRestoreStopped)
	case restoreCtx.Err() != nil:
		return fmt.Errorf(causeRestoreLimit, limitText(hookRestoreLimit))
	}
	return errors.New(causeLine(err))
}

func (m machineHooks) step(name string) (hostStep, error) {
	return m.opened.StartStep(event.StepHost, name)
}

func (m machineHooks) run(ctx context.Context, p hookProgram, limit time.Duration, out io.Writer) hookEnd {
	limited, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	code, err := runHookContainer(limited, m.container(p, out))
	end := hookEnd{code: code, err: err, timedOut: limited.Err() != nil || errors.Is(err, context.DeadlineExceeded)}
	if removeErr := removalError(err); removeErr != nil && (end.timedOut || ctx.Err() != nil) {
		// The container may still write the checkout.
		end.kept = m.keptLine(shownHookName(p.hook.Name), removeErr)
	}
	return end
}

// ended is false: a session of qory run runs its hooks in one call, and keep has nothing to keep.
func (machineHooks) ended(compose.Hook) (hookrun.Record, bool) { return hookrun.Record{}, false }

func (machineHooks) keep(compose.Hook, hookrun.Record) error { return nil }

// container is the container of the program hook p: the run's image, the wall's user and
// limits, no network, no capability and no join of the run's gateway, so the hook reaches no run
// variable, no run API and no forge. The checkout is bound at its path for writing, with its
// .git and its .qory bound read-only over it, and the program read-only at its path. The run's
// read targets are read-only repositories below .qory, in [preparation.Repositories], so the hook
// writes none, and the snapshot and the restore cover the target alone. Nothing below .qory is
// bound by its path. The program runs in the checkout's root with the hook's arguments, and HOME
// at /tmp. An enrich hook also gets the folder of its notes, writable, and the path of
// [hookNotesFile] there in [envHookNotes].
//
// shortcut: the hook runs as the wall's user, and qory restores the checkout as this process's
// user; with another wall user, git clean on this machine may not empty a folder that the hook
// made, the restore fails and the run ends with no push. Replace it when the restore runs in a
// container as the wall's user.
func (m machineHooks) container(p hookProgram, out io.Writer) gitContainer {
	mounts := []wall.Mount{
		{Path: m.h.s.checkout}, {Path: filepath.Join(m.h.s.checkout, ".git"), ReadOnly: true},
		{Path: filepath.Join(m.h.s.checkout, ".qory"), ReadOnly: true},
	}
	env := []string{"HOME=/tmp"}
	if p.notes != "" {
		mounts = append(mounts, wall.Mount{Path: p.notes})
		env = append(env, envHookNotes+"="+filepath.Join(p.notes, hookNotesFile))
	}
	mounts = append(mounts, wall.Mount{Path: p.program, ReadOnly: true})
	gs := runcopy.GitSession{Command: p.program, Args: p.hook.Run[1:], Env: env, Dir: m.h.s.checkout}
	c := gitContainerFor(m.opened, m.h.s.spec, m.h.s.runID, gs, mounts, out)
	c.Name = "qory-hook-" + m.h.s.runID
	return c
}

// keptLine is the line of the hook name whose container's removal failed with removeErr, with
// docker rm's output when there is one.
func (m machineHooks) keptLine(name string, removeErr error) string {
	container := "qory-hook-" + m.h.s.runID
	cause := causeLine(removeErr)
	var rm *removeError
	switch {
	case errors.As(removeErr, &rm) && rm.out != "":
		cause = causeLine(errors.New(rm.out))
	case rm != nil:
		cause = causeLine(rm.err)
	}
	return fmt.Sprintf(textHookKept, name, container, cause)
}

// removalError is the error of the removal of a hook's container in err, the error of
// [runHookContainer] after a stop or a time-out: nil when the removal passed.
func removalError(err error) error {
	joined, ok := err.(interface{ Unwrap() []error })
	if !ok {
		return nil
	}
	for _, e := range joined.Unwrap() {
		if !errors.Is(e, context.Canceled) && !errors.Is(e, context.DeadlineExceeded) {
			return e
		}
	}
	return nil
}
