package cmd

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/qoryai/forager/event"
	"github.com/qoryai/forager/session"
	"github.com/qoryai/integrations/contracts"

	"github.com/qoryai/qory/internal/preparation"
	"github.com/qoryai/qory/internal/report"
)

// TestAFaultFileClosesHarnessInvalidAfterASessionThatSucceededOrFailed is [pushEnding.outcome]
// for a push step that a fault file failed: harness_invalid after a session that succeeded,
// with exit 1, and after one that failed with no end code, with its exit code. Any other end
// of the session, and a stop during the step, keep their close. An error of the push after the
// fault changes none of them.
func TestAFaultFileClosesHarnessInvalidAfterASessionThatSucceededOrFailed(t *testing.T) {
	fault := &harnessFault{text: "Fix the fault that the harness's core module reports: x"}
	moved := &runLineError{&preparation.HeadChanged{Branch: "qory/w1", System: "git.example", Path: "acme/site"}}
	invalid := string(contracts.EndCodeHarnessInvalid)
	timedOut := session.Outcome{State: event.StateCancelled, Reason: event.ReasonTimeout, ExitCode: exitTimeout}
	interrupted := session.Outcome{State: event.StateCancelled, Reason: event.ReasonInterrupted, ExitCode: 130}
	paused := session.Outcome{State: event.StatePaused, Reason: event.ReasonModelKeyLimit, ExitCode: 143}
	keyRefused := session.Outcome{State: event.StateFailed, Reason: reasonModelKeyUnauthorized, ExitCode: 1}
	failed := session.Outcome{State: event.StateFailed, ExitCode: 3}
	for name, c := range map[string]struct {
		ending pushEnding
		want   session.Outcome
	}{
		"succeeded":            {pushEnding{session: session.Outcome{State: event.StateSucceeded}}, session.Outcome{State: event.StateFailed, Reason: invalid, ExitCode: 1}},
		"failed":               {pushEnding{session: failed}, session.Outcome{State: event.StateFailed, Reason: invalid, ExitCode: 3}},
		"failed, then a stop":  {pushEnding{session: failed, cut: true, stopped: true}, failed},
		"model key refused":    {pushEnding{session: keyRefused}, keyRefused},
		"timed out":            {pushEnding{session: timedOut}, timedOut},
		"interrupted":          {pushEnding{session: interrupted}, interrupted},
		"paused":               {pushEnding{session: paused}, paused},
		"succeeded, then stop": {pushEnding{session: session.Outcome{State: event.StateSucceeded}, cut: true, stopped: true}, session.Outcome{State: event.StateCancelled, Reason: event.ReasonInterrupted, ExitCode: -1}},
		"past the time limit":  {pushEnding{session: session.Outcome{State: event.StateSucceeded}, cut: true}, timedOut},
	} {
		for _, pushErr := range []error{nil, moved, &runLineError{&noPushCredential{errors.New("no push proxy")}}} {
			if got := c.ending.outcome(&runLineError{withPush(fault, pushErr)}); got != c.want {
				t.Errorf("%s, push error %v: the run closes with %+v, want %+v", name, pushErr, got, c.want)
			}
		}
	}
}

// TestFaultFromTellsQoryFromTheWorkspace is [faultFrom]: core and the modules of a base
// that is the Qory harness, in https and ssh forms, at any ref and in any case, are
// qory's; core and the modules of a base that is the workspace's repository are the
// workspace's, and so are a path module and a module of another repository; a git
// module of the Qory harness with no base is qory's, and so is a name that the report
// does not list.
func TestFaultFromTellsQoryFromTheWorkspace(t *testing.T) {
	extending := func(base string) report.Report {
		return report.Report{
			Base: &report.Base{Name: "factory", Source: base + "#main stack factory"},
			Modules: []report.Module{
				{Name: "core", Source: base + "#main:modules/core", Base: true},
				{Name: "software-factory", Source: base + "#main:modules/software-factory", Base: true},
				{Name: "harness", Source: "./harness", Pin: "working-tree"},
				{Name: "team-rules", Source: "https://git.example/acme/team-rules.git#main"},
			},
		}
	}
	for base, from := range map[string]string{
		"https://github.com/qoryai/harness":       faultFromQory,
		"https://github.com/QoryAI/Harness.git":   faultFromQory,
		"git@github.com:qoryai/harness.git":       faultFromQory,
		"ssh://git@github.com/qoryai/harness.git": faultFromQory,
		"https://github.com/acme/harness.git":     faultFromWorkspace,
		"git@git.example:acme/harness.git":        faultFromWorkspace,
	} {
		rep := extending(base)
		for module, want := range map[string]string{
			"core":             from,
			"software-factory": from,
			"harness":          faultFromWorkspace,
			"team-rules":       faultFromWorkspace,
			"unknown":          faultFromQory,
		} {
			if got := faultFrom(module, rep); got != want {
				t.Errorf("base %s, module %s: from is %q, want %q", base, module, got, want)
			}
		}
	}
	noBase := report.Report{Modules: []report.Module{
		{Name: "core", Source: "https://github.com/qoryai/harness.git#v1:modules/core"},
		{Name: "extra-checks", Source: "git@github.com:qoryai/harness.git#main:modules/extra-checks"},
		{Name: "harness", Source: "./harness", Pin: "working-tree"},
	}}
	for module, want := range map[string]string{"core": faultFromQory, "extra-checks": faultFromQory, "harness": faultFromWorkspace, "unknown": faultFromQory} {
		if got := faultFrom(module, noBase); got != want {
			t.Errorf("no base, module %s: from is %q, want %q", module, got, want)
		}
	}
}

// TestReadFaultNamesTheModule is the line of a fault file that qory reads, with the module
// that wrote it and its reason, and the module and its from that the close gets.
func TestReadFaultNamesTheModule(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, ".qory", "outbox"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".qory", "outbox", "fault.json"), []byte(`{"reason": "The checks script exited 2.", "module": "harness"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	rep := report.Report{Modules: []report.Module{{Name: "harness", Source: "./harness"}}}
	var fault *harnessFault
	if err := readFault(root, textFaultPushed, rep); !errors.As(err, &fault) {
		t.Fatalf("readFault returned %v, want a fault", err)
	}
	want := "Fix the fault that the harness's harness module reports: The checks script exited 2." + textFaultPushed
	if fault.text != want || fault.fault == nil || *fault.fault != (contracts.RunFault{Module: "harness", From: faultFromWorkspace}) {
		t.Errorf("the fault is %q, %+v, want %q, harness, workspace", fault.text, fault.fault, want)
	}
}

// TestReadFaultFindsNoFileUnderAFileOrALink is a .qory, or an outbox, that is a file or a
// link to a folder with a fault file: readFault finds no fault file.
func TestReadFaultFindsNoFileUnderAFileOrALink(t *testing.T) {
	elsewhere := t.TempDir()
	if err := os.MkdirAll(filepath.Join(elsewhere, "outbox"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{filepath.Join(elsewhere, "fault.json"), filepath.Join(elsewhere, "outbox", "fault.json")} {
		if err := os.WriteFile(p, []byte(`{"reason": "x", "module": "core"}`), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for name, build := range map[string]func(root string) error{
		".qory is a file": func(root string) error { return os.WriteFile(filepath.Join(root, ".qory"), nil, 0o644) },
		".qory is a link": func(root string) error { return os.Symlink(elsewhere, filepath.Join(root, ".qory")) },
		"the outbox is a file": func(root string) error {
			if err := os.Mkdir(filepath.Join(root, ".qory"), 0o755); err != nil {
				return err
			}
			return os.WriteFile(filepath.Join(root, ".qory", "outbox"), nil, 0o644)
		},
		"the outbox is a link": func(root string) error {
			if err := os.Mkdir(filepath.Join(root, ".qory"), 0o755); err != nil {
				return err
			}
			return os.Symlink(elsewhere, filepath.Join(root, ".qory", "outbox"))
		},
	} {
		root := t.TempDir()
		if err := build(root); err != nil {
			t.Fatal(err)
		}
		if err := readFault(root, textFaultPushed, report.Report{}); err != nil {
			t.Errorf("%s: readFault returned %v, want no fault file", name, err)
		}
	}
}

// TestReadRegularSaysTextReadTooBig keeps [textReadTooBig] equal to the error of
// [readRegular] for a file over its limit, which readFault turns into the fault file's cause.
func TestReadRegularSaysTextReadTooBig(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "f"), []byte("12345"), 0o644); err != nil {
		t.Fatal(err)
	}
	dir, err := os.OpenRoot(root)
	if err != nil {
		t.Fatal(err)
	}
	defer dir.Close()
	if _, err := readRegular(dir, "f", 4); err == nil || err.Error() != fmt.Sprintf(textReadTooBig, 4) {
		t.Errorf("readRegular returned %v, want %q", err, fmt.Sprintf(textReadTooBig, 4))
	}
}

// TestASkipHoldsOnlyAtTheTestedOrStartCommitOrWithNoCommit is [suiteRun.skipHolds]: a
// workspace with no commit, as after a session that started at none, a HEAD that is the
// tested commit, and a HEAD that is the start commit keep the script's skip; a HEAD that is
// neither, with a tested commit or with none, does not.
func TestASkipHoldsOnlyAtTheTestedOrStartCommitOrWithNoCommit(t *testing.T) {
	empty := t.TempDir()
	gitIn(t, empty, "init", "--quiet")
	dir := t.TempDir()
	first := newRepo(t, dir, "a.txt", "a\n")
	for name, c := range map[string]struct {
		dir, tested, start string
		want               bool
	}{
		"no commit, no tested commit": {empty, "", "", true},
		"no commit, a tested commit":  {empty, "1212121212121212121212121212121212121212", "", true},
		"HEAD is the tested commit":   {dir, first, "", true},
		"HEAD is the start commit":    {dir, "", first, true},
		"HEAD is another commit":      {dir, "1212121212121212121212121212121212121212", "3434343434343434343434343434343434343434", false},
		"no tested commit":            {dir, "", "", false},
	} {
		t.Run(name, func(t *testing.T) {
			r := &suiteRun{dir: c.dir, tested: c.tested, start: c.start}
			if got := r.skipHolds(t.Context()); got != c.want {
				t.Errorf("skipHolds = %v, want %v", got, c.want)
			}
		})
	}
}

// TestReportFaultNamesTheModuleOfTheReviewersAgent is [reportFault]: the module that
// provides the agent of each reviewer, the module of the workflow for one that the report
// does not list, one line for each, and the first one's module for the close.
func TestReportFaultNamesTheModuleOfTheReviewersAgent(t *testing.T) {
	rep := report.Report{
		Modules: []report.Module{{Name: "reviews", Source: "./reviews"}, {Name: "factory", Source: "https://github.com/qoryai/harness#main"}},
		Entries: []report.Entry{{Kind: "agents", Name: "code-reviewer", Module: "reviews"}, {Kind: "skills", Name: "workflow-review", Module: "factory"}},
	}
	if err := reportFault(nil, "review", rep); err != nil {
		t.Errorf("no missing report gives the error %v, want none", err)
	}
	known, unknown := roleReport{Role: "code-reviewer", Why: "Reviewer code-reviewer wrote no report."}, roleReport{Role: "docs-reviewer"}
	const (
		knownLine   = "Fix the harness's reviews module: Reviewer code-reviewer wrote no report."
		unknownLine = "Fix the harness's factory module: Reviewer docs-reviewer wrote no valid report."
	)
	for _, c := range []struct {
		missing []roleReport
		text    string
		fault   contracts.RunFault
	}{
		{[]roleReport{known, unknown}, knownLine + "\nqory run: " + unknownLine, contracts.RunFault{Module: "reviews", From: faultFromWorkspace}},
		{[]roleReport{unknown}, unknownLine, contracts.RunFault{Module: "factory", From: faultFromQory}},
	} {
		var fault *harnessFault
		if err := reportFault(c.missing, "review", rep); !errors.As(err, &fault) || err.Error() != c.text || *fault.fault != c.fault {
			t.Errorf("the fault is %v, want %q with %+v", err, c.text, c.fault)
		}
	}
}
