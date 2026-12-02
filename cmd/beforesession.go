package cmd

import (
	"fmt"
	"slices"

	"github.com/qoryai/integrations/contracts"

	"github.com/qoryai/qory/internal/config"
	"github.com/qoryai/qory/internal/runapi"
	"github.com/qoryai/qory/internal/stack"
)

// The stops of a workflow that declares before_session, see [stack.BeforeSession]. Each
// starts with its fix. The FromCode texts are those of a run from a run code, which ends
// with [codeUsed]: the run starts again only from the new run code that taking the work
// item in again makes. textBeforeSessionLater and textBeforeSessionPinWritten end with
// [codeUsed] too: only a run from a run code has a later session or a stage that writes
// types.
const (
	textBeforeSessionNoWall                 = "Run again with --wall docker, or set wall.adapter to docker in forager.yaml.\n  The workflow %s has steps before its session, which need the docker wall, and this run has no wall."
	textBeforeSessionNoWallFromCode         = "Set wall.adapter to docker, then take the work item in again in Qory Apiary.\n  wall.adapter is in forager.yaml on this machine. The workflow %s has steps before its session, which need the docker wall" + codeUsed
	textBeforeSessionSetupInside            = "Set wall.setup to outside in forager.yaml, or remove it, and run again.\n  The workflow %s has steps before its session, and they cannot run while wall.setup is inside."
	textBeforeSessionSetupInsideFromCode    = "Set wall.setup to outside, then take the work item in again in Qory Apiary.\n  wall.setup is in forager.yaml on this machine. The workflow %s has steps before its session, and they cannot run while wall.setup is inside" + codeUsed
	textBeforeSessionLater                  = "Put the workflow first in its stage's sequence, outside any loop.\n  The workflow %s has steps before its session, and the process starts it as session %d of the run, where those steps cannot run" + codeUsed
	textBeforeSessionPinWritten             = "Remove the type of before_session.pinned_by from this stage's outputs in the process.\n  The workflow %s needs the approved version of %s, and this stage writes %s, so the workflow would read its newest version" + codeUsed
	textBeforeSessionPinNotApproved         = "Approve a version of the artifact that this workflow needs, then run again.\n  The workflow %s needs an approved version of %s, and the work item has none."
	textBeforeSessionPinNotApprovedFromCode = "Approve a version of the artifact this workflow needs, then take the work item in again.\n  The workflow %s needs an approved version of %s in Qory Apiary, and the work item has none" + codeUsed
	textBeforeSessionPinSeveral             = "Withdraw all but one of the artifacts that this workflow needs, or approve one named main.\n  The workflow %s needs one approved version of %s, and the work item has approved versions of %d such artifacts, none named main."
	textBeforeSessionPinSeveralFromCode     = "Withdraw all but one of the artifacts that this workflow needs, or approve one named main.\n  Then take the work item in again in Qory Apiary. The workflow %s needs one approved version of %s, and the work item has approved versions of %d such artifacts, none named main" + codeUsed
)

// beforeSessionWall stops a run of the workflow name whose entry in workflows, the
// composed stack's table, declares before_session, before the setup: one with no wall,
// since only the docker wall has step containers, and one with wall.setup inside, whose
// setup runs in the agent's container, which the steps run before. fromCode is whether the
// run is from a run code, as [checksStop] takes it. Both stops close
// machine_setup_invalid, since the machine's forager.yaml sets the wall. A workflow with
// no before_session passes.
func beforeSessionWall(spec *runSpec, workflows map[string]stack.Workflow, name string, fromCode bool) error {
	if workflows[name].BeforeSession == nil {
		return nil
	}
	stop := func(text, textFromCode string) error {
		return &reasonError{code: string(contracts.EndCodeMachineSetupInvalid), text: checksStop(fromCode, text, textFromCode, name).Error()}
	}
	switch {
	case spec.Wall == nil:
		return stop(textBeforeSessionNoWall, textBeforeSessionNoWallFromCode)
	case spec.setupWhere == config.SetupInside:
		return stop(textBeforeSessionSetupInside, textBeforeSessionSetupInsideFromCode)
	}
	return nil
}

// beforeSessionLater stops session n of a run when its workflow, name, declares
// before_session in workflows and n is past 1: the steps belong before session 1 alone.
// It closes harness_invalid, since the harness's process starts the workflow there. A
// workflow with no before_session, or session 1, passes.
func beforeSessionLater(workflows map[string]stack.Workflow, name string, n int) error {
	if n <= 1 || workflows[name].BeforeSession == nil {
		return nil
	}
	return &reasonError{code: string(contracts.EndCodeHarnessInvalid), text: fmt.Sprintf(textBeforeSessionLater, name, n)}
}

// beforeSessionVersion is the artifact of type before.PinnedBy.Artifact and the version of
// it that a gate approved, as the launch snapshot of a session of the workflow name has
// them, with plans and written as [startArtifacts] takes them. It chooses as [readPlan]
// does for a type that the stage does not write: of the artifacts of the type that are not
// withdrawn and that have an approved version, the one named main, or else the only one;
// then that artifact's version from [snapshotVersion]. fromCode is whether the run is from
// a run code, as [checksStop] takes it.
//
// It stops with [textBeforeSessionPinWritten] when the stage writes the type and the type
// is a plan type of the session, since the snapshot then has its newest version. That stop
// closes harness_invalid: the harness's process gives the stage the output. Only a run
// from a run code has written types, so the stop has one form. It also stops with
// [textBeforeSessionPinNotApproved] when no artifact of the type has an approved version
// in the snapshot, and with [textBeforeSessionPinSeveral] when several have one and none is
// named main. Those two have no end code: they are the work item's state in Qory Apiary,
// and no end code names it.
func beforeSessionVersion(artifacts []runapi.Artifact, plans, written []string, name string, before stack.BeforeSession, fromCode bool) (runapi.Artifact, runapi.Version, error) {
	pin := before.PinnedBy.Artifact
	if slices.Contains(plans, pin) && slices.Contains(written, pin) {
		return runapi.Artifact{}, runapi.Version{}, &reasonError{code: string(contracts.EndCodeHarnessInvalid), text: fmt.Sprintf(textBeforeSessionPinWritten, name, pin, pin)}
	}
	notApproved := checksStop(fromCode, textBeforeSessionPinNotApproved, textBeforeSessionPinNotApprovedFromCode, name, pin)
	var approved []runapi.Artifact
	for _, a := range artifacts {
		if a.Type == pin && !withdrawn(a) && a.ApprovedVersion != nil {
			approved = append(approved, a)
		}
	}
	if len(approved) == 0 {
		return runapi.Artifact{}, runapi.Version{}, notApproved
	}
	chosen := slices.IndexFunc(approved, func(a runapi.Artifact) bool { return a.Name == defaultName || len(approved) == 1 })
	if chosen < 0 {
		return runapi.Artifact{}, runapi.Version{}, checksStop(fromCode, textBeforeSessionPinSeveral, textBeforeSessionPinSeveralFromCode, name, pin, len(approved))
	}
	v := snapshotVersion(approved[chosen], plans, written)
	if v == nil {
		return runapi.Artifact{}, runapi.Version{}, notApproved
	}
	return approved[chosen], *v, nil
}
