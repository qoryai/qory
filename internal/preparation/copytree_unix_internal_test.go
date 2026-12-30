//go:build unix

package preparation

import (
	"context"
	"errors"
	"io/fs"
	"maps"
	"net"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// TestCopyTreeCopiesWhatAnInstallLeaves: the copy has the modes, times, links and hard links
// of the tree, also of what its owner may not read or write. A pipe and a socket stay out. A
// link that leads out is a link in the copy, and no file is one of the tree's.
func TestCopyTreeCopiesWhatAnInstallLeaves(t *testing.T) {
	top := t.TempDir()
	src, dst := filepath.Join(top, "src"), filepath.Join(top, "dst")
	write(t, filepath.Join(top, "outside", "secret"), "outside\n")
	write(t, filepath.Join(src, "store", "a.js"), "shared\n")
	write(t, filepath.Join(src, "bin", "tool"), "#!/bin/sh\n")
	write(t, filepath.Join(src, "sealed", "in", "f"), "sealed\n")
	write(t, filepath.Join(src, "secret"), "no one reads\n")
	if err := os.MkdirAll(filepath.Join(src, "node_modules", "p"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(filepath.Join(src, "store", "a.js"), filepath.Join(src, "node_modules", "p", "a.js")); err != nil {
		t.Fatal(err)
	}
	for name, target := range map[string]string{"out": filepath.Join(top, "outside"), "node_modules/q": "p", "none": "missing"} {
		if err := os.Symlink(target, filepath.Join(src, name)); err != nil {
			t.Fatal(err)
		}
	}
	if err := syscall.Mkfifo(filepath.Join(src, "pipe"), 0o644); err != nil {
		t.Fatal(err)
	}
	// A socket's path has a short limit, so it is made by a relative name.
	t.Chdir(src)
	l, err := net.Listen("unix", "sock")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	stamp := time.Date(2020, 1, 2, 3, 4, 5, 6000, time.UTC)
	for _, name := range []string{"store/a.js", "bin/tool", "sealed/in/f", "secret", "sealed/in", "store", "."} {
		if err := os.Chtimes(filepath.Join(src, name), stamp, stamp); err != nil {
			t.Fatal(err)
		}
	}
	modes := map[string]fs.FileMode{"bin/tool": 0o4755, "secret": 0, "sealed/in": 0o500, "sealed": 0, ".": 0o300}
	for _, name := range []string{"bin/tool", "secret", "sealed/in", "sealed", "."} {
		if err := syscall.Chmod(filepath.Join(src, name), uint32(modes[name])); err != nil {
			t.Fatal(err)
		}
	}
	open := func(dir string) {
		for _, name := range []string{".", "sealed", "sealed/in", "secret"} {
			_ = os.Chmod(filepath.Join(dir, name), 0o700)
		}
	}
	t.Cleanup(func() { open(src); open(dst) })

	if err := CopyTree(t.Context(), src, dst); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{src, dst} {
		for name, want := range modes {
			// sealed closes the folder in it, so its modes are read after it is opened.
			if name == "sealed/in" {
				continue
			}
			fi, err := os.Lstat(filepath.Join(dir, name))
			if err != nil || fi.Mode().Perm() != want&0o777 || (fi.Mode()&fs.ModeSetuid != 0) != (want&0o4000 != 0) {
				t.Errorf("%s of %s has the mode %v, %v, want %o", name, filepath.Base(dir), fi.Mode(), err, want)
			}
		}
	}
	open(src)
	open(dst)
	for _, name := range []string{"pipe", "sock"} {
		if err := os.Remove(filepath.Join(src, name)); err != nil {
			t.Fatal(err)
		}
	}
	// The removal changed the time of the top of src, which treeIn leaves out.
	got, want := treeIn(t, dst), treeIn(t, src)
	if !maps.Equal(got, want) {
		t.Errorf("the copy has\n%v\nwant\n%v", got, want)
	}
	stat := func(p string) fs.FileInfo {
		fi, err := os.Lstat(p)
		if err != nil {
			t.Fatal(err)
		}
		return fi
	}
	if !os.SameFile(stat(filepath.Join(dst, "store/a.js")), stat(filepath.Join(dst, "node_modules/p/a.js"))) {
		t.Error("the copy has two files for the two names of one")
	}
	for name := range want {
		if os.SameFile(stat(filepath.Join(src, name)), stat(filepath.Join(dst, name))) {
			t.Errorf("%s of the copy is the file of the tree", name)
		}
	}
	for _, name := range []string{"out", "."} {
		if a, b := stat(filepath.Join(src, name)).ModTime(), stat(filepath.Join(dst, name)).ModTime(); name == "out" && !a.Equal(b) || name == "." && !b.Equal(stamp) {
			t.Errorf("%s has the time %v in the copy, want %v", name, b, a)
		}
	}
}

// TestCopyTreeKeepsTheHolesOfAFile: the copy of a file of 1 TiB with a few bytes of data has
// its size and its data, and uses no more of the disk than those need.
func TestCopyTreeKeepsTheHolesOfAFile(t *testing.T) {
	top := t.TempDir()
	src, dst := filepath.Join(top, "src"), filepath.Join(top, "dst")
	write(t, filepath.Join(src, "big"), "start")
	f, err := os.OpenFile(filepath.Join(src, "big"), os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	const size, middle = 1 << 40, 1<<39 + 7
	_, err = f.WriteAt([]byte("middle"), middle)
	if err := errors.Join(err, f.Truncate(size), f.Close()); err != nil {
		t.Fatal(err)
	}
	if err := CopyTree(t.Context(), src, dst); err != nil {
		t.Fatal(err)
	}
	got, err := os.Open(filepath.Join(dst, "big"))
	if err != nil {
		t.Fatal(err)
	}
	defer got.Close()
	fi, err := got.Stat()
	if err != nil {
		t.Fatal(err)
	}
	if used := usedBytes(fi); fi.Size() != size || used > 64<<20 {
		t.Errorf("the copy has %d bytes and uses %d of the disk, want %d and a few blocks", fi.Size(), used, size)
	}
	for at, want := range map[int64]string{0: "start\x00", middle - 1: "\x00middle\x00"} {
		b := make([]byte, len(want))
		if _, err := got.ReadAt(b, at); err != nil || string(b) != want {
			t.Errorf("at %d the copy has %q, %v, want %q", at, b, err, want)
		}
	}
}

// TestCopyTreeStops: a copy ends with the cause of its context, and the error of a copy is the
// cause alone.
func TestCopyTreeStops(t *testing.T) {
	top := t.TempDir()
	write(t, filepath.Join(top, "src", "f"), "f")
	cause := errors.New("the run was stopped")
	ctx, cancel := context.WithCancelCause(t.Context())
	cancel(cause)
	if err := CopyTree(ctx, filepath.Join(top, "src"), filepath.Join(top, "a")); !errors.Is(err, cause) {
		t.Errorf("%v, want the cause of the stop", err)
	}
	err := CopyTree(t.Context(), filepath.Join(top, "src"), filepath.Join(top, "src"))
	if !errors.Is(err, fs.ErrExist) || strings.Contains(err.Error(), "prepare") {
		t.Errorf("%v, want the error of the folder that exists", err)
	}
}
