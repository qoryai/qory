//go:build unix

package commitcopy_test

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/qoryai/qory/internal/commitcopy"
	"github.com/qoryai/qory/internal/foragerdir"
	"github.com/qoryai/qory/internal/worktree"
)

// project is a member's checkout with one commit, and the directory of a run.
type project struct {
	t                *testing.T
	top, dir, commit string
	run              foragerdir.Dir
	// asked is the file with the commands that the fake docker got.
	asked string
}

func newProject(t *testing.T) *project {
	t.Helper()
	for name, value := range map[string]string{"GIT_CONFIG_GLOBAL": os.DevNull, "GIT_CONFIG_NOSYSTEM": "1", "GIT_AUTHOR_NAME": "Example",
		"GIT_AUTHOR_EMAIL": "example@example.com", "GIT_COMMITTER_NAME": "Example", "GIT_COMMITTER_EMAIL": "example@example.com"} {
		t.Setenv(name, value)
	}
	top, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	p := &project{t: t, top: top, dir: filepath.Join(top, "shop"), run: foragerdir.Dir(filepath.Join(top, "run")), asked: filepath.Join(top, "asked")}
	if err := os.Mkdir(string(p.run), 0o700); err != nil {
		t.Fatal(err)
	}
	p.write("shop/app.txt", "one\n")
	p.write("shop/.gitignore", ".env\nconfig/\ndeps/\n")
	p.git("init", "--quiet")
	p.git("add", "-A")
	p.git("commit", "--quiet", "-m", "start")
	p.commit = p.git("rev-parse", "HEAD")
	// No test asks the computer's Docker.
	p.docker("exit 1")
	return p
}

func (p *project) write(rel, content string) string {
	p.t.Helper()
	path := filepath.Join(p.top, rel)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		p.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o755); err != nil {
		p.t.Fatal(err)
	}
	return path
}

func (p *project) git(args ...string) string {
	p.t.Helper()
	out, err := exec.Command("git", append([]string{"-C", p.dir}, args...)...).CombinedOutput()
	if err != nil {
		p.t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// docker puts a docker first on the PATH that records its arguments and then runs script.
func (p *project) docker(script string) {
	p.t.Helper()
	p.write("bin/docker", "#!/bin/sh\necho \"$*\" >> '"+p.asked+"'\n"+script+"\n")
	if bin := filepath.Join(p.top, "bin"); !strings.HasPrefix(os.Getenv("PATH"), bin+":") {
		p.t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	}
}

func (p *project) make(env []string, paths ...worktree.Path) *commitcopy.Copy {
	p.t.Helper()
	c, err := commitcopy.Make(p.t.Context(), p.run, commitcopy.Source{Checkout: p.dir, Commit: p.commit, Paths: paths, Env: env})
	if err != nil {
		p.t.Fatal(err)
	}
	return c
}

// left are the names in the directory of the run.
func (p *project) left() []string {
	p.t.Helper()
	entries, err := os.ReadDir(string(p.run))
	if err != nil {
		p.t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

// commands are the commands that the fake docker got since the last call.
func (p *project) commands() []string {
	p.t.Helper()
	b, err := os.ReadFile(p.asked)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		p.t.Fatal(err)
	}
	if err := os.Remove(p.asked); err != nil {
		p.t.Fatal(err)
	}
	return strings.Split(strings.TrimSpace(string(b)), "\n")
}

func read(t *testing.T, elem ...string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(elem...))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func same(paths ...string) []worktree.Path {
	var out []worktree.Path
	for _, p := range paths {
		out = append(out, worktree.Path{From: p, To: p})
	}
	return out
}

// TestTheCopyHasTheCommit is a checkout with an uncommitted change, a hook, a filter and an
// fsmonitor: the copy has the commit, no program of the configuration ran, and git wrote
// nothing in the checkout.
func TestTheCopyHasTheCommit(t *testing.T) {
	p := newProject(t)
	p.write("shop/.gitattributes", "*.txt filter=example\n")
	p.git("add", "-A")
	p.git("commit", "--quiet", "-m", "attributes")
	p.commit = p.git("rev-parse", "HEAD")
	ran := filepath.Join(p.top, "ran")
	program := p.write("program", "#!/bin/sh\necho \"$0 $*\" >> '"+ran+"'\ncat\n")
	p.write("shop/.git/hooks/post-checkout", "#!/bin/sh\ntouch '"+ran+"'\n")
	for _, key := range []string{"filter.example.smudge", "filter.example.clean", "core.fsmonitor", "uploadpack.packObjectsHook"} {
		p.git("config", key, program)
	}
	p.write("shop/app.txt", "changed\n")
	p.write("shop/new.txt", "new\n")
	before := p.files()

	c := p.make(nil)
	if got := read(t, c.Dir, "app.txt"); got != "one\n" {
		t.Errorf("app.txt in the copy is %q", got)
	}
	if _, err := os.Lstat(filepath.Join(c.Dir, "new.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the copy has a file that is not in the commit: %v", err)
	}
	if _, err := os.Lstat(ran); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a program of the configuration ran: %s", read(t, ran))
	}
	if after := p.files(); !slices.Equal(before, after) {
		t.Errorf("the checkout changed:\n%v\n%v", before, after)
	}
}

// files are the files of the checkout and its .git, with the time of their last change.
func (p *project) files() []string {
	p.t.Helper()
	var out []string
	err := filepath.Walk(p.dir, func(path string, info os.FileInfo, err error) error {
		if err == nil {
			out = append(out, path+" "+info.ModTime().String())
		}
		return err
	})
	if err != nil {
		p.t.Fatal(err)
	}
	return out
}

// TestTheNamedFilesAreCopied is a worktree with a link to a file of the main checkout, as qory
// worktree makes it: the copy has the file, and a file from elsewhere that the entry names. A
// link of the checkout that leads outside is not followed.
func TestTheNamedFilesAreCopied(t *testing.T) {
	p := newProject(t)
	main := p.dir
	p.write("shop/.env", "KEY=main\n")
	p.dir = filepath.Join(p.top, "wt-shop")
	if out, err := exec.Command("git", "-C", main, "worktree", "add", "--quiet", p.dir).CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	secret := p.write("secret", "secret\n")
	p.write("wt-shop/config/local.json", "{}\n")
	p.write("wt-shop/deps/a/run", "a\n")
	for link, target := range map[string]string{".env": "../shop/.env", "away": secret, "deps/bin": "a/run"} {
		if err := os.Symlink(target, filepath.Join(p.dir, link)); err != nil {
			t.Fatal(err)
		}
	}

	c := p.make(nil, append(same(".env", "config/local.json", "deps", "app.txt", "away", "none"), worktree.Path{From: secret, To: "secret"})...)
	if info, err := os.Lstat(filepath.Join(c.Dir, ".env")); err != nil || !info.Mode().IsRegular() {
		t.Errorf(".env in the copy: %v, %v", info, err)
	}
	for name, want := range map[string]string{".env": "KEY=main\n", "config/local.json": "{}\n", "deps/bin": "a\n", "app.txt": "one\n", "secret": "secret\n"} {
		if got := read(t, c.Dir, name); got != want {
			t.Errorf("%s in the copy is %q, want %q", name, got, want)
		}
	}
	if want := append(same(".env", "config/local.json", "deps"), worktree.Path{From: secret, To: "secret"}); !slices.Equal(c.Copied, want) {
		t.Errorf("copied: %v", c.Copied)
	}
	if !slices.Equal(c.Missing, same("none")) {
		t.Errorf("missing: %v", c.Missing)
	}
	if !slices.Equal(c.Outside, same("away")) {
		t.Errorf("outside: %v", c.Outside)
	}
	if _, err := os.Lstat(filepath.Join(c.Dir, "away")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the copy has away: %v", err)
	}
}

// TestTheEnvironmentNamesTheCopy is a member whose shell reached the checkout through a link.
func TestTheEnvironmentNamesTheCopy(t *testing.T) {
	p := newProject(t)
	home := filepath.Join(p.top, "home")
	if err := os.Symlink(p.top, home); err != nil {
		t.Fatal(err)
	}
	p.write("shop/sub/a.txt", "a\n")
	linked := filepath.Join(home, "shop")
	c := p.make([]string{
		"HOME=" + home,
		"PWD=" + linked + "/sub",
		"ROOT=" + p.dir,
		"PATH=" + linked + "/bin:" + p.dir + "/bin:" + p.dir + ":/usr/bin",
		"NEIGHBOUR=" + p.dir + "-api/bin:" + linked + ".old:/srv" + p.dir + ":" + p.dir + "é",
		"FLAGS=-I" + p.dir + "/include --root=" + linked + " -q",
		"LIST=" + p.dir + ",/x",
		"MISE_TRUSTED_CONFIG_PATHS=/etc/mise:" + p.dir,
		"COMPOSE_PROJECT_NAME=shop",
	})
	name := filepath.Base(filepath.Dir(c.Dir))
	want := []string{
		"HOME=" + home,
		"PWD=" + c.Dir + "/sub",
		"ROOT=" + c.Dir,
		"PATH=" + c.Dir + "/bin:" + c.Dir + "/bin:" + c.Dir + ":/usr/bin",
		"NEIGHBOUR=" + p.dir + "-api/bin:" + linked + ".old:/srv" + p.dir + ":" + p.dir + "é",
		"FLAGS=-I" + c.Dir + "/include --root=" + c.Dir + " -q",
		"LIST=" + c.Dir + ",/x",
		"MISE_TRUSTED_CONFIG_PATHS=" + c.Dir + ":/etc/mise:" + c.Dir,
		"COMPOSE_PROJECT_NAME=" + name,
	}
	if !slices.Equal(c.Env, want) {
		t.Errorf("got\n%s\nwant\n%s", strings.Join(c.Env, "\n"), strings.Join(want, "\n"))
	}
	if again := p.make(nil); again.Dir == c.Dir {
		t.Error("two copies have one name")
	}
}

// TestTheEnvironmentNamesNoMainCheckout is a member in a linked worktree inside the main
// checkout, with tools of the main checkout: their paths lead to the copy, also in the clone of
// a step, and those in the copy of a further repository to its folder checkout.
func TestTheEnvironmentNamesNoMainCheckout(t *testing.T) {
	p := newProject(t)
	main, further := p.dir, filepath.Join(p.dir, "wt", "api")
	p.dir = filepath.Join(main, "wt")
	for _, args := range [][]string{{"-C", main, "worktree", "add", "--quiet", p.dir}, {"clone", "--quiet", main, further}} {
		if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
	}
	env := []string{"VIRTUAL_ENV=" + main + "/.venv", "PATH=" + main + "/.venv/bin:" + p.dir + "/bin:" + further + "/bin:/usr/bin"}
	of, err := commitcopy.Of(p.run, filepath.Join(p.top, "step"), p.dir, env)
	if err != nil {
		t.Fatal(err)
	}
	folder, err := commitcopy.Make(t.Context(), p.run, commitcopy.Source{Checkout: further, Root: p.dir, Commit: p.commit, Env: env})
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		copy *commitcopy.Copy
		// checkout and further are the places of the checkout and of the further repository.
		checkout, further string
	}{
		{p.make(env), "", "/api"},
		{of, "", "/api"},
		{folder, "/../checkout", ""},
	} {
		at, api := filepath.Join(c.copy.Dir, c.checkout), c.copy.Dir+c.further
		want := []string{"VIRTUAL_ENV=" + at + "/.venv", "PATH=" + at + "/.venv/bin:" + at + "/bin:" + api + "/bin:/usr/bin"}
		if got := c.copy.Env[:2]; !slices.Equal(got, want) {
			t.Errorf("got %q, want %q", got, want)
		}
	}
}

// TestRemoveTakesTheProjectOutOfDocker removes what has the label, in the order in which Docker
// lets it go, and a clone with folders that cannot be written. An image that went with another
// one is no error.
func TestRemoveTakesTheProjectOutOfDocker(t *testing.T) {
	p := newProject(t)
	c := p.make(nil)
	name := filepath.Base(filepath.Dir(c.Dir))
	p.docker(`case "$1 $2" in
"ps -aq") echo c1; echo c2;;
"network ls") echo n1;;
"images -aq") [ -e '` + p.top + `/gone' ] || { echo i1; echo i1; echo i2; };;
"rmi -f") touch '` + p.top + `/gone'; echo "No such image: i2" >&2; exit 1;;
esac`)
	p.write("run/"+name+"/clone/cache/deep/a", "a\n")
	for _, dir := range []string{"cache/deep", "cache"} {
		if err := os.Chmod(filepath.Join(c.Dir, dir), 0o500); err != nil {
			t.Fatal(err)
		}
	}
	if err := c.Remove(); err != nil {
		t.Fatal(err)
	}
	filter := " --filter label=com.docker.compose.project=" + name
	want := []string{
		"ps -aq" + filter, "rm -f -v c1 c2",
		"network ls -q" + filter, "network rm n1",
		"volume ls -q" + filter,
		"images -aq --no-trunc" + filter, "rmi -f i1 i2", "images -aq --no-trunc" + filter,
	}
	if got := p.commands(); !slices.Equal(got, want) {
		t.Errorf("got\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if left := p.left(); len(left) != 0 {
		t.Errorf("left: %v", left)
	}
	if err := c.Remove(); err != nil {
		t.Errorf("the second time: %v", err)
	}
	if got := p.commands(); got != nil {
		t.Errorf("the second time asked Docker: %v", got)
	}
}

// TestRemoveLeftAfterACrash has two copies, one without its clone, and files of the run. While
// Docker does not answer, it is asked once and the names stay for the next time.
func TestRemoveLeftAfterACrash(t *testing.T) {
	p := newProject(t)
	p.write("run/job.json", "{}")
	first, second := p.make(nil), p.make(nil)
	if err := os.RemoveAll(first.Dir); err != nil {
		t.Fatal(err)
	}
	if err := commitcopy.RemoveLeft(p.run); err != nil {
		t.Fatal(err)
	}
	if got := p.commands(); len(got) != 1 {
		t.Errorf("a stopped Docker got %v", got)
	}
	if _, err := os.Lstat(second.Dir); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the clone is still there: %v", err)
	}
	if left := p.left(); len(left) != 3 {
		t.Errorf("left: %v", left)
	}
	p.docker("exit 0")
	if err := commitcopy.RemoveLeft(p.run); err != nil {
		t.Fatal(err)
	}
	if got := p.commands(); len(got) != 8 {
		t.Errorf("Docker got %v", got)
	}
	if left := p.left(); !slices.Equal(left, []string{"job.json"}) {
		t.Errorf("left: %v", left)
	}
}

// TestRemoveKeepsTheNameOfWhatDockerKeeps is a volume that a container of the member uses.
func TestRemoveKeepsTheNameOfWhatDockerKeeps(t *testing.T) {
	p := newProject(t)
	c := p.make(nil)
	p.docker(`case "$1 $2" in
"volume ls") echo v1;;
"volume rm") echo "volume is in use" >&2; exit 1;;
esac`)
	if err := c.Remove(); err == nil || !strings.Contains(err.Error(), "volume is in use") {
		t.Errorf("got %v", err)
	}
	if left := p.left(); !slices.Equal(left, []string{filepath.Base(filepath.Dir(c.Dir))}) {
		t.Errorf("left: %v", left)
	}
}

// TestRemoveStartsNoDockerOfTheCheckout has a docker in a folder of the checkout, where the
// agent can write, first on the member's PATH.
func TestRemoveStartsNoDockerOfTheCheckout(t *testing.T) {
	p := newProject(t)
	ran := filepath.Join(p.top, "ran")
	bin := filepath.Dir(p.write("shop/.venv/bin/docker", "#!/bin/sh\ntouch '"+ran+"'\n"))
	env := []string{"PATH=" + bin + ":" + os.Getenv("PATH")}
	if err := p.make(env, same(".venv")...).Remove(); err != nil {
		t.Fatal(err)
	}
	if got := p.commands(); len(got) != 1 {
		t.Errorf("the docker of qory's PATH got %v", got)
	}
	if _, err := os.Lstat(ran); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the docker of the checkout ran: %v", err)
	}
}

func TestRemoveWithoutDocker(t *testing.T) {
	p := newProject(t)
	c := p.make(nil)
	t.Setenv("PATH", t.TempDir())
	if err := c.Remove(); err != nil {
		t.Fatal(err)
	}
	if left := p.left(); len(left) != 0 {
		t.Errorf("left: %v", left)
	}
}

// TestMakeLeavesNothingOnAnError has a commit that is not there, and a call that was stopped.
func TestMakeLeavesNothingOnAnError(t *testing.T) {
	p := newProject(t)
	stopped, stop := context.WithCancel(t.Context())
	stop()
	for name, s := range map[string]struct {
		ctx    context.Context
		commit string
	}{
		"no commit": {t.Context(), strings.Repeat("a", 40)},
		"stopped":   {stopped, p.commit},
	} {
		if _, err := commitcopy.Make(s.ctx, p.run, commitcopy.Source{Checkout: p.dir, Commit: s.commit}); err == nil {
			t.Errorf("%s: no error", name)
		}
		if left := p.left(); len(left) != 0 {
			t.Errorf("%s: left %v", name, left)
		}
	}
}

// TestACopiedFileNamesTheClone: a text file and a link that name the checkout or the main
// checkout name the clone in the copy, with the file's mode and times. A file with a NUL
// byte, a large one, one from elsewhere and the checkout itself stay as they are.
func TestACopiedFileNamesTheClone(t *testing.T) {
	p := newProject(t)
	main := p.dir
	p.dir = filepath.Join(p.top, "wt-shop")
	if out, err := exec.Command("git", "-C", main, "worktree", "add", "--quiet", p.dir).CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	script := "#!" + p.dir + "/deps/bin/python\nroot = '" + main + "/lib' # not " + p.dir + "-api\n"
	binary, large := "\x00"+p.dir+"/lib", p.dir+"/lib\n"+strings.Repeat("x", 1<<20)
	tool := p.write("wt-shop/deps/bin/tool", script)
	then := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	for _, file := range []string{tool, p.write("wt-shop/deps/cache.bin", binary)} {
		if err := os.Chtimes(file, then, then); err != nil {
			t.Fatal(err)
		}
	}
	p.write("wt-shop/deps/large.txt", large)
	outside := p.write("notes", p.dir+"/lib\n")
	if err := os.Symlink(p.dir+"/deps/bin/tool", filepath.Join(p.dir, "deps", "link")); err != nil {
		t.Fatal(err)
	}

	c := p.make(nil, append(same("deps"), worktree.Path{From: outside, To: "notes"})...)
	for name, want := range map[string]string{
		"deps/bin/tool":  "#!" + c.Dir + "/deps/bin/python\nroot = '" + c.Dir + "/lib' # not " + p.dir + "-api\n",
		"deps/cache.bin": binary, "deps/large.txt": large, "notes": p.dir + "/lib\n",
	} {
		if got := read(t, c.Dir, name); got != want {
			t.Errorf("%s in the copy is %.200q, want %.200q", name, got, want)
		}
	}
	if got, err := os.Readlink(filepath.Join(c.Dir, "deps", "link")); err != nil || got != c.Dir+"/deps/bin/tool" {
		t.Errorf("the link leads to %s, %v", got, err)
	}
	if info, err := os.Stat(filepath.Join(c.Dir, "deps/bin/tool")); err != nil || info.Mode().Perm() != 0o755 || time.Since(info.ModTime()) > time.Hour {
		t.Errorf("the script in the copy: %v, %v, want mode 0755 and the time of the copy", info, err)
	}
	if info, err := os.Stat(filepath.Join(c.Dir, "deps/cache.bin")); err != nil || !info.ModTime().Equal(then) {
		t.Errorf("the other file in the copy: %v, %v, want its time", info, err)
	}
	if got := read(t, tool); got != script {
		t.Errorf("the script of the checkout is %q", got)
	}
}
