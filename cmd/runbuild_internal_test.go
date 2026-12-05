package cmd

import (
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/qoryai/forager/event"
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
