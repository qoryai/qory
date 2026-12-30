package cmd

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/qoryai/qory/internal/hostrun"
	"github.com/qoryai/qory/internal/job"
	"github.com/qoryai/qory/internal/membersession"
)

// The long work of a member's run is a job of package job: a tool starts it, and get_result
// has its result, so that no call lasts longer than a program allows.

// The texts of run_checks and get_result. The agent reads them.
const (
	textRunChecksTool = "Start a checks.cjs command that runs the project's programs on this computer: run, preflight, probe, demo run, film, hooks or command. " +
		"get_result has its result."
	textChecksArgs    = "The words after checks.cjs, such as run and lint, without --inputs: qory adds it."
	textGetResultTool = "Get the result of the work that another tool started last. It waits for up to 45 seconds. While the work still runs, call it again."

	textWrongArgs   = "Give args the words after checks.cjs, without --inputs: qory adds it."
	textJobStarted  = "Started. Call get_result."
	textJobRuns     = "Still running: %s, since %s. Call get_result again."
	textOneJob      = "Call get_result until it ends, then try again: other work still runs."
	textOtherJob    = "Try again in a minute: other work still runs."
	textNoJob       = "Start it first: nothing is running, and there is no result."
	textCheckExit   = "Exit status: %d"
	textCheckLimit  = "Stopped at the limit of %d minutes."
	textCheckOutput = "Only the end of the output is here. The log is %s."
)

// jobWait is the most time that get_result waits for the end of a job. The calls of other
// tools wait behind it, and Codex ends a call after 300 seconds. A test shortens it.
var jobWait = 45 * time.Second

// jobChecks is the kind of the jobs of run_checks.
const jobChecks = "checks"

// jobTexts have the text of get_result for the result of a job, by its kind. log is the path
// of the job's log.
var jobTexts = map[string]func(result json.RawMessage, log string) (string, error){
	jobChecks: checkResultText,
	jobTake:   startResultText,
	jobDone:   startResultText,
}

// jobs are the jobs of the run that the agent works on, and home is the run's composed home, ""
// for none.
//
// Codex starts a server for each agent that the main agent starts. Such a server has no run: it
// works on the live run of its checkout, in a job of its own.
func (m *memberServer) jobs() (jobs *job.Engine, home string, err error) {
	if m.calls != nil {
		return m.calls.jobs, m.calls.now.Load().home, nil
	}
	root := m.place.Root
	run, home, err := membersession.LiveRun(root)
	if err != nil {
		return nil, "", stateFailed(err)
	}
	if run == "" {
		return nil, "", errors.New(textRunOver)
	}
	if m.apartRun != run {
		m.closeApart()
		live := func() bool {
			now, _, err := membersession.LiveRun(root)
			return err == nil && now == run
		}
		if m.apart, err = job.OpenApart(run, live); err != nil {
			return nil, "", stateFailed(err)
		}
		m.apartRun = run
	}
	return m.apart, home, nil
}

// closeApart ends the jobs of [memberServer.jobs] for the run of another process.
func (m *memberServer) closeApart() {
	if m.apart != nil {
		m.apart.Close()
		m.apart, m.apartRun = nil, ""
	}
}

// startJob starts f as the job kind of jobs.
func startJob(jobs *job.Engine, kind string, f job.Func) (string, error) {
	if err := jobs.Start(kind, f); err != nil {
		return "", notStarted(err)
	}
	return textJobStarted, nil
}

// notStarted is err, that of the start of a job, as the agent reads it.
func notStarted(err error) error {
	var running *job.RunningError
	switch {
	case errors.As(err, &running) && running.Kind == "":
		return errors.New(textOtherJob)
	case running != nil:
		return errors.New(textOneJob)
	case errors.Is(err, job.ErrOver):
		return errors.New(textRunOver)
	}
	return stateFailed(err)
}

// getResult is the text for the last job that this server started for the run that the agent
// works on.
func (m *memberServer) getResult(ctx context.Context) (string, error) { return m.result(ctx, jobWait) }

// result is [memberServer.getResult] that waits for the end of the job for at most wait.
func (m *memberServer) result(ctx context.Context, wait time.Duration) (string, error) {
	jobs, _, err := m.jobs()
	if err != nil {
		return "", err
	}
	s, started := jobs.Ask(ctx, wait)
	// The run can end during the wait, and its job with it.
	if now, _, err := m.jobs(); err != nil || now != jobs {
		return "", cmp.Or(err, errors.New(textRunOver))
	}
	switch {
	case !started:
		return "", errors.New(textNoJob)
	case s.Running:
		return fmt.Sprintf(textJobRuns, cmp.Or(s.Step, s.Kind), s.Since.Format(time.TimeOnly)), nil
	case s.Error != "":
		return "", errors.New(s.Error)
	}
	return jobTexts[s.Kind](s.Result, jobs.LogPath())
}

// checksScript is the checks script in a composed home.
var checksScript = filepath.Join("skills", "running-a-workflow", "checks.cjs")

// checkLimit is the most time of a check: what a shell call of Claude Code has on a machine,
// limits.shell_call_max_ms of Forager's runtime list. The script stops its commands at limits
// of its own before that.
const checkLimit = time.Hour

// maxCheckOutput is how much of the end of a check's output the agent gets, as many bytes as
// Claude Code shows of a shell call. The last lines say what the check found.
const maxCheckOutput = 30_000

// checkName is the start of args, up to the first option or path, such as "run lint".
func checkName(args []string) string {
	end := slices.IndexFunc(args, func(word string) bool {
		return strings.HasPrefix(word, "-") || strings.ContainsAny(word, "/.")
	})
	if end < 0 {
		end = len(args)
	}
	return strings.Join(args[:end], " ")
}

// checkResult is the result of a job of run_checks: how the script ended, with the end of its
// output. Cut says that the output has more.
type checkResult struct {
	Output   string `json:"output"`
	Cut      bool   `json:"cut,omitempty"`
	ExitCode int    `json:"exit_code"`
	TimedOut bool   `json:"timed_out,omitempty"`
}

// runChecks starts the checks script with args in the folder of the run. The script checks args.
func (m *memberServer) runChecks(args []string) (string, error) {
	if len(args) == 0 || slices.Contains(args, "--inputs") {
		return "", errors.New(textWrongArgs)
	}
	jobs, home, err := m.jobs()
	if err != nil {
		return "", err
	}
	if home == "" {
		return "", errors.New(textNotServed)
	}
	return startJob(jobs, jobChecks, checksJob(home, m.place.Root, m.env, args))
}

// checksJob runs the checks script of the composed home with args in dir. The script and what
// it starts are programs of the member's harness and project: env is [memberServer.env]. They
// read the files in dir that a copy of a commit gets, such as .env.
func checksJob(home, dir string, env, args []string) job.Func {
	return func(ctx context.Context, log io.Writer) (any, error) {
		job.Step(ctx, checkName(args))
		maskMemberFiles(dir, memberPaths(dir))
		var b bytes.Buffer
		output := hostrun.NewLog(&b)
		res, err := hostrun.Run(ctx, hostrun.Command{
			Args: slices.Concat([]string{filepath.Join(home, checksScript)}, args, []string{"--inputs", filepath.Join(home, "inputs.json")}),
			Dir:  dir, Env: env, Limit: checkLimit, Log: io.MultiWriter(log, output),
		})
		if res.Cancelled {
			err = ctx.Err()
		}
		if err = errors.Join(err, output.Close()); err != nil {
			return nil, err
		}
		r := checkResult{Output: b.String(), ExitCode: res.Status(), TimedOut: res.TimedOut}
		if over := len(r.Output) - maxCheckOutput; over > 0 {
			r.Output, r.Cut = r.Output[over:], true
		}
		return r, nil
	}
}

// checkResultText is the output and the exit status of a check.
func checkResultText(result json.RawMessage, log string) (string, error) {
	var r checkResult
	if err := json.Unmarshal(result, &r); err != nil {
		return "", err
	}
	var lines []string
	if r.Cut {
		lines = append(lines, fmt.Sprintf(textCheckOutput, log))
	}
	if r.Output != "" {
		lines = append(lines, strings.TrimSuffix(r.Output, "\n"))
	}
	if r.TimedOut {
		lines = append(lines, fmt.Sprintf(textCheckLimit, int(checkLimit.Minutes())))
	}
	return strings.Join(append(lines, fmt.Sprintf(textCheckExit, r.ExitCode)), "\n"), nil
}
