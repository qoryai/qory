package cmd_test

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/qoryai/qory/cmd"
	"github.com/qoryai/qory/internal/checkout"
)

// columns splits a printed row into its columns, which two or more spaces separate.
var columns = regexp.MustCompile(`\s{2,}`)

// publisherConfig is the qory.yaml of a harness repository that exports its stack and
// its modules by name, all under harness/, with one module more than the stack uses.
const publisherConfig = `apiVersion: qory.dev/v1alpha1
exports:
  dir: harness
  stacks: [nextjs-15]
  modules: [core, tools, extra]
`

// publisherTree writes the harness repository's tree into dir: the qory.yaml with its
// exports, the base stack under harness/stacks/nextjs-15, the modules under
// harness/modules, with a skill in core and one in extra.
func publisherTree(t *testing.T, dir string) {
	t.Helper()
	writeFile(t, filepath.Join(dir, "qory.yaml"), publisherConfig)
	writeFile(t, filepath.Join(dir, "harness", "stacks", "nextjs-15", "qory-stack.yaml"), baseStack)
	writeManifest(t, filepath.Join(dir, "harness", "modules", "core"), "core")
	writeFile(t, filepath.Join(dir, "harness", "modules", "core", "skills", "review", "SKILL.md"), "# review\n")
	writeFile(t, filepath.Join(dir, "harness", "modules", "core", "AGENTS.md"), "# Core rules\n")
	writeManifest(t, filepath.Join(dir, "harness", "modules", "tools"), "tools")
	writeFile(t, filepath.Join(dir, "harness", "modules", "tools", "scripts", "check.sh"), "#!/bin/sh\n")
	writeManifest(t, filepath.Join(dir, "harness", "modules", "extra"), "extra")
	writeFile(t, filepath.Join(dir, "harness", "modules", "extra", "skills", "extra", "SKILL.md"), "# extra\n")
}

// publisherRepo makes the harness repository as a git remote and returns its file URL.
func publisherRepo(t *testing.T) string {
	t.Helper()
	dir := tempDir(t)
	runGit(t, dir, "init", "-q", "-b", "main")
	runGit(t, dir, "config", "user.name", "Publisher")
	runGit(t, dir, "config", "user.email", "op@example.com")
	publisherTree(t, dir)
	runGit(t, dir, "add", "-A")
	runGit(t, dir, "commit", "-q", "-m", "harness")
	runGit(t, dir, "config", "uploadpack.allowReachableSHA1InWant", "true")
	return "file://" + dir
}

// exportsCompose is the consumer's qory.yaml: the base named as an export of the
// publisher's repository, at repo as a git URL or a path, the target it is composed for,
// the consumer's own module and one more of the publisher's, named as an export too.
func exportsCompose(repo, stackName string) string {
	source := "{path: " + repo
	if strings.HasPrefix(repo, "file://") {
		source = "{git: " + repo + ", ref: main"
	}
	return "apiVersion: qory.dev/v1alpha1\nharness:\n  extends: " + source + ", stack: " + stackName + "}\n" + consumerTarget + "  modules:\n    - name: app\n    - name: extra\n      source: " + source + ", module: extra}\n"
}

// TestExtendsAnExportedStackByName is the consumer's checkout naming the stack and a
// module by their export names: the base's modules resolve where the publisher's
// qory.yaml says, the report records the exports as written and the base's modules by
// the directory they resolved to, and the extra module's skill is composed.
func TestExtendsAnExportedStackByName(t *testing.T) {
	url := publisherRepo(t)
	root := newCheckout(t)
	writeFile(t, filepath.Join(root, "qory.yaml"), exportsCompose(url, "nextjs-15"))
	writeManifest(t, filepath.Join(root, "modules", "app"), "app")
	writeFile(t, filepath.Join(root, "modules", "app", "skills", "deploy", "SKILL.md"), "# deploy\n")
	out, err := run(t, "harness", "compose")
	if err != nil {
		t.Fatal(err)
	}
	wants(t, out, "claude opus")
	rep := readReport(t, root)
	if rep.Base == nil || rep.Base.Name != "nextjs-15" || rep.Base.Source != url+"#main stack nextjs-15" || len(rep.Base.Pin) != 12 {
		t.Fatalf("base: %+v", rep.Base)
	}
	if len(rep.Modules) != 4 {
		t.Fatalf("modules: %+v", rep.Modules)
	}
	for i, want := range []struct{ name, source string }{
		{"core", url + "#main:harness/modules/core"},
		{"tools", url + "#main:harness/modules/tools"},
		{"app", "modules/app"},
		{"extra", url + "#main module extra"},
	} {
		if m := rep.Modules[i]; m.Name != want.name || m.Source != want.source {
			t.Errorf("modules[%d] = %s from %s, want %s from %s", i, m.Name, m.Source, want.name, want.source)
		}
		if m := rep.Modules[i]; m.Base != (i < 2) {
			t.Errorf("modules[%d] base = %v", i, m.Base)
		}
	}
	if rep.Modules[3].Pin != rep.Base.Pin {
		t.Errorf("extra is pinned to %s, the base to %s", rep.Modules[3].Pin, rep.Base.Pin)
	}
	out, err = run(t, "harness", "inspect")
	if err != nil {
		t.Fatal(err)
	}
	entries := entryTable(out)
	if entries["skills/review"] != "core" || entries["skills/deploy"] != "app" || entries["skills/extra"] != "extra" {
		t.Errorf("entries: %v", entries)
	}
}

// TestABaseModuleExportedWithAPathIsRecordedByItsFolder is a git base whose stack lists
// core and tools by name alone, and whose exports.modules lists tools with a path: the
// report records core by the folder of its name and tools by the folder at the path,
// each at the pinned commit.
func TestABaseModuleExportedWithAPathIsRecordedByItsFolder(t *testing.T) {
	dir := tempDir(t)
	runGit(t, dir, "init", "-q", "-b", "main")
	runGit(t, dir, "config", "user.name", "Publisher")
	runGit(t, dir, "config", "user.email", "op@example.com")
	writeFile(t, filepath.Join(dir, "qory.yaml"), "apiVersion: qory.dev/v1alpha1\nexports:\n  dir: harness\n  stacks: [nextjs-15]\n  modules:\n    - core\n    - {name: tools, path: shared/tools}\n")
	writeFile(t, filepath.Join(dir, "harness", "stacks", "nextjs-15", "qory-stack.yaml"), baseStack)
	writeManifest(t, filepath.Join(dir, "harness", "modules", "core"), "core")
	writeFile(t, filepath.Join(dir, "harness", "modules", "core", "skills", "review", "SKILL.md"), "# review\n")
	writeManifest(t, filepath.Join(dir, "harness", "modules", "shared", "tools"), "tools")
	writeFile(t, filepath.Join(dir, "harness", "modules", "shared", "tools", "scripts", "check.sh"), "#!/bin/sh\n")
	runGit(t, dir, "add", "-A")
	runGit(t, dir, "commit", "-q", "-m", "harness")
	url := "file://" + dir
	root := newCheckout(t)
	writeFile(t, filepath.Join(root, "qory.yaml"), "apiVersion: qory.dev/v1alpha1\nharness:\n  extends: {git: "+url+", ref: main, stack: nextjs-15}\n"+consumerTarget+"  modules:\n    - name: app\n")
	writeManifest(t, filepath.Join(root, "modules", "app"), "app")
	if out, err := run(t, "harness", "compose"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	rep := readReport(t, root)
	if len(rep.Modules) != 3 {
		t.Fatalf("modules: %+v", rep.Modules)
	}
	for i, want := range []struct{ name, source string }{
		{"core", url + "#main:harness/modules/core"},
		{"tools", url + "#main:harness/modules/shared/tools"},
	} {
		if m := rep.Modules[i]; m.Name != want.name || m.Source != want.source || !m.Base || m.Pin != rep.Base.Pin {
			t.Errorf("modules[%d] = %s from %s pinned %s, want base module %s from %s pinned %s", i, m.Name, m.Source, m.Pin, want.name, want.source, rep.Base.Pin)
		}
	}
}

// TestExtendsAnExportedStackByPath is the same consumer with the publisher's checkout
// on disk beside its own: the base and the extra module resolve through the exports of
// that repository, and the base's modules are recorded by a relative path.
func TestExtendsAnExportedStackByPath(t *testing.T) {
	root := newCheckout(t)
	harness := filepath.Join(filepath.Dir(root), "harness")
	publisherTree(t, harness)
	runGit(t, harness, "init", "-q")
	writeFile(t, filepath.Join(root, "qory.yaml"), exportsCompose("../harness", "nextjs-15"))
	writeManifest(t, filepath.Join(root, "modules", "app"), "app")
	if _, err := run(t, "harness", "compose"); err != nil {
		t.Fatal(err)
	}
	rep := readReport(t, root)
	if rep.Base == nil || rep.Base.Source != "../harness stack nextjs-15" || rep.Base.Pin != "working-tree" {
		t.Fatalf("base: %+v", rep.Base)
	}
	if rep.Modules[0].Source != "../harness/harness/modules/core" || rep.Modules[3].Source != "../harness module extra" {
		t.Errorf("modules: %s, %s", rep.Modules[0].Source, rep.Modules[3].Source)
	}
}

// TestAnExportNotListedIsRefused names a stack the publisher does not export, and a
// module it keeps to itself: each message names the repository and what it exports.
func TestAnExportNotListedIsRefused(t *testing.T) {
	url := publisherRepo(t)
	root := newCheckout(t)
	writeFile(t, filepath.Join(root, "qory.yaml"), exportsCompose(url, "other"))
	writeManifest(t, filepath.Join(root, "modules", "app"), "app")
	_, err := run(t, "harness", "compose")
	if want := "Check the stack in extends.\n  " + url + " at main exports no stack named other; stacks: nextjs-15\n  extends is " + url + "#main stack other."; err == nil || !strings.Contains(err.Error(), want) || cmd.ExitCode(err) != cmd.ExitInput {
		t.Fatalf("a stack not exported: err = %v, exit %d; want %q", err, cmd.ExitCode(err), want)
	}
	writeFile(t, filepath.Join(root, "qory.yaml"), strings.Replace(exportsCompose(url, "nextjs-15"), "module: extra", "module: secret", 1))
	_, err = run(t, "harness", "compose")
	if want := "Check the source of module extra.\n  " + url + " at main exports no module named secret; modules: core, tools, extra"; err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("a module not exported: err = %v; want %q", err, want)
	}
}

// TestConfigPrintsAModuleExportedWithAPath is qory config in a harness repository that
// lists nextjs in exports.modules with a path: the row prints the entry as the file
// writes it, and a manifest missing from the folder at the path is refused with that
// folder.
func TestConfigPrintsAModuleExportedWithAPath(t *testing.T) {
	root := newCheckout(t)
	writeFile(t, filepath.Join(root, "qory.yaml"), "apiVersion: qory.dev/v1alpha1\nexports:\n  modules:\n    - core\n    - {name: nextjs, path: software-factory/plugins/nextjs}\n")
	writeManifest(t, filepath.Join(root, "modules", "core"), "core")
	writeManifest(t, filepath.Join(root, "modules", "software-factory", "plugins", "nextjs"), "nextjs")
	out, err := run(t, "config")
	if err != nil {
		t.Fatal(err)
	}
	rows := map[string]string{}
	for _, line := range strings.Split(out, "\n") {
		if f := columns.Split(strings.TrimSpace(line), -1); len(f) == 3 {
			rows[f[0]] = f[1] + " | " + f[2]
		}
	}
	if want := "core, {name: nextjs, path: software-factory/plugins/nextjs} | qory.yaml"; rows["exports.modules"] != want {
		t.Errorf("exports.modules = %q, want %q:\n%s", rows["exports.modules"], want, out)
	}
	if err := os.RemoveAll(filepath.Join(root, "modules", "software-factory")); err != nil {
		t.Fatal(err)
	}
	_, err = run(t, "config")
	if want := "exports.modules lists nextjs, and modules/software-factory/plugins/nextjs contains neither qory-module.yaml nor .claude-plugin/plugin.json."; err == nil || !strings.Contains(err.Error(), want) || cmd.ExitCode(err) != cmd.ExitInput {
		t.Fatalf("a missing module: err = %v, exit %d; want %q", err, cmd.ExitCode(err), want)
	}
}

// TestANestedModuleIsComposedByItsName is a checkout whose stack lists software-factory
// and nextjs by name, and whose exports.modules lists nextjs with a path inside
// software-factory. A compose into a home outside the checkout copies both modules:
// nextjs from the folder at its path, and software-factory without that folder. Each
// module's skill is composed from that module.
func TestANestedModuleIsComposedByItsName(t *testing.T) {
	root := newCheckout(t)
	writeFile(t, filepath.Join(root, "qory.yaml"), ownStack("target:\n  runtime: claude\nmodules:\n  - name: software-factory\n  - name: nextjs\n")+
		"exports:\n  modules:\n    - software-factory\n    - {name: nextjs, path: software-factory/plugins/nextjs}\n")
	factory := filepath.Join(root, "modules", "software-factory")
	writeManifest(t, factory, "software-factory")
	writeFile(t, filepath.Join(factory, "skills", "plan", "SKILL.md"), "---\nname: plan\ndescription: Plans the work.\n---\n\nSteps.\n")
	writeFile(t, filepath.Join(factory, "plugins", "README.md"), "# plugins\n")
	nextjs := filepath.Join(factory, "plugins", "nextjs")
	writeManifest(t, nextjs, "nextjs")
	writeFile(t, filepath.Join(nextjs, "skills", "build", "SKILL.md"), "---\nname: build\ndescription: Builds the app.\n---\n\nSteps.\n")
	runGit(t, root, "add", "-A")
	runGit(t, root, "commit", "-q", "-m", "modules")
	homes := tempDir(t)
	out, err := run(t, "harness", "compose", "--home", homes)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	home := filepath.Join(homes, checkout.Key(root))
	if _, err := os.Lstat(filepath.Join(home, "modules", "software-factory", "plugins", "nextjs")); !os.IsNotExist(err) {
		t.Errorf("the copy of software-factory holds plugins/nextjs: %v", err)
	}
	for _, kept := range []string{
		filepath.Join("software-factory", "plugins", "README.md"),
		filepath.Join("software-factory", "skills", "plan", "SKILL.md"),
		filepath.Join("nextjs", "qory-module.yaml"),
		filepath.Join("nextjs", "skills", "build", "SKILL.md"),
	} {
		if info, err := os.Lstat(filepath.Join(home, "modules", kept)); err != nil || !info.Mode().IsRegular() {
			t.Errorf("the home lacks a copy of modules/%s: %v", kept, err)
		}
	}
	out, err = run(t, "harness", "inspect", "--home", home)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if entries := entryTable(out); entries["skills/plan"] != "software-factory" || entries["skills/build"] != "nextjs" {
		t.Errorf("entries: %v\n%s", entries, out)
	}
}

// TestConfigPrintsThePublishersExports is qory config in the harness repository: the
// exports are rows with the file as their origin, and a listed module with no
// manifest behind it is refused naming the directory.
func TestConfigPrintsThePublishersExports(t *testing.T) {
	root := newCheckout(t)
	publisherTree(t, root)
	out, err := run(t, "config")
	if err != nil {
		t.Fatal(err)
	}
	rows := map[string]string{}
	for _, line := range strings.Split(out, "\n") {
		if f := columns.Split(strings.TrimSpace(line), -1); len(f) == 3 {
			rows[f[0]] = f[1] + " | " + f[2]
		}
	}
	for key, want := range map[string]string{
		"exports.dir.stacks":  "harness/stacks | qory.yaml",
		"exports.dir.modules": "harness/modules | qory.yaml",
		"exports.stacks":      "nextjs-15 | qory.yaml",
		"exports.modules":     "core, tools, extra | qory.yaml",
	} {
		if rows[key] != want {
			t.Errorf("%s = %q, want %q:\n%s", key, rows[key], want, out)
		}
	}
	if err := os.RemoveAll(filepath.Join(root, "harness", "modules", "extra")); err != nil {
		t.Fatal(err)
	}
	_, err = run(t, "config")
	if want := "Add qory-module.yaml or .claude-plugin/plugin.json to the module, or remove its export.\n  exports.modules lists extra, and harness/modules/extra contains neither qory-module.yaml nor .claude-plugin/plugin.json."; err == nil || !strings.Contains(err.Error(), want) || cmd.ExitCode(err) != cmd.ExitInput {
		t.Fatalf("a stale list: err = %v, exit %d; want %q", err, cmd.ExitCode(err), want)
	}
}
