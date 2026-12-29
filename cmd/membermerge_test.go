package cmd_test

import (
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/qoryai/qory/cmd"
	"github.com/qoryai/qory/internal/membersession"
)

const mergeWentBack = "The tests failed after main was merged in, so the work item went back.\n" + thenTake

// breaks is a test that fails on a base with the file breaks.txt, unless app.txt has a fix.
const breaks = "test ! -e breaks.txt || grep -q fixed app.txt"

// canReturn has the work item go back after changes-requested.
func (d *doneProject) canReturn() {
	d.t.Helper()
	d.Reply(http.MethodGet, runPath+"/work-item", ok(200, `{"version":1,"work_item":{"id":"wi_8Kx2mQ4vT9","number":341},"run":{"id":"`+takenRun+`","number":57,"can_return":true},`+
		`"stage":{"id":"st_8w3k0q9t2v","slug":"build","round":1,"rounds":3},"inputs":[],"outputs":[],"pushed_commits":[],"stages":[]}`))
}

// TestABaseThatBreaksTheTests moves during the session: the suite runs on the merge, and nothing is
// pushed until the agent fixes it on top, or commits nothing.
func TestABaseThatBreaksTheTests(t *testing.T) {
	needsNode(t)
	d := newDoneProject(t)
	d.pushesForReal()
	ran := d.hasSuite(breaks)
	d.takes(1, "build", "report")
	d.open("claude-code")
	d.ready("build", "\nOutputs: report", onBranch)
	d.works()
	base := d.colleague("main", "breaks.txt", "1\n")
	for range 2 {
		if text, failed := d.done(); !failed || !strings.HasPrefix(text, "the full suite failed on "+d.commit("HEAD")[:12]) {
			t.Fatalf("failed is %v: %s", failed, text)
		}
	}
	if d.commit("HEAD^2") != base || d.server() != "" {
		t.Errorf("the checkout has the merge of %s, and the server %q", d.commit("HEAD^2"), d.server())
	}
	fix := d.commits("fixed\n")
	d.next = nextSession(2, "shape")
	d.ends("Pushed to " + memberBranch + ".\nStored: report.\n" + thenTake)
	d.asksWith("merged", base)
	if d.asked["draft_version"] != fix || d.server() != fix {
		t.Errorf("the version is %v and the server has %s, want %s", d.asked["draft_version"], d.server(), fix)
	}
	wantFile(t, ran, "work\nwork\nfixed\n")

	// A session with no commit has the suite of the merge too.
	d.takes(2, "shape")
	d.ready("shape", "", onBranch)
	before := d.server()
	d.commits("work\n")
	d.colleague("main", "later.txt", "1\n")
	if text, failed := d.done(); !failed || !strings.HasPrefix(text, "the full suite failed on ") {
		t.Fatalf("failed is %v: %s", failed, text)
	}
	if at := d.server(); at != before {
		t.Errorf("the server has %s, want %s", at, before)
	}
}

// TestTheSuiteOfASessionWithNoCommit: the base breaks the tests at the take and again after it.
func TestTheSuiteOfASessionWithNoCommit(t *testing.T) {
	needsNode(t)
	d := newDoneProject(t)
	d.pushesForReal()
	ran := d.hasSuite(breaks)
	d.colleague("main", "breaks.txt", "1\n")
	d.takes(1, "build")
	d.open("claude-code")
	d.ready("build", "", onBranch)
	for _, content := range []string{"2\n", "3\n"} {
		if text, failed := d.done(); !failed || !strings.HasPrefix(text, "The checks ran on the merge of main, because the session made no commit: some failed.") {
			t.Fatalf("failed is %v: %s", failed, text)
		}
		d.colleague("main", "breaks.txt", content)
	}
	if d.server() != "" {
		t.Errorf("the server has %s", d.server())
	}
	wantFile(t, ran, "one\none\n")
}

// TestTheCommitsBeforeTheRun are a person's, which no suite ran on: done runs it on them, also in a
// session that makes no commit, and once.
func TestTheCommitsBeforeTheRun(t *testing.T) {
	needsNode(t)
	d := newDoneProject(t)
	d.pushesForReal()
	ran := d.hasSuite("! grep -q broken app.txt")
	theirs := d.colleague(memberBranch, "app.txt", "broken\n")
	d.takes(1, "build")
	d.open("claude-code")
	d.ready("build", "", onBranch)
	for range 2 {
		if text, failed := d.done(); !failed || !strings.HasPrefix(text, "the full suite failed on "+theirs[:12]) {
			t.Fatalf("failed is %v: %s", failed, text)
		}
	}
	d.commits("work\n")
	d.next = nextSession(2, "shape")
	d.ends("Pushed to " + memberBranch + ".\n" + thenTake)
	d.takes(2, "shape")
	d.ready("shape", "", onBranch)
	d.ends(thenTake)
	wantFile(t, ran, "broken\nbroken\nwork\n")
}

// TestTheCommitsOfASessionWithoutTheSuite are tested in the next session that has it, also when that
// one makes no commit.
func TestTheCommitsOfASessionWithoutTheSuite(t *testing.T) {
	needsNode(t)
	d := newDoneProject(t)
	d.pushesForReal()
	ran := d.hasSuite("! grep -q broken app.txt")
	t.Cleanup(cmd.SetFullSuite(false))
	d.takes(1, "build")
	d.open("claude-code")
	d.ready("build", "", onBranch)
	head := d.commits("broken\n")
	d.next = nextSession(2, "shape")
	d.ends("Pushed to " + memberBranch + ".\n" + thenTake)
	t.Cleanup(cmd.SetFullSuite(true))
	d.takes(2, "shape")
	d.ready("shape", "", onBranch)
	if text, failed := d.done(); !failed || !strings.HasPrefix(text, "the full suite failed on "+head[:12]) {
		t.Fatalf("failed is %v: %s", failed, text)
	}
	wantFile(t, ran, "broken\n")
}

// TestTheCommitsBeforeTheRunInASecondRepository are those of [folderProject.web].
func TestTheCommitsBeforeTheRunInASecondRepository(t *testing.T) {
	f := newFolderProject(t)
	t.Cleanup(cmd.SetFullSuite(true))
	f.webHead = f.toWeb("fix-web", "qory.yaml", "commands:\n  test: grep -q fixed web.txt\n")
	f.starts()
	if text, failed := f.done(); !failed || !strings.HasPrefix(text, "the full suite of acme/web failed on "+f.webHead[:12]) {
		t.Fatalf("failed is %v: %s", failed, text)
	}
	f.commitsInWeb("fixed\n")
	f.ends(pushedWeb + "\n" + thenTake)
}

// TestAPersonPushesMeanwhile to the branch, before done and during it: qory merges their commits, and
// tests them with the rest.
func TestAPersonPushesMeanwhile(t *testing.T) {
	needsNode(t)
	d := newDoneProject(t)
	d.pushesForReal()
	ran := d.hasSuite("true")
	before := d.colleague(memberBranch, "theirs.txt", "1\n")
	d.takes(1, "build", "report")
	d.open("claude-code")
	d.ready("build", "\nOutputs: report", onBranch)
	d.works()
	work := d.commit("HEAD")
	theirs := d.colleague(memberBranch, "theirs.txt", "2\n")
	base := d.colleague("main", "base.txt", "1\n")
	// They push again after the merge.
	last := ""
	d.onceAt(membersession.StepTested, func() { last = d.colleague(memberBranch, "theirs.txt", "3\n") })
	d.returns("Nothing pushed. Call done again: the branch has another commit since the checks.")
	if d.commit("HEAD^2") != base || d.commit("HEAD^^2") != theirs || d.commit("HEAD^^") != work || d.server() != last {
		t.Errorf("the checkout has the commits\n%s", gitIn(t, d.root, "log", "--graph", "--oneline"))
	}
	d.ends("Pushed to " + memberBranch + ".\nStored: report.\n" + thenTake)
	d.asksWith("merged", base)
	if gitIn(t, d.root, "status", "--porcelain") != "" || d.server() != d.commit("HEAD") || d.commit("HEAD^2") != last {
		t.Errorf("the server has %s, and the checkout\n%s", d.server(), gitIn(t, d.root, "log", "--graph", "--oneline"))
	}
	if strings.Contains(d.stored[0].content, before) || !strings.Contains(d.stored[0].content, work) {
		t.Errorf("the output has %s", d.stored[0].content)
	}
	wantFile(t, ran, "work\nwork\n")
}

// TestAConflictAfterAMergeAtTheTake: the session's commits are tested and pushed without the base,
// with the merge of the take in them, and the request after the conflict tells of that merge.
func TestAConflictAfterAMergeAtTheTake(t *testing.T) {
	needsNode(t)
	d := newDoneProject(t)
	d.pushesForReal()
	ran := d.hasSuite("true")
	d.colleague("main", "base.txt", "1\n")
	d.takes(1, "build")
	d.open("claude-code")
	d.ready("build", "", onBranch)
	work := d.commits("work\n")
	base := d.colleague("main", "app.txt", "base\n")
	d.next = nextSession(2, "resolve-conflicts")
	d.ends("Pushed to " + memberBranch + ". It conflicts with main in: app.txt.\n" + thenTake)
	d.asksWith("conflicted", base)
	if d.server() != work {
		t.Errorf("the server has %s, want %s", d.server(), work)
	}
	d.takes(2, "resolve-conflicts")
	d.ready("resolve-conflicts", "", onBranch)
	writeFile(t, filepath.Join(d.root, "app.txt"), "both\n")
	d.ends("Pushed to " + memberBranch + ".\n" + thenTake)
	d.asksWith("merged", base)
	wantFile(t, ran, "work\nboth\n")
}

// TestTheMergeBeforeAWorkflowThatPushesNothing is one of the take: it is tested, whatever full_suite
// says, and pushed. The request after the session tells of it.
func TestTheMergeBeforeAWorkflowThatPushesNothing(t *testing.T) {
	needsNode(t)
	for _, stops := range []bool{false, true} {
		d := newDoneProject(t)
		d.pushesForReal()
		ran := d.hasSuite("true")
		t.Cleanup(cmd.SetFullSuite(false))
		base := d.colleague("main", "base.txt", "1\n")
		d.takes(1, "check")
		d.open("claude-code")
		if stops {
			// The push is there, and its report not.
			d.refused["pushed-commits"] = true
			if text, failed := d.take(); !failed || d.server() == "" {
				t.Fatalf("failed is %v: %s", failed, text)
			}
			d.open("claude-code")
			d.sent = nil
		}
		d.ready("check", "", onBranch)
		merge := d.commit("HEAD")
		if d.has("pushed-commits 0"); d.server() != merge || d.commit("HEAD^2") != base {
			t.Errorf("the server has %s, want the merge %s of %s", d.server(), merge, base)
		}
		d.ends(thenTake)
		d.asksWith("merged", base)
		if d.asked["draft_version"] != merge {
			t.Errorf("the version is %v, want %s", d.asked["draft_version"], merge)
		}
		wantFile(t, ran, "one\n")
	}
}

// TestTheWorkItemIsFreedAtTheMerge is one that another member frees while the tests of the merge of a
// take run: the merge is not pushed.
func TestTheWorkItemIsFreedAtTheMerge(t *testing.T) {
	needsNode(t)
	d := newDoneProject(t)
	d.pushesForReal()
	d.hasSuite("true")
	d.colleague("main", "base.txt", "1\n")
	d.takes(1, "check")
	d.open("claude-code")
	d.goesOn, d.ended = func(int) bool { return false }, ok(http.StatusConflict, `{"error":"run_ended"}`)
	if text, failed := d.take(); !failed || text != workEnded || d.server() != "" {
		t.Errorf("failed is %v, and the server has %q: %s", failed, d.server(), text)
	}
}

// TestTheMergeBreaksTheTestsBeforeAWorkflowThatPushesNothing: nothing is pushed and no workflow
// starts. The work item goes back with the requests of a run on a machine, once.
func TestTheMergeBreaksTheTestsBeforeAWorkflowThatPushesNothing(t *testing.T) {
	needsNode(t)
	for _, lost := range []string{"", "next-session", "end"} {
		t.Run("without "+lost, func(t *testing.T) {
			d := newDoneProject(t)
			d.pushesForReal()
			d.hasSuite(breaks)
			before := d.head
			d.colleague("main", "breaks.txt", "1\n")
			d.takes(1, "check")
			d.canReturn()
			d.open("claude-code")
			want := []string{"verdict changes-requested", "next-session", `end {"state":"succeeded"}`}
			if lost != "" {
				d.refused[lost] = true
				if text, failed := d.take(); !failed {
					t.Fatal(text)
				}
				d.open("claude-code")
				want = []string{"verdict changes-requested"}
				if lost == "end" {
					want = append(want, "next-session")
				}
				want = append(want, lost+" refused")
				if lost == "next-session" {
					want = append(want, "next-session")
				}
				want = append(want, `end {"state":"succeeded"}`)
			}
			if text, failed := d.take(); failed || text != mergeWentBack {
				t.Fatalf("failed is %v: %s", failed, text)
			}
			d.has(want...)
			if _, has := d.asked["base"]; has || d.asked["draft_version"] != before || d.server() != "" {
				t.Errorf("the request is %v, and the server has %q", d.asked, d.server())
			}
		})
	}
}

// TestTheMergeThatCannotGoBack is a red one of a work item that changes-requested does not return.
func TestTheMergeThatCannotGoBack(t *testing.T) {
	needsNode(t)
	d := newDoneProject(t)
	d.pushesForReal()
	d.hasSuite(breaks)
	d.colleague("main", "breaks.txt", "1\n")
	d.takes(1, "check")
	d.open("claude-code")
	if text, failed := d.take(); !failed || !strings.HasPrefix(text, "The tests failed after main was merged in, so no agent starts") {
		t.Errorf("failed is %v: %s", failed, text)
	}
	if d.has(); d.server() != "" {
		t.Errorf("the server has %s", d.server())
	}
}

// TestTheMergeWithNoTests goes out before a workflow that pushes nothing.
func TestTheMergeWithNoTests(t *testing.T) {
	needsNode(t)
	d := newDoneProject(t)
	d.pushesForReal()
	d.colleague("main", "base.txt", "1\n")
	d.takes(1, "check")
	d.open("claude-code")
	d.ready("check", "", onBranch)
	if d.server() != d.commit("HEAD") {
		t.Errorf("the server has %q", d.server())
	}
}

// TestAStopBeforeThePush kills qory after each step before the push: the next done goes on with the
// same merge. The suite and the hook run on it, once, and what they leave is in no commit.
func TestAStopBeforeThePush(t *testing.T) {
	for _, step := range []membersession.Step{membersession.StepMerged, membersession.StepTested, membersession.StepHooked} {
		t.Run(string(step), func(t *testing.T) {
			t.Cleanup(cmd.SetFullSuite(true))
			h := newHookProject(t, checkAfterBuild+"commands:\n  test: sh test.sh\n", "test.sh", "echo \"suite on $(cat base.txt)\" >> RUNS; echo x > suite.txt\n",
				"scripts/check.sh", "#!/bin/sh\necho \"hook on $(cat base.txt)\" >> RUNS\necho x > hook.txt\n", "base.txt", "0\n")
			h.takesPushes()
			stack := filepath.Join(tempDir(t), "base")
			runGit(t, tempDir(t), "clone", "--quiet", h.bare("example-org/base"), stack)
			text := fmt.Sprintf(hookBase, h.git.URL("example-org/core"), h.git.URL(h.harness))
			writeFile(t, filepath.Join(stack, "software", "qory-stack.yaml"), strings.ReplaceAll(text, "access: write\n", "access: write\n    plan: change-plan\n"))
			runGit(t, stack, "commit", "--quiet", "-a", "-m", "a plan")
			runGit(t, stack, "push", "--quiet", "origin", "HEAD")
			h.starts()
			work := h.commit("HEAD")
			base := h.colleague("main", "base.txt", "1\n")
			stopped := false
			t.Cleanup(cmd.SetMemberStop(func(s membersession.Step) error {
				if s == step && !stopped {
					stopped = true
					return errors.New("closed")
				}
				return nil
			}))
			if text, failed := h.done(); !failed || h.server() != "" {
				t.Fatalf("failed is %v, and the server has %q: %s", failed, h.server(), text)
			}
			merge := h.commit("HEAD")
			h.open("claude-code")
			h.ready("build", "\nOutputs: report", onBranch)
			h.ends(pushedAndStored)
			h.asksWith("merged", base)
			if h.asked["draft_version"] != work || h.server() != merge {
				t.Errorf("the version is %v and the server has %s, want %s and %s", h.asked["draft_version"], h.server(), work, merge)
			}
			h.wants("suite on 1", "hook on 1")
			if status := gitIn(t, h.root, "status", "--porcelain"); status != "" {
				t.Errorf("the checkout has\n%s", status)
			}
		})
	}
}

// TestTheMergesOfASecondRepository are those of [folderProject.web]: its base breaks its tests during
// the session, a person pushes to its branch, and nothing goes out in either repository until all
// is green.
func TestTheMergesOfASecondRepository(t *testing.T) {
	f := newFolderProject(t)
	t.Cleanup(cmd.SetFullSuite(true))
	f.webHead = f.toWeb("fix-web", "qory.yaml", "commands:\n  test: 'test ! -e breaks.txt || grep -q fixed web.txt'\n")
	f.starts()
	app := f.commits("work\n")
	work := f.commitsInWeb("two\n")
	theirs, base := f.toWeb("fix-web", "theirs.txt", "1\n"), f.toWeb("main", "breaks.txt", "1\n")
	if text, failed := f.done(); !failed || !strings.HasPrefix(text, "the full suite of acme/web failed on "+f.inWeb("HEAD")[:12]) {
		t.Fatalf("failed is %v: %s", failed, text)
	}
	if f.inWeb("HEAD^2") != base || f.inWeb("HEAD^^2") != theirs || f.inWeb("HEAD^^") != work || f.onWeb("fix-web") != theirs || f.server() != "" {
		t.Errorf("the servers have %s and %q, and the folder\n%s", f.onWeb("fix-web"), f.server(), gitIn(t, f.web, "log", "--graph", "--oneline"))
	}
	fix := f.commitsInWeb("fixed\n")
	f.ends(pushedApp + "\n" + pushedWeb + "\n" + thenTake)
	f.asksOfWeb(map[string]any{"draft_version": fix, "base": "merged", "base_version": base})
	if f.onWeb("fix-web") != fix || f.server() != app {
		t.Errorf("the servers have %s and %s, want %s and %s", f.onWeb("fix-web"), f.server(), fix, app)
	}
}

// TestTheMergesBeforeAWorkflowThatPushesNothing has a base that moved in both repositories, with
// tests of the second that pass and fail, and one that conflicts there.
func TestTheMergesBeforeAWorkflowThatPushesNothing(t *testing.T) {
	for _, name := range []string{"green", "red", "conflict"} {
		t.Run(name, func(t *testing.T) {
			f := newFolderProject(t)
			f.colleague("main", "base.txt", "1\n")
			command := "true"
			if name == "red" {
				command = "false"
			}
			f.webHead = f.toWeb("fix-web", "qory.yaml", "commands:\n  test: '"+command+"'\n")
			file := "base.txt"
			if name == "conflict" {
				file = "fix.txt"
			}
			base := f.toWeb("main", file, "1\n")
			f.takes(1, "check")
			f.canReturn()
			f.open("claude-code")
			if name == "red" {
				if text, failed := f.take(); failed || text != mergeWentBack {
					t.Fatalf("failed is %v: %s", failed, text)
				}
				f.asksOfWeb(map[string]any{"draft_version": f.webHead})
			} else {
				f.ready("check", "", onBranch+webBranch)
			}
			if name != "green" {
				if f.hasReported(); f.onWeb("fix-web") != f.webHead || f.server() != "" {
					t.Errorf("the servers have %s and %q", f.onWeb("fix-web"), f.server())
				}
				return
			}
			f.hasReported("acme/web R_2002 fix-web "+f.inWeb("HEAD"), "acme/app R_1001 "+memberBranch+" "+f.commit("HEAD"))
			f.ends(thenTake)
			f.asksOfWeb(map[string]any{"draft_version": f.inWeb("HEAD"), "base": "merged", "base_version": base})
		})
	}
}

// TestHandedBackAtTheMerge: a take whose merge is not pushed is no work of the member.
func TestHandedBackAtTheMerge(t *testing.T) {
	f := newFolderProject(t)
	f.colleague("main", "base.txt", "1\n")
	f.toWeb("main", "base.txt", "1\n")
	f.starts()
	f.Reply(http.MethodPost, "/v1/work-items/wi_8Kx2mQ4vT9/hand-back", ok(http.StatusNoContent, ""))
	f.p.want("hand_back", `{}`, "Work item 341 is handed back.")
	last := f.colleague("main", "base.txt", "2\n")
	f.other(takenRun, otherRun)
	if text, failed := f.take(); failed {
		t.Fatal(text)
	}
	if f.commit("HEAD^2") != last || strings.TrimSpace(gitIn(t, f.root, "rev-list", "--count", "--first-parent", f.head+"..HEAD")) != "1" {
		t.Errorf("the branch has\n%s", gitIn(t, f.root, "log", "--graph", "--oneline"))
	}
	if _, err := os.Stat(filepath.Join(f.web, "base.txt")); err != nil {
		t.Error(err)
	}
}

// TestAPersonPushesDuringTheTestsOfATake, before a workflow that pushes nothing: each take merges and
// tests what is at the server then.
func TestAPersonPushesDuringTheTestsOfATake(t *testing.T) {
	needsNode(t)
	d := newDoneProject(t)
	d.pushesForReal()
	ran := d.hasSuite("true")
	d.colleague(memberBranch, "theirs.txt", "0\n")
	d.colleague("main", "base.txt", "1\n")
	d.takes(1, "check")
	last := ""
	for _, content := range []string{"1\n", "2\n"} {
		d.open("claude-code")
		d.onceAt(membersession.StepCheckout, func() { last = d.colleague(memberBranch, "theirs.txt", content) })
		if text, failed := d.take(); !failed || text != "Take it again: the branch has another commit since the tests." {
			t.Fatalf("failed is %v: %s", failed, text)
		}
	}
	d.ready("check", "", onBranch)
	if merge := d.commit("HEAD"); d.server() != merge || d.commit("HEAD^2") != last {
		t.Errorf("the server has %s, and the checkout\n%s", d.server(), gitIn(t, d.root, "log", "--graph", "--oneline"))
	}
	wantFile(t, ran, "one\none\none\n")
}

// TestARedSuiteTestsNoCommit is one of a workflow that pushes nothing: the next workflow has it again,
// also in another program.
func TestARedSuiteTestsNoCommit(t *testing.T) {
	needsNode(t)
	d := newDoneProject(t)
	d.pushesForReal()
	d.hasSuite("! grep -q broken app.txt")
	d.takes(1, "check")
	d.open("claude-code")
	d.ready("check", "", onBranch)
	head := d.commits("broken\n")
	d.next = nextSession(2, "build")
	if text, failed := d.done(); failed {
		t.Fatal(text)
	}
	d.takes(2, "build")
	d.open("claude-code")
	d.ready("build", "", onBranch)
	if text, failed := d.done(); !failed || !strings.HasPrefix(text, "the full suite failed on "+head[:12]) || d.server() != "" {
		t.Fatalf("failed is %v, and the server has %q: %s", failed, d.server(), text)
	}
}

// TestAMergeOfQoryAloneWaits is a session that writes and commits nothing, with no suite: the merge of
// the base stays in the checkout, and the request has no base. The next commit takes it out.
func TestAMergeOfQoryAloneWaits(t *testing.T) {
	needsNode(t)
	for _, test := range []string{"", "true"} {
		d := newDoneProject(t)
		d.pushesForReal()
		if test != "" {
			// A test command with full_suite false.
			d.hasSuite(test)
			t.Cleanup(cmd.SetFullSuite(false))
		}
		start := d.commit("main")
		base := d.colleague("main", "base.txt", "1\n")
		d.takes(1, "build")
		d.open("claude-code")
		d.ready("build", "", onBranch)
		merge := d.commit("HEAD")
		d.next = nextSession(2, "build")
		d.ends(thenTake)
		if test != "" {
			start = d.head
		}
		if d.commit("HEAD") != merge || d.commit("HEAD^2") != base || d.server() != "" || len(d.pushed) != 0 {
			t.Errorf("the server has %q, and %d reports are sent", d.server(), len(d.pushed))
		}
		if _, there := d.asked["base"]; there || d.asked["draft_version"] != start {
			t.Errorf("the request is %v, want the draft version %s", d.asked, start)
		}

		d.takes(2, "build")
		d.next = nextSession(3, "build")
		d.ready("build", "", onBranch)
		d.ends(thenTake)
		if d.server() != "" || d.asked["draft_version"] != start {
			t.Errorf("the server has %q, and the request is %v", d.server(), d.asked)
		}

		d.takes(3, "build")
		d.next = `{"next":"end"}`
		d.ready("build", "", onBranch)
		work := d.commits("work\n")
		d.ends("Pushed to " + memberBranch + ".\n" + thenTake)
		if d.server() != work || d.commit("HEAD^") != merge {
			t.Errorf("the server has %q, want %s", d.server(), work)
		}
		d.asksWith("merged", base)
	}
}

// TestAMergeOfQoryAloneWaitsInAFolder pushes the commit of the checkout, and not the merge in the
// second repository.
func TestAMergeOfQoryAloneWaitsInAFolder(t *testing.T) {
	f := newFolderProject(t)
	f.toWeb("main", "base.txt", "1\n")
	f.starts()
	merge := f.inWeb("HEAD")
	if merge == f.webHead {
		t.Fatal("the base is not merged")
	}
	work := f.commits("work\n")
	f.ends("Pushed to " + memberBranch + ".\n" + thenTake)
	if f.onWeb("fix-web") != f.webHead || f.server() != work || f.inWeb("HEAD") != merge {
		t.Errorf("the servers have %s and %s", f.server(), f.onWeb("fix-web"))
	}
	f.asksOfWeb(map[string]any{"draft_version": f.webHead})
}

// TestAConflictBeforeAWorkflowThatPushesNothing is in the first request of the run, and done says
// nothing of a push.
func TestAConflictBeforeAWorkflowThatPushesNothing(t *testing.T) {
	needsNode(t)
	d := newDoneProject(t)
	d.pushesForReal()
	d.colleague(memberBranch, "app.txt", "theirs\n")
	base := d.colleague("main", "app.txt", "base\n")
	d.takes(1, "check")
	d.open("claude-code")
	d.ready("check", "", onBranch)
	d.next = nextSession(2, "check")
	d.ends(thenTake)
	d.asksWith("conflicted", base)
	d.takes(2, "check")
	d.ready("check", "", onBranch)
	d.ends(thenTake)
	if _, there := d.asked["base"]; there {
		t.Errorf("the second request is %v", d.asked)
	}
}

// TestAMergeOfQoryWaitsThroughALaterWorkflow that pushes nothing: its take pushes no merge, and its
// request has the commit at the server.
func TestAMergeOfQoryWaitsThroughALaterWorkflow(t *testing.T) {
	needsNode(t)
	d := newDoneProject(t)
	d.pushesForReal()
	theirs := d.colleague(memberBranch, "theirs.txt", "1\n")
	d.colleague("main", "base.txt", "1\n")
	d.takes(1, "build")
	d.open("claude-code")
	d.ready("build", "", onBranch)
	merge := d.commit("HEAD")
	d.next = nextSession(2, "check")
	d.ends(thenTake)
	d.takes(2, "check")
	d.next = nextSession(3, "build")
	d.ready("check", "", onBranch)
	d.ends(thenTake)
	if d.server() != theirs || d.commit("HEAD") != merge || d.asked["draft_version"] != theirs {
		t.Errorf("the server has %s, and the request is %v, want %s", d.server(), d.asked, theirs)
	}
}

// TestTheRequestAfterASecondMerge is that of red tests after a take that merged and stopped: it has the
// commit at the server, not the first merge.
func TestTheRequestAfterASecondMerge(t *testing.T) {
	needsNode(t)
	d := newDoneProject(t)
	d.pushesForReal()
	red := filepath.Join(tempDir(t), "red")
	d.hasSuite("test ! -e '" + red + "'")
	d.colleague(memberBranch, "theirs.txt", "0\n")
	d.colleague("main", "base.txt", "1\n")
	d.takes(1, "check")
	d.canReturn()
	d.open("claude-code")
	theirs := ""
	d.onceAt(membersession.StepCheckout, func() { theirs = d.colleague(memberBranch, "theirs.txt", "1\n") })
	if text, failed := d.take(); !failed {
		t.Fatal(text)
	}
	writeFile(t, red, "")
	if text, failed := d.take(); failed || d.asked["draft_version"] != theirs || d.server() != theirs {
		t.Errorf("failed is %v, and the request is %v, want %s: %s", failed, d.asked, theirs, text)
	}
}

// TestALocalMergeBesideAConflict is in the checkout, before a workflow that pushes nothing: the
// request has the commit at the server for it.
func TestALocalMergeBesideAConflict(t *testing.T) {
	f := newFolderProject(t)
	theirs := f.colleague(memberBranch, "theirs.txt", "1\n")
	f.colleague("main", "base.txt", "1\n")
	f.toWeb("main", "fix.txt", "base\n")
	f.takes(1, "check")
	f.open("claude-code")
	f.ready("check", "", onBranch+webBranch)
	f.ends(thenTake)
	if f.commit("HEAD") == theirs || f.server() != theirs || f.asked["draft_version"] != theirs {
		t.Errorf("the server has %s, and the request is %v, want %s", f.server(), f.asked, theirs)
	}

	// The other way round.
	f = newFolderProject(t)
	f.colleague(memberBranch, "app.txt", "theirs\n")
	f.colleague("main", "app.txt", "base\n")
	f.toWeb("main", "base.txt", "1\n")
	f.takes(1, "check")
	f.open("claude-code")
	f.ready("check", "", onBranch+webBranch)
	f.ends(thenTake)
	if f.inWeb("HEAD") == f.webHead {
		t.Error("the folder has no merge")
	}
	f.asksOfWeb(map[string]any{"draft_version": f.webHead})
}
