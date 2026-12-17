package cmd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/qoryai/forager/wall"

	"github.com/qoryai/qory/internal/config"
	"github.com/qoryai/qory/internal/runcopy"
	"github.com/qoryai/qory/internal/sourcetext"
	"github.com/qoryai/qory/internal/stepclone"
)

// The places of the resolve step container: the composed harness home, read-only, and
// the folder that the image resolver writes images.json and skipped.json to, whose path
// QORY_RESOLVE_OUTPUT has.
const (
	resolveHarnessHome = "/opt/qory/harness"
	resolveOutput      = "/run/qory/resolve"
	envResolveOutput   = "QORY_RESOLVE_OUTPUT"
)

// The files of the image resolver in its folder, and the caps that qory reads them with.
const (
	resolveImagesFile  = "images.json"
	resolveSkippedFile = "skipped.json"
	maxResolveImages   = 20
	maxResolveSkipped  = 20
	maxResolveName     = 255
	maxResolveFile     = 64 << 10
)

// The kinds of a name that the image resolver skipped.
var skippedKinds = []string{"variable", "arg", "include"}

// Stop lines of the image resolver; each starts with its fix.
const (
	textResolveImages  = "Fix the image resolver: its image list is not valid."
	textResolveSkipped = "Fix the image resolver: its list of skipped names is not valid."
	textResolveTooMany = "Start the app with at most 20 images: the project names %d."
	textResolveName    = "Fix the image name %s: it is not a valid image name."
	textResolveExit    = "Fix the image resolver: it exited with %d."
)

// Lines of the image resolver's folder that qory could not make or remove.
const (
	textResolveMake   = textStepDisk + "qory could not make the image resolver's folder.\nThe pass is %s.\n%w"
	textResolveRemove = textStepDisk + "qory could not remove the image resolver's folder.\nThe pass is %s.\n%w"
)

// maxResolveCause is the most characters of a cause that the resolver's output gives.
const maxResolveCause = 100

// resolveInFolder is the shell text of the resolve step: it sets HOME to $1 and
// QORY_RESOLVE_OUTPUT to $2, and runs the command $3, at the top of the app copy. As
// [installInFolder] says, Forager's StepSpec takes no variable, so the shell sets them.
const resolveInFolder = `export HOME="$1" ` + envResolveOutput + `="$2" && exec /bin/sh -c "$3"`

// skippedName is one entry of skipped.json: a name that the image resolver could not
// resolve to an image, of a kind of [skippedKinds], in file, a path from the top of the
// app copy, at line, from 1, or null.
type skippedName struct {
	Kind string `json:"kind"`
	Name string `json:"name"`
	File string `json:"file"`
	Line *int   `json:"line"`
}

// appImages is what the resolve step of a pass gives the app's start: the images to pull,
// in the order of images.json, and the names that the resolver skipped, both [] for none.
// cause is "" when the step ended well; otherwise it is the start's stop line, which starts
// with its fix, and pull and skipped are empty. timedOut is true when the step ran past
// start.minutes.
type appImages struct {
	pull     []string
	skipped  []skippedName
	cause    string
	timedOut bool
}

// resolveAppImages runs start.resolve of s.manifest in a step container on the app copy
// of pass at copyDir, for the app's start to call before it starts the app. With no
// start.resolve, it runs nothing and returns no image.
//
// The container runs the run's image with copyDir as its working folder, the composed
// harness home at harnessHome bound read-only at [resolveHarnessHome], a new empty folder
// bound writable at [resolveOutput], and a step home at [stepHome], for at most
// start.minutes. Both folders are made in clonesDir, which no mount reaches, and removed
// before it returns. The step's output goes to resolve.log in out.
//
// A non-zero exit, a timeout, an images.json or skipped.json that is missing or not valid,
// or more images than [maxResolveImages] give a cause. On a non-zero exit, the cause is
// the first line of the output, or [textResolveExit] with no output. A cancel of ctx, or
// any other error of the run, is the error; past ctx's deadline, the time stop is the
// cause.
func (s stepsRun) resolveAppImages(ctx context.Context, pass, copyDir, harnessHome, clonesDir, out string) (got appImages, err error) {
	none := appImages{pull: []string{}, skipped: []skippedName{}}
	start := s.manifest.Start
	if start == nil || start.Resolve == "" {
		return none, nil
	}
	folder := filepath.Join(clonesDir, pass+".resolve")
	home := folder + stepHomeSuffix
	if err := os.Mkdir(folder, 0o700); err != nil {
		return appImages{}, fmt.Errorf(textResolveMake, pass, err)
	}
	defer func() {
		if rmErr := runcopy.RemoveFolder(folder); rmErr != nil && err == nil {
			err = fmt.Errorf(textResolveRemove, pass, rmErr)
		}
	}()
	if err := os.Mkdir(home, 0o700); err != nil {
		return appImages{}, fmt.Errorf(textStepHomeMake, pass, "resolve", err)
	}
	defer func() {
		if rmErr := runcopy.RemoveFolder(home); rmErr != nil && err == nil {
			err = fmt.Errorf(textStepHomeRemove, pass, "resolve", rmErr)
		}
	}()
	spec := s.stepSpec("resolve/"+pass, []string{"/bin/sh", "-c", resolveInFolder, "sh", stepHome, resolveOutput, start.Resolve},
		&stepclone.Clone{Dir: copyDir}, home, start.Minutes)
	spec.Mounts = append(spec.Mounts,
		wall.Mount{Path: harnessHome, Target: resolveHarnessHome, ReadOnly: true},
		wall.Mount{Path: folder, Target: resolveOutput})
	// The bound home, so that Forager masks its text in the step's output when the
	// harness is hidden.
	spec.HarnessHome = harnessHome
	res, runErr := s.run.RunStep(ctx, spec)
	if res != nil {
		if err := writeStepLog(filepath.Join(out, "resolve.log"), res.Output, res.OutputCut, textStepLogCut); err != nil {
			return appImages{}, err
		}
	}
	if runErr != nil {
		line, err := timeStop(ctx, res, runErr, false)
		if err != nil {
			return appImages{}, err
		}
		return appImages{pull: []string{}, skipped: []skippedName{}, cause: line}, nil
	}
	if res == nil {
		return appImages{}, errors.New(textStepBug + "the image resolver ended with no result.")
	}
	if res.TimedOut || res.ExitCode != 0 || res.Signal > 0 {
		none.cause, none.timedOut = resolveCause(res.Output, res.ExitCode), res.TimedOut
		return none, nil
	}
	root, err := os.OpenRoot(folder)
	if err != nil {
		return appImages{}, fmt.Errorf(textStepDisk+"qory could not open the image resolver's folder.\n%w", err)
	}
	defer root.Close()
	pull, cause := readResolveImages(root)
	if cause != "" {
		none.cause = cause
		return none, nil
	}
	skipped, ok := readSkipped(root)
	if !ok {
		none.cause = textResolveSkipped
		return none, nil
	}
	return appImages{pull: pull, skipped: skipped}, nil
}

// resolveCause is the cause of a resolver that ended with exit and wrote output: its first
// line that is not blank, each hidden character written as <U+XXXX> by
// [sourcetext.Escape], or [textResolveExit] with no output. A line longer than
// [maxResolveCause] characters is cut before a character, never inside its <U+XXXX>, and
// ends with … within the bound.
func resolveCause(output []byte, exit int) string {
	first, _, _ := strings.Cut(strings.TrimSpace(string(output)), "\n")
	first = strings.TrimSpace(first)
	if first == "" {
		return fmt.Sprintf(textResolveExit, exit)
	}
	if escaped := sourcetext.Escape(first); utf8.RuneCountInString(escaped) <= maxResolveCause {
		return escaped
	}
	var b strings.Builder
	n := 0
	for _, r := range first {
		e := sourcetext.Escape(string(r))
		if n+utf8.RuneCountInString(e) > maxResolveCause-1 {
			break
		}
		b.WriteString(e)
		n += utf8.RuneCountInString(e)
	}
	return b.String() + "…"
}

// readResolveFile is the file name in root, a regular file with no link of at most
// [maxResolveFile] bytes; ok is false for any other.
func readResolveFile(root *os.Root, name string) (data []byte, ok bool) {
	f, problem := openRegular(root, name)
	if problem != fileFound {
		return nil, false
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxResolveFile+1))
	if err != nil || len(data) > maxResolveFile {
		return nil, false
	}
	return data, true
}

// readResolveImages reads images.json in root: a JSON array of at most [maxResolveImages]
// image names, each of at most [maxResolveName] bytes that [config.IsImageRef] takes. An
// empty or null name makes the list not valid. It returns the names, or the stop line of
// the first rule they break.
func readResolveImages(root *os.Root) (names []string, cause string) {
	data, ok := readResolveFile(root, resolveImagesFile)
	if !ok || json.Unmarshal(data, &names) != nil || names == nil {
		return nil, textResolveImages
	}
	if len(names) > maxResolveImages {
		return nil, fmt.Sprintf(textResolveTooMany, len(names))
	}
	for _, name := range names {
		if name == "" {
			return nil, textResolveImages
		}
		if len(name) > maxResolveName || !config.IsImageRef(name) {
			return nil, fmt.Sprintf(textResolveName, stepText(name))
		}
	}
	return names, ""
}

// readSkipped reads skipped.json in root: a JSON array of at most [maxResolveSkipped]
// objects, each with exactly the members of [skippedName], of which only line may be null.
// kind is one of [skippedKinds]; name and file are not empty and have at most
// [maxResolveName] bytes, one line and no hidden character; file is a path from the top of
// the copy with no .. name; line is null or from 1.
func readSkipped(root *os.Root) ([]skippedName, bool) {
	data, ok := readResolveFile(root, resolveSkippedFile)
	if !ok {
		return nil, false
	}
	var members []map[string]json.RawMessage
	var list []skippedName
	if json.Unmarshal(data, &members) != nil || json.Unmarshal(data, &list) != nil || list == nil ||
		len(list) > maxResolveSkipped {
		return nil, false
	}
	for i, s := range list {
		m := members[i]
		if len(m) != 4 || m["kind"] == nil || m["name"] == nil || m["file"] == nil || m["line"] == nil {
			return nil, false
		}
		if !slices.Contains(skippedKinds, s.Kind) || s.Name == "" || s.File == "" || !skippedText(s.Name) ||
			!skippedText(s.File) || path.IsAbs(s.File) || slices.Contains(strings.Split(s.File, "/"), "..") ||
			s.Line != nil && *s.Line < 1 {
			return nil, false
		}
	}
	return list, true
}

// skippedText reports whether text, a name or a file of skipped.json, has at most
// [maxResolveName] bytes and no control or hidden character.
func skippedText(text string) bool {
	return len(text) <= maxResolveName &&
		!strings.ContainsFunc(text, func(r rune) bool { return unicode.IsControl(r) || sourcetext.Hidden(r) })
}
