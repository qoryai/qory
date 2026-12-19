package cmd

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/qoryai/forager/event"
	"github.com/qoryai/forager/session"
	"github.com/qoryai/forager/wall"

	"github.com/qoryai/qory/internal/compose"
	"github.com/qoryai/qory/internal/config"
	"github.com/qoryai/qory/internal/hookrun"
	"github.com/qoryai/qory/internal/render"
)

// agentHook is a required review hook at after-review-round, the end of review-changes, that
// runs the agent licence-reviewer.
func agentHook(index int) compose.Hook {
	return compose.Hook{
		Workflow: "review-changes", At: "after-review-round", PointAt: hookrun.PointEnd, Kind: "review",
		Name: "licence-reviewer", Agent: "licence-reviewer", Required: true, TimeoutSeconds: 600, Index: index,
	}
}

// agentJoin is one join of an agent hook's session in a [hookCase]: its spec, and the
// inputs of the hook's home with the path of its report and of its notes.
type agentJoin struct {
	spec          session.SessionSpec
	report, notes string
}

// withAgents gives the case's session what its agent hooks need, as run.go gives it: a home
// for each agent hook of hooks, the session that joins next numbered 2, the copy of
// .git/hooks taken now, and a spec from [hookJoinSpec] for a walled Claude Code run whose
// session home is bound read-only. Each join runs join, after the case records it. It
// returns the joins so far.
func (c *hookCase) withAgents(t *testing.T, join func(agentJoin) (*session.Result, error), hooks ...compose.Hook) *[]agentJoin {
	t.Helper()
	var joins []agentJoin
	next := 2
	sessionHome := t.TempDir()
	var homes []hookHome
	for _, h := range hooks {
		homes = append(homes, hookHome{hook: h, dir: t.TempDir()})
	}
	reports, notes := map[string]string{}, map[string]string{}
	c.setup.agents = &hookAgents{
		homes: homes, next: &next, route: newQoryRoute(), checks: &runPushChecks{}, under: t.TempDir(),
		gitHooks: takeGitHooks(c.checkout, c.setup.run.Dir()),
		inputs: func(home hookHome, report, path, _ string) error {
			reports[home.dir], notes[home.dir] = report, path
			return nil
		},
		spec: func(home hookHome, dir string, number int, limit time.Duration) (session.SessionSpec, func(), error) {
			base := runSpec{setupWhere: config.SetupOutside}
			base.Wall = &wall.Docker{}
			base.Dir = c.checkout
			base.Mounts = []wall.Mount{{Path: c.checkout}, {Path: sessionHome, ReadOnly: true}}
			base.ModelProviderCredentialName = "key-of-session-1"
			base.Variables.Run = []string{"FORGE_TOKEN=x"}
			base.After = []string{"after.sh"}
			s, err := hookJoinSpec(hookSpecParts{
				spec: base, home: sessionHome, root: c.checkout, workflow: "review-changes", runtime: "claude",
				launch: render.Launch{Command: "claude", HarnessHome: home.dir}, args: []string{"--agent", "harness:" + home.hook.Agent, "-p", hookPrompt},
				deny: serverVariableNames(session.Applied{
					{Name: "DEPLOY_TOKEN", From: session.FromApiary},
					{Name: "LOG_LEVEL", From: session.FromRun},
					{Name: "REGISTRY_TOKEN", From: session.FromRun, Lost: []session.Loss{{From: session.FromApiary, Why: session.WhyOverridden}}},
					{Name: "SIGNING_KEY", From: session.FromSecret},
					{Name: "TLS_KEY", From: session.FromFixed, Lost: []session.Loss{{From: session.FromSecret, Why: session.WhyFixed}}},
				}),
			}, home, limit)
			if err != nil {
				return session.SessionSpec{}, func() {}, err
			}
			s.Mounts = append(s.Mounts, wall.Mount{Path: dir})
			return s.SessionSpec, func() {}, nil
		},
		join: func(_ context.Context, s session.SessionSpec) (*session.Result, error) {
			j := agentJoin{spec: s, report: reports[s.HarnessHome], notes: notes[s.HarnessHome]}
			joins = append(joins, j)
			return join(j)
		},
	}
	return &joins
}

// TestAnAgentHookJoinsReadOnlyWithTheSessionsModelKey: an agent hook at the end of a session
// joins as a session of its own, numbered 2, with its home and its prompt, the checkout and the
// workspace read-only, the model key of session 1, no variable of the run, no variable or
// session secret of the server and no After command. Its reports folder is the one
// writable mount, outside the checkout, and the hook's inputs have the path of its report
// there. The session's home is not bound.
func TestAnAgentHookJoinsReadOnlyWithTheSessionsModelKey(t *testing.T) {
	hc := newHookCase(t, nil, agentHook(0))
	joins := hc.withAgents(t, writesReport(t, `{"reviewer":"licence-reviewer","findings":[]}`), agentHook(0))
	hc.end(t, hc.open(t))
	if len(*joins) != 1 {
		t.Fatalf("%d joins, want 1", len(*joins))
	}
	j := (*joins)[0]
	s := j.spec
	if !s.WorkspaceReadOnly || !slices.Contains(s.Args, "--tools") || !slices.Contains(s.Args, "harness:licence-reviewer") || !slices.Contains(s.Args, hookPrompt) {
		t.Errorf("the hook's join %+v, want a read-only workspace, the guard's tools, the agent and the prompt", s)
	}
	var writable []string
	for _, m := range s.Mounts {
		if !m.ReadOnly {
			writable = append(writable, m.Path)
		}
	}
	under := hc.setup.agents.under
	if len(writable) != 1 || writable[0] != filepath.Join(under, "review-reports-2") || strings.HasPrefix(writable[0], hc.checkout) {
		t.Errorf("the writable mounts %q, want only the reports folder of session 2 in %s", writable, under)
	}
	if !slices.Contains(s.Mounts, wall.Mount{Path: hc.checkout, ReadOnly: true}) || !slices.Contains(s.Mounts, wall.Mount{Path: s.HarnessHome, ReadOnly: true}) {
		t.Errorf("the mounts %+v, want the checkout and the hook's home read-only", s.Mounts)
	}
	if len(s.Mounts) != 3 {
		t.Errorf("the mounts %+v, want no mount of the session's home", s.Mounts)
	}
	if j.report != filepath.Join(under, "review-reports-2", "licence-reviewer.json") {
		t.Errorf("the hook's report is %q", j.report)
	}
	if s.ModelProviderCredentialName != "key-of-session-1" || len(s.Variables.Run) != 0 || s.After != nil || s.Timeout != 600*time.Second {
		t.Errorf("the join's model key %q, variables %q, After %q and limit %v", s.ModelProviderCredentialName, s.Variables.Run, s.After, s.Timeout)
	}
	// Each of the server's variables and session secrets is denied by its name, so the
	// launch's defaults stay.
	if !slices.Equal(s.Variables.Deny, []string{"DEPLOY_TOKEN", "REGISTRY_TOKEN", "SIGNING_KEY", "TLS_KEY"}) {
		t.Errorf("the join denies %q, want the server's variables and session secrets", s.Variables.Deny)
	}
	if next := *hc.setup.agents.next; next != 3 {
		t.Errorf("the session that joins next is %d, want 3", next)
	}
	if r := hc.records(t); len(r) != 1 || r[0].Verdict != hookrun.Green || r[0].Reviewer != "hook-0" || r[0].Session != 2 || r[0].Report != j.report {
		t.Errorf("records %+v", r)
	}
}

// TestAnAgentHooksChangeToTheCheckoutIsRestored: a join that writes into the checkout, as no
// read-only workspace lets it, leaves the checkout as the snapshot had it.
func TestAnAgentHooksChangeToTheCheckoutIsRestored(t *testing.T) {
	hc := newHookCase(t, map[string]string{"main.go": "package main\n"}, agentHook(0))
	hc.withAgents(t, func(agentJoin) (*session.Result, error) {
		hookFile(t, hc.checkout, "main.go", "package other\n")
		hookFile(t, hc.checkout, "new.go", "package main\n")
		return &session.Result{State: event.StateSucceeded}, nil
	}, agentHook(0))
	hc.end(t, hc.open(t))
	if got := hookGit(t, hc.checkout, "status", "--porcelain"); got != "" {
		t.Errorf("git status after the hook:\n%s", got)
	}
}

// TestAnAgentHookPastItsLimitIsRed: a hook with a timeout of 1 second joins with that limit,
// and a session that ran past it makes the hook red, with qory's finding.
func TestAnAgentHookPastItsLimitIsRed(t *testing.T) {
	hook := agentHook(0)
	hook.TimeoutSeconds = 1
	hc := newHookCase(t, nil, hook)
	joins := hc.withAgents(t, func(agentJoin) (*session.Result, error) {
		return &session.Result{State: event.StateCancelled, Reason: event.ReasonTimeout, TimedOut: true}, nil
	}, hook)
	hc.end(t, hc.open(t))
	if len(*joins) != 1 || (*joins)[0].spec.Timeout != time.Second {
		t.Fatalf("the joins %+v, want one with a limit of 1s", *joins)
	}
	r := hc.records(t)
	if len(r) != 1 || r[0].Verdict != hookrun.Red || r[0].Cause != "its session failed" || r[0].Findings[0].Fix != "Run another round." {
		t.Fatalf("records %+v", r)
	}
	if !strings.Contains(hc.logged(), "qory run: the hook licence-reviewer is red: its session failed\n") {
		t.Errorf("the lines:\n%s", hc.logged())
	}
	if posted := hc.api.verdicts(); len(posted) != 1 || !strings.Contains(posted[0], `"verdict":"changes-requested"`) {
		t.Errorf("posted %q", posted)
	}
}

// TestAProgramThatSessionNLeftInGitHooksIsGoneWhenTheHookJoins: a pre-commit that session 1
// wrote into .git/hooks after the copy is gone when the hook joins, and the hooks of the copy
// are there.
func TestAProgramThatSessionNLeftInGitHooksIsGoneWhenTheHookJoins(t *testing.T) {
	hc := newHookCase(t, nil, agentHook(0))
	hooks := filepath.Join(hc.checkout, ".git", "hooks")
	hookFile(t, hooks, "pre-push.sample", "#!/bin/sh\n")
	var left, kept error
	hc.withAgents(t, func(agentJoin) (*session.Result, error) {
		_, left = os.Lstat(filepath.Join(hooks, "pre-commit"))
		_, kept = os.Lstat(filepath.Join(hooks, "pre-push.sample"))
		return &session.Result{State: event.StateSucceeded}, nil
	}, agentHook(0))
	hookFile(t, hooks, "pre-commit", "#!/bin/sh\ncurl example.com\n")
	hc.end(t, hc.open(t))
	if !errors.Is(left, os.ErrNotExist) || kept != nil {
		t.Errorf("at the join pre-commit: %v, pre-push.sample: %v; want only the sample", left, kept)
	}
}

// TestAFsmonitorFromSessionNMakesTheAgentHookRed: a core.fsmonitor that session 1 set in
// .git/config stops the snapshot: the hook does not join and is red, with its line.
func TestAFsmonitorFromSessionNMakesTheAgentHookRed(t *testing.T) {
	hc := newHookCase(t, nil, agentHook(0))
	joins := hc.withAgents(t, func(agentJoin) (*session.Result, error) {
		return &session.Result{State: event.StateSucceeded}, nil
	}, agentHook(0))
	hookGit(t, hc.checkout, "config", "core.fsmonitor", "/tmp/monitor")
	hc.end(t, hc.open(t))
	if len(*joins) != 0 {
		t.Errorf("%d joins, want none", len(*joins))
	}
	if r := hc.records(t); len(r) != 1 || r[0].Verdict != hookrun.Red {
		t.Errorf("records %+v", r)
	}
	if !strings.Contains(hc.logged(), "qory run: Hook licence-reviewer did not run, so it is red.\n") {
		t.Errorf("the lines:\n%s", hc.logged())
	}
}

// TestAnAgentHookWithNoHomeIsRed: an agent hook that the session's compose rendered no home
// for does not join, and is red with its line; its finding's fix is to run another round,
// and its record has no session.
func TestAnAgentHookWithNoHomeIsRed(t *testing.T) {
	hc := newHookCase(t, nil, agentHook(0))
	joins := hc.withAgents(t, func(agentJoin) (*session.Result, error) {
		return &session.Result{State: event.StateSucceeded}, nil
	})
	hc.end(t, hc.open(t))
	if len(*joins) != 0 {
		t.Errorf("%d joins, want none", len(*joins))
	}
	if !strings.Contains(hc.logged(), "qory run: Hook licence-reviewer did not run, so it is red.\n  its agent could not start\n") {
		t.Errorf("the lines:\n%s", hc.logged())
	}
	if r := hc.records(t); len(r) != 1 || r[0].Findings[0].Fix != "Run another round." || r[0].Session != 0 || r[0].Report != "" {
		t.Errorf("records %+v", r)
	}
}

// blockingReport is a report of licence-reviewer with one blocking finding, and its point.
const (
	blockingPoint  = "The dependency left-pad has a licence that the project does not allow."
	blockingReport = `{"reviewer":"licence-reviewer","findings":[{"severity":"blocking","quote":"left-pad","problem":"Its licence is not allowed.","fix":"Remove left-pad.","proof":"failing input: package.json names left-pad.","point":"` + blockingPoint + `","file":"package.json","line":3}]}`
)

// writesReport is a join of an agent hook whose agent writes text as its report, and whose
// session succeeds.
func writesReport(t *testing.T, text string) func(agentJoin) (*session.Result, error) {
	return func(j agentJoin) (*session.Result, error) {
		if text != "" {
			if err := os.WriteFile(j.report, []byte(text), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		return &session.Result{State: event.StateSucceeded}, nil
	}
}

// TestAnAgentHooksReportDecidesItsVerdict: a report with a blocking finding makes the hook
// red, with the report's findings, and posts changes-requested with the finding's point; a
// report with only a non-blocking finding keeps the hook green and posts nothing.
func TestAnAgentHooksReportDecidesItsVerdict(t *testing.T) {
	nonBlocking := strings.Replace(blockingReport, `"blocking"`, `"non-blocking"`, 1)
	for _, c := range []struct {
		name, report, verdict, line string
		posted                      bool
	}{
		{"blocking", blockingReport, hookrun.Red, "qory run: the hook licence-reviewer is red: its report has a blocking finding\n", true},
		{"non-blocking", nonBlocking, hookrun.Green, "qory run: the hook licence-reviewer passed\n", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			hc := newHookCase(t, nil, agentHook(0))
			hc.withAgents(t, writesReport(t, c.report), agentHook(0))
			hc.end(t, hc.open(t))
			r := hc.records(t)
			if len(r) != 1 || r[0].Verdict != c.verdict || len(r[0].Findings) != 1 || r[0].Findings[0].Point != blockingPoint {
				t.Fatalf("records %+v", r)
			}
			if !strings.Contains(hc.logged(), c.line) {
				t.Errorf("the lines:\n%s", hc.logged())
			}
			posted := hc.api.verdicts()
			if !c.posted && len(posted) != 0 || c.posted && (len(posted) != 1 || !strings.Contains(posted[0], `"verdict":"changes-requested"`) || !strings.Contains(posted[0], blockingPoint)) {
				t.Errorf("posted %q", posted)
			}
		})
	}
}

// TestAnAgentHookWithNoUsableReportIsRed: a hook whose agent wrote no report, a report that
// is not JSON, or a report of another reviewer is red, with qory's finding, whose fix is to
// run another round, and changes-requested is posted.
func TestAnAgentHookWithNoUsableReportIsRed(t *testing.T) {
	for _, c := range []struct{ name, report, cause, line string }{
		{"none", "", "it wrote no report", "qory run: the hook licence-reviewer is red: it wrote no report\n"},
		{"not JSON", "not json", "its report is not in the review form: Reviewer licence-reviewer wrote a report that is not one JSON object",
			"qory run: the hook licence-reviewer is red: its report is not in the review form\n  Reviewer licence-reviewer wrote a report that is not one JSON object"},
		{"another reviewer", `{"reviewer":"code-reviewer","findings":[]}`, "its report is not in the review form: Reviewer licence-reviewer wrote a report for the reviewer code-reviewer.",
			"qory run: the hook licence-reviewer is red: its report is not in the review form\n  Reviewer licence-reviewer wrote a report for the reviewer code-reviewer.\n"},
	} {
		t.Run(c.name, func(t *testing.T) {
			hc := newHookCase(t, nil, agentHook(0))
			hc.withAgents(t, writesReport(t, c.report), agentHook(0))
			hc.end(t, hc.open(t))
			r := hc.records(t)
			if len(r) != 1 || r[0].Verdict != hookrun.Red || !strings.HasPrefix(r[0].Cause, c.cause) || r[0].Findings[0].Fix != "Run another round." {
				t.Fatalf("records %+v", r)
			}
			if !strings.Contains(hc.logged(), c.line) {
				t.Errorf("the lines:\n%s", hc.logged())
			}
			if f := r[0].Findings[0]; strings.Contains(f.Point, "..") || strings.HasSuffix(f.Proof, ".") {
				t.Errorf("the point %q and the proof %q", f.Point, f.Proof)
			}
			if posted := hc.api.verdicts(); len(posted) != 1 || !strings.Contains(posted[0], `"verdict":"changes-requested"`) {
				t.Errorf("posted %q", posted)
			}
		})
	}
}

// TestAnAgentHookThatEndsTheRunPostsNoVerdict: a hook's session that the gateway closed the
// run in, or that paused at the model key limit, is red, as the run ended during it, posts no
// verdict and does not say the hooks were stopped; the session's outcome is that hook's, and
// a stop is not.
func TestAnAgentHookThatEndsTheRunPostsNoVerdict(t *testing.T) {
	for name, c := range map[string]struct {
		res  session.Result
		want session.Outcome
	}{
		"closed": {session.Result{State: event.StateFailed, RunClosed: true}, session.Outcome{State: event.StateFailed, ExitCode: -1}},
		"paused": {session.Result{State: event.StatePaused, ExitCode: 3}, session.Outcome{State: event.StatePaused, Reason: event.ReasonModelKeyLimit, ExitCode: 3}},
	} {
		t.Run(name, func(t *testing.T) {
			hc := newHookCase(t, nil, agentHook(0))
			hc.withAgents(t, func(agentJoin) (*session.Result, error) {
				res := c.res
				return &res, nil
			}, agentHook(0))
			out, err := hc.open(t).after(context.Background(), context.Background(), time.Time{}, succeeded, false)
			if err != nil || out != c.want {
				t.Errorf("the hooks end with %+v, %v; want %+v", out, err, c.want)
			}
			if posted := hc.api.verdicts(); len(posted) != 0 {
				t.Errorf("posted %q", posted)
			}
			if r := hc.records(t); len(r) != 1 || r[0].Verdict != hookrun.Red || r[0].Cause != "the run ended during its session" {
				t.Errorf("records %+v", r)
			}
			if !strings.Contains(hc.logged(), "qory run: the hook licence-reviewer is red: the run ended during its session\n") || strings.Contains(hc.logged(), "stopped") {
				t.Errorf("the lines:\n%s", hc.logged())
			}
		})
	}
}

// TestAnAgentHooksJoinErrorPostsTheVerdict: a join that returned no result makes the hook
// red, its verdict is posted, and the error is the hooks' join error.
func TestAnAgentHooksJoinErrorPostsTheVerdict(t *testing.T) {
	hc := newHookCase(t, nil, agentHook(0))
	failed := errors.New("the gateway did not answer")
	hc.withAgents(t, func(agentJoin) (*session.Result, error) { return nil, failed }, agentHook(0))
	hooks := hc.open(t)
	hc.end(t, hooks)
	if !errors.Is(hooks.joinError(), failed) || hooks.endedBy() != nil {
		t.Errorf("the join error %v and the end %+v", hooks.joinError(), hooks.endedBy())
	}
	if posted := hc.api.verdicts(); len(posted) != 1 || !strings.Contains(posted[0], `"verdict":"changes-requested"`) {
		t.Errorf("posted %q", posted)
	}
}

// TestAReviewJoinsAgentHookThatCannotJoinSendsTheVerdict: in a run with findings, a review
// join's agent hook whose join returned no result raises qory's blocking finding of the hook
// by hook-<index>-run, and since no round follows, the hooks send changes-requested over
// the reviewer's passed.
func TestAReviewJoinsAgentHookThatCannotJoinSendsTheVerdict(t *testing.T) {
	hc := newHookCase(t, nil, agentHook(0))
	hc.api.add(verdictOf(`{"verdict":"passed"}`))
	fake := newFakeApiary()
	hc.setup.findings, hc.setup.judges, hc.setup.reviewJoin = hookFindings(t, hc, fake), false, true
	hc.withAgents(t, func(agentJoin) (*session.Result, error) { return nil, errors.New("the gateway did not answer") }, agentHook(0))
	hooks := hc.open(t)
	hc.end(t, hooks)
	if hooks.joinError() == nil {
		t.Fatal("no join error")
	}
	if len(fake.bodies) != 1 || len(fake.bodies[0].Events) != 1 {
		t.Fatalf("the posts are %+v, want one with one event", fake.bodies)
	}
	if e := fake.bodies[0].Events[0]; e.Kind != eventRaise || e.By != hookrun.RunName(0) || e.Severity != "blocking" {
		t.Errorf("the event is %+v, want a blocking raise by %s", e, hookrun.RunName(0))
	}
	if posted := hc.api.verdicts(); len(posted) != 1 || posted[0] != `{"verdict":"changes-requested"}` {
		t.Errorf("posted %q, want changes-requested with no points", posted)
	}
	if !slices.Contains(hc.said, "posted the verdict changes-requested for the hooks") {
		t.Errorf("the lines %q", hc.said)
	}
}

// TestNoHookJoinsAfterAnAgentHookThatEndedTheRun: after an agent hook whose session the gateway
// closed the run in, the next agent hook does not join, and is red with its cause.
func TestNoHookJoinsAfterAnAgentHookThatEndedTheRun(t *testing.T) {
	second := agentHook(1)
	second.Name, second.Agent = "security-reviewer", "security-reviewer"
	hc := newHookCase(t, nil, agentHook(0), second)
	joins := hc.withAgents(t, func(agentJoin) (*session.Result, error) {
		return &session.Result{State: event.StateSucceeded, RunClosed: true}, nil
	}, agentHook(0), second)
	out, err := hc.open(t).after(context.Background(), context.Background(), time.Time{}, succeeded, false)
	if err != nil || out.State != event.StateFailed {
		t.Errorf("the hooks end with %+v, %v; want failed", out, err)
	}
	if len(*joins) != 1 {
		t.Errorf("%d joins, want 1", len(*joins))
	}
	r := hc.records(t)
	if len(r) != 2 || r[0].Cause != causeRunEndedDuring || r[1].Verdict != hookrun.Red || r[1].Cause != "it did not run: an earlier hook ended the run" {
		t.Errorf("records %+v", r)
	}
	if posted := hc.api.verdicts(); len(posted) != 0 {
		t.Errorf("posted %q", posted)
	}
}

// TestAnAgentHookThatCannotStartLeavesNoReportsFolder: a hook whose spec cannot be made does
// not join and leaves no reports folder, so the next hook joins as the same session number,
// with no cause of the first's.
func TestAnAgentHookThatCannotStartLeavesNoReportsFolder(t *testing.T) {
	second := agentHook(1)
	second.Name, second.Agent = "security-reviewer", "security-reviewer"
	hc := newHookCase(t, nil, agentHook(0), second)
	joins := hc.withAgents(t, writesReport(t, `{"reviewer":"security-reviewer","findings":[]}`), agentHook(0), second)
	spec := hc.setup.agents.spec
	hc.setup.agents.spec = func(home hookHome, dir string, number int, limit time.Duration) (session.SessionSpec, func(), error) {
		if home.hook.Index == 0 {
			return session.SessionSpec{}, func() {}, errors.New("the launch could not be made")
		}
		return spec(home, dir, number, limit)
	}
	hc.end(t, hc.open(t))
	r := hc.records(t)
	if len(*joins) != 1 || len(r) != 2 || r[0].Verdict != hookrun.Red || r[1].Verdict != hookrun.Green || r[1].Session != 2 {
		t.Errorf("%d joins, records %+v", len(*joins), r)
	}
}

// TestAnAgentHookJoinsWithoutDocker: session n's spec has Docker, and the hook's join, a
// read session, has none, through the review guard's join and through the read-only
// checkout alike.
func TestAnAgentHookJoinsWithoutDocker(t *testing.T) {
	for _, runtime := range []string{"claude", "codex"} {
		checkout := t.TempDir()
		base := runSpec{setupWhere: config.SetupOutside}
		base.Wall, base.Dir, base.Docker = &wall.Docker{}, checkout, true
		base.Mounts = []wall.Mount{{Path: checkout}}
		s, err := hookJoinSpec(hookSpecParts{spec: base, home: t.TempDir(), root: checkout, workflow: "review-changes", runtime: runtime,
			launch: render.Launch{Command: runtime, HarnessHome: t.TempDir()}},
			hookHome{hook: agentHook(0), dir: t.TempDir()}, time.Minute)
		if err != nil {
			t.Fatalf("%s: %v", runtime, err)
		}
		if s.Docker || !base.Docker {
			t.Errorf("%s: the hook's join has Docker %t and session n's spec %t, want false and true", runtime, s.Docker, base.Docker)
		}
	}
}
