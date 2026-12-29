package cmd

import (
	"bytes"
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

	"github.com/qoryai/qory/internal/commitcopy"
	"github.com/qoryai/qory/internal/exports"
	"github.com/qoryai/qory/internal/foragerdir"
	"github.com/qoryai/qory/internal/hostrun"
	"github.com/qoryai/qory/internal/job"
	"github.com/qoryai/qory/internal/membersession"
	"github.com/qoryai/qory/internal/preparation"
	"github.com/qoryai/qory/internal/suite"
	"github.com/qoryai/qory/internal/worktree"
)

// The names of a suite in the text of get_result, and its error for a commit that qory could
// not copy, which the cause follows. The second of each is for a change request folder.
const (
	textSuiteStep     = "the full suite"
	textSuiteStepIn   = "the full suite of %s"
	textSuiteNoCopy   = "The full suite did not start: qory could not copy the commit."
	textSuiteNoCopyIn = "The full suite of %s did not start: qory could not copy its commit."
)

// textMergeBack is the text of a take whose merge of the base, by the name of its branch, failed
// the tests before a workflow that pushes nothing: no workflow starts.
const textMergeBack = "The tests failed after %s was merged in, so the work item went back."

// textFixBelow is the fix of a red suite as the agent reads it, above the proof.
const textFixBelow = "Fix the cause below, then call done again."

// memberWords are the texts of a member's session, in its finding too.
var memberWords = suiteWords{
	timeout:   "The full suite did not finish: it reached its limit of %s.",
	timeoutIn: "The full suite of %s did not finish: it reached its limit of %s.",
	fix:       "Fix the cause in the proof.",
}

// memberSuites is what the full suites after a member's session need, see [memberSuites.runAfter].
type memberSuites struct {
	// suiteSetup is what they need on a machine too, but for spec, walled, said and readsFault,
	// which are not read. Dir of its run is the directory of the run in the cache. heads has
	// the last commit that needs no suite in every folder, "" for none.
	suiteSetup
	// checkout is the root of the checkout that the member works in, and commits the full id
	// of the commit of each folder of the branch at the end of the session, by the folder
	// relative to checkout, "." for checkout.
	checkout string
	commits  map[string]string
	// paths are the entries of worktree.link and worktree.copy of the checkout.
	paths []worktree.Path
	// env is the environment that the member's program gave qory.
	env []string
	// log gets the lines of qory and the output of the suites.
	log io.Writer
}

// memberSuitesEnd is how the full suites after a member's session ended.
type memberSuitesEnd struct {
	// suites has the records for the next session, by [suiteRun.kept] and [suiteRun.started],
	// and the posts of judged, by [suiteRun.report].
	suites *suiteRun
	judged suiteJudgement
	// lines are the lines of qory run so far.
	lines []string
}

// text is what the agent reads: the lines of qory run, those of [suiteRun.report] too once it
// ran, and for a red suite the texts of its finding, with the fix when there is a proof.
func (e *memberSuitesEnd) text() string {
	lines := slices.Clone(e.lines)
	if e.judged.ending.State.Red() {
		t := e.judged.ending.check()
		lines = append(lines, t.problem)
		if t.proof != t.point {
			lines = append(lines, textFixBelow, t.proof)
		}
	}
	return strings.Join(lines, "\n")
}

// runAfter runs the full suites after a member's session as qory run does on a machine, see
// [openSuites], with processes on copies of the commits in place of a container. Its result
// is nil when the session has none to run. A cancel, a folder with no commit and a copy that
// cannot be made are errors: no suite is judged then, and a later call runs them all.
//
// A suite that is red on its commit already runs again: the cause can be on the member's
// computer, such as a taken port.
func (s memberSuites) runAfter(ctx context.Context) (*memberSuitesEnd, error) {
	maskMemberFiles(s.checkout, s.paths)
	end := &memberSuitesEnd{}
	s.said = func(line string) {
		end.lines = append(end.lines, line)
		fmt.Fprintf(s.log, "[qory] %s\n", line)
	}
	folders := folderSuites(s.suiteSetup)
	r := newSuiteRun(s.suiteSetup, s.checkout, folders)
	if r == nil {
		return nil, nil
	}
	r.folders, r.commits, r.words = folders, s.commits, &memberWords
	r.start, r.tested, r.merge, r.base = s.heads["."], testedCommit(s.last), s.merges["."], shownBaseOf(s.branch)
	outputs := map[string][]byte{}
	one := func(name, shown, dir string, full suite.Full, start, tested string, last *suiteRecord) (suite.Outcome, error) {
		skipped := suite.Outcome{State: suite.Skipped}
		commit := s.commits[dir]
		switch {
		case full.Command == "":
			return skipped, nil
		case commit == "":
			return skipped, errors.New(notStartedLineIn(suite.ExitNoHead, suiteText{name: shown}))
		case skips(commit, start, tested) && (commit != tested || !last.outcome.State.Red()):
			return skipped, nil
		}
		got, output, err := s.suite(ctx, shown, dir, full, r.minutes)
		if err == nil {
			outputs[name] = output
		}
		return got, err
	}
	got, err := one(".", "", ".", r.full, r.start, r.tested, s.last)
	if err != nil {
		return nil, err
	}
	for _, f := range folders {
		f.start, f.merge = s.heads[f.dir], s.merges[f.dir]
		for _, repo := range s.branch.Repositories {
			if repo.Dir == f.dir {
				f.repository = preparation.ShownPath(repo.Path)
			}
		}
		if f.got, err = one(f.name, f.repository, f.dir, f.full, f.start, f.tested, s.last.folder(f.name)); err != nil {
			return nil, err
		}
		f.head = f.got.Commit
	}
	// An earlier call for this session can have left its results.
	for name := range outputs {
		if err := os.RemoveAll(r.resultPath(name)); err != nil {
			return nil, exports.HideError(err)
		}
	}
	judged := r.judge(&suiteStep{
		succeeded: true,
		output:    func(name string) []byte { return outputs[name] },
		refused:   func(int) suite.Refused { return suite.Refused{} },
		head:      func() string { return got.Commit },
	}, nil, got, false)
	r.sayEnded(ctx, judged)
	end.suites, end.judged = r, judged
	return end, nil
}

// suite runs the suite that the texts call shown, "" for the checkout's, of the commit of the folder
// dir in a copy, for at most minutes, and returns how it ended and its output.
func (s memberSuites) suite(ctx context.Context, shown, dir string, full suite.Full, minutes int) (got suite.Outcome, output []byte, err error) {
	source := commitcopy.Source{Checkout: filepath.Join(s.checkout, filepath.FromSlash(dir)), Commit: s.commits[dir], Env: s.env}
	if shown == "" {
		source.Paths = s.paths
	} else {
		source.Root = s.checkout
	}
	job.Step(ctx, textFor(shown, textSuiteStep, textSuiteStepIn))
	c, err := commitcopy.Make(ctx, foragerdir.Dir(s.run.Dir()), source)
	if ctx.Err() != nil {
		err = ctx.Err()
	} else if err != nil {
		err = fmt.Errorf("%s\n%w", textFor(shown, textSuiteNoCopy, textSuiteNoCopyIn), err)
	}
	if c != nil {
		// What it cannot remove stays for [removeLeft].
		defer func() { _ = c.Remove() }()
	}
	if err != nil {
		return got, nil, err
	}
	logPaths(s.log, c.PathsInto)
	var b bytes.Buffer
	kept := hostrun.NewLog(&b)
	res, err := hostrun.Run(ctx, hostrun.Command{
		Args: []string{"sh", "-c", full.Command}, Dir: c.Dir, Env: c.Env, Limit: afterLimit(minutes), Log: io.MultiWriter(s.log, kept),
	})
	if res.Cancelled {
		err = ctx.Err()
	}
	if err = errors.Join(err, kept.Close()); err != nil {
		return got, nil, err
	}
	return suite.JudgeCommand(source.Commit, suite.End{TimedOut: res.TimedOut, ExitCode: res.Status()}), b.Bytes(), nil
}

// mergeBefore tests the merges of the base that qory made at the take, before a first workflow that
// pushes nothing, whatever full_suite says, and pushes them when they pass, as mergeWork of a run
// on a machine does. A repository with no test command has them pushed with no test. Red tests push
// nothing: the work item goes back with the requests of such a run, and returned is true. While a
// base conflicts, nothing runs, and the merges stay in the checkout.
func (w *memberWork) mergeBefore(ctx context.Context) (returned bool, err error) {
	if local, conflicts := w.mergeIsLocal(); !local || conflicts || w.state.Session != 1 || canPush(w.code, w.level, w.branch) {
		return false, nil
	}
	d, head := &w.state.Done, w.state.Checkout.Repository.Commit
	// A stop can have come after the verdict.
	if d.Pushed == nil {
		for _, f := range w.folders {
			f.now = f.state.Repository.Commit
		}
		end, err := w.runSuites(ctx, head, true, 0)
		if err != nil {
			return false, err
		}
		red := false
		if end != nil {
			if red, err = end.suites.redBefore(end.judged); err != nil {
				return false, err
			}
			if !w.keepSuites(ctx, end) {
				w.tested(head)
			}
		}
		if !red {
			if err := w.pushMerged(ctx, head); err != nil {
				return false, err
			}
			return false, w.save(membersession.StepFolder)
		}
		if err := w.returnMerge(ctx, end.suites); err != nil {
			return false, err
		}
		d.Pushed = &membersession.Pushed{At: time.Now(), Commit: head}
		if err := w.saveDone(membersession.StepPushed); err != nil {
			return false, err
		}
	}
	return true, w.after(ctx)
}

// returnMerge posts the verdict of the red suites r on the merges, with which the work item goes
// back.
func (w *memberWork) returnMerge(ctx context.Context, r *suiteRun) error {
	if w.findings.active() {
		stage, err := w.findings.stageToReturn(ctx)
		if err != nil {
			return err
		}
		if !stage.canReturn {
			return reviewStop(fmt.Sprintf(textMergeRed, r.base), "")
		}
	}
	r.run = runBefore{w}
	return r.returnBefore(ctx)
}

// runBefore is the run of a session that is not prepared: the checks of what the agent sends are not
// known, and qory's posts need none.
type runBefore struct{ *memberWork }

// RunAPI is the client that sends to the run API as qory.
func (r runBefore) RunAPI() (*http.Client, string, error) {
	now, err := r.calls.withKey(r.calls.now.Load())
	if err != nil {
		return nil, "", err
	}
	return now.run.RunAPI()
}
