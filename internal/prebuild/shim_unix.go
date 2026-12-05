//go:build unix

package prebuild

import (
	"os"
	"syscall"
)

// noFollow opens a file never through a link at its last part.
const noFollow = syscall.O_NOFOLLOW

// execProgram replaces this process with the program at path, run with args, this
// process's environment, and its standard input, output and error, so the program's
// status and signals are the caller's.
func execProgram(path string, args []string) error {
	return syscall.Exec(path, append([]string{path}, args...), os.Environ())
}
