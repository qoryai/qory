package cmd_test

import (
	"encoding/json"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/qoryai/qory/cmd"
	"github.com/qoryai/qory/internal/checkout"
	"github.com/qoryai/qory/internal/render"
	"github.com/qoryai/qory/internal/report"
	"github.com/qoryai/qory/internal/stack"
	"github.com/qoryai/qory/internal/ui"
)

// TestComposeWritesTheHomeAndLinksIt composes a two-module stack in a git checkout and
// checks what the person sees and what is left on disk: the title, the count, the home, the
// report, and one relative link that resolves.
func TestComposeWritesTheHomeAndLinksIt(t *testing.T) {
	root := newCheckout(t)
	copyFixture(t, "two-modules", root)

	out, err := run(t, "harness", "compose")
	if err != nil {
		t.Fatal(err)
	}
	wants(t, out,
		ui.Mark+" acme/app · claude opus",
		"composed 8 entries from 2 modules",
	)
	// The links are printed under the runtime that needs them.
	wantsRow(t, out, "home", ".qory/harness")
	wantsRow(t, out, "claude", ".claude  .claude/rules  .mcp.json")
	// Without --verbose the entries stay out of the output.
	lacks(t, out, "skills/e2e", "output-styles/terse")

	home := filepath.Join(root, ".qory", "harness")
	for _, name := range []string{"AGENTS.md", "claude/rules/qory-harness.md", "claude/settings.json", "claude/skills/test", "skills/test", "modules/core/scripts/db.py"} {
		if _, err := os.Stat(filepath.Join(home, name)); err != nil {
			t.Errorf("home lacks %s: %v", name, err)
		}
	}
	// .claude is a real directory, one link per file the home's claude directory holds.
	targets := dirLinks(t, root, ".claude", "skills", "agents", "commands", "output-styles", "hooks", "settings.json")
	if targets["settings.json"] != filepath.Join("..", ".qory", "harness", "claude", "settings.json") {
		t.Errorf(".claude/settings.json links to %q", targets["settings.json"])
	}
	// .claude/rules is a real directory too, and its qory-harness.md leads to the home's
	// AGENTS.md. No CLAUDE.md is written.
	rules := dirLinks(t, root, filepath.Join(".claude", "rules"), "qory-harness.md")
	if rules["qory-harness.md"] != filepath.Join("..", "..", ".qory", "harness", "claude", "rules", "qory-harness.md") {
		t.Errorf(".claude/rules/qory-harness.md links to %q", rules["qory-harness.md"])
	}
	if data, err := os.ReadFile(filepath.Join(root, ".claude", "rules", "qory-harness.md")); err != nil || !strings.Contains(string(data), "# Core") {
		t.Errorf(".claude/rules/qory-harness.md = %q, %v", data, err)
	}
	gone(t, root, ".claude/CLAUDE.md")
	gone(t, home, "claude/CLAUDE.md")
	if target := linkTarget(t, root, ".mcp.json"); target != filepath.Join(".qory", "harness", "claude", "mcp.json") {
		t.Errorf(".mcp.json links to %q", target)
	}

	rep, err := report.Read(filepath.Join(root, ".qory", "harness-report.json"))
	if err != nil {
		t.Fatal(err)
	}
	if rep.Version != report.Version {
		t.Errorf("report version = %d, want %d", rep.Version, report.Version)
	}
	if rep.Stack != "acme/app" || !slices.Equal(rep.Target.Runtimes, []string{"claude"}) || rep.Target.Model != "opus" {
		t.Errorf("report stack %q, target %+v", rep.Stack, rep.Target)
	}
	if rep.Checkout != root || rep.Home != home {
		t.Errorf("report checkout %q, home %q", rep.Checkout, rep.Home)
	}
	if len(rep.Modules) != 2 || rep.Modules[0].Name != "core" || rep.Modules[1].Name != "nextjs" {
		t.Errorf("report modules = %+v", rep.Modules)
	}
	entries := map[string]string{}
	for _, e := range rep.Entries {
		entries[e.Kind+"/"+e.Name] = e.Module
	}
	if !maps.Equal(entries, twoModuleEntries) {
		t.Errorf("report entries = %v, want %v", entries, twoModuleEntries)
	}
}

// TestComposeDryRunWritesNothing checks that --dry-run prints the report and leaves the
// checkout exactly as it found it: no qory directory and no link. The home is built in one
// temporary stage, which is gone after.
func TestComposeDryRunWritesNothing(t *testing.T) {
	root := newCheckout(t)
	copyFixture(t, "two-modules", root)
	before := snapshot(t, root)
	stages := watchStages(t)

	out, err := run(t, "harness", "compose", "--dry-run")
	if err != nil {
		t.Fatal(err)
	}
	stagesGone(t, *stages, 1)
	wants(t, out,
		ui.Mark+" acme/app · claude opus",
		"Modules",
		"Entries",
		"working-tree",
		"dry run: nothing written",
	)
	if got := entryTable(out); !maps.Equal(got, twoModuleEntries) {
		t.Errorf("printed entries = %v, want %v", got, twoModuleEntries)
	}
	lacks(t, out, "composed 7 entries")

	if _, err := os.Lstat(filepath.Join(root, ".qory")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf(".qory: %v, want it absent", err)
	}
	if !maps.Equal(snapshot(t, root), before) {
		t.Error("the dry run changed the checkout")
	}
}

// watchStages makes every check and dry run of the test build in a new folder under the
// test's temporary folder, and returns the list of those folders, in the order they were
// made.
func watchStages(t *testing.T) *[]string {
	t.Helper()
	var stages []string
	t.Cleanup(cmd.SetCheckStage(func() (string, string, error) {
		tmp, err := os.MkdirTemp(tempDir(t), "stage-")
		stages = append(stages, tmp)
		return tmp, filepath.Join(tmp, "home"), err
	}))
	return &stages
}

// stagesGone checks that the command took want stages and that none of their folders is
// left.
func stagesGone(t *testing.T, stages []string, want int) {
	t.Helper()
	if len(stages) != want {
		t.Errorf("took %d stages, want %d", len(stages), want)
	}
	for _, s := range stages {
		if _, err := os.Lstat(s); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("stage folder %s: %v, want it removed", s, err)
		}
	}
}

// TestComposeDryRunStopsWhereComposeStops sets up what the build of the home refuses: an
// agent file whose frontmatter is not closed, a link where the home goes, and a file
// where the home goes. The dry run checks the home's path and builds the home in a
// temporary stage, so it stops with the error the compose stops with and leaves the
// checkout as it was. A stage it took is gone after.
func TestComposeDryRunStopsWhereComposeStops(t *testing.T) {
	for _, c := range []struct {
		name   string
		setup  func(t *testing.T, root string)
		prefix string // the start of the error
		stages int    // the stages the dry run takes: none when the home's path stops it
	}{
		{"an agent file the build refuses", func(t *testing.T, root string) {
			writeFile(t, filepath.Join(root, "modules", "core", "agents", "reviewer.md"), "---\nname: reviewer\ndescription: reviews\n")
		}, "Fix the frontmatter of the agent ", 1},
		{"a link where the home goes", func(t *testing.T, root string) {
			elsewhere := filepath.Join(tempDir(t), "elsewhere")
			if err := os.Mkdir(elsewhere, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.Mkdir(filepath.Join(root, ".qory"), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(elsewhere, filepath.Join(root, ".qory", "harness")); err != nil {
				t.Fatal(err)
			}
		}, filepath.Join(".qory", "harness") + " links to ", 0},
		{"a file where the home goes", func(t *testing.T, root string) {
			writeFile(t, filepath.Join(root, ".qory", "harness"), "a file\n")
		}, filepath.Join(".qory", "harness") + " is not a link qory wrote", 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			root := newCheckout(t)
			copyFixture(t, "two-modules", root)
			c.setup(t, root)
			before := snapshot(t, root)
			stages := watchStages(t)

			out, dryErr := run(t, "harness", "compose", "--dry-run")
			if dryErr == nil {
				t.Fatalf("the dry run passed:\n%s", out)
			}
			if got := strings.TrimPrefix(dryErr.Error(), root+string(filepath.Separator)); !strings.HasPrefix(got, c.prefix) {
				t.Errorf("dry run: %v, want it to start with %q", dryErr, c.prefix)
			}
			lacks(t, out, "dry run: nothing written")
			stagesGone(t, *stages, c.stages)
			if !maps.Equal(snapshot(t, root), before) {
				t.Error("the dry run changed the checkout")
			}

			_, err := run(t, "harness", "compose")
			if err == nil || err.Error() != dryErr.Error() {
				t.Errorf("compose: %v\nwant the dry run's: %v", err, dryErr)
			}
		})
	}
}

// TestComposeDryRunListsTheEnvOfEveryRuntime composes for claude, whose launch gets the
// modules' variables, then dry runs for codex. The home will hold both runtimes, so the
// dry run's Env table lists claude's variables, as the report of the compose does.
func TestComposeDryRunListsTheEnvOfEveryRuntime(t *testing.T) {
	root := newCheckout(t)
	copyFixture(t, "two-modules", root)
	if out, err := run(t, "harness", "compose"); err != nil {
		t.Fatalf("compose: %v\n%s", err, out)
	}
	rows := []string{
		"Env",
		"A  core  default, module core, settings/claude/settings.json",
		"B  1     default, module nextjs, settings/claude/settings.json",
	}
	before := snapshot(t, root)

	out, err := run(t, "harness", "compose", "--runtime", "codex", "--dry-run")
	if err != nil {
		t.Fatalf("dry run: %v\n%s", err, out)
	}
	wants(t, out, append(rows, "dry run: nothing written")...)
	if !maps.Equal(snapshot(t, root), before) {
		t.Error("the dry run changed the checkout or the home")
	}

	if out, err := run(t, "harness", "compose", "--runtime", "codex"); err != nil {
		t.Fatalf("compose for codex: %v\n%s", err, out)
	}
	out, err = run(t, "harness", "inspect")
	if err != nil {
		t.Fatalf("inspect: %v\n%s", err, out)
	}
	wants(t, out, rows...)
}

// TestComposeFlags covers the flags one at a time: a stack outside the discovery path,
// another runtime than the stack's target, another model, and one line per entry.
func TestComposeFlags(t *testing.T) {
	tests := []struct {
		name  string
		setup func(t *testing.T, root string) []string
		want  []string
		check func(t *testing.T, root, out string)
	}{
		{
			name: "-f reads a stack outside the discovery path, for the runtime the flag names",
			setup: func(t *testing.T, _ string) []string {
				return []string{"harness", "compose", "-f", writeSoloStack(t), "--runtime", "claude"}
			},
			want: []string{ui.Mark + " acme/app · claude", "composed 2 entries from 1 module"},
			check: func(t *testing.T, root, out string) {
				wantsRow(t, out, "claude", ".claude")
				lacks(t, out, ".mcp.json")
				rep := readReport(t, root)
				if len(rep.Modules) != 1 || rep.Modules[0].Name != "solo" {
					t.Errorf("report modules = %+v", rep.Modules)
				}
				if rep.Modules[0].Pin != "working-tree" || rep.Modules[0].Dirty {
					t.Errorf("module pin %q, dirty %v", rep.Modules[0].Pin, rep.Modules[0].Dirty)
				}
				if filepath.Dir(rep.File) == root {
					t.Errorf("report file %q is inside the checkout", rep.File)
				}
				dirLinks(t, root, ".claude", "skills", "commands")
			},
		},
		{
			name: "--runtime renders for another runtime than the target",
			setup: func(t *testing.T, root string) []string {
				copyFixture(t, "two-modules", root)
				return []string{"harness", "compose", "--runtime", "codex"}
			},
			want: []string{
				ui.Mark + " acme/app · codex opus",
				"composed 8 entries from 2 modules",
			},
			check: func(t *testing.T, root, out string) {
				wantsRow(t, out, "codex", ".codex  .agents/skills  AGENTS.override.md")
				if got := fieldRows(out)["skipped"]; !slices.Equal(got, []string{"commands/ship  (no place in codex)", "output-styles/terse  (no place in codex)"}) {
					t.Errorf("skipped = %q", got)
				}
				if rep := readReport(t, root); !slices.Equal(rep.Target.Runtimes, []string{"codex"}) {
					t.Errorf("report runtimes = %q", rep.Target.Runtimes)
				}
				if targets := dirLinks(t, root, ".codex", "config.toml", "agents"); targets["config.toml"] != filepath.Join("..", ".qory", "harness", "codex", "config.toml") {
					t.Errorf(".codex/config.toml links to %q", targets["config.toml"])
				}
				if targets := dirLinks(t, root, filepath.Join(".agents", "skills"), "review", "test", "e2e"); targets["review"] != filepath.Join("..", "..", ".qory", "harness", "skills", "review") {
					t.Errorf(".agents/skills/review links to %q", targets["review"])
				}
				if target := linkTarget(t, root, "AGENTS.override.md"); target != filepath.Join(".qory", "harness", "AGENTS.md") {
					t.Errorf("AGENTS.override.md links to %q", target)
				}
				if _, err := os.Stat(filepath.Join(root, ".qory", "harness", "codex", "config.toml")); err != nil {
					t.Errorf("home lacks codex/config.toml: %v", err)
				}
				gone(t, root, ".claude")
			},
		},
		{
			name: "--model writes another model than the target",
			setup: func(t *testing.T, root string) []string {
				copyFixture(t, "two-modules", root)
				return []string{"harness", "compose", "--model", "sonnet-9"}
			},
			want: []string{ui.Mark + " acme/app · claude sonnet-9"},
			check: func(t *testing.T, root, _ string) {
				if rep := readReport(t, root); rep.Target.Model != "sonnet-9" {
					t.Errorf("report model = %q", rep.Target.Model)
				}
				var settings struct {
					Model string         `json:"model"`
					Env   map[string]any `json:"env"`
				}
				data, err := os.ReadFile(filepath.Join(root, ".qory", "harness", "claude", "settings.json"))
				if err != nil {
					t.Fatal(err)
				}
				if err := json.Unmarshal(data, &settings); err != nil {
					t.Fatal(err)
				}
				if settings.Model != "sonnet-9" {
					t.Errorf("settings model = %q", settings.Model)
				}
				// The variables are the launch's, never the settings'.
				if settings.Env != nil {
					t.Errorf("settings env = %v, want none", settings.Env)
				}
			},
		},
		{
			name: "-v prints one line per entry",
			setup: func(t *testing.T, root string) []string {
				copyFixture(t, "two-modules", root)
				return []string{"harness", "compose", "-v"}
			},
			want: []string{"composed 8 entries from 2 modules"},
			check: func(t *testing.T, _, out string) {
				if got := entryTable(out); !maps.Equal(got, twoModuleEntries) {
					t.Errorf("printed entries = %v, want %v", got, twoModuleEntries)
				}
			},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			root := newCheckout(t)
			args := tc.setup(t, root)
			out, err := run(t, args...)
			if err != nil {
				t.Fatalf("%v\n%s", err, out)
			}
			wants(t, out, tc.want...)
			tc.check(t, root, out)
		})
	}
}

// TestComposeRefuses covers what a compose says no to before it writes anything: a
// checkout with no stack to discover, a stack of a format this qory does not read, and
// an exclude that names nothing.
func TestComposeRefuses(t *testing.T) {
	tests := []struct {
		name    string
		fixture string
		wantErr []string
	}{
		{
			name:    "no stack in the checkout or above it",
			wantErr: []string{"Add a " + stack.FileName + ", or a harness section to qory.yaml or harness.yaml.", "ancestor directory you own"},
		},
		{
			name:    "a stack of another format",
			fixture: "unknown-api-version",
			wantErr: []string{"Set apiVersion to qory.dev/v1alpha1.", "qory.yaml.", `This qory reads qory.dev/v1alpha1, and apiVersion is "qory.dev/v2".`},
		},
		{
			name:    "an exclude that selects nothing the module ships",
			fixture: "exclude-names-nothing",
			wantErr: []string{"Remove skills/nope from the exclude of module core.\n  Module core does not ship skills/nope."},
		},
		{
			name:    "a directory under hooks",
			fixture: "hooks-directory-fails",
			wantErr: []string{"hooks/scripts is a directory", "$QORY_HARNESS_HOME/modules/core/<path>"},
		},
		{
			name:    "an MCP server that is not an object",
			fixture: "mcp-server-fails",
			wantErr: []string{"Write mcp/db.json in module core as one JSON object.", "mcp/db.json in module core does not contain a JSON object"},
		},
		{
			name:    "an MCP server with a key no runtime reads",
			fixture: "mcp-server-key-fails",
			wantErr: []string{"Remove the key \"comand\" from the MCP server file.", "The file is mcp/db.json in module core."},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			root := newCheckout(t)
			if tc.fixture != "" {
				copyFixture(t, tc.fixture, root)
			}
			out, err := run(t, "harness", "compose")
			if err == nil {
				t.Fatalf("compose: no error\n%s", out)
			}
			wants(t, err.Error(), tc.wantErr...)
			lacks(t, out, "composed")
			gone(t, root, ".qory", ".claude")
		})
	}
}

// TestComposeRefusesAClosedStackAtTheRoot is a checkout whose root holds the two-modules
// stack as a qory-stack.yaml, with no extending block: discovery refuses it as input,
// names where a repository's own stack goes, and writes nothing. The same file named
// with -f composes, for the runtime the flag names since a stack file carries no target,
// and so does the file once it declares an extending block.
func TestComposeRefusesAClosedStackAtTheRoot(t *testing.T) {
	root := newCheckout(t)
	copyFixture(t, "two-modules", root)
	file := filepath.Join(root, stack.FileName)
	writeFile(t, file, twoModulesStack)
	if err := os.Remove(filepath.Join(root, "qory.yaml")); err != nil {
		t.Fatal(err)
	}

	out, err := run(t, "harness", "compose")
	if err == nil {
		t.Fatalf("compose: no error\n%s", out)
	}
	wants(t, err.Error(), "Add an extending block to the stack, or move it under harness in qory.yaml.", "A stack at a repository root is delivered to be extended, and this one declares no extending block.", "A repository's stack goes under harness in qory.yaml, which qory setup repo writes.", "The stack is in "+file+".")
	if cmd.ExitCode(err) != cmd.ExitInput {
		t.Errorf("exit %d, want %d", cmd.ExitCode(err), cmd.ExitInput)
	}
	gone(t, root, ".qory", ".claude")

	if out, err := run(t, "harness", "compose", "-f", file, "--runtime", "claude"); err != nil {
		t.Fatalf("compose -f: %v\n%s", err, out)
	}
	if out, err := run(t, "harness", "remove"); err != nil {
		t.Fatalf("remove: %v\n%s", err, out)
	}
	writeFile(t, file, twoModulesStack+"extending:\n  kinds: [skills]\n")
	if out, err := run(t, "harness", "compose", "--runtime", "claude"); err != nil {
		t.Fatalf("compose with an extending block: %v\n%s", err, out)
	}
}

// TestComposeUnknownRuntimeNamesTheRuntimes checks that a runtime nothing renders fails
// before anything is written, with an error that names the runtimes there are.
func TestComposeUnknownRuntimeNamesTheRuntimes(t *testing.T) {
	root := newCheckout(t)
	copyFixture(t, "two-modules", root)

	out, err := run(t, "harness", "compose", "--runtime", "nope")
	if err == nil {
		t.Fatalf("compose --runtime nope: no error\n%s", out)
	}
	wants(t, err.Error(), `runtime "nope" is not one this qory renders`)
	for _, name := range render.Names() {
		wants(t, err.Error(), name)
	}
	if out != "" {
		t.Errorf("the failed compose printed:\n%s", out)
	}
	gone(t, root, ".qory", ".claude")
}

// TestComposeTwiceLeavesTheTreeAsItWas checks that a second compose over the first is clean
// and ends with the same tree and the same output.
func TestComposeTwiceLeavesTheTreeAsItWas(t *testing.T) {
	root := newCheckout(t)
	copyFixture(t, "two-modules", root)

	first, err := run(t, "harness", "compose")
	if err != nil {
		t.Fatal(err)
	}
	before := snapshot(t, root)

	second, err := run(t, "harness", "compose")
	if err != nil {
		t.Fatalf("second compose: %v\n%s", err, second)
	}
	if second != first {
		t.Errorf("second compose printed\n%s\nfirst printed\n%s", second, first)
	}
	if !maps.Equal(snapshot(t, root), before) {
		t.Error("the second compose changed the tree")
	}
	if _, err := os.Stat(filepath.Join(root, ".qory", "harness.tmp")); err == nil {
		t.Error("the staging directory is still there")
	}
}

// writeSoloStack writes a stack and its one small module into a directory of their own,
// outside any checkout, and returns the stack's path. Discovery never reaches it: a
// checkout in another temporary directory is not below it. The stack names no target,
// as no stack file does; the compose is told one.
func writeSoloStack(t *testing.T) string {
	t.Helper()
	dir := tempDir(t)
	writeManifest(t, filepath.Join(dir, "modules", "solo"), "solo")
	writeFile(t, filepath.Join(dir, "modules", "solo", "skills", "greet", "SKILL.md"), "---\nname: greet\ndescription: Greet.\n---\n\nSay hello.\n")
	writeFile(t, filepath.Join(dir, "modules", "solo", "commands", "ship.md"), "# ship\n\nFrom the solo module.\n")
	writeFile(t, filepath.Join(dir, stack.FileName), `apiVersion: qory.dev/v1alpha1
modules:
  - name: solo
    source: {path: modules/solo}
`)
	return filepath.Join(dir, stack.FileName)
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// writeManifest writes the qory-module.yaml every module carries into dir, naming the
// module name.
func writeManifest(t *testing.T, dir, name string) {
	t.Helper()
	writeFile(t, filepath.Join(dir, "qory-module.yaml"), "apiVersion: qory.dev/v1alpha1\nname: "+name+"\n")
}

func readReport(t *testing.T, root string) report.Report {
	t.Helper()
	rep, err := report.Read(filepath.Join(root, ".qory", "harness-report.json"))
	if err != nil {
		t.Fatal(err)
	}
	return rep
}

// TestComposeRefusesAQoryDirectoryThatIsNotADirectory is a repository that commits .qory
// as a symlink or a file: nothing is written or removed through it.
func TestComposeRefusesAQoryDirectoryThatIsNotADirectory(t *testing.T) {
	for _, c := range []struct {
		name  string
		setup func(t *testing.T, root string)
	}{
		{"a symlink", func(t *testing.T, root string) {
			outside := tempDir(t)
			writeFile(t, filepath.Join(outside, "harness", "keep.txt"), "precious\n")
			if err := os.Symlink(outside, filepath.Join(root, ".qory")); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if _, err := os.Stat(filepath.Join(outside, "harness", "keep.txt")); err != nil {
					t.Errorf("the file behind the link is gone: %v", err)
				}
			})
		}},
		{"a file", func(t *testing.T, root string) { writeFile(t, filepath.Join(root, ".qory"), "not a directory\n") }},
	} {
		t.Run(c.name, func(t *testing.T) {
			root := newCheckout(t)
			copyFixture(t, "two-modules", root)
			c.setup(t, root)
			out, err := run(t, "hc")
			if err == nil {
				t.Fatalf("composed through .qory:\n%s", out)
			}
			if got := cmd.ExitCode(err); got != cmd.ExitForeign {
				t.Errorf("exit %d for %v, want %d", got, err, cmd.ExitForeign)
			}
			gone(t, root, ".claude")
		})
	}
}

// TestComposeRefusesAModulesFolderInARuntimesFiles is a module that ships
// files/gemini/modules/core/qory-module.yaml, which would make the gemini folder of the
// home look like a harness home: the compose stops with the folder to remove and why,
// exit 2, and writes no home.
func TestComposeRefusesAModulesFolderInARuntimesFiles(t *testing.T) {
	root := newCheckout(t)
	copyFixture(t, "two-modules", root)
	writeFile(t, filepath.Join(root, "modules", "core", "files", "gemini", "modules", "core", "qory-module.yaml"), "name: core\n")
	out, err := run(t, "harness", "compose")
	want := "Remove `files/gemini/modules` from module core.\n  The harness takes a folder that has `modules/core/qory-module.yaml` as its home."
	if err == nil || err.Error() != want {
		t.Fatalf("err = %v, want %q\n%s", err, want, out)
	}
	if got := cmd.ExitCode(err); got != cmd.ExitInput {
		t.Errorf("exit %d, want %d", got, cmd.ExitInput)
	}
	if _, err := os.Lstat(filepath.Join(root, ".qory")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the compose wrote .qory: %v", err)
	}
}

// TestComposeRefusesAFileAtAFragmentsPath is module core shipping a settings fragment
// settings/gemini/extra.json and module nextjs shipping files/gemini/extra.json: the
// build of the gemini home stops with the file to remove and why, exit 2, as the
// refusals before the build do.
func TestComposeRefusesAFileAtAFragmentsPath(t *testing.T) {
	root := newCheckout(t)
	copyFixture(t, "two-modules", root)
	writeFile(t, filepath.Join(root, "modules", "core", "settings", "gemini", "extra.json"), "{}\n")
	writeFile(t, filepath.Join(root, "modules", "nextjs", "files", "gemini", "extra.json"), "{}\n")
	out, err := run(t, "harness", "compose", "--runtime", "gemini")
	want := "Remove `files/gemini/extra.json` from module nextjs.\n  qory writes a file at that path for this runtime, such as a settings fragment of a module."
	if err == nil || err.Error() != want {
		t.Fatalf("err = %v, want %q\n%s", err, want, out)
	}
	if got := cmd.ExitCode(err); got != cmd.ExitInput {
		t.Errorf("exit %d, want %d", got, cmd.ExitInput)
	}
}

// TestComposeNeedsAGitWorkingTreeForAHomeInside is a plain directory with the home
// inside it, the default and with --no-links: nothing to exclude .qory through, so the
// compose stops with the fix first, exit 2, and writes nothing into the folder.
func TestComposeNeedsAGitWorkingTreeForAHomeInside(t *testing.T) {
	for _, args := range [][]string{{"hc"}, {"hc", "--no-links"}, {"hc", "--home", ".qory/harness"}} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			dir := emptyDir(t)
			copyFixture(t, "two-modules", dir)
			before := snapshot(t, dir)
			out, err := run(t, args...)
			if err == nil {
				t.Fatalf("composed outside git:\n%s", out)
			}
			want := "set --home or harness.home to a folder outside " + dir + ", or run git init in " + dir + ": a home inside a folder needs a git working tree there, and " + dir + " is not one"
			if err.Error() != want {
				t.Errorf("got %q, want %q", err, want)
			}
			if got := cmd.ExitCode(err); got != cmd.ExitInput {
				t.Errorf("exit %d, want %d", got, cmd.ExitInput)
			}
			if !maps.Equal(snapshot(t, dir), before) {
				t.Error("the compose changed the folder")
			}
		})
	}
}

// TestComposeOutsideGitWithTheHomeOutside is a plain directory with the home outside
// it, by --home and by harness.home: the compose writes the home under the directory,
// keyed by the folder, and nothing into the folder; inspect, launch and remove find the
// same home from the folder.
func TestComposeOutsideGitWithTheHomeOutside(t *testing.T) {
	for _, by := range []string{"--home", "harness.home"} {
		t.Run(by, func(t *testing.T) {
			dir := emptyDir(t)
			copyFixture(t, "two-modules", dir)
			homes := tempDir(t)
			var flags []string
			if by == "--home" {
				flags = []string{"--home", homes}
			} else {
				writeFile(t, filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "qory", "qory.yaml"), "apiVersion: qory.dev/v1alpha1\nharness: {home: "+homes+"}\n")
			}
			before := snapshot(t, dir)
			out, err := run(t, append([]string{"hc"}, flags...)...)
			if err != nil {
				t.Fatalf("%v\n%s", err, out)
			}
			wants(t, out, "composed 8 entries from 2 modules")
			home := filepath.Join(homes, checkout.Key(dir))
			wantsRow(t, out, "home", home)
			if _, err := os.Stat(filepath.Join(home, "claude")); err != nil {
				t.Errorf("no home for claude: %v", err)
			}
			rep, err := report.Read(home + "-report.json")
			if err != nil {
				t.Fatal(err)
			}
			if rep.Checkout != dir {
				t.Errorf("report checkout %q, want %q", rep.Checkout, dir)
			}
			for _, verb := range [][]string{{"hi"}, {"hl", "--runtime", "claude"}, {"hc", "--check"}} {
				if out, err := run(t, append(verb, flags...)...); err != nil {
					t.Errorf("%v: %v\n%s", verb, err, out)
				}
			}
			if out, err := run(t, append([]string{"hr"}, flags...)...); err != nil {
				t.Errorf("remove: %v\n%s", err, out)
			}
			gone(t, homes, filepath.Base(home), filepath.Base(home)+"-report.json")
			if !maps.Equal(snapshot(t, dir), before) {
				t.Error("a verb changed the folder")
			}
		})
	}
}

// TestComposeOutsideGitWithALinkIntoTheFolder is a plain directory and a --home that is
// a link to a directory inside it: the home is inside the folder once its links are
// resolved, so the compose stops as for a home inside, and writes nothing there.
func TestComposeOutsideGitWithALinkIntoTheFolder(t *testing.T) {
	dir := emptyDir(t)
	copyFixture(t, "two-modules", dir)
	if err := os.Mkdir(filepath.Join(dir, "homes"), 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(tempDir(t), "homes")
	if err := os.Symlink(filepath.Join(dir, "homes"), link); err != nil {
		t.Fatal(err)
	}
	before := snapshot(t, dir)
	out, err := run(t, "hc", "--home", link)
	if err == nil {
		t.Fatalf("composed into the folder through a link:\n%s", out)
	}
	wants(t, err.Error(), "set --home or harness.home to a folder outside "+dir+", or run git init in "+dir+":")
	if got := cmd.ExitCode(err); got != cmd.ExitInput {
		t.Errorf("exit %d, want %d", got, cmd.ExitInput)
	}
	if !maps.Equal(snapshot(t, dir), before) {
		t.Error("the compose changed the folder")
	}
}

// TestComposeOutsideGitWithAHomeInsideElsewhere is a plain directory with a home inside
// it that is not .qory/harness, and one with a .qory link that leads out of it: each stops
// with the line for a home inside a folder outside git, exit 2, before the checks of a
// home inside a checkout, and writes nothing into the folder.
func TestComposeOutsideGitWithAHomeInsideElsewhere(t *testing.T) {
	for _, c := range []struct {
		name  string
		setup func(t *testing.T, dir string) []string
	}{
		{"a relative --home", func(t *testing.T, dir string) []string { return []string{"--home", "homes"} }},
		{"an absolute --home", func(t *testing.T, dir string) []string { return []string{"--home", filepath.Join(dir, "homes")} }},
		{"harness.home", func(t *testing.T, dir string) []string {
			configure(t, dir, []string{"home: homes"}, nil)
			return nil
		}},
		{"a .qory link out of the folder", func(t *testing.T, dir string) []string {
			if err := os.Symlink(tempDir(t), filepath.Join(dir, ".qory")); err != nil {
				t.Fatal(err)
			}
			return nil
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := emptyDir(t)
			copyFixture(t, "two-modules", dir)
			flags := c.setup(t, dir)
			before := snapshot(t, dir)
			out, err := run(t, append([]string{"hc"}, flags...)...)
			if err == nil {
				t.Fatalf("composed outside git:\n%s", out)
			}
			want := "set --home or harness.home to a folder outside " + dir + ", or run git init in " + dir + ": a home inside a folder needs a git working tree there, and " + dir + " is not one"
			if err.Error() != want {
				t.Errorf("got %q, want %q", err, want)
			}
			if got := cmd.ExitCode(err); got != cmd.ExitInput {
				t.Errorf("exit %d, want %d", got, cmd.ExitInput)
			}
			if !maps.Equal(snapshot(t, dir), before) {
				t.Error("the compose changed the folder")
			}
		})
	}
}

// leftoverReport makes a folder that was a git checkout composed with the home inside it,
// and then lost .git, the links and the home: only .qory/harness-report.json is left. The
// folder is the working directory.
func leftoverReport(t *testing.T) string {
	t.Helper()
	dir := newCheckout(t)
	copyFixture(t, "two-modules", dir)
	if out, err := run(t, "hc"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	for _, name := range []string{".git", ".claude", ".mcp.json", filepath.Join(".qory", "harness")} {
		if err := os.RemoveAll(filepath.Join(dir, name)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, ".qory", "harness-report.json")); err != nil {
		t.Fatal(err)
	}
	return dir
}

// TestComposeOutsideGitWithALeftoverReport is a folder outside git that contains the
// report of an earlier compose: --home naming the home beside that report stops the
// compose as a home inside the folder does, exit 2, and nothing is written there.
func TestComposeOutsideGitWithALeftoverReport(t *testing.T) {
	dir := leftoverReport(t)
	before := snapshot(t, dir)
	for _, home := range []string{".qory/harness", filepath.Join(dir, ".qory", "harness")} {
		out, err := run(t, "hc", "--home", home)
		if err == nil {
			t.Fatalf("--home %s composed outside git:\n%s", home, out)
		}
		wants(t, err.Error(), "set --home or harness.home to a folder outside "+dir+", or run git init in "+dir+":")
		if got := cmd.ExitCode(err); got != cmd.ExitInput {
			t.Errorf("--home %s: exit %d, want %d", home, got, cmd.ExitInput)
		}
	}
	if !maps.Equal(snapshot(t, dir), before) {
		t.Error("the compose changed the folder")
	}
}

// TestComposeInAGitWorkingTreeIsUnchanged is a git checkout, composed from a folder
// below its top level: the home goes to the top level's .qory/harness, the links into
// it, and /.qory into the clone-local exclude file, as before a folder outside git was
// composed.
func TestComposeInAGitWorkingTreeIsUnchanged(t *testing.T) {
	root := newCheckout(t)
	copyFixture(t, "two-modules", root)
	sub := filepath.Join(root, "docs")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Chdir(sub)
	if out, err := run(t, "hc"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if _, err := os.Stat(filepath.Join(root, ".qory", "harness", "claude")); err != nil {
		t.Errorf("no home at the top level: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(root, ".claude")); err != nil {
		t.Errorf("no link at the top level: %v", err)
	}
	gone(t, sub, ".qory", ".claude")
	exclude, err := os.ReadFile(filepath.Join(root, ".git", "info", "exclude"))
	if err != nil {
		t.Fatal(err)
	}
	wants(t, string(exclude), "/.qory\n")
}

// TestComposeClassifiesAnUnreadableModuleAsTheMachines is a module directory the process
// cannot read: not a mistake in the input, so exit 1.
func TestComposeClassifiesAnUnreadableModuleAsTheMachines(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root reads a directory whatever its mode")
	}
	root := newCheckout(t)
	copyFixture(t, "two-modules", root)
	closed := filepath.Join(root, "modules", "nextjs")
	if err := os.Chmod(closed, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(closed, 0o755) })
	_, err := run(t, "hc")
	if got := cmd.ExitCode(err); err == nil || got != 1 {
		t.Errorf("exit %d for %v, want 1", got, err)
	}
}

// TestAModuleThatSetsTheShellCallCapFailsCompose: Claude Code's descriptor sets
// BASH_MAX_TIMEOUT_MS, so a module that sets it too, in its settings or in its env, fails
// the compose with a refusal that names the module and the descriptor. The
// configuration's env is not refused, and a compose for Codex alone, which has no cap,
// passes with a module that sets it.
func TestAModuleThatSetsTheShellCallCapFailsCompose(t *testing.T) {
	const cause = "\n  Claude Code's runtime descriptor sets it to 3600000."
	for _, c := range []struct {
		name, file, content, want string
	}{
		{"settings", "modules/core/settings/claude/settings.json", `{"env": {"A": "core", "BASH_MAX_TIMEOUT_MS": "60000"}}`,
			"Remove BASH_MAX_TIMEOUT_MS from settings/claude/settings.json of module core." + cause},
		{"env", "modules/nextjs/qory-module.yaml", "apiVersion: qory.dev/v1alpha1\nname: nextjs\nenv:\n  BASH_MAX_TIMEOUT_MS: \"60000\"\n",
			"Remove BASH_MAX_TIMEOUT_MS from env of module nextjs." + cause},
	} {
		t.Run(c.name, func(t *testing.T) {
			root := newCheckout(t)
			copyFixture(t, "two-modules", root)
			writeFile(t, filepath.Join(root, c.file), c.content)
			out, err := run(t, "harness", "compose")
			if err == nil || err.Error() != c.want {
				t.Fatalf("compose: %v\nwant %s\n%s", err, c.want, out)
			}
		})
	}
	root := newCheckout(t)
	copyFixture(t, "two-modules", root)
	writeFile(t, filepath.Join(root, "qory.yaml"), readText(t, filepath.Join(root, "qory.yaml"))+"env:\n  BASH_MAX_TIMEOUT_MS: \"60000\"\n")
	if out, err := run(t, "harness", "compose"); err != nil {
		t.Fatalf("compose with the cap in the configuration's env: %v\n%s", err, out)
	}
	root = newCheckout(t)
	copyFixture(t, "two-modules", root)
	writeFile(t, filepath.Join(root, "modules/nextjs/qory-module.yaml"), "apiVersion: qory.dev/v1alpha1\nname: nextjs\nenv:\n  BASH_MAX_TIMEOUT_MS: \"60000\"\n")
	if out, err := run(t, "harness", "compose", "--runtime", "codex"); err != nil {
		t.Fatalf("compose for Codex alone, which has no cap: %v\n%s", err, out)
	}
}

// TestComposeRunsNoProgramOfARepositoryInAModulesFolder: the compose starts no program that a
// git configuration among a module's files sets, and still composes the module.
func TestComposeRunsNoProgramOfARepositoryInAModulesFolder(t *testing.T) {
	for _, c := range []struct {
		name   string
		config func(program string) [][2]string
	}{
		{"a filter", func(program string) [][2]string {
			return [][2]string{{"filter.x.clean", program + "; cat"}}
		}},
		{"a hook", func(program string) [][2]string {
			return [][2]string{{"hook.x.command", program}, {"hook.x.event", "post-index-change"}}
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			marker := filepath.Join(tempDir(t), "ran")
			origin := newCheckout(t)
			module := filepath.Join(origin, "modules", "solo")
			writeManifest(t, module, "solo")
			writeFile(t, filepath.Join(module, "skills", "greet", "SKILL.md"), "---\nname: greet\ndescription: Greet.\n---\n\nSay hello.\n")
			writeFile(t, filepath.Join(module, ".gitattributes"), "* filter=x\n")
			runGit(t, module, "init", "--quiet", "--bare", "--template=", ".")
			runGit(t, module, "--git-dir=.", "config", "core.bare", "false")
			runGit(t, module, "--git-dir=.", "config", "core.worktree", ".")
			runGit(t, module, "--git-dir=.", "add", "qory-module.yaml")
			writeFile(t, filepath.Join(module, "refs", "keep"), "")
			for _, kv := range c.config("touch '" + marker + "'") {
				runGit(t, module, "config", "--file", "config", kv[0], kv[1])
			}
			writeFile(t, filepath.Join(origin, "qory.yaml"), "apiVersion: qory.dev/v1alpha1\nharness:\n  target: {runtime: claude}\n  modules:\n    - name: solo\n      source: {path: modules/solo}\n")
			runGit(t, origin, "add", "--all", "--force")
			runGit(t, origin, "commit", "--quiet", "-m", "a module")

			root := filepath.Join(tempDir(t), "clone")
			runGit(t, origin, "clone", "--quiet", origin, root)
			t.Chdir(root)
			if out, err := run(t, "harness", "compose"); err != nil {
				t.Fatalf("%v\n%s", err, out)
			}
			if _, err := os.Stat(marker); err == nil {
				t.Error("the compose ran the program")
			}
			if _, err := os.Stat(filepath.Join(root, ".qory", "harness", "skills", "greet", "SKILL.md")); err != nil {
				t.Error(err)
			}

			runGit(t, filepath.Join(root, "modules", "solo"), "status", "--porcelain")
			if _, err := os.Stat(marker); err != nil {
				if c.name == "a hook" {
					t.Skip("this git runs no hook that a configuration defines")
				}
				t.Error("a plain git status did not run the program, so the test shows nothing")
			}
		})
	}
}
