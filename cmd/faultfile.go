package cmd

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"strings"

	"github.com/qoryai/forager/event"
	"github.com/qoryai/forager/session"
	"github.com/qoryai/integrations/contracts"

	"github.com/qoryai/qory/internal/faultfile"
	"github.com/qoryai/qory/internal/integration"
	"github.com/qoryai/qory/internal/preparation"
	"github.com/qoryai/qory/internal/report"
	"github.com/qoryai/qory/internal/suite"
)

// The words of a fault file that the harness left in the outbox. Line 1 is the fix, with the
// module that wrote the file and its reason, or the cause of a file that qory cannot read;
// line 2 says what qory did: textFaultPushed after the push step of a run from a run code,
// textFaultLocal after a local run with a submit program.
const (
	textFault           = "Fix the fault that the harness's %s module reports: %s"
	textFaultUnread     = "Fix the fault file of the harness to match contracts/harness/v1/fault.schema.json. The harness left a fault file that qory cannot read: %s."
	textFaultPushed     = "\n  The harness left .qory/outbox/fault.json, so qory stored no output."
	textFaultLocal      = "\n  The harness left .qory/outbox/fault.json, so qory pushed nothing."
	textFaultFileTooBig = "the file has more than %d bytes"
)

// textFaultReport is the line of a reviewer with no valid report in a review: the module of
// the reviewer's agent, and the cause of [roleReport.cause].
const textFaultReport = "Fix the harness's %s module: %s"

// textReadTooBig is the error of [readRegular] for a file over its limit, which a test keeps
// equal to that error.
const textReadTooBig = "the output has more than %d bytes"

// harnessFault is the error of a session that left a fault file in the outbox, or of a review
// with a reviewer that left no valid report, see [reportFault]: its line, and
// the end code harness_invalid. fault is the module that wrote a fault file that qory read,
// or the module of the reviewer's agent, with its from by [faultFrom], which the run's close
// gets; nil for a file that qory cannot read and for a full suite that could not run. push is
// the error of the push after the fault, nil for none: Error has it after text, and no Unwrap
// has it, so the run ends with the fault whatever the push did. reason is the reason in a fault
// file, or the cause for each reviewer, alone, "" for any other fault: a member reads it, since they
// cannot fix the harness.
type harnessFault struct {
	text   string
	fault  *contracts.RunFault
	push   error
	reason string
}

func (e *harnessFault) Error() string {
	if e.push == nil {
		return e.text
	}
	return e.text + "\nqory run: " + strings.TrimPrefix(e.push.Error(), "qory run: ")
}

// withPush is fault, a [*harnessFault], with pushErr as the error of the push after it, nil for
// a push that passed.
func withPush(fault, pushErr error) error {
	var f *harnessFault
	if pushErr == nil || !errors.As(fault, &f) {
		return fault
	}
	return &harnessFault{text: f.text, fault: f.fault, push: pushErr}
}

// EndCode is harness_invalid.
func (e *harnessFault) EndCode() contracts.EndCode { return contracts.EndCodeHarnessInvalid }

// readFault reads the fault file in the outbox under root, the checkout or the working folder,
// with did as line 2 of its error: nil when the outbox has no fault file, and a [*harnessFault]
// otherwise: with the module and the reason of the file, and the module's from by rep, the
// report of the session's compose; or with the cause for a file that qory cannot read. The
// session wrote the file, so the read stays inside root, as [readOutput] does: a .qory or an
// outbox that is not a folder has no fault file, and a link as the file, a file that is not a
// regular file, and a file over [maxOutputBytes] are files that qory cannot read.
func readFault(root, did string, rep report.Report) error {
	unread := func(cause string) error {
		return &harnessFault{text: fmt.Sprintf(textFaultUnread, cause) + did}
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
	fault, err := faultfile.Read(content)
	if err != nil {
		return unread(err.Error())
	}
	reason := integration.PrintableWithin(fault.Reason, faultfile.MaxReason)
	text := fmt.Sprintf(textFault, integration.PrintableWithin(fault.Module, faultfile.MaxModule), reason) + did
	return &harnessFault{text: text, reason: reason, fault: &contracts.RunFault{Module: fault.Module, From: faultFrom(fault.Module, rep)}}
}

// reportFault is the [*harnessFault] of missing, the expected reviewers of the workflow that
// left no valid report, nil for none: a line for each, with the
// module that provides the reviewer's agent by rep, the report of the session's compose, or
// the module of the workflow when rep has no such agent. The close gets the first one's
// module.
func reportFault(missing []roleReport, workflow string, rep report.Report) error {
	if len(missing) == 0 {
		return nil
	}
	var lines, causes, modules []string
	for _, rr := range missing {
		module := workflowModule(rep, workflow)
		for _, e := range rep.Entries {
			if e.Kind == "agents" && e.Name == rr.Role {
				module = e.Module
			}
		}
		cause := rr.cause()
		lines, causes, modules = append(lines, fmt.Sprintf(textFaultReport, module, cause)), append(causes, cause), append(modules, module)
	}
	return &harnessFault{text: strings.Join(lines, "\nqory run: "), fault: &contracts.RunFault{Module: modules[0], From: faultFrom(modules[0], rep)}, reason: strings.Join(causes, "\n")}
}

// Where the module that wrote a fault file comes from, see [faultFrom].
const (
	faultFromQory      = "qory"
	faultFromWorkspace = "workspace"
)

// qoryHarnessRepository is the repository of the Qory harness, as <host>/<path>.
const qoryHarnessRepository = "github.com/qoryai/harness"

// faultFrom is where module, the module that wrote a fault file, comes from, by rep, the
// report of the session's compose: [faultFromQory] for a module whose git source is
// [qoryHarnessRepository], at any ref, and for a module that rep does not list;
// [faultFromWorkspace] for any other module, such as a path module or a module of the
// workspace's repository. core and a module of the base stack that the checkout's
// qory.yaml extends count by the base's source.
func faultFrom(module string, rep report.Report) string {
	for _, m := range rep.Modules {
		if m.Name != module {
			continue
		}
		source := m.Source
		if (m.Name == "core" || m.Base) && rep.Base != nil {
			source = rep.Base.Source
		}
		if isQoryHarness(gitOf(source)) {
			return faultFromQory
		}
		return faultFromWorkspace
	}
	return faultFromQory
}

// isQoryHarness reports whether git, a git URL in https or ssh form, with .git at the end
// or without, is [qoryHarnessRepository], its path compared by the rules of the host's
// forge entry, see [preparation.SameRepository].
func isQoryHarness(git string) bool {
	system, path, ok := remoteSystemPath(git)
	host, repository, _ := strings.Cut(qoryHarnessRepository, "/")
	return ok && system == host && preparation.SameRepository(system, path, repository)
}

// gitOf is the repository of source, a source as the report has it ([stack.Source.String]):
// the URL before the # of a git source, and "" for a path source.
func gitOf(source string) string {
	git, _, ok := strings.Cut(source, "#")
	if !ok {
		return ""
	}
	return git
}

// runFaultOf is the module that wrote the fault file of the first of errs that is a
// [*harnessFault], or the module of [reportFault], with its from, for the run's close: nil
// when none is, and for a fault file that qory cannot read or a full suite that could not run.
func runFaultOf(errs ...error) *contracts.RunFault {
	for _, err := range errs {
		var fault *harnessFault
		if errors.As(err, &fault) {
			return fault.fault
		}
	}
	return nil
}

// faultOutcome is the outcome a run closes with after its session ended with out and a
// [*harnessFault]: failed with the end code harness_invalid after a session that succeeded, with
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
	return skips(headCommit(ctx, r.dir), r.start, r.tested)
}
