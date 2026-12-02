package stepclone

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"path"
	"slices"
	"strings"

	"github.com/qoryai/qory/internal/hostgit"
	"github.com/qoryai/qory/internal/stepmanifest"
)

// ListedFile is a file of a repository that differs between its put_back.base commit and
// its commit under review, in a check folder or directly in a folder above one.
type ListedFile struct {
	// Path is the file's path from the repository's top folder, with / between names.
	Path string
	// Status is A for a file that the change adds, M for one whose content or mode it
	// changes, D for one that it removes and T for one whose type it changes, as git diff
	// lists them with no rename detection.
	Status string
	// Check is true for a file in a check folder, and false for one directly in a folder
	// above.
	Check bool
	// Binary is whether the file's blob at the commit under review has a NUL byte in its
	// first [binaryStart] bytes. It is false for a removed file and true for a
	// submodule, which has no blob.
	Binary bool
	// PutBack is whether the put-back copy sets the file back: it is in a check folder and
	// outside every put_back.keep place.
	PutBack bool
	// TreeConfig is true for a .gitattributes of any folder and for .gitmodules of the top
	// folder, in any case of letters: git reads both when it writes a file.
	TreeConfig bool
	// Unread is true for a link and for a submodule at the commit under review: a
	// [reviewcopy] copy leaves both out.
	Unread bool
}

// ListedRepository is a repository of put_back.base with what the change does to its
// check folders.
type ListedRepository struct {
	// Index is the repository's index in the list that [PutBackList] got.
	Index int
	// Base is the repository's put_back.base commit and Commit its commit under review.
	Base, Commit string
	// CheckFolders are the repository's put_back.folders, sorted, "." for the top folder.
	// FoldersAbove are the top folder and each folder between it and a check folder, apart
	// from the check folders, sorted.
	CheckFolders, FoldersAbove []string
	// Files are the listed files, in the order of their paths. A file in a read_only place
	// of a step is left out.
	Files []ListedFile
}

// binaryStart is the number of bytes at the start of a blob in which a NUL byte makes the
// file binary, as git tests a file for a diff.
const binaryStart = 8000

// PutBackList is, for each entry of put_back.base of m in its order, the repository of
// repos with the files that differ between that base and the commit under review. It
// reads the private git source of each repository alone, and nothing of a checkout. A
// manifest with no put_back has an empty list. The error's first line starts with its
// fix.
func PutBackList(ctx context.Context, m *stepmanifest.Manifest, repos []Repository) ([]ListedRepository, error) {
	if m.PutBack == nil {
		return []ListedRepository{}, nil
	}
	c, err := New(m, repos)
	if err != nil {
		return nil, err
	}
	folders := c.folders()
	out := []ListedRepository{}
	for _, b := range m.PutBack.Base {
		i := c.index[b.Repository]
		r := c.repos[i]
		listed := ListedRepository{Index: i, Base: c.base[i], Commit: r.Commit}
		listed.CheckFolders, listed.FoldersAbove = checkFolders(folders[i])
		var locked, kept []string
		for _, s := range m.Steps {
			for _, p := range s.ReadOnly {
				if c.index[p.Repository] == i {
					locked = append(locked, p.Path)
				}
			}
		}
		for _, p := range m.PutBack.Keep {
			if c.index[p.Repository] == i {
				kept = append(kept, p.Path)
			}
		}
		raw, err := diff(ctx, r, "--raw", "--no-abbrev", listed.Base, r.Commit)
		if err != nil {
			return nil, err
		}
		changed, err := rawChanges(raw)
		if err != nil {
			return nil, err
		}
		listed.Files = []ListedFile{}
		for _, ch := range changed {
			if inPlace(ch.path, locked) {
				continue
			}
			f := ListedFile{Path: ch.path, Status: ch.status, Check: inPlace(ch.path, listed.CheckFolders)}
			if !f.Check && !slices.Contains(listed.FoldersAbove, path.Dir(ch.path)) {
				continue
			}
			f.PutBack = f.Check && !inPlace(ch.path, kept)
			lower := strings.ToLower(ch.path)
			f.TreeConfig = path.Base(lower) == ".gitattributes" || lower == ".gitmodules"
			if ch.status != "D" {
				f.Unread = ch.mode == "120000" || ch.mode == "160000"
				if f.Binary = ch.mode == "160000"; !f.Binary {
					if f.Binary, err = binaryBlob(ctx, r, ch.id); err != nil {
						return nil, err
					}
				}
			}
			listed.Files = append(listed.Files, f)
		}
		out = append(out, listed)
	}
	return out, nil
}

// checkFolders are folders, the put_back folders of one repository, each once and sorted,
// and the folders above them: the top folder, ".", and each folder between it and a
// folder of folders, without the folders of folders themselves.
func checkFolders(folders []string) (checks, above []string) {
	checks, above = []string{}, []string{}
	for _, f := range folders {
		if f = path.Clean(f); !slices.Contains(checks, f) {
			checks = append(checks, f)
		}
	}
	slices.Sort(checks)
	on := []string{"."}
	for _, f := range checks {
		for d := path.Dir(f); d != "."; d = path.Dir(d) {
			on = append(on, d)
		}
	}
	slices.Sort(on)
	for _, d := range slices.Compact(on) {
		if !slices.Contains(checks, d) {
			above = append(above, d)
		}
	}
	return checks, above
}

// inPlace reports whether p is one of places or lies under one, as written: "." is the
// whole repository.
func inPlace(p string, places []string) bool {
	return slices.ContainsFunc(places, func(place string) bool { return place == "." || within(p, place) })
}

// rawChange is one path of git diff --raw: its status, and its mode and object id at the
// commit under review.
type rawChange struct {
	status, mode, id, path string
}

// rawChanges reads the output of git diff -z --raw --no-abbrev --no-renames: for each
// path, ":<mode> <mode> <id> <id> <status>", a NUL, the path and a NUL.
func rawChanges(out []byte) ([]rawChange, error) {
	fields := strings.Split(strings.TrimSuffix(string(out), "\x00"), "\x00")
	if len(fields) == 1 && fields[0] == "" {
		return nil, nil
	}
	unknown := func(what string) error {
		return fmt.Errorf("Report a qory bug at github.com/qoryai/qory/issues: git diff gave an unknown list.\n%s", what)
	}
	if len(fields)%2 != 0 {
		return nil, unknown("The list has an odd number of fields.")
	}
	var changes []rawChange
	for i := 0; i < len(fields); i += 2 {
		meta := strings.Fields(strings.TrimPrefix(fields[i], ":"))
		if !strings.HasPrefix(fields[i], ":") || len(meta) != 5 {
			return nil, unknown(fmt.Sprintf("The list has the line %s.", cut(fields[i])))
		}
		switch meta[4] {
		case "A", "D", "M", "T":
		default:
			return nil, unknown(fmt.Sprintf("The list has the status %s.", cut(meta[4])))
		}
		changes = append(changes, rawChange{status: meta[4], mode: meta[1], id: meta[3], path: fields[i+1]})
	}
	return changes, nil
}

// binaryBlob reports whether the blob id of the private source of r has a NUL byte in its
// first [binaryStart] bytes. It reads no more of the blob than that.
func binaryBlob(ctx context.Context, r Repository, id string) (bool, error) {
	failed := func(err error) (bool, error) {
		return false, fmt.Errorf("Make the private git source of the repository again: a file of the commit could not be read.\n"+
			"Repository %s: %w", cut(r.Name), endedBy(ctx, err))
	}
	cmd, err := hostgit.Isolated(ctx, r.Source, "--git-dir="+r.Source, "cat-file", "blob", id)
	if err != nil {
		return false, fmt.Errorf("Install git 2.36 or later on this machine.\n%w", err)
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return failed(err)
	}
	if err := cmd.Start(); err != nil {
		return failed(err)
	}
	start := make([]byte, binaryStart)
	n, readErr := io.ReadFull(stdout, start)
	// A blob longer than the start is not read to its end: git then ends on the closed
	// pipe, which is no failure of the read.
	whole := errors.Is(readErr, io.EOF) || errors.Is(readErr, io.ErrUnexpectedEOF)
	_ = stdout.Close()
	waitErr := cmd.Wait()
	switch {
	case readErr != nil && !whole:
		return failed(readErr)
	case whole && waitErr != nil:
		return failed(fmt.Errorf("git cat-file failed: %w: %q", waitErr, cut(strings.TrimSpace(stderr.String()))))
	}
	return bytes.IndexByte(start[:n], 0) >= 0, nil
}
