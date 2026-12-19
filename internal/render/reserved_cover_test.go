package render_test

import (
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/qoryai/qory/internal/compose"
	"github.com/qoryai/qory/internal/config"
	"github.com/qoryai/qory/internal/render"
)

// fullFragments are the settings fragments the full fixture adds to module core: one for
// each settings file that a renderer writes under a fixed name. The two-modules fixture
// already ships settings/claude/settings.json and settings/codex/config.toml.
var fullFragments = map[string]string{
	"codex/hooks.json":        "{}\n",
	"gemini/settings.json":    "{}\n",
	"opencode/opencode.json":  "{}\n",
	"cursor/hooks.json":       "{}\n",
	"cursor/cli.json":         "{}\n",
	"cursor/environment.json": "{}\n",
	"amp/settings.json":       "{}\n",
	"copilot/hooks.json":      "{}\n",
}

// fullFixture is the two-modules fixture with the [fullFragments] and the tiered agent
// planner of the tiers-three-agents fixture in module core, copied into a folder of the
// test. It returns the path of its qory.yaml.
func fullFixture(t *testing.T) string {
	t.Helper()
	src := t.TempDir()
	if err := os.CopyFS(src, os.DirFS("../../contracts/harness/v1/fixtures/two-modules")); err != nil {
		t.Fatal(err)
	}
	for name, body := range fullFragments {
		write(t, filepath.Join(src, "modules", "core", "settings", filepath.FromSlash(name)), body)
	}
	planner, err := os.ReadFile("../../contracts/harness/v1/fixtures/tiers-three-agents/modules/example/agents/planner.md")
	if err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(src, "modules", "core", "agents", "planner.md"), string(planner))
	return filepath.Join(src, "qory.yaml")
}

// TestEveryWrittenPathIsReserved renders the full fixture for every runtime qory renders,
// once all together and once each alone. The fixture has agents, one with a tier, a tier
// map, skills, commands, hooks, output styles, an MCP server, instructions, and a
// settings fragment for each settings file a renderer writes under a fixed name. The test
// fails, naming the runtime and the path, for each file, link or folder a renderer writes
// in its directory that the runtime's Reserved does not cover with the segment rule
// CheckFiles applies: a module could ship a file at that path.
//
// Not covered: the files a walled run writes at run time, outside the home, and a file
// Render writes from a settings fragment of another name, whose path the modules choose.
// For that file the build is the backstop: it refuses a files entry at a path Render
// wrote, see TestBuildRefusesAFileAtAFragmentsPath. Each folder of the render package is
// a runtime's package, and the test stops unless the runtimes registered are those folders.
func TestEveryWrittenPathIsReserved(t *testing.T) {
	dirs, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	var packages []string
	for _, d := range dirs {
		if d.IsDir() {
			packages = append(packages, d.Name())
		}
	}
	if names := render.Names(); !slices.Equal(names, packages) {
		t.Fatalf("the runtimes registered in this test are %v, want %v: import the package of each runtime", names, packages)
	}
	builds := [][]string{render.Names()}
	for _, n := range render.Names() {
		builds = append(builds, []string{n})
	}
	for _, names := range builds {
		t.Run(strings.Join(names, ","), func(t *testing.T) {
			hermetic(t)
			p, err := config.Compose(fullFixture(t))
			if err != nil {
				t.Fatal(err)
			}
			p.Target.Runtimes = names
			res, err := compose.ComposeWith(p, compose.Options{Tiers: threeTiers})
			if err != nil {
				t.Fatal(err)
			}
			var rts []render.Runtime
			for _, n := range names {
				rts = append(rts, lookup(t, n))
			}
			home := filepath.Join(t.TempDir(), "harness")
			if err := render.Build(res, home, rts...); err != nil {
				t.Fatal(err)
			}
			// A few of the paths the fixture is there to make a renderer write.
			for _, want := range []string{"copilot/mcp.json", "copilot/hooks/qory-hooks.json", "copilot/workspace/.github/skills", "copilot/workspace/.github/agents/planner.agent.md", "cursor/cli.json", "cursor/environment.json", "codex/hooks.json", "codex/agents/planner.toml", "gemini/settings.json", "opencode/opencode.json", "amp/settings.json", "claude/mcp.json"} {
				if !slices.Contains(names, strings.Split(want, "/")[0]) {
					continue
				}
				if _, err := os.Lstat(filepath.Join(home, filepath.FromSlash(want))); err != nil {
					t.Errorf("the fixture wrote no %s: %v", want, err)
				}
			}
			for _, rt := range rts {
				checkWrittenReserved(t, rt, filepath.Join(home, rt.Name()))
			}
		})
	}
}

// checkWrittenReserved fails the test for each file, link or folder under dir, the
// directory of rt in a home, that no path of rt's Reserved covers.
func checkWrittenReserved(t *testing.T, rt render.Runtime, dir string) {
	t.Helper()
	written := 0
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || path == dir {
			return err
		}
		written++
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		segs := strings.Split(filepath.ToSlash(rel), "/")
		for _, r := range rt.Reserved() {
			if render.ReservedAt(segs, r) > 0 {
				if d.IsDir() && !r.Exact {
					return filepath.SkipDir
				}
				return nil
			}
		}
		t.Errorf("%s writes %s, and no path of its Reserved covers it", rt.Name(), filepath.ToSlash(rel))
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if written == 0 && len(rt.Reserved()) > 0 {
		t.Errorf("%s wrote nothing, and the fixture is meant to make it write every path", rt.Name())
	}
}
