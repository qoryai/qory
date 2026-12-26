package cmd

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/qoryai/forager/wall"

	"github.com/qoryai/qory/internal/compose"
	"github.com/qoryai/qory/internal/render"
)

// codexPreparer is Codex's renderer as a walled run's home uses it.
func codexPreparer(t *testing.T) render.WalledPreparer {
	t.Helper()
	p, ok := walledPreparer("codex", true)
	if !ok {
		t.Fatal("codex is no render.WalledPreparer")
	}
	return p
}

// examplePreparer is a runtime other than Codex whose home a walled run writes on this
// machine. wrote is the last run it wrote a home for.
type examplePreparer struct {
	render.Runtime
	wrote *render.WalledRun
}

// Name is example.
func (examplePreparer) Name() string { return "example" }

// WalledHome is EXAMPLE_HOME at /var/lib/example-home.
func (examplePreparer) WalledHome() (string, string) { return "EXAMPLE_HOME", "/var/lib/example-home" }

// StartDirs is none.
func (examplePreparer) StartDirs([]string) []string { return nil }

// AllowedSkills is none.
func (examplePreparer) AllowedSkills(*compose.Result) []string { return nil }

// WriteWalledHome writes settings.json.
func (p examplePreparer) WriteWalledHome(_, files string, run render.WalledRun) ([]render.Bound, error) {
	*p.wrote = run
	if err := os.Mkdir(files, 0o755); err != nil {
		return nil, err
	}
	file := filepath.Join(files, "settings.json")
	return []render.Bound{{Path: "settings.json", Source: file, Target: "/var/lib/example-home/settings.json"}}, os.WriteFile(file, []byte("{}"), 0o644)
}

// TestAWalledHomeIsTheRenderers is the home of a walled run of a runtime other than
// Codex: the variable, the folder in the wall and the read-only parts are the renderer's,
// the skills are those of that runtime, and the folders on this machine have its name and
// go with the home.
func TestAWalledHomeIsTheRenderers(t *testing.T) {
	var run render.WalledRun
	p := examplePreparer{wrote: &run}
	fixed, defaults := withWalledHome(p, []string{"EXAMPLE_HOME=/h", "A=1"}, []string{"EXAMPLE_HOME=/d"})
	if want := []string{"A=1", "EXAMPLE_HOME=/var/lib/example-home"}; !slices.Equal(fixed, want) || len(defaults) != 0 {
		t.Errorf("the variables are %q and %q, want %q and none", fixed, defaults, want)
	}
	root, checkout := t.TempDir(), t.TempDir()
	parts := walledParts{skills: map[string][]string{"example": {"hello"}, "codex": {"other"}}}
	mounts, err := walledHome(p, root, "/h", checkout, checkout, nil, false, parts, nil)
	if err != nil {
		t.Fatal(err)
	}
	want := []wall.Mount{
		{Path: filepath.Join(root, "example-home"), Target: "/var/lib/example-home"},
		{Path: filepath.Join(root, "example-fixed", "settings.json"), Target: "/var/lib/example-home/settings.json", ReadOnly: true},
	}
	if !slices.Equal(mounts, want) {
		t.Errorf("the mounts are %+v, want %+v", mounts, want)
	}
	if !slices.Equal(run.Skills, []string{"hello"}) {
		t.Errorf("the skills are %q, want hello", run.Skills)
	}
	if stayed, err := removeWalledHome(p.Name(), root, func(line string) { t.Error(line) }); err != nil {
		t.Fatalf("%s stayed: %v", stayed, err)
	}
	if entries, err := os.ReadDir(root); err != nil || len(entries) != 0 {
		t.Errorf("the run's folder has %d entries (%v)", len(entries), err)
	}
	stop := laterHomeStop(p, 2, "/r/example-home", errors.New("busy")).Error()
	if want := "Remove the example home of session 1 by hand, then take the work item in again.\n  qory could not remove /r/example-home before session 2: busy" + codeUsed; stop != want {
		t.Errorf("got %q\nwant %q", stop, want)
	}
}

// TestWalledPreparerIsBehindAWall is [walledPreparer]: Codex behind a wall alone, and
// neither Claude Code, whose home qory run agent-env makes, nor an unknown runtime.
func TestWalledPreparerIsBehindAWall(t *testing.T) {
	for _, c := range []struct {
		name   string
		walled bool
		want   bool
	}{{"codex", true, true}, {"codex", false, false}, {"claude", true, false}, {"unknown", true, false}} {
		if _, ok := walledPreparer(c.name, c.walled); ok != c.want {
			t.Errorf("%s, walled %v: %v, want %v", c.name, c.walled, ok, c.want)
		}
	}
}
