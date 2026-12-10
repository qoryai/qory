package cmd_test

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/qoryai/forager/event"
	"github.com/qoryai/forager/session"
	"github.com/qoryai/integrations/contracts"

	"github.com/qoryai/qory/cmd"
	"github.com/qoryai/qory/internal/proxygit/proxygittest"
)

// personBranch pushes a person's commit, with file at content, to branch of the forge's
// acme/site, on top of from, and returns it.
func personBranch(t *testing.T, p *pushRepo, from, branch, file, content string) string {
	t.Helper()
	work := tempDir(t)
	proxygittest.Git(t, work, "clone", "--quiet", p.bare, ".")
	proxygittest.Git(t, work, "checkout", "--quiet", "-B", branch, "origin/"+from)
	writeFile(t, filepath.Join(work, file), content)
	proxygittest.Git(t, work, "add", "-A")
	proxygittest.Git(t, work, "-c", "user.name=Person", "-c", "user.email=person@example.com", "commit", "--quiet", "-m", "A person's commit")
	proxygittest.Git(t, work, "push", "--quiet", "origin", "HEAD:refs/heads/"+branch)
	return proxygittest.Git(t, work, "rev-parse", "HEAD")
}

// forgeHead is the head of branch of the forge's acme/site, "" when it is not there.
func forgeHead(t *testing.T, p *pushRepo, branch string) string {
	t.Helper()
	return strings.TrimSpace(proxygittest.Git(t, p.bare, "for-each-ref", "--format=%(objectname)", "refs/heads/"+branch))
}

// listing sets the change requests of the documents to items, each of collection R_1001.
func listing(items ...map[string]any) func(map[string]any) {
	return func(d map[string]any) {
		list := make([]any, len(items))
		for i, it := range items {
			it["collection"] = "R_1001"
			list[i] = it
		}
		d["change_requests"] = list
		d["must_understand"] = []any{"/change_requests"}
		d["shared_run"] = false
	}
}

// TestARunPushesItsWorkToThePersonsChangeRequest is a run of a work item from the change
// request #34, on branch pr-34: the run works on the person's commit and pushes to pr-34,
// and the forge gets no qory/ branch.
func TestARunPushesItsWorkToThePersonsChangeRequest(t *testing.T) {
	p := newPushRepo(t, "write")
	start := personBranch(t, p, "main", "pr-34", "person.txt", "the person's work\n")
	p.change = listing(map[string]any{"ref": "#34", "write_path": "pr-34", "why": "source"})
	r := p.run(t, func(dir string) {
		if _, err := os.Stat(filepath.Join(dir, "person.txt")); err != nil {
			t.Errorf("the session does not start at the person's commit: %v", err)
		}
		writeFile(t, filepath.Join(dir, "page.md"), "the run's work\n")
	}, nil)
	r.wantsClose(t, event.StateSucceeded, 0)
	head := forgeHead(t, p, "pr-34")
	if head == start || proxygittest.Git(t, p.bare, "rev-parse", head+"^") != start {
		t.Errorf("pr-34 is at %s, want the run's commit on %s\n%s", head, start, r.out)
	}
	if got := forgeHead(t, p, "qory/"+workItem); got != "" {
		t.Errorf("the forge has qory/%s at %s", workItem, got)
	}
	wants(t, r.out, "qory run: on branch pr-34 at "+start[:12])
	// No output gets the person's branch: qory opens no change request for it.
	wants(t, r.out, "qory run: stored no pull-request output: the run pushed to a change request's branch.\n")
}

// TestARunWorksOnTwoChangeRequestsOfOneRepository is the change request #34 in the working
// folder and #35 in its folder: the agents read both in qory.change_requests, a session that
// changes both pushes each to its branch.
func TestARunWorksOnTwoChangeRequestsOfOneRepository(t *testing.T) {
	p := newPushRepo(t, "write")
	personBranch(t, p, "main", "pr-34", "a.txt", "a\n")
	second := personBranch(t, p, "main", "pr-35", "b.txt", "b\n")
	p.change = listing(map[string]any{"ref": "#34", "write_path": "pr-34", "why": "source"},
		map[string]any{"ref": "#35", "write_path": "pr-35", "why": "named"})
	type entry struct {
		Name, Folder, Ref, Why string
		WritePath              string `json:"write_path"`
	}
	var entries []entry
	p.mountsOf = func(spec session.SessionSpec) {
		for _, m := range spec.Mounts {
			data, err := os.ReadFile(filepath.Join(m.Path, "inputs.json"))
			if err != nil || filepath.Base(m.Path) != "in" {
				continue
			}
			var inputs struct {
				Qory struct {
					ChangeRequests []entry `json:"change_requests"`
				}
			}
			if err := json.Unmarshal(data, &inputs); err != nil {
				t.Fatal(err)
			}
			entries = inputs.Qory.ChangeRequests
		}
	}
	var folder string
	r := p.run(t, func(dir string) {
		if len(entries) != 2 {
			t.Fatalf("qory.change_requests is %+v", entries)
		}
		folder = filepath.Join(dir, filepath.FromSlash(entries[1].Folder))
		writeFile(t, filepath.Join(dir, "page.md"), "one\n")
		writeFile(t, filepath.Join(folder, "page.md"), "two\n")
	}, nil)
	r.wantsClose(t, event.StateSucceeded, 0)
	if entries[0].Folder != "." || entries[0].WritePath != "pr-34" || entries[1].Ref != "#35" || entries[1].Why != "named" ||
		!strings.HasPrefix(entries[1].Folder, ".qory/change-requests/") || entries[1].Name != filepath.Base(entries[1].Folder) {
		t.Errorf("qory.change_requests is %+v", entries)
	}
	head := forgeHead(t, p, "pr-35")
	if head == second || proxygittest.Git(t, p.bare, "show", head+":page.md") != "two" {
		t.Errorf("pr-35 is at %s\n%s", head, r.out)
	}
	if proxygittest.Git(t, p.bare, "show", forgeHead(t, p, "pr-34")+":page.md") != "one" {
		t.Errorf("pr-34 lacks the working folder's change\n%s", r.out)
	}
}

// TestTheScopeRuleAppliesToTheFolderOfEachChangeRequest is a workflow with no plan whose
// session changes a file in the folder of a listed change request: the push stops with
// push_scope_refused, as for the working folder, and the forge's pr-35 does not move.
func TestTheScopeRuleAppliesToTheFolderOfEachChangeRequest(t *testing.T) {
	docker, _ := scopeDocker(t, "exit 0", "")
	p := scopedRepo(t, docker)
	t.Cleanup(cmd.SetPlan("hello", ""))
	second := personBranch(t, p, "main", "pr-35", "b.txt", "b\n")
	p.change = listing(map[string]any{"ref": "#35", "write_path": "pr-35", "why": "named"})
	r := p.run(t, func(dir string) {
		matches, _ := filepath.Glob(filepath.Join(dir, ".qory", "change-requests", "*"))
		if len(matches) != 1 {
			t.Fatalf("the change request folders are %v", matches)
		}
		writeFile(t, filepath.Join(matches[0], "src", "app.go"), "package app\n")
	}, nil)
	if len(r.closes) != 1 || r.closes[0].Reason != string(contracts.EndCodePushScopeRefused) {
		t.Errorf("the run closed with %+v\n%s", r.closes, r.out)
	}
	wants(t, r.out, " changes src/app.go.\n")
	if got := forgeHead(t, p, "pr-35"); got != second {
		t.Errorf("pr-35 moved to %s", got)
	}
}

// TestAFoldersScopeCheckReadsTheFoldersBranchBase is a plan's scope check of the folder of a
// change request whose base_ref is release: its inputs.json has the folder's branch base,
// where pr-35 meets release, as qory.branch_base, not the working folder's.
func TestAFoldersScopeCheckReadsTheFoldersBranchBase(t *testing.T) {
	docker, log := scopeDocker(t, "exit 0", "")
	p := scopedRepo(t, docker)
	release := personBranch(t, p, "main", "release", "release.txt", "release\n")
	personBranch(t, p, "release", "pr-35", "b.txt", "b\n")
	p.change = listing(map[string]any{"ref": "#35", "write_path": "pr-35", "base_ref": "release", "why": "named"})
	r := p.run(t, func(dir string) {
		matches, _ := filepath.Glob(filepath.Join(dir, ".qory", "change-requests", "*"))
		if len(matches) != 1 {
			t.Fatalf("the change request folders are %v", matches)
		}
		writeFile(t, filepath.Join(matches[0], "src", "app.go"), "package app\n")
	}, nil)
	r.wantsClose(t, event.StateSucceeded, 0)
	data, err := os.ReadFile(filepath.Join(filepath.Dir(log), "inputs.json"))
	if err != nil {
		t.Fatalf("%v\n%s", err, r.out)
	}
	var inputs struct {
		Qory struct {
			BranchBase struct{ Commit string } `json:"branch_base"`
		}
	}
	if err := json.Unmarshal(data, &inputs); err != nil {
		t.Fatal(err)
	}
	if got := inputs.Qory.BranchBase.Commit; got != release {
		t.Errorf("the check's qory.branch_base is at %q, want %s, the head of release; the working folder's is %s", got, release, p.first)
	}
}

// TestAChangeRequestQoryCannotWriteToClosesTheRun is a change request with no write_path, as
// a fork's pull request has, and one outside the run's repositories: the run opens, closes
// failed with run_documents_invalid before its session, and says which change request to
// take out.
func TestAChangeRequestQoryCannotWriteToClosesTheRun(t *testing.T) {
	for name, c := range map[string]struct {
		item       map[string]any
		collection string
	}{
		"no write_path": {map[string]any{"ref": "#34", "why": "source"}, "R_1001"},
		"outside":       {map[string]any{"ref": "#34", "write_path": "pr-34", "why": "named"}, "R_9999"},
	} {
		t.Run(name, func(t *testing.T) {
			p := newPushRepo(t, "write")
			p.change = func(d map[string]any) {
				listing(c.item)(d)
				d["change_requests"].([]any)[0].(map[string]any)["collection"] = c.collection
			}
			ran := false
			r := p.run(t, func(string) { ran = true }, nil)
			if ran || len(r.closes) != 1 || r.closes[0].State != event.StateFailed || r.closes[0].Reason != string(contracts.EndCodeRunDocumentsInvalid) {
				t.Errorf("the session ran: %v; the run closed with %+v\n%s", ran, r.closes, r.out)
			}
			wants(t, r.out, "Take change request #34 out of the run: Qory can't write to it.")
		})
	}
}

// TestAFailedStoreNeverSaysToDeleteAChangeRequestsBranch is a run on qory/<work item id> with
// a change request in its folder, both pushed, whose store of the version fails: the fix
// names qory/<work item id> and the repository once, never the person's branch.
func TestAFailedStoreNeverSaysToDeleteAChangeRequestsBranch(t *testing.T) {
	p := newPushRepo(t, "write")
	personBranch(t, p, "main", "pr-35", "b.txt", "b\n")
	p.change = listing(map[string]any{"ref": "#35", "write_path": "pr-35", "why": "named"})
	p.api.post = func(_ int, w http.ResponseWriter) (bool, bool) {
		failing(w, http.StatusBadRequest, "invalid_request", "")
		return true, false
	}
	r := p.run(t, func(dir string) {
		matches, _ := filepath.Glob(filepath.Join(dir, ".qory", "change-requests", "*"))
		if len(matches) != 1 {
			t.Fatalf("the change request folders are %v", matches)
		}
		writeFile(t, filepath.Join(dir, "page.md"), "one\n")
		writeFile(t, filepath.Join(matches[0], "page.md"), "two\n")
	}, nil)
	r.wantsClose(t, event.StateFailed, 1)
	wants(t, r.out, "qory run: pushed pr-35 to acme/site at ", "qory run: "+notStoredFix+deleteBranch+"; qory pushed qory/"+workItem+", and the version of the artifact pull-request was not stored: ")
	lacks(t, r.out, "acme/site and acme/site", "delete branch pr-35")
}

// TestAFailedStoreAfterAPushOfAChangeRequestAloneHasNoBranchToDelete is a run on
// qory/<work item id> whose session changes the folder of a change request alone: qory
// pushes pr-35 and no qory/<work item id>, and the store of an output that needs no commit
// of the target fails or is cut. Each line is the one of a run that pushed no branch: no fix
// says to delete a branch.
func TestAFailedStoreAfterAPushOfAChangeRequestAloneHasNoBranchToDelete(t *testing.T) {
	for name, c := range map[string]struct {
		post  func(n int, w http.ResponseWriter) (bool, bool)
		index func(n int, w http.ResponseWriter) bool
		// signal has a POST with no response, and a signal to qory run during it.
		signal bool
		want   string
	}{
		"a refusal": {
			post: func(_ int, w http.ResponseWriter) (bool, bool) {
				failing(w, http.StatusBadRequest, "invalid_request", "")
				return true, false
			},
			want: "qory run: take the work item in again: output pull-request was not stored; the code is used\n  ",
		},
		"unknown_type": {
			post: func(_ int, w http.ResponseWriter) (bool, bool) {
				failing(w, http.StatusUnprocessableEntity, "unknown_type", "")
				return true, false
			},
			want: "qory run: Define pull-request in the workspace's Artifact types, then run the round again.\n",
		},
		"an unknown store": {
			post: func(_ int, w http.ResponseWriter) (bool, bool) {
				failing(w, http.StatusServiceUnavailable, "unavailable", "")
				return true, false
			},
			index: func(n int, w http.ResponseWriter) bool {
				if n <= 2 {
					return false
				}
				failing(w, http.StatusServiceUnavailable, "unavailable", "")
				return true
			},
			want: "qory run: check output pull-request in Qory Apiary: it may or may not be stored.\n  With no version of this run, take the work item in again. The store had no response: ",
		},
		"a signal": {
			signal: true,
			want:   "take the work item in again in Qory Apiary: qory run got SIGTERM, and the step reached its limit of 400ms during the push step, and the run's commits may not have reached the branch; the code is used",
		},
	} {
		t.Run(name, func(t *testing.T) {
			// An output with no member that qory fills from the target's push is stored also
			// when the run pushed no commit to the target.
			process, _, _ := strings.Cut(pullRequestProcess, "        commits:")
			p := newPushRepoWith(t, "write", map[string]string{"modules/hello/process.yaml": process})
			second := personBranch(t, p, "main", "pr-35", "b.txt", "b\n")
			p.change = listing(map[string]any{"ref": "#35", "write_path": "pr-35", "why": "named"})
			p.api.post, p.api.index = c.post, c.index
			if c.signal {
				defer cmd.SetPushTimes(200*time.Millisecond, 400*time.Millisecond)()
				hangingPost(t, p, func() { term(t) })
			}
			r := p.run(t, func(dir string) {
				matches, _ := filepath.Glob(filepath.Join(dir, ".qory", "change-requests", "*"))
				if len(matches) != 1 {
					t.Fatalf("the change request folders are %v", matches)
				}
				writeFile(t, filepath.Join(matches[0], "page.md"), "two\n")
			}, nil)
			if len(r.closes) != 1 || r.closes[0].State == event.StateSucceeded {
				t.Errorf("the run closed with %+v, want a run that did not succeed\n%s", r.closes, r.out)
			}
			if got := forgeHead(t, p, "pr-35"); got == second || forgeHead(t, p, "qory/"+workItem) != "" {
				t.Errorf("pr-35 is at %s, and qory/%s at %q, want a push of pr-35 alone\n%s", got, workItem, forgeHead(t, p, "qory/"+workItem), r.out)
			}
			wants(t, r.out, "qory run: pushed pr-35 to acme/site at ", c.want)
			lacks(t, r.out, "delete branch", "delete the pushed branch", "Before the round")
		})
	}
}

// TestAChangeRequestsFolderLeftAsALinkIsNotPushed is a session that moves the folder of a
// change request out of the working folder and leaves a link to it: the push step runs no
// git through the link, pushes nothing, and the forge's pr-35 does not move.
func TestAChangeRequestsFolderLeftAsALinkIsNotPushed(t *testing.T) {
	p := newPushRepo(t, "write")
	second := personBranch(t, p, "main", "pr-35", "b.txt", "b\n")
	p.change = listing(map[string]any{"ref": "#35", "write_path": "pr-35", "why": "named"})
	outside := tempDir(t)
	r := p.run(t, func(dir string) {
		matches, _ := filepath.Glob(filepath.Join(dir, ".qory", "change-requests", "*"))
		if len(matches) != 1 {
			t.Fatalf("the change request folders are %v", matches)
		}
		writeFile(t, filepath.Join(matches[0], "page.md"), "two\n")
		moved := filepath.Join(outside, "moved")
		if err := os.Rename(matches[0], moved); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(moved, matches[0]); err != nil {
			t.Fatal(err)
		}
	}, nil)
	r.wantsClose(t, event.StateFailed, 1)
	wants(t, r.out, "after the agent exited, the check of repository acme/site failed, so qory committed and pushed nothing: it has the link .qory/change-requests/", ", and git would read and write through that link")
	if got := forgeHead(t, p, "pr-35"); got != second {
		t.Errorf("pr-35 moved to %s\n%s", got, r.out)
	}
}

// TestAKeptContainerStopsThePushOfAChangeRequest is a run with a change request, whose
// documents do not set shared_run, and whose container of the session may still run: qory
// runs no git in the folders, so the session's files are in no commit, and pr-35 does not
// move.
func TestAKeptContainerStopsThePushOfAChangeRequest(t *testing.T) {
	p := newPushRepo(t, "write")
	second := personBranch(t, p, "main", "pr-35", "b.txt", "b\n")
	p.change = listing(map[string]any{"ref": "#35", "write_path": "pr-35", "why": "named"})
	p.kept = true
	var folder string
	r := p.run(t, func(dir string) {
		matches, _ := filepath.Glob(filepath.Join(dir, ".qory", "change-requests", "*"))
		if len(matches) != 1 {
			t.Fatalf("the change request folders are %v", matches)
		}
		folder = matches[0]
		writeFile(t, filepath.Join(folder, "page.md"), "two\n")
	}, nil)
	r.wantsClose(t, event.StateFailed, 1)
	wants(t, r.out, "qory run: Take the work item in again in Qory Apiary.\n  A container of the session may still run and write the working folder, so qory pushed nothing; the code is used\n")
	if got := proxygittest.Git(t, folder, "rev-parse", "HEAD"); got != second {
		t.Errorf("the folder has the commit %s, want no commit on %s\n%s", got, second, r.out)
	}
	if got := forgeHead(t, p, "pr-35"); got != second {
		t.Errorf("pr-35 moved to %s\n%s", got, r.out)
	}
}

// TestAPersonsBranchBehindAChangeOfQoryIsMergedBeforeItsSession is a person's branch that was
// cut before main changed .qory. A branch with no change of .qory is checked out, main is
// merged into it, qory pushes that merge commit alone, and the session starts with the target
// version's .qory. A branch that changed .qory stops the run before the checkout, with the fix
// first. A branch whose base, release, lacks main's change stops after the merge, before
// qory pushes it. A run whose documents set base_held merges no base first, so the branch
// stops at the checkout, before the request before the first session.
func TestAPersonsBranchBehindAChangeOfQoryIsMergedBeforeItsSession(t *testing.T) {
	for _, name := range []string{"behind", "changed", "another base", "base held"} {
		t.Run(name, func(t *testing.T) {
			p, _ := mergeRepo(t)
			person := personBranch(t, p, "main", "pr-34", "a.txt", "a\n")
			item := map[string]any{"ref": "#34", "write_path": "pr-34", "why": "source"}
			switch name {
			case "changed":
				person = personBranch(t, p, "pr-34", "pr-34", ".qory/person.md", "a person's\n")
			case "another base":
				personBranch(t, p, "main", "release", "release.txt", "release\n")
				item["base_ref"] = "release"
			}
			target := moveMain(t, p, map[string]string{".qory/notes.md": "new\n"})
			shared := p.change
			p.change = func(d map[string]any) {
				shared(d)
				listing(item)(d)
				d["shared_run"], d["target_version"] = true, target
				if name == "base held" {
					d["base_held"] = true
				}
			}
			started := false
			r := p.run(t, func(dir string) {
				started = true
				for _, file := range []string{"a.txt", ".qory/notes.md"} {
					if _, err := os.Stat(filepath.Join(dir, filepath.FromSlash(file))); err != nil {
						t.Errorf("the session starts without %s: %v", file, err)
					}
				}
			}, numbered())
			head := forgeHead(t, p, "pr-34")
			if name != "behind" {
				if started || head != person {
					t.Errorf("the session started: %v; pr-34 is at %s, want %s\n%s", started, head, person, r.out)
				}
				want := "qory run: Undo the changes to .qory on branch pr-34, then take the work item in again; the code is used\n  The branch changed .qory after commit " + p.first[:12] + ". qory keeps the files of the run in .qory."
				if name == "another base" {
					want = "qory run: Make .qory on branch pr-34 the same as at commit " + target[:12] + ", then take the work item in again; the code is used\n  After the merge of release, the branch has another .qory. qory keeps the files of the run in .qory."
				}
				if name == "base held" {
					want = "qory run: Commit " + person[:12] + " of pr-34 has a .qory folder that differs from the one at target version " + target[:12] + ", so the run did not start; the code is used\n  qory keeps the files of the run in .qory."
					lacks(t, r.out, "on branch pr-34")
					if len(p.zeroBodies) != 0 {
						t.Errorf("%d requests before the first session, want none\n%s", len(p.zeroBodies), r.out)
					}
				}
				wants(t, r.out, want)
				return
			}
			r.wantsClose(t, event.StateSucceeded, 0)
			if !started {
				t.Errorf("no session started\n%s", r.out)
			}
			// qory pushed its merge commit and no commit of what the working folder had left.
			if parents := parentsOf(t, p, head); !slices.Equal(parents, []string{person, target}) {
				t.Errorf("pr-34 is at %s with the parents %v, want the merge of %s and %s\n%s", head, parents, person, target, r.out)
			}
			if proxygittest.Git(t, p.bare, "show", head+":.qory/notes.md") != "new" {
				t.Errorf("pr-34 at %s lacks main's .qory\n%s", head, r.out)
			}
		})
	}
}
