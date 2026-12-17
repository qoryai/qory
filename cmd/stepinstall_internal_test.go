package cmd

import (
	"context"
	"slices"
	"testing"

	"github.com/qoryai/forager/wall"

	"github.com/qoryai/qory/internal/stepmanifest"
)

// TestAnInstallGetsTheSpecsLimits runs the planned steps of a manifest with two installs,
// one of them in a further repository: each install's step container gets the Forager
// files, the written places and the limits of the session's spec, as each step's command
// does, with /dev/shm of 1 GiB, since the spec sets no size.
func TestAnInstallGetsTheSpecsLimits(t *testing.T) {
	m := putBackManifest()
	m.Install = []stepmanifest.Install{{Command: "sh install.sh", Minutes: 1},
		{Repository: "example-org/web", Command: "make deps", Minutes: 1}}
	sc := newStepCase(t, m)
	addWeb(sc)
	spec := &runSpec{}
	spec.Dir = t.TempDir()
	spec.ForagerFiles, spec.Written = []string{"/forager/files"}, []string{spec.Dir}
	spec.Limits = wall.Limits{CPUs: "2", Memory: "4g", PIDs: 512}
	var said []string
	folder, err := runPlannedSteps(context.Background(), stepsPlanOf(sc), sc.run, spec, 1, func(line string) { said = append(said, line) })
	if err != nil || folder != stepResultsDir(sc.s.under, 1) || len(said) != 0 {
		t.Fatalf("runPlannedSteps: %q, %v, said %q", folder, err, said)
	}
	// Each step of both passes runs every install, then its command.
	n := len(m.Steps) + len(m.PutBack.Steps)
	if len(sc.run.specs) != n*(len(m.Install)+1) {
		t.Fatalf("%d step containers, want %d", len(sc.run.specs), n*(len(m.Install)+1))
	}
	installs := 0
	limits := spec.Limits
	limits.ShmSize = "1g"
	for _, s := range sc.run.specs {
		if isInstall(s) {
			installs++
		}
		if !slices.Equal(s.ForagerFiles, spec.ForagerFiles) || !slices.Equal(s.Written, spec.Written) || s.Limits != limits {
			t.Errorf("%s got %v, %v, %+v, want the spec's with 1g of shm", s.Name, s.ForagerFiles, s.Written, s.Limits)
		}
	}
	if installs != n*len(m.Install) {
		t.Errorf("%d install containers, want %d", installs, n*len(m.Install))
	}
}
