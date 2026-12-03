package preparation

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"unicode"
)

// TestTargetTreeHasTheCommitAfterTheCheckoutChanged is a checkout fetched at the target's
// version: its source is made, then the agent commits a change, edits a file, moves the
// ref, rewrites the configuration with a program and deletes the objects. The tree made
// from the source has the version's files, a .git at the version with no remote and no
// ref, and no program ran.
func TestTargetTreeHasTheCommitAfterTheCheckoutChanged(t *testing.T) {
	dir, b, _ := onBranchIn(t, "acme/shop")
	shop := b.Repositories[0]
	source := filepath.Join(t.TempDir(), "source")
	at := Target{Path: shop.Path, Version: strings.ToUpper(shop.Commit)}
	if err := TargetSource(t.Context(), dir, os.Environ(), b.system, at, testProxy, source); err != nil {
		t.Fatal(err)
	}

	write(t, filepath.Join(dir, "README.md"), "changed\n")
	run(t, dir, "-c", "user.name=a", "-c", "user.email=a@example.com", "commit", "--quiet", "-am", "agent")
	write(t, filepath.Join(dir, "README.md"), "edited\n")
	run(t, dir, "update-ref", "refs/qory/target-version", "HEAD")
	marker := filepath.Join(t.TempDir(), "marker")
	config := filepath.Join(dir, ".git", "config")
	data, err := os.ReadFile(config)
	if err != nil {
		t.Fatal(err)
	}
	extra := fmt.Sprintf("[core]\n\tfsmonitor = touch %[1]s #\n\thooksPath = %[2]s\n", marker, t.TempDir())
	if err := os.WriteFile(config, append(data, extra...), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(filepath.Join(dir, ".git", "objects")); err != nil {
		t.Fatal(err)
	}

	tree := filepath.Join(t.TempDir(), "tree")
	if err := TargetTree(t.Context(), os.Environ(), source, tree, shop.Commit); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(filepath.Join(tree, "README.md")); err != nil || string(got) != "acme/shop\n" {
		t.Errorf("the tree's README.md is %q, %v, want the version's", got, err)
	}
	if head := run(t, tree, "rev-parse", "HEAD"); head != shop.Commit {
		t.Errorf("the tree is at %s, want %s", head, shop.Commit)
	}
	if refs := run(t, tree, "for-each-ref"); refs != "" {
		t.Errorf("the tree has refs %q", refs)
	}
	if remotes := run(t, tree, "remote"); remotes != "" {
		t.Errorf("the tree has remotes %q", remotes)
	}
	if _, err := os.Stat(filepath.Join(tree, ".git", "objects", "info", "alternates")); err == nil {
		t.Error("the tree has alternates")
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Errorf("a setting of the checkout ran a program: %v", err)
	}
}

// TestTargetTreeChecksItsPath returns an error for a tree path that is not absolute and
// for one that exists, and a commit the source lacks leaves no checkout.
func TestTargetTreeChecksItsPath(t *testing.T) {
	dir, b, _ := onBranchIn(t, "acme/shop")
	shop := b.Repositories[0]
	source := filepath.Join(t.TempDir(), "source")
	if err := TargetSource(t.Context(), dir, os.Environ(), b.system, Target{Path: shop.Path, Version: shop.Commit}, testProxy, source); err != nil {
		t.Fatal(err)
	}
	if err := TargetTree(t.Context(), os.Environ(), source, "tree", shop.Commit); err == nil {
		t.Error("a relative tree path was taken")
	}
	if err := TargetTree(t.Context(), os.Environ(), source, t.TempDir(), shop.Commit); err == nil {
		t.Error("a tree path that exists was taken")
	}
	tree := filepath.Join(t.TempDir(), "tree")
	if err := TargetTree(t.Context(), os.Environ(), source, tree, strings.Repeat("1", len(shop.Commit))); err == nil {
		t.Error("a commit the source lacks was checked out")
	}
	if _, err := os.Stat(filepath.Join(tree, "README.md")); err == nil {
		t.Error("the tree has files of no commit")
	}
	err := TargetSource(t.Context(), dir, os.Environ(), b.system, Target{Path: shop.Path, Version: shop.Commit}, testProxy, source)
	if want := "the folder of the copy exists already in the run's folder"; err == nil || err.Error() != want {
		t.Errorf("a source that exists: %v, want %q", err, want)
	}
}

// TestTargetTreeChecksOutWithTheSettingsOfMacOS: on macOS the checkout sets core.ignorecase
// and core.precomposeunicode, as git init sets them there; elsewhere it sets neither.
func TestTargetTreeChecksOutWithTheSettingsOfMacOS(t *testing.T) {
	real, err := exec.LookPath("git")
	if err != nil {
		t.Skip("no git")
	}
	dir, b, _ := onBranchIn(t, "acme/shop")
	shop := b.Repositories[0]
	source := filepath.Join(t.TempDir(), "source")
	if err := TargetSource(t.Context(), dir, os.Environ(), b.system, Target{Path: shop.Path, Version: shop.Commit}, testProxy, source); err != nil {
		t.Fatal(err)
	}
	bin, log := t.TempDir(), filepath.Join(t.TempDir(), "log")
	write(t, filepath.Join(bin, "git"), "#!/bin/sh\necho \"$*\" >>'"+log+"'\nexec '"+real+"' \"$@\"\n")
	if err := os.Chmod(filepath.Join(bin, "git"), 0o755); err != nil {
		t.Fatal(err)
	}
	base := slices.DeleteFunc(os.Environ(), func(kv string) bool { return strings.HasPrefix(kv, "PATH=") })
	base = append(base, "PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	if err := TargetTree(t.Context(), base, source, filepath.Join(t.TempDir(), "tree"), shop.Commit); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	checkout := ""
	for line := range strings.Lines(string(data)) {
		if strings.Contains(line, " checkout --quiet --detach ") {
			checkout = line
		}
	}
	set := strings.Contains(checkout, "-c core.ignorecase=true -c core.precomposeunicode=true checkout ")
	if checkout == "" || set != (runtime.GOOS == "darwin") {
		t.Errorf("the checkout ran as %q, want the settings of macOS: %v", checkout, runtime.GOOS == "darwin")
	}
}

// TestReadTreeHasTheFetchedCommitAfterTheCloneChanged is a checkout with the read target
// acme/lib cloned under .qory/repositories, on a work branch: ReadSource takes the commit
// of the work branch's entry, then the agent commits a change in the clone and deletes its
// objects. The read's tree in the target's tree has the fetched files at that commit. A
// second ReadTree stops with an error that is printable and still matches the folder that
// exists, and a second ReadsFolder stops too. ReadSource of a read target with no clone
// stops with no commit, and of the clone of an empty repository returns no commit and
// makes no source.
func TestReadTreeHasTheFetchedCommitAfterTheCloneChanged(t *testing.T) {
	dir, b, _ := onBranchIn(t, "acme/shop,acme/lib")
	shop, lib := b.Repositories[0], b.Repositories[1]
	source, libSource := filepath.Join(t.TempDir(), "source"), filepath.Join(t.TempDir(), "lib")
	if err := TargetSource(t.Context(), dir, os.Environ(), b.system, Target{Path: shop.Path, Version: shop.Commit}, testProxy, source); err != nil {
		t.Fatal(err)
	}
	commit, err := ReadSource(t.Context(), dir, os.Environ(), b.system, "acme/lib", testProxy, libSource)
	if err != nil || commit != lib.Commit {
		t.Fatalf("ReadSource took %q, %v, want the work branch's %s", commit, err, lib.Commit)
	}
	clone := filepath.Join(dir, filepath.FromSlash(lib.Dir))
	write(t, filepath.Join(clone, "README.md"), "changed\n")
	run(t, clone, "-c", "user.name=a", "-c", "user.email=a@example.com", "commit", "--quiet", "-am", "agent")
	if err := os.RemoveAll(filepath.Join(clone, ".git", "objects")); err != nil {
		t.Fatal(err)
	}

	tree := filepath.Join(t.TempDir(), "tree")
	if err := TargetTree(t.Context(), os.Environ(), source, tree, shop.Commit); err != nil {
		t.Fatal(err)
	}
	if err := ReadsFolder(tree); err != nil {
		t.Fatal(err)
	}
	if err := ReadTree(t.Context(), os.Environ(), libSource, tree, "acme/lib", commit); err != nil {
		t.Fatal(err)
	}
	read := filepath.Join(tree, ".qory", "repositories", "acme", "lib")
	if got, err := os.ReadFile(filepath.Join(read, "README.md")); err != nil || string(got) != "acme/lib\n" {
		t.Errorf("the read's README.md is %q, %v, want the fetched one", got, err)
	}
	if head := run(t, read, "rev-parse", "HEAD"); head != commit {
		t.Errorf("the read is at %s, want %s", head, commit)
	}
	err = ReadTree(t.Context(), os.Environ(), libSource, tree, "acme/lib", commit)
	if err == nil || !errors.Is(err, fs.ErrExist) || !strings.HasPrefix(err.Error(), "making the folder of the copy failed: ") {
		t.Errorf("a second ReadTree of acme/lib: %v", err)
	}
	if err := ReadsFolder(tree); !errors.Is(err, errQoryRepositories) {
		t.Errorf("a second ReadsFolder: %v", err)
	}
	commit, err = ReadSource(t.Context(), dir, os.Environ(), b.system, "acme/none", testProxy, filepath.Join(t.TempDir(), "none"))
	if want := "Repository acme/none: the read of HEAD failed: the clone has no .git folder"; commit != "" || err == nil || !strings.HasSuffix(err.Error(), want) {
		t.Errorf("a read target with no clone: %q, %v, want no commit and %q", commit, err, want)
	}
	empty := filepath.Join(dir, ".qory", "repositories", "acme", "empty")
	if err := os.MkdirAll(empty, 0o755); err != nil {
		t.Fatal(err)
	}
	run(t, empty, "init", "--quiet", "-b", "main")
	emptySource := filepath.Join(t.TempDir(), "empty")
	commit, err = ReadSource(t.Context(), dir, os.Environ(), b.system, "acme/empty", testProxy, emptySource)
	if _, serr := os.Lstat(emptySource); commit != "" || err != nil || !errors.Is(serr, fs.ErrNotExist) {
		t.Errorf("the clone of an empty repository: %q, %v; its source: %v", commit, err, serr)
	}
}

// TestReadSourceSkipsOnlyAnEmptyClone: a clone whose HEAD names a branch with no commit is
// skipped only when its folder has nothing but .git. A clone with files and a branch with
// no commit, or with an empty branch file, stops, and so does a .git folder with no HEAD
// file, which git does not take for a repository.
func TestReadSourceSkipsOnlyAnEmptyClone(t *testing.T) {
	dir, b, _ := onBranchIn(t, "acme/shop")
	clone := func(path string) string {
		c := filepath.Join(dir, ".qory", "repositories", filepath.FromSlash(path))
		if err := os.MkdirAll(c, 0o755); err != nil {
			t.Fatal(err)
		}
		return c
	}
	files := clone("acme/files")
	run(t, files, "init", "--quiet", "-b", "main")
	write(t, filepath.Join(files, "README.md"), "acme/files\n")
	broken := clone("acme/broken")
	run(t, broken, "init", "--quiet", "-b", "main")
	write(t, filepath.Join(broken, "README.md"), "acme/broken\n")
	write(t, filepath.Join(broken, ".git", "refs", "heads", "main"), "")
	noHead := clone("acme/nohead")
	if err := os.Mkdir(filepath.Join(noHead, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]string{
		"acme/files":  "Repository acme/files: the read of HEAD failed: HEAD has no commit, and the clone has files",
		"acme/broken": "Repository acme/broken: the read of HEAD failed: HEAD has no commit, and the clone has files",
		"acme/nohead": "Repository acme/nohead: the read of HEAD failed: ",
	} {
		source := filepath.Join(t.TempDir(), "source")
		commit, err := ReadSource(t.Context(), dir, os.Environ(), b.system, path, testProxy, source)
		if commit != "" || err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("ReadSource of %s: %q, %v, want no commit and %q", path, commit, err, want)
		}
		if _, serr := os.Lstat(source); !errors.Is(serr, fs.ErrNotExist) {
			t.Errorf("ReadSource of %s made a source: %v", path, serr)
		}
	}
}

// TestReadsFolderPrintsAPathWithAControlCharacter: a tree whose path has an escape
// character and does not exist stops ReadsFolder with an error whose text has no control
// character and that still matches the missing folder.
func TestReadsFolderPrintsAPathWithAControlCharacter(t *testing.T) {
	err := ReadsFolder(filepath.Join(t.TempDir(), "tree\x1b[31m", "missing"))
	if err == nil || !errors.Is(err, fs.ErrNotExist) || strings.ContainsFunc(err.Error(), unicode.IsControl) ||
		!strings.HasPrefix(err.Error(), "making the folder of the read targets failed: ") {
		t.Errorf("ReadsFolder: %q", err)
	}
}

// TestReadsFolderFollowsNoLinkOfTheCommit is a commit whose .qory is a link to a folder
// outside its tree, a file, a folder with repositories, a folder whose repositories is
// such a link, or a folder with other files: ReadsFolder refuses the first four and makes
// nothing outside the tree, and makes .qory/repositories in the last.
func TestReadsFolderFollowsNoLinkOfTheCommit(t *testing.T) {
	needGit(t)
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	outside := t.TempDir()
	for _, c := range []struct {
		name  string
		files map[string]string
		link  string
		want  error
	}{
		{"a link", nil, ".qory", errQoryNotFolder},
		{"a file", map[string]string{".qory": "x\n"}, "", errQoryNotFolder},
		{"a folder with repositories", map[string]string{".qory/repositories/acme/lib/README.md": "x\n"}, "", errQoryRepositories},
		{"a folder whose repositories is a link", map[string]string{".qory/notes.md": "x\n"}, ".qory/repositories", errQoryRepositories},
		{"a folder with other files", map[string]string{".qory/notes.md": "x\n"}, "", nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			work := t.TempDir()
			run(t, work, "init", "--quiet", "-b", "main")
			write(t, filepath.Join(work, "README.md"), "acme/shop\n")
			for name, content := range c.files {
				write(t, filepath.Join(work, filepath.FromSlash(name)), content)
			}
			if c.link != "" {
				if err := os.Symlink(outside, filepath.Join(work, filepath.FromSlash(c.link))); err != nil {
					t.Fatal(err)
				}
			}
			run(t, work, "add", "-A")
			run(t, work, "-c", "user.name=a", "-c", "user.email=a@example.com", "commit", "--quiet", "-m", "first")
			commit := run(t, work, "rev-parse", "HEAD")
			source, tree := filepath.Join(t.TempDir(), "source"), filepath.Join(t.TempDir(), "tree")
			if err := TargetSource(t.Context(), work, os.Environ(), "git.example.com", Target{Path: "acme/shop", Version: commit}, testProxy, source); err != nil {
				t.Fatal(err)
			}
			if err := TargetTree(t.Context(), os.Environ(), source, tree, commit); err != nil {
				t.Fatal(err)
			}
			err := ReadsFolder(tree)
			if c.want == nil {
				if fi, serr := os.Lstat(filepath.Join(tree, ".qory", "repositories")); err != nil || serr != nil || !fi.IsDir() {
					t.Errorf("ReadsFolder: %v; the folder: %v", err, serr)
				}
			} else if !errors.Is(err, c.want) {
				t.Errorf("ReadsFolder: %v, want %v", err, c.want)
			}
			if entries, err := os.ReadDir(outside); err != nil || len(entries) != 0 {
				t.Errorf("the folder outside has %v, %v", entries, err)
			}
		})
	}
}
