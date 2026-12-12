package cmd

import (
	"errors"
	"fmt"
	"strings"

	"github.com/qoryai/qory/internal/hostgit"
	"github.com/qoryai/qory/internal/runapi"
	"github.com/qoryai/qory/internal/suite"
)

// suiteKind is how a suite that did not pass reaches the verdict.
type suiteKind int

const (
	// kindRed is a suite whose command ran and failed: the agent fixes the code.
	kindRed suiteKind = iota
	// kindFixable is a suite that did not start for a cause in the plan the agent wrote.
	kindFixable
	// kindUnfixable is a suite that did not start or run for a cause outside the agent's reach.
	kindUnfixable
)

// suiteFault is why no suite runs after a session that qory set one for: the point of the
// verdict, and whether the agent can fix it.
type suiteFault struct {
	point   runapi.Point
	fixable bool
	// reason is why the suite did not run, as full_suite of the verdict has it, see
	// [suiteRun.fullSuite].
	reason string
}

// kind is the suiteKind of the fault.
func (f *suiteFault) kind() suiteKind {
	if f.fixable {
		return kindFixable
	}
	return kindUnfixable
}

// The points of a suite that did not start before the after step was set. The text is line
// 1. The fix is the point's fix: what the agent changes when it can fix the cause, and for
// a plan type that the stage does not write, what a person does to put the work item back
// in the stage that writes the type, see [textFixWriter]. A text that has a plan type or a
// workflow name has at most 100 characters for a type of up to 34 characters, except
// [textFixWriter], which has 74 characters besides the type: as a point's fix it has at
// most 100 characters for a type of up to 26 characters, and qory run prints it after
// "qory run: " (10 characters), so that line has at most 100 for a type of up to 16.
// [textFaultNoPlanIn] has the workflow name once, and with the mark that qory run prints
// it has at most 100 characters for a workflow of up to 39. The stack allows names of up
// to 64 bytes, so a longer name makes the line longer than 100 characters, and the verdict
// format allows 500. These lines are printed in full: a 64-byte type makes
// [textFaultNoCmd] 130 characters.
const (
	textFaultNoPlan      = "The full suite did not start: the work item has no usable %s."
	textFixNoPlan        = "Write a %s with a full row in Commands, then push it."
	textFaultNotApproved = "The full suite did not start: no gate approved a %s."
	textFixNotApproved   = "Approve a %s at its gate, then run again."
	textFixWriter        = "Move the work item back to the stage that writes the %s, and run that stage."
	textFaultTooBig      = "The full suite did not start: the %s is larger than 1 MiB."
	textFixTooBig        = "Cut the %s below 1 MiB, then push it."
	textFaultNoTable     = "The full suite did not start: %s has no Commands table."
	textFaultNoFull      = "The full suite did not start: %s has no full command."
	textFixNoTable       = "Add the table Commands with the columns Kind, Command and Result file."
	textFixNoFull        = "Add a row of kind full to Commands in %s."
	textFaultNoCmd       = "The full suite did not start: the full row of the %s has no command."
	textFixNoCmd         = "Write the command that runs the whole test suite in the full row."
	textFaultBadCmd      = "The full suite did not start: the command of the full row is too long or has a NUL."
	textFixBadCmd        = "Shorten the command, or move it into a script of the repository."
	textFaultBadFile     = "The full suite did not start: the result file of the full row is no path below the repository."
	textFixBadFile       = "Write a relative path below the repository as the Result file, or none."
	textFaultPlanRead    = "The full suite did not start: qory could not read the %s."
	textShownBadFile     = "The full suite did not start: the result file is no path below the repository."
	textFaultNoPlanIn    = "Set workflows.%s.plan in the stack: the workflow has no plan."
	textFaultNoRunAPI    = "The full suite did not start: qory cannot reach the run API."
	textFaultNoGit       = "The full suite did not start: the session's folder has no .git folder."
	textFaultBadStart    = "The full suite did not start: qory could not read the commit the session started at."
	textPointNoAfter     = "The full suite did not run: the run closed before the after step."
)

// The points of a section of the plan, ## Commands in <name>, that qory cannot read, as the
// points above and below are for the Commands table: each has the folder's entry name first,
// then the values of the working folder's text.
const (
	textFaultNoTableIn     = "The full suite of %s did not start: its section in %s has no table."
	textFixNoTableIn       = "Add a table with the columns Kind, Command and Result file under Commands in %s."
	textFaultNoFullIn      = "The full suite of %s did not start: its section in %s has no full command."
	textFixNoFullIn        = "Add a row of kind full to Commands in %s in %s."
	textFaultNoCmdIn       = "The full suite of %s did not start: the full row of its section in %s has no command."
	textFixNoCmdIn         = "Write the command that runs the whole test suite in the full row of Commands in %s."
	textFaultBadCmdIn      = "The full suite of %s did not start: the command of its full row is too long or has a NUL."
	textFaultBadFileIn     = "The full suite of %s did not start: its result file is no path below the repository."
	textFaultPlanReadIn    = "The full suite of %s did not start: qory could not read the %s."
	textFixFormatIn        = "Set the Result format of the full row of Commands in %s to a format qory reads: %s."
	textFixFormatNoneIn    = "Set the Result format of the full row of Commands in %s to none: the row has no Result file."
	textFaultFormatIn      = "The full row of Commands in %s has the Result format %s."
	textFaultNoFormatIn    = "The full row of Commands in %s has no Result format."
	textFaultNoColumnIn    = "The table of Commands in %s has no column %s."
	textFaultColumnTwiceIn = "The table of Commands in %s has the column %s twice."
	textFaultSpelledIn     = "The table of Commands in %s spells %s as %s."
	textFaultHiddenIn      = "The table of Commands in %s has a hidden character in %s."
)

// textFor is a text of the full suite: dot with args for the working folder's suite, name
// "", and in with name and then args for the suite of the change request folder name.
func textFor(name, dot, in string, args ...any) string {
	if name == "" {
		return fmt.Sprintf(dot, args...)
	}
	return fmt.Sprintf(in, append([]any{name}, args...)...)
}

// The point of a full row whose Result format does not fit its Result file. The fix for a
// row with a file lists the formats of [suite.Formats], joined by ", "; with junit alone,
// qory run prints it in 90 characters after "qory run: ". A value is shown by [cellText].
const (
	textFixFormat     = "Set the Result format of the full row in the plan to a format qory reads: %s."
	textFixFormatNone = "Set the Result format of the full row in the plan to none: the row has no Result file."
	textFaultFormat   = "The plan's full row has the Result format %s."
	textFaultNoFormat = "The plan's full row has no Result format."
)

// The causes of a Commands table whose header qory does not read, with the fix
// [textFixNoTable]. A column is one that qory reads; a cell is shown by [cellText], so that
// each cause has at most 90 bytes.
const (
	textFaultNoColumn      = "The plan's Commands table has no column %s."
	textFaultColumnTwice   = "The plan's Commands table has the column %s twice."
	textFaultColumnSpelled = "The plan's Commands table spells %s as %s."
	textFaultColumnHidden  = "The plan's Commands table has a hidden character in %s."
)

// maxCellText is the most characters of a cell of the plan that a cause shows.
const maxCellText = 30

// faultOf is the fault for err, an error of [launchFull] or of [suite.Command], for a
// workflow whose plan type is plan, with written whether the run's stage writes the type.
// A push does not change the version that a gate approved, which is the version qory reads
// for a type that the stage does not write, so the session cannot fix a cause in that
// plan: the fault has the fix of [textFixWriter] and is not fixable.
func faultOf(err error, plan string, written bool) *suiteFault {
	return faultIn(err, plan, written, "")
}

// faultIn is [faultOf] for the section of the change request folder name, "" for the
// Commands table of the working folder: its texts name the folder and its section.
func faultIn(err error, plan string, written bool, name string) *suiteFault {
	// reason is why the suite did not run, for the verdict's full_suite: a plan with no
	// command that qory can run, but for a work item with no plan and a plan that is too
	// big to read.
	reason := textNotRunPlan
	fixable := func(text, fix string) *suiteFault {
		if !written {
			fix = fmt.Sprintf(textFixWriter, plan)
		}
		return &suiteFault{point: runapi.Point{Text: text, Action: "run_again", Fix: fix}, fixable: written, reason: reason}
	}
	var format *suite.FormatError
	var column *suite.ColumnError
	switch {
	case errors.As(err, &format) && format.NoFile:
		return fixable(formatTextIn(format.Format, name), textFor(name, textFixFormatNone, textFixFormatNoneIn))
	case errors.As(err, &format):
		return fixable(formatTextIn(format.Format, name), textFor(name, textFixFormat, textFixFormatIn, strings.Join(suite.Formats(), ", ")))
	case errors.As(err, &column):
		return fixable(columnTextIn(column, name), textFor(name, textFixNoTable, textFixNoTableIn))
	case errors.Is(err, suite.ErrNoCommands):
		return fixable(textFor(name, textFaultNoTable, textFaultNoTableIn, plan), textFor(name, textFixNoTable, textFixNoTableIn))
	case errors.Is(err, suite.ErrNoFull):
		return fixable(textFor(name, textFaultNoFull, textFaultNoFullIn, plan), textFor(name, textFixNoFull, textFixNoFullIn, plan))
	case errors.Is(err, suite.ErrNoCommand):
		return fixable(textFor(name, textFaultNoCmd, textFaultNoCmdIn, plan), textFor(name, textFixNoCmd, textFixNoCmdIn))
	case errors.Is(err, suite.ErrBadCommand):
		return fixable(textFor(name, textFaultBadCmd, textFaultBadCmdIn), textFixBadCmd)
	case errors.Is(err, suite.ErrBadResultFile):
		return fixable(textFor(name, textFaultBadFile, textFaultBadFileIn), textFixBadFile)
	case errors.Is(err, errPlanTooBig):
		reason = textNotRunPlanRead
		return fixable(fmt.Sprintf(textFaultTooBig, plan), fmt.Sprintf(textFixTooBig, plan))
	case err == errNoPlan:
		reason = textNotRunNoPlanIn
		return fixable(fmt.Sprintf(textFaultNoPlan, plan), fmt.Sprintf(textFixNoPlan, plan))
	case errors.Is(err, errPlanNotApproved):
		return &suiteFault{point: runapi.Point{Text: fmt.Sprintf(textFaultNotApproved, plan), Action: "run_again", Fix: fmt.Sprintf(textFixNotApproved, plan)}, reason: textNotRunNotApproved}
	case errors.Is(err, suite.ErrBadStart):
		return &suiteFault{point: runapi.Point{Text: textFaultBadStart, Action: "run_again"}, reason: textNotRunBadStart}
	}
	return &suiteFault{point: runapi.Point{Text: textFor(name, textFaultPlanRead, textFaultPlanReadIn, plan), Action: "run_again"}, reason: textNotRunPlanRead}
}

// formatText is the cause of a full row with the Result format value, "" for none, shown by
// [cellText].
func formatText(value string) string { return formatTextIn(value, "") }

// formatTextIn is [formatText] for the section of the change request folder name.
func formatTextIn(value, name string) string {
	if value == "" {
		return textFor(name, textFaultNoFormat, textFaultNoFormatIn)
	}
	return textFor(name, textFaultFormat, textFaultFormatIn, cellText(value))
}

// columnText is the cause of a Commands table whose header has the problem of err.
func columnText(err *suite.ColumnError) string { return columnTextIn(err, "") }

// columnTextIn is [columnText] for the section of the change request folder name.
func columnTextIn(err *suite.ColumnError, name string) string {
	switch err.Problem {
	case suite.ColumnMissing:
		return textFor(name, textFaultNoColumn, textFaultNoColumnIn, err.Column)
	case suite.ColumnTwice:
		return textFor(name, textFaultColumnTwice, textFaultColumnTwiceIn, err.Column)
	case suite.ColumnSpelled:
		return textFor(name, textFaultColumnSpelled, textFaultSpelledIn, err.Column, cellText(err.Cell))
	}
	return textFor(name, textFaultColumnHidden, textFaultHiddenIn, cellText(err.Cell))
}

// cellText is value, a cell of the plan, quoted when it has a character that a line does
// not show, then cut to [maxCellText] characters, so that the cut bounds what a line shows.
func cellText(value string) string {
	value = hostgit.Shown(value)
	if r := []rune(value); len(r) > maxCellText {
		value = string(r[:maxCellText]) + "…"
	}
	return value
}

// line is the line of qory run for the fault: the fix first, then the cause on the next line; a
// fault with no fix is its cause alone.
func (f *suiteFault) line() string {
	if f.point.Fix == "" {
		return shownLine(f.point.Text)
	}
	return f.point.Fix + "\n  " + shownLine(f.point.Text)
}

// textFaultNoGitIn is the point of a change request folder with no .git folder, with the
// folder's name.
const textFaultNoGitIn = "The full suite of %s did not start: its folder has no .git folder."

// noGitFolderFault is the fault of the change request folder name, which has no .git folder.
func noGitFolderFault(name string) *suiteFault {
	return &suiteFault{point: runapi.Point{Text: fmt.Sprintf(textFaultNoGitIn, name), Action: "run_again"}, reason: textNotRunNoGit}
}

// noRunAPIFault is the fault of a run whose run API cannot be reached at the launch.
func noRunAPIFault() *suiteFault {
	return &suiteFault{point: runapi.Point{Text: textFaultNoRunAPI, Action: "run_again"}, reason: textNotRunNoRunAPI}
}

// noPlanFault is the fault of a session whose workflow has no plan type in the stack, and whose
// HEAD moved: the agent cannot add a plan type to the stack. A workflow with write-no-push access
// cannot reach it: [fullSuiteNoPlan] stops that run first. A workflow with write access and no
// plan type does.
func noPlanFault(workflow string) *suiteFault {
	return &suiteFault{point: runapi.Point{Text: fmt.Sprintf(textFaultNoPlanIn, workflow), Action: "run_again"}, reason: textNotRunNoPlanIn}
}

// noGitFault is the fault of a session's folder with no .git folder.
func noGitFault() *suiteFault {
	return &suiteFault{point: runapi.Point{Text: textFaultNoGit, Action: "run_again"}, reason: textNotRunNoGit}
}

// noAfterFault is the fault of a session that succeeded while its after step did not run.
func noAfterFault() *suiteFault {
	return &suiteFault{point: runapi.Point{Text: textPointNoAfter, Action: "run_again"}, reason: textNotRunNoAfter}
}
