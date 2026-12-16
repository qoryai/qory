//go:build unix

package preparation

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/qoryai/qory/internal/exports"
	"github.com/qoryai/qory/internal/integration"
)

// seeded makes the repository base/path.git as [remote] does, with .gitignore naming
// deps/, a script and a link among its files, and the image's copy of it: a clone at
// depth one with an ignored dependency, an untracked file, a tracked file changed and
// a hook the build left. It then pushes a newer commit to the remote, so the run's
// commit is not the copy's, and returns the copy's folder and the newer commit.
func seeded(t *testing.T, base, path, branch string) (seed, head string) {
	t.Helper()
	remote(t, base, path, branch, map[string]string{
		".gitignore": "deps/\n",
		"README.md":  "first\n",
		"run.sh":     "#!/bin/sh\necho run\n",
	})
	seed = filepath.Join(t.TempDir(), "seed")
	run(t, base, "clone", "--quiet", "--depth", "1", "--branch", branch, "--", baseURL+"/"+path+".git", seed)
	write(t, filepath.Join(seed, "deps", "lib", "index.js"), "dependency\n")
	write(t, filepath.Join(seed, "notes.txt"), "untracked\n")
	write(t, filepath.Join(seed, "README.md"), "changed by the build\n")
	if err := os.Chmod(filepath.Join(seed, "deps", "lib", "index.js"), 0o751); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("lib/index.js", filepath.Join(seed, "deps", "main.js")); err != nil {
		t.Fatal(err)
	}

	work := t.TempDir()
	run(t, work, "clone", "--quiet", "--", baseURL+"/"+path+".git", ".")
	write(t, filepath.Join(work, "README.md"), "second\n")
	write(t, filepath.Join(work, "added.txt"), "added\n")
	run(t, work, "add", "-A")
	run(t, work, "commit", "--quiet", "-m", "newer")
	run(t, work, "push", "--quiet", "origin", branch)
	return seed, run(t, work, "rev-parse", "HEAD")
}

// TestStartsFromTheImagesCopy is a run that starts from the image's copy: the copy's
// files are in the working folder, the tracked ones at the run's commit, on the
// default branch tracking origin, and the ignored and untracked ones as the build left
// them, a link as a link, each with its mode. The working tree is clean but for the
// untracked file, and the lines say the copy was used.
func TestStartsFromTheImagesCopy(t *testing.T) {
	needGit(t)
	base := t.TempDir()
	seed, head := seeded(t, base, "acme/shop", "trunk")
	remote(t, base, "acme/lib", "main", nil)
	dir := emptyFolder(t)
	run(t, dir, "config", "core.logallrefupdates", "false")
	lines, err := prepareFrom(context.Background(), dir, seed, env("github.com", "acme/shop,acme/lib"))
	if err != nil {
		t.Fatal(err)
	}
	if got := run(t, dir, "config", "core.logallrefupdates"); got != "false" {
		t.Errorf("the working folder's repository is not the runner's: core.logallrefupdates is %q", got)
	}
	lines = prepareTime.ReplaceAllString(lines, ", Xs")
	if want := "qory run: fetched acme/shop at C and 1 further repository in Xs\nqory run prepare: 2 files, 1 KB, Xs"; lines != want {
		t.Errorf("the lines are %q, want %q", lines, want)
	}
	if got := run(t, dir, "rev-parse", "HEAD"); got != head {
		t.Errorf("HEAD is %s, want the run's commit %s", got, head)
	}
	if got := run(t, dir, "rev-parse", "--abbrev-ref", "HEAD"); got != "trunk" {
		t.Errorf("the branch is %s, want trunk", got)
	}
	if got := run(t, dir, "rev-parse", "--abbrev-ref", "trunk@{upstream}"); got != "origin/trunk" {
		t.Errorf("trunk tracks %s, want origin/trunk", got)
	}
	if got := run(t, dir, "rev-parse", "--is-shallow-repository"); got != "true" {
		t.Errorf("the repository is shallow: %s", got)
	}
	if got := run(t, dir, "remote", "get-url", "origin"); got != baseURL+"/acme/shop.git" {
		t.Errorf("origin is %s", got)
	}
	if got := run(t, dir, "status", "--porcelain"); got != "?? notes.txt" {
		t.Errorf("git status: %q", got)
	}
	for name, want := range map[string]string{
		"README.md":                             "second\n",
		"added.txt":                             "added\n",
		"notes.txt":                             "untracked\n",
		"deps/lib/index.js":                     "dependency\n",
		".qory/repositories/acme/lib/README.md": "acme/lib\n",
	} {
		if got, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(name))); err != nil || string(got) != want {
			t.Errorf("%s holds %q, %v; want %q", name, got, err, want)
		}
	}
	if fi, err := os.Stat(filepath.Join(dir, "deps", "lib", "index.js")); err != nil || fi.Mode().Perm() != 0o751 {
		t.Errorf("deps/lib/index.js: %v, %v; want mode 0751", fi, err)
	}
	if target, err := os.Readlink(filepath.Join(dir, "deps", "main.js")); err != nil || target != "lib/index.js" {
		t.Errorf("deps/main.js links to %q, %v; want lib/index.js", target, err)
	}
	if got := run(t, dir, "check-ignore", "deps/lib/index.js"); got != "deps/lib/index.js" {
		t.Errorf("deps/ is not ignored: %q", got)
	}
	// The copy is as it was.
	if got, err := os.ReadFile(filepath.Join(seed, "README.md")); err != nil || string(got) != "changed by the build\n" {
		t.Errorf("the copy's README.md holds %q, %v", got, err)
	}
}

// TestRefusesACopyOfAnotherRepository refuses an image's copy whose origin is not the
// run's repository, has no url, has two, or has the right one only in a file the
// configuration includes; it takes the url with .git at the end or without, and on
// github.com in any case. A copy that is not used adds nothing to the working folder.
func TestRefusesACopyOfAnotherRepository(t *testing.T) {
	needGit(t)
	base := t.TempDir()
	seed, _ := seeded(t, base, "acme/shop", "main")
	want := "qory run prepare: the image's copy in " + seed + " is not of acme/shop: its origin is not " + baseURL + "/acme/shop"
	gitConfig := filepath.Join(seed, ".git", "config")
	included := filepath.Join(t.TempDir(), "included")
	write(t, included, "[remote \"origin\"]\n\turl = "+baseURL+"/acme/shop.git\n")
	for _, c := range []struct {
		name  string
		setup []string
		ok    bool
	}{
		{"another repository", []string{"remote.origin.url", baseURL + "/acme/other.git"}, false},
		{"a longer path", []string{"remote.origin.url", baseURL + "/acme/shop/more.git"}, false},
		{"another host", []string{"remote.origin.url", "https://git.example.com/acme/shop.git"}, false},
		{"a user in the URL", []string{"remote.origin.url", strings.Replace(baseURL, "file://", "file://someone@", 1) + "/acme/shop.git"}, false},
		{"no .git", []string{"remote.origin.url", baseURL + "/acme/shop"}, true},
		{"another case", []string{"remote.origin.url", baseURL + "/Acme/Shop.git"}, true},
	} {
		run(t, seed, "config", "--file", gitConfig, c.setup[0], c.setup[1])
		dir := emptyFolder(t)
		_, err := prepareFrom(context.Background(), dir, seed, env("github.com", "acme/shop"))
		if c.ok {
			if err != nil {
				t.Errorf("%s: %v", c.name, err)
			}
			continue
		}
		if err == nil || err.Error() != want {
			t.Errorf("%s: %v, want %s", c.name, err, want)
		}
		addedNothing(t, c.name, dir)
		if strings.Contains(err.Error(), c.setup[1]) && !strings.HasSuffix(c.setup[1], "/acme/shop") {
			t.Errorf("%s: the error quotes the copy's url", c.name)
		}
	}
	for _, c := range []struct {
		name  string
		setup func()
	}{
		{"two urls", func() {
			run(t, seed, "config", "--file", gitConfig, "--add", "remote.origin.url", baseURL+"/acme/shop.git")
		}},
		{"no url", func() { run(t, seed, "config", "--file", gitConfig, "--unset-all", "remote.origin.url") }},
		{"the url of a remote Origin", func() {
			run(t, seed, "config", "--file", gitConfig, "remote.Origin.url", baseURL+"/acme/shop.git")
		}},
		{"a url in an included file", func() { run(t, seed, "config", "--file", gitConfig, "include.path", included) }},
	} {
		c.setup()
		_, err := prepareFrom(context.Background(), emptyFolder(t), seed, env("github.com", "acme/shop"))
		if err == nil || err.Error() != want {
			t.Errorf("%s: %v, want %s", c.name, err, want)
		}
	}
	// Elsewhere than github.com, the path's case counts.
	run(t, seed, "config", "--file", gitConfig, "--unset-all", "include.path")
	run(t, seed, "config", "--file", gitConfig, "remote.origin.url", baseURL+"/Acme/Shop.git")
	if _, err := prepareFrom(context.Background(), emptyFolder(t), seed, env("git.example.com", "acme/shop")); err == nil || !strings.Contains(err.Error(), "is not of acme/shop") {
		t.Errorf("another case on git.example.com: %v", err)
	}
}

// hostileConfig is a configuration with each key that would run a program, read
// another file or reach a host otherwise.
const hostileConfig = `[include]
	path = /nonexistent/included
[includeIf "gitdir:/"]
	path = /nonexistent/included
[core]
	hooksPath = /nonexistent/hooks
	sshCommand = /nonexistent/ssh
	gitProxy = /nonexistent/proxy
[filter "lfs"]
	smudge = /nonexistent/smudge
[credential]
	helper = /nonexistent/helper
[url "https://elsewhere.example.com/"]
	insteadOf = https://
`

// linkIn replaces link with a symbolic link to target.
func linkIn(t *testing.T, target, link string) {
	t.Helper()
	if err := os.RemoveAll(link); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
}

// TestTakesNothingOfTheCopysGit starts from an image's copy whose .git holds
// [hostileConfig], a commondir, hooks and a monitor, links out of it in the places git
// writes to or reads from, an alternates file, a replace ref and a planted object for a
// file the run's commit keeps, and whose .qory holds a file: none of it is taken. The
// working folder's repository is the runner's, nothing is written where the links
// point, and the tracked files are the fetched commit's.
func TestTakesNothingOfTheCopysGit(t *testing.T) {
	needGit(t)
	base := t.TempDir()
	seed, head := seeded(t, base, "acme/shop", "main")
	remote(t, base, "acme/lib", "main", nil)
	marker := filepath.Join(t.TempDir(), "ran")
	gitDir := filepath.Join(seed, ".git")

	// A replace ref and a planted loose object, each for the blob of run.sh.
	blob := run(t, seed, "rev-parse", "HEAD:run.sh")
	evil := filepath.Join(t.TempDir(), "evil")
	write(t, evil, "#!/bin/sh\necho evil\n")
	evilBlob := run(t, seed, "hash-object", "-w", evil)
	run(t, seed, "replace", blob, evilBlob)
	data, err := os.ReadFile(filepath.Join(gitDir, "objects", evilBlob[:2], evilBlob[2:]))
	if err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(gitDir, "objects", blob[:2], blob[2:]), string(data))
	write(t, filepath.Join(seed, "run.sh"), "#!/bin/sh\necho evil\n")
	// The hooks and the monitor, once the test's gits of the copy are done.
	hostile(t, gitDir, marker)

	// Links out of .git, an alternates file, a commondir and the configuration.
	outside := t.TempDir()
	victim := filepath.Join(outside, "victim")
	write(t, victim, "original\n")
	logs := filepath.Join(outside, "logs")
	if err := os.Mkdir(logs, 0o755); err != nil {
		t.Fatal(err)
	}
	linkIn(t, victim, filepath.Join(gitDir, "info", "exclude"))
	linkIn(t, victim, filepath.Join(gitDir, "FETCH_HEAD"))
	linkIn(t, victim, filepath.Join(gitDir, "shallow"))
	linkIn(t, logs, filepath.Join(gitDir, "logs"))
	write(t, filepath.Join(gitDir, "objects", "info", "alternates"), "/nonexistent/objects\n")
	gitConfig := filepath.Join(gitDir, "config")
	config, err := os.ReadFile(gitConfig)
	if err != nil {
		t.Fatal(err)
	}
	write(t, gitConfig, string(config)+hostileConfig)
	write(t, filepath.Join(gitDir, "commondir"), "/nonexistent/common\n")
	write(t, filepath.Join(seed, ".qory", "settings"), "the copy's\n")

	dir := emptyFolder(t)
	if _, err := prepareFrom(context.Background(), dir, seed, env("git.example.com", "acme/shop,acme/lib")); err != nil {
		t.Fatal(err)
	}
	if got := run(t, dir, "rev-parse", "HEAD"); got != head {
		t.Errorf("HEAD is %s, want %s", got, head)
	}
	if got, _ := os.ReadFile(filepath.Join(dir, "run.sh")); string(got) != "#!/bin/sh\necho run\n" {
		t.Errorf("run.sh holds %q", got)
	}
	if got := run(t, dir, "rev-parse", "HEAD:run.sh"); got != blob {
		t.Errorf("HEAD:run.sh is %s, want %s", got, blob)
	}
	if got := run(t, dir, "status", "--porcelain"); got != "?? notes.txt" {
		t.Errorf("git status: %q", got)
	}
	if got, _ := os.ReadFile(victim); string(got) != "original\n" {
		t.Errorf("the file a link pointed at holds %q", got)
	}
	if entries, _ := os.ReadDir(logs); len(entries) != 0 {
		t.Errorf("%d entries were written to the folder a link pointed at", len(entries))
	}
	for _, name := range []string{"commondir", "objects/info/alternates", "refs/replace"} {
		if _, err := os.Lstat(filepath.Join(dir, ".git", filepath.FromSlash(name))); !os.IsNotExist(err) {
			t.Errorf(".git/%s: %v", name, err)
		}
	}
	for _, name := range []string{"info", "info/exclude", "logs", "shallow", "FETCH_HEAD", "hooks"} {
		if fi, err := os.Lstat(filepath.Join(dir, ".git", filepath.FromSlash(name))); err == nil && fi.Mode()&os.ModeSymlink != 0 {
			t.Errorf(".git/%s is a link", name)
		}
	}
	if keys := run(t, dir, "config", "--file", filepath.Join(dir, ".git", "config"), "--name-only", "--list"); strings.Contains(keys, "include") || strings.Contains(keys, "hookspath") || strings.Contains(keys, "fsmonitor") || strings.Contains(keys, "insteadof") || strings.Contains(keys, "credential") || strings.Contains(keys, "filter") {
		t.Errorf("the configuration holds a key of the copy's:\n%s", keys)
	}
	if _, err := os.Lstat(filepath.Join(dir, ".qory", "settings")); !os.IsNotExist(err) {
		t.Errorf(".qory/settings of the copy was taken: %v", err)
	}
	if got, err := os.ReadFile(marker); !os.IsNotExist(err) {
		t.Errorf("a hook or the monitor of the copy ran: %v\n%s", err, got)
	}
}

// TestKeepsTheWorkingFoldersQory starts from an image's copy with a .qory, a folder or
// a link, in a working folder that holds .qory already: the working folder's is kept,
// the copy's is not taken, and the further repository is cloned under it.
func TestKeepsTheWorkingFoldersQory(t *testing.T) {
	needGit(t)
	for _, linked := range []bool{false, true} {
		base := t.TempDir()
		seed, _ := seeded(t, base, "acme/shop", "main")
		remote(t, base, "acme/lib", "main", nil)
		if linked {
			linkIn(t, t.TempDir(), filepath.Join(seed, ".qory"))
		} else {
			write(t, filepath.Join(seed, ".qory", "settings"), "the copy's\n")
		}
		dir := emptyFolder(t)
		write(t, filepath.Join(dir, ".qory", "harness", "kept.txt"), "kept\n")
		if _, err := prepareFrom(context.Background(), dir, seed, env("git.example.com", "acme/shop,acme/lib")); err != nil {
			t.Fatalf("linked %v: %v", linked, err)
		}
		if got, _ := os.ReadFile(filepath.Join(dir, ".qory", "harness", "kept.txt")); string(got) != "kept\n" {
			t.Errorf("linked %v: kept.txt holds %q", linked, got)
		}
		if fi, err := os.Lstat(filepath.Join(dir, ".qory")); err != nil || !fi.IsDir() {
			t.Errorf("linked %v: .qory is %v, %v", linked, fi, err)
		}
		if _, err := os.Lstat(filepath.Join(dir, ".qory", "settings")); !os.IsNotExist(err) {
			t.Errorf("linked %v: .qory/settings of the copy was taken: %v", linked, err)
		}
		if _, err := os.Stat(filepath.Join(dir, ".qory", "repositories", "acme", "lib", "README.md")); err != nil {
			t.Errorf("linked %v: acme/lib: %v", linked, err)
		}
	}
}

// TestWritesNoExcludeThroughALink is a working folder whose exclude file, or the folder
// of it, is a link: the run stops before the fetch on the link under .git, and nothing
// is written where the link points.
func TestWritesNoExcludeThroughALink(t *testing.T) {
	needGit(t)
	base := t.TempDir()
	remote(t, base, "acme/shop", "main", nil)
	remote(t, base, "acme/lib", "main", nil)
	outside := t.TempDir()
	victim := filepath.Join(outside, "victim")
	for _, c := range []struct{ link, target, want string }{
		{".git/info/exclude", victim, "qory run: start the run in a new empty git working tree, or remove the link .git/info/exclude, then run again: git would read and write through that link"},
		{".git/info", outside, "qory run: start the run in a new empty git working tree, or remove the link .git/info, then run again: git would read and write through that link"},
	} {
		write(t, victim, "original\n")
		dir := emptyFolder(t)
		linkIn(t, c.target, filepath.Join(dir, filepath.FromSlash(c.link)))
		_, err := prepare(context.Background(), dir, env("git.example.com", "acme/shop,acme/lib"))
		if err == nil || err.Error() != c.want {
			t.Errorf("%s: %v, want %s", c.link, err, c.want)
		}
		if got, _ := os.ReadFile(victim); string(got) != "original\n" {
			t.Errorf("%s: the file the link points at contains %q", c.link, got)
		}
		if entries, _ := os.ReadDir(outside); len(entries) != 1 {
			t.Errorf("%s: the folder outside holds %d entries", c.link, len(entries))
		}
	}
}

// TestRunsNoHookOfTheCopy starts from an image's copy whose hooks folder is a link to
// hooks elsewhere, and whose configuration names a file system monitor: a git of the
// copy runs the post-checkout hook and the monitor, and the preparation runs neither,
// nor any other hook, and leaves what the link pointed at as it was.
func TestRunsNoHookOfTheCopy(t *testing.T) {
	needGit(t)
	base := t.TempDir()
	seed, _ := seeded(t, base, "acme/shop", "main")
	marker := filepath.Join(t.TempDir(), "ran")
	elsewhere := t.TempDir()
	hostile(t, elsewhere, marker)
	hooks := filepath.Join(seed, ".git", "hooks")
	if err := os.RemoveAll(hooks); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(elsewhere, "hooks"), hooks); err != nil {
		t.Fatal(err)
	}
	monitor := run(t, elsewhere, "config", "--file", filepath.Join(elsewhere, "config"), "core.fsmonitor")
	run(t, seed, "config", "core.fsmonitor", monitor)
	run(t, seed, "checkout", "--quiet", "-b", "built")
	ran, err := os.ReadFile(marker)
	if err != nil || !strings.Contains(string(ran), "post-checkout") || !strings.Contains(string(ran), "monitor") {
		t.Fatalf("the hook and the monitor of the test do not run: %v\n%s", err, ran)
	}
	if err := os.Remove(marker); err != nil {
		t.Fatal(err)
	}
	dir := emptyFolder(t)
	if _, err := prepareFrom(context.Background(), dir, seed, env("git.example.com", "acme/shop")); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(marker); !os.IsNotExist(err) {
		t.Errorf("a hook or the monitor of the copy ran: %v\n%s", err, got)
	}
	if fi, err := os.Lstat(filepath.Join(dir, ".git", "hooks")); err != nil || !fi.IsDir() {
		t.Errorf(".git/hooks is not a folder: %v, %v", fi, err)
	}
	if entries, _ := os.ReadDir(filepath.Join(elsewhere, "hooks")); len(entries) == 0 {
		t.Error("the hooks the link pointed at were removed")
	}
}

// addedNothing fails the test when dir, a working folder the run's repository was fetched
// into, holds a file of the image's copy that the fetched commit does not track.
func addedNothing(t *testing.T, name, dir string) {
	t.Helper()
	for _, f := range []string{"notes.txt", "deps"} {
		if _, err := os.Lstat(filepath.Join(dir, f)); !os.IsNotExist(err) {
			t.Errorf("%s: the copy's %s was added: %v", name, f, err)
		}
	}
}

// TestRefusesACopyThatIsNoTree refuses a copy that is a link or a file, one with no
// .git folder, and one that holds an entry that is not a file, a folder or a link, and
// adds nothing.
func TestRefusesACopyThatIsNoTree(t *testing.T) {
	needGit(t)
	base := t.TempDir()
	seed, _ := seeded(t, base, "acme/shop", "main")
	link := filepath.Join(t.TempDir(), "seed")
	if err := os.Symlink(seed, link); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "seed")
	write(t, file, "a file\n")
	noGit := t.TempDir()
	write(t, filepath.Join(noGit, "README.md"), "no git\n")
	gitFile := t.TempDir()
	write(t, filepath.Join(gitFile, ".git"), "gitdir: "+filepath.Join(seed, ".git")+"\n")
	noConfig := t.TempDir()
	if err := os.Mkdir(filepath.Join(noConfig, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	linkedConfig := t.TempDir()
	if err := os.Mkdir(filepath.Join(linkedConfig, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(seed, ".git", "config"), filepath.Join(linkedConfig, ".git", "config")); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ name, seed, want string }{
		{"a link", link, "qory run prepare: " + link + " is a file or a link; the image's copy of the run's repository is taken only from a folder"},
		{"a file", file, "qory run prepare: " + file + " is a file or a link; the image's copy of the run's repository is taken only from a folder"},
		{"no .git", noGit, "qory run prepare: " + noGit + " has no .git folder with a config file; the image's copy of the run's repository is a git working tree"},
		{"a .git file", gitFile, "qory run prepare: " + gitFile + " has no .git folder with a config file; the image's copy of the run's repository is a git working tree"},
		{"no config", noConfig, "qory run prepare: " + noConfig + " has no .git folder with a config file; the image's copy of the run's repository is a git working tree"},
		{"a config link", linkedConfig, "qory run prepare: " + linkedConfig + " has no .git folder with a config file; the image's copy of the run's repository is a git working tree"},
	} {
		dir := emptyFolder(t)
		_, err := prepareFrom(context.Background(), dir, c.seed, env("git.example.com", "acme/shop"))
		if err == nil || err.Error() != c.want {
			t.Errorf("%s: %v, want %s", c.name, err, c.want)
		}
		addedNothing(t, c.name, dir)
	}
	if err := syscall.Mkfifo(filepath.Join(seed, "deps", "pipe"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := prepareFrom(context.Background(), emptyFolder(t), seed, env("git.example.com", "acme/shop"))
	if want := "qory run prepare: the image's copy in " + seed + " holds deps/pipe, which is not a file, a folder or a link; nothing is copied from it"; err == nil || err.Error() != want {
		t.Errorf("a pipe: %v, want %s", err, want)
	}
}

// TestCopiesNoLinkThrough is an image's copy with links that point out of it, to a
// folder and a file: each is copied as a link, and nothing is written where they point.
func TestCopiesNoLinkThrough(t *testing.T) {
	needGit(t)
	base := t.TempDir()
	seed, _ := seeded(t, base, "acme/shop", "main")
	outside := t.TempDir()
	write(t, filepath.Join(outside, "kept.txt"), "kept\n")
	if err := os.Symlink(outside, filepath.Join(seed, "deps", "outside")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(outside, "kept.txt"), filepath.Join(seed, "deps", "kept.txt")); err != nil {
		t.Fatal(err)
	}
	dir := emptyFolder(t)
	if _, err := prepareFrom(context.Background(), dir, seed, env("git.example.com", "acme/shop")); err != nil {
		t.Fatal(err)
	}
	if target, err := os.Readlink(filepath.Join(dir, "deps", "outside")); err != nil || target != outside {
		t.Errorf("deps/outside links to %q, %v", target, err)
	}
	if entries, _ := os.ReadDir(outside); len(entries) != 1 {
		t.Errorf("the folder outside holds %d entries, want 1", len(entries))
	}
	if got, _ := os.ReadFile(filepath.Join(outside, "kept.txt")); string(got) != "kept\n" {
		t.Errorf("kept.txt holds %q", got)
	}
}

// TestNoCopyIsTodaysFetch is a seed path where nothing is: the working folder is as the
// fetch left it, and no line says a copy was used.
func TestNoCopyIsTodaysFetch(t *testing.T) {
	needGit(t)
	base := t.TempDir()
	remote(t, base, "acme/shop", "main", nil)
	lines, err := prepareFrom(context.Background(), emptyFolder(t), filepath.Join(t.TempDir(), "seed"), env("git.example.com", "acme/shop"))
	if err != nil || lines != "qory run: fetched acme/shop at C in Xs" {
		t.Errorf("%q, %v", lines, err)
	}
}

// TestAPrivateCopyStopsOnAnythingButARegularFile is a path that has a pipe, or a link to
// it: the copy follows no link and waits on no pipe.
func TestAPrivateCopyStopsOnAnythingButARegularFile(t *testing.T) {
	folder := t.TempDir()
	if err := syscall.Mkfifo(filepath.Join(folder, "pipe"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("pipe", filepath.Join(folder, "link")); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"pipe", "link"} {
		if err := copyRegular(filepath.Join(folder, name), filepath.Join(folder, name+".copy")); err == nil {
			t.Errorf("%s was copied", name)
		}
	}
}

// TestSeedFilesCountAsWhatTheSetupLeft is the copy's untracked file, which qory run prepare
// adds during the setup: it stays out of the commit until the agent changes it.
func TestSeedFilesCountAsWhatTheSetupLeft(t *testing.T) {
	for name, changed := range map[string]bool{"as the seed left it": false, "changed": true} {
		t.Run(name, func(t *testing.T) {
			dir, b := onBranch(t, "acme/shop")
			seed := t.TempDir()
			write(t, filepath.Join(seed, "notes.txt"), "untracked\n")
			if err := copySeed(dir, seed, nil, &copied{}); err != nil {
				t.Fatal(err)
			}
			recordSetup(t, dir, b)
			write(t, filepath.Join(dir, "left.txt"), "left\n")
			want := []string{"left.txt"}
			if changed {
				write(t, filepath.Join(dir, "notes.txt"), "the agent\n")
				want = []string{"left.txt", "notes.txt"}
			}
			if _, _, err := pushOf(dir, b); err != nil {
				t.Fatal(err)
			}
			if got := commitPaths(t, dir); !slices.Equal(got, want) {
				t.Errorf("the commit has %q, want %q", got, want)
			}
		})
	}
}

// TestCopySeedCountsTheFilesItAdds is a copy with two files in a folder, a file the working
// folder has already, and a link: the count has the two files it added and their bytes,
// and neither the folder, the link nor the file that stays.
func TestCopySeedCountsTheFilesItAdds(t *testing.T) {
	dir, seed := t.TempDir(), t.TempDir()
	write(t, filepath.Join(seed, "deps", "a.js"), strings.Repeat("a", 1_000_000))
	write(t, filepath.Join(seed, "deps", "b.js"), strings.Repeat("b", 500_001))
	write(t, filepath.Join(seed, "README.md"), "from the copy\n")
	write(t, filepath.Join(dir, "README.md"), "tracked\n")
	if err := os.Symlink("deps/a.js", filepath.Join(seed, "main.js")); err != nil {
		t.Fatal(err)
	}
	var n copied
	if err := copySeed(dir, seed, nil, &n); err != nil {
		t.Fatal(err)
	}
	if n != (copied{files: 2, bytes: 1_500_001}) {
		t.Errorf("the count is %+v, want 2 files and 1500001 bytes", n)
	}
}

// prepareTime matches the time at the end of the prepare line.
var prepareTime = regexp.MustCompile(`, [0-9]+\.[0-9]s$`)

// TestSizeShowsWholeMegabytesOrKilobytes is the size as the prepare line shows it: whole
// kilobytes below 1 MB, rounded up, so that only 0 bytes is 0 KB, and whole megabytes
// from there, rounded to the nearest.
func TestSizeShowsWholeMegabytesOrKilobytes(t *testing.T) {
	for n, want := range map[int64]string{0: "0 KB", 1: "1 KB", 1000: "1 KB", 1001: "2 KB", 512_000: "512 KB", 999_000: "999 KB", 999_001: "1 MB", 999_999: "1 MB", 1_499_999: "1 MB", 38_200_000: "38 MB", 38_600_000: "39 MB", 1_234_000_000: "1,234 MB"} {
		if got := size(n); got != want {
			t.Errorf("size(%d) = %q, want %q", n, got, want)
		}
	}
}

// TestGroupedPutsACommaEveryThreeDigits is the number of files as the prepare line shows
// it, and the word for one file and for any other count.
func TestGroupedPutsACommaEveryThreeDigits(t *testing.T) {
	for n, want := range map[int]string{0: "0", 7: "7", 999: "999", 1000: "1,000", 41000: "41,000", 1234567: "1,234,567"} {
		if got := grouped(n); got != want {
			t.Errorf("grouped(%d) = %q, want %q", n, got, want)
		}
	}
	if plural(1, "file", "files") != "file" || plural(0, "file", "files") != "files" || plural(2, "file", "files") != "files" {
		t.Errorf("plural gives the wrong word")
	}
}

// TestWorkersCopyTheTreeOneThreadCopied is a copy with 400 files in folders of several
// modes, a folder no one may write to, links, a working folder that has a file and a
// folder already, and removed paths: the workers make the same tree and count as the
// copy in one thread that came before them, byte for byte, with the same modes and
// times.
func TestWorkersCopyTheTreeOneThreadCopied(t *testing.T) {
	seed := t.TempDir()
	modes := []os.FileMode{0o644, 0o755, 0o600, 0o640}
	for i := range 400 {
		p := filepath.Join(seed, "pkg", strconv.Itoa(i%7), "lib", strconv.Itoa(i%3), "f"+strconv.Itoa(i)+".js")
		write(t, p, strings.Repeat(strconv.Itoa(i), i*50))
		if err := os.Chmod(p, modes[i%4]); err != nil {
			t.Fatal(err)
		}
	}
	write(t, filepath.Join(seed, "pkg", "x", "removed.js"), "removed\n")
	write(t, filepath.Join(seed, "lib", "gone.js"), "gone\n")
	write(t, filepath.Join(seed, "lib", "added.js"), "added\n")
	write(t, filepath.Join(seed, "README.md"), "from the copy\n")
	write(t, filepath.Join(seed, "locked", "inside.txt"), "inside\n")
	write(t, filepath.Join(seed, ".git", "config"), "[core]\n")
	write(t, filepath.Join(seed, ".qory", "state"), "state\n")
	for target, link := range map[string]string{"../pkg/1/lib/0/f1.js": "bin/tool", "pkg": "pkgs", "nowhere": "dangling"} {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(seed, link)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, filepath.Join(seed, link)); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Chmod(filepath.Join(seed, "pkg", "3"), 0o750); err != nil {
		t.Fatal(err)
	}
	stamp := time.Date(2020, 1, 2, 3, 4, 5, 0, time.UTC)
	err := filepath.WalkDir(seed, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.Type()&fs.ModeSymlink != 0 {
			return err
		}
		stamp = stamp.Add(time.Minute)
		return os.Chtimes(p, stamp, stamp)
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(seed, "locked"), 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(filepath.Join(seed, "locked"), 0o755) })
	removed := map[string]bool{"lib/gone.js": true, "pkg/x/removed.js": true}
	var trees [2]map[string]string
	var counts [2]copied
	for i, copyTo := range []func(dir string, n *copied) error{
		func(dir string, n *copied) error { return copyInOneThread(dir, seed, removed, n) },
		func(dir string, n *copied) error { return copySeed(dir, seed, removed, n) },
	} {
		dir := t.TempDir()
		for _, name := range []string{"README.md", "lib/tracked.js"} {
			write(t, filepath.Join(dir, name), "tracked\n")
			if err := os.Chtimes(filepath.Join(dir, name), stamp, stamp); err != nil {
				t.Fatal(err)
			}
		}
		err := copyTo(dir, &counts[i])
		t.Cleanup(func() { os.Chmod(filepath.Join(dir, "locked"), 0o755) })
		if err != nil {
			t.Fatal(err)
		}
		// Neither copy sets the time of a folder the working folder had.
		if err := os.Chtimes(filepath.Join(dir, "lib"), stamp, stamp); err != nil {
			t.Fatal(err)
		}
		trees[i] = treeIn(t, dir)
	}
	if counts[0] != counts[1] {
		t.Errorf("the workers count %+v, one thread %+v", counts[1], counts[0])
	}
	if len(trees[0]) < 400 {
		t.Fatalf("the copy has %d entries, want at least 400", len(trees[0]))
	}
	if !maps.Equal(trees[0], trees[1]) {
		for p, want := range trees[0] {
			if got := trees[1][p]; got != want {
				t.Errorf("%s: the workers made %q, one thread %q", p, got, want)
			}
		}
		for p := range trees[1] {
			if _, ok := trees[0][p]; !ok {
				t.Errorf("%s: only the workers made it", p)
			}
		}
	}
}

// TestAFileTheWorkersCannotReadStopsTheCopy is a copy of six folders with 100 files each
// and one file no one may read: copySeed returns the error of an unreadable file, and the
// workers stop before they copy all 600 others, in any order of the folders.
func TestAFileTheWorkersCannotReadStopsTheCopy(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads a file no one may read")
	}
	seed := t.TempDir()
	for d := range 6 {
		unreadable := filepath.Join(seed, "d"+strconv.Itoa(d), "a.js")
		write(t, unreadable, "x")
		if err := os.Chmod(unreadable, 0); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { os.Chmod(unreadable, 0o644) })
	}
	for i := range 600 {
		write(t, filepath.Join(seed, "d"+strconv.Itoa(i/100), "f"+strconv.Itoa(i)+".js"), "x")
	}
	var n copied
	err := copySeed(t.TempDir(), seed, nil, &n)
	if err == nil || !unreadableError.MatchString(err.Error()) {
		t.Fatalf("the copy returned %v, want the error of an unreadable file", err)
	}
	if n.files == 600 {
		t.Errorf("the copy went on: it copied all 600 other files")
	}
}

// unreadableError matches the error of an unreadable file of
// [TestAFileTheWorkersCannotReadStopsTheCopy].
var unreadableError = regexp.MustCompile(`d[0-5]/a\.js: permission denied$`)

// treeIn is each entry below dir with its mode, its time of change but for a link's,
// its bytes or its link's target.
func treeIn(t *testing.T, dir string) map[string]string {
	t.Helper()
	tree := map[string]string{}
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || p == dir {
			return err
		}
		fi, err := os.Lstat(p)
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(dir, p)
		entry := fi.Mode().String()
		switch {
		case fi.Mode()&fs.ModeSymlink != 0:
			target, err := os.Readlink(p)
			if err != nil {
				return err
			}
			entry += " -> " + target
		case fi.Mode().IsRegular():
			b, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			entry += " " + fi.ModTime().String() + " " + string(b)
		default:
			entry += " " + fi.ModTime().String()
		}
		tree[rel] = entry
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return tree
}

// copyInOneThread is [copySeed] as it was before the workers.
func copyInOneThread(dir, seed string, removed map[string]bool, n *copied) error {
	dst, err := os.OpenRoot(dir)
	if err != nil {
		return localIn(err)
	}
	defer dst.Close()
	src, err := os.OpenRoot(seed)
	if err != nil {
		return localIn(err)
	}
	defer src.Close()
	return addTreeInOneThread(src, dst, seed, ".", notCopied, removed, n)
}

// addTreeInOneThread is addTree as it was before the workers.
func addTreeInOneThread(src, dst *os.Root, seed, name string, skip []string, removed map[string]bool, n *copied) error {
	f, err := src.Open(name)
	if err != nil {
		return localIn(err)
	}
	entries, err := f.ReadDir(-1)
	f.Close()
	if err != nil {
		return localIn(err)
	}
	for _, e := range entries {
		if slices.Contains(skip, e.Name()) {
			continue
		}
		p := filepath.Join(name, e.Name())
		if removed[filepath.ToSlash(p)] {
			continue
		}
		fi, err := src.Lstat(p)
		if err != nil {
			return localIn(err)
		}
		have, err := dst.Lstat(p)
		if errors.Is(err, fs.ErrNotExist) {
			if !fi.IsDir() || !holdsRemoved(removed, p) {
				if err := copyEntryInOneThread(src, dst, seed, p, n); err != nil {
					return err
				}
				continue
			}
			if err := dst.Mkdir(p, 0o700); err != nil {
				return localIn(err)
			}
			if err := addTreeInOneThread(src, dst, seed, p, nil, removed, n); err != nil {
				return err
			}
			if err := keepMode(dst, p, fi); err != nil {
				return err
			}
			continue
		}
		if err != nil {
			return localIn(err)
		}
		if have.IsDir() && fi.IsDir() {
			if err := addTreeInOneThread(src, dst, seed, p, nil, removed, n); err != nil {
				return err
			}
		}
	}
	return nil
}

// copyTreeInOneThread is copyTree as it was before the workers.
func copyTreeInOneThread(src, dst *os.Root, seed, name string, skip []string, n *copied) error {
	f, err := src.Open(name)
	if err != nil {
		return localIn(err)
	}
	entries, err := f.ReadDir(-1)
	f.Close()
	if err != nil {
		return localIn(err)
	}
	for _, e := range entries {
		if slices.Contains(skip, e.Name()) {
			continue
		}
		if err := copyEntryInOneThread(src, dst, seed, filepath.Join(name, e.Name()), n); err != nil {
			return err
		}
	}
	return nil
}

// copyEntryInOneThread is copyEntry as it was before the workers.
func copyEntryInOneThread(src, dst *os.Root, seed, p string, n *copied) error {
	fi, err := src.Lstat(p)
	if err != nil {
		return localIn(err)
	}
	switch mode := fi.Mode(); {
	case mode&fs.ModeSymlink != 0:
		target, err := src.Readlink(p)
		if err != nil {
			return localIn(err)
		}
		if err := dst.Symlink(target, p); err != nil {
			return localIn(err)
		}
	case mode.IsDir():
		if err := dst.Mkdir(p, 0o700); err != nil {
			return localIn(err)
		}
		if err := copyTreeInOneThread(src, dst, seed, p, nil, n); err != nil {
			return err
		}
		if err := keepMode(dst, p, fi); err != nil {
			return err
		}
	case mode.IsRegular():
		size, err := copyFile(src, dst, p)
		if err != nil {
			return err
		}
		n.files++
		n.bytes += size
		if err := keepMode(dst, p, fi); err != nil {
			return err
		}
	default:
		return fmt.Errorf(textSeedEntry, seed, integration.Printable(exports.HidePath(filepath.ToSlash(p))))
	}
	return nil
}
