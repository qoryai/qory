package cmd_test

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/qoryai/forager/event"
	"github.com/qoryai/forager/session"
	"github.com/qoryai/integrations/contracts"

	"github.com/qoryai/qory/cmd"
	"github.com/qoryai/qory/internal/proxygit/proxygittest"
	"github.com/qoryai/qory/internal/suite"
)

// suiteFilesOf is the names of the suite result files in the review folder of the run
// folder runDir, in order.
func suiteFilesOf(t *testing.T, runDir string) []string {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join(runDir, "review"))
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "suite-") {
			names = append(names, e.Name())
		}
	}
	return names
}

// TestAReviewAfterASessionWithNoCommitStartsWithNoSuiteResult is a write run whose session
// 1 makes no commit and has the full suite, and whose session 2 reviews. The run has no
// suite result, and HEAD is the commit that session 1 started at, so its after step runs no
// suite: it writes no suite result file and posts no verdict. The review join of that
// commit starts with no suite_result, and the review session has no after step although its
// next-session answer sets full_suite.
func TestAReviewAfterASessionWithNoCommitStartsWithNoSuiteResult(t *testing.T) {
	withSuite := strings.Replace(answerFor(2, "review-changes"), `"full_suite":false`, `"full_suite":true`, 1)
	r, joins, p := reviewRunWith(t, reviewCfg{writes: []int{}}, withSuite)
	r.wantsClose(t, event.StateSucceeded, 0)
	if len(joins) != 2 {
		t.Fatalf("%d joins, want 2\n%s", len(joins), r.out)
	}
	after := joins[0].spec.After
	if len(after) != 10 || after[5] != p.first || after[6] != "" {
		t.Errorf("session 1 has the after step %q, want the start commit %s and no tested commit", after, p.first)
	}
	if len(joins[1].spec.After) != 0 {
		t.Errorf("the review session has the after step %q, want none", joins[1].spec.After)
	}
	seen := reviewSessionOf(t, joins, 1)
	if seen.commit != p.first {
		t.Errorf("the review reads %s, want the start commit %s", seen.commit, p.first)
	}
	if seen.hasSuite {
		t.Errorf("review_session.suite_result is %q, want none", seen.suite)
	}
	if got := suiteFilesOf(t, p.h.runDir); len(got) != 0 {
		t.Errorf("the suite result files are %v, want none", got)
	}
	if strings.Contains(r.out, "for the full suite") {
		t.Errorf("qory run shows a verdict for the full suite\n%s", r.out)
	}
	wants(t, r.out, "the full suite did not run: HEAD has no new commit\n")
}

// TestASecondSessionWithNoCommitRunsNoSuiteAndKeepsTheFirstsRecord is a write run whose
// session 1 makes a commit, whose session 2 makes none, both with the full suite, and whose
// session 3 reviews. Session 1's suite is the run's suite result for the commit, so session
// 2 runs none: it writes no suite result file, posts nothing, and the review reads the file
// of session 1. Its line is that of the tested commit, which is also its start commit.
func TestASecondSessionWithNoCommitRunsNoSuiteAndKeepsTheFirstsRecord(t *testing.T) {
	var head string
	r, joins, p := reviewRunWith(t, reviewCfg{writes: []int{1}, next: func(p *pushRepo, n int) {
		if n == 2 {
			head = p.branchHead(t)
		}
	}}, fullSuiteAnswer(2, 30), answerFor(3, "review-changes"))
	r.wantsClose(t, event.StateSucceeded, 0)
	if len(joins) != 3 {
		t.Fatalf("%d joins, want 3\n%s", len(joins), r.out)
	}
	if after := joins[1].spec.After; head == "" || head == p.first || len(after) != 10 || after[5] != head || after[6] != head {
		t.Errorf("session 2 has the after step %q, want the start and the tested commit %s", after, head)
	}
	if got := suiteFilesOf(t, p.h.runDir); !slices.Equal(got, []string{"suite-1.json"}) {
		t.Errorf("the suite result files are %v, want suite-1.json alone", got)
	}
	first, err := os.ReadFile(filepath.Join(p.h.runDir, "review", "suite-1.json"))
	if err != nil {
		t.Fatal(err)
	}
	if seen := reviewSessionOf(t, joins, 2); seen.suite != string(first) || seen.commit != head {
		t.Errorf("the review reads %s with the suite result %q, want session 1's %q", seen.commit, seen.suite, first)
	}
	if got := strings.Count(r.out, "the full suite failed on"); got != 1 {
		t.Errorf("%d suites ended, want 1\n%s", got, r.out)
	}
	if got := strings.Count(r.out, "posted the verdict"); got != 1 {
		t.Errorf("%d verdicts posted, want 1\n%s", got, r.out)
	}
	wants(t, r.out, "the full suite did not run: the run has a suite result for the commit of HEAD")
	if strings.Contains(r.out, "HEAD has no new commit") {
		t.Errorf("qory run shows the line of a session with no commit\n%s", r.out)
	}
}

// TestAFirstRoundWithNoCommitDoesNotHoldBackTheNextRound is a write run whose session 1
// makes no commit and runs no suite, and whose session 2 makes a commit: the suite runs on
// the new commit, posts, and the review reads its record.
func TestAFirstRoundWithNoCommitDoesNotHoldBackTheNextRound(t *testing.T) {
	var pushed string
	r, joins, p := reviewRunWith(t, reviewCfg{writes: []int{2}, next: func(p *pushRepo, n int) {
		if n == 3 {
			pushed = p.branchHead(t)
		}
	}}, fullSuiteAnswer(2, 30), answerFor(3, "review-changes"))
	r.wantsClose(t, event.StateSucceeded, 0)
	if len(joins) != 3 {
		t.Fatalf("%d joins, want 3\n%s", len(joins), r.out)
	}
	if after := joins[1].spec.After; len(after) != 10 || after[5] != p.first || after[6] != "" {
		t.Errorf("session 2 has the after step %q, want the start commit %s and no tested commit", after, p.first)
	}
	if got := suiteFilesOf(t, p.h.runDir); !slices.Equal(got, []string{"suite-2.json"}) {
		t.Errorf("the suite result files are %v, want suite-2.json alone", got)
	}
	seen := reviewSessionOf(t, joins, 2)
	if pushed == "" || pushed == p.first || seen.commit != pushed || !strings.Contains(seen.suite, "qory-suite-head "+pushed) {
		t.Errorf("the review reads %s with the suite result %q, want the suite on the pushed commit %s", seen.commit, seen.suite, pushed)
	}
	if got := strings.Count(r.out, "posted the verdict changes-requested for the full suite"); got != 1 {
		t.Errorf("%d verdicts posted, want 1\n%s", got, r.out)
	}
}

// TestARunThatStartsAtAnEarlierRunsCommitRunsNoSuiteWhenHeadDoesNotMove is a run whose
// branch has the commit of an earlier run, as after a lost machine: the run starts there,
// its session makes no commit, and the suite does not run, although this run has no suite
// result for that commit.
func TestARunThatStartsAtAnEarlierRunsCommitRunsNoSuiteWhenHeadDoesNotMove(t *testing.T) {
	p, _ := sharedPushRepo(t)
	change := p.change
	p.change = func(d map[string]any) {
		change(d)
		d["type_settings"] = map[string]any{"full_suite": true}
	}
	suiteServed(t, p, nil)
	old := p.earlierPush(t)
	p.api.pushedCommits = fmt.Sprintf(`[{"system":%q,"path":"acme/site","collection":"R_1001","write_path":"qory/wi_8Kx2mQ4vT9","commit":%q,"run_id":"run_old","cancelled":false,"at":"2026-11-16T09:00:00Z"}]`, proxygittest.Host, old)
	var spec session.SessionSpec
	p.mountsOf = func(s session.SessionSpec) { spec = s }
	p.noOutput = true
	r := p.run(t, nil, suiteResultsIn(t, &spec, func() string { return p.h.runDir }))
	r.wantsClose(t, event.StateSucceeded, 0)
	if len(spec.After) != 10 || spec.After[5] != old || spec.After[6] != "" {
		t.Fatalf("the after step is %q, want the start commit %s and no tested commit\n%s", spec.After, old, r.out)
	}
	if got := suiteFilesOf(t, p.h.runDir); len(got) != 0 {
		t.Errorf("the suite result files are %v, want none", got)
	}
	wants(t, r.out, "the full suite did not run: HEAD has no new commit\n")
}

// TestASuiteThatDidNotStartEndsTheRunBeforeTheReview is a write run whose session 1 makes no
// commit and whose after step does not start: the run ends harness_invalid with the suite's
// line, as after a fault file, and the review does not join.
func TestASuiteThatDidNotStartEndsTheRunBeforeTheReview(t *testing.T) {
	t.Cleanup(cmd.SetGOOS("linux"))
	r, joins, _ := reviewRunWith(t, reviewCfg{writes: []int{}, result: func(func() string) func() (*session.Result, error) {
		n := numbered()
		return func() (*session.Result, error) {
			res, err := n()
			if res.Session == 1 {
				res.After = &session.AfterResult{Step: 2, State: event.StateFailed, ExitCode: -1}
			}
			return res, err
		}
	}}, answerFor(2, "review-changes"))
	if len(joins) != 1 {
		t.Fatalf("%d joins, want 1\n%s", len(joins), r.out)
	}
	r.wantsClose(t, event.StateFailed, 1)
	r.wantsReason(t, string(contracts.EndCodeHarnessInvalid))
	if r.err == nil || !strings.Contains(r.err.Error(), "The full suite's container did not start.") {
		t.Errorf("the error is %v, want the line of a suite that did not start\n%s", r.err, r.out)
	}
}

// TestAFailedSessionWithNoCommitRunsNoSuiteAndGetsNoVerdictForIt is a write run whose
// session 1 fails and makes no commit, with the full suite set and no suite result in the
// run: the suite does not run on the unchanged commit, no result file is kept, and qory
// posts no verdict for the suite. Session 2 reviews and sends the verdict of its round.
func TestAFailedSessionWithNoCommitRunsNoSuiteAndGetsNoVerdictForIt(t *testing.T) {
	withSuite := strings.Replace(answerFor(2, "review-changes"), `"full_suite":false`, `"full_suite":true`, 1)
	r, joins, p := reviewRunWith(t, reviewCfg{writes: []int{}, fail1: true}, withSuite)
	if len(joins) == 0 {
		t.Fatalf("no session joined\n%s", r.out)
	}
	if after := joins[0].spec.After; len(after) != 10 || after[5] != p.first || after[6] != "" {
		t.Errorf("session 1 has the after step %q, want the start commit %s and no tested commit", after, p.first)
	}
	if got := suiteFilesOf(t, p.h.runDir); len(got) != 0 {
		t.Errorf("the suite result files are %v, want none", got)
	}
	// The review session after it sends the verdict of its round, which has no point of the
	// suite.
	for _, v := range p.api.verdicts {
		if strings.Contains(v, "full suite") {
			t.Errorf("qory posted the verdict %s for the suite of a session that failed", v)
		}
	}
	if strings.Contains(r.out, "for the full suite") {
		t.Errorf("qory run shows a verdict for the full suite of a session that failed\n%s", r.out)
	}
}

// TestASessionWithNoCommitAfterAMergeRunsTheSuiteOnTheMerge is a write run whose session 1
// commits and runs the suite, whose session 2 reviews while the base moves, after which qory
// merges the base, and whose session 3 makes no commit. Session 3 started from session 1's
// commit, before the merge, so its suite runs on qory's merge commit, and the review in
// session 4 reads that result. The red suite on the merge commit exits suite.ExitMergeRed,
// so its after step succeeds, and qory keeps the suite red.
func TestASessionWithNoCommitAfterAMergeRunsTheSuiteOnTheMerge(t *testing.T) {
	var p *pushRepo
	var first, merged string
	joined := 0
	withSuite := strings.Replace(answerFor(3, "hello"), `"full_suite":false`, `"full_suite":true`, 1)
	r, joins, p := reviewRunWith(t, reviewCfg{
		writes: []int{1},
		setup:  func(q *pushRepo) { p = q },
		joined: func(session.SessionSpec) {
			if joined++; joined == 2 {
				moveMain(t, p, map[string]string{"base.txt": "base\n"})
			}
		},
		next: func(q *pushRepo, n int) {
			switch n {
			case 2:
				first = q.branchHead(t)
			case 3:
				merged = q.branchHead(t)
			}
		},
	}, answerFor(2, "review-changes"), withSuite, answerFor(4, "review-changes"))
	r.wantsClose(t, event.StateSucceeded, 0)
	if len(joins) != 4 {
		t.Fatalf("%d joins, want 4\n%s", len(joins), r.out)
	}
	if first == "" || merged == "" || merged == first || len(parentsOf(t, p, merged)) != 2 {
		t.Fatalf("session 1's commit %q, the commit after the merge %q\n%s", first, merged, r.out)
	}
	if s := joins[2].spec; len(s.After) != 10 || s.After[5] != first || s.After[6] != first || s.After[7] != merged || s.AfterResultExit != suite.ExitMergeRed {
		t.Errorf("session 3 has the after step %.400q and AfterResultExit %d, want the start and the tested commit %s and the merge commit %s", s.After[3:], s.AfterResultExit, first, merged)
	}
	file, err := os.ReadFile(filepath.Join(p.h.runDir, "review", "suite-3.json"))
	if err != nil || !strings.Contains(string(file), "qory-suite-head "+merged) || !strings.Contains(string(file), `"exit":1`) {
		t.Errorf("session 3's suite result file is %q (%v), want a red suite on %s", file, err, merged)
	}
	wants(t, r.out, "The checks ran on the merge of main, because the session made no commit: some failed.")
	if seen := reviewSessionOf(t, joins, 3); seen.commit != merged || !seen.hasSuite || !strings.Contains(seen.suite, "qory-suite-head "+merged) {
		t.Errorf("the review reads %s with the suite result %q, want the suite on %s", seen.commit, seen.suite, merged)
	}
}

// TestASessionWithNoCommitAfterThePushStepsMergeEndsItsAfterStepSucceeded is a write run
// whose session 1 commits while the base moves, so the push step after it merges the base,
// and whose session 2 makes no commit. Session 2's red suite runs on qory's merge commit,
// exits suite.ExitMergeRed, and ends its after step succeeded, and qory keeps the suite red.
func TestASessionWithNoCommitAfterThePushStepsMergeEndsItsAfterStepSucceeded(t *testing.T) {
	var p *pushRepo
	var merged string
	joined := 0
	withSuite := strings.Replace(answerFor(2, "hello"), `"full_suite":false`, `"full_suite":true`, 1)
	r, joins, p := reviewRunWith(t, reviewCfg{
		writes: []int{1},
		setup:  func(q *pushRepo) { p = q },
		joined: func(session.SessionSpec) {
			if joined++; joined == 1 {
				moveMain(t, p, map[string]string{"base.txt": "base\n"})
			}
		},
		next: func(q *pushRepo, n int) {
			if n == 2 {
				merged = q.branchHead(t)
			}
		},
	}, withSuite)
	r.wantsClose(t, event.StateSucceeded, 0)
	if len(joins) != 2 {
		t.Fatalf("%d joins, want 2\n%s", len(joins), r.out)
	}
	if merged == "" || len(parentsOf(t, p, merged)) != 2 {
		t.Fatalf("the commit after the push step %q is no merge\n%s", merged, r.out)
	}
	if s := joins[1].spec; len(s.After) != 10 || s.After[7] != merged || s.AfterResultExit != suite.ExitMergeRed {
		t.Errorf("session 2 has the merge commit %q and AfterResultExit %d, want %s and %d", s.After[7], s.AfterResultExit, merged, suite.ExitMergeRed)
	}
	file, err := os.ReadFile(filepath.Join(p.h.runDir, "review", "suite-2.json"))
	if err != nil || !strings.Contains(string(file), "qory-suite-head "+merged) || !strings.Contains(string(file), `"exit":1`) {
		t.Errorf("session 2's suite result file is %q (%v), want a red suite on %s", file, err, merged)
	}
	wants(t, r.out, "The checks ran on the merge of main, because the session made no commit: some failed.")
}

// TestAReviewAfterChangesLeftBySessionWithNoCommitStopsWithTheirText is a write run whose
// session 1 makes no commit and leaves a file uncommitted: its after step runs no suite, the
// push step commits the file on top of the start commit, and the review join stops with the
// text of changes left, with that start commit on line 2.
func TestAReviewAfterChangesLeftBySessionWithNoCommitStopsWithTheirText(t *testing.T) {
	joined := 0
	r, joins, p := reviewRunWith(t, reviewCfg{
		writes: []int{},
		joined: func(spec session.SessionSpec) {
			if joined++; joined == 1 {
				writeFile(t, filepath.Join(spec.Dir, "left.txt"), "left\n")
			}
		},
	}, answerFor(2, "review-changes"))
	if len(joins) != 1 {
		t.Fatalf("%d joins, want 1\n%s", len(joins), r.out)
	}
	r.wantsClose(t, event.StateFailed, 1)
	head := p.branchHead(t)
	want := "The agent left changes uncommitted,\n  so the suite did not run on the pushed commit and the review did not start\n" +
		"  The push committed them as " + head + " on top of " + p.first + ", the commit the session started from; the code is used"
	if r.err == nil || r.err.Error() != want {
		t.Errorf("the error is %v, want %q\n%s", r.err, want, r.out)
	}
}

// TestAFolderWithNoNewCommitRunsNoSuiteAndItsReviewReadsNone is a write run on the change
// request #34 in the working folder and #35 in its folder, both with a test: session 1
// commits in the working folder alone, so the folder's suite does not run, and the review
// join in session 2 reads the working folder's suite and none of the folder.
func TestAFolderWithNoNewCommitRunsNoSuiteAndItsReviewReadsNone(t *testing.T) {
	withSetsid(t)
	name := cmd.ChangeRequestName("R_1001", "#35")
	r, joins, _ := reviewRunWith(t, reviewCfg{writes: []int{1}, setup: func(q *pushRepo) {
		own := strings.TrimPrefix(proxygittest.Git(t, q.bare, "show", "main:qory.yaml"), suiteCommands)
		personBranch(t, q, "main", "pr-34", "a.txt", "a\n")
		personBranch(t, q, "main", "pr-35", "qory.yaml", "commands:\n  test: exit 9\n"+own)
		change := q.change
		q.change = func(d map[string]any) {
			if change != nil {
				change(d)
			}
			listing(map[string]any{"ref": "#34", "write_path": "pr-34", "why": "source"},
				map[string]any{"ref": "#35", "write_path": "pr-35", "why": "named"})(d)
			// A run with a next session is a shared one.
			d["shared_run"] = true
		}
	}}, answerFor(2, "review-changes"))
	r.wantsClose(t, event.StateSucceeded, 0)
	if len(joins) != 2 {
		t.Fatalf("%d joins, want 2\n%s", len(joins), r.out)
	}
	wants(t, r.out, "the full suite of "+name+" did not run: its HEAD has no new commit\n")
	seen := reviewSessionOf(t, joins, 1)
	if !seen.hasSuite {
		t.Errorf("the review has no suite_result of the working folder\n%s", r.out)
	}
	rs, _ := joins[1].qory["review_session"].(map[string]any)
	repos, _ := rs["repositories"].([]any)
	var entry map[string]any
	if len(repos) == 1 {
		entry, _ = repos[0].(map[string]any)
	}
	if entry == nil || entry["name"] != name {
		t.Fatalf("review_session.repositories is %v, want the entry of %s", repos, name)
	}
	if got, has := entry["suite_result"]; has {
		t.Errorf("the folder's entry has suite_result %v, want none", got)
	}
}

// withSetsid puts a setsid first on PATH when this machine has none, as macOS does: a script
// that runs perl's setsid, as the image's setsid does. The after step of folders needs it.
func withSetsid(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("setsid"); err == nil {
		return
	}
	bin := t.TempDir()
	writeFile(t, filepath.Join(bin, "setsid"), "#!/bin/sh\nexec perl -MPOSIX -e 'POSIX::setsid() or die \"setsid: $!\"; exec @ARGV or die \"exec: $!\"' -- \"$@\"\n")
	if err := os.Chmod(filepath.Join(bin, "setsid"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
}

// TestASessionWithNoCommitAfterAReadingSessionRunsTheSuiteOnTheMergeBeforeIt is a write run
// whose session 1 commits while the base moves, so the push step after it merges the base.
// Session 2 is a reading session, and session 3 makes no commit. Session 3 starts from session
// 1's commit, as it does with no session between them, so its suite runs on qory's merge
// commit, and the review in session 4 reads that result.
func TestASessionWithNoCommitAfterAReadingSessionRunsTheSuiteOnTheMergeBeforeIt(t *testing.T) {
	var p *pushRepo
	var merged string
	joined := 0
	withSuite := strings.Replace(answerFor(3, "hello"), `"full_suite":false`, `"full_suite":true`, 1)
	r, joins, p := reviewRunWith(t, reviewCfg{
		writes: []int{1},
		setup:  func(q *pushRepo) { p = q },
		joined: func(session.SessionSpec) {
			if joined++; joined == 1 {
				moveMain(t, p, map[string]string{"base.txt": "base\n"})
			}
		},
		next: func(q *pushRepo, n int) {
			if n == 2 {
				merged = q.branchHead(t)
			}
		},
	}, answerFor(2, "plain-read"), withSuite, answerFor(4, "review-changes"))
	r.wantsClose(t, event.StateSucceeded, 0)
	if len(joins) != 4 {
		t.Fatalf("%d joins, want 4\n%s", len(joins), r.out)
	}
	parents := parentsOf(t, p, merged)
	if merged == "" || len(parents) != 2 {
		t.Fatalf("the commit after the push step %q is no merge\n%s", merged, r.out)
	}
	if s := joins[2].spec; len(s.After) != 10 || s.After[5] != parents[0] || s.After[7] != merged || s.AfterResultExit != suite.ExitMergeRed {
		t.Errorf("session 3 has the after step %.400q and AfterResultExit %d, want the start commit %s and the merge commit %s", s.After, s.AfterResultExit, parents[0], merged)
	}
	wants(t, r.out, "The checks ran on the merge of main, because the session made no commit: some failed.")
	if seen := reviewSessionOf(t, joins, 3); seen.commit != merged || !seen.hasSuite || !strings.Contains(seen.suite, "qory-suite-head "+merged) {
		t.Errorf("the review reads %s with the suite result %q, want the suite on %s", seen.commit, seen.suite, merged)
	}
}
