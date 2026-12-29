package cmd

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/qoryai/forager/mask"

	"github.com/qoryai/qory/internal/exports"
	"github.com/qoryai/qory/internal/preparation"
	"github.com/qoryai/qory/internal/render"
	"github.com/qoryai/qory/internal/stack"
)

// sessionInputs is what [writeSessionInputs] writes the inputs of a session from.
type sessionInputs struct {
	// code is the run's documents at the session, nil for a run with no run code, and
	// dispatched whether Qory Apiary started the run.
	code       *codeRun
	dispatched bool
	// in is the run's inputs folder, and home the harness home of the session, which gets a
	// copy of each file. homeStays is whether home is still there after the run, as one from
	// --home or harness.home or an unwalled run's .qory/harness: the files then go with done.
	in, home  string
	homeStays bool
	// qory is the member qory as the caller knows it: the members of [workflowHarness.inputs],
	// and those of the run and the session, such as RunID, SessionEnv, StartArtifacts,
	// StepResults and PreviousSession. [writeSessionInputs] adds the others: the start
	// commits, the merge's commits, the limits, the change requests and what started the run.
	qory qoryInputs
	// branch is the work branch, checked out in cwd, nil for none.
	branch *preparation.WorkBranch
	cwd    string
	// inactivity is the inactivity limit of the session, 0 for none.
	inactivity time.Duration
	// shapes are the key shapes that forager.yaml adds, which go to key-shapes.json in home.
	shapes []mask.Shape
	// inside is the member qory with the paths as the session sees them, from the one with the
	// paths on this machine; nil for a session with no wall, which sees the same paths.
	inside func(qoryInputs) (qoryInputs, error)
	// said prints a line of the run: a file in home that done could not remove.
	said func(line string)
}

// writtenInputs is what [writeSessionInputs] wrote: agent is the member qory as the session
// reads it, file the path of inputs.json, "" when it was not written, and checks its content
// for the push checks, see [codeRun.writeInputs].
type writtenInputs struct {
	agent  qoryInputs
	file   string
	checks []byte
}

// writeSessionInputs writes the inputs of a session: inputs.json and outputs.json, with the
// hook notes and the records of the start hooks that inputs.json lists, into s.in, and a copy
// of each, with key-shapes.json, into s.home. Call it after the branch is checked out and the
// harness is composed, and [removeSessionInputs] before it for a later session. done removes
// what the run leaves in s.home; call it when the run is over, also after an error.
func writeSessionInputs(ctx context.Context, s sessionInputs) (w writtenInputs, done func(), err error) {
	var cleanups []func()
	done = func() {
		for _, clean := range slices.Backward(cleanups) {
			clean()
		}
	}
	q := s.qory
	q.StartCommits = startCommits(s.branch, s.cwd)
	q.Install = q.Commands.Install
	q.BranchBase = branchBase(s.branch)
	if q.MergeStart == "" {
		q.MergeStart, q.UnfinishedMergeCommits = mergeInputs(s.branch)
	}
	q.RuntimeLimits = runtimeLimitsOf(s.inactivity, q.Runtime)
	if len(s.shapes) > 0 {
		q.KeyShapes = keyShapesFile
	}
	if s.code != nil {
		// Session 1 reads each folder's extensions; a later session writes the same.
		if err := s.code.readFolderExtensions(ctx, s.branch, s.cwd); err != nil {
			return w, done, err
		}
		q.ChangeRequests = changeRequestInputs(s.code.changeRequests, s.branch, q.HarnessExtensions, q.Commands)
		q.Process, q.Trigger, q.StartedBy = s.code.process, s.code.trigger, s.code.startedBy
	}
	// An error is a runtime list that this build of qory cannot read, as
	// [keptNames] returns it.
	names, err := agentVariables()
	if err != nil {
		return w, done, err
	}
	q.AgentVariables = names
	w.agent = q
	if s.inside != nil {
		if w.agent, err = s.inside(q); err != nil {
			return w, done, err
		}
	}
	// The files that inputs.json lists are beside it before it lists them.
	if _, err := writeBeside(s.in, q, nil); err != nil {
		return w, done, keyedError(s.code, inputsNotWritten(err))
	}
	file, data, outputs, raw, err := s.code.writeInputs(s.in, w.agent, q)
	if err != nil {
		return w, done, keyedError(s.code, inputsNotWritten(err))
	}
	w.file, w.checks = file, raw
	// A home that stays keeps no copy once the run is over: a folder beside inputs.json that
	// qory made goes also when a write into it fails, so the next run there finds none.
	name, err := writeBeside(s.home, q, func(folder string) {
		if s.homeStays {
			copied := filepath.Join(s.home, folder)
			cleanups = append(cleanups, func() { removeFolderCopy(copied, s.said) })
		}
	})
	// The file of the key shapes goes before inputs.json, so that inputs.json never
	// names a file that is not there yet.
	if err == nil && len(s.shapes) > 0 {
		if err = writeKeyShapes(s.home, s.shapes); err != nil {
			name = keyShapesFile
		} else if s.homeStays {
			copied := filepath.Join(s.home, keyShapesFile)
			cleanups = append(cleanups, func() { removeInputsCopy(copied, s.said) })
		}
	}
	if err == nil {
		name, err = copyInputs(s.home, data, outputs)
	}
	if err != nil {
		if !s.dispatched {
			return w, done, personsInputsNotCopied(s.home, name, err)
		}
		return w, done, keyedError(s.code, inputsNotCopied(s.home, name, err))
	}
	// A home that stays keeps no file of the run once the run is over.
	if s.homeStays {
		for _, name := range []string{inputsFile, outputsFile} {
			copied := filepath.Join(s.home, name)
			cleanups = append(cleanups, func() { removeInputsCopy(copied, s.said) })
		}
	}
	return w, done, nil
}

// removeSessionInputs removes the inputs of the session before from in, the run's inputs
// folder, and from home, before the harness of a later session is composed and
// [writeSessionInputs] writes the ones of that session. The compose would find what qory
// wrote into the home, and a session never reads the files of a review join before it.
func removeSessionInputs(in, home string) error {
	for _, f := range []string{filepath.Join(in, inputsFile), filepath.Join(home, inputsFile), filepath.Join(in, outputsFile), filepath.Join(home, outputsFile)} {
		if err := os.Remove(f); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	for _, dir := range []string{filepath.Join(in, hookNotesDir), filepath.Join(home, hookNotesDir), filepath.Join(in, startHooksDir), filepath.Join(home, startHooksDir), filepath.Join(in, reviewInputsDir)} {
		if err := os.RemoveAll(dir); err != nil {
			return err
		}
	}
	return nil
}

// writerSetup is what [prepareWriter] needs of a session.
type writerSetup struct {
	// code is the run's documents at the session, nil for a run with no run code, findings
	// the run's findings, nil for none, and level the session's level, see [accessOf].
	code     *codeRun
	findings *findingsRun
	level    string
	// in is the run's inputs folder and root the checkout, whose .qory has the outbox.
	in, root string
	// hasBranch is whether the checkout is at a work branch, and noRepository whether the run
	// has no repository in the working folder, see [runOutputs].
	hasBranch, noRepository bool
	// goesOn is whether the session started before and goes on now: its outbox stays.
	goesOn bool
	// types are the artifact types of the composed harness.
	types []exports.ProcessType
}

// prepareWriter prepares what a session that writes for a work item starts with: the open
// findings in s.in, and an empty outbox in s.root. It returns what the push step stores the
// session's outputs from. For any other session it returns nil, and removes the open findings
// of the session before. w gets a line for a build ledger that qory cannot read.
func prepareWriter(ctx context.Context, w io.Writer, s writerSetup) (*runOutputs, error) {
	if s.findings.active() {
		if err := s.findings.clearOpen(s.in); err != nil {
			return nil, &runLineError{err}
		}
	}
	// Only a session at level write stores its outputs: a session at write-no-push or
	// read has no submit program and no outbox.
	if s.level != stack.AccessWrite || !s.code.writes() || s.code.snapshot == nil {
		return nil, nil
	}
	// A session that writes starts with the open findings of its work item.
	if s.findings.active() {
		if err := s.findings.writeOpen(ctx, s.in, w); err != nil {
			return nil, &runLineError{err}
		}
	}
	if s.hasBranch {
		// The outbox is in the checkout's .qory, which no commit has: a walled
		// session writes it through the checkout's mount. Its folder is in the
		// checkout's .git/info/exclude, which no commit has either, so a git add
		// -A or git commit -a of the agent leaves the outbox out.
		if err := render.Exclude(s.root, outboxExclude); err != nil {
			return nil, err
		}
	}
	// Each session starts with an empty outbox: an output that a session before
	// left, such as one that failed, is never stored after this session.
	if !s.goesOn {
		if err := clearOutbox(s.root, true); err != nil {
			return nil, err
		}
	}
	delivered, err := s.code.deliveredTypes(s.types)
	if err != nil {
		return nil, err
	}
	return &runOutputs{root: s.root, stage: s.code.snapshot.Outputs, types: delivered, target: s.code.targetRef, noRepository: s.noRepository}, nil
}

// setInputs sets the session's inputs.json, file, with data, its content with the run's
// inputs as they came ([pushcheck.Checker.InputsData]), for the checks: the
// checks that later loads read them, and so does a checker that is loaded already, as
// session 1's is, since session 1 writes the file after its push checks load. The scope check's
// checker gets them the same way.
func (p *runPushChecks) setInputs(file string, data []byte) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.inputs, p.inputsData = file, data
	if p.checker != nil {
		p.checker.Inputs, p.checker.InputsData = file, data
	}
	if p.scope.checker != nil {
		p.scope.checker.Inputs, p.scope.checker.InputsData = file, data
	}
}
