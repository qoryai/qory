package cmd_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/qoryai/forager/event"
	"github.com/qoryai/forager/session"
	"github.com/qoryai/forager/wall"
	"github.com/qoryai/integrations/contracts"

	"github.com/qoryai/qory/cmd"
	"github.com/qoryai/qory/internal/proxygit/proxygittest"
	"github.com/qoryai/qory/internal/stepclone"
)

// pullRequestOf is the file of a pull-request version whose head is head and whose base is
// base, both commits of the target of the run, as references.
func pullRequestOf(head, base string) []byte {
	ref := func(commit string) string {
		return fmt.Sprintf(`{"collection":"R_1001","address":{"system":%q,"path":%q}}`, proxygittest.Host, commit)
	}
	return []byte(`{"target":` + ref("") + `,"title":"A change","head":` + ref(head) + `,"base":` + ref(base) + `}`)
}

// verifyWork is the setup of a Verify run: the work item's branch on the forge has a
// commit above the start, the stage's input is a pull-request version whose head is that
// commit, and ledger l keeps the findings of the work item. It returns the commit that the
// checkout is at when the session starts. based is whether the version's base is the start
// commit; otherwise the version has another head than the commit.
func verifyWork(t *testing.T, p *pushRepo, based bool) (head string) {
	t.Helper()
	head = p.earlierPush(t)
	p.api.pushedCommits = fmt.Sprintf(`[{"system":%q,"path":"acme/site","collection":"R_1001","write_path":"qory/wi_8Kx2mQ4vT9","commit":%q,"run_id":"run_old","cancelled":false,"at":"2026-11-16T09:00:00Z"}]`, proxygittest.Host, head)
	shown := head
	if !based {
		shown = p.first
	}
	p.api.addVersionBy("run_old", "pull-request", "pull-request.json", pullRequestOf(shown, p.first))
	p.api.inputs = `[{"type":"pull-request","required":false,"version":{"id":"av_1","number":1}}]`
	return head
}

// verifyStack is the workflows table of a Verify run of [verifyReviewRun]: hello is
// Verify's workflow, at write-no-push, which does not judge and declares [stepsBefore],
// and review-changes is the review after it, read with the review group reviewers.
const verifyStack = "workflows:\n  hello:\n    name: Hello\n    access: write-no-push\n    judges: false\n" + stepsBefore +
	"\n  review-changes:\n    name: Review changes\n    access: read\n    review_group: reviewers\n"

// verifyStage is the process section of the module of [loopRepo]: the stage of verifyProcess
// runs hello, then review-changes, as in [verifyStack].
const verifyStage = "process:\n  schema: qory.process/v1\n  stages:\n    - id: st_0000000002\n      name: Verify\n" +
	"      sequence: [{workflow: hello}, {workflow: review-changes}]\n"

// verifyProcess is the process of the documents of a run of the stage of [verifyStage].
var verifyProcess = map[string]any{"id": "pr_6t2m9k4v0q", "stage": "st_0000000002"}

// verifyOutputs is the stage's outputs of a Verify run that stored no verification.
const verifyOutputs = `[{"type":"verification","required":false,"version":null,"check":"missing"},{"type":"pull-request","required":false,"version":null,"check":"missing"}]`

// liveLedger keeps the findings and the bases of a work item as Qory Apiary does: a raise adds an open
// finding, a close_fixed or close_dismissed closes it, and the answer of a post counts the open blocking findings
// of each stage.
type liveLedger struct {
	mu    sync.Mutex
	got   contracts.Findings
	posts []contracts.FindingsPost
	n     int
}

func (l *liveLedger) get(context.Context) ([]byte, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return json.Marshal(l.got)
}

func (l *liveLedger) post(_ context.Context, body []byte) ([]byte, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	var post contracts.FindingsPost
	if err := json.Unmarshal(body, &post); err != nil {
		return nil, err
	}
	l.posts = append(l.posts, post)
	l.got.Bases = append(l.got.Bases, post.Bases...)
	var answer contracts.FindingsPostAnswer
	for _, e := range post.Events {
		actor := contracts.FindingActor{Kind: "qory", Name: e.By}
		switch e.Kind {
		case "raise":
			l.n++
			id := fmt.Sprintf("f%d", 100+l.n)
			l.got.Findings = append(l.got.Findings, contracts.Finding{ID: id, Target: *e.Target, Stage: e.Stage, Source: *e.Source,
				Severity: e.Severity, Place: *e.Place, Point: e.Point, Problem: e.Problem, Fix: e.Fix, Proof: e.Proof, State: "open",
				Events: []contracts.FindingEvent{{Kind: "raised", Round: 1, Stage: e.Stage, Actor: actor}}})
			answer.Created = append(answer.Created, contracts.FindingCreated{Ref: e.Ref, ID: id})
		case "close_fixed", "close_dismissed":
			state := map[string]string{"close_fixed": "fixed", "close_dismissed": "dismissed"}[e.Kind]
			for i := range l.got.Findings {
				if f := &l.got.Findings[i]; f.ID == e.ID {
					f.State = state
					f.Events = append(f.Events, contracts.FindingEvent{Kind: "closed_" + state, Round: 1, Stage: f.Stage, Actor: actor, Reason: e.Reason})
				}
			}
		}
	}
	open := map[string]int{}
	for _, f := range l.got.Findings {
		if f.State == "open" && f.Severity == "blocking" {
			open[f.Stage]++
		}
	}
	for stage, n := range open {
		answer.OpenBlocking = append(answer.OpenBlocking, contracts.FindingsOpenBlocking{Stage: stage, Count: n})
	}
	return json.Marshal(answer)
}

// points are the point of each raise that the ledger got, in order.
func (l *liveLedger) points() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	var out []string
	for _, p := range l.posts {
		for _, e := range p.Events {
			if e.Kind == "raise" {
				out = append(out, e.By+": "+e.Point)
			}
		}
	}
	return out
}

// verificationFor is a verification of commit on version 3 of the acceptance criteria,
// the approved version of [stepsRepo], whose matrix has rows, with failed as the items of
// failed_scenarios.
func verificationFor(commit, rows, failed string) []byte {
	return verificationOn(commit, 3, rows, failed)
}

// twoCriteria is a document of check-criteria with the criteria ac-1 and ac-2, and ac-3,
// removed, each checked by tests.
const twoCriteria = `{"summary":"The price page shows the new price.","criteria":[{"id":"ac-1","text":"The page shows 12.50.","check":"Tests"},` +
	`{"id":"ac-2","text":"The footer shows 12.50.","check":"Tests"},{"id":"ac-3","text":"Old.","check":"Tests","removed":{"reason":"Dropped."}}]}`

// verificationOn is [verificationFor] on version criteria of the acceptance criteria.
func verificationOn(commit string, criteria int, rows, failed string) []byte {
	return []byte(fmt.Sprintf(`{"target_version":%q,"criteria_version":%d,"matrix":[%s],"failed_scenarios":[%s],"model_families":["example"]}`,
		commit, criteria, rows, failed))
}

// metRow is the matrix row of the criterion ac-1, met.
const metRow = `{"criterion":"ac-1","state":"met","evidence":"The locked check passed."}`

// cleanReport is the report of the reviewer code-reviewer with no finding.
const cleanReport = `{"reviewer":"code-reviewer","findings":[]}`

// verifyReview changes the run of [verifyReviewRun].
type verifyReview struct {
	// verification is the file of the verification that the stage stored, from the commit
	// under review; nil stores none.
	verification func(head string) []byte
	// exit is the exit status of the locked check, and stepExit, when set, that of the
	// step of each name, such as "step second/ac-1-1".
	exit     int
	stepExit func(name string) int
	// canReturn is [pushAPI]'s.
	canReturn string
	// ran, when set, gets the spec of each step container as it runs.
	ran func(spec session.StepSpec)
	// report is the report of code-reviewer, "" for [cleanReport].
	report string
	// joined gets the spec of each session as it joins.
	joined func(spec session.SessionSpec)
	// review is called in the review session, before its report is written.
	review func(p *pushRepo, seen *reviewSeen)
	// onSetCheck, when set, gets the check of the run API that the run sets.
	onSetCheck func(check runAPICheck) error
	// answers are the next-session answers of the run, nil for the review as session 2.
	answers []string
	// stack is the workflows table of the run, "" for [verifyStack].
	stack string
	// lock, when set, is the document of check-lock of the run, for [stepsLock] of the
	// step check.
	lock func(p *pushRepo) string
	// work, when set, makes the work item's branch in place of [verifyWork] and returns the
	// commit under review.
	work func(p *pushRepo) string
	// cloned, when set, gets the repositories that the run gives the clones of the steps.
	cloned func(repos []stepclone.Repository)
	// criteria, when above 3, is a newer version of the acceptance criteria than the
	// approved version 3, which the run reads and the lock pins; criteriaDoc, when set, is
	// the document of version 3.
	criteria    int
	criteriaDoc string
	// noCriteria makes a work item with no acceptance criteria and no lock, and draft one
	// whose acceptance criteria no gate approved.
	noCriteria, draft bool
	// noReport, when true, makes code-reviewer leave no report.
	noReport bool
	// paused is [reviewCfg]'s.
	paused int
}

// verifyReviewRun is a Verify run of two sessions with [verifyStack]: session 1 is hello,
// Verify's workflow, after the locked check "check" ran as a step before it, and session
// 2 is review-changes, the review after Verify, whose reviewer code-reviewer writes its
// report. The work item's branch has a commit above the start, see [verifyWork], and l
// keeps its findings. It returns the commit under review and the steps.
func verifyReviewRun(t *testing.T, l *liveLedger, v verifyReview) (r pushed, joins []reviewJoined, p *pushRepo, head string, s *stepsRepo) {
	t.Helper()
	report := v.report
	if report == "" {
		report = cleanReport
	}
	stack := v.stack
	if stack == "" {
		stack = verifyStack
	}
	cfg := reviewCfg{green: true, findings: l.get, postFindings: l.post, noSuite: true, writes: []int{}, stack: stack, joined: v.joined,
		onSetCheck: v.onSetCheck, paused: v.paused,
		setup: func(p *pushRepo) {
			if v.work != nil {
				head = v.work(p)
			} else {
				head = verifyWork(t, p, true)
			}
			if v.verification != nil {
				p.api.addVersion("verification", "verification.json", v.verification(head))
			}
		},
		beforeRun: func(p *pushRepo) {
			p.api.canReturn = v.canReturn
			if v.noCriteria {
				return
			}
			lock := stepsLock(3, "check")
			if v.lock != nil {
				lock = v.lock(p)
			}
			s = stepsOn(t, p, lockOf{lock, "write-checks"})
			if v.cloned != nil {
				t.Cleanup(cmd.SetStepRepositories(v.cloned))
			}
			s.newer, s.approvedDoc, s.draft = v.criteria, v.criteriaDoc, v.draft
			p.runStep = func(_ context.Context, spec session.StepSpec) (*session.StepResult, error) {
				s.mu.Lock()
				s.specs = append(s.specs, spec)
				s.mu.Unlock()
				if v.ran != nil {
					v.ran(spec)
				}
				exit := v.exit
				if v.stepExit != nil {
					exit = v.stepExit(spec.Name)
				}
				return &session.StepResult{Step: 1, ExitCode: exit, Output: []byte("checked\n")}, nil
			}
		},
		review: func(p *pushRepo, seen *reviewSeen) {
			if v.review != nil {
				v.review(p, seen)
			}
			if !v.noReport {
				writeReport(t, seen, "code-reviewer", report)
			}
		}}
	answers := v.answers
	if answers == nil {
		answers = []string{answerFor(2, "review-changes")}
	}
	r, joins, p = reviewRunWith(t, cfg, answers...)
	return r, joins, p, head, s
}

// allMet is a verification of the commit whose one criterion is met.
func allMet(head string) []byte { return verificationFor(head, metRow, "") }

// TestTheReviewAfterVerifyJoinsReadOnlyWithTheVerificationAndTheStepResults is a Verify
// run of two sessions: Verify's session at write-no-push, which gets no
// qory.review_session, and the review after it, which joins read-only in an empty working
// folder with a copy of the commit that the checkout is at, the diff from the base of the
// pull-request version, the newest verification of the stage, the step results that
// Verify's session read, the stage's pull-request output inline, and a reports folder as
// its one writable mount. It gets no suite result and no build report, and its mounts do
// not reach the checkout.
func TestTheReviewAfterVerifyJoinsReadOnlyWithTheVerificationAndTheStepResults(t *testing.T) {
	l := &liveLedger{}
	var api *pushAPI
	joined := 0
	r, joins, p, head, _ := verifyReviewRun(t, l, verifyReview{
		verification: allMet,
		work: func(p *pushRepo) string {
			api = p.api
			return verifyWork(t, p, true)
		},
		// Verify's session stores the stage's pull-request output.
		joined: func(session.SessionSpec) {
			if joined++; joined == 1 {
				api.addDeliveredBy(thisRun, "pull-request", "pull-request.json", []byte(`{"title":"Add a greeting"}`))
			}
		},
	})
	r.wantsClose(t, event.StateSucceeded, 0)
	if len(joins) != 2 || joins[0].seen != nil || joins[1].seen == nil {
		t.Fatalf("%d joins; want Verify's session with no review_session, then the review with one\n%s", len(joins), r.out)
	}
	seen := joins[1].seen
	if seen.commit != head {
		t.Errorf("review_session.commit is %q, want the checkout's commit %s", seen.commit, head)
	}
	if !seen.hasDiff || !strings.Contains(seen.diff, "+++ b/earlier.txt") {
		t.Errorf("review_session.diff is %q, want the change from the base %s", seen.diff, p.first)
	}
	if seen.hasSuite || seen.hasBuild {
		t.Errorf("review_session has suite_result %v and build_report %v, want none", seen.hasSuite, seen.hasBuild)
	}
	rs, _ := joins[1].qory["review_session"].(map[string]any)
	path, _ := rs["verification"].(string)
	if data, err := os.ReadFile(path); filepath.Base(path) != "verification.json" || (err == nil && string(data) != string(allMet(head))) {
		// The file goes with the join's inputs, so only its path is checked once the run ended.
		t.Errorf("review_session.verification is %q with %q, want the stored verification", path, data)
	}
	outputs, _ := rs["outputs"].(map[string]any)
	if pr, _ := outputs["pull-request"].(map[string]any); len(outputs) != 1 || pr["title"] != "Add a greeting" {
		t.Errorf("review_session.outputs is %v, want the stored pull-request alone", rs["outputs"])
	}
	results, _ := joins[0].qory["step_results"].(string)
	if got, _ := joins[1].qory["step_results"].(string); results == "" || got != results {
		t.Errorf("the review has qory.step_results %q, want the folder of Verify's session, %q", got, results)
	}
	checkout := joins[0].spec.Dir
	if !seen.workReadOnly || len(seen.workFiles) != 0 || joins[1].spec.Dir == checkout {
		t.Errorf("the review works in %s with %v, read-only %v, want an empty read-only folder", joins[1].spec.Dir, seen.workFiles, seen.workReadOnly)
	}
	var writable []string
	for _, m := range joins[1].spec.Mounts {
		if !m.ReadOnly {
			writable = append(writable, m.Path)
		}
		if m.Path == checkout {
			t.Errorf("the review mounts the checkout %s", checkout)
		}
	}
	if !slices.Equal(writable, []string{seen.reports}) {
		t.Errorf("the writable mounts are %v, want the reports folder %s alone", writable, seen.reports)
	}
	for _, want := range []wall.Mount{{Path: results, ReadOnly: true}, {Path: seen.commitFolder, ReadOnly: true}} {
		if !slices.Contains(joins[1].spec.Mounts, want) {
			t.Errorf("the mounts %+v have no read-only mount of %s", joins[1].spec.Mounts, want.Path)
		}
	}
	if !slices.Contains(seen.copyFiles, "earlier.txt") || seen.copyHasGit {
		t.Errorf("the copy has the files %v, with a git folder %v, want the commit's files only", seen.copyFiles, seen.copyHasGit)
	}
}

// TestVerifyMergesTheBaseOnceBeforeItsFirstSession is a Verify run on a branch that is behind
// its base: qory merges the base and pushes the merge commit before the locked checks, and the
// checks, Verify's session, the request after it and the review have that commit. The checks
// have the merged base and the one that the branch had when they were locked. The base moves
// again during Verify's session: nothing merges it, so the request after the session and the one
// after the review have the draft version alone.
func TestVerifyMergesTheBaseOnceBeforeItsFirstSession(t *testing.T) {
	l := &liveLedger{}
	var run *pushRepo
	var base, merged string
	var checked stepclone.Repository
	var bodies []map[string]any
	r, joins, p, head, _ := verifyReviewRun(t, l, verifyReview{
		cloned: func(repos []stepclone.Repository) { checked = repos[0] },
		lock:   func(p *pushRepo) string { return historyLock(p.branchHead(t), baseOf("", p.branchHead(t))) },
		work: func(p *pushRepo) string {
			run = p
			head := verifyWork(t, p, true)
			base = moveMain(t, p, map[string]string{"base.txt": "base\n"})
			asked := p.nextSession
			p.nextSession = func(ctx context.Context, body []byte) ([]byte, error) {
				var b map[string]any
				if err := json.Unmarshal(body, &b); err != nil {
					return nil, err
				}
				bodies = append(bodies, b)
				return asked(ctx, body)
			}
			return head
		},
		joined: func(session.SessionSpec) {
			if merged != "" {
				return
			}
			merged = run.branchHead(t)
			run.api.addVersion("verification", "verification.json", allMet(merged))
			moveMain(t, run, map[string]string{"later.txt": "later\n"})
		},
	})
	r.wantsClose(t, event.StateSucceeded, 0)
	if len(joins) != 2 || joins[1].seen == nil {
		t.Fatalf("%d joins, want Verify's session and the review\n%s", len(joins), r.out)
	}
	if parents := parentsOf(t, p, merged); !slices.Equal(parents, []string{head, base}) {
		t.Errorf("the branch's head at Verify's session has the parents %v, want %s %s", parents, head, base)
	}
	if got, want := hostSteps(r), []string{"merge succeeded 0", "push succeeded 0"}; !slices.Equal(got, want) || p.branchHead(t) != merged {
		t.Errorf("the steps are %q and the branch is at %s, want %q and %s\n%s", got, p.branchHead(t), want, merged, r.out)
	}
	if checked.Commit != merged || joins[1].seen.commit != merged {
		t.Errorf("the locked checks ran on %s and the review read %s, want the merge commit %s", checked.Commit, joins[1].seen.commit, merged)
	}
	if want := []string{base, p.first}; !slices.Equal(checked.Bases, want) {
		t.Errorf("the locked checks have the bases %q, want the merged one and the one that the branch had when they were locked, %q", checked.Bases, want)
	}
	if !strings.Contains(joins[1].seen.diff, "+++ b/earlier.txt") || strings.Contains(joins[1].seen.diff, "base.txt") {
		t.Errorf("the review's diff is %q, want the change from the merged base", joins[1].seen.diff)
	}
	if len(p.api.verdicts) != 1 || verdictOf(t, p.api.verdicts[0]) != "passed" {
		t.Errorf("the verdicts are %v and the raises %q, want one passed", p.api.verdicts, l.points())
	}
	var zero map[string]any
	if len(p.zeroBodies) != 1 || json.Unmarshal(p.zeroBodies[0], &zero) != nil || zero["base"] != "merged" || zero["base_version"] != base {
		t.Errorf("the requests before the first session are %q, want one with the base merged at %s", p.zeroBodies, base)
	}
	if len(bodies) != 2 {
		t.Fatalf("%d requests after a session, want 2", len(bodies))
	}
	for i, b := range bodies {
		if b["draft_version"] != merged || b["base"] != nil || b["base_version"] != nil {
			t.Errorf("the request after session %d is %v, want the draft version %s alone", i+1, b, merged)
		}
	}
}

// TestQorySendsTheVerdictOfTheReviewAfterVerify is the verdict that qory sends after the
// review session, which records none: passed when the verification has every criterion
// met or for a person to judge, the locked check exited with 0 and the reviewer raised
// nothing, and changes-requested, with one blocking finding for each cause, for a row that
// is not met, a failed scenario, a stage with no verification, a verification of another
// commit, a verification of the commit on another version of the criteria than the run
// reads, older or newer, a criterion of those criteria that the verification leaves out, a
// locked check that failed, and a reviewer's finding. A newer version of the criteria that
// no gate approved does not make a verification stale.
func TestQorySendsTheVerdictOfTheReviewAfterVerify(t *testing.T) {
	blocking := `{"reviewer":"code-reviewer","findings":[{"severity":"blocking","quote":"earlier","file":"earlier.txt","line":1,` +
		`"point":"The check reads no result.","problem":"The check passes with no result.","fix":"Read the result.","proof":"failing check: the check passes with no result file."}]}`
	for _, c := range []struct {
		name         string
		verification func(head string) []byte
		criteria     int
		exit         int
		report       string
		verdict      string
		points       []string
	}{
		{"every criterion met", allMet, 0, 0, "", "passed", nil},
		{"a newer version of the criteria that no gate approved", allMet, 4, 0, "", "passed", nil},
		{"a verification of criteria newer than the run reads", func(head string) []byte { return verificationOn(head, 4, metRow, "") }, 4, 0, "", "changes-requested",
			[]string{"verification: Verify stored no verification of the newest acceptance criteria."}},
		{"an earlier verification of the commit on older criteria", func(head string) []byte { return verificationOn(head, 2, metRow, "") }, 0, 0, "", "changes-requested",
			[]string{"verification: Verify stored no verification of the newest acceptance criteria."}},
		{"a criterion for a person to judge", func(head string) []byte {
			return verificationFor(head, metRow+`,{"criterion":"ac-2","state":"person","proof":[{"type":"screenshot","file":"scenario-1-step-2.png"}]}`, "")
		}, 5, 0, "", "passed", nil},
		{"a criterion of the criteria that the verification leaves out", allMet, 5, 0, "", "changes-requested",
			[]string{"locked-checks: AC-2 was not verified."}},
		{"a row that is not met", func(head string) []byte {
			return verificationFor(head, metRow+`,{"criterion":"ac-2","state":"not_met","evidence":"The locked check failed: exit 1."}`, "")
		}, 0, 0, "", "changes-requested", []string{"locked-checks: AC-2 is not met."}},
		{"a failed scenario", func(head string) []byte {
			return verificationFor(head, metRow, `{"scenario":"scenario-2","cause":"The page showed an error."}`)
		}, 0, 0, "", "changes-requested", []string{"demo-evidence: A demo failed."}},
		{"no verification", nil, 0, 0, "", "changes-requested", []string{"verification: Verify stored no verification for this commit."}},
		{"a verification of another commit", func(string) []byte { return allMet(strings.Repeat("9", 40)) }, 0, 0, "", "changes-requested",
			[]string{"verification: The stage has no verification of this commit that qory can read."}},
		{"a locked check that failed", allMet, 0, 3, "", "changes-requested", []string{"locked-checks: A check failed with exit status 3."}},
		{"a finding of the reviewer", allMet, 0, 0, blocking, "changes-requested", []string{"code-reviewer: The check reads no result."}},
	} {
		t.Run(c.name, func(t *testing.T) {
			// With criteria 5, version 3, which the run reads, has ac-1 and ac-2; otherwise
			// ac-1 alone.
			doc := ""
			if c.criteria == 5 {
				doc = twoCriteria
			}
			l := &liveLedger{}
			r, joins, p, _, _ := verifyReviewRun(t, l, verifyReview{verification: c.verification, criteria: c.criteria, exit: c.exit, report: c.report, criteriaDoc: doc})
			r.wantsClose(t, event.StateSucceeded, 0)
			if len(joins) != 2 {
				t.Fatalf("%d joins, want 2\n%s", len(joins), r.out)
			}
			if len(p.api.verdicts) != 1 || verdictOf(t, p.api.verdicts[0]) != c.verdict {
				t.Errorf("the verdicts are %v, want one %s", p.api.verdicts, c.verdict)
			}
			if got := l.points(); !slices.Equal(got, c.points) {
				t.Errorf("the raises are %q, want %q", got, c.points)
			}
			for _, post := range l.posts {
				if len(post.Bases) != 0 {
					t.Errorf("a post has the bases %+v, want none: the run pushed nothing", post.Bases)
				}
			}
		})
	}
}

// TestTheFindingsOfAVerifyRoundCloseInTheNextRound is two Verify runs on one work item. The
// first verification has ac-1 not met and scenario-1 failed: the round raises two
// blocking findings, by locked-checks and demo-evidence, the second with the title that the
// stage's demo evidence has, and sends changes-requested. They
// count only on Verify's stage, so Build's passed is accepted. The next verification has
// both met: the round closes both, by the same names, and sends passed.
func TestTheFindingsOfAVerifyRoundCloseInTheNextRound(t *testing.T) {
	l := &liveLedger{}
	failing := func(head string) []byte {
		return verificationFor(head, `{"criterion":"ac-1","state":"not_met","evidence":"The service did not start."}`, `{"scenario":"scenario-1","cause":"The page showed an error."}`)
	}
	// Each round is a subtest, so each run starts from the test's working folder.
	t.Run("round 1", func(t *testing.T) {
		r, _, p, _, _ := verifyReviewRun(t, l, verifyReview{verification: failing, work: func(p *pushRepo) string {
			head := verifyWork(t, p, true)
			p.api.addDemoEvidence("scenario-1", "Read the new hours")
			return head
		}})
		r.wantsClose(t, event.StateSucceeded, 0)
		want := []string{"locked-checks: AC-1 is not met.", `demo-evidence: Demo "Read the new hours" failed.`}
		if got := l.points(); !slices.Equal(got, want) {
			t.Fatalf("the raises are %q, want %q", got, want)
		}
		if len(p.api.verdicts) != 1 || verdictOf(t, p.api.verdicts[0]) != "changes-requested" {
			t.Errorf("the verdicts are %v, want one changes-requested", p.api.verdicts)
		}
		// Qory Apiary refuses passed only for an open blocking finding of the run's stage, so
		// Build's passed, on another stage, is accepted: Build's stage has none open.
		l.mu.Lock()
		defer l.mu.Unlock()
		open := map[string]int{}
		for _, f := range l.got.Findings {
			if f.State == "open" && f.Severity == "blocking" {
				open[f.Stage]++
			}
		}
		if open["st_a"] != 2 || open["st_build"] != 0 || len(open) != 1 {
			t.Errorf("the open blocking findings by stage are %v, want 2 on Verify's stage st_a and none on Build's", open)
		}
	})
	t.Run("round 2", func(t *testing.T) {
		r, _, p, _, _ := verifyReviewRun(t, l, verifyReview{verification: allMet})
		r.wantsClose(t, event.StateSucceeded, 0)
		l.mu.Lock()
		var closes []string
		for _, e := range l.posts[len(l.posts)-1].Events {
			closes = append(closes, e.Kind+" "+e.By)
		}
		l.mu.Unlock()
		if want := []string{"close_fixed locked-checks", "close_fixed demo-evidence"}; !slices.Equal(closes, want) {
			t.Errorf("the events are %q, want %q", closes, want)
		}
		if len(p.api.verdicts) != 1 || verdictOf(t, p.api.verdicts[0]) != "passed" {
			t.Errorf("the verdicts are %v, want one passed", p.api.verdicts)
		}
	})
}

// TestAFileLeftInVerifysWorkingTreeDoesNotReachTheReviewers is a Verify run whose Verify
// session leaves a new file and a changed file in its working tree, uncommitted: the
// review reads the commit, so its copy has neither change and its diff has neither.
func TestAFileLeftInVerifysWorkingTreeDoesNotReachTheReviewers(t *testing.T) {
	l := &liveLedger{}
	first := true
	r, joins, _, _, _ := verifyReviewRun(t, l, verifyReview{verification: allMet, joined: func(spec session.SessionSpec) {
		if !first {
			return
		}
		first = false
		writeFile(t, filepath.Join(spec.Dir, "left.txt"), "left by Verify\n")
		writeFile(t, filepath.Join(spec.Dir, "earlier.txt"), "changed by Verify\n")
	}, review: func(_ *pushRepo, seen *reviewSeen) {
		if data, err := os.ReadFile(filepath.Join(seen.commitFolder, "earlier.txt")); err != nil || strings.Contains(string(data), "changed by Verify") {
			t.Errorf("the copy's earlier.txt is %q (%v), want the commit's", data, err)
		}
	}})
	r.wantsClose(t, event.StateSucceeded, 0)
	if len(joins) != 2 || joins[1].seen == nil {
		t.Fatalf("%d joins, want the review as the second\n%s", len(joins), r.out)
	}
	seen := joins[1].seen
	if slices.Contains(seen.copyPaths, "left.txt") || strings.Contains(seen.diff, "left.txt") || strings.Contains(seen.diff, "changed by Verify") {
		t.Errorf("the copy has %v and the diff is %q, want nothing that Verify left uncommitted", seen.copyPaths, seen.diff)
	}
}

// TestAMonitorInVerifysGitFolderStopsTheRunBeforeTheReview is a Verify run whose Verify
// session writes core.fsmonitor, a program that makes a marker file, into the config of
// the checkout's git folder: the run stops at the fetch of the base, before the copy of
// the commit, the monitor does not run, and qory sends no verdict. A hook in that folder
// is not tried here: the copy writes no ref and no index there, so no hook could fire.
func TestAMonitorInVerifysGitFolderStopsTheRunBeforeTheReview(t *testing.T) {
	l := &liveLedger{}
	marker := filepath.Join(t.TempDir(), "ran")
	first := true
	r, joins, p, _, _ := verifyReviewRun(t, l, verifyReview{verification: allMet, joined: func(spec session.SessionSpec) {
		if !first {
			return
		}
		first = false
		git := filepath.Join(spec.Dir, ".git")
		monitor := filepath.Join(git, "monitor.sh")
		writeFile(t, monitor, "#!/bin/sh\necho ran >> "+marker+"\n")
		if err := os.Chmod(monitor, 0o755); err != nil {
			t.Error(err)
		}
		config, err := os.OpenFile(filepath.Join(git, "config"), os.O_APPEND|os.O_WRONLY, 0)
		if err != nil {
			t.Error(err)
			return
		}
		defer config.Close()
		fmt.Fprintf(config, "[core]\n\tfsmonitor = %s\n", monitor)
	}})
	r.wantsClose(t, event.StateFailed, 1)
	if len(joins) != 1 || len(p.api.verdicts) != 0 || !strings.Contains(r.out, "it has core.fsmonitor in .git/config") {
		t.Errorf("%d joins and the verdicts %q, want the stop for core.fsmonitor before the review\n%s", len(joins), p.api.verdicts, r.out)
	}
	if data, err := os.ReadFile(marker); err == nil {
		t.Errorf("the monitor of Verify's git folder ran: %q", data)
	}
}

// TestAReviewAfterVerifyThatRecordsChangesRequestedGetsItsRoundAndNoVerdict is a review
// after Verify whose session records changes-requested itself and leaves its report, as
// a review lead does when the lock differs: qory posts the round once, with the finding
// for the missing verification and the one for the failed locked check, and sends no
// verdict.
func TestAReviewAfterVerifyThatRecordsChangesRequestedGetsItsRoundAndNoVerdict(t *testing.T) {
	l := &liveLedger{}
	r, joins, p, _, _ := verifyReviewRun(t, l, verifyReview{exit: 3, review: func(p *pushRepo, _ *reviewSeen) {
		// Qory Apiary stores the verdict that the check let through.
		p.api.addVersion("verdict", "verdict.json", []byte(`{"verdict":"changes-requested"}`))
	}})
	r.wantsClose(t, event.StateSucceeded, 0)
	if len(joins) != 2 {
		t.Fatalf("%d joins, want 2\n%s", len(joins), r.out)
	}
	want := []string{"verification: Verify stored no verification for this commit.", "locked-checks: A check failed with exit status 3."}
	if got := l.points(); !slices.Equal(got, want) {
		t.Errorf("the raises are %q, want %q", got, want)
	}
	if len(l.posts) != 1 {
		t.Errorf("%d posts of findings, want the one round", len(l.posts))
	}
	if len(p.api.verdicts) != 0 {
		t.Errorf("qory sent the verdicts %v, want none: the session recorded one", p.api.verdicts)
	}
}

// TestAReviewAfterVerifyThatRecordsAVerdictAndLeavesNoReportGetsItsRound is a review
// after Verify whose session records changes-requested and leaves no report: qory posts
// the round with no finding of a report, the open finding of the missing verification
// closes, since the stage now has one, the failed locked check raises its finding, and
// qory sends no verdict.
func TestAReviewAfterVerifyThatRecordsAVerdictAndLeavesNoReportGetsItsRound(t *testing.T) {
	l := &liveLedger{}
	l.got.Findings = []contracts.Finding{{ID: "f1", Stage: "st_a", State: "open", Severity: "blocking",
		Source: contracts.FindingSource{Kind: "check", Name: "verification"}}}
	r, joins, p, _, _ := verifyReviewRun(t, l, verifyReview{verification: allMet, exit: 3, noReport: true, review: func(p *pushRepo, _ *reviewSeen) {
		p.api.addVersion("verdict", "verdict.json", []byte(`{"verdict":"changes-requested"}`))
	}})
	r.wantsClose(t, event.StateSucceeded, 0)
	if len(joins) != 2 {
		t.Fatalf("%d joins, want 2\n%s", len(joins), r.out)
	}
	if want := []string{"locked-checks: A check failed with exit status 3."}; !slices.Equal(l.points(), want) {
		t.Errorf("the raises are %q, want %q", l.points(), want)
	}
	if len(l.got.Findings) == 0 || l.got.Findings[0].State != "fixed" {
		t.Errorf("the findings are %+v, want f1 closed", l.got.Findings)
	}
	if len(p.api.verdicts) != 0 {
		t.Errorf("qory sent the verdicts %v, want none: the session recorded one", p.api.verdicts)
	}
}

// TestAReviewAfterVerifyThatRecordsPassedAndLeavesNoReportGetsItsRound is a review after
// Verify whose session records passed and leaves no report while a locked check failed:
// qory posts the round with no finding of a report, and sends changes-requested, since
// the finding of the locked check blocks.
func TestAReviewAfterVerifyThatRecordsPassedAndLeavesNoReportGetsItsRound(t *testing.T) {
	l := &liveLedger{}
	r, joins, p, _, _ := verifyReviewRun(t, l, verifyReview{verification: allMet, exit: 3, noReport: true, review: func(p *pushRepo, _ *reviewSeen) {
		p.api.addVersion("verdict", "verdict.json", []byte(`{"verdict":"passed"}`))
	}})
	r.wantsClose(t, event.StateSucceeded, 0)
	if len(joins) != 2 {
		t.Fatalf("%d joins, want 2\n%s", len(joins), r.out)
	}
	if want := []string{"locked-checks: A check failed with exit status 3."}; !slices.Equal(l.points(), want) {
		t.Errorf("the raises are %q, want %q", l.points(), want)
	}
	if len(p.api.verdicts) != 1 || verdictOf(t, p.api.verdicts[0]) != "changes-requested" {
		t.Errorf("the verdicts are %v, want one changes-requested", p.api.verdicts)
	}
}

// TestAReviewAfterVerifyWithNoValidReportEndsTheRunHarnessInvalid is a review after Verify
// that records no verdict and in which an expected reviewer leaves no valid report, beside
// a locked check that failed: qory posts the findings of the locked check and of the other
// reviewer, raises none for the report, sends no verdict and starts no later session. The
// run closes as after a fault file of the harness, with the module of the reviewer's
// agent, and the line is in qory run's output and in the log of a failed step.
func TestAReviewAfterVerifyWithNoValidReportEndsTheRunHarnessInvalid(t *testing.T) {
	const (
		locked   = "locked-checks: A check failed with exit status 3."
		security = `{"reviewer":"security-reviewer","findings":[{"severity":"blocking","quote":"earlier","file":"earlier.txt","line":1,` +
			`"point":"The file has a key.","problem":"The key is readable.","fix":"Delete the key.","proof":"failing check: the file has a key."}]}`
		none = "qory run: Fix the harness's hello module: Reviewer code-reviewer wrote no report.\n"
	)
	for _, c := range []struct {
		name     string
		v        verifyReview
		security string
		points   []string
		line     string
	}{
		{"no report", verifyReview{noReport: true}, security, []string{"security-reviewer: The file has a key.", locked}, none},
		{"a report that does not read", verifyReview{report: "[]"}, security, []string{"security-reviewer: The file has a key.", locked},
			"qory run: Fix the harness's hello module: Reviewer code-reviewer wrote a report that "},
		{"no report of two reviewers", verifyReview{noReport: true}, "", []string{locked},
			none + "qory run: Fix the harness's hello module: Reviewer security-reviewer wrote no report.\n"},
	} {
		t.Run(c.name, func(t *testing.T) {
			withSecurityReviewer(t)
			l := &liveLedger{}
			c.v.verification, c.v.exit = allMet, 3
			c.v.answers = []string{answerFor(2, "review-changes"), answerFor(3, "review-changes")}
			c.v.review = func(_ *pushRepo, seen *reviewSeen) {
				if c.security != "" {
					writeReport(t, seen, "security-reviewer", c.security)
				}
			}
			r, joins, p, _, _ := verifyReviewRun(t, l, c.v)
			r.wantsClose(t, event.StateFailed, 1)
			r.wantsReason(t, string(contracts.EndCodeHarnessInvalid))
			wantsFault(t, r, &session.Fault{Module: "hello", From: "workspace"})
			if len(joins) != 2 {
				t.Errorf("%d joins, want 2\n%s", len(joins), r.out)
			}
			if got := l.points(); !slices.Equal(got, c.points) {
				t.Errorf("the raises are %q, want %q", got, c.points)
			}
			if len(p.api.verdicts) != 0 {
				t.Errorf("qory sent the verdicts %v, want none", p.api.verdicts)
			}
			wants(t, r.out, c.line)
			var log, state string
			for i, e := range r.steps {
				if e.Type == "step_started" && e.Name == "start session 3" {
					for _, of := range r.steps[i+1:] {
						if of.Step == e.Step {
							log, state = log+of.Line, of.State
						}
					}
				}
			}
			if state != event.StateFailed || !strings.Contains(log, c.line) {
				t.Errorf("the step ended %q with the log %q, want failed with %q", state, log, c.line)
			}
		})
	}
}

// TestTheRunAfterAReviewWithNoValidReportEndsAsUsual is two Verify runs on one work item,
// with no finding before them, and with the finding of a missing report open from an
// earlier run. The review of the first run leaves no report: the run closes harness_invalid
// and posts no event of the report. The review of the second run leaves its report: the
// earlier finding closes, qory sends passed, and no finding is open.
func TestTheRunAfterAReviewWithNoValidReportEndsAsUsual(t *testing.T) {
	for name, before := range map[string][]contracts.Finding{
		"no finding": nil,
		"the finding of a missing report": {{ID: "f1", Stage: "st_a", State: "open", Severity: "blocking",
			Source: contracts.FindingSource{Kind: "check", Name: "report-code-reviewer"}}},
	} {
		t.Run(name, func(t *testing.T) {
			l := &liveLedger{}
			l.got.Findings = before
			// Each run is a subtest, so each starts from the test's working folder.
			t.Run("run 1", func(t *testing.T) {
				r, _, p, _, _ := verifyReviewRun(t, l, verifyReview{verification: allMet, noReport: true})
				r.wantsClose(t, event.StateFailed, 1)
				r.wantsReason(t, string(contracts.EndCodeHarnessInvalid))
				for _, post := range l.posts {
					if len(post.Events) != 0 {
						t.Errorf("the events are %v, want none", kindsOf(post.Events))
					}
				}
				if len(p.api.verdicts) != 0 {
					t.Errorf("the verdicts are %v, want none", p.api.verdicts)
				}
			})
			t.Run("run 2", func(t *testing.T) {
				r, _, p, _, _ := verifyReviewRun(t, l, verifyReview{verification: allMet})
				r.wantsClose(t, event.StateSucceeded, 0)
				if len(p.api.verdicts) != 1 || verdictOf(t, p.api.verdicts[0]) != "passed" {
					t.Errorf("the verdicts are %v, want one passed", p.api.verdicts)
				}
				if len(l.got.Findings) != len(before) {
					t.Errorf("the findings are %+v, want none beside the earlier ones", l.got.Findings)
				}
				for _, f := range l.got.Findings {
					if f.State != "fixed" {
						t.Errorf("the finding %s by %s is %s, want fixed", f.ID, f.Source.Name, f.State)
					}
				}
			})
		})
	}
}

// TestALockedCheckWithNoResultFileGetsAFinding is a Verify run whose step results lose
// the result.json of the locked check before the review: the round has the finding that
// the check has no result, and qory sends changes-requested.
func TestALockedCheckWithNoResultFileGetsAFinding(t *testing.T) {
	l := &liveLedger{}
	first := true
	r, joins, p, _, _ := verifyReviewRun(t, l, verifyReview{verification: allMet, joined: func(spec session.SessionSpec) {
		if !first {
			return
		}
		first = false
		for _, m := range spec.Mounts {
			if filepath.Base(m.Path) != "step-results-1" {
				continue
			}
			dir := filepath.Join(m.Path, "first", "check")
			if err := os.Chmod(dir, 0o755); err != nil {
				t.Error(err)
			}
			if err := os.Remove(filepath.Join(dir, "result.json")); err != nil {
				t.Error(err)
			}
			if err := os.Chmod(dir, 0o555); err != nil {
				t.Error(err)
			}
		}
	}})
	r.wantsClose(t, event.StateSucceeded, 0)
	if len(joins) != 2 {
		t.Fatalf("%d joins, want 2\n%s", len(joins), r.out)
	}
	if got, want := l.points(), []string{"locked-checks: A check has no result."}; !slices.Equal(got, want) {
		t.Errorf("the raises are %q, want %q", got, want)
	}
	if len(p.api.verdicts) != 1 || verdictOf(t, p.api.verdicts[0]) != "changes-requested" {
		t.Errorf("the verdicts are %v, want one changes-requested", p.api.verdicts)
	}
}

// TestACommitOfSession1StopsTheReviewAfterTheStepsWereReused is a Verify run of three
// sessions whose session 1 commits in its checkout, which pushes nothing. Session 2 reads
// the results of the steps before session 1, which ran on the commit before. The review
// reads the checkout's HEAD in the copy session, finds another commit than the one the
// steps ran on, and stops the run: no review session joins, and qory sends no verdict.
func TestACommitOfSession1StopsTheReviewAfterTheStepsWereReused(t *testing.T) {
	l := &liveLedger{}
	n := 0
	r, joins, p, _, _ := verifyReviewRun(t, l, verifyReview{verification: allMet,
		answers: []string{answerFor(2, "hello"), answerFor(3, "review-changes")},
		joined: func(spec session.SessionSpec) {
			if n++; n != 1 {
				return
			}
			writeFile(t, filepath.Join(spec.Dir, "local.txt"), "a commit of session 1\n")
			commitAll(t, spec.Dir, "A commit that no push moved the branch to")
		}})
	r.wantsClose(t, event.StateFailed, 1)
	wants(t, r.out, "The checkout's HEAD is not the commit the review reads, so the review did not start")
	if len(joins) != 2 {
		t.Errorf("%d sessions joined, want the two of hello and no review\n%s", len(joins), r.out)
	}
	if results, _ := joins[0].qory["step_results"].(string); len(joins) == 2 && (results == "" || joins[1].qory["step_results"] != results) {
		t.Errorf("session 2 has qory.step_results %v, want the folder of session 1, %q", joins[1].qory["step_results"], results)
	}
	if len(p.api.verdicts) != 0 || len(l.posts) != 0 {
		t.Errorf("the verdicts are %v and %d rounds were posted, want neither", p.api.verdicts, len(l.posts))
	}
}

// TestALaterSessionReadsTheStepsOfSession1 is a Verify run of three sessions, as a stage
// with demo scenarios has them: two sessions of hello, whose workflow declares the steps,
// then the review. The steps run once, before session 1. Session 2 starts, since its
// before_session is session 1's, and reads the same results at the same path, bound
// read-only once, as session 1 does. The review as session 3 reads them too, and qory
// sends passed.
func TestALaterSessionReadsTheStepsOfSession1(t *testing.T) {
	l := &liveLedger{}
	var records []string
	r, joins, p, _, s := verifyReviewRun(t, l, verifyReview{verification: allMet,
		answers: []string{answerFor(2, "hello"), answerFor(3, "review-changes")},
		joined: func(spec session.SessionSpec) {
			for _, m := range spec.Mounts {
				if filepath.Base(m.Path) == "step-results-1" && m.ReadOnly {
					data, _ := os.ReadFile(filepath.Join(m.Path, "first", "check", "result.json"))
					records = append(records, string(data))
				}
			}
		}})
	r.wantsClose(t, event.StateSucceeded, 0)
	if len(joins) != 3 || joins[2].seen == nil {
		t.Fatalf("%d joins, want two sessions of hello and the review\n%s", len(joins), r.out)
	}
	if len(s.specs) != 1 {
		t.Errorf("%d steps ran, want the one before session 1", len(s.specs))
	}
	results, _ := joins[0].qory["step_results"].(string)
	for i, j := range joins {
		if got, _ := j.qory["step_results"].(string); results == "" || got != results {
			t.Errorf("session %d has qory.step_results %q, want the folder of session 1, %q", i+1, got, results)
		}
	}
	if len(records) != 3 || !strings.Contains(records[0], `"id":"check"`) || records[1] != records[0] || records[2] != records[0] {
		t.Errorf("the sessions read the result.json %q, want the same record three times, each from one read-only mount", records)
	}
	if len(p.api.verdicts) != 1 || verdictOf(t, p.api.verdicts[0]) != "passed" {
		t.Errorf("the verdicts are %v, want one passed", p.api.verdicts)
	}
}

// TestTheReviewAfterVerifyReadsTheListOfChangedCheckFiles is a Verify run whose lock has
// a put_back of the whole repository from the start commit: before the review session
// joins, the step results have second/put-back.json with the file that the commit under
// review adds, the review session reads it through the read-only mount of the step
// results, and Verify's session, which joined before, did not have it.
func TestTheReviewAfterVerifyReadsTheListOfChangedCheckFiles(t *testing.T) {
	l := &liveLedger{}
	var files []string
	var modes []fs.FileMode
	r, joins, p, head, _ := verifyReviewRun(t, l, verifyReview{verification: allMet,
		lock: func(p *pushRepo) string {
			return fmt.Sprintf(`{"criteria": {"version": 3}, "step_manifest": {"steps": [{"id": "check", "command": "sh run.sh", `+
				`"result_file": "out/check.json", "minutes": 5, "read_only": []}], "put_back": {"base": [{"commit": %q}], `+
				`"folders": [{"path": "."}], "keep": [], "steps": ["check"]}}}`, p.first)
		},
		joined: func(spec session.SessionSpec) {
			for _, m := range spec.Mounts {
				if filepath.Base(m.Path) != "step-results-1" || !m.ReadOnly || m.Target != "" {
					continue
				}
				file := filepath.Join(m.Path, "second", "put-back.json")
				data, _ := os.ReadFile(file)
				files = append(files, string(data))
				if info, err := os.Lstat(file); err == nil {
					modes = append(modes, info.Mode(), dirMode(t, filepath.Dir(file)))
				}
			}
		}})
	r.wantsClose(t, event.StateSucceeded, 0)
	if len(joins) != 2 || len(files) != 2 {
		t.Fatalf("%d joins and %d reads of the step results, want 2 and 2\n%s", len(joins), len(files), r.out)
	}
	want := fmt.Sprintf(`{"repositories":[{"base":%q,"commit":%q,"check_folders":["."],"folders_above":[],"files":[`+
		`{"path":"earlier.txt","status":"A","where":"check","binary":false,"put_back":true}]}]}`+"\n", p.first, head)
	if files[0] != "" || files[1] != want {
		t.Errorf("Verify's session read %q and the review %q, want no file and %q", files[0], files[1], want)
	}
	if !slices.Equal(modes, []fs.FileMode{0o444, 0o555}) {
		t.Errorf("the file and its folder have the modes %v, want 0444 and 0555", modes)
	}
	// The settings of the review session allow it to read the step results.
	results, _ := joins[1].qory["step_results"].(string)
	if args := strings.Join(joins[1].spec.Args, "\n"); results == "" || !strings.Contains(args, "Read(/"+results+"/**)") {
		t.Errorf("the review session's arguments have no Read rule for the step results %q:\n%s", results, args)
	}
	if len(p.api.verdicts) != 1 || verdictOf(t, p.api.verdicts[0]) != "passed" {
		t.Errorf("the verdicts are %v, want one passed", p.api.verdicts)
	}
}

// TestTheFindingOfACriterionHasTheCauseOfItsChecks is a Verify run whose lock has the
// locked check ac-1-1 and a put_back of the whole repository from the start commit. The
// check passes on the commit and fails in the put-back copy, and the verification has ac-1
// as not_met. Verify's session works in the checkout, and the review in another folder,
// with the step results read-only and no mount of the checkout. The stored finding of ac-1
// has the row's evidence as its problem, and as its proof the check's line in the put-back
// copy and the file that the copy put back.
func TestTheFindingOfACriterionHasTheCauseOfItsChecks(t *testing.T) {
	l := &liveLedger{}
	const evidence = "The footer shows 10.00 with the earlier tests."
	r, joins, p, _, _ := verifyReviewRun(t, l, verifyReview{
		verification: func(head string) []byte {
			return verificationFor(head, `{"criterion":"ac-1","state":"not_met","evidence":"`+evidence+`"}`, "")
		},
		lock: func(p *pushRepo) string {
			return fmt.Sprintf(`{"criteria": {"version": 3}, "step_manifest": {"steps": [{"id": "ac-1-1", "command": "sh run.sh", `+
				`"result_file": "out/ac-1-1.json", "minutes": 5, "read_only": []}], "put_back": {"base": [{"commit": %q}], `+
				`"folders": [{"path": "."}], "keep": [], "steps": ["ac-1-1"]}}}`, p.first)
		},
		stepExit: func(name string) int {
			if strings.Contains(name, "second/") {
				return 1
			}
			return 0
		},
	})
	r.wantsClose(t, event.StateSucceeded, 0)
	if len(joins) != 2 || joins[1].seen == nil {
		t.Fatalf("%d joins, want Verify's session and the review\n%s", len(joins), r.out)
	}
	checkout := joins[0].spec.Dir
	results, _ := joins[0].qory["step_results"].(string)
	review := joins[1].spec
	if results == "" || review.Dir == checkout || !slices.Contains(review.Mounts, wall.Mount{Path: results, ReadOnly: true}) ||
		slices.ContainsFunc(review.Mounts, func(m wall.Mount) bool { return m.Path == checkout || m.Path == results && !m.ReadOnly }) {
		t.Errorf("the review works in %s with the mounts %+v, want another folder than the checkout %s, and the step results %q read-only",
			review.Dir, review.Mounts, checkout, results)
	}
	var found []contracts.Finding
	for _, f := range l.got.Findings {
		if f.Source.Kind == "criterion" && f.Source.Name == "ac-1" {
			found = append(found, f)
		}
	}
	want := "Locked check ac-1-1 failed with exit status 1 in the put-back copy.\n" +
		`Files put back to their base for the put-back copy: "earlier.txt".`
	if len(found) != 1 || found[0].Problem != evidence || found[0].Proof != want {
		t.Fatalf("the findings of ac-1 are %+v, want one with the problem %q and the proof %q", found, evidence, want)
	}
	if len(p.api.verdicts) != 1 || verdictOf(t, p.api.verdicts[0]) != "changes-requested" {
		t.Errorf("the verdicts are %v, want one changes-requested", p.api.verdicts)
	}
}

// TestAChangedCauseReplacesTheFindingInTheNextRound is three Verify runs on one work item
// whose lock has the locked check ac-1-1 and a put_back, and whose verification has ac-1 as
// not_met. In rounds 1 and 2 the check passes on the commit and fails in the put-back copy:
// round 1 raises the finding of ac-1, and round 2, with the same cause, repeats it. In
// round 3 the check fails on the commit too: the old finding closes as dismissed with "The
// cause changed.", and a new one has the new cause as its proof.
func TestAChangedCauseReplacesTheFindingInTheNextRound(t *testing.T) {
	l := &liveLedger{}
	notMet := func(head string) []byte {
		return verificationFor(head, `{"criterion":"ac-1","state":"not_met","evidence":"The footer shows 10.00."}`, "")
	}
	lock := func(p *pushRepo) string {
		return fmt.Sprintf(`{"criteria": {"version": 3}, "step_manifest": {"steps": [{"id": "ac-1-1", "command": "sh run.sh", `+
			`"result_file": "out/ac-1-1.json", "minutes": 5, "read_only": []}], "put_back": {"base": [{"commit": %q}], `+
			`"folders": [{"path": "."}], "keep": [], "steps": ["ac-1-1"]}}}`, p.first)
	}
	onlySecond := func(name string) int {
		if strings.Contains(name, "second/") {
			return 1
		}
		return 0
	}
	const putBack = "Locked check ac-1-1 failed with exit status 1 in the put-back copy.\n" +
		`Files put back to their base for the put-back copy: "earlier.txt".`
	// lastEvents is each event of the newest post as "<kind> <by> <reason>", with the
	// source of a raise in place of the reason.
	lastEvents := func() []string {
		l.mu.Lock()
		defer l.mu.Unlock()
		var out []string
		for _, e := range l.posts[len(l.posts)-1].Events {
			what := e.Reason
			if e.Source != nil {
				what = e.Source.Kind + "/" + e.Source.Name
			}
			out = append(out, strings.TrimSpace(e.Kind+" "+e.By+" "+what))
		}
		return out
	}
	// open is the proof of each open finding of ac-1.
	open := func() []string {
		l.mu.Lock()
		defer l.mu.Unlock()
		var out []string
		for _, f := range l.got.Findings {
			if f.State == "open" && f.Source.Kind == "criterion" && f.Source.Name == "ac-1" {
				out = append(out, f.Proof)
			}
		}
		return out
	}
	// Each round is a subtest, so each run starts from the test's working folder.
	for _, round := range []struct {
		name     string
		stepExit func(string) int
		events   []string
		proof    string
	}{
		{"round 1", onlySecond, []string{"raise locked-checks criterion/ac-1"}, putBack},
		{"round 2, the same cause", onlySecond, []string{"repeat locked-checks"}, putBack},
		// The check's failure on the commit also raises its finding of the locked check.
		{"round 3, another cause", func(string) int { return 1 },
			[]string{"close_dismissed locked-checks The cause changed.", "raise locked-checks criterion/ac-1", "raise locked-checks check/locked-check-ac-1-1"},
			"Locked check ac-1-1 failed with exit status 1.\nLocked check ac-1-1 failed with exit status 1 in the put-back copy."},
	} {
		t.Run(round.name, func(t *testing.T) {
			r, _, _, _, _ := verifyReviewRun(t, l, verifyReview{verification: notMet, lock: lock, stepExit: round.stepExit})
			r.wantsClose(t, event.StateSucceeded, 0)
			if got := lastEvents(); !slices.Equal(got, round.events) {
				t.Errorf("the events are %q, want %q", got, round.events)
			}
			if got := open(); !slices.Equal(got, []string{round.proof}) {
				t.Errorf("the open findings of ac-1 have the proofs %q, want one with %q", got, round.proof)
			}
		})
	}
}

// dirMode is the permission bits of the folder dir.
func dirMode(t *testing.T, dir string) fs.FileMode {
	t.Helper()
	info, err := os.Lstat(dir)
	if err != nil {
		t.Error(err)
		return 0
	}
	return info.Mode().Perm()
}

// TestALaterSessionWithAnotherBeforeSessionStopsTheRun is a Verify run whose session 2
// starts a workflow that declares another pushed_by in its before_session than the
// workflow of session 1: the results of the steps before session 1 came from another
// declaration, so the run stops before session 2 with harness_invalid and the fix first.
func TestALaterSessionWithAnotherBeforeSessionStopsTheRun(t *testing.T) {
	l := &liveLedger{}
	other := strings.Replace(stepsBefore, "pushed_by: write-checks", "pushed_by: write-other-checks", 1)
	if other == stepsBefore {
		t.Fatal("stepsBefore has no pushed_by: write-checks to replace")
	}
	r, joins, p, _, _ := verifyReviewRun(t, l, verifyReview{verification: allMet,
		stack:   "workflows:\n  hello:\n    name: Hello\n    access: write-no-push\n    judges: false\n" + stepsBefore + "\n  review-changes:\n    name: Review changes\n    access: write-no-push\n    judges: false\n" + other + "\n",
		answers: []string{answerFor(2, "review-changes")}})
	r.wantsClose(t, event.StateFailed, 1)
	r.wantsReason(t, string(contracts.EndCodeHarnessInvalid))
	if r.err == nil || !strings.HasPrefix(r.err.Error(), "Declare the same before_session on this workflow as on the workflow of session 1.\n") {
		t.Errorf("the run returned %v, want the stop with the fix first", r.err)
	}
	if len(joins) != 1 || len(p.api.verdicts) != 0 {
		t.Errorf("%d sessions joined and the verdicts are %v, want session 1 alone and no verdict", len(joins), p.api.verdicts)
	}
}

// TestEachSessionOfAVerifyRunGetsItsVerdictRule is a Verify run that POSTs the verdict
// passed, changes-requested and escalate, and pushes each as a verdict, before session 1,
// in the Verify session and in the review: the rule changes with the session. The Verify
// session records only escalate because the stack gives its workflow judges: false; qory
// does not tell Verify from another workflow at write-no-push. The review session, whose
// workflow judges, still may not record passed: qory sends it after the round.
func TestEachSessionOfAVerifyRunGetsItsVerdictRule(t *testing.T) {
	l := &liveLedger{}
	v := &verdictProbe{}
	r, joins, _, _, _ := verifyReviewRun(t, l, verifyReview{verification: allMet, onSetCheck: v.setCheck,
		joined: func(session.SessionSpec) { v.try() }})
	r.wantsClose(t, event.StateSucceeded, 0)
	if len(joins) != 2 || len(v.tries) != 3 {
		t.Fatalf("%d joins and %d tries, want 2 and 3\n%s", len(joins), len(v.tries), r.out)
	}
	wantTry(t, "before session 1", v.tries[0], beforeInputs)
	wantTry(t, "in the Verify session", v.tries[1], limited)
	wantTry(t, "in the review after Verify", v.tries[2], reviews)
}

// TestTheReviewAfterVerifyStopsWithoutStepResults is a run at write-no-push whose first
// workflow declares no before_session, so the run has no step results: the review after
// it stops before it starts, and qory sends no verdict.
func TestTheReviewAfterVerifyStopsWithoutStepResults(t *testing.T) {
	l := &liveLedger{}
	cfg := reviewCfg{findings: l.get, postFindings: l.post, noSuite: true, writes: []int{},
		stack: strings.Replace(verifyStack, stepsBefore+"\n", "", 1),
		setup: func(p *pushRepo) { verifyWork(t, p, true) }}
	r, joins, p := reviewRunWith(t, cfg, answerFor(2, "review-changes"))
	r.wantsClose(t, event.StateFailed, 1)
	wants(t, r.out, "Declare before_session on the workflow of session 1 in the harness, then start the stage again.\n"+
		"  The review after Verify reads the results of the steps before session 1, and this run ran none, so the review did not start")
	if len(joins) != 1 || len(p.api.verdicts) != 0 {
		t.Errorf("%d sessions joined and the verdicts are %v, want Verify's session alone and no verdict", len(joins), p.api.verdicts)
	}
}

// TestAWorkflowThatStartsReviewersAtWriteNoPushStopsTheRun is a harness whose Verify
// workflow still starts the reviewers itself, at write-no-push with a review_group: the
// run stops before session 1, and before a later session of such a workflow, with the fix
// first, and no verdict is recorded.
func TestAWorkflowThatStartsReviewersAtWriteNoPushStopsTheRun(t *testing.T) {
	const fix = "qory run: Remove review_group from this workflow, and start its reviewers from a later workflow with `access: read`.\n" +
		"  The workflow %s starts reviewers in a write-no-push session, so the session did not start; the code is used"
	old := "workflows:\n  hello:\n    name: Hello\n    access: write-no-push\n    review_group: reviewers\n"
	later := "workflows:\n  hello:\n    name: Hello\n    access: write-no-push\n    judges: false\n  review-changes:\n    name: Review changes\n    access: write-no-push\n    review_group: reviewers\n"
	for _, c := range []struct {
		name, stack, workflow string
		answers               []string
		joins                 int
	}{
		{"session 1", old, "hello", nil, 0},
		{"a later session", later, "review-changes", []string{answerFor(2, "review-changes")}, 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			l := &liveLedger{}
			cfg := reviewCfg{findings: l.get, postFindings: l.post, noSuite: true, writes: []int{}, stack: c.stack,
				setup: func(p *pushRepo) { verifyWork(t, p, true) }}
			r, joins, p := reviewRunWith(t, cfg, c.answers...)
			r.wantsClose(t, event.StateFailed, 1)
			wants(t, r.out, fmt.Sprintf(fix, c.workflow))
			r.wantsReason(t, string(contracts.EndCodeHarnessInvalid))
			if len(joins) != c.joins || len(p.api.verdicts) != 0 {
				t.Errorf("%d sessions joined and the verdicts are %v, want %d and none", len(joins), p.api.verdicts, c.joins)
			}
		})
	}
}

// TestTheReviewAfterVerifyStopsWithNoBase is a Verify run whose stage's input is a
// pull-request version with another head than the checkout's commit, and whose work item
// has no stored base: the run closes failed with the cause before the review session.
func TestTheReviewAfterVerifyStopsWithNoBase(t *testing.T) {
	l := &liveLedger{}
	cfg := reviewCfg{findings: l.get, postFindings: l.post, noSuite: true, writes: []int{}, stack: verifyStack,
		setup:     func(p *pushRepo) { verifyWork(t, p, false) },
		beforeRun: func(p *pushRepo) { stepsOn(t, p, lockOf{stepsLock(3, "check"), "write-checks"}) }}
	r, joins, p := reviewRunWith(t, cfg, answerFor(2, "review-changes"))
	r.wantsClose(t, event.StateFailed, 1)
	wants(t, r.out, "The run has no base commit for the diff, so the review did not start")
	if len(joins) != 1 || len(p.api.verdicts) != 0 {
		t.Errorf("%d sessions joined and the verdicts are %v, want Verify's session alone and no verdict", len(joins), p.api.verdicts)
	}
}

// TestTheReviewAfterVerifyStopsOnABaseThatIsNoStart is a Verify run whose stage's input is
// a pull-request version with the checkout's commit as its head and as its base, which is
// no start of the run that wrote it: the run closes failed with the cause before the review
// session.
func TestTheReviewAfterVerifyStopsOnABaseThatIsNoStart(t *testing.T) {
	l := &liveLedger{}
	cfg := reviewCfg{findings: l.get, postFindings: l.post, noSuite: true, writes: []int{}, stack: verifyStack,
		setup: func(p *pushRepo) {
			head := p.earlierPush(t)
			p.api.pushedCommits = fmt.Sprintf(`[{"system":%q,"path":"acme/site","collection":"R_1001","write_path":"qory/wi_8Kx2mQ4vT9","commit":%q,"run_id":"run_old","cancelled":false,"at":"2026-11-16T09:00:00Z"}]`, proxygittest.Host, head)
			p.api.addVersionBy("run_old", "pull-request", "pull-request.json", pullRequestOf(head, head))
			p.api.inputs = `[{"type":"pull-request","required":false,"version":{"id":"av_1","number":1}}]`
		},
		beforeRun: func(p *pushRepo) { stepsOn(t, p, lockOf{stepsLock(3, "check"), "write-checks"}) }}
	r, joins, _ := reviewRunWith(t, cfg, answerFor(2, "review-changes"))
	r.wantsClose(t, event.StateFailed, 1)
	wants(t, r.out, "The base of the change request is not the start of its run, so the review did not start")
	if len(joins) != 1 {
		t.Errorf("%d sessions joined, want Verify's session alone", len(joins))
	}
}

// TestTheReviewAfterVerifyDiffsFromTheNewerBase: Qory Apiary stores the start commit of the
// target as the base, then the default branch moved to a new commit, and the branch was cut
// again there, as after a cancelled run. The run's target version is the new commit, so the
// merge base of the head and the target version is the new commit, which is newer than the
// stored base: the diff starts there and has the change of the branch alone.
func TestTheReviewAfterVerifyDiffsFromTheNewerBase(t *testing.T) {
	l := &liveLedger{}
	work := func(p *pushRepo) string {
		other := tempDir(t)
		proxygittest.Git(t, other, "clone", "--quiet", p.bare, ".")
		proxygittest.Git(t, other, "checkout", "--quiet", p.first)
		writeFile(t, filepath.Join(other, "moved.txt"), "moved\n")
		commitAll(t, other, "The default branch moved")
		proxygittest.Git(t, other, "push", "--quiet", "origin", "HEAD:refs/heads/main")
		moved := proxygittest.Git(t, other, "rev-parse", "HEAD")
		writeFile(t, filepath.Join(other, "earlier.txt"), "earlier\n")
		commitAll(t, other, "A run on the moved branch")
		proxygittest.Git(t, other, "push", "--quiet", "origin", "HEAD:refs/heads/qory/"+workItem)
		head := p.branchHead(t)
		p.api.pushedCommits = fmt.Sprintf(`[{"system":%q,"path":"acme/site","collection":"R_1001","write_path":"qory/wi_8Kx2mQ4vT9","commit":%q,"run_id":"run_old","cancelled":false,"at":"2026-11-16T09:00:00Z"}]`, proxygittest.Host, head)
		p.api.addVersionBy("run_old", "pull-request", "pull-request.json", pullRequestOf(head, moved))
		p.api.inputs = `[{"type":"pull-request","required":false,"version":{"id":"av_1","number":1}}]`
		change := p.change
		p.change = func(d map[string]any) {
			if change != nil {
				change(d)
			}
			d["target_version"] = moved
		}
		target := contracts.Target{Collection: "R_1001", Address: &contracts.TargetAddress{System: proxygittest.Host, Path: "acme/site"}}
		l.got.Bases = []contracts.FindingBase{{Target: target, Base: p.first}}
		return head
	}
	r, joins, _, _, _ := verifyReviewRun(t, l, verifyReview{verification: allMet, work: work})
	r.wantsClose(t, event.StateSucceeded, 0)
	if len(joins) != 2 || joins[1].seen == nil {
		t.Fatalf("%d joins, want Verify's session and the review\n%s", len(joins), r.out)
	}
	diff := joins[1].seen.diff
	if !strings.Contains(diff, "+++ b/earlier.txt") || strings.Contains(diff, "moved.txt") {
		t.Errorf("review_session.diff is %q, want the change of the branch from the new commit alone", diff)
	}
}

// changeRequestWork is the setup of a Verify run of a work item that came from a person's
// change request #34, with why in its run documents: its branch pr-34 is cut from release
// and has the commits of first.txt and earlier.txt. It returns the two commits.
func changeRequestWork(t *testing.T, p *pushRepo, why string) (first, head string) {
	t.Helper()
	personBranch(t, p, "main", "release", "release.txt", "release\n")
	first = personBranch(t, p, "release", "pr-34", "first.txt", "first\n")
	head = personBranch(t, p, "pr-34", "pr-34", "earlier.txt", "earlier\n")
	change := p.change
	p.change = func(d map[string]any) {
		change(d)
		d["change_requests"] = []any{map[string]any{"collection": "R_1001", "ref": "#34", "write_path": "pr-34", "base_ref": "release", "why": why}}
		d["must_understand"] = []any{"/change_requests"}
	}
	return first, head
}

// nothingToCheck is a verification of commit of a work item with no acceptance criteria.
func nothingToCheck(commit string) []byte {
	return []byte(fmt.Sprintf(`{"target_version":%q,"matrix":[],"failed_scenarios":[],"model_families":["example"]}`, commit))
}

// acmeSite is the target of the runs of [verifyReviewRun].
var acmeSite = contracts.Target{Collection: "R_1001", Address: &contracts.TargetAddress{System: proxygittest.Host, Path: "acme/site"}}

// TestVerifyRunsOnAChangeRequestWithNoAcceptanceCriteria is a Verify run of a work item that
// came from a person's change request and has no acceptance criteria: two sessions of hello,
// whose workflow declares steps, then the review. No step runs and no session has
// qory.step_results, and the setup still closes before session 1. A verification with no
// criterion and no criteria_version raises no finding, the open finding of a criterion from
// an earlier round closes, and qory sends passed. The diff starts where the branch meets
// the change request's base_ref, or at the base that Qory Apiary stores when it is newer.
func TestVerifyRunsOnAChangeRequestWithNoAcceptanceCriteria(t *testing.T) {
	for _, c := range []struct {
		name   string
		stored bool
	}{{"no stored base", false}, {"a stored base", true}} {
		t.Run(c.name, func(t *testing.T) {
			l := &liveLedger{}
			l.got.Findings = []contracts.Finding{{ID: "f1", Target: acmeSite, Stage: "st_a", State: "open", Severity: "blocking",
				Source: contracts.FindingSource{Kind: "criterion", Name: "ac-1"},
				Events: []contracts.FindingEvent{{Kind: "raised", Round: 1, Stage: "st_a"}}}}
			var removed []int
			r, joins, p, head, _ := verifyReviewRun(t, l, verifyReview{verification: nothingToCheck, noCriteria: true,
				answers: []string{answerFor(2, "hello"), answerFor(3, "review-changes")},
				work: func(p *pushRepo) string {
					first, head := changeRequestWork(t, p, "source")
					if c.stored {
						l.got.Bases = []contracts.FindingBase{{Target: acmeSite, Base: first}}
					}
					return head
				}})
			r.wantsClose(t, event.StateSucceeded, 0)
			if len(joins) != 3 || joins[2].seen == nil {
				t.Fatalf("%d joins, want two sessions of hello and the review\n%s", len(joins), r.out)
			}
			for i, j := range joins {
				removed = append(removed, j.removed)
				if got, ok := j.qory["step_results"]; ok {
					t.Errorf("session %d has qory.step_results %v, want none", i+1, got)
				}
			}
			if removed[0] != 1 || !slices.Equal(stepsOrder(r.calls), []string{"setup", "remove setup"}) {
				t.Errorf("session 1 joined after %d removals of the setup container, and the calls are %q", removed[0], stepsOrder(r.calls))
			}
			seen := joins[2].seen
			if seen.commit != head {
				t.Errorf("the review reads %s, want the change request's head %s", seen.commit, head)
			}
			if !strings.Contains(seen.diff, "+++ b/earlier.txt") || strings.Contains(seen.diff, "release.txt") ||
				strings.Contains(seen.diff, "first.txt") == c.stored {
				t.Errorf("review_session.diff is %q", seen.diff)
			}
			if got := l.points(); len(got) != 0 || l.got.Findings[0].State != "fixed" {
				t.Errorf("the raises are %q and the finding of ac-1 is %s, want none and fixed", got, l.got.Findings[0].State)
			}
			if len(p.api.verdicts) != 1 || verdictOf(t, p.api.verdicts[0]) != "passed" {
				t.Errorf("the verdicts are %v, want one passed", p.api.verdicts)
			}
		})
	}
}

// TestAVerifyRunWithNoApprovedCriteriaStops is a Verify run that stops before session 1, as
// its work item came from a change request and its acceptance criteria wait for approval.
func TestAVerifyRunWithNoApprovedCriteriaStops(t *testing.T) {
	v := verifyReview{draft: true, verification: nothingToCheck, work: func(p *pushRepo) string {
		_, head := changeRequestWork(t, p, "source")
		return head
	}}
	r, joins, _, _, _ := verifyReviewRun(t, &liveLedger{}, v)
	r.wantsClose(t, event.StateFailed, 1)
	wants(t, r.out, "The work item has no approved version of an artifact that the workflow needs.", " in Qory Apiary; the code is used")
	if len(joins) != 0 || slices.Contains(r.calls, "setup") {
		t.Errorf("%d sessions joined and the calls are %q, want none and no setup", len(joins), r.calls)
	}
}

// demoCriteria is a document of check-criteria whose criteria a demo or a person checks:
// ac-1 by a demo, ac-2 by a person, and ac-3, checked by tests, removed.
const demoCriteria = `{"summary":"The price page shows the new price.","criteria":[{"id":"ac-1","text":"The page shows 12.50.","check":"Demo: Open the page"},` +
	`{"id":"ac-2","text":"The price reads well.","check":"Person"},{"id":"ac-3","text":"Old.","check":"Tests","removed":{"reason":"Dropped."}}]}`

// TestVerifyRunsNoStepsWhenNoCriterionNeedsATest is a Verify run of a ticket: with no
// acceptance criteria, as on the fast track, also when the ticket names a change request,
// and with criteria that a demo or a person checks, no step runs and neither session has
// qory.step_results; with a criterion that tests check, the locked check runs as before.
// The review reads the base of the pull-request version. With criteria, the verification
// must list each live criterion of the approved version 3 in the launch snapshot, the
// version the steps would pin.
func TestVerifyRunsNoStepsWhenNoCriterionNeedsATest(t *testing.T) {
	both := `{"criterion":"ac-1","state":"met","evidence":"The demo shows it."},{"criterion":"ac-2","state":"person","evidence":"A person reads it."}`
	for name, c := range map[string]struct {
		v      verifyReview
		steps  int
		points []string
	}{
		"no criteria": {v: verifyReview{noCriteria: true, verification: nothingToCheck}},
		"no criteria, a change request named": {v: verifyReview{noCriteria: true, verification: nothingToCheck, work: func(p *pushRepo) string {
			changeRequestWork(t, p, "named")
			return verifyWork(t, p, true)
		}}},
		"a demo and a person": {v: verifyReview{criteriaDoc: demoCriteria, verification: func(head string) []byte { return verificationFor(head, both, "") }}},
		"a criterion left out": {v: verifyReview{criteriaDoc: demoCriteria, verification: allMet},
			points: []string{"locked-checks: AC-2 was not verified."}},
		"another version": {v: verifyReview{criteriaDoc: demoCriteria, verification: func(head string) []byte { return verificationOn(head, 2, both, "") }},
			points: []string{"verification: " + "Verify stored no verification of the newest acceptance criteria."}},
		"a criterion for tests": {v: verifyReview{verification: allMet}, steps: 1},
	} {
		t.Run(name, func(t *testing.T) {
			l := &liveLedger{}
			r, joins, p, head, s := verifyReviewRun(t, l, c.v)
			r.wantsClose(t, event.StateSucceeded, 0)
			if len(joins) != 2 || joins[1].seen == nil {
				t.Fatalf("%d joins, want Verify's session and the review\n%s", len(joins), r.out)
			}
			ran := 0
			if s != nil {
				ran = len(s.specs)
			}
			_, hasResults := joins[0].qory["step_results"]
			if ran != c.steps || hasResults != (c.steps > 0) {
				t.Errorf("%d steps ran and session 1 has qory.step_results %v, want %d", ran, hasResults, c.steps)
			}
			if seen := joins[1].seen; seen.commit != head || !strings.Contains(seen.diff, "+++ b/earlier.txt") {
				t.Errorf("the review reads %s with the diff %q, want %s from the version's base", seen.commit, seen.diff, head)
			}
			if got := l.points(); !slices.Equal(got, c.points) {
				t.Errorf("the raises are %q, want %q", got, c.points)
			}
			verdict := "passed"
			if len(c.points) > 0 {
				verdict = "changes-requested"
			}
			if len(p.api.verdicts) != 1 || verdictOf(t, p.api.verdicts[0]) != verdict {
				t.Errorf("the verdicts are %v, want one %s", p.api.verdicts, verdict)
			}
		})
	}
}

// TestAChangeRequestWithCriteriaIsVerifiedAgainstThem is a Verify run of a work item that
// came from a change request and has approved acceptance criteria: its locked check runs,
// and a verification that checked no criterion, or has no criteria_version, gets a finding.
func TestAChangeRequestWithCriteriaIsVerifiedAgainstThem(t *testing.T) {
	for name, verification := range map[string]func(string) []byte{
		"an empty matrix": func(head string) []byte { return verificationFor(head, "", "") },
		"no criteria_version": func(head string) []byte {
			return []byte(strings.Replace(string(allMet(head)), `"criteria_version":3,`, "", 1))
		},
	} {
		t.Run(name, func(t *testing.T) {
			l := &liveLedger{}
			r, joins, _, _, s := verifyReviewRun(t, l, verifyReview{verification: verification, work: func(p *pushRepo) string {
				first, head := changeRequestWork(t, p, "source")
				l.got.Bases = []contracts.FindingBase{{Target: acmeSite, Base: first}}
				return head
			}})
			r.wantsClose(t, event.StateSucceeded, 0)
			if len(joins) != 2 || len(s.specs) != 1 {
				t.Fatalf("%d joins and %d steps, want 2 and 1\n%s", len(joins), len(s.specs), r.out)
			}
			if got, want := l.points(), []string{"verification: The stage has no verification of this commit that qory can read."}; !slices.Equal(got, want) {
				t.Errorf("the raises are %q, want %q", got, want)
			}
		})
	}
}

// verdictPush is the body of a POST of /artifacts that pushes the file of a verdict in the
// artifact type typ.
func verdictPush(t *testing.T, typ, verdict string) []byte {
	t.Helper()
	body, err := json.Marshal(map[string]any{"type": typ, "name": "main", "files": []map[string]any{
		{"filename": "verdict.json", "content_type": "application/json", "content_base64": base64.StdEncoding.EncodeToString([]byte(verdict))},
	}})
	if err != nil {
		t.Fatal(err)
	}
	return body
}

// passedBody is the body of a POST of the verdict passed.
const passedBody = `{"verdict":"passed"}`
