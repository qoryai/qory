package cmd_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/qoryai/forager/event"
	"github.com/qoryai/forager/session"
)

// atMost is answer, a next-session answer, with session_access at level, which
// must_understand lists as Qory Apiary sends it.
func atMost(t *testing.T, level, answer string) string {
	t.Helper()
	var a map[string]any
	if err := json.Unmarshal([]byte(answer), &a); err != nil {
		t.Fatal(err)
	}
	a["session_access"], a["must_understand"] = level, []string{"/session_access"}
	b, err := json.Marshal(a)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// writesWithDocker gives the workflows hello and review-changes of the documents of p access
// write, and hello a Docker daemon.
func writesWithDocker(p *pushRepo) {
	change := p.change
	p.change = func(d map[string]any) {
		change(d)
		workflows := d["harness"].(map[string]any)["harness"].(map[string]any)["workflows"].(map[string]any)
		workflows["hello"] = map[string]any{"access": "write", "plan": "build-plan", "docker": true}
		workflows["review-changes"] = map[string]any{"access": "write", "review_group": "reviewers"}
	}
}

// TestAnAnswersSessionAccessLowersOneSession is a write run of three sessions of hello, write
// with a Docker daemon in the harness. The answer that starts session 2 has session_access
// read: session 2 is a reading session, with no Docker daemon, and qory pushes nothing for it.
// The answer that starts session 3 has none, so session 3 writes and pushes, as session 1.
func TestAnAnswersSessionAccessLowersOneSession(t *testing.T) {
	var before, after forgeState
	var p *pushRepo
	r, joins, p := reviewRunWith(t, reviewCfg{
		setup: func(q *pushRepo) {
			p = q
			writesWithDocker(q)
		},
		next: func(_ *pushRepo, n int) {
			if n == 2 {
				before = stateOf(t, p)
				leavesWork(t, p.h.dir)
			}
		},
		between: func(n int) {
			if n == 2 {
				after = stateOf(t, p)
			}
		},
	}, atMost(t, "read", answerFor(2, "hello")), answerFor(3, "hello"))
	r.wantsClose(t, event.StateSucceeded, 0)
	if len(joins) != 3 {
		t.Fatalf("%d joins, want 3\n%s", len(joins), r.out)
	}
	wantsWriting(t, 1, joins[0], p.h.dir)
	wantsReading(t, 2, joins[1], p.h.dir)
	wantsWriting(t, 3, joins[2], p.h.dir)
	if !joins[0].spec.Docker || !joins[2].spec.Docker {
		t.Errorf("Docker in sessions 1 and 3: %v and %v, want both", joins[0].spec.Docker, joins[2].spec.Docker)
	}
	if before != after || before.posts != 1 {
		t.Errorf("the forge has %+v before session 2 ends and %+v after, want session 1's push alone", before, after)
	}
	if got := stateOf(t, p); got.posts != 2 || got.stored != 2 || got.head == after.head {
		t.Errorf("the forge has %+v at the end, want session 3's push too", got)
	}
}

// TestTheDocumentsSessionAccessLowersSession1 is a write run whose documents set
// session_access read for hello, write in the harness:
//   - with the same member in the answer before the first session, session 1 is a reading
//     session, and session 2, whose answer has none, writes and pushes;
//   - with no member in that answer, session 1 writes.
func TestTheDocumentsSessionAccessLowersSession1(t *testing.T) {
	lowersFirst := func(p *pushRepo) {
		writesWithDocker(p)
		change := p.change
		p.change = func(d map[string]any) {
			change(d)
			d["session_access"], d["must_understand"] = "read", []string{"/session_access"}
		}
	}
	t.Run("session 1 reads", func(t *testing.T) {
		r, joins, p := reviewRunWith(t, reviewCfg{writes: []int{2}, noSuite: true, setup: func(p *pushRepo) {
			lowersFirst(p)
			p.sessionZero = func(context.Context, []byte) ([]byte, error) {
				return []byte(atMost(t, "read", firstAnswer("hello"))), nil
			}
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
	})
	t.Run("the answer clears it", func(t *testing.T) {
		r, joins, p := reviewRunWith(t, reviewCfg{writes: []int{1}, noSuite: true, setup: func(p *pushRepo) {
			lowersFirst(p)
			p.sessionZero = func(context.Context, []byte) ([]byte, error) { return []byte(firstAnswer("hello")), nil }
		}})
		r.wantsClose(t, event.StateSucceeded, 0)
		if len(joins) != 1 {
			t.Fatalf("%d joins, want 1\n%s", len(joins), r.out)
		}
		wantsWriting(t, 1, joins[0], p.h.dir)
		if got := stateOf(t, p); got.posts != 1 || got.stored != 1 {
			t.Errorf("the forge has %+v, want session 1's push", got)
		}
	})
}

// TestSessionAccessOnlyLowers is a write run whose answer starts session 2 with
// session_access:
//   - write-no-push on plain-read, read in the harness: it stays a reading session;
//   - read on review-changes, write with a review_group in the harness: a review join;
//   - write-no-push on hello: the run stops, since session 2 has neither the run's level nor
//     read.
func TestSessionAccessOnlyLowers(t *testing.T) {
	second := func(t *testing.T, level, workflow string) (pushed, []reviewJoined, *pushRepo) {
		t.Helper()
		return reviewRunWith(t, reviewCfg{writes: []int{1}, setup: writesWithDocker}, atMost(t, level, answerFor(2, workflow)))
	}
	t.Run("above the session", func(t *testing.T) {
		r, joins, p := second(t, "write-no-push", "plain-read")
		r.wantsClose(t, event.StateSucceeded, 0)
		if len(joins) != 2 {
			t.Fatalf("%d joins, want 2\n%s", len(joins), r.out)
		}
		wantsReading(t, 2, joins[1], p.h.dir)
	})
	t.Run("a review", func(t *testing.T) {
		r, joins, _ := second(t, "read", "review-changes")
		r.wantsClose(t, event.StateSucceeded, 0)
		if reviewSessionOf(t, joins, 1); !joins[1].spec.WorkspaceReadOnly {
			t.Error("the review join has a writable workspace")
		}
	})
	t.Run("write-no-push beside write", func(t *testing.T) {
		r, joins, _ := second(t, "write-no-push", "hello")
		if len(joins) != 1 {
			t.Errorf("%d joins, want 1\n%s", len(joins), r.out)
		}
		r.wantsReason(t, "run_documents_invalid")
		wants(t, r.out, "Workflow hello needs write-no-push access; the run has write; the code is used\n")
	})
}

// TestALoweredSessionStaysReadOnTheNextKey is a write run on codex whose answer starts
// session 2, hello, with session_access read: session 2 pauses at the limit of its model key,
// and session 3, which goes on with the next key, reads too.
func TestALoweredSessionStaysReadOnTheNextKey(t *testing.T) {
	p, _ := sharedPushRepo(t, atMost(t, "read", laterAnswer(2, "codex", "example-provider-2", 30)))
	p.noOutput = true
	change := p.change
	p.change = func(d map[string]any) {
		change(d)
		d["run_settings"] = map[string]any{"runtime": "codex"}
	}
	var open session.OpenSpec
	p.onOpen = func(o session.OpenSpec) { open = o }
	var reads []bool
	p.mountsOf = func(spec session.SessionSpec) { reads = append(reads, spec.WorkspaceReadOnly) }
	r := p.run(t, func(string) {
		n := len(reads)
		writeSessionKey(t, open, n, []string{"example-key-a", "example-key-a", "example-key-b"}[min(n, 3)-1], "OPENAI_API_KEY")
	}, func() (*session.Result, error) {
		if len(reads) == 2 {
			return &session.Result{State: event.StatePaused, Reason: event.ReasonModelKeyLimit, Session: 2}, nil
		}
		return &session.Result{State: event.StateSucceeded, Session: len(reads)}, nil
	})
	r.wantsClose(t, event.StateSucceeded, 0)
	if len(reads) != 3 || reads[0] || !reads[1] || !reads[2] {
		t.Errorf("the sessions read only: %v, want sessions 2 and 3\n%s", reads, r.out)
	}
}
