package cmd_test

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/qoryai/forager/session"

	"github.com/qoryai/qory/cmd"
)

// agentVariablesJSON is the member agent_variables of qory in the inputs.json of a run of
// this build: the agent variables of every runtime in Forager's runtime list, sorted.
const agentVariablesJSON = `"agent_variables":["AI_AGENT","CLAUDECODE","CLAUDE_CODE_CHILD_SESSION","CLAUDE_CODE_ENTRYPOINT","CODEX_CI","CODEX_SANDBOX","CODEX_SESSION_ID","CODEX_THREAD_ID","CODEX_VERSION"]`

// walledSessionEnvJSON is the member session_env of qory in the inputs.json of a walled
// run: the path of Forager's file of the session's environment inside the wall.
const walledSessionEnvJSON = `"session_env":"/qory/session-env.json"`

// unwalledSessionEnv matches the member session_env of qory in the inputs.json of a run
// with no wall: the file in the run's directory, whose path the test does not know.
const unwalledSessionEnv = `"session_env":"/[^"]+/session-env\.json"`

// TestARunsInputsHaveTheAgentVariablesOfEveryRuntime is a walled run from a run code on
// claude, with a runtime list whose runtimes share names, list them out of order, or have
// none: qory.agent_variables in inputs.json is every runtime's names, sorted, each once,
// also those of runtimes other than claude, and the copy in the home has the same bytes.
// With no runtime that has any, it is [].
func TestARunsInputsHaveTheAgentVariablesOfEveryRuntime(t *testing.T) {
	for _, c := range []struct {
		name, runtimes, want string
	}{
		{"names that overlap", `{"version":1,"runtimes":[` +
			`{"name":"claude","agent_variables":["CLAUDECODE","AI_AGENT"]},` +
			`{"name":"codex","agent_variables":["CODEX_CI","AI_AGENT"]},` +
			`{"name":"gemini","agent_variables":[]},` +
			`{"name":"opencode"}]}`, `["AI_AGENT","CLAUDECODE","CODEX_CI"]`},
		{"none", `{"version":1,"runtimes":[{"name":"claude","agent_variables":[]},{"name":"codex"}]}`, `[]`},
	} {
		t.Run(c.name, func(t *testing.T) {
			defer cmd.SetAgentVariablesFrom(c.runtimes)()
			var in homeInputs
			r := codeHarness{
				before: func() []string {
					walledByDocker(t)
					return nil
				},
				joined: func(s session.SessionSpec) { in = inputsAtJoin(t, s) },
			}.run(t)
			if !errors.Is(r.err, cmd.ErrJoinedNowhere) || !r.joined {
				t.Fatalf("%v (exit %d), want the join\n%s", r.err, cmd.ExitCode(r.err), r.out)
			}
			for name, inputs := range map[string][]byte{"inputs.json": in.written, "its copy in the home": in.copied} {
				if got := agentVariablesOf(t, inputs); got != c.want {
					t.Errorf("qory.agent_variables in %s is %s, want %s", name, got, c.want)
				}
			}
			if string(in.copied) != string(in.written) {
				t.Errorf("the copy in the home is %q, want the bytes of in/inputs.json, %q", in.copied, in.written)
			}
		})
	}
}

// agentVariablesOf is the member agent_variables of qory in inputs, "" for none.
func agentVariablesOf(t *testing.T, inputs []byte) string {
	t.Helper()
	var got struct {
		Qory map[string]json.RawMessage `json:"qory"`
	}
	if err := json.Unmarshal(inputs, &got); err != nil {
		t.Fatalf("inputs.json does not read: %v\n%s", err, inputs)
	}
	return string(got.Qory["agent_variables"])
}

// TestARunWhoseRuntimeListDoesNotReadStops is a person's run with a runtime list that is
// no JSON: it stops before the session with exit 1 and the fix, then the cause.
func TestARunWhoseRuntimeListDoesNotReadStops(t *testing.T) {
	defer cmd.SetAgentVariablesFrom(`{"runtimes":`)()
	localProgramCheckout(t)
	joined := false
	agentInCopy(t, func(session.SessionSpec) { joined = true })
	out, err := run(t, "run", "claude", "--wall", "none", "--", "-p", "hi")
	if cmd.ExitCode(err) != 1 || joined {
		t.Fatalf("%v (exit %d), joined %v, want exit 1 before the join\n%s", err, cmd.ExitCode(err), joined, out)
	}
	wants(t, err.Error(), "Install qory again: its list of runtimes can't be read.\nruntimes.json: ")
}
