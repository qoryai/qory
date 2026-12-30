//go:build unix

package cmd

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/qoryai/forager/event"
	"github.com/qoryai/forager/gateway"
	"github.com/qoryai/forager/session"
	"github.com/qoryai/forager/wall"

	"github.com/qoryai/qory/internal/stepmanifest"
)

// dockerApp is a run on this machine's engine whose app is a container that the test starts
// on the run's inside network under the name qory-app, as Forager's app container is there:
// Forager starts that one only from an image with Docker.
type dockerApp struct {
	*session.Run
	t    *testing.T
	name string
	id   string
	// end is the shell command that the app's container ends with after a request of /end.
	end string
	// ran is the name of each step that ran, in order.
	ran []string
}

// StartApp starts an app that answers each connection to port 8080 with "the app", but one
// that asks for /end, which stops the server and runs d.end.
func (d *dockerApp) StartApp(context.Context, session.AppSpec) (*session.AppResult, error) {
	d.docker("run", "--detach", "--name", d.name, "--memory", "64m", "--memory-swap", "64m", "--network", "qory-"+d.id+"-in", "--network-alias", wall.AppAlias,
		hookTestImage, "/bin/sh", "-c", `nc -lk -p 8080 -e /bin/sh -c 'read -r _ path _; if [ "$path" = /end ]; then kill $PPID; else printf "HTTP/1.0 200 OK\r\n\r\nthe app\n"; fi'
`+d.end)
	return &session.AppResult{Address: wall.AppAlias + ":8080"}, nil
}

// RunStep runs the step, whose relay gets an address with no port when the step is no-relay.
func (d *dockerApp) RunStep(ctx context.Context, spec session.StepSpec) (*session.StepResult, error) {
	d.ran = append(d.ran, spec.Name)
	if strings.HasSuffix(spec.Name, "/no-relay") {
		spec.Command[len(spec.Command)-1] = "8080=" + wall.AppAlias
	}
	return d.Run.RunStep(ctx, spec)
}

// AppEnded reads the state of the test's app container, as Forager reads its app container's.
func (d *dockerApp) AppEnded(context.Context) (*session.AppEnd, error) {
	out, err := exec.Command("docker", "inspect", "--format", "{{.State.Status}} {{.State.ExitCode}} {{.State.OOMKilled}}", d.name).Output()
	if err != nil {
		return nil, err
	}
	var state string
	var end session.AppEnd
	if _, err := fmt.Sscan(string(out), &state, &end.ExitCode, &end.OOMKilled); err != nil || state == "running" {
		return nil, err
	}
	if end.ExitCode > 128 {
		end.Signal = end.ExitCode - 128
	}
	return &end, nil
}

func (d *dockerApp) RemoveApp(context.Context) error {
	d.docker("rm", "--force", d.name)
	return nil
}

func (d *dockerApp) SetupEnv(session.SessionSpec) ([]string, error) { return nil, nil }

// docker runs docker with args.
func (d *dockerApp) docker(args ...string) {
	d.t.Helper()
	if out, err := exec.Command("docker", args...).CombinedOutput(); err != nil {
		d.t.Fatalf("docker %q: %v\n%s", args, err, out)
	}
}

// newDockerAppCase is a step case for m on this machine's engine, whose app ends with end. It
// runs only with QORY_TEST_DOCKER=1, docker on the PATH and the image [hookTestImage] on the
// engine.
func newDockerAppCase(t *testing.T, m *stepmanifest.Manifest, end string) (context.Context, *stepCase, *dockerApp) {
	t.Helper()
	if os.Getenv("QORY_TEST_DOCKER") != "1" {
		t.Skip("QORY_TEST_DOCKER=1 runs it")
	}
	if _, err := exec.LookPath("docker"); err != nil {
		t.Skip("no docker command")
	}
	if err := exec.Command("docker", "image", "inspect", hookTestImage).Run(); err != nil {
		t.Skipf("the engine has no image %s", hookTestImage)
	}
	arch, err := exec.Command("docker", "version", "--format", "{{.Server.Arch}}").Output()
	if err != nil {
		t.Fatal(err)
	}
	c := newAppCase(t, m)
	c.s.limits = wall.Limits{Memory: "512m"}
	c.s.helper = filepath.Join(t.TempDir(), "qory-linux")
	build := exec.Command("go", "build", "-buildvcs=false", "-o", c.s.helper, ".")
	build.Dir = ".."
	build.Env = append(os.Environ(), "CGO_ENABLED=0", "GOOS=linux", "GOARCH="+strings.TrimSpace(string(arch)))
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	t.Cleanup(cancel)
	runs, id := filepath.Join(t.TempDir(), "runs"), event.NewRunID()
	g, err := gateway.Start(ctx, gateway.Config{Version: "test", RunDir: func(id string) string { return filepath.Join(runs, id) }})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = g.Close(context.Background()) })
	run, err := session.Open(ctx, session.OpenSpec{RunsDir: runs, Gateway: session.LocalGateway(g.LocalLink()), RunID: id, ForagerVersion: "test", Image: hookTestImage,
		Wall: &wall.Docker{Helper: c.s.helper, RelayArgs: relayArgs, NestArgs: nestArgs, HoldArgs: holdArgs, User: fmt.Sprintf("%d:%d", os.Getuid(), os.Getgid())}})
	if err != nil {
		t.Fatal(err)
	}
	app := &dockerApp{Run: run, t: t, name: "qory-stepapp-" + id, id: id, end: end}
	t.Cleanup(func() {
		_ = exec.Command("docker", "rm", "--force", app.name).Run()
		if _, err := run.Close(context.Background(), session.Outcome{State: event.StateSucceeded}); err != nil {
			t.Errorf("the run's close: %v", err)
		}
	})
	c.s.run = app
	return ctx, c, app
}

// TestAStepReachesTheAppOnLocalhostInARealContainer runs two steps in Forager's step
// containers on this machine's engine, beside an app container. The first reaches the app at
// QORY_APP_ADDRESS, on 127.0.0.1 and on ::1, cannot listen on the app's port, and exits 7. The
// second has a relay that cannot start: the step exits 1 with the relay's error, and its command
// does not run.
func TestAStepReachesTheAppOnLocalhostInARealContainer(t *testing.T) {
	m := lockedChecks("reach", "no-relay")
	m.Steps[0].Command = `wget -Y off -qO- "$QORY_APP_ADDRESS" && wget -Y off -qO- http://127.0.0.1:8080/ && wget -Y off -qO- 'http://[::1]:8080/' || exit 1
nc -l -p 8080 </dev/null 2>&1
exit 7`
	m.Steps[1].Command = "echo ran"
	ctx, c, _ := newDockerAppCase(t, m, "")
	folder, stops, err := runSteps(ctx, c.s)
	if err != nil || len(stops) != 0 {
		t.Fatalf("runSteps: %v, stops %q", err, stops)
	}
	rec, raw := record(t, folder, passFirst, "reach")
	log, _ := os.ReadFile(filepath.Join(folder, passFirst, "reach", "log"))
	if rec.Exit == nil || *rec.Exit != 7 || !strings.HasPrefix(string(log), "the app\nthe app\nthe app\n") || !strings.Contains(string(log), "in use") {
		t.Errorf("result.json %s, log %q, want exit 7, the app three times and its port in use", raw, log)
	}
	rec, raw = record(t, folder, passFirst, "no-relay")
	log, _ = os.ReadFile(filepath.Join(folder, passFirst, "no-relay", "log"))
	if rec.Exit == nil || *rec.Exit != 1 || !strings.Contains(string(log), "is not port=host:port") || strings.Contains(string(log), "ran\n") {
		t.Errorf("result.json %s, log %q, want exit 1 with the relay's error", raw, log)
	}
}

// TestAnAppThatEndsDuringACheckStopsTheStepsLeftInARealContainer: the app ends during the
// first check, once with exit status 3 and once at its memory limit. That check and each step
// left of the pass get the app's end as their stop line, and no step left runs: a check that
// starts its server when the app does not answer would find the port in use.
func TestAnAppThatEndsDuringACheckStopsTheStepsLeftInARealContainer(t *testing.T) {
	for name, tc := range map[string]struct {
		end  string
		want []string
	}{
		"exit": {"exit 3", []string{"Fix the app: it exited with 3 during the checks."}},
		// Docker does not report each memory kill.
		"memory": {"exec tail /dev/zero", []string{textAppMemory, textAppKilled}},
	} {
		t.Run(name, func(t *testing.T) {
			m := lockedChecks("ac-1-1", "ac-2-1", "ac-3-1")
			m.Steps[0].Command = `wget -Y off -qO- "$QORY_APP_ADDRESS" && wget -Y off -qO- "${QORY_APP_ADDRESS}end"`
			m.Steps[1].Command = `wget -Y off -qO- "$QORY_APP_ADDRESS" || nc -l -p 8080 </dev/null`
			m.Steps[2].Command = "echo no app needed"
			ctx, c, app := newDockerAppCase(t, m, tc.end)
			folder, stops, err := runSteps(ctx, c.s)
			if err != nil {
				t.Fatal(err)
			}
			if len(stops) != 3 {
				t.Errorf("stops %q, want one for each step", stops)
			}
			for _, id := range []string{"ac-1-1", "ac-2-1", "ac-3-1"} {
				rec, raw := record(t, folder, passFirst, id)
				if rec.State != "stopped" || rec.Stop == nil || !slices.Contains(tc.want, *rec.Stop) {
					log, _ := os.ReadFile(filepath.Join(folder, passFirst, id, "log"))
					t.Errorf("result.json %s, log %q, want the stop line %q", raw, log, tc.want)
				}
			}
			if slices.ContainsFunc(app.ran, func(s string) bool { return s != "step first/ac-1-1" }) {
				t.Errorf("the steps that ran are %q, want none after the first check", app.ran)
			}
		})
	}
}

// TestEachStepStartsFromTheInstallationInARealContainer runs one install and two locked
// checks in Forager's step containers. The install cannot write the file that the second check
// alone locks. Each check finds what the install left, changes it and fails, and its second run
// finds it unchanged.
func TestEachStepStartsFromTheInstallationInARealContainer(t *testing.T) {
	m := lockedChecks("ac-1-1", "ac-2-1")
	m.Install = []stepmanifest.Install{{Minutes: 1, Command: `(echo changed >locked.sh) 2>/dev/null; mkdir node_modules && ` +
		`echo package >node_modules/p && ln node_modules/p node_modules/q && echo browser >"$HOME/b"`}}
	for i := range m.Steps {
		m.Steps[i].Command = `cat node_modules/p node_modules/q "$HOME/b" locked.sh; echo changed | tee node_modules/p >"$HOME/b"; exit 1`
	}
	m.Steps[1].ReadOnly = []stepmanifest.Place{{Path: "locked.sh"}}
	ctx, c, app := newDockerAppCase(t, m, "")
	c.clones.files["locked.sh"], c.clones.readOnly = "locked\n", []string{"locked.sh"}
	folder, stops, err := runSteps(ctx, c.s)
	if err != nil || len(stops) != 0 {
		t.Fatalf("runSteps: %v, stops %q", err, stops)
	}
	want := []string{"step first, install[0]", "step first/ac-1-1", "step first/ac-1-1", "step first/ac-2-1", "step first/ac-2-1"}
	if !slices.Equal(app.ran, want) {
		t.Errorf("the steps that ran are %q, want %q", app.ran, want)
	}
	for _, id := range []string{"ac-1-1", "ac-2-1"} {
		if log, _ := readFile(t, folder, "first/"+id+"/log"); log != "package\npackage\nbrowser\nlocked\n" {
			t.Errorf("%s: the log has %q, want what the install left", id, log)
		}
	}
}
