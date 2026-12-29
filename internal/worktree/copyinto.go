package worktree

import (
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/qoryai/qory/internal/exports"
)

// PathsInto is what [CopyInto] did with each path that the folder did not have.
type PathsInto struct {
	// Copied are the paths that it copied, Missing those that no checkout has, and Outside
	// those that a link of the checkout leads to, or whose place in the folder is under a link
	// that leads out of it or to no folder. It does not copy those.
	Copied, Missing, Outside []Path
}

// CopyInto copies paths, those of worktree.link too, into the folder to, each from the first
// of checkouts that has it. As in a worktree, a path that to has already is kept, one that no
// checkout has is missing, and one that is a link of the checkout, or lies under one, is not
// copied: it is outside. So is one that lies under a link that leads out of to or to no folder,
// which the commit or a path of before can have there: nothing is written outside to. It copies
// no pipe or socket.
//
// moved gives the text of each copied file of a checkout, and the target of each copied link,
// as the copy has it, so that no path in the copy leads back to the checkout. It gets no file
// over [maxMovedBytes] or with a NUL byte. A path from outside the checkout is copied as it is.
// A file whose text changes gets the time of the copy, so that no program takes what it made of
// the old text, such as a .pyc of Python, for current. The others keep their times. The copy
// ends soon after ctx does.
func CopyInto(ctx context.Context, to string, checkouts []string, paths []Path, moved func(string) string) (did PathsInto, err error) {
	root, err := os.OpenRoot(to)
	if err != nil {
		return did, exports.HideError(err)
	}
	defer root.Close()
	for _, p := range paths {
		c := copier{ctx: ctx, times: true, moved: moved}
		if p.Outside() {
			c.moved = nil
		}
		state := missing
		for _, from := range checkouts {
			// A link in one checkout can be a file in the next: a worktree has the paths of
			// worktree.link as links to the main checkout.
			if next := c.bring(from, root, p); next != missing {
				state = next
			}
			if state != missing && state != linked {
				break
			}
		}
		switch {
		case state == brought:
			did.Copied = append(did.Copied, p)
		case state == missing:
			did.Missing = append(did.Missing, p)
		case state == linked, state.kind == outside.kind:
			did.Outside = append(did.Outside, p)
		case state != kept && !errors.Is(state.err, errSpecial):
			return PathsInto{}, exports.HideError(state.err)
		}
	}
	return did, nil
}

// maxMovedBytes is the size of the largest file that a [copier] gives to moved.
const maxMovedBytes = 1 << 20

// errSpecial is the error of an entry that is a pipe, a socket or a device.
var errSpecial = errors.New("only a file or a folder can be copied")

// copier brings files into a folder until ctx ends: as links when link is set, else as copies,
// which keep the times of their files when times is set. moved, when set, gives the text of a
// file and the target of a link as the copy has it, see [CopyInto].
type copier struct {
	ctx         context.Context
	link, times bool
	moved       func(string) string
}

// bring links, or copies, p from the checkout main into to: a symlink for a link, relative when
// the source is in the checkout and absolute when it is outside it, a file or directory copy
// otherwise. A destination already in to is kept, a dangling link too, whatever became of the
// source; a source that is not there is missing. A source in the checkout that is a link, or
// lies under one, is brought from nowhere: the checkout may be one a walled run wrote, and its
// link could lead to any file of this machine. A source from outside it is followed. Every write
// goes through to, so a destination under a link that leads out of to is outside, and nothing
// is written there. Under a link that leads to no folder, the state has the kind of outside and
// the error.
func (c copier) bring(main string, to *os.Root, p Path) bringState {
	src := p.From
	if !p.Outside() {
		src = filepath.Join(main, p.From)
	}
	// An entry can end in a slash, of which filepath.Dir and filepath.Base make two folders.
	name := filepath.Clean(p.To)
	dst := filepath.Join(to.Name(), name)
	if _, err := os.Lstat(dst); err == nil {
		return kept
	}
	if _, err := os.Lstat(src); err != nil {
		return missing
	}
	if !p.Outside() && throughLink(main, p.From) {
		return linked
	}
	parent := withoutLinks(to.Name(), filepath.Dir(name))
	err := to.MkdirAll(parent, 0o755)
	if err != nil {
		// The os package exports no error for a path that leaves the root.
		if strings.Contains(err.Error(), "escapes from parent") {
			return outside
		}
		// A link is on the way when withoutLinks followed one, or one is left that it could not.
		if _, linkErr := to.Readlink(parent); linkErr == nil || parent != filepath.Dir(name) || errors.Is(err, syscall.ELOOP) {
			return bringState{kind: outside.kind, err: err}
		}
		return bringState{err: err}
	}
	name = filepath.Join(parent, filepath.Base(name))
	if c.link {
		target := src
		if !p.Outside() {
			if rel, err := filepath.Rel(filepath.Dir(dst), src); err == nil {
				target = rel
			}
		}
		err = to.Symlink(target, name)
	} else {
		var info os.FileInfo
		if info, err = os.Stat(src); err == nil && !info.IsDir() && !info.Mode().IsRegular() {
			err = &fs.PathError{Op: "copy", Path: src, Err: errSpecial}
		}
		if err == nil {
			err = c.copyEntry(src, to, name, info)
		}
	}
	if err != nil {
		return bringState{err: err}
	}
	return brought
}

// copyEntry copies src, whose information is info, to name in to, with everything below a
// folder, and keeps modes. A link is copied as the link it is, and a pipe, a socket or a device
// is left out.
func (c copier) copyEntry(src string, to *os.Root, name string, info os.FileInfo) error {
	if err := c.ctx.Err(); err != nil {
		return err
	}
	switch mode := info.Mode(); {
	case mode&os.ModeSymlink != 0:
		target, err := os.Readlink(src)
		if err != nil {
			return err
		}
		if c.moved != nil {
			target = c.moved(target)
		}
		return to.Symlink(target, name)
	case mode.IsRegular():
		return c.copyFile(src, to, name)
	case !mode.IsDir():
		return nil
	}
	if err := to.MkdirAll(name, info.Mode().Perm()); err != nil {
		return err
	}
	folder, err := to.OpenRoot(name)
	if err != nil {
		return err
	}
	defer folder.Close()
	items, err := os.ReadDir(src)
	if err != nil {
		return err
	}
	for _, it := range items {
		child := filepath.Join(src, it.Name())
		info, err := os.Lstat(child)
		if err != nil {
			return err
		}
		if err := c.copyEntry(child, folder, it.Name(), info); err != nil {
			return err
		}
	}
	return nil
}

// copyFile copies the regular file src to name in to. A pipe that took its place since does not
// block the open, and is not copied.
func (c copier) copyFile(src string, to *os.Root, name string) (err error) {
	in, err := os.OpenFile(src, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return err
	}
	defer in.Close()
	info, err := in.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return err
	}
	head, err := io.ReadAll(io.LimitReader(in, maxMovedBytes+1))
	if err != nil {
		return err
	}
	changed := false
	if c.moved != nil && len(head) <= maxMovedBytes && bytes.IndexByte(head, 0) < 0 {
		text := c.moved(string(head))
		changed = text != string(head)
		head = []byte(text)
	}
	out, err := to.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, info.Mode().Perm())
	if err != nil {
		return err
	}
	_, err = io.Copy(out, io.MultiReader(bytes.NewReader(head), in))
	if err = errors.Join(err, out.Close()); err != nil || changed || !c.times {
		return err
	}
	return to.Chtimes(name, time.Time{}, info.ModTime())
}
