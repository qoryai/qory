package worktree

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// TestRemoveStopsWhenGitStatusFails is a worktree whose index git cannot read: the remove
// stops with git status's error, the worktree is kept, and no git worktree remove runs.
func TestRemoveStopsWhenGitStatusFails(t *testing.T) {
	hermetic(t)
	main := repository(t, "feature")
	wt := filepath.Join(filepath.Dir(main), "wt-feature")
	gitIn(t, main, "worktree", "add", "-q", wt, "feature")
	index := filepath.Join(main, ".git", "worktrees", filepath.Base(wt), "index")
	if err := os.WriteFile(index, []byte("not an index\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var ran []string
	_, err := Remove(main, wt, Options{Offline: true, Trace: func(line string) { ran = append(ran, line) }})
	if err == nil || !strings.HasPrefix(err.Error(), "Check the worktree at ") ||
		!strings.Contains(err.Error(), " with git status, or remove it with --force: git status failed: ") {
		t.Errorf("error %v, want the error of git status", err)
	}
	if _, err := os.Stat(wt); err != nil {
		t.Errorf("the worktree is gone: %v", err)
	}
	for _, line := range ran {
		if strings.HasPrefix(line, "git worktree remove") {
			t.Errorf("ran %q", line)
		}
	}
}

// TestNetAloneReachesARemote: a git of [runner.git] fetches from no path, and one of [runner.net]
// does.
func TestNetAloneReachesARemote(t *testing.T) {
	from, to := repository(t), filepath.Join(t.TempDir(), "to")
	gitIn(t, from, "init", "--quiet", to)
	r := runner{main: to}
	if _, err := r.git(to, "fetch", "--quiet", from, "main"); err == nil || !strings.Contains(err.Error(), "transport 'file' not allowed") {
		t.Errorf("git: %v", err)
	}
	if _, err := r.net(to, "fetch", "--quiet", from, "main"); err != nil {
		t.Errorf("net: %v", err)
	}
}

// TestOnlyOnJoinsTheClauses is the definition the remove trace gives of the commits it
// counts, with and without the main checkout's HEAD and a recorded base: the clauses
// joined by ", ", with " and " before the last.
func TestOnlyOnJoinsTheClauses(t *testing.T) {
	head := "0123456789abcdef0123456789abcdef01234567"
	for _, c := range []struct{ head, base, want string }{
		{head, "origin/main", "on no remote branch, not in the main checkout's HEAD 0123456 and not on its recorded base origin/main"},
		{head, "", "on no remote branch, not in the main checkout's HEAD 0123456 and on no base, since none is recorded for it"},
		{"", "origin/main", "on no remote branch and not on its recorded base origin/main"},
		{"", "", "on no remote branch and on no base, since none is recorded for it"},
	} {
		if got := onlyOn(c.head, c.base); got != c.want {
			t.Errorf("onlyOn(%q, %q) = %q, want %q", c.head, c.base, got, c.want)
		}
	}
}

// TestAddWritesItsEntriesInsideTheWorktree links and copies entries under links that the
// branch has, and under those that an entry before brought. An entry under a link that
// leads out of the worktree is in Outside, and nothing is written there. One under a link
// that leads into the worktree is brought.
func TestAddWritesItsEntriesInsideTheWorktree(t *testing.T) {
	hermetic(t)
	main := repository(t)
	base := filepath.Dir(main)
	wt, elsewhere := filepath.Join(base, "wt-feature"), filepath.Join(base, "elsewhere")
	write := func(path, text string, mode os.FileMode) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), mode); err != nil {
			t.Fatal(err)
		}
	}
	link := func(target, path string) {
		t.Helper()
		if err := os.Symlink(target, path); err != nil {
			t.Fatal(err)
		}
	}
	gitIn(t, main, "checkout", "-q", "-b", "feature")
	write(filepath.Join(main, "real", "kept"), "committed\n", 0o644)
	write(filepath.Join(main, "other", "kept"), "committed\n", 0o644)
	link(elsewhere, filepath.Join(main, "absolute"))
	link("../elsewhere", filepath.Join(main, "relative"))
	link("../elsewhere/none", filepath.Join(main, "dangling"))
	link("real", filepath.Join(main, "inside"))
	link(filepath.Join(wt, "other"), filepath.Join(main, "inside-absolute"))
	gitIn(t, main, "add", "-A")
	gitIn(t, main, "-c", "user.name=Tester", "-c", "user.email=tester@example.com", "commit", "-q", "-m", "links")
	gitIn(t, main, "checkout", "-q", "main")
	if err := os.Mkdir(elsewhere, 0o755); err != nil {
		t.Fatal(err)
	}
	write(filepath.Join(main, "file"), "text\n", 0o600)
	write(filepath.Join(main, "tools", "bin", "run"), "run\n", 0o755)
	link(elsewhere, filepath.Join(main, "tools", "out"))
	write(filepath.Join(main, "shared", "one"), "one\n", 0o644)

	to := func(from string, tos ...string) (paths []Path) {
		for _, p := range tos {
			paths = append(paths, Path{From: from, To: p})
		}
		return paths
	}
	out := []string{"absolute", "absolute/new", "relative", "relative/new", "dangling", "dangling/new"}
	var links, files, folders []string
	for _, folder := range out {
		links = append(links, folder+"/link")
		files = append(files, folder+"/file")
		folders = append(folders, folder+"/tools")
	}
	inLinks := to("file", "inside/link", "inside/new/link", "inside-absolute/link", "inside-absolute/deep/new/link")
	inFiles := to("file", "inside/file", "inside/new/file", "inside-absolute/file", "inside-absolute/deep/new/file")
	inFolders := to("tools", "tools", "inside/tools")
	existing := to("file", "inside/kept")
	// shared is a link to the main checkout, and tools/out one that the copy of tools has.
	through := to("file", "shared/file", "tools/out/file")

	o := Options{Offline: true}
	o.Link = append(append(to("shared", "shared"), to("file", links...)...), inLinks...)
	o.Copy = append(append(append(append(to("file", files...), to("tools", folders...)...), inFiles...), inFolders...), append(existing, through...)...)
	a, err := Add(main, "feature", o)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name      string
		got, want []Path
	}{
		{"Linked", a.Linked, append(to("shared", "shared"), inLinks...)},
		{"Copied", a.Copied, append(inFiles, inFolders...)},
		{"Kept", a.Kept, existing},
		{"Outside", a.Outside, append(append(append(to("file", links...), to("file", files...)...), to("tools", folders...)...), through...)},
		{"Missing", a.Missing, nil},
		{"Through", a.Through, nil},
	} {
		if !slices.Equal(c.got, c.want) {
			t.Errorf("%s %v, want %v", c.name, c.got, c.want)
		}
	}
	if items, err := os.ReadDir(elsewhere); err != nil || len(items) != 0 {
		t.Errorf("elsewhere has %v, %v", items, err)
	}
	if items, err := os.ReadDir(filepath.Join(main, "shared")); err != nil || len(items) != 1 {
		t.Errorf("shared in the main checkout has %v, %v", items, err)
	}
	for _, p := range inLinks {
		want, err := filepath.Rel(filepath.Dir(filepath.Join(wt, p.To)), filepath.Join(main, "file"))
		if err != nil {
			t.Fatal(err)
		}
		if got, err := os.Readlink(filepath.Join(wt, p.To)); err != nil || got != want {
			t.Errorf("%s links to %q, %v, want %q", p.To, got, err, want)
		}
	}
	for path, want := range map[string]struct {
		text string
		mode os.FileMode
	}{
		"real/kept":           {"committed\n", 0o644},
		"real/file":           {"text\n", 0o600},
		"real/new/file":       {"text\n", 0o600},
		"other/file":          {"text\n", 0o600},
		"other/deep/new/file": {"text\n", 0o600},
		"tools/bin/run":       {"run\n", 0o755},
		"real/tools/bin/run":  {"run\n", 0o755},
	} {
		data, err := os.ReadFile(filepath.Join(wt, path))
		if err != nil || string(data) != want.text {
			t.Errorf("%s: %q, %v", path, data, err)
			continue
		}
		if info, err := os.Lstat(filepath.Join(wt, path)); err != nil || info.Mode() != want.mode {
			t.Errorf("%s is %v, %v, want %v", path, info.Mode(), err, want.mode)
		}
	}
	for _, path := range []string{"tools/out", "real/tools/out"} {
		if got, err := os.Readlink(filepath.Join(wt, path)); err != nil || got != elsewhere {
			t.Errorf("%s links to %q, %v, want %q", path, got, err, elsewhere)
		}
	}
}

// TestAddTakesAFolderWithATrailingSlash links deps/, nested/deps/ and tools/., and copies
// conf/ and more/.: each lands at its path without the end, and is listed as the entry
// has it.
func TestAddTakesAFolderWithATrailingSlash(t *testing.T) {
	hermetic(t)
	main := repository(t, "feature")
	wt := filepath.Join(filepath.Dir(main), "wt-feature")
	for _, folder := range []string{"deps", "nested/deps", "tools", "conf", "more"} {
		if err := os.MkdirAll(filepath.Join(main, folder), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(main, folder, "b"), []byte(folder), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	links, copies := []Path{{"deps/", "deps/"}, {"nested/deps/", "nested/deps/"}, {"tools/.", "tools/."}}, []Path{{"conf/", "conf/"}, {"more/.", "more/."}}
	a, err := Add(main, "feature", Options{Offline: true, Link: links, Copy: copies})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(a.Linked, links) || !slices.Equal(a.Copied, copies) {
		t.Errorf("linked %v and copied %v, want %v and %v", a.Linked, a.Copied, links, copies)
	}
	for path, want := range map[string]string{"deps": "../repo/deps", "nested/deps": "../../repo/nested/deps", "tools": "../repo/tools"} {
		if got, err := os.Readlink(filepath.Join(wt, path)); err != nil || got != want {
			t.Errorf("%s links to %q, %v, want %q", path, got, err, want)
		}
	}
	for _, folder := range []string{"conf", "more"} {
		if data, err := os.ReadFile(filepath.Join(wt, folder, "b")); err != nil || string(data) != folder {
			t.Errorf("%s/b: %q, %v", folder, data, err)
		}
		if items, err := os.ReadDir(filepath.Join(wt, folder)); err != nil || len(items) != 1 {
			t.Errorf("%s has %v, %v", folder, items, err)
		}
	}
}
