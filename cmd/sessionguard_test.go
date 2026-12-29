package cmd_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/qoryai/forager/event"
	"github.com/qoryai/forager/session"

	"github.com/qoryai/qory/internal/sessionguard"
)

// seenGuard is what a join saw of the guard of its session: the rules and requirements.toml
// of the folder bound at /etc/codex, nil and "" for none, and the arguments and the fixed
// variables of the session.
type seenGuard struct {
	rules        *sessionguard.Rules
	requirements string
	args, fixed  []string
}

// sawGuard reads the guard that spec mounts, while the join runs.
func sawGuard(t *testing.T, spec session.SessionSpec) seenGuard {
	t.Helper()
	seen := seenGuard{args: spec.Args, fixed: spec.LaunchFixed}
	for _, m := range spec.Mounts {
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
// its rules, the hook of requirements.toml, --strict-config once and ZDOTDIR.
func checkGuarded(t *testing.T, name string, seen seenGuard, want bool) {
	t.Helper()
	strict := 0
	for _, a := range seen.args {
		if a == "--strict-config" {
			strict++
		}
	}
	got := []bool{seen.rules != nil, strings.Contains(seen.requirements, "session-guard codex /etc/codex/qory-guard.json"), strict == 1, slices.Contains(seen.fixed, "ZDOTDIR=/etc/codex")}
	if !reflect.DeepEqual(got, []bool{want, want, want, want}) || !want && strict != 0 {
		t.Errorf("%s: rules, hook, --strict-config and ZDOTDIR are %v, want each %v; arguments %q", name, got, want, seen.args)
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
