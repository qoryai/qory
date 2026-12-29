//go:build unix

package cmd

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/qoryai/forager/session"

	"github.com/qoryai/qory/internal/commitcopy"
	"github.com/qoryai/qory/internal/foragerdir"
	"github.com/qoryai/qory/internal/job"
	"github.com/qoryai/qory/internal/stepmanifest"
	"github.com/qoryai/qory/internal/testenv"
)

// processCase is a [stepCase] whose steps are processes on this computer. The clones have no
// commit: checkout is a path that the environment has.
type processCase struct {
	*stepCase
	runner *processSteps
	log    *bytes.Buffer
	// checkout is the member's checkout, top the folder that the commands write to as $TOP,
	// and compose the folder with a file for each project that the fake docker has.
	checkout, top, compose string
	port                   int
}

func newProcessCase(t *testing.T, m *stepmanifest.Manifest) *processCase {
	t.Helper()
	top, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	c := &processCase{stepCase: newStepCase(t, m), log: &bytes.Buffer{}, top: top, checkout: filepath.Join(top, "shop"),
		compose: fakeDocker(t), port: freePort(t)}
	for _, dir := range []string{"shop", "run", "home"} {
		if err := os.Mkdir(filepath.Join(top, dir), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	gitIn(t, c.checkout, "init", "--quiet")
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	c.runner = &processSteps{run: foragerdir.Dir(filepath.Join(top, "run")), log: c.log, checkout: c.checkout, env: []string{
		"PATH=" + os.Getenv("PATH"), "HOME=" + filepath.Join(top, "home"), "TOP=" + top, "SELF=" + self, "BIN=" + c.checkout + "/bin",
		"APP_PORT=" + strconv.Itoa(c.port)}}
	c.s.run = c.runner
	c.s.spec = session.SessionSpec{Dir: c.checkout, HarnessHome: filepath.Join(top, "home")}
	t.Cleanup(func() { c.runner.RemoveApp(context.Background()) })
	return c
}

// fakeDocker puts a docker first on the PATH that knows the containers of Compose projects
// alone, and returns the folder with a file for each project.
func fakeDocker(t *testing.T) string {
	t.Helper()
	bin, projects := t.TempDir(), t.TempDir()
	script := `#!/bin/sh
cd '` + projects + `' || exit 1
case "$1 $2" in
"compose up") echo "$PWD" >"$COMPOSE_PROJECT_NAME" ;;
"ps -aq") name=${4##*=}; if [ -e "$name" ]; then echo "$name"; fi ;;
"rm -f") shift 3; rm "$@" ;;
esac
`
	if err := os.WriteFile(filepath.Join(bin, "docker"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	return projects
}

// freePort is a port of localhost that no program listens on.
func freePort(t *testing.T) int {
	t.Helper()
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}

// read is the content of the file rel in the case's top.
func (c *processCase) read(t *testing.T, rel string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(c.top, rel))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// gone fails the test when a process whose id is a line of the file rel still runs.
func (c *processCase) gone(t *testing.T, rel string) {
	t.Helper()
	pids := strings.Fields(c.read(t, rel))
	if len(pids) == 0 {
		t.Fatalf("%s has no process", rel)
	}
	for _, text := range pids {
		pid, err := strconv.Atoi(text)
		if err != nil {
			t.Fatal(err)
		}
		if !testenv.Gone(pid) {
			t.Errorf("process %d of %s still runs", pid, rel)
		}
	}
}

// clean fails the test when a clone, a copy's folder or a Compose project is left.
func (c *processCase) clean(t *testing.T) {
	t.Helper()
	for _, dir := range []string{c.s.clonesDir, string(c.runner.run), c.compose} {
		if left := names(t, dir); len(left) != 0 {
			t.Errorf("%s still has %q", dir, left)
		}
	}
}

// helperArgs are the arguments that the test binary was started with as the helper name, nil
// for none. The binary keeps no variable for them: TestMain sets a fixed environment.
func helperArgs(name string) []string {
	if i := slices.Index(os.Args, "--"); i >= 0 && i+1 < len(os.Args) && os.Args[i+1] == name {
		return os.Args[i+2:]
	}
	return nil
}

// startApp is the start command of an app that starts a child and a Compose project, and
// serves the file page of its folder.
const startApp = `sleep 300 & echo "$! $$" >>"$TOP/app"; docker compose up; exec "$SELF" -test.run='^TestAppHelper$' -- app "$APP_PORT"`

// TestAppHelper is no test: it is the app of the tests, see [startApp].
func TestAppHelper(t *testing.T) {
	args := helperArgs("app")
	if args == nil {
		t.Skip("the app of other tests")
	}
	fmt.Println("listening")
	t.Fatal(http.ListenAndServe("127.0.0.1:"+args[0], http.FileServer(http.Dir("."))))
}

// withApp makes the case start an app with command, whose clones have the file page.
func (c *processCase) withApp(command string) {
	c.s.manifest.Start = &stepmanifest.Start{Command: command, Port: c.port, Minutes: 1}
	c.clones.files["page"] = "from the commit"
}

// getPage is the command of a step that reads the file page from the app of its pass.
const getPage = `curl -sS -f "${QORY_APP_ADDRESS}page" >"$QORY_STEP_OUTPUT/page"`

// numbers are the members of a record that differ from run to run.
var numbers = regexp.MustCompile(`"(ms|seconds)":\s*[0-9]+`)

// tree is each file below dir with its content, without its times.
func tree(t *testing.T, dir string) map[string]string {
	t.Helper()
	files := map[string]string{}
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := os.ReadFile(p)
		rel, _ := filepath.Rel(dir, p)
		files[rel] = numbers.ReplaceAllString(string(b), `"$1":0`)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}

// TestTheRecordsAreThoseOfAMachine runs one manifest with containers' results, as Forager
// reports them, and with processes: an install, a step that passes, one that fails, one that
// a signal ends, one that exits as a shell does whose command a signal ended, and an app. Every file of the results
// is the same but for the times.
func TestTheRecordsAreThoseOfAMachine(t *testing.T) {
	steps := []struct {
		id, command string
		code        int
		output      string
	}{
		{"passes", `echo ok; mkdir out; echo done >out/r; echo x >"$QORY_STEP_OUTPUT/x"`, 0, "ok\n"},
		{"fails", `echo no >&2; echo changed >locked; exit 3`, 3, "no\n"},
		{"signal", `kill -9 $$`, 137, ""},
		{"child", `exit 143`, 143, ""},
	}
	manifest := func() *stepmanifest.Manifest {
		m := &stepmanifest.Manifest{Install: []stepmanifest.Install{{Command: "echo installed; echo i >installed", Minutes: 1}}}
		for _, s := range steps {
			m.Steps = append(m.Steps, stepmanifest.Step{ID: s.id, Command: s.command, ResultFile: "out/r", Minutes: 1,
				ReadOnly: []stepmanifest.Place{{Path: "locked"}}})
		}
		return m
	}
	here := newProcessCase(t, manifest())
	here.withApp(startApp)
	here.clones.files["locked"] = "locked"
	got, _, err := runSteps(t.Context(), here.s)
	if err != nil {
		t.Fatal(err)
	}

	machine := newAppCase(t, manifest())
	machine.clones.files = here.clones.files
	machine.run.start = func(context.Context, session.AppSpec) (*session.AppResult, error) {
		return &session.AppResult{Address: "qory-app:1", Output: []byte("listening\n")}, nil
	}
	machine.run.do = func(_ context.Context, spec session.StepSpec) (*session.StepResult, error) {
		if isInstall(spec) {
			return exited(0, "installed\n"), nil
		}
		i := slices.IndexFunc(steps, func(s struct {
			id, command string
			code        int
			output      string
		}) bool {
			return spec.Name == "step first/"+s.id
		})
		switch steps[i].id {
		case "passes":
			writeIn(t, spec.Dir, "out/r", "done\n")
			writeIn(t, outputOf(spec), "x", "x\n")
		case "fails":
			writeIn(t, spec.Dir, "locked", "changed\n")
		}
		res := exited(steps[i].code, steps[i].output)
		if res.ExitCode > 128 {
			res.Signal = res.ExitCode - 128
		}
		return res, nil
	}
	want, _, err := runSteps(t.Context(), machine.s)
	if err != nil {
		t.Fatal(err)
	}
	gotFiles, wantFiles := tree(t, got), tree(t, want)
	for name, text := range wantFiles {
		if gotFiles[name] != text {
			t.Errorf("%s:\n%s\nwant\n%s", name, gotFiles[name], text)
		}
	}
	if len(gotFiles) != len(wantFiles) {
		t.Errorf("%d files, want %d", len(gotFiles), len(wantFiles))
	}
	here.clean(t)
}

// shortLimit gives each step limit in place of its whole minutes.
type shortLimit struct {
	*processSteps
	limit time.Duration
}

func (r shortLimit) RunStep(ctx context.Context, spec session.StepSpec) (*session.StepResult, error) {
	spec.Timeout = r.limit
	return r.processSteps.RunStep(ctx, spec)
}

// TestAStepOverItsLimitEndsWithItsChildren: the record says so, as on a machine.
func TestAStepOverItsLimitEndsWithItsChildren(t *testing.T) {
	m := oneStep()
	m.Steps[0].Command = `docker compose up; sleep 300 & echo "$! $$" >"$TOP/pids"; wait`
	c := newProcessCase(t, m)
	c.s.run = shortLimit{c.runner, time.Second}
	folder, _, err := runSteps(t.Context(), c.s)
	if err != nil {
		t.Fatal(err)
	}
	rec, raw := record(t, folder, passFirst, "a")
	if rec.TimedOut == nil || !*rec.TimedOut || rec.Limit == nil || *rec.Limit != limitMinutes || rec.Signal == nil || *rec.Signal != 15 || rec.Exit != nil {
		t.Errorf("result.json %s, want signal 15 at the limit", raw)
	}
	c.gone(t, "pids")
	c.clean(t)
}

// TestACommandHasThePathsOfThisComputer: a step has the member's home folder, the harness and
// the inputs at their places, the paths of its clone in its variables, and a Compose project
// of its own.
func TestACommandHasThePathsOfThisComputer(t *testing.T) {
	m := oneStep()
	m.Inputs = []string{"check-inputs"}
	m.Steps[0].Harness = true
	m.Steps[0].Command = `cat /opt/qory/harness/rules "$QORY_STEP_INPUTS/check-inputs/i"; echo "$HOME"; echo "$BIN"; pwd -P; echo "$COMPOSE_PROJECT_NAME"`
	c := newProcessCase(t, m)
	// As the mount point of a disk image can have a space.
	c.s.clonesDir = filepath.Join(c.top, "steps 1")
	if err := os.Mkdir(c.s.clonesDir, 0o700); err != nil {
		t.Fatal(err)
	}
	c.s.snapshot = filepath.Join(c.top, "snapshot")
	writeIn(t, c.top, "home/rules", "rules\n")
	writeIn(t, c.s.snapshot, "check-inputs/i", "input\n")
	folder, _, err := runSteps(t.Context(), c.s)
	if err != nil {
		t.Fatal(err)
	}
	log, _ := readFile(t, folder, "first/a/log")
	clone := filepath.Join(c.s.clonesDir, "first-a")
	want := []string{"rules", "input", filepath.Join(c.top, "home"), clone + "/bin", clone}
	lines := strings.Split(strings.TrimSpace(log), "\n")
	if len(lines) != 6 || !slices.Equal(lines[:5], want) || !strings.HasPrefix(lines[5], "qory-job-") {
		t.Errorf("the command wrote\n%s\nwant %q and a project", log, want)
	}
	if want := "[qory] step first/a\n" + log; c.log.String() != want {
		t.Errorf("the log has\n%s\nwant\n%s", c.log, want)
	}
}

// TestTheAppRunsForItsPass: the steps of each pass reach the app of that pass, which serves
// its copy, and after the pass its processes, its Compose project and its copy are gone.
func TestTheAppRunsForItsPass(t *testing.T) {
	m := putBackManifest()
	for i := range m.Steps {
		m.Steps[i].Command = getPage
	}
	c := newProcessCase(t, m)
	c.withApp(startApp)
	folder, stops, err := runSteps(t.Context(), c.s)
	if err != nil || len(stops) != 0 {
		t.Fatalf("%v, stops %q", err, stopLines(stops))
	}
	for _, pass := range []string{passFirst, passSecond} {
		if got, want := numbers.ReplaceAllString(startJSON(t, folder, pass), `"$1":0`), `{"pass":"`+pass+`","result":"started","seconds":0,"cause":null,"exit":null,"signal":null,"skipped":[],"pulled":[]}`; got != want {
			t.Errorf("start.json %s\nwant %s", got, want)
		}
		id := m.PutBack.Steps[0]
		if page, _ := readFile(t, folder, pass+"/"+id+"/output/page"); page != "from the commit" {
			t.Errorf("%s/%s read %q from the app", pass, id, page)
		}
	}
	if starts := strings.Count(c.read(t, "app"), "\n"); starts != 2 {
		t.Errorf("%d starts of the app, want 2", starts)
	}
	c.gone(t, "app")
	c.clean(t)
}

// TestAnAppThatDoesNotStartHere: one that ends early, and one whose port never opens. Each
// step of the pass has the cause, and nothing is left.
func TestAnAppThatDoesNotStartHere(t *testing.T) {
	for _, tt := range []struct{ name, command, result, cause string }{
		{"exit", `echo broken; sleep 300 >/dev/null 2>&1 & echo $! >"$TOP/app"; docker compose up; exit 4`, appFailed, "Fix the app's start command: it exited with 4 before port %d opened."},
		{"signal", `echo $$ >"$TOP/app"; echo broken; kill -9 $$`, appFailed, "Fix the app's start command: signal KILL stopped it before port %d opened."},
		{"time", `echo broken; sleep 300 & echo "$! $$" >"$TOP/app"; docker compose up; wait`, appTimedOut,
			"Make the app listen on localhost, or give its start more than 1 second: port %d did not open in time."},
	} {
		t.Run(tt.name, func(t *testing.T) {
			c := newProcessCase(t, oneStep())
			c.withApp(tt.command)
			c.s.run = shortStart{c.runner}
			folder, stops, err := runSteps(t.Context(), c.s)
			if err != nil {
				t.Fatal(err)
			}
			want := fmt.Sprintf(tt.cause, c.port)
			if got := stopLines(stops); !slices.Equal(got, []string{want}) {
				t.Errorf("stops %q, want %q", got, want)
			}
			if got := startJSON(t, folder, passFirst); !strings.Contains(got, `"result":"`+tt.result+`"`) || !strings.Contains(got, want) {
				t.Errorf("start.json %s", got)
			}
			if log, _ := readFile(t, folder, "first/start.log"); log != "broken\n" {
				t.Errorf("start.log %q", log)
			}
			c.gone(t, "app")
			c.clean(t)
		})
	}
}

// shortStart gives the start of an app one second in place of its whole minutes.
type shortStart struct{ *processSteps }

func (r shortStart) StartApp(ctx context.Context, spec session.AppSpec) (*session.AppResult, error) {
	spec.Timeout = time.Second
	return r.processSteps.StartApp(ctx, spec)
}

// TestATakenPortStartsNothing: a program of the member listens on the app's port, on IPv4 or
// on IPv6 alone. The steps end with the text about it, without results.
func TestATakenPortStartsNothing(t *testing.T) {
	for _, tt := range []struct{ network, host string }{{"tcp4", "127.0.0.1"}, {"tcp6", "::1"}} {
		t.Run(tt.network, func(t *testing.T) {
			m := oneStep()
			m.Steps[0].Command = `echo ran >"$TOP/ran"`
			c := newProcessCase(t, m)
			l, err := net.Listen(tt.network, net.JoinHostPort(tt.host, strconv.Itoa(c.port)))
			if err != nil {
				t.Skip("this computer has no such address: ", err)
			}
			defer l.Close()
			c.withApp(`echo ran >"$TOP/ran"`)
			folder, _, err := runSteps(t.Context(), c.s)
			want := fmt.Sprintf("Show the user: Stop what runs on port %d, then start the checks again: the app needs this port.", c.port)
			if err == nil || err.Error() != want || folder != "" {
				t.Errorf("%q, %v, want %q", folder, err, want)
			}
			if _, err := os.Stat(filepath.Join(c.top, "ran")); err == nil {
				t.Error("a command ran")
			}
			c.clean(t)
		})
	}
}

// TestAnAppThatEndsDuringTheSteps: the step that failed and those left have the app's end.
func TestAnAppThatEndsDuringTheSteps(t *testing.T) {
	m := putBackManifest()
	m.PutBack = nil
	m.Steps[0].Command = getPage + `; kill -9 $(cat "$TOP/app"); sleep 1; exit 1`
	c := newProcessCase(t, m)
	c.withApp(startApp)
	folder, stops, err := runSteps(t.Context(), c.s)
	if err != nil {
		t.Fatal(err)
	}
	if len(stops) != len(m.Steps) || !strings.Contains(stops[0].line, "Fix the app: signal KILL stopped it during the checks.") {
		t.Errorf("stops %q", stopLines(stops))
	}
	if got := startJSON(t, folder, passFirst); !strings.Contains(got, `"signal":9,"oom_killed":false`) {
		t.Errorf("start.json %s", got)
	}
	c.clean(t)
}

// TestACancelEndsTheStepAndTheApp: with the context, the step, the app and their children end,
// and what they made in Docker goes. The caller removes the app, as after each error.
func TestACancelEndsTheStepAndTheApp(t *testing.T) {
	m := oneStep()
	m.Steps[0].Command = `docker compose up; sleep 300 & echo "$! $$" >"$TOP/step"; touch "$TOP/ready"; wait`
	c := newProcessCase(t, m)
	c.withApp(startApp)
	ctx, cancel := context.WithCancel(t.Context())
	go func() {
		for ctx.Err() == nil {
			if _, err := os.Stat(filepath.Join(c.top, "ready")); err == nil {
				cancel()
			}
			time.Sleep(20 * time.Millisecond)
		}
	}()
	time.AfterFunc(30*time.Second, cancel)
	folder, _, err := runSteps(ctx, c.s)
	if folder != "" || !errors.Is(err, context.Canceled) {
		t.Fatalf("%q, %v, want the cancel", folder, err)
	}
	if err := c.runner.RemoveApp(ctx); err != nil {
		t.Fatal(err)
	}
	c.gone(t, "step")
	c.gone(t, "app")
	c.clean(t)
}

// TestAnAppThatTheCallEndsFailsNoPass: at the deadline of the call qory ends the app.
func TestAnAppThatTheCallEndsFailsNoPass(t *testing.T) {
	c := newProcessCase(t, oneStep())
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	dir := filepath.Join(c.s.clonesDir, "first.app")
	writeIn(t, dir, "page", "page")
	if _, err := c.runner.StartApp(ctx, session.AppSpec{Name: "app start/first", CopyDir: dir,
		Command: []string{"sh", "-c", startApp}, Port: c.port, Timeout: time.Minute}); err != nil {
		t.Fatal(err)
	}
	cancel()
	<-c.runner.app.ended
	if err := c.runner.RemoveApp(ctx); err != nil || len(c.runner.ended) != 0 {
		t.Errorf("%v, the app ended by itself: %+v", err, c.runner.ended)
	}
	c.gone(t, "app")
	c.clean(t)
}

// TestCrashHelper is no test: it is the server that [TestAfterACrashNothingIsLeft] kills.
func TestCrashHelper(t *testing.T) {
	args := helperArgs("crash")
	if args == nil {
		t.Skip("the server of another test")
	}
	top := args[0]
	t.Setenv("PATH", args[1])
	run := foragerdir.Dir(filepath.Join(top, "run"))
	jobs, err := job.Open(run)
	if err != nil {
		t.Fatal(err)
	}
	err = jobs.Start("steps", func(ctx context.Context, log io.Writer) (any, error) {
		r := &processSteps{run: run, log: log, checkout: filepath.Join(top, "shop"), env: append(os.Environ(), "TOP="+top)}
		return r.RunStep(ctx, session.StepSpec{Name: "step first/a", Dir: filepath.Join(top, "clone"), Timeout: time.Hour,
			Command: []string{"/bin/sh", "-c", `docker compose up; sleep 300 & echo "$! $$" >"$TOP/pids"; touch "$TOP/ready"; wait`}})
	})
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(time.Minute)
}

// TestAfterACrashNothingIsLeft kills the server while a step runs. The next opening of the
// run's jobs ends the step's processes, and RemoveLeft removes its Compose project.
func TestAfterACrashNothingIsLeft(t *testing.T) {
	c := newProcessCase(t, oneStep())
	if err := os.Mkdir(filepath.Join(c.top, "clone"), 0o700); err != nil {
		t.Fatal(err)
	}
	server := exec.Command(os.Args[0], "-test.run=^TestCrashHelper$", "--", "crash", c.top, os.Getenv("PATH"))
	if err := server.Start(); err != nil {
		t.Fatal(err)
	}
	for wait := time.Now().Add(30 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if _, err := os.Stat(filepath.Join(c.top, "ready")); err == nil {
			break
		}
		if time.Now().After(wait) {
			t.Error("the step did not start")
			break
		}
	}
	server.Process.Kill()
	server.Wait()
	if len(names(t, c.compose)) != 1 {
		t.Error("the killed server left no Compose project to remove")
	}
	jobs, err := job.Open(c.runner.run)
	if err != nil {
		t.Fatal(err)
	}
	defer jobs.Close()
	c.gone(t, "pids")
	err = commitcopy.RemoveLeft(c.runner.run)
	if left := names(t, c.compose); err != nil || len(left) != 0 {
		t.Errorf("%v, Docker still has %q", err, left)
	}
}
