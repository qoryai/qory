package cmd

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/qoryai/forager/event"
	"github.com/qoryai/forager/session"
	"github.com/qoryai/integrations/contracts"

	"github.com/qoryai/qory/internal/compose"
)

// TestTheBuildsCauseIsItsLastLine is a record whose build join, step 3, wrote its lines
// to stderr over two chunks, between lines of another step: the build's cause is its last
// line that is not blank, with ? for what does not print, and cut at its most
// characters. A record with no build join, or none at all, has no cause.
func TestTheBuildsCauseIsItsLastLine(t *testing.T) {
	logLine := func(step int, stream, text string) map[string]any {
		return map[string]any{"type": event.RunLog, "data": map[string]any{"step": step, "stream": stream, "bytes": base64.StdEncoding.EncodeToString([]byte(text))}}
	}
	long := strings.Repeat("x", maxCauseLine+20)
	for _, c := range []struct {
		name   string
		events []map[string]any
		want   string
	}{
		{"last line", []map[string]any{
			{"type": event.StepStarted, "data": map[string]any{"step": 2, "kind": event.StepFetch}},
			logLine(2, "stderr", "fetch failed once\n"),
			{"type": event.StepStarted, "data": map[string]any{"step": 3, "kind": event.StepBuildJoin}},
			logLine(3, "stderr", "building\nERROR: failed to solve: \x1b[31mexit code 1"),
			logLine(3, "stdout", "not this\n"),
			logLine(2, "stderr", "nor this\n"),
			logLine(3, "stderr", "\n\n"),
		}, "ERROR: failed to solve: ?[31mexit code 1"},
		{"cut", []map[string]any{
			{"type": event.StepStarted, "data": map[string]any{"step": 1, "kind": event.StepBuildJoin}},
			logLine(1, "stderr", long+"\n"),
		}, strings.Repeat("x", maxCauseLine) + "..."},
		{"no build join", []map[string]any{
			{"type": event.StepStarted, "data": map[string]any{"step": 2, "kind": event.StepFetch}},
			logLine(2, "stderr", "fetch failed\n"),
		}, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			var lines []byte
			for _, e := range c.events {
				b, err := json.Marshal(e)
				if err != nil {
					t.Fatal(err)
				}
				lines = append(append(lines, b...), '\n')
			}
			if err := os.WriteFile(filepath.Join(dir, "session.jsonl"), lines, 0o600); err != nil {
				t.Fatal(err)
			}
			if got := buildCause(dir); got != c.want {
				t.Errorf("the cause is %q, want %q", got, c.want)
			}
		})
	}
	if got := buildCause(t.TempDir()); got != "" {
		t.Errorf("a record with no session.jsonl has the cause %q", got)
	}
}

// TestTheBuildGetsTheModulesVariablesAlone is a compose whose module pnpm exports the
// store, whose module tools exports a folder of its own, and whose configuration sets a
// token and decides TOOLS: the build gets the store and the module's folder in the home,
// never the configuration's variables, which may hold a credential.
func TestTheBuildGetsTheModulesVariablesAlone(t *testing.T) {
	res := &compose.Result{
		Env: map[string]string{
			"pnpm_config_store_dir": "/tmp/pnpm-store", "TOOL_DIR": "$QORY_HARNESS_HOME/modules/tools",
			"API_TOKEN": "token-value", "TOOLS": "/opt/tools",
		},
		Exported: map[string]string{"pnpm_config_store_dir": "pnpm", "TOOL_DIR": "tools"},
	}
	got := moduleEnv(res, "/home/agent/.qory/harness")
	want := []string{"TOOL_DIR=/home/agent/.qory/harness/modules/tools", "pnpm_config_store_dir=/tmp/pnpm-store"}
	if !slices.Equal(got, want) {
		t.Errorf("the build gets %q, want %q", got, want)
	}
	b := &runBuild{build: &contracts.Build{ImageDestination: "registry.example/target"}, moduleEnv: got}
	if r := b.part(); !slices.Equal(r.ModuleEnv, want) {
		t.Errorf("the build part has %q", r.ModuleEnv)
	}
}

// awayRun is a run whose switch of the image is send.
type awayRun struct {
	openedRun
	send func() error
}

func (r awayRun) SwitchImage(context.Context, string) (session.Image, error) {
	return session.Image{}, r.send()
}

// TestACancelEndsTheWaitForTheSwitch is a run stopped while qory waits to send the switch
// again to a gateway that is away: the wait of 1 hour ends at once, with no second send.
func TestACancelEndsTheWaitForTheSwitch(t *testing.T) {
	defer SetSwitchWait(time.Hour, 3*time.Hour)()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	sends := 0
	started := time.Now()
	err := switchImage(ctx, awayRun{send: func() error {
		sends++
		time.AfterFunc(20*time.Millisecond, cancel)
		return &net.OpError{Op: "dial", Net: "tcp", Err: syscall.ECONNREFUSED}
	}}, "registry.example.com/targets/x@sha256:0")
	if !errors.Is(err, context.Canceled) || sends != 1 || time.Since(started) > time.Minute {
		t.Errorf("err = %v after %d sends and %s, want a cancel at once after 1", err, sends, time.Since(started))
	}
}
