package cmd

import (
	"bytes"
	"cmp"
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

	"github.com/qoryai/forager/accesskey"
	"github.com/qoryai/forager/event"
	"github.com/qoryai/forager/session"
	"github.com/qoryai/forager/sink"

	"github.com/qoryai/qory/internal/config"
	"github.com/qoryai/qory/internal/hookrun"
	"github.com/qoryai/qory/internal/hostrun"
	"github.com/qoryai/qory/internal/integration"
	"github.com/qoryai/qory/internal/preparation"
	"github.com/qoryai/qory/internal/runapi"
	"github.com/qoryai/qory/internal/stack"
	"github.com/qoryai/qory/internal/suite"
	"github.com/qoryai/qory/internal/verdictformat"
)

// The lines of qory run about the full suite. A line with an instruction starts with the fix,
// and has at most 100 characters in its first line.
const (
	textSuiteHasLast = "the full suite did not run: the run has a suite result for the commit of HEAD"
	textSuiteNoNew   = "the full suite did not run: HEAD has no new commit"
	textSuiteGreen   = "the full suite passed, so qory posts no verdict"
	textSuiteCut     = "qory run was stopped while the full suite ran, so the run closes cancelled"
	textSuiteStands  = "the verdict %s of the agent stands over the red full suite"
	textSuitePosted  = "posted the verdict %s for the full suite"
	textSuiteNoRoom  = "the verdict of the agent has 20 points already, so qory adds none for the full suite"
	textSuiteNoPost  = "qory could not post the suite's verdict.\n  %s"
	textSuiteNoClear = "Remove .git/qory-suite from the session's folder: qory could not remove it.\n  %s"
	textSuiteNoFile  = "qory could not write the suite result file of the review.\n  %s"

	// textSuiteNoClearIn is textSuiteNoClear for a change request folder, with its path.
	textSuiteNoClearIn = "Remove %s/.git/qory-suite from the session's folder: qory could not remove it.\n  %s"

	// textSuiteMergeRed and textSuiteMergeGreen replace the line of the suites of a session
	// that made no commit on qory's merge commit, with the name of the base branch.
	textSuiteMergeRed   = "The checks ran on the merge of %s, because the session made no commit: some failed."
	textSuiteMergeGreen = "The checks ran on the merge of %s, because the session made no commit: all passed."
)

// The lines of the point of the verdict that a red suite sets. Each is one sentence on one line
// of at most 100 characters in its first line.
const (
	textPointHosts   = "Allow %s in the run's policy, or change the suite: it failed after the refusal%s."
	textPointDenied  = "Refused connections: the run's Connections tab, Denied."
	textPointExit    = "The full suite failed: its command exited with status %d."
	textPointStopped = "The full suite did not finish: the run was stopped."
	textPointTimeout = "The full suite did not finish: the after step reached its limit of %s."
	maxPointLine     = 100
)

// The texts of the suite of a change request folder, with the folder's entry name first,
// then the values of the working folder's text: the lines of qory run and the points of the
// verdict above and below. textPointHostsIn has the hosts first, then the name.
const (
	textSuiteHasLastIn     = "the full suite of %s did not run: the run has a suite result for the commit of its HEAD"
	textSuiteNoNewIn       = "the full suite of %s did not run: its HEAD has no new commit"
	textShownOwnStatusIn   = "The full suite of %s wrote its status to %s/.git/qory-suite, so qory could not trust its result."
	textPointOwnStatusIn   = "The agents' tests changed the result of the full suite of %s, so Qory can't trust it."
	textPointHostsIn       = "Allow %[2]s in the run's policy, or change the suite of %[1]s: it failed after the refusal%[3]s."
	textPointExitIn        = "The full suite of %s failed: its command exited with status %d."
	textPointStoppedIn     = "The full suite of %s did not finish: the run was stopped."
	textPointTimeoutIn     = "The full suite of %s did not finish: the after step reached its limit of %s."
	textPointNoStartCapIn  = "The full suite of %s did not start: the after step used its %s before the command."
	textPointNoStartMacIn  = "The full suite of %s needs a Linux machine, and this run's machine runs Docker on macOS."
	textPointNoStartNoneIn = "The full suite of %s did not start, because its container did not start."
	textPointNoFolderIn    = "The full suite of %s did not start: the script could not make a folder it needs."
	textPointNoCloneIn     = "The full suite of %s did not start: git could not clone its commit."
	textPointNoHeadIn      = "The full suite of %s did not start: git could not read its HEAD."
	textPointNoStartExitIn = "The full suite of %s did not start, because its container exited with status %d."
	// textPointNoStartFolderAt and textPointNoStartHeadAt are the working folder's point of
	// a step that stopped in a folder before any command ran, with the folder's name.
	textPointNoStartFolderAt = "The full suite did not start: the script could not make a folder it needs in %s."
	textPointNoStartHeadAt   = "The full suite did not start: git could not read HEAD of %s."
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
	textPointNoStartCap    = "The full suite did not start: the after step used its %s before the command."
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

// suiteWords are the texts of the full suite that a member's session has in other words than a
// machine's. The second of a pair is for a change request folder, with its name first.
type suiteWords struct {
	// timeout is the point of a suite over its limit of %s, see [hostrun.LimitText].
	timeout, timeoutIn string
	// green is the line after passed suites, "" for none.
	green string
	// fix is [suiteEnding.Fix].
	fix string
}

// machineWords are the texts of a session on a machine.
var machineWords = suiteWords{timeout: textPointTimeout, timeoutIn: textPointTimeoutIn, green: textSuiteGreen}

// orMachine is w, or [machineWords] for nil.
func (w *suiteWords) orMachine() *suiteWords { return cmp.Or(w, &machineWords) }

// suiteMinutes is the time the suite's cap counts in: the cap is limit minutes.
//
// A test shortens it.
var suiteMinutes = time.Minute

// maxVerdictPoints is the most points a verdict has, 20, as the verdict format allows.
const maxVerdictPoints = 20

// errNoVerdictFile is the error of a version of the verdict of the run that has no file.
var errNoVerdictFile = errors.New("the run's verdict has no file")

// suiteSetup is what [openSuites] needs from a run that has its session about to join, and
// what [memberSuites] needs of a member's.
type suiteSetup struct {
	run    runCalls
	spec   *runSpec
	runID  string
	walled bool
	// readOnly is whether the run only reads the checkout, so no commit comes of it.
	readOnly bool
	// fullSuite is full_suite of the run documents' type_settings: whether the session runs
	// the full suite.
	fullSuite bool
	// commands are the commands of the checkout's qory.yaml, and folderCommands those of each
	// change request folder's file, by the entry's name: the suite runs each test command.
	commands       config.Commands
	folderCommands map[string]config.Commands
	// fetch is the composed modules' fetch commands, which the working folder's suite runs
	// between its install and test commands; nil for none.
	fetch []string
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
	// judges is whether the session's workflow judges the work, see [workflowJudges].
	judges bool
	// readsFault is whether qory reads the session's fault file once it ends: the after step
	// then runs no suite command when the workspace has the file.
	readsFault bool
	// branch is the run's work branch, nil for none: the suite of each change request folder
	// other than the working folder whose commands set a test runs after the working folder's.
	branch *preparation.WorkBranch
	// heads is the commit that the session starts from in each folder, see [headsOf], nil to
	// read HEAD when the suite opens.
	heads map[string]string
	// merges is qory's merge commit that the session starts from in each folder, by the
	// folder relative to the working folder, see [baseMerge.commits].
	merges map[string]string
}

// suiteRun is the full suite of one session: the after step that runs it, and the judgement of
// its outcome and the post of its verdict, see [suiteRun.after].
type suiteRun struct {
	run     runCalls
	runID   string
	said    func(string)
	dir     string
	full    suite.Full
	minutes int
	// noTest is whether the working folder's commands set no test: its suite does not run,
	// and only the folders' suites run.
	noTest bool
	// session is the number of the session, which the suite result file's name has.
	session int
	// findings is the run's findings, and judges whether the session judges the work, see
	// [suiteSetup].
	findings *findingsRun
	judges   bool
	// record is the suite of this session that [suiteRun.kept] hands to the loop, set by
	// [suiteRun.after]: nil for a suite that did not run and for a session whose HEAD is the
	// commit that the run has a suite result for, or the commit that the session started at.
	record *suiteRecord
	// faulted is whether record is that of a fault, which has no after step.
	faulted bool
	// fault is why no suite runs for this session, nil when the after step is set.
	fault *suiteFault
	// tested is the commit that the after step skips the suite for, see [suite.Command], and
	// start the commit that the session started from, see [headsOf], which it skips the
	// suite for too. merge is qory's merge commit that the session started from, "" for none,
	// and base the shown name of the base branch that qory merged.
	tested, start, merge, base string
	// folders is the suite of each change request folder whose commands set a test, in the
	// order of the branch, and last the run's suite record before the session, nil for none.
	folders []*folderRun
	last    *suiteRecord
	// extra are the points of the folders' suites that [suiteRun.post] adds after the others,
	// as many as the verdict has room for.
	extra []runapi.Point
	// points are the points of the suites that [suiteRun.before] ran.
	points []runapi.Point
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
	// words are the texts of a member's session, nil for those of a machine.
	words *suiteWords
	// commits is the commit of each folder at the end of the session, by the folder relative
	// to the working folder, nil to read HEAD: a member goes on in the folder meanwhile.
	commits map[string]string
	// failed is the error of the post that ended report, nil for none.
	failed error
	// spec is the session's spec, whose places the after step gets, and command and limit the
	// step's command and time limit, see [suiteRun.setCommand].
	spec    *runSpec
	command []string
	limit   time.Duration
	// readsFault is [suiteSetup.readsFault].
	readsFault bool
	// joined is HEAD of the working folder, as ".", and of each folder with a suite as the
	// session joins: see [suiteRun.runAfter].
	joined map[string]string
}

// suiteStep is how the suites of a session ran, for [suiteRun.judge]: in the after step of a
// machine, see [suiteRun.stepOf], or as processes, see [memberSuites.runAfter].
type suiteStep struct {
	// succeeded is whether the end of the step agrees with a suite that reads passed, see
	// [suiteRecord.doubt].
	succeeded bool
	// output is the output of the suite name, "." for the working folder's.
	output func(name string) []byte
	// refused is the hosts that the proxy refused while the command of suite k ran, 0 for the
	// working folder's and i+1 for the folder i of [suiteRun.running].
	refused func(k int) suite.Refused
	// head is the commit that the working folder's suite ran on, "" for none.
	head func() string
}

// stepOf is the after step a.
func (r *suiteRun) stepOf(a *session.AfterResult) *suiteStep {
	// hosts is read once.
	var hosts *suite.Refused
	return &suiteStep{
		succeeded: afterEnd(a).Succeeded,
		output:    func(name string) []byte { return r.output(a.Step, name) },
		refused: func(k int) suite.Refused {
			if hosts == nil {
				all := suite.ReadRefused(filepath.Join(r.run.Dir(), sink.EventsFile), a.Step)
				hosts = &all
			}
			return r.refusedIn(k, a.Step, *hosts)
		},
		head: func() string {
			if r.judged {
				return r.dotHead
			}
			return suite.ReadHead(r.stepEvents(), a.Step)
		},
	}
}

// headOf is the commit of the folder rel at the end of the session.
func (r *suiteRun) headOf(ctx context.Context, rel string) string {
	if r.commits != nil {
		return r.commits[rel]
	}
	return headCommit(ctx, filepath.Join(r.dir, filepath.FromSlash(rel)))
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
	// repository is its repository, by which a member's texts name the suite, "" for name.
	repository string
	full       suite.Full
	// tested is the commit that the run has the folder's suite result for, see [testedCommit],
	// start the commit that the session started from in the folder, see [headsOf], and merge
	// qory's merge commit that the session started from in the folder, "" for none.
	tested, start, merge string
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

// title is what the texts call the suite of the folder.
func (f *folderRun) title() string { return cmp.Or(f.repository, f.name) }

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

// openSuites returns the full suite of the session that joins next, which [suiteRun.runAfter]
// runs once the session ended and [suiteRun.after] judges; nil when the session runs none, as for
// a checkout whose commands, and those of each change request folder, set no test. A cause that
// stops the step is kept as the run's fault. A folder with no .git folder is the folder's fault:
// its suite does not run and is red.
func openSuites(ctx context.Context, s suiteSetup) *suiteRun {
	if !s.walled {
		return nil
	}
	folders := folderSuites(s)
	for _, f := range folders {
		if !gitFolder(filepath.Join(s.spec.Dir, filepath.FromSlash(f.dir))) {
			f.fault = noGitFolderFault(f.name)
		}
	}
	r := newSuiteRun(s, s.spec.Dir, folders)
	if r == nil {
		return nil
	}
	if info, err := os.Lstat(filepath.Join(s.spec.Dir, ".git")); err != nil || !info.IsDir() {
		r.fault = noGitFault()
		s.said(r.fault.line())
		return r
	}
	r.folders = folders
	r.start, r.tested, r.merge = startIn(ctx, s.heads, s.spec.Dir, "."), testedCommit(s.last), s.merges["."]
	r.joined = map[string]string{".": headCommit(ctx, s.spec.Dir)}
	for _, f := range r.running() {
		f.start, f.merge = startIn(ctx, s.heads, s.spec.Dir, f.dir), s.merges[f.dir]
		r.joined[f.dir] = headCommit(ctx, filepath.Join(s.spec.Dir, filepath.FromSlash(f.dir)))
	}
	r.spec, r.readsFault, r.base = s.spec, s.readsFault, shownBaseOf(s.branch)
	// The suites run one after the other, so the step's limit is the suite's limit for each.
	suites := len(r.running())
	if !r.noTest {
		suites++
	}
	r.minutes *= max(suites, 1)
	if r.setCommand(); r.fault != nil {
		s.said(r.fault.line())
	}
	return r
}

// newSuiteRun is the suites of the session of s in dir, folders those of its change request
// folders; nil when the session runs none, or no repository sets a test command.
func newSuiteRun(s suiteSetup, dir string, folders []*folderRun) *suiteRun {
	noTest := s.commands.Test == ""
	if s.readOnly || !s.fullSuite || noTest && len(folders) == 0 {
		return nil
	}
	r := &suiteRun{run: s.run, runID: s.runID, said: s.said, dir: dir, minutes: suite.LimitMinutes(s.extensions), session: s.session, findings: s.findings, judges: s.judges, last: s.last, noTest: noTest}
	if !noTest {
		r.full = suite.Full{Command: suiteCommand(s.commands, s.fetch)}
	}
	return r
}

// shownBaseOf is the shown name of the base branch of branch's working folder, "" for none.
func shownBaseOf(branch *preparation.WorkBranch) string {
	if branch == nil || len(branch.Repositories) == 0 {
		return ""
	}
	return integration.Printable(preparation.BaseOf(branch.Repositories[0]))
}

// setCommand sets the command and the time limit of the after step, from the commits of each
// suite. A command that qory cannot make is r.fault.
func (r *suiteRun) setCommand() {
	var running []suite.Folder
	for _, f := range r.running() {
		running = append(running, suite.Folder{Dir: f.dir, Name: f.name, Full: f.full, Start: f.start, Tested: f.tested, Merge: f.merge})
	}
	after, err := suite.Command(r.start, r.tested, r.merge, r.full, r.readsFault, running...)
	if err != nil {
		r.fault = faultOf(err)
		return
	}
	r.command, r.limit = after, afterLimit(r.minutes)
}

// runAfter runs the full suite of the session of run that ended with res, outside it, on HEAD of
// each folder, and sets res.After, which [suiteRun.after] judges. merges is the run's merges
// of the base, nil for none: a suite on a merge commit that qory made after a session with no
// commit is a suite of the base alone, as one on the merge commit before the session is, see
// [suite.ExitMergeRed]. A step that did not start leaves res.After nil, with its cause as a line,
// and one that a stop of qory run kept from starting is a stopped step. over reports whether the
// run ended at the gateway: no suite result counts then, and nothing is pushed.
func (r *suiteRun) runAfter(ctx context.Context, run openedRun, res *session.Result, merges *baseMerge) (over bool) {
	if r == nil || r.fault != nil || res == nil || res.RunClosed {
		return false
	}
	if merges != nil {
		r.merge = merges.suiteMerge(".", r.merge, r.joined["."])
		for _, f := range r.running() {
			f.merge = merges.suiteMerge(f.dir, f.merge, r.joined[f.dir])
		}
		if r.setCommand(); r.fault != nil {
			r.said(r.fault.line())
			return false
		}
	}
	a, err := func() (*session.AfterResult, error) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		// An unprivileged setup container keeps the credentials out of the step.
		removeCtx, cancel := context.WithTimeout(ctx, removeSetupLimit)
		defer cancel()
		if err := run.RemoveSetup(removeCtx); err != nil {
			return nil, err
		}
		return run.RunAfter(ctx, session.AfterSpec{
			Command: r.command, Dir: r.spec.Dir, Mounts: r.spec.Mounts, Timeout: r.limit, ResultExit: suite.ExitMergeRed,
			Exec: r.spec.Exec, Limits: r.spec.Limits, HarnessHome: r.spec.HarnessHome, ForagerFiles: r.spec.ForagerFiles,
			Written: r.spec.Written, Stdout: r.spec.Stdout, Stderr: r.spec.Stderr,
		})
	}()
	line, ended := runEndedLine(err)
	switch {
	case ctx.Err() != nil && err != nil:
		res.After = &session.AfterResult{State: event.StateCancelled, ExitCode: -1}
	case err == nil && a.State == event.StateCancelled && a.Reason == "" && ctx.Err() == nil:
		// Only the end of the run at the gateway stops a step that qory run did not stop.
		line, ended = fmt.Sprintf(textRunEndedAtGateway, accesskey.CodeRunClosed), true
		fallthrough
	case ended:
		r.said(strings.TrimPrefix(line, "qory run: "))
		return true
	case err != nil:
		r.said(strings.TrimPrefix(shownError(err), "qory run: "))
	default:
		res.After = a
	}
	return false
}

// suiteCommand is the command of the full suite of a repository with commands: its install
// command when it sets one, then each of fetch, then its test command, each as written and
// each only when the one before exited 0.
func suiteCommand(c config.Commands, fetch []string) string {
	if install := installCommand(c, fetch); install != "" {
		return install + " && " + c.Test
	}
	return c.Test
}

// installCommand is what [suiteCommand] runs before the test command, "" for nothing.
func installCommand(c config.Commands, fetch []string) string {
	parts := fetch
	if c.Install != "" {
		parts = slices.Concat([]string{c.Install}, fetch)
	}
	return strings.Join(parts, " && ")
}

// folderCommands is the commands of each change request entry of c by its name, as
// [codeRun.readFolderExtensions] read them; nil for a run with no run code.
func (c *codeRun) folderCommands() map[string]config.Commands {
	if c == nil {
		return nil
	}
	out := map[string]config.Commands{}
	for _, e := range c.changeRequests {
		out[e.Name] = e.Commands
	}
	return out
}

// folderSuites is the suite of each change request folder of s.branch other than the working
// folder whose commands, s.folderCommands, set a test. A folder with no test has no suite.
func folderSuites(s suiteSetup) []*folderRun {
	if s.branch == nil {
		return nil
	}
	var out []*folderRun
	for _, repo := range s.branch.Repositories {
		if !repo.Listed || repo.Dir == "." {
			continue
		}
		commands := s.folderCommands[repo.Name]
		if commands.Test == "" {
			continue
		}
		out = append(out, &folderRun{name: repo.Name, dir: repo.Dir, full: suite.Full{Command: suiteCommand(commands, nil)}, tested: testedCommit(s.last.folder(repo.Name))})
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

// skips reports whether the suite of a folder whose HEAD is head does not run: there is no
// commit, or it is start or tested, see [suiteRun.tested].
func skips(head, start, tested string) bool { return head == "" || head == tested || head == start }

// noNewCommit reports whether a skipped suite skipped because the session made no commit: head,
// the commit of its folder, is start, the commit the session started at, and not tested, the
// commit that the run has a suite result for.
func noNewCommit(head, start, tested string) bool {
	return head != "" && head == start && head != tested
}

// headsOf is HEAD of the working folder dir, as ".", and of the folder of each other
// repository of branch, by its folder relative to dir. qory reads it before session 1's merge
// of the base and as each session ends that is no reading session, before the push step's
// commits and merges and the merge after a review join, so a session that only starts at qory's commit has a new commit
// and runs the suite on it.
func headsOf(ctx context.Context, dir string, branch *preparation.WorkBranch) map[string]string {
	out := map[string]string{".": headCommit(ctx, dir)}
	if branch != nil {
		for _, r := range branch.Repositories {
			if r.Dir != "." {
				out[r.Dir] = headCommit(ctx, filepath.Join(dir, filepath.FromSlash(r.Dir)))
			}
		}
	}
	return out
}

// startIn is the commit that the session starts from in the folder rel of dir: the one of
// heads, see [headsOf], or HEAD of the folder when heads has none.
func startIn(ctx context.Context, heads map[string]string, dir, rel string) string {
	if h := heads[rel]; h != "" {
		return h
	}
	return headCommit(ctx, filepath.Join(dir, filepath.FromSlash(rel)))
}

// started returns the commit that the session started at in the folder of each suite, by
// the folder's name and "." for the working folder, for the review join after the
// session. A nil r returns before, as [suiteRun.kept] does.
func (r *suiteRun) started(before map[string]string) map[string]string {
	if r == nil {
		return before
	}
	out := map[string]string{".": r.start}
	for _, f := range r.folders {
		out[f.name] = f.start
	}
	return out
}

// afterLimit is the time limit of the after step: the suite's cap alone. The session's time
// limit covers the agent's runtime only.
func afterLimit(minutes int) time.Duration { return time.Duration(minutes) * suiteMinutes }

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
	// point is the text of the point of a red suite, "" for none: the findings of a later
	// session that skips the suite read it.
	point string
	// doubt is a suite that reads passed in an after step that did not succeed: a suite's
	// code wrote its files, so its commit is no tested commit, see [suite.JudgeSuites].
	doubt bool
	// folders is the record of each change request folder whose commands set a test, by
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

// none reports whether r holds no suite of its folder: nil, or the record that only has the
// folders' records, see [suiteRun.kept].
func (r *suiteRecord) none() bool {
	return r == nil || r.path == "" && r.head == "" && r.outcome.State == ""
}

// sectioned reports whether the folder name has a suite, as its commands set a test:
// whether r has a record of it, which may be nil.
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
	keptOf := func(dir string, record *suiteRecord, faulted bool, before *suiteRecord) *suiteRecord {
		if record == nil {
			return before
		}
		if faulted && before != nil && before.head != "" && r.headOf(ctx, dir) == before.head {
			return before
		}
		return record
	}
	dot := keptOf(".", r.record, r.faulted, before)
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
		out.folders[f.name] = keptOf(f.dir, f.record, f.faulted, before.folder(f.name))
	}
	return out
}

// reviewDir is the folder of the run's folder that has the suite result files. No session
// can write it: Forager shows an agent's container only sessions/<n> of the run's folder,
// read-only, and qory adds no mount of it. It is not the reports folder of a review
// session, see [newReviewReports].
const reviewDir = "review"

// keep sets r.record for the suite that ended as got, and writes its
// suite result file for the review session: the counts of the result file and the last
// lines of the after step's output from the run's events. A session whose HEAD is the
// commit that the run has a suite result for, or the commit that it started at, has no
// record. A fault has a record and no file, since the after step did not run. A file that
// cannot be written leaves the record with no path and prints the line. Then it does the
// same for each folder's suite, whose file is suite-<session>-<name>.json.
func (r *suiteRun) keep(step *suiteStep, fault *suiteFault, got suite.Outcome) {
	switch {
	case fault != nil:
		r.record, r.faulted = &suiteRecord{outcome: suite.Outcome{State: suite.Failed}}, true
	case got.State != suite.Skipped:
		r.record = r.recordOf(step, got, step.head(), ".")
	}
	for _, f := range r.folders {
		switch {
		case f.fault != nil:
			f.record, f.faulted = &suiteRecord{outcome: suite.Outcome{State: suite.Failed}}, true
		case f.got.State != "" && f.got.State != suite.Skipped:
			f.record = r.recordOf(step, f.got, f.head, f.name)
		}
	}
}

// resultPath is the suite result file of the suite name, "." for the working folder's.
func (r *suiteRun) resultPath(name string) string {
	file := fmt.Sprintf("suite-%d.json", r.session)
	if name != "." {
		file = fmt.Sprintf("suite-%d-%s.json", r.session, name)
	}
	return filepath.Join(r.run.Dir(), reviewDir, file)
}

// recordOf is the record of the suite name, "." for the working folder's, that ended as got
// with the marker commit head, and writes its suite result file with the suite's output.
func (r *suiteRun) recordOf(step *suiteStep, got suite.Outcome, head, name string) *suiteRecord {
	record := &suiteRecord{outcome: got, head: head, doubt: got.State == suite.Passed && !step.succeeded}
	path := r.resultPath(name)
	err := os.MkdirAll(filepath.Dir(path), 0o700)
	if err == nil {
		err = suite.WriteResult(path, suite.NewResult(got.ExitCode, step.output(name)))
	}
	if err != nil {
		r.said(fmt.Sprintf(textSuiteNoFile, shownError(err)))
		return record
	}
	record.path = path
	return record
}

// output is the output of the suite name ("." for the working folder's) in the after step
// number step: all of it with no folder's suite, else the suite's part, see [suite.ReadOutputs].
func (r *suiteRun) output(step int, name string) []byte {
	events := r.stepEvents()
	running := r.running()
	if len(running) == 0 {
		return suite.ReadOutput(events, step)
	}
	if r.outputs == nil {
		names := make([]string, len(running))
		for i, f := range running {
			names[i] = f.name
		}
		r.outputs = suite.ReadOutputs(events, step, names)
	}
	return r.outputs[name]
}

// judgeFolders judges the suites of a step that runs folders' suites, see [suite.JudgeSuites],
// and sets each folder's outcome and marker commit: it returns the working folder's outcome.
// A suite whose command did not start has no marker commit, as with no folder.
func (r *suiteRun) judgeFolders(end suite.End, step int) suite.Outcome {
	running := r.running()
	names := make([]string, len(running))
	suites := []suite.Suite{{Dir: "."}}
	for i, f := range running {
		names[i] = f.name
		suites = append(suites, suite.Suite{Dir: f.dir})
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
// with no end code when a stop or a limit cut it. A suite whose cause is outside the agent's
// reach posts no verdict: after the suite's finding, it returns out and a [*harnessFault] with
// the suite's line, and qory run then ends the run as after a fault file of the harness.
func (r *suiteRun) after(ctx, again context.Context, limit time.Time, res *session.Result, out session.Outcome) (session.Outcome, error) {
	if r == nil {
		return out, nil
	}
	defer r.clear()
	j := r.judgeAfter(ctx, res)
	if out.State != event.StateSucceeded {
		return out, nil
	}
	if j.fault == nil && (j.got.State == suite.Stopped || slices.ContainsFunc(r.running(), func(f *folderRun) bool { return f.got.State == suite.Stopped })) {
		return r.cut(ctx, again, limit, j.points, j.ending)
	}
	r.sayEnded(ctx, j)
	return r.report(ctx, again, limit, j, out)
}

// clear removes the status files of the suites.
func (r *suiteRun) clear() {
	if err := suite.Clear(r.dir); err != nil {
		r.said(fmt.Sprintf(textSuiteNoClear, shownError(err)))
	}
	for _, f := range r.running() {
		if err := suite.ClearIn(r.dir, f.dir); err != nil {
			r.said(fmt.Sprintf(textSuiteNoClearIn, f.dir, shownError(err)))
		}
	}
}

// judgeAfter is [suiteRun.judge] of the after step of res.
func (r *suiteRun) judgeAfter(ctx context.Context, res *session.Result) suiteJudgement {
	fault := r.fault
	if fault == nil && (res == nil || res.After == nil) {
		fault = noAfterFault()
	}
	var got suite.Outcome
	// ownStatus is whether the suite's command wrote the status file "skipped".
	var ownStatus bool
	var step *suiteStep
	if fault == nil {
		a := res.After
		end := afterEnd(a)
		step = r.stepOf(a)
		if len(r.running()) > 0 {
			// The marker lines decide which suite was skipped, see [suite.JudgeSuites].
			got = r.judgeFolders(end, a.Step)
			ownStatus = got.Owned
		} else {
			got = suite.Judge(r.dir, end)
			// A skip holds only when HEAD is the tested commit or the start commit, or has no
			// commit, or the working folder has no suite. Any other "skipped" is a status file
			// that the suite's command wrote: a suite that did not start, which never counts as
			// passed.
			if got.State == suite.Skipped && !r.noTest && !r.skipHolds(ctx) {
				got.State, ownStatus = suite.Failed, true
			}
		}
	}
	return r.judge(step, fault, got, ownStatus)
}

// suiteJudgement is the judgement of the suites of a session, see [suiteRun.judge].
type suiteJudgement struct {
	// fault is why no suite ran, nil for none, got how the working folder's suite ended and
	// ownStatus whether its command wrote the status file "skipped".
	fault     *suiteFault
	got       suite.Outcome
	ownStatus bool
	// point is the point of the working folder's suite, nil for one that is not red. points are
	// the points of the verdict: that one, then each folder's that does not repeat its cause.
	point  *runapi.Point
	points []runapi.Point
	// kind is the kind of the worst point, and cause the point of the first suite whose cause
	// is outside the agent's reach, nil for none: the line of the fault that closes the run.
	kind  suiteKind
	cause *runapi.Point
	// ending is how the suites ended, as the findings need it.
	ending suiteEnding
}

// judge judges the suites of a session, which ended as got for the working folder's and as
// [folderRun.got] for each folder's, and writes their results, see [suiteRun.keep]. step is
// how they ran, nil with a fault, and ownStatus whether the working folder's command wrote the
// status file "skipped".
func (r *suiteRun) judge(step *suiteStep, fault *suiteFault, got suite.Outcome, ownStatus bool) suiteJudgement {
	var point *runapi.Point
	kind := kindRed
	if fault != nil {
		point, kind = &fault.point, kindUnfixable
	} else {
		switch {
		case ownStatus:
			point = &runapi.Point{Text: textPointOwnStatus, Action: "run_again", Fix: textFixOwnStatus}
		case got.State.Red():
			hosts := suite.Refused{Local: true}
			if got.Started && got.State != suite.Stopped {
				hosts = step.refused(0)
			}
			p := suitePointIn(got, hosts, r.minutes, suiteText{folders: len(r.running()) > 0, at: r.at, words: r.words})
			point = &p
		}
		if unfixable(got, ownStatus) {
			kind = kindUnfixable
		}
	}
	var cause *runapi.Point
	if kind == kindUnfixable {
		cause = point
	}
	var points []runapi.Point
	if point != nil {
		points = append(points, *point)
	}
	for _, f := range r.folders {
		p, k := r.folderPoint(f, func() suite.Refused { return step.refused(slices.Index(r.running(), f) + 1) })
		if p == nil {
			continue
		}
		f.point = p.Text
		if point != nil && f.fault == nil && cutShort(f.got) && (fault != nil || cutShort(got)) {
			continue
		}
		f.shown = true
		if k == kindUnfixable && cause == nil {
			cause = p
		}
		if len(points) == 0 || k > kind {
			kind = k
		}
		points = append(points, *p)
	}
	r.keep(step, fault, got)
	if r.record != nil && point != nil {
		r.record.point = point.Text
	}
	for _, f := range r.folders {
		if f.record != nil {
			f.record.point = f.point
		}
	}
	ending := r.endingAll(fault, got, point, step)
	ending.Fix = r.words.orMachine().fix
	return suiteJudgement{fault: fault, got: got, ownStatus: ownStatus, point: point, points: points, kind: kind, cause: cause, ending: ending}
}

// sayEnded says how the suites that j judges ended.
func (r *suiteRun) sayEnded(ctx context.Context, j suiteJudgement) {
	got := j.got
	switch {
	case j.fault != nil:
		r.said(shownLine(j.point.Text))
	case got.State == suite.Skipped && r.noTest:
	case got.State == suite.Skipped && noNewCommit(r.headOf(ctx, "."), r.start, r.tested):
		r.said(textSuiteNoNew)
	case got.State == suite.Skipped:
		r.said(textSuiteHasLast)
	case got.State == suite.Passed:
		r.said(r.endedLine(got))
		if green := r.words.orMachine().green; green != "" && len(j.points) == 0 {
			r.said(green)
		}
	case j.ownStatus:
		r.said(textShownOwnStatus)
	case got.NotStarted():
		r.said(shownLine(j.point.Text))
	default:
		r.said(r.endedLine(got))
	}
	for _, f := range r.folders {
		r.saidFolder(ctx, f, j.fault == nil)
	}
}

// report posts the finding and the verdict of the suites that j judges, as [suiteRun.after]
// says, for a session that ended as out.
func (r *suiteRun) report(ctx, again context.Context, limit time.Time, j suiteJudgement, out session.Outcome) (session.Outcome, error) {
	postCtx, cancelPost := pushContext(ctx, again, limit, pushTimes.limit, pushTimes.signal)
	defer cancelPost()
	fail := func(line string, err error) (session.Outcome, error) {
		r.said(line)
		r.failed = err
		failed := session.Outcome{State: event.StateFailed, ExitCode: 1}
		// A stop or a limit that ended postCtx cut the post: no call failed, so there is no
		// end code.
		if postCtx.Err() == nil {
			failed.Reason = string(endCodeOf(err))
		}
		return failed, &exitError{code: 1}
	}
	ledger, err := r.findings.postSuite(postCtx, j.ending)
	if err != nil {
		return fail(err.Error(), err)
	}
	if j.kind == kindUnfixable {
		return out, &harnessFault{text: shownLine(j.cause.Text)}
	}
	if ledger != nil {
		line, escalates, err := r.followLedger(postCtx, ledger, len(j.points) > 0, true, maxSubmissionTries)
		if err != nil {
			return fail(fmt.Sprintf(textSuiteNoPost, shownError(err)), err)
		}
		if line != "" {
			r.said(line)
		}
		if !escalates {
			return out, nil
		}
	}
	if len(j.points) == 0 {
		return out, nil
	}
	r.extra = j.points[1:]
	posted, err := r.post(postCtx, j.points[0], j.kind, maxSubmissionTries)
	if err != nil {
		return fail(fmt.Sprintf(textSuiteNoPost, shownError(err)), err)
	}
	if posted != "" {
		r.said(posted)
	}
	return out, nil
}

// before runs the full suite on qory's merge of the base before the first session, in a run whose
// sessions push nothing, and reports whether a suite is red: [suiteRun.returnBefore] then sends the
// verdict. over reports whether the run ended at the gateway. A suite that could not run is the
// error, a [*harnessFault], with which the run ends.
func (r *suiteRun) before(ctx context.Context, run openedRun) (red, over bool, err error) {
	res := &session.Result{State: event.StateSucceeded}
	if r.runAfter(ctx, run, res, nil) {
		return false, true, nil
	}
	defer r.clear()
	j := r.judgeAfter(ctx, res)
	if err := ctx.Err(); err != nil {
		return false, false, err
	}
	r.sayEnded(ctx, j)
	red, err = r.redBefore(j)
	return red, false, err
}

// redBefore reports whether j, before the first session, is red, and keeps its points for
// returnBefore. The error is that of a suite which says nothing of the commit.
func (r *suiteRun) redBefore(j suiteJudgement) (bool, error) {
	if j.kind == kindUnfixable {
		return false, &runLineError{&harnessFault{text: shownLine(j.cause.Text)}}
	}
	r.points = j.points
	return len(j.points) > 0, nil
}

// returnBefore sends the verdict changes-requested of the red suites that [suiteRun.before] ran.
func (r *suiteRun) returnBefore(ctx context.Context) error {
	r.extra = r.points[1:]
	posted, err := r.post(ctx, r.points[0], kindRed, maxSubmissionTries)
	if err != nil {
		return &runLineError{withCause(reviewStop("Posting the verdict of the checks failed, so "+textNotReturned, shownError(err)), err)}
	}
	r.said(posted)
	return nil
}

// ranIn reports whether the suite of the folder dir, relative to the working folder, ran to its
// end on the folder's commit, once [suiteRun.judge] judged the step.
func (r *suiteRun) ranIn(dir string) bool {
	record := r.record
	if dir != "." {
		record = nil
		for _, f := range r.folders {
			if f.dir == dir {
				record = f.record
			}
		}
	}
	return record != nil && record.head != "" && record.outcome.State != suite.Stopped && record.outcome.State != suite.Timeout
}

// testsIn reports whether the folder dir, relative to the working folder, has a test command that r
// runs. A nil r has none.
func (r *suiteRun) testsIn(dir string) bool {
	switch {
	case r == nil:
		return false
	case dir == ".":
		return !r.noTest
	}
	return slices.ContainsFunc(r.folders, func(f *folderRun) bool { return f.dir == dir })
}

// afterEnd is how the after step a ended, for [suite.Judge]: a step that Forager ended
// succeeded on [suite.ExitMergeRed], AfterSpec.ResultExit, is red. qory reads the
// exit status of Forager's result, never the status file, which the suite's code can write.
func afterEnd(a *session.AfterResult) suite.End {
	return suite.End{
		Succeeded: a.State == event.StateSucceeded && a.ExitCode != suite.ExitMergeRed,
		Cancelled: a.State == event.StateCancelled,
		TimedOut:  a.Reason == event.ReasonTimeout,
		ExitCode:  a.ExitCode,
	}
}

// endedLine is [endedLine] for the working folder's suite, got, once [suiteRun.keep] ran.
// When that suite passed or failed on qory's merge commit that the session started from, and
// no folder's suite ran on a commit of the session, it is the merge line: "some failed" when
// any suite is red. A marker commit, which the script prints before the suite's code runs,
// tells the commit a suite ran on.
func (r *suiteRun) endedLine(got suite.Outcome) string {
	if r.merge == "" || r.record == nil || r.record.head != r.merge || got.State != suite.Passed && got.State != suite.Failed {
		return endedLine(got)
	}
	red := got.State == suite.Failed
	for _, f := range r.running() {
		if f.got.Started && f.head != f.merge {
			return endedLine(got)
		}
		red = red || f.got.State.Red()
	}
	if red {
		return fmt.Sprintf(textSuiteMergeRed, r.base)
	}
	return fmt.Sprintf(textSuiteMergeGreen, r.base)
}

// followLedger sends the stage's verdict after the post of the suite's finding, see
// [findingsRun.followVerdict], for a session that ended clean when clean is true, and
// returns the line for what it did, "" for nothing. escalates is true when the caller posts
// the suite's verdict with [suiteRun.post].
func (r *suiteRun) followLedger(ctx context.Context, ledger *checkPost, red, clean bool, tries int) (line string, escalates bool, err error) {
	fw, err := r.findings.followVerdict(ctx, ledger, red, r.judges, clean, tries)
	switch {
	case err != nil:
		return "", false, err
	case fw.sent != "":
		return fmt.Sprintf(textSuitePosted, fw.sent), false, nil
	case fw.stands != "" && red:
		return fmt.Sprintf(textSuiteStands, fw.stands), false, nil
	}
	return "", fw.escalates, nil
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
		return &f.fault.point, kindUnfixable
	case f.got.Owned:
		p = runapi.Point{Text: fmt.Sprintf(textPointOwnStatusIn, f.title()), Action: "run_again", Fix: textFixOwnStatus}
	case f.got.State.Red():
		hosts := suite.Refused{Local: true}
		if f.got.Started && f.got.State != suite.Stopped {
			hosts = refused()
		}
		p = suitePointIn(f.got, hosts, r.minutes, suiteText{name: f.title(), folders: true, words: r.words})
	default:
		return nil, kind
	}
	if unfixable(f.got, f.got.Owned) {
		kind = kindUnfixable
	}
	return &p, kind
}

// unfixable reports whether a suite that ended as got did not start for a cause outside the
// agent's reach. A status that the suite's command wrote, owned, and the time limit reached
// before the command are causes that the agent can fix.
func unfixable(got suite.Outcome, owned bool) bool {
	return got.NotStarted() && !owned && got.State != suite.Timeout
}

// saidFolder prints the line of qory run for the suite of folder f, as [suiteRun.after] does
// for the working folder's; ran is whether the after step ran.
func (r *suiteRun) saidFolder(ctx context.Context, f *folderRun, ran bool) {
	switch {
	case f.fault != nil:
		r.said(shownLine(f.fault.point.Text))
	case !ran || f.got.State == "":
	case f.got.State == suite.Skipped && noNewCommit(r.headOf(ctx, f.dir), f.start, f.tested):
		r.said(fmt.Sprintf(textSuiteNoNewIn, f.title()))
	case f.got.State == suite.Skipped:
		r.said(fmt.Sprintf(textSuiteHasLastIn, f.title()))
	case f.got.Owned:
		r.said(fmt.Sprintf(textShownOwnStatusIn, f.title(), f.dir))
	case f.got.NotStarted():
		if f.shown {
			r.said(f.point)
		}
	default:
		r.said(endedLineIn(f.got, f.title()))
	}
}

// endingFor is [endingOf] with the tail of the suite's output, for a red suite that ran.
func (r *suiteRun) endingFor(fault *suiteFault, got suite.Outcome, point *runapi.Point, step *suiteStep) suiteEnding {
	end := endingOf(fault, got, point)
	if end.State.Red() && fault == nil && step != nil {
		end.Tail = suite.OutputTail(step.output("."))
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
func (r *suiteRun) endingAll(fault *suiteFault, got suite.Outcome, point *runapi.Point, step *suiteStep) suiteEnding {
	dot := r.endingFor(fault, got, point, step)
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
		case e.State.Red() && f.got.Started && step != nil:
			e.Tail = suite.OutputTail(step.output(f.name))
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
// finding of the suite, then the red verdict of points with one try, and closes the run
// cancelled, interrupted, exit 1. With findings, the verdict follows the stage's, see
// [suiteRun.followLedger]. Each post is limited to 5 seconds, [cutPostWait].
func (r *suiteRun) cut(ctx, again context.Context, limit time.Time, points []runapi.Point, ending suiteEnding) (session.Outcome, error) {
	r.said(textSuiteCut)
	postCtx, cancelPost := pushContext(ctx, again, limit, pushTimes.limit, pushTimes.signal)
	defer cancelPost()
	findingCtx, cancelFinding := context.WithTimeout(postCtx, cutPostWait)
	defer cancelFinding()
	ledger, findingErr := r.findings.postSuite(findingCtx, ending)
	if findingErr != nil {
		r.said(findingErr.Error())
	}
	verdictCtx, cancelVerdict := context.WithTimeout(postCtx, cutPostWait)
	defer cancelVerdict()
	posted, escalates := "", true
	var err error
	if ledger != nil {
		posted, escalates, err = r.followLedger(verdictCtx, ledger, true, false, 1)
	}
	if err == nil && escalates {
		r.extra = points[1:]
		posted, err = r.post(verdictCtx, points[0], kindRed, 1)
	}
	switch {
	case err != nil:
		r.said(fmt.Sprintf(textSuiteNoPost, shownError(err)))
	case posted != "":
		r.said(posted)
	}
	return session.Outcome{State: event.StateCancelled, Reason: event.ReasonInterrupted, ExitCode: -1}, &exitError{code: 1}
}

// endedLine is the line of qory run for a suite that ended: "the full suite passed on
// 0123456789ab" or "the full suite failed on 0123456789ab".
func endedLine(got suite.Outcome) string { return endedLineIn(got, "") }

// endedLineIn is [endedLine] for the suite of the change request folder name, "" for the
// working folder's: "the full suite of <name> failed on ...".
func endedLineIn(got suite.Outcome, name string) string {
	verb := map[suite.State]string{suite.Passed: "passed", suite.Failed: "failed", suite.Timeout: "timed out"}[got.State]
	line := "the full suite "
	if name != "" {
		line += "of " + name + " "
	}
	return line + verb + onCommit(got.Commit)
}

// post posts the verdict for a suite that did not pass, with at most tries requests, and returns
// the line for what it posted, "" for nothing. The rules by prior verdict are in docs/run-checks.md.
// Over the agent's escalate it posts nothing: the next run's after step runs the suite again.
// A suite of [kindUnfixable] posts no verdict, see [suiteRun.after].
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
	case agent.verdict == runapi.VerdictEscalate || kind == kindRed && verdictformat.Known(agent.verdict):
		return fmt.Sprintf(textSuiteStands, agent.verdict), nil
	case !verdictformat.Known(agent.verdict):
		// A kind that this qory does not know stops at a person, as escalate does.
		verdict, points = runapi.VerdictEscalate, append(agent.points, point)
	default:
		verdict, points = runapi.VerdictChangesRequested, append(agent.points, point)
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
	if err := postVerdict(ctx, client, verdict, points, track, tries); err != nil {
		return "", err
	}
	return fmt.Sprintf(textSuitePosted, verdict), nil
}

// escalatePoints is points for an escalate verdict, which the verdict format takes with no
// go_back point: each go_back point of the agent has the action run_again, with its text
// and fix and no question. A point with another action stays as it is.
func escalatePoints(points []runapi.Point) []runapi.Point {
	out := slices.Clone(points)
	for i := range out {
		if out[i].Action == runapi.ActionGoBack {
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
	// words are [suiteRun.words].
	words *suiteWords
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
// step had one in the run's events here. A run from Qory Apiary has none here: its gateway
// keeps the proxy's refusals.
func buildPoint(got suite.Outcome, refused suite.Refused, minutes int, w suiteText) runapi.Point {
	p := runapi.Point{Text: pointLine(got, refused, minutes, w), Action: "run_again"}
	if !got.NotStarted() && refused.Denied > 0 {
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
	n, limit := w.name, hostrun.LimitText(time.Duration(minutes)*time.Minute)
	switch {
	case got.State == suite.Stopped:
		return textFor(n, textPointStopped, textPointStoppedIn)
	case got.NotStarted() && got.State == suite.Timeout:
		return textFor(n, textPointNoStartCap, textPointNoStartCapIn, limit)
	case got.NotStarted():
		return notStartedLineIn(got.ExitCode, w)
	case len(refused.Hosts) > 0:
		return hostsLineIn(refused.Hosts, n)
	case got.State == suite.Timeout:
		words := w.words.orMachine()
		return textFor(n, words.timeout, words.timeoutIn, limit)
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

// postVerdict posts the verdict as the run's verdict, up to tries times: a verdict sent twice
// is stored twice with the same content, so a request that got no response is sent again.
func postVerdict(ctx context.Context, client *runapi.Client, verdict string, points []runapi.Point, track *runapi.Track, tries int) error {
	body, err := runapi.VerdictBody(verdict, points, track, nil)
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
