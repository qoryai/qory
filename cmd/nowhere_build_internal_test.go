package cmd

import (
	"context"
	"errors"
	"io"
	"net/url"
	"strings"
	"testing"

	"github.com/qoryai/forager/accesskey"
	"github.com/qoryai/forager/event"
	"github.com/qoryai/forager/session"
	"github.com/qoryai/forager/session/runtimes"
	"github.com/qoryai/forager/wall"
)

// stubWall and stubRuntime are a wall and a runtime the fake run calls no method of.
type (
	stubWall    struct{ wall.Wall }
	stubRuntime struct{ runtimes.Runtime }
)

// TestTheFakeRunKeepsForagersBuildRules is the fake run of the cmd tests against
// Forager's rules of a build join, as Forager has them: it refuses a build join with a
// runtime, a setup or after-steps, or in a run with no wall, Deny "*" on any session, the
// setup's environment between the build join and the switch, a switch to a reference not
// pinned by its digest, and, after a build join with no answer, the calls that wait for the
// image. It
// takes SetRunAPICheck after the build join and the switch, and refuses it after a
// session's join.
func TestTheFakeRunKeepsForagersBuildRules(t *testing.T) {
	const pinned = "registry.example.com/targets/x@sha256:4444444444444444444444444444444444444444444444444444444444444444"
	built := func(context.Context, session.SessionSpec) (*session.Result, error) {
		return &session.Result{State: event.StateSucceeded}, nil
	}
	open := func(t *testing.T, n Nowhere, walled bool) openedRun {
		t.Helper()
		_, _, restore := OpenNowhereWith(n)
		t.Cleanup(restore)
		spec := session.OpenSpec{RunID: "r", RunsDir: t.TempDir()}
		if walled {
			spec.Wall = stubWall{}
		}
		run, err := openRun(context.Background(), spec)
		if err != nil {
			t.Fatal(err)
		}
		return run
	}
	refused := func(t *testing.T, what string, err error) {
		t.Helper()
		if err == nil {
			t.Errorf("%s passed", what)
		}
	}
	ctx := context.Background()
	build := session.SessionSpec{Build: true}

	run := open(t, Nowhere{BuildJoin: built}, false)
	_, err := run.Join(ctx, build)
	refused(t, "a build join with no wall", err)

	for name, spec := range map[string]session.SessionSpec{
		"a runtime":   {Build: true, Runtime: stubRuntime{}},
		"a setup":     {Build: true, Setup: []session.SetupCommand{{}}},
		"after-steps": {Build: true, After: []string{"true"}},
		"Deny *":      {Build: true, Variables: session.Variables{Deny: []string{"*"}}},
	} {
		run := open(t, Nowhere{BuildJoin: built}, true)
		_, err := run.Join(ctx, spec)
		refused(t, "a build join with "+name, err)
	}
	run = open(t, Nowhere{}, true)
	_, err = run.Join(ctx, session.SessionSpec{Variables: session.Variables{Deny: []string{"*"}}})
	refused(t, "a session with Deny *", err)

	run = open(t, Nowhere{BuildJoin: built}, true)
	if _, err := run.Join(ctx, build); err != nil {
		t.Fatal(err)
	}
	_, err = run.SetupEnv(session.SessionSpec{})
	refused(t, "the setup's environment before the switch", err)
	var refusal *accesskey.Refusal
	if _, err := run.SwitchImage(ctx, "registry.example.com/targets/x:r"); !errors.As(err, &refusal) || refusal.Code != "image_not_pinned" {
		t.Errorf("a switch by tag: %v", err)
	}
	if _, err := run.SwitchImage(ctx, pinned); err != nil {
		t.Fatal(err)
	}
	if err := run.SetRunAPICheck(nil); err != nil {
		t.Errorf("the run API check after the switch: %v", err)
	}
	if _, err := run.SetupEnv(session.SessionSpec{}); err != nil {
		t.Errorf("the setup's environment after the switch: %v", err)
	}
	if _, err := run.Join(ctx, session.SessionSpec{}); !errors.Is(err, ErrJoinedNowhere) {
		t.Fatalf("the session's join: %v", err)
	}
	refused(t, "the run API check after a session's join", run.SetRunAPICheck(nil))

	noAnswer := func(context.Context, session.SessionSpec) (*session.Result, error) {
		return nil, &url.Error{Op: "Post", URL: "http://127.0.0.1:9/runs", Err: io.EOF}
	}
	run = open(t, Nowhere{BuildJoin: noAnswer}, true)
	if _, err := run.Join(ctx, build); err == nil {
		t.Fatal("the build join with no answer passed")
	}
	_, err = run.SwitchImage(ctx, pinned)
	refused(t, "the switch after no answer", err)
	if err != nil && !strings.HasPrefix(err.Error(), "Open a new run") {
		t.Errorf("the switch after no answer: %v", err)
	}
	_, err = run.SetupEnv(session.SessionSpec{})
	refused(t, "the setup's environment after no answer", err)
	refused(t, "the image's fetch after no answer", run.FetchImage(ctx))
	if _, err := run.Close(ctx, session.Outcome{State: event.StateFailed, ExitCode: -1}); err != nil {
		t.Errorf("Close after no answer: %v", err)
	}
}
