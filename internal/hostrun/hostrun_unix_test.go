//go:build unix

package hostrun

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/qoryai/qory/internal/pool/child"
	"github.com/qoryai/qory/internal/secretmask"
	"github.com/qoryai/qory/internal/suite"
	"github.com/qoryai/qory/internal/testenv"
)

// shell is a command that runs script, with PATH alone and a grace of half a second.
func shell(t *testing.T, script string, log *bytes.Buffer) Command {
	t.Helper()
	old := grace
	grace = 500 * time.Millisecond
	t.Cleanup(func() { grace = old })
	return Command{Args: []string{"/bin/sh", "-c", script}, Dir: t.TempDir(), Env: []string{"PATH=" + os.Getenv("PATH")}, Limit: time.Minute, Log: log}
}

func run(t *testing.T, ctx context.Context, c Command) Result {
	t.Helper()
	r, err := Run(ctx, c)
	if err != nil {
		t.Fatal(err)
	}
	if r.Duration <= 0 || r.Duration > 10*time.Second {
		t.Errorf("the command took %s", r.Duration)
	}
	r.Duration = 0
	return r
}

// pid is the process id that a script wrote to the file pid in dir.
func pid(t *testing.T, dir string) int {
	t.Helper()
	for range 200 {
		b, _ := os.ReadFile(filepath.Join(dir, "pid"))
		if id, err := strconv.Atoi(strings.TrimSpace(string(b))); err == nil && bytes.HasSuffix(b, []byte("\n")) {
			return id
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatal("the script wrote no process id")
	return 0
}

func TestACommandEndsWithItsStatus(t *testing.T) {
	for script, want := range map[string]Result{
		"echo out; echo err >&2":                {},
		"echo out; echo err >&2; exit 143":      {ExitCode: 143},
		"echo out; echo err >&2; kill -KILL $$": {ExitCode: -1, Signal: 9},
	} {
		var log bytes.Buffer
		if got := run(t, context.Background(), shell(t, script, &log)); got != want {
			t.Errorf("%s: %+v, want %+v", script, got, want)
		}
		if log.String() != "out\nerr\n" {
			t.Errorf("%s: the log is %q", script, log.String())
		}
	}
}

func TestACommandGetsOnlyItsVariables(t *testing.T) {
	t.Setenv("QORY_TEST_SERVER_VARIABLE", "x")
	var log bytes.Buffer
	c := shell(t, `echo "${QORY_TEST_SERVER_VARIABLE-none}"; pwd -P`, &log)
	c.Env = nil
	run(t, context.Background(), c)
	dir, err := filepath.EvalSymlinks(c.Dir)
	if err != nil {
		t.Fatal(err)
	}
	if want := "none\n" + dir + "\n"; log.String() != want {
		t.Errorf("the log is %q, want %q", log.String(), want)
	}
}

// TestAStopEndsTheWholeGroup stops a command whose shell ends on SIGTERM and whose child
// ignores it.
func TestAStopEndsTheWholeGroup(t *testing.T) {
	const script = `(trap '' TERM; while :; do sleep 0.1; done) & echo $! > pid; wait`
	for name, want := range map[string]Result{
		"limit":  {ExitCode: -1, Signal: 15, TimedOut: true},
		"cancel": {ExitCode: -1, Signal: 15, Cancelled: true},
	} {
		t.Run(name, func(t *testing.T) {
			c := shell(t, script, new(bytes.Buffer))
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			if name == "limit" {
				c.Limit = time.Second
			} else {
				go func() {
					pid(t, c.Dir)
					cancel()
				}()
			}
			if got := run(t, ctx, c); got != want {
				t.Errorf("%+v, want %+v", got, want)
			}
			if id := pid(t, c.Dir); !testenv.Gone(id) {
				t.Errorf("the child %d still runs", id)
			}
		})
	}
}

func TestACancelledContextStartsNothing(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	c := shell(t, "echo $$ > pid", new(bytes.Buffer))
	r, err := Run(ctx, c)
	if want := (Result{ExitCode: -1, Cancelled: true}); err != nil || r != want {
		t.Errorf("%+v, %v, want %+v", r, err, want)
	}
	if _, err := os.Stat(filepath.Join(c.Dir, "pid")); err == nil {
		t.Error("the command ran")
	}
}

func TestAChildThatHoldsTheOutputDoesNotHang(t *testing.T) {
	var log bytes.Buffer
	c := shell(t, "sleep 60 & echo $! > pid; echo out", &log)
	if got := run(t, context.Background(), c); got != (Result{}) {
		t.Errorf("%+v", got)
	}
	if log.String() != "out\n" {
		t.Errorf("the log is %q", log.String())
	}
	if id := pid(t, c.Dir); !testenv.Gone(id) {
		t.Errorf("the child %d still runs", id)
	}
}

func TestStartedGetsTheGroup(t *testing.T) {
	var got Group
	ctx := WithStarted(context.Background(), func(g Group) error {
		if !g.Runs() {
			t.Error("the group does not run")
		}
		got = g
		return nil
	})
	c := shell(t, "echo $$ > pid", new(bytes.Buffer))
	run(t, ctx, c)
	if got.ID != pid(t, c.Dir) || got.Runs() {
		t.Errorf("the group is %+v", got)
	}

	refused := errors.New("refused")
	ctx = WithStarted(context.Background(), func(Group) error { return refused })
	start := time.Now()
	if _, err := Run(ctx, shell(t, "sleep 60", new(bytes.Buffer))); err != refused || time.Since(start) > 10*time.Second {
		t.Errorf("%v after %s", err, time.Since(start))
	}
}

// TestEndLeavesAnotherProcess ends a group by the start of another process first, then by
// its start.
func TestEndLeavesAnotherProcess(t *testing.T) {
	old := grace
	grace = 500 * time.Millisecond
	t.Cleanup(func() { grace = old })
	cmd := exec.Command("sleep", "60")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	ended := make(chan struct{})
	go func() { _ = cmd.Wait(); close(ended) }()
	t.Cleanup(func() { _ = cmd.Process.Kill(); <-ended })
	id := cmd.Process.Pid
	stamp, err := child.StartStamp(id)
	if err != nil {
		t.Fatal(err)
	}
	Group{ID: id, Start: "1" + stamp}.End()
	select {
	case <-ended:
		t.Fatal("End ended a process with another start")
	case <-time.After(100 * time.Millisecond):
	}
	Group{ID: id, Start: stamp}.End()
	select {
	case <-ended:
	case <-time.After(5 * time.Second):
		t.Fatal("End left the group")
	}
}

func TestALogKeepsBothEnds(t *testing.T) {
	line := strings.Repeat("x", 1023) + "\n"
	for _, c := range []struct {
		name  string
		lines int
		cut   bool
	}{{"short", 3, false}, {"over the first part", 1100, false}, {"long", 1800, true}} {
		var out bytes.Buffer
		l := NewLog(&out)
		all := "start\n" + strings.Repeat(line, c.lines) + "end\n"
		for rest := []byte(all); len(rest) > 0; {
			n := min(len(rest), 32<<10)
			if _, err := l.Write(rest[:n]); err != nil {
				t.Fatal(err)
			}
			rest = rest[n:]
		}
		if err := l.Close(); err != nil {
			t.Fatal(err)
		}
		want := all
		if c.cut {
			want = all[:maxFirst] + textLogCut + all[len(all)-maxLast:]
		}
		if out.String() != want {
			t.Errorf("%s: the log has %d bytes, want %d", c.name, out.Len(), len(want))
		}
		if got := suite.NewResult(1, out.Bytes()); got != suite.NewResult(1, []byte(all)) {
			t.Errorf("%s: the result of the suite from the log is another one", c.name)
		}
	}
}

func TestALogMasksASecret(t *testing.T) {
	const secret = "example-secret-value"
	old := secretmask.SetDefault(secretmask.New())
	t.Cleanup(func() { secretmask.SetDefault(old) })
	secretmask.Default().Add(secret)
	var out bytes.Buffer
	l := NewLog(&out)
	// The secret comes in two writes.
	for _, part := range []string{"the key " + secret[:10], secret[10:] + " end\n"} {
		if _, err := l.Write([]byte(part)); err != nil {
			t.Fatal(err)
		}
	}
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	if got, want := out.String(), "the key *** end\n"; got != want {
		t.Errorf("the log is %q, want %q", got, want)
	}
}
