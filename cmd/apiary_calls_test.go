//go:build unix

package cmd_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/qoryai/forager/link"
	"github.com/qoryai/forager/session"

	"github.com/qoryai/qory/cmd"
	"github.com/qoryai/qory/internal/apiarydir"
	"github.com/qoryai/qory/internal/filecall"
	"github.com/qoryai/qory/internal/member/membertest"
	"github.com/qoryai/qory/internal/proxygit/proxygittest"
)

const (
	runPath = "/v1/runs/" + takenRun

	notServed  = "Take the work item again, then run this again."
	maybeSent  = "Read the artifact index, and try again if the version is not there. POST /artifacts may have stored it (503 unavailable)."
	workEnded  = "Take the work item again: your work on it here has ended."
	noRun      = "Check your access to the workspace of the work item: Qory Apiary does not find the run."
	stored3    = `{"version":1,"artifact":{"type":"brief","name":"main","version":{"id":"av_3","number":3}}}`
	aWorkItem  = `{"version":1,"work_item":{"id":"wi_8Kx2mQ4vT9","number":341},"inputs":[],"outputs":[]}`
	hostileID  = "0123456789abcdef0123456789abcdef"
	briefToGet = "brief.md"
)

// memberSession is a folder in which Claude Code took work item 341, with a check that
// passes every POST and keeps it in checked.
type memberSession struct {
	*membertest.Server
	*program
	root    string
	checked *[]session.RunAPIRequest
}

func startMemberSession(t *testing.T, root string, oldnew ...string) memberSession {
	t.Helper()
	s, _ := memberServer(t)
	checked := new([]session.RunAPIRequest)
	t.Cleanup(cmd.SetMemberCheck(func(_ context.Context, r session.RunAPIRequest) (*session.RunAPIRefusal, error) {
		*checked = append(*checked, r)
		return nil, nil
	}))
	s.Reply(http.MethodPost, takePath, answer(t, "run", oldnew...))
	p := openProgram(t, s, "claude-code", "")
	p.want("take", take341, taken341)
	return memberSession{s, p, root, checked}
}

func ok(status int, body string) membertest.Reply {
	return membertest.Reply{Status: status, Body: body}
}

// nothingKept fails when a command stored an output on this computer.
func (s memberSession) nothingKept() {
	s.t.Helper()
	if entries, _ := os.ReadDir(filepath.Join(s.root, ".qory", "artifacts", "brief")); len(entries) != 0 {
		s.t.Errorf("the output is stored on this computer: %v", entries)
	}
}

// TestCommandsOfAMember has each command of a workflow in a member's session, from a folder
// inside the checkout.
func TestCommandsOfAMember(t *testing.T) {
	root := newCheckout(t)
	s := startMemberSession(t, root)
	sub := filepath.Join(root, "sub")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Chdir(sub)

	s.Reply(http.MethodGet, runPath+"/work-item", ok(200, aWorkItem))
	if out, err := run(t, "work-item", "show"); err != nil || !strings.Contains(out, `"number":341`) {
		t.Errorf("work-item show: %v\n%s", err, out)
	}

	s.Reply(http.MethodGet, runPath+"/artifacts", ok(200, indexOf(artifactEntry("brief", "main", "", 1, versionEntry("av_1", 1, fileEntry("a brief.md", "the brief"))))))
	s.Reply(http.MethodGet, runPath+"/artifacts/av_1/files/a%20brief.md", ok(200, "the brief"))
	out, err := run(t, "artifact", "pull", "brief")
	if err != nil {
		t.Errorf("artifact pull: %v", err)
	}
	found, _ := filepath.Glob(filepath.Join(root, ".qory", "artifacts", "brief", "main", "*", "a brief.md"))
	if len(found) != 1 || out != filepath.Join(root, ".qory", "artifacts")+"/\n" {
		t.Errorf("the brief is at %v, and the output is\n%s", found, out)
	}

	writeFile(t, briefToGet, "a new brief")
	s.Reply(http.MethodPost, runPath+"/artifacts", ok(201, stored3))
	if out, err := run(t, "artifact", "push", "brief", briefToGet); err != nil || !strings.Contains(out, "3") {
		t.Errorf("artifact push: %v\n%s", err, out)
	}
	s.Reply(http.MethodPost, runPath+"/verdict", ok(201, strings.ReplaceAll(stored3, "brief", "verdict")))
	if out, err := run(t, "run", "verdict", "passed"); err != nil || out != "Stored the verdict passed as version 3.\n" {
		t.Errorf("run verdict: %v\n%s", err, out)
	}

	var paths []string
	for _, r := range *s.checked {
		paths = append(paths, r.Path)
		if got := r.Header.Get(link.QorySessionHeader); got != "1" || !json.Valid(r.Body) {
			t.Errorf("%s is checked for session %q with the body %s", r.Path, got, r.Body)
		}
	}
	if !slices.Equal(paths, []string{"/artifacts", "/verdict"}) {
		t.Errorf("checked are %v", paths)
	}
	if sent := s.Requests(http.MethodPost, runPath+"/artifacts"); len(sent) != 1 || string(sent[0].Body) != string((*s.checked)[0].Body) || sent[0].Query.Get("session") != "1" {
		t.Errorf("sent are %+v", sent)
	}
	if left, _ := os.ReadDir(filepath.Join(root, ".qory", "runs", takenRun, "calls")); len(left) != 0 {
		t.Errorf("the calls %v stay", left)
	}
	if changes := gitOut(t, root, "status", "--porcelain", "--untracked-files=all"); strings.Contains(changes, ".qory") {
		t.Errorf("git sees %s", changes)
	}
}

// TestRefusedCommands has what stops a push: the command prints it, and stores nothing on
// this computer.
func TestRefusedCommands(t *testing.T) {
	refuse := func(r *session.RunAPIRefusal, err error) func(context.Context, session.RunAPIRequest) (*session.RunAPIRefusal, error) {
		return func(context.Context, session.RunAPIRequest) (*session.RunAPIRefusal, error) { return r, err }
	}
	pass := refuse(nil, nil)
	for _, c := range []struct {
		name   string
		check  func(context.Context, session.RunAPIRequest) (*session.RunAPIRefusal, error)
		reply  membertest.Reply
		text   string
		status int
		sent   int
	}{
		{"no check", nil, membertest.Reply{}, "Take the work item again, then run this again.", 1, 0},
		{"the check refuses", refuse(&session.RunAPIRefusal{Status: 422, Code: "push_check_failed", Message: "Fix the brief.", Findings: []string{"line 1"}}, nil),
			membertest.Reply{}, "Fix the brief.\nline 1", cmd.ExitArtifactRefused, 0},
		{"the check fails", refuse(nil, errors.New("no engine")), membertest.Reply{}, "Run this again: the check did not finish.", 1, 0},
		{"an unknown type", pass, ok(422, `{"error":"unknown_type","message":"Use a type of the process."}`), "Use a type of the process.", cmd.ExitArtifactRefused, 1},
		{"the end", pass, ok(409, `{"error":"run_ended"}`), workEnded, 1, 1},
		{"no run", pass, ok(404, `{"error":"not_found"}`), noRun, 1, 1},
		{"no log-in", pass, ok(401, `{"error":"unauthorized"}`), "Log in again: qory apiary login ", 1, 1},
		{"too many", pass, membertest.Reply{Status: 429, Body: `{"error":"rate_limited"}`, Header: http.Header{"Retry-After": {"60"}}}, "Try again in 1 minute: too many requests.", 1, 1},
		{"a lost answer", pass, membertest.Reply{Lost: true}, maybeSent, 1, 1},
		{"another server", pass, membertest.Reply{Status: 201, Body: stored3, Unsigned: true}, "Check the address ", 1, 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			s := startMemberSession(t, newCheckout(t))
			s.close()
			t.Cleanup(cmd.SetMemberCheck(c.check))
			p := openProgram(t, s.Server, "claude-code", "")
			p.want("take", take341, taken341)
			s.Reply(http.MethodPost, runPath+"/artifacts", c.reply)
			writeFile(t, briefToGet, "text")
			out, err := run(t, "artifact", "push", "brief", briefToGet)
			if err == nil {
				t.Fatalf("the push passes: %s", out)
			}
			if got := err.Error(); got != c.text && !(strings.HasSuffix(c.text, " ") && strings.HasPrefix(got, c.text+s.URL)) {
				t.Errorf("the text is\n%s\nwant\n%s", got, c.text)
			}
			if got := cmd.ExitCode(err); got != c.status {
				t.Errorf("exit status %d, want %d", got, c.status)
			}
			if n := len(s.Requests(http.MethodPost, runPath+"/artifacts")); n != c.sent {
				t.Errorf("%d requests, want %d", n, c.sent)
			}
			s.nothingKept()
		})
	}
}

// TestCommandsAfterANewLogIn has a member who logs out and in again during the work: the
// commands work without a new take.
func TestCommandsAfterANewLogIn(t *testing.T) {
	s := startMemberSession(t, newCheckout(t))
	s.Reply(http.MethodGet, runPath+"/work-item", ok(200, aWorkItem))
	fails := func(want string) {
		t.Helper()
		if _, err := run(t, "work-item", "show"); err == nil || err.Error() != want {
			t.Errorf("work-item show: %v, want %s", err, want)
		}
	}
	s.NewKey()
	fails("Log in again: qory apiary login " + s.URL)
	root, err := apiarydir.Root()
	if err != nil {
		t.Fatal(err)
	}
	host, err := apiarydir.HostName(s.URL)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(string(apiarydir.KeyDir(root, host, apiarydir.KindMember))); err != nil {
		t.Fatal(err)
	}
	fails("Log in first: qory apiary login " + s.URL)
	logInAs(t, s.Server, membertest.NextKeyID)
	if out, err := run(t, "work-item", "show"); err != nil || !strings.Contains(out, `"number":341`) {
		t.Errorf("work-item show: %v\n%s", err, out)
	}
	if sent := s.Requests(http.MethodGet, runPath+"/work-item"); len(sent) != 1 || sent[0].Query.Get("session") != "1" {
		t.Errorf("sent are %+v", sent)
	}
	s.want("take", take341, taken341)
}

// TestALostRead has a read whose first answer got lost: it is sent again with a new time.
func TestALostRead(t *testing.T) {
	s := startMemberSession(t, newCheckout(t))
	s.Reply(http.MethodGet, runPath+"/work-item", membertest.Reply{Lost: true}, ok(200, aWorkItem))
	if _, err := run(t, "work-item", "show"); err != nil {
		t.Error(err)
	}
	got := s.Requests(http.MethodGet, runPath+"/work-item")
	if len(got) != 2 || got[0].Time == got[1].Time {
		t.Errorf("the requests are %+v", got)
	}
	s.Reply(http.MethodGet, runPath+"/work-item", membertest.Reply{Lost: true})
	_, err := run(t, "work-item", "show")
	if err == nil || !strings.HasPrefix(err.Error(), "Check that "+s.URL+" is reachable, then try again: ") {
		t.Errorf("the text is %v", err)
	}
}

// TestCommandsWithoutAServer has a member who closed the program: each command stops at
// once, until the work item is taken again or handed back.
func TestCommandsWithoutAServer(t *testing.T) {
	root := newCheckout(t)
	s := startMemberSession(t, root)
	s.close()
	writeFile(t, briefToGet, "text")
	commands := [][]string{
		{"work-item", "show"}, {"artifact", "pull"}, {"artifact", "push", "brief", briefToGet}, {"run", "verdict", "passed"}, {"destination", "clone", webID},
	}
	for _, args := range commands {
		if _, err := run(t, args...); err == nil || err.Error() != notServed || cmd.ExitCode(err) != 1 {
			t.Errorf("%v: %v", args, err)
		}
	}
	s.nothingKept()

	p := openProgram(t, s.Server, "claude-code", "")
	p.want("take", take341, taken341)
	s.Reply(http.MethodGet, runPath+"/work-item", ok(200, aWorkItem))
	if _, err := run(t, "work-item", "show"); err != nil {
		t.Error(err)
	}
	s.Reply(http.MethodPost, handBackPath, membertest.Reply{Status: http.StatusNoContent})
	p.want("hand_back", `{}`, "Work item 341 is handed back.")
	if _, err := run(t, "artifact", "push", "brief", briefToGet); err != nil {
		t.Errorf("outside a run: %v", err)
	}
}

// TestCommandsOfTwoWorkItems has two work items in a folder outside a checkout: the commands
// belong to the one that was taken last. After its hand back they stop, since the folder
// still has the other one.
func TestCommandsOfTwoWorkItems(t *testing.T) {
	s := startMemberSession(t, emptyDir(t), branchKind, campaignKind)
	s.Reply(http.MethodPost, takePath, answer(t, "run", branchKind, campaignKind, "341", "342", "wi_8Kx2mQ4vT9", "wi_other", takenRun, otherRun))
	s.want("take", `{"work_item":342}`, "Work item 342 is yours: https://control.example.com/work-items/wi_other\nStage: Build, round 1 of 3")
	s.Reply(http.MethodGet, "/v1/runs/"+otherRun+"/work-item", ok(200, aWorkItem))
	if _, err := run(t, "work-item", "show"); err != nil {
		t.Error(err)
	}
	s.Reply(http.MethodPost, "/v1/work-items/wi_other/hand-back", membertest.Reply{Status: http.StatusNoContent})
	s.want("hand_back", `{"work_item":342}`, "Work item 342 is handed back.")
	if _, err := run(t, "work-item", "show"); err == nil || err.Error() != notServed {
		t.Errorf("after the hand back: %v", err)
	}
	s.Reply(http.MethodPost, handBackPath, membertest.Reply{Status: http.StatusNoContent})
	s.want("hand_back", `{}`, "Work item 341 is handed back.")
	if _, err := run(t, "work-item", "show"); cmd.ExitCode(err) != cmd.ExitNoWorkItem {
		t.Errorf("after both: %v", err)
	}
}

// TestCommandsFromAnotherFolder has the folders inside a member's session that have a .git:
// a linked worktree and a submodule in the checkout, and a clone of a destination in the
// cache. Their commands belong to the session. A linked worktree with a work item of its own
// has its own session.
func TestCommandsFromAnotherFolder(t *testing.T) {
	root := newCheckout(t)
	library := tempDir(t)
	runGit(t, root, "clone", "--quiet", root, library)
	runGit(t, root, "-c", "protocol.file.allow=always", "submodule", "--quiet", "add", library, "library")
	runGit(t, root, "commit", "--quiet", "-m", "library")
	inside, beside := filepath.Join(root, ".claude", "worktrees", "a"), filepath.Join(tempDir(t), "b")
	s := startMemberSession(t, root)
	for _, tree := range []string{inside, beside} {
		runGit(t, root, "worktree", "add", "--quiet", tree)
	}
	cache, err := os.UserCacheDir()
	if err != nil {
		t.Fatal(err)
	}
	clone := filepath.Join(cache, "qory", "member", "runs", takenRun, "destinations", "code.example.com", "acme", "web")
	runGit(t, root, "clone", "--quiet", root, clone)
	brief := filepath.Join(tempDir(t), briefToGet)
	writeFile(t, brief, "text")
	s.Reply(http.MethodPost, runPath+"/artifacts", ok(201, stored3))
	sent := 0
	for _, dir := range []string{inside, filepath.Join(root, "library"), clone} {
		t.Chdir(dir)
		if out, err := run(t, "artifact", "push", "brief", brief); err != nil {
			t.Errorf("%s: %v\n%s", dir, err, out)
		}
		sent++
		if n := len(s.Requests(http.MethodPost, runPath+"/artifacts")); n != sent {
			t.Errorf("%s: %d outputs were sent, want %d", dir, n, sent)
		}
		if _, err := os.Lstat(filepath.Join(dir, ".qory")); err == nil {
			t.Errorf("%s has a .qory", dir)
		}
	}

	t.Chdir(beside)
	s.Reply(http.MethodPost, takePath, answer(t, "run", "341", "342", "wi_8Kx2mQ4vT9", "wi_other", takenRun, otherRun))
	openProgram(t, s.Server, "claude-code", "").call("take", `{"work_item":342}`)
	s.Reply(http.MethodPost, "/v1/runs/"+otherRun+"/artifacts", ok(201, stored3))
	if _, err := run(t, "artifact", "push", "brief", brief); err != nil {
		t.Error(err)
	}
	if n := len(s.Requests(http.MethodPost, "/v1/runs/"+otherRun+"/artifacts")); n != 1 {
		t.Errorf("%d outputs of the other work item, want 1", n)
	}
}

// TestTheClonesGo has the clones of a run: they go when the work item has another run and
// when it is handed back. What a link there leads to stays.
func TestTheClonesGo(t *testing.T) {
	s := startMemberSession(t, newCheckout(t))
	cache, err := os.UserCacheDir()
	if err != nil {
		t.Fatal(err)
	}
	kept := filepath.Join(tempDir(t), "kept.txt")
	writeFile(t, kept, "text")
	clones := func(id string) string {
		dir := filepath.Join(cache, "qory", "member", "runs", id, "destinations")
		writeFile(t, filepath.Join(dir, "code.example.com", "acme", "web", "a.txt"), "text")
		if err := os.Symlink(filepath.Dir(kept), filepath.Join(dir, "link")); err != nil {
			t.Fatal(err)
		}
		return dir
	}
	gone := func(when, dir string) {
		t.Helper()
		if _, err := os.Lstat(dir); err == nil {
			t.Errorf("the clones stay after %s", when)
		}
		if _, err := os.Stat(filepath.Join(filepath.Dir(dir), "state.json")); err != nil {
			t.Error(err)
		}
		wantFile(t, kept, "text")
	}
	first := clones(takenRun)
	s.Reply(http.MethodPost, takePath, answer(t, "run", takenRun, otherRun))
	s.want("take", take341, taken341)
	gone("the next run", first)

	second := clones(otherRun)
	s.Reply(http.MethodPost, handBackPath, membertest.Reply{Status: http.StatusNoContent})
	s.want("hand_back", `{}`, "Work item 341 is handed back.")
	gone("the hand back", second)
}

// TestTheProgramClosesInACommand ends the server while Qory Apiary has the request.
func TestTheProgramClosesInACommand(t *testing.T) {
	s := startMemberSession(t, newCheckout(t))
	done := make(chan struct{}, 2)
	closed := ok(200, aWorkItem)
	closed.Before = func() { s.close(); done <- struct{}{} }
	s.Reply(http.MethodGet, runPath+"/work-item", closed)
	if _, err := run(t, "work-item", "show"); err == nil || err.Error() != notServed {
		t.Errorf("a read: %v", err)
	}
	<-done
	p := openProgram(t, s.Server, "claude-code", "")
	p.want("take", take341, taken341)
	closed = ok(201, stored3)
	closed.Before = func() { p.close(); done <- struct{}{} }
	s.Reply(http.MethodPost, runPath+"/artifacts", closed)
	writeFile(t, briefToGet, "text")
	if _, err := run(t, "artifact", "push", "brief", briefToGet); err == nil || err.Error() != maybeSent {
		t.Errorf("a push: %v", err)
	}
	<-done
	s.nothingKept()
}

// TestCommandsAtOnce has two commands and a ping of the program at the same time: none
// waits for another.
func TestCommandsAtOnce(t *testing.T) {
	s := startMemberSession(t, newCheckout(t))
	var both, commands sync.WaitGroup
	both.Add(2)
	pinged := make(chan struct{})
	slow := ok(200, aWorkItem)
	slow.Before = func() { both.Done(); <-pinged }
	s.Reply(http.MethodGet, runPath+"/work-item", slow)
	for range 2 {
		commands.Go(func() {
			if _, err := run(t, "work-item", "show"); err != nil {
				t.Error(err)
			}
		})
	}
	both.Wait()
	s.write(`{"jsonrpc":"2.0","id":"p","method":"ping"}`)
	if m, ok := s.read(); !ok || m["id"] != "p" {
		t.Errorf("the ping got %v", m)
	}
	close(pinged)
	commands.Wait()
}

// TestRequestsOfTheAgent has requests that no command makes: Qory Apiary gets none.
func TestRequestsOfTheAgent(t *testing.T) {
	root := newCheckout(t)
	s := startMemberSession(t, root)
	place := filecall.Find(root)
	for _, c := range [][2]string{
		{"POST", "/end"}, {"POST", "/next-session"}, {"POST", "/pushed-commits"}, {"POST", "/findings"}, {"POST", "/work-item"},
		{"DELETE", "/artifacts"}, {"GET", "/"}, {"GET", "/verdict"}, {"GET", "/artifacts/av_1"},
		{"GET", "/artifacts/../../" + otherRun + "/work-item"}, {"GET", "/artifacts/av_1/files/.."}, {"GET", "/artifacts/av_1/files/%2e%2e"},
		{"GET", "/artifacts/av_1/files/a%2Fb"}, {"GET", "/artifacts/%2E%2E/files/a"}, {"GET", "/work-item/"},
	} {
		req, err := http.NewRequest(c[0], "http://qory.invalid", nil)
		if err != nil {
			t.Fatal(err)
		}
		if req.URL, err = req.URL.Parse("http://qory.invalid/x"); err != nil {
			t.Fatal(err)
		}
		req.URL.Path, req.URL.RawPath = unescaped(t, c[1]), c[1]
		resp, err := place.RoundTrip(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusForbidden {
			t.Errorf("%s %s has the status %d", c[0], c[1], resp.StatusCode)
		}
	}

	// A request in the folder of another run is not taken.
	calls := filepath.Join(root, ".qory", "runs", otherRun, "calls", hostileID)
	writeFile(t, filepath.Join(calls, "request.json"), `{"method":"GET","path":"/work-item"}`)
	s.Reply(http.MethodGet, runPath+"/work-item", ok(200, aWorkItem))
	if _, err := run(t, "work-item", "show"); err != nil {
		t.Error(err)
	}
	if _, err := os.Stat(filepath.Join(calls, "answer.json")); err == nil {
		t.Error("the request of another run has an answer")
	}
	if n := len(s.Requests(http.MethodGet, runPath+"/work-item")); n != 1 || len(*s.checked) != 0 {
		t.Errorf("%d reads and %d checks", n, len(*s.checked))
	}
}

func unescaped(t *testing.T, path string) string {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, "http://qory.invalid"+path, nil)
	if err != nil {
		t.Fatal(err)
	}
	return req.URL.Path
}

// TestARunOnAMachineInAMembersFolder has QORY_RUN_API: the commands use it alone.
func TestARunOnAMachineInAMembersFolder(t *testing.T) {
	s := startMemberSession(t, newCheckout(t))
	startRunAPI(t)
	if out, err := run(t, "work-item", "show"); err != nil || !strings.Contains(out, `"number":12`) {
		t.Errorf("%v\n%s", err, out)
	}
	if n := len(s.Requests(http.MethodGet, runPath+"/work-item")); n != 0 {
		t.Errorf("%d requests of the member", n)
	}
}

// overSSH has ssh reach the repositories in the folder dir, on any host.
func overSSH(t *testing.T, dir string) {
	t.Helper()
	ssh := filepath.Join(tempDir(t), "ssh")
	writeFile(t, ssh, fmt.Sprintf("#!/bin/sh\ncd %q || exit 1\nfor last; do :; done\neval \"$(echo \"$last\" | sed \"s:'/:':\")\"\n", dir))
	if err := os.Chmod(ssh, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_SSH_COMMAND", ssh)
}

// TestDestinationsOfAMember clones with the member's git: over https, and over ssh where
// https has no sign-in.
func TestDestinationsOfAMember(t *testing.T) {
	root := newCheckout(t)
	git := proxygittest.Start(t)
	git.Repository(t, "acme/web", "main", map[string]string{"README.md": "web\n"})
	for _, name := range []string{"HTTPS_PROXY", "https_proxy"} {
		t.Setenv(name, git.Proxy.URL)
	}
	t.Setenv("GIT_SSL_CAINFO", git.Proxy.CABundle)
	t.Setenv("GIT_SSH_COMMAND", "false")
	list, err := json.Marshal([]any{
		destinationOf(webID, "acme/web"), destinationOf(backID, "acme/back"),
		map[string]any{"id": deskID, "target": map[string]any{"collection": "desk-7"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	reply := answer(t, "run")
	var doc map[string]any
	if err := json.Unmarshal([]byte(reply.Body), &doc); err != nil {
		t.Fatal(err)
	}
	doc["run"].(map[string]any)["documents"].(map[string]any)["inputs"].(map[string]any)["destinations"] = json.RawMessage(list)
	body, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	s, _ := memberServer(t)
	s.Reply(http.MethodPost, takePath, ok(200, string(body)))
	p := openProgram(t, s, "claude-code", "")
	p.want("take", take341, taken341)

	out, err := run(t, "destination", "clone", webID, webID)
	line, _, _ := strings.Cut(out, "\n")
	dir := strings.TrimPrefix(line, webID+" ")
	if err != nil || out != line+"\n"+line+"\n" || !strings.HasSuffix(dir, filepath.Join("destinations", proxygittest.Host, "acme", "web")) || strings.HasPrefix(dir, root+"/.qory") {
		t.Fatalf("the clone: %v\n%s", err, out)
	}
	wantFile(t, filepath.Join(dir, "README.md"), "web\n")

	_, err = run(t, "destination", "clone", backID)
	if want := "Check that your git can read this repository, then clone it again:\n  https://" + proxygittest.Host + "/acme/back"; err == nil || err.Error() != want || cmd.ExitCode(err) != 1 {
		t.Errorf("no sign-in: %v", err)
	}
	for id, want := range map[string]string{
		unlistedID:                   "Use an id from destinations in the run's inputs: " + unlistedID + " is not one of them.",
		"https://evil.example.com/a": "Use an id from destinations in the run's inputs: https://evil.exa... is not one of them.",
		deskID:                       "Clone only a destination with an address: " + deskID + " has none, so it has no repository.",
	} {
		if _, err := run(t, "destination", "clone", id); err == nil || err.Error() != want || cmd.ExitCode(err) != cmd.ExitInput {
			t.Errorf("%s: %v", id, err)
		}
	}

	// ssh runs the command that git gives it on the host. Here it is this computer.
	served := tempDir(t)
	runGit(t, root, "clone", "--quiet", "--bare", root, filepath.Join(served, "acme", "back.git"))
	overSSH(t, served)
	if out, err := run(t, "destination", "clone", backID); err != nil || !strings.HasSuffix(out, "/acme/back\n") {
		t.Errorf("over ssh: %v\n%s", err, out)
	}
}

// TestDestinationsOfAMemberWithoutAny is a run whose inputs have none.
func TestDestinationsOfAMemberWithoutAny(t *testing.T) {
	startMemberSession(t, newCheckout(t), `"destinations": [`, `"others": [`)
	_, err := run(t, "destination", "clone", webID)
	if err == nil || err.Error() != "Run qory destination clone only in a run whose inputs list destinations." || cmd.ExitCode(err) != cmd.ExitInput {
		t.Error(err)
	}
}

// TestTheFolderOfTheCallsIsALink has a .qory/runs that leads out of the checkout: the take
// stops, and nothing is written there.
func TestTheFolderOfTheCallsIsALink(t *testing.T) {
	root, outside := newCheckout(t), tempDir(t)
	if err := os.Mkdir(filepath.Join(root, ".qory"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, ".qory", "runs")); err != nil {
		t.Fatal(err)
	}
	s, _ := memberServer(t)
	s.Reply(http.MethodPost, takePath, answer(t, "run"))
	p := openProgram(t, s, "claude-code", "")
	if text, failed := p.call("take", take341); !failed || !strings.HasPrefix(text, "Check that qory can write its files, then try again: ") {
		t.Errorf("failed is %v: %s", failed, text)
	}
	if entries, _ := os.ReadDir(outside); len(entries) != 0 {
		t.Errorf("outside are %v", entries)
	}
}

// TestASessionThatGoesOn takes the work item again in the same program: the commands belong
// to the session of the newest take.
func TestASessionThatGoesOn(t *testing.T) {
	s := startMemberSession(t, newCheckout(t))
	s.Reply(http.MethodPost, takePath, answer(t, "run", `"session": 1`, `"session": 2`))
	s.want("take", take341, taken341)
	s.Reply(http.MethodPost, runPath+"/verdict", ok(201, strings.ReplaceAll(stored3, "brief", "verdict")))
	if _, err := run(t, "run", "verdict", "passed"); err != nil {
		t.Fatal(err)
	}
	if got := s.Requests(http.MethodPost, runPath+"/verdict")[0].Query.Get("session"); got != "2" || (*s.checked)[0].Header.Get(link.QorySessionHeader) != "2" {
		t.Errorf("the verdict is of session %s", got)
	}
	if d := time.Since(time.Unix(s.Requests(http.MethodPost, runPath+"/verdict")[0].Time, 0)); d.Abs() > time.Minute {
		t.Errorf("its time is off by %v", d)
	}
}
