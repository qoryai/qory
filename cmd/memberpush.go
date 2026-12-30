package cmd

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/qoryai/qory/internal/checkout"
	"github.com/qoryai/qory/internal/exports"
	"github.com/qoryai/qory/internal/membersession"
	"github.com/qoryai/qory/internal/preparation"
	"github.com/qoryai/qory/internal/pushcheck"
	"github.com/qoryai/qory/internal/runapi"
	"github.com/qoryai/qory/internal/secretmask"
)

// The texts of a push of a member's run. A line of textMemberKey ends with where the key is.
const (
	textMemberPushed   = "Pushed to %s."
	textMemberIn       = "%s in %s"
	textMemberOpen     = "Nothing pushed. These files are still in conflict: %s."
	textMemberChanges  = "Commit or stash your changes first: %s."
	textMemberKey      = "Nothing pushed. Take the %s out of commit %.7s: %s."
	textMemberKeyLine  = "%s, line %d"
	textMemberKeyName  = "the name of %s"
	textMemberKeyPart  = "its %s"
	textMemberTooMany  = "Nothing pushed. Make at most %d commits since commit %.7s."
	textMemberTooLarge = "Nothing pushed. Make %s 16 MiB or smaller in commit %.7s."
	textMemberOutside  = "Nothing pushed. Not in the plan: %s."
	// textMemberPlan has the lines of the harness's check, which names the files.
	textMemberPlan      = "Nothing pushed. Not in the plan:\n%s"
	textMemberFailed    = "Nothing pushed. The check failed:\n  %s"
	textMemberConflict  = "Pushed to %s. It conflicts with %s in: %s."
	textMemberConflicts = "%s conflicts with %s in: %s."
	textMemberBehind    = "Nothing pushed. Run git pull --no-rebase %s %s first: it has commits that you don't have."
	textMemberBranch    = "Nothing pushed. Run git switch %s first."
	textMemberNew       = "Nothing pushed. Call done again: the branch has another commit since the checks."
	textMemberTakeNew   = "Take it again: the branch has another commit since the tests."
	textMemberGitWrote  = "Nothing pushed. Git wrote:\n%s"
	textMemberMoreFiles = "%s and %d more"
)

// textMemberNothing begins each of these texts that says so.
const textMemberNothing = "Nothing pushed. "

// maxMemberFiles is the most files that a text of a push names.
const maxMemberFiles = 20

// memberPush pushes the work of a member's session, at each of these points:
//   - before the first workflow of a run, after the switch: merge, and push when that workflow
//     pushes nothing and the tests of the merge passed;
//   - before the end check of a session: commitLeft;
//   - after it: merge;
//   - after the full test suite and the hooks: push;
//   - before a session that resolves conflicts: openMerge.
//
// An error is the text that the agent or the member reads, except one of send or save.
type memberPush struct {
	// place, from, dir and cache are those of [preparation.SwitchAsMember], repository its
	// result, and system and branch those of its target.
	place      checkout.Place
	from       preparation.MemberRemote
	dir, cache string
	system     string
	repository preparation.WorkRepository
	branch     *preparation.WorkBranch
	// start is the repository in the state of the run, whose Commit is the one at which the session
	// starts, last where its last commit goes, see [membersession.Done], and meets where the branch
	// meets its base, nil for none.
	start *preparation.WorkRepository
	last  *string
	meets **preparation.BranchBase

	// home is the composed home, and plan the plan type of the session's workflow, "" for none.
	home, plan string
	// held is base_held of the documents, or of the answer that started the last session: qory
	// does not merge the base branch.
	held bool
	// artifacts is the folder with the artifacts at the start of the session, inputs the path of
	// the session's inputs.json, and inputsData its content.
	artifacts, inputs string
	inputsData        []byte

	// resolves is whether the workflow resolves the conflicts of the branch with its base.
	resolves bool

	// state is the saved state, and save saves it.
	state membersession.Push
	save  func(membersession.Push) error
	// send sends the report of the pushed commits, again after a lost answer.
	send pushedSender
}

func (p *memberPush) ref() string { return p.branch.RefOf(p.repository) }

// shown is the branch as the text of a push names it, with the repository for one that is not the
// checkout's.
func (p *memberPush) shown() string {
	ref := preparation.ShownPath(p.ref())
	if p.repository.Dir == "." {
		return ref
	}
	return fmt.Sprintf(textMemberIn, ref, preparation.ShownPath(p.repository.Path))
}

func (p *memberPush) work() preparation.MemberWork {
	return preparation.MemberWork{
		Place: p.place, From: p.from, Dir: p.dir, Cache: p.cache, System: p.system, Path: p.repository.Path,
		Branch: p.ref(), Listed: p.repository.Listed, Base: preparation.BaseOf(p.repository), Held: p.held, Pulled: p.state.Pulled,
		Start: p.repository.Start, Reported: p.state.Reported, Merged: p.state.Merged, Unchecked: p.state.Unchecked,
		Merge: preparation.MemberMerge{Base: p.state.Opened, Start: p.state.MergeStart, Paths: p.state.Conflicts},
	}
}

// commitLeft commits what the agent left in the checkout, as on a machine in the run number.
func (p *memberPush) commitLeft(ctx context.Context, number int64) error {
	return p.text(preparation.CommitAsMember(ctx, p.place, p.ref(), p.work().Merge, fmt.Sprintf(textChangesLeft, number)))
}

// hasOwn reports whether r, the checkout at place, starts the session with commits of the member that
// no push had: with the pushes last, neither the server nor a merge of qory brought its commit in.
func hasOwn(ctx context.Context, place checkout.Place, r preparation.WorkRepository, last membersession.Push) bool {
	return last.Unchecked || !slices.ContainsFunc([]string{r.Start, last.Merged, last.Pulled, last.Head}, func(known string) bool {
		return known == r.Commit || known != "" && preparation.MemberMergeAlone(ctx, place, place.Root, r.Commit, known)
	})
}

// merge checks the commits since the start of the work, and merges into them those that someone
// pushed to the branch, then the base branch. It pushes nothing. head is the commit of the
// checkout, "" for the one that it has, and merged the one after it. A conflict with the base
// branch stays in the state, for push and openMerge.
//
// The agent or the member can have made commits again that only this computer had: the session then
// starts at the last one that is left of its start.
//
// Before the session, a branch that goes on with commits of the member stays as it is, and done
// checks them, then merges. Only a workflow that resolves conflicts has the merge before it, with no
// check: that is the one of done too.
func (p *memberPush) merge(ctx context.Context, head string) (merged string, err error) {
	check := p.check
	if head == "" && hasOwn(ctx, p.place, *p.start, p.state) {
		if !p.resolves {
			return p.start.Commit, nil
		}
		p.state.Unchecked = true
		check = func(context.Context, string, preparation.WorkRepository, string) error { return nil }
	}
	w := p.work()
	if w.Head = head; head != "" {
		w.Session = p.start.Commit
	}
	got, err := preparation.MergeAsMember(ctx, w, check, preparation.MemberMerges{
		Session: func(commit string) { p.start.Commit = commit },
		Pulled: func(commit string) error {
			p.state.Pulled = commit
			return p.save(p.state)
		},
		Merged: func(before, commit string) error {
			p.ended(before)
			p.state.Merged, p.state.Merge = commit, membersession.MergeLocal
			return p.save(p.state)
		},
	})
	if behind := (*preparation.MemberBehindError)(nil); errors.As(err, &behind) {
		// They are of other people, also after the member pulled them.
		p.state.Pulled = behind.Head
		if err := p.save(p.state); err != nil {
			return "", err
		}
	}
	if err != nil {
		return "", p.text(err)
	}
	p.ended(got.Head)
	p.state.Server, p.state.Conflict, p.state.ConflictFiles = got.Server, got.BaseCommit, ""
	if got.BaseCommit != "" {
		p.state.ConflictFiles = memberFiles(got.Conflicts)
	}
	if got.Base != nil {
		*p.meets = got.Base
	}
	return got.Head, p.save(p.state)
}

// ended notes commit as the last one of the session, unless it is the merge of the base that qory
// made after that one. At a merge that the session starts at, the agent dropped its commits.
func (p *memberPush) ended(commit string) {
	if commit != p.state.Merged || commit == p.start.Commit || *p.last == "" {
		*p.last = commit
	}
}

// draftVersion is the commit that Qory Apiary gets as the last one of a session that ended at head in
// the repository r: while a merge of qory is in the checkout alone, the one at the server.
func draftVersion(r preparation.WorkRepository, state membersession.Push, head string) string {
	if state.Merge == membersession.MergeLocal {
		return cmp.Or(state.Server, r.Start)
	}
	return head
}

// push pushes head, the commit that merge left in the checkout, and reports the push. text says
// what it did, "" for nothing to push. A report that failed goes first. A merge of qory that is all
// there is to push waits for the next push, as on a machine, unless it is tested.
func (p *memberPush) push(ctx context.Context, head string, tested bool) (text string, err error) {
	unsent := p.state.Unsent != ""
	if unsent {
		if err := p.sendReport(ctx); err != nil {
			return "", err
		}
	}
	if !unsent && !tested && p.state.Merge == membersession.MergeLocal && preparation.MemberMergeAlone(ctx, p.place, p.dir, head, draftVersion(p.repository, p.state, head)) {
		return p.conflicts(), nil
	}
	w := p.work()
	w.Head, w.Server = head, p.state.Server
	if *p.meets != nil {
		w.BaseCommit = (*p.meets).Commit
	}
	pushed, err := preparation.PushAsMember(ctx, w)
	if err != nil {
		return "", p.text(err)
	}
	p.state.Head, p.state.Unchecked = head, false
	if pushed.Something {
		if err := p.report(ctx, head, pushed.Commits); err != nil {
			return "", err
		}
	}
	// After the report: a take that finds the merge local pushes again, which sends the report.
	if p.state.Merge == membersession.MergeLocal {
		p.state.Merge = membersession.MergePushed
	}
	if err := p.save(p.state); err != nil {
		return "", err
	}
	switch {
	case !pushed.Something && !unsent:
		return p.conflicts(), nil
	case p.state.Conflict != "":
		return fmt.Sprintf(textMemberConflict, p.shown(), p.shownBase(), p.state.ConflictFiles), nil
	}
	return fmt.Sprintf(textMemberPushed, p.shown()), nil
}

func (p *memberPush) shownBase() string {
	return preparation.ShownPath(preparation.BaseOf(p.repository))
}

// conflicts is the text of a conflict with the base when nothing is pushed, "" for none.
func (p *memberPush) conflicts() string {
	if p.state.Conflict == "" {
		return ""
	}
	return fmt.Sprintf(textMemberConflicts, p.shown(), p.shownBase(), p.state.ConflictFiles)
}

// base is base and base_version of the request for the next session after a session, which pushes
// or not. A merge of qory has them once it is pushed, until a request told of it, see told. The first
// request of the run also has a conflict of the take, as the request before the first session of a
// run on a machine: a member's run sends none there.
func (p *memberPush) base(pushes, first bool) (state, version string) {
	base := *p.meets
	switch {
	case p.state.Conflict != "":
		if pushes || first {
			return string(preparation.MergeConflicted), p.state.Conflict
		}
	case base == nil:
	case p.state.Merge == membersession.MergePushed:
		return string(preparation.MergeMerged), base.Commit
	case p.state.Merge == membersession.MergeLocal:
	case pushes && !p.held && preparation.BaseOf(p.repository) != "":
		return string(preparation.MergeCurrent), base.Commit
	}
	return "", ""
}

// told notes that a request with base got its answer.
func (p *memberPush) told() {
	if p.state.Conflict == "" && p.state.Merge == membersession.MergePushed {
		p.state.Merge = ""
	}
}

// openMerge opens the merge with the conflicts that the last merge found in the checkout, and
// saves it: MergeStart of the state is qory.merge_start of the session's inputs. opened is false
// when there is no conflict.
func (p *memberPush) openMerge(ctx context.Context) (opened bool, err error) {
	if p.state.Conflict == "" {
		return false, nil
	}
	merge, err := preparation.OpenMergeAsMember(ctx, p.work(), p.state.Conflict)
	if err != nil || merge.Base == "" {
		return false, p.text(err)
	}
	p.state.Opened, p.state.MergeStart, p.state.Conflicts = merge.Base, merge.Start, merge.Paths
	return true, p.save(p.state)
}

// text is err as the agent or the member reads it.
func (p *memberPush) text(err error) error {
	lost, git, open, changes := (*preparation.MemberLostError)(nil), (*preparation.MemberGitError)(nil), (*preparation.MemberConflictError)(nil), (*preparation.MemberChangesError)(nil)
	switch {
	case errors.Is(err, preparation.ErrMemberBranch):
		return fmt.Errorf(textMemberBranch, shellQuote(preparation.ShownPath(p.ref())))
	case errors.Is(err, preparation.ErrMemberMoved) && p.home == "":
		// Before the first workflow, see ready.
		return errors.New(textMemberTakeNew)
	case errors.Is(err, preparation.ErrMemberMoved):
		return errors.New(textMemberNew)
	case errors.As(err, new(*preparation.MemberBehindError)):
		return fmt.Errorf(textMemberBehind, shellQuote(preparation.ShownPath(p.from.Name)), shellQuote(preparation.ShownPath(p.ref())))
	case errors.As(err, &lost):
		return fmt.Errorf(textDoneStart, shownCommitID(lost.Commit), preparation.ShownPath(p.ref()))
	case errors.As(err, &git):
		return fmt.Errorf(textMemberGitWrote, git.Lines)
	case errors.As(err, &open):
		return fmt.Errorf(textMemberOpen, memberFiles(open.Files))
	case errors.As(err, &changes):
		return fmt.Errorf(textMemberChanges, memberFiles(changes.Files))
	}
	return err
}

// check checks the commits of r up to head, in the fresh clone: for keys, then for files of
// .qory/ and, in a workflow with no plan, for any file, and then with the harness's check of the
// plan. The first find is the error.
func (p *memberPush) check(ctx context.Context, clone string, r preparation.WorkRepository, head string) error {
	find, err := preparation.FindKey(ctx, os.Environ(), clone, r, head, secretmask.Default().KeyKind)
	if err != nil {
		return p.failed(err)
	}
	if find != nil {
		return errors.New(memberKey(find, r.Commit))
	}
	if r.Commit == head {
		return nil
	}
	paths, err := preparation.ChangedPaths(ctx, os.Environ(), clone, r, head)
	if err != nil {
		return p.failed(err)
	}
	var outside []string
	for _, path := range paths {
		if p.plan == "" || strings.HasPrefix(path, checkout.Dir+"/") {
			outside = append(outside, path)
		}
	}
	if len(outside) > 0 {
		return fmt.Errorf(textMemberOutside, memberFiles(outside))
	}
	if p.plan == "" {
		return nil
	}
	return p.checkPlan(ctx, clone, r)
}

// checkPlan runs the harness's check of the plan on the clone, as a process, with the start of r
// as the start of the session, and with what the merges in it brought, see
// [preparation.WorkRepository.MemberBase].
func (p *memberPush) checkPlan(ctx context.Context, clone string, r preparation.WorkRepository) error {
	scope := runScope{plan: p.plan}
	scope.checks, scope.unread = loadScopeChecks(p.home)
	command, err := scope.command()
	if err != nil {
		return p.failed(err)
	}
	// The check compares the folder of --clone with the one of its inputs, after links.
	if clone, err = filepath.EvalSymlinks(clone); err != nil {
		return p.failed(err)
	}
	snapshot := filepath.Join(filepath.Dir(clone), "artifacts")
	if err := copyTree(p.artifacts, snapshot); err != nil {
		return p.failed(err)
	}
	members := map[string]any{}
	base, mergeStart := r.MemberBase()
	if base.Commit != "" {
		members["branch_base"] = inputBase{Commit: base.Commit, Tree: base.Tree}
	}
	if mergeStart != "" {
		members["merge_start"] = mergeStart
	}
	command, inputs := scopeIn(p.repository, command, p.inputsData)
	checker := &pushcheck.Checker{
		Home: p.home, Env: checkEnv(), Dir: p.cache, Mask: secretmask.Default().Replace, Inputs: p.inputs, Limit: scopeCheckLimit,
		InputsData: pushcheck.ScopeInputsSince(inputs, p.place.Root, r.Commit, clone, snapshot, members),
	}
	end, err := checker.Scope(ctx, command, clone, snapshot, r.Commit, "")
	lines := "  " + strings.Join(end.Lines, "\n  ")
	switch {
	case err != nil:
		return p.failed(err)
	case end.NotStarted != "":
		return p.failed(errors.New(end.NotStarted))
	case end.TimedOut:
		return p.failed(errors.New("the check of the plan took too long"))
	case end.ExitCode == 0:
		return nil
	case end.ExitCode == 1:
		return fmt.Errorf(textMemberPlan, lines)
	}
	return fmt.Errorf(textMemberFailed, strings.TrimSpace(lines))
}

// failed is the error of a check that could not run.
func (p *memberPush) failed(err error) error {
	return fmt.Errorf(textMemberFailed, shownErrorText(secretmask.Default().Replace(exports.HideURLError(err).Error())))
}

// memberKey is the text of find, in the commits since start.
func memberKey(find *preparation.KeyFind, start string) string {
	path := shownFile(find.Path)
	where := fmt.Sprintf(textMemberKeyLine, path, find.Line)
	switch {
	case find.TooMany:
		return fmt.Sprintf(textMemberTooMany, preparation.KeyScanCommits, start)
	case find.TooLarge:
		return fmt.Sprintf(textMemberTooLarge, path, find.Commit)
	case find.Name:
		where = fmt.Sprintf(textMemberKeyName, path)
	case find.Part != "":
		where = fmt.Sprintf(textMemberKeyPart, shownFile(find.Part))
	}
	return fmt.Sprintf(textMemberKey, find.Kind, find.Commit, where)
}

// shownFile is path as a text shows it, masked before it is cut.
func shownFile(path string) string {
	return preparation.ShownPath(secretmask.Default().Replace(path))
}

// memberFiles are paths as a text shows them, at most [maxMemberFiles].
func memberFiles(paths []string) string {
	var shown []string
	for _, path := range paths[:min(len(paths), maxMemberFiles)] {
		shown = append(shown, shownFile(path))
	}
	text := strings.Join(shown, ", ")
	if more := len(paths) - len(shown); more > 0 {
		text = fmt.Sprintf(textMemberMoreFiles, text, more)
	}
	return text
}

// report reports the push of head to Qory Apiary, with its commits.
func (p *memberPush) report(ctx context.Context, head string, pushed []runapi.CommitLine) error {
	commits := make([]runapi.CommitLine, len(pushed))
	for i, c := range pushed {
		subject := secretmask.Default().Replace(c.Subject)
		// A cut line ends with one more character.
		if c.Subject = cleanLine(subject, runapi.MaxCommitSubject); utf8.RuneCountInString(c.Subject) > runapi.MaxCommitSubject {
			c.Subject = cleanLine(subject, runapi.MaxCommitSubject-1)
		}
		commits[i] = c
	}
	body, err := runapi.PushedCommitsBody([]runapi.PushedCommit{{
		System: p.system, Path: p.repository.Path, Collection: cmp.Or(p.repository.Collection, p.branch.Collection),
		WritePath: p.ref(), Commit: head, Commits: commits,
	}})
	if err != nil {
		return err
	}
	p.state.Unsent, p.state.Pushed = string(body), head
	if err := p.save(p.state); err != nil {
		return err
	}
	return p.sendReport(ctx)
}

// sendReport sends the unsent report of the state.
func (p *memberPush) sendReport(ctx context.Context) error {
	if _, err := p.send(ctx, []byte(p.state.Unsent)); err != nil {
		return err
	}
	p.state.Reported, p.state.Unsent, p.state.Pushed = p.state.Pushed, "", ""
	return p.save(p.state)
}
