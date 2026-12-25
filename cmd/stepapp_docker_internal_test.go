//go:build unix

package cmd

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/qoryai/forager/event"
	"github.com/qoryai/forager/gateway"
	"github.com/qoryai/forager/session"
	"github.com/qoryai/forager/wall"
)

// dockerApp is a run on this machine's engine whose app is a container that the test starts
// on the run's inside network under the name qory-app, as Forager's app container is there:
// Forager starts that one only from an image with Docker.
type dockerApp struct {
	*session.Run
	t    *testing.T
	name string
	id   string
}

// StartApp starts an app that answers each connection to port 8080 with "the app".
func (d *dockerApp) StartApp(context.Context, session.AppSpec) (*session.AppResult, error) {
	d.docker("run", "--detach", "--name", d.name, "--memory", "512m", "--network", "qory-"+d.id+"-in", "--network-alias", wall.AppAlias,
		hookTestImage, "nc", "-lk", "-p", "8080", "-e", "/bin/sh", "-c", `read -r _; printf 'HTTP/1.0 200 OK\r\n\r\nthe app\n'`)
	return &session.AppResult{Address: wall.AppAlias + ":8080"}, nil
}

// RunStep runs the step, whose relay gets an address with no port when the step is no-relay.
func (d *dockerApp) RunStep(ctx context.Context, spec session.StepSpec) (*session.StepResult, error) {
	if strings.HasSuffix(spec.Name, "/no-relay") {
		spec.Command[len(spec.Command)-1] = "8080=" + wall.AppAlias
	}
	return d.Run.RunStep(ctx, spec)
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

// TestAStepReachesTheAppOnLocalhostInARealContainer runs two steps in Forager's step
// containers on this machine's engine, beside an app container. The first reaches the app at
// QORY_APP_ADDRESS, on 127.0.0.1 and on ::1, cannot listen on the app's port, and exits 7. The
// second has a relay that cannot start: the step exits 1 with the relay's error, and its command
// does not run. It runs only with QORY_TEST_DOCKER=1, docker on the PATH and the
// image [hookTestImage] on the engine.
func TestAStepReachesTheAppOnLocalhostInARealContainer(t *testing.T) {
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
	m := lockedChecks("reach", "no-relay")
	m.Steps[0].Command = `wget -Y off -qO- "$QORY_APP_ADDRESS" && wget -Y off -qO- http://127.0.0.1:8080/ && wget -Y off -qO- 'http://[::1]:8080/' || exit 1
nc -l -p 8080 </dev/null 2>&1
exit 7`
	m.Steps[1].Command = "echo ran"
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
	defer cancel()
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
	app := &dockerApp{Run: run, t: t, name: "qory-stepapp-" + id, id: id}
	t.Cleanup(func() {
		_ = exec.Command("docker", "rm", "--force", app.name).Run()
		if _, err := run.Close(context.Background(), session.Outcome{State: event.StateSucceeded}); err != nil {
			t.Errorf("the run's close: %v", err)
		}
	})
	c.s.run = app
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
