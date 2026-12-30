package cmd

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"github.com/qoryai/qory/internal/stepclone"
	"github.com/qoryai/qory/internal/stepmanifest"
)

// stepvolumeClonesDir is the value that qory run gives stepClonesDirOf, kept before init
// replaces it.
var stepvolumeClonesDir = stepClonesDirOf

// stepcloneClones is the value that qory run gives newStepClones, kept before a test
// replaces it.
var stepcloneClones = newStepClones

// No test of cmd attaches a disk image for the step clones: they stay in the run's
// folder, unless a test sets [SetStepClonesDir].
func init() {
	stepClonesDirOf = func(_ context.Context, dir string, _ stepClones) (string, func() error) {
		return dir, func() error { return nil }
	}
}

// StepClonesDirCall is one call of the step clones' folder that [SetStepClonesDir] saw:
// the default folder, and whether the call's context had a deadline.
type StepClonesDirCall struct {
	Dir      string
	Deadline bool
}

// SetStepClonesDir makes folder the folder of the step clones, as a disk image's folder
// is, with done as what removes it, and returns each call it saw and what restores the
// default of the tests.
func SetStepClonesDir(folder string, done func() error) (calls *[]StepClonesDirCall, restore func()) {
	old := stepClonesDirOf
	calls = new([]StepClonesDirCall)
	stepClonesDirOf = func(ctx context.Context, dir string, _ stepClones) (string, func() error) {
		_, deadline := ctx.Deadline()
		*calls = append(*calls, StepClonesDirCall{Dir: dir, Deadline: deadline})
		return folder, done
	}
	return calls, func() { stepClonesDirOf = old }
}

// SetPlainStepClones makes each step's clone a plain checkout of each repository's commit
// from its private git source, with no bind and none of stepclone's checks, and returns
// what restores [stepclone.New]. A session-loop test runs it: its temporary folder may lie
// on a volume that ignores letter case, where stepclone makes no clone. The tests of
// internal/stepclone cover the clones themselves.
func SetPlainStepClones() (restore func()) {
	old := newStepClones
	newStepClones = func(m *stepmanifest.Manifest, repos []stepclone.Repository) (stepClones, error) {
		return plainClones{m, repos}, nil
	}
	return func() { newStepClones = old }
}

// SetStepRepositories calls see with the repositories that the run gives the clones of the
// steps, before it makes the clones, and returns what restores the clones that the test had.
func SetStepRepositories(see func([]stepclone.Repository)) (restore func()) {
	old := newStepClones
	newStepClones = func(m *stepmanifest.Manifest, repos []stepclone.Repository) (stepClones, error) {
		see(repos)
		return old(m, repos)
	}
	return func() { newStepClones = old }
}

// SetStepcloneClones makes each step's clone with [stepclone.New], as qory run does, and
// returns what restores the clones that the test had. Its temporary folder must be on a
// disk that tells letter case apart, or stepclone makes no clone.
func SetStepcloneClones() (restore func()) {
	old := newStepClones
	newStepClones = stepcloneClones
	return func() { newStepClones = old }
}

// SetStepsTook makes the steps before session 1 take d, and returns what restores the clock.
func SetStepsTook(d time.Duration) (restore func()) {
	old := stepsSince
	stepsSince = func(time.Time) time.Duration { return d }
	return func() { stepsSince = old }
}

// SetStepCloneStop makes each step's clone stop with line, as stepclone stops a clone it
// cannot make, and returns what restores [stepclone.New].
func SetStepCloneStop(line string) (restore func()) {
	old := newStepClones
	newStepClones = func(_ *stepmanifest.Manifest, _ []stepclone.Repository) (stepClones, error) {
		return stopClones(line), nil
	}
	return func() { newStepClones = old }
}

// stopClones are the clones of [SetStepCloneStop].
type stopClones string

func (s stopClones) First(context.Context, string, string) (*stepclone.Clone, error) {
	return nil, &stepclone.Stop{Line: string(s)}
}

func (s stopClones) Second(context.Context, string, string) (*stepclone.Clone, error) {
	return nil, &stepclone.Stop{Line: string(s)}
}

func (s stopClones) Pass(context.Context, string, bool) (*stepclone.PassClone, error) {
	return nil, &stepclone.Stop{Line: string(s)}
}

func (s stopClones) AppCopy(context.Context, string, bool, []string) (*stepclone.Clone, error) {
	return nil, &stepclone.Stop{Line: string(s)}
}

func (stopClones) SetCaseCause(string) {}

// plainClones are the clones of [SetPlainStepClones].
type plainClones struct {
	m     *stepmanifest.Manifest
	repos []stepclone.Repository
}

func (p plainClones) First(ctx context.Context, _, dir string) (*stepclone.Clone, error) {
	return p.make(ctx, dir)
}

func (p plainClones) Second(ctx context.Context, _, dir string) (*stepclone.Clone, error) {
	return p.make(ctx, dir)
}

func (p plainClones) Pass(ctx context.Context, dir string, _ bool) (*stepclone.PassClone, error) {
	c, err := p.make(ctx, dir)
	if err != nil {
		return nil, err
	}
	out := &stepclone.PassClone{Clone: c, Steps: map[string]stepclone.PassStep{}}
	for _, s := range p.m.Steps {
		out.Steps[s.ID] = stepclone.PassStep{Clone: c}
	}
	return out, nil
}

// AppCopy is a plain checkout too, for the first pass and the second, with no check of
// avoid.
func (p plainClones) AppCopy(ctx context.Context, dir string, _ bool, _ []string) (*stepclone.Clone, error) {
	return p.make(ctx, dir)
}

func (plainClones) SetCaseCause(string) {}

// make checks out each repository's commit into its folder in dir, with an index file
// beside dir, so the git source stays as it is.
func (p plainClones) make(ctx context.Context, dir string) (*stepclone.Clone, error) {
	if err := os.Mkdir(dir, 0o755); err != nil {
		return nil, err
	}
	for i, r := range p.repos {
		work := filepath.Join(dir, filepath.FromSlash(r.Dir))
		if err := os.MkdirAll(work, 0o755); err != nil {
			return nil, err
		}
		c := exec.CommandContext(ctx, "git", "--git-dir="+r.Source, "--work-tree="+work, "checkout", "--quiet", "-f", r.Commit, "--", ".")
		c.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_TERMINAL_PROMPT=0",
			fmt.Sprintf("GIT_INDEX_FILE=%s.index-%d", dir, i))
		if out, err := c.CombinedOutput(); err != nil {
			return nil, fmt.Errorf("git checkout of %s: %w\n%s", r.Name, err, out)
		}
	}
	return &stepclone.Clone{Dir: dir}, nil
}

// SetHistoryFetch makes each fetch of the history below a checkout's head add step
// commits, up to limit in all, and returns what restores the defaults.
func SetHistoryFetch(step, limit int) (restore func()) {
	oldStep, oldLimit := historyStep, historyLimit
	historyStep, historyLimit = step, limit
	return func() { historyStep, historyLimit = oldStep, oldLimit }
}
