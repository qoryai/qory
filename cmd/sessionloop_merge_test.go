package cmd_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/qoryai/forager/accesskey"
	"github.com/qoryai/forager/event"
	"github.com/qoryai/forager/session"

	"github.com/qoryai/qory/cmd"
	"github.com/qoryai/qory/internal/proxygit/proxygittest"
)

// mergeRepo is a [sharedPushRepo] with no pull-request output, whose next-session request
// after session n gets answers[n-1], or the end once answers run out. bodies has the body of
// each request after a session; [pushRepo.zeroBodies] has those before the first session.
func mergeRepo(t *testing.T, answers ...string) (p *pushRepo, bodies func() []map[string]any) {
	t.Helper()
	p, _ = sharedPushRepo(t)
	p.noOutput = true
	var mu sync.Mutex
	var got []map[string]any
	p.nextSession = func(_ context.Context, body []byte) ([]byte, error) {
		mu.Lock()
		defer mu.Unlock()
		var b map[string]any
		if err := json.Unmarshal(body, &b); err != nil {
			return nil, err
		}
		got = append(got, b)
		if len(got) <= len(answers) {
			return []byte(answers[len(got)-1]), nil
		}
		return []byte(`{"next":"end"}`), nil
	}
	return p, func() []map[string]any {
		mu.Lock()
		defer mu.Unlock()
		return slices.Clone(got)
	}
}

// moveMain commits files to the branch main of p's forge, the base branch of the work branch,
// and returns its new head.
func moveMain(t *testing.T, p *pushRepo, files map[string]string) string {
	t.Helper()
	dir := tempDir(t)
	proxygittest.Git(t, dir, "clone", "--quiet", p.bare, ".")
	for name, text := range files {
		writeFile(t, filepath.Join(dir, name), text)
	}
	proxygittest.Git(t, dir, "add", "-A")
	proxygittest.Git(t, dir, "-c", "user.name=Base", "-c", "user.email=base@example.com", "commit", "--quiet", "-m", "Change the base")
	proxygittest.Git(t, dir, "push", "--quiet", "origin", "HEAD:main")
	return gitHead(t, dir)
}

// histories is the history repositories of the merges in the temporary folder before a run.
type histories map[string]bool

// mergeHistories is the history repositories of the merges that are in the temporary folder
// now.
func mergeHistories(t *testing.T) histories {
	t.Helper()
	h := histories{}
	for _, dir := range historyDirs(t) {
		h[dir] = true
	}
	return h
}

// historyDirs is the folders in [runtemp.Dir] that a merge's history repository has.
func historyDirs(t *testing.T) []string {
	t.Helper()
	dirs := runTempFolders(t, "qory-merge-*")
	return slices.DeleteFunc(dirs, func(d string) bool { return strings.HasPrefix(filepath.Base(d), "qory-merge-file-") })
}

// gone fails t when a history repository of a merge that was not there before the run is
// still in [runtemp.Dir].
func (h histories) gone(t *testing.T) {
	t.Helper()
	for _, dir := range historyDirs(t) {
		if !h[dir] {
			t.Errorf("the history repository %s is still there", dir)
		}
	}
}

// hostSteps is each push and merge step of r, in the order they started, as
// "<kind> <state> <exit code>".
func hostSteps(r pushed) []string {
	kinds := map[int]string{}
	var out []string
	for _, e := range r.steps {
		switch {
		case e.Type == "step_started" && (e.Kind == event.StepCommit || e.Kind == event.StepPush || e.Kind == event.StepMerge):
			kinds[e.Step] = e.Kind
		case e.Type == "step_exited" && kinds[e.Step] != "":
			out = append(out, kinds[e.Step]+" "+e.State+" "+strconv.Itoa(e.ExitCode))
		}
	}
	return out
}

// stepLog is the lines of the steps of kind whose name starts with prefix.
func stepLog(r pushed, kind, prefix string) string {
	steps := map[int]bool{}
	var lines strings.Builder
	for _, e := range r.steps {
		switch {
		case e.Type == "step_started" && e.Kind == kind && strings.HasPrefix(e.Name, prefix):
			steps[e.Step] = true
		case e.Type == "log" && steps[e.Step]:
			lines.WriteString(e.Line)
		}
	}
	return lines.String()
}

// stepNames is the names of the steps of kind, in the order they started.
func stepNames(r pushed, kind string) []string {
	var names []string
	for _, e := range r.steps {
		if e.Type == "step_started" && e.Kind == kind {
			names = append(names, e.Name)
		}
	}
	return names
}

// parentsOf is the parents of commit in the forge's repository of p.
func parentsOf(t *testing.T, p *pushRepo, commit string) []string {
	t.Helper()
	return strings.Fields(proxygittest.Git(t, p.bare, "show", "--no-patch", "--format=%P", commit))
}

// mergeInputs is the members of qory in inputs.json about an open merge, of a session's spec.
type mergeInputs struct {
	MergeStart             string   `json:"merge_start"`
	UnfinishedMergeCommits []string `json:"unfinished_merge_commits"`
	Workflow               struct {
		Name string `json:"name"`
	} `json:"workflow"`
}

// mergeInputsOf is the [mergeInputs] of the inputs.json that spec mounts.
func mergeInputsOf(t *testing.T, spec session.SessionSpec) mergeInputs {
	t.Helper()
	for _, m := range spec.Mounts {
		data, err := os.ReadFile(filepath.Join(m.Path, "inputs.json"))
		if !m.ReadOnly || filepath.Base(m.Path) != "in" || err != nil {
			continue
		}
		var in struct{ Qory mergeInputs }
		if err := json.Unmarshal(data, &in); err != nil {
			t.Fatal(err)
		}
		return in.Qory
	}
	t.Fatal("the session mounts no inputs.json")
	return mergeInputs{}
}

// TestAMergeComesAfterTheCheckAndBeforeThePushAndTheRequest is a run of one session whose base
// moves during the session, in a checkout of depth 1. Before the session, qory merges the base,
// which is current, and the request before the first session has base current and no draft
// version. After it, the steps are the commit step, which commits and checks, then the
// merge, then the push step that pushes qory's merge commit, whose parents are the session's
// commit and the base's head; the request comes after that push, with the session's commit as
// the draft version, base merged and the base's head.
func TestAMergeComesAfterTheCheckAndBeforeThePushAndTheRequest(t *testing.T) {
	p, bodies := mergeRepo(t)
	var session, base string
	shallow := false
	r := p.run(t, func(d string) {
		_, err := os.Stat(filepath.Join(d, ".git", "shallow"))
		shallow = err == nil
		writeFile(t, filepath.Join(d, "first.txt"), "first\n")
		commitAll(t, d, "Add a first file")
		session = gitHead(t, d)
		base = moveMain(t, p, map[string]string{"base.txt": "base\n"})
	}, numbered())
	r.wantsClose(t, event.StateSucceeded, 0)
	if !shallow {
		t.Error("the session's checkout is not of depth 1")
	}
	if got, want := hostSteps(r), []string{"merge succeeded 0", "commit succeeded 0", "merge succeeded 0", "push succeeded 0"}; !slices.Equal(got, want) {
		t.Errorf("the steps are %q, want %q\n%s", got, want, r.out)
	}
	if names := stepNames(r, event.StepMerge); len(names) != 2 || names[0] != "merge main into qory/"+workItem {
		t.Errorf("the merge steps are %q, want merge main into qory/%s", names, workItem)
	}
	head := p.branchHead(t)
	if parents := parentsOf(t, p, head); !slices.Equal(parents, []string{session, base}) {
		t.Errorf("the branch's head %s has the parents %v, want %s %s", head, parents, session, base)
	}
	if len(p.zeroBodies) != 1 {
		t.Fatalf("%d requests before the first session, want 1", len(p.zeroBodies))
	}
	var zero map[string]any
	if err := json.Unmarshal(p.zeroBodies[0], &zero); err != nil {
		t.Fatal(err)
	}
	if zero["session"] != float64(0) || zero["state"] != nil || zero["base"] != "current" || zero["base_version"] != p.first || zero["draft_version"] != nil {
		t.Errorf("the request before the first session is %v, want session 0, base current at %s and no draft version", zero, p.first)
	}
	got := bodies()
	if len(got) != 1 {
		t.Fatalf("%d requests after a session, want 1", len(got))
	}
	if b := got[0]; b["draft_version"] != session || b["base"] != "merged" || b["base_version"] != base {
		t.Errorf("the request after session 1 is %v, want the draft %s, base merged at %s", b, session, base)
	}
}

// TestAConflictThatTheRunEndsWithIsAborted is a run of one session that changes a line that
// the base changes too: the merge after it stops on the conflict, its step ends succeeded with
// 0 and names the file, the request has base conflicted, and the answer ends the run, so the
// close aborts the merge with no step: the checkout has no merge in progress, and the history
// repository of the merges is gone.
func TestAConflictThatTheRunEndsWithIsAborted(t *testing.T) {
	p, bodies := mergeRepo(t)
	histories := mergeHistories(t)
	var dir string
	r := p.run(t, func(d string) {
		dir = d
		writeFile(t, filepath.Join(d, "README.md"), "the session\n")
		commitAll(t, d, "Change the readme")
		moveMain(t, p, map[string]string{"README.md": "the base\n"})
	}, numbered())
	r.wantsClose(t, event.StateSucceeded, 0)
	if got, want := hostSteps(r), []string{"merge succeeded 0", "commit succeeded 0", "merge succeeded 0", "push succeeded 0"}; !slices.Equal(got, want) {
		t.Errorf("the steps are %q, want %q\n%s", got, want, r.out)
	}
	if names := stepNames(r, event.StepCommit); len(names) != 1 || names[0] != "commit to qory/"+workItem {
		t.Errorf("the commit steps are %q, want commit to qory/%s", names, workItem)
	}
	line := "qory run: Conflicts with main in: README.md.\n"
	if got := stepLog(r, event.StepMerge, "merge "); !strings.Contains(got, line) {
		t.Errorf("the merge steps' lines are %q, want %q", got, line)
	}
	if got := bodies(); len(got) != 1 || got[0]["base"] != "conflicted" {
		t.Errorf("the requests are %v, want base conflicted", got)
	}
	if _, err := os.Stat(filepath.Join(dir, ".git", "MERGE_HEAD")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a merge is still in progress: %v", err)
	}
	histories.gone(t)
}

// TestAnAbortThatFailsClosesTheRunWithItsEndCode is the run of
// [TestAConflictThatTheRunEndsWithIsAborted] whose checkout has .git/index.lock when the answer
// ends the run: the abort at the close fails with no step, its line is on stderr, the run
// closes failed with repository_check_failed, qory run exits 1, and the history repository of
// the merges is gone.
func TestAnAbortThatFailsClosesTheRunWithItsEndCode(t *testing.T) {
	p, _ := mergeRepo(t)
	histories := mergeHistories(t)
	var dir string
	next := p.nextSession
	p.nextSession = func(ctx context.Context, body []byte) ([]byte, error) {
		writeFile(t, filepath.Join(dir, ".git", "index.lock"), "")
		return next(ctx, body)
	}
	r := p.run(t, func(d string) {
		dir = d
		writeFile(t, filepath.Join(d, "README.md"), "the session\n")
		commitAll(t, d, "Change the readme")
		moveMain(t, p, map[string]string{"README.md": "the base\n"})
	}, numbered())
	r.wantsReason(t, "repository_check_failed")
	if cmd.ExitCode(r.err) != 1 {
		t.Errorf("qory run exited %d (%v), want 1\n%s", cmd.ExitCode(r.err), r.err, r.out)
	}
	if got, want := hostSteps(r), []string{"merge succeeded 0", "commit succeeded 0", "merge succeeded 0", "push succeeded 0"}; !slices.Equal(got, want) {
		t.Errorf("the steps are %q, want %q\n%s", got, want, r.out)
	}
	wants(t, r.out, "Aborting the merge of branch main in repository ")
	histories.gone(t)
}

// TestAFailedCommitStepAbortsTheOpenMergeInItsStep is a run whose session 2, during a merge
// with a conflict, leaves a fault file and a file with a key: its commit step fails, aborts the
// merge in that same step, and no other step follows. The run closes with the fault's end code.
func TestAFailedCommitStepAbortsTheOpenMergeInItsStep(t *testing.T) {
	p, _ := mergeRepo(t, laterAnswer(2, "claude", "example-provider-2", 30))
	joins := 0
	var dir string
	r := p.run(t, func(d string) {
		joins++
		dir = d
		if joins == 1 {
			writeFile(t, filepath.Join(d, "README.md"), "the session\n")
			commitAll(t, d, "Change the readme")
			moveMain(t, p, map[string]string{"README.md": "the base\n"})
			return
		}
		writeFile(t, filepath.Join(d, "key.txt"), anthropicKey+"\n")
		writeFile(t, filepath.Join(d, ".qory", "outbox", "fault.json"), faultFile(faultReason))
	}, numbered())
	r.wantsReason(t, "harness_invalid")
	got := hostSteps(r)
	if len(got) != 5 || !strings.HasPrefix(got[4], "commit failed") {
		t.Errorf("the steps are %q, want the failed commit step last\n%s", got, r.out)
	}
	if _, err := os.Stat(filepath.Join(dir, ".git", "MERGE_HEAD")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a merge is still in progress: %v", err)
	}
}

// TestAFailedAbortInTheCommitStepAddsItsLineToTheStep is the run of
// [TestAFailedCommitStepAbortsTheOpenMergeInItsStep] whose session 2 leaves a folder at
// .git/index.lock in place of the key: the commit and the abort in the commit step fail, the step
// has the abort's line and keeps the fault's failure, and the close does not abort again.
func TestAFailedAbortInTheCommitStepAddsItsLineToTheStep(t *testing.T) {
	p, _ := mergeRepo(t, laterAnswer(2, "claude", "example-provider-2", 30))
	histories := mergeHistories(t)
	joins := 0
	r := p.run(t, func(d string) {
		joins++
		if joins == 1 {
			writeFile(t, filepath.Join(d, "README.md"), "the session\n")
			commitAll(t, d, "Change the readme")
			moveMain(t, p, map[string]string{"README.md": "the base\n"})
			return
		}
		writeFile(t, filepath.Join(d, ".qory", "outbox", "fault.json"), faultFile(faultReason))
		if err := os.Mkdir(filepath.Join(d, ".git", "index.lock"), 0o755); err != nil {
			t.Fatal(err)
		}
	}, numbered())
	r.wantsReason(t, "harness_invalid")
	if got := stepLog(r, event.StepCommit, "commit "); strings.Count(got, "Aborting the merge of branch main") != 1 {
		t.Errorf("the commit steps' lines are %q, want the abort's line once", got)
	}
	if n := strings.Count(r.out, "Aborting the merge of branch main"); n > 1 {
		t.Errorf("the abort's line is %d times in the output, want the step's alone\n%s", n, r.out)
	}
	histories.gone(t)
}

// TestAConflictStaysOpenAcrossTwoSessions is a run of three sessions after a merge with a
// conflict: session 2 sees the merge in progress, leaves the conflict markers and adds a
// file, so its commit has one parent, its push passes, and the merge stays open; session 3
// resolves the conflict, and its push pushes the merge with the base's head as a parent. Both
// later sessions have merge_start in inputs.json, and session 3 has session 2's commit in
// unfinished_merge_commits. No step aborts.
func TestAConflictStaysOpenAcrossTwoSessions(t *testing.T) {
	p, bodies := mergeRepo(t, laterAnswer(2, "claude", "example-provider-2", 30), laterAnswer(3, "claude", "example-provider-2", 30))
	var inputs []mergeInputs
	p.mountsOf = func(spec session.SessionSpec) { inputs = append(inputs, mergeInputsOf(t, spec)) }
	var base, kept string
	joins := 0
	r := p.run(t, func(d string) {
		joins++
		switch joins {
		case 1:
			writeFile(t, filepath.Join(d, "README.md"), "the session\n")
			commitAll(t, d, "Change the readme")
			base = moveMain(t, p, map[string]string{"README.md": "the base\n"})
		case 2:
			if data, err := os.ReadFile(filepath.Join(d, ".git", "MERGE_HEAD")); err != nil || strings.TrimSpace(string(data)) != base {
				t.Errorf("session 2 has MERGE_HEAD %q, %v, want %s", data, err, base)
			}
			writeFile(t, filepath.Join(d, "second.txt"), "second\n")
		case 3:
			kept = gitHead(t, d)
			writeFile(t, filepath.Join(d, "README.md"), "both\n")
		}
	}, numbered())
	r.wantsClose(t, event.StateSucceeded, 0)
	if joins != 3 {
		t.Fatalf("%d joins, want 3\n%s", joins, r.out)
	}
	for _, s := range hostSteps(r) {
		if !strings.Contains(s, "succeeded") {
			t.Errorf("a step ended %q, want every step succeeded: %q", s, hostSteps(r))
		}
	}
	if names := stepNames(r, event.StepMerge); slices.ContainsFunc(names, func(n string) bool { return strings.HasPrefix(n, "abort") }) {
		t.Errorf("the merge steps are %q, want no abort", names)
	}
	if parents := parentsOf(t, p, kept); len(parents) != 1 {
		t.Errorf("session 2's commit %s has the parents %v, want one", kept, parents)
	}
	head := p.branchHead(t)
	if parents := parentsOf(t, p, head); len(parents) != 2 || parents[0] != kept || parents[1] != base {
		t.Errorf("the branch's head has the parents %v, want %s %s", parents, kept, base)
	}
	got := bodies()
	if len(got) != 3 || got[0]["base"] != "conflicted" || got[1]["base"] != "conflicted" || got[2]["base"] != "current" {
		t.Errorf("the requests are %v, want conflicted, conflicted, current", got)
	}
	if len(inputs) != 3 || inputs[0].MergeStart != "" || inputs[1].MergeStart == "" || inputs[2].MergeStart != inputs[1].MergeStart {
		t.Fatalf("the sessions' merge starts are %+v, want none, then the same one twice", inputs)
	}
	if inputs[1].UnfinishedMergeCommits != nil || !slices.Equal(inputs[2].UnfinishedMergeCommits, []string{kept}) {
		t.Errorf("the unfinished merge commits are %v and %v, want none and %s", inputs[1].UnfinishedMergeCommits, inputs[2].UnfinishedMergeCommits, kept)
	}
}

// TestARequestBeforeTheFirstSessionThatEndsTheRunStartsNone is a run whose base moved before
// it: qory merges the base, pushes its merge commit, and the answer to the request before the
// first session ends the run, which closes succeeded with no session.
func TestARequestBeforeTheFirstSessionThatEndsTheRunStartsNone(t *testing.T) {
	p, bodies := mergeRepo(t)
	base := moveMain(t, p, map[string]string{"base.txt": "base\n"})
	p.sessionZero = func(context.Context, []byte) ([]byte, error) { return []byte(`{"next":"end"}`), nil }
	joins := 0
	r := p.run(t, func(string) { joins++ }, numbered())
	r.wantsClose(t, event.StateSucceeded, 0)
	if joins != 0 || len(bodies()) != 0 {
		t.Errorf("%d joins and %d requests after a session, want none", joins, len(bodies()))
	}
	wants(t, r.out, "qory run: No session to run.\n")
	if got, want := hostSteps(r), []string{"merge succeeded 0", "push succeeded 0"}; !slices.Equal(got, want) {
		t.Errorf("the steps are %q, want %q", got, want)
	}
	if parents := parentsOf(t, p, p.branchHead(t)); !slices.Equal(parents, []string{p.first, base}) {
		t.Errorf("the branch's head has the parents %v, want %s %s", parents, p.first, base)
	}
}

// TestAnAnswerBeforeTheFirstSessionWithAnotherWorkflowRunsIt is a run whose answer to the
// request before the first session sets the workflow other, not the documents' hello:
// session 1 runs other, and its inputs.json has that workflow.
func TestAnAnswerBeforeTheFirstSessionWithAnotherWorkflowRunsIt(t *testing.T) {
	p, _ := sharedPushRepoWith(t, map[string]string{
		"modules/hello/skills/workflow-other/SKILL.md": "---\nname: workflow-other\ndescription: Say other.\n---\n\nSay other.\n",
	}, map[string]any{"other": map[string]any{"access": "write", "plan": "build-plan"}})
	p.noOutput = true
	p.sessionZero = func(context.Context, []byte) ([]byte, error) { return []byte(firstAnswer("other")), nil }
	var workflows []string
	p.mountsOf = func(spec session.SessionSpec) { workflows = append(workflows, mergeInputsOf(t, spec).Workflow.Name) }
	r := p.run(t, nil, numbered())
	r.wantsClose(t, event.StateSucceeded, 0)
	if !slices.Equal(workflows, []string{"other"}) {
		t.Errorf("the sessions ran %q, want other", workflows)
	}
	wants(t, r.out, "qory run: session 1 starts the workflow other on claude\n")
}

// TestBaseHeldMakesNoMerge is a run whose documents and whose answer before the first session
// set base_held, with a base that moved: no merge runs, the request before the first session
// has no base, and the request after session 1 has the draft version alone.
func TestBaseHeldMakesNoMerge(t *testing.T) {
	p, bodies := mergeRepo(t)
	change := p.change
	p.change = func(d map[string]any) {
		change(d)
		d["base_held"] = true
	}
	moveMain(t, p, map[string]string{"base.txt": "base\n"})
	p.sessionZero = func(context.Context, []byte) ([]byte, error) {
		var a map[string]any
		_ = json.Unmarshal([]byte(firstAnswer("hello")), &a)
		a["base_held"] = true
		b, err := json.Marshal(a)
		return b, err
	}
	var session string
	r := p.run(t, func(d string) {
		writeFile(t, filepath.Join(d, "first.txt"), "first\n")
		commitAll(t, d, "Add a first file")
		session = gitHead(t, d)
	}, numbered())
	r.wantsClose(t, event.StateSucceeded, 0)
	if got, want := hostSteps(r), []string{"commit succeeded 0", "push succeeded 0"}; !slices.Equal(got, want) {
		t.Errorf("the steps are %q, want %q", got, want)
	}
	var zero map[string]any
	if len(p.zeroBodies) != 1 || json.Unmarshal(p.zeroBodies[0], &zero) != nil || zero["base"] != nil || zero["base_version"] != nil {
		t.Errorf("the request before the first session is %v, want no base", zero)
	}
	got := bodies()
	if len(got) != 1 || got[0]["draft_version"] != session || got[0]["base"] != nil || got[0]["base_version"] != nil {
		t.Errorf("the requests are %v, want the draft %s alone", got, session)
	}
	if head := p.branchHead(t); head != session {
		t.Errorf("the branch is at %s, want the session's commit %s", head, session)
	}
}

// TestATargetThatIsNoRepositorySendsNoDraftFacts is a shared run of a target that is not a
// repository: neither request has draft_version, base or base_version, and no merge runs.
func TestATargetThatIsNoRepositorySendsNoDraftFacts(t *testing.T) {
	p, _ := replyRepo(t)
	change := p.change
	p.change = func(d map[string]any) {
		change(d)
		d["shared_run"] = true
	}
	var bodies []map[string]any
	p.nextSession = func(_ context.Context, body []byte) ([]byte, error) {
		var b map[string]any
		if err := json.Unmarshal(body, &b); err != nil {
			return nil, err
		}
		bodies = append(bodies, b)
		return []byte(`{"next":"end"}`), nil
	}
	r := p.run(t, nil, numbered())
	r.wantsClose(t, event.StateSucceeded, 0)
	var zero map[string]any
	if len(p.zeroBodies) != 1 || json.Unmarshal(p.zeroBodies[0], &zero) != nil {
		t.Fatalf("%d requests before the first session, want 1", len(p.zeroBodies))
	}
	for _, b := range append(bodies, zero) {
		for _, m := range []string{"draft_version", "base", "base_version"} {
			if _, ok := b[m]; ok {
				t.Errorf("the request %v has %s, want none", b, m)
			}
		}
	}
	if len(bodies) != 1 {
		t.Errorf("%d requests after a session, want 1", len(bodies))
	}
	if names := stepNames(r, event.StepMerge); len(names) != 0 {
		t.Errorf("the run has the merge steps %q, want none", names)
	}
}

// TestAFailedMergeKeepsThePushOfTheSession is a run whose base branch gets a history with no
// commit in common with the work branch during the session: the merge step fails, the push
// step after it still pushes the session's commit, stores the session's output and ends
// succeeded, and the run closes failed with repository_check_failed and the merge's fix, with
// no request.
func TestAFailedMergeKeepsThePushOfTheSession(t *testing.T) {
	p, bodies := mergeRepo(t)
	p.noOutput = false
	// The forge keeps the run's start commit on a branch, so the checkout of depth 1 can push.
	proxygittest.Git(t, p.bare, "branch", "keep", p.first)
	var session string
	r := p.run(t, func(d string) {
		writeFile(t, filepath.Join(d, "first.txt"), "first\n")
		commitAll(t, d, "Add a first file")
		session = gitHead(t, d)
		startsAnotherHistory(t, p)
	}, numbered())
	r.wantsReason(t, "repository_check_failed")
	if got := hostSteps(r); len(got) != 4 || !strings.HasPrefix(got[2], "merge failed") || got[3] != "push succeeded 0" {
		t.Errorf("the steps are %q, want the merge failed and the push succeeded\n%s", got, r.out)
	}
	wants(t, r.out, "Merge branch main into the work branch of repository ")
	if head := p.branchHead(t); head != session {
		t.Errorf("the branch is at %s, want the session's commit %s", head, session)
	}
	if len(bodies()) != 0 {
		t.Errorf("%d requests after the session, want none", len(bodies()))
	}
	if _, _, stored := p.api.counts(); stored != 1 {
		t.Errorf("%d versions stored, want the session's output", stored)
	}
}

// TestAPlantedMergeHeadStopsTheCommitOfAnOpenMerge is a run whose session 2, during a merge with
// a conflict, writes .git/MERGE_HEAD with a commit that is not the base's head: the commit
// step after it fails, no merge or push step follows it, and the run closes failed with
// repository_check_failed. The abort in the commit step leaves the planted file, which is no
// merge that qory started, and the history repository of the merges is gone.
func TestAPlantedMergeHeadStopsTheCommitOfAnOpenMerge(t *testing.T) {
	p, bodies := mergeRepo(t, laterAnswer(2, "claude", "example-provider-2", 30))
	histories := mergeHistories(t)
	joins := 0
	var dir string
	r := p.run(t, func(d string) {
		joins++
		dir = d
		if joins == 1 {
			writeFile(t, filepath.Join(d, "README.md"), "the session\n")
			commitAll(t, d, "Change the readme")
			moveMain(t, p, map[string]string{"README.md": "the base\n"})
			return
		}
		writeFile(t, filepath.Join(d, ".git", "MERGE_HEAD"), p.first+"\n")
	}, numbered())
	if len(r.closes) != 1 || r.closes[0].State != event.StateFailed {
		t.Errorf("the run closed with %+v, want failed", r.closes)
	}
	r.wantsReason(t, "repository_check_failed")
	got := hostSteps(r)
	if len(got) != 5 || !strings.HasPrefix(got[4], "commit failed") {
		t.Errorf("the steps are %q, want the failed commit step last\n%s", got, r.out)
	}
	wants(t, r.out, ".git/MERGE_HEAD has commit ")
	if data, err := os.ReadFile(filepath.Join(dir, ".git", "MERGE_HEAD")); err != nil || strings.TrimSpace(string(data)) != p.first {
		t.Errorf("MERGE_HEAD is %q, %v, want the planted %s", data, err, p.first)
	}
	if len(bodies()) != 1 {
		t.Errorf("%d requests after a session, want 1", len(bodies()))
	}
	histories.gone(t)
}

// TestAFaultMergesTheBaseAsAfterEverySession is a run whose session commits and leaves a fault
// file while the base branch moves: the merge of the base and the push follow the commit step,
// and the push step fails with the fault. A merge that stops on a conflict is aborted at the
// close, and the error of a merge that fails comes after the fault's lines: the session's
// commits are pushed in both.
func TestAFaultMergesTheBaseAsAfterEverySession(t *testing.T) {
	for name, c := range map[string]struct {
		base   func(t *testing.T, p *pushRepo)
		merge  string
		merged bool
		after  string
	}{
		"merged": {func(t *testing.T, p *pushRepo) { moveMain(t, p, map[string]string{"base.txt": "base\n"}) }, "merge succeeded 0", true, ""},
		"a conflict": {func(t *testing.T, p *pushRepo) {
			moveMain(t, p, map[string]string{"committed.txt": "the base\n"})
		}, "merge succeeded 0", false, ""},
		"a merge that fails": {startsAnotherHistory, "merge failed 1", false, "Merge branch main into the work branch of repository "},
	} {
		t.Run(name, func(t *testing.T) {
			p, bodies := mergeRepo(t)
			proxygittest.Git(t, p.bare, "branch", "keep", p.first)
			var dir string
			r := p.run(t, func(d string) {
				dir = d
				leavesFault(t, faultFile(faultReason))(d)
				c.base(t, p)
			}, numbered())
			r.wantsClose(t, event.StateFailed, 1)
			r.wantsReason(t, "harness_invalid")
			wantsFault(t, r, &session.Fault{Module: "core", From: "qory"})
			if got, want := hostSteps(r), []string{"merge succeeded 0", "commit succeeded 0", c.merge, "push failed 1"}; !slices.Equal(got, want) {
				t.Errorf("the steps are %q, want %q\n%s", got, want, r.out)
			}
			want := "qory run: " + faultLine + faultDid + "\n"
			if c.after != "" {
				want += "qory run: " + c.after
			}
			wants(t, r.log(), want)
			wants(t, r.out, want)
			head := p.branchHead(t)
			if head == "" {
				t.Fatalf("the forge has no branch\n%s", r.out)
			}
			if got := len(parentsOf(t, p, head)) == 2; got != c.merged {
				t.Errorf("the branch's head is a merge: %v, want %v", got, c.merged)
			}
			if got := proxygittest.Git(t, p.bare, "show", head+":left.txt"); got != "left" {
				t.Errorf("left.txt on the branch is %q", got)
			}
			if _, err := os.Stat(filepath.Join(dir, ".git", "MERGE_HEAD")); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("a merge is still in progress: %v", err)
			}
			if len(bodies()) != 0 {
				t.Errorf("%d requests after the session, want none", len(bodies()))
			}
		})
	}
}

// startsAnotherHistory replaces the branch main of p's forge with a history that has no commit
// in common with it.
func startsAnotherHistory(t *testing.T, p *pushRepo) {
	t.Helper()
	other := tempDir(t)
	proxygittest.Git(t, other, "init", "--quiet", "-b", "main")
	writeFile(t, filepath.Join(other, "other.txt"), "other\n")
	proxygittest.Git(t, other, "add", "-A")
	proxygittest.Git(t, other, "-c", "user.name=Base", "-c", "user.email=base@example.com", "commit", "--quiet", "-m", "Start another history")
	proxygittest.Git(t, other, "push", "--quiet", "--force", p.bare, "HEAD:main")
}

// TestARefusedCommitStepRunsNoMergeOrPush is a run whose session leaves a file with a key: the
// commit step, which commits and checks, fails, and no merge step or push step follows.
func TestARefusedCommitStepRunsNoMergeOrPush(t *testing.T) {
	p, _ := mergeRepo(t)
	r := p.run(t, func(d string) { writeFile(t, filepath.Join(d, "key.txt"), anthropicKey+"\n") }, numbered())
	if got := hostSteps(r); len(got) != 2 || got[0] != "merge succeeded 0" || !strings.HasPrefix(got[1], "commit failed") {
		t.Errorf("the steps are %q, want the merge before the session and one failed commit step\n%s", got, r.out)
	}
}

// TestAFailedRequestBeforeTheFirstSessionEndsTheRun is a run whose request before the first
// session is refused: no session joins, and the run closes failed with next_session_failed and
// the line of the request before the first session.
func TestAFailedRequestBeforeTheFirstSessionEndsTheRun(t *testing.T) {
	p, _ := mergeRepo(t)
	p.sessionZero = func(context.Context, []byte) ([]byte, error) {
		return nil, &accesskey.Refusal{Status: http.StatusNotFound, Code: "not_found", From: accesskey.FromApiary, Text: "Example text."}
	}
	joins := 0
	r := p.run(t, func(string) { joins++ }, numbered())
	r.wantsReason(t, "next_session_failed")
	if joins != 0 || cmd.ExitCode(r.err) != 1 {
		t.Errorf("%d joins, exit %d, want none and 1\n%s", joins, cmd.ExitCode(r.err), r.out)
	}
	wants(t, r.out, "qory run: The request before the first session failed.\n  Qory Apiary returned 404: Example text.\n")
}

// TestAMergeAfterAReviewJoinPushesQorysMergeCommitAlone is a run of three sessions whose base
// moves while session 2, a review join, runs: after the review join, a merge step merges the
// base, and a push step pushes qory's merge commit, whose parents are session 1's commit and
// the base's head. The request after session 2 has session 1's commit as the draft version,
// base merged and the base's head, and session 3 starts from the merge commit.
func TestAMergeAfterAReviewJoinPushesQorysMergeCommitAlone(t *testing.T) {
	var base string
	var mu sync.Mutex
	var bodies []map[string]any
	joined := 0
	var p *pushRepo
	r, _, p := reviewRunWith(t, reviewCfg{
		setup: func(q *pushRepo) {
			p = q
			asked := q.nextSession
			q.nextSession = func(ctx context.Context, body []byte) ([]byte, error) {
				var b map[string]any
				if err := json.Unmarshal(body, &b); err != nil {
					return nil, err
				}
				mu.Lock()
				bodies = append(bodies, b)
				mu.Unlock()
				return asked(ctx, body)
			}
		},
		joined: func(session.SessionSpec) {
			if joined++; joined == 2 {
				base = moveMain(t, p, map[string]string{"base.txt": "base\n"})
			}
		},
	}, answerFor(2, "review-changes"), answerFor(3, "hello"))
	r.wantsClose(t, event.StateSucceeded, 0)
	want := []string{"merge succeeded 0", "commit succeeded 0", "merge succeeded 0", "push succeeded 0", "merge succeeded 0", "push succeeded 0", "commit succeeded 0", "merge succeeded 0", "push succeeded 0"}
	if got := hostSteps(r); !slices.Equal(got, want) {
		t.Errorf("the steps are %q, want %q\n%s", got, want, r.out)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(bodies) != 3 {
		t.Fatalf("%d requests after a session, want 3", len(bodies))
	}
	first, after := bodies[0], bodies[1]
	if after["draft_version"] != first["draft_version"] || after["base"] != "merged" || after["base_version"] != base {
		t.Errorf("the request after session 2 is %v, want the draft %v, base merged at %s", after, first["draft_version"], base)
	}
	merge := strings.TrimSpace(proxygittest.Git(t, p.bare, "rev-list", "--merges", "-n", "1", p.branchHead(t)))
	if parents := parentsOf(t, p, merge); len(parents) != 2 || parents[0] != first["draft_version"] || parents[1] != base {
		t.Errorf("the merge commit %s has the parents %v, want %v %s", merge, parents, first["draft_version"], base)
	}
}

// TestAnAnswerBeforeTheFirstSessionKeepsTheRunsAccess is a write run whose answer before the
// first session names a read workflow with a review group: it starts no session and closes
// failed with run_documents_invalid and the line of the two accesses. A run whose documents'
// workflow only reads starts the write workflow of the answer, since a reading session does not
// set the run's level.
func TestAnAnswerBeforeTheFirstSessionKeepsTheRunsAccess(t *testing.T) {
	for _, c := range []struct {
		name, documents, answer, line string
	}{
		{"write, then read", "hello", "review-changes", "Workflow review-changes needs read access; the run has write; the code is used"},
		{"read, then write", "plain-read", "hello", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			p, _ := sharedPushRepoWith(t, reviewFiles, reviewWorkflows)
			p.noOutput = true
			change := p.change
			p.change = func(d map[string]any) {
				change(d)
				d["workflow"] = c.documents
			}
			p.sessionZero = func(context.Context, []byte) ([]byte, error) { return []byte(firstAnswer(c.answer)), nil }
			walledAsThisUser(t, nil)
			joined := false
			p.mountsOf = func(session.SessionSpec) { joined = true }
			r := p.run(t, func(string) {}, numbered())
			if c.line == "" {
				r.wantsClose(t, event.StateSucceeded, 0)
				if !joined {
					t.Errorf("no session joined\n%s", r.out)
				}
				return
			}
			r.wantsReason(t, "run_documents_invalid")
			if joined {
				t.Errorf("a session joined\n%s", r.out)
			}
			wants(t, r.out, c.line)
		})
	}
}

// held is answer, a next-session answer, with base_held true.
func held(t *testing.T, answer string) string {
	t.Helper()
	var a map[string]any
	if err := json.Unmarshal([]byte(answer), &a); err != nil {
		t.Fatal(err)
	}
	a["base_held"] = true
	b, err := json.Marshal(a)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// TestBaseHeldInTheDocumentsHoldsOnlyTheFirstMerge is a run whose documents set base_held and
// whose answer before the first session does not: no merge runs before the first session, and
// the merge after session 1 runs.
func TestBaseHeldInTheDocumentsHoldsOnlyTheFirstMerge(t *testing.T) {
	p, _ := mergeRepo(t)
	change := p.change
	p.change = func(d map[string]any) {
		change(d)
		d["base_held"] = true
	}
	r := p.run(t, func(d string) {
		writeFile(t, filepath.Join(d, "first.txt"), "first\n")
		commitAll(t, d, "Add a first file")
	}, numbered())
	r.wantsClose(t, event.StateSucceeded, 0)
	if got, want := hostSteps(r), []string{"commit succeeded 0", "merge succeeded 0", "push succeeded 0"}; !slices.Equal(got, want) {
		t.Errorf("the steps are %q, want %q\n%s", got, want, r.out)
	}
}

// TestBaseHeldInAnAnswerHoldsTheMergeOfOneSession is a run of two sessions whose answer before
// the first session sets base_held and whose answer after session 1 does not: the merge
// before the first session runs, none runs after session 1, and the merge after session 2
// runs.
func TestBaseHeldInAnAnswerHoldsTheMergeOfOneSession(t *testing.T) {
	p, _ := mergeRepo(t, laterAnswer(2, "claude", "example-provider-2", 30))
	p.sessionZero = func(context.Context, []byte) ([]byte, error) { return []byte(held(t, firstAnswer("hello"))), nil }
	joins := 0
	r := p.run(t, func(d string) {
		joins++
		writeFile(t, filepath.Join(d, "file"+strconv.Itoa(joins)+".txt"), "a file\n")
		commitAll(t, d, "Add a file")
	}, numbered())
	r.wantsClose(t, event.StateSucceeded, 0)
	want := []string{"merge succeeded 0", "commit succeeded 0", "push succeeded 0", "commit succeeded 0", "merge succeeded 0", "push succeeded 0"}
	if got := hostSteps(r); !slices.Equal(got, want) {
		t.Errorf("the steps are %q, want %q\n%s", got, want, r.out)
	}
}

// TestBaseHeldHoldsTheMergeAfterAReviewJoin is a run of three sessions whose answer that starts
// session 2, a review join, sets base_held: no merge runs after the review join, and the merge
// after session 3 runs.
func TestBaseHeldHoldsTheMergeAfterAReviewJoin(t *testing.T) {
	r, _, _ := reviewRun(t, nil, held(t, answerFor(2, "review-changes")), answerFor(3, "hello"))
	r.wantsClose(t, event.StateSucceeded, 0)
	want := []string{"merge succeeded 0", "commit succeeded 0", "merge succeeded 0", "push succeeded 0", "commit succeeded 0", "merge succeeded 0", "push succeeded 0"}
	if got := hostSteps(r); !slices.Equal(got, want) {
		t.Errorf("the steps are %q, want %q\n%s", got, want, r.out)
	}
}

// TestAMergeWhoseHostProxyDoesNotOpenEndsWithForgeUnreachable is a run whose host proxy does
// not open once session 2, a review join, joined: the merge step after it fails, and the run
// closes failed with forge_unreachable.
func TestAMergeWhoseHostProxyDoesNotOpenEndsWithForgeUnreachable(t *testing.T) {
	var mu sync.Mutex
	closed := false
	joined := 0
	r, _, _ := reviewRunWith(t, reviewCfg{
		setup: func(p *pushRepo) {
			p.proxyErr = func() error {
				mu.Lock()
				defer mu.Unlock()
				if closed {
					return errors.New("the host proxy is closed")
				}
				return nil
			}
		},
		joined: func(session.SessionSpec) {
			mu.Lock()
			defer mu.Unlock()
			if joined++; joined == 2 {
				closed = true
			}
		},
	}, answerFor(2, "review-changes"), answerFor(3, "hello"))
	r.wantsReason(t, "forge_unreachable")
	got := hostSteps(r)
	if len(got) == 0 || !strings.HasPrefix(got[len(got)-1], "merge failed") {
		t.Errorf("the steps are %q, want the merge step failed last\n%s", got, r.out)
	}
}

// TestAConflictBeforeTheFirstSession is a second run of a work item whose base changed the
// line that the first run changed: the merge before the first session stops on the conflict.
// When the answer ends the run, the close aborts the merge; when it starts session 1, that
// session sees MERGE_HEAD at the base's head and has merge_start in inputs.json.
func TestAConflictBeforeTheFirstSession(t *testing.T) {
	for _, ends := range []bool{true, false} {
		t.Run(map[bool]string{true: "the run ends", false: "session 1 starts"}[ends], func(t *testing.T) {
			p, _ := mergeRepo(t)
			first := p.run(t, func(d string) {
				writeFile(t, filepath.Join(d, "README.md"), "the session\n")
				commitAll(t, d, "Change the readme")
			}, numbered())
			first.wantsClose(t, event.StateSucceeded, 0)
			base := moveMain(t, p, map[string]string{"README.md": "the base\n"})
			p.again(t)
			p.zeroBodies = nil
			if ends {
				p.sessionZero = func(context.Context, []byte) ([]byte, error) { return []byte(`{"next":"end"}`), nil }
			}
			var inputs []mergeInputs
			p.mountsOf = func(spec session.SessionSpec) { inputs = append(inputs, mergeInputsOf(t, spec)) }
			var mergeHead string
			r := p.run(t, func(d string) {
				data, _ := os.ReadFile(filepath.Join(d, ".git", "MERGE_HEAD"))
				mergeHead = strings.TrimSpace(string(data))
			}, numbered())
			r.wantsClose(t, event.StateSucceeded, 0)
			var zero map[string]any
			if len(p.zeroBodies) != 1 || json.Unmarshal(p.zeroBodies[0], &zero) != nil || zero["base"] != "conflicted" || zero["base_version"] != base {
				t.Errorf("the request before the first session is %v, want base conflicted at %s", zero, base)
			}
			if ends {
				if _, err := os.Stat(filepath.Join(p.h.dir, ".git", "MERGE_HEAD")); !errors.Is(err, os.ErrNotExist) {
					t.Errorf("a merge is still in progress: %v", err)
				}
				return
			}
			if mergeHead != base {
				t.Errorf("session 1 has MERGE_HEAD %q, want %s", mergeHead, base)
			}
			if len(inputs) != 1 || inputs[0].MergeStart == "" {
				t.Errorf("session 1 has the merge inputs %+v, want merge_start", inputs)
			}
		})
	}
}

// TestAnAnswerBeforeTheFirstSessionWithTheSameWorkflowSetsSession1 is a run whose documents
// give 60 minutes and whose answer before the first session keeps their workflow and gives 30:
// session 1 runs with 30 minutes.
func TestAnAnswerBeforeTheFirstSessionWithTheSameWorkflowSetsSession1(t *testing.T) {
	p, _ := mergeRepo(t)
	change := p.change
	p.change = func(d map[string]any) {
		change(d)
		d["time_limit_minutes"] = 60
	}
	p.sessionZero = func(context.Context, []byte) ([]byte, error) { return []byte(firstAnswer("hello")), nil }
	var limits []time.Duration
	p.mountsOf = func(spec session.SessionSpec) { limits = append(limits, spec.Timeout) }
	r := p.run(t, func(string) {}, numbered())
	r.wantsClose(t, event.StateSucceeded, 0)
	if len(limits) != 1 || limits[0] != 30*time.Minute {
		t.Errorf("session 1 ran with the limits %v, want 30m", limits)
	}
}

// TestASignalDuringThePushAfterAReviewJoinLetsItLand is a run whose base moves while session
// 2, a review join, runs, and whose forge holds each push for 2 seconds: a signal during the
// push of qory's merge commit after the review join leaves the push its time after a signal,
// so the merge commit, with the base's head as a parent, reaches the branch.
func TestASignalDuringThePushAfterAReviewJoinLetsItLand(t *testing.T) {
	var base string
	joined := 0
	var p *pushRepo
	_, _, p = reviewRunWith(t, reviewCfg{
		setup: func(q *pushRepo) {
			p = q
			hook := filepath.Join(q.bare, "hooks", "pre-receive")
			writeFile(t, hook, "#!/bin/sh\nsleep 2\nexit 0\n")
			if err := os.Chmod(hook, 0o755); err != nil {
				t.Fatal(err)
			}
			pushes := 0
			q.pushStarted = func() {
				if pushes++; pushes == 2 {
					go func() {
						time.Sleep(500 * time.Millisecond)
						term(t)
					}()
				}
			}
		},
		joined: func(session.SessionSpec) {
			if joined++; joined == 2 {
				base = moveMain(t, p, map[string]string{"base.txt": "base\n"})
			}
		},
	}, answerFor(2, "review-changes"), answerFor(3, "hello"))
	merge := strings.TrimSpace(proxygittest.Git(t, p.bare, "rev-list", "--merges", "-n", "1", p.branchHead(t)))
	if parents := parentsOf(t, p, merge); len(parents) != 2 || parents[1] != base {
		t.Errorf("the branch's last merge commit %q has the parents %v, want the base %s", merge, parents, base)
	}
}
