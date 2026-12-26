package cmd

import (
	"context"
	"net/http"
	"testing"

	"github.com/qoryai/forager/session"

	"github.com/qoryai/qory/internal/pushcheck"
	"github.com/qoryai/qory/internal/stack"
)

// lockedStack is a table of workflows in the shape of a software stack: the Verify
// workflow runs steps before its session from the lock that the check writer pushes, and
// the check writer itself has no before_session.
func lockedStack() map[string]stack.Workflow {
	return map[string]stack.Workflow{
		"plan-the-build":          {Access: stack.AccessWrite, Plan: "build-plan"},
		"write-acceptance-checks": {Access: stack.AccessWrite, Plan: "build-plan"},
		"implement-changes":       {Access: stack.AccessWrite, Plan: "build-plan"},
		"verify-a-ticket": {Access: stack.AccessWriteNoPush, ReviewGroup: "verify-reviewers", BeforeSession: &stack.BeforeSession{
			Artifact: "acceptance-lock", Member: "step_manifest", PushedBy: "write-acceptance-checks",
			PinnedBy: stack.PinnedBy{Artifact: "acceptance-criteria", Member: "criteria.version"},
		}},
	}
}

// pushOf is the body of a push of typ with one file, or a withdrawal with none.
func pushOf(typ string, withdraw bool) []byte {
	if withdraw {
		return []byte(`{"type":"` + typ + `","name":"main","withdraw":true}`)
	}
	return []byte(`{"type":"` + typ + `","name":"main","files":[{"filename":"a.json","content_base64":"e30="}]}`)
}

// TestOnlyThePushedByWorkflowPushesTheTypeOfABeforeSession checks the rule of
// before_session in the check of each POST: a push of the lock from a session of another
// workflow, or of a run with no workflow, is refused with its line, a withdrawal too; the
// check writer's push passes, and so does a push of a type that no before_session names.
func TestOnlyThePushedByWorkflowPushesTheTypeOfABeforeSession(t *testing.T) {
	const fix = "Leave acceptance-lock to a session of write-acceptance-checks."
	for _, c := range []struct {
		name, workflow, typ string
		withdraw            bool
		cause               string
	}{
		{"the implementing session's lock", "implement-changes", "acceptance-lock", false,
			"  This session runs implement-changes, and no other workflow pushes acceptance-lock."},
		{"the implementing session's withdrawal of the lock", "implement-changes", "acceptance-lock", true,
			"  This session runs implement-changes, and no other workflow pushes acceptance-lock."},
		{"the Verify session's lock", "verify-a-ticket", "acceptance-lock", false,
			"  This session runs verify-a-ticket, and no other workflow pushes acceptance-lock."},
		{"a lock of a run with no workflow", "", "acceptance-lock", false,
			"  This run has no workflow, and no other workflow pushes acceptance-lock."},
		{"the check writer's lock", "write-acceptance-checks", "acceptance-lock", false, ""},
		{"the implementing session's build report", "implement-changes", "build-report", false, ""},
		{"the plan writer's build plan", "plan-the-build", "build-plan", false, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			p := &runPushChecks{}
			p.setWithheld(lockedStack(), c.workflow, nil, false)
			r, err := p.runAPICheck(context.Background(), session.RunAPIRequest{Path: "/artifacts", Body: pushOf(c.typ, c.withdraw)})
			if err != nil {
				t.Fatal(err)
			}
			if c.cause == "" {
				if r != nil {
					t.Fatalf("the push was refused: %+v", r)
				}
				return
			}
			if r == nil {
				t.Fatal("the push passed")
			}
			if r.Status != http.StatusUnprocessableEntity || r.Code != "push_check_failed" {
				t.Errorf("the refusal is %d %s", r.Status, r.Code)
			}
			if want := fix + "\n" + c.cause; r.Message != want {
				t.Errorf("the refusal text is %q, want %q", r.Message, want)
			}
		})
	}
}

// TestTheRuleOfBeforeSessionReadsNoPushItCannotRead checks that a push of the lock that
// the check cannot read in one way is refused, and that a GET path and a verdict pass.
func TestTheRuleOfBeforeSessionReadsNoPushItCannotRead(t *testing.T) {
	p := &runPushChecks{}
	p.setWithheld(lockedStack(), "implement-changes", nil, false)
	twice := []byte(`{"type":"note","type":"acceptance-lock","files":[{"filename":"a.json","content_base64":"e30="}]}`)
	if r, _ := p.runAPICheck(context.Background(), session.RunAPIRequest{Path: "/artifacts", Body: twice}); r == nil {
		t.Error("a push with its type twice passed")
	}
	for _, req := range []session.RunAPIRequest{
		{Path: "/verdict", Body: []byte(`{"verdict":"passed"}`)},
		{Path: "/pushed-commits", Body: []byte(`{}`)},
	} {
		if r, err := p.runAPICheck(context.Background(), req); r != nil || err != nil {
			t.Errorf("the POST of %s got %+v, %v", req.Path, r, err)
		}
	}
}

// TestThePushStepKeepsTheRuleOfBeforeSession checks that the push step's version of the
// lock, from a session of another workflow, fails with the same line, with no checker.
func TestThePushStepKeepsTheRuleOfBeforeSession(t *testing.T) {
	p := &runPushChecks{}
	p.setWithheld(lockedStack(), "implement-changes", nil, false)
	f, err := p.check(context.Background(), "acceptance-lock", []pushcheck.File{{Name: "a.json", Content: []byte("{}")}})
	if err != nil || f == nil {
		t.Fatalf("got %+v, %v, want a failure", f, err)
	}
	if want := "Leave acceptance-lock to a session of write-acceptance-checks.\n  This session runs implement-changes, and no other workflow pushes acceptance-lock."; f.Step != want {
		t.Errorf("the step's line is %q, want %q", f.Step, want)
	}
	p.setWithheld(lockedStack(), "write-acceptance-checks", nil, false)
	if f, err := p.check(context.Background(), "acceptance-lock", nil); f != nil || err != nil {
		t.Errorf("the check writer's version got %+v, %v", f, err)
	}
}

// TestATypeThatSeveralEntriesNameHasEachPushedBy checks that each pushed_by of a type that
// two before_session name may push it, and the refusal names both, sorted.
func TestATypeThatSeveralEntriesNameHasEachPushedBy(t *testing.T) {
	workflows := lockedStack()
	workflows["capture-demos"] = stack.Workflow{BeforeSession: &stack.BeforeSession{Artifact: "acceptance-lock", PushedBy: "plan-the-build"}}
	for _, w := range []string{"plan-the-build", "write-acceptance-checks"} {
		if got := withheldTypes(workflows, w); len(got) != 0 {
			t.Errorf("%s may not push %+v", w, got)
		}
	}
	got := withheldTypes(workflows, "implement-changes")
	if len(got) != 1 || got[0].Fix != "Leave acceptance-lock to a session of plan-the-build or write-acceptance-checks" {
		t.Errorf("got %+v", got)
	}
}

// TestAStackWithNoBeforeSessionWithholdsNothing checks that a stack with no before_session
// withholds no type, so its run does not turn the check on for the rule, and that one
// with a before_session does.
func TestAStackWithNoBeforeSessionWithholdsNothing(t *testing.T) {
	plain := map[string]stack.Workflow{"implement-changes": {Access: stack.AccessWrite, Plan: "build-plan"}}
	if withholdsAny(plain) || len(withheldTypes(plain, "implement-changes")) != 0 || len(withheldTypes(plain, "")) != 0 {
		t.Error("a stack with no before_session withholds a type")
	}
	if !withholdsAny(lockedStack()) {
		t.Error("a stack with a before_session withholds nothing")
	}
}
