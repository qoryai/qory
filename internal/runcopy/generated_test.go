package runcopy

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"slices"
	"testing"
)

// TestEmbeddedGeneratedFoldersIsTheContract keeps the package's copy equal to
// contracts/harness/v1/generated-folders.json, byte for byte, and checks that it decodes.
func TestEmbeddedGeneratedFoldersIsTheContract(t *testing.T) {
	want, err := os.ReadFile("../../contracts/harness/v1/generated-folders.json")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(generatedFile, want) {
		t.Fatal("internal/runcopy/generated-folders.json differs from contracts/harness/v1/generated-folders.json")
	}
	if _, err := decodeGenerated(generatedFile); err != nil {
		t.Fatal(err)
	}
}

// TestTheSessionListHasTheFileAndTheModulesFolders: the git session's list names the nine folders
// of the file alone, and with the folders of the modules, each once.
func TestTheSessionListHasTheFileAndTheModulesFolders(t *testing.T) {
	base := "0123456789abcdef0123456789abcdef01234567"
	const nine = ".gradle .next .venv __pycache__ build dist node_modules target venv"
	for _, c := range []struct {
		modules []string
		want    string
	}{
		{nil, nine},
		{[]string{"obj", "bin", "node_modules"}, ".gradle .next .venv __pycache__ bin build dist node_modules obj target venv"},
	} {
		t.Run(c.want, func(t *testing.T) {
			isolate(t)
			d := newDir(t)
			if _, err := d.GitSession(context.Background(), "main", "", []Repository{{Base: base}}, nil, c.modules); err != nil {
				t.Fatal(err)
			}
			want := "rel='.' base=" + base + " icase=false links=0 setup=0 since=0 generated='" + c.want + "'\nset --\n"
			if got := read(t, d.Bundle(), "list-0"); got != want {
				t.Errorf("the list is %q, want %q", got, want)
			}
		})
	}
}

// TestCopyBackCountsNoFolderOfAModule is a run that writes more into obj than the budget allows:
// with obj from a module, all of it comes back; with no module, obj counts and the copy back stops.
func TestCopyBackCountsNoFolderOfAModule(t *testing.T) {
	isolate(t)
	src := t.TempDir()
	d := newDir(t)
	if err := d.CopyFolder(context.Background(), src); err != nil {
		t.Fatal(err)
	}
	want := []string{"obj/sub/f0", "obj/sub/f1", "obj/sub/f2"}
	for _, rel := range want {
		write(t, d.Work(), rel, "generated\n")
	}
	if _, err := d.copyBackWith(context.Background(), src, nil, 2, 1<<20); err == nil {
		t.Error("with no module, three files in obj passed a budget of two")
	}
	r, err := d.copyBackWith(context.Background(), src, []string{"obj"}, 2, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	if slices.Sort(r.Copied); !slices.Equal(r.Copied, want) {
		t.Errorf("copied %q, want %q", r.Copied, want)
	}
}

// TestAFolderOfAModuleKeepsNoCopy is a setup that writes a rule that ignores obj and writes there,
// and an agent that writes there too: with obj from a module, nothing stays behind; with no module,
// the copy stays and lists the file.
func TestAFolderOfAModuleKeepsNoCopy(t *testing.T) {
	for _, c := range []struct {
		modules []string
		behind  bool
	}{
		{[]string{"obj"}, false},
		{nil, true},
	} {
		t.Run(fmt.Sprint(c.modules), func(t *testing.T) {
			d, repos, out := setupWith(t, func(t *testing.T, w string) {
				write(t, w, ".gitignore", "obj/\n")
				write(t, w, "obj/Debug/app.dll", "setup\n")
			})
			write(t, d.Work(), "obj/Debug/app.dll", "agent\n")
			s, err := d.GitSession(context.Background(), branch, "", repos, out, c.modules)
			if err != nil {
				t.Fatal(err)
			}
			printed, err := boundedSession(t, s)
			if err != nil {
				t.Fatalf("git session: %v\n%s", err, printed)
			}
			left := d.Left(repos)
			if left.Behind != c.behind || c.behind != slices.Contains(left.Ignored, "obj/Debug/app.dll") {
				t.Errorf("Left = %+v, want behind %t:\n%s", left, c.behind, printed)
			}
		})
	}
}
