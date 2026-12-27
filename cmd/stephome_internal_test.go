package cmd

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/qoryai/forager/session"
	"github.com/qoryai/forager/wall"

	"github.com/qoryai/qory/internal/runcopy"
	"github.com/qoryai/qory/internal/stepmanifest"
)

// homeOf is the home folder of the step of spec on this machine: the path of the one bind
// that spec shows at [stepHome], which must be writable.
func homeOf(t *testing.T, spec session.StepSpec) string {
	t.Helper()
	var found []wall.Mount
	for _, m := range spec.Mounts {
		if m.Target == stepHome {
			found = append(found, m)
		}
	}
	if len(found) != 1 || found[0].ReadOnly || !filepath.IsAbs(found[0].Path) {
		t.Fatalf("%s binds %+v at %s, want one writable folder", spec.Name, found, stepHome)
	}
	return found[0].Path
}

// fillHome writes to home what a tool leaves there: a file in a folder, and a folder that
// its owner cannot write, which a removal must make writable first.
func fillHome(t *testing.T, home string) {
	t.Helper()
	writeIn(t, home, ".cache/tool/bin", "tool\n")
	writeIn(t, home, "locked/file", "x\n")
	if err := os.Chmod(filepath.Join(home, "locked"), 0o500); err != nil {
		t.Fatal(err)
	}
}

// shellOf runs the command of spec with this machine's shell in the step's folder, as the
// step container would, with env alone as its variables, and returns what it wrote. With
// bound true, each argument that is [stepHome] is the step's home folder on this machine
// instead, as the container's bind shows that folder at stepHome.
func shellOf(t *testing.T, spec session.StepSpec, bound bool, env ...string) string {
	t.Helper()
	args := slices.Clone(spec.Command[1:])
	if bound {
		home := homeOf(t, spec)
		for i, a := range args {
			if a == stepHome {
				args[i] = home
			}
		}
	}
	cmd := exec.Command(spec.Command[0], args...)
	cmd.Dir, cmd.Env = spec.Dir, append([]string{"PATH=/usr/bin:/bin"}, env...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Errorf("%s failed: %v, %q", spec.Name, err, out)
	}
	return string(out)
}

// TestAStepsHomeIsRemovedOnEveryReturn is a step whose container wrote to the step's home
// folder, and a command that wrote to its output folder, for each way that the step
// returns: the clones' folder has neither the home, the output folder nor the clone
// afterwards.
func TestAStepsHomeIsRemovedOnEveryReturn(t *testing.T) {
	type end func(ctx *limitCtx, cancel context.CancelFunc, spec session.StepSpec) (*session.StepResult, error)
	timedOut := exited(-1, "")
	timedOut.TimedOut = true
	for _, c := range []struct {
		name    string
		install bool
		end     end
		// failed is true when runSteps returns an error.
		failed bool
	}{
		{"the command passes", false, func(*limitCtx, context.CancelFunc, session.StepSpec) (*session.StepResult, error) {
			return exited(0, ""), nil
		}, false},
		{"the command fails", false, func(*limitCtx, context.CancelFunc, session.StepSpec) (*session.StepResult, error) {
			return exited(1, ""), nil
		}, false},
		{"an install fails", true, func(*limitCtx, context.CancelFunc, session.StepSpec) (*session.StepResult, error) {
			return exited(1, ""), nil
		}, false},
		{"the step's minutes end the command", false, func(*limitCtx, context.CancelFunc, session.StepSpec) (*session.StepResult, error) {
			return timedOut, nil
		}, false},
		{"the run's time limit ends the command", false, func(ctx *limitCtx, _ context.CancelFunc, _ session.StepSpec) (*session.StepResult, error) {
			ctx.end()
			return exited(-1, ""), context.DeadlineExceeded
		}, false},
		{"the run's time limit ends an install", true, func(ctx *limitCtx, _ context.CancelFunc, _ session.StepSpec) (*session.StepResult, error) {
			ctx.end()
			return nil, context.DeadlineExceeded
		}, false},
		{"a stop of the run", false, func(_ *limitCtx, cancel context.CancelFunc, _ session.StepSpec) (*session.StepResult, error) {
			cancel()
			return exited(-1, ""), context.Canceled
		}, true},
		{"an error of the wall", false, func(*limitCtx, context.CancelFunc, session.StepSpec) (*session.StepResult, error) {
			return nil, errors.New("the wall failed")
		}, true},
		{"an error of an install", true, func(*limitCtx, context.CancelFunc, session.StepSpec) (*session.StepResult, error) {
			return nil, errors.New("the wall failed")
		}, true},
		{"a command with no result", false, func(*limitCtx, context.CancelFunc, session.StepSpec) (*session.StepResult, error) {
			return nil, nil
		}, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			m := oneStep()
			if c.install {
				m.Install = []stepmanifest.Install{{Command: "sh install.sh", Minutes: 1}}
			}
			sc := newStepCase(t, m)
			// The run's time limit and a stop of the run are two contexts: a context made from
			// limit would learn of its end only after a moment.
			limit := newLimitCtx()
			stopped, cancel := context.WithCancel(context.Background())
			defer cancel()
			var ctx context.Context = limit
			if c.name == "a stop of the run" {
				ctx = stopped
			}
			var home, output string
			sc.run.do = func(_ context.Context, spec session.StepSpec) (*session.StepResult, error) {
				home = homeOf(t, spec)
				fillHome(t, home)
				for _, m := range spec.Mounts {
					if m.Target == stepOutput {
						output = m.Path
						fillHome(t, output)
					}
				}
				return c.end(limit, cancel, spec)
			}
			if _, _, err := runSteps(ctx, sc.s); (err != nil) != c.failed {
				t.Fatalf("runSteps: %v, want an error: %v", err, c.failed)
			}
			if len(sc.run.specs) != 1 || home == "" {
				t.Fatalf("%d step containers ran with the home %q, want one with a home", len(sc.run.specs), home)
			}
			if _, err := os.Lstat(home); !errors.Is(err, fs.ErrNotExist) {
				t.Errorf("the home folder stayed after the step: %v", err)
			}
			if output != "" {
				if _, err := os.Lstat(output); !errors.Is(err, fs.ErrNotExist) {
					t.Errorf("the output folder stayed after the step: %v", err)
				}
			} else if !c.install {
				t.Errorf("the command had no output folder")
			}
			if left, err := os.ReadDir(sc.s.clonesDir); err != nil || len(left) != 0 {
				t.Errorf("the clones' folder has %v after the step, %v, want nothing", left, err)
			}
		})
	}
}

// TestAStepWhoseCloneStopsGetsNoHome is a step that does not run: no home folder is made.
func TestAStepWhoseCloneStopsGetsNoHome(t *testing.T) {
	sc := newStepCase(t, oneStep())
	sc.clones.stop = map[string]string{"first/a": "Run on Linux, then run again."}
	if _, _, err := runSteps(context.Background(), sc.s); err != nil {
		t.Fatal(err)
	}
	if left, err := os.ReadDir(sc.s.clonesDir); err != nil || len(left) != 0 || len(sc.run.specs) != 0 {
		t.Errorf("the clones' folder has %v, %v, after %d containers, want nothing and none", left, err, len(sc.run.specs))
	}
}

// TestEachStepStartsWithANewEmptyHome runs two installs and the command of each step of
// both passes. Each container of one step gets the same folder, writable at stepHome, and
// the same HOME argument. The folder is beside the step's clone, has mode 0700, and is
// empty when the step's first container starts: it has nothing that an earlier step, or
// the same step of the first pass, wrote. The clone's binds stay before the home's.
func TestEachStepStartsWithANewEmptyHome(t *testing.T) {
	m := putBackManifest()
	m.Install = []stepmanifest.Install{{Command: "sh install.sh", Minutes: 1},
		{Repository: "example-org/web", Command: "make deps", Minutes: 1}}
	sc := newStepCase(t, m)
	addWeb(sc)
	sc.clones.files["tests/b.sh"] = "locked\n"
	sc.clones.readOnly = []string{"tests/b.sh"}
	clones, err := filepath.EvalSymlinks(sc.s.clonesDir)
	if err != nil {
		t.Fatal(err)
	}
	// homes has the home folder of each step, by "<pass>/<id>", in the order they ran.
	homes := map[string]string{}
	var order []string
	sc.run.do = func(_ context.Context, spec session.StepSpec) (*session.StepResult, error) {
		step, _, _ := strings.Cut(strings.TrimPrefix(spec.Name, "step "), ",")
		home := homeOf(t, spec)
		// The length check comes first: a shorter command fails here, not in a panic.
		// The command of a step gets its output folder too, see TestRunStepsRunsEachStepInItsClone.
		text, mounts := installInFolder, 2
		if !isInstall(spec) {
			text, mounts = commandExports+installInFolder, 3
		}
		if want := []string{"/bin/sh", "-c", text, "sh", stepHome}; len(spec.Command) < len(want) ||
			!slices.Equal(spec.Command[:len(want)], want) {
			t.Errorf("%s runs %q, want %q first", spec.Name, spec.Command, want)
		}
		if n := len(spec.Mounts); n != mounts || !spec.Mounts[0].ReadOnly || spec.Mounts[0].Target != "" ||
			spec.Mounts[0].Path != filepath.Join(spec.Dir, "tests", "b.sh") {
			t.Errorf("%s binds %+v, want the clone's read_only place, then the home", spec.Name, spec.Mounts)
		}
		entries, err := os.ReadDir(home)
		if err != nil {
			t.Fatal(err)
		}
		var names []string
		for _, e := range entries {
			names = append(names, e.Name())
		}
		first, known := homes[step]
		if !known {
			homes[step] = home
			order = append(order, step)
			info, err := os.Lstat(home)
			if err != nil || !info.IsDir() || info.Mode().Perm() != 0o700 {
				t.Errorf("%s: the home is %v, %v, want a folder of mode 0700", spec.Name, info, err)
			}
			if filepath.Dir(home) != clones || filepath.Dir(spec.Dir) != clones || home == spec.Dir ||
				within(spec.Dir, home) || within(home, spec.Dir) {
				t.Errorf("%s: the home %q and the clone %q, want two folders in %q", spec.Name, home, spec.Dir, clones)
			}
			if len(names) != 0 {
				t.Errorf("%s: the home starts with %q, want an empty folder", spec.Name, names)
			}
		} else if home != first || !slices.Equal(names, []string{"written"}) {
			t.Errorf("%s: the home %q has %q, want %q with what the first install wrote", spec.Name, home, names, first)
		}
		writeIn(t, home, "written", step+"\n")
		return exited(0, ""), nil
	}
	if _, _, err := runSteps(context.Background(), sc.s); err != nil {
		t.Fatal(err)
	}
	if want := []string{"first/a", "first/b", "second/b"}; !slices.Equal(order, want) || len(sc.run.specs) != 9 {
		t.Fatalf("the steps %q in %d containers, want %q in 9", order, len(sc.run.specs), want)
	}
	if homes["first/a"] == homes["first/b"] || homes["first/b"] == homes["second/b"] || homes["first/a"] == homes["second/b"] {
		t.Errorf("the homes %q, want one for each step", homes)
	}
}

// TestRemovingAStepsHomeFollowsNoLink is a step that left links in its home folder to a
// folder and a file outside it, beside a folder that the first removal cannot delete: the
// home goes, and the folder outside keeps its files and its mode.
func TestRemovingAStepsHomeFollowsNoLink(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root deletes a folder of mode 0500 in one pass")
	}
	outside := t.TempDir()
	writeIn(t, outside, "keep.txt", "keep\n")
	writeIn(t, outside, "sealed/inner.txt", "inner\n")
	sealed := filepath.Join(outside, "sealed")
	if err := os.Chmod(sealed, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(sealed, 0o700) })
	sc := newStepCase(t, oneStep())
	var home string
	sc.run.do = func(_ context.Context, spec session.StepSpec) (*session.StepResult, error) {
		home = homeOf(t, spec)
		fillHome(t, home)
		for name, target := range map[string]string{"to-folder": outside, "to-file": filepath.Join(outside, "keep.txt"),
			"locked/to-sealed": sealed} {
			// locked already has mode 0500: the link goes in while it is writable.
			if err := os.Chmod(filepath.Join(home, "locked"), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(target, filepath.Join(home, filepath.FromSlash(name))); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.Chmod(filepath.Join(home, "locked"), 0o500); err != nil {
			t.Fatal(err)
		}
		return exited(0, ""), nil
	}
	if _, _, err := runSteps(context.Background(), sc.s); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(home); home == "" || !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the home %q stayed after the step: %v", home, err)
	}
	for rel, want := range map[string]string{"keep.txt": "keep\n", "sealed/inner.txt": "inner\n"} {
		if got, err := os.ReadFile(filepath.Join(outside, filepath.FromSlash(rel))); err != nil || string(got) != want {
			t.Errorf("%s outside the home is %q, %v, want %q", rel, got, err, want)
		}
	}
	if info, err := os.Lstat(sealed); err != nil || info.Mode().Perm() != 0o500 {
		t.Errorf("the folder outside the home is %v, %v, want its mode 0500", info, err)
	}
}

// TestTheCleanupOfAStoppedRunRemovesTheHome is a run that stops while a step container
// runs, with no return of the step: what removes the clones' folder, as the run's end
// does, removes the step's home folder with it, and follows no link in it.
func TestTheCleanupOfAStoppedRunRemovesTheHome(t *testing.T) {
	outside := t.TempDir()
	writeIn(t, outside, "keep.txt", "keep\n")
	sc := newStepCase(t, oneStep())
	plan := stepsPlanOf(sc)
	// As stepvolume.ClonesDir removes the folder of the clones on a disk image.
	plan.done = func() error { return runcopy.RemoveFolder(sc.s.clonesDir) }
	var home string
	sc.run.do = func(_ context.Context, spec session.StepSpec) (*session.StepResult, error) {
		home = homeOf(t, spec)
		fillHome(t, home)
		if err := os.Symlink(outside, filepath.Join(home, "to-folder")); err != nil {
			t.Fatal(err)
		}
		if !within(sc.s.clonesDir, home) && !within(filepath.Dir(spec.Dir), home) {
			t.Errorf("the home %q is outside the clones' folder %q", home, sc.s.clonesDir)
		}
		// The step has not returned: the run's cleanup finds the home as the step left it.
		plan.removeClones()
		if _, err := os.Lstat(home); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("the cleanup left the home: %v", err)
		}
		if _, err := os.Lstat(sc.s.clonesDir); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("the cleanup left the clones' folder: %v", err)
		}
		return nil, errors.New("the run stopped")
	}
	if _, _, err := runSteps(context.Background(), sc.s); err == nil || home == "" {
		t.Fatalf("runSteps: %v with the home %q, want the stop and a home", err, home)
	}
	if got, err := os.ReadFile(filepath.Join(outside, "keep.txt")); err != nil || string(got) != "keep\n" {
		t.Errorf("keep.txt outside the home is %q, %v", got, err)
	}
}

// TestASessionMountOfAStepHomeStopsTheRun is a session that would bind a step's home
// folder: the run stops before any step, as for the clones' folder that holds it.
func TestASessionMountOfAStepHomeStopsTheRun(t *testing.T) {
	sc := newStepCase(t, oneStep())
	spec := &runSpec{}
	spec.Dir = t.TempDir()
	spec.Mounts = []wall.Mount{{Path: filepath.Join(sc.s.clonesDir, passFirst+"-a"+stepHomeSuffix)}}
	_, err := runPlannedSteps(context.Background(), stepsPlanOf(sc), sc.run, spec, 1, func(string) {})
	if err == nil || !strings.HasPrefix(err.Error(), "A folder that the run binds overlaps the folder of the steps before the session.\n  The steps before the session run in ") || len(sc.run.specs) != 0 {
		t.Errorf("%v after %d steps, want the stop before any", err, len(sc.run.specs))
	}
}

// TestAnInstallAndTheCommandShareTheHome runs an install and the command of one step with
// this machine's shell, each with the step's home folder where the container shows it: the
// command reads the file that the install wrote under $HOME, in the run's repository and in
// a further one.
func TestAnInstallAndTheCommandShareTheHome(t *testing.T) {
	for _, repo := range []string{"", "example-org/web"} {
		m := oneStep()
		m.Install = []stepmanifest.Install{{Repository: repo, Command: `mkdir -p "$HOME/tools" && echo "it's a tool" > "$HOME/tools/t"`, Minutes: 1}}
		m.Steps[0].Repository, m.Steps[0].Command = repo, `mkdir out && cat "$HOME/tools/t" > out/r.xml`
		sc := newStepCase(t, m)
		addWeb(sc)
		sc.clones.files["lib/web/go.mod"] = "module web\n"
		sc.run.do = func(_ context.Context, spec session.StepSpec) (*session.StepResult, error) {
			return exited(0, shellOf(t, spec, true)), nil
		}
		folder, _, err := runSteps(context.Background(), sc.s)
		if err != nil {
			t.Fatal(err)
		}
		if got, _ := readFile(t, folder, "first/a/result"); got != "it's a tool\n" || len(sc.run.specs) != 2 {
			t.Errorf("repository %q: the Result file is %q after %d containers, want what the install wrote to its home",
				repo, got, len(sc.run.specs))
		}
	}
}

// TestEveryProcessOfAStepHasTheHome runs an install and the command of one step with this
// machine's shell, started with another HOME as an image sets one: the shell of each, a
// program that it starts and a shell below it have HOME set to stepHome. An install that
// sets HOME changes it for that install alone.
func TestEveryProcessOfAStepHasTheHome(t *testing.T) {
	for _, repo := range []string{"", "example-org/web"} {
		m := oneStep()
		m.Install = []stepmanifest.Install{
			{Repository: repo, Command: `echo "before $HOME"; HOME=/elsewhere; export HOME; sh -c 'echo "after $HOME"'`, Minutes: 1},
			{Repository: repo, Command: `echo "next $HOME"`, Minutes: 1}}
		m.Steps[0].Repository = repo
		m.Steps[0].Command = `echo "shell $HOME"; env | grep '^HOME='; sh -c 'echo "below $HOME"'`
		sc := newStepCase(t, m)
		addWeb(sc)
		sc.clones.files["lib/web/go.mod"] = "module web\n"
		sc.run.do = func(_ context.Context, spec session.StepSpec) (*session.StepResult, error) {
			return exited(0, shellOf(t, spec, false, "HOME=/home/of-the-image")), nil
		}
		folder, _, err := runSteps(context.Background(), sc.s)
		if err != nil {
			t.Fatal(err)
		}
		want := "before " + stepHome + "\nafter /elsewhere\nnext " + stepHome + "\n"
		if log, _ := readFile(t, folder, "first/a/install.log"); log != want {
			t.Errorf("repository %q: install.log %q, want %q", repo, log, want)
		}
		want = "shell " + stepHome + "\nHOME=" + stepHome + "\nbelow " + stepHome + "\n"
		if log, _ := readFile(t, folder, "first/a/log"); log != want {
			t.Errorf("repository %q: log %q, want %q", repo, log, want)
		}
	}
}

// TestTheHomeLinesStartWithTheirFix is a step whose home folder cannot be made, since a
// file has its name: the step's container does not run, the clone goes, and the line
// starts with its fix. The line of a home that cannot be removed has the same form.
func TestTheHomeLinesStartWithTheirFix(t *testing.T) {
	sc := newStepCase(t, oneStep())
	id := strings.Repeat("a", 30)
	sc.s.manifest.Steps[0].ID = id
	writeIn(t, sc.s.clonesDir, passFirst+"-"+id+stepHomeSuffix, "")
	_, _, err := runSteps(context.Background(), sc.s)
	want := textStepDisk + "qory could not make a step's home folder.\nThe step is first/" + id + ".\n"
	if err == nil || !strings.HasPrefix(err.Error(), want) || len(sc.run.specs) != 0 {
		t.Errorf("runSteps: %v after %d containers, want %q and none", err, len(sc.run.specs), want)
	}
	firstLineFits(t, err)
	if _, err := os.Lstat(filepath.Join(sc.s.clonesDir, passFirst+"-"+id)); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the clone stayed: %v", err)
	}
	err = fmt.Errorf(textStepHomeRemove, passFirst, id, fs.ErrPermission)
	if want := textStepDisk + "qory could not remove a step's home folder.\nThe step is first/" + id + ".\n"; !strings.HasPrefix(err.Error(), want) {
		t.Errorf("the line %q, want %q first", err, want)
	}
	firstLineFits(t, err)
}
