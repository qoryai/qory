package suite

import (
	"io"
	"os"
	"path"
	"strings"
)

// CleanPath reports whether file is a clean path below a folder: relative, with no .. part,
// and made of letters, digits and . _ / @ + - alone.
func CleanPath(file string) bool {
	if file == "" || path.IsAbs(file) || path.Clean(file) != file {
		return false
	}
	for _, part := range strings.Split(file, "/") {
		if part == ".." || part == "." || part == "" {
			return false
		}
	}
	for _, r := range file {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
		case strings.ContainsRune("._/@+-", r):
		default:
			return false
		}
	}
	return file[0] != '-'
}

// ReadBelow reads the file at path file below dir, of at most limit bytes, without a link on
// the way and without a file that is not a regular one, so that a file that the suite's code
// made does not lead the read out of dir or block it. A file that is missing, larger than
// limit, a link or no regular file is nil, and not an error.
func ReadBelow(dir, file string, limit int64) []byte {
	if !CleanPath(file) {
		return nil
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil
	}
	defer root.Close()
	info, err := root.Lstat(file)
	if err != nil || !info.Mode().IsRegular() || info.Size() > limit {
		return nil
	}
	f, err := root.Open(file)
	if err != nil {
		return nil
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil || int64(len(data)) > limit {
		return nil
	}
	return data
}
