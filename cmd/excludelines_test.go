package cmd_test

import (
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/qoryai/qory/internal/checkout"
	"github.com/qoryai/qory/internal/report"
)

// excludeFileLines are the lines of the checkout's .git/info/exclude that start with a
// slash, sorted: the lines qory writes, without the comments git init writes.
func excludeFileLines(t *testing.T, root string) []string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(root, ".git", "info", "exclude"))
	if err != nil {
		t.Fatal(err)
	}
	var lines []string
	for _, l := range strings.Split(string(data), "\n") {
		if strings.HasPrefix(l, "/") {
			lines = append(lines, l)
		}
	}
	sort.Strings(lines)
	return lines
}

// wantExcludeLines checks that the report lists the exclude lines want, and that they are
// the lines the exclude file has.
func wantExcludeLines(t *testing.T, root string, rep report.Report, want []string) {
	t.Helper()
	if !slices.Equal(rep.ExcludeLines, want) {
		t.Errorf("report exclude_lines = %q, want %q", rep.ExcludeLines, want)
	}
	if got := excludeFileLines(t, root); !slices.Equal(got, want) {
		t.Errorf(".git/info/exclude has %q, want %q", got, want)
	}
}

// wantReportLines checks that the report lists the exclude lines want, each of which the
// exclude file has, and that the file also has the lines extra, which the report does not
// list.
func wantReportLines(t *testing.T, root string, rep report.Report, want, extra []string) {
	t.Helper()
	if !slices.Equal(rep.ExcludeLines, want) {
		t.Errorf("report exclude_lines = %q, want %q", rep.ExcludeLines, want)
	}
	got := excludeFileLines(t, root)
	for _, l := range slices.Concat(want, extra) {
		if !slices.Contains(got, l) {
			t.Errorf(".git/info/exclude has %q, which lacks %s", got, l)
		}
	}
}

// linkedLines are the exclude lines of a compose of linkedStack for claude with links:
// the qory directory, one per link in .claude and .claude/rules, .mcp.json and the module
// link.
var linkedLines = []string{
	"/.claude/agents",
	"/.claude/commands",
	"/.claude/hooks",
	"/.claude/mcp.json",
	"/.claude/output-styles",
	"/.claude/rules/qory-harness.md",
	"/.claude/settings.json",
	"/.claude/skills",
	"/.mcp.json",
	"/.qory",
	"/harness",
}

// TestReportListsTheExcludeLines composes linkedStack with links, without the module link,
// with --no-links and with harness.links: none: each time the report lists the lines of
// qory that the exclude file has, as written there and sorted. A line of a link the
// compose removes leaves both. A line whose link was removed by hand, and a line someone
// else added to the file and the report, stay in the file and leave the report.
func TestReportListsTheExcludeLines(t *testing.T) {
	root := newCheckout(t)
	copyFixture(t, "two-modules", root)
	writeOwnStack(t, root, linkedStack)
	if out, err := run(t, "harness", "compose"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	wantExcludeLines(t, root, readReport(t, root), linkedLines)

	// A second compose keeps every line and lists each once.
	if out, err := run(t, "harness", "compose"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	wantExcludeLines(t, root, readReport(t, root), linkedLines)

	writeOwnStack(t, root, strings.Replace(linkedStack, "    link: harness\n", "", 1))
	if out, err := run(t, "harness", "compose"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	wantExcludeLines(t, root, readReport(t, root), withoutHarness())

	// The link removed by hand leaves its line in the file, and the report drops it,
	// since no link of qory stands at /harness. So does a line that someone else added
	// to both the file and the report.
	writeOwnStack(t, root, linkedStack)
	if out, err := run(t, "harness", "compose"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if err := os.Remove(filepath.Join(root, "harness")); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(root, ".git", "info", "exclude")
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, file, string(data)+"/secrets.env\n")
	edited := readReport(t, root)
	edited.ExcludeLines = append(edited.ExcludeLines, "/secrets.env")
	if err := report.Write(filepath.Join(root, ".qory", "harness-report.json"), edited); err != nil {
		t.Fatal(err)
	}
	writeOwnStack(t, root, strings.Replace(linkedStack, "    link: harness\n", "", 1))
	if out, err := run(t, "harness", "compose"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	stale := []string{"/harness", "/secrets.env"}
	wantReportLines(t, root, readReport(t, root), withoutHarness(), stale)

	// --no-links removes the runtime's links and their lines.
	writeOwnStack(t, root, linkedStack)
	if out, err := run(t, "harness", "compose", "--no-links"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	wantReportLines(t, root, readReport(t, root), []string{"/.qory"}, stale)

	// A compose with links writes /harness again, and harness.links: none removes it
	// with its line.
	if out, err := run(t, "harness", "compose"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	configure(t, root, []string{"links: none"}, nil)
	if out, err := run(t, "harness", "compose"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	wantReportLines(t, root, readReport(t, root), []string{"/.qory"}, []string{"/secrets.env"})
	if got := excludeFileLines(t, root); slices.Contains(got, "/harness") {
		t.Errorf("harness.links: none left the line /harness in the file: %q", got)
	}
}

// withoutHarness is linkedLines without the module link's line.
func withoutHarness() []string {
	return slices.DeleteFunc(slices.Clone(linkedLines), func(l string) bool { return l == "/harness" })
}

// TestAFailedForcedComposeReportsItsExcludeLines composes with --force over a tracked
// .claude/settings.json, and the module link then stops at an untracked harness folder
// that --force does not replace. The report written on that failure lists the replaced
// path, and its exclude lines are the lines the file has: the runtime's, and none for the
// module link.
func TestAFailedForcedComposeReportsItsExcludeLines(t *testing.T) {
	root := newCheckout(t)
	copyFixture(t, "two-modules", root)
	writeOwnStack(t, root, linkedStack)
	writeFile(t, filepath.Join(root, ".claude", "settings.json"), "{}\n")
	runGit(t, root, "add", "-A")
	runGit(t, root, "commit", "-q", "-m", "own settings")
	writeFile(t, filepath.Join(root, "harness", "own.txt"), "mine\n")

	if out, err := run(t, "harness", "compose", "--force"); err == nil {
		t.Fatalf("composed over an untracked harness folder:\n%s", out)
	}
	rep := readReport(t, root)
	if !slices.Equal(rep.Replaced, []string{".claude/settings.json"}) {
		t.Errorf("report replaced = %q", rep.Replaced)
	}
	wantExcludeLines(t, root, rep, withoutHarness())
}

// TestReportListsNoExcludeLinesForAHomeOutside composes into a home outside the checkout:
// the checkout gets no exclude line, and the report has an empty list, not null.
func TestReportListsNoExcludeLinesForAHomeOutside(t *testing.T) {
	root := newCheckout(t)
	copyFixture(t, "two-modules", root)
	homes := tempDir(t)
	if out, err := run(t, "harness", "compose", "--home", homes); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	file := filepath.Join(homes, checkout.Key(root)) + "-report.json"
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	wants(t, string(data), `"exclude_lines": []`)
	rep, err := report.Read(file)
	if err != nil {
		t.Fatal(err)
	}
	wantExcludeLines(t, root, rep, nil)
}

// TestRemoveRuntimeDropsItsExcludeLines composes for claude and codex and removes codex:
// the report keeps the lines of claude's links and loses those of codex's, as the exclude
// file does.
func TestRemoveRuntimeDropsItsExcludeLines(t *testing.T) {
	root := newCheckout(t)
	copyFixture(t, "two-modules", root)
	writeOwnStack(t, root, linkedStack)
	if out, err := run(t, "harness", "compose", "--runtime", "claude,codex"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	before := readReport(t, root)
	wantExcludeLines(t, root, before, excludeFileLines(t, root))
	for _, l := range linkedLines {
		if !slices.Contains(before.ExcludeLines, l) {
			t.Errorf("report exclude_lines %q lack %s", before.ExcludeLines, l)
		}
	}
	if len(before.ExcludeLines) == len(linkedLines) {
		t.Fatalf("codex added no exclude line: %q", before.ExcludeLines)
	}
	if out, err := run(t, "harness", "remove", "--runtime", "codex"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	wantExcludeLines(t, root, readReport(t, root), linkedLines)
}
