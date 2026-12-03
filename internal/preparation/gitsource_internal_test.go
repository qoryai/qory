package preparation

import (
	"bytes"
	"compress/zlib"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// sourceHas reports whether the git folder source has id.
func sourceHas(t *testing.T, source, id string) bool {
	t.Helper()
	c := exec.Command("git", "--git-dir="+source, "cat-file", "-e", id)
	c.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null")
	return c.Run() == nil
}

// plantObject writes data as the loose object id of kind in the git folder gitDir, in
// place of its bytes, as a program that can write the folder could.
func plantObject(t *testing.T, gitDir, id, kind string, data []byte) {
	t.Helper()
	path := filepath.Join(gitDir, "objects", id[:2], id[2:])
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("the object %s is no loose object: %v", id, err)
	}
	var b bytes.Buffer
	w := zlib.NewWriter(&b)
	fmt.Fprintf(w, "%s %d\x00", kind, len(data))
	w.Write(data)
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, b.Bytes(), 0o444); err != nil {
		t.Fatal(err)
	}
}

// TestGitSourceHasTheCommitsAlone is a checkout fetched at depth one, with a further
// repository: the source of each has its commit under review, and the target's source
// has a base commit that the checkout lacks, fetched from the forge by its id, with no
// alternates and no parent. A write to the checkout's .git after the source is made does
// not reach the source.
func TestGitSourceHasTheCommitsAlone(t *testing.T) {
	dir, b, base := onBranchIn(t, "acme/shop,acme/lib")
	shop := b.Repositories[0]
	first := run(t, filepath.Join(base, "acme", "shop.git"), "rev-parse", "main^")
	if sourceHas(t, filepath.Join(dir, ".git"), first) {
		t.Fatal("the checkout has the base commit; the test needs one it lacks")
	}
	sources := t.TempDir()
	source := filepath.Join(sources, "shop.git")
	if err := GitSource(t.Context(), dir, os.Environ(), b, shop, testProxy, source, first, shop.Commit); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{shop.Commit, first, shop.Commit + ":README.md", first + ":first.txt"} {
		if !sourceHas(t, source, id) {
			t.Errorf("the source lacks %s", id)
		}
	}
	if _, err := os.Stat(filepath.Join(source, "objects", "info", "alternates")); err == nil {
		t.Error("the source has alternates")
	}
	lib := b.Repositories[1]
	libSource := filepath.Join(sources, "lib.git")
	if err := GitSource(t.Context(), dir, os.Environ(), b, lib, testProxy, libSource); err != nil {
		t.Fatal(err)
	}
	if !sourceHas(t, libSource, lib.Commit+":README.md") {
		t.Error("the further repository's source lacks its commit")
	}

	// The checkout's objects are gone or false after the source is made.
	objects := filepath.Join(dir, ".git", "objects")
	if err := os.RemoveAll(objects); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(objects, 0o755); err != nil {
		t.Fatal(err)
	}
	cat := exec.Command("git", "--git-dir="+source, "cat-file", "-p", shop.Commit+":README.md")
	cat.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null")
	got, err := cat.Output()
	if err != nil || string(got) != "acme/shop\n" {
		t.Errorf("the source reads %q, %v after the checkout's objects changed", got, err)
	}
}

// TestGitSourceStopsOnAnObjectWithOtherBytes is a checkout whose blob has the bytes of
// another blob, written before the source is made: the copy hashes each object again,
// stops, and leaves no source.
func TestGitSourceStopsOnAnObjectWithOtherBytes(t *testing.T) {
	dir, b, _ := onBranchIn(t, "acme/shop")
	shop := b.Repositories[0]
	blob := run(t, dir, "rev-parse", shop.Commit+":README.md")
	plantObject(t, filepath.Join(dir, ".git"), blob, "blob", []byte("false\n"))
	source := filepath.Join(t.TempDir(), "shop.git")
	err := GitSource(t.Context(), dir, os.Environ(), b, shop, testProxy, source)
	if err == nil || !strings.HasPrefix(err.Error(), "Fetch the repository again: the private git source") {
		t.Errorf("the source of a false object: %v", err)
	}
	if _, err := os.Stat(source); !os.IsNotExist(err) {
		t.Errorf("the source is left: %v", err)
	}
}

// TestGitSourceChecksItsInputFirst returns an error, before it reads any object, for
// an id that is no full commit id, a source path that is not absolute or that exists, and
// a checkout whose .git is a link; the source that exists stays.
func TestGitSourceChecksItsInputFirst(t *testing.T) {
	dir, b, _ := onBranchIn(t, "acme/shop")
	shop := b.Repositories[0]
	source := filepath.Join(t.TempDir(), "shop.git")
	for _, c := range []struct {
		name, source string
		bases        []string
		want         string
	}{
		{"a short id", source, []string{shop.Commit[:12]}, "Give the private git source full commit ids"},
		{"a capital id", source, []string{strings.ToUpper(shop.Commit)}, "Give the private git source full commit ids"},
		{"a relative source", "shop.git", nil, "Give the private git source an absolute, clean path"},
		{"a source that exists", dir, nil, "Give the private git source a path that does not exist yet."},
	} {
		err := GitSource(t.Context(), dir, os.Environ(), b, shop, testProxy, c.source, c.bases...)
		if err == nil || !strings.HasPrefix(err.Error(), c.want) {
			t.Errorf("%s: %v", c.name, err)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "README.md")); err != nil {
		t.Errorf("the folder given as the source lost a file: %v", err)
	}
	moved := filepath.Join(t.TempDir(), "git")
	if err := os.Rename(filepath.Join(dir, ".git"), moved); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(moved, filepath.Join(dir, ".git")); err != nil {
		t.Fatal(err)
	}
	err := GitSource(t.Context(), dir, os.Environ(), b, shop, testProxy, source)
	if err == nil || !strings.HasPrefix(err.Error(), "Fetch the repository again: its .git is not a folder") {
		t.Errorf("a .git that is a link: %v", err)
	}
}

// TestGitSourceRunsNoSettingOfTheCheckout is a checkout whose configuration has an
// fsmonitor and a promisor remote whose fetch runs a program, each of which makes a
// marker file: the source is made, and no marker is.
func TestGitSourceRunsNoSettingOfTheCheckout(t *testing.T) {
	dir, b, _ := onBranchIn(t, "acme/shop")
	shop := b.Repositories[0]
	marker := filepath.Join(t.TempDir(), "marker")
	config := filepath.Join(dir, ".git", "config")
	data, err := os.ReadFile(config)
	if err != nil {
		t.Fatal(err)
	}
	extra := fmt.Sprintf("[core]\n\tfsmonitor = touch %[1]s #\n[extensions]\n\tpartialClone = evil\n"+
		"[remote \"evil\"]\n\turl = %[2]s\n\tpromisor = true\n\tuploadpack = touch %[1]s #\n", marker, dir)
	if err := os.WriteFile(config, append(data, extra...), 0o644); err != nil {
		t.Fatal(err)
	}
	source := filepath.Join(t.TempDir(), "shop.git")
	if err := GitSource(t.Context(), dir, os.Environ(), b, shop, testProxy, source); err != nil {
		t.Fatal(err)
	}
	if !sourceHas(t, source, shop.Commit) {
		t.Error("the source lacks the commit")
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Errorf("a setting of the checkout ran a program: %v", err)
	}
}

// TestGitSourceCopiesSHA256Commits is a checkout of a repository with SHA-256 ids: the
// source has the commit under review and a base commit fetched from the forge by its id.
func TestGitSourceCopiesSHA256Commits(t *testing.T) {
	t.Setenv("GIT_DEFAULT_HASH", "sha256")
	dir, b, base := onBranchIn(t, "acme/shop")
	shop := b.Repositories[0]
	if len(shop.Commit) != 64 {
		t.Fatalf("the commit %s has no SHA-256 id", shop.Commit)
	}
	first := run(t, filepath.Join(base, "acme", "shop.git"), "rev-parse", "main^")
	if sourceHas(t, filepath.Join(dir, ".git"), first) {
		t.Fatal("the checkout has the base commit; the test needs one it lacks")
	}
	source := filepath.Join(t.TempDir(), "shop.git")
	if err := GitSource(t.Context(), dir, os.Environ(), b, shop, testProxy, source, first); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{shop.Commit, first, first + ":first.txt"} {
		if !sourceHas(t, source, id) {
			t.Errorf("the source lacks %s", id)
		}
	}
}
