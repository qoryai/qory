package cmd

import (
	"errors"
	"fmt"

	"github.com/qoryai/qory/internal/runapi"
	"github.com/qoryai/qory/internal/suite"
)

// suiteKind is how a suite that did not pass reaches the verdict.
type suiteKind int

const (
	// kindRed is a suite whose command ran and failed, whose command wrote the script's status
	// file, or whose step reached its limit before the command: the agent fixes the code.
	kindRed suiteKind = iota
	// kindFixable is a suite that did not start for a cause the agent can fix, as a red hook.
	kindFixable
	// kindUnfixable is a suite that did not start or run for a cause outside the agent's reach.
	kindUnfixable
)

// suiteFault is why no suite runs after a session that qory set one for: its point's text is
// the line of the fault that ends the run. Its cause is outside the agent's reach, so it is a
// suite of [kindUnfixable].
type suiteFault struct {
	point runapi.Point
}

// The points of a suite that did not start before the after step was set.
const (
	textFaultNoGit    = "The full suite did not start: the session's folder has no .git folder."
	textFaultBadStart = "The full suite did not start: qory could not read the commit the session started at."
	textPointNoAfter  = "The full suite did not run: the run closed before the after step."
)

// textFor is a text of the full suite: dot with args for the working folder's suite, name
// "", and in with name and then args for the suite of the change request folder name.
func textFor(name, dot, in string, args ...any) string {
	if name == "" {
		return fmt.Sprintf(dot, args...)
	}
	return fmt.Sprintf(in, append([]any{name}, args...)...)
}

// faultOf is the fault for err, an error of [suite.Command].
func faultOf(err error) *suiteFault {
	if errors.Is(err, suite.ErrBadStart) {
		return &suiteFault{point: runapi.Point{Text: textFaultBadStart, Action: "run_again"}}
	}
	return &suiteFault{point: runapi.Point{Text: textPointNoStartNone, Action: "run_again"}}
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
	return &suiteFault{point: runapi.Point{Text: fmt.Sprintf(textFaultNoGitIn, name), Action: "run_again"}}
}

// noGitFault is the fault of a session's folder with no .git folder.
func noGitFault() *suiteFault {
	return &suiteFault{point: runapi.Point{Text: textFaultNoGit, Action: "run_again"}}
}

// noAfterFault is the fault of a session that succeeded while its after step did not run.
func noAfterFault() *suiteFault {
	return &suiteFault{point: runapi.Point{Text: textPointNoAfter, Action: "run_again"}}
}
