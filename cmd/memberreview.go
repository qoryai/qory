package cmd

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/qoryai/integrations/contracts"

	"github.com/qoryai/qory/internal/filecall"
	"github.com/qoryai/qory/internal/foragerdir"
	"github.com/qoryai/qory/internal/job"
	"github.com/qoryai/qory/internal/membersession"
	"github.com/qoryai/qory/internal/preparation"
	"github.com/qoryai/qory/internal/reviewcopy"
	"github.com/qoryai/qory/internal/runcopy"
	"github.com/qoryai/qory/internal/stack"
	"github.com/qoryai/qory/internal/suite"
)

// A review in a member's session is the review join of a run on a machine, see
// [planReviewJoin] and [planVerifyReview], without the join: the member's program starts the
// reviewers on this computer. They read a copy of the commit that the run pushed, never the
// checkout, and leave their reports in a folder of .qory, where Codex's sandbox lets them write.
// done makes the round and its verdict from the reports, see [findingsRun.finishReview], once the
// hooks at the end of the review ran, as on a machine.

const (
	textReviewAgain = "Start each reviewer named here, then call done again:\n  %s"

	stepReviewCopied = "preparing the review"
	stepReports      = "reading the reports"
)

// reviewReports is the folder of the reports in .qory.
const reviewReports = "review-reports"

// reviewCopies begins the name of each copy for the reviewers in the folder of the run.
const reviewCopies = "review-copy-"

// reviewTries is how often done takes the reports of a review: with one of them missing or not
// valid at the last try, the run ends as on a machine. The end check of the harness has as many.
const reviewTries = 3

// memberReviewPlan is the review of the session number.
type memberReviewPlan struct {
	*reviewJoinPlan
	number int
}

// reviewBefore prepares the review of the session and puts it into q. in is the folder of the
// inputs, and snapshot has the artifacts at the start of the session. The reviewers of a session
// that goes on in the same program can work already, so it keeps its copy.
func (w *memberWork) reviewBefore(ctx context.Context, in, snapshot string, goesOn bool, q *qoryInputs) error {
	kept := w.calls.review
	if !goesOn || kept == nil || kept.number != w.state.Session {
		w.calls.review = nil
		p, err := w.planReview(ctx, in, snapshot, goesOn)
		if err != nil {
			return err
		}
		if !goesOn {
			if err := p.noteVerdict(ctx); err != nil {
				return err
			}
			w.state.Findings.Verdict = p.verdictBefore
		}
		w.findings.verdictBefore, p.verdictBefore = w.state.Findings.Verdict, w.state.Findings.Verdict
		kept = &memberReviewPlan{p, w.state.Session}
		w.calls.review = kept
	}
	w.review = kept.reviewJoinPlan
	w.review.kept = &keptRound{w.round(), w.saveRound}
	r, err := w.review.inputs(ctx, in)
	if err != nil {
		return err
	}
	q.ReviewSession, q.StepResults = &r.ReviewSession, w.review.stepResults
	if !w.review.verify {
		w.findings.begin(w.branch, true)
	}
	return nil
}

// planReview is the plan of the review, with its copy made. See [continuedReview] for what the
// review reads.
func (w *memberWork) planReview(ctx context.Context, in, snapshot string, goesOn bool) (*reviewJoinPlan, error) {
	workflows, code := w.harness.workflows, w.code
	level, before, ok, err := continuedReview(ctx, w, code, workflows, harnessStage(w.harness.rep, code.process))
	if err != nil {
		return nil, err
	}
	if !ok || !code.shared || w.level != stack.AccessRead || w.branch == nil {
		return nil, errors.New(textReviewHere)
	}
	at := w.state.Checkout.Repository
	// The commit that the last session ended at, not one that the checkout has since.
	commit := cmp.Or(w.state.Push.Head, at.Start)
	branch := w.pushedBranch(commit)
	last, starts := w.reviewSuites(commit)
	s := reviewJoinSetup{
		run: w, system: code.targetRef.Address.System, workflow: code.workflow, commit: commit, base: at.Start, source: w.place.GitDir,
		root: w.place.Root, cwd: w.place.Root, home: w.home, branch: branch, in: in, number: w.state.Session, runtime: w.runtime,
		suite: last, starts: starts, folderCommands: code.folderCommands(),
		noTest: w.harness.conf.Commands.Test == "", findings: w.findings, res: w.harness.res, target: code.targetRef,
	}
	if s.types, err = code.deliveredTypes(w.harness.types); err != nil {
		return nil, err
	}
	var p *reviewJoinPlan
	if level == stack.AccessWriteNoPush {
		ran := w.calls.steps
		if ran == nil || ran.workflow != before || !slices.Equal(ran.commits, commitsIn(branch)) {
			if ran, err = w.runSteps(ctx, before, branch, commit, snapshot); err != nil {
				return nil, err
			}
		}
		s.snapshot, s.targetVersion, s.fromChangeRequest = code.snapshot, code.target.Version, code.fromChangeRequest()
		s.steps, s.stepResults, s.unlocked, s.notMet = ran.plan, ran.folder, ran.unlocked, ran.notMet
		p, err = s.verified(ctx)
	} else {
		p, err = s.pushed(ctx)
	}
	if err != nil {
		return nil, err
	}

	job.Step(ctx, stepReviewCopied)
	from, err := w.remote(code.fetchTarget())
	if err != nil {
		return nil, err
	}
	p.source, p.base, err = preparation.ReviewAsMember(ctx, w.place, from, w.dir, w.Dir(), preparation.MemberReview{
		System: s.system, Path: at.Path, Commit: commit, Stored: p.base, Cut: p.cut,
	})
	if err != nil {
		return nil, err
	}
	for i, f := range w.folders {
		l := &p.listed[i]
		l.source, l.base, err = preparation.ReviewAsMember(ctx, f.place, from.Of(l.path), f.place.Root, w.Dir(), preparation.MemberReview{
			System: s.system, Path: l.path, Commit: l.commit, Stored: l.base, Cut: l.cut,
		})
		if err != nil {
			return nil, f.in(err)
		}
	}
	run := w.folder.RunDir(w.state.ID)
	if err := removeReviewCopies(run); err != nil {
		return nil, stateFailed(err)
	}
	if p.copy, err = reviewcopy.New(run.Path(reviewCopies + strconv.Itoa(s.number))); err != nil {
		return nil, reviewCopyStop(err)
	}
	if err := p.listedCopies(string(run), s.number); err != nil {
		return nil, err
	}
	if err := p.planFurtherCopies(string(run), s.number); err != nil {
		return nil, err
	}
	if p.reports, err = w.makeReviewReports(goesOn); err != nil {
		return nil, stateFailed(err)
	}
	return p, p.makeCopy(ctx, copyHere, w.log)
}

// lastSuite is the last full suite of the run with those of the folders, nil for none. A restart
// leaves the last green ones.
func (w *memberWork) lastSuite() *suiteRecord {
	if w.calls.suite != nil {
		return w.calls.suite
	}
	last := savedSuite(w.state.Suite)
	commands := w.code.folderCommands()
	for _, f := range w.folders {
		name := f.state.Repository.Name
		if commands[name].Test == "" {
			continue
		}
		if last == nil {
			last = &suiteRecord{}
		}
		if last.folders == nil {
			last.folders = map[string]*suiteRecord{}
		}
		last.folders[name] = savedSuite(f.state.Suite)
	}
	return last
}

// savedSuite is the record of saved, a green suite, nil for none.
func savedSuite(saved membersession.Suite) *suiteRecord {
	if saved.Commit == "" {
		return nil
	}
	return &suiteRecord{path: saved.Path, head: saved.Commit, outcome: suite.Outcome{State: suite.Passed, Commit: saved.Commit}}
}

// saveSuite puts last, a green suite, into saved, unless it has no commit.
func saveSuite(saved *membersession.Suite, last *suiteRecord) {
	if commit := testedCommit(last); commit != "" {
		saved.Commit, saved.Path = commit, last.path
	}
}

// reviewSuites is the last full suite for the review of commit, and the commit that the last session
// started at in each folder, see [suiteRun.started].
func (w *memberWork) reviewSuites(commit string) (*suiteRecord, map[string]string) {
	starts := map[string]string{".": cmp.Or(w.state.Suite.Start, commit)}
	for _, f := range w.folders {
		starts[f.state.Repository.Name] = cmp.Or(f.state.Suite.Start, f.pushed())
	}
	return w.lastSuite(), starts
}

// copyHere is the [copyRunner] of a member's review, on this computer.
func copyHere(ctx context.Context, s reviewcopy.Session, _ string, folder reviewcopy.Folder, _ string, out io.Writer) ([]reviewcopy.Entry, error) {
	limited, cancel := context.WithTimeout(ctx, runcopy.SessionMax)
	defer cancel()
	runErr := s.RunHere(limited, out)
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	left, err := folder.Result()
	switch {
	case err == nil && runErr == nil:
		return left, nil
	case err == nil, !errors.As(runErr, new(*exec.ExitError)) && runErr != nil:
		return nil, withCause(reviewStop("The commit was not copied, so the review did not start", shownError(runErr)), runErr)
	}
	return nil, reviewCopyStop(err)
}

// removeReviewCopies removes the copies for the reviewers from the folder of the run.
func removeReviewCopies(run foragerdir.Dir) error {
	copies, err := filepath.Glob(run.Path(reviewCopies + "*"))
	for _, c := range copies {
		err = errors.Join(err, runcopy.RemoveFolder(c))
	}
	return err
}

// makeReviewReports makes the folder of the reports, empty unless the session goes on, and returns
// its path. It goes through no link, and git leaves the folder out.
func (w *memberWork) makeReviewReports(goesOn bool) (string, error) {
	qory, err := w.openQory()
	if err != nil {
		return "", err
	}
	defer qory.Close()
	if !goesOn {
		if err := qory.RemoveAll(reviewReports); err != nil {
			return "", err
		}
	}
	dir, err := filecall.OpenDir(qory, reviewReports, true)
	if err != nil {
		return "", err
	}
	defer dir.Close()
	return filepath.Join(w.place.Root, ".qory", reviewReports), ignoreAll(dir)
}

// reviewed is the head under review, for the check of a verdict, nil for a session that is no
// review.
func (w *memberWork) reviewed() *reviewedHead {
	if w.review == nil {
		return nil
	}
	head := w.review.reviewed()
	head.checkout = w.place.Root
	return head
}

// passReports is the part of [memberWork.pass] of a review: each expected reviewer left a valid
// report. The agent gets those that are missing or not valid, until the last try.
func (w *memberWork) passReports(ctx context.Context) error {
	job.Step(ctx, stepReports)
	missing, err := w.findings.missingReports(ctx, w.review)
	if err != nil {
		return err
	}
	if round := w.round(); len(missing) > 0 && round.Tries+1 < reviewTries {
		round.Tries++
		if err := w.saveDone(membersession.StepChecked); err != nil {
			return err
		}
		var causes []string
		for _, m := range missing {
			causes = append(causes, m.cause())
		}
		return &fixError{fmt.Errorf(textReviewAgain, strings.Join(causes, "\n  "))}
	}
	for i, f := range w.folders {
		f.state.Head = w.review.listed[i].commit
	}
	w.state.Done.Head, w.state.Done.Pushed = w.review.commit, &membersession.Pushed{At: time.Now()}
	return w.saveDone(membersession.StepPushed)
}

// round is what the state keeps of the review's round.
func (w *memberWork) round() *membersession.Round {
	if w.state.Done.Round == nil {
		w.state.Done.Round = &membersession.Round{}
	}
	return w.state.Done.Round
}

// saveRound writes the state of the run.
func (w *memberWork) saveRound() error {
	if err := w.folder.Save(w.state); err != nil {
		return &fixError{stateFailed(err)}
	}
	return nil
}

// missingReports are the expected reviewers of p that left no valid report, as
// [findingsRun.finishReview] finds them.
func (f *findingsRun) missingReports(ctx context.Context, p *reviewJoinPlan) ([]roleReport, error) {
	if p.findings == nil {
		return nil, nil
	}
	_, _, reports, err := f.recordedVerdict(ctx, p)
	if err != nil {
		return nil, err
	}
	found, err := f.poster.read(ctx, "the review did not end")
	if err != nil {
		return nil, err
	}
	_, missing, err := f.roundEvents(p, found, reports)
	return missing, err
}

// keptRound keeps the round of a member's review, so that a call after a stop posts nothing twice.
// It is nil for a run on a machine, which ends at a stop.
type keptRound struct {
	*membersession.Round
	// save writes the state of the run.
	save func() error
}

// toPost is what is left to post of events, those of the round for found: nothing when a call
// before posted them. again are the events for the findings that call read.
func (k *keptRound) toPost(found contracts.Findings, events []contracts.FindingsPostEvent, again func(contracts.Findings) ([]contracts.FindingsPostEvent, error)) ([]contracts.FindingsPostEvent, error) {
	if k == nil {
		return events, nil
	}
	if k.Before != nil {
		earlier, err := again(*k.Before)
		if err != nil {
			return nil, err
		}
		if len(earlier) > 0 {
			stored, err := findingsStored(contracts.FindingsPost{Events: maskedEvents(earlier)}, *k.Before, found)
			if err != nil {
				return nil, err
			}
			if stored {
				return nil, nil
			}
		}
	}
	k.Before = &found
	return events, k.save()
}

// posted is called with the newest verdict of the run once the findings of the round are posted,
// before qory sends its verdict.
func (k *keptRound) posted(newest string) error {
	if k == nil {
		return nil
	}
	k.Posted, k.Verdict = true, newest
	if err := k.save(); err != nil {
		return err
	}
	return memberStop(membersession.StepRound)
}

// sent reports whether a call before sent the verdict of the round: newest, the newest one of the
// run now, is another than before it.
func (k *keptRound) sent(newest string) bool {
	return k != nil && k.Posted && newest != k.Verdict
}
