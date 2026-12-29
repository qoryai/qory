package cmd

import (
	"os"

	"github.com/qoryai/integrations/contracts"

	"github.com/qoryai/qory/internal/exports"
	"github.com/qoryai/qory/internal/preparation"
	"github.com/qoryai/qory/internal/pushcheck"
	"github.com/qoryai/qory/internal/runapi"
	"github.com/qoryai/qory/internal/secretmask"
	"github.com/qoryai/qory/internal/stack"
)

// memberRules are what decides whether a session of a member may push a version or record a
// verdict.
type memberRules struct {
	// home is the composed home, types the artifact types of its process.yaml and workflows
	// the workflows of its stack.
	home      string
	types     []exports.ProcessType
	workflows map[string]stack.Workflow
	// workflow is the session's workflow, and access its level, see [accessOf].
	workflow, access string
	// deliver is the documents' deliver.
	deliver []contracts.Deliver
	// inputs is the path of the session's inputs.json, and inputsData its content, see
	// [pushcheck.Checker.InputsData].
	inputs     string
	inputsData []byte
	// branch is the branch of the work item in the checkout, nil for a work item without
	// code, and folder the checkout.
	branch *preparation.WorkBranch
	folder string
	// notMet is qory's judgement of the criteria, see [notMetCriteria], nil for a session with
	// no steps before it.
	notMet map[string]string
	// review is the head under review, nil for a session that is no review.
	review *reviewedHead
}

// checkVariables are the variables of this process that a push check of a member's session
// gets: a program of the harness needs its interpreter and no secret of the member.
var checkVariables = []string{"HOME", "PATH"}

// checkEnv are the [checkVariables] that this process has, never nil.
func checkEnv() []string {
	env := []string{}
	for _, name := range checkVariables {
		if v, ok := os.LookupEnv(name); ok {
			env = append(env, name+"="+v)
		}
	}
	return env
}

// check is [runPushChecks.runAPICheck] of [memberRules.checks].
func (r memberRules) check(api *runapi.Client, dir string) (runAPICheck, error) {
	p, err := r.checks(api, dir)
	if err != nil {
		return nil, err
	}
	return p.runAPICheck, nil
}

// checks are the checks of a run on a machine for the session of r. Its push checks run as
// processes on this computer, read the run API with api and have their folders in dir, a folder
// that the agent cannot write.
func (r memberRules) checks(api *runapi.Client, dir string) (*runPushChecks, error) {
	p := &runPushChecks{byMember: true}
	p.setInputs(r.inputs, r.inputsData)
	p.setTypes(r.types)
	p.setLocks(lockTypes(r.workflows, r.workflow), r.branch, r.folder)
	p.setWithheld(r.workflows, r.workflow, r.deliver, r.access != stack.AccessWrite)
	p.setNotMet(r.notMet)
	p.limitVerdicts()
	p.joining(joinModeOf(workflowJudges(r.workflows, r.workflow), r.review != nil), r.review, r.workflow)
	checks, err := loadPushChecks(r.home)
	if err != nil {
		return nil, err
	}
	if len(checks) == 0 {
		return p, nil
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	p.checker = &pushcheck.Checker{
		Home: r.home, Checks: checks, Env: checkEnv(), Fetch: artifactsForCheck(api), Dir: dir,
		Mask: secretmask.Default().Replace, Inputs: r.inputs, InputsData: r.inputsData, Clone: p.lockClone,
	}
	return p, nil
}
