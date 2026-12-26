package cmd

import (
	"context"
	"fmt"
	"slices"

	"github.com/qoryai/forager/accesskey"
	"github.com/qoryai/forager/event"
	"github.com/qoryai/forager/session"

	"github.com/qoryai/qory/internal/config"
	"github.com/qoryai/qory/internal/stack"
)

// The stops of a run from a run code that only reads the checkout, [readsOnly], and that
// cannot see the checkout read-only, each in the form of [reviewStop]: the cause, with
// the workflow's name, and then the detail. One has no wall, and one has a setup that
// runs inside the agent's container. The first two end with "so <subject> did not
// start": the subject is [startedRun] for a read run and [startedReview] for a review
// join. The last stop is that of a run whose setup container was not removed:
// a read run, a review join, or a run that [closeSetup] closes, with the error of the
// removal.
const (
	textReadNeedsWall               = "The workflow %s only reads the checkout and the run has no wall, so %s did not start"
	textReadNeedsWallDetail         = "A run with no wall mounts nothing read-only"
	textReadNeedsSetupOutside       = "The workflow %s only reads the checkout and wall.setup is inside, so %s did not start"
	textReadNeedsSetupOutsideDetail = "A setup inside runs in the agent's container, which sees the checkout read-only"
	textReadNeedsSetupRemoved       = "The setup container of this run was not removed, so the session did not start"
	textReadNeedsSetupRemovedDetail = "A process in the container could write the checkout: %s"
)

// The subjects of the stops of [readOnlyCheckout]: a read run or a reading session 1, a
// review join, and a later reading session, see [joinsReading].
const (
	startedRun     = "the run"
	startedReview  = "the review"
	startedSession = "the session"
)

// The stop of a run from a run code that does not only read the checkout, [readsOnly],
// and that has no wall, with the workflow's name.
const (
	textWriteNeedsWall       = "The workflow %s writes to the checkout and the run has no wall, so the run did not start"
	textWriteNeedsWallDetail = "A run with no wall runs the agent as this machine's user"
)

// accessOf is the access level of the session that the run from the run code r is at: the
// lowest of the access in its documents, the session's session_access and the access of its
// workflow in workflows, the composed stack's, in the order [stack.AccessRead],
// [stack.AccessWriteNoPush], [stack.AccessWrite]. A workflow the stack does not declare is
// read, and a session with no session_access is not lowered by it. Documents with no target have no access,
// and the workflow's access applies alone. A run with no run code has the level "", also
// one whose prompt starts with the command of a workflow.
func accessOf(r *codeRun, workflows map[string]stack.Workflow) string {
	if r == nil {
		return ""
	}
	declared := (&stack.Stack{Workflows: workflows}).AccessOf(r.workflow)
	return stack.LowerAccess(stack.LowerAccess(declared, r.access), r.sessionAccess)
}

// readsOnly reports whether the session that the run from the run code r is at only reads
// the checkout: its [accessOf] level is read.
func readsOnly(r *codeRun, workflows map[string]stack.Workflow) bool {
	return accessOf(r, workflows) == stack.AccessRead
}

// joinsReading reports whether the session that the run from the run code r is at joins as
// a reading session, in a run that is no read run: the documents set shared_run and an
// access above read, the session's [accessOf] level is read, and its workflow has no
// review_group. The session is one of a read run inside a run that writes: it reads the
// run's checkout read-only, see [readingJoinSpec], and qory commits and pushes nothing for
// it. It never sets the run's level: the first session above read does.
func joinsReading(r *codeRun, workflows map[string]stack.Workflow) bool {
	return r != nil && r.shared && (r.access == stack.AccessWrite || r.access == stack.AccessWriteNoPush) &&
		readsOnly(r, workflows) && !startsReviewers(workflows, r.workflow)
}

// readingJoinSpec is the spec of the join of a reading session, see [joinsReading], from
// spec, the spec of the run's sessions, which it leaves as it is: the next session joins
// with spec, writable, at the checkout. The checkout at root is read-only, as
// [readOnlyCheckout] makes it for a read run, with its stops. The places that the run may
// write stay in the join's Written.
func readingJoinSpec(spec runSpec, root, workflow, subject string) (session.SessionSpec, error) {
	spec.Mounts = slices.Clone(spec.Mounts)
	if err := readOnlyCheckout(&spec, root, workflow, subject); err != nil {
		return session.SessionSpec{}, err
	}
	return spec.SessionSpec, nil
}

// readOnlyCheckout makes spec, a run that only reads the checkout at root, show the
// checkout read-only to the agent: Forager binds the workspace read-only, and the
// checkout's mount is read-only, since a writable mount that contains the workspace
// stops the join. A run with a setup works in a copy, see [runCopy.readOnly], which the
// setup container writes until [removeSetup]; the person's checkout then stays out of the
// run. Two kinds of run stop here, before the join, with a [*reasonError], each line
// ending with [codeUsed]: one with no wall, read_needs_wall; and one with wall.setup
// inside, read_needs_setup_outside. The session gets no Docker daemon, on any image. The
// caller stops a run with any other writable mount, see [writableMount]. subject is
// [startedRun], [startedReview] or [startedSession], as the two texts end.
func readOnlyCheckout(spec *runSpec, root, workflow string, subject string) error {
	switch {
	case spec.Wall == nil:
		return refusedBeforeJoin(event.ReasonReadNeedsWall, fmt.Sprintf(textReadNeedsWall, workflow, subject), textReadNeedsWallDetail)
	case spec.setupWhere == config.SetupInside:
		return refusedBeforeJoin(event.ReasonReadNeedsSetupOutside, fmt.Sprintf(textReadNeedsSetupOutside, workflow, subject), textReadNeedsSetupOutsideDetail)
	}
	spec.WorkspaceReadOnly = true
	spec.Docker = false
	for i := range spec.Mounts {
		if spec.Mounts[i].Path == root {
			spec.Mounts[i].ReadOnly = true
		}
	}
	return nil
}

// refusedBeforeJoin is the error of a run from a run code that stops before the join,
// with the reason code and the text that [reviewStop] makes of the cause and the detail.
// The reason code is the run's close reason and is not in the text.
func refusedBeforeJoin(code, cause, detail string) error {
	return &reasonError{code: code, text: reviewStop(cause, detail).Error()}
}

// writeNeedsWall is the error of a run from a run code that does not only read the
// checkout, [readsOnly], and that has no wall: without a wall the agent runs as qory's
// user on the host. The run stops before the image's fetch, the setup and the join,
// closed failed with [event.ReasonWriteNeedsWall].
func writeNeedsWall(workflow string) error {
	return refusedBeforeJoin(event.ReasonWriteNeedsWall, fmt.Sprintf(textWriteNeedsWall, workflow), textWriteNeedsWallDetail)
}

// removeSetup removes the setup container of a read run or before a reading session, after the setup and before the
// join, so no process in that container writes the checkout while the agent reads it.
// With no setup container, RemoveSetup returns nil, so the call has no condition. An
// error stops the run before the join with [event.ReasonReadNeedsSetupRemoved]: the
// container may still run, and no session can join the run.
func removeSetup(ctx context.Context, run openedRun) error {
	if err := run.RemoveSetup(ctx); err != nil {
		return refusedBeforeJoin(event.ReasonReadNeedsSetupRemoved, textReadNeedsSetupRemoved, fmt.Sprintf(textReadNeedsSetupRemovedDetail, accesskey.ShownError(err)))
	}
	return nil
}
