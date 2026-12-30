package checkout_test

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/qoryai/qory/internal/checkout"
	"github.com/qoryai/qory/internal/hostgit"
)

// hermetic points git at an empty global configuration and away from the system one, so no
// test reads the machine's git identity or its excludes file.
func hermetic(t *testing.T) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("XDG_STATE_HOME", filepath.Join(home, ".local", "state"))
	t.Setenv("XDG_CACHE_HOME", filepath.Join(home, ".cache"))
	t.Setenv("XDG_DATA_HOME", filepath.Join(home, ".local", "share"))
	t.Setenv("GIT_CEILING_DIRECTORIES", filepath.Dir(home))
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(home, ".gitconfig"))
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
}

// initRepo makes dir a git checkout with a local identity and returns dir.
func initRepo(t *testing.T, dir string) string {
	t.Helper()
	for _, args := range [][]string{
		{"init", "-q"},
		{"config", "user.name", "Test User"},
		{"config", "user.email", "test@example.com"},
	} {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	return dir
}

// real resolves the symlinks in a path, because git reports the resolved toplevel and a
// temporary directory on macOS is reached through one.
func real(t *testing.T, path string) string {
	t.Helper()
	got, err := filepath.EvalSymlinks(path)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

// TestRootFindsTheGitWorkingTree looks up from a directory nested inside the checkout.
func TestRootFindsTheGitWorkingTree(t *testing.T) {
	hermetic(t)
	root := initRepo(t, t.TempDir())
	inside := filepath.Join(root, "internal", "checkout")
	if err := os.MkdirAll(inside, 0o755); err != nil {
		t.Fatal(err)
	}
	got, err := checkout.Root(inside)
	if err != nil {
		t.Fatal(err)
	}
	if want := real(t, root); got != want {
		t.Errorf("got %s, want %s", got, want)
	}
}

// TestRootOutsideGitReturnsTheDirectory records what Root does with no checkout above it: it
// answers with the absolute directory and no error.
func TestRootOutsideGitReturnsTheDirectory(t *testing.T) {
	hermetic(t)
	dir := t.TempDir()
	got, err := checkout.Root(dir)
	if err != nil {
		t.Fatalf("Root outside git: %v", err)
	}
	if got != dir {
		t.Errorf("got %s, want %s", got, dir)
	}
}

// TestRootMakesARelativeDirectoryAbsolute checks the one thing Root does before it asks git.
func TestRootMakesARelativeDirectoryAbsolute(t *testing.T) {
	hermetic(t)
	dir := t.TempDir()
	t.Chdir(dir)
	got, err := checkout.Root(".")
	if err != nil {
		t.Fatal(err)
	}
	if !filepath.IsAbs(got) {
		t.Errorf("got %s, want an absolute path", got)
	}
	if real(t, got) != real(t, dir) {
		t.Errorf("got %s, want %s", got, dir)
	}
}

// TestQoryDirIsUnderTheRoot names the directory qory keeps in a checkout.
func TestQoryDirIsUnderTheRoot(t *testing.T) {
	if got, want := checkout.QoryDir("/work/app"), filepath.Join("/work/app", ".qory"); got != want {
		t.Errorf("got %s, want %s", got, want)
	}
	if checkout.Dir != ".qory" {
		t.Errorf("Dir is %q, want .qory", checkout.Dir)
	}
}

// TestExcludeFileIsTheCloneLocalExcludeFile covers both answers: the path inside .git, and
// the empty string outside a checkout.
func TestExcludeFileIsTheCloneLocalExcludeFile(t *testing.T) {
	hermetic(t)
	root := initRepo(t, t.TempDir())
	got := must(checkout.ExcludeFile(root))
	if want := filepath.Join(root, ".git", "info", "exclude"); got != want {
		t.Errorf("got %s, want %s", got, want)
	}
	if got := must(checkout.ExcludeFile(t.TempDir())); got != "" {
		t.Errorf("got %s outside git, want the empty string", got)
	}
}

// TestWorktreesListsEveryWorkingTree is a repository with one linked worktree: both
// paths come back, the main checkout first, and a directory outside git gives nil.
func TestWorktreesListsEveryWorkingTree(t *testing.T) {
	hermetic(t)
	root := initRepo(t, t.TempDir())
	write(t, filepath.Join(root, "README.md"), "hello\n")
	git(t, root, "add", "README.md")
	git(t, root, "commit", "-q", "-m", "first")
	wt := filepath.Join(t.TempDir(), "feature")
	git(t, root, "worktree", "add", "-q", "-b", "feature", wt)
	got := must(checkout.Worktrees(wt))
	want := []string{real(t, root), real(t, wt)}
	if len(got) != 2 || got[0] != want[0] || got[1] != want[1] {
		t.Errorf("got %v, want %v", got, want)
	}
	if got := must(checkout.Worktrees(t.TempDir())); got != nil {
		t.Errorf("got %v outside git, want nil", got)
	}
}

// TestRepoKeyReturnsOwnerAndNameFromTheOriginRemote covers the URL forms a remote takes, and
// the fallback when the checkout has no remote.
func TestRepoKeyReturnsOwnerAndNameFromTheOriginRemote(t *testing.T) {
	cases := []struct {
		name string
		url  string
		want string
	}{
		{"an https URL", "https://git.example.com/acme/app.git", "acme/app"},
		{"an https URL without the git suffix", "https://git.example.com/acme/app", "acme/app"},
		{"an https URL with a trailing slash", "https://git.example.com/acme/app/", "acme/app"},
		{"an ssh URL", "git@git.example.com:acme/app.git", "acme/app"},
		{"a nested owner path keeps the last two parts", "https://git.example.com/acme/team/app.git", "team/app"},
		{"a local path", "/srv/git/acme/app.git", "acme/app"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			hermetic(t)
			root := initRepo(t, t.TempDir())
			cmd := exec.Command("git", "remote", "add", "origin", c.url)
			cmd.Dir = root
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("git remote add: %v\n%s", err, out)
			}
			if got := must(checkout.RepoKey(root)); got != c.want {
				t.Errorf("got %s, want %s", got, c.want)
			}
		})
	}
}

// TestOriginNamesTheForgeAndTheRepository covers the forms an origin remote takes: the
// host is the forge, a user and a port left out, and the path is the repository without
// the leading slash and a .git suffix; a remote that is a path of this machine, a file
// URL, a remote with no path, or no remote at all is no forge and no repository.
func TestOriginNamesTheForgeAndTheRepository(t *testing.T) {
	hermetic(t)
	for _, c := range []struct{ url, forge, repository string }{
		{"https://github.com/acme/shop.git", "github.com", "acme/shop"},
		{"https://git.example.com/acme/app", "git.example.com", "acme/app"},
		{"https://git.example.com/acme/app/", "git.example.com", "acme/app"},
		{"https://git.example.com:8443/group/sub/app.git", "git.example.com", "group/sub/app"},
		{"http://localhost:3000/acme/app.git", "localhost", "acme/app"},
		{"git@github.com:acme/shop.git", "github.com", "acme/shop"},
		{"Git.Example.COM:acme/app", "git.example.com", "acme/app"},
		{"ssh://git@git.example.com:2222/acme/app.git", "git.example.com", "acme/app"},
		{"ssh://git.example.com/acme/app", "git.example.com", "acme/app"},
		{"file:///srv/git/app.git", "", ""},
		{"/srv/git/acme/app.git", "", ""},
		{"../app", "", ""},
		{"https://git.example.com", "", ""},
		{"https://git.example.com/", "", ""},
		{"git@git.example.com:", "", ""},
		{"", "", ""},
	} {
		root := initRepo(t, t.TempDir())
		if c.url != "" {
			git(t, root, "remote", "add", "origin", c.url)
		}
		forge, repository, ok := origin(root)
		if forge != c.forge || repository != c.repository || ok != (c.forge != "") {
			t.Errorf("%q: got %q, %q, %v, want %q, %q", c.url, forge, repository, ok, c.forge, c.repository)
		}
	}
	if forge, repository, ok := origin(t.TempDir()); ok || forge != "" || repository != "" {
		t.Errorf("no checkout: got %q, %q, %v", forge, repository, ok)
	}
}

// TestRepoKeyFallsBackToTheDirectoryName covers a checkout with no origin remote and a
// directory that is no checkout at all.
func TestRepoKeyFallsBackToTheDirectoryName(t *testing.T) {
	hermetic(t)
	for _, name := range []string{"a checkout without a remote", "no checkout"} {
		t.Run(name, func(t *testing.T) {
			root := filepath.Join(t.TempDir(), "app")
			if err := os.Mkdir(root, 0o755); err != nil {
				t.Fatal(err)
			}
			if name == "a checkout without a remote" {
				initRepo(t, root)
			}
			if got := must(checkout.RepoKey(root)); got != "app" {
				t.Errorf("got %s, want app", got)
			}
		})
	}
}

// git runs one git command in dir and fails the test with its output.
func git(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

// write creates a file and the directories above it.
func write(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

// TestRestorableIsTrackedAndUnmodified is the rule --force replaces under: git checkout --
// must be able to bring the path back.
func TestRestorableIsTrackedAndUnmodified(t *testing.T) {
	hermetic(t)
	root := initRepo(t, t.TempDir())
	write(t, filepath.Join(root, "AGENTS.md"), "ours\n")
	write(t, filepath.Join(root, ".claude", "settings.json"), "{}\n")
	git(t, root, "add", "-A")
	git(t, root, "commit", "-q", "-m", "first")
	write(t, filepath.Join(root, "NOTES.md"), "untracked\n")
	if reason := must(checkout.Restorable(root, filepath.Join(root, "AGENTS.md"))); reason != "" {
		t.Errorf("a tracked, unmodified file: %q", reason)
	}
	if reason := must(checkout.Restorable(root, filepath.Join(root, ".claude"))); reason != "" {
		t.Errorf("a directory of tracked files: %q", reason)
	}
	if reason := must(checkout.Restorable(root, filepath.Join(root, "NOTES.md"))); reason != "is not tracked in git" {
		t.Errorf("an untracked file: %q", reason)
	}
	write(t, filepath.Join(root, "AGENTS.md"), "edited\n")
	if reason := must(checkout.Restorable(root, filepath.Join(root, "AGENTS.md"))); reason != "has uncommitted changes" {
		t.Errorf("a modified file: %q", reason)
	}
	write(t, filepath.Join(root, ".claude", "settings.local.json"), "{}\n")
	if reason := must(checkout.Restorable(root, filepath.Join(root, ".claude"))); reason != "contains files git does not track" {
		t.Errorf("a directory with an untracked file in it: %q", reason)
	}
	write(t, filepath.Join(root, ".gitignore"), ".claude/settings.local.json\n")
	git(t, root, "add", ".gitignore")
	git(t, root, "commit", "-q", "-m", "ignore")
	if reason := must(checkout.Restorable(root, filepath.Join(root, ".claude"))); reason != "contains files git does not track" {
		t.Errorf("a directory with an ignored file in it: %q", reason)
	}
	if reason := must(checkout.Restorable(root, filepath.Join(t.TempDir(), "elsewhere"))); reason != "is outside the checkout" {
		t.Errorf("a path outside the checkout: %q", reason)
	}
}

// TestRestorableSeesUntrackedFilesTheConfigurationHides is a repository whose config sets
// status.showUntrackedFiles to no: an untracked file under a tracked directory still
// makes the directory not restorable, because git checkout would not bring it back.
func TestRestorableSeesUntrackedFilesTheConfigurationHides(t *testing.T) {
	hermetic(t)
	root := initRepo(t, t.TempDir())
	git(t, root, "config", "status.showUntrackedFiles", "no")
	write(t, filepath.Join(root, ".claude", "settings.json"), "{}\n")
	git(t, root, "add", "-A")
	git(t, root, "commit", "-q", "-m", "first")
	write(t, filepath.Join(root, ".claude", "settings.local.json"), "{}\n")
	if reason := must(checkout.Restorable(root, filepath.Join(root, ".claude"))); reason != "contains files git does not track" {
		t.Errorf("a directory with an untracked file the configuration hides: %q", reason)
	}
}

// TestRepoKeyNeverTakesTheHostForAnOwner covers remotes with one path segment, a scheme
// with no owner, and a trailing slash: the directory name is the answer.
func TestRepoKeyNeverTakesTheHostForAnOwner(t *testing.T) {
	hermetic(t)
	for _, c := range []struct{ url, want string }{
		{"https://git.example.com/acme/app.git", "acme/app"},
		{"git@git.example.com:acme/app.git", "acme/app"},
		{"ssh://git@git.example.com:2222/acme/app", "acme/app"},
		{"https://git.example.com/group/sub/app.git", "sub/app"},
		{"https://git.example.com/app.git", ""},
		{"file:///srv/git/app.git", "git/app"},
		{"https://git.example.com/acme/", ""},
		{"/srv/app", "srv/app"},
	} {
		root := initRepo(t, t.TempDir())
		git(t, root, "remote", "add", "origin", c.url)
		want := c.want
		if want == "" {
			want = filepath.Base(root)
		}
		if got := must(checkout.RepoKey(root)); got != want {
			t.Errorf("%s: got %q, want %q", c.url, got, want)
		}
	}
}

// TestKeyNamesACheckoutOnceHoweverItIsReached is the name a checkout's home takes under
// a directory outside it: the checkout's base name with a digest of its real path, the
// same through a symlink to the checkout, and different for two checkouts of one name.
func TestKeyNamesACheckoutOnceHoweverItIsReached(t *testing.T) {
	parent := t.TempDir()
	app := filepath.Join(parent, "app")
	other := filepath.Join(parent, "elsewhere", "app")
	for _, dir := range []string{app, other} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	link := filepath.Join(parent, "link")
	if err := os.Symlink(app, link); err != nil {
		t.Fatal(err)
	}
	key := checkout.Key(app)
	if !strings.HasPrefix(key, "app-") || len(key) != len("app-")+8 {
		t.Errorf("key %q, want app-<8 hex digits>", key)
	}
	if got := checkout.Key(link); got != key {
		t.Errorf("through a symlink the key is %q, want %q", got, key)
	}
	if got := checkout.Key(other); got == key {
		t.Errorf("two checkouts named app share the key %q", got)
	}
}

// TestGitStartsOutsideTheCheckout: PlaceOf and Root start git in another folder. The test has a git
// that is the shim of a version manager, which runs what a file of its working folder names. The
// checkout has that file.
func TestGitStartsOutsideTheCheckout(t *testing.T) {
	hermetic(t)
	real, err := exec.LookPath("git")
	if err != nil {
		t.Skip("no git")
	}
	root, tools := t.TempDir(), t.TempDir()
	if err := checkout.Init(root); err != nil {
		t.Fatal(err)
	}
	ran := filepath.Join(tools, "ran")
	if err := os.WriteFile(filepath.Join(root, ".tool-versions"), []byte(": >'"+ran+"'\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tools, "git"), []byte("#!/bin/sh\n[ ! -f .tool-versions ] || . ./.tool-versions\nexec '"+real+"' \"$@\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", tools+string(filepath.ListSeparator)+os.Getenv("PATH"))
	t.Chdir(root)
	place, err := checkout.PlaceOf(".")
	if err != nil || filepath.Base(place.Root) != filepath.Base(root) || place.GitDir != filepath.Join(place.Root, ".git") {
		t.Errorf("got %+v, %v", place, err)
	}
	if got, err := checkout.Root("."); err != nil || got != place.Root {
		t.Errorf("Root got %q, %v, want %q", got, err, place.Root)
	}
	if _, err := os.Stat(ran); err == nil {
		t.Error("the file of the checkout ran")
	}
}

// must is v, for a call whose error is a git older than 2.38, which no test here
// expects: it panics on one.
func must[T any](v T, err error) T {
	if err != nil {
		panic(err)
	}
	return v
}

// origin is [checkout.Origin] without its error, which no test here expects.
func origin(root string) (string, string, bool) {
	forge, repository, ok, err := checkout.Origin(root)
	if err != nil {
		panic(err)
	}
	return forge, repository, ok
}

// TestEveryFunctionReturnsAGitTooOld puts first on the PATH a git that prints version
// 2.34.1, and has every function that runs git return the line for it in place of its
// fallback: no git ran, so the error says nothing of whether the folder is a checkout.
func TestEveryFunctionReturnsAGitTooOld(t *testing.T) {
	hermetic(t)
	root := real(t, initRepo(t, t.TempDir()))
	path := filepath.Join(root, "AGENTS.md")
	calls := map[string]func() error{
		"Root":        func() error { _, err := checkout.Root(root); return err },
		"RepoKey":     func() error { _, err := checkout.RepoKey(root); return err },
		"Origin":      func() error { _, _, _, err := checkout.Origin(root); return err },
		"ExcludeFile": func() error { _, err := checkout.ExcludeFile(root); return err },
		"Worktrees":   func() error { _, err := checkout.Worktrees(root); return err },
		"Restorable":  func() error { _, err := checkout.Restorable(root, path); return err },
		"Changes":     func() error { _, err := checkout.Changes(root, path); return err },
		"Init":        func() error { return checkout.Init(root) },
	}
	for name, call := range calls {
		t.Run(name, func(t *testing.T) {
			// A fake git at a new path each time: hostgit keeps the version of each git it
			// found.
			bin := t.TempDir()
			script := "#!/bin/sh\nif [ \"$1\" = version ]; then echo 'git version 2.34.1'; exit 0; fi\nexit 1\n"
			if err := os.WriteFile(filepath.Join(bin, "git"), []byte(script), 0o755); err != nil {
				t.Fatal(err)
			}
			t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
			var old *hostgit.GitVersionError
			if err := call(); !errors.As(err, &old) {
				t.Errorf("got %v, want the line for git 2.34.1", err)
			}
		})
	}
}

// TestAPathWithALineEndIsReadWhole looks up a checkout, its exclude file and its working
// trees, each at a folder whose name ends in a line end: git prints such a path
// unchanged, with one line end after it, and the lookups return the whole path.
func TestAPathWithALineEndIsReadWhole(t *testing.T) {
	hermetic(t)
	root := filepath.Join(real(t, t.TempDir()), "app\n")
	if err := os.Mkdir(root, 0o755); err != nil {
		t.Fatal(err)
	}
	initRepo(t, root)
	write(t, filepath.Join(root, "README.md"), "hello\n")
	git(t, root, "add", "README.md")
	git(t, root, "commit", "-q", "-m", "first")
	wt := filepath.Join(real(t, t.TempDir()), "feature\n")
	git(t, root, "worktree", "add", "-q", "-b", "feature", wt)
	if got := must(checkout.Root(root)); got != root {
		t.Errorf("root %q, want %q", got, root)
	}
	if got, want := must(checkout.ExcludeFile(root)), filepath.Join(root, ".git", "info", "exclude"); got != want {
		t.Errorf("exclude file %q, want %q", got, want)
	}
	if got := must(checkout.Worktrees(root)); len(got) != 2 || got[0] != root || got[1] != wt {
		t.Errorf("working trees %q, want %q", got, []string{root, wt})
	}
}

// TestUncommittedNamesTheFiles has a changed, a renamed and a new file, and drafts of qory.
func TestUncommittedNamesTheFiles(t *testing.T) {
	hermetic(t)
	root := initRepo(t, t.TempDir())
	write := func(name, text string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Join(root, filepath.Dir(name)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	git := func(args ...string) {
		t.Helper()
		c := exec.Command("git", args...)
		c.Dir = root
		if out, err := c.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	want := func(files ...string) {
		t.Helper()
		if got, submodules, err := must(checkout.PlaceOf(root)).Uncommitted(); err != nil || !slices.Equal(got, files) || len(submodules) != 0 {
			t.Errorf("got %q, %v, want %q", got, err, files)
		}
	}
	write("a.txt", "first\n")
	write("old name.txt", "a text that stays the same\n")
	git("add", ".")
	git("commit", "--quiet", "-m", "first")
	write(".qory/artifacts/a.md", "draft")
	want()
	git("mv", "old name.txt", "new name.txt")
	write("a.txt", "second\n")
	write("dir/b.txt", "new\n")
	want("a.txt", "new name.txt", "dir/")
}

// TestUncommittedKeepsThePersonsFilter has a filter in the person's configuration, which the
// checkout defines too: git runs the person's, so an unchanged file is no change.
func TestUncommittedKeepsThePersonsFilter(t *testing.T) {
	hermetic(t)
	root := initRepo(t, t.TempDir())
	git := func(args ...string) {
		t.Helper()
		c := exec.Command("git", args...)
		c.Dir = root
		if out, err := c.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	git("config", "--global", "filter.upper.clean", "tr a-z A-Z")
	git("config", "--global", "filter.upper.required", "true")
	for name, text := range map[string]string{".gitattributes": "*.txt filter=upper\n", "a.txt": "text\n"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	git("add", ".")
	git("commit", "--quiet", "-m", "first")
	git("config", "filter.upper.clean", "false")
	later := time.Now().Add(time.Hour)
	if err := os.Chtimes(filepath.Join(root, "a.txt"), later, later); err != nil {
		t.Fatal(err)
	}
	if got, _, err := must(checkout.PlaceOf(root)).Uncommitted(); err != nil || len(got) != 0 {
		t.Errorf("got %q, %v, want no change", got, err)
	}
}
