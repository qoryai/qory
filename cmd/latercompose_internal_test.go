package cmd

import (
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/qoryai/qory/internal/exports"
	"github.com/qoryai/qory/internal/preparation"
	"github.com/qoryai/qory/internal/proxygit"
	"github.com/qoryai/qory/internal/report"
)

// laterBase is a base stack, inside the repository, whose workflow review takes check
// hooks after each review round.
const laterBase = `apiVersion: qory.dev/v1alpha1
name: base
modules:
  - name: core
    source: {path: core}
workflows:
  review:
    name: Review
    hook_points:
      after-review-round: {at: end, kinds: [check]}
extending:
  kinds: [skills]
  hooks: {per_point: 3}
`

// laterConfig is a qory.yaml that extends [laterBase] in base, lists the module local at
// path, and runs scripts/check.sh after each review round.
func laterConfig(path string) string {
	return "apiVersion: qory.dev/v1alpha1\nharness:\n  hooks:\n    - {at: after-review-round, kind: check, run: scripts/check.sh}\n" +
		"  extends: {path: base}\n  target: {runtime: claude}\n  modules:\n    - name: local\n      source: {path: " + path + "}\n"
}

// laterRepository makes dir a git repository with files and links committed, and the
// files of uncommitted, which git does not track, written.
func laterRepository(t *testing.T, dir string, files, links, uncommitted map[string]string) {
	t.Helper()
	hookGit(t, dir, "init", "--quiet", "-b", "main")
	for path, content := range files {
		hookFile(t, dir, path, content)
	}
	for path, target := range links {
		full := filepath.Join(dir, filepath.FromSlash(path))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, full); err != nil {
			t.Fatal(err)
		}
	}
	hookGit(t, dir, "add", "-A")
	hookGit(t, dir, "commit", "--quiet", "-m", "harness")
	for path, content := range uncommitted {
		hookFile(t, dir, path, content)
	}
}

// laterFiles are the files of a repository with [laterBase] and its module core, the
// qory.yaml of [laterConfig] for the module local at harness, with the skill x, and the
// hook's program.
func laterFiles() map[string]string {
	return map[string]string{
		"qory.yaml":                                 laterConfig("harness"),
		"base/qory-stack.yaml":                      laterBase,
		"base/core/qory-module.yaml":                "apiVersion: qory.dev/v1alpha1\nname: core\n",
		"harness/qory-module.yaml":                  "apiVersion: qory.dev/v1alpha1\nname: local\n",
		"harness/skills/x/SKILL.md":                 "---\nname: x\ndescription: X.\n---\n\nX.\n",
		"scripts/check.sh":                          "#!/bin/sh\nexit 0\n",
		"base/core/skills/workflow-review/SKILL.md": "---\nname: workflow-review\ndescription: Review.\n---\n\nReview.\n",
	}
}

// claudeLinks are the relative links of .claude into harness, which a person's session
// in the checkout reads.
var claudeLinks = map[string]string{".claude/skills": "../harness/skills"}

// laterCompose is [prepare] of a qory run given a run key for the checkout at checkout,
// with the compose's root at root, "" for none, into a home of the test. With a root, the
// compose has a report of session 1 with the stack's name. Each of set changes the
// options last.
func laterCompose(t *testing.T, checkout, root string, set ...func(*composeOptions)) (*prepared, error) {
	t.Helper()
	home := filepath.Join(t.TempDir(), "home")
	o := composeOptions{
		at:   &places{root: checkout, home: home, report: reportFor(home)},
		root: root, run: true, inCheckout: true,
	}
	if root != "" {
		o.launched = &report.Report{Stack: "site"}
	}
	for _, f := range set {
		f(&o)
	}
	pr, err := prepare(io.Discard, io.Discard, o)
	if pr != nil {
		t.Cleanup(func() { pr.res.Close() })
	}
	return pr, err
}

// TestALaterRootComposesItsFiles is a checkout whose hook program is not committed, and a
// copy of a commit that has it: the compose with the copy as its root reads the copy's
// qory.yaml and module, and passes; the compose of the checkout alone refuses the hook.
func TestALaterRootComposesItsFiles(t *testing.T) {
	// The folders have no link on their way, as qory run's working folder and run folder.
	checkout, tree := realPath(t.TempDir()), filepath.Join(realPath(t.TempDir()), "tree")
	if err := os.Mkdir(tree, 0o700); err != nil {
		t.Fatal(err)
	}
	laterRepository(t, tree, laterFiles(), claudeLinks, nil)
	files := laterFiles()
	delete(files, "scripts/check.sh")
	laterRepository(t, checkout, files, claudeLinks, map[string]string{"scripts/check.sh": "#!/bin/sh\nexit 0\n"})

	pr, err := laterCompose(t, checkout, tree)
	if err != nil {
		t.Fatal(err)
	}
	if len(pr.res.Hooks) != 1 {
		t.Errorf("the hooks are %+v, want the one of the copy's qory.yaml", pr.res.Hooks)
	}
	if pr.rep.File == "" || !within(realPath(tree), realPath(pr.rep.File)) {
		t.Errorf("the compose read %s, want the copy's qory.yaml", pr.rep.File)
	}
	if _, err := laterCompose(t, checkout, ""); err == nil || !strings.Contains(err.Error(), "scripts/check.sh") {
		t.Errorf("the checkout's uncommitted hook program: %v", err)
	}
}

// TestALaterRootDoesNotCheckTheHooksAgain is a later session that composes from the copy of
// target_version, the commit of the hooks' programs, which session 1 checked: the compose has
// the hook by its path, and runs no git for it, in the copy or in the checkout.
func TestALaterRootDoesNotCheckTheHooksAgain(t *testing.T) {
	checkout, tree := realPath(t.TempDir()), filepath.Join(realPath(t.TempDir()), "tree")
	if err := os.Mkdir(tree, 0o700); err != nil {
		t.Fatal(err)
	}
	laterRepository(t, checkout, laterFiles(), claudeLinks, nil)
	laterRepository(t, tree, laterFiles(), claudeLinks, nil)
	log := gitLog(t)
	pr, err := laterCompose(t, checkout, tree)
	if err != nil {
		t.Fatal(err)
	}
	if len(pr.res.Hooks) != 1 || strings.Join(pr.res.Hooks[0].Run, " ") != "scripts/check.sh" {
		t.Errorf("the hooks are %+v, want scripts/check.sh", pr.res.Hooks)
	}
	gits := slices.Concat(gitsIn(t, log, tree), gitsIn(t, log, checkout))
	if slices.ContainsFunc(gits, func(args string) bool {
		return strings.Contains(args, " ls-tree ") || strings.Contains(args, " --show-prefix")
	}) {
		t.Errorf("git read a tree for the hook: %q", gits)
	}
}

// TestSession1sComposeRefusesAProgramOnlyTheWorkBranchHas: the checkout is at target_version,
// which has no scripts/check.sh. The work branch has it, in a commit that an earlier stage
// pushed and that the switch checks out after the compose. Session 1's compose checks the
// program in target_version, the commit every session's hooks read it from, and stops with
// the fix first and the commit named.
func TestSession1sComposeRefusesAProgramOnlyTheWorkBranchHas(t *testing.T) {
	checkout := realPath(t.TempDir())
	files := laterFiles()
	delete(files, "scripts/check.sh")
	laterRepository(t, checkout, files, claudeLinks, nil)
	target := hookGit(t, checkout, "rev-parse", "HEAD")
	hookGit(t, checkout, "checkout", "--quiet", "-b", "qory/item")
	hookFile(t, checkout, "scripts/check.sh", "#!/bin/sh\nexit 0\n")
	hookGit(t, checkout, "add", "-A")
	hookGit(t, checkout, "commit", "--quiet", "-m", "an earlier stage's push")
	hookGit(t, checkout, "checkout", "--quiet", "--detach", target)
	var pinned hookPin
	_, err := laterCompose(t, checkout, "", func(o *composeOptions) { o.hooksAt = pinned.head(checkout) })
	want := "Commit the program of hooks[0].run: a hook runs the file as committed in git.\n" +
		"  hooks[0].run, scripts/check.sh, has no file in the commit " + target[:12] + ", which the run reads the hooks' programs from."
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("the compose: %v, want\n%s", err, want)
	}
	// With HEAD at the branch's commit, which has the program, the compose still checks it
	// in the commit it is given, and stops: it does not check at HEAD.
	hookGit(t, checkout, "checkout", "--quiet", "qory/item")
	_, err = laterCompose(t, checkout, "", func(o *composeOptions) { o.hooksAt = target })
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("the compose with HEAD on the branch: %v, want\n%s", err, want)
	}
}

// TestALaterRootRefusesWhatPointsOutsideIt is a copy of a commit whose module or link
// points outside the copy: a ../ path keeps the rule's line; an absolute link or path into
// the checkout, which session 1 read, gets the line that says to make it relative, which
// ends with [codeUsed] for a run from a run code. A place whose name has a newline and an
// escape byte, which an agent could make in the checkout, is printed quoted, on one line,
// in the line for the checkout and in the rule's line for a link out of both.
func TestALaterRootRefusesWhatPointsOutsideIt(t *testing.T) {
	checkout := realPath(t.TempDir())
	laterRepository(t, checkout, laterFiles(), claudeLinks, nil)
	const first = "Change an absolute link or path of the harness to a relative one inside the repository.\n" +
		"  Later sessions read the harness from the commit that session 1 used, and "
	link := filepath.Join(checkout, "harness", "skills", "x")
	odd := filepath.Join(checkout, "odd\n\x1b[31mname")
	if err := os.Mkdir(odd, 0o755); err != nil {
		t.Fatal(err)
	}
	// away is outside both the checkout and the copy, and nothing is there: an agent can
	// point a link of the checkout at a name that does not exist.
	away := filepath.Join(realPath(t.TempDir()), "odd\n\x1b[31mname")
	// tree stands for the copy's folder in a line, which each case makes anew.
	const tree = "<tree>"
	for _, c := range []struct {
		name     string
		path     string
		links    map[string]string
		fromCode bool
		want     string
	}{
		{"a ../ path", "../outside", nil, false, "move module local into the checkout"},
		{"an absolute link into the checkout", "harness", map[string]string{"harness/skills/y": link}, false,
			first + "the link harness/skills/y points outside it, to " + exports.Value(link, false)},
		{"a link to a name with control bytes", "harness", map[string]string{"harness/skills/y": odd}, false,
			first + "the link harness/skills/y points outside it, to " + strconv.Quote(exports.Value(odd, false))},
		{"a link out of the checkout to a name with control bytes", "harness", map[string]string{"harness/skills/y": away}, false,
			"replace the link harness/skills/y with a file inside the checkout " + tree + ". A run given a run key reads the files of a module or a stack that a file of the checkout lists only from inside the checkout, and harness/skills/y links to " + strconv.Quote(exports.Value(away, false)) + ", which is outside it"},
		{"an absolute path into the checkout", filepath.Join(checkout, "harness"), nil, false,
			first + "the path of module local points outside it, to " + exports.Value(filepath.Join(checkout, "harness"), false)},
		{"an absolute path from a run code", filepath.Join(checkout, "harness"), nil, true,
			first + "the path of module local points outside it, to " + exports.Value(filepath.Join(checkout, "harness"), false) + codeUsed},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := filepath.Join(realPath(t.TempDir()), "tree")
			if err := os.Mkdir(dir, 0o700); err != nil {
				t.Fatal(err)
			}
			files := laterFiles()
			files["qory.yaml"] = laterConfig(c.path)
			laterRepository(t, dir, files, c.links, nil)
			_, err := laterCompose(t, checkout, dir, func(o *composeOptions) { o.fromCode = c.fromCode })
			if strings.HasPrefix(c.want, "move") {
				if err == nil || !strings.HasPrefix(err.Error(), c.want) {
					t.Errorf("got %v\nwant the start %q", err, c.want)
				}
				return
			}
			if want := strings.Replace(c.want, tree, exports.Value(dir, false), 1); err == nil || err.Error() != want {
				t.Fatalf("got %q\nwant %q", err, want)
			}
			// The rule's line is a person's run's too, and keeps its length.
			if line, _, _ := strings.Cut("qory run: "+err.Error(), "\n"); strings.HasPrefix(c.want, "Change") && len(line) > 100 {
				t.Errorf("the first line has %d characters", len(line))
			}
		})
	}
}

// TestALaterRootRefusesAHarnessFileAboveIt is a copy of a commit with no harness file,
// in a folder whose parent has a qory.yaml with a harness section: the compose stops with
// the line that says to move the section into the repository, which ends with [codeUsed]
// for a run from a run code.
func TestALaterRootRefusesAHarnessFileAboveIt(t *testing.T) {
	checkout := realPath(t.TempDir())
	laterRepository(t, checkout, laterFiles(), claudeLinks, nil)
	parent := realPath(t.TempDir())
	hookFile(t, parent, "qory.yaml", "apiVersion: qory.dev/v1alpha1\nharness:\n  modules:\n    - name: local\n      source: {path: tree/harness}\n")
	files := laterFiles()
	delete(files, "qory.yaml")
	tree := filepath.Join(parent, "tree")
	if err := os.Mkdir(tree, 0o700); err != nil {
		t.Fatal(err)
	}
	laterRepository(t, tree, files, nil, nil)
	const want = "Move the harness section into the repository's qory.yaml.\n  Later sessions read only the files of the commit that session 1 used"
	for _, fromCode := range []bool{false, true} {
		_, err := laterCompose(t, checkout, tree, func(o *composeOptions) { o.fromCode = fromCode })
		w := want
		if fromCode {
			w += codeUsed
		}
		if err == nil || err.Error() != w {
			t.Errorf("from a run code %v: %v\nwant %q", fromCode, err, w)
		}
	}
}

// TestALaterRootWithNoReportOfSession1Stops: the compose of a later session whose stack
// has no name and that has no report of session 1 stops with the one line that asks for a
// bug report, of at most 100 characters with "qory run: ", and runs no git in the
// checkout for a name.
func TestALaterRootWithNoReportOfSession1Stops(t *testing.T) {
	checkout, tree := realPath(t.TempDir()), filepath.Join(realPath(t.TempDir()), "tree")
	if err := os.Mkdir(tree, 0o700); err != nil {
		t.Fatal(err)
	}
	laterRepository(t, tree, laterFiles(), claudeLinks, nil)
	laterRepository(t, checkout, laterFiles(), claudeLinks, nil)
	_, err := laterCompose(t, checkout, tree, func(o *composeOptions) { o.launched, o.fromCode = nil, true })
	const want = "Report a qory bug at github.com/qoryai/qory/issues: stack name missing" + codeUsed
	if err == nil || err.Error() != want {
		t.Errorf("got %v\nwant %q", err, want)
	}
	if line := "qory run: " + want; len(line) > 100 {
		t.Errorf("the line has %d characters", len(line))
	}
}

// gitLog puts a git on PATH that logs the folder it runs in and its arguments to the file
// it returns, one line each, a tab between them, and then runs the real git.
func gitLog(t *testing.T) string {
	t.Helper()
	real, err := exec.LookPath("git")
	if err != nil {
		t.Skip("no git")
	}
	bin, log := t.TempDir(), filepath.Join(t.TempDir(), "log")
	hookFile(t, bin, "git", "#!/bin/sh\nprintf '%s\\t%s\\n' \"$PWD\" \"$*\" >>'"+log+"'\nexec '"+real+"' \"$@\"\n")
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	return log
}

// gitsIn is the arguments of each git in the log of [gitLog] that ran in dir or a folder
// under it, in order.
func gitsIn(t *testing.T, log, dir string) []string {
	t.Helper()
	data, err := os.ReadFile(log)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	var args []string
	for line := range strings.Lines(string(data)) {
		pwd, arg, _ := strings.Cut(strings.TrimSuffix(line, "\n"), "\t")
		if pwd == dir || strings.HasPrefix(pwd, dir+string(filepath.Separator)) {
			args = append(args, arg)
		}
	}
	return args
}

// noGitIn fails t when the log of [gitLog] has a git that ran in dir or a folder under it.
func noGitIn(t *testing.T, log, dir string) {
	t.Helper()
	if args := gitsIn(t, log, dir); len(args) > 0 {
		t.Errorf("git ran in %s: %q", dir, args)
	}
}

// TestALaterSessionOfAHarnessDocumentTakesSession1sStackName is the compose of a later
// session of a run whose harness document has no name, from the run's folder: the stack's
// name is the one of session 1's report, not the one of the checkout's origin, and no git
// runs in the checkout, whose .git a session before could write.
func TestALaterSessionOfAHarnessDocumentTakesSession1sStackName(t *testing.T) {
	checkout := realPath(t.TempDir())
	laterRepository(t, checkout, laterFiles(), claudeLinks, nil)
	hookGit(t, checkout, "remote", "add", "origin", "https://forge.example/other/repo.git")
	run := realPath(t.TempDir())
	hookFile(t, run, "harness.yaml", "apiVersion: qory.dev/v1alpha1\nharness:\n  target: {runtime: claude}\n  modules:\n    - name: local\n      source: {path: local}\n")
	hookFile(t, run, "local/qory-module.yaml", "apiVersion: qory.dev/v1alpha1\nname: local\n")
	hookFile(t, run, "local/skills/x/SKILL.md", "---\nname: x\ndescription: X.\n---\n\nX.\n")
	log := gitLog(t)
	pr, err := laterCompose(t, checkout, "", func(o *composeOptions) {
		o.file, o.fromDocuments = filepath.Join(run, "harness.yaml"), true
		o.launched = &report.Report{Stack: "acme/app"}
	})
	if err != nil {
		t.Fatal(err)
	}
	if pr.rep.Stack != "acme/app" {
		t.Errorf("the stack's name is %q, want session 1's acme/app", pr.rep.Stack)
	}
	noGitIn(t, log, checkout)
}

// systemRun is an [openedRun] whose System is system; any other method panics.
type systemRun struct {
	openedRun
	system string
}

func (r systemRun) System() string { return r.system }

// noCopyLine is the stop of a failed copy of the repository path, which fits its line.
func noCopyLine(path string) string {
	return "Take the work item in again in Qory Apiary.\n  Later sessions need a copy of " + path +
		" as this run fetched it.\n  qory could not make the copy" + codeUsed
}

// copyCause is the start of the step's line with the cause of a failed copy of path.
func copyCause(path string) string {
	return "qory run: the copy of " + path + " for later sessions failed: "
}

// TestALaterTargetStopsWithNoCommit: a run that captured no commit stops a later session
// with the line that starts with its fix, and so does a capture that failed, with no
// words of the error. Each line has at most 98 characters: a repository path that does
// not fit is shortened, and the line after it has the full name. capture takes no commit
// for a run with a harness document, with no later session, with no target_version, or whose
// server sets no system or another one than the target's.
func TestALaterTargetStopsWithNoCommit(t *testing.T) {
	var none laterTarget
	err := none.ready(2)
	if want := "Set the workspace's harness in Qory Apiary, then take the work item in again.\n  Session 2 needs the commit that session 1 used, and this run has none" + codeUsed; err == nil || err.Error() != want {
		t.Errorf("no commit: %v\nwant %q", err, want)
	}
	const fits, long = "example-org/platform-shared-libraries-0001", "example-org/platform-team/shared/libraries/frontend-01"
	for path, want := range map[string]string{
		"acme/site": noCopyLine("acme/site"),
		fits:        noCopyLine(fits),
		long: "Take the work item in again in Qory Apiary.\n  Later sessions need a copy of example-o…rontend-01 as this run fetched it.\n" +
			"  The full name of example-o…rontend-01 is " + long + ".\n  qory could not make the copy" + codeUsed,
	} {
		for _, cause := range []error{
			errors.New("Fetch the repository again: the private git source of its steps failed.\nRepository acme/site: the copy of the commits by their ids failed: exit status 128."),
			&os.PathError{Op: "mkdir", Path: "/run/target-tree", Err: os.ErrExist},
		} {
			failed := laterTarget{commit: strings.Repeat("ab", 20), path: path, err: cause}
			err = failed.ready(3)
			if err == nil || err.Error() != want {
				t.Errorf("a failed copy of %s: %v\nwant %q", path, err, want)
				continue
			}
			for i, line := range strings.Split(err.Error(), "\n") {
				if n := utf8.RuneCountInString(line); n > 98 {
					t.Errorf("line %d of %q has %d characters", i+1, err, n)
				}
			}
		}
	}
	version := strings.Repeat("ab", 20)
	for _, c := range []struct {
		r   *codeRun
		run openedRun
	}{
		{nil, nil},
		{&codeRun{shared: false}, nil},
		{&codeRun{shared: true, harness: []byte("{}")}, nil},
		{&codeRun{shared: true}, nil},
		{&codeRun{shared: true, target: preparation.Target{System: "other.example", Path: "acme/site", Version: version}}, systemRun{system: "forge.example"}},
		{&codeRun{shared: true, target: preparation.Target{System: "forge.example", Path: "acme/site", Version: version}}, systemRun{}},
		// The systems are equal, so only the check for no system holds the capture back.
		{&codeRun{shared: true, target: preparation.Target{Path: "acme/site", Version: version}}, systemRun{}},
	} {
		var l laterTarget
		l.capture(t.Context(), c.r, c.r != nil && c.r.shared, c.run, "", proxygit.Proxy{}, io.Discard)
		if l.commit != "" || l.source != "" {
			t.Errorf("the run %+v captured %+v", c.r, l)
		}
	}
}

// TestARunKeysComposeReadsNoBaseBranch is session 1's compose of a run given a run key, in
// a checkout on the branch main whose qory.yaml sets worktree.base: qory runs no git in the
// checkout to read the base branch, the report has none, and the row of what the compose
// read from qory.yaml does not name worktree.base.
func TestARunKeysComposeReadsNoBaseBranch(t *testing.T) {
	checkout := realPath(t.TempDir())
	files := laterFiles()
	files["qory.yaml"] += "worktree:\n  base: main\n"
	laterRepository(t, checkout, files, claudeLinks, nil)
	log := gitLog(t)
	pr, err := laterCompose(t, checkout, "")
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(pr.rows, func(row [2]string) bool { return strings.HasPrefix(row[1], "qory.yaml  (") }) {
		t.Errorf("the compose has no row of what it read from qory.yaml: %q", pr.rows)
	}
	var body strings.Builder
	if err := pr.rep.PrintBody(&body); err != nil {
		t.Fatal(err)
	}
	if pr.rep.Worktree != nil || strings.Contains(body.String(), "base branch") {
		t.Errorf("the report has the base %+v:\n%s", pr.rep.Worktree, body.String())
	}
	// git's flags come before the command, so each command is matched with a space before it.
	if slices.ContainsFunc(gitsIn(t, log, checkout), func(args string) bool {
		return strings.Contains(" "+args+" ", " worktree list ") || strings.Contains(" "+args+" ", " symbolic-ref ") ||
			strings.Contains(" "+args+" ", " branch --show-current ")
	}) {
		t.Errorf("git ran in the checkout for the base: %q", gitsIn(t, log, checkout))
	}
	for _, row := range pr.rows {
		if strings.Contains(row[1], "worktree.base") {
			t.Errorf("the compose has the row %q", row)
		}
	}
}

// laterDocument makes the folders of a later session of a run whose harness is a harness
// document, under one folder: the checkout, work, a repository with files, and the run's
// folder, run, beside it, as qory's state directory is beside a pool's checkout, with the
// base stack and the module of [laterFiles] and the document harness.yaml, whose hook runs
// scripts/check.sh. It returns both folders and the checkout's HEAD.
func laterDocument(t *testing.T, files map[string]string) (checkout, run, head string) {
	t.Helper()
	parent := realPath(t.TempDir())
	checkout, run = filepath.Join(parent, "work"), filepath.Join(parent, "run")
	for _, dir := range []string{checkout, run} {
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	laterRepository(t, checkout, files, nil, nil)
	for path, content := range laterFiles() {
		if strings.HasPrefix(path, "base/") || strings.HasPrefix(path, "harness/") {
			hookFile(t, run, path, content)
		}
	}
	hookFile(t, run, "harness.yaml", laterConfig("harness"))
	return checkout, run, hookGit(t, checkout, "rev-parse", "HEAD")
}

// TestALaterHarnessDocumentsHookRunsNoGitInTheCheckout is the compose of a later session
// whose harness is a harness document in the run's folder, beside the checkout, with a
// program hook. A hook's run is a path from the document's folder, so the compose refuses it
// as outside the checkout before any git runs: no setting that a session before left in the
// checkout's .git can change the check, and the compose needs no reader for it. A run with
// ".." leads out of the checkout and is refused when the harness is read.
func TestALaterHarnessDocumentsHookRunsNoGitInTheCheckout(t *testing.T) {
	checkout, run, head := laterDocument(t, map[string]string{"scripts/check.sh": "#!/bin/sh\nexit 0\n"})
	log := gitLog(t)
	_, err := laterCompose(t, checkout, "", func(o *composeOptions) {
		o.file, o.fromDocuments = filepath.Join(run, "harness.yaml"), true
		o.launched = &report.Report{Stack: "site"}
		o.hooksAt = head
	})
	if err == nil || !strings.Contains(err.Error(), "Move the program into the checkout, or fix hooks[0].run.") {
		t.Errorf("the compose: %v, want the refusal of a program outside the checkout", err)
	}
	if gits := gitsIn(t, log, checkout); len(gits) != 0 {
		t.Errorf("git ran in the checkout: %q", gits)
	}
}

// dirRun is a [systemRun] whose Dir is dir.
type dirRun struct {
	systemRun
	dir string
}

func (r dirRun) Dir() string { return r.dir }

// TestALaterTargetStopsOnAFailedReadCopy: a failed copy of a read target stops a later
// session with the line that starts with its fix and has the read target's repository. A
// capture whose read target has no clone in the checkout keeps that stop, after the copy
// of the target's commit, and writes the cause as one line of the fetch step.
func TestALaterTargetStopsOnAFailedReadCopy(t *testing.T) {
	cause := errors.New("Fetch the repository again: the private git source of its steps failed.\nRepository acme/lib: the copy of the commits by their ids failed: exit status 128.")
	failed := laterTarget{commit: strings.Repeat("ab", 20), path: "acme/site", err: cause, failed: "acme/lib"}
	if err := failed.ready(2); err == nil || err.Error() != noCopyLine("acme/lib") {
		t.Errorf("a failed copy of a read target: %v\nwant %q", err, noCopyLine("acme/lib"))
	}

	checkout := realPath(t.TempDir())
	laterRepository(t, checkout, laterFiles(), nil, nil)
	version := hookGit(t, checkout, "rev-parse", "HEAD")
	r := &codeRun{shared: true, target: preparation.Target{System: "forge.example", Path: "acme/site", Version: version,
		Reads: []preparation.Read{{System: "forge.example", Path: "acme/lib"}}}}
	var l laterTarget
	var fetch strings.Builder
	l.capture(t.Context(), r, true, dirRun{systemRun{system: "forge.example"}, realPath(t.TempDir())}, checkout, proxygit.Proxy{}, &fetch)
	if l.commit != version || l.failed != "acme/lib" || len(l.reads) != 0 {
		t.Fatalf("the capture is %+v, want the target's commit and a failed acme/lib", l)
	}
	if want := copyCause("acme/lib") + "repository acme/lib: the read of HEAD failed: the clone has no .git folder\n"; fetch.String() != want {
		t.Errorf("the fetch step's lines are %q, want %q", fetch.String(), want)
	}
	if err := l.ready(2); err == nil || err.Error() != noCopyLine("acme/lib") {
		t.Errorf("a read target with no clone: %v\nwant %q", err, noCopyLine("acme/lib"))
	}
}

// TestALaterTargetCopiesEachReadTargetWithACommit is a checkout with the clones of the
// read targets acme/lib, acme/empty, an empty repository, and acme/tools, and documents
// that list the target acme/site as a read target too. The capture copies acme/lib and
// acme/tools at the commits of their clones, numbered by their place in the fetch, and
// nothing of acme/site, which the fetch cloned as the target, or of acme/empty, which has
// no file. After a commit in the clone of acme/lib, the root has both read targets as the
// fetch cloned them, and no folder of acme/empty. A root whose folder exists already stops
// with the line of a failed copy of the target, with no path of the machine.
func TestALaterTargetCopiesEachReadTargetWithACommit(t *testing.T) {
	checkout, runDir := realPath(t.TempDir()), realPath(t.TempDir())
	laterRepository(t, checkout, laterFiles(), nil, nil)
	version := hookGit(t, checkout, "rev-parse", "HEAD")
	clone := func(path string) string {
		dir := filepath.Join(checkout, ".qory", "repositories", filepath.FromSlash(path))
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		return dir
	}
	lib, tools := clone("acme/lib"), clone("acme/tools")
	laterRepository(t, lib, map[string]string{"README.md": "acme/lib\n"}, nil, nil)
	laterRepository(t, tools, map[string]string{"README.md": "acme/tools\n"}, nil, nil)
	hookGit(t, clone("acme/empty"), "init", "--quiet", "-b", "main")
	libCommit, toolsCommit := hookGit(t, lib, "rev-parse", "HEAD"), hookGit(t, tools, "rev-parse", "HEAD")
	var reads []preparation.Read
	for _, path := range []string{"acme/site", "acme/lib", "acme/empty", "acme/tools"} {
		reads = append(reads, preparation.Read{System: "forge.example", Path: path})
	}
	r := &codeRun{shared: true, target: preparation.Target{System: "forge.example", Path: "acme/site", Version: version, Reads: reads}}
	var l laterTarget
	l.capture(t.Context(), r, true, dirRun{systemRun{system: "forge.example"}, runDir}, checkout, proxygit.Proxy{}, io.Discard)
	want := []laterRead{
		{"acme/lib", libCommit, filepath.Join(runDir, "read-source-1")},
		{"acme/tools", toolsCommit, filepath.Join(runDir, "read-source-3")},
	}
	if l.err != nil || !slices.Equal(l.reads, want) {
		t.Fatalf("the capture has %+v, %v, want %+v", l.reads, l.err, want)
	}
	if _, err := os.Lstat(filepath.Join(runDir, "read-source-2")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("acme/empty has a copy: %v", err)
	}
	if err := l.ready(2); err != nil {
		t.Fatal(err)
	}

	hookFile(t, lib, "README.md", "changed\n")
	hookGit(t, lib, "commit", "--quiet", "-am", "agent")
	tree, err := l.root(t.Context(), dirRun{dir: runDir}, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	reposDir := filepath.Join(tree, ".qory", "repositories")
	for path, text := range map[string]string{"acme/lib": "acme/lib\n", "acme/tools": "acme/tools\n"} {
		if got, err := os.ReadFile(filepath.Join(reposDir, filepath.FromSlash(path), "README.md")); err != nil || string(got) != text {
			t.Errorf("the copy of %s has the README.md %q, %v, want %q", path, got, err, text)
		}
	}
	if _, err := os.Lstat(filepath.Join(reposDir, "acme", "empty")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the root has a folder of acme/empty: %v", err)
	}

	taken := realPath(t.TempDir())
	if err := os.Mkdir(filepath.Join(taken, laterTreeDir), 0o700); err != nil {
		t.Fatal(err)
	}
	again := laterTarget{commit: l.commit, path: l.path, source: l.source, reads: l.reads}
	var compose strings.Builder
	_, err = again.root(t.Context(), dirRun{dir: taken}, &compose)
	if err == nil || err.Error() != noCopyLine("acme/site") || strings.Contains(err.Error(), taken) {
		t.Errorf("a root whose folder exists: %v\nwant %q", err, noCopyLine("acme/site"))
	}
	// The cause is printed as a line of a program's text, cut after 200 characters.
	if line := compose.String(); !strings.HasPrefix(line, copyCause("acme/site")+"making the folder of the commit's files failed: mkdir ") ||
		strings.Count(line, "\n") != 1 {
		t.Errorf("the compose step's lines are %q, want one line with the cause", line)
	}
}

// TestALaterRootRefusesAQoryLinkOfTheCommit is a commit whose .qory is a link to a folder
// outside it, and a run with a read target: the root stops with the line of a failed copy
// of the commit, the compose step's line has the cause, and nothing is made in the folder
// that .qory links to.
func TestALaterRootRefusesAQoryLinkOfTheCommit(t *testing.T) {
	checkout, outside, runDir := realPath(t.TempDir()), t.TempDir(), realPath(t.TempDir())
	laterRepository(t, checkout, laterFiles(), map[string]string{".qory": outside}, nil)
	version := hookGit(t, checkout, "rev-parse", "HEAD")
	l := laterTarget{commit: version, path: "acme/site", source: filepath.Join(runDir, laterSourceDir),
		reads: []laterRead{{path: "acme/lib", commit: version, source: filepath.Join(runDir, "read-source-1")}}}
	if err := preparation.TargetSource(t.Context(), checkout, os.Environ(), "forge.example", preparation.Target{Path: "acme/site", Version: version}, proxygit.Proxy{}, l.source); err != nil {
		t.Fatal(err)
	}
	var compose strings.Builder
	_, err := l.root(t.Context(), dirRun{dir: runDir}, &compose)
	if want := noCopyLine("acme/site"); err == nil || err.Error() != want {
		t.Errorf("got %v\nwant %q", err, want)
	}
	if want := copyCause("acme/site") + "the commit's .qory is not a folder\n"; compose.String() != want {
		t.Errorf("the compose step's lines are %q, want %q", compose.String(), want)
	}
	if entries, err := os.ReadDir(outside); err != nil || len(entries) != 0 {
		t.Errorf("the folder that .qory links to has %v, %v", entries, err)
	}
	if l.tree != "" {
		t.Errorf("the root kept the tree %s", l.tree)
	}
}
