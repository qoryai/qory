package cmd_test

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/qoryai/forager/session"
)

// stepHomeOf is the home folder of the step of spec on this machine: the path of the bind
// that spec shows at /home/qory-step.
func stepHomeOf(t *testing.T, spec session.StepSpec) string {
	t.Helper()
	for _, m := range spec.Mounts {
		if m.Target == "/home/qory-step" && !m.ReadOnly {
			return m.Path
		}
	}
	t.Fatalf("the step binds %+v, want a writable folder at /home/qory-step", spec.Mounts)
	return ""
}

// TestTheSessionBindsNoStepCloneAndNoStepHome is a run whose step wrote to its home folder:
// the home lies in the folder of the clones, and the session's checkout, its mounts and its
// harness home are neither in that folder nor above it. The home is gone after the run.
func TestTheSessionBindsNoStepCloneAndNoStepHome(t *testing.T) {
	s := newStepsRepo(t, nil, lockOf{stepsLock(3, "check"), "write-checks"})
	var clones, home string
	s.runStep = func(_ context.Context, spec session.StepSpec) (*session.StepResult, error) {
		clones, home = filepath.Dir(spec.Dir), stepHomeOf(t, spec)
		writeFile(t, filepath.Join(home, ".cache", "tool"), "tool\n")
		return &session.StepResult{Step: 1, ExitCode: 0}, nil
	}
	r := s.run(t, nil, nil)
	if r.err != nil {
		t.Fatalf("%v\n%s", r.err, r.out)
	}
	v := s.session
	if v == nil || home == "" {
		t.Fatalf("the session saw %+v, the step's home is %q\n%s", v, home, r.out)
	}
	if filepath.Dir(home) != clones || filepath.Base(clones) != "step-clones" {
		t.Errorf("the home %q, want a folder in the clones' folder %q", home, clones)
	}
	places := []string{v.spec.Dir, v.spec.HarnessHome}
	for _, m := range v.spec.Mounts {
		places = append(places, m.Path)
	}
	for _, p := range places {
		if within(clones, p) || within(p, clones) {
			t.Errorf("the session binds %s, which reaches the clones' folder %s and the home in it", p, clones)
		}
	}
	if _, err := os.Lstat(home); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the home stayed after the run: %v", err)
	}
}

// TestARunCutShortDuringAStepLeavesNoStepHome is a run that a signal stops while a step
// runs, after the step wrote to its home folder: the home is gone after the run, and no
// session joined.
func TestARunCutShortDuringAStepLeavesNoStepHome(t *testing.T) {
	s := newStepsRepo(t, nil, lockOf{stepsLock(3, "check"), "write-checks"})
	var home string
	s.runStep = func(ctx context.Context, spec session.StepSpec) (*session.StepResult, error) {
		home = stepHomeOf(t, spec)
		writeFile(t, filepath.Join(home, ".cache", "tool"), "tool\n")
		term(t)
		<-ctx.Done()
		return nil, ctx.Err()
	}
	r := s.run(t, nil, nil)
	if home == "" || s.session != nil {
		t.Fatalf("the step's home is %q, the session joined: %v\n%s", home, s.session != nil, r.out)
	}
	if _, err := os.Lstat(home); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the home stayed after the run: %v", err)
	}
	if _, err := os.Lstat(filepath.Dir(home)); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the folder of the clones stayed after the run: %v", err)
	}
}
