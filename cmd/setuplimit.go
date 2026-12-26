package cmd

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/qoryai/qory/internal/render"
	"github.com/qoryai/qory/internal/runtimeinstall"
)

// setupLimit is how long the setup of a run may take: every step from the run's open to
// its agent's start, such as the fetch of its repositories, the compose, the install of
// its runtime, the copy, the fetch of its image and the setup commands. It is fixed, and
// no setting changes it. The steps before session 1, and the fetch and the build of a run
// that builds its image, do not count in it: each has a separate limit. Session 1's time
// limit counts from the agent's start, see [sessionDeadline], so the setup's time is not
// in it.
const setupLimit = 30 * time.Minute

// setupBound is [setupLimit]; a test sets a shorter one.
var setupBound = setupLimit

// prepStep is a step of a run's setup, as the line of a setup past [setupLimit] names it.
type prepStep int

// The steps of a run's setup, in the order they run.
const (
	stepNone prepStep = iota
	stepBranchRead
	stepFetch
	stepBuildFetch
	stepCompose
	stepBuild
	stepInstall
	stepPushChecks
	stepSwitch
	stepCopy
	stepWalledHome
	stepImage
	stepStartHooks
	stepSetupCommands
	stepSetupRemoval
	stepSetupRecord
	stepReviewCopy
	stepStepSources
)

// setupSteps has each step's name in the line of a setup past its limit, and the fix that
// is line 1 of that line for a run that is not dispatched. Line 1 has at most 100
// characters with "✗ " or "qory run: ". limited is set for a step that has a separate
// limit and does not count in [setupLimit]: what the line says may take that limit.
// {runtime} stands for the title of the session's runtime, such as Codex.
var setupSteps = map[prepStep]struct{ name, fix, limited string }{
	stepNone:          {name: "the start of its setup", fix: "start the run again"},
	stepBranchRead:    {name: "the read of the work item", fix: "check this machine's connection to the gateway, then start the run again"},
	stepFetch:         {name: "the fetch of the run's repositories", fix: "check the gateway's connection to the repositories' host, then start the run again"},
	stepBuildFetch:    {name: "the fetch of the target's default branch for the build", fix: "check the gateway's connection to the repositories' host, then start the run again", limited: "the fetch for the build"},
	stepCompose:       {name: "the compose of the harness", fix: "check the connection to the harness's git hosts, or use fewer or smaller modules"},
	stepBuild:         {name: "the build of the environment image", fix: "make the build of the target's devcontainer faster, then start the run again", limited: "the build"},
	stepInstall:       {name: "the install of the runtime", fix: "set pool.registry in forager.yaml to a runtime cache, then start the run again"},
	stepPushChecks:    {name: "the load of the push checks", fix: "check that this machine's container engine responds, then start the run again"},
	stepSwitch:        {name: "the switch to the work item's branch", fix: "check the disk that holds the checkout, then start the run again"},
	stepCopy:          {name: "the copy of the checkout", fix: "make the checkout smaller, with less history, Git LFS content and .qory/artifacts"},
	stepWalledHome:    {name: "the write of the {runtime} home", fix: "check your cache directory's disk, or use fewer or smaller {runtime} skills, rules and agents"},
	stepImage:         {name: "the fetch of the run's image", fix: "pull the run's image on this machine before the run, or start fewer runs at once"},
	stepStartHooks:    {name: "the hooks at session 1's start", fix: "give the hooks at the start of session 1 shorter limits, then start the run again"},
	stepSetupCommands: {name: "the setup commands", fix: "move slow work of the lifecycle commands in devcontainer.json into the run's image"},
	stepSetupRemoval:  {name: "the removal of the setup container", fix: "check that this machine's container engine responds, then start the run again"},
	stepSetupRecord:   {name: "the record of what the setup changed", fix: "make the setup commands change fewer files in the checkout, then start the run again"},
	stepReviewCopy:    {name: "the copy of the pushed commit for the reviewers", fix: "make the pushed commit smaller, with fewer or smaller files"},
	stepStepSources:   {name: "the copy of the commits for the steps", fix: "check the gateway's connection to the repositories' host, then start the run again"},
}

// installs reports whether the run's install step installs runtime, see [installRuntime].
func installs(runtime string) bool {
	return installRuntimes && slices.Contains(runtimeinstall.Runtimes(), runtime)
}

// setupPassed is the error of a run whose setup passed its limit, limit, in step, before
// runtime, "" when it is not known yet, started. Line 1 is the step's fix, and the cause
// names the step and then the runtime and the limit on the two lines after it, which
// [ui.UI.Fail] indents; for a step with a separate limit, limit is that limit, and the
// last line names the step's part in place of the runtime. A dispatched run shows the
// cause alone, see [causeOnly]. The cause's first line has no runtime's name, so its
// length does not depend on one.
func setupPassed(step prepStep, runtime string, limit time.Duration, dispatched bool) error {
	return setupPassedAs(step, setupSteps[step].limited, runtime, limit, dispatched)
}

// setupPassedAs is [setupPassed] with limited, "" for none, as what the last line says
// may take limit in place of the step's.
func setupPassedAs(step prepStep, limited, runtime string, limit time.Duration, dispatched bool) error {
	s := setupSteps[step]
	if rt, err := render.Lookup(runtime); err == nil {
		title := strings.NewReplacer("{runtime}", runtimeTitle(rt))
		s.name, s.fix = title.Replace(s.name), title.Replace(s.fix)
	}
	cause := fmt.Sprintf("the run was cancelled during %s:\nthe steps before %s starts may take at most %s", s.name, agentName(runtime), limitText(limit))
	if limited != "" {
		cause = fmt.Sprintf("the run was cancelled during %s:\n%s may take at most %s", s.name, limited, limitText(limit))
	}
	err := errors.New(s.fix + "\n" + cause)
	if dispatched {
		return causeOnly(err)
	}
	return err
}

// limitText is d as a line says a limit: "30 minutes" for whole minutes, "1 minute" for
// one, else d itself.
func limitText(d time.Duration) string {
	if d == time.Minute {
		return "1 minute"
	}
	if d > time.Minute && d%time.Minute == 0 {
		return fmt.Sprintf("%d minutes", d/time.Minute)
	}
	return d.String()
}
