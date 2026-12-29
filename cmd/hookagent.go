package cmd

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/qoryai/forager/event"
	"github.com/qoryai/forager/session"
	"github.com/qoryai/forager/wall"

	"github.com/qoryai/qory/internal/checkout"
	"github.com/qoryai/qory/internal/compose"
	"github.com/qoryai/qory/internal/hookrun"
	"github.com/qoryai/qory/internal/render"
	"github.com/qoryai/qory/internal/reviewround"
	"github.com/qoryai/qory/internal/stack"
)

// hookPrompt is the prompt of an agent hook's session, on every runtime; only agents read
// it.
const hookPrompt = "Review the work in the checkout and write your report as reviewing-changes says."

// The lines of qory run about a red agent hook, with the cause alone, and the causes of its
// record.
const (
	textHookBlocking      = "the hook %s is red: its report has a blocking finding"
	textHookNoReport      = "the hook %s is red: it wrote no report"
	textHookNotForm       = "the hook %s is red: its report is not in the review form\n  %s"
	textHookSessionFailed = "the hook %s is red: its session failed"
	textHookRunEnded      = "the hook %s is red: the run ended during its session"
	causeBlocking         = "its report has a blocking finding"
	causeNoReport         = "it wrote no report"
	causeNotForm          = "its report is not in the review form: %s"
	causeSessionFailed    = "its session failed"
	// causeRunEndedDuring is the cause of a hook whose session the gateway closed the run in,
	// or that paused.
	causeRunEndedDuring = "the run ended during its session"
)

// The point, proof and fix of the finding that qory writes for an agent hook that joined and
// is red with no blocking finding of its report.
const (
	textHookPointRan = "The hook %s failed: %s."
	textHookProofRan = "failing check: hook %s: %s"
	textHookFixRound = "Run another round."
)

// causeNoHookStart is the cause of an agent hook on a runtime with no start of a hook's
// session, see [render.HookStarter]; %s is the runtime's title, see [runtimeTitle].
const causeNoHookStart = "%s runs no agent hook"

// causeNoHookHome is the cause of an agent hook that has no home: the session's compose
// rendered none for it.
const causeNoHookHome = "its agent could not start"

// hookAgents is what the agent hooks of a session need from the run. run.go sets it when
// it opens the session's hooks, and [machineHooks.agent] reads it when a hook joins.
type hookAgents struct {
	// homes are the homes of the session's agent hooks, see [buildHookHomes].
	homes []hookHome
	// next is the number the gateway gives the session that joins next: each hook's join
	// takes it, and adds one.
	next *int
	// route is the run's route to qory, which serves the joining session's number.
	route *qoryRoute
	// checks is the run API check, which refuses every POST of a hook session.
	checks *runPushChecks
	// under is the folder of the run's inputs folder: each hook's reports folder is made
	// there, see [newReviewReports].
	under string
	// gitHooks is the copy of the checkout's .git/hooks, see [takeGitHooks].
	gitHooks *gitHooksCopy
	// inputs writes inputs.json and outputs.json of the hook's session into its home, with
	// the path of its report, of its notes, "" for a hook that is no enrich hook, and of its
	// previous_findings, "" for none, see [codeRun.writeHookInputs].
	inputs func(home hookHome, report, notes, previous string) error
	// spec is the spec of the join of the hook whose home is home, whose reports folder is
	// reports, and whose session gets the number number and the time limit limit, see
	// [hookJoinSpec]. done removes what it made, also after an error.
	spec func(home hookHome, reports string, number int, limit time.Duration) (s session.SessionSpec, done func(), err error)
	// join joins the session, see [joinSession].
	join func(ctx context.Context, spec session.SessionSpec) (*session.Result, error)
}

// home is the home of the agent hook with the index index, false for none.
func (a *hookAgents) home(index int) (hookHome, bool) {
	if a == nil {
		return hookHome{}, false
	}
	i := slices.IndexFunc(a.homes, func(h hookHome) bool { return h.hook.Index == index })
	if i < 0 {
		return hookHome{}, false
	}
	return a.homes[i], true
}

// agent runs the agent hook p as a session of the run, once the setup container is
// removed and the snapshot taken, see [sessionHooks.runAll], and returns its record. It
// restores .git/hooks, makes the hook's reports folder, writes the hook's inputs and joins
// the session read-only, with the run API refusing every POST of it. A hook that cannot
// join is red with [textHookNoRun] and the cause. A joined hook is red when its session
// did not succeed, see [sessionHooks.ended] and [sessionHooks.joinErr], and else as
// [sessionHooks.reportRecord] reads its report. After the join, qory takes an enrich hook's
// notes from [hookNotesFile] in its reports folder, see [runNotes.take].
func (m machineHooks) agent(ctx context.Context, p hookProgram) hookrun.Record {
	h := m.h
	name := shownHookName(p.hook.Name)
	notRun := func(err error) hookrun.Record {
		cause := causeLine(err)
		return h.red(p.hook, -1, cause, fmt.Sprintf(textHookNoRun, name, cause))
	}
	a := h.s.agents
	home, ok := a.home(p.hook.Index)
	if !ok {
		return h.noHome(p.hook)
	}
	// Session n may have left a program in .git/hooks, which git on this machine would run.
	if err := a.gitHooks.restore(h.s.checkout); err != nil {
		return notRun(err)
	}
	number := *a.next
	// The reports folder is made last, once the spec is made: a hook that does not join
	// leaves no folder of the number that the next hook takes.
	reports := reviewReportsDir(a.under, number)
	report := filepath.Join(reports, p.hook.Agent+".json")
	// An enrich hook writes its notes into its reports folder, the one folder it can write.
	notes := ""
	if p.hook.Kind == stack.HookEnrich && h.s.notes != nil {
		notes = filepath.Join(reports, hookNotesFile)
	}
	limit := time.Duration(p.hook.TimeoutSeconds) * time.Second
	if limit <= 0 {
		limit = stack.DefaultHookTimeout
	}
	spec, done, err := a.spec(home, reports, number, limit)
	defer done()
	var owned map[string]bool
	if err == nil {
		var previous string
		if previous, owned, err = h.previousFile(ctx, home); err == nil {
			err = a.inputs(home, report, notes, previous)
		}
	}
	if err != nil {
		return notRun(err)
	}
	if _, _, err := newReviewReports(a.under, number); err != nil {
		return notRun(err)
	}
	artifacts := filepath.Join(checkout.QoryDir(h.s.checkout), artifactsDir)
	if err := checkReviewReports(reports, h.s.checkout, artifacts, home.dir, reportMounts(spec.Mounts), os.Geteuid()); err != nil {
		_ = os.Remove(reports)
		return notRun(err)
	}
	closeRoute := a.route.open(number)
	a.checks.joiningHook(number)
	res, err := a.join(ctx, spec)
	a.checks.joined()
	closeRoute()
	*a.next++
	var r hookrun.Record
	switch {
	case ctx.Err() != nil:
		h.cut = true
		r = h.red(p.hook, -1, causeStopped, fmt.Sprintf(textHookStopped, name))
	case res != nil && (res.RunClosed || res.State == event.StatePaused):
		h.ended = cmp.Or(h.ended, res)
		r = h.qoryRed(p.hook, causeRunEndedDuring, fmt.Sprintf(textHookRunEnded, name))
	case err != nil || res == nil || res.State != event.StateSucceeded:
		if res == nil {
			h.joinErr = cmp.Or(h.joinErr, err)
		}
		r = h.qoryRed(p.hook, causeSessionFailed, fmt.Sprintf(textHookSessionFailed, name))
	default:
		r = h.reportRecord(p.hook, reports, owned)
	}
	r.Session, r.Report = number, report
	if notes != "" {
		r.NotesSkipped = h.s.notes.take(p.hook, h.s.number, reports)
	}
	return r
}

// noHome is the record of the agent hook that the compose rendered no home for.
func (h *sessionHooks) noHome(hook compose.Hook) hookrun.Record {
	r := h.red(hook, -1, causeNoHookHome, fmt.Sprintf(textHookNoRun, shownHookName(hook.Name), causeNoHookHome))
	r.Findings[0].Fix = textHookFixRound
	return r
}

// previousFile writes the hook's previous_findings into home, read-only, see
// [findingsRun.hookPrevious], and returns its path, "" for none, and the ids that the hook's
// report may repeat and close.
func (h *sessionHooks) previousFile(ctx context.Context, home hookHome) (string, map[string]bool, error) {
	data, owned, err := h.s.findings.hookPrevious(ctx, hookrun.Reviewer(home.hook.Index))
	if err != nil || data == nil {
		return "", owned, err
	}
	path := filepath.Join(home.dir, hookPreviousFile)
	if err := os.WriteFile(path, data, 0o444); err != nil {
		return "", nil, err
	}
	return path, owned, nil
}

// hookPreviousFile is the file of an agent hook's previous_findings in its home.
const hookPreviousFile = "previous-findings.json"

// reportRecord is the record of the agent hook whose session succeeded, from its report in
// the folder reports, read as a reviewer's report of the hook's agent and checked against
// owned, the ids of the hook's findings that it may repeat and close: red when the report
// has a blocking finding, is missing, or is not in the review form, which includes a report
// of another reviewer; else green. The record has the report's findings, or the one that
// qory writes for a report it cannot use. A report that qory reads goes into
// [sessionHooks.reports], which the hook's findings follow.
func (h *sessionHooks) reportRecord(hook compose.Hook, reports string, owned map[string]bool) hookrun.Record {
	name := shownHookName(hook.Name)
	report, err := reviewround.Read(reports, hook.Agent+".json", hook.Agent, maskText)
	if err == nil {
		err = report.Check(owned)
	}
	switch {
	case err != nil && err.Error() == reviewround.NoReport(hook.Agent).Error():
		return h.qoryRed(hook, causeNoReport, fmt.Sprintf(textHookNoReport, name))
	case err != nil:
		return h.qoryRed(hook, fmt.Sprintf(causeNotForm, err.Error()), fmt.Sprintf(textHookNotForm, name, err.Error()))
	}
	r := hookrun.Record{
		Name: hook.Name, Index: hook.Index, At: hook.At, Kind: hook.Kind, Required: hook.Required,
		Verdict: hookrun.Green, ExitCode: -1, Reviewer: hookrun.Reviewer(hook.Index), Findings: report.Findings,
	}
	if r.Findings == nil {
		r.Findings = []reviewround.Finding{}
	}
	if h.reports == nil {
		h.reports = map[int]reviewround.Report{}
	}
	h.reports[hook.Index] = report
	if !slices.ContainsFunc(report.Findings, func(f reviewround.Finding) bool { return f.Severity == reviewround.Blocking }) {
		h.lineStep(hook, fmt.Sprintf(textHookPassed, name), event.StateSucceeded)
		return r
	}
	r.Verdict, r.Cause = hookrun.Red, causeBlocking
	h.lineStep(hook, fmt.Sprintf(textHookBlocking, name), event.StateFailed)
	if !hook.Required {
		h.s.said(fmt.Sprintf(textHookOptional, name))
	}
	return r
}

// qoryRed is the record of the agent hook that joined and is red for cause, with line in its
// step and the one finding that qory writes, whose fix is [textHookFixRound].
func (h *sessionHooks) qoryRed(hook compose.Hook, cause, line string) hookrun.Record {
	r := h.red(hook, -1, cause, line)
	// A cause that quotes a sentence ends with its period, which the point adds.
	cause = strings.TrimSuffix(cause, ".")
	r.Findings[0].Point = hookPoint(hook, fmt.Sprintf(textHookPointRan, shownHookName(hook.Name), cause))
	r.Findings[0].Proof = cutRunes(fmt.Sprintf(textHookProofRan, hook.Name, cause), maxProofLength)
	r.Findings[0].Fix = textHookFixRound
	return r
}

// reportMounts are mounts without the writable home of a walled session, see
// [walledHome], for [checkReviewReports]: that check takes the reports folder as the
// only writable mount, and the home is a new folder outside it, bound at the folder of the
// runtime's [render.WalledPreparer.WalledHome].
func reportMounts(mounts []wall.Mount) []wall.Mount {
	var homes []string
	for _, name := range render.Names() {
		if p, ok := walledPreparer(name, true); ok {
			_, folder := p.WalledHome()
			homes = append(homes, folder)
		}
	}
	return slices.DeleteFunc(slices.Clone(mounts), func(m wall.Mount) bool {
		return !m.ReadOnly && slices.Contains(homes, m.Target)
	})
}

// hookSpecParts is what [hookJoinSpec] makes the spec of an agent hook's join from.
type hookSpecParts struct {
	// spec is the run's spec after the join of session n, which the hook follows, and
	// sessionMounts are the mounts of that session alone, which the hook does not get.
	spec          runSpec
	sessionMounts []wall.Mount
	// home is session n's harness home, root the checkout, workflow session n's workflow
	// and runtime its runtime's name.
	home, root, workflow, runtime string
	// launch is the hook's launch, resolved against the hook's home, and args its
	// arguments.
	launch render.Launch
	args   []string
	// onVariables is the spec's OnVariables before session n's agent-env wrap.
	onVariables func(session.Applied)
	// deny are the names of the server's variables and session secrets, see
	// [serverVariableNames].
	deny []string
}

// hookJoinSpec is the spec of the join of the agent hook whose home is home, from p: the
// run's spec with the hook's launch, the hook's home bound read-only in place of session
// n's, and none of session n's own mounts. The checkout and the workspace are read-only:
// on a runtime with a [render.CommandGuard], see [render.ReviewGuard], as [readOnlyJoin] makes
// them, with the guard's tools; on any other, as [readOnlyCheckout] makes them. The session gets
// the model key of session n, no variable of the run, the machine or the server, no session
// secret, no After command, and the time limit limit. The caller adds the writable mount of the
// reports folder.
func hookJoinSpec(p hookSpecParts, home hookHome, limit time.Duration) (runSpec, error) {
	s := p.spec
	s.Mounts = slices.DeleteFunc(slices.Clone(s.Mounts), func(m wall.Mount) bool {
		return m.Path == p.home || slices.Contains(p.sessionMounts, m)
	})
	s.Mounts = append(s.Mounts, wall.Mount{Path: home.dir, ReadOnly: true})
	s.Command, s.Args = p.launch.Command, slices.Clone(p.args)
	s.LaunchFixed, s.LaunchDefaults, s.HarnessHome = p.launch.Fixed, p.launch.Defaults, p.launch.HarnessHome
	s.OnVariables = p.onVariables
	// The model key comes through the gateway's credential, which no variable carries. A
	// deny list of * would also drop the launch's defaults, such as a walled home.
	s.Variables.Run, s.Variables.Machine = nil, nil
	s.Variables.Deny = append(slices.Clone(s.Variables.Deny), p.deny...)
	s.After, s.AfterTimeout, s.AfterResultExit = nil, 0, 0
	s.Timeout = limit
	rt, _ := render.Lookup(p.runtime)
	if guard, _ := render.ReviewGuard(rt); guard.Review != nil {
		return readOnlyJoin(s, p.root, p.workflow, p.runtime)
	}
	if err := readOnlyCheckout(&s, p.root, p.workflow, startedReview); err != nil {
		return runSpec{}, err
	}
	return s, nil
}

// gitHooksCopy is the copy of the checkout's .git/hooks that qory takes before session 1's
// setup, see [takeGitHooks].
type gitHooksCopy struct {
	// dir is the copy, "" for a checkout with no .git/hooks; err is why the copy failed.
	dir string
	err error
}

// gitHooksName is the copy's folder in the folder of the run's hooks.
const gitHooksName = "git-hooks"

// takeGitHooks copies .git/hooks of the checkout at root into the folder of the hooks in
// runDir, the run directory. Before each agent hook's join, [gitHooksCopy.restore] makes
// .git/hooks what the copy has, so no program that an agent left there runs.
func takeGitHooks(root, runDir string) *gitHooksCopy {
	src := filepath.Join(root, ".git", "hooks")
	if _, err := os.Lstat(src); errors.Is(err, fs.ErrNotExist) {
		return &gitHooksCopy{}
	}
	folder := filepath.Join(runDir, hookrun.Folder)
	if err := os.MkdirAll(folder, 0o700); err != nil {
		return &gitHooksCopy{err: err}
	}
	dir := filepath.Join(folder, gitHooksName)
	return &gitHooksCopy{dir: dir, err: os.CopyFS(dir, os.DirFS(src))}
}

// restore makes .git/hooks of the checkout at root what the copy has: it removes the folder,
// and copies the copy there. A nil copy restores nothing.
func (c *gitHooksCopy) restore(root string) error {
	switch {
	case c == nil:
		return nil
	case c.err != nil:
		return c.err
	}
	hooks := filepath.Join(root, ".git", "hooks")
	if err := os.RemoveAll(hooks); err != nil || c.dir == "" {
		return err
	}
	return os.CopyFS(hooks, os.DirFS(c.dir))
}

// serverVariableNames are the names of the variables that the server set for a session,
// from the session's variables as Forager resolved them: a name whose value is the
// server's variable or session secret, or whose server's value of either lost.
func serverVariableNames(applied session.Applied) []string {
	fromServer := func(from string) bool { return from == session.FromApiary || from == session.FromSecret }
	var names []string
	for _, v := range applied {
		if fromServer(v.From) || slices.ContainsFunc(v.Lost, func(l session.Loss) bool { return fromServer(l.From) }) {
			names = append(names, v.Name)
		}
	}
	return names
}
