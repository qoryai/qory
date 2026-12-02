package cmd

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"syscall"

	"github.com/qoryai/forager/session"
	"github.com/qoryai/forager/wall"

	"github.com/qoryai/qory/internal/runcopy"
)

// stepResultsDir is the path of the step results of session number, in under: the folder
// above the run's in/, which no mount reaches.
func stepResultsDir(under string, number int) string {
	return filepath.Join(under, "step-results-"+strconv.Itoa(number))
}

// stepSource is the lock version whose step manifest qory runs: the artifact, the version's
// number, and the name and bytes of the version's file that has the manifest.
type stepSource struct {
	Artifact string
	Version  int
	File     string
	Data     []byte
}

// stepSourceFile is source.json of the step results.
type stepSourceFile struct {
	Artifact string `json:"artifact"`
	Version  int    `json:"version"`
	File     string `json:"file"`
	SHA256   string `json:"sha256"`
}

// writeStepSource writes source.json to dir, from src, with the SHA-256 of src.Data, the
// bytes that the manifest was read from.
func writeStepSource(dir string, src stepSource) error {
	if src.Artifact == "" || src.Version < 1 || src.File == "" {
		return fmt.Errorf(textStepBug+"the steps have no lock version.\n"+
			"The artifact is %s, the version %d and the file %s.", strconv.Quote(src.Artifact), src.Version, strconv.Quote(src.File))
	}
	sum := sha256.Sum256(src.Data)
	return writeJSONFile(filepath.Join(dir, "source.json"), stepSourceFile{
		Artifact: src.Artifact, Version: src.Version, File: src.File, SHA256: hex.EncodeToString(sum[:])})
}

// writeJSONFile writes v as JSON to file, a new file of mode 0600, with <, > and & as they
// are: each string has the bytes that qory read.
func writeJSONFile(file string, v any) error {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return fmt.Errorf(textStepBug+"qory could not encode a step result.\n%w", err)
	}
	f, err := os.OpenFile(file, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return fmt.Errorf(textStepDisk+"qory could not write the step results.\n%w", err)
	}
	_, err = f.Write(buf.Bytes())
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return fmt.Errorf(textStepDisk+"qory could not write the step results.\n%w", err)
	}
	return nil
}

// sealStepResults sets each file below staging to mode 0444 and each folder to 0555, then
// renames staging to final, a path in the same folder that does not exist, and sets final
// to 0555 last. On an error it removes what it made.
func sealStepResults(staging, final string) error {
	err := filepath.WalkDir(staging, func(p string, d fs.DirEntry, err error) error {
		switch {
		case err != nil:
			return err
		case p == staging:
			return nil
		case d.IsDir():
			return os.Chmod(p, 0o555)
		case d.Type().IsRegular():
			return os.Chmod(p, 0o444)
		}
		return fmt.Errorf("%s is no file or folder", p)
	})
	if err != nil {
		return fmt.Errorf(textStepDisk+"qory could not make the step results read-only.\n%w", err)
	}
	if err := os.Rename(staging, final); err != nil {
		return fmt.Errorf(textStepDisk+"qory could not put the step results in place.\n%w", err)
	}
	if err := os.Chmod(final, 0o555); err != nil {
		_ = runcopy.RemoveFolder(final)
		return fmt.Errorf(textStepDisk+"qory could not make the step results read-only.\n%w", err)
	}
	return nil
}

// checkStepResults checks results, the step results of a session, before the session
// starts, against what the harness relies on: the folder has every result already, and
// the session cannot change it.
//  1. It is an absolute, clean path of a folder, not a link, that belongs to owner, the
//     uid of qory's user, which is the wall's user, and has no write bit.
//  2. It lies outside checkout, artifacts, the session's artifact folder, and home, the
//     session's $QORY_HARNESS_HOME, as [session.Overlap] resolves them.
//  3. No folder above it is a place the session can write: checkout, a read-write mount of
//     mounts, or the folder of run copies, see [writtenPlaces].
//  4. mounts reach it only through one read-only mount at its path.
//
// A path that Overlap cannot resolve is an error. Each error's first line starts with its
// fix.
func checkStepResults(results, checkout, artifacts, home string, mounts []wall.Mount, owner int) error {
	if !cleanAbs(results) {
		return fmt.Errorf(textStepBug+"the step results path is not clean.\n"+
			"The folder is %s.", strconv.Quote(results))
	}
	info, err := os.Lstat(results)
	if err != nil {
		return fmt.Errorf(textStepDisk+"qory could not read the step results.\n%s", shownError(err))
	}
	if !info.IsDir() {
		return fmt.Errorf(textStepBug+"the step results are not a folder.\n"+
			"The folder is %s.", strconv.Quote(results))
	}
	places := []struct{ what, path string }{
		{"the step results", results}, {"the checkout", checkout},
		{"the artifact folder", artifacts}, {"the harness home", home},
	}
	for _, p := range places {
		if !cleanAbs(p.path) || session.Overlap(p.path, p.path) != "is" {
			return fmt.Errorf(textStepBug+"a folder of the session is unknown.\n"+
				"The path of %s is %s.", p.what, strconv.Quote(p.path))
		}
	}
	for _, p := range places[1:] {
		if session.Overlap(p.path, results) != "" {
			return fmt.Errorf("Put the run folder outside the checkout, the artifact folder and the harness home.\n"+
				"The step results %s overlap %s, %s.", strconv.Quote(results), p.what, strconv.Quote(p.path))
		}
	}
	for _, p := range writtenPlaces(checkout, mounts) {
		if session.Overlap(p, results) == "contains" {
			return fmt.Errorf("Put the run folder outside every folder that the session can write.\n"+
				"The session can write %s, which contains the step results %s.", strconv.Quote(p), strconv.Quote(results))
		}
	}
	uid := -1
	if st, ok := info.Sys().(*syscall.Stat_t); ok {
		uid = int(st.Uid)
	}
	if uid != owner || info.Mode().Perm()&0o222 != 0 {
		return fmt.Errorf(textStepBug+"the step results are writable.\n"+
			"%s has the owner %d and mode %04o, and the run's user is %d.", strconv.Quote(results), uid, info.Mode().Perm(), owner)
	}
	readOnly := 0
	for _, m := range mounts {
		how := session.Overlap(m.Path, results)
		if how == "is" && m.ReadOnly && m.Target == "" {
			readOnly++
			continue
		}
		if how == "is" || how == "lies inside" || (m.Target != "" && within(results, m.Target)) {
			return fmt.Errorf(textStepBug+"the session could write the results.\n"+
				"The session gets %s at %s, which reaches %s.", strconv.Quote(m.Path), strconv.Quote(m.Target), strconv.Quote(results))
		}
	}
	if readOnly != 1 {
		return fmt.Errorf(textStepBug+"the session lacks the step results.\n"+
			"The session gets %s read-only %d times.", strconv.Quote(results), readOnly)
	}
	return nil
}
