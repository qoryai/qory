package preparation

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// commitIn writes name with content in the repository at dir and commits it as one
// commit, and returns the commit.
func commitIn(t *testing.T, dir, name, content string) string {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	run(t, dir, "add", name)
	run(t, dir, "-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "--quiet", "-m", name)
	return run(t, dir, "rev-parse", "HEAD")
}

// TestScopeCloneHoldsTheCommitsAlone is a working folder whose agent wrote a remote branch
// and a tag: the clone has head checked out detached, and no ref, branch or tag of the
// folder; a head that does not descend from the session's start stops the clone.
func TestScopeCloneHoldsTheCommitsAlone(t *testing.T) {
	folder := emptyFolder(t)
	start := commitIn(t, folder, "a.txt", "a\n")
	head := commitIn(t, folder, "b.txt", "b\n")
	run(t, folder, "update-ref", "refs/remotes/origin/main", start)
	run(t, folder, "tag", "v1", start)
	clone := filepath.Join(t.TempDir(), "clone")
	r := WorkRepository{Path: "acme/shop", Dir: ".", Commit: start, Start: start}
	if err := ScopeClone(t.Context(), os.Environ(), folder, clone, r, head); err != nil {
		t.Fatal(err)
	}
	if got := run(t, clone, "rev-parse", "HEAD"); got != head {
		t.Errorf("HEAD of the clone is %s, want %s", got, head)
	}
	if refs := run(t, clone, "for-each-ref"); refs != "" {
		t.Errorf("the clone has refs:\n%s", refs)
	}
	if _, err := os.Stat(filepath.Join(clone, ".git", "hooks")); !os.IsNotExist(err) {
		t.Errorf("the clone has a hooks folder: %v", err)
	}

	other := emptyFolder(t)
	elsewhere := commitIn(t, other, "c.txt", "c\n")
	run(t, folder, "fetch", "--quiet", other, "master")
	err := ScopeClone(t.Context(), os.Environ(), folder, filepath.Join(t.TempDir(), "clone"), r, elsewhere)
	if err == nil || !strings.Contains(err.Error(), "does not descend from commit "+start[:12]) {
		t.Errorf("a head off the start: %v", err)
	}
}

// TestHeadCloneInClonesTheFoldersHead is a folder with a commit past its start: HeadCloneIn
// clones its head at rel in top; after the folder's head moves to a commit that does not
// descend from the start, it stops.
func TestHeadCloneInClonesTheFoldersHead(t *testing.T) {
	folder := emptyFolder(t)
	start := commitIn(t, folder, "a.txt", "a\n")
	head := commitIn(t, folder, "b.txt", "b\n")
	top := t.TempDir()
	r := WorkRepository{Path: "acme/shop", Dir: ".qory/change-requests/r-35", Commit: start, Start: start}
	if err := HeadCloneIn(t.Context(), os.Environ(), folder, folder, top, r.Dir, r); err != nil {
		t.Fatal(err)
	}
	if got := run(t, filepath.Join(top, filepath.FromSlash(r.Dir)), "rev-parse", "HEAD"); got != head {
		t.Errorf("HEAD of the clone is %s, want %s", got, head)
	}
	run(t, folder, "checkout", "--quiet", "--orphan", "other")
	commitIn(t, folder, "c.txt", "c\n")
	err := HeadCloneIn(t.Context(), os.Environ(), folder, folder, t.TempDir(), r.Dir, r)
	if err == nil || !strings.Contains(err.Error(), "does not descend from commit "+start[:12]) {
		t.Errorf("a head off the start: %v", err)
	}
}

// TestScopeCloneReadsAShallowCheckout is a checkout fetched at depth one, as a run's is:
// the clone of a commit past its start passes.
func TestScopeCloneReadsAShallowCheckout(t *testing.T) {
	origin := emptyFolder(t)
	commitIn(t, origin, "a.txt", "a\n")
	commitIn(t, origin, "b.txt", "b\n")
	folder := filepath.Join(t.TempDir(), "work")
	run(t, filepath.Dir(folder), "clone", "--quiet", "--depth", "1", "file://"+origin, folder)
	start := run(t, folder, "rev-parse", "HEAD")
	head := commitIn(t, folder, "c.txt", "c\n")
	clone := filepath.Join(t.TempDir(), "clone")
	if err := ScopeClone(t.Context(), os.Environ(), folder, clone, WorkRepository{Commit: start, Start: start}, head); err != nil {
		t.Fatal(err)
	}
	if got := run(t, clone, "rev-parse", "HEAD"); got != head {
		t.Errorf("HEAD of the clone is %s, want %s", got, head)
	}
}

// TestChangedPathFindsTheFirstChange lists the paths of the commits past a start: none
// for an empty commit or one under .qory/, and the first changed path outside .qory/,
// oldest commit first, otherwise.
func TestChangedPathFindsTheFirstChange(t *testing.T) {
	dir := emptyFolder(t)
	start := commitIn(t, dir, "a.txt", "a\n")
	run(t, dir, "-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "--quiet", "--allow-empty", "-m", "empty")
	empty := run(t, dir, "rev-parse", "HEAD")
	if c, p, err := ChangedPath(t.Context(), os.Environ(), dir, WorkRepository{Commit: start}, empty); c != "" || p != "" || err != nil {
		t.Errorf("an empty commit: %q, %q, %v", c, p, err)
	}
	if err := os.MkdirAll(filepath.Join(dir, ".qory", "build"), 0o755); err != nil {
		t.Fatal(err)
	}
	inside := commitIn(t, dir, ".qory/build/notes.md", "notes\n")
	if c, p, err := ChangedPath(t.Context(), os.Environ(), dir, WorkRepository{Commit: start}, inside); c != "" || p != "" || err != nil {
		t.Errorf("a commit under .qory/: %q, %q, %v", c, p, err)
	}
	first := commitIn(t, dir, "src.go", "package src\n")
	commitIn(t, dir, "z.txt", "z\n")
	if c, p, err := ChangedPath(t.Context(), os.Environ(), dir, WorkRepository{Commit: start}, run(t, dir, "rev-parse", "HEAD")); c != first || p != "src.go" || err != nil {
		t.Errorf("got %q, %q, %v, want %s, src.go", c, p, err, first)
	}
}

// TestChangedPathSeesEveryParentOfAMerge is a session that takes a.txt back to its version
// before the start: X has the tree of the start's parent, and the merge M of X and the
// start has the same tree. M changes no path from X, but changes a.txt from the start.
func TestChangedPathSeesEveryParentOfAMerge(t *testing.T) {
	dir := emptyFolder(t)
	before := commitIn(t, dir, "a.txt", "1\n")
	start := commitIn(t, dir, "a.txt", "2\n")
	id := []string{"-c", "user.name=t", "-c", "user.email=t@example.com"}
	tree := run(t, dir, "rev-parse", before+"^{tree}")
	x := run(t, dir, append(id, "commit-tree", tree, "-p", before, "-m", "x")...)
	m := run(t, dir, append(id, "commit-tree", tree, "-p", x, "-p", start, "-m", "m")...)
	if c, p, err := ChangedPath(t.Context(), os.Environ(), dir, WorkRepository{Commit: start}, m); c != m || p != "a.txt" || err != nil {
		t.Errorf("got %q, %q, %v, want %s, a.txt", c, p, err, m)
	}
}

// TestChangedPathReadsEachPathWhole is a path whose bytes look like the start of a commit
// in git's list: it is still a path outside .qory/.
func TestChangedPathReadsEachPathWhole(t *testing.T) {
	dir := emptyFolder(t)
	start := commitIn(t, dir, "a.txt", "a\n")
	name := "\x01" + start + "\x02" + start
	head := commitIn(t, dir, name, "x\n")
	if c, p, err := ChangedPath(t.Context(), os.Environ(), dir, WorkRepository{Commit: start}, head); c != head || p != name || err != nil {
		t.Errorf("got %q, %q, %v, want %s, %q", c, p, err, head, name)
	}
}

// TestChangedPathStopsOnACommitWithNoParent is a merge that brings in a history of its own
// root commit, which has no parent to diff against: an error.
func TestChangedPathStopsOnACommitWithNoParent(t *testing.T) {
	dir := emptyFolder(t)
	start := commitIn(t, dir, "a.txt", "a\n")
	id := []string{"-c", "user.name=t", "-c", "user.email=t@example.com"}
	root := run(t, dir, append(id, "commit-tree", run(t, dir, "rev-parse", start+"^{tree}"), "-m", "root")...)
	m := run(t, dir, append(id, "commit-tree", run(t, dir, "rev-parse", start+"^{tree}"), "-p", start, "-p", root, "-m", "m")...)
	if _, _, err := ChangedPath(t.Context(), os.Environ(), dir, WorkRepository{Commit: start}, m); err == nil || !strings.Contains(err.Error(), "has no parent") {
		t.Errorf("got %v, want an error on the commit with no parent", err)
	}
}

// TestMemberCloneReadsAMembersCheckout is a worktree of a repository with a remote and with
// settings that name programs: [SessionClone] stops on it, and MemberClone clones its head and
// starts none of the programs.
func TestMemberCloneReadsAMembersCheckout(t *testing.T) {
	origin := emptyFolder(t)
	start := commitIn(t, origin, "a.txt", "a\n")
	top := t.TempDir()
	repository, folder, ran := filepath.Join(top, "repository"), filepath.Join(top, "worktree"), filepath.Join(top, "ran")
	run(t, top, "clone", "--quiet", "file://"+origin, repository)
	run(t, repository, "worktree", "add", "--quiet", "-b", "work", folder)
	head := commitIn(t, folder, "b.txt", "b\n")
	program := filepath.Join(top, "program")
	if err := os.WriteFile(program, []byte("#!/bin/sh\ntouch '"+ran+"'\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"core.fsmonitor", "core.sshCommand", "uploadpack.packObjectsHook"} {
		run(t, repository, "config", key, program)
	}
	r := WorkRepository{Path: "acme/shop", Dir: ".", Commit: start, Start: start}
	if err := SessionClone(t.Context(), os.Environ(), folder, filepath.Join(top, "no"), r); err == nil {
		t.Error("SessionClone takes a member's checkout")
	}
	clone := filepath.Join(top, "clone")
	if err := MemberClone(t.Context(), os.Environ(), folder, clone, r); err != nil {
		t.Fatal(err)
	}
	if got := run(t, clone, "rev-parse", "HEAD"); got != head {
		t.Errorf("HEAD of the clone is %s, want %s", got, head)
	}
	if _, err := os.Stat(ran); !os.IsNotExist(err) {
		t.Errorf("git ran a program of the checkout: %v", err)
	}
}
