package cmd

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"testing"

	"github.com/qoryai/forager/wall"
	"github.com/qoryai/integrations/contracts"

	"github.com/qoryai/qory/internal/config"
	"github.com/qoryai/qory/internal/preparation"
	"github.com/qoryai/qory/internal/runapi"
	"github.com/qoryai/qory/internal/stack"
)

// beforeCheckLock is a before_session whose step manifest is in check-lock, pinned by the
// approved version of check-criteria and pushed by write-checks.
var beforeCheckLock = stack.BeforeSession{Artifact: "check-lock", Member: "step_manifest",
	PinnedBy: stack.PinnedBy{Artifact: "check-criteria", Member: "criteria.version"}, PushedBy: "write-checks"}

// beforeSessionWorkflows is a table with verify, which declares before_session, and fix,
// which does not.
var beforeSessionWorkflows = map[string]stack.Workflow{
	"verify": {Access: stack.AccessWriteNoPush, BeforeSession: &beforeCheckLock},
	"fix":    {Access: stack.AccessWrite},
}

// endCodeIs reports whether err is a [*reasonError] with the end code want.
func endCodeIs(err error, want contracts.EndCode) bool {
	var r *reasonError
	return errors.As(err, &r) && r.code == string(want)
}

// TestABeforeSessionWorkflowNeedsAWallWithTheSetupOutside is a run of a workflow that
// declares before_session, a person's run and a run from a run code: with no wall, and with
// wall.setup inside, it stops with the fix first and machine_setup_invalid, and the run
// from a run code ends with [codeUsed]; with a wall and the setup outside, or its default,
// it passes. A workflow with no before_session, or one the table does not have, passes each.
func TestABeforeSessionWorkflowNeedsAWallWithTheSetupOutside(t *testing.T) {
	walled := func(where string) *runSpec {
		s := &runSpec{setupWhere: where}
		s.Wall = &wall.Docker{}
		return s
	}
	for _, c := range []struct {
		name             string
		spec             *runSpec
		person, fromCode string
	}{
		{"no wall", &runSpec{},
			"Run again with --wall docker, or set wall.adapter to docker in forager.yaml.\n" +
				"  The workflow verify has steps before its session, which need the docker wall, and this run has no wall.",
			"Set wall.adapter to docker, then take the work item in again in Qory Apiary.\n" +
				"  wall.adapter is in forager.yaml on this machine. The workflow verify has steps before its session, which need the docker wall" + codeUsed},
		{"setup inside", walled(config.SetupInside),
			"Set wall.setup to outside in forager.yaml, or remove it, and run again.\n" +
				"  The workflow verify has steps before its session, and they cannot run while wall.setup is inside.",
			"Set wall.setup to outside, then take the work item in again in Qory Apiary.\n" +
				"  wall.setup is in forager.yaml on this machine. The workflow verify has steps before its session, and they cannot run while wall.setup is inside" + codeUsed},
		{"setup outside", walled(config.SetupOutside), "", ""},
		{"setup left out", walled(""), "", ""},
	} {
		for fromCode, want := range map[bool]string{false: c.person, true: c.fromCode} {
			t.Run(fmt.Sprintf("%s, from a run code %t", c.name, fromCode), func(t *testing.T) {
				err := beforeSessionWall(c.spec, beforeSessionWorkflows, "verify", fromCode)
				if want == "" {
					if err != nil {
						t.Fatalf("the run stops: %v", err)
					}
				} else if err == nil || err.Error() != want || !endCodeIs(err, contracts.EndCodeMachineSetupInvalid) {
					t.Errorf("the stop is %#v, want %q with machine_setup_invalid", err, want)
				}
				for _, name := range []string{"fix", "undeclared"} {
					if err := beforeSessionWall(c.spec, beforeSessionWorkflows, name, fromCode); err != nil {
						t.Errorf("%s stops: %v", name, err)
					}
				}
			})
		}
	}
}

// TestALaterBeforeSessionWorkflowReadsTheStepsOfSession1 is session 1, 2 and 3 of a run.
// verify passes as session 1. As a later session it passes when the run has the results
// of steps that ran from the same before_session on the commit that the branch is at. It
// stops, with the fix first, the session's number and [codeUsed], when the run has no
// results or they ran from another before_session (harness_invalid), and when a
// repository is at another commit than the steps ran on (no end code). fix passes as any
// session.
func TestALaterBeforeSessionWorkflowReadsTheStepsOfSession1(t *testing.T) {
	const ranAt, movedTo = "1111111111111111111111111111111111111111", "2222222222222222222222222222222222222222"
	same := beforeCheckLock
	ran := stepsRan{before: &same, results: "/run/step-results-1", commits: map[string]string{".": ranAt, "lib": ranAt}}
	branch := &preparation.WorkBranch{Repositories: []preparation.WorkRepository{{Dir: ".", Commit: ranAt}, {Dir: "lib", Commit: ranAt}}}
	if err := beforeSessionLater(beforeSessionWorkflows, "verify", 1, stepsRan{}, nil); err != nil {
		t.Errorf("session 1 stops: %v", err)
	}
	other := beforeCheckLock
	other.PushedBy = "write-other-checks"
	moved := &preparation.WorkBranch{Repositories: []preparation.WorkRepository{{Dir: ".", Commit: ranAt}, {Dir: "lib", Commit: movedTo}}}
	for _, n := range []int{2, 3} {
		number := strconv.Itoa(n)
		if err := beforeSessionLater(beforeSessionWorkflows, "verify", n, ran, branch); err != nil {
			t.Errorf("session %d with the results of the same before_session stops: %v", n, err)
		}
		for _, c := range []struct {
			name   string
			ran    stepsRan
			branch *preparation.WorkBranch
			want   string
			code   contracts.EndCode
		}{
			{"no steps before session 1", stepsRan{}, branch,
				"Declare this workflow's before_session on the workflow of session 1 too.\n" +
					"  The workflow verify has steps before its session and starts as session " + number + ", and the steps run before session 1 only, where this run ran none" + codeUsed,
				contracts.EndCodeHarnessInvalid},
			{"a declaration and no results", stepsRan{before: &same}, branch,
				"Declare this workflow's before_session on the workflow of session 1 too.\n" +
					"  The workflow verify has steps before its session and starts as session " + number + ", and the steps run before session 1 only, where this run ran none" + codeUsed,
				contracts.EndCodeHarnessInvalid},
			{"another before_session", stepsRan{before: &other, results: ran.results, commits: ran.commits}, branch,
				"Declare the same before_session on this workflow as on the workflow of session 1.\n" +
					"  The workflow verify starts as session " + number + " and reads the results of the steps before session 1, which ran from another before_session" + codeUsed,
				contracts.EndCodeHarnessInvalid},
			{"a repository at another commit", ran, moved,
				"Start the stage again from the work item in Qory Apiary.\n" +
					"  The steps before session 1 ran on commit " + ranAt + " of the repository in \"lib\", and session " + number + " starts on commit " + movedTo +
					", so the workflow verify would read results of another commit" + codeUsed, ""},
			{"no branch", ran, nil,
				"Start the stage again from the work item in Qory Apiary.\n" +
					"  The steps before session 1 ran on commit " + ranAt + " of the run's repository, and session " + number + " starts on commit none" +
					", so the workflow verify would read results of another commit" + codeUsed, ""},
		} {
			err := beforeSessionLater(beforeSessionWorkflows, "verify", n, c.ran, c.branch)
			if err == nil || err.Error() != c.want || (c.code != "") != endCodeIs(err, contracts.EndCodeHarnessInvalid) {
				t.Errorf("session %d, %s: the stop is %#v, want %q with the end code %q", n, c.name, err, c.want, c.code)
			}
		}
		// A run whose work item has no acceptance criteria ran no steps, and the same
		// before_session starts with no results.
		noCriteria := stepsRan{before: &same, noCriteria: true}
		if err := beforeSessionLater(beforeSessionWorkflows, "verify", n, noCriteria, branch); err != nil {
			t.Errorf("session %d with no criteria stops: %v", n, err)
		}
		noCriteria.before = &other
		if err := beforeSessionLater(beforeSessionWorkflows, "verify", n, noCriteria, branch); err == nil || !strings.HasPrefix(err.Error(), "Declare the same before_session") {
			t.Errorf("session %d with no criteria and another before_session: %v", n, err)
		}
		for _, name := range []string{"fix", "undeclared"} {
			if err := beforeSessionLater(beforeSessionWorkflows, name, n, stepsRan{}, nil); err != nil {
				t.Errorf("%s, session %d stops: %v", name, n, err)
			}
		}
	}
}

// TestTheBeforeSessionStopsFitWithTheLongestName is a workflow named with 55 characters:
// the first line of each stop that has the name, for a person's run and a run from a run
// code, has at most 100 characters after "qory run: ".
func TestTheBeforeSessionStopsFitWithTheLongestName(t *testing.T) {
	name := "a" + strings.Repeat("b", 54)
	workflows := map[string]stack.Workflow{name: beforeSessionWorkflows["verify"]}
	inside := &runSpec{setupWhere: config.SetupInside}
	inside.Wall = &wall.Docker{}
	pin := strings.Repeat("c", 64)
	before := beforeCheckLock
	before.PinnedBy.Artifact = pin
	several := []runapi.Artifact{
		{Type: pin, Name: "a", ApprovedVersion: new("c1"), Versions: []runapi.Version{{ID: "c1"}}},
		{Type: pin, Name: "b", ApprovedVersion: new("c2"), Versions: []runapi.Version{{ID: "c2"}}},
	}
	stops := []error{
		beforeSessionWall(&runSpec{}, workflows, name, false),
		beforeSessionWall(&runSpec{}, workflows, name, true),
		beforeSessionWall(inside, workflows, name, false),
		beforeSessionWall(inside, workflows, name, true),
		beforeSessionLater(workflows, name, 2, stepsRan{}, nil),
		beforeSessionLater(workflows, name, 2, stepsRan{before: &stack.BeforeSession{}, results: "/r"}, nil),
		beforeSessionLater(workflows, name, 2, stepsRan{before: workflows[name].BeforeSession, results: "/r", commits: map[string]string{".": "1"}}, nil),
	}
	for _, fromCode := range []bool{false, true} {
		_, _, written := beforeSessionVersion(nil, []string{pin}, []string{pin}, name, before, fromCode)
		_, _, none := beforeSessionVersion(nil, nil, nil, name, before, fromCode)
		_, _, many := beforeSessionVersion(several, nil, nil, name, before, fromCode)
		stops = append(stops, written, none, many)
	}
	for _, err := range stops {
		if err == nil {
			t.Fatal("no stop")
		}
		if first, _, _ := strings.Cut(err.Error(), "\n"); len("qory run: "+first) > 100 {
			t.Errorf("the first line %q has %d characters", first, len(first))
		}
	}
}
