package cmd

import (
	"context"
	"testing"

	"github.com/qoryai/forager/session"
)

// storingRequests are a POST of each path of the run API that stores something: a push of
// build-plan, a withdrawal, a verdict, and the pushed commits.
var storingRequests = map[string]session.RunAPIRequest{
	"push":           {Path: "/artifacts", Body: []byte(`{"type":"build-plan","name":"main","files":[{"filename":"a.md","content_base64":"YQ=="}]}`)},
	"withdrawal":     {Path: "/artifacts", Body: []byte(`{"type":"build-plan","name":"main","withdraw":true}`)},
	"verdict":        {Path: "/verdict", Body: []byte(`{"verdict":"passed"}`)},
	"pushed-commits": {Path: "/pushed-commits", Body: []byte(`{}`)},
}

// TestADispatchedRunStoresNothingBeforeSession1sInputs checks the rule of a run with a run
// code or a run key: before setInputs every POST is refused with the line of
// [pushcheck.BeforeInputs]; after it, and after a later session's setTypes, setLocks and
// setWithheld, each passes as before, with no other rule set.
func TestADispatchedRunStoresNothingBeforeSession1sInputs(t *testing.T) {
	const line = "Run this from the session, not from a setup command or a hook at its start.\n" +
		"  qory checks what a run stores once the session's inputs.json exists, and it does not yet."
	p := &runPushChecks{dispatched: true}
	for name, req := range storingRequests {
		r, err := p.runAPICheck(context.Background(), req)
		if err != nil || r == nil || r.Message != line || r.Code != "push_check_failed" {
			t.Errorf("before the inputs, the %s got %+v, %v", name, r, err)
		}
	}
	p.setInputs("/in/inputs.json", []byte(`{"qory":{}}`))
	for _, when := range []string{"after session 1's inputs", "between sessions"} {
		for name, req := range storingRequests {
			if r, err := p.runAPICheck(context.Background(), req); r != nil || err != nil {
				t.Errorf("%s, the %s got %+v, %v", when, name, r, err)
			}
		}
		p.setTypes(nil)
		p.setLocks(nil, nil, "")
		p.setWithheld(nil, "hello", nil, false)
	}
}

// TestAPersonsRunHasNoRuleBeforeItsInputs checks that a run with no run code and no run
// key, which never gets inputs for its checks, passes every POST as before.
func TestAPersonsRunHasNoRuleBeforeItsInputs(t *testing.T) {
	p := &runPushChecks{}
	for name, req := range storingRequests {
		if r, err := p.runAPICheck(context.Background(), req); r != nil || err != nil {
			t.Errorf("the %s got %+v, %v", name, r, err)
		}
	}
}
