package cmd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/qoryai/forager/event"
	"github.com/qoryai/forager/session"
	"github.com/qoryai/forager/sink"

	"github.com/qoryai/qory/internal/hookrun"
	"github.com/qoryai/qory/internal/runapi"
	"github.com/qoryai/qory/internal/stack"
	"github.com/qoryai/qory/internal/suite"
	"github.com/qoryai/qory/internal/verdictformat"
)

// maxPlan is the most bytes of the file of a plan that qory reads.
const maxPlan = 1 << 20

// planFile is the name of the file of a version of the plan type plan: the type and ".md".
func planFile(plan string) string { return plan + ".md" }

// noPlanCommand is the command of the after step of a session whose workflow has no plan
// type. The step still checks whether HEAD moved, which the script of [suite.Command] decides: a
// session that left HEAD where it started is skipped, and the command of any other is not a
// suite, see [suiteRun.noPlan]. The step of such a workflow has the start commit as its
// tested commit, since the workflow has no suite result.
const noPlanCommand = "true"

// The lines of qory run about the full suite. A line with an instruction starts with the fix,
// and has at most 100 characters in its first line.
const (
	textSuiteSkipped = "the full suite did not run: the session left HEAD at the commit it started at"
	textSuiteHasLast = "the full suite did not run: the run has a suite result for the commit of HEAD"
	textSuiteGreen   = "the full suite passed, so qory posts no verdict"
	textSuiteCut     = "qory run was stopped while the full suite ran, so the run closes cancelled"
	textSuiteStands  = "the verdict %s of the agent stands over the red full suite"
	textSuitePosted  = "posted the verdict %s for the full suite"
	textSuiteNoRoom  = "the verdict of the agent has 20 points already, so qory adds none for the full suite"
	textSuiteNoPost  = "Take the work item in again in Qory Apiary: qory could not post the suite's verdict.\n  %s"
	textSuiteNoClear = "Remove .git/qory-suite from the session's folder: qory could not remove it.\n  %s"
	textSuiteNoFile  = "qory could not write the suite result file of the review.\n  %s"
)

// The lines of the point of the verdict that a red suite sets. Each is one sentence on one line
// of at most 100 characters in its first line.
const (
	textPointHosts    = "Allow %s in the run's policy, or change the suite: it failed after the refusal%s."
	textPointDenied   = "Refused connections: the run's Connections tab, Denied."
	textPointFailed   = "The full suite failed: %d of %d tests failed."
	textPointExit     = "The full suite failed: its command exited with status %d."
	textPointNoTests  = "The full suite ran 0 tests, so it proves nothing."
	textPointMismatch = "The full suite failed: the totals of its result file do not match its testcases."
	textPointStopped  = "The full suite did not finish: the run was stopped."
	textPointTimeout  = "The full suite did not finish: the after step reached its limit of %d minutes."
	maxPointLine      = 100
)

// The points of a suite that did not start, which a person must see: the cause follows the colon.
const (
	textShownMac           = "The full suite needs a Linux machine; this machine runs Docker on macOS."
	textShownNone          = "The full suite's container did not start."
	textShownExit          = "The full suite's container exited with status "
	textPointNoStartCap    = "The full suite did not start: the after step used its %d minutes before the command."
	textPointNoStartMac    = "The full suite needs a Linux machine, and this run's machine runs Docker on macOS."
	textPointNoStartNone   = "The full suite did not start, because its container did not start."
	textPointNoStartFolder = "The full suite did not start: the script could not make a folder it needs."
	textPointNoStartClone  = "The full suite did not start: git could not clone HEAD of the workspace."
	textPointNoStartHead   = "The full suite did not start: git could not read HEAD of the workspace."
	textPointNoStartShell  = "The full suite did not start: the image may lack sh or git (exit 127)."
	textPointNoStartExit   = "The full suite did not start, because its container exited with status %d."
	// textPointOwnStatus is the point of a suite whose command wrote the status file of the
	// script, "skipped", at a HEAD that the script runs the command for: a member of the
	// workspace reads it. textShownOwnStatus is qory's line for it, which names the file.
	textPointOwnStatus = "The agents' tests changed the full suite's result, so Qory can't trust it."
	textShownOwnStatus = "The full suite's command wrote its status to .git/qory-suite, so qory could not trust the suite's result."
	// textFixOwnStatus is the fix of that point, which Qory Apiary shows after the point's
	// text.
	textFixOwnStatus = "Run another round to have them fix it."
)

// The reasons of a full suite that did not run, in full_suite of a verdict that qory posts:
// each is one sentence that a person reads after "The full test suite did not run: ".
const (
	textNotRunPlan        = "The plan has no command for the full test suite that Qory can run."
	textNotRunNotApproved = "The plan that has its command is not approved."
	textNotRunPlanRead    = "Qory could not read the plan."
	textNotRunNoPlanIn    = "Qory found no plan with its command."
	textNotRunNoRunAPI    = "The run's machine could not reach Qory Apiary."
	textNotRunNoGit       = "The work has no git repository."
	textNotRunBadStart    = "Qory could not read the commit that the work started at."
	textNotRunNoAfter     = "The run ended before the suite could start."
	textNotRunMachine     = "The run's machine could not start it."
	textNotRunMac         = "It needs a Linux machine, and the run's machine has macOS."
	textNotRunCap         = "The setup took all of the suite's %d minutes."
	textNotRunStopped     = "The run was stopped before the suite started."
)

// suiteMinutes is the time the suite's cap counts in: the cap is limit minutes.
const suiteMinutes = time.Minute

// maxVerdictPoints is the most points a verdict has, 20, as the verdict format allows.
const maxVerdictPoints = 20

// errNoVerdictFile is the error of a version of the verdict of the run that has no file.
var errNoVerdictFile = errors.New("the run's verdict has no file")

// errNoPlan is why a run has no suite command: the run started with no version of its plan
// type, or qory could not read it.
var errNoPlan = errors.New("the run started with no version of its plan type")

// errPlanNotApproved is why a run has no suite command: the stage does not write the plan type,
// and no gate approved a version of it, so no push can give the run one.
var errPlanNotApproved = errors.New("no gate approved a version of the plan type")

// errPlanTooBig is the error of a plan whose file is over [maxPlan] bytes.
var errPlanTooBig = errors.New("the plan is too large")

// suiteSetup is what [openSuites] needs from a run that has its session about to join.
type suiteSetup struct {
	run    openedRun
	spec   *runSpec
	runID  string
	walled bool
	// readOnly is whether the run only reads the checkout, so no commit comes of it.
	readOnly bool
	// fullSuite is full_suite of the run documents' type_settings: whether the session runs
	// the full suite.
	fullSuite bool
	// workflow is the workflow of the run, and plan the plan type set in
	// workflows.<name>.plan for it, "" for a workflow that sets none.
	workflow, plan string
	// written is whether the stage writes the plan type, see [planVersion].
	written bool
	// extensions is the harness extensions of the report that the run composed.
	extensions map[string]any
	said       func(string)
	// last is the last suite record of the run, nil for none: its commit is the tested commit
	// of the after step, see [testedCommit].
	last *suiteRecord
	// session is the number of the session whose suite it is, from 1.
	session int
	// findings is the run's findings, nil for a run that has none: the suite's finding is
	// posted with them.
	findings *findingsRun
	// readsFault is whether qory reads the session's fault file once it ends: the after step
	// then runs no suite command when the workspace has the file.
	readsFault bool
}

// suiteRun is the full suite of one session: the after step that runs it, and the judgement of
// its outcome and the post of its verdict, see [suiteRun.after].
type suiteRun struct {
	run     openedRun
	runID   string
	said    func(string)
	dir     string
	full    suite.Full
	minutes int
	// session is the number of the session, which the suite result file's name has.
	session int
	// findings is the run's findings, see [suiteSetup].
	findings *findingsRun
	// record is the suite of this session that [suiteRun.kept] hands to the loop, set by
	// [suiteRun.after]: nil for a suite that did not run and for a session whose HEAD is the
	// commit that the run has a suite result for.
	record *suiteRecord
	// faulted is whether record is that of a fault, which has no after step.
	faulted bool
	// fault is why no suite runs for this session, nil when the after step is set.
	fault *suiteFault
	// noPlan is set for a session whose workflow has no plan type: the fault that a session
	// whose HEAD moved gets. A session whose HEAD did not move is skipped.
	noPlan *suiteFault
	// tested is the commit that the after step skips the suite for, see [suite.Command].
	tested string
	// result is the suite's result as the verdict that [suiteRun.post] posts has it, nil for
	// none: set by [suiteRun.after], and never for the verdict of a red hook.
	result *runapi.FullSuite
}

// openSuites sets the after step of the full suite on the session's spec and returns the run that
// judges it; nil when the session runs none. A cause that stops the step is kept as the run's fault.
func openSuites(ctx context.Context, s suiteSetup) *suiteRun {
	if !s.walled || s.readOnly || !s.fullSuite {
		return nil
	}
	r := &suiteRun{run: s.run, runID: s.runID, said: s.said, dir: s.spec.Dir, minutes: suite.LimitMinutes(s.extensions), session: s.session, findings: s.findings}
	if s.plan == "" {
		// No version of a plan type sets a command, so the after step only checks whether HEAD
		// moved: its tested commit is the start commit.
		r.full, r.noPlan = suite.Full{Command: noPlanCommand}, noPlanFault(s.workflow)
	} else {
		// A cause that no After step can show is kept, and judged once the session ends.
		if _, _, err := s.run.RunAPI(); err != nil {
			r.fault = noRunAPIFault()
			s.said(r.fault.line())
			return r
		}
		planCtx, cancelPlan := context.WithTimeout(ctx, suitePlanWait)
		var err error
		r.full, err = launchFull(planCtx, s.run, s.plan, s.written)
		cancelPlan()
		if err != nil {
			r.fault = faultOf(err, s.plan, s.written)
			s.said(r.fault.line())
			return r
		}
	}
	if info, err := os.Lstat(filepath.Join(s.spec.Dir, ".git")); err != nil || !info.IsDir() {
		r.fault = noGitFault()
		s.said(r.fault.line())
		return r
	}
	start := headCommit(ctx, s.spec.Dir)
	tested := testedCommit(s.last)
	if r.noPlan != nil {
		tested = start
	}
	after, err := suite.Command(start, tested, r.full, s.readsFault)
	if err != nil {
		r.fault = faultOf(err, s.plan, s.written)
		s.said(r.fault.line())
		return r
	}
	s.spec.After, s.spec.AfterTimeout = after, afterLimit(r.minutes)
	r.tested = tested
	return r
}

// testedCommit is the commit that the run has a suite result for: the commit of the marker
// line of last, never the commit of its status file, which the suite's code can write. It
// is "" for no record, a record with no suite result file and a record with no marker.
func testedCommit(last *suiteRecord) string {
	if last == nil || last.path == "" {
		return ""
	}
	return last.head
}

// afterLimit is the time limit of the after step: the suite's cap alone. The session's time
// limit covers the agent's runtime only.
func afterLimit(minutes int) time.Duration { return time.Duration(minutes) * suiteMinutes }

// writtenOf is whether the stage of a run from Qory Apiary writes the plan type plan,
// false for a run with no run code.
var writtenOf = func(c *codeRun, plan string) bool { return slices.Contains(c.writtenTypes(), plan) }

// fullSuiteOf is whether the session of a run from Qory Apiary runs the full suite: full_suite
// of the run documents' type_settings, false for a run with no run code.
var fullSuiteOf = func(c *codeRun) bool { return c != nil && c.fullSuite }

// planOf is the workflow of a run from Qory Apiary and the plan type set in
// workflows.<name>.plan for it, "" for each when the run has no run code and "" for the type of a
// workflow that sets none.
var planOf = func(c *codeRun, workflows map[string]stack.Workflow) (workflow, plan string) {
	if c == nil {
		return "", ""
	}
	return c.workflow, workflows[c.workflow].Plan
}

// textFullSuiteNoPlan is the refusal of a session whose full_suite flag is set and whose workflow
// has write-no-push access. The flag comes from the run documents, or from the next-session
// answer: the one before session 1, or the one before a later session. That access allows no
// plan, see [stack.Workflow], so no plan type could give the suite its full command. Line 1 is
// the cause and has no fix, since the reader cannot change full_suite. The first %s is "The run
// documents ask" or "The next-session answer asks", the second is "run" for session 1 and
// "session" for a later session, the third is the workflow.
const textFullSuiteNoPlan = "%s for the full suite in a write-no-push workflow.\n  The %s did not start: %s has write-no-push access, so it has no plan to read the full suite from" + codeUsed

// fullSuiteNoPlan is the error of a run from a run code whose full_suite flag is set and whose
// workflow, in workflows, has write-no-push access, nil for any other run. answered is whether
// the flag comes from a next-session answer, not from the run documents: the answer before
// session 1, or the one before a later session (later is true). A run that only reads the
// checkout runs no suite and is not refused. The error is exit 1 and closes the run failed before
// the join. Line 1 is the cause: it starts "The next-session answer asks" for a flag from an
// answer, and "The run documents ask" otherwise. Line 2 says "The session did not start" for a
// later session, and "The run did not start" for session 1.
func fullSuiteNoPlan(c *codeRun, workflows map[string]stack.Workflow, answered, later bool) error {
	declared := (&stack.Stack{Workflows: workflows}).AccessOf(c.workflow)
	if !fullSuiteOf(c) || declared != stack.AccessWriteNoPush || readsOnly(c, workflows) {
		return nil
	}
	asks, started := "The run documents ask", "run"
	if answered || later {
		asks = "The next-session answer asks"
	}
	if later {
		started = "session"
	}
	return fmt.Errorf(textFullSuiteNoPlan, asks, started, c.workflow)
}

// suitePlanWait is the longest the read of the plan at the run's start may take.
const suitePlanWait = 15 * time.Second

// headCommit is the commit that HEAD has in dir, "" when dir has none or [hookrun.Head] cannot
// read it for certain. It runs no git: a run's setup and its agents can write dir, so git here
// could run a program of their configuration.
func headCommit(_ context.Context, dir string) string {
	head, err := hookrun.Head(dir)
	if err != nil {
		return ""
	}
	return head
}

// launchFull is the full row of the plan type plan, in the version that the run's work item has at
// the run's launch, read through the run API, from the work item's artifacts: see [readPlan] for
// written. An error is [errNoPlan], [errPlanNotApproved] or an error of [suite.FullRow].
func launchFull(ctx context.Context, run openedRun, plan string, written bool) (suite.Full, error) {
	httpClient, base, err := run.RunAPI()
	if err != nil {
		return suite.Full{}, fmt.Errorf("%w: %s", errNoPlan, shownError(err))
	}
	client, err := runapi.New(base, httpClient)
	if err != nil {
		return suite.Full{}, fmt.Errorf("%w: %s", errNoPlan, shownError(err))
	}
	text, err := readPlan(ctx, client, plan, written)
	if err != nil {
		return suite.Full{}, err
	}
	return suite.FullRow(text)
}

// readPlan is the text of the version [planVersion] gives of the artifact of type plan, as the
// index lists it, with written whether the run's stage writes the type: the name main, or the one
// name, among the names with an approved version when the stage does not write the type; a
// withdrawn name has none. The file is [planFile]. A type that the stage does not write
// and that no gate approved is [errPlanNotApproved].
func readPlan(ctx context.Context, client *runapi.Client, plan string, written bool) (string, error) {
	index, err := client.Artifacts(ctx)
	if err != nil {
		return "", fmt.Errorf("%w: %s", errNoPlan, shownError(err))
	}
	var plans []runapi.Artifact
	for _, a := range index.Artifacts {
		if a.Type == plan && !withdrawn(a) {
			plans = append(plans, a)
		}
	}
	notFound := errNoPlan
	if !written {
		// A type that the stage does not write is read from an artifact that a gate approved: an
		// artifact that a session pushed under another name changes nothing.
		notFound = errPlanNotApproved
		plans = slices.DeleteFunc(plans, func(a runapi.Artifact) bool { return a.ApprovedVersion == nil })
		if len(plans) == 0 {
			return "", notFound
		}
	}
	chosen := -1
	for i, a := range plans {
		if a.Name == defaultName || len(plans) == 1 {
			chosen = i
			break
		}
	}
	if chosen < 0 {
		return "", errNoPlan
	}
	version := planVersion(plans[chosen], written)
	if version == nil {
		return "", notFound
	}
	for _, file := range version.Files {
		if file.Filename != planFile(plan) {
			continue
		}
		if file.Size > maxPlan {
			return "", fmt.Errorf("%w: %s is over %d bytes", errPlanTooBig, planFile(plan), maxPlan)
		}
		var text bytes.Buffer
		if err := client.Download(ctx, version.ID, file, &text); err != nil {
			return "", fmt.Errorf("%w: %s", errNoPlan, shownError(err))
		}
		return text.String(), nil
	}
	return "", errNoPlan
}

// suiteRecord is a full suite that ran or that qory could not start: where its suite
// result file is, how it ended, and the commit it ran on. The loop of qory run keeps the
// last one for the review session, which reads the suite of the commit that it reviews.
type suiteRecord struct {
	// path is the suite result file, "" when the suite had no after step to read output from
	// or qory could not write the file.
	path string
	// outcome is how the suite ended. Its Commit is the commit that the status file of the
	// workspace has, which the suite's code can write, "" for a suite that did not start.
	outcome suite.Outcome
	// head is the commit of the [suite.HeadMarker] line that is the first line of the after
	// step's standard output, which the script prints before the suite's code runs: the
	// commit the suite ran on, "" for a suite with no marker in the run's events. The review
	// session compares this one.
	head string
	// full is the suite's result as a verdict that qory posts has it, nil for none, see
	// [suiteRun.fullSuite].
	full *runapi.FullSuite
}

// kept returns the record that the loop keeps after the session: this session's, or before
// when the session ran no suite or HEAD is the commit of before, since that suite still
// describes HEAD. A nil r returns before. A session with no suite because of a fault,
// which has no after step to show whether HEAD moved, keeps before as well when HEAD of
// the session's folder is still the commit that before has a marker for: the fault does
// not replace a suite that describes HEAD.
func (r *suiteRun) kept(ctx context.Context, before *suiteRecord) *suiteRecord {
	if r == nil || r.record == nil {
		return before
	}
	if r.faulted && before != nil && before.head != "" && headCommit(ctx, r.dir) == before.head {
		return before
	}
	return r.record
}

// reviewDir is the folder of the run's folder that has the suite result files. No session
// can write it: Forager shows an agent's container only sessions/<n> of the run's folder,
// read-only, and qory adds no mount of it. It is not the reports folder of a review
// session, see [newReviewReports].
const reviewDir = "review"

// keep sets r.record for the suite that ended as got, and writes its
// suite result file for the review session: the counts of the result file and the last
// lines of the after step's output from the run's events. A session whose HEAD is the
// commit that the run has a suite result for has no record. A fault has a record and no
// file, since the after step did not run. A file that cannot be written leaves the record
// with no path and prints the line.
func (r *suiteRun) keep(res *session.Result, fault *suiteFault, got suite.Outcome) {
	switch {
	case fault != nil:
		r.record, r.faulted = &suiteRecord{outcome: suite.Outcome{State: suite.Failed}}, true
		return
	case got.State == suite.Skipped:
		return
	}
	events := filepath.Join(r.run.Dir(), sink.EventsFile)
	r.record = &suiteRecord{outcome: got, head: suite.ReadHead(events, res.After.Step)}
	var counts suite.Counts
	if got.Counts != nil {
		counts = *got.Counts
	}
	output := suite.ReadOutput(events, res.After.Step)
	dir := filepath.Join(r.run.Dir(), reviewDir)
	path := filepath.Join(dir, fmt.Sprintf("suite-%d.json", r.session))
	err := os.MkdirAll(dir, 0o700)
	if err == nil {
		err = suite.WriteResult(path, suite.NewResult(counts, output))
	}
	if err != nil {
		r.said(fmt.Sprintf(textSuiteNoFile, shownError(err)))
		return
	}
	r.record.path = path
}

// after judges the suite, writes its result, and posts the verdict of a suite that did not pass
// when no result file is named, before the push step. A red suite leaves the run's outcome. A
// post that fails closes the run failed, with the end code of its error, see [endCodeOf], and
// with no end code when a stop or a limit cut it.
func (r *suiteRun) after(ctx, again context.Context, limit time.Time, res *session.Result, out session.Outcome) (session.Outcome, error) {
	if r == nil {
		return out, nil
	}
	ended := time.Now()
	defer func() {
		if err := suite.Clear(r.dir); err != nil {
			r.said(fmt.Sprintf(textSuiteNoClear, shownError(err)))
		}
	}()
	fault := r.fault
	if fault == nil && (res == nil || res.After == nil) {
		fault = noAfterFault()
	}
	var got suite.Outcome
	var point *runapi.Point
	// ownStatus is whether the suite's command wrote the status file "skipped".
	var ownStatus bool
	kind := kindRed
	if fault == nil {
		a := res.After
		got = suite.Judge(r.dir, r.full, suite.End{
			Succeeded: a.State == event.StateSucceeded,
			Cancelled: a.State == event.StateCancelled,
			TimedOut:  a.Reason == event.ReasonTimeout,
			ExitCode:  a.ExitCode,
		})
		// A skip holds only when HEAD is the tested commit, or has no commit. Any other
		// "skipped" is a status file that the suite's command wrote: a suite that did not
		// start, which never counts as passed.
		if got.State == suite.Skipped && !r.skipHolds(ctx) {
			got.State, ownStatus = suite.Failed, true
		}
		// A workflow with no plan type has no suite: a session that moved HEAD gets the fault, and
		// one that did not is skipped. A step that did not get as far as its command, or a stop
		// that cut it, is judged as it is with a plan.
		if r.noPlan != nil && got.Started && got.State != suite.Stopped {
			fault = r.noPlan
		}
	}
	if fault != nil {
		point, kind = &fault.point, fault.kind()
	} else {
		a := res.After
		switch {
		case ownStatus:
			point = &runapi.Point{Text: textPointOwnStatus, Action: "run_again", Fix: textFixOwnStatus}
		case got.State.Red():
			refused := suite.Refused{Local: true}
			if got.Started && got.State != suite.Stopped {
				refused = suite.ReadRefused(filepath.Join(r.run.Dir(), sink.EventsFile), a.Step)
			}
			p := suitePoint(got, refused, r.minutes)
			point = &p
		}
		if got.NotStarted() {
			kind = kindUnfixable
		}
	}
	r.keep(res, fault, got)
	// started is when the suite's command started, as the run's events have it.
	var started time.Time
	if res != nil && res.After != nil {
		started = suite.HeadTime(filepath.Join(r.run.Dir(), sink.EventsFile), res.After.Step)
	}
	r.result = r.fullSuite(fault, got, ownStatus, started, ended)
	if r.record != nil {
		r.record.full = r.result
	}
	if out.State != event.StateSucceeded {
		return out, nil
	}
	ending := r.endingFor(fault, got, point, res)
	if fault == nil && got.State == suite.Stopped {
		return r.cut(ctx, again, limit, *point, ending)
	}
	switch {
	case fault != nil:
		r.said(shownLine(point.Text))
	case got.State == suite.Skipped && r.noPlan != nil:
		r.said(textSuiteSkipped)
	case got.State == suite.Skipped:
		r.said(textSuiteHasLast)
	case got.State == suite.Passed:
		r.said(endedLine(got))
		r.said(textSuiteGreen)
	case ownStatus:
		r.said(textShownOwnStatus)
	case got.NotStarted():
		r.said(shownLine(point.Text))
	default:
		r.said(endedLine(got))
	}
	postCtx, cancelPost := pushContext(ctx, again, limit, pushTimes.limit, pushTimes.signal)
	defer cancelPost()
	fail := func(line string, err error) (session.Outcome, error) {
		r.said(line)
		failed := session.Outcome{State: event.StateFailed, ExitCode: 1}
		// A stop or a limit that ended postCtx cut the post: no call failed, so there is no
		// end code.
		if postCtx.Err() == nil {
			failed.Reason = string(endCodeOf(err))
		}
		return failed, &exitError{code: 1}
	}
	if err := r.findings.postSuite(postCtx, ending); err != nil {
		return fail(err.Error(), err)
	}
	if point == nil {
		return out, nil
	}
	posted, err := r.post(postCtx, *point, kind, maxSubmissionTries)
	if err != nil {
		return fail(fmt.Sprintf(textSuiteNoPost, shownError(err)), err)
	}
	if posted != "" {
		r.said(posted)
	}
	return out, nil
}

// fullSuite is the result of the suite for full_suite of a verdict that qory posts: fault,
// got and ownStatus are as [suiteRun.after] judged the suite, and ended is when the after
// step ended. A suite whose command started has passed or failed, a timeout too, with the
// minutes from the start of the command to ended, at most the step's limit, to one decimal,
// and the three counts when qory read the result file: Tests has each test once, failed
// or skipped or neither, so the tests that passed are the rest. A suite that did not start
// has not_run and the reason. started is the start of the command in the run's events,
// see [suite.HeadTime], the zero time for none: the minutes run from it, and with none
// from the time of the status file. A suite whose command wrote the status file is failed
// with no counts, and has the minutes only from started. It is nil for a suite that was
// skipped, and for one whose start has no time.
func (r *suiteRun) fullSuite(fault *suiteFault, got suite.Outcome, ownStatus bool, started, ended time.Time) *runapi.FullSuite {
	notRun := func(reason string) *runapi.FullSuite {
		return &runapi.FullSuite{State: runapi.SuiteNotRun, Reason: reason}
	}
	switch {
	case fault != nil:
		return notRun(fault.reason)
	case ownStatus:
		// The command ran and wrote the status file, so the file's time and the counts are
		// the suite's code's: with no start in the run's events the verdict has no
		// full_suite.
		if started.IsZero() {
			return nil
		}
		minutes := r.suiteMinutes(started, ended)
		return &runapi.FullSuite{State: runapi.SuiteFailed, Minutes: &minutes}
	case got.State == suite.Skipped:
		return nil
	case !got.Started && got.State == suite.Stopped:
		return notRun(textNotRunStopped)
	case !got.Started && got.State == suite.Timeout:
		return notRun(fmt.Sprintf(textNotRunCap, r.minutes))
	case !got.Started && got.State == suite.Failed:
		if notStartedLine(got.ExitCode) == textPointNoStartMac {
			return notRun(textNotRunMac)
		}
		return notRun(textNotRunMachine)
	case !got.Started:
		return nil
	}
	// The start in the run's events is the one that the suite's code cannot move. With
	// none there, as in a run whose events go elsewhere, or for a marker line with no
	// time, the start is the time of the status file.
	if started.IsZero() {
		started = got.Ran
	}
	if started.IsZero() {
		return nil
	}
	minutes := r.suiteMinutes(started, ended)
	full := &runapi.FullSuite{State: runapi.SuiteFailed, Minutes: &minutes}
	if got.State == suite.Passed {
		full.State = runapi.SuitePassed
	}
	if c := got.Counts; c != nil && c.Tests >= c.Failed+c.Skipped {
		passed := c.Tests - c.Failed - c.Skipped
		full.Passed, full.Failed, full.Skipped = &passed, &c.Failed, &c.Skipped
	}
	return full
}

// suiteMinutes is the minutes from start to ended, to one decimal, 0 at least and the
// limit of the step at most.
func (r *suiteRun) suiteMinutes(start, ended time.Time) float64 {
	ran := max(ended.Sub(start), 0)
	if limit := time.Duration(r.minutes) * suiteMinutes; limit > 0 {
		ran = min(ran, limit)
	}
	return math.Round(ran.Minutes()*10) / 10
}

// endingFor is [endingOf] with the tail of the suite's output, for a red suite that ran.
func (r *suiteRun) endingFor(fault *suiteFault, got suite.Outcome, point *runapi.Point, res *session.Result) suiteEnding {
	end := endingOf(fault, got, point)
	if r.findings.active() && end.State.Red() && fault == nil && res != nil && res.After != nil {
		output := suite.ReadOutput(filepath.Join(r.run.Dir(), sink.EventsFile), res.After.Step)
		end.Tail = suite.NewResult(suite.Counts{}, output).OutputTail
	}
	return end
}

// endingOf is how the suite ended, as the findings need it: a suite that did not start
// (fault) is red, and the point is the text of the point that the verdict has, nil for
// none.
func endingOf(fault *suiteFault, got suite.Outcome, point *runapi.Point) suiteEnding {
	end := suiteEnding{State: got.State}
	if fault != nil {
		end.State = suite.Failed
	}
	if point != nil {
		end.Point = point.Text
	}
	return end
}

// cutPostWait is the longest each post may take once a stop cut the suite: the verdict
// with one try and the finding of the suite. The push step follows within the time that a
// signal leaves.
const cutPostWait = 5 * time.Second

// cut ends the run after a stop cut the after step of a session that succeeded: qory posts the
// red verdict with one try, then the finding of the suite, and closes the run cancelled,
// interrupted, exit 1. Each post is limited to 5 seconds, [cutPostWait].
func (r *suiteRun) cut(ctx, again context.Context, limit time.Time, point runapi.Point, ending suiteEnding) (session.Outcome, error) {
	r.said(textSuiteCut)
	postCtx, cancelPost := pushContext(ctx, again, limit, pushTimes.limit, pushTimes.signal)
	defer cancelPost()
	verdictCtx, cancelVerdict := context.WithTimeout(postCtx, cutPostWait)
	defer cancelVerdict()
	posted, err := r.post(verdictCtx, point, kindRed, 1)
	switch {
	case err != nil:
		r.said(fmt.Sprintf(textSuiteNoPost, shownError(err)))
	case posted != "":
		r.said(posted)
	}
	findingCtx, cancelFinding := context.WithTimeout(postCtx, cutPostWait)
	defer cancelFinding()
	if err := r.findings.postSuite(findingCtx, ending); err != nil {
		r.said(err.Error())
	}
	return session.Outcome{State: event.StateCancelled, Reason: event.ReasonInterrupted, ExitCode: -1}, &exitError{code: 1}
}

// endedLine is the line of qory run for a suite that ended: "the full suite passed on 0123456789ab:
// 140 tests" or "the full suite failed on 0123456789ab: 2 of 140 tests failed".
func endedLine(got suite.Outcome) string {
	verb := map[suite.State]string{suite.Passed: "passed", suite.Failed: "failed", suite.Timeout: "timed out"}[got.State]
	line := "the full suite " + verb + onCommit(got.Commit)
	switch c := got.Counts; {
	case c == nil:
	case c.Failed > 0:
		line += fmt.Sprintf(": %d of %d tests failed", c.Failed, c.Tests)
	default:
		line += fmt.Sprintf(": %d tests", c.Tests)
	}
	return line
}

// post posts the verdict for a suite that did not pass, with at most tries requests, and returns
// the line for what it posted, "" for nothing. The rules by prior verdict are in docs/run.md.
// more are points after point, which the red hooks of a session add, see [sessionHooks.post].
func (r *suiteRun) post(ctx context.Context, point runapi.Point, kind suiteKind, tries int, more ...runapi.Point) (string, error) {
	httpClient, base, err := r.run.RunAPI()
	if err != nil {
		return "", err
	}
	client, err := runapi.New(base, httpClient)
	if err != nil {
		return "", err
	}
	agent, err := agentVerdict(ctx, client, r.runID)
	if err != nil {
		return "", err
	}
	// verdict is what qory posts over a prior verdict of the agent, and points the points it has.
	verdict, points := runapi.VerdictChangesRequested, []runapi.Point{point}
	switch {
	case agent == nil || agent.verdict == runapi.VerdictPassed:
		if kind == kindUnfixable {
			verdict = runapi.VerdictEscalate
		}
	case agent.verdict == runapi.VerdictEscalate || !verdictformat.Known(agent.verdict):
		// A kind that this qory does not know stops at a person, as escalate does. The
		// verdict format lists its kinds, and qory checks no kind of a session that judges:
		// only a control plane with a later version of the format stores such a verdict.
		verdict, points = runapi.VerdictEscalate, append(agent.points, point)
	case kind == kindRed:
		return fmt.Sprintf(textSuiteStands, agent.verdict), nil
	default:
		verdict, points = runapi.VerdictChangesRequested, append(agent.points, point)
		if kind == kindUnfixable {
			verdict = runapi.VerdictEscalate
		}
	}
	points = append(points, more...)
	if len(points) > maxVerdictPoints {
		return textSuiteNoRoom, nil
	}
	if verdict == runapi.VerdictEscalate {
		points = escalatePoints(points)
	}
	var track *runapi.Track
	if agent != nil {
		track = agent.track
	}
	if err := postVerdict(ctx, client, verdict, points, track, r.result, tries); err != nil {
		return "", err
	}
	return fmt.Sprintf(textSuitePosted, verdict), nil
}

// escalatePoints is points for an escalate verdict, which the verdict format takes with
// answer and run_again points alone: each other point of the agent, such as a go_back
// point, has the action run_again, with its text and fix and no question.
func escalatePoints(points []runapi.Point) []runapi.Point {
	out := slices.Clone(points)
	for i := range out {
		if out[i].Action != runapi.ActionAnswer {
			out[i].Action, out[i].Question = runapi.ActionRunAgain, ""
		}
	}
	return out
}

// suitePoint is the one point for a suite that did not pass. A host text that the verdict format
// refuses is left out of its first line.
func suitePoint(got suite.Outcome, refused suite.Refused, minutes int) runapi.Point {
	p := buildPoint(got, refused, minutes)
	if len(refused.Hosts) > 0 && !validPoint(p) {
		refused.Hosts = nil
		p = buildPoint(got, refused, minutes)
	}
	return p
}

func buildPoint(got suite.Outcome, refused suite.Refused, minutes int) runapi.Point {
	p := runapi.Point{Text: pointLine(got, refused, minutes), Action: "run_again"}
	if !got.NotStarted() && (!refused.Local || refused.Denied > 0) {
		p.Fix = textPointDenied
	}
	return p
}

// validPoint reports whether a verdict with p as its one point passes the verdict format.
func validPoint(p runapi.Point) bool {
	body, err := runapi.VerdictBody(runapi.VerdictChangesRequested, []runapi.Point{p}, nil, nil)
	return err == nil && verdictformat.Check(body) == nil
}

// pointLine is the first line of the point of a suite that did not pass: at most [maxPointLine]
// characters.
func pointLine(got suite.Outcome, refused suite.Refused, minutes int) string {
	switch c := got.Counts; {
	case got.State == suite.Stopped:
		return textPointStopped
	case got.NotStarted() && got.State == suite.Timeout:
		return fmt.Sprintf(textPointNoStartCap, minutes)
	case got.NotStarted():
		return notStartedLine(got.ExitCode)
	case len(refused.Hosts) > 0:
		return hostsLine(refused.Hosts)
	case got.State == suite.Timeout:
		return fmt.Sprintf(textPointTimeout, minutes)
	case got.Mismatch:
		return textPointMismatch
	case c != nil && c.Tests == 0:
		return textPointNoTests
	case c != nil && c.Failed > 0:
		return fmt.Sprintf(textPointFailed, c.Failed, c.Tests)
	}
	return fmt.Sprintf(textPointExit, got.ExitCode)
}

// shownLine is the line of qory run for the point text: the text itself, or a shorter one with the
// same cause when "qory run: " and the text would pass 100 characters.
func shownLine(text string) string {
	switch {
	case text == textPointNoStartMac:
		return textShownMac
	case text == textPointNoStartNone:
		return textShownNone
	case text == textFaultBadFile:
		return textShownBadFile
	}
	if status, ok := strings.CutPrefix(text, strings.TrimSuffix(textPointNoStartExit, "%d.")); ok {
		return textShownExit + status
	}
	return text
}

// goos is the operating system that qory runs on; a test sets it.
var goos = runtime.GOOS

// notStartedLine is the first line of the point of a suite whose command never ran, by the exit
// status of the script, or -1 for an after step that ended with none.
func notStartedLine(exit int) string {
	switch {
	case exit == suite.ExitNoState:
		return textPointNoStartFolder
	case exit == suite.ExitNoClone:
		return textPointNoStartClone
	case exit == suite.ExitNoHead:
		return textPointNoStartHead
	case exit == 127:
		return textPointNoStartShell
	case goos == "darwin":
		return textPointNoStartMac
	case exit < 0:
		return textPointNoStartNone
	}
	return fmt.Sprintf(textPointNoStartExit, exit)
}

// hostsLine is the line for the refused hosts, at most [maxPointLine] characters: the first host
// whole when it fits, with "and N more" for the others, else cut, and "..." ends a cut host.
func hostsLine(hosts []string) string {
	host, suffix, end := hosts[0], "", ""
	if more := len(hosts) - 1; more > 0 {
		suffix, end = fmt.Sprintf(" and %d more", more), "s"
	}
	build := func(h string) string { return fmt.Sprintf(textPointHosts, h+suffix, end) }
	room := max(maxPointLine-len(build("")), minHostShown)
	return build(cutHost(host, room))
}

// minHostShown is the fewest characters of a host that a line shows, "..." included.
const minHostShown = 4

// cutHost is host in at most n characters: a host that was cut ends in "...", after no "." or "-".
func cutHost(host string, n int) string {
	if len(host) <= n {
		return host
	}
	return strings.TrimRight(host[:n-3], ".-") + "..."
}

// onCommit is " on <commit>" for a suite that ran on a commit, and "" for one that never got to it.
func onCommit(commit string) string {
	if commit == "" {
		return ""
	}
	return " on " + shortCommit(commit)
}

// shortCommit is the first 12 characters of a commit id, for a line of qory run.
func shortCommit(commit string) string {
	if len(commit) > 12 {
		return commit[:12]
	}
	return commit
}

// priorVerdict is the verdict that the run wrote: its verdict, points and track.
type priorVerdict struct {
	verdict string
	points  []runapi.Point
	track   *runapi.Track
}

// agentVerdict is the newest verdict that the run wrote, nil when it wrote none. It is read
// from the artifact index and its file, since the work item's newest verdict can be an earlier
// run's. A member whose name differs from a defined one only in letter case is not read.
func agentVerdict(ctx context.Context, client *runapi.Client, runID string) (*priorVerdict, error) {
	ctx, cancel := context.WithTimeout(ctx, runAPITimeout)
	defer cancel()
	index, err := client.Artifacts(ctx)
	if err != nil {
		return nil, err
	}
	var newest *runapi.Version
	for i := range index.Artifacts {
		a := &index.Artifacts[i]
		if a.Type != verdictType || a.Name != defaultName {
			continue
		}
		for j := range a.Versions {
			v := &a.Versions[j]
			if v.Writer.Kind == "run" && v.Writer.RunID == runID && !v.Cancelled && !v.Withdrawn && (newest == nil || v.Number > newest.Number) {
				newest = v
			}
		}
	}
	if newest == nil {
		return nil, nil
	}
	if len(newest.Files) == 0 || newest.Files[0].Size > 64<<10 {
		return nil, errNoVerdictFile
	}
	var file bytes.Buffer
	if err := client.Download(ctx, newest.ID, newest.Files[0], &file); err != nil {
		return nil, err
	}
	var d struct {
		Verdict string         `json:"verdict,case:strict"`
		Points  []runapi.Point `json:"points,case:strict"`
		Track   *runapi.Track  `json:"track,case:strict"`
	}
	if err := json.Unmarshal(file.Bytes(), &d); err != nil {
		return nil, fmt.Errorf("the run's verdict is not a verdict document: %w", err)
	}
	return &priorVerdict{d.Verdict, d.Points, d.Track}, nil
}

// postVerdict posts the verdict as the run's verdict, with full, the result of the full suite,
// when it is not nil, up to tries times: a verdict sent twice is stored twice with the same
// content, so a request that got no response is sent again.
func postVerdict(ctx context.Context, client *runapi.Client, verdict string, points []runapi.Point, track *runapi.Track, full *runapi.FullSuite, tries int) error {
	body, err := runapi.SuiteVerdictBody(verdict, points, track, full)
	if err != nil {
		return err
	}
	if err := verdictformat.Check(body); err != nil {
		return err
	}
	var last error
	for try := 1; try <= tries; try++ {
		if try > 1 {
			if err := submissionWait(ctx, retryAfter(last)); err != nil {
				return err
			}
		}
		one, cancel := context.WithTimeout(ctx, runAPITimeout)
		_, last = client.PushVerdictBody(one, body)
		cancel()
		switch {
		case last == nil:
			return nil
		case ctx.Err() != nil:
			return last
		case runapi.HasCode(last, runapi.CodeRateLimited), noResponse(last):
		default:
			return last
		}
	}
	return last
}
