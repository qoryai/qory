// Package reportfile reads a file that a session wrote for qory, such as a reviewer's
// report, after that session ended: as a regular file with one hard link, at most a given
// size, below a folder that qory made, and without following a link at the file's path or
// at a folder between it and that folder. A link, a second hard link, a FIFO, a folder, a
// device and an oversize file are each an [Error] with its [Cause], so the caller can state
// why it read nothing.
package reportfile

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// MaxBytes is the most bytes of a reviewer's report that qory reads: 1 MiB.
const MaxBytes = 1 << 20

// Cause is why [Read] read no file.
type Cause int

// The causes of an [Error].
const (
	// Missing is a path with no file.
	Missing Cause = iota + 1
	// Link is a symbolic link at the path, or at a folder from the root down to it.
	Link
	// NotRegular is a FIFO, a folder, a socket or a device at the path.
	NotRegular
	// TooLarge is a regular file of more bytes than the limit.
	TooLarge
	// Unreadable is a file that the open or the read failed on.
	Unreadable
	// BadPath is a root that is not absolute and clean, or a path that is not a clean path
	// below it.
	BadPath
	// HardLink is a regular file with more than one hard link.
	HardLink
)

// Error is why [Read] read no file: its path, its cause and, for [Unreadable], the error of
// the open or the read.
type Error struct {
	Path  string
	Cause Cause
	Limit int64
	Err   error
}

// What is the cause as a clause that follows the file's name: "is a link".
func (e *Error) What() string {
	switch e.Cause {
	case Missing:
		return "is missing"
	case Link:
		return "is a link, or is below a folder that is a link"
	case NotRegular:
		return "is no regular file"
	case TooLarge:
		return "has more than " + strconv.FormatInt(e.Limit, 10) + " bytes"
	case BadPath:
		return "is no clean path below an absolute, clean folder"
	case HardLink:
		return "has another hard link"
	default:
		if e.Err != nil {
			// The cause alone: a *fs.PathError's text has the path, which a point that
			// leaves this machine must not have.
			cause := e.Err
			var pathErr *fs.PathError
			if errors.As(cause, &pathErr) {
				cause = pathErr.Err
			}
			return "cannot be read: " + firstLine(cause.Error())
		}
		return "cannot be read"
	}
}

// Error is the fix on line 1, then the path and the cause on line 2.
func (e *Error) Error() string {
	return fmt.Sprintf("Write the report as one regular file of at most %d bytes.\n%s %s.",
		e.Limit, strconv.Quote(e.Path), e.What())
}

// Unwrap is the error of the open or the read, nil for any other cause.
func (e *Error) Unwrap() error { return e.Err }

// Read reads the file at rel below root, of at most limit bytes. root is the folder that
// qory made for the file, an absolute and clean path that the caller resolved when it made
// the folder; rel is a clean path below it, with no "..". Read never resolves rel. With
// Lstat, it checks root and each folder from root down to the file for a link, and a link
// is an [Error] with [Link]. It opens the file through os.Root, which lets no link leave
// root but follows one that stays inside it, so the guard is the Lstat before the open and
// the SameFile check after it. A folder above root may be a link, such as /var on macOS.
// A file with a second hard link is [HardLink]. A file that is not regular is
// [NotRegular], also when it turns into one between the check and the open, and the open
// does not wait on a FIFO.
func Read(root, rel string, limit int64) ([]byte, error) {
	f, err := open(root, rel, limit)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, &Error{Path: root + string(filepath.Separator) + rel, Cause: Unreadable, Limit: limit, Err: err}
	}
	if int64(len(data)) > limit {
		return nil, &Error{Path: root + string(filepath.Separator) + rel, Cause: TooLarge, Limit: limit}
	}
	return data, nil
}

// Open opens the file at rel below root for reading, with the checks of [Read] and no limit
// on its size, so a caller can stream a large file. The caller closes the file. An error is
// an [Error], whose Limit is -1.
func Open(root, rel string) (*os.File, error) { return open(root, rel, -1) }

// open is the open of [Read], with no check of the size when limit is below 0.
func open(root, rel string, limit int64) (*os.File, error) {
	fail := func(c Cause, err error) (*os.File, error) {
		return nil, &Error{Path: root + string(filepath.Separator) + rel, Cause: c, Limit: limit, Err: err}
	}
	if root == "" || !filepath.IsAbs(root) || filepath.Clean(root) != root ||
		!filepath.IsLocal(rel) || filepath.Clean(rel) != rel || rel == "." {
		return fail(BadPath, nil)
	}
	if info, err := os.Lstat(root); err == nil && info.Mode()&fs.ModeSymlink != 0 {
		return fail(Link, nil)
	}
	r, err := os.OpenRoot(root)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return fail(Missing, nil)
		}
		return fail(Unreadable, err)
	}
	defer r.Close()
	parts := strings.Split(rel, string(filepath.Separator))
	for i := 1; i < len(parts); i++ {
		dir := filepath.Join(parts[:i]...)
		if info, err := r.Lstat(dir); err == nil && info.Mode()&fs.ModeSymlink != 0 {
			return fail(Link, nil)
		}
	}
	info, err := r.Lstat(rel)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return fail(Missing, nil)
	case err != nil:
		return fail(Unreadable, err)
	case info.Mode()&fs.ModeSymlink != 0:
		return fail(Link, nil)
	case !info.Mode().IsRegular():
		return fail(NotRegular, nil)
	case hardLinks(info) != 1:
		return fail(HardLink, nil)
	case limit >= 0 && info.Size() > limit:
		return fail(TooLarge, nil)
	}
	f, err := r.OpenFile(rel, os.O_RDONLY|openFlags, 0)
	if err != nil {
		if isLink(err) || strings.Contains(err.Error(), "escapes from parent") {
			return fail(Link, nil)
		}
		if errors.Is(err, fs.ErrNotExist) {
			return fail(Missing, nil)
		}
		return fail(Unreadable, err)
	}
	opened, err := f.Stat()
	switch {
	case err != nil:
		f.Close()
		return fail(Unreadable, err)
	case !opened.Mode().IsRegular() || !os.SameFile(info, opened):
		f.Close()
		return fail(NotRegular, nil)
	case hardLinks(opened) != 1:
		f.Close()
		return fail(HardLink, nil)
	}
	return f, nil
}

// firstLine is text up to its first line break.
func firstLine(text string) string {
	for i, r := range text {
		if r == '\n' || r == '\r' {
			return text[:i]
		}
	}
	return text
}
