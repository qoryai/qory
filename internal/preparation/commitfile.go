package preparation

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/qoryai/qory/internal/exports"
	"github.com/qoryai/qory/internal/hostgit"
	"github.com/qoryai/qory/internal/proxygit"
)

// CommitFileError is the file Name of [CommitFiles] that qory does not read, with the reason
// in Cause.
type CommitFileError struct{ Name, Cause string }

func (e *CommitFileError) Error() string { return e.Cause }

// CommitFiles is the content of each file of names at the top of commit, a commit of the
// repository in folder, which is root, the working folder, or a folder under it. A name that
// the commit does not have is left out. The checks of [StartClone] come first: [NoLinkTo] for a
// folder under root, then the check of folder's .git that [Push] runs. Every git then runs as
// the push step's, with no hook and no remote, and reads the commit, never the files of the
// folder. An entry that is a link or no regular file, and a file of more than max bytes, is a
// [*CommitFileError]. base is the environment git starts from. Any other error is the cause
// alone.
func CommitFiles(ctx context.Context, base []string, root, folder, commit string, names []string, max int64) (map[string][]byte, error) {
	ctx = hostgit.WithBase(ctx, proxygit.Env(base, nil))
	if folder != root {
		if err := NoLinkTo(root, folder); err != nil {
			return nil, err
		}
	}
	if err := safeAfterRun(ctx, folder); err != nil {
		return nil, errors.New(unsafeCause(err))
	}
	return commitFiles(ctx, folder, commit, names, max)
}

// MemberCommitFiles is [CommitFiles] without the check of folder's .git, as [MemberClone] is
// [SessionClone] without it.
func MemberCommitFiles(ctx context.Context, base []string, root, folder, commit string, names []string, max int64) (map[string][]byte, error) {
	if err := NoLinkTo(root, folder); err != nil {
		return nil, err
	}
	return commitFiles(hostgit.WithBase(ctx, proxygit.Env(base, nil)), folder, commit, names, max)
}

// commitFiles is [CommitFiles] after its checks.
func commitFiles(ctx context.Context, folder, commit string, names []string, max int64) (map[string][]byte, error) {
	git := stepGit(noRemote, "")
	out, err := git(ctx, folder, slices.Concat([]string{"--literal-pathspecs", "ls-tree", "-z", "--full-tree", commit, "--"}, names)...)
	if err != nil {
		return nil, cloneFailed("the list of the files of commit "+shortCommit(commit), err)
	}
	files := map[string][]byte{}
	for _, entry := range strings.Split(out, "\x00") {
		info, name, ok := strings.Cut(entry, "\t")
		fields := strings.Fields(info)
		if !ok || len(fields) != 3 || !slices.Contains(names, name) {
			continue
		}
		mode, kind, oid := fields[0], fields[1], fields[2]
		if kind != "blob" || mode != "100644" && mode != "100755" {
			return nil, &CommitFileError{name, fmt.Sprintf("commit %s has %s as a link or as no regular file", shortCommit(commit), exports.Value(name, false))}
		}
		size, err := git(ctx, folder, "cat-file", "-s", oid)
		if err != nil {
			return nil, cloneFailed("the read of the size of "+name, err)
		}
		if n, err := strconv.ParseInt(strings.TrimSpace(size), 10, 64); err != nil || n > max {
			return nil, &CommitFileError{name, fmt.Sprintf("%s at commit %s is more than %s", exports.Value(name, false), shortCommit(commit), sizeText(max))}
		}
		data, err := git(ctx, folder, "cat-file", "blob", oid)
		if err != nil {
			return nil, cloneFailed("the read of "+name, err)
		}
		files[name] = []byte(data)
	}
	return files, nil
}

// sizeText is n bytes as a line shows a limit: in MiB when n is a whole number of them.
func sizeText(n int64) string {
	if n > 0 && n%(1<<20) == 0 {
		return fmt.Sprintf("%d MiB", n>>20)
	}
	return fmt.Sprintf("%d bytes", n)
}
