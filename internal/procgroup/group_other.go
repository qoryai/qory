//go:build !unix

// Package procgroup has a command start in a new process group and ends the whole group:
// SIGTERM, then SIGKILL to what is left.
package procgroup

import (
	"errors"
	"os/exec"
	"time"
)

// Set leaves cmd as it is on a system without process groups: the context's end
// kills the command's process.
func Set(*exec.Cmd) {}

// SetSession is [Set] on a system without sessions.
func SetSession(*exec.Cmd) {}

// Terminate fails on a system without process groups.
func Terminate(int) error { return errors.New("this system has no process groups") }

// End does nothing on a system without process groups.
func End(*exec.Cmd, time.Time) {}

// EndID does nothing on a system without process groups.
func EndID(int, time.Time) {}
