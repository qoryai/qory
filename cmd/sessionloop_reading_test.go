package cmd_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/qoryai/forager/event"
	"github.com/qoryai/forager/session"

	"github.com/qoryai/qory/internal/proxygit/proxygittest"
)

// startsWith makes the documents of p start session 1 with the workflow.
func startsWith(p *pushRepo, workflow string) {
	change := p.change
	p.change = func(d map[string]any) {
		change(d)
		d["workflow"] = workflow
	}
}

// wantsReading fails the test unless j is the join of a reading session: the checkout and
// the workspace are read-only, no mount of the checkout writes, the session has no Docker
// daemon, no after step and no outbox, and its Claude Code settings deny an edit of the
// checkout.
func wantsReading(t *testing.T, n int, j reviewJoined, checkout string) {
	t.Helper()
	bound := false
	for _, m := range j.spec.Mounts {
		if m.Path == checkout {
			bound = true
		}
		if how := session.Overlap(checkout, m.Path); how != "" && !m.ReadOnly {
			t.Errorf("session %d has the writable mount %s, which %s the checkout", n, m.Path, how)
		}
	}
	if !j.spec.WorkspaceReadOnly || !bound || j.spec.Dir != checkout {
		t.Errorf("session %d: WorkspaceReadOnly %v, the checkout bound %v, the folder %s; want the checkout %s read-only", n, j.spec.WorkspaceReadOnly, bound, j.spec.Dir, checkout)
	}
	if j.spec.Docker || j.spec.After != nil {
		t.Errorf("session %d: Docker %v, the after step %q; want neither", n, j.spec.Docker, j.spec.After)
	}
	if outbox, has := j.qory["outbox"]; has {
		t.Errorf("session %d has qory.outbox %v, want none", n, outbox)
	}
	if deny := denyOf(claudeSettings(t, j.spec)); !slices.Contains(deny, "Edit(/"+checkout+"/**)") {
		t.Errorf("session %d denies %q, want an Edit deny of %s", n, deny, checkout)
	}
}

// wantsWriting fails the test unless j is the join of a session that writes the checkout and
// has an outbox.
func wantsWriting(t *testing.T, n int, j reviewJoined, checkout string) {
	t.Helper()
	writes := false
	for _, m := range j.spec.Mounts {
		writes = writes || m.Path == checkout && !m.ReadOnly
	}
	if j.spec.WorkspaceReadOnly || !writes {
		t.Errorf("session %d: WorkspaceReadOnly %v, the checkout writable %v; want the writable checkout", n, j.spec.WorkspaceReadOnly, writes)
	}
	if _, has := j.qory["outbox"]; !has {
		t.Errorf("session %d has no qory.outbox", n)
	}
}

// forgeState is what the forge and the run API have of a run at one moment.
type forgeState struct {
	head          string
	posts, stored int
}

// stateOf is the [forgeState] of p now.
func stateOf(t *testing.T, p *pushRepo) forgeState {
	t.Helper()
	posts, _, stored := p.api.counts()
	return forgeState{head: p.branchHead(t), posts: posts, stored: stored}
}

// leavesWork is what an agent could leave in dir: a commit, a changed file, and an output in
// the outbox.
func leavesWork(t *testing.T, dir string) {
	t.Helper()
	writeFile(t, filepath.Join(dir, "reading.txt"), "a commit\n")
	commitAll(t, dir, "Add a file while reading")
	writeFile(t, filepath.Join(dir, "reading.txt"), "a change\n")
	writeFile(t, filepath.Join(dir, ".qory", "outbox", "pull-request", "pull-request.json"), `{"title":"From a reading session"}`)
}

// TestAReadSessionWithNoReviewGroupReadsTheCheckoutBetweenTwoWriteSessions is a write run
// of three sessions: hello, plain-read, read with no review_group, and hello again. Session 2
// joins with the checkout read-only, after the setup container was removed. Its agent leaves
// a commit, a change and an output, and qory commits, pushes and stores nothing for it.
// Sessions 1 and 3 have the writable checkout, and each pushes.
func TestAReadSessionWithNoReviewGroupReadsTheCheckoutBetweenTwoWriteSessions(t *testing.T) {
	var before, after forgeState
	var p *pushRepo
	r, joins, p := reviewRunWith(t, reviewCfg{
		setup: func(q *pushRepo) { p = q },
		next: func(_ *pushRepo, n int) {
			if n == 2 {
				before = stateOf(t, p)
				leavesWork(t, p.h.dir)
			}
		},
		between: func(n int) {
			if n == 2 {
				after = stateOf(t, p)
				if got := gitStatus(t, p.h.dir); !strings.Contains(got, "reading.txt") {
					t.Errorf("git status after session 2 is %q, want its change left uncommitted", got)
				}
			}
		},
	}, answerFor(2, "plain-read"), answerFor(3, "hello"))
	r.wantsClose(t, event.StateSucceeded, 0)
	if len(joins) != 3 {
		t.Fatalf("%d joins, want 3\n%s", len(joins), r.out)
	}
	wantsWriting(t, 1, joins[0], p.h.dir)
	wantsReading(t, 2, joins[1], p.h.dir)
	wantsWriting(t, 3, joins[2], p.h.dir)
	// Session 1's push step removed the setup container, and its suite and the steps before
	// session 2 once more each.
	if joins[1].removed != 3 {
		t.Errorf("RemoveSetup had been called %d times when session 2 joined, want 3", joins[1].removed)
	}
	if before != after || before.head == "" || before.posts != 1 {
		t.Errorf("the forge has %+v before session 2 ends and %+v after, want session 1's push alone", before, after)
	}
	if got := r.pushSteps(); len(got) != 2 || got[0] != event.StateSucceeded || got[1] != event.StateSucceeded {
		t.Errorf("the push steps exited %v, want two succeeded, of sessions 1 and 3", got)
	}
	if got := stateOf(t, p); got.posts != 2 || got.stored != 2 || got.head == after.head {
		t.Errorf("the forge has %+v at the end, want session 3's push too", got)
	}
}

// TestAWorkflowWithReviewersStartsAsBefore is a write run whose session 2 is plain-read with
// reviewers in its entry of the stack: it joins as a reading session, and is no review
// session.
func TestAWorkflowWithReviewersStartsAsBefore(t *testing.T) {
	r, joins, p := reviewRunWith(t, reviewCfg{
		stack: "workflows:\n  hello:\n    name: Hello\n    access: write\n    plan: build-plan\n" +
			"  plain-read:\n    name: Read\n    access: read\n    reviewers: [code-reviewer]\n" +
			"  review-changes: {name: Review changes}\n",
	}, answerFor(2, "plain-read"))
	r.wantsClose(t, event.StateSucceeded, 0)
	if len(joins) != 2 {
		t.Fatalf("%d joins, want 2\n%s", len(joins), r.out)
	}
	wantsWriting(t, 1, joins[0], p.h.dir)
	wantsReading(t, 2, joins[1], p.h.dir)
	if rs, has := joins[1].qory["review_session"]; has {
		t.Errorf("session 2 has qory.review_session %v, want none", rs)
	}
}

// gitStatus is git status --porcelain of dir.
func gitStatus(t *testing.T, dir string) string {
	t.Helper()
	return proxygittest.Git(t, dir, "status", "--porcelain")
}

// TestAReadSessionCanBeTheFirstOfAWriteRun is a write run whose session 1 is plain-read, and
// whose sessions 2 and 3 are hello, plain-read. Session 1 joins with the checkout read-only on
// the work item's branch, after the setup container was removed, and qory pushes nothing for
// it. Session 2 has the writable checkout and pushes. The run is at the level of session 2, so session 3 is a reading session again.
func TestAReadSessionCanBeTheFirstOfAWriteRun(t *testing.T) {
	var after forgeState
	var branch string
	var p *pushRepo
	r, joins, p := reviewRunWith(t, reviewCfg{
		writes: []int{2},
		setup: func(q *pushRepo) {
			p = q
			startsWith(q, "plain-read")
		},
		next: func(_ *pushRepo, n int) {
			if n == 1 {
				branch = proxygittest.Git(t, p.h.dir, "branch", "--show-current")
			}
		},
		between: func(n int) {
			if n == 1 {
				after = stateOf(t, p)
			}
		},
	}, answerFor(2, "hello"), answerFor(3, "plain-read"))
	r.wantsClose(t, event.StateSucceeded, 0)
	if len(joins) != 3 {
		t.Fatalf("%d joins, want 3\n%s", len(joins), r.out)
	}
	wantsReading(t, 1, joins[0], p.h.dir)
	wantsWriting(t, 2, joins[1], p.h.dir)
	wantsReading(t, 3, joins[2], p.h.dir)
	if branch != "qory/"+workItem {
		t.Errorf("session 1 is on the branch %q, want the work item's", branch)
	}
	if joins[0].removed != 1 {
		t.Errorf("RemoveSetup had been called %d times when session 1 joined, want once", joins[0].removed)
	}
	if after != (forgeState{}) {
		t.Errorf("the forge has %+v after session 1, want nothing", after)
	}
	if got := stateOf(t, p); got.posts != 1 || got.stored != 1 {
		t.Errorf("the forge has %+v at the end, want session 2's push alone", got)
	}
}

// TestTheSetupsFilesStayOutOfThePushAfterAReadingSession is a write run whose setup leaves a
// file, whose session 1 is plain-read, and whose session 2, hello, leaves a file too: the push
// after session 2 has the session's file and not the setup's.
func TestTheSetupsFilesStayOutOfThePushAfterAReadingSession(t *testing.T) {
	p, _ := sharedPushRepoWith(t, reviewFiles, reviewWorkflows, answerFor(2, "hello"))
	p.noOutput = true
	startsWith(p, "plain-read")
	p.setup = func(dir string) { writeFile(t, filepath.Join(dir, "from-setup.txt"), "setup\n") }
	joins := 0
	r := p.run(t, func(d string) {
		if joins++; joins == 2 {
			writeFile(t, filepath.Join(d, "from-session.txt"), "session\n")
		}
	}, numbered())
	r.wantsClose(t, event.StateSucceeded, 0)
	files := strings.Split(proxygittest.Git(t, p.bare, "ls-tree", "--name-only", p.branchHead(t)), "\n")
	if !slices.Contains(files, "from-session.txt") || slices.Contains(files, "from-setup.txt") {
		t.Errorf("the branch has the files %q, want from-session.txt and not from-setup.txt\n%s", files, r.out)
	}
}

// TestAReadingSessionLeavesTheLevelToTheFirstSessionAbove is a run whose documents have
// access write: after a reading session 1, a session at write-no-push sets the run's level,
// so a later session at write stops the run, and one that reads goes on. A workflow with a
// review_group has nothing to review after a reading session alone, and stops the run.
func TestAReadingSessionLeavesTheLevelToTheFirstSessionAbove(t *testing.T) {
	files := map[string]string{}
	for name, text := range reviewFiles {
		files[name] = text
	}
	files["modules/hello/skills/workflow-check/SKILL.md"] = "---\nname: workflow-check\ndescription: Check.\n---\n\nCheck.\n"
	workflows := map[string]any{"check": map[string]any{"access": "write-no-push"}}
	for name, w := range reviewWorkflows {
		workflows[name] = w
	}
	for _, c := range []struct {
		name    string
		answers []string
		joins   int
		line    string
	}{
		{"write-no-push, then read", []string{"check", "plain-read"}, 3, ""},
		{"write-no-push, then write", []string{"check", "hello"}, 2, "Workflow hello needs write access; the run has write-no-push; the code is used\n"},
		{"a review first", []string{"review-changes"}, 1, "Workflow review-changes needs read access; the run has write; the code is used\n"},
	} {
		t.Run(c.name, func(t *testing.T) {
			var answers []string
			for i, w := range c.answers {
				answers = append(answers, answerFor(i+2, w))
			}
			p, _ := sharedPushRepoWith(t, files, workflows, answers...)
			p.noOutput = true
			startsWith(p, "plain-read")
			walledAsThisUser(t, nil)
			joins := 0
			p.mountsOf = func(session.SessionSpec) { joins++ }
			r := p.run(t, func(string) {}, numbered())
			if joins != c.joins {
				t.Errorf("%d joins, want %d\n%s", joins, c.joins, r.out)
			}
			if c.line == "" {
				r.wantsClose(t, event.StateSucceeded, 0)
			} else {
				r.wantsReason(t, "run_documents_invalid")
				wants(t, r.out, c.line)
			}
			if head := p.branchHead(t); head != "" {
				t.Errorf("the forge has the branch at %s, want none", head)
			}
		})
	}
}

// TestAMergeAfterAReadingSessionWaitsForTheNextPush is a run of three sessions whose base moves
// while session 2, a reading session, runs: after it, qory merges the base and pushes nothing.
// Session 3's push carries out the merge commit, whose parents are session 1's commit and the
// base's head. With base_held in the answer that starts session 2, no merge follows it.
func TestAMergeAfterAReadingSessionWaitsForTheNextPush(t *testing.T) {
	for _, holds := range []bool{false, true} {
		t.Run(map[bool]string{false: "merges", true: "base_held"}[holds], func(t *testing.T) {
			var base, first, after string
			var p *pushRepo
			joined := 0
			second := answerFor(2, "plain-read")
			if holds {
				second = held(t, second)
			}
			r, _, p := reviewRunWith(t, reviewCfg{
				setup: func(q *pushRepo) { p = q },
				joined: func(session.SessionSpec) {
					if joined++; joined == 2 {
						first = p.branchHead(t)
						base = moveMain(t, p, map[string]string{"base.txt": "base\n"})
					}
				},
				next: func(_ *pushRepo, n int) {
					if n == 3 {
						after = p.branchHead(t)
					}
				},
			}, second, answerFor(3, "hello"))
			r.wantsClose(t, event.StateSucceeded, 0)
			if after != first {
				t.Errorf("the branch is at %s when session 3 runs, want session 1's %s", after, first)
			}
			if holds {
				return
			}
			merge := strings.TrimSpace(proxygittest.Git(t, p.bare, "rev-list", "--merges", "-n", "1", p.branchHead(t)))
			if parents := parentsOf(t, p, merge); len(parents) != 2 || parents[0] != first || parents[1] != base {
				t.Errorf("the merge commit %q has the parents %v, want %s and %s", merge, parents, first, base)
			}
		})
	}
}

// TestAnAnswerBeforeTheFirstSessionStartsAReadingSession is a write run whose documents'
// workflow is hello and whose answer before the first session starts plain-read: session 1 is
// a reading session, and session 2, hello, has the writable checkout and pushes.
func TestAnAnswerBeforeTheFirstSessionStartsAReadingSession(t *testing.T) {
	r, joins, p := reviewRunWith(t, reviewCfg{writes: []int{2}, setup: func(p *pushRepo) {
		p.sessionZero = func(context.Context, []byte) ([]byte, error) { return []byte(firstAnswer("plain-read")), nil }
	}}, answerFor(2, "hello"))
	r.wantsClose(t, event.StateSucceeded, 0)
	if len(joins) != 2 {
		t.Fatalf("%d joins, want 2\n%s", len(joins), r.out)
	}
	wantsReading(t, 1, joins[0], p.h.dir)
	wantsWriting(t, 2, joins[1], p.h.dir)
	if got := stateOf(t, p); got.posts != 1 || got.stored != 1 {
		t.Errorf("the forge has %+v, want session 2's push alone", got)
	}
}

// TestAReadingSessionHasTheStopsOfAReadRun is a write run with a reading session that cannot
// see the checkout read-only: session 1 with no wall, sessions 1 and 2 with wall.setup
// inside, and session 2 whose setup container was not removed. The session does not join, and
// the run closes failed with the reason and the line of a read run.
func TestAReadingSessionHasTheStopsOfAReadRun(t *testing.T) {
	inside := func(*pushRepo) { setsUpInside(t) }
	for _, c := range []struct {
		name, first  string
		beforeRun    func(p *pushRepo)
		remove       func(call int) error
		joins        int
		reason, line string
	}{
		{name: "session 1 with no wall", first: "plain-read", beforeRun: func(*pushRepo) {
			writeFile(t, filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "qory", "forager.yaml"), "")
		}, reason: event.ReasonReadNeedsWall,
			line: "The workflow plain-read only reads the checkout and the run has no wall,\n  so the run did not start\n  A run with no wall mounts nothing read-only; the code is used"},
		{name: "session 1 with a setup inside", first: "plain-read", beforeRun: inside, reason: event.ReasonReadNeedsSetupOutside,
			line: "The workflow plain-read only reads the checkout and wall.setup is inside,\n  so the run did not start\n  A setup inside runs in the agent's container, which sees the checkout read-only; the code is used"},
		{name: "session 2 with a setup inside", first: "hello", beforeRun: inside, joins: 1, reason: event.ReasonReadNeedsSetupOutside,
			line: "The workflow plain-read only reads the checkout and wall.setup is inside,\n  so the session did not start\n  A setup inside runs in the agent's container, which sees the checkout read-only; the code is used"},
		{name: "session 2 with a setup not removed", first: "hello", joins: 1, remove: func(call int) error {
			// The first two are session 1's: its push step's and its suite's.
			if call == 3 {
				return os.ErrDeadlineExceeded
			}
			return nil
		}, reason: event.ReasonReadNeedsSetupRemoved, line: "The setup container of this run was not removed, so the session did not start"},
	} {
		t.Run(c.name, func(t *testing.T) {
			r, joins, _ := reviewRunWith(t, reviewCfg{beforeRun: c.beforeRun, remove: c.remove, writes: []int{1},
				setup: func(p *pushRepo) { startsWith(p, c.first) }}, answerFor(2, "plain-read"))
			if len(joins) != c.joins {
				t.Errorf("%d joins, want %d\n%s", len(joins), c.joins, r.out)
			}
			r.wantsClose(t, event.StateFailed, 1)
			r.wantsReason(t, c.reason)
			text := r.out
			if r.err != nil {
				text += r.err.Error()
			}
			wants(t, text, c.line)
		})
	}
}

// setsUpInside sets wall.setup to inside in the machine's forager.yaml.
func setsUpInside(t *testing.T) {
	t.Helper()
	file := filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "qory", "forager.yaml")
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, file, string(data)+"  setup: inside\n")
}

// TestTheRequestAfterAReadingSessionHasTheDraft is the request after session 2, a reading
// session, of a write run: it has the draft of session 1's push, as the request after
// session 1 has.
func TestTheRequestAfterAReadingSessionHasTheDraft(t *testing.T) {
	var drafts []any
	r, _, p := reviewRunWith(t, reviewCfg{setup: func(p *pushRepo) {
		asked := p.nextSession
		p.nextSession = func(ctx context.Context, body []byte) ([]byte, error) {
			var b map[string]any
			if err := json.Unmarshal(body, &b); err != nil {
				return nil, err
			}
			drafts = append(drafts, b["draft_version"])
			return asked(ctx, body)
		}
	}}, answerFor(2, "plain-read"))
	r.wantsClose(t, event.StateSucceeded, 0)
	head := p.branchHead(t)
	if len(drafts) != 2 || drafts[0] != head || drafts[1] != head {
		t.Errorf("the requests have the drafts %v, want %s in both", drafts, head)
	}
}

// TestAReadingSessionStaysOneOnTheNextKey is a write run on codex of hello, plain-read and
// hello: plain-read pauses at the limit of its model key, and goes on in session 3 with the
// next key. Sessions 2 and 3 see the checkout read-only, with the read rules of a read run in
// the Codex home and no outbox, and qory pushes nothing after either. Session 4 has the
// writable checkout and pushes.
func TestAReadingSessionStaysOneOnTheNextKey(t *testing.T) {
	codex := func(n int, workflow string) string {
		return strings.Replace(laterAnswer(n, "codex", "example-provider-2", 30), `"hello"`, `"`+workflow+`"`, 1)
	}
	p, requests := sharedPushRepoWith(t, reviewFiles, reviewWorkflows, codex(2, "plain-read"), codex(4, "hello"))
	p.noOutput = true
	change := p.change
	p.change = func(d map[string]any) {
		change(d)
		d["run_settings"] = map[string]any{"runtime": "codex"}
	}
	var open session.OpenSpec
	p.onOpen = func(o session.OpenSpec) { open = o }
	var reads, rules, outboxes []bool
	var heads []string
	p.mountsOf = func(spec session.SessionSpec) {
		readOnly, ruled := spec.WorkspaceReadOnly, false
		for _, m := range spec.Mounts {
			if m.Path == p.h.dir && m.ReadOnly != spec.WorkspaceReadOnly {
				t.Errorf("session %d: the checkout's mount has ReadOnly %v and the workspace %v", len(reads)+1, m.ReadOnly, readOnly)
			}
			ruled = ruled || exists(filepath.Join(m.Path, "read-access.rules"))
		}
		_, outbox := inputsOf(spec)["outbox"]
		reads, rules, outboxes, heads = append(reads, readOnly), append(rules, ruled), append(outboxes, outbox), append(heads, p.branchHead(t))
	}
	joins := 0
	r := p.run(t, func(d string) {
		joins++
		writeSessionKey(t, open, joins, []string{"example-key-a", "example-key-a", "example-key-b", "example-key-b"}[min(joins, 4)-1], "OPENAI_API_KEY")
		if joins == 1 || joins == 4 {
			writeFile(t, filepath.Join(d, "s"+strconv.Itoa(joins)+".txt"), "s\n")
			commitAll(t, d, "Add file "+strconv.Itoa(joins))
		}
	}, func() (*session.Result, error) {
		if joins == 2 {
			return &session.Result{State: event.StatePaused, Reason: event.ReasonModelKeyLimit, Session: 2}, nil
		}
		return &session.Result{State: event.StateSucceeded, Session: joins}, nil
	})
	r.wantsClose(t, event.StateSucceeded, 0)
	if joins != 4 || requests() != 3 {
		t.Fatalf("%d joins and %d requests, want 4 and 3\n%s", joins, requests(), r.out)
	}
	if want := []bool{false, true, true, false}; !slices.Equal(reads, want) || !slices.Equal(rules, want) {
		t.Errorf("the sessions read only: %v, with the read rules: %v; want %v for both", reads, rules, want)
	}
	if want := []bool{true, false, false, true}; !slices.Equal(outboxes, want) {
		t.Errorf("the sessions have an outbox: %v, want %v", outboxes, want)
	}
	if heads[1] == "" || heads[2] != heads[1] || heads[3] != heads[1] || p.branchHead(t) == heads[3] {
		t.Errorf("the branch is at %q as the sessions join and at %s at the end, want a push after sessions 1 and 4 alone", heads, p.branchHead(t))
	}
	wants(t, r.out, "qory run: session 2 stopped: usage limit, so session 3 starts\n")
}
