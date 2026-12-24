package preparation

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// fallbackRef is the branch of the work item that a test of change requests has.
const fallbackRef = "qory/wi_01"

// testCollection is the collection of acme/shop in the tests of change requests.
const testCollection = "R_1001"

// crRemote makes acme/shop, bare, with main and the branches of a person: each name of
// branches gets a commit with the file <name>.txt on top of main. It returns the folder of
// the remotes and main's head.
func crRemote(t *testing.T, branches ...string) (base, main string) {
	t.Helper()
	needGit(t)
	base = t.TempDir()
	remote(t, base, "acme/shop", "main", nil)
	bare := filepath.Join(base, "acme", "shop.git")
	run(t, bare, "config", "http.receivepack", "true")
	main = run(t, bare, "rev-parse", "main")
	for _, name := range branches {
		personPush(t, base, "main", name, name+".txt", name+"\n")
	}
	return base, main
}

// personPush is a person's push to branch of acme/shop: a commit with file at content on
// top of from, a branch at the forge. It returns the commit.
func personPush(t *testing.T, base, from, branch, file, content string) string {
	t.Helper()
	work := t.TempDir()
	run(t, work, "clone", "--quiet", filepath.Join(base, "acme", "shop.git"), ".")
	run(t, work, "checkout", "--quiet", "-B", branch, "origin/"+from)
	write(t, filepath.Join(work, filepath.FromSlash(file)), content)
	run(t, work, "add", "-A")
	run(t, work, "commit", "--quiet", "-m", "a person's commit to "+branch)
	run(t, work, "push", "--quiet", "origin", "HEAD:refs/heads/"+branch)
	return run(t, work, "rev-parse", "HEAD")
}

// headAt is the head of branch of acme/shop under base, "" when it is not there.
func headAt(t *testing.T, base, branch string) string {
	t.Helper()
	out, err := hostRunner(nil)(context.Background(), filepath.Join(base, "acme", "shop.git"), "rev-parse", "--verify", "--quiet", "refs/heads/"+branch)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(out)
}

// onListed fetches acme/shop at main's head, main, with the folders listed, and switches to
// the branches. The working folder's branch is the write_path of the listed "." when there
// is one, else qory/wi_01.
func onListed(t *testing.T, main string, listed ...Listed) (string, *WorkBranch, string) {
	t.Helper()
	dir := emptyFolder(t)
	b := &WorkBranch{Ref: fallbackRef, Place: fallbackRef, Collection: testCollection, Fallback: fallbackRef}
	for _, l := range listed {
		if l.Dir == "." {
			b.Ref = l.WritePath
		}
	}
	line, err := fetchListAt(t, dir, "acme/shop", Target{System: "git.example.com", Path: "acme/shop", Version: main, Branch: b, Listed: listed})
	if err != nil {
		t.Fatal(err)
	}
	switched, err := switchTo(dir, b)
	if err != nil {
		t.Fatal(err)
	}
	return dir, b, line + "\n" + switched
}

// listedAt is the [Listed] of write_path of acme/shop, in the working folder for dir ".",
// else in the folder of name.
func listedAt(name, dir, writePath, baseRef string) Listed {
	if dir != "." {
		dir = ChangeRequests + "/" + name
	}
	return Listed{Name: name, Ref: "#" + name, Path: "acme/shop", Dir: dir, WritePath: writePath, BaseRefs: []string{baseRef}, Collection: testCollection}
}

// TestARunWorksOnAPersonsBranchAndPushesToIt is a change request in the working folder: the
// run starts at the head of the person's branch, not at main, and its push fast-forwards
// that branch alone. qory/wi_01 is never created.
func TestARunWorksOnAPersonsBranchAndPushesToIt(t *testing.T) {
	base, main := crRemote(t, "pr-34")
	start := headAt(t, base, "pr-34")
	dir, b, lines := onListed(t, main, listedAt("r-34", ".", "pr-34", ""))
	if got := run(t, dir, "rev-parse", "HEAD"); got != start {
		t.Fatalf("the run starts at %s, want the person's head %s", got, start)
	}
	if got := run(t, dir, "symbolic-ref", "--short", "HEAD"); got != "pr-34" {
		t.Errorf("the working folder is on %s", got)
	}
	if !strings.Contains(lines, "qory run: on branch pr-34 at "+start[:12]) {
		t.Errorf("the lines are %q", lines)
	}
	write(t, filepath.Join(dir, "work.txt"), "the run's work\n")
	_, report, err := pushOf(dir, b)
	if err != nil {
		t.Fatal(err)
	}
	head := run(t, dir, "rev-parse", "HEAD")
	if got := headAt(t, base, "pr-34"); got != head {
		t.Errorf("pr-34 is at %s, want the run's push %s", got, head)
	}
	if run(t, dir, "rev-parse", head+"^") != start {
		t.Error("the push is no fast-forward of the person's branch")
	}
	if got := headAt(t, base, fallbackRef); got != "" {
		t.Errorf("%s was created at %s", fallbackRef, got)
	}
	if !strings.Contains(report, "qory run: pushed pr-34 to acme/shop at "+head[:12]) {
		t.Errorf("the push printed %q", report)
	}
}

// TestAPersonsBranchThatIsGoneStopsTheFetch is a change request whose write_path is not at
// the forge: the fetch stops, and no branch is created.
func TestAPersonsBranchThatIsGoneStopsTheFetch(t *testing.T) {
	base, main := crRemote(t)
	dir := emptyFolder(t)
	b := &WorkBranch{Ref: "pr-34", Fallback: fallbackRef}
	_, err := fetchListAt(t, dir, "acme/shop", Target{System: "git.example.com", Path: "acme/shop", Version: main, Branch: b,
		Listed: []Listed{listedAt("r-34", ".", "pr-34", "")}})
	want := fmt.Sprintf(textNoListedBranch, "pr-34", "acme/shop", "#r-34")
	if err == nil || err.Error() != want {
		t.Errorf("the fetch: %v\nwant %s", err, want)
	}
	if headAt(t, base, "pr-34") != "" {
		t.Error("the branch was created")
	}
}

// TestABranchNameGitDoesNotTakeStopsBeforeAnyFetch is a write_path or a base_ref that is an
// option, HEAD, or a name that git check-ref-format refuses: the run stops before git sees
// it.
func TestABranchNameGitDoesNotTakeStopsBeforeAnyFetch(t *testing.T) {
	_, main := crRemote(t)
	for _, c := range []struct{ member, writePath, baseRef string }{
		{"write_path", "-x", ""},
		{"write_path", "HEAD", ""},
		{"write_path", "a..b", ""},
		{"write_path", "@{-1}", ""},
		{"base_ref", "pr-34", "--upload-pack=x"},
		{"base_ref", "pr-34", "a b"},
	} {
		dir := emptyFolder(t)
		b := &WorkBranch{Ref: c.writePath, Fallback: fallbackRef}
		_, err := fetchListAt(t, dir, "acme/shop", Target{System: "git.example.com", Path: "acme/shop", Version: main, Branch: b,
			Listed: []Listed{listedAt("r-34", ".", c.writePath, c.baseRef)}})
		bad := c.writePath
		if c.member == "base_ref" {
			bad = c.baseRef
		}
		want := fmt.Sprintf(textBadBranchName, "#r-34", c.member, shownPath(bad))
		if err == nil || err.Error() != want {
			t.Errorf("%s %q: %v", c.member, bad, err)
		}
		if _, err := os.Stat(filepath.Join(dir, "README.md")); err == nil {
			t.Errorf("%s %q: the fetch ran", c.member, bad)
		}
	}
}

// TestAWritePlaceQoryDoesNotWriteStopsBeforeTheBranchFetch is a write place that is no branch
// name, has no qory/ prefix, or is a branch that changes merge into: the default branch or a
// base_ref. The run stops before the branch is fetched, and the line names the place.
func TestAWritePlaceQoryDoesNotWriteStopsBeforeTheBranchFetch(t *testing.T) {
	_, main := crRemote(t)
	for _, c := range []struct {
		place  string
		listed []Listed
		want   string
	}{
		{"-x", nil, fmt.Sprintf(textBadPlace, "-x")},
		{"HEAD", nil, fmt.Sprintf(textBadPlace, "HEAD")},
		{"qory/a..b", nil, fmt.Sprintf(textBadPlace, "qory/a..b")},
		{"wi_01", nil, fmt.Sprintf(textPlaceNotQory, placeWhat, "wi_01")},
		{"main", nil, fmt.Sprintf(textPlaceNotQory, placeWhat, "main")},
		{"qory/release", []Listed{listedAt("r-34", "", "pr-34", "qory/release")}, fmt.Sprintf(textPlaceIsBase, placeWhat, "qory/release")},
	} {
		dir := emptyFolder(t)
		b := &WorkBranch{Ref: c.place, Place: c.place}
		_, err := fetchListAt(t, dir, "acme/shop", Target{System: "git.example.com", Path: "acme/shop", Version: main, Branch: b, Listed: c.listed})
		if err == nil || err.Error() != c.want {
			t.Errorf("place %q: %v\nwant %s", c.place, err, c.want)
		}
		if _, err := os.Stat(filepath.Join(dir, "README.md")); err == nil {
			t.Errorf("place %q: the fetch ran", c.place)
		}
	}
}

// TestAWritePlaceThatIsTheDefaultBranchStops is a write place under qory/ that is the default
// branch of the target's repository: the run stops once the fetch has read the default
// branch, before the work branch is fetched.
func TestAWritePlaceThatIsTheDefaultBranchStops(t *testing.T) {
	needGit(t)
	base := t.TempDir()
	remote(t, base, "acme/shop", "qory/main", nil)
	main := run(t, filepath.Join(base, "acme", "shop.git"), "rev-parse", "qory/main")
	dir := emptyFolder(t)
	b := &WorkBranch{Ref: "qory/main", Place: "qory/main"}
	_, err := fetchListAt(t, dir, "acme/shop", Target{System: "git.example.com", Path: "acme/shop", Version: main, Branch: b})
	if want := fmt.Sprintf(textPlaceIsBase, placeWhat, "qory/main"); err == nil || err.Error() != want {
		t.Errorf("the fetch: %v\nwant %s", err, want)
	}
	if b.Repositories != nil {
		t.Errorf("the branch was fetched: %+v", b.Repositories)
	}
}

// TestTwoChangeRequestsOfOneRepositoryHaveTwoFolders is two change requests of acme/shop:
// one in the working folder, one in its folder under .qory/change-requests, each on its
// branch, which git status of the working folder does not list. A session that changes
// both pushes each folder to its branch, and the version has the working folder alone. A
// session that changes one pushes that one alone.
func TestTwoChangeRequestsOfOneRepositoryHaveTwoFolders(t *testing.T) {
	base, main := crRemote(t, "pr-34", "pr-35")
	other := listedAt("r-35", "", "pr-35", "")
	dir, b, lines := onListed(t, main, listedAt("r-34", ".", "pr-34", ""), other)
	folder := filepath.Join(dir, filepath.FromSlash(other.Dir))
	if got := run(t, folder, "symbolic-ref", "--short", "HEAD"); got != "pr-35" {
		t.Fatalf("the folder is on %s", got)
	}
	if _, err := os.Stat(filepath.Join(folder, "pr-35.txt")); err != nil {
		t.Errorf("the folder is not at the person's head: %v", err)
	}
	if want := "qory run: on branch pr-35 at " + headAt(t, base, "pr-35")[:12] + " in " + other.Dir; !strings.Contains(lines, want) {
		t.Errorf("the lines are %q, want %q", lines, want)
	}
	if got := run(t, dir, "status", "--porcelain"); got != "" {
		t.Errorf("git status of the working folder lists %q", got)
	}

	write(t, filepath.Join(dir, "a.txt"), "a\n")
	write(t, filepath.Join(folder, "b.txt"), "b\n")
	p, report, err := pushOf(dir, b)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := headAt(t, base, "pr-34"), run(t, dir, "rev-parse", "HEAD"); got != want {
		t.Errorf("pr-34 is at %s, want %s", got, want)
	}
	if got, want := headAt(t, base, "pr-35"), run(t, folder, "rev-parse", "HEAD"); got != want {
		t.Errorf("pr-35 is at %s, want %s", got, want)
	}
	if len(p.Repositories) != 1 || p.Repositories[0].Commit != headAt(t, base, "pr-34") {
		t.Errorf("the version is %+v, want the working folder's alone", p.Repositories)
	}
	// Each folder is reported by its place, the working folder on pr-34 included.
	if got := b.Landed(); len(got) != 2 || got[0].WritePath != "pr-34" || got[1].WritePath != "pr-35" || got[0].Collection != testCollection || got[1].Collection != testCollection {
		t.Errorf("landed %+v, want pr-34 and pr-35", got)
	}
	if got := b.RecordedPaths(); got != "" {
		t.Errorf("the recorded paths are %q, want none", got)
	}
	if !strings.Contains(report, "pushed pr-35 to acme/shop") {
		t.Errorf("the push printed %q", report)
	}

	before := headAt(t, base, "pr-34")
	write(t, filepath.Join(folder, "c.txt"), "c\n")
	if _, report, err = pushOf(dir, b); err != nil {
		t.Fatal(err)
	}
	if headAt(t, base, "pr-34") != before || strings.Contains(report, "pushed pr-34") {
		t.Errorf("a session that changed one folder pushed the other: %q", report)
	}
	if got, want := headAt(t, base, "pr-35"), run(t, folder, "rev-parse", "HEAD"); got != want {
		t.Errorf("pr-35 is at %s, want %s", got, want)
	}
}

// TestAFolderOfAChangeRequestIsMergedWithItsBase is the base merge of each folder: the
// working folder merges main, the default branch, as its change request has no base_ref;
// the folder of a change request with base_ref release-2 merges release-2 and moves no
// branch base; a folder whose change requests have different bases merges none and says so
// once.
func TestAFolderOfAChangeRequestIsMergedWithItsBase(t *testing.T) {
	base, main := crRemote(t, "pr-34", "pr-35", "pr-36")
	personPush(t, base, "main", "release-2", "release.txt", "release\n")
	newMain := personPush(t, base, "main", "main", "later.txt", "later\n")
	other := listedAt("r-35", "", "pr-35", "release-2")
	split := listedAt("r-36", "", "pr-36", "release-2")
	split.BaseRefs = append(split.BaseRefs, "")
	dir, b, lines := onListed(t, main, listedAt("r-34", ".", "pr-34", ""), other, split)
	if want := fmt.Sprintf(textDifferentBases, "pr-36"); !strings.Contains(lines, want) {
		t.Errorf("the lines are %q, want %q", lines, want)
	}
	cut := b.Base
	// The review reads each folder from its start to its head: both are the branch's head
	// at the forge before any push.
	for i, ref := range map[int]string{1: "pr-35", 2: "pr-36"} {
		r := b.Repositories[i]
		if want := headAt(t, base, ref); r.Start != want || r.Commit != want {
			t.Errorf("the folder of %s starts at %q with the head %q, want %s for both", ref, r.Start, r.Commit, want)
		}
	}
	if got := b.BaseIn(1); got == nil || got.Commit != main {
		t.Errorf("the base of the folder of release-2 is %+v, want %s, where pr-35 meets release-2", got, main)
	}
	if got := b.BaseIn(2); got != nil {
		t.Errorf("the folder with two bases has the base %+v", got)
	}
	results := make([]MergeResult, len(b.Repositories))
	for i := range b.Repositories {
		r, err := MergeFolder(context.Background(), dir, os.Environ(), b, i, testProxy)
		if err != nil {
			t.Fatal(err)
		}
		results[i] = r
	}
	if results[0].State != MergeMerged || results[0].BaseVersion != newMain {
		t.Errorf("the working folder: %+v, want main %s merged", results[0], newMain)
	}
	if results[1].State != MergeMerged || results[1].BaseVersion != headAt(t, base, "release-2") {
		t.Errorf("the folder of release-2: %+v", results[1])
	}
	if _, err := os.Stat(filepath.Join(dir, filepath.FromSlash(other.Dir), "release.txt")); err != nil {
		t.Errorf("release-2 is not merged into its folder: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, filepath.FromSlash(other.Dir), "later.txt")); err == nil {
		t.Error("main is merged into the folder of release-2")
	}
	if results[2].State != "" {
		t.Errorf("the folder with two bases: %+v", results[2])
	}
	if b.Base == nil || b.Base.Commit != newMain || cut == nil || cut.Commit == newMain {
		t.Errorf("the branch base is %+v after %+v; want main's head %s, moved by the working folder alone", b.Base, cut, newMain)
	}
	if got := b.BaseIn(1); got == nil || got.Commit != headAt(t, base, "release-2") {
		t.Errorf("the base of the folder of release-2 is %+v after its merge, want release-2's head", got)
	}
	// The review's diff of the folder starts at its base, which its git folder has.
	if got := b.BaseIn(1); got != nil {
		run(t, filepath.Join(dir, filepath.FromSlash(other.Dir)), "cat-file", "-e", got.Commit+"^{commit}")
	}
	b.DropMergeHistory()
}

// TestNoBaseRefIsTheDefaultBranch is a folder of two change requests, one with base_ref
// main, the default branch, and one with none: they have one base, and the folder merges
// main.
func TestNoBaseRefIsTheDefaultBranch(t *testing.T) {
	_, main := crRemote(t, "pr-35")
	shared := listedAt("r-35", "", "pr-35", "main")
	shared.BaseRefs = append(shared.BaseRefs, "")
	_, b, lines := onListed(t, main, shared)
	r := b.Repositories[len(b.Repositories)-1]
	if r.NoBase || BaseOf(r) != "main" || strings.Contains(lines, "no base merged") {
		t.Errorf("the folder is %+v\n%s", r, lines)
	}
}

// TestAWorkingFolderWithTwoBasesHasNoBranchBase is the working folder of two change requests
// with different bases: it merges no base and has no branch base, as any other such folder.
func TestAWorkingFolderWithTwoBasesHasNoBranchBase(t *testing.T) {
	base, main := crRemote(t, "pr-34")
	personPush(t, base, "main", "release-2", "release.txt", "release\n")
	split := listedAt("r-34", ".", "pr-34", "release-2")
	split.BaseRefs = append(split.BaseRefs, "")
	_, b, lines := onListed(t, main, split)
	if r := b.Repositories[0]; !r.NoBase || b.Base != nil || !strings.Contains(lines, fmt.Sprintf(textDifferentBases, "pr-34")) {
		t.Errorf("the working folder is %+v with the base %+v\n%s", r, b.Base, lines)
	}
}

// TestAFolderWhoseBranchSharesNoCommitWithItsBaseHasNoBranchBase is a change request whose
// branch starts at a commit with no parent and has no commit of main: the fetch goes on, and
// the folder has no branch base.
func TestAFolderWhoseBranchSharesNoCommitWithItsBaseHasNoBranchBase(t *testing.T) {
	base, main := crRemote(t)
	work := t.TempDir()
	run(t, work, "clone", "--quiet", filepath.Join(base, "acme", "shop.git"), ".")
	run(t, work, "checkout", "--quiet", "--orphan", "pr-35")
	write(t, filepath.Join(work, "apart.txt"), "apart\n")
	run(t, work, "add", "-A")
	run(t, work, "commit", "--quiet", "-m", "a commit with no parent")
	run(t, work, "push", "--quiet", "origin", "HEAD:refs/heads/pr-35")
	_, b, _ := onListed(t, main, listedAt("r-35", "", "pr-35", ""))
	if got := b.BaseIn(1); got != nil {
		t.Errorf("the folder has the branch base %+v, want none", got)
	}
}

// TestAConflictInOneFolderStaysInThatFolder is a merge of a base that conflicts in the
// folder of a change request: it stays open there, the working folder has no merge open,
// and the abort ends it.
func TestAConflictInOneFolderStaysInThatFolder(t *testing.T) {
	base, main := crRemote(t, "pr-35")
	personPush(t, base, "main", "release-2", "pr-35.txt", "release\n")
	other := listedAt("r-35", "", "pr-35", "release-2")
	dir, b, _ := onListed(t, main, other)
	r, err := MergeFolder(context.Background(), dir, os.Environ(), b, 1, testProxy)
	if err != nil {
		t.Fatal(err)
	}
	if r.State != MergeConflicted || !b.MergeOpen() || b.MergeStart() != "" {
		t.Fatalf("the merge: %+v, open %v, the working folder's merge start %q", r, b.MergeOpen(), b.MergeStart())
	}
	if got := b.ConflictedPathsIn(1); len(got) != 1 || got[0] != "pr-35.txt" {
		t.Errorf("the conflicts are %q", got)
	}
	if b.MergeStartIn(1) == "" || b.UnfinishedMergeCommitsIn(1) != nil {
		t.Errorf("the folder's merge start is %q, unfinished %q", b.MergeStartIn(1), b.UnfinishedMergeCommitsIn(1))
	}
	if err := AbortMerge(context.Background(), dir, os.Environ(), b); err != nil {
		t.Fatal(err)
	}
	if b.MergeOpen() {
		t.Error("the merge is still open")
	}
	b.DropMergeHistory()
}

// TestALaterRunStartsAtThePersonsBranch is a second run of a change request: it starts at
// the head of the branch, which has the first run's push, and works in the same folder.
func TestALaterRunStartsAtThePersonsBranch(t *testing.T) {
	_, main := crRemote(t, "pr-35")
	other := listedAt("r-35", "", "pr-35", "")
	dir, b, _ := onListed(t, main, other)
	folder := filepath.Join(dir, filepath.FromSlash(other.Dir))
	write(t, filepath.Join(folder, "first-run.txt"), "first\n")
	if _, _, err := pushOf(dir, b); err != nil {
		t.Fatal(err)
	}
	pushed := run(t, folder, "rev-parse", "HEAD")
	again, _, _ := onListed(t, main, other)
	if got := run(t, filepath.Join(again, filepath.FromSlash(other.Dir)), "rev-parse", "HEAD"); got != pushed {
		t.Errorf("the later run starts at %s, want the first run's push %s", got, pushed)
	}
}

// TestAPersonsBranchThatMovedIsMergedAndPushed is a person's push to the branch while the run
// worked, of a file the run did not change: qory merges it and pushes once more, plainly. The
// commits of the version leave out the person's.
func TestAPersonsBranchThatMovedIsMergedAndPushed(t *testing.T) {
	base, main := crRemote(t, "pr-34")
	dir, b, _ := onListed(t, main, listedAt("r-34", ".", "pr-34", ""))
	moved := personPush(t, base, "pr-34", "pr-34", "person.txt", "meanwhile\n")
	write(t, filepath.Join(dir, "work.txt"), "work\n")
	got, report, err := pushOf(dir, b)
	if err != nil {
		t.Fatalf("the push: %v\n%s", err, report)
	}
	head := headAt(t, base, "pr-34")
	if head != run(t, dir, "rev-parse", "HEAD") || run(t, dir, "rev-parse", head+"^2") != moved {
		t.Errorf("pr-34 is at %s, want the merge of %s", head, moved)
	}
	if !strings.Contains(report, "qory run: merged the new commits on pr-34 and pushed again.\n") {
		t.Errorf("the push printed %q", report)
	}
	for _, c := range got.Repositories[0].Commits {
		if c.Commit == moved {
			t.Errorf("the version lists the person's commit %s", moved)
		}
	}
	if got := headAt(t, base, fallbackRef); got != "" {
		t.Errorf("%s was created at %s", fallbackRef, got)
	}
}

// groupedAt is [listedAt] for a grouped change request: a branch that qory alone writes.
func groupedAt(name, writePath, baseRef string) Listed {
	l := listedAt(name, "", writePath, baseRef)
	l.Grouped = true
	return l
}

// TestAGroupedBranchThatIsNotThereIsCreatedFromItsBase is a grouped change request whose
// write_path is not at the forge: the folder starts at the head of its base, and the push
// creates the branch there with the run's commit on top.
func TestAGroupedBranchThatIsNotThereIsCreatedFromItsBase(t *testing.T) {
	base, main := crRemote(t)
	other := groupedAt("r-2", "qory/wi_2", "")
	dir, b, _ := onListed(t, main, other)
	folder := filepath.Join(dir, filepath.FromSlash(other.Dir))
	if got := run(t, folder, "rev-parse", "HEAD"); got != main {
		t.Fatalf("the folder starts at %s, want the base %s", got, main)
	}
	write(t, filepath.Join(folder, "work.txt"), "work\n")
	if _, report, err := pushOf(dir, b); err != nil {
		t.Fatalf("the push: %v\n%s", err, report)
	}
	head := run(t, folder, "rev-parse", "HEAD")
	if got := headAt(t, base, "qory/wi_2"); got != head || run(t, folder, "rev-parse", head+"^") != main {
		t.Errorf("qory/wi_2 is at %q, want the run's commit %s on %s", got, head, main)
	}
}

// TestAGroupedBranchThatMovedStopsThePush is a push to a grouped branch that moved while the
// run worked: qory merges nothing and pushes to no fallback, and the push stops as a head
// that changed.
func TestAGroupedBranchThatMovedStopsThePush(t *testing.T) {
	base, main := crRemote(t, "qory/wi_2")
	other := groupedAt("r-2", "qory/wi_2", "")
	dir, b, _ := onListed(t, main, other)
	moved := personPush(t, base, "qory/wi_2", "qory/wi_2", "other.txt", "meanwhile\n")
	write(t, filepath.Join(dir, filepath.FromSlash(other.Dir), "work.txt"), "work\n")
	_, report, err := pushOf(dir, b)
	var changed *HeadChanged
	if !errors.As(err, &changed) || changed.Head != moved {
		t.Fatalf("the push: %v, want the head %s that changed\n%s", err, moved, report)
	}
	if got := headAt(t, base, "qory/wi_2"); got != moved {
		t.Errorf("qory/wi_2 is at %s, want %s", got, moved)
	}
	if got := headAt(t, base, b.FallbackOf(b.Repositories[1])); got != "" {
		t.Errorf("the fallback was created at %s", got)
	}
}

// TestAGroupedBranchStartsAtItsRecordedHead is a grouped branch whose place has a push that
// Qory Apiary recorded, and a newer head at the forge: the folder starts at the recorded head,
// an entry of another place in the same repository moves nothing, and the push stops as a
// head that changed.
func TestAGroupedBranchStartsAtItsRecordedHead(t *testing.T) {
	base, main := crRemote(t, "qory/wi_2")
	recorded := headAt(t, base, "qory/wi_2")
	moved := personPush(t, base, "qory/wi_2", "qory/wi_2", "other.txt", "meanwhile\n")
	person := personPush(t, base, "qory/wi_2", "pr-34", "pr.txt", "a person's\n")
	other := groupedAt("r-2", "qory/wi_2", "")
	dir := emptyFolder(t)
	b := &WorkBranch{Ref: fallbackRef, Place: fallbackRef, Collection: testCollection, Fallback: fallbackRef, Pushed: []Landed{
		{System: "git.example.com", Path: "acme/shop", Commit: recorded, Collection: testCollection, WritePath: "qory/wi_2"},
		{System: "git.example.com", Path: "acme/shop", Commit: person, Collection: testCollection, WritePath: "pr-34"},
	}}
	if _, err := fetchListAt(t, dir, "acme/shop", Target{System: "git.example.com", Path: "acme/shop", Version: main, Branch: b, Listed: []Listed{other}}); err != nil {
		t.Fatal(err)
	}
	if _, err := switchTo(dir, b); err != nil {
		t.Fatal(err)
	}
	folder := filepath.Join(dir, filepath.FromSlash(other.Dir))
	if got := run(t, folder, "rev-parse", "HEAD"); got != recorded {
		t.Fatalf("the folder starts at %s, want the recorded head %s", got, recorded)
	}
	if got := run(t, dir, "rev-parse", "HEAD"); got != main {
		t.Errorf("the working folder starts at %s, want %s", got, main)
	}
	write(t, filepath.Join(folder, "work.txt"), "work\n")
	_, report, err := pushOf(dir, b)
	var changed *HeadChanged
	if !errors.As(err, &changed) || changed.Head != moved || changed.Expected != recorded {
		t.Fatalf("the push: %v, want the head %s that changed from %s\n%s", err, moved, recorded, report)
	}
}

// TestAGroupedBranchQoryDoesNotWriteStopsTheFetch is a grouped write_path with no qory/
// prefix, which the caller never sends as grouped, one that is a base_ref, and one that is the
// default branch: the fetch stops with the line that names the change request. A person's
// branch with no prefix passes, see [TestTwoChangeRequestsOfOneRepositoryHaveTwoFolders].
func TestAGroupedBranchQoryDoesNotWriteStopsTheFetch(t *testing.T) {
	needGit(t)
	base := t.TempDir()
	remote(t, base, "acme/shop", "qory/main", nil)
	main := run(t, filepath.Join(base, "acme", "shop.git"), "rev-parse", "qory/main")
	for _, c := range []struct {
		listed []Listed
		want   string
	}{
		{[]Listed{groupedAt("r-2", "shop-2", "")}, fmt.Sprintf(textPlaceNotQory, "change request #r-2", "shop-2")},
		{[]Listed{groupedAt("r-2", "qory/wi_2", ""), listedAt("r-34", "", "pr-34", "qory/wi_2")}, fmt.Sprintf(textPlaceIsBase, "change request #r-2", "qory/wi_2")},
		{[]Listed{groupedAt("r-2", "qory/main", "")}, fmt.Sprintf(textPlaceIsBase, "change request #r-2", "qory/main")},
	} {
		dir := emptyFolder(t)
		b := &WorkBranch{Ref: fallbackRef, Place: fallbackRef, Fallback: fallbackRef}
		_, err := fetchListAt(t, dir, "acme/shop", Target{System: "git.example.com", Path: "acme/shop", Version: main, Branch: b, Listed: c.listed})
		if err == nil || err.Error() != c.want {
			t.Errorf("%+v: %v\nwant %s", c.listed, err, c.want)
		}
	}
}

// TestAPersonsBranchThatMovedWithAChangeOfQoryKeepsTheRunsCommits is a person's push to the
// branch while the run worked, of a file under .qory, which conflicts with no file of the
// run: qory does not merge it, the working folder keeps the .qory that the run was composed
// from, the run's commits go to qory/<work item id>, and the line starts with the fix. A
// folder other than the working folder has no files of the run in .qory, and is merged.
func TestAPersonsBranchThatMovedWithAChangeOfQoryKeepsTheRunsCommits(t *testing.T) {
	base, main := crRemote(t, "pr-34", "pr-35")
	dir, b, _ := onListed(t, main, listedAt("r-34", ".", "pr-34", ""), listedAt("r-35", "", "pr-35", ""))
	start := b.Repositories[0].Commit
	folder := filepath.Join(dir, filepath.FromSlash(b.Repositories[1].Dir))
	moved := personPush(t, base, "pr-34", "pr-34", ".qory/harness/notes.md", "a person's\n")
	other := personPush(t, base, "pr-35", "pr-35", ".qory/harness/notes.md", "a person's\n")
	write(t, filepath.Join(dir, "work.txt"), "work\n")
	write(t, filepath.Join(folder, "work.txt"), "work\n")
	_, report, err := pushOf(dir, b)
	var changed *HeadChanged
	if !errors.As(err, &changed) || changed.Head != moved {
		t.Fatalf("the push: %v\n%s", err, report)
	}
	want := "qory run: Undo the changes to .qory on branch pr-34, then take the work item in again; the code is used\n" +
		"  The branch changed .qory after commit " + start[:12] + ". qory keeps the files of the run in .qory.\n" +
		"  The run's commits are on " + fallbackRef + "."
	if err.Error() != want {
		t.Errorf("the error is %q, want %q", err, want)
	}
	if headAt(t, base, "pr-34") != moved {
		t.Error("the person's branch moved")
	}
	head := run(t, dir, "rev-parse", "HEAD")
	if kept := headAt(t, base, fallbackRef); kept != head || run(t, dir, "rev-parse", head+"^") != start {
		t.Errorf("%s is at %q, want the run's commit %s on %s", fallbackRef, kept, head, start)
	}
	// The push to the fallback is reported for its place, and is no branch to delete.
	if got := b.Landed(); !slices.Contains(got, Landed{System: "git.example.com", Path: "acme/shop", Commit: head, Collection: testCollection, WritePath: fallbackRef}) {
		t.Errorf("landed %+v, want the push to %s", got, fallbackRef)
	}
	if got := b.RecordedPaths(); got != "" {
		t.Errorf("the recorded paths are %q, want none", got)
	}
	if got := run(t, dir, "ls-tree", "-r", "--name-only", "HEAD", "--", ".qory"); got != "" {
		t.Errorf(".qory of the working folder has %q, want no file", got)
	}
	if _, err := os.Stat(filepath.Join(dir, ".qory", "harness", "notes.md")); err == nil {
		t.Error("the person's file under .qory is in the working folder")
	}
	if got := headAt(t, base, "pr-35"); got == other || run(t, folder, "rev-parse", got+"^2") != other {
		t.Errorf("pr-35 is at %s, want the merge of %s\n%s", got, other, report)
	}
}

// TestAPersonsBranchThatMovedWithAConflictKeepsTheRunsCommits is a person's push to the
// branch while the run worked, of the file the run changed: qory aborts the merge, pushes the
// run's commits to qory/<work item id>, and ends with the head that changed. The person's
// branch keeps the person's head.
func TestAPersonsBranchThatMovedWithAConflictKeepsTheRunsCommits(t *testing.T) {
	base, main := crRemote(t, "pr-34")
	dir, b, _ := onListed(t, main, listedAt("r-34", ".", "pr-34", ""))
	moved := personPush(t, base, "pr-34", "pr-34", "work.txt", "the person's\n")
	write(t, filepath.Join(dir, "work.txt"), "the run's\n")
	_, report, err := pushOf(dir, b)
	var changed *HeadChanged
	if !errors.As(err, &changed) || changed.Head != moved {
		t.Fatalf("the push: %v\n%s", err, report)
	}
	want := "qory run: Merge pr-34 by hand: its new commits conflict with this run's.\n  The run's commits are on " + fallbackRef + "."
	if err.Error() != want {
		t.Errorf("the error is %q, want %q", err, want)
	}
	if headAt(t, base, "pr-34") != moved {
		t.Error("the person's branch moved")
	}
	kept := headAt(t, base, fallbackRef)
	if kept == "" || run(t, dir, "show", kept+":work.txt") != "the run's" {
		t.Errorf("%s is at %q", fallbackRef, kept)
	}
	if _, err := os.Stat(filepath.Join(dir, ".git", "MERGE_HEAD")); err == nil {
		t.Error("the merge is still open")
	}
}

// TestAPersonsBranchThatMovesTwiceKeepsTheRunsCommits is a person's branch that moves again
// after qory merged it: qory pushes the run's commits to qory/<work item id> and ends with
// the head that changed.
func TestAPersonsBranchThatMovesTwiceKeepsTheRunsCommits(t *testing.T) {
	base, main := crRemote(t, "pr-34")
	dir, b, _ := onListed(t, main, listedAt("r-34", ".", "pr-34", ""))
	personPush(t, base, "pr-34", "pr-34", "person.txt", "meanwhile\n")
	var again string
	before := caughtUp
	caughtUp = func() { again = personPush(t, base, "pr-34", "pr-34", "person-2.txt", "again\n") }
	t.Cleanup(func() { caughtUp = before })
	write(t, filepath.Join(dir, "work.txt"), "work\n")
	_, report, err := pushOf(dir, b)
	want := "qory run: Merge pr-34 by hand: it moved again during the push.\n  The run's commits are on " + fallbackRef + "."
	if !errors.As(err, new(*HeadChanged)) || err.Error() != want {
		t.Fatalf("the push: %v\n%s", err, report)
	}
	if headAt(t, base, "pr-34") != again {
		t.Error("the person's branch moved")
	}
	if kept := headAt(t, base, fallbackRef); kept == "" || run(t, dir, "show", kept+":work.txt") != "work" {
		t.Errorf("%s is at %q", fallbackRef, kept)
	}
}

// TestAPersonsBranchThatIsGoneKeepsTheRunsCommits is a person's branch deleted while the run
// worked, so the person's commits are on no branch of the forge: qory never creates the
// branch, fetches the history that the shallow checkout lacks, and pushes the run's commits
// to qory/<work item id>.
func TestAPersonsBranchThatIsGoneKeepsTheRunsCommits(t *testing.T) {
	base, main := crRemote(t, "pr-34")
	dir, b, _ := onListed(t, main, listedAt("r-34", ".", "pr-34", ""))
	run(t, filepath.Join(base, "acme", "shop.git"), "update-ref", "-d", "refs/heads/pr-34")
	write(t, filepath.Join(dir, "work.txt"), "work\n")
	_, _, err := pushOf(dir, b)
	want := "qory run: Push branch pr-34 again, then merge this run's commits into it: the branch is gone.\n  The run's commits are on " + fallbackRef + "."
	if !errors.As(err, new(*HeadChanged)) || err.Error() != want {
		t.Fatalf("the push: %v", err)
	}
	if headAt(t, base, "pr-34") != "" || headAt(t, base, fallbackRef) == "" {
		t.Error("the branches are wrong")
	}
}

// TestTwoFoldersOfOneRepositoryFallBackToTwoBranches is two change requests of one
// repository whose branches were deleted while the run worked: the working folder's commits
// go to qory/<work item id>, the other folder's to qory/<work item id>-<name>.
func TestTwoFoldersOfOneRepositoryFallBackToTwoBranches(t *testing.T) {
	base, main := crRemote(t, "pr-34", "pr-35")
	dir, b, _ := onListed(t, main, listedAt("r-34", ".", "pr-34", ""), listedAt("r-35", "", "pr-35", ""))
	bare := filepath.Join(base, "acme", "shop.git")
	run(t, bare, "update-ref", "-d", "refs/heads/pr-34")
	run(t, bare, "update-ref", "-d", "refs/heads/pr-35")
	write(t, filepath.Join(dir, "one.txt"), "one\n")
	write(t, filepath.Join(dir, ChangeRequests, "r-35", "two.txt"), "two\n")
	_, _, err := pushOf(dir, b)
	if !errors.As(err, new(*HeadChanged)) {
		t.Fatalf("the push: %v", err)
	}
	for branch, file := range map[string]string{fallbackRef: "one.txt", fallbackRef + "-r-35": "two.txt"} {
		head := headAt(t, base, branch)
		if head == "" || run(t, bare, "cat-file", "-t", head+":"+file) != "blob" {
			t.Errorf("%s is at %q, want the commit with %s", branch, head, file)
		}
		if !strings.Contains(err.Error(), "  The run's commits are on "+branch+".") {
			t.Errorf("the error %q lacks %s", err, branch)
		}
	}
}

// TestAChangeRequestsFolderIsRecordedForItsPlace is a run on qory/<work item id> with a change
// request in its folder, both with new commits: the record of pushed commits lists each by its
// place, so a later run on qory/<work item id> starts at the working folder's push, never at
// the change request's commit, though the newer entry is the change request's.
func TestAChangeRequestsFolderIsRecordedForItsPlace(t *testing.T) {
	base, main := crRemote(t, "pr-35")
	dir, b, _ := onListed(t, main, listedAt("r-35", "", "pr-35", ""))
	write(t, filepath.Join(dir, "one.txt"), "one\n")
	write(t, filepath.Join(dir, ChangeRequests, "r-35", "two.txt"), "two\n")
	if _, report, err := pushOf(dir, b); err != nil {
		t.Fatalf("the push: %v\n%s", err, report)
	}
	head := headAt(t, base, fallbackRef)
	want := []Landed{{System: "git.example.com", Path: "acme/shop", Commit: head, Collection: testCollection, WritePath: fallbackRef},
		{System: "git.example.com", Path: "acme/shop", Commit: headAt(t, base, "pr-35"), Collection: testCollection, WritePath: "pr-35"}}
	if got := b.Landed(); !slices.Equal(got, want) {
		t.Fatalf("the record is %+v, want %+v", got, want)
	}
	if got := b.RecordedPaths(); got != "acme/shop" {
		t.Errorf("the recorded paths are %q, want the working folder's alone", got)
	}
	later := &WorkBranch{Ref: fallbackRef, Place: fallbackRef, Collection: testCollection, Pushed: b.Landed(),
		Version: []Repository{{System: "git.example.com", Path: "acme/shop", Commit: main}}}
	again := emptyFolder(t)
	if _, err := fetchListAt(t, again, "acme/shop", Target{System: "git.example.com", Path: "acme/shop", Version: main, Branch: later}); err != nil {
		t.Fatal(err)
	}
	if _, err := switchTo(again, later); err != nil {
		t.Fatal(err)
	}
	if got := run(t, again, "rev-parse", "HEAD"); got != head {
		t.Errorf("the later run starts at %s, want %s", got, head)
	}
}

// TestTheBranchToDeleteIsNeverAChangeRequests is the fix for a push with no version stored,
// after a push of the working folder and of a change request's folder in one repository: it
// names qory/<work item id> and the repository once when the working folder is on that
// branch, and no repository when every folder pushed is a change request's.
func TestTheBranchToDeleteIsNeverAChangeRequests(t *testing.T) {
	for name, c := range map[string]struct {
		working  []Listed
		changes  []string
		recorded string
	}{
		"the working folder and a change request": {nil, []string{".", ChangeRequests + "/r-35"}, "acme/shop"},
		"a change request's folder alone":         {nil, []string{ChangeRequests + "/r-35"}, ""},
		"the working folder on a person's branch": {[]Listed{listedAt("r-34", ".", "pr-34", "")}, []string{".", ChangeRequests + "/r-35"}, ""},
	} {
		t.Run(name, func(t *testing.T) {
			_, main := crRemote(t, "pr-34", "pr-35")
			dir, b, _ := onListed(t, main, append(c.working, listedAt("r-35", "", "pr-35", ""))...)
			for _, folder := range c.changes {
				write(t, filepath.Join(dir, filepath.FromSlash(folder), "work.txt"), "work\n")
			}
			if _, report, err := pushOf(dir, b); err != nil {
				t.Fatalf("the push: %v\n%s", err, report)
			}
			if got := b.RecordedPaths(); got != c.recorded {
				t.Errorf("the paths of the branch to delete are %q, want %q; pushed %q", got, c.recorded, b.PushedPaths())
			}
			if want := "delete branch " + fallbackRef + " of acme/shop on git.example.com"; c.recorded != "" && b.DeleteBranch() != want {
				t.Errorf("the fix is %q, want %q", b.DeleteBranch(), want)
			}
		})
	}
}

// TestAPersonsBranchIsNeverReplaced is a person's push to the branch that a cancelled run's
// record lists: qory never replaces it with a lease, and merges it as any other push.
func TestAPersonsBranchIsNeverReplaced(t *testing.T) {
	base, main := crRemote(t, "pr-34")
	dir, b, _ := onListed(t, main, listedAt("r-34", ".", "pr-34", ""))
	moved := personPush(t, base, "pr-34", "pr-34", "person.txt", "meanwhile\n")
	b.Cancelled = []Landed{{System: "git.example.com", Path: "acme/shop", Commit: moved}}
	write(t, filepath.Join(dir, "work.txt"), "work\n")
	if _, report, err := pushOf(dir, b); err != nil {
		t.Fatalf("the push: %v\n%s", err, report)
	}
	if head := headAt(t, base, "pr-34"); run(t, dir, "merge-base", "--is-ancestor", moved, head) != "" {
		t.Error("the person's commit is gone from the branch")
	}
}

// TestALinkOnTheWayToAChangeRequestsFolderStopsEveryGit is an agent that moved .qory,
// .qory/change-requests or the folder of a change request out of the working folder and left
// a link to it there: the push, the merge of the base, the abort of a merge and the merge of
// a branch that moved each stop before any git runs in the folder, and the forge's branch
// stays where it is.
func TestALinkOnTheWayToAChangeRequestsFolderStopsEveryGit(t *testing.T) {
	ctx := context.Background()
	for _, link := range []string{".qory", ChangeRequests, ChangeRequests + "/r-35"} {
		t.Run(link, func(t *testing.T) {
			base, main := crRemote(t, "pr-35")
			dir, b, _ := onListed(t, main, listedAt("r-35", "", "pr-35", ""))
			folder := filepath.Join(dir, filepath.FromSlash(ChangeRequests), "r-35")
			write(t, filepath.Join(folder, "work.txt"), "work\n")
			start := headAt(t, base, "pr-35")
			linkOut(t, filepath.Join(dir, filepath.FromSlash(link)))
			want := fmt.Sprintf(causeGitLink, link)
			stops := func(step string, err error) {
				t.Helper()
				if err == nil || !strings.Contains(err.Error(), want) {
					t.Errorf("%s: %v, want a stop with %q", step, err, want)
				}
			}
			_, _, err := pushOf(dir, b)
			stops("the push", err)
			_, err = MergeFolder(ctx, dir, os.Environ(), b, 1, testProxy)
			stops("the merge of the base", err)
			_, _, err = b.catchUp(ctx, dir, os.Environ(), 1, folder, start, &HeadChanged{}, false, testProxy, testProxy, new(strings.Builder))
			stops("the merge of a branch that moved", err)
			b.Repositories[1].conflict.open = true
			stops("the abort", abortIn(ctx, dir, os.Environ(), b, 1))
			if got := headAt(t, base, "pr-35"); got != start {
				t.Errorf("pr-35 moved to %s", got)
			}
			if got := headAt(t, base, fallbackRef+"-r-35"); got != "" {
				t.Errorf("the forge has %s-r-35 at %s", fallbackRef, got)
			}
		})
	}
}

// behindQory is acme/shop whose main changed .qory after the person's branch pr-34 was cut,
// fetched at main's new head with pr-34 in the working folder, which merges baseRef, "" for
// main; mergesFirst is [WorkBranch.MergesFirst]. change, when not nil, is a person's push to
// pr-34 before the fetch. It returns the working folder, the branch, where pr-34 was cut,
// main's head, and the error of the switch.
func behindQory(t *testing.T, baseRef string, mergesFirst bool, change func(base string)) (dir string, b *WorkBranch, cut, main string, err error) {
	t.Helper()
	base, cut := crRemote(t, "pr-34")
	personPush(t, base, "main", "release-2", "release.txt", "release\n")
	main = personPush(t, base, "main", "main", ".qory/harness/notes.md", "new\n")
	if change != nil {
		change(base)
	}
	dir = emptyFolder(t)
	b = &WorkBranch{Ref: "pr-34", Fallback: fallbackRef, MergesFirst: mergesFirst}
	listed := []Listed{listedAt("r-34", ".", "pr-34", baseRef)}
	if _, err := fetchListAt(t, dir, "acme/shop", Target{System: "git.example.com", Path: "acme/shop", Version: main, Branch: b, Listed: listed}); err != nil {
		t.Fatal(err)
	}
	_, err = switchTo(dir, b)
	return dir, b, cut, main, err
}

// TestAPersonsBranchBehindAChangeOfQoryRunsAfterTheMerge is a person's branch that was cut
// before main changed .qory and that did not change .qory: the switch checks it out, the
// merge of main brings the target version's .qory, and the check after the merge passes.
// With no merge before the first session, the switch stops as for any other branch.
func TestAPersonsBranchBehindAChangeOfQoryRunsAfterTheMerge(t *testing.T) {
	ctx := context.Background()
	dir, b, _, main, err := behindQory(t, "", true, nil)
	if err != nil {
		t.Fatalf("the switch: %v", err)
	}
	if got := run(t, dir, "rev-parse", "HEAD"); got == main {
		t.Fatal("the working folder is not on the person's branch")
	}
	// Until the check after the merge passes, the run has the stop of the checkout.
	unchecked := fmt.Sprintf(textQoryInBranch, "pr-34", shortCommit(b.Repositories[0].listedHead), shortCommit(main))
	if err := b.QoryUnchecked(); err == nil || err.Error() != unchecked {
		t.Errorf("before the check after the merge: %v, want %s", err, unchecked)
	}
	if r, err := MergeFolder(ctx, dir, os.Environ(), b, 0, testProxy); err != nil || r.State != MergeMerged {
		t.Fatalf("the merge: %+v, %v", r, err)
	}
	if err := CheckQory(ctx, dir, os.Environ(), b); err != nil {
		t.Errorf("the check after the merge: %v", err)
	}
	if err := b.QoryUnchecked(); err != nil {
		t.Errorf("after the check after the merge: %v", err)
	}
	// The push of the merge, with a file left in the working folder, keeps the .qory that
	// the merge brought, and so does the push after a session.
	for _, file := range []string{"left.txt", "work.txt"} {
		write(t, filepath.Join(dir, file), "left\n")
		if _, report, err := pushOf(dir, b); err != nil {
			t.Fatalf("the push: %v\n%s", err, report)
		}
		if got := run(t, dir, "ls-tree", "-r", "--name-only", "HEAD", "--", ".qory"); got != ".qory/harness/notes.md" {
			t.Errorf("after the push with %s, .qory has %q, want main's .qory/harness/notes.md", file, got)
		}
	}
	b.DropMergeHistory()

	dir, b, _, main, err = behindQory(t, "", false, nil)
	want := fmt.Sprintf(textQoryInBranch, "pr-34", shortCommit(b.Repositories[0].listedHead), shortCommit(main))
	if err == nil || err.Error() != want {
		t.Errorf("with no merge first: %v, want %s", err, want)
	}
	if got := run(t, dir, "rev-parse", "HEAD"); got != main || b.qoryBehind != nil {
		t.Errorf("the working folder left the target version: HEAD %s", got)
	}
}

// TestAPersonsBranchThatChangedQoryStops is a person's branch with a commit that changes
// .qory: the switch stops before the checkout, also when a merge runs first, and its line
// starts with the fix.
func TestAPersonsBranchThatChangedQoryStops(t *testing.T) {
	dir, _, cut, main, err := behindQory(t, "", true, func(base string) {
		personPush(t, base, "pr-34", "pr-34", ".qory/harness/claude/settings.json", "{}\n")
	})
	want := "qory run: Undo the changes to .qory on branch pr-34, then take the work item in again; the code is used\n" +
		"  The branch changed .qory after commit " + cut[:12] + ". qory keeps the files of the run in .qory."
	if err == nil || err.Error() != want {
		t.Fatalf("the switch: %v, want %s", err, want)
	}
	if got := run(t, dir, "rev-parse", "HEAD"); got != main {
		t.Errorf("HEAD = %s, want the target version %s", got, main)
	}
}

// TestAMergeThatLeavesAnotherQoryStops is a person's branch behind its base, release-2,
// which does not have main's change of .qory: the merge of release-2 leaves a .qory that is
// not the target version's, and the check after the merge stops the run. Its line starts
// with the fix and has no commit that qory made.
func TestAMergeThatLeavesAnotherQoryStops(t *testing.T) {
	ctx := context.Background()
	dir, b, _, main, err := behindQory(t, "release-2", true, nil)
	if err != nil {
		t.Fatalf("the switch: %v", err)
	}
	if r, err := MergeFolder(ctx, dir, os.Environ(), b, 0, testProxy); err != nil || r.State != MergeMerged {
		t.Fatalf("the merge: %+v, %v", r, err)
	}
	want := "qory run: Make .qory on branch pr-34 the same as at commit " + main[:12] + ", then take the work item in again; the code is used\n" +
		"  After the merge of release-2, the branch has another .qory. qory keeps the files of the run in .qory."
	if err := CheckQory(ctx, dir, os.Environ(), b); err == nil || err.Error() != want {
		t.Errorf("the check after the merge: %v, want %s", err, want)
	}
	if b.QoryUnchecked() == nil {
		t.Error("a check after the merge that stopped left no stop")
	}
	b.DropMergeHistory()
}
