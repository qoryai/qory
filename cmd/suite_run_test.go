package cmd_test

import (
	"context"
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
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/qoryai/forager/event"
	"github.com/qoryai/forager/session"

	"github.com/qoryai/qory/cmd"
)

// suitePlan is the build plan of the work item. The suite's command comes from the checkout's
// qory.yaml, see [suiteCommands], not from the plan.
const suitePlan = "# Build plan\n"

// suiteTest is the test command that the checkout's qory.yaml sets: it exits with SUITE_EXIT.
const suiteTest = "exit ${SUITE_EXIT:-0}"

// suiteCommands is the commands section of a qory.yaml whose test command is suiteTest.
const suiteCommands = "commands:\n  test: " + `"` + suiteTest + `"` + "\n"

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

// posted are the posted verdicts.
func (a *suiteAPI) posted() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]string(nil), a.verdicts...)
}

// suiteEnd is what the fake session and its after step do.
type suiteEnd struct {
	// exit is the exit status of the suite's command.
	exit int
	// stay is whether the agent leaves HEAD where it started.
	stay bool
	// extensions are lines under harness.extensions in the checkout's qory.yaml, each
	// indented 4 spaces or more.
	extensions string
	// noFullSuite is whether the session runs no full suite: SetFullSuite(true) is left out.
	noFullSuite bool
	// commands is the commands section of the checkout's qory.yaml, suiteCommands when "",
	// and none when noCommands.
	commands   string
	noCommands bool
	// noPlan is whether the run's workflow sets no plan type.
	noPlan bool
	// after, when not nil, is the end of the after step in place of the script's.
	after *session.AfterResult
	// cutAfterStart runs the script, so the command starts, and then ends the step as this result
	// says, as the cap does for a command that never ends.
	cutAfterStart *session.AfterResult
	// events are lines that the run's events file has, after the after step's start and before its exit.
	events []string
	// seen is the after step's spec, zero for a run with none.
	seen *session.AfterSpec
	// fault is whether the agent leaves .qory/outbox/fault.json in the workspace.
	fault bool
	// status, when not "", is what the session writes to the status file of the suite's
	// script, as a suite's command can: use it with after, since the script clears the file.
	status string
}

// suiteRun runs qory run behind the fake wall in a checkout whose agent commits and ends. The after
// step runs on this machine as the script in spec.Command says, with the environment that Forager
// gives it, and the command it runs exits with exit. It returns the output and error of qory run,
// and the outcome the run closed with.
func suiteRun(t *testing.T, api *suiteAPI, e suiteEnd) (string, error, session.Outcome) {
	t.Helper()
	root := copyCheckout(t)
	file := filepath.Join(root, "qory.yaml")
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	commands := e.commands
	switch {
	case e.noCommands:
		commands = ""
	case commands == "":
		commands = suiteCommands
	}
	text := commands + string(data)
	if e.extensions != "" {
		text += "  extensions:\n" + e.extensions
	}
	writeFile(t, file, text)
	runGit(t, root, "commit", "--quiet", "--allow-empty", "-am", "commands")
	t.Chdir(root)
	runDir := t.TempDir()
	outcomes, _, restore := cmd.OpenNowhereWith(cmd.Nowhere{RunAPI: api.srv.URL + "/v1/runs/r1", Dir: runDir})
	t.Cleanup(restore)
	if !e.noFullSuite {
		t.Cleanup(cmd.SetFullSuite(true))
	}
	plan := "build-plan"
	if e.noPlan {
		plan = ""
	}
	t.Cleanup(cmd.SetPlan("fix", plan))
	t.Cleanup(cmd.SetJoinResult(func(spec session.SessionSpec) (*session.Result, error) {
		if spec.OnVariables != nil {
			spec.OnVariables(session.Applied{})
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
		return &session.Result{State: event.StateSucceeded}, nil
	}))
	t.Cleanup(cmd.SetRunAfter(func(ctx context.Context, spec session.AfterSpec) (*session.AfterResult, error) {
		if e.seen != nil {
			*e.seen = spec
		}
		after := e.after
		if after == nil {
			after = runAfter(t, spec, e)
			if e.cutAfterStart != nil {
				after = e.cutAfterStart
			}
		}
		if after.State == event.StateCancelled && after.Reason == "" {
			// Only a stop of qory run cancels the step with no reason.
			if err := syscall.Kill(os.Getpid(), syscall.SIGTERM); err != nil {
				t.Fatal(err)
			}
			<-ctx.Done()
		}
		lines := append([]string{afterLine("step_started", 3, "after")}, e.events...)
		lines = append(lines, afterLine("step_exited", 90, ""))
		writeFile(t, filepath.Join(runDir, "events.jsonl"), strings.Join(lines, "\n")+"\n")
		return after, nil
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

// runAfter runs spec.Command in the workspace as Forager's after step does, and returns its end.
func runAfter(t *testing.T, spec session.AfterSpec, e suiteEnd) *session.AfterResult {
	t.Helper()
	res, _ := runAfterStep(t, spec, e, 2)
	return res
}

// runAfterStep is runAfter for the after step number step, and returns the step's output
// too. As Forager does, the step succeeds on 0 and on spec.ResultExit.
func runAfterStep(t *testing.T, spec session.AfterSpec, e suiteEnd, step int) (*session.AfterResult, []byte) {
	t.Helper()
	home := filepath.Join(t.TempDir(), "home")
	if err := os.Mkdir(home, 0o500); err != nil {
		t.Fatal(err)
	}
	c := exec.Command(spec.Command[0], spec.Command[1:]...)
	c.Dir = spec.Dir
	c.Env = []string{
		"PATH=" + os.Getenv("PATH"), "HOME=" + home, "TMPDIR=" + t.TempDir(),
		"GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_TERMINAL_PROMPT=0",
		"GIT_CONFIG_COUNT=2", "GIT_CONFIG_KEY_0=core.hooksPath", "GIT_CONFIG_VALUE_0=/dev/null",
		"GIT_CONFIG_KEY_1=protocol.allow", "GIT_CONFIG_VALUE_1=never",
		fmt.Sprintf("SUITE_EXIT=%d", e.exit),
	}
	out, err := c.CombinedOutput()
	code := 0
	if ee, ok := err.(*exec.ExitError); ok {
		code = ee.ExitCode()
	} else if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	state := event.StateSucceeded
	if code != 0 && code != spec.ResultExit {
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

const changesRequested = `{"verdict":"changes-requested","points":[{"text":"The full suite failed: its command exited with status 1.","action":"run_again"}]}`

// TestARedSuiteAfterTheSessionPostsChangesRequestedAndTheRunSucceeds is qory run with a session that
// moved HEAD: the suite runs in the after step, is red, qory posts one changes-requested, and the
// run closes as its session did, succeeded, with exit status 0. The run does not end failed.
func TestARedSuiteAfterTheSessionPostsChangesRequestedAndTheRunSucceeds(t *testing.T) {
	api := newSuiteAPI(t, http.StatusCreated)
	var seen session.AfterSpec
	out, err, closed := suiteRun(t, api, suiteEnd{exit: 1, seen: &seen})
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if closed.State != event.StateSucceeded || closed.ExitCode != 0 {
		t.Errorf("the run closed %+v, want succeeded", closed)
	}
	if posted := api.posted(); len(posted) != 1 || posted[0] != changesRequested {
		t.Errorf("posted %q, want one changes-requested", posted)
	}
	if seen.Timeout != time.Hour {
		t.Errorf("Timeout = %v, want 60 minutes", seen.Timeout)
	}
	if len(seen.Command) < 5 || seen.Command[4] != suiteTest {
		t.Errorf("Command = %q, want the test command of qory.yaml and no result file", seen.Command)
	}
	wants(t, out, "the full suite failed on ")
}

// TestAGreenSuitePostsNothingAndTheRunSucceeds is the same run with a suite that exits 0, and
// one with an install command, which runs before the test command.
func TestAGreenSuitePostsNothingAndTheRunSucceeds(t *testing.T) {
	for name, c := range map[string]struct{ commands, after string }{
		"a test":             {"", suiteTest},
		"an install and one": {"commands:\n  install: \"true\"\n  test: " + `"` + suiteTest + `"` + "\n", "true && " + suiteTest},
	} {
		t.Run(name, func(t *testing.T) {
			api := newSuiteAPI(t, http.StatusCreated)
			var seen session.AfterSpec
			out, err, closed := suiteRun(t, api, suiteEnd{commands: c.commands, seen: &seen})
			if err != nil || closed.State != event.StateSucceeded {
				t.Fatalf("%v, closed %+v\n%s", err, closed, out)
			}
			if posted := api.posted(); len(posted) != 0 {
				t.Errorf("posted %q for a green suite", posted)
			}
			if len(seen.Command) < 5 || seen.Command[4] != c.after {
				t.Errorf("Command = %q, want the command %q", seen.Command, c.after)
			}
			wants(t, out, "the full suite passed, so qory posts no verdict")
		})
	}
}

// TestACheckoutWithNoTestCommandRunsNoSuite: a qory.yaml that sets no test command, also one
// that sets an install command alone, gives the session no after step, and qory posts nothing.
func TestACheckoutWithNoTestCommandRunsNoSuite(t *testing.T) {
	for name, e := range map[string]suiteEnd{
		"no commands":     {noCommands: true, exit: 1},
		"an install only": {commands: "commands:\n  install: \"true\"\n", exit: 1},
	} {
		t.Run(name, func(t *testing.T) {
			api := newSuiteAPI(t, http.StatusCreated)
			var seen session.AfterSpec
			e.seen = &seen
			out, err, closed := suiteRun(t, api, e)
			if err != nil || closed.State != event.StateSucceeded {
				t.Fatalf("%v, closed %+v\n%s", err, closed, out)
			}
			if len(seen.Command) != 0 || len(api.posted()) != 0 {
				t.Errorf("Command %q, posted %q", seen.Command, api.posted())
			}
		})
	}
}

// TestASessionWithNoCommitRunsNoSuiteWhenTheRunHasNoResult is qory run with a session
// that made no commit and a run with no suite result for the commit: HEAD is the start
// commit, so the suite does not run, qory posts nothing, and the run succeeds. The after
// step has no tested commit.
func TestASessionWithNoCommitRunsNoSuiteWhenTheRunHasNoResult(t *testing.T) {
	api := newSuiteAPI(t, http.StatusCreated)
	var seen session.AfterSpec
	end := suiteEnd{exit: 1, stay: true, seen: &seen}
	out, err, closed := suiteRun(t, api, end)
	if err != nil || closed.State != event.StateSucceeded {
		t.Fatalf("%v, closed %+v\n%s", err, closed, out)
	}
	if posted := api.posted(); len(posted) != 0 {
		t.Errorf("posted %q, want nothing", posted)
	}
	if len(seen.Command) != 10 || seen.Command[5] == "" || seen.Command[6] != "" {
		t.Errorf("Command = %q, want 10 words, the start commit and no tested commit", seen.Command)
	}
	wants(t, out, "the full suite did not run: HEAD has no new commit\n")
}

// TestARunWithFullSuiteFalseRunsNoSuite: with SetFullSuite(true) left out, the session has no
// after step.
func TestARunWithFullSuiteFalseRunsNoSuite(t *testing.T) {
	api := newSuiteAPI(t, http.StatusCreated)
	var seen session.AfterSpec
	out, err, closed := suiteRun(t, api, suiteEnd{exit: 1, noFullSuite: true, seen: &seen})
	if err != nil || closed.State != event.StateSucceeded {
		t.Fatalf("%v, closed %+v\n%s", err, closed, out)
	}
	if len(seen.Command) != 0 || len(api.posted()) != 0 {
		t.Errorf("Command %q, posted %q", seen.Command, api.posted())
	}
}

// TestARunWhoseVerdictCannotBePostedDoesNotEndPassed: the run API refuses the verdict of the red
// suite, so the run closes failed with exit status 1, and the output has the fix line first.
func TestARunWhoseVerdictCannotBePostedDoesNotEndPassed(t *testing.T) {
	api := newSuiteAPI(t, http.StatusNotFound)
	out, err, closed := suiteRun(t, api, suiteEnd{exit: 1})
	if closed.State != event.StateFailed || closed.ExitCode != 1 {
		t.Errorf("the run closed %+v, want failed with exit code 1", closed)
	}
	if err == nil || cmd.ExitCode(err) != 1 {
		t.Errorf("qory run returned %v, exit status %d, want 1", err, cmd.ExitCode(err))
	}
	wants(t, out, "qory could not post the suite's verdict.")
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
			var seen session.AfterSpec
			cut := &session.AfterResult{Step: 2, State: event.StateCancelled, Reason: event.ReasonTimeout, ExitCode: 143}
			out, err, closed := suiteRun(t, api, suiteEnd{extensions: c.extensions, cutAfterStart: cut, seen: &seen})
			if err != nil || closed.State != event.StateSucceeded {
				t.Fatalf("%v, closed %+v\n%s", err, closed, out)
			}
			if seen.Timeout != c.limit {
				t.Errorf("Timeout = %v, want %v", seen.Timeout, c.limit)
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
	out, err, closed := suiteRun(t, api, suiteEnd{exit: 1, events: events})
	if err != nil || closed.State != event.StateSucceeded {
		t.Fatalf("%v, closed %+v\n%s", err, closed, out)
	}
	want := `{"verdict":"changes-requested","points":[{"text":"Allow registry... and 1 more in the run's policy, or change the suite: it failed after the refusals.","action":"run_again","fix":"Refused connections: the run's Connections tab, Denied."}]}`
	if posted := api.posted(); len(posted) != 1 || posted[0] != want {
		t.Errorf("posted %q, want %s", posted, want)
	}
}

// TestTheCapBeforeTheCommandIsARedSuite: a step cut at the cap before the script wrote `ran`
// never started the command: qory posts changes-requested with the point "did not start", as
// for a red suite, and the run closes as its session did.
func TestTheCapBeforeTheCommandIsARedSuite(t *testing.T) {
	api := newSuiteAPI(t, http.StatusCreated)
	cut := &session.AfterResult{Step: 2, State: event.StateCancelled, Reason: event.ReasonTimeout, ExitCode: 143}
	out, err, closed := suiteRun(t, api, suiteEnd{after: cut})
	if err != nil || closed.State != event.StateSucceeded {
		t.Fatalf("%v, closed %+v\n%s", err, closed, out)
	}
	want := `{"verdict":"changes-requested","points":[{"text":"The full suite did not start: the after step used its 60 minutes before the command.","action":"run_again"}]}`
	if posted := api.posted(); len(posted) != 1 || posted[0] != want {
		t.Errorf("posted %q, want %s", posted, want)
	}
}

// TestTheCapBeforeTheCommandNamesTheRepositorysLimit: with command_limits_minutes.full_suite 7, the
// point for a step cut at the cap before the command says 7 minutes.
func TestTheCapBeforeTheCommandNamesTheRepositorysLimit(t *testing.T) {
	api := newSuiteAPI(t, http.StatusCreated)
	cut := &session.AfterResult{Step: 2, State: event.StateCancelled, Reason: event.ReasonTimeout, ExitCode: 143}
	var seen session.AfterSpec
	extensions := "    software-factory:\n      command_limits_minutes: {full_suite: 7}\n"
	out, err, closed := suiteRun(t, api, suiteEnd{after: cut, extensions: extensions, seen: &seen})
	if err != nil || closed.State != event.StateSucceeded {
		t.Fatalf("%v, closed %+v\n%s", err, closed, out)
	}
	if seen.Timeout != 7*time.Minute {
		t.Errorf("Timeout = %v, want 7 minutes", seen.Timeout)
	}
	want := `{"verdict":"changes-requested","points":[{"text":"The full suite did not start: the after step used its 7 minutes before the command.","action":"run_again"}]}`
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

// TestAFullSuiteThatCannotStartPostsNoVerdict: a script that ends before the command ran
// posts no verdict, and qory run prints the suite's line. A run with a push step ends as after
// a fault file, see TestASuiteThatCannotRunUnderTheAgentsEscalateEndsTheRunHarnessInvalid.
func TestAFullSuiteThatCannotStartPostsNoVerdict(t *testing.T) {
	api := newSuiteAPI(t, http.StatusCreated)
	t.Cleanup(cmd.SetGOOS("linux"))
	failed := &session.AfterResult{Step: 2, State: event.StateFailed, ExitCode: -1}
	out, _, _ := suiteRun(t, api, suiteEnd{after: failed})
	if posted := api.posted(); len(posted) != 0 {
		t.Errorf("posted %q, want nothing\n%s", posted, out)
	}
	wants(t, out, "The full suite's container did not start.")
}

// TestAWorkflowWithNoPlanTypeRunsTheSuite: the suite's command comes from qory.yaml, so a
// workflow that sets no plan type runs it as well.
func TestAWorkflowWithNoPlanTypeRunsTheSuite(t *testing.T) {
	api := newSuiteAPI(t, http.StatusCreated)
	out, err, closed := suiteRun(t, api, suiteEnd{noPlan: true, exit: 1})
	if err != nil || closed.State != event.StateSucceeded {
		t.Fatalf("%v, closed %+v\n%s", err, closed, out)
	}
	if posted := api.posted(); len(posted) != 1 || posted[0] != changesRequested {
		t.Errorf("posted %q, want one changes-requested", posted)
	}
}
