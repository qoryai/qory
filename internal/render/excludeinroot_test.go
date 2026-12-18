package render_test

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/qoryai/qory/internal/render"
)

// TestExcludeWithNoGitWritesTheLineOnceInGitInfo: a checkout whose .git has no info folder
// gets .git/info/exclude with the line, once after two calls, and the lines it had stay.
func TestExcludeWithNoGitWritesTheLineOnceInGitInfo(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := render.ExcludeWithNoGit(root, "/.qory"); err != nil {
			t.Fatal(err)
		}
	}
	file := filepath.Join(root, ".git", "info", "exclude")
	if err := os.WriteFile(file, []byte("kept"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := render.ExcludeWithNoGit(root, "/.qory"); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(file); err != nil || string(got) != "kept\n/.qory\n" {
		t.Errorf("the exclude file is %q, %v", got, err)
	}
}

// TestExcludeWithNoGitHasNothingToDoWithNoGitFolder: a checkout with no .git has no
// exclude file, as for git, and gets none.
func TestExcludeWithNoGitHasNothingToDoWithNoGitFolder(t *testing.T) {
	root := t.TempDir()
	if err := render.ExcludeWithNoGit(root, "/.qory"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Join(root, ".git")); !os.IsNotExist(err) {
		t.Errorf(".git is there: %v", err)
	}
}

// TestWithNoGitRunsNoGitUntilDone is a checkout of [render.WithNoGit], given with a trailing
// slash: adding a line writes .git/info/exclude and taking it out leaves it, and neither
// runs git. Once done is called, twice, taking it out runs git and the line goes.
func TestWithNoGitRunsNoGitUntilDone(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(t.TempDir(), "config"))
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	gitIn(t, root, "init", "--quiet")
	git, err := exec.LookPath("git")
	if err != nil {
		t.Skip("no git")
	}
	bin, log := t.TempDir(), filepath.Join(t.TempDir(), "log")
	write(t, filepath.Join(bin, "git"), "#!/bin/sh\nprintf '%s\\n' \"$*\" >>'"+log+"'\nexec '"+git+"' \"$@\"\n")
	if err := os.Chmod(filepath.Join(bin, "git"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	file := filepath.Join(root, ".git", "info", "exclude")
	lines := func() []string {
		data, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		return strings.Split(string(data), "\n")
	}

	done := render.WithNoGit(root + "/")
	if err := render.Exclude(root, "/x"); err != nil {
		t.Fatal(err)
	}
	if err := render.RemoveExclude(root, "/x"); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(lines(), "/x") {
		t.Errorf("the line went or never came: %q", lines())
	}
	if got, _ := os.ReadFile(log); len(got) > 0 {
		t.Errorf("git ran: %q", got)
	}

	done()
	done()
	if err := render.RemoveExclude(root, "/x"); err != nil {
		t.Fatal(err)
	}
	if slices.Contains(lines(), "/x") {
		t.Errorf("the line stayed after done: %q", lines())
	}
	if got, _ := os.ReadFile(log); len(got) == 0 {
		t.Error("no git ran after done")
	}
}

// TestExcludeWithNoGitWritesNothingOutsideTheCheckout: a .git that a process of the run left
// to send the line elsewhere, by a link at .git, at .git/info or at the file, by a commondir
// file, or a .git that is a file, as a worktree's is, and a .git/info that is a file or an
// exclude file that is a folder, is a [*render.GitFolderError], and the folder outside the
// checkout stays as it was.
func TestExcludeWithNoGitWritesNothingOutsideTheCheckout(t *testing.T) {
	for name, leave := range map[string]func(t *testing.T, git, outside string){
		"a link at .git": func(t *testing.T, git, outside string) {
			if err := os.Remove(git); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(outside, git); err != nil {
				t.Fatal(err)
			}
		},
		"a file at .git": func(t *testing.T, git, outside string) {
			if err := os.Remove(git); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(git, []byte("gitdir: "+outside+"\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		},
		"a link at .git/info": func(t *testing.T, git, outside string) {
			if err := os.Symlink(filepath.Join(outside, "info"), filepath.Join(git, "info")); err != nil {
				t.Fatal(err)
			}
		},
		"a link at the file": func(t *testing.T, git, outside string) {
			if err := os.Mkdir(filepath.Join(git, "info"), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(filepath.Join(outside, "info", "exclude"), filepath.Join(git, "info", "exclude")); err != nil {
				t.Fatal(err)
			}
		},
		"a file at .git/info": func(t *testing.T, git, outside string) {
			if err := os.WriteFile(filepath.Join(git, "info"), []byte("x\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		},
		"a folder at the file": func(t *testing.T, git, outside string) {
			if err := os.MkdirAll(filepath.Join(git, "info", "exclude"), 0o755); err != nil {
				t.Fatal(err)
			}
		},
		"a commondir file": func(t *testing.T, git, outside string) {
			if err := os.WriteFile(filepath.Join(git, "commondir"), []byte(outside+"\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			root, outside := t.TempDir(), t.TempDir()
			git := filepath.Join(root, ".git")
			if err := os.MkdirAll(filepath.Join(outside, "info"), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(outside, "info", "exclude"), []byte("outside\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := os.Mkdir(git, 0o755); err != nil {
				t.Fatal(err)
			}
			leave(t, git, outside)
			var refused *render.GitFolderError
			if err := render.ExcludeWithNoGit(root, "/.qory"); !errors.As(err, &refused) {
				t.Errorf("got %v, want a refusal of the .git folder", err)
			}
			if got, err := os.ReadFile(filepath.Join(outside, "info", "exclude")); err != nil || string(got) != "outside\n" {
				t.Errorf("the file outside is %q, %v", got, err)
			}
			if entries, _ := os.ReadDir(filepath.Join(outside, "info")); len(entries) != 1 || strings.HasPrefix(entries[0].Name(), ".exclude.") {
				t.Errorf("the folder outside has %v", entries)
			}
		})
	}
}

// TestInExcludeReturnsTheLinesTheFileHas checks, with git and with [render.WithNoGit], that
// InExclude returns the given lines the exclude file has, sorted and each once, an escaped
// trailing space included, and an empty slice for a checkout with no .git.
func TestInExcludeReturnsTheLinesTheFileHas(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(t.TempDir(), "config"))
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	asked := []string{"/b", "/.qory", "/a\\ ", "/gone", "/b"}
	want := []string{"/.qory", "/a\\ ", "/b"}
	for _, noGit := range []bool{false, true} {
		root, err := filepath.EvalSymlinks(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		if out, err := exec.Command("git", "-C", root, "init", "-q").CombinedOutput(); err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		text := "# comment\n/b\n/.qory\n/a\\ \n/other\n"
		if err := os.WriteFile(filepath.Join(root, ".git", "info", "exclude"), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
		done := func() {}
		if noGit {
			done = render.WithNoGit(root)
		}
		got, err := render.InExclude(root, asked)
		done()
		if err != nil || !slices.Equal(got, want) {
			t.Errorf("no git %v: InExclude = %q, %v, want %q", noGit, got, err, want)
		}
	}
	got, err := render.InExclude(t.TempDir(), asked)
	if err != nil || got == nil || len(got) != 0 {
		t.Errorf("no .git: InExclude = %#v, %v, want an empty slice", got, err)
	}
}

// TestLinkLinesKeepsTheLinesOfQorysLinks checks that LinkLines keeps a line whose path has
// a link into the checkout's qory folder, an escaped name included, and leaves out a link
// elsewhere, a path with nothing there, the qory folder itself, a wildcard and a path
// outside the checkout.
func TestLinkLinesKeepsTheLinesOfQorysLinks(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, ".qory", "harness", "x"), 0o755); err != nil {
		t.Fatal(err)
	}
	for name, target := range map[string]string{
		"a":  filepath.Join(".qory", "harness", "x"),
		"s*": filepath.Join(".qory", "harness", "x"),
		"b":  "elsewhere",
	} {
		if err := os.Symlink(target, filepath.Join(root, name)); err != nil {
			t.Fatal(err)
		}
	}
	got, err := render.LinkLines(root, []string{"/a", "/s\\*", "/b", "/c", "/.qory", "/*", "/../a", "a"})
	if want := []string{"/a", "/s\\*"}; err != nil || !slices.Equal(got, want) {
		t.Errorf("LinkLines = %q, %v, want %q", got, err, want)
	}
}
