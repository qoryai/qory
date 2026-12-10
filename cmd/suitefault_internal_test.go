package cmd

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/qoryai/forager/event"
	"github.com/qoryai/forager/session"
	"github.com/qoryai/qory/internal/stack"
	"github.com/qoryai/qory/internal/suite"
	"github.com/qoryai/qory/internal/ui"
)

// launchFaultRun opens the suite of a walled write run with fullSuite true, whose build plan is
// plan ("" for none) and whose folder has a .git folder unless noGit, and returns the run.
func launchFaultRun(t *testing.T, h helperRun, plan string, noGit bool) {
	t.Helper()
	dir := workspaceRepo(t)
	if noGit {
		if err := os.RemoveAll(filepath.Join(dir, ".git")); err != nil {
			t.Fatal(err)
		}
	}
	if plan != "" {
		h.api.withPlan(plan)
	}
	spec := &runSpec{}
	spec.Dir = dir
	r := openSuites(context.Background(), suiteSetup{
		workflow: "fix", plan: "build-plan", written: true,
		run: apiRun{api: h.api, dir: h.runDir}, spec: spec, runID: "r1", walled: true, fullSuite: true,
		said: func(string) {},
	})
	if r == nil || r.fault == nil || len(spec.After) != 0 {
		t.Fatalf("suite %v, After %q, want a fault and no After", r != nil, spec.After)
	}
	r.said = func(string) {}
	*h.suiteRun = *r
}

// noFullText and noFullFix are the point of a plan of the type build-plan with no full command.
var (
	noFullText = fmt.Sprintf(textFaultNoFull, "build-plan")
	noFullFix  = fmt.Sprintf(textFixNoFull, "build-plan")
)

const planNoFull = "# Plan\n\n## Commands\n\n" + commandsHeader + "| fast | `a` | none | none | none | s |\n"

// TestACauseInThePlanPostsChangesRequestedWithTheFix: a plan with no full row, no table, no
// command, or no plan at all stops the suite at the launch. After the session, qory posts
// changes-requested with the point "The full suite did not start: <cause>." and the fix in `fix`.
func TestACauseInThePlanPostsChangesRequestedWithTheFix(t *testing.T) {
	for _, c := range []struct {
		name, plan, text, fix string
	}{
		{"no full row", planNoFull, noFullText, noFullFix},
		{"no table", "# Plan\n", fmt.Sprintf(textFaultNoTable, "build-plan"), textFixNoTable},
		{"no command", "## Commands\n\n" + commandsHeader + "| full | none | none | none | none | s |\n", fmt.Sprintf(textFaultNoCmd, "build-plan"), textFixNoCmd},
		{"an unknown format", "## Commands\n\n" + commandsHeader + "| full | `make test` | none | `r.json` | tap | s |\n",
			"The plan's full row has the Result format tap.", "Set the Result format of the full row in the plan to a format qory reads: junit."},
		{"a long format", "## Commands\n\n" + commandsHeader + "| full | `make test` | none | `r.xml` | " + strings.Repeat("x", 40) + " | s |\n",
			"The plan's full row has the Result format " + strings.Repeat("x", 30) + "….", "Set the Result format of the full row in the plan to a format qory reads: junit."},
		{"an empty format", "## Commands\n\n" + commandsHeader + "| full | `make test` | none | `r.xml` | | s |\n",
			"The plan's full row has no Result format.", "Set the Result format of the full row in the plan to a format qory reads: junit."},
		{"a format and no result file", "## Commands\n\n" + commandsHeader + "| full | `make test` | none | none | junit | s |\n",
			"The plan's full row has the Result format junit.", "Set the Result format of the full row in the plan to none: the row has no Result file."},
		{"no Command column", "## Commands\n\n| Kind | Result file |\n|---|---|\n| full | none |\n",
			"The plan's Commands table has no column Command.", textFixNoTable},
		{"a column twice", "## Commands\n\n| Kind | Command | Result file | Command |\n|---|---|---|---|\n| full | `a` | none | `b` |\n",
			"The plan's Commands table has the column Command twice.", textFixNoTable},
		{"a column in another case", "## Commands\n\n| Kind | Command | Result file | result format |\n|---|---|---|---|\n| full | `a` | none | none |\n",
			"The plan's Commands table spells Result format as result format.", textFixNoTable},
		{"no plan", "", fmt.Sprintf(textFaultNoPlan, "build-plan"), fmt.Sprintf(textFixNoPlan, "build-plan")},
		{"a plan over 1 MiB", "## Commands\n" + strings.Repeat("x", maxPlan), fmt.Sprintf(textFaultTooBig, "build-plan"), fmt.Sprintf(textFixTooBig, "build-plan")},
	} {
		t.Run(c.name, func(t *testing.T) {
			h := newHelper(t)
			launchFaultRun(t, h, c.plan, false)
			got, err := h.after(nil, succeeded)
			if err != nil || got != succeeded {
				t.Errorf("outcome %+v, error %v, want the session's outcome", got, err)
			}
			want := `{"verdict":"changes-requested","points":[{"text":"` + c.text + `","action":"run_again","fix":"` + c.fix + `"}]}`
			if posted := h.api.verdicts(); len(posted) != 1 || posted[0] != want {
				t.Errorf("posted %q, want %s", posted, want)
			}
			// The reason is true for the cause: a work item with no plan, and a plan too big
			// to read, do not get the reason of a plan with no command.
			reason := textNotRunPlan
			switch c.name {
			case "no plan":
				reason = textNotRunNoPlanIn
			case "a plan over 1 MiB":
				reason = textNotRunPlanRead
			}
			if got := h.api.suites(); len(got) != 1 || got[0] != `{"state":"not_run","reason":"`+reason+`"}` {
				t.Errorf("full_suite of the posted verdicts is %q, want not_run with the reason %q", got, reason)
			}
		})
	}
}

// TestACauseOutsideTheAgentsReachPostsEscalate: a session folder with no .git folder, an
// unreadable plan and a start commit that cannot be read post escalate with the point.
func TestACauseOutsideTheAgentsReachPostsEscalate(t *testing.T) {
	h := newHelper(t)
	launchFaultRun(t, h, buildPlanText, true)
	if _, err := h.after(nil, succeeded); err != nil {
		t.Fatal(err)
	}
	want := `{"verdict":"escalate","points":[{"text":"` + textFaultNoGit + `","action":"run_again"}]}`
	if posted := h.api.verdicts(); len(posted) != 1 || posted[0] != want {
		t.Errorf("no .git: posted %q, want %s", posted, want)
	}
	if got := h.api.suites(); len(got) != 1 || got[0] != `{"state":"not_run","reason":"`+textNotRunNoGit+`"}` {
		t.Errorf("no .git: full_suite of the posted verdicts is %q, want not_run with its reason", got)
	}
	for name, err := range map[string]error{
		"an unreadable plan": errors.Join(errNoPlan, errors.New("the index failed")),
		"a bad start commit": errors.New("x"),
	} {
		t.Run(name, func(t *testing.T) {
			h := newHelper(t)
			h.fault = faultOf(err, "build-plan", true)
			if h.fault.fixable {
				t.Fatalf("the fault %+v is fixable", h.fault)
			}
			if _, err := h.after(nil, succeeded); err != nil {
				t.Fatal(err)
			}
			if posted := h.api.verdicts(); len(posted) != 1 || !strings.HasPrefix(posted[0], `{"verdict":"escalate","points":[{"text":"The full suite did not start: qory could not read`) {
				t.Errorf("posted %q", posted)
			}
		})
	}
}

// TestASessionThatDidNotSucceedPostsNothingForALaunchCause: nothing is posted, and the run keeps
// the session's outcome.
func TestASessionThatDidNotSucceedPostsNothingForALaunchCause(t *testing.T) {
	h := newHelper(t)
	launchFaultRun(t, h, planNoFull, false)
	failed := session.Outcome{State: event.StateFailed, ExitCode: 3}
	if got, err := h.after(nil, failed); err != nil || got != failed || len(h.api.verdicts()) != 0 {
		t.Errorf("outcome %+v, error %v, posted %q", got, err, h.api.verdicts())
	}
}

// TestACauseOverAChangesRequestedOfTheAgent: a cause that the agent can fix keeps changes-requested
// with the agent's points and the point; one it cannot fix posts escalate with the agent's points,
// the point and the agent's track; 20 points post nothing.
func TestACauseOverAChangesRequestedOfTheAgent(t *testing.T) {
	const track = `,"track":{"id":"small","reason":"One file."}`
	point := func(i int) string { return `{"text":"Point ` + string(rune('0'+i)) + `.","action":"run_again"}` }
	agent := `{"verdict":"changes-requested","points":[` + point(1) + `]` + track + `}`
	twenty := make([]string, 20)
	for i := range twenty {
		twenty[i] = `{"text":"P","action":"run_again"}`
	}
	fixable := `{"text":"` + noFullText + `","action":"run_again","fix":"` + noFullFix + `"}`
	unfixable := `{"text":"` + textFaultNoGit + `","action":"run_again"}`
	for _, c := range []struct {
		name, agent, want string
		unfixable         bool
		points            int
	}{
		{"fixable", agent, `{"verdict":"changes-requested","points":[` + point(1) + `,` + fixable + `]` + track + `}`, false, 0},
		{"unfixable", agent, `{"verdict":"escalate","points":[` + point(1) + `,` + unfixable + `]` + track + `}`, true, 0},
		{"fixable with 20 points", `{"verdict":"changes-requested","points":[` + strings.Join(twenty, ",") + `]}`, "", false, 20},
		{"unfixable with 20 points", `{"verdict":"changes-requested","points":[` + strings.Join(twenty, ",") + `]}`, "", true, 20},
	} {
		t.Run(c.name, func(t *testing.T) {
			h := newHelper(t)
			h.api.add(fakeVersion{artifact: "verdict", name: "main", number: 1, runID: "r1", file: "verdict.json", content: c.agent})
			h.fault = faultOf(errNoPlan, "build-plan", true)
			h.fault.point.Text, h.fault.point.Fix = noFullText, noFullFix
			if c.unfixable {
				h.fault = noGitFault()
			}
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

// TestAPlanThatCannotBeReadIsOutsideTheAgentsReach: a plan that the run API cannot send is
// wrapped with errNoPlan, not fixable, and posts escalate.
func TestAPlanThatCannotBeReadIsOutsideTheAgentsReach(t *testing.T) {
	h := newHelper(t)
	h.api.failFiles = true
	launchFaultRun(t, h, buildPlanText, false)
	if h.fault.fixable {
		t.Fatalf("the fault %+v is fixable", h.fault)
	}
	if _, err := h.after(nil, succeeded); err != nil {
		t.Fatal(err)
	}
	want := `{"verdict":"escalate","points":[{"text":"` + fmt.Sprintf(textFaultPlanRead, "build-plan") + `","action":"run_again"}]}`
	if posted := h.api.verdicts(); len(posted) != 1 || posted[0] != want {
		t.Errorf("posted %q, want %s", posted, want)
	}
}

// TestAPassedVerdictKeepsItsTrackUnderACauseInThePlan.
func TestAPassedVerdictKeepsItsTrackUnderACauseInThePlan(t *testing.T) {
	const track = `"track":{"id":"small","reason":"One file."}`
	h := newHelper(t)
	h.api.add(fakeVersion{artifact: "verdict", name: "main", number: 1, runID: "r1", file: "verdict.json", content: `{"verdict":"passed",` + track + `}`})
	launchFaultRun(t, h, planNoFull, false)
	if _, err := h.after(nil, succeeded); err != nil {
		t.Fatal(err)
	}
	want := `{"verdict":"changes-requested","points":[{"text":"` + noFullText + `","action":"run_again","fix":"` + noFullFix + `"}],` + track + `}`
	if posted := h.api.verdicts(); len(posted) != 1 || posted[0] != want {
		t.Errorf("posted %q, want %s", posted, want)
	}
}

// flakyRun is an apiRun whose RunAPI fails while down is true.
type flakyRun struct {
	apiRun
	down *bool
}

func (r flakyRun) RunAPI() (*http.Client, string, error) {
	if *r.down {
		return nil, "", errors.New("the run API is closed")
	}
	return r.apiRun.RunAPI()
}

// TestARunAPIThatFailsAtTheLaunchIsACauseOutsideTheAgentsReach: openSuites keeps the cause and prints
// its line. When the run API answers after the session, qory posts escalate with the point; when it
// still fails, the run closes failed with exit status 1, as a failed post does.
func TestARunAPIThatFailsAtTheLaunchIsACauseOutsideTheAgentsReach(t *testing.T) {
	for _, c := range []struct {
		name      string
		stillDown bool
	}{{"the post goes through", false}, {"the post fails", true}} {
		t.Run(c.name, func(t *testing.T) {
			h := newHelper(t)
			down := true
			var said []string
			spec := &runSpec{}
			spec.Dir = workspaceRepo(t)
			r := openSuites(context.Background(), suiteSetup{
				workflow: "fix", plan: "build-plan", written: true,
				run: flakyRun{apiRun{api: h.api, dir: h.runDir}, &down}, spec: spec, runID: "r1", walled: true, fullSuite: true,
				said: func(l string) { said = append(said, l) },
			})
			if r == nil || r.fault == nil || r.fault.fixable || len(spec.After) != 0 || len(said) != 1 || said[0] != textFaultNoRunAPI {
				t.Fatalf("suite %v, After %q, lines %q", r != nil, spec.After, said)
			}
			down = c.stillDown
			r.said = func(l string) { said = append(said, l) }
			got, err := r.after(context.Background(), context.Background(), time.Time{}, nil, succeeded)
			if c.stillDown {
				if got.State != event.StateFailed || got.ExitCode != 1 || ExitCode(err) != 1 || len(h.api.verdicts()) != 0 {
					t.Errorf("outcome %+v, error %v, posted %q", got, err, h.api.verdicts())
				}
				if len(said) < 2 || !strings.HasPrefix(said[len(said)-1], "Take the work item in again") {
					t.Errorf("lines %q", said)
				}
				return
			}
			want := `{"verdict":"escalate","points":[{"text":"` + textFaultNoRunAPI + `","action":"run_again"}]}`
			if err != nil || got != succeeded || len(h.api.verdicts()) != 1 || h.api.verdicts()[0] != want {
				t.Errorf("outcome %+v, error %v, posted %q", got, err, h.api.verdicts())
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
				h.state(t, "ran "+suiteSHA, "")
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

// TestTheFullSuiteRefusalIsCauseFirstAsPrinted: the refusal of full_suite on a write-no-push
// workflow, as [ui.UI.Fail] prints it, has the cause as line 1 and, as line 2, the line that has
// the workflow's name and ends with the code used. Line 1 has no name, so with its mark it has 71
// characters for a flag of the run documents ("The run documents ask") and 78 for one of a
// next-session answer ("The next-session answer asks"), before session 1 or a later session, for
// a workflow of 1, 24 and 64 characters. Line 2 says "The run did not start" for session 1 and
// "The session did not start" for a later session.
func TestTheFullSuiteRefusalIsCauseFirstAsPrinted(t *testing.T) {
	for _, name := range []string{"a", strings.Repeat("w", 24), strings.Repeat("w", 64)} {
		for _, c := range []struct {
			answered, later bool
			line1           string
			runes           int
			start           string
		}{
			{false, false, "✗ The run documents ask for the full suite in a write-no-push workflow.", 71, "The run did not start: "},
			{true, false, "✗ The next-session answer asks for the full suite in a write-no-push workflow.", 78, "The run did not start: "},
			{true, true, "✗ The next-session answer asks for the full suite in a write-no-push workflow.", 78, "The session did not start: "},
			{false, true, "✗ The next-session answer asks for the full suite in a write-no-push workflow.", 78, "The session did not start: "},
		} {
			workflows := map[string]stack.Workflow{name: {Access: stack.AccessWriteNoPush}}
			err := fullSuiteNoPlan(&codeRun{workflow: name, fullSuite: true}, workflows, c.answered, c.later)
			if err == nil {
				t.Fatalf("the workflow %q is not refused", name)
			}
			var buf bytes.Buffer
			ui.New(&buf).Fail(err)
			line1, line2, _ := strings.Cut(strings.TrimSuffix(buf.String(), "\n"), "\n")
			if line1 != c.line1 || utf8.RuneCountInString(line1) != c.runes {
				t.Errorf("line 1 as printed is %q with %d characters, want %q with %d", line1, utf8.RuneCountInString(line1), c.line1, c.runes)
			}
			if want := "    " + c.start + name + " has write-no-push access, so it has no plan to read the full suite from; the code is used"; line2 != want {
				t.Errorf("line 2 as printed is %q, want %q", line2, want)
			}
		}
	}
}

// TestACauseShowsACellOfThePlanInAShortLine: a format or a header cell of the plan is quoted
// when it has a character that a line does not show, and then cut, so that the cause has at
// most 90 bytes and shows no such character, however many the cell has.
func TestACauseShowsACellOfThePlanInAShortLine(t *testing.T) {
	for name, value := range map[string]string{
		"visible":                  strings.Repeat("x", 40),
		"bidi controls":            strings.Repeat("‮", 30),
		"characters above U+FFFF":  strings.Repeat("\U000e0001", 30),
		"a hidden character first": "​" + strings.Repeat("x", 40),
	} {
		t.Run(name, func(t *testing.T) {
			for _, cause := range []string{formatText(value),
				columnText(&suite.ColumnError{Problem: suite.ColumnSpelled, Column: "Result format", Cell: value}),
				columnText(&suite.ColumnError{Problem: suite.ColumnHidden, Cell: value})} {
				if n := len(cause); n > 90 {
					t.Errorf("the cause %q has %d bytes, want at most 90", cause, n)
				}
				if strings.ContainsAny(cause, "‮​\U000e0001") {
					t.Errorf("the cause %q shows a hidden character", cause)
				}
			}
		})
	}
}

// TestACauseInThePlanOfATypeTheStageDoesNotWriteEscalates is a plan with a cause that
// stops the suite, of a type that the stage does not write: a push does not change the
// approved version, so the fault is not fixable, its fix points to the stage that writes
// the type, and the verdict that qory posts is escalate.
func TestACauseInThePlanOfATypeTheStageDoesNotWriteEscalates(t *testing.T) {
	for name, err := range map[string]error{
		"no plan":       errNoPlan,
		"a big plan":    errPlanTooBig,
		"no full row":   suite.ErrNoFull,
		"a bad command": suite.ErrBadCommand,
	} {
		t.Run(name, func(t *testing.T) {
			fault := faultOf(err, "build-plan", false)
			wantFix := fmt.Sprintf(textFixWriter, "build-plan")
			if fault.fixable || fault.point.Fix != wantFix || len(fault.line()) > 200 {
				t.Fatalf("the fault is %+v, want one that is not fixable with the fix %q", fault, wantFix)
			}
			h := newHelper(t)
			h.fault = fault
			if _, err := h.after(nil, succeeded); err != nil {
				t.Fatal(err)
			}
			if posted := h.api.verdicts(); len(posted) != 1 || !strings.HasPrefix(posted[0], `{"verdict":"escalate","points":[{"text":"The full suite did not start:`) {
				t.Errorf("posted %q", posted)
			}
		})
	}
}
