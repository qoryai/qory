package cmd

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/qoryai/forager/session"
	"github.com/qoryai/forager/wall"

	"github.com/qoryai/qory/internal/stepmanifest"
)

// threeSteps is a manifest with the steps a, b and c, which lock nothing, and one install.
func threeSteps() *stepmanifest.Manifest {
	m := oneStep()
	for _, id := range []string{"b", "c"} {
		m.Steps = append(m.Steps, stepmanifest.Step{ID: id, Command: "make test", ResultFile: "out/r.xml", Minutes: 3,
			ReadOnly: []stepmanifest.Place{}})
	}
	m.Install = []stepmanifest.Install{{Command: "sh install.sh", Minutes: 1}}
	return m
}

// filesIn is the text of each file in dir by its path, sorted.
func filesIn(t *testing.T, dir string) []string {
	t.Helper()
	var out []string
	for name, text := range tree(t, dir) {
		out = append(out, name+"="+text)
	}
	slices.Sort(out)
	return out
}

// TestEachStepStartsFromACopyOfTheInstallation: every step finds what the installs left in
// the clone and the home folder and nothing of an earlier step, while the kept copy stays as
// the installs left it, with no file that a step's folder has too. Each step works at the
// path that the install ran at. Nothing is left after the pass.
func TestEachStepStartsFromACopyOfTheInstallation(t *testing.T) {
	sc := newStepCase(t, threeSteps())
	sc.clones.files["src/app.js"] = "app\n"
	wantClone, wantHome := []string{"node_modules/p=package", "src/app.js=app\n"}, []string{"browser/b=browser"}
	var dir, home string
	sc.run.do = func(_ context.Context, spec session.StepSpec) (*session.StepResult, error) {
		if isInstall(spec) {
			dir, home = spec.Dir, homeOf(t, spec)
			writeIn(t, dir, "node_modules/p", "package")
			writeIn(t, home, "browser/b", "browser")
			return exited(0, "installed\n"), nil
		}
		if spec.Dir != dir || homeOf(t, spec) != home {
			t.Errorf("%s runs in %s with the home %s, want the install's %s and %s", spec.Name, spec.Dir, homeOf(t, spec), dir, home)
		}
		kept := filepath.Join(filepath.Dir(dir), passFirst+passKeptSuffix)
		for _, c := range []struct {
			dir  string
			want []string
		}{{dir, wantClone}, {home, wantHome}, {kept, wantClone}, {kept + stepHomeSuffix, wantHome}} {
			if got := filesIn(t, c.dir); !slices.Equal(got, c.want) {
				t.Errorf("%s: %s has %q, want %q", spec.Name, c.dir, got, c.want)
			}
		}
		a, errA := os.Stat(filepath.Join(dir, "node_modules/p"))
		b, errB := os.Stat(filepath.Join(kept, "node_modules/p"))
		if errA != nil || errB != nil || os.SameFile(a, b) {
			t.Errorf("%s: the step's file is the kept one: %v, %v", spec.Name, errA, errB)
		}
		// A step that changes, adds and removes files.
		writeIn(t, dir, "node_modules/p", "changed by "+spec.Name)
		writeIn(t, home, "left", spec.Name)
		if err := os.Remove(filepath.Join(home, "browser/b")); err != nil {
			t.Error(err)
		}
		return exited(0, ""), nil
	}
	folder, _, err := runSteps(t.Context(), sc.s)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"step first, install[0]", "step first/a", "step first/b", "step first/c"}; !slices.Equal(sc.run.calls, want) {
		t.Errorf("calls %q, want %q", sc.run.calls, want)
	}
	for _, id := range []string{"a", "b", "c"} {
		if rec, raw := record(t, folder, passFirst, id); len(rec.Install) != 1 || rec.Install[0].Exit == nil || *rec.Install[0].Exit != 0 {
			t.Errorf("%s: result.json %s, want the install", id, raw)
		}
		if log, _ := readFile(t, folder, "first/"+id+"/install.log"); log != "installed\n" {
			t.Errorf("%s: install.log %q, want the install's output", id, log)
		}
	}
	if left, err := os.ReadDir(sc.s.clonesDir); err != nil || len(left) != 0 {
		t.Errorf("the clones' folder has %v after the steps, %v, want nothing", left, err)
	}
}

// TestAFailedInstallIsNotKept: the step whose install failed has its record, and the next
// step installs again, in a new clone.
func TestAFailedInstallIsNotKept(t *testing.T) {
	sc := newStepCase(t, threeSteps())
	installs := 0
	sc.run.do = func(_ context.Context, spec session.StepSpec) (*session.StepResult, error) {
		if !isInstall(spec) {
			return exited(0, ""), nil
		}
		if got := filesIn(t, spec.Dir); len(got) != 0 {
			t.Errorf("the install starts with %q, want a new clone", got)
		}
		writeIn(t, spec.Dir, "half", "half")
		if installs++; installs == 1 {
			return exited(1, "no network\n"), nil
		}
		return exited(0, "installed\n"), nil
	}
	folder, _, err := runSteps(t.Context(), sc.s)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"step first, install[0]", "step first, install[0]", "step first/b", "step first/c"}; !slices.Equal(sc.run.calls, want) {
		t.Errorf("calls %q, want %q", sc.run.calls, want)
	}
	for id, want := range map[string]struct {
		exit int
		log  string
	}{"a": {1, "no network\n"}, "b": {0, "installed\n"}, "c": {0, "installed\n"}} {
		rec, raw := record(t, folder, passFirst, id)
		if log, _ := readFile(t, folder, "first/"+id+"/install.log"); len(rec.Install) != 1 || *rec.Install[0].Exit != want.exit || log != want.log {
			t.Errorf("%s: result.json %s and install.log %q, want exit %d and %q", id, raw, log, want.exit, want.log)
		}
	}
}

// TestASecondRunOfACheckStartsFromANewCopy: a locked check that fails on its app runs again
// in a new copy of the installation, also as the only step of its pass.
func TestASecondRunOfACheckStartsFromANewCopy(t *testing.T) {
	m := lockedChecks("ac-1-1")
	m.Install = []stepmanifest.Install{{Command: "sh install.sh", Minutes: 1}}
	c := newAppCase(t, m)
	c.run.start = startsApp("qory-app:8080")
	runs := 0
	c.run.do = func(_ context.Context, spec session.StepSpec) (*session.StepResult, error) {
		if isInstall(spec) {
			writeIn(t, spec.Dir, "installed", "i")
			return exited(0, "installed\n"), nil
		}
		if got := filesIn(t, spec.Dir); !slices.Contains(got, "installed=i") || slices.ContainsFunc(got, func(f string) bool { return strings.HasPrefix(f, "left") }) {
			t.Errorf("run %d starts with %q, want the installation alone", runs+1, got)
		}
		writeIn(t, spec.Dir, "left", "l")
		runs++
		return exited(2-runs, ""), nil
	}
	folder, _, err := runSteps(t.Context(), c.s)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"start app start/first", "step first, install[0]", "step first/ac-1-1", "step first/ac-1-1", "remove app"}; !slices.Equal(c.run.calls, want) {
		t.Errorf("calls %q, want %q", c.run.calls, want)
	}
	if rec, raw := record(t, folder, passFirst, "ac-1-1"); *rec.Exit != 0 || len(rec.Install) != 1 {
		t.Errorf("result.json %s, want the second run with the install", raw)
	}
	if log, _ := readFile(t, folder, "first/ac-1-1/install.log"); log != "installed\n" {
		t.Errorf("install.log %q, want the install's output", log)
	}
}

// TestAStoppedStepDoesNotStopTheInstallation: a step that stops for its places runs nothing,
// before the installation and after it, and the other steps run.
func TestAStoppedStepDoesNotStopTheInstallation(t *testing.T) {
	for _, id := range []string{"a", "c"} {
		sc := newStepCase(t, threeSteps())
		sc.clones.stop = map[string]string{"first/" + id: "Replace the link."}
		folder, stops, err := runSteps(t.Context(), sc.s)
		if err != nil || len(stops) != 1 || stops[0].step != "first/"+id {
			t.Fatalf("%s: %v, stops %q", id, err, stops)
		}
		if rec, raw := record(t, folder, passFirst, id); rec.State != "stopped" || len(rec.Install) != 0 {
			t.Errorf("%s: result.json %s, want the stop", id, raw)
		}
		if len(sc.run.specs) != 3 || !isInstall(sc.run.specs[0]) {
			t.Errorf("%s: calls %q, want one install and two steps", id, sc.run.calls)
		}
	}
}

// TestTheInstallationGoesOnAnError: an error of a step after the installation leaves nothing
// in the clones' folder.
func TestTheInstallationGoesOnAnError(t *testing.T) {
	sc := newStepCase(t, threeSteps())
	sc.run.do = func(_ context.Context, spec session.StepSpec) (*session.StepResult, error) {
		if spec.Name == "step first/b" {
			return nil, errors.New("the wall failed")
		}
		return exited(0, ""), nil
	}
	if _, _, err := runSteps(t.Context(), sc.s); err == nil {
		t.Fatal("no error; want the wall's")
	}
	if left, err := os.ReadDir(sc.s.clonesDir); err != nil || len(left) != 0 {
		t.Errorf("the clones' folder has %v, %v, want nothing", left, err)
	}
}

// TestTheTimeLimitBeforeTheCommandOfACopiedStep: a step that starts from the kept copy, and
// whose container did not start in time, ran nothing.
func TestTheTimeLimitBeforeTheCommandOfACopiedStep(t *testing.T) {
	sc := newStepCase(t, threeSteps())
	ctx := newLimitCtx()
	sc.run.do = func(_ context.Context, spec session.StepSpec) (*session.StepResult, error) {
		if spec.Name == "step first/b" {
			ctx.end()
			return nil, context.DeadlineExceeded
		}
		return exited(0, ""), nil
	}
	_, stops, err := runSteps(ctx, sc.s)
	if want := []string{textStepTimeBefore, textStepTimeBefore}; err != nil || !slices.Equal(stopLines(stops), want) {
		t.Errorf("stops %q, %v, want %q", stops, err, want)
	}
}

// TestTheTimeLimitDuringTheCopyOfAnInstallation: the step that installed gets the time stop,
// and no other step runs.
func TestTheTimeLimitDuringTheCopyOfAnInstallation(t *testing.T) {
	sc := newStepCase(t, threeSteps())
	ctx := newLimitCtx()
	sc.clones.files["src/app.js"] = "app\n"
	sc.run.do = func(context.Context, session.StepSpec) (*session.StepResult, error) {
		ctx.end()
		return exited(0, ""), nil
	}
	_, stops, err := runSteps(ctx, sc.s)
	if want := []string{textStepTimeDuring, textStepTimeBefore, textStepTimeBefore}; err != nil || !slices.Equal(stopLines(stops), want) {
		t.Errorf("stops %q, %v, want %q", stops, err, want)
	}
	if left, err := os.ReadDir(sc.s.clonesDir); err != nil || len(left) != 0 || len(sc.run.specs) != 1 {
		t.Errorf("the clones' folder has %v, %v, after %d containers, want nothing and one", left, err, len(sc.run.specs))
	}
}

// TestCopyInstallLeavesNoPart: a copy whose home folder cannot be read removes the clone's
// copy, and its line starts with the fix.
func TestCopyInstallLeavesNoPart(t *testing.T) {
	top := t.TempDir()
	writeIn(t, top, "clone/f", "f")
	err := copyInstall(t.Context(), filepath.Join(top, "clone"), filepath.Join(top, "none"), filepath.Join(top, "to"), filepath.Join(top, "to.home"))
	if err == nil || !strings.HasPrefix(err.Error(), textStepDisk+"qory could not prepare the copy of a step.\n") || strings.Contains(err.Error(), "qory run prepare") {
		t.Errorf("%v, want the line of a copy", err)
	}
	if _, err := os.Lstat(filepath.Join(top, "to")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the copy of the clone stayed: %v", err)
	}
}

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
	// Each of the two passes runs every install, then the command of each step.
	if n := len(m.Steps) + len(m.PutBack.Steps) + 2*len(m.Install); len(sc.run.specs) != n {
		t.Fatalf("%d step containers, want %d", len(sc.run.specs), n)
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
	if installs != 2*len(m.Install) {
		t.Errorf("%d install containers, want %d", installs, 2*len(m.Install))
	}
}
