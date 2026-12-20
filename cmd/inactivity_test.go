package cmd_test

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/qoryai/forager/event"
	"github.com/qoryai/forager/session"

	"github.com/qoryai/qory/cmd"
)

// inactiveLine is the line of a session that session.run.inactivity of 90m stopped.
const inactiveLine = "Find what the agent waited for in output.log of the run's record, or raise session.run.inactivity in forager.yaml. qory stopped the session because no agent made progress for 90 minutes.\n"

// TestARunGetsTheInactivityLimitOfForagerYAML is a person's run with no wall. With no
// session.run.inactivity, the session joins with no inactivity limit and inputs.json's
// qory.runtime_limits has Claude Code's limits alone. With 90m, the session joins with
// that limit and inputs.json has it in milliseconds beside them; when the limit stops
// the session, qory run's last line says so, and it exits 1 for the signal that stopped
// the runtime.
func TestARunGetsTheInactivityLimitOfForagerYAML(t *testing.T) {
	const id = "0192f0c1-7d4e-7a2b-8c3d-777777777777"
	before := regexp.QuoteMeta(`{"qory":{"run_id":"`+id+`","harness_extensions":{},"commands":{},"fetch":[],"install":"","start_commits":[],"start_artifacts":"",`+agentVariablesJSON+`,`) + unwalledSessionEnv + regexp.QuoteMeta(claudeCredentialsMember+sessionMembers("claude", "opus"))
	for name, c := range map[string]struct {
		forager string
		res     *session.Result
		limit   time.Duration
		inputs  string
		exit    int
		line    string
	}{
		"no limit": {"", &session.Result{}, 0, before + regexp.QuoteMeta(`,"runtime_limits":{"shell_call_max_ms":3600000,"background_calls":true}}}`+"\n"), 0, "claude exited 0\n"},
		"stopped by the limit": {"session:\n  run:\n    inactivity: 90m\n", &session.Result{Inactive: true, State: event.StateFailed, ExitCode: -1, Signal: "SIGTERM"},
			90 * time.Minute, before + regexp.QuoteMeta(`,"runtime_limits":{"inactivity_ms":5400000,"shell_call_max_ms":3600000,"background_calls":true}}}`+"\n"), 1, inactiveLine},
	} {
		t.Run(name, func(t *testing.T) {
			committedFixture(t)
			if c.forager != "" {
				writeFile(t, filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "qory", "forager.yaml"), c.forager)
			}
			var limit time.Duration
			var data []byte
			var readErr error
			t.Cleanup(cmd.SetJoinResult(func(s session.SessionSpec) (*session.Result, error) {
				if s.OnVariables != nil {
					s.OnVariables(session.Applied{})
				}
				limit = s.Inactivity
				data, readErr = os.ReadFile(filepath.Join(s.HarnessHome, "inputs.json"))
				return c.res, nil
			}))
			out, err := run(t, "run", "claude", "--wall", "none", "--run-id", id, "--", "-p", "hi")
			if cmd.ExitCode(err) != c.exit {
				t.Fatalf("%v (exit %d), want exit %d\n%s", err, cmd.ExitCode(err), c.exit, out)
			}
			if limit != c.limit {
				t.Errorf("the session joined with the inactivity limit %v, want %v", limit, c.limit)
			}
			if readErr != nil || !regexp.MustCompile(`^`+c.inputs+`$`).Match(data) {
				t.Errorf("inputs.json is %s (%v), want %s", data, readErr, c.inputs)
			}
			if !strings.Contains(out, c.line) || strings.Contains(out, "ended on the signal") {
				t.Errorf("the output has no line %q, or a line of the signal:\n%s", c.line, out)
			}
		})
	}
}
