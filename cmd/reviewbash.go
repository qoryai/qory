package cmd

import (
	"errors"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/qoryai/qory/internal/render"
	"github.com/qoryai/qory/internal/sessionguard"
)

// reviewFolders are the folders of a review join that the session reads or writes beside
// the copy: inputs, the review-session folder of the inputs folder, and reports, the
// session's reports folder; and guard, the review guard of the session's runtime, see
// [render.ReviewGuard].
type reviewFolders struct {
	inputs, reports string
	// read are further folders that the session reads and never edits: the step results
	// and the copy of each further repository of a review after Verify, and the folders of
	// [reviewInputs]. files are the files that it reads alone, those of [reviewInputs].
	read, files []string
	guard       render.Guard
	// writer is the settings of the session that writes the locked checks, whose settings
	// get [checkWriterRules], see [checkWriterFoldersOf]; nil for any other session.
	writer *checkWriter
}

// reviewInputs is what a review session reads of in, the run's inputs folder, beside its
// [reviewInputsDir]: files are inputs.json, whose path the session's prompt has, and
// outputs.json, and folders have the files that inputs.json lists: the start artifacts, the
// notes of the enrich hooks and the records of the start hooks. Codex refuses every other file
// of in, such as [openFindingsFile], which has the findings of every source for a session that
// writes. Claude Code has all of in as its --add-dir. A folder that the session does not have
// is one with no file.
func reviewInputs(in string) (files, folders []string) {
	return []string{filepath.Join(in, inputsFile), filepath.Join(in, outputsFile)},
		[]string{filepath.Join(in, startArtifactsDir), filepath.Join(in, hookNotesDir), filepath.Join(in, startHooksDir)}
}

// places are the places of a review session that reads root, the copy's commit folder, with
// the harness's home at home, see [reviewRules].
func (f reviewFolders) places(root, home string) render.ReviewPlaces {
	return render.ReviewPlaces{
		Home:      home,
		Read:      append([]string{tempStoreDir, root, f.inputs, f.reports}, f.read...),
		ReadFiles: f.files,
		Write:     f.reports,
		NoEdit:    append([]string{root, workspaceInWall}, f.read...),
	}
}

// reviewRules is the settings of a review join, the JSON that the guard f.guard makes of
// object, the runtime's settings, see [render.CommandGuard]: the session reads
// [tempStoreDir], where artifact pull writes, the copy's commit folder root, f.inputs,
// f.reports, f.read and f.files, in that order, writes f.reports alone, and edits neither
// root nor [workspaceInWall] nor a folder of f.read. The error of the guard stops the run.
func reviewRules(object map[string]any, shown, root, home string, f reviewFolders) ([]byte, error) {
	data, err := f.guard.Review.ReviewSettings(object, shown, f.places(root, home))
	if err != nil {
		return nil, input(err)
	}
	return data, nil
}

// limits is the guard of the session of f, that of a review or of the session that writes
// the locked checks.
func (f reviewFolders) limits() render.Guard {
	if f.writer != nil {
		return f.writer.guard
	}
	return f.guard
}

// guardRules are the limits of the session of f for its [render.HomeGuard]: the commands and
// the folders that [reviewRules] or [checkWriterRules] state as settings on another runtime,
// with the runtime's skills readable, without the files of [secretNames] of home, the
// harness's home. root is the copy's commit folder in a review, and reviewers are the names
// of its agents, see [walledParts].
func guardRules(root, home string, f reviewFolders, reviewers []string) (*sessionguard.Rules, error) {
	folder := f.limits().Home.SkillsInWall()
	skills := path.Join(folder, "running-a-workflow")
	rules := sessionguard.Rules{}
	var err error
	if f.writer != nil {
		if rules, err = render.CheckWriterRules(f.writer.places(home), skills); err != nil {
			return nil, input(err)
		}
	} else {
		rules = render.ReviewRules(f.places(root, home), skills, reviewers)
	}
	rules.Read = append(rules.Read, folder)
	if rules.Excluded, err = secretNames(home); err != nil {
		return nil, input(err)
	}
	return &rules, nil
}

// secretNames are the names of the files that can hold secrets, one pattern a line of the
// list of [render.SecretFilesFolder] in home; none for a harness with no such list.
func secretNames(home string) ([]string, error) {
	data, err := os.ReadFile(filepath.Join(home, filepath.FromSlash(render.SecretFilesFolder), "secret-files.txt"))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	return strings.Fields(string(data)), err
}
