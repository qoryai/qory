package preparation

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// longRemotes makes the repositories of list under a new folder, each with n commits on
// main above the two of [remote] and the tag v1 two below the head, and returns the folder
// and, by path, the commits above those two, oldest first.
func longRemotes(t *testing.T, list string, n int) (string, map[string][]string) {
	t.Helper()
	base := t.TempDir()
	added := map[string][]string{}
	for _, path := range strings.Split(list, ",") {
		remote(t, base, path, "main", nil)
		work := t.TempDir()
		run(t, work, "clone", "--quiet", "--", filepath.Join(base, filepath.FromSlash(path)+".git"), ".")
		for i := range n {
			write(t, filepath.Join(work, "count.txt"), fmt.Sprintf("%d\n", i))
			run(t, work, "add", "-A")
			run(t, work, "commit", "--quiet", "-m", fmt.Sprintf("commit %d", i))
			added[path] = append(added[path], run(t, work, "rev-parse", "HEAD"))
		}
		// A tag on a commit that the fetches of the history reach, which no fetch takes.
		run(t, work, "tag", "v1", "HEAD~2")
		run(t, work, "push", "--quiet", "origin", "main", "v1")
	}
	return base, added
}

// historyCheckout is a run of list, the target acme/shop then further repositories, each
// with n commits above [remote]'s two, fetched at the head of acme/shop's main and switched
// to the run's branch. It returns the working folder, the branch, the folder of the
// repositories and the commits of [longRemotes].
func historyCheckout(t *testing.T, list string, n int) (string, *WorkBranch, string, map[string][]string) {
	t.Helper()
	needGit(t)
	base, added := longRemotes(t, list, n)
	dir := emptyFolder(t)
	shop := added["acme/shop"]
	b := fetchBranchAt(t, dir, list, shop[len(shop)-1], nil)
	if _, err := switchTo(dir, b); err != nil {
		t.Fatal(err)
	}
	return dir, b, base, added
}

// fetchHistory is [FetchHistory] of the repository r of b in dir through [testProxy].
func fetchHistory(dir string, b *WorkBranch, r WorkRepository, step, limit int, commits ...string) (string, error) {
	return FetchHistory(context.Background(), dir, os.Environ(), b, r, testProxy, step, limit, commits...)
}

// isAncestor reports whether git merge-base --is-ancestor of ancestor and HEAD exits 0 in
// the repository at dir.
func isAncestor(t *testing.T, dir, ancestor string) bool {
	t.Helper()
	return gitRuns(dir, "merge-base", "--is-ancestor", ancestor, "HEAD") == nil
}

// gitRuns runs git in dir with no configuration of the machine and returns its error.
func gitRuns(dir string, args ...string) error {
	c := exec.Command("git", args...)
	c.Dir = dir
	c.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+os.DevNull)
	return c.Run()
}

// fetchHead is the content of FETCH_HEAD of the checkout at dir, "" with none.
func fetchHead(dir string) string {
	data, _ := os.ReadFile(filepath.Join(dir, ".git", "FETCH_HEAD"))
	return string(data)
}

// TestMergeBasesWithIsTheBaseOfAnEarlierCommit is a branch cut from main's second commit, whose
// checks were locked at its first commit and which then merged main's head. The checkout has the
// history down to the lock's commit, and not the commit that the branch was cut from: the merge
// base of the lock's commit and main's head is that commit, and the checkout then has it. A
// commit with no common history has none.
func TestMergeBasesWithIsTheBaseOfAnEarlierCommit(t *testing.T) {
	needGit(t)
	base, added := longRemotes(t, "acme/shop", 10)
	main := added["acme/shop"]
	work := t.TempDir()
	run(t, work, "clone", "--quiet", "--", filepath.Join(base, "acme", "shop.git"), ".")
	run(t, work, "checkout", "--quiet", "--orphan", "other")
	run(t, work, "commit", "--quiet", "-m", "other")
	other := run(t, work, "rev-parse", "HEAD")
	run(t, work, "checkout", "--quiet", "-b", "work", main[1])
	write(t, filepath.Join(work, "check.txt"), "check\n")
	run(t, work, "add", "-A")
	run(t, work, "commit", "--quiet", "-m", "lock")
	lock := run(t, work, "rev-parse", "HEAD")
	run(t, work, "merge", "--quiet", "--no-ff", "-m", "merge", main[9])
	run(t, work, "push", "--quiet", "origin", "work", "other")
	head, forge := run(t, work, "rev-parse", "HEAD"), filepath.Join(base, "acme", "shop.git")
	dir := t.TempDir()
	run(t, dir, "init", "--quiet")
	run(t, dir, "fetch", "--quiet", "--no-tags", "--depth=1", "--", "file://"+forge, head)
	b, r := &WorkBranch{system: "git.example.com"}, WorkRepository{Path: "acme/shop", Dir: ".", Commit: head}
	if missing, err := fetchHistory(dir, b, r, 1, 2000, lock); missing != "" || err != nil {
		t.Fatalf("the history down to the lock's commit: %q, %v", missing, err)
	}
	if gitRuns(dir, "cat-file", "-e", main[1]) == nil {
		t.Fatal("the checkout has the old base before; the test needs one that lacks it")
	}
	got, err := MergeBasesWith(t.Context(), dir, os.Environ(), b, r, testProxy, main[9], lock)
	if err != nil || !slices.Equal(got, []string{main[1]}) {
		t.Errorf("the bases are %q, %v, want the commit that the branch was cut from, %s", got, err, main[1])
	}
	if gitRuns(dir, "cat-file", "-e", main[1]) != nil {
		t.Error("the checkout lacks the old base")
	}
	run(t, dir, "fetch", "--quiet", "--no-tags", "--", forge, other)
	if got, err := MergeBasesWith(t.Context(), dir, os.Environ(), b, r, testProxy, main[9], other); err != nil || len(got) != 0 {
		t.Errorf("the bases with no common history are %q, %v, want none", got, err)
	}
}

// TestFetchHistoryReachesEachBaseAndStaysShallow is a run's checkout and a further
// repository's, each fetched at depth one, with a commit six below the head as the base and,
// in the run's checkout, a commit three below as the lock's commit. After the fetch of
// their history, two commits at a time, git finds each as an ancestor of the head, each
// checkout is still shallow, and its refs and FETCH_HEAD are as before.
func TestFetchHistoryReachesEachBaseAndStaysShallow(t *testing.T) {
	dir, b, _, added := historyCheckout(t, "acme/shop,acme/lib", 10)
	shop, lib := b.Repositories[0], b.Repositories[1]
	shopBase, lock, libBase := added["acme/shop"][3], added["acme/shop"][6], added["acme/lib"][3]
	libDir := filepath.Join(dir, filepath.FromSlash(lib.Dir))
	for _, c := range []struct{ dir, commit string }{{dir, shopBase}, {dir, lock}, {libDir, libBase}} {
		if isAncestor(t, c.dir, c.commit) {
			t.Fatalf("%s is an ancestor before the fetch; the test needs a shallow checkout", c.commit)
		}
	}
	// refs is the refs and FETCH_HEAD of each checkout before the fetch.
	refs := map[string]string{}
	for _, d := range []string{dir, libDir} {
		refs[d] = run(t, d, "for-each-ref") + "\n" + fetchHead(d)
	}

	if missing, err := fetchHistory(dir, b, shop, 2, 2000, shopBase, lock); missing != "" || err != nil {
		t.Fatalf("the run's checkout: %q, %v", missing, err)
	}
	if missing, err := fetchHistory(dir, b, lib, 2, 2000, libBase); missing != "" || err != nil {
		t.Fatalf("the further repository: %q, %v", missing, err)
	}
	for _, c := range []struct{ dir, commit string }{{dir, shopBase}, {dir, lock}, {libDir, libBase}} {
		if !isAncestor(t, c.dir, c.commit) {
			t.Errorf("%s is not an ancestor of HEAD in %s", c.commit, c.dir)
		}
	}
	for d, before := range refs {
		if _, err := os.Stat(filepath.Join(d, ".git", "shallow")); err != nil {
			t.Errorf("%s is not shallow: %v", d, err)
		}
		if got := run(t, d, "for-each-ref") + "\n" + fetchHead(d); got != before {
			t.Errorf("the refs or FETCH_HEAD of %s changed:\n%s\nwant\n%s", d, got, before)
		}
	}
	// The commits below the base are still absent: the fetches went no deeper than one step.
	if gitRuns(dir, "cat-file", "-e", added["acme/shop"][1]+"^{commit}") == nil {
		t.Error("the run's checkout has a commit two below the base")
	}
}

// TestFetchHistoryFetchesNothingWhenEachCommitIsAnAncestor is a base that is the head: the
// call fetches nothing, so it ends with no error after the forge's repository is gone.
func TestFetchHistoryFetchesNothingWhenEachCommitIsAnAncestor(t *testing.T) {
	dir, b, base, _ := historyCheckout(t, "acme/shop", 2)
	shop := b.Repositories[0]
	if err := os.Rename(filepath.Join(base, "acme", "shop.git"), filepath.Join(base, "acme", "gone.git")); err != nil {
		t.Fatal(err)
	}
	if missing, err := fetchHistory(dir, b, shop, 2, 2000, shop.Commit); missing != "" || err != nil {
		t.Errorf("a base at the head: %q, %v", missing, err)
	}
	if missing, err := fetchHistory(dir, b, shop, 2, 2000, "not-a-commit", strings.ToUpper(shop.Commit)); missing != "" || err != nil {
		t.Errorf("ids that are no full lowercase id: %q, %v", missing, err)
	}
}

// TestFetchHistoryStopsAtTheLimit is a base six commits below the head with a limit of four:
// it returns the base, and the checkout stays shallow.
func TestFetchHistoryStopsAtTheLimit(t *testing.T) {
	dir, b, _, added := historyCheckout(t, "acme/shop", 10)
	shopBase := added["acme/shop"][3]
	missing, err := fetchHistory(dir, b, b.Repositories[0], 2, 4, shopBase)
	if err != nil || missing != shopBase {
		t.Fatalf("got %q, %v; want the base %s", missing, err, shopBase)
	}
	if isAncestor(t, dir, shopBase) {
		t.Error("the base is an ancestor: the fetch went past the limit")
	}
	if got := run(t, dir, "rev-list", "--count", "HEAD"); got != "5" {
		t.Errorf("the checkout has %s commits below and at the head, want 5", got)
	}
}

// TestFetchHistoryStopsOnACommitOffTheHistory is a further repository whose base is on
// another branch: the fetches reach the start of the history, and it returns the base.
func TestFetchHistoryStopsOnACommitOffTheHistory(t *testing.T) {
	dir, b, base, _ := historyCheckout(t, "acme/shop,acme/lib", 3)
	work := t.TempDir()
	run(t, work, "clone", "--quiet", "--", filepath.Join(base, "acme", "lib.git"), ".")
	run(t, work, "checkout", "--quiet", "-b", "side", "HEAD~2")
	write(t, filepath.Join(work, "side.txt"), "side\n")
	run(t, work, "add", "-A")
	run(t, work, "commit", "--quiet", "-m", "side")
	side := run(t, work, "rev-parse", "HEAD")
	run(t, work, "push", "--quiet", "origin", "side")
	missing, err := fetchHistory(dir, b, b.Repositories[1], 2, 2000, side)
	if err != nil || missing != side {
		t.Fatalf("got %q, %v; want the side commit %s", missing, err, side)
	}
	libDir := filepath.Join(dir, filepath.FromSlash(b.Repositories[1].Dir))
	if got := run(t, libDir, "rev-list", "--count", "HEAD"); got != "5" {
		t.Errorf("the further repository has %s commits, want its whole history of 5", got)
	}
}

// TestFetchHistoryStopsOnAFailedFetch is a forge whose repository is gone after the fetch of
// the checkout: the first line has the fix, the second git's line.
func TestFetchHistoryStopsOnAFailedFetch(t *testing.T) {
	dir, b, base, added := historyCheckout(t, "acme/shop", 4)
	if err := os.Rename(filepath.Join(base, "acme", "shop.git"), filepath.Join(base, "acme", "gone.git")); err != nil {
		t.Fatal(err)
	}
	_, err := fetchHistory(dir, b, b.Repositories[0], 2, 2000, added["acme/shop"][0])
	want := "Take the work item in again: the fetch of the history of repository acme/shop failed.\n" +
		"  git fetch below commit " + b.Repositories[0].Commit[:12] + " from git.example.com failed: "
	if err == nil || !strings.HasPrefix(err.Error(), want) {
		t.Errorf("got %v\nwant the prefix %s", err, want)
	}
}

// TestAFailedFetchOfTheBranchHistoryStopsTheRun is the fetch of a branch's history down to its
// base from a repository that is gone: the stop has FetchHistory's text and the code is used.
func TestAFailedFetchOfTheBranchHistoryStopsTheRun(t *testing.T) {
	dir, b, base, added := historyCheckout(t, "acme/shop", 4)
	shop := added["acme/shop"]
	b.Version, b.Base = versionOf("acme/shop", shop[3]), &BranchBase{Commit: shop[0]}
	if err := os.Rename(filepath.Join(base, "acme", "shop.git"), filepath.Join(base, "acme", "gone.git")); err != nil {
		t.Fatal(err)
	}
	err := fetchBranchHistory(context.Background(), dir, os.Environ(), b, testProxy)
	want := "Take the work item in again: the fetch of the history of repository acme/shop failed.\n" +
		"  git fetch below commit " + shop[3][:12] + " from git.example.com failed: "
	if err == nil || !strings.HasPrefix(err.Error(), want) || !strings.HasSuffix(err.Error(), "; the code is used") {
		t.Errorf("got %v\nwant the prefix %s and the end ; the code is used", err, want)
	}
}

// TestFetchHistoryFromABranchCommitAboveTheTargetVersion is Verify's checkout: the run
// starts at a commit of the work item's branch, one above the target version, which is the
// fifth of ten commits on main. A base and a lock's commit below the target version become
// ancestors of the head, and the checkout stays shallow.
func TestFetchHistoryFromABranchCommitAboveTheTargetVersion(t *testing.T) {
	needGit(t)
	base, added := longRemotes(t, "acme/shop", 10)
	shop := added["acme/shop"]
	// The fetch of the branch's history takes one commit, its base, and leaves the rest.
	old := branchHistoryStep
	branchHistoryStep = 1
	t.Cleanup(func() { branchHistoryStep = old })
	head := branchCommit(t, base, "acme/shop", shop[4], func(work string) {
		write(t, filepath.Join(work, "branch.txt"), "branch\n")
	})
	dir := emptyFolder(t)
	b := fetchBranchAt(t, dir, "acme/shop", shop[4], versionOf("acme/shop", head))
	if _, err := switchTo(dir, b); err != nil {
		t.Fatal(err)
	}
	r := b.Repositories[0]
	if r.Commit != head {
		t.Fatalf("the checkout is at %s, want the branch commit %s", r.Commit, head)
	}
	if missing, err := fetchHistory(dir, b, r, 2, 2000, shop[0], shop[2]); missing != "" || err != nil {
		t.Fatalf("got %q, %v", missing, err)
	}
	for _, id := range []string{shop[0], shop[2]} {
		if !isAncestor(t, dir, id) {
			t.Errorf("%s is not an ancestor of the branch commit", id)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, ".git", "shallow")); err != nil {
		t.Errorf("the checkout is not shallow: %v", err)
	}
}

// TestFetchHistoryFollowsEachParentOfAMerge is a base six commits down a branch that main
// merged, two commits below the head: the fetches reach it through the merge's second
// parent.
func TestFetchHistoryFollowsEachParentOfAMerge(t *testing.T) {
	needGit(t)
	base := t.TempDir()
	remote(t, base, "acme/shop", "main", nil)
	work := t.TempDir()
	run(t, work, "clone", "--quiet", "--", filepath.Join(base, "acme", "shop.git"), ".")
	run(t, work, "checkout", "--quiet", "-b", "side")
	var side []string
	for i := range 6 {
		write(t, filepath.Join(work, "side.txt"), fmt.Sprintf("%d\n", i))
		run(t, work, "add", "-A")
		run(t, work, "commit", "--quiet", "-m", fmt.Sprintf("side %d", i))
		side = append(side, run(t, work, "rev-parse", "HEAD"))
	}
	run(t, work, "checkout", "--quiet", "main")
	write(t, filepath.Join(work, "main.txt"), "main\n")
	run(t, work, "add", "-A")
	run(t, work, "commit", "--quiet", "-m", "main")
	run(t, work, "merge", "--quiet", "--no-ff", "-m", "merge side", "side")
	write(t, filepath.Join(work, "after.txt"), "after\n")
	run(t, work, "add", "-A")
	run(t, work, "commit", "--quiet", "-m", "after")
	run(t, work, "push", "--quiet", "origin", "main")
	dir := emptyFolder(t)
	b := fetchBranchAt(t, dir, "acme/shop", run(t, work, "rev-parse", "HEAD"), nil)
	if _, err := switchTo(dir, b); err != nil {
		t.Fatal(err)
	}
	if missing, err := fetchHistory(dir, b, b.Repositories[0], 2, 2000, side[0]); missing != "" || err != nil {
		t.Fatalf("got %q, %v", missing, err)
	}
	if !isAncestor(t, dir, side[0]) {
		t.Errorf("the first commit of the merged branch is not an ancestor of the head")
	}
}

// TestFetchHistoryStopsWhenAFurtherHeadMovedOnProtocolZero is a forge that speaks git
// protocol version 0 alone and takes no request for a commit that no branch has at its
// tip: after the further repository's default branch moves past the head that the run
// cloned, the fetch of that head by its id fails, and the call returns the line of a
// failed fetch for that repository.
func TestFetchHistoryStopsWhenAFurtherHeadMovedOnProtocolZero(t *testing.T) {
	dir, b, base, added := historyCheckout(t, "acme/shop,acme/lib", 3)
	work := t.TempDir()
	run(t, work, "clone", "--quiet", "--", filepath.Join(base, "acme", "lib.git"), ".")
	write(t, filepath.Join(work, "moved.txt"), "moved\n")
	run(t, work, "add", "-A")
	run(t, work, "commit", "--quiet", "-m", "moved")
	run(t, work, "push", "--quiet", "origin", "main")
	old := protocols
	protocols = append(slices.Clone(protocols), "-c", "protocol.version=0")
	t.Cleanup(func() { protocols = old })
	lib := b.Repositories[1]
	missing, err := fetchHistory(dir, b, lib, 2, 2000, added["acme/lib"][0])
	want := "Take the work item in again: the fetch of the history of repository acme/lib failed.\n" +
		"  git fetch below commit " + lib.Commit[:12] + " from git.example.com failed: "
	if missing != "" || err == nil || !strings.HasPrefix(err.Error(), want) || !strings.Contains(err.Error(), "unadvertised object") {
		t.Errorf("got %q, %v\nwant the prefix %s and git's line on an unadvertised object", missing, err, want)
	}
}

// branchPast is acme/shop with qory/wi_1 five commits above the first commit of main, and,
// when moved is true, a second commit on main. It sets [branchHistoryStep] to 2, so the fetch
// of the branch's history takes several steps, and returns the first commit of main, the
// oldest and the newest commit of the branch, and main's head.
func branchPast(t *testing.T, moved bool) (root, oldest, draft, tip string) {
	t.Helper()
	old := branchHistoryStep
	branchHistoryStep = 2
	t.Cleanup(func() { branchHistoryStep = old })
	_, id := mergeRemote(t, func(g *graph) {
		first := g.commit("main", map[string]string{"a.txt": "0\n"})
		g.chain("qory/wi_1", first, 5, "b.txt")
		if moved {
			g.commit("main", map[string]string{"a.txt": "1\n"}, first)
		}
	})
	tip = id(1)
	if moved {
		tip = id(7)
	}
	return id(1), id(2), id(6), tip
}

// TestTheWorkingFolderHasTheBranchDownToItsBase is a branch five commits above its base: after
// the fetch, its oldest commit is in the history of HEAD of the working folder, whether main
// moved or not.
func TestTheWorkingFolderHasTheBranchDownToItsBase(t *testing.T) {
	for name, moved := range map[string]bool{"main moved": true, "main at the base": false} {
		t.Run(name, func(t *testing.T) {
			root, oldest, draft, tip := branchPast(t, moved)
			dir, b := mergeCheckout(t, tip, draft)
			if b.Base == nil || b.Base.Commit != root {
				t.Fatalf("the base is %+v, want %s", b.Base, root)
			}
			if !isAncestor(t, dir, oldest) {
				t.Errorf("the oldest commit %s of the branch is not in the history of HEAD", oldest)
			}
		})
	}
}

// TestTheWorkingFolderKeepsTheBranchAfterTheBaseStep is the branch of
// [TestTheWorkingFolderHasTheBranchDownToItsBase] after [MergeBase]: a merge of main's new
// head, a branch that is current, and a base branch that is gone at the forge. Each leaves the
// oldest commit of the branch in the history of HEAD.
func TestTheWorkingFolderKeepsTheBranchAfterTheBaseStep(t *testing.T) {
	for name, c := range map[string]struct {
		moved, gone bool
		want        MergeState
	}{
		"merged":  {moved: true, want: MergeMerged},
		"current": {want: MergeCurrent},
		"no base": {gone: true},
	} {
		t.Run(name, func(t *testing.T) {
			root, oldest, draft, tip := branchPast(t, c.moved)
			dir, b := mergeCheckout(t, root, draft)
			if c.gone {
				run(t, filepath.Join(filepath.FromSlash(strings.TrimPrefix(baseURL, "file://")), "acme", "shop.git"), "update-ref", "-d", "refs/heads/main")
			}
			got, err := mergeBase(dir, b)
			if err != nil {
				t.Fatal(err)
			}
			if got.State != c.want {
				t.Fatalf("the state is %v, want %v; main's head is %s", got.State, c.want, tip)
			}
			if !isAncestor(t, dir, oldest) {
				t.Errorf("the oldest commit %s of the branch is not in the history of HEAD", oldest)
			}
		})
	}
}
