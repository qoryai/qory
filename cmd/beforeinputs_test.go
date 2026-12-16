package cmd_test

import (
	"context"
	"encoding/base64"
	"fmt"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/qoryai/forager/event"
	"github.com/qoryai/forager/session"

	"github.com/qoryai/qory/cmd"
	"github.com/qoryai/qory/internal/compose"
	"github.com/qoryai/qory/internal/hookrun"
)

// beforeInputsLine is the refusal of a POST from behind the wall before qory hands
// session 1's inputs to the checks.
const beforeInputsLine = "Run this from the session, not from a setup command or a hook at its start.\n" +
	"  qory checks what a run stores once the session's inputs.json exists, and it does not yet."

// storingPosts sends a push of build-plan and a verdict through check, and returns their
// refusals, nil for a POST that passes; an error of the check fails the test.
func storingPosts(t *testing.T, check runAPICheck) (push, verdict *session.RunAPIRefusal) {
	t.Helper()
	if check == nil {
		t.Error("the run set no check")
		return nil, nil
	}
	plan := []byte(`{"type":"build-plan","name":"main","files":[{"filename":"build-plan.md","content_base64":"IyBQbGFuCg=="}]}`)
	push, err := check(context.Background(), session.RunAPIRequest{Path: "/artifacts", Body: plan})
	if err != nil {
		t.Errorf("the push: %v", err)
	}
	verdict, err = check(context.Background(), session.RunAPIRequest{Path: "/verdict", Body: []byte(`{"verdict":"passed"}`)})
	if err != nil {
		t.Errorf("the verdict: %v", err)
	}
	return push, verdict
}

// TestSession1sSetupAndStartHooksStoreNothingBeforeTheInputs is a write run from a run code
// with a hook at the start of hello: a push of build-plan and a verdict from the hook's
// container, and from a setup command, are refused with the line that starts with the fix,
// before qory hands session 1's inputs to the checks; in the session, the same POSTs pass.
func TestSession1sSetupAndStartHooksStoreNothingBeforeTheInputs(t *testing.T) {
	var mu sync.Mutex
	var check runAPICheck
	try := func() (*session.RunAPIRefusal, *session.RunAPIRefusal) {
		mu.Lock()
		c := check
		mu.Unlock()
		return storingPosts(t, c)
	}
	var hookPush, hookVerdict, setupPush, setupVerdict, sessionPush, sessionVerdict *session.RunAPIRefusal
	p := hookRepo(t, func(string) int { hookPush, hookVerdict = try(); return 0 })
	start := pushHook
	start.At, start.PointAt = "before-hello", hookrun.PointStart
	t.Cleanup(cmd.SetReadHooks(func(string) ([]compose.Hook, error) { return []compose.Hook{start}, nil }))
	p.onSetCheck = func(c runAPICheck) error {
		mu.Lock()
		check = c
		mu.Unlock()
		return nil
	}
	p.onSetup = func(session.SetupSpec) { setupPush, setupVerdict = try() }
	r := p.run(t, func(string) { sessionPush, sessionVerdict = try() }, nil)
	r.wantsClose(t, event.StateSucceeded, 0)
	for _, c := range []struct {
		name    string
		refusal *session.RunAPIRefusal
	}{
		{"the start hook's push", hookPush}, {"the start hook's verdict", hookVerdict},
		{"the setup command's push", setupPush}, {"the setup command's verdict", setupVerdict},
	} {
		if c.refusal == nil {
			t.Errorf("%s passed", c.name)
			continue
		}
		if c.refusal.Status != http.StatusUnprocessableEntity || c.refusal.Code != "push_check_failed" || c.refusal.Message != beforeInputsLine {
			t.Errorf("%s: %d %s %q", c.name, c.refusal.Status, c.refusal.Code, c.refusal.Message)
		}
	}
	if sessionPush != nil || sessionVerdict != nil {
		t.Errorf("in the session the push got %+v and the verdict %+v, want both to pass", sessionPush, sessionVerdict)
	}
}

// TestTheStepsBeforeTheSessionNeedNoPostBeforeTheInputs is a write run from a run code whose
// workflow declares before_session, with one step. The run sets the run API check before the
// setup and the step. Until the join, qory stores nothing through the run API: it reads the
// step manifest with GETs, and the step's results stay in a folder that the session mounts.
// A step container reaches no run API, since Forager answers its requests with 403; a POST
// that reached the check during the step would get the refusal that starts with its fix. The
// run ends succeeded, and in the session the push and the verdict pass.
func TestTheStepsBeforeTheSessionNeedNoPostBeforeTheInputs(t *testing.T) {
	s := newStepsRepo(t, nil, lockOf{stepsLock(3, "check"), "write-checks"})
	s.step = func(dir string) { writeFile(t, filepath.Join(dir, "out", "check.json"), `{"passed":true}`) }
	var mu sync.Mutex
	var check runAPICheck
	try := func() (*session.RunAPIRefusal, *session.RunAPIRefusal) {
		mu.Lock()
		c := check
		mu.Unlock()
		return storingPosts(t, c)
	}
	s.onSetCheck = func(c runAPICheck) error {
		mu.Lock()
		check = c
		mu.Unlock()
		return nil
	}
	// stored is each request to the run API, other than a GET, that reaches the route other;
	// posts and recorded count the POSTs of artifacts and of pushed commits.
	var stored []string
	other := s.api.other
	s.api.other = func(w http.ResponseWriter, r *http.Request) bool {
		if r.Method != http.MethodGet {
			stored = append(stored, r.Method+" "+r.URL.Path)
		}
		return other != nil && other(w, r)
	}
	storedNow := func() []string {
		s.api.mu.Lock()
		defer s.api.mu.Unlock()
		return append(slices.Clone(stored), fmt.Sprintf("%d artifacts, %d pushed commits", s.api.posts, len(s.api.recorded)))
	}
	const none = "0 artifacts, 0 pushed commits"
	var atStep, atJoin []string
	var stepPush, stepVerdict, sessionPush, sessionVerdict *session.RunAPIRefusal
	step := s.runStep
	s.runStep = func(ctx context.Context, spec session.StepSpec) (*session.StepResult, error) {
		atStep = storedNow()
		stepPush, stepVerdict = try()
		return step(ctx, spec)
	}
	r := s.run(t, func(string) {
		atJoin = storedNow()
		sessionPush, sessionVerdict = try()
	}, nil)
	r.wantsClose(t, event.StateSucceeded, 0)
	if set, ran := slices.Index(r.calls, "set run API check"), slices.Index(r.calls, "run step first/check"); set < 0 || ran < 0 || set > ran {
		t.Errorf("calls %q, want the check set before the step", r.calls)
	}
	if !slices.Equal(atStep, []string{none}) || !slices.Equal(atJoin, []string{none}) {
		t.Errorf("before the step the run API stored %q, and before the session %q; want nothing", atStep, atJoin)
	}
	for _, c := range []struct {
		name    string
		refusal *session.RunAPIRefusal
	}{{"a push during the step", stepPush}, {"a verdict during the step", stepVerdict}} {
		if c.refusal == nil || c.refusal.Status != http.StatusUnprocessableEntity || c.refusal.Message != beforeInputsLine {
			t.Errorf("%s got %+v, want the refusal %q", c.name, c.refusal, beforeInputsLine)
		}
	}
	if sessionPush != nil || sessionVerdict != nil {
		t.Errorf("in the session the push got %+v and the verdict %+v, want both to pass", sessionPush, sessionVerdict)
	}
	if v := s.session; v == nil || v.result != `{"passed":true}` {
		t.Errorf("the session saw %+v, want the step's result", v)
	}
}

// TestTheRunRefusesAMetAboveAFailedStep is a run whose one locked check, ac-1-1, exits 1:
// in the session, a push of a verification that has ac-1 as met gets the refusal of the
// step results.
func TestTheRunRefusesAMetAboveAFailedStep(t *testing.T) {
	s := newStepsRepo(t, nil, lockOf{stepsLock(3, "ac-1-1"), "write-checks"})
	var mu sync.Mutex
	var check runAPICheck
	s.onSetCheck = func(c runAPICheck) error {
		mu.Lock()
		check = c
		mu.Unlock()
		return nil
	}
	step := s.runStep
	s.runStep = func(ctx context.Context, spec session.StepSpec) (*session.StepResult, error) {
		res, err := step(ctx, spec)
		if res != nil {
			res.ExitCode = 1
		}
		return res, err
	}
	const met = `{"target_version":"c0ffee","criteria_version":3,"matrix":[{"criterion":"ac-1","state":"met","evidence":"e"}],` +
		`"not_verified":[],"failed_scenarios":[],"model_families":["x"]}`
	body := []byte(`{"type":"verification","name":"main","files":[{"filename":"verification.json","content_base64":"` +
		base64.StdEncoding.EncodeToString([]byte(met)) + `"}]}`)
	var refusal *session.RunAPIRefusal
	s.run(t, func(string) {
		mu.Lock()
		c := check
		mu.Unlock()
		var err error
		if refusal, err = c(context.Background(), session.RunAPIRequest{Path: "/artifacts", Body: body}); err != nil {
			t.Errorf("the push: %v", err)
		}
	}, nil)
	if refusal == nil || refusal.Status != http.StatusUnprocessableEntity || !strings.HasPrefix(refusal.Message, "Change the state of ac-1") {
		t.Errorf("the push of a met ac-1 got %+v, want the refusal of the step results", refusal)
	}
}
