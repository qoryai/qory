package cmd

import (
	"context"
	"errors"
	"os"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/qoryai/forager/event"
	"github.com/qoryai/forager/session"
	"github.com/qoryai/integrations/contracts"

	"github.com/qoryai/qory/internal/preparation"
	"github.com/qoryai/qory/internal/ui"
)

// endOf is what runEnded prints of res, without the marks, and the exit status it
// returns.
func endOf(res *session.Result, e runEnd) (said string, code int) {
	var out strings.Builder
	err := runEnded(ui.New(&out), res, e)
	said = strings.NewReplacer("✓ ", "", "✗ ", "").Replace(out.String())
	return said, ExitCode(err)
}

// TestRunEndedSaysTheOutcome is the last line of qory run for each way a run that
// started ends, and qory run's exit status: a run the gateway closed by its outcome and
// reason, Forager's reasons in qory's words and a starter's as it gave it with spaces
// for underscores, 0 when it completed and 1 otherwise; the time limit, cancelled, 124;
// a signal qory run got, cancelled, 1; and the runtime's own exit, which keeps its
// status unless the outcome its starter gave at that exit differs, said in a second
// line that the status follows. No line says "issuer", "succeeded" or a raw code.
func TestRunEndedSaysTheOutcome(t *testing.T) {
	if runQuiet.String() != "1m30s" {
		t.Errorf("the silence the gateway waits is %s, want 1m30s: three heartbeats of %s", runQuiet, runHeartbeat)
	}
	closed := func(state, reason string) *session.Result {
		return &session.Result{RunClosed: true, ClosedReason: reason, State: state, Reason: reason, ExitCode: -1}
	}
	starter := func(state, reason string) *session.Result {
		return &session.Result{RunClosed: true, ClosedReason: event.ReasonStopped, State: state, Reason: reason, ExitCode: -1}
	}
	for _, c := range []struct {
		name string
		res  *session.Result
		got  string
		want string
		code int
	}{
		{"a batch refused", closed("failed", event.ReasonBatchRefused), "",
			"the run failed: its events could not be recorded, and claude was stopped\n", 1},
		{"the session silent", closed("failed", event.ReasonSessionLost), "",
			"the run was lost: it lost contact with the gateway for 1m30s, and claude was stopped\n", 1},
		{"the gateway stopped", closed("failed", event.ReasonRunClosed), "",
			"the run failed: the gateway stopped during the run, and claude was stopped\n", 1},
		{"an expiry with no time", closed("cancelled", oldReasonCredentialExpired), "",
			"the run was cancelled: the run credential expired, and claude was stopped\n", 1},
		{"an expiry before the gateway gives its state", closed("failed", oldReasonCredentialExpired), "",
			"the run was cancelled: the run credential expired, and claude was stopped\n", 1},
		{"no answer to the check", closed("failed", oldReasonCredentialUnreachable), "",
			"the run failed: its run credential could not be checked, and claude was stopped\n", 1},
		{"no valid answer to the check", closed("failed", oldReasonCredentialInvalid), "",
			"the run failed: its run credential could not be checked, and claude was stopped\n", 1},
		{"every model key at its limit", closed("paused", event.ReasonModelKeyLimit), "",
			"the run was paused: every model key reached its limit, and claude was stopped\n", 1},
		{"stopped with no outcome", closed("cancelled", event.ReasonStopped), "",
			"the run was cancelled, with no outcome given, and claude was stopped\n", 1},
		{"stopped before the gateway gives its state", closed("failed", event.ReasonStopped), "",
			"the run was cancelled, with no outcome given, and claude was stopped\n", 1},
		{"the starter's success", starter("succeeded", "all_checks_passed"), "",
			"the run completed: all checks passed, and claude was stopped\n", 0},
		{"the starter's success, no reason", starter("succeeded", ""), "",
			"the run completed, and claude was stopped\n", 0},
		{"the starter's failure", starter("failed", "checks_failed"), "",
			"the run failed: checks failed, and claude was stopped\n", 1},
		{"the starter's cancel", starter("cancelled", "no_longer_needed"), "",
			"the run was cancelled: no longer needed, and claude was stopped\n", 1},
		{"the starter's cancel, no reason", starter("cancelled", ""), "",
			"the run was cancelled, and claude was stopped\n", 1},
		{"the time limit", &session.Result{TimedOut: true, State: "cancelled", Reason: event.ReasonTimeout, ExitCode: -1, Signal: "SIGTERM"}, "",
			"the run was cancelled: it reached the time limit of 5m0s, and claude was stopped\n", exitTimeout},
		{"qory run got SIGTERM", &session.Result{Cancelled: true, State: "cancelled", Reason: event.ReasonInterrupted, ExitCode: -1, Signal: "SIGTERM"}, "SIGTERM",
			"the run was cancelled: qory run got SIGTERM, and claude was stopped\n", 1},
		{"qory run got SIGINT, the runtime exited 0", &session.Result{Cancelled: true, State: "cancelled", Reason: event.ReasonInterrupted}, "SIGINT",
			"the run was cancelled: qory run got SIGINT, and claude was stopped\n", 1},
		// A signal that came after the session saw the runtime exit did not end the run:
		// the runtime's own line and the outcome say it.
		{"SIGINT after the exit 0", &session.Result{State: "succeeded"}, "SIGINT", "claude exited 0\n", 0},
		{"SIGINT after the exit 3", &session.Result{State: "failed", ExitCode: 3}, "SIGINT", "claude exited 3\n", 3},
		{"SIGINT after the exit 0, the starter's failure", &session.Result{State: "failed", Reason: "checks_failed"}, "SIGINT",
			"claude exited 0\nthe run failed: checks failed\n", 1},
		// A context that ended with no signal named: the runtime's own line, and the
		// outcome the session recorded, cancelled.
		{"cancelled, no signal named", &session.Result{Cancelled: true, State: "cancelled", Reason: event.ReasonInterrupted, ExitCode: -1, Signal: "SIGTERM"}, "",
			"claude ended on the signal SIGTERM\nthe run was cancelled\n", 1},
		{"cancelled, no signal named, the runtime exited 0", &session.Result{Cancelled: true, State: "cancelled", Reason: event.ReasonInterrupted}, "",
			"claude exited 0\nthe run was cancelled\n", 1},
		{"a kill from elsewhere", &session.Result{State: "failed", ExitCode: -1, Signal: "SIGKILL"}, "",
			"claude ended on the signal SIGKILL\n", 1},
		{"exit 0", &session.Result{State: "succeeded"}, "", "claude exited 0\n", 0},
		{"exit 3", &session.Result{State: "failed", ExitCode: 3}, "", "claude exited 3\n", 3},
		{"exit 0, the starter agrees", &session.Result{State: "succeeded", Reason: "all_checks_passed"}, "", "claude exited 0\n", 0},
		{"exit 3, the starter agrees", &session.Result{State: "failed", Reason: "checks_failed", ExitCode: 3}, "", "claude exited 3\n", 3},
		{"exit 0, the starter's failure", &session.Result{State: "failed", Reason: "checks_failed"}, "",
			"claude exited 0\nthe run failed: checks failed\n", 1},
		{"exit 0, the starter's failure, no reason", &session.Result{State: "failed"}, "",
			"claude exited 0\nthe run failed\n", 1},
		{"exit 0, the starter's cancel", &session.Result{State: "cancelled", Reason: "no_longer_needed"}, "",
			"claude exited 0\nthe run was cancelled: no longer needed\n", 1},
		{"exit 3, the starter's success", &session.Result{State: "succeeded", Reason: "all_checks_passed", ExitCode: 3}, "",
			"claude exited 3\nthe run completed: all checks passed\n", 0},
		{"exit 3, the starter's success, no reason", &session.Result{State: "succeeded", ExitCode: 3}, "",
			"claude exited 3\nthe run completed\n", 0},
		{"a kill, the starter's success", &session.Result{State: "succeeded", ExitCode: -1, Signal: "SIGKILL"}, "",
			"claude ended on the signal SIGKILL\nthe run completed\n", 0},
		{"exit 3, the starter's cancel", &session.Result{State: "cancelled", ExitCode: 3}, "",
			"claude exited 3\nthe run was cancelled\n", 1},
		{"a kill at the model key limit", &session.Result{State: "paused", Reason: event.ReasonModelKeyLimit, ExitCode: -1, Signal: "SIGTERM"}, "",
			"claude ended on the signal SIGTERM\nthe run was paused: every model key reached its limit\n", 1},
		{"exit 0 at the model key limit", &session.Result{State: "paused", Reason: event.ReasonModelKeyLimit}, "",
			"claude exited 0\nthe run was paused: every model key reached its limit\n", 1},
		// A model key the model provider rejected: the run pauses while another key is
		// usable, and fails when none is. Forager stopped the runtime, so the outcome
		// follows the runtime's line whatever its exit.
		{"a kill at a rejected key", &session.Result{State: "paused", Reason: reasonModelKeySwitch, ExitCode: -1, Signal: "SIGTERM"}, "",
			"claude ended on the signal SIGTERM\nthe run was paused: the model provider rejected a model key, and the run can continue on another key\n", 1},
		{"exit 0 at a rejected key", &session.Result{State: "paused", Reason: reasonModelKeySwitch}, "",
			"claude exited 0\nthe run was paused: the model provider rejected a model key, and the run can continue on another key\n", 1},
		{"a kill at every key rejected", &session.Result{State: "failed", Reason: reasonModelKeyUnauthorized, ExitCode: -1, Signal: "SIGTERM"}, "",
			"claude ended on the signal SIGTERM\nthe run failed: the model provider rejected every model key\n", 1},
		{"exit 3 at every key rejected", &session.Result{State: "failed", Reason: reasonModelKeyUnauthorized, ExitCode: 3}, "",
			"claude exited 3\nthe run failed: the model provider rejected every model key\n", 1},
		{"exit 0 at every key rejected", &session.Result{State: "failed", Reason: reasonModelKeyUnauthorized}, "",
			"claude exited 0\nthe run failed: the model provider rejected every model key\n", 1},
		{"a key rejected, closed paused", closed("paused", reasonModelKeySwitch), "",
			"the run was paused: the model provider rejected a model key, claude was stopped, and the run can continue on another key\n", 1},
		{"every key rejected, closed failed", closed("failed", reasonModelKeyUnauthorized), "",
			"the run failed: the model provider rejected every model key, and claude was stopped\n", 1},
	} {
		said, code := endOf(c.res, runEnd{runtime: "claude", timeout: 5 * time.Minute, got: c.got})
		if said != c.want || code != c.code {
			t.Errorf("%s: said %q, exit %d; want %q, exit %d", c.name, said, code, c.want, c.code)
		}
		for _, word := range []string{"issuer", "succeeded", "_", "ended by", "closed the run"} {
			if strings.Contains(said, word) {
				t.Errorf("%s: says %q: %q", c.name, word, said)
			}
		}
	}
}

// TestRunEndedSaysTheInactivityLimit is the last line of a run whose session the
// inactivity limit stopped: the fix first, then the limit, with no line of the runtime's
// exit; the exit status is the runtime's, or 1 for a signal and for a runtime that exited
// 0 at its stop signal. A run the gateway closed says the gateway's end.
func TestRunEndedSaysTheInactivityLimit(t *testing.T) {
	const line = "Find what the agent waited for in output.log of the run's record, or raise session.run.inactivity in forager.yaml. qory stopped the session because no agent made progress for 90 minutes.\n"
	for _, c := range []struct {
		name string
		res  *session.Result
		want string
		code int
	}{
		{"killed", &session.Result{Inactive: true, State: "failed", ExitCode: -1, Signal: "SIGTERM"}, line, 1},
		{"exit 143", &session.Result{Inactive: true, State: "failed", ExitCode: 143}, line, 143},
		{"exit 0", &session.Result{Inactive: true, State: "succeeded"}, line, 1},
		{"closed by the gateway", &session.Result{Inactive: true, RunClosed: true, ClosedReason: event.ReasonStopped, State: "cancelled", Reason: event.ReasonStopped, ExitCode: -1},
			"the run was cancelled, with no outcome given, and claude was stopped\n", 1},
	} {
		said, code := endOf(c.res, runEnd{runtime: "claude", timeout: 5 * time.Hour, inactivity: 90 * time.Minute})
		if said != c.want || code != c.code {
			t.Errorf("%s: said %q, exit %d; want %q, exit %d", c.name, said, code, c.want, c.code)
		}
	}
	if got := inactiveLine(90 * time.Second).Error(); !strings.HasSuffix(got, " for 1m30s.") {
		t.Errorf("a limit of 90 seconds is said as %q", got)
	}
}

// TestRunEndedMarksTheOutcome is the mark of each line: ✓ for a run that completed and
// for a runtime's exit 0, ✗ for every other end.
func TestRunEndedMarksTheOutcome(t *testing.T) {
	for _, c := range []struct {
		res  *session.Result
		want string
	}{
		{&session.Result{RunClosed: true, ClosedReason: event.ReasonStopped, State: "succeeded"}, "✓ the run completed, and claude was stopped\n"},
		{&session.Result{RunClosed: true, ClosedReason: event.ReasonStopped, State: "cancelled", Reason: event.ReasonStopped}, "✗ the run was cancelled, with no outcome given, and claude was stopped\n"},
		{&session.Result{State: "failed", Reason: "checks_failed"}, "✓ claude exited 0\n✗ the run failed: checks failed\n"},
		{&session.Result{State: "succeeded", ExitCode: 2}, "✗ claude exited 2\n✓ the run completed\n"},
		{&session.Result{State: "paused", Reason: event.ReasonModelKeyLimit}, "✓ claude exited 0\n✗ the run was paused: every model key reached its limit\n"},
		{&session.Result{State: "paused", Reason: reasonModelKeySwitch, ExitCode: 143},
			"✗ claude exited 143\n✗ the run was paused: the model provider rejected a model key, and the run can continue on another key\n"},
		{&session.Result{State: "failed", Reason: reasonModelKeyUnauthorized, ExitCode: 143},
			"✗ claude exited 143\n✗ the run failed: the model provider rejected every model key\n"},
		{&session.Result{RunClosed: true, ClosedReason: event.ReasonRunClosed, State: "paused", Reason: reasonModelKeySwitch},
			"✗ the run was paused: the model provider rejected a model key, claude was stopped, and the run can continue on another key\n"},
		{&session.Result{RunClosed: true, ClosedReason: event.ReasonRunClosed, State: "paused", Reason: event.ReasonModelKeyLimit},
			"✗ the run was paused: every model key reached its limit, and claude was stopped\n"},
	} {
		var out strings.Builder
		runEnded(ui.New(&out), c.res, runEnd{runtime: "claude"})
		if !strings.HasSuffix(out.String(), c.want) {
			t.Errorf("%+v: %q, want it to end with %q", c.res, out.String(), c.want)
		}
	}
}

// TestGatewayEndedResendSaysTheOutcome is qory run resend's one line of a run that had
// ended at the gateway: its outcome, and its reason in the words of qory run, or the
// starter's with spaces; a run whose end nothing records ends as the code of the
// gateway's 410 says, run_closed for a code Forager does not end a run with. No line
// says the gateway ended the run.
func TestGatewayEndedResendSaysTheOutcome(t *testing.T) {
	const tail = ", so no more of its events are taken; they stay in runs/x"
	for _, c := range []struct {
		res  session.ResendResult
		want string
	}{
		{session.ResendResult{RunClosed: true, ClosedReason: event.ReasonStopped, State: "cancelled", Reason: event.ReasonStopped}, "the run has ended (cancelled)" + tail},
		{session.ResendResult{RunClosed: true, ClosedReason: event.ReasonStopped, State: "failed", Reason: event.ReasonStopped}, "the run has ended (cancelled)" + tail},
		{session.ResendResult{RunClosed: true, ClosedReason: event.ReasonStopped, State: "succeeded", Reason: "all_checks_passed"}, "the run has ended (completed: all checks passed)" + tail},
		{session.ResendResult{RunClosed: true, ClosedReason: event.ReasonStopped, State: "failed"}, "the run has ended (failed)" + tail},
		{session.ResendResult{RunClosed: true, ClosedReason: event.ReasonSessionLost, State: "failed", Reason: event.ReasonSessionLost}, "the run has ended (lost: it lost contact with the gateway for 1m30s)" + tail},
		{session.ResendResult{RunClosed: true, ClosedReason: event.ReasonBatchRefused, State: "failed", Reason: event.ReasonBatchRefused}, "the run has ended (failed: its events could not be recorded)" + tail},
		{session.ResendResult{RunClosed: true, ClosedReason: oldReasonCredentialExpired, State: "failed", Reason: oldReasonCredentialExpired}, "the run has ended (cancelled: the run credential expired)" + tail},
		{session.ResendResult{RunClosed: true, ClosedReason: oldReasonCredentialUnreachable, State: "failed", Reason: oldReasonCredentialUnreachable}, "the run has ended (failed: its run credential could not be checked)" + tail},
		{session.ResendResult{RunClosed: true, ClosedReason: event.ReasonRunClosed, State: "succeeded"}, "the run has ended (completed)" + tail},
		{session.ResendResult{RunClosed: true, ClosedReason: event.ReasonRunClosed, State: "cancelled", Reason: event.ReasonTimeout}, "the run has ended (cancelled)" + tail},
		{session.ResendResult{RunClosed: true, ClosedReason: event.ReasonRunClosed, State: "failed", Reason: event.ReasonRunClosed}, "the run has ended (failed: the gateway stopped during the run)" + tail},
		{session.ResendResult{RunClosed: true, ClosedReason: event.ReasonRunClosed, State: "failed", Reason: "run_ended_at_issuer"}, "the run has ended (cancelled)" + tail},
		{session.ResendResult{RunClosed: true, ClosedReason: event.ReasonRunClosed, State: "failed", Reason: "issuer_unreachable"}, "the run has ended (failed: its run credential could not be checked)" + tail},
		{session.ResendResult{RunClosed: true, ClosedReason: event.ReasonRunClosed}, "the run has ended (failed: the gateway stopped during the run)" + tail},
		{session.ResendResult{RunClosed: true, ClosedReason: event.ReasonStopped}, "the run has ended (cancelled)" + tail},
		{session.ResendResult{RunClosed: true, ClosedReason: event.ReasonRunClosed, State: "cancelled", Reason: event.ReasonInterrupted}, "the run has ended (cancelled)" + tail},
		{session.ResendResult{RunClosed: true, ClosedReason: oldReasonCredentialExpired}, "the run has ended (cancelled: the run credential expired)" + tail},
		{session.ResendResult{RunClosed: true, ClosedReason: event.ReasonSessionLost}, "the run has ended (lost: it lost contact with the gateway for 1m30s)" + tail},
		{session.ResendResult{RunClosed: true, ClosedReason: event.ReasonRunClosed, State: "paused", Reason: event.ReasonModelKeyLimit}, "the run has ended (paused: every model key reached its limit)" + tail},
		{session.ResendResult{RunClosed: true, ClosedReason: event.ReasonRunClosed, State: "paused", Reason: reasonModelKeySwitch}, "the run has ended (paused: the model provider rejected a model key, and the run can continue on another key)" + tail},
		{session.ResendResult{RunClosed: true, ClosedReason: event.ReasonBatchRefused}, "the run has ended (failed: its events could not be recorded)" + tail},
		{session.ResendResult{RunClosed: true, ClosedReason: oldReasonCredentialInvalid}, "the run has ended (failed: its run credential could not be checked)" + tail},
		{session.ResendResult{RunClosed: true, ClosedReason: "another_code"}, "the run has ended (failed: the gateway stopped during the run)" + tail},
	} {
		got := gatewayEndedResend(c.res, "runs/x").Error()
		if got != c.want {
			t.Errorf("%+v: %q, want %q", c.res, got, c.want)
		}
		if strings.Contains(got, "the gateway ended the run") || strings.Contains(got, "issuer") {
			t.Errorf("%+v: %q", c.res, got)
		}
	}
}

// TestSignalContextNamesTheSignal is qory run's context, which ends at SIGTERM and says
// so, and says nothing before a signal or after one it no longer watches.
func TestSignalContextNamesTheSignal(t *testing.T) {
	ctx, again, got, stop := signalContext(context.Background())
	if got() != "" {
		t.Errorf("before a signal: %q", got())
	}
	if err := syscall.Kill(os.Getpid(), syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	select {
	case <-ctx.Done():
	case <-time.After(10 * time.Second):
		t.Fatal("SIGTERM did not end the context")
	}
	if got() != "SIGTERM" {
		t.Errorf("after SIGTERM: %q, want SIGTERM", got())
	}
	if again.Err() != nil {
		t.Error("one signal ended the context of a second")
	}
	if err := syscall.Kill(os.Getpid(), syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	select {
	case <-again.Done():
	case <-time.After(10 * time.Second):
		t.Fatal("a second SIGTERM did not end the context of a second")
	}
	stop()
	stop()
	ctx, _, got, stop = signalContext(context.Background())
	stop()
	if ctx.Err() == nil || got() != "" {
		t.Errorf("stopped with no signal: %v, %q", ctx.Err(), got())
	}
	if signalName(os.Interrupt) != "SIGINT" {
		t.Errorf("os.Interrupt is %q, want SIGINT", signalName(os.Interrupt))
	}
}

// TestRunEndedSaysTheEndTheGatewayRecordedAfterTheExit is a run with a gateway of its
// own that recorded the run's end after the runtime exited by itself: the runtime's line,
// then the outcome in the words qory run gives its reason, without "was stopped", and the
// exit status follows the outcome. An outcome that agrees with the exit adds no line, and
// the gateway's end is said in place of the outcome the session gives, never beside it:
// one outcome line at most. Forager's own line of the end is left out exactly when qory
// says it.
func TestRunEndedSaysTheEndTheGatewayRecordedAfterTheExit(t *testing.T) {
	gw := func(state, reason string) *gatewayEnd {
		return &gatewayEnd{state: state, reason: reason, code: reason}
	}
	for _, c := range []struct {
		name    string
		res     *session.Result
		gateway *gatewayEnd
		want    string
		code    int
	}{
		{"silent after exit 0", &session.Result{State: "succeeded"}, gw("failed", event.ReasonSessionLost),
			"claude exited 0\nthe run was lost: it lost contact with the gateway for 1m30s\n", 1},
		{"silent after exit 3", &session.Result{State: "failed", ExitCode: 3}, gw("failed", event.ReasonSessionLost),
			"claude exited 3\nthe run was lost: it lost contact with the gateway for 1m30s\n", 1},
		{"a batch refused after exit 0", &session.Result{State: "succeeded"}, gw("failed", event.ReasonBatchRefused),
			"claude exited 0\nthe run failed: its events could not be recorded\n", 1},
		{"a reason with no words", &session.Result{State: "succeeded"}, gw("cancelled", oldReasonQuiet),
			"claude exited 0\nthe run was cancelled\n", 1},
		{"interrupted, with no words", &session.Result{State: "succeeded"}, gw("cancelled", event.ReasonInterrupted),
			"claude exited 0\nthe run was cancelled\n", 1},
		{"no state: the code's outcome", &session.Result{State: "succeeded"}, &gatewayEnd{code: event.ReasonSessionLost},
			"claude exited 0\nthe run was lost: it lost contact with the gateway for 1m30s\n", 1},
		{"agrees: failed after exit 3", &session.Result{State: "failed", ExitCode: 3}, gw("failed", event.ReasonBatchRefused),
			"claude exited 3\n", 3},
		{"agrees: completed after exit 0", &session.Result{State: "succeeded"}, gw("succeeded", ""),
			"claude exited 0\n", 0},
		{"the gateway's end in place of the starter's", &session.Result{State: "failed", Reason: "checks_failed"}, gw("failed", event.ReasonSessionLost),
			"claude exited 0\nthe run was lost: it lost contact with the gateway for 1m30s\n", 1},
		{"the gateway's agreeing end in place of the starter's", &session.Result{State: "cancelled", Reason: "no_longer_needed", ExitCode: 3}, gw("failed", event.ReasonBatchRefused),
			"claude exited 3\n", 3},
	} {
		e := runEnd{runtime: "claude", gateway: c.gateway}
		said, code := endOf(c.res, e)
		if said != c.want || code != c.code {
			t.Errorf("%s: said %q, exit %d; want %q, exit %d", c.name, said, code, c.want, c.code)
		}
		if n := strings.Count(said, "the run "); n > 1 {
			t.Errorf("%s: %d outcome lines", c.name, n)
		}
		if strings.Contains(said, "was stopped") {
			t.Errorf("%s: says the runtime was stopped: %q", c.name, said)
		}
		if got, want := e.saysOutcome(c.res), strings.Contains(c.want, "the run "); got != want {
			t.Errorf("%s: saysOutcome %v, want %v", c.name, got, want)
		}
	}
	// A run the session saw closed, timed out, or that qory run's signal stopped says
	// its end in its own line: no outcome line follows the runtime's.
	for _, res := range []*session.Result{
		{RunClosed: true, ClosedReason: event.ReasonSessionLost, State: "failed", Reason: event.ReasonSessionLost},
		{TimedOut: true, State: "cancelled", Reason: event.ReasonTimeout},
	} {
		if (runEnd{gateway: gw("failed", event.ReasonSessionLost)}).saysOutcome(res) {
			t.Errorf("%+v: says an outcome after the runtime's line", res)
		}
	}
	if (runEnd{got: "SIGINT", gateway: gw("failed", event.ReasonSessionLost)}).saysOutcome(&session.Result{Cancelled: true, State: "succeeded"}) {
		t.Error("a signal qory run got: says an outcome after the runtime's line")
	}
	// A signal that came after the runtime exited leaves the gateway's end to be said.
	if !(runEnd{got: "SIGINT", gateway: gw("failed", event.ReasonSessionLost)}).saysOutcome(&session.Result{State: "succeeded"}) {
		t.Error("a signal after the exit: says no outcome after the runtime's line")
	}
}

// TestEndsAsSaysTheResendsEnd is the end qory run resend says it recorded: the outcome's
// word, and a reason only when there is one.
func TestEndsAsSaysTheResendsEnd(t *testing.T) {
	for _, c := range []struct{ state, reason, want string }{
		{"failed", event.ReasonGatewayLost, "lost: its end was never recorded"},
		{"", "", "lost: its end was never recorded"},
		{"cancelled", "", "cancelled"},
		{"succeeded", "", "completed"},
		{"failed", "checks_failed", "failed: checks failed"},
		{"cancelled", event.ReasonStopped, "cancelled"},
		{"cancelled", event.ReasonInterrupted, "cancelled"},
		{"paused", event.ReasonModelKeyLimit, "paused: every model key reached its limit"},
		{"paused", "", "paused: every model key reached its limit"},
		{"paused", reasonModelKeySwitch, "paused: the model provider rejected a model key, and the run can continue on another key"},
		{"failed", reasonModelKeyUnauthorized, "failed: the model provider rejected every model key"},
	} {
		if got := endsAs(c.state, c.reason); got != c.want {
			t.Errorf("%q, %q: %q, want %q", c.state, c.reason, got, c.want)
		}
	}
}

// endsWithin reports whether ctx ends within d.
func endsWithin(ctx context.Context, d time.Duration) bool {
	select {
	case <-ctx.Done():
		return true
	case <-time.After(d):
		return false
	}
}

// TestPushContext is the bound of the push step for each way a session stops, with bounds
// short enough for a test: a limit not reached ends the step, a spent limit leaves
// afterLimit, a signal leaves afterSignal and cuts a longer time to it, and a second signal
// ends the step at once.
func TestPushContext(t *testing.T) {
	const (
		afterLimit  = time.Hour
		afterSignal = 200 * time.Millisecond
		short       = 50 * time.Millisecond
		sure        = 10 * time.Second
	)
	signalled, signal := context.WithCancel(context.Background())
	signal()
	var none time.Time
	alive := context.Background()
	start := func(t *testing.T, ctx, again context.Context, limit time.Time) context.Context {
		push, done := pushContext(ctx, again, limit, afterLimit, afterSignal)
		t.Cleanup(done)
		return push
	}
	endsAfterShort := func(t *testing.T, push context.Context) {
		t.Helper()
		if endsWithin(push, short) {
			t.Error("the step ended at once")
		}
		if !endsWithin(push, sure) {
			t.Error("the step did not end")
		}
	}

	t.Run("no limit and no stop", func(t *testing.T) {
		if endsWithin(start(t, alive, alive, none), 2*afterSignal) {
			t.Error("the step ended with no stop")
		}
	})
	t.Run("a limit ahead", func(t *testing.T) {
		push, done := pushContext(alive, alive, time.Now().Add(3*afterSignal), afterSignal, afterSignal)
		defer done()
		if endsWithin(push, 2*afterSignal) {
			t.Error("the step ended before the limit")
		}
		if !endsWithin(push, sure) {
			t.Error("the step did not end at the limit")
		}
	})
	t.Run("a spent limit", func(t *testing.T) {
		push, done := pushContext(alive, alive, time.Now().Add(-time.Hour), afterSignal, time.Hour)
		defer done()
		endsAfterShort(t, push)
	})
	t.Run("less of the limit left than the time after it", func(t *testing.T) {
		if endsWithin(start(t, alive, alive, time.Now().Add(short)), 3*short) {
			t.Error("the step ended at the limit")
		}
	})
	t.Run("a signal before the step", func(t *testing.T) {
		endsAfterShort(t, start(t, signalled, alive, none))
	})
	t.Run("a signal during the step", func(t *testing.T) {
		ctx, stop := context.WithCancel(alive)
		defer stop()
		push := start(t, ctx, alive, time.Now().Add(time.Hour))
		stop()
		endsAfterShort(t, push)
	})
	t.Run("a signal after a spent limit cuts the time", func(t *testing.T) {
		ctx, stop := context.WithCancel(alive)
		defer stop()
		push := start(t, ctx, alive, time.Now().Add(-time.Hour))
		stop()
		endsAfterShort(t, push)
	})
	t.Run("a signal does not lengthen the time left", func(t *testing.T) {
		ctx, stop := context.WithCancel(alive)
		defer stop()
		push, done := pushContext(ctx, alive, time.Now().Add(-time.Hour), short, time.Hour)
		defer done()
		stop()
		if !endsWithin(push, sure) {
			t.Error("the signal lengthened the time left")
		}
	})
	t.Run("a second signal", func(t *testing.T) {
		again, second := context.WithCancel(alive)
		push := start(t, signalled, again, none)
		second()
		if !endsWithin(push, short) {
			t.Error("the step did not end at once")
		}
	})
	t.Run("a second signal after a spent limit", func(t *testing.T) {
		again, second := context.WithCancel(alive)
		push := start(t, alive, again, time.Now().Add(-time.Hour))
		second()
		if !endsWithin(push, short) {
			t.Error("the step did not end at once")
		}
	})
}

// TestPushEndingOutcome is the close of a run for each end of its session and its step.
func TestPushEndingOutcome(t *testing.T) {
	succeeded := session.Outcome{State: event.StateSucceeded}
	timedOut := session.Outcome{State: event.StateCancelled, Reason: event.ReasonTimeout, ExitCode: exitTimeout}
	failed := session.Outcome{State: event.StateFailed, ExitCode: 3}
	paused := session.Outcome{State: event.StatePaused, Reason: event.ReasonModelKeyLimit, ExitCode: 143}
	refused := &exitError{code: 2}
	for _, c := range []struct {
		name   string
		ending pushEnding
		want   session.Outcome
	}{
		{"failed step, succeeded session", pushEnding{session: succeeded}, session.Outcome{State: event.StateFailed, ExitCode: 2}},
		{"step at the time limit", pushEnding{session: succeeded, cut: true}, timedOut},
		{"step cut after a signal", pushEnding{session: succeeded, cut: true, stopped: true}, session.Outcome{State: event.StateCancelled, Reason: event.ReasonInterrupted, ExitCode: -1}},
		{"failed step, failed session", pushEnding{session: failed}, failed},
		{"cut step, failed session", pushEnding{session: failed, cut: true}, failed},
		{"cut step, timed out session", pushEnding{session: timedOut, cut: true, stopped: true}, timedOut},
		{"failed step, paused session", pushEnding{session: paused}, paused},
		{"cut step, paused session", pushEnding{session: paused, cut: true, stopped: true}, paused},
	} {
		if got := c.ending.outcome(refused); got != c.want {
			t.Errorf("%s: %+v, want %+v", c.name, got, c.want)
		}
	}
}

// TestPushEndingOutcomeOfAMovedBranch is the close of a run whose push step was refused because the
// branch moved: failed with push_head_changed after a session that succeeded, failed or timed out,
// with the session's exit code for the last two, also when the run's time limit cut the step after
// the refusal. A session that was interrupted, cancelled or paused keeps its end, and a stop that
// landed after the refusal wins. A time limit that cuts a step with no refusal still closes a
// passed session cancelled with the reason timeout.
func TestPushEndingOutcomeOfAMovedBranch(t *testing.T) {
	succeeded := session.Outcome{State: event.StateSucceeded}
	timedOut := session.Outcome{State: event.StateCancelled, Reason: event.ReasonTimeout, ExitCode: exitTimeout}
	failed := session.Outcome{State: event.StateFailed, ExitCode: 3}
	interrupted := session.Outcome{State: event.StateCancelled, Reason: event.ReasonInterrupted, ExitCode: 130}
	closed := session.Outcome{State: event.StateCancelled, Reason: "stopped", ExitCode: 1}
	paused := session.Outcome{State: event.StatePaused, Reason: event.ReasonModelKeyLimit, ExitCode: 143}
	moved := &preparation.HeadChanged{Branch: "qory/w1", Head: strings.Repeat("a", 40), Expected: strings.Repeat("b", 40)}
	code := string(contracts.EndCodePushHeadChanged)
	for _, c := range []struct {
		name   string
		ending pushEnding
		want   session.Outcome
	}{
		{"succeeded session", pushEnding{session: succeeded}, session.Outcome{State: event.StateFailed, ExitCode: 1, Reason: code}},
		{"failed session", pushEnding{session: failed}, session.Outcome{State: event.StateFailed, ExitCode: 3, Reason: code}},
		{"timed out session", pushEnding{session: timedOut}, session.Outcome{State: event.StateFailed, ExitCode: exitTimeout, Reason: code}},
		{"interrupted session", pushEnding{session: interrupted}, interrupted},
		{"session that a stop closed", pushEnding{session: closed}, closed},
		{"paused session", pushEnding{session: paused}, paused},
		{"time limit after the refusal, succeeded session", pushEnding{session: succeeded, cut: true}, session.Outcome{State: event.StateFailed, ExitCode: 1, Reason: code}},
		{"time limit after the refusal, failed session", pushEnding{session: failed, cut: true}, session.Outcome{State: event.StateFailed, ExitCode: 3, Reason: code}},
		{"time limit after the refusal, timed out session", pushEnding{session: timedOut, cut: true}, session.Outcome{State: event.StateFailed, ExitCode: exitTimeout, Reason: code}},
		{"stop after the refusal, succeeded session", pushEnding{session: succeeded, cut: true, stopped: true}, session.Outcome{State: event.StateCancelled, Reason: event.ReasonInterrupted, ExitCode: -1}},
		{"stop after the refusal, failed session", pushEnding{session: failed, cut: true, stopped: true}, failed},
		{"stop after the refusal, timed out session", pushEnding{session: timedOut, cut: true, stopped: true}, timedOut},
	} {
		if got := c.ending.outcome(moved); got != c.want {
			t.Errorf("%s: %+v, want %+v", c.name, got, c.want)
		}
	}
}

// TestCopyEndingOutcome is the close of a run for each end of its session and its copy step. A
// run in a copy has no time limit past its session, and it exits 1 when its work does not come
// back. A run the gateway closed takes no such close: see TestARunsEndWithAFailedCopyStep.
func TestCopyEndingOutcome(t *testing.T) {
	succeeded := session.Outcome{State: event.StateSucceeded}
	failed := session.Outcome{State: event.StateFailed, ExitCode: 3}
	timedOut := session.Outcome{State: event.StateCancelled, Reason: event.ReasonTimeout, ExitCode: exitTimeout}
	cancelled := session.Outcome{State: event.StateCancelled, Reason: event.ReasonInterrupted, ExitCode: 130}
	interrupted := session.Outcome{State: event.StateCancelled, Reason: event.ReasonInterrupted, ExitCode: -1}
	for _, c := range []struct {
		name   string
		ending pushEnding
		code   int
		want   session.Outcome
	}{
		{"the step exits 128", pushEnding{session: succeeded}, 128, session.Outcome{State: event.StateFailed, ExitCode: 128}},
		{"the step has no exit code", pushEnding{session: succeeded}, -1, session.Outcome{State: event.StateFailed, ExitCode: -1}},
		{"a signal cuts the step", pushEnding{session: succeeded, cut: true, stopped: true}, -1, interrupted},
		{"the agent failed", pushEnding{session: failed}, 128, failed},
		{"the agent timed out", pushEnding{session: timedOut, cut: true, stopped: true}, -1, timedOut},
		{"the agent was cancelled", pushEnding{session: cancelled, cut: true, stopped: true}, -1, cancelled},
	} {
		if got := c.ending.copyOutcome(c.code); got != c.want {
			t.Errorf("%s: %+v, want %+v", c.name, got, c.want)
		}
	}
}

// TestACutLineAndTheCloseReadOneStop is a time limit that cuts a copy step and a signal that comes
// after the step's line: the close has the reason of the line, and a run with no line reads the
// stop as it closes.
func TestACutLineAndTheCloseReadOneStop(t *testing.T) {
	succeeded := session.Outcome{State: event.StateSucceeded}
	signal := stopRead{stopped: true, got: "SIGTERM"}
	e := pushEnding{session: succeeded, limit: time.Hour, cut: true}
	line := e.cutLine(stopRead{}, 0)
	e.settle(signal)
	if want := "the run reached its time limit of 1h0m0s"; line != want || e.cutBy() != want {
		t.Errorf("the line is %q and then %q, want %q", line, e.cutBy(), want)
	}
	if got := e.copyOutcome(-1); got.Reason != event.ReasonTimeout || got.ExitCode != exitTimeout {
		t.Errorf("the close is %+v, want the time limit", got)
	}

	e = pushEnding{session: succeeded, limit: time.Hour, cut: true}
	e.settle(signal)
	if got := e.copyOutcome(-1); got.Reason != event.ReasonInterrupted || got.ExitCode != -1 {
		t.Errorf("with no line the close is %+v, want the signal", got)
	}
}

// TestPushEndingLines is the line of a cut step, with and without a push that landed, and
// the exit status of each end.
func TestPushEndingLines(t *testing.T) {
	succeeded := session.Outcome{State: event.StateSucceeded}
	failed := session.Outcome{State: event.StateFailed, ExitCode: 3}
	timedOut := session.Outcome{State: event.StateCancelled, Reason: event.ReasonTimeout, ExitCode: exitTimeout}
	sessionEnd := reported(&exitError{code: 3})
	for _, c := range []struct {
		name   string
		ending pushEnding
		cause  string
		code   int
	}{
		{"second signal", pushEnding{session: succeeded, cut: true, stopped: true, again: true, got: "SIGTERM"}, "qory run got a second signal", 1},
		{"first signal", pushEnding{session: succeeded, cut: true, stopped: true, got: "SIGTERM"}, "qory run got SIGTERM, and the step reached its limit of 15s", 1},
		{"run's limit", pushEnding{session: succeeded, cut: true, limit: time.Hour}, "the run reached its time limit of 1h0m0s", exitTimeout},
		{"a failed session at the run's limit", pushEnding{session: failed, cut: true, limit: time.Hour}, "the run reached its time limit of 1h0m0s", 3},
		{"after a timeout", pushEnding{session: timedOut, cut: true, limit: time.Hour}, "the step reached its limit of 2m0s", 3},
	} {
		var out strings.Builder
		err := c.ending.ended(ui.New(&out), func(string) {}, errors.New("cut"), &preparation.WorkBranch{}, sessionEnd)
		if got := out.String(); !strings.Contains(got, c.cause+" during the push step") {
			t.Errorf("%s: %q, want %q", c.name, got, c.cause)
		}
		if got := ExitCode(err); got != c.code {
			t.Errorf("%s: exit %d, want %d", c.name, got, c.code)
		}
	}
}

// TestPushEndingPrintsTheRefusalOfAMovedBranchAfterACut is a run whose push step the head check
// refused because the branch moved, and whose time limit then cut the step: the run closes failed
// with push_head_changed and prints the refusal, as a step with no cut does, not the line of a cut
// step. A stop after the refusal keeps the cut line, and a cut with no refusal prints it too.
func TestPushEndingPrintsTheRefusalOfAMovedBranchAfterACut(t *testing.T) {
	succeeded := session.Outcome{State: event.StateSucceeded}
	failed := session.Outcome{State: event.StateFailed, ExitCode: 3}
	timedOut := session.Outcome{State: event.StateCancelled, Reason: event.ReasonTimeout, ExitCode: exitTimeout}
	moved := &preparation.HeadChanged{Branch: "qory/w1", System: "git.example.com", Path: "acme/shop", Head: strings.Repeat("a", 40), Expected: strings.Repeat("b", 40)}
	refusal := "Set the branch to the expected commit or delete it; its head is not that commit.\n" +
		"  Branch qory/w1. Repository git.example.com/acme/shop. Head: " + strings.Repeat("a", 40) + ". Expected: " + strings.Repeat("b", 40) + ", the start commit. qory did not push.\n" +
		"  Setting the branch to that commit or deleting it loses the commits on it that no version has."
	cutLine := "✗ take the work item in again in Qory Apiary: the run reached its time limit of 1h0m0s during the push step, and the run's commits may not have reached the branch; the code is used\n"
	for _, c := range []struct {
		name    string
		ending  pushEnding
		err     error
		said    string // what the refusal line printed, "" for none
		printed string // what the terminal got from the cut line
		code    int
	}{
		{"cut after the refusal, succeeded session", pushEnding{session: succeeded, cut: true, limit: time.Hour}, moved, refusal, "", 1},
		{"cut after the refusal, failed session", pushEnding{session: failed, cut: true, limit: time.Hour}, moved, refusal, "", 3},
		{"cut after the refusal, timed out session", pushEnding{session: timedOut, cut: true, limit: time.Hour}, moved, refusal, "", 3},
		{"stop after the refusal, succeeded session", pushEnding{session: succeeded, cut: true, stopped: true, got: "SIGTERM", limit: time.Hour}, moved, "", "✗ take the work item in again in Qory Apiary: qory run got SIGTERM, and the step reached its limit of 15s during the push step, and the run's commits may not have reached the branch; the code is used\n", 1},
		{"cut with no refusal, succeeded session", pushEnding{session: succeeded, cut: true, limit: time.Hour}, errors.New("cut"), "", cutLine, exitTimeout},
		{"no cut, succeeded session", pushEnding{session: succeeded}, moved, refusal, "", 1},
	} {
		var out strings.Builder
		var said string
		err := c.ending.ended(ui.New(&out), func(line string) { said += line }, c.err, &preparation.WorkBranch{}, reported(&exitError{code: 3}))
		if said != c.said {
			t.Errorf("%s: said %q, want %q", c.name, said, c.said)
		}
		if got := out.String(); got != c.printed {
			t.Errorf("%s: printed %q, want %q", c.name, got, c.printed)
		}
		if got := ExitCode(err); got != c.code {
			t.Errorf("%s: exit %d, want %d", c.name, got, c.code)
		}
	}
}

// TestFailedEnd is the one text of a run that did not succeed.
func TestFailedEnd(t *testing.T) {
	for out, want := range map[session.Outcome]string{
		{State: event.StateSucceeded}:                                  "",
		{State: event.StateFailed, ExitCode: 3}:                        "The run ended failed: exit 3.",
		{State: event.StateCancelled, Reason: event.ReasonTimeout}:     "The run ended cancelled: timeout.",
		{State: event.StateCancelled, Reason: event.ReasonInterrupted}: "The run ended cancelled: interrupted.",
		{State: event.StatePaused, Reason: event.ReasonModelKeyLimit}:  "The run ended paused: model_key_limit.",
	} {
		if got := failedEnd(out); got != want {
			t.Errorf("%+v: %q, want %q", out, got, want)
		}
	}
}

// TestThePushHasTwoMinutesPastTheLimit is the time past a run's time limit that the push step
// has, and a first signal during that time: it leaves at most 15 seconds.
func TestThePushHasTwoMinutesPastTheLimit(t *testing.T) {
	if pushTimes.limit != 2*time.Minute {
		t.Errorf("the time past the limit is %s, want 2m0s", pushTimes.limit)
	}
	signalled, signal := context.WithCancel(context.Background())
	defer signal()
	push, done := pushContext(signalled, context.Background(), time.Now().Add(-time.Hour), pushTimes.limit, pushTimes.signal)
	defer done()
	if endsWithin(push, time.Second) {
		t.Fatal("the step past the limit ended at once")
	}
	started := time.Now()
	signal()
	if !endsWithin(push, 16*time.Second) {
		t.Fatal("the step did not end within 15 seconds of the signal")
	}
	if took := time.Since(started); took < 14*time.Second {
		t.Errorf("the step ended %s after the signal, want 15s", took)
	}
}

// TestSessionOutcome is the outcome qory closes a run with for each end of its one
// session: a session paused at the model key limit closes the run paused with
// model_key_limit, one paused at a rejected model key paused with model_key_switch, one
// failed at every model key rejected failed with model_key_unauthorized, and one stopped
// at the inactivity limit failed with no reason, also when the runtime exited 0 at its
// stop signal, each with the runtime's exit code.
func TestSessionOutcome(t *testing.T) {
	for _, c := range []struct {
		name string
		res  *session.Result
		err  error
		want session.Outcome
	}{
		{"no session", nil, errors.New("join"), session.Outcome{State: event.StateFailed, ExitCode: -1}},
		{"closed by the gateway", &session.Result{RunClosed: true, State: event.StateCancelled, Reason: event.ReasonStopped}, nil,
			session.Outcome{State: event.StateFailed, ExitCode: -1}},
		{"timed out", &session.Result{TimedOut: true, State: event.StateCancelled, Reason: event.ReasonTimeout, ExitCode: 143}, nil,
			session.Outcome{State: event.StateCancelled, Reason: event.ReasonTimeout, ExitCode: exitTimeout}},
		{"interrupted", &session.Result{Cancelled: true, State: event.StateCancelled, Reason: event.ReasonInterrupted, ExitCode: 130}, nil,
			session.Outcome{State: event.StateCancelled, Reason: event.ReasonInterrupted, ExitCode: 130}},
		{"inactive, killed", &session.Result{Inactive: true, State: event.StateFailed, ExitCode: -1, Signal: "SIGTERM"}, nil,
			session.Outcome{State: event.StateFailed, ExitCode: -1}},
		{"inactive, exit 143", &session.Result{Inactive: true, State: event.StateFailed, ExitCode: 143}, nil,
			session.Outcome{State: event.StateFailed, ExitCode: 143}},
		{"inactive, exit 0", &session.Result{Inactive: true, State: event.StateSucceeded}, nil,
			session.Outcome{State: event.StateFailed}},
		{"inactive, closed by the gateway", &session.Result{Inactive: true, RunClosed: true, State: event.StateCancelled, Reason: event.ReasonStopped}, nil,
			session.Outcome{State: event.StateFailed, ExitCode: -1}},
		{"paused at the model key limit", &session.Result{State: event.StatePaused, Reason: event.ReasonModelKeyLimit, ExitCode: 143}, nil,
			session.Outcome{State: event.StatePaused, Reason: event.ReasonModelKeyLimit, ExitCode: 143}},
		{"paused, exit 0", &session.Result{State: event.StatePaused, Reason: event.ReasonModelKeyLimit}, nil,
			session.Outcome{State: event.StatePaused, Reason: event.ReasonModelKeyLimit}},
		{"paused with no reason", &session.Result{State: event.StatePaused, ExitCode: 143}, nil,
			session.Outcome{State: event.StatePaused, Reason: event.ReasonModelKeyLimit, ExitCode: 143}},
		{"paused at a rejected model key", &session.Result{State: event.StatePaused, Reason: reasonModelKeySwitch, ExitCode: 143}, nil,
			session.Outcome{State: event.StatePaused, Reason: reasonModelKeySwitch, ExitCode: 143}},
		{"failed at every model key rejected", &session.Result{State: event.StateFailed, Reason: reasonModelKeyUnauthorized, ExitCode: 143}, nil,
			session.Outcome{State: event.StateFailed, Reason: reasonModelKeyUnauthorized, ExitCode: 143}},
		{"failed at every model key rejected, exit 0", &session.Result{State: event.StateFailed, Reason: reasonModelKeyUnauthorized}, nil,
			session.Outcome{State: event.StateFailed, Reason: reasonModelKeyUnauthorized}},
		{"closed by the gateway at every model key rejected", &session.Result{RunClosed: true, State: event.StateFailed, Reason: reasonModelKeyUnauthorized}, nil,
			session.Outcome{State: event.StateFailed, ExitCode: -1}},
		{"succeeded", &session.Result{State: event.StateSucceeded}, nil, session.Outcome{State: event.StateSucceeded}},
		{"failed", &session.Result{State: event.StateFailed, ExitCode: 3}, nil, session.Outcome{State: event.StateFailed, ExitCode: 3}},
		{"failed with another reason", &session.Result{State: event.StateFailed, Reason: "checks_failed", ExitCode: 3}, nil,
			session.Outcome{State: event.StateFailed, ExitCode: 3}},
	} {
		if got := sessionOutcome(c.res, c.err); got != c.want {
			t.Errorf("%s: %+v, want %+v", c.name, got, c.want)
		}
	}
}
