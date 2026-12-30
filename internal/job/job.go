// Package job runs the long work of a member's run, such as the full suite, in qory's MCP
// server. A call of a tool may last only minutes, so one call starts a job and later calls
// ask for its result.
//
// The state and the log of the last job are in the directory of the run in the cache, which
// only the server that has the run writes. An agent that Codex starts has a server of its own:
// its job is in a folder of its own there, see [OpenApart]. One job of a run runs at a time,
// whichever server runs it. A job whose server stopped did not run: [Open] and the start of the
// next job end the commands that it left, and the job can start again.
package job

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/qoryai/qory/internal/foragerdir"
	"github.com/qoryai/qory/internal/hostgit"
	"github.com/qoryai/qory/internal/hostrun"
)

// The files in the directory of the run.
const (
	stateFile = "job.json"
	logFile   = "job.log"
	// lockFile is held by the server whose job runs, and apartDir has the folders of
	// [OpenApart].
	lockFile = "jobs.lock"
	apartDir = "jobs"
)

// endWait is the most time to wait for the job of another server to end.
const endWait = 10 * time.Second

// Func is the work of a job. It returns soon after ctx ends, as [hostrun.Run] does, and its
// result is written as JSON. It needs no Engine: [Step] does nothing without one.
type Func func(ctx context.Context, log io.Writer) (any, error)

// Status is how far a job is.
type Status struct {
	Kind    string `json:"kind"`
	Running bool   `json:"running"`
	// Step is the last text of [Step] in a running job, "" before the first, and Since when it
	// or the job started.
	Step  string    `json:"-"`
	Since time.Time `json:"-"`
	// Result is the result of a job that ended without an error, and Error the error of one
	// that ended with one.
	Result json.RawMessage `json:"result,omitempty"`
	Error  string          `json:"error,omitempty"`
}

// state is the state file. The zero state is no job.
type state struct {
	Status
	// Groups are the commands that the running job started and that still ran when the last of
	// them started.
	Groups []hostrun.Group `json:"groups,omitempty"`
}

// RunningError is the start of a job while the job Kind runs, "" for one of another server.
type RunningError struct{ Kind string }

func (e *RunningError) Error() string { return "the job " + e.Kind + " still runs" }

// ErrOver is the start of a job of a run that is over.
var ErrOver = errors.New("the run is over")

// Engine runs the jobs of one server for one run, one at a time.
type Engine struct {
	// runDir is the directory of the run, and dir the one with this server's job: runDir
	// itself, or a folder of [OpenApart], which has live.
	runDir, dir foragerdir.Dir
	live        func() bool
	ctx         context.Context
	cancel      context.CancelFunc

	mu    sync.Mutex
	state state
	// lock is the lock of the run's jobs while a job runs.
	lock *foragerdir.Lock
	// ended is closed at the end of the last job that this Engine started.
	ended chan struct{}
}

// Open opens the jobs of the run whose directory in the cache is dir. This process has the
// lock of the run until after [Engine.Close]. The commands of the jobs whose servers stopped are
// ended, and there is then no job.
func Open(dir foragerdir.Dir) (*Engine, error) {
	if err := endJobs(dir); err != nil {
		return nil, err
	}
	e := &Engine{runDir: dir, dir: dir}
	var err error
	if e.state, err = readState(dir); err != nil {
		return nil, err
	}
	if e.state.Running {
		e.state = state{}
	}
	e.ctx, e.cancel = context.WithCancel(context.Background())
	return e, nil
}

// OpenApart opens jobs of the run whose directory in the cache is run and which another process
// has. A job starts only while live, and the [Engine.Close] of that process ends it.
func OpenApart(run foragerdir.Dir, live func() bool) (*Engine, error) {
	if err := foragerdir.MakePrivateDir(run.Path(apartDir), "the cache"); err != nil {
		return nil, err
	}
	dir, err := os.MkdirTemp(run.Path(apartDir), "")
	if err != nil {
		return nil, err
	}
	e := &Engine{runDir: run, dir: foragerdir.Dir(dir), live: live}
	e.ctx, e.cancel = context.WithCancel(context.Background())
	return e, nil
}

// readState is the state in dir, the zero state for none.
func readState(dir foragerdir.Dir) (s state, err error) {
	b, err := os.ReadFile(dir.Path(stateFile))
	if errors.Is(err, fs.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return s, err
	}
	if err := json.Unmarshal(b, &s); err != nil {
		return s, fmt.Errorf("read %s: %w", dir.Path(stateFile), err)
	}
	return s, nil
}

// endJobs ends the job of the run that runs in any server, and the commands of those whose
// server stopped. A server whose job does not end keeps the lock, so no other job starts.
func endJobs(run foragerdir.Dir) error {
	for deadline := time.Now().Add(endWait); ; time.Sleep(50 * time.Millisecond) {
		lock, err := foragerdir.LockFile(run.Path(lockFile))
		if err == nil {
			err = endLeft(run)
			return errors.Join(err, lock.Release())
		}
		if !errors.Is(err, foragerdir.ErrLocked) {
			return err
		}
		if time.Now().After(deadline) {
			return nil
		}
		// The job can start a command until its server sees the end of the one before.
		if _, err := endCommands(run); err != nil {
			return err
		}
	}
}

// endLeft is [endCommands] with the lock of the run's jobs: a job that the state says runs has
// no server, so its folder goes too.
func endLeft(run foragerdir.Dir) error {
	left, err := endCommands(run)
	for _, dir := range left {
		err = errors.Join(err, os.RemoveAll(string(dir)))
	}
	return err
}

// endCommands ends the commands of the jobs of the run that run by their states, and returns the
// folders of [OpenApart] among those.
func endCommands(run foragerdir.Dir) (apart []foragerdir.Dir, err error) {
	entries, err := os.ReadDir(run.Path(apartDir))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	dirs := []foragerdir.Dir{run}
	for _, entry := range entries {
		// Finder can put a file there.
		if entry.IsDir() {
			dirs = append(dirs, foragerdir.Dir(filepath.Join(run.Path(apartDir), entry.Name())))
		}
	}
	for i, dir := range dirs {
		s, err := readState(dir)
		if err != nil {
			return nil, err
		}
		if !s.Running {
			continue
		}
		for _, g := range s.Groups {
			g.End()
		}
		if i > 0 {
			apart = append(apart, dir)
		}
	}
	return apart, nil
}

// LogPath is the file with the log of the last job.
func (e *Engine) LogPath() string { return e.dir.Path(logFile) }

// Start starts f as the job kind, in place of the last job and its result. While that one
// or the job of another server runs, the error is a [*RunningError].
func (e *Engine) Start(kind string, f Func) (err error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.state.Running {
		return &RunningError{e.state.Kind}
	}
	lock, err := foragerdir.LockFile(e.runDir.Path(lockFile))
	if errors.Is(err, foragerdir.ErrLocked) {
		return &RunningError{}
	}
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			_ = lock.Release()
		}
	}()
	// The process that has the run ends its jobs after the run is over, so it finds a job that
	// starts now.
	if e.live != nil && !e.live() {
		return ErrOver
	}
	if err := endLeft(e.runDir); err != nil {
		return err
	}
	log, err := os.OpenFile(e.LogPath(), os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if err := e.set(state{Status: Status{Kind: kind, Running: true, Since: time.Now()}}); err != nil {
		log.Close()
		return err
	}
	e.lock, e.ended = lock, make(chan struct{})
	go e.run(f, log, e.ended)
	return nil
}

func (e *Engine) run(f Func, file *os.File, ended chan struct{}) {
	defer close(ended)
	log := hostrun.NewLog(file)
	// Each git of a job starts in the root folder, see [hostgit.FromRoot].
	ctx := hostgit.FromRoot(context.WithValue(e.ctx, engineKey{}, e))
	result, err := f(hostrun.WithStarted(ctx, e.started), log)
	// The job ended as it did, with or without its log.
	_ = log.Close()
	_ = file.Close()
	var b []byte
	if err == nil {
		b, err = json.Marshal(result)
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	defer func() { _ = e.lock.Release() }()
	if err != nil && e.ctx.Err() != nil {
		// The state file stays at running: for the next server, the job did not run.
		e.state = state{}
		return
	}
	next := state{Status: Status{Kind: e.state.Kind, Result: b}}
	if err != nil {
		next.Error = err.Error()
	}
	if e.set(next) != nil {
		// This server still has the result. For the next one, the job did not run.
		e.state = next
	}
}

// started adds the process group g of a command to the state.
func (e *Engine) started(g hostrun.Group) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	next := e.state
	next.Groups = append(slices.DeleteFunc(slices.Clone(next.Groups), func(g hostrun.Group) bool { return !g.Runs() }), g)
	return e.set(next)
}

// set writes the state next and makes it the current one.
func (e *Engine) set(next state) error {
	b, err := json.Marshal(next)
	if err != nil {
		return err
	}
	if err := e.dir.ReplaceFile(stateFile, append(b, '\n')); err != nil {
		return err
	}
	e.state = next
	return nil
}

type engineKey struct{}

// Step says that the job of ctx is now at the step text.
func Step(ctx context.Context, text string) {
	e, ok := ctx.Value(engineKey{}).(*Engine)
	if !ok {
		return
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	e.state.Step, e.state.Since = text, time.Now()
}

// Ask is the status of the last job, and false when there is none. While the job runs, Ask
// waits for its end, for at most wait and until ctx ends.
func (e *Engine) Ask(ctx context.Context, wait time.Duration) (Status, bool) {
	e.mu.Lock()
	running, ended := e.state.Running, e.ended
	e.mu.Unlock()
	if running {
		select {
		case <-ended:
		case <-time.After(wait):
		case <-ctx.Done():
		}
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.state.Status, e.state.Kind != ""
}

// Close cancels the running job, waits for its end, and so ends its commands. A job that
// fails then did not run. The Close of [Open] also ends the job of another server; the run is
// no longer live for it before. The Close of [OpenApart] removes the folder of its job.
func (e *Engine) Close() {
	e.cancel()
	e.mu.Lock()
	running, ended := e.state.Running, e.ended
	e.mu.Unlock()
	if running {
		<-ended
	}
	if e.live != nil {
		_ = os.RemoveAll(string(e.dir))
		return
	}
	_ = endJobs(e.runDir)
}
