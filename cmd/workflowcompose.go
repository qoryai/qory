package cmd

import (
	"io"

	"github.com/qoryai/qory/internal/exports"
	"github.com/qoryai/qory/internal/render"
)

// workflowCompose is what [composeWorkflow] composes the harness of a session from.
type workflowCompose struct {
	// options are the compose's: the harness's file, where its git sources come from, and the
	// model, effort and tiers of the session, see [codeRun.applyTo].
	options composeOptions
	// at is the checkout, the home that the compose writes and its report.
	at places
	// runtime is the session's runtime, "" for the runtime of the stack's target.
	runtime string
	// code is the run's documents at the session, whose workflow the harness is for; nil for
	// a run with no run code.
	code *codeRun
	// dispatched is whether Qory Apiary started the run, see [composeOptions.inCheckout], and
	// walled whether the session runs behind a wall.
	dispatched, walled bool
}

// workflowHarness is the harness of a session, as [composeWorkflow] composed it, and what it
// declares for the session's workflow.
type workflowHarness struct {
	*composed
	// types are the artifact types of the composed process.yaml, which outputs.json
	// and the submit step read; the send of each comes from the documents' deliver.
	types []exports.ProcessType
	// planWorkflow is the session's workflow, "" for a run with no run code, and planType its
	// plan type, see [planOf]. snapshotPlans are the plan types of its launch snapshot.
	planWorkflow, planType string
	snapshotPlans          []string
	// judges is whether the session judges the work, see [workflowJudges]; true for a run with
	// no run code.
	judges bool
}

// composeWorkflow composes the harness of the session of s into its home, writes the compose's
// lines to w, and checks the artifact types that the stage of the session writes. It starts no
// program but git. After an error, the home can have the new harness.
func composeWorkflow(w io.Writer, s workflowCompose) (*workflowHarness, error) {
	composing, fromCode, dispatched := s.options, s.code, s.dispatched
	c, err := composeForRun(w, composing, s.at, s.runtime, dispatched, s.walled)
	if err != nil && composing.git != nil && composing.git.Named != nil {
		return nil, namedComposeError(err, composing.git.Named)
	}
	if err != nil && composing.git != nil {
		return nil, proxyComposeError(err, composing.git.Proxy, dispatched)
	}
	if err != nil {
		return nil, err
	}
	// A run from a run code reads the artifact types of a fetched process.yaml, which
	// the compose did not check.
	if fromCode != nil {
		err := checkFetchedProcess(c.res)
		if err != nil && composing.git != nil && composing.git.Named != nil {
			return nil, namedComposeError(input(err), composing.git.Named)
		}
		// A shown harness's line starts and ends as a hidden one's does, see
		// [hiddenComposeError].
		if err != nil {
			return nil, harnessStop(fromCode.phrase(), composeCause(err, error.Error), input(err))
		}
	}
	types, _ := harnessTypes(c.rep)
	if err := fromCode.checkOutputTypes(types); err != nil {
		return nil, err
	}
	h := &workflowHarness{composed: c, types: types, judges: fromCode == nil || workflowJudges(c.workflows, fromCode.workflow)}
	h.planWorkflow, h.planType = planOf(fromCode, c.workflows)
	h.snapshotPlans = snapshotPlanTypes(c.workflows, h.planWorkflow, h.planType)
	return h, nil
}

// inputs is what qory adds to the inputs.json of a session on the runtime rt, from the
// harness h and code, the run's documents, nil for a run with no run code: the harness's
// extensions and commands, the models of its agents, the folders of the parsers and the
// grammars, the outputs of the stage and the session's workflow.
func (h *workflowHarness) inputs(code *codeRun, rt render.Runtime) (qoryInputs, error) {
	q := qoryInputs{
		HarnessExtensions: h.rep.Extensions, Commands: h.conf.Commands, Outputs: code.outputs(h.types), Fetch: h.res.Fetch,
		Runtime: rt.Name(), Model: h.rep.Target.Model, ParsersPath: parsersPath, CodeGrammars: codeGrammars,
	}
	if code != nil {
		inputs := newWorkflowInputs(h.workflows, h.rep, code.workflow)
		q.Workflow = &inputs
	}
	var err error
	q.AgentModels, err = agentModels(h.res, rt, h.rep.Target.Runtimes)
	return q, err
}
