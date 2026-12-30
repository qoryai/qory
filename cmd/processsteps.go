package cmd

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/qoryai/forager/session"

	"github.com/qoryai/qory/internal/commitcopy"
	"github.com/qoryai/qory/internal/foragerdir"
	"github.com/qoryai/qory/internal/hostrun"
	"github.com/qoryai/qory/internal/job"
	"github.com/qoryai/qory/internal/runcopy"
	"github.com/qoryai/qory/internal/secretmask"
)

// processSteps is the [stepRunner] of a member's session: each step and the app of a pass are
// processes on this computer, with the member's rights, in place of containers. They have the
// folders and the variables that a container has, at paths of this computer, and the whole
// environment of the member's program besides.
//
// Everything ends with the context of the call, and [processSteps.RemoveApp] takes the app
// away. After a crash of this process, [hostrun.WithStarted]'s groups and
// [commitcopy.RemoveLeft] are enough to end what is left.
type processSteps struct {
	// run is the directory of the run in the cache, checkout the root of the checkout that the
	// member works in, and env the environment that the member's program gave qory.
	run      foragerdir.Dir
	checkout string
	env      []string
	// log gets all the output of the steps, and the app's until its port opens, masked.
	log io.Writer
	app *processApp
	// ended are the apps that ended by themselves before their pass was over, see
	// [memberSteps.failPass].
	ended []endedApp
}

// endedApp is the app of a pass that ended by itself: how, and its output, all of it but for
// what is over [maxInstallLog] when cut is true.
type endedApp struct {
	pass   string
	end    *session.AppEnd
	output []byte
	cut    bool
}

var _ stepRunner = (*processSteps)(nil)

// textStepNamed is the line of the log before the output of a step or an app, %s its name.
const textStepNamed = "[qory] %s\n"

// textStepPrepare is the line of a clone that a command could not start in, %w the error.
const textStepPrepare = textStepDisk + "qory could not prepare the copy of a step.\n%w"

// SetupEnv is the environment of the member's program: a step takes the variables that it
// names from it.
func (r *processSteps) SetupEnv(session.SessionSpec) ([]string, error) {
	return slices.Clone(r.env), nil
}

// RunStep runs the command of spec in its clone, and then removes what it made with Docker
// Compose. It uses neither the binds of spec nor its limits but Timeout.
func (r *processSteps) RunStep(ctx context.Context, spec session.StepSpec) (*session.StepResult, error) {
	if ctx.Err() != nil {
		return nil, context.Cause(ctx)
	}
	c, err := commitcopy.Of(r.run, spec.Dir, r.checkout, r.env)
	if err != nil {
		return nil, fmt.Errorf(textStepPrepare, err)
	}
	defer r.removeCopy(c)
	job.Step(ctx, spec.Name)
	out := r.output(spec.Name)
	started := time.Now()
	ended, err := hostrun.Run(ctx, hostrun.Command{Args: r.onComputer(spec), Dir: spec.Dir, Env: c.Env, Limit: spec.Timeout, Log: out.masked})
	res := &session.StepResult{TimedOut: ended.TimedOut, Started: started, Ended: started.Add(ended.Duration)}
	res.ExitCode, res.Signal = asInContainer(ended)
	res.Output, res.OutputCut = out.end()
	switch {
	case err != nil:
		return nil, err
	case ended.Cancelled:
		return res, context.Cause(ctx)
	}
	return res, nil
}

// removeCopy removes what the commands of c made in Docker. What stays is for
// [commitcopy.RemoveLeft], and the log says why: it changes no result.
func (r *processSteps) removeCopy(c *commitcopy.Copy) {
	if err := c.Remove(); err != nil {
		fmt.Fprintf(r.log, textStepNamed, err)
	}
}

// onComputer is the command of spec with the paths of this computer in place of those that a
// step container has: the target of each mount, and the member's home folder for [stepHome].
//
// shortcut: a path with a character that a shell reads is quoted, which holds where the
// command has it outside quotes, as the harness's commands have. Replace it when one has it
// inside quotes and a cache folder has such a character.
func (r *processSteps) onComputer(spec session.StepSpec) []string {
	var paths []string
	for _, m := range spec.Mounts {
		switch {
		case m.Target == "" || m.Target == stepHome:
		case path.Dir(m.Target) == stepInputs:
			// QORY_STEP_INPUTS has the folder above the types.
			paths = append(paths, stepInputs, shellQuote(filepath.Dir(m.Path)))
		default:
			paths = append(paths, m.Target, shellQuote(m.Path))
		}
	}
	replace := strings.NewReplacer(paths...)
	args := slices.Clone(spec.Command)
	for i, arg := range args {
		if arg == stepHome {
			args[i], _ = lookupIn(r.env, "HOME")
			continue
		}
		args[i] = replace.Replace(arg)
	}
	return args
}

// lookupIn is [os.LookupEnv] in env.
func lookupIn(env []string, name string) (value string, found bool) {
	for _, kv := range env {
		if v, ok := strings.CutPrefix(kv, name+"="); ok {
			value, found = v, true
		}
	}
	return value, found
}

// asInContainer is how a command ended, as Forager reports the end of a step container, see
// [session.StepResult.Signal]: there a command that signal N ends exits with 128+N, and so
// does the shell for the last command that it ran.
func asInContainer(r hostrun.Result) (code, signal int) {
	code = r.ExitCode
	if r.Signal > 0 {
		code = 128 + r.Signal
	}
	if code > 128 && code <= 192 {
		signal = code - 128
	}
	return code, signal
}

// processOutput is the output of a step or an app: masked goes to log, and its first
// [maxInstallLog] bytes to the result, as many as Forager's has.
type processOutput struct {
	masked *secretmask.Writer
	log    io.Writer

	mu    sync.Mutex
	first bytes.Buffer
	cut   bool
	quiet bool
}

// output is the output of the step or the app name.
func (r *processSteps) output(name string) *processOutput {
	fmt.Fprintf(r.log, textStepNamed, name)
	o := &processOutput{log: r.log}
	o.masked = secretmask.Default().Writer(o)
	return o
}

// Write never fails, so a full disk does not stop a command.
func (o *processOutput) Write(p []byte) (int, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if !o.quiet {
		_, _ = o.log.Write(p)
	}
	room := min(maxInstallLog-o.first.Len(), len(p))
	o.first.Write(p[:room])
	o.cut = o.cut || room < len(p)
	return len(p), nil
}

// end is the output for the result, once the command ended.
func (o *processOutput) end() (first []byte, cut bool) {
	_ = o.masked.Flush()
	return o.soFar()
}

// soFar is the output until now for the result. What comes later does not go to the log.
func (o *processOutput) soFar() (first []byte, cut bool) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.quiet = true
	return o.first.Bytes(), o.cut
}

// appHost is where the steps reach the app, and localhosts the addresses of it.
const appHost = "localhost"

var localhosts = []string{"127.0.0.1", "::1"}

// appPoll is the time between two looks at the port of an app that starts.
const appPoll = 100 * time.Millisecond

// textPortTaken is the error of an app that did not start because a program listens on its
// port %d: the steps would reach that program. The agent does not stop it: it can be of another
// session of the member.
const textPortTaken = "Show the user: Stop what runs on port %d, then start the checks again: the app needs this port."

// The stop lines of the steps of a pass whose app did not start on this computer.
const (
	textAppStartExit   = "Fix the app's start command: it exited with %d before port %d opened."
	textAppStartSignal = "Fix the app's start command: signal %s stopped it before port %d opened."
	textAppStartTime   = "Make the app listen on localhost, or give its start more than %s: port %d did not open in time."
)

// processApp is the app of the pass pass: the process group of its start command. open is
// whether its port opened.
type processApp struct {
	pass string
	open bool
	copy *commitcopy.Copy
	out  *processOutput
	stop context.CancelFunc
	// ended is closed when the start command ended, as result and err have it.
	ended  chan struct{}
	result hostrun.Result
	err    error
}

// appNotStarted is a [session.AppError] with line as its text: Forager's tells of a container.
type appNotStarted struct {
	*session.AppError
	line string
}

func (e *appNotStarted) Error() string { return e.line }

func (e *appNotStarted) Unwrap() error { return e.AppError }

// StartApp starts the command of spec in its copy and returns once a connection to its port
// opens on localhost. A port that answers before the start is an error, and nothing starts. It
// pulls no image and uses no limits but Timeout.
func (r *processSteps) StartApp(ctx context.Context, spec session.AppSpec) (*session.AppResult, error) {
	if answers(ctx, spec.Port) {
		return nil, fmt.Errorf(textPortTaken, spec.Port)
	}
	// The caller removes CopyDir when StartApp returns, as a container has a copy of it.
	dir := spec.CopyDir + ".running"
	if err := os.Rename(spec.CopyDir, dir); err != nil {
		return nil, fmt.Errorf(textStepPrepare, err)
	}
	c, err := commitcopy.Of(r.run, dir, r.checkout, r.env)
	if err != nil {
		return nil, errors.Join(fmt.Errorf(textStepPrepare, err), runcopy.RemoveFolder(dir))
	}
	job.Step(ctx, spec.Name)
	out := r.output(spec.Name)
	started := time.Now()
	limit := time.NewTimer(spec.Timeout)
	defer limit.Stop()
	appCtx, stop := context.WithCancel(ctx)
	app := &processApp{pass: path.Base(spec.Name), copy: c, out: out, stop: stop, ended: make(chan struct{})}
	r.app = app
	go func() {
		defer close(app.ended)
		app.result, app.err = hostrun.Run(appCtx, hostrun.Command{Args: spec.Command, Dir: dir, Env: c.Env, Limit: math.MaxInt64, Log: out.masked})
	}()

	failed := &session.AppError{Name: spec.Name, ExitCode: -1}
	line := ""
	look := time.NewTicker(appPoll)
	defer look.Stop()
	for line == "" {
		select {
		case <-app.ended:
			if app.err != nil || ctx.Err() != nil {
				return nil, errors.Join(cmp.Or(app.err, context.Cause(ctx)), r.RemoveApp(ctx))
			}
			failed.ExitCode, failed.Signal = asInContainer(app.result)
			line = fmt.Sprintf(textAppStartExit, failed.ExitCode, spec.Port)
			if failed.Signal > 0 {
				line = fmt.Sprintf(textAppStartSignal, stepSignal(failed.Signal), spec.Port)
			}
		case <-limit.C:
			failed.TimedOut = true
			line = fmt.Sprintf(textAppStartTime, hostrun.LimitText(spec.Timeout), spec.Port)
		case <-look.C:
			if !answers(ctx, spec.Port) {
				continue
			}
			select {
			case <-app.ended:
				// Another program answers.
				continue
			default:
			}
			res := &session.AppResult{Address: net.JoinHostPort(appHost, strconv.Itoa(spec.Port)), Started: started, Ended: time.Now()}
			res.Output, res.OutputCut = out.soFar()
			app.open = true
			return res, nil
		}
	}
	err = r.RemoveApp(ctx)
	failed.Output, failed.OutputCut = out.end()
	if err != nil {
		return nil, err
	}
	return nil, &appNotStarted{failed, line}
}

// answers reports whether a program accepts a connection to port on localhost, over IPv4 or
// IPv6.
func answers(ctx context.Context, port int) bool {
	dialer := net.Dialer{Timeout: time.Second}
	for _, host := range localhosts {
		if c, err := dialer.DialContext(ctx, "tcp", net.JoinHostPort(host, strconv.Itoa(port))); err == nil {
			c.Close()
			return true
		}
	}
	return false
}

// AppEnded is how the start command of the app ended, nil while it runs.
func (r *processSteps) AppEnded(context.Context) (*session.AppEnd, error) {
	select {
	case <-r.app.ended:
		end := &session.AppEnd{}
		end.ExitCode, end.Signal = asInContainer(r.app.result)
		return end, r.app.err
	default:
		return nil, nil
	}
}

// RemoveApp ends the process group of the app, and removes what it made with Docker Compose
// and its copy. Without an app it does nothing. It ends after ctx did, too. An app that ended
// by itself since its port opened goes to r.ended: the port may have been another program's.
// One that a cancel of the call ended did not end by itself.
func (r *processSteps) RemoveApp(ctx context.Context) error {
	app := r.app
	if app == nil {
		return nil
	}
	if end, _ := r.AppEnded(ctx); end != nil && app.open && !app.result.Cancelled {
		output, cut := app.out.end()
		r.ended = append(r.ended, endedApp{pass: app.pass, end: end, output: output, cut: cut})
	}
	r.app = nil
	app.stop()
	<-app.ended
	r.removeCopy(app.copy)
	return runcopy.RemoveFolder(app.copy.Dir)
}
