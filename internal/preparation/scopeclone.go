package preparation

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/qoryai/qory/internal/checkout"
	"github.com/qoryai/qory/internal/exports"
	"github.com/qoryai/qory/internal/hostgit"
	"github.com/qoryai/qory/internal/integration"
	"github.com/qoryai/qory/internal/proxygit"
)

// localFetch are the options of the one git of [ScopeClone] that fetches from the
// repository's folder: a local path, which [protocols] turns off for every other git. The
// check of the folder's .git in [Push] runs before it and must stay there.
var localFetch = []string{"-c", "protocol.file.allow=always"}

// ScopeClone makes a fresh clone of the commits of r, the repository in folder, at clone,
// a path that does not exist yet: a new repository with no template, so no hook, into
// which git fetches head alone, by its id, with no tag and no ref, and checks it out
// detached. It holds no ref of folder, such as a remote branch that the agent wrote, and
// its configuration is git init's. When r has a merge-start commit, see
// [WorkBranch.MergeStart], the fetch takes it too, by the id that qory recorded, and the clone
// has it at [MergeStartRef]. It stops when head does not descend from r's
// [WorkRepository.Commit]. base is the environment git starts from, as [Push] takes it.
// An error is the cause alone, a [Refusal] for what the commits have.
func ScopeClone(ctx context.Context, base []string, folder, clone string, r WorkRepository, head string) error {
	ctx = hostgit.WithBase(ctx, proxygit.Env(base, nil))
	git := stepGit(noRemote, "")
	format, err := git(ctx, folder, "rev-parse", "--show-object-format")
	if err != nil {
		return cloneFailed("the read of the object format of the repository", err)
	}
	if err := os.Mkdir(clone, 0o700); err != nil {
		return fmt.Errorf("making the folder of the clone failed: %w", exports.HideError(err))
	}
	if _, err := git(ctx, clone, "init", "--quiet", "--template=", "--object-format="+strings.TrimSpace(format)); err != nil {
		return cloneFailed("git init", err)
	}
	fetch := hostRunnerOf(noRemote, true, slices.Concat(noMaintenance, localFetch), "", []string{ceiling(clone)})
	wants := []string{head}
	if r.conflict.start != "" {
		wants = append(wants, r.conflict.start)
	}
	if _, err := fetch(ctx, clone, slices.Concat([]string{"fetch", "--quiet", "--no-tags", "--no-write-fetch-head", "--update-shallow", "--", folder}, wants)...); err != nil {
		return cloneFailed("the fetch of commit "+shortCommit(head), err)
	}
	if r.conflict.start != "" {
		if _, err := git(ctx, clone, "update-ref", MergeStartRef, r.conflict.start); err != nil {
			return cloneFailed("the ref of commit "+shortCommit(r.conflict.start), err)
		}
	}
	if _, err := git(ctx, clone, "checkout", "--quiet", "--detach", head); err != nil {
		return cloneFailed("the checkout of commit "+shortCommit(head), err)
	}
	// The fetch brings head's history alone, so a start that is not in it is no commit here.
	notAfter := &Refusal{cause: fmt.Sprintf("commit %s does not descend from commit %s, where the session started", shortCommit(head), shortCommit(r.Commit))}
	if _, err := git(ctx, clone, "cat-file", "-e", r.Commit+"^{commit}"); err != nil {
		return notAfter
	}
	_, err = git(ctx, clone, "merge-base", "--is-ancestor", r.Commit, head)
	if ge := (*gitError)(nil); errors.As(err, &ge) && ge.exit == 1 {
		return notAfter
	}
	if err != nil {
		return cloneFailed("the check that commit "+shortCommit(head)+" descends from commit "+shortCommit(r.Commit), err)
	}
	return nil
}

// SessionClone is [ScopeClone] of the head of r, the repository in folder, while its session
// runs: the check of folder's .git that [Push] runs comes first, as before every fetch from
// the folder, then git reads the head. base is the environment git starts from. An error is
// the cause alone, a [Refusal] for what the folder or the commits have.
//
// shortcut: the session can still write folder, so the check holds at the moment of the
// check alone; the agent's file tools cannot write a git folder, and the code that its
// checks script runs can. Replace it when those tries run in step containers.
func SessionClone(ctx context.Context, base []string, folder, clone string, r WorkRepository) error {
	ctx = hostgit.WithBase(ctx, proxygit.Env(base, nil))
	if err := safeAfterRun(ctx, folder); err != nil {
		return cloneStop(err)
	}
	return MemberClone(ctx, base, folder, clone, r)
}

// MemberClone is [SessionClone] for folder, a member's checkout, without the check of its
// .git: that has the settings of the member, and can be a file, as in a worktree. git starts
// no program that a repository's settings name for the reads here.
func MemberClone(ctx context.Context, base []string, folder, clone string, r WorkRepository) error {
	ctx = hostgit.WithBase(ctx, proxygit.Env(base, nil))
	head, err := stepGit(noRemote, "")(ctx, folder, "rev-parse", "--verify", "HEAD")
	if err != nil {
		return cloneFailed("the read of the head", err)
	}
	return ScopeClone(ctx, base, folder, clone, r, strings.TrimSpace(head))
}

// StartClone is [ScopeClone] of the start commit of r, [WorkRepository.Commit], the
// repository in folder, at rel, a slash path in top, a clone that qory made and that no
// other process writes, for a read target, which no push moves. folder is the working
// folder root or a folder under it. For a folder under root, [NoLinkTo] comes first, as
// [readsAhead] checks the same folders: a link on the way would take the fetch outside the
// working folder. Then comes the check of folder's .git that [Push] runs, as before every
// fetch from the folder. It makes the folders of rel that top does not have; one that top
// has as a link or a file, such as one that the clone's commit has, is an error, so the
// clone stays in top. base is the environment git starts from. An error is the cause alone,
// a [Refusal] for what the folders or the commits have.
//
// shortcut: the session can still write root when the push check of a lock type calls this,
// so both checks hold at their moment alone, as in [SessionClone]. Replace it when those
// tries run in step containers.
func StartClone(ctx context.Context, base []string, root, folder, top, rel string, r WorkRepository) error {
	return cloneIn(ctx, base, root, folder, top, rel, r, false, safeAfterRun)
}

// HeadCloneIn is [StartClone] of the head of folder, which git reads after the check of
// folder's .git, as in [SessionClone]: for the folder of a listed change request, which the
// session writes and a push moves. A head that does not descend from r's start is an error.
//
// shortcut: the session can still write folder while qory reads its head, as in
// [SessionClone]. Replace it when those tries run in step containers.
func HeadCloneIn(ctx context.Context, base []string, root, folder, top, rel string, r WorkRepository) error {
	return cloneIn(ctx, base, root, folder, top, rel, r, true, safeAfterRun)
}

// MemberCloneIn is [HeadCloneIn] without the check of folder's .git, as [MemberClone] is
// [SessionClone] without it.
func MemberCloneIn(ctx context.Context, base []string, root, folder, top, rel string, r WorkRepository) error {
	return cloneIn(ctx, base, root, folder, top, rel, r, true, func(context.Context, string) error { return nil })
}

// CheckoutClone is [StartClone] for a checkout of the member at folder, under root: git takes
// from it the objects alone, as [ScopeClone] does, so its configuration is the member's, and
// it can be a linked worktree.
func CheckoutClone(ctx context.Context, base []string, root, folder, top, rel string, r WorkRepository) error {
	if err := noLinkTo(root, folder); err != nil {
		return cloneStop(err)
	}
	return cloneAt(ctx, base, folder, top, rel, r, r.Commit)
}

// cloneIn is [StartClone], or [HeadCloneIn] when head is true, with check as the check of folder's
// .git.
func cloneIn(ctx context.Context, base []string, root, folder, top, rel string, r WorkRepository, head bool, check func(ctx context.Context, dir string) error) error {
	ctx = hostgit.WithBase(ctx, proxygit.Env(base, nil))
	if folder != root {
		if err := noLinkTo(root, folder); err != nil {
			return cloneStop(err)
		}
	}
	if err := check(ctx, folder); err != nil {
		return cloneStop(err)
	}
	commit := r.Commit
	if head {
		out, err := stepGit(noRemote, "")(ctx, folder, "rev-parse", "--verify", "HEAD")
		if err != nil {
			return cloneFailed("the read of the head", err)
		}
		commit = strings.TrimSpace(out)
	}
	return cloneAt(ctx, base, folder, top, rel, r, commit)
}

// cloneAt is [ScopeClone] of commit at rel in top, for [StartClone] after its checks of folder.
func cloneAt(ctx context.Context, base []string, folder, top, rel string, r WorkRepository, commit string) error {
	names := strings.Split(path.Clean(rel), "/")
	if path.IsAbs(rel) || slices.Contains(names, "..") || slices.Contains(names, ".") {
		return fmt.Errorf("the folder %s of repository %s is not in the clone", exports.Value(rel, false), ShownPath(r.Path))
	}
	at := top
	for i := range len(names) - 1 {
		at = filepath.Join(at, names[i])
		info, err := os.Lstat(at)
		if errors.Is(err, fs.ErrNotExist) {
			if err := os.Mkdir(at, 0o700); err != nil {
				return fmt.Errorf("making the folder of the clone failed: %w", exports.HideError(err))
			}
			continue
		}
		if err != nil {
			return fmt.Errorf("reading the folder of the clone failed: %w", exports.HideError(err))
		}
		if !info.IsDir() {
			return &Refusal{cause: fmt.Sprintf("the commit has %s as a link or a file, where qory places repository %s",
				exports.Value(path.Join(names[:i+1]...), false), ShownPath(r.Path)), inTop: true}
		}
	}
	return ScopeClone(ctx, base, folder, filepath.Join(top, filepath.FromSlash(path.Clean(rel))), r, commit)
}

// Refusal is an error of [ScopeClone], [SessionClone], [StartClone] and [HeadCloneIn] for
// what the folder or the commits have, which a new try does not change: a stop of the check
// of the folder, see [safeAfterRun], a link on the way to the folder, a head that does not
// descend from the start, or a commit that has a link or a file where qory places a
// repository. Its text is the cause alone. Any other error of theirs is a failure to read or
// write, such as git that could not run.
type Refusal struct {
	cause string
	inTop bool
}

func (r *Refusal) Error() string { return r.cause }

// InTop reports whether the cause is in the clone that [StartClone] and [HeadCloneIn] place
// the repository in, top, not in the repository: a commit that has a link or a file where
// qory places it.
func (r *Refusal) InTop() bool { return r.inTop }

// cloneStop is err, a stop of [safeAfterRun] or [noLinkTo], with the cause alone: a
// [Refusal] for what the folder has, and a plain error when git or a read failed.
func cloneStop(err error) error {
	var unsafe *unsafeError
	if errors.As(err, &unsafe) && unsafe.line.text != textLocal && unsafe.line.text != textGitFailed {
		return &Refusal{cause: unsafe.cause}
	}
	return errors.New(unsafeCause(err))
}

// cloneFailed is the cause of a step of [ScopeClone] that failed with err.
func cloneFailed(step string, err error) error {
	return fmt.Errorf("%s failed: %s", step, integration.Printable(exports.HideURLError(err).Error()))
}

// ChangedPath is the first path outside .qory/ that a commit from r's [WorkRepository.Commit],
// not included, to head changes in the repository at dir, oldest commit first, with that
// commit; both "" when no commit changes such a path. A commit of the history of a base version
// that [MergeBase] merged or tried to merge is not one of them. A merge counts by its change
// from each parent, so a merge that takes a file back to an older version counts too. After a
// merge with conflicts, see [WorkBranch.MergeStart], a commit whose parents are the draft's
// head, the merge-start commit's first parent, and the base version, in that order, as qory
// makes the merge, counts from the merge-start commit, by the id that qory recorded, so the
// base's changes do not count and the session's do; so does a commit that qory made of a
// resolution that still had the conflict markers, on the draft's head. A commit whose parents
// are such a commit of a resolution and the base version, in that order, counts from that
// commit, which has the base's changes already, so a change that takes them back out counts.
// Any other commit with the base version as a parent counts from each of its parents, the base
// version among them: it can count the base's changes, but hides none, not even a change that
// takes the base's changes back out. Any other commit of a resolution counts from its parent.
// A commit with no parent is an error.
func ChangedPath(ctx context.Context, base []string, dir string, r WorkRepository, head string) (commit, path string, err error) {
	return changedPath(ctx, base, dir, r, head, func(path string) bool { return !inQory(path) })
}

// ChangedPaths returns each path that a commit of [ChangedPath] changes, those of .qory/ too,
// in the order of the commits.
func ChangedPaths(ctx context.Context, base []string, dir string, r WorkRepository, head string) (paths []string, err error) {
	_, _, err = changedPath(ctx, base, dir, r, head, func(path string) bool {
		if !slices.Contains(paths, path) {
			paths = append(paths, path)
		}
		return false
	})
	return paths, err
}

// inQory reports whether path is in .qory/.
func inQory(path string) bool { return strings.HasPrefix(path, checkout.Dir+"/") }

// changedPath is [ChangedPath] for the paths that counts counts.
func changedPath(ctx context.Context, base []string, dir string, r WorkRepository, head string, counts func(path string) bool) (commit, path string, err error) {
	ctx = hostgit.WithBase(ctx, proxygit.Env(base, nil))
	git := stepGit(noRemote, "")
	// Each commit, once per parent for a merge and first-parent first, is
	// \x01<commit>\x02<parents>\x00, then a status letter and a path for each path it changes,
	// each ended by \x00. A path is read by its place after a status, so no byte in a path can
	// pass for a commit.
	args := slices.Concat([]string{"-c", "core.quotePath=false", "log", "--reverse", "-m", "--no-renames", "--ignore-submodules=none", "--name-status", "-z",
		"--format=%x01%H%x02%P", head, "^" + r.Commit}, excluded(presentCommits(ctx, git, dir, r.baseVersions())), []string{"--"})
	out, err := git(ctx, dir, args...)
	if err != nil {
		return "", "", cloneFailed("the list of the commits and their paths", err)
	}
	if out == "" {
		return "", "", nil
	}
	bringsIn, err := bringsBaseIn(ctx, git, dir, r.conflict)
	if err != nil {
		return "", "", err
	}
	// skip is whether the paths that follow do not count: those of a commit that brings the base
	// in, which counts from the commits that bringsIn names, read apart.
	skip := false
	fields := strings.Split(strings.TrimSuffix(out, "\x00"), "\x00")
	for i := 0; i < len(fields); i++ {
		field := strings.TrimPrefix(fields[i], "\n")
		if header, ok := strings.CutPrefix(field, "\x01"); ok {
			c, parents, _ := strings.Cut(header, "\x02")
			if parents == "" {
				return "", "", fmt.Errorf("commit %s has no parent, so qory cannot list the paths it changes", shortCommit(c))
			}
			// git lists a merge once per parent, in no order to rely on.
			again := c == commit
			from := bringsIn(c, strings.Fields(parents))
			commit, skip = c, from != nil
			for _, f := range from {
				if again {
					break
				}
				if p, err := firstChanged(ctx, git, dir, f, c, counts); err != nil || p != "" {
					return c, p, err
				}
			}
			continue
		}
		if commit == "" || len(field) != 1 || i+1 == len(fields) {
			return "", "", fmt.Errorf("the list of the paths of the commits has an unknown line: %s", exports.Value(fields[i], false))
		}
		i++
		if !skip && counts(fields[i]) {
			return commit, fields[i], nil
		}
	}
	return "", "", nil
}

// bringsBaseIn is, for a commit with parents in the repository at dir that brings the base of c
// in, with c.base as a parent or as a commit of c.kept, the commits it counts from, see
// [ChangedPath]: the merge-start commit when its parents are the merge-start commit's first
// parent, the draft's head, and c.base, in that order, or the draft's head alone for a commit
// of c.kept, as qory makes them; the commit of c.kept when its parents are that commit and
// c.base, in that order; and each of its parents otherwise, c.base among them. It is nil for
// any other commit.
func bringsBaseIn(ctx context.Context, git gitRunner, dir string, c mergeConflict) (func(commit string, parents []string) []string, error) {
	if c.start == "" {
		return func(string, []string) []string { return nil }, nil
	}
	out, err := git(ctx, dir, "rev-parse", "--verify", c.start+"^1")
	if err != nil {
		return nil, cloneFailed("the first parent of the merge start", err)
	}
	draft, kept := strings.TrimSpace(out), strings.Fields(c.kept)
	return func(commit string, parents []string) []string {
		switch {
		case !slices.Contains(parents, c.base) && !slices.Contains(kept, commit):
			return nil
		// The two commits that qory makes on the draft's head: the merge, and one of a
		// resolution that still had the conflict markers.
		case slices.Equal(parents, []string{draft, c.base}), slices.Equal(parents, []string{draft}):
			return []string{c.start}
		// The merge on a commit of a resolution that still had the markers, as qory makes it
		// when a later session ends the merge: that commit has the base's changes already.
		case len(parents) == 2 && parents[1] == c.base && slices.Contains(kept, parents[0]):
			return parents[:1]
		}
		return parents
	}, nil
}

// firstChanged is the first path that counts counts in which the trees of the commits from and
// to of the repository at dir differ, "" for none.
func firstChanged(ctx context.Context, git gitRunner, dir, from, to string, counts func(path string) bool) (string, error) {
	out, err := git(ctx, dir, "-c", "core.quotePath=false", "diff-tree", "-r", "--no-renames", "--ignore-submodules=none", "--name-only", "-z", from, to, "--")
	if err != nil {
		return "", cloneFailed("the list of the paths of commit "+shortCommit(to)+" from the merge start", err)
	}
	for _, p := range strings.Split(out, "\x00") {
		if p != "" && counts(p) {
			return p, nil
		}
	}
	return "", nil
}
