package cmd

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/qoryai/forager/event"
	"github.com/qoryai/forager/session"
	"github.com/qoryai/forager/session/runtimes"
	"github.com/qoryai/forager/sink"
	"github.com/qoryai/qory/internal/exports"
	"github.com/qoryai/qory/internal/preparation"
	"github.com/qoryai/qory/internal/proxygit"
	"golang.org/x/sys/unix"
)

// The lines of the loop over the sessions of a run whose documents set shared_run. Each
// line that ends a run starts with its fix, as qory run prints it after "qory run: ".
const (
	textLaterStarts = "session %d starts the workflow %s on %s"
	textLaterEnd    = "Qory Apiary starts no session after session %d, so the run ends"
	// textNextKey is the line of a Codex session that paused for its model key, and how,
	// and the session that goes on after it, on the key the gateway picks at its join.
	textNextKey = "session %d stopped: %s, so session %d starts"
	// textWorkflowAccess has the workflow of a session whose access is not the run's, that
	// access, the run's and [codeUsed]: of the answer before the first session, or of a later
	// session that is no review join and no reading session. Only a dispatched run reaches it, so it is the cause
	// alone, and [codeUsed] takes the place of its full stop.
	textWorkflowAccess = "Workflow %s needs %s access; the run has %s%s"
	// textLaterNoCommit is the line of a later session, with its number and [codeUsed], of
	// a run whose harness is the checkout's file and whose fetch took the repository at no
	// commit that the documents set: the session has no commit to read the file at.
	textLaterNoCommit = "Set the workspace's harness in Qory Apiary, then take the work item in again.\n  Session %d needs the commit that session 1 used, and this run has none%s"
	// textLaterNoCopy has the repository whose copy, made at the fetch or before the
	// session, failed, "" or the line of its full name, [textFullName], and [codeUsed], see
	// [laterTarget.noCopy]. textLaterCopyCause, a line of the step in which the copy failed,
	// has the repository and the cause.
	textLaterNoCopy    = "Take the work item in again in Qory Apiary.\n  Later sessions need a copy of %s as this run fetched it.%s\n  qory could not make the copy%s"
	textFullName       = "\n  The full name of %s is %s."
	textLaterCopyCause = "qory run: the copy of %s for later sessions failed: %s"
	// textSessionNumber has the gateway's number of the session, the number qory served on
	// the session's route, and [codeUsed].
	textSessionNumber = "Update qory or Forager.\n  The gateway numbered the session %d, and qory served session %d on its route%s"
	// textLaterHome has the title of the runtime of the session before, that session's
	// number, the folder of its walled home that stayed, the number of the next session,
	// the removal's error, and [codeUsed].
	textLaterHome = "Remove the %s home of session %d by hand, then take the work item in again.\n  qory could not remove %s before session %d: %s%s"
	// textNoStopProof and textContainerKept have what qory did not do, such as "qory pushed
	// nothing", and [codeUsed].
	textNoStopProof   = "Run the stage behind a wall.\n  Without one, a process of the session could still write .git/config, so %s%s"
	textContainerKept = "Take the work item in again in Qory Apiary.\n  A container of the session may still run and write the working folder, so %s%s"
	// textSetupBeforeNext has the number of the next session and the error of the setup
	// container's removal before the next-session request.
	textSetupBeforeNext = "Take the work item in again in Qory Apiary.\n  Session %d could not start: %s."
)

// laterHarnessDir is the folder of the run directory that a later session's harness document
// goes in, with the session's number.
const laterHarnessDir = "harness-%d"

// The folders of the run directory that a later session of a shared run with no harness
// document composes from: the private git source of the target's repository at the
// commit that session 1 composed, and that commit's files, checked out once for every
// later session. No mount of a walled run reaches either folder, and no writable mount
// reaches the run directory. Each read target that the fetch cloned has a private git
// source too, numbered from 1 in the order of the fetch, and its files go into the
// commit's files at the place of its clone.
const (
	laterSourceDir     = "target-source"
	laterTreeDir       = "target-tree"
	laterReadSourceDir = "read-source-%d"
)

// laterTarget is what a later session of a run from a run code whose documents set
// shared_run and contain no harness document composes from. Session 1 composed the
// checkout's qory.yaml or harness.yaml, and its path modules, at the documents'
// target_version, before the switch to the work item's branch; a later session composes
// the same commit's files, never the checkout, which the sessions before could change,
// .git too. The zero value is a run with no such commit.
type laterTarget struct {
	// commit is the documents' target_version, as qory read it from the run code's
	// answer; "" when the fetch did not take the target at it. path is the target's
	// repository.
	commit, path string
	// source is the private git source of the commit, made at the fetch, and err the
	// cause of its failure, nil when it was made.
	source string
	err    error
	// reads are the read targets that the fetch cloned under [preparation.Repositories],
	// whose path modules session 1 could compose too, each with its private git source.
	// failed is the path of the read target whose copy err is the cause of; "" for the
	// target's.
	reads  []laterRead
	failed string
	// tree is the commit's files, checked out by the first later session; "" before.
	tree string
}

// laterRead is a read target of a [laterTarget]: its path, the commit that the fetch
// cloned, and the private git source of that commit.
type laterRead struct {
	path, commit, source string
}

// capture makes l the private git source of the target's repository at the documents'
// target_version, in run's directory, from the working folder dir, through read, the host
// proxy: for a run from the run code r in which later sessions can follow, later, whose
// documents contain no harness document and set a target_version that the fetch took, see
// [preparation.RunAt]. Call
// it in the fetch step, right after the fetch, before any process of the run can write
// the checkout. Each read target that the fetch cloned gets a private git source of the
// commit at its clone's HEAD the same way, each one, since only the compose of session 1,
// which comes after the fetch, shows which ones a module lies in. A read target with no
// commit, an empty repository, has no file, so it gets no copy: a module that session 1
// composed cannot lie in it. A failure is kept for a later session, see
// [laterTarget.ready]: session 1 composes the checkout, and a run may have no later
// session. Its cause goes to w, the fetch step's lines, as [textLaterCopyCause].
func (l *laterTarget) capture(ctx context.Context, r *codeRun, later bool, run openedRun, dir string, read proxygit.Proxy, w io.Writer) {
	if r == nil || !later || r.harness != nil || r.target.Version == "" || run.System() == "" || r.target.System != run.System() {
		return
	}
	l.commit, l.path, l.source = strings.ToLower(r.target.Version), r.target.Path, filepath.Join(run.Dir(), laterSourceDir)
	if l.err = preparation.TargetSource(ctx, dir, os.Environ(), run.System(), r.target, read, l.source); l.err != nil {
		l.logCause(w, "", l.err)
		return
	}
	// The fetch cloned the list that it took from the same documents, see
	// [codeRun.fetchTarget], and stopped on an error of that list, so a run does not reach
	// one here.
	paths, target, err := r.fetchTarget().Repositories(run.System())
	if l.err = err; err != nil {
		l.logCause(w, "", err)
		return
	}
	if target {
		paths = paths[1:]
	}
	for i, path := range paths {
		c := laterRead{path: path, source: filepath.Join(run.Dir(), fmt.Sprintf(laterReadSourceDir, i+1))}
		c.commit, l.err = preparation.ReadSource(ctx, dir, os.Environ(), run.System(), path, read, c.source)
		switch {
		case l.err != nil:
			l.failed = path
			l.logCause(w, path, l.err)
			return
		case c.commit != "":
			l.reads = append(l.reads, c)
		}
	}
}

// ready returns the stop of session n when l has no copy of the commit to compose from.
func (l *laterTarget) ready(n int) error {
	switch {
	case l.commit == "":
		return &runLineError{fmt.Errorf(textLaterNoCommit, n, codeUsed)}
	case l.err != nil:
		return l.noCopy(l.failed)
	}
	return nil
}

// noCopy is the stop of a failed copy of the read target at path, or of l's target when
// path is "". The stop has no cause: [laterTarget.logCause] writes it to the step's lines.
// A path too long for its line is shortened there, with its full name on the line after.
func (l *laterTarget) noCopy(path string) error {
	shown, full := preparation.ShownPath(l.pathOf(path)), ""
	if line := fmt.Sprintf(textLaterNoCopy, shown, "", ""); utf8.RuneCountInString(strings.Split(line, "\n")[1]) > exports.LineMax {
		short := exports.Short(shown)
		shown, full = short, fmt.Sprintf(textFullName, short, shown)
	}
	return &runLineError{fmt.Errorf(textLaterNoCopy, shown, full, codeUsed)}
}

// logCause writes to w the line of [textLaterCopyCause] for the copy of the read target at
// path, or of l's target when path is "", that failed with err: its line that says what
// failed, printable and with no secret.
func (l *laterTarget) logCause(w io.Writer, path string, err error) {
	fmt.Fprintf(w, textLaterCopyCause+"\n", preparation.ShownPath(l.pathOf(path)), shownError(errors.New(causeOf(err))))
}

// pathOf is path, or l's target when path is "".
func (l *laterTarget) pathOf(path string) string {
	if path == "" {
		return l.path
	}
	return path
}

// root is the folder that a later session composes from: l's tree, which the first later
// session checks out from l's source into run's directory, with each read target of l
// checked out from its source at the place of its clone in the checkout. The cause of a
// failed copy goes to w, the compose step's lines, as [textLaterCopyCause].
func (l *laterTarget) root(ctx context.Context, run openedRun, w io.Writer) (string, error) {
	if l.tree != "" {
		return l.tree, nil
	}
	failed := func(path string, err error) (string, error) {
		l.logCause(w, path, err)
		return "", l.noCopy(path)
	}
	// The compose compares the paths of a stack and its modules with every link resolved.
	tree := filepath.Join(realPath(run.Dir()), laterTreeDir)
	if err := preparation.TargetTree(ctx, os.Environ(), l.source, tree, l.commit); err != nil {
		return failed("", err)
	}
	if len(l.reads) > 0 {
		if err := preparation.ReadsFolder(tree); err != nil {
			return failed("", err)
		}
	}
	for _, c := range l.reads {
		if err := preparation.ReadTree(ctx, os.Environ(), c.source, tree, c.path, c.commit); err != nil {
			return failed(c.path, err)
		}
	}
	l.tree = tree
	return tree, nil
}

// causeOf is the line of err that says what failed: the last line with "failed" in it, or
// the last line when none has, with no full stop at its end and its first word in lower
// case.
func causeOf(err error) string {
	lines := strings.Split(strings.TrimSpace(err.Error()), "\n")
	text := lines[len(lines)-1]
	for _, line := range slices.Backward(lines) {
		if strings.Contains(line, "failed") {
			text = line
			break
		}
	}
	text = strings.TrimSuffix(strings.TrimSpace(text), ".")
	// A word with a capital letter after its first, such as LFS, stays as it is.
	if r := []rune(text); len(r) > 1 && unicode.IsUpper(r[0]) && !unicode.IsUpper(r[1]) {
		r[0] = unicode.ToLower(r[0])
		text = string(r)
	}
	return text
}

// agentStopProof is the error of a push between two sessions of a run, of the next-session
// request, or of the steps before a later session, when no proof shows that the session's
// processes stopped, as [preparation.Push] requires: a process left could write
// .git/config or the working folder, and the push, the next compose and every later session
// would read them. skipped is what qory did not do, for the line. walled is whether the run
// has a wall, whose join removes the agent's container; kept is [openedRun.ContainerKept],
// whether a container of the run may still run. A run with no wall has no proof. qory run
// stops a write run from a run code with no wall before its join, so a read run with no wall
// reaches that branch, before its session 2.
func agentStopProof(walled, kept bool, skipped string) error {
	switch {
	case !walled:
		return &runLineError{fmt.Errorf(textNoStopProof, skipped, codeUsed)}
	case kept:
		return &runLineError{fmt.Errorf(textContainerKept, skipped, codeUsed)}
	}
	return nil
}

// previousSession is [qoryInputs.PreviousSession], with the members of a step's
// result.json, [stepRecord]: the session's number and workflow, state "ran", since a later
// session follows only a session that joined, so stop is always null; exit and signal as a
// step has them; timed_out, true when a limit of the session stopped it, and limit, which
// one: "inactivity", "run" for the session's time limit, or null; and ms, how long the
// session ran.
type previousSession struct {
	Number   int     `json:"number"`
	Workflow string  `json:"workflow"`
	State    string  `json:"state"`
	Stop     *string `json:"stop"`
	Exit     *int    `json:"exit"`
	Signal   *int    `json:"signal"`
	TimedOut bool    `json:"timed_out"`
	Limit    *string `json:"limit"`
	MS       int64   `json:"ms"`
}

// The values of [previousSession.Limit].
const (
	limitInactivity = "inactivity"
	limitRun        = "run"
)

// previousSessionOf is the [previousSession] of the session that ended with res and ran
// the workflow. The signal is this machine's number of the signal's name, null for a name
// it does not know.
func previousSessionOf(res *session.Result, workflow string) *previousSession {
	p := &previousSession{Number: res.Session, Workflow: workflow, State: "ran", MS: res.Duration.Milliseconds()}
	switch {
	case res.Signal != "":
		if n := int(unix.SignalNum(res.Signal)); n > 0 {
			p.Signal = &n
		}
	case res.ExitCode >= 0:
		code := res.ExitCode
		p.Exit = &code
	}
	var limit string
	switch {
	case res.Inactive:
		limit = limitInactivity
	case res.TimedOut:
		limit = limitRun
	}
	if limit != "" {
		p.TimedOut, p.Limit = true, &limit
	}
	return p
}

// sessionModelKey is the name of the model key that session n joined with, as the run's
// record at record has it, "" when it has none: in credential_variables of the first
// dev.qory.run.policy_applied after that session's dev.qory.session.started, the entry
// whose variable is a model key variable of rt. Forager writes the key's name there,
// never its value, and a Codex session keeps the one key it joined with.
func sessionModelKey(record string, n int, rt runtimes.Runtime) string {
	f, err := os.Open(filepath.Join(record, sink.SessionFile))
	if err != nil {
		return ""
	}
	defer f.Close()
	variables := modelKeyVariables(rt)
	started := false
	r := bufio.NewReader(f)
	for {
		line, err := r.ReadBytes('\n')
		if bytes.Contains(line, []byte(event.SessionStarted)) || started && bytes.Contains(line, []byte(event.PolicyApplied)) {
			var e struct {
				Type string `json:"type"`
				Data struct {
					Session     int `json:"session"`
					Credentials []struct {
						Credential string `json:"credential"`
						Name       string `json:"name"`
					} `json:"credential_variables"`
				} `json:"data"`
			}
			switch {
			case json.Unmarshal(line, &e) != nil:
			case e.Type == event.SessionStarted:
				started = e.Data.Session == n
			case started && e.Type == event.PolicyApplied:
				for _, c := range e.Data.Credentials {
					if slices.Contains(variables, c.Name) {
						return c.Credential
					}
				}
				return ""
			}
		}
		if err != nil {
			return ""
		}
	}
}
