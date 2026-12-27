package exports_test

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/qoryai/qory/internal/exports"
)

// write puts a qory.yaml with the given body under its apiVersion into a fresh
// repository root and returns the root.
func write(t *testing.T, body string) string {
	t.Helper()
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, exports.FileName), []byte("apiVersion: qory.dev/v1alpha1\n"+body), 0o644); err != nil {
		t.Fatal(err)
	}
	return root
}

// touch creates an empty file and the directories above it.
func touch(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, nil, 0o644); err != nil {
		t.Fatal(err)
	}
}

// TestReadDefaultsTheDirectoriesToTheRoot is a section with names alone: the stacks are
// under stacks/ and the modules under modules/, and each export resolves to its directory.
func TestReadDefaultsTheDirectoriesToTheRoot(t *testing.T) {
	root := write(t, "exports:\n  stacks: [nextjs]\n  modules: [core, nextjs]\n")
	e, err := exports.Read(root)
	if err != nil {
		t.Fatal(err)
	}
	if e.Root != root || e.File != filepath.Join(root, "qory.yaml") || e.Dir.Stacks != "stacks" || e.Dir.Modules != "modules" {
		t.Fatalf("got %+v", e)
	}
	if dir, err := e.Stack("nextjs"); err != nil || dir != filepath.Join("stacks", "nextjs") {
		t.Errorf("stack nextjs = %q, %v", dir, err)
	}
	if dir, err := e.Module("core"); err != nil || dir != filepath.Join("modules", "core") {
		t.Errorf("module core = %q, %v", dir, err)
	}
}

// TestReadTakesDirAsOneDirectoryOrTwo is the two forms of dir: a string is the directory
// holding stacks/ and modules/, a map names each directory as it is.
func TestReadTakesDirAsOneDirectoryOrTwo(t *testing.T) {
	root := write(t, "exports:\n  dir: ./harness\n  stacks: [nextjs]\n")
	e, err := exports.Read(root)
	if err != nil {
		t.Fatal(err)
	}
	if e.Dir.Stacks != filepath.Join("harness", "stacks") || e.Dir.Modules != filepath.Join("harness", "modules") {
		t.Errorf("string dir: %+v", e.Dir)
	}
	root = write(t, "exports:\n  dir: {stacks: ./stacks, modules: lib/modules}\n  modules: [core]\n")
	if e, err = exports.Read(root); err != nil {
		t.Fatal(err)
	}
	if e.Dir.Stacks != "stacks" || e.Dir.Modules != filepath.Join("lib", "modules") {
		t.Errorf("map dir: %+v", e.Dir)
	}
	if dir, err := e.Module("core"); err != nil || dir != filepath.Join("lib", "modules", "core") {
		t.Errorf("module core = %q, %v", dir, err)
	}
	// dir alone sets where a module named without a source is read from.
	root = write(t, "exports:\n  dir: harness\n")
	if e, err := exports.Read(root); err != nil || e.Dir.Modules != filepath.Join("harness", "modules") {
		t.Errorf("modules dir = %+v, %v", e, err)
	}
}

// TestReadIsNilWithoutASection is a root with no qory.yaml, and one whose file has no
// exports section: neither is an error.
func TestReadIsNilWithoutASection(t *testing.T) {
	for _, root := range []string{t.TempDir(), write(t, "harness: {runtime: claude}\nworktree: {base: main}\n")} {
		if e, err := exports.Read(root); e != nil || err != nil {
			t.Errorf("%s: got %+v, %v", root, e, err)
		}
	}
}

// TestReadTakesAModuleWithAPath is a section that lists one module by name and one as a
// map with a path: both names are listed, Module returns the folder at the path for the
// second, and ModuleDir returns the folder of the name for a module the section does
// not list.
func TestReadTakesAModuleWithAPath(t *testing.T) {
	root := write(t, "exports:\n  dir: harness\n  modules:\n    - core\n    - {name: nextjs, path: software-factory/plugins/nextjs}\n")
	e, err := exports.Read(root)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(e.Modules, ",") != "core,nextjs" {
		t.Errorf("modules = %v", e.Modules)
	}
	if dir, err := e.Module("core"); err != nil || dir != filepath.Join("harness", "modules", "core") {
		t.Errorf("module core = %q, %v", dir, err)
	}
	if dir, err := e.Module("nextjs"); err != nil || dir != filepath.Join("harness", "modules", "software-factory", "plugins", "nextjs") {
		t.Errorf("module nextjs = %q, %v", dir, err)
	}
	if dir := e.ModuleDir("tools"); dir != filepath.Join("harness", "modules", "tools") {
		t.Errorf("module tools = %q", dir)
	}
	if _, err := e.Module("tools"); err == nil || err.Error() != "exports no module named tools; modules: core, nextjs" {
		t.Errorf("a module not listed: %v", err)
	}
}

// TestReadRefusesABadModulePath is each mistake in a module entry written as a map: a
// path that is absolute, leads up, is empty, missing or ".", has a backslash, two slashes
// in a row, a slash at the end or a "." folder; a map without a name; a key the map does
// not have; an entry that is neither a name nor a map; and a name listed twice, once with
// a path.
func TestReadRefusesABadModulePath(t *testing.T) {
	bad := func(path string) string {
		return "Set the path of nextjs in exports.modules to a folder in the modules directory.\n  exports.modules sets the path of nextjs to " + path + `. A path is relative to the modules directory, separates its folders with one /, does not end with /, and has no "." or ".." folder.`
	}
	for _, c := range []struct{ body, want string }{
		{"exports: {modules: [{name: nextjs, path: /srv/nextjs}]}\n", bad(`"/srv/nextjs"`)},
		{"exports: {modules: [{name: nextjs, path: ../nextjs}]}\n", bad(`"../nextjs"`)},
		{"exports: {modules: [{name: nextjs, path: a/../nextjs}]}\n", bad(`"a/../nextjs"`)},
		{"exports: {modules: [{name: nextjs, path: .}]}\n", bad(`"."`)},
		{"exports: {modules: [{name: nextjs, path: ./nextjs}]}\n", bad(`"./nextjs"`)},
		{"exports: {modules: [{name: nextjs, path: a//nextjs}]}\n", bad(`"a//nextjs"`)},
		{"exports: {modules: [{name: nextjs, path: a/nextjs/}]}\n", bad(`"a/nextjs/"`)},
		{"exports: {modules: [{name: nextjs, path: 'a\\nextjs'}]}\n", bad(`"a\\nextjs"`)},
		{"exports: {modules: [{name: nextjs, path: ''}]}\n", "Set the path of nextjs in exports.modules to a folder in the modules directory.\n  A map in exports.modules needs a path."},
		{"exports: {modules: [{name: nextjs}]}\n", "Set the path of nextjs in exports.modules to a folder in the modules directory.\n  A map in exports.modules needs a path."},
		{"exports: {modules: [core, {path: a/nextjs}]}\n", "Add a name to each map in exports.modules.\n  A map in exports.modules has the keys name and path."},
		{"exports: {modules: [{name: nextjs, paths: a/nextjs}]}\n", "Remove the key \"paths\" from exports.modules.\n  A map in exports.modules has the keys name and path."},
		{"exports: {modules: [[nextjs]]}\n", "Set each entry of exports.modules to a module name, or to a map with the keys name and path.\n  A name is read from the folder of that name in the modules directory, and path sets another folder there."},
		{"exports: {modules: [{name: a/b, path: a/b}]}\n", "Set each name in exports.modules to one path segment.\n  exports.modules lists \"a/b\"."},
		{"exports: {modules: [nextjs, {name: nextjs, path: a/nextjs}]}\n", "List nextjs once in exports.modules.\n  exports.modules lists it twice."},
	} {
		root := write(t, c.body)
		_, err := exports.Read(root)
		if err == nil || !strings.Contains(err.Error(), c.want) || !strings.Contains(err.Error(), root) {
			t.Errorf("%q: error %v, want one naming the file and %q", c.body, err, c.want)
		}
	}
}

// TestReadRefuses is every mistake in the section: a section naming nothing, a name
// that is not a segment or is listed twice, a directory outside the repository or
// missing from the map form, a key inside the section the reader does not know, and
// another apiVersion. A key elsewhere in the file is not the section's to refuse, but a
// YAML alias anywhere in it is the file's to refuse.
func TestReadRefuses(t *testing.T) {
	for _, c := range []struct{ body, want string }{
		{"exports: {}\n", "List stacks or modules under exports, or set exports.dir.\n  exports lists no stacks and no modules."},
		{"exports: {stacks: [a/b]}\n", "Set each name in exports.stacks to one path segment.\n  exports.stacks lists \"a/b\"."},
		{"exports: {modules: [core, core]}\n", "List core once in exports.modules.\n  exports.modules lists it twice."},
		{"exports: {dir: ../shared, modules: [core]}\n", "Set the stacks directory of exports.dir to a path inside the repository.\n  exports.dir stacks is \"../shared/stacks\", which is not a directory inside the repository."},
		{"exports: {dir: /srv/harness, modules: [core]}\n", "Set the stacks directory of exports.dir to a path inside the repository.\n  exports.dir stacks is \"/srv/harness/stacks\", which is not a directory inside the repository."},
		{"exports: {dir: {stacks: ./s}, modules: [core]}\n", "Set the modules directory of exports.dir.\n  exports.dir sets no modules directory, and the map form sets both."},
		{"exports: {dir: {stacks: ./s, module: ./m}}\n", "Remove the key \"module\" from exports.dir.\n  A dir map has the keys stacks and modules."},
		{"exports: {dir: \"\", modules: [core]}\n", "Set exports.dir to a directory relative to the repository root.\n  exports.dir is empty."},
		{"exports: {dir: [a, b], modules: [core]}\n", "Set exports.dir to one directory, or to a map of the stacks and modules directories.\n  A directory contains stacks/ and modules/, and a map sets each directory."},
		{"exports: {stack: [nextjs]}\n", "Key \"stack\" is not one qory.yaml reads."},
	} {
		root := write(t, c.body)
		_, err := exports.Read(root)
		if err == nil || !strings.Contains(err.Error(), c.want) || !strings.Contains(err.Error(), root) {
			t.Errorf("%q: error %v, want one naming the file and %q", c.body, err, c.want)
		}
	}
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "qory.yaml"), []byte("apiVersion: qory.dev/v2\nexports: {modules: [core]}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := exports.Read(root); err == nil || !strings.Contains(err.Error(), `This qory reads qory.dev/v1alpha1, and apiVersion is "qory.dev/v2".`) {
		t.Errorf("another apiVersion: %v", err)
	}
	root = write(t, "exports: {modules: [core]}\nharnes: {runtime: claude}\n")
	if _, err := exports.Read(root); err != nil {
		t.Errorf("a key outside the section was refused: %v", err)
	}
	root = t.TempDir()
	file := filepath.Join(root, exports.AltFileName)
	if err := os.WriteFile(file, []byte("harness:\n  extensions:\n    ci: &ci {ignore: [lint]}\n    cd: *ci\nexports: {modules: [core]}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := exports.Read(root); err == nil || err.Error() != "Write the value out in full in place of the YAML alias.\n  *ci at line 4 is a YAML alias, which harness.yaml may not contain.\n  The file is "+file+"." {
		t.Errorf("an alias outside the section: %v", err)
	}
}

// TestAnExportNotListedNamesTheOthers asks for a stack and a module the section does not
// list: the error says what is exported, or that nothing of that kind is.
func TestAnExportNotListedNamesTheOthers(t *testing.T) {
	root := write(t, "exports:\n  modules: [core, tools]\n")
	e, err := exports.Read(root)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.Module("nextjs"); err == nil || err.Error() != "exports no module named nextjs; modules: core, tools" {
		t.Errorf("module: %v", err)
	}
	if _, err := e.Stack("nextjs"); err == nil || err.Error() != "exports no stack named nextjs; it exports no stacks" {
		t.Errorf("stack: %v", err)
	}
}

// TestVerifyWantsEveryExportOnDisk is the publisher's check: an exported stack without
// its qory-stack.yaml, or a module without its qory-module.yaml, is named with the
// directory that lacks the file, and a section whose exports are all there passes.
func TestVerifyWantsEveryExportOnDisk(t *testing.T) {
	root := write(t, "exports:\n  dir: harness\n  stacks: [nextjs]\n  modules: [core]\n")
	e, err := exports.Read(root)
	if err != nil {
		t.Fatal(err)
	}
	want := "Add qory-stack.yaml to the directory of an export, or remove the export from exports.stacks.\n  exports.stacks lists nextjs, and harness/stacks/nextjs contains no qory-stack.yaml.\n  exports.stacks is in " + root + "/qory.yaml."
	if err := e.Verify(); err == nil || err.Error() != want {
		t.Errorf("no stack: %v\nwant %s", err, want)
	}
	touch(t, filepath.Join(root, "harness", "stacks", "nextjs", "qory-stack.yaml"))
	want = "Add qory-module.yaml or .claude-plugin/plugin.json to the module, or remove its export.\n  exports.modules lists core, and harness/modules/core contains neither qory-module.yaml nor .claude-plugin/plugin.json.\n  exports.modules is in " + root + "/qory.yaml."
	if err := e.Verify(); err == nil || err.Error() != want {
		t.Errorf("no module: %v\nwant %s", err, want)
	}
	touch(t, filepath.Join(root, "harness", "modules", "core", "qory-module.yaml"))
	if err := e.Verify(); err != nil {
		t.Errorf("all there: %v", err)
	}
}

// TestVerifyReadsAModuleAtItsPath is an exported module listed with a path: a manifest in
// the folder of its name does not count, the refusal contains the folder at the path, and
// a manifest there passes.
func TestVerifyReadsAModuleAtItsPath(t *testing.T) {
	root := write(t, "exports:\n  modules: [{name: nextjs, path: software-factory/plugins/nextjs}]\n")
	e, err := exports.Read(root)
	if err != nil {
		t.Fatal(err)
	}
	touch(t, filepath.Join(root, "modules", "nextjs", "qory-module.yaml"))
	want := "Add qory-module.yaml or .claude-plugin/plugin.json to the module, or remove its export.\n  exports.modules lists nextjs, and modules/software-factory/plugins/nextjs contains neither qory-module.yaml nor .claude-plugin/plugin.json.\n  exports.modules is in " + root + "/qory.yaml."
	if err := e.Verify(); err == nil || err.Error() != want {
		t.Errorf("no module at the path: %v\nwant %s", err, want)
	}
	touch(t, filepath.Join(root, "modules", "software-factory", "plugins", "nextjs", ".claude-plugin", "plugin.json"))
	if err := e.Verify(); err != nil {
		t.Errorf("a plugin at the path: %v", err)
	}
	touch(t, filepath.Join(root, "modules", "software-factory", "plugins", "nextjs", "qory-module.yaml"))
	if err := e.Verify(); err != nil {
		t.Errorf("all there: %v", err)
	}
}

// TestReadTakesEitherNameAndNoAPIVersion is the section under the file's second name,
// harness.yaml, read as the qory.yaml is, without an apiVersion, which the file may leave
// out; and the refusal of a root holding both names.
func TestReadTakesEitherNameAndNoAPIVersion(t *testing.T) {
	root := t.TempDir()
	other := filepath.Join(root, exports.AltFileName)
	if err := os.WriteFile(other, []byte("exports:\n  modules: [core]\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	e, err := exports.Read(root)
	if err != nil {
		t.Fatal(err)
	}
	if e == nil || e.File != other || len(e.Modules) != 1 {
		t.Fatalf("exports = %+v", e)
	}
	if err := os.WriteFile(filepath.Join(root, exports.FileName), []byte("exports:\n  modules: [core]\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err = exports.Read(root)
	if err == nil || !strings.Contains(err.Error(), "Remove qory.yaml or harness.yaml.\n  ") {
		t.Fatalf("both names: %v", err)
	}
}

// TestResolveAPIVersionReadsARetiredSpelling is the version a document is read as: the
// current one for itself and for a retired version, which the section reader takes the
// same way, and an error for any other.
func TestResolveAPIVersionReadsARetiredSpelling(t *testing.T) {
	for _, c := range []struct{ version, want string }{
		{exports.APIVersion, exports.APIVersion},
		{"qory.ai/v1alpha1", exports.APIVersion},
	} {
		got, err := exports.ResolveAPIVersion(c.version)
		if err != nil || got != c.want {
			t.Errorf("%q: got %q, %v, want %q", c.version, got, err, c.want)
		}
	}
	for _, version := range []string{"", "qory.dev/v2", "qory.ai/v1alpha2", "QORY.DEV/V1ALPHA1"} {
		got, err := exports.ResolveAPIVersion(version)
		want := "Set apiVersion to qory.dev/v1alpha1.\n  This qory reads qory.dev/v1alpha1, and apiVersion is \"" + version + "\".\n  apiVersion is in the file."
		if err == nil || err.Error() != want || got != "" {
			t.Errorf("%q: got %q, %v, want %q", version, got, err, want)
		}
	}
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, exports.FileName), []byte("apiVersion: qory.ai/v1alpha1\nexports: {modules: [core]}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	e, err := exports.Read(root)
	if err != nil || e == nil || len(e.Modules) != 1 {
		t.Fatalf("the retired spelling: %+v, %v", e, err)
	}
}

// TestRangeIsTheQoryKeyAsWritten is the repository's qory key, which every stack it
// delivers is held to: returned as the file writes it, with the file, under either
// name; "" for a root without a file and for a file naming no range; and the error of a
// file that does not read, since the key is not parsed here.
func TestRangeIsTheQoryKeyAsWritten(t *testing.T) {
	root := write(t, "qory: \" >=0.5.0 \"\nexports: {modules: [core]}\n")
	value, file, err := exports.Range(root)
	if err != nil || value != " >=0.5.0 " || file != filepath.Join(root, exports.FileName) {
		t.Errorf("a range: %q from %q, %v", value, file, err)
	}
	root = write(t, "harness: {runtime: claude}\n")
	if value, file, err = exports.Range(root); err != nil || value != "" || file != filepath.Join(root, exports.FileName) {
		t.Errorf("no key: %q from %q, %v", value, file, err)
	}
	if value, file, err = exports.Range(t.TempDir()); err != nil || value != "" || file != "" {
		t.Errorf("no file: %q from %q, %v", value, file, err)
	}
	root = t.TempDir()
	other := filepath.Join(root, exports.AltFileName)
	if err := os.WriteFile(other, []byte("qory: \">=0.4.0\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if value, file, err = exports.Range(root); err != nil || value != ">=0.4.0" || file != other {
		t.Errorf("harness.yaml: %q from %q, %v", value, file, err)
	}
	root = write(t, "qory: [0.5.0]\n")
	if _, _, err = exports.Range(root); err == nil || !strings.HasSuffix(err.Error(), "The file is "+filepath.Join(root, exports.FileName)+".") {
		t.Errorf("a key that is not a string: %v", err)
	}
}

// TestADirErrorHiddenHasNeitherTheDirectoryNorTheFile is the error of an exports.dir that
// leads out of the repository: its text has the directory and the file, and its hidden
// form has neither.
func TestADirErrorHiddenHasNeitherTheDirectoryNorTheFile(t *testing.T) {
	root := write(t, "exports: {dir: ../shared, modules: [core]}\n")
	_, err := exports.Read(root)
	var de *exports.DirError
	if !errors.As(err, &de) {
		t.Fatalf("%v, want a DirError", err)
	}
	if text := de.Error(); !strings.Contains(text, "../shared") || !strings.Contains(text, root) {
		t.Errorf("the text is %q, want the directory and the file", text)
	}
	if hidden := de.Hidden(); strings.Contains(hidden, "shared") || strings.Contains(hidden, root) {
		t.Errorf("the hidden text is %q, want neither the directory nor the file", hidden)
	}
}

// TestADecodeErrorKeepsTheDecoderError is a value the decoder cannot read: the refusal
// starts with its fix, and errors.As and errors.Is still match the decoder's error under
// it, as they did when the error was prefixed with the path.
func TestADecodeErrorKeepsTheDecoderError(t *testing.T) {
	root := write(t, "qory: [0.5.0]\n")
	_, _, err := exports.Range(root)
	if err == nil || !strings.HasPrefix(err.Error(), "Set each value in the file to the type its key takes.\n") {
		t.Fatalf("%v", err)
	}
	var te *yaml.TypeError
	if !errors.As(err, &te) {
		t.Errorf("errors.As finds no *yaml.TypeError under %v", err)
	}
	original := errors.New("yaml: line 3: did not find expected key")
	err = exports.DecodeError("f.yaml", original)
	if !errors.Is(err, original) || !strings.HasPrefix(err.Error(), "Correct the YAML syntax of the file.\n") {
		t.Errorf("%v: errors.Is = %v", err, errors.Is(err, original))
	}
	if prefixed := exports.Prefixed("module core", err); !errors.Is(prefixed, original) {
		t.Errorf("a prefixed refusal lost its cause: %v", prefixed)
	}
}

// TestAPathWithASecretIsPrintedAsAPhraseByEveryRead is each read of qory.yaml that fails
// in a folder whose name contains an access key secret: the refusal prints the folder as
// the phrase, and never prints the secret.
func TestAPathWithASecretIsPrintedAsAPhraseByEveryRead(t *testing.T) {
	for what, body := range map[string]string{
		"an unknown key": "exports: {stack: [nextjs]}\n",
		"a bad value":    "qory: [0.5.0]\n",
		"a bad section":  "exports: {}\n",
		"a bad dir":      "exports: {dir: ../x, modules: [core]}\n",
		"a repeated key": "exports: {modules: [core]}\nexports: {modules: [core]}\n",
		"an alias":       "a: &x 1\nb: *x\nexports: {modules: [core]}\n",
		"a syntax error": "exports: [\n",
	} {
		root := filepath.Join(t.TempDir(), "qak_AQIDBAUGBwgJCgsMDQ4PEBESExQVFhcYGRobHB0eHyA")
		if err := os.MkdirAll(root, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, exports.FileName), []byte("apiVersion: qory.dev/v1alpha1\n"+body), 0o644); err != nil {
			t.Fatal(err)
		}
		_, err := exports.Read(root)
		if err == nil {
			t.Errorf("%s: no refusal", what)
			continue
		}
		if strings.Contains(strings.ToLower(err.Error()), "qak_") || !strings.Contains(err.Error(), "(a name that contains an access key secret)") {
			t.Errorf("%s: the refusal does not hide the folder: %v", what, err)
		}
	}
}

// TestAReadErrorOfAFileWithASecretInItsNameEndsLine1WithAPeriod is the read error of a
// file whose name contains an access key secret: line 1 is the fix, ends with a period,
// and has the phrase in place of the name.
func TestAReadErrorOfAFileWithASecretInItsNameEndsLine1WithAPeriod(t *testing.T) {
	for _, name := range []string{"qak_AQIDBAUGBwgJCgsMDQ4PEBESExQVFhcYGRobHB0eHyA", "qak_AQIDBAUGBwgJCgsMDQ4PEBESExQVFhcYGRobHB0eHyA.yaml"} {
		path := "/tmp/" + name
		err := exports.ReadError(path, errors.New("open "+path+": permission denied"))
		first := strings.SplitN(err.Error(), "\n", 2)[0]
		if want := "Check that you can read (a name that contains an access key secret)."; first != want {
			t.Errorf("%s: line 1 is %q, want %q", name, first, want)
		}
		if strings.Contains(err.Error(), "qak_") {
			t.Errorf("%s: the refusal prints the secret: %v", name, err)
		}
	}
}
