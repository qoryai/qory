package cmd

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"time"

	"github.com/qoryai/qory/internal/checkout"
	"github.com/qoryai/qory/internal/commitcopy"
	"github.com/qoryai/qory/internal/foragerdir"
	"github.com/qoryai/qory/internal/hookrun"
	"github.com/qoryai/qory/internal/hostrun"
	"github.com/qoryai/qory/internal/job"
	"github.com/qoryai/qory/internal/preparation"
	"github.com/qoryai/qory/internal/suite"
	"github.com/qoryai/qory/internal/worktree"
)

// The causes of the red hooks at the end of a session after an install that did not pass, and the
// step of a copy.
const (
	causeInstallExit  = "the install of the dependencies exited with status %d"
	causeInstallLimit = "the install of the dependencies reached its limit of %s"

	stepHookCopy = "preparing the hooks"
)

// hookCopy is the copy of a commit that the programs of a session's hooks run in, one after
// another. As on a machine, what one changes is undone before the next, but for the paths that git
// ignores, such as the installed dependencies.
type hookCopy struct {
	*commitcopy.Copy
	commit   string
	folders  map[string]string
	snapshot *hookrun.Snapshot
	// failed is the cause of a copy that no program can run in, such as an install that did not
	// pass, "" for none.
	failed string
}

// ready is the copy of the commit of m for the next program, with its output so far in out. install
// is whether the dependencies are installed in it, as the agent did on a machine by the end of its
// session. The copy stays for the hooks after it, see [memberCalls.dropHookCopy].
func (m memberHooks) ready(ctx context.Context, install bool, out io.Writer) (*hookCopy, error) {
	calls := m.w.calls
	if c := calls.hookCopy; c != nil && c.commit == m.commit && maps.Equal(c.folders, m.folders) {
		if c.failed != "" || c.snapshot.Restore(ctx) == nil {
			return c, nil
		}
		// The hook before made what a restore leaves, such as a repository.
	}
	calls.dropHookCopy()
	job.Step(ctx, stepHookCopy)
	root := m.w.place.Root
	paths := memberPaths(root)
	maskMemberFiles(root, paths)
	source := commitcopy.Source{Checkout: root, Commit: m.commit, Paths: paths, Env: m.w.env}
	made, err := commitcopy.Make(ctx, foragerdir.Dir(m.w.Dir()), source)
	if err != nil {
		return nil, err
	}
	logPaths(out, made.PathsInto)
	c := &hookCopy{Copy: made, commit: m.commit, folders: m.folders}
	calls.hookCopy = c
	if err := m.putQory(ctx, c.Dir, source); err != nil {
		return c, err
	}
	err = m.prepare(ctx, c, install, out)
	switch {
	case ctx.Err() != nil:
		return c, ctx.Err()
	case err != nil:
		// As on a machine: another try would end the same.
		c.failed = causeLine(err)
	}
	return c, nil
}

// prepare takes the snapshot of c, installs the dependencies when install is set, and undoes what
// the install changed. The configuration of git goes back too, since the install of husky, for one,
// sets core.hooksPath there: the git of the restore takes no such key.
func (m memberHooks) prepare(ctx context.Context, c *hookCopy, install bool, out io.Writer) (err error) {
	if c.snapshot, err = hookrun.Take(ctx, c.Dir, m.h.folder); err != nil {
		return err
	}
	if !install {
		return sealGit(c.Dir)
	}
	root, err := os.OpenRoot(c.Dir)
	if err != nil {
		return err
	}
	defer root.Close()
	config, err := root.ReadFile(".git/config")
	if err != nil {
		return err
	}
	if c.failed, err = m.install(ctx, c, out); err != nil || c.failed != "" {
		return err
	}
	if err := root.WriteFile(".git/config", config, 0o600); err != nil {
		return err
	}
	if err := sealGit(c.Dir); err != nil {
		return err
	}
	return c.snapshot.Restore(ctx)
}

// notForHooks are the entries of .qory in a member's checkout that no checkout on a machine has: a
// harness that was composed there, which can have a sign-in, the calls of the agent's commands with
// the reports of the hooks' agents, and the reports of the reviewers. The change requests come at
// their commits.
var notForHooks = []string{"harness", "runs", reviewReports, path.Base(preparation.ChangeRequests)}

// putQory puts .qory of the checkout of s in place of the one in dir, the copy of a commit of it, but
// for [notForHooks], with each folder of m.folders at its commit, and makes it read-only, as a hook has
// it on a machine.
func (m memberHooks) putQory(ctx context.Context, dir string, s commitcopy.Source) error {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	entries, err := os.ReadDir(checkout.QoryDir(s.Checkout))
	if err != nil {
		return err
	}
	if err := errors.Join(root.RemoveAll(checkout.Dir), root.Mkdir(checkout.Dir, 0o755)); err != nil {
		return err
	}
	s.Paths = nil
	for _, e := range entries {
		if !slices.Contains(notForHooks, e.Name()) {
			name := filepath.Join(checkout.Dir, e.Name())
			s.Paths = append(s.Paths, worktree.Path{From: name, To: name})
		}
	}
	if _, err := commitcopy.CopyPaths(ctx, dir, s); err != nil {
		return err
	}
	for _, f := range m.w.folders {
		r := f.state.Repository
		at := preparation.WorkRepository{Path: r.Path, Commit: m.folders[r.Dir]}
		if err := preparation.CheckoutClone(ctx, os.Environ(), s.Checkout, f.place.Root, dir, r.Dir, at); err != nil {
			return f.in(err)
		}
	}
	if len(m.w.folders) > 0 {
		// As in the checkout: the project's .gitignore in .qory can leave the clones to git, and a
		// snapshot takes no repository that git does not ignore.
		if err := root.WriteFile(preparation.ChangeRequests+"/.gitignore", []byte("*\n"), 0o600); err != nil {
			return err
		}
	}
	return readOnly(root, checkout.Dir, "")
}

// readOnly takes the write permission from what name is in root, but for the folder except.
func readOnly(root *os.Root, name, except string) error {
	return fs.WalkDir(root.FS(), name, func(name string, d fs.DirEntry, err error) error {
		if err != nil || d.Type()&fs.ModeSymlink != 0 {
			return err
		}
		if name == except {
			return fs.SkipDir
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		return root.Chmod(name, info.Mode().Perm()&^0o222)
	})
}

// sealGit makes .git of dir read-only, as a hook has it on a machine, but for the objects: a restore
// writes there.
func sealGit(dir string) error {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	return readOnly(root, ".git", ".git/objects")
}

// install runs the install of the project in c, as the full suite does before its test, and returns
// the cause of one that did not pass.
func (m memberHooks) install(ctx context.Context, c *hookCopy, out io.Writer) (failed string, err error) {
	h := m.w.harness
	command := installCommand(h.conf.Commands, h.res.Fetch)
	if command == "" {
		return "", nil
	}
	minutes := suite.LimitMinutes(h.rep.Extensions)
	res, err := hostrun.Run(ctx, hostrun.Command{Args: []string{"sh", "-c", command}, Dir: c.Dir, Env: c.Env, Limit: afterLimit(minutes), Log: out})
	switch {
	case res.Cancelled:
		return "", ctx.Err()
	case err != nil:
		return "", err
	case res.TimedOut:
		return fmt.Sprintf(causeInstallLimit, hostrun.LimitText(time.Duration(minutes)*time.Minute)), nil
	case res.Status() != 0:
		return fmt.Sprintf(causeInstallExit, res.Status()), nil
	}
	return "", nil
}

// dropHookCopy removes the copy of the hooks, if there is one. What it cannot remove stays for
// [removeLeft].
func (c *memberCalls) dropHookCopy() {
	if c.hookCopy != nil {
		_ = c.hookCopy.Remove()
		c.hookCopy = nil
	}
}
