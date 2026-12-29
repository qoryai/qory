package cmd

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/qoryai/forager/accesskey"
	"github.com/qoryai/forager/event"
	"github.com/qoryai/forager/session"
	"github.com/qoryai/integrations/contracts"

	"github.com/qoryai/qory/internal/checkout"
	"github.com/qoryai/qory/internal/hostrun"
	"github.com/qoryai/qory/internal/job"
	"github.com/qoryai/qory/internal/member"
	"github.com/qoryai/qory/internal/membersession"
	"github.com/qoryai/qory/internal/preparation"
	"github.com/qoryai/qory/internal/provisioner"
	"github.com/qoryai/qory/internal/pushcheck"
	"github.com/qoryai/qory/internal/runapi"
	"github.com/qoryai/qory/internal/signedcall"
	"github.com/qoryai/qory/internal/sourcetext"
	"github.com/qoryai/qory/internal/stack"
	"github.com/qoryai/qory/internal/suite"
)

// The work after a workflow of a member's session, which the tool done starts as a job: what
// qory run does after a session on a machine. It has two parts. The checks and the push run from
// the start at each call until all of them pass, since the agent changes files between two calls.
// What follows, the outputs, the findings and the request for the next session, happens once:
// the state of the run has how far it is, see [membersession.Done].

// The texts of done. The agent reads them and tells the member.
const (
	textDoneTool = "Call it when the work of the workflow that take named is finished. It checks the work, pushes it, stores its outputs and ends the workflow. " +
		"get_result has its result: fix what it returns, then call done again."

	textDoneStored   = "Stored: %s."
	textDoneOpen     = "Not stored: %s. The work is in a change request that was open before."
	textDoneNoCommit = "Not stored: %s. The branch has no commit."
	textDoneStart    = "Bring commit %s back into %s, then call done again: the session started from it."
	textDoneRewrite  = "Write %s again in %s, then call done again: the branch has a new commit since."
	textDoneNext     = "Show the user the result, then call take."
	textDoneSince    = "Take the next work first: commit %s is not pushed."
	textDoneFault    = "Show the user this, then call take. The run has failed:\n  %s"
	textDoneAgain    = "Call done again. If it fails again, show the user the cause:\n  %s"
	textDoneReport   = "Pushed to %s, but Qory Apiary did not take the report. Ask an admin to update Qory Apiary, then %s.\n  %s"
	textDoneFix      = "%s\nThen call done again."
	textDoneSwitch   = "Run git switch %s, then call done again."
	textDoneByMain   = "Leave done to the agent that took the work item."
	textDoneTake     = "Take the work item again, then call done again."
	textDoneNoAnswer = "Check that %s is reachable, then call done again: %s."

	stepCommitLeft = "committing what is left"
	stepEndCheck   = "checking the work"
	stepMergeBase  = "merging the base branch"
	stepPush       = "pushing"
	stepStore      = "storing the outputs"
	stepAskNext    = "asking what is next"
)

// jobDone is the kind of the job of done.
const jobDone = "done"

// memberPusher commits and pushes the work of a member's session.
type memberPusher interface {
	// commitLeft commits what the agent left in the checkout, in the run number.
	commitLeft(ctx context.Context, number int64) error
	// merge checks the commits of the session, and merges into them those that someone pushed to
	// the branch, then the base branch. It pushes nothing. head is the commit to check, "" for the
	// one of the checkout, and merged the commit of the checkout after it.
	merge(ctx context.Context, head string) (merged string, err error)
	// push pushes head, the commit that merge returned, and reports the push. With another commit
	// in the checkout or at the server it pushes nothing, and neither without tested, whether a suite
	// ran on head, when it only has a merge of qory more than the server. An error is a text for the
	// agent, or that of a report that did not get through, which the next push sends first.
	push(ctx context.Context, head string, tested bool) (membersession.Pushed, error)
	// base is base and base_version of the request for the next session, of a session that pushes
	// or not, first for the first request of the run. told notes that the request got its answer.
	base(pushes, first bool) (state, version string)
	told()
	// openMerge opens the merge with the conflicts of the last merge in the checkout. opened is
	// false when there is none.
	openMerge(ctx context.Context) (opened bool, err error)
	// mergeStart is the merge-start commit of openMerge, "" for none.
	mergeStart() string
	// ready sets what the check of the plan has of the session, which the push before the first
	// workflow does without: the harness h in home, the artifacts at the start of the session,
	// and the session's inputs.
	ready(h *workflowHarness, home, artifacts string, inputs writtenInputs)
}

// memberPusherOf is the push of the session of s. A test replaces it.
var memberPusherOf = func(s *memberStart) (memberPusher, error) {
	at := s.code.fetchTarget()
	from, err := s.remote(at)
	if err != nil {
		return nil, err
	}
	p := &workPush{s: s, saved: &s.state.Push}
	p.memberPush = memberPush{
		start: &s.state.Checkout.Repository, last: &s.state.Done.Head, meets: &s.branch.Base,
		place: s.place, from: from, dir: s.dir, cache: s.Dir(), system: at.System, repository: s.state.Checkout.Repository, branch: s.branch,
		held: s.baseHeld(), resolves: s.code.workflow == workflowConflicts, state: s.state.Push, save: p.savePush, send: p.sendPushed,
	}
	return p, nil
}

// baseHeld reports whether the session merges no base branch.
func (s *memberStart) baseHeld() bool {
	if n := s.answer.Run.NextSession; n != nil && n.Next == contracts.NextSessionKindSession {
		return n.BaseHeld
	}
	return s.code.baseHeld
}

// workPush is the [memberPush] of the session of s, for the checkout or a folder.
type workPush struct {
	memberPush
	s *memberStart
	// saved is the state of the push in the state of the run.
	saved *membersession.Push
}

// unsentError is the error of a report of a push to pushed, as a text shows it, that did not get
// through.
type unsentError struct {
	error
	pushed string
}

func (e *unsentError) Unwrap() error { return e.error }

// refusedReport is the text of err when it is an [unsentError] of a report that Qory Apiary refuses
// each time, such as an older one, nil for any other. again is what the member does after the fix. A
// 401 and a 404 have their texts.
func refusedReport(err error, again string) error {
	var unsent *unsentError
	var refusal *accesskey.Refusal
	if !errors.As(err, &unsent) || !errors.As(unsent, &refusal) || refusal.Status >= http.StatusInternalServerError {
		return nil
	}
	switch refusal.Status {
	case http.StatusUnauthorized, http.StatusNotFound, http.StatusRequestTimeout, http.StatusConflict, http.StatusTooEarly, http.StatusTooManyRequests:
		return nil
	}
	return fmt.Errorf(textDoneReport, unsent.pushed, again, cleanLine(refusal.Error(), maxCause))
}

// savePush saves state in the state of the run.
func (p *workPush) savePush(state membersession.Push) error {
	*p.saved = state
	if err := p.s.folder.Save(p.s.state); err != nil {
		return stateFailed(err)
	}
	return nil
}

// runNow is the run of s, with the key that this computer has.
func (s *memberStart) runNow() (*member.Run, error) {
	now, err := s.calls.withKey(s.calls.now.Load())
	if err != nil {
		return nil, err
	}
	if s.state.Step != membersession.StepReady {
		// The one push during a take is before the first session.
		return now.client.Run(s.state.ID), nil
	}
	return now.run, nil
}

// sendPushed sends the report of a push.
func (p *workPush) sendPushed(ctx context.Context, body []byte) ([]byte, error) {
	run, err := p.s.runNow()
	if err != nil {
		return nil, err
	}
	answer, err := run.PushedCommits(ctx, body)
	if err != nil {
		return nil, &unsentError{err, p.shown()}
	}
	return answer, nil
}

func (p *workPush) push(ctx context.Context, head string, tested bool) (membersession.Pushed, error) {
	text, err := p.memberPush.push(ctx, head, tested)
	return membersession.Pushed{At: time.Now(), Text: text, Commit: head}, err
}

func (p *workPush) told() {
	p.memberPush.told()
	*p.saved = p.state
}

func (p *workPush) mergeStart() string { return openMergeStart(p.state) }

// openMergeStart is the merge-start commit of the merge that qory opened after the last merge of
// state, "" for none.
func openMergeStart(state membersession.Push) string {
	if state.Conflict == "" || state.Opened != state.Conflict {
		return ""
	}
	return state.MergeStart
}

func (p *workPush) ready(h *workflowHarness, home, artifacts string, inputs writtenInputs) {
	p.home, p.plan, p.artifacts, p.inputs, p.inputsData = home, h.planType, artifacts, inputs.file, inputs.checks
}

// memberWork is a prepared session, for the work after it. One job at a time uses it.
type memberWork struct {
	*memberStart
	// home is the composed home, level the session's level, see [accessOf], and checks the checks
	// of what the session sends.
	home, level string
	checks      *runPushChecks
	// outputs is what qory stores the outputs from, nil for a session without any, and findings
	// the run's findings, nil for none.
	outputs  *runOutputs
	findings *findingsRun
	// review is what a review reads and leaves, nil for each other session.
	review *reviewJoinPlan
	// inputs is the member qory of the session's inputs.json.
	inputs qoryInputs
}

// done starts the work after the session as a job.
func (m *memberServer) done() (string, error) {
	if m.calls == nil {
		if _, _, err := m.jobs(); err != nil {
			return "", err
		}
		return "", errors.New(textDoneByMain)
	}
	w := m.calls.now.Load().work
	if w == nil {
		return "", errors.New(textDoneTake)
	}
	return startJob(m.calls.jobs, jobDone, w.finish)
}

// finish is the job of done. Its result is the text for the agent.
func (w *memberWork) finish(ctx context.Context, log io.Writer) (any, error) {
	w.log = log
	err := w.after(ctx)
	var ask *hookAsk
	switch {
	case ctx.Err() != nil:
		return nil, ctx.Err()
	case errors.As(err, &ask):
		return ask.text, nil
	case err != nil:
		return nil, w.doneError(err)
	}
	d := w.state.Done
	if d.Fault != "" {
		return fmt.Sprintf(textDoneFault, strings.ReplaceAll(d.Fault, "\n", "\n  ")), nil
	}
	var lines []string
	if d.Found != "" {
		lines = append(lines, d.Found)
	}
	lines = append(lines, d.Hooks.Failed...)
	if since, err := w.since(ctx); err == nil && since != "" {
		return nil, fmt.Errorf(textDoneSince, since)
	}
	if d.Pushed.Text != "" {
		lines = append(lines, d.Pushed.Text)
	}
	for _, f := range w.folders {
		if f.state.Pushed != nil && f.state.Pushed.Text != "" {
			lines = append(lines, f.state.Pushed.Text)
		}
	}
	if len(d.Stored) > 0 {
		lines = append(lines, fmt.Sprintf(textDoneStored, strings.Join(d.Stored, ", ")))
	}
	return strings.Join(slices.Concat(lines, d.Left, []string{textDoneNext}), "\n"), nil
}

// fixError is an error whose text says what the agent does.
type fixError struct{ error }

func (e *fixError) Unwrap() error { return e.error }

// doneError is err, one of [memberWork.after], as the agent reads it.
func (w *memberWork) doneError(err error) error {
	var fix *fixError
	var api *runapi.Error
	var ofRun *accesskey.Refusal
	var none *signedcall.NoAnswer
	// An error of [runOutputs.store] keeps its refusal apart.
	cause := err
	if kept := (*shownCause)(nil); errors.As(err, &kept) {
		cause = kept.cause
	}
	code := ""
	if errors.As(cause, &ofRun) {
		code = ofRun.Code
	} else if errors.As(cause, &api) {
		code = api.Code
	}
	switch {
	case code == runapi.CodeRunEnded:
		return errors.New(textRunOver)
	case code == member.CodeNotFound:
		return fmt.Errorf(textDoneAgain, textRunNotFound)
	case code == member.CodeUnauthorized:
		return fmt.Errorf(textLogInAgain, w.server)
	case errors.As(err, &none):
		return fmt.Errorf(textDoneNoAnswer, w.server, cleanCause(none.Err))
	case errors.As(err, &fix):
		return errors.New(memberWording(fix.Error()))
	}
	if refused := refusedReport(err, "call done again"); refused != nil {
		return refused
	}
	return fmt.Errorf(textDoneAgain, strings.ReplaceAll(memberWording(err.Error()), "\n", "\n  "))
}

// memberWording is text, one that a run on a machine has too, without what only such a run says.
func memberWording(text string) string {
	for _, words := range []string{codeUsed, textCodeUsedUp, "qory run: "} {
		text = strings.ReplaceAll(text, words, "")
	}
	return text
}

// saveDone writes the state of the run after step.
func (w *memberWork) saveDone(step membersession.Step) error {
	if err := w.folder.Save(w.state); err != nil {
		return &fixError{stateFailed(err)}
	}
	return memberStop(step)
}

// after does what the state does not have yet.
func (w *memberWork) after(ctx context.Context) error {
	d := &w.state.Done
	if d.Next == nil && d.End == nil {
		if err := w.stillRuns(ctx); err != nil {
			return err
		}
	}
	if d.Pushed != nil && d.Next == nil && d.End == nil {
		since, err := w.since(ctx)
		if err != nil {
			return err
		}
		if since != "" {
			// A commit since the push is work that nothing checked, and no stored output has it.
			stored := strings.Join(d.Stored, ", ")
			d.Pushed, d.Stored = nil, nil
			if stored != "" {
				if err := w.folder.Save(w.state); err != nil {
					return &fixError{stateFailed(err)}
				}
				return &fixError{fmt.Errorf(textDoneRewrite, stored, outboxRel)}
			}
		}
	}
	if d.Pushed == nil && d.End == nil {
		if err := w.pass(ctx); err != nil {
			return err
		}
	}
	if d.Next == nil && d.End == nil {
		if err := w.send(ctx); err != nil {
			return err
		}
	}
	if d.End == nil {
		answer, err := provisioner.ReadNextSessionAnswer(d.Next)
		if err != nil {
			return &fixError{fmt.Errorf(textUpdate, w.server)}
		}
		if answer.Next != contracts.NextSessionKindEnd {
			return nil
		}
		d.End = &contracts.RunOutcome{State: event.StateSucceeded}
	}
	if d.Ended {
		return nil
	}
	now, err := w.calls.withKey(w.calls.now.Load())
	if err != nil {
		return &fixError{err}
	}
	err = now.run.End(ctx, *d.End)
	if _, over := runEndedLine(err); err != nil && !over {
		return err
	}
	d.Ended = true
	// What it cannot remove stays for [removeLeft].
	_ = removeReviewCopies(w.folder.RunDir(w.state.ID))
	return w.saveDone(membersession.StepEnded)
}

// pass is the first part: the work passes the checks and is pushed, or the harness left a fault.
func (w *memberWork) pass(ctx context.Context) error {
	var pusher memberPusher
	if canPush(w.code, w.level, w.branch) {
		pusher = w.pusher
		if err := w.hookLeft(); err != nil {
			return err
		}
		job.Step(ctx, stepCommitLeft)
		if err := pusher.commitLeft(ctx, int64(w.code.runNumber)); err != nil {
			return &fixError{err}
		}
		if err := w.commitFolders(ctx); err != nil {
			return err
		}
	}
	// A fault from before a stop ends the run too: the check does not run once more.
	if over, err := w.fault(); over || err != nil {
		return err
	}
	// All the rest is for this one commit: the agent and the member can commit meanwhile.
	head, err := w.head(ctx)
	if err != nil {
		return err
	}
	if err := w.folderHeads(ctx); err != nil {
		return err
	}
	d := &w.state.Done
	if pusher == nil {
		d.Head = head
		for _, f := range w.folders {
			f.state.Head = f.now
		}
	}
	if !w.hooksBegan(head) {
		if err := w.endCheck(ctx); err != nil {
			return err
		}
		if over, err := w.fault(); over || err != nil {
			return err
		}
		if err := memberStop(membersession.StepChecked); err != nil {
			return err
		}
		if pusher != nil {
			if head, err = w.mergeBases(ctx, head); err != nil {
				return &fixError{err}
			}
			if err := memberStop(membersession.StepMerged); err != nil {
				return err
			}
		}
		if w.review == nil {
			if err := w.suites(ctx, head); err != nil {
				return err
			}
			if err := memberStop(membersession.StepTested); err != nil {
				return err
			}
		}
	}
	if err := w.hooksAfter(ctx, head); err != nil {
		return err
	}
	if w.review != nil {
		return w.passReports(ctx)
	}
	if err := w.version(ctx, head); err != nil {
		return err
	}
	if err := w.checkOutputs(ctx); err != nil {
		return err
	}
	pushed := membersession.Pushed{At: time.Now(), Commit: head}
	if pusher != nil {
		job.Step(ctx, stepPush)
		folders, err := w.pushOfFolders(ctx)
		if err != nil {
			return err
		}
		if err := w.stillRuns(ctx); err != nil {
			return err
		}
		if pushed, err = pusher.push(ctx, head, w.ranOn(".", head)); err != nil {
			return ofPush(err, nil, folders)
		}
	}
	d.Pushed = &pushed
	return w.saveDone(membersession.StepPushed)
}

// ofPush is err, one of the push of the folder f, nil for the checkout: one that the agent fixes,
// unless the report did not get through. pushed are the lines of what is pushed before it.
func ofPush(err error, f *memberFolder, pushed []string) error {
	if errors.As(err, new(*unsentError)) {
		return err
	}
	if len(pushed) > 0 {
		if rest, nothing := strings.CutPrefix(err.Error(), textMemberNothing); nothing {
			err = errors.New(rest)
		}
	}
	if f != nil {
		err = f.in(err)
	}
	if len(pushed) > 0 {
		err = fmt.Errorf("%s\n%w", strings.Join(pushed, "\n"), err)
	}
	return &fixError{err}
}

// stillRuns is the error of a run that ended at Qory Apiary, such as one whose work item somebody
// freed: done does nothing for it, and pushes nothing.
func (s *memberStart) stillRuns(ctx context.Context) error {
	run, err := s.runNow()
	if err != nil {
		return &fixError{err}
	}
	return run.Live(ctx)
}

// fault makes a fault file of the harness the end of the run, and reports whether there is one.
func (w *memberWork) fault() (bool, error) {
	fault := readFault(w.place.Root, "", w.harness.rep)
	if fault == nil {
		return false, nil
	}
	return true, w.endWith(fault)
}

// endWith makes fault, one of the harness, the end of the run.
func (w *memberWork) endWith(fault error) error {
	out := faultOutcome(session.Outcome{State: event.StateSucceeded})
	w.state.Done.Fault = memberWording(fault.Error())
	if left := (*harnessFault)(nil); errors.As(fault, &left) && left.reason != "" {
		w.state.Done.Fault = left.reason
	}
	w.state.Done.End = &contracts.RunOutcome{State: out.State, Reason: out.Reason, Fault: runFaultOf(fault)}
	return w.saveDone(membersession.StepChecked)
}

// The end check of the harness, which a hook of each runtime runs on a machine: endCheckFile is
// the file with it in a composed home, endCheckEntry the path of a hook, by which it finds the
// home, endCheckLimit the limit of the hook, and endCheckGoesOn the exit status of
// [endCheckRunner] for work that is not finished. Node exits with 1 when the file does not load.
const (
	endCheckGoesOn = 10
	endCheckLimit  = 350 * time.Second
)

var (
	endCheckFile  = filepath.Join("modules", "core", "hooks", "end-gate.cjs")
	endCheckEntry = filepath.Join("hooks", "end-gate.cjs")
)

// endCheckRunner runs the check of its first argument, [endCheckFile], as the hook at its second
// one does for the folder of its third.
const endCheckRunner = `'use strict';
const [file, script, cwd] = process.argv.slice(1);
const { check, clearCache } = require(file);
const { status, text } = check({ cwd, script });
if (status !== 1) clearCache(cwd, script);
if (text) process.stdout.write(text + '\n');
process.exitCode = status === 1 ? 10 : status === 0 ? 0 : 1;
`

// endCheck runs the end check of the harness, which counts its tries by the session. Its error is
// what the check found, while the agent has another try. After the last try the session ends, and
// Found of the state is what the check found. A check that fails itself lets the session end too,
// as on a machine. A harness without the check has none.
//
// shortcut: a check that lets the session end says what it found only by more than one line;
// replace when it returns its findings apart.
func (w *memberWork) endCheck(ctx context.Context) error {
	file := filepath.Join(w.home, endCheckFile)
	if _, err := os.Stat(file); err != nil {
		return nil
	}
	job.Step(ctx, stepEndCheck)
	root := w.place.Root
	maskMemberFiles(root, memberPaths(root))
	var b bytes.Buffer
	output := hostrun.NewLog(&b)
	res, err := hostrun.Run(ctx, hostrun.Command{
		Args: []string{"node", "-e", endCheckRunner, file, filepath.Join(w.home, endCheckEntry), root},
		Dir:  root, Env: append(slices.Clone(w.env), "QORY_HARNESS_HOME="+w.home, "CLAUDE_PROJECT_DIR="+root),
		Limit: endCheckLimit, Log: io.MultiWriter(w.log, output), Stderr: w.log,
	})
	if res.Cancelled {
		err = ctx.Err()
	}
	if err = errors.Join(err, output.Close()); err != nil {
		return err
	}
	text := sourcetext.Escape(strings.TrimSpace(b.String()))
	if res.Status() == endCheckGoesOn {
		return &fixError{errors.New(text)}
	}
	w.state.Done.Found = ""
	if strings.Contains(text, "\n") {
		w.state.Done.Found = text
	}
	return nil
}

// head is the commit of the checkout, "" for a session with no branch and for a review, which
// leaves the checkout alone.
func (w *memberWork) head(ctx context.Context) (string, error) {
	if w.branch == nil || !w.code.writes() || w.review != nil {
		return "", nil
	}
	head, err := headSince(ctx, w.place, w.dir, w.branch.Ref, w.state.Checkout.Repository.Commit, canPush(w.code, w.level, w.branch))
	if err != nil {
		return "", &fixError{err}
	}
	return head, nil
}

// headSince is the commit of the checkout at place, on the branch ref, of a session that started at
// start. With pushes, the branch can lack start: [memberPush.merge] then says whether it may.
func headSince(ctx context.Context, place checkout.Place, dir, ref, start string, pushes bool) (string, error) {
	head, there := preparation.MemberCheckoutAt(ctx, place, dir, ref, start)
	if !there && pushes {
		_, there = preparation.MemberCheckoutAt(ctx, place, dir, ref, head)
	}
	switch {
	case there:
		return head, nil
	case pushes, preparation.MemberBranchHas(ctx, place, dir, ref, start):
		return "", fmt.Errorf(textDoneSwitch, shellQuote(preparation.ShownPath(ref)))
	}
	return "", fmt.Errorf(textDoneStart, shownCommitID(start), preparation.ShownPath(ref))
}

// version sets the version of the branch to the commits up to head, one of
// [memberWork.head], which the outputs are filled from.
func (w *memberWork) version(ctx context.Context, head string) (err error) {
	if head != "" {
		w.branch.Version, err = preparation.MemberVersion(ctx, w.place, w.dir, w.code.targetRef.Address.System, w.state.Checkout.Repository, w.branch.Base, head)
	}
	return err
}

// suites runs the full suite of head, the commit to push, posts what it found, as on a machine,
// and returns a red one as the error: the agent fixes it in this session. A session goes on as on a
// machine when it cannot push a fix, or when its verdict already says that the work does not pass.
func (w *memberWork) suites(ctx context.Context, head string) error {
	if w.branch == nil || w.level == stack.AccessRead {
		return nil
	}
	f := w.findings
	if f != nil {
		f.agent, f.read = nil, false
	}
	end, err := w.runSuites(ctx, head, fullSuiteOf(w.code), w.state.Session)
	if err != nil || end == nil {
		return err
	}
	w.state.Suite.Start = w.state.Checkout.Checked
	for _, f := range w.folders {
		f.state.Suite.Start = f.state.Checked
	}
	if _, err := end.suites.report(ctx, ctx, time.Time{}, end.judged, session.Outcome{State: event.StateSucceeded}); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return withCause(errors.New(cmp.Or(end.text(), err.Error())), cmp.Or(end.suites.failed, err))
	}
	red := w.keepSuites(ctx, end)
	stands := f.active() && f.agent != nil && f.agent.verdict != runapi.VerdictPassed
	fixes := red && !stands && canPush(w.code, w.level, w.branch)
	if fixes && f.active() && f.sent != "" {
		// The verdict of the session is one after this: qory sends passed once the suite is green.
		sent := f.sent
		f.noteSession(ctx)
		f.sent = sent
	}
	w.noteFindings()
	if err := w.folder.Save(w.state); err != nil {
		return &fixError{stateFailed(err)}
	}
	if fixes {
		return &fixError{errors.New(end.text())}
	}
	if !red {
		w.tested(head)
	}
	return nil
}

// runSuites runs the full suites of head, the commit of the checkout, and of the commit of each
// folder, for the session number, see [memberSuites.runAfter].
func (w *memberWork) runSuites(ctx context.Context, head string, fullSuite bool, number int) (*memberSuitesEnd, error) {
	c := w.state.Checkout
	heads, merges, commits := map[string]string{".": c.Checked}, map[string]string{}, map[string]string{".": head}
	if m := w.state.Push.Merged; m == head && w.state.Done.Head == c.Repository.Commit && !hasOwn(ctx, w.place, c.Repository, w.state.Push) {
		merges["."] = m
	}
	w.addFolders(ctx, heads, merges, commits)
	return memberSuites{
		suiteSetup: suiteSetup{
			run: w, runID: w.state.ID, fullSuite: fullSuite, commands: w.harness.conf.Commands, folderCommands: w.code.folderCommands(),
			fetch: w.harness.res.Fetch, extensions: w.harness.rep.Extensions, last: w.lastSuite(), session: number, findings: w.findings,
			judges: w.harness.judges, branch: w.branch, heads: heads, merges: merges,
		},
		checkout: w.place.Root, commits: commits, paths: memberPaths(w.place.Root), env: w.env, log: w.log,
	}.runAfter(ctx)
}

// keepSuites keeps the results of end for the next call, and reports whether one is red. A restart
// has the green ones.
func (w *memberWork) keepSuites(ctx context.Context, end *memberSuitesEnd) (red bool) {
	w.calls.suite = end.suites.kept(ctx, w.lastSuite())
	if red = end.judged.ending.State.Red(); !red {
		saveSuite(&w.state.Suite, w.calls.suite)
		for _, f := range w.folders {
			saveSuite(&f.state.Suite, w.calls.suite.folder(f.state.Repository.Name))
		}
	}
	return red
}

// ranOn reports whether the last suite of the folder name, "." for the checkout, ran to its end on
// commit.
func (w *memberWork) ranOn(name, commit string) bool {
	last := w.lastSuite()
	if name != "." {
		last = last.folder(name)
	}
	return testedCommit(last) == commit && last.outcome.State != suite.Timeout
}

// tested notes that head and the commit of each folder went through the suites.
func (w *memberWork) tested(head string) {
	w.state.Checkout.Checked = head
	for _, f := range w.folders {
		f.state.Checked = f.now
	}
}

// noteFindings puts what the findings know of the session into the state, see
// [memberWork.restoreFindings].
func (w *memberWork) noteFindings() {
	if f := w.findings; f.active() {
		w.state.Findings = membersession.Findings{Passes: f.since, Verdict: f.verdictBefore, Sent: f.sent}
	}
}

// restoreFindings is what [memberWork.noteFindings] kept: the ledger and the verdict of the
// session itself are at Qory Apiary since.
func (w *memberWork) restoreFindings() {
	if f, kept := w.findings, w.state.Findings; f.active() {
		f.since, f.verdictBefore, f.sent = kept.Passes, kept.Verdict, kept.Sent
	}
}

// readyOutputs are the outputs in the outbox, filled from the version of the branch.
func (w *memberWork) readyOutputs() ([]readyOutput, error) {
	ready, err := w.outputs.ready(w.log, recordOf(w.branch, w.outputs.target), "")
	if err != nil {
		return nil, &fixError{fmt.Errorf(textDoneFix, err)}
	}
	return ready, nil
}

// checkOutputs checks the outputs before the push, so that the agent fixes them first.
func (w *memberWork) checkOutputs(ctx context.Context) error {
	if w.outputs == nil {
		return nil
	}
	ready, err := w.readyOutputs()
	if err != nil {
		return err
	}
	for _, r := range ready {
		files := make([]pushcheck.File, len(r.push.Files))
		for i, f := range r.push.Files {
			files[i] = pushcheck.File{Name: f.Filename, Content: f.Content}
		}
		failed, err := w.checks.check(ctx, r.push.Type, files)
		if err != nil {
			return err
		}
		if failed != nil {
			return &fixError{fmt.Errorf(textDoneFix, strings.Join(append([]string{failed.Step}, failed.Findings...), "\n"))}
		}
	}
	return nil
}

// send is the second part: it stores the outputs, posts the findings, and asks what is next. A run
// that is not shared has one session, so it ends then, as on a machine.
func (w *memberWork) send(ctx context.Context) error {
	pushes := canPush(w.code, w.level, w.branch)
	draft := func(head string) string {
		if w.branch == nil {
			return head
		}
		return draftVersion(w.state.Checkout.Repository, w.state.Push, head)
	}
	if err := w.version(ctx, draft(w.state.Done.Pushed.Commit)); err != nil {
		return err
	}
	if err := w.store(ctx); err != nil {
		return err
	}
	w.findings.begin(w.pushedBases(), pushes)
	if w.level != stack.AccessRead && w.findings.active() {
		if err := w.findings.postBases(ctx, "the stage did not end"); err != nil {
			return err
		}
	}
	if !w.code.shared {
		w.state.Done.End = &contracts.RunOutcome{State: event.StateSucceeded}
		return w.saveDone(membersession.StepAsked)
	}
	job.Step(ctx, stepAskNext)
	// failed is the error of the last request, which [finishSession] has as a text only. An
	// answer that this qory cannot read is one for [memberWork.after].
	var failed error
	next, err := finishSession(ctx, sessionEnd{
		session: w.state.Session, outcome: session.Outcome{State: event.StateSucceeded}, findings: w.findings, review: w.review, report: w.harness.rep, posts: pushes,
		facts: func() provisioner.DraftFacts {
			facts := provisioner.DraftFacts{DraftVersion: draft(w.state.Done.Head), ChangeRequests: w.folderFacts(pushes)}
			if w.pusher != nil {
				facts.Base, facts.BaseVersion = w.pusher.base(pushes, !w.state.Asked)
			}
			return facts
		},
		send: func(ctx context.Context, body []byte) ([]byte, error) {
			now, err := w.calls.withKey(w.calls.now.Load())
			if err != nil {
				failed = &fixError{err}
				return nil, failed
			}
			answer, err := now.run.NextSession(ctx, body)
			if failed = err; err != nil {
				return nil, err
			}
			// Before anything reads it: a stop from here on does not ask again.
			w.state.Done.Next, w.state.Asked = answer, true
			w.told()
			return answer, w.folder.Save(w.state)
		},
		byMember: true, w: w.log,
	})
	switch {
	case next.ended != "":
		return &fixError{errors.New(textRunOver)}
	case next.fault != nil:
		return w.endWith(next.fault)
	case failed != nil:
		return failed
	case err != nil && w.state.Done.Next == nil:
		return err
	}
	return memberStop(membersession.StepAsked)
}

// leaves notes each output that the outbox has and ready lacks, see [runOutputs.ready]: the answer
// says why qory does not store it.
func (w *memberWork) leaves(ready []readyOutput) error {
	w.state.Done.Left = nil
	for _, stage := range w.outputs.stage {
		t := typeOf(w.outputs.types, stage.Type)
		_, found, err := readOutput(w.outputs.root, t)
		if err != nil {
			return err
		}
		if !found || slices.ContainsFunc(ready, func(r readyOutput) bool { return r.push.Type == t.Name }) {
			continue
		}
		text := textDoneNoCommit
		if w.branch != nil && w.branch.Repositories[0].Listed {
			text = textDoneOpen
		}
		w.state.Done.Left = append(w.state.Done.Left, fmt.Sprintf(text, provisioner.ShownType(t.Name)))
	}
	return nil
}

// store stores the outputs in the outbox. After a stop, the first one of them can be stored
// already: it only goes from the outbox then.
func (w *memberWork) store(ctx context.Context) error {
	if w.outputs == nil {
		return nil
	}
	job.Step(ctx, stepStore)
	client, err := w.calls.runAPI(w.calls.now.Load())
	if err != nil {
		return err
	}
	ready, err := w.readyOutputs()
	if err != nil {
		return err
	}
	d := &w.state.Done
	w.outputs.stored = func(typ string) error {
		if shown := provisioner.ShownType(typ); !slices.Contains(d.Stored, shown) {
			d.Stored = append(d.Stored, shown)
		}
		if err := w.folder.Save(w.state); err != nil {
			return &fixError{stateFailed(err)}
		}
		return nil
	}
	if d.Storing && len(ready) > 0 {
		stored, err := versionStored(ctx, client, w.state.ID, ready[0].push)
		if err != nil {
			return err
		}
		if stored {
			if err := w.outputs.stored(ready[0].push.Type); err != nil {
				return err
			}
			if err := removeStored(w.outputs.root, ready[0]); err != nil {
				return err
			}
		}
	}
	if err := w.leaves(ready); err != nil {
		return err
	}
	d.Storing = true
	if err := w.folder.Save(w.state); err != nil {
		return &fixError{stateFailed(err)}
	}
	err = w.outputs.store(ctx, w.log, client, w.state.ID, "", w.branch, w.checks)
	if errors.As(err, new(*outputsInvalid)) {
		return &fixError{fmt.Errorf(textDoneFix, err)}
	}
	if err != nil {
		return err
	}
	d.Storing = false
	return w.saveDone(membersession.StepStored)
}
