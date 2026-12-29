package cmd

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/qoryai/forager/session"
	"github.com/qoryai/forager/wall"

	"github.com/qoryai/qory/internal/render"
)

// readSessionSpec is spec adjusted for a session whose workflow has access: read: the
// workspace is bound read-only, and the runtime's arguments limit the tools. runtime is
// the runtime's name. Credentials and every other member of spec stay as they are. It returns an error that starts with the fix, and no
// spec, for a runtime that has no review guard, see [render.ReviewGuard]. For a session that
// does not read only, call nothing: the spec is unchanged.
func readSessionSpec(spec session.SessionSpec, runtime string) (session.SessionSpec, error) {
	// An unknown runtime is nil, which has no review guard.
	rt, _ := render.Lookup(runtime)
	return readSessionSpecOf(spec, runtime, rt)
}

// readSessionSpecOf is [readSessionSpec] for rt, the runtime named runtime, nil for
// none.
func readSessionSpecOf(spec session.SessionSpec, runtime string, rt render.Runtime) (session.SessionSpec, error) {
	guard, ok := render.ReviewGuard(rt)
	if !ok {
		return session.SessionSpec{}, noReviewGuard(runtime)
	}
	spec.WorkspaceReadOnly = true
	spec.Args = guard.Args(spec.Args)
	return spec, nil
}

// noReviewGuard is the stop of a review session on runtime, which has no review guard.
func noReviewGuard(runtime string) error {
	return reviewStop(fmt.Sprintf("qory cannot limit the tools of a review session on %s, so the review did not start", runtime),
		"Use "+guardedTitles(render.ReviewGuard)+" for this workflow")
}

// guardedTitles are the names of the runtimes that guard has a guard for, as a person reads
// them, such as Claude Code or Codex.
func guardedTitles(guard func(render.Runtime) (render.Guard, bool)) string {
	var titles []string
	for _, rt := range render.Guarded(guard) {
		titles = append(titles, runtimeTitle(rt))
	}
	return strings.Join(titles, " or ")
}

// reviewWorkspace is the folders that a review join reads and writes in place of the
// run's checkout: work, the empty folder that is the session's working folder, commit,
// the commit folder of the fresh copy, and reports, the writable mount of the session's
// reports folder, which only that join gets. The join binds work and commit read-only,
// each at its path on the machine, as it binds reports, so the paths are the same in the
// agent's container.
type reviewWorkspace struct {
	work, commit string
	reports      wall.Mount
	// readOnly are further folders that the join reads, each bound read-only at its path
	// on the machine: the step results of the review join after Verify.
	readOnly []wall.Mount
}

// readOnlyJoin is spec, a copy, for a review join: the workspace and the checkout's mount
// are read-only, the session gets no Docker daemon, and the tools are limited, as [readSessionSpec] and [readOnlyCheckout]
// make a read run's. It is the part of [reviewJoinSpec] that needs no folder, so a run
// whose runtime cannot join a review session stops before the join makes any.
// The arguments are those of [reviewJoinSpec].
func readOnlyJoin(spec runSpec, root, workflow, runtime string) (runSpec, error) {
	read, err := readSessionSpec(spec.SessionSpec, runtime)
	if err != nil {
		return runSpec{}, err
	}
	spec.SessionSpec = read
	spec.Mounts = slices.Clone(spec.Mounts)
	if err := readOnlyCheckout(&spec, root, workflow, startedReview); err != nil {
		return runSpec{}, err
	}
	return spec, nil
}

// reviewJoinSpec is the spec of the join of a review session in a run at level write,
// from spec, the spec of the run's sessions, which it leaves as it is: the next session
// of the run joins with spec, writable, at the checkout. The workspace is bound
// read-only with [readSessionSpec]. The join reads the fresh copy of the pushed commit,
// ws, in place of the checkout at root: its working folder is the empty
// folder ws.work, and the copy is a second read-only mount at ws.commit, whose path
// qory.review_session.commit_folder has. The mount of root is dropped, and the join gets
// the writable mount of ws's reports folder and no other writable mount that the run did
// not have. A mount that contains or lies inside the checkout stops the join. The places
// that the run may write stay in the join's Written, and the working folder and the
// reports folder are added. The join's inputs.json has no qory.outbox, since the join
// binds no checkout that has an outbox. runtime is the runtime's name, and workflow the
// review session's workflow. A run with no wall, and one whose setup runs inside the
// agent's container, stop here with the stops of a read run, which end with "so the
// review did not start", see [readOnlyCheckout]. It makes no folder, so [planReviewJoin] (the first caller),
// prepareLater in cmd/run.go (the second) and the last check before the join get the
// same spec.
func reviewJoinSpec(spec runSpec, root, workflow, runtime string, ws reviewWorkspace) (session.SessionSpec, error) {
	spec, err := readOnlyJoin(spec, root, workflow, runtime)
	if err != nil {
		return session.SessionSpec{}, err
	}
	if !cleanAbs(ws.commit) || !cleanAbs(ws.reports.Path) || ws.reports.ReadOnly || ws.reports.Target != "" {
		return session.SessionSpec{}, reviewStop("The review has no copy of the commit or no writable reports folder, so it did not start",
			fmt.Sprintf("The copy is %s and the reports folder is %s", strconv.Quote(ws.commit), strconv.Quote(ws.reports.Path)))
	}
	if !cleanAbs(ws.work) {
		return session.SessionSpec{}, reviewStop("The review's working folder is not the empty folder qory made, so the review did not start",
			fmt.Sprintf("The working folder is %s", strconv.Quote(ws.work)))
	}
	// The join does not bind the checkout, so a mount of root is dropped, and any other
	// mount inside root would show the checkout's files in the agent's container.
	var kept []wall.Mount
	for _, m := range spec.Mounts {
		switch how := session.Overlap(root, m.Path); {
		case m.Path == root || how == "is":
		case how == "contains" || how == "lies inside":
			return session.SessionSpec{}, reviewStop("A mount contains the checkout or lies inside it, so the review did not start",
				fmt.Sprintf("The mount %s would show the checkout %s", strconv.Quote(m.Path), strconv.Quote(root)))
		default:
			kept = append(kept, m)
		}
	}
	for _, m := range ws.readOnly {
		if !cleanAbs(m.Path) || !m.ReadOnly || m.Target != "" {
			return session.SessionSpec{}, reviewStop("A folder that the review reads is not bound read-only at its path, so the review did not start",
				fmt.Sprintf("The folder is %s", strconv.Quote(m.Path)))
		}
		kept = append(kept, m)
	}
	spec.Mounts = append(kept, wall.Mount{Path: ws.work, ReadOnly: true}, wall.Mount{Path: ws.commit, ReadOnly: true}, ws.reports)
	spec.Dir = ws.work
	spec.Written = slices.Clone(spec.Written)
	for _, p := range writtenPlaces(ws.work, spec.Mounts) {
		if !slices.Contains(spec.Written, p) {
			spec.Written = append(spec.Written, p)
		}
	}
	return spec.SessionSpec, nil
}
