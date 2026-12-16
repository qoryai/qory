package cmd

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/qoryai/forager/event"
	"github.com/qoryai/forager/session"
	"github.com/qoryai/integrations/contracts"
)

// TestAFaultFileClosesHarnessInvalidAfterASessionThatSucceededOrFailed is [pushEnding.outcome]
// for a push step that a fault file failed: harness_invalid after a session that succeeded,
// with exit 1, and after one that failed with no end code, with its exit code. Any other end
// of the session, and a stop during the step, keep their close.
func TestAFaultFileClosesHarnessInvalidAfterASessionThatSucceededOrFailed(t *testing.T) {
	fault := &runLineError{&harnessFault{"Fix the fault that the harness reports: x"}}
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
	} {
		if got := c.ending.outcome(fault); got != c.want {
			t.Errorf("%s: the run closes with %+v, want %+v", name, got, c.want)
		}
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
		if err := os.WriteFile(p, []byte(`{"reason": "x"}`), 0o644); err != nil {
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
		if err := readFault(root, textFaultPushed); err != nil {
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
