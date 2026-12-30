// Package commitcopy makes the copy of a commit in which the commands of a member's project
// run, so that they neither read nor change what the member has not committed.
//
// A copy is a folder in the directory of the run in the cache, named by the name that its
// projects have in Docker Compose, with the clone in it. The folder is made first and removed
// last, so after a crash its name is enough to remove what the commands left in Docker.
package commitcopy

import (
	"context"
	"crypto/rand"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/qoryai/qory/internal/exports"
	"github.com/qoryai/qory/internal/foragerdir"
	"github.com/qoryai/qory/internal/preparation"
	"github.com/qoryai/qory/internal/runcopy"
	"github.com/qoryai/qory/internal/worktree"
)

// prefix begins the name of each copy. A random part follows, so no project of the member has
// the name.
const prefix = "qory-job-"

// cloneDir is the clone in the folder of a copy, and checkoutDir what the commands wrote to the
// paths of [Source.Root].
const (
	cloneDir    = "clone"
	checkoutDir = "checkout"
)

// Source is what a copy is made of.
type Source struct {
	// Checkout is the root of the checkout that the member works in, and Commit the full id
	// of a commit that it has.
	Checkout, Commit string
	// Root is the checkout that the member works in when Checkout is a further repository in
	// it, "" otherwise. In the environment, its paths and those of its main checkout lead to
	// a folder of the copy that is not there, so no command reaches the member's files through one, such as the
	// VIRTUAL_ENV of the member's shell.
	Root string
	// Paths are the entries of worktree.link and worktree.copy.
	Paths []worktree.Path
	// Env is the environment that the member's program gave qory.
	Env []string
}

// Copy is the copy of a commit.
type Copy struct {
	// Dir is the root of the clone, with links resolved.
	Dir string
	// Env is the environment for the commands in Dir.
	Env []string
	// PathsInto are the paths that the clone got and those that it did not.
	worktree.PathsInto

	folder string
}

// Make makes a copy of s in run, the directory of the run in the cache. git reads the
// checkout and writes nothing in it, and starts no program of its configuration. On an error
// nothing is left.
func Make(ctx context.Context, run foragerdir.Dir, s Source) (_ *Copy, err error) {
	folder, err := makeFolder(run)
	if err != nil {
		return nil, err
	}
	c := &Copy{Dir: filepath.Join(folder, cloneDir), folder: folder}
	defer func() {
		if err != nil {
			err = errors.Join(err, runcopy.RemoveFolder(c.folder))
		}
	}()
	// The commit is its own start, so the clone takes any commit of the checkout.
	if err := preparation.ScopeClone(ctx, os.Environ(), s.Checkout, c.Dir, preparation.WorkRepository{Commit: s.Commit}, s.Commit); err != nil {
		return nil, err
	}
	if c.PathsInto, err = CopyPaths(ctx, c.Dir, s); err != nil {
		return nil, err
	}
	main, err := worktree.MemberMain(s.Checkout)
	if err != nil {
		return nil, err
	}
	moves := movesOf(s.Env, s.Checkout, main, c.Dir)
	if s.Root != "" {
		if main, err = worktree.MemberMain(s.Root); err != nil {
			return nil, err
		}
		moves = append(moves, movesOf(s.Env, s.Root, main, filepath.Join(folder, checkoutDir))...)
	}
	c.Env = environment(s.Env, moves, c.Dir, filepath.Base(folder))
	return c, nil
}

// makeFolder makes the folder of a new copy in run and returns its path with links resolved.
func makeFolder(run foragerdir.Dir) (string, error) {
	root, err := filepath.EvalSymlinks(string(run))
	if err != nil {
		return "", exports.HideError(err)
	}
	folder := filepath.Join(root, prefix+strings.ToLower(rand.Text()[:12]))
	return folder, exports.HideError(os.Mkdir(folder, 0o700))
}

// CopyPaths copies s.Paths into the clone at dir, from the checkout or else from the main
// checkout, see [worktree.CopyInto]. A text file or a link that has a
// path in one of the two gets the path in the clone, by the rule for the variables, see
// [environment]: the first line of a script of a Python environment has one.
//
// shortcut: a binary file, a file over 1 MiB and a path in another form, such as one with
// escaped slashes, keep the path of the checkout. Change them too when a command writes to the
// checkout through one.
func CopyPaths(ctx context.Context, dir string, s Source) (worktree.PathsInto, error) {
	main, err := worktree.MemberMain(s.Checkout)
	if err != nil {
		return worktree.PathsInto{}, err
	}
	moves := longestFirst(movesOf(s.Env, s.Checkout, main, dir))
	return worktree.CopyInto(ctx, dir, []string{s.Checkout, main}, s.Paths, func(text string) string { return moved(text, moves) })
}

// Remove removes what the commands made in Docker, then the clone. Call it when the commands
// have ended; it has time limits of its own, so it runs after a stop too. A second call does
// nothing. When Docker does not answer, which is no error, and on an error, the folder of the
// copy stays for [RemoveLeft].
func (c *Copy) Remove() error {
	_, err := remove(c.folder, true)
	return err
}

// RemoveLeft is [Copy.Remove] for each copy left in run, such as by a server that was killed.
// Call it when no command runs in a copy of the run.
func RemoveLeft(run foragerdir.Dir) error {
	entries, err := os.ReadDir(string(run))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return exports.HideError(err)
	}
	var errs []error
	// A Docker that did not answer for one copy is not asked for the next.
	answers := true
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), prefix) {
			answers, err = remove(run.Path(e.Name()), answers)
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// remove removes the copy at folder: what is in Docker, when ask is true, then the files, and
// last the folder, when nothing is left. It reports whether Docker answered.
func remove(folder string, ask bool) (answers bool, err error) {
	if _, err := os.Lstat(folder); errors.Is(err, fs.ErrNotExist) {
		return ask, nil
	}
	if ask {
		answers, err = removeProject(filepath.Base(folder))
	}
	err = errors.Join(err, runcopy.RemoveFolder(filepath.Join(folder, cloneDir)), runcopy.RemoveFolder(filepath.Join(folder, checkoutDir)))
	if answers && err == nil {
		err = os.Remove(folder)
	}
	return answers, exports.HideError(err)
}
