package cmd

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/qoryai/forager/session"
	"github.com/qoryai/forager/wall"

	"github.com/qoryai/qory/internal/preparation"
	"github.com/qoryai/qory/internal/stepclone"
	"github.com/qoryai/qory/internal/stepmanifest"
)

// preparationRepo is a repository of the run's list with the path and the folder dir.
func preparationRepo(path, dir string) preparation.WorkRepository {
	return preparation.WorkRepository{Path: path, Dir: dir}
}

// stepsPlanOf is a plan of the steps of sc, with the clones folder of sc beside its results.
func stepsPlanOf(sc *stepCase) *stepsPlan {
	return &stepsPlan{workflow: "verify", manifest: sc.s.manifest, source: sc.s.source, repos: sc.s.repos,
		clones: sc.clones, under: sc.s.under, clonesDir: sc.s.clonesDir}
}

// TestThePlannedStepsGetTheSpecsLimitsAndPrintEachStop runs the steps of a plan with the
// Forager files, the written places and the limits of the session's spec, its /dev/shm
// size included, and prints the line of each step that stopped, its second line indented,
// with the step.
func TestThePlannedStepsGetTheSpecsLimitsAndPrintEachStop(t *testing.T) {
	sc := newStepCase(t, putBackManifest())
	sc.clones.stop = map[string]string{"second/b": "Restore tests/.gitattributes, then run Verify again.\nThe file changed."}
	spec := &runSpec{}
	spec.Dir = t.TempDir()
	spec.ForagerFiles, spec.Written = []string{"/forager/files"}, []string{spec.Dir}
	spec.Limits = wall.Limits{CPUs: "2", Memory: "4g", PIDs: 512, ShmSize: "2g"}
	var said []string
	folder, err := runPlannedSteps(context.Background(), stepsPlanOf(sc), sc.run, spec, 1, func(line string) { said = append(said, line) })
	if err != nil || folder != stepResultsDir(sc.s.under, 1) {
		t.Fatalf("runPlannedSteps: %q, %v", folder, err)
	}
	for _, s := range sc.run.specs {
		if !slices.Equal(s.ForagerFiles, spec.ForagerFiles) || !slices.Equal(s.Written, spec.Written) || s.Limits != spec.Limits {
			t.Errorf("step %s got %v, %v, %+v, want the spec's", s.Name, s.ForagerFiles, s.Written, s.Limits)
		}
	}
	want := []string{"Restore tests/.gitattributes, then run Verify again.\n  The file changed.\n" +
		"  Step second/b stopped, and its result has this line. The session starts with the results of every step."}
	if !slices.Equal(said, want) {
		t.Errorf("said %q, want %q", said, want)
	}
}

// TestAStepAtTheTimeLimitDoesNotSayTheSessionStarts runs the steps past the run's time limit:
// the step does not run, and its line leaves out that the session starts, since the run ends.
func TestAStepAtTheTimeLimitDoesNotSayTheSessionStarts(t *testing.T) {
	sc := newStepCase(t, oneStep())
	ctx, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancel()
	spec := &runSpec{}
	spec.Dir = t.TempDir()
	var said []string
	if _, err := runPlannedSteps(ctx, stepsPlanOf(sc), sc.run, spec, 1, func(line string) { said = append(said, line) }); err != nil {
		t.Fatal(err)
	}
	want := []string{textStepTimeBefore + "\n  Step first/a stopped, and its result has this line."}
	if !slices.Equal(said, want) || len(sc.run.specs) != 0 {
		t.Errorf("said %q with %d steps run, want %q and none", said, len(sc.run.specs), want)
	}
}

// TestAStepThatTheAppStoppedDoesNotSayTheSessionStarts: the app ends during the check, so the
// work item returns, and the step's line leaves out that the session starts.
func TestAStepThatTheAppStoppedDoesNotSayTheSessionStarts(t *testing.T) {
	c := newAppCase(t, lockedChecks("ac-1-1"))
	c.run.start = startsApp("qory-app:8080")
	c.run.ended = appEnds(0, session.AppEnd{OOMKilled: true})
	c.run.do = func(context.Context, session.StepSpec) (*session.StepResult, error) { return exited(1, ""), nil }
	spec := &runSpec{SessionSpec: c.s.spec}
	spec.Wall = &wall.Docker{Helper: c.s.helper}
	var said []string
	if _, err := runPlannedSteps(context.Background(), stepsPlanOf(c), c.run, spec, 1, func(line string) { said = append(said, line) }); err != nil {
		t.Fatal(err)
	}
	if want := []string{textAppMemory + "\n  Step first/ac-1-1 stopped, and its result has this line."}; !slices.Equal(said, want) {
		t.Errorf("said %q, want %q", said, want)
	}
}

// TestACancelDuringACloneShowsTheCancel is a run stopped while the last step's clone is made:
// the clone fails with its stop line, and the run returns the cancel, prints no line, and
// leaves no results.
func TestACancelDuringACloneShowsTheCancel(t *testing.T) {
	sc := newStepCase(t, oneStep())
	ctx, cancel := context.WithCancel(context.Background())
	sc.clones.fail = func() error {
		cancel()
		return &stepclone.Stop{Line: "Fetch the repository again, then run again."}
	}
	var said []string
	spec := &runSpec{}
	spec.Dir = t.TempDir()
	folder, err := runPlannedSteps(ctx, stepsPlanOf(sc), sc.run, spec, 1, func(line string) { said = append(said, line) })
	if !errors.Is(err, context.Canceled) || folder != "" || said != nil {
		t.Errorf("runPlannedSteps: %q, %v, said %q, want the cancel", folder, err, said)
	}
	if _, err := os.Lstat(stepResultsDir(sc.s.under, 1)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a cancelled run left its results: %v", err)
	}
}

// TestStepFoldersOutsideEveryBoundFolder stops a run before its first step when the folder
// of the clones or of the results lies in the checkout or in a mount of the session.
func TestStepFoldersOutsideEveryBoundFolder(t *testing.T) {
	for name, bound := range map[string]func(sc *stepCase, spec *runSpec){
		"the checkout holds the results": func(sc *stepCase, spec *runSpec) { spec.Dir = sc.s.under },
		"a mount holds the clones": func(sc *stepCase, spec *runSpec) {
			spec.Mounts = []wall.Mount{{Path: filepath.Dir(sc.s.clonesDir), ReadOnly: true}}
		},
	} {
		sc := newStepCase(t, oneStep())
		spec := &runSpec{}
		spec.Dir = t.TempDir()
		bound(sc, spec)
		_, err := runPlannedSteps(context.Background(), stepsPlanOf(sc), sc.run, spec, 1, func(string) {})
		if err == nil || !strings.HasPrefix(err.Error(), "A folder that the run binds overlaps the folder of the steps before the session.\n  The steps before the session run in ") || len(sc.run.specs) != 0 {
			t.Errorf("%s: %v after %d steps, want the stop before any", name, err, len(sc.run.specs))
			continue
		}
		if !strings.HasSuffix(err.Error(), ", which contains that folder; the code is used") {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// TestStepClonesInAFolderWithASpace runs the steps in a clones folder whose name has a space,
// as the mount point of a disk image can, "/Volumes/qory-steps-501 1": the checks of the
// bound folders pass, the step runs in its clone in that folder, and it binds places of its
// clone only, never the clones' folder or a folder above it. A mount that holds the folder
// stops the run before any step, with the folder quoted.
func TestStepClonesInAFolderWithASpace(t *testing.T) {
	sc := newStepCase(t, oneStep())
	sc.clones.files["tests/a.txt"] = "a"
	sc.clones.readOnly = []string{"tests/a.txt"}
	sc.s.clonesDir = filepath.Join(t.TempDir(), "qory-steps-501 1", "runs", "run-1")
	if err := os.MkdirAll(sc.s.clonesDir, 0o700); err != nil {
		t.Fatal(err)
	}
	clones, err := filepath.EvalSymlinks(sc.s.clonesDir)
	if err != nil {
		t.Fatal(err)
	}
	spec := &runSpec{}
	spec.Dir = t.TempDir()
	if _, err := runPlannedSteps(context.Background(), stepsPlanOf(sc), sc.run, spec, 1, func(string) {}); err != nil {
		t.Fatal(err)
	}
	if len(sc.run.specs) != 1 {
		t.Fatalf("%d steps ran, want 1", len(sc.run.specs))
	}
	step := sc.run.specs[0]
	if filepath.Dir(step.Dir) != clones {
		t.Errorf("the step ran in %q, want a clone in %q", step.Dir, clones)
	}
	if len(step.Mounts) != 3 {
		t.Errorf("the step binds %+v, want its clone's read_only place, its home and its output folder", step.Mounts)
	}
	for _, m := range step.Mounts {
		if (m.Target == stepHome || m.Target == stepOutput) && filepath.Dir(m.Path) == clones {
			continue
		}
		if !strings.HasPrefix(m.Path, step.Dir+string(filepath.Separator)) {
			t.Errorf("the step binds %q, outside its clone %q", m.Path, step.Dir)
		}
	}

	sc = newStepCase(t, oneStep())
	sc.s.clonesDir = filepath.Join(t.TempDir(), "qory-steps-501 1")
	if err := os.Mkdir(sc.s.clonesDir, 0o700); err != nil {
		t.Fatal(err)
	}
	spec = &runSpec{}
	spec.Dir = t.TempDir()
	spec.Mounts = []wall.Mount{{Path: filepath.Dir(sc.s.clonesDir), ReadOnly: true}}
	_, err = runPlannedSteps(context.Background(), stepsPlanOf(sc), sc.run, spec, 1, func(string) {})
	if err == nil || !strings.HasPrefix(err.Error(), "A folder that the run binds overlaps the folder of the steps before the session.\n  The steps before the session run in \""+sc.s.clonesDir+"\", outside every folder of the session, and the run binds ") || len(sc.run.specs) != 0 {
		t.Errorf("a mount above the clones: %v after %d steps, want the stop before any", err, len(sc.run.specs))
	}
}

// causeClones records the cause that SetCaseCause sets.
type causeClones struct {
	fakeClones
	cause []string
}

func (c *causeClones) SetCaseCause(line string) { c.cause = append(c.cause, line) }

// TestTheStepClonesFolderComesFromStepvolume calls the value that qory run gives
// stepClonesDirOf on a folder whose disk ignores letter case, with $HOME and
// $XDG_CACHE_HOME empty: as stepvolume.ClonesDir does, it finds no cache folder for the
// disk image, so it attaches none, returns the folder, and sets the cause of each clone's
// stop. On a disk that tells case apart, as on Linux, the test is skipped.
func TestTheStepClonesFolderComesFromStepvolume(t *testing.T) {
	folds, err := stepclone.FoldsCase(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if !folds {
		t.Skip("the temporary folder is on a disk that tells letter case apart")
	}
	t.Setenv("HOME", "")
	t.Setenv("XDG_CACHE_HOME", "")
	dir := t.TempDir()
	c := &causeClones{}
	folder, done := stepvolumeClonesDir(context.Background(), dir, c)
	if folder != dir || done == nil || done() != nil {
		t.Errorf("folder %q, want %q, and a done that does nothing", folder, dir)
	}
	const want = "qory could not make a case-sensitive disk image for the step copies: "
	if len(c.cause) != 1 || !strings.HasPrefix(c.cause[0], want) {
		t.Errorf("causes %q, want one that starts with %q", c.cause, want)
	}
}

// TestPutBackBasesBelongToTheirRepository gives each repository the put_back.base commits
// that name it, and the run's repository those that name none.
func TestPutBackBasesBelongToTheirRepository(t *testing.T) {
	m := putBackManifest()
	if got := putBackBases(m, preparationRepo("acme/site", ".")); !slices.Equal(got, []string{m.PutBack.Base[0].Commit}) {
		t.Errorf("the run's repository: %q", got)
	}
	if got := putBackBases(m, preparationRepo("acme/api", "api")); got != nil {
		t.Errorf("another repository: %q", got)
	}
	folder := preparation.WorkRepository{Path: "acme/site", Dir: ".qory/change-requests/r-35", Listed: true, Name: "r-35"}
	folderBase := strings.Repeat("d", 40)
	m.PutBack.Base = append(m.PutBack.Base, stepmanifest.Base{Repository: "r-35", Commit: folderBase},
		stepmanifest.Base{Repository: "acme/site", Commit: strings.Repeat("e", 40)})
	if got := putBackBases(m, folder); !slices.Equal(got, []string{folderBase}) {
		t.Errorf("a change request folder: %q, want the commit of its name alone", got)
	}
	m.PutBack = nil
	if got := putBackBases(m, preparationRepo("acme/site", ".")); got != nil {
		t.Errorf("no put_back: %q", got)
	}
}

// TestAStepCloneRepositoryIsByNameInAFolder gives stepclone a change request folder by its
// name, with its path, and every other repository by its path alone, as before there were
// folders: the run's repository, a further repository, and a change request in the working
// folder.
func TestAStepCloneRepositoryIsByNameInAFolder(t *testing.T) {
	for _, c := range []struct {
		r    preparation.WorkRepository
		want stepclone.Repository
	}{
		{preparation.WorkRepository{Path: "acme/site", Dir: ".qory/change-requests/r-35", Listed: true, Name: "r-35", Commit: "c1"},
			stepclone.Repository{Name: "r-35", Path: "acme/site", Dir: ".qory/change-requests/r-35", Commit: "c1", Source: "/s"}},
		{preparation.WorkRepository{Path: "acme/site", Dir: ".", Commit: "c2"},
			stepclone.Repository{Name: "acme/site", Dir: ".", Commit: "c2", Source: "/s"}},
		{preparation.WorkRepository{Path: "acme/api", Dir: "api", Commit: "c3"},
			stepclone.Repository{Name: "acme/api", Dir: "api", Commit: "c3", Source: "/s"}},
		{preparation.WorkRepository{Path: "acme/site", Dir: ".", Listed: true, Name: "r-34", Commit: "c4"},
			stepclone.Repository{Name: "acme/site", Dir: ".", Commit: "c4", Source: "/s"}},
	} {
		if got := stepCloneRepository(c.r, "/s"); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%+v: %+v, want %+v", c.r, got, c.want)
		}
	}
}

// TestTheStepsMountIsReadOnly is the session's mount of the step results.
func TestTheStepsMountIsReadOnly(t *testing.T) {
	if m := stepsMount("/x/step-results-1"); m != (wall.Mount{Path: "/x/step-results-1", ReadOnly: true}) {
		t.Errorf("%+v", m)
	}
}
