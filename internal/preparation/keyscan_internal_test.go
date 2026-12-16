package preparation

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// exampleKey is an invented key that [exampleKind] finds.
const exampleKey = "example-key-0123456789"

// exampleKind is the kind function of [FindKey] in these tests: "example key" for a line
// with [exampleKey].
func exampleKind(line string) string {
	if strings.Contains(line, exampleKey) {
		return "example key"
	}
	return ""
}

// TestFindKeyReadsTheAddedLinesTheMessageAndTheHeaders is a start commit that has a key: a
// commit that changes another line of its file passes. A key in the third line of a file
// is found at that line, with its commit, and so is a key in a file whose name has a space,
// in the name of a file, in a commit's message and in its author.
func TestFindKeyReadsTheAddedLinesTheMessageAndTheHeaders(t *testing.T) {
	dir := emptyFolder(t)
	start := commitIn(t, dir, "a.txt", "one\n"+exampleKey+"\n")
	head := commitIn(t, dir, "a.txt", "zero\none\n"+exampleKey+"\n")
	r := WorkRepository{Commit: start}
	if find, err := FindKey(t.Context(), os.Environ(), dir, r, head, exampleKind); find != nil || err != nil {
		t.Errorf("a key that the start has: %+v, %v", find, err)
	}

	added := commitIn(t, dir, "b.txt", "one\ntwo\nkey: "+exampleKey+"\n")
	commitIn(t, dir, "c.txt", exampleKey+"\n")
	find, err := FindKey(t.Context(), os.Environ(), dir, r, run(t, dir, "rev-parse", "HEAD"), exampleKind)
	if err != nil || find == nil || *find != (KeyFind{Kind: "example key", Commit: added, Path: "b.txt", Line: 3}) {
		t.Errorf("a key in an added line: %+v, %v, want b.txt line 3 in %s", find, err, added)
	}

	from := run(t, dir, "rev-parse", "HEAD")
	spaced := commitIn(t, dir, "a b.txt", exampleKey+"\n")
	find, err = FindKey(t.Context(), os.Environ(), dir, WorkRepository{Commit: from}, spaced, exampleKind)
	if err != nil || find == nil || *find != (KeyFind{Kind: "example key", Commit: spaced, Path: "a b.txt", Line: 1}) {
		t.Errorf("a key in a file whose name has a space: %+v, %v", find, err)
	}
	if err := os.WriteFile(filepath.Join(dir, exampleKey+".txt"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	run(t, dir, "add", "-A")
	run(t, dir, "-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "--quiet", "-m", "Add a file")
	named := run(t, dir, "rev-parse", "HEAD")
	find, err = FindKey(t.Context(), os.Environ(), dir, WorkRepository{Commit: spaced}, named, exampleKind)
	if err != nil || find == nil || *find != (KeyFind{Kind: "example key", Commit: named, Path: exampleKey + ".txt", Name: true}) {
		t.Errorf("a key in the name of a file: %+v, %v", find, err)
	}

	from = named
	run(t, dir, "-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "--quiet", "--allow-empty", "-m", "Add\n\nThe key is "+exampleKey)
	message := run(t, dir, "rev-parse", "HEAD")
	find, err = FindKey(t.Context(), os.Environ(), dir, WorkRepository{Commit: from}, message, exampleKind)
	if err != nil || find == nil || *find != (KeyFind{Kind: "example key", Commit: message, Part: "message"}) {
		t.Errorf("a key in a message: %+v, %v", find, err)
	}

	run(t, dir, "-c", "user.name="+exampleKey, "-c", "user.email=t@example.com", "commit", "--quiet", "--allow-empty", "-m", "Empty")
	author := run(t, dir, "rev-parse", "HEAD")
	find, err = FindKey(t.Context(), os.Environ(), dir, WorkRepository{Commit: message}, author, exampleKind)
	if err != nil || find == nil || *find != (KeyFind{Kind: "example key", Commit: author, Part: "author"}) {
		t.Errorf("a key in the author: %+v, %v", find, err)
	}
}

// TestFindKeyStopsPastItsLimits is 501 commits past the start, and a commit with a file of
// one byte over 16 MiB: both are finds, so the push stops.
func TestFindKeyStopsPastItsLimits(t *testing.T) {
	dir := emptyFolder(t)
	start := commitIn(t, dir, "a.txt", "a\n")
	var stream strings.Builder
	for i := range KeyScanCommits + 1 {
		fmt.Fprintf(&stream, "commit refs/heads/many\ncommitter t <t@example.com> 0 +0000\ndata 1\nn\n")
		if i == 0 {
			fmt.Fprintf(&stream, "from %s\n", start)
		}
		fmt.Fprintf(&stream, "M 644 inline n.txt\ndata %d\n%d\n\n", len(fmt.Sprint(i))+1, i)
	}
	cmd := exec.Command("git", "fast-import", "--quiet")
	cmd.Dir, cmd.Stdin = dir, strings.NewReader(stream.String())
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git fast-import: %v\n%s", err, out)
	}
	many := run(t, dir, "rev-parse", "many")
	r := WorkRepository{Commit: start}
	if find, err := FindKey(t.Context(), os.Environ(), dir, r, many, exampleKind); err != nil || find == nil || !find.TooMany {
		t.Errorf("501 commits: %+v, %v", find, err)
	}

	if err := os.WriteFile(filepath.Join(dir, "big.bin"), make([]byte, KeyScanFile+1), 0o644); err != nil {
		t.Fatal(err)
	}
	run(t, dir, "add", "big.bin")
	run(t, dir, "-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "--quiet", "-m", "Add big.bin")
	big := run(t, dir, "rev-parse", "HEAD")
	find, err := FindKey(t.Context(), os.Environ(), dir, r, big, exampleKind)
	if err != nil || find == nil || *find != (KeyFind{Commit: big, Path: "big.bin", TooLarge: true}) {
		t.Errorf("a file over 16 MiB: %+v, %v", find, err)
	}
}

// TestFindKeyAfterAConflictSkipsTheBasesLines is a base that adds a line with a key, merged
// with a conflict that the session resolves: the base's line is not the session's, so
// nothing is found; a key in the resolution is found in the merge commit.
func TestFindKeyAfterAConflictSkipsTheBasesLines(t *testing.T) {
	for _, resolution := range []string{"both\n", "both " + exampleKey + "\n"} {
		_, id := mergeRemote(t, func(g *graph) {
			root := g.commit("main", map[string]string{"conflict.txt": "same\n"})
			fork := g.commit("main", map[string]string{"first.txt": "1\n"}, root)
			g.commit("main", map[string]string{"conflict.txt": "main\n", "fixture.txt": "token: " + exampleKey + "\n"}, fork)
			g.commit("qory/wi_1", map[string]string{"conflict.txt": "draft\n"}, fork)
		})
		dir, b := mergeCheckout(t, id(2), id(4))
		var result MergeResult
		withMerge(b, &result)
		if _, _, err := pushOf(dir, b); err != nil || result.State != MergeConflicted {
			t.Fatalf("%+v, %v", result, err)
		}
		write(t, filepath.Join(dir, "conflict.txt"), resolution)
		run(t, dir, "add", "conflict.txt")
		run(t, dir, "commit", "--quiet", "--no-edit")
		head := run(t, dir, "rev-parse", "HEAD")
		r := b.Repositories[0]
		clone := filepath.Join(t.TempDir(), "clone")
		if err := ScopeClone(t.Context(), os.Environ(), dir, clone, r, head); err != nil {
			t.Fatal(err)
		}
		find, err := FindKey(t.Context(), os.Environ(), clone, r, head, exampleKind)
		if strings.Contains(resolution, exampleKey) {
			if err != nil || find == nil || *find != (KeyFind{Kind: "example key", Commit: head, Path: "conflict.txt", Line: 1}) {
				t.Errorf("a key in the resolution: %+v, %v", find, err)
			}
			continue
		}
		if find != nil || err != nil {
			t.Errorf("the base's line: %+v, %v", find, err)
		}
	}
}
