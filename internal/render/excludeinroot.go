package render

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

// noGit holds the checkouts whose link step runs no git, each with the number of
// [WithNoGit] scopes open for it. In them, [exclude] writes the exclude file with
// [ExcludeWithNoGit] and [unexclude] leaves every line in place.
var noGit = struct {
	sync.Mutex
	roots map[string]int
}{roots: map[string]int{}}

// WithNoGit makes the link step for the checkout at root, as [LinkInto] and [LinkModules]
// take it, run no git there until done is called: a run sets it when force is asked, since
// a process of the run could have written the checkout's .git. The exclude file is then
// found at .git/info/exclude with no git, see [ExcludeWithNoGit], and a link that goes
// leaves its exclude line in place. The line still hides its path from git: a file made
// there later, by the repository or by an agent, is ignored, and a run's push leaves it
// out, until a compose that runs git removes the line. root is matched once cleaned, see
// [filepath.Clean].
func WithNoGit(root string) (done func()) {
	root = filepath.Clean(root)
	noGit.Lock()
	noGit.roots[root]++
	noGit.Unlock()
	var once sync.Once
	return func() {
		once.Do(func() {
			noGit.Lock()
			defer noGit.Unlock()
			if noGit.roots[root]--; noGit.roots[root] <= 0 {
				delete(noGit.roots, root)
			}
		})
	}
}

// gitless reports whether the link step for root runs no git, see [WithNoGit].
func gitless(root string) bool {
	noGit.Lock()
	defer noGit.Unlock()
	return noGit.roots[filepath.Clean(root)] > 0
}

// GitFolderError is the refusal of [ExcludeWithNoGit] to write in the checkout's .git: a
// .git that is a file or a link, a commondir file in .git, a .git/info that is a link or
// not a folder, or a .git/info/exclude that is a link or not a regular file.
type GitFolderError struct {
	Path string // the path from the checkout, such as .git or .git/info
	What string // what stands there, such as "is not a folder"
}

// Error is the path and what stands there, such as ".git is not a folder".
func (e *GitFolderError) Error() string { return e.Path + " " + e.What }

// ExcludeWithNoGit is [exclude] for a checkout whose .git a process of a run could have
// written: it runs no git, which would read the settings of that .git and print the path of
// its exclude file. It takes the exclude file at .git/info/exclude of root, and reads and
// writes it only through an [os.Root] of root, so no link and no setting of .git takes the
// line outside the checkout. A .git that is no folder, as a worktree's or a submodule's is,
// one with a commondir file, a link at .git/info or at the file, and a file that is not a
// regular one are a [*GitFolderError]: git would read another exclude file there, or none.
// .git/info is made when it is missing. A checkout with no .git has nothing to exclude, as
// for [exclude].
func ExcludeWithNoGit(root, line string) error {
	r, err := os.OpenRoot(root)
	if err != nil {
		return err
	}
	defer r.Close()
	if err := plainFolder(r, ".git", false); errors.Is(err, fs.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	if _, err := r.Lstat(".git/commondir"); !errors.Is(err, fs.ErrNotExist) {
		if err == nil {
			return &GitFolderError{".git", "has a commondir file, which sends git to another folder"}
		}
		return err
	}
	if err := plainFolder(r, ".git/info", true); err != nil {
		return err
	}
	const file = ".git/info/exclude"
	data, err := readInRoot(r, file)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	for _, l := range strings.Split(string(data), "\n") {
		if strings.TrimSpace(l) == line {
			return nil
		}
	}
	text := string(data)
	if text != "" && !strings.HasSuffix(text, "\n") {
		text += "\n"
	}
	return writeInRoot(r, file, text+line+"\n")
}

// plainFolder returns an error unless name in r is a folder and no link; a missing one is
// made, mode 0755, when create is set.
func plainFolder(r *os.Root, name string, create bool) error {
	info, err := r.Lstat(name)
	if create && errors.Is(err, fs.ErrNotExist) {
		return r.Mkdir(name, 0o755)
	}
	switch {
	case err != nil:
		return err
	case info.Mode()&fs.ModeSymlink != 0:
		return &GitFolderError{name, "is a link"}
	case !info.IsDir():
		return &GitFolderError{name, "is not a folder"}
	}
	return nil
}

// readInRoot reads the regular file name of r, which is no link. No file is
// [fs.ErrNotExist].
func readInRoot(r *os.Root, name string) ([]byte, error) {
	info, err := r.Lstat(name)
	switch {
	case err != nil:
		return nil, err
	case info.Mode()&fs.ModeSymlink != 0:
		return nil, &GitFolderError{name, "is a link"}
	case !info.Mode().IsRegular():
		return nil, &GitFolderError{name, "is not a file"}
	}
	f, err := r.OpenFile(name, os.O_RDONLY|openFlags, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if info, err := f.Stat(); err != nil {
		return nil, err
	} else if !info.Mode().IsRegular() {
		return nil, &GitFolderError{name, "is not a file"}
	}
	return io.ReadAll(f)
}

// writeInRoot writes the file name of r with text, through a new file beside it renamed
// into place, so a link at name is replaced and never written through. The file is mode
// 0644 whatever the umask, as the file [exclude] writes with git is.
func writeInRoot(r *os.Root, name, text string) error {
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		return err
	}
	tmp := name[:strings.LastIndexByte(name, '/')+1] + ".exclude." + hex.EncodeToString(b)
	f, err := r.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL|openFlags, 0o644)
	if err != nil {
		return err
	}
	_, err = f.WriteString(text)
	if err == nil {
		err = f.Chmod(0o644)
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		err = r.Rename(tmp, name)
	}
	if err != nil {
		_ = r.Remove(tmp)
	}
	return err
}
