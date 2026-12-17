package cmd

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/qoryai/forager/session"
	"github.com/qoryai/forager/wall"

	"github.com/qoryai/qory/internal/stepmanifest"
)

// newAppCase is a step case for m with start, whose app starts with "sh start.sh" on port
// 8080 within 4 minutes, and whose session has a checkout, a harness home, a writable mount
// and a read-only one.
func newAppCase(t *testing.T, m *stepmanifest.Manifest) *stepCase {
	t.Helper()
	m.Start = &stepmanifest.Start{Command: "sh start.sh", Port: 8080, Minutes: 4}
	c := newStepCase(t, m)
	c.s.limits = wall.Limits{Memory: "1g"}
	c.s.spec = session.SessionSpec{Dir: t.TempDir(), HarnessHome: t.TempDir(),
		Mounts: []wall.Mount{{Path: t.TempDir()}, {Path: t.TempDir(), ReadOnly: true}}}
	c.run.env = []string{"APP_MODE=test"}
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
	wantCommand := []string{"/bin/sh", "-c", commandExports + appInFolder, "sh", stepHome, ".", "make test", "http://qory-app:8080/"}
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
