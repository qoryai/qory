package preparation

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/qoryai/integrations/contracts"

	"github.com/qoryai/qory/internal/again"
	"github.com/qoryai/qory/internal/proxygit"
)

// graph writes a git fast-import stream: commits with marks, so that a test builds a long
// history in one git call.
type graph struct {
	stream strings.Builder
	marks  int
}

// commit adds a commit on branch with parents, by their marks, the first one first, which sets
// the files of files on the first parent's tree, and returns its mark.
func (g *graph) commit(branch string, files map[string]string, parents ...int) int {
	g.marks++
	fmt.Fprintf(&g.stream, "commit refs/heads/%s\nmark :%d\ncommitter Example <example@example.com> %d +0000\n", branch, g.marks, 1700000000+g.marks)
	message := fmt.Sprintf("commit %d", g.marks)
	fmt.Fprintf(&g.stream, "data %d\n%s\n", len(message), message)
	for i, p := range parents {
		word := "merge"
		if i == 0 {
			word = "from"
		}
		fmt.Fprintf(&g.stream, "%s :%d\n", word, p)
	}
	for _, name := range slices.Sorted(func(yield func(string) bool) {
		for k := range files {
			if !yield(k) {
				return
			}
		}
	}) {
		fmt.Fprintf(&g.stream, "M 100644 inline %s\ndata %d\n%s\n", name, len(files[name]), files[name])
	}
	g.stream.WriteString("\n")
	return g.marks
}

// delete adds a commit on branch above parent that removes path, and returns its mark.
func (g *graph) delete(branch, path string, parent int) int {
	g.marks++
	fmt.Fprintf(&g.stream, "commit refs/heads/%s\nmark :%d\ncommitter Example <example@example.com> %d +0000\n", branch, g.marks, 1700000000+g.marks)
	message := fmt.Sprintf("commit %d", g.marks)
	fmt.Fprintf(&g.stream, "data %d\n%s\nfrom :%d\nD %s\n\n", len(message), message, parent, path)
	return g.marks
}

// raw adds a commit on branch above parent with the fast-import file commands ops, and returns
// its mark.
func (g *graph) raw(branch string, parent int, ops string) int {
	g.marks++
	fmt.Fprintf(&g.stream, "commit refs/heads/%s\nmark :%d\ncommitter Example <example@example.com> %d +0000\n", branch, g.marks, 1700000000+g.marks)
	message := fmt.Sprintf("commit %d", g.marks)
	fmt.Fprintf(&g.stream, "data %d\n%s\nfrom :%d\n%s\n", len(message), message, parent, ops)
	return g.marks
}

// chain adds n commits on branch above parent, each setting file to its count, and returns the
// mark of the last one.
func (g *graph) chain(branch string, parent, n int, file string) int {
	for i := range n {
		parent = g.commit(branch, map[string]string{file: fmt.Sprintf("%d\n", i)}, parent)
	}
	return parent
}

// mergeRemote makes acme/shop.git under a new folder from the commits that build adds, with main
// as its default branch, points the fetches at it, and returns the folder and the commit id of
// each mark.
func mergeRemote(t *testing.T, build func(g *graph)) (string, func(int) string) {
	t.Helper()
	needGit(t)
	// The history repository of MergeBase goes in TMPDIR.
	t.Setenv("TMPDIR", t.TempDir())
	var g graph
	build(&g)
	base := t.TempDir()
	bare := filepath.Join(base, "acme", "shop.git")
	if err := os.MkdirAll(bare, 0o755); err != nil {
		t.Fatal(err)
	}
	run(t, bare, "init", "--quiet", "--bare", "-b", "main")
	marks := filepath.Join(t.TempDir(), "marks")
	cmd := exec.Command("git", "fast-import", "--quiet", "--export-marks="+marks)
	cmd.Dir = bare
	cmd.Stdin = strings.NewReader(g.stream.String())
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git fast-import: %v\n%s", err, out)
	}
	run(t, bare, "config", "http.receivepack", "true")
	setBase(t, base)
	ids := map[int]string{}
	for line := range strings.Lines(contentOf(t, marks)) {
		var mark int
		var id string
		if _, err := fmt.Sscanf(line, ":%d %s", &mark, &id); err == nil {
			ids[mark] = id
		}
	}
	return base, func(mark int) string { return ids[mark] }
}

// mergeCheckout fetches acme/shop at version, depth one, and checks out the work branch at
// draft, which the remote has as qory/wi_1.
func mergeCheckout(t *testing.T, version, draft string) (string, *WorkBranch) {
	t.Helper()
	dir := emptyFolder(t)
	b := fetchBranchAt(t, dir, "acme/shop", version, versionOf("acme/shop", draft))
	if _, err := switchTo(dir, b); err != nil {
		t.Fatal(err)
	}
	if got := b.Repositories[0].DefaultBranch; got != "main" {
		t.Fatalf("the default branch is %q, want main", got)
	}
	t.Cleanup(b.RemoveMergeHistory)
	return dir, b
}

// mergeBase is [MergeBase] of b in dir through [testProxy].
func mergeBase(dir string, b *WorkBranch) (MergeResult, error) {
	return MergeBase(context.Background(), dir, os.Environ(), b, testProxy)
}

// withMerge sets the hook of [Push] to [MergeBase], which keeps its result in got.
func withMerge(b *WorkBranch, got *MergeResult) {
	b.Merge = func(ctx context.Context, dir string, base []string, read proxygit.Proxy) error {
		var err error
		*got, err = MergeBase(ctx, dir, base, b, read)
		return err
	}
}

// state is HEAD, the status and the files of the index of the checkout at dir, to compare
// before and after a step that must change nothing.
func state(t *testing.T, dir string) string {
	t.Helper()
	return run(t, dir, "rev-parse", "HEAD") + "\n" + run(t, dir, "status", "--porcelain") + "\n" + run(t, dir, "ls-files", "-s")
}

// forked is a base branch and a draft that left it at fork: main has a commit that changes
// base.txt and a-base.txt, and the draft one that changes draft.txt, plus conflict.txt on both
// when conflict is true, and two commits at the forge's main below the fork.
func forked(t *testing.T, conflict bool) (dir string, b *WorkBranch, draft, tip string) {
	t.Helper()
	_, id := mergeRemote(t, func(g *graph) {
		root := g.commit("main", map[string]string{"conflict.txt": "same\n", "base.txt": "0\n", "a-base.txt": "0\n"})
		fork := g.commit("main", map[string]string{"first.txt": "1\n"}, root)
		mainSide := map[string]string{"base.txt": "1\n", "a-base.txt": "1\n"}
		draftSide := map[string]string{"draft.txt": "1\n"}
		if conflict {
			mainSide["conflict.txt"] = "main\n"
			draftSide["conflict.txt"] = "draft\n"
		}
		g.commit("main", mainSide, fork)
		g.commit("qory/wi_1", draftSide, fork)
	})
	dir, b = mergeCheckout(t, id(2), id(4))
	return dir, b, id(4), id(3)
}

// TestABaseInTheHistoryIsCurrent is a draft that has the head of main: no merge commit, and the
// base version is main's head.
func TestABaseInTheHistoryIsCurrent(t *testing.T) {
	_, id := mergeRemote(t, func(g *graph) {
		root := g.commit("main", map[string]string{"a.txt": "0\n"})
		g.commit("qory/wi_1", map[string]string{"b.txt": "1\n"}, root)
	})
	dir, b := mergeCheckout(t, id(1), id(2))
	before := state(t, dir)
	got, err := mergeBase(dir, b)
	if err != nil {
		t.Fatal(err)
	}
	if want := (MergeResult{State: MergeCurrent, BaseVersion: id(1), DraftVersion: id(2)}); !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v, want %+v", got, want)
	}
	if after := state(t, dir); after != before {
		t.Errorf("the checkout changed:\n%s\nwant\n%s", after, before)
	}
}

// TestABaseThatMovedIsMerged is a merge with no conflict: HEAD is a merge commit of the draft
// and main's head, with both changes, the branch base moves to main's head, and no merge-start
// commit is recorded.
func TestABaseThatMovedIsMerged(t *testing.T) {
	dir, b, draft, tip := forked(t, false)
	got, err := mergeBase(dir, b)
	if err != nil {
		t.Fatal(err)
	}
	if want := (MergeResult{State: MergeMerged, BaseVersion: tip, DraftVersion: draft}); !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v, want %+v", got, want)
	}
	if parents := run(t, dir, "show", "--no-patch", "--format=%P", "HEAD"); parents != draft+" "+tip {
		t.Errorf("the parents of HEAD are %s, want %s %s", parents, draft, tip)
	}
	if contentOf(t, filepath.Join(dir, "base.txt")) != "1\n" || contentOf(t, filepath.Join(dir, "draft.txt")) != "1\n" {
		t.Error("the merge does not have both changes")
	}
	if b.Base == nil || b.Base.Commit != tip || b.Base.Tree != run(t, dir, "rev-parse", tip+"^{tree}") {
		t.Errorf("the branch base is %+v, want main's head %s", b.Base, tip)
	}
	if run(t, dir, "status", "--porcelain") != "" || b.MergeStart() != "" {
		t.Errorf("the merge left changes or a merge start %q", b.MergeStart())
	}
}

// TestAConflictStaysInProgress is a merge with conflicts: HEAD stays at the draft, MERGE_HEAD is
// main's head, and the merge-start commit, at its ref, has both as parents and the conflict
// markers in its tree.
func TestAConflictStaysInProgress(t *testing.T) {
	dir, b, draft, tip := forked(t, true)
	got, err := mergeBase(dir, b)
	if err != nil {
		t.Fatal(err)
	}
	if want := (MergeResult{State: MergeConflicted, BaseVersion: tip, DraftVersion: draft, Conflicts: []string{"conflict.txt"}}); !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v, want %+v", got, want)
	}
	if head := run(t, dir, "rev-parse", "HEAD"); head != draft {
		t.Errorf("HEAD is %s, want the draft %s", head, draft)
	}
	if mergeHead, err := readMergeHead(dir); mergeHead != tip || err != nil {
		t.Errorf("MERGE_HEAD is %q, %v, want %s", mergeHead, err, tip)
	}
	start := b.MergeStart()
	if !CommitID(start) || run(t, dir, "rev-parse", MergeStartRef) != start {
		t.Fatalf("the merge start is %q, and its ref is not at it", start)
	}
	if parents := run(t, dir, "show", "--no-patch", "--format=%P", start); parents != draft+" "+tip {
		t.Errorf("the parents of the merge start are %s", parents)
	}
	if file := run(t, dir, "show", start+":conflict.txt"); !strings.Contains(file, "<<<<<<<") || !strings.Contains(file, "main") || !strings.Contains(file, "draft") {
		t.Errorf("the merge start has no conflict markers:\n%s", file)
	}
	if b.Base == nil || b.Base.Commit == tip {
		t.Errorf("a conflict moved the branch base to %+v", b.Base)
	}
}

// trap is the history in which a merge from a history that is not deep enough is wrong with no
// conflict: the draft took f.txt back to 0 right above the true merge base, twenty commits down,
// while main keeps it at 1; both merged the side commit s near their heads, so a shallow history
// finds s as the merge base first, and then s and the true base, whose own merge base is three
// hundred commits down main. Six hundred commits lie below that.
func trap(t *testing.T) (dir string, b *WorkBranch, draft, tip string) {
	t.Helper()
	var baseMark, d, m int
	_, id := mergeRemote(t, func(g *graph) {
		deep := g.chain("main", g.commit("main", map[string]string{"deep.txt": "start\n"}), 600, "deep.txt")
		o := g.commit("main", map[string]string{"f.txt": "0\n"}, deep)
		side := g.commit("side", map[string]string{"s.txt": "1\n"}, o)
		baseMark = g.commit("main", map[string]string{"f.txt": "1\n"}, g.chain("main", o, 300, "m.txt"))
		d = g.chain("qory/wi_1", g.commit("qory/wi_1", map[string]string{"f.txt": "0\n"}, baseMark), 20, "d.txt")
		// fast-import takes a merge's tree from its first parent, so each merge sets s.txt.
		merged := map[string]string{"s.txt": "1\n"}
		d = g.commit("qory/wi_1", map[string]string{"top.txt": "top\n"}, g.commit("qory/wi_1", merged, d, side))
		m = g.commit("main", map[string]string{"t.txt": "2\n"}, g.commit("main", map[string]string{"t.txt": "1\n"}, baseMark))
		m = g.commit("main", map[string]string{"t.txt": "3\n"}, g.commit("main", merged, m, side))
	})
	dir, b = mergeCheckout(t, id(baseMark), id(d))
	return dir, b, id(d), id(m)
}

// fullMerge is the tree of git merge-tree of draft and tip in a full clone of acme/shop.
func fullMerge(t *testing.T, draft, tip string) string {
	t.Helper()
	full := t.TempDir()
	run(t, full, "clone", "--quiet", "--bare", "--", baseURL+"/acme/shop.git", ".")
	out := run(t, full, "-c", "protocol.file.allow=always", "merge-tree", "--write-tree", draft, tip)
	return strings.Fields(out)[0]
}

// TestADepthOneCheckoutMergesAsAFullClone is the trap in a checkout fetched at depth one: the
// merge is the full clone's, with f.txt at the draft's 0, two merge bases among the way, and
// the checkout stays shallow, with the six hundred commits below unfetched.
func TestADepthOneCheckoutMergesAsAFullClone(t *testing.T) {
	dir, b, draft, tip := trap(t)
	if run(t, dir, "rev-parse", "--is-shallow-repository") != "true" {
		t.Fatal("the test needs a shallow checkout")
	}
	got, err := mergeBase(dir, b)
	if err != nil {
		t.Fatal(err)
	}
	if got.State != MergeMerged {
		t.Fatalf("got %+v, want merged", got)
	}
	if tree, want := run(t, dir, "rev-parse", "HEAD^{tree}"), fullMerge(t, draft, tip); tree != want {
		t.Errorf("the merge has tree %s, want the full clone's %s", tree, want)
	}
	if f := contentOf(t, filepath.Join(dir, "f.txt")); f != "0\n" {
		t.Errorf("f.txt is %q, want the draft's 0", f)
	}
	if run(t, dir, "rev-parse", "--is-shallow-repository") != "true" {
		t.Error("the merge fetched the whole history")
	}
}

// TestAHistoryWithNoCommonCommitChangesNothing is a draft with no commit in common with main:
// the full history has no merge base, so the merge stops with repository_check_failed, and the
// checkout is as before.
func TestAHistoryWithNoCommonCommitChangesNothing(t *testing.T) {
	var tip, draft int
	_, id := mergeRemote(t, func(g *graph) {
		tip = g.chain("main", g.commit("main", map[string]string{"a.txt": "0\n"}), 20, "a.txt")
		draft = g.chain("qory/wi_1", g.commit("qory/wi_1", map[string]string{"b.txt": "0\n"}), 20, "b.txt")
	})
	dir, b := mergeCheckout(t, id(tip), id(draft))
	before := state(t, dir)
	_, err := mergeBase(dir, b)
	var me *mergeError
	if !errors.As(err, &me) || me.EndCode() != contracts.EndCodeRepositoryCheckFailed || err.Error() != fmt.Sprintf(textMergeNoCommon, "main", "acme/shop") {
		t.Fatalf("got %v, want the refusal for no common commit", err)
	}
	if after := state(t, dir); after != before || b.MergeStart() != "" {
		t.Errorf("the checkout changed:\n%s\nwant\n%s", after, before)
	}
}

// TestAForgeTooShallowChangesNothing is a forge whose own history is shallow, above the merge
// base: a deeper fetch adds no commit, so the merge stops with repository_check_failed, and the
// checkout is as before.
func TestAForgeTooShallowChangesNothing(t *testing.T) {
	var tip, draft int
	base, id := mergeRemote(t, func(g *graph) {
		fork := g.chain("main", g.commit("main", map[string]string{"a.txt": "0\n"}), 5, "a.txt")
		tip = g.chain("main", fork, 20, "m.txt")
		draft = g.chain("qory/wi_1", fork, 20, "d.txt")
	})
	full := filepath.Join(base, "acme", "shop.git")
	shallow := filepath.Join(base, "acme", "shallow.git")
	run(t, base, "clone", "--quiet", "--bare", "--depth=10", "--no-single-branch", "file://"+filepath.ToSlash(full), shallow)
	run(t, shallow, "config", "http.receivepack", "true")
	if err := os.RemoveAll(full); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(shallow, full); err != nil {
		t.Fatal(err)
	}
	dir, b := mergeCheckout(t, id(tip), id(draft))
	before := state(t, dir)
	_, err := mergeBase(dir, b)
	var me *mergeError
	if !errors.As(err, &me) || me.EndCode() != contracts.EndCodeRepositoryCheckFailed || err.Error() != fmt.Sprintf(textMergeShallow, "main", "acme/shop") {
		t.Fatalf("got %v, want the refusal for a history that is not deep enough", err)
	}
	if after := state(t, dir); after != before {
		t.Errorf("the checkout changed:\n%s\nwant\n%s", after, before)
	}
}

// TestAMergeUnlikeTheWorkedOutOneIsUndone is a checkout whose .git/info/attributes, which an
// agent can write, merges conflict.txt by union: git merge there makes no conflict, unlike the
// history repository, so the merge is undone and stops with repository_check_failed.
func TestAMergeUnlikeTheWorkedOutOneIsUndone(t *testing.T) {
	dir, b, _, _ := forked(t, true)
	write(t, filepath.Join(dir, ".git", "info", "attributes"), "* merge=union\n")
	before := state(t, dir)
	_, err := mergeBase(dir, b)
	var me *mergeError
	if !errors.As(err, &me) || me.EndCode() != contracts.EndCodeRepositoryCheckFailed || err.Error() != fmt.Sprintf(textMergeDiffers, "main", "acme/shop") {
		t.Fatalf("got %v, want the refusal for a merge unlike the worked-out one", err)
	}
	if after := state(t, dir); after != before {
		t.Errorf("the checkout changed:\n%s\nwant\n%s", after, before)
	}
	if got, _ := readMergeHead(dir); got != "" || b.MergeStart() != "" {
		t.Errorf("a merge stayed in progress: %q, %q", got, b.MergeStart())
	}
}

// TestAbortEndsOnlyQorysMerge is the abort of a merge with conflicts: the checkout is back at
// the draft with no change, the merge start and its ref are gone, and a second abort does
// nothing. A MERGE_HEAD that is not the base version is not aborted.
func TestAbortEndsOnlyQorysMerge(t *testing.T) {
	dir, b, draft, _ := forked(t, true)
	if _, err := mergeBase(dir, b); err != nil {
		t.Fatal(err)
	}
	abort := func() error { return AbortMerge(context.Background(), dir, os.Environ(), b) }
	planted := run(t, dir, "rev-parse", "HEAD~1")
	write(t, filepath.Join(dir, ".git", "MERGE_HEAD"), planted+"\n")
	if err := abort(); err != nil {
		t.Fatal(err)
	}
	if got, _ := readMergeHead(dir); got != planted || b.MergeStart() == "" {
		t.Fatalf("a MERGE_HEAD that qory did not write was aborted: %q", got)
	}
	write(t, filepath.Join(dir, ".git", "MERGE_HEAD"), b.Repositories[0].conflict.base+"\n")
	if err := abort(); err != nil {
		t.Fatal(err)
	}
	if got, _ := readMergeHead(dir); got != "" {
		t.Errorf("MERGE_HEAD is still %s", got)
	}
	if head, status := run(t, dir, "rev-parse", "HEAD"), run(t, dir, "status", "--porcelain"); head != draft || status != "" {
		t.Errorf("HEAD %s, status %q, want the draft %s and no change", head, status, draft)
	}
	if b.MergeStart() != "" || b.UnfinishedMergeCommits() != nil || gitRuns(dir, "rev-parse", "--verify", "--quiet", MergeStartRef) == nil {
		t.Error("the merge start stayed")
	}
	if err := abort(); err != nil {
		t.Errorf("a second abort: %v", err)
	}
}

// TestAPushMergesAfterTheCheckAndLeavesTheBaseOut is a session's push with the merge hook: the
// check sees the session's commit alone, the merge commit is what lands, and the version's
// commits are the session's commit and the merge commit, with none of main.
func TestAPushMergesAfterTheCheckAndLeavesTheBaseOut(t *testing.T) {
	dir, b, draft, tip := forked(t, false)
	write(t, filepath.Join(dir, "session.txt"), "left\n")
	var checked []Repository
	var result MergeResult
	withMerge(b, &result)
	p, _, err := pushChecked(dir, b, true, func(v []Repository) error { checked = v; return nil })
	if err != nil {
		t.Fatal(err)
	}
	head := run(t, dir, "rev-parse", "HEAD")
	session := run(t, dir, "rev-parse", "HEAD^1")
	if result.State != MergeMerged || result.DraftVersion != session || session == draft {
		t.Fatalf("the merge %+v is not of the session's commit %s", result, session)
	}
	if len(checked) != 1 || checked[0].Commit != session || len(checked[0].Commits) != 1 {
		t.Errorf("the check saw %+v, want the session's commit %s alone", checked, session)
	}
	if p == nil || len(p.Repositories) != 1 || p.Repositories[0].Commit != head {
		t.Fatalf("the push returned %+v, want the merge commit %s", p, head)
	}
	var commits []string
	for _, c := range p.Repositories[0].Commits {
		commits = append(commits, c.Commit)
	}
	if !slices.Equal(commits, []string{session, head}) {
		t.Errorf("the run's commits are %v, want %s and %s, with none of main's %s", commits, session, head, tip)
	}
	if remote := run(t, filepath.Join(strings.TrimPrefix(baseURL, "file://"), "acme", "shop.git"), "rev-parse", testRef); remote != head {
		t.Errorf("the branch at the forge is %s, want %s", remote, head)
	}
}

// conflicted is [forked] with conflicts after a push with the merge hook and no session commit:
// the merge is in progress.
func conflicted(t *testing.T) (dir string, b *WorkBranch, tip string) {
	t.Helper()
	dir, b, _, tip = forked(t, true)
	var result MergeResult
	withMerge(b, &result)
	if _, _, err := pushOf(dir, b); err != nil || result.State != MergeConflicted {
		t.Fatalf("%+v, %v", result, err)
	}
	return dir, b, tip
}

// TestAResolutionIsCommittedWithTwoParents is the session after a conflict that resolved the
// file and left it: the commit has the session's start and the base version as parents, also
// when the resolution keeps the draft's file as it was, and the run's commits leave main out.
func TestAResolutionIsCommittedWithTwoParents(t *testing.T) {
	for _, resolution := range []string{"both\n", "draft\n"} {
		dir, b, tip := conflicted(t)
		start := b.Repositories[0].Commit
		write(t, filepath.Join(dir, "conflict.txt"), resolution)
		var again MergeResult
		withMerge(b, &again)
		p, _, err := pushOf(dir, b)
		if err != nil {
			t.Fatalf("%q: %v", resolution, err)
		}
		if again.State != MergeCurrent {
			t.Errorf("%q: the merge after the resolution is %+v, want current", resolution, again)
		}
		head := run(t, dir, "rev-parse", "HEAD")
		if parents := run(t, dir, "show", "--no-patch", "--format=%P", head); parents != start+" "+tip {
			t.Errorf("%q: the parents are %s, want %s %s", resolution, parents, start, tip)
		}
		if p == nil || len(p.Repositories[0].Commits) == 0 || p.Repositories[0].Commits[len(p.Repositories[0].Commits)-1].Commit != head {
			t.Fatalf("%q: the push returned %+v", resolution, p)
		}
		if b.Base == nil || b.Base.Commit != tip || b.Base.Tree != run(t, dir, "rev-parse", tip+"^{tree}") {
			t.Errorf("%q: the branch base is %+v, want main's head %s, which the resolution merged", resolution, b.Base, tip)
		}
		for _, c := range p.Repositories[0].Commits {
			if c.Commit == tip {
				t.Errorf("%q: the run's commits have main's %s", resolution, tip)
			}
		}
	}
}

// TestAPlantedMergeHeadIsRefused is the session after a conflict that left MERGE_HEAD at
// another commit: the commit is refused, and nothing is pushed.
func TestAPlantedMergeHeadIsRefused(t *testing.T) {
	dir, b, tip := conflicted(t)
	planted := run(t, dir, "rev-parse", "HEAD~1")
	write(t, filepath.Join(dir, ".git", "MERGE_HEAD"), planted+"\n")
	write(t, filepath.Join(dir, "conflict.txt"), "both\n")
	b.Merge = nil
	head := run(t, dir, "rev-parse", "HEAD")
	_, _, err := pushOf(dir, b)
	want := fmt.Sprintf(textMergeHeadOther, shortCommit(planted), shortCommit(tip))
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("got %v, want %q", err, want)
	}
	if got := run(t, dir, "rev-parse", "HEAD"); got != head {
		t.Errorf("HEAD moved to %s", got)
	}
}

// resolvedAfterConflict is [conflicted] with the session after it: it resolved conflict.txt and
// committed with git commit, so the commit has MERGE_HEAD as its second parent. It returns the
// clone of the scope check, the repository as the check gets it, and the head.
func resolvedAfterConflict(t *testing.T, moveRef bool) (dir, clone string, r WorkRepository, head string) {
	t.Helper()
	dir, b, _ := conflicted(t)
	write(t, filepath.Join(dir, "conflict.txt"), "both\n")
	run(t, dir, "add", "conflict.txt")
	run(t, dir, "commit", "--quiet", "--no-edit")
	head = run(t, dir, "rev-parse", "HEAD")
	if moveRef {
		// The agent moves the ref to its own commit, whose diff from itself is empty.
		run(t, dir, "update-ref", MergeStartRef, head)
	}
	r = b.Repositories[0]
	clone = filepath.Join(t.TempDir(), "clone")
	if err := ScopeClone(context.Background(), os.Environ(), dir, clone, r, head); err != nil {
		t.Fatal(err)
	}
	return dir, clone, r, head
}

// TestTheScopeAfterAConflictCountsFromTheMergeStart is the session that resolved a conflict:
// its merge counts by its change from the merge start, conflict.txt, and not by the base's
// change, a-base.txt, which comes first by name.
func TestTheScopeAfterAConflictCountsFromTheMergeStart(t *testing.T) {
	_, clone, r, head := resolvedAfterConflict(t, false)
	c, p, err := ChangedPath(context.Background(), os.Environ(), clone, r, head)
	if c != head || p != "conflict.txt" || err != nil {
		t.Errorf("got %s %q %v, want %s conflict.txt", c, p, err, head)
	}
}

// TestAMovedMergeStartRefIsIgnored is the agent that moved the merge-start ref to its own
// commit: the clone has the ref at the commit that qory recorded, and the scope counts from it
// in the clone and in the checkout alike.
func TestAMovedMergeStartRefIsIgnored(t *testing.T) {
	dir, clone, r, head := resolvedAfterConflict(t, true)
	if got := run(t, clone, "rev-parse", MergeStartRef); got != r.conflict.start {
		t.Errorf("the clone's ref is at %s, want the recorded %s", got, r.conflict.start)
	}
	for _, at := range []string{clone, dir} {
		c, p, err := ChangedPath(context.Background(), os.Environ(), at, r, head)
		if c != head || p != "conflict.txt" || err != nil {
			t.Errorf("%s: got %s %q %v, want %s conflict.txt", at, c, p, err, head)
		}
	}
}

// TestAForgeThatDoesNotAnswerChangesNothing is a base branch that the read cannot reach: the
// merge stops with forge_unreachable, and the checkout is as before. A target with no default
// branch has no base to merge: no state, and no error.
func TestAForgeThatDoesNotAnswerChangesNothing(t *testing.T) {
	dir, b, _, _ := forked(t, false)
	before := state(t, dir)
	if err := os.RemoveAll(filepath.Join(strings.TrimPrefix(baseURL, "file://"), "acme", "shop.git")); err != nil {
		t.Fatal(err)
	}
	_, err := mergeBase(dir, b)
	var me *mergeError
	if !errors.As(err, &me) || me.EndCode() != contracts.EndCodeForgeUnreachable {
		t.Fatalf("got %v, want a stop with forge_unreachable", err)
	}
	lines := strings.Split(err.Error(), "\n")
	if !strings.HasPrefix(err.Error(), fmt.Sprintf(textMergeRead, "main", "acme/shop", "")) || len(lines) != 2 || strings.HasSuffix(lines[1], ": ") {
		t.Errorf("the text is %q, want textMergeRead with git's last line after the cause", err)
	}
	if after := state(t, dir); after != before {
		t.Errorf("the checkout changed:\n%s\nwant\n%s", after, before)
	}
	b.Repositories[0].DefaultBranch = ""
	if got, err := mergeBase(dir, b); !reflect.DeepEqual(got, MergeResult{}) || err != nil {
		t.Errorf("with no default branch: %+v, %v", got, err)
	}
}

// TestASecondMergeTakesTheNewBaseHead is two sessions' pushes with the merge hook on the trap:
// after the first merge, main gets a commit at the forge, and the second merge takes it into
// the history of the first, with the full clone's tree, and the checkout stays shallow.
func TestASecondMergeTakesTheNewBaseHead(t *testing.T) {
	dir, b, _, _ := trap(t)
	var got MergeResult
	withMerge(b, &got)
	write(t, filepath.Join(dir, "session1.txt"), "1\n")
	if _, _, err := pushOf(dir, b); err != nil || got.State != MergeMerged {
		t.Fatalf("the first push: %+v, %v", got, err)
	}
	work := t.TempDir()
	run(t, work, "clone", "--quiet", "--branch", "main", "--", baseURL+"/acme/shop.git", ".")
	write(t, filepath.Join(work, "later.txt"), "later\n")
	run(t, work, "add", "-A")
	run(t, work, "commit", "--quiet", "-m", "later")
	run(t, work, "push", "--quiet", "origin", "main")
	tip := run(t, work, "rev-parse", "HEAD")
	write(t, filepath.Join(dir, "session2.txt"), "2\n")
	if _, _, err := pushOf(dir, b); err != nil || got.State != MergeMerged || got.BaseVersion != tip {
		t.Fatalf("the second push: %+v, %v, want merged with %s", got, err, tip)
	}
	if tree, want := run(t, dir, "rev-parse", "HEAD^{tree}"), fullMerge(t, run(t, dir, "rev-parse", "HEAD^1"), tip); tree != want {
		t.Errorf("the second merge has tree %s, want the full clone's %s", tree, want)
	}
	if contentOf(t, filepath.Join(dir, "f.txt")) != "0\n" || contentOf(t, filepath.Join(dir, "later.txt")) != "later\n" {
		t.Error("the second merge lost a change")
	}
	if run(t, dir, "rev-parse", "--is-shallow-repository") != "true" {
		t.Error("the merges fetched the whole history")
	}
}

// mergeStop is the *mergeError of err with code, or a failed test.
func mergeStop(t *testing.T, err error, code contracts.EndCode) *mergeError {
	t.Helper()
	var me *mergeError
	if !errors.As(err, &me) || me.EndCode() != code {
		t.Fatalf("got %v, want a stop with %s", err, code)
	}
	return me
}

// TestARecordedResolutionIsNotReused is a checkout with a .git/rr-cache that holds a resolution
// of the conflict, which an agent can leave: git reuses none, so conflict.txt keeps the conflict
// markers of the merge.
func TestARecordedResolutionIsNotReused(t *testing.T) {
	dir, b, draft, tip := forked(t, true)
	other := t.TempDir()
	run(t, other, "clone", "--quiet", "--", baseURL+"/acme/shop.git", ".")
	run(t, other, "config", "rerere.enabled", "true")
	run(t, other, "checkout", "--quiet", "-b", "w", draft)
	if gitRuns(other, "merge", "--quiet", "--no-edit", tip) == nil {
		t.Fatal("the merge has no conflict")
	}
	write(t, filepath.Join(other, "conflict.txt"), "recorded\n")
	run(t, other, "add", "conflict.txt")
	run(t, other, "commit", "--quiet", "--no-edit")
	run(t, "/", "-c", "core.hooksPath=/dev/null", "-C", other, "rerere", "status")
	if err := os.CopyFS(filepath.Join(dir, ".git", "rr-cache"), os.DirFS(filepath.Join(other, ".git", "rr-cache"))); err != nil {
		t.Fatal(err)
	}
	if got, err := mergeBase(dir, b); err != nil || got.State != MergeConflicted {
		t.Fatalf("%+v, %v", got, err)
	}
	if file := contentOf(t, filepath.Join(dir, "conflict.txt")); !strings.Contains(file, "<<<<<<<") {
		t.Errorf("conflict.txt is %q, want the conflict markers", file)
	}
}

// TestAMergeDriverOfTheTreeMergesAlike is a union merge driver in the committed .gitattributes:
// the history repository and the working folder take it from the draft's tree alike, so the
// merge has no conflict and keeps both lines.
func TestAMergeDriverOfTheTreeMergesAlike(t *testing.T) {
	var tip, draft int
	_, id := mergeRemote(t, func(g *graph) {
		root := g.commit("main", map[string]string{".gitattributes": "notes.txt merge=union\n", "notes.txt": "start\n"})
		tip = g.commit("main", map[string]string{"notes.txt": "start\nmain\n"}, root)
		draft = g.commit("qory/wi_1", map[string]string{"notes.txt": "start\ndraft\n"}, root)
	})
	dir, b := mergeCheckout(t, id(1), id(draft))
	if got, err := mergeBase(dir, b); err != nil || got.State != MergeMerged {
		t.Fatalf("%+v, %v", got, err)
	}
	if file := contentOf(t, filepath.Join(dir, "notes.txt")); !strings.Contains(file, "main") || !strings.Contains(file, "draft") {
		t.Errorf("notes.txt is %q, want both lines", file)
	}
	if parents := run(t, dir, "show", "--no-patch", "--format=%P", "HEAD"); parents != id(draft)+" "+id(tip) {
		t.Errorf("HEAD has the parents %s, want the draft and main's head", parents)
	}
}

// TestAMergeInProgressStops is a merge that qory did not start in the working folder: the merge
// stops, and the checkout is as before.
func TestAMergeInProgressStops(t *testing.T) {
	dir, b, _, _ := forked(t, false)
	write(t, filepath.Join(dir, ".git", "MERGE_HEAD"), run(t, dir, "rev-parse", "HEAD")+"\n")
	before := state(t, dir)
	_, err := mergeBase(dir, b)
	if me := mergeStop(t, err, contracts.EndCodeRepositoryCheckFailed); me.Error() != fmt.Sprintf(textMergeOpen, "main", "acme/shop") {
		t.Errorf("got %q", me)
	}
	if after := state(t, dir); after != before {
		t.Errorf("the checkout changed:\n%s\nwant\n%s", after, before)
	}
}

// TestAnAbortAfterAFailedCheckSaysSo is an abort whose check of the working folder fails: no
// abort runs, the merge stays, and the text says so.
func TestAnAbortAfterAFailedCheckSaysSo(t *testing.T) {
	dir, b, _, tip := forked(t, true)
	if _, err := mergeBase(dir, b); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(dir, ".git", "commondir"), "/elsewhere\n")
	err := AbortMerge(context.Background(), dir, os.Environ(), b)
	if me := mergeStop(t, err, contracts.EndCodeRepositoryCheckFailed); !strings.HasPrefix(me.Error(), fmt.Sprintf(textAbortUnsafe, "main", "acme/shop", "")) {
		t.Errorf("got %q", me)
	}
	if got, _ := readMergeHead(dir); got != tip {
		t.Errorf("MERGE_HEAD is %q, want the merge still in progress", got)
	}
}

// TestTheScopeAfterAnAbortSkipsTheBaseVersion is a session after an aborted merge: its clone
// lacks the base version that the run tried, which the scope leaves out with no error.
func TestTheScopeAfterAnAbortSkipsTheBaseVersion(t *testing.T) {
	dir, b, _, _ := forked(t, true)
	if _, err := mergeBase(dir, b); err != nil {
		t.Fatal(err)
	}
	if err := AbortMerge(context.Background(), dir, os.Environ(), b); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(dir, "later.txt"), "later\n")
	run(t, dir, "add", "later.txt")
	run(t, dir, "commit", "--quiet", "-m", "later")
	head := run(t, dir, "rev-parse", "HEAD")
	clone := filepath.Join(t.TempDir(), "clone")
	r := b.Repositories[0]
	if err := ScopeClone(context.Background(), os.Environ(), dir, clone, r, head); err != nil {
		t.Fatal(err)
	}
	if c, p, err := ChangedPath(context.Background(), os.Environ(), clone, r, head); c != head || p != "later.txt" || err != nil {
		t.Errorf("got %s %q %v, want %s later.txt", c, p, err, head)
	}
}

// TestARootMergeBaseMerges is a draft and main that meet at the root commit, with no parent:
// the merge is the full clone's.
func TestARootMergeBaseMerges(t *testing.T) {
	var tip, draft int
	_, id := mergeRemote(t, func(g *graph) {
		root := g.commit("main", map[string]string{"a.txt": "0\n"})
		tip = g.chain("main", root, 12, "m.txt")
		draft = g.chain("qory/wi_1", root, 12, "d.txt")
	})
	dir, b := mergeCheckout(t, id(tip), id(draft))
	if got, err := mergeBase(dir, b); err != nil || got.State != MergeMerged {
		t.Fatalf("%+v, %v", got, err)
	}
	if tree, want := run(t, dir, "rev-parse", "HEAD^{tree}"), fullMerge(t, id(draft), id(tip)); tree != want {
		t.Errorf("the merge has tree %s, want the full clone's %s", tree, want)
	}
}

// TestAnAgentsShallowFileDoesNotChangeTheMerge is the trap after a first merge, with a line
// that the agent added to .git/shallow, which cuts the draft's history: the second merge is
// still the full clone's.
func TestAnAgentsShallowFileDoesNotChangeTheMerge(t *testing.T) {
	dir, b, _, tip := trap(t)
	var got MergeResult
	withMerge(b, &got)
	if _, _, err := pushOf(dir, b); err != nil || got.State != MergeCurrent && got.State != MergeMerged {
		t.Fatalf("the first push: %+v, %v", got, err)
	}
	cut := run(t, dir, "rev-parse", "HEAD^1~5")
	shallow := filepath.Join(dir, ".git", "shallow")
	write(t, shallow, contentOf(t, shallow)+cut+"\n")
	write(t, filepath.Join(dir, "session2.txt"), "2\n")
	if _, _, err := pushOf(dir, b); err != nil || got.State != MergeCurrent {
		t.Fatalf("the second push: %+v, %v", got, err)
	}
	work := t.TempDir()
	run(t, work, "clone", "--quiet", "--branch", "main", "--", baseURL+"/acme/shop.git", ".")
	write(t, filepath.Join(work, "later.txt"), "later\n")
	run(t, work, "add", "-A")
	run(t, work, "commit", "--quiet", "-m", "later")
	run(t, work, "push", "--quiet", "origin", "main")
	tip = run(t, work, "rev-parse", "HEAD")
	write(t, shallow, contentOf(t, shallow)+cut+"\n")
	write(t, filepath.Join(dir, "session3.txt"), "3\n")
	if _, _, err := pushOf(dir, b); err != nil || got.State != MergeMerged {
		t.Fatalf("the third push: %+v, %v", got, err)
	}
	if tree, want := run(t, dir, "rev-parse", "HEAD^{tree}"), fullMerge(t, run(t, dir, "rev-parse", "HEAD^1"), tip); tree != want {
		t.Errorf("the merge has tree %s, want the full clone's %s", tree, want)
	}
}

// TestAMergeHeadAfterTheResolutionIsNotRead is a session after the one that committed the
// resolution, which left MERGE_HEAD at the base version again: qory's merge is over, so the
// commit has one parent.
func TestAMergeHeadAfterTheResolutionIsNotRead(t *testing.T) {
	dir, b, tip := conflicted(t)
	write(t, filepath.Join(dir, "conflict.txt"), "both\n")
	if _, _, err := pushOf(dir, b); err != nil {
		t.Fatal(err)
	}
	b.Merge = nil
	write(t, filepath.Join(dir, ".git", "MERGE_HEAD"), tip+"\n")
	write(t, filepath.Join(dir, "later.txt"), "later\n")
	if _, _, err := pushOf(dir, b); err != nil {
		t.Fatal(err)
	}
	if parents := strings.Fields(run(t, dir, "show", "--no-patch", "--format=%P", "HEAD")); len(parents) != 1 {
		t.Errorf("the commit has the parents %v, want one", parents)
	}
}

// TestACommitThatTheForgeLostIsNoReadFailure is a draft commit that the forge no longer has:
// the fetch of the history ends with repository_check_failed, not forge_unreachable.
func TestACommitThatTheForgeLostIsNoReadFailure(t *testing.T) {
	dir, b, _, _ := forked(t, false)
	bare := filepath.Join(strings.TrimPrefix(baseURL, "file://"), "acme", "shop.git")
	run(t, bare, "update-ref", "-d", "refs/heads/"+testRef)
	run(t, bare, "reflog", "expire", "--expire=now", "--all")
	run(t, bare, "gc", "--quiet", "--prune=now")
	before := state(t, dir)
	_, err := mergeBase(dir, b)
	if me := mergeStop(t, err, contracts.EndCodeRepositoryCheckFailed); !strings.HasPrefix(me.Error(), fmt.Sprintf(textMergeFailed, "main", "acme/shop", "")) {
		t.Errorf("got %q", me)
	}
	if after := state(t, dir); after != before {
		t.Errorf("the checkout changed")
	}
}

// TestAMergeAfterAFailedCheckSaysSo is a working folder whose check fails before the merge: the
// text says to start again in a new working folder, and the checkout is as before.
func TestAMergeAfterAFailedCheckSaysSo(t *testing.T) {
	dir, b, _, _ := forked(t, false)
	before := state(t, dir)
	planted := filepath.Join(dir, ".git", "commondir")
	write(t, planted, "/elsewhere\n")
	_, err := mergeBase(dir, b)
	if me := mergeStop(t, err, contracts.EndCodeRepositoryCheckFailed); !strings.HasPrefix(me.Error(), fmt.Sprintf(textMergeUnsafe, "main", "acme/shop", "")) {
		t.Errorf("got %q", me)
	}
	if err := os.Remove(planted); err != nil {
		t.Fatal(err)
	}
	if after := state(t, dir); after != before {
		t.Errorf("the checkout changed")
	}
}

// loseObject makes the forge's acme/shop.git lose the object id: its packs are unpacked into
// loose objects, and the file of id goes. A fetch that needs the object then fails at the forge.
func loseObject(t *testing.T, id string) {
	t.Helper()
	bare := filepath.Join(strings.TrimPrefix(baseURL, "file://"), "acme", "shop.git")
	packs, err := filepath.Glob(filepath.Join(bare, "objects", "pack", "*.pack"))
	if err != nil {
		t.Fatal(err)
	}
	aside := t.TempDir()
	for _, pack := range packs {
		moved := filepath.Join(aside, filepath.Base(pack))
		if err := os.Rename(pack, moved); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(strings.TrimSuffix(pack, ".pack")+".idx", strings.TrimSuffix(moved, ".pack")+".idx"); err != nil {
			t.Fatal(err)
		}
		in, err := os.Open(moved)
		if err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command("git", "unpack-objects", "-q")
		cmd.Dir, cmd.Stdin = bare, in
		out, err := cmd.CombinedOutput()
		in.Close()
		if err != nil {
			t.Fatalf("git unpack-objects: %v\n%s", err, out)
		}
	}
	if err := os.Remove(filepath.Join(bare, "objects", id[:2], id[2:])); err != nil {
		t.Fatal(err)
	}
}

// TestAFailedMergePushesTheSessionsCommit is the trap with a forge that lost a commit of main
// below its head, so the deepen of the merge's history fails: the session's commit is pushed
// all the same, and the push ends with the merge's forge_unreachable.
func TestAFailedMergePushesTheSessionsCommit(t *testing.T) {
	defer func(d time.Duration) { again.Limit = d }(again.Limit)
	again.Limit = 0
	dir, b, draft, tip := trap(t)
	bare := filepath.Join(strings.TrimPrefix(baseURL, "file://"), "acme", "shop.git")
	loseObject(t, run(t, bare, "rev-parse", tip+"~3"))
	write(t, filepath.Join(dir, "session.txt"), "s\n")
	var got MergeResult
	withMerge(b, &got)
	p, _, err := pushOf(dir, b)
	me := mergeStop(t, err, contracts.EndCodeForgeUnreachable)
	if !strings.HasPrefix(me.Error(), fmt.Sprintf(textMergeRead, "main", "acme/shop", "")) {
		t.Errorf("got %q", me)
	}
	head := run(t, dir, "rev-parse", "HEAD")
	if parent := run(t, dir, "rev-parse", "HEAD^"); parent != draft {
		t.Fatalf("HEAD's parent is %s, want the draft %s", parent, draft)
	}
	if at := run(t, bare, "rev-parse", "refs/heads/"+testRef); at != head {
		t.Errorf("the forge's branch is at %s, want the session's commit %s", at, head)
	}
	if p == nil || b.CommitOf(b.system, "acme/shop") != head || b.Repositories[0].Commit != head {
		t.Errorf("the push returned %+v, and the version has %s, want %s", p, b.CommitOf(b.system, "acme/shop"), head)
	}
}

// qoryFork is a base branch that changes .qory/conf.txt after the fork, and conflict.txt too
// when conflict is true, with a draft that changes draft.txt, and conflict.txt when conflict
// is true.
func qoryFork(t *testing.T, conflict bool) (dir string, b *WorkBranch, tip string) {
	t.Helper()
	var main, draft int
	_, id := mergeRemote(t, func(g *graph) {
		root := g.commit("main", map[string]string{"conflict.txt": "same\n", ".qory/conf.txt": "old\n"})
		fork := g.commit("main", map[string]string{"first.txt": "1\n"}, root)
		mainSide := map[string]string{".qory/conf.txt": "new\n"}
		draftSide := map[string]string{"draft.txt": "d\n"}
		if conflict {
			mainSide["conflict.txt"] = "main\n"
			draftSide["conflict.txt"] = "draft\n"
		}
		main = g.commit("main", mainSide, fork)
		draft = g.commit("qory/wi_1", draftSide, fork)
	})
	dir, b = mergeCheckout(t, id(2), id(draft))
	return dir, b, id(main)
}

// laterRun checks out the work branch at its forge head in a new working folder, for a later
// run of the work item from the target version at, as Apiary gives the branch base.
func laterRun(t *testing.T, at string) error {
	t.Helper()
	bare := filepath.Join(strings.TrimPrefix(baseURL, "file://"), "acme", "shop.git")
	dir := emptyFolder(t)
	b := fetchBranchAt(t, dir, "acme/shop", at, versionOf("acme/shop", run(t, bare, "rev-parse", "refs/heads/"+testRef)))
	_, err := switchTo(dir, b)
	return err
}

// TestACleanQoryChangeOfTheBaseIsMerged is a base branch that changed .qory: the clean merge
// takes it, and a later run from the branch base that the merge moved starts.
func TestACleanQoryChangeOfTheBaseIsMerged(t *testing.T) {
	dir, b, tip := qoryFork(t, false)
	write(t, filepath.Join(dir, "session.txt"), "s\n")
	var got MergeResult
	withMerge(b, &got)
	if _, _, err := pushOf(dir, b); err != nil || got.State != MergeMerged {
		t.Fatalf("%+v, %v", got, err)
	}
	if conf := run(t, dir, "show", "HEAD:.qory/conf.txt"); conf != "new" {
		t.Errorf(".qory/conf.txt is %q, want main's new", conf)
	}
	if b.Base == nil || b.Base.Commit != tip {
		t.Fatalf("the branch base is %+v, want %s", b.Base, tip)
	}
	if err := laterRun(t, b.Base.Commit); err != nil {
		t.Errorf("a later run: %v", err)
	}
}

// TestAResolutionTakesTheBasesQory is a conflict outside .qory, with a base that changed .qory
// too: the resolution takes main's .qory from the merge-start commit, not the agent's change
// to it, and a later run from the branch base starts.
func TestAResolutionTakesTheBasesQory(t *testing.T) {
	dir, b, tip := qoryFork(t, true)
	var got MergeResult
	withMerge(b, &got)
	if _, _, err := pushOf(dir, b); err != nil || got.State != MergeConflicted {
		t.Fatalf("%+v, %v", got, err)
	}
	write(t, filepath.Join(dir, "conflict.txt"), "both\n")
	write(t, filepath.Join(dir, ".qory", "conf.txt"), "agent\n")
	if _, _, err := pushOf(dir, b); err != nil || got.State != MergeCurrent {
		t.Fatalf("%+v, %v", got, err)
	}
	if parents := run(t, dir, "show", "--no-patch", "--format=%P", "HEAD"); !strings.HasSuffix(parents, " "+tip) {
		t.Fatalf("HEAD has the parents %s, want main's head second", parents)
	}
	if conf := run(t, dir, "show", "HEAD:.qory/conf.txt"); conf != "new" {
		t.Errorf(".qory/conf.txt is %q, want main's new", conf)
	}
	if err := laterRun(t, b.Base.Commit); err != nil {
		t.Errorf("a later run: %v", err)
	}
}

// TestAnAgentsQoryChangeStaysOut is a session that changed .qory in a run whose merge took
// main's .qory: the commit keeps main's.
func TestAnAgentsQoryChangeStaysOut(t *testing.T) {
	dir, b, _ := qoryFork(t, false)
	var got MergeResult
	withMerge(b, &got)
	if _, _, err := pushOf(dir, b); err != nil || got.State != MergeMerged {
		t.Fatalf("%+v, %v", got, err)
	}
	write(t, filepath.Join(dir, ".qory", "conf.txt"), "agent\n")
	run(t, dir, "add", "-f", ".qory/conf.txt")
	run(t, dir, "commit", "--quiet", "-m", "the agent")
	write(t, filepath.Join(dir, "later.txt"), "later\n")
	if _, _, err := pushOf(dir, b); err != nil {
		t.Fatal(err)
	}
	if conf := run(t, dir, "show", "HEAD:.qory/conf.txt"); conf != "new" {
		t.Errorf(".qory/conf.txt is %q, want main's new", conf)
	}
}

// TestAConflictInQoryIsRefused is a draft and a base that change the same line of .qory: the
// merge stops with its own fix, and the checkout is as before.
func TestAConflictInQoryIsRefused(t *testing.T) {
	var draft, other int
	_, id := mergeRemote(t, func(g *graph) {
		root := g.commit("main", map[string]string{".qory/conf.txt": "old\n"})
		fork := g.commit("main", map[string]string{"first.txt": "1\n"}, root)
		g.commit("main", map[string]string{".qory/conf.txt": "main\n"}, fork)
		draft = g.commit("qory/wi_1", map[string]string{".qory/conf.txt": "draft\n"}, fork)
		other = g.commit("other", map[string]string{".qory/conf.txt": "draft\n"}, fork)
	})
	dir, b := mergeCheckout(t, id(other), id(draft))
	before := state(t, dir)
	_, err := mergeBase(dir, b)
	if me := mergeStop(t, err, contracts.EndCodeRepositoryCheckFailed); me.Error() != fmt.Sprintf(textMergeQory, "main", "acme/shop") {
		t.Errorf("got %q", me)
	}
	if after := state(t, dir); after != before {
		t.Errorf("the checkout changed:\n%s\nwant\n%s", after, before)
	}
}

// setupFork is a base branch that changes lines.txt, lock.txt, gone.txt and adds made.txt after
// the fork, and a checkout of the draft where the setup changed the last line of lines.txt and
// all of lock.txt, removed gone.txt, and made made.txt, all recorded, with a session's file.
func setupFork(t *testing.T) (dir string, b *WorkBranch, tip string) {
	t.Helper()
	return setupForkWith(t, false)
}

// setupForkWith is [setupFork], with conflict.txt changed on both sides when conflict is true.
func setupForkWith(t *testing.T, conflict bool) (dir string, b *WorkBranch, tip string) {
	t.Helper()
	var main, draft int
	_, id := mergeRemote(t, func(g *graph) {
		root := g.commit("main", map[string]string{"lines.txt": "1\n2\n3\n4\n5\n", "lock.txt": "0\n", "gone.txt": "0\n", "conflict.txt": "same\n"})
		fork := g.commit("main", map[string]string{"first.txt": "1\n"}, root)
		mainSide := map[string]string{"lines.txt": "main\n2\n3\n4\n5\n", "lock.txt": "main\n", "gone.txt": "main\n", "made.txt": "main\n"}
		draftSide := map[string]string{"draft.txt": "d\n"}
		if conflict {
			mainSide["conflict.txt"] = "main\n"
			draftSide["conflict.txt"] = "draft\n"
		}
		main = g.commit("main", mainSide, fork)
		draft = g.commit("qory/wi_1", draftSide, fork)
	})
	dir, b = mergeCheckout(t, id(2), id(draft))
	write(t, filepath.Join(dir, "lines.txt"), "1\n2\n3\n4\nsetup\n")
	write(t, filepath.Join(dir, "lock.txt"), "setup\n")
	write(t, filepath.Join(dir, "made.txt"), "setup\n")
	if err := os.Remove(filepath.Join(dir, "gone.txt")); err != nil {
		t.Fatal(err)
	}
	recorded := map[string]string{}
	for _, path := range []string{"lines.txt", "lock.txt", "made.txt", "gone.txt"} {
		d, err := entryDigest(dir, path)
		if err != nil {
			t.Fatal(err)
		}
		recorded[path] = d
	}
	b.setupChanges = map[string]map[string]string{b.Repositories[0].Dir: recorded}
	write(t, filepath.Join(dir, "session.txt"), "s\n")
	return dir, b, id(main)
}

// TestTheSetupsFilesAreSetAsideForTheMerge is a merge of a base that changes the files that
// the setup changed: the merge takes the base's files. A setup file goes back merged with them
// where it merges, lines.txt, and as the setup left it where it conflicts, lock.txt and
// made.txt; gone.txt, which the setup removed, keeps the merge's file. No later push commits
// them.
func TestTheSetupsFilesAreSetAsideForTheMerge(t *testing.T) {
	dir, b, tip := setupFork(t)
	var got MergeResult
	withMerge(b, &got)
	if _, _, err := pushOf(dir, b); err != nil || got.State != MergeMerged {
		t.Fatalf("%+v, %v", got, err)
	}
	for path, want := range map[string]string{"lines.txt": "main\n2\n3\n4\n5", "lock.txt": "main", "gone.txt": "main", "made.txt": "main", "session.txt": "s"} {
		if committed := run(t, dir, "show", "HEAD:"+path); committed != want {
			t.Errorf("the merge has %s %q, want %q", path, committed, want)
		}
	}
	if parents := run(t, dir, "show", "--no-patch", "--format=%P", "HEAD"); !strings.HasSuffix(parents, " "+tip) {
		t.Fatalf("HEAD has the parents %s, want main's head second", parents)
	}
	for path, want := range map[string]string{"lines.txt": "main\n2\n3\n4\nsetup\n", "lock.txt": "setup\n", "gone.txt": "main\n", "made.txt": "setup\n"} {
		if file := contentOf(t, filepath.Join(dir, path)); file != want {
			t.Errorf("%s is %q, want %q", path, file, want)
		}
	}
	head := run(t, dir, "rev-parse", "HEAD")
	if _, _, err := pushOf(dir, b); err != nil {
		t.Fatal(err)
	}
	if now := run(t, dir, "rev-parse", "HEAD"); now != head {
		t.Errorf("a later push committed %s", run(t, dir, "show", "--stat", "--format=", "HEAD"))
	}
}

// TestASetupFileGoesBackAfterAFailedMerge is a merge that git refuses, for a file in the way
// that the setup did not record: the merge is undone, and the setup's files are as the setup
// left them.
func TestASetupFileGoesBackAfterAFailedMerge(t *testing.T) {
	dir, b, _ := setupFork(t)
	delete(b.setupChanges[b.Repositories[0].Dir], "made.txt")
	before := map[string]string{}
	for _, path := range []string{"lines.txt", "lock.txt", "made.txt"} {
		before[path] = contentOf(t, filepath.Join(dir, path))
	}
	status := run(t, dir, "status", "--porcelain")
	_, err := mergeBase(dir, b)
	mergeStop(t, err, contracts.EndCodeRepositoryCheckFailed)
	for path, want := range before {
		if file := contentOf(t, filepath.Join(dir, path)); file != want {
			t.Errorf("%s is %q, want the setup's %q", path, file, want)
		}
	}
	if _, err := os.Lstat(filepath.Join(dir, "gone.txt")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("gone.txt is back: %v", err)
	}
	if now := run(t, dir, "status", "--porcelain"); now != status {
		t.Errorf("the status is %q, want %q", now, status)
	}
}

// TestASessionThatLeavesTheMarkersChangesNothing is a merge with a conflict, then a session
// that leaves conflict.txt as qory wrote it: the index has git's conflict, the commit of the
// unfinished resolution changes nothing from the merge-start commit, and the merge stays open.
// A session that edits the file, the markers kept, changes it.
func TestASessionThatLeavesTheMarkersChangesNothing(t *testing.T) {
	for _, edit := range []bool{false, true} {
		t.Run(fmt.Sprintf("edited %v", edit), func(t *testing.T) {
			dir, b, tip := conflicted(t)
			draft := run(t, dir, "rev-parse", "HEAD")
			if unmerged := run(t, dir, "ls-files", "-u", "--", "conflict.txt"); unmerged == "" {
				t.Fatal("the index has no conflict in conflict.txt")
			}
			if edit {
				write(t, filepath.Join(dir, "conflict.txt"), contentOf(t, filepath.Join(dir, "conflict.txt"))+"edit\n")
			}
			var got MergeResult
			withMerge(b, &got)
			if _, _, err := pushOf(dir, b); err != nil || got.State != MergeConflicted {
				t.Fatalf("%+v, %v", got, err)
			}
			kept := run(t, dir, "rev-parse", "HEAD")
			if parents := run(t, dir, "show", "--no-patch", "--format=%P", kept); parents != draft || !slices.Equal(b.UnfinishedMergeCommits(), []string{kept}) {
				t.Fatalf("HEAD has the parents %s, unfinished %v; want %s, %s", parents, b.UnfinishedMergeCommits(), draft, kept)
			}
			if merging, _ := readMergeHead(dir); merging != tip || !b.MergeOpen() {
				t.Errorf("MERGE_HEAD is %q, open %v; want %s, open", merging, b.MergeOpen(), tip)
			}
			r := b.Repositories[0]
			r.Commit = draft
			want := ""
			if edit {
				want = "conflict.txt"
			}
			if c, p, err := ChangedPath(context.Background(), os.Environ(), dir, r, kept); p != want || err != nil || (want == "") != (c == "") {
				t.Errorf("got %s %q %v, want %q", c, p, err, want)
			}
		})
	}
}

// TestAConflictOfALinkAndOfARemovalStartsAsTheMergeStart is a merge whose conflicts are in a
// link that both sides changed and in a file that the base removed and the draft changed: the
// merge-start commit has the draft's link and file, which git merge leaves too. They have no
// markers, so a session that leaves them ends the merge, and the merge changes nothing from
// that commit.
func TestAConflictOfALinkAndOfARemovalStartsAsTheMergeStart(t *testing.T) {
	_, id := mergeRemote(t, func(g *graph) {
		root := g.commit("main", map[string]string{"dm": "0\n"})
		fork := g.raw("main", root, "M 120000 inline l\ndata 1\na\n")
		g.raw("main", fork, "D dm\nM 120000 inline l\ndata 1\nm\n")
		g.raw("qory/wi_1", fork, "M 100644 inline dm\ndata 2\nd\nM 120000 inline l\ndata 1\nb\n")
	})
	dir, b := mergeCheckout(t, id(2), id(4))
	draft := run(t, dir, "rev-parse", "HEAD")
	var got MergeResult
	withMerge(b, &got)
	if _, _, err := pushOf(dir, b); err != nil || got.State != MergeConflicted {
		t.Fatalf("%+v, %v", got, err)
	}
	if paths := b.ConflictedPaths(); !slices.Equal(paths, []string{"dm", "l"}) {
		t.Fatalf("the conflicts are in %v, want dm and l", paths)
	}
	if target, err := os.Readlink(filepath.Join(dir, "l")); err != nil || target != "b" {
		t.Errorf("l links to %q (%v), want b", target, err)
	}
	if file := contentOf(t, filepath.Join(dir, "dm")); file != "d\n" {
		t.Errorf("dm is %q, want d", file)
	}
	if _, _, err := pushOf(dir, b); err != nil || got.State != MergeCurrent {
		t.Fatalf("%+v, %v", got, err)
	}
	r := b.Repositories[0]
	r.Commit = draft
	if c, p, err := ChangedPath(context.Background(), os.Environ(), dir, r, run(t, dir, "rev-parse", "HEAD")); p != "" || err != nil {
		t.Errorf("got %s %q %v, want no change", c, p, err)
	}
}

// TestAConflictInAPathWithAColonStartsAsTheMergeStart is a conflict in :c.txt, a name that git
// would read as pathspec magic: the file is the merge-start commit's, with its labels.
func TestAConflictInAPathWithAColonStartsAsTheMergeStart(t *testing.T) {
	_, id := mergeRemote(t, func(g *graph) {
		root := g.commit("main", map[string]string{":c.txt": "same\n"})
		fork := g.commit("main", map[string]string{"first.txt": "1\n"}, root)
		g.commit("main", map[string]string{":c.txt": "main\n"}, fork)
		g.commit("qory/wi_1", map[string]string{":c.txt": "draft\n"}, fork)
	})
	dir, b := mergeCheckout(t, id(2), id(4))
	var got MergeResult
	withMerge(b, &got)
	if _, _, err := pushOf(dir, b); err != nil || got.State != MergeConflicted {
		t.Fatalf("%+v, %v", got, err)
	}
	if file, want := contentOf(t, filepath.Join(dir, ":c.txt")), run(t, dir, "show", b.MergeStart()+"::c.txt")+"\n"; file != want {
		t.Errorf(":c.txt is %q, want the merge start's %q", file, want)
	}
}

// TestALinkWithAConflictTakesTheMergeStartsTarget is the write of the merge-start commit's
// files over a link with a conflict that points elsewhere: the link points where the commit's
// does. git merge leaves the same link as the commit, so the link is changed here first.
func TestALinkWithAConflictTakesTheMergeStartsTarget(t *testing.T) {
	_, id := mergeRemote(t, func(g *graph) {
		root := g.commit("main", map[string]string{"first.txt": "0\n"})
		fork := g.raw("main", root, "M 120000 inline l\ndata 1\na\n")
		g.raw("main", fork, "M 120000 inline l\ndata 1\nm\n")
		g.raw("qory/wi_1", fork, "M 120000 inline l\ndata 1\nb\n")
	})
	dir, b := mergeCheckout(t, id(2), id(4))
	var got MergeResult
	withMerge(b, &got)
	if _, _, err := pushOf(dir, b); err != nil || got.State != MergeConflicted {
		t.Fatalf("%+v, %v", got, err)
	}
	link := filepath.Join(dir, "l")
	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("elsewhere", link); err != nil {
		t.Fatal(err)
	}
	h := &mergeHistory{read: stepGit(noRemote, ""), dir: b.Repositories[0].mergeHistory}
	if err := startFiles(context.Background(), h, dir, b.MergeStart(), []string{"l"}); err != nil {
		t.Fatal(err)
	}
	if target, err := os.Readlink(link); err != nil || target != "b" {
		t.Errorf("l links to %q (%v), want the merge start's b", target, err)
	}
}

// TestAConflictInAPathLikeAStageIsUnfinished is a conflict in 2:x, a name that git would read
// as stage 2 of x in the index, left with the markers: the session's commit is an unfinished
// resolution, and the merge stays open.
func TestAConflictInAPathLikeAStageIsUnfinished(t *testing.T) {
	_, id := mergeRemote(t, func(g *graph) {
		root := g.commit("main", map[string]string{"2:x": "same\n"})
		fork := g.commit("main", map[string]string{"first.txt": "1\n"}, root)
		g.commit("main", map[string]string{"2:x": "main\n"}, fork)
		g.commit("qory/wi_1", map[string]string{"2:x": "draft\n"}, fork)
	})
	dir, b := mergeCheckout(t, id(2), id(4))
	draft := run(t, dir, "rev-parse", "HEAD")
	var got MergeResult
	withMerge(b, &got)
	if _, _, err := pushOf(dir, b); err != nil || got.State != MergeConflicted {
		t.Fatalf("%+v, %v", got, err)
	}
	write(t, filepath.Join(dir, "z.txt"), "z\n")
	if _, _, err := pushOf(dir, b); err != nil || got.State != MergeConflicted {
		t.Fatalf("%+v, %v", got, err)
	}
	if parents := run(t, dir, "show", "--no-patch", "--format=%P", "HEAD"); parents != draft || !b.MergeOpen() {
		t.Errorf("HEAD has the parents %s, open %v; want %s alone, open", parents, b.MergeOpen(), draft)
	}
}

// TestAConflictedPathThatTheMergeStartDoesNotHaveKeepsGitsFile is the write of the merge-start
// commit's files for a path that the commit does not have: the file that git merge wrote stays.
func TestAConflictedPathThatTheMergeStartDoesNotHaveKeepsGitsFile(t *testing.T) {
	dir, b, _ := conflicted(t)
	write(t, filepath.Join(dir, "absent.txt"), "git's\n")
	h := &mergeHistory{read: stepGit(noRemote, ""), dir: b.Repositories[0].mergeHistory}
	if err := startFiles(context.Background(), h, dir, b.MergeStart(), []string{"absent.txt"}); err != nil {
		t.Fatal(err)
	}
	if file := contentOf(t, filepath.Join(dir, "absent.txt")); file != "git's\n" {
		t.Errorf("absent.txt is %q, want git's", file)
	}
}

// TestAResolutionWithTheMarkersIsNotTheMerge is a session that left conflict.txt with the
// markers that qory wrote, the merge-start commit's: its work is committed with one parent and pushed, the merge
// stays open and is conflicted again, and the scope leaves the base's changes out. The next
// session's resolution is the merge, with that commit as its first parent.
func TestAResolutionWithTheMarkersIsNotTheMerge(t *testing.T) {
	dir, b, tip := conflicted(t)
	if file, want := contentOf(t, filepath.Join(dir, "conflict.txt")), run(t, dir, "show", b.MergeStart()+":conflict.txt")+"\n"; file != want {
		t.Fatalf("conflict.txt is %q, want the merge start's %q", file, want)
	}
	start := b.Repositories[0].Commit
	if b.MergeStart() == "" || b.UnfinishedMergeCommits() != nil {
		t.Fatalf("before the session: merge start %q, unfinished %v, want a start and none", b.MergeStart(), b.UnfinishedMergeCommits())
	}
	write(t, filepath.Join(dir, "z.txt"), "z\n")
	var got MergeResult
	withMerge(b, &got)
	if _, _, err := pushOf(dir, b); err != nil || got.State != MergeConflicted || got.BaseVersion != tip {
		t.Fatalf("%+v, %v", got, err)
	}
	kept := run(t, dir, "rev-parse", "HEAD")
	if parents := run(t, dir, "show", "--no-patch", "--format=%P", "HEAD"); parents != start {
		t.Errorf("HEAD has the parents %s, want %s alone", parents, start)
	}
	if got := b.UnfinishedMergeCommits(); !slices.Equal(got, []string{kept}) {
		t.Errorf("the unfinished merge commits are %v, want %s", got, kept)
	}
	if merging, _ := readMergeHead(dir); merging != tip || !b.Repositories[0].conflict.open {
		t.Errorf("MERGE_HEAD is %q, open %v, want %s and open", merging, b.Repositories[0].conflict.open, tip)
	}
	bare := filepath.Join(strings.TrimPrefix(baseURL, "file://"), "acme", "shop.git")
	if at := run(t, bare, "rev-parse", "refs/heads/"+testRef); at != kept {
		t.Errorf("the forge's branch is at %s, want %s", at, kept)
	}
	r := b.Repositories[0]
	r.Commit = start
	if c, p, err := ChangedPath(context.Background(), os.Environ(), dir, r, kept); c != kept || p != "z.txt" || err != nil {
		t.Errorf("got %s %q %v, want %s z.txt", c, p, err, kept)
	}
	write(t, filepath.Join(dir, "conflict.txt"), "both\n")
	if _, _, err := pushOf(dir, b); err != nil || got.State != MergeCurrent {
		t.Fatalf("%+v, %v", got, err)
	}
	if parents := run(t, dir, "show", "--no-patch", "--format=%P", "HEAD"); parents != kept+" "+tip {
		t.Errorf("HEAD has the parents %s, want %s %s", parents, kept, tip)
	}
	// The scope still counts kept from the merge start, so the list stays with it.
	if got := b.UnfinishedMergeCommits(); b.MergeStart() == "" || !slices.Equal(got, []string{kept}) {
		t.Errorf("after the merge closed: merge start %q, unfinished %v, want a start and %s", b.MergeStart(), got, kept)
	}
	r = b.Repositories[0]
	r.Commit = kept
	head := run(t, dir, "rev-parse", "HEAD")
	if c, p, err := ChangedPath(context.Background(), os.Environ(), dir, r, head); c != head || p != "conflict.txt" || err != nil {
		t.Errorf("got %s %q %v, want %s conflict.txt", c, p, err, head)
	}
}

// TestUnfinishedReadsTheHunksWithNoLabel is the check of a resolution against the markers of
// the merge-start commit, whose labels differ from git merge's.
func TestUnfinishedReadsTheHunksWithNoLabel(t *testing.T) {
	start := "a\n<<<<<<< 1111\nours\n=======\ntheirs\n>>>>>>> 2222\nb\n"
	for file, want := range map[string]bool{
		"a\n<<<<<<< HEAD\nours\n=======\ntheirs\n>>>>>>> 2222\nb\n": true,
		"<<<<<<<\nours\n=======\ntheirs\n>>>>>>>\n":                 true,
		"a\nours\ntheirs\nb\n":                                      false,
		"a\n<<<<<<< HEAD\nours\n=======\nother\n>>>>>>> 2222\nb\n":  false,
		"<<<<<<<< HEAD\nours\n=======\ntheirs\n>>>>>>>> 2222\n":     false,
	} {
		hunks := conflictHunks(start)
		lines := "\n" + strings.Join(withoutLabels(file), "\n") + "\n"
		left := false
		for _, hunk := range hunks {
			left = left || strings.Contains(lines, "\n"+hunk+"\n")
		}
		if left != want {
			t.Errorf("%q: unfinished %v, want %v", file, left, want)
		}
	}
}

// TestASessionsOwnMergeWithTheMarkersIsNotTheMerge is a session that committed the merge
// itself with the conflict markers in it: qory makes its work one commit with one parent, the
// merge stays open and is conflicted again. A later commit of the session that removed the
// markers gets a merge with both parents, and a resolution with no markers stays as it is.
func TestASessionsOwnMergeWithTheMarkersIsNotTheMerge(t *testing.T) {
	for _, after := range []string{"", "both\n", "clean"} {
		t.Run(strings.TrimSpace(after), func(t *testing.T) {
			dir, b, tip := conflicted(t)
			start := run(t, dir, "rev-parse", "HEAD")
			if after == "clean" {
				write(t, filepath.Join(dir, "conflict.txt"), "both\n")
			}
			run(t, dir, "add", "-A")
			run(t, dir, "commit", "--quiet", "--no-edit")
			own := run(t, dir, "rev-parse", "HEAD")
			if after == "both\n" {
				write(t, filepath.Join(dir, "conflict.txt"), after)
				run(t, dir, "commit", "--quiet", "-am", "fixed")
			}
			var got MergeResult
			withMerge(b, &got)
			if _, _, err := pushOf(dir, b); err != nil {
				t.Fatal(err)
			}
			parents := run(t, dir, "show", "--no-patch", "--format=%P", "HEAD")
			merging, _ := readMergeHead(dir)
			switch after {
			case "":
				if parents != start || merging != tip || got.State != MergeConflicted || !b.Repositories[0].conflict.open {
					t.Errorf("parents %s, MERGE_HEAD %q, %+v, want %s alone, %s and conflicted", parents, merging, got, start, tip)
				}
			case "both\n":
				if parents != start+" "+tip || merging != "" || got.State != MergeCurrent || run(t, dir, "show", "HEAD:conflict.txt") != "both" {
					t.Errorf("parents %s, MERGE_HEAD %q, %+v, want %s %s and current", parents, merging, got, start, tip)
				}
			default:
				if head := run(t, dir, "rev-parse", "HEAD"); head != own || got.State != MergeCurrent {
					t.Errorf("HEAD is %s, %+v, want the session's merge %s and current", head, got, own)
				}
			}
		})
	}
}

// TestAnOwnMergeAfterAnUnfinishedOneBuildsOnIt is a session that left the markers, then one
// that committed the merge itself with the markers: its commit has the first one's commit as
// its parent, the head of the conflict that the first push moved.
func TestAnOwnMergeAfterAnUnfinishedOneBuildsOnIt(t *testing.T) {
	dir, b, tip := conflicted(t)
	var got MergeResult
	withMerge(b, &got)
	write(t, filepath.Join(dir, "z.txt"), "z\n")
	if _, _, err := pushOf(dir, b); err != nil || got.State != MergeConflicted {
		t.Fatalf("%+v, %v", got, err)
	}
	kept := run(t, dir, "rev-parse", "HEAD")
	write(t, filepath.Join(dir, "y.txt"), "y\n")
	run(t, dir, "add", "-A")
	run(t, dir, "commit", "--quiet", "-m", "the session's merge")
	if parents := strings.Fields(run(t, dir, "show", "--no-patch", "--format=%P", "HEAD")); len(parents) != 2 {
		t.Fatalf("the session's commit has the parents %v, want a merge", parents)
	}
	if _, _, err := pushOf(dir, b); err != nil || got.State != MergeConflicted {
		t.Fatalf("%+v, %v", got, err)
	}
	if parents := run(t, dir, "show", "--no-patch", "--format=%P", "HEAD"); parents != kept {
		t.Errorf("HEAD has the parents %s, want %s", parents, kept)
	}
	if merging, _ := readMergeHead(dir); merging != tip {
		t.Errorf("MERGE_HEAD is %q, want %s", merging, tip)
	}
}

// TestAMergeThatIsNotUndoneSaysSo is a merge unlike the worked-out one whose undo fails: the
// text says to start in a new working folder, with the undo's error on its own line.
func TestAMergeThatIsNotUndoneSaysSo(t *testing.T) {
	dir, b, _, _ := forked(t, true)
	write(t, filepath.Join(dir, ".git", "info", "attributes"), "* merge=union\n")
	was := undoMerge
	t.Cleanup(func() { undoMerge = was })
	undoMerge = func(context.Context, gitRunner, string, string) error { return errors.New("the undo failed") }
	_, err := mergeBase(dir, b)
	if me := mergeStop(t, err, contracts.EndCodeRepositoryCheckFailed); me.Error() != fmt.Sprintf(textMergeNotUndone, "main", "acme/shop", "the undo failed") {
		t.Errorf("got %q", me)
	}
}

// TestAnOwnMergeKeepsTheBasesQory is a session that committed its resolution of a conflict
// itself, with main's .qory that git merge left: qory makes no commit that takes it back.
func TestAnOwnMergeKeepsTheBasesQory(t *testing.T) {
	dir, b, _ := qoryFork(t, true)
	var got MergeResult
	withMerge(b, &got)
	if _, _, err := pushOf(dir, b); err != nil || got.State != MergeConflicted {
		t.Fatalf("%+v, %v", got, err)
	}
	write(t, filepath.Join(dir, "conflict.txt"), "both\n")
	run(t, dir, "add", "-A")
	run(t, dir, "commit", "--quiet", "--no-edit")
	own := run(t, dir, "rev-parse", "HEAD")
	if _, _, err := pushOf(dir, b); err != nil || got.State != MergeCurrent {
		t.Fatalf("%+v, %v", got, err)
	}
	if head, conf := run(t, dir, "rev-parse", "HEAD"), run(t, dir, "show", "HEAD:.qory/conf.txt"); head != own || conf != "new" {
		t.Errorf("HEAD is %s with .qory/conf.txt %q, want the session's merge %s with main's new", head, conf, own)
	}
}

// TestAnOwnMergeWithTheMarkersKeepsTheOldQory is a session that committed the merge itself
// with the markers, of a base that changed .qory: the one-parent commit keeps the work
// branch's .qory, so a later run from the branch base, which did not move, starts.
func TestAnOwnMergeWithTheMarkersKeepsTheOldQory(t *testing.T) {
	dir, b, _ := qoryFork(t, true)
	var got MergeResult
	withMerge(b, &got)
	if _, _, err := pushOf(dir, b); err != nil || got.State != MergeConflicted {
		t.Fatalf("%+v, %v", got, err)
	}
	start := run(t, dir, "rev-parse", "HEAD")
	run(t, dir, "add", "-A")
	run(t, dir, "commit", "--quiet", "--no-edit")
	if _, _, err := pushOf(dir, b); err != nil || got.State != MergeConflicted {
		t.Fatalf("%+v, %v", got, err)
	}
	if parents, conf := run(t, dir, "show", "--no-patch", "--format=%P", "HEAD"), run(t, dir, "show", "HEAD:.qory/conf.txt"); parents != start || conf != "old" {
		t.Errorf("HEAD has the parents %s and .qory/conf.txt %q, want %s alone and old", parents, conf, start)
	}
	if err := laterRun(t, b.Base.Commit); err != nil {
		t.Errorf("a later run: %v", err)
	}
}

// TestTheSetupsFilesGoBackAfterAConflict is a merge with a conflict of a base that changes the
// setup's files: they go back as after a clean merge, and the session's resolution, which
// ends the merge, has the base's version of each and commits none of the setup's.
func TestTheSetupsFilesGoBackAfterAConflict(t *testing.T) {
	dir, b, _ := setupForkWith(t, true)
	var got MergeResult
	withMerge(b, &got)
	if _, _, err := pushOf(dir, b); err != nil || got.State != MergeConflicted {
		t.Fatalf("%+v, %v", got, err)
	}
	for path, want := range map[string]string{"lines.txt": "main\n2\n3\n4\nsetup\n", "lock.txt": "setup\n", "made.txt": "setup\n"} {
		if file := contentOf(t, filepath.Join(dir, path)); file != want {
			t.Errorf("%s is %q, want %q", path, file, want)
		}
	}
	write(t, filepath.Join(dir, "conflict.txt"), "both\n")
	if _, _, err := pushOf(dir, b); err != nil || got.State != MergeCurrent {
		t.Fatalf("%+v, %v", got, err)
	}
	for path, want := range map[string]string{"lines.txt": "main\n2\n3\n4\n5", "lock.txt": "main", "made.txt": "main", "conflict.txt": "both"} {
		if committed := run(t, dir, "show", "HEAD:"+path); committed != want {
			t.Errorf("the merge has %s %q, want %q", path, committed, want)
		}
	}
	if file := contentOf(t, filepath.Join(dir, "lock.txt")); file != "setup\n" {
		t.Errorf("lock.txt is %q after the merge's commit, want the setup's", file)
	}
}

// TestTheSetupsFilesComeWithAnUnfinishedResolution is a merge with a conflict of a base that
// changes the setup's files, then a session that leaves the markers, then one that resolves
// them: the commit of each has the base's version of the setup's files, so neither commit
// changes one of them from what it counts from.
func TestTheSetupsFilesComeWithAnUnfinishedResolution(t *testing.T) {
	dir, b, tip := setupForkWith(t, true)
	var got MergeResult
	withMerge(b, &got)
	if _, _, err := pushOf(dir, b); err != nil || got.State != MergeConflicted {
		t.Fatalf("%+v, %v", got, err)
	}
	start := b.MergeStart()
	if _, _, err := pushOf(dir, b); err != nil || got.State != MergeConflicted {
		t.Fatalf("%+v, %v", got, err)
	}
	kept := run(t, dir, "rev-parse", "HEAD")
	if listed := b.UnfinishedMergeCommits(); !slices.Equal(listed, []string{kept}) {
		t.Fatalf("the unfinished merge commits are %v, want %s", listed, kept)
	}
	write(t, filepath.Join(dir, "conflict.txt"), "both\n")
	if _, _, err := pushOf(dir, b); err != nil || got.State != MergeCurrent {
		t.Fatalf("%+v, %v", got, err)
	}
	head := run(t, dir, "rev-parse", "HEAD")
	if parents := run(t, dir, "show", "--no-patch", "--format=%P", head); parents != kept+" "+tip {
		t.Fatalf("the merge has the parents %s, want %s %s", parents, kept, tip)
	}
	for _, step := range []struct{ name, from, to string }{{"the unfinished resolution", start, kept}, {"the merge", kept, head}} {
		for _, p := range strings.Fields(run(t, dir, "diff-tree", "-r", "--name-only", step.from, step.to)) {
			if p == "lines.txt" || p == "lock.txt" || p == "made.txt" {
				t.Errorf("%s changes the setup's %s", step.name, p)
			}
		}
	}
	for path, want := range map[string]string{"lines.txt": "main\n2\n3\n4\n5", "lock.txt": "main", "made.txt": "main"} {
		if committed := run(t, dir, "show", head+":"+path); committed != want {
			t.Errorf("the merge has %s %q, want %q", path, committed, want)
		}
	}
}

// TestASetupFileWithAConflictTakesNoMarkers is a merge with a conflict in a file that the
// setup changed, which the session resolves to the setup's bytes: the merge's commit has no
// conflict markers.
func TestASetupFileWithAConflictTakesNoMarkers(t *testing.T) {
	dir, b, _ := setupForkWith(t, true)
	write(t, filepath.Join(dir, "conflict.txt"), "setup\n")
	d, err := entryDigest(dir, "conflict.txt")
	if err != nil {
		t.Fatal(err)
	}
	b.setupChanges[b.Repositories[0].Dir]["conflict.txt"] = d
	var got MergeResult
	withMerge(b, &got)
	if _, _, err := pushOf(dir, b); err != nil || got.State != MergeConflicted {
		t.Fatalf("%+v, %v", got, err)
	}
	if file := contentOf(t, filepath.Join(dir, "conflict.txt")); !strings.Contains(file, "<<<<<<<") {
		t.Fatalf("conflict.txt is %q, want the merge's markers", file)
	}
	write(t, filepath.Join(dir, "conflict.txt"), "setup\n")
	if _, _, err := pushOf(dir, b); err != nil || got.State != MergeCurrent {
		t.Fatalf("%+v, %v", got, err)
	}
	if committed := run(t, dir, "show", "HEAD:conflict.txt"); strings.Contains(committed, "<<<<<<<") {
		t.Errorf("the merge has conflict.txt %q, with the markers", committed)
	}
}

// TestAFailedPutBackUndoesAMergeWithAConflict is a merge with a conflict whose put-back of a
// setup file fails: the merge in progress is aborted, and the setup's files are as the setup
// left them.
func TestAFailedPutBackUndoesAMergeWithAConflict(t *testing.T) {
	dir, b, _ := setupForkWith(t, true)
	head := run(t, dir, "rev-parse", "HEAD")
	failingWrites(t, "lines.txt", 2)
	_, err := mergeBase(dir, b)
	if me := mergeStop(t, err, contracts.EndCodeRepositoryCheckFailed); !strings.HasPrefix(me.Error(), fmt.Sprintf(textMergeFailed, "main", "acme/shop", "")) {
		t.Errorf("got %q", me)
	}
	for path, want := range map[string]string{"lines.txt": "1\n2\n3\n4\nsetup\n", "lock.txt": "setup\n", "made.txt": "setup\n"} {
		if file := contentOf(t, filepath.Join(dir, path)); file != want {
			t.Errorf("%s is %q, want the setup's %q", path, file, want)
		}
	}
	if merging, _ := readMergeHead(dir); merging != "" || run(t, dir, "rev-parse", "HEAD") != head {
		t.Errorf("MERGE_HEAD %q, HEAD %s; want no merge at %s", merging, run(t, dir, "rev-parse", "HEAD"), head)
	}
}

// recordSetupFile writes path in dir with content, as a setup would, and records it as the
// setup's in b.
func recordSetupFile(t *testing.T, dir string, b *WorkBranch, path, content string) {
	t.Helper()
	write(t, filepath.Join(dir, filepath.FromSlash(path)), content)
	d, err := entryDigest(dir, path)
	if err != nil {
		t.Fatal(err)
	}
	b.setupChanges = map[string]map[string]string{b.Repositories[0].Dir: {path: d}}
}

// TestAnOwnMergeKeepsTheSetupFilesThatTheAgentCommitted is a session that commits its own
// merge with every file, the setup's included: qory makes no commit that takes the setup's
// files back, as in a session with no merge.
func TestAnOwnMergeKeepsTheSetupFilesThatTheAgentCommitted(t *testing.T) {
	dir, b, _ := setupForkWith(t, true)
	var got MergeResult
	withMerge(b, &got)
	if _, _, err := pushOf(dir, b); err != nil || got.State != MergeConflicted {
		t.Fatalf("%+v, %v", got, err)
	}
	write(t, filepath.Join(dir, "conflict.txt"), "both\n")
	run(t, dir, "add", "-A")
	run(t, dir, "-c", "user.name=a", "-c", "user.email=a@example.com", "commit", "--quiet", "--no-edit", "--no-verify")
	own := run(t, dir, "rev-parse", "HEAD")
	if _, _, err := pushOf(dir, b); err != nil {
		t.Fatal(err)
	}
	if head, lock := run(t, dir, "rev-parse", "HEAD"), run(t, dir, "show", "HEAD:lock.txt"); head != own || lock != "setup" {
		t.Errorf("HEAD is %s with lock.txt %q, want the session's merge %s with the setup's", head, lock, own)
	}
}

// TestTheSetupAfterAMergeWithAConflictIsRecordedFromTheMergeStart is a setup after the merge
// before session 1, which had a conflict: only the setup's file is recorded, not the base's
// changes nor the path with the conflict. A session that leaves the markers gets a commit of
// an unfinished resolution; one that resolves them gets the merge, with the base's side.
func TestTheSetupAfterAMergeWithAConflictIsRecordedFromTheMergeStart(t *testing.T) {
	for _, resolve := range []bool{false, true} {
		t.Run(fmt.Sprintf("resolved %v", resolve), func(t *testing.T) {
			dir, b, tip := conflicted(t)
			draft := run(t, dir, "rev-parse", "HEAD")
			write(t, filepath.Join(dir, "setup.txt"), "setup\n")
			if err := RecordSetup(context.Background(), dir, os.Environ(), b); err != nil {
				t.Fatal(err)
			}
			if recorded := slices.Sorted(maps.Keys(b.setupChanges[b.Repositories[0].Dir])); !slices.Equal(recorded, []string{"setup.txt"}) {
				t.Fatalf("the setup's paths are %v, want setup.txt alone", recorded)
			}
			if resolve {
				write(t, filepath.Join(dir, "conflict.txt"), "both\n")
			}
			var got MergeResult
			withMerge(b, &got)
			if _, _, err := pushOf(dir, b); err != nil {
				t.Fatal(err)
			}
			head := run(t, dir, "rev-parse", "HEAD")
			parents := run(t, dir, "show", "--no-patch", "--format=%P", head)
			if !resolve {
				if parents != draft || got.State != MergeConflicted || !slices.Equal(b.UnfinishedMergeCommits(), []string{head}) {
					t.Errorf("HEAD has the parents %s, state %v, unfinished %v; want %s, conflicted, %s", parents, got.State, b.UnfinishedMergeCommits(), draft, head)
				}
			} else {
				if parents != draft+" "+tip || got.State != MergeCurrent {
					t.Errorf("HEAD has the parents %s, state %v; want %s %s, current", parents, got.State, draft, tip)
				}
				for path, want := range map[string]string{"conflict.txt": "both", "base.txt": "1", "a-base.txt": "1"} {
					if committed := run(t, dir, "show", head+":"+path); committed != want {
						t.Errorf("the merge has %s %q, want %q", path, committed, want)
					}
				}
			}
			if out := run(t, dir, "ls-tree", "--name-only", head, "setup.txt"); out != "" {
				t.Error("the commit has the setup's setup.txt")
			}
		})
	}
}

// TestASetupFileBelowAFolderThatTheBaseMadeALinkKeepsTheMerge is a merge of a base that turns
// the folder of a file that the setup changed into a link: the link stays, and nothing is
// written through it.
func TestASetupFileBelowAFolderThatTheBaseMadeALinkKeepsTheMerge(t *testing.T) {
	_, id := mergeRemote(t, func(g *graph) {
		root := g.commit("main", map[string]string{"sub/conf.txt": "0\n", "other/conf.txt": "o\n"})
		fork := g.commit("main", map[string]string{"first.txt": "1\n"}, root)
		g.raw("main", fork, "D sub/conf.txt\nM 120000 inline sub\ndata 5\nother\n")
		g.commit("qory/wi_1", map[string]string{"draft.txt": "d\n"}, fork)
	})
	dir, b := mergeCheckout(t, id(2), id(4))
	recordSetupFile(t, dir, b, "sub/conf.txt", "setup\n")
	var got MergeResult
	withMerge(b, &got)
	if _, _, err := pushOf(dir, b); err != nil || got.State != MergeMerged {
		t.Fatalf("%+v, %v", got, err)
	}
	if info, err := os.Lstat(filepath.Join(dir, "sub")); err != nil || info.Mode()&fs.ModeSymlink == 0 {
		t.Errorf("sub is not the merge's link: %v", err)
	}
	if file := contentOf(t, filepath.Join(dir, "other", "conf.txt")); file != "o\n" {
		t.Errorf("other/conf.txt is %q, want o", file)
	}
}

// TestASetupFileGoesBackIntoAFolderThatTheBaseRemoved is a merge of a base that removes the
// only file of a folder, which the setup changed: the folder and the setup's file come back,
// and the merge has neither.
func TestASetupFileGoesBackIntoAFolderThatTheBaseRemoved(t *testing.T) {
	_, id := mergeRemote(t, func(g *graph) {
		root := g.commit("main", map[string]string{"sub/conf.txt": "0\n", "top.txt": "0\n"})
		fork := g.commit("main", map[string]string{"first.txt": "1\n"}, root)
		g.delete("main", "sub/conf.txt", fork)
		g.commit("qory/wi_1", map[string]string{"draft.txt": "d\n"}, fork)
	})
	dir, b := mergeCheckout(t, id(2), id(4))
	recordSetupFile(t, dir, b, "sub/conf.txt", "setup\n")
	var got MergeResult
	withMerge(b, &got)
	if _, _, err := pushOf(dir, b); err != nil || got.State != MergeMerged {
		t.Fatalf("%+v, %v", got, err)
	}
	if file := contentOf(t, filepath.Join(dir, "sub", "conf.txt")); file != "setup\n" {
		t.Errorf("sub/conf.txt is %q, want the setup's", file)
	}
	if out := run(t, dir, "ls-tree", "-r", "--name-only", "HEAD", "sub"); out != "" {
		t.Errorf("the merge has %s", out)
	}
}

// TestAnUnfinishedResolutionKeepsTheQoryOfItsStart is a merge with a conflict of a base that
// changes .qory/conf.txt, which the setup changed too, then a session that leaves the markers:
// the commit has .qory/conf.txt of the session's start, not of the merge-start commit.
func TestAnUnfinishedResolutionKeepsTheQoryOfItsStart(t *testing.T) {
	_, id := mergeRemote(t, func(g *graph) {
		root := g.commit("main", map[string]string{".qory/conf.txt": "0\n", "conflict.txt": "same\n"})
		fork := g.commit("main", map[string]string{"first.txt": "1\n"}, root)
		g.commit("main", map[string]string{".qory/conf.txt": "main\n", "conflict.txt": "main\n"}, fork)
		g.commit("qory/wi_1", map[string]string{"conflict.txt": "draft\n"}, fork)
	})
	dir, b := mergeCheckout(t, id(2), id(4))
	recordSetupFile(t, dir, b, ".qory/conf.txt", "local\n")
	var got MergeResult
	withMerge(b, &got)
	if _, _, err := pushOf(dir, b); err != nil || got.State != MergeConflicted {
		t.Fatalf("%+v, %v", got, err)
	}
	if _, _, err := pushOf(dir, b); err != nil || got.State != MergeConflicted {
		t.Fatalf("%+v, %v", got, err)
	}
	if conf := run(t, dir, "show", "HEAD:.qory/conf.txt"); conf != "0" {
		t.Errorf("the unfinished resolution has .qory/conf.txt %q, want the start's 0", conf)
	}
}

// TestASetupFileThatTheBaseRemovedIsNoSessionsChange is a merge with a conflict of a base that
// removes conf.txt, which the setup changed: the session works with the setup's file, neither
// the commit of an unfinished resolution nor the merge has it, and the scope counts it in
// neither, though conf.txt comes first by name.
func TestASetupFileThatTheBaseRemovedIsNoSessionsChange(t *testing.T) {
	_, id := mergeRemote(t, func(g *graph) {
		root := g.commit("main", map[string]string{"conf.txt": "0\n", "conflict.txt": "same\n"})
		fork := g.commit("main", map[string]string{"first.txt": "1\n"}, root)
		removed := g.delete("main", "conf.txt", fork)
		g.commit("main", map[string]string{"conflict.txt": "main\n"}, removed)
		g.commit("qory/wi_1", map[string]string{"conflict.txt": "draft\n"}, fork)
	})
	dir, b := mergeCheckout(t, id(2), id(5))
	recordSetupFile(t, dir, b, "conf.txt", "setup\n")
	var got MergeResult
	withMerge(b, &got)
	if _, _, err := pushOf(dir, b); err != nil || got.State != MergeConflicted {
		t.Fatalf("%+v, %v", got, err)
	}
	draft := run(t, dir, "rev-parse", "HEAD")
	write(t, filepath.Join(dir, "z.txt"), "z\n")
	if _, _, err := pushOf(dir, b); err != nil || got.State != MergeConflicted {
		t.Fatalf("%+v, %v", got, err)
	}
	kept := run(t, dir, "rev-parse", "HEAD")
	write(t, filepath.Join(dir, "conflict.txt"), "both\n")
	if _, _, err := pushOf(dir, b); err != nil || got.State != MergeCurrent {
		t.Fatalf("%+v, %v", got, err)
	}
	head := run(t, dir, "rev-parse", "HEAD")
	if file := contentOf(t, filepath.Join(dir, "conf.txt")); file != "setup\n" {
		t.Errorf("conf.txt is %q, want the setup's", file)
	}
	for _, c := range []string{kept, head} {
		if out := run(t, dir, "ls-tree", "--name-only", c, "conf.txt"); out != "" {
			t.Errorf("commit %s has conf.txt", c)
		}
	}
	r := b.Repositories[0]
	for _, want := range []struct{ from, head, path string }{{draft, kept, "z.txt"}, {kept, head, "conflict.txt"}} {
		r.Commit = want.from
		if c, p, err := ChangedPath(context.Background(), os.Environ(), dir, r, want.head); c != want.head || p != want.path || err != nil {
			t.Errorf("from %s: got %s %q %v, want %s %s", want.from, c, p, err, want.head, want.path)
		}
	}
}

// TestASetupFileThatTheBaseRemovedGoesBack is a merge of a base that removes a file that the
// setup changed: the file goes back as the setup left it, and the merge has no such file.
func TestASetupFileThatTheBaseRemovedGoesBack(t *testing.T) {
	_, id := mergeRemote(t, func(g *graph) {
		root := g.commit("main", map[string]string{"conf.txt": "0\n"})
		fork := g.commit("main", map[string]string{"first.txt": "1\n"}, root)
		g.delete("main", "conf.txt", fork)
		g.commit("qory/wi_1", map[string]string{"draft.txt": "d\n"}, fork)
	})
	dir, b := mergeCheckout(t, id(2), id(4))
	write(t, filepath.Join(dir, "conf.txt"), "setup\n")
	d, err := entryDigest(dir, "conf.txt")
	if err != nil {
		t.Fatal(err)
	}
	b.setupChanges = map[string]map[string]string{b.Repositories[0].Dir: {"conf.txt": d}}
	var got MergeResult
	withMerge(b, &got)
	if _, _, err := pushOf(dir, b); err != nil || got.State != MergeMerged {
		t.Fatalf("%+v, %v", got, err)
	}
	if file := contentOf(t, filepath.Join(dir, "conf.txt")); file != "setup\n" {
		t.Errorf("conf.txt is %q, want the setup's", file)
	}
	if out := run(t, dir, "ls-tree", "--name-only", "HEAD", "conf.txt"); out != "" {
		t.Errorf("the merge has conf.txt")
	}
}

// TestAQoryFileKeepsTheMergedFileWhereItConflicts is a merge with no setup recorded, as before
// session 1, of a base that changes a file of .qory that the working folder changed too: where
// the two conflict, the file keeps the merge's version, as the setup's put-back does not apply.
func TestAQoryFileKeepsTheMergedFileWhereItConflicts(t *testing.T) {
	_, id := mergeRemote(t, func(g *graph) {
		root := g.commit("main", map[string]string{".qory/conf.txt": "0\n"})
		fork := g.commit("main", map[string]string{"first.txt": "1\n"}, root)
		g.commit("main", map[string]string{".qory/conf.txt": "main\n"}, fork)
		g.commit("qory/wi_1", map[string]string{"draft.txt": "d\n"}, fork)
	})
	dir, b := mergeCheckout(t, id(2), id(4))
	write(t, filepath.Join(dir, ".qory", "conf.txt"), "local\n")
	if got, err := mergeBase(dir, b); err != nil || got.State != MergeMerged {
		t.Fatalf("%+v, %v", got, err)
	}
	if file := contentOf(t, filepath.Join(dir, ".qory", "conf.txt")); file != "main\n" {
		t.Errorf(".qory/conf.txt is %q, want the merge's", file)
	}
}

// failingWrites makes the first n calls of writeEntry for path remove the entry and fail, as a
// write that stopped after the removal.
func failingWrites(t *testing.T, path string, n int) {
	t.Helper()
	was := writeEntry
	t.Cleanup(func() { writeEntry = was })
	writeEntry = func(folder string, entry aside) error {
		if n == 0 || entry.path != path {
			return was(folder, entry)
		}
		n--
		if err := os.Remove(filepath.Join(folder, filepath.FromSlash(entry.path))); err != nil {
			return err
		}
		return errors.New("the write failed")
	}
}

// TestAPutBackThatFailsKeepsTheMergedFile is a write of a merged setup file that fails after
// it removed the file: the merge's file goes back, so a later push commits no deletion.
func TestAPutBackThatFailsKeepsTheMergedFile(t *testing.T) {
	dir, b, _ := setupFork(t)
	failingWrites(t, "lines.txt", 1)
	var got MergeResult
	withMerge(b, &got)
	if _, _, err := pushOf(dir, b); err != nil || got.State != MergeMerged {
		t.Fatalf("%+v, %v", got, err)
	}
	if file := contentOf(t, filepath.Join(dir, "lines.txt")); file != "main\n2\n3\n4\n5\n" {
		t.Errorf("lines.txt is %q, want the merge's", file)
	}
	head := run(t, dir, "rev-parse", "HEAD")
	if _, _, err := pushOf(dir, b); err != nil {
		t.Fatal(err)
	}
	if now := run(t, dir, "rev-parse", "HEAD"); now != head {
		t.Errorf("a later push committed %s", run(t, dir, "show", "--stat", "--format=", "HEAD"))
	}
}

// TestASetupFileThatDoesNotGoBackSaysSo is a merged setup file that no write puts back, not
// even the write of the setup's version after the merge is undone: the stop says so.
func TestASetupFileThatDoesNotGoBackSaysSo(t *testing.T) {
	dir, b, _ := setupFork(t)
	failingWrites(t, "lines.txt", 3)
	_, err := mergeBase(dir, b)
	if me := mergeStop(t, err, contracts.EndCodeRepositoryCheckFailed); !strings.HasPrefix(me.Error(), fmt.Sprintf(textMergePutBack, "main", "acme/shop", "")) {
		t.Errorf("got %q", me)
	}
}

// TestALostSetupFileUndoesTheMerge is a merged setup file that neither its write nor the write
// of the merge's file puts back: the merge is undone, and the setup's files are as the setup
// left them.
func TestALostSetupFileUndoesTheMerge(t *testing.T) {
	dir, b, _ := setupFork(t)
	head := run(t, dir, "rev-parse", "HEAD")
	status := run(t, dir, "status", "--porcelain")
	failingWrites(t, "lines.txt", 2)
	_, err := mergeBase(dir, b)
	if me := mergeStop(t, err, contracts.EndCodeRepositoryCheckFailed); !strings.HasPrefix(me.Error(), fmt.Sprintf(textMergeFailed, "main", "acme/shop", "")) {
		t.Errorf("got %q", me)
	}
	if file := contentOf(t, filepath.Join(dir, "lines.txt")); file != "1\n2\n3\n4\nsetup\n" {
		t.Errorf("lines.txt is %q, want the setup's", file)
	}
	if now, nowStatus := run(t, dir, "rev-parse", "HEAD"), run(t, dir, "status", "--porcelain"); now != head || nowStatus != status {
		t.Errorf("HEAD %s and status %q, want %s and %q", now, nowStatus, head, status)
	}
}

// TestAMissingHistoryStopsTheCommit is a history repository of the merge that is gone before
// the next session's commit: qory cannot read the merge-start commit, so the push stops with
// nothing pushed, and does not count the resolution as finished.
func TestAMissingHistoryStopsTheCommit(t *testing.T) {
	for _, emptied := range []bool{false, true} {
		dir, b, _ := conflicted(t)
		head := run(t, dir, "rev-parse", "HEAD")
		if err := os.RemoveAll(b.Repositories[0].mergeHistory); err != nil {
			t.Fatal(err)
		}
		b.Repositories[0].mergeHistory = ""
		if emptied {
			// A history repository without the merge-start commit.
			b.Repositories[0].mergeHistory = t.TempDir()
			run(t, b.Repositories[0].mergeHistory, "init", "--quiet", "--bare")
		}
		write(t, filepath.Join(dir, "conflict.txt"), "both\n")
		if _, _, err := pushOf(dir, b); err == nil {
			t.Fatalf("emptied %v: the push went on", emptied)
		}
		bare := filepath.Join(strings.TrimPrefix(baseURL, "file://"), "acme", "shop.git")
		if now, at := run(t, dir, "rev-parse", "HEAD"), run(t, bare, "rev-parse", "refs/heads/"+testRef); now != head || at != head {
			t.Errorf("emptied %v: HEAD %s, the forge %s, want both at %s", emptied, now, at, head)
		}
	}
}

// TestTheScopeOfAnOpenMergeCountsFromTheMergeStart is a session that left the markers as qory
// wrote them and added z.txt, then one that finished the merge: across both, and in each, the
// scope counts the sessions' paths alone, z.txt, then conflict.txt and b-session.txt, and none
// of the base's, of which a-base.txt would come first by name.
func TestTheScopeOfAnOpenMergeCountsFromTheMergeStart(t *testing.T) {
	dir, b, tip := conflicted(t)
	start := run(t, dir, "rev-parse", "HEAD")
	var got MergeResult
	withMerge(b, &got)
	write(t, filepath.Join(dir, "z.txt"), "z\n")
	if _, _, err := pushOf(dir, b); err != nil || got.State != MergeConflicted {
		t.Fatalf("%+v, %v", got, err)
	}
	kept := run(t, dir, "rev-parse", "HEAD")
	write(t, filepath.Join(dir, "conflict.txt"), "both\n")
	write(t, filepath.Join(dir, "b-session.txt"), "y\n")
	if _, _, err := pushOf(dir, b); err != nil || got.State != MergeCurrent {
		t.Fatalf("%+v, %v", got, err)
	}
	head := run(t, dir, "rev-parse", "HEAD")
	if parents := run(t, dir, "show", "--no-patch", "--format=%P", "HEAD"); parents != kept+" "+tip {
		t.Fatalf("HEAD has the parents %s", parents)
	}
	r := b.Repositories[0]
	for _, want := range []struct{ from, commit, path string }{{start, kept, "z.txt"}, {kept, head, "b-session.txt"}} {
		r.Commit = want.from
		if c, p, err := ChangedPath(context.Background(), os.Environ(), dir, r, head); c != want.commit || p != want.path || err != nil {
			t.Errorf("from %s: got %s %q %v, want %s %s", want.from, c, p, err, want.commit, want.path)
		}
	}
}

// TestTheScopeOfAMergeAfterAnAbortCountsFromItsFirstParent is a session that aborted qory's
// merge, committed its work, then merged the base itself: its commit counts from its parent,
// and so does its merge, whose first parent is not the draft's head, so the base's changes
// count, a-base.txt first by name.
func TestTheScopeOfAMergeAfterAnAbortCountsFromItsFirstParent(t *testing.T) {
	dir, b, tip := conflicted(t)
	run(t, dir, "merge", "--abort")
	write(t, filepath.Join(dir, "p.txt"), "p\n")
	run(t, dir, "add", "p.txt")
	run(t, dir, "commit", "--quiet", "-m", "work")
	own := run(t, dir, "rev-parse", "HEAD")
	if exec.Command("git", "-C", dir, "merge", "--quiet", "--no-edit", tip).Run() == nil {
		t.Fatal("the merge has no conflict")
	}
	write(t, filepath.Join(dir, "conflict.txt"), "both\n")
	run(t, dir, "add", "-A")
	run(t, dir, "commit", "--quiet", "--no-edit")
	head := run(t, dir, "rev-parse", "HEAD")
	r := b.Repositories[0]
	for _, want := range []struct{ from, commit, path string }{{r.Commit, own, "p.txt"}, {own, head, "a-base.txt"}} {
		r.Commit = want.from
		if c, p, err := ChangedPath(context.Background(), os.Environ(), dir, r, head); c != want.commit || p != want.path || err != nil {
			t.Errorf("from %s: got %s %q %v, want %s %s", want.from, c, p, err, want.commit, want.path)
		}
	}
}

// TestTheScopeOfASecondUnfinishedResolutionCountsFromTheFirst is a session that left the
// markers and added z.txt, then one that took the merge-start commit's files back, with
// z.txt gone: the second commit counts from the first, which has the base, so it changes
// z.txt, though its tree is the merge-start commit's.
func TestTheScopeOfASecondUnfinishedResolutionCountsFromTheFirst(t *testing.T) {
	dir, b, _ := conflicted(t)
	var got MergeResult
	withMerge(b, &got)
	write(t, filepath.Join(dir, "z.txt"), "z\n")
	if _, _, err := pushOf(dir, b); err != nil || got.State != MergeConflicted {
		t.Fatalf("%+v, %v", got, err)
	}
	first := run(t, dir, "rev-parse", "HEAD")
	run(t, dir, "checkout", "refs/qory/merge-start", "--", ".")
	if err := os.Remove(filepath.Join(dir, "z.txt")); err != nil {
		t.Fatal(err)
	}
	if _, _, err := pushOf(dir, b); err != nil || got.State != MergeConflicted {
		t.Fatalf("%+v, %v", got, err)
	}
	second := run(t, dir, "rev-parse", "HEAD")
	if paths := strings.Fields(run(t, dir, "diff", "--name-only", first, second)); !slices.Equal(paths, []string{"z.txt"}) {
		t.Fatalf("the second commit changes %v", paths)
	}
	if tree, start := run(t, dir, "rev-parse", second+"^{tree}"), run(t, dir, "rev-parse", b.MergeStart()+"^{tree}"); tree != start {
		t.Fatalf("the second commit's tree is %s, want the merge start's %s", tree, start)
	}
	r := b.Repositories[0]
	r.Commit = first
	if c, p, err := ChangedPath(context.Background(), os.Environ(), dir, r, second); c != second || p != "z.txt" || err != nil {
		t.Errorf("got %s %q %v, want %s z.txt", c, p, err, second)
	}
	write(t, filepath.Join(dir, "conflict.txt"), "both\n")
	if _, _, err := pushOf(dir, b); err != nil || got.State != MergeCurrent {
		t.Fatalf("%+v, %v", got, err)
	}
	r = b.Repositories[0]
	r.Commit = second
	head := run(t, dir, "rev-parse", "HEAD")
	if c, p, err := ChangedPath(context.Background(), os.Environ(), dir, r, head); c != head || p != "conflict.txt" || err != nil {
		t.Errorf("the merge: got %s %q %v, want %s conflict.txt", c, p, err, head)
	}
}

// TestAMergeOnAnUnfinishedResolutionCountsFromIt is a merge of the base on a commit of an
// unfinished resolution, which has the base's changes already: it counts from that commit
// alone. With that commit's tree it changes nothing. With the draft's tree it takes the base's
// changes back out, and that counts, a-base.txt first by name.
func TestAMergeOnAnUnfinishedResolutionCountsFromIt(t *testing.T) {
	for _, c := range []struct {
		name, tree, path string
	}{
		{"the resolution's tree", "", ""},
		{"the base undone", "draft", "a-base.txt"},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir, b, tip := conflicted(t)
			draft := run(t, dir, "rev-parse", "HEAD")
			var got MergeResult
			withMerge(b, &got)
			if _, _, err := pushOf(dir, b); err != nil || got.State != MergeConflicted {
				t.Fatalf("%+v, %v", got, err)
			}
			kept := run(t, dir, "rev-parse", "HEAD")
			tree := kept + "^{tree}"
			if c.tree == "draft" {
				tree = draft + "^{tree}"
			}
			id := []string{"-c", "user.name=t", "-c", "user.email=t@example.com"}
			merge := run(t, dir, append(id, "commit-tree", tree, "-p", kept, "-p", tip, "-m", "m")...)
			r := b.Repositories[0]
			r.Commit = kept
			want := merge
			if c.path == "" {
				want = ""
			}
			if got, p, err := ChangedPath(context.Background(), os.Environ(), dir, r, merge); got != want || p != c.path || err != nil {
				t.Errorf("got %s %q %v, want %s %q", got, p, err, want, c.path)
			}
		})
	}
}

// TestTheMergeAfterAnUnfinishedResolutionCountsFromIt is a session that left the markers and
// added z.txt, which qory commits with one parent, the draft's head, keeping the merge open with
// MERGE_HEAD at the base; then a session that resolves conflict.txt alone, which qory commits
// with the parents (that commit, base). The merge counts from that commit alone, so only the
// session's conflict.txt counts: not draft.txt, which the draft had before the run, nor session
// 1's z.txt, which a count from the base would have.
func TestTheMergeAfterAnUnfinishedResolutionCountsFromIt(t *testing.T) {
	dir, b, tip := conflicted(t)
	draft := run(t, dir, "rev-parse", "HEAD")
	if first := run(t, dir, "rev-parse", b.MergeStart()+"^1"); first != draft {
		t.Fatalf("the merge start's first parent is %s, want the draft's head %s", first, draft)
	}
	var got MergeResult
	withMerge(b, &got)
	write(t, filepath.Join(dir, "z.txt"), "z\n")
	if _, _, err := pushOf(dir, b); err != nil || got.State != MergeConflicted {
		t.Fatalf("%+v, %v", got, err)
	}
	kept := run(t, dir, "rev-parse", "HEAD")
	if parents := run(t, dir, "show", "--no-patch", "--format=%P", kept); parents != draft {
		t.Fatalf("the unfinished resolution has the parents %s, want %s", parents, draft)
	}
	if merging, err := readMergeHead(dir); merging != tip || err != nil || !b.MergeOpen() {
		t.Fatalf("after the unfinished resolution MERGE_HEAD is %q (%v), open %v; want %s, open", merging, err, b.MergeOpen(), tip)
	}
	if listed := b.UnfinishedMergeCommits(); !slices.Equal(listed, []string{kept}) {
		t.Fatalf("the unfinished merge commits are %v, want %s", listed, kept)
	}
	write(t, filepath.Join(dir, "conflict.txt"), "both\n")
	if _, _, err := pushOf(dir, b); err != nil || got.State != MergeCurrent {
		t.Fatalf("%+v, %v", got, err)
	}
	head := run(t, dir, "rev-parse", "HEAD")
	if parents := run(t, dir, "show", "--no-patch", "--format=%P", head); parents != kept+" "+tip {
		t.Fatalf("the merge has the parents %s, want %s %s", parents, kept, tip)
	}
	r := b.Repositories[0]
	bringsIn, err := bringsBaseIn(context.Background(), stepGit(noRemote, ""), dir, r.conflict)
	if err != nil {
		t.Fatal(err)
	}
	from := bringsIn(head, []string{kept, tip})
	if !slices.Equal(from, []string{kept}) {
		t.Fatalf("the merge counts from %v, want %s", from, kept)
	}
	var counted []string
	for _, p := range strings.Fields(run(t, dir, "diff-tree", "-r", "--name-only", "--no-renames", from[0], head)) {
		if !strings.HasPrefix(p, ".qory/") {
			counted = append(counted, p)
		}
	}
	if !slices.Equal(counted, []string{"conflict.txt"}) {
		t.Errorf("the merge counts %v, want conflict.txt alone", counted)
	}
	r.Commit = kept
	if c, p, err := ChangedPath(context.Background(), os.Environ(), dir, r, head); c != head || p != "conflict.txt" || err != nil {
		t.Errorf("got %s %q %v, want %s conflict.txt", c, p, err, head)
	}
}

// TestTheHistoryStaysWhileAMergeIsOpen is a removal of the history repository during a merge
// with conflicts, which removes nothing; once the resolution ends the merge, it goes.
func TestTheHistoryStaysWhileAMergeIsOpen(t *testing.T) {
	dir, b, _ := conflicted(t)
	history := b.Repositories[0].mergeHistory
	b.RemoveMergeHistory()
	if _, err := os.Stat(history); err != nil || b.Repositories[0].mergeHistory != history {
		t.Fatalf("the history is gone during the merge: %v", err)
	}
	write(t, filepath.Join(dir, "conflict.txt"), "both\n")
	if _, _, err := pushOf(dir, b); err != nil {
		t.Fatal(err)
	}
	b.RemoveMergeHistory()
	if _, err := os.Stat(history); !errors.Is(err, fs.ErrNotExist) || b.Repositories[0].mergeHistory != "" {
		t.Errorf("the history stays after the merge: %v", err)
	}
}

// TestAMergeWithTheBaseFirstCountsFromItsOtherParent is a session that left the markers and
// added a-z.txt, then committed the base's tree as a merge with the base as its first parent:
// it counts from the other parent, so the removal of a-z.txt, first by name, counts.
func TestAMergeWithTheBaseFirstCountsFromItsOtherParent(t *testing.T) {
	dir, b, tip := conflicted(t)
	var got MergeResult
	withMerge(b, &got)
	write(t, filepath.Join(dir, "a-z.txt"), "z\n")
	if _, _, err := pushOf(dir, b); err != nil || got.State != MergeConflicted {
		t.Fatalf("%+v, %v", got, err)
	}
	kept := run(t, dir, "rev-parse", "HEAD")
	id := []string{"-c", "user.name=t", "-c", "user.email=t@example.com"}
	merge := run(t, dir, append(id, "commit-tree", tip+"^{tree}", "-p", tip, "-p", kept, "-m", "m")...)
	r := b.Repositories[0]
	r.Commit = kept
	if c, p, err := ChangedPath(context.Background(), os.Environ(), dir, r, merge); c != merge || p != "a-z.txt" || err != nil {
		t.Errorf("got %s %q %v, want %s a-z.txt", c, p, err, merge)
	}
}

// TestAMergeOfTheDraftHeadWithAnotherParentCountsFromEach is a merge of the draft's head, the
// base and one more commit, with the merge-start commit's tree: it is not the merge that qory
// makes, so it counts from the draft's head too, and the base's a-base.txt counts.
func TestAMergeOfTheDraftHeadWithAnotherParentCountsFromEach(t *testing.T) {
	dir, b, tip := conflicted(t)
	draft := run(t, dir, "rev-parse", "HEAD")
	id := []string{"-c", "user.name=t", "-c", "user.email=t@example.com"}
	side := run(t, dir, append(id, "commit-tree", draft+"^{tree}", "-p", draft, "-m", "side")...)
	merge := run(t, dir, append(id, "commit-tree", b.MergeStart()+"^{tree}", "-p", draft, "-p", tip, "-p", side, "-m", "m")...)
	r := b.Repositories[0]
	r.Commit = side
	if c, p, err := ChangedPath(context.Background(), os.Environ(), dir, r, merge); c != merge || p != "a-base.txt" || err != nil {
		t.Errorf("got %s %q %v, want %s a-base.txt", c, p, err, merge)
	}
}

// TestAMergeThatDropsTheBaseCounts is a merge of the base with the draft's tree, which takes the
// base's changes back out: with the base as its first parent it counts from the base too, and
// in the form that qory makes it counts from the merge-start commit. Either way the base's
// a-base.txt, first by name, counts.
func TestAMergeThatDropsTheBaseCounts(t *testing.T) {
	for _, baseFirst := range []bool{true, false} {
		dir, b, tip := conflicted(t)
		draft := run(t, dir, "rev-parse", "HEAD")
		parents := []string{"-p", draft, "-p", tip}
		if baseFirst {
			parents = []string{"-p", tip, "-p", draft}
		}
		id := []string{"-c", "user.name=t", "-c", "user.email=t@example.com"}
		merge := run(t, dir, slices.Concat(id, []string{"commit-tree", draft + "^{tree}"}, parents, []string{"-m", "m"})...)
		r := b.Repositories[0]
		if c, p, err := ChangedPath(context.Background(), os.Environ(), dir, r, merge); c != merge || p != "a-base.txt" || err != nil {
			t.Errorf("base first %v: got %s %q %v, want %s a-base.txt", baseFirst, c, p, err, merge)
		}
	}
}
