package cmd_test

import (
	"context"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/qoryai/forager/event"
	"github.com/qoryai/forager/session"
)

// continueAtReview runs the run that continues the last run of p, which paused in its
// review session, as Qory Apiary starts it: the documents of the paused run, with the
// workflow review-changes, which paused, and with base_held. The run has a new checkout,
// and its session is a new one. It returns the run and its joins; the reviewer
// code-reviewer writes a report with no finding in a session with qory.review_session, and
// a session that writes commits a file.
func continueAtReview(t *testing.T, p *pushRepo, joined ...func(session.SessionSpec)) (r pushed, joins []reviewJoined) {
	t.Helper()
	p.again(t)
	change := p.change
	p.change = func(d map[string]any) {
		change(d)
		d["workflow"], d["base_held"] = "review-changes", true
	}
	p.mountsOf = func(spec session.SessionSpec) {
		for _, f := range joined {
			f(spec)
		}
		j := reviewJoined{spec: spec, qory: inputsOf(spec)}
		if rs, ok := j.qory["review_session"].(map[string]any); ok {
			j.seen = seeReview(rs, spec)
		}
		joins = append(joins, j)
	}
	r = p.run(t, func(dir string) {
		if seen := joins[len(joins)-1].seen; seen != nil {
			writeReport(t, seen, "code-reviewer", cleanReport)
			return
		}
		if joins[len(joins)-1].spec.WorkspaceReadOnly {
			return
		}
		if head := p.branchHead(t); len(joins) > 1 && head != joins[0].seen.commit {
			t.Errorf("the branch is at %s after the continued review, want the commit it read, %s", head, joins[0].seen.commit)
		}
		writeFile(t, filepath.Join(dir, "fix.txt"), "fix\n")
		commitAll(t, dir, "Fix the finding")
		writeFile(t, filepath.Join(dir, ".qory", "outbox", "pull-request", "pull-request.json"), `{"title":"Add a file"}`)
	}, numbered())
	return r, joins
}

// joinedAsReview fails the test unless j is a review join: read-only, with the review
// guard, the tools of a review session and the check of its reports, and with no outbox.
func joinedAsReview(t *testing.T, j reviewJoined) {
	t.Helper()
	if !j.spec.WorkspaceReadOnly || !slices.Contains(j.spec.Args, "--tools") {
		t.Errorf("the continued review has WorkspaceReadOnly %v and the arguments %q, want a read-only session with --tools", j.spec.WorkspaceReadOnly, j.spec.Args)
	}
	settings := claudeSettings(t, j.spec)
	if !slices.Contains(allowOf(settings), "Edit(/"+j.seen.reports+"/**)") || !slices.Contains(denyOf(settings), "Edit(/"+j.seen.commitFolder+"/**)") {
		t.Errorf("the continued review allows %q and denies %q, want writes in %s alone", allowOf(settings), denyOf(settings), j.seen.reports)
	}
	for _, m := range j.spec.Mounts {
		if !m.ReadOnly && m.Path != j.seen.reports {
			t.Errorf("the continued review can write %s, want its reports folder alone", m.Path)
		}
	}
	if outbox, ok := j.qory["outbox"]; ok {
		t.Errorf("the continued review has qory.outbox %v, want none", outbox)
	}
}

// pausedInReview fails the test unless r, a run of a writing session and a review, closed
// paused at the limit of the review's model key, with no verdict after the pause.
func pausedInReview(t *testing.T, r pushed, joins []reviewJoined, p *pushRepo) {
	t.Helper()
	if len(joins) != 2 || joins[1].seen == nil {
		t.Fatalf("%d joins, want the writing session and a review with qory.review_session\n%s", len(joins), r.out)
	}
	if len(r.closes) != 1 || r.closes[0].State != event.StatePaused || r.closes[0].Reason != event.ReasonModelKeyLimit {
		t.Fatalf("the run closed with %+v, want paused with model_key_limit\n%s", r.closes, r.out)
	}
	wants(t, r.out, "the run stopped: usage limit")
	if len(p.api.verdicts) != 0 {
		t.Errorf("the paused review sent the verdicts %v, want none", p.api.verdicts)
	}
}

// TestARunThatPausedInTheReviewOfABuildContinuesWithTheReview is a write run whose session
// 1 commits, passes its full suite and pushes, and whose session 2, the review, stops at the
// limit of its model key. The run that continues it starts at the review: its session gets
// qory.review_session of the pushed commit, as the review that paused had it, qory
// sends the verdict of the round, and the session after the review writes and pushes.
func TestARunThatPausedInTheReviewOfABuildContinuesWithTheReview(t *testing.T) {
	l := &liveLedger{}
	r, joins, p := reviewRunWith(t, reviewCfg{green: true, paused: 2, findings: l.get, postFindings: l.post},
		answerFor(2, "review-changes"), answerFor(2, "hello"))
	pausedInReview(t, r, joins, p)
	before := joins[1].seen

	r, joins = continueAtReview(t, p)
	if len(joins) != 2 {
		t.Fatalf("%d joins, want the review and a writing session\n%s", len(joins), r.out)
	}
	seen := joins[0].seen
	if seen == nil {
		t.Fatalf("the continued review has no qory.review_session\n%s", r.out)
	}
	if seen.commit != before.commit || seen.diff != before.diff || !strings.Contains(seen.diff, "+++ b/s1.txt") {
		t.Errorf("the continued review reads %s with the diff %q, want %s with %q", seen.commit, seen.diff, before.commit, before.diff)
	}
	joinedAsReview(t, joins[0])
	if _, outbox := joins[1].qory["outbox"]; joins[1].spec.WorkspaceReadOnly || !outbox {
		t.Errorf("the session after the review has WorkspaceReadOnly %v and an outbox %v, want a session at write", joins[1].spec.WorkspaceReadOnly, outbox)
	}
	if head := p.branchHead(t); head == seen.commit {
		t.Errorf("the branch is still at %s, want the commit of the session after the review", head)
	}
	r.wantsClose(t, event.StateSucceeded, 0)
	if want := `{"verdict":"passed"}`; len(p.api.verdicts) != 1 || p.api.verdicts[0] != want {
		t.Errorf("the verdicts are %v, want %s", p.api.verdicts, want)
	}
}

// TestARunThatPausedInTheReviewAfterVerifyContinuesWithTheReview is
// [TestARunThatPausedInTheReviewOfABuildContinuesWithTheReview] for a run at
// write-no-push: the continued review also gets the verification that the paused run
// stored and the results of the locked checks.
func TestARunThatPausedInTheReviewAfterVerifyContinuesWithTheReview(t *testing.T) {
	l := &liveLedger{}
	r, joins, p, head, _ := verifyReviewRun(t, l, verifyReview{verification: allMet, paused: 2})
	pausedInReview(t, r, joins, p)
	before := joins[1].seen

	p.api.writerWorkflow = "hello"
	r, joins = continueAtReview(t, p)
	if len(joins) != 1 {
		t.Fatalf("%d joins, want the review\n%s", len(joins), r.out)
	}
	seen := joins[0].seen
	if seen == nil {
		t.Fatalf("the continued review has no qory.review_session\n%s", r.out)
	}
	if seen.commit != head || seen.diff != before.diff {
		t.Errorf("the continued review reads %s with the diff %q, want %s with %q", seen.commit, seen.diff, head, before.diff)
	}
	if rs, _ := joins[0].qory["review_session"].(map[string]any); rs["verification"] == nil {
		t.Errorf("the continued review has no verification: %v", rs)
	}
	if results, _ := joins[0].qory["step_results"].(string); results == "" {
		t.Error("the continued review has no qory.step_results")
	}
	joinedAsReview(t, joins[0])
	if at := p.branchHead(t); at != head {
		t.Errorf("the branch is at %s after the continued review, want %s", at, head)
	}
	r.wantsClose(t, event.StateSucceeded, 0)
	if want := `{"verdict":"passed"}`; len(p.api.verdicts) != 1 || p.api.verdicts[0] != want {
		t.Errorf("the verdicts are %v, want %s", p.api.verdicts, want)
	}
}

// TestAContinuedReviewJoinsBesideAFailedCheck is a run that starts at a review after Verify
// whose locked check fails: the review joins all the same, and its round has the finding.
func TestAContinuedReviewJoinsBesideAFailedCheck(t *testing.T) {
	l := &liveLedger{}
	exit := 0
	r, joins, p, _, _ := verifyReviewRun(t, l, verifyReview{verification: allMet, paused: 2, canReturn: "true",
		lock: func(*pushRepo) string { return stepsLock(3, "ac-1-1") }, stepExit: func(string) int { return exit }})
	pausedInReview(t, r, joins, p)
	exit = 3
	p.api.writerWorkflow = "hello"
	r, joins = continueAtReview(t, p)
	r.wantsClose(t, event.StateSucceeded, 0)
	if len(joins) != 1 {
		t.Errorf("%d joins, want the review\n%s", len(joins), r.out)
	}
	if got, want := l.points(), []string{"locked-checks: AC-1 is not met.", "locked-checks: A check of AC-1 failed with exit status 3."}; !slices.Equal(got, want) {
		t.Errorf("the raises are %q, want %q", got, want)
	}
}

// TestAContinuedReviewWithNoVerificationGetsTheVerdictOfARunWithNoPause is a Verify run
// whose first session stored no verification, with a locked check that failed: the review
// that ran with no pause and the one that a run continued after its pause raise the same
// findings, and qory sends changes-requested for both.
func TestAContinuedReviewWithNoVerificationGetsTheVerdictOfARunWithNoPause(t *testing.T) {
	want := []string{"verification: Verify stored no verification for this commit.", "locked-checks: A check failed with exit status 3."}
	for name, paused := range map[string]int{"no pause": 0, "paused and continued": 2} {
		t.Run(name, func(t *testing.T) {
			l := &liveLedger{}
			r, joins, p, _, _ := verifyReviewRun(t, l, verifyReview{exit: 3, paused: paused, work: func(p *pushRepo) string {
				p.api.outputs = verifyOutputs
				change := p.change
				p.change = func(d map[string]any) {
					change(d)
					d["process"] = verifyProcess
				}
				return verifyWork(t, p, true)
			}})
			if paused > 0 {
				pausedInReview(t, r, joins, p)
				r, _ = continueAtReview(t, p)
			}
			r.wantsClose(t, event.StateSucceeded, 0)
			if got := l.points(); !slices.Equal(got, want) {
				t.Errorf("the raises are %q, want %q", got, want)
			}
			if len(p.api.verdicts) != 1 || verdictOf(t, p.api.verdicts[0]) != "changes-requested" {
				t.Errorf("the verdicts are %v, want one changes-requested", p.api.verdicts)
			}
		})
	}
}

// TestAContinuedReviewWithNoKnownStepsSendsNoVerdict is a run that starts at a review after
// Verify whose steps qory cannot name: the session starts as in a read run, with no
// qory.review_session, and qory sends no verdict.
func TestAContinuedReviewWithNoKnownStepsSendsNoVerdict(t *testing.T) {
	for _, c := range []struct {
		name         string
		verification func(string) []byte
		writer       string
	}{
		{"a verification of no workflow", allMet, ""},
		{"a verification of a workflow that the harness does not have", allMet, "other"},
		{"no verification, and documents with no process", nil, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			l := &liveLedger{}
			r, joins, p, _, _ := verifyReviewRun(t, l, verifyReview{verification: c.verification, paused: 2, work: func(p *pushRepo) string {
				p.api.outputs = verifyOutputs
				return verifyWork(t, p, true)
			}})
			pausedInReview(t, r, joins, p)

			p.api.writerWorkflow = c.writer
			r, joins = continueAtReview(t, p)
			r.wantsClose(t, event.StateSucceeded, 0)
			if len(joins) != 1 || joins[0].seen != nil || !joins[0].spec.WorkspaceReadOnly {
				t.Errorf("%d joins, want a read-only session with no qory.review_session\n%s", len(joins), r.out)
			}
			if len(p.api.verdicts) != 0 {
				t.Errorf("the verdicts are %v, want none", p.api.verdicts)
			}
		})
	}
}

// TestARunAtAReviewWhoseAnswerStartsAnotherWorkflowWrites is a run whose documents start at
// the review, and whose answer before session 1 starts the workflow hello: the session
// writes at the run's level, and qory pushes its commit.
func TestARunAtAReviewWhoseAnswerStartsAnotherWorkflowWrites(t *testing.T) {
	l := &liveLedger{}
	r, joins, p := reviewRunWith(t, reviewCfg{green: true, paused: 2, findings: l.get, postFindings: l.post}, answerFor(2, "review-changes"))
	pausedInReview(t, r, joins, p)
	before := p.branchHead(t)

	p.sessionZero = func(context.Context, []byte) ([]byte, error) { return []byte(firstAnswer("hello")), nil }
	r, joins = continueAtReview(t, p)
	r.wantsClose(t, event.StateSucceeded, 0)
	if len(joins) != 1 || joins[0].seen != nil || joins[0].spec.WorkspaceReadOnly {
		t.Fatalf("%d joins, want one session that writes\n%s", len(joins), r.out)
	}
	if p.branchHead(t) == before {
		t.Errorf("the branch is still at %s, want the session's commit", before)
	}
}

// TestAContinuedReviewWithoutTheArtifactIndexStops is a run that starts at a review while
// Qory Apiary does not give the work item's versions, with the feature off or on a failure:
// the run stops before the session, and qory sends no verdict.
func TestAContinuedReviewWithoutTheArtifactIndexStops(t *testing.T) {
	for name, status := range map[string]int{"the feature is off": http.StatusNotFound, "the read fails": http.StatusForbidden} {
		t.Run(name, func(t *testing.T) {
			l := &liveLedger{}
			r, joins, p := reviewRunWith(t, reviewCfg{green: true, paused: 2, findings: l.get, postFindings: l.post}, answerFor(2, "review-changes"))
			pausedInReview(t, r, joins, p)

			p.api.index = func(_ int, w http.ResponseWriter) bool {
				w.WriteHeader(status)
				return true
			}
			r, joins = continueAtReview(t, p)
			r.wantsClose(t, event.StateFailed, 1)
			if len(joins) != 0 || len(p.api.verdicts) != 0 {
				t.Errorf("%d joins and the verdicts %v, want none\n%s", len(joins), p.api.verdicts, r.out)
			}
		})
	}
}
