//go:build !unix

package prebuild

import (
	"errors"
	"os"
	"os/exec"
)

// noFollow is none where the system has no such flag: a new file is still created with
// O_EXCL, which never follows a link.
const noFollow = 0

// execProgram runs the program at path with args, this process's environment, and its
// standard input, output and error, and exits with its status.
func execProgram(path string, args []string) error {
	c := exec.Command(path, args...)
	c.Stdin, c.Stdout, c.Stderr = os.Stdin, os.Stdout, os.Stderr
	err := c.Run()
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		os.Exit(ee.ExitCode())
	}
	if err != nil {
		return err
	}
	os.Exit(0)
	return nil
}
