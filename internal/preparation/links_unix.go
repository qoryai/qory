//go:build unix

package preparation

import (
	"errors"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"syscall"

	"golang.org/x/sys/unix"
)

// fileID is what tells one file from another on this machine.
type fileID struct{ dev, ino uint64 }

// idOf is the id of the file of info.
func idOf(info fs.FileInfo) fileID {
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return fileID{}
	}
	return fileID{uint64(st.Dev), st.Ino}
}

// keepLinkTime gives the link name of dst, not its target, the time of change of fi.
func keepLinkTime(dst *os.Root, name string, fi fs.FileInfo) error {
	dir, err := dst.Open(filepath.Dir(name))
	if err != nil {
		return err
	}
	defer dir.Close()
	ts, err := unix.TimeToTimespec(fi.ModTime())
	if err != nil {
		return err
	}
	return unix.UtimesNanoAt(int(dir.Fd()), filepath.Base(name), []unix.Timespec{ts, ts}, unix.AT_SYMLINK_NOFOLLOW)
}

// linkCount is how many names the file of info has, from its st_nlink; 1 when the
// system gives no count.
func linkCount(info fs.FileInfo) uint64 {
	if st, ok := info.Sys().(*syscall.Stat_t); ok {
		return uint64(st.Nlink)
	}
	return 1
}

// usedBytes is how much of its disk the file of info uses.
func usedBytes(info fs.FileInfo) int64 {
	if st, ok := info.Sys().(*syscall.Stat_t); ok {
		return int64(st.Blocks) * 512
	}
	return info.Size()
}

// nextData is where the first data of f at or after the offset at starts and ends, both 0
// for none. A file system that does not say where the holes of a file are has data up to
// its end.
func nextData(f *os.File, at int64) (start, end int64) {
	start, err := f.Seek(at, unix.SEEK_DATA)
	if errors.Is(err, unix.ENXIO) {
		return 0, 0
	}
	if err == nil {
		if end, err = f.Seek(start, unix.SEEK_HOLE); err == nil {
			return start, end
		}
	}
	return at, math.MaxInt64
}
