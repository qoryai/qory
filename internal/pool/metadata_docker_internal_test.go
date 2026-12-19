//go:build unix

package pool

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// noNodeImage is a wall image with no node, which the test does not pull.
const noNodeImage = "python:3.13-slim"

// TestAWallImageWithoutNodeIsChecked runs the pool's check of the cloud metadata service
// on this machine's engine, from an image with no node, with qory's Linux build as its
// helper: the check runs, and either passes or finds an address that connected, as it
// does on a machine whose rules let a container reach the service. It never fails for
// want of a program in the image, so the pool claims runs from such an image. It skips
// when the engine is not there or has no copy of the image.
func TestAWallImageWithoutNodeIsChecked(t *testing.T) {
	docker, err := exec.LookPath("docker")
	if err != nil {
		t.Skip("no docker on the PATH")
	}
	platform, err := exec.Command(docker, "version", "--format", "{{.Server.Os}}/{{.Server.Arch}}").Output()
	if err != nil {
		t.Skip("docker version failed: no container engine runs")
	}
	if exec.Command(docker, "image", "inspect", noNodeImage).Run() != nil {
		t.Skipf("the engine has no copy of %s", noNodeImage)
	}
	if exec.Command(docker, "run", "--rm", "--pull", "never", "--entrypoint", "sh", noNodeImage, "-c", "command -v node").Run() == nil {
		t.Fatalf("%s has node", noNodeImage)
	}
	_, arch, _ := strings.Cut(strings.TrimSpace(string(platform)), "/")
	dir := t.TempDir()
	helper := filepath.Join(dir, "qory-linux")
	build := exec.Command("go", "build", "-buildvcs=false", "-o", helper, ".")
	build.Dir = filepath.Join("..", "..")
	build.Env = append(os.Environ(), "CGO_ENABLED=0", "GOOS=linux", "GOARCH="+arch)
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}
	s := Settings{State: filepath.Join(dir, "state"), RunConfig: filepath.Join(dir, "runs-config"),
		Probe: Probe{Docker: docker, Image: noNodeImage, Helper: helper}}
	for _, d := range []string{s.State, s.RunConfig} {
		if err := os.Mkdir(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	stopped, err := probe(context.Background(), s)
	if stopped {
		t.Fatal("the check was stopped")
	}
	t.Logf("the check's result: %v", err)
	if err != nil && !strings.HasPrefix(err.Error(), "drop 169.254.169.254 and fd00:ec2::254 in the raw table before Docker starts: a container on the default bridge network connected to ") {
		t.Errorf("the check did not run in an image without node: %v", err)
	}
}
