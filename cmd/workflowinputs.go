package cmd

import (
	"maps"
	"slices"

	"github.com/qoryai/qory/internal/render"
	"github.com/qoryai/qory/internal/report"
	"github.com/qoryai/qory/internal/stack"
)

// workflowInputs is qory.workflow, written into the inputs.json of every session of a run
// from a run code, and of a run with no run code whose prompt starts with the command of
// a workflow, see [promptWorkflow]: the session's workflow and the values of its entry in
// the composed stack's workflows table that the harness reads.
type workflowInputs struct {
	// Judges is whether the session judges the work, from [workflowJudges]. A session
	// with judges false records escalate or no verdict.
	Judges bool `json:"judges"`
	// Name is the workflow of the session, whether or not the table has an entry for it.
	Name string `json:"name"`
	// Module is the module of the workflow's skill or command, see [workflowModule], which
	// the harness writes into a fault file of the workflow's session.
	Module string `json:"module"`
	// Reviewers are the agents that review the outputs of the workflow, see
	// [compose.Result.ReviewersOf], for a session of a member alone; nil, and no member, for
	// any other session and for a workflow that names none.
	Reviewers []string `json:"reviewers,omitempty"`
}

// newWorkflowInputs is qory.workflow for a session of the workflow name, with
// workflows the composed stack's table (compose.Result.Stack.Workflows) and rep the
// report of the session's compose.
func newWorkflowInputs(workflows map[string]stack.Workflow, rep report.Report, name string) workflowInputs {
	return workflowInputs{Judges: workflowJudges(workflows, name), Name: name, Module: workflowModule(rep, name)}
}

// workflowModule is the module of the first composed entry of the workflow name in rep, in
// the order a run looks them up: [stack.WorkflowEntries], each as a skill, then as a
// command. "" when rep has none.
func workflowModule(rep report.Report, name string) string {
	for _, entry := range stack.WorkflowEntries(name) {
		for _, kind := range []string{"skills", "commands"} {
			for _, e := range rep.Entries {
				if e.Kind == kind && e.Name == entry {
					return e.Module
				}
			}
		}
	}
	return ""
}

// promptWorkflow is the workflow of workflows, the composed stack's table, whose skill or
// command starts the prompt in args, a run's arguments after --, on rt, as rep was
// composed for it: the command that [render.PromptReader] reads, by the name rt registers
// the entry under or by the name the module wrote, in the map of [codeRun.workflowArgs].
// The workflows are tried in sorted order, the names of each as [stack.WorkflowEntries]
// lists them. Only a kind that rt places and starts from a headless start counts, as in
// workflowArgs. False for a runtime with no reader, a prompt that starts with no
// command, and a command of no workflow in the table.
func promptWorkflow(rt render.Runtime, rep report.Report, workflows map[string]stack.Workflow, args []string) (string, bool) {
	reader, ok := rt.(render.PromptReader)
	h, headless := rt.(render.Headless)
	if !ok || !headless {
		return "", false
	}
	addr, ok := reader.PromptAddress(args)
	if !ok {
		return "", false
	}
	keys := entryKeys(rep)
	registered := render.Addresses(keys, rep.Bind, render.AddressOf(rt), nil)
	typed := render.Addresses(keys, rep.Bind, render.Bare, nil)
	for _, name := range slices.Sorted(maps.Keys(workflows)) {
		for _, entry := range stack.WorkflowEntries(name) {
			for _, kind := range []string{"skills", "commands"} {
				r, ok := registered[kind][entry]
				if !ok || slices.Contains(rt.Skips(), kind) || r != addr && typed[kind][entry] != addr {
					continue
				}
				if _, starts := h.HeadlessArgs(kind, r, "", ""); starts {
					return name, true
				}
			}
		}
	}
	return "", false
}
