//go:build !unix

package preparation

import (
	"io/fs"
	"os"
)

// fileID is never compared here: [linkCount] is 1 for every file.
type fileID struct{}

func idOf(fs.FileInfo) fileID { return fileID{} }

func keepLinkTime(*os.Root, string, fs.FileInfo) error { return nil }

// linkCount is 1 on a system whose file information gives no count of names.
func linkCount(fs.FileInfo) uint64 { return 1 }

// usedBytes is the size of the file: this system does not say what it uses.
func usedBytes(info fs.FileInfo) int64 { return info.Size() }

// nextData is not used here: see [usedBytes].
func nextData(*os.File, int64) (start, end int64) { return 0, 0 }
