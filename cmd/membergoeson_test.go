package cmd_test

import (
	"encoding/json"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/qoryai/qory/cmd"
	"github.com/qoryai/qory/internal/member/membertest"
	"github.com/qoryai/qory/internal/membersession"
)

// handBack hands the work item back, after which Qory Apiary gives a new run to the next take, whose
// first workflow is workflow.
func (f *folderProject) handBack(workflow string) {
	f.t.Helper()
	f.Reply(http.MethodPost, "/v1/work-items/wi_8Kx2mQ4vT9/hand-back", membertest.Reply{Status: http.StatusNoContent})
	f.p.want("hand_back", `{}`, "Work item 341 is handed back.")
	f.takes(1, workflow)
	f.other(takenRun, otherRun)
}

// inputsAt is the member qory of the inputs that the text of a take names.
func (f *folderProject) inputsAt(text string) map[string]any {
	f.t.Helper()
	_, path, _ := strings.Cut(text, "\nInputs: ")
	path, _, _ = strings.Cut(path, "\n")
	b, err := os.ReadFile(path)
	if err != nil {
		f.t.Fatal(err)
	}
	var inputs struct{ Qory map[string]any }
	if err := json.Unmarshal(b, &inputs); err != nil {
		f.t.Fatal(err)
	}
	return inputs.Qory
}

// TestATakeGoesOnWithTheMembersCommits hands a work item back with a commit that no push had, and
// works on something else. The next run has the commit: a red suite stops its push, and a green one
// lets it out with the fix.
func TestATakeGoesOnWithTheMembersCommits(t *testing.T) {
	needsNode(t)
	f := &folderProject{doneProject: newDoneProject(t)}
	f.pushesForReal()
	ran := f.hasSuite("! grep -q broken app.txt")
	f.takes(1, "build")
	f.open("claude-code")
	f.ready("build", "", onBranch)
	start := f.commit("HEAD")
	mine := f.commits("broken\n")
	f.handBack("build")
	runGit(t, f.root, "switch", "--quiet", "main")
	base := f.colleague("main", "base.txt", "1\n")

	note := "\nGoes on with your commits:\n  " + mine[:7] + " broken"
	text, failed := f.take()
	if failed || !strings.HasSuffix(text, note) || f.commit("HEAD") != mine {
		t.Fatalf("failed is %v, and the checkout is at %s: %s", failed, f.commit("HEAD"), text)
	}
	f.startsAt(f.inputsAt(text), mine, start)
	// The line comes once.
	if text, failed := f.take(); failed || strings.Contains(text, "Goes on") {
		t.Errorf("failed is %v: %s", failed, text)
	}
	if text, failed := f.done(); !failed || !strings.HasPrefix(text, "the full suite failed on ") || f.server() != "" {
		t.Fatalf("failed is %v, and the server has %q: %s", failed, f.server(), text)
	}
	f.commits("fixed\n")
	f.ends("Pushed to " + memberBranch + ".\n" + thenTake)
	if head := f.commit("HEAD"); f.server() != head || !strings.Contains(gitIn(t, f.root, "log", "--format=%H", head), mine) || !strings.Contains(gitIn(t, f.root, "log", "--format=%H", head), base) {
		t.Errorf("the server has %q, and the branch\n%s", f.server(), gitIn(t, f.root, "log", "--graph", "--oneline"))
	}
	f.asksWith("merged", base)
	wantFile(t, ran, "broken\nfixed\n")
}

// TestATakeWithAFileOutsideThePlan goes on with a commit that no push had, whose file the check
// refuses. The commit is only here, so the agent makes it again without the file, as the check says.
func TestATakeWithAFileOutsideThePlan(t *testing.T) {
	needsNode(t)
	const outside = "Nothing pushed. Not in the plan:\n  outside.txt"
	f := &folderProject{doneProject: newDoneProject(t)}
	f.pushesForReal()
	ran := f.hasSuite("true")
	f.takes(1, "build")
	f.open("claude-code")
	f.ready("build", "", onBranch)
	start := f.commit("HEAD")
	writeFile(t, filepath.Join(f.root, "app.txt"), "mine\n")
	writeFile(t, filepath.Join(f.root, "outside.txt"), "x\n")
	f.returns(outside)
	left := f.commit("HEAD")
	f.handBack("build")
	base := f.colleague("main", "base.txt", "1\n")
	if text, failed := f.take(); failed || !strings.Contains(text, "\nGoes on with your commits:\n  "+left[:7]) {
		t.Fatalf("failed is %v: %s", failed, text)
	}
	f.returns(outside)
	runGit(t, f.root, "reset", "--quiet", "--soft", start)
	runGit(t, f.root, "rm", "--quiet", "--force", "outside.txt")
	runGit(t, f.root, "commit", "--quiet", "-m", "mine")
	f.next = nextSession(2, "shape")
	f.ends("Pushed to " + memberBranch + ".\n" + thenTake)
	head := f.commit("HEAD")
	if log := gitIn(t, f.root, "log", "--format=%H", head); f.server() != head || strings.Contains(log, left) || f.commit("HEAD^2") != base {
		t.Errorf("the server has %q, and the branch\n%s", f.server(), log)
	}
	if made := f.commit("HEAD^"); f.asked["draft_version"] != made || f.commit("HEAD~2") != start {
		t.Errorf("the version is %v, want %s", f.asked["draft_version"], made)
	}
	f.asksWith("merged", base)
	wantFile(t, ran, "mine\n")

	// The commits of a push are at the server: the next session starts from them.
	f.takes(2, "shape")
	f.other(takenRun, otherRun)
	if text, failed := f.take(); failed {
		t.Fatal(text)
	}
	runGit(t, f.root, "reset", "--quiet", "--hard", start)
	f.returns("Bring commit " + head[:12] + " back into " + memberBranch + ", then call done again: the session started from it.")
}

// TestAStartThatSomeonePushed is a commit that only the member had at the take, and that they
// pushed since.
func TestAStartThatSomeonePushed(t *testing.T) {
	needsNode(t)
	f := &folderProject{doneProject: newDoneProject(t)}
	f.pushesForReal()
	f.takes(1, "build")
	f.open("claude-code")
	f.ready("build", "", onBranch)
	start := f.commit("HEAD")
	pushed := f.commits("two\n")
	mine := f.commits("three\n")
	f.handBack("build")
	if text, failed := f.take(); failed || !strings.HasSuffix(text, "\nGoes on with your commits:\n  "+mine[:7]+" three\n  "+pushed[:7]+" two") {
		t.Fatalf("failed is %v: %s", failed, text)
	}
	runGit(t, f.root, "push", "--quiet", f.bare("acme/app"), pushed+":refs/heads/"+memberBranch)
	runGit(t, f.root, "reset", "--quiet", "--hard", start)
	f.returns("Bring commit " + pushed[:12] + " back into " + memberBranch + ", then call done again: the session started from it.")
	runGit(t, f.root, "reset", "--quiet", "--hard", pushed)
	f.ends("Pushed to " + memberBranch + ".\n" + thenTake)
	if f.server() != pushed || f.commit("HEAD") != pushed {
		t.Errorf("the server has %q, and the checkout %s", f.server(), f.commit("HEAD"))
	}
}

// TestATakeGoesOnAfterAMergeOfQory has a commit of the member on qory's merge of the base, which no
// push had either.
func TestATakeGoesOnAfterAMergeOfQory(t *testing.T) {
	needsNode(t)
	f := &folderProject{doneProject: newDoneProject(t)}
	f.pushesForReal()
	f.takes(1, "build")
	f.open("claude-code")
	f.colleague("main", "first.txt", "1\n")
	f.ready("build", "", onBranch)
	mine := f.commits("two\n")
	f.handBack("build")
	base := f.colleague("main", "base.txt", "1\n")
	note := "\nGoes on with your commits:\n  " + strings.ReplaceAll(strings.TrimSpace(gitIn(t, f.root, "log", "-2", "--first-parent", "--format=%h %s")), "\n", "\n  ")
	if text, failed := f.take(); failed || !strings.HasSuffix(text, note) || f.commit("HEAD") != mine {
		t.Fatalf("failed is %v, and the checkout is at %s: %s\nwant the end %s", failed, f.commit("HEAD"), text, note)
	}
	f.ends("Pushed to " + memberBranch + ".\n" + thenTake)
	if f.server() != f.commit("HEAD") || f.commit("HEAD^2") != base || f.commit("HEAD^") != mine {
		t.Errorf("the server has %q, and the branch\n%s", f.server(), gitIn(t, f.root, "log", "--graph", "--oneline"))
	}
}

// TestAnAmendedMergeOfQoryGoesOn has the fix of a member in qory's merge, by git commit --amend: the
// next run has it.
func TestAnAmendedMergeOfQoryGoesOn(t *testing.T) {
	needsNode(t)
	f := &folderProject{doneProject: newDoneProject(t)}
	f.pushesForReal()
	f.hasSuite(breaks)
	f.colleague("main", "breaks.txt", "1\n")
	f.takes(1, "build")
	f.open("claude-code")
	f.ready("build", "", onBranch)
	writeFile(t, filepath.Join(f.root, "app.txt"), "fixed\n")
	runGit(t, f.root, "commit", "--quiet", "-a", "--amend", "--no-edit")
	amended := f.commit("HEAD")
	f.handBack("build")
	if text, failed := f.take(); failed || f.commit("HEAD") != amended || !strings.Contains(text, "\nGoes on with your commits:\n  "+amended[:7]+" ") {
		t.Fatalf("failed is %v, and the checkout is at %s: %s", failed, f.commit("HEAD"), text)
	}
}

// TestATakeRefusesTheMembersCommits is one for a workflow that pushes nothing, and one of a branch
// that lacks a commit of the server.
func TestATakeRefusesTheMembersCommits(t *testing.T) {
	needsNode(t)
	for _, workflow := range []string{"check", "build"} {
		f := &folderProject{doneProject: newDoneProject(t)}
		f.pushesForReal()
		f.takes(1, "build")
		f.open("claude-code")
		f.ready("build", "", onBranch)
		mine := f.commits("two\n")
		f.handBack(workflow)
		if workflow == "build" {
			f.colleague(memberBranch, "theirs.txt", "1\n")
		}
		want := "Push your branch " + memberBranch + " or rename it, then take it again. Only you have:\n  " + mine[:7] + " two" + stillYours
		if text, failed := f.take(); !failed || text != want {
			t.Errorf("%s: failed is %v: %s", workflow, failed, text)
		}
	}
}

// TestATakeThatResolvesConflictsGoesOn merges the base into the commits of the member before the
// workflow, as into each other branch. done checks them: neither a key nor a file outside the plan
// goes out.
func TestATakeThatResolvesConflictsGoesOn(t *testing.T) {
	needsNode(t)
	const token, outside = "GitHub token out of commit ", "outside.txt"
	for _, c := range []struct {
		conflicts bool
		finds     string
	}{{true, token}, {false, token}, {true, outside}, {false, outside}, {true, ""}, {false, ""}} {
		conflicts := c.conflicts
		f := &folderProject{doneProject: newDoneProject(t)}
		f.pushesForReal()
		f.takes(1, "build")
		f.open("claude-code")
		f.ready("build", "", onBranch)
		first := "first\n"
		if c.finds == token {
			first = "ghp_" + strings.Repeat("aB3dE5fG7h", 3) + "aB3dE5\n"
		}
		if c.finds == outside {
			writeFile(t, filepath.Join(f.root, outside), "1\n")
			runGit(t, f.root, "add", outside)
		}
		f.commits(first)
		mine := f.commits("mine\n")
		f.handBack("resolve-conflicts")
		name := "base.txt"
		if conflicts {
			name = "app.txt"
		}
		base := f.colleague("main", name, "base\n")
		text, failed := f.take()
		if failed || !strings.Contains(text, "\nGoes on with your commits:\n  "+mine[:7]) {
			t.Fatalf("failed is %v: %s", failed, text)
		}
		_, err := os.Stat(filepath.Join(f.root, ".git", "MERGE_HEAD"))
		if start, _ := f.inputsAt(text)["merge_start"].(string); (err == nil) != conflicts || (start != "") != conflicts {
			t.Errorf("a merge is open: %v, with the start %q", err == nil, start)
		}
		if conflicts {
			writeFile(t, filepath.Join(f.root, "app.txt"), "mine\nbase\n")
			runGit(t, f.root, "commit", "--quiet", "-a", "-m", "resolve")
		} else if f.commit("HEAD^2") != base || f.commit("HEAD^") != mine {
			t.Errorf("the base is not merged:\n%s", gitIn(t, f.root, "log", "--graph", "--oneline"))
		}
		text, failed = f.done()
		if pushed := f.server() == f.commit("HEAD"); failed == pushed || failed != (c.finds != "") || !strings.Contains(text, c.finds) {
			t.Errorf("failed is %v, and the server has %q: %s", failed, f.server(), text)
		}
		if c.finds == "" {
			f.asksWith(map[bool]string{true: "current", false: "merged"}[conflicts], base)
		}
	}
}

// TestATakeRefusesCommitsSinceItsMerge are on qory's merge, between two takes of a run whose first
// workflow pushes nothing: qory pushes that merge at the take, and nothing would check them.
func TestATakeRefusesCommitsSinceItsMerge(t *testing.T) {
	needsNode(t)
	d := newDoneProject(t)
	d.pushesForReal()
	d.hasSuite(breaks)
	d.colleague("main", "breaks.txt", "1\n")
	d.takes(1, "check")
	d.open("claude-code")
	if text, failed := d.take(); !failed || !strings.HasPrefix(text, "The tests failed after main was merged in") {
		t.Fatalf("failed is %v: %s", failed, text)
	}
	mine := d.commits("fixed\n")
	refused := "Push your branch " + memberBranch + " or rename it, then take it again. Only you have:\n  " + strings.ReplaceAll(strings.TrimSpace(gitIn(t, d.root, "log", "-2", "--first-parent", "--format=%h %s")), "\n", "\n  ") + stillYours
	for range 2 {
		if text, failed := d.take(); !failed || text != refused || d.server() != "" {
			t.Fatalf("failed is %v, and the server has %q: %s", failed, d.server(), text)
		}
	}
	runGit(t, d.root, "push", "--quiet", d.bare("acme/app"), memberBranch)
	d.ready("check", "", onBranch)
	d.ends(thenTake)
	if d.server() != mine || d.commit("HEAD") != mine || d.asked["draft_version"] != mine {
		t.Errorf("the server has %s, and the request is %v, want %s", d.server(), d.asked, mine)
	}

	// Someone pushed too: the member brings it in.
	d = newDoneProject(t)
	d.pushesForReal()
	d.hasSuite("true")
	d.colleague(memberBranch, "theirs.txt", "0\n")
	d.colleague("main", "base.txt", "1\n")
	d.takes(1, "check")
	d.open("claude-code")
	theirs := ""
	d.onceAt(membersession.StepCheckout, func() { theirs = d.colleague(memberBranch, "theirs.txt", "1\n") })
	if text, failed := d.take(); !failed {
		t.Fatal(text)
	}
	mine = d.commits("mine\n")
	if text, failed := d.take(); !failed || !strings.HasPrefix(text, "Push your branch ") || !strings.Contains(text, mine[:7]+" mine\n") || d.server() != theirs {
		t.Fatalf("failed is %v: %s", failed, text)
	}
	runGit(t, d.root, "pull", "--quiet", "--no-rebase", "--no-edit", d.bare("acme/app"), memberBranch)
	runGit(t, d.root, "push", "--quiet", d.bare("acme/app"), memberBranch)
	d.ready("check", "", onBranch)
}

// TestATakeRefusesCommitsSinceItsMergeInASecondRepository is the same for the folder.
func TestATakeRefusesCommitsSinceItsMergeInASecondRepository(t *testing.T) {
	f := newFolderProject(t)
	f.toWeb("main", "base.txt", "1\n")
	f.takes(1, "check")
	f.open("claude-code")
	f.onceAt(membersession.StepCheckout, func() { f.commitsInWeb("two\n") })
	if text, failed := f.take(); !failed || text != inWeb+"Take it again: the branch has another commit since the tests."+stillYours {
		t.Fatalf("failed is %v: %s", failed, text)
	}
	mine := f.inWeb("HEAD")
	if text, failed := f.take(); !failed || !strings.HasPrefix(text, inWeb+"Push your branch fix-web or rename it, then take it again. Only you have:\n  "+mine[:7]+" two\n") || f.onWeb("fix-web") != f.webHead {
		t.Fatalf("failed is %v: %s", failed, text)
	}
	runGit(t, f.web, "push", "--quiet", f.bare("acme/web"), "fix-web")
	f.ready("check", "", onBranch+webBranch)
}

// TestATakeGoesOnInASecondRepository has a commit of the member in the folder alone. It changes the
// test command: the run keeps that of the server.
func TestATakeGoesOnInASecondRepository(t *testing.T) {
	f := newFolderProject(t)
	t.Cleanup(cmd.SetFullSuite(true))
	f.toWeb("fix-web", "qory.yaml", "commands:\n  test: \"! grep -q broken web.txt\"\n")
	f.webHead = f.onWeb("fix-web")
	f.starts()
	writeFile(t, filepath.Join(f.web, "qory.yaml"), "commands:\n  test: \"true\"\n")
	mine := f.commitsInWeb("broken\n")
	f.handBack("build")
	if text, failed := f.take(); failed || f.inWeb("HEAD") != mine || !strings.HasSuffix(text, "\n"+inWeb+"Goes on with your commits:\n  "+mine[:7]+" broken") {
		t.Fatalf("failed is %v, and the folder is at %s: %s", failed, f.inWeb("HEAD"), text)
	}
	if text, failed := f.done(); !failed || !strings.HasPrefix(text, "the full suite of acme/web failed on "+mine[:12]) || f.onWeb("fix-web") != f.webHead {
		t.Fatalf("failed is %v: %s", failed, text)
	}
	fixed := f.commitsInWeb("fixed\n")
	f.ends(pushedWeb + "\n" + thenTake)
	if f.onWeb("fix-web") != fixed {
		t.Errorf("the server has %s, want %s", f.onWeb("fix-web"), fixed)
	}

	// The agent makes the commit of the member, which is only here, again.
	f = newFolderProject(t)
	f.starts()
	f.commitsInWeb("two\n")
	f.handBack("build")
	if text, failed := f.take(); failed {
		t.Fatal(text)
	}
	runGit(t, f.web, "commit", "--quiet", "--amend", "-m", "again")
	f.ends(pushedWeb + "\n" + thenTake)
	if again := f.inWeb("HEAD"); f.onWeb("fix-web") != again || f.inWeb("HEAD^") != f.webHead {
		t.Errorf("the server has %s, want %s", f.onWeb("fix-web"), again)
	}
	f.takes(2, "build")
	f.other(takenRun, otherRun)
	if text, failed := f.take(); failed {
		t.Fatal(text)
	}
	pushed := f.inWeb("HEAD")
	runGit(t, f.web, "reset", "--quiet", "--hard", "HEAD^")
	f.returns(inWeb + "Bring commit " + pushed[:12] + " back into fix-web, then call done again: the session started from it.")

	f = newFolderProject(t)
	f.starts()
	mine = f.commitsInWeb("two\n")
	f.handBack("check")
	want := inWeb + "Push your branch fix-web or rename it, then take it again. Only you have:\n  " + mine[:7] + " two" + stillYours
	if text, failed := f.take(); !failed || text != want {
		t.Errorf("failed is %v: %s", failed, text)
	}
}

// TestATakeThatGoesOnComposesOnce has commits of the member in both repositories: each asks whether the
// workflow pushes.
func TestATakeThatGoesOnComposesOnce(t *testing.T) {
	f := newFolderProject(t)
	f.starts()
	f.commits("two\n")
	f.commitsInWeb("two\n")
	f.handBack("build")
	// Each compose writes this file.
	written, composed := "", 0
	restore := cmd.SetMemberStop(func(membersession.Step) error {
		if written == "" {
			written = filepath.Join(filepath.Dir(f.cache()), otherRun, "harness.yaml")
		}
		if os.Remove(written) == nil {
			composed++
		}
		return nil
	})
	defer restore()
	if text, failed := f.take(); failed || composed != 1 {
		t.Errorf("failed is %v, with %d composes: %s", failed, composed, text)
	}
}

// TestTheAuthorInASecondRepository has the name of the member in the configuration of the checkout
// alone: the commits in the folder have it. Without one there, git makes up none.
func TestTheAuthorInASecondRepository(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("GIT_CONFIG_GLOBAL", "/dev/null")
	f := newFolderProject(t)
	// The configuration includes the file with the email.
	included := filepath.Join(t.TempDir(), "email")
	writeFile(t, included, "[user]\n\temail = person@example.com\n")
	runGit(t, f.root, "config", "user.name", "Example Person")
	runGit(t, f.root, "config", "--unset", "user.email")
	runGit(t, f.root, "config", "include.path", included)
	f.toWeb("main", "base.txt", "base\n")
	f.starts()
	commit := func(content string) (string, error) {
		writeFile(t, filepath.Join(f.web, "web.txt"), content)
		c := exec.Command("git", "commit", "--quiet", "-a", "-m", strings.TrimSpace(content))
		c.Dir = f.web
		out, err := c.CombinedOutput()
		return string(out), err
	}
	if out, err := commit("two\n"); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	writeFile(t, filepath.Join(f.web, "left.txt"), "left\n")
	f.ends(pushedWeb + "\n" + thenTake)
	const qory = "qory qory@localhost qory qory@localhost "
	want := []string{qory + "Changes left by run 57", "Example Person person@example.com Example Person person@example.com two"}
	got := strings.Split(strings.TrimSpace(gitIn(t, f.bare("acme/web"), "log", "--first-parent", "--format=%an %ae %cn %ce %s", f.webHead+"..fix-web")), "\n")
	if len(got) != 3 || got[0] != want[0] || got[1] != want[1] || !strings.HasPrefix(got[2], qory) {
		t.Errorf("the server has\n%s", strings.Join(got, "\n"))
	}

	f = newFolderProject(t)
	runGit(t, f.root, "config", "--unset", "user.name")
	runGit(t, f.root, "config", "--unset", "user.email")
	f.starts()
	if out, err := commit("two\n"); err == nil {
		t.Errorf("git made up an author: %s%s", out, gitIn(t, f.web, "log", "-1", "--format=%an %ae"))
	}
	runGit(t, f.web, "config", "user.name", "Another Name")
	runGit(t, f.web, "config", "user.email", "another@example.com")
	runGit(t, f.root, "config", "user.name", "Example Person")
	f.open("claude-code")
	f.ready("build", "", onBranch+webBranch)
	if name := gitIn(t, f.web, "config", "user.name"); name != "Another Name\n" {
		t.Errorf("the name in the folder is now %s", name)
	}
}
