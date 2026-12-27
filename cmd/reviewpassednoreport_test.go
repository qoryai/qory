package cmd_test

import (
	"context"
	"fmt"
	"maps"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/qoryai/forager/event"
	"github.com/qoryai/forager/session"
	"github.com/qoryai/integrations/contracts"
)

// withSecurityReviewer adds the role security-reviewer, which reads *.txt, beside
// code-reviewer, which reads every change, to the group reviewers of the module hello. The
// change of these runs has a .txt file, so both roles are expected.
func withSecurityReviewer(t *testing.T) {
	t.Helper()
	was := reviewFiles
	files := maps.Clone(reviewFiles)
	files["modules/hello/qory-module.yaml"] = "apiVersion: qory.dev/v1alpha1\nname: hello\n" + helloScope +
		"roles: {agents: {reviewers: many}}\nprovides: {agents: {reviewers: [code-reviewer, security-reviewer]}}\n"
	files["modules/hello/agents/security-reviewer.md"] = "---\nname: security-reviewer\ndescription: Review security.\npaths: [\"*.txt\"]\n---\n\nReview.\n"
	reviewFiles = files
	t.Cleanup(func() { reviewFiles = was })
}

// reviewSending is a run whose session 2 is a review join with the roles code-reviewer
// and security-reviewer, both expected, whose session runs agent: it starts no reviewer
// and leaves no report. send sends one POST through the check that the run set, as the
// gateway does, and returns the refusal and the error of the check. The full suite
// passes, so qory sends no verdict for it. stack is the workflows table of the
// run, "" for the default one, in which every workflow judges.
func reviewSending(t *testing.T, stack string, agent func(p *pushRepo, send func(path string, body []byte) (*session.RunAPIRefusal, error))) (*ledger, pushed, *pushRepo) {
	t.Helper()
	withSecurityReviewer(t)
	l := &ledger{}
	var mu sync.Mutex
	var check runAPICheck
	cfg := reviewCfg{green: true, stack: stack, findings: l.get, postFindings: l.post,
		onSetCheck: func(c runAPICheck) error {
			mu.Lock()
			defer mu.Unlock()
			check = c
			return nil
		},
		review: func(p *pushRepo, seen *reviewSeen) {
			mu.Lock()
			c := check
			mu.Unlock()
			if c == nil {
				t.Error("the run set no check of the run API")
				return
			}
			agent(p, func(path string, body []byte) (*session.RunAPIRefusal, error) {
				return c(context.Background(), session.RunAPIRequest{Path: path, Body: body})
			})
		}}
	r, _, p := reviewRunWith(t, cfg, answerFor(2, "review-changes"))
	return l, r, p
}

// TestAReviewJoinReturns422ForAPassedWithNoReportAndEndsTheRun is a
// review session that starts no reviewer, leaves no report and records passed by a POST
// of /verdict or a push of the type verdict, in a run where every workflow judges and in
// one whose workflow review-changes sets judges false: the check returns 422 with the
// first line of its rule, qory stores no passed, raises no finding, sends no verdict and
// closes the run harness_invalid with a line for each expected role.
func TestAReviewJoinReturns422ForAPassedWithNoReportAndEndsTheRun(t *testing.T) {
	const (
		reviewFix = "Record changes-requested, escalate or no verdict: qory sends passed after the round."
		judgeFix  = "Record escalate or no verdict: a later workflow of the stage judges this work."
	)
	for _, c := range []struct {
		name, path, stack, fix string
		body                   func(t *testing.T) []byte
	}{
		{"a POST of the verdict", "/verdict", "", reviewFix, func(*testing.T) []byte { return []byte(passedBody) }},
		{"a push of the type verdict", "/artifacts", "", reviewFix, func(t *testing.T) []byte { return verdictPush(t, "verdict", passedBody) }},
		{"a POST of the verdict, judges false", "/verdict", loopWorkflows("") + doesNotJudge, judgeFix, func(*testing.T) []byte { return []byte(passedBody) }},
		{"a push of the type verdict, judges false", "/artifacts", loopWorkflows("") + doesNotJudge, judgeFix, func(t *testing.T) []byte { return verdictPush(t, "verdict", passedBody) }},
	} {
		t.Run(c.name, func(t *testing.T) {
			var refusal *session.RunAPIRefusal
			var err error
			l, r, p := reviewSending(t, c.stack, func(p *pushRepo, send func(string, []byte) (*session.RunAPIRefusal, error)) {
				refusal, err = send(c.path, c.body(t))
			})
			r.wantsClose(t, event.StateFailed, 1)
			r.wantsReason(t, string(contracts.EndCodeHarnessInvalid))
			wants(t, r.out, "module: Reviewer code-reviewer wrote no report.", "module: Reviewer security-reviewer wrote no report.")
			if err != nil || refusal == nil {
				t.Fatalf("the check returned the refusal %+v and the error %v, want a refusal", refusal, err)
			}
			first, _, _ := strings.Cut(refusal.Message, "\n")
			if refusal.Status != http.StatusUnprocessableEntity || refusal.Code != "push_check_failed" || first != c.fix {
				t.Errorf("the refusal is %d %s %q, want 422 push_check_failed %q", refusal.Status, refusal.Code, first, c.fix)
			}
			if !strings.Contains(refusal.Message, `The session sent the verdict "passed".`) {
				t.Errorf("the refusal text is %q, want the cause that the session sent passed", refusal.Message)
			}
			if got := kindsOf(l.events()); len(got) != 0 {
				t.Errorf("the events are %v, want none", got)
			}
			if len(p.api.verdicts) != 0 {
				t.Errorf("the verdicts that Qory Apiary got are %v, want none", p.api.verdicts)
			}
		})
	}
}

// TestAReviewJoinThatRecordsChangesRequestedWithNoReportGetsNoFindingsAndNoVerdict is the
// control of the cases above: a review session that starts no reviewer on purpose and
// records changes-requested gets no 422, and qory posts no finding and sends no verdict.
func TestAReviewJoinThatRecordsChangesRequestedWithNoReportGetsNoFindingsAndNoVerdict(t *testing.T) {
	var refusal *session.RunAPIRefusal
	var err error
	l, r, p := reviewSending(t, "", func(p *pushRepo, send func(string, []byte) (*session.RunAPIRefusal, error)) {
		const body = `{"verdict":"changes-requested"}`
		refusal, err = send("/verdict", []byte(body))
		// Qory Apiary stores the verdict that the check let through.
		p.api.addVersion("verdict", "verdict.json", []byte(body))
	})
	r.wantsClose(t, event.StateSucceeded, 0)
	if err != nil || refusal != nil {
		t.Errorf("the check returned the refusal %+v and the error %v, want neither", refusal, err)
	}
	if got := kindsOf(l.events()); len(got) != 0 {
		t.Errorf("the events are %v, want none", got)
	}
	if len(p.api.verdicts) != 0 {
		t.Errorf("the verdicts that Qory Apiary got are %v, want none", p.api.verdicts)
	}
}

// TestAReviewJoinChecksPassedAgainstTheHeadItReviews is a review session that records
// passed: the check of the run stores it when the newest verdict of the session's workflow
// is passed, in the stage st_a, the work item's, on the commit that the session reviews,
// also when another workflow's changes-requested came later. It refuses it, as without
// that verdict, on another commit, with no verdict of the workflow, or after the
// workflow's changes-requested.
func TestAReviewJoinChecksPassedAgainstTheHeadItReviews(t *testing.T) {
	type sent struct {
		refusal *session.RunAPIRefusal
		err     error
	}
	got := map[string]sent{}
	var head string
	_, r, _ := reviewSending(t, "", func(p *pushRepo, send func(string, []byte) (*session.RunAPIRefusal, error)) {
		head = p.branchHead(t)
		given := func(verdict, draft, workflow string) string {
			return fmt.Sprintf(`{"verdict":%q,"version":{"id":"vd_1","number":1},"draft_version":%q,"workflow":%q,"stage":"st_a"}`, verdict, draft, workflow)
		}
		demo := given("changes-requested", head, "record-demos")
		for _, c := range []struct{ name, newest, list string }{
			{"the same head", "passed", "[" + given("passed", head, "review-changes") + "]"},
			{"a later verdict of another workflow", "changes-requested", "[" + demo + "," + given("passed", head, "review-changes") + "]"},
			{"another head", "passed", "[" + given("passed", strings.Repeat("0", 40), "review-changes") + "]"},
			{"another workflow", "passed", "[" + given("passed", head, "build") + "]"},
			{"a later changes-requested", "changes-requested", "[" + given("changes-requested", head, "review-changes") + "]"},
		} {
			p.api.mu.Lock()
			p.api.verdict, p.api.verdictList = c.newest, c.list
			p.api.mu.Unlock()
			refusal, err := send("/verdict", []byte(passedBody))
			got[c.name] = sent{refusal, err}
		}
		p.api.mu.Lock()
		p.api.verdict, p.api.verdictList = "", ""
		p.api.mu.Unlock()
	})
	r.wantsReason(t, string(contracts.EndCodeHarnessInvalid))
	if len(head) != 40 {
		t.Fatalf("the branch head is %q, want a commit", head)
	}
	for _, name := range []string{"the same head", "a later verdict of another workflow"} {
		if s := got[name]; s.err != nil || s.refusal != nil {
			t.Errorf("%s: the check returned the refusal %+v and the error %v, want neither", name, s.refusal, s.err)
		}
	}
	for _, name := range []string{"another head", "another workflow", "a later changes-requested"} {
		s := got[name]
		if s.err != nil || s.refusal == nil || s.refusal.Status != http.StatusUnprocessableEntity ||
			!strings.HasPrefix(s.refusal.Message, "Record changes-requested, escalate or no verdict: qory sends passed after the round.") {
			t.Errorf("%s: the check returned the refusal %+v and the error %v, want today's refusal", name, s.refusal, s.err)
		}
	}
}
