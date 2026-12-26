package cmd_test

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/qoryai/forager/session"

	"github.com/qoryai/qory/cmd"
	"github.com/qoryai/qory/internal/proxygit/proxygittest"
)

// workItem is the id of the work item in the documents of [codeDocuments].
const workItem = "wi_8Kx2mQ4vT9"

// startAPI is the work item that [branchAPI] serves: the file of its one version of the
// artifact pull-request of the target's collection, "" for no version, and the work item's
// pushed commits, each of acme/site by the run r unless the entry has a path with a slash.
type startAPI struct {
	file string
	// pushed is the pushed commits, each "commit" or "path commit", oldest first.
	pushed []string
	// later is the commits that a later run, r2, pushed to acme/site, oldest first, after the
	// commits of pushed.
	later []string
	// laterStage is the stage of r2 in those entries, with none when "", and laterCancelled
	// whether r2 is cancelled. The entries of r have the stage st_a. stages is the ids of the
	// process's stages, none when nil.
	laterStage     string
	laterCancelled bool
	stages         []string
	// stage is the work item's stage, st_a when "", and approved marks the version approved.
	stage    string
	approved bool
	// newer is the stage of a newer version, av_2, that the later run r2 wrote: "" for none.
	newer string
	// notes adds an artifact of the type notes under the name of pull-request's, with one
	// version, av_n, that another run, r2, wrote in the work item's stage after av_1, with no
	// file.
	notes bool
	// otherPlace is a commit that run r pushed to the branch pr-34 of acme/site, a place other
	// than the write place, listed second: "" for none.
	otherPlace string
}

// branchAPI serves a run API whose work item has one version of pull-request, with file as
// its file, or no version for an empty file, and the commits pushed as its list.
func branchAPI(t *testing.T, file string, pushed ...string) string {
	t.Helper()
	return startAPI{file: file, pushed: pushed}.serve(t)
}

// serve serves the run API of a.
func (a startAPI) serve(t *testing.T) string {
	t.Helper()
	artifacts := "[]"
	if a.file != "" {
		sum := sha256.Sum256([]byte(a.file))
		approved := ""
		if a.approved {
			approved = `,"approved_version":"av_1"`
		}
		newer, number := "", 1
		if a.newer != "" {
			number = 2
			newer = fmt.Sprintf(`,{"id":"av_2","number":2,"writer":{"kind":"run","run_id":"r2"},"stage_id":%q,"at":"2026-11-03T09:00:00Z","files":[],"approvals":[]}`, a.newer)
		}
		artifacts = fmt.Sprintf(`[{"type":"pull-request","name":%q,"newest_version":%d%s,"versions":[{"id":"av_1","number":1,"writer":{"kind":"run","run_id":"r"},"stage_id":"st_a","at":"2026-11-02T09:00:00Z",`+
			`"files":[{"filename":"pull-request.json","content_type":"application/json","size":%d,"sha256":%q}],"approvals":[]}%s]}]`,
			pullRequestName, number, approved, len(a.file), hex.EncodeToString(sum[:]), newer)
		if a.notes {
			artifacts = strings.TrimSuffix(artifacts, "]") + fmt.Sprintf(`,{"type":"notes","name":%q,"newest_version":1,"versions":[{"id":"av_n","number":1,"writer":{"kind":"run","run_id":"r2"},"stage_id":%q,"at":"2026-11-02T10:00:00Z","files":[],"approvals":[]}]}]`,
				pullRequestName, cmp.Or(a.stage, "st_a"))
		}
	}
	entries := []map[string]any{}
	for _, p := range a.pushed {
		path, commit, ok := strings.Cut(p, " ")
		if !ok {
			path, commit = "acme/site", p
		}
		entries = append(entries, map[string]any{"system": proxygittest.Host, "path": path, "collection": "R_1001", "write_path": "qory/" + workItem,
			"commit": commit, "run_id": "r", "stage_id": "st_a", "cancelled": false, "at": "2026-11-02T09:00:00Z"})
	}
	if a.otherPlace != "" {
		entries = slices.Insert(entries, min(1, len(entries)), map[string]any{"system": proxygittest.Host, "path": "acme/site", "collection": "R_1001", "write_path": "pr-34",
			"commit": a.otherPlace, "run_id": "r", "stage_id": "st_a", "cancelled": false, "at": "2026-11-02T09:00:00Z"})
	}
	for _, commit := range a.later {
		entries = append(entries, map[string]any{"system": proxygittest.Host, "path": "acme/site", "collection": "R_1001", "write_path": "qory/" + workItem,
			"commit": commit, "run_id": "r2", "cancelled": a.laterCancelled, "at": "2026-11-03T09:00:00Z"})
		if a.laterStage != "" {
			entries[len(entries)-1]["stage_id"] = a.laterStage
		}
	}
	pushed, _ := json.Marshal(entries)
	stages, _ := json.Marshal(a.stages)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/runs/r/work-item":
			fmt.Fprintf(w, `{"version":1,"work_item":{"id":%q,"number":1},"run":{"id":"r","number":57},"stage":{"id":%q,"slug":%q},"inputs":[],"outputs":[],"pushed_commits":%s,"stages":%s}`,
				workItem, cmp.Or(a.stage, "st_a"), strings.TrimPrefix(cmp.Or(a.stage, "st_a"), "st_"), pushed, stages)
		case "/v1/runs/r/artifacts":
			fmt.Fprintf(w, `{"version":1,"artifacts":%s}`, artifacts)
		case "/v1/runs/r/artifacts/av_1/files/pull-request.json":
			fmt.Fprint(w, a.file)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	return server.URL + "/v1/runs/r"
}

// runOnBranch is [runAtVersion] with the run API at api, and the steps of the run, with each
// close of the run among them as an event of type "closed".
func runOnBranch(t *testing.T, h *hostFetch, version, api string, flags ...string) (string, error, keyRun, []cmd.StepEvent) {
	t.Helper()
	return runOnBranchWith(t, h, version, api, nil, flags...)
}

// runOnBranchWith is [runOnBranch] with change applied to the documents, when it is not nil.
func runOnBranchWith(t *testing.T, h *hostFetch, version, api string, change func(map[string]any), flags ...string) (string, error, keyRun, []cmd.StepEvent) {
	t.Helper()
	g := newCodeRelay(t)
	g.documents = codeDocuments(t, func(d map[string]any) {
		target := map[string]any{"collection": "R_1001", "address": map[string]any{"system": proxygittest.Host, "path": "acme/site"}}
		d["target"], d["inputs"].(map[string]any)["target"] = target, target
		d["target_version"] = version
		d["harness_hidden"] = false
		d["run_settings"] = map[string]any{"runtime": "claude"}
		if change != nil {
			change(d)
		}
	})
	t.Cleanup(cmd.SetJoinSession(func(session.SessionSpec) {}))
	t.Setenv("QORY_RUN_KEY", "")
	var steps []cmd.StepEvent
	closes, _, restore := cmd.OpenNowhereWith(cmd.Nowhere{
		System: proxygittest.Host, Repositories: decoyRepositories, RunAPI: api,
		Proxy: h.server.Proxy.URL, CABundle: h.server.Proxy.CABundle, Dir: h.runDir,
		OnStep:  func(e cmd.StepEvent) { steps = append(steps, e) },
		OnClose: func(session.Outcome) { steps = append(steps, cmd.StepEvent{Type: "closed"}) },
	})
	defer restore()
	out, err := run(t, append([]string{"run", "--run-code-file", codeFile(t, g.code()), "--gateway", g.URL}, flags...)...)
	return out, err, keyRun{closes: closes(), joined: errors.Is(err, cmd.ErrJoinedNowhere)}, steps
}

// branchDocument is a version's file of pull-request for the branch of [workItem] at commit
// in acme/site: the target, a title, and the head at commit.
func branchDocument(t *testing.T, commit string) string {
	t.Helper()
	raw, err := json.Marshal(map[string]any{
		"target": reference("acme/site"),
		"title":  "Add a page",
		"head":   reference(commit),
		"branch": "qory/" + workItem,
	})
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

// reference is a reference in the collection R_1001 to path on the forge.
func reference(path string) map[string]any {
	return map[string]any{"collection": "R_1001", "address": map[string]any{"system": proxygittest.Host, "path": path}}
}

// stepNamed reports whether steps has a started step of kind with the name want.
func stepNamed(steps []cmd.StepEvent, kind, want string) bool {
	return slices.ContainsFunc(steps, func(e cmd.StepEvent) bool {
		return e.Type == "step_started" && e.Kind == kind && e.Name == want
	})
}

// TestARunWorksOnTheBranchAndComposesTheTargetVersion is a run of a work item with a branch
// version whose commit, like the head, has no command hello: the run composes the
// target version, which has it, and the agent's working folder is on the branch.
func TestARunWorksOnTheBranchAndComposesTheTargetVersion(t *testing.T) {
	h, first, head, _ := versionRepository(t)
	out, err, n, steps := runOnBranch(t, h, first, branchAPI(t, branchDocument(t, head), head))
	if !n.joined {
		t.Fatalf("%v (exit %d), want the join\n%s", err, cmd.ExitCode(err), out)
	}
	ref := "qory/" + workItem
	wants(t, out, "qory run: fetched acme/site at "+head[:12]+", base "+first[:12]+", in ", "qory run: composed ", "qory run: on branch "+ref+" at "+head[:12])
	if got := gitOut(t, h.dir, "rev-parse", "HEAD"); got != head {
		t.Errorf("the working folder is at %s, want %s", got, head)
	}
	if got := gitOut(t, h.dir, "symbolic-ref", "--short", "HEAD"); got != ref {
		t.Errorf("the branch is %s, want %s", got, ref)
	}
	if want := "fetch " + proxygittest.Host + "/acme/site at " + ref; !stepNamed(steps, "fetch", want) {
		t.Errorf("no fetch step %q in %+v", want, steps)
	}
}

// TestARunWithNoBranchVersionCreatesTheBranch is the first run of a work item: the branch
// is new, at the target version.
func TestARunWithNoBranchVersionCreatesTheBranch(t *testing.T) {
	h, first, _, _ := versionRepository(t)
	out, err, n, steps := runOnBranch(t, h, first, branchAPI(t, ""))
	if !n.joined {
		t.Fatalf("%v (exit %d), want the join\n%s", err, cmd.ExitCode(err), out)
	}
	ref := "qory/" + workItem
	if got := gitOut(t, h.dir, "symbolic-ref", "--short", "HEAD"); got != ref {
		t.Errorf("the branch is %s, want %s", got, ref)
	}
	if got := gitOut(t, h.dir, "rev-parse", "HEAD"); got != first {
		t.Errorf("the working folder is at %s, want %s", got, first)
	}
	if want := "fetch " + proxygittest.Host + "/acme/site at " + ref; !stepNamed(steps, "fetch", want) {
		t.Errorf("no fetch step %q in %+v", want, steps)
	}
}

// TestARunWorksOnTheBranchOfItsWritePlace is a write place whose ref is not qory/<work item
// id>: the run creates and works on that branch, and reads no branch name of its own.
func TestARunWorksOnTheBranchOfItsWritePlace(t *testing.T) {
	for _, access := range []string{"write", "write-no-push"} {
		t.Run(access, func(t *testing.T) {
			h, first, _, _ := versionRepository(t)
			ref := "qory/" + workItem + "-review"
			out, err, n, steps := runOnBranchWith(t, h, first, branchAPI(t, ""), func(d map[string]any) {
				d["access"] = access
				d["write_place"] = map[string]any{"collection": "R_1001", "kind": "work_branch", "ref": ref}
			})
			if !n.joined {
				t.Fatalf("%v (exit %d), want the join\n%s", err, cmd.ExitCode(err), out)
			}
			if got := gitOut(t, h.dir, "symbolic-ref", "--short", "HEAD"); got != ref {
				t.Errorf("the branch is %s, want %s", got, ref)
			}
			if want := "fetch " + proxygittest.Host + "/acme/site at " + ref; !stepNamed(steps, "fetch", want) {
				t.Errorf("no fetch step %q in %+v", want, steps)
			}
		})
	}
}

// TestAReadRunStartsAtTheHeadOfTheBase is a run whose documents have access read, of a work
// item whose branch has a version and a pushed commit: the run starts at target_version on the
// default branch, whatever the branch has. A change request in the folder of a read target
// changes nothing there, and its folder is at its branch's head. A change request in the
// working folder is read at its branch's head.
func TestAReadRunStartsAtTheHeadOfTheBase(t *testing.T) {
	const atBase = "fetch " + proxygittest.Host + "/acme/site at its default branch"
	for name, c := range map[string]struct {
		collection, start, step string
	}{
		"no change request":              {"", "base", atBase},
		"a change request of acme/lib":   {"R_2002", "base", atBase},
		"a change request of the target": {"R_1001", "person", "fetch " + proxygittest.Host + "/acme/site at pr-34"},
	} {
		t.Run(name, func(t *testing.T) {
			h, first, head, _ := versionRepository(t)
			lib := h.server.Repository(t, "acme/lib", "main", map[string]string{"lib.txt": "lib\n"})
			proxygittest.Git(t, filepath.Join(h.server.Root, "acme", "lib.git"), "branch", "pr-34", "main")
			work := tempDir(t)
			proxygittest.Git(t, work, "clone", "--quiet", filepath.Join(h.server.Root, "acme", "site.git"), ".")
			proxygittest.Git(t, work, "checkout", "--quiet", "-b", "pr-34", first)
			writeFile(t, filepath.Join(work, "person.txt"), "person\n")
			commitAll(t, work, "A person's commit")
			proxygittest.Git(t, work, "push", "--quiet", "origin", "pr-34")
			person := proxygittest.Git(t, work, "rev-parse", "HEAD")

			out, err, n, steps := runOnBranchWith(t, h, first, branchAPI(t, branchDocument(t, head), head), func(d map[string]any) {
				d["access"] = "read"
				d["read_targets"] = []any{map[string]any{"collection": "R_2002", "address": map[string]any{"system": proxygittest.Host, "path": "acme/lib"}}}
				if c.collection != "" {
					d["change_requests"] = []any{map[string]any{"collection": c.collection, "ref": "#34", "write_path": "pr-34", "why": "source"}}
					d["must_understand"] = []any{"/change_requests"}
				}
			})
			if !n.joined {
				t.Fatalf("%v (exit %d), want the join\n%s", err, cmd.ExitCode(err), out)
			}
			if want, got := map[string]string{"base": first, "person": person}[c.start], gitOut(t, h.dir, "rev-parse", "HEAD"); got != want {
				t.Errorf("the working folder is at %s, want the %s's %s\n%s", got, c.start, want, out)
			}
			if !slices.ContainsFunc(steps, func(e cmd.StepEvent) bool { return e.Kind == "fetch" && strings.HasPrefix(e.Name, c.step) }) {
				t.Errorf("no fetch step %q in %+v", c.step, steps)
			}
			if folders, _ := filepath.Glob(filepath.Join(h.dir, ".qory", "change-requests", "*")); (len(folders) == 1) != (c.collection == "R_2002") {
				t.Errorf("the change requests' folders are %q", folders)
			} else if len(folders) == 1 && gitOut(t, folders[0], "rev-parse", "HEAD") != lib {
				t.Errorf("the folder of #34 is not at its branch's head\n%s", out)
			}
		})
	}
}

// TestARunWithNoWritePlaceStops is a run of a work item with a target whose documents have
// no write place: the run stops before the fetch, as qory has no other rule for the branch.
func TestARunWithNoWritePlaceStops(t *testing.T) {
	h, first, _, _ := versionRepository(t)
	out, err, n, _ := runOnBranchWith(t, h, first, branchAPI(t, ""), func(d map[string]any) {
		d["write_place"] = nil
	})
	if n.joined || err == nil {
		t.Fatalf("the run joined: %v\n%s", err, out)
	}
	wants(t, out, "Report the run to the instance admin of Qory Apiary: the run documents have no write_place")
	if strings.Contains(out, "qory run: fetched") {
		t.Errorf("the run fetched the target:\n%s", out)
	}
}

// TestARunWithTheFeatureOffStaysOnTheDefaultBranch is a server with no run API: the run
// works as it does with no work item.
func TestARunWithTheFeatureOffStaysOnTheDefaultBranch(t *testing.T) {
	h, first, _, _ := versionRepository(t)
	out, err, n, _ := runOnBranch(t, h, first, "")
	if !n.joined {
		t.Fatalf("%v (exit %d), want the join\n%s", err, cmd.ExitCode(err), out)
	}
	if got := gitOut(t, h.dir, "symbolic-ref", "--short", "HEAD"); got != "main" {
		t.Errorf("the branch is %s, want main", got)
	}
	lacks(t, out, "on branch")
}

// TestARunStartsAtTheTargetsEntryOfTheVersionsRun is a version from a run that pushed to two
// repositories, the target's first: the run starts at the target's commit, not at the other
// repository's later one. A version that the work item's stage did not write, and that is
// approved, is a start too.
func TestARunStartsAtTheTargetsEntryOfTheVersionsRun(t *testing.T) {
	for name, a := range map[string]func(file, head string) startAPI{
		"the stage's newest": func(file, head string) startAPI {
			return startAPI{file: file, pushed: []string{head, "acme/lib " + strings.Repeat("c", 40)}}
		},
		"the approved one": func(file, head string) startAPI {
			return startAPI{file: file, pushed: []string{head}, stage: "st_b", approved: true}
		},
	} {
		t.Run(name, func(t *testing.T) {
			h, first, head, _ := versionRepository(t)
			out, err, n, _ := runOnBranch(t, h, first, a(branchDocument(t, head), head).serve(t))
			if !n.joined {
				t.Fatalf("%v (exit %d), want the join\n%s", err, cmd.ExitCode(err), out)
			}
			if got := gitOut(t, h.dir, "rev-parse", "HEAD"); got != head {
				t.Errorf("the working folder is at %s, want %s", got, head)
			}
		})
	}
}

// TestARunStartsAtAVersionOfADeliveredTypeAlone is a work item whose stage stored a version
// of pull-request and then, under the same name, a newer version of notes from a run that
// pushed nothing. The documents deliver pull-request alone, so the version of notes is no
// start, and the run fetches the commit of pull-request.
func TestARunStartsAtAVersionOfADeliveredTypeAlone(t *testing.T) {
	h, first, head, _ := versionRepository(t)
	api := startAPI{file: branchDocument(t, head), pushed: []string{head}, notes: true}
	out, _, _, steps := runOnBranchWith(t, h, first, api.serve(t), func(d map[string]any) {
		d["deliver"] = []any{map[string]any{"type": "pull-request", "send": "after_gate"}}
	})
	// The harness of the fixture defines no type pull-request, so the run stops after the
	// compose: the fetch line before it shows the start.
	lacks(t, out, "no start found")
	wants(t, out, "qory run: fetched acme/site at "+head[:12]+", base "+first[:12]+", in ")
	if want := "fetch " + proxygittest.Host + "/acme/site at qory/" + workItem; !stepNamed(steps, "fetch", want) {
		t.Errorf("no fetch step %q in %+v\n%s", want, steps, out)
	}
}

// TestARunThatStartsAtAnApprovedVersionMovesToALaterStagesPushAlone is a version from run r, with
// its commit head, and a later run's commit that descends from head, on the default branch: a
// run of a stage that wrote no version, whose start is the approved version, as Verify, starts
// at head, or at the later commit when the later run is known to be of a later stage than the
// version's and nobody cancelled it. A run of the stage that wrote the version, as Build, starts at the later commit,
// whether the version is the newest or a version of another stage is newer than it.
func TestARunThatStartsAtAnApprovedVersionMovesToALaterStagesPushAlone(t *testing.T) {
	stages := []string{"st_a", "st_b", "st_c"}
	for name, c := range map[string]struct {
		api  func(file, head, later string) startAPI
		want func(head, later string) string
	}{
		"a later stage's push": {
			func(file, head, later string) startAPI {
				return startAPI{file: file, pushed: []string{head}, later: []string{later}, stage: "st_b", approved: true, laterStage: "st_b", stages: stages}
			},
			func(_, later string) string { return later },
		},
		"a later stage's push of a cancelled run": {
			func(file, head, later string) startAPI {
				return startAPI{file: file, pushed: []string{head}, later: []string{later}, stage: "st_b", approved: true, laterStage: "st_b", laterCancelled: true, stages: stages}
			},
			func(head, _ string) string { return head },
		},
		"a push of the version's stage": {
			func(file, head, later string) startAPI {
				return startAPI{file: file, pushed: []string{head}, later: []string{later}, stage: "st_b", approved: true, laterStage: "st_a", stages: stages}
			},
			func(head, _ string) string { return head },
		},
		"a push with no stage": {
			func(file, head, later string) startAPI {
				return startAPI{file: file, pushed: []string{head}, later: []string{later}, stage: "st_b", approved: true, stages: stages}
			},
			func(head, _ string) string { return head },
		},
		"a later stage's push with no list of stages": {
			func(file, head, later string) startAPI {
				return startAPI{file: file, pushed: []string{head}, later: []string{later}, stage: "st_b", approved: true, laterStage: "st_b"}
			},
			func(head, _ string) string { return head },
		},
		"the stage's newest version moves to a push of the same stage": {
			func(file, head, later string) startAPI {
				return startAPI{file: file, pushed: []string{head}, later: []string{later}, laterStage: "st_a", stages: stages}
			},
			func(_, later string) string { return later },
		},
		"a stage that wrote no version stays at the approved commit": {
			func(file, head, later string) startAPI {
				return startAPI{file: file, pushed: []string{head}, later: []string{later}, stage: "st_b", approved: true}
			},
			func(head, _ string) string { return head },
		},
		"the stage's version, under a newer version of another stage, moves to the later commit": {
			func(file, head, later string) startAPI {
				return startAPI{file: file, pushed: []string{head}, later: []string{later}, newer: "st_b", approved: true}
			},
			func(_, later string) string { return later },
		},
		"the stage's newest version moves to the later commit": {
			func(file, head, later string) startAPI {
				return startAPI{file: file, pushed: []string{head}, later: []string{later}}
			},
			func(_, later string) string { return later },
		},
	} {
		t.Run(name, func(t *testing.T) {
			h, first, head, _ := versionRepository(t)
			work := tempDir(t)
			proxygittest.Git(t, work, "clone", "--quiet", filepath.Join(h.server.Root, "acme", "site.git"), ".")
			writeFile(t, filepath.Join(work, "later.txt"), "later\n")
			commitAll(t, work, "A later run's commit")
			proxygittest.Git(t, work, "push", "--quiet", "origin", "main")
			later := proxygittest.Git(t, work, "rev-parse", "HEAD")

			out, err, n, _ := runOnBranch(t, h, first, c.api(branchDocument(t, head), head, later).serve(t))
			if !n.joined {
				t.Fatalf("%v (exit %d), want the join\n%s", err, cmd.ExitCode(err), out)
			}
			if want, got := c.want(head, later), gitOut(t, h.dir, "rev-parse", "HEAD"); got != want {
				t.Errorf("the working folder is at %s, want %s", got, want)
			}
		})
	}
}

// TestALaterStagesPushOnUnconfirmedWorkMovesNoRun is an approved version of run r, which pushed
// its commit and then one that no version confirms, and a later stage's commit on top of that: a
// run of the later stage starts at the version's commit.
func TestALaterStagesPushOnUnconfirmedWorkMovesNoRun(t *testing.T) {
	h, first, head, _ := versionRepository(t)
	work := tempDir(t)
	proxygittest.Git(t, work, "clone", "--quiet", filepath.Join(h.server.Root, "acme", "site.git"), ".")
	var commits []string
	for _, name := range []string{"unconfirmed", "later"} {
		writeFile(t, filepath.Join(work, name+".txt"), name+"\n")
		commitAll(t, work, name)
		commits = append(commits, proxygittest.Git(t, work, "rev-parse", "HEAD"))
	}
	proxygittest.Git(t, work, "push", "--quiet", "origin", "main")

	api := startAPI{file: branchDocument(t, head), pushed: []string{head, commits[0]}, later: commits[1:], stage: "st_b", approved: true, laterStage: "st_b", stages: []string{"st_a", "st_b"}}
	out, err, n, _ := runOnBranch(t, h, first, api.serve(t))
	if !n.joined {
		t.Fatalf("%v (exit %d), want the join\n%s", err, cmd.ExitCode(err), out)
	}
	if got := gitOut(t, h.dir, "rev-parse", "HEAD"); got != head {
		t.Errorf("the working folder is at %s, want the approved commit %s", got, head)
	}
}

// TestAPushToAnotherPlaceMovesNoRun is a version of run r, which pushed its commit to the write
// place, then a commit to a person's branch pr-34 of the same repository, then one to the write
// place that no version confirms: the run starts at the version's commit. The push to pr-34 is
// no start, and the unconfirmed push, the third entry, counts as a cancelled run's.
func TestAPushToAnotherPlaceMovesNoRun(t *testing.T) {
	h, first, head, _ := versionRepository(t)
	work := tempDir(t)
	proxygittest.Git(t, work, "clone", "--quiet", filepath.Join(h.server.Root, "acme", "site.git"), ".")
	var commits []string
	for _, name := range []string{"unconfirmed", "persons"} {
		writeFile(t, filepath.Join(work, name+".txt"), name+"\n")
		commitAll(t, work, name)
		commits = append(commits, proxygittest.Git(t, work, "rev-parse", "HEAD"))
	}
	proxygittest.Git(t, work, "push", "--quiet", "origin", "main")

	api := startAPI{file: branchDocument(t, head), pushed: []string{head, commits[0]}, otherPlace: commits[1]}
	out, err, n, _ := runOnBranch(t, h, first, api.serve(t))
	if !n.joined {
		t.Fatalf("%v (exit %d), want the join\n%s", err, cmd.ExitCode(err), out)
	}
	if got := gitOut(t, h.dir, "rev-parse", "HEAD"); got != head {
		t.Errorf("the working folder is at %s, want the version's commit %s", got, head)
	}
}

// TestARunStopsOnAVersionWithNoStart is each version that no fetch may start from: the run
// stops before the fetch with the fix line and the cause, which a failed step holds as well,
// and then closes failed.
func TestARunStopsOnAVersionWithNoStart(t *testing.T) {
	commit := strings.Repeat("a", 40)
	twice := func(t *testing.T) string {
		raw, _ := json.Marshal(map[string]any{"target": reference("acme/site"), "title": "T", "head": reference(commit), "base": reference(commit)})
		return string(raw)
	}
	for name, c := range map[string]struct {
		file   func(t *testing.T) string
		pushed []string
		want   string
	}{
		"no pushed entry": {
			func(t *testing.T) string { return branchDocument(t, commit) }, nil,
			"Version 1 of the artifact pull-request, from run r, has no pushed commit on " + proxygittest.Host + "/acme/site.",
		},
		"an entry of another repository": {
			func(t *testing.T) string { return branchDocument(t, commit) }, []string{"acme/lib " + commit},
			"Version 1 of the artifact pull-request, from run r, has no pushed commit on " + proxygittest.Host + "/acme/site.",
		},
		"no reference to the commit": {
			func(t *testing.T) string { return branchDocument(t, strings.Repeat("b", 40)) }, []string{commit},
			"Version 1 of the artifact pull-request has 0 top-level references to commit aaaaaaaaaaaa of " + proxygittest.Host + "/acme/site, not 1.",
		},
		"two references to the commit": {
			twice, []string{commit},
			"Version 1 of the artifact pull-request has 2 top-level references to commit aaaaaaaaaaaa of " + proxygittest.Host + "/acme/site, not 1.",
		},
		// The reference's members are read in their case alone: a head whose members are in
		// another case is no reference.
		"a reference in another case": {
			func(t *testing.T) string {
				raw, _ := json.Marshal(map[string]any{"target": reference("acme/site"), "title": "T", "head": map[string]any{"Collection": "R_1001", "Address": map[string]any{"System": proxygittest.Host, "Path": commit}}})
				return string(raw)
			}, []string{commit},
			"Version 1 of the artifact pull-request has 0 top-level references to commit aaaaaaaaaaaa of " + proxygittest.Host + "/acme/site, not 1.",
		},
		"too big": {
			func(*testing.T) string { return strings.Repeat("a", 786432+1) }, []string{commit},
			"Version 1 of the artifact pull-request has no one JSON file of at most 786432 bytes.",
		},
		"not JSON": {
			func(*testing.T) string { return "text" }, []string{commit},
			"Version 1 of the artifact pull-request has no one JSON file of at most 786432 bytes.",
		},
	} {
		t.Run(name, func(t *testing.T) {
			h, first, _, _ := versionRepository(t)
			out, err, n, steps := runOnBranch(t, h, first, branchAPI(t, c.file(t), c.pushed...))
			if cmd.ExitCode(err) != 1 || n.joined {
				t.Fatalf("%v (exit %d), want exit 1 before the join\n%s", err, cmd.ExitCode(err), out)
			}
			line := "Report the run to the instance admin of Qory Apiary: no start found; the code is used\n  " + c.want
			wants(t, out+err.Error(), line)
			want := []cmd.StepEvent{
				{Type: "step_started", Step: 1, Kind: "host", Name: "start session 1"},
				{Type: "log", Step: 1, Line: "qory run: " + line + "\n"},
				{Type: "step_exited", Step: 1, State: "failed", ExitCode: 1},
				{Type: "closed"},
			}
			if !slices.Equal(steps, want) {
				t.Errorf("steps = %+v, want %+v", steps, want)
			}
			if _, err := os.Stat(filepath.Join(h.dir, "qory.yaml")); !os.IsNotExist(err) {
				t.Errorf("qory.yaml is fetched: %v", err)
			}
		})
	}
}
