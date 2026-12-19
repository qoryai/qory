package cmd

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/qoryai/forager/event"
	"github.com/qoryai/forager/session"
	"github.com/qoryai/forager/wall"

	"github.com/qoryai/qory/internal/compose"
	"github.com/qoryai/qory/internal/hookrun"
)

// enrichHook is [checkHook] of the kind enrich.
func enrichHook(index int, name, run string) compose.Hook {
	h := checkHook(index, name, run)
	h.Kind = "enrich"
	return h
}

// notesScript is a hook program that writes its notes, with a zero width space, which qory
// escapes.
const notesScript = "#!/bin/sh\nprintf 'Use the cache.\\342\\200\\213\\n' > \"$QORY_HOOK_NOTES\"\n"

// notesText is the copy of the notes of [notesScript].
const notesText = "Use the cache.<U+200B>\n"

// withNotes gives the case's session the run's notes, with the folder of the inputs folder
// a new folder, and returns them.
func (c *hookCase) withNotes(t *testing.T) *runNotes {
	t.Helper()
	n := &runNotes{under: t.TempDir()}
	c.setup.notes = n
	return n
}

// TestAProgramEnrichHookWritesNotesOutsideTheCheckout: an enrich program hook gets the path
// of notes.md in the folder hook-notes-1-0 outside the checkout, writable in its container, and
// its notes are taken as hook-notes/<session>-<index>.md, with hidden characters escaped.
// The program stays the last mount.
func TestAProgramEnrichHookWritesNotesOutsideTheCheckout(t *testing.T) {
	hc := newHookCase(t, map[string]string{"scripts/notes.sh": notesScript}, enrichHook(0, "notes.sh", "scripts/notes.sh"))
	notes := hc.withNotes(t)
	hc.end(t, hc.open(t))
	dir := filepath.Join(notes.under, "hook-notes-1-0")
	if len(hc.ran) != 1 {
		t.Fatalf("%d containers ran, want 1", len(hc.ran))
	}
	c := hc.ran[0]
	if !slices.Contains(c.Mounts, wall.Mount{Path: dir}) || strings.HasPrefix(dir, hc.checkout) {
		t.Errorf("the mounts %+v, want %s writable, outside the checkout", c.Mounts, dir)
	}
	if last := c.Mounts[len(c.Mounts)-1]; !last.ReadOnly || !strings.HasSuffix(last.Path, "/0") {
		t.Errorf("the last mount %+v, want the program read-only", last)
	}
	if want := []string{"HOME=/tmp", envHookNotes + "=" + filepath.Join(dir, "notes.md")}; !slices.Equal(c.Session.Env, want) {
		t.Errorf("the container's variables %q, want %q", c.Session.Env, want)
	}
	want := []hookNote{{Point: "after-review-round", Hook: "notes.sh", File: "hook-notes/1-0.md", text: notesText}}
	if got := notes.entries(); !slices.Equal(got, want) {
		t.Errorf("the notes %+v, want %+v", got, want)
	}
	if r := hc.records(t); len(r) != 1 || r[0].Verdict != hookrun.Green || r[0].NotesSkipped != "" {
		t.Errorf("records %+v", r)
	}
}

// TestAnEmptyOrMissingNotesFileAddsNothing: an enrich hook that writes an empty file, and one
// that writes none, add no notes and no line to their records.
func TestAnEmptyOrMissingNotesFileAddsNothing(t *testing.T) {
	hc := newHookCase(t, map[string]string{"empty.sh": "#!/bin/sh\n: > \"$QORY_HOOK_NOTES\"\n", "none.sh": "#!/bin/sh\n"},
		enrichHook(0, "empty.sh", "empty.sh"), enrichHook(1, "none.sh", "none.sh"))
	notes := hc.withNotes(t)
	hc.end(t, hc.open(t))
	if got := notes.entries(); got != nil {
		t.Errorf("the notes %+v, want none", got)
	}
	r := hc.records(t)
	if len(r) != 2 || r[0].NotesSkipped != "" || r[1].NotesSkipped != "" {
		t.Errorf("records %+v", r)
	}
}

// TestACheckHookGetsNoNotesFile: a check hook of a run that takes notes gets no variable and
// no folder for them.
func TestACheckHookGetsNoNotesFile(t *testing.T) {
	hc := newHookCase(t, map[string]string{"check.sh": "#!/bin/sh\n"}, checkHook(0, "check.sh", "check.sh"))
	notes := hc.withNotes(t)
	hc.end(t, hc.open(t))
	if len(hc.ran) != 1 || !slices.Equal(hc.ran[0].Session.Env, []string{"HOME=/tmp"}) || len(hc.ran[0].Mounts) != 4 {
		t.Fatalf("the containers %+v, want one with HOME alone and no mount of notes", hc.ran)
	}
	if entries, err := os.ReadDir(notes.under); err != nil || len(entries) != 0 {
		t.Errorf("the folder of the inputs folder has %v (%v), want nothing", entries, err)
	}
}

// TestAnAgentEnrichHooksNotesAreTaken: an agent enrich hook gets notes.md in its reports
// folder as qory.hook_session.notes, and its notes are taken as a program hook's are; a
// review agent hook gets no notes path.
func TestAnAgentEnrichHooksNotesAreTaken(t *testing.T) {
	enrich := agentHook(0)
	enrich.Kind = "enrich"
	hc := newHookCase(t, nil, enrich)
	notes := hc.withNotes(t)
	joins := hc.withAgents(t, func(j agentJoin) (*session.Result, error) {
		writeTestFile(t, j.report, `{"reviewer":"licence-reviewer","findings":[]}`)
		writeTestFile(t, j.notes, "The licences are MIT.\n")
		return &session.Result{State: event.StateSucceeded}, nil
	}, enrich)
	hc.end(t, hc.open(t))
	if len(*joins) != 1 || (*joins)[0].notes != filepath.Join(filepath.Dir((*joins)[0].report), "notes.md") {
		t.Fatalf("the joins %+v, want one with notes.md beside its report", *joins)
	}
	want := []hookNote{{Point: "after-review-round", Hook: "licence-reviewer", File: "hook-notes/1-0.md", text: "The licences are MIT.\n"}}
	if got := notes.entries(); !slices.Equal(got, want) {
		t.Errorf("the notes %+v, want %+v", got, want)
	}

	review := newHookCase(t, nil, agentHook(0))
	review.withNotes(t)
	reviewJoins := review.withAgents(t, writesReport(t, `{"reviewer":"licence-reviewer","findings":[]}`), agentHook(0))
	review.end(t, review.open(t))
	if len(*reviewJoins) != 1 || (*reviewJoins)[0].notes != "" {
		t.Errorf("the review hook's joins %+v, want one with no notes path", *reviewJoins)
	}
}

// TestANotesFileThatIsALinkOrTooLargeIsNotCopied: a link at the notes file's path, and a file
// over 1 MiB, add no notes, and the hook's record says why in one line. The hook stays green.
func TestANotesFileThatIsALinkOrTooLargeIsNotCopied(t *testing.T) {
	hc := newHookCase(t, map[string]string{
		"link.sh":  "#!/bin/sh\nln -s \"$0\" \"$QORY_HOOK_NOTES\"\n",
		"large.sh": "#!/bin/sh\nhead -c 1048577 /dev/zero > \"$QORY_HOOK_NOTES\"\n",
	}, enrichHook(0, "link.sh", "link.sh"), enrichHook(1, "large.sh", "large.sh"))
	notes := hc.withNotes(t)
	hc.end(t, hc.open(t))
	if got := notes.entries(); got != nil {
		t.Errorf("the notes %+v, want none", got)
	}
	r := hc.records(t)
	want := []string{
		"The notes file is a link, or is below a folder that is a link, so no agent gets it.",
		"The notes file is larger than 1 MiB, so no agent gets it.",
	}
	if len(r) != 2 || r[0].NotesSkipped != want[0] || r[1].NotesSkipped != want[1] || r[0].Verdict != hookrun.Green || r[1].Verdict != hookrun.Green {
		t.Errorf("records %+v, want green with the lines %q", r, want)
	}
}

// TestAHooksInputsHaveTheNotesBesideThem: the inputs.json of an agent hook's home has the
// path of its notes in qory.hook_session and the run's notes so far in qory.hook_notes, each
// copied beside it.
func TestAHooksInputsHaveTheNotesBesideThem(t *testing.T) {
	var r *codeRun
	home := t.TempDir()
	taken := []hookNote{{Point: "after-hello", Hook: "notes.sh", File: "hook-notes/1-0.md", text: "Use the cache.\n"}}
	if err := r.writeHookInputs(hookHome{dir: home}, qoryInputs{RunID: "run_1"}, "/in/review-reports-2/a.json", "/in/review-reports-2/notes.md", "", taken, nil); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(home, inputsFile))
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Qory map[string]json.RawMessage `json:"qory"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	if got := string(doc.Qory["hook_session"]); got != `{"report":"/in/review-reports-2/a.json","notes":"/in/review-reports-2/notes.md"}` {
		t.Errorf("hook_session is %s", got)
	}
	if got := string(doc.Qory["hook_notes"]); got != `[{"point":"after-hello","hook":"notes.sh","file":"hook-notes/1-0.md"}]` {
		t.Errorf("hook_notes is %s", got)
	}
	if copied, err := os.ReadFile(filepath.Join(home, "hook-notes", "1-0.md")); err != nil || string(copied) != "Use the cache.\n" {
		t.Errorf("the copy is %q (%v)", copied, err)
	}
}
