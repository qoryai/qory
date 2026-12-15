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
	"github.com/qoryai/qory/internal/preparation"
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

	// textSuiteNoClearIn is textSuiteNoClear for a change request folder, with its path.
	textSuiteNoClearIn = "Remove %s/.git/qory-suite from the session's folder: qory could not remove it.\n  %s"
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

// The texts of the suite of a change request folder, with the folder's entry name first,
// then the values of the working folder's text: the lines of qory run and the points of the
// verdict above and below. textPointHostsIn has the hosts first, then the name.
const (
	textSuiteHasLastIn     = "the full suite of %s did not run: the run has a suite result for the commit of its HEAD"
	textShownOwnStatusIn   = "The full suite of %s wrote its status to %s/.git/qory-suite, so qory could not trust its result."
	textPointOwnStatusIn   = "The agents' tests changed the result of the full suite of %s, so Qory can't trust it."
	textPointHostsIn       = "Allow %[2]s in the run's policy, or change the suite of %[1]s: it failed after the refusal%[3]s."
	textPointFailedIn      = "The full suite of %s failed: %d of %d tests failed."
	textPointExitIn        = "The full suite of %s failed: its command exited with status %d."
	textPointNoTestsIn     = "The full suite of %s ran 0 tests, so it proves nothing."
	textPointMismatchIn    = "The full suite of %s failed: the totals of its result file do not match its testcases."
	textPointStoppedIn     = "The full suite of %s did not finish: the run was stopped."
	textPointTimeoutIn     = "The full suite of %s did not finish: the after step reached its limit of %d minutes."
	textPointNoStartCapIn  = "The full suite of %s did not start: the after step used its %d minutes before the command."
	textPointNoStartMacIn  = "The full suite of %s needs a Linux machine, and this run's machine runs Docker on macOS."
	textPointNoStartNoneIn = "The full suite of %s did not start, because its container did not start."
	textPointNoFolderIn    = "The full suite of %s did not start: the script could not make a folder it needs."
	textPointNoCloneIn     = "The full suite of %s did not start: git could not clone its commit."
	textPointNoHeadIn      = "The full suite of %s did not start: git could not read its HEAD."
	textPointNoStartExitIn = "The full suite of %s did not start, because its container exited with status %d."
	// textPointNoStartFolderAt and textPointNoStartHeadAt are the working folder's point of
	// a step that stopped in a folder before any command ran, with the folder's name, and
	// textNotRunFolderAt and textNotRunHeadAt their reasons in full_suite.
	textPointNoStartFolderAt = "The full suite did not start: the script could not make a folder it needs in %s."
	textPointNoStartHeadAt   = "The full suite did not start: git could not read HEAD of %s."
	textNotRunFolderAt       = "The script could not make a folder it needs in %s."
	textNotRunHeadAt         = "Git could not read HEAD of %s."
	// textPointNoStartSetsid is the point of an after step with folders' suites that exited
	// 127: the script exits 127 when the image has no setsid.
	textPointNoStartSetsid   = "The full suite did not start: the image may lack sh, git or setsid (exit 127)."
	textPointNoStartSetsidIn = "The full suite of %s did not start: the image may lack sh, git or setsid (exit 127)."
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

	// textNotRunCapAll is textNotRunCap for an after step that runs the suites of change
	// request folders, whose limit is the suite's limit times the suites.
	textNotRunCapAll = "The setup took all of the after step's %d minutes."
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
	// branch is the run's work branch, nil for none: the suite of each change request folder
	// other than the working folder whose section the plan has runs after the working folder's.
	branch *preparation.WorkBranch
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
	// folders is the suite of each change request folder whose section the plan has, in the
	// order of the branch, and last the run's suite record before the session, nil for none.
	folders []*folderRun
	last    *suiteRecord
	// extra are the points of the folders' suites that [suiteRun.post] adds after the others,
	// as many as the verdict has room for.
	extra []runapi.Point
	// judged is whether [suiteRun.judgeFolders] judged the step, and dotHead the working
	// folder's marker commit it read; outputs is each suite's output, see [suiteRun.output].
	judged  bool
	dotHead string
	outputs map[string][]byte
	// at is the name of the first folder with no marker line, when the working folder has
	// one: the script stopped in that folder before any command, see [suiteText.at].
	at string
	// starts is where each suite's command started, see [suite.ReadStarts], read once.
	starts []suite.Start
}

// runningNames is the names of [suiteRun.running], in order.
func (r *suiteRun) runningNames() []string {
	var names []string
	for _, f := range r.running() {
		names = append(names, f.name)
	}
	return names
}

// stepEvents is the file that the after step's lines and starts are read from: events.jsonl,
// which the run's gateway writes in the run's folder when it runs in this process, else
// session.jsonl, the session's own record, for a run whose gateway records its events
// elsewhere. The proxy's refusals are only in events.jsonl.
func (r *suiteRun) stepEvents() string {
	events := filepath.Join(r.run.Dir(), sink.EventsFile)
	if _, err := os.Lstat(events); err == nil {
		return events
	}
	return filepath.Join(r.run.Dir(), sink.SessionFile)
}

// startsOf is where the command of each suite of the after step number step started: the
// working folder's, then each of [suiteRun.running].
func (r *suiteRun) startsOf(step int) []suite.Start {
	if r.starts == nil {
		r.starts = suite.ReadStarts(r.stepEvents(), step, r.runningNames())
	}
	return r.starts
}

// refusedIn is the hosts that the proxy refused while the command of suite k ran, 0 for the
// working folder's and i+1 for the folder i of [suiteRun.running]: from its start to the
// next suite's start, or to the step's end. all is the step's refusals: with no folder's
// suite, or with no events of the step here, they are the suite's. A suite with no start in
// the events has none that qory can tell.
func (r *suiteRun) refusedIn(k, step int, all suite.Refused) suite.Refused {
	if len(r.running()) == 0 || !all.Local {
		return all
	}
	starts := r.startsOf(step)
	if starts[k] == (suite.Start{}) {
		return suite.Refused{Local: true}
	}
	to := uint64(math.MaxUint64)
	for _, next := range starts[k+1:] {
		if next.Seq > starts[k].Seq {
			to = next.Seq
			break
		}
	}
	return suite.ReadRefusedBetween(filepath.Join(r.run.Dir(), sink.EventsFile), step, starts[k].Seq, to)
}

// folderRun is the full suite of one change request folder other than the working folder,
// which the after step runs after the working folder's, see [suite.Folder].
type folderRun struct {
	// name is the entry's name, and dir the folder relative to the working folder.
	name, dir string
	full      suite.Full
	// tested is the commit that the run has the folder's suite result for, see [testedCommit].
	tested string
	// fault is why the folder's suite does not run, nil when the after step runs it.
	fault *suiteFault
	// got is how the suite ended and head the commit of its marker line, see [suiteRun.after].
	got  suite.Outcome
	head string
	// point is the text of the point of a red suite, "" for none, and shown whether the verdict
	// has the point: not when the working folder's point has its cause, see [cutShort].
	point string
	shown bool
	// record is the folder's suite of this session, as [suiteRun.record] is the working
	// folder's, and faulted whether it is that of a fault.
	record  *suiteRecord
	faulted bool
}

// running is the folders whose suites the after step runs.
func (r *suiteRun) running() []*folderRun {
	var out []*folderRun
	for _, f := range r.folders {
		if f.fault == nil {
			out = append(out, f)
		}
	}
	return out
}

// openSuites sets the after step of the full suite on the session's spec and returns the run that
// judges it; nil when the session runs none. A cause that stops the step is kept as the run's fault.
func openSuites(ctx context.Context, s suiteSetup) *suiteRun {
	if !s.walled || s.readOnly || !s.fullSuite {
		return nil
	}
	r := &suiteRun{run: s.run, runID: s.runID, said: s.said, dir: s.spec.Dir, minutes: suite.LimitMinutes(s.extensions), session: s.session, findings: s.findings, last: s.last}
	var text string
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
		text, err = launchPlan(planCtx, s.run, s.plan, s.written)
		cancelPlan()
		if err == nil {
			r.full, err = suite.FullRow(text)
		}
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
	if r.noPlan == nil {
		r.folders = folderSuites(s, text)
	}
	var folders []suite.Folder
	for _, f := range r.running() {
		start := headCommit(ctx, filepath.Join(s.spec.Dir, filepath.FromSlash(f.dir)))
		folders = append(folders, suite.Folder{Dir: f.dir, Name: f.name, Full: f.full, Start: start, Tested: f.tested})
	}
	after, err := suite.Command(start, tested, r.full, s.readsFault, folders...)
	if err != nil {
		r.fault = faultOf(err, s.plan, s.written)
		s.said(r.fault.line())
		return r
	}
	// The suites run one after the other, so the step's limit is the suite's limit for each.
	r.minutes *= 1 + len(folders)
	s.spec.After, s.spec.AfterTimeout = after, afterLimit(r.minutes)
	r.tested = tested
	return r
}

// folderSuites is the suite of each change request folder of s.branch other than the working
// folder whose section text, the plan, has, see [suite.FullRowIn]. A folder with no section
// has no suite. A section that qory cannot run, and a folder with no .git folder, is the
// folder's fault: its suite does not run and is red.
func folderSuites(s suiteSetup, text string) []*folderRun {
	if s.branch == nil {
		return nil
	}
	var out []*folderRun
	for _, repo := range s.branch.Repositories {
		if !repo.Listed || repo.Dir == "." {
			continue
		}
		full, err := suite.FullRowIn(text, repo.Name)
		if errors.Is(err, suite.ErrNoSection) {
			continue
		}
		f := &folderRun{name: repo.Name, dir: repo.Dir, full: full, tested: testedCommit(s.last.folder(repo.Name))}
		if err == nil {
			err = suite.CheckFull(full)
		}
		switch {
		case err != nil:
			f.fault = faultIn(err, s.plan, s.written, repo.Name)
		case !gitFolder(filepath.Join(s.spec.Dir, filepath.FromSlash(repo.Dir))):
			f.fault = noGitFolderFault(repo.Name)
		}
		out = append(out, f)
	}
	return out
}

// gitFolder reports whether dir has a .git folder.
func gitFolder(dir string) bool {
	info, err := os.Lstat(filepath.Join(dir, ".git"))
	return err == nil && info.IsDir()
}

// testedCommit is the commit that the run has a suite result for: the commit of the marker
// line of last, never the commit of its status file, which the suite's code can write. It
// is "" for no record, a record with no suite result file, a record with no marker, and a
// record whose suite passed in a step that did not succeed, see [suiteRecord.doubt].
func testedCommit(last *suiteRecord) string {
	if last == nil || last.path == "" || last.doubt {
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
	text, err := launchPlan(ctx, run, plan, written)
	if err != nil {
		return suite.Full{}, err
	}
	return suite.FullRow(text)
}

// launchPlan is the text of the version of [launchFull]. An error is [errNoPlan] or
// [errPlanNotApproved].
func launchPlan(ctx context.Context, run openedRun, plan string, written bool) (string, error) {
	httpClient, base, err := run.RunAPI()
	if err != nil {
		return "", fmt.Errorf("%w: %s", errNoPlan, shownError(err))
	}
	client, err := runapi.New(base, httpClient)
	if err != nil {
		return "", fmt.Errorf("%w: %s", errNoPlan, shownError(err))
	}
	return readPlan(ctx, client, plan, written)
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
	// point is the text of the point of a red suite, "" for none: the findings of a later
	// session that skips the suite read it.
	point string
	// doubt is a suite that reads passed in an after step that did not succeed: a suite's
	// code wrote its files, so its commit is no tested commit, see [suite.JudgeSuites].
	doubt bool
	// folders is the record of each change request folder whose section the plan has, by
	// its name, nil when the session ran no suite of a folder yet; see [suiteRun.kept].
	folders map[string]*suiteRecord
}

// folder is the record of the folder name, nil for none and for a nil r.
func (r *suiteRecord) folder(name string) *suiteRecord {
	if r == nil {
		return nil
	}
	return r.folders[name]
}

// sectioned reports whether the plan has the section of the folder name: whether r has a
// record of it, which may be nil.
func (r *suiteRecord) sectioned(name string) bool {
	if r == nil {
		return false
	}
	_, ok := r.folders[name]
	return ok
}

// kept returns the record that the loop keeps after the session: this session's, or before
// when the session ran no suite or HEAD is the commit of before, since that suite still
// describes HEAD. A nil r returns before. A session with no suite because of a fault,
// which has no after step to show whether HEAD moved, keeps before as well when HEAD of
// the session's folder is still the commit that before has a marker for: the fault does
// not replace a suite that describes HEAD. With folders' suites, the record has the record
// of each folder, kept by the same rule from the one of before.
func (r *suiteRun) kept(ctx context.Context, before *suiteRecord) *suiteRecord {
	if r == nil {
		return before
	}
	dot := keptOf(ctx, r.dir, r.record, r.faulted, before)
	if len(r.folders) == 0 {
		return dot
	}
	out := &suiteRecord{}
	if dot != nil {
		c := *dot
		out = &c
	}
	out.folders = map[string]*suiteRecord{}
	for _, f := range r.folders {
		out.folders[f.name] = keptOf(ctx, filepath.Join(r.dir, filepath.FromSlash(f.dir)), f.record, f.faulted, before.folder(f.name))
	}
	return out
}

// keptOf is [suiteRun.kept] for one suite: record is the session's, nil for none, faulted
// whether it is that of a fault, before the record before the session, and dir the suite's
// folder.
func keptOf(ctx context.Context, dir string, record *suiteRecord, faulted bool, before *suiteRecord) *suiteRecord {
	if record == nil {
		return before
	}
	if faulted && before != nil && before.head != "" && headCommit(ctx, dir) == before.head {
		return before
	}
	return record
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
// with no path and prints the line. Then it does the same for each folder's suite, whose
// file is suite-<session>-<name>.json.
func (r *suiteRun) keep(res *session.Result, fault *suiteFault, got suite.Outcome) {
	switch {
	case fault != nil:
		r.record, r.faulted = &suiteRecord{outcome: suite.Outcome{State: suite.Failed}}, true
	case got.State != suite.Skipped:
		head := r.dotHead
		if !r.judged {
			head = suite.ReadHead(r.stepEvents(), res.After.Step)
		}
		r.record = r.recordOf(res, got, head, fmt.Sprintf("suite-%d.json", r.session), ".")
	}
	for _, f := range r.folders {
		switch {
		case f.fault != nil:
			f.record, f.faulted = &suiteRecord{outcome: suite.Outcome{State: suite.Failed}}, true
		case f.got.State != "" && f.got.State != suite.Skipped:
			f.record = r.recordOf(res, f.got, f.head, fmt.Sprintf("suite-%d-%s.json", r.session, f.name), f.name)
		}
	}
}

// recordOf is the record of a suite that ended as got with the marker commit head, and
// writes its suite result file named file, with the output of the suite name ("." for the
// working folder's), see [suiteRun.output].
func (r *suiteRun) recordOf(res *session.Result, got suite.Outcome, head, file, name string) *suiteRecord {
	record := &suiteRecord{outcome: got, head: head, doubt: got.State == suite.Passed && res.After.State != event.StateSucceeded}
	var counts suite.Counts
	if got.Counts != nil {
		counts = *got.Counts
	}
	dir := filepath.Join(r.run.Dir(), reviewDir)
	path := filepath.Join(dir, file)
	err := os.MkdirAll(dir, 0o700)
	if err == nil {
		err = suite.WriteResult(path, suite.NewResult(counts, r.output(res, name)))
	}
	if err != nil {
		r.said(fmt.Sprintf(textSuiteNoFile, shownError(err)))
		return record
	}
	record.path = path
	return record
}

// output is the output of the suite name ("." for the working folder's) in the after step:
// all of it with no folder's suite, else the suite's part, see [suite.ReadOutputs].
func (r *suiteRun) output(res *session.Result, name string) []byte {
	events := r.stepEvents()
	running := r.running()
	if len(running) == 0 {
		return suite.ReadOutput(events, res.After.Step)
	}
	if r.outputs == nil {
		names := make([]string, len(running))
		for i, f := range running {
			names[i] = f.name
		}
		r.outputs = suite.ReadOutputs(events, res.After.Step, names)
	}
	return r.outputs[name]
}

// judgeFolders judges the suites of a step that runs folders' suites, see [suite.JudgeSuites],
// and sets each folder's outcome and marker commit: it returns the working folder's outcome.
// A suite whose command did not start has no marker commit, as with no folder.
func (r *suiteRun) judgeFolders(end suite.End, step int) suite.Outcome {
	running := r.running()
	names := make([]string, len(running))
	suites := []suite.Suite{{Dir: ".", Full: r.full}}
	for i, f := range running {
		names[i] = f.name
		suites = append(suites, suite.Suite{Dir: f.dir, Full: f.full})
	}
	heads := suite.ReadHeads(r.stepEvents(), step, names)
	outs := suite.JudgeSuites(r.dir, suites, heads, end)
	marker := func(o suite.Outcome, h suite.Head) string {
		if o.Started || o.Owned {
			return h.Commit
		}
		return ""
	}
	for i, f := range running {
		f.got, f.head = outs[i+1], marker(outs[i+1], heads[i+1])
		if r.at == "" && heads[0] != (suite.Head{}) && heads[i+1] == (suite.Head{}) {
			r.at = f.name
		}
	}
	r.judged, r.dotHead = true, marker(outs[0], heads[0])
	return outs[0]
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
		for _, f := range r.running() {
			if err := suite.ClearIn(r.dir, f.dir); err != nil {
				r.said(fmt.Sprintf(textSuiteNoClearIn, f.dir, shownError(err)))
			}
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
	// refused is the hosts that the proxy refused while the step ran, read once.
	var refused *suite.Refused
	refusedOf := func() suite.Refused {
		if refused == nil {
			hosts := suite.ReadRefused(filepath.Join(r.run.Dir(), sink.EventsFile), res.After.Step)
			refused = &hosts
		}
		return *refused
	}
	if fault == nil {
		a := res.After
		end := suite.End{
			Succeeded: a.State == event.StateSucceeded,
			Cancelled: a.State == event.StateCancelled,
			TimedOut:  a.Reason == event.ReasonTimeout,
			ExitCode:  a.ExitCode,
		}
		if len(r.running()) > 0 {
			// The marker lines decide which suite was skipped, see [suite.JudgeSuites].
			got = r.judgeFolders(end, a.Step)
			ownStatus = got.Owned
		} else {
			got = suite.Judge(r.dir, r.full, end)
			// A skip holds only when HEAD is the tested commit, or has no commit. Any other
			// "skipped" is a status file that the suite's command wrote: a suite that did not
			// start, which never counts as passed.
			if got.State == suite.Skipped && !r.skipHolds(ctx) {
				got.State, ownStatus = suite.Failed, true
			}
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
		switch {
		case ownStatus:
			point = &runapi.Point{Text: textPointOwnStatus, Action: "run_again", Fix: textFixOwnStatus}
		case got.State.Red():
			hosts := suite.Refused{Local: true}
			if got.Started && got.State != suite.Stopped {
				hosts = r.refusedIn(0, res.After.Step, refusedOf())
			}
			p := suitePointIn(got, hosts, r.minutes, suiteText{folders: len(r.running()) > 0, at: r.at})
			point = &p
		}
		if got.NotStarted() {
			kind = kindUnfixable
		}
	}
	// points are the points of the verdict: the working folder's, then each folder's that
	// does not repeat the cause of the working folder's, and kind the kind of the worst.
	var points []runapi.Point
	if point != nil {
		points = append(points, *point)
	}
	for _, f := range r.folders {
		p, k := r.folderPoint(f, func() suite.Refused {
			return r.refusedIn(slices.Index(r.running(), f)+1, res.After.Step, refusedOf())
		})
		if p == nil {
			continue
		}
		f.point = p.Text
		if point != nil && f.fault == nil && cutShort(f.got) && (fault != nil || cutShort(got)) {
			continue
		}
		f.shown = true
		if len(points) == 0 || k > kind {
			kind = k
		}
		points = append(points, *p)
	}
	r.keep(res, fault, got)
	// started is when the suite's command started, as the run's events have it, and
	// dotEnded when it ended: with folders' suites, when the next suite's command started.
	var started time.Time
	dotEnded := ended
	if res != nil && res.After != nil {
		started = suite.HeadTime(r.stepEvents(), res.After.Step)
		if fault == nil && len(r.running()) > 0 {
			starts := r.startsOf(res.After.Step)
			if !starts[0].Time.IsZero() {
				started = starts[0].Time
			}
			for _, next := range starts[1:] {
				if next.Time.After(started) {
					dotEnded = next.Time
					break
				}
			}
		}
	}
	r.result = r.fullSuite(fault, got, ownStatus, started, dotEnded)
	if r.record != nil {
		r.record.full = r.result
		if point != nil {
			r.record.point = point.Text
		}
	}
	for _, f := range r.folders {
		if f.record != nil {
			f.record.point = f.point
		}
	}
	// A verdict for a folder's suite in a session that skipped the working folder's has the
	// working folder's result of the commit it skipped.
	if fault == nil && got.State == suite.Skipped && len(points) > 0 && r.last != nil {
		r.result = r.last.full
	}
	if out.State != event.StateSucceeded {
		return out, nil
	}
	ending := r.endingAll(fault, got, point, res)
	if fault == nil && (got.State == suite.Stopped || slices.ContainsFunc(r.running(), func(f *folderRun) bool { return f.got.State == suite.Stopped })) {
		return r.cut(ctx, again, limit, points, ending)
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
		if len(points) == 0 {
			r.said(textSuiteGreen)
		}
	case ownStatus:
		r.said(textShownOwnStatus)
	case got.NotStarted():
		r.said(shownLine(point.Text))
	default:
		r.said(endedLine(got))
	}
	for _, f := range r.folders {
		r.saidFolder(f, fault == nil)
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
	if len(points) == 0 {
		return out, nil
	}
	r.extra = points[1:]
	posted, err := r.post(postCtx, points[0], kind, maxSubmissionTries)
	if err != nil {
		return fail(fmt.Sprintf(textSuiteNoPost, shownError(err)), err)
	}
	if posted != "" {
		r.said(posted)
	}
	return out, nil
}

// cutShort reports whether o is a suite that did not get to its command, or that a stop cut:
// the working folder's point has the same cause.
func cutShort(o suite.Outcome) bool { return o.NotStarted() || o.State == suite.Stopped }

// folderPoint is the point of the suite of folder f and its kind, nil when the suite is not
// red: the point of its fault, or the point that the working folder's suite would have, see
// [suitePointIn], with the folder's texts. refused is the hosts that the proxy
// refused while the folder's command ran, see [suiteRun.refusedIn].
func (r *suiteRun) folderPoint(f *folderRun, refused func() suite.Refused) (*runapi.Point, suiteKind) {
	var p runapi.Point
	kind := kindRed
	switch {
	case f.fault != nil:
		return &f.fault.point, f.fault.kind()
	case f.got.Owned:
		p = runapi.Point{Text: fmt.Sprintf(textPointOwnStatusIn, f.name), Action: "run_again", Fix: textFixOwnStatus}
	case f.got.State.Red():
		hosts := suite.Refused{Local: true}
		if f.got.Started && f.got.State != suite.Stopped {
			hosts = refused()
		}
		p = suitePointIn(f.got, hosts, r.minutes, suiteText{name: f.name, folders: true})
	default:
		return nil, kind
	}
	if f.got.NotStarted() {
		kind = kindUnfixable
	}
	return &p, kind
}

// saidFolder prints the line of qory run for the suite of folder f, as [suiteRun.after] does
// for the working folder's; ran is whether the after step ran.
func (r *suiteRun) saidFolder(f *folderRun, ran bool) {
	switch {
	case f.fault != nil:
		r.said(shownLine(f.fault.point.Text))
	case !ran || f.got.State == "":
	case f.got.State == suite.Skipped:
		r.said(fmt.Sprintf(textSuiteHasLastIn, f.name))
	case f.got.Owned:
		r.said(fmt.Sprintf(textShownOwnStatusIn, f.name, f.dir))
	case f.got.NotStarted():
		if f.shown {
			r.said(f.point)
		}
	default:
		r.said(endedLineIn(f.got, f.name))
	}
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
		if len(r.running()) > 0 {
			return notRun(fmt.Sprintf(textNotRunCapAll, r.minutes))
		}
		return notRun(fmt.Sprintf(textNotRunCap, r.minutes))
	case !got.Started && got.State == suite.Failed && r.at != "" && got.ExitCode == suite.ExitNoState:
		return notRun(fmt.Sprintf(textNotRunFolderAt, r.at))
	case !got.Started && got.State == suite.Failed && r.at != "" && got.ExitCode == suite.ExitNoHead:
		return notRun(fmt.Sprintf(textNotRunHeadAt, r.at))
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
		end.Tail = suite.NewResult(suite.Counts{}, r.output(res, ".")).OutputTail
	}
	return end
}

// endingAll is how the suites of the session ended, as the findings need it: [suiteRun.endingFor]
// with no folder's suite. With folders' suites it is the one ending of them all, since the
// findings have one finding of the suite for each target and stage: red when a suite is red,
// with the point and the tail of the first red one, the working folder's first, and the points
// of every red one as the problem, so the finding names each red folder; passed when a suite
// passed and none is red; else skipped. A suite that the step skipped counts as its record of
// before, which describes its HEAD.
func (r *suiteRun) endingAll(fault *suiteFault, got suite.Outcome, point *runapi.Point, res *session.Result) suiteEnding {
	dot := r.endingFor(fault, got, point, res)
	if len(r.folders) == 0 {
		return dot
	}
	// before is the ending of a suite that the step skipped, from its record of before.
	before := func(prev *suiteRecord) (suiteEnding, bool) {
		if prev == nil || !prev.outcome.State.Red() {
			return suiteEnding{}, false
		}
		return suiteEnding{State: prev.outcome.State, Point: prev.point}, true
	}
	var parts []suiteEnding
	if dot.State == suite.Skipped {
		if e, ok := before(r.last); ok {
			dot = e
		}
	}
	parts = append(parts, dot)
	for _, f := range r.folders {
		e := suiteEnding{State: f.got.State, Point: f.point}
		switch {
		case f.fault != nil:
			e.State = suite.Failed
		case f.got.State == "" || f.got.State == suite.Skipped:
			var ok bool
			if e, ok = before(r.last.folder(f.name)); !ok {
				continue
			}
		case e.State.Red() && r.findings.active() && f.got.Started:
			e.Tail = suite.NewResult(suite.Counts{}, r.output(res, f.name)).OutputTail
		}
		parts = append(parts, e)
	}
	var red []suiteEnding
	passed := false
	for _, e := range parts {
		switch {
		case e.State.Red():
			red = append(red, e)
		case e.State == suite.Passed:
			passed = true
		}
	}
	switch {
	case len(red) > 0:
		end := red[0]
		var problems []string
		for _, e := range red {
			if e.Point != "" {
				problems = append(problems, e.Point)
			}
		}
		end.Problem = strings.Join(problems, " ")
		return end
	case passed:
		return suiteEnding{State: suite.Passed}
	}
	return suiteEnding{State: suite.Skipped}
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
// red verdict of points with one try, then the finding of the suite, and closes the run
// cancelled, interrupted, exit 1. Each post is limited to 5 seconds, [cutPostWait].
func (r *suiteRun) cut(ctx, again context.Context, limit time.Time, points []runapi.Point, ending suiteEnding) (session.Outcome, error) {
	r.said(textSuiteCut)
	postCtx, cancelPost := pushContext(ctx, again, limit, pushTimes.limit, pushTimes.signal)
	defer cancelPost()
	verdictCtx, cancelVerdict := context.WithTimeout(postCtx, cutPostWait)
	defer cancelVerdict()
	r.extra = points[1:]
	posted, err := r.post(verdictCtx, points[0], kindRed, 1)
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
func endedLine(got suite.Outcome) string { return endedLineIn(got, "") }

// endedLineIn is [endedLine] for the suite of the change request folder name, "" for the
// working folder's: "the full suite of <name> failed on ...".
func endedLineIn(got suite.Outcome, name string) string {
	verb := map[suite.State]string{suite.Passed: "passed", suite.Failed: "failed", suite.Timeout: "timed out"}[got.State]
	line := "the full suite "
	if name != "" {
		line += "of " + name + " "
	}
	line += verb + onCommit(got.Commit)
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
	// The folders' points take the room that is left.
	points = append(points, r.extra[:min(len(r.extra), maxVerdictPoints-len(points))]...)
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

// suiteText is whose texts a point or a line of the full suite has.
type suiteText struct {
	// name is the entry name of the change request folder whose suite it is, "" for the
	// working folder's suite.
	name string
	// folders is whether the after step ran the suites of change request folders.
	folders bool
	// at, for the working folder's suite, is the name of the first folder with no marker
	// line: the script stopped there before any command ran, "" when it did not.
	at string
}

// suitePoint is the one point for a suite that did not pass. A host text that the verdict format
// refuses is left out of its first line.
func suitePoint(got suite.Outcome, refused suite.Refused, minutes int) runapi.Point {
	return suitePointIn(got, refused, minutes, suiteText{})
}

// suitePointIn is [suitePoint] with the texts of w.
func suitePointIn(got suite.Outcome, refused suite.Refused, minutes int, w suiteText) runapi.Point {
	p := buildPoint(got, refused, minutes, w)
	if len(refused.Hosts) > 0 && !validPoint(p) {
		refused.Hosts = nil
		p = buildPoint(got, refused, minutes, w)
	}
	return p
}

// buildPoint is the point of [suitePointIn]. Its fix points to refused connections when the
// step had one, or when the run's events are not here, as in a run from Qory Apiary, whose
// gateway keeps the proxy's refusals, and the exit status is not 126 or 127, a command that
// could not run or was not found.
func buildPoint(got suite.Outcome, refused suite.Refused, minutes int, w suiteText) runapi.Point {
	p := runapi.Point{Text: pointLine(got, refused, minutes, w), Action: "run_again"}
	if !got.NotStarted() && (refused.Denied > 0 || (!refused.Local && got.ExitCode != 126 && got.ExitCode != 127)) {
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
func pointLine(got suite.Outcome, refused suite.Refused, minutes int, w suiteText) string {
	n := w.name
	switch c := got.Counts; {
	case got.State == suite.Stopped:
		return textFor(n, textPointStopped, textPointStoppedIn)
	case got.NotStarted() && got.State == suite.Timeout:
		return textFor(n, textPointNoStartCap, textPointNoStartCapIn, minutes)
	case got.NotStarted():
		return notStartedLineIn(got.ExitCode, w)
	case len(refused.Hosts) > 0:
		return hostsLineIn(refused.Hosts, n)
	case got.State == suite.Timeout:
		return textFor(n, textPointTimeout, textPointTimeoutIn, minutes)
	case got.Mismatch:
		return textFor(n, textPointMismatch, textPointMismatchIn)
	case c != nil && c.Tests == 0:
		return textFor(n, textPointNoTests, textPointNoTestsIn)
	case c != nil && c.Failed > 0:
		return textFor(n, textPointFailed, textPointFailedIn, c.Failed, c.Tests)
	}
	return textFor(n, textPointExit, textPointExitIn, got.ExitCode)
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
func notStartedLine(exit int) string { return notStartedLineIn(exit, suiteText{}) }

// notStartedLineIn is [notStartedLine] with the texts of w.
func notStartedLineIn(exit int, w suiteText) string {
	n := w.name
	switch {
	case exit == suite.ExitNoState && n == "" && w.at != "":
		return fmt.Sprintf(textPointNoStartFolderAt, w.at)
	case exit == suite.ExitNoHead && n == "" && w.at != "":
		return fmt.Sprintf(textPointNoStartHeadAt, w.at)
	case exit == suite.ExitNoState:
		return textFor(n, textPointNoStartFolder, textPointNoFolderIn)
	case exit == suite.ExitNoClone:
		return textFor(n, textPointNoStartClone, textPointNoCloneIn)
	case exit == suite.ExitNoHead:
		return textFor(n, textPointNoStartHead, textPointNoHeadIn)
	case exit == 127 && w.folders:
		return textFor(n, textPointNoStartSetsid, textPointNoStartSetsidIn)
	case exit == 127:
		return textPointNoStartShell
	case goos == "darwin":
		return textFor(n, textPointNoStartMac, textPointNoStartMacIn)
	case exit < 0:
		return textFor(n, textPointNoStartNone, textPointNoStartNoneIn)
	}
	return textFor(n, textPointNoStartExit, textPointNoStartExitIn, exit)
}

// hostsLine is the line for the refused hosts, at most [maxPointLine] characters: the first host
// whole when it fits, with "and N more" for the others, else cut, and "..." ends a cut host.
func hostsLine(hosts []string) string { return hostsLineIn(hosts, "") }

// hostsLineIn is [hostsLine] for the suite of the change request folder name, "" for the
// working folder's: its line has at most [maxPointLine] characters besides the name.
func hostsLineIn(hosts []string, name string) string {
	host, suffix, end := hosts[0], "", ""
	if more := len(hosts) - 1; more > 0 {
		suffix, end = fmt.Sprintf(" and %d more", more), "s"
	}
	build := func(h string) string { return textFor(name, textPointHosts, textPointHostsIn, h+suffix, end) }
	// The folder's name takes no room from the host: the line is longer by the name.
	room := max(maxPointLine+len(name)-len(build("")), minHostShown)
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
