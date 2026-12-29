package cmd_test

import (
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/qoryai/qory/cmd"
	"github.com/qoryai/qory/internal/member/membertest"
	"github.com/qoryai/qory/internal/membersession"
	"github.com/qoryai/qory/internal/proxygit/proxygittest"
)

// The folder of the change request in the second repository, and its line in the text of a take.
const (
	webFolder = ".qory/change-requests/r-2002-9-4fee0033"
	inWeb     = "In " + webFolder + " (acme/web): "
	webBranch = "\nBranch in " + webFolder + ": fix-web"
	pushedApp = "Pushed to " + memberBranch + "."
	pushedWeb = "Pushed to fix-web in acme/web."
)

// folderProject is a member's project whose work item has a change request in a second repository.
type folderProject struct {
	*doneProject
	// web is the folder of the change request, and webHead the head of its branch at the start.
	web, webHead string
	// request is the change request in the documents.
	request map[string]any
	// reported is "<path> <branch> <commit>" of each report of a push.
	reported []string
}

func newFolderProject(t *testing.T) *folderProject {
	t.Helper()
	needsNode(t)
	d := newDoneProject(t)
	d.pushesForReal()
	return withFolder(d)
}

// withFolder adds the change request in the second repository to d, whose pushes are real.
func withFolder(d *doneProject) *folderProject {
	t := d.t
	t.Helper()
	f := &folderProject{doneProject: d, web: filepath.Join(d.root, webFolder),
		request: map[string]any{"collection": "R_2002", "ref": "!9", "write_path": "fix-web", "base_ref": "main", "why": "source"}}
	d.git.Repository(t, "acme/web", "main", map[string]string{"web.txt": "one\n"})
	runGit(t, d.bare("acme/web"), "config", "http.receivepack", "true")
	f.webHead = f.toWeb("fix-web", "fix.txt", "fix\n")
	change := d.change
	d.change = func(run, documents map[string]any) {
		change(run, documents)
		documents["read_targets"] = []any{map[string]any{"collection": "R_2002", "address": map[string]any{"system": proxygittest.Host, "path": "acme/web"}}}
		documents["change_requests"] = []any{f.request}
		documents["must_understand"] = []any{"/change_requests"}
	}
	d.serve("pushed-commits", func(r membertest.Request) (string, membertest.Reply) {
		var body struct {
			Repositories []struct {
				Path, Collection, Commit string
				WritePath                string `json:"write_path"`
			}
		}
		if err := json.Unmarshal(r.Body, &body); err != nil {
			t.Error(err)
		}
		for _, p := range body.Repositories {
			f.reported = append(f.reported, p.Path+" "+p.Collection+" "+p.WritePath+" "+p.Commit)
			if p.Path == "acme/app" {
				d.pushed = append(d.pushed, p.Commit)
			}
		}
		return "", ok(204, "")
	})
	return f
}

// toWeb pushes a commit with the file name to the branch ref of the second repository.
func (f *folderProject) toWeb(ref, name, content string) string {
	f.t.Helper()
	dir := filepath.Join(tempDir(f.t), "web")
	runGit(f.t, tempDir(f.t), "clone", "--quiet", f.bare("acme/web"), dir)
	runGit(f.t, dir, "switch", "--quiet", "-C", ref, f.onWeb(ref))
	writeFile(f.t, filepath.Join(dir, name), content)
	runGit(f.t, dir, "add", "-A")
	runGit(f.t, dir, "-c", "user.name=Example", "-c", "user.email=example@example.com", "commit", "--quiet", "-m", "change "+name)
	runGit(f.t, dir, "push", "--quiet", "origin", "HEAD:refs/heads/"+ref)
	return strings.TrimSpace(gitIn(f.t, dir, "rev-parse", "HEAD"))
}

// onWeb is the head of the branch ref of the second repository at the server, or of main.
func (f *folderProject) onWeb(ref string) string {
	f.t.Helper()
	heads := strings.Fields(gitIn(f.t, f.bare("acme/web"), "for-each-ref", "--format=%(objectname)", "refs/heads/"+ref, "refs/heads/main"))
	if ref > "main" {
		slices.Reverse(heads)
	}
	return heads[0]
}

// inWeb is the commit rev of the folder.
func (f *folderProject) inWeb(rev string) string {
	f.t.Helper()
	return strings.TrimSpace(gitIn(f.t, f.web, "rev-parse", rev))
}

// commitsInWeb makes a commit in the folder with content in web.txt, and returns its id.
func (f *folderProject) commitsInWeb(content string) string {
	f.t.Helper()
	writeFile(f.t, filepath.Join(f.web, "web.txt"), content)
	runGit(f.t, f.web, "-c", "user.name=Test User", "-c", "user.email=test@example.com", "commit", "--quiet", "-a", "-m", strings.TrimSpace(content))
	return f.inWeb("HEAD")
}

// starts takes the first session, whose workflow is build.
func (f *folderProject) starts() map[string]any {
	f.t.Helper()
	f.takes(1, "build")
	f.open("claude-code")
	return f.ready("build", "", onBranch+webBranch)
}

// reports checks the reports of the pushes since the last call.
func (f *folderProject) hasReported(want ...string) {
	f.t.Helper()
	if !slices.Equal(f.reported, want) {
		f.t.Errorf("the reports are\n%s\nwant\n%s", strings.Join(f.reported, "\n"), strings.Join(want, "\n"))
	}
	f.reported = nil
}

// asksOfWeb checks what the last next-session request says of the folder.
func (f *folderProject) asksOfWeb(want map[string]any) {
	f.t.Helper()
	want["name"] = filepath.Base(webFolder)
	got, _ := json.Marshal(f.asked["change_requests"])
	if text, _ := json.Marshal([]any{want}); string(got) != string(text) {
		f.t.Errorf("the request has the change requests\n%s\nwant\n%s", got, text)
	}
}

// refuses has the server refuse each push to the repository path until the result is called.
func (f *folderProject) refuses(path string) (restore func()) {
	f.t.Helper()
	hook := filepath.Join(f.bare(path), "hooks", "pre-receive")
	writeFile(f.t, hook, "#!/bin/sh\necho 'The branch is closed.'\nexit 1\n")
	if err := os.Chmod(hook, 0o755); err != nil {
		f.t.Fatal(err)
	}
	return func() {
		if err := os.Remove(hook); err != nil {
			f.t.Fatal(err)
		}
	}
}

// TestAChangeRequestInASecondRepository is a run of two workflows that changes both repositories,
// and then one alone: what each session starts from, pushes, reports and asks with.
func TestAChangeRequestInASecondRepository(t *testing.T) {
	f := newFolderProject(t)
	inputs := f.starts()
	base := f.onWeb("main")
	has(t, inputs, map[string]any{"start_commits": []any{
		map[string]any{"path": f.root, "commit": f.head}, map[string]any{"path": f.web, "commit": f.webHead},
	}})
	entry := inputs["change_requests"].([]any)[0].(map[string]any)
	has(t, entry, map[string]any{"folder": webFolder, "branch_base": map[string]any{"commit": base, "tree": f.inWeb(base + "^{tree}")}})
	if on := strings.TrimSpace(gitIn(t, f.web, "branch", "--show-current")); on != "fix-web" || f.inWeb("HEAD") != f.webHead {
		t.Errorf("the folder is on %q at %s", on, f.inWeb("HEAD"))
	}
	if url := strings.TrimSpace(gitIn(t, f.web, "remote", "get-url", "origin")); url != f.git.URL("acme/web") {
		t.Errorf("the remote of the folder is %s", url)
	}
	if status := gitIn(t, f.root, "status", "--porcelain"); status != "" {
		t.Errorf("the status is %q", status)
	}

	app := f.commits("work\n")
	writeFile(t, filepath.Join(f.web, "web.txt"), "two\n")
	f.next = nextSession(2, "shape")
	f.ends(pushedApp + "\n" + pushedWeb + "\n" + thenTake)
	web := f.inWeb("HEAD")
	if web == f.webHead || f.onWeb("fix-web") != web || gitIn(t, f.web, "log", "-1", "--format=%s") != "Changes left by run 57\n" {
		t.Errorf("the server has %s, and the folder %s", f.onWeb("fix-web"), web)
	}
	f.hasReported("acme/web R_2002 fix-web "+web, "acme/app R_1001 "+memberBranch+" "+app)
	f.asksOfWeb(map[string]any{"draft_version": web, "base": "current", "base_version": base})

	f.takes(2, "shape")
	inputs = f.ready("shape", "", onBranch+webBranch)
	has(t, inputs, map[string]any{"start_commits": []any{
		map[string]any{"path": f.root, "commit": app}, map[string]any{"path": f.web, "commit": web},
	}})
	web = f.commitsInWeb("three\n")
	f.next = `{"next":"end"}`
	f.ends(pushedWeb + "\n" + thenTake)
	f.hasReported("acme/web R_2002 fix-web " + web)
	f.asksOfWeb(map[string]any{"draft_version": web, "base": "current", "base_version": base})

	since := f.commitsInWeb("four\n")
	f.returns("Take the next work first: commit " + since[:12] + " in " + webFolder + " is not pushed.")
	if f.onWeb("fix-web") != web {
		t.Error("done pushed after the end of the run")
	}
}

// TestACommitAfterTheEnd is one in the checkout after a done that ended the run.
func TestACommitAfterTheEnd(t *testing.T) {
	needsNode(t)
	d := newDoneProject(t)
	d.pushesForReal()
	d.takes(1, "build")
	d.open("claude-code")
	d.ready("build", "", onBranch)
	d.commits("work\n")
	d.ends(pushedApp + "\n" + thenTake)
	d.ends(pushedApp + "\n" + thenTake)
	since := d.commits("more\n")
	d.returns("Take the next work first: commit " + since[:12] + " is not pushed.")
}

// TestANewBranchInASecondRepository is a grouped change request, whose branch qory makes: it starts
// at its base, and the first push creates it.
func TestANewBranchInASecondRepository(t *testing.T) {
	f := newFolderProject(t)
	f.request = map[string]any{"collection": "R_2002", "write_path": memberBranch, "base_ref": "main", "why": "grouped"}
	f.takes(1, "build")
	f.open("claude-code")
	if text, failed := f.take(); failed {
		t.Fatal(text)
	}
	folder := f.inputs()["change_requests"].([]any)[0].(map[string]any)["folder"].(string)
	f.web = filepath.Join(f.root, folder)
	if on := strings.TrimSpace(gitIn(t, f.web, "branch", "--show-current")); on != memberBranch || f.inWeb("HEAD") != f.onWeb("main") {
		t.Errorf("the folder is on %q at %s", on, f.inWeb("HEAD"))
	}
	web := f.commitsInWeb("two\n")
	f.ends("Pushed to " + memberBranch + " in acme/web.\n" + thenTake)
	f.hasReported("acme/web R_2002 " + memberBranch + " " + web)
}

// TestARefusedPushOfTwo has the server refuse one push of two: the next done goes on with what is
// left, and the answer has both. The text of the refusal starts with what is pushed.
func TestARefusedPushOfTwo(t *testing.T) {
	for _, path := range []string{"acme/app", "acme/web"} {
		t.Run(path, func(t *testing.T) {
			f := newFolderProject(t)
			f.starts()
			app, web := f.commits("work\n"), f.commitsInWeb("two\n")
			restore := f.refuses(path)
			text, failed := f.done()
			before, _, _ := strings.Cut(text, "Git wrote:\n  remote: The branch is closed.")
			if !failed || before != map[string]string{"acme/app": pushedWeb + "\n", "acme/web": inWeb + "Nothing pushed. "}[path] {
				t.Fatalf("failed is %v: %s", failed, text)
			}
			ofWeb, ofApp := "acme/web R_2002 fix-web "+web, "acme/app R_1001 "+memberBranch+" "+app
			if path == "acme/app" {
				f.hasReported(ofWeb)
			} else {
				f.hasReported()
			}
			restore()
			f.ends(pushedApp + "\n" + pushedWeb + "\n" + thenTake)
			if path == "acme/app" {
				f.hasReported(ofApp)
			} else {
				f.hasReported(ofWeb, ofApp)
			}
			f.asksOfWeb(map[string]any{"draft_version": web, "base": "current", "base_version": f.onWeb("main")})
		})
	}
}

// TestARefusedPushOfAThirdRepository has the server refuse the second of two change requests: the text
// starts with the first one, which is pushed.
func TestARefusedPushOfAThirdRepository(t *testing.T) {
	f := newFolderProject(t)
	f.git.Repository(t, "acme/site", "main", map[string]string{"site.txt": "one\n"})
	runGit(t, f.bare("acme/site"), "config", "http.receivepack", "true")
	runGit(t, f.bare("acme/site"), "branch", "fix-site", "main")
	change := f.change
	f.change = func(run, documents map[string]any) {
		change(run, documents)
		documents["read_targets"] = append(documents["read_targets"].([]any), map[string]any{"collection": "R_3003", "address": map[string]any{"system": proxygittest.Host, "path": "acme/site"}})
		documents["change_requests"] = append(documents["change_requests"].([]any), map[string]any{"collection": "R_3003", "ref": "!3", "write_path": "fix-site", "base_ref": "main", "why": "source"})
	}
	f.takes(1, "build")
	f.open("claude-code")
	if text, failed := f.take(); failed {
		t.Fatal(text)
	}
	folder := f.inputs()["change_requests"].([]any)[1].(map[string]any)["folder"].(string)
	f.commits("work\n")
	f.commitsInWeb("two\n")
	writeFile(t, filepath.Join(f.root, folder, "site.txt"), "two\n")
	restore := f.refuses("acme/site")
	want := pushedWeb + "\nIn " + folder + " (acme/site): Git wrote:\n  remote: The branch is closed."
	for range 2 {
		if text, failed := f.done(); !failed || !strings.HasPrefix(text, want) {
			t.Fatalf("failed is %v: %s\nwant %s", failed, text, want)
		}
	}
	if f.server() != "" {
		t.Errorf("the checkout is pushed at %s", f.server())
	}
	restore()
	f.ends(pushedApp + "\n" + pushedWeb + "\nPushed to fix-site in acme/site.\n" + thenTake)
}

// TestTheReportOfASecondRepositoryIsRefused has the push of the folder at the server and its report
// not: the next done sends the report again, with no new push, and then goes on with the checkout.
func TestTheReportOfASecondRepositoryIsRefused(t *testing.T) {
	f := newFolderProject(t)
	f.starts()
	app, web := f.commits("work\n"), f.commitsInWeb("two\n")
	f.refused["pushed-commits"] = true
	if text, failed := f.done(); !failed || !strings.HasPrefix(text, "Call done again. If it fails again, show the user the cause:\n  ") {
		t.Fatalf("failed is %v: %s", failed, text)
	}
	f.hasReported()
	if f.onWeb("fix-web") != web || f.server() != "" {
		t.Errorf("the servers have %s and %q", f.onWeb("fix-web"), f.server())
	}
	f.ends(pushedApp + "\n" + pushedWeb + "\n" + thenTake)
	f.hasReported("acme/web R_2002 fix-web "+web, "acme/app R_1001 "+memberBranch+" "+app)
	f.asksOfWeb(map[string]any{"draft_version": web, "base": "current", "base_version": f.onWeb("main")})
}

// TestAStopAfterTheClone kills qory when the clone is there and the state does not have it yet: the
// next take goes on in that clone.
func TestAStopAfterTheClone(t *testing.T) {
	f := newFolderProject(t)
	var before []byte
	restore := cmd.SetMemberStop(func(membersession.Step) error {
		state := filepath.Join(f.cache(), "state.json")
		saved, err := os.ReadFile(state)
		if err != nil {
			return err
		}
		if _, err := os.Stat(f.web); err != nil {
			before = saved
			return nil
		}
		return errors.Join(os.WriteFile(state, before, 0o600), errors.New("stopped"))
	})
	f.takes(1, "build")
	f.open("claude-code")
	if text, failed := f.take(); !failed || before == nil {
		t.Fatalf("failed is %v: %s", failed, text)
	}
	restore()
	mark := filepath.Join(f.web, ".git", "mark")
	writeFile(t, mark, "the first clone\n")
	f.ready("build", "", onBranch+webBranch)
	wantFile(t, mark, "the first clone\n")
	f.commitsInWeb("two\n")
	f.ends(pushedWeb + "\n" + thenTake)
	if f.onWeb("fix-web") != f.inWeb("HEAD") {
		t.Error("the commit is not at the server")
	}
}

// TestTheChecksOfTwo has the check of the plan refuse the work in one repository: nothing goes out
// in the other either.
func TestTheChecksOfTwo(t *testing.T) {
	f := newFolderProject(t)
	f.starts()
	app, web := f.commits("work\n"), f.commitsInWeb("two\n")
	writeFile(t, filepath.Join(f.root, "outside.txt"), "x\n")
	f.returns("Nothing pushed. Not in the plan:\n  outside.txt")
	runGit(t, f.root, "reset", "--quiet", "--hard", app)
	writeFile(t, filepath.Join(f.web, "outside.txt"), "x\n")
	f.returns(inWeb + "Nothing pushed. Not in the plan:\n  outside.txt")
	if f.server() != "" || f.onWeb("fix-web") != f.webHead {
		t.Errorf("the servers have %q and %s", f.server(), f.onWeb("fix-web"))
	}
	runGit(t, f.web, "reset", "--quiet", "--hard", web)
	f.ends(pushedApp + "\n" + pushedWeb + "\n" + thenTake)
}

// TestTheSuiteOfASecondRepository is red on the last commit of the folder, and then green.
func TestTheSuiteOfASecondRepository(t *testing.T) {
	f := newFolderProject(t)
	t.Cleanup(cmd.SetFullSuite(true))
	f.webHead = f.toWeb("fix-web", "qory.yaml", "commands:\n  test: grep good web.txt\n")
	f.starts()
	f.commitsInWeb("two\n")
	f.next = nextSession(2, "shape")
	if text, failed := f.done(); !failed || !strings.HasPrefix(text, "the full suite of acme/web failed on ") || f.onWeb("fix-web") != f.webHead {
		t.Fatalf("failed is %v: %s", failed, text)
	}
	writeFile(t, filepath.Join(f.web, "qory.yaml"), "commands:\n  test: 'true'\n")
	f.commitsInWeb("good\n")
	f.ends(pushedWeb + "\n" + thenTake)
	// The command stays the one of the first session.
	f.takes(2, "shape")
	f.ready("shape", "", onBranch+webBranch)
	f.commitsInWeb("bad\n")
	if text, failed := f.done(); !failed || !strings.HasPrefix(text, "the full suite of acme/web ") {
		t.Fatalf("failed is %v: %s", failed, text)
	}
}

// TestADroppedCommitInASecondRepository: qory merged the base at the start, the suite is red on the
// agent's commit, and the agent goes back to the start. The next done tests the start.
func TestADroppedCommitInASecondRepository(t *testing.T) {
	f := newFolderProject(t)
	t.Cleanup(cmd.SetFullSuite(true))
	ran := filepath.Join(tempDir(t), "ran")
	f.webHead = f.toWeb("fix-web", "qory.yaml", "commands:\n  test: cat web.txt >> '"+ran+"'; ! grep bad web.txt\n")
	base := f.toWeb("main", "base.txt", "1\n")
	f.starts()
	start := f.inWeb("HEAD")
	if f.inWeb("HEAD^2") != base {
		t.Fatal("the base is not merged before the first workflow")
	}
	f.commits("work\n")
	f.commitsInWeb("bad\n")
	if text, failed := f.done(); !failed || !strings.HasPrefix(text, "the full suite of acme/web ") {
		t.Fatalf("failed is %v: %s", failed, text)
	}
	runGit(t, f.web, "reset", "--quiet", "--hard", start)
	f.ends(pushedApp + "\n" + pushedWeb + "\n" + thenTake)
	wantFile(t, ran, "bad\none\n")
	f.asksOfWeb(map[string]any{"draft_version": start, "base": "merged", "base_version": base})
}

// TestNoProgramOfASecondRepository has programs in the clone: neither a take nor done starts one.
func TestNoProgramOfASecondRepository(t *testing.T) {
	f := newFolderProject(t)
	f.starts()
	ran := filepath.Join(tempDir(t), "ran")
	program := filepath.Join(f.web, ".git", "hooks", "program")
	for _, name := range []string{"program", "pre-commit", "commit-msg", "post-commit", "post-index-change", "reference-transaction", "pre-push"} {
		path := filepath.Join(filepath.Dir(program), name)
		writeFile(t, path, "#!/bin/sh\necho "+name+" >> '"+ran+"'\n")
		if err := os.Chmod(path, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, key := range []string{"core.fsmonitor", "core.sshCommand", "credential.helper", "filter.x.clean", "filter.x.smudge"} {
		runGit(t, f.web, "config", key, program)
	}
	writeFile(t, filepath.Join(f.web, ".gitattributes"), "* filter=x\n")
	writeFile(t, filepath.Join(f.web, "web.txt"), "two\n")
	_ = os.Remove(ran)
	f.next = nextSession(2, "shape")
	f.ends(pushedWeb + "\n" + thenTake)
	f.takes(2, "shape")
	f.ready("shape", "", onBranch+webBranch)
	if b, err := os.ReadFile(ran); err == nil {
		t.Errorf("these programs ran:\n%s", b)
	}
}

// TestTheBaseOfASecondRepository moves before the first workflow, and during it, with a conflict
// that the next workflow resolves.
func TestTheBaseOfASecondRepository(t *testing.T) {
	f := newFolderProject(t)
	first := f.toWeb("main", "base.txt", "1\n")
	f.starts()
	if f.inWeb("HEAD^2") != first || f.onWeb("fix-web") != f.webHead {
		t.Error("the base is not merged before the first workflow, or it is pushed")
	}
	work := f.commitsInWeb("work\n")
	second := f.toWeb("main", "base.txt", "2\n")
	f.next = nextSession(2, "shape")
	f.ends(pushedWeb + "\n" + thenTake)
	f.asksOfWeb(map[string]any{"draft_version": work, "base": "merged", "base_version": second})

	f.takes(2, "shape")
	f.ready("shape", "", onBranch+webBranch)
	work = f.commitsInWeb("mine\n")
	third := f.toWeb("main", "web.txt", "theirs\n")
	f.next = nextSession(3, "resolve-conflicts")
	f.ends("Pushed to fix-web in acme/web. It conflicts with main in: web.txt.\n" + thenTake)
	f.asksOfWeb(map[string]any{"draft_version": work, "base": "conflicted", "base_version": third})

	f.takes(3, "resolve-conflicts")
	entry := f.ready("resolve-conflicts", "", onBranch+webBranch)["change_requests"].([]any)[0].(map[string]any)
	has(t, entry, map[string]any{"merge_start": f.inWeb("refs/qory/merge-start")})
	if f.inWeb("MERGE_HEAD") != third {
		t.Error("the merge is not open")
	}
	f.returns(inWeb + "Nothing pushed. These files are still in conflict: web.txt.")
	writeFile(t, filepath.Join(f.web, "web.txt"), "both\n")
	f.next = `{"next":"end"}`
	f.ends(pushedWeb + "\n" + thenTake)
	f.asksOfWeb(map[string]any{"draft_version": f.inWeb("HEAD"), "base": "current", "base_version": third})
}

// TestUnpushedWorkInASecondRepository takes the work item again with work in the folder that the
// server does not have: the same session goes on with it, and so does a new run, as for the checkout.
func TestUnpushedWorkInASecondRepository(t *testing.T) {
	f := newFolderProject(t)
	f.starts()
	work := f.commitsInWeb("two\n")
	writeFile(t, filepath.Join(f.web, "web.txt"), "three\n")
	f.open("claude-code")
	f.ready("build", "", onBranch+webBranch)
	wantFile(t, filepath.Join(f.web, "web.txt"), "three\n")

	f.other(takenRun, otherRun)
	fails := func(want string) {
		t.Helper()
		if text, failed := f.take(); !failed || text != want {
			t.Fatalf("failed is %v: %s\nwant %s", failed, text, want)
		}
	}
	fails(inWeb + "Commit or stash your changes, then take it again: web.txt.")
	runGit(t, f.web, "checkout", "--quiet", "web.txt")
	if text, failed := f.take(); failed || f.inWeb("HEAD") != work || !strings.HasSuffix(text, "\n"+inWeb+"Goes on with your commits:\n  "+work[:7]+" two") {
		t.Errorf("failed is %v: %s", failed, text)
	}
}

// TestARequiredFilterInASecondRepository has an encryption that the member turned on in the clone:
// done commits no plain text, and a new run does not switch the clone.
func TestARequiredFilterInASecondRepository(t *testing.T) {
	f := newFolderProject(t)
	f.starts()
	head := f.inWeb("HEAD")
	runGit(t, f.web, "config", "filter.git-crypt.clean", "cat")
	runGit(t, f.web, "config", "filter.git-crypt.required", "true")
	writeFile(t, filepath.Join(f.web, "secret.txt"), "plain\n")
	f.returns(inWeb + "Hand it back: qory can't commit in a checkout that has a filter of its own (git-crypt).")
	if f.inWeb("HEAD") != head {
		t.Error("done made a commit")
	}

	if err := os.Remove(filepath.Join(f.web, "secret.txt")); err != nil {
		t.Fatal(err)
	}
	f.other(takenRun, otherRun)
	want := inWeb + "Fix this in your checkout, then take it again:\n  the configuration of this checkout alone has the filter git-crypt"
	if text, failed := f.take(); !failed || text != want {
		t.Errorf("failed is %v: %s\nwant %s", failed, text, want)
	}
}

// other has the next takes, and the calls of the run, with each of the strings of before replaced
// by the one after it.
func (f *folderProject) other(replace ...string) {
	f.t.Helper()
	to := strings.NewReplacer(replace...)
	taken := f.taken
	taken.Body = to.Replace(taken.Body)
	f.Reply(http.MethodPost, takePath, taken)
	run := "/v1/runs/" + otherRun
	f.Reply(http.MethodGet, run+"/findings", ok(200, `{"bases":[],"findings":[]}`))
	f.Reply(http.MethodGet, run+"/artifacts", ok(200, `{"version":1,"artifacts":[]}`))
	item := `{"version":1,"work_item":{"id":"wi_8Kx2mQ4vT9","number":341},"run":{"id":"` + takenRun + `","number":57},` +
		`"stage":{"id":"st_8w3k0q9t2v","slug":"build","round":1,"rounds":3},"inputs":[],"outputs":[],"pushed_commits":[],"stages":[]}`
	f.Reply(http.MethodGet, run+"/work-item", ok(200, to.Replace(item)))
}

// TestAnotherWorkItemWithFolders hands a work item back with work in the folder that no commit has,
// works on another one, and comes back: the work is there.
func TestAnotherWorkItemWithFolders(t *testing.T) {
	f := newFolderProject(t)
	f.starts()
	f.commitsInWeb("two\n")
	writeFile(t, filepath.Join(f.web, "new.txt"), "new\n")
	f.Reply(http.MethodPost, "/v1/work-items/wi_8Kx2mQ4vT9/hand-back", membertest.Reply{Status: http.StatusNoContent})
	f.p.want("hand_back", `{}`, "Work item 341 is handed back.")
	wantFile(t, filepath.Join(f.web, "new.txt"), "new\n")

	first := f.taken
	f.other(`"number":341`, `"number":342`, "wi_8Kx2mQ4vT9", "wi_other", takenRun, otherRun)
	// A stop after the move does not lose the line.
	restore := cmd.SetMemberStop(func(step membersession.Step) error {
		if step == membersession.StepCheckout {
			return errors.New("stopped")
		}
		return nil
	})
	if text, failed := f.takesOther(); !failed {
		t.Fatal(text)
	}
	restore()
	text, failed := f.takesOther()
	kept, _ := filepath.Glob(filepath.Join(f.root, ".qory", "runs", "*", "change-requests", filepath.Base(webFolder)))
	if len(kept) != 1 {
		t.Fatalf("the clones of the first work item are in %q", kept)
	}
	at, err := filepath.Rel(f.root, kept[0])
	if want := "\nShow the user: Your work in acme/web is kept with work item 341, in " + at + "."; failed || err != nil || !strings.HasSuffix(text, want) || strings.Count(text, "Show the user") != 1 {
		t.Errorf("failed is %v, %v: %s\nwant the end %s", failed, err, text, want)
	}
	wantFile(t, filepath.Join(kept[0], "new.txt"), "new\n")
	if f.inWeb("HEAD") != f.webHead {
		t.Error("the folder of the other work item is not a new one")
	}
	if _, err := os.Stat(filepath.Join(f.web, "new.txt")); err == nil {
		t.Error("the other work item has the file of the first")
	}
	f.Reply(http.MethodPost, "/v1/work-items/wi_other/hand-back", membertest.Reply{Status: http.StatusNoContent})
	f.p.want("hand_back", `{}`, "Work item 342 is handed back.")

	f.Reply(http.MethodPost, takePath, first)
	runGit(t, f.root, "switch", "--quiet", memberBranch)
	f.ready("build", "", onBranch+webBranch)
	wantFile(t, filepath.Join(f.web, "new.txt"), "new\n")
	wantFile(t, filepath.Join(f.web, "web.txt"), "two\n")
}

// takesOther takes work item 342, and returns the text of the take.
func (f *folderProject) takesOther() (text string, failed bool) {
	f.t.Helper()
	if text, failed := f.p.call("take", `{"work_item":342}`); failed {
		return text, failed
	}
	return f.result()
}

// TestAnotherWorkItemWithNoWorkInAFolder has a new branch in the folder, with no commit: the
// text of the next work item says nothing of it. With a commit, it does.
func TestAnotherWorkItemWithNoWorkInAFolder(t *testing.T) {
	for _, commits := range []bool{false, true} {
		f := newFolderProject(t)
		f.request = map[string]any{"collection": "R_2002", "write_path": memberBranch, "base_ref": "main", "why": "grouped"}
		f.takes(1, "build")
		f.open("claude-code")
		if text, failed := f.take(); failed {
			t.Fatal(text)
		}
		dirs, _ := filepath.Glob(filepath.Join(f.root, ".qory", "change-requests", "r-*"))
		if len(dirs) != 1 {
			t.Fatalf("the folders are %q", dirs)
		}
		if f.web = dirs[0]; commits {
			f.commitsInWeb("two\n")
		}
		f.Reply(http.MethodPost, "/v1/work-items/wi_8Kx2mQ4vT9/hand-back", membertest.Reply{Status: http.StatusNoContent})
		f.p.want("hand_back", `{}`, "Work item 341 is handed back.")
		f.other(`"number":341`, `"number":342`, "wi_8Kx2mQ4vT9", "wi_other", takenRun, otherRun)
		if text, failed := f.takesOther(); failed || strings.Contains(text, "Show the user: Your work in acme/web is kept with work item 341") != commits {
			t.Errorf("with commits %v, failed is %v: %s", commits, failed, text)
		}
	}
}

// TestAFolderInTheWay is something of the member where qory clones change requests.
func TestAFolderInTheWay(t *testing.T) {
	f := newFolderProject(t)
	mine := filepath.Join(f.root, ".qory", "change-requests", "notes.txt")
	writeFile(t, mine, "mine\n")
	f.takes(1, "build")
	f.open("claude-code")
	text, failed := f.take()
	if want := "Move .qory/change-requests away, then take it again: qory clones change requests there."; !failed || text != want {
		t.Fatalf("failed is %v: %s", failed, text)
	}
	wantFile(t, mine, "mine\n")
	if err := os.RemoveAll(filepath.Dir(mine)); err != nil {
		t.Fatal(err)
	}
	f.ready("build", "", onBranch+webBranch)
}

// TestAProtectedBranchInASecondRepository is a grouped change request on the base of another.
func TestAProtectedBranchInASecondRepository(t *testing.T) {
	f := newFolderProject(t)
	f.request = map[string]any{"collection": "R_2002", "write_path": "qory/base", "base_ref": "qory/base", "why": "grouped"}
	f.takes(1, "build")
	f.open("claude-code")
	if text, failed := f.take(); !failed || !strings.HasPrefix(text, "Update qory, then try again: it cannot read the answer of ") {
		t.Fatalf("failed is %v: %s", failed, text)
	}
}

// TestTheWorkItemIsFreedBetweenPushes has another member free the work item before the push of the
// folder, and between that one and the push of the checkout.
func TestTheWorkItemIsFreedBetweenPushes(t *testing.T) {
	for _, pushes := range []int{0, 1} {
		f := newFolderProject(t)
		f.starts()
		f.commits("work\n")
		mine, web := f.commitsInWeb("two\n"), f.webHead
		if pushes == 1 {
			web = mine
		}
		f.ended = ok(http.StatusConflict, `{"error":"run_ended"}`)
		f.goesOn = func(ask int) bool { return ask <= 1+pushes }
		f.returns(workEnded)
		if f.onWeb("fix-web") != web || f.server() != "" {
			t.Errorf("after %d pushes, the servers have %s and %q, want %s and none", pushes, f.onWeb("fix-web"), f.server(), web)
		}
	}
}
