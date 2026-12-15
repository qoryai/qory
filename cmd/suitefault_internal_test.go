package cmd

import (
	"context"
	"os"
	"path/filepath"
	"strings"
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

// TestACauseOutsideTheAgentsReachPostsEscalate: a session folder with no .git folder, a start
// commit that cannot be read and an after step that qory cannot make post escalate with the
// point.
func TestACauseOutsideTheAgentsReachPostsEscalate(t *testing.T) {
	h := newHelper(t)
	launchFaultRun(t, h, "make test", true)
	if _, err := h.after(nil, succeeded); err != nil {
		t.Fatal(err)
	}
	want := `{"verdict":"escalate","points":[{"text":"` + textFaultNoGit + `","action":"run_again"}]}`
	if posted := h.api.verdicts(); len(posted) != 1 || posted[0] != want {
		t.Errorf("no .git: posted %q, want %s", posted, want)
	}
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
			if _, err := h.after(nil, succeeded); err != nil {
				t.Fatal(err)
			}
			want := `{"verdict":"escalate","points":[{"text":"` + c.text + `","action":"run_again"}]}`
			if posted := h.api.verdicts(); len(posted) != 1 || posted[0] != want {
				t.Errorf("posted %q, want %s", posted, want)
			}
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

// TestACauseOverAChangesRequestedOfTheAgent: a cause posts escalate with the agent's points,
// the point and the agent's track; 20 points post nothing.
func TestACauseOverAChangesRequestedOfTheAgent(t *testing.T) {
	const track = `,"track":{"id":"small","reason":"One file."}`
	point := func(i int) string { return `{"text":"Point ` + string(rune('0'+i)) + `.","action":"run_again"}` }
	agent := `{"verdict":"changes-requested","points":[` + point(1) + `]` + track + `}`
	twenty := make([]string, 20)
	for i := range twenty {
		twenty[i] = `{"text":"P","action":"run_again"}`
	}
	unfixable := `{"text":"` + textFaultNoGit + `","action":"run_again"}`
	for _, c := range []struct {
		name, agent, want string
	}{
		{"a cause", agent, `{"verdict":"escalate","points":[` + point(1) + `,` + unfixable + `]` + track + `}`},
		{"a cause with 20 points", `{"verdict":"changes-requested","points":[` + strings.Join(twenty, ",") + `]}`, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			h := newHelper(t)
			h.api.add(fakeVersion{artifact: "verdict", name: "main", number: 1, runID: "r1", file: "verdict.json", content: c.agent})
			h.fault = noGitFault()
			if got, err := h.after(nil, succeeded); err != nil || got != succeeded {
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

// TestASessionWhoseAfterStepDidNotRunPostsEscalate: the session succeeded and Result.After is
// nil: qory posts escalate with "The full suite did not run: ...", also over an escalate of the
// agent, where it adds the point.
func TestASessionWhoseAfterStepDidNotRunPostsEscalate(t *testing.T) {
	for _, c := range []struct{ name, agent, want string }{
		{"no verdict", "", `{"verdict":"escalate","points":[{"text":"The full suite did not run: the run closed before the after step.","action":"run_again"}]}`},
		{"a passed verdict", `{"verdict":"passed"}`, `{"verdict":"escalate","points":[{"text":"The full suite did not run: the run closed before the after step.","action":"run_again"}]}`},
		{"an escalate", `{"verdict":"escalate","points":[{"text":"Pick.","action":"answer","question":"q1"}]}`, `{"verdict":"escalate","points":[{"text":"Pick.","action":"answer","question":"q1"},{"text":"The full suite did not run: the run closed before the after step.","action":"run_again"}]}`},
	} {
		t.Run(c.name, func(t *testing.T) {
			h := newHelper(t)
			if c.agent != "" {
				h.api.add(fakeVersion{artifact: "verdict", name: "main", number: 1, runID: "r1", file: "verdict.json", content: c.agent})
			}
			if got, err := h.after(nil, succeeded); err != nil || got != succeeded {
				t.Errorf("outcome %+v, error %v", got, err)
			}
			if posted := h.api.verdicts(); len(posted) != 1 || posted[0] != c.want {
				t.Errorf("posted %q, want %s", posted, c.want)
			}
		})
	}
}

// TestTheCapBeforeTheCommandIsNotStartedAndTheCapAfterItIsRed: a step cut at the cap with no `ran` status
// file never reached the command: qory posts escalate with "The full suite did not start: ..." and, over
// a changes-requested of the agent, escalate with the agent's points. A step cut at the cap after the
// command started posts changes-requested with "did not finish".
func TestTheCapBeforeTheCommandIsNotStartedAndTheCapAfterItIsRed(t *testing.T) {
	cut := session.AfterResult{Step: 2, State: event.StateCancelled, Reason: event.ReasonTimeout, ExitCode: 143}
	const notStarted = `{"text":"The full suite did not start: the after step used its 7 minutes before the command.","action":"run_again"}`
	const red = `{"text":"The full suite did not finish: the after step reached its limit of 7 minutes.","action":"run_again"}`
	for _, c := range []struct {
		name, agent, want string
		ran               bool
	}{
		{"before the command", "", `{"verdict":"escalate","points":[` + notStarted + `]}`, false},
		{"before the command, over a changes-requested", `{"verdict":"changes-requested","points":[{"text":"x","action":"run_again"}]}`,
			`{"verdict":"escalate","points":[{"text":"x","action":"run_again"},` + notStarted + `]}`, false},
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

// TestAnUnreadableStatusFileUnderTheCapIsNotStarted: a status file that qory cannot read, here a
// folder in its place, is no `ran` record, so a step cut at the cap fails closed as a suite that
// did not start, with escalate.
func TestAnUnreadableStatusFileUnderTheCapIsNotStarted(t *testing.T) {
	h := newHelper(t)
	if err := os.MkdirAll(filepath.Join(h.workspace, ".git/qory-suite/status"), 0o755); err != nil {
		t.Fatal(err)
	}
	cut := session.AfterResult{Step: 2, State: event.StateCancelled, Reason: event.ReasonTimeout, ExitCode: 143}
	if got, err := h.after(&cut, succeeded); err != nil || got != succeeded {
		t.Fatalf("outcome %+v, error %v", got, err)
	}
	want := `{"verdict":"escalate","points":[{"text":"The full suite did not start: the after step used its 7 minutes before the command.","action":"run_again"}]}`
	if posted := h.api.verdicts(); len(posted) != 1 || posted[0] != want {
		t.Errorf("posted %q, want %s", posted, want)
	}
}
