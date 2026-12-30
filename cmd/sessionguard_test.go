package cmd_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/qoryai/forager/event"
	"github.com/qoryai/forager/session"
	"github.com/qoryai/forager/wall"

	"github.com/qoryai/qory/internal/render/codex"
	"github.com/qoryai/qory/internal/sessionguard"
)

// seenGuard is what a join saw of the guard of its session: the rules and requirements.toml
// of the folder bound at /etc/codex, nil and "" for none, its config.toml, the arguments and the fixed
// variables of the session, and whether it starts after the test run of its limits.
type seenGuard struct {
	rules        *sessionguard.Rules
	requirements string
	config       string
	args, fixed  []string
	tested       bool
}

// sawGuard reads the guard that spec mounts, while the join runs.
func sawGuard(t *testing.T, spec session.SessionSpec) seenGuard {
	t.Helper()
	seen := seenGuard{args: spec.Args, fixed: spec.LaunchFixed}
	seen.tested = spec.Command == wall.HelperPath && len(spec.Args) > 4 && slices.Equal(spec.Args[:3], []string{"limited-session", "codex", "--"})
	for _, m := range spec.Mounts {
		if m.Target == codex.HomeInWall+"/config.toml" {
			data, err := os.ReadFile(m.Path)
			if err != nil {
				t.Error(err)
			}
			seen.config = string(data)
		}
		if m.Target != "/etc/codex" {
			continue
		}
		if !m.ReadOnly {
			t.Errorf("the mount of /etc/codex is writable: %+v", m)
		}
		data, _ := os.ReadFile(filepath.Join(m.Path, "requirements.toml"))
		seen.requirements = string(data)
		if data, err := os.ReadFile(filepath.Join(m.Path, "qory-guard.json")); err == nil {
			if err := json.Unmarshal(data, &seen.rules); err != nil {
				t.Error(err)
			}
		}
	}
	return seen
}

// checkGuarded fails the test unless the session of seen has a guard, or none, as want says:
// its rules, the hook of requirements.toml, --strict-config once, ZDOTDIR and the test run.
// With a guard and with none, the session skips the check for a git repository and asks no
// person, each stated once.
func checkGuarded(t *testing.T, name string, seen seenGuard, want bool) {
	t.Helper()
	count := func(arg string) int {
		return len(slices.DeleteFunc(slices.Clone(seen.args), func(a string) bool { return a != arg }))
	}
	strict := count("--strict-config")
	if skip, never := count("--skip-git-repo-check"), count(`approval_policy="never"`); skip != 1 || never != 1 || seen.config == "" || strings.Contains(seen.config, "approval_policy") {
		t.Errorf("%s: --skip-git-repo-check %d times and approval_policy %d times, want each once; arguments %q, config.toml:\n%s", name, skip, never, seen.args, seen.config)
	}
	got := []bool{seen.rules != nil, strings.Contains(seen.requirements, "session-guard codex /etc/codex/qory-guard.json"), strict == 1, slices.Contains(seen.fixed, "ZDOTDIR=/etc/codex"), seen.tested}
	if !reflect.DeepEqual(got, []bool{want, want, want, want, want}) || !want && strict != 0 {
		t.Errorf("%s: rules, hook, --strict-config, ZDOTDIR and the test run are %v, want each %v; arguments %q", name, got, want, seen.args)
	}
}

// checkFind fails the test unless rules let the session run the find with which the harness's
// skills look for further repositories, in this form alone.
func checkFind(t *testing.T, rules *sessionguard.Rules) {
	t.Helper()
	const start, end = "find . -mindepth 3 -maxdepth 3 -path './.qory/repositories/", "' -type d"
	if err := rules.Command("", start+"*"+end); err != nil {
		t.Error(err)
	}
	for _, text := range []string{
		start + "*" + end + " -delete",
		start + "*' -delete -path '*" + end,
		start + "*' -exec id ';' -path '*" + end,
		start + "*' -fprint x -path '*" + end,
		start + "*' -o -path '*" + end,
		start + "* -delete" + end,
		start + "x" + end,
		"find / -mindepth 3 -maxdepth 3 -path './.qory/repositories/*' -type d",
	} {
		if rules.Command("", text) == nil {
			t.Errorf("the session may run %s", text)
		}
	}
}

// onCodex is answer, a next session on Claude Code, with Codex in its place.
func onCodex(answer string) string {
	return strings.Replace(answer, `"runtime":"claude"`, `"runtime":"codex"`, 1)
}

// startsOnCodex makes the run of p start on Codex.
func startsOnCodex(p *pushRepo) {
	change := p.change
	p.change = func(d map[string]any) {
		if change != nil {
			change(d)
		}
		d["run_settings"] = map[string]any{"runtime": "codex"}
	}
}

// TestEachSessionOfACodexRunHasItsOwnGuard is the run of
// [TestAReviewSessionJoinsReadOnlyBetweenTwoWriteSessions] on Codex: the review between the
// two write sessions has the guard of a review, with the copy, the inputs and the reports
// folder, and the harness's reviewer; the sessions before and after it have none.
func TestEachSessionOfACodexRunHasItsOwnGuard(t *testing.T) {
	var seen []seenGuard
	r, joins, _ := reviewRunWith(t, reviewCfg{
		setup:  startsOnCodex,
		joined: func(spec session.SessionSpec) { seen = append(seen, sawGuard(t, spec)) },
	}, onCodex(answerFor(2, "review-changes")), onCodex(answerFor(3, "hello")))
	r.wantsClose(t, event.StateSucceeded, 0)
	if len(seen) != 3 {
		t.Fatalf("%d joins, want 3\n%s", len(seen), r.out)
	}
	checkGuarded(t, "session 1", seen[0], false)
	checkGuarded(t, "the review", seen[1], true)
	checkGuarded(t, "session 3", seen[2], false)
	if t.Failed() {
		return
	}
	rules, review := seen[1].rules, reviewSessionOf(t, joins, 1)
	if !slices.Equal(rules.Write, []string{review.reports}) || !slices.Contains(rules.Reviewers, "code-reviewer") {
		t.Errorf("the review writes in %q with the reviewers %q, want %s and code-reviewer", rules.Write, rules.Reviewers, review.reports)
	}
	for _, dir := range []string{review.commitFolder, review.reports, "/var/lib/qory-codex-home/skills"} {
		if !slices.Contains(rules.Read, dir) {
			t.Errorf("the review reads %q, want %s in it", rules.Read, dir)
		}
	}
	if err := rules.Command("", "/var/lib/qory-codex-home/skills/running-a-workflow/checks.cjs begin"); err != nil {
		t.Errorf("the review's checks script: %v", err)
	}
	if err := rules.Command("", "git push"); err == nil {
		t.Error("the review may push")
	}
	checkFind(t, rules)
}

// TestAContinuedReviewOnCodexHasItsGuard is a run on Codex that starts at a review, whose home
// qory makes once before it knows the review: the review has its guard, and the session that
// writes after it has none.
func TestAContinuedReviewOnCodexHasItsGuard(t *testing.T) {
	l := &liveLedger{}
	r, joins, p := reviewRunWith(t, reviewCfg{setup: startsOnCodex, green: true, paused: 2, findings: l.get, postFindings: l.post},
		onCodex(answerFor(2, "review-changes")), onCodex(answerFor(2, "hello")))
	pausedInReview(t, r, joins, p)
	var seen []seenGuard
	r, _ = continueAtReview(t, p, func(spec session.SessionSpec) { seen = append(seen, sawGuard(t, spec)) })
	if len(seen) != 2 {
		t.Fatalf("%d joins, want the review and a writing session\n%s", len(seen), r.out)
	}
	checkGuarded(t, "the continued review", seen[0], true)
	checkGuarded(t, "the session after it", seen[1], false)
}

// TestACodexSessionThatWritesTheLockedChecksHasItsGuard is the run of
// [TestASessionThatWritesTheLockedChecksGetsTheWallsSettings] on Codex: the session writes in
// the checkout and in the artifact folder, in no git folder, and runs the commands of the
// workflow alone.
func TestACodexSessionThatWritesTheLockedChecksHasItsGuard(t *testing.T) {
	var homes []seenHome
	var seen seenGuard
	r := codexFromCode(t, &homes, nil, writesTheLockedChecks, map[string]string{
		"examples/hello/modules/hello/skills/workflow-verify/SKILL.md": "---\nname: workflow-verify\ndescription: Verify.\n---\n\nVerify.\n",
	}, func(spec session.SessionSpec) { seen = sawGuard(t, spec) })
	if !r.joined || len(homes) != 1 {
		t.Fatalf("%v, want one join\n%s", r.err, r.out)
	}
	checkGuarded(t, "the check writer", seen, true)
	if t.Failed() {
		return
	}
	if r.spec.WorkspaceReadOnly {
		t.Error("the session binds the workspace read-only")
	}
	dir, script := r.spec.Dir, "/var/lib/qory-codex-home/skills/running-a-workflow/checks.cjs"
	for text, allowed := range map[string]bool{
		script + " resume":                             true,
		script + " probe x":                            false,
		"/qory/qory artifact pull a b":                 true,
		"/qory/qory artifact push a b":                 false,
		"git reset --keep " + strings.Repeat("0a", 20): true, "git reset --keep HEAD": false,
		"npm test":                      false,
		"cat " + dir + "/hello.txt":     false,
		script + " resume > /tmp/x":     false,
		"node -e 'process.exit(0)'":     false,
		"sh -c '" + script + " resume'": false,
	} {
		if err := seen.rules.Command("", text); (err == nil) != allowed {
			t.Errorf("%s: %v, want allowed %v", text, err, allowed)
		}
	}
	checkFind(t, seen.rules)
	for _, p := range []string{dir + "/a.check.cjs", "/tmp/qory-artifacts/check-lock.json"} {
		if err := seen.rules.Edit("", dir, p); err != nil {
			t.Errorf("an edit of %s: %v", p, err)
		}
	}
	for _, p := range []string{dir + "/.git/hooks/pre-commit", "/etc/x"} {
		if err := seen.rules.Edit("", dir, p); err == nil {
			t.Errorf("an edit of %s is allowed", p)
		}
	}
}

// TestAGuardFollowsTheWorkflowThatStartsAfterATestedMerge is a run on Codex that pushes
// nothing and whose base moved: qory tests its merge commit, for which it makes the home of
// the workflow hello, and the answer to the first request then starts the workflow that writes
// the locked checks. That session has its guard.
func TestAGuardFollowsTheWorkflowThatStartsAfterATestedMerge(t *testing.T) {
	const skill = "---\nname: workflow-%s\ndescription: Work.\n---\n\nWork.\n"
	p, _ := sharedPushRepoWith(t, map[string]string{
		"modules/hello/skills/workflow-other/SKILL.md":  fmt.Sprintf(skill, "other"),
		"modules/hello/skills/workflow-verify/SKILL.md": fmt.Sprintf(skill, "verify"),
	}, map[string]any{
		"hello": map[string]any{"access": "write-no-push"}, "other": map[string]any{"access": "write-no-push"},
		"verify": map[string]any{"access": "write-no-push", "before_session": map[string]any{
			"artifact": "check-lock", "member": "step_manifest", "pinned_by": map[string]any{"artifact": "check-criteria", "member": "criteria.version"}, "pushed_by": "other"}},
	})
	p.noOutput = true
	startsOnCodex(p)
	suiteServed(t, p, nil)
	tests := 0
	suiteAfter(t, func() string { return p.h.runDir }, suiteEnd{}, func(session.AfterSpec) { tests++ })
	moveMain(t, p, map[string]string{"base.txt": "base\n"})
	p.sessionZero = func(context.Context, []byte) ([]byte, error) { return []byte(onCodex(firstAnswer("other"))), nil }
	var seen []seenGuard
	p.mountsOf = func(spec session.SessionSpec) { seen = append(seen, sawGuard(t, spec)) }
	r := p.run(t, nil, numbered())
	if len(seen) != 1 || tests == 0 {
		t.Fatalf("%d joins after %d tests, want 1 after the tests of the merge\n%s", len(seen), tests, r.out)
	}
	checkGuarded(t, "the check writer", seen[0], true)
}
