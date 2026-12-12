// Package suite runs the full suite of a run's repository after the agent's session.
//
// [Command] builds the after step of a session: a script that clones the commit that HEAD has
// when the session ends and runs the full suite's command on the clone. [Judge] reads the files
// that the script wrote and how the step ended, and [ReadRefused] reads the hosts that the
// proxy refused while it ran. The command and the file it writes its result to come from the
// launch version of the workflow's plan type, see [FullRow]; the counts come from that file,
// see [ReadResult], and the reader of the row's Result format, see [Formats].
package suite

import (
	"errors"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// Full is the full row of the Commands table of a plan: the command that runs the
// repository's whole test suite, the file it writes the result to, relative to the top of
// the checkout, and the format of that file, one of [Formats]; ResultFile is "" for a
// command that writes none.
type Full struct {
	Command    string
	ResultFile string
	Format     string
}

// FormatError is the error of a full row whose Result format does not fit its Result file:
// with a file, a format that is not one of [Formats]; with none as the file, a format that
// is not none, which NoFile marks. Format is the text of the cell, "" for an empty cell,
// and "" for none with a file.
type FormatError struct {
	Format string
	NoFile bool
}

func (e *FormatError) Error() string {
	switch {
	case e.NoFile:
		return "the full row of the plan has no result file and a result format other than none"
	case e.Format == "":
		return "the full row of the plan has no result format"
	}
	return "the full row of the plan has a result format that qory does not read"
}

// ColumnProblem is what is wrong with the header of a Commands table, see [ColumnError].
type ColumnProblem int

// The problems of a [ColumnError].
const (
	// ColumnMissing is a header that lacks a column of [commandColumns].
	ColumnMissing ColumnProblem = iota + 1
	// ColumnTwice is a header that has a column of [readColumns] twice.
	ColumnTwice
	// ColumnSpelled is a header cell that is a column of [readColumns] in other letter cases
	// or in backticks.
	ColumnSpelled
	// ColumnHidden is a header cell with a character that a line does not show.
	ColumnHidden
)

// ColumnError is the error of a Commands table whose header [FullRow] does not read, a kind
// of [ErrNoCommands]. Column is the name of the column, for each problem but
// [ColumnHidden]; Cell is the header cell as written, for [ColumnSpelled] and
// [ColumnHidden].
type ColumnError struct {
	Problem ColumnProblem
	Column  string
	Cell    string
}

func (e *ColumnError) Error() string {
	switch e.Problem {
	case ColumnMissing:
		return "the table of commands has no column " + e.Column
	case ColumnTwice:
		return "the table of commands has the column " + e.Column + " twice"
	case ColumnSpelled:
		return "the table of commands spells the column " + e.Column + " another way"
	}
	return "a column name of the table of commands has a hidden character"
}

// Unwrap is [ErrNoCommands].
func (e *ColumnError) Unwrap() error { return ErrNoCommands }

// The errors of [FullRow].
var (
	// ErrNoCommands is the error of a plan with no table of commands, and, wrapped in a
	// [*ColumnError], of one whose header [FullRow] does not read.
	ErrNoCommands = errors.New("the plan has no table of commands")
	// ErrNoFull is the error of a plan whose commands have no row of kind full.
	ErrNoFull = errors.New("the commands of the plan have no row of kind full")
	// ErrNoCommand is the error of a full row whose command is none or empty.
	ErrNoCommand = errors.New("the full row of the plan has no command")
	// ErrNoSection is the error of [FullRowIn] for a plan with no heading of the folder's
	// section: the folder has no full suite.
	ErrNoSection = errors.New("the plan has no section of commands for the folder")
)

// The columns of the Commands table that [FullRow] reads, by their names in the header.
const (
	columnKind         = "Kind"
	columnCommand      = "Command"
	columnResultFile   = "Result file"
	columnResultFormat = "Result format"
)

// commandColumns are the columns that the Commands table of a plan must have. The table
// may have other columns, such as Source, in any order.
var commandColumns = []string{columnKind, columnCommand, columnResultFile}

// readColumns are the columns that [FullRow] reads when the table has them.
var readColumns = append(slices.Clone(commandColumns), columnResultFormat)

// FullRow reads the full row of the table under the heading "## Commands" in text, a
// plan: a Markdown table whose header has the columns Kind, Command and Result file, and
// may have Result format, in any order and beside any other columns. A cell that is one
// code span is the text inside it, and any other cell has its backticks taken out; none
// and an empty cell are no command and no file. Only the first table of the section
// counts, and a line inside a code block is no table row. A header that FullRow does not
// read is a [*ColumnError]. A full row whose Result format does not fit its Result file is
// a [*FormatError], after a row with no command: a row with a file needs one of [Formats],
// and a row with none as the file needs none as the format.
func FullRow(text string) (Full, error) {
	full, err := fullRowUnder(text, commandsTitle)
	if errors.Is(err, ErrNoSection) {
		err = ErrNoCommands
	}
	return full, err
}

// commandsTitle is the title of the section of the working folder's commands.
const commandsTitle = "Commands"

// FullRowIn is [FullRow] for the folder of the change request entry name: it reads the
// section under the heading "## Commands in <name>", with no backticks around the name,
// and no other. A plan with no such heading is [ErrNoSection]; a heading with no table
// under it is [ErrNoCommands], as for FullRow.
func FullRowIn(text, name string) (Full, error) {
	return fullRowUnder(text, commandsTitle+" in "+name)
}

// fullRowUnder is [FullRow] for the section whose heading has the title title.
func fullRowUnder(text, title string) (Full, error) {
	rows, err := commandRows(text, title)
	if err != nil {
		return Full{}, err
	}
	for _, row := range rows {
		if plainCell(row[columnKind]) != "full" {
			continue
		}
		command := plainCell(row[columnCommand])
		if command == "" || command == "none" {
			return Full{}, ErrNoCommand
		}
		file := plainCell(row[columnResultFile])
		if file == "none" {
			file = ""
		}
		format, column := row[columnResultFormat]
		format = plainCell(format)
		// A table with no Result format column is read as before the column: the result
		// file as JUnit, and none as the file by the exit status alone. Remove this
		// condition once the harness writes the column in every plan.
		if !column {
			format = formatOfNoColumn(file)
		}
		if file == "" {
			if format != "none" {
				return Full{}, &FormatError{Format: format, NoFile: true}
			}
			return Full{Command: command}, nil
		}
		if _, ok := readers[format]; !ok {
			if format == "none" {
				format = ""
			}
			return Full{}, &FormatError{Format: format}
		}
		return Full{Command: command, ResultFile: file, Format: format}, nil
	}
	return Full{}, ErrNoFull
}

// formatOfNoColumn is the format of a full row with the result file file in a table with
// no Result format column: JUnit, or none for no file. It goes with that condition of
// [FullRow].
func formatOfNoColumn(file string) string {
	if file == "" {
		return "none"
	}
	return formatJUnit
}

// commandRows returns the rows of the first table of the section whose level-2 heading has
// the title title, each a cell by its column's name for each column that the header has;
// a row that has fewer cells than the header has "" for each cell it lacks. The error is
// [ErrNoSection] when no such heading is outside a code block, [ErrNoCommands] when the
// section has no table, and a [*ColumnError] when [FullRow] does not read its header.
func commandRows(text, title string) (rows []map[string]string, err error) {
	var columns map[string]int
	inSection, inCode, header, started, found := false, false, false, false, false
	var fence string
	for line := range strings.SplitSeq(strings.NewReplacer("\r\n", "\n", "\r", "\n").Replace(text), "\n") {
		if mark := fenceOf(line); mark != "" {
			switch {
			case !inCode:
				inCode, fence = true, mark
			case strings.HasPrefix(mark, fence[:1]) && len(mark) >= len(fence) && strings.TrimSpace(line) == mark:
				inCode = false
			}
			if started {
				break
			}
			continue
		}
		if inCode {
			continue
		}
		if level, heading := headingOf(line); level > 0 {
			if started {
				break
			}
			inSection = level == 2 && heading == title
			found = found || inSection
			continue
		}
		if !inSection {
			continue
		}
		if !strings.HasPrefix(strings.TrimSpace(line), "|") {
			if started {
				break
			}
			continue
		}
		cells := splitCells(line)
		switch {
		case !started:
			started = true
			if columns, err = columnIndex(cells); err != nil {
				return nil, err
			}
			header = true
		case header:
			header = false
		default:
			row := map[string]string{}
			for name, i := range columns {
				row[name] = ""
				if i < len(cells) {
					row[name] = cells[i]
				}
			}
			rows = append(rows, row)
		}
	}
	switch {
	case !found:
		return nil, ErrNoSection
	case !started:
		return nil, ErrNoCommands
	}
	return rows, nil
}

// columnIndex is the place in header, the cells of a table's header, of each of
// [readColumns] that header has, by its name as written there. It is a [*ColumnError]
// when a cell has a character that a line does not show, when a cell is one of
// [readColumns] in other letter cases or in backticks, when one of [readColumns] is in
// header twice, or when header lacks one of [commandColumns], in that order.
func columnIndex(header []string) (map[string]int, error) {
	for _, cell := range header {
		if strings.ContainsFunc(cell, func(r rune) bool { return !strconv.IsPrint(r) }) {
			return nil, &ColumnError{Problem: ColumnHidden, Cell: cell}
		}
		plain := plainCell(cell)
		if i := slices.IndexFunc(readColumns, func(name string) bool { return strings.EqualFold(plain, name) }); i >= 0 && cell != readColumns[i] {
			return nil, &ColumnError{Problem: ColumnSpelled, Column: readColumns[i], Cell: cell}
		}
	}
	columns := map[string]int{}
	for _, name := range readColumns {
		i := slices.Index(header, name)
		switch {
		case i >= 0 && slices.Contains(header[i+1:], name):
			return nil, &ColumnError{Problem: ColumnTwice, Column: name}
		case i >= 0:
			columns[name] = i
		case slices.Contains(commandColumns, name):
			return nil, &ColumnError{Problem: ColumnMissing, Column: name}
		}
	}
	return columns, nil
}

var (
	fenceRe   = regexp.MustCompile("^ {0,3}(`{3,}|~{3,})")
	headingRe = regexp.MustCompile(`^ {0,3}(#{1,6})(?:\s+(.*))?$`)
)

// fenceOf is the run of fence characters that starts a code block at the start of line,
// "" for a line that does not.
func fenceOf(line string) string {
	m := fenceRe.FindStringSubmatch(line)
	if m == nil {
		return ""
	}
	return m[1]
}

// headingOf is the level and the title of a Markdown heading line, level 0 for any other.
func headingOf(line string) (int, string) {
	m := headingRe.FindStringSubmatch(line)
	if m == nil {
		return 0, ""
	}
	return len(m[1]), strings.TrimSpace(strings.TrimRight(m[2], "# "))
}

// splitCells is the cells of a table line, cut at each | that has no backslash before it.
func splitCells(line string) []string {
	line = strings.TrimSpace(line)
	line = strings.TrimPrefix(line, "|")
	if strings.HasSuffix(line, "|") && !strings.HasSuffix(line, `\|`) {
		line = strings.TrimSuffix(line, "|")
	}
	var cells []string
	from := 0
	for i := 0; i < len(line); i++ {
		if line[i] == '|' && (i == 0 || line[i-1] != '\\') {
			cells = append(cells, strings.TrimSpace(line[from:i]))
			from = i + 1
		}
	}
	return append(cells, strings.TrimSpace(line[from:]))
}

// plainCell is the text of a cell: the inside of one code span, or the cell without its
// backticks.
func plainCell(cell string) string {
	cell = strings.TrimSpace(cell)
	if len(cell) > 1 && strings.HasPrefix(cell, "`") && strings.HasSuffix(cell, "`") && strings.Count(cell, "`") == 2 {
		return strings.TrimSpace(cell[1 : len(cell)-1])
	}
	return strings.TrimSpace(strings.ReplaceAll(cell, "`", ""))
}
