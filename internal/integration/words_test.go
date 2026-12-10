package integration_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strings"
	"testing"
)

// TestNoTextOfQoryHasAForgesWordForAChangeRequest reads every string of the Go files of
// cmd and internal, test files aside: none has "pull request", in any case. A line about
// one change request takes its word from [integration.ChangeWord], and every other line
// says "change request". The names that a program or a file reads, such as the
// pull-request output type, the --pr flag and refs/pull/{n}/head, have no space, so
// the test leaves them alone.
func TestNoTextOfQoryHasAForgesWordForAChangeRequest(t *testing.T) {
	files := 0
	for _, dir := range []string{"../../cmd", ".."} {
		err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return nil
			}
			set := token.NewFileSet()
			file, err := parser.ParseFile(set, path, nil, parser.SkipObjectResolution)
			if err != nil {
				return err
			}
			files++
			ast.Inspect(file, func(n ast.Node) bool {
				// A text wrapped in its source has a line end between the two words.
				if lit, ok := n.(*ast.BasicLit); ok && lit.Kind == token.STRING && strings.Contains(strings.Join(strings.Fields(strings.ToLower(lit.Value)), " "), "pull request") {
					t.Errorf("%s has \"pull request\" in a text: use integration.ChangeWord, or say \"change request\"", set.Position(lit.Pos()))
				}
				return true
			})
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if files < 100 {
		t.Fatalf("the test read %d Go files of cmd and internal, want every one", files)
	}
}
