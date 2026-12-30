package cmd_test

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/qoryai/forager/event"
	"github.com/qoryai/forager/session"
)

// memberNames are the names of the members of qory in the session's inputs.json, in order.
func memberNames(t *testing.T, spec session.SessionSpec) (names []string) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(spec.HarnessHome, "inputs.json"))
	var in struct{ Qory json.RawMessage }
	if err == nil {
		err = json.Unmarshal(data, &in)
	}
	if err != nil {
		t.Error(err)
		return nil
	}
	d := json.NewDecoder(bytes.NewReader(in.Qory))
	_, err = d.Token()
	for err == nil && d.More() {
		var name json.Token
		if name, err = d.Token(); err == nil {
			names = append(names, name.(string))
			err = d.Decode(new(json.RawMessage))
		}
	}
	if err != nil {
		t.Error(err)
	}
	return names
}

// TestARunLoweredBelowWriteRunsNoSubmitStep is a run whose documents have access write and a
// deliver, of a harness with a submit program, whose stack declares the workflow write,
// write-no-push or read: the run starts no program. Only the run at write sets the hand-off
// variable, and the others have no step of kind or name submit and store no version. The levels
// gate the run at "submitLevel == stack.AccessWrite" in the run's setup. The deliver line is not
// checked here: the documents deliver pull-request at the send of the harness's process.yaml,
// so the run prints none at any level, and TestARunBelowWritePrintsNoDeliverLine checks it.
func TestARunLoweredBelowWriteRunsNoSubmitStep(t *testing.T) {
	for _, c := range []struct {
		access string
		write  bool
	}{{"write", true}, {"write-no-push", false}, {"read", false}} {
		t.Run(c.access, func(t *testing.T) {
			p, log := newProgramRepo(t, c.access)
			p.change = func(d map[string]any) {
				d["access"] = "write"
				d["deliver"] = []any{map[string]any{"type": "pull-request", "send": "after_gate"}}
			}
			var outbox bool
			var variables, members []string
			p.mountsOf = func(spec session.SessionSpec) {
				_, outbox = outboxMember(spec)
				variables = outboxVariables(spec)
				members = memberNames(t, spec)
			}
			agent := writesAndCommits(t)
			r := p.run(t, agent, nil)
			r.wantsClose(t, event.StateSucceeded, 0)
			if outbox != c.write {
				t.Errorf("qory.outbox present: %v, want %v", outbox, c.write)
			}
			want := strings.Fields("run_id harness_extensions commands fetch install outbox start_commits start_artifacts")
			if !c.write {
				want = slices.DeleteFunc(want, func(name string) bool { return name == "outbox" })
			}
			if len(members) < len(want) || !slices.Equal(members[:len(want)], want) {
				t.Errorf("qory has the members %q, want %q first", members, want)
			}
			if len(variables) != 0 {
				t.Errorf("the session has the variables %q", variables)
			}
			wantsNoProgram(t, r, log)
			if c.write {
				return
			}
			for _, e := range r.steps {
				if strings.Contains(strings.ToLower(e.Kind+" "+e.Name), "submit") {
					t.Errorf("a submit step: %+v", e)
				}
			}
			if posts, _, stored := p.api.counts(); posts != 0 || stored != 0 {
				t.Errorf("%d POST and %d versions, want none", posts, stored)
			}
		})
	}
}
