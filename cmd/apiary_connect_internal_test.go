package cmd

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/qoryai/qory/internal/testenv"
)

// TestRunAgentProgramEndsWhatAWrapperStarted runs a wrapper script whose program hangs past
// the limit: the program gets the interrupt, and one that ignores it is killed.
func TestRunAgentProgramEndsWhatAWrapperStarted(t *testing.T) {
	before := connectTimeout
	connectTimeout = time.Second
	t.Cleanup(func() { connectTimeout = before })
	for _, c := range []struct {
		name, script string
		interrupted  bool
	}{
		{"it ends", `/bin/sh -c 'echo $$ > pid; trap "echo > interrupted; exit 1" INT; while :; do /bin/sleep 0.1; done'`, true},
		{"it ignores the interrupt", `trap "" INT; /bin/sh -c 'echo $$ > pid; exec /bin/sleep 300'; exit 1`, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			wrapper := filepath.Join(dir, "claude")
			if err := os.WriteFile(wrapper, []byte("#!/bin/sh\ncd '"+dir+"'\n"+c.script+"\n"), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := runAgentProgram(wrapper, nil); err == nil {
				t.Error("no error")
			}
			b, err := os.ReadFile(filepath.Join(dir, "pid"))
			if err != nil {
				t.Fatal(err)
			}
			pid, err := strconv.Atoi(strings.TrimSpace(string(b)))
			if err != nil {
				t.Fatal(err)
			}
			for deadline := time.Now().Add(5 * time.Second); !testenv.Ended(pid); time.Sleep(10 * time.Millisecond) {
				if time.Now().After(deadline) {
					_ = syscall.Kill(pid, syscall.SIGKILL)
					t.Fatal("the program still runs")
				}
			}
			if _, err := os.Stat(filepath.Join(dir, "interrupted")); (err == nil) != c.interrupted {
				t.Errorf("the program's file of the interrupt: %v", err)
			}
		})
	}
}
