package cmd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/qoryai/integrations/contracts"

	"github.com/qoryai/qory/internal/hookrun"
	"github.com/qoryai/qory/internal/integration"
	"github.com/qoryai/qory/internal/preparation"
	"github.com/qoryai/qory/internal/report"
	"github.com/qoryai/qory/internal/reviewround"
	"github.com/qoryai/qory/internal/runapi"
	"github.com/qoryai/qory/internal/suite"
)

// findingsRun is what a run needs to read and post the findings of its work item: the
// poster, the run's target, and the base that the run posts for the target.
type findingsRun struct {
	poster *findingsPoster
	run    runCalls
	code   *codeRun
	runID  string
	target contracts.Target
	// base is the commit of [preparation.WorkBranch.Base] of a run that pushes its target or
	// whose merge of the base qory pushes, set by [findingsRun.begin]: "" for any other run,
	// and for a branch with no base. named is the base of each folder of a change request other
	// than the working folder that has one, by the folder's name: each such folder is its own
	// target.
	base  string
	named []contracts.FindingBase
	// occasions is the number of occasions that [findingsRun.occasion] handed out.
	occasions int
	// since is the highest pass of each fix:f<n> step in the newest build ledger of the stage
	// when the latest session that writes started, from any writer: that session posts no
	// reply of a pass at or below it, since the pass ran in an earlier session. It has the
	// key [unknownPasses] when that ledger was one that qory could not read.
	since map[string]int
	// verdictBefore is the id of the newest verdict of the run when the latest session
	// joined, "" for none, see [findingsRun.noteSession]. agent is the verdict that the
	// session recorded, read once by [findingsRun.sessionVerdict] when read is true, and
	// sent the verdict that [findingsRun.followVerdict] sent after the session, "" for none.
	verdictBefore string
	agent         *priorVerdict
	read          bool
	sent          string
}

// newFindingsRun is the findings of a dispatched run that has a target and a run API; nil
// for any other run, which has no findings to read or post. said prints a line of the run,
// see [findingsPoster.said].
func newFindingsRun(run runCalls, code *codeRun, runID string, said func(string)) *findingsRun {
	if code == nil || code.targetRef == nil || !hasRunAPI(run) {
		return nil
	}
	poster := newFindingsPoster(run)
	poster.said = said
	return &findingsRun{poster: poster, run: run, code: code, runID: runID, target: *code.targetRef}
}

// active reports whether the run reads and posts findings: the work item that the run read
// at its start has a stage with a round, as a review join needs it, with or without a
// number of rounds. A run of a work item with no stage has no findings.
func (f *findingsRun) active() bool {
	if f == nil || f.code.snapshot == nil {
		return false
	}
	s := f.code.snapshot.Stage
	return s.ID != nil && s.Round != nil
}

// begin records the base of branch at the forge, the commit where the branch was cut from the
// target's history, when pushes is true: the run pushes its target, or qory pushes a merge commit of
// the base in it. Call it once the branch is checked out.
func (f *findingsRun) begin(branch *preparation.WorkBranch, pushes bool) {
	if f == nil || branch == nil || !pushes {
		return
	}
	if base := branch.PushedBaseIn(0); base != nil {
		f.base = base.Commit
	}
	f.named = nil
	for i, r := range branch.Repositories {
		if base := branch.PushedBaseIn(i); r.Listed && r.Dir != "." && base != nil {
			f.named = append(f.named, contracts.FindingBase{Target: f.target, Name: r.Name, Base: base.Commit})
		}
	}
}

// occasion is a new number for the events of one step of a session, for
// [findingsPoster.post].
func (f *findingsRun) occasion() int {
	f.occasions++
	return f.occasions
}

// bases is the bases to send with the first batch of a post, see [basesToSend], for the
// GET found that was read before the post.
func (f *findingsRun) bases(found contracts.Findings) []contracts.FindingBase {
	out := basesToSend(found.Bases, f.target, "", f.base)
	for _, n := range f.named {
		out = append(out, basesToSend(found.Bases, n.Target, n.Name, n.Base)...)
	}
	return out
}

// ledgerBase is the base that the GET found has for target and name, the name of the folder
// of a change request, "" for the working folder; "" for none.
func ledgerBase(found contracts.Findings, target contracts.Target, name string) string {
	for _, b := range found.Bases {
		if sameTarget(b.Target, target) && b.Name == name {
			return b.Base
		}
	}
	return ""
}

// stageNow is the stage of the work item as the run API shows it now: id is the stage in a
// finding, as the findings contract has it.
type stageNow struct {
	id    string
	round int
	// canReturn is whether changes-requested returns the work item from the run's workflow.
	canReturn bool
	// outputs is the stage's outputs from the work item.
	outputs []runapi.Output
}

// stageOf is the stage of snapshot, false when it has no id or round, a round below 1, or
// a round above its number of rounds when it has one.
func stageOf(snapshot *runapi.Snapshot) (stageNow, bool) {
	s := snapshot.Stage
	if s.ID == nil || s.Round == nil || *s.Round < 1 || (s.Rounds != nil && *s.Round > *s.Rounds) {
		return stageNow{}, false
	}
	return stageNow{id: *s.ID, round: *s.Round, canReturn: snapshot.Run.CanReturn, outputs: snapshot.Outputs}, true
}

// readStage reads the work item again and returns its stage. The error is [reviewStop]'s
// form, "so ... did not" with the what of the step that needs the stage.
func readStage(ctx context.Context, client *runapi.Client, what string) (stageNow, error) {
	snapshot, err := client.WorkItem(ctx)
	if err != nil {
		return stageNow{}, withCause(reviewStop("Reading the stage's round failed, so "+what, shownError(err)), err)
	}
	now, ok := stageOf(snapshot)
	if !ok {
		return stageNow{}, reviewStop(what, "The work item needs stage.id, and stage.round of 1 or more, at most stage.rounds when that is set")
	}
	return now, nil
}

// client is the client of the run's run API. what ends the cause of the stop: "so qory
// ...".
func (f *findingsRun) client(what string) (*runapi.Client, error) {
	return f.clientOr("The run API client was not made, so " + what)
}

// clientOr is [findingsRun.client] whose stop has the cause cause.
func (f *findingsRun) clientOr(cause string) (*runapi.Client, error) {
	httpClient, base, err := f.run.RunAPI()
	var client *runapi.Client
	if err == nil {
		client, err = runapi.New(base, httpClient)
	}
	if err != nil {
		return nil, withCause(reviewStop(cause, shownError(err)), err)
	}
	return client, nil
}

// maxLedger is the most bytes of the build ledger that qory reads.
const maxLedger = 4 << 20

// maxShownLedgerName is the most characters of a ledger's file name that a stop shows
// on line 2, and maxCheckedLedgerName the most that the check of the warning for a
// ledger of another writer shows, each with "..." after a cut. The check is shown cut at
// 200 characters, so its name is cut at 100 and the end of the check stays.
const (
	maxShownLedgerName   = 200
	maxCheckedLedgerName = 100
)

// newestLedger is the newest build-ledger version of the stage, nil for a work item with
// no such version or no artifacts. With a runID it is nil also for a newest version that
// another run or a person wrote; with "" the writer does not matter. effect is what the
// stop means for the run, as the cause line ends: "qory posted no replies".
func newestLedger(ctx context.Context, client *runapi.Client, stage, runID, effect string) (*runapi.Version, error) {
	index, err := client.Artifacts(ctx)
	if featureOff(err) {
		return nil, nil
	}
	if err != nil {
		return nil, withCause(reviewStop("Reading the build ledger failed, so "+effect, shownError(err)), err)
	}
	v := newestOfType(index, "build-ledger", "", stage)
	if v == nil || runID != "" && (v.Writer.Kind != "run" || v.Writer.RunID != runID) {
		return nil, nil
	}
	return v, nil
}

// ledgerUnread is the stop of a build ledger that fails check, the first check of qory
// that it fails, in the words of that check's error.
type ledgerUnread struct {
	stop, check error
}

func (e ledgerUnread) Error() string { return e.stop.Error() }
func (e ledgerUnread) Unwrap() error { return e.stop }

// readLedger is the file of v, a version from [newestLedger]. bad is the [ledgerUnread]
// for a version that is not one file of at most maxLedger bytes under a name that qory can
// write to disk: the harness writes no such version. err is the stop for a download that
// failed.
func readLedger(ctx context.Context, client *runapi.Client, v *runapi.Version, effect string) (data []byte, bad, err error) {
	detail := fmt.Sprintf("A build ledger is one file of at most %d bytes, and the version is %s", maxLedger, v.ID)
	switch {
	case len(v.Files) != 1:
		check := fmt.Errorf("The newest build ledger has %d files, and the harness writes one", len(v.Files))
		return nil, ledgerUnread{reviewStop(check.Error()+", so "+effect, detail), check}, nil
	case !runapi.LocalFilename(v.Files[0].Filename):
		name := v.Files[0].Filename
		check := fmt.Errorf("The newest build ledger has the file name %s, which is not allowed",
			strconv.Quote(integration.PrintableWithin(name, maxCheckedLedgerName)))
		stop := reviewStop("The newest build ledger has a file name that is not allowed, so "+effect,
			fmt.Sprintf("The file name is %s, and the version is %s",
				strconv.Quote(integration.PrintableWithin(name, maxShownLedgerName)), v.ID))
		return nil, ledgerUnread{stop, check}, nil
	case v.Files[0].Size > maxLedger:
		check := fmt.Errorf("The newest build ledger file has %d bytes, more than %d MiB", v.Files[0].Size, maxLedger>>20)
		return nil, ledgerUnread{reviewStop(check.Error()+", so "+effect, detail), check}, nil
	}
	var buf bytes.Buffer
	if err := client.Download(ctx, v.ID, v.Files[0], &buf); err != nil {
		return nil, nil, withCause(reviewStop("Fetching the build ledger failed, so "+effect, shownError(err)), err)
	}
	return buf.Bytes(), nil, nil
}

// buildLedger is the file of the newest build-ledger version of the stage, nil for a work
// item with no such version or no artifacts, as [newestLedger] has it. A version that
// [readLedger] finds unreadable is a stop.
func buildLedger(ctx context.Context, client *runapi.Client, stage, runID, effect string) ([]byte, error) {
	v, err := newestLedger(ctx, client, stage, runID, effect)
	if v == nil || err != nil {
		return nil, err
	}
	data, bad, err := readLedger(ctx, client, v, effect)
	if bad != nil {
		return nil, bad
	}
	return data, err
}

// maxLedgerPass is the highest pass that the harness writes: the build ledger's format
// (build-ledger.schema.json, "pass") has an integer from 1 to 100. A row with no pass
// reads as 0.
const maxLedgerPass = 100

// ledgerPasses is the highest pass of each id fix:f<n> that data, a build-ledger
// document, has a row for, keyed by f<n>: the fix steps that ran before the session that
// reads data. The error is for a document that is not JSON in the form of the ledger, or
// has a row with a pass that the harness does not write: one above [maxLedgerPass] would
// hide every reply, so the document cannot be trusted.
func ledgerPasses(data []byte) (map[string]int, error) {
	var ledger struct {
		Steps []ledgerRow `json:"steps,case:strict"`
	}
	if err := json.Unmarshal(data, &ledger); err != nil {
		return nil, fmt.Errorf("The build ledger is not the JSON that the harness writes: %s", oneLine(err.Error(), 300))
	}
	passes := map[string]int{}
	for i, row := range ledger.Steps {
		if row.Pass < 0 || row.Pass > maxLedgerPass {
			return nil, fmt.Errorf("Row %d of the build ledger has the pass %d, and the harness writes 1 to %d", i+1, row.Pass, maxLedgerPass)
		}
		if m := fixStep.FindStringSubmatch(row.ID); m != nil {
			passes[m[1]] = max(passes[m[1]], row.Pass)
		}
	}
	return passes, nil
}

// clearOpen removes open-findings.json of the session before from in, the run's inputs
// folder, so a session that gets none does not read the file of an earlier one.
func (f *findingsRun) clearOpen(in string) error {
	path := filepath.Join(in, openFindingsFile)
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return reviewStop(fmt.Sprintf("Removing %s failed, so the session did not start", path), shownError(err))
	}
	return nil
}

// unknownPasses is the key of a since for a ledger that qory cannot read: no step id has
// it, and [replyEvents] returns no event for a since that has it.
const unknownPasses = "unknown"

// textLedgerUnread is line 1 of qory run for a session that starts after a build ledger of
// another run or a person that qory cannot read, with the ledger's version number. It goes
// after "qory run: ", since the status output takes only the lines that start with it.
// Line 2 is the first check that the ledger fails.
const textLedgerUnread = "this session posts no replies: build ledger version %d fails qory's checks"

// earlierPasses is the highest pass of each fix:f<n> in v, the newest build ledger of
// the stage when a session that writes starts, as [ledgerPasses] has them. A ledger that
// this run wrote and that qory cannot read, and a failed download, stop the run. For a
// ledger of another run or a person that qory cannot read (see [readLedger] and
// [ledgerPasses]), the since is [unknownPasses], and w gets two lines of qory,
// [textLedgerUnread] and the first check that the ledger fails: the session starts and
// posts no replies, since qory cannot tell which passes ran before it.
func (f *findingsRun) earlierPasses(ctx context.Context, client *runapi.Client, v *runapi.Version, w io.Writer) (map[string]int, error) {
	const effect = "the session did not start"
	data, bad, err := readLedger(ctx, client, v, effect)
	if err != nil {
		return nil, err
	}
	if bad == nil {
		var passes map[string]int
		if passes, err = ledgerPasses(data); err == nil {
			return passes, nil
		}
		bad = ledgerUnread{reviewStop("The newest build ledger does not pass qory's checks, so "+effect, shownError(err)), err}
	}
	if v.Writer.Kind == "run" && v.Writer.RunID == f.runID {
		return nil, bad
	}
	check := bad
	var unread ledgerUnread
	if errors.As(bad, &unread) {
		check = unread.check
	}
	// Line 2 starts with "qory run: " too, so the status descriptor gets it, see
	// [stepLines.status].
	fmt.Fprintf(w, "qory run: "+textLedgerUnread+"\nqory run: %s\n", v.Number, shownError(check))
	return map[string]int{unknownPasses: 0}, nil
}

// writeOpen writes open-findings.json into in, the run's inputs folder, read-only: the
// open and accepted findings of the work item, with the replies to them, as
// [builderFindings] has them. A work item with no such finding gets no file. It also
// reads the passes of the newest build ledger of the stage into f.since, before the session
// runs; w gets the line for a ledger that qory cannot read, see
// [findingsRun.earlierPasses].
func (f *findingsRun) writeOpen(ctx context.Context, in string, w io.Writer) error {
	client, err := f.client("the session did not start")
	if err != nil {
		return err
	}
	stage, err := readStage(ctx, client, "the session did not start")
	if err != nil {
		return err
	}
	earlier, err := newestLedger(ctx, client, stage.id, "", "the session did not start")
	if err != nil {
		return err
	}
	f.since = nil
	if earlier != nil {
		if f.since, err = f.earlierPasses(ctx, client, earlier, w); err != nil {
			return err
		}
	}
	found, err := f.poster.read(ctx, "the session did not start")
	if err != nil {
		return err
	}
	if err := fullWindow(found, "the session did not start"); err != nil {
		return err
	}
	data, err := builderFindings(stage.round, found)
	if err != nil {
		return findingsFileStop(err, openFindingsFile, "the session did not start")
	}
	var file findingsFile
	if err := json.Unmarshal(data, &file); err != nil {
		return err
	}
	if len(file.Findings) == 0 {
		return nil
	}
	path := filepath.Join(in, openFindingsFile)
	if err := os.WriteFile(path, data, 0o444); err != nil {
		return reviewStop(fmt.Sprintf("Writing %s failed, so the session did not start", path), shownError(err))
	}
	return nil
}

// openFindingsFile is the file of the open and accepted findings in the run's inputs folder.
const openFindingsFile = "open-findings.json"

// postReplies posts the replies of the build ledger to the findings of the work item,
// after a write session pushed: a reply for each row of the newest ledger of the stage
// that has one and whose finding is open and has no reply since it was raised or
// repeated. The base of the run goes with the replies, and alone when the work item has no
// ledger or no new reply, see [findingsRun.postBases]. When the passes of an earlier ledger
// keep out the replies of the ledger, w gets a line for them.
func (f *findingsRun) postReplies(ctx context.Context, w io.Writer) error {
	const what = "the stage did not end"
	client, err := f.client("qory posted no replies")
	if err != nil {
		return err
	}
	stage, err := readStage(ctx, client, "qory posted no replies")
	if err != nil {
		return err
	}
	data, err := buildLedger(ctx, client, stage.id, f.runID, "qory posted no replies")
	if err != nil {
		return err
	}
	if data == nil {
		return f.postBases(ctx, what)
	}
	found, err := f.poster.read(ctx, what)
	if err != nil {
		return err
	}
	if err := fullWindow(found, what); err != nil {
		return err
	}
	events, hidden, err := replyEvents(data, f.code.workflow, found, f.since)
	if err != nil {
		return reviewStop("The build ledger has a reply that qory cannot post, so the stage did not end", shownError(err))
	}
	if hidden == 1 {
		fmt.Fprintln(w, "qory run: 1 reply of the build ledger is not posted: an earlier ledger has a higher pass")
	} else if hidden > 1 {
		fmt.Fprintf(w, "qory run: %d replies of the build ledger are not posted: an earlier ledger has a higher pass\n", hidden)
	}
	bases := f.bases(found)
	if len(events) == 0 && len(bases) == 0 {
		return nil
	}
	_, _, err = f.poster.post(ctx, f.occasion(), what, bases, events)
	return err
}

// postSuite posts the check finding suite for the full suite of a session that ended as
// ending: a red suite raises or repeats it, a green one closes it, and a skipped one posts
// the base of the run alone, see [findingsRun.postBases]. The base of the run goes with
// the finding. It returns the post, for [findingsRun.followVerdict]: nil for a run with no
// findings, which posts nothing, a skipped suite, and a post with no event.
func (f *findingsRun) postSuite(ctx context.Context, ending suiteEnding) (*checkPost, error) {
	if !f.active() {
		return nil, nil
	}
	if ending.State == suite.Skipped {
		return nil, f.postBases(ctx, "the session did not end")
	}
	client, err := f.client("qory posted no finding of the suite")
	if err != nil {
		return nil, err
	}
	stage, err := readStage(ctx, client, "qory posted no finding of the suite")
	if err != nil {
		return nil, err
	}
	return f.postSuiteOf(ctx, stage.id, ending)
}

// postSuiteOf is [findingsRun.postSuite] for the stage whose id is stage.
func (f *findingsRun) postSuiteOf(ctx context.Context, stage string, ending suiteEnding) (*checkPost, error) {
	return f.postCheck(ctx, stage, "qory posted no finding of the suite", nil, func(found contracts.Findings) ([]contracts.FindingsPostEvent, error) {
		return where{f.target, stage}.suiteEvents(&refs{}, ending, found)
	})
}

// hookPrevious is what the agent hook whose reviewer is by gets of the findings before its
// session joins: data, previous_findings of the hook's findings of the stage, see
// [previousFindingsOf], nil when it has none; and owned, the ids that its report may repeat
// and close, see [ownedIDs]. qory's own findings of the hook, see [hookrun.RunName], are not
// among them. A run with no findings reads nothing. Every error is [textHookNoFindings], with
// its cause.
func (f *findingsRun) hookPrevious(ctx context.Context, by string) (data []byte, owned map[string]bool, err error) {
	if !f.active() {
		return nil, nil, nil
	}
	defer func() {
		if err != nil {
			data, owned, err = nil, nil, withCause(errors.New(textHookNoFindings), err)
		}
	}()
	client, err := f.client(textHookNoFindings)
	if err != nil {
		return nil, nil, err
	}
	stage, err := readStage(ctx, client, textHookNoFindings)
	if err != nil {
		return nil, nil, err
	}
	found, err := f.poster.read(ctx, textHookNoFindings)
	if err != nil {
		return nil, nil, err
	}
	if err := fullWindow(found, textHookNoFindings); err != nil {
		return nil, nil, err
	}
	if data, err = previousFindingsOf(stage.round, stage.id, sourceHook, []string{by}, found); err != nil {
		return nil, nil, err
	}
	var file findingsFile
	if err := json.Unmarshal(data, &file); err != nil {
		return nil, nil, err
	}
	owned = ownedIDs(found, stage.id, sourceHook, by)
	if len(file.Findings) == 0 {
		return nil, owned, nil
	}
	return data, owned, nil
}

// textHookNoFindings is the cause of an agent hook that did not run because qory could not
// read the findings that it gives the hook's session.
const textHookNoFindings = "qory could not read the stage's findings"

// postHooks posts the findings of the hooks of a session, records, with agents, the report
// of each agent hook by the hook's index, nil for one whose report qory did not read, see
// [where.hookEvents],
// with the base of the run. It returns the post as [findingsRun.postSuite] does: nil for a
// run with no findings and a post with no event. noted is that of [findingsRun.postCheck].
func (f *findingsRun) postHooks(ctx context.Context, records []hookrun.Record, agents map[int]*reviewround.Report, noted notedFindings) (*checkPost, error) {
	if !f.active() {
		return nil, nil
	}
	const what = "qory posted no hook findings"
	client, err := f.client(what)
	if err != nil {
		return nil, err
	}
	stage, err := readStage(ctx, client, what)
	if err != nil {
		return nil, err
	}
	return f.postCheck(ctx, stage.id, what, noted, func(found contracts.Findings) ([]contracts.FindingsPostEvent, error) {
		return where{f.target, stage.id}.hookEvents(&refs{}, records, agents, found)
	})
}

// notedFindings keeps found, the findings before the first post of a check, and returns those that
// it kept in an earlier call, nil for none. It is nil for a check that qory posts once.
type notedFindings func(found contracts.Findings) (*contracts.Findings, error)

// postCheck reads the findings, then posts the events that events makes of them for a
// check of the session in the stage, with the base of the run. what ends the cause of a
// stop of events: "so qory ...". It returns the post, nil for one with no event. When noted has
// the findings of an earlier call, the events are those of that call, and it posts the ones that
// are not stored since.
func (f *findingsRun) postCheck(ctx context.Context, stage, what string, noted notedFindings, events func(contracts.Findings) ([]contracts.FindingsPostEvent, error)) (*checkPost, error) {
	const ended = "the session did not end"
	found, err := f.poster.read(ctx, ended)
	if err != nil {
		return nil, err
	}
	if err := fullWindow(found, ended); err != nil {
		return nil, err
	}
	var earlier *contracts.Findings
	if noted != nil {
		if earlier, err = noted(found); err != nil {
			return nil, err
		}
	}
	before := found
	if earlier != nil {
		before = *earlier
	}
	all, err := events(before)
	posted := all
	if err == nil && earlier != nil {
		posted, err = eventsLeft(all, before, found)
	}
	if err != nil {
		return nil, reviewStop("The findings of the work item do not pass qory's checks, so "+what, shownError(err))
	}
	bases := f.bases(found)
	if len(all) == 0 && len(bases) == 0 {
		return nil, nil
	}
	post := &checkPost{stage: stage, after: found, closed: closesBlocking(stage, all, before)}
	if len(posted) > 0 || len(bases) > 0 {
		if post.answer, post.after, err = f.poster.post(ctx, f.occasion(), ended, bases, posted); err != nil {
			return nil, err
		}
	}
	if len(all) == 0 {
		return nil, nil
	}
	return post, nil
}

// noteSession records the newest verdict of the run before a session joins, which
// [findingsRun.sessionVerdict] compares with the newest one after it. A run with no
// findings reads nothing. A read that fails records none, so the newest verdict of the run
// counts as the session's.
func (f *findingsRun) noteSession(ctx context.Context) {
	if !f.active() {
		return
	}
	f.verdictBefore, f.agent, f.read, f.sent = "", nil, false, ""
	if client, err := f.client("qory read no verdict"); err == nil {
		f.verdictBefore, _ = newestVerdict(ctx, client, f.runID)
	}
}

// sessionVerdict is the verdict that the session recorded, see [findingsRun.noteSession],
// nil for none. It is read once, before qory sends a verdict of its own after the session.
func (f *findingsRun) sessionVerdict(ctx context.Context, client *runapi.Client) (*priorVerdict, error) {
	if f.read {
		return f.agent, nil
	}
	id, err := newestVerdict(ctx, client, f.runID)
	if err != nil {
		return nil, err
	}
	if id != f.verdictBefore {
		if f.agent, err = agentVerdict(ctx, client, f.runID); err != nil {
			return nil, err
		}
	}
	f.read = true
	return f.agent, nil
}

// postBases posts the base of the run with no event, see [findingsRun.bases]. It sends
// nothing and reads nothing for a run with no base, or once a post of the run sent the
// base, see [findingsPoster.postAll]. Otherwise it reads the findings, stops at a full
// window as every post does, see [fullWindow], and sends nothing when they list the same
// base for the target.
func (f *findingsRun) postBases(ctx context.Context, what string) error {
	if f.base == "" && len(f.named) == 0 {
		return nil
	}
	sent, err := f.poster.sentBases(ctx, what)
	if err != nil || sent {
		return err
	}
	found, err := f.poster.read(ctx, what)
	if err != nil {
		return err
	}
	if err := fullWindow(found, what); err != nil {
		return err
	}
	bases := f.bases(found)
	if len(bases) == 0 {
		return nil
	}
	_, _, err = f.poster.post(ctx, f.occasion(), what, bases, nil)
	return err
}

// newestVerdict is the id of the newest verdict that this run wrote, "" for none.
func newestVerdict(ctx context.Context, client *runapi.Client, runID string) (string, error) {
	newest, err := newestVerdictVersion(ctx, client, runID)
	if newest == nil || err != nil {
		return "", err
	}
	return newest.ID, nil
}

// newestVerdictVersion is the newest verdict version that this run wrote, nil for none.
func newestVerdictVersion(ctx context.Context, client *runapi.Client, runID string) (*runapi.Version, error) {
	index, err := client.Artifacts(ctx)
	if featureOff(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var newest *runapi.Version
	for i := range index.Artifacts {
		a := &index.Artifacts[i]
		if a.Type != verdictType || a.Name != defaultName {
			continue
		}
		for j := range a.Versions {
			v := &a.Versions[j]
			if v.Writer.Kind == "run" && v.Writer.RunID == runID && !v.Cancelled && !v.Withdrawn && (newest == nil || v.Number > newest.Number) {
				newest = v
			}
		}
	}
	return newest, nil
}

// noteVerdict records the newest verdict that the run wrote before the review session
// joins, which [findingsRun.finishReview] compares with the newest one after it.
func (p *reviewJoinPlan) noteVerdict(ctx context.Context) error {
	if p.findings == nil {
		return nil
	}
	id, err := newestVerdict(ctx, p.client, p.findings.runID)
	if err != nil {
		return withCause(reviewStop("Reading the run's verdict failed, so the review did not start", shownError(err)), err)
	}
	p.verdictBefore = id
	return nil
}

// reviewed is the head that the session of p reviews, for the check of its verdict, see
// [reviewedHead.hadPassed].
func (p *reviewJoinPlan) reviewed() *reviewedHead {
	return &reviewedHead{head: p.commit, checkout: filepath.Dir(p.source), workflow: p.workflow, client: p.client}
}

// hasReports reports whether the reports folder has a file whose name ends in .json.
func hasReports(dir string) bool {
	entries, err := os.ReadDir(dir)
	return err == nil && slices.ContainsFunc(entries, func(e os.DirEntry) bool { return strings.HasSuffix(e.Name(), ".json") })
}

// codeOpenBlocking is the code of the refusal of the verdict passed while the stage has an
// open blocking finding.
const codeOpenBlocking = "open_blocking_findings"

// roundEvents are the events of the review round of p, from found, the findings of the
// work item: with reports, the report of each expected role, read from the reports folder;
// and the closing of the missing-report finding of a role that is no longer expected. A role
// with no valid report has no event: it is in missing, since Build has nothing to repair,
// and the run ends with [reportFault]. The round of the review join after Verify also has
// the findings from the verification and from the step results, see
// [where.verificationEvents] and [where.stepEvents].
func (f *findingsRun) roundEvents(p *reviewJoinPlan, found contracts.Findings, reports bool) (events []contracts.FindingsPostEvent, missing []roleReport, err error) {
	w := where{f.target, p.stage}
	// A changed-files list that was not read makes every role of the group expected.
	byPath := p.roles
	if p.changedErr == nil {
		byPath = expectedReviewersFor(p.res, p.workflow, p.changed)
	}
	r := &refs{}
	if reports {
		var read []roleReport
		for _, role := range expectedRoles(p.roles, byPath, found, p.stage) {
			report, err := reviewround.Read(p.reports, role+".json", role, maskText)
			rr := readRoleReport(role, report, err, found, p.stage)
			if rr.Report == nil {
				missing = append(missing, rr)
				continue
			}
			read = append(read, rr)
		}
		if events, err = w.reportsEvents(r, read, found); err != nil {
			return nil, nil, reviewStop("The findings of the work item do not pass qory's checks, so the review did not end", shownError(err))
		}
	}
	events = append(events, w.staleReportCloses(p.roles, byPath, found, p.fromLedger, p.changedErr == nil)...)
	if p.verify {
		var causes map[string]string
		if p.steps != nil {
			causes = criterionCauses(p.stepResults, p.steps.manifest)
		}
		events = append(events, w.verificationEvents(r, found, p.verification, p.commit, p.criteria, p.titles, p.notMet, causes)...)
		events = append(events, w.stepEvents(r, found, p.stepResults, p.stepIDs)...)
	}
	return events, missing, nil
}

// recordedVerdict reads what the review session of p recorded, for [findingsRun.finishReview]:
// newest is the id of the newest verdict of the run, "" for none, recorded whether the session
// recorded a verdict that stands, and reports whether the round reads the reports.
func (f *findingsRun) recordedVerdict(ctx context.Context, p *reviewJoinPlan) (newest string, recorded, reports bool, err error) {
	newest, err = newestVerdict(ctx, p.client, f.runID)
	if err != nil {
		return "", false, false, withCause(reviewStop("Reading the run's verdict failed, so the review did not end", shownError(err)), err)
	}
	recorded = newest != p.verdictBefore
	reports = !recorded || hasReports(p.reports)
	if recorded {
		own, err := agentVerdict(ctx, p.client, f.runID)
		if err != nil {
			return "", false, false, withCause(reviewStop("Reading the run's verdict failed, so the review did not end", shownError(err)), err)
		}
		recorded = own == nil || own.verdict != runapi.VerdictPassed
	}
	return newest, recorded, reports, nil
}

// finishReview posts the findings of the review round and sends its verdict, after the
// review session ended and succeeded. It reads the report of each expected role and posts
// the events. If the session recorded a verdict and left no report, the round has no
// events of a report: a lead that starts no reviewer on purpose is no fault, and the other
// findings of the round are raised and closed all the same. If it recorded a verdict other
// than passed, qory sends none. Otherwise the verdict is passed when no open blocking
// finding of the stage is left, and changes-requested when one is: a passed that the
// session recorded came before the findings of its reports. When an expected role left no
// valid report, the round is posted, qory sends no verdict, and the error is a
// [*harnessFault], see [reportFault], with rep, the report of the session's compose. The
// round of the review join after Verify sends no base, since its run pushed nothing.
func (f *findingsRun) finishReview(ctx context.Context, p *reviewJoinPlan, rep report.Report) error {
	if f == nil || p.findings == nil {
		return nil
	}
	newest, recorded, reports, err := f.recordedVerdict(ctx, p)
	if err != nil {
		return err
	}
	if p.kept.sent(newest) {
		return nil
	}
	var missing []roleReport
	answer, after, err := f.poster.round(ctx, f.occasion(), "the review did not end", func(found contracts.Findings) ([]contracts.FindingBase, []contracts.FindingsPostEvent, error) {
		events, none, err := f.roundEvents(p, found, reports)
		missing = none
		if err == nil {
			events, err = p.kept.toPost(found, events, func(earlier contracts.Findings) ([]contracts.FindingsPostEvent, error) {
				events, _, err := f.roundEvents(p, earlier, reports)
				return events, err
			})
		}
		if p.verify {
			return nil, events, err
		}
		return f.bases(found), events, err
	})
	if err != nil {
		return err
	}
	if fault := reportFault(missing, p.workflow, rep); fault != nil || recorded {
		return fault
	}
	verdict, err := roundVerdict(p.stage, answer, after)
	if err != nil {
		return reviewStop("The answer of the findings does not pass qory's checks, so the review did not end", shownError(err))
	}
	if err := p.kept.posted(newest); err != nil {
		return err
	}
	err = postVerdict(ctx, p.client, verdict, nil, nil, maxSubmissionTries)
	if verdict == runapi.VerdictPassed && runapi.HasCode(err, codeOpenBlocking) {
		err = postVerdict(ctx, p.client, runapi.VerdictChangesRequested, nil, nil, maxSubmissionTries)
	}
	if err != nil {
		return withCause(reviewStop("Posting the verdict of the review failed, so the review did not end", shownError(err)), err)
	}
	return nil
}
