package preparation

import (
	"context"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/qoryai/qory/internal/checkout"
	"github.com/qoryai/qory/internal/exports"
	"github.com/qoryai/qory/internal/hostgit"
	"github.com/qoryai/qory/internal/integration"
	"github.com/qoryai/qory/internal/proxygit"
)

// The words of the checkout of a work item's branch. Each is one format string.
const (
	textOnBranch        = "qory run: on branch %s at %s"
	textBranchNoCommit  = "qory run: The version that the run starts from has commit %[1]s, which is not a commit on %[2]s on %[3]s, so the run did not start; the code is used\n  The fetch through the run's gateway failed: %[4]s"
	textBranchNotCommit = "qory run: The version that the run starts from has %[1]s for %[2]s, which is not a commit, so the run did not start; the code is used"
	textPushedGone      = "qory run: Restore branch %[1]s to commit %[2]s, then start the stage again; the code is used\n  An earlier run pushed that commit to %[3]s on %[4]s, and it is no longer there."
	textQoryInBranch    = "qory run: Commit %[2]s of %[1]s has a .qory folder that differs from the one at target version %[3]s, so the run did not start; the code is used\n  qory keeps the files of the run in .qory."
	textQoryChanged     = "qory run: Branch %[1]s changed .qory after commit %[2]s; the code is used\n  qory keeps the files of the run in .qory."
	textQoryAfterMerge  = "qory run: After the merge of %[3]s, branch %[1]s has another .qory than commit %[2]s; the code is used\n  qory keeps the files of the run in .qory."
	textBaseFetch       = "qory could not read the commit where the work branch was cut: %s"
	textBaseLimit       = "the read of the history of the work branch took longer than %g seconds"
	textNoBase          = "qory run: inputs.json has no qory.branch_base; the run goes on.\n  Cause: %s"
	textNoCheckout      = "qory run: git cannot check out commit %[2]s of %[1]s, where the run starts, so the run did not start; the code is used\n  The checkout in %[3]s failed: %[4]s"
	textOnBranchIn      = "qory run: on branch %s at %s in %s"
)

// errBaseLimit is the cause of a context that ran past [historyLimit] in
// [WorkBranch.findBase].
var errBaseLimit = errors.New("the limit of the read of the branch base")

// limitError is the error of a read of the history that ran past limit.
type limitError struct{ limit time.Duration }

func (e limitError) Error() string { return fmt.Sprintf(textBaseLimit, e.limit.Seconds()) }

// limited is err, or a [limitError] when err ended a read that the context limited cut at
// its limit while ctx, the context that limited came from, was still running.
func limited(ctx, limitedCtx context.Context, err error) error {
	if err != nil && errors.Is(context.Cause(limitedCtx), errBaseLimit) && ctx.Err() == nil {
		return limitError{historyLimit}
	}
	return err
}

// TargetRef is the ref that [Switch] leaves at the target version: [fromSeed] reads which
// files a branch removed from it.
const TargetRef = "refs/qory/target-version"

// WorkBranch is the branch of a run's work item. [RunAt] fetches it with [Target.Branch]
// set, and [Switch] checks it out. A repository with no entry in Version
// gets the branch at the commit the fetch took.
type WorkBranch struct {
	// Ref is the branch's name in each repository whose [WorkRepository.Ref] is "": Place,
	// or the write_path of the change request that the run works on in the working folder.
	Ref string
	// Place is the write_place.ref of the run documents: the branch of the run's work item,
	// which qory alone writes. [RunAt] checks it before any other git reads it, see
	// [checkPlace]. Collection is the write_place.collection: with Place, the place whose
	// entries of Pushed and Cancelled the run starts from.
	Place      string
	Collection string
	// Fallback is the branch that a push of a person's branch that moved and does not merge
	// goes to instead, Place: "" for a run with no listed change request. See
	// [WorkBranch.FallbackOf] for a folder other than the working folder.
	Fallback string
	// Version is the repositories of the version the run starts from, nil with none, with the
	// commit of each repository that a [Push] of the run pushed. It may have repositories
	// that the run does not list, and those are not fetched.
	Version []Repository
	// Approved is true when Version is the one that an approval lists, not one that the run's
	// stage wrote: a repository with no commit in it has no start, see [WorkBranch.startOf].
	Approved bool
	// Pushed is every commit pushed by a run that a person did not cancel, from the work
	// item's record of pushed commits, oldest first; the run starts at the newest one of a
	// repository instead of at Version when that commit descends from the commit of Version, or
	// from the repository's target commit when Version has none. A push never drops a commit of
	// Pushed that the start does not have ([checkHead]). Cancelled is every commit that a cancelled run pushed, and every commit
	// that the run which wrote the start's version pushed after the start and that no version
	// of that run confirms. The caller has checked each commit as a full commit id.
	Pushed, Cancelled []Landed
	// Repositories is every repository of the run, the target first, set by [RunAt] and
	// [Switch]. Each further one is a read target, [WorkRepository.ReadOnly].
	Repositories []WorkRepository
	// Base is the commit where the branch was cut from the target's history, with its tree
	// id, set by [RunAt]: nil for a branch with no merge base or several, and when the
	// fetch of the commit failed. A merge of [MergeBase] with no conflict moves it to the base
	// version it merged.
	Base *BranchBase
	// Merge, when not nil, runs in each [Push] after its check and before its head check, with
	// Push's working folder, environment and read proxy: the hook for [MergeBase], so that a
	// session's push commits, checks, merges and pushes in this order. An error stops the push
	// and is Push's error.
	Merge func(ctx context.Context, dir string, base []string, read proxygit.Proxy) error
	// MergesFirst is set by the caller before [Switch] when it merges the base of the working
	// folder before the first session and runs [CheckQory] after that merge. Only then does
	// Switch check out a person's branch that is behind its base, see [WorkBranch.checkQory].
	// The caller reads this same value to decide whether it merges, and reads
	// [WorkBranch.QoryUnchecked] before the first session.
	MergesFirst bool

	// system is the host of the run's repositories.
	system string
	// setupChanges is, by [WorkRepository.Dir], each path that the setup left changed, as
	// git status lists it, with the digest of its entry. [RecordSetup] sets it, and it is
	// nil with no setup outside the agent's container.
	setupChanges map[string]map[string]string
	// pushed is each repository the last [Push] pushed, as a line shows it.
	pushed []string
	// readsShown is, by [WorkRepository.Dir], each read target that [readsAhead] printed.
	readsShown map[string]bool
	// landed is each place the last [Push] pushed, with the commit its branch is at, see
	// [WorkBranch.Landed]. recorded is the pushes to Ref alone, without the folders of listed
	// change requests and without a push to a fallback, see [WorkBranch.RecordedPaths].
	landed, recorded []Landed
	// standing is what [WorkBranch.Standing] returns.
	standing []Repository
	// targetVersion is the target version of the run in the working folder, and startHistory
	// the scratch repository that [WorkBranch.findBase] fetched the history of the start and
	// the target version into, "" for none: [WorkBranch.standingVersion] reads them, and
	// [WorkBranch.RemoveStartHistory] removes the repository at the run's end.
	targetVersion, startHistory string
	// qoryBehind is set by [Switch] for a working folder whose .qory is not the target
	// version's yet, to the stop of a run that merges no base first: [CheckQory] compares
	// them after the merge of the base, and sets it to nil when they are the same.
	qoryBehind error
}

// BranchBase is a commit of the target's history, in full, and the id of its tree.
type BranchBase struct {
	Commit, Tree string
}

// Landed is a place that a push moved: the repository, the collection and the branch, and the
// commit the branch is at now, in full. An entry of [WorkBranch.Pushed] or
// [WorkBranch.Cancelled] counts only for the place that it names, see [onPlace]: an entry with
// no Collection or WritePath is of no write place.
type Landed struct {
	System, Path, Commit  string
	Collection, WritePath string
}

// Landed is what the last [Push] moved, one entry for each place, in the order it pushed them:
// nil when it moved none. Each entry has its place, the collection and the branch: Ref, the
// branch of a listed change request's folder, or the fallback that a push of a moved person's
// branch went to. A failed Push lists the places that landed before the failure. Qory
// Apiary's list of a run's pushed commits has what this returns, so a change of what one push
// reports, such as each commit past the earlier tip, is a change of this method alone. A later
// run starts from the entries of its place alone, see [WorkBranch.startOf].
func (b *WorkBranch) Landed() []Landed { return slices.Clone(b.landed) }

// onPlace reports whether l is an entry of the place writePath of collection in the
// repository path on system.
func onPlace(l Landed, system, path, collection, writePath string) bool {
	return l.System == system && SameRepository(system, l.Path, path) &&
		l.Collection == collection && l.WritePath == writePath
}

// PlaceOf is the place of r, a repository of b, that a push of r moves and reports: the
// collection and the branch of a listed change request's folder, else Collection and Place.
func (b *WorkBranch) PlaceOf(r WorkRepository) (collection, writePath string) {
	if r.Listed {
		return r.Collection, r.Ref
	}
	return b.Collection, b.Place
}

// placeHead is the newest commit of Pushed of the place writePath of collection in the
// repository path: the head that Qory Apiary recorded for a place that qory alone writes; ""
// for none.
func (b *WorkBranch) placeHead(path, collection, writePath string) string {
	head := ""
	for _, l := range b.Pushed {
		if onPlace(l, b.system, path, collection, writePath) {
			head = l.Commit
		}
	}
	return head
}

// DeleteBranch is the fix for a branch that [Push] pushed with no version stored: the next
// run starts at the last version, so its push fails as a branch that moved. Only a run stores
// a version, so deleting the branch is the only fix. The next run then starts from the last
// version, or from target_version when no version exists. It names [WorkBranch.RecordedPaths]
// alone: a later run starts a change request's folder at its branch's head at the forge, so a
// person's branch is never one to delete.
func (b *WorkBranch) DeleteBranch() string {
	return fmt.Sprintf(textDeleteBranch, b.PushedBranch())
}

// PushedBranch is the branch that [Push] pushed, as a phrase of a line: its ref,
// [WorkBranch.RecordedPaths] and the host.
func (b *WorkBranch) PushedBranch() string {
	return fmt.Sprintf(textPushedBranch, b.Ref, b.RecordedPaths(), shownPath(b.system))
}

// PushedPaths is each repository the last [Push] pushed, as one phrase of a line.
func (b *WorkBranch) PushedPaths() string { return strings.Join(b.pushed, " and ") }

// RecordedPaths is each repository of [WorkBranch.Landed], which the last [Push] pushed to
// [WorkBranch.Ref], as one phrase of a line: "" when it pushed only folders of listed change
// requests, or none.
func (b *WorkBranch) RecordedPaths() string {
	paths := make([]string, len(b.recorded))
	for i, l := range b.recorded {
		paths[i] = shownPath(l.Path)
	}
	return strings.Join(paths, " and ")
}

// WorkRepository is one repository of a run on its [WorkBranch].
type WorkRepository struct {
	// Path is the repository's path on the run's system.
	Path string
	// Dir is the repository's folder relative to the working folder: "." for the target.
	Dir string
	// Commit is HEAD after the checkout, and after a [Push] that pushed the repository the
	// commit it pushed: a run's new commits are the ones past it.
	Commit string
	// Start is the commit the run started at in the repository: HEAD after [Switch].
	Start string
	// DefaultBranch is the name of the repository's default branch that [RunAt] read when it
	// fetched the repository, "" when it did not read one: a delivered output has it as pushed-base-branch.
	DefaultBranch string
	// ReadOnly is a read target of the run's documents, which the run only reads: [Push]
	// commits and pushes nothing in it, and the version it returns has no entry of it.
	ReadOnly bool
	// Collection is the collection of a Listed folder's change requests, "" for any other.
	Collection string
	// Ref is the branch of the folder, "" for [WorkBranch.Ref]. BaseRef is the branch that
	// [MergeBase] merges into it, "" for DefaultBranch. Listed is a change request of the run
	// documents, whose Ref is its write_path: the run starts at the head of Ref at the forge,
	// and a push never creates or replaces Ref. NoBase is a folder whose change requests have
	// different bases: no base is merged into it. Name is the folder's name, "" for a
	// folder that is no change request's.
	Ref, BaseRef string
	Listed       bool
	NoBase       bool
	Name         string
	// Grouped is a Listed folder whose change requests are all grouped: a branch that qory
	// alone writes. A push to it that finds another head stops as a head that changed, with
	// no merge of that head. New is a Grouped folder whose branch was not at the forge when
	// the run started: [RunAt] started it at the head of its base, and its first push creates
	// the branch.
	Grouped bool
	New     bool
	// Head is HEAD of the folder that a [Push] pushes, set before its check: "" when the
	// folder has no new commits.
	Head string

	// bases is each base version that [MergeBase] merged or tried to merge, oldest first, each
	// ended by a space, so that a WorkRepository stays comparable: the run's commits leave out
	// their history.
	bases string
	// atServer is the heads of the branch and of its base at the server, for a member's push.
	atServer string
	// conflict is the last merge with conflicts that [MergeBase] made, zero for none.
	conflict mergeConflict
	// listedHead is the head of Ref at the forge that [RunAt] fetched for a Listed folder:
	// the commit that [Switch] checks out.
	listedHead string
	// mergeHistory is the folder of the history repository of [MergeBase], "" before the first.
	mergeHistory string
	// base is the [BranchBase] of a folder other than the working folder, whose is
	// [WorkBranch.Base], see [WorkBranch.BaseIn]: zero for none.
	base BranchBase
	// qoryAt is the commit whose .qory the next commit of what the agent left keeps, see
	// [commitLeft]: "" for Commit. [CheckQory] sets it to qory's merge commit, which brought
	// the target version's .qory to a branch that was behind, until a push moves Commit.
	qoryAt string
	// held is qory's merge commit of the base that the folder is at and that no push carried to
	// the branch yet, "" for none, heldBase the base version that it merged, and pushedBase the
	// folder's [WorkBranch.BaseIn] before the first such merge, zero for none.
	held, heldBase string
	pushedBase     BranchBase
	// LandedBase is the base version of the last held merge that a push carried to the branch,
	// "" for none. The caller clears it.
	LandedBase string
}

// Held reports whether the folder is at a merge commit of the base that qory made and that no
// push carried to the branch yet: a push pushes one with a session's commits, or once the tests
// ran on it, see [PreparedPush.Push].
func (r WorkRepository) Held() bool { return r.held != "" }

// AtCheckout is r with the commit that a session's work starts at as its Commit: the held merge
// commit, see [WorkRepository.Held], or r itself.
func (r WorkRepository) AtCheckout() WorkRepository {
	if r.held != "" {
		r.Commit, r.qoryAt = r.held, ""
	}
	return r
}

// RefOf is the branch of r, a repository of b: [WorkRepository.Ref], or [WorkBranch.Ref].
func (b *WorkBranch) RefOf(r WorkRepository) string {
	if r.Ref != "" {
		return r.Ref
	}
	return b.Ref
}

// BaseOf is the branch that [MergeBase] merges into r: [WorkRepository.BaseRef], or the
// default branch; "" for a read target and for a folder with NoBase.
func BaseOf(r WorkRepository) string {
	switch {
	case r.ReadOnly || r.NoBase:
		return ""
	case r.BaseRef != "":
		return r.BaseRef
	}
	return r.DefaultBranch
}

// CommitOf is the commit of the repository path on system in the branch's version, ""
// for none. The entry's system and path compare as [SameRepository] compares them.
func (b *WorkBranch) CommitOf(system, path string) string {
	for _, r := range b.Version {
		if r.System == system && SameRepository(system, r.Path, path) {
			return r.Commit
		}
	}
	return ""
}

// fresh reports whether the run documents' checkout is the start of the repository path on
// system: the version the run starts from has no entry for it and no run that a person did not cancel
// pushed a commit to it, so the branch may be missing at the forge.
func (b *WorkBranch) fresh(system, path string) bool {
	if b.CommitOf(system, path) != "" {
		return false
	}
	return !slices.ContainsFunc(b.Pushed, func(l Landed) bool { return onPlace(l, system, path, b.Collection, b.Place) })
}

// fetchBranchCommit fetches the commit of the repository path in b, if its version has
// one, into dest, by its id at depth one, and leaves dest where it is: [Switch] checks the
// commit out by its id. A later fetch of [WorkBranch.findBase] replaces FETCH_HEAD. It
// runs under the hold of the fetch, because the check before a fetch stops on the remote's
// key that the fetch writes.
func fetchBranchCommit(ctx context.Context, git gitRunner, dest, system, path string, b *WorkBranch) error {
	commit, err := b.startOf(ctx, git, dest, system, path)
	if err != nil {
		return err
	}
	if commit == "" {
		return nil
	}
	if _, err := git(ctx, dest, "fetch", "--quiet", "--depth", "1", "origin", "--", commit); err != nil {
		var ge *gitError
		if errors.As(err, &ge) && proxygit.NotOurRef.MatchString(ge.line) {
			return branchNoCommit(path, system, commit, ge.line)
		}
		return notAtCommit(path, system, commit, err)
	}
	if _, err := git(ctx, dest, "rev-parse", "--verify", "--quiet", commit+"^{commit}"); err != nil {
		return fmt.Errorf(textBranchNotCommit, shortCommit(commit), integration.Printable(exports.Value(path, false)))
	}
	return nil
}

// startOf is the commit the run starts at in the repository path on system, whose clone
// at dest is at the target version: the commit of [WorkBranch.Version], or, when
// [WorkBranch.Pushed] has a newer commit of the repository whose history has that commit,
// the pushed commit, which it also sets in the version. With no commit in the version it is
// the newest pushed commit, whether or not it descends from the target version: a run that
// merges the base first brings the target in. It is "" for a repository with neither.
//
// With [WorkBranch.Approved] a repository with no commit in the version has no start.
func (b *WorkBranch) startOf(ctx context.Context, git gitRunner, dest, system, path string) (string, error) {
	commit := b.CommitOf(system, path)
	if b.Approved && commit == "" {
		return "", nil
	}
	pushed := b.placeHead(path, b.Collection, b.Place)
	if pushed == "" || pushed == commit {
		return commit, nil
	}
	base := commit
	if base == "" {
		head, err := git(ctx, dest, "rev-parse", "HEAD")
		if err != nil {
			return "", notFetched(path, system, err)
		}
		base = strings.TrimSpace(head)
	}
	h, remove, err := openHistory(ctx, git, system, path, base, pushed)
	defer remove()
	if err != nil {
		// The fetch asks for both commits, and git's line has the one that is not there. The
		// first line is a warning when the server does not know the fetch's filter.
		var ge *gitError
		gone := ""
		if errors.As(err, &ge) {
			for line := range strings.Lines(ge.output) {
				if proxygit.NotOurRef.MatchString(line) {
					gone = strings.TrimSpace(line)
				}
			}
		}
		switch {
		case gone == "":
			return "", notAtCommit(path, system, pushed, err)
		case strings.Contains(gone, base):
			return "", branchNoCommit(path, system, base, gone)
		}
		return "", fmt.Errorf(textPushedGone, b.Ref, shortCommit(pushed), integration.Printable(exports.Value(path, false)), integration.Printable(exports.Value(system, false)))
	}
	if commit != "" {
		above, err := h.descends(ctx, base, pushed)
		if err != nil {
			return "", notAtCommit(path, system, pushed, err)
		}
		if !above {
			return commit, nil
		}
	}
	b.Version = withStart(b.Version, system, path, pushed)
	return pushed, nil
}

// findBase is the [BranchBase] of the branch b in the target repository path on system,
// whose clone at dest is at the commit target, the target version, and has the branch's
// start commit, after [WorkBranch.startOf]: the one commit from which the branch was cut
// from the target's history. It is the target for a branch with no start commit or one at
// the target. For any other start commit it is the single merge base of the start commit
// and the target: nil, with no error, for none and for several, which a merge of the
// target into the branch makes. A base other than the target is fetched into dest at depth
// one, for the id of its tree, which replaces FETCH_HEAD. The reads of the history end at
// [historyLimit] with a [limitError]; the fetch into dest does not, so a git that the
// limit cut cannot leave a lock in dest.
// shortcut: a target that was rewound, or read late, makes the base an older commit;
// replace it when a run can keep an old target version.
// shortcut: findBase opens a second history even when [WorkBranch.startOf] opened one;
// replace it when the second fetch shows in the run's time.
// keep, when not nil, gets the folder of that history, which the caller then removes, in
// place of findBase removing it.
func (b *WorkBranch) findBase(ctx context.Context, git gitRunner, dest, system, path, start, target string, keep *string) (*BranchBase, error) {
	commit := target
	if start != "" && start != target {
		// Only the reads of the history get [historyLimit]: a git that the limit cut in
		// the checkout could leave a lock there.
		reads, cancel := context.WithTimeoutCause(ctx, historyLimit, errBaseLimit)
		defer cancel()
		h, remove, err := openHistory(reads, git, system, path, start, target)
		if err != nil || keep == nil {
			defer remove()
		}
		if err != nil {
			return nil, limited(ctx, reads, err)
		}
		if keep != nil {
			*keep = h.dir
		}
		bases, err := h.mergeBases(reads, start, target)
		if err != nil || len(bases) != 1 {
			return nil, limited(ctx, reads, err)
		}
		commit = bases[0]
	}
	if commit != target && commit != start {
		if _, err := git(ctx, dest, "fetch", "--quiet", "--depth", "1", "origin", "--", commit); err != nil {
			return nil, err
		}
	}
	tree, err := git(ctx, dest, "rev-parse", "--verify", commit+"^{tree}")
	if err != nil {
		return nil, err
	}
	return &BranchBase{Commit: commit, Tree: strings.TrimSpace(tree)}, nil
}

// NewerBase is the commit that the diff of a review of head, a commit of the repository
// path on system, starts at: the newer of stored, the base that Qory Apiary stores for the
// take in, and cut, the [WorkBranch.Base] of the review's run. It is cut when stored is ""
// or is not in the history of head. It is stored when cut is "" or the same commit, and
// when cut is in the history of stored. It is cut in every other case: when stored is in
// the history of cut, and when neither commit is in the history of the other. The history
// is fetched into a scratch repository through p, never into a checkout, and its reads end
// at [historyLimit] with a [limitError].
func NewerBase(ctx context.Context, base []string, system, path, stored, cut, head string, p proxygit.Proxy) (string, error) {
	switch {
	case cut == "" || cut == stored:
		return stored, nil
	case stored == "":
		return cut, nil
	}
	ctx = hostgit.WithBase(ctx, base)
	reads, cancel := context.WithTimeoutCause(ctx, historyLimit, errBaseLimit)
	defer cancel()
	h, remove, err := openHistory(reads, hostRunner(&p), system, path, stored, cut, head)
	defer remove()
	if err != nil {
		return "", limited(ctx, reads, err)
	}
	newer, err := h.newer(reads, stored, cut, head)
	if err != nil {
		return "", limited(ctx, reads, err)
	}
	return newer, nil
}

// newer is [NewerBase] for two commits of h that differ.
func (h *history) newer(ctx context.Context, stored, cut, head string) (string, error) {
	onHead, err := h.descends(ctx, stored, head)
	if err != nil {
		return "", err
	}
	if !onHead {
		return cut, nil
	}
	older, err := h.descends(ctx, cut, stored)
	if err != nil {
		return "", err
	}
	if older {
		return stored, nil
	}
	return cut, nil
}

// setBase sets [WorkBranch.Base] by [WorkBranch.findBase], which gets keep. A git error, or
// a read of the history that ends at [historyLimit], leaves it nil and prints [textNoBase] on
// report; the run goes on.
func (b *WorkBranch) setBase(ctx context.Context, git gitRunner, report io.Writer, dest, system, path, start, target string, keep *string) {
	base, err := b.findBase(ctx, git, dest, system, path, start, target, keep)
	if err != nil {
		cause := err.Error()
		if !errors.As(err, &limitError{}) {
			cause = fmt.Sprintf(textBaseFetch, integration.Printable(exports.HideURLError(err).Error()))
		}
		fmt.Fprintf(report, textNoBase+"\n", cause)
		return
	}
	b.Base = base
}

// withStart is version with the commit of the repository path on system set to commit,
// as a new entry when it has none: the commit a run starts at.
func withStart(version []Repository, system, path, commit string) []Repository {
	for i := range version {
		if version[i].System == system && SameRepository(system, version[i].Path, path) {
			version[i] = Repository{System: system, Path: path, Commit: commit}
			return version
		}
	}
	return append(version, Repository{System: system, Path: path, Commit: commit})
}

// branchNoCommit is [textBranchNoCommit] for commit of path on system, with git's line.
func branchNoCommit(path, system, commit, line string) error {
	shown := integration.Printable(exports.Value(path, false))
	host := integration.Printable(exports.Value(system, false))
	return fmt.Errorf(textBranchNoCommit, shortCommit(commit), shown, host, integration.Printable(exports.HideURLError(errors.New(line)).Error()))
}

// Switch checks out b in dir, the working folder, and in each further repository: at the
// commit of the version that [RunAt] fetched, or where the repository is when the version
// has no entry for it. A caller runs it after the compose, so no file of the branch
// reaches the harness. No git here reaches a remote. A commit with another .qory stops
// with [textQoryInBranch], see [WorkBranch.checkQory], and a commit that git does not check out with
// [textNoCheckout]. On success it prints the branch and the target's commit on report,
// and sets each [WorkRepository.Commit]. A work branch comes only from a run code, so a stop
// has the line of [Target.stop] for a run from a run code.
func Switch(ctx context.Context, dir string, base []string, b *WorkBranch, report io.Writer) error {
	return Target{FromCode: true}.stop(checkOutBranch(ctx, dir, base, b, report))
}

// checkOutBranch is [Switch] with the lines of a run from no run code.
func checkOutBranch(ctx context.Context, dir string, base []string, b *WorkBranch, report io.Writer) error {
	ctx = hostgit.WithBase(ctx, base)
	dir, err := filepath.Abs(dir)
	if err != nil {
		return local(err)
	}
	git := hostRunner(nil)
	if _, err := git(ctx, dir, "update-ref", TargetRef, "HEAD"); err != nil {
		return noCheckout(b, b.Repositories[0], err)
	}
	for i := range b.Repositories {
		r := &b.Repositories[i]
		at := filepath.Join(dir, filepath.FromSlash(r.Dir))
		commit := b.CommitOf(b.system, r.Path)
		if r.Listed {
			commit = r.listedHead
		}
		args := []string{"checkout", "--quiet", "--no-overwrite-ignore", "-b", b.RefOf(*r)}
		if commit != "" {
			args = append(args, commit)
		}
		if i == 0 && commit != "" {
			if err := b.checkQory(ctx, git, at, *r, commit); err != nil {
				return err
			}
		}
		if _, err := git(ctx, at, args...); err != nil {
			return noCheckout(b, *r, err)
		}
		head, err := git(ctx, at, "rev-parse", "HEAD")
		if err != nil {
			return noCheckout(b, *r, err)
		}
		r.Commit = strings.TrimSpace(head)
		r.Start = r.Commit
	}
	fmt.Fprintf(report, textOnBranch+"\n", b.Ref, shortCommit(b.Repositories[0].Commit))
	for _, r := range b.Repositories[1:] {
		if r.Listed {
			fmt.Fprintf(report, textOnBranchIn+"\n", shownPath(r.Ref), shortCommit(r.Commit), shownPath(r.Dir))
		}
	}
	return nil
}

// noCheckout is [textNoCheckout] for repository r, with git's line in err.
func noCheckout(b *WorkBranch, r WorkRepository, err error) error {
	shown := integration.Printable(exports.Value(r.Path, false))
	commit := b.CommitOf(b.system, r.Path)
	if r.Listed {
		commit = r.listedHead
	}
	if commit == "" {
		commit = r.Commit
	}
	return fmt.Errorf(textNoCheckout, b.RefOf(r), shortCommit(commit), shown, integration.Printable(exports.HideURLError(err).Error()))
}

// checkQory stops on commit, where the run starts in the working folder dir, whose .qory is
// not the one of the target version, r.Commit, which the compose read: [textQoryInBranch].
// The branch of a listed change request has two more cases, by [WorkBranch.Base], where it
// meets its base:
//   - a branch that changed .qory after that commit stops with [textQoryChanged];
//   - a branch that did not is only behind its base. With [WorkBranch.MergesFirst] and a base
//     to merge, it is checked out, and [CheckQory] compares .qory after the merge.
//
// With no base found, or no merge before the first session, such a branch stops as any other.
func (b *WorkBranch) checkQory(ctx context.Context, git gitRunner, dir string, r WorkRepository, commit string) error {
	same, err := sameQory(ctx, git, dir, r.Commit, commit)
	if err != nil || same {
		return err
	}
	differs := fmt.Errorf(textQoryInBranch, shownPath(b.Ref), shortCommit(commit), shortCommit(r.Commit))
	if !r.Listed || b.Base == nil {
		return differs
	}
	unchanged, err := sameQory(ctx, git, dir, b.Base.Commit, commit)
	switch {
	case err != nil:
		return err
	case !unchanged:
		return fmt.Errorf(textQoryChanged, shownPath(b.Ref), shortCommit(b.Base.Commit))
	case !b.MergesFirst || BaseOf(r) == "":
		return differs
	}
	b.qoryBehind = differs
	return nil
}

// QoryUnchecked is the stop of a run whose working folder [Switch] checked out for a
// [CheckQory] that has not passed since: [textQoryInBranch], as Switch stops a run that
// merges no base first. It is nil when Switch left no check or CheckQory passed. A caller
// reads it before the first session, so no session starts with a .qory that is not the
// target version's, whatever kept the merge and its check from running.
func (b *WorkBranch) QoryUnchecked() error { return b.qoryBehind }

// sameQory reports whether the commits a and b of the repository at dir have the same
// .qory entry.
func sameQory(ctx context.Context, git gitRunner, dir, a, b string) (bool, error) {
	var entries [2]string
	for i, at := range []string{a, b} {
		out, err := git(ctx, dir, "ls-tree", at, "--", checkout.Dir)
		if err != nil {
			return false, gitFailed(err)
		}
		entries[i] = out
	}
	return entries[0] == entries[1], nil
}

// CheckQory is the check of .qory that [Switch] left for after the merge of the base before
// the first session, in dir, the working folder: a person's branch that was behind its base
// must have the .qory of the target version now, in its index, so also when the merge stopped
// on a conflict in other files. It stops with [textQoryAfterMerge] when it has not: the line
// has the branch, the target version and the base, and not qory's merge commit, which is on
// no forge. It does nothing when Switch left no check. The push of qory's
// merge commit then keeps the .qory of that commit, not the one the branch started with. base is the
// environment git starts from. Before any git, [safeAfterRun] checks dir. The diff lists a
// gitlink too, as [restoreLeftOut]'s does.
func CheckQory(ctx context.Context, dir string, base []string, b *WorkBranch) error {
	if b.qoryBehind == nil {
		return nil
	}
	ctx = hostgit.WithBase(ctx, proxygit.Env(base, nil))
	dir, err := filepath.Abs(dir)
	if err != nil {
		return local(err)
	}
	if err := safeAfterRun(ctx, dir); err != nil {
		return notSafe(b.Repositories[0], err)
	}
	git := stepGit(noRemote, "")
	var ids [2]string
	for i, at := range []string{"HEAD", TargetRef} {
		out, err := git(ctx, dir, "rev-parse", "--verify", at+"^{commit}")
		if err != nil {
			return gitFailed(err)
		}
		ids[i] = strings.TrimSpace(out)
	}
	_, err = git(ctx, dir, "diff", "--cached", "--quiet", "--no-ext-diff", "--ignore-submodules=none", TargetRef, "--", checkout.Dir)
	if ge := (*gitError)(nil); errors.As(err, &ge) && ge.exit == 1 {
		return fmt.Errorf(textQoryAfterMerge, shownPath(b.Ref), shortCommit(ids[1]), shownPath(BaseOf(b.Repositories[0])))
	}
	if err != nil {
		return gitFailed(err)
	}
	b.qoryBehind = nil
	// A merge that stopped on a conflict has the base's .qory in its merge-start commit.
	if !b.Repositories[0].conflict.open {
		b.Repositories[0].qoryAt = ids[0]
	}
	return nil
}

// removedByBranch is the set of paths, with forward slashes, that the commit at HEAD does
// not have and the target version has: nil outside a branch. The image's copy, made at
// or before the target version, may still have those files.
func removedByBranch(ctx context.Context, dir string) (map[string]bool, error) {
	if _, err := git(ctx, dir, "rev-parse", "--verify", "--quiet", TargetRef); err != nil {
		var ge *gitError
		if errors.As(err, &ge) && ge.exit == 1 {
			return nil, nil
		}
		return nil, gitFailedIn(err)
	}
	out, err := git(ctx, dir, "diff", "--name-only", "-z", "--no-renames", "--diff-filter=D", TargetRef, "HEAD", "--")
	if err != nil {
		return nil, gitFailedIn(err)
	}
	removed := map[string]bool{}
	for _, path := range strings.Split(out, "\x00") {
		if path != "" {
			removed[path] = true
		}
	}
	return removed, nil
}

// shortCommit is the first twelve characters of commit, as the fetch's line shows one.
func shortCommit(commit string) string {
	if len(commit) > 12 {
		return commit[:12]
	}
	return commit
}
