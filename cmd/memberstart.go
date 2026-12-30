package cmd

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/qoryai/forager/accesskey"
	"github.com/qoryai/integrations/contracts"

	"github.com/qoryai/qory/internal/checkout"
	"github.com/qoryai/qory/internal/exports"
	"github.com/qoryai/qory/internal/filecall"
	"github.com/qoryai/qory/internal/integration"
	"github.com/qoryai/qory/internal/job"
	"github.com/qoryai/qory/internal/member"
	"github.com/qoryai/qory/internal/membersession"
	"github.com/qoryai/qory/internal/preparation"
	"github.com/qoryai/qory/internal/render"
	"github.com/qoryai/qory/internal/report"
	"github.com/qoryai/qory/internal/runapi"
	"github.com/qoryai/qory/internal/source"
	"github.com/qoryai/qory/internal/stack"
)

// A take that has a run prepares its session: the work item, the checkout, the harness and the
// inputs, as a run on a machine does before its agent starts. It is a job, since git can take
// longer than a program waits for a tool. What qory relies on is in the run's folder in the
// cache, never in the checkout. Each step can run again after the program was closed.

// The texts of the preparation. The agent reads them and tells the member.
const (
	textInstall         = "Install %s, then take it again."
	textReadFirst       = "Read this first: %s"
	textThenFollow      = "Then follow: %s"
	textThenDone        = "Then call done: the work of this workflow is finished."
	textInputsAt        = "Inputs: %s"
	textStepsLogAt      = "Output of the checks: %s"
	textOutputs         = "Outputs: %s"
	textOnBranch        = "Branch: %s"
	textFolderBranch    = "Branch in %s: %s"
	textAtCommit        = "Checkout: commit %s"
	textSwitchBack      = "Run git switch %s, then take it again."
	textSubmodulesMoved = "Run git submodule update first: %s."
	textHarnessOld      = "Ask an admin to update the harness, then take it again: it does not work on your computer yet."
	textHarnessAccess   = "Check your git's sign-in for the harness, or ask an admin for access, then take it again."
	textHarnessBroken   = "Ask an admin to fix the harness, then take it again:\n  %s"
	textNoWorkflow      = "It has no workflow %s."
	textHarnessLeast    = "Update qory, then take it again: the harness needs qory %s or later."
	textHarnessNewer    = "Update qory, then take it again: the harness needs qory %s, and this is %s."
	textReadsBroken     = "Ask an admin to fix what runs of %s also read, then take it again:\n  %s"
	textReadSignIn      = "Check that your git can read this repository, then take it again:\n  https://%s/%s"
	textReadSlow        = "Check your git's sign-in for this repository, then take it again: git took too long.\n  https://%s/%s"

	textReviewHere = "Hand it back, so that a machine goes on: this review does not run on your computer yet."

	stepWorkItem     = "reading the work item"
	stepCheckedOut   = "getting the branch"
	stepReads        = "getting the other repositories"
	stepHarness      = "getting the harness"
	stepLockedChecks = "running the checks"
)

// jobTake is the kind of the job of a take.
const jobTake = "take"

// startWait is the most time that a take waits for its preparation. Before it, the take can have
// waited [takeWait], and Codex ends a call after 300 seconds. A test shortens it.
var startWait = 45 * time.Second

// memberSkill is the skill of the harness that a session of a member reads before its workflow.
const memberSkill = "working-in-a-member-session"

// The folders of a run's folder in the cache: the inputs, the composed home, and the one that has
// the files of the target version in a folder named by its commit.
const (
	memberInputs = "in"
	memberHome   = "home"
	memberTarget = "target"
)

// memberStart is what the preparation of a session works with.
type memberStart struct {
	// answer is the answer of the take, which has a run, runtime that of the program, and server
	// the URL of the Qory Apiary.
	answer          *contracts.MemberTakeAnswer
	runtime, server string
	// folder is the folder of the run, state the run's state, which [memberStart.save] writes,
	// and calls the calls of its commands.
	folder *membersession.Folder
	state  membersession.Run
	calls  *memberCalls
	// place is the checkout, and remotes are its remotes. dir is the folder in it that the
	// program works in, and env is [memberServer.env].
	place   checkout.Place
	remotes []preparation.MemberRemote
	dir     string
	env     []string
	// log is the log of the job.
	log io.Writer

	// code is the run's documents at the session, and branch the branch of its work item, nil
	// for none, once the steps before set them.
	code   *codeRun
	branch *preparation.WorkBranch
	// pusher pushes the branch, nil for a run that does not.
	pusher memberPusher
	// folders are the folders of the change requests beside the checkout.
	folders []*memberFolder
	// files is the folder from which the harness is composed: the files of the target version,
	// or an empty folder when the run has none of them.
	files string
	// sources are the commits of the harness that the compose of this session resolved. The state
	// of the run gets them once the session is ready, so a harness that an admin fixes meanwhile
	// is resolved again.
	sources *source.Memo
	// harness is the result of [memberStart.compose], nil before it.
	harness *workflowHarness
}

// memberReady is what the preparation of a session gives: the composed home, the check of what
// the session sends, the text of the take, and the session for the work after it.
type memberReady struct {
	home  string
	check runAPICheck
	text  string
	work  *memberWork
}

// memberPrepare prepares a session. A test replaces it.
var memberPrepare = (*memberStart).prepare

// memberStop is called after each step of the preparation and of the work after a session, and an
// error is a stop there. A test replaces it.
var memberStop = func(membersession.Step) error { return nil }

// missingPrograms is the error of a computer without the programs that each workflow needs. The
// MCP server has them on its PATH, see [leaveOwnPath].
func missingPrograms() error {
	var missing []string
	for _, p := range [][2]string{{"git", "git"}, {"node", "Node"}} {
		if _, err := exec.LookPath(p[0]); err != nil {
			missing = append(missing, p[1])
		}
	}
	if len(missing) == 0 {
		return nil
	}
	return fmt.Errorf(textInstall, strings.Join(missing, " and "))
}

// startSession prepares the session of s as a job, and returns its text when it ends soon, or
// how to ask for it.
func (m *memberServer) startSession(ctx context.Context, s *memberStart) (string, error) {
	number := s.answer.WorkItem.Number
	err := s.calls.jobs.Start(jobTake, func(ctx context.Context, log io.Writer) (any, error) {
		s.log = log
		ready, err := memberPrepare(s, ctx)
		if err != nil {
			return nil, stillYours(err, startError(err, s.server), number)
		}
		// The one place where a session's home gets known, with its inputs.json written.
		s.calls.ready(ready)
		if err := s.folder.RecordHome(ready.home); err != nil {
			return nil, stillYours(err, stateFailed(err), number)
		}
		return ready.text, nil
	})
	if err != nil {
		return "", stillYours(err, notStarted(err), number)
	}
	return m.result(ctx, startWait)
}

// ready sets the composed home of the session, the check of what it sends and its text.
func (c *memberCalls) ready(r memberReady) {
	for {
		now := c.now.Load()
		next := *now
		next.home, next.check, next.text, next.work = r.home, r.check, r.text, r.work
		// A command can have set a new key.
		if c.now.CompareAndSwap(now, &next) {
			return
		}
	}
}

// startResultText is the text of a prepared session, or of the work after one.
func startResultText(result json.RawMessage, _ string) (text string, err error) {
	return text, json.Unmarshal(result, &text)
}

// startError is err, one of the preparation, as the member reads it: a run on a machine has many
// of them too, and says that its code is used.
func startError(err error, server string) error {
	var fetch *source.FetchError
	var api *runapi.Error
	var version *versionError
	var harness *harnessError
	var reads *readsError
	var ofRun *accesskey.Refusal
	switch {
	case errors.As(err, &ofRun) && ofRun.Code == runapi.CodeRunEnded:
		return errors.New(textRunOver)
	case errors.As(err, &fetch):
		if fetch.Name != "" {
			return errors.New(textHarnessAccess)
		}
		return errors.New(textHarnessAccess + "\n  " + integration.Printable(exports.URL(fetch.URL)))
	case errors.As(err, &api) && api.Message != "":
		return errors.New(api.Message)
	case errors.As(err, &version):
		if least, ok := strings.CutPrefix(version.want.String(), ">="); ok && !strings.Contains(least, " ") {
			return fmt.Errorf(textHarnessLeast, least)
		}
		return fmt.Errorf(textHarnessNewer, version.want, version.version)
	}
	if refused := refusedReport(err, "take it again"); refused != nil {
		return refused
	}
	text := refusedCall(err, server).Error()
	for _, end := range []string{codeUsed, textCodeUsedUp} {
		text = strings.ReplaceAll(text, end, "")
	}
	text = strings.TrimPrefix(text, "qory run: ")
	switch {
	case errors.As(err, &harness) && ofComputer(err):
		return stateFailed(errors.New(text))
	case errors.As(err, &harness):
		return fmt.Errorf(textHarnessBroken, strings.ReplaceAll(text, "\n", "\n  "))
	case errors.As(err, &reads):
		return fmt.Errorf(textReadsBroken, exports.Value(reads.target, false), withoutFixes(text))
	}
	return errors.New(text)
}

// harnessError is an error of the compose of the harness, and readsError one of the list of the
// run's repositories, whose target, a path such as acme/site, the take has checked.
type (
	harnessError struct{ error }
	readsError   struct {
		error
		target string
	}
)

func (e *harnessError) Unwrap() error { return e.error }
func (e *readsError) Unwrap() error   { return e.error }

// ofComputer reports whether err is one of this computer, such as a full disk, and not of the
// harness: a file that is missing is one of the harness, as in [composeError].
func ofComputer(err error) bool {
	var path *fs.PathError
	var link *os.LinkError
	return (errors.As(err, &path) || errors.As(err, &link)) && !errors.Is(err, fs.ErrNotExist)
}

// RunAPI is the client that reads the run API as the commands of the session do.
func (s *memberStart) RunAPI() (*http.Client, string, error) {
	now := s.calls.now.Load()
	_, base, err := now.run.RunAPI()
	return &http.Client{Transport: checkTransport{s.calls, base}}, base, err
}

// Dir is the folder of the run in the cache.
func (s *memberStart) Dir() string { return string(s.folder.RunDir(s.state.ID)) }

// Findings returns the body of the answer to a read of the findings.
func (s *memberStart) Findings(ctx context.Context) ([]byte, error) {
	return s.calls.now.Load().run.Findings(ctx)
}

// PostFindings sends body, and returns the body of the answer. Qory Apiary answers 404 where the
// other calls of a run that ended get run_ended.
func (s *memberStart) PostFindings(ctx context.Context, body []byte) ([]byte, error) {
	answer, err := s.calls.now.Load().run.PostFindings(ctx, body)
	var refusal *accesskey.Refusal
	if errors.As(err, &refusal) && refusal.Code == member.CodeNotFound {
		return nil, &accesskey.Refusal{Status: http.StatusConflict, Code: runapi.CodeRunEnded, From: accesskey.FromApiary}
	}
	return answer, err
}

// save is a step of the preparation that is done, with what the state of the run then has.
func (s *memberStart) save(step membersession.Step) error {
	// A session that goes on stays ready.
	if s.state.Step != membersession.StepReady {
		s.state.Step = step
	}
	if err := s.folder.Save(s.state); err != nil {
		return stateFailed(err)
	}
	return memberStop(step)
}

// prepare does the steps between the take and the workflow. The state of the run says which of
// them stay done: a session that was ready goes on, so its outputs that are not sent yet and the
// artifacts that it started with stay.
func (s *memberStart) prepare(ctx context.Context) (memberReady, error) {
	var none memberReady
	run := s.answer.Run
	code, err := codeRunOf(run.Documents)
	if err != nil {
		return none, err
	}
	if n := run.NextSession; n != nil && n.Next == contracts.NextSessionKindSession {
		if err := code.next(*n); err != nil {
			return none, err
		}
	}
	if code.refused != nil {
		return none, code.refused
	}
	s.code = code

	job.Step(ctx, stepWorkItem)
	if err := code.readWorkItem(ctx, s, time.Time{}); err != nil {
		return none, err
	}
	findings := newFindingsRun(s, code, run.RunID, func(line string) { fmt.Fprintln(s.log, line) })

	repositories, err := s.checkOut(ctx)
	if err != nil {
		return none, err
	}
	// A checkout that was somewhere else is a new start.
	goesOn := s.state.Step == membersession.StepReady
	if s.place.GitDir != "" {
		if err := s.ignoreQory(); err != nil {
			return none, err
		}
	}
	if err := s.save(membersession.StepCheckout); err != nil {
		return none, err
	}

	job.Step(ctx, stepHarness)
	in, home := s.homes()
	h, err := s.compose(ctx)
	if err != nil {
		return none, err
	}
	first, workflow, err := memberTexts(h, home, code.workflow)
	if err != nil {
		return none, err
	}

	startArtifacts := filepath.Join(in, startArtifactsDir)
	if _, err := os.Stat(filepath.Join(startArtifacts, "index.json")); !goesOn || err != nil {
		if _, err := launchSnapshot(ctx, s, in, h.snapshotPlans, code.writtenTypes()); err != nil {
			return none, err
		}
	}
	root := s.place.Root
	level := accessOf(code, h.workflows)
	w := &memberWork{memberStart: s, home: home, level: level, findings: findings}
	returned, err := w.mergeBefore(ctx)
	if err != nil {
		return none, err
	}
	if returned {
		return memberReady{home: home, text: fmt.Sprintf(textMergeBack, shownBaseOf(s.branch)) + "\n" + textDoneNext, work: w}, nil
	}
	findings.begin(s.pushedBases(), canPush(code, level, s.branch))
	// No hasBranch: [memberStart.ignoreQory] keeps the outbox out of the commits.
	outputs, err := prepareWriter(ctx, s.log, writerSetup{
		code: code, findings: findings, level: level, in: in, root: root, noRepository: !s.changesCheckout(), types: h.types, goesOn: goesOn,
	})
	if err != nil {
		return none, err
	}
	w.outputs = outputs
	if outputs == nil && !goesOn {
		// As prepareWriter does: a fault that a session before left is not one of this session.
		if err := clearOutbox(root, true); err != nil {
			return none, err
		}
	}
	if goesOn {
		w.restoreFindings()
	} else {
		findings.noteSession(ctx)
		w.noteFindings()
		w.dropEndNotes()
		s.state.Workflow, s.state.Began = code.workflow, time.Now()
	}
	if s.place.GitDir != "" {
		if err := s.ignoreFolders(); err != nil {
			return none, err
		}
	}
	if err := w.hooksBefore(ctx); err != nil {
		return none, err
	}
	steps, err := w.stepsBefore(ctx, startArtifacts)
	if err != nil {
		return none, err
	}
	rt, err := render.Lookup(s.runtime)
	if err != nil {
		return none, err
	}
	q, err := h.inputs(code, rt)
	if err != nil {
		return none, err
	}
	q.Workflow.Reviewers = h.res.ReviewersOf(code.workflow)
	q.RunID, q.Session, q.Repositories, q.StartArtifacts = run.RunID, run.Session, repositories, startArtifacts
	// Also in a session that stores nothing: the harness leaves its fault there.
	q.Outbox = outboxPath(root)
	if steps != nil {
		q.StepResults = steps.folder
	}
	if startsReviewers(h.workflows, code.workflow) {
		if err := w.reviewBefore(ctx, in, startArtifacts, goesOn, &q); err != nil {
			return none, err
		}
	}
	if p := s.state.Previous; p != nil {
		q.PreviousSession = &previousSession{Number: p.Session, Workflow: p.Workflow, State: "ran", MS: p.Took.Milliseconds()}
	}
	if s.pusher != nil && code.workflow == workflowConflicts {
		q.MergeStart = s.pusher.mergeStart()
	}
	noParsers, err := s.addParsers(ctx, level, &q)
	if err != nil {
		return none, err
	}
	w.hookInputs(&q)
	// Nothing goes at the end of the session: the home is in the cache.
	written, _, err := writeSessionInputs(ctx, sessionInputs{
		code: code, dispatched: true, in: in, home: home, qory: q, branch: s.branch, cwd: root,
		said: func(line string) { fmt.Fprintln(s.log, line) },
	})
	if err != nil {
		return none, err
	}

	w.inputs = written.agent
	if s.pusher != nil {
		s.pusher.ready(h, home, startArtifacts, written)
	}
	for _, f := range s.folders {
		if f.pusher != nil {
			f.pusher.ready(h, home, startArtifacts, written)
		}
	}

	api, err := s.calls.runAPI(s.calls.now.Load())
	if err != nil {
		return none, err
	}
	rules := memberRules{
		home: home, types: h.types, workflows: h.workflows, workflow: code.workflow, access: level, deliver: code.deliver,
		inputs: written.file, inputsData: written.checks, branch: s.branch, folder: root, review: w.reviewed(),
	}
	if steps != nil {
		rules.notMet = steps.notMet
	}
	if w.checks, err = rules.checks(api, filepath.Join(s.Dir(), pushChecksDir)); err != nil {
		return none, err
	}
	notes := append(s.keptWork(ctx), s.notes(goesOn)...)
	if noParsers != "" {
		notes = append(notes, noParsers)
	}
	s.state.Sources = s.sources.Commits()
	if err := s.save(membersession.StepReady); err != nil {
		return none, err
	}

	then := fmt.Sprintf(textThenFollow, workflow)
	if d := s.state.Done; d.Pushed != nil || d.End != nil {
		// The program was closed while qory did the work after the session.
		then = textThenDone
	}
	text := []string{fmt.Sprintf(textReadFirst, first), then, fmt.Sprintf(textInputsAt, filepath.Join(home, inputsFile))}
	taken, stage, _ := strings.Cut(takenText(s.answer), "\n")
	text = append(append([]string{taken}, text...), stage)
	if types := code.writtenTypes(); len(types) > 0 {
		text = append(text, fmt.Sprintf(textOutputs, strings.Join(types, ", ")))
	}
	switch c := s.state.Checkout; {
	case s.branch != nil:
		text = append(text, fmt.Sprintf(textOnBranch, shortText(s.branch.Ref)))
		for _, f := range s.folders {
			text = append(text, fmt.Sprintf(textFolderBranch, f.shown(), preparation.ShownPath(f.ref())))
		}
	case c != nil:
		text = append(text, fmt.Sprintf(textAtCommit, shownCommitID(c.Repository.Commit)))
	}
	if steps != nil && steps.log != "" {
		text = append(text, fmt.Sprintf(textStepsLogAt, steps.log))
	}
	return memberReady{home, w.checks.runAPICheck, strings.Join(append(text, notes...), "\n"), w}, nil
}

// memberStepsRan is what the steps before the session number left.
type memberStepsRan struct {
	*memberStepResults
	number int
	// workflow is the one whose steps they are, and commits those that they ran on, see [commitsIn].
	workflow string
	commits  []string
}

// commitsIn is the commit of each repository of branch, nil for no branch.
func commitsIn(branch *preparation.WorkBranch) (commits []string) {
	if branch != nil {
		for _, r := range branch.Repositories {
			commits = append(commits, r.Commit)
		}
	}
	return commits
}

// stepsBefore runs the steps that the workflow has before its session, see
// [memberSteps.runBefore], with the start artifacts in snapshot. A session that goes on in the
// same program keeps its results. The result is nil for a workflow without them.
func (w *memberWork) stepsBefore(ctx context.Context, snapshot string) (*memberStepResults, error) {
	before := w.harness.workflows[w.code.workflow].BeforeSession
	if before == nil {
		return nil, nil
	}
	if ran := w.calls.steps; ran != nil && ran.number == w.state.Session && w.state.Step == membersession.StepReady {
		return ran.memberStepResults, nil
	}
	commit := ""
	if w.state.Checkout != nil {
		commit = w.state.Checkout.Repository.Commit
	}
	ran, err := w.runSteps(ctx, w.code.workflow, w.branch, commit, snapshot)
	if err != nil {
		return nil, err
	}
	return ran.memberStepResults, nil
}

// runSteps runs the steps that workflow has before its session on branch, with the checkout at commit,
// and keeps their results.
func (w *memberWork) runSteps(ctx context.Context, workflow string, branch *preparation.WorkBranch, commit, snapshot string) (*memberStepsRan, error) {
	w.calls.steps = nil
	job.Step(ctx, stepLockedChecks)
	client, err := w.calls.runAPI(w.calls.now.Load())
	if err != nil {
		return nil, err
	}
	res, err := memberSteps{
		client: client, workflow: workflow, before: *w.harness.workflows[workflow].BeforeSession, snapshot: snapshot, plans: w.harness.snapshotPlans, written: w.code.writtenTypes(),
		home: w.home, checkout: w.place.Root, branch: branch, commit: commit, paths: memberPaths(w.place.Root), env: w.env, runtime: w.runtime,
		run: w.folder.RunDir(w.state.ID), number: w.state.Session, log: w.log,
	}.runBefore(ctx)
	if err != nil {
		return nil, err
	}
	w.calls.steps = &memberStepsRan{res, w.state.Session, workflow, commitsIn(branch)}
	return w.calls.steps, nil
}

// notes are what the member has to know of the checkout, once, before the session works in it.
func (s *memberStart) notes(goesOn bool) (notes []string) {
	if goesOn || s.state.Checkout == nil {
		return nil
	}
	if note := s.state.Checkout.Note; note != "" {
		notes, s.state.Checkout.Note = append(notes, note), ""
	}
	for _, f := range s.folders {
		if f.state.Note != "" {
			notes, f.state.Note = append(notes, f.in(errors.New(f.state.Note)).Error()), ""
		}
	}
	// git goes into no submodule at a switch, and git add -A would commit the older one.
	if _, submodules, err := s.place.Uncommitted(); err == nil && len(submodules) > 0 {
		notes = append(notes, fmt.Sprintf(textSubmodulesMoved, fileList(submodules)))
	}
	return notes
}

// changesCheckout reports whether the target of the run is the repository of the checkout: the
// take refused any other checkout.
func (s *memberStart) changesCheckout() bool {
	return s.answer.Run.Documents.Domain == softwareDomain && s.code.target.Path != "" && s.place.GitDir != ""
}

// checkOut brings the checkout to the branch of the work item and the read targets beside it,
// and returns the run's repositories. A run whose target is no repository has none, and one that
// clones its destinations in the session, as Explore does, leaves the checkout alone: when the
// harness is that of the target, only the files of the target version are fetched.
func (s *memberStart) checkOut(ctx context.Context) (repositories []string, err error) {
	s.files = filepath.Join(s.Dir(), memberTarget)
	if !s.changesCheckout() || s.code.clonesDestinations() {
		// The harness comes with the documents, and nothing of it from the checkout.
		if err := os.MkdirAll(s.files, 0o700); err != nil {
			return nil, stateFailed(err)
		}
		if s.changesCheckout() {
			if repositories, _, err = s.code.target.Repositories(s.code.target.System); err != nil {
				return nil, &readsError{err, s.code.target.Path}
			}
		}
		return repositories, nil
	}
	at := s.code.fetchTarget()
	// Without a target version, the run keeps the commit that its first session had.
	at.Version = cmp.Or(at.Version, s.state.Target)
	if repositories, _, err = at.Repositories(at.System); err != nil {
		return nil, &readsError{err, s.code.target.Path}
	}

	job.Step(ctx, stepCheckedOut)
	if s.code.fetchesTargetAlone() {
		return repositories, s.writeTarget(ctx, at)
	}
	own := make([]runapi.PushedEntry, 0, len(s.answer.Run.PushedCommits))
	for _, c := range s.answer.Run.PushedCommits {
		own = append(own, runapi.PushedEntry{
			System: c.System, Path: c.Path, Collection: c.Collection, WritePath: c.WritePath, Commit: c.Commit, RunID: c.RunID, Cancelled: c.Cancelled, At: c.At,
		})
	}
	if s.branch, err = s.code.readBranch(ctx, s, at.System, own, time.Time{}); err != nil {
		return nil, err
	}
	if err := s.switchTo(ctx, at); err != nil {
		return nil, err
	}
	if err := s.writeTarget(ctx, at); err != nil {
		return nil, err
	}
	if err := s.cloneReads(ctx, at.System, repositories[1:]); err != nil {
		return nil, err
	}
	if err := s.checkOutFolders(ctx, at); err != nil {
		return nil, err
	}
	if err := s.bringInBase(ctx); err != nil {
		return nil, err
	}
	return repositories, s.readFolders(ctx)
}

// workflowConflicts is the workflow that resolves the conflicts of the branch with its base.
const workflowConflicts = "resolve-conflicts"

// bringInBase brings the base of the work item's branch into the checkout, before the first
// workflow of a run, as beforeFirstSession of a run on a machine does. The merge goes out with the
// first push of the run, or in [memberWork.mergeBefore]. Until then each take merges again: someone
// can have pushed since. Before the workflow that resolves the conflicts of a later merge, it opens
// that merge. A session that goes on has both already.
func (s *memberStart) bringInBase(ctx context.Context) error {
	if s.branch == nil || !s.code.writes() {
		return nil
	}
	var err error
	if s.pusher, err = memberPusherOf(s); err != nil {
		return err
	}
	if err := s.folderPushers(); err != nil {
		return err
	}
	if s.state.Step == membersession.StepReady {
		return nil
	}
	c := s.state.Checkout
	if local, _ := s.mergeIsLocal(); s.answer.Run.Session == 1 && s.state.Done.Pushed == nil && (local || !c.Merged) {
		merged, err := s.mergeBases(ctx, "")
		if err != nil {
			return err
		}
		for _, f := range s.folders {
			f.state.Repository.Commit = f.now
			if !hasOwn(ctx, f.place, f.state.Repository, f.state.Push) {
				f.state.First = f.state.Repository.Commit
			}
			s.noteFolder(f)
		}
		// Not the commit at HEAD, which the member can have moved: only these are checked.
		c.Merged, c.Repository.Commit, s.branch.Repositories[0].Commit = true, merged, merged
		if err := s.save(membersession.StepFolder); err != nil {
			return err
		}
	}
	if s.code.workflow != workflowConflicts {
		return nil
	}
	if _, err = s.pusher.openMerge(ctx); err != nil {
		return err
	}
	return s.openFolderMerges(ctx)
}

// remote is the remote of the checkout that is the target at.
func (s *memberStart) remote(at preparation.Target) (preparation.MemberRemote, error) {
	from, ok := preparation.FittingRemote(s.remotes, at.System, at.Path)
	if !ok {
		return from, fmt.Errorf(textWrongFolder, shortText(at.Path), s.answer.WorkItem.Number)
	}
	return from, nil
}

// writeTarget sets s.files to the files of the version of at, and fetches them unless they are
// there, as they are after a switch.
func (s *memberStart) writeTarget(ctx context.Context, at preparation.Target) error {
	trees := s.files
	s.files = filepath.Join(trees, cmp.Or(strings.ToLower(at.Version), s.state.Target))
	if _, err := os.Stat(s.files); err == nil && s.files != trees {
		return nil
	}
	from, err := s.remote(at)
	if err != nil {
		return err
	}
	target, err := preparation.TargetAsMember(ctx, s.place, from, s.dir, s.Dir(), trees, at)
	if err != nil {
		return err
	}
	s.files, s.state.Target = filepath.Join(trees, target), target
	return s.save(membersession.StepFolder)
}

// switchTo switches the checkout to the branch of s for the target at, and writes the files of its
// version, unless the checkout is where the state of the run says. An open merge is no change that
// stops it then: the workflow resolve-conflicts starts with one. When the member left the branch
// of the run, they go back to it, since it has the commits of the agent. After any other switch
// the session starts again.
func (s *memberStart) switchTo(ctx context.Context, at preparation.Target) error {
	ref := ""
	if s.branch != nil {
		ref = s.branch.Ref
	}
	c := s.state.Checkout
	if c != nil && c.Branch == ref {
		head, there := preparation.MemberCheckoutAt(ctx, s.place, s.dir, ref, c.Repository.Commit)
		again, err := false, error(nil)
		if there {
			if again, err = s.switchesAgain(ctx, s.place, c.Repository, head, s.state.Push, filepath.Join(s.files, s.state.Target)); err != nil {
				return err
			}
		}
		if there && !again {
			// The commits since are of the sessions before, unless this one started.
			if s.state.Step != membersession.StepReady {
				s.startAt(ctx)
			}
			if s.branch != nil {
				s.branch.Base, s.branch.Repositories = c.Base, []preparation.WorkRepository{c.Repository}
			}
			return nil
		}
		if ref != "" && !there && preparation.MemberBranchHas(ctx, s.place, s.dir, ref, c.Repository.Commit) {
			return fmt.Errorf(textSwitchBack, shellQuote(preparation.ShownPath(ref)))
		}
	}
	if err := committed(s.place); err != nil {
		return err
	}
	from, err := s.remote(at)
	if err != nil {
		return err
	}
	at.Branch = s.branch
	r, target, note, err := preparation.SwitchAsMember(ctx, s.place, from, s.dir, s.Dir(), s.files, at, func(target string) (bool, error) {
		job.Step(ctx, stepHarness)
		defer job.Step(ctx, stepCheckedOut)
		return s.sessionPushes(ctx, filepath.Join(s.files, target))
	})
	if err != nil {
		return err
	}
	old := c
	c = &membersession.Checkout{Repository: r, Branch: ref, Note: note}
	if s.branch != nil {
		c.Base = s.branch.Base
	}
	c.Checked = checkedStart(r, c.Base)
	if old != nil {
		c.Checked, c.Reads = cmp.Or(old.Checked, c.Checked), old.Reads
	}
	s.state.Checkout, s.state.Target, s.state.Step, s.state.Done = c, target, membersession.StepFolder, membersession.Done{}
	return s.save(membersession.StepFolder)
}

// switchesAgain reports whether the take switches to the branch of r at place again, as a new one
// does: before a first workflow that pushes nothing, head can have commits of the member since the
// switch, which no check saw. The switch refuses them until they are at the server. files are those of
// the target version.
func (s *memberStart) switchesAgain(ctx context.Context, place checkout.Place, r preparation.WorkRepository, head string, last membersession.Push, files string) (bool, error) {
	r.Commit = head
	if s.branch == nil || s.answer.Run.Session != 1 || s.state.Step == membersession.StepReady || s.state.Done.Pushed != nil || !hasOwn(ctx, place, r, last) {
		return false, nil
	}
	pushes, err := s.sessionPushes(ctx, files)
	return !pushes, err
}

// checkedStart is the commit of r at the take when it needs no suite: the branch, which meets its
// base at base, has no commit of its own. It is "" for one that has, which no suite here ran on.
func checkedStart(r preparation.WorkRepository, base *preparation.BranchBase) string {
	if base == nil || base.Commit != r.Commit {
		return ""
	}
	return r.Commit
}

// startAt makes the commit at HEAD the one that the session starts at.
func (s *memberStart) startAt(ctx context.Context) {
	c := s.state.Checkout
	if head, there := preparation.MemberCheckoutAt(ctx, s.place, s.dir, c.Branch, c.Repository.Commit); there {
		c.Repository.Commit = head
		if s.branch != nil && len(s.branch.Repositories) > 0 {
			s.branch.Repositories[0].Commit = head
		}
	}
}

// ignoreQory has git leave out .qory with a file in it, and not with the member's exclude file,
// which all their worktrees share. A file that is there stays.
func (s *memberStart) ignoreQory() error {
	qory, err := s.openQory()
	if err != nil {
		return err
	}
	defer qory.Close()
	if _, err := qory.Lstat(".gitignore"); err == nil {
		return nil
	}
	if err := ignoreAll(qory); err != nil {
		return stateFailed(err)
	}
	return nil
}

// ignoreFolders has git leave out the outbox, the read targets and the folders of the change
// requests, which the file of the project in .qory may not do: a commit of the agent never has them.
func (s *memberStart) ignoreFolders() error {
	qory, err := s.openQory()
	if err != nil {
		return err
	}
	defer qory.Close()
	names := []string{path.Base(outboxRel), path.Base(preparation.Repositories)}
	if len(s.folders) > 0 {
		names = append(names, path.Base(preparation.ChangeRequests))
	}
	for _, name := range names {
		dir, err := filecall.OpenDir(qory, name, true)
		if err == nil {
			err = ignoreAll(dir)
			dir.Close()
		}
		if err != nil {
			return stateFailed(err)
		}
	}
	return nil
}

// ignoreAll has git leave out each file in dir.
func ignoreAll(dir *os.Root) error {
	return filecall.Put(dir, ".gitignore", func(w io.Writer) error { _, err := io.WriteString(w, "*\n"); return err })
}

// openQory opens .qory of the checkout, through no link.
func (s *memberStart) openQory() (*os.Root, error) {
	root, err := os.OpenRoot(s.place.Root)
	if err != nil {
		return nil, stateFailed(err)
	}
	defer root.Close()
	qory, err := filecall.OpenDir(root, checkout.Dir, true)
	if err != nil {
		return nil, stateFailed(err)
	}
	return qory, nil
}

// cloneReads clones the read targets at paths on system with the member's git, as
// [cloneDestinations] does, into the cache, and puts a copy of each into .qory/repositories. The
// agent can write there, so git makes no clone there, and the commits come from the cache.
func (s *memberStart) cloneReads(ctx context.Context, system string, paths []string) error {
	if len(paths) == 0 {
		return nil
	}
	job.Step(ctx, stepReads)
	s.calls.cloning.Lock()
	defer s.calls.cloning.Unlock()
	root := s.folder.Clones(s.state.ID)
	record, clones, err := openRecord(root)
	if err != nil {
		return stateFailed(err)
	}
	defer record.Close()
	defer clones.Close()
	qory, err := s.openQory()
	if err != nil {
		return err
	}
	defer qory.Close()
	to, err := filecall.OpenDir(qory, filepath.Base(preparation.Repositories), true)
	if err != nil {
		return stateFailed(err)
	}
	defer to.Close()
	for _, path := range paths {
		rel := filepath.Join(system, filepath.FromSlash(path))
		c := clone{id: path, system: system, path: path, dir: filepath.Join(root, rel), rel: rel}
		if !cloned(clones, c) {
			if err := cloneInto(ctx, clones, c, forReads); err != nil {
				return err
			}
		}
		commit, err := preparation.CloneHead(ctx, c.dir)
		if err != nil {
			return stateFailed(err)
		}
		if s.branch != nil {
			s.branch.Repositories = append(s.branch.Repositories, preparation.WorkRepository{
				Path: path, Dir: preparation.Repositories + "/" + path, Commit: commit, Start: commit, ReadOnly: true,
			})
		}
		if s.state.Checkout.Reads && folders(to, filepath.FromSlash(path), false) == nil {
			continue
		}
		if err := placeClone(c.dir, to, filepath.FromSlash(path)); err != nil {
			return stateFailed(err)
		}
	}
	if s.state.Checkout.Reads {
		return nil
	}
	s.state.Checkout.Reads = true
	return s.save(membersession.StepFolder)
}

// forReads is [byMember] for the read targets of a run.
var forReads = cloner{preparation.CloneAsMember, func(d clone, err error) error {
	if errors.Is(err, preparation.ErrCloneTime) {
		return fmt.Errorf(textReadSlow, d.system, d.path)
	}
	return fmt.Errorf(textReadSignIn, d.system, d.path)
}}

// placeClone copies the folder from to rel in to, in place of what is there. Nothing it does
// leaves to, whatever links the agent makes.
func placeClone(from string, to *os.Root, rel string) error {
	if parent := filepath.Dir(rel); parent != "." {
		if err := folders(to, parent, true); err != nil {
			return err
		}
	}
	if err := to.RemoveAll(rel); err != nil {
		return err
	}
	return filepath.WalkDir(from, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		sub, err := filepath.Rel(from, path)
		if err != nil {
			return err
		}
		at := filepath.Join(rel, sub)
		info, err := d.Info()
		if err != nil {
			return err
		}
		switch {
		case d.IsDir():
			return to.Mkdir(at, 0o700)
		case info.Mode()&fs.ModeSymlink != 0:
			target, err := os.Readlink(path)
			if err != nil {
				return err
			}
			return to.Symlink(target, at)
		}
		in, err := os.Open(path)
		if err != nil {
			return err
		}
		defer in.Close()
		out, err := to.OpenFile(at, os.O_WRONLY|os.O_CREATE|os.O_EXCL, info.Mode().Perm())
		if err != nil {
			return err
		}
		_, err = io.Copy(out, in)
		return errors.Join(err, out.Close())
	})
}

// homes are the folder of the session's inputs and that of its composed home.
func (s *memberStart) homes() (in, home string) {
	return filepath.Join(s.Dir(), memberInputs), filepath.Join(s.Dir(), memberHome)
}

// sessionPushes reports whether the session pushes its branch, with the harness composed from files:
// the take asks it before it goes on with commits of the member. It is an error for a harness that
// lacks the texts of the session, so that the take stops before it changes the checkout.
func (s *memberStart) sessionPushes(ctx context.Context, files string) (bool, error) {
	before := s.files
	s.files = files
	h, err := s.compose(ctx)
	s.files = before
	if err != nil {
		return false, err
	}
	_, home := s.homes()
	_, _, err = memberTexts(h, home, s.code.workflow)
	return err == nil && canPush(s.code, accessOf(s.code, h.workflows), s.branch), err
}

// compose composes the harness of the session into its home, in the form for a program that did not
// start with it. The harness is that of the documents, or the one of the target version. Each
// compose of the run takes the commits of the first session that was ready. A take composes once.
//
// shortcut: a module at a path in a read target is not found, since those are no part of the
// target version; compose from a folder with both when a harness has one.
func (s *memberStart) compose(ctx context.Context) (*workflowHarness, error) {
	if s.harness != nil {
		return s.harness, nil
	}
	code, root := s.code, s.files
	in, home := s.homes()
	if err := errors.Join(os.MkdirAll(in, 0o700), removeSessionInputs(in, home)); err != nil {
		return nil, stateFailed(err)
	}
	s.sources = source.MemoOf(s.state.Sources)
	o := composeOptions{
		root: root, plain: true, alone: true, fromCode: true, shapesAdded: true, hidden: code.hidden, ctx: ctx, memo: s.sources,
		// The name of a harness that sets none.
		launched: &report.Report{Stack: cmp.Or(code.target.Path, "harness")},
		git:      &source.Git{Named: code.named, AsPerson: true, Fetching: maskQuery},

		hookHomes: &hookHomesOf{workflow: code.workflow, under: s.Dir(), number: s.state.Session, plain: true},
	}
	if code.harness != nil {
		err := os.Remove(filepath.Join(s.Dir(), harnessFile))
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return nil, stateFailed(err)
		}
		if o.file, err = code.writeHarness(s.Dir()); err != nil {
			return nil, err
		}
		o.fromDocuments = true
	}
	if err := code.noHarness(root); err != nil {
		return nil, &harnessError{err}
	}
	var lines bytes.Buffer
	h, err := composeWorkflow(&lines, workflowCompose{
		options: o, at: places{root: s.place.Root, home: home, report: reportFor(home)}, runtime: s.runtime, code: code, dispatched: true,
	})
	_, _ = lines.WriteTo(s.log)
	if err != nil {
		return nil, &harnessError{err}
	}
	s.harness = h
	return h, nil
}

// memberTexts are the paths of the two texts that the agent follows: the one for a session of a
// member, and that of the workflow.
func memberTexts(h *workflowHarness, home, workflow string) (first, then string, err error) {
	at := render.Addresses(entryKeys(h.rep), h.rep.Bind, render.PathsIn(home), nil)
	if first = at["skills"][memberSkill]; first == "" {
		return "", "", errors.New(textHarnessOld)
	}
	for _, entry := range stack.WorkflowEntries(workflow) {
		if then = cmp.Or(at["skills"][entry], at["commands"][entry]); then != "" {
			return first, then, nil
		}
	}
	return "", "", fmt.Errorf(textHarnessBroken, fmt.Sprintf(textNoWorkflow, shortText(workflow)))
}

var _ runCalls = (*memberStart)(nil)
