package preparation

import (
	"context"
	"errors"
)

// SafeAfterRun is the check of the push step for a repository that qory fetched and an agent had
// open for writing, [safeAfterRun], for the hook runner: git on this machine reads the checkout's
// objects for a hook's program, and adds its files to an index for a snapshot, after the check.
func SafeAfterRun(ctx context.Context, dir string) error { return safeAfterRun(ctx, dir) }

// NoLinkTo stops on a link anywhere on the way from root, the working folder, to folder, the
// folder of a repository under it, root excluded: git and every read of the folder would go
// through that link to a place outside the working folder. The check of the push step runs
// it for each folder under the working folder, see [Push]; a caller that reads such a folder
// in another step runs it first. An error is the cause alone.
func NoLinkTo(root, folder string) error {
	if err := noLinkTo(root, folder); err != nil {
		return errors.New(unsafeCause(err))
	}
	return nil
}

// PrivateGitDir fills the empty folder private as a git directory of the checkout at dir, with
// HEAD at commit, for the hook runner: [privateGitDir] for a repository that an agent had open
// for writing. A git with GIT_DIR set to private reads the checked copies of the configuration,
// so a key that a process writes into dir's .git after this call has no effect.
func PrivateGitDir(ctx context.Context, dir, private, commit string) error {
	return privateGitDir(ctx, dir, dir, private, commit, true)
}
