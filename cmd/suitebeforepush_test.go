package cmd_test

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"

	"github.com/qoryai/forager/event"
	"github.com/qoryai/forager/session"

	"github.com/qoryai/qory/cmd"
	"github.com/qoryai/qory/internal/compose"
	"github.com/qoryai/qory/internal/proxygit/proxygittest"
	"github.com/qoryai/qory/internal/suite"
)

// workSteps is the kind of each step of r after the first merge step that commits, merges, tests
// or pushes, in the order they started; a hook's step is "host".
func workSteps(r pushed) []string {
	var out []string
	for _, e := range r.steps {
		if e.Type == "step_started" && slices.Contains([]string{event.StepCommit, event.StepMerge, event.StepAfter, event.StepHost, event.StepPush}, e.Kind) {
			out = append(out, e.Kind)
		}
	}
	return slices.Delete(out, 0, min(len(out), slices.Index(out, event.StepMerge)+1))
}

// testedRepo is a [mergeRepo] whose sessions run the full suite. suites gets, for each after
// step, the work branch's head at the forge as the step started and HEAD of the working folder.
func testedRepo(t *testing.T, end suiteEnd, answers ...string) (p *pushRepo, bodies func() []map[string]any, suites *[][2]string) {
	t.Helper()
	p, bodies = mergeRepo(t, answers...)
	change := p.change
	p.change = func(d map[string]any) {
		change(d)
		d["type_settings"] = map[string]any{"full_suite": true}
	}
	suiteServed(t, p, nil)
	suites = &[][2]string{}
	suiteAfter(t, func() string { return p.h.runDir }, end, func(spec session.AfterSpec) {
		*suites = append(*suites, [2]string{p.branchHead(t), gitHead(t, spec.Dir)})
	})
	return p, bodies, suites
}

// TestTheSuiteRunsOnTheMergeBeforeThePush is a run whose base moves during its session: the
// suite runs once, on qory's merge commit, before the forge has any commit of the session. Red,
// its verdict comes before the push, which pushes that merge commit all the same.
func TestTheSuiteRunsOnTheMergeBeforeThePush(t *testing.T) {
	for name, exit := range map[string]int{"red": 1, "green": 0} {
		t.Run(name, func(t *testing.T) {
			p, _, suites := testedRepo(t, suiteEnd{exit: exit})
			r := p.run(t, func(d string) {
				writeFile(t, filepath.Join(d, "first.txt"), "first\n")
				commitAll(t, d, "Add a first file")
				moveMain(t, p, map[string]string{"base.txt": "base\n"})
			}, numbered())
			r.wantsClose(t, event.StateSucceeded, 0)
			if got, want := workSteps(r), []string{event.StepCommit, event.StepMerge, event.StepAfter, event.StepPush}; !slices.Equal(got, want) {
				t.Errorf("the steps are %q, want %q\n%s", got, want, r.out)
			}
			head := p.branchHead(t)
			if len(*suites) != 1 || (*suites)[0] != [2]string{"", head} {
				t.Errorf("the suites ran at the forge's and the folder's heads %q, want none and %s", *suites, head)
			}
			if len(parentsOf(t, p, head)) != 2 {
				t.Errorf("the pushed commit %s is no merge", head)
			}
			if posted := len(p.api.verdicts); posted != exit {
				t.Errorf("%d verdicts posted, want %d\n%s", posted, exit, r.out)
			}
		})
	}
}

// TestAReviewStartsAfterASuiteOnTheMerge is a run whose base moves during session 1, which leaves
// a file uncommitted: the review join of session 2 reads the pushed merge commit and the suite's
// result for it.
func TestAReviewStartsAfterASuiteOnTheMerge(t *testing.T) {
	var p *pushRepo
	joined := 0
	r, joins, p := reviewRunWith(t, reviewCfg{
		writes: []int{1}, green: true,
		setup: func(q *pushRepo) { p = q },
		joined: func(spec session.SessionSpec) {
			if joined++; joined == 1 {
				writeFile(t, filepath.Join(spec.Dir, "left.txt"), "left\n")
				moveMain(t, p, map[string]string{"base.txt": "base\n"})
			}
		},
	}, answerFor(2, "review-changes"))
	r.wantsClose(t, event.StateSucceeded, 0)
	if len(joins) != 2 {
		t.Fatalf("%d joins, want 2\n%s", len(joins), r.out)
	}
	head := p.branchHead(t)
	if seen := reviewSessionOf(t, joins, 1); seen.commit != head || !strings.Contains(seen.suite, suite.HeadMarker+head) {
		t.Errorf("the review reads %s with the suite result %q, want both of %s", seen.commit, seen.suite, head)
	}
	if got := proxygittest.Git(t, p.bare, "show", head+":left.txt", head+":base.txt"); got != "left\nbase" {
		t.Errorf("the pushed commit has %q", got)
	}
}

// TestAConflictIsTestedAndPushedWithoutTheMerge is a run whose base moves into a conflict during
// session 1: the suite runs on the session's commit, which is pushed, and session 2 starts with
// the merge in progress.
func TestAConflictIsTestedAndPushedWithoutTheMerge(t *testing.T) {
	p, bodies, suites := testedRepo(t, suiteEnd{}, laterAnswer(2, "claude", "example-provider-2", 30))
	joins := 0
	var first, open string
	r := p.run(t, func(d string) {
		if joins++; joins == 2 {
			open = proxygittest.Git(t, d, "rev-parse", "MERGE_HEAD")
			return
		}
		writeFile(t, filepath.Join(d, "README.md"), "the session\n")
		commitAll(t, d, "Change the readme")
		first = gitHead(t, d)
		moveMain(t, p, map[string]string{"README.md": "the base\n"})
	}, numbered())
	if joins != 2 {
		t.Fatalf("%d joins, want 2\n%s", joins, r.out)
	}
	if len(*suites) == 0 || (*suites)[0] != [2]string{"", first} {
		t.Errorf("the suites ran at %q, want the first at the session's commit %s", *suites, first)
	}
	if got, want := workSteps(r)[:4], []string{event.StepCommit, event.StepMerge, event.StepAfter, event.StepPush}; !slices.Equal(got, want) {
		t.Errorf("the steps are %q, want %q first", got, want)
	}
	wants(t, r.out, "Conflicts with main in: README.md.")
	if b := bodies()[0]; b["base"] != "conflicted" || b["base_version"] != open || b["draft_version"] != first {
		t.Errorf("the request has %v, want the conflict with %s at %s", b, open, first)
	}
}

// TestASessionWithNoCommitRunsTheSuiteOnTheMergeThatFollowsIt is a run whose session makes no
// commit while the base moves: the suite runs on qory's merge commit, and a red one is the base's.
func TestASessionWithNoCommitRunsTheSuiteOnTheMergeThatFollowsIt(t *testing.T) {
	p, _, suites := testedRepo(t, suiteEnd{exit: 1})
	r := p.run(t, func(string) { moveMain(t, p, map[string]string{"base.txt": "base\n"}) }, numbered())
	r.wantsClose(t, event.StateSucceeded, 0)
	if head := p.branchHead(t); len(*suites) != 1 || (*suites)[0][1] != head {
		t.Errorf("the suites ran at %q, want one at %s", *suites, head)
	}
	wants(t, r.out, "The checks ran on the merge of main, because the session made no commit: some failed.")
}

// TestAHookRunsOnTheMergeBeforeThePush is a run of several sessions with a hook at the session's
// end and no suite, whose base moves during the session: the hook sees the base's file, and runs
// before the push.
func TestAHookRunsOnTheMergeBeforeThePush(t *testing.T) {
	p, _ := sharedPushRepoWith(t, map[string]string{"scripts/check.sh": "#!/bin/sh\n"}, nil)
	p.noOutput = true
	t.Cleanup(cmd.SetReadHooks(func(string) ([]compose.Hook, error) { return []compose.Hook{pushHook}, nil }))
	var saw []string
	t.Cleanup(cmd.SetHookContainer(func(dir string) int {
		saw = append(saw, p.branchHead(t), gitHead(t, dir))
		return 0
	}))
	verdictAPI(p)
	r := p.run(t, func(d string) {
		writeFile(t, filepath.Join(d, "first.txt"), "first\n")
		commitAll(t, d, "Add a first file")
		moveMain(t, p, map[string]string{"base.txt": "base\n"})
	}, numbered())
	r.wantsClose(t, event.StateSucceeded, 0)
	if head := p.branchHead(t); !slices.Equal(saw, []string{"", head}) || len(parentsOf(t, p, head)) != 2 {
		t.Errorf("the hook saw the forge's and the folder's heads %q, want none and the merge %s", saw, head)
	}
	if got, want := workSteps(r), []string{event.StepCommit, event.StepMerge, event.StepHost, event.StepPush}; !slices.Equal(got, want) {
		t.Errorf("the steps are %q, want %q", got, want)
	}
}

// TestAStopDuringTheSuiteStillPushesTheMerge is a run that gets a signal while the suite runs on
// qory's merge commit: the commit is pushed, and the run closes cancelled.
func TestAStopDuringTheSuiteStillPushesTheMerge(t *testing.T) {
	p, _, _ := testedRepo(t, suiteEnd{})
	var tested string
	t.Cleanup(cmd.SetRunAfter(func(ctx context.Context, spec session.AfterSpec) (*session.AfterResult, error) {
		tested = gitHead(t, spec.Dir)
		if err := syscall.Kill(os.Getpid(), syscall.SIGTERM); err != nil {
			t.Fatal(err)
		}
		<-ctx.Done()
		return &session.AfterResult{Step: 100, State: event.StateCancelled, ExitCode: -1}, nil
	}))
	r := p.run(t, func(d string) {
		writeFile(t, filepath.Join(d, "first.txt"), "first\n")
		commitAll(t, d, "Add a first file")
		moveMain(t, p, map[string]string{"base.txt": "base\n"})
	}, numbered())
	r.wantsReason(t, event.ReasonInterrupted)
	if head := p.branchHead(t); head == "" || head != tested {
		t.Errorf("the branch is at %q, want the merge %s\n%s", head, tested, r.out)
	}
}

// TestWhatTheSuiteLeavesIsNeverPushed is a run of two sessions whose suite after session 1 commits
// and then leaves a file: qory pushes the commit that the suite ran on, and the file is in no
// commit, also not after session 2, which leaves a file of its work.
func TestWhatTheSuiteLeavesIsNeverPushed(t *testing.T) {
	p, _, _ := testedRepo(t, suiteEnd{}, fullSuiteAnswer(2, 30))
	step := 100
	var tested []string
	t.Cleanup(cmd.SetRunAfter(func(_ context.Context, spec session.AfterSpec) (*session.AfterResult, error) {
		step++
		tested = append(tested, gitHead(t, spec.Dir))
		res, out := runAfterStep(t, spec, suiteEnd{}, step)
		appendAfterEvents(t, p.h.runDir, step, out)
		if len(tested) == 1 {
			writeFile(t, filepath.Join(spec.Dir, "coverage.txt"), "covered\n")
			writeFile(t, filepath.Join(spec.Dir, "README.md"), "the suite\n")
		}
		return res, nil
	}))
	joins := 0
	var first string
	r := p.run(t, func(d string) {
		if joins++; joins == 1 {
			writeFile(t, filepath.Join(d, "first.txt"), "first\n")
			commitAll(t, d, "Add a first file")
			return
		}
		first = p.branchHead(t)
		writeFile(t, filepath.Join(d, "second.txt"), "second\n")
	}, numbered())
	r.wantsClose(t, event.StateSucceeded, 0)
	head := p.branchHead(t)
	if len(tested) != 2 || tested[0] != first || tested[1] != head {
		t.Fatalf("the suites ran at %q, want the pushed commits %s and %s\n%s", tested, first, head, r.out)
	}
	if got := proxygittest.Git(t, p.bare, "diff", "--name-only", first, head); got != "second.txt" {
		t.Errorf("session 2's push changes %q, want second.txt alone", got)
	}
}

// TestThePushIsOfTheTestedCommitWhateverHEADNames is a run whose suite commits in the workspace:
// the push pushes the commit that the suite ran on.
func TestThePushIsOfTheTestedCommitWhateverHEADNames(t *testing.T) {
	p, _, _ := testedRepo(t, suiteEnd{})
	var tested string
	t.Cleanup(cmd.SetRunAfter(func(_ context.Context, spec session.AfterSpec) (*session.AfterResult, error) {
		tested = gitHead(t, spec.Dir)
		res, out := runAfterStep(t, spec, suiteEnd{}, 101)
		appendAfterEvents(t, p.h.runDir, 101, out)
		writeFile(t, filepath.Join(spec.Dir, "suite.txt"), "suite\n")
		commitAll(t, spec.Dir, "Commit in the suite")
		return res, nil
	}))
	r := p.run(t, func(d string) {
		writeFile(t, filepath.Join(d, "first.txt"), "first\n")
		commitAll(t, d, "Add a first file")
	}, numbered())
	r.wantsClose(t, event.StateSucceeded, 0)
	if head := p.branchHead(t); head == "" || head != tested {
		t.Errorf("the branch is at %q, want the tested commit %s\n%s", head, tested, r.out)
	}
}

// TestASuiteThatWritesTheGitConfigurationStopsThePush is a run whose suite sets a key in
// .git/config that qory does not write: nothing is pushed.
func TestASuiteThatWritesTheGitConfigurationStopsThePush(t *testing.T) {
	p, _, _ := testedRepo(t, suiteEnd{})
	t.Cleanup(cmd.SetRunAfter(func(_ context.Context, spec session.AfterSpec) (*session.AfterResult, error) {
		res, out := runAfterStep(t, spec, suiteEnd{}, 101)
		appendAfterEvents(t, p.h.runDir, 101, out)
		proxygittest.Git(t, spec.Dir, "config", "core.sshCommand", "false")
		return res, nil
	}))
	r := p.run(t, func(d string) {
		writeFile(t, filepath.Join(d, "first.txt"), "first\n")
		commitAll(t, d, "Add a first file")
	}, numbered())
	if len(r.closes) != 1 || r.closes[0].State != event.StateFailed {
		t.Errorf("the run closed with %+v, want failed", r.closes)
	}
	if head := p.branchHead(t); head != "" {
		t.Errorf("the branch is at %s, want none\n%s", head, r.out)
	}
	wants(t, r.out, "The check of repository ")
}

// TestTheSuitesOfTwoFoldersRunOnTheirMerges is a run on two change requests, each with a test,
// whose base moves during the session: one after step tests qory's merge commit of each folder,
// and the push pushes both.
func TestTheSuitesOfTwoFoldersRunOnTheirMerges(t *testing.T) {
	withSetsid(t)
	p, _, _ := testedRepo(t, suiteEnd{})
	personBranch(t, p, "main", "pr-34", "a.txt", "a\n")
	personBranch(t, p, "main", "pr-35", "b.txt", "b\n")
	change := p.change
	p.change = func(d map[string]any) {
		change(d)
		listing(map[string]any{"ref": "#34", "write_path": "pr-34", "why": "source"},
			map[string]any{"ref": "#35", "write_path": "pr-35", "why": "named"})(d)
		d["shared_run"] = true
	}
	folder := ".qory/change-requests/" + cmd.ChangeRequestName("R_1001", "#35")
	var tested []string
	suiteAfter(t, func() string { return p.h.runDir }, suiteEnd{}, func(spec session.AfterSpec) {
		tested = append(tested, gitHead(t, spec.Dir), gitHead(t, filepath.Join(spec.Dir, folder)))
	})
	r := p.run(t, func(d string) {
		writeFile(t, filepath.Join(d, "first.txt"), "first\n")
		writeFile(t, filepath.Join(d, folder, "second.txt"), "second\n")
		moveMain(t, p, map[string]string{"base.txt": "base\n"})
	}, numbered())
	r.wantsClose(t, event.StateSucceeded, 0)
	heads := strings.Fields(proxygittest.Git(t, p.bare, "rev-parse", "pr-34", "pr-35"))
	if !slices.Equal(tested, heads) {
		t.Errorf("the suites ran at %q, want the pushed commits %q\n%s", tested, heads, r.out)
	}
	for _, h := range heads {
		if len(parentsOf(t, p, h)) != 2 {
			t.Errorf("the pushed commit %s is no merge", h)
		}
	}
	if got, want := workSteps(r)[len(workSteps(r))-5:], []string{event.StepCommit, event.StepMerge, event.StepMerge, event.StepAfter, event.StepPush}; !slices.Equal(got, want) {
		t.Errorf("the last steps are %q, want %q", got, want)
	}
}

// gitHookNames are hooks that git runs for the commands of a commit, a merge, a checkout, a
// fetch, a push and the refs and the index that they write.
var gitHookNames = []string{
	"pre-commit", "commit-msg", "prepare-commit-msg", "post-commit", "pre-merge-commit", "post-merge",
	"post-checkout", "post-rewrite", "pre-push", "pre-auto-gc", "reference-transaction", "post-index-change",
}

// TestAGitHookThatTheSuiteWritesDoesNotRun is a run of two sessions whose base moves in each, and
// whose suite writes each hook of git into .git/hooks: no git of qory starts one, in the push
// after it, in the next session's preparation, commit and merge, nor in the push after those.
func TestAGitHookThatTheSuiteWritesDoesNotRun(t *testing.T) {
	p, _ := mergeRepo(t, fullSuiteAnswer(2, 30))
	change := p.change
	p.change = func(d map[string]any) {
		change(d)
		d["type_settings"] = map[string]any{"full_suite": true}
	}
	suiteServed(t, p, nil)
	mark := filepath.Join(tempDir(t), "ran")
	suites := 0
	suiteAfter(t, func() string { return p.h.runDir }, suiteEnd{}, func(spec session.AfterSpec) {
		suites++
		for _, hook := range gitHookNames {
			file := filepath.Join(spec.Dir, ".git", "hooks", hook)
			writeFile(t, file, "#!/bin/sh\necho "+hook+" >> "+mark+"\nexit 1\n")
			if err := os.Chmod(file, 0o755); err != nil {
				t.Fatal(err)
			}
		}
	})
	n := 0
	r := p.run(t, func(d string) {
		n++
		writeFile(t, filepath.Join(d, "left"+strconv.Itoa(n)+".txt"), "left\n")
		moveMain(t, p, map[string]string{"base" + strconv.Itoa(n) + ".txt": "base\n"})
	}, numbered())
	r.wantsClose(t, event.StateSucceeded, 0)
	if got, err := os.ReadFile(mark); err == nil {
		t.Errorf("hooks ran: %s", got)
	}
	if head := p.branchHead(t); suites != 2 || head == "" || proxygittest.Git(t, p.bare, "show", head+":left2.txt") != "left" {
		t.Errorf("%d suites, and the branch at %q, want two and session 2's file\n%s", suites, head, r.out)
	}
}

// TestNoPushWhileTheSuitesContainerStays is a suite whose container could not be removed, for
// which Forager returns no error: qory pushes nothing and the run fails with the line of a
// container that stays, after a session and before the first one.
func TestNoPushWhileTheSuitesContainerStays(t *testing.T) {
	const line = "A container of the session may still run and write the working folder.\n  Because of that container, qory pushed nothing"
	t.Run("after a session", func(t *testing.T) {
		p, bodies, _ := testedRepo(t, suiteEnd{})
		p.afterKept = true
		r := p.run(t, func(d string) {
			writeFile(t, filepath.Join(d, "first.txt"), "first\n")
			commitAll(t, d, "Add a first file")
		}, numbered())
		r.wantsClose(t, event.StateFailed, 1)
		if head := p.branchHead(t); head != "" || len(bodies()) != 0 {
			t.Errorf("the branch is at %q and there are %d requests, want none\n%s", head, len(bodies()), r.out)
		}
		wants(t, r.out, line)
	})
	t.Run("before the first session", func(t *testing.T) {
		p, _, _, order := noPushRepo(t, suiteEnd{})
		p.afterKept = true
		joins := 0
		r := p.run(t, func(string) { joins++ }, numbered())
		if head := p.branchHead(t); head != "" || joins != 0 || !slices.Equal(*order, []string{"tests"}) {
			t.Errorf("the branch is at %q, %d joins and the order %q, want the tests alone\n%s", head, joins, *order, r.out)
		}
		if len(r.closes) != 1 || r.closes[0].State != event.StateFailed {
			t.Errorf("the run closed with %+v, want failed", r.closes)
		}
		wants(t, r.out, line)
	})
}
