//go:build unix

package job

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/qoryai/qory/internal/foragerdir"
	"github.com/qoryai/qory/internal/hostgit"
	"github.com/qoryai/qory/internal/hostrun"
	"github.com/qoryai/qory/internal/testenv"
)

// envServer is the directory of a run for which the test binary is a server that dies in a
// job, see [TestMain].
const envServer = "QORY_TEST_JOB_SERVER"

func TestMain(m *testing.M) {
	if dir := os.Getenv(envServer); dir != "" {
		server(foragerdir.Dir(dir))
	}
	os.Exit(m.Run())
}

// server starts a job in dir and waits to be killed.
func server(dir foragerdir.Dir) {
	e, err := Open(dir)
	if err == nil {
		err = e.Start("suite", command(string(dir)))
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	select {}
}

// command is a job of one command with a child, whose process id it writes to the file pid in dir.
func command(dir string) Func {
	return func(ctx context.Context, log io.Writer) (any, error) {
		r, err := hostrun.Run(ctx, hostrun.Command{Args: []string{"/bin/sh", "-c", "sleep 60 & echo $! > pid; wait"},
			Dir: dir, Env: []string{"PATH=" + os.Getenv("PATH")}, Limit: time.Minute, Log: log})
		if err == nil && r.Cancelled {
			err = context.Cause(ctx)
		}
		return r, err
	}
}

func open(t *testing.T, dir foragerdir.Dir) *Engine {
	t.Helper()
	e, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(e.Close)
	return e
}

func start(t *testing.T, e *Engine, kind string, f Func) {
	t.Helper()
	if err := e.Start(kind, f); err != nil {
		t.Fatal(err)
	}
}

// ask is the status of the job of e, without its times.
func ask(t *testing.T, e *Engine, wait time.Duration) Status {
	t.Helper()
	s, ok := e.Ask(context.Background(), wait)
	if ok != (s.Kind != "") {
		t.Errorf("there is a job: %t, and it is %+v", ok, s)
	}
	if s.Running == s.Since.IsZero() {
		t.Errorf("the job runs: %t, since %s", s.Running, s.Since)
	}
	s.Since = time.Time{}
	return s
}

func same(t *testing.T, got, want Status) {
	t.Helper()
	g, w := fmt.Sprintf("%+v", got), fmt.Sprintf("%+v", want)
	if g != w {
		t.Errorf("the job is %s, want %s", g, w)
	}
}

// child is the process id in the file pid in dir, once the job's command wrote it and the
// state has the command's group.
func child(t *testing.T, dir foragerdir.Dir) int {
	t.Helper()
	for range 400 {
		b, _ := os.ReadFile(dir.Path("pid"))
		s, _ := os.ReadFile(dir.Path(stateFile))
		if id, err := strconv.Atoi(strings.TrimSpace(string(b))); err == nil && strings.Contains(string(s), `"groups"`) {
			return id
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatal("the job's command did not start")
	return 0
}

func TestAJobFromStartToResult(t *testing.T) {
	dir := foragerdir.Dir(t.TempDir())
	e := open(t, dir)
	same(t, ask(t, e, time.Minute), Status{})

	steps, end := make(chan string), make(chan error)
	f := func(ctx context.Context, log io.Writer) (any, error) {
		for text := range steps {
			Step(ctx, text)
			steps <- ""
		}
		fmt.Fprintln(log, "out")
		return map[string]int{"exit": 1}, <-end
	}
	start(t, e, "suite", f)
	same(t, ask(t, e, 0), Status{Kind: "suite", Running: true})
	steps <- "install"
	<-steps
	same(t, ask(t, e, 10*time.Millisecond), Status{Kind: "suite", Running: true, Step: "install"})
	var running *RunningError
	if err := e.Start("push", f); !errors.As(err, &running) || running.Kind != "suite" {
		t.Errorf("a second start: %v", err)
	}

	close(steps)
	go func() { time.Sleep(50 * time.Millisecond); end <- nil }()
	want := Status{Kind: "suite", Result: json.RawMessage(`{"exit":1}`)}
	same(t, ask(t, e, time.Minute), want)
	same(t, ask(t, e, time.Minute), want)
	if b, err := os.ReadFile(e.LogPath()); err != nil || string(b) != "out\n" {
		t.Errorf("the log is %q, %v", b, err)
	}

	// The next server has the result too, until the next job.
	e.Close()
	e = open(t, dir)
	same(t, ask(t, e, 0), want)
	start(t, e, "push", func(context.Context, io.Writer) (any, error) { return nil, errors.New("no access") })
	same(t, ask(t, e, time.Minute), Status{Kind: "push", Error: "no access"})
}

func TestAnAskEndsWithItsContext(t *testing.T) {
	e := open(t, foragerdir.Dir(t.TempDir()))
	start(t, e, "suite", func(ctx context.Context, _ io.Writer) (any, error) { <-ctx.Done(); return nil, ctx.Err() })
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if s, ok := e.Ask(ctx, time.Minute); !ok || !s.Running {
		t.Errorf("%+v, %t", s, ok)
	}
}

func TestAJobNeedsNoEngine(t *testing.T) {
	Step(context.Background(), "install")
}

func TestCloseEndsTheJob(t *testing.T) {
	dir := foragerdir.Dir(t.TempDir())
	e := open(t, dir)
	start(t, e, "suite", command(string(dir)))
	id := child(t, dir)
	e.Close()
	if !testenv.Gone(id) {
		t.Errorf("the process %d still runs", id)
	}
	same(t, ask(t, e, 0), Status{})
	same(t, ask(t, open(t, dir), 0), Status{})
}

// TestAServerThatDied kills a server in a job and opens the run again: the commands of the
// job are ended, and the job can start again.
func TestAServerThatDied(t *testing.T) {
	dir := foragerdir.Dir(t.TempDir())
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	server := exec.Command(self, "-test.run=^$")
	server.Env = append(os.Environ(), envServer+"="+string(dir))
	server.Stderr = os.Stderr
	if err := server.Start(); err != nil {
		t.Fatal(err)
	}
	id := child(t, dir)
	_ = server.Process.Kill()
	_ = server.Wait()
	if testenv.Ended(id) {
		t.Fatal("the job's command ended with its server")
	}

	e := open(t, dir)
	if !testenv.Gone(id) {
		t.Errorf("the process %d still runs", id)
	}
	same(t, ask(t, e, 0), Status{})
	start(t, e, "suite", func(context.Context, io.Writer) (any, error) { return 1, nil })
	same(t, ask(t, e, time.Minute), Status{Kind: "suite", Result: json.RawMessage("1")})
}

// TestAnotherProcessWithTheIDStays opens a run whose state has the process id of a program
// that started at another time.
func TestAnotherProcessWithTheIDStays(t *testing.T) {
	other := exec.Command("sleep", "60")
	other.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := other.Start(); err != nil {
		t.Fatal(err)
	}
	ended := make(chan struct{})
	go func() { _ = other.Wait(); close(ended) }()
	t.Cleanup(func() { _ = other.Process.Kill(); <-ended })

	dir := t.TempDir()
	b, err := json.Marshal(state{Status: Status{Kind: "suite", Running: true}, Groups: []hostrun.Group{{ID: other.Process.Pid, Start: "1.000001"}}})
	if err == nil {
		err = os.WriteFile(filepath.Join(dir, stateFile), b, 0o600)
	}
	if err != nil {
		t.Fatal(err)
	}
	same(t, ask(t, open(t, foragerdir.Dir(dir)), 0), Status{})
	select {
	case <-ended:
		t.Error("the other program was ended")
	case <-time.After(100 * time.Millisecond):
	}
}

// TestAJobStartsGitInTheRootFolder: the git of a job goes to its folder itself.
func TestAJobStartsGitInTheRootFolder(t *testing.T) {
	dir := t.TempDir()
	testenv.Shim(t, "git", dir)
	e := open(t, foragerdir.Dir(t.TempDir()))
	start(t, e, "suite", func(ctx context.Context, _ io.Writer) (any, error) {
		cmd, err := hostgit.Command(ctx, dir, "init", "--quiet")
		if err != nil {
			return nil, err
		}
		return nil, cmd.Run()
	})
	if s := ask(t, e, time.Minute); s.Running || s.Error != "" {
		t.Errorf("the job is %+v", s)
	}
	if _, err := os.Stat(filepath.Join(dir, ".git")); err != nil {
		t.Error(err)
	}
}
