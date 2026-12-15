package suite_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/qoryai/qory/internal/suite"
)

func TestCleanPath(t *testing.T) {
	for file, want := range map[string]bool{
		"junit.xml": true, "reports/a-b_c.d/junit.xml": true, "": false, "/etc/passwd": false,
		"../x.xml": false, "a/../b.xml": false, "./a.xml": false, "a//b.xml": false, "-a.xml": false,
		"a b.xml": false, "a\nb.xml": false, "a/": false,
	} {
		if got := suite.CleanPath(file); got != want {
			t.Errorf("CleanPath(%q) = %v, want %v", file, got, want)
		}
	}
}

func TestReadBelowReadsOnlyARegularFileBelowTheFolder(t *testing.T) {
	const limit = 64
	dir := t.TempDir()
	outside := filepath.Join(t.TempDir(), "outside.xml")
	write(t, outside, "<testsuite/>")
	write(t, filepath.Join(dir, "ok.xml"), "<testsuite/>")
	write(t, filepath.Join(dir, "big.xml"), strings.Repeat("x", limit+1))
	if err := os.Symlink(outside, filepath.Join(dir, "link.xml")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("ok.xml", filepath.Join(dir, "inside.xml")); err != nil {
		t.Fatal(err)
	}
	elsewhere := t.TempDir()
	write(t, filepath.Join(elsewhere, "x.xml"), "<testsuite/>")
	if err := os.Symlink(elsewhere, filepath.Join(dir, "folder")); err != nil {
		t.Fatal(err)
	}
	if data := suite.ReadBelow(dir, "ok.xml", limit); string(data) != "<testsuite/>" {
		t.Errorf("ok.xml: data %q", data)
	}
	for _, file := range []string{"link.xml", "inside.xml", "big.xml", "missing.xml", "folder/x.xml", "../outside.xml", "/etc/passwd"} {
		if data := suite.ReadBelow(dir, file, limit); data != nil {
			t.Errorf("ReadBelow(%q) read a file: %d bytes", file, len(data))
		}
	}
}

func write(t *testing.T, file, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}
