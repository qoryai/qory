package cmd

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/qoryai/integrations/contracts"

	"github.com/qoryai/qory/internal/exports"
	"github.com/qoryai/qory/internal/provisioner"
	"github.com/qoryai/qory/internal/pushcheck"
	"github.com/qoryai/qory/internal/stack"
)

// The refusal of a push of a type that a before_session names, for a session of another
// workflow: the fix, with the type and the workflows whose sessions push it, joined with
// " or "; then the cause, with the session's workflow, or textNoWorkflowCause for a run
// with none, and the type.
const (
	textPushedByFix     = "Leave %s to a session of %s"
	textPushedByCause   = "This session runs %s, and no other workflow pushes %s."
	textNoWorkflowCause = "This run has no workflow, and no other workflow pushes %s."
)

// The refusal of a push of a type that the run delivers to the target, for a session whose
// level is below write: the fix, then the cause, each with the type.
const (
	textDeliveredFix   = "Leave %s to a session that may change the target"
	textDeliveredCause = "This session may not change the target, and the run delivers %s to it."
)

// withheldRules are the rules of the composed stack that keep a type from the sessions of
// some workflows: each gets the table of workflows and the session's workflow, "" for a run
// with none, and returns the types that the session may not push. A rule from other data
// of the stack is one more function here.
var withheldRules = []func(workflows map[string]stack.Workflow, workflow string) []pushcheck.Withheld{
	withheldByPushedBy,
}

// withheldTypes are the types that a session of workflow may not push by any of
// [withheldRules], in the rules' order, each type once, with the refusal of the first rule
// that withholds it.
func withheldTypes(workflows map[string]stack.Workflow, workflow string) []pushcheck.Withheld {
	var out []pushcheck.Withheld
	for _, rule := range withheldRules {
		for _, w := range rule(workflows, workflow) {
			if !slices.ContainsFunc(out, func(o pushcheck.Withheld) bool { return o.Type == w.Type }) {
				out = append(out, w)
			}
		}
	}
	return out
}

// withholdsAny reports whether a rule of [withheldRules] withholds a type from a session of
// some workflow of workflows, or of a run with no workflow: a run with such a session
// checks each POST from its first session on, since a later session may be one.
func withholdsAny(workflows map[string]stack.Workflow) bool {
	for _, name := range append(slices.Collect(maps.Keys(workflows)), "") {
		if len(withheldTypes(workflows, name)) > 0 {
			return true
		}
	}
	return false
}

// withheldByPushedBy is the rule of before_session: a type that the before_session.artifact
// of a workflow names is pushed only by a session of that entry's pushed_by. Its version
// selects the steps that the workflow runs before its session, so a session of any other
// workflow, or a run with no workflow, may not push it. A type that several entries name
// may be pushed by each of their pushed_by. The types are sorted.
func withheldByPushedBy(workflows map[string]stack.Workflow, workflow string) []pushcheck.Withheld {
	by := map[string][]string{}
	for _, w := range workflows {
		if b := w.BeforeSession; b != nil && !slices.Contains(by[b.Artifact], b.PushedBy) {
			by[b.Artifact] = append(by[b.Artifact], b.PushedBy)
		}
	}
	var out []pushcheck.Withheld
	for _, typ := range slices.Sorted(maps.Keys(by)) {
		pushers := by[typ]
		if slices.Contains(pushers, workflow) {
			continue
		}
		slices.Sort(pushers)
		shown := provisioner.ShownType(exports.Value(typ, false))
		cause := fmt.Sprintf(textNoWorkflowCause, shown)
		if workflow != "" {
			cause = fmt.Sprintf(textPushedByCause, exports.Value(workflow, false), shown)
		}
		out = append(out, pushcheck.Withheld{Type: typ, Fix: fmt.Sprintf(textPushedByFix, shown, strings.Join(pushers, " or ")), Cause: cause})
	}
	return out
}

// withheldDelivery are the types of deliver, the documents' deliver, for a session whose level
// is below write. Qory Apiary sends a stored version of such a type to the target by the
// access of the documents, which is write when they have a deliver, so the session may push
// none.
func withheldDelivery(deliver []contracts.Deliver) []pushcheck.Withheld {
	var out []pushcheck.Withheld
	for _, d := range deliver {
		shown := provisioner.ShownType(d.Type)
		out = append(out, pushcheck.Withheld{Type: d.Type, Fix: fmt.Sprintf(textDeliveredFix, shown), Cause: fmt.Sprintf(textDeliveredCause, shown)})
	}
	return out
}

// setWithheld sets the types that the session of workflow that joins next may not push,
// with workflows the table of its composed stack, deliver the documents' deliver, and
// belowWrite whether the session's level is below write, see [accessOf],
// [runPushChecks.runAPICheck] and [runPushChecks.check]. It records whether the run
// withholds a type from any session, see [runPushChecks.withholds]: with a deliver it does,
// since a later session may be below write.
func (p *runPushChecks) setWithheld(workflows map[string]stack.Workflow, workflow string, deliver []contracts.Deliver, belowWrite bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.withheld, p.withholdsAny = withheldTypes(workflows, workflow), withholdsAny(workflows) || len(deliver) > 0
	if belowWrite {
		p.withheld = append(p.withheld, withheldDelivery(deliver)...)
	}
}

// withholds reports whether the stack of the latest session withholds a type from a
// session of some workflow, or the run delivers a type, so the run checks each POST.
func (p *runPushChecks) withholds() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.withholdsAny
}
