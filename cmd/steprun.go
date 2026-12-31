package cmd

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/qoryai/forager/session"
	"github.com/qoryai/forager/wall"
	"github.com/qoryai/integrations/contracts"

	"github.com/qoryai/qory/internal/runcopy"
	"github.com/qoryai/qory/internal/sourcetext"
	"github.com/qoryai/qory/internal/stepclone"
	"github.com/qoryai/qory/internal/stepmanifest"
)

// stepRunner is what [runSteps] needs of [session.Run]: RunStep; StartApp, AppEnded and
// RemoveApp for a manifest with start; and SetupEnv for the app and for each step with variables.
type stepRunner interface {
	RunStep(ctx context.Context, spec session.StepSpec) (*session.StepResult, error)
	StartApp(ctx context.Context, spec session.AppSpec) (*session.AppResult, error)
	AppEnded(ctx context.Context) (*session.AppEnd, error)
	RemoveApp(ctx context.Context) error
	SetupEnv(spec session.SessionSpec) ([]string, error)
}

// stepClones makes the folder that one step runs in, and the app copy of a pass, as
// [*stepclone.Clones] does. SetCaseCause is called once, before the first clone.
type stepClones interface {
	First(ctx context.Context, id, dir string) (*stepclone.Clone, error)
	Second(ctx context.Context, id, dir string) (*stepclone.Clone, error)
	Pass(ctx context.Context, dir string, second bool) (*stepclone.PassClone, error)
	AppCopy(ctx context.Context, dir string, second bool, avoid []string) (*stepclone.Clone, error)
	SetCaseCause(line string)
}

var _ stepClones = (*stepclone.Clones)(nil)

// The passes of the steps: first runs every step of the manifest on the commits under
// review, second runs put_back.steps again in the put-back copy.
const (
	passFirst  = "first"
	passSecond = "second"
)

// maxResultBytes is the most bytes of a step's Result file that qory copies.
const maxResultBytes = 8 << 20

// maxPlaceBytes is the most bytes of a read_only file that qory hashes. A larger file,
// such as one that a step made at a missing place, gets no hash, and the harness then
// reports the place as changed.
const maxPlaceBytes = 64 << 20

// stepsRun is what [runSteps] runs.
type stepsRun struct {
	run    stepRunner
	clones stepClones
	// manifest is the step manifest that clones was made from, and repos the run's
	// repositories as [stepclone.New] got them: a read_only place lies in the clone at the
	// Dir of its repository.
	manifest *stepmanifest.Manifest
	repos    []stepclone.Repository
	// source is the lock version whose manifest runs, which source.json describes.
	source stepSource
	// under is the folder above the run's in/, which no mount reaches, and number the
	// session's number: the results go to [stepResultsDir] of both.
	under  string
	number int
	// clonesDir is a folder of this machine that no mount reaches. Each step's clone is
	// made in it and removed after the step.
	clonesDir string
	// foragerFiles, written and limits are the session spec's ForagerFiles, Written and
	// Limits, which each step container gets as the setup container does.
	foragerFiles, written []string
	limits                wall.Limits
	// helper is the wall's helper, qory's Linux build, which the steps of a manifest with
	// start run as their relay, see [stepsRun.copyRelay]; "" when the steps reach the app on
	// localhost without one.
	helper string
	// spec is the spec of the session after the steps. The image resolver and the command of
	// each step with harness get its HarnessHome, and the command of each step with variables
	// the listed variables of its SetupEnv. For a manifest with start, the app container gets
	// its SetupEnv, and the app copy lies outside its Dir and its writable mounts.
	spec session.SessionSpec
	// snapshot is the copy of session 1's launch snapshot in the inputs folder, see
	// [startArtifactsDir]: the command of each step reads the types of manifest.Inputs from it.
	snapshot string
	// said prints a line of the run's output.
	said func(string)
	// outputBytes is how many bytes of the steps' output folders qory copied in the run, see
	// [maxRunOutput]; of a check that ran twice, only the second run's. runSteps sets it.
	outputBytes *int64
}

// stepStop is a step that did not run, that qory stopped, or that failed when the app of
// its pass had ended: the step, as <pass>/<id>, and its stop line, which starts with its fix.
type stepStop struct {
	step, line string
}

// stepRecord is the result.json of one step, in <step results>/<pass>/<id>/. A step that
// ran has state "ran"; a step that qory did not run, or stopped, or that failed when the
// app of its pass had ended, has state "stopped" and its stop line, which starts with its
// fix. A step whose install failed has state "ran", exit, signal, timed_out and ms null,
// and no result_file: its command did not run.
// limit is "minutes" when timed_out is true, the step's minutes, and null otherwise, as
// [previousSession.Limit] says which limit stopped a session.
type stepRecord struct {
	ID    string `json:"id"`
	Pass  string `json:"pass"`
	State string `json:"state"`
	// Stop is the first line of the stop line; line is the whole line, for the run's output.
	Stop *string `json:"stop"`
	line string
	// Exit is the command's exit status, null when a signal ended it or it has none, and
	// Signal the number of that signal, null for none. An exit status of 129 to 192, which
	// Forager reports as signal N = status-128, is written as signal N.
	Exit      *int    `json:"exit"`
	Signal    *int    `json:"signal"`
	TimedOut  *bool   `json:"timed_out"`
	Limit     *string `json:"limit"`
	OOMKilled bool    `json:"oom_killed"`
	MS        *int64  `json:"ms"`
	// Install is each install that ran before the command, in the manifest's order, a
	// failed one last; [] for none.
	Install []installRecord `json:"install"`
	// ReadOnly is each read_only place of the step, [] for none.
	ReadOnly   []stepPlaceHash `json:"read_only"`
	ResultFile *stepResultFile `json:"result_file,omitempty"`
	// OutputRefused is the line, fix first, of a step's output folder that qory did not copy,
	// null otherwise.
	OutputRefused *string `json:"output_refused"`
}

// limitMinutes is [stepRecord.Limit] of a step stopped at its minutes.
const limitMinutes = "minutes"

// installRecord is how one install of the manifest ended for a step, from Forager's
// result: its repository as the manifest has it, exit and signal as in [stepRecord], and
// how long it ran.
type installRecord struct {
	Repository string `json:"repository,omitempty"`
	Exit       *int   `json:"exit"`
	Signal     *int   `json:"signal"`
	TimedOut   bool   `json:"timed_out"`
	MS         int64  `json:"ms"`
}

// stepPlaceHash is one read_only place of a step: its repository and path as the manifest
// has them, and the SHA-256 of the file's bytes on disk before and after the step, "" for
// a place that is missing or no regular file.
type stepPlaceHash struct {
	Repository string `json:"repository,omitempty"`
	Path       string `json:"path"`
	Before     string `json:"before"`
	After      string `json:"after"`
}

// stepResultFile is what qory found at the step's result_file: Present when the path
// exists, SHA256 the hash of the bytes that qory copied to the file result beside
// result.json, and Refused the line, fix first, of a path that qory did not copy.
type stepResultFile struct {
	Present bool    `json:"present"`
	SHA256  *string `json:"sha256"`
	Refused *string `json:"refused"`
}

// Stop lines of a step that does not run, or that the run's time limit ended.
const (
	textStepTimeBefore = "Give the run a longer time limit, then run it again: time ran out before this step."
	textStepTimeDuring = "Give the run a longer time limit, then run it again: time ran out during this step."
)

// Lines of a failure of qory or of this machine; each first line starts with its fix.
const (
	textStepBug  = "Report a qory bug at github.com/qoryai/qory/issues: "
	textStepDisk = "Check this machine's disk, then run again: "
)

// textStepCopyRemove is the line of a step's copy, or of a pass's app copy, that qory could
// not remove.
const textStepCopyRemove = textStepDisk + "qory could not remove the copy of a step.\nThe step is %s/%s.\n%w"

// textStepInputMissing is the stop line of each step when the launch snapshot has no
// version of a type of the manifest's inputs; %s is the type.
const textStepInputMissing = "Have an earlier stage push %s: the steps read it."

// stepInputs is where the command of each step has the folder of each type of the
// manifest's inputs, read-only, and envStepInputs the variable that has this path.
const (
	stepInputs    = "/run/qory/inputs"
	envStepInputs = "QORY_STEP_INPUTS"
)

// maxStepVariables is the most variable names that the input files of a step with
// variables list in all.
const maxStepVariables = 32

// textStepVariables is the stop line of a step with variables when the top-level variables
// of a JSON file of its inputs is not an array of variable names, or makes the names of all
// the files more than [maxStepVariables]; %s is the file, <type>/<name>/v<n>/<file>.
const textStepVariables = "Fix `variables` in %s: list at most 32 variable names."

// textStepVariablesRead is the line of a folder or file of a step's inputs that qory could
// not read for the step's variables.
const textStepVariablesRead = textStepDisk + "qory could not read the inputs of a step.\nThe step is %s/%s.\n%w"

// stepVariableName is the form of a variable name.
var stepVariableName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// stepOutput is where the command of each step has its output folder, writable, and
// envStepOutput the variable that has this path. stepOutputSuffix is the end of the
// folder's name, after the name of the step's clone, in the clones' folder.
const (
	stepOutput       = "/run/qory/output"
	envStepOutput    = "QORY_STEP_OUTPUT"
	stepOutputSuffix = ".output"
)

// maxStepOutput is the most bytes of a step's output folder that qory copies, and
// maxRunOutput the most of all the output folders of a run. Variables for the tests.
var maxStepOutput, maxRunOutput int64 = 64 << 20, 256 << 20

// Refusals of a step's output folder.
const (
	textOutputType = "Write only folders and regular files to the step's output folder."
	textOutputStep = "Keep the step's output folder within 64 MiB."
	textOutputRun  = "Keep the run's step output folders within 256 MiB in all."
)

// Lines of a step's output folder that qory could not make, remove or copy.
const (
	textStepOutputMake   = textStepDisk + "qory could not make a step's output folder.\nThe step is %s/%s.\n%w"
	textStepOutputRemove = textStepDisk + "qory could not remove a step's output folder.\nThe step is %s/%s.\n%w"
	textStepOutputCopy   = textStepDisk + "qory could not copy a step's output folder.\nThe step is %s/%s.\n%w"
)

// Lines of a step's home folder that qory could not make or remove.
const (
	textStepHomeMake   = textStepDisk + "qory could not make a step's home folder.\nThe step is %s/%s.\n%w"
	textStepHomeRemove = textStepDisk + "qory could not remove a step's home folder.\nThe step is %s/%s.\n%w"
)

// Refusals of a Result file; each %s is the result_file of the manifest, cut.
const (
	textResultLink   = "Make %s a regular file on a path with no link: qory copies no link."
	textResultType   = "Make %s a regular file: qory copies no folder, pipe, socket or device."
	textResultSize   = "Make %s at most 8 MiB: qory copies no larger Result file."
	textResultUnread = "Make %s readable: qory could not read it after the step."
	textResultOut    = "Keep %s inside the step's repository: qory copies no file outside it."
)

// textStepLogCut is the last line of a step's log when the step wrote more output than
// the log has.
const textStepLogCut = "[qory] The step wrote more than 1 MiB of output: the run's log has all of it."

// textInstallLogCut is the last line of a step's install.log when its installs wrote more
// output than install.log has.
const textInstallLogCut = "[qory] The installs wrote more than 1 MiB of output: the run's log has all of it."

// runSteps runs each step of s.manifest in a step container, first each step on a clone
// of the commits under review, then each step of put_back.steps on its put-back copy, and
// writes the results to the folder [stepResultsDir], which it returns with the
// [stepStop] of each step that has one, in order.
//
// For each step it makes the clone, hashes the read_only places, runs the step's command
// with /bin/sh -c in its repository's folder of the clone with the clone's binds and the
// step's minutes, hashes the places again, copies the Result file from that folder, and
// removes the clone and the step's home folder, see [stepHome]. It opens no host step:
// Forager refuses a step while one is open.
//
// The manifest's installs run once in each pass, in the clone and the home folder of the
// first step that reaches them, after the hashes and before the command. Each runs in a
// separate step container, with the binds of every step of the pass and the install's
// minutes. qory then keeps a copy of both folders, see [passInstall], and each later step
// starts with a copy of that, so no step sees what another wrote. After a failed install the
// step's command does not run, and the next step makes a new clone and installs again. A
// [*stepclone.Stop] gives the step its line, and the step does not run. Once ctx's
// deadline, the run's time limit, has passed, the step that runs and each step left get
// a stop line, and no further step runs.
//
// With the manifest's start, each pass first starts its app, see [stepsRun.startApp]. When
// it started, the command of each step of the pass reaches it on localhost, at the address in
// QORY_APP_ADDRESS, and the app container goes after the pass's last step. When it did not,
// each step of the pass gets the start's stop line and does not run. After each run of a
// step, runSteps reads whether the app has ended, see [stepsRun.readAppEnd]: then each step
// left of the pass, and the step that ran unless it succeeded, get the app's end as their
// stop line.
//
// In a pass whose app started, a locked check that failed, see [failedCheck], runs once
// more on the same app, since the first request to an app that just started can be slow. The
// second run's result is the step's, and the step's folder has the second run's files alone.
//
// The results are written to a private folder beside the final one and renamed into place
// once complete, files 0444 and folders 0555: a returned folder has source.json and a
// result.json for every step of both passes. Any other error leaves no folder.
func runSteps(ctx context.Context, s stepsRun) (folder string, stops []stepStop, err error) {
	final := stepResultsDir(s.under, s.number)
	if _, err := os.Lstat(final); !errors.Is(err, fs.ErrNotExist) {
		return "", nil, fmt.Errorf(textStepBug+"the step results folder exists.\nThe folder is %s.", final)
	}
	clonesDir, err := filepath.EvalSymlinks(s.clonesDir)
	if err != nil {
		return "", nil, fmt.Errorf(textStepDisk+"qory found no folder for the step copies.\n%w", err)
	}
	s.outputBytes = new(int64)
	staging, err := os.MkdirTemp(s.under, ".step-results-")
	if err != nil {
		return "", nil, fmt.Errorf(textStepDisk+"qory could not write the step results.\n%w", err)
	}
	defer func() {
		if err != nil {
			_ = runcopy.RemoveFolder(staging)
		}
	}()
	if err := writeStepSource(staging, s.source); err != nil {
		return "", nil, err
	}
	passes := []struct {
		name string
		ids  []string
	}{{passFirst, nil}}
	for _, st := range s.manifest.Steps {
		passes[0].ids = append(passes[0].ids, st.ID)
	}
	if s.manifest.PutBack != nil {
		passes = append(passes, struct {
			name string
			ids  []string
		}{passSecond, s.manifest.PutBack.Steps})
	}
	if s.manifest.Start != nil {
		if err := s.copyRelay(clonesDir); err != nil {
			return "", nil, err
		}
	}
	timeUp := false
	var kept *passInstall
	defer func() { _ = kept.remove() }()
	for _, p := range passes {
		if len(s.manifest.Install) > 0 {
			kept = &passInstall{dir: filepath.Join(clonesDir, p.name+passKeptSuffix)}
		}
		var app passApp
		if s.manifest.Start != nil {
			if app, err = s.startApp(ctx, p.name, p.ids, filepath.Join(staging, p.name), clonesDir); err != nil {
				return "", nil, err
			}
		}
		for i, id := range p.ids {
			step, ok := s.step(id)
			if !ok {
				return "", nil, fmt.Errorf(textStepBug+"put_back.steps has an unknown id.\nThe step is %s.", stepText(id))
			}
			out := filepath.Join(staging, p.name, id)
			if err := os.MkdirAll(out, 0o700); err != nil {
				return "", nil, fmt.Errorf(textStepDisk+"qory could not write the step results.\n%w", err)
			}
			if !timeUp && ctx.Err() != nil {
				if !pastDeadline(ctx) {
					return "", nil, fmt.Errorf("Start the run again: it was cancelled before a step.\nThe step is %s/%s.\n%w",
						p.name, stepText(id), ctx.Err())
				}
				timeUp = true
			}
			var rec stepRecord
			switch {
			case timeUp:
				rec = stoppedRecord(id, p.name, textStepTimeBefore)
			case app.cause != "":
				rec = stoppedRecord(id, p.name, app.cause)
			default:
				copied := *s.outputBytes
				if kept != nil {
					// The second run of the last step starts from the copy too.
					kept.needed = i < len(p.ids)-1 || app.address != "" && stepOfCriterion.MatchString(id)
				}
				if rec, err = s.runOne(ctx, p.name, step, out, clonesDir, app.address, kept); err != nil {
					return "", nil, err
				}
				s.readAppEnd(ctx, &app, &rec)
				if app.address != "" && ctx.Err() == nil && failedCheck(rec) {
					// Only the second run's files stay in out, and only they count in s.outputBytes.
					*s.outputBytes = copied
					if err := emptyStepResults(out); err != nil {
						return "", nil, err
					}
					if rec, err = s.runOne(ctx, p.name, step, out, clonesDir, app.address, kept); err != nil {
						return "", nil, err
					}
					// The app can still be ending when the first run has already failed.
					s.readAppEnd(ctx, &app, &rec)
				}
			}
			if rec.Stop != nil {
				stops = append(stops, stepStop{step: p.name + "/" + id, line: rec.line})
			}
			if err := writeJSONFile(filepath.Join(out, "result.json"), rec); err != nil {
				return "", nil, err
			}
		}
		if s.manifest.Start != nil {
			if err := writeJSONFile(filepath.Join(staging, p.name, "start.json"), app.start); err != nil {
				return "", nil, err
			}
		}
		// After the run's time limit too: the app container goes before the next pass.
		if app.address != "" {
			if err := s.run.RemoveApp(context.WithoutCancel(ctx)); err != nil {
				return "", nil, err
			}
		}
		if err := kept.remove(); err != nil {
			return "", nil, fmt.Errorf(textStepCopyRemove, p.name, "install", err)
		}
	}
	if err := sealStepResults(staging, final); err != nil {
		return "", nil, err
	}
	return final, stops, nil
}

// failedCheck reports whether rec is of a locked check, see [stepOfCriterion], whose command
// ran and ended with an exit status other than 0: not at its time limit, out of memory or
// on a signal.
func failedCheck(rec stepRecord) bool {
	return stepOfCriterion.MatchString(rec.ID) && rec.Exit != nil && *rec.Exit != 0 && !*rec.TimedOut && !rec.OOMKilled
}

// emptyStepResults empties out, the folder of a step's results.
func emptyStepResults(out string) error {
	err := runcopy.RemoveFolder(out)
	if err == nil {
		err = os.Mkdir(out, 0o700)
	}
	if err != nil {
		return fmt.Errorf(textStepDisk+"qory could not write the step results.\n%w", err)
	}
	return nil
}

// pastDeadline reports whether ctx ended because its deadline passed: the run's time
// limit, not a cancel.
func pastDeadline(ctx context.Context) bool {
	return errors.Is(ctx.Err(), context.DeadlineExceeded)
}

// step is the step of s.manifest with id.
func (s stepsRun) step(id string) (stepmanifest.Step, bool) {
	for _, st := range s.manifest.Steps {
		if st.ID == id {
			return st, true
		}
	}
	return stepmanifest.Step{}, false
}

// runOne runs step in pass, writes its log, its Result file and a copy of its output
// folder to out, and returns its result.json. The clone, the step's home folder and its
// output folder are made in clonesDir and removed before runOne returns. address is the
// address of the pass's app, see [passApp], which the step's command reaches on localhost
// through [appInFolder], "" for none. kept is the pass's installation, nil for a manifest
// with no install.
func (s stepsRun) runOne(ctx context.Context, pass string, step stepmanifest.Step, out, clonesDir, address string, kept *passInstall) (rec stepRecord, err error) {
	repo, ok := s.repoDir(step.Repository)
	if !ok {
		return stepRecord{}, fmt.Errorf(textStepBug+"a step has no repository.\nThe repository is %s.", stepText(step.Repository))
	}
	inputs, missing := s.inputMounts()
	if missing != "" {
		return stoppedRecord(step.ID, pass, fmt.Sprintf(textStepInputMissing, stepText(missing))), nil
	}
	var names []string
	if step.Variables {
		var stopLine string
		names, stopLine, err = s.inputVariables()
		if err != nil {
			return stepRecord{}, fmt.Errorf(textStepVariablesRead, pass, stepText(step.ID), err)
		}
		if stopLine != "" {
			return stoppedRecord(step.ID, pass, stopLine), nil
		}
	}
	dir := filepath.Join(clonesDir, pass+"-"+step.ID)
	if kept != nil {
		// One path for every step of the pass: an install can write the path of its folder.
		dir = filepath.Join(clonesDir, pass+passCloneSuffix)
	}
	// The home folder lies beside the clone: a step id has no dot, so no clone has its name.
	// qory writes nothing to it but a copy of the kept one, and follows no link in it.
	home := dir + stepHomeSuffix
	copied := kept != nil && kept.done
	clone, err := s.makeClone(ctx, pass, step.ID, dir, home, kept)
	var stop *stepclone.Stop
	if errors.As(err, &stop) {
		return stoppedRecord(step.ID, pass, stop.Line), nil
	}
	// The clone's git calls run on ctx: a time limit that passes during them fails the clone
	// with ctx's cause. Only an error that is ctx's is a time stop; any other error, such as
	// a changed git source, stays an error.
	if err != nil && pastDeadline(ctx) && (errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Cause(ctx))) {
		return stoppedRecord(step.ID, pass, textStepTimeBefore), nil
	}
	if err != nil {
		return stepRecord{}, err
	}
	// The output folder lies beside the clone as the home folder does, and qory reads it only
	// through [copyStepOutput].
	output := dir + stepOutputSuffix
	defer func() {
		if rmErr := runcopy.RemoveFolder(clone.Dir); rmErr != nil && err == nil {
			err = fmt.Errorf(textStepCopyRemove, pass, stepText(step.ID), rmErr)
		}
		if rmErr := runcopy.RemoveFolder(home); rmErr != nil && err == nil {
			err = fmt.Errorf(textStepHomeRemove, pass, stepText(step.ID), rmErr)
		}
		if rmErr := runcopy.RemoveFolder(output); rmErr != nil && err == nil {
			err = fmt.Errorf(textStepOutputRemove, pass, stepText(step.ID), rmErr)
		}
	}()
	if !copied {
		if err := os.Mkdir(home, 0o700); err != nil {
			return stepRecord{}, fmt.Errorf(textStepHomeMake, pass, stepText(step.ID), err)
		}
	}
	if err := os.Mkdir(output, 0o700); err != nil {
		return stepRecord{}, fmt.Errorf(textStepOutputMake, pass, stepText(step.ID), err)
	}
	// shortcut: the before hashes are not compared with each file's blob id at the commit,
	// so a checkout filter that rewrites a locked file goes unseen until the harness compares
	// the hash with the lock; replace if a filter in a change must stop the step itself.
	var before []string
	installs, failed := []installRecord{}, false
	if kept == nil {
		before, err = s.hashPlaces(clone.Dir, step.ReadOnly)
	} else {
		var stopLine string
		failed, stopLine, err = s.install(ctx, pass, home, out, kept)
		if stopLine != "" {
			return stoppedRecord(step.ID, pass, stopLine), nil
		}
		before, installs = kept.before[step.ID], kept.ran
	}
	if err != nil {
		return stepRecord{}, err
	}
	rec = stepRecord{ID: step.ID, Pass: pass, State: "ran", Install: installs,
		ReadOnly: make([]stepPlaceHash, len(step.ReadOnly))}
	if !failed {
		command := inFolder(repo, step.Command)
		if address != "" {
			command = s.appCommand(repo, step.Command, address)
		}
		command[2] = s.stepExports() + command[2]
		spec := s.stepSpec(pass+"/"+step.ID, command, clone, home, step.Minutes)
		spec.Mounts = append(append(spec.Mounts, wall.Mount{Path: output, Target: stepOutput}), inputs...)
		if address != "" {
			spec.Mounts = append(spec.Mounts, wall.Mount{Path: filepath.Join(clonesDir, stepRelayFile), Target: stepRelay, ReadOnly: true})
		}
		if step.Harness {
			bindHarness(&spec, s.spec.HarnessHome)
		}
		if spec.Env, err = s.stepEnv(names); err != nil {
			return stepRecord{}, err
		}
		res, runErr := s.run.RunStep(ctx, spec)
		if res != nil {
			if err := writeStepLog(filepath.Join(out, "log"), res.Output, res.OutputCut, textStepLogCut); err != nil {
				return stepRecord{}, err
			}
		}
		if runErr != nil {
			line, err := timeStop(ctx, res, runErr, len(installs) > 0 && !copied)
			if err != nil {
				return stepRecord{}, err
			}
			return stoppedRecord(step.ID, pass, line), nil
		}
		if res == nil {
			return stepRecord{}, errors.New(textStepBug + "a step ended with no result.")
		}
		rec.Exit, rec.Signal, rec.MS = ended(res)
		rec.TimedOut, rec.OOMKilled = &res.TimedOut, res.OOMKilled
		if res.TimedOut {
			limit := limitMinutes
			rec.Limit = &limit
		}
	}
	after, err := s.hashPlaces(clone.Dir, step.ReadOnly)
	if err != nil {
		return stepRecord{}, err
	}
	for i, p := range step.ReadOnly {
		rec.ReadOnly[i] = stepPlaceHash{Repository: p.Repository, Path: p.Path, Before: before[i], After: after[i]}
	}
	if !failed {
		file, err := copyResultFile(clone.Dir, repo, step.ResultFile, filepath.Join(out, "result"))
		if err != nil {
			return stepRecord{}, err
		}
		rec.ResultFile = &file
		limit, overLine := maxStepOutput, textOutputStep
		if left := maxRunOutput - *s.outputBytes; left < limit {
			limit, overLine = left, textOutputRun
		}
		n, refused, err := copyStepOutput(output, filepath.Join(out, "output"), limit, overLine)
		if err != nil {
			return stepRecord{}, fmt.Errorf(textStepOutputCopy, pass, stepText(step.ID), err)
		}
		if refused != "" {
			rec.OutputRefused = &refused
		}
		*s.outputBytes += n
	}
	return rec, nil
}

// errOutputRefused ends the walk of [copyStepOutput] at an entry that it refuses, with the
// refusal in refused.
var errOutputRefused = errors.New("refused")

// copyStepOutput copies src, the output folder of a step's command, to dst, a new folder,
// and returns how many bytes it copied. It copies folders and regular files alone, and at
// most limit bytes. An entry of another type, a link or one that cannot be read gives
// [textOutputType], and more than limit bytes overLine, in refused; dst is then removed
// and n is 0. An error is one of this machine, which runOne wraps in [textStepOutputCopy].
func copyStepOutput(src, dst string, limit int64, overLine string) (n int64, refused string, err error) {
	root, err := os.OpenRoot(src)
	if err != nil {
		return 0, "", err
	}
	defer root.Close()
	refuse := func(line string) error {
		refused = line
		return errOutputRefused
	}
	err = fs.WalkDir(root.FS(), ".", func(rel string, d fs.DirEntry, walkErr error) error {
		target := filepath.Join(dst, filepath.FromSlash(rel))
		switch {
		case walkErr != nil:
			return refuse(textOutputType)
		case d.IsDir():
			return os.Mkdir(target, 0o700)
		case !d.Type().IsRegular():
			return refuse(textOutputType)
		}
		f, problem := openRegular(root, rel)
		if problem != fileFound {
			return refuse(textOutputType)
		}
		defer f.Close()
		w, err := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err != nil {
			return err
		}
		copied, err := io.Copy(w, io.LimitReader(f, limit-n+1))
		n += copied
		if closeErr := w.Close(); err == nil {
			err = closeErr
		}
		if err != nil {
			return err
		}
		if n > limit {
			return refuse(overLine)
		}
		return nil
	})
	if err != nil {
		if rmErr := runcopy.RemoveFolder(dst); rmErr != nil {
			return 0, "", rmErr
		}
		if refused != "" {
			return 0, refused, nil
		}
		return 0, "", err
	}
	return n, "", nil
}

// stepHome is where every step container has the home folder of its step, and the HOME
// that [inFolder] sets for each install and each command. The path is the same in every
// step and every run, so a path that an install records is the same in the step's command.
// It is a path of qory, not the home that the image has for the container's user: a bind
// over that home would hide the image's files in it.
const stepHome = "/home/qory-step"

// stepHomeSuffix is the end of the name of a step's home folder, after the name of the
// step's clone, in the clones' folder.
const stepHomeSuffix = ".home"

// stepShmSize is the size of /dev/shm in each step container when the session's limits set
// none: a headless browser needs more than the engine's 64 MiB.
const stepShmSize = "1g"

// stepSpec is the step container named "step <what>", which runs command in clone, with
// the clone's binds and home, the step's home folder, writable at [stepHome], for at most
// minutes, with the Forager files, the written places and the limits of s, and
// [stepShmSize] when the limits set no ShmSize.
func (s stepsRun) stepSpec(what string, command []string, clone *stepclone.Clone, home string, minutes int) session.StepSpec {
	// The home folder is never trusted, and it gives the scripts of the change no new power:
	// an install already writes the clone that the step's command runs from. qory writes the
	// install record and result.json outside the containers, and copies the Result file from
	// the clone alone.
	mounts := append(slices.Clone(clone.Binds), wall.Mount{Path: home, Target: stepHome})
	limits := s.limits
	if limits.ShmSize == "" {
		limits.ShmSize = stepShmSize
	}
	return session.StepSpec{
		Name:         "step " + what,
		Command:      command,
		Dir:          clone.Dir,
		Mounts:       mounts,
		Timeout:      time.Duration(minutes) * time.Minute,
		ForagerFiles: s.foragerFiles,
		Written:      s.written,
		Limits:       limits,
	}
}

// stepHarnessHome is where the image resolver, and the command of a step with harness, has
// the composed harness home, read-only.
const stepHarnessHome = "/opt/qory/harness"

// bindHarness binds the composed harness home at harnessHome read-only at
// [stepHarnessHome] in spec, and sets spec's HarnessHome to it, so that Forager masks its
// text in the step's output when the harness is hidden.
func bindHarness(spec *session.StepSpec, harnessHome string) {
	spec.Mounts = append(spec.Mounts, wall.Mount{Path: harnessHome, Target: stepHarnessHome, ReadOnly: true})
	spec.HarnessHome = harnessHome
}

// inputMounts are the read-only mounts of the folder of each type of the manifest's inputs
// in s.snapshot, at [stepInputs]/<type>; missing is the first type that the snapshot has no
// folder of, "" for none.
func (s stepsRun) inputMounts() (mounts []wall.Mount, missing string) {
	for _, t := range s.manifest.Inputs {
		dir := filepath.Join(s.snapshot, t)
		if info, err := os.Lstat(dir); err != nil || !info.IsDir() {
			return nil, t
		}
		mounts = append(mounts, wall.Mount{Path: dir, Target: path.Join(stepInputs, t), ReadOnly: true})
	}
	return mounts, ""
}

// inputVariables is the names, each once, that the top-level variables of each JSON file
// directly in a version folder of the manifest's inputs in s.snapshot lists, the folder of
// <type>/<name>/v<n>/ that the command of a step has at [stepInputs]. A file that is not a
// JSON object, or that has no variables, lists none. stopLine is [textStepVariables] of the
// first file whose variables is not an array of variable names, or that makes the names more
// than [maxStepVariables], "" for none.
func (s stepsRun) inputVariables() (names []string, stopLine string, err error) {
	for _, t := range s.manifest.Inputs {
		named, err := os.ReadDir(filepath.Join(s.snapshot, t))
		if err != nil {
			return nil, "", err
		}
		for _, name := range named {
			if !name.IsDir() {
				continue
			}
			versions, err := os.ReadDir(filepath.Join(s.snapshot, t, name.Name()))
			if err != nil {
				return nil, "", err
			}
			for _, v := range versions {
				if !v.IsDir() {
					continue
				}
				dir := filepath.Join(s.snapshot, t, name.Name(), v.Name())
				files, err := os.ReadDir(dir)
				if err != nil {
					return nil, "", err
				}
				for _, f := range files {
					if !f.Type().IsRegular() || filepath.Ext(f.Name()) != ".json" {
						continue
					}
					data, err := os.ReadFile(filepath.Join(dir, f.Name()))
					if err != nil {
						return nil, "", err
					}
					listed, ok := listedVariables(data)
					if ok {
						for _, n := range listed {
							if !slices.Contains(names, n) {
								names = append(names, n)
							}
						}
					}
					if !ok || len(names) > maxStepVariables {
						file := sourcetext.Escape(path.Join(t, name.Name(), v.Name(), f.Name()))
						return nil, fmt.Sprintf(textStepVariables, file), nil
					}
				}
			}
		}
	}
	return names, "", nil
}

// listedVariables is the top-level variables of data, a JSON file, nil for a file that is
// not a JSON object or has no variables; ok is false when variables is not an array of
// variable names.
func listedVariables(data []byte) (names []string, ok bool) {
	var doc map[string]json.RawMessage
	if json.Unmarshal(data, &doc) != nil {
		return nil, true
	}
	raw, found := doc["variables"]
	if !found {
		return nil, true
	}
	var list []json.RawMessage
	if json.Unmarshal(raw, &list) != nil || list == nil {
		return nil, false
	}
	for _, item := range list {
		var n string
		if json.Unmarshal(item, &n) != nil || !stepVariableName.MatchString(n) {
			return nil, false
		}
		names = append(names, n)
	}
	return names, true
}

// stepEnv is each entry NAME=value of the session's SetupEnv whose name is one of names,
// nil for no names. A name that SetupEnv lacks is left out. Forager masks each value in the
// step's lines and output, and refuses an entry that it cannot pass.
func (s stepsRun) stepEnv(names []string) ([]string, error) {
	if len(names) == 0 {
		return nil, nil
	}
	setup, err := s.run.SetupEnv(s.spec)
	if err != nil {
		return nil, err
	}
	var env []string
	for _, e := range setup {
		if n, _, _ := strings.Cut(e, "="); slices.Contains(names, n) {
			env = append(env, e)
		}
	}
	return env, nil
}

// stepExports is the shell text before the command of each step, which sets the variables
// of the step's folders: [envStepOutput], and [envStepInputs] when the manifest has inputs.
func (s stepsRun) stepExports() string {
	vars := envStepOutput + "=" + stepOutput
	if len(s.manifest.Inputs) > 0 {
		vars += " " + envStepInputs + "=" + stepInputs
	}
	return "export " + vars + " && "
}

// installInFolder is the shell text of every install and every step: it sets HOME to $1,
// enters the folder $2 and runs the command $3 there, so none of the three is part of the
// shell text. The shell sets HOME, so the command and each process that it starts get
// it. The "./" keeps cd from reading a folder named - as
// $OLDPWD, and from searching $CDPATH.
const installInFolder = `export HOME="$1" && cd -- "./$2" && exec /bin/sh -c "$3"`

// inFolder is the command of a step container that runs command with /bin/sh -c in repo,
// a repository's folder in the clone, "." for the run's repository at the clone's top,
// with HOME set to [stepHome], through [installInFolder]. The container's Dir stays the
// clone's top, which Forager checks the binds against.
func inFolder(repo, command string) []string {
	return []string{"/bin/sh", "-c", installInFolder, "sh", stepHome, repo, command}
}

// runInstalls runs the manifest's installs in order in clone, the clone of pass, each with
// /bin/sh -c in its repository's folder, in a step container with the clone's binds, home,
// the home folder, and the install's minutes. It writes their output, at most 1 MiB, to
// install.log in out, and returns the record of each install that ran. failed is true when
// the last of them exited other than 0, ended on a signal or ran past its minutes; the
// later installs do not run then. stopLine is the time stop when the run's time limit
// ended an install, which then has no record.
func (s stepsRun) runInstalls(ctx context.Context, pass string, clone *stepclone.Clone, home, out string) (ran []installRecord, failed bool, stopLine string, err error) {
	ran = []installRecord{}
	var log []byte
	logged, cut := false, false
	defer func() {
		if logged && err == nil {
			err = writeStepLog(filepath.Join(out, "install.log"), log, cut, textInstallLogCut)
		}
	}()
	for i, in := range s.manifest.Install {
		repo, ok := s.repoDir(in.Repository)
		if !ok {
			return nil, false, "", fmt.Errorf(textStepBug+"an install has no repository.\nThe repository is %s.", stepText(in.Repository))
		}
		res, runErr := s.run.RunStep(ctx, s.stepSpec(fmt.Sprintf("%s, install[%d]", pass, i), inFolder(repo, in.Command), clone, home, in.Minutes))
		if res != nil {
			logged = true
			room := maxInstallLog - len(log)
			if len(res.Output) > room {
				log, cut = append(log, res.Output[:room]...), true
			} else {
				log, cut = append(log, res.Output...), cut || res.OutputCut
			}
		}
		if runErr != nil {
			line, err := timeStop(ctx, res, runErr, len(ran) > 0)
			return nil, false, line, err
		}
		if res == nil {
			return nil, false, "", errors.New(textStepBug + "an install ended with no result.")
		}
		exit, signal, ms := ended(res)
		ran = append(ran, installRecord{Repository: in.Repository, Exit: exit, Signal: signal, TimedOut: res.TimedOut, MS: *ms})
		if res.TimedOut || res.Signal > 0 || res.ExitCode != 0 {
			return ran, true, "", nil
		}
	}
	return ran, false, "", nil
}

// maxInstallLog is the most bytes of the installs' output that install.log has, as a
// step's log has at most 1 MiB of the step's output.
const maxInstallLog = 1 << 20

// stepOutOfDisk is Forager's error for a step container that it stopped for disk space.
type stepOutOfDisk struct{ err error }

func (e *stepOutOfDisk) Error() string { return e.err.Error() }

func (e *stepOutOfDisk) Unwrap() error { return e.err }

// EndCode is step_out_of_disk.
func (e *stepOutOfDisk) EndCode() contracts.EndCode { return contracts.EndCodeStepOutOfDisk }

// timeStop returns the stop line of a step container that RunStep ended with runErr and
// res: the time stop once the run's time limit has passed, else runErr, as a
// [*stepOutOfDisk] when Forager stopped the container for disk space. begun is true when an
// install of the step ended before this container: the step has started then, even when
// this container did not.
func timeStop(ctx context.Context, res *session.StepResult, runErr error, begun bool) (string, error) {
	switch {
	// A kept container may still run and write the clone: that is never a time stop.
	case errors.Is(runErr, wall.ErrContainerKept):
		return "", runErr
	case !pastDeadline(ctx):
		if res != nil && res.OutOfDisk {
			return "", &stepOutOfDisk{runErr}
		}
		return "", runErr
	case res == nil && !begun:
		return textStepTimeBefore, nil
	}
	return textStepTimeDuring, nil
}

// ended is how the command of res ended, as result.json has it: its exit status or signal,
// and how many milliseconds it ran.
func ended(res *session.StepResult) (exit, signal *int, ms *int64) {
	// shortcut: Forager reports an exit status of 129-192 as signal N = status-128, and
	// StepResult cannot tell the two apart, so such an exit is written as a signal; replace
	// when StepResult tells a command's exit status from a signal.
	exit, signal = exitOrSignal(res.ExitCode, res.Signal)
	n := max(res.Ended.Sub(res.Started).Milliseconds(), 0)
	return exit, signal, &n
}

// exitOrSignal is code and signal, as Forager reports how a command ended, as a record has
// them: one of the two, the other nil.
func exitOrSignal(code, signal int) (*int, *int) {
	switch {
	case signal > 0:
		return nil, &signal
	case code >= 0:
		return &code, nil
	}
	return nil, nil
}

// stoppedRecord is the result.json of a step that did not run, that qory stopped, or that
// failed when the app of its pass had ended, with line, its stop line.
// result.json gets only the first line, which the session reads; the rest, such as a path
// of this machine, is for the run's output.
func stoppedRecord(id, pass, line string) stepRecord {
	first, _, _ := strings.Cut(line, "\n")
	return stepRecord{ID: id, Pass: pass, State: "stopped", Stop: &first, line: line, TimedOut: new(bool),
		Install: []installRecord{}, ReadOnly: []stepPlaceHash{}, ResultFile: &stepResultFile{}}
}

// writeStepLog writes data, output that the run's masker replaced the secrets in, to file,
// with cutLine as its last line when cut is true: the commands wrote more.
func writeStepLog(file string, data []byte, cut bool, cutLine string) error {
	if cut {
		if len(data) > 0 && data[len(data)-1] != '\n' {
			data = append(data[:len(data):len(data)], '\n')
		}
		data = append(data[:len(data):len(data)], cutLine+"\n"...)
	}
	if err := os.WriteFile(file, data, 0o600); err != nil {
		return fmt.Errorf(textStepDisk+"qory could not write the log of a step.\n%w", err)
	}
	return nil
}

// hashPlaces is the SHA-256 of each of places in the clone at dir, by [placeHash].
func (s stepsRun) hashPlaces(dir string, places []stepmanifest.Place) ([]string, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, fmt.Errorf(textStepDisk+"qory could not open the copy of a step.\n%w", err)
	}
	defer root.Close()
	out := make([]string, len(places))
	for i, p := range places {
		repo, ok := s.repoDir(p.Repository)
		if !ok {
			return nil, fmt.Errorf(textStepBug+"a read_only path has no repository.\nThe repository is %s.", stepText(p.Repository))
		}
		out[i] = placeHash(root, path.Join(repo, p.Path))
	}
	return out, nil
}

// repoDir is the folder in a clone of the repository with name, "" for the run's.
func (s stepsRun) repoDir(name string) (string, bool) {
	for _, r := range s.repos {
		if name == "" && r.Dir == "." || name != "" && r.Name == name {
			return r.Dir, true
		}
	}
	return "", false
}

// placeHash is the SHA-256 of the raw bytes of the regular file at rel in root, with no
// filter, and "" when rel is missing, is no regular file, has a link on its way, cannot be
// read, or has more than [maxPlaceBytes]. The harness reports a place with "" as changed.
// The cap bounds the read, so it takes no ctx: a time limit that passes during it must not
// give each file "", which the harness would blame on the change.
//
// shortcut: a folder place gets "" like any other place that is no regular file, so the
// harness fails it closed; replace when the manifest check refuses a folder place.
func placeHash(root *os.Root, rel string) string {
	f, problem := openRegular(root, rel)
	if problem != fileFound {
		return ""
	}
	defer f.Close()
	if info, err := f.Stat(); err != nil || info.Size() > maxPlaceBytes {
		return ""
	}
	h := sha256.New()
	n, err := io.Copy(h, io.LimitReader(f, maxPlaceBytes+1))
	if err != nil || n > maxPlaceBytes {
		return ""
	}
	return hex.EncodeToString(h.Sum(nil))
}

// fileProblem is what [openRegular] found at a path.
type fileProblem int

const (
	fileFound fileProblem = iota
	fileMissing
	fileLink
	fileNotRegular
	fileUnread
)

// openRegular opens the regular file at rel, a slash-separated path in root, for reading,
// or returns what it found instead. Every name on the way is read with Lstat first: a link
// at any of them is fileLink, since os.Root follows a link that stays in root. A pipe is
// never opened, so the read cannot block.
func openRegular(root *os.Root, rel string) (*os.File, fileProblem) {
	names := strings.Split(path.Clean(rel), "/")
	var info fs.FileInfo
	for i := range names {
		at := filepath.FromSlash(path.Join(names[:i+1]...))
		fi, err := root.Lstat(at)
		switch {
		// ENOTDIR comes only from a name made a file between two Lstat calls: no test can
		// make it in between.
		case errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR):
			return nil, fileMissing
		case err != nil:
			return nil, fileUnread
		case fi.Mode()&fs.ModeSymlink != 0:
			return nil, fileLink
		case i < len(names)-1 && !fi.IsDir():
			return nil, fileMissing
		}
		info = fi
	}
	if !info.Mode().IsRegular() {
		return nil, fileNotRegular
	}
	f, err := root.OpenFile(filepath.FromSlash(rel), os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, fileUnread
	}
	// A file swapped between the Lstat and the open is not the one checked; no test can
	// swap it in between.
	if opened, err := f.Stat(); err != nil || !os.SameFile(info, opened) {
		f.Close()
		return nil, fileUnread
	}
	return f, fileFound
}

// copyResultFile copies the step's Result file, at rel in repo, the folder of the step's
// repository in the clone at dir, to dst, a new file, and returns what result.json has of
// it. A missing file is not present. A path that leads out of repo, a link on its way from
// dir, the folder of repo too, a file of another type, one of more than [maxResultBytes]
// and one that cannot be read are refused with a line, fix first, and dst is not written.
func copyResultFile(dir, repo, rel, dst string) (stepResultFile, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return stepResultFile{}, fmt.Errorf(textStepDisk+"qory could not open the copy of a step.\n%w", err)
	}
	defer root.Close()
	refuse := func(format string, present bool) (stepResultFile, error) {
		line := fmt.Sprintf(format, stepText(rel))
		return stepResultFile{Present: present, Refused: &line}, nil
	}
	// The manifest's schema refuses a .. name; this check keeps a path that the schema did
	// not read, such as a test's, from reaching a file of the clone outside repo.
	if !filepath.IsLocal(filepath.FromSlash(rel)) {
		return refuse(textResultOut, false)
	}
	f, problem := openRegular(root, path.Join(repo, rel))
	switch problem {
	case fileMissing:
		return stepResultFile{}, nil
	case fileLink:
		return refuse(textResultLink, true)
	case fileNotRegular:
		return refuse(textResultType, true)
	case fileUnread:
		return refuse(textResultUnread, true)
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxResultBytes+1))
	if err != nil {
		return refuse(textResultUnread, true)
	}
	if len(data) > maxResultBytes {
		return refuse(textResultSize, true)
	}
	if err := os.WriteFile(dst, data, 0o600); err != nil {
		return stepResultFile{}, fmt.Errorf(textStepDisk+"qory could not copy a step's Result file.\n%w", err)
	}
	sum := sha256.Sum256(data)
	hash := hex.EncodeToString(sum[:])
	return stepResultFile{Present: true, SHA256: &hash}, nil
}

// maxStepText is the most characters of an id or a path that a line of the steps prints.
const maxStepText = 30

// stepText is text as a line of the steps prints it: each character that a line does not
// show written as <U+XXXX> by [sourcetext.Escape], then cut to [maxStepText] characters
// with … after what is cut, so a line stays short however many characters are hidden.
func stepText(text string) string {
	text = sourcetext.Escape(text)
	if r := []rune(text); len(r) > maxStepText {
		text = string(r[:maxStepText]) + "…"
	}
	return text
}
