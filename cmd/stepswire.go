package cmd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/qoryai/forager/session"
	"github.com/qoryai/forager/wall"

	"github.com/qoryai/qory/internal/preparation"
	"github.com/qoryai/qory/internal/proxygit"
	"github.com/qoryai/qory/internal/runapi"
	"github.com/qoryai/qory/internal/runcopy"
	"github.com/qoryai/qory/internal/secretmask"
	"github.com/qoryai/qory/internal/stack"
	"github.com/qoryai/qory/internal/stepclone"
	"github.com/qoryai/qory/internal/stepmanifest"
	"github.com/qoryai/qory/internal/stepvolume"
)

// The folders of the steps before a session, beside the run's in/, which no mount
// reaches and which goes when the run ends: stepSourcesDir holds the private git source
// of each repository, by its place in the run's list, and stepClonesDir the clone of each
// step while it runs, unless the clones go on a disk image, see [stepClonesDirOf].
const (
	stepSourcesDir = "step-sources"
	stepClonesDir  = "step-clones"
)

// Lines of the steps before a session. textStepsNoRepository is the stop of a run that
// fetches no repository, and textStepStopped is the line of a step that did not run, or
// that qory stopped: its stop line, then the step, and textSessionStarts after it when the
// session starts. textStepsBeside stops a run whose step copies would lie in a place that a
// container of the run binds.
const (
	textStepsNoRepository = "The steps before the session need a repository, and this run fetches no repository.\n" +
		"  The workflow %s runs steps before its session in copies of the run's repositories" + codeUsed
	textStepStopped   = "%s\n  Step %s stopped, and its result has this line."
	textSessionStarts = " The session starts with the results of every step."
	textStepsBeside   = "A folder that the run binds overlaps the folder of the steps before the session.\n" +
		"  The steps before the session run in %s, outside every folder of the session, and the run binds %s, which %s that folder" + codeUsed
)

// textStepsUsedTheLimit is the line of a run whose steps before session 1 used the whole of
// its time limit, with the limit.
const textStepsUsedTheLimit = "Give the run a longer time limit: its checks before the agent used all of %s."

// errStepsUsedTheLimit is the end of the steps before session 1 that used the whole of the
// run's time limit, which they share with the session: the session does not join.
var errStepsUsedTheLimit = errors.New("the steps before the session used the run's time limit")

// stepsSince is the time the steps before session 1 took since they started at start. A
// variable for the tests: a step's minutes are whole minutes, which a test does not wait.
var stepsSince = time.Since

// stepsPlan is what the steps before session 1 of a workflow that declares before_session
// run from, made in the run's setup once the branch is checked out and before the setup
// commands: the step manifest and the lock version it came from, the run's repositories
// with their private git sources, the clones, and the folders. clonesDir is the folder
// that [stepClonesDirOf] returned, and done removes it once the run ends, see
// [stepsPlan.removeClones]. criteria is the version of the acceptance criteria that the
// session reads and the lock is pinned to, of the type before_session.pinned_by.artifact,
// see [beforeSessionVersion]; criteriaType is that type.
type stepsPlan struct {
	workflow     string
	criteria     runapi.Version
	criteriaType string
	manifest     *stepmanifest.Manifest
	source       stepSource
	repos        []stepclone.Repository
	clones       stepClones
	under        string
	clonesDir    string
	done         func() error

	// snapshot is the copy of session 1's launch snapshot in the inputs folder, which the
	// steps read the manifest's inputs from, see [startArtifactsDir].
	snapshot string
}

// removeClones removes the folder of the clones on a disk image, see [stepvolume.ClonesDir].
// qory run calls it as the run ends, after the run's close has stopped every step container.
// The default folder goes with the run's folder.
func (p *stepsPlan) removeClones() {
	if p.done != nil {
		_ = p.done()
	}
}

// stepsSetup is what [planSteps] reads.
type stepsSetup struct {
	run    openedRun
	branch *preparation.WorkBranch
	// stderr gets the line of a fetch that is tried again.
	stderr io.Writer
	// cwd is the working folder, which has the run's checkouts; in the run's inputs
	// folder, whose parent no mount reaches.
	cwd, in string
	// snapshot, plans and written are the session's launch snapshot and the types that
	// [startArtifacts] took.
	snapshot       string
	plans, written []string
	workflow       string
	before         stack.BeforeSession
	// runLimit is the run's time limit, 0 for none.
	runLimit time.Duration
}

// planSteps reads the step manifest of the session, see [readStepManifest], then makes the
// private git source of each repository of s.branch, see [preparation.GitSource], with
// the commit under review, the commit that its branch was cut from, the one it was cut from
// when the checks were locked, and the repository's put_back.base, and the clones of the manifest's steps, see [stepclone.New]. Each source
// is made right after the fetch and the branch's checkout, before the setup or a session
// can write a checkout's .git. A commit that a checkout lacks is fetched by its id through
// the run's host proxy. Before each source, the checkout gets the history down to its
// put_back.base and, in the run's repository, the lock's commit, see [fetchBaseHistory].
//
// The plan is nil, and unlocked is the acceptance criteria that the run reads, for a work
// item that needs no locked check: one with no acceptance criteria, see [noCriteria], such
// as one on the fast track or from a person's change request, and one whose criteria a
// person or a demo checks, with no check Tests, see [untestedCriteria]. It has no lock, so
// the run has no steps.
func planSteps(ctx context.Context, s stepsSetup) (*stepsPlan, *criteriaVersion, error) {
	var client *runapi.Client
	if hasRunAPI(s.run) {
		httpClient, base, err := s.run.RunAPI()
		if err == nil {
			client, err = runapi.New(base, httpClient)
		}
		if err != nil {
			return nil, nil, lockReadFailed(s.before, s.workflow, err)
		}
	}
	p, unlocked, err := readSteps(ctx, client, s)
	if p == nil || err != nil {
		return nil, unlocked, err
	}
	h, err := s.run.HostProxy()
	if err != nil {
		return nil, nil, noHostProxy(err, true, true)
	}
	secretmask.Default().AddURLPassword(h.proxy.URL)
	defer h.close()
	h.proxy.Notice = proxygit.NewNotice(s.stderr)
	if err := p.makeSources(ctx, s, h.proxy); err != nil {
		return nil, nil, err
	}
	return p, nil, nil
}

// readSteps is the part of [planSteps] that reads which steps run, through client: the plan
// without its repositories and clones.
func readSteps(ctx context.Context, client *runapi.Client, s stepsSetup) (*stepsPlan, *criteriaVersion, error) {
	none, err := noCriteria(ctx, client, s.before, s.workflow)
	if err != nil {
		return nil, nil, err
	}
	if none {
		return nil, &criteriaVersion{none: true, ids: []string{}}, nil
	}
	if unlocked := untestedCriteria(s.snapshot, s.plans, s.written, s.workflow, s.before); unlocked != nil {
		return nil, unlocked, nil
	}
	m, src, criteria, err := readStepManifest(ctx, client, s.snapshot, s.plans, s.written, s.workflow, s.before, s.runLimit)
	if err != nil {
		return nil, nil, err
	}
	if s.branch == nil || len(s.branch.Repositories) == 0 {
		return nil, nil, fmt.Errorf(textStepsNoRepository, s.workflow)
	}
	return &stepsPlan{workflow: s.workflow, criteria: criteria, criteriaType: s.before.PinnedBy.Artifact,
		snapshot: filepath.Join(s.in, startArtifactsDir), manifest: m, source: src, under: filepath.Dir(s.in)}, nil, nil
}

// makeSources is the part of [planSteps] that makes the private git source of each
// repository of s.branch, whose checkouts are in s.cwd, and the clones with their folder. It
// fetches what a checkout lacks through read.
func (p *stepsPlan) makeSources(ctx context.Context, s stepsSetup, read proxygit.Proxy) error {
	sources := filepath.Join(p.under, stepSourcesDir)
	if err := os.Mkdir(sources, 0o700); err != nil {
		return fmt.Errorf(textStepDisk+"qory could not make the folder of the git sources.\n%w", err)
	}
	for i, r := range s.branch.Repositories {
		locked := lockCommits(p.manifest, p.source, r)
		if err := fetchBaseHistory(ctx, s, p.source, r, read, locked); err != nil {
			return err
		}
		source := filepath.Join(sources, strconv.Itoa(i))
		repo, commits := stepCloneRepository(r.AtCheckout(), source), putBackBases(p.manifest, r)
		if base := s.branch.BaseIn(i); base != nil {
			// A merge of the base moves the branch's base, and a locked check may name the
			// one that the branch had when the checks were locked.
			before, err := preparation.MergeBasesWith(ctx, s.cwd, os.Environ(), s.branch, r, read, base.Commit, locked...)
			if err != nil {
				return fmt.Errorf("%w%s", err, codeUsed)
			}
			repo.Bases = append([]string{base.Commit}, before...)
			commits = append(commits, repo.Bases...)
		}
		if err := preparation.GitSource(ctx, s.cwd, os.Environ(), s.branch, r.AtCheckout(), read, source, commits...); err != nil {
			return fmt.Errorf("%w%s", err, codeUsed)
		}
		p.repos = append(p.repos, repo)
	}
	clones, err := newStepClones(p.manifest, p.repos)
	if err != nil {
		return fmt.Errorf("%w%s", err, codeUsed)
	}
	p.clones = clones
	clonesDir := stepClonesFolder(p.under)
	if err := os.Mkdir(clonesDir, 0o700); err != nil {
		return fmt.Errorf(textStepDisk+"qory could not make the folder of the step copies.\n%w", err)
	}
	// The one call, before the first clone: it may set the cause of each clone's stop. ctx
	// has the setup's deadline, the only limit on hdiutil.
	p.clonesDir, p.done = stepClonesDirOf(ctx, clonesDir, clones)
	return nil
}

// stepClonesDirOf is the folder for the clones in dir that c makes, and what removes it,
// see [stepvolume.ClonesDir]: on a Mac whose disk ignores letter case, a folder on a
// case-sensitive disk image. A variable for the tests, so that no test attaches an image.
var stepClonesDirOf = func(ctx context.Context, dir string, c stepClones) (string, func() error) {
	return stepvolume.ClonesDir(ctx, dir, c)
}

// stepClonesFolder is the default folder of the clones of the steps, under the folder
// above the run's in/: the one place where the run chooses it. It does not exist yet, and
// no mount reaches it. On a Mac whose disk ignores letter case, [stepClonesDirOf] puts the
// clones on a disk image instead.
func stepClonesFolder(under string) string { return filepath.Join(under, stepClonesDir) }

// newStepClones makes the clones of the steps of m, see [stepclone.New]. A variable for
// the tests, whose temporary folder may be on a volume that ignores letter case, where
// stepclone makes no clone.
var newStepClones = func(m *stepmanifest.Manifest, repos []stepclone.Repository) (stepClones, error) {
	c, err := stepclone.New(m, repos)
	if err != nil {
		return nil, err
	}
	return c, nil
}

// historyStep and historyLimit are the commits that each fetch of [fetchBaseHistory] adds
// below the head of a checkout, and the most that it fetches below it in all; docs/run.md
// states the limit. Variables for the tests.
var historyStep, historyLimit = 100, 2000

// The stops of a run whose checkout does not have, below its head, a commit that the lock
// version was written at, see [fetchBaseHistory]: in the run's repository, a put_back.base
// commit or the document's commit; in a further repository, its put_back.base commit.
const (
	textNotOnBranch = "The commit of a version of an artifact is not in the history that qory fetched.\n" +
		"  Version %[2]d of %[3]s, which the workflow %[1]s pushed, was written at commit %[4]s of %[5]s. That commit is not among the %[6]d commits below commit %[7]s, " +
		"which this run checks out" + codeUsed
	textNotOnDefault = "The commit of a version of an artifact is not in the history that qory fetched.\n" +
		"  Version %[2]d of %[3]s, which the workflow %[1]s pushed, was written at commit %[4]s of %[5]s. That commit is not among the %[6]d commits below commit %[7]s, " +
		"the head of the default branch of %[8]s" + codeUsed
)

// lockCommits are the commits of the repository r that the checks were locked at: its
// put_back.base commits of m and, for the run's repository when m has any put_back.base, the
// member commit of the lock document src, which the harness's checks look for there whichever
// repository the bases are of.
func lockCommits(m *stepmanifest.Manifest, src stepSource, r preparation.WorkRepository) []string {
	commits := putBackBases(m, r)
	if r.Dir == "." && m.PutBack != nil && len(m.PutBack.Base) > 0 {
		var doc struct {
			Commit string `json:"commit"`
		}
		if json.Unmarshal(src.Data, &doc) == nil && doc.Commit != "" {
			commits = append(commits, doc.Commit)
		}
	}
	return commits
}

// fetchBaseHistory fetches into the checkout of r, through read, the history from its head
// down to each of commits, its [lockCommits], see [preparation.FetchHistory]. The checks find
// each commit as an ancestor of the head with git. A checkout with none of these commits
// fetches nothing. A commit that is no ancestor within [historyLimit] commits stops the run with [textNotOnBranch] or, in a further repository,
// whose checkout is its default branch's head, [textNotOnDefault].
func fetchBaseHistory(ctx context.Context, s stepsSetup, src stepSource,
	r preparation.WorkRepository, read proxygit.Proxy, commits []string) error {
	if len(commits) == 0 {
		return nil
	}
	missing, err := preparation.FetchHistory(ctx, s.cwd, os.Environ(), s.branch, r, read, historyStep, historyLimit, commits...)
	if err != nil {
		return fmt.Errorf("%w%s", err, codeUsed)
	}
	if missing == "" {
		return nil
	}
	path := preparation.ShownPath(r.Path)
	if r.Dir != "." && !r.Listed {
		return fmt.Errorf(textNotOnDefault, s.before.PushedBy, src.Version, src.Artifact, shortCommit(missing), path,
			historyLimit, shortCommit(r.Commit), path)
	}
	return fmt.Errorf(textNotOnBranch, s.before.PushedBy, src.Version, src.Artifact, shortCommit(missing), path,
		historyLimit, shortCommit(r.Commit))
}

// stepRepository is the name of the repository r in a step manifest: the folder's name for
// a listed change request in a folder other than ".", so two folders of one repository have
// two names, and its path on the run's system for any other.
func stepRepository(r preparation.WorkRepository) string {
	if changeRequestFolder(r) {
		return r.Name
	}
	return r.Path
}

// changeRequestFolder reports whether r is the folder of a listed change request other than
// the working folder.
func changeRequestFolder(r preparation.WorkRepository) bool { return r.Listed && r.Dir != "." }

// stepCloneRepository is r for [stepclone.New], with source its private git source: by its
// name in a step manifest, see [stepRepository], and for a change request folder with its
// path too, so that stepclone stops a manifest with a value that is both a name and a path.
func stepCloneRepository(r preparation.WorkRepository, source string) stepclone.Repository {
	repo := stepclone.Repository{Name: stepRepository(r), Dir: r.Dir, Commit: r.Commit, Source: source}
	if changeRequestFolder(r) {
		repo.Path = r.Path
	}
	return repo
}

// putBackBases are the commits of put_back.base of m for the repository r, by its name, see
// [stepRepository]: an entry with no repository is the run's repository, the one at ".".
func putBackBases(m *stepmanifest.Manifest, r preparation.WorkRepository) []string {
	if m.PutBack == nil {
		return nil
	}
	var out []string
	for _, b := range m.PutBack.Base {
		if b.Repository == stepRepository(r) || b.Repository == "" && r.Dir == "." {
			out = append(out, b.Commit)
		}
	}
	return out
}

// runPlannedSteps runs the steps of p in run, see [runSteps], as session number, with the
// Forager files, the written places and the limits of spec, on ctx, whose deadline is the
// run's time limit. Each step that stopped gets its line through said. The line does not say
// that the session starts once the deadline has passed, as the run ends, or for a step that
// the app stopped, as the work item can return then, see [failedOnTheChange]. It returns the
// folder of the step results.
//
// Before the first step, the folders of the clones and of the results must lie outside
// the checkout, spec.Dir, which the setup container writes, and outside every mount of
// the session: no other container of the run reaches a clone or a result. A cancel of ctx
// returns ctx's error, never the line of the step that it cut short, so the run shows the
// cancel.
func runPlannedSteps(ctx context.Context, p *stepsPlan, run stepRunner, spec *runSpec, number int, said func(string)) (string, error) {
	places := []string{spec.Dir}
	for _, m := range spec.Mounts {
		places = append(places, m.Path)
	}
	for _, dir := range []string{p.clonesDir, stepResultsDir(p.under, number)} {
		for _, place := range places {
			if how := session.Overlap(place, dir); how != "" {
				return "", fmt.Errorf(textStepsBeside, strconv.Quote(dir), strconv.Quote(place), how)
			}
		}
	}
	helper := ""
	if d, ok := spec.Wall.(*wall.Docker); ok {
		helper = d.Helper
	}
	folder, stops, err := runSteps(ctx, stepsRun{
		run: run, clones: p.clones, manifest: p.manifest, repos: p.repos, source: p.source,
		under: p.under, number: number, clonesDir: p.clonesDir,
		foragerFiles: spec.ForagerFiles, written: spec.Written, limits: spec.Limits, spec: spec.SessionSpec,
		snapshot: p.snapshot, helper: helper, said: said,
	})
	if ctx.Err() != nil && !pastDeadline(ctx) {
		if folder != "" {
			_ = runcopy.RemoveFolder(folder)
		}
		return "", ctx.Err()
	}
	if err != nil {
		return "", err
	}
	for _, s := range stops {
		pass, _, _ := strings.Cut(s.step, "/")
		first, _, _ := strings.Cut(s.line, "\n")
		said(stepStopLine(s, !pastDeadline(ctx) && !stoppedByApp(folder, pass, first)))
	}
	return folder, nil
}

// stepStopLine is [textStepStopped] for s: its stop line, each line after the first
// indented by two spaces, and the step, with [textSessionStarts] when starts is true.
func stepStopLine(s stepStop, starts bool) string {
	line := fmt.Sprintf(textStepStopped, strings.ReplaceAll(s.line, "\n", "\n  "), stepText(s.step))
	if starts {
		line += textSessionStarts
	}
	return line
}

// stepsMount is the read-only mount of the step results at folder that the session gets.
func stepsMount(folder string) wall.Mount { return wall.Mount{Path: folder, ReadOnly: true} }
