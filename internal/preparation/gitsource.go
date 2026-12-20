package preparation

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"github.com/qoryai/qory/internal/exports"
	"github.com/qoryai/qory/internal/hostgit"
	"github.com/qoryai/qory/internal/integration"
	"github.com/qoryai/qory/internal/proxygit"
	"github.com/qoryai/qory/internal/reviewcopy"
	"github.com/qoryai/qory/internal/runtemp"
)

// GitSource makes source, an absolute path that does not exist yet, the private git source
// of the repository r of b in dir, the working folder: a git folder that has r.Commit
// and each of bases, by its id, with its tree and blobs and no parent. The step clones of
// a run are made from it alone, so that a later write to the checkout's .git does not
// change them.
//
// It reads each commit from the checkout's .git through a git folder with an empty
// configuration whose alternates are the checkout's objects, so no setting of the
// checkout runs, and fetches each commit that the checkout lacks from the forge by its id
// at depth one, through read, into a scratch repository. [reviewcopy.CopyObjects] then
// copies the commits into source, hashing each object again, so an object of the checkout
// whose bytes do not have its id stops it. Call it right after qory's fetch of the
// checkout, before the setup or a session can write to the checkout's .git.
func GitSource(ctx context.Context, dir string, base []string, b *WorkBranch, r WorkRepository,
	read proxygit.Proxy, source string, bases ...string) error {
	ids := []string{r.Commit}
	for _, id := range bases {
		if !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	for _, id := range ids {
		if !CommitID(id) || strings.ToLower(id) != id || len(id) != len(r.Commit) {
			return fmt.Errorf("Give the private git source full commit ids of one length.\nThe id %s is not one.",
				integration.Printable(exports.Value(id, false)))
		}
	}
	gitDir := filepath.Join(dir, filepath.FromSlash(r.Dir), ".git")
	// The path of the checkout's objects is a line of the alternates file.
	if !filepath.IsAbs(source) || filepath.Clean(source) != source || !filepath.IsAbs(dir) ||
		strings.ContainsAny(gitDir, "\n\r") {
		return fmt.Errorf("Give the private git source an absolute, clean path, and an absolute checkout on one line.\n"+
			"The paths are %s and %s.", integration.Printable(exports.Value(source, false)),
			integration.Printable(exports.Value(gitDir, false)))
	}
	if _, err := os.Lstat(source); !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("Give the private git source a path that does not exist yet.\nThe path is %s.",
			integration.Printable(exports.Value(source, false)))
	}
	ctx = hostgit.WithBase(ctx, proxygit.Env(base, nil))
	for _, p := range []string{gitDir, filepath.Join(gitDir, "objects")} {
		if fi, err := os.Lstat(p); err != nil || !fi.IsDir() {
			return fmt.Errorf("Fetch the repository again: its .git is not a folder with an objects folder.\n"+
				"Repository %s: %s is not a folder, or is a link.", shownPath(r.Path),
				integration.Printable(exports.Value(p, false)))
		}
	}
	scratch, err := runtemp.MkdirTemp("qory-source-")
	if err != nil {
		return local(err)
	}
	defer os.RemoveAll(scratch)
	view := filepath.Join(scratch, "view")
	if err := emptyGitDir(view, len(r.Commit), filepath.Join(gitDir, "objects")); err != nil {
		return local(err)
	}
	var missing []string
	for _, id := range ids {
		has, err := hasCommit(ctx, view, id)
		if err != nil {
			return sourceFailed(r, "the read of commit "+shortCommit(id)+" in the checkout", err)
		}
		if !has {
			missing = append(missing, id)
		}
	}
	if len(missing) > 0 {
		fetched, err := fetchByID(ctx, read, scratch, b.system, r, missing)
		if err != nil {
			return err
		}
		if err := addAlternate(view, filepath.Join(fetched, "objects")); err != nil {
			return local(err)
		}
	}
	if err := reviewcopy.CopyObjects(ctx, view, source, ids...); err != nil {
		// No run reads a source that has some of the commits.
		os.RemoveAll(source)
		return sourceFailed(r, "the copy of the commits by their ids", err)
	}
	return nil
}

// fetchByID fetches commits, by their ids at depth one, from the forge's copy of
// repository r on system into a new bare repository in scratch, through read, and returns
// the repository's folder.
func fetchByID(ctx context.Context, read proxygit.Proxy, scratch, system string, r WorkRepository, commits []string) (string, error) {
	fetched := filepath.Join(scratch, "fetched")
	if err := os.Mkdir(fetched, 0o700); err != nil {
		return "", local(err)
	}
	git := stepGit(&read, "")
	format := "sha1"
	if len(r.Commit) == 64 {
		format = "sha256"
	}
	if _, err := git(ctx, fetched, "init", "--quiet", "--bare", "--template=", "--object-format="+format); err != nil {
		return "", sourceFailed(r, "git init", err)
	}
	args := slices.Concat([]string{"fetch", "--quiet", "--no-tags", "--no-write-fetch-head", "--depth", "1", "--",
		repoURL(system, r.Path)}, commits)
	if _, err := git(ctx, fetched, args...); err != nil {
		return "", fmt.Errorf("Push the commit to the forge, or check that qory reads the repository there.\n"+
			"The fetch of commit %s of repository %s from %s failed: %s", shortCommit(commits[0]), shownPath(r.Path),
			shownPath(system), integration.Printable(exports.HideURLError(err).Error()))
	}
	return fetched, nil
}

// hasCommit reports whether the git folder gitDir has id as a commit.
func hasCommit(ctx context.Context, gitDir, id string) (bool, error) {
	c, err := hostgit.Isolated(ctx, gitDir, "--git-dir="+gitDir, "cat-file", "-e", id+"^{commit}")
	if err != nil {
		return false, err
	}
	// cat-file -e exits with a status for an id that is no commit here; the copy of the
	// commits later stops on one that it cannot read.
	err = c.Run()
	var ee *exec.ExitError
	if errors.As(err, &ee) && ee.Exited() {
		return false, nil
	}
	return err == nil, err
}

// emptyGitDir makes the git folder dir with an empty configuration, of the object format
// of ids of idLength characters, whose alternates are objects.
func emptyGitDir(dir string, idLength int, objects string) error {
	for _, sub := range []string{"objects/info", "objects/pack", "refs/heads"} {
		if err := os.MkdirAll(filepath.Join(dir, filepath.FromSlash(sub)), 0o700); err != nil {
			return err
		}
	}
	config := ""
	if idLength == 64 {
		config = "[core]\n\trepositoryformatversion = 1\n[extensions]\n\tobjectformat = sha256\n"
	}
	for name, text := range map[string]string{"config": config, "HEAD": "ref: refs/heads/main\n"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
			return err
		}
	}
	return addAlternate(dir, objects)
}

// addAlternate adds objects to the alternates of the git folder dir.
func addAlternate(dir, objects string) error {
	f, err := os.OpenFile(filepath.Join(dir, "objects", "info", "alternates"), os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.WriteString(objects + "\n"); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

// sourceFailed is the error of a step of [GitSource] for repository r that failed with
// err.
func sourceFailed(r WorkRepository, step string, err error) error {
	return fmt.Errorf("Fetch the repository again: the private git source of its steps failed.\n"+
		"Repository %s: %s failed: %s", shownPath(r.Path), step, integration.Printable(exports.HideURLError(err).Error()))
}
