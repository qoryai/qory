package preparation

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/qoryai/integrations/contracts"

	"github.com/qoryai/qory/internal/checkout"
	"github.com/qoryai/qory/internal/exports"
	"github.com/qoryai/qory/internal/hostgit"
	"github.com/qoryai/qory/internal/integration"
	"github.com/qoryai/qory/internal/proxygit"
	"github.com/qoryai/qory/internal/render"
	"github.com/qoryai/qory/internal/runtemp"
)

// The words of the merge of a repository's base branch into the work branch, as
// [textOutboxCommitted] has them: the fix on line 1, then the cause and the values on indented
// lines. %[1]s is the base branch, %[2]s the repository, and %[3]s git's last line.
const (
	textMergeRead      = "qory run: Check that qory can reach repository %[2]s.\n  Reading branch %[1]s failed: %[3]s"
	textMergeNoCommon  = "qory run: Merge branch %[1]s into the work branch of repository %[2]s by hand.\n  The two branches have no commit in common."
	textMergeShallow   = "qory run: Merge branch %[1]s into the work branch of repository %[2]s by hand.\n  The fetched history does not reach a commit that both branches have."
	textMergeDiffers   = "qory run: Remove the merge setting from .gitattributes or .git/info/attributes, or use git 2.43 or later.\n  git's merge of branch %[1]s in repository %[2]s differs from qory's."
	textMergeNotUndone = "qory run: Start the work item again in a new working folder.\n  Undoing the merge of branch %[1]s in repository %[2]s failed: %[3]s"
	textMergePutBack   = "qory run: Start the work item again in a new working folder.\n  Putting back the files that qory set aside failed: %[3]s"
	textMergeQory      = "qory run: Merge branch %[1]s into the work branch of repository %[2]s by hand.\n  The two branches conflict in .qory/."
	textMergeOpen      = "qory run: Leave no merge in progress in the working folder of repository %[2]s.\n  qory did not start that merge."
	textMergeUnsafe    = "qory run: Start the work item again in a new working folder.\n  The check of the working folder of repository %[2]s failed: %[3]s"
	textMergeFailed    = "qory run: Start the work item again.\n  The merge of branch %[1]s in repository %[2]s failed: %[3]s"
	textMergeHeadOther = ".git/MERGE_HEAD has commit %s, not the base branch's commit %s"
	textMergeHeadBad   = ".git/MERGE_HEAD does not contain one commit id"
	textAbortUnsafe    = "qory run: Start the next run of the work item in a new working folder.\n  The check of the working folder of repository %[2]s failed: %[3]s"
	textAbortFailed    = "qory run: Start the next run of the work item in a new working folder.\n  Aborting the merge of branch %[1]s in repository %[2]s failed: %[3]s"
)

// gitLine is the last line that git printed for err, or err's text, printable and with no
// password of a URL.
func gitLine(err error) string {
	line := err.Error()
	var ge *gitError
	if errors.As(err, &ge) {
		for l := range strings.Lines(ge.output) {
			if t := strings.TrimSpace(l); t != "" {
				line = t
			}
		}
	}
	return integration.Printable(exports.HideURLError(errors.New(line)).Error())
}

// MergeStartRef is the ref under which [MergeBase] keeps the merge-start commit of a merge
// with conflicts in the checkout. No push reaches it: a push names the work branch alone.
const MergeStartRef = "refs/qory/merge-start"

// MergeState is what [MergeBase] did: the values of the base member of the next-session
// request.
type MergeState string

// The states of a merge of the base.
const (
	// MergeCurrent is a base whose head is in the history of the work branch already: qory
	// made no merge commit.
	MergeCurrent MergeState = "current"
	// MergeMerged is a merge with no conflict: HEAD is qory's merge commit.
	MergeMerged MergeState = "merged"
	// MergeConflicted is a merge with conflicts, left in progress for the next session, with
	// MERGE_HEAD at the base's head.
	MergeConflicted MergeState = "conflicted"
)

// MergeResult is the result of [MergeBase].
type MergeResult struct {
	// State is "" when the target has no base branch to merge: no default branch, or none at
	// the forge.
	State MergeState
	// BaseVersion is the head of the base branch that qory merged or tried to merge, in full.
	BaseVersion string
	// DraftVersion is HEAD of the working folder before the merge, in full.
	DraftVersion string
	// Conflicts is the paths with conflicts of a [MergeConflicted], in the order git
	// merge-tree lists them.
	Conflicts []string
}

// mergeConflict is the merge with conflicts that [MergeBase] left in a repository: head and
// base are its parents, start the merge-start commit, paths the paths with conflicts, each
// ended by NUL, and open is whether the merge is still the one that the next [commitLeft]
// takes. kept lists, each ended by a space, the commits that [commitLeft] made of a resolution
// that still has the conflict markers of start: head is the last of them.
type mergeConflict struct {
	head, base, start, paths, kept string
	open                           bool
}

// mergeError is a failure of [MergeBase] or [AbortMerge], or a refusal of the merge that a
// [Push] found, with the run's end code.
type mergeError struct {
	code contracts.EndCode
	text string
}

func (e *mergeError) Error() string { return e.text }

// EndCode is forge_unreachable for a read through the run's gateway, and
// repository_check_failed for any other step.
func (e *mergeError) EndCode() contracts.EndCode { return e.code }

// MergeStart is the merge-start commit of the last merge with conflicts that [MergeBase] made
// in the run's target, in full, "" for none: the commit of git merge-tree --write-tree of the
// draft head and the base version, conflict markers included, with both as parents. qory
// recorded it before any later session started; [AbortMerge] drops it. A later merge with
// conflicts replaces it.
func (b *WorkBranch) MergeStart() string { return b.MergeStartIn(0) }

// MergeStartIn is [WorkBranch.MergeStart] of the folder of the repository i of b.
func (b *WorkBranch) MergeStartIn(i int) string {
	if i >= len(b.Repositories) {
		return ""
	}
	return b.Repositories[i].conflict.start
}

// UnfinishedMergeCommits is, oldest first and in full, each commit with one parent that a
// [Push] made of a resolution that still had the conflict markers of [WorkBranch.MergeStart]:
// it has the base's changes without the base version as a parent. It is nil when MergeStart
// is "" or no such commit exists. [ChangedPath] counts the one on the draft's head from
// MergeStart, and a merge of the base on one of them from that commit.
func (b *WorkBranch) UnfinishedMergeCommits() []string { return b.UnfinishedMergeCommitsIn(0) }

// UnfinishedMergeCommitsIn is [WorkBranch.UnfinishedMergeCommits] of the folder of the
// repository i of b.
func (b *WorkBranch) UnfinishedMergeCommitsIn(i int) []string {
	if b.MergeStartIn(i) == "" || b.Repositories[i].conflict.kept == "" {
		return nil
	}
	return strings.Fields(b.Repositories[i].conflict.kept)
}

// BaseIn is the [BranchBase] of the folder of the repository i of b: [WorkBranch.Base] for
// the working folder, and for any other folder where its branch meets its base, which a merge
// of its base moves as for the working folder; nil for none.
func (b *WorkBranch) BaseIn(i int) *BranchBase {
	if i == 0 {
		return b.Base
	}
	if i >= len(b.Repositories) || b.Repositories[i].base.Commit == "" {
		return nil
	}
	base := b.Repositories[i].base
	return &base
}

// PushedBaseIn is the [WorkBranch.BaseIn] of the folder of the repository i of b as its branch at
// the forge has it: without the merge that no push carried there yet, see [WorkRepository.Held].
func (b *WorkBranch) PushedBaseIn(i int) *BranchBase {
	if i >= len(b.Repositories) || !b.Repositories[i].Held() {
		return b.BaseIn(i)
	}
	base := b.Repositories[i].pushedBase
	if base.Commit == "" {
		return nil
	}
	return &base
}

// setBaseIn sets the [WorkBranch.BaseIn] of the folder of the repository i of b to base.
func (b *WorkBranch) setBaseIn(i int, base BranchBase) {
	if i == 0 {
		b.Base = &base
		return
	}
	b.Repositories[i].base = base
}

// MergeOpen reports whether a merge with conflicts that [MergeBase] or [MergeFolder] left in
// a folder of the run is still in progress: no [Push] committed it, and no [AbortMerge]
// ended it.
func (b *WorkBranch) MergeOpen() bool {
	return slices.ContainsFunc(b.Repositories, func(r WorkRepository) bool { return r.conflict.open })
}

// ConflictedPaths is the paths with conflicts of the merge that [MergeBase] left in progress
// in the run's target, in the order git merge-tree lists them; nil when no merge is in
// progress there.
func (b *WorkBranch) ConflictedPaths() []string { return b.ConflictedPathsIn(0) }

// ConflictedPathsIn is [WorkBranch.ConflictedPaths] of the folder of the repository i of b.
func (b *WorkBranch) ConflictedPathsIn(i int) []string {
	if i >= len(b.Repositories) || !b.Repositories[i].conflict.open || b.Repositories[i].conflict.paths == "" {
		return nil
	}
	return strings.Split(strings.TrimSuffix(b.Repositories[i].conflict.paths, "\x00"), "\x00")
}

// RemoveMergeHistory removes the history repository of [MergeBase] of each folder, if there
// is one. A later MergeBase makes a new one. While a merge with conflicts is open in a
// folder, it removes nothing of that folder: the commit that ends the merge reads the
// merge-start commit from that repository.
func (b *WorkBranch) RemoveMergeHistory() {
	for i := range b.Repositories {
		if r := &b.Repositories[i]; !r.conflict.open {
			r.dropMergeHistory()
		}
	}
}

// DropMergeHistory removes the history repository of [MergeBase] of each folder, if there is
// one, also while a merge with conflicts is open: at the run's end, when no later commit
// reads it.
func (b *WorkBranch) DropMergeHistory() {
	for i := range b.Repositories {
		b.Repositories[i].dropMergeHistory()
	}
}

// dropMergeHistory removes the history repository of r, if there is one.
func (r *WorkRepository) dropMergeHistory() {
	if r.mergeHistory != "" {
		os.RemoveAll(r.mergeHistory)
		r.mergeHistory = ""
	}
}

// MergeBase merges the head of the default branch of the run's target, read at the forge
// through read, into the work branch in dir, the working folder, with git merge --no-ff, never
// rebasing. It returns the state:
//   - [MergeCurrent] when that head is in the history of HEAD, and no merge is made; [WorkBranch.Base]
//     moves to it, as after a session that committed a merge;
//   - [MergeMerged] when HEAD is qory's merge commit now, held until a push carries it to the
//     branch, see [WorkRepository.Held], and [WorkBranch.Base] moves to the base's head;
//   - [MergeConflicted] when the merge has conflicts: it stays in progress, with MERGE_HEAD at
//     the base's head, and [WorkBranch.MergeStart] is set, with [MergeStartRef] at it.
//
// A target with no default branch, or with none at the forge, gets a result with no state, and
// nothing changes.
//
// Every decision rests on a history repository that qory makes outside the working folder and
// that no session writes: the session's commits come into it by a fetch from the working
// folder, which checks each object's id, and the base by a fetch through read. The history
// there is deepened, in doubling steps, until no shallow commit is above the merge bases,
// their own merge bases included; a plain fetch brings a new base head into the history that
// an earlier call fetched. git merge-tree there gives the merge. Then the working folder gets
// that history and git merge runs there; a merge that is not the one worked out is undone.
//
// An error is a *mergeError with the run's end code, and leaves HEAD, the index and the files
// as they were. Before the merge, [safeFolder] checks the folder, since an agent could write
// its .git, and the way to the folder of a change request.
func MergeBase(ctx context.Context, dir string, base []string, b *WorkBranch, read proxygit.Proxy) (MergeResult, error) {
	return MergeFolder(ctx, dir, base, b, 0, read)
}

// MergeFolder is [MergeBase] for the folder of the repository i of b: it merges
// [BaseOf] that repository into its branch, and moves the folder's [WorkBranch.BaseIn]. A
// folder with no base gets a result with no state.
func MergeFolder(ctx context.Context, dir string, base []string, b *WorkBranch, i int, read proxygit.Proxy) (MergeResult, error) {
	if i >= len(b.Repositories) {
		return MergeResult{}, nil
	}
	return mergeInto(ctx, dir, base, b, i, read, mergeOf{ref: BaseOf(b.Repositories[i]), moves: true})
}

// MergeClean is [MergeFolder] that makes only a merge with no conflict. For a merge with
// conflicts it returns the same result and leaves the folder as it was, so the checks of the
// session's commit run on that commit: [MergeConflicts] then makes the merge.
func MergeClean(ctx context.Context, dir string, base []string, b *WorkBranch, i int, read proxygit.Proxy) (MergeResult, error) {
	if i >= len(b.Repositories) {
		return MergeResult{}, nil
	}
	return mergeInto(ctx, dir, base, b, i, read, mergeOf{ref: BaseOf(b.Repositories[i]), moves: true, clean: true})
}

// MergeConflicts makes the merge with conflicts that [MergeClean] did not make, of the base
// version of result, and leaves it in progress as [MergeFolder] does. It does nothing for any
// other result, and while a merge with conflicts is in progress in the folder.
func MergeConflicts(ctx context.Context, dir string, base []string, b *WorkBranch, i int, read proxygit.Proxy, result MergeResult) error {
	if result.State != MergeConflicted || b.Repositories[i].conflict.open {
		return nil
	}
	_, err := mergeInto(ctx, dir, base, b, i, read, mergeOf{ref: BaseOf(b.Repositories[i]), tip: result.BaseVersion, moves: true})
	return err
}

// mergeOf is the merge that [mergeInto] makes.
type mergeOf struct {
	// ref is the branch that it merges, "" for none, and tip the commit of ref to merge, "" for
	// the head that ref has at the forge.
	ref, tip string
	// moves is whether the merge moves the folder's [WorkBranch.BaseIn]: true for the
	// folder's base, and false for the new commits of a person's branch, see
	// [WorkBranch.catchUp].
	moves bool
	// clean is whether a merge with conflicts leaves the folder as it was, see [MergeClean].
	clean bool
}

// errQoryMoved is the error of [mergeInto] for a merge of a person's new commits that would
// change .qory in the working folder. Nothing has changed there.
var errQoryMoved = errors.New("the new commits change .qory")

// mergeInto is [MergeFolder] for the merge m. The new commits of a person's branch must leave the
// .qory of the working folder, which the run was composed from, as the run has it: a merge
// that would change it is [errQoryMoved], before any git writes the folder.
func mergeInto(ctx context.Context, dir string, base []string, b *WorkBranch, i int, read proxygit.Proxy, m mergeOf) (MergeResult, error) {
	ref, tip, moves := m.ref, m.tip, m.moves
	if ref == "" {
		return MergeResult{}, nil
	}
	ctx = hostgit.WithBase(ctx, proxygit.Env(base, nil))
	dir, err := filepath.Abs(dir)
	if err != nil {
		return MergeResult{}, local(err)
	}
	r := &b.Repositories[i]
	folder := filepath.Join(dir, filepath.FromSlash(r.Dir))
	stop := func(code contracts.EndCode, text, line string) error {
		return &mergeError{code, fmt.Sprintf(text, shownPath(ref), shownPath(r.Path), line)}
	}
	failed := func(text string) error { return stop(contracts.EndCodeRepositoryCheckFailed, text, "") }
	gitFailedWith := func(err error) error {
		return stop(contracts.EndCodeRepositoryCheckFailed, textMergeFailed, gitLine(err))
	}
	readFailed := func(err error) error { return stop(contracts.EndCodeForgeUnreachable, textMergeRead, gitLine(err)) }
	if err := safeFolder(ctx, dir, folder); err != nil {
		return MergeResult{}, stop(contracts.EndCodeRepositoryCheckFailed, textMergeUnsafe, unsafeCause(err))
	}
	got, err := readMergeHead(folder)
	if c := r.conflict; err == nil && c.open && got == c.base {
		// commitLeft kept the merge open: a resolution still has the markers.
		head, err := stepGit(noRemote, "")(ctx, folder, "rev-parse", "--verify", "HEAD")
		if err != nil {
			return MergeResult{}, gitFailedWith(err)
		}
		return MergeResult{State: MergeConflicted, BaseVersion: c.base, DraftVersion: strings.TrimSpace(head), Conflicts: b.ConflictedPathsIn(i)}, nil
	}
	if err != nil || got != "" {
		return MergeResult{}, failed(textMergeOpen)
	}
	git := stepGit(noRemote, "")
	out, err := git(ctx, folder, "rev-parse", "--verify", "HEAD")
	if err != nil {
		return MergeResult{}, gitFailedWith(err)
	}
	head := strings.TrimSpace(out)
	if tip == "" {
		if tip, err = remoteHead(ctx, stepGit(&read, ""), folder, b.system, r.Path, ref); err != nil {
			return MergeResult{}, readFailed(err)
		}
	}
	if tip == "" {
		return MergeResult{DraftVersion: head}, nil
	}
	// historyFailed is the error of a step on the history: a fetch through read, or a git
	// there.
	historyFailed := func(err error) error {
		var shallow *shallowError
		var forge *forgeError
		switch {
		case errors.As(err, &shallow):
			return failed(shallow.text)
		case errors.As(err, &forge):
			return readFailed(forge.err)
		}
		return gitFailedWith(err)
	}
	h, err := b.openMergeHistory(ctx, r, folder, read, r.Commit, tip)
	if err != nil {
		return MergeResult{}, historyFailed(err)
	}
	if err := h.fetchLocal(ctx, folder, head); err != nil {
		return MergeResult{}, gitFailedWith(err)
	}
	if !h.has(ctx, tip) {
		if _, err := h.read(ctx, h.dir, "fetch", "--quiet", "--no-tags", "--no-write-fetch-head", "--", h.url, tip); err != nil {
			return MergeResult{}, historyFailed(forgeFetch(err))
		}
	}
	bases, err := h.deepen(ctx, r.Commit, head, tip)
	if err != nil {
		return MergeResult{}, historyFailed(err)
	}
	result := MergeResult{BaseVersion: tip, DraftVersion: head}
	// done records tip as a base version of the run, whose history the run's commits leave out.
	done := func(state MergeState) (MergeResult, error) {
		if !slices.Contains(r.baseVersions(), tip) {
			r.bases += tip + " "
		}
		result.State = state
		return result, nil
	}
	tipTree, err := h.read(ctx, h.dir, "rev-parse", "--verify", tip+"^{tree}")
	if err != nil {
		return MergeResult{}, gitFailedWith(err)
	}
	// The branch has tip in its history now, by this merge or an earlier one: tip is where it
	// meets the base.
	moveBase := func() {
		if moves {
			b.setBaseIn(i, BranchBase{Commit: tip, Tree: strings.TrimSpace(tipTree)})
		}
	}
	if len(bases) == 1 && bases[0] == tip {
		moveBase()
		return done(MergeCurrent)
	}
	tree, conflicts, clean, err := h.mergeTree(ctx, head, tip)
	if err != nil {
		return MergeResult{}, gitFailedWith(err)
	}
	paths := conflictPaths(conflicts)
	result.Conflicts = paths
	if slices.ContainsFunc(paths, func(p string) bool { return p == checkout.Dir || strings.HasPrefix(p, checkout.Dir+"/") }) {
		return MergeResult{}, failed(textMergeQory)
	}
	if !moves && i == 0 {
		same, err := sameQory(ctx, h.read, h.dir, head, tree)
		if err != nil {
			return MergeResult{}, gitFailedWith(err)
		}
		if !same {
			return MergeResult{}, errQoryMoved
		}
	}
	if !clean && m.clean {
		return done(MergeConflicted)
	}
	wants := []string{head, tip}
	var start string
	if !clean {
		if start, err = h.commitTree(ctx, head, tip, fmt.Sprintf(mergeStartMessage, ref), tree); err != nil {
			return MergeResult{}, gitFailedWith(err)
		}
		wants = append(wants, start)
	}
	if err := h.copyInto(ctx, folder, wants); err != nil {
		return MergeResult{}, gitFailedWith(err)
	}
	merged := tree
	if !clean {
		merged = start
	}
	setup := b.setupChanges[r.Dir]
	kept, err := setAside(ctx, git, h, folder, head, merged, setup)
	if err != nil {
		return MergeResult{}, gitFailedWith(err)
	}
	// putBack is the end of a merge that did not happen: the entries go back as they were.
	putBackOn := func(err error) (MergeResult, error) {
		if perr := putBack(folder, kept); perr != nil {
			return MergeResult{}, stop(contracts.EndCodeRepositoryCheckFailed, textMergePutBack, gitLine(perr))
		}
		return MergeResult{}, err
	}
	// putBackAfter is the end of a merge that happened: an entry goes back where it merges. An
	// entry that went missing undoes the merge, and the entries go back as they were.
	putBackAfter := func() error {
		changed, err := putBackMerged(ctx, h, folder, head, kept, paths, setup)
		if err != nil {
			if uerr := undoMerge(ctx, stepGit(noRemote, "", identity...), folder, head); uerr != nil {
				return stop(contracts.EndCodeRepositoryCheckFailed, textMergeNotUndone, gitLine(uerr))
			}
			_, err = putBackOn(gitFailedWith(err))
			return err
		}
		for _, path := range changed {
			if _, ok := setup[path]; ok {
				if digest, err := entryDigest(folder, path); err == nil {
					setup[path] = digest
				}
			}
		}
		return nil
	}
	merge := stepGit(noRemote, "", identity...)
	_, err = hostRunnerOf(noRemote, false, slices.Concat(stepOptions(folder), mergeOptions(head)), "", append(slices.Clone(identity), ceiling(folder)))(
		ctx, folder, "merge", "--quiet", "--no-ff", "--no-edit", "--no-verify", "--no-gpg-sign", tip)
	exit := 0
	if ge := (*gitError)(nil); errors.As(err, &ge) {
		exit = ge.exit
	} else if err != nil {
		exit = -1
	}
	same := false
	switch {
	case clean && exit == 0:
		same = mergedAs(ctx, merge, folder, head, tip, tree)
	case !clean && exit == 1:
		same = conflictedAs(ctx, merge, folder, head, tip, conflicts)
	}
	if !same {
		if uerr := undoMerge(ctx, merge, folder, head); uerr != nil {
			return MergeResult{}, stop(contracts.EndCodeRepositoryCheckFailed, textMergeNotUndone, gitLine(uerr))
		}
		if exit != 0 && exit != 1 && err != nil {
			return putBackOn(gitFailedWith(err))
		}
		return putBackOn(failed(textMergeDiffers))
	}
	if clean {
		if err := putBackAfter(); err != nil {
			return MergeResult{}, err
		}
		if moves {
			out, err := git(ctx, folder, "rev-parse", "--verify", "HEAD")
			if err != nil {
				return MergeResult{}, gitFailedWith(err)
			}
			if before := b.BaseIn(i); !r.Held() && before != nil {
				r.pushedBase = *before
			}
			r.held, r.heldBase = strings.TrimSpace(out), tip
		}
		moveBase()
		return done(MergeMerged)
	}
	if _, err := git(ctx, folder, "update-ref", MergeStartRef, start); err != nil {
		if uerr := undoMerge(ctx, merge, folder, head); uerr != nil {
			return MergeResult{}, stop(contracts.EndCodeRepositoryCheckFailed, textMergeNotUndone, gitLine(uerr))
		}
		return putBackOn(gitFailedWith(err))
	}
	// The session starts from the bytes that the merge-start commit has, git merge's labels
	// aside, so a file that it leaves as it is changes nothing from that commit.
	if err := startFiles(ctx, h, folder, start, paths); err != nil {
		_, _ = git(ctx, folder, "update-ref", "-d", MergeStartRef)
		if uerr := undoMerge(ctx, merge, folder, head); uerr != nil {
			return MergeResult{}, stop(contracts.EndCodeRepositoryCheckFailed, textMergeNotUndone, gitLine(uerr))
		}
		return putBackOn(gitFailedWith(err))
	}
	if err := putBackAfter(); err != nil {
		// The ref is only for the sessions, and the merge is undone.
		_, _ = git(ctx, folder, "update-ref", "-d", MergeStartRef)
		return MergeResult{}, err
	}
	r.conflict = mergeConflict{head: head, base: tip, start: start, paths: strings.Join(paths, "\x00") + "\x00", open: true}
	return done(MergeConflicted)
}

// mergeStartMessage is the message of a merge-start commit, with the branch that it merges.
const mergeStartMessage = "Merge branch %s, with conflict markers"

// identity is the author and the committer of the commits that qory makes, as [commitLeft]
// has them.
var identity = []string{"GIT_AUTHOR_NAME=" + commitName, "GIT_AUTHOR_EMAIL=" + commitEmail, "GIT_COMMITTER_NAME=" + commitName, "GIT_COMMITTER_EMAIL=" + commitEmail}

// mergeOptions are the options of the merges of [MergeBase], in the history repository and in
// the working folder alike: no reuse of a recorded resolution, which a folder under .git turns
// on, conflict markers with no base part, as [unfinished] reads them, and the attributes of
// head's tree, not of the files.
// shortcut: git before 2.43 has no attr.tree, so a merge driver of .gitattributes, such as
// union, merges in the working folder alone and the merge stops as not the one worked out;
// replace it when the oldest git that qory takes has attr.tree.
func mergeOptions(head string) []string {
	return []string{"-c", "rerere.enabled=false", "-c", "merge.conflictStyle=merge", "-c", "attr.tree=" + head}
}

// conflictPaths is the path of each unmerged entry of [mergeHistory.mergeTree], once each.
func conflictPaths(conflicts []string) []string {
	var paths []string
	for _, entry := range conflicts {
		if _, path, ok := strings.Cut(entry, "\t"); ok && !slices.Contains(paths, path) {
			paths = append(paths, path)
		}
	}
	return paths
}

// mergedAs reports whether HEAD of the repository at dir is a merge commit with the parents
// head and tip, in this order and no other, and the tree tree.
func mergedAs(ctx context.Context, git gitRunner, dir, head, tip, tree string) bool {
	out, err := git(ctx, dir, "show", "--no-patch", "--format=%T %P", "HEAD")
	return err == nil && slices.Equal(strings.Fields(out), []string{tree, head, tip})
}

// conflictedAs reports whether the repository at dir has a merge of tip in progress on head
// with the unmerged entries conflicts, as git ls-files -u -z lists them, sorted.
func conflictedAs(ctx context.Context, git gitRunner, dir, head, tip string, conflicts []string) bool {
	if got, err := readMergeHead(dir); err != nil || got != tip {
		return false
	}
	out, err := git(ctx, dir, "rev-parse", "--verify", "HEAD")
	if err != nil || strings.TrimSpace(out) != head {
		return false
	}
	out, err = git(ctx, dir, "ls-files", "-u", "-z")
	return err == nil && slices.Equal(sortedFields(out), conflicts)
}

// undoMerge takes the repository at dir back to head: it aborts a merge in progress and resets
// a merge commit, keeping each change that the merge did not make. A test replaces it to see
// an undo that fails.
var undoMerge = func(ctx context.Context, git gitRunner, dir, head string) error {
	// git merge --abort and git reset --merge refuse a file that a put-back wrote again with the
	// merge's content, until the index has its new stat.
	if _, err := git(ctx, dir, "update-index", "-q", "--unmerged", "--refresh"); err != nil {
		return err
	}
	if got, _ := readMergeHead(dir); got != "" {
		if _, err := git(ctx, dir, "merge", "--abort"); err != nil {
			return err
		}
	}
	out, err := git(ctx, dir, "rev-parse", "--verify", "HEAD")
	if err != nil {
		return err
	}
	if strings.TrimSpace(out) != head {
		_, err = git(ctx, dir, "reset", "--quiet", "--merge", head)
	}
	return err
}

// sortedFields is the NUL-separated fields of out, with no empty one, sorted.
func sortedFields(out string) []string {
	fields := slices.DeleteFunc(strings.Split(out, "\x00"), func(s string) bool { return s == "" })
	slices.Sort(fields)
	return fields
}

// AbortMerge aborts the merge of the base that [MergeBase] left in progress in the run's
// target in dir, the working folder, with git merge --abort, and drops
// [WorkBranch.MergeStart] and its ref. It does nothing when no merge that qory started is in
// progress: MERGE_HEAD is not the base version that qory merged, or a [Push] committed the
// merge. Before the abort, [safeFolder] checks each folder. An error is a *mergeError.
func AbortMerge(ctx context.Context, dir string, base []string, b *WorkBranch) error {
	var errs []error
	for i := range b.Repositories {
		errs = append(errs, abortIn(ctx, dir, base, b, i))
	}
	return errors.Join(errs...)
}

// abortIn is [AbortMerge] in the folder of the repository i of b.
func abortIn(ctx context.Context, dir string, base []string, b *WorkBranch, i int) error {
	if !b.Repositories[i].conflict.open {
		return nil
	}
	ctx = hostgit.WithBase(ctx, proxygit.Env(base, nil))
	dir, err := filepath.Abs(dir)
	if err != nil {
		return local(err)
	}
	r := &b.Repositories[i]
	folder := filepath.Join(dir, filepath.FromSlash(r.Dir))
	failed := func(text, line string) error {
		return &mergeError{contracts.EndCodeRepositoryCheckFailed, fmt.Sprintf(text, shownPath(BaseOf(*r)), shownPath(r.Path), line)}
	}
	if err := safeFolder(ctx, dir, folder); err != nil {
		return failed(textAbortUnsafe, unsafeCause(err))
	}
	if got, err := readMergeHead(folder); err != nil || got != r.conflict.base {
		return nil
	}
	git := stepGit(noRemote, "")
	if _, err := git(ctx, folder, "merge", "--abort"); err != nil {
		return failed(textAbortFailed, gitLine(err))
	}
	// The ref is only for the sessions; qory never reads it back, so one that stays is harmless.
	_, _ = git(ctx, folder, "update-ref", "-d", MergeStartRef)
	r.conflict = mergeConflict{}
	return nil
}

// errMergeHeadBad is the error of a .git/MERGE_HEAD that is not one commit id.
var errMergeHeadBad error = &mergeError{contracts.EndCodeRepositoryCheckFailed, textMergeHeadBad}

// readMergeHead is the commit that .git/MERGE_HEAD of the repository at dir names, "" when
// there is no such file. It reads the file once and follows no link: a file that is not a
// regular one, or that is not one full commit id on one line, is an error.
func readMergeHead(dir string) (string, error) { return mergeHeadOf(filepath.Join(dir, ".git")) }

// mergeHeadOf is [readMergeHead] of the git folder gitDir.
func mergeHeadOf(gitDir string) (string, error) {
	f, err := os.OpenFile(filepath.Join(gitDir, "MERGE_HEAD"), os.O_RDONLY|render.OpenFlags, 0)
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", errMergeHeadBad
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return "", errMergeHeadBad
	}
	data, err := io.ReadAll(io.LimitReader(f, 256))
	id, ok := strings.CutSuffix(string(data), "\n")
	if err != nil || !ok || !CommitID(id) || strings.ToLower(id) != id {
		return "", errMergeHeadBad
	}
	return id, nil
}

// commitMerge commits the index of the repository at dir as a merge of HEAD and base, with
// message, as [commitName], and moves HEAD's branch to it while HEAD is where it was.
func commitMerge(ctx context.Context, dir, message, base string) error {
	git := stepGit(noRemote, "")
	tree, err := git(ctx, dir, "write-tree")
	if err != nil {
		return err
	}
	head, err := git(ctx, dir, "rev-parse", "--verify", "HEAD")
	if err != nil {
		return err
	}
	head = strings.TrimSpace(head)
	commit, err := stepGit(noRemote, "", identity...)(ctx, dir, "commit-tree", "--no-gpg-sign", "-p", head, "-p", base, "-m", message, strings.TrimSpace(tree))
	if err != nil {
		return err
	}
	_, err = git(ctx, dir, "update-ref", "HEAD", strings.TrimSpace(commit), head)
	return err
}

// presentCommits is each of ids that the repository at dir has as a commit. A commit that a
// repository lacks has no part in its history, so leaving it out of a rev-list's exclusions
// changes nothing.
func presentCommits(ctx context.Context, git gitRunner, dir string, ids []string) []string {
	var present []string
	for _, id := range ids {
		if _, err := git(ctx, dir, "cat-file", "-e", id+"^{commit}"); err == nil {
			present = append(present, id)
		}
	}
	return present
}

// baseVersions is each base version that [MergeBase] merged or tried to merge in r.
func (r WorkRepository) baseVersions() []string { return strings.Fields(r.bases) }

// excluded is each of ids as a rev-list exclusion.
func excluded(ids []string) []string {
	out := make([]string, len(ids))
	for i, id := range ids {
		out[i] = "^" + id
	}
	return out
}

// mergeHistory is the history repository of [MergeBase]: a bare repository that qory made
// outside the working folder, which no session writes, so its shallow file and its objects
// are qory's.
type mergeHistory struct {
	// read is a git through the read proxy, and commit a git with qory's identity, both run
	// in dir.
	read, commit gitRunner
	dir, url     string
	// env are more variables of the git of mergeTree, as read and commit have them.
	env []string
}

// commitTree makes the commit of tree with the parents head and tip, and returns it.
func (h *mergeHistory) commitTree(ctx context.Context, head, tip, message, tree string) (string, error) {
	out, err := h.commit(ctx, h.dir, "commit-tree", "--no-gpg-sign", "-p", head, "-p", tip, "-m", message, tree)
	return strings.TrimSpace(out), err
}

// openMergeHistory is the history repository of b, made at the first call with the commits
// start and tip fetched at depth one by their ids through read. folder is the working folder of
// the target, whose object format the repository takes.
func (b *WorkBranch) openMergeHistory(ctx context.Context, r *WorkRepository, folder string, read proxygit.Proxy, start, tip string) (*mergeHistory, error) {
	h := &mergeHistory{read: stepGit(&read, ""), commit: stepGit(noRemote, "", identity...), dir: r.mergeHistory,
		url: repoURL(b.system, r.Path)}
	if h.dir != "" {
		return h, nil
	}
	format, err := stepGit(noRemote, "")(ctx, folder, "rev-parse", "--show-object-format")
	if err != nil {
		return nil, err
	}
	if h.dir, err = runtemp.MkdirTemp("qory-merge-"); err != nil {
		return nil, err
	}
	// A history whose first fetch failed is not kept: the next call starts again.
	if _, err := h.read(ctx, h.dir, "init", "--quiet", "--bare", "--template=", "--object-format="+strings.TrimSpace(format)); err != nil {
		os.RemoveAll(h.dir)
		return nil, err
	}
	if _, err := h.read(ctx, h.dir, "fetch", "--quiet", "--no-tags", "--no-write-fetch-head", "--depth=1", "--", h.url, start, tip); err != nil {
		os.RemoveAll(h.dir)
		return nil, forgeFetch(err)
	}
	r.mergeHistory = h.dir
	return h, nil
}

// has reports whether the history has the commit id.
func (h *mergeHistory) has(ctx context.Context, id string) bool {
	_, err := h.read(ctx, h.dir, "cat-file", "-e", id+"^{commit}")
	return err == nil
}

// fetchLocal fetches head from the repository at folder, the working folder, into the history,
// when the history does not have it. The fetch checks the id of each object it takes, and
// takes no history that would need a new shallow commit, so the session's commits come in
// only on top of commits that the history has. [safeAfterRun] has checked folder.
func (h *mergeHistory) fetchLocal(ctx context.Context, folder, head string) error {
	if h.has(ctx, head) {
		return nil
	}
	fetch := hostRunnerOf(noRemote, true, slices.Concat(noMaintenance, localFetch), "", []string{ceiling(h.dir)})
	_, err := fetch(ctx, h.dir, "fetch", "--quiet", "--no-tags", "--no-write-fetch-head", "--", folder, head)
	return err
}

// copyInto fetches wants from the history into the repository at folder, the working folder,
// so that it has the same history as the history repository: --unshallow for a shallow one, as
// git documents it for a shallow source.
func (h *mergeHistory) copyInto(ctx context.Context, folder string, wants []string) error {
	git := stepGit(noRemote, "")
	out, err := git(ctx, folder, "rev-parse", "--is-shallow-repository")
	if err != nil {
		return err
	}
	history := "--update-shallow"
	if strings.TrimSpace(out) == "true" {
		history = "--unshallow"
	}
	fetch := hostRunnerOf(noRemote, true, slices.Concat(stepOptions(folder), localFetch, []string{"-c", "uploadpack.allowAnySHA1InWant=true"}), "", []string{ceiling(folder)})
	_, err = fetch(ctx, folder, slices.Concat([]string{"fetch", "--quiet", "--no-tags", "--no-write-fetch-head", history, "--", h.dir}, wants)...)
	return err
}

// forgeFetch is the error of a fetch of the history through the read proxy that failed with
// err: a *forgeError, unless the forge answered that it does not have a commit, which is no
// failure to reach it.
func forgeFetch(err error) error {
	var ge *gitError
	if errors.As(err, &ge) && (proxygit.NotOurRef.MatchString(ge.line) || proxygit.NotOurRef.MatchString(ge.output)) {
		return err
	}
	return &forgeError{err}
}

// forgeError is a fetch of the history through the read proxy that failed with err.
type forgeError struct{ err error }

func (e *forgeError) Error() string { return e.err.Error() }

// shallowError is a history that is not deep enough for the merge, with its text.
type shallowError struct{ text string }

func (e *shallowError) Error() string { return e.text }

// deepen deepens the history until [mergeHistory.enough] holds for head and tip, and returns
// their merge bases. Each fetch is history.go's git fetch --deepen through the read proxy, of
// start, the draft's commit at the forge, and tip, with a step that doubles from eight; a
// failed one is a *forgeError. A history with no common commit at its full depth, or one that a
// fetch does not deepen, is a *shallowError.
func (h *mergeHistory) deepen(ctx context.Context, start, head, tip string) ([]string, error) {
	for step := 8; ; step *= 2 {
		shallow, err := h.shallow()
		if err != nil {
			return nil, err
		}
		enough, bases, err := h.enough(ctx, shallow, 0, head, tip)
		switch {
		case err != nil:
			return nil, err
		case enough && len(bases) == 0:
			return nil, &shallowError{textMergeNoCommon}
		case enough:
			return bases, nil
		}
		if _, err := h.read(ctx, h.dir, "fetch", "--quiet", "--no-tags", "--no-write-fetch-head", "--deepen="+strconv.Itoa(step),
			"--", h.url, start, tip); err != nil {
			return nil, forgeFetch(err)
		}
		after, err := h.shallow()
		if err != nil {
			return nil, err
		}
		if slices.Equal(slices.Sorted(mapKeys(after)), slices.Sorted(mapKeys(shallow))) {
			return nil, &shallowError{textMergeShallow}
		}
	}
}

// mapKeys is the keys of m.
func mapKeys(m map[string]bool) func(func(string) bool) {
	return func(yield func(string) bool) {
		for k := range m {
			if !yield(k) {
				return
			}
		}
	}
}

// shallow is the set of the shallow commits of the history, empty for a full one.
func (h *mergeHistory) shallow() (map[string]bool, error) {
	data, err := os.ReadFile(filepath.Join(h.dir, "shallow"))
	if errors.Is(err, fs.ErrNotExist) {
		return map[string]bool{}, nil
	}
	if err != nil {
		return nil, err
	}
	set := map[string]bool{}
	for _, line := range strings.Fields(string(data)) {
		set[line] = true
	}
	return set, nil
}

// maxBaseDepth is the most levels of merge bases of merge bases that [mergeHistory.enough]
// follows; a history past it counts as not deep enough.
const maxBaseDepth = 16

// enough reports whether the history has every commit that a merge of a with others needs,
// and returns the merge bases: a full history, or one where no commit between a, others and
// their merge bases is shallow, and where, for two or more merge bases, the same holds for the
// merges that git makes of them, one after another, at depth+1. A history with no merge base
// is enough only when it is full.
// shortcut: the merge bases are folded in the order that git merge-base lists them, which
// merge-ort may not follow for three or more; replace it if a fixture shows a difference.
func (h *mergeHistory) enough(ctx context.Context, shallow map[string]bool, depth int, a string, others ...string) (bool, []string, error) {
	if depth > maxBaseDepth {
		return false, nil, nil
	}
	out, err := h.read(ctx, h.dir, slices.Concat([]string{"merge-base", "--all", a}, others)...)
	if ge := (*gitError)(nil); err != nil && !(errors.As(err, &ge) && ge.exit == 1) {
		return false, nil, err
	}
	bases := strings.Fields(out)
	if len(shallow) == 0 {
		return true, bases, nil
	}
	if len(bases) == 0 {
		return false, nil, nil
	}
	list, err := h.read(ctx, h.dir, slices.Concat([]string{"rev-list", a}, others, excluded(bases))...)
	if err != nil {
		return false, nil, err
	}
	for _, c := range strings.Fields(list) {
		if shallow[c] {
			return false, bases, nil
		}
	}
	for i := 1; i < len(bases); i++ {
		ok, _, err := h.enough(ctx, shallow, depth+1, bases[i], bases[:i]...)
		if err != nil || !ok {
			return false, bases, err
		}
	}
	return true, bases, nil
}

// mergeTree is git merge-tree --write-tree of head and tip in the history: the tree, conflict
// markers included, and, for a merge with conflicts, its unmerged entries as git ls-files -u
// -z lists them, sorted. clean is false for a merge with conflicts.
func (h *mergeHistory) mergeTree(ctx context.Context, head, tip string) (tree string, conflicts []string, clean bool, err error) {
	limit := limitOf("merge-tree")
	call, cancel := context.WithTimeoutCause(ctx, limit, errLimit)
	defer cancel()
	args := slices.Concat(hardened, protocols, noMaintenance, mergeOptions(head), []string{"merge-tree", "--write-tree", "-z", "--no-messages", head, tip})
	cmd, err := hostgit.Unchecked(call, h.dir, hostgit.Base(ctx), args...)
	if err != nil {
		return "", nil, false, err
	}
	cmd.Env = slices.Concat(proxygit.Env(cmd.Env, noRemote), []string{ceiling(h.dir)}, h.env)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	cmd.WaitDelay = time.Second
	hostgit.Group(cmd)
	err = cmd.Run()
	hostgit.StopGroup(cmd)
	var ee *exec.ExitError
	switch {
	case errors.Is(context.Cause(call), errLimit):
		return "", nil, false, &gitError{line: fmt.Sprintf(textStopped, "merge-tree", limit), exit: -1}
	case err == nil:
		clean = true
	case errors.As(err, &ee) && ee.ExitCode() == 1:
	case firstLine(stderr.String()) != "":
		return "", nil, false, &gitError{line: firstLine(stderr.String()), exit: -1, output: stderr.String()}
	default:
		return "", nil, false, err
	}
	// -z with --no-messages: the tree, NUL, then each unmerged entry and NUL.
	fields := strings.Split(stdout.String(), "\x00")
	tree = fields[0]
	if !CommitID(tree) {
		return "", nil, false, fmt.Errorf("git merge-tree printed no tree")
	}
	if clean {
		return tree, nil, true, nil
	}
	conflicts = sortedFields(strings.Join(fields[1:], "\x00"))
	return tree, conflicts, false, nil
}

// unfinished reports whether at, a commit of the repository at dir or its index when "", still
// has a conflict of the merge-start commit start at one of paths, each ended by NUL: a part of
// the file at start from a line that opens the conflict markers to the line that closes them,
// with no label read, as git merge labels its markers otherwise than git merge-tree. The files
// at start come from history, the history repository that qory keeps, not from the checkout,
// which the agent writes. A path that start or at lacks has none; any other failed read is an
// error.
func unfinished(ctx context.Context, git gitRunner, dir, history, start, paths, at string) (bool, error) {
	if history == "" {
		return false, errors.New("the history of the merge is gone")
	}
	read := stepGit(noRemote, "")
	// A missing commit and a missing path both read as none below.
	if _, err := read(ctx, history, "cat-file", "-e", start+"^{commit}"); err != nil {
		return false, err
	}
	for path := range strings.SplitSeq(paths, "\x00") {
		if path == "" {
			continue
		}
		before, ok, err := blobAt(ctx, read, history, start, path)
		if err != nil {
			return false, err
		}
		hunks := conflictHunks(before)
		if !ok || len(hunks) == 0 {
			continue
		}
		now, ok, err := blobAt(ctx, git, dir, at, path)
		if err != nil {
			return false, err
		}
		if !ok {
			continue
		}
		file := "\n" + strings.Join(withoutLabels(now), "\n") + "\n"
		for _, hunk := range hunks {
			if strings.Contains(file, "\n"+hunk+"\n") {
				return true, nil
			}
		}
	}
	return false, nil
}

// blobAt is the file at path of at, a commit of the repository at dir or its index when "",
// and whether at has a file there.
func blobAt(ctx context.Context, git gitRunner, dir, at, path string) (string, bool, error) {
	// The index's entry is stage 0, named, so a path such as 2:x is no stage of x.
	spec := at + ":" + path
	if at == "" {
		spec = ":0:" + path
	}
	id, err := git(ctx, dir, "rev-parse", "--verify", "--quiet", spec)
	if ge := (*gitError)(nil); errors.As(err, &ge) && ge.exit == 1 {
		return "", false, nil
	} else if err != nil {
		return "", false, err
	}
	id = strings.TrimSpace(id)
	// A gitlink or a folder has no lines.
	if kind, err := git(ctx, dir, "cat-file", "-t", id); err != nil || strings.TrimSpace(kind) != "blob" {
		return "", false, err
	}
	data, err := git(ctx, dir, "cat-file", "blob", id)
	return data, err == nil, err
}

// conflictHunks are the conflicts of a file with conflict markers, each its lines from the one
// that opens the markers to the one that closes them, joined by newlines, with no label.
func conflictHunks(file string) []string {
	var hunks []string
	var hunk []string
	for _, line := range withoutLabels(file) {
		switch {
		case line == "<<<<<<<":
			hunk = []string{line}
		case hunk == nil:
		case line == ">>>>>>>":
			hunks = append(hunks, strings.Join(append(hunk, line), "\n"))
			hunk = nil
		default:
			hunk = append(hunk, line)
		}
	}
	return hunks
}

// withoutLabels is each line of file, with a line that opens or closes conflict markers cut to
// the markers alone.
func withoutLabels(file string) []string {
	lines := strings.Split(strings.TrimSuffix(file, "\n"), "\n")
	for i, line := range lines {
		for _, marker := range []string{"<<<<<<<", ">>>>>>>"} {
			if rest, ok := strings.CutPrefix(line, marker); ok && (rest == "" || rest[0] == ' ') {
				lines[i] = marker
			}
		}
	}
	return lines
}
