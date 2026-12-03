//go:build unix

package reviewcopy

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/qoryai/qory/internal/hostgit"
	"github.com/qoryai/qory/internal/testenv"
)

// TestCopyObjectsStopsEveryGitOnCancel is a git that starts a child process and waits for
// it: once the copy has started it, a cancel of the context ends CopyObjects, and the
// child process of that git runs no more.
func TestCopyObjectsStopsEveryGitOnCancel(t *testing.T) {
	bin := t.TempDir()
	pidFile := filepath.Join(t.TempDir(), "pid")
	fake := "#!/bin/sh\n" +
		"if [ \"$1\" = version ]; then echo 'git version 2.55.0'; exit 0; fi\n" +
		"sleep 60 &\necho $! > \"$CHILD_PID_FILE\"\nwait\n"
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte(fake), 0o755); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(hostgit.WithBase(t.Context(),
		[]string{"PATH=" + bin + ":/usr/bin:/bin", "CHILD_PID_FILE=" + pidFile}))
	defer cancel()
	done := make(chan error, 1)
	go func() {
		done <- CopyObjects(ctx, t.TempDir(), filepath.Join(t.TempDir(), "copy"), strings.Repeat("a", 40))
	}()
	var pid int
	for deadline := time.Now().Add(10 * time.Second); pid == 0; time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the git of the copy started no child process")
		}
		data, _ := os.ReadFile(pidFile)
		pid, _ = strconv.Atoi(strings.TrimSpace(string(data)))
	}
	cancel()
	select {
	case err := <-done:
		if err == nil {
			t.Error("CopyObjects returned no error after the cancel")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("CopyObjects did not return after the cancel")
	}
	// A container's PID 1 may keep the ended child as a zombie, which kill(pid, 0) finds.
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if testenv.Ended(pid) {
			return
		}
		if time.Now().After(deadline) {
			syscall.Kill(pid, syscall.SIGKILL)
			t.Fatalf("the child process %d of the copy's git runs after the cancel", pid)
		}
	}
}
