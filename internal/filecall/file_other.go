//go:build !unix

package filecall

import "io/fs"

const nonBlock = 0

// oneName is true: only unix says how many names a file has.
func oneName(fs.FileInfo) bool { return true }
