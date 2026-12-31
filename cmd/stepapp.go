package cmd

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/qoryai/forager/session"
	"github.com/qoryai/forager/wall"

	"github.com/qoryai/qory/internal/checkout"
	"github.com/qoryai/qory/internal/runcopy"
	"github.com/qoryai/qory/internal/stepclone"
)

// envAppAddress is the variable that the command of each step of a pass gets when the pass's
// app started: the app's URL, http://localhost:<port>/. In the step's container qory's relay
// listens there and forwards to the app container, see [appInFolder].
const envAppAddress = "QORY_APP_ADDRESS"

// stepRelay is where the command of a step in a pass whose app started has qory's Linux
// build, read-only, which runs the relay. The wall keeps /qory for itself. stepRelayFile is
// the name of the build's copy in the clones' folder, see [stepsRun.copyRelay]: a step id
// has no dot, so no clone has it.
const (
	stepRelay     = "/opt/qory/qory"
	stepRelayFile = "relay.qory"
)

// appInFolder is [installInFolder] for the command of a step in a pass whose app started: it
// also sets QORY_APP_ADDRESS to $4, and before the command it starts the relay with the
// forward $5, <port>=<host>:<port>, on 127.0.0.1 and, where the container has it, on ::1.
//
// read ends with the relay's first line, once it listens, or when the relay ends, which
// closes the pipe. A relay that ends with no line ends the step with exit status 1, and the
// relay's error is in the step's output. The relay starts in a subshell that ends, so it is
// no child of the step's command.
const appInFolder = `export HOME="$1" ` + envAppAddress + `="$4" && cd -- "./$2" || exit
qory_ready=$(mktemp -d) && mkfifo "$qory_ready/line" || exit 1
qory_inside=127.0.0.0/8
if grep -q '^0\{31\}1 ' /proc/net/if_inet6 2>/dev/null; then qory_inside=$qory_inside,::1/128; fi
(` + wall.RelayInsideEnv + `="$qory_inside" ` + stepRelay + ` run relay "$5" >"$qory_ready/line" &)
read -r qory_line <"$qory_ready/line" || exit 1
rm -r "$qory_ready"
exec /bin/sh -c "$3"`

// appOnLocalhost is [installInFolder] with QORY_APP_ADDRESS set to $4, for the command of a
// step that has the app on localhost.
const appOnLocalhost = `export HOME="$1" ` + envAppAddress + `="$4" && cd -- "./$2" && exec /bin/sh -c "$3"`

// appCommand is the command of a step container that runs command in repo as [inFolder]
// does, with the app at address, <host>:<port>, on the same port of localhost. Without a
// helper the app is on localhost already, and the command starts no relay.
func (s stepsRun) appCommand(repo, command, address string) []string {
	port := strconv.Itoa(s.manifest.Start.Port)
	text := appInFolder
	if s.helper == "" {
		text = appOnLocalhost
	}
	return []string{"/bin/sh", "-c", text, "sh", stepHome, repo, command, "http://localhost:" + port + "/", port + "=" + address}
}

// copyRelay copies the wall's helper to [stepRelayFile] in clonesDir, which each step of a
// pass whose app started binds: Forager refuses a mount from the helper's folder. It does
// nothing without a helper.
func (s stepsRun) copyRelay(clonesDir string) error {
	if s.helper == "" {
		return nil
	}
	file := filepath.Join(clonesDir, stepRelayFile)
	err := copyFile(s.helper, file)
	if err == nil {
		// Run by the container's user, whoever that is.
		err = os.Chmod(file, 0o555)
	}
	if err != nil {
		return fmt.Errorf(textStepDisk+"qory could not copy its Linux build for the steps.\n%w", err)
	}
	return nil
}

// The results of an app's start in start.json.
const (
	appStarted  = "started"
	appFailed   = "failed"
	appTimedOut = "timed_out"
)

// startRecord is start.json of a pass, in <step results>/<pass>/: how the app's start ended,
// and in how many whole seconds, counted from the image resolver's start, or from the app
// container's start with no resolver. Cause is the first line of the stop line that each
// step of the pass got, null when the app started. Exit and Signal are as in [stepRecord],
// of the app's command when it ended before its port opened, and null otherwise. Skipped
// are the names that the image resolver skipped, and Pulled the images that the app
// container pulled, with their digests; [] for none. Ended is how an app that started ended
// before its pass did, absent otherwise. The app's variables are never in it.
type startRecord struct {
	Pass    string        `json:"pass"`
	Result  string        `json:"result"`
	Seconds int           `json:"seconds"`
	Cause   *string       `json:"cause"`
	Exit    *int          `json:"exit"`
	Signal  *int          `json:"signal"`
	Skipped []skippedName `json:"skipped"`
	Pulled  []pulledImage `json:"pulled"`
	Ended   *appEndRecord `json:"ended,omitempty"`
}

// appEndRecord is how the app of a pass ended after it started: Cause is the stop line that
// the steps got, and Exit, Signal and OOMKilled are as in [stepRecord], of the app's command.
type appEndRecord struct {
	Cause     string `json:"cause"`
	Exit      *int   `json:"exit"`
	Signal    *int   `json:"signal"`
	OOMKilled bool   `json:"oom_killed"`
}

// pulledImage is one image that the app container pulled: its name, as images.json has it,
// and the digest that it pulled.
type pulledImage struct {
	Image  string `json:"image"`
	Digest string `json:"digest"`
}

// passApp is the app of a pass: address, its <host>:<port> on the run's network, when it
// started; cause, the stop line of each step left of the pass, which starts with its fix,
// when it did not start or has ended; and start, its start.json.
type passApp struct {
	address, cause string
	start          startRecord
}

// The stop lines of the steps of a pass whose app ended after it started.
const (
	textAppMemory = "Make the app use less memory, or give the run more: it ran out during the checks."
	textAppKilled = "Check how much memory the app uses, or give the run more: signal KILL stopped it during the checks."
	textAppSignal = "Fix the app: signal %s stopped it during the checks."
	textAppExit   = "Fix the app: it exited with %d during the checks."
)

// textAppUnread is the line of an app whose state qory could not read after a run of the
// step %s/%s; the last %s is the error.
const textAppUnread = "qory could not read whether the app still runs, so the checks go on:\n" +
	"  The step is %s/%s.\n  %s"

// readAppEnd reads whether app has ended, after a run of a step of its pass gave rec. When
// it has, app gets the cause and the end, and rec becomes a stopped record with the cause if
// the step's command ran and did not succeed. A memory kill counts before the exit status,
// which can be 0 then. Docker sometimes reports one as a plain SIGKILL, so the cause of a
// SIGKILL names memory too. An app that is still ending counts as running. Once the run's time
// limit has passed, readAppEnd reads nothing: the limit's stop is no fault of the app. A
// state that cannot be read changes nothing, and prints a line.
func (s stepsRun) readAppEnd(ctx context.Context, app *passApp, rec *stepRecord) {
	if app.address == "" || ctx.Err() != nil {
		return
	}
	end, err := s.run.AppEnded(ctx)
	if err != nil && ctx.Err() == nil {
		s.said(fmt.Sprintf(textAppUnread, rec.Pass, stepText(rec.ID), strings.ReplaceAll(err.Error(), "\n", "\n  ")))
	}
	if err != nil || end == nil {
		return
	}
	app.start.Ended = appEndRecordOf(end)
	// A member's app is a process of this computer: qory sets no memory limit for it.
	if _, process := s.run.(*processSteps); !process && end.Signal == int(syscall.SIGKILL) && !end.OOMKilled {
		app.start.Ended.Cause = textAppKilled
	}
	app.cause = app.start.Ended.Cause
	// TimedOut is nil when an install failed: the command, which reaches the app, did not run.
	if rec.State == "ran" && rec.TimedOut != nil && (*rec.TimedOut || rec.OOMKilled || rec.Exit == nil || *rec.Exit != 0) {
		*rec = stoppedRecord(rec.ID, rec.Pass, app.cause)
	}
}

// appEndRecordOf is the record of end, with the stop line of the steps. An app container that
// signal KILL stopped has another line, see [stepsRun.readAppEnd].
func appEndRecordOf(end *session.AppEnd) *appEndRecord {
	exit, signal := exitOrSignal(end.ExitCode, end.Signal)
	cause := fmt.Sprintf(textAppExit, end.ExitCode)
	switch {
	case end.OOMKilled:
		cause = textAppMemory
	case signal != nil:
		cause = fmt.Sprintf(textAppSignal, stepSignal(*signal))
	}
	return &appEndRecord{Cause: cause, Exit: exit, Signal: signal, OOMKilled: end.OOMKilled}
}

// startApp starts the app of s.manifest's start for pass, whose steps are ids, and writes
// start.log and resolve.log to out, the pass's folder of the step results. The caller runs
// the pass's steps with the app's address, writes app.start to start.json, then removes the
// app container.
//
// It makes the app copy at <pass>.app in clonesDir, which [runSteps] resolved: an absolute,
// clean path, as each step's clone has. The copy lies outside each step's clone of the
// pass, the session's Dir, its .qory/artifacts and its writable mounts, see
// [stepclone.Clones.AppCopy]. Then it runs the image resolver on the copy, see
// [stepsRun.resolveAppImages], and starts the app container with [session.Run.StartApp]
// from the copy: the start command with sh -c, the port, the session's SetupEnv, the images
// to pull, and what the resolver left of start.minutes. It removes the copy once StartApp
// returns.
//
// A stop of the copy, a failure of the resolver, or a [*session.AppError] gives the cause,
// and no step of the pass runs; the cause of an AppError is its text, which Forager masked:
// how the start ended, then, when the app's Docker refused a request, what the app asked for.
// Once ctx's deadline, the run's time limit, has passed, the cause is the time stop. An
// error of StartApp that matches [wall.ErrContainerKept], an app container that may still
// run, is the error, also with an AppError, as is any other error of StartApp, of SetupEnv
// or of this machine.
func (s stepsRun) startApp(ctx context.Context, pass string, ids []string, out, clonesDir string) (app passApp, err error) {
	start := s.manifest.Start
	rec := startRecord{Pass: pass, Result: appFailed, Skipped: []skippedName{}, Pulled: []pulledImage{}}
	var begin time.Time
	defer func() {
		if err != nil {
			return
		}
		if !begin.IsZero() {
			rec.Seconds = int(time.Since(begin) / time.Second)
		}
		if app.cause != "" {
			first, _, _ := strings.Cut(app.cause, "\n")
			rec.Cause = &first
		}
		app.start = rec
	}()
	if err := os.MkdirAll(out, 0o700); err != nil {
		return passApp{}, fmt.Errorf(textStepDisk+"qory could not write the step results.\n%w", err)
	}
	if pastDeadline(ctx) {
		return passApp{cause: textStepTimeBefore}, nil
	}
	avoid := []string{s.spec.Dir, filepath.Join(checkout.QoryDir(s.spec.Dir), artifactsDir)}
	for _, m := range s.spec.Mounts {
		if !m.ReadOnly {
			avoid = append(avoid, m.Path)
		}
	}
	if len(s.manifest.Install) > 0 {
		avoid = append(avoid, filepath.Join(clonesDir, pass+passCloneSuffix), filepath.Join(clonesDir, pass+passKeptSuffix))
	}
	for _, id := range ids {
		avoid = append(avoid, filepath.Join(clonesDir, pass+"-"+id))
	}
	clone, err := s.clones.AppCopy(ctx, filepath.Join(clonesDir, pass+".app"), pass == passSecond, avoid)
	var stop *stepclone.Stop
	switch {
	case errors.As(err, &stop):
		return passApp{cause: stop.Line}, nil
	// As for a step's clone, only an error that is ctx's is a time stop.
	case err != nil && pastDeadline(ctx) && (errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Cause(ctx))):
		return passApp{cause: textStepTimeBefore}, nil
	case err != nil:
		return passApp{}, err
	}
	defer func() {
		if rmErr := runcopy.RemoveFolder(clone.Dir); rmErr != nil && err == nil {
			err = fmt.Errorf(textStepCopyRemove, "app start", pass, rmErr)
		}
	}()

	begin = time.Now()
	images, err := s.resolveAppImages(ctx, pass, clone.Dir, s.spec.HarnessHome, clonesDir, out)
	if err != nil {
		return passApp{}, err
	}
	if images.cause != "" {
		if images.timedOut {
			rec.Result = appTimedOut
		}
		return passApp{cause: images.cause}, nil
	}
	rec.Skipped = images.skipped
	env, err := s.run.SetupEnv(s.spec)
	if err != nil {
		return passApp{}, err
	}
	// Whole seconds, as Forager's line shows the limit. A Timeout of 0 is no limit, so a
	// resolver that left less than a second gives the start one second.
	timeout := time.Duration(start.Minutes) * time.Minute
	if start.Resolve != "" {
		timeout = max((timeout - time.Since(begin)).Truncate(time.Second), time.Second)
	}
	res, startErr := s.run.StartApp(ctx, session.AppSpec{
		Name: "app start/" + pass, CopyDir: clone.Dir, Command: []string{"sh", "-c", start.Command},
		Port: start.Port, Timeout: timeout, Env: env, Pull: images.pull, Limits: s.limits,
	})
	var appErr *session.AppError
	switch {
	case startErr == nil:
		if err := writeStepLog(filepath.Join(out, "start.log"), res.Output, res.OutputCut, textStepLogCut); err != nil {
			return passApp{}, err
		}
		rec.Result, rec.Pulled = appStarted, pulledImages(res.Pulled)
		return passApp{address: res.Address}, nil
	// Forager could not remove the failed app container, which may still run.
	case errors.Is(startErr, wall.ErrContainerKept):
		return passApp{}, startErr
	case errors.As(startErr, &appErr):
		if err := writeStepLog(filepath.Join(out, "start.log"), appErr.Output, appErr.OutputCut, textStepLogCut); err != nil {
			return passApp{}, err
		}
		rec.Pulled = pulledImages(appErr.Pulled)
		switch {
		case appErr.TimedOut:
			rec.Result = appTimedOut
		case appErr.Signal > 0:
			rec.Signal = &appErr.Signal
		case appErr.ExitCode >= 0:
			rec.Exit = &appErr.ExitCode
		}
		// startErr's text, not appErr's: Forager's masker replaced the run's secrets in it.
		return passApp{cause: startErr.Error()}, nil
	}
	line, err := timeStop(ctx, nil, startErr, true)
	if err != nil {
		return passApp{}, err
	}
	return passApp{cause: line}, nil
}

// pulledImages is pulled as start.json has it, [] for none.
func pulledImages(pulled []session.PulledImage) []pulledImage {
	out := make([]pulledImage, 0, len(pulled))
	for _, p := range pulled {
		out = append(out, pulledImage{Image: p.Image, Digest: p.Digest})
	}
	return out
}
