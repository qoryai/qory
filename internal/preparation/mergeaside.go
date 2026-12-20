package preparation

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/qoryai/qory/internal/render"
	"github.com/qoryai/qory/internal/runtemp"
)

// aside is a path of the working folder that a commit leaves out, see [leftOut], such as a
// file that the setup changed, and that the merge of [MergeBase] changes too: git merge
// would refuse it, so qory keeps it in memory for the merge and puts it back after.
type aside struct {
	// path is relative to the repository, with forward slashes.
	path string
	// mode is the file's mode: a regular file or a link, 0 for a path with no entry.
	mode fs.FileMode
	// data is the file's content, or the link's target.
	data []byte
}

// setAside takes from the repository at folder each path that [leftOut] keeps out of a commit
// and that the merge of head into merged changes, merged a commit or a tree of the history
// repository h: it keeps the entry in memory and puts in its place what head has, or nothing.
// A path below an entry that is not a folder stays, and git merge then refuses it.
func setAside(ctx context.Context, git gitRunner, h *mergeHistory, folder, head, merged string, setup map[string]string) ([]aside, error) {
	out, err := h.read(ctx, h.dir, "diff-tree", "-r", "-z", "--name-only", "--no-renames", head, merged, "--")
	if err != nil {
		return nil, err
	}
	changes := map[string]bool{}
	for path := range strings.SplitSeq(out, "\x00") {
		if path != "" {
			changes[path] = true
		}
	}
	dirty, err := changedPaths(ctx, git, folder)
	if err != nil {
		return nil, err
	}
	var kept []aside
	var tracked []string
	for _, path := range dirty {
		if !changes[path] {
			continue
		}
		out, err := leftOut(folder, path, setup)
		if err != nil || !out {
			continue
		}
		if above, err := notFolder(folder, path); err != nil || above != "" {
			continue
		}
		entry, err := readEntry(folder, path)
		if err != nil {
			putBack(folder, kept)
			return nil, err
		}
		if entry.mode != 0 {
			if err := os.Remove(filepath.Join(folder, filepath.FromSlash(path))); err != nil {
				putBack(folder, kept)
				return nil, err
			}
		}
		kept = append(kept, entry)
		if _, err := h.read(ctx, h.dir, "cat-file", "-e", head+":"+path); err == nil {
			tracked = append(tracked, path)
		}
	}
	if len(tracked) > 0 {
		if _, err := stepGit(noRemote, pathspecs(tracked))(ctx, folder, "checkout", "--quiet", "--pathspec-from-file=-", "--pathspec-file-nul", "HEAD", "--"); err != nil {
			putBack(folder, kept)
			return nil, err
		}
	}
	return kept, nil
}

// readEntry is the entry at path in the repository at folder, read with no link followed.
func readEntry(folder, path string) (aside, error) {
	full := filepath.Join(folder, filepath.FromSlash(path))
	info, err := os.Lstat(full)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return aside{path: path}, nil
	case err != nil:
		return aside{}, err
	case info.Mode()&fs.ModeSymlink != 0:
		target, err := os.Readlink(full)
		return aside{path, fs.ModeSymlink | 0o777, []byte(target)}, err
	case !info.Mode().IsRegular():
		return aside{}, &fs.PathError{Op: "set aside", Path: path, Err: errors.New("not a file")}
	}
	data, err := readRegular(full)
	return aside{path, info.Mode().Perm(), data}, err
}

// readRegular is the content of the regular file at full, opened with no link followed.
func readRegular(full string) ([]byte, error) {
	f, err := os.OpenFile(full, os.O_RDONLY|render.OpenFlags, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, &fs.PathError{Op: "read", Path: full, Err: errors.New("not a file")}
	}
	return io.ReadAll(f)
}

// putBack writes each entry of kept at its path in the repository at folder, as it was before
// [setAside], in place of what is there: after a merge that did not happen.
func putBack(folder string, kept []aside) error {
	var errs []error
	for _, entry := range kept {
		errs = append(errs, writeEntry(folder, entry))
	}
	return errors.Join(errs...)
}

// writeEntry puts entry at its path in the repository at folder, in place of what is there,
// with the folders above it that folder does not have, such as a folder that a merge removed. A
// test replaces it to see a write that fails.
var writeEntry = func(folder string, entry aside) error {
	full := filepath.Join(folder, filepath.FromSlash(entry.path))
	if above, err := notFolder(folder, entry.path); err != nil || above != "" {
		return errors.Join(err, &fs.PathError{Op: "put back", Path: entry.path, Err: errors.New("a folder above is not one")})
	}
	if err := os.Remove(full); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if entry.mode == 0 {
		return nil
	}
	// notFolder found no link and no file above, so the folders are made in folder.
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		return err
	}
	if entry.mode&fs.ModeSymlink != 0 {
		return os.Symlink(string(entry.data), full)
	}
	f, err := os.OpenFile(full, os.O_WRONLY|os.O_CREATE|os.O_EXCL|render.OpenFlags, entry.mode)
	if err != nil {
		return err
	}
	_, err = f.Write(entry.data)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Chmod(full, entry.mode)
	}
	return err
}

// putBackMerged puts each entry of kept back after a merge of head that git made in the
// repository at folder: a regular file whose changes git merge-file merges with the merge's
// changes, from what head has, with no conflict, gets the merged content. A regular file of
// setup, the paths that the setup changed, that conflicts with the merge's file, or whose path
// the merge removed, goes back as the setup left it, with the folders the merge removed: the
// session runs in what the setup built, and the commit leaves the file out. Any other entry, a
// path that the merge made a link or a folder, a path below a link or a file that the merge
// made, and each path of conflicted keep the merge's; the session resolves a path of
// conflicted. An entry that cannot be written keeps
// the merge's file; an error is a path that has neither, and each file that went back has the
// merge's again. It returns the paths whose file it changed.
func putBackMerged(ctx context.Context, h *mergeHistory, folder, head string, kept []aside, conflicted []string, setup map[string]string) ([]string, error) {
	var changed []string
	var errs []error
	// before is the merge's entry of each path in changed.
	var before []aside
	for _, entry := range kept {
		if entry.mode == 0 || entry.mode&fs.ModeSymlink != 0 || slices.Contains(conflicted, entry.path) {
			continue
		}
		// A folder above that the merge made a link or a file keeps it.
		if above, err := notFolder(folder, entry.path); err != nil || above != "" {
			if err != nil {
				errs = append(errs, err)
			}
			continue
		}
		_, isSetup := setup[entry.path]
		full := filepath.Join(folder, filepath.FromSlash(entry.path))
		info, err := os.Lstat(full)
		// mergedEntry is what the merge left at the path, which goes back when the put-back fails.
		var mergedEntry aside
		switch {
		case errors.Is(err, fs.ErrNotExist) && isSetup:
			mergedEntry = aside{path: entry.path}
		case err != nil || !info.Mode().IsRegular():
			continue
		default:
			merged, err := readRegular(full)
			if err != nil {
				errs = append(errs, err)
				continue
			}
			mergedEntry = aside{entry.path, info.Mode().Perm(), merged}
		}
		result := entry
		if mergedEntry.mode != 0 {
			var common []byte
			if out, err := h.read(ctx, h.dir, "cat-file", "blob", head+":"+entry.path); err == nil {
				common = []byte(out)
			}
			data, clean, err := mergeFile(ctx, h, entry.data, common, mergedEntry.data)
			switch {
			case err != nil:
				errs = append(errs, err)
				continue
			case clean:
				result.data = data
			case !isSetup:
				continue
			}
			if string(result.data) == string(mergedEntry.data) {
				continue
			}
		}
		if err := writeEntry(folder, result); err != nil {
			// The file of the merge goes back, so no setup file goes missing.
			if rerr := writeEntry(folder, mergedEntry); rerr != nil {
				errs = append(errs, err, rerr)
			}
			continue
		}
		changed, before = append(changed, entry.path), append(before, mergedEntry)
	}
	if len(errs) > 0 {
		// The merge is undone after an error, which git refuses over a file that differs from
		// the merge's: each file put back goes back to the merge's.
		for _, entry := range before {
			errs = append(errs, writeEntry(folder, entry))
		}
	}
	return changed, errors.Join(errs...)
}

// startFiles writes the merge-start commit start's entry at each path of conflicted in the
// repository at folder, read from the history repository h, in place of the file that git merge
// wrote there with its own labels: a file, with its content and whether it may be run, or a
// link. The index keeps git's conflict. A path that start has as no file or link, such as one
// that a conflict of a file and a folder moved aside, keeps what git merge wrote, and so does a
// path below a link or a file.
func startFiles(ctx context.Context, h *mergeHistory, folder, start string, conflicted []string) error {
	for _, path := range conflicted {
		// A path that starts with a colon is no pathspec magic here.
		out, err := h.read(ctx, h.dir, "--literal-pathspecs", "ls-tree", "-z", start, "--", path)
		if err != nil {
			return err
		}
		mode, _, _ := strings.Cut(out, " ")
		entry := aside{path: path}
		switch mode {
		case "100644":
			entry.mode = 0o644
		case "100755":
			entry.mode = 0o755
		case "120000":
			entry.mode = fs.ModeSymlink | 0o777
		default:
			continue
		}
		if above, err := notFolder(folder, path); err != nil || above != "" {
			if err != nil {
				return err
			}
			continue
		}
		data, err := h.read(ctx, h.dir, "cat-file", "blob", start+":"+path)
		if err != nil {
			return err
		}
		entry.data = []byte(data)
		if now, err := readEntry(folder, path); err == nil && string(now.data) == string(entry.data) &&
			now.mode&fs.ModeSymlink == entry.mode&fs.ModeSymlink && now.mode&0o100 == entry.mode&0o100 {
			continue
		}
		if err := writeEntry(folder, entry); err != nil {
			return err
		}
	}
	return nil
}

// mergeFile is git merge-file of ours and theirs from base, run in the history repository h on
// copies in a folder of its own: the result, and whether it has no conflict.
func mergeFile(ctx context.Context, h *mergeHistory, ours, base, theirs []byte) ([]byte, bool, error) {
	folder, err := runtemp.MkdirTemp("qory-merge-file-")
	if err != nil {
		return nil, false, err
	}
	defer os.RemoveAll(folder)
	names := []string{"ours", "base", "theirs"}
	for i, data := range [][]byte{ours, base, theirs} {
		if err := os.WriteFile(filepath.Join(folder, names[i]), data, 0o600); err != nil {
			return nil, false, err
		}
	}
	_, err = h.read(ctx, h.dir, "merge-file", "--quiet", filepath.Join(folder, "ours"), filepath.Join(folder, "base"), filepath.Join(folder, "theirs"))
	if ge := (*gitError)(nil); errors.As(err, &ge) && ge.exit > 0 && ge.exit < 128 {
		return nil, false, nil
	} else if err != nil {
		return nil, false, err
	}
	result, err := os.ReadFile(filepath.Join(folder, "ours"))
	return result, err == nil, err
}
