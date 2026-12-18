package cmd_test

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/qoryai/qory/cmd"
	"github.com/qoryai/qory/internal/report"
)

// linkedCheckout is the two-modules fixture with the core module linked as harness and a
// harness directory of the checkout's own at that path, committed.
func linkedCheckout(t *testing.T) string {
	t.Helper()
	root := newCheckout(t)
	copyFixture(t, "two-modules", root)
	writeOwnStack(t, root, linkedStack)
	writeFile(t, filepath.Join(root, "harness", "own.txt"), "mine\n")
	runGit(t, root, "add", "-A")
	runGit(t, root, "commit", "-q", "-m", "own harness")
	return root
}

// refusal runs a compose with args that has to be refused for a path qory did not write,
// with the foreign exit status, and returns the refusal's text.
func refusal(t *testing.T, args ...string) string {
	t.Helper()
	out, err := run(t, append([]string{"harness", "compose"}, args...)...)
	if err == nil {
		t.Fatalf("composed over the checkout's own path:\n%s", out)
	}
	if code := cmd.ExitCode(err); code != cmd.ExitForeign {
		t.Fatalf("exit %d, want %d: %v", code, cmd.ExitForeign, err)
	}
	return err.Error()
}

// wantsText fails unless got is want.
func wantsText(t *testing.T, got, want string) {
	t.Helper()
	if got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
}

// keptByThePrintedCompose runs the command on the first line of text, the refusal of a
// compose in the checkout at root, as printed, and checks that it composes, leaves the
// harness path and git's status as they were, removes every link into .qory that the
// stopped compose wrote, and that a plain launch and --check then work.
func keptByThePrintedCompose(t *testing.T, root, text string) {
	t.Helper()
	first, _, _ := strings.Cut(text, "\n")
	_, line, found := strings.Cut(first, ": qory ")
	if !found {
		t.Fatalf("no command on the first line: %q", first)
	}
	harness, err := os.Lstat(filepath.Join(root, "harness"))
	if err != nil {
		t.Fatal(err)
	}
	before := gitOut(t, root, "status", "--porcelain", "--untracked-files=all")
	if out, err := run(t, strings.Fields(line)...); err != nil {
		t.Fatalf("%s: %v\n%s", line, err, out)
	}
	if after, err := os.Lstat(filepath.Join(root, "harness")); err != nil || after.Mode() != harness.Mode() {
		t.Errorf("harness changed: %v", err)
	}
	if after := gitOut(t, root, "status", "--porcelain", "--untracked-files=all"); after != before {
		t.Errorf("git status changed:\n%s\nwant:\n%s", after, before)
	}
	noLinkIntoQory(t, root)
	if out, err := run(t, "harness", "launch"); err != nil {
		t.Errorf("launch: %v\n%s", err, out)
	}
	if out, err := run(t, "harness", "compose", "--check"); err != nil {
		t.Errorf("compose --check: %v\n%s", err, out)
	}
}

// noLinkIntoQory fails the test for each link into .qory in the checkout at root.
func noLinkIntoQory(t *testing.T, root string) {
	t.Helper()
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && (d.Name() == ".git" || d.Name() == ".qory") {
			return filepath.SkipDir
		}
		if d.Type()&fs.ModeSymlink != 0 {
			if target, _ := os.Readlink(path); strings.Contains(target, ".qory") {
				t.Errorf("link left in the checkout: %s -> %s", path, target)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// TestRefusalOfATrackedDirectorySaysHowToKeepIt is the harness directory of the checkout,
// tracked and unmodified, where a module link goes: the refusal starts with the compose
// that keeps it, names the path relative to the checkout, and says what --force would do.
// The printed compose works.
func TestRefusalOfATrackedDirectorySaysHowToKeepIt(t *testing.T) {
	root := linkedCheckout(t)
	text := refusal(t)
	wantsText(t, text, "To keep harness as it is, compose with no links in the checkout: qory harness compose --no-links\n"+
		"harness is a tracked directory, not a link qory wrote.\n"+
		"It has no local changes, so --force would delete it and write a link in its place.\n"+
		"Until git checkout -- harness restores it, git status lists it as changed.\n"+
		"To keep it on every compose, set harness.links: none in qory.yaml.")
	keptByThePrintedCompose(t, root, text)
}

// TestRefusalNamesTheComposeThatReplacedThePath is the harness directory a compose
// replaced under --force and that has been restored since, as a pull does: the refusal
// says the report lists it as replaced, without guessing what restored it.
func TestRefusalNamesTheComposeThatReplacedThePath(t *testing.T) {
	root := linkedCheckout(t)
	if out, err := run(t, "harness", "compose", "--force"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if err := os.Remove(filepath.Join(root, "harness")); err != nil {
		t.Fatal(err)
	}
	runGit(t, root, "checkout", "--", "harness")
	wantsText(t, refusal(t), "To keep harness as it is, compose with no links in the checkout: qory harness compose --no-links\n"+
		"harness is a tracked directory, not a link qory wrote.\n"+
		"A previous compose replaced it (the report lists it as replaced); it has been restored since.\n"+
		"It has no local changes, so --force would delete it again and write a link in its place.\n"+
		"Until git checkout -- harness restores it, git status lists it as changed.\n"+
		"To keep it on every compose, set harness.links: none in qory.yaml.")
}

// TestRefusalNamesTheChangedFiles is the tracked harness directory with a change: the
// refusal says --force would not replace it and why, and names the changed file, with or
// without --force. The printed compose keeps the change.
func TestRefusalNamesTheChangedFiles(t *testing.T) {
	root := linkedCheckout(t)
	writeFile(t, filepath.Join(root, "harness", "own.txt"), "mine, edited\n")
	wantsText(t, refusal(t), "To keep harness as it is, compose with no links in the checkout: qory harness compose --no-links\n"+
		"harness is a tracked directory, not a link qory wrote.\n"+
		"--force would not replace it either: it has uncommitted changes, which git checkout -- would not bring back: harness/own.txt.\n"+
		"To keep it on every compose, set harness.links: none in qory.yaml.")
	text := refusal(t, "--force")
	wantsText(t, text, "To keep harness as it is, compose with no links in the checkout: qory harness compose --no-links\n"+
		"harness is a tracked directory, not a link qory wrote.\n"+
		"--force does not replace it: it has uncommitted changes, which git checkout -- would not bring back: harness/own.txt.\n"+
		"To keep it on every compose, set harness.links: none in qory.yaml.")
	keptByThePrintedCompose(t, root, text)
	if got, err := os.ReadFile(filepath.Join(root, "harness", "own.txt")); err != nil || string(got) != "mine, edited\n" {
		t.Errorf("harness/own.txt = %q, %v", got, err)
	}
}

// TestRefusalPrintsTheStackFileGiven is the tracked harness directory with a change,
// composed with -f: the command the refusal prints names the same stack file, and works.
func TestRefusalPrintsTheStackFileGiven(t *testing.T) {
	root := linkedCheckout(t)
	writeFile(t, filepath.Join(root, "harness", "own.txt"), "mine, edited\n")
	stack := filepath.Join(root, "qory.yaml")
	text := refusal(t, "-f", stack)
	wantsText(t, text, "To keep harness as it is, compose with no links in the checkout: qory harness compose -f "+stack+" --no-links\n"+
		"harness is a tracked directory, not a link qory wrote.\n"+
		"--force would not replace it either: it has uncommitted changes, which git checkout -- would not bring back: harness/own.txt.\n"+
		"To keep it on every compose, set harness.links: none in qory.yaml.")
	keptByThePrintedCompose(t, root, text)
}

// TestRefusalPrintsTheComposeFlagsGiven is the tracked harness directory with a change,
// composed with --runtime, --model, --effort, two --tier flags, --tier-effort and --home:
// the command the refusal prints has each of them, and composes for that runtime, model
// and effort. A --check then needs the same flags: a plain one exits 6.
func TestRefusalPrintsTheComposeFlagsGiven(t *testing.T) {
	root := linkedCheckout(t)
	writeFile(t, filepath.Join(root, "harness", "own.txt"), "mine, edited\n")
	text := refusal(t, "--runtime", "codex", "--model", "example-model", "--effort", "high", "--tier", "light=example-small", "--tier", "thinking=example-large", "--tier-effort", "light=low", "--home", ".qory/harness")
	first, _, _ := strings.Cut(text, "\n")
	wantsText(t, first, "To keep harness as it is, compose with no links in the checkout: qory harness compose --runtime codex --model example-model --effort high --tier light=example-small --tier thinking=example-large --tier-effort light=low --home .qory/harness --no-links")
	_, line, _ := strings.Cut(first, ": qory ")
	if out, err := run(t, strings.Fields(line)...); err != nil {
		t.Fatalf("%s: %v\n%s", line, err, out)
	}
	if rep := readReport(t, root); !slices.Equal(rep.Target.Runtimes, report.Runtimes{"codex"}) || rep.Target.Model != "example-model" || rep.Target.Effort != "high" {
		t.Errorf("the printed compose wrote the target %+v, want codex, example-model and high", rep.Target)
	}
	if got, err := os.ReadFile(filepath.Join(root, "harness", "own.txt")); err != nil || string(got) != "mine, edited\n" {
		t.Errorf("harness/own.txt = %q, %v", got, err)
	}
	if out, err := run(t, "harness", "compose", "--check"); cmd.ExitCode(err) != cmd.ExitStale {
		t.Errorf("a plain --check after the printed compose returned %v, want exit %d\n%s", err, cmd.ExitStale, out)
	}
	if out, err := run(t, "harness", "compose", "--check", "--runtime", "codex", "--model", "example-model", "--effort", "high", "--tier", "light=example-small", "--tier", "thinking=example-large", "--tier-effort", "light=low"); err != nil {
		t.Errorf("a --check with the same flags: %v\n%s", err, out)
	}
}

// TestRefusalUnderLinksCheckoutPrintsTheSameCompose is the tracked harness directory with
// a change under harness.links: checkout in the machine's qory.yaml: the refusal prints
// the same compose, which works there too, and its last line names that file. With the
// value changed to none there, a plain compose keeps the directory.
func TestRefusalUnderLinksCheckoutPrintsTheSameCompose(t *testing.T) {
	root := linkedCheckout(t)
	machineConfig(t, "harness: {links: checkout}\n")
	writeFile(t, filepath.Join(root, "harness", "own.txt"), "mine, edited\n")
	text := refusal(t)
	wantsText(t, text, "To keep harness as it is, compose with no links in the checkout: qory harness compose --no-links\n"+
		"harness is a tracked directory, not a link qory wrote.\n"+
		"--force would not replace it either: it has uncommitted changes, which git checkout -- would not bring back: harness/own.txt.\n"+
		"To keep it on every compose, change harness.links: checkout to harness.links: none in ~/.config/qory/qory.yaml.")
	keptByThePrintedCompose(t, root, text)
	machineConfig(t, "harness: {links: none}\n")
	keptByAPlainCompose(t, root)
}

// TestRefusalsLinksNoneKeepsThePathOnEveryCompose is the tracked harness directory with a
// change, and harness.links: none set in the checkout's qory.yaml as the refusal's last
// line says: a plain compose, and the one after it, keep the directory and its change.
func TestRefusalsLinksNoneKeepsThePathOnEveryCompose(t *testing.T) {
	root := linkedCheckout(t)
	writeFile(t, filepath.Join(root, "harness", "own.txt"), "mine, edited\n")
	refusal(t)
	writeOwnStack(t, root, linkedStack+"links: none\n")
	keptByAPlainCompose(t, root)
	keptByAPlainCompose(t, root)
	if got, err := os.ReadFile(filepath.Join(root, "harness", "own.txt")); err != nil || string(got) != "mine, edited\n" {
		t.Errorf("harness/own.txt = %q, %v", got, err)
	}
}

// keptByAPlainCompose runs qory harness compose with no flag in the checkout at root and
// checks that it composes, and that the harness path stays a directory with no link into
// .qory anywhere in the checkout.
func keptByAPlainCompose(t *testing.T, root string) {
	t.Helper()
	if out, err := run(t, "harness", "compose"); err != nil {
		t.Fatalf("plain compose: %v\n%s", err, out)
	}
	if info, err := os.Lstat(filepath.Join(root, "harness")); err != nil || !info.IsDir() {
		t.Fatalf("harness is no longer a directory: %v", err)
	}
	noLinkIntoQory(t, root)
}

// TestRefusalCapsTheFilesItNames is the tracked harness directory with seven files git
// does not track: the refusal names five and counts the rest.
func TestRefusalCapsTheFilesItNames(t *testing.T) {
	root := linkedCheckout(t)
	for i := 1; i <= 7; i++ {
		writeFile(t, filepath.Join(root, "harness", fmt.Sprintf("new%d.txt", i)), "new\n")
	}
	wantsText(t, refusal(t), "To keep harness as it is, compose with no links in the checkout: qory harness compose --no-links\n"+
		"harness is a tracked directory, not a link qory wrote.\n"+
		"--force would not replace it either: it contains files git does not track, which git checkout -- would not bring back: "+
		"harness/new1.txt, harness/new2.txt, harness/new3.txt, harness/new4.txt, harness/new5.txt, and 2 more.\n"+
		"To keep it on every compose, set harness.links: none in qory.yaml.")
}

// TestRefusalOfAnUntrackedDirectorySaysForceRefusesIt is a harness directory git does not
// track: --force would not replace it, since git could not restore it. The printed
// compose works.
func TestRefusalOfAnUntrackedDirectorySaysForceRefusesIt(t *testing.T) {
	root := newCheckout(t)
	copyFixture(t, "two-modules", root)
	writeOwnStack(t, root, linkedStack)
	writeFile(t, filepath.Join(root, "harness", "own.txt"), "mine\n")
	text := refusal(t)
	wantsText(t, text, "To keep harness as it is, compose with no links in the checkout: qory harness compose --no-links\n"+
		"harness is a directory git does not track, not a link qory wrote.\n"+
		"--force would not replace it either: git does not track it, so git checkout -- could not restore it.\n"+
		"To keep it on every compose, set harness.links: none in qory.yaml.")
	keptByThePrintedCompose(t, root, text)
}

// TestRefusalOfALinkElsewhereNamesItsTarget is a symlink at harness that points somewhere
// else: the refusal names the target, and the untracked link is not one --force replaces.
func TestRefusalOfALinkElsewhereNamesItsTarget(t *testing.T) {
	root := newCheckout(t)
	copyFixture(t, "two-modules", root)
	writeOwnStack(t, root, linkedStack)
	if err := os.Symlink("docs", filepath.Join(root, "harness")); err != nil {
		t.Fatal(err)
	}
	wantsText(t, refusal(t), "To keep harness as it is, compose with no links in the checkout: qory harness compose --no-links\n"+
		"harness is a link to docs, not a link qory wrote.\n"+
		"--force would not replace it either: git does not track it, so git checkout -- could not restore it.\n"+
		"To keep it on every compose, set harness.links: none in qory.yaml.")
}

// TestRefusalUnderExtendsNamesTheMachinesFile is a checkout whose qory.yaml extends a base
// stack that links a module as harness, with a tracked harness directory that has a
// change: the compose reads no harness key of that qory.yaml, so the refusal's last line
// names the machine's qory.yaml, and with harness.links: none set there a plain compose
// keeps the directory and its change.
func TestRefusalUnderExtendsNamesTheMachinesFile(t *testing.T) {
	tree, _ := runnerTree(t)
	root := fleetCheckout(t, "qory.yaml", "  target: {runtime: claude}\n")
	rel, err := filepath.Rel(root, filepath.Join(tree, "nextjs-15"))
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(root, "qory.yaml"), "harness:\n  extends: {path: "+rel+"}\n  target: {runtime: claude}\n  modules:\n    - name: app\n      source: {path: ./modules/app}\n")
	writeFile(t, filepath.Join(root, "harness", "own.txt"), "mine\n")
	runGit(t, root, "add", "-A")
	runGit(t, root, "commit", "-q", "-m", "harness directory")
	writeFile(t, filepath.Join(root, "harness", "own.txt"), "mine, edited\n")
	wantsText(t, refusal(t), "To keep harness as it is, compose with no links in the checkout: qory harness compose --no-links\n"+
		"harness is a tracked directory, not a link qory wrote.\n"+
		"--force would not replace it either: it has uncommitted changes, which git checkout -- would not bring back: harness/own.txt.\n"+
		"To keep it on every compose, set harness.links: none in ~/.config/qory/qory.yaml.")
	machineConfig(t, "harness: {links: none}\n")
	keptByAPlainCompose(t, root)
	if got, err := os.ReadFile(filepath.Join(root, "harness", "own.txt")); err != nil || string(got) != "mine, edited\n" {
		t.Errorf("harness/own.txt = %q, %v", got, err)
	}
}

// TestARunFromAnotherFolderPrintsItsHome is a qory run from a folder outside the checkout,
// with --home set to the checkout's .qory/harness, whose report links the checkout into
// it, and the tracked harness directory with a change back at its path: the run stops at
// the path, and the compose it prints has --home, so it composes that checkout.
func TestARunFromAnotherFolderPrintsItsHome(t *testing.T) {
	root := linkedCheckout(t)
	if out, err := run(t, "harness", "compose", "--force"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if err := os.Remove(filepath.Join(root, "harness")); err != nil {
		t.Fatal(err)
	}
	runGit(t, root, "checkout", "--", "harness")
	writeFile(t, filepath.Join(root, "harness", "own.txt"), "mine, edited\n")
	home := filepath.Join(root, ".qory", "harness")
	t.Chdir(t.TempDir())
	t.Setenv("QORY_RUN_KEY", "")
	out, err := run(t, "run", "claude", "--home", home, "--", "-p", "hi")
	if cmd.ExitCode(err) != cmd.ExitForeign {
		t.Fatalf("run returned %v (exit %d), want exit %d\n%s", err, cmd.ExitCode(err), cmd.ExitForeign, out)
	}
	wants(t, err.Error(), "To keep harness as it is, compose with no links in the checkout: qory harness compose --runtime claude --home "+home+" --no-links\n")
}
