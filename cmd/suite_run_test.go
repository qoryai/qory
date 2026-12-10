package cmd_test

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/qoryai/forager/event"
	"github.com/qoryai/forager/session"

	"github.com/qoryai/qory/cmd"
)

// suitePlan is a build plan with a full row whose command writes the variable SUITE_RESULT to
// its result file junit.xml and exits with SUITE_EXIT.
const suitePlan = "## Commands\n\n| Kind | Command | Test files | Result file | Result format | Source |\n|---|---|---|---|---|---|\n" +
	"| full | `printf '%s' \"$SUITE_RESULT\" > junit.xml; exit ${SUITE_EXIT:-0}` | none | `junit.xml` | junit | s |\n"

// suiteAPI is a run API for a work item with the build plan suitePlan and no verdict: it
// answers the artifact index and the plan's file, and POST verdict with status, and keeps each
// verdict it got.
type suiteAPI struct {
	srv    *httptest.Server
	status int

	mu       sync.Mutex
	verdicts []string
}

func newSuiteAPI(t *testing.T, status int) *suiteAPI {
	return newSuiteAPIOf(t, status, "build-plan", suitePlan)
}

// newSuiteAPIOf is a run API whose one artifact has the type typ, with the file <typ>.md that has text.
func newSuiteAPIOf(t *testing.T, status int, typ, text string) *suiteAPI {
	t.Helper()
	a := &suiteAPI{status: status}
	sum := sha256.Sum256([]byte(text))
	index := fmt.Sprintf(`{"version":1,"artifacts":[{"type":%q,"name":"main","approved_version":"bp1","newest_version":1,"versions":[{"id":"bp1","number":1,"writer":{"kind":"run","run_id":"earlier"},"files":[{"filename":%q,"size":%d,"sha256":%q}]}]}]}`, typ, typ+".md", len(text), hex.EncodeToString(sum[:]))
	a.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/artifacts"):
			io.WriteString(w, index)
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/files/"+typ+".md"):
			io.WriteString(w, text)
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/verdict"):
			body, _ := io.ReadAll(r.Body)
			a.mu.Lock()
			a.verdicts = append(a.verdicts, string(body))
			a.mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(a.status)
			if a.status == http.StatusCreated {
				io.WriteString(w, `{"version":1,"artifact":{"type":"verdict","name":"main","version":{"id":"v1","number":1}}}`)
			} else {
				io.WriteString(w, `{"version":1,"error":"unknown_run","message":"no such run"}`)
			}
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(a.srv.Close)
	return a
}

// fullSuiteOf is the member full_suite of a posted verdict, which has no object in it.
var fullSuiteOf = regexp.MustCompile(`,"full_suite":(\{[^{}]*\})`)

// raw are the posted verdicts as qory sent them.
func (a *suiteAPI) raw() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]string(nil), a.verdicts...)
}

// posted are the posted verdicts without their full_suite, whose minutes follow the clock.
func (a *suiteAPI) posted() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	var out []string
	for _, body := range a.verdicts {
		out = append(out, fullSuiteOf.ReplaceAllString(body, ""))
	}
	return out
}

// suiteEnd is what the fake session and its after step do.
type suiteEnd struct {
	// result is what the suite's command writes to its result file, exit its exit status.
	result string
	exit   int
	// stay is whether the agent leaves HEAD where it started.
	stay bool
	// extensions are lines under harness.extensions in the checkout's qory.yaml, each
	// indented 4 spaces or more.
	extensions string
	// noFullSuite is whether the session runs no full suite: SetFullSuite(true) is left out.
	noFullSuite bool
	// plan is the plan type set in workflows.<name>.plan for the run's workflow fix, build-plan when
	// "". noPlan is whether the workflow sets none.
	plan   string
	noPlan bool
	// written is whether the run's stage writes the plan type.
	written bool
	// after, when not nil, is the end of the after step in place of the script's.
	after *session.AfterResult
	// cutAfterStart runs the script, so the command starts, and then ends the step as this result
	// says, as the cap does for a command that never ends.
	cutAfterStart *session.AfterResult
	// events are lines that the run's events file has, after the after step's start and before its exit.
	events []string
	// seen is what the fake join sees of the spec: After and AfterTimeout.
	seen *session.SessionSpec
	// fault is whether the agent leaves .qory/outbox/fault.json in the workspace.
	fault bool
	// status, when not "", is what the session writes to the status file of the suite's
	// script, as a suite's command can: use it with after, since the script clears the file.
	status string
}

// suiteRun runs qory run behind the fake wall in a checkout whose agent commits and ends. The after
// step runs on this machine as the script in spec.After says, with the environment that Forager
// gives it, and the command it runs writes result and exits with exit. It returns the output and
// error of qory run, and the outcome the run closed with.
func suiteRun(t *testing.T, api *suiteAPI, e suiteEnd) (string, error, session.Outcome) {
	t.Helper()
	root := copyCheckout(t)
	if e.extensions != "" {
		file := filepath.Join(root, "qory.yaml")
		data, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		writeFile(t, file, string(data)+"  extensions:\n"+e.extensions)
		runGit(t, root, "commit", "--quiet", "-am", "extensions")
	}
	t.Chdir(root)
	runDir := t.TempDir()
	outcomes, _, restore := cmd.OpenNowhereWith(cmd.Nowhere{RunAPI: api.srv.URL + "/v1/runs/r1", Dir: runDir})
	t.Cleanup(restore)
	if !e.noFullSuite {
		t.Cleanup(cmd.SetFullSuite(true))
	}
	plan := e.plan
	switch {
	case e.noPlan:
		plan = ""
	case plan == "":
		plan = "build-plan"
	}
	t.Cleanup(cmd.SetPlan("fix", plan))
	t.Cleanup(cmd.SetWritten(e.written))
	t.Cleanup(cmd.SetJoinResult(func(spec session.SessionSpec) (*session.Result, error) {
		if spec.OnVariables != nil {
			spec.OnVariables(session.Applied{})
		}
		if e.seen != nil {
			*e.seen = spec
		}
		if !e.stay {
			gitOutput(t, spec.Dir, "-c", "user.name=Agent", "-c", "user.email=agent@example.com", "commit", "--quiet", "--allow-empty", "-m", "agent")
		}
		if e.fault {
			writeFile(t, filepath.Join(spec.Dir, ".qory", "outbox", "fault.json"), faultFile(faultReason))
		}
		if e.status != "" {
			writeFile(t, filepath.Join(spec.Dir, ".git", "qory-suite", "status"), e.status)
		}
		res := &session.Result{State: event.StateSucceeded}
		if len(spec.After) == 0 {
			return res, nil
		}
		res.After = e.after
		if res.After == nil {
			res.After = runAfter(t, spec, e)
			if e.cutAfterStart != nil {
				res.After = e.cutAfterStart
			}
		}
		lines := append([]string{afterLine("step_started", 3, "after")}, e.events...)
		lines = append(lines, afterLine("step_exited", 90, ""))
		writeFile(t, filepath.Join(runDir, "events.jsonl"), strings.Join(lines, "\n")+"\n")
		return res, nil
	}))
	out, err := run(t, "run", "claude", "--", "-p", "hi")
	got := outcomes()
	if len(got) != 1 {
		t.Fatalf("%d closes, want 1\n%s", len(got), out)
	}
	return out, err, got[0]
}

// afterLine is a step event of the after step 2, with the sequence seq.
func afterLine(typ string, seq int, kind string) string {
	return fmt.Sprintf(`{"type":"dev.qory.run.%s","sequence":"%010d","data":{"step":2,"name":"after","kind":"after"}}`, typ, seq)
}

// runAfter runs spec.After in the workspace as Forager's after step does, and returns its end.
func runAfter(t *testing.T, spec session.SessionSpec, e suiteEnd) *session.AfterResult {
	t.Helper()
	res, _ := runAfterStep(t, spec, e, 2)
	return res
}

// runAfterStep is runAfter for the after step number step, and returns the step's output
// too.
func runAfterStep(t *testing.T, spec session.SessionSpec, e suiteEnd, step int) (*session.AfterResult, []byte) {
	t.Helper()
	home := filepath.Join(t.TempDir(), "home")
	if err := os.Mkdir(home, 0o500); err != nil {
		t.Fatal(err)
	}
	c := exec.Command(spec.After[0], spec.After[1:]...)
	c.Dir = spec.Dir
	c.Env = []string{
		"PATH=" + os.Getenv("PATH"), "HOME=" + home, "TMPDIR=" + t.TempDir(),
		"GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_TERMINAL_PROMPT=0",
		"GIT_CONFIG_COUNT=2", "GIT_CONFIG_KEY_0=core.hooksPath", "GIT_CONFIG_VALUE_0=/dev/null",
		"GIT_CONFIG_KEY_1=protocol.allow", "GIT_CONFIG_VALUE_1=never",
		"SUITE_RESULT=" + e.result, fmt.Sprintf("SUITE_EXIT=%d", e.exit),
	}
	out, err := c.CombinedOutput()
	code := 0
	if ee, ok := err.(*exec.ExitError); ok {
		code = ee.ExitCode()
	} else if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	state := event.StateSucceeded
	if code != 0 {
		state = event.StateFailed
	}
	return &session.AfterResult{Step: step, State: state, ExitCode: code}, out
}

// appendAfterEvents adds to the events file of runDir the events that Forager writes for
// the after step number step: its start, its output and its exit.
func appendAfterEvents(t *testing.T, runDir string, step int, output []byte) {
	t.Helper()
	line := func(typ string, seq int, data string) string {
		return fmt.Sprintf(`{"type":"dev.qory.run.%s","sequence":"%010d","data":%s}`, typ, seq, data)
	}
	lines := []string{
		line("step_started", step*10+1, fmt.Sprintf(`{"step":%d,"name":"after","kind":"after"}`, step)),
		line("log", step*10+2, fmt.Sprintf(`{"stream":"stdout","bytes":%q,"step":%d}`, base64.StdEncoding.EncodeToString(output), step)),
		line("step_exited", step*10+3, fmt.Sprintf(`{"step":%d,"state":"failed","exit_code":1}`, step)),
	}
	f, err := os.OpenFile(filepath.Join(runDir, "events.jsonl"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.WriteString(strings.Join(lines, "\n") + "\n"); err != nil {
		t.Fatal(err)
	}
}

const (
	suiteRed   = `<testsuite><testcase name="a"/><testcase name="b"><failure/></testcase></testsuite>`
	suiteGreen = `<testsuite><testcase name="a"/><testcase name="b"/></testsuite>`
)

const changesRequested = `{"verdict":"changes-requested","points":[{"text":"The full suite failed: 1 of 2 tests failed.","action":"run_again"}]}`

// TestARedSuiteAfterTheSessionPostsChangesRequestedAndTheRunSucceeds is qory run with a session that
// moved HEAD: the suite runs in the after step, is red, qory posts one changes-requested, and the
// run closes as its session did, succeeded, with exit status 0. The run does not end failed.
func TestARedSuiteAfterTheSessionPostsChangesRequestedAndTheRunSucceeds(t *testing.T) {
	api := newSuiteAPI(t, http.StatusCreated)
	var seen session.SessionSpec
	out, err, closed := suiteRun(t, api, suiteEnd{result: suiteRed, exit: 1, seen: &seen})
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if closed.State != event.StateSucceeded || closed.ExitCode != 0 {
		t.Errorf("the run closed %+v, want succeeded", closed)
	}
	if posted := api.posted(); len(posted) != 1 || posted[0] != changesRequested {
		t.Errorf("posted %q, want one changes-requested", posted)
	}
	if seen.AfterTimeout != time.Hour {
		t.Errorf("AfterTimeout = %v, want 60 minutes", seen.AfterTimeout)
	}
	wants(t, out, "the full suite failed on ", ": 1 of 2 tests failed")
}

// TestAGreenSuitePostsNothingAndTheRunSucceeds is the same run with a suite that passes, one
// that skips tests, and one with an unreadable result file.
func TestAGreenSuitePostsNothingAndTheRunSucceeds(t *testing.T) {
	for name, result := range map[string]string{
		"green":          suiteGreen,
		"skipped tests":  `<testsuite><testcase name="a"><skipped/></testcase><testcase name="b"/></testsuite>`,
		"unreadable":     "tests: 4 passed",
		"no result file": "",
	} {
		t.Run(name, func(t *testing.T) {
			api := newSuiteAPI(t, http.StatusCreated)
			out, err, closed := suiteRun(t, api, suiteEnd{result: result})
			if err != nil || closed.State != event.StateSucceeded {
				t.Fatalf("%v, closed %+v\n%s", err, closed, out)
			}
			if posted := api.posted(); len(posted) != 0 {
				t.Errorf("posted %q for a green suite", posted)
			}
			wants(t, out, "the full suite passed, so qory posts no verdict")
		})
	}
}

// TestASuiteThatRanNoTestsIsFailed: a result file with 0 tests proves nothing.
func TestASuiteThatRanNoTestsIsFailed(t *testing.T) {
	api := newSuiteAPI(t, http.StatusCreated)
	out, err, closed := suiteRun(t, api, suiteEnd{result: `<testsuite tests="0"/>`})
	if err != nil || closed.State != event.StateSucceeded {
		t.Fatalf("%v, closed %+v\n%s", err, closed, out)
	}
	if posted := api.posted(); len(posted) != 1 || !strings.Contains(posted[0], "The full suite ran 0 tests, so it proves nothing.") {
		t.Errorf("posted %q", posted)
	}
}

// TestASessionWithNoCommitRunsTheSuiteWhenTheRunHasNoResult is qory run with a session
// that made no commit and a run with no suite result for the commit: the suite runs on
// that commit and is red, qory posts one changes-requested, and the run succeeds. The
// after step has no tested commit.
func TestASessionWithNoCommitRunsTheSuiteWhenTheRunHasNoResult(t *testing.T) {
	api := newSuiteAPI(t, http.StatusCreated)
	var seen session.SessionSpec
	end := suiteEnd{result: suiteRed, exit: 1, stay: true, seen: &seen}
	out, err, closed := suiteRun(t, api, end)
	if err != nil || closed.State != event.StateSucceeded {
		t.Fatalf("%v, closed %+v\n%s", err, closed, out)
	}
	if posted := api.posted(); len(posted) != 1 || posted[0] != changesRequested {
		t.Errorf("posted %q, want one changes-requested", posted)
	}
	if len(seen.After) != 10 || seen.After[7] != "" {
		t.Errorf("After = %q, want 9 words and no tested commit", seen.After)
	}
	wants(t, out, "the full suite failed on ")
}

// TestARunWithFullSuiteFalseRunsNoSuite: with SetFullSuite(true) left out, the session has no
// after step.
func TestARunWithFullSuiteFalseRunsNoSuite(t *testing.T) {
	api := newSuiteAPI(t, http.StatusCreated)
	var seen session.SessionSpec
	out, err, closed := suiteRun(t, api, suiteEnd{result: suiteRed, exit: 1, noFullSuite: true, seen: &seen})
	if err != nil || closed.State != event.StateSucceeded {
		t.Fatalf("%v, closed %+v\n%s", err, closed, out)
	}
	if len(seen.After) != 0 || len(api.posted()) != 0 {
		t.Errorf("After %q, posted %q", seen.After, api.posted())
	}
}

// TestARunWhoseVerdictCannotBePostedDoesNotEndPassed: the run API refuses the verdict of the red
// suite, so the run closes failed with exit status 1, and the output has the fix line first.
func TestARunWhoseVerdictCannotBePostedDoesNotEndPassed(t *testing.T) {
	api := newSuiteAPI(t, http.StatusNotFound)
	out, err, closed := suiteRun(t, api, suiteEnd{result: suiteRed, exit: 1})
	if closed.State != event.StateFailed || closed.ExitCode != 1 {
		t.Errorf("the run closed %+v, want failed with exit code 1", closed)
	}
	if err == nil || cmd.ExitCode(err) != 1 {
		t.Errorf("qory run returned %v, exit status %d, want 1", err, cmd.ExitCode(err))
	}
	wants(t, out, "Take the work item in again in Qory Apiary: qory could not post the suite's verdict.")
}

// TestTheRepositorysCapReplacesSixtyMinutes: the after step's time limit is the repository's
// cap, and a step that the cap cut is red, with the cap in the point.
func TestTheRepositorysCapReplacesSixtyMinutes(t *testing.T) {
	for _, c := range []struct {
		name, extensions string
		limit            time.Duration
		minutes          string
	}{
		{"no setting", "", 60 * time.Minute, "its limit of 60 minutes."},
		{"a setting", "    software-factory:\n      command_limits_minutes: {full_suite: 2}\n", 2 * time.Minute, "its limit of 2 minutes."},
		{"a setting above 60", "    software-factory:\n      command_limits_minutes: {full_suite: 90}\n", 60 * time.Minute, "its limit of 60 minutes."},
	} {
		t.Run(c.name, func(t *testing.T) {
			api := newSuiteAPI(t, http.StatusCreated)
			var seen session.SessionSpec
			cut := &session.AfterResult{Step: 2, State: event.StateCancelled, Reason: event.ReasonTimeout, ExitCode: 143}
			out, err, closed := suiteRun(t, api, suiteEnd{extensions: c.extensions, cutAfterStart: cut, seen: &seen})
			if err != nil || closed.State != event.StateSucceeded {
				t.Fatalf("%v, closed %+v\n%s", err, closed, out)
			}
			if seen.AfterTimeout != c.limit {
				t.Errorf("AfterTimeout = %v, want %v", seen.AfterTimeout, c.limit)
			}
			posted := api.posted()
			if len(posted) != 1 || !strings.Contains(posted[0], c.minutes) {
				t.Errorf("posted %q, want a point with %q", posted, c.minutes)
			}
			wants(t, out, "the full suite timed out")
		})
	}
}

// TestARedSuiteThatFollowsARefusedHostNamesTheHost: the point's first line has the host that the
// proxy refused while the after step ran, and no host that it refused before or after.
func TestARedSuiteThatFollowsARefusedHostNamesTheHost(t *testing.T) {
	api := newSuiteAPI(t, http.StatusCreated)
	events := []string{
		`{"type":"dev.qory.run.egress","sequence":"0000000004","data":{"host":"registry.example","port":443,"method":"CONNECT","decision":"denied"}}`,
		`{"type":"dev.qory.run.egress","sequence":"0000000005","data":{"host":"cdn.example","port":443,"method":"CONNECT","decision":"denied"}}`,
	}
	out, err, closed := suiteRun(t, api, suiteEnd{result: suiteRed, exit: 1, events: events})
	if err != nil || closed.State != event.StateSucceeded {
		t.Fatalf("%v, closed %+v\n%s", err, closed, out)
	}
	want := `{"verdict":"changes-requested","points":[{"text":"Allow registry... and 1 more in the run's policy, or change the suite: it failed after the refusals.","action":"run_again","fix":"Refused connections: the run's Connections tab, Denied."}]}`
	if posted := api.posted(); len(posted) != 1 || posted[0] != want {
		t.Errorf("posted %q, want %s", posted, want)
	}
}

// TestTheCapBeforeTheCommandPostsAnEscalate: a step cut at the cap before the script wrote `ran`
// never started the command: qory posts escalate with the point "did not start", and the run
// closes as its session did.
func TestTheCapBeforeTheCommandPostsAnEscalate(t *testing.T) {
	api := newSuiteAPI(t, http.StatusCreated)
	cut := &session.AfterResult{Step: 2, State: event.StateCancelled, Reason: event.ReasonTimeout, ExitCode: 143}
	out, err, closed := suiteRun(t, api, suiteEnd{after: cut})
	if err != nil || closed.State != event.StateSucceeded {
		t.Fatalf("%v, closed %+v\n%s", err, closed, out)
	}
	want := `{"verdict":"escalate","points":[{"text":"The full suite did not start: the after step used its 60 minutes before the command.","action":"run_again"}]}`
	if posted := api.posted(); len(posted) != 1 || posted[0] != want {
		t.Errorf("posted %q, want %s", posted, want)
	}
}

// TestTheCapBeforeTheCommandNamesTheRepositorysLimit: with command_limits_minutes.full_suite 7, the
// point for a step cut at the cap before the command says 7 minutes.
func TestTheCapBeforeTheCommandNamesTheRepositorysLimit(t *testing.T) {
	api := newSuiteAPI(t, http.StatusCreated)
	cut := &session.AfterResult{Step: 2, State: event.StateCancelled, Reason: event.ReasonTimeout, ExitCode: 143}
	var seen session.SessionSpec
	extensions := "    software-factory:\n      command_limits_minutes: {full_suite: 7}\n"
	out, err, closed := suiteRun(t, api, suiteEnd{after: cut, extensions: extensions, seen: &seen})
	if err != nil || closed.State != event.StateSucceeded {
		t.Fatalf("%v, closed %+v\n%s", err, closed, out)
	}
	if seen.AfterTimeout != 7*time.Minute {
		t.Errorf("AfterTimeout = %v, want 7 minutes", seen.AfterTimeout)
	}
	want := `{"verdict":"escalate","points":[{"text":"The full suite did not start: the after step used its 7 minutes before the command.","action":"run_again"}]}`
	if posted := api.posted(); len(posted) != 1 || posted[0] != want {
		t.Errorf("posted %q, want %s", posted, want)
	}
}

// TestAStopDuringTheAfterStepDoesNotLeaveTheRunSucceeded: a stop cuts the after step of a session that
// succeeded. qory posts the verdict of the red suite and closes the run cancelled with the
// reason interrupted, with exit status 1.
func TestAStopDuringTheAfterStepDoesNotLeaveTheRunSucceeded(t *testing.T) {
	api := newSuiteAPI(t, http.StatusCreated)
	cut := &session.AfterResult{Step: 2, State: event.StateCancelled, ExitCode: -1}
	out, err, closed := suiteRun(t, api, suiteEnd{after: cut})
	if closed.State != event.StateCancelled || closed.Reason != event.ReasonInterrupted {
		t.Errorf("the run closed %+v, want cancelled with the reason interrupted\n%s", closed, out)
	}
	if cmd.ExitCode(err) != 1 {
		t.Errorf("qory run returned %v, exit status %d, want 1", err, cmd.ExitCode(err))
	}
	if posted := api.posted(); len(posted) != 1 || !strings.Contains(posted[0], "The full suite did not finish: the run was stopped.") {
		t.Errorf("posted %q", posted)
	}
}

// TestAFullSuiteThatCannotStartPostsAnEscalate: a script that ends before the command ran gives
// the verdict escalate with the point, and the run still closes as its session did.
func TestAFullSuiteThatCannotStartPostsAnEscalate(t *testing.T) {
	api := newSuiteAPI(t, http.StatusCreated)
	t.Cleanup(cmd.SetGOOS("linux"))
	failed := &session.AfterResult{Step: 2, State: event.StateFailed, ExitCode: -1}
	out, err, closed := suiteRun(t, api, suiteEnd{after: failed})
	if err != nil || closed.State != event.StateSucceeded {
		t.Fatalf("%v, closed %+v\n%s", err, closed, out)
	}
	want := `{"verdict":"escalate","points":[{"text":"The full suite did not start, because its container did not start.","action":"run_again"}]}`
	if posted := api.posted(); len(posted) != 1 || posted[0] != want {
		t.Errorf("posted %q, want %s", posted, want)
	}
}

// TestACustomPlanTypesFullRowRunsAsTheSuite: workflows.<name>.plan is change-plan for the workflow, the work
// item has a version of change-plan with a full row, and that row's command is the suite, in the
// after step.
func TestACustomPlanTypesFullRowRunsAsTheSuite(t *testing.T) {
	api := newSuiteAPIOf(t, http.StatusCreated, "change-plan", suitePlan)
	var seen session.SessionSpec
	out, err, closed := suiteRun(t, api, suiteEnd{plan: "change-plan", result: suiteRed, exit: 1, seen: &seen})
	if err != nil || closed.State != event.StateSucceeded {
		t.Fatalf("%v, closed %+v\n%s", err, closed, out)
	}
	if posted := api.posted(); len(posted) != 1 || posted[0] != changesRequested {
		t.Errorf("posted %q, want one changes-requested", posted)
	}
	if len(seen.After) < 5 || !strings.Contains(seen.After[4], "SUITE_RESULT") {
		t.Errorf("After = %q, want the command of the full row of change-plan", seen.After)
	}
}

// TestAPlanTypeWithNoFullCommandStartsNoSuite is a version of the plan type with no
// Commands table, or with no full row: the launch of the suite ends with the not-started
// result, the point "<type> has no Commands table" or "<type> has no full command", and no
// suite runs. A plan type that the stage writes gets changes-requested with the fix for
// the agent. For a type that the stage does not write, a push does not change the
// approved version, so the verdict is escalate and the fix points to the stage that writes
// the type.
func TestAPlanTypeWithNoFullCommandStartsNoSuite(t *testing.T) {
	const noTable, noFull = "# Plan\n", "## Commands\n\n| Kind | Command | Test files | Result file | Result format | Source |\n" +
		"|---|---|---|---|---|---|\n| fast | `a` | none | none | none | s |\n"
	const gate = "Move the work item back to the stage that writes the change-plan, and run that stage."
	for name, c := range map[string]struct {
		text, cause, fix, verdict string
		written                   bool
	}{
		"no table":                    {noTable, "change-plan has no Commands table.", gate, "escalate", false},
		"no full row":                 {noFull, "change-plan has no full command.", gate, "escalate", false},
		"no table, a written type":    {noTable, "change-plan has no Commands table.", "Add the table Commands with the columns Kind, Command and Result file.", "changes-requested", true},
		"no full row, a written type": {noFull, "change-plan has no full command.", "Add a row of kind full to Commands in change-plan.", "changes-requested", true},
	} {
		t.Run(name, func(t *testing.T) {
			api := newSuiteAPIOf(t, http.StatusCreated, "change-plan", c.text)
			var seen session.SessionSpec
			out, err, closed := suiteRun(t, api, suiteEnd{plan: "change-plan", written: c.written, result: suiteGreen, seen: &seen})
			if err != nil || closed.State != event.StateSucceeded {
				t.Fatalf("%v, closed %+v\n%s", err, closed, out)
			}
			text := "The full suite did not start: " + c.cause
			want := `{"verdict":"` + c.verdict + `","points":[{"text":"` + text + `","action":"run_again","fix":"` + c.fix + `"}]}`
			if posted := api.posted(); len(posted) != 1 || posted[0] != want {
				t.Errorf("posted %q, want %s", posted, want)
			}
			if len(seen.After) != 0 {
				t.Errorf("After = %q, want none", seen.After)
			}
			wants(t, out, text)
		})
	}
}

// TestTheSuiteDoesNotFallBackToTheBuildPlan: the plan type set in workflows.<name>.plan is change-plan, and the work item has a
// build-plan with a full row and no change-plan, and the stage does not write change-plan: no suite
// runs, and the point is the one for a plan type that no gate approved.
func TestTheSuiteDoesNotFallBackToTheBuildPlan(t *testing.T) {
	api := newSuiteAPI(t, http.StatusCreated)
	var seen session.SessionSpec
	out, err, closed := suiteRun(t, api, suiteEnd{plan: "change-plan", result: suiteRed, exit: 1, seen: &seen})
	if err != nil || closed.State != event.StateSucceeded {
		t.Fatalf("%v, closed %+v\n%s", err, closed, out)
	}
	if posted := api.posted(); len(posted) != 1 || !strings.Contains(posted[0], "The full suite did not start: no gate approved a change-plan.") || strings.Contains(posted[0], "tests failed") {
		t.Errorf("posted %q", posted)
	}
	if len(seen.After) != 0 {
		t.Errorf("After = %q, want none", seen.After)
	}
}

// TestAWriteWorkflowWithNoPlanAndHeadWhereItStartedIsSkipped: the stack has no plan type for the
// workflow, and the session left HEAD at its start commit: no suite runs, qory posts nothing, and the
// run succeeds, as with a plan.
func TestAWriteWorkflowWithNoPlanAndHeadWhereItStartedIsSkipped(t *testing.T) {
	api := newSuiteAPI(t, http.StatusCreated)
	out, err, closed := suiteRun(t, api, suiteEnd{noPlan: true, stay: true, result: suiteRed, exit: 1})
	if err != nil || closed.State != event.StateSucceeded {
		t.Fatalf("%v, closed %+v\n%s", err, closed, out)
	}
	if posted := api.posted(); len(posted) != 0 {
		t.Errorf("posted %q for a session that changed nothing", posted)
	}
	wants(t, out, "the full suite did not run: the session left HEAD at the commit it started at")
}

// TestAWriteWorkflowWithNoPlanAndHeadMovedPostsEscalate: the session moved HEAD: qory posts escalate
// with the point that the workflow has no plan, which the agent cannot fix, and runs no suite
// command.
func TestAWriteWorkflowWithNoPlanAndHeadMovedPostsEscalate(t *testing.T) {
	api := newSuiteAPI(t, http.StatusCreated)
	out, err, closed := suiteRun(t, api, suiteEnd{noPlan: true, result: suiteRed, exit: 1})
	if err != nil || closed.State != event.StateSucceeded {
		t.Fatalf("%v, closed %+v\n%s", err, closed, out)
	}
	const want = `{"verdict":"escalate","points":[{"text":"Set workflows.fix.plan in the stack: the workflow has no plan.","action":"run_again"}]}`
	if posted := api.posted(); len(posted) != 1 || posted[0] != want {
		t.Errorf("posted %q, want %s", posted, want)
	}
	wants(t, out, "Set workflows.fix.plan in the stack: the workflow has no plan.")
}
