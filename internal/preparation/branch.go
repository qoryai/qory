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
	textQoryInBranch    = "qory run: Commit %[2]s of %[1]s has a .qory folder that differs from the one at target version %[3]s, so the run did not start; the code is used\n  qory keeps the files of the run in .qory."
	textBaseFetch       = "qory could not read the commit where the work branch was cut: %s"
	textBaseLimit       = "the read of the history of the work branch took longer than %g seconds"
	textNoBase          = "qory run: inputs.json has no qory.branch_base; the run goes on.\n  Cause: %s"
	textNoCheckout      = "qory run: git cannot check out commit %[2]s of %[1]s, where the run starts, so the run did not start; the code is used\n  The checkout in %[3]s failed: %[4]s"
)

// errBaseLimit is the cause of a context that ran past [projectBaseLimit] in
// [WorkBranch.findBase].
var errBaseLimit = errors.New("the limit of the read of the branch base")

// limitError is the error of a read of the history that ran past limit.
type limitError struct{ limit time.Duration }

func (e limitError) Error() string { return fmt.Sprintf(textBaseLimit, e.limit.Seconds()) }

// limited is err, or a [limitError] when err ended a read that the context limited cut at
// its limit while ctx, the context that limited came from, was still running.
func limited(ctx, limitedCtx context.Context, err error) error {
	if err != nil && errors.Is(context.Cause(limitedCtx), errBaseLimit) && ctx.Err() == nil {
		return limitError{projectBaseLimit}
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
	// Ref is the branch's name, the same in each repository: qory/<work item id>.
	Ref string
	// Version is the repositories of the version the run starts from, nil with none, with the
	// commit of each repository that a [Push] of the run pushed. It may have repositories
	// that the run does not list, and those are not fetched.
	Version []Repository
	// Approved is true when Version is the one that an approval lists, not one that the run's
	// stage wrote: the run starts at its commit and moves to no later push.
	Approved bool
	// Pushed is every commit pushed by a run that a person did not cancel, from the work
	// item's record of pushed commits, oldest first; the run starts at the newest one of a
	// repository instead of at Version when that commit descends from the commit of Version, or
	// from the repository's target commit when Version has none. A push never drops a commit of
	// Pushed that the start does not have ([checkHead]). Cancelled is every commit that a
	// cancelled run pushed, and every commit that the run which wrote the start's version
	// pushed after the start and that no version of that run confirms. The caller has
	// checked each commit as a full commit id.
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
	// landed is each repository the last [Push] pushed, with the commit its branch is at.
	landed []Landed
	// mergeHistory is the folder of the history repository of [MergeBase], "" before the first.
	mergeHistory string
}

// BranchBase is a commit of the target's history, in full, and the id of its tree.
type BranchBase struct {
	Commit, Tree string
}

// Landed is a repository that a push moved: the commit its branch is at now, in full.
type Landed struct {
	System, Path, Commit string
}

// Landed is what the last [Push] moved, one entry for each repository, in the order it pushed
// them: nil when it moved none. A failed Push lists the repositories that landed before the
// failure. Qory Apiary's list of a run's pushed commits has what this returns, so a change
// of what one push reports, such as each commit past the earlier tip, is a change of this
// method alone.
func (b *WorkBranch) Landed() []Landed { return slices.Clone(b.landed) }

// DeleteBranch is the fix for a branch that [Push] pushed with no version stored: the next
// run starts at the last version, so its push fails as a branch that moved. Only a run stores
// a version, so deleting the branch is the only fix. The next run then starts from the last
// version, or from target_version when no version exists.
func (b *WorkBranch) DeleteBranch() string {
	return fmt.Sprintf(textDeleteBranch, b.Ref, b.PushedPaths(), shownPath(b.system))
}

// PushedPaths is each repository the last [Push] pushed, as one phrase of a line.
func (b *WorkBranch) PushedPaths() string { return strings.Join(b.pushed, " and ") }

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
	// ProjectBase is the merge base of the commit that [Push] pushed with the head of
	// DefaultBranch at the forge, fetched into the checkout by its id: the commit that a pull
	// request of the branch into the default branch shows its change from, set by
	// [ReadProjectBase]. A rerun does not move it. It is "" before a push, with no
	// DefaultBranch, and when every read or fetch failed; a review then counts each project
	// file of the commit, see [projectBase].
	ProjectBase string
	// ReadOnly is a read target of the run's documents, which the run only reads: [Push]
	// commits and pushes nothing in it, and the version it returns has no entry of it.
	ReadOnly bool

	// bases is each base version that [MergeBase] merged or tried to merge, oldest first, each
	// ended by a space, so that a WorkRepository stays comparable: the run's commits leave out
	// their history.
	bases string
	// conflict is the last merge with conflicts that [MergeBase] made, zero for none.
	conflict mergeConflict
}

// CommitOf is the commit of the repository path on system in the branch's version, ""
// for none. The entry's system and path compare as [sameRepository] compares them.
func (b *WorkBranch) CommitOf(system, path string) string {
	for _, r := range b.Version {
		if r.System == system && sameRepository(system == ForgeGitHub, r.Path, path) {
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
	return !slices.ContainsFunc(b.Pushed, func(l Landed) bool {
		return l.System == system && sameRepository(system == ForgeGitHub, l.Path, path)
	})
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
		if errors.As(err, &ge) && notOurRef.MatchString(ge.line) {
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
// or the target version when the version has none, the pushed commit, which it also sets
// in the version. With [WorkBranch.Approved] it is the commit of the version, whatever was
// pushed later. It is "" for a repository with neither.
func (b *WorkBranch) startOf(ctx context.Context, git gitRunner, dest, system, path string) (string, error) {
	commit := b.CommitOf(system, path)
	if b.Approved {
		return commit, nil
	}
	var pushed string
	for _, l := range b.Pushed {
		if l.System == system && sameRepository(system == ForgeGitHub, l.Path, path) {
			pushed = l.Commit
		}
	}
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
		return "", notAtCommit(path, system, pushed, err)
	}
	above, err := h.descends(ctx, base, pushed)
	if err != nil {
		return "", notAtCommit(path, system, pushed, err)
	}
	if !above {
		return commit, nil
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
// [projectBaseLimit] with a [limitError]; the fetch into dest does not, so a git that the
// limit cut cannot leave a lock in dest.
// shortcut: a target that was rewound, or read late, makes the base an older commit;
// replace it when a run can keep an old target version.
// shortcut: findBase opens a second history even when [WorkBranch.startOf] opened one;
// replace it when the second fetch shows in the run's time.
func (b *WorkBranch) findBase(ctx context.Context, git gitRunner, dest, system, path, target string) (*BranchBase, error) {
	commit := target
	if start := b.CommitOf(system, path); start != "" && start != target {
		// Only the reads of the history get [projectBaseLimit]: a git that the limit cut in
		// the checkout could leave a lock there.
		reads, cancel := context.WithTimeoutCause(ctx, projectBaseLimit, errBaseLimit)
		defer cancel()
		h, remove, err := openHistory(reads, git, system, path, start, target)
		defer remove()
		if err != nil {
			return nil, limited(ctx, reads, err)
		}
		bases, err := h.mergeBases(reads, start, target)
		if err != nil || len(bases) != 1 {
			return nil, limited(ctx, reads, err)
		}
		commit = bases[0]
	}
	if commit != target && commit != b.CommitOf(system, path) {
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
// at [projectBaseLimit] with a [limitError].
func NewerBase(ctx context.Context, base []string, system, path, stored, cut, head string, p proxygit.Proxy) (string, error) {
	switch {
	case cut == "" || cut == stored:
		return stored, nil
	case stored == "":
		return cut, nil
	}
	ctx = hostgit.WithBase(ctx, base)
	reads, cancel := context.WithTimeoutCause(ctx, projectBaseLimit, errBaseLimit)
	defer cancel()
	h, remove, err := openHistory(reads, hostRunner(&p), system, path, stored, cut, head)
	defer remove()
	if err != nil {
		return "", limited(ctx, reads, err)
	}
	onHead, err := h.descends(reads, stored, head)
	if err != nil {
		return "", limited(ctx, reads, err)
	}
	if !onHead {
		return cut, nil
	}
	older, err := h.descends(reads, cut, stored)
	if err != nil {
		return "", limited(ctx, reads, err)
	}
	if older {
		return stored, nil
	}
	return cut, nil
}

// setBase sets [WorkBranch.Base] by [WorkBranch.findBase]. A git error, or a read of the
// history that ends at [projectBaseLimit], leaves it nil and prints [textNoBase] on
// report; the run goes on.
func (b *WorkBranch) setBase(ctx context.Context, git gitRunner, report io.Writer, dest, system, path, target string) {
	base, err := b.findBase(ctx, git, dest, system, path, target)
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
		if version[i].System == system && sameRepository(system == ForgeGitHub, version[i].Path, path) {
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
// with [textQoryInBranch], and a commit that git does not check out with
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
		args := []string{"checkout", "--quiet", "--no-overwrite-ignore", "-b", b.Ref}
		if commit != "" {
			args = append(args, commit)
		}
		if i == 0 && commit != "" {
			if err := sameQory(ctx, git, at, b.Ref, commit, r.Commit); err != nil {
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
	return nil
}

// noCheckout is [textNoCheckout] for repository r, with git's line in err.
func noCheckout(b *WorkBranch, r WorkRepository, err error) error {
	shown := integration.Printable(exports.Value(r.Path, false))
	commit := b.CommitOf(b.system, r.Path)
	if commit == "" {
		commit = r.Commit
	}
	return fmt.Errorf(textNoCheckout, b.Ref, shortCommit(commit), shown, integration.Printable(exports.HideURLError(err).Error()))
}

// sameQory stops on a commit whose .qory entry is not the one of the target version.
func sameQory(ctx context.Context, git gitRunner, dir, ref, commit, version string) error {
	var entries [2]string
	for i, at := range []string{version, commit} {
		out, err := git(ctx, dir, "ls-tree", at, "--", checkout.Dir)
		if err != nil {
			return gitFailed(err)
		}
		entries[i] = out
	}
	if entries[0] != entries[1] {
		return fmt.Errorf(textQoryInBranch, ref, shortCommit(commit), shortCommit(version))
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
