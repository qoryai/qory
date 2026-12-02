package cmd_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"testing"

	"github.com/qoryai/forager/session"

	"github.com/qoryai/qory/cmd"
)

// inputsRunID is qory.run_id of inputs, the bytes of an inputs.json; t fails when inputs has
// no member qory with a run_id.
func inputsRunID(t *testing.T, inputs []byte) string {
	t.Helper()
	var file struct {
		Qory map[string]json.RawMessage `json:"qory"`
	}
	var id string
	if err := json.Unmarshal(inputs, &file); err != nil || json.Unmarshal(file.Qory["run_id"], &id) != nil {
		t.Errorf("inputs.json has no qory.run_id:\n%s", inputs)
	}
	return id
}

// TestTheInputsRunIDIsTheSessionsQoryRunID is a person's unwalled run with a submit program
// and no server, whose session Forager starts: qory.run_id in the inputs.json of its home is
// the QORY_RUN_ID that the session's runtime gets. The other runs that write inputs.json
// compare qory.run_id with the id they open with, which Forager gives the session as
// QORY_RUN_ID: TestARunCodesInputsHaveTheHarnessExtensions,
// TestARunKeyGetsInputsWithTheQoryMemberAlone, TestAPersonsWalledRunsPushChecksGetNoInputs,
// TestAPersonsLocalRunWithASubmitProgramGetsTheRunsID,
// TestAPersonsUnwalledRunGetsInputsWithTheRunsID and
// TestAPersonsRunThroughViaGetsInputsWithTheRunsID.
func TestTheInputsRunIDIsTheSessionsQoryRunID(t *testing.T) {
	localProgramCheckout(t)
	var data []byte
	var readErr error
	t.Cleanup(cmd.SetJoinSession(func(s session.SessionSpec) {
		data, readErr = os.ReadFile(filepath.Join(s.HarnessHome, "inputs.json"))
	}))
	stdout, stderr, err := runApart(t, "run", "claude", "--wall", "none", "--", "-p", "hi")
	if cmd.ExitCode(err) != 3 {
		t.Fatalf("%v (exit %d), want the fake runtime's 3\nstdout:\n%s\nstderr:\n%s", err, cmd.ExitCode(err), stdout, stderr)
	}
	if readErr != nil {
		t.Fatalf("the home has no inputs.json at the join: %v", readErr)
	}
	m := regexp.MustCompile(`hello from (\S+) with`).FindStringSubmatch(stdout)
	if m == nil {
		t.Fatalf("the runtime printed no QORY_RUN_ID:\n%s", stdout)
	}
	if got := inputsRunID(t, data); got != m[1] {
		t.Errorf("qory.run_id is %q, want the session's QORY_RUN_ID %q", got, m[1])
	}
}
