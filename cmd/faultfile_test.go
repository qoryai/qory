package cmd_test

import (
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/qoryai/forager/event"
	"github.com/qoryai/forager/session"
	"github.com/qoryai/integrations/contracts"

	"github.com/qoryai/qory/cmd"
	"github.com/qoryai/qory/internal/suite"
)

// faultReason is the reason of the fault files of these tests.
const faultReason = "The checks script exited 2: install the test runner in the image of the stack."

// faultLine is line 1 of the push step's error for a fault file with faultReason.
const faultLine = "Fix the fault that the harness's core module reports: " + faultReason

// faultDid is line 2 of the push step's error for a fault file.
const faultDid = "\n  The harness left .qory/outbox/fault.json, so qory pushed nothing and stored no output."

// unreadLine is line 1 of the push step's error for a fault file that qory cannot read, with
// cause.
func unreadLine(cause string) string {
	return "Fix the fault file of the harness to match contracts/harness/v1/fault.schema.json. The harness left a fault file that qory cannot read: " + cause + "."
}

// leavesFault is an agent that commits a file, writes its pull-request output and leaves a
// fault file with content.
func leavesFault(t *testing.T, content string) func(string) {
	return func(dir string) {
		writeFile(t, filepath.Join(dir, "committed.txt"), "committed\n")
		commitAll(t, dir, "Add a file")
		writeFile(t, filepath.Join(dir, ".qory", "outbox", "fault.json"), content)
	}
}

// faultFile is a fault file of the module core with reason.
func faultFile(reason string) string { return `{"reason": "` + reason + `", "module": "core"}` }

// wantsNothingKept fails the test unless the run pushed nothing, stored no version, and its
// push step failed with the line want in its log and in qory run's output.
func wantsNothingKept(t *testing.T, p *pushRepo, r pushed, want string) {
	t.Helper()
	notPushed(t, p, r)
	if posts, _, _ := p.api.counts(); posts != 0 {
		t.Errorf("%d POST, want 0", posts)
	}
	if _, state := r.step(); state != event.StateFailed {
		t.Errorf("the push step ended %q, want failed\n%s", state, r.out)
	}
	wants(t, r.log(), "qory run: "+want+"\n")
	wants(t, r.out, "qory run: "+want+"\n")
}

// wantsFault fails the test unless the run closed once, with want as the close's fault: nil
// for a Close or a CloseWithOutputs.
func wantsFault(t *testing.T, r pushed, want *session.Fault) {
	t.Helper()
	switch {
	case len(r.faults) != 1:
		t.Errorf("%d closes, want 1", len(r.faults))
	case want == nil && r.faults[0] != nil:
		t.Errorf("the close has the fault %+v, want none", *r.faults[0])
	case want != nil && (r.faults[0] == nil || *r.faults[0] != *want):
		t.Errorf("the close has the fault %+v, want %+v", r.faults[0], *want)
	}
}

// TestARunWithNoFaultFileClosesWithNoFault is a session that commits and leaves no fault
// file: the run closes with no fault.
func TestARunWithNoFaultFileClosesWithNoFault(t *testing.T) {
	p := newPushRepo(t, "write")
	r := p.run(t, func(dir string) {
		writeFile(t, filepath.Join(dir, "committed.txt"), "committed\n")
		commitAll(t, dir, "Add a file")
	}, nil)
	r.wantsClose(t, event.StateSucceeded, 0)
	wantsFault(t, r, nil)
}

// TestAFaultFileAfterASessionThatSucceededEndsTheRunHarnessInvalid is a session that commits,
// writes its output and leaves a fault file: qory pushes nothing, stores no version, and the
// run closes failed with harness_invalid, exit 1, with the harness's reason in the push step's
// log and in qory run's output. TestAWriteRunPushesWhatTheAgentLeft is the same run with no
// fault file.
func TestAFaultFileAfterASessionThatSucceededEndsTheRunHarnessInvalid(t *testing.T) {
	p := newPushRepo(t, "write")
	r := p.run(t, leavesFault(t, faultFile(faultReason)), nil)
	r.wantsClose(t, event.StateFailed, 1)
	r.wantsReason(t, string(contracts.EndCodeHarnessInvalid))
	wantsFault(t, r, &session.Fault{Module: "core", From: "qory"})
	wantsNothingKept(t, p, r, faultLine+faultDid)
}

// TestAFaultFileAfterASessionThatFailedEndsTheRunHarnessInvalid is a session that fails with
// exit 3 and leaves a fault file: the run closes failed with harness_invalid and the session's
// exit code, and pushes nothing.
func TestAFaultFileAfterASessionThatFailedEndsTheRunHarnessInvalid(t *testing.T) {
	p := newPushRepo(t, "write")
	r := p.run(t, leavesFault(t, faultFile(faultReason)), func() (*session.Result, error) {
		return &session.Result{State: event.StateFailed, ExitCode: 3}, nil
	})
	r.wantsClose(t, event.StateFailed, 3)
	r.wantsReason(t, string(contracts.EndCodeHarnessInvalid))
	if got := r.closes[0].ExitCode; got != 3 {
		t.Errorf("the run closed with exit %d, want 3", got)
	}
	wantsNothingKept(t, p, r, faultLine+faultDid)
}

// TestAFaultFileKeepsTheEndOfASessionThatTimedOutOrWasCancelled is a session that timed out or
// was cancelled and left a fault file: the run closes as the session ended, and pushes and
// stores nothing.
func TestAFaultFileKeepsTheEndOfASessionThatTimedOutOrWasCancelled(t *testing.T) {
	for name, c := range map[string]struct {
		result *session.Result
		code   int
		reason string
	}{
		"timed out": {&session.Result{State: event.StateCancelled, TimedOut: true, ExitCode: 124}, 124, event.ReasonTimeout},
		"cancelled": {&session.Result{State: event.StateCancelled, Cancelled: true, ExitCode: 130}, 1, event.ReasonInterrupted},
	} {
		t.Run(name, func(t *testing.T) {
			p := newPushRepo(t, "write")
			r := p.run(t, leavesFault(t, faultFile(faultReason)), func() (*session.Result, error) { return c.result, nil })
			r.wantsClose(t, event.StateCancelled, c.code)
			r.wantsReason(t, c.reason)
			wantsFault(t, r, nil)
			wantsNothingKept(t, p, r, faultLine+faultDid)
		})
	}
}

// TestAFaultFileThatQoryCannotReadEndsTheRunHarnessInvalid is a session that leaves a fault
// file that breaks the contract, or that is no regular file: the run closes failed with
// harness_invalid, and pushes and stores nothing, with the cause in the step's line.
func TestAFaultFileThatQoryCannotReadEndsTheRunHarnessInvalid(t *testing.T) {
	outside := filepath.Join(tempDir(t), "fault.json")
	writeFile(t, outside, faultFile("From the host."))
	for name, c := range map[string]struct {
		leave func(t *testing.T, path string)
		cause string
	}{
		"not JSON":     {content("reason: x"), "the file is not JSON"},
		"no object":    {content(`["x"]`), "the file is not one JSON object"},
		"no reason":    {content(`{}`), "the file has no reason"},
		"other member": {content(`{"reason": "x", "module": "core", "fix": "y"}`), "the file has a member other than reason and module"},
		"no module":    {content(`{"reason": "x"}`), "the file has no module"},
		"empty":        {content(faultFile("")), "the reason is empty"},
		"too long":     {content(faultFile(strings.Repeat("a", 501))), "the reason has more than 500 characters"},
		"two lines":    {content(faultFile(`one\ntwo`)), "the reason is more than one line, or has a control character"},
		"a link": {func(t *testing.T, path string) {
			if err := os.Symlink(outside, path); err != nil {
				t.Fatal(err)
			}
		}, "the file is a link, or not a regular file"},
		"a folder": {func(t *testing.T, path string) {
			if err := os.MkdirAll(path, 0o755); err != nil {
				t.Fatal(err)
			}
		}, "the file is a link, or not a regular file"},
		"too big": {content(faultFile(strings.Repeat("a", 10<<20))), "the file has more than 10485760 bytes"},
	} {
		t.Run(name, func(t *testing.T) {
			p := newPushRepo(t, "write")
			r := p.run(t, func(dir string) {
				writeFile(t, filepath.Join(dir, "committed.txt"), "committed\n")
				commitAll(t, dir, "Add a file")
				c.leave(t, filepath.Join(dir, ".qory", "outbox", "fault.json"))
			}, nil)
			r.wantsClose(t, event.StateFailed, 1)
			r.wantsReason(t, string(contracts.EndCodeHarnessInvalid))
			wantsFault(t, r, nil)
			wantsNothingKept(t, p, r, unreadLine(c.cause)+faultDid)
			lacks(t, r.out, "From the host")
		})
	}
}

// content leaves a file with text at a path.
func content(text string) func(t *testing.T, path string) {
	return func(t *testing.T, path string) { writeFile(t, path, text) }
}

// TestTheReasonOfAFaultFileIsPrintable is a fault file whose module and reason have a
// right-to-left override, which the contract allows: the line shows each as a question mark.
func TestTheReasonOfAFaultFileIsPrintable(t *testing.T) {
	p := newPushRepo(t, "write")
	r := p.run(t, leavesFault(t, `{"reason": "Install the runner ‮ now.", "module": "co‮re"}`), nil)
	r.wantsReason(t, string(contracts.EndCodeHarnessInvalid))
	wants(t, r.out, "Fix the fault that the harness's co?re module reports: Install the runner ? now.\n")
	lacks(t, r.out, "‮")
}

// TestAFaultFileStartsNoLaterSession is a run of several sessions whose session 1 leaves a
// fault file: the run closes failed with harness_invalid after one join, with no next-session
// request.
func TestAFaultFileStartsNoLaterSession(t *testing.T) {
	p, requests := sharedPushRepo(t, laterAnswer(2, "claude", "example-provider-2", 30))
	joins := 0
	agent := leavesFault(t, faultFile(faultReason))
	r := p.run(t, func(dir string) {
		// A later session that joins does nothing, so the test fails at once and does not wait.
		joins++
		if joins == 1 {
			agent(dir)
		}
	}, numbered())
	r.wantsClose(t, event.StateFailed, 1)
	r.wantsReason(t, string(contracts.EndCodeHarnessInvalid))
	if joins != 1 || requests() != 0 {
		t.Errorf("%d joins and %d next-session requests, want 1 and 0", joins, requests())
	}
	notPushed(t, p, r)
}

// TestAFaultFileSkipsTheFullSuite is a run with the full suite whose session leaves a fault
// file: qory posts no verdict for the suite, prints no suite line, removes the suite's folder
// in .git, and the run closes harness_invalid. The same run with no fault file judges its
// suite, which did not run here, and closes harness_invalid with the suite's line.
func TestAFaultFileSkipsTheFullSuite(t *testing.T) {
	for name, fault := range map[string]bool{"fault file": true, "no fault file": false} {
		t.Run(name, func(t *testing.T) {
			p := newPushRepo(t, "write")
			t.Cleanup(cmd.SetFullSuite(true))
			verdicts := verdictAPI(p)
			work := writesAndCommits(t)
			if fault {
				work = leavesFault(t, faultFile(faultReason))
			}
			// The suite leaves its folder in .git, as its script does in the after step.
			var suiteFolder string
			agent := func(dir string) {
				work(dir)
				suiteFolder = filepath.Join(dir, ".git", "qory-suite")
				status := "ran 0\n"
				if fault {
					status = "skipped\n"
				}
				writeFile(t, filepath.Join(suiteFolder, "status"), status)
			}
			r := p.run(t, agent, nil)
			p.api.mu.Lock()
			posted := len(*verdicts)
			p.api.mu.Unlock()
			if _, err := os.Lstat(suiteFolder); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("the suite folder %s is still there: %v", suiteFolder, err)
			}
			r.wantsReason(t, string(contracts.EndCodeHarnessInvalid))
			if posted != 0 {
				t.Errorf("posted %q, want no verdict\n%s", *verdicts, r.out)
			}
			// Without the fault file, the suite is judged: its after step did not run.
			const suiteLine = "The full suite did not run: the run closed before the after step."
			if fault {
				lacks(t, r.out, suiteLine)
				return
			}
			wants(t, r.out, suiteLine)
		})
	}
}

// TestASuiteThatCannotRunUnderTheAgentsEscalateEndsTheRunHarnessInvalid is a session that
// commits and escalates, whose after step did not run: qory posts no verdict for the suite,
// pushes nothing, stores no version, and the run closes failed with harness_invalid, exit 1,
// as after a fault file, with the suite's line in the push step's log and in qory run's
// output.
func TestASuiteThatCannotRunUnderTheAgentsEscalateEndsTheRunHarnessInvalid(t *testing.T) {
	p := newPushRepo(t, "write")
	t.Cleanup(cmd.SetFullSuite(true))
	verdicts := verdictAPI(p)
	p.api.addRunVersion("verdict", "verdict.json", []byte(`{"verdict":"escalate","points":[{"text":"Pick one.","action":"answer","question":"q1"}]}`))
	r := p.run(t, writesAndCommits(t), nil)
	r.wantsClose(t, event.StateFailed, 1)
	r.wantsReason(t, string(contracts.EndCodeHarnessInvalid))
	p.api.mu.Lock()
	posted := slices.Clone(*verdicts)
	p.api.mu.Unlock()
	if len(posted) != 0 {
		t.Errorf("posted %q, want no verdict\n%s", posted, r.out)
	}
	wantsNothingKept(t, p, r, "The full suite did not run: the run closed before the after step.")
}

// TestAFaultFileRunsNoHookAtTheSessionsEnd is a run with a hook at the end of its workflow
// whose session leaves a fault file: the hook does not run, qory posts no verdict for it, and
// the run closes harness_invalid. The same run with no fault file runs the hook once.
func TestAFaultFileRunsNoHookAtTheSessionsEnd(t *testing.T) {
	for name, fault := range map[string]bool{"fault file": true, "no fault file": false} {
		t.Run(name, func(t *testing.T) {
			ran := 0
			p := hookRepo(t, func(string) int { ran++; return 1 })
			verdicts := verdictAPI(p)
			agent := writesAndCommits(t)
			if fault {
				agent = leavesFault(t, faultFile(faultReason))
			}
			r := p.run(t, agent, nil)
			p.api.mu.Lock()
			posted := len(*verdicts)
			p.api.mu.Unlock()
			if !fault {
				if ran != 1 || posted != 1 {
					t.Errorf("the hook ran %d times and %d verdicts were posted, want 1 and 1", ran, posted)
				}
				return
			}
			r.wantsReason(t, string(contracts.EndCodeHarnessInvalid))
			if ran != 0 || posted != 0 || stepIndex(r.steps, event.StepHost) >= 0 {
				t.Errorf("the hook ran %d times and %d verdicts were posted, want none\n%s", ran, posted, r.out)
			}
			wantsNothingKept(t, p, r, faultLine+faultDid)
		})
	}
}

// TestTheSuiteScriptSkipsAFaultFileThatQoryReads runs the after step's script of a session
// that commits and leaves a fault file, in a checkout whose qory.yaml sets a test command.
// In a run with outputs, whose fault file qory reads, the command does not run and the run
// closes harness_invalid. In a run with none, the fault file stops nothing: the command runs,
// the suite passes and the run closes succeeded.
func TestTheSuiteScriptSkipsAFaultFileThatQoryReads(t *testing.T) {
	t.Run("read", func(t *testing.T) {
		p := newPushRepo(t, "write")
		t.Cleanup(cmd.SetFullSuite(true))
		verdicts := verdictAPI(p)
		var spec session.SessionSpec
		p.mountsOf = func(s session.SessionSpec) { spec = s }
		var output []byte
		r := p.run(t, leavesFault(t, faultFile(faultReason)), func() (*session.Result, error) {
			if len(spec.After) == 0 {
				t.Fatal("the session has no after step")
			}
			var after *session.AfterResult
			after, output = runAfterStep(t, spec, suiteEnd{}, 2)
			return &session.Result{State: event.StateSucceeded, After: after}, nil
		})
		if strings.Contains(string(output), suite.HeadMarker) {
			t.Errorf("the suite's command ran:\n%s", output)
		}
		r.wantsReason(t, string(contracts.EndCodeHarnessInvalid))
		p.api.mu.Lock()
		defer p.api.mu.Unlock()
		if len(*verdicts) != 0 {
			t.Errorf("posted %q, want no verdict\n%s", *verdicts, r.out)
		}
	})
	t.Run("not read", func(t *testing.T) {
		api := newSuiteAPI(t, http.StatusCreated)
		out, err, closed := suiteRun(t, api, suiteEnd{fault: true})
		if err != nil || closed.State != event.StateSucceeded {
			t.Fatalf("%v, closed %+v\n%s", err, closed, out)
		}
		if posted := api.posted(); len(posted) != 0 {
			t.Errorf("posted %q, want nothing\n%s", posted, out)
		}
		wants(t, out, "the full suite passed, so qory posts no verdict")
	})
}

// TestASkippedStatusThatTheSuitesCommandWroteIsNoPassedSuite is a session that moved HEAD,
// whose after step exited 0 with the status file "skipped", as the suite's command can write
// it: HEAD is not the tested commit, so qory counts no skip and posts the changes-requested of
// a red suite that names the cause.
func TestASkippedStatusThatTheSuitesCommandWroteIsNoPassedSuite(t *testing.T) {
	api := newSuiteAPI(t, http.StatusCreated)
	t.Cleanup(cmd.SetGOOS("linux"))
	after := &session.AfterResult{Step: 2, State: event.StateSucceeded}
	out, err, closed := suiteRun(t, api, suiteEnd{after: after, status: "skipped\n"})
	if err != nil || closed.State != event.StateSucceeded {
		t.Fatalf("%v, closed %+v\n%s", err, closed, out)
	}
	want := `{"verdict":"changes-requested","points":[{"text":"The agents' tests changed the full suite's result, so Qory can't trust it.","action":"run_again","fix":"Run another round to have them fix it."}]}`
	if posted := api.posted(); len(posted) != 1 || posted[0] != want {
		t.Errorf("posted %q, want %s\n%s", posted, want, out)
	}
	wants(t, out, "The full suite's command wrote its status to .git/qory-suite, so qory could not trust the suite's result.")
	lacks(t, out, "The agents' tests changed the full suite's result")
}
