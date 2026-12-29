package cmd

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/qoryai/forager/event"
	"github.com/qoryai/forager/session"
	"github.com/qoryai/integrations/contracts"

	"github.com/qoryai/qory/internal/exports"
	"github.com/qoryai/qory/internal/integration"
	"github.com/qoryai/qory/internal/preparation"
	"github.com/qoryai/qory/internal/provisioner"
	"github.com/qoryai/qory/internal/proxygit"
	"github.com/qoryai/qory/internal/secretmask"
)

// commitStepKind is the kind of the first of the steps of a push that a merge of the base
// follows, see [baseMerge.inPush]: the step of the commit of what the agent left and the checks
// before the push. It ends before the merge step, and a step of kind push pushes.
const commitStepKind = event.StepCommit

// textMergeStep is the name of the step of a merge of the base into the work branch, with
// the base branch and the work branch, and textCommitStep the name of the step of kind
// [commitStepKind], with the work branch. textMergeConflicts is the line of a merge that
// stopped on a conflict, with the base branch and the paths with conflicts, at most
// [shownConflicts] of them, then textMoreConflicts with the number of the others.
// textNoSession is the line of a run whose request before the first session gets the end of
// the run.
const (
	textMergeStep        = "merge %s into %s"
	textMergeStepIn      = "merge %s into %s in %s"
	textCommitStep       = "commit to %s"
	textMergeConflicts   = "qory run: Conflicts with %s in: %s."
	textMergeConflictsIn = "qory run: Conflicts with %s in %s: %s."
	textMoreConflicts    = " and %d more"
	textNoSession        = "No session to run."
)

// shownConflicts is how many paths with conflicts the line of a conflict names.
const shownConflicts = 10

// errNoSession ends the steps before session 1 of a run whose request before the first
// session, or whose checks that failed, got the end of the run: the run closes with no
// session.
var errNoSession = errors.New("the run ends before the first session")

// baseMerge is the merge of the base branch of a run's target into its work branch: before
// the first session, and after each session of a run that pushes, see [canPush], each in a step
// of kind merge. In such a run the merge commit stays in the checkout until a push with a
// session's commits, or one after a full suite on it, see [preparation.WorkRepository.Held]. In
// a run whose sessions push nothing, qory tests the merge commit and pushes it before the first
// session. It is also the abort of the merge: in the commit step that failed, or with no step at the run's
// end. Which runs merge is [mergesBase].
type baseMerge struct {
	run    openedRun
	stderr io.Writer
	branch *preparation.WorkBranch
	// dir is the working folder.
	dir string
	// held is base_held of the documents or of the answer that started the last session: the
	// next merge does not run.
	held bool
	// result is what the last merge did in the run's target, and err the error of a merge
	// that the push step ran, which the run ends with once the push of the session's commits
	// is done. merged is whether the last merges made a merge commit in any folder.
	result preparation.MergeResult
	err    error
	merged bool
	// results is what the last merges did in the folder of each change request other than the
	// working folder, by its index in branch's repositories.
	results map[int]preparation.MergeResult
	// commits is the merge commit that the last merges made in each folder, or the ones before
	// a reading session, see [baseMerge.keepCommits], by its folder relative to the working
	// folder: the full suite of a session that starts there and
	// makes no commit still runs, see [suite.ExitMergeRed].
	commits map[string]string
	// committed is whether the hook of the last push ran, so the commit step had ended; and
	// abortTried whether an abort ran in the commit step, which the close does not run again.
	committed, abortTried bool
}

// mergesBase reports whether a run merges the base into its work branch before the first
// session: its documents set shared_run and have access write, and its target is a repository
// with a default branch. A workflow at write-no-push does not change that: its sessions push
// nothing, and qory pushes the merge before they start, once the tests passed on it.
func mergesBase(fromCode *codeRun, branch *preparation.WorkBranch) bool {
	return fromCode.writes() && fromCode.shared && branch != nil && len(mergedFolders(branch)) > 0
}

// mergedFolders is the index in branch.Repositories of each folder that has a base to merge,
// see [preparation.BaseOf], the run's target first.
func mergedFolders(branch *preparation.WorkBranch) []int {
	var out []int
	for i, r := range branch.Repositories {
		if preparation.BaseOf(r) != "" {
			out = append(out, i)
		}
	}
	return out
}

// draftsRepository reports whether the next-session request of a run sends the draft's facts:
// a run that pushes branch, see [canPush], to a target that is a repository. A run of any
// other target sends none of them.
func draftsRepository(fromCode *codeRun, level string, branch *preparation.WorkBranch) bool {
	return canPush(fromCode, level, branch) && len(branch.Repositories) > 0 && !branch.Repositories[0].ReadOnly
}

// stepName is the name of the merge step of the folder of the repository i: with the
// folder for any folder but the working folder.
func (m *baseMerge) stepName(i int) string {
	r := m.branch.Repositories[i]
	if r.Dir == "." {
		return fmt.Sprintf(textMergeStep, m.shown(preparation.BaseOf(r)), m.shown(m.branch.RefOf(r)))
	}
	return fmt.Sprintf(textMergeStepIn, m.shown(preparation.BaseOf(r)), m.shown(m.branch.RefOf(r)), m.shown(r.Dir))
}

// commitStepName is the name of the step of kind [commitStepKind] of branch.
func commitStepName(branch *preparation.WorkBranch) string {
	return fmt.Sprintf(textCommitStep, integration.Printable(exports.Value(branch.Ref, false)))
}

// shown is a branch's name as a step's name or line has it.
func (*baseMerge) shown(name string) string { return integration.Printable(exports.Value(name, false)) }

// merge merges the base of the folder of the repository i through read, the run's host
// proxy, with base the environment git starts from and merge, [preparation.MergeFolder] or
// [preparation.MergeClean], and writes the line of a conflict to w.
// It sets m.result for the run's target, and m.merged.
func (m *baseMerge) merge(ctx context.Context, w io.Writer, i int, base []string, read proxygit.Proxy, merge func(context.Context, string, []string, *preparation.WorkBranch, int, proxygit.Proxy) (preparation.MergeResult, error)) error {
	result, err := merge(ctx, m.dir, base, m.branch, i, read)
	r := m.branch.Repositories[i]
	if r.Dir == "." {
		m.result = result
	} else {
		if m.results == nil {
			m.results = map[int]preparation.MergeResult{}
		}
		m.results[i] = result
	}
	if err != nil {
		return err
	}
	m.merged = m.merged || result.State == preparation.MergeMerged
	if result.State == preparation.MergeMerged {
		if m.commits == nil {
			m.commits = map[string]string{}
		}
		m.commits[r.Dir] = headCommit(ctx, filepath.Join(m.dir, filepath.FromSlash(r.Dir)))
	}
	switch {
	case result.State != preparation.MergeConflicted:
	case r.Dir == ".":
		fmt.Fprintf(w, textMergeConflicts+"\n", m.shown(preparation.BaseOf(r)), conflictList(result.Conflicts, m.shown))
	default:
		fmt.Fprintf(w, textMergeConflictsIn+"\n", m.shown(preparation.BaseOf(r)), m.shown(r.Dir), conflictList(result.Conflicts, m.shown))
	}
	return nil
}

// conflictList is the paths with conflicts as the line of a conflict names them, each as shown
// prints it: at most [shownConflicts], then [textMoreConflicts] with the number of the others.
func conflictList(paths []string, shown func(string) string) string {
	names := make([]string, 0, min(len(paths), shownConflicts))
	for _, p := range paths[:min(len(paths), shownConflicts)] {
		names = append(names, shown(p))
	}
	list := strings.Join(names, ", ")
	if more := len(paths) - len(names); more > 0 {
		list += fmt.Sprintf(textMoreConflicts, more)
	}
	return list
}

// inPush is the merge hook of [preparation.Push] after a session, see
// [preparation.WorkBranch.Merge], in the push step whose lines w writes, of kind
// [commitStepKind] up to the hook, named pushName. It ends that step succeeded, runs the merge
// in a step of kind merge, then starts the step of kind push, named pushName, which pushes.
// A merge that stops on a conflict ends its step succeeded; a merge that fails ends it failed,
// and its error is the hook's, so the push pushes the session's commits and returns it. A
// merge with conflicts is not made yet, see [baseMerge.leaveConflicts]. With
// m.held, no merge runs, and the push step follows the first step at once. With pushName "",
// no push step follows: the last step stays open for the caller, see [sessionPush.prepare].
func (m *baseMerge) inPush(w *stepLines, stopped func() bool, pushName string) func(context.Context, string, []string, proxygit.Proxy) error {
	return func(ctx context.Context, _ string, base []string, read proxygit.Proxy) error {
		m.clear()
		m.committed, m.merged, m.commits = true, false, m.heldCommits()
		if m.held {
			if pushName == "" {
				return nil
			}
			return w.switchTo(m.run, nil, stopped, event.StepPush, pushName)
		}
		// Each folder merges in a step of its own; the first failure ends the merges.
		for _, i := range mergedFolders(m.branch) {
			if err := w.switchTo(m.run, m.err, stopped, event.StepMerge, m.stepName(i)); err != nil {
				return err
			}
			if m.err = m.merge(ctx, w, i, base, read, preparation.MergeClean); m.err != nil {
				break
			}
		}
		if pushName == "" {
			return m.err
		}
		if err := w.switchTo(m.run, m.err, stopped, event.StepPush, pushName); err != nil && m.err == nil {
			return err
		}
		return m.err
	}
}

// start clears what the merges after the session before did, before the push step of a session.
func (m *baseMerge) start() {
	m.clear()
	m.committed = false
}

// clear clears what the last merges did, for the facts of the next request. A pushed merge that no
// request has reported yet stays, see [baseMerge.reported].
func (m *baseMerge) clear() {
	m.result, m.results, m.err = preparation.MergeResult{}, nil, nil
}

// reported clears the pushed merges that a request with the facts of m reported: all but one of a
// folder whose merge has conflicts, which that request has in its place. It does nothing for a nil m.
func (m *baseMerge) reported() {
	if m == nil {
		return
	}
	for i := range m.branch.Repositories {
		if m.resultOf(i).State != preparation.MergeConflicted {
			m.branch.Repositories[i].LandedBase = ""
		}
	}
}

// baseName is the base's branch of the first folder that has one, for a line on all merges.
func (m *baseMerge) baseName() string {
	for _, r := range m.branch.Repositories {
		if base := preparation.BaseOf(r); base != "" {
			return m.shown(base)
		}
	}
	return ""
}

// heldCommits is the merge commit of each folder that no push carried to the branch yet, see
// [preparation.WorkRepository.Held], by its folder relative to the working folder: a later full
// suite still runs on it.
func (m *baseMerge) heldCommits() map[string]string {
	out := map[string]string{}
	for _, r := range m.branch.Repositories {
		if r.Held() {
			out[r.Dir] = r.AtCheckout().Commit
		}
	}
	return out
}

// leaveConflicts makes each merge with conflicts that the merge steps of a push found, once the
// session's commits are pushed: it stays in progress for the next session. An error is m.err, with
// which the run ends. It does nothing for a nil m.
func (m *baseMerge) leaveConflicts(ctx context.Context, read proxygit.Proxy) error {
	if m == nil {
		return nil
	}
	for _, i := range mergedFolders(m.branch) {
		if m.err = preparation.MergeConflicts(ctx, m.dir, os.Environ(), m.branch, i, read, m.resultOf(i)); m.err != nil {
			return m.err
		}
	}
	return nil
}

// resultOf is what the last merge did in the folder of the repository i.
func (m *baseMerge) resultOf(i int) preparation.MergeResult {
	if m.branch.Repositories[i].Dir == "." {
		return m.result
	}
	return m.results[i]
}

// suiteMerge is the merge commit that a red suite in the folder dir is a red suite of the base
// at: before, that of the merges before the session, unless the merge after the session made one.
// joined is HEAD of the folder as the session joined: a session that made a commit before that
// merge has none.
func (m *baseMerge) suiteMerge(dir, before, joined string) string {
	made := m.commits[dir]
	if made == "" || made == before {
		return before
	}
	for _, i := range mergedFolders(m.branch) {
		if m.branch.Repositories[i].Dir == dir && m.resultOf(i).DraftVersion == joined {
			return made
		}
	}
	return ""
}

// step merges the base in a step of kind merge, with the run's host proxy, outside any push:
// before the first session, and after a review join or a reading session. A failure is the step's error; a host
// proxy that did not open ends the run with forge_unreachable.
func (m *baseMerge) step(ctx context.Context, stopped func() bool) error {
	m.merged, m.commits = false, m.heldCommits()
	for _, i := range mergedFolders(m.branch) {
		err := inStep(m.run, m.stderr, event.StepMerge, m.stepName(i), stopped, func(w io.Writer) error {
			h, err := m.run.HostProxy()
			if err != nil {
				return &runLineError{&reasonError{code: string(contracts.EndCodeForgeUnreachable), text: noHostProxy(err, true, true).Error()}}
			}
			secretmask.Default().AddURLPassword(h.proxy.URL)
			defer h.close()
			h.proxy.Notice = proxygit.NewNotice(w)
			if err := m.merge(ctx, w, i, os.Environ(), h.proxy, preparation.MergeFolder); err != nil {
				return &runLineError{err}
			}
			return nil
		})
		if err != nil {
			return err
		}
	}
	return nil
}

// keepCommits adds before, the merge commits of the merges before the last ones, to m.commits
// in each folder that the last merges made none in: after a reading session, whose next
// session still has them to run the suite on.
func (m *baseMerge) keepCommits(before map[string]string) {
	for dir, commit := range before {
		if m.commits == nil {
			m.commits = map[string]string{}
		}
		if m.commits[dir] == "" {
			m.commits[dir] = commit
		}
	}
}

// mergeCommits is m.commits, nil for a nil m: a run that merges no base.
func (m *baseMerge) mergeCommits() map[string]string {
	if m == nil {
		return nil
	}
	return m.commits
}

// prepareMerge is the push of the merge commits that [baseMerge.step] made before the first
// session, of a run whose sessions push nothing. It records the commits before the tests run on
// them, for [baseMerge.pushMerge]. The run has no commit of an agent, so no check runs.
func (m *baseMerge) prepareMerge(ctx context.Context, runNumber int) (*preparation.PreparedPush, error) {
	w, err := preparation.PreparePush(ctx, m.dir, os.Environ(), m.branch, commitMessage(runNumber, ""), proxygit.Proxy{}, true, nil, m.stderr)
	if err != nil {
		return nil, &runLineError{err}
	}
	return w, nil
}

// pushMerge pushes the merge commits of w, from [baseMerge.prepareMerge], in a step of kind
// push, in each folder for which tested is true: the tests passed there, or it has none. ended is
// set as [sessionPush.work] sets it.
func (m *baseMerge) pushMerge(ctx context.Context, w *preparation.PreparedPush, tested func(dir string) bool, ended *string) error {
	stopped := func() bool { return ctx.Err() != nil }
	return inStep(m.run, m.stderr, event.StepPush, pushStepName(m.branch, m.run.System()), stopped, func(out io.Writer) error {
		proxies, err := openPushProxies(m.run, out)
		if err != nil {
			return err
		}
		defer proxies.close()
		*ended, err = pushThen(ctx, m.run, m.branch, nil, proxies, func() error {
			_, err := w.Push(ctx, proxies.read.proxy, proxies.push.proxy, tested, out)
			return err
		}, func() error { return nil })
		return err
	})
}

// abortInStep aborts the merge with conflicts that is still in progress in the commit step
// that failed, whose lines w writes, before the step ends with its own failure. A failed abort
// adds its line to the step; the close then aborts nothing more.
func (m *baseMerge) abortInStep(ctx context.Context, w io.Writer) {
	if !m.branch.MergeOpen() {
		return
	}
	m.abortTried = true
	if err := preparation.AbortMerge(ctx, m.dir, os.Environ(), m.branch); err != nil {
		fmt.Fprintln(w, err.Error())
	}
}

// atClose aborts, with no step, the merge with conflicts that is still in progress as the run
// closes with out, unless an abort in the commit step tried it, then removes the history
// repository of the merges. A failed abort prints its line to stderr and changes out, see
// [abortFailed].
func (m *baseMerge) atClose(ctx context.Context, out *session.Outcome) {
	defer m.branch.DropMergeHistory()
	if m.abortTried || !m.branch.MergeOpen() {
		return
	}
	if err := preparation.AbortMerge(ctx, m.dir, os.Environ(), m.branch); err != nil {
		fmt.Fprintln(m.stderr, "qory run: "+strings.TrimPrefix(err.Error(), "qory run: "))
		abortFailed(out, err)
	}
}

// abortFailed is the outcome out of a run whose abort at the close failed with err: a run that
// succeeded, or failed with no reason, closes failed with err's end code, and with exit code
// 1 for one that had 0. A run that failed with a reason, was cancelled or paused keeps its
// outcome.
func abortFailed(out *session.Outcome, err error) {
	if out.State != event.StateSucceeded && (out.State != event.StateFailed || out.Reason != "") {
		return
	}
	code := endCodeOf(err)
	if code == "" {
		code = contracts.EndCodeRepositoryCheckFailed
	}
	out.State, out.Reason = event.StateFailed, string(code)
	if out.ExitCode == 0 {
		out.ExitCode = 1
	}
}

// facts is the draft's facts of the next-session request after a session, of a run that merges
// the base, see [mergesBase]: those of the run's target, as [folderFact] has them, and of each
// other folder.
func (m *baseMerge) facts() provisioner.DraftFacts {
	f := folderFact(m.branch, 0, m.result)
	return provisioner.DraftFacts{DraftVersion: f.DraftVersion, Base: f.Base, BaseVersion: f.BaseVersion, ChangeRequests: folderFacts(m.branch, m.results, true)}
}

// firstFacts is the facts of the request before the first session: those of [baseMerge.facts]
// with no draft version, which only a session that ended has.
func (m *baseMerge) firstFacts() provisioner.DraftFacts {
	if m == nil {
		return provisioner.DraftFacts{}
	}
	f := folderFact(m.branch, 0, m.result)
	return provisioner.DraftFacts{Base: f.Base, BaseVersion: f.BaseVersion, ChangeRequests: folderFacts(m.branch, m.results, false)}
}

// folderFacts is the [folderFact] of the folder of each change request of branch other than the
// working folder, from results, the last merges by folder: one entry per folder, with no draft
// version before the first session, ended false. nil is none.
func folderFacts(branch *preparation.WorkBranch, results map[int]preparation.MergeResult, ended bool) []contracts.NextSessionChangeRequest {
	var out []contracts.NextSessionChangeRequest
	for i, r := range branch.Repositories {
		if !r.Listed || r.Dir == "." {
			continue
		}
		f := folderFact(branch, i, results[i])
		if !ended {
			f.DraftVersion = ""
		}
		out = append(out, f)
	}
	return out
}

// folderFact is what the next-session request says of the folder of the repository i of branch,
// whose last merge did result: the head at the session's end, before the merge, and the state and
// the base version of the merge. While the merge commit is in the checkout alone, see
// [preparation.WorkRepository.Held], it is the pushed head with no merge. The first request after
// the push that carried a merge has merged, with the base that the branch at the forge has, unless
// a newer merge has conflicts: then the first request after those. No merge that ran leaves the
// head alone.
func folderFact(branch *preparation.WorkBranch, i int, result preparation.MergeResult) contracts.NextSessionChangeRequest {
	r := branch.Repositories[i]
	f := contracts.NextSessionChangeRequest{Name: r.Name, DraftVersion: cmp.Or(result.DraftVersion, r.Commit), Base: string(result.State), BaseVersion: result.BaseVersion}
	if r.Held() {
		f.DraftVersion = r.Commit
	}
	switch {
	case result.State == preparation.MergeConflicted:
	case r.LandedBase != "":
		f.Base, f.BaseVersion = string(preparation.MergeMerged), r.LandedBase
		if base := branch.PushedBaseIn(i); base != nil {
			f.BaseVersion = base.Commit
		}
	case r.Held():
		f.Base, f.BaseVersion = "", ""
	}
	return f
}
