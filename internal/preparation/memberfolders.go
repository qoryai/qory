package preparation

import (
	"cmp"
	"context"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/qoryai/qory/internal/checkout"
	"github.com/qoryai/qory/internal/hostgit"
)

// textMemberFolders is the text of [ErrMemberFolders].
const textMemberFolders = "Move .qory/change-requests away, then take it again: qory clones change requests there."

// ErrMemberFolders is something in [ChangeRequests] that qory did not put there.
var ErrMemberFolders = errors.New(textMemberFolders)

// MemberFolder is the checkout in dir, the folder of a change request in the checkout of a member
// at root. The error is one of [fs.ErrNotExist] for no folder, and [ErrMemberFolders] for one that
// is no checkout.
func MemberFolder(root, dir string) (checkout.Place, error) {
	at := filepath.Join(root, filepath.FromSlash(dir))
	if err := noLinkTo(root, at); err != nil {
		if _, statErr := os.Lstat(at); errors.Is(statErr, fs.ErrNotExist) {
			return checkout.Place{}, statErr
		}
		return checkout.Place{}, ErrMemberFolders
	}
	place, err := checkout.PlaceOf(at)
	if err == nil && place.Root != at {
		err = ErrMemberFolders
	}
	return place, err
}

// FolderAsMember is [SwitchAsMember] for l, a change request of the target at that has a folder
// of its own in the checkout of the member at root: it clones the repository of l there with the
// member's git and sign-in, on the branch of l. A clone that is there is switched as the checkout
// is, so it loses no work of the member, and a filter that it requires is an error. The caller has
// checked that it has no changes.
//
// from is the remote of the checkout that is at's repository, and at.Branch has been through
// SwitchAsMember. base is that of the branch, nil for none. pushes and note are as there.
func FolderAsMember(ctx context.Context, root string, from MemberRemote, cache string, at Target, l Listed, pushes func() (bool, error)) (r WorkRepository, base *BranchBase, note string, err error) {
	ctx = hostgit.FromRoot(ctx)
	dir := filepath.Join(root, filepath.FromSlash(l.Dir))
	place, err := MemberFolder(root, l.Dir)
	fresh := errors.Is(err, fs.ErrNotExist)
	if fresh {
		// A stop on the way leaves no half of a clone in dir.
		half := filepath.Join(filepath.Dir(dir), ".new")
		defer os.RemoveAll(half)
		place, err = emptyClone(ctx, root, half)
	} else if err == nil {
		err = noRequiredFilter(place, textMemberRequired)
	}
	if err != nil {
		return r, nil, "", err
	}
	c, err := openMemberCheckout(ctx, place, from.Of(l.Path), place.Root, cache)
	if err != nil {
		return r, nil, "", err
	}
	defer c.close()
	heads, defaultBranch, err := c.connect(ctx, at.System, l.Path)
	if err != nil {
		return r, nil, "", err
	}
	if l.Grouped {
		if err := protectedBranch(changeRequestWhat(l), l.WritePath, defaultBranch, nil); err != nil {
			return r, nil, "", unreadTarget(err)
		}
	}
	target, head := heads[defaultBranch], heads[l.WritePath]
	r = listedRepository(l, target, defaultBranch, head)
	start, merges, base, err := c.startAndBase(ctx, at.Branch, r, target, heads)
	if err != nil {
		return r, nil, "", err
	}
	if fresh {
		for _, set := range []string{strings.TrimPrefix(c.remote[1], "remote."), "origin.fetch=+refs/heads/*:refs/remotes/origin/*"} {
			key, value, _ := strings.Cut(set, "=")
			if _, err := c.git(ctx, "config", "remote."+key, value); err != nil {
				return r, nil, "", notSwitched(err)
			}
		}
	}
	newest := func() (string, error) { return c.newestBase(ctx, r, heads, merges) }
	mine, err := c.switchTo(ctx, r.Ref, start, head, c.cancelled(ctx, at, r), newest, func(memberCommits) (bool, error) { return pushes() })
	if err != nil {
		return r, nil, "", err
	}
	r.New = r.Grouped && head == ""
	r.Commit, r.Start = start, start
	if mine.commit != "" {
		if base, note, err = c.goOn(ctx, &r, mine, head); err != nil {
			return r, nil, "", err
		}
	}
	if r.New {
		// The branch is not at the server yet: without this, its start looks like the member's work.
		c.follow(ctx, cmp.Or(BaseOf(r), defaultBranch), start, false)
	}
	if fresh {
		if err := os.Rename(place.Root, dir); err != nil {
			return r, nil, "", noFiles(err)
		}
	}
	return r, base, note, nil
}

// AuthorAsMember gives the clone at folder, one of [FolderAsMember], the author of the checkout of
// the member at place: git sees only the member's own configuration there, not that of the checkout.
// With no author in either, a commit in the clone fails, where git would make one up from the names
// of the user and the computer.
func AuthorAsMember(ctx context.Context, place, folder checkout.Place) error {
	ctx = hostgit.FromRoot(ctx)
	in := func(place checkout.Place) func(args ...string) (string, error) {
		c := &memberCheckout{place: place, dir: place.Root}
		return func(args ...string) (string, error) { return c.git(ctx, args...) }
	}
	err := hostgit.CopyIdentity(in(place), in(folder))
	if err == nil {
		_, err = in(folder)("config", "user.useConfigOnly", "true")
	}
	if err != nil {
		return notSwitched(err)
	}
	return nil
}

// FolderWork is the repository of the clone in dir, a folder of [FolderAsMember] or one that was
// moved, in the checkout of a member at root. work is whether the clone has changes that no commit
// has, or commits that were not at its remote when its refs were last set, without the merges of
// qory at the end of its branch.
func FolderWork(ctx context.Context, root, dir string) (repository string, work bool, err error) {
	place, err := MemberFolder(root, dir)
	if err != nil {
		return "", false, err
	}
	remotes, err := MemberRemotes(ctx, place)
	if err != nil || len(remotes) == 0 {
		return "", false, err
	}
	files, _, err := place.Uncommitted()
	if err != nil {
		return "", false, err
	}
	c := &memberCheckout{place: place, dir: place.Root}
	ctx = hostgit.FromRoot(ctx)
	tip, err := c.beforeMerges(ctx, "HEAD")
	if err != nil {
		return "", false, err
	}
	args := []string{"rev-list", "--max-count=1", tip}
	if on, err := c.git(ctx, "symbolic-ref", "--quiet", "--short", "HEAD"); err == nil {
		args = append(args, "--exclude="+strings.TrimSpace(on))
	}
	commit, err := c.git(ctx, append(args, "--branches", "--not", "--remotes", "--")...)
	return remotes[0].Path, len(files) > 0 || commit != "", err
}

// emptyClone makes a repository with no commit at dir, in the checkout of a member at root, in
// place of what is there.
func emptyClone(ctx context.Context, root, dir string) (checkout.Place, error) {
	none, parent := checkout.Place{}, filepath.Dir(dir)
	if err := os.MkdirAll(parent, 0o700); err != nil {
		return none, noFiles(err)
	}
	if err := noLinkTo(root, parent); err != nil {
		return none, ErrMemberFolders
	}
	if err := errors.Join(os.RemoveAll(dir), os.Mkdir(dir, 0o700)); err != nil {
		return none, noFiles(err)
	}
	_, err := runGit(ctx, nil, func(ctx context.Context) (*exec.Cmd, error) {
		return hostgit.Isolated(ctx, dir, "init", "--quiet", "--template=")
	}, "init")
	if err != nil {
		return none, notSwitched(err)
	}
	return checkout.PlaceOf(dir)
}

// InMember is r, the repository of a folder of [FolderAsMember], with its base, nil for none, and
// the merge-start commit of the merge that is open in it, "" for none: a state on the disk has
// neither.
func (r WorkRepository) InMember(base *BranchBase, mergeStart string) WorkRepository {
	r.base, r.conflict.start = BranchBase{}, mergeStart
	if base != nil {
		r.base = *base
	}
	return r
}
