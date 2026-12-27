package config_test

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/qoryai/qory/internal/config"
)

// TestExportsOfTheRootFileAreReadAndChecked is a repository whose qory.yaml exports a
// stack and a module: an export with no document behind it fails the load naming it,
// and once both are there the exports are read, printed as rows with the file as their
// origin, and read under extends as well.
func TestExportsOfTheRootFileAreReadAndChecked(t *testing.T) {
	hermetic(t)
	root := t.TempDir()
	write(t, filepath.Join(root, "qory.yaml"), "exports:\n  dir: harness\n  stacks: [nextjs]\n  modules: [core]\n")
	_, err := config.Load(root, true)
	if want := "Add qory-stack.yaml to the directory of an export, or remove the export from exports.stacks.\n  exports.stacks lists nextjs, and harness/stacks/nextjs contains no qory-stack.yaml.\n  exports.stacks is in " + filepath.Join(root, "qory.yaml") + "."; err == nil || err.Error() != want {
		t.Fatalf("a missing stack: %v\nwant %s", err, want)
	}
	write(t, filepath.Join(root, "harness", "stacks", "nextjs", "qory-stack.yaml"), "")
	_, err = config.Load(root, true)
	if want := "exports.modules lists core, and harness/modules/core contains neither qory-module.yaml nor .claude-plugin/plugin.json."; err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("a missing module: %v\nwant %s", err, want)
	}
	write(t, filepath.Join(root, "harness", "modules", "core", "qory-module.yaml"), "name: core\n")
	for _, own := range []bool{true, false} {
		c, err := config.Load(root, own)
		if err != nil {
			t.Fatal(err)
		}
		if c.Exports == nil || c.Exports.Root != root || strings.Join(c.Exports.Stacks, ",") != "nextjs" || strings.Join(c.Exports.Modules, ",") != "core" {
			t.Fatalf("own %v: exports %+v", own, c.Exports)
		}
		rows := map[string][2]string{}
		for _, r := range c.Rows() {
			rows[r.Key] = [2]string{r.Value, r.Origin}
		}
		file := filepath.Join(root, "qory.yaml")
		for key, want := range map[string][2]string{
			"exports.dir.stacks":  {filepath.Join("harness", "stacks"), file},
			"exports.dir.modules": {filepath.Join("harness", "modules"), file},
			"exports.stacks":      {"nextjs", file},
			"exports.modules":     {"core", file},
		} {
			if rows[key] != want {
				t.Errorf("own %v: %s = %v, want %v", own, key, rows[key], want)
			}
		}
	}
}

// TestLoadChecksAFactoryModulesProcess is an exported module with a process.yaml whose
// stage runs a workflow the stack does not declare: the load fails with the file and
// the fix, and passes once the stack declares the workflow.
func TestLoadChecksAFactoryModulesProcess(t *testing.T) {
	hermetic(t)
	root := t.TempDir()
	write(t, filepath.Join(root, "qory.yaml"), "exports:\n  stacks: [care]\n  modules: [desk]\n")
	write(t, filepath.Join(root, "stacks", "care", "qory-stack.yaml"), "modules: [{name: desk}]\n")
	write(t, filepath.Join(root, "modules", "desk", "qory-module.yaml"), "name: desk\n")
	file := filepath.Join(root, "modules", "desk", "process.yaml")
	write(t, file, "name: Support desk\nsummary: Agents draft answers.\ndescription: An agent drafts each answer.\ntype: customer-care\nstack: care\nprocess:\n  schema: qory.process/v1\n  stages: [{name: Answer, sequence: [{workflow: draft-an-answer}]}]\n")
	_, err := config.Load(root, true)
	want := "Declare draft-an-answer in stack care, or remove it from stage Answer.\n" +
		"  Stage Answer of " + file + " runs draft-an-answer, and stack care does not declare it under workflows.\n" +
		"  The stack is in stacks/care/qory-stack.yaml."
	if err == nil || err.Error() != want {
		t.Fatalf("%v\nwant %s", err, want)
	}
	write(t, filepath.Join(root, "stacks", "care", "qory-stack.yaml"), "modules: [{name: desk}]\nworkflows: {draft-an-answer: {}}\n")
	if _, err := config.Load(root, true); err != nil {
		t.Fatal(err)
	}
}

// TestExportsElsewhereAreNotARepositorys is an exports section in the user's file: it
// is read, so a mistake in it is refused, and it is not the checkout's exports.
func TestExportsElsewhereAreNotARepositorys(t *testing.T) {
	home := hermetic(t)
	user := filepath.Join(home, ".config", "qory", "qory.yaml")
	write(t, user, "exports: {modules: [core]}\n")
	root := t.TempDir()
	c, err := config.Load(root, true)
	if err != nil {
		t.Fatal(err)
	}
	if c.Exports != nil {
		t.Errorf("the user's exports were taken as the checkout's: %+v", c.Exports)
	}
	for _, r := range c.Rows() {
		if strings.HasPrefix(r.Key, "exports.") {
			t.Errorf("row %s printed with no exports at the root", r.Key)
		}
	}
	write(t, user, "exports: {}\n")
	if _, err := config.Load(root, true); err == nil || !strings.Contains(err.Error(), "exports lists no stacks and no modules.\n  exports is in "+user+".") {
		t.Errorf("a mistake in the user's section: %v", err)
	}
}

// TestLoadRefusesAnExportsMistake is the section's own checks, each naming the file.
func TestLoadRefusesAnExportsMistake(t *testing.T) {
	hermetic(t)
	for _, c := range []struct{ body, want string }{
		{"exports: {}\n", "List stacks or modules under exports, or set exports.dir."},
		{"exports: {stacks: [nextjs, nextjs]}\n", "List nextjs once in exports.stacks."},
		{"exports: {dir: ../shared, modules: [core]}\n", "Set the stacks directory of exports.dir to a path inside the repository.\n  exports.dir stacks is \"../shared/stacks\", which is not a directory inside the repository."},
		{"exports: {dir: {stacks: s}, modules: [core]}\n", "Set the modules directory of exports.dir."},
		{"exports: {module: [core]}\n", `Key "module" is not one qory.yaml reads.`},
	} {
		root := t.TempDir()
		write(t, filepath.Join(root, "qory.yaml"), c.body)
		_, err := config.Load(root, true)
		if err == nil || !strings.Contains(err.Error(), c.want) || !strings.Contains(err.Error(), root) {
			t.Errorf("%q: error %v, want one naming the file and %q", c.body, err, c.want)
		}
	}
}

// TestTheExportsRowPrintsAModulePathAsAMap is a section that lists core by name and
// nextjs with a path: the exports.modules row prints core, then nextjs as {name: nextjs,
// path: <path>}.
func TestTheExportsRowPrintsAModulePathAsAMap(t *testing.T) {
	hermetic(t)
	root := t.TempDir()
	write(t, filepath.Join(root, "qory.yaml"), "exports:\n  modules:\n    - core\n    - {name: nextjs, path: software-factory/plugins/nextjs}\n")
	write(t, filepath.Join(root, "modules", "core", "qory-module.yaml"), "name: core\n")
	write(t, filepath.Join(root, "modules", "software-factory", "plugins", "nextjs", "qory-module.yaml"), "name: nextjs\n")
	c, err := config.Load(root, true)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, r := range c.Rows() {
		if r.Key != "exports.modules" {
			continue
		}
		found = true
		if r.Value != "core, {name: nextjs, path: software-factory/plugins/nextjs}" {
			t.Errorf("exports.modules = %q", r.Value)
		}
	}
	if !found {
		t.Error("no exports.modules row")
	}
}
