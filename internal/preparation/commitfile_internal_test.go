package preparation

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestCommitFilesReadsTheCommitAlone is a folder whose qory.yaml changed after its start, in
// a later commit and in the working tree: CommitFiles of the start has the start's content,
// and a name that the commit lacks is left out.
func TestCommitFilesReadsTheCommitAlone(t *testing.T) {
	root := emptyFolder(t)
	folder := filepath.Join(root, "work")
	if err := os.Mkdir(folder, 0o755); err != nil {
		t.Fatal(err)
	}
	run(t, folder, "init", "--quiet")
	start := commitIn(t, folder, "qory.yaml", "start\n")
	commitIn(t, folder, "qory.yaml", "later\n")
	if err := os.WriteFile(filepath.Join(folder, "qory.yaml"), []byte("tree\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	got, err := CommitFiles(t.Context(), os.Environ(), root, folder, start, []string{"qory.yaml", "harness.yaml"}, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || string(got["qory.yaml"]) != "start\n" {
		t.Errorf("the files are %q", got)
	}
}

// TestCommitFilesRefusesALinkABigFileAndALinkOnTheWay is a commit with harness.yaml as a
// link, a qory.yaml over the limit, and a folder reached through a link: each stops the read.
func TestCommitFilesRefusesALinkABigFileAndALinkOnTheWay(t *testing.T) {
	root := emptyFolder(t)
	start := commitIn(t, root, "qory.yaml", "harness:\n  extensions: {}\n")
	if err := os.Symlink("qory.yaml", filepath.Join(root, "harness.yaml")); err != nil {
		t.Fatal(err)
	}
	run(t, root, "add", "harness.yaml")
	run(t, root, "-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "--quiet", "-m", "link")
	linked := run(t, root, "rev-parse", "HEAD")
	var refused *CommitFileError
	_, err := CommitFiles(t.Context(), os.Environ(), root, root, linked, []string{"qory.yaml", "harness.yaml"}, 1<<20)
	if !errors.As(err, &refused) || refused.Name != "harness.yaml" || !strings.Contains(err.Error(), "as a link") {
		t.Errorf("a link: %v", err)
	}
	_, err = CommitFiles(t.Context(), os.Environ(), root, root, start, []string{"qory.yaml"}, 8)
	if !errors.As(err, &refused) || !strings.Contains(err.Error(), "more than 8 bytes") {
		t.Errorf("a file over the limit: %v", err)
	}
	if err := os.Symlink(root, filepath.Join(root, "away")); err != nil {
		t.Fatal(err)
	}
	if _, err := CommitFiles(t.Context(), os.Environ(), root, filepath.Join(root, "away"), start, []string{"qory.yaml"}, 1<<20); err == nil {
		t.Error("a folder through a link was read")
	}
}
