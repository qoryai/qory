package preparation

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/qoryai/qory/internal/exports"
	"github.com/qoryai/qory/internal/hostgit"
	"github.com/qoryai/qory/internal/integration"
	"github.com/qoryai/qory/internal/proxygit"
)

// FetchHistory fetches into the shallow checkout of the repository r of b, in dir, the
// working folder, the history below r.Commit, step commits at a time, until each of commits
// is an ancestor of r.Commit there. It stops once it has fetched limit commits below
// r.Commit, or when a fetch adds none, at the start of the history. It returns the first of
// commits that is still no ancestor of r.Commit, "" when each one is. A commit that is no
// lowercase full id of the length of r.Commit is skipped: [GitSource] stops on it.
//
// Each fetch is a git fetch --deepen through read, of r.Commit, which the checkout has:
// git adds the commits below each shallow commit of the checkout. It fetches no other commit
// by its id, no tag, and writes no ref. The checkout stays shallow below the deepest commit
// that it reached. A checkout whose commits are each an ancestor already fetches nothing.
// Call it right after qory's fetch of the checkout, before the setup or a session can write
// to the checkout's .git.
func FetchHistory(ctx context.Context, dir string, base []string, b *WorkBranch, r WorkRepository,
	read proxygit.Proxy, step, limit int, commits ...string) (string, error) {
	ids := fullIDs(r, commits)
	if len(ids) == 0 {
		return "", nil
	}
	ctx = hostgit.WithBase(ctx, proxygit.Env(base, nil))
	git := stepGit(&read, "")
	repo := filepath.Join(dir, filepath.FromSlash(r.Dir))
	// outside is the first of ids that is no ancestor of r.Commit: one that the checkout
	// lacks, or one that it has on another line of history.
	outside := func() (string, error) {
		for _, id := range ids {
			if _, err := git(ctx, repo, "cat-file", "-e", id+"^{commit}"); err != nil {
				return id, nil
			}
			_, err := git(ctx, repo, "merge-base", "--is-ancestor", id, r.Commit)
			if ge := (*gitError)(nil); errors.As(err, &ge) && ge.exit == 1 {
				return id, nil
			}
			if err != nil {
				return "", historyFailed(r, "git merge-base of commit "+shortCommit(id)+" and commit "+shortCommit(r.Commit), err)
			}
		}
		return "", nil
	}
	// length is the number of commits of the history of r.Commit that the checkout has.
	length := func() (string, error) {
		out, err := git(ctx, repo, "rev-list", "--count", r.Commit)
		if err != nil {
			return "", historyFailed(r, "git rev-list below commit "+shortCommit(r.Commit), err)
		}
		return strings.TrimSpace(out), nil
	}
	missing, err := outside()
	if missing == "" || err != nil {
		return missing, err
	}
	had, err := length()
	if err != nil {
		return "", err
	}
	for fetched := 0; fetched < limit; {
		n := min(step, limit-fetched)
		if _, err := git(ctx, repo, "fetch", "--quiet", "--no-tags", "--no-write-fetch-head", "--deepen="+strconv.Itoa(n),
			"--", repoURL(b.system, r.Path), r.Commit); err != nil {
			return "", historyFailed(r, "git fetch below commit "+shortCommit(r.Commit)+" from "+shownPath(b.system), err)
		}
		fetched += n
		if missing, err = outside(); missing == "" || err != nil {
			return missing, err
		}
		has, err := length()
		if err != nil {
			return "", err
		}
		if has == had {
			break
		}
		had = has
	}
	return missing, nil
}

// fullIDs is the commits that are a lowercase full id of the length of r.Commit, each once.
func fullIDs(r WorkRepository, commits []string) []string {
	var ids []string
	for _, id := range commits {
		if CommitID(id) && strings.ToLower(id) == id && len(id) == len(r.Commit) && !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	return ids
}

// MergeBasesWith is the merge bases of tip and each of commits in the checkout of the repository
// r of b, in dir, the working folder: for a commit of the branch, each commit where the branch
// met its base at that time, when tip is the branch's base now. The checkout must have tip and
// commits, and r.Commit must have each of them as an ancestor. When the checkout lacks the
// history between them, it is fetched as [MergeBase] fetches it, through read. A commit with no
// common history with tip, or whose history does not reach it, adds none, and neither does one
// that is no full id, as in [FetchHistory]. Call it when [FetchHistory] may be called.
func MergeBasesWith(ctx context.Context, dir string, base []string, b *WorkBranch, r WorkRepository,
	read proxygit.Proxy, tip string, commits ...string) ([]string, error) {
	ctx = hostgit.WithBase(ctx, proxygit.Env(base, nil))
	h := &mergeHistory{read: stepGit(&read, ""), dir: filepath.Join(dir, filepath.FromSlash(r.Dir), ".git"), url: repoURL(b.system, r.Path)}
	var out []string
	for _, commit := range fullIDs(r, commits) {
		bases, err := h.deepen(ctx, r.Commit, commit, tip)
		if se := (*shallowError)(nil); errors.As(err, &se) {
			continue
		}
		if err != nil {
			return nil, historyFailed(r, "git merge-base of commit "+shortCommit(commit)+" and commit "+shortCommit(tip), err)
		}
		out = append(out, bases...)
	}
	return out, nil
}

// historyFailed is the error of [FetchHistory] and [MergeBasesWith] for the repository r, whose git command what
// failed with err.
func historyFailed(r WorkRepository, what string, err error) error {
	return fmt.Errorf("Take the work item in again: the fetch of the history of repository %s failed.\n  %s failed: %s",
		shownPath(r.Path), what, integration.Printable(exports.HideURLError(err).Error()))
}
