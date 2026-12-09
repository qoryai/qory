package testenv

import (
	"io/fs"
	"os"
	"testing"
)

// OwnGroup gives the folder dir the test user's group, so the files made in it afterwards
// take that group. On macOS a new file takes its folder's group, and the temporary folder
// may belong to a group the user is not in, such as wheel under /private/tmp; chmod then
// drops a setgid bit with no error.
func OwnGroup(t testing.TB, dir string) {
	t.Helper()
	if err := os.Lchown(dir, -1, os.Getgid()); err != nil {
		t.Fatal(err)
	}
}

// Chmod sets the mode of path and fails the test unless its permission, setuid, setgid and
// sticky bits are then mode, so a test never passes without the mode it means to test.
func Chmod(t testing.TB, path string, mode fs.FileMode) {
	t.Helper()
	if err := os.Chmod(path, mode); err != nil {
		t.Fatal(err)
	}
	info, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	const bits = fs.ModePerm | fs.ModeSetuid | fs.ModeSetgid | fs.ModeSticky
	if got := info.Mode() & bits; got != mode&bits {
		t.Fatalf("%s has mode %v after chmod, want %v", path, got, mode&bits)
	}
}
