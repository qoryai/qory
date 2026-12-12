package suite_test

import (
	"errors"
	"slices"
	"testing"

	"github.com/qoryai/qory/internal/suite"
)

// plan is a build plan with the given Commands table, with a table of deliverables before it
// that has a row of the kind full too: only the Commands table counts.
func plan(commands string) string {
	return "# Build plan\n\n## Summary\n\nOne change.\n\n## Deliverables\n\n" +
		"| Id | Change | Criteria | Files | Check |\n|---|---|---|---|---|\n| d-1 | full | AC-1 | `a.go` | `a_test.go` |\n\n" +
		"## Commands\n\n" + commands
}

// table is the header of a Commands table with the Result format column, and fourColumns
// is the header of one without it.
const (
	table       = "| Kind | Command | Test files | Result file | Result format | Source |\n|---|---|---|---|---|---|\n"
	fourColumns = "| Kind | Command | Result file | Source |\n|---|---|---|---|\n"
)

func TestFullRowReadsTheCommandAndTheResultFile(t *testing.T) {
	for _, c := range []struct {
		name, commands string
		want           suite.Full
	}{
		{"code spans", table + "| targeted | `go test ./a` | `a_test.go` | `r/t.xml` | `junit` | x |\n" +
			"| full | `go test ./... -v` | none | `reports/junit.xml` | `junit` | repo |\n",
			suite.Full{Command: "go test ./... -v", ResultFile: "reports/junit.xml", Format: "junit"}},
		{"plain cells", table + "| full | make test | none | out.xml | junit | x |\n",
			suite.Full{Command: "make test", ResultFile: "out.xml", Format: "junit"}},
		{"no result file", table + "| full | `make test` | none | none | none | x |\n", suite.Full{Command: "make test"}},
		{"no Result format column", fourColumns + "| full | `make test` | `r.xml` | x |\n",
			suite.Full{Command: "make test", ResultFile: "r.xml", Format: "junit"}},
		{"no Result format column and no result file", fourColumns + "| full | `make test` | none | x |\n",
			suite.Full{Command: "make test"}},
		{"escaped pipe stays", table + "| full | `a \\| b` | none | `r.xml` | junit | x |\n",
			suite.Full{Command: `a \| b`, ResultFile: "r.xml", Format: "junit"}},
		{"a code block before the table", "```\n| Kind | Command | Result file | Result format |\n| full | `bad` | | |\n```\n\n" +
			table + "| full | `good` | none | `r.xml` | junit | x |\n", suite.Full{Command: "good", ResultFile: "r.xml", Format: "junit"}},
		{"columns in another order", "| Result format | Source | Result file | Kind | Command |\n|---|---|---|---|---|\n" +
			"| junit | x | `r.xml` | full | `make test` |\n", suite.Full{Command: "make test", ResultFile: "r.xml", Format: "junit"}},
		{"an extra column", "| Kind | Command | Test files | Result file | Result format | Source | Notes |\n|---|---|---|---|---|---|---|\n" +
			"| full | `make test` | `tests/` | `r.xml` | junit | x | y |\n", suite.Full{Command: "make test", ResultFile: "r.xml", Format: "junit"}},
		{"no Source column", "| Kind | Command | Result file | Result format |\n|---|---|---|---|\n| full | `make test` | `r.xml` | junit |\n",
			suite.Full{Command: "make test", ResultFile: "r.xml", Format: "junit"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			got, err := suite.FullRow(plan(c.commands))
			if err != nil || got != c.want {
				t.Errorf("FullRow = %+v, %v, want %+v", got, err, c.want)
			}
		})
	}
}

func TestFullRowRefusesAPlanWithNoUsableRow(t *testing.T) {
	for _, c := range []struct {
		name, text string
		want       error
	}{
		{"no section", "# Build plan\n\n## Summary\n\nx\n", suite.ErrNoCommands},
		{"other columns", plan("| Kind | Command |\n|---|---|\n| full | `x` |\n"), suite.ErrNoCommands},
		{"no Command column", plan("| Kind | Test files | Result file | Result format | Source |\n|---|---|---|---|---|\n" +
			"| full | none | `r.xml` | junit | s |\n"), suite.ErrNoCommands},
		{"a column name in another case", plan("| Kind | command | Result file | Result format |\n|---|---|---|---|\n" +
			"| full | `x` | `r.xml` | junit |\n"), suite.ErrNoCommands},
		{"a table in the next section", plan("x\n\n## Notes\n\n" + table + "| full | `x` | none | `r.xml` | junit | s |\n"),
			suite.ErrNoCommands},
		{"no full row", plan(table + "| targeted | `x` | none | `r.xml` | junit | s |\n"), suite.ErrNoFull},
		{"command none", plan(table + "| full | none | none | none | none | no suite |\n"), suite.ErrNoCommand},
		{"command empty", plan(table + "| full | | none | `r.xml` | junit | s |\n"), suite.ErrNoCommand},
	} {
		t.Run(c.name, func(t *testing.T) {
			if _, err := suite.FullRow(c.text); !errors.Is(err, c.want) {
				t.Errorf("FullRow error = %v, want %v", err, c.want)
			}
		})
	}
}

// TestFullRowRefusesAFormatThatDoesNotFitTheResultFile: with a result file, an unknown
// format, none, an empty cell and a row with no cell for the format are each a FormatError
// with the cell's text, "" for no format; with none as the result file, any format but
// none is a FormatError with NoFile.
func TestFullRowRefusesAFormatThatDoesNotFitTheResultFile(t *testing.T) {
	for _, c := range []struct {
		name, commands string
		want           suite.FormatError
	}{
		{"an unknown format", table + "| full | `make test` | none | `r.json` | `tap` | x |\n", suite.FormatError{Format: "tap"}},
		{"a format in another case", table + "| full | `make test` | none | `r.xml` | JUnit | x |\n", suite.FormatError{Format: "JUnit"}},
		{"none", table + "| full | `make test` | none | `r.xml` | none | x |\n", suite.FormatError{}},
		{"an empty cell", table + "| full | `make test` | none | `r.xml` | | x |\n", suite.FormatError{}},
		{"a row with fewer cells", table + "| full | `make test` | none | `r.xml` |\n", suite.FormatError{}},
		{"no result file and a format", table + "| full | `make test` | none | none | junit | x |\n",
			suite.FormatError{Format: "junit", NoFile: true}},
		{"no result file and an unknown format", table + "| full | `make test` | none | none | tap | x |\n",
			suite.FormatError{Format: "tap", NoFile: true}},
		{"no result file and an empty cell", table + "| full | `make test` | none | none | | x |\n",
			suite.FormatError{NoFile: true}},
		{"no result file and fewer cells", table + "| full | `make test` | none | none |\n", suite.FormatError{NoFile: true}},
	} {
		t.Run(c.name, func(t *testing.T) {
			got, err := suite.FullRow(plan(c.commands))
			var format *suite.FormatError
			if !errors.As(err, &format) || *format != c.want || got != (suite.Full{}) {
				t.Errorf("FullRow = %+v, %v, want the FormatError %+v", got, err, c.want)
			}
		})
	}
}

// TestFullRowNamesWhatIsWrongWithTheHeader: a header that lacks a column that qory needs,
// has a column that qory reads twice, spells one in other letter cases or in backticks, or
// has a cell with a hidden character, is a ColumnError that says so, and ErrNoCommands.
func TestFullRowNamesWhatIsWrongWithTheHeader(t *testing.T) {
	const row = "| full | `x` | `r.xml` | junit | s |\n"
	for _, c := range []struct {
		name, header string
		want         suite.ColumnError
	}{
		{"no Kind", "| Command | Result file | Result format | Source |", suite.ColumnError{Problem: suite.ColumnMissing, Column: "Kind"}},
		{"no Command", "| Kind | Result file | Result format | Source |", suite.ColumnError{Problem: suite.ColumnMissing, Column: "Command"}},
		{"no Result file", "| Kind | Command | Result format | Source |",
			suite.ColumnError{Problem: suite.ColumnMissing, Column: "Result file"}},
		{"Command twice", "| Kind | Command | Result file | Command |", suite.ColumnError{Problem: suite.ColumnTwice, Column: "Command"}},
		{"Result format twice", "| Kind | Command | Result file | Result format | Result format |",
			suite.ColumnError{Problem: suite.ColumnTwice, Column: "Result format"}},
		{"a column in another case", "| Kind | command | Result file | Result format |",
			suite.ColumnError{Problem: suite.ColumnSpelled, Column: "Command", Cell: "command"}},
		{"the Result format column in another case", "| Kind | Command | Result file | Result Format |",
			suite.ColumnError{Problem: suite.ColumnSpelled, Column: "Result format", Cell: "Result Format"}},
		{"a column in backticks", "| `Kind` | Command | Result file | Result format |",
			suite.ColumnError{Problem: suite.ColumnSpelled, Column: "Kind", Cell: "`Kind`"}},
		{"a hidden character in a column qory reads", "| Kind | Command​ | Command | Result file |",
			suite.ColumnError{Problem: suite.ColumnHidden, Cell: "Command​"}},
		{"a hidden character in another column", "| Kind | Command | Result file | Result format | No‮tes |",
			suite.ColumnError{Problem: suite.ColumnHidden, Cell: "No‮tes"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			got, err := suite.FullRow(plan(c.header + "\n|---|---|---|---|---|\n" + row))
			var column *suite.ColumnError
			if !errors.As(err, &column) || *column != c.want || !errors.Is(err, suite.ErrNoCommands) || got != (suite.Full{}) {
				t.Errorf("FullRow = %+v, %v, want the ColumnError %+v", got, err, c.want)
			}
		})
	}
}

func TestTheReaderTableHasJUnit(t *testing.T) {
	if got := suite.Formats(); !slices.Equal(got, []string{"junit"}) {
		t.Errorf("Formats = %q, want junit alone", got)
	}
}

// TestFullRowInReadsTheSectionOfTheFolder: FullRowIn reads the table under "## Commands in
// <name>" and no other: not the working folder's Commands, not another folder's section, not
// a heading in backticks or in a code block. A plan with no such heading is ErrNoSection, and
// a heading with no table under it is ErrNoCommands, so that no section and a broken one
// differ.
func TestFullRowInReadsTheSectionOfTheFolder(t *testing.T) {
	const name = "example-web-1a2b3c4d"
	text := plan(table+"| full | `make test` | none | `dot.xml` | junit | x |\n") +
		"\n## Commands in other-0a0b0c0d\n\n" + table + "| full | `make other` | none | none | none | x |\n" +
		"\n```\n## Commands in " + name + "\n\n" + table + "| full | `in code` | none | none | none | x |\n```\n" +
		"\n## Commands in " + name + "\n\n" + table + "| full | `npm test` | none | `web.xml` | junit | x |\n"
	got, err := suite.FullRowIn(text, name)
	if want := (suite.Full{Command: "npm test", ResultFile: "web.xml", Format: "junit"}); err != nil || got != want {
		t.Errorf("FullRowIn = %+v, %v, want %+v", got, err, want)
	}
	if got, err := suite.FullRow(text); err != nil || got.Command != "make test" {
		t.Errorf("FullRow = %+v, %v, want the Commands section's row", got, err)
	}
	for _, c := range []struct {
		name, text string
		want       error
	}{
		{"only Commands", plan(table + "| full | `make test` | none | none | none | x |\n"), suite.ErrNoSection},
		{"backticks around the name", "## Commands in `" + name + "`\n\n" + table + "| full | `a` | none | none | none | x |\n", suite.ErrNoSection},
		{"only in a code block", "```\n## Commands in " + name + "\n\n" + table + "| full | `a` | none | none | none | x |\n```\n", suite.ErrNoSection},
		{"a level-3 heading", "### Commands in " + name + "\n\n" + table + "| full | `a` | none | none | none | x |\n", suite.ErrNoSection},
		{"a heading and no table", "## Commands in " + name + "\n\nNone yet.\n", suite.ErrNoCommands},
		{"a heading and no full row", "## Commands in " + name + "\n\n" + table + "| targeted | `a` | none | none | none | x |\n", suite.ErrNoFull},
	} {
		t.Run(c.name, func(t *testing.T) {
			_, err := suite.FullRowIn(c.text, name)
			if !errors.Is(err, c.want) {
				t.Errorf("FullRowIn = %v, want %v", err, c.want)
			}
			if c.want == suite.ErrNoSection && errors.Is(err, suite.ErrNoCommands) {
				t.Errorf("FullRowIn = %v, which is also ErrNoCommands", err)
			}
		})
	}
	if _, err := suite.FullRow("# Build plan\n\nNo commands.\n"); !errors.Is(err, suite.ErrNoCommands) {
		t.Errorf("FullRow of a plan with no Commands = %v, want ErrNoCommands", err)
	}
}
