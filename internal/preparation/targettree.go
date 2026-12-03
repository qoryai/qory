package preparation

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/qoryai/qory/internal/exports"
	"github.com/qoryai/qory/internal/hostgit"
	"github.com/qoryai/qory/internal/integration"
	"github.com/qoryai/qory/internal/proxygit"
	"github.com/qoryai/qory/internal/reviewcopy"
)

// TargetSource is [GitSource] for the target's repository of at, in dir, the working
// folder, at at.Version, on system, the host of the run's repositories: source gets the
// commit that [RunAt] fetched the target at. Call it in the fetch step, right after
// RunAt, while read, the host proxy, is open and before any process of the run can write
// the checkout's .git. A later session of the run then composes the checkout's harness
// file from source, see [TargetTree], never from the checkout. A source that exists
// already is an error that says so; any other error is GitSource's.
func TargetSource(ctx context.Context, dir string, base []string, system string, at Target, read proxygit.Proxy, source string) error {
	if _, err := os.Lstat(source); err == nil {
		return errors.New("the folder of the copy exists already in the run's folder")
	}
	b := &WorkBranch{system: system}
	r := WorkRepository{Path: at.Path, Dir: ".", Commit: strings.ToLower(at.Version)}
	return GitSource(ctx, dir, base, b, r, read, source)
}

// TargetTree makes tree, an absolute path that does not exist yet, a fresh repository
// with commit checked out, detached: [reviewcopy.CopyObjects] copies the commit with its
// tree and blobs from source, the private git source that [TargetSource] made, into
// tree's .git, hashing each object again, and git checks the commit out. Unlike
// [ScopeClone], which runs git init and a fetch from a local repository, it runs neither
// and checks no descent: the repository has no ref, no remote, no hook, no alternates and
// the empty configuration of the copy. Every git runs as [hostgit.Isolated] runs it, with
// no system or global configuration, so no filter runs and each file has the committed
// bytes, with the line ends of the commit's .gitattributes. On macOS the checkout sets
// core.ignorecase and core.precomposeunicode, as git init sets them on a volume of macOS.
// base is the environment git starts from. An error is the cause alone.
func TargetTree(ctx context.Context, base []string, source, tree, commit string) error {
	if !filepath.IsAbs(tree) || filepath.Clean(tree) != tree {
		return fmt.Errorf("the path %s is not an absolute, clean path", exports.Value(tree, false))
	}
	if err := os.Mkdir(tree, 0o700); err != nil {
		return fmt.Errorf("making the folder of the commit's files failed: %w", exports.HideError(err))
	}
	return checkOut(hostgit.WithBase(ctx, proxygit.Env(base, nil)), source, tree, commit)
}

// ReadSource is [TargetSource] for the read target at path, which [RunAt] cloned into dir,
// the working folder, under [Repositories], from system: source gets the commit at the
// clone's HEAD, which ReadSource returns. Right after RunAt, that commit is the one RunAt
// cloned, and with a work branch it is the read target's [WorkRepository.Commit]. A clone
// whose HEAD has no commit and whose folder has nothing but .git, the clone of an empty
// repository, has no file and so no module: ReadSource returns "" and makes no source.
// Call it as TargetSource is called, before any process of the run can write the clone;
// [ReadTree] checks the commit out from source.
func ReadSource(ctx context.Context, dir string, base []string, system, path string, read proxygit.Proxy, source string) (string, error) {
	if _, err := os.Lstat(source); err == nil {
		return "", errors.New("the folder of the copy exists already in the run's folder")
	}
	r := WorkRepository{Path: path, Dir: Repositories + "/" + path}
	gitDir := filepath.Join(dir, filepath.FromSlash(r.Dir), ".git")
	if fi, err := os.Lstat(gitDir); err != nil || !fi.IsDir() {
		return "", sourceFailed(r, "the read of HEAD", errors.New("the clone has no .git folder"))
	}
	c, err := hostgit.Isolated(hostgit.WithBase(ctx, proxygit.Env(base, nil)), dir,
		"--git-dir="+gitDir, "rev-parse", "--quiet", "--verify", "--end-of-options", "HEAD")
	if err != nil {
		return "", sourceFailed(r, "the read of HEAD", err)
	}
	out, err := c.Output()
	r.Commit = strings.TrimSpace(string(out))
	// git rev-parse --quiet --verify exits with 1, and prints nothing, when it cannot turn
	// HEAD into a commit id: HEAD names a branch with no commit, or a branch file that is
	// empty or broken. Only a folder with nothing but .git has no file to copy.
	var ee *exec.ExitError
	if errors.As(err, &ee) && ee.ExitCode() == 1 && r.Commit == "" {
		entries, rerr := os.ReadDir(filepath.Dir(gitDir))
		if rerr == nil && len(entries) == 1 {
			return "", nil
		}
		err = errors.New("HEAD has no commit, and the clone has files")
	}
	if err != nil || !CommitID(r.Commit) {
		if err == nil {
			err = fmt.Errorf("git returned %s", exports.Value(r.Commit, false))
		}
		return "", sourceFailed(r, "the read of HEAD", err)
	}
	r.Commit = strings.ToLower(r.Commit)
	return r.Commit, GitSource(ctx, dir, base, &WorkBranch{system: system}, r, read, source)
}

// The stops of [ReadsFolder] for a commit whose .qory would take the read targets
// somewhere else than a new folder.
var (
	errQoryNotFolder    = errors.New("the commit's .qory is not a folder")
	errQoryRepositories = errors.New("the commit has .qory/repositories")
)

// ReadsFolder makes the [Repositories] folder of tree, a folder that [TargetTree] made,
// for [ReadTree]. tree's .qory must be missing or a folder, never a link, and must have
// nothing at repositories: the commit's files decide both, so no link of the commit is
// followed and no read target goes into a folder of the commit.
func ReadsFolder(tree string) error {
	qory := filepath.Join(tree, ".qory")
	fi, err := os.Lstat(qory)
	switch {
	case err == nil && !fi.IsDir():
		return errQoryNotFolder
	case errors.Is(err, fs.ErrNotExist):
		err = os.Mkdir(qory, 0o700)
	}
	if err != nil {
		return printableError("making the folder of the read targets", err)
	}
	if err := os.Mkdir(filepath.Join(tree, filepath.FromSlash(Repositories)), 0o700); errors.Is(err, fs.ErrExist) {
		return errQoryRepositories
	} else if err != nil {
		return printableError("making the folder of the read targets", err)
	}
	return nil
}

// printableError is the error of step, which failed with err: its text has err's text as
// [integration.Printable] prints it, with no secret, and it unwraps to err.
func printableError(step string, err error) error {
	return &printedError{step + " failed: " + integration.Printable(exports.HideError(err).Error()), err}
}

// printedError is an error whose text is printable, with the error under it.
type printedError struct {
	text string
	err  error
}

func (e *printedError) Error() string { return e.text }

func (e *printedError) Unwrap() error { return e.err }

// ReadTree checks commit out from source, the private git source that [ReadSource] made,
// into tree's [Repositories] folder at path, as [TargetTree] checks a commit out. tree is
// a folder that [ReadsFolder] prepared: each folder on the way is made through an
// [os.Root] of the Repositories folder, and the folder of path must not exist yet.
func ReadTree(ctx context.Context, base []string, source, tree, path, commit string) error {
	reads := filepath.Join(tree, filepath.FromSlash(Repositories))
	root, err := os.OpenRoot(reads)
	if err != nil {
		return printableError("making the folder of the copy", err)
	}
	defer root.Close()
	if parent := filepath.Dir(filepath.FromSlash(path)); parent != "." {
		err = root.MkdirAll(parent, 0o700)
	}
	if err == nil {
		err = root.Mkdir(filepath.FromSlash(path), 0o700)
	}
	if err != nil {
		return printableError("making the folder of the copy", err)
	}
	return checkOut(hostgit.WithBase(ctx, proxygit.Env(base, nil)), source, filepath.Join(reads, filepath.FromSlash(path)), commit)
}

// checkOut is [TargetTree] for tree, an empty folder that exists, with ctx's base.
func checkOut(ctx context.Context, source, tree, commit string) error {
	if err := reviewcopy.CopyObjects(ctx, source, filepath.Join(tree, ".git"), commit); err != nil {
		return err
	}
	args := noMaintenance
	if runtime.GOOS == "darwin" {
		// git init sets these on a volume of macOS, which can ignore case and decompose
		// names; the copy's configuration is empty.
		args = slices.Concat(args, []string{"-c", "core.ignorecase=true", "-c", "core.precomposeunicode=true"})
	}
	c, err := hostgit.Isolated(ctx, tree, slices.Concat(args, []string{"checkout", "--quiet", "--detach", commit})...)
	if err != nil {
		return cloneFailed("the checkout of commit "+shortCommit(commit), err)
	}
	c.Env = append(c.Env, ceiling(tree))
	if out, err := c.CombinedOutput(); err != nil {
		return cloneFailed("the checkout of commit "+shortCommit(commit), fmt.Errorf("%w: %s", err, firstLine(string(out))))
	}
	return nil
}
