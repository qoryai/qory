//go:build !unix

package cmd

import (
	"os"
	"os/exec"
)

// inOwnGroup leaves cmd as it is on a system without process groups: the context's end kills
// the program.
func inOwnGroup(*exec.Cmd) {}

// interruptGroup asks the program to end, on a system without process groups.
func interruptGroup(cmd *exec.Cmd) error { return cmd.Process.Signal(os.Interrupt) }

// killGroup does nothing on a system without process groups.
func killGroup(*exec.Cmd) {}
