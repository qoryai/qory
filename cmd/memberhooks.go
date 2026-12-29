package cmd

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/qoryai/integrations/contracts"

	"github.com/qoryai/qory/internal/checkout"
	"github.com/qoryai/qory/internal/compose"
	"github.com/qoryai/qory/internal/filecall"
	"github.com/qoryai/qory/internal/hookrun"
	"github.com/qoryai/qory/internal/hostrun"
	"github.com/qoryai/qory/internal/job"
	"github.com/qoryai/qory/internal/membersession"
	"github.com/qoryai/qory/internal/reviewround"
	"github.com/qoryai/qory/internal/runcopy"
	"github.com/qoryai/qory/internal/stack"
	"github.com/qoryai/qory/internal/suite"
)

// The hooks of the project between the sessions of a member's run: [sessionHooks] decides, as for
// qory run, and here is what runs them. A program is a process on a copy of the commit, as the
// full suite is, see [hookCopy], so nothing that it writes reaches the checkout. The agent of a
// hook is one that the member's program starts: done says how, and the next done reads its report.

// The texts of the hooks. The agent reads them; [memberHooks.ask] puts the first five together.
const (
	textHookStart    = "Start a new agent for the hook %s, on the model in its text if you can. Never do its work yourself. Tell it:"
	textHookFirst    = "  Read this first and follow it: %s"
	textHookReview   = "  Review the work in %s and write your report to %s."
	textHookNotesTo  = "  Write your notes to %s."
	textHookThenDone = "When it has ended, call done again."
	textHookLeft     = "Remove or commit %s, then call done again."
	textHookNoCopy   = "The hook %s did not start: qory could not copy the commit.\n%w"

	stepHook = "the hook %s"
)

// hooksDir is the folder of the reports of the agent hooks, in the folder of the run in .qory: an
// agent writes only below .qory.
const hooksDir = "hooks"

// memberHooks runs the hooks of h in the session of w.
type memberHooks struct {
	w *memberWork
	h *sessionHooks
	// commit is the commit of the work that the programs run on, and folders the one in each folder
	// of a change request, see [memberWork.hookFolders].
	commit  string
	folders map[string]string
}

// openHooks is [openHooks] for the session of w, whose work is the commit head, "" for a session
// with no branch. The hooks that ended in an earlier call do not run again.
func (w *memberWork) openHooks(ctx context.Context, head string) (*sessionHooks, error) {
	s := &w.state
	commit := head
	switch c := s.Checkout; {
	case w.review != nil:
		commit = w.review.commit
	case commit == "" && c != nil:
		commit = c.Repository.Commit
	}
	notes := &runNotes{under: w.Dir(), list: w.hookNotes()}
	// A stop can have left the folder of a hook's notes.
	left, _ := filepath.Glob(filepath.Join(w.Dir(), hookNotesDir+"-*"))
	for _, dir := range left {
		if err := runcopy.RemoveFolder(dir); err != nil {
			return nil, stateFailed(err)
		}
	}
	ran := &stageStarts{records: s.Hooks.Stage}
	var stage []string
	if s.Session == 1 {
		stage = harnessStage(w.harness.rep, w.code.process)
	}
	h, err := openHooks(ctx, hookSetup{
		run: w, runID: s.ID, walled: true, home: w.home, checkout: w.place.Root, workflow: w.code.workflow, number: s.Session,
		commit: s.Target, stderr: w.log, said: func(line string) { fmt.Fprintf(w.log, "[qory] %s\n", line) },
		agents: &hookAgents{homes: w.harness.hookHomes}, findings: w.findings, judges: w.harness.judges && w.review == nil,
		reviewJoin: w.review != nil, stage: stage, ran: ran, notes: notes, noted: w.noted,
		runner: func(h *sessionHooks) hookRunner { return memberHooks{w, h, cmp.Or(commit, s.Target), w.hookFolders()} },
	})
	if err != nil {
		return nil, err
	}
	s.Hooks.Stage = ran.records
	if h != nil {
		h.reports = maps.Clone(s.Done.Hooks.Reports)
	}
	return h, nil
}

// hooksBefore runs the hooks at the start of the run in its first session.
func (w *memberWork) hooksBefore(ctx context.Context) error {
	// A new program asks for the agent of a hook again, unless that agent wrote its report.
	if e := &w.state.Done.Hooks; e.Asked != nil && !w.reported(*e.Asked) {
		e.Asked = nil
	}
	defer w.calls.dropHookCopy()
	_, err := w.openHooks(ctx, "")
	return err
}

// hookInputs sets what q has of the hooks so far.
func (w *memberWork) hookInputs(q *qoryInputs) {
	q.HookNotes = w.hookNotes()
	if w.state.Session > 1 {
		q.StartHooks = (&stageStarts{records: w.state.Hooks.Stage}).inputs(w.code.workflow)
	}
}

// hookNotes are the notes in the state of the run, nil for none.
func (w *memberWork) hookNotes() (notes []hookNote) {
	for _, n := range w.state.Hooks.Notes {
		notes = append(notes, hookNote{Point: n.Point, Hook: n.Hook, File: n.File, text: n.Text})
	}
	return notes
}

// dropEndNotes drops the notes of the hooks at the end of the session, which run again: each writes
// its notes to the file of before.
func (w *memberWork) dropEndNotes() {
	h, number := &w.state.Hooks, w.state.Session
	h.Notes = slices.DeleteFunc(h.Notes, func(n membersession.HookNote) bool {
		for index := range h.Start {
			if n.File == noteFile(number, index) {
				return false
			}
		}
		return strings.HasPrefix(n.File, path.Join(hookNotesDir, strconv.Itoa(number)+"-"))
	})
}

// reported is whether the agent of the hook with the index index wrote its report.
func (w *memberWork) reported(index int) bool {
	home, ok := (&hookAgents{homes: w.harness.hookHomes}).home(index)
	if !ok {
		return false
	}
	_, err := os.Lstat(filepath.Join(w.reportsFolder(index), home.hook.Agent+".json"))
	return err == nil
}

// hookLeft is the error for changes in the checkout while the agent of a hook is asked for: that
// agent can have left them, and no commit of qory takes them unseen. The folders are as the
// checkout.
func (w *memberWork) hookLeft() error {
	if w.state.Done.Hooks.Asked == nil {
		return nil
	}
	files, _, err := w.place.Uncommitted()
	if err != nil {
		return err
	}
	if len(files) > 0 {
		return &fixError{fmt.Errorf(textHookLeft, fileList(files))}
	}
	for _, f := range w.folders {
		files, _, err := f.place.Uncommitted()
		if err != nil {
			return f.in(err)
		}
		if len(files) > 0 {
			return &fixError{f.in(fmt.Errorf(textHookLeft, fileList(files)))}
		}
	}
	return nil
}

// hookFolders is the commit that the hooks have in each folder of a change request, by its Dir: the
// one to push, in a review the one under review, and before the session its start.
func (w *memberWork) hookFolders() map[string]string {
	commits := map[string]string{}
	for i, f := range w.folders {
		r := f.state.Repository
		commits[r.Dir] = cmp.Or(f.now, r.Commit)
		if w.review != nil {
			commits[r.Dir] = w.review.listed[i].commit
		}
	}
	return commits
}

// hooksOn is whether e is of the commit head and of those of the folders.
func (w *memberWork) hooksOn(e membersession.EndHooks, head string) bool {
	return e.Head == head && maps.Equal(e.Folders, w.hookFolders())
}

// hooksBegan is whether the hooks at the end of the session go on after an earlier call, on the
// commit head and those of the folders: the checks before them passed on these then.
func (w *memberWork) hooksBegan(head string) bool {
	e := w.state.Done.Hooks
	return e.Began && !e.Posted && w.hooksOn(e, head)
}

// hooksAfter runs the hooks at the end of the session on the commit head, writes their records and
// posts their findings and the verdict, as [sessionHooks.after] does. Its error is a [*hookAsk]
// for a hook whose agent the member's program starts. Each hook runs once on a commit: after a
// later one, such as one that a refused push asked for, all of them run again.
func (w *memberWork) hooksAfter(ctx context.Context, head string) (err error) {
	e := &w.state.Done.Hooks
	if !w.hooksOn(*e, head) {
		*e = membersession.EndHooks{}
		w.dropEndNotes()
	}
	if e.Posted {
		return nil
	}
	defer func() {
		// The hooks after the one of an agent run in the copy too.
		if !errors.As(err, new(*hookAsk)) {
			w.calls.dropHookCopy()
		}
	}()
	h, err := w.openHooks(ctx, head)
	if err != nil || h == nil {
		return err
	}
	e.Began, e.Head, e.Folders = true, head, w.hookFolders()
	records := h.runAll(ctx, h.end, true)
	switch {
	case ctx.Err() != nil:
		return ctx.Err()
	case h.later != nil:
		return h.later
	}
	h.records = append(h.records, records...)
	h.write()
	if err := h.post(ctx, maxSubmissionTries, true); err != nil {
		return err
	}
	w.noteFindings()
	e.Posted, e.Asked, e.Before = true, nil, nil
	for _, r := range h.records {
		if r.Verdict == hookrun.Red {
			line := fmt.Sprintf(textHookPointRan, shownHookName(r.Name), strings.TrimSuffix(r.Cause, "."))
			if output := e.Output[r.Index]; output != "" {
				line += "\n  " + strings.ReplaceAll(output, "\n", "\n  ")
			}
			e.Failed = append(e.Failed, line)
		}
	}
	return w.saveDone(membersession.StepHooked)
}

// noted is the [notedFindings] of the hooks: the verdict after them can fail, and the next call
// posts it without the findings that are stored.
func (w *memberWork) noted(found contracts.Findings) (*contracts.Findings, error) {
	e := &w.state.Done.Hooks
	if e.Before != nil {
		return e.Before, nil
	}
	e.Before = &found
	if err := w.folder.Save(w.state); err != nil {
		return nil, stateFailed(err)
	}
	return nil, nil
}

// read reads the program from the files of the target version, which qory wrote into the cache.
func (m memberHooks) read(_ context.Context, path, commit, dest string) error {
	if err := os.Remove(dest); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return hookrun.FileProgram(m.w.files, commit, path, dest)
}

// settle and snapshot do nothing: no program of a hook can write the checkout, and
// [memberHooks.ready] undoes what one changed in the copy.
func (memberHooks) settle(context.Context) error { return nil }

func (memberHooks) snapshot(context.Context) (func(context.Context) error, error) {
	return func(context.Context) error { return nil }, nil
}

// step has no step: the log of the job gets the lines.
func (memberHooks) step(string) (hostStep, error) { return nil, errors.ErrUnsupported }

// run runs the program of p as a process on the copy of the commit, see [memberHooks.ready].
func (m memberHooks) run(ctx context.Context, p hookProgram, limit time.Duration, out io.Writer) hookEnd {
	name := shownHookName(p.hook.Name)
	c, err := m.ready(ctx, p.hook.PointAt == hookrun.PointEnd, out)
	if err != nil {
		return hookEnd{code: -1, err: err, later: fmt.Errorf(textHookNoCopy, name, err)}
	}
	if c.failed != "" {
		return hookEnd{code: -1, refused: c.failed}
	}
	job.Step(ctx, fmt.Sprintf(stepHook, name))
	env := c.Env
	if p.notes != "" {
		env = append(slices.Clone(env), envHookNotes+"="+filepath.Join(p.notes, hookNotesFile))
	}
	var b bytes.Buffer
	kept := hostrun.NewLog(&b)
	res, err := hostrun.Run(ctx, hostrun.Command{
		Args: append([]string{p.program}, p.hook.Run[1:]...), Dir: c.Dir, Env: env, Limit: limit, Log: io.MultiWriter(out, kept),
	})
	err = errors.Join(err, kept.Close())
	if code := notStartedCode(err); code != 0 {
		fmt.Fprintln(out, causeLine(err))
		return hookEnd{code: code}
	}
	if e := &m.w.state.Done.Hooks; p.hook.PointAt == hookrun.PointEnd && (res.Status() != 0 || res.TimedOut) {
		if e.Output == nil {
			e.Output = map[int]string{}
		}
		// As the proof of a red suite.
		e.Output[p.hook.Index] = lastChars(maskText(suite.OutputTail(b.Bytes())), maxProof)
	}
	return hookEnd{code: res.Status(), timedOut: res.TimedOut, err: err, later: err}
}

// notStartedCode is the exit status that a container has for a program that did not start with
// err: 127 when the program that its first line names is missing, 126 when the computer cannot
// run it, and 0 for another error.
func notStartedCode(err error) int {
	var start *fs.PathError
	switch {
	case !errors.As(err, &start) && !errors.As(err, new(*exec.Error)):
		return 0
	case errors.Is(err, fs.ErrNotExist):
		return 127
	case errors.Is(err, syscall.ENOEXEC), errors.Is(err, fs.ErrPermission):
		return 126
	}
	return 0
}

// hookAsk is what the member's program does before the hooks go on. It is no failure.
type hookAsk struct{ text string }

func (e *hookAsk) Error() string { return e.text }

// agent asks for the agent of the hook p with a [*hookAsk], and in the next call reads its report,
// see [sessionHooks.reportRecord].
func (m memberHooks) agent(ctx context.Context, p hookProgram) hookrun.Record {
	h, w, e := m.h, m.w, &m.w.state.Done.Hooks
	home, ok := h.s.agents.home(p.hook.Index)
	if !ok {
		return h.noHome(p.hook)
	}
	folder := w.reportsFolder(p.hook.Index)
	report, notes := filepath.Join(folder, p.hook.Agent+".json"), ""
	if p.hook.Kind == stack.HookEnrich {
		notes = filepath.Join(folder, hookNotesFile)
	}
	if e.Asked == nil || *e.Asked != p.hook.Index {
		h.later = m.ask(ctx, p, home, report, notes)
		return hookrun.Record{}
	}
	_, owned, err := h.s.findings.hookPrevious(ctx, hookrun.Reviewer(p.hook.Index))
	if err != nil {
		h.later = err
		return hookrun.Record{}
	}
	r := h.reportRecord(p.hook, folder, owned)
	r.Report = report
	if notes != "" {
		r.NotesSkipped = h.s.notes.take(p.hook, h.s.number, folder)
	}
	return r
}

// ask writes the inputs of the agent of the hook p into home, and returns the [*hookAsk] for it.
func (m memberHooks) ask(ctx context.Context, p hookProgram, home hookHome, report, notes string) error {
	w := m.w
	// An earlier call can have stopped before its end.
	if err := errors.Join(removeSessionInputs(home.dir, home.dir), os.RemoveAll(filepath.Join(home.dir, hookPreviousFile))); err != nil {
		return stateFailed(err)
	}
	previous, _, err := m.h.previousFile(ctx, home)
	if err != nil {
		return err
	}
	if err := w.code.writeHookInputs(home, w.inputs, report, notes, previous, m.h.s.notes.entries(), nil); err != nil {
		return stateFailed(err)
	}
	if err := w.makeReportsFolder(p.hook.Index); err != nil {
		return stateFailed(err)
	}
	work := w.place.Root
	if w.review != nil {
		work = w.review.copy.Commit()
	}
	index := p.hook.Index
	w.state.Done.Hooks.Asked = &index
	if err := w.folder.Save(w.state); err != nil {
		return stateFailed(err)
	}
	lines := []string{
		fmt.Sprintf(textHookStart, shownHookName(p.hook.Name)),
		fmt.Sprintf(textHookFirst, filepath.Join(home.dir, "agents", p.hook.Agent+".md")),
		"  " + fmt.Sprintf(textInputsAt, filepath.Join(home.dir, inputsFile)),
		fmt.Sprintf(textHookReview, work, report),
	}
	if notes != "" {
		lines = append(lines, fmt.Sprintf(textHookNotesTo, notes))
	}
	return &hookAsk{strings.Join(append(lines, textHookThenDone), "\n")}
}

// reportsName is the name of the folder in [hooksDir] with the report and the notes of the agent
// hook with the index index.
func (w *memberWork) reportsName(index int) string {
	return strconv.Itoa(w.state.Session) + "-" + strconv.Itoa(index)
}

func (w *memberWork) reportsFolder(index int) string {
	return filepath.Join(w.folder.Files(w.state.ID), hooksDir, w.reportsName(index))
}

// makeReportsFolder makes [memberWork.reportsFolder], empty, through no link.
func (w *memberWork) makeReportsFolder(index int) error {
	dir, err := w.openQory()
	if err != nil {
		return err
	}
	defer dir.Close()
	rel, err := filepath.Rel(checkout.QoryDir(w.place.Root), filepath.Dir(w.reportsFolder(index)))
	if err != nil {
		return err
	}
	for _, name := range strings.Split(rel, string(filepath.Separator)) {
		if dir, err = filecall.OpenDir(dir, name, true); err != nil {
			return err
		}
		defer dir.Close()
	}
	name := w.reportsName(index)
	if err := dir.RemoveAll(name); err != nil {
		return err
	}
	return dir.Mkdir(name, 0o755)
}

// ended is the record in the state of the run.
func (m memberHooks) ended(hook compose.Hook) (hookrun.Record, bool) {
	records := m.w.state.Done.Hooks.Records
	if hook.PointAt == hookrun.PointStart {
		records = m.w.state.Hooks.Start
	}
	r, ok := records[hook.Index]
	return r, ok
}

// keep puts r into the state of the run, with the report of an agent and the notes so far.
func (m memberHooks) keep(hook compose.Hook, r hookrun.Record) error {
	s := &m.w.state
	records := &s.Done.Hooks.Records
	if hook.PointAt == hookrun.PointStart {
		records = &s.Hooks.Start
	}
	if *records == nil {
		*records = map[int]hookrun.Record{}
	}
	(*records)[hook.Index] = r
	if report, ok := m.h.reports[hook.Index]; ok {
		if s.Done.Hooks.Reports == nil {
			s.Done.Hooks.Reports = map[int]reviewround.Report{}
		}
		s.Done.Hooks.Reports[hook.Index] = report
	}
	s.Hooks.Notes = nil
	for _, n := range m.h.s.notes.entries() {
		s.Hooks.Notes = append(s.Hooks.Notes, membersession.HookNote{Point: n.Point, Hook: n.Hook, File: n.File, Text: n.text})
	}
	if err := m.w.folder.Save(*s); err != nil {
		return stateFailed(err)
	}
	return memberStop(membersession.StepHooked)
}
