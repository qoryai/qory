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

// TestABeforeSessionWorkflowStartsOnlyAsSession1 is session 1, 2 and 3 of a run: verify
// passes as session 1 and stops as a later session, with the fix first, the session's
// number, [codeUsed] and harness_invalid; fix passes as any session.
func TestABeforeSessionWorkflowStartsOnlyAsSession1(t *testing.T) {
	if err := beforeSessionLater(beforeSessionWorkflows, "verify", 1); err != nil {
		t.Errorf("session 1 stops: %v", err)
	}
	for _, n := range []int{2, 3} {
		err := beforeSessionLater(beforeSessionWorkflows, "verify", n)
		want := "Put the workflow first in its stage's sequence, outside any loop.\n" +
			"  The workflow verify has steps before its session, and the process starts it as session " + strconv.Itoa(n) + " of the run, where those steps cannot run" + codeUsed
		if err == nil || err.Error() != want || !endCodeIs(err, contracts.EndCodeHarnessInvalid) {
			t.Errorf("session %d: the stop is %#v, want %q with harness_invalid", n, err, want)
		}
		for _, name := range []string{"fix", "undeclared"} {
			if err := beforeSessionLater(beforeSessionWorkflows, name, n); err != nil {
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
		beforeSessionLater(workflows, name, 2),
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
