package cmd_test

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/qoryai/forager/event"
	"github.com/qoryai/forager/session"
)

// runEnds is the next-session answers of a run that ends at the first request after session 1.
var runEnds = []string{`{"next":"end"}`}

// filmLock is the lock of a run with the locked checks ac-1-1 and ac-2-1 and a put_back of the
// whole repository from the start commit for both, and with the step film of the harness.
func filmLock(p *pushRepo) string {
	return fmt.Sprintf(`{"criteria": {"version": 3}, "step_manifest": {"steps": [`+
		`{"id": "ac-1-1", "command": "sh run.sh", "result_file": "out/ac-1-1.json", "minutes": 5, "read_only": []}, `+
		`{"id": "ac-2-1", "command": "sh run.sh", "result_file": "out/ac-2-1.json", "minutes": 5, "read_only": []}, `+
		`{"id": "film", "command": "sh film.sh", "result_file": "out/film.json", "minutes": 5, "read_only": [], "harness": true}], `+
		`"put_back": {"base": [{"commit": %q}], "folders": [{"path": "."}], "keep": [], "steps": ["ac-1-1", "ac-2-1"]}}}`, p.first)
}

// TestFailedChecksReturnTheWorkItemWithNoSession is two Verify runs on one work item. In the
// first, two locked checks fail and the step film has one failed scenario, on a branch that
// qory merged the base into: no session joins, the findings have the three causes, and qory
// sends one changes-requested, then the request after session 1 with the draft version. The
// run succeeds. In the second, every step passes: the sessions run, and the review after them
// closes the findings and sends passed.
func TestFailedChecksReturnTheWorkItemWithNoSession(t *testing.T) {
	l := &liveLedger{}
	// Each run is a subtest, so each starts from the test's working folder.
	t.Run("the checks fail", func(t *testing.T) {
		var bodies []map[string]any
		r, joins, p, _, _ := verifyReviewRun(t, l, verifyReview{answers: runEnds, canReturn: "true", lock: filmLock,
			work: func(p *pushRepo) string {
				head := verifyWork(t, p, true)
				moveMain(t, p, map[string]string{"base.txt": "base\n"})
				asked := p.nextSession
				p.nextSession = func(ctx context.Context, body []byte) ([]byte, error) {
					var b map[string]any
					if err := json.Unmarshal(body, &b); err != nil {
						return nil, err
					}
					bodies = append(bodies, b)
					return asked(ctx, body)
				}
				return head
			},
			stepExit: func(name string) int {
				if strings.Contains(name, "ac-") {
					return 1
				}
				return 0
			},
			ran: func(spec session.StepSpec) {
				if strings.Contains(spec.Name, "film") {
					writeFile(t, filepath.Join(spec.Dir, "out", "film.json"),
						`{"films":1,"failed_scenarios":[{"scenario":"scenario-1","title":"Read the new hours","cause":"Step 2: The page showed an error."}]}`)
				}
			}})
		r.wantsClose(t, event.StateSucceeded, 0)
		if len(joins) != 0 {
			t.Errorf("%d sessions joined, want none\n%s", len(joins), r.out)
		}
		wants(t, r.out, "A check or a demo failed before session 1, so no session starts.")
		got := map[string]string{}
		for _, f := range l.got.Findings {
			got[f.Point+" "+f.Problem] = f.Proof
		}
		proof := func(id string) string {
			return "Locked check " + id + " failed with exit status 1.\nLocked check " + id + " failed with exit status 1 in the put-back copy."
		}
		record := func(id string) string {
			return "The step's record is first/" + id + "/result.json in the step results, and its output is first/" + id + "/log."
		}
		want := map[string]string{
			"AC-1 is not met. A check of AC-1 failed with exit status 1.":                               proof("ac-1-1"),
			"AC-2 is not met. A check of AC-2 failed with exit status 1.":                               proof("ac-2-1"),
			`Demo "Read the new hours" failed. Step 2: The page showed an error.`:                       "Step 2: The page showed an error.",
			"A check of AC-1 failed with exit status 1. Locked check ac-1-1 failed with exit status 1.": record("ac-1-1"),
			"A check of AC-2 failed with exit status 1. Locked check ac-2-1 failed with exit status 1.": record("ac-2-1"),
		}
		if !maps.Equal(got, want) || len(l.got.Findings) != len(want) {
			t.Errorf("the findings are\n%q, want\n%q", got, want)
		}
		if len(p.api.verdicts) != 1 || verdictOf(t, p.api.verdicts[0]) != "changes-requested" {
			t.Errorf("the verdicts are %v, want one changes-requested", p.api.verdicts)
		}
		if len(bodies) != 1 || bodies[0]["session"] != 1.0 || bodies[0]["state"] != "succeeded" ||
			bodies[0]["draft_version"] != p.branchHead(t) || bodies[0]["base"] != nil {
			t.Errorf("the requests are %v, want one after session 1, succeeded, with the draft version %s alone", bodies, p.branchHead(t))
		}
	})
	// The next run is on another repository, which has no commit of the stored base.
	l.got.Bases = nil
	t.Run("the checks pass", func(t *testing.T) {
		r, joins, p, _, _ := verifyReviewRun(t, l, verifyReview{lock: filmLock, criteriaDoc: twoCriteria, verification: func(head string) []byte {
			return verificationFor(head, metRow+`,{"criterion":"ac-2","state":"met","evidence":"The locked check passed."}`, "")
		}})
		r.wantsClose(t, event.StateSucceeded, 0)
		if len(joins) != 2 {
			t.Errorf("%d sessions joined, want Verify's and the review\n%s", len(joins), r.out)
		}
		for _, f := range l.got.Findings {
			if f.State != "fixed" {
				t.Errorf("the finding %q is %s, want fixed", f.Point, f.State)
			}
		}
		if len(p.api.verdicts) != 1 || verdictOf(t, p.api.verdicts[0]) != "passed" {
			t.Errorf("the verdicts are %v, want one passed", p.api.verdicts)
		}
	})
}

// TestAFailedCheckInThePutBackCopyReturnsTheWorkItem is a Verify run whose locked check
// passes on the commit and fails in the put-back copy alone: no session joins, and the one
// finding has the files that were put back.
func TestAFailedCheckInThePutBackCopyReturnsTheWorkItem(t *testing.T) {
	l := &liveLedger{}
	r, joins, p, _, _ := verifyReviewRun(t, l, verifyReview{answers: runEnds, canReturn: "true", lock: filmLock, stepExit: func(name string) int {
		if strings.Contains(name, "second/ac-1-1") {
			return 1
		}
		return 0
	}})
	r.wantsClose(t, event.StateSucceeded, 0)
	if len(joins) != 0 {
		t.Errorf("%d sessions joined, want none\n%s", len(joins), r.out)
	}
	const problem = "A check of AC-1 failed with exit status 1 in the put-back copy."
	const proof = "Locked check ac-1-1 failed with exit status 1 in the put-back copy.\n" +
		`Files put back to their base for the put-back copy: "earlier.txt".`
	if len(l.got.Findings) != 1 || l.got.Findings[0].Problem != problem || l.got.Findings[0].Proof != proof {
		t.Errorf("the findings are %+v, want one with the problem %q and the proof %q", l.got.Findings, problem, proof)
	}
	if len(p.api.verdicts) != 1 || verdictOf(t, p.api.verdicts[0]) != "changes-requested" {
		t.Errorf("the verdicts are %v, want one changes-requested", p.api.verdicts)
	}
}

// TestAFailedCheckOfAWorkItemThatCannotReturnStartsTheSessions is a Verify run whose locked
// check fails and whose work item cannot return: Verify's session starts with no line,
// finding or verdict before it, and the review after it raises the findings and sends the
// verdict.
func TestAFailedCheckOfAWorkItemThatCannotReturnStartsTheSessions(t *testing.T) {
	for name, canReturn := range map[string]string{"false": "false", "missing": ""} {
		t.Run(name, func(t *testing.T) {
			l := &liveLedger{}
			var api *pushAPI
			joined := 0
			r, joins, p, _, _ := verifyReviewRun(t, l, verifyReview{canReturn: canReturn, exit: 1,
				lock: func(p *pushRepo) string {
					api = p.api
					return stepsLock(3, "ac-1-1")
				},
				verification: func(head string) []byte {
					return verificationFor(head, `{"criterion":"ac-1","state":"not_met","evidence":"The check failed."}`, "")
				},
				joined: func(session.SessionSpec) {
					if joined++; joined == 1 && (len(l.posts) != 0 || len(api.verdicts) != 0) {
						t.Errorf("before session 1 the run posted %+v and the verdicts %q, want none", l.posts, api.verdicts)
					}
				}})
			r.wantsClose(t, event.StateSucceeded, 0)
			if len(joins) != 2 || joins[1].seen == nil {
				t.Fatalf("%d sessions joined, want Verify's and the review\n%s", len(joins), r.out)
			}
			if strings.Contains(r.out, "no session starts") {
				t.Errorf("the run says that no session starts:\n%s", r.out)
			}
			want := []string{"locked-checks: AC-1 is not met.", "locked-checks: A check of AC-1 failed with exit status 1."}
			if got := l.points(); !slices.Equal(got, want) {
				t.Errorf("the raises are %q, want %q", got, want)
			}
			if len(p.api.verdicts) != 1 || verdictOf(t, p.api.verdicts[0]) != "changes-requested" {
				t.Errorf("the verdicts are %v, want one changes-requested", p.api.verdicts)
			}
		})
	}
}

// TestChecksThatPassedReadTheWorkItemNoMore: a failed check reads the work item once before
// session 1, and checks that passed do not.
func TestChecksThatPassedReadTheWorkItemNoMore(t *testing.T) {
	reads := map[int]int{}
	for _, exit := range []int{0, 1} {
		t.Run(fmt.Sprintf("exit %d", exit), func(t *testing.T) {
			var api *pushAPI
			joined := 0
			verifyReviewRun(t, &liveLedger{}, verifyReview{exit: exit,
				lock: func(p *pushRepo) string {
					api = p.api
					return stepsLock(3, "ac-1-1")
				},
				joined: func(session.SessionSpec) {
					if joined++; joined == 1 {
						reads[exit] = api.workItems
					}
				}})
		})
	}
	if reads[0] == 0 || reads[1] != reads[0]+1 {
		t.Errorf("before session 1 the work item was read %d times with checks that passed and %d with a failed one, want one more", reads[0], reads[1])
	}
}

// TestASessionAfterAFailedCheckOfAWorkItemThatCanReturnEndsTheRunFailed is a Verify run whose
// locked check failed and whose work item can return, but whose next-session answer starts a
// session: no session joins, and the run fails.
func TestASessionAfterAFailedCheckOfAWorkItemThatCanReturnEndsTheRunFailed(t *testing.T) {
	r, joins, _, _, _ := verifyReviewRun(t, &liveLedger{}, verifyReview{canReturn: "true", exit: 1,
		lock: func(*pushRepo) string { return stepsLock(3, "ac-1-1") }})
	r.wantsClose(t, event.StateFailed, 1)
	if len(joins) != 0 {
		t.Errorf("%d sessions joined, want none\n%s", len(joins), r.out)
	}
	wants(t, r.out, "Qory Apiary started a session after the failed check, although the work item can return; the code is used")
}

// TestAFailedCheckInARunOfOneSessionStartsIt is a run whose documents do not set shared_run,
// with a failed locked check: it has no next-session request, so its session joins, and qory
// posts no finding of the check.
func TestAFailedCheckInARunOfOneSessionStartsIt(t *testing.T) {
	l := &liveLedger{}
	s := newStepsRepo(t, nil, lockOf{stepsLock(3, "ac-1-1"), "write-checks"})
	s.api.setRound(1, 2)
	s.api.canReturn = "true"
	s.findings, s.postFindings = l.get, l.post
	s.runStep = func(context.Context, session.StepSpec) (*session.StepResult, error) {
		return &session.StepResult{Step: 1, ExitCode: 1}, nil
	}
	r := s.run(t, nil, nil)
	r.wantsClose(t, event.StateSucceeded, 0)
	if s.session == nil {
		t.Errorf("no session joined\n%s", r.out)
	}
	if len(l.got.Findings) != 0 {
		t.Errorf("the findings are %+v, want none", l.got.Findings)
	}
}
