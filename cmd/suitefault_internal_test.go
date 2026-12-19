package cmd

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/qoryai/forager/event"
	"github.com/qoryai/forager/session"
	"github.com/qoryai/qory/internal/config"
	"github.com/qoryai/qory/internal/suite"
)

// launchFaultRun opens the suite of a walled write run with fullSuite true, whose checkout's
// commands set the test command test, in a folder that has a .git folder unless noGit, and
// returns the run.
func launchFaultRun(t *testing.T, h helperRun, test string, noGit bool) {
	t.Helper()
	dir := workspaceRepo(t)
	if noGit {
		if err := os.RemoveAll(filepath.Join(dir, ".git")); err != nil {
			t.Fatal(err)
		}
	}
	spec := &runSpec{}
	spec.Dir = dir
	r := openSuites(context.Background(), suiteSetup{
		commands: config.Commands{Test: test},
		run:      apiRun{api: h.api, dir: h.runDir}, spec: spec, runID: "r1", walled: true, fullSuite: true,
		said: func(string) {},
	})
	if r == nil || r.fault == nil || len(spec.After) != 0 {
		t.Fatalf("suite %v, After %q, want a fault and no After", r != nil, spec.After)
	}
	r.said = func(string) {}
	*h.suiteRun = *r
}

// TestACauseOutsideTheAgentsReachIsAFault: a session folder with no .git folder, a start
// commit that cannot be read and an after step that qory cannot make post nothing and end the
// run as a fault of the harness with the point's line.
func TestACauseOutsideTheAgentsReachIsAFault(t *testing.T) {
	h := newHelper(t)
	launchFaultRun(t, h, "make test", true)
	got, err := h.after(nil, succeeded)
	wantsSuiteFault(t, h, got, err, textFaultNoGit)
	for name, c := range map[string]struct {
		err  error
		text string
	}{
		"a bad start commit": {suite.ErrBadStart, textFaultBadStart},
		"a bad folder":       {suite.ErrBadFolder, textPointNoStartNone},
	} {
		t.Run(name, func(t *testing.T) {
			h := newHelper(t)
			h.fault = faultOf(c.err)
			got, err := h.after(nil, succeeded)
			wantsSuiteFault(t, h, got, err, shownLine(c.text))
		})
	}
}

// TestASessionThatDidNotSucceedPostsNothingForALaunchCause: nothing is posted, and the run keeps
// the session's outcome.
func TestASessionThatDidNotSucceedPostsNothingForALaunchCause(t *testing.T) {
	h := newHelper(t)
	launchFaultRun(t, h, "make test", true)
	failed := session.Outcome{State: event.StateFailed, ExitCode: 3}
	if got, err := h.after(nil, failed); err != nil || got != failed || len(h.api.verdicts()) != 0 {
		t.Errorf("outcome %+v, error %v, posted %q", got, err, h.api.verdicts())
	}
}

// TestACauseUnderAnyVerdictIsAFault: under each verdict of the agent, a cause outside its
// reach posts nothing and ends the run as a fault of the harness.
func TestACauseUnderAnyVerdictIsAFault(t *testing.T) {
	for name, agent := range map[string]string{
		"passed":            `{"verdict":"passed"}`,
		"changes-requested": `{"verdict":"changes-requested","points":[{"text":"Point 1.","action":"run_again"}],"track":{"id":"small","reason":"One file."}}`,
		"escalate":          `{"verdict":"escalate","points":[{"text":"Pick one.","action":"answer","question":"q1"}]}`,
		"an unknown kind":   `{"verdict":"approve-spend","points":[{"text":"Point 1.","action":"run_again"}]}`,
	} {
		t.Run(name, func(t *testing.T) {
			h := newHelper(t)
			h.api.add(fakeVersion{artifact: "verdict", name: "main", number: 1, runID: "r1", file: "verdict.json", content: agent})
			h.fault = noGitFault()
			got, err := h.after(nil, succeeded)
			wantsSuiteFault(t, h, got, err, textFaultNoGit)
		})
	}
}

// TestASessionWhoseAfterStepDidNotRunIsAFault: the session succeeded and Result.After is
// nil: qory posts nothing and ends the run as a fault of the harness with "The full suite did
// not run: ...".
func TestASessionWhoseAfterStepDidNotRunIsAFault(t *testing.T) {
	h := newHelper(t)
	got, err := h.after(nil, succeeded)
	wantsSuiteFault(t, h, got, err, textPointNoAfter)
}

// TestTheCapBeforeTheCommandIsNotStartedAndTheCapAfterItIsRed: a step cut at the cap with no `ran` status
// file never reached the command: qory posts changes-requested with "The full suite did not start: ...",
// and nothing over a changes-requested of the agent, as for a red suite. A step cut at the cap after
// the command started posts changes-requested with "did not finish".
func TestTheCapBeforeTheCommandIsNotStartedAndTheCapAfterItIsRed(t *testing.T) {
	cut := session.AfterResult{Step: 2, State: event.StateCancelled, Reason: event.ReasonTimeout, ExitCode: 143}
	const notStarted = `{"text":"The full suite did not start: the after step used its 7 minutes before the command.","action":"run_again"}`
	const red = `{"text":"The full suite did not finish: the after step reached its limit of 7 minutes.","action":"run_again"}`
	for _, c := range []struct {
		name, agent, want string
		ran               bool
	}{
		{"before the command", "", `{"verdict":"changes-requested","points":[` + notStarted + `]}`, false},
		{"before the command, over a changes-requested", `{"verdict":"changes-requested","points":[{"text":"x","action":"run_again"}]}`, "", false},
		{"after the command started", "", `{"verdict":"changes-requested","points":[` + red + `]}`, true},
		{"after the command started, over a changes-requested", `{"verdict":"changes-requested","points":[{"text":"x","action":"run_again"}]}`, "", true},
	} {
		t.Run(c.name, func(t *testing.T) {
			h := newHelper(t)
			if c.agent != "" {
				h.api.add(fakeVersion{artifact: "verdict", name: "main", number: 1, runID: "r1", file: "verdict.json", content: c.agent})
			}
			if c.ran {
				h.state(t, "ran "+suiteSHA)
			}
			writeEvents(t, h.runDir, afterStarted(3, 2), afterExited(4, 2))
			end := cut
			if got, err := h.after(&end, succeeded); err != nil || got != succeeded {
				t.Errorf("outcome %+v, error %v", got, err)
			}
			posted := h.api.verdicts()
			switch {
			case c.want == "" && len(posted) != 0:
				t.Errorf("posted %q, want nothing", posted)
			case c.want != "" && (len(posted) != 1 || posted[0] != c.want):
				t.Errorf("posted %q, want %s", posted, c.want)
			}
		})
	}
}

// TestTheCapBeforeTheCommandLeavesAnEscalate: over the agent's escalate, a step cut at the cap
// before the command posts nothing, as a red suite does, and the run keeps its outcome.
func TestTheCapBeforeTheCommandLeavesAnEscalate(t *testing.T) {
	h := newHelper(t)
	h.api.add(fakeVersion{artifact: "verdict", name: "main", number: 1, runID: "r1", file: "verdict.json",
		content: `{"verdict":"escalate","points":[{"text":"Pick one.","action":"answer","question":"q1"}]}`})
	writeEvents(t, h.runDir, afterStarted(3, 2), afterExited(4, 2))
	cut := session.AfterResult{Step: 2, State: event.StateCancelled, Reason: event.ReasonTimeout, ExitCode: 143}
	if got, err := h.after(&cut, succeeded); err != nil || got != succeeded {
		t.Errorf("outcome %+v, error %v", got, err)
	}
	if posted := h.api.verdicts(); len(posted) != 0 {
		t.Errorf("posted %q, want nothing", posted)
	}
}

// TestTwoCausesBeforeTheCommandAreRed: a status that the suite's command wrote and the cap
// before the command are causes that the agent can fix; another suite that did not start is
// not.
func TestTwoCausesBeforeTheCommandAreRed(t *testing.T) {
	notStarted := suite.Outcome{State: suite.Failed}
	if !unfixable(notStarted, false) || unfixable(notStarted, true) || unfixable(suite.Outcome{State: suite.Timeout}, false) {
		t.Error("want only a suite that did not start, with no status of its command and before the cap, unfixable")
	}
}

// TestAnUnreadableStatusFileUnderTheCapIsNotStarted: a status file that qory cannot read, here a
// folder in its place, is no `ran` record, so a step cut at the cap fails closed as a suite that
// did not start, as a red suite.
func TestAnUnreadableStatusFileUnderTheCapIsNotStarted(t *testing.T) {
	h := newHelper(t)
	if err := os.MkdirAll(filepath.Join(h.workspace, ".git/qory-suite/status"), 0o755); err != nil {
		t.Fatal(err)
	}
	cut := session.AfterResult{Step: 2, State: event.StateCancelled, Reason: event.ReasonTimeout, ExitCode: 143}
	if got, err := h.after(&cut, succeeded); err != nil || got != succeeded {
		t.Fatalf("outcome %+v, error %v", got, err)
	}
	want := `{"verdict":"changes-requested","points":[{"text":"The full suite did not start: the after step used its 7 minutes before the command.","action":"run_again"}]}`
	if posted := h.api.verdicts(); len(posted) != 1 || posted[0] != want {
		t.Errorf("posted %q, want %s", posted, want)
	}
}
