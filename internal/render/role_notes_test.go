package render_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/qoryai/qory/internal/compose"
	"github.com/qoryai/qory/internal/config"
	"github.com/qoryai/qory/internal/render"
)

// TestBuildWritesTheRoleNotes is a harness with a note in a module of the base stack and
// one in a module of the checkout: role-notes.json is the file of the fixture, one row per
// note, the checkout's first with layer 0, then the base's with layer 1.
func TestBuildWritesTheRoleNotes(t *testing.T) {
	hermetic(t)
	file, err := filepath.Abs("../../contracts/harness/v1/fixtures/notes-two-layers/qory.yaml")
	if err != nil {
		t.Fatal(err)
	}
	p, err := config.Compose(file)
	if err != nil {
		t.Fatal(err)
	}
	merged, base, err := compose.LoadBase(p, "", compose.Options{})
	if err != nil {
		t.Fatal(err)
	}
	res, err := compose.ComposeWith(merged, compose.Options{Base: base})
	if err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(t.TempDir(), ".qory", "harness")
	if err := render.Build(res, home, lookup(t, "claude")); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(home, render.RoleNotesFile))
	if err != nil {
		t.Fatal(err)
	}
	want, err := os.ReadFile("../../contracts/harness/v1/fixtures/notes-two-layers/expected/role-notes.json")
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(want) {
		t.Errorf("role-notes.json:\n%s\nwant:\n%s", got, want)
	}
}

// TestBuildWritesAnEmptyListWithoutANote is a harness with no note: role-notes.json is
// there, with an empty list.
func TestBuildWritesAnEmptyListWithoutANote(t *testing.T) {
	res, _, home := composeFixtureNamed(t, "provides-fills-role", "claude")
	if err := render.Build(res, home, lookup(t, "claude")); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(home, render.RoleNotesFile))
	if err != nil {
		t.Fatal(err)
	}
	if want := "{\n  \"notes\": []\n}\n"; string(got) != want {
		t.Errorf("role-notes.json = %q, want %q", got, want)
	}
}

// TestBuildWritesTheRoleNotesByLayerThenModuleOrderThenName is a checkout whose qory.yaml
// lists the module zeta before alpha, and a base stack that lists tools before core, each
// module with notes whose names sort the other way: RoleNotes and the rows of
// role-notes.json list the checkout's notes first, zeta's before alpha's, each module's by
// name, then the base's, tools' before core's.
func TestBuildWritesTheRoleNotesByLayerThenModuleOrderThenName(t *testing.T) {
	hermetic(t)
	note := func(name string) string {
		return "---\nname: " + name + "\ndescription: n\nnotes_for: developer\npaths: [\"src/**\"]\n---\n\nNotes.\n"
	}
	dir := t.TempDir()
	for name, body := range map[string]string{
		"base/qory-stack.yaml":                       "apiVersion: qory.dev/v1alpha1\nname: base\nextending:\n  kinds: [skills]\nmodules:\n  - name: tools\n    source:\n      path: modules/tools\n  - name: core\n    source:\n      path: modules/core\n",
		"base/modules/core/qory-module.yaml":         "apiVersion: qory.dev/v1alpha1\nname: core\nprovides:\n  agents:\n    developer: base-developer\n",
		"base/modules/core/agents/base-developer.md": "---\nname: base-developer\ndescription: d\n---\n\nWrites.\n",
		"base/modules/core/skills/a-style/SKILL.md":  note("a-style"),
		"base/modules/tools/qory-module.yaml":        "apiVersion: qory.dev/v1alpha1\nname: tools\n",
		"base/modules/tools/skills/e-style/SKILL.md": note("e-style"),
		"app/" + config.FileName:                     "apiVersion: qory.dev/v1alpha1\nharness:\n  extends: {path: ../base}\n  target: {runtime: claude}\n  modules:\n    - name: zeta\n    - name: alpha\n",
		"app/modules/zeta/qory-module.yaml":          "apiVersion: qory.dev/v1alpha1\nname: zeta\n",
		"app/modules/zeta/skills/y-style/SKILL.md":   note("y-style"),
		"app/modules/zeta/skills/x-style/SKILL.md":   note("x-style"),
		"app/modules/alpha/qory-module.yaml":         "apiVersion: qory.dev/v1alpha1\nname: alpha\n",
		"app/modules/alpha/skills/b-style/SKILL.md":  note("b-style"),
	} {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	p, err := config.Compose(filepath.Join(dir, "app", config.FileName))
	if err != nil {
		t.Fatal(err)
	}
	merged, base, err := compose.LoadBase(p, "", compose.Options{})
	if err != nil {
		t.Fatal(err)
	}
	res, err := compose.ComposeWith(merged, compose.Options{Base: base})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"x-style", "y-style", "b-style", "e-style", "a-style"}
	var notes []string
	for _, n := range res.RoleNotes() {
		notes = append(notes, n.Name)
	}
	if !slices.Equal(notes, want) {
		t.Errorf("RoleNotes = %q, want %q", notes, want)
	}
	out := filepath.Join(t.TempDir(), ".qory", "harness")
	if err := render.Build(res, out, lookup(t, "claude")); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(out, render.RoleNotesFile))
	if err != nil {
		t.Fatal(err)
	}
	var file render.RoleNotes
	if err := json.Unmarshal(data, &file); err != nil {
		t.Fatal(err)
	}
	var rows []string
	for _, r := range file.Notes {
		rows = append(rows, r.Name)
	}
	if !slices.Equal(rows, want) {
		t.Errorf("role-notes.json rows = %q, want %q", rows, want)
	}
}
