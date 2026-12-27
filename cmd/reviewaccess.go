package cmd

import "github.com/qoryai/qory/internal/stack"

// workflowReadsOnly reports whether a session of the workflow name only reads: its entry
// in workflows, the composed stack's table (compose.Result.Stack.Workflows), has
// access: read. A workflow that the table lacks, and an entry with no access, read as
// read, as [stack.Stack.AccessOf] reads them and as [accessOf] does for a run.
func workflowReadsOnly(workflows map[string]stack.Workflow, name string) bool {
	return (&stack.Stack{Workflows: workflows}).AccessOf(name) == stack.AccessRead
}

// workflowJudges reports whether a session of the workflow name judges the work: false
// only when its entry in workflows has judges: false, true when the entry is missing, or
// has judges: true or no judges.
func workflowJudges(workflows map[string]stack.Workflow, name string) bool {
	j := workflows[name].Judges
	return j == nil || *j
}

// reviewGroupOf is the review_group of the workflow name in workflows, the composed
// stack's table: the name of the group role whose members' reports a session of the
// workflow needs, "" when the entry is missing or has none.
func reviewGroupOf(workflows map[string]stack.Workflow, name string) string {
	return workflows[name].ReviewGroup
}

// startsReviewers reports whether a session of the workflow name starts reviewer agents:
// its entry in workflows names a review_group. Only such a session gets
// qory.review_session in its inputs.json, and a launch snapshot with the newest version
// of every plan type, see [snapshotPlanTypes].
func startsReviewers(workflows map[string]stack.Workflow, name string) bool {
	return reviewGroupOf(workflows, name) != ""
}

// joinsAsReview reports whether a later session of the workflow name joins a run at level
// as a review join: the run is at level write or write-no-push, the session's level, got,
// see [accessOf], is read, and its entry in workflows has a review_group. In a run
// at write, the join reviews the pushed commit with its suite, see [planReviewJoin]. In a
// run at write-no-push, it reviews the commit that the checkout is at, with the results
// of the steps before the session and no suite, see [planVerifyReview]. A review join reads
// a read-only copy of the commit, not the checkout, and pushes nothing, see
// [reviewJoinSpec].
func joinsAsReview(workflows map[string]stack.Workflow, name, got, level string) bool {
	return (level == stack.AccessWrite || level == stack.AccessWriteNoPush) && got == stack.AccessRead &&
		startsReviewers(workflows, name)
}

// startsAtReview reports whether the run from the run code r starts at a review of what an
// earlier run left: its documents set shared_run, and its first session would join as a
// review, see [joinsAsReview], in a run at the documents' access. Qory Apiary starts such a
// run to continue one that ended in the review, as at the limit of a model key.
func startsAtReview(r *codeRun, workflows map[string]stack.Workflow) bool {
	return r != nil && r.shared && joinsAsReview(workflows, r.workflow, accessOf(r, workflows), r.access)
}

// verifiesAsReview reports whether a session of the workflow name, whose level is got, see
// [accessOf], in a run at level, would start reviewers in a session that writes the
// checkout: the run and the session are at level write-no-push, and the entry of the
// workflow in workflows, the composed stack's table, declares access: write-no-push and a
// review_group. A session that is lowered to read does not count. qory starts no such session, see
// [textReviewersWrite]: reviewers run in a review join, see [joinsAsReview], whose
// reports folder no session that writes the checkout can reach.
func verifiesAsReview(workflows map[string]stack.Workflow, name, got, level string) bool {
	return level == stack.AccessWriteNoPush && got == stack.AccessWriteNoPush &&
		(&stack.Stack{Workflows: workflows}).AccessOf(name) == stack.AccessWriteNoPush && startsReviewers(workflows, name)
}

// textReviewersWrite is the stop of a session whose workflow, %s, starts reviewers at
// access write-no-push, see [verifiesAsReview].
const textReviewersWrite = "Remove review_group from this workflow, and start its reviewers from a later workflow with `access: read`.\n" +
	"  The workflow %s starts reviewers in a write-no-push session, so the session did not start" + codeUsed

// textReviewNoSteps is the stop of a review after Verify in a run whose session 1 ran no
// steps, see [planVerifyReview]: the steps run before session 1 alone, see
// [beforeSessionLater].
const textReviewNoSteps = "Declare before_session on the workflow of session 1 in the harness, then start the stage again.\n" +
	"  The review after Verify reads the results of the steps before session 1, and this run ran none, so the review did not start" + codeUsed
