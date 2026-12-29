package preparation

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/qoryai/qory/internal/checkout"
	"github.com/qoryai/qory/internal/exports"
	"github.com/qoryai/qory/internal/hostgit"
	"github.com/qoryai/qory/internal/integration"
	"github.com/qoryai/qory/internal/proxygit"
)

// ChangeRequests is the folder, relative to the working folder, that the folder of each
// listed change request other than the working folder's is under, at its [Listed.Name].
const ChangeRequests = ".qory/change-requests"

// changeRequestsExclude keeps [ChangeRequests] out of the run repository's git status.
const changeRequestsExclude = "/" + ChangeRequests + "/"

// The words of the change requests of a run. Each is one format string.
const (
	textBadBranchName      = "qory run: Ask the instance admin of Qory Apiary to fix change request %[1]s: %[2]s %[3]s is no branch name."
	textBadPlace           = "qory run: Ask the instance admin of Qory Apiary to fix write_place: ref %s is no branch name."
	textPlaceNotQory       = "qory run: Ask the instance admin of Qory Apiary to fix %[1]s: branch %[2]s does not start with qory/."
	textPlaceIsBase        = "qory run: Ask the instance admin of Qory Apiary to fix %[1]s: qory does not write to %[2]s, a branch that changes merge into."
	textNoListedBranch     = "qory run: Push branch %[1]s of %[2]s again, or take change request %[3]s out of the run: the branch is gone."
	textNoListedHead       = "qory run: qory could not read branch %[1]s of %[2]s: %[3]s"
	textDifferentBases     = "qory run: no base merged into %[1]s: its change requests have different bases."
	textKeptChangeRequests = "qory run: Remove .qory/change-requests from the repository: qory clones change requests there."
)

// Listed is the folder of a change request that the run documents list: the run works on
// its branch there and pushes to it alone.
type Listed struct {
	// Name is the folder's name, made from the change request's collection and ref; Ref
	// the change request's ref, as a line shows the change request.
	Name, Ref string
	// Path is the repository's path on the run's system.
	Path string
	// Dir is "." for the working folder, else [ChangeRequests]/Name.
	Dir string
	// WritePath is the branch. BaseRefs is the base_ref of each change request of the
	// folder, "" for one with none, which merges the default branch.
	WritePath string
	BaseRefs  []string
	// Collection is the collection of the folder's change requests. Grouped is set when
	// each of them has the why grouped and WritePath starts with [BranchPrefix]: the branch
	// is one that qory alone writes, so a run creates it from its base when it is not at the
	// forge, and [protectedBranch] checks it. A grouped change request on another branch is on
	// a person's branch, and its folder has no Grouped.
	Collection string
	Grouped    bool
}

// base is the branch that the folder of l merges: its change requests' base_ref, with
// defaultBranch for one that has none. Bases that differ are no base: noBase.
func (l Listed) base(defaultBranch string) (base string, noBase bool) {
	for i, ref := range l.BaseRefs {
		ref = cmp.Or(ref, defaultBranch)
		if i > 0 && ref != base {
			return "", true
		}
		base = ref
	}
	return base, false
}

// checkBranchNames stops on a write_path or base_ref of listed that git does not take as a
// branch name, before any other git sees it: one that starts with "-", is HEAD, or fails
// git check-ref-format for refs/heads/<name>, which takes no @{-N} and no option.
func checkBranchNames(ctx context.Context, git gitRunner, dir string, listed []Listed) error {
	for _, l := range listed {
		names := [][2]string{{"write_path", l.WritePath}}
		for _, ref := range l.BaseRefs {
			if ref != "" {
				names = append(names, [2]string{"base_ref", ref})
			}
		}
		for _, n := range names {
			bad := n[1] == "" || strings.HasPrefix(n[1], "-") || n[1] == "HEAD"
			if !bad {
				_, err := git(ctx, dir, "check-ref-format", "refs/heads/"+n[1])
				bad = err != nil
			}
			if bad {
				return fmt.Errorf(textBadBranchName, shownPath(l.Ref), n[0], shownPath(n[1]))
			}
		}
	}
	return nil
}

// placeWhat is the run's write place as a line of [checkPlace] names it.
const placeWhat = "write_place"

// changeRequestWhat is the change request of l as a line of [protectedBranch] names it.
func changeRequestWhat(l Listed) string { return "change request " + shownPath(l.Ref) }

// checkGrouped stops on the write_path of each grouped folder of listed that
// [protectedBranch] refuses, before any git reads it: the default branch is checked once the
// folder's clone has read it.
func checkGrouped(listed []Listed) error {
	for _, l := range listed {
		if !l.Grouped {
			continue
		}
		if err := protectedBranch(changeRequestWhat(l), l.WritePath, "", listed); err != nil {
			return err
		}
	}
	return nil
}

// checkPlace stops on place, the run's write place, before any other git sees it: one that
// starts with "-", is HEAD, fails git check-ref-format for refs/heads/<place>, does not start
// with [BranchPrefix], or is a base_ref of listed. [protectedBranch] checks it against the
// default branch once the fetch has read it. An empty place is a branch with no write place,
// which only a test makes: the caller stops a run whose documents have none.
func checkPlace(ctx context.Context, git gitRunner, dir, place string, listed []Listed) error {
	if place == "" {
		return nil
	}
	bad := strings.HasPrefix(place, "-") || place == "HEAD"
	if !bad {
		_, err := git(ctx, dir, "check-ref-format", "refs/heads/"+place)
		bad = err != nil
	}
	if bad {
		return fmt.Errorf(textBadPlace, shownPath(place))
	}
	return protectedBranch(placeWhat, place, "", listed)
}

// protectedBranch stops on ref, a branch that qory alone writes, named what in the line: one
// that does not start with [BranchPrefix], or that is defaultBranch or a base_ref of listed,
// a branch that changes merge into. An empty defaultBranch is none.
func protectedBranch(what, ref, defaultBranch string, listed []Listed) error {
	if !strings.HasPrefix(ref, BranchPrefix) {
		return fmt.Errorf(textPlaceNotQory, what, shownPath(ref))
	}
	isBase := ref == defaultBranch
	for _, l := range listed {
		isBase = isBase || slices.Contains(l.BaseRefs, ref)
	}
	if isBase {
		return fmt.Errorf(textPlaceIsBase, what, shownPath(ref))
	}
	return nil
}

// fetchListed fetches the head of the branch of l at the forge, read through git, into the
// repository at dest by its id at depth one, and returns it. A branch that is not there
// stops the run: a person's branch is never created. A grouped folder starts at the head
// that Qory Apiary recorded for its place in b, when there is one, see
// [WorkBranch.placeHead]: the push stops when the branch is at another head. A grouped
// folder's branch with no recorded head that is not there returns "", and the caller starts
// the folder at its base.
func fetchListed(ctx context.Context, git gitRunner, dest, system string, l Listed, b *WorkBranch) (string, error) {
	head, err := remoteHead(ctx, git, dest, system, l.Path, l.WritePath)
	if err != nil {
		return "", fmt.Errorf(textNoListedHead, shownPath(l.WritePath), shownPath(l.Path), integration.Printable(exports.HideURLError(err).Error()))
	}
	if l.Grouped {
		if recorded := b.placeHead(l.Path, l.Collection, l.WritePath); recorded != "" {
			head = recorded
		}
	}
	if head == "" && l.Grouped {
		return "", nil
	}
	if head == "" {
		return "", fmt.Errorf(textNoListedBranch, shownPath(l.WritePath), shownPath(l.Path), shownPath(l.Ref))
	}
	if _, err := git(ctx, dest, "fetch", "--quiet", "--depth", "1", "origin", "--", head); err != nil {
		var ge *gitError
		if errors.As(err, &ge) && proxygit.NotOurRef.MatchString(ge.line) {
			return "", branchNoCommit(l.Path, system, head, ge.line)
		}
		return "", notAtCommit(l.Path, system, head, err)
	}
	return head, nil
}

// listedRepository is the [WorkRepository] of l, a folder other than the working folder,
// cloned at dest, whose default branch's head is commit: [Switch] checks out head there.
func listedRepository(l Listed, commit, defaultBranch, head string) WorkRepository {
	base, noBase := l.base(defaultBranch)
	return WorkRepository{Path: l.Path, Dir: l.Dir, Commit: commit, DefaultBranch: defaultBranch, Ref: l.WritePath, BaseRef: base,
		Listed: true, NoBase: noBase, Name: l.Name, Grouped: l.Grouped, Collection: l.Collection, listedHead: head}
}

// fetchListedFolders clones each folder of listed other than the working folder, under
// [ChangeRequests] in dir, at depth one, and fetches the head of its branch, see
// [fetchListed]. It appends each to b.Repositories, and prints [textDifferentBases] for a
// folder with no base.
func fetchListedFolders(ctx context.Context, git gitRunner, dir, system string, listed []Listed, b *WorkBranch, report io.Writer) error {
	if !slices.ContainsFunc(listed, func(l Listed) bool { return l.Dir != "." }) {
		return nil
	}
	if fi, err := os.Lstat(filepath.Join(dir, checkout.Dir)); err == nil && !fi.IsDir() {
		return errors.New(textQoryReads)
	} else if err != nil && !errors.Is(err, os.ErrNotExist) {
		return local(err)
	}
	if _, err := os.Lstat(filepath.Join(dir, filepath.FromSlash(ChangeRequests))); err == nil {
		return errors.New(textKeptChangeRequests)
	} else if !errors.Is(err, os.ErrNotExist) {
		return local(err)
	}
	if err := exclude(ctx, git, dir, changeRequestsExclude); err != nil {
		return err
	}
	for _, l := range listed {
		if l.Dir == "." {
			continue
		}
		dest := filepath.Join(dir, filepath.FromSlash(l.Dir))
		if _, err := git(ctx, dir, "clone", "--quiet", "--depth", "1", "--", repoURL(system, l.Path), dest); err != nil {
			return notFetched(l.Path, system, err)
		}
		defaultBranch := cloneBranch(ctx, git, dest)
		if l.Grouped {
			if err := protectedBranch(changeRequestWhat(l), l.WritePath, defaultBranch, nil); err != nil {
				return err
			}
		}
		head, err := fetchListed(ctx, git, dest, system, l, b)
		if err != nil {
			return err
		}
		commit, err := git(ctx, dest, "rev-parse", "HEAD")
		if err != nil {
			return notFetched(l.Path, system, err)
		}
		r := listedRepository(l, strings.TrimSpace(commit), defaultBranch, head)
		// A grouped folder whose branch is not at the forge starts at the head of its base,
		// and its first push creates the branch.
		if head == "" {
			r.New = true
			r.listedHead = cmp.Or(baseHead(ctx, git, dest, system, r), r.Commit)
			head = r.listedHead
		}
		// The folder's base is where its branch meets its base's head; with none found, the
		// folder has none, and its entry for the agents no branch_base.
		if tip := baseHead(ctx, git, dest, system, r); tip != "" {
			// findBase returns no base and no error for a branch that shares no commit with its
			// base, or several.
			if cut, err := b.findBase(ctx, git, dest, system, l.Path, head, tip, nil); err == nil && cut != nil {
				r.base = *cut
			}
		}
		b.Repositories = append(b.Repositories, r)
		if r.NoBase {
			fmt.Fprintf(report, textDifferentBases+"\n", shownPath(l.WritePath))
		}
	}
	return nil
}

// fetchTargetBranch fetches the commit that the run starts at in the target's repository
// path, cloned at dir at commit target, and sets [WorkBranch.Base]. With a listed change
// request at ".", it is the head of its branch at the forge, see [fetchListed], and the base
// is cut from the head of its base_ref, when it has one, and stays nil when its change
// requests have different bases; else it is the commit of the branch's version, see
// [fetchBranchCommit].
func fetchTargetBranch(ctx context.Context, git gitRunner, dir, system, path, target string, listed []Listed, b *WorkBranch, report io.Writer) error {
	i := slices.IndexFunc(listed, func(l Listed) bool { return l.Dir == "." })
	if i < 0 {
		if err := fetchBranchCommit(ctx, git, dir, system, path, b); err != nil {
			return err
		}
		// The push step lists the commits of a branch that it did not move from the history
		// of the start, see [WorkBranch.standingVersion].
		b.targetVersion = target
		b.setBase(ctx, git, report, dir, system, path, b.CommitOf(system, path), target, &b.startHistory)
		return nil
	}
	l := listed[i]
	head, err := fetchListed(ctx, git, dir, system, l, b)
	if err != nil {
		return err
	}
	r := &b.Repositories[0]
	*r = listedRepository(l, r.Commit, r.DefaultBranch, head)
	if r.NoBase {
		fmt.Fprintf(report, textDifferentBases+"\n", shownPath(l.WritePath))
	}
	// A folder with no base has no branch base, as [fetchListedFolders] leaves it.
	if r.NoBase {
		return nil
	}
	// The base is cut from the head of base_ref, which the run merges, when it has one.
	if base := BaseOf(*r); base != "" && base != r.DefaultBranch {
		target = cmp.Or(baseHead(ctx, git, dir, system, *r), target)
	}
	b.setBase(ctx, git, report, dir, system, path, head, target, nil)
	return nil
}

// The words of a push to a person's branch that moved while the run worked.
const (
	textMovedMerged   = "qory run: merged the new commits on %s and pushed again."
	textMovedTaken    = "qory run: merged the new commits on %s."
	textMovedConflict = "qory run: Merge %s by hand: its new commits conflict with this run's."
	textMovedAgain    = "qory run: Merge %s by hand: it moved again during the push."
	textMovedRefused  = "qory run: Merge %s by hand: it has new commits."
	textListedGone    = "qory run: Push branch %s again, then merge this run's commits into it: the branch is gone."
	textOnFallback    = "\n  The run's commits are on %s."
	textCleanFallback = "\n  The run's commits before the refused one are on %s."
)

// caughtUp runs after [WorkBranch.catchUp] merged a moved branch, before it pushes again: a
// test moves the branch there once more.
var caughtUp = func() {}

// movedError is the end of a push to a person's branch that moved, which qory did not merge
// and push: its text, and the [*HeadChanged] that the run closes with as push_head_changed.
type movedError struct {
	text    string
	changed *HeadChanged
}

// Error is the text of the end.
func (e *movedError) Error() string { return e.text }

// Unwrap is the head that changed.
func (e *movedError) Unwrap() error { return e.changed }

// catchUp is the push of the folder i, a listed change request, at dir/folder after its
// branch moved to changed.Head, where head is the commit the push had: it merges the new
// head into the folder, as [MergeBase] merges a base, and pushes once more, plainly. It
// returns the commit it pushed and the run's commits up to it, which leave out the person's.
// A branch that is gone, a merge with conflicts, a merge of the base left open, new commits
// that change .qory of the working folder ([textQoryChanged]), a second refusal, or refused, a
// check of [Push] that refused a commit past head, which a merge into HEAD would push, pushes
// head to the folder's fallback branch instead, [WorkBranch.FallbackOf], and is a
// [*movedError]; a merge with conflicts is aborted first. A folder with a shallow
// history fetches all of it first, so the forge takes the new branch even when the person's
// commits are on no branch there anymore. [safeFolder] checks the folder first.
func (b *WorkBranch) catchUp(ctx context.Context, dir string, base []string, i int, folder, head string, changed *HeadChanged, refused bool, read, p proxygit.Proxy, report io.Writer) (string, []Commit, error) {
	r := b.Repositories[i]
	ref := b.RefOf(r)
	// The push to the fallback branch runs git in the folder with no merge before it.
	if err := safeFolder(hostgit.WithBase(ctx, proxygit.Env(base, nil)), dir, folder); err != nil {
		return "", nil, notSafe(r, err)
	}
	readGit := stepGit(&read, "")
	fallback := func(text string, more ...any) (string, []Commit, error) {
		moved := &movedError{text: fmt.Sprintf(text, append([]any{shownPath(ref)}, more...)...), changed: changed}
		to := b.FallbackOf(r)
		if to == "" {
			return "", nil, moved
		}
		// A fetch that fails leaves the push to say why it failed.
		_ = unshallow(ctx, readGit, folder, b.system, r)
		if err := pushRef(ctx, stepGit(&p, ""), readGit, folder, b, r, to, head, "", report); err != nil {
			return "", nil, fmt.Errorf("%w\n%w", moved, err)
		}
		// The fallback of the working folder is the write place; of any other folder, a branch
		// beside the folder's in its collection.
		collection := r.Collection
		if r.Dir == "." {
			collection = b.Collection
		}
		b.landed = append(b.landed, Landed{System: b.system, Path: r.Path, Commit: head, Collection: collection, WritePath: to})
		on := textOnFallback
		if refused {
			on = textCleanFallback
		}
		moved.text += fmt.Sprintf(on, shownPath(to))
		return "", nil, moved
	}
	if changed.Head == "" {
		return fallback(textListedGone)
	}
	if refused {
		return fallback(textMovedRefused)
	}
	if r.conflict.open {
		return fallback(textMovedConflict)
	}
	result, err := mergeInto(ctx, dir, base, b, i, read, mergeOf{ref: ref})
	if errors.Is(err, errQoryMoved) {
		return fallback(textQoryChanged, shortCommit(cmp.Or(changed.Expected, r.Commit)))
	}
	if err != nil {
		return "", nil, err
	}
	if result.State == MergeConflicted {
		if err := abortIn(ctx, dir, base, b, i); err != nil {
			return "", nil, err
		}
		return fallback(textMovedConflict)
	}
	git := stepGit(noRemote, "")
	out, err := git(ctx, folder, "rev-parse", "--verify", "HEAD")
	if err != nil {
		return "", nil, noCommitLeft(r, err)
	}
	merged := strings.TrimSpace(out)
	commits, err := runCommits(ctx, git, folder, b.Repositories[i], merged)
	if err != nil {
		return "", nil, listFailed(true, r, r.Start, merged, err)
	}
	caughtUp()
	err = pushRef(ctx, stepGit(&p, ""), readGit, folder, b, b.Repositories[i], ref, merged, "", report)
	if errors.As(err, new(*HeadChanged)) {
		return fallback(textMovedAgain)
	}
	if err != nil {
		return "", nil, err
	}
	fmt.Fprintf(report, textMovedMerged+"\n", shownPath(ref))
	return merged, commits, nil
}

// takeMoved merges the commits that a person pushed to the branch of the folder i, a listed change
// request, since the run's last push, so that the tests before the push run on them, and reports
// whether it did. The branch's head is then the commit that the next push starts from. Where it
// cannot read the head or merge it, it changes nothing: the push meets the same head, and
// [WorkBranch.catchUp] ends it.
func (b *WorkBranch) takeMoved(ctx context.Context, dir string, base []string, i int, folder string, read proxygit.Proxy, report io.Writer) bool {
	r := &b.Repositories[i]
	if !r.Listed || r.Grouped || r.conflict.open {
		return false
	}
	head, err := remoteHead(ctx, stepGit(&read, ""), folder, b.system, r.Path, b.RefOf(*r))
	if err != nil || head == "" || head == r.Commit {
		return false
	}
	result, err := mergeInto(ctx, dir, base, b, i, read, mergeOf{ref: b.RefOf(*r), tip: head, clean: true})
	if err != nil || result.State != MergeMerged {
		return false
	}
	out, err := stepGit(noRemote, "")(ctx, folder, "rev-parse", "--verify", "HEAD")
	if err != nil {
		return false
	}
	// The checkout is at the merge, with the run's .qory. A held merge of the base is below it.
	r.Commit, r.qoryAt = head, strings.TrimSpace(out)
	if r.Held() {
		r.held = r.qoryAt
	}
	fmt.Fprintf(report, textMovedTaken+"\n", shownPath(b.RefOf(*r)))
	return true
}

// FallbackOf is the branch that the push of the folder r goes to when its change request's
// branch moved and qory cannot merge it: [WorkBranch.Fallback] for the working folder, and
// Fallback-<name> for any other folder, so no two folders push to one branch.
func (b *WorkBranch) FallbackOf(r WorkRepository) string {
	if b.Fallback == "" || r.Dir == "." {
		return b.Fallback
	}
	return b.Fallback + "-" + r.Name
}

// unshallow fetches the whole history of the folder of r through read, when the folder has
// a shallow one: the forge refuses a new branch whose history it cannot connect, and the
// history of a person's branch that is gone is on no branch there. It fetches the default
// branch, or HEAD, which deepens every shallow commit.
func unshallow(ctx context.Context, read gitRunner, folder, system string, r WorkRepository) error {
	out, err := read(ctx, folder, "rev-parse", "--is-shallow-repository")
	if err != nil || strings.TrimSpace(out) != "true" {
		return err
	}
	_, err = read(ctx, folder, "fetch", "--quiet", "--no-tags", "--unshallow", "--", repoURL(system, r.Path), cmp.Or(r.DefaultBranch, "HEAD"))
	return err
}

// baseHead is the head of [BaseOf] r at the forge, fetched into dest by its id at depth one;
// "" for a folder with no base, and when a read or the fetch fails.
func baseHead(ctx context.Context, git gitRunner, dest, system string, r WorkRepository) string {
	base := BaseOf(r)
	if base == "" {
		return ""
	}
	tip, err := remoteHead(ctx, git, dest, system, r.Path, base)
	if err != nil || tip == "" {
		return ""
	}
	if _, err := git(ctx, dest, "fetch", "--quiet", "--depth", "1", "origin", "--", tip); err != nil {
		return ""
	}
	return tip
}
