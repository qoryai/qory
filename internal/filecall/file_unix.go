//go:build unix

package filecall

import (
	"io/fs"
	"syscall"
)

// nonBlock opens a pipe without waiting for its other end.
const nonBlock = syscall.O_NONBLOCK

// oneName reports whether the file of info has one name: a second one can be of a file
// that is outside the folder.
func oneName(info fs.FileInfo) bool {
	st, ok := info.Sys().(*syscall.Stat_t)
	return ok && st.Nlink == 1
}
