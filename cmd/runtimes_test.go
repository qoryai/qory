package cmd_test

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/qoryai/qory/cmd"
	"github.com/qoryai/qory/internal/ui"
)

// codexLinks are the paths Codex CLI reads, and claudeLink is the one Claude Code reads.
var (
	codexLinks = []string{".codex", ".agents/skills", "AGENTS.override.md"}
	claudeLink = ".claude"
)

// retarget rewrites the runtime line of the stack in the checkout.
func retarget(t *testing.T, root, runtime string) {
	t.Helper()
	file := filepath.Join(root, "qory.yaml")
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	out := strings.Replace(string(data), "runtime: claude", "runtime: "+runtime, 1)
	if out == string(data) {
		t.Fatalf("the fixture stack has no runtime line to rewrite:\n%s", data)
	}
	if err := os.WriteFile(file, []byte(out), 0o644); err != nil {
		t.Fatal(err)
	}
}

// TestComposeForSeveralRuntimesFromTheStack is a target that names two runtimes: one
// checkout, two agents, one composed tree.
func TestComposeForSeveralRuntimesFromTheStack(t *testing.T) {
	root := newCheckout(t)
	copyFixture(t, "two-modules", root)
	retarget(t, root, "[claude, codex]")
	out, err := run(t, "harness", "compose")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	wants(t, out, ui.Mark+" acme/app · claude, codex", "composed 8 entries from 2 modules")
	wantsRow(t, out, "claude", claudeLink+"  .claude/rules  .mcp.json")
	wantsRow(t, out, "codex", strings.Join(codexLinks, "  "))
	linkedFor(t, root, "claude", "codex")
	for _, dir := range []string{"claude", "codex"} {
		if _, err := os.Stat(filepath.Join(root, ".qory", "harness", dir)); err != nil {
			t.Errorf("the home lacks %s: %v", dir, err)
		}
	}
}

// TestComposeForSeveralRuntimesFromTheFlag is the same target given on the command line.
func TestComposeForSeveralRuntimesFromTheFlag(t *testing.T) {
	root := newCheckout(t)
	copyFixture(t, "two-modules", root)
	out, err := run(t, "hc", "--runtime", "claude, codex")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	wants(t, out, ui.Mark+" acme/app · claude, codex")
	linkedFor(t, root, "claude", "codex")
}

// TestComposeKeepsARuntimeComposedEarlier is the switch mid-branch: composing for Codex in a
// checkout that already runs Claude Code leaves both agents working.
func TestComposeKeepsARuntimeComposedEarlier(t *testing.T) {
	root := newCheckout(t)
	copyFixture(t, "two-modules", root)
	if out, err := run(t, "hc"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	out, err := run(t, "hc", "--runtime", "codex")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	wants(t, out, ui.Mark+" acme/app · codex", "(composed here by a previous compose, refreshed)")
	wantsRow(t, out, "claude", claudeLink+"  .claude/rules  .mcp.json  (composed here by a previous compose, refreshed)")
	linkedFor(t, root, "claude", "codex")
	// The report names every runtime the home holds, the target first.
	if rep := readReport(t, root); !slices.Equal(rep.Target.Runtimes, []string{"codex", "claude"}) {
		t.Errorf("report runtimes = %q", rep.Target.Runtimes)
	}
	if out, err := run(t, "hi"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	} else {
		wants(t, out, ui.Mark+" acme/app · codex, claude")
	}
}

// linkedFor checks the links of the runtimes named: the directory links with one child
// each runtime always writes, and the file links.
func linkedFor(t *testing.T, root string, runtimes ...string) {
	t.Helper()
	for _, r := range runtimes {
		switch r {
		case "claude":
			dirLinks(t, root, claudeLink, "settings.json", "skills")
		case "codex":
			dirLinks(t, root, ".codex", "config.toml")
			dirLinks(t, root, filepath.Join(".agents", "skills"), "review")
			linkTarget(t, root, "AGENTS.override.md")
		default:
			t.Fatalf("linkedFor knows no runtime %s", r)
		}
	}
}

// TestRemoveOneRuntimeKeepsTheOther is the switch back: a checkout composed for both
// drops Codex and keeps Claude Code working, and dropping the last runtime takes the
// harness with it.
func TestRemoveOneRuntimeKeepsTheOther(t *testing.T) {
	root := newCheckout(t)
	copyFixture(t, "two-modules", root)
	if out, err := run(t, "hc", "--runtime", "claude,codex"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	out, err := run(t, "hr", "--runtime", "codex")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	wants(t, out, "removed .codex", "removed .agents/skills", "removed AGENTS.override.md", "removed .qory/harness/codex")
	lacks(t, out, "removed .claude", "removed .qory\n")
	gone(t, root, append([]string{".agents", ".qory/harness/codex"}, codexLinks...)...)
	linkedFor(t, root, "claude")
	if rep := readReport(t, root); !slices.Equal(rep.Target.Runtimes, []string{"claude"}) {
		t.Errorf("report runtimes = %q after dropping codex", rep.Target.Runtimes)
	}
	if out, err := run(t, "hi"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	} else {
		wants(t, out, ui.Mark+" acme/app · claude opus")
	}

	out, err = run(t, "hr", "--runtime", "claude")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	wants(t, out, "removed .claude", "removed .qory")
	gone(t, root, claudeLink, ".qory/harness")

	out, err = run(t, "hr", "--runtime", "codex")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	wants(t, out, "nothing composed here for codex")
	if out, err := run(t, "hr", "--runtime", "nope"); err == nil || !strings.Contains(err.Error(), `runtime "nope" is not one this qory renders`) {
		t.Errorf("remove --runtime nope: %v\n%s", err, out)
	}
}

// TestRemoveOneRuntimeTakesTheInputsCopy leaves a run's copies of inputs.json and
// outputs.json, and its key-shapes.json, in a home composed for both runtimes, as a run
// that was killed does, so a check reports the home as stale. remove --runtime codex takes
// the three files, the check is up to date again, and Claude Code stays composed.
func TestRemoveOneRuntimeTakesTheInputsCopy(t *testing.T) {
	root := newCheckout(t)
	copyFixture(t, "two-modules", root)
	if out, err := run(t, "hc", "--runtime", "claude,codex"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	writeFile(t, filepath.Join(root, ".qory", "harness", "inputs.json"), `{"qory": {}}`+"\n")
	writeFile(t, filepath.Join(root, ".qory", "harness", "outputs.json"), "[]\n")
	writeFile(t, filepath.Join(root, ".qory", "harness", "key-shapes.json"), `{"shapes": []}`+"\n")
	if err := os.Chmod(filepath.Join(root, ".qory", "harness", "key-shapes.json"), 0o444); err != nil {
		t.Fatal(err)
	}
	out, err := run(t, "hc", "--check")
	if cmd.ExitCode(err) != cmd.ExitStale {
		t.Fatalf("check with the copy: exit %d, want %d\n%s", cmd.ExitCode(err), cmd.ExitStale, out)
	}
	wantsRow(t, out, "inputs.json", "extra")
	wantsRow(t, out, "outputs.json", "extra")
	wantsRow(t, out, "key-shapes.json", "extra")
	out, err = run(t, "hr", "--runtime", "codex")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	wants(t, out, "removed .qory/harness/codex", "removed .qory/harness/inputs.json", "removed .qory/harness/outputs.json", "removed .qory/harness/key-shapes.json")
	gone(t, root, ".qory/harness/inputs.json")
	gone(t, root, ".qory/harness/outputs.json")
	gone(t, root, ".qory/harness/key-shapes.json")
	linkedFor(t, root, "claude")
	if out, err := run(t, "hc", "--check"); err != nil {
		t.Errorf("check after the remove: %v\n%s", err, out)
	}
}

// TestRemoveOneRuntimeStopsAtAFolderForTheInputsCopy puts a folder with a file in it where
// a run keeps its copy of inputs.json, or of outputs.json, or its key-shapes.json: remove
// --runtime codex stops with its fix and exit 4 before it removes anything, so codex stays
// composed and the report still lists it.
func TestRemoveOneRuntimeStopsAtAFolderForTheInputsCopy(t *testing.T) {
	for _, file := range []string{"inputs.json", "outputs.json", "key-shapes.json"} {
		t.Run(file, func(t *testing.T) {
			root := newCheckout(t)
			copyFixture(t, "two-modules", root)
			if out, err := run(t, "hc", "--runtime", "claude,codex"); err != nil {
				t.Fatalf("%v\n%s", err, out)
			}
			writeFile(t, filepath.Join(root, ".qory", "harness", file, "kept"), "a file\n")
			out, err := run(t, "hr", "--runtime", "codex")
			want := "Remove the folder .qory/harness/" + file + ", then run the command again.\n" +
				"  A run keeps a file of that name there, and qory removes only that file."
			if err == nil || err.Error() != want || cmd.ExitCode(err) != cmd.ExitForeign {
				t.Errorf("remove: %v (exit %d)\nwant: %s (exit %d)\n%s", err, cmd.ExitCode(err), want, cmd.ExitForeign, out)
			}
			lacks(t, out, "removed")
			linkedFor(t, root, "claude", "codex")
			if _, err := os.Stat(filepath.Join(root, ".qory", "harness", file, "kept")); err != nil {
				t.Errorf("the folder lost its file: %v", err)
			}
			if rep := readReport(t, root); !slices.Equal(rep.Target.Runtimes, []string{"claude", "codex"}) {
				t.Errorf("report runtimes = %q, want claude and codex", rep.Target.Runtimes)
			}
		})
	}
}

// TestRemoveARuntimeNotComposedPassesAFolderForTheInputsCopy puts a folder where a run
// keeps its copy of inputs.json in a home that holds claude alone: remove --runtime codex
// removes nothing, so it does not stop at the folder, says that nothing is composed for
// codex, and leaves the folder.
func TestRemoveARuntimeNotComposedPassesAFolderForTheInputsCopy(t *testing.T) {
	root := newCheckout(t)
	copyFixture(t, "two-modules", root)
	if out, err := run(t, "hc", "--runtime", "claude"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	kept := filepath.Join(root, ".qory", "harness", "inputs.json", "kept")
	writeFile(t, kept, "a file\n")
	out, err := run(t, "hr", "--runtime", "codex")
	if err != nil {
		t.Fatalf("remove: %v\n%s", err, out)
	}
	wants(t, out, "nothing composed here for codex")
	if _, err := os.Stat(kept); err != nil {
		t.Errorf("the folder lost its file: %v", err)
	}
	linkedFor(t, root, "claude")
}

// TestRemoveTakesEveryRuntimesLinks pins that one remove cleans a checkout composed for
// several runtimes, whichever one the stack last targeted.
func TestRemoveTakesEveryRuntimesLinks(t *testing.T) {
	root := newCheckout(t)
	copyFixture(t, "two-modules", root)
	before := snapshot(t, root)
	if out, err := run(t, "hc", "--runtime", "claude,codex"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	out, err := run(t, "hr")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	wants(t, out, "removed "+claudeLink, "removed .codex", "removed .mcp.json", "removed .qory")
	gone(t, root, append([]string{claudeLink, ".mcp.json", ".qory/harness", ".agents"}, codexLinks...)...)
	if got := withoutHomeLock(snapshot(t, root)); len(got) != len(before) {
		t.Errorf("the checkout holds %d paths, %d before the compose", len(got), len(before))
	}
}

// TestComposeRefusesATargetItCannotRender covers the flag forms a person mistypes.
func TestComposeRefusesATargetItCannotRender(t *testing.T) {
	for _, c := range []struct{ name, runtime, want string }{
		{"an unknown runtime in a list", "claude,nope", `runtime "nope" is not one this qory renders`},
		{"the same runtime twice", "claude,claude", "List claude once in --runtime."},
		{"an empty name", "claude,", "Remove the empty name from --runtime."},
	} {
		t.Run(c.name, func(t *testing.T) {
			root := newCheckout(t)
			copyFixture(t, "two-modules", root)
			out, err := run(t, "hc", "--runtime", c.runtime)
			if err == nil {
				t.Fatalf("the compose was accepted:\n%s", out)
			}
			if !strings.Contains(err.Error(), c.want) {
				t.Errorf("error = %q, want it to name %q", err, c.want)
			}
			if _, err := os.Stat(filepath.Join(root, ".qory")); err == nil {
				t.Error("a refused compose wrote .qory")
			}
		})
	}
}

// TestRemoveSaysNothingWasComposed keeps the verb honest in a checkout it never touched.
func TestRemoveSaysNothingWasComposed(t *testing.T) {
	newCheckout(t)
	out, err := run(t, "harness", "remove")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	wants(t, out, "nothing composed here")
	lacks(t, out, "removed")
}

// TestRemoveOneRuntimeLeavesWhatTheOtherShares is codex and opencode, which both read
// .agents/skills and AGENTS.md: dropping one leaves those for the other.
func TestRemoveOneRuntimeLeavesWhatTheOtherShares(t *testing.T) {
	root := newCheckout(t)
	copyFixture(t, "two-modules", root)
	if out, err := run(t, "hc", "--runtime", "codex,opencode"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	out, err := run(t, "hr", "--runtime", "codex")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	wants(t, out, "removed .codex", "removed AGENTS.override.md")
	lacks(t, out, "removed .agents/skills", "removed AGENTS.md")
	dirLinks(t, root, filepath.Join(".agents", "skills"), "review")
	linkTarget(t, root, "AGENTS.md")
	dirLinks(t, root, ".opencode", "opencode.json")
}

// TestComposeAModuleWithoutSkills links every place a runtime reads, a kind directory
// nothing fills included, so a module of instructions alone composes for a runtime that
// reads skills from .agents/skills.
func TestComposeAModuleWithoutSkills(t *testing.T) {
	root := newCheckout(t)
	writeManifest(t, filepath.Join(root, "harness"), "own")
	writeFile(t, filepath.Join(root, "harness", "AGENTS.md"), "# Only instructions\n")
	writeOwnStack(t, root, "apiVersion: qory.dev/v1alpha1\ntarget:\n  runtime: any\nmodules:\n  - name: own\n    source: {path: harness}\n")
	out, err := run(t, "hc")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	wants(t, out, "composed 0 entries from 1 module")
	linkTarget(t, root, "AGENTS.md")
	if info, err := os.Stat(filepath.Join(root, ".qory", "harness", "skills")); err != nil || !info.IsDir() {
		t.Errorf("the home has no skills directory: %v", err)
	}
}
