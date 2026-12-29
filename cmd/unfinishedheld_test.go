package cmd_test

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/qoryai/forager/event"
	"github.com/qoryai/forager/session"
	"github.com/qoryai/integrations/contracts"

	"github.com/qoryai/qory/cmd"
)

// unfinishedHeld is the line of the step that holds unfinished work back.
const unfinishedHeld = "qory run: The work is not finished, so qory did not push it.\n"

// TestUnfinishedWorkIsHeld is a run whose documents set unfinished_held, and whose second session
// commits and leaves files uncommitted: when that session or the run ends with a failure known
// before the push, the forge keeps session 1's commit alone. With no failure, the push has the
// work of session 2.
func TestUnfinishedWorkIsHeld(t *testing.T) {
	const failure, merge = "harness_invalid", "repository_check_failed"
	for name, c := range map[string]struct {
		// suite is whether the sessions run the full suite, and noSuite whether session 2's
		// cannot run.
		suite, noSuite bool
		// fails is whether session 2 fails, and work what it does after its commit.
		fails bool
		work  func(p *pushRepo, dir string)
		// reason is the reason of the close, "" for none.
		reason string
		pushes bool
	}{
		"a session that fails":              {fails: true},
		"a session that fails with a suite": {fails: true, suite: true},
		"a fault file": {reason: failure, work: func(_ *pushRepo, dir string) {
			writeFile(t, filepath.Join(dir, ".qory", "outbox", "fault.json"), faultFile(faultReason))
		}},
		"a suite that cannot run":              {suite: true, noSuite: true, reason: failure},
		"a commit that the check refuses":      {reason: string(contracts.EndCodePushKeyFound), work: func(_ *pushRepo, dir string) { writeFile(t, filepath.Join(dir, "key.txt"), anthropicKey+"\n") }},
		"a merge that fails":                   {suite: true, reason: merge, work: func(p *pushRepo, _ string) { startsAnotherHistory(t, p) }},
		"a session that succeeds":              {pushes: true},
		"a session that succeeds with a suite": {suite: true, pushes: true},
	} {
		t.Run(name, func(t *testing.T) {
			second := strings.Replace(laterAnswer(2, "claude", "example-provider-2", 30), `"full_suite":false`, fmt.Sprintf(`"full_suite":%v`, c.suite), 1)
			p, _, _ := testedRepo(t, suiteEnd{}, second)
			change := p.change
			p.change = func(d map[string]any) {
				change(d)
				d["unfinished_held"] = true
				d["type_settings"] = map[string]any{"full_suite": c.suite}
			}
			n, first := 0, ""
			result := numbered()
			r := p.run(t, func(dir string) {
				if n++; n == 1 {
					writeFile(t, filepath.Join(dir, "first.txt"), "first\n")
					commitAll(t, dir, "Add a first file")
					return
				}
				first = p.branchHead(t)
				writesAndCommits(t)(dir)
				if c.work != nil {
					c.work(p, dir)
				}
				if c.noSuite {
					t.Cleanup(cmd.SetRunAfter(func(context.Context, session.AfterSpec) (*session.AfterResult, error) {
						return &session.AfterResult{Step: 100, State: event.StateFailed, ExitCode: 125}, nil
					}))
				}
			}, func() (*session.Result, error) {
				res, err := result()
				if res.Session == 2 && c.fails {
					res.State, res.ExitCode = event.StateFailed, 3
				}
				return res, err
			})
			head := p.branchHead(t)
			if first == "" || (head != first) != c.pushes {
				t.Errorf("the forge has the branch at %q after session 1 and at %q after the run\n%s", first, head, r.out)
			}
			if c.pushes {
				r.wantsClose(t, event.StateSucceeded, 0)
				lacks(t, r.out, unfinishedHeld)
				return
			}
			if len(r.closes) != 1 || r.closes[0].State != event.StateFailed || r.closes[0].Reason != c.reason {
				t.Errorf("the run closed with %+v, want failed with the reason %q\n%s", r.closes, c.reason, r.out)
			}
			wants(t, r.out, unfinishedHeld)
			// The commit step says it for a commit that the check refuses.
			steps := stepNames(r, event.StepPush)
			if refused := c.reason == string(contracts.EndCodePushKeyFound); refused && len(steps) != 1 ||
				!refused && (len(steps) != 2 || steps[1] != "Not pushed: the run did not finish") {
				t.Errorf("the push steps are %q, want session 1's and the one that pushes nothing", steps)
			}
		})
	}
}
