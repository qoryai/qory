package cmd_test

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/qoryai/forager/event"
	"github.com/qoryai/forager/gateway"
	"github.com/qoryai/forager/session"
	"github.com/qoryai/forager/wall"
)

// TestForagerTakesTheMountsOfAStepWithInputs is a run whose step manifest has an install, the
// inputs check-criteria and a step with harness. Each step container's spec goes to RunStep of
// a run that Forager opens with a stand-in for docker, and runs with no error, with the state
// folder among Forager's files as qory passes them.
func TestForagerTakesTheMountsOfAStepWithInputs(t *testing.T) {
	lock := `{"criteria": {"version": 3}, "step_manifest": {"inputs": ["check-criteria"], ` +
		`"install": [{"command": "sh install.sh", "minutes": 1}], "steps": [{"id": "check", "command": "sh run.sh", ` +
		`"result_file": "out/check.json", "minutes": 5, "read_only": [], "harness": true}]}}`
	s := newStepsRepo(t, nil, lockOf{lock, "write-checks"})
	// The run's directory lies in the state folder, as Forager makes it.
	s.h.runDir = filepath.Join(os.Getenv("HOME"), ".local", "state", "qory", "runs", "work-0123456789ab", "r")
	if err := os.MkdirAll(s.h.runDir, 0o700); err != nil {
		t.Fatal(err)
	}
	docker, _ := fakeDocker(t)
	forager := foragerSteps(t, &wall.Docker{Command: docker, Helper: staticELF(t), RelayArgs: []string{"relay"}, User: "1000:1000"})
	step := s.runStep
	var bound []string
	s.runStep = func(ctx context.Context, spec session.StepSpec) (*session.StepResult, error) {
		for _, m := range spec.Mounts {
			bound = append(bound, m.Target)
		}
		if !slices.ContainsFunc(spec.ForagerFiles, func(f string) bool { return within(f, s.h.runDir) }) {
			t.Errorf("%s has the Forager files %q, want one that holds the run's directory", spec.Name, spec.ForagerFiles)
		}
		if _, err := forager.RunStep(ctx, spec); err != nil {
			t.Errorf("%s: Forager's RunStep: %v", spec.Name, err)
		}
		return step(ctx, spec)
	}
	r := s.run(t, nil, nil)
	r.wantsClose(t, event.StateSucceeded, 0)
	for _, want := range []string{"/run/qory/inputs/check-criteria", "/opt/qory/harness"} {
		if !slices.Contains(bound, want) {
			t.Errorf("the steps bind %q, want %s", bound, want)
		}
	}
}

// foragerSteps is a run that Forager opens behind w, at a gateway in this process.
func foragerSteps(t *testing.T, w *wall.Docker) *session.Run {
	t.Helper()
	ctx, runs := context.Background(), filepath.Join(t.TempDir(), "runs")
	g, err := gateway.Start(ctx, gateway.Config{
		RunDir:       func(id string) string { return filepath.Join(runs, id) },
		NoLinkSocket: true,
		Report:       func(string) {},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = g.Close(ctx) })
	r, err := session.Open(ctx, session.OpenSpec{RunID: event.NewRunID(), RunsDir: runs, Report: func(string) {},
		Gateway: session.LocalGateway(g.LocalLink()), Image: "example.com/agent:1", Wall: w})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = r.Close(ctx, session.Outcome{State: event.StateSucceeded}) })
	return r
}
