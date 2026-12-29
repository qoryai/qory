package cmd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/qoryai/forager/session"
	"github.com/qoryai/forager/wall"
	"github.com/qoryai/integrations/contracts"

	"github.com/qoryai/qory/internal/checkout"
	"github.com/qoryai/qory/internal/compose"
	"github.com/qoryai/qory/internal/config"
	"github.com/qoryai/qory/internal/exports"
	"github.com/qoryai/qory/internal/hostgit"
	"github.com/qoryai/qory/internal/preparation"
	"github.com/qoryai/qory/internal/provisioner"
	"github.com/qoryai/qory/internal/proxygit"
	"github.com/qoryai/qory/internal/render"
	"github.com/qoryai/qory/internal/reviewcopy"
	"github.com/qoryai/qory/internal/runapi"
	"github.com/qoryai/qory/internal/secretmask"
)

// reviewInputsDir is the folder of the inputs folder, in/, that has the files of the
// review session's qory.review_session: the diff, the suite result and the build report.
// It is made new for a review join and removed before the next session.
const reviewInputsDir = "review-session"

// reviewStop is the error of a stop of a review join, in the form of a dispatched run,
// whose end line has the cause alone: line 1 is the cause, with no fix and no full stop,
// and line 2, when detail is not "", has the detail, indented by two spaces. The text
// ends with [codeUsed]. A line 1 that is printed after "qory run: " with more than
// 100 characters, and with codeUsed when line 1 is the last line, goes on after its last
// ", so " on an indented line.
func reviewStop(cause, detail string) error {
	detail = strings.TrimSuffix(detail, ".")
	tail := codeUsed
	if detail != "" {
		tail = ""
	}
	if i := strings.LastIndex(cause, ", so "); i >= 0 && len("qory run: ")+len(cause)+len(tail) > 100 {
		cause = cause[:i+1] + "\n  " + cause[i+2:]
	}
	if detail != "" {
		cause += "\n  " + detail
	}
	return errors.New(cause + codeUsed)
}

// reviewJoinSetup is what a review needs of the run, for [reviewJoinSetup.pushed] and
// [reviewJoinSetup.verified].
type reviewJoinSetup struct {
	// run has the run API, and system is the system of the run's repositories.
	run      runCalls
	system   string
	workflow string
	// commit is the commit under review, base the one that the diff starts at unless Qory
	// Apiary stores another, and source the git folder that has the commit. The two planners
	// of a join set them, see [reviewTarget].
	commit, base, source string
	// root is the checkout, cwd the working folder and home the harness's home.
	root, cwd, home string
	branch          *preparation.WorkBranch
	// in is the run's inputs folder, in/. Its folder above it, which no mount reaches,
	// has the copy and the reports folder.
	in string
	// suite is the last suite of the run, see the loop's lastSuite, and folderCommands the
	// commands of each change request folder by its name, see [codeRun.folderCommands].
	// noTest is whether the checkout's commands set no test: the working folder has no suite.
	// starts is the commit that the session of suite started at in each suite's folder, see
	// [suiteRun.started].
	suite          *suiteRecord
	starts         map[string]string
	folderCommands map[string]config.Commands
	noTest         bool
	// copied is whether the run works in a copy of the checkout, see [runCopy].
	copied bool
	// number is the number of the review session, from 1, which is in the names of the
	// folders of the join. runtime is the runtime's name, and protected its folders where the
	// harness's tool guard denies a write, see [protectedFolders].
	number    int
	runtime   string
	protected []string
	// findings is the run's findings, nil for a run that reads none: the diff then starts at
	// the run's start and the session has no previous_findings. res is the composed harness
	// of the session, which lists the reviewers of its group.
	findings *findingsRun
	res      *compose.Result
	// target is the run's target, and types the artifact types of the composed process,
	// with the send of each from the run documents, see [codeRun.deliveredTypes]. For the
	// review after Verify, see [reviewJoinSetup.verified], snapshot is the work item
	// as the run read it at its start.
	target   *contracts.Target
	snapshot *runapi.Snapshot
	types    []exports.ProcessType
	// targetVersion is the target version of the run's documents, a commit of the target.
	targetVersion string
	// steps is the plan of the steps before a session of the run, nil for none, and
	// stepResults the folder of their results, "" for none. unlocked is the acceptance
	// criteria that the run reads when it has none because the work item needs no locked
	// check, see [planSteps], nil otherwise. fromChangeRequest is whether the work item
	// came from a change request, see [codeRun.fromChangeRequest].
	steps             *stepsPlan
	stepResults       string
	unlocked          *criteriaVersion
	fromChangeRequest bool
	// notMet is qory's judgement of the criteria from the step results, which qory run
	// keeps, see [notMetCriteria]; nil for none.
	notMet map[string]string
}

// reviewJoinPlan is what one review join reads and writes, made before the join: the fresh
// copy of the pushed commit that the session reads in place of the checkout,
// the empty working folder, the session's new reports folder, and the files of
// qory.review_session.
type reviewJoinPlan struct {
	// commit is the pushed head of the target repository, which the session reviews, and
	// base the commit that the diff starts at: the base that Qory Apiary stores for the
	// target when fromLedger is true, else the run's start.
	commit, base string
	fromLedger   bool
	// source is the git folder that has the commit.
	source string
	// round is the stage's round of the review, from the run API's work item.
	round int
	// stage is the id of the stage of the round, which a build report is pushed in, and
	// which the findings of the round are on.
	stage string
	// outputs is the stage's outputs from the work item, and types and target are
	// [reviewJoinSetup]'s: they choose qory.review_session.outputs, see
	// [reviewJoinPlan.stageOutputs].
	outputs []runapi.Output
	types   []exports.ProcessType
	target  *contracts.Target
	// protected are the folders of the review session's runtime where the harness's tool
	// guard denies a write, see [protectedFolders].
	protected []string
	// suiteFile is the suite result file of the commit, in the run's folder, "" when the
	// checkout's commands set no test or the session made no commit, see [suiteFileOf].
	// noTest is whether they set none, and name the name of the working folder in the line
	// that says so, see [reviewJoinPlan.sayNoSuite].
	suiteFile string
	noTest    bool
	name      string
	client    *runapi.Client
	// copy is the fresh copy, whose commit folder the join mounts read-only. work is the
	// empty folder that is the join's working folder, mounted read-only.
	copy reviewcopy.Folder
	work string
	// reports is the session's new reports folder, and reportsMount its writable mount.
	reports      string
	reportsMount wall.Mount
	// artifacts and home are the places the reports folder stays outside of, see
	// [checkReviewReports].
	artifacts, home string
	// findings is the run's findings, nil for none, found the findings that the work item
	// had when the plan was made, and roles the reviewers of the session's group.
	findings *findingsRun
	found    contracts.Findings
	roles    []string
	// cwd is the checkout's folder, which the check of the way to a change request's folder
	// starts from, and system and path the repository that it holds, which the fetch of a
	// base reads.
	cwd, system, path string
	// res and workflow are the composed harness of the session and its workflow, which
	// list the reviewers of the group.
	res      *compose.Result
	workflow string
	// changed is the paths that the diff of the review changes, read once the copy is made,
	// and changedErr why the list is not read, nil when it is.
	changed    []string
	changedErr error
	// verdictBefore is the id of the newest verdict of the run before the session joins.
	verdictBefore string
	// kept is what a member's review keeps of the round, nil for a run on a machine.
	kept *keptRound
	// verify is true for the plan of the review join after Verify, see [planVerifyReview],
	// and pushedBase whether its base is the base of a pull-request version or, for a change
	// request with no acceptance criteria, the commit of the run's
	// [preparation.WorkBranch.Base]. cut is the commit of the run's
	// [preparation.WorkBranch.Base] when base is the one that Qory Apiary stores, ""
	// otherwise: the merge base of the run's start and its target version.
	// [reviewJoinPlan.fetchBase] makes base the newer of base and cut, see
	// [preparation.NewerBase].
	verify     bool
	pushedBase bool
	// atHead is whether the commit must be the one that the checkout's HEAD is at.
	atHead bool
	cut    string
	// stepResults is the folder of the results of the steps before the Verify session,
	// which the join reads read-only, and stepIDs the ids of the steps of its first pass,
	// in the manifest's order. verification is the bytes of the newest verification of
	// the stage, nil when the stage stored none that qory could read, and criteria the
	// acceptance criteria that the run reads, see [reviewJoinPlan.inputs]. unlocked is
	// those criteria when the work item needs no locked check, and then the run has no steps
	// and no step results; nil otherwise.
	unlocked     *criteriaVersion
	stepResults  string
	stepIDs      []string
	verification []byte
	criteria     criteriaVersion
	// titles is the titles of the failed scenarios of verification by id, see
	// [reviewJoinPlan.scenarioTitles].
	titles map[string]string
	// notMet is qory's judgement of the criteria from the step results, see
	// [where.verificationEvents].
	notMet map[string]string
	// steps is the plan of the steps before session 1, whose manifest and private git
	// sources the list of changed check files is made from, and further the copy of each
	// further repository of put_back.base, see [reviewJoinPlan.writePutBack].
	steps   *stepsPlan
	further []furtherCopy
	// listed is the review of the folder of each change request other than the working
	// folder, which the session reads beside the run's repository.
	listed []listedReview
}

// listedReview is what a review join reads of the folder of a change request other than the
// working folder: its name and folder in the checkout, its repository's path, the pushed head
// that the session reviews, the base that the diff starts at, the git folder that has both,
// and the fresh copy. fromLedger is whether base is the one that Qory Apiary stores for the
// folder's name, and cut where the folder's branch meets its base, "" for none: as for the
// run's repository, [reviewJoinPlan.fetchBase] makes base the newer of the two.
type listedReview struct {
	name, dir, path      string
	commit, base, source string
	cut                  string
	fromLedger           bool
	copy                 reviewcopy.Folder
	// suiteFile is the folder's suite result file of commit, "" for a folder whose commands
	// set no test, see [suiteRecord.sectioned], or in which the session made no commit.
	// noTest is whether the folder's commands set no test.
	suiteFile string
	noTest    bool
}

// listedReviews is the review of the folder of each change request of branch other than
// the working folder, cwd: the head its last push moved the branch to, from where the
// folder's branch meets its base, which its merges move, or from its start when it has no
// base. [reviewJoinPlan.readLedger] replaces the base with the one that Qory Apiary stores
// for the folder's name. A folder whose git folder is missing, or with a link on the way from
// cwd to it, which would take every read outside the working folder, stops the review.
func listedReviews(branch *preparation.WorkBranch, cwd string) ([]listedReview, error) {
	if branch == nil {
		return nil, nil
	}
	var out []listedReview
	for i, r := range branch.Repositories {
		if !r.Listed || r.Dir == "." {
			continue
		}
		folder := filepath.Join(cwd, filepath.FromSlash(r.Dir))
		source, err := reviewGitFolder(folder)
		if err != nil {
			return nil, err
		}
		// reviewGitFolder read no file: nothing reads the folder before this check.
		if err := listedLinkStop(cwd, folder, r.Path); err != nil {
			return nil, err
		}
		l := listedReview{name: r.Name, dir: r.Dir, path: r.Path, commit: r.Commit, base: r.Start, source: source}
		if cut := branch.PushedBaseIn(i); cut != nil {
			l.base, l.cut = cut.Commit, cut.Commit
		}
		out = append(out, l)
	}
	return out, nil
}

// listedSuites sets the suite result file of each folder of listed whose commands set a test,
// from last, the run's last suite record, and starts, see [suiteRun.started], as the review
// of the working folder reads the working folder's: the review stops on a folder whose suite
// did not run on the commit it reads, unless the session made no commit there.
func listedSuites(ctx context.Context, listed []listedReview, last *suiteRecord, starts map[string]string) error {
	for i := range listed {
		l := &listed[i]
		if !last.sectioned(l.name) {
			continue
		}
		var err error
		if l.suiteFile, err = suiteFileOf(ctx, last.folder(l.name), l.commit, l.source, l.name, starts[l.name]); err != nil {
			return err
		}
	}
	return nil
}

// sayNoSuite prints the line of a folder l with commits whose commands set no test, the
// working folder too, so that a review with no suite of the folder never reads as one with a
// green suite. The review after Verify reads no suite of any folder, and prints none.
func (p *reviewJoinPlan) sayNoSuite(out io.Writer, l listedReview) {
	if !p.verify && l.noTest && l.commit != l.base {
		fmt.Fprintf(out, textNoFolderSuite+"\n", l.name)
	}
}

// listedLinkStop is the stop of a review on a link on the way from the working folder cwd to
// folder, the folder of a change request of the repository path, nil for none. The check
// holds for the read that follows it while no session and no setup container of the run
// can write cwd, so each step that reads the folder runs it again.
func listedLinkStop(cwd, folder, path string) error {
	err := preparation.NoLinkTo(cwd, folder)
	if err == nil {
		return nil
	}
	cause := err.Error()
	return reviewStop("The check of repository "+preparation.ShownPath(path)+" failed, so the review did not start",
		strings.ToUpper(cause[:1])+cause[1:])
}

// workspace is the folders of the join, for [reviewJoinSpec].
func (p *reviewJoinPlan) workspace() reviewWorkspace {
	ws := reviewWorkspace{work: p.work, commit: p.copy.Commit(), reports: p.reportsMount}
	if p.stepResults != "" {
		ws.readOnly = []wall.Mount{stepsMount(p.stepResults)}
	}
	for _, f := range p.further {
		ws.readOnly = append(ws.readOnly, wall.Mount{Path: f.folder.Commit(), ReadOnly: true})
	}
	for _, l := range p.listed {
		ws.readOnly = append(ws.readOnly, wall.Mount{Path: l.copy.Commit(), ReadOnly: true})
	}
	return ws
}

// planReviewJoin makes the plan of a review join and its folders, and returns the first
// error. The cheap stops come before any folder: a run that cannot join a review session
// (no wall, a runtime other than claude, a setup inside the agent's container), no run
// API or no round of the stage, no suite result file of the reviewed commit when the
// checkout's commands set a test and the session made a commit, and a wall
// user whose uid is not qory's. The review session never starts without its round, or
// without such a suite result file for a commit that the session made.
func planReviewJoin(ctx context.Context, spec *runSpec, s reviewJoinSetup) (*reviewJoinPlan, error) {
	if err := s.joins(spec, "the pushed commit"); err != nil {
		return nil, err
	}
	var err error
	if s.commit, s.base, s.source, err = reviewTarget(s.branch, s.cwd); err != nil {
		return nil, err
	}
	p, err := s.pushed(ctx)
	if err != nil {
		return nil, err
	}
	if err := checkWallUser(spec); err != nil {
		return nil, err
	}
	if err := p.folders(filepath.Dir(s.in), s.number); err != nil {
		return nil, err
	}
	return p, nil
}

// joins is the stop of a run that cannot join a review session, nil for none. commit names
// what the review reads from the checkout.
func (s reviewJoinSetup) joins(spec *runSpec, commit string) error {
	if _, err := readOnlyJoin(*spec, s.root, s.workflow, s.runtime); err != nil {
		return err
	}
	rt, _ := render.Lookup(s.runtime)
	_, ok := render.ReviewGuard(rt)
	if !ok {
		return noReviewGuard(s.runtime)
	}
	if s.copied {
		return reviewStop("The run works in a copy of the checkout, so the review did not start", "The review reads "+commit+" from the checkout's git folder")
	}
	return nil
}

// pushed is the plan of the review of s.commit, a pushed commit, with the suite of it. It
// makes no folder.
func (s reviewJoinSetup) pushed(ctx context.Context) (*reviewJoinPlan, error) {
	p, err := s.plan()
	if err != nil {
		return nil, err
	}
	p.base = s.base
	for i := range p.listed {
		p.listed[i].noTest = s.folderCommands[p.listed[i].name].Test == ""
	}
	if err := listedSuites(ctx, p.listed, s.suite, s.starts); err != nil {
		return nil, err
	}
	p.noTest, p.name = s.noTest, workingFolderName(s.branch)
	if !p.noTest {
		if p.suiteFile, err = reviewSuiteFile(ctx, s.suite, p.commit, p.source, s.starts["."]); err != nil {
			return nil, err
		}
	}
	if err := p.readRound(ctx, s); err != nil {
		return nil, err
	}
	return p, nil
}

// plan is what each plan of a review has before qory reads the run API.
func (s reviewJoinSetup) plan() (*reviewJoinPlan, error) {
	listed, err := listedReviews(s.branch, s.cwd)
	if err != nil {
		return nil, err
	}
	return &reviewJoinPlan{
		commit: s.commit, source: s.source, listed: listed, cwd: s.cwd, home: s.home, artifacts: filepath.Join(checkout.QoryDir(s.root), artifactsDir),
		res: s.res, workflow: s.workflow, types: s.types, target: s.target, protected: s.protected,
	}, nil
}

// readRound reads the round of the stage and the findings of the work item.
func (p *reviewJoinPlan) readRound(ctx context.Context, s reviewJoinSetup) error {
	var err error
	if p.client, err = reviewClient(s.run); err != nil {
		return err
	}
	stage, err := readStage(ctx, p.client, "the review did not start")
	if err != nil {
		return err
	}
	p.stage, p.round, p.outputs = stage.id, stage.round, stage.outputs
	return p.readLedger(ctx, s)
}

// folders makes the folders of the plan of the session number in under: the fresh copy, the
// empty working folder and the reports folder. On an error it removes what it made. Call it
// once [checkWallUser] passed.
func (p *reviewJoinPlan) folders(under string, session int) error {
	var err error
	// The copy, the working folder and the reports folder lie beside the inputs folder in
	// its folder qory-inputs-<n>, each named by the session's number: no mount reaches that
	// folder, and Forager stops a run that mounts a folder of the run's folder, which the
	// suite result file is in.
	number := strconv.Itoa(session)
	if p.copy, err = reviewcopy.New(filepath.Join(under, "review-copy-"+number)); err != nil {
		return reviewCopyStop(err)
	}
	if err := p.listedCopies(under, session); err != nil {
		p.remove()
		return err
	}
	p.work = filepath.Join(under, "review-work-"+number)
	if err := os.Mkdir(p.work, 0o555); err != nil {
		p.remove()
		return reviewStop("Making the review's working folder failed, so the review did not start", shownError(err))
	}
	if p.reports, p.reportsMount, err = newReviewReports(under, session); err != nil {
		p.remove()
		return err
	}
	return nil
}

// listedCopies makes the folder of the copy of each change request folder, in under for the session
// number session.
func (p *reviewJoinPlan) listedCopies(under string, session int) (err error) {
	for i := range p.listed {
		if p.listed[i].copy, err = reviewcopy.New(filepath.Join(under, "review-copy-"+strconv.Itoa(session)+"-cr-"+p.listed[i].name)); err != nil {
			return reviewCopyStop(err)
		}
	}
	return nil
}

// removeCopy removes the folders that only the join reads: the copy's folder, which the
// copy session made read-only, and the empty working folder. The reports folder stays,
// until [reviewJoinPlan.remove]. qory reads the reports when the round ends, before this
// call.
func (p *reviewJoinPlan) removeCopy() {
	roots := []string{p.copy.Root()}
	for _, f := range p.further {
		roots = append(roots, f.folder.Root())
	}
	for _, l := range p.listed {
		roots = append(roots, l.copy.Root())
	}
	for _, root := range roots {
		if root == "" {
			continue
		}
		_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err == nil && d.IsDir() {
				err = os.Chmod(path, 0o700)
			}
			return err
		})
		_ = os.RemoveAll(root)
	}
	if p.work != "" {
		_ = os.RemoveAll(p.work)
	}
}

// remove removes everything that the plan made, at the end of the run: [removeCopy] and
// the reports folder.
func (p *reviewJoinPlan) remove() {
	p.removeCopy()
	if p.reports != "" {
		_ = os.RemoveAll(p.reports)
	}
}

// readLedger reads the findings of the work item, for a run with findings, and sets the
// base of the diff to the base that Qory Apiary stores for the run's target, the reviewers
// of the group, and the repository that [reviewJoinPlan.fetchBase] reads. A run with none
// keeps the run's start as the base.
func (p *reviewJoinPlan) readLedger(ctx context.Context, s reviewJoinSetup) error {
	if !s.findings.active() {
		return nil
	}
	p.findings, p.cwd, p.system = s.findings, s.cwd, s.system
	for _, r := range s.branch.Repositories {
		if r.Dir == "." {
			p.path = r.Path
		}
	}
	p.roles = reviewGroupRoles(s.res, s.workflow)
	found, err := s.findings.poster.read(ctx, "the review did not start")
	if err != nil {
		return err
	}
	if err := fullWindow(found, "the review did not start"); err != nil {
		return err
	}
	p.found = found
	if base := ledgerBase(found, s.findings.target, ""); base != "" {
		p.base, p.fromLedger = base, true
		if cut := s.branch.PushedBaseIn(0); cut != nil {
			p.cut = cut.Commit
		}
	}
	for i := range p.listed {
		l := &p.listed[i]
		if base := ledgerBase(found, s.findings.target, l.name); base != "" {
			l.base, l.fromLedger = base, true
		}
	}
	return nil
}

// fetchBase makes the base of the diff an object of the checkout's git folder when the
// base comes from Qory Apiary, or from a pull-request version, and the checkout lacks it,
// through the run's host proxy and the git that fetched the checkout. Before that, a base
// that Qory Apiary stores is replaced with the newer of it and cut, see
// [preparation.NewerBase]. The run has no session or setup container when it is called.
// stderr gets the line of a fetch that is tried again.
func (p *reviewJoinPlan) fetchBase(ctx context.Context, run openedRun, stderr io.Writer) error {
	if !p.fromLedger && !p.pushedBase && !slices.ContainsFunc(p.listed, func(l listedReview) bool { return l.fromLedger }) {
		return nil
	}
	h, err := run.HostProxy()
	if err != nil {
		return withCause(reviewStop("The host proxy did not start, so the review did not start", shownError(err)), err)
	}
	secretmask.Default().AddURLPassword(h.proxy.URL)
	defer h.close()
	h.proxy.Notice = proxygit.NewNotice(stderr)
	if p.fromLedger {
		newer, err := preparation.NewerBase(ctx, os.Environ(), p.system, p.path, p.base, p.cut, p.commit, h.proxy)
		if err != nil {
			return withCause(reviewStop(textNoBaseHistory, shownError(err)), err)
		}
		p.base = newer
	}
	if p.fromLedger || p.pushedBase {
		if err := preparation.FetchCommit(ctx, p.cwd, os.Environ(), p.system, p.path, p.base, h.proxy); err != nil {
			return withCause(reviewStop("The base commit of the diff was not fetched, so the review did not start", shownError(err)), err)
		}
	}
	for i := range p.listed {
		l := &p.listed[i]
		if !l.fromLedger {
			continue
		}
		newer, err := preparation.NewerBase(ctx, os.Environ(), p.system, l.path, l.base, l.cut, l.commit, h.proxy)
		if err != nil {
			return withCause(reviewStop(textNoBaseHistory, shownError(err)), err)
		}
		l.base = newer
		// The setup and a session could write the working folder since the plan was made.
		if err := listedLinkStop(p.cwd, filepath.Dir(l.source), l.path); err != nil {
			return err
		}
		if err := preparation.FetchCommit(ctx, filepath.Dir(l.source), os.Environ(), p.system, l.path, l.base, h.proxy); err != nil {
			return withCause(reviewStop("The base commit of the diff was not fetched, so the review did not start", shownError(err)), err)
		}
	}
	return nil
}

// textNoBaseHistory is line 1 of the stop of a review whose read of the history of the
// stored base and the cut failed, see [reviewJoinPlan.fetchBase].
const textNoBaseHistory = "qory could not read the history between the two base commits, so the review did not start"

// reviewTarget is the pushed head, the base and the git folder of the target repository of
// the run: the repository of branch whose folder is the working folder cwd. The commit is
// the repository's [preparation.WorkRepository.Commit], the commit its last push moved the
// branch to, and the base its Start.
//
// The folder of each change request other than the working folder is read beside it, see
// [listedReviews]. The base is the commit the run started at;
// [planReviewJoin] replaces it with the base that Qory Apiary stores for the target.
func reviewTarget(branch *preparation.WorkBranch, cwd string) (commit, base, source string, err error) {
	if branch == nil {
		return "", "", "", reviewStop("The run has no branch, so it has no pushed commit and the review did not start", "")
	}
	for _, r := range branch.Repositories {
		if r.Dir != "." {
			continue
		}
		if source, err = reviewGitFolder(cwd); err != nil {
			return "", "", "", err
		}
		return r.Commit, r.Start, source, nil
	}
	return "", "", "", reviewStop(`The branch has no repository at ".", so the review did not start`, "")
}

// reviewGitFolder is the git folder of the checkout in dir, which a review reads commits
// from: a [reviewStop] when dir is not an absolute, clean path, or its .git is missing, a
// link or a file.
func reviewGitFolder(dir string) (string, error) {
	source := filepath.Join(dir, ".git")
	if !cleanAbs(source) {
		return "", reviewStop("The working folder is not an absolute, clean path, so the review did not start",
			fmt.Sprintf("The git folder would be %s", strconv.Quote(source)))
	}
	info, err := os.Lstat(source)
	if errors.Is(err, fs.ErrNotExist) {
		return "", reviewStop("The checkout has no .git folder, so the review did not start",
			fmt.Sprintf("The review reads the commit from %s", strconv.Quote(source)))
	}
	if err != nil || !info.IsDir() {
		return "", reviewStop("The checkout's .git is a link or a file, so the review did not start",
			fmt.Sprintf("The review reads the commit from %s", strconv.Quote(source)))
	}
	return source, nil
}

// reviewSuiteFile is the suite result file of last, the last suite of the run, for the
// review of commit. It returns an error for no suite, for a suite that did not start,
// for a suite whose after step left no marker of its commit, and for a suite of another
// commit: the review never starts without the suite of the commit it reads. The commit
// of the suite is last.head, the marker that the script printed, never the status file's
// commit, which the suite's code can write. source is the git folder that has commit.
// start is the commit that the session started from, see [headsOf]. When the run has no
// suite result for commit and commit is start, the session made no commit and its after
// step ran no suite: it returns "" and no error, and the review reads no suite. A record
// with no marker still stops the review. When the run has no record and commit is the
// commit of what the agent left on top of start, the stop is that of changes left.
func reviewSuiteFile(ctx context.Context, last *suiteRecord, commit, source, start string) (string, error) {
	return suiteFileOf(ctx, last, commit, source, "", start)
}

// suiteFileOf is [reviewSuiteFile] for the change request folder name, "" for the working
// folder: line 2 of a stop starts with the folder's name.
func suiteFileOf(ctx context.Context, last *suiteRecord, commit, source, name, start string) (string, error) {
	reviewStop := func(cause, detail string) error {
		if name != "" {
			detail = strings.TrimSpace(fmt.Sprintf(textSuiteFolder, name) + " " + detail)
		}
		return reviewStop(cause, detail)
	}
	other := last.none() || last.head != "" && last.head != commit
	switch {
	case other && start != "" && commit == start:
		return "", nil
	case last.none() && start != "" && committedAtPush(ctx, source, commit, start):
		return "", reviewStop(textLeftUncommitted,
			fmt.Sprintf("The push committed them as %s on top of %s, the commit the session started from", commit, start))
	case last == nil || last.path == "" || last.outcome.Started && last.head == "":
		return "", reviewStop("The run has no suite result for the pushed commit, so the review did not start",
			fmt.Sprintf("The review reads %s", commit))
	case last.head == "":
		return "", reviewStop("The full suite of the pushed commit did not start, so the review did not start", "")
	case last.head != commit && committedAtPush(ctx, source, commit, last.head):
		return "", reviewStop(textLeftUncommitted,
			fmt.Sprintf("The push committed them as %s on top of %s, the commit the suite ran on", commit, last.head))
	case last.head != commit:
		return "", reviewStop("The last suite ran on another commit than the pushed one, so the review did not start",
			fmt.Sprintf("The review reads %s, and the last suite ran on %s", commit, strconv.Quote(last.head)))
	}
	return last.path, nil
}

// textLeftUncommitted is the cause of the stop of a review of the commit that the push step
// made of what the agent left uncommitted.
const textLeftUncommitted = "The agent left changes uncommitted, so the suite did not run on the pushed commit and the review did not start"

// textSuiteFolder starts line 2 of a stop of the review on the suite of a change request
// folder, with the folder's name.
const textSuiteFolder = "The folder is %s."

// textNoFolderSuite is the line of qory run for a change request folder with commits whose
// commands set no test, with its name: its review has no suite result.
const textNoFolderSuite = "%s has no test command in qory.yaml."

// committedAtPushLimit is how long committedAtPush lets git run, and committedAtPushMax
// the most bytes of its output that it reads. The header and the first line of a commit's
// message that it needs are far shorter.
const (
	committedAtPushLimit = 30 * time.Second
	committedAtPushMax   = 64 << 10
)

// committedAtPush reports whether head is the commit that the push step made of what the
// agent left uncommitted, [textChangesLeft], and its first parent is parent. It reads head
// with git as qory runs it on this machine, from the git folder source, for at most
// [committedAtPushLimit], and reads at most [committedAtPushMax] bytes of its output. It
// is false when git or the read fails: the stop then has the text of a suite of another
// commit.
func committedAtPush(ctx context.Context, source, head, parent string) bool {
	ctx, cancel := context.WithTimeout(ctx, committedAtPushLimit)
	defer cancel()
	cmd, err := hostgit.Command(ctx, filepath.Dir(source), "--git-dir="+source, "cat-file", "commit", head)
	if err != nil {
		return false
	}
	hostgit.Group(cmd)
	cmd.WaitDelay = time.Second
	pipe, err := cmd.StdoutPipe()
	if err != nil || cmd.Start() != nil {
		return false
	}
	out, readErr := io.ReadAll(io.LimitReader(pipe, committedAtPushMax))
	truncated := len(out) >= committedAtPushMax
	if truncated {
		// git may still write to the pipe, which nothing reads now.
		cancel()
	}
	waitErr := cmd.Wait()
	hostgit.StopGroup(cmd)
	if readErr != nil || waitErr != nil && !truncated {
		return false
	}
	header, message, _ := strings.Cut(string(out), "\n\n")
	for line := range strings.Lines(header) {
		if id, ok := strings.CutPrefix(line, "parent "); ok {
			return strings.TrimSpace(id) == parent && strings.HasPrefix(message, strings.TrimSuffix(textChangesLeft, "%d"))
		}
	}
	return false
}

// reviewClient is the client of run's run API.
func reviewClient(run runCalls) (*runapi.Client, error) {
	if !hasRunAPI(run) {
		return nil, reviewStop("The run has no run API, so the review did not start", "The round of the review and the build report come from the run API")
	}
	httpClient, base, err := run.RunAPI()
	var client *runapi.Client
	if err == nil {
		client, err = runapi.New(base, httpClient)
	}
	if err != nil {
		return nil, withCause(reviewStop("The run API client of the review was not made, so the review did not start", shownError(err)), err)
	}
	return client, nil
}

// checkWallUser stops a review join whose wall user is not qory's user. The folders of the
// join belong to qory's user, and the wall's user reads and writes them by its uid, so the
// uid of wall.user must be qory's; its gid is not compared. [oneUser] stops such a run
// before its first session, and this check stops a run that reaches the join otherwise.
func checkWallUser(spec *runSpec) error {
	d, ok := spec.Wall.(*wall.Docker)
	if !ok || d.User == "" {
		return nil
	}
	if uid, ok := wallUserUID(d.User); ok && uid == qoryUID() {
		return nil
	}
	return reviewStop("The wall's user is not qory's user, so the review did not start",
		fmt.Sprintf("The review's folders belong to qory's uid %d, and wall.user is %s", qoryUID(), strconv.Quote(d.User)))
}

// reviewCopyStop is err as a stop of the review join: a [*reviewcopy.Stop] with its cause,
// the words "so the review did not start" and its detail, as [reviewStop] makes it. Any
// other error stays as it is.
func reviewCopyStop(err error) error { return reviewCopyStopAt(err, "the review did not start") }

// reviewCopyStopAt is [reviewCopyStop] with what, the words after "so", in place of "the
// review did not start": what the caller did not do.
func reviewCopyStopAt(err error, what string) error {
	var s *reviewcopy.Stop
	if !errors.As(err, &s) {
		return err
	}
	return reviewStop(s.Cause+", so "+what, shownErrorText(s.Detail))
}

// workingFolderName is the name of the working folder of branch in a line of qory run: the
// name of its change request, or the path of its repository when it is no change request's.
func workingFolderName(branch *preparation.WorkBranch) string {
	if branch == nil {
		return ""
	}
	for _, r := range branch.Repositories {
		switch {
		case r.Dir != ".":
		case r.Name != "":
			return r.Name
		default:
			return preparation.ShownPath(r.Path)
		}
	}
	return ""
}

// copyRunner runs s, the copy session of folder, which reads the git folder source, and
// returns the paths of the commit that the copy leaves out. name tells the copies of a review
// apart, "" for that of the run's repository. The session's lines go to out. Each error is a
// [reviewStop], or ctx's error once ctx has ended.
type copyRunner func(ctx context.Context, s reviewcopy.Session, source string, folder reviewcopy.Folder, name string, out io.Writer) ([]reviewcopy.Entry, error)

// makeCopy makes the copy of the commit with run, and those of the other repositories. Its
// lines go to out.
func (p *reviewJoinPlan) makeCopy(ctx context.Context, run copyRunner, out io.Writer) error {
	start := p.copy.Session
	if p.atHead {
		start = p.copy.SessionWithHead
	}
	s, err := start(p.source, p.commit, p.base)
	if err != nil {
		return reviewCopyStop(err)
	}
	left, err := run(ctx, s, p.source, p.copy, "", out)
	if err != nil {
		return err
	}
	if len(left) > 0 {
		fmt.Fprintf(out, "the copy for the reviewers leaves out %s of the commit\n", linksLeftOut(len(left)))
	}
	p.sayNoSuite(out, listedReview{name: p.name, commit: p.commit, base: p.base, noTest: p.noTest})
	if p.atHead {
		// The Verify session wrote the checkout and pushed nothing, so the commit that its
		// HEAD points to, as the copy session read it, must be the commit of the copy and
		// the diff. No process of the run writes the checkout while the copy is made.
		head, err := p.copy.Head()
		if err != nil {
			return reviewCopyStop(err)
		}
		if head != p.commit {
			return reviewStop("The checkout's HEAD is not the commit the review reads, so the review did not start",
				fmt.Sprintf("The checkout's HEAD is %s, and the review reads %s", strconv.Quote(head), p.commit))
		}
	}
	if p.verify {
		// The reviewers get the list of the changed check files and the copy of each
		// further repository, from the commits that the steps ran on.
		if err := p.writePutBack(ctx, run, out); err != nil {
			return err
		}
	}
	if err := p.copyListed(ctx, run, out); err != nil {
		return err
	}
	p.readChanged()
	return nil
}

// readChanged sets p.changed to the paths that the diff of the run's repository changes,
// then those of the folder of each change request, and p.changedErr to the first error.
func (p *reviewJoinPlan) readChanged() {
	p.changed, p.changedErr = p.copy.DiffPaths()
	for _, l := range p.listed {
		if p.changedErr != nil {
			return
		}
		var changed []string
		changed, p.changedErr = l.copy.DiffPaths()
		p.changed = append(p.changed, changed...)
	}
}

// copyListed makes the copy of the folder of each change request other than the working
// folder, as [reviewJoinPlan.makeCopy] makes the copy of the run's repository, from the
// folder's git folder, after [listedLinkStop] checked the way to it again.
func (p *reviewJoinPlan) copyListed(ctx context.Context, run copyRunner, out io.Writer) error {
	for _, l := range p.listed {
		// The setup and a session could write the working folder since the plan was made.
		if err := listedLinkStop(p.cwd, filepath.Dir(l.source), l.path); err != nil {
			return err
		}
		s, err := l.copy.Session(l.source, l.commit, l.base)
		if err != nil {
			return reviewCopyStop(err)
		}
		left, err := run(ctx, s, l.source, l.copy, "-cr-"+l.name, out)
		if err != nil {
			return err
		}
		if len(left) > 0 {
			fmt.Fprintf(out, "the copy of %s for the reviewers leaves out %s of the commit\n", strconv.Quote(l.name), linksLeftOut(len(left)))
		}
		p.sayNoSuite(out, l)
	}
	return nil
}

// inputs writes the files of qory.review_session into in/review-session, read-only, and
// returns the member. in is the run's inputs folder, which the join mounts read-only.
// The suite result, when the plan has one, and the diff are copied from the run's folder and
// the copy. The build report is the newest version of the artifact type build-report that
// the stage wrote, fetched through the run API; the member is left out when there is none.
// outputs is fetched the same way, see [reviewJoinPlan.stageOutputs].
//
// previous_findings is the file of the findings of the earlier rounds that the group's
// reviewers raised, with the replies to them; the member is left out when the work item
// has none.
func (p *reviewJoinPlan) inputs(ctx context.Context, in string) (reviewSessionInputs, error) {
	dir := filepath.Join(in, reviewInputsDir)
	if err := os.Mkdir(dir, 0o755); err != nil {
		return reviewSessionInputs{}, reviewStop(fmt.Sprintf("Making %s in the inputs folder failed, so the review did not start", strconv.Quote(dir)), shownError(err))
	}
	if err := os.Chmod(dir, 0o755); err != nil {
		return reviewSessionInputs{}, reviewModesStop(err)
	}
	suite := filepath.Join(dir, "suite-result.json")
	diff := filepath.Join(dir, "commit.diff")
	files := []struct{ from, to string }{{p.suiteFile, suite}, {p.copy.Diff(), diff}}
	if p.verify || p.suiteFile == "" {
		// The run of the review after Verify ran no full suite and wrote no build report, a
		// checkout whose commands set no test has no suite, and a session that made no commit
		// ran none.
		suite, files = "", files[1:]
	}
	for _, c := range files {
		if err := copyReadOnly(c.from, c.to); err != nil {
			return reviewSessionInputs{}, reviewStop(fmt.Sprintf("Copying %s into the review's inputs failed, so the review did not start", strconv.Quote(c.from)), shownError(err))
		}
	}
	previous, err := p.previousFile(dir)
	if err != nil {
		return reviewSessionInputs{}, err
	}
	if p.verify {
		index, err := p.artifactIndex(ctx, "verification")
		if err != nil {
			return reviewSessionInputs{}, err
		}
		switch {
		case p.unlocked != nil:
			p.criteria = *p.unlocked
		case index != nil:
			p.criteria = criteriaVersion{number: p.steps.criteria.Number}
			if p.criteria.ids, p.criteria.why, err = p.criteriaIDs(ctx, p.steps.criteria); err != nil {
				return reviewSessionInputs{}, err
			}
		}
		verification, err := p.stageFile(ctx, index, filepath.Join(dir, verificationType), verificationType, "verification")
		if err != nil {
			return reviewSessionInputs{}, err
		}
		if verification != "" {
			// qory reads the bytes that the reviewers read, for the findings of the round. A
			// file that it cannot read counts as no verification.
			if data, err := os.ReadFile(verification); err == nil {
				p.verification = data
				p.titles = p.scenarioTitles(ctx, index, failedScenarioIDs(data))
			}
		}
		outputs, err := p.stageOutputs(ctx, index)
		if err != nil {
			return reviewSessionInputs{}, err
		}
		r, err := newReviewSessionInputs(p.commit, p.copy.Commit(), diff, p.reports, "", previous, "", p.protected)
		if err == nil {
			r.ReviewSession.Outputs = outputs
			if verification != "" {
				r.ReviewSession.Verification = verification
			}
		}
		return p.withListed(r, err, dir)
	}
	index, err := p.artifactIndex(ctx, "build report")
	if err != nil {
		return reviewSessionInputs{}, err
	}
	report, err := p.stageFile(ctx, index, filepath.Join(dir, "build-report"), "build-report", "build report")
	if err != nil {
		return reviewSessionInputs{}, err
	}
	outputs, err := p.stageOutputs(ctx, index)
	if err != nil {
		return reviewSessionInputs{}, err
	}
	r, err := newReviewSessionInputs(p.commit, p.copy.Commit(), diff, p.reports, suite, previous, report, p.protected)
	if err == nil {
		r.ReviewSession.Outputs = outputs
	}
	return p.withListed(r, err, dir)
}

// withListed is r, from err, with qory.review_session.repositories: the folder of each change
// request other than the working folder, its diff copied into dir, read-only.
func (p *reviewJoinPlan) withListed(r reviewSessionInputs, err error, dir string) (reviewSessionInputs, error) {
	if err != nil {
		return r, err
	}
	for _, l := range p.listed {
		diff := filepath.Join(dir, "commit-"+l.name+".diff")
		if err := copyReadOnly(l.copy.Diff(), diff); err != nil {
			return reviewSessionInputs{}, reviewStop(fmt.Sprintf("Copying %s into the review's inputs failed, so the review did not start", strconv.Quote(l.copy.Diff())), shownError(err))
		}
		repo := reviewRepository{Name: l.name, Folder: l.dir, Base: l.base, Commit: l.commit, CommitFolder: l.copy.Commit(), Diff: diff}
		if l.suiteFile != "" && !p.verify {
			repo.SuiteResult = filepath.Join(dir, "suite-result-"+l.name+".json")
			if err := copyReadOnly(l.suiteFile, repo.SuiteResult); err != nil {
				return reviewSessionInputs{}, reviewStop(fmt.Sprintf("Copying %s into the review's inputs failed, so the review did not start", strconv.Quote(l.suiteFile)), shownError(err))
			}
		}
		if err := repo.check(); err != nil {
			return reviewSessionInputs{}, err
		}
		r.ReviewSession.Repositories = append(r.ReviewSession.Repositories, repo)
	}
	return r, nil
}

// previousFile writes previous_findings into dir, read-only, and returns its path; "" when
// the run has no findings or the group has none from the rounds before.
func (p *reviewJoinPlan) previousFile(dir string) (string, error) {
	if p.findings == nil {
		return "", nil
	}
	data, err := previousFindings(p.round, p.stage, p.roles, p.found)
	if err != nil {
		return "", findingsFileStop(err, "previous_findings", "the review did not start")
	}
	var file findingsFile
	if err := json.Unmarshal(data, &file); err != nil {
		return "", err
	}
	if len(file.Findings) == 0 {
		return "", nil
	}
	path := filepath.Join(dir, openFindingsFile)
	if err := os.WriteFile(path, data, 0o444); err != nil {
		return "", reviewStop(fmt.Sprintf("Writing %s in the review's inputs failed, so the review did not start", strconv.Quote(path)), shownError(err))
	}
	return path, nil
}

// reviewModesStop is err, the error of a change of a mode of a folder or file of the
// review, as a stop of the review join.
func reviewModesStop(err error) error {
	return withCause(reviewStop("qory could not set the modes of the review's folders, so the review did not start", shownError(err)), err)
}

// copyReadOnly copies the regular file src to dst, a new file of mode 0444. A link is an
// error.
func copyReadOnly(src, dst string) error {
	if info, err := os.Lstat(src); err != nil || !info.Mode().IsRegular() {
		return fmt.Errorf("%s is not a regular file", strconv.Quote(src))
	}
	if err := copyFile(src, dst); err != nil {
		return err
	}
	return os.Chmod(dst, 0o444)
}

// artifactIndex is the artifact index of the work item, read through the run API; nil
// when the server has the feature workflow_model off. what names the file of the review
// that the index is read for, such as "build report", in a stop.
func (p *reviewJoinPlan) artifactIndex(ctx context.Context, what string) (*runapi.Index, error) {
	index, err := p.client.Artifacts(ctx)
	if featureOff(err) {
		return nil, nil
	}
	if err != nil {
		return nil, withCause(reviewStop("Reading the "+what+" failed, so the review did not start", shownError(err)), err)
	}
	return index, nil
}

// criteriaIDs is the ids of the criteria of v, the version of the acceptance criteria
// that the run reads, that are not removed, see [liveCriterionIDs]; why is the cause when
// qory cannot read the version: it has no one file <type>.json, the file has more than 16
// MiB, or it is no document of acceptance criteria. A failed download stops the review.
func (p *reviewJoinPlan) criteriaIDs(ctx context.Context, v runapi.Version) (ids []string, why string, err error) {
	file := p.steps.criteriaType + ".json"
	switch {
	case len(v.Files) != 1 || v.Files[0].Filename != file:
		return nil, fmt.Sprintf("Version %d of the acceptance criteria has no one file %s.", v.Number, file), nil
	case v.Files[0].Size > maxLockFileBytes:
		return nil, fmt.Sprintf("Version %d of the acceptance criteria has more than 16 MiB.", v.Number), nil
	}
	var buf bytes.Buffer
	if err := p.client.Download(ctx, v.ID, v.Files[0], &buf); err != nil {
		return nil, "", withCause(reviewStop("Fetching the acceptance criteria failed, so the review did not start", shownError(err)), err)
	}
	ids, _, ok := liveCriterionIDs(buf.Bytes())
	if !ok {
		return nil, fmt.Sprintf("Version %d of the acceptance criteria is no document of acceptance criteria.", v.Number), nil
	}
	return ids, "", nil
}

// scenarioTitles is the title of each demo scenario of ids, by id, from the newest demo
// evidence of the scenario that the stage wrote. The harness makes failed_scenarios from
// that version, and Qory Apiary shows its title. A scenario whose evidence qory cannot
// read has none.
func (p *reviewJoinPlan) scenarioTitles(ctx context.Context, index *runapi.Index, ids []string) map[string]string {
	titles := map[string]string{}
	for _, id := range ids {
		found := newestOfType(index, demoEvidenceType, id, p.stage)
		if found == nil || len(found.Files) != 1 {
			continue
		}
		var buf bytes.Buffer
		var evidence struct {
			Title string `json:"title"`
		}
		if p.client.Download(ctx, found.ID, found.Files[0], &buf) == nil && json.Unmarshal(buf.Bytes(), &evidence) == nil {
			titles[id] = evidence.Title
		}
	}
	return titles
}

// stageFile fetches the newest version of the artifact type typ that the stage wrote, of
// those that index lists, a version that is neither cancelled nor a withdrawal, into the
// new folder dir, as one read-only file, and returns its path; "" when no version
// qualifies or index is nil. The newest is the
// one with the latest time, then the highest number. A version with another number of
// files than one is an error: the member is one file. what names the type in a stop,
// such as "build report". The type is a parameter because the start artifacts of a
// session hold only the plan types that a gate approved, never a type that the stage
// writes, such as build-report or verification.
func (p *reviewJoinPlan) stageFile(ctx context.Context, index *runapi.Index, dir, typ, what string) (string, error) {
	if index == nil {
		return "", nil
	}
	found := newestOfType(index, typ, "", p.stage)
	if found == nil {
		return "", nil
	}
	if len(found.Files) != 1 || !runapi.LocalFilename(found.Files[0].Filename) {
		return "", reviewStop(fmt.Sprintf("Store the %s as one file with a plain name, then start the stage again", what),
			fmt.Sprintf("The newest %s, the version %s, has %d files, so the review did not start", what, found.ID, len(found.Files)))
	}
	if err := os.Mkdir(dir, 0o755); err != nil {
		return "", reviewStop(fmt.Sprintf("Making %s in the inputs folder failed, so the review did not start", strconv.Quote(dir)), shownError(err))
	}
	if err := os.Chmod(dir, 0o755); err != nil {
		return "", reviewModesStop(err)
	}
	path := filepath.Join(dir, found.Files[0].Filename)
	var fetchErr error
	if err := writeFresh(path, func(w io.Writer) error {
		fetchErr = p.client.Download(ctx, found.ID, found.Files[0], w)
		return fetchErr
	}); err != nil {
		// The detail is the error of the download or of the file, without the fix that
		// writeFresh puts in front of it.
		detail := err
		if fetchErr == nil || err != fetchErr {
			if inner := errors.Unwrap(err); inner != nil {
				detail = inner
			}
		}
		return "", withCause(reviewStop("Fetching the "+what+" failed, so the review did not start", shownError(detail)), err)
	}
	if err := os.Chmod(path, 0o444); err != nil {
		return "", reviewModesStop(err)
	}
	return path, nil
}

// check checks the join that the plan's folders are in, right before it starts: join is
// the spec of [reviewJoinSpec], whose mounts are the final bind list and whose Written set
// is the places the container may write. The workspace is the empty working folder,
// read-only. The copy and the working folder are the only mounts of the join that the run
// did not bind, both read-only, and no mount but the reports folder's is writable. The
// reports folder keeps the rules of [checkReviewReports] against the mounts and against
// Written. walled are the mounts of the session's walled home, see [walledHome]: the runtime
// writes its state in the writable one, a new folder of the session.
func (p *reviewJoinPlan) check(join session.SessionSpec, walled []wall.Mount) error {
	join.Mounts = slices.DeleteFunc(slices.Clone(join.Mounts), func(m wall.Mount) bool { return !m.ReadOnly && slices.Contains(walled, m) })
	if !join.WorkspaceReadOnly || join.Dir != p.work {
		return reviewStop("The review's working folder is not the empty folder qory made, so the review did not start",
			fmt.Sprintf("The working folder is %s", strconv.Quote(join.Dir)))
	}
	if err := checkReviewReports(p.reports, p.work, p.artifacts, p.home, join.Mounts, os.Geteuid()); err != nil {
		return err
	}
	if err := p.checkWritten(join.Written); err != nil {
		return err
	}
	readOnly := map[string]int{}
	for _, m := range join.Mounts {
		switch {
		case m.Path == p.reports && m.Target == "":
		case !m.ReadOnly:
			return reviewStop("A mount other than the reports folder is writable, so the review did not start",
				fmt.Sprintf("The mount %s is writable", strconv.Quote(m.Path)))
		case m.Target == "":
			readOnly[m.Path]++
		}
	}
	if readOnly[p.work] != 1 {
		return reviewStop("The review's working folder is not the empty folder qory made, so the review did not start",
			fmt.Sprintf("The working folder is %s", strconv.Quote(p.work)))
	}
	if readOnly[p.copy.Commit()] != 1 {
		return reviewStop("The review has no copy of the commit or no writable reports folder, so it did not start",
			fmt.Sprintf("The copy is %s and the reports folder is %s", strconv.Quote(p.copy.Commit()), strconv.Quote(p.reports)))
	}
	for _, f := range p.further {
		if readOnly[f.folder.Commit()] != 1 {
			// A review join is a session of a run from a run code.
			return fmt.Errorf(textStepBug+"the review has no read-only copy of a further repository.\n"+
				"  The copy is %s, so the review did not start%s", strconv.Quote(f.folder.Commit()), codeUsed)
		}
	}
	if p.stepResults != "" {
		// The step results keep the rules that the Verify session's join checked, on this
		// join's final mounts: the reviewers read what qory wrote, and nothing writes it.
		if err := checkStepResults(p.stepResults, p.work, p.artifacts, p.home, join.Mounts, os.Geteuid()); err != nil {
			// A review join is a session of a run from a run code.
			return fmt.Errorf("%w%s", err, codeUsed)
		}
	}
	return nil
}

// checkWritten stops a join whose places that it may write, written, contain the reports
// folder.
func (p *reviewJoinPlan) checkWritten(written []string) error {
	for _, w := range written {
		if session.Overlap(w, p.reports) == "contains" {
			return reviewStop("The review's reports folder lies in a folder that the session can write, so the review did not start",
				fmt.Sprintf("The session can write %s, which contains %s", strconv.Quote(w), strconv.Quote(p.reports)))
		}
	}
	return nil
}

// stageOutputs is qory.review_session.outputs: for each output of the stage whose type has a
// json_schema, the one file of the newest version that the stage wrote of the type's
// artifact for the run's target, see [outputName], keyed by type. A type with no such
// version is left out. It is nil when none is left or index is nil.
func (p *reviewJoinPlan) stageOutputs(ctx context.Context, index *runapi.Index) (map[string]json.RawMessage, error) {
	if index == nil {
		return nil, nil
	}
	var outputs map[string]json.RawMessage
	for _, o := range p.outputs {
		t := typeOf(p.types, o.Type)
		if t.Schema == nil {
			continue
		}
		// A version of a type with a json_schema has one file, see [runOutputs.ready].
		found := newestOfType(index, t.Name, outputName(t, p.target), p.stage)
		if found == nil || len(found.Files) != 1 {
			continue
		}
		var buf bytes.Buffer
		if err := p.client.Download(ctx, found.ID, found.Files[0], &buf); err != nil {
			return nil, withCause(reviewStop("Fetching the "+shownText(provisioner.ShownType(t.Name))+" failed, so the review did not start", shownError(err)), err)
		}
		if outputs == nil {
			outputs = map[string]json.RawMessage{}
		}
		outputs[t.Name] = buf.Bytes()
	}
	return outputs, nil
}

// newestOfType is the newest version of the artifacts of the type typ, of the name name or
// of any name when name is "", that the stage wrote, leaving out a cancelled version and a
// withdrawal: the one with the latest time, then the highest number. It is nil when no
// version qualifies.
func newestOfType(index *runapi.Index, typ, name, stage string) *runapi.Version {
	var found *runapi.Version
	for _, a := range index.Artifacts {
		if a.Type != typ || name != "" && a.Name != name {
			continue
		}
		for i := range a.Versions {
			v := &a.Versions[i]
			if v.Cancelled || v.Withdrawn || v.StageID == nil || *v.StageID != stage {
				continue
			}
			if found == nil || v.At > found.At || v.At == found.At && v.Number > found.Number {
				found = v
			}
		}
	}
	return found
}
