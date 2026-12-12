package cmd_test

import (
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/qoryai/forager/event"
	"github.com/qoryai/forager/session"

	"github.com/qoryai/qory/cmd"
)

// TestARunRunsTheSessionsHooksBeforeItsVerdictCounts is a walled run from a run code whose
// documents contain no harness document, in a checkout whose qory.yaml extends a stack whose
// workflow hello takes a check hook at its end, and lists one, scripts/check.sh, committed.
// After the session, qory runs the hook in a container of the fake docker, which exits 4, as a
// build step named for the hook with the container's output, and the hook is red.
func TestARunRunsTheSessionsHooksBeforeItsVerdictCounts(t *testing.T) {
	t.Cleanup(cmd.SetJoinResult(func(session.SessionSpec) (*session.Result, error) {
		return &session.Result{State: event.StateSucceeded, Session: 1}, nil
	}))
	r := codeHarness{
		checkout: true,
		stack: func(s string) string {
			s = strings.Replace(s, "\nextending: {}\n", "\nextending: {}\n  hooks: {per_point: 3}\n", 1)
			return s + "workflows:\n  hello:\n    name: Hello\n    access: write\n    hook_points:\n      after-hello: {at: end, kinds: [check]}\n"
		},
		document: func(s string) string {
			return strings.Replace(s, `{"harness":{`, `{"harness":{"hooks":[{"at":"after-hello","kind":"check","run":"scripts/check.sh"}],`, 1)
		},
		before: func() []string {
			writeFile(t, "scripts/check.sh", "#!/bin/sh\nexit 0\n")
			if err := os.Chmod("scripts/check.sh", 0o755); err != nil {
				t.Fatal(err)
			}
			runGit(t, ".", "add", "-A")
			runGit(t, ".", "-c", "user.name=T", "-c", "user.email=t@example.com", "commit", "--quiet", "-m", "hooks")
			return nil
		},
	}.run(t)
	if !r.joined {
		t.Fatalf("%v (exit %d), want the join\n%s", r.err, cmd.ExitCode(r.err), r.out)
	}
	if !slices.ContainsFunc(r.events, func(e cmd.StepEvent) bool {
		return e.Kind == event.StepBuild && e.Name == "hook check.sh at after-hello"
	}) {
		t.Errorf("no build step of the hook in the events %+v\n%s", r.events, r.out)
	}
	wants(t, r.logged(), "inside the container\n", "qory run: the hook check.sh is red: it exited with status 4\n")
}

// TestARunsComposeNamesTheCommitOfTheHooksPrograms is the run of
// [TestARunRunsTheSessionsHooksBeforeItsVerdictCounts] with scripts/check.sh written and
// not committed. Session 1's compose checks the program in the commit that the run's hooks
// read it from, pinned before the compose, and stops with the fix first and that commit
// named, before the join.
func TestARunsComposeNamesTheCommitOfTheHooksPrograms(t *testing.T) {
	t.Cleanup(cmd.SetJoinResult(func(session.SessionSpec) (*session.Result, error) {
		return &session.Result{State: event.StateSucceeded, Session: 1}, nil
	}))
	r := codeHarness{
		checkout: true,
		stack: func(s string) string {
			s = strings.Replace(s, "\nextending: {}\n", "\nextending: {}\n  hooks: {per_point: 3}\n", 1)
			return s + "workflows:\n  hello:\n    name: Hello\n    access: write\n    hook_points:\n      after-hello: {at: end, kinds: [check]}\n"
		},
		document: func(s string) string {
			return strings.Replace(s, `{"harness":{`, `{"harness":{"hooks":[{"at":"after-hello","kind":"check","run":"scripts/check.sh"}],`, 1)
		},
		before: func() []string {
			writeFile(t, "README.md", "readme\n")
			runGit(t, ".", "add", "README.md")
			runGit(t, ".", "-c", "user.name=T", "-c", "user.email=t@example.com", "commit", "--quiet", "-m", "readme")
			writeFile(t, "scripts/check.sh", "#!/bin/sh\nexit 0\n")
			return nil
		},
	}.run(t)
	if r.joined {
		t.Fatalf("the run joined, want the compose's stop\n%s", r.out)
	}
	stop := regexp.MustCompile(`Commit the program of hooks\[0\]\.run: a hook runs the file as committed in git\.\n` +
		`  hooks\[0\]\.run, scripts/check\.sh, has no file in the commit [0-9a-f]{12}, which the run reads the hooks' programs from; the code is used`)
	if r.err == nil || !stop.MatchString(r.err.Error()) {
		t.Errorf("the run's error is %v, want the stop that names the hooks' commit\n%s", r.err, r.out)
	}
}
