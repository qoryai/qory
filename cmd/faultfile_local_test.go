package cmd_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/qoryai/forager/event"
	"github.com/qoryai/forager/session"

	"github.com/qoryai/qory/cmd"
)

// faultLocalDid is line 2 of a local run's line for a fault file.
const faultLocalDid = "\n  The harness left .qory/outbox/fault.json, so qory pushed nothing.\n"

// TestALocalRunWithAFaultFilePushesNothingAndEndsHarnessInvalid is a local run with a submit
// program whose session commits, writes a hand-off and leaves a fault file, and ends with exit 0
// or 7: the commits come back to the checkout's branch, qory runs no push check, pushes nothing
// and starts no program, prints the harness's reason, exits 1 or 7, and the record closes the
// run failed with harness_invalid.
// TestALocalWriteRunWithAHandoffPushesThroughTheChecksThenRunsTheProgram is the same run with no
// fault file.
func TestALocalRunWithAFaultFilePushesNothingAndEndsHarnessInvalid(t *testing.T) {
	for name, c := range map[string]struct{ exit, want int }{"passed": {0, 1}, "failed": {7, 7}} {
		t.Run(name, func(t *testing.T) {
			root, bare, started := localProgramCheckout(t)
			calls := passingCheck(t)
			t.Cleanup(cmd.SetJoinResult(func(spec session.SessionSpec) (*session.Result, error) {
				if spec.OnVariables != nil {
					spec.OnVariables(session.Applied{})
				}
				handsOffText(t)(spec)
				writeFile(t, filepath.Join(spec.Dir, ".qory", "outbox", "fault.json"), faultFile(faultReason))
				return &session.Result{ExitCode: c.exit}, nil
			}))
			out, err := run(t, "run", "claude", "--", "-p", "hi")
			if got := cmd.ExitCode(err); got != c.want {
				t.Fatalf("the run ended with %v, exit %d, want %d\n%s", err, got, c.want, out)
			}
			branch := runBranchOf(t, out)
			if got := gitOutput(t, root, "log", "--format=%s", "main.."+branch); !strings.Contains(got, "Add a file") {
				t.Errorf("the branch %s has %q, want the session's commit", branch, got)
			}
			if got := gitOutput(t, root, "ls-tree", "-r", "--name-only", branch); strings.Contains(got, "fault.json") {
				t.Errorf("the branch %s has the fault file:\n%s", branch, got)
			}
			if got := pushedBranches(t, bare); got != "" || *calls != 0 || timesStarted(t, started) != 0 {
				t.Errorf("pushed %q after %d checks, and the program started %d times, want nothing", got, *calls, timesStarted(t, started))
			}
			wants(t, out, "qory run: "+faultLine+faultLocalDid)
			lacks(t, out, "Change request: ")
			if state, reason, _ := exitedOf(t, root); state != "failed" || reason != "harness_invalid" {
				t.Errorf("the record's run.exited is %s, %q, want failed, harness_invalid", state, reason)
			}
			// core is a path module of the checkout here, so it is the workspace's.
			if got := exitedFaultOf(t, root); got != `{"from":"workspace","module":"core"}` {
				t.Errorf("the record's run.exited has the fault %s, want core from workspace", got)
			}
		})
	}
}

// TestALocalRunWithAFaultFileKeepsTheEndOfASessionThatTimedOut is a local run with a submit
// program whose session timed out and left a fault file: the run closes cancelled with the
// reason timeout and exit 124, and qory pushes nothing and starts no program.
func TestALocalRunWithAFaultFileKeepsTheEndOfASessionThatTimedOut(t *testing.T) {
	root, bare, started := localProgramCheckout(t)
	calls := passingCheck(t)
	t.Cleanup(cmd.SetJoinResult(func(spec session.SessionSpec) (*session.Result, error) {
		if spec.OnVariables != nil {
			spec.OnVariables(session.Applied{})
		}
		handsOffText(t)(spec)
		writeFile(t, filepath.Join(spec.Dir, ".qory", "outbox", "fault.json"), faultFile(faultReason))
		return &session.Result{State: event.StateCancelled, TimedOut: true, ExitCode: 124}, nil
	}))
	out, err := run(t, "run", "claude", "--", "-p", "hi")
	if got := cmd.ExitCode(err); got != 124 {
		t.Fatalf("the run ended with %v, exit %d, want 124\n%s", err, got, out)
	}
	if got := pushedBranches(t, bare); got != "" || *calls != 0 || timesStarted(t, started) != 0 {
		t.Errorf("pushed %q after %d checks, and the program started %d times, want nothing", got, *calls, timesStarted(t, started))
	}
	wants(t, out, "qory run: "+faultLine+faultLocalDid)
	if state, reason, _ := exitedOf(t, root); state != "cancelled" || reason != "timeout" {
		t.Errorf("the record's run.exited is %s, %q, want cancelled, timeout", state, reason)
	}
	if got := exitedFaultOf(t, root); got != "" {
		t.Errorf("the record's run.exited has the fault %s, want none", got)
	}
}

// exitedFaultOf is the fault of the run.exited in the record of the one run of the checkout
// at root, as JSON, and "" for none.
func exitedFaultOf(t *testing.T, root string) string {
	t.Helper()
	runs, err := os.ReadDir(runsDir(t, root))
	if err != nil || len(runs) != 1 {
		t.Fatalf("the runs: %v, %v", runs, err)
	}
	b, err := os.ReadFile(filepath.Join(runsDir(t, root), runs[0].Name(), "session.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range strings.Split(string(b), "\n") {
		var ev struct {
			Type string `json:"type"`
			Data struct {
				Fault json.RawMessage `json:"fault"`
			} `json:"data"`
		}
		if json.Unmarshal([]byte(line), &ev) == nil && ev.Type == "dev.qory.run.exited" {
			return string(ev.Data.Fault)
		}
	}
	t.Fatalf("no run.exited in the record:\n%s", b)
	return ""
}
