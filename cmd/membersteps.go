package cmd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/qoryai/forager/session"

	"github.com/qoryai/qory/internal/commitcopy"
	"github.com/qoryai/qory/internal/exports"
	"github.com/qoryai/qory/internal/foragerdir"
	"github.com/qoryai/qory/internal/preparation"
	"github.com/qoryai/qory/internal/proxygit"
	"github.com/qoryai/qory/internal/runapi"
	"github.com/qoryai/qory/internal/runcopy"
	"github.com/qoryai/qory/internal/secretmask"
	"github.com/qoryai/qory/internal/stack"
	"github.com/qoryai/qory/internal/stepclone"
	"github.com/qoryai/qory/internal/stepmanifest"
	"github.com/qoryai/qory/internal/worktree"
)

// memberSteps is what the steps before a member's session need, see [memberSteps.runBefore].
type memberSteps struct {
	// client reads the artifacts of the work item. workflow is the session's workflow, and
	// before its before_session.
	client   *runapi.Client
	workflow string
	before   stack.BeforeSession
	// snapshot is the session's launch snapshot, in a folder that the agent does not write,
	// and plans and written are the types that [startArtifacts] took.
	snapshot       string
	plans, written []string
	// home is the composed home in the cache.
	home string
	// checkout is the root of the checkout that the member works in, branch the branch of the
	// work item in it, and commit the commit under review, a full id. A further repository of
	// branch has its checkout at its Dir in checkout.
	checkout string
	branch   *preparation.WorkBranch
	commit   string
	// paths are the entries of worktree.link and worktree.copy.
	paths []worktree.Path
	// env is the environment that the member's program gave qory, and runtime that program's
	// runtime, a value of [memberRuntimes].
	env     []string
	runtime string
	// run is the directory of the run in the cache, and number the session's number.
	run    foragerdir.Dir
	number int
	// log gets the lines of qory and the output of the steps, masked, as they come.
	log io.Writer
}

// memberStepResults is what the steps before a member's session left.
type memberStepResults struct {
	// plan is what ran, for [commitsOf] and [failedOnTheChange], and folder the folder of the
	// results, read-only. unlocked is the acceptance criteria of a work item that needs no
	// steps, see [planSteps]: plan is then nil and folder "".
	plan   *stepsPlan
	folder string
	// log is the file with what memberSteps.log got, up to [maxStepsLog]: a job's log keeps a
	// part of a long output, and the log of a step in folder says that the run's log has all
	// of it.
	log      string
	unlocked *criteriaVersion
	// notMet and shown are qory's judgement of the criteria, see [notMetCriteria].
	notMet, shown map[string]string
}

// The folders of the steps in the directory of the run. memberStepsDir has them all, with the
// step results and the log memberStepsLog. historyDir is the clone with the history that the
// git sources are made from, and clonesLink begins the name of a link to a folder of clones
// that lies elsewhere.
const (
	memberStepsDir = "steps"
	memberStepsLog = "steps.log"
	historyDir     = "step-history"
	clonesLink     = "step-clones-at-"
)

// missingVariableTexts are the error for the variables %[1]s that the steps name and the
// member's program did not give qory, by the runtime of the program; %[2]s is it or them.
var missingVariableTexts = map[string]string{
	"claude": "Set %[1]s in your shell and start Claude Code again: the checks need %[2]s.",
	"codex":  "Add %[1]s to env_vars of qory in Codex's config and start Codex again: the checks need %[2]s.",
}

// textShortHistory is the error for a checkout of the repository %s, a shallow one say, that
// has no commit %s, which the locked checks compare with, below the commit under review.
const textShortHistory = "Fetch the whole history of %s, then start the checks again: commit %s is not in it."

// textAppLogCut is the last line of start.log for an app that ended by itself and wrote more:
// no log has the rest.
const textAppLogCut = "[qory] The app wrote more than 1 MiB of output: only its first 1 MiB is here."

// The lines of the log for an entry %s of worktree.link or worktree.copy that no copy has.
const (
	textNotCopied  = "[qory] %s is not in the copies: the checkout does not have it.\n"
	textNoSource   = "[qory] %s is not in the copies: its source does not exist.\n"
	textLinkedPath = "[qory] %s is not in the copies: it is a link in the checkout or the commit, or lies under one.\n"
)

// The lines of the log for the entries %s that the copies have and the commit does not: they can
// change a result. The second is for those from outside the checkout.
const (
	textCopied        = "[qory] Copied from the checkout: %s.\n"
	textCopiedOutside = "[qory] Copied from outside the checkout: %s.\n"
)

// logPaths writes the lines to log for what the copies got of the paths, see
// [commitcopy.CopyPaths]. textNoSource is for one from outside the checkout.
func logPaths(log io.Writer, did worktree.PathsInto) {
	var inside, outside []string
	for _, p := range did.Copied {
		if shown := exports.Value(p.To, false); p.Outside() {
			outside = append(outside, shown)
		} else {
			inside = append(inside, shown)
		}
	}
	if len(inside) > 0 {
		fmt.Fprintf(log, textCopied, strings.Join(inside, ", "))
	}
	if len(outside) > 0 {
		fmt.Fprintf(log, textCopiedOutside, strings.Join(outside, ", "))
	}
	for _, p := range did.Missing {
		text := textNotCopied
		if p.Outside() {
			text = textNoSource
		}
		fmt.Fprintf(log, text, exports.Value(p.To, false))
	}
	for _, p := range did.Outside {
		fmt.Fprintf(log, textLinkedPath, exports.Value(p.To, false))
	}
}

// maxStepsLog is the most bytes of the output of the steps that [memberStepsLog] keeps, and
// textStepsLogCut its last line when they wrote more. A test sets a smaller one.
var maxStepsLog int64 = 256 << 20

const textStepsLogCut = "[qory] The checks wrote more than 256 MiB of output: only its first 256 MiB are here."

// stepsLog writes the first room bytes to file.
type stepsLog struct {
	file *os.File
	room int64
	cut  bool
}

func (l *stepsLog) Write(p []byte) (int, error) {
	n := min(l.room, int64(len(p)))
	l.room -= n
	l.cut = l.cut || n < int64(len(p))
	if _, err := l.file.Write(p[:n]); err != nil {
		return 0, err
	}
	return len(p), nil
}

// Close closes the file, with [textStepsLogCut] at its end when more was written.
func (l *stepsLog) Close() error {
	var err error
	if l.cut {
		_, err = l.file.WriteString("\n" + textStepsLogCut + "\n")
	}
	return errors.Join(err, l.file.Close())
}

// runBefore runs the locked steps and the app before a session of a member, as qory run does
// on a machine, see [planSteps] and [runPlannedSteps], with processes in place of containers,
// see [processSteps]. The steps run on clones of s.commit, with the files of s.paths. A
// variable that they name and s.env lacks is an error before the first step.
//
// It starts from nothing: the results of an earlier call go. It returns soon after ctx ends,
// with nothing left running. After a crash, [removeMemberSteps] removes what stayed.
func (s memberSteps) runBefore(ctx context.Context) (_ *memberStepResults, err error) {
	if err := removeMemberSteps(s.run); err != nil {
		return nil, fmt.Errorf(textStepDisk+"qory could not remove the earlier step results.\n%w", err)
	}
	maskMemberFiles(s.checkout, s.paths)
	under := s.run.Path(memberStepsDir)
	// It can have the link to clones on a volume that is not there.
	if err := os.MkdirAll(under, 0o700); err != nil {
		return nil, fmt.Errorf(textStepDisk+"qory could not make the folder of the steps.\n%w", err)
	}
	file, err := os.OpenFile(filepath.Join(under, memberStepsLog), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return nil, fmt.Errorf(textStepDisk+"qory could not make the log of the steps.\n%w", err)
	}
	log := &stepsLog{file: file, room: maxStepsLog}
	s.log = io.MultiWriter(s.log, log)
	remove := []string{stepSourcesDir, stepClonesDir, historyDir}
	defer func() {
		err = errors.Join(err, log.Close())
		if err != nil {
			_ = removeMemberSteps(s.run)
			return
		}
		for _, name := range remove {
			_ = runcopy.RemoveFolder(filepath.Join(under, name))
		}
		_, _ = removeClonesElsewhere(under)
	}()
	branch := s.branch
	if branch != nil && len(branch.Repositories) > 0 {
		at := *branch
		at.Repositories = slices.Clone(branch.Repositories)
		at.Repositories[0].Commit = s.commit
		branch = &at
	}
	history := filepath.Join(under, historyDir)
	setup := stepsSetup{branch: branch, cwd: history, snapshot: s.snapshot, plans: s.plans, written: s.written,
		workflow: s.workflow, before: s.before}
	p, unlocked, err := readSteps(ctx, s.client, setup)
	if err != nil {
		return nil, noRunCode{err}
	}
	if p == nil {
		return &memberStepResults{unlocked: unlocked}, nil
	}
	p.under, p.snapshot = under, s.snapshot
	if err := s.variables(p); err != nil {
		return nil, err
	}
	if p.manifest.PutBack != nil {
		// A review reads the files that the steps put back from the sources.
		remove = remove[1:]
	}
	if p.manifest.Start != nil {
		// Docker on this computer pulls the images of the app when it starts them.
		p.manifest.Start.Resolve = ""
	}
	if err := s.clones(ctx, p, setup); err != nil {
		return nil, noRunCode{err}
	}
	defer p.removeClones()
	runner := &processSteps{run: s.run, checkout: s.checkout, env: s.env, log: s.log}
	// An error or a cancel leaves the app of the pass.
	defer func() { err = errors.Join(err, runner.RemoveApp(ctx)) }()
	spec := &runSpec{SessionSpec: session.SessionSpec{Dir: s.checkout, HarnessHome: s.home}}
	folder, err := runPlannedSteps(ctx, p, runner, spec, s.number, func(line string) { fmt.Fprintf(s.log, textStepNamed, line) })
	if err != nil {
		return nil, err
	}
	for _, app := range runner.ended {
		if err := s.failPass(folder, p.manifest, app); err != nil {
			return nil, err
		}
	}
	res := &memberStepResults{plan: p, folder: folder, log: file.Name()}
	res.notMet, res.shown = notMetCriteria(folder, p.manifest)
	return res, nil
}

// failPass makes each step of the pass of app a stopped one in folder, the sealed step
// results, with the end of the app as the cause: its port may have been another program's,
// so what passed proves nothing. start.log gets the app's whole output.
//
// shortcut: a pass that is over before its app fails on a taken port stays as it is. Replace
// it when a member's checks pass against another program in that way.
func (s memberSteps) failPass(folder string, m *stepmanifest.Manifest, app endedApp) error {
	ids := make([]string, 0, len(m.Steps))
	for _, st := range m.Steps {
		ids = append(ids, st.ID)
	}
	if app.pass == passSecond {
		ids = m.PutBack.Steps
	}
	start, _ := readStartRecord(folder, app.pass)
	start.Ended = appEndRecordOf(app.end)
	dir := filepath.Join(folder, app.pass)
	err := replaceSealed(filepath.Join(dir, "start.json"), func(file string) error { return writeJSONFile(file, start) })
	if err != nil {
		return err
	}
	err = replaceSealed(filepath.Join(dir, "start.log"), func(file string) error {
		return writeStepLog(file, app.output, app.cut, textAppLogCut)
	})
	if err != nil {
		return err
	}
	for _, id := range ids {
		result := filepath.Join(dir, id, "result.json")
		var rec stepRecord
		if data, err := os.ReadFile(result); err == nil && json.Unmarshal(data, &rec) == nil && rec.State == "stopped" {
			continue
		}
		rec = stoppedRecord(id, app.pass, start.Ended.Cause)
		err := replaceSealed(result, func(file string) error { return writeJSONFile(file, rec) })
		if err != nil {
			return err
		}
		fmt.Fprintf(s.log, textStepNamed, stepStopLine(stepStop{step: app.pass + "/" + id, line: rec.line}, false))
	}
	return nil
}

// replaceSealed replaces file, which [sealStepResults] sealed with its folder, by the one that
// write makes, and seals both again.
func replaceSealed(file string, write func(file string) error) error {
	err := os.Chmod(filepath.Dir(file), 0o700)
	if err == nil {
		err = os.Remove(file)
	}
	if err != nil {
		return fmt.Errorf(textStepDisk+"qory could not write the step results.\n%w", err)
	}
	if err := write(file); err != nil {
		return err
	}
	if err := errors.Join(os.Chmod(file, 0o444), os.Chmod(filepath.Dir(file), 0o555)); err != nil {
		return fmt.Errorf(textStepDisk+"qory could not make the step results read-only.\n%w", err)
	}
	return nil
}

// noRunCode is an error of a run from a run code without [codeUsed]: a member has none.
type noRunCode struct{ err error }

func (e noRunCode) Error() string { return strings.TrimSuffix(e.err.Error(), codeUsed) }

func (e noRunCode) Unwrap() error { return e.err }

// removeMemberSteps removes the folders of the steps of the run, with the results. Call it
// when the run is over, and after a crash once the commands have ended. A link to clones whose
// volume is not there stays, see [removeClonesElsewhere].
func removeMemberSteps(run foragerdir.Dir) error {
	under := run.Path(memberStepsDir)
	kept, err := removeClonesElsewhere(under)
	if err != nil {
		return err
	}
	if len(kept) == 0 {
		return runcopy.RemoveFolder(under)
	}
	entries, err := os.ReadDir(under)
	for _, e := range entries {
		if !slices.Contains(kept, e.Name()) {
			err = errors.Join(err, runcopy.RemoveFolder(filepath.Join(under, e.Name())))
		}
	}
	return err
}

// removeClonesElsewhere removes the clones that the links in under lead to, and the links.
// kept are the links to a volume that is not there, such as the disk image of a Mac after a
// restart, for a call when it is there again: [memberSteps.clones] attaches it.
//
// shortcut: only the next steps of the same run find a kept link, so the clones of a run that
// starts none stay on the image, as those of a killed qory run do. Replace it with one folder
// for all links in qory's cache, cleared when the image is attached, when they fill a disk.
func removeClonesElsewhere(under string) (kept []string, err error) {
	entries, err := os.ReadDir(under)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	for _, e := range entries {
		if !strings.HasPrefix(e.Name(), clonesLink) {
			continue
		}
		link := filepath.Join(under, e.Name())
		clones, readErr := os.Readlink(link)
		if readErr != nil {
			err = errors.Join(err, readErr)
			continue
		}
		if _, statErr := os.Stat(filepath.Dir(clones)); errors.Is(statErr, fs.ErrNotExist) {
			kept = append(kept, e.Name())
			continue
		}
		if rmErr := runcopy.RemoveFolder(clones); rmErr != nil {
			err = errors.Join(err, rmErr)
			continue
		}
		err = errors.Join(err, os.Remove(link))
	}
	return kept, err
}

// variables checks that s.env has each variable that the steps of p name, and has their
// values masked. An input that qory cannot use for the names is a stop line of its steps, see
// [stepsRun.runOne].
func (s memberSteps) variables(p *stepsPlan) error {
	steps := stepsRun{manifest: p.manifest, snapshot: p.snapshot}
	if _, missing := steps.inputMounts(); missing != "" {
		return nil
	}
	for _, step := range p.manifest.Steps {
		if !step.Variables {
			continue
		}
		names, _, err := steps.inputVariables()
		if err != nil {
			return fmt.Errorf(textStepVariablesRead, passFirst, stepText(step.ID), err)
		}
		var missing []string
		for _, name := range names {
			value, found := lookupIn(s.env, name)
			if !found {
				missing = append(missing, name)
			}
			secretmask.Default().AddVariable(name, value)
		}
		if len(missing) == 0 {
			return nil
		}
		it := "it"
		if len(missing) > 1 {
			it = "them"
		}
		return fmt.Errorf(missingVariableTexts[s.runtime], strings.Join(missing, ", "), it)
	}
	return nil
}

// clones makes the git sources of the steps of p from the checkouts of the member, as
// [stepsPlan.makeSources] makes them from those of a run, and the clones with the files of
// s.paths. The checkouts must have every commit that the steps need, so nothing is fetched.
//
// shortcut: the history of the commit is cloned and checked out once more than on a machine,
// since a member's checkout can be a worktree and has the member's settings. Read it from the
// checkout when that takes long in a large repository.
func (s memberSteps) clones(ctx context.Context, p *stepsPlan, setup stepsSetup) error {
	ctx, cancel := context.WithTimeout(ctx, setupBound)
	defer cancel()
	for i, r := range setup.branch.Repositories {
		var err error
		if i == 0 {
			// The commit is its own start, so the clone takes any commit of the checkout.
			err = preparation.ScopeClone(ctx, os.Environ(), s.checkout, setup.cwd, preparation.WorkRepository{Commit: r.Commit}, r.Commit)
		} else {
			err = preparation.CheckoutClone(ctx, os.Environ(), s.checkout, filepath.Join(s.checkout, filepath.FromSlash(r.Dir)), setup.cwd, r.Dir, r)
		}
		if err != nil {
			return fmt.Errorf(textStepDisk+"qory could not copy the commit for the steps.\n%w", err)
		}
		needs := lockCommits(p.manifest, p.source, r)
		if base := setup.branch.BaseIn(i); base != nil {
			needs = append(needs, base.Commit)
		}
		// With a limit of 0 it fetches nothing, and with each commit there the rest does not
		// either: a git without the run's proxy would reach the forge.
		missing, err := preparation.FetchHistory(ctx, setup.cwd, os.Environ(), setup.branch, r, proxygit.Proxy{}, 0, 0, needs...)
		if err != nil {
			return err
		}
		if missing != "" {
			return fmt.Errorf(textShortHistory, preparation.ShownPath(r.Path), shortCommit(missing))
		}
	}
	if err := p.makeSources(ctx, setup, proxygit.Proxy{}); err != nil {
		return err
	}
	if p.clonesDir != stepClonesFolder(p.under) {
		// The volume is there now, also for the clones of a call before a restart.
		_, err := removeClonesElsewhere(p.under)
		if err == nil {
			err = os.Symlink(p.clonesDir, filepath.Join(p.under, clonesLink+filepath.Base(p.clonesDir)))
		}
		if err != nil {
			p.removeClones()
			return fmt.Errorf(textStepDisk+"qory could not make the folder of the step copies.\n%w", err)
		}
	}
	p.clones = &memberClones{stepClones: p.clones, source: commitcopy.Source{Checkout: s.checkout, Paths: s.paths, Env: s.env}, log: s.log}
	return nil
}

// memberClones are the clones of stepClones with the paths of source, see
// [commitcopy.CopyPaths].
type memberClones struct {
	stepClones
	source commitcopy.Source
	log    io.Writer
	// told is whether the log says which paths the clones have.
	told bool
}

// First is [stepclone.Clones.First] with the paths.
func (c *memberClones) First(ctx context.Context, id, dir string) (*stepclone.Clone, error) {
	clone, err := c.stepClones.First(ctx, id, dir)
	return c.with(ctx, clone, err)
}

// Second is [stepclone.Clones.Second] with the paths.
func (c *memberClones) Second(ctx context.Context, id, dir string) (*stepclone.Clone, error) {
	clone, err := c.stepClones.Second(ctx, id, dir)
	return c.with(ctx, clone, err)
}

// Pass is [stepclone.Clones.Pass] with the paths.
func (c *memberClones) Pass(ctx context.Context, dir string, second bool) (*stepclone.PassClone, error) {
	clone, err := c.stepClones.Pass(ctx, dir, second)
	if err != nil {
		return nil, err
	}
	_, err = c.with(ctx, clone.Clone, nil)
	return clone, err
}

// AppCopy is [stepclone.Clones.AppCopy] with the paths.
func (c *memberClones) AppCopy(ctx context.Context, dir string, second bool, avoid []string) (*stepclone.Clone, error) {
	clone, err := c.stepClones.AppCopy(ctx, dir, second, avoid)
	return c.with(ctx, clone, err)
}

// with copies the paths into clone, unless making it failed with err.
func (c *memberClones) with(ctx context.Context, clone *stepclone.Clone, err error) (*stepclone.Clone, error) {
	if err != nil {
		return nil, err
	}
	did, err := commitcopy.CopyPaths(ctx, clone.Dir, c.source)
	if err != nil {
		_ = runcopy.RemoveFolder(clone.Dir)
		return nil, fmt.Errorf(textStepPrepare, err)
	}
	if !c.told {
		c.told = true
		logPaths(c.log, did)
	}
	return clone, nil
}
