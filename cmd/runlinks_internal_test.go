package cmd

import (
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/qoryai/qory/internal/exports"
	"github.com/qoryai/qory/internal/render"
	"github.com/qoryai/qory/internal/report"
	"github.com/qoryai/qory/internal/ui"
)

// runLinkConfig is a qory.yaml whose module local, in mods/local, is linked as harness.
const runLinkConfig = "apiVersion: qory.dev/v1alpha1\nharness:\n  target: {runtime: claude}\n  modules:\n" +
	"    - name: local\n      source: {path: mods/local}\n      link: harness\n"

// runLinkCompose composes, as a later session of a run given a run key does, from a run
// code when fromCode is set, the checkout at checkout into a home of the test with links
// into the checkout.
func runLinkCompose(t *testing.T, checkout string, force, fromCode bool) error {
	t.Helper()
	return runLinkComposeIn(t, checkout, filepath.Join(t.TempDir(), "home"), force, fromCode)
}

// runLinkComposeIn is [runLinkCompose] into the home at home, so a second compose finds the
// report of the first.
func runLinkComposeIn(t *testing.T, checkout, home string, force, fromCode bool) error {
	t.Helper()
	return linkCompose(t, checkout, home, keyedRun(&force, fromCode))
}

// keyedRun is the options of a later session of a run given a run key, from a run code
// when fromCode is set, with force as --force would set it, nil for none.
func keyedRun(force *bool, fromCode bool) composeOptions {
	return composeOptions{run: true, inCheckout: true, fromCode: fromCode, force: force, launched: &report.Report{Stack: "acme/app"}}
}

// linkCompose composes with o the checkout at checkout into the home at home, with links
// into the checkout.
func linkCompose(t *testing.T, checkout, home string, o composeOptions) error {
	t.Helper()
	o.at = &places{root: checkout, home: home, report: reportFor(home), links: true}
	_, err := composeHome(io.Discard, io.Discard, o)
	return err
}

// linkStepGits is the gits of [gitsIn] that are not the compose's, which runs git rev-parse
// --show-toplevel to find the checkout and git status --porcelain to see whether a module's
// folder has changes, before the link step: what is left ran in the link step.
func linkStepGits(gits []string) []string {
	return slices.DeleteFunc(slices.Clone(gits), func(args string) bool {
		return strings.HasSuffix(args, " rev-parse --show-toplevel") || strings.HasSuffix(args, " status --porcelain -- .")
	})
}

// findsExcludeWithGit reports whether gits has the git that finds the exclude file, which
// the link step runs unless it runs no git, see [render.WithNoGit].
func findsExcludeWithGit(gits []string) bool {
	return slices.ContainsFunc(gits, func(args string) bool { return strings.HasSuffix(args, " rev-parse --git-path info/exclude") })
}

// TestARunsLinkStepRefusesAForeignPathWithNoTrackedRead is a run whose module link goes
// where the repository has a file, a folder or a link that it committed, unchanged, with
// force off and on: the compose stops with the line that starts with its fix and says what
// stands there, the path stays, and the verb with force would replace each of them. A
// link's target with a newline and an escape byte is quoted, and a run with a run key and
// no run code is not told to take a work item in again. No run with a run key reaches this
// step today, see [composeOptions.inCheckout]'s guard; the test reaches it with places that
// locateRun never returns. It pins that no git that reads what git tracks at the path, git
// ls-files or git status --ignored, runs in the checkout, that with force on the link step
// runs no git there at all, see [linkStepGits], and that with force off it still runs git
// rev-parse --git-path info/exclude there. The compose runs its gits either way; the test
// logs them.
func TestARunsLinkStepRefusesAForeignPathWithNoTrackedRead(t *testing.T) {
	const end = ", where qory writes a link to the harness, and a run replaces nothing that qory did not write"
	const odd = "x\n\x1b[31m"
	for _, c := range []struct {
		name     string
		files    map[string]string
		links    map[string]string
		config   string
		fromCode bool
		want     string
	}{
		{"a file", map[string]string{"harness": "mine\n"}, nil, runLinkConfig, true,
			textForeignInRunCode + "\n  harness is a file" + end + codeUsed},
		{"a folder", map[string]string{"harness/own.txt": "mine\n"}, nil, runLinkConfig, true,
			textForeignInRunCode + "\n  harness is a folder" + end + codeUsed},
		{"a link", nil, map[string]string{"harness": "elsewhere"}, runLinkConfig, true,
			textForeignInRunCode + "\n  harness is a link to elsewhere" + end + codeUsed},
		{"a link to an odd target", nil, map[string]string{"harness": odd}, runLinkConfig, true,
			textForeignInRunCode + "\n  harness is a link to " + strconv.Quote(odd) + end + codeUsed},
		{"a link with a run key alone", nil, map[string]string{"harness": "elsewhere"}, runLinkConfig, false,
			textForeignInRunKey + "\n  harness is a link to elsewhere" + end},
	} {
		for _, force := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, force %t", c.name, force), func(t *testing.T) {
				checkout := realPath(t.TempDir())
				files := map[string]string{
					"qory.yaml":                    c.config,
					"mods/local/qory-module.yaml":  "apiVersion: qory.dev/v1alpha1\nname: local\n",
					"mods/local/skills/x/SKILL.md": "---\nname: x\ndescription: X.\n---\n\nX.\n",
				}
				for path, content := range c.files {
					files[path] = content
				}
				laterRepository(t, checkout, files, c.links, nil)
				log := gitLog(t)
				err := runLinkCompose(t, checkout, force, c.fromCode)
				if err == nil || err.Error() != c.want {
					t.Fatalf("got %v\nwant %q", err, c.want)
				}
				if code := ExitCode(err); code != ExitForeign {
					t.Errorf("exit %d, want %d", code, ExitForeign)
				}
				for path, content := range c.files {
					if got, err := os.ReadFile(filepath.Join(checkout, path)); err != nil || string(got) != content {
						t.Errorf("%s did not stay: %q, %v", path, got, err)
					}
				}
				for path, target := range c.links {
					if got, err := os.Readlink(filepath.Join(checkout, path)); err != nil || got != target {
						t.Errorf("the link %s did not stay: %q, %v", path, got, err)
					}
				}
				// Whether git tracks the path and has it changed is git ls-files and git status
				// --ignored, see [checkout.Restorable] and [checkout.Changes].
				gits := gitsIn(t, log, checkout)
				if slices.ContainsFunc(gits, func(args string) bool {
					return strings.Contains(args, " ls-files ") || strings.Contains(args, " --ignored ")
				}) {
					t.Errorf("git read what it tracks in the checkout: %q", gits)
				}
				left := linkStepGits(gits)
				switch {
				case force && len(left) > 0:
					t.Errorf("the link step ran git in the checkout under force: %q", left)
				case !force && !findsExcludeWithGit(left):
					t.Errorf("the link step did not find the exclude file with git with force off: %q", left)
				}
				t.Logf("the gits that ran in the checkout: %q", gits)
			})
		}
	}
}

// TestARunsLinkStepUnderForceRunsNoGit is a run with force on whose module has
// instructions, then a second compose into the same home after they are gone: the first
// writes the module's link and .claude's, the rule .claude/rules/qory-harness.md among
// them, and their exclude lines and the qory folder's in .git/info/exclude; the second
// removes the rule's link and leaves its line; and the link step of neither runs git in
// the checkout, see [linkStepGits]. A person's compose with force, not a run, still finds
// the exclude file with git. A checkout whose .git is a file that names the git folder
// elsewhere, as a worktree's does, stops the link step with the line that starts with its
// fix, and names the file that sets harness.force when a file sets it; the exclude file in
// the git folder stays as it was. No run with a run key reaches this step today, see
// [composeOptions.inCheckout]'s guard.
func TestARunsLinkStepUnderForceRunsNoGit(t *testing.T) {
	files := map[string]string{
		"qory.yaml":                    runLinkConfig,
		"mods/local/qory-module.yaml":  "apiVersion: qory.dev/v1alpha1\nname: local\n",
		"mods/local/skills/x/SKILL.md": "---\nname: x\ndescription: X.\n---\n\nX.\n",
	}
	t.Run("links written, then one removed", func(t *testing.T) {
		checkout := realPath(t.TempDir())
		// The module's instructions make claude's rules, which .claude/rules links.
		withRules := maps.Clone(files)
		withRules["mods/local/AGENTS.md"] = "# Rules\n"
		laterRepository(t, checkout, withRules, nil, nil)
		// A link is qory's when it goes into the checkout's qory folder, see [render.OwnLink].
		home := filepath.Join(checkout, ".qory", "harness")
		log := gitLog(t)
		if err := runLinkComposeIn(t, checkout, home, true, true); err != nil {
			t.Fatal(err)
		}
		for _, path := range []string{"harness", ".claude/skills", ".claude/rules/qory-harness.md"} {
			if _, err := os.Readlink(filepath.Join(checkout, path)); err != nil {
				t.Errorf("no link at %s: %v", path, err)
			}
		}
		exclude := filepath.Join(checkout, ".git", "info", "exclude")
		first, err := os.ReadFile(exclude)
		if err != nil {
			t.Fatal(err)
		}
		for _, line := range []string{"/.qory", "/harness", "/.claude/skills", "/.claude/rules/qory-harness.md"} {
			if !slices.Contains(strings.Split(string(first), "\n"), line) {
				t.Errorf("the exclude file has no line %s: %q", line, first)
			}
		}
		gits := gitsIn(t, log, checkout)
		hookGit(t, checkout, "rm", "--quiet", "mods/local/AGENTS.md")
		hookGit(t, checkout, "commit", "--quiet", "-m", "no instructions")
		before := len(gitsIn(t, log, checkout))
		if err := runLinkComposeIn(t, checkout, home, true, true); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Lstat(filepath.Join(checkout, ".claude", "rules", "qory-harness.md")); !os.IsNotExist(err) {
			t.Errorf("the link at .claude/rules/qory-harness.md stayed: %v", err)
		}
		if _, err := os.Readlink(filepath.Join(checkout, ".claude", "skills")); err != nil {
			t.Errorf("the link at .claude/skills went: %v", err)
		}
		if got, err := os.ReadFile(exclude); err != nil || string(got) != string(first) {
			t.Errorf("the exclude file is %q, %v, want %q as before", got, err, first)
		}
		gits = append(gits, gitsIn(t, log, checkout)[before:]...)
		if left := linkStepGits(gits); len(left) > 0 {
			t.Errorf("the link step ran git in the checkout: %q", left)
		}
		t.Logf("the gits that ran in the checkout: %q", gits)
	})
	t.Run("a person's compose with force finds the exclude file with git", func(t *testing.T) {
		checkout := realPath(t.TempDir())
		laterRepository(t, checkout, files, nil, nil)
		log := gitLog(t)
		force := true
		if err := linkCompose(t, checkout, filepath.Join(checkout, ".qory", "harness"), composeOptions{force: &force}); err != nil {
			t.Fatal(err)
		}
		if gits := gitsIn(t, log, checkout); !findsExcludeWithGit(gits) {
			t.Errorf("the link step did not find the exclude file with git: %q", gits)
		}
	})
	for _, c := range []struct {
		name     string
		fromCode bool
		fromFile bool // force from the user's qory.yaml, not from the option
		fix      string
		used     string
	}{
		{"a .git that is a file, from a run code", true, false, textGitFolderInRunCode, codeUsed},
		{"a .git that is a file, with a run key alone and force from a file", false, true, textGitFolderInRunKey, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			checkout := realPath(t.TempDir())
			laterRepository(t, checkout, files, nil, nil)
			gitDir := filepath.Join(realPath(t.TempDir()), "git")
			if err := os.Rename(filepath.Join(checkout, ".git"), gitDir); err != nil {
				t.Fatal(err)
			}
			hookFile(t, checkout, ".git", "gitdir: "+gitDir+"\n")
			exclude := filepath.Join(gitDir, "info", "exclude")
			was, _ := os.ReadFile(exclude)
			configHome := realPath(t.TempDir())
			t.Setenv("XDG_CONFIG_HOME", configHome)
			var force *bool
			at := ""
			if c.fromFile {
				file := filepath.Join(configHome, "qory", "qory.yaml")
				hookFile(t, configHome, "qory/qory.yaml", "apiVersion: qory.dev/v1alpha1\nharness:\n  force: true\n")
				at = "\n  harness.force is in " + exports.HidePath(ui.Short(file, checkout)) + "."
			} else {
				on := true
				force = &on
			}
			log := gitLog(t)
			err := linkCompose(t, checkout, filepath.Join(t.TempDir(), "home"), keyedRun(force, c.fromCode))
			want := c.fix + "\n  .git is not a folder, and under force a run writes to .git only when it is the plain folder of a clone" + c.used + at
			if err == nil || err.Error() != want {
				t.Fatalf("got %v\nwant %q", err, want)
			}
			if code := ExitCode(err); code != 1 {
				t.Errorf("exit %d, want 1", code)
			}
			if _, err := os.Lstat(filepath.Join(checkout, "harness")); !os.IsNotExist(err) {
				t.Errorf("a link at harness: %v", err)
			}
			if got, _ := os.ReadFile(exclude); string(got) != string(was) {
				t.Errorf("the exclude file in the git folder is %q, was %q", got, was)
			}
			gits := gitsIn(t, log, checkout)
			if left := linkStepGits(gits); len(left) > 0 {
				t.Errorf("the link step ran git in the checkout: %q", left)
			}
			t.Logf("the gits that ran in the checkout: %q", gits)
		})
	}
}

// TestARunsLinkRefusalSaysWhatItCanTell is the run's refusal of its link step for a path
// that the step finds under a folder that is a link, for a path outside the checkout, and
// for a path that is gone: each gets the run's line, with the fix first, and a path with a
// newline and an escape byte is quoted.
func TestARunsLinkRefusalSaysWhatItCanTell(t *testing.T) {
	root := realPath(t.TempDir())
	const end = ", where qory writes a link to the harness, and a run replaces nothing that qory did not write"
	for _, c := range []struct {
		name    string
		foreign render.ForeignPathError
		want    string
	}{
		{"under a linked folder", render.ForeignPathError{Path: filepath.Join(root, ".claude", "skills"), Above: true},
			"  .claude/skills is under a folder that is a link"},
		{"outside the checkout", render.ForeignPathError{Path: "/elsewhere/skills"},
			"  /elsewhere/skills is in the way"},
		{"an odd path that is gone", render.ForeignPathError{Path: filepath.Join(root, "x\n\x1b[31m")},
			"  " + strconv.Quote("x\n\x1b[31m") + " is in the way"},
	} {
		t.Run(c.name, func(t *testing.T) {
			err := foreignInRun(&c.foreign, root, codeUsed)
			if want := textForeignInRunCode + "\n" + c.want + end + codeUsed; err.Error() != want {
				t.Errorf("got %q\nwant %q", err, want)
			}
		})
	}
}
