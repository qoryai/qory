package compose_test

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/qoryai/qory/internal/compose"
	"github.com/qoryai/qory/internal/config"
)

// hooksDoc is the qory.yaml of the fixture workflow-hooks-declared with the hooks given,
// extending the stack at stack, relative to the file.
func hooksDoc(stack, hooks string) string {
	return "apiVersion: qory.dev/v1alpha1\nharness:\n  extends: {path: " + stack + "}\n  target:\n    runtime: claude\n  hooks:\n" + hooks
}

// copyHooksFixture copies the fixture workflow-hooks-declared to dir.
func copyHooksFixture(t *testing.T, dir string) {
	t.Helper()
	copyFixture(t, "workflow-hooks-declared", dir)
}

// copyFixture copies the fixture of that name to dir.
func copyFixture(t *testing.T, name, dir string) {
	t.Helper()
	if err := os.CopyFS(dir, os.DirFS(filepath.Join(fixtures, name))); err != nil {
		t.Fatal(err)
	}
}

// composeHooks composes the document at doc for the checkout at checkout.
func composeHooks(t *testing.T, doc, checkout string) (*compose.Result, error) {
	t.Helper()
	return composeHooksAt(t, doc, checkout, "")
}

// composeHooksAt is [composeHooks] with the hooks' programs checked in the commit at, ""
// for HEAD.
func composeHooksAt(t *testing.T, doc, checkout, at string) (*compose.Result, error) {
	t.Helper()
	p, err := config.Compose(doc)
	if err != nil {
		return nil, err
	}
	merged, base, err := compose.LoadBase(p, "", compose.Options{})
	if err != nil {
		return nil, err
	}
	res, err := compose.ComposeWith(merged, compose.Options{Base: base, Checkout: checkout, HooksAt: at})
	if err == nil {
		t.Cleanup(res.Close)
	}
	return res, err
}

// gitIn runs git with args in dir, with a test identity for a commit.
func gitIn(t *testing.T, dir string, args ...string) string {
	t.Helper()
	c := exec.Command("git", append([]string{"-c", "user.name=Tester", "-c", "user.email=tester@example.com"}, args...)...)
	c.Dir = dir
	out, err := c.CombinedOutput()
	if err != nil {
		t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return strings.TrimSpace(string(out))
}

// realTemp is a new temporary folder by its path with every link resolved, as git
// prints the root of a checkout in it.
func realTemp(t *testing.T) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

// commitAll makes dir a git checkout whose commit at HEAD has every file in dir.
func commitAll(t *testing.T, dir string) {
	t.Helper()
	gitIn(t, dir, "init", "-q", "-b", "main")
	gitIn(t, dir, "add", "-A")
	gitIn(t, dir, "commit", "-q", "-m", "first")
}

// TestHookProgramsStayInTheCheckout is a qory.yaml in a folder above the checkout, as a
// file covering several repositories is: each program committed in the checkout is in
// hooks.json by its path in git from the checkout's root. Refused are a program in
// another repository under the folder; a file that is untracked or ignored; a path such
// as scripts/*.sh, which git takes as that name alone; a path that git has in another
// letter case or Unicode form; a committed link and a file in a committed linked folder;
// a folder and a submodule; and the checkout itself.
func TestHookProgramsStayInTheCheckout(t *testing.T) {
	above := realTemp(t)
	copyHooksFixture(t, above)
	checkout := filepath.Join(above, "app")
	write := func(file, text string) {
		t.Helper()
		path := filepath.Join(above, filepath.FromSlash(file))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, file := range []string{"app/scripts/check.sh", "app/bin/lint.sh", "other/scripts/check.sh", "outside.sh"} {
		write(file, "#!/bin/sh\n")
	}
	write("app/.gitignore", "*.local.sh\n")
	for link, target := range map[string]string{
		"scripts/inside.sh": "check.sh",
		"scripts/abs.sh":    filepath.Join(checkout, "scripts", "check.sh"),
		"scripts/linked.sh": "../../outside.sh",
		"tools":             "scripts",
	} {
		if err := os.Symlink(target, filepath.Join(checkout, filepath.FromSlash(link))); err != nil {
			t.Fatal(err)
		}
	}
	commitAll(t, checkout)
	commit := gitIn(t, checkout, "rev-parse", "HEAD")
	gitIn(t, checkout, "update-index", "--add", "--cacheinfo", "160000,"+commit+",vendor/lib")
	// git keeps a name decomposed (NFD) as Linux writes it; core.precomposeunicode off
	// keeps git on macOS from composing the names it reads from the command line.
	gitIn(t, checkout, "config", "core.precomposeunicode", "false")
	blob := gitIn(t, checkout, "rev-parse", "HEAD:scripts/check.sh")
	gitIn(t, checkout, "update-index", "--add", "--cacheinfo", "100755,"+blob+",scripts/ve\u0301rifier.sh")
	gitIn(t, checkout, "commit", "-q", "-m", "submodule and NFD name")
	write("app/scripts/new.sh", "#!/bin/sh\n")
	write("app/scripts/mine.local.sh", "#!/bin/sh\n")

	doc := filepath.Join(above, "qory.yaml")
	hooks := func(hooks string) {
		t.Helper()
		if err := os.WriteFile(doc, []byte(hooksDoc("stack", hooks)), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	hooks("    - {at: after-review-round, kind: check, run: app/scripts/check.sh --all}\n" +
		"    - {at: after-review-round, kind: check, run: ./app/bin/../bin/lint.sh}\n")
	res, err := composeHooks(t, doc, checkout)
	if err != nil {
		t.Fatal(err)
	}
	var runs []string
	for _, h := range res.Hooks {
		runs = append(runs, strings.Join(h.Run, " "))
	}
	if got := strings.Join(runs, "; "); got != "scripts/check.sh --all; bin/lint.sh" {
		t.Errorf("runs: %s, want each program by its path in git from the checkout's root", got)
	}

	commitFix := "Commit the program of hooks[0].run: a hook runs the file as committed in git.\n  hooks[0].run, %s, has no file in the commit at HEAD of the checkout."
	nearFix := "Write hooks[0].run as committed in git.\n  hooks[0].run is %s, and git has %s."
	for _, tc := range []struct{ run, want string }{
		{"other/scripts/check.sh", "Move the program into the checkout, or fix hooks[0].run.\n  other/scripts/check.sh, from the directory of " + doc + ", is outside the checkout "},
		{"app/scripts/new.sh", fmt.Sprintf(commitFix, "app/scripts/new.sh")},
		{"app/scripts/mine.local.sh", fmt.Sprintf(commitFix, "app/scripts/mine.local.sh")},
		{"app/scripts/*.sh, name: glob", fmt.Sprintf(commitFix, "app/scripts/*.sh")},
		{"app/Scripts/check.sh", fmt.Sprintf(nearFix, "app/Scripts/check.sh", "app/scripts/check.sh")},
		{"app/scripts/CHECK.sh", fmt.Sprintf(nearFix, "app/scripts/CHECK.sh", "app/scripts/check.sh")},
		{"app/scripts/v\u00e9rifier.sh, name: v", fmt.Sprintf(nearFix, "app/scripts/v\u00e9rifier.sh", "app/scripts/ve\u0301rifier.sh") + " The names differ in Unicode form (NFC and NFD)."},
		{"app/scripts/inside.sh", "Point run at the file itself, not a link.\n  hooks[0].run, app/scripts/inside.sh, is a link."},
		{"app/scripts/abs.sh", "Point run at the file itself, not a link.\n  hooks[0].run, app/scripts/abs.sh, is a link."},
		{"app/scripts/linked.sh", "Point run at the file itself, not a link.\n  hooks[0].run, app/scripts/linked.sh, is a link."},
		{"app/tools/check.sh", "Point run at the file itself, not a link.\n  hooks[0].run passes through the link app/tools."},
		{"app/scripts", "Point run at a file.\n  hooks[0].run, app/scripts, is a folder in git."},
		{"app/vendor/lib", "Point run at a file.\n  hooks[0].run, app/vendor/lib, is a submodule in git."},
		{"app", "Set hooks[0].run to a program file in the checkout.\n  hooks[0].run, app, is the checkout itself."},
	} {
		hooks("    - {at: after-review-round, kind: check, run: " + tc.run + "}\n")
		_, err := composeHooks(t, doc, checkout)
		// The refusal of a program outside the checkout ends in a temporary path, so
		// only its start is compared; every other refusal is compared whole.
		if err == nil || err.Error() != tc.want && !(strings.HasSuffix(tc.want, " is outside the checkout ") && strings.HasPrefix(err.Error(), tc.want)) {
			t.Errorf("%s:\nerr = %v\nwant %s", tc.run, err, tc.want)
		}
	}
}

// TestHookProgramsNeedACommit is a checkout that is no git checkout, one with no commit
// yet, and one git fails to read: a hook's program fails the compose in each, and the
// last refusal has git's first line.
func TestHookProgramsNeedACommit(t *testing.T) {
	fix := "Run qory in a git checkout: a hook runs the file as committed in git.\n  "
	for _, tc := range []struct {
		name string
		git  [][]string
		want func(dir string) string
	}{
		{"no git checkout", nil, func(dir string) string { return fix + "The folder " + dir + " is in no git checkout." }},
		{"no commit", [][]string{{"init", "-q", "-b", "main"}}, func(dir string) string { return fix + "The checkout " + dir + " has no commit yet." }},
		{"git fails", [][]string{{"init", "-q", "-b", "main"}, {"config", "core.repositoryformatversion", "99"}}, func(dir string) string {
			return "Fix what git reports for the checkout: a hook runs the file as committed in git.\n  git rev-parse in " + dir + " failed: fatal: "
		}},
	} {
		dir := realTemp(t)
		copyHooksFixture(t, dir)
		for _, args := range tc.git {
			gitIn(t, dir, args...)
		}
		doc := filepath.Join(dir, "qory.yaml")
		if err := os.WriteFile(doc, []byte(hooksDoc("stack", "    - {at: after-review-round, kind: check, run: scripts/check-licences.sh}\n")), 0o644); err != nil {
			t.Fatal(err)
		}
		_, err := composeHooks(t, doc, dir)
		if want := tc.want(dir); err == nil || !strings.HasPrefix(err.Error(), want) {
			t.Errorf("%s: err = %v, want %q", tc.name, err, want)
		}
	}
}

// TestHookProgramsAtTheCommitARunReadsThemFrom is a run that reads the hooks' programs from
// a commit other than HEAD of the checkout, as a run on a work item's branch does: the
// compose checks each program in that commit, so a program that HEAD lacks passes, one that
// only HEAD has is refused, and a commit the checkout does not have stops the compose.
func TestHookProgramsAtTheCommitARunReadsThemFrom(t *testing.T) {
	dir := realTemp(t)
	copyHooksFixture(t, dir)
	commitAll(t, dir)
	start := gitIn(t, dir, "rev-parse", "HEAD")
	gitIn(t, dir, "rm", "-q", "scripts/check-licences.sh")
	if err := os.WriteFile(filepath.Join(dir, "scripts", "later.sh"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	gitIn(t, dir, "add", "-A")
	gitIn(t, dir, "commit", "-q", "-m", "later")
	doc := filepath.Join(dir, "qory.yaml")
	check := func(run, at string) (*compose.Result, error) {
		t.Helper()
		if err := os.WriteFile(doc, []byte(hooksDoc("stack", "    - {at: after-review-round, kind: check, run: "+run+"}\n")), 0o644); err != nil {
			t.Fatal(err)
		}
		return composeHooksAt(t, doc, dir, at)
	}
	res, err := check("scripts/check-licences.sh", start)
	if err != nil {
		t.Fatalf("a program of the run's commit that HEAD lacks: %v", err)
	}
	if got := strings.Join(res.Hooks[0].Run, " "); got != "scripts/check-licences.sh" {
		t.Errorf("run %s, want scripts/check-licences.sh", got)
	}
	_, err = check("scripts/later.sh", start)
	want := "Commit the program of hooks[0].run: a hook runs the file as committed in git.\n" +
		"  hooks[0].run, scripts/later.sh, has no file in the commit " + start[:12] + ", which the run reads the hooks' programs from."
	if err == nil || err.Error() != want {
		t.Errorf("a program that only HEAD has:\nerr = %v\nwant %s", err, want)
	}
	missing := strings.Repeat("0", len(start)-1) + "1"
	_, err = check("scripts/later.sh", missing)
	want = "Take the work item in again: a hook runs the file as committed in git.\n" +
		"  The checkout " + dir + " does not have the commit " + missing[:12] + ", which the run reads the hooks' programs from."
	if err == nil || err.Error() != want {
		t.Errorf("a commit the checkout lacks:\nerr = %v\nwant %s", err, want)
	}
	if _, err := check("scripts/later.sh", ""); err != nil {
		t.Errorf("a program at HEAD with no commit given: %v", err)
	}
}

// TestHookProgramsInAFolderOfTheRepository is a checkout that is a folder of its git
// repository, and a checkout that is a worktree of another: each program is in
// hooks.json by its path from the checkout's root, and a path that git has in another
// letter case is refused as such.
func TestHookProgramsInAFolderOfTheRepository(t *testing.T) {
	repo := realTemp(t)
	sub := filepath.Join(repo, "services", "api")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	copyHooksFixture(t, sub)
	commitAll(t, repo)
	worktree := filepath.Join(realTemp(t), "wt")
	gitIn(t, repo, "worktree", "add", "-q", "-b", "hooks", worktree)
	for _, checkout := range []string{sub, filepath.Join(worktree, "services", "api")} {
		doc := filepath.Join(checkout, "qory.yaml")
		if err := os.WriteFile(doc, []byte(hooksDoc("stack", "    - {at: after-review-round, kind: check, run: scripts/check-licences.sh --all}\n")), 0o644); err != nil {
			t.Fatal(err)
		}
		res, err := composeHooks(t, doc, checkout)
		if err != nil {
			t.Fatalf("%s: %v", checkout, err)
		}
		if got := strings.Join(res.Hooks[0].Run, " "); got != "scripts/check-licences.sh --all" {
			t.Errorf("%s: run %s, want the program from the checkout's root", checkout, got)
		}
		if err := os.WriteFile(doc, []byte(hooksDoc("stack", "    - {at: after-review-round, kind: check, run: scripts/Check-licences.sh}\n")), 0o644); err != nil {
			t.Fatal(err)
		}
		_, err = composeHooks(t, doc, checkout)
		want := "Write hooks[0].run as committed in git.\n  hooks[0].run is scripts/Check-licences.sh, and git has scripts/check-licences.sh."
		if err == nil || err.Error() != want {
			t.Errorf("%s: err = %v, want %q", checkout, err, want)
		}
	}
}

// TestHookTimeoutAtTheLimit is a hook whose timeout is the base's: it composes, with
// that timeout in seconds.
func TestHookTimeoutAtTheLimit(t *testing.T) {
	dir := realTemp(t)
	copyHooksFixture(t, dir)
	commitAll(t, dir)
	doc := filepath.Join(dir, "qory.yaml")
	if err := os.WriteFile(doc, []byte(hooksDoc("stack", "    - {at: after-review-round, kind: check, run: scripts/check-licences.sh, timeout: 10m}\n")), 0o644); err != nil {
		t.Fatal(err)
	}
	res, err := composeHooks(t, doc, dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Hooks) != 1 || res.Hooks[0].TimeoutSeconds != 600 {
		t.Errorf("hooks: %+v", res.Hooks)
	}
}

// TestHookRefusalsFitTheFixLine is every refusal of a workflow hook in the fixtures: a
// fix line of at most 100 characters, then a cause line.
func TestHookRefusalsFitTheFixLine(t *testing.T) {
	files, err := filepath.Glob(filepath.Join(fixtures, "workflow-hooks-*", "expected", "error.txt"))
	if err != nil || len(files) == 0 {
		t.Fatalf("no refusals of workflow hooks: %v", err)
	}
	for _, file := range files {
		data, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		lines := strings.Split(strings.TrimRight(string(data), "\n"), "\n")
		if len(lines) != 2 || utf8.RuneCountInString(lines[0]) > 100 || lines[1] == "" {
			t.Errorf("%s: want a fix line of at most 100 characters and a cause line, got %q", file, lines)
		}
	}
}

// TestAHookCauseLineIsIndented is a hook at a point the base does not declare, and one
// over the base's timeout: each refusal is the fix line, then the cause line indented by
// two spaces, as the group and contract refusals indent theirs.
func TestAHookCauseLineIsIndented(t *testing.T) {
	dir := realTemp(t)
	copyHooksFixture(t, dir)
	commitAll(t, dir)
	doc := filepath.Join(dir, "qory.yaml")
	for _, c := range []struct{ hook, fix string }{
		{"    - {at: after-merge, kind: check, run: scripts/check-licences.sh}\n", "Set hooks[0].at to a hook point of the base stack."},
		{"    - {at: after-review-round, kind: check, run: scripts/check-licences.sh, timeout: 1h}\n", "Set hooks[0].timeout to 10m or less, or leave it out."},
	} {
		if err := os.WriteFile(doc, []byte(hooksDoc("stack", c.hook)), 0o644); err != nil {
			t.Fatal(err)
		}
		_, err := composeHooks(t, doc, dir)
		if err == nil {
			t.Fatalf("%s: composed", c.hook)
		}
		fix, cause, _ := strings.Cut(err.Error(), "\n")
		if fix != c.fix || !strings.HasPrefix(cause, "  The base stack ") || strings.Contains(cause, "\n") {
			t.Errorf("error:\n%v\nwant %q, then a cause line indented by two spaces", err, c.fix)
		}
	}
}
