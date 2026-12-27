package cmd_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/qoryai/forager/event"
	"github.com/qoryai/forager/session"

	"github.com/qoryai/qory/cmd"
	"github.com/qoryai/qory/internal/compose"
	"github.com/qoryai/qory/internal/proxygit/proxygittest"
)

// sharedPushRepo is a [pushRepo] whose documents set shared_run, with a harness document
// that defines a stack of the module hello of acme/site and its workflow hello, write, with
// the plan type build-plan, whose fake scope check passes; the
// module has the skill workflow-hello, by which Codex starts the workflow. The
// next-session request after session n gets answers[n-1], or the end once answers run out;
// requests counts the requests.
func sharedPushRepo(t *testing.T, answers ...string) (p *pushRepo, requests func() int) {
	t.Helper()
	return sharedPushRepoWith(t, nil, nil, answers...)
}

// sharedPushRepoWith is [sharedPushRepo] with the files extra in the repository, which
// replace a file of the module hello of the same path, and the workflows more in the
// harness document, besides hello.
func sharedPushRepoWith(t *testing.T, extra map[string]string, more map[string]any, answers ...string) (p *pushRepo, requests func() int) {
	t.Helper()
	files := map[string]string{
		"modules/hello/skills/workflow-hello/SKILL.md": "---\nname: workflow-hello\ndescription: Say hello.\n---\n\nSay hello.\n",
	}
	maps.Copy(files, extra)
	p = newPushRepoWith(t, "write", files)
	url := p.h.server.URL("acme/site")
	p.stackProxy = true
	p.change = func(d map[string]any) {
		d["shared_run"] = true
		workflows := map[string]any{"hello": map[string]any{"access": "write", "plan": "build-plan"}}
		maps.Copy(workflows, more)
		d["harness"] = map[string]any{"harness": map[string]any{
			"modules":   []map[string]any{{"name": "hello", "source": map[string]any{"git": url, "ref": "main", "path": "modules/hello"}}},
			"workflows": workflows,
		}}
	}
	var mu sync.Mutex
	n := 0
	p.nextSession = func(context.Context, []byte) ([]byte, error) {
		mu.Lock()
		defer mu.Unlock()
		n++
		if n <= len(answers) {
			return []byte(answers[n-1]), nil
		}
		return []byte(`{"next":"end"}`), nil
	}
	return p, func() int {
		mu.Lock()
		defer mu.Unlock()
		return n
	}
}

// numbered is the result of each join of a run: a session that succeeded, numbered by the
// gateway from 1.
func numbered() func() (*session.Result, error) {
	var mu sync.Mutex
	n := 0
	return func() (*session.Result, error) {
		mu.Lock()
		defer mu.Unlock()
		n++
		return &session.Result{State: event.StateSucceeded, Session: n}, nil
	}
}

// TestASessionThatKeepsNoWorkEndsItsContainersBeforeTheNextSessionRequest is a
// write-no-push run of two sessions, whose sessions keep no work: after each session, qory
// proves the agent's stop and removes the setup container before the next-session request.
// A removal that fails, and an agent's container that may still run, end the run failed,
// exit 1, after session 1 and before the request, with the line that starts with its fix.
func TestASessionThatKeepsNoWorkEndsItsContainersBeforeTheNextSessionRequest(t *testing.T) {
	type order struct {
		mu    sync.Mutex
		calls []string
	}
	run := func(t *testing.T, kept bool, remove func(context.Context) error) (pushed, *order, int) {
		t.Helper()
		p, requests := laterCheckoutRepo(t, "write-no-push", laterAnswer(2, "claude", "example-provider-2", 30))
		p.noOutput, p.kept, p.removeSetup = true, kept, remove
		o := &order{}
		note := func(call string) {
			o.mu.Lock()
			defer o.mu.Unlock()
			o.calls = append(o.calls, call)
		}
		p.onCall = note
		next := p.nextSession
		p.nextSession = func(ctx context.Context, body []byte) ([]byte, error) {
			note("next session")
			return next(ctx, body)
		}
		r := p.run(t, func(string) { note("join") }, numbered())
		return r, o, requests()
	}
	t.Run("removed", func(t *testing.T) {
		r, o, requests := run(t, false, nil)
		r.wantsClose(t, event.StateSucceeded, 0)
		var joins []string
		for i, c := range o.calls {
			if c == "join" {
				joins = o.calls[i:]
				break
			}
		}
		want := []string{"join", "remove setup", "next session", "join", "remove setup", "next session"}
		if requests != 2 || !slices.Equal(joins, want) {
			t.Errorf("%d requests, and the calls from session 1's join are %q, want %q\n%s", requests, joins, want, r.out)
		}
	})
	t.Run("removal fails", func(t *testing.T) {
		r, _, requests := run(t, false, func(context.Context) error { return errors.New("the engine is gone.") })
		r.wantsClose(t, event.StateFailed, 1)
		if requests != 0 {
			t.Errorf("%d next-session requests, want none", requests)
		}
		wants(t, r.out, "qory run: Session 2 could not start.\n  The removal of the setup container failed: the engine is gone.\n")
	})
	t.Run("container kept", func(t *testing.T) {
		r, _, requests := run(t, true, nil)
		r.wantsClose(t, event.StateFailed, 1)
		if requests != 0 {
			t.Errorf("%d next-session requests, want none", requests)
		}
		wants(t, r.out, "qory run: A container of the session may still run and write the working folder.\n  Because of that container, session 2 does not start; the code is used\n")
	})
}

// TestTheNextSessionStartsAfterThePushOfTheSessionBefore is a write run of two sessions on
// claude, each of which commits: session 1's commit is on the forge's branch, with its
// version stored, before session 2 joins; session 2's commit follows it, with a second
// version; and the run closes succeeded after two push steps and two next-session requests.
// The checkout's setup, the image's fetch and the stack proxy are once for the run. Each
// session writes its pull-request output: session 2's version has session 2's title and the
// commits of both sessions.
func TestTheNextSessionStartsAfterThePushOfTheSessionBefore(t *testing.T) {
	p, requests := sharedPushRepo(t, laterAnswer(2, "claude", "example-provider-2", 30))
	p.noOutput = true
	joins := 0
	var beforeSecond, first, second string
	var postsBeforeSecond int
	r := p.run(t, func(d string) {
		joins++
		if joins == 1 {
			writeFile(t, filepath.Join(d, "first.txt"), "first\n")
			commitAll(t, d, "Add a first file")
			first = gitHead(t, d)
			writeFile(t, filepath.Join(d, ".qory", "outbox", "pull-request", "pull-request.json"), `{"title":"Add a first file"}`)
			return
		}
		beforeSecond = p.branchHead(t)
		postsBeforeSecond, _, _ = p.api.counts()
		writeFile(t, filepath.Join(d, "second.txt"), "second\n")
		commitAll(t, d, "Add a second file")
		second = gitHead(t, d)
		writeFile(t, filepath.Join(d, ".qory", "outbox", "pull-request", "pull-request.json"), `{"title":"Add a second file"}`)
	}, numbered())
	r.wantsClose(t, event.StateSucceeded, 0)
	if joins != 2 || requests() != 2 {
		t.Fatalf("%d joins and %d next-session requests, want 2 and 2\n%s", joins, requests(), r.out)
	}
	if got := proxygittest.Git(t, p.bare, "log", "--format=%s", p.first+".."+beforeSecond); got != "Add a first file" {
		t.Errorf("before session 2 the branch has the commits:\n%s", got)
	}
	if postsBeforeSecond != 1 {
		t.Errorf("%d POST before session 2, want 1", postsBeforeSecond)
	}
	head := p.branchHead(t)
	if got := proxygittest.Git(t, p.bare, "log", "--format=%s", p.first+".."+head); got != "Add a second file\nAdd a first file" {
		t.Errorf("the branch's new commits are:\n%s", got)
	}
	if got := r.pushSteps(); len(got) != 2 || got[0] != event.StateSucceeded || got[1] != event.StateSucceeded {
		t.Errorf("the push steps exited %v, want two succeeded", got)
	}
	if doc := p.api.document(t, 1); doc["title"] != "Add a first file" || headOf(doc) != first {
		t.Errorf("session 1's version is %+v, want its title at %s", doc, first)
	}
	doc := p.api.document(t, 2)
	if doc["title"] != "Add a second file" || headOf(doc) != second {
		t.Errorf("session 2's version is %+v, want its title at %s", doc, second)
	}
	if got := commitsOf(doc); !slices.Equal(got, []string{first, second}) {
		t.Errorf("session 2's version has the commits %v, want %s then %s", got, first, second)
	}
	for call, want := range map[string]int{"setup": 1, "fetch image": 1, "stack proxy": 1} {
		n := 0
		for _, c := range r.calls {
			if c == call {
				n++
			}
		}
		if n != want {
			t.Errorf("the run made the call %q %d times, want %d: %q", call, n, want, r.calls)
		}
	}
}

// TestEachSessionsInputsHaveItsStartCommit is a write run of two sessions: session 1's
// inputs.json has the commit the run starts at, written after the branch switch, and
// session 2's has the commit that session 1 pushed. Each names its launch snapshot in the
// inputs folder, which has an index.json, and has the checkout's outbox.
func TestEachSessionsInputsHaveItsStartCommit(t *testing.T) {
	p, _ := sharedPushRepo(t, laterAnswer(2, "claude", "example-provider-2", 30))
	p.noOutput = true
	type start struct {
		StartCommits []struct {
			Path, Commit string
		} `json:"start_commits"`
		StartArtifacts string `json:"start_artifacts"`
		Outbox         string `json:"outbox"`
	}
	var starts []start
	var outboxes []string
	p.mountsOf = func(spec session.SessionSpec) {
		outboxes = append(outboxes, filepath.Join(spec.Dir, ".qory", "outbox"))
		for _, m := range spec.Mounts {
			data, err := os.ReadFile(filepath.Join(m.Path, "inputs.json"))
			if !m.ReadOnly || filepath.Base(m.Path) != "in" || err != nil {
				continue
			}
			var inputs struct{ Qory start }
			if err := json.Unmarshal(data, &inputs); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(filepath.Join(inputs.Qory.StartArtifacts, "index.json")); err != nil {
				t.Errorf("session %d has no launch snapshot: %v", len(starts)+1, err)
			}
			starts = append(starts, inputs.Qory)
		}
	}
	var first string
	r := p.run(t, func(d string) {
		if first == "" {
			writeFile(t, filepath.Join(d, "first.txt"), "first\n")
			commitAll(t, d, "Add a first file")
			first = gitHead(t, d)
		}
	}, numbered())
	r.wantsClose(t, event.StateSucceeded, 0)
	if len(starts) != 2 {
		t.Fatalf("%d sessions read inputs.json, want 2\n%s", len(starts), r.out)
	}
	for i, want := range []string{p.first, first} {
		got := starts[i]
		if len(got.StartCommits) != 1 || got.StartCommits[0].Commit != want || !filepath.IsAbs(got.StartCommits[0].Path) {
			t.Errorf("session %d starts at %+v, want %s", i+1, got.StartCommits, want)
		}
		if got.Outbox != outboxes[i] {
			t.Errorf("session %d has the outbox %q, want %s", i+1, got.Outbox, outboxes[i])
		}
	}
}

// TestALaunchSnapshotOfARunWhoseStageDoesNotWriteThePlanTypeHasTheApprovedVersion is a run whose
// stage writes pull-request alone, with a workflow of the plan type build-plan, and an index with
// a build plan that a gate approved, v1, and a newer one that a session pushed, v2: the agent's
// start-artifacts has v1 and not v2.
func TestALaunchSnapshotOfARunWhoseStageDoesNotWriteThePlanTypeHasTheApprovedVersion(t *testing.T) {
	p, _ := sharedPushRepo(t)
	p.noOutput = true
	file := func(id string) string {
		sum := sha256.Sum256([]byte(id))
		return fmt.Sprintf(`{"filename":"f.md","content_type":"text/markdown","size":%d,"sha256":"%s"}`, len(id), hex.EncodeToString(sum[:]))
	}
	version := func(id string, n int) string {
		return fmt.Sprintf(`{"id":"%s","number":%d,"writer":{"kind":"run","run_id":"r"},"cancelled":false,"withdrawn":false,"stage_id":null,"note":null,"at":"2026-11-22T10:00:0%dZ","files":[%s],"approvals":[]}`, id, n, n, file(id))
	}
	p.api.index = func(_ int, w http.ResponseWriter) bool {
		fmt.Fprint(w, `{"version":1,"artifacts":[{"type":"build-plan","name":"main","stage_id":null,"approved_version":"bp1","newest_version":2,"changed_after_approval":true,"versions":[`+version("bp1", 1)+`,`+version("bp2", 2)+`]}]}`)
		return true
	}
	p.api.other = func(w http.ResponseWriter, r *http.Request) bool {
		id, ok := strings.CutPrefix(r.URL.Path, "/v1/runs/r/artifacts/")
		id, _, _ = strings.Cut(id, "/")
		if r.Method != http.MethodGet || !ok || (id != "bp1" && id != "bp2") {
			return false
		}
		io.WriteString(w, id)
		return true
	}
	var v1, v2 string
	var v1Err error
	p.mountsOf = func(spec session.SessionSpec) {
		for _, m := range spec.Mounts {
			if filepath.Base(m.Path) == "in" {
				dir := filepath.Join(m.Path, "start-artifacts", "build-plan", "main")
				got, err := os.ReadFile(filepath.Join(dir, "v1", "f.md"))
				v1, v1Err = string(got), err
				if _, err := os.Stat(filepath.Join(dir, "v2")); err == nil {
					v2 = "present"
				}
			}
		}
	}
	r := p.run(t, func(string) {}, numbered())
	r.wantsClose(t, event.StateSucceeded, 0)
	if v1Err != nil || v1 != "bp1" {
		t.Errorf("the snapshot has %q for the approved build plan, %v\n%s", v1, v1Err, r.out)
	}
	if v2 != "" {
		t.Error("the snapshot has the newest build plan, which the stage does not write")
	}
}

// TestInputsHaveTheSameBranchBaseInEverySession is a write run of two sessions: each session's
// inputs.json has the same branch_base, the target's commit that the run starts from, with the
// id of its tree, although session 2 starts at the commit that session 1 pushed.
func TestInputsHaveTheSameBranchBaseInEverySession(t *testing.T) {
	p, _ := sharedPushRepo(t, laterAnswer(2, "claude", "example-provider-2", 30))
	p.noOutput = true
	type member struct {
		BranchBase *struct {
			Commit string `json:"commit"`
			Tree   string `json:"tree"`
		} `json:"branch_base"`
	}
	var bases []member
	p.mountsOf = func(spec session.SessionSpec) {
		for _, m := range spec.Mounts {
			data, err := os.ReadFile(filepath.Join(m.Path, "inputs.json"))
			if !m.ReadOnly || filepath.Base(m.Path) != "in" || err != nil {
				continue
			}
			var inputs struct{ Qory member }
			if err := json.Unmarshal(data, &inputs); err != nil {
				t.Fatal(err)
			}
			bases = append(bases, inputs.Qory)
		}
	}
	done := false
	r := p.run(t, func(d string) {
		if !done {
			done = true
			writeFile(t, filepath.Join(d, "first.txt"), "first\n")
			commitAll(t, d, "Add a first file")
		}
	}, numbered())
	r.wantsClose(t, event.StateSucceeded, 0)
	if len(bases) != 2 {
		t.Fatalf("%d sessions read inputs.json, want 2\n%s", len(bases), r.out)
	}
	if bases[0].BranchBase == nil || bases[0].BranchBase.Commit != p.first || len(bases[0].BranchBase.Tree) != 40 {
		t.Fatalf("session 1 has branch_base %+v, want the commit %s and a tree", bases[0].BranchBase, p.first)
	}
	if bases[1].BranchBase == nil || *bases[1].BranchBase != *bases[0].BranchBase {
		t.Errorf("session 2 has branch_base %+v, session 1 has %+v", bases[1].BranchBase, bases[0].BranchBase)
	}
}

// TestInputsHaveTheProcessAndWhatStartedIt is a run of two sessions whose documents have a
// process, a trigger and started_by: session 1's inputs.json has them in the qory member, with
// the shapes of the documents, and so has session 2, whose answer has a process of its own,
// which session 2's inputs.json carries.
func TestInputsHaveTheProcessAndWhatStartedIt(t *testing.T) {
	var answer map[string]any
	if err := json.Unmarshal([]byte(laterAnswer(2, "claude", "example-provider-2", 30)), &answer); err != nil {
		t.Fatal(err)
	}
	answer["process"] = map[string]any{"id": "pr_6t2m9k4v0q", "stage": "st_3x7n1p5r9z"}
	later, _ := json.Marshal(answer)
	p, _ := sharedPushRepo(t, string(later))
	p.noOutput = true
	change := p.change
	p.change = func(d map[string]any) {
		change(d)
		d["process"] = map[string]any{"id": "pr_6t2m9k4v0q", "stage": "st_8w3k0q9t2v"}
		d["trigger"] = "event"
		d["started_by"] = map[string]any{"event": "case.replied"}
	}
	var members []string
	p.mountsOf = func(spec session.SessionSpec) {
		for _, m := range spec.Mounts {
			data, err := os.ReadFile(filepath.Join(m.Path, "inputs.json"))
			if !m.ReadOnly || filepath.Base(m.Path) != "in" || err != nil {
				continue
			}
			var inputs struct {
				Qory struct {
					Process   json.RawMessage `json:"process"`
					Trigger   json.RawMessage `json:"trigger"`
					StartedBy json.RawMessage `json:"started_by"`
				}
			}
			if err := json.Unmarshal(data, &inputs); err != nil {
				t.Fatal(err)
			}
			members = append(members, string(inputs.Qory.Process)+" "+string(inputs.Qory.Trigger)+" "+string(inputs.Qory.StartedBy))
		}
	}
	r := p.run(t, func(string) {}, numbered())
	r.wantsClose(t, event.StateSucceeded, 0)
	want := []string{
		`{"id":"pr_6t2m9k4v0q","stage":"st_8w3k0q9t2v"} "event" {"event":"case.replied"}`,
		`{"id":"pr_6t2m9k4v0q","stage":"st_3x7n1p5r9z"} "event" {"event":"case.replied"}`,
	}
	if !slices.Equal(members, want) {
		t.Errorf("the qory member of the sessions has %q, want %q\n%s", members, want, r.out)
	}
}

// TestALaterSessionTurnsOnPushChecksThatSession1DidNotHave is a walled write run of two
// sessions whose home has no push check for session 1 and a check of pull-request for session
// 2. As Forager does, the run takes the check only before a join: the run sets it once,
// before session 1, session 1's push runs no check, and session 2's push runs its check and
// stores the version.
func TestALaterSessionTurnsOnPushChecksThatSession1DidNotHave(t *testing.T) {
	docker, log := checkDocker(t, 0, "")
	p, requests := sharedPushRepo(t, laterAnswer(2, "claude", "example-provider-2", 30))
	walledBy(t, docker)
	var mu sync.Mutex
	loads, joins, sets := 0, 0, 0
	t.Cleanup(cmd.SetLoadPushChecks(func(string) ([]compose.PushCheck, error) {
		mu.Lock()
		defer mu.Unlock()
		loads++
		if loads == 1 {
			return nil, nil
		}
		return []compose.PushCheck{{Type: "pull-request", Module: "hello", Command: []string{"bin/check"}}}, nil
	}))
	p.onSetCheck = func(func(context.Context, session.RunAPIRequest) (*session.RunAPIRefusal, error)) error {
		mu.Lock()
		defer mu.Unlock()
		sets++
		if joins > 0 {
			return errors.New("Set the check before the run's first join: a join passed its checks.")
		}
		return nil
	}
	var checkedBeforeSecond string
	r := p.run(t, func(d string) {
		mu.Lock()
		joins++
		n := joins
		mu.Unlock()
		if n == 2 {
			checkedBeforeSecond = checkLog(t, log)
		}
		writeFile(t, filepath.Join(d, "s"+strconv.Itoa(n)+".txt"), "s\n")
		commitAll(t, d, "Add file "+strconv.Itoa(n))
	}, numbered())
	r.wantsClose(t, event.StateSucceeded, 0)
	if joins != 2 || requests() != 2 || sets != 1 {
		t.Fatalf("%d joins, %d next-session requests and %d sets of the check, want 2, 2 and 1\n%s", joins, requests(), sets, r.out)
	}
	if checkedBeforeSecond != "" {
		t.Errorf("session 1's push ran a check:\n%s", checkedBeforeSecond)
	}
	if !strings.Contains(checkLog(t, log), "/qory-push-check/files/pull-request.json") {
		t.Errorf("session 2's push ran no check of pull-request:\n%s", checkLog(t, log))
	}
	if posts, _, stored := p.api.counts(); posts != 2 || stored != 2 {
		t.Errorf("%d POST and %d versions, want 2 and 2\n%s", posts, stored, r.out)
	}
}

// TestASharedRunWithNoRunAPISetsNoCheck is a walled read run of two sessions from a run
// code whose gateway sends no run API address, and whose home has no push check. The fake
// fails SetRunAPICheck as Forager does for a run with no run API: the run sets no check,
// both sessions join, and the run closes succeeded.
func TestASharedRunWithNoRunAPISetsNoCheck(t *testing.T) {
	var mu sync.Mutex
	sets := 0
	r := runLoop(t, loopSetup{
		answers: []string{laterAnswer(2, "claude", "example-provider-2", 30)},
		nowhere: func(n *cmd.Nowhere) {
			n.RunAPIErr = func() error {
				return errors.New("Open the run through a gateway linked to Qory Apiary to reach the run API: this run was opened without Qory Apiary, so it has no QORY_RUN_API.")
			}
			n.SetRunAPICheck = func(func(context.Context, session.RunAPIRequest) (*session.RunAPIRefusal, error)) error {
				mu.Lock()
				defer mu.Unlock()
				sets++
				return errors.New("Open the run at a gateway linked to Qory Apiary to check its run API: the run has no run API.")
			}
		},
	})
	if r.err != nil || len(r.joins) != 2 || sets != 0 {
		t.Fatalf("%d joins and %d sets of the check, %v (exit %d), want 2 joins and no set\n%s", len(r.joins), sets, r.err, cmd.ExitCode(r.err), r.out)
	}
	if len(r.closes) != 1 || r.closes[0].State != event.StateSucceeded {
		t.Errorf("the run closed %+v, want once, succeeded\n%s", r.closes, r.out)
	}
}

// TestAFailedPushStartsNoNextSession is a write run whose POST of session 1's version fails
// with run_ended: the run closes failed, sends no next-session request, and session 2 does
// not join.
func TestAFailedPushStartsNoNextSession(t *testing.T) {
	p, requests := sharedPushRepo(t, laterAnswer(2, "claude", "example-provider-2", 30))
	p.api.post = func(_ int, w http.ResponseWriter) (bool, bool) {
		failing(w, http.StatusConflict, "run_ended", "")
		return true, false
	}
	joins := 0
	r := p.run(t, func(d string) {
		joins++
		writeFile(t, filepath.Join(d, "first.txt"), "first\n")
		commitAll(t, d, "Add a first file")
	}, numbered())
	r.wantsClose(t, event.StateFailed, 1)
	if joins != 1 || requests() != 0 {
		t.Errorf("%d joins and %d next-session requests, want 1 and 0", joins, requests())
	}
}

// TestAFailedSessionsOutputIsNotStoredByTheNextSession is a write run of two sessions whose
// session 1 writes its pull-request output and fails, and whose session 2 commits, succeeds
// and writes no output: session 2 starts with an empty outbox, and no version is stored.
func TestAFailedSessionsOutputIsNotStoredByTheNextSession(t *testing.T) {
	p, requests := sharedPushRepo(t, laterAnswer(2, "claude", "example-provider-2", 30))
	p.noOutput = true
	joins := 0
	left := true
	r := p.run(t, func(d string) {
		joins++
		outbox := filepath.Join(d, ".qory", "outbox")
		if joins == 1 {
			writeFile(t, filepath.Join(outbox, "pull-request", "pull-request.json"), `{"title":"Left by a failed session"}`)
			return
		}
		_, err := os.Lstat(outbox)
		left = err == nil
		writeFile(t, filepath.Join(d, "second.txt"), "second\n")
		commitAll(t, d, "Add a second file")
	}, func() func() (*session.Result, error) {
		n := 0
		return func() (*session.Result, error) {
			n++
			if n == 1 {
				return &session.Result{State: event.StateFailed, Session: 1}, nil
			}
			return &session.Result{State: event.StateSucceeded, Session: n}, nil
		}
	}())
	r.wantsClose(t, event.StateSucceeded, 0)
	if joins != 2 || requests() != 2 {
		t.Fatalf("%d joins and %d next-session requests, want 2 and 2\n%s", joins, requests(), r.out)
	}
	if left {
		t.Error("session 2 starts with the outbox of session 1")
	}
	if posts, _, stored := p.api.counts(); posts != 0 || stored != 0 {
		t.Errorf("%d POST and %d versions, want none", posts, stored)
	}
}

// TestAFailureBeforeSession2KeepsThePushOfSession1 is a write run whose answer starts session
// 2 on a runtime qory does not run: the run closes failed, exit 1, before session 2 joins,
// and the branch keeps session 1's commit with its version stored.
func TestAFailureBeforeSession2KeepsThePushOfSession1(t *testing.T) {
	p, requests := sharedPushRepo(t, laterAnswer(2, "example-runtime", "example-provider-2", 30))
	joins := 0
	r := p.run(t, func(d string) {
		joins++
		writeFile(t, filepath.Join(d, "first.txt"), "first\n")
		commitAll(t, d, "Add a first file")
	}, numbered())
	r.wantsClose(t, event.StateFailed, 1)
	if joins != 1 || requests() != 1 {
		t.Errorf("%d joins and %d next-session requests, want 1 and 1", joins, requests())
	}
	head := p.branchHead(t)
	if got := proxygittest.Git(t, p.bare, "log", "--format=%s", p.first+".."+head); got != "Add a first file" {
		t.Errorf("the branch's new commits are:\n%s", got)
	}
	if posts, _, stored := p.api.counts(); posts != 1 || stored != 1 {
		t.Errorf("%d POST and %d versions, want 1 and 1", posts, stored)
	}
	if !strings.Contains(r.out, "example-runtime") {
		t.Errorf("the output does not show the runtime:\n%s", r.out)
	}
}

// suiteServed adds to the run API of p the build plan suitePlan beside the versions of the
// branch, and POST verdict, which returns 201, or leaves the request with no response when
// hang returns true for the verdict's number, from 1. order is each verdict that arrived,
// "verdict", and each next-session request, "next", in the order they arrived.
func suiteServed(t *testing.T, p *pushRepo, hang func(n int) bool) (order func() []string) {
	t.Helper()
	plan := suitePlan
	var mu sync.Mutex
	var got []string
	note := func(s string) {
		mu.Lock()
		defer mu.Unlock()
		got = append(got, s)
	}
	sum := sha256.Sum256([]byte(plan))
	artifact := map[string]any{"type": "build-plan", "name": "main", "approved_version": "bp1", "newest_version": 1, "versions": []any{map[string]any{
		"id": "bp1", "number": 1, "writer": map[string]any{"kind": "run", "run_id": "earlier"},
		"files": []any{map[string]any{"filename": "build-plan.md", "size": len(plan), "sha256": hex.EncodeToString(sum[:])}},
	}}}
	p.api.index = func(_ int, w http.ResponseWriter) bool {
		rec := httptest.NewRecorder()
		p.api.writeIndex(rec)
		var index map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &index); err != nil {
			t.Error(err)
			return false
		}
		index["artifacts"] = append(index["artifacts"].([]any), artifact)
		json.NewEncoder(w).Encode(index)
		return true
	}
	verdicts := 0
	p.api.other = func(w http.ResponseWriter, r *http.Request) bool {
		switch {
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/files/build-plan.md"):
			io.WriteString(w, plan)
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/verdict"):
			note("verdict")
			body, _ := io.ReadAll(r.Body)
			p.api.verdicts = append(p.api.verdicts, string(body))
			verdicts++
			if hang != nil && hang(verdicts) {
				conn, _, err := w.(http.Hijacker).Hijack()
				if err != nil {
					t.Error(err)
					return true
				}
				t.Cleanup(func() { conn.Close() })
				return true
			}
			if p.api.refuse != nil {
				if code := p.api.refuse(string(body)); code != "" {
					failing(w, http.StatusConflict, code, "")
					return true
				}
			}
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusCreated)
			io.WriteString(w, `{"version":1,"artifact":{"type":"verdict","name":"main","version":{"id":"v1","number":1}}}`)
		default:
			return false
		}
		return true
	}
	next := p.nextSession
	p.nextSession = func(ctx context.Context, body []byte) ([]byte, error) {
		note("next")
		return next(ctx, body)
	}
	return func() []string {
		mu.Lock()
		defer mu.Unlock()
		return slices.Clone(got)
	}
}

// suiteResults is the result of each join of a run, numbered by the gateway from 1, whose
// session that has an after step runs it with a red suite, as Forager's after step does.
// spec is the spec of the session that joins, which [pushRepo.mountsOf] sets.
func suiteResults(t *testing.T, spec *session.SessionSpec) func() (*session.Result, error) {
	return suiteResultsIn(t, spec, nil)
}

// suiteResultsIn is suiteResults for a run whose events file is in the folder runDir
// returns, which the loop reads the output of each after step from: each after step gets
// a step number that no other has, and its output is appended to the events.
func suiteResultsIn(t *testing.T, spec *session.SessionSpec, runDir func() string) func() (*session.Result, error) {
	return suiteResultsEnding(t, spec, runDir, suiteEnd{exit: 1})
}

// suiteResultsEnding is suiteResultsIn for a suite that ends as end.
func suiteResultsEnding(t *testing.T, spec *session.SessionSpec, runDir func() string, end suiteEnd) func() (*session.Result, error) {
	n := numbered()
	step := 1
	return func() (*session.Result, error) {
		res, err := n()
		if len(spec.After) > 0 {
			step++
			var out []byte
			res.After, out = runAfterStep(t, *spec, end, step)
			if runDir != nil {
				appendAfterEvents(t, runDir(), step, out)
			}
		}
		return res, err
	}
}

// fullSuiteAnswer is laterAnswer with full_suite true in type_settings.
func fullSuiteAnswer(n int, minutes int) string {
	return strings.Replace(laterAnswer(n, "claude", "example-provider-2", minutes), `"full_suite":false`, `"full_suite":true`, 1)
}

// TestASessionsSuiteIsPostedBeforeTheNextSessionRequest is a write run whose answer starts
// session 2 with full_suite: session 1 runs no suite, session 2 runs the full suite in its
// after step, and qory posts the suite's verdict before the next-session request after
// session 2. The run closes succeeded.
func TestASessionsSuiteIsPostedBeforeTheNextSessionRequest(t *testing.T) {
	p, requests := sharedPushRepo(t, fullSuiteAnswer(2, 30))
	order := suiteServed(t, p, nil)
	var spec session.SessionSpec
	var afters []bool
	p.mountsOf = func(s session.SessionSpec) {
		spec = s
		afters = append(afters, len(s.After) > 0)
	}
	joins := 0
	r := p.run(t, func(d string) {
		joins++
		writeFile(t, filepath.Join(d, "file-"+strconv.Itoa(joins)+".txt"), "text\n")
		commitAll(t, d, "Add file "+strconv.Itoa(joins))
	}, suiteResults(t, &spec))
	r.wantsClose(t, event.StateSucceeded, 0)
	if joins != 2 || requests() != 2 {
		t.Fatalf("%d joins and %d next-session requests, want 2 and 2\n%s", joins, requests(), r.out)
	}
	if !slices.Equal(afters, []bool{false, true}) {
		t.Errorf("the sessions have an after step: %v, want only session 2", afters)
	}
	if got, want := order(), []string{"next", "verdict", "next"}; !slices.Equal(got, want) {
		t.Errorf("the requests arrived in the order %q, want %q", got, want)
	}
}

// TestEachSessionEndsAtItsTimeLimit is a write run whose documents set 30 minutes and whose
// answer starts session 2 with 60, where a minute lasts 100ms: session 1 joins with 3s and
// session 2 with 6s. The verdict of session 2's suite, or the version of its push, then
// gets no response, and the step that waits for it ends at session 2's limit, 6s after
// session 2's start, and not at once, as it would at session 1's limit.
func TestEachSessionEndsAtItsTimeLimit(t *testing.T) {
	defer cmd.SetSessionMinute(100 * time.Millisecond)()
	defer cmd.SetPushTimes(200*time.Millisecond, 400*time.Millisecond)()
	for name, hangPush := range map[string]bool{"suite": false, "push": true} {
		t.Run(name, func(t *testing.T) {
			p, _ := sharedPushRepo(t, fullSuiteAnswer(2, 60))
			p.change = func(change func(map[string]any)) func(map[string]any) {
				return func(d map[string]any) {
					change(d)
					d["time_limit_minutes"] = 30
				}
			}(p.change)
			suiteServed(t, p, func(int) bool { return !hangPush })
			if hangPush {
				hangingPost(t, p, nil)
				p.api.post = func(post func(int, http.ResponseWriter) (bool, bool)) func(int, http.ResponseWriter) (bool, bool) {
					return func(n int, w http.ResponseWriter) (bool, bool) {
						if n == 1 {
							return false, true
						}
						return post(n, w)
					}
				}(p.api.post)
			}
			var spec session.SessionSpec
			var limits []time.Duration
			var second time.Time
			p.mountsOf = func(s session.SessionSpec) {
				spec = s
				limits = append(limits, s.Timeout)
				second = time.Now()
			}
			joins := 0
			r := p.run(t, func(d string) {
				joins++
				writeFile(t, filepath.Join(d, "file-"+strconv.Itoa(joins)+".txt"), "text\n")
				commitAll(t, d, "Add file "+strconv.Itoa(joins))
			}, suiteResults(t, &spec))
			took := time.Since(second)
			if joins != 2 || len(limits) != 2 {
				t.Fatalf("%d joins, want 2\n%s", joins, r.out)
			}
			if limits[0] <= 2500*time.Millisecond || limits[0] > 3*time.Second || limits[1] <= 5500*time.Millisecond || limits[1] > 6*time.Second {
				t.Errorf("the sessions join with %v, want 3s and 6s", limits)
			}
			if took < 5*time.Second {
				t.Errorf("the run ended %v after session 2's start, want at its limit of 6s\n%s", took, r.out)
			}
			if len(r.closes) != 1 || r.closes[0].State == event.StateSucceeded {
				t.Errorf("the run closed with %+v, want an end at the limit", r.closes)
			}
		})
	}
}

// TestACodexInstallThatFailsInAWriteRunKeepsThePushOfSession1 is a write run of claude whose
// answer starts session 2 on codex, whose install fails: the run's host proxy returns 403 to
// the request to npm. Session 1's commit stays on the branch with its version stored, the run
// closes failed with runtime_install_failed, exit 1, and session 2 does not join.
func TestACodexInstallThatFailsInAWriteRunKeepsThePushOfSession1(t *testing.T) {
	defer cmd.SetNpmRegistry("http://127.0.0.1:9")()
	p, requests := sharedPushRepo(t, laterAnswer(2, "codex", "example-provider-2", 30))
	joins := 0
	r := p.run(t, func(d string) {
		joins++
		writeFile(t, filepath.Join(d, "first.txt"), "first\n")
		commitAll(t, d, "Add a first file")
		// Session 1 installs nothing, so that only the install of codex reaches npm.
		t.Cleanup(cmd.SetInstallRuntimes(true))
	}, numbered())
	r.wantsClose(t, event.StateFailed, 1)
	r.wantsReason(t, "runtime_install_failed")
	if joins != 1 || requests() != 1 {
		t.Errorf("%d joins and %d next-session requests, want 1 and 1", joins, requests())
	}
	head := p.branchHead(t)
	if got := proxygittest.Git(t, p.bare, "log", "--format=%s", p.first+".."+head); got != "Add a first file" {
		t.Errorf("the branch's new commits are:\n%s", got)
	}
	if posts, _, stored := p.api.counts(); posts != 1 || stored != 1 {
		t.Errorf("%d POST and %d versions, want 1 and 1", posts, stored)
	}
	wants(t, r.out, "qory run: session 2 starts the workflow hello on codex\n", "qory run: composed 2 entries from 1 module for codex\n",
		"qory run: the dist-tags of @openai/codex returned 403; the code is used\n")
	lacks(t, r.out, "installed codex")
}

// TestACodexSessionThatPausesInARunWithoutSharedRunPushesBothSessions is a walled write run
// on codex whose documents set shared_run to false: session 1 commits a file and pauses at
// the limit of example-key-a, its push step pushes the commit, and session 2 joins on
// example-key-b with no next-session request, commits a second file and succeeds. Both push
// steps succeed, the branch has both commits, and the run closes succeeded, exit 0.
func TestACodexSessionThatPausesInARunWithoutSharedRunPushesBothSessions(t *testing.T) {
	p, requests := sharedPushRepo(t)
	change := p.change
	p.change = func(d map[string]any) {
		change(d)
		d["shared_run"] = false
		d["run_settings"] = map[string]any{"runtime": "codex"}
	}
	var open session.OpenSpec
	p.onOpen = func(o session.OpenSpec) { open = o }
	joins := 0
	r := p.run(t, func(d string) {
		joins++
		writeSessionKey(t, open, joins, []string{"example-key-a", "example-key-b"}[min(joins, 2)-1], "OPENAI_API_KEY")
		name := []string{"first", "second"}[min(joins, 2)-1]
		writeFile(t, filepath.Join(d, name+".txt"), name+"\n")
		commitAll(t, d, "Add a "+name+" file")
	}, func() (*session.Result, error) {
		if joins == 1 {
			return &session.Result{State: event.StatePaused, Reason: event.ReasonModelKeyLimit, Session: 1}, nil
		}
		return &session.Result{State: event.StateSucceeded, Session: joins}, nil
	})
	r.wantsClose(t, event.StateSucceeded, 0)
	if joins != 2 || requests() != 0 {
		t.Fatalf("%d joins and %d next-session requests, want 2 and none\n%s", joins, requests(), r.out)
	}
	head := p.branchHead(t)
	if got := proxygittest.Git(t, p.bare, "log", "--format=%s", p.first+".."+head); got != "Add a second file\nAdd a first file" {
		t.Errorf("the branch's new commits are:\n%s", got)
	}
	if got := r.pushSteps(); len(got) != 2 || got[0] != event.StateSucceeded || got[1] != event.StateSucceeded {
		t.Errorf("the push steps exited %v, want two succeeded", got)
	}
	wants(t, r.out, "qory run: session 1 stopped: usage limit, so session 2 starts\n")
}
