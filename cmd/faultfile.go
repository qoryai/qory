package cmd

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"

	"github.com/qoryai/forager/event"
	"github.com/qoryai/forager/session"
	"github.com/qoryai/integrations/contracts"

	"github.com/qoryai/qory/internal/faultfile"
	"github.com/qoryai/qory/internal/integration"
	"github.com/qoryai/qory/internal/suite"
)

// The words of a fault file that the harness left in the outbox. Line 1 is the fix, with the
// harness's reason, or the cause of a file that qory cannot read; line 2 says what qory did:
// textFaultPushed after the push step of a run from a run code, textFaultLocal after a local
// run with a submit program.
const (
	textFault           = "Fix the fault that the harness reports: %s"
	textFaultUnread     = "Fix the fault file of the harness to match contracts/harness/v1/fault.schema.json. The harness left a fault file that qory cannot read: %s."
	textFaultPushed     = "\n  The harness left .qory/outbox/fault.json, so qory pushed nothing and stored no output."
	textFaultLocal      = "\n  The harness left .qory/outbox/fault.json, so qory pushed nothing."
	textFaultFileTooBig = "the file has more than %d bytes"
)

// textReadTooBig is the error of [readRegular] for a file over its limit, which a test keeps
// equal to that error.
const textReadTooBig = "the output has more than %d bytes"

// harnessFault is the error of a session that left a fault file in the outbox: its line, and
// the end code harness_invalid.
type harnessFault struct{ text string }

func (e *harnessFault) Error() string { return e.text }

// EndCode is harness_invalid.
func (e *harnessFault) EndCode() contracts.EndCode { return contracts.EndCodeHarnessInvalid }

// readFault reads the fault file in the outbox under root, the checkout or the working folder,
// with did as line 2 of its error: nil when the outbox has no fault file, and a [*harnessFault]
// otherwise, with the harness's reason, or with the cause for a file that qory cannot read. The
// session wrote the file, so the read stays inside root, as [readOutput] does: a .qory or an
// outbox that is not a folder has no fault file, and a link as the file, a file that is not a
// regular file, and a file over [maxOutputBytes] are files that qory cannot read.
func readFault(root, did string) error {
	unread := func(cause string) error {
		return &harnessFault{fmt.Sprintf(textFaultUnread, cause) + did}
	}
	dir, err := os.OpenRoot(root)
	if err != nil {
		return unread(shownError(err))
	}
	defer dir.Close()
	for _, folder := range []string{".qory", outboxRel} {
		info, err := dir.Lstat(folder)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			return nil
		case err != nil:
			return unread(shownError(err))
		case !info.IsDir():
			return nil
		}
	}
	name := path.Join(outboxRel, faultfile.Name)
	info, err := dir.Lstat(name)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil
	case err != nil:
		return unread(shownError(err))
	case !info.Mode().IsRegular():
		return unread("the file is a link, or not a regular file")
	case info.Size() > maxOutputBytes:
		return unread(fmt.Sprintf(textFaultFileTooBig, maxOutputBytes))
	}
	content, err := readRegular(dir, name, maxOutputBytes)
	switch {
	case err != nil && err.Error() == fmt.Sprintf(textReadTooBig, maxOutputBytes):
		// The file grew past the limit after the Lstat.
		return unread(fmt.Sprintf(textFaultFileTooBig, maxOutputBytes))
	case err != nil:
		return unread(shownError(err))
	}
	reason, err := faultfile.Reason(content)
	if err != nil {
		return unread(err.Error())
	}
	return &harnessFault{fmt.Sprintf(textFault, integration.PrintableWithin(reason, faultfile.MaxReason)) + did}
}

// faultOutcome is the outcome a run closes with after its session ended with out and left a
// fault file: failed with the end code harness_invalid after a session that succeeded, with
// exit 1, or that failed with no end code as its reason, with the session's exit code. A session
// that timed out, was cancelled or paused, or failed with an end code, keeps its end.
func faultOutcome(out session.Outcome) session.Outcome {
	switch {
	case out.State == event.StateSucceeded:
		return session.Outcome{State: event.StateFailed, Reason: string(contracts.EndCodeHarnessInvalid), ExitCode: 1}
	case out.State == event.StateFailed && out.Reason == "":
		return session.Outcome{State: event.StateFailed, Reason: string(contracts.EndCodeHarnessInvalid), ExitCode: out.ExitCode}
	}
	return out
}

// clearAfterFault removes the suite's folder of a session that left a fault file, as
// [suiteRun.after] does after every other session, so no file of the suite is left for the
// push step. A nil r has no suite.
func (r *suiteRun) clearAfterFault() {
	if r == nil {
		return
	}
	if err := suite.Clear(r.dir); err != nil {
		r.said(fmt.Sprintf(textSuiteNoClear, shownError(err)))
	}
}

// skipHolds reports whether a suite that the after step skipped had no command to run: HEAD
// of the workspace is the tested commit or the commit that the session started at, or has no
// commit. The script also skips a workspace with a fault file that qory reads, but qory then
// ends the session on that file and reads no result of the suite.
func (r *suiteRun) skipHolds(ctx context.Context) bool {
	head := headCommit(ctx, r.dir)
	return head == "" || head == r.tested || head == r.start
}
