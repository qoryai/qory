package cmd

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/qoryai/forager/session"
	"github.com/qoryai/forager/wall"
	"github.com/qoryai/integrations/contracts"

	"github.com/qoryai/qory/internal/stepmanifest"
)

// newAppCase is a step case for m with start, whose app starts with "sh start.sh" on port
// 8080 within 4 minutes, and whose session has a checkout, a harness home, a writable mount
// and a read-only one, with a file that stands in for the wall's helper.
func newAppCase(t *testing.T, m *stepmanifest.Manifest) *stepCase {
	t.Helper()
	m.Start = &stepmanifest.Start{Command: "sh start.sh", Port: 8080, Minutes: 4}
	c := newStepCase(t, m)
	c.s.limits = wall.Limits{Memory: "1g"}
	c.s.spec = session.SessionSpec{Dir: t.TempDir(), HarnessHome: t.TempDir(),
		Mounts: []wall.Mount{{Path: t.TempDir()}, {Path: t.TempDir(), ReadOnly: true}}}
	c.run.env = []string{"APP_MODE=test"}
	c.s.helper = filepath.Join(t.TempDir(), "qory-linux")
	if err := os.WriteFile(c.s.helper, []byte("qory's Linux build"), 0o755); err != nil {
		t.Fatal(err)
	}
	return c
}

// startJSON is start.json of pass in folder, with no line end.
func startJSON(t *testing.T, folder, pass string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(folder, pass, "start.json"))
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSuffix(string(data), "\n")
}

// TestTheStepsOfAPassReachTheAppThatStarted: the app starts from the app copy of the pass
// before its steps, with the start's command, port and minutes, the session's SetupEnv and
// the run's limits; the copy is gone once StartApp returns. The step's command gets
// QORY_APP_ADDRESS, and the app goes after the pass's last step. start.json says started,
// with the pulled images, and start.log has the app's output.
func TestTheStepsOfAPassReachTheAppThatStarted(t *testing.T) {
	c := newAppCase(t, oneStep())
	digest := "sha256:" + strings.Repeat("a", 64)
	copied := false
	c.run.start = func(_ context.Context, spec session.AppSpec) (*session.AppResult, error) {
		_, err := os.Stat(spec.CopyDir)
		copied = err == nil
		return &session.AppResult{Address: "qory-app:8080", Output: []byte("listening on 8080\n"),
			Pulled: []session.PulledImage{{Image: "postgres:16", Digest: digest}}}, nil
	}
	folder, stops, err := runSteps(context.Background(), c.s)
	if err != nil || len(stops) != 0 {
		t.Fatalf("runSteps: %v, stops %q", err, stops)
	}
	if want := []string{"start app start/first", "step first/a", "remove app"}; !slices.Equal(c.run.calls, want) {
		t.Errorf("calls %q, want %q", c.run.calls, want)
	}
	clones, _ := filepath.EvalSymlinks(c.s.clonesDir)
	want := session.AppSpec{Name: "app start/first", CopyDir: filepath.Join(clones, "first.app"),
		Command: []string{"sh", "-c", "sh start.sh"}, Port: 8080, Timeout: 4 * time.Minute,
		Env: []string{"APP_MODE=test"}, Pull: []string{}, Limits: c.s.limits}
	if len(c.run.apps) != 1 || !reflect.DeepEqual(c.run.apps[0], want) {
		t.Errorf("apps %+v, want %+v", c.run.apps, want)
	}
	if _, err := os.Lstat(want.CopyDir); !copied || err == nil {
		t.Errorf("the copy was there at the start: %t, and is gone after it: %v", copied, err)
	}
	wantCommand := []string{"/bin/sh", "-c", commandExports + appInFolder, "sh", stepHome, ".", "make test",
		"http://localhost:8080/", "8080=qory-app:8080"}
	if !slices.Equal(c.run.specs[0].Command, wantCommand) {
		t.Errorf("the step's command %q, want %q", c.run.specs[0].Command, wantCommand)
	}
	wantAvoid := []string{c.s.spec.Dir, filepath.Join(c.s.spec.Dir, ".qory", "artifacts"), c.s.spec.Mounts[0].Path,
		filepath.Join(clones, "first-a")}
	if !slices.Equal(c.clones.appAvoid, wantAvoid) || !slices.Equal(c.clones.appSecond, []bool{false}) {
		t.Errorf("the app copy avoids %q (second %v), want %q", c.clones.appAvoid, c.clones.appSecond, wantAvoid)
	}
	wantJSON := `{"pass":"first","result":"started","seconds":0,"cause":null,"exit":null,"signal":null,"skipped":[],` +
		`"pulled":[{"image":"postgres:16","digest":"` + digest + `"}]}`
	if got := startJSON(t, folder, passFirst); got != wantJSON {
		t.Errorf("start.json %s\nwant %s", got, wantJSON)
	}
	if log, _ := os.ReadFile(filepath.Join(folder, passFirst, "start.log")); string(log) != "listening on 8080\n" {
		t.Errorf("start.log %q", log)
	}
}

// startsApp is the start of a [fakeStepRun] whose app starts at address.
func startsApp(address string) func(context.Context, session.AppSpec) (*session.AppResult, error) {
	return func(context.Context, session.AppSpec) (*session.AppResult, error) {
		return &session.AppResult{Address: address}, nil
	}
}

// TestOnlyACommandWithAnAppGetsTheRelay: in a pass whose app started, the command of a step
// binds a copy of the wall's helper read-only, which any user can run and which lies outside
// the helper's folder, whose files Forager refuses to mount. Its install gets none, and
// neither does the command of a manifest with no start.
func TestOnlyACommandWithAnAppGetsTheRelay(t *testing.T) {
	for _, app := range []bool{true, false} {
		t.Run(fmt.Sprintf("app %t", app), func(t *testing.T) {
			m := oneStep()
			m.Install = []stepmanifest.Install{{Command: "sh install.sh", Minutes: 1}}
			c := newAppCase(t, m)
			c.run.start = startsApp("qory-app:8080")
			if !app {
				m.Start = nil
			}
			c.run.do = func(_ context.Context, spec session.StepSpec) (*session.StepResult, error) {
				i := slices.IndexFunc(spec.Mounts, func(m wall.Mount) bool { return m.Target == stepRelay })
				if want := app && !isInstall(spec); (i >= 0) != want {
					t.Errorf("%s has mounts %+v, want the relay: %t", spec.Name, spec.Mounts, want)
				}
				if i < 0 {
					return exited(0, ""), nil
				}
				relay := spec.Mounts[i]
				info, err := os.Stat(relay.Path)
				if err != nil || info.Mode().Perm() != 0o555 || !relay.ReadOnly {
					t.Errorf("the relay %+v is %v, %v, want a read-only mount of a file of mode 0555", relay, info, err)
				}
				if data, _ := os.ReadFile(relay.Path); string(data) != "qory's Linux build" {
					t.Errorf("the relay is %q, want the helper", data)
				}
				if how := session.Overlap(relay.Path, filepath.Dir(c.s.helper)); how != "" {
					t.Errorf("the relay %s %s the helper's folder", relay.Path, how)
				}
				return exited(0, ""), nil
			}
			if _, stops, err := runSteps(context.Background(), c.s); err != nil || len(stops) != 0 || len(c.run.specs) != 2 {
				t.Errorf("runSteps: %v, stops %q, calls %q", err, stops, c.run.calls)
			}
		})
	}
}

// TestTheStepWaitsForTheRelay runs the shell text of a step with an app on this machine, with
// a script as the relay. Once the relay listens, the command runs with the app's address, and
// its exit status is the step's. A relay that ends without its line ends the step with exit
// status 1 and the relay's error, and the command does not run.
func TestTheStepWaitsForTheRelay(t *testing.T) {
	const listens = "echo 'relay: listening'\nexec sleep 2\n"
	for name, tc := range map[string]struct {
		relay, command string
		exit           int
		output         string
	}{
		"exit 0":        {listens, `echo "app at $QORY_APP_ADDRESS"`, 0, "app at http://localhost:8080/\n"},
		"exit 7":        {listens, "exit 7", 7, ""},
		"relay ends":    {"echo 'relay: no address' >&2\nexit 1\n", "echo ran", 1, "relay: no address\n"},
		"relay exits 0": {"echo 'relay: ended' >&2\n", "echo ran", 1, "relay: ended\n"},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			relay := filepath.Join(dir, "relay")
			if err := os.WriteFile(relay, []byte("#!/bin/sh\n"+tc.relay), 0o755); err != nil {
				t.Fatal(err)
			}
			c := newAppCase(t, oneStep())
			command := c.s.appCommand(".", tc.command, "qory-app:8080")
			command[2], command[4] = strings.Replace(command[2], stepRelay, relay, 1), dir
			// The limit ends a shell text that waits for a relay that has ended.
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, command[0], command[1:]...)
			cmd.Dir = dir
			cmd.WaitDelay = 5 * time.Second
			out, _ := cmd.CombinedOutput()
			if ctx.Err() != nil || cmd.ProcessState.ExitCode() != tc.exit || string(out) != tc.output {
				t.Errorf("exit %d, output %q, %v, want exit %d and %q", cmd.ProcessState.ExitCode(), out, ctx.Err(), tc.exit, tc.output)
			}
		})
	}
}

// lockedChecks is a manifest of one step, make test, for each of ids.
func lockedChecks(ids ...string) *stepmanifest.Manifest {
	m := &stepmanifest.Manifest{}
	for _, id := range ids {
		m.Steps = append(m.Steps, stepmanifest.Step{ID: id, Command: "make test", ResultFile: "out/r.xml", Minutes: 3,
			ReadOnly: []stepmanifest.Place{}})
	}
	return m
}

// TestAFailedLockedCheckRunsOnceMoreOnItsApp: a locked check that exits 1 runs a second time
// on the same app, in a new clone. The second run's result is the step's, green or red, and
// the step's folder has the files of the second run alone.
func TestAFailedLockedCheckRunsOnceMoreOnItsApp(t *testing.T) {
	for second, wantNotMet := range map[int]int{0: 0, 1: 1} {
		t.Run(fmt.Sprintf("the second run exits %d", second), func(t *testing.T) {
			c := newAppCase(t, lockedChecks("ac-1-1"))
			c.run.start = startsApp("qory-app:8080")
			c.run.do = func(_ context.Context, spec session.StepSpec) (*session.StepResult, error) {
				if len(c.run.specs) == 1 {
					writeIn(t, spec.Dir, "out/r.xml", "<testsuite/>")
					writeIn(t, outputOf(spec), "run-1.txt", "1")
					return exited(1, "run 1\n"), nil
				}
				if _, err := os.Lstat(filepath.Join(spec.Dir, "out")); err == nil {
					t.Error("the second run has a file that the first run wrote in its clone")
				}
				writeIn(t, outputOf(spec), "run-2.txt", "2")
				return exited(second, "run 2\n"), nil
			}
			folder, stops, err := runSteps(context.Background(), c.s)
			if err != nil || len(stops) != 0 {
				t.Fatalf("runSteps: %v, stops %q", err, stops)
			}
			if want := []string{"start app start/first", "step first/ac-1-1", "step first/ac-1-1", "remove app"}; !slices.Equal(c.run.calls, want) {
				t.Fatalf("calls %q, want %q", c.run.calls, want)
			}
			if one, two := c.run.specs[0].Command, c.run.specs[1].Command; !slices.Equal(one, two) || two[len(two)-1] != "8080=qory-app:8080" {
				t.Errorf("the commands are %q and %q, want one command with the app's address", one, two)
			}
			if rec, raw := record(t, folder, passFirst, "ac-1-1"); rec.Exit == nil || *rec.Exit != second {
				t.Errorf("result.json %s, want exit %d", raw, second)
			}
			dir := filepath.Join(folder, passFirst, "ac-1-1")
			var files []string
			err = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
				if err == nil && !d.IsDir() {
					files = append(files, strings.TrimPrefix(p, dir+"/"))
				}
				return err
			})
			if want := []string{"log", "output/run-2.txt", "result.json"}; err != nil || !slices.Equal(files, want) {
				t.Errorf("the step's folder has %q, %v, want %q", files, err, want)
			}
			if log, _ := os.ReadFile(filepath.Join(dir, "log")); string(log) != "run 2\n" {
				t.Errorf("log %q, want the second run's", log)
			}
			if notMet, _ := notMetCriteria(folder, c.s.manifest); len(notMet) != wantNotMet {
				t.Errorf("not met %q, want %d", notMet, wantNotMet)
			}
		})
	}
}

// TestAStepThatDoesNotRunASecondTime: a step runs once when it is no locked check, when its
// pass has no app, and when its command timed out, ran out of memory, ended on a signal or did not run.
func TestAStepThatDoesNotRunASecondTime(t *testing.T) {
	timedOut, outOfMemory, signal := exited(1, ""), exited(1, ""), exited(137, "")
	timedOut.TimedOut, outOfMemory.OOMKilled, signal.Signal = true, true, 9
	install := []stepmanifest.Install{{Command: "sh install.sh", Minutes: 1}}
	for name, tc := range map[string]struct {
		id      string
		install []stepmanifest.Install
		noApp   bool
		res     *session.StepResult
	}{
		"time limit":      {id: "ac-1-1", res: timedOut},
		"out of memory":   {id: "ac-1-1", res: outOfMemory},
		"signal":          {id: "ac-1-1", res: signal},
		"failed install":  {id: "ac-1-1", install: install, res: exited(1, "")},
		"no app":          {id: "ac-1-1", noApp: true, res: exited(1, "")},
		"no locked check": {id: "film", res: exited(1, "")},
	} {
		t.Run(name, func(t *testing.T) {
			m := lockedChecks(tc.id)
			m.Install = tc.install
			c := newAppCase(t, m)
			c.run.start = startsApp("qory-app:8080")
			if tc.noApp {
				m.Start = nil
			}
			c.run.do = func(context.Context, session.StepSpec) (*session.StepResult, error) { return tc.res, nil }
			if _, _, err := runSteps(context.Background(), c.s); err != nil {
				t.Fatal(err)
			}
			if len(c.run.specs) != 1 {
				t.Errorf("calls %q, want one step container", c.run.calls)
			}
		})
	}
}

// TestTheRunsOutputBoundCountsOnlyTheSecondRun: with a bound of 15 bytes for the run, a
// check whose first run wrote 10 bytes and whose second wrote 8 leaves 7 for the next step.
func TestTheRunsOutputBoundCountsOnlyTheSecondRun(t *testing.T) {
	bound := maxRunOutput
	t.Cleanup(func() { maxRunOutput = bound })
	maxRunOutput = 15
	c := newAppCase(t, lockedChecks("ac-1-1", "ac-1-2", "ac-1-3"))
	c.run.start = startsApp("qory-app:8080")
	sizes := []int{10, 8, 7, 1}
	c.run.do = func(_ context.Context, spec session.StepSpec) (*session.StepResult, error) {
		n := len(c.run.specs)
		writeIn(t, outputOf(spec), "out", strings.Repeat("x", sizes[n-1]))
		if n == 1 {
			return exited(1, ""), nil
		}
		return exited(0, ""), nil
	}
	folder, _, err := runSteps(context.Background(), c.s)
	if err != nil {
		t.Fatal(err)
	}
	for id, refused := range map[string]bool{"ac-1-1": false, "ac-1-2": false, "ac-1-3": true} {
		if rec, raw := record(t, folder, passFirst, id); (rec.OutputRefused != nil) != refused {
			t.Errorf("%s: result.json %s, want its output refused: %t", id, raw, refused)
		}
	}
}

// TestAFailedLockedCheckOfThePutBackCopyRunsOnceMore: the second pass runs a failed check
// again on its app, and the criterion is met.
func TestAFailedLockedCheckOfThePutBackCopyRunsOnceMore(t *testing.T) {
	m := putBackManifest()
	m.Steps[0].ID, m.Steps[1].ID, m.PutBack.Steps = "ac-1-1", "ac-2-1", []string{"ac-2-1"}
	c := newAppCase(t, m)
	c.run.start = startsApp("qory-app:8080")
	c.run.do = func(context.Context, session.StepSpec) (*session.StepResult, error) {
		if len(c.run.specs) == 3 {
			return exited(1, ""), nil
		}
		return exited(0, ""), nil
	}
	folder, _, err := runSteps(context.Background(), c.s)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"start app start/first", "step first/ac-1-1", "step first/ac-2-1", "remove app",
		"start app start/second", "step second/ac-2-1", "step second/ac-2-1", "remove app"}
	if !slices.Equal(c.run.calls, want) {
		t.Errorf("calls %q, want %q", c.run.calls, want)
	}
	if notMet, _ := notMetCriteria(folder, m); len(notMet) != 0 {
		t.Errorf("not met %q, want none", notMet)
	}
}

// TestTheRunsTimeLimitEndsAFailedLockedCheck: when the run's time limit passes after the
// first run, no second run starts and the first result stays; when it passes in the second
// run, the step is stopped.
func TestTheRunsTimeLimitEndsAFailedLockedCheck(t *testing.T) {
	for run, state := range map[int]string{1: "ran", 2: "stopped"} {
		t.Run(fmt.Sprintf("in run %d", run), func(t *testing.T) {
			// The clock moves only while the check waits, so the limit passes in the wanted run.
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
				defer cancel()
				c := newAppCase(t, lockedChecks("ac-1-1"))
				c.run.start = startsApp("qory-app:8080")
				c.run.do = func(ctx context.Context, _ session.StepSpec) (*session.StepResult, error) {
					if len(c.run.specs) < run {
						return exited(1, ""), nil
					}
					<-ctx.Done()
					if run == 1 {
						return exited(1, ""), nil
					}
					return exited(-1, ""), ctx.Err()
				}
				folder, _, err := runSteps(ctx, c.s)
				if err != nil {
					t.Fatal(err)
				}
				if rec, raw := record(t, folder, passFirst, "ac-1-1"); len(c.run.specs) != run || rec.State != state {
					t.Errorf("calls %q and result.json %s, want %d runs and state %s", c.run.calls, raw, run, state)
				}
			})
		})
	}
}

// TestALockedCheckPassesOnAnAppWhoseFirstAnswerIsLate: the app is an HTTP server that gives
// its first answer after the check's time limit for a request. The check requests it at the
// address that its relay forwards to, and ends green on its second run.
func TestALockedCheckPassesOnAnAppWhoseFirstAnswerIsLate(t *testing.T) {
	var requests atomic.Int32
	app := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		if requests.Add(1) == 1 {
			<-r.Context().Done() // The client's time limit passed.
		}
	}))
	defer app.Close()
	c := newAppCase(t, lockedChecks("ac-1-1"))
	c.run.start = startsApp(app.Listener.Addr().String())
	c.run.do = func(_ context.Context, spec session.StepSpec) (*session.StepResult, error) {
		client := &http.Client{Timeout: 500 * time.Millisecond}
		_, address, _ := strings.Cut(spec.Command[len(spec.Command)-1], "=")
		res, err := client.Get("http://" + address)
		if err != nil {
			return exited(1, err.Error()+"\n"), nil
		}
		res.Body.Close()
		return exited(0, res.Status+"\n"), nil
	}
	folder, _, err := runSteps(context.Background(), c.s)
	if err != nil {
		t.Fatal(err)
	}
	if rec, raw := record(t, folder, passFirst, "ac-1-1"); rec.Exit == nil || *rec.Exit != 0 || requests.Load() != 2 {
		t.Errorf("result.json %s after %d requests, want exit 0 after 2", raw, requests.Load())
	}
	if notMet, _ := notMetCriteria(folder, c.s.manifest); len(notMet) != 0 {
		t.Errorf("not met %q, want none", notMet)
	}
}

// TestTheAppPullsTheResolvedImagesWithinTheMinutesLeft: the image resolver runs first, on
// the app copy, and the app pulls the names of images.json within what the resolver left of
// start.minutes, in whole seconds. start.json has the skipped names.
func TestTheAppPullsTheResolvedImagesWithinTheMinutesLeft(t *testing.T) {
	c := newAppCase(t, oneStep())
	c.s.manifest.Start.Resolve = "sh resolve.sh"
	c.run.do = func(_ context.Context, spec session.StepSpec) (*session.StepResult, error) {
		if spec.Name == "step resolve/first" {
			folder := resolveFolder(t, spec)
			writeIn(t, folder, resolveImagesFile, `["postgres:16", "redis:7"]`)
			writeIn(t, folder, resolveSkippedFile, `[{"kind": "variable", "name": "WEB_IMAGE", "file": "compose.yaml", "line": 4}]`)
		}
		return exited(0, "ok\n"), nil
	}
	c.run.start = func(context.Context, session.AppSpec) (*session.AppResult, error) {
		return &session.AppResult{Address: "qory-app:8080"}, nil
	}
	folder, _, err := runSteps(context.Background(), c.s)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"step resolve/first", "start app start/first", "step first/a", "remove app"}; !slices.Equal(c.run.calls, want) {
		t.Errorf("calls %q, want %q", c.run.calls, want)
	}
	clones, _ := filepath.EvalSymlinks(c.s.clonesDir)
	if c.run.specs[0].Dir != filepath.Join(clones, "first.app") {
		t.Errorf("the resolver ran in %s, want the app copy", c.run.specs[0].Dir)
	}
	app := c.run.apps[0]
	if !slices.Equal(app.Pull, []string{"postgres:16", "redis:7"}) || app.Timeout >= 4*time.Minute ||
		app.Timeout < 3*time.Minute || app.Timeout%time.Second != 0 {
		t.Errorf("the app pulls %q within %s, want the two images within whole seconds below 4m", app.Pull, app.Timeout)
	}
	if got := startJSON(t, folder, passFirst); !strings.Contains(got,
		`"skipped":[{"kind":"variable","name":"WEB_IMAGE","file":"compose.yaml","line":4}]`) {
		t.Errorf("start.json %s, want the skipped name", got)
	}
}

// TestAResolverThatFailsStopsTheStepsOfItsPass: the app does not start, and each step of the
// pass gets the resolver's first line as its stop and does not run.
func TestAResolverThatFailsStopsTheStepsOfItsPass(t *testing.T) {
	c := newAppCase(t, oneStep())
	c.s.manifest.Start.Resolve = "sh resolve.sh"
	line := "Fix compose.yaml: it names no service."
	c.run.do = func(context.Context, session.StepSpec) (*session.StepResult, error) {
		return exited(2, line+"\nmore\n"), nil
	}
	folder, stops, err := runSteps(context.Background(), c.s)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"step resolve/first"}; !slices.Equal(c.run.calls, want) {
		t.Errorf("calls %q, want %q: no app and no step", c.run.calls, want)
	}
	if rec, raw := record(t, folder, passFirst, "a"); rec.State != "stopped" || rec.Stop == nil || *rec.Stop != line {
		t.Errorf("result.json %s, want the step stopped with the resolver's line", raw)
	}
	if !slices.Equal(stopLines(stops), []string{line}) {
		t.Errorf("stops %q", stopLines(stops))
	}
	want := `{"pass":"first","result":"failed","seconds":0,"cause":"` + line + `","exit":null,"signal":null,"skipped":[],"pulled":[]}`
	if got := startJSON(t, folder, passFirst); got != want {
		t.Errorf("start.json %s\nwant %s", got, want)
	}
}

// TestAnAppThatDoesNotStartStopsTheStepsOfItsPass: StartApp's AppError gives each step of
// the pass Forager's line as its stop, and start.json says failed, or timed_out, with the
// command's exit, the images pulled before, and start.log the app's output.
func TestAnAppThatDoesNotStartStopsTheStepsOfItsPass(t *testing.T) {
	digest := "sha256:" + strings.Repeat("b", 64)
	for _, tc := range []struct {
		name         string
		err          *session.AppError
		result, exit string
	}{
		{"exited", &session.AppError{Step: 4, ExitCode: 1, Output: []byte("boom\n"),
			Pulled: []session.PulledImage{{Image: "redis:7", Digest: digest}}}, "failed", "1"},
		{"timed out", &session.AppError{Step: 4, ExitCode: -1, TimedOut: true, Output: []byte("boom\n"),
			Pulled: []session.PulledImage{{Image: "redis:7", Digest: digest}}}, "timed_out", "null"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := newAppCase(t, oneStep())
			c.run.start = func(context.Context, session.AppSpec) (*session.AppResult, error) { return nil, tc.err }
			folder, stops, err := runSteps(context.Background(), c.s)
			if err != nil {
				t.Fatal(err)
			}
			if want := []string{"start app start/first"}; !slices.Equal(c.run.calls, want) {
				t.Errorf("calls %q, want %q: no step and no removal", c.run.calls, want)
			}
			line := tc.err.Error()
			if rec, raw := record(t, folder, passFirst, "a"); rec.State != "stopped" || rec.Stop == nil || *rec.Stop != line {
				t.Errorf("result.json %s, want the step stopped with %q", raw, line)
			}
			if !slices.Equal(stopLines(stops), []string{line}) {
				t.Errorf("stops %q", stopLines(stops))
			}
			want := `{"pass":"first","result":"` + tc.result + `","seconds":0,"cause":"` + line + `","exit":` + tc.exit +
				`,"signal":null,"skipped":[],"pulled":[{"image":"redis:7","digest":"` + digest + `"}]}`
			if got := startJSON(t, folder, passFirst); got != want {
				t.Errorf("start.json %s\nwant %s", got, want)
			}
			if log, _ := os.ReadFile(filepath.Join(folder, passFirst, "start.log")); string(log) != "boom\n" {
				t.Errorf("start.log %q", log)
			}
		})
	}
}

// TestTheSecondPassStartsTheAppFromThePutBackCopy: each pass starts its app from its copy,
// the second from the put-back copy, and removes it after its steps.
func TestTheSecondPassStartsTheAppFromThePutBackCopy(t *testing.T) {
	c := newAppCase(t, putBackManifest())
	c.run.start = func(context.Context, session.AppSpec) (*session.AppResult, error) {
		return &session.AppResult{Address: "qory-app:8080"}, nil
	}
	folder, _, err := runSteps(context.Background(), c.s)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"start app start/first", "step first/a", "step first/b", "remove app",
		"start app start/second", "step second/b", "remove app"}
	if !slices.Equal(c.run.calls, want) {
		t.Errorf("calls %q, want %q", c.run.calls, want)
	}
	clones, _ := filepath.EvalSymlinks(c.s.clonesDir)
	if !slices.Equal(c.clones.appSecond, []bool{false, true}) || c.run.apps[1].CopyDir != filepath.Join(clones, "second.app") {
		t.Errorf("the copies are second %v at %s, want the put-back copy for the second pass", c.clones.appSecond, c.run.apps[1].CopyDir)
	}
	if got := startJSON(t, folder, passSecond); !strings.HasPrefix(got, `{"pass":"second","result":"started",`) {
		t.Errorf("start.json of the second pass %s", got)
	}
}

// TestNoVariableOfTheAppReachesTheStepResults: the app gets the session's SetupEnv, and no
// value of it is in any file of the step results.
func TestNoVariableOfTheAppReachesTheStepResults(t *testing.T) {
	c := newAppCase(t, oneStep())
	c.s.manifest.Start.Resolve = "sh resolve.sh"
	secret := "s3cret-value-of-the-app"
	c.run.env = []string{"DB_PASSWORD=" + secret}
	c.run.do = func(_ context.Context, spec session.StepSpec) (*session.StepResult, error) {
		if spec.Name == "step resolve/first" {
			folder := resolveFolder(t, spec)
			writeIn(t, folder, resolveImagesFile, `[]`)
			writeIn(t, folder, resolveSkippedFile, `[]`)
		}
		return exited(0, "ok\n"), nil
	}
	c.run.start = func(context.Context, session.AppSpec) (*session.AppResult, error) {
		return &session.AppResult{Address: "qory-app:8080", Output: []byte("started\n")}, nil
	}
	folder, _, err := runSteps(context.Background(), c.s)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(c.run.apps[0].Env, c.run.env) {
		t.Errorf("the app's variables %q, want the session's SetupEnv", c.run.apps[0].Env)
	}
	var files []string
	err = filepath.WalkDir(folder, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		files = append(files, filepath.Base(p))
		data, err := os.ReadFile(p)
		if strings.Contains(string(data), secret) {
			t.Errorf("%s has the app's secret", p)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"start.json", "start.log", "resolve.log", "result.json"} {
		if !slices.Contains(files, want) {
			t.Errorf("the step results have %q, want %s", files, want)
		}
	}
}

// TestOnlyTheResolverMasksTheBoundHarnessHome: the resolve step's HarnessHome is the folder
// bound at /opt/qory/harness, and no step without harness sets one.
func TestOnlyTheResolverMasksTheBoundHarnessHome(t *testing.T) {
	m := oneStep()
	m.Install = []stepmanifest.Install{{Command: "sh install.sh", Minutes: 1}}
	c := newAppCase(t, m)
	c.s.manifest.Start.Resolve = "sh resolve.sh"
	c.run.do = func(_ context.Context, spec session.StepSpec) (*session.StepResult, error) {
		if spec.Name == "step resolve/first" {
			folder := resolveFolder(t, spec)
			writeIn(t, folder, resolveImagesFile, `[]`)
			writeIn(t, folder, resolveSkippedFile, `[]`)
		}
		return exited(0, "ok\n"), nil
	}
	c.run.start = func(context.Context, session.AppSpec) (*session.AppResult, error) {
		return &session.AppResult{Address: "qory-app:8080"}, nil
	}
	if _, _, err := runSteps(context.Background(), c.s); err != nil {
		t.Fatal(err)
	}
	if len(c.run.specs) != 3 {
		t.Fatalf("%d step containers, want the resolver, the install and the step", len(c.run.specs))
	}
	resolve := c.run.specs[0]
	bound := ""
	for _, mount := range resolve.Mounts {
		if mount.Target == stepHarnessHome {
			bound = mount.Path
		}
	}
	if bound == "" || resolve.HarnessHome != bound {
		t.Errorf("the resolver's HarnessHome %q, want the folder bound at %s, %q", resolve.HarnessHome, stepHarnessHome, bound)
	}
	for _, spec := range c.run.specs[1:] {
		if spec.HarnessHome != "" {
			t.Errorf("%s sets HarnessHome %q, want none", spec.Name, spec.HarnessHome)
		}
	}
}

// TestAnAppContainerThatMayStillRunEndsTheRun: when Forager could not remove the failed app
// container, the error ends the run, though it comes with an AppError, and no step runs.
func TestAnAppContainerThatMayStillRunEndsTheRun(t *testing.T) {
	c := newAppCase(t, oneStep())
	kept := fmt.Errorf("Close the run: the app container may still run, so no session can join: %w", wall.ErrContainerKept)
	c.run.start = func(context.Context, session.AppSpec) (*session.AppResult, error) {
		return nil, errors.Join(&session.AppError{Step: 4, ExitCode: 1}, kept)
	}
	_, _, err := runSteps(context.Background(), c.s)
	if !errors.Is(err, wall.ErrContainerKept) {
		t.Errorf("runSteps: %v, want the kept container's error", err)
	}
	if want := []string{"start app start/first"}; !slices.Equal(c.run.calls, want) {
		t.Errorf("calls %q, want %q", c.run.calls, want)
	}
}

// TestAStartAppErrorThatIsNoAppErrorEndsTheRun: an error of StartApp that is no AppError,
// such as an image without Docker, ends the run, and no step runs. Past the run's time
// limit, the start gets the line of a time that ran out during it, and the run goes on.
func TestAStartAppErrorThatIsNoAppErrorEndsTheRun(t *testing.T) {
	c := newAppCase(t, oneStep())
	refused := errors.New("Open the run in an image with Docker to start the app: the run's image has no Docker")
	c.run.start = func(context.Context, session.AppSpec) (*session.AppResult, error) { return nil, refused }
	if _, _, err := runSteps(context.Background(), c.s); !errors.Is(err, refused) {
		t.Errorf("runSteps: %v, want StartApp's error", err)
	}
	if want := []string{"start app start/first"}; !slices.Equal(c.run.calls, want) {
		t.Errorf("calls %q, want %q", c.run.calls, want)
	}

	c = newAppCase(t, oneStep())
	ctx := newLimitCtx()
	c.run.start = func(context.Context, session.AppSpec) (*session.AppResult, error) {
		ctx.end()
		return nil, context.DeadlineExceeded
	}
	folder, _, err := runSteps(ctx, c.s)
	if err != nil {
		t.Fatal(err)
	}
	if got := startJSON(t, folder, passFirst); !strings.Contains(got, `"cause":"`+textStepTimeDuring+`"`) {
		t.Errorf("start.json %s, want the cause %q", got, textStepTimeDuring)
	}
}

// TestTheAppGoesWhenTimeRunsOutDuringItsPass: a pass whose time ran out during a step
// still removes its app, and the second pass starts none.
func TestTheAppGoesWhenTimeRunsOutDuringItsPass(t *testing.T) {
	c := newAppCase(t, putBackManifest())
	ctx := newLimitCtx()
	c.run.start = func(context.Context, session.AppSpec) (*session.AppResult, error) {
		return &session.AppResult{Address: "qory-app:8080"}, nil
	}
	c.run.do = func(context.Context, session.StepSpec) (*session.StepResult, error) {
		ctx.end()
		return nil, context.DeadlineExceeded
	}
	if _, _, err := runSteps(ctx, c.s); err != nil {
		t.Fatal(err)
	}
	if want := []string{"start app start/first", "step first/a", "remove app"}; !slices.Equal(c.run.calls, want) {
		t.Errorf("calls %q, want %q", c.run.calls, want)
	}
}

// TestTheSecondPassStartsItsAppAfterAFailedFirst: an app that did not start in the first
// pass leaves the second pass to start its app and run its steps.
func TestTheSecondPassStartsItsAppAfterAFailedFirst(t *testing.T) {
	c := newAppCase(t, putBackManifest())
	c.run.start = func(_ context.Context, spec session.AppSpec) (*session.AppResult, error) {
		if spec.Name == "app start/first" {
			return nil, &session.AppError{Step: 4, ExitCode: 1}
		}
		return &session.AppResult{Address: "qory-app:8080"}, nil
	}
	folder, _, err := runSteps(context.Background(), c.s)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"start app start/first", "start app start/second", "step second/b", "remove app"}
	if !slices.Equal(c.run.calls, want) {
		t.Errorf("calls %q, want %q", c.run.calls, want)
	}
	if got := startJSON(t, folder, passSecond); !strings.HasPrefix(got, `{"pass":"second","result":"started",`) {
		t.Errorf("start.json of the second pass %s", got)
	}
}

// appEnds is the AppEnded of a [fakeStepRun] whose app runs at the first running questions
// and has ended with end from then on.
func appEnds(running int, end session.AppEnd) func(context.Context) (*session.AppEnd, error) {
	return func(context.Context) (*session.AppEnd, error) {
		if running--; running >= 0 {
			return nil, nil
		}
		return &end, nil
	}
}

// TestAnAppThatEndsStopsTheStepsLeft: once the app has ended, the check that failed and each
// step left of the pass get its end as their stop line, and no step left runs. The check's
// log stays, and start.json has the end, with result started. A memory kill counts before an
// exit status of 0.
func TestAnAppThatEndsStopsTheStepsLeft(t *testing.T) {
	for name, tc := range map[string]struct {
		end        session.AppEnd
		cause, raw string
	}{
		"exit":            {session.AppEnd{ExitCode: 3}, "Fix the app: it exited with 3 during the checks.", `"exit":3,"signal":null,"oom_killed":false}`},
		"signal":          {session.AppEnd{ExitCode: 139, Signal: 11}, "Fix the app: signal SEGV stopped it during the checks.", `"exit":null,"signal":11,"oom_killed":false}`},
		"memory, exit 0":  {session.AppEnd{OOMKilled: true}, "Make the app use less memory, or give the run more: it ran out during the checks.", `"exit":0,"signal":null,"oom_killed":true}`},
		"memory, SIGKILL": {session.AppEnd{ExitCode: 137, Signal: 9, OOMKilled: true}, "Make the app use less memory, or give the run more: it ran out during the checks.", `"exit":null,"signal":9,"oom_killed":true}`},
	} {
		t.Run(name, func(t *testing.T) {
			c := newAppCase(t, lockedChecks("ac-1-1", "ac-2-1", "ac-3-1"))
			c.run.start = startsApp("qory-app:8080")
			c.run.ended = appEnds(0, tc.end)
			c.run.do = func(context.Context, session.StepSpec) (*session.StepResult, error) {
				return exited(1, "no answer\n"), nil
			}
			folder, stops, err := runSteps(context.Background(), c.s)
			if err != nil {
				t.Fatal(err)
			}
			if want := []string{"start app start/first", "step first/ac-1-1", "remove app"}; !slices.Equal(c.run.calls, want) {
				t.Errorf("calls %q, want %q", c.run.calls, want)
			}
			if got, want := stopLines(stops), []string{tc.cause, tc.cause, tc.cause}; !slices.Equal(got, want) {
				t.Errorf("stops %q, want %q", got, want)
			}
			for _, id := range []string{"ac-1-1", "ac-2-1", "ac-3-1"} {
				if rec, raw := record(t, folder, passFirst, id); rec.State != "stopped" || rec.Stop == nil || *rec.Stop != tc.cause || rec.Exit != nil {
					t.Errorf("result.json %s, want the stop line %q", raw, tc.cause)
				}
			}
			if log, _ := os.ReadFile(filepath.Join(folder, passFirst, "ac-1-1", "log")); string(log) != "no answer\n" {
				t.Errorf("log %q, want the check's", log)
			}
			want := `{"pass":"first","result":"started","seconds":0,"cause":null,"exit":null,"signal":null,"skipped":[],"pulled":[],"ended":{"cause":"` + tc.cause + `",` + tc.raw + `}`
			if got := startJSON(t, folder, passFirst); got != want {
				t.Errorf("start.json %s, want %s", got, want)
			}
		})
	}
}

// TestAnAppThatIsStillEndingIsReadAgain: an app that counts as running after a check's first
// run and has ended after its second stops that check and the next.
func TestAnAppThatIsStillEndingIsReadAgain(t *testing.T) {
	c := newAppCase(t, lockedChecks("ac-1-1", "ac-2-1"))
	c.run.start = startsApp("qory-app:8080")
	c.run.ended = appEnds(1, session.AppEnd{ExitCode: 3})
	c.run.do = func(context.Context, session.StepSpec) (*session.StepResult, error) { return exited(1, ""), nil }
	_, stops, err := runSteps(context.Background(), c.s)
	if err != nil || len(stops) != 2 {
		t.Fatalf("runSteps: %v, stops %q, want both checks", err, stops)
	}
	if want := []string{"start app start/first", "step first/ac-1-1", "step first/ac-1-1", "remove app"}; !slices.Equal(c.run.calls, want) || c.run.asked != 2 {
		t.Errorf("calls %q, asked %d times, want %q and 2", c.run.calls, c.run.asked, want)
	}
}

// TestAMemoryKillThatDockerReportsLate: an app whose end reads as SIGKILL is read again. A
// memory kill in a later read is its end, also after a read that fails. With none, and once
// the context has ended, the SIGKILL stands.
func TestAMemoryKillThatDockerReportsLate(t *testing.T) {
	old := appMemoryPoll
	t.Cleanup(func() { appMemoryPoll = old })
	const killed = "Fix the app: signal KILL stopped it during the checks."
	for name, tc := range map[string]struct {
		// memoryAt is the read that first has the memory kill, 0 for none, and failAt the one
		// that fails.
		memoryAt, failAt int
		cancel           bool
		cause            string
		asked            int
	}{
		"second read":         {memoryAt: 2, cause: textAppMemory, asked: 2},
		"after a failed read": {memoryAt: 3, failAt: 2, cause: textAppMemory, asked: 3},
		"never":               {cause: killed, asked: 1 + appMemoryReads},
		"cancelled":           {memoryAt: 2, cancel: true, cause: killed, asked: 1},
	} {
		t.Run(name, func(t *testing.T) {
			appMemoryPoll = time.Millisecond
			if tc.cancel {
				appMemoryPoll = time.Hour
			}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			c := newAppCase(t, oneStep())
			c.run.ended = func(context.Context) (*session.AppEnd, error) {
				if tc.cancel {
					cancel()
				}
				if c.run.asked == tc.failAt {
					return nil, errors.New("no answer")
				}
				return &session.AppEnd{ExitCode: 137, Signal: 9, OOMKilled: tc.memoryAt > 0 && c.run.asked >= tc.memoryAt}, nil
			}
			app := passApp{address: "qory-app:8080"}
			c.s.readAppEnd(ctx, &app, &stepRecord{ID: "a", Pass: passFirst})
			if app.cause != tc.cause || c.run.asked != tc.asked || len(c.said) != 0 {
				t.Errorf("cause %q after %d reads, printed %q, want %q after %d and nothing printed", app.cause, c.run.asked, c.said, tc.cause, tc.asked)
			}
			if end := app.start.Ended; end == nil || end.OOMKilled != (tc.cause == textAppMemory) {
				t.Errorf("ended %+v, want the end of the cause", end)
			}
		})
	}
}

// TestAStepThatPassedKeepsItsResultWhenTheAppEnds: a check that passed, and one whose install
// failed so that it never reached the app, keep their results; the next step is stopped. An
// app that never ends gets no ended.
func TestAStepThatPassedKeepsItsResultWhenTheAppEnds(t *testing.T) {
	for name, tc := range map[string]struct {
		install []stepmanifest.Install
		exit    int
	}{"passed": {nil, 0}, "failed install": {[]stepmanifest.Install{{Command: "sh install.sh", Minutes: 1}}, 1}} {
		t.Run(name, func(t *testing.T) {
			m := lockedChecks("ac-1-1", "ac-2-1")
			m.Install = tc.install
			c := newAppCase(t, m)
			c.run.start = startsApp("qory-app:8080")
			c.run.ended = appEnds(0, session.AppEnd{ExitCode: 3})
			c.run.do = func(context.Context, session.StepSpec) (*session.StepResult, error) { return exited(tc.exit, ""), nil }
			folder, stops, err := runSteps(context.Background(), c.s)
			if err != nil || len(stops) != 1 || stops[0].step != "first/ac-2-1" {
				t.Fatalf("runSteps: %v, stops %q, want the second check alone", err, stops)
			}
			if rec, raw := record(t, folder, passFirst, "ac-1-1"); rec.State != "ran" {
				t.Errorf("result.json %s, want state ran", raw)
			}
		})
	}
	c := newAppCase(t, lockedChecks("ac-1-1"))
	c.run.start = startsApp("qory-app:8080")
	folder, _, err := runSteps(context.Background(), c.s)
	if got := startJSON(t, folder, passFirst); err != nil || strings.Contains(got, "ended") {
		t.Errorf("runSteps: %v, start.json %s, want no ended", err, got)
	}
}

// TestTheSecondPassStartsItsAppAfterOneThatEnded: the app of the first pass ended, and
// the second pass starts its app and runs its step. With no start, qory asks for no app.
func TestTheSecondPassStartsItsAppAfterOneThatEnded(t *testing.T) {
	c := newAppCase(t, putBackManifest())
	c.run.start = startsApp("qory-app:8080")
	c.run.ended = func(context.Context) (*session.AppEnd, error) {
		if len(c.run.apps) == 1 {
			return &session.AppEnd{ExitCode: 3}, nil
		}
		return nil, nil
	}
	folder, stops, err := runSteps(context.Background(), c.s)
	if err != nil || len(stops) != 1 || stops[0].step != "first/b" {
		t.Fatalf("runSteps: %v, stops %q, want first/b alone", err, stops)
	}
	want := []string{"start app start/first", "step first/a", "remove app", "start app start/second", "step second/b", "remove app"}
	if !slices.Equal(c.run.calls, want) {
		t.Errorf("calls %q, want %q", c.run.calls, want)
	}
	if got := startJSON(t, folder, passSecond); strings.Contains(got, "ended") {
		t.Errorf("start.json of the second pass %s, want no ended", got)
	}

	c = newAppCase(t, oneStep())
	c.s.manifest.Start = nil
	if _, _, err := runSteps(context.Background(), c.s); err != nil || c.run.asked != 0 {
		t.Errorf("runSteps: %v, asked %d times with no app, want 0", err, c.run.asked)
	}
}

// TestTheRunsTimeLimitIsNoEndOfTheApp: a step that the run's time limit stopped keeps the
// time's stop line, and start.json gets no ended.
func TestTheRunsTimeLimitIsNoEndOfTheApp(t *testing.T) {
	c := newAppCase(t, oneStep())
	c.run.start = startsApp("qory-app:8080")
	c.run.ended = appEnds(0, session.AppEnd{ExitCode: 3})
	ctx := newLimitCtx()
	c.run.do = func(context.Context, session.StepSpec) (*session.StepResult, error) {
		ctx.end()
		return exited(-1, ""), context.DeadlineExceeded
	}
	folder, stops, err := runSteps(ctx, c.s)
	if err != nil || !slices.Equal(stopLines(stops), []string{textStepTimeDuring}) {
		t.Fatalf("runSteps: %v, stops %q, want %q", err, stops, textStepTimeDuring)
	}
	if got := startJSON(t, folder, passFirst); strings.Contains(got, "ended") {
		t.Errorf("start.json %s, want no ended", got)
	}
}

// TestAnAppWhoseStateCannotBeReadChangesNothing: the steps go on with their results, and the
// run prints one line.
func TestAnAppWhoseStateCannotBeReadChangesNothing(t *testing.T) {
	c := newAppCase(t, oneStep())
	c.run.start = startsApp("qory-app:8080")
	c.run.ended = func(context.Context) (*session.AppEnd, error) { return nil, errors.New("no state\nno answer") }
	folder, stops, err := runSteps(context.Background(), c.s)
	if err != nil || len(stops) != 0 {
		t.Fatalf("runSteps: %v, stops %q", err, stops)
	}
	if rec, raw := record(t, folder, passFirst, "a"); rec.State != "ran" {
		t.Errorf("result.json %s, want state ran", raw)
	}
	want := []string{"qory could not read whether the app still runs, so the checks go on:\n" +
		"  The step is first/a.\n  no state\n  no answer"}
	if !slices.Equal(c.said, want) {
		t.Errorf("printed %q, want %q", c.said, want)
	}
}

// TestTheReviewSendsAnAppThatEndedToBuild: with a verification that has the criterion as not
// met, the review raises blocking findings with the app's end, and none that Verify itself
// failed.
func TestTheReviewSendsAnAppThatEndedToBuild(t *testing.T) {
	m := lockedChecks("ac-1-1")
	c := newAppCase(t, m)
	c.run.start = startsApp("qory-app:8080")
	c.run.ended = appEnds(0, session.AppEnd{OOMKilled: true})
	c.run.do = func(context.Context, session.StepSpec) (*session.StepResult, error) { return exited(1, ""), nil }
	folder, _, err := runSteps(context.Background(), c.s)
	if err != nil {
		t.Fatal(err)
	}
	w := where{stage: "verify"}
	data := verificationOf(verifiedCommit, `{"criterion":"ac-1","state":"not_met","evidence":"The app stopped during the checks."}`, "")
	notMet, _ := notMetCriteria(folder, m)
	events := w.verificationEvents(&refs{}, contracts.Findings{}, data, verifiedCommit, runCriteria3, nil, notMet, criterionCauses(folder, m))
	events = append(events, w.stepEvents(&refs{}, contracts.Findings{}, folder, []string{"ac-1-1"})...)
	if got, want := shownEvents(events), []string{"raise locked-checks criterion/ac-1", "raise locked-checks check/locked-check-ac-1-1"}; !slices.Equal(got, want) {
		t.Fatalf("events %q, want %q", got, want)
	}
	const point = " did not run to its end."
	if e := events[0]; e.Severity != "blocking" || e.Proof != "Locked check ac-1-1"+point+" "+textAppMemory {
		t.Errorf("the criterion's finding is %+v", e)
	}
	if e := events[1]; e.Severity != "blocking" || e.Point != "A check of AC-1"+point || e.Problem != textAppMemory ||
		e.Fix != "Follow the first sentence of the problem, then push the change." {
		t.Errorf("the check's finding is %+v", e)
	}
}
