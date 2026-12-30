package cmd

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/qoryai/forager/accesskey"
	"github.com/qoryai/forager/event"
	"github.com/qoryai/forager/session"
	"github.com/qoryai/integrations/contracts"

	"github.com/qoryai/qory/internal/exports"
	"github.com/qoryai/qory/internal/integration"
	"github.com/qoryai/qory/internal/preparation"
	"github.com/qoryai/qory/internal/provisioner"
	"github.com/qoryai/qory/internal/proxygit"
	"github.com/qoryai/qory/internal/runapi"
	"github.com/qoryai/qory/internal/secretmask"
	"github.com/qoryai/qory/internal/stack"
	"github.com/qoryai/qory/internal/ui"
)

// The words of the push step of a write run. textChangesLeft is the message of the commit
// of what the agent left, with the run's number. textNoOutputType has the fix of the workflow
// model, with the fix of [preparation.WorkBranch.DeleteBranch] when the run pushed a branch.
// The texts that end with [codeUsed] are the cause alone, since each member reads them on the
// run page. textNotStored and textStoreUnknown have [preparation.WorkBranch.PushedBranch] on
// line 2: it has each pushed repository, so it is too long for line 1.
const (
	textChangesLeft     = "Changes left by run %d"
	textNoRunNumber     = "Check the run's gateway. The response to GET /work-item has no run number" + codeUsed
	textPushStep        = "push %s to %s"
	textStoreStep       = "store the outputs"
	textPushNoProxy     = "The run's push proxy, through which qory pushes the run's commits, did not open: %s" + codeUsed
	textPushNoCred      = "This run has no push credential, so qory pushed nothing.\n  The run configuration has no credential with purpose push."
	textPushNoReadProxy = "The run's host proxy did not open, so qory pushed nothing.\n  qory reads the head of the branch through the host proxy.\n  Cause: %s" + codeUsed
	textPushNoRunAPI    = "The run API is not reachable" + codeUsed + "\n  %s"
	textNoOutputType    = "Define %s in the workspace's Artifact types, then run the round again.%s"
	textNotStored       = "The version of the artifact %s was not stored.\n  qory pushed %s.\n  Cause: %s" + codeUsed
	textOutputNotStored = "The output %s was not stored" + codeUsed + "\n  %s"
	textStoreUnknown    = "The version of the artifact %s may or may not be stored.\n  qory pushed %s, and the request that stores the version ended with no response: %s" + codeUsed
	textOutputKept      = "The outbox still has the output %s" + codeUsed + "\n  qory stored the output and could not remove the file: %s"
	textOutputUnknown   = "The output %s may or may not be stored.\n  The store had no response: %s" + codeUsed
	textSetupStays      = "The setup container of this run was not removed, so a process in the container could write the working folder, and qory pushed nothing: %s" + codeUsed
	textPushCut         = "The push step was cut: %s, and the run's commits may not have reached the branch" + codeUsed
	textPushCutPushed   = "qory pushed %s, and the push step was cut: %s. The versions of the outputs may or may not be stored" + codeUsed
	textPushCutFault    = "qory pushed %s, and the push step was cut: %s" + codeUsed
	textCutSecondSignal = "qory run got a second signal"
	textCutTimeLimit    = "the run reached its time limit of %s"
	textCutPushLimit    = "the step reached its limit of %s"
	textCutSignal       = "qory run got %s, and " + textCutPushLimit
	textRunEnded        = "The run ended %s: %s."
	textHoldStep        = "Not pushed: the run did not finish"
	textUnfinishedHeld  = "qory run: The work is not finished, so qory did not push it."
)

// The bounds of the requests that store a version of an output:
// maxSubmissionTries is how many times the push step sends or reads, and maxSubmissionWait the
// longest wait between two tries, whatever the value of Retry-After.
const (
	maxSubmissionTries = 5
	maxSubmissionWait  = time.Minute
)

// submissionWait waits for d, or until ctx ends; a test replaces it.
var submissionWait = func(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-timer.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// The time the push step has after a stop. A signal leaves pushAfterSignal: it fits inside
// the 30 seconds that [child.DefaultGrace] sets for a pool's run after SIGTERM, with the 10 seconds
// of a runtime's default stop and the close. Past a run's time limit no process stops
// qory run, so the step has pushAfterLimit, and the run can pass its limit by that time.
const (
	pushAfterSignal = 15 * time.Second
	pushAfterLimit  = 120 * time.Second
)

// pushTimes is [pushAfterLimit] and [pushAfterSignal]; a test sets shorter ones.
var pushTimes = struct{ limit, signal time.Duration }{pushAfterLimit, pushAfterSignal}

// keepsWork reports whether the run pushes what its agent left, or stores its outputs: a
// run from a run code that may write and push its target, that no workflow or document
// limits to a lower level, with a branch of its work item, or outputs to store when it has
// no branch, and an agent session, however that session ended. A join that returned an error has no [session.Result], so nothing shows that
// an agent ran. A run that Qory Apiary closed during the session takes no version.
// level is [accessOf]: [codeRun.writes] alone is true for a workflow that declares read
// or write-no-push in documents with access write.
func keepsWork(
	fromCode *codeRun, level string, branch *preparation.WorkBranch, outputs *runOutputs, res *session.Result,
	joinErr error,
) bool {
	return (canPush(fromCode, level, branch) || outputs != nil) && joinErr == nil && res != nil && !res.RunClosed
}

// pushContext is the context of the push step: not ended by ctx, which a stop ended
// already. It ends at limit, or afterLimit from now when that is later; with a zero limit
// there is no such end. It ends afterSignal after ctx ends or after this call, whichever is
// later, unless it ends sooner, and at once when again ends. A signal comes before this call when
// it stopped the agent, so the agent's stop adds to afterSignal. Run passes [pushAfterLimit] and [pushAfterSignal].
func pushContext(ctx, again context.Context, limit time.Time, afterLimit, afterSignal time.Duration) (context.Context, func()) {
	push, cancel := context.WithCancel(context.WithoutCancel(ctx))
	wait := time.Duration(math.MaxInt64)
	if !limit.IsZero() {
		wait = max(time.Until(limit), afterLimit)
	}
	started := time.Now()
	timer := time.AfterFunc(wait, cancel)
	stopFirst := context.AfterFunc(ctx, func() { timer.Reset(min(wait-time.Since(started), afterSignal)) })
	stopAgain := context.AfterFunc(again, cancel)
	return push, func() {
		stopFirst()
		stopAgain()
		timer.Stop()
		cancel()
	}
}

// failedEnd is the line that shows how a run that did not succeed ended, in the commit of
// what its agent left and in the note of its version; "" for out succeeded.
func failedEnd(out session.Outcome) string {
	if out.State == event.StateSucceeded {
		return ""
	}
	reason := out.Reason
	if reason == "" {
		reason = fmt.Sprintf("exit %d", out.ExitCode)
	}
	return fmt.Sprintf(textRunEnded, out.State, reason)
}

// canPush reports whether the run has a push step if its session succeeds: the
// documents' access is write, and level, the run's [accessOf] level, is write too, so a
// workflow that declares read or write-no-push gives a run with no push step.
func canPush(fromCode *codeRun, level string, branch *preparation.WorkBranch) bool {
	return fromCode.writes() && level == stack.AccessWrite && branch != nil
}

// returnContext is the context of the return of a local run's work: a stop has ended ctx, so
// it is not ended by ctx. It ends at a second signal, again, and [returnAfterSignal] after ctx
// ends, so a first signal leaves the return that time, and the git session and each check have
// their limits within it. started is what prints the line of the wait, when the first signal
// comes; it does not print for a return that ended first.
func returnContext(ctx, again context.Context, started func(time.Duration)) (context.Context, func()) {
	back, stop := pushContext(ctx, again, time.Time{}, returnAfterSignal, returnAfterSignal)
	printed := make(chan struct{})
	stopLine := context.AfterFunc(ctx, func() {
		defer close(printed)
		started(returnAfterSignal)
	})
	return back, func() {
		// A line that started is written before the run's last lines.
		if !stopLine() {
			<-printed
		}
		stop()
	}
}

// returnAfterSignal is how long the return of a local run's work has after a first signal: the
// removal of the setup container, the git session, and the checks of its bundles. A test sets a
// shorter one.
var returnAfterSignal = 30 * time.Minute

// sessionPush is what the push step after a session of a write run needs, the same for
// each session of the run: see [sessionPush.after].
type sessionPush struct {
	// ctx is qory run's context, which a first signal ends, and again the context a second
	// signal ends. limit is when the run's time limit ends, the zero time for none.
	ctx, again context.Context
	limit      time.Time
	// stopNow reads what stopped the run, for [pushEnding.settle].
	stopNow func() stopRead
	run     openedRun
	stderr  io.Writer
	branch  *preparation.WorkBranch
	// dir is the working folder, runID the run's id and runNumber its number in the work
	// item.
	dir, runID string
	runNumber  int
	// agentStopped is whether the stop of the session's agent is proven, see
	// [preparation.Push]: true for a walled run.
	agentStopped bool
	checks       *runPushChecks
	// shared is whether the run's documents set shared_run, so a later session may follow
	// the push: the push then needs [agentStopProof]. So does the push of a run with a listed
	// change request, see [hasListed].
	shared bool
	// outputs is what the step stores the session's outputs from, nil for none.
	outputs *runOutputs
	// fault is the fault file that the session left in its outbox, as [readFault] read it
	// when the session ended, or the error of a full suite that could not run; nil for none.
	fault error
	// merge is the merge of the base after the session's commit and checks, see
	// [baseMerge.inPush]; nil for a run that merges no base.
	merge *baseMerge
	// tests, of a walled run, runs the full suite and the hooks of the session on the commits that the push
	// pushes, between the merge and the push, with no step of the run open. It returns the
	// session's outcome after them, the error of a full suite that could not run, and whether
	// the push follows. nil for a session with neither.
	tests func() (out session.Outcome, fault error, push bool)
	// tested reports, after tests, whether the full suite ran on the commit of the folder dir,
	// see [preparation.PreparedPush.Push]; nil for a session with no suite.
	tested func(dir string) bool
	// unfinishedHeld is the documents' unfinished_held: after a session that did not succeed, or
	// with an error known before the push, nothing is pushed, see [sessionPush.holdBack]. held
	// is whether the last [sessionPush.after] did so.
	unfinishedHeld, held bool
	// ended is the line that says the report of pushed commits found the run over, Qory
	// Apiary's run_ended or the gateway's 410, see [runEndedLine]: no later push and no later
	// session of the run goes on. It is "" while the run goes on. A loop over the run's
	// sessions reads it after each [sessionPush.after].
	ended string
}

// after is the push step after a session that ended with out, once [openedRun.RemoveSetup]
// removed the setup container, under [pushContext], so the step has the run's time limit, and at
// least [pushTimes] after the
// limit or a signal. The step commits what the agent left, pushes the commits that the
// session made past the branch's tip, and stores a version of each output in the outbox;
// with no new commit, it pushes nothing and still stores the outputs. With tests, the commit and
// the merge of the base are steps before them, and the push one after them, see
// [sessionPush.prepare]. A later call of the same run pushes from the tip that the
// earlier call left, see [preparation.Push]. after sets ending's state of the step, and
// returns the outcome the run closes with: out, the outcome after the tests, or
// [pushEnding.outcome] of the step's error, with that error. With p.unfinishedHeld, the commit is
// a step before the push also with no tests, and unfinished work is not pushed: the work of a
// session that did not succeed or that left a fault, commits that the check refuses or whose
// merge failed, and commits whose tests ended the session so.
//
// A process in the setup container can write the working folder, so the check of the step is
// valid only once the container is gone. After a failed removal [openedRun.PushProxy] fails and
// [openedRun.StartStep] still works, so this check alone stops the push, and the run has no step.
func (p *sessionPush) after(ending *pushEnding, out session.Outcome) (session.Outcome, error) {
	if p.ended != "" {
		return out, nil
	}
	if p.shared || hasListed(p.branch) {
		if err := agentStopProof(p.agentStopped, p.run.ContainerKept(), "qory pushed nothing"); err != nil {
			ending.noStep = true
			ending.settle(p.stopNow())
			return ending.outcome(err), err
		}
	}
	ctx, cancel := pushContext(p.ctx, p.again, p.limit, pushTimes.limit, pushTimes.signal)
	defer func() { cancel() }()
	holds := p.unfinishedHeld && p.branch != nil
	unfinished := func() bool { return holds && p.end(out) != "" }
	err := p.run.RemoveSetup(ctx)
	switch {
	case err != nil:
		ending.noStep, err = true, fmt.Errorf(textSetupStays, shownError(err))
	case p.tests == nil && !holds:
		err = p.work(ctx, out, nil)
	default:
		var w *preparation.PreparedPush
		if !unfinished() {
			if w, err = p.prepare(ctx, out); err != nil {
				break
			}
		}
		if p.tests != nil {
			// The time that a signal before the tests leaves the step goes on over the push.
			stopped := p.ctx.Err() != nil
			var push bool
			out, p.fault, push = p.tests()
			ending.session = out
			if !push {
				return out, nil
			}
			// Forager returns no error for a container of the tests that it could not remove.
			if err := agentStopProof(true, p.run.ContainerKept(), "qory pushed nothing"); err != nil {
				if p.fault != nil {
					err = &runLineError{withPush(p.fault, err)}
				}
				ending.noStep = true
				ending.settle(p.stopNow())
				return ending.outcome(err), err
			}
			if !stopped {
				cancel()
				ctx, cancel = pushContext(p.ctx, p.again, p.limit, pushTimes.limit, pushTimes.signal)
			}
		}
		if unfinished() || holds && p.merge != nil && p.merge.err != nil {
			err = p.holdBack(ctx)
			break
		}
		err = p.work(ctx, out, w)
	}
	ending.settle(p.stopNow())
	ending.cut = ctx.Err() != nil
	if p.ended != "" {
		// A push error alongside it stays the step's. Without one, the run closes with
		// the end that the gateway recorded: out, as for a run that Qory Apiary closed
		// during its session. No new exit status is added.
		fmt.Fprintln(p.stderr, p.ended)
		fmt.Fprintln(p.stderr, textLastPushUnrecorded)
	}
	if err != nil {
		return ending.outcome(err), err
	}
	return out, nil
}

// pushAfterSession is [sessionPush.after], which qory run calls after each session.
// A test replaces it to stand in for further sessions of the run around the step.
var pushAfterSession = func(p *sessionPush, ending *pushEnding, out session.Outcome) (session.Outcome, error) {
	return p.after(ending, out)
}

// end is the line of the commit's message for a session that ended with out, "" for one that
// succeeded: such a session alone stores its outputs. After a session that succeeded in a run
// that ends with p.fault, it is the line of that end.
func (p *sessionPush) end(out session.Outcome) string {
	end := failedEnd(out)
	if p.fault != nil && end == "" {
		end = failedEnd(faultOutcome(out))
	}
	return end
}

// client is the client of the run API that the step stores the outputs with.
func (p *sessionPush) client() (*runapi.Client, error) {
	httpClient, base, err := p.run.RunAPI()
	if err != nil {
		return nil, &runLineError{fmt.Errorf(textPushNoRunAPI, shownError(err))}
	}
	client, err := runapi.New(base, httpClient)
	if err != nil {
		return nil, &runLineError{fmt.Errorf(textPushNoRunAPI, shownError(err))}
	}
	return client, nil
}

// check is the check of [preparation.Push] on the commits after a session with the line end, see
// [sessionPush.end]. Every push passes the scope check first. A session that did not succeed
// stores nothing, so its push checks no output.
func (p *sessionPush) check(ctx context.Context, end string) func([]preparation.Repository) error {
	return func(version []preparation.Repository) error {
		if err := p.checks.scopeCheck(ctx, p.branch, p.dir); err != nil || end != "" {
			return err
		}
		return outputsBeforePush(p.outputs, p.branch.Ref, version)
	}
}

// abortIn aborts the merge with conflicts that is still in progress in the commit step that
// failed with err, whose lines w writes: that step keeps its own failure.
func (p *sessionPush) abortIn(ctx context.Context, w io.Writer, err error) {
	if err != nil && p.merge != nil && p.branch != nil && !p.merge.committed && ctx.Err() == nil {
		p.merge.abortInStep(ctx, w)
	}
}

// prepare is the part of the step before the tests: a step of kind [commitStepKind], which
// commits what the agent left and checks the commits, then a merge step for each folder with a
// base, see [baseMerge.inPush]. A merge that fails ends its step failed and is p.merge.err: the
// session's commits are tested and pushed all the same, see [sessionPush.work]. When the check
// refuses a commit, no test runs: the commits before it are pushed in the commit step, whose
// failure is the refusal. With p.unfinishedHeld, they are not pushed.
func (p *sessionPush) prepare(ctx context.Context, out session.Outcome) (prepared *preparation.PreparedPush, err error) {
	cut := func() bool { return ctx.Err() != nil }
	if p.merge != nil {
		p.merge.start()
	}
	end := p.end(out)
	err = inStep(p.run, p.stderr, commitStepKind, commitStepName(p.branch), cut, func(w io.Writer) (err error) {
		defer func() { p.abortIn(ctx, w, err) }()
		if _, err := p.client(); err != nil {
			return err
		}
		proxies, err := openPushProxies(p.run, w)
		if err != nil {
			return err
		}
		defer proxies.close()
		if lines, ok := w.(*stepLines); ok && p.merge != nil {
			p.branch.Merge = p.merge.inPush(lines, cut, "")
			defer func() { p.branch.Merge = nil }()
		}
		prepared, err = preparation.PreparePush(ctx, p.dir, os.Environ(), p.branch, commitMessage(p.runNumber, end), proxies.read.proxy, p.agentStopped, p.check(ctx, end), w)
		switch {
		case err != nil:
			return &runLineError{err}
		case prepared.Refusal() != nil && p.unfinishedHeld:
			p.held = true
			fmt.Fprintln(w, textUnfinishedHeld)
			return &runLineError{prepared.Refusal()}
		case prepared.Refusal() != nil:
			p.ended, err = pushThen(ctx, p.run, p.branch, nil, proxies, func() error {
				_, err := prepared.Push(ctx, proxies.read.proxy, proxies.push.proxy, nil, w)
				return err
			}, func() error { return nil })
			return err
		case p.merge != nil && p.merge.err != nil:
			return &runLineError{p.merge.err}
		}
		return nil
	})
	if err != nil && p.merge != nil && p.merge.err != nil {
		return prepared, nil
	}
	return prepared, err
}

// holdBack is the push step of unfinished work with p.unfinishedHeld: it pushes nothing, and says
// so. The step ends with p.fault, and the run with the error of a merge that failed, as after
// [sessionPush.work].
func (p *sessionPush) holdBack(ctx context.Context) error {
	p.held = true
	err := inStep(p.run, p.stderr, event.StepPush, textHoldStep, func() bool { return ctx.Err() != nil }, func(w io.Writer) error {
		fmt.Fprintln(w, textUnfinishedHeld)
		if p.fault != nil {
			return &runLineError{p.fault}
		}
		return nil
	})
	if err == nil && p.merge != nil && p.merge.err != nil {
		err = &runLineError{p.merge.err}
	}
	return err
}

// work is the run's step of kind push: it pushes what the agent left, through the
// run's push proxy, which it starts at the push, after [openedRun.RemoveSetup], and closes
// when the push returns, and stores a version of each output of the stage that the session
// wrote to the outbox, see [runOutputs]. A run with no branch, a run with no repository,
// pushes nothing and needs no proxy: it stores its outputs alone. The step ends as [inStep]
// ends it, cancelled when ctx ended. out is how the session ended, which the commit's
// message gets for a session that did not succeed, see [sessionPush.end]. p.checks checks each
// version before it is
// stored, see [checkOutputVersion]. After the push, the step reports what the push moved,
// see [recordPushed], before it stores the versions, and that also when a later
// repository's push failed: the repositories that landed are reported, and the push's
// error stays the step's. p.ended is set to the line of [runEndedLine] when the report found
// the run over, Qory Apiary's run_ended or the gateway's 410, also when the push failed.
// The step then stores no version, and ends with no error unless the push failed. A
// session that did not succeed stores no version. p.fault, the fault file that the session left
// in its outbox as [readFault] read it or the error of a full suite that could not run, makes
// the step push as after a session that did not succeed, and then fails the step, whatever the
// push did, see [withPush].
//
// prepared is the commits of [sessionPush.prepare], which the step pushes. With nil, the step
// commits and checks first. With p.merge, the merge of the base after a session that pushes a
// branch, that step is of kind [commitStepKind] up to the merge, which moves its lines to a
// merge step and then a push step, see [baseMerge.inPush].
func (p *sessionPush) work(ctx context.Context, out session.Outcome, prepared *preparation.PreparedPush) error {
	cut := func() bool { return ctx.Err() != nil }
	branch, merge := p.branch, p.merge
	name, kind, stepName := pushStepName(branch, p.run.System()), event.StepPush, pushStepName(branch, p.run.System())
	if merge != nil && branch != nil && prepared == nil {
		kind, stepName = commitStepKind, commitStepName(branch)
		merge.start()
	}
	// mergeErr is the error of a merge that the push step ran, which the run ends with after
	// the step: the push itself carries its result.
	var mergeErr error
	work := func(w io.Writer) error {
		client, err := p.client()
		if err != nil {
			return err
		}
		end := p.end(out)
		store := func() error {
			if end != "" {
				return nil
			}
			if err := p.outputs.store(ctx, w, client, p.runID, end, branch, p.checks); err != nil {
				return &runLineError{err}
			}
			return nil
		}
		if branch == nil {
			return store()
		}
		// After the checks, the merge moves the lines from this step to a merge step, then
		// to a push step, see [baseMerge.inPush].
		if lines, ok := w.(*stepLines); ok && merge != nil && prepared == nil {
			branch.Merge = merge.inPush(lines, cut, name)
			defer func() { branch.Merge = nil }()
		}
		proxies, err := openPushProxies(p.run, w)
		if err != nil {
			return err
		}
		defer proxies.close()
		p.ended, err = pushThen(ctx, p.run, branch, merge, proxies, func() error {
			var err error
			if prepared != nil {
				_, err = prepared.Push(ctx, proxies.read.proxy, proxies.push.proxy, p.tested, w)
			} else {
				_, err = preparation.Push(ctx, p.dir, os.Environ(), branch, commitMessage(p.runNumber, end), proxies.read.proxy, proxies.push.proxy, p.agentStopped, p.check(ctx, end), w)
			}
			return err
		}, store)
		// A merge that failed, after a push that passed, ends the run, and leaves the push
		// step succeeded: its step has the merge's failure. The session's outputs are
		// stored first, unless the run is over; a store that fails is the step's error, and
		// the run ends with it.
		var line *runLineError
		if merge != nil && merge.err != nil && errors.As(err, &line) && line.err == merge.err {
			if p.ended == "" {
				if err := store(); err != nil {
					return err
				}
			}
			mergeErr = err
			return nil
		}
		return err
	}
	err := inStep(p.run, p.stderr, kind, stepName, cut, func(w io.Writer) error {
		err := work(w)
		if p.fault != nil {
			if err == nil {
				err = mergeErr
			}
			err = &runLineError{withPush(p.fault, err)}
		}
		p.abortIn(ctx, w, err)
		return err
	})
	if err == nil {
		return mergeErr
	}
	return err
}

// commitMessage is the message of the commit of what the agent of the run number left, with
// end, the line of [failedEnd], "" for none.
func commitMessage(number int, end string) string {
	message := fmt.Sprintf(textChangesLeft, number)
	if end != "" {
		message += "\n\n" + end
	}
	return message
}

// pushProxies is the proxies of a push. The head of the branch is read through read, the host
// proxy, with the read credential: the push proxy has the push credential alone, and git's
// ls-remote and fetch are requests that its push list does not have.
type pushProxies struct{ read, push hostProxy }

// openPushProxies opens the proxies of a push whose lines w writes.
func openPushProxies(run openedRun, w io.Writer) (*pushProxies, error) {
	push, err := run.PushProxy()
	if err != nil {
		return nil, &runLineError{pushProxyError(err)}
	}
	secretmask.Default().AddURLPassword(push.proxy.URL)
	read, err := run.HostProxy()
	if err != nil {
		push.close()
		return nil, &runLineError{fmt.Errorf(textPushNoReadProxy, shownError(err))}
	}
	secretmask.Default().AddURLPassword(read.proxy.URL)
	read.proxy.Notice = proxygit.NewNotice(w)
	return &pushProxies{read: read, push: push}, nil
}

// close closes both proxies.
func (p *pushProxies) close() {
	p.read.close()
	p.push.close()
}

// pushThen runs push, reports what it moved, and with merge makes the merges with conflicts that
// the merge step left, see [baseMerge.leaveConflicts]. runEnded is the line of [runEndedLine]
// when the report found the run over. After that, unless one of them failed or the run is over, it
// closes the read proxy and calls store.
func pushThen(ctx context.Context, run openedRun, branch *preparation.WorkBranch, merge *baseMerge, proxies *pushProxies, push, store func() error) (runEnded string, err error) {
	pushErr := push()
	// The push proxy ends with the push. The read proxy closes before the store, which does
	// not use it.
	proxies.push.close()
	runEnded, recordErr := recordPushed(ctx, run, branch)
	switch {
	case pushErr != nil && recordErr != nil:
		return runEnded, &runLineError{errors.Join(pushErr, recordErr)}
	case pushErr != nil:
		return runEnded, &runLineError{pushErr}
	case recordErr != nil:
		return runEnded, &runLineError{recordErr}
	case runEnded != "":
		return runEnded, nil
	}
	if err := merge.leaveConflicts(ctx, proxies.read.proxy); err != nil {
		return "", &runLineError{err}
	}
	// The read credential is not open while the store waits.
	proxies.read.close()
	if err := store(); err != nil {
		return "", err
	}
	return "", nil
}

// noPushProxyWords is the part of Forager's error from [session.Run.PushProxy] for a run
// with no push credential: "Add a push credential to the run configuration: this run has
// no push proxy." Forager has no error value for it. qory prints [textPushNoCred] instead.
const noPushProxyWords = "this run has no push proxy"

// noPushCredential is [textPushNoCred] as an error that unwraps to Forager's error.
type noPushCredential struct{ err error }

func (e *noPushCredential) Error() string { return textPushNoCred }

func (e *noPushCredential) Unwrap() error { return e.err }

// EndCode is push_credential_missing.
func (e *noPushCredential) EndCode() contracts.EndCode { return contracts.EndCodePushCredentialMissing }

// endCoder is an error that says which end code a run that fails with it closes with.
type endCoder interface{ EndCode() contracts.EndCode }

// endCodeOf is the end code of the first error in err's tree that has one, as [codeInTree]
// finds it. A tree with no such error and a failed call to the run API, a
// [*runapi.CallError], gives run_api_failed, so every other code comes first. "" for none.
func endCodeOf(err error) contracts.EndCode {
	if code := codeInTree(err); code != "" {
		return code
	}
	if callFailed(err) {
		return contracts.EndCodeRunAPIFailed
	}
	return ""
}

// codeInTree is the end code of the first error in err's tree that has one, "" for none. An
// error that joins several errors gives the code of the first that has one, in the order
// they were joined.
func codeInTree(err error) contracts.EndCode {
	if c, ok := err.(endCoder); ok {
		return c.EndCode()
	}
	switch u := err.(type) {
	case interface{ Unwrap() []error }:
		for _, e := range u.Unwrap() {
			if code := codeInTree(e); code != "" {
				return code
			}
		}
	case interface{ Unwrap() error }:
		return codeInTree(u.Unwrap())
	}
	return ""
}

// callFailed reports whether err's tree has a [*runapi.CallError], also as the cause of a
// [*shownCause].
func callFailed(err error) bool {
	switch u := err.(type) {
	case nil:
		return false
	case *runapi.CallError:
		return true
	case *shownCause:
		return callFailed(u.cause)
	case interface{ Unwrap() []error }:
		return slices.ContainsFunc(u.Unwrap(), callFailed)
	case interface{ Unwrap() error }:
		return callFailed(u.Unwrap())
	}
	return false
}

// shownCause is an error whose line shows its cause as [shownError] does, with the cause kept
// for [endCodeOf], which reads a failed call to the run API in it. It has no Unwrap, so no
// other check, such as the exit status of [ExitCode], reads the cause: as for the line alone.
type shownCause struct{ line, cause error }

func (e *shownCause) Error() string { return e.line.Error() }

// withCause is line, the error that shows cause, with cause kept for [endCodeOf].
func withCause(line, cause error) error { return &shownCause{line, cause} }

// pushProxyError is the push step's error for err, the error of PushProxy: a
// [*noPushCredential] for a run with no push credential, [textPushNoProxy] with Forager's
// error otherwise.
func pushProxyError(err error) error {
	if strings.Contains(err.Error(), noPushProxyWords) {
		return &noPushCredential{err}
	}
	return fmt.Errorf(textPushNoProxy, shownError(err))
}

// shownError is err as a line shows it: printable, with every URL's password and every
// secret hidden.
func shownError(err error) string {
	return integration.Printable(exports.HideURLError(err).Error())
}

// pushStepName is the name of the push step of branch on system: the branch and the target,
// the one repository the push may move, as <system>/<path>; for a run with no branch,
// [textStoreStep].
func pushStepName(branch *preparation.WorkBranch, system string) string {
	if branch == nil {
		return textStoreStep
	}
	return fmt.Sprintf(textPushStep, branch.Ref, integration.Printable(exports.Value(system+"/"+branch.Repositories[0].Path, false)))
}

// store stores a version of each output of the stage that the outbox under o.root has, as
// [runOutputs.ready] reads them, then removes the files of each stored version from the
// outbox. note is the versions' note, w gets the step's lines, and branch is the branch that
// the step pushed, nil for none. A nil o stores nothing.
func (o *runOutputs) store(ctx context.Context, w io.Writer, client *runapi.Client, runID, note string, branch *preparation.WorkBranch, checks *runPushChecks) error {
	if o == nil {
		return nil
	}
	// The check before the push passed on the version the push leaves, so an error here is
	// of a pushed head that differs from the local head, or of an output filled from a branch
	// that the push did not move, which is checked here first: the branch has no version. An
	// output that fails here closes the run outputs_invalid, as before a push.
	ready, err := o.ready(w, recordOf(branch, o.target), note)
	if err != nil {
		return &outputsInvalid{withDeleteBranch(branch, err)}
	}
	for _, r := range ready {
		if err := checkOutputVersion(ctx, checks, branch, r.push); err != nil {
			return err
		}
		if err := storeVersion(ctx, client, runID, branch, r.push); err != nil {
			return err
		}
		if o.stored != nil {
			if err := o.stored(r.push.Type); err != nil {
				return err
			}
		}
		if err := removeStored(o.root, r); err != nil {
			return fmt.Errorf(textOutputKept, provisioner.ShownType(r.push.Type), shownError(err))
		}
		if o.noRepository {
			fmt.Fprintf(w, textOutputNoPush+"\n", provisioner.ShownType(r.push.Type))
		}
	}
	return nil
}

// outputsBeforePush is [runOutputs.beforePush]; a test replaces it.
var outputsBeforePush = (*runOutputs).beforePush

// beforePush reads, fills and checks each output of the stage that the outbox has, as
// [runOutputs.store] does after the push, with what version moves, the version of the branch
// ref that the push leaves. An output that fails is an [*outputsInvalid]. It prints nothing
// and stores nothing. A nil o checks nothing.
func (o *runOutputs) beforePush(ref string, version []preparation.Repository) error {
	if o == nil {
		return nil
	}
	if _, err := o.ready(io.Discard, recordIn(version, ref, o.target), ""); err != nil {
		return &outputsInvalid{err}
	}
	return nil
}

// outputsInvalid is the error of an output that fails [runOutputs.ready], before or after
// the push, or its push check after the push, see [checkOutputVersion]: its line, and the
// end code outputs_invalid.
type outputsInvalid struct{ err error }

func (e *outputsInvalid) Error() string { return e.err.Error() }

func (e *outputsInvalid) Unwrap() error { return e.err }

// EndCode is outputs_invalid.
func (e *outputsInvalid) EndCode() contracts.EndCode { return contracts.EndCodeOutputsInvalid }

// failedOutputs is the name of the output that an [*outputsInvalid] in err's tree failed on,
// for the outputs of the close: nil when there is none.
func failedOutputs(err error) []string {
	var invalid *outputsInvalid
	var failed *outputFailed
	if !errors.As(err, &invalid) || !errors.As(invalid, &failed) {
		return nil
	}
	return []string{failed.name}
}

// withDeleteBranch is err with the line of [preparation.WorkBranch.DeleteBranch] when the
// run pushed branch, as [notStored] has it. A run that pushed only folders of change requests
// pushed no branch to delete, and gets the line of a run that pushed none, here and in every
// other text with that fix.
func withDeleteBranch(branch *preparation.WorkBranch, err error) error {
	if branch == nil || branch.RecordedPaths() == "" {
		return err
	}
	return fmt.Errorf("%w\n  Before the round, %s.", err, branch.DeleteBranch())
}

// notStored is the error of a version of the type typ that was not stored, with cause: with
// [preparation.WorkBranch.PushedBranch] when the run pushed branch.
func notStored(branch *preparation.WorkBranch, typ, cause string) error {
	shown := provisioner.ShownType(typ)
	if branch == nil || branch.RecordedPaths() == "" {
		return fmt.Errorf(textOutputNotStored, shown, cause)
	}
	return fmt.Errorf(textNotStored, shown, branch.PushedBranch(), cause)
}

// storeVersion stores push as a new version. The gateway never retries a POST and Qory
// Apiary does not detect one sent twice, so: a 429, which neither forwarded nor stored the
// POST, sends it again after Retry-After; a POST with no response sends it again only when
// [versionStored] reads that no version of this run has the files. At most
// [maxSubmissionTries] POST go out, and unknown_type is [textNoOutputType]. Every failure
// has the pushed branch when the push landed, and keeps the error of a failed call for
// [endCodeOf], see [withCause].
func storeVersion(ctx context.Context, client *runapi.Client, runID string, branch *preparation.WorkBranch, push runapi.Push) error {
	var last error
	for try := 1; try <= maxSubmissionTries; try++ {
		if try > 1 {
			if err := submissionWait(ctx, retryAfter(last)); err != nil {
				return err
			}
		}
		last = postOnce(ctx, client, push)
		switch {
		case last == nil:
			return nil
		case ctx.Err() != nil:
			return last
		case runapi.HasCode(last, runapi.CodeUnknownType):
			fix := ""
			if branch != nil && branch.RecordedPaths() != "" {
				fix = "\n  Before the round, " + branch.DeleteBranch() + "."
			}
			return withCause(fmt.Errorf(textNoOutputType, provisioner.ShownType(push.Type), fix), last)
		case runapi.HasCode(last, runapi.CodeRateLimited):
		case noResponse(last):
			stored, err := versionStored(ctx, client, runID, push)
			switch {
			case err != nil && ctx.Err() != nil:
				return err
			case err != nil && (branch == nil || branch.RecordedPaths() == ""):
				return withCause(fmt.Errorf(textOutputUnknown, provisioner.ShownType(push.Type), shownError(err)), err)
			case err != nil:
				return withCause(fmt.Errorf(textStoreUnknown, provisioner.ShownType(push.Type), branch.PushedBranch(), shownError(err)), err)
			case stored:
				return nil
			}
		default:
			return withCause(notStored(branch, push.Type, shownError(last)), last)
		}
	}
	return withCause(notStored(branch, push.Type, shownError(last)), last)
}

// postOnce sends push once, within the limit of one request.
func postOnce(ctx context.Context, client *runapi.Client, push runapi.Push) error {
	ctx, cancel := context.WithTimeout(ctx, runAPITimeout)
	defer cancel()
	_, err := client.PushArtifact(ctx, push)
	return err
}

// noResponse reports whether err leaves unknown whether the POST stored its version: no
// status of the run API came back, or a status of 500 or above did, as 502
// answer_unverified and 503 unavailable are.
func noResponse(err error) bool {
	var apiError *runapi.Error
	return !errors.As(err, &apiError) || apiError.Status >= http.StatusInternalServerError
}

// retryAfter is the wait after err: its Retry-After, 1 second with none, at most
// [maxSubmissionWait]. The Retry-After is the one of a run API error, or of a refusal on
// the gateway's link.
func retryAfter(err error) time.Duration {
	wait := time.Second
	var apiError *runapi.Error
	var refusal *accesskey.Refusal
	switch {
	case errors.As(err, &apiError) && apiError.RetryAfter > 0:
		wait = time.Duration(apiError.RetryAfter) * time.Second
	case errors.As(err, &refusal) && refusal.RetryAfter > 0:
		wait = refusal.RetryAfter
	}
	return min(wait, maxSubmissionWait)
}

// versionStored reports whether the index of the work item has a version of push's artifact
// that the run runID wrote, with push's files by their SHA-256 sums. A 429 or a request with
// no response reads the index again, at most [maxSubmissionTries] times.
func versionStored(ctx context.Context, client *runapi.Client, runID string, push runapi.Push) (bool, error) {
	var last error
	for try := 1; try <= maxSubmissionTries; try++ {
		if try > 1 {
			if err := submissionWait(ctx, retryAfter(last)); err != nil {
				return false, err
			}
		}
		read, cancel := context.WithTimeout(ctx, runAPITimeout)
		index, err := client.Artifacts(read)
		cancel()
		if err == nil {
			return hasVersion(index, runID, push), nil
		}
		last = err
		if ctx.Err() != nil || !runapi.HasCode(err, runapi.CodeRateLimited) && !noResponse(err) {
			return false, err
		}
	}
	return false, last
}

// hasVersion reports whether index has the version [versionStored] looks for: of push's type
// and name, written by the run runID, with one file of the same name and SHA-256 sum for each
// file of push.
func hasVersion(index *runapi.Index, runID string, push runapi.Push) bool {
	for _, artifact := range index.Artifacts {
		if artifact.Type != push.Type || artifact.Name != push.Name {
			continue
		}
		for _, version := range artifact.Versions {
			if version.Writer.Kind == "run" && version.Writer.RunID == runID && sameFiles(version.Files, push.Files) {
				return true
			}
		}
	}
	return false
}

// sameFiles reports whether stored, the files of a version, are files, by name and SHA-256 sum.
func sameFiles(stored []runapi.File, files []runapi.PushFile) bool {
	if len(stored) != len(files) {
		return false
	}
	for _, f := range files {
		sum := sha256.Sum256(f.Content)
		if !slices.ContainsFunc(stored, func(s runapi.File) bool {
			return s.Filename == f.Filename && strings.EqualFold(s.SHA256, hex.EncodeToString(sum[:]))
		}) {
			return false
		}
	}
	return true
}

// pushEnding is what the end of a run needs to know of its push step.
type pushEnding struct {
	// session is the outcome of the session, and limit the run's time limit.
	session session.Outcome
	limit   time.Duration
	// stopped is whether qory run got a signal, again whether it got a second, and got the
	// first signal: as [pushEnding.settle] sets them. cut is whether the step's context ended
	// as the step exited, or [runCopy.cut] on a run with a copy. noStep is whether the removal
	// of the setup container failed, so no push step ran.
	stopped, again, cut, noStep bool
	got                         string
	// afterSignal is the time a first signal leaves the step, 0 for [pushTimes].signal.
	afterSignal time.Duration
	// lineRead is what the last [pushEnding.cutLine] read, nil when none ran.
	lineRead *stopRead
}

// stopRead is one read of what stopped a run: whether qory run got a signal, whether it got a
// second, and the first signal.
type stopRead struct {
	stopped, again bool
	got            string
}

// cutLine is [pushEnding.cutBy] for a line, with now as what stopped the run and afterSignal as
// the time a first signal leaves the step. [pushEnding.settle] uses now for the close, so a
// signal after this line does not change the close.
func (e *pushEnding) cutLine(now stopRead, afterSignal time.Duration) string {
	e.lineRead = &now
	line := *e
	line.stopped, line.again, line.got, line.afterSignal = now.stopped, now.again, now.got, afterSignal
	return line.cutBy()
}

// settle sets what stopped the run, for the close: what the last [pushEnding.cutLine] read, or
// now when none ran.
func (e *pushEnding) settle(now stopRead) {
	if e.lineRead != nil {
		now = *e.lineRead
	}
	e.stopped, e.again, e.got = now.stopped, now.again, now.got
}

// outcome is the outcome a run closes with after its push step failed with err. A refusal
// because the branch moved ([*preparation.HeadChanged]) closes the run failed with the end code
// push_head_changed after a session that succeeded, failed or timed out, since the next run of
// the work item needs that code; after a session that failed or timed out, the close keeps the
// session's exit code. The run's time limit that cuts the step after the refusal does not change
// that close. A stop that landed after the refusal still wins, and a session that was
// interrupted, cancelled or paused keeps its end. A fault file of the harness
// ([*harnessFault]) closes the run as [faultOutcome] has it, whatever error the push after it
// had, unless a stop landed during the step. Any other failure after a session that did not
// succeed keeps the session's end, whatever the step did. After a session that succeeded, a cut
// step with no refusal closes the run as a stop does, and a failed one closes it failed with the
// status of err, and with the end code of err as the reason when err has one:
// push_credential_missing, push_refused, push_not_recorded, outputs_invalid, harness_invalid
// or run_api_failed, see [endCodeOf].
func (e pushEnding) outcome(err error) session.Outcome {
	changed := errors.As(err, new(*preparation.HeadChanged))
	switch {
	case e.session.State != event.StateSucceeded:
		failedOrTimedOut := e.session.State == event.StateFailed ||
			e.session.State == event.StateCancelled && e.session.Reason == event.ReasonTimeout
		if changed && failedOrTimedOut && !(e.cut && e.stopped) {
			return session.Outcome{State: event.StateFailed, ExitCode: e.session.ExitCode, Reason: string(contracts.EndCodePushHeadChanged)}
		}
		if errors.As(err, new(*harnessFault)) && !(e.cut && e.stopped) {
			return faultOutcome(e.session)
		}
		return e.session
	case e.cut && e.stopped:
		return session.Outcome{State: event.StateCancelled, Reason: event.ReasonInterrupted, ExitCode: -1}
	case e.cut && !changed:
		return session.Outcome{State: event.StateCancelled, Reason: event.ReasonTimeout, ExitCode: exitTimeout}
	}
	out := session.Outcome{State: event.StateFailed, Reason: string(endCodeOf(err)), ExitCode: ExitCode(err)}
	if changed {
		out.Reason = string(contracts.EndCodePushHeadChanged)
	}
	return out
}

// copyOutcome is the outcome a run closes with when its copy step did not succeed or did not
// open, code being [runCopy.stepCode]: as [pushEnding.outcome], with code as the exit code of a
// run that closes failed.
func (e pushEnding) copyOutcome(code int) session.Outcome {
	return e.outcome(&exitError{code: code})
}

// cutBy is what ended a step whose context ended, as a line has it.
func (e pushEnding) cutBy() string {
	switch {
	case e.again:
		return textCutSecondSignal
	case e.stopped:
		if e.afterSignal > 0 {
			return fmt.Sprintf(textCutSignal, e.got, limitText(e.afterSignal))
		}
		return fmt.Sprintf(textCutSignal, e.got, limitText(pushTimes.signal))
	case e.session.Reason == event.ReasonTimeout:
		return fmt.Sprintf(textCutPushLimit, limitText(pushTimes.limit))
	}
	return fmt.Sprintf(textCutTimeLimit, limitText(e.limit))
}

// ended prints how a push step that failed with err ended, for a run on branch, and
// returns qory run's exit status: ended, the session's, when the session did not succeed,
// [exitTimeout] for a step cut at the run's time limit, and 1 otherwise. The cut
// line of a push that landed has the pushed branch. After a fault of the harness, which
// stores no version, the fault's line comes before the cut line, and the cut line of a push that
// landed is [textPushCutFault], which keeps the branch. A step that a refusal because the branch
// moved ended prints the refusal, not a cut line.
func (e pushEnding) ended(u *ui.UI, said func(string), err error, branch *preparation.WorkBranch, ended error) error {
	out := e.outcome(err)
	// A run that closes push_head_changed prints the refusal, also when the run's time limit cut the
	// step after it: the cut line would say that the commits may have reached the branch.
	if e.cut && !e.noStep && out.Reason != string(contracts.EndCodePushHeadChanged) {
		var fault *harnessFault
		if errors.As(err, &fault) {
			said((&runLineError{errors.New(fault.text)}).Error())
		}
		pushed := recordedPathsOf(branch)
		switch {
		case pushed != "" && fault != nil:
			u.Fail(fmt.Errorf(textPushCutFault, pushed, e.cutBy()))
		case pushed != "":
			u.Fail(fmt.Errorf(textPushCutPushed, branch.PushedBranch(), e.cutBy()))
		default:
			u.Fail(fmt.Errorf(textPushCut, e.cutBy()))
		}
	} else {
		said(strings.TrimPrefix(err.Error(), "qory run: "))
	}
	switch {
	case e.session.State != event.StateSucceeded:
		return ended
	case out.Reason == event.ReasonTimeout:
		return reported(&exitError{code: exitTimeout})
	case e.cut:
		return reported(&exitError{code: 1})
	}
	return reported(err)
}

// recordedPathsOf is [preparation.WorkBranch.RecordedPaths] of branch, "" for no branch.
func recordedPathsOf(branch *preparation.WorkBranch) string {
	if branch == nil {
		return ""
	}
	return branch.RecordedPaths()
}
