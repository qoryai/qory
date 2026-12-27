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
// of kind merge, and its abort: in the commit step that failed, or with no step at the run's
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
// session, and pushes the merge: its documents set shared_run and have access write, and its
// target is a repository with a default branch. A workflow at write-no-push does not change
// that: its sessions push nothing, and qory pushes the merge before they start.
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
// proxy, with base the environment git starts from, and writes the line of a conflict to w.
// It sets m.result for the run's target, and m.merged.
func (m *baseMerge) merge(ctx context.Context, w io.Writer, i int, base []string, read proxygit.Proxy) error {
	result, err := preparation.MergeFolder(ctx, m.dir, base, m.branch, i, read)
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
		fmt.Fprintf(w, textMergeConflicts+"\n", m.shown(preparation.BaseOf(r)), conflictList(m.branch.ConflictedPathsIn(i), m.shown))
	default:
		fmt.Fprintf(w, textMergeConflictsIn+"\n", m.shown(preparation.BaseOf(r)), m.shown(r.Dir), conflictList(m.branch.ConflictedPathsIn(i), m.shown))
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
// and its error is the hook's, so the push pushes the session's commits and returns it. With
// m.held, no merge runs, and the push step follows the first step at once.
func (m *baseMerge) inPush(w *stepLines, stopped func() bool, pushName string) func(context.Context, string, []string, proxygit.Proxy) error {
	return func(ctx context.Context, _ string, base []string, read proxygit.Proxy) error {
		m.result, m.results, m.err, m.committed, m.merged, m.commits = preparation.MergeResult{}, nil, nil, true, false, nil
		if m.held {
			return w.switchTo(m.run, nil, stopped, event.StepPush, pushName)
		}
		// Each folder merges in a step of its own; the first failure ends the merges.
		for _, i := range mergedFolders(m.branch) {
			if err := w.switchTo(m.run, m.err, stopped, event.StepMerge, m.stepName(i)); err != nil {
				return err
			}
			if m.err = m.merge(ctx, w, i, base, read); m.err != nil {
				break
			}
		}
		if err := w.switchTo(m.run, m.err, stopped, event.StepPush, pushName); err != nil && m.err == nil {
			return err
		}
		return m.err
	}
}

// step merges the base in a step of kind merge, with the run's host proxy, outside any push:
// before the first session, and after a review join or a reading session. A failure is the step's error; a host
// proxy that did not open ends the run with forge_unreachable.
func (m *baseMerge) step(ctx context.Context, stopped func() bool) error {
	m.merged, m.commits = false, nil
	for _, i := range mergedFolders(m.branch) {
		err := inStep(m.run, m.stderr, event.StepMerge, m.stepName(i), stopped, func(w io.Writer) error {
			h, err := m.run.HostProxy()
			if err != nil {
				return &runLineError{&reasonError{code: string(contracts.EndCodeForgeUnreachable), text: noHostProxy(err, true, true).Error()}}
			}
			secretmask.Default().AddURLPassword(h.proxy.URL)
			defer h.close()
			h.proxy.Notice = proxygit.NewNotice(w)
			if err := m.merge(ctx, w, i, os.Environ(), h.proxy); err != nil {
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

// pushMerge pushes qory's merge commits that [baseMerge.step] made, in a step of kind push,
// with no check: the step pushes no commit of an agent. runNumber is the number in the
// message of a commit of what was left, and ended is set as [pushWork] sets it. Merges that
// made no merge commit push nothing and run no step.
func (m *baseMerge) pushMerge(ctx context.Context, runNumber int, agentStopped bool, ended *string) error {
	if !m.merged {
		return nil
	}
	stopped := func() bool { return ctx.Err() != nil }
	return inStep(m.run, m.stderr, event.StepPush, pushStepName(m.branch, m.run.System()), stopped, func(w io.Writer) error {
		runEnded, err := pushWorkBranch(ctx, m.run, w, m.branch, m.dir, runNumber, "", agentStopped, nil, func() error { return nil })
		*ended = runEnded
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
// the base, see [mergesBase]: the head before the merge, the merge's state and the
// base version it merged or tried to merge; the head alone when no merge ran.
func (m *baseMerge) facts() provisioner.DraftFacts {
	r := m.result
	var d provisioner.DraftFacts
	switch {
	case r.State != "":
		d = provisioner.DraftFacts{DraftVersion: r.DraftVersion, Base: string(r.State), BaseVersion: r.BaseVersion}
	case r.DraftVersion != "":
		d = provisioner.DraftFacts{DraftVersion: r.DraftVersion}
	default:
		d = provisioner.DraftFacts{DraftVersion: m.branch.Repositories[0].Commit}
	}
	d.ChangeRequests = folderFacts(m.branch, m.results, true)
	return d
}

// firstFacts is the facts of the request before the first session: the merge's state and
// base version, and no draft version, which only a session that ended has.
func (m *baseMerge) firstFacts() provisioner.DraftFacts {
	if m == nil {
		return provisioner.DraftFacts{}
	}
	var d provisioner.DraftFacts
	if m.result.State != "" {
		d = provisioner.DraftFacts{Base: string(m.result.State), BaseVersion: m.result.BaseVersion}
	}
	d.ChangeRequests = folderFacts(m.branch, m.results, false)
	return d
}

// folderFacts is the facts of the folder of each change request of branch other than the
// working folder, as [baseMerge.facts] has them for the working folder, from results, the
// last merges by folder: with the folder's head as the draft version after a session, ended,
// and the merge's state and base version: one entry per folder, its name alone when no merge
// ran in it before the first session. nil is none.
func folderFacts(branch *preparation.WorkBranch, results map[int]preparation.MergeResult, ended bool) []contracts.NextSessionChangeRequest {
	var out []contracts.NextSessionChangeRequest
	for i, r := range branch.Repositories {
		if !r.Listed || r.Dir == "." {
			continue
		}
		f := contracts.NextSessionChangeRequest{Name: r.Name}
		res := results[i]
		if ended {
			f.DraftVersion = cmp.Or(res.DraftVersion, r.Commit)
		}
		if res.State != "" {
			f.Base, f.BaseVersion = string(res.State), res.BaseVersion
		}
		out = append(out, f)
	}
	return out
}
