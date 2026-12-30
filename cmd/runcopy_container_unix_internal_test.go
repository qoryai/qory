//go:build unix

package cmd

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/qoryai/qory/internal/runcopy"
)

// TestCtrlCHelper is no test: it is the qory that the Ctrl-C of the next test goes to, with the
// docker in the folder of its argument. It starts no test.
func TestCtrlCHelper(t *testing.T) {
	args := helperArgs("ctrl-c")
	if args == nil {
		t.Skip("the qory of another test")
	}
	if len(args) != 1 {
		t.Fatalf("the arguments are %q, want the folder of docker", args)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	c := gitContainer{Docker: filepath.Join(args[0], "docker"), Name: "qory-copy-run-01", Label: "dev.qory.run=run-01", User: "1001:1001", Image: "agent", Output: io.Discard, Session: runcopy.GitSession{Command: "/bin/sh", Dir: "/w"}}
	if code, err := dockerGitContainer(ctx, c); code != -1 || !errors.Is(err, context.Canceled) {
		t.Errorf("%d, %v, want -1 and the end of the context", code, err)
	}
}

// TestACtrlCRemovesAContainerThatTheEngineStillMakes is a Ctrl-C, a SIGINT to the process group of
// qory, while the engine makes the container: docker run ends with 130 at a SIGINT, and the engine
// goes on.
func TestACtrlCRemovesAContainerThatTheEngineStillMakes(t *testing.T) {
	dir := t.TempDir()
	started, container := filepath.Join(dir, "started"), filepath.Join(dir, "container")
	script := "#!/bin/sh\ncase \"$1\" in\n" +
		"run) trap 'exit 130' INT\n" +
		"	(trap '' INT; sleep 1; echo made > " + container + ") > /dev/null 2>&1 &\n" +
		"	echo started > " + started + "; wait; echo 0123456789ab > \"$4\"; exec sleep 30 ;;\n" +
		"rm) rm -f " + container + " ;;\nesac\n"
	if err := os.WriteFile(filepath.Join(dir, "docker"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	qory := exec.Command(os.Args[0], "-test.run=^TestCtrlCHelper$", "--", "ctrl-c", dir)
	qory.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	qory.Stdout, qory.Stderr = os.Stderr, os.Stderr
	if err := qory.Start(); err != nil {
		t.Fatal(err)
	}
	for until := time.Now().Add(20 * time.Second); time.Now().Before(until); time.Sleep(10 * time.Millisecond) {
		if _, err := os.Stat(started); err == nil {
			break
		}
	}
	if err := syscall.Kill(-qory.Process.Pid, syscall.SIGINT); err != nil {
		t.Error(err)
	}
	if err := qory.Wait(); err != nil {
		t.Errorf("qory ended with %v", err)
	}
	time.Sleep(1500 * time.Millisecond)
	if _, err := os.Stat(started); err != nil {
		t.Error("docker run did not start")
	}
	if _, err := os.Stat(container); err == nil {
		t.Error("the container is there after the return")
	}
}
