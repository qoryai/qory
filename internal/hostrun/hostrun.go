// Package hostrun runs a command of the member's project or harness as a process on this
// computer, with the member's rights.
//
// The command starts in a new session, so it has no terminal, and in a new process group.
// At its time limit and at the end of the context, the whole group gets SIGTERM, and
// SIGKILL a short time later. When the command ends, what it left running in the group gets
// SIGKILL.
package hostrun

import (
	"cmp"
	"context"
	"errors"
	"io"
	"os/exec"
	"syscall"
	"time"

	"github.com/qoryai/qory/internal/pool/child"
	"github.com/qoryai/qory/internal/procgroup"
)

// grace is how long a stopped command has between SIGTERM and SIGKILL, and how long a
// process that it left behind may keep its output open. A test shortens it.
var grace = 5 * time.Second

// Command is a command to run.
type Command struct {
	// Args are the program and its arguments. A program without a path is found on the PATH
	// of this process, not on the one in Env.
	Args []string
	// Dir is the folder it runs in.
	Dir string
	// Env is its whole environment.
	Env []string
	// Limit is how long it may run.
	Limit time.Duration
	// Log gets its standard output and error, see [NewLog] for one with a bound. Stderr, when
	// set, gets its standard error in place of Log.
	Log, Stderr io.Writer
}

// Result is how a command ended.
type Result struct {
	// ExitCode is the exit status, -1 when a signal ended the command, and Signal the number
	// of that signal, 0 for none.
	ExitCode, Signal int
	// TimedOut is a command stopped at its limit, and Cancelled one stopped, or not started,
	// because the context ended.
	TimedOut, Cancelled bool
	Duration            time.Duration
}

// Status is the exit status as a shell has it: 128 and the number of the signal for a command
// that a signal ended.
func (r Result) Status() int {
	if r.Signal != 0 {
		return 128 + r.Signal
	}
	return r.ExitCode
}

// Run runs c and waits for its end. The error is for a command that did not start, or whose
// log could not be written.
func Run(ctx context.Context, c Command) (Result, error) {
	if ctx.Err() != nil {
		return Result{ExitCode: -1, Cancelled: true}, nil
	}
	limited, cancel := context.WithTimeout(ctx, c.Limit)
	defer cancel()
	cmd := exec.CommandContext(limited, c.Args[0], c.Args[1:]...)
	cmd.Dir = c.Dir
	// A nil Env would be the environment of this process.
	cmd.Env = append([]string{}, c.Env...)
	cmd.Stdout, cmd.Stderr = c.Log, cmp.Or(c.Stderr, c.Log)
	cmd.WaitDelay = grace
	procgroup.SetSession(cmd)
	var res Result
	var deadline time.Time
	terminate := cmd.Cancel
	cmd.Cancel = func() error {
		deadline = time.Now().Add(grace)
		res.Cancelled = ctx.Err() != nil
		res.TimedOut = !res.Cancelled
		return terminate()
	}
	start := time.Now()
	if err := cmd.Start(); err != nil {
		return Result{}, err
	}
	startedErr := started(ctx, cmd.Process.Pid)
	if startedErr != nil {
		procgroup.End(cmd, deadline)
	}
	err := cmd.Wait()
	res.Duration = time.Since(start)
	// With no deadline, SIGKILL goes out at once.
	procgroup.End(cmd, deadline)
	if startedErr != nil {
		return Result{}, startedErr
	}
	res.ExitCode = cmd.ProcessState.ExitCode()
	if ws, ok := cmd.ProcessState.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
		res.Signal = int(ws.Signal())
	}
	var exit *exec.ExitError
	if err == nil || res.TimedOut || res.Cancelled || errors.As(err, &exit) || errors.Is(err, exec.ErrWaitDelay) {
		return res, nil
	}
	return res, err
}

// Group is the process group of a command, for a later process of qory to end it.
type Group struct {
	// ID is the id of the group and of the command's process, and Start the time that this
	// process started, see [child.StartStamp].
	ID    int    `json:"id"`
	Start string `json:"start"`
}

type startedKey struct{}

// WithStarted is a ctx in which [Run] calls f with the process group of each command, right
// after its start. An error of f ends the command and is the error of Run.
func WithStarted(ctx context.Context, f func(Group) error) context.Context {
	return context.WithValue(ctx, startedKey{}, f)
}

func started(ctx context.Context, id int) error {
	f, ok := ctx.Value(startedKey{}).(func(Group) error)
	if !ok {
		return nil
	}
	start, err := child.StartStamp(id)
	if err != nil {
		return err
	}
	return f(Group{ID: id, Start: start})
}

// Runs reports whether the command of g still runs. Another process that got its id since
// has another start.
func (g Group) Runs() bool { return child.CheckLeader(g.ID, g.Start) == nil }

// End ends g if its command still runs: SIGTERM, then SIGKILL.
//
// shortcut: a process that outlives the command stays, because its group then has only an
// id to know it by; replace when such a process disturbs the next job.
func (g Group) End() {
	if !g.Runs() {
		return
	}
	_ = procgroup.Terminate(g.ID)
	procgroup.EndID(g.ID, time.Now().Add(grace))
}
