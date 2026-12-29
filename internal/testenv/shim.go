package testenv

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// Shim puts first on the PATH a program, such as git, that is the shim of a version manager for
// the one that the PATH has: it runs the program that the file .tool-versions of its working
// folder names. Each of dirs gets that file, and the test fails at its end when the shim ran
// one. The test itself starts the program in one of dirs only before the call.
func Shim(t testing.TB, program string, dirs ...string) {
	t.Helper()
	real, err := exec.LookPath(program)
	if err != nil {
		t.Skip("no " + program)
	}
	tools := t.TempDir()
	ran := filepath.Join(tools, "ran")
	write := func(path, text string, mode os.FileMode) {
		t.Helper()
		if err := os.WriteFile(path, []byte(text), mode); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(tools, program), "#!/bin/sh\n[ ! -f .tool-versions ] || . ./.tool-versions\nexec '"+real+"' \"$@\"\n", 0o755)
	for _, dir := range dirs {
		write(filepath.Join(dir, ".tool-versions"), "echo \"$PWD: $*\" >>'"+ran+"'\n", 0o644)
	}
	t.Setenv("PATH", tools+string(filepath.ListSeparator)+os.Getenv("PATH"))
	t.Cleanup(func() {
		if b, err := os.ReadFile(ran); err == nil {
			t.Errorf("%s ran the file of its working folder:\n%s", program, b)
		}
	})
}
