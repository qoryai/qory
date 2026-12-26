//go:build linux || darwin

package main

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/qoryai/forager/wall"
)

// TestQoryRunsAsTheDockerShim builds qory and runs it through a link named docker in a
// folder with the shim's settings, which name a fake docker: buildx version reaches the
// fake unchanged and the shim exits with the fake's status; buildx build of the
// Dockerfile devcontainer build writes under TMPDIR reaches it with the secrets and a
// rewritten Dockerfile in the shim's folder; a plain docker build stops with the shim's
// line and never reaches the fake.
func TestQoryRunsAsTheDockerShim(t *testing.T) {
	dir := t.TempDir()
	qory := filepath.Join(dir, "qory")
	if out, err := exec.Command("go", "build", "-buildvcs=false", "-o", qory, ".").CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}
	certs := filepath.Join(dir, "certs")
	if err := os.Mkdir(certs, 0o700); err != nil {
		t.Fatal(err)
	}
	logs := filepath.Join(dir, "logs")
	if err := os.Mkdir(logs, 0o700); err != nil {
		t.Fatal(err)
	}
	fake := filepath.Join(dir, "fake-docker")
	script := "#!/bin/sh\nprintf '%s\\n' \"$@\" > " + logs + "/args\nprev=\nfor a; do [ \"$prev\" = -f ] && cp \"$a\" " + logs + "/dockerfile; prev=$a; done\nexit 7\n"
	if err := os.WriteFile(fake, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	settings, _ := json.Marshal(map[string]any{"docker": fake, "bundle": certs + "/ca.pem", "path": certs + "/ca-path", "names": wall.DefaultCAEnv})
	if err := os.WriteFile(filepath.Join(certs, "shim.json"), settings, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(qory, filepath.Join(certs, "docker")); err != nil {
		t.Fatal(err)
	}
	shim := func(args ...string) (int, string) {
		t.Helper()
		_ = os.Remove(filepath.Join(logs, "args"))
		c := exec.Command(filepath.Join(certs, "docker"), args...)
		c.Env = append(os.Environ(), "TMPDIR="+dir)
		var stderr strings.Builder
		c.Stderr = &stderr
		err := c.Run()
		var ee *exec.ExitError
		if err != nil && !errors.As(err, &ee) {
			t.Fatalf("docker %s: %v", strings.Join(args, " "), err)
		}
		return c.ProcessState.ExitCode(), stderr.String()
	}
	read := func(name string) string {
		data, _ := os.ReadFile(filepath.Join(logs, name))
		return string(data)
	}

	if code, _ := shim("buildx", "version"); code != 7 || read("args") != "buildx\nversion\n" {
		t.Errorf("buildx version: status %d, the fake got %q", code, read("args"))
	}

	cli := filepath.Join(dir, "devcontainercli", "container-features", "0.89.0-1")
	if err := os.MkdirAll(cli, 0o700); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(cli, "Dockerfile-with-features")
	if err := os.WriteFile(file, []byte("FROM a\nRUN echo hi\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	code, _ := shim("buildx", "build", "-f", file, "ctx")
	args := strings.Split(strings.TrimSpace(read("args")), "\n")
	// buildx build, the bundle's secret, one secret for each variable, then -f, file and ctx.
	count := 2 + 2 + 2*len(wall.DefaultCAEnv) + 3
	if code != 7 || len(args) != count || strings.Join(args[:4], " ") != "buildx build --secret id=qory_ca,src="+certs+"/ca.pem" ||
		args[len(args)-3] != "-f" || filepath.Dir(args[len(args)-2]) != certs || !strings.HasSuffix(args[len(args)-2], ".qory") || args[len(args)-1] != "ctx" {
		t.Errorf("buildx build: status %d, the fake got %q", code, args)
	}
	if got := read("dockerfile"); !strings.HasPrefix(got, "FROM a\nRUN --mount=type=secret,id=qory_ca,target=/run/qory/ca.pem,mode=0444 ") || !strings.HasSuffix(got, " echo hi\n") {
		t.Errorf("the fake read the Dockerfile\n%s", got)
	}

	code, stderr := shim("build", ".")
	want := "install Docker's buildx plugin in the prebuild image: qory gives certificates only to buildx builds"
	if failed, _ := os.ReadFile(filepath.Join(certs, "failed")); code != 1 || strings.TrimSpace(stderr) != want || string(failed) != want || read("args") != "" {
		t.Errorf("docker build: status %d, %q, the fake got %q", code, stderr, read("args"))
	}
}
