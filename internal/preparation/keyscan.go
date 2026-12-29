package preparation

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/qoryai/qory/internal/exports"
	"github.com/qoryai/qory/internal/hostgit"
	"github.com/qoryai/qory/internal/proxygit"
)

// The limits of [FindKey], the same as the harness's scan of a freeze: past them the
// commits are not checked, and the push stops.
const (
	// KeyScanCommits is how many commits FindKey checks at most.
	KeyScanCommits = 500
	// KeyScanFile is the largest file, in bytes, that FindKey checks.
	KeyScanFile = 16 << 20
)

// KeyFind is a key that [FindKey] found in the commits of a repository, or a limit that the
// commits pass.
type KeyFind struct {
	// Kind is the kind of the key, as the kind function of FindKey returns it; "" for a limit.
	Kind string
	// Commit is the full id of the commit, "" when the commits pass [KeyScanCommits].
	Commit string
	// Path is the file that has the key, and Line its line in the commit, from 1. Name is
	// set, and Line is 0, when the key is in the name of Path. For a key in the commit's
	// message, Part is "message", and for one in a header of the commit, such as author, Part
	// is the header's name; Path is then "".
	Path string
	Line int
	Name bool
	Part string
	// TooMany is set when the commits pass [KeyScanCommits], and TooLarge when the file Path
	// of Commit is over [KeyScanFile] bytes.
	TooMany, TooLarge bool
}

// FindKey checks the commits from r's [WorkRepository.Commit], not included, to head, in the
// repository at dir, for keys, oldest commit first, and returns the first find, nil for none.
// It checks the path of each file that a commit adds or changes and each line that it adds,
// against its first parent, or against nothing for a commit with no parent, and each line of
// the commit's headers and message: kind returns the kind of the key that a text has, "" for
// none. A commit that brings the base in counts from the commits that [bringsBaseIn] names
// for it, as in [ChangedPath], so a line that the base added is not the session's. A commit
// of the history of a base version that [MergeBase] merged or tried to merge is not checked:
// the forge has it already. More than [KeyScanCommits] commits, or a file over [KeyScanFile]
// bytes that a commit adds or changes, is a find too. base is the environment git starts
// from, as [Push] takes it. An error is the cause alone.
//
// For a member's push, each commit that it brings to the server is checked too, whatever r has as
// the start. A merge among those has a find only when it has one against each parent: what it
// takes from a parent is at the server, or is checked there.
func FindKey(ctx context.Context, base []string, dir string, r WorkRepository, head string, kind func(line string) string) (*KeyFind, error) {
	ctx = hostgit.WithBase(ctx, proxygit.Env(base, nil))
	git := stepGit(noRemote, "")
	list := func(not []string) ([]string, error) {
		out, err := git(ctx, dir, slices.Concat([]string{"rev-list", "--parents", "--max-count=" + strconv.Itoa(KeyScanCommits+1), head}, not, []string{"--"})...)
		if err != nil {
			return nil, cloneFailed("the list of the commits", err)
		}
		return strings.FieldsFunc(out, func(c rune) bool { return c == '\n' }), nil
	}
	commits, err := list(append(excluded(presentCommits(ctx, git, dir, r.baseVersions())), "^"+r.Commit))
	if err != nil {
		return nil, err
	}
	since := len(commits)
	if r.atServer != "" {
		brought, err := list(excluded(strings.Fields(r.atServer)))
		if err != nil {
			return nil, err
		}
		for _, line := range brought {
			if !slices.Contains(commits[:since], line) {
				commits = append(commits, line)
			}
		}
	}
	if len(commits) > KeyScanCommits {
		return &KeyFind{TooMany: true}, nil
	}
	bringsIn, err := bringsBaseIn(ctx, git, dir, r.conflict)
	if err != nil {
		return nil, err
	}
	for i, line := range slices.Backward(commits) {
		ids := strings.Fields(line)
		if find, err := keyInCommit(ctx, git, dir, ids[0], kind); find != nil || err != nil {
			return find, err
		}
		froms := [][]string{ids[1:min(2, len(ids))]}
		from, each := bringsIn(ids[0], ids[1:]), i >= since && len(ids) > 2
		if each {
			from = ids[1:]
		}
		if from != nil {
			froms = nil
			for _, f := range from {
				froms = append(froms, []string{f})
			}
		}
		var find *KeyFind
		for _, from := range froms {
			if find, err = keyInChanges(ctx, git, dir, ids[0], from, kind); err != nil {
				return nil, err
			}
			if (find == nil) == each {
				break
			}
		}
		if find != nil {
			return find, nil
		}
	}
	return nil, nil
}

// keyInCommit is the first key in the headers or the message of commit, as [FindKey] has it.
func keyInCommit(ctx context.Context, git gitRunner, dir, commit string, kind func(string) string) (*KeyFind, error) {
	text, err := git(ctx, dir, "cat-file", "commit", commit)
	if err != nil {
		return nil, cloneFailed("the read of commit "+shortCommit(commit), err)
	}
	headers, message, _ := strings.Cut(text, "\n\n")
	name := ""
	for _, line := range strings.Split(headers, "\n") {
		// A line that starts with a space goes on with the header before it, such as gpgsig.
		if !strings.HasPrefix(line, " ") {
			name, _, _ = strings.Cut(line, " ")
		}
		if k := kind(line); k != "" {
			return &KeyFind{Kind: k, Commit: commit, Part: name}, nil
		}
	}
	for _, line := range strings.Split(message, "\n") {
		if k := kind(line); k != "" {
			return &KeyFind{Kind: k, Commit: commit, Part: "message"}, nil
		}
	}
	return nil, nil
}

// keyInChanges is the first key in the paths that commit adds or changes against parent, a
// list of one commit or none, and in the lines that it adds, as [FindKey] has it, or the first
// file it adds or changes that is over [KeyScanFile] bytes.
func keyInChanges(ctx context.Context, git gitRunner, dir, commit string, parent []string, kind func(string) string) (*KeyFind, error) {
	trees := append(slices.Clone(parent), commit)
	raw, err := git(ctx, dir, slices.Concat([]string{"diff-tree", "-r", "-z", "--root", "--no-renames", "--no-abbrev", "--no-commit-id"}, trees, []string{"--"})...)
	if err != nil {
		return nil, cloneFailed("the list of the files of commit "+shortCommit(commit), err)
	}
	// Each file is :<old mode> <new mode> <old blob> <new blob> <status>, then its path.
	var blobs, paths []string
	fields := strings.Split(strings.TrimSuffix(raw, "\x00"), "\x00")
	for i := 0; i+1 < len(fields); i += 2 {
		meta := strings.Fields(fields[i])
		// A deleted file adds no name and no line.
		if len(meta) < 5 || meta[1] == "000000" {
			continue
		}
		if k := kind(fields[i+1]); k != "" {
			return &KeyFind{Kind: k, Commit: commit, Path: fields[i+1], Name: true}, nil
		}
		// A repository in the repository has no blob.
		if meta[1] == "160000" {
			continue
		}
		blobs, paths = append(blobs, meta[3]), append(paths, fields[i+1])
	}
	if len(blobs) == 0 {
		return nil, nil
	}
	sizes, err := stepGit(noRemote, strings.Join(blobs, "\n")+"\n")(ctx, dir, "cat-file", "--batch-check=%(objectsize)")
	if err != nil {
		return nil, cloneFailed("the read of the sizes of the files of commit "+shortCommit(commit), err)
	}
	for i, size := range strings.Split(strings.TrimSuffix(sizes, "\n"), "\n") {
		n, err := strconv.ParseInt(size, 10, 64)
		if err != nil || i >= len(paths) {
			return nil, fmt.Errorf("the read of the sizes of the files of commit %s returned %s", shortCommit(commit), exports.Value(size, false))
		}
		if n > KeyScanFile {
			return &KeyFind{Commit: commit, Path: paths[i], TooLarge: true}, nil
		}
	}
	patch, err := git(ctx, dir, slices.Concat([]string{"diff-tree", "-r", "-p", "-U0", "--text", "--root", "--no-renames", "--no-commit-id",
		"--src-prefix=a/", "--dst-prefix=b/"}, trees, []string{"--"})...)
	if err != nil {
		return nil, cloneFailed("the list of the lines of commit "+shortCommit(commit), err)
	}
	return keyInPatch(patch, commit, kind), nil
}

// keyInPatch is the first key in the lines that patch, a patch of commit with no line of
// context, adds.
func keyInPatch(patch, commit string, kind func(string) string) *KeyFind {
	path := ""
	// line is the number of the next added line in the file, and removed and added how many
	// lines of each kind the hunk still has: a line that starts with +++ in a hunk is an added
	// line, not the header of the next file.
	line, removed, added := 0, 0, 0
	for _, l := range strings.Split(patch, "\n") {
		if removed > 0 || added > 0 {
			switch {
			case strings.HasPrefix(l, "-"):
				removed--
			case strings.HasPrefix(l, "+"):
				added--
				if k := kind(l[1:]); k != "" {
					return &KeyFind{Kind: k, Commit: commit, Path: path, Line: line}
				}
				line++
			}
			continue
		}
		switch {
		case strings.HasPrefix(l, "+++ "):
			// git ends the line with a tab after a path that has a space.
			path = strings.TrimSuffix(strings.TrimPrefix(l, "+++ "), "\t")
			// git quotes a path that has a control character, " or \, as C does.
			if unquoted, err := strconv.Unquote(path); strings.HasPrefix(path, `"`) && err == nil {
				path = unquoted
			}
			path = strings.TrimPrefix(path, "b/")
		case strings.HasPrefix(l, "@@ "):
			// @@ -<start>[,<count>] +<start>[,<count>] @@
			f := strings.Fields(l)
			if len(f) < 3 {
				continue
			}
			_, removed = hunkRange(strings.TrimPrefix(f[1], "-"))
			line, added = hunkRange(strings.TrimPrefix(f[2], "+"))
		}
	}
	return nil
}

// hunkRange is the start and the count of a range of a hunk's header, <start>[,<count>],
// whose count is 1 when it is left out.
func hunkRange(s string) (start, count int) {
	first, n, ok := strings.Cut(s, ",")
	start, _ = strconv.Atoi(first)
	count = 1
	if ok {
		count, _ = strconv.Atoi(n)
	}
	return start, count
}
