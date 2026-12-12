package config_test

import (
	"path/filepath"
	"reflect"
	"testing"

	"github.com/qoryai/qory/internal/config"
	"github.com/qoryai/qory/internal/stack"
)

// TestDocumentIsTheRootsOwnComposeFile is what compose -f names a base for: nothing when
// the root holds no file or one of machine harness settings alone, the file when its
// harness section composes, and the error of a file that does not read, so a mistake
// in it is reported where it is.
func TestDocumentIsTheRootsOwnComposeFile(t *testing.T) {
	root := t.TempDir()
	got, err := config.Document(root)
	if err != nil || got != "" {
		t.Fatalf("no file: got %q, %v", got, err)
	}
	path := filepath.Join(root, "harness.yaml")
	writeRaw(t, path, "harness: {runtime: codex}\n")
	got, err = config.Document(root)
	if err != nil || got != "" {
		t.Fatalf("machine harness settings alone: got %q, %v", got, err)
	}
	writeRaw(t, path, "harness:\n  modules:\n    - name: app\n")
	got, err = config.Document(root)
	if err != nil || got != path {
		t.Fatalf("a document: got %q, %v", got, err)
	}
	writeRaw(t, path, "harness: {nope: 1}\n")
	_, err = config.Document(root)
	want := "Remove the key, or rename it to one harness.yaml reads.\n  Key \"nope\" is not one harness.yaml reads.\n  It is at line 1 of " + path + "."
	if err == nil || err.Error() != want {
		t.Fatalf("a file that does not read: err = %v, want %q", err, want)
	}
}

// TestOnBaseTakesTheBaseFromTheFlag is the checkout's document composed on the stack -f
// named: the base's directory, relative to the document, stands where extends would,
// whether the document left extends out or named a source of its own, and what it named
// comes back beside the stack so the compose can say what -f replaced. A document of
// extensions alone composes with no module of its own, and a document's target is kept,
// as it is under extends: a delivered stack carries none, so the target is the
// checkout's to set.
func TestOnBaseTakesTheBaseFromTheFlag(t *testing.T) {
	tmp := t.TempDir()
	base := filepath.Join(tmp, "tree", "nextjs-15", stack.FileName)
	writeRaw(t, base, stackDoc)
	path := filepath.Join(tmp, "app", "qory.yaml")
	rel := filepath.Join("..", "tree", "nextjs-15")
	writeRaw(t, path, "harness:\n  modules:\n    - name: app\n")
	p, named, err := config.OnBase(path, base)
	if err != nil {
		t.Fatal(err)
	}
	if p.Extends.Path != rel || named != (stack.Source{}) || len(p.Modules) != 1 || p.Modules[0].Name != "app" || p.File != path {
		t.Fatalf("without extends: %+v, named %+v", p, named)
	}
	writeRaw(t, path, "harness:\n  extends: {git: https://git.example.com/acme/harness, ref: main, path: x}\n  modules:\n    - name: app\n")
	p, named, err = config.OnBase(path, base)
	if err != nil {
		t.Fatal(err)
	}
	if want := (stack.Source{Git: "https://git.example.com/acme/harness", Ref: "main", Path: "x"}); p.Extends != (stack.Source{Path: rel}) || named != want {
		t.Fatalf("with extends: %+v, named %+v, want %+v", p.Extends, named, want)
	}
	writeRaw(t, path, "harness:\n  extensions:\n    consumer: {team: web}\n")
	p, named, err = config.OnBase(path, base)
	if err != nil {
		t.Fatal(err)
	}
	if p.Extends.Path != rel || named != (stack.Source{}) || len(p.Modules) != 0 || !reflect.DeepEqual(p.Extensions["consumer"], map[string]any{"team": "web"}) {
		t.Fatalf("extensions alone: %+v", p)
	}
	writeRaw(t, path, "harness:\n  target: {runtime: claude, model: opus}\n  modules:\n    - name: app\n")
	p, named, err = config.OnBase(path, base)
	if err != nil {
		t.Fatal(err)
	}
	if p.Extends.Path != rel || named != (stack.Source{}) || p.Target.Runtimes.String() != "claude" || p.Target.Model != "opus" || len(p.Modules) != 1 {
		t.Fatalf("with a target: %+v", p)
	}
}

// TestOnBaseRefusesWhatIsNoDocument is a section of machine harness settings alone,
// which is no document, and a harness.yaml with a key it does not read, whose message
// names the file by that name.
func TestOnBaseRefusesWhatIsNoDocument(t *testing.T) {
	tmp := t.TempDir()
	base := filepath.Join(tmp, "tree", stack.FileName)
	path := filepath.Join(tmp, "app", "harness.yaml")
	for _, c := range []struct{ body, want string }{
		{"harness: {runtime: codex}\n", "Add modules, a stack to extend, or extensions to the harness section.\n  The section lists none of them.\n  harness is in " + path + "."},
		{"harness:\n  nope: 1\n", "Remove the key, or rename it to one harness.yaml reads.\n  Key \"nope\" is not one harness.yaml reads.\n  It is at line 2 of " + path + "."},
	} {
		writeRaw(t, path, c.body)
		_, _, err := config.OnBase(path, base)
		if err == nil || err.Error() != c.want {
			t.Errorf("%q: err = %v, want %q", c.body, err, c.want)
		}
	}
}

// TestOnBaseRefusesWorkflows is a document that lists workflows, composed on the stack
// -f selects: the stack is the base, whose workflows apply, so the document is refused
// with the fix in its file's name, whether it defines a stack or extends one.
func TestOnBaseRefusesWorkflows(t *testing.T) {
	tmp := t.TempDir()
	base := filepath.Join(tmp, "tree", stack.FileName)
	writeRaw(t, base, stackDoc)
	for _, name := range []string{"qory.yaml", "harness.yaml"} {
		path := filepath.Join(tmp, "app-"+name, name)
		for _, body := range []string{
			"harness:\n  target: {runtime: claude}\n  modules:\n    - name: app\n  workflows:\n    fix: {name: Fix, access: write}\n",
			"harness:\n  extends: {path: ../tree}\n  workflows:\n    fix: {access: read}\n",
		} {
			writeRaw(t, path, body)
			want := "Remove workflows from " + name + ", or leave out -f.\n  -f selects the base, and its workflows apply.\n  harness.workflows is in " + path + "."
			if _, _, err := config.OnBase(path, base); err == nil || err.Error() != want {
				t.Errorf("%s %q: err = %v, want %q", name, body, err, want)
			}
		}
	}
}
