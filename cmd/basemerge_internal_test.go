package cmd

import (
	"fmt"
	"testing"
)

// TestTheLineOfAConflictNamesAtMostTenFiles: a conflict in up to ten files names each; one in
// more names the first ten, then how many more.
func TestTheLineOfAConflictNamesAtMostTenFiles(t *testing.T) {
	paths := func(n int) []string {
		var out []string
		for i := range n {
			out = append(out, fmt.Sprintf("f%d", i+1))
		}
		return out
	}
	same := func(s string) string { return s }
	for _, c := range []struct {
		n    int
		want string
	}{
		{1, "f1"},
		{10, "f1, f2, f3, f4, f5, f6, f7, f8, f9, f10"},
		{13, "f1, f2, f3, f4, f5, f6, f7, f8, f9, f10 and 3 more"},
	} {
		if got := conflictList(paths(c.n), same); got != c.want {
			t.Errorf("%d files: %q, want %q", c.n, got, c.want)
		}
	}
}
