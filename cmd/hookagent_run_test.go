package cmd_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/qoryai/forager/event"
	"github.com/qoryai/forager/session"
	"github.com/qoryai/integrations/contracts"

	"github.com/qoryai/qory/cmd"
	"github.com/qoryai/qory/internal/compose"
	"github.com/qoryai/qory/internal/hookrun"
)

// agentHookFiles are the files of a repository whose qory.yaml extends the stack in stack,
// whose workflow hello declares the end point after-hello, and whose module licence ships
// the agent licence-reviewer, which a review hook at after-hello runs.
func agentHookFiles(t *testing.T) map[string]string {
	t.Helper()
	hello := helloFiles(t)
	return map[string]string{
		"qory.yaml": suiteCommands + "apiVersion: qory.dev/v1alpha1\nharness:\n  extends: {path: stack}\n  target:\n    runtime: claude\n" +
			"  modules:\n    - name: licence\n      source: {path: modules/licence}\n" +
			"  hooks:\n    - {at: after-hello, kind: review, agent: licence-reviewer}\n",
		"stack/qory-stack.yaml": "apiVersion: qory.dev/v1alpha1\nname: software\nmodules:\n  - name: hello\n    source: {path: modules/hello}\n" +
			"workflows:\n  hello:\n    name: Hello\n    access: write\n" + helloPlan +
			"    hook_points:\n      after-hello: {at: end, kinds: [check, review]}\n" +
			"extending:\n  kinds: [agents]\n  hooks: {per_point: 3, per_workflow: 10, timeout: 10m}\n",
		"stack/modules/hello/qory-module.yaml":     hello["examples/hello/modules/hello/qory-module.yaml"] + helloScope,
		"stack/modules/hello/commands/hello.md":    hello["examples/hello/modules/hello/commands/hello.md"],
		"stack/modules/hello/process.yaml":         pullRequestProcess,
		"stack/modules/hello/" + helloScopeProgram: "#!/bin/sh\n",
		"modules/licence/qory-module.yaml":         "apiVersion: qory.dev/v1alpha1\nname: licence\n",
		"modules/licence/agents/licence-reviewer.md": "---\nname: licence-reviewer\ndescription: Reviews the licence of each new dependency.\n---\n\n" +
			"Review the licences.\n",
	}
}

// firstWrites is [writesAndCommits] for the first join alone: a hook's session writes nothing.
func firstWrites(t *testing.T) func(string) {
	t.Helper()
	writes, joins := writesAndCommits(t), 0
	return func(dir string) {
		if joins++; joins == 1 {
			writes(dir)
		}
	}
}

// hookSessionReport is qory.hook_session.report of the inputs.json in the home of spec, ""
// for a session that is no agent hook's.
func hookSessionReport(t *testing.T, spec session.SessionSpec) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(spec.HarnessHome, "inputs.json"))
	if err != nil {
		return ""
	}
	var in struct {
		Qory struct {
			HookSession *struct {
				Report string `json:"report"`
			} `json:"hook_session"`
		} `json:"qory"`
	}
	if err := json.Unmarshal(data, &in); err != nil || in.Qory.HookSession == nil {
		return ""
	}
	return in.Qory.HookSession.Report
}

// joinsOf records the spec of each join of p, with its report path for an agent hook's, and
// has the hook's agent write report, a report of licence-reviewer, there when it is not "".
type joinsOf struct {
	mu      sync.Mutex
	specs   []session.SessionSpec
	reports []string
}

func (j *joinsOf) watch(t *testing.T, p *pushRepo, report string) {
	t.Helper()
	p.mountsOf = func(spec session.SessionSpec) {
		path := hookSessionReport(t, spec)
		if path != "" && report != "" {
			if err := os.WriteFile(path, []byte(report), 0o600); err != nil {
				t.Errorf("the hook's report: %v", err)
			}
		}
		j.mu.Lock()
		defer j.mu.Unlock()
		j.specs = append(j.specs, spec)
		j.reports = append(j.reports, path)
	}
}

// greenReport is a report of licence-reviewer with no finding.
const greenReport = `{"reviewer":"licence-reviewer","findings":[]}`

// TestAnAgentHookRunsAsASessionWithItsHome is a write run whose session 1 has the agent hook
// licence-reviewer at its end: the hook joins after session 1, before the push step, from its
// home beside the inputs folder, with the agent and the run's model key, and no mount of
// session 1's home. Session 1's home is unchanged: it still has its workflow command. The
// pre-commit that session 1 wrote into .git/hooks is gone when the hook joins.
func TestAnAgentHookRunsAsASessionWithItsHome(t *testing.T) {
	p := newPushRepoWith(t, "write", agentHookFiles(t))
	var joins joinsOf
	joins.watch(t, p, greenReport)
	agentJoins := 0
	var left error
	r := p.run(t, func(dir string) {
		agentJoins++
		preCommit := filepath.Join(dir, ".git", "hooks", "pre-commit")
		if agentJoins == 1 {
			writesAndCommits(t)(dir)
			writeFile(t, preCommit, "#!/bin/sh\nexit 0\n")
			return
		}
		_, left = os.Lstat(preCommit)
	}, numbered())
	if agentJoins != 2 || !errors.Is(left, os.ErrNotExist) {
		t.Errorf("%d joins; at the hook's, the pre-commit of session 1: %v", agentJoins, left)
	}
	r.wantsClose(t, event.StateSucceeded, 0)
	if len(joins.specs) != 2 || joins.reports[0] != "" || joins.reports[1] == "" {
		t.Fatalf("%d joins with the reports %q, want session 1 and then the hook\n%s", len(joins.specs), joins.reports, r.out)
	}
	first, hook := joins.specs[0], joins.specs[1]
	// Session 1 reads the inputs folder, the value of --add-dir.
	in := ""
	if i := slices.Index(first.Args, "--add-dir"); i >= 0 && i+1 < len(first.Args) {
		in = first.Args[i+1]
	}
	if in == "" || filepath.Dir(hook.HarnessHome) != filepath.Dir(in) || filepath.Base(hook.HarnessHome) != "hook-home-1-0" {
		t.Errorf("the hook's home is %s, want hook-home-1-0 beside the inputs folder %q", hook.HarnessHome, in)
	}
	if !slices.Contains(hook.Args, "harness:licence-reviewer") || hook.ModelProviderCredentialName != first.ModelProviderCredentialName {
		t.Errorf("the hook's arguments %q and model key %q, want the agent and %q", hook.Args, hook.ModelProviderCredentialName, first.ModelProviderCredentialName)
	}
	// Session 1's outbox, step results, start artifacts and outputs are not the hook's to
	// write: the reports folder is its one writable mount.
	var writable []string
	for _, m := range hook.Mounts {
		if m.Path == first.HarnessHome {
			t.Errorf("the hook binds session 1's home %s", m.Path)
		}
		if !m.ReadOnly {
			writable = append(writable, m.Path)
		}
	}
	if len(writable) != 1 || filepath.Dir(joins.reports[1]) != writable[0] || !hook.WorkspaceReadOnly {
		t.Errorf("the hook's writable mounts %q, read-only workspace %v; want only the folder of %s", writable, hook.WorkspaceReadOnly, joins.reports[1])
	}
	if strings.Contains(strings.Join(hook.Args, " "), first.HarnessHome) || slices.ContainsFunc(hook.LaunchFixed, func(kv string) bool { return strings.Contains(kv, first.HarnessHome) }) {
		t.Errorf("the hook's launch %q, %q has session 1's home", hook.Args, hook.LaunchFixed)
	}
	if _, err := os.Stat(filepath.Join(first.HarnessHome, "claude", "plugin", "commands", "hello.md")); err != nil {
		t.Errorf("session 1's home: %v", err)
	}
	hookAt, push := -1, stepIndex(r.steps, event.StepPush)
	for i, e := range r.steps {
		if e.Type == "step_started" && e.Name == "hook licence-reviewer at after-hello" {
			hookAt = i
		}
	}
	if hookAt < 0 || push < 0 || hookAt > push {
		t.Errorf("the hook's step is event %d and the push step's %d, want the hook's first", hookAt, push)
	}
}

// TestAnAgentHookRunsOnCodex is the run of [TestAnAgentHookRunsAsASessionWithItsHome] on
// Codex, whose module hello has a PreToolUse hook, the harness's tool guard: the hook joins
// read-only with a new Codex home of its own, from the hook's home, whose config.toml has the
// agent's instructions and whose hooks.json has the guard, as session 1's Codex home has it,
// and the hook's prompt as its last argument. Both sessions start with
// --skip-git-repo-check once.
func TestAnAgentHookRunsOnCodex(t *testing.T) {
	files := agentHookFiles(t)
	files["qory.yaml"] = strings.Replace(files["qory.yaml"], "runtime: claude", "runtime: codex", 1)
	files["stack/modules/hello/skills/workflow-hello/SKILL.md"] = "---\nname: workflow-hello\ndescription: Say hello.\n---\n\nSay hello.\n"
	const guard = "guard-the-tools"
	files["stack/modules/hello/settings/codex/hooks.json"] = `{"hooks":{"PreToolUse":[{"hooks":[{"type":"command","command":"` + guard + `","timeout":30}]}]}}`
	p := newPushRepoWith(t, "write", files)
	p.change = func(d map[string]any) { d["run_settings"] = map[string]any{"runtime": "codex"} }
	var joins joinsOf
	var config []byte
	// hooks is the harness's hooks.json of each join's Codex home.
	var hooks []string
	joins.watch(t, p, greenReport)
	watch := p.mountsOf
	p.mountsOf = func(spec session.SessionSpec) {
		watch(spec)
		var found string
		for _, m := range spec.Mounts {
			if strings.HasSuffix(m.Target, "/config.toml") && strings.Contains(m.Path, "hook-codex-2") {
				config, _ = os.ReadFile(m.Path)
			}
			// The harness's hooks are in hooks.json of the folder bound at /etc/codex.
			if m.Target == "/etc/codex" {
				data, _ := os.ReadFile(filepath.Join(m.Path, "hooks.json"))
				found = string(data)
			}
		}
		hooks = append(hooks, found)
	}
	r := p.run(t, firstWrites(t), numbered())
	r.wantsClose(t, event.StateSucceeded, 0)
	if len(joins.specs) != 2 || joins.reports[1] == "" {
		t.Fatalf("%d joins with the reports %q, want session 1 and then the hook\n%s", len(joins.specs), joins.reports, r.out)
	}
	for i, spec := range joins.specs {
		if n := len(slices.DeleteFunc(slices.Clone(spec.Args), func(a string) bool { return a != "--skip-git-repo-check" })); n != 1 {
			t.Errorf("join %d has --skip-git-repo-check %d times, want once: %q", i+1, n, spec.Args)
		}
	}
	hook := joins.specs[1]
	if !hook.WorkspaceReadOnly || hook.Args[len(hook.Args)-1] != "Review the work in the checkout and write your report as reviewing-changes says." {
		t.Errorf("the hook's join: read-only %v, arguments %q", hook.WorkspaceReadOnly, hook.Args)
	}
	if !strings.Contains(string(config), "Review the licences.") {
		t.Errorf("the hook's config.toml:\n%s", config)
	}
	if len(hooks) != 2 || !strings.Contains(hooks[0], guard) || !strings.Contains(hooks[1], guard) {
		t.Errorf("the hooks.json of session 1's and the hook's Codex homes: %q", hooks)
	}
}

// TestAnAgentHookThatEndsTheRunEndsItWithNoPush is a write run whose agent hook after
// session 1 ends the run: a hook's session that paused at the model key limit closes the run
// paused with that code, one that the gateway closed the run in closes it as after such a
// session, and a join that failed closes it failed. In each, no push step runs, and only the
// failed join posts the hooks' verdict.
func TestAnAgentHookThatEndsTheRunEndsItWithNoPush(t *testing.T) {
	for name, c := range map[string]struct {
		hook   func() (*session.Result, error)
		state  string
		code   int
		posted int
	}{
		"paused": {func() (*session.Result, error) {
			return &session.Result{State: event.StatePaused, Reason: event.ReasonModelKeyLimit, ExitCode: 143}, nil
		}, event.StatePaused, 1, 0},
		"closed": {func() (*session.Result, error) {
			return &session.Result{State: event.StateCancelled, Reason: "stopped", RunClosed: true}, nil
		}, event.StateFailed, 1, 0},
		"join failed": {func() (*session.Result, error) { return nil, errors.New("the join failed") }, event.StateFailed, 1, 1},
	} {
		t.Run(name, func(t *testing.T) {
			p := newPushRepoWith(t, "write", agentHookFiles(t))
			verdicts := verdictAPI(p)
			joins := 0
			r := p.run(t, firstWrites(t), func() (*session.Result, error) {
				joins++
				if joins == 1 {
					return &session.Result{State: event.StateSucceeded, Session: 1}, nil
				}
				return c.hook()
			})
			if joins != 2 {
				t.Fatalf("%d joins, want session 1 and the hook\n%s", joins, r.out)
			}
			r.wantsClose(t, c.state, c.code)
			if c.state == event.StatePaused {
				r.wantsReason(t, event.ReasonModelKeyLimit)
			}
			if name, _ := r.step(); name != "" {
				t.Errorf("a push step %q\n%s", name, r.out)
			}
			if len(*verdicts) != c.posted {
				t.Errorf("posted %q, want %d verdicts", *verdicts, c.posted)
			}
			if strings.Contains(r.out, "stopped while the hooks ran") {
				t.Errorf("the lines:\n%s", r.out)
			}
		})
	}
}

// TestARedAgentHookOfAReviewJoinKeepsItsRoundFromPassing is a run whose review session has
// a required agent hook at its end, red since the review join's compose made no home for its
// agent, and whose reviewer leaves a report with no finding: qory raises the hook's blocking
// finding by hook-<index>-run, the hooks of a review join send no verdict, and the round
// sends changes-requested with no points, since the finding is open.
func TestARedAgentHookOfAReviewJoinKeepsItsRoundFromPassing(t *testing.T) {
	hook := compose.Hook{
		Workflow: "review-changes", At: "after-review-changes", PointAt: hookrun.PointEnd, Kind: "review",
		Name: "licence-reviewer", Agent: "licence-reviewer", Required: true, TimeoutSeconds: 60,
	}
	t.Cleanup(cmd.SetReadHooks(func(string) ([]compose.Hook, error) { return []compose.Hook{hook}, nil }))
	l := &ledger{}
	post := keepsHookRaises(l, hook.Index)
	cfg := reviewCfg{findings: l.get, postFindings: post, review: func(_ *pushRepo, seen *reviewSeen) {
		writeReport(t, seen, "code-reviewer", `{"reviewer":"code-reviewer","findings":[]}`)
	}, beforeRun: func(p *pushRepo) {
		// A verdict that the run posts is the run's newest version of it, as Qory Apiary has it.
		other := p.api.other
		p.api.other = func(w http.ResponseWriter, r *http.Request) bool {
			if r.Method != http.MethodPost || !strings.HasSuffix(r.URL.Path, "/verdict") {
				return other(w, r)
			}
			body, _ := io.ReadAll(r.Body)
			r.Body = io.NopCloser(bytes.NewReader(body))
			handled := other(w, r)
			p.api.files = append(p.api.files, body)
			p.api.kinds = append(p.api.kinds, storedKind{"verdict", "main", "verdict.json", p.api.runID})
			return handled
		}
	}}
	r, _, p := reviewRunWith(t, cfg, answerFor(2, "review-changes"))
	r.wantsClose(t, event.StateSucceeded, 0)
	var raised []string
	for _, e := range l.events() {
		if e.Kind == "raise" && (e.By == hookrun.Reviewer(hook.Index) || e.By == hookrun.RunName(hook.Index)) {
			raised = append(raised, e.By+" "+e.Severity+" "+e.Point)
		}
	}
	if len(raised) != 1 || !strings.HasPrefix(raised[0], hookrun.RunName(hook.Index)+" blocking ") || !strings.Contains(raised[0], "licence-reviewer") {
		t.Errorf("the hook's raises are %q, want one blocking raise that names licence-reviewer", raised)
	}
	// The hooks of a review join send no verdict, so qory prints no hooks' verdict line.
	for line := range strings.Lines(r.out) {
		if strings.Contains(line, "posted the verdict") && strings.Contains(line, "hooks") {
			t.Errorf("the hooks of the review join sent a verdict: %q", line)
		}
	}
	if got := roundVerdicts(t, p); len(got) != 1 || got[0] != `{"verdict":"changes-requested"}` {
		t.Errorf("the verdicts sent after the suite's are %q, want the round's changes-requested with no points alone\n%s", got, r.out)
	}
}

// TestARedAgentHookOfASessionThatDoesNotJudgeIsCountedByTheReview is a run of hello, whose
// workflow has judges: false, with the agent hook code-reviewer at its end, then a review
// join. The work item has the hook's open finding f30 from before, and another hook's f31:
// the hook's session gets f30 alone in qory.hook_session.previous_findings.
//   - A report that repeats f30 by id and has a new blocking and a new non-blocking finding:
//     the hook repeats f30 and raises both new ones by hook-0.
//   - A report that repeats f31 is not in the review form: the hook is red, and qory raises
//     its own blocking finding by hook-0-run.
//
// Either way qory sends no verdict for the hooks and prints no line of one, and the review's
// round counts the open blocking finding and sends changes-requested.
func TestARedAgentHookOfASessionThatDoesNotJudgeIsCountedByTheReview(t *testing.T) {
	const finding = `{"severity":"blocking","quote":"s1","problem":"p","fix":"f","proof":"failing check: c","point":"The file s1.txt is empty."},` +
		`{"severity":"non-blocking","quote":"s1","problem":"p","fix":"f","proof":"broken rule: r","point":"The file s1.txt has no title."}]}`
	repeats := func(id string) string {
		return `{"reviewer":"code-reviewer","findings":[` +
			`{"id":"` + id + `","severity":"blocking","quote":"s0","problem":"p","fix":"f","proof":"failing check: c","point":"The file s0.txt is empty."},` + finding
	}
	for _, c := range []struct {
		name, report string
		// by is who raises, raised what, repeated the id that the hook repeats, "" for none,
		// and line the start of the hook's line.
		by, line, repeated string
		raised             []string
	}{
		{"a report that repeats f30", repeats("f30"), hookrun.Reviewer(0), "the hook code-reviewer is red: its report has a blocking finding", "f30",
			[]string{"blocking The file s1.txt is empty.", "non-blocking The file s1.txt has no title."}},
		{"a report that repeats f31", repeats("f31"), hookrun.RunName(0), "the hook code-reviewer is red: its report is not in the review form", "",
			[]string{"blocking The hook code-reviewer failed: its report is not in the review form"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			l, r, p, previous := runDoesNotJudge(t, c.report)
			if !slices.Equal(previous, []string{"f30"}) {
				t.Errorf("the hook's previous_findings has %q, want f30 alone", previous)
			}
			var raised []string
			repeated := ""
			for _, e := range l.events() {
				switch {
				case e.Kind == "raise" && (e.By == hookrun.Reviewer(0) || e.By == hookrun.RunName(0)):
					if e.By != c.by {
						t.Errorf("a raise by %s, want %s", e.By, c.by)
					}
					raised = append(raised, e.Severity+" "+e.Point)
				case e.Kind == "repeat" && e.By == hookrun.Reviewer(0):
					repeated = e.ID
				}
			}
			if repeated != c.repeated {
				t.Errorf("the hook repeated %q, want %q: %+v", repeated, c.repeated, l.events())
			}
			if len(raised) != len(c.raised) || !strings.HasPrefix(raised[0], c.raised[0]) || len(raised) > 1 && raised[1] != c.raised[1] {
				t.Errorf("the hook's raises are %q, want %q", raised, c.raised)
			}
			if !strings.Contains(r.out, c.line) {
				t.Errorf("the run's lines have no %q\n%s", c.line, r.out)
			}
			for line := range strings.Lines(r.out) {
				if strings.Contains(line, "posted the verdict") && strings.Contains(line, "hooks") {
					t.Errorf("the hooks of a session that does not judge sent a verdict: %q", line)
				}
			}
			if len(p.api.verdicts) != 1 || p.api.verdicts[0] != `{"verdict":"changes-requested"}` {
				t.Errorf("the verdicts are %q, want the round's changes-requested alone\n%s", p.api.verdicts, r.out)
			}
		})
	}
}

// runDoesNotJudge is the run of [TestARedAgentHookOfASessionThatDoesNotJudgeIsCountedByTheReview]
// whose hook writes report. It returns the ledger, the run, its repository and the ids of the
// hook's previous_findings.
func runDoesNotJudge(t *testing.T, report string) (*ledger, pushed, *pushRepo, []string) {
	t.Helper()
	// The hook is in the checkout's qory.yaml, on the stack loop/ of the repository: a harness
	// of the documents has no hooks.
	files := map[string]string{
		"qory.yaml": suiteCommands + "apiVersion: qory.dev/v1alpha1\nharness:\n  extends: {path: loop}\n  target:\n    runtime: claude\n" +
			"  hooks:\n    - {at: after-hello, kind: review, agent: code-reviewer}\n",
		"loop/qory-stack.yaml": "apiVersion: qory.dev/v1alpha1\nname: loop\nextending:\n  hooks: {per_point: 3, per_workflow: 10, timeout: 10m}\n" +
			"modules:\n  - name: hello\n    source: {path: modules/hello}\n" +
			loopWorkflows(doesNotJudge+"    hook_points:\n      after-hello: {at: end, kinds: [review]}\n"),
		"loop/modules/hello/process.yaml":         pullRequestProcess,
		"loop/modules/hello/" + helloScopeProgram: "#!/bin/sh\n",
		"loop/modules/hello/commands/hello.md":    helloFiles(t)["examples/hello/modules/hello/commands/hello.md"],
	}
	for name, content := range reviewFiles {
		files["loop/"+name] = content
	}
	l := &ledger{}
	earlier := func(id, by string) contracts.Finding {
		f := reviewerFinding(id)
		f.Source = contracts.FindingSource{Kind: "hook", Name: by}
		f.Events[0].Actor.Name = by
		return f
	}
	l.got.Findings = []contracts.Finding{earlier("f30", hookrun.Reviewer(0)), earlier("f31", hookrun.Reviewer(1))}
	hookReports := 0
	var previous []string
	cfg := reviewCfg{green: true, writes: []int{1}, files: files, findings: l.get, postFindings: keepsHookRaises(l, 0),
		setup: func(p *pushRepo) {
			change := p.change
			p.change = func(d map[string]any) {
				change(d)
				delete(d, "harness")
			}
		},
		joined: func(spec session.SessionSpec) {
			if path := hookSessionReport(t, spec); path != "" {
				hookReports++
				previous = previousIDs(t, spec)
				if err := os.WriteFile(path, []byte(report), 0o600); err != nil {
					t.Errorf("the hook's report: %v", err)
				}
			}
		},
		review: func(_ *pushRepo, seen *reviewSeen) {
			writeReport(t, seen, "code-reviewer", `{"reviewer":"code-reviewer","findings":[]}`)
		}}
	r, _, p := reviewRunWith(t, cfg, answerFor(3, "review-changes"))
	r.wantsClose(t, event.StateSucceeded, 0)
	if hookReports != 1 {
		t.Fatalf("%d joins of the hook, want 1\n%s", hookReports, r.out)
	}
	return l, r, p, previous
}

// previousIDs is the ids in the file of qory.hook_session.previous_findings of the
// inputs.json in the home of spec, nil when it has none.
func previousIDs(t *testing.T, spec session.SessionSpec) []string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(spec.HarnessHome, "inputs.json"))
	if err != nil {
		t.Fatal(err)
	}
	var in struct {
		Qory struct {
			HookSession struct {
				PreviousFindings string `json:"previous_findings"`
			} `json:"hook_session"`
		} `json:"qory"`
	}
	if err := json.Unmarshal(data, &in); err != nil {
		t.Fatal(err)
	}
	if in.Qory.HookSession.PreviousFindings == "" {
		return nil
	}
	if data, err = os.ReadFile(in.Qory.HookSession.PreviousFindings); err != nil {
		t.Fatal(err)
	}
	var file struct {
		Findings []struct {
			ID string `json:"id"`
		} `json:"findings"`
	}
	if err := json.Unmarshal(data, &file); err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, f := range file.Findings {
		ids = append(ids, f.ID)
	}
	return ids
}

// keepsHookRaises is the POST of the findings of l in which each blocking raise by the
// hook at index, by hook-<index> or hook-<index>-run, stays open, as in Qory Apiary: the
// answer of its post, and the later answers and GETs of the findings, count it.
func keepsHookRaises(l *ledger, index int) func(ctx context.Context, body []byte) ([]byte, error) {
	return func(ctx context.Context, body []byte) ([]byte, error) {
		var sent contracts.FindingsPost
		if err := json.Unmarshal(body, &sent); err != nil {
			return nil, err
		}
		raised := func(e contracts.FindingsPostEvent) bool {
			return e.Kind == "raise" && (e.By == hookrun.Reviewer(index) || e.By == hookrun.RunName(index)) && e.Severity == "blocking"
		}
		l.mu.Lock()
		for _, e := range sent.Events {
			if raised(e) {
				l.open++
			}
		}
		l.mu.Unlock()
		out, err := l.post(ctx, body)
		if err != nil {
			return out, err
		}
		var answer contracts.FindingsPostAnswer
		if err := json.Unmarshal(out, &answer); err != nil {
			return nil, err
		}
		l.mu.Lock()
		defer l.mu.Unlock()
		for _, e := range sent.Events {
			if !raised(e) {
				continue
			}
			for _, c := range answer.Created {
				if c.Ref == e.Ref {
					l.got.Findings = append(l.got.Findings, contracts.Finding{ID: c.ID, Target: *e.Target, Stage: e.Stage, Source: *e.Source,
						Severity: e.Severity, Place: *e.Place, Point: e.Point, Problem: e.Problem, Fix: e.Fix, Proof: e.Proof, State: "open",
						Events: []contracts.FindingEvent{{Kind: "raised", Round: 1, Stage: e.Stage, Actor: contracts.FindingActor{Kind: "qory", Name: e.By}}}})
				}
			}
		}
		return out, nil
	}
}

// sessionOf is the member session of a next-session request.
func sessionOf(t *testing.T, body []byte) int {
	t.Helper()
	var req struct {
		Session int `json:"session"`
	}
	if err := json.Unmarshal(body, &req); err != nil {
		t.Fatal(err)
	}
	return req.Session
}

// TestAnAgentHookTakesTheNextSessionNumber is a shared run of two sessions of hello, each with
// the agent hook licence-reviewer at its end, whose gateway numbers its joins from 1: the hook
// after session 1 is session 2, and the next session of hello joins as session 3, as qory
// predicts. A next-session request is sent for session 1 and for session 3 alone, each once
// the hook after it ended, and the hook has the model key of the session before it.
func TestAnAgentHookTakesTheNextSessionNumber(t *testing.T) {
	p := newPushRepoWith(t, "write", agentHookFiles(t))
	p.change = func(d map[string]any) { d["shared_run"] = true }
	var joins joinsOf
	joins.watch(t, p, greenReport)
	var requests, joinsAtRequest []int
	p.nextSession = func(_ context.Context, body []byte) ([]byte, error) {
		joins.mu.Lock()
		defer joins.mu.Unlock()
		requests = append(requests, sessionOf(t, body))
		joinsAtRequest = append(joinsAtRequest, len(joins.specs))
		if len(requests) == 1 {
			return []byte(laterAnswer(3, "claude", "example-provider-2", 30)), nil
		}
		return []byte(`{"next":"end"}`), nil
	}
	// Each join commits a file of its own: a later session has work of its own to push.
	commits := 0
	r := p.run(t, func(dir string) {
		commits++
		writeFile(t, filepath.Join(dir, fmt.Sprintf("join-%d.txt", commits)), "joined\n")
		commitAll(t, dir, "Add a file")
	}, numbered())
	r.wantsClose(t, event.StateSucceeded, 0)
	if !slices.Equal(requests, []int{1, 3}) || !slices.Equal(joinsAtRequest, []int{2, 4}) {
		t.Fatalf("requests for the sessions %v after %v joins, want 1 after 2 joins and 3 after 4\n%s", requests, joinsAtRequest, r.out)
	}
	for i, want := range []bool{false, true, false, true} {
		if (joins.reports[i] != "") != want {
			t.Errorf("join %d has the report %q", i+1, joins.reports[i])
		}
	}
	for _, i := range []int{1, 3} {
		if got, want := joins.specs[i].ModelProviderCredentialName, joins.specs[i-1].ModelProviderCredentialName; got != want {
			t.Errorf("the hook of join %d has the model key %q, want %q", i+1, got, want)
		}
	}
	if joins.specs[0].ModelProviderCredentialName == joins.specs[2].ModelProviderCredentialName {
		t.Errorf("sessions 1 and 3 have one model key, %q", joins.specs[0].ModelProviderCredentialName)
	}
}

// TestASessionTheGatewayNumberedOtherwiseEndsTheRunBeforeItsHook is a shared run whose
// gateway numbers session 1 as 2, or session 3 as 5: the run ends failed with qory's line,
// and the agent hook after that session does not join.
func TestASessionTheGatewayNumberedOtherwiseEndsTheRunBeforeItsHook(t *testing.T) {
	for name, c := range map[string]struct{ at, gateway, joins int }{
		"session 1": {1, 2, 1},
		"session 3": {3, 5, 3},
	} {
		t.Run(name, func(t *testing.T) {
			p := newPushRepoWith(t, "write", agentHookFiles(t))
			p.change = func(d map[string]any) { d["shared_run"] = true }
			var joins joinsOf
			joins.watch(t, p, greenReport)
			p.nextSession = func(context.Context, []byte) ([]byte, error) {
				return []byte(laterAnswer(3, "claude", "example-provider-2", 30)), nil
			}
			n := 0
			r := p.run(t, func(dir string) {
				writeFile(t, filepath.Join(dir, fmt.Sprintf("join-%d.txt", len(joins.specs))), "joined\n")
				commitAll(t, dir, "Add a file")
			}, func() (*session.Result, error) {
				n++
				if n == c.at {
					return &session.Result{State: event.StateSucceeded, Session: c.gateway}, nil
				}
				return &session.Result{State: event.StateSucceeded, Session: n}, nil
			})
			if len(joins.specs) != c.joins {
				t.Errorf("%d joins, want %d\n%s", len(joins.specs), c.joins, r.out)
			}
			r.wantsClose(t, event.StateFailed, 1)
			wants(t, r.out, fmt.Sprintf("The gateway numbered the session %d, and qory served session %d on its route", c.gateway, c.at))
		})
	}
}

// TestAnAgentHookGetsNoVariableOfTheServer is a shared run whose server sets DEPLOY_TOKEN for
// session 3, which has the model key example-provider-2, and overrides NPM_TOKEN of the run:
// the agent hook after session 3 denies both by name, and not every variable, and gets
// session 3's model key.
func TestAnAgentHookGetsNoVariableOfTheServer(t *testing.T) {
	p := newPushRepoWith(t, "write", agentHookFiles(t))
	p.change = func(d map[string]any) { d["shared_run"] = true }
	asked := 0
	p.nextSession = func(context.Context, []byte) ([]byte, error) {
		asked++
		if asked == 1 {
			return []byte(laterAnswer(3, "claude", "example-provider-2", 30)), nil
		}
		return []byte(`{"next":"end"}`), nil
	}
	var joins joinsOf
	joins.watch(t, p, greenReport)
	watch := p.mountsOf
	p.mountsOf = func(spec session.SessionSpec) {
		watch(spec)
		if len(joins.specs) == 3 && spec.OnVariables != nil {
			spec.OnVariables(session.Applied{
				{Name: "DEPLOY_TOKEN", From: session.FromApiary},
				{Name: "NPM_TOKEN", From: session.FromRun, Lost: []session.Loss{{From: session.FromApiary, Why: session.WhyOverridden}}},
				{Name: "LANG", From: session.FromMachine},
			})
		}
	}
	commits := 0
	r := p.run(t, func(dir string) {
		commits++
		writeFile(t, filepath.Join(dir, fmt.Sprintf("join-%d.txt", commits)), "joined\n")
		commitAll(t, dir, "Add a file")
	}, numbered())
	r.wantsClose(t, event.StateSucceeded, 0)
	if len(joins.specs) != 4 {
		t.Fatalf("%d joins, want sessions 1 and 3 and their hooks\n%s", len(joins.specs), r.out)
	}
	session3, hook := joins.specs[2], joins.specs[3]
	if !slices.Equal(hook.Variables.Deny, []string{"DEPLOY_TOKEN", "NPM_TOKEN"}) {
		t.Errorf("the hook denies %q, want the server's variables by name", hook.Variables.Deny)
	}
	if len(session3.Variables.Deny) != 0 {
		t.Errorf("session 3 denies %q", session3.Variables.Deny)
	}
	if hook.ModelProviderCredentialName != "example-provider-2" {
		t.Errorf("the hook's model key %q, want session 3's, example-provider-2", hook.ModelProviderCredentialName)
	}
}
