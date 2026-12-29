//go:build unix

// Package procgroup has a command start in a new process group and ends the whole group:
// SIGTERM, then SIGKILL to what is left.
package procgroup

import (
	"errors"
	"os/exec"
	"syscall"
	"time"
)

// Set has cmd start in a new process group, and has the context's end [Terminate] the
// group: [End] kills what is left.
func Set(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return Terminate(cmd.Process.Pid) }
}

// SetSession is [Set] with a new session, so the command has no terminal to wait on.
func SetSession(cmd *exec.Cmd) {
	Set(cmd)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
}

// Terminate sends SIGTERM to the process group id.
func Terminate(id int) error { return syscall.Kill(-id, syscall.SIGTERM) }

// End is [EndID] for the group of cmd, and nothing for a cmd that did not start.
func End(cmd *exec.Cmd, deadline time.Time) {
	if cmd.Process != nil {
		EndID(cmd.Process.Pid, deadline)
	}
}

// EndID waits until deadline for the process group id to hold no process, then kills what
// is left of it.
func EndID(id int, deadline time.Time) {
	for time.Now().Before(deadline) {
		if err := syscall.Kill(-id, 0); errors.Is(err, syscall.ESRCH) {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	_ = syscall.Kill(-id, syscall.SIGKILL)
}
