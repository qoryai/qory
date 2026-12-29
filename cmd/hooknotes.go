package cmd

import (
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"slices"

	"github.com/qoryai/qory/internal/compose"
	"github.com/qoryai/qory/internal/reportfile"
	"github.com/qoryai/qory/internal/sourcetext"
)

// hookNotesDir is the folder beside each inputs.json that qory writes, with the notes of the
// run's enrich hooks so far, see [runNotes]: in the inputs folder and a session's home, those
// of the hooks that ran before the session; in an agent hook's home, also those of the hooks
// before it at the same session's end.
const hookNotesDir = "hook-notes"

// hookNotesFile is the file that an enrich hook writes its notes to, in the folder that qory made
// for them: the folder of a program hook, see [runNotes.programDir], or an agent hook's
// reports folder.
const hookNotesFile = "notes.md"

// envHookNotes is the variable with the path of [hookNotesFile] that a program enrich hook gets.
const envHookNotes = "QORY_HOOK_NOTES"

// textNotesSkipped is the line of an enrich hook's record whose notes qory did not copy: %s is
// why, as [reportfile.Error.What] has it, or [textNotesTooLarge].
const textNotesSkipped = "The notes file %s, so no agent gets it."

// textNotesTooLarge is why qory did not copy a notes file over [reportfile.MaxBytes].
const textNotesTooLarge = "is larger than 1 MiB"

// hookNote is one entry of qory.hook_notes: the point and the name of the enrich hook that
// wrote the notes, and File, the path of their copy from the folder of that inputs.json,
// hook-notes/<session>-<index>.md.
type hookNote struct {
	Point string `json:"point"`
	Hook  string `json:"hook"`
	File  string `json:"file"`
	// text is the notes as qory copies them, see [runNotes.take].
	text string
}

// runNotes is the notes that the run's enrich hooks wrote, in their order. qory copies the
// notes so far beside each inputs.json that it writes, see [writeBeside]. under is the
// folder of the run's inputs folder, where qory makes the folder of each program hook's
// notes.
type runNotes struct {
	under string
	list  []hookNote
}

// programDir is the folder of the notes of the program hook with the index index at session
// number: <under>/hook-notes-<number>-<index>, outside the checkout and the run's folder,
// since Forager refuses a mount of a folder in the run's folder.
func (n *runNotes) programDir(number, index int) string {
	return filepath.Join(n.under, fmt.Sprintf("hook-notes-%d-%d", number, index))
}

// makeProgramDir makes the folder of the notes of the program hook with the index index at
// session number, mode 0700, and returns it.
func (n *runNotes) makeProgramDir(number, index int) (string, error) {
	dir := n.programDir(number, index)
	return dir, os.Mkdir(dir, 0o700)
}

// take reads [hookNotesFile] in dir, the folder that qory made for the notes of hook at session
// number, as [reportfile.Read] reads a report, and adds the notes to the list, each hidden
// character written as `<U+XXXX>` ([sourcetext.Escape]), since agents read them. A missing or
// empty file adds nothing. It returns the line of the hook's record for a file that it did not
// copy, such as a link or a file over [reportfile.MaxBytes], and "" otherwise.
func (n *runNotes) take(hook compose.Hook, number int, dir string) string {
	data, err := reportfile.Read(dir, hookNotesFile, reportfile.MaxBytes)
	if err != nil {
		var bad *reportfile.Error
		if !errors.As(err, &bad) {
			return fmt.Sprintf(textNotesSkipped, "cannot be read")
		}
		switch bad.Cause {
		case reportfile.Missing:
			return ""
		case reportfile.TooLarge:
			return fmt.Sprintf(textNotesSkipped, textNotesTooLarge)
		}
		return fmt.Sprintf(textNotesSkipped, bad.What())
	}
	if len(data) == 0 {
		return ""
	}
	n.list = append(n.list, hookNote{Point: hook.At, Hook: hook.Name, File: noteFile(number, hook.Index), text: sourcetext.Escape(string(data))})
	return ""
}

// noteFile is [hookNote.File] of the hook with the index index at session number.
func noteFile(number, index int) string {
	return path.Join(hookNotesDir, fmt.Sprintf("%d-%d.md", number, index))
}

// entries is qory.hook_notes: the notes so far, nil for none and for a nil n.
func (n *runNotes) entries() []hookNote {
	if n == nil {
		return nil
	}
	return slices.Clone(n.list)
}
