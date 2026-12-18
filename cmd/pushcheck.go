package cmd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/qoryai/forager/link"
	"github.com/qoryai/forager/session"
	"github.com/qoryai/forager/wall"

	"github.com/qoryai/qory/internal/compose"
	"github.com/qoryai/qory/internal/config"
	"github.com/qoryai/qory/internal/exports"
	"github.com/qoryai/qory/internal/hookrun"
	"github.com/qoryai/qory/internal/preparation"
	"github.com/qoryai/qory/internal/provisioner"
	"github.com/qoryai/qory/internal/pushcheck"
	"github.com/qoryai/qory/internal/runapi"
	"github.com/qoryai/qory/internal/secretmask"
)

// textNotChecked is the cause in [textNotStored] of a version of the push step that did
// not pass its push check.
const textNotChecked = "the version did not pass the check for %s"

// The texts of qory run for its push checks. The load's errors start with their fix, alone
// in the first line, and the cause follows on an indented line;
// textCheckNotFinished is the status line of a push whose check returned an error.
const (
	textChecksNoWall     = "Set wall.adapter to docker, and run again.\n  The push checks of %s run in containers of the docker wall alone."
	textChecksNoRunAPI   = "Open the run through a gateway that sends the run API address, and run again.\n  The push checks read the artifacts through the run API, which failed: %s."
	textChecksBadRunAPI  = "Update the run's gateway, and run again.\n  The run API address that the gateway sent is not one the push checks can use: %s."
	textChecksEngine     = "Switch the engine back to the one the run started on, and run again.\n  The push checks would run on the engine %s, and the run's containers are on the engine %s."
	textChecksNoFolder   = "Check the folder of the push checks' files, and run again.\n  The folder is %s, and making it failed: %s."
	textChecksBadImage   = "Set wall.image or --image to an image reference, and run again.\n  Push checks cannot start from %s. A reference starts with a letter or a digit and has only letters, digits, and . _ / : @ -."
	textChecksNoImage    = "Pull the wall's default image onto this machine, and run again.\n  Push checks run in it, and the engine does not have the image %s."
	textChecksNoRuntime  = "Install the container runtime on the engine, and run again.\n  The push checks' container runs under the runtime %s, and the engine does not have it."
	textChecksBadRuntime = "Fix the runtime name in wall.images, and run again.\n  The push checks' container runs under the runtime %s, and Docker accepts no runtime name with a \"/\"."
	textChecksNotSet     = "Run again.\n  Turning on the push checks for the POSTs from behind the wall failed, so the run stopped before the setup: %s."
	textCheckNotFinished = "the check before a push did not finish, and the push was not stored (503 " + runapi.CodePushCheckUnavailable + "): %s"
)

// The errors of [runPushChecks.load] and [runPushChecks.set] for a run from a run code.
// The code is used by then, so the run starts again only from the new run code that taking
// the work item in again makes. That run opens on the engine selected at its start, so
// switching the engine back does not help this one.
const (
	textChecksNoWallFromCode     = "Set wall.adapter to docker, then take the work item in again in Qory Apiary.\n  The push checks of %s run in containers of the docker wall alone" + codeUsed
	textChecksNoRunAPIFromCode   = "Take the work item in again in Qory Apiary, through a gateway that sends the run API address.\n  The push checks read the artifacts through the run API, which failed: %s" + codeUsed
	textChecksBadRunAPIFromCode  = "Update the run's gateway, then take the work item in again in Qory Apiary.\n  The run API address that the gateway sent is not one the push checks can use: %s" + codeUsed
	textChecksEngineFromCode     = "Take the work item in again in Qory Apiary, and do not switch the engine while that run starts.\n  The push checks would run on the engine %s, and the run's containers are on the engine %s" + codeUsed
	textChecksNoFolderFromCode   = "Check the folder of the push checks' files, then take the work item in again in Qory Apiary.\n  The folder is %s, and making it failed: %s" + codeUsed
	textChecksBadImageFromCode   = "Set wall.image or --image to an image reference, then take the work item in again in Qory Apiary.\n  Push checks cannot start from %s" + codeUsed
	textChecksNoDefaultFromCode  = "Set wall.image in forager.yaml, then take the work item in again in Qory Apiary.\n  Push checks run in the wall's default image" + codeUsed
	textChecksNoImageFromCode    = "Pull the wall's default image, then take the work item in again in Qory Apiary.\n  Push checks run in it, and the engine does not have the image %s" + codeUsed
	textChecksNoRuntimeFromCode  = "Install the container runtime, then take the work item in again in Qory Apiary.\n  The push checks' container runs under the runtime %s, and the engine does not have it" + codeUsed
	textChecksBadRuntimeFromCode = "Fix the runtime name in wall.images, then take the work item in again in Qory Apiary.\n  The push checks' container runs under the runtime %s, and Docker accepts no runtime name with a \"/\"" + codeUsed
	textChecksNotSetFromCode     = "Take the work item in again in Qory Apiary.\n  Turning on the push checks for the POSTs from behind the wall failed, so the run stopped before the setup: %s" + codeUsed
	textChecksUnreadFromCode     = "Take the work item in again in Qory Apiary, so that the new run composes the harness again.\n  The push checks in %s could not be read: %s" + codeUsed
)

// checksStop is the error of a line that stops a run with push checks, with args in it:
// text, or textFromCode for a run from a run code, fromCode.
func checksStop(fromCode bool, text, textFromCode string, args ...any) error {
	if fromCode {
		text = textFromCode
	}
	return fmt.Errorf(text, args...)
}

// The folder in the run directory that holds the temporary folders of the run's push
// checks, and the label, NAME=value, that the wall removes the run's containers by,
// followed by the run's id, as Forager's wall has it.
const (
	pushChecksDir = "push-checks"
	runLabel      = "dev.qory.run="
)

// engineSelectWait is how long the selection of the push checks' engine may take.
const engineSelectWait = 30 * time.Second

// loadPushChecks reads the push checks of a home; tests replace it.
var loadPushChecks = pushcheck.Load

// runPushChecks is the push checks of a walled run, from the home qory run composed for
// it: [runPushChecks.runAPICheck] checks each POST of the run API from behind the wall,
// once [runPushChecks.set] turned it on, and [runPushChecks.check] the push step's
// version. In a run whose home has no push check, nothing is checked.
type runPushChecks struct {
	mu      sync.Mutex
	checker *pushcheck.Checker
	// report writes one status line of qory run, masked; nil writes none.
	report func(string)
	// fromCode is whether the run comes from a run code: its load and set errors are the
	// lines of [checksStop] for such a run.
	fromCode bool
	// inputs is the path of the run's inputs.json, which the check gets, see
	// [pushcheck.Checker.Inputs]; "" until [runPushChecks.setInputs]. inputsData is that
	// file with the run's inputs as they came, see [pushcheck.Checker.InputsData].
	inputs     string
	inputsData []byte
	// dispatched is whether the run was given a run code or a run key, and not a person's
	// run that got its run key through via: until such a run hands its session 1's inputs
	// to the checks with [runPushChecks.setInputs], [runPushChecks.runAPICheck] refuses
	// every POST.
	dispatched bool
	// scope is the push step's scope check, see [runPushChecks.scopeCheck].
	scope runScope
	// verdicts is whether the check limits the verdicts of each session, see
	// [runPushChecks.limitVerdicts]. running is whether a session is joining the run, and
	// mode is how the verdicts of that session are limited, see [runPushChecks.joining];
	// [joinHook] refuses every POST, with or without verdicts.
	// reviewed is the head that a review session reviews, nil for any other session, and
	// workflow the workflow of the session that joins, "" between sessions, which each
	// check of the checker gets, see [pushcheck.Checker.Workflow].
	// They are separate from scope, which follows the session that pushes. mu guards all
	// five.
	verdicts, running bool
	mode              joinMode
	reviewed          *reviewedHead
	workflow          string
	// hooks are the numbers of every hook session of the run so far, see
	// [runPushChecks.joiningHook]. mu guards them.
	hooks []int
	// types are the artifact types of the latest session's composed process.yaml, which
	// [pushcheck.FilledMember] reads the members that qory fills from. mu guards it.
	types []exports.ProcessType
	// locks is the session whose lock types the push check reads a clone of the commit
	// for, see [runPushChecks.lockClone]. mu guards it.
	locks lockSession
	// withheld are the types that the session that joins next may not push, see
	// [withheldTypes], and withholdsAny is [withholdsAny] of its stack. mu guards them.
	withheld     []pushcheck.Withheld
	withholdsAny bool
	// notMet is qory's judgement of the criteria from the results of the steps before
	// session 1, see [notMetCriteria] and [pushcheck.VerificationAboveSteps]; nil for a run
	// with no steps. mu guards it.
	notMet map[string]string
}

// setNotMet keeps notMet, qory's judgement of the criteria from the step results, for the
// check of each verification that a session of the run pushes.
func (p *runPushChecks) setNotMet(notMet map[string]string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.notMet = notMet
}

// setTypes sets the artifact types of the session that the next POST follows, see
// [runPushChecks.runAPICheck].
func (p *runPushChecks) setTypes(types []exports.ProcessType) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.types = types
}

// marksFill reports whether a type of the latest session marks a member that qory fills,
// so the check of each POST has a [pushcheck.FilledMember] rule to apply.
func (p *runPushChecks) marksFill() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.ContainsFunc(p.types, func(t exports.ProcessType) bool { return len(t.Marks) > 0 })
}

// limitVerdicts makes [runPushChecks.runAPICheck] apply [pushcheck.SessionVerdict] or
// [pushcheck.ReviewVerdict] to each POST, by the mode of the session that is running, and
// [pushcheck.NoSessionVerdict] while no session runs. Call it before [runPushChecks.set],
// and set the check with always, since the verdict rule needs no checker.
func (p *runPushChecks) limitVerdicts() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.verdicts = true
}

// joinMode is how a session that joins the run may record its verdict.
type joinMode int

const (
	// joinNone is a session whose workflow does not judge: it records escalate or no
	// verdict, since a later workflow of the stage judges the work. It is the zero value.
	joinNone joinMode = iota
	// joinJudges is a session that judges the work: it records any verdict.
	joinJudges
	// joinReviews is a review session: it records changes-requested, escalate or no
	// verdict, and qory sends passed after the round. It may record passed too when the
	// head it reviews already had the last passed review, see [reviewedHead.hadPassed].
	joinReviews
	// joinHook is the session of an agent hook: it writes its findings to a report file,
	// and [runPushChecks.runAPICheck] refuses each of its POSTs with
	// [pushcheck.HookSessionPost]. [runPushChecks.joiningHook] sets it, and [joinModeOf]
	// never gives it.
	joinHook
)

// joinModeOf is the mode of a session whose workflow judges the work when judges is true,
// see [workflowJudges], and that joins as a review join when review is true. A workflow
// with judges false is [joinNone], whether or not it joins as a review join.
func joinModeOf(judges, review bool) joinMode {
	switch {
	case !judges:
		return joinNone
	case review:
		return joinReviews
	}
	return joinJudges
}

// joining records that a session of workflow, "" for none, joins the run, with the mode,
// see [joinModeOf], and for a review session the head that it reviews, nil for none; call
// it right before the join, and [runPushChecks.joined] as soon as the join returns, with
// any result.
func (p *runPushChecks) joining(mode joinMode, reviewed *reviewedHead, workflow string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.running, p.mode, p.reviewed, p.workflow = true, mode, reviewed, workflow
}

// joiningHook records that hook session n, the session of an agent hook, joins the run in
// [joinHook]; call it right before the join, and [runPushChecks.joined] as soon as the
// join returns, with any result. The number stays after the join, so a POST of that
// session that Forager checks later is refused too, see [runPushChecks.fromHook].
func (p *runPushChecks) joiningHook(n int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.running, p.mode, p.reviewed = true, joinHook, nil
	p.hooks = append(p.hooks, n)
}

// fromHook reports whether req comes from a hook session: one is joining the run, or req
// carries the number of a hook session of the run in its [link.QorySessionHeader]. Forager
// may check a POST after the session that sent it ended, see [pushcheck.NoSessionVerdict].
func (p *runPushChecks) fromHook(req session.RunAPIRequest) bool {
	n, ok := sessionNumber(req.Header.Values(link.QorySessionHeader))
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.mode == joinHook || ok && slices.Contains(p.hooks, n)
}

// joined records that no session runs.
func (p *runPushChecks) joined() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.running, p.mode, p.reviewed, p.workflow = false, joinNone, nil, ""
}

// verdictRefusal is the refusal of a POST by the verdict rule, nil for a POST that passes.
// A run that has no such rule refuses only a POST of /verdict or /artifacts that cannot be
// read in one way, see [pushcheck.ReadableVerdict]. A POST of a review session that its
// rule refuses, and
// that the rule of a head that had passed allows, passes when [reviewedHead.hadPassed]
// reads that at ctx; any other POST is not read against the work item.
func (p *runPushChecks) verdictRefusal(ctx context.Context, req session.RunAPIRequest) *session.RunAPIRefusal {
	p.mu.Lock()
	verdicts, running, mode, reviewed := p.verdicts, p.running, p.mode, p.reviewed
	p.mu.Unlock()
	switch {
	case !verdicts:
		return pushcheck.ReadableVerdict(req)
	case !running:
		return pushcheck.NoSessionVerdict(req)
	case mode == joinReviews:
		refusal := pushcheck.ReviewVerdict(req, false)
		if refusal != nil && pushcheck.ReviewVerdict(req, true) == nil && reviewed.hadPassed(ctx) {
			return nil
		}
		return refusal
	}
	return pushcheck.SessionVerdict(mode == joinJudges, req)
}

// reviewedHead is the head that a review session reviews: head is the commit that qory
// copied for the session, as its work branch records it, checkout the folder whose .git
// has that commit, workflow the session's workflow, and client the run API's client.
type reviewedHead struct {
	head, checkout, workflow string
	client                   *runapi.Client
}

// hadPassed reports whether the work item's newest verdict, read now, is passed, from a
// session of the same workflow whose draft version is r.head, in the work item's current
// stage, as [stageOf] reads it from the same response, and the checkout's HEAD is still
// r.head. It is false for a nil r, an empty workflow, no client, a value it cannot read,
// a draft_version, workflow or stage that is absent, null or not a string, and any value
// that differs. The checkout's HEAD is never empty, so an empty r.head differs from it.
func (r *reviewedHead) hadPassed(ctx context.Context) bool {
	if r == nil || r.workflow == "" || r.client == nil {
		return false
	}
	if head, err := hookrun.Head(r.checkout); err != nil || head != r.head {
		return false
	}
	snapshot, err := r.client.WorkItem(ctx)
	if err != nil || snapshot.Verdict == nil || snapshot.Verdict.Verdict != runapi.VerdictPassed {
		return false
	}
	now, ok := stageOf(snapshot)
	var draft, workflow, stage *string
	if !ok || json.Unmarshal(snapshot.Verdict.DraftVersion, &draft) != nil ||
		json.Unmarshal(snapshot.Verdict.Workflow, &workflow) != nil || json.Unmarshal(snapshot.Verdict.Stage, &stage) != nil {
		return false
	}
	return draft != nil && *draft == r.head && workflow != nil && *workflow == r.workflow &&
		stage != nil && *stage == now.id
}

// current is the checker, nil before the load or for a home with no push check.
func (p *runPushChecks) current() *pushcheck.Checker {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.checker
}

// forPush is a copy of the checker, nil when [runPushChecks.current] is, with the workflow
// of the session that runs as the push arrives, see [runPushChecks.joining]. The copy is
// made under mu, so [runPushChecks.joined] does not change it during the check.
func (p *runPushChecks) forPush() *pushcheck.Checker {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.checker == nil {
		return nil
	}
	c := *p.checker
	c.Workflow = p.workflow
	return &c
}

// set turns on the check of each POST of the run API from behind the wall of run, with
// [runPushChecks.runAPICheck], when the load found push checks or always is true; with
// neither, it sets no check. Forager sets no check once a join passed its checks, so a run
// of several sessions with a run API, see [hasRunAPI], sets it with always, and a later
// session's checks turn on in [runPushChecks.next]; until then the check applies only its
// other rules, and in a dispatched run it refuses every POST before session 1's inputs, see
// [runPushChecks.runAPICheck]. Forager's SetRunAPICheck fails for a run with no run API,
// so such a run sets no check without push checks. Call it after the load and before the
// run's setup, its first step and its join.
func (p *runPushChecks) set(run openedRun, always bool) error {
	if p.current() == nil && !always {
		return nil
	}
	if err := run.SetRunAPICheck(p.runAPICheck); err != nil {
		return checksStop(p.fromCode, textChecksNotSet, textChecksNotSetFromCode, strings.TrimSuffix(shownError(err), "."))
	}
	return nil
}

// runAPICheck is the check of each POST for [session.Run.SetRunAPICheck]: the refusal of
// [pushcheck.HookSessionPost] for every POST of a hook session, see [runPushChecks.fromHook],
// the refusal of [pushcheck.BeforeInputs] for every POST of a dispatched run before its
// session 1's inputs are handed to the checks, the verdict rule, see
// [runPushChecks.limitVerdicts], the rule of the types that the session may not push, see
// [withheldTypes], the rule of the members that qory fills, see [pushcheck.FilledMember],
// which applies in every run, the rule of the step results, see
// [pushcheck.VerificationAboveStepsPost], then [pushcheck.Checker.RunAPICheck] of the
// run's checker, which a run with no checker lacks. Forager writes no line for the
// checker's error, so qory run writes it as a status line.
func (p *runPushChecks) runAPICheck(ctx context.Context, req session.RunAPIRequest) (*session.RunAPIRefusal, error) {
	// A hook session writes its findings to a report file and stores nothing through the
	// run API, whatever the path and body of its POST.
	if p.fromHook(req) {
		return pushcheck.HookSessionPost(), nil
	}
	// A dispatched run's checks read the session's inputs, which qory writes after session
	// 1's setup and before its join. Forager answers 403 run_api_no_session to every POST
	// that no running session sent, so a POST before session 1's join, such as one of a
	// setup command, does not reach this check; the rule makes sure that such a POST
	// stores nothing all the same. Only setInputs sets p.inputs, and it is never "" again,
	// so the rule ends with session 1's inputs; a person's run has no such rule.
	p.mu.Lock()
	waiting := p.dispatched && p.inputs == ""
	p.mu.Unlock()
	if waiting {
		return pushcheck.BeforeInputs(), nil
	}
	if refusal := p.verdictRefusal(ctx, req); refusal != nil {
		return refusal, nil
	}
	p.mu.Lock()
	types, withheld, notMet := p.types, p.withheld, p.notMet
	p.mu.Unlock()
	if refusal := pushcheck.WithheldPush(withheld, req); refusal != nil {
		return refusal, nil
	}
	if refusal := pushcheck.FilledMember(types, req); refusal != nil {
		return refusal, nil
	}
	if refusal := pushcheck.VerificationAboveStepsPost(notMet, req); refusal != nil {
		return refusal, nil
	}
	c := p.forPush()
	if c == nil {
		return nil, nil
	}
	refusal, err := c.RunAPICheck(ctx, req)
	// report is qory run's status line, which masks the run's secrets.
	if err != nil && p.report != nil {
		p.report(fmt.Sprintf(textCheckNotFinished, shownError(err)))
	}
	return refusal, err
}

// check is [pushcheck.Checker.Check] of the run's checker, after the rule of the types
// that the session may not push, see [withheldTypes], and the rule of the step results,
// see [pushcheck.VerificationAboveSteps], which apply with no checker too.
func (p *runPushChecks) check(ctx context.Context, artifactType string, files []pushcheck.File) (*pushcheck.Failure, error) {
	p.mu.Lock()
	withheld, notMet := p.withheld, p.notMet
	p.mu.Unlock()
	if f := pushcheck.WithheldType(withheld, artifactType); f != nil {
		return f, nil
	}
	if f := pushcheck.VerificationAboveSteps(notMet, artifactType, files); f != nil {
		return f, nil
	}
	c := p.forPush()
	if c == nil {
		return nil, nil
	}
	return c.Check(ctx, artifactType, files)
}

// load reads the push checks of home, the home qory run composed for the run runID,
// which the wall of spec mounts read-only at that path. The checks run in a container
// from the wall's default image, see [checkImage], on the engine of the wall, as the
// run's user, with the wall's limits and the run's label, and read the artifacts through
// the run's run API on this machine. A run whose engine does not have the wall's default
// image, or the container runtime that the checks run under, see [checkRuntime], stops
// here, before the setup and the agent. Their temporary folders are in a
// folder of the run directory, which done removes. A home with no push check, and a run
// with no control plane, controlPlane false, load nothing. An error starts with its fix.
func (p *runPushChecks) load(ctx context.Context, run openedRun, home, runID string, spec *runSpec, controlPlane bool) (done func(), err error) {
	checker, err := pushChecker(ctx, run, home, runID, spec, controlPlane, p.fromCode)
	if err != nil || checker == nil {
		return func() {}, err
	}
	checker.Inputs, checker.InputsData = p.inputs, p.inputsData
	checker.Clone = p.lockClone
	p.mu.Lock()
	defer p.mu.Unlock()
	p.checker = checker
	return func() { os.RemoveAll(checker.Dir) }, nil
}

// next makes the checks follow a later session of the run, whose home qory run composed
// again at home, after [runPushChecks.load] and [runPushChecks.set] ran for session 1: the
// checker reads the push checks of that home and the session's inputs.json, which
// [runPushChecks.inputs] and [runPushChecks.inputsData] have by now. No session runs in
// between, so no check reads the checker while it changes. A run whose session 1 loaded no
// checker loads one here: set turned on the check before session 1, see
// [runPushChecks.set], and the check reads the checker of the latest session.
func (p *runPushChecks) next(ctx context.Context, run openedRun, home, runID string, spec *runSpec, controlPlane bool) (done func(), err error) {
	c := p.current()
	if c == nil {
		return p.load(ctx, run, home, runID, spec, controlPlane)
	}
	checks, err := loadPushChecks(home)
	var unread *pushcheck.UnreadError
	if p.fromCode && errors.As(err, &unread) {
		return func() {}, fmt.Errorf(textChecksUnreadFromCode, unread.File, unread.Cause)
	}
	if err != nil {
		return func() {}, err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	c.Checks, c.Inputs, c.InputsData = checks, p.inputs, p.inputsData
	return func() {}, nil
}

// pushChecker is the checker of [runPushChecks.load], nil for a home with no push check
// and for a run with no control plane, which has no run API and takes no push. fromCode
// is a run from a run code, see [checksStop].
func pushChecker(ctx context.Context, run openedRun, home, runID string, spec *runSpec, controlPlane, fromCode bool) (*pushcheck.Checker, error) {
	checks, err := loadPushChecks(home)
	var unread *pushcheck.UnreadError
	if fromCode && errors.As(err, &unread) {
		return nil, fmt.Errorf(textChecksUnreadFromCode, unread.File, unread.Cause)
	}
	if err != nil || len(checks) == 0 || !controlPlane {
		return nil, err
	}
	return newChecker(ctx, run, home, runID, spec, fromCode, checks,
		filepath.Join(run.Dir(), pushChecksDir))
}

// newChecker is a checker of the push checks checks of a walled run, as [pushChecker]
// describes it, whose temporary folders go in dir, a new folder that it makes. The scope
// check of the push step runs with it too, with no checks, see [runPushChecks.scopeCheck].
func newChecker(ctx context.Context, run openedRun, home, runID string, spec *runSpec,
	fromCode bool, checks []compose.PushCheck, dir string) (*pushcheck.Checker, error) {
	d, ok := spec.Wall.(*wall.Docker)
	if !ok {
		return nil, checksStop(fromCode, textChecksNoWall, textChecksNoWallFromCode, exports.Value(home, false))
	}
	httpClient, base, err := run.RunAPI()
	if err != nil {
		return nil, checksStop(fromCode, textChecksNoRunAPI, textChecksNoRunAPIFromCode, strings.TrimSuffix(shownError(err), "."))
	}
	client, err := runapi.New(base, httpClient)
	if err != nil {
		return nil, checksStop(fromCode, textChecksBadRunAPI, textChecksBadRunAPIFromCode, strings.TrimSuffix(shownError(err), "."))
	}
	engine, err := checkEngine(ctx, d, fromCode)
	if err != nil {
		return nil, err
	}
	user := d.User
	if user == "" {
		// The wall's default: the uid:gid of this process.
		user = fmt.Sprintf("%d:%d", os.Getuid(), os.Getgid())
	}
	// A run from a run code runs its checks in the wall's default image alone: its
	// policy, from the server, may select an image built from the repository.
	if fromCode && spec.Image == "" {
		return nil, errors.New(textChecksNoDefaultFromCode)
	}
	// The image goes on the engine's command line: a value of another shape than a
	// reference, such as one that starts with -, stops the run before any command gets it.
	image := checkImage(run, spec)
	if !config.IsImageRef(image) {
		return nil, checksStop(fromCode, textChecksBadImage, textChecksBadImageFromCode, exports.Value(image, true))
	}
	checker := &pushcheck.Checker{
		Home: home, Checks: checks, Image: image, Runtime: checkRuntime(run, spec), User: user,
		Engine: engine,
		Fetch:  artifactsForCheck(client),
		Dir:    dir,
		Limits: wall.Limits{CPUs: spec.Limits.CPUs, Memory: spec.Limits.Memory, PIDs: spec.Limits.PIDs},
		Label:  runLabel + runID,
		Mask:   secretmask.Default().Replace,
	}
	// The run's image, for a run with no default image, comes in the run's image step,
	// after this load. An inspect that fails for another cause than a missing image lets
	// the run go on: a check that cannot start stops its push with 503, and the push
	// stores nothing.
	if spec.Image != "" {
		if has, err := checker.HasImage(ctx); err == nil && !has {
			return nil, checksStop(fromCode, textChecksNoImage, textChecksNoImageFromCode, exports.Value(checker.Image, false))
		}
	}
	// The runtime that the checks' container needs, the same way: an info that fails or
	// does not list runtimes as Docker does lets the run go on.
	if has, err := checker.HasRuntime(ctx); err == nil && !has {
		// Docker itself refuses an unlisted name with a "/" ("unknown or invalid runtime
		// name"): moby v28.0.0 daemon/runtime_unix.go:218-220 and :266-268. The fix is
		// the name, not an install.
		if strings.Contains(checker.Runtime, "/") {
			return nil, checksStop(fromCode, textChecksBadRuntime, textChecksBadRuntimeFromCode, exports.Value(checker.Runtime, false))
		}
		return nil, checksStop(fromCode, textChecksNoRuntime, textChecksNoRuntimeFromCode, exports.Value(checker.Runtime, false))
	}
	// The folder is qory's user's alone, who is the run's user too, see [oneUser].
	noFolder := func(err error) error {
		return checksStop(fromCode, textChecksNoFolder, textChecksNoFolderFromCode, exports.Value(checker.Dir, false), strings.TrimSuffix(shownError(exports.HideError(err)), "."))
	}
	if err := os.Mkdir(checker.Dir, 0o700); err != nil {
		return nil, noFolder(err)
	}
	return checker, nil
}

// checkImage is the reference of the image that the push checks of a run of spec start
// from: the wall's default image, --image or wall.image, which Forager reads as the name
// of an image of wall.images first and as a reference otherwise. A change to the
// repository, such as one to its .devcontainer/ that a prebuilt image is built from,
// changes the run's image and not this one, so it cannot turn the checks off. A run on a
// person's machine, with no run code and no default image, which its policy from
// --policy allows, runs them in the run's image; [pushChecker] stops a run from a run
// code with no default image before it calls this.
func checkImage(run openedRun, spec *runSpec) string {
	if spec.Image == "" {
		return run.Image().Ref
	}
	for _, i := range spec.Images {
		if i.Name == spec.Image {
			return i.Ref
		}
	}
	return spec.Image
}

// checkRuntime is the --runtime of the checks' container: the runtime of the image that
// the run's policy selected, run.Image(), when it has one, so a check never runs under a
// weaker runtime than the run's container. Otherwise it is the one Forager gives the
// default image: the entry's runtime, and "" for a default that is a bare reference or for
// no default, whose run's image has no runtime.
func checkRuntime(run openedRun, spec *runSpec) string {
	if runtime := run.Image().Runtime; runtime != "" {
		return runtime
	}
	for _, i := range spec.Images {
		if i.Name == spec.Image {
			return i.Runtime
		}
	}
	return ""
}

// checkEngine is the engine of the push checks of a run behind d: d's command, with the
// selection of the engine that the wall recorded at the run's open, as a new
// [wall.Docker.Engine] reads it. A new selection that reaches an engine with another id
// than the recorded one is an error, which starts with its fix: the checks would run
// on another engine than the run's containers. With no recorded selection, or an engine
// that gives no id, it is d's command with this process's environment. fromCode is a run
// from a run code, see [checksStop].
func checkEngine(ctx context.Context, d *wall.Docker, fromCode bool) (pushcheck.Engine, error) {
	ctx, cancel := context.WithTimeout(ctx, engineSelectWait)
	defer cancel()
	e := pushcheck.Engine{Command: d.Command}
	id, err := d.EngineID(ctx)
	if err != nil || id == "" {
		return e, nil
	}
	selected := (&wall.Docker{Command: d.Command}).Engine(ctx)
	if selected.ID != id {
		return pushcheck.Engine{}, checksStop(fromCode, textChecksEngine, textChecksEngineFromCode, engineShown(selected.ID), engineShown(id))
	}
	return pushcheck.Engine{Command: selected.Command, Env: append([]string{}, selected.Env...)}, nil
}

// engineShown is an engine's id as a text shows it, "with no id" for none.
func engineShown(id string) string {
	if id == "" {
		return "with no id"
	}
	return exports.Value(id, true)
}

// notesFile is the file of a push check's working folder with the work item's notes.
const notesFile = "notes.json"

// stageFile is the file of a push check's working folder with the work item's stage.
const stageFile = "stage.json"

// textNotesNotList is the error of a work item whose notes in the run API's response are
// not a JSON array.
const textNotesNotList = "The notes in the run API's response are not a JSON array."

// artifactsForCheck is the fetch of a push check through client: the work item's notes
// as notes.json, its stage as stage.json when the snapshot has one, the artifact index,
// and two versions of each artifact of the types: the newest that is neither cancelled
// nor a withdrawal, and the approved version when it is another one ([approvedForCheck]).
// They are laid out as qory artifact pull writes them into its store, with raw bytes and
// names where the pull escapes hidden characters. For a withdrawn name the newest is the
// version before the withdrawal, so a later push of the name is checked against what it
// had before; qory artifact pull leaves the name out.
func artifactsForCheck(client *runapi.Client) pushcheck.Fetch {
	return func(ctx context.Context, dir string, types []string) error {
		snapshot, err := client.WorkItem(ctx)
		if err != nil {
			return err
		}
		notes, err := checkNotes(snapshot.Notes)
		if err != nil {
			return err
		}
		stage, err := stageForCheck(snapshot.Raw)
		if err != nil {
			return err
		}
		index, err := client.Artifacts(ctx)
		if err != nil {
			return err
		}
		store := &artifactStore{root: filepath.Dir(dir), dir: dir, fresh: true}
		for _, artifact := range index.Artifacts {
			if !slices.Contains(types, artifact.Type) {
				continue
			}
			chosen := newestBeforeWithdrawal(artifact)
			if chosen == nil {
				continue
			}
			if err := store.fetch(ctx, client, artifact, *chosen); err != nil {
				return err
			}
			if approved := approvedForCheck(artifact, chosen); approved != nil {
				if err := store.fetch(ctx, client, artifact, *approved); err != nil {
					return err
				}
			}
		}
		if err := store.write(dir, notesFile, func(w io.Writer) error {
			_, err := w.Write(notes)
			return err
		}); err != nil {
			return err
		}
		if stage != nil {
			if err := store.write(dir, stageFile, func(w io.Writer) error {
				_, err := w.Write(stage)
				return err
			}); err != nil {
				return err
			}
		}
		return store.writeIndex(index.Raw)
	}
}

// approvedForCheck is the version of artifact that a gate approved, when a push check's
// folder gets it beside newest: nil when the artifact has no approved version, when it is
// a withdrawal or a version of a cancelled run, and when it is newest, which the folder
// has. The store writes each file once, so fetching one version twice fails, and a second
// version with the number of newest would put its files in the same folder.
func approvedForCheck(artifact runapi.Artifact, newest *runapi.Version) *runapi.Version {
	approved := planVersion(artifact, false)
	if approved == nil || approved.Cancelled || approved.ID == newest.ID || approved.Number == newest.Number {
		return nil
	}
	return approved
}

// checkNotes is the content of notes.json for raw, the notes of the work item's
// snapshot: raw as the run API returned it, or [] when the response has none or null.
func checkNotes(raw json.RawMessage) ([]byte, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || string(trimmed) == "null" {
		return []byte("[]"), nil
	}
	if trimmed[0] != '[' {
		return nil, errors.New(textNotesNotList)
	}
	return trimmed, nil
}

// stageForCheck is the content of stage.json for raw, the work item's snapshot: its member
// stage byte for byte as the run API returned it, or nil when the snapshot has none or
// null. A stage that is not a JSON object fails the read of the work item before this
// function runs.
func stageForCheck(raw json.RawMessage) ([]byte, error) {
	var snapshot struct {
		Stage json.RawMessage `json:"stage,case:strict"`
	}
	if err := json.Unmarshal(raw, &snapshot); err != nil {
		return nil, err
	}
	trimmed := bytes.TrimSpace(snapshot.Stage)
	if len(trimmed) == 0 || string(trimmed) == "null" {
		return nil, nil
	}
	return trimmed, nil
}

// checkOutputVersion runs the push check of push's artifact type on push's files, before
// the step stores the version. A check that does not pass is the step's error: the step's
// fix line, then the check's line and its findings, each a line of qory run, as an
// [*outputsInvalid] of the type. A check that could not run is the step's error too,
// with the cause's end code. branch is the branch that the step pushed, nil for none.
func checkOutputVersion(ctx context.Context, checks *runPushChecks, branch *preparation.WorkBranch, push runapi.Push) error {
	files := make([]pushcheck.File, len(push.Files))
	for i, f := range push.Files {
		files[i] = pushcheck.File{Name: f.Filename, Content: f.Content}
	}
	failed, err := checks.check(ctx, push.Type, files)
	if err != nil {
		return withCause(notStored(branch, push.Type, shownError(err)), err)
	}
	if failed == nil {
		return nil
	}
	lines := []string{notStored(branch, push.Type, fmt.Sprintf(textNotChecked, provisioner.ShownType(push.Type))).Error(), failed.Step}
	lines = append(lines, failed.Findings...)
	return &outputsInvalid{&outputFailed{push.Type, errors.New(strings.Join(lines, "\nqory run: "))}}
}
