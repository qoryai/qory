package cmd

import (
	"os"

	"golang.org/x/sys/unix"
)

// suspendKeys are the keys of a terminal's settings that suspend a program, Ctrl-Z, and
// noKey is the value that turns one off.
var suspendKeys = []int{unix.VSUSP}

const noKey = 0

// dropTyped drops what a person typed at the terminal f that no program has read.
func dropTyped(f *os.File) error {
	return unix.IoctlSetInt(int(f.Fd()), unix.TCFLSH, unix.TCIFLUSH)
}
