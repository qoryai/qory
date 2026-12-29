package cmd_test

import (
	"context"
	"encoding/json"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/qoryai/forager/event"
	"github.com/qoryai/forager/session"

	"github.com/qoryai/qory/cmd"
	"github.com/qoryai/qory/internal/proxygit/proxygittest"
)

// zeroBody is the one request before the first session of p's run.
func zeroBody(t *testing.T, p *pushRepo) map[string]any {
	t.Helper()
	var b map[string]any
	if len(p.zeroBodies) != 1 || json.Unmarshal(p.zeroBodies[0], &b) != nil {
		t.Fatalf("the requests before the first session are %q, want one", p.zeroBodies)
	}
	return b
}

// wantsFacts fails the test unless the request b has the draft version, the base state and the
// base version, "" for a member that is left out.
func wantsFacts(t *testing.T, what string, b map[string]any, draft, base, version string) {
	t.Helper()
	for member, want := range map[string]string{"draft_version": draft, "base": base, "base_version": version} {
		if got, ok := b[member]; ok != (want != "") || ok && got != want {
			t.Errorf("the request %s has %s %v, want %q", what, member, got, want)
		}
	}
}

// TestTheMergeBeforeTheFirstSessionWaitsForAPush is a write run whose base moved before it: qory
// merges the base, and pushes the merge commit neither then nor after a session that made no
// commit and ran no tests. The requests have no base then. The merge goes out with a session's
// commit, or alone once the full suite ran on it to its end, and the next request has it.
func TestTheMergeBeforeTheFirstSessionWaitsForAPush(t *testing.T) {
	for _, c := range []struct {
		name                  string
		commits, tests, moves bool
		// cut is whether the suite reaches its time limit.
		cut bool
	}{
		{name: "nothing"},
		{name: "the base moves again", moves: true},
		{name: "a commit", commits: true},
		{name: "tests", tests: true},
		{name: "tests cut at their time limit", tests: true, cut: true},
	} {
		t.Run(c.name, func(t *testing.T) {
			p, bodies := mergeRepo(t)
			change := p.change
			p.change = func(d map[string]any) {
				change(d)
				d["type_settings"] = map[string]any{"full_suite": c.tests}
			}
			suiteServed(t, p, nil)
			suiteAfter(t, func() string { return p.h.runDir }, suiteEnd{}, nil)
			if c.cut {
				t.Cleanup(cmd.SetRunAfter(func(_ context.Context, spec session.AfterSpec) (*session.AfterResult, error) {
					_, out := runAfterStep(t, spec, suiteEnd{}, 100)
					appendAfterEvents(t, p.h.runDir, 100, out)
					return &session.AfterResult{Step: 100, State: event.StateCancelled, Reason: event.ReasonTimeout, ExitCode: 143}, nil
				}))
			}
			base := moveMain(t, p, map[string]string{"base.txt": "base\n"})
			var merged, atForge string
			r := p.run(t, func(d string) {
				merged, atForge = gitHead(t, d), p.branchHead(t)
				if c.commits {
					writeFile(t, filepath.Join(d, "first.txt"), "first\n")
					commitAll(t, d, "Add a first file")
				}
				if c.moves {
					moveMain(t, p, map[string]string{"later.txt": "later\n"})
				}
			}, numbered())
			r.wantsClose(t, event.StateSucceeded, 0)
			if parents := strings.Fields(proxygittest.Git(t, p.h.dir, "show", "--no-patch", "--format=%P", merged)); !slices.Equal(parents, []string{p.first, base}) || atForge != "" {
				t.Errorf("session 1 starts at %s with the parents %v and the forge has %q, want the merge of %s, not pushed", merged, parents, atForge, base)
			}
			wantsFacts(t, "before the first session", zeroBody(t, p), "", "", "")
			head := p.branchHead(t)
			if !c.commits && (!c.tests || c.cut) {
				if head != "" {
					t.Errorf("the forge has the branch at %s, want none\n%s", head, r.out)
				}
				wantsFacts(t, "after session 1", bodies()[0], p.first, "", "")
				return
			}
			draft := merged
			if c.commits {
				draft = head
			}
			if head != draft || strings.TrimSpace(proxygittest.Git(t, p.bare, "merge-base", merged, head)) != merged {
				t.Errorf("the forge has the branch at %q, want the merge %s in it\n%s", head, merged, r.out)
			}
			wantsFacts(t, "after session 1", bodies()[0], draft, "merged", base)
		})
	}
}

// noPushRepo is a [mergeRepo] whose workflow hello has the access write-no-push, and whose base
// moved. order is what happened: tests, session 0, verdict and session <n>, which stands for the
// request after that session. exit is the exit status of the tests.
func noPushRepo(t *testing.T, end suiteEnd) (p *pushRepo, base string, bodies func() []map[string]any, order *[]string) {
	t.Helper()
	p, bodies = mergeRepo(t)
	change := p.change
	p.change = func(d map[string]any) {
		change(d)
		d["harness"].(map[string]any)["harness"].(map[string]any)["workflows"] = map[string]any{"hello": map[string]any{"access": "write-no-push"}}
		d["type_settings"] = map[string]any{"full_suite": false}
	}
	order = &[]string{}
	suiteServed(t, p, nil)
	other := p.api.other
	p.api.other = func(w http.ResponseWriter, r *http.Request) bool {
		if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/verdict") {
			*order = append(*order, "verdict")
		}
		return other(w, r)
	}
	p.api.canReturn = "true"
	p.sessionZero = func(context.Context, []byte) ([]byte, error) {
		*order = append(*order, "session 0")
		return []byte(firstAnswer("hello")), nil
	}
	asked := p.nextSession
	p.nextSession = func(ctx context.Context, body []byte) ([]byte, error) {
		*order = append(*order, "session 1")
		return asked(ctx, body)
	}
	suiteAfter(t, func() string { return p.h.runDir }, end, func(session.AfterSpec) {
		*order = append(*order, "tests")
		if head := p.branchHead(t); head != "" {
			t.Errorf("the forge has the branch at %s as the tests start, want none", head)
		}
	})
	return p, moveMain(t, p, map[string]string{"base.txt": "base\n"}), bodies, order
}

// TestTheMergeOfARunThatPushesNothingIsTestedFirst is a run at write-no-push with full_suite
// false whose base moved before it: qory runs the test command on its merge commit. Green, the
// commit is pushed before the request, which has the merge, and session 1 starts on it. Red,
// nothing is pushed and no session starts: the work item goes back with the point of the
// suite, and no request has a base.
func TestTheMergeOfARunThatPushesNothingIsTestedFirst(t *testing.T) {
	t.Run("green", func(t *testing.T) {
		p, base, bodies, order := noPushRepo(t, suiteEnd{})
		var started string
		r := p.run(t, func(d string) { started = gitHead(t, d) }, numbered())
		r.wantsClose(t, event.StateSucceeded, 0)
		head := p.branchHead(t)
		if parents := parentsOf(t, p, head); !slices.Equal(parents, []string{p.first, base}) || started != head {
			t.Errorf("the forge has %s with the parents %v and session 1 starts at %s, want the merge of %s for both\n%s", head, parents, started, base, r.out)
		}
		if want := []string{"tests", "session 0", "session 1"}; !slices.Equal(*order, want) {
			t.Errorf("the order is %q, want %q", *order, want)
		}
		wantsFacts(t, "before the first session", zeroBody(t, p), "", "merged", base)
		wantsFacts(t, "after session 1", bodies()[0], head, "", "")
	})
	t.Run("red", func(t *testing.T) {
		p, _, bodies, order := noPushRepo(t, suiteEnd{exit: 1})
		joins := 0
		r := p.run(t, func(string) { joins++ }, numbered())
		r.wantsClose(t, event.StateSucceeded, 0)
		if head := p.branchHead(t); joins != 0 || head != "" {
			t.Errorf("%d joins and the branch at %q, want none\n%s", joins, head, r.out)
		}
		if want := []string{"tests", "session 0", "verdict", "session 1"}; !slices.Equal(*order, want) {
			t.Fatalf("the order is %q, want %q\n%s", *order, want, r.out)
		}
		if want := `{"verdict":"changes-requested","points":[{"text":"The full suite failed: its command exited with status 1.","action":"run_again"}]}`; p.api.verdicts[0] != want {
			t.Errorf("the verdict is %s, want %s", p.api.verdicts[0], want)
		}
		wantsFacts(t, "before the first session", zeroBody(t, p), "", "", "")
		b := bodies()[0]
		wantsFacts(t, "after the verdict", b, p.first, "", "")
		if b["session"] != 1.0 || b["state"] != "succeeded" {
			t.Errorf("the request after the verdict is %v, want session 1 succeeded", b)
		}
		wants(t, r.out, "The tests failed after main was merged in, so no agent starts.")
	})
	t.Run("red and the run ends", func(t *testing.T) {
		p, _, _, order := noPushRepo(t, suiteEnd{exit: 1})
		p.sessionZero = func(context.Context, []byte) ([]byte, error) { return []byte(`{"next":"end"}`), nil }
		r := p.run(t, nil, numbered())
		r.wantsClose(t, event.StateSucceeded, 0)
		if want := []string{"tests"}; !slices.Equal(*order, want) || p.branchHead(t) != "" {
			t.Errorf("the order is %q and the branch at %q, want %q and none", *order, p.branchHead(t), want)
		}
	})
	t.Run("tests that do not run", func(t *testing.T) {
		p, _, _, order := noPushRepo(t, suiteEnd{})
		t.Cleanup(cmd.SetRunAfter(func(context.Context, session.AfterSpec) (*session.AfterResult, error) {
			return &session.AfterResult{Step: 100, State: event.StateFailed, ExitCode: 125}, nil
		}))
		joins := 0
		r := p.run(t, func(string) { joins++ }, numbered())
		r.wantsReason(t, "harness_invalid")
		if joins != 0 || len(*order) != 0 || p.branchHead(t) != "" {
			t.Errorf("%d joins, the order %q and the branch at %q, want none\n%s", joins, *order, p.branchHead(t), r.out)
		}
	})
	t.Run("no test command", func(t *testing.T) {
		p, _, _, order := noPushRepo(t, suiteEnd{})
		base := moveMain(t, p, map[string]string{"qory.yaml": "# no commands\n"})
		p.first = base
		base = moveMain(t, p, map[string]string{"later.txt": "later\n"})
		r := p.run(t, nil, numbered())
		r.wantsClose(t, event.StateSucceeded, 0)
		if want := []string{"session 0", "session 1"}; !slices.Equal(*order, want) {
			t.Errorf("the order is %q, want %q\n%s", *order, want, r.out)
		}
		if parents := parentsOf(t, p, p.branchHead(t)); !slices.Equal(parents, []string{p.first, base}) {
			t.Errorf("the branch's head has the parents %v, want the merge of %s\n%s", parents, base, r.out)
		}
	})
}

// twoChangeRequests has the documents of p list the change requests #34, on the branch pr-34 in the
// working folder, and #35, on pr-35 in a folder.
func twoChangeRequests(p *pushRepo) {
	change := p.change
	p.change = func(d map[string]any) {
		change(d)
		listing(map[string]any{"ref": "#34", "write_path": "pr-34", "why": "source"},
			map[string]any{"ref": "#35", "write_path": "pr-35", "why": "named"})(d)
		d["shared_run"] = true
	}
}

// TestTheMergeOfEachFolderIsTestedFirst is a run at write-no-push with two folders whose base
// moved, the second with a test command that fails: qory runs both, pushes neither merge and starts
// no session. With a command that passes, it pushes both.
func TestTheMergeOfEachFolderIsTestedFirst(t *testing.T) {
	withSetsid(t)
	for name, c := range map[string]struct {
		command string
		pushes  bool
	}{"red": {"exit 9", false}, "green": {"true", true}} {
		t.Run(name, func(t *testing.T) {
			p, _, _, order := noPushRepo(t, suiteEnd{})
			own := strings.TrimPrefix(proxygittest.Git(t, p.bare, "show", "main:qory.yaml"), suiteCommands)
			first := personBranch(t, p, "main~1", "pr-34", "a.txt", "a\n")
			second := personBranch(t, p, "main~1", "pr-35", "qory.yaml", "commands:\n  test: "+c.command+"\n"+own+"\n")
			twoChangeRequests(p)
			joins := 0
			r := p.run(t, func(string) { joins++ }, numbered())
			r.wantsClose(t, event.StateSucceeded, 0)
			if (forgeHead(t, p, "pr-34") != first) != c.pushes || (forgeHead(t, p, "pr-35") != second) != c.pushes || (joins != 0) != c.pushes {
				t.Errorf("pr-34 moved from %s to %s, pr-35 from %s to %s, %d joins\n%s", first, forgeHead(t, p, "pr-34"), second, forgeHead(t, p, "pr-35"), joins, r.out)
			}
			if !c.pushes && !slices.Contains(*order, "verdict") {
				t.Errorf("the order is %q, want a verdict", *order)
			}
		})
	}
}

// TestAConflictBeforeTheFirstSessionPushesNoFolder is a run at write-no-push with two folders whose
// base moved, one with a conflict: qory runs no test and pushes neither branch, and the request has
// the conflict of that folder and no base of the other.
func TestAConflictBeforeTheFirstSessionPushesNoFolder(t *testing.T) {
	for name, dot := range map[string]bool{"in the working folder": true, "in the other folder": false} {
		t.Run(name, func(t *testing.T) {
			p, base, _, order := noPushRepo(t, suiteEnd{})
			p.sessionZero = func(context.Context, []byte) ([]byte, error) { return []byte(`{"next":"end"}`), nil }
			file := map[bool]string{true: "base.txt", false: "other.txt"}
			first := personBranch(t, p, "main~1", "pr-34", file[dot], "mine\n")
			second := personBranch(t, p, "main~1", "pr-35", file[!dot], "mine\n")
			twoChangeRequests(p)
			r := p.run(t, nil, numbered())
			r.wantsClose(t, event.StateSucceeded, 0)
			if forgeHead(t, p, "pr-34") != first || forgeHead(t, p, "pr-35") != second || len(*order) != 0 {
				t.Errorf("pr-34 is at %s, pr-35 at %s and the order is %q, want %s, %s and none\n%s", forgeHead(t, p, "pr-34"), forgeHead(t, p, "pr-35"), *order, first, second, r.out)
			}
			zero := zeroBody(t, p)
			other, _ := zero["change_requests"].([]any)
			if len(other) != 1 {
				t.Fatalf("the request is %v, want one other folder", zero)
			}
			conflicted, held := zero, other[0].(map[string]any)
			if !dot {
				conflicted, held = held, conflicted
			}
			wantsFacts(t, "of the folder with the conflict", conflicted, "", "conflicted", base)
			wantsFacts(t, "of the other folder", held, "", "", "")
		})
	}
}

// TestAFoldersTestCommandIsThatOfTheMerge is a write run whose base changes the test command after
// the change request of its second folder was cut: the suite of that folder runs the new command.
func TestAFoldersTestCommandIsThatOfTheMerge(t *testing.T) {
	p, _, _ := testedRepo(t, suiteEnd{})
	own := strings.TrimPrefix(proxygittest.Git(t, p.bare, "show", "main:qory.yaml"), suiteCommands)
	personBranch(t, p, "main", "pr-34", "a.txt", "a\n")
	personBranch(t, p, "main", "pr-35", "b.txt", "b\n")
	moveMain(t, p, map[string]string{"qory.yaml": "commands:\n  test: the-new-command\n" + own + "\n"})
	twoChangeRequests(p)
	folder := filepath.FromSlash(".qory/change-requests/" + cmd.ChangeRequestName("R_1001", "#35"))
	command := ""
	t.Cleanup(cmd.SetRunAfter(func(_ context.Context, spec session.AfterSpec) (*session.AfterResult, error) {
		command = strings.Join(spec.Command, " ")
		return &session.AfterResult{Step: 100, State: event.StateFailed, ExitCode: 125}, nil
	}))
	r := p.run(t, func(d string) { writeFile(t, filepath.Join(d, folder, "second.txt"), "second\n") }, numbered())
	if !strings.Contains(command, "the-new-command") {
		t.Errorf("the suites run %q, want the new command in the second folder\n%s", command, r.out)
	}
}

// TestAPersonsNewCommitsAreTestedBeforeThePush is a write run on a change request that a person
// pushes to during the session: qory merges those commits and the base, and the suite runs on the
// commit that qory pushes, also when neither the session nor a merge before it made a commit.
func TestAPersonsNewCommitsAreTestedBeforeThePush(t *testing.T) {
	for name, c := range map[string]struct{ commits, held bool }{
		"with a commit":               {commits: true, held: true},
		"with a held merge alone":     {held: true},
		"with no commit and no merge": {},
	} {
		t.Run(name, func(t *testing.T) {
			p, _, _ := testedRepo(t, suiteEnd{})
			personBranch(t, p, "main", "pr-34", "a.txt", "a\n")
			files := []string{"person.txt", "later.txt"}
			if c.held {
				moveMain(t, p, map[string]string{"base.txt": "base\n"})
				files = append(files, "base.txt")
			}
			change := p.change
			p.change = func(d map[string]any) {
				change(d)
				listing(map[string]any{"ref": "#34", "write_path": "pr-34", "why": "source"})(d)
				d["shared_run"] = true
			}
			var tested []string
			suiteAfter(t, func() string { return p.h.runDir }, suiteEnd{}, func(s session.AfterSpec) { tested = append(tested, gitHead(t, s.Dir)) })
			r := p.run(t, func(d string) {
				if c.commits {
					writeFile(t, filepath.Join(d, "first.txt"), "first\n")
				}
				personBranch(t, p, "pr-34", "pr-34", "person.txt", "person\n")
				moveMain(t, p, map[string]string{"later.txt": "later\n"})
			}, numbered())
			r.wantsClose(t, event.StateSucceeded, 0)
			head := forgeHead(t, p, "pr-34")
			if !slices.Equal(tested, []string{head}) {
				t.Errorf("the suite ran on %q, want %s, which the forge has\n%s", tested, head, r.out)
			}
			for _, file := range files {
				proxygittest.Git(t, p.bare, "show", head+":"+file)
			}
			wants(t, r.out+r.log()+stepLog(r, event.StepCommit, "")+stepLog(r, event.StepMerge, ""), "qory run: merged the new commits on pr-34.\n")
		})
	}
}

// TestAPushedMergeIsReportedAfterAConflict is a run whose merge before session 1 goes out with
// session 1's commit, while the base moved into a conflict: the request after session 1 has the
// conflict, and the one after session 2, which resolved it, has merged with the base that the
// branch has then. The next has current.
func TestAPushedMergeIsReportedAfterAConflict(t *testing.T) {
	p, bodies, _ := testedRepo(t, suiteEnd{}, fullSuiteAnswer(2, 30), fullSuiteAnswer(3, 30))
	moveMain(t, p, map[string]string{"base.txt": "base\n"})
	var later string
	n := 0
	r := p.run(t, func(d string) {
		switch n++; n {
		case 1:
			writeFile(t, filepath.Join(d, "README.md"), "the session\n")
			commitAll(t, d, "Change the readme")
			later = moveMain(t, p, map[string]string{"README.md": "the base\n"})
		case 2:
			writeFile(t, filepath.Join(d, "README.md"), "both\n")
		case 3:
			writeFile(t, filepath.Join(d, "more.txt"), "more\n")
		}
	}, numbered())
	r.wantsClose(t, event.StateSucceeded, 0)
	for i, want := range []string{"conflicted", "merged", "current"} {
		if b := bodies()[i]; b["base"] != want || b["base_version"] != later {
			t.Errorf("the request after session %d has base %v at %v, want %s at %s\n%s", i+1, b["base"], b["base_version"], want, later, r.out)
		}
	}
}

// TestAMergePushedByAPausedSessionIsReported is a run on codex whose session 1 commits and pauses at
// the limit of its model key: its push carries out the merge before session 1, and session 2 starts
// on the next key with no request between. The request after session 2 has that merge, also when
// the base moved again and the newer merge waits for a push.
func TestAMergePushedByAPausedSessionIsReported(t *testing.T) {
	for name, moves := range map[string]bool{"the base stays": false, "a newer merge waits": true} {
		t.Run(name, func(t *testing.T) {
			p, bodies := mergeRepo(t)
			change := p.change
			p.change = func(d map[string]any) {
				change(d)
				d["run_settings"] = map[string]any{"runtime": "codex"}
			}
			var open session.OpenSpec
			p.onOpen = func(o session.OpenSpec) { open = o }
			base := moveMain(t, p, map[string]string{"base.txt": "base\n"})
			joins := 0
			r := p.run(t, func(d string) {
				joins++
				writeSessionKey(t, open, joins, []string{"example-key-a", "example-key-b"}[min(joins, 2)-1], "OPENAI_API_KEY")
				if joins == 1 {
					writeFile(t, filepath.Join(d, "first.txt"), "first\n")
					commitAll(t, d, "Add a first file")
				} else if moves {
					moveMain(t, p, map[string]string{"later.txt": "later\n"})
				}
			}, func() (*session.Result, error) {
				if joins == 1 {
					return &session.Result{State: event.StatePaused, Reason: event.ReasonModelKeyLimit, Session: 1}, nil
				}
				return &session.Result{State: event.StateSucceeded, Session: joins}, nil
			})
			r.wantsClose(t, event.StateSucceeded, 0)
			if joins != 2 || len(bodies()) != 1 {
				t.Fatalf("%d joins and %d requests, want 2 and 1\n%s", joins, len(bodies()), r.out)
			}
			wantsFacts(t, "after session 2", bodies()[0], p.branchHead(t), "merged", base)
		})
	}
}
