package cmd

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"

	"github.com/qoryai/forager/accesskey"
	"github.com/qoryai/forager/event"

	"github.com/qoryai/qory/internal/exports"
	"github.com/qoryai/qory/internal/integration"
	"github.com/qoryai/qory/internal/render"
	"github.com/qoryai/qory/internal/secretmask"
	"github.com/qoryai/qory/internal/statusfd"
)

// hostStep is a step of the run's host work as qory run writes it: a [*session.Step],
// whose lines go into the run's record with the step's number.
type hostStep interface {
	Log(b []byte) error
	Exit(state string, exitCode int) error
}

// timedStep is a [hostStep] that can also end at a time before the call; see
// [session.Step.ExitAt].
type timedStep interface {
	hostStep
	ExitAt(state string, exitCode int, at time.Time) error
}

// The names of the steps of qory run's host work, as the run's record and the run page
// show them. Each is one format string.
const (
	textFetchStep         = "fetch %s"
	textFetchStepOne      = "fetch %s and 1 further repository"
	textFetchStepMany     = "fetch %s and %d further repositories"
	textFetchStepUnnamed  = "fetch the run's repositories"
	textFetchStepReadOne  = "fetch 1 read-only repository"
	textFetchStepReads    = "fetch %d read-only repositories"
	textFetchStepAndRead  = "fetch %s and 1 read-only repository"
	textFetchStepAndReads = "fetch %s and %d read-only repositories"
	textFetchStepBranch   = "%s at %s"
	textComposeStep       = "compose the harness"
	textComposeInstall    = "compose the harness and install %s"
	textCopyStep          = "copy work out"
	textReviewCopyStep    = "copy the pushed commit for the reviewers"
)

// fetchStepName is the name of the fetch step of a run whose list is l: the run's
// repository as <system>/<path>, and how many further repositories the run lists; for a
// list of read targets alone, how many. A list that does not pass its check has the name
// without a repository; the fetch then fails on that list's line.
func fetchStepName(l runList) string {
	if l.err != nil || len(l.paths) == 0 {
		return textFetchStepUnnamed
	}
	if !l.target {
		if len(l.paths) == 1 {
			return textFetchStepReadOne
		}
		return fmt.Sprintf(textFetchStepReads, len(l.paths))
	}
	first := integration.Printable(exports.Value(l.system+"/"+l.paths[0], false))
	switch n := len(l.paths) - 1; {
	case n == 0:
		return fmt.Sprintf(textFetchStep, first)
	case n == 1 && l.code:
		return fmt.Sprintf(textFetchStepAndRead, first)
	case l.code:
		return fmt.Sprintf(textFetchStepAndReads, first, n)
	case n == 1:
		return fmt.Sprintf(textFetchStepOne, first)
	default:
		return fmt.Sprintf(textFetchStepMany, first, n)
	}
}

// composeStepName is the name of the compose step before a session of runtime, "" when qory
// run was given none and the compose finds the one the harness is for. It has the runtime's
// title when the step installs the runtime, also when the machine has the program already.
func composeStepName(runtime string) string {
	if installs(runtime) {
		if rt, err := render.Lookup(runtime); err == nil {
			return fmt.Sprintf(textComposeInstall, runtimeTitle(rt))
		}
	}
	return textComposeStep
}

// inStep runs work as one step of run's host work, of kind and named name. work writes
// its lines to the writer it gets, which passes every byte to stderr as it comes and
// writes each whole line into the step's log as well. The step ends succeeded with 0
// when work returns nil; cancelled with -1 when work fails once stopped reports true,
// which is when qory run was stopped or ran out of time; and otherwise failed with the
// status qory run exits with, after the error's line, as [stepFailure] has it, goes into
// the step's log. The error is work's, as a [steppedError], or the step's when work
// succeeded. When work moved the writer to a further step, see [stepLines.switchTo], that
// step is the one that ends here.
func inStep(run openedRun, stderr io.Writer, kind, name string, stopped func() bool, work func(io.Writer) error) error {
	step, err := run.StartStep(kind, name)
	if err != nil {
		return err
	}
	w := &stepLines{stderr: stderr, step: step}
	workErr := work(w)
	exitErr := w.end(workErr, stopped)
	w.mu.Lock()
	logErr := w.err
	w.mu.Unlock()
	switch {
	case workErr != nil:
		return steppedError{workErr}
	case logErr != nil:
		return logErr
	}
	return exitErr
}

// end ends the step that w writes, as [inStep] ends it after work returned workErr, and
// returns the error of its Exit.
func (w *stepLines) end(workErr error, stopped func() bool) error {
	w.flush()
	state, code := event.StateSucceeded, 0
	switch {
	case workErr == nil:
	case stopped():
		state, code = event.StateCancelled, -1
	default:
		state, code = event.StateFailed, ExitCode(workErr)
		if line := stepFailure(workErr); line != nil {
			w.mu.Lock()
			w.log(line)
			w.mu.Unlock()
		}
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.step.Exit(state, code)
}

// switchTo ends the step that w writes as [inStep] ends it after work returned ended, then
// starts a step of run's host work, of kind and named name, which w writes from then on, and
// which inStep ends. Forager keeps one host step open at a time, so a step's work that has
// parts of other kinds moves from one step to the next this way. An error is that of the Exit
// or the start: w then writes the step it wrote before.
func (w *stepLines) switchTo(run openedRun, ended error, stopped func() bool, kind, name string) error {
	if err := w.end(ended, stopped); err != nil {
		return err
	}
	step, err := run.StartStep(kind, name)
	if err != nil {
		return err
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	w.step = step
	return nil
}

// stepFailure is the line of err, the error that ended a step of the host work, as the
// step's log has it: the text qory run prints on stderr after "qory run: " or after its
// cross, with "qory run: " in front, a text that contains a run key or an access key
// replaced as [accesskey.ShownError] replaces it, and without [codeUsed]: the run page
// shows the log to people who start the stage again with no run code. An error qory run
// printed already, whose lines went into the step's log as they were printed, has none.
func stepFailure(err error) []byte {
	var line *runLineError
	if !errors.As(err, &line) && errors.Is(err, ErrReported) {
		return nil
	}
	text := strings.TrimPrefix(accesskey.ShownError(err).Error(), "qory run: ")
	text = strings.NewReplacer(codeUsedStartStage, "", codeUsed, "").Replace(text)
	return []byte("qory run: " + strings.TrimSuffix(text, "\n") + "\n")
}

// steppedError is an error that ended a step that qory or Forager wrote, such as the work of
// [inStep]: that step has its line or its output, so a stop before a join records no further
// step for it, see [stopStep].
type steppedError struct{ error }

// Unwrap returns the work's error.
func (e steppedError) Unwrap() error { return e.error }

// textStopStep is the name of the step that holds the lines of a stop before session %d
// joins, see [stopStep].
const textStopStep = "start session %d"

// stopStep records a stop before session n joins, whose error err did not end a step,
// as one failed host step of kind host, named [textStopStep]: its log has each of lines as
// [stepFailure] has it, and it ends with err's exit status. The run page then shows the
// stop's cause, which the run's close cannot carry. A step that does not start or end
// changes nothing else: the run closes as it would without it.
func stopStep(run openedRun, n int, err error, lines []string) {
	if errors.As(err, new(steppedError)) {
		return
	}
	step, startErr := run.StartStep(event.StepHost, fmt.Sprintf(textStopStep, n))
	if startErr != nil {
		return
	}
	for _, line := range lines {
		if step.Log(secretmask.Default().Line(stepFailure(errors.New(line)))) != nil {
			break
		}
	}
	_ = step.Exit(event.StateFailed, ExitCode(err))
}

// stepLines is the writer of a step's lines: it writes each byte to stderr at once, and
// each whole line into the step's log, one line per Log, so the run's masker masks every
// password whole. qory run's stderr masks what it gets. Each line that starts with
// "qory run: ", one of qory's lines, also goes to the status descriptor, masked, unless
// program is set: the writer then has the output of a program that qory does not trust, such
// as a workflow hook's, and a line of it keeps in the log what its first [maxStepLine] bytes
// show, masked with the [lookahead] bytes after them, as [stepLines.masked] has it, and ends
// with [textLineCut] when it lost bytes. err is the first error of the step's Log.
type stepLines struct {
	stderr  io.Writer
	step    hostStep
	program bool
	// mu guards buf, cut and err, and orders the writes: os/exec copies a program's stdout and
	// stderr to the writer from two goroutines.
	mu  sync.Mutex
	buf []byte
	// cut is whether the line in buf had more bytes than it keeps.
	cut bool
	err error
}

// maxStepLine is the most bytes of a line of a program's output that a step's log keeps.
const maxStepLine = 64 << 10

// textLineCut ends a line of a step's log that had more than [maxStepLine] bytes, or whose
// masked text had: a mask can make a line longer.
const textLineCut = " [qory cut the rest of this line]"

// Write writes p to stderr, and each line p ends into the step's log.
func (w *stepLines) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	n, err := w.stderr.Write(p)
	data := p[:n]
	for len(data) > 0 {
		end, ends := len(data), false
		if i := bytes.IndexByte(data, '\n'); i >= 0 {
			end, ends = i, true
		}
		room := end
		if w.program {
			room = max(0, maxStepLine+lookahead-len(w.buf))
		}
		if end > room {
			w.cut = true
		}
		w.buf = append(w.buf, data[:min(end, room)]...)
		if !ends {
			break
		}
		data = data[end+1:]
		w.line(true)
	}
	return n, err
}

// line writes the line in buf, with a line break when ends, into the step's log, and to the
// status descriptor, and empties buf. The caller holds mu.
func (w *stepLines) line(ends bool) {
	if w.program {
		w.buf = append(w.buf[:0], w.masked()...)
	}
	if w.cut {
		w.buf = append(w.buf, textLineCut...)
	}
	w.status(w.buf)
	if ends {
		w.buf = append(w.buf, '\n')
	}
	w.log(w.buf)
	w.buf, w.cut = w.buf[:0], false
}

// masked is the line of a program's output in buf as a step's log keeps it,
// [secretmask.Set.KeptLine] of buf with [maxStepLine] and [lookahead]; it sets cut when the line
// loses bytes.
func (w *stepLines) masked() []byte {
	out, lost := secretmask.Default().KeptLine(w.buf, w.cut, maxStepLine, lookahead)
	w.cut = w.cut || lost
	return out
}

// lookahead is how many bytes past the cut a line of a program's output keeps: the longest
// form of a value of the mask list, JSON-escaped with 6 bytes for each byte.
const lookahead = 6 * secretmask.MaxValueLength

// Terminal is stderr, so a [ui.UI] on w colours its text as it would on stderr.
func (w *stepLines) Terminal() io.Writer { return w.stderr }

// flush writes a last line without a line break into the step's log.
func (w *stepLines) flush() {
	w.mu.Lock()
	defer w.mu.Unlock()
	if len(w.buf) > 0 || w.cut {
		w.line(false)
	}
}

// status writes line, as [secretmask.Set.Line] of the run's mask list has it, to the status
// descriptor when it is one of qory's lines, which start with "qory run: ", and stderr shows
// it, see [statusfd.Shown]. The output of a program, such as git's, does not.
func (w *stepLines) status(line []byte) {
	if w.program {
		return
	}
	text := string(secretmask.Default().Line(bytes.TrimSuffix(line, []byte("\r"))))
	if strings.HasPrefix(text, "qory run: ") && statusfd.Shown(w.stderr) {
		statusfd.Line(text)
	}
}

// log writes line into the step's log as [secretmask.Set.Line] of the run's mask list has it.
// The caller holds mu.
func (w *stepLines) log(line []byte) {
	if err := w.step.Log(secretmask.Default().Line(line)); err != nil && w.err == nil {
		w.err = err
	}
}
