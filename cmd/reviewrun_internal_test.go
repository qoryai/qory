package cmd

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/qoryai/integrations/contracts"

	"github.com/qoryai/qory/internal/compose"
	"github.com/qoryai/qory/internal/preparation"
	"github.com/qoryai/qory/internal/report"
	"github.com/qoryai/qory/internal/runapi"
	"github.com/qoryai/qory/internal/stack"
	"github.com/qoryai/qory/internal/suite"
)

// stageA is the id of a stage of the work item, as a finding has it.
const stageA = "st_aaaaaaaaaa"

// stagedRun is a findingsRun of a work item whose stage has a round, over calls.
func stagedRun(t *testing.T, calls findingsCalls) *findingsRun {
	t.Helper()
	var snapshot runapi.Snapshot
	if err := json.Unmarshal([]byte(`{"stage":{"id":"st_8w3k0q9t2v","name":"Build","slug":"build","round":2,"rounds":3,"state":null}}`), &snapshot); err != nil {
		t.Fatal(err)
	}
	return &findingsRun{poster: newFindingsPoster(calls), code: &codeRun{snapshot: &snapshot}, target: ledgerTarget}
}

// TestTheStageInAFindingIsTheStageID: a red suite raises its finding on the id of the stage
// that GET work-item gives, whatever the stage's name and slug, with or without rounds, as
// the findings contract has the stage.
func TestTheStageInAFindingIsTheStageID(t *testing.T) {
	for _, c := range []struct {
		name, stage, want string
	}{
		{"a slug", `{"id":"st_8w3k0q9t2v","name":"Code review","slug":"code-review","round":1,"rounds":2}`, "st_8w3k0q9t2v"},
		{"no slug", `{"id":"st_3x7n1p5r9z","name":"Code review","round":1,"rounds":2}`, "st_3x7n1p5r9z"},
		{"no loop", `{"id":"st_8w3k0q9t2v","name":"Build","slug":"build","round":1,"rounds":null}`, "st_8w3k0q9t2v"},
	} {
		t.Run(c.name, func(t *testing.T) {
			var snapshot runapi.Snapshot
			if err := json.Unmarshal([]byte(`{"stage":`+c.stage+`}`), &snapshot); err != nil {
				t.Fatal(err)
			}
			api := newFakeAPI(t)
			api.stage = c.stage
			fake := newFakeApiary()
			f := &findingsRun{poster: newFindingsPoster(fake), run: apiRun{api: api}, code: &codeRun{snapshot: &snapshot}, target: ledgerTarget}
			if _, err := f.postSuite(t.Context(), endingOf(nil, suite.Outcome{State: suite.Failed}, nil)); err != nil {
				t.Fatal(err)
			}
			if len(fake.bodies) != 1 || len(fake.bodies[0].Events) != 1 || fake.bodies[0].Events[0].Stage != c.want {
				t.Errorf("the posts are %+v, want one raise on the stage %q", fake.bodies, c.want)
			}
		})
	}
}

// reviewGroupResult is a compose result whose workflow review-changes has the review group
// reviewers, with the members code-reviewer and test-reviewer.
func reviewGroupResult() *compose.Result {
	return &compose.Result{
		Stack:  &stack.Stack{Workflows: map[string]stack.Workflow{"review-changes": {ReviewGroup: "reviewers"}}},
		Groups: map[string][]string{"agents/reviewers": {"code-reviewer", "test-reviewer"}},
	}
}

// TestAReviewPlanTakesTheBaseThatQoryApiaryStoresForTheTarget: with findings, the diff
// starts at the stored base of the run's target, and at the run's start when the work item
// has no base for the target, a base for another target, or the run has no findings.
func TestAReviewPlanTakesTheBaseThatQoryApiaryStoresForTheTarget(t *testing.T) {
	const stored = "fedcba9876543210fedcba9876543210fedcba98"
	other := contracts.Target{Collection: "R_2002"}
	for _, c := range []struct {
		name      string
		bases     []contracts.FindingBase
		none      bool
		want      string
		ledger    bool
		wantGets  int
		wantRoles []string
	}{
		{"a stored base", []contracts.FindingBase{{Target: ledgerTarget, Base: stored}}, false, stored, true, 1, []string{"code-reviewer", "test-reviewer"}},
		{"no base", nil, false, headA, false, 1, []string{"code-reviewer", "test-reviewer"}},
		{"the base of another target", []contracts.FindingBase{{Target: other, Base: stored}}, false, headA, false, 1, []string{"code-reviewer", "test-reviewer"}},
		{"a run with no findings", []contracts.FindingBase{{Target: ledgerTarget, Base: stored}}, true, headA, false, 0, nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			fake := newFakeApiary()
			fake.bases = c.bases
			branch := &preparation.WorkBranch{Repositories: []preparation.WorkRepository{{Dir: ".", Path: "acme/shop"}}}
			setup := reviewJoinSetup{workflow: "review-changes", res: reviewGroupResult(), cwd: "/checkout", branch: branch}
			if !c.none {
				setup.findings = stagedRun(t, fake)
			}
			p := &reviewJoinPlan{base: headA}
			if err := p.readLedger(t.Context(), setup, "forge"); err != nil {
				t.Fatal(err)
			}
			if p.base != c.want || p.fromLedger != c.ledger || fake.gets != c.wantGets || !slices.Equal(p.roles, c.wantRoles) {
				t.Errorf("the base is %s (stored %v) after %d GETs with the roles %v, want %s (%v), %d and %v",
					p.base, p.fromLedger, fake.gets, p.roles, c.want, c.ledger, c.wantGets, c.wantRoles)
			}
		})
	}
}

// TestAFoldersReviewStartsAtTheStoredBaseOfItsName: the folder r-35's diff starts at the base
// that Qory Apiary stores for its name, and the working folder's keeps its start, as the
// work item has no base without a name; a folder with no stored base keeps its own. A stored
// base of a folder needs the host proxy, as the working folder's does.
func TestAFoldersReviewStartsAtTheStoredBaseOfItsName(t *testing.T) {
	const stored = "fedcba9876543210fedcba9876543210fedcba98"
	fake := newFakeApiary()
	fake.bases = []contracts.FindingBase{{Target: ledgerTarget, Name: "r-35", Base: stored}}
	branch := &preparation.WorkBranch{Repositories: []preparation.WorkRepository{{Dir: ".", Path: "acme/shop"}}}
	setup := reviewJoinSetup{workflow: "review-changes", res: reviewGroupResult(), cwd: "/checkout", branch: branch, findings: stagedRun(t, fake)}
	p := &reviewJoinPlan{base: headA, listed: []listedReview{{name: "r-35", base: headB}, {name: "r-36", base: headB}}}
	if err := p.readLedger(t.Context(), setup, "forge"); err != nil {
		t.Fatal(err)
	}
	if p.base != headA || p.fromLedger {
		t.Errorf("the working folder's base is %s (stored %v), want its start: the stored base is r-35's", p.base, p.fromLedger)
	}
	if l := p.listed[0]; l.base != stored || !l.fromLedger {
		t.Errorf("r-35's base is %s (stored %v), want the stored %s", l.base, l.fromLedger, stored)
	}
	if l := p.listed[1]; l.base != headB || l.fromLedger {
		t.Errorf("r-36's base is %s (stored %v), want its own", l.base, l.fromLedger)
	}
	err := (&reviewJoinPlan{base: headA, listed: p.listed}).fetchBase(t.Context(), stoppedRun{}, io.Discard)
	if !hasStop(err, "The host proxy did not start, so the review did not start") {
		t.Errorf("a folder's stored base with no host proxy returned %v", err)
	}
}

// TestAReviewPlanStopsWhenTheFindingsAreNotRead: a GET that fails stops the plan with the
// text of the poster, and a plan that was not stopped has the findings it read.
func TestAReviewPlanStopsWhenTheFindingsAreNotRead(t *testing.T) {
	noWaits(t, nil)
	fake := newFakeApiary()
	fake.getFate = func(int) error { return errors.New("no route") }
	p := &reviewJoinPlan{base: headA}
	branch := &preparation.WorkBranch{Repositories: []preparation.WorkRepository{{Dir: ".", Path: "acme/shop"}}}
	err := p.readLedger(t.Context(), reviewJoinSetup{findings: stagedRun(t, fake), res: reviewGroupResult(), branch: branch}, "forge")
	if !hasStop(err, "The findings of the work item are not read, so the review did not start") {
		t.Errorf("a failed GET returned %v", err)
	}
	if fake.gets != findingsGets {
		t.Errorf("%d GETs, want %d", fake.gets, findingsGets)
	}
}

// TestPreviousFindingsFileHoldsTheFindingsOfTheGroupAndNoOtherFile: the file has the
// findings of the group's reviewers of the stage with the round that starts, and is left
// out when the group has none or the run has no findings.
func TestPreviousFindingsFileHoldsTheFindingsOfTheGroupAndNoOtherFile(t *testing.T) {
	mine := apiaryFinding("f1", sourceReviewer, "code-reviewer", stateOpen)
	mine.Stage = stageA
	foreign := apiaryFinding("f2", sourceReviewer, "other-reviewer", stateOpen)
	foreign.Stage = stageA
	elsewhere := apiaryFinding("f3", sourceReviewer, "code-reviewer", stateOpen)
	elsewhere.Stage = verifyStage
	for _, c := range []struct {
		name   string
		run    bool
		listed []contracts.Finding
		want   []string
	}{
		{"findings of the group", true, []contracts.Finding{mine, foreign, elsewhere}, []string{"f1"}},
		{"no finding of the group", true, []contracts.Finding{foreign, elsewhere}, nil},
		{"no findings in the run", false, []contracts.Finding{mine}, nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			p := &reviewJoinPlan{round: 2, stage: stageA, roles: []string{"code-reviewer", "test-reviewer"}, found: listing(c.listed...)}
			if c.run {
				p.findings = &findingsRun{}
			}
			dir := t.TempDir()
			path, err := p.previousFile(dir)
			if err != nil {
				t.Fatal(err)
			}
			if c.want == nil {
				if path != "" || exists(filepath.Join(dir, "open-findings.json")) {
					t.Errorf("the file is %q, want none", path)
				}
				return
			}
			data, err := os.ReadFile(path)
			if err != nil || path != filepath.Join(dir, "open-findings.json") {
				t.Fatalf("the file is %q (%v)", path, err)
			}
			round, got := decodedFile(t, data)
			if round != 2 || !slices.Equal(ids(got), c.want) {
				t.Errorf("the file has round %d and the findings %v, want 2 and %v", round, ids(got), c.want)
			}
			if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0o444 {
				t.Errorf("the file has mode %v (%v), want 0444", info, err)
			}
		})
	}
}

// stoppedRun is an openedRun whose host proxy does not start.
type stoppedRun struct{ openedRun }

func (stoppedRun) HostProxy() (hostProxy, error) { return hostProxy{}, errors.New("a session runs") }

// TestFetchBaseTouchesTheCheckoutOnlyForAStoredBase: a base that is the run's start needs
// no host proxy, and a stored base whose proxy does not start stops the review.
func TestFetchBaseTouchesTheCheckoutOnlyForAStoredBase(t *testing.T) {
	if err := (&reviewJoinPlan{base: headA}).fetchBase(t.Context(), stoppedRun{}, io.Discard); err != nil {
		t.Errorf("the run's start was fetched: %v", err)
	}
	err := (&reviewJoinPlan{base: headB, fromLedger: true}).fetchBase(t.Context(), stoppedRun{}, io.Discard)
	if !hasStop(err, "The host proxy did not start, so the review did not start") || !strings.Contains(err.Error(), "a session runs") {
		t.Errorf("a stored base with no host proxy returned %v", err)
	}
}

// TestAFindingsRunPostsTheBranchBaseOfABuildRun: begin records the base of the branch, the
// commit where it was cut, for a run that pushes its target, and none for any other run,
// for a branch with no base and for no branch. The base does not depend on where the run
// started, so a later run of the take in sends the same one.
func TestAFindingsRunPostsTheBranchBaseOfABuildRun(t *testing.T) {
	const cut = "fedcba9876543210fedcba9876543210fedcba98"
	started := preparation.WorkBranch{
		Version:      []preparation.Repository{{System: "forge", Path: "acme/shop", Commit: headB}},
		Pushed:       []preparation.Landed{{System: "forge", Path: "acme/shop", Commit: headB}},
		Repositories: []preparation.WorkRepository{{Dir: ".", Path: "acme/shop", Start: headB}},
		Base:         &preparation.BranchBase{Commit: cut, Tree: headA},
	}
	for _, c := range []struct {
		name   string
		branch *preparation.WorkBranch
		pushes bool
		want   string
	}{
		{"a Build run", &started, true, cut},
		{"a run that does not push", &started, false, ""},
		{"a branch with no base", &preparation.WorkBranch{}, true, ""},
		{"no branch", nil, true, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := &findingsRun{target: ledgerTarget}
			f.begin(c.branch, c.pushes)
			got := f.bases(contracts.Findings{})
			if c.want == "" {
				if got != nil {
					t.Errorf("the bases are %+v, want none", got)
				}
				return
			}
			if len(got) != 1 || got[0].Base != c.want {
				t.Errorf("the bases are %+v, want %s", got, c.want)
			}
		})
	}
	(*findingsRun)(nil).begin(&started, true)
}

// suiteFinding is an open check finding suite of the stage a, as a GET lists it.
func suiteFinding() contracts.Finding {
	f := apiaryFinding("f4", sourceCheck, checkSuite, stateOpen)
	f.Stage = stageA
	return f
}

// TestASuiteThatEndedIsPostedAsTheFindingSuite: a red suite, and one that did not start,
// raises the check finding suite or repeats the open one, a green suite closes it, and a
// skipped suite, or a run with no findings, posts nothing.
func TestASuiteThatEndedIsPostedAsTheFindingSuite(t *testing.T) {
	for _, c := range []struct {
		name  string
		state suite.State
		fault bool
		open  bool
		none  bool
		want  []string
	}{
		{"red", suite.Failed, false, false, false, []string{eventRaise}},
		{"red again", suite.Failed, false, true, false, []string{eventRepeat}},
		{"timed out", suite.Timeout, false, false, false, []string{eventRaise}},
		{"missing", "", true, false, false, []string{eventRaise}},
		{"missing again", "", true, true, false, []string{eventRepeat}},
		{"green", suite.Passed, false, true, false, []string{eventCloseFixed}},
		{"green, nothing open", suite.Passed, false, false, false, nil},
		{"skipped", suite.Skipped, false, true, false, nil},
		{"a run with no findings", suite.Failed, false, false, true, nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			fake := newFakeApiary()
			if c.open {
				fake.findings = []contracts.Finding{suiteFinding()}
			}
			r := &suiteRun{}
			if !c.none {
				r.findings = stagedRun(t, fake)
			}
			var fault *suiteFault
			var point *runapi.Point
			if c.fault {
				fault = noAfterFault()
				point = &fault.point
			}
			ending := endingOf(fault, suite.Outcome{State: c.state}, point)
			if c.none {
				if _, err := r.findings.postSuite(t.Context(), ending); err != nil {
					t.Fatal(err)
				}
			} else if _, err := r.findings.postSuiteOf(t.Context(), stageA, ending); err != nil {
				t.Fatal(err)
			}
			if c.fault && (ending.State != suite.Failed || ending.Point != textPointNoAfter) {
				t.Errorf("a suite that did not start ends as %+v, want red with the point of the fault", ending)
			}
			var kinds []string
			for _, b := range fake.bodies {
				for _, e := range b.Events {
					kinds = append(kinds, e.Kind)
					if e.By != checkSuite {
						t.Errorf("the event is by %q, want suite", e.By)
					}
				}
			}
			if !slices.Equal(kinds, c.want) {
				t.Errorf("the events are %v, want %v", kinds, c.want)
			}
		})
	}
}

// TestFinishReviewOfARunWithNoFindingsDoesNothing: a run with no findings, or a review
// plan that has none, reads and posts nothing, and does not stop on the missing run.
func TestFinishReviewOfARunWithNoFindingsDoesNothing(t *testing.T) {
	if err := (*findingsRun)(nil).finishReview(t.Context(), &reviewJoinPlan{}, report.Report{}); err != nil {
		t.Errorf("a nil findings run returned %v", err)
	}
	fake := newFakeApiary()
	if err := stagedRun(t, fake).finishReview(t.Context(), &reviewJoinPlan{}, report.Report{}); err != nil {
		t.Errorf("a plan with no findings returned %v", err)
	}
	if fake.gets != 0 || fake.posts != 0 {
		t.Errorf("%d GETs and %d POSTs, want none", fake.gets, fake.posts)
	}
}

// TestABuildRoundWithNoEventsPostsItsBase: a session whose suite has no event posts the
// base of the run alone. The run starts from a version and a pushed commit of the target,
// as the first run of a second take in on the branch does: the GET lists the bases of the
// current take in, so the base is sent. The same stored base sends nothing, another stored
// base gets base_changed, the line and no stop, and a run with no repository target, which
// has no branch, posts nothing.
func TestABuildRoundWithNoEventsPostsItsBase(t *testing.T) {
	const cut = "fedcba9876543210fedcba9876543210fedcba98"
	branch := &preparation.WorkBranch{
		Version: []preparation.Repository{{System: "forge", Path: "acme/shop", Commit: headB}},
		Pushed:  []preparation.Landed{{System: "forge", Path: "acme/shop", Commit: headB}},
		Base:    &preparation.BranchBase{Commit: cut, Tree: headA},
	}
	for _, c := range []struct {
		name      string
		stored    string
		branch    *preparation.WorkBranch
		wantPosts int
		wantLine  bool
	}{
		{"a clean round", "", branch, 1, false},
		{"the same base is stored", cut, branch, 0, false},
		{"another base is stored", headA, branch, 1, true},
		{"no repository target", "", nil, 0, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			fake := newFakeApiary()
			if c.stored != "" {
				fake.bases = []contracts.FindingBase{{Target: ledgerTarget, Base: c.stored}}
			}
			f := stagedRun(t, fake)
			var lines []string
			f.poster.said = func(line string) { lines = append(lines, line) }
			f.begin(c.branch, true)
			if _, err := f.postSuiteOf(t.Context(), stageA, endingOf(nil, suite.Outcome{State: suite.Passed}, nil)); err != nil {
				t.Fatal(err)
			}
			if len(fake.bodies) != c.wantPosts {
				t.Fatalf("%d posts, want %d: %+v", len(fake.bodies), c.wantPosts, fake.bodies)
			}
			if c.wantPosts == 1 && (len(fake.bodies[0].Events) != 0 || len(fake.bodies[0].Bases) != 1 || fake.bodies[0].Bases[0].Base != cut) {
				t.Errorf("the post is %+v, want the base %s alone", fake.bodies[0], cut)
			}
			if (len(lines) == 1) != c.wantLine {
				t.Errorf("the lines are %q, want one: %v", lines, c.wantLine)
			}
		})
	}
}

// TestASkippedSuiteAndARoundWithNoReplyPostTheBase: a skipped suite posts the base of a
// Build run alone, and so does postBases for a session with no ledger.
func TestASkippedSuiteAndARoundWithNoReplyPostTheBase(t *testing.T) {
	const cut = "fedcba9876543210fedcba9876543210fedcba98"
	fake := newFakeApiary()
	f := stagedRun(t, fake)
	f.begin(&preparation.WorkBranch{Base: &preparation.BranchBase{Commit: cut}}, true)
	if _, err := f.postSuite(t.Context(), suiteEnding{State: suite.Skipped}); err != nil {
		t.Fatal(err)
	}
	if len(fake.bodies) != 1 || len(fake.bodies[0].Bases) != 1 || len(fake.bodies[0].Events) != 0 {
		t.Fatalf("the posts are %+v, want the base alone", fake.bodies)
	}
	// The run sent its base, so a second call reads nothing and sends nothing.
	gets := fake.gets
	if err := f.postBases(t.Context(), testWhat); err != nil || len(fake.bodies) != 1 || fake.gets != gets {
		t.Errorf("a second call returns %v, %d posts and %d GETs, want no post and no GET", err, len(fake.bodies), fake.gets-gets)
	}
}

// TestAStageWithNoIDStopsTheStep: a work item whose stage has a round and no id gives no
// stage, and the stop starts with its fix and names stage.id.
func TestAStageWithNoIDStopsTheStep(t *testing.T) {
	api := newFakeAPI(t)
	api.stage = `{"name":"Build","round":1,"rounds":2}`
	client, err := (&findingsRun{run: apiRun{api: api}}).client("the review did not start")
	if err != nil {
		t.Fatal(err)
	}
	_, err = readStage(t.Context(), client, "the review did not start")
	want := "Report the run to the instance admin of Qory Apiary: the review did not start\n  The work item needs stage.id, and stage.round of 1 or more, at most stage.rounds when that is set"
	if err == nil || !strings.HasPrefix(err.Error(), want) {
		t.Errorf("the stop is %v, want %q", err, want)
	}
}
