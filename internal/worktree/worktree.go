// Package worktree adds, removes and lists the linked worktrees of a repository, and
// prepares a new one the way the repository's qory.yaml defines: files linked or copied
// from the main checkout, or from anywhere on the machine, and commands run in the new
// worktree. What it does with git is plain: the remote fetched first, so the base and the
// branch are the remote's; a worktree per branch, beside the main checkout unless the
// configuration sets another place; a new branch cut off a base with no upstream on it,
// and its upstream set to a remote branch of its own name, whether that branch exists or
// not, so a push from the worktree creates or updates that branch and never touches the
// base. The base is recorded in the branch's git config, so another add can move the
// branch onto another one and a remove can determine whether the branch has anything of
// its own, which decides whether it goes with the worktree quietly or after a question.
package worktree

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/qoryai/qory/internal/exports"
	"github.com/qoryai/qory/internal/hostgit"
)

// Options is the input of an add or a remove, from the configuration and the flags.
type Options struct {
	// Dir is where worktrees go, relative to the main checkout unless absolute.
	Dir string
	// Name is the directory name template: {branch} with each slash made a dash, {repo}
	// the main checkout's directory name.
	Name string
	// Base is the base a new branch starts from, read as [ResolveBase] reads it: "" for
	// the remote's HEAD branch, else the main checkout's current branch.
	Base string
	// Onto is set when Base comes from the command line, so a branch that already exists
	// is moved or rebased onto it after Ask, instead of left where it is.
	Onto bool
	// Rebase answers yes to the question Onto leads to.
	Rebase bool
	// Offline skips the fetch an add starts with, and the fetch of the base a remove
	// makes to see whether a branch landed on it, so the refs already there are used.
	Offline bool
	// Timeout is the longest a fetch, or the push a remove offers, may run; 0 for no
	// limit.
	Timeout time.Duration
	// Attach is a branch of the remote the worktree attaches to, from [RemoteBranch] or
	// [PullRequest]; its zero value attaches to nothing. The branch is fetched, checked
	// out under the name Attach.Name returns and set to track it.
	Attach Remote
	// As is the worktree's name in place of its branch's: it is what {branch} in Name
	// becomes, "" for the branch.
	As string
	// PullRef is the ref the remote publishes a pull request's head under, {n} for its
	// number, "" to probe [PullRefs].
	PullRef string
	// Link are paths linked into the new worktree.
	Link []Path
	// Copy are paths copied once into the new worktree.
	Copy []Path
	// Add are commands run in the new worktree after the links and copies, in order.
	Add []string
	// Remove are commands run in a worktree before it is removed, in order.
	Remove []string
	// Force removes a worktree with uncommitted changes.
	Force bool
	// KeepBranch keeps the branch after the worktree is removed; the default deletes it.
	KeepBranch bool
	// DeleteBranch deletes the branch even when it has commits nothing else has, without
	// a question.
	DeleteBranch bool
	// Ask puts a question to the user and returns the answer, trimmed and lower-cased,
	// "" for none. It is nil when nobody is there to answer, and a question is then an
	// error that states the flag that answers it.
	Ask func(question string) (string, error)
	// Output is where the commands' output goes as they run; nil keeps it, and a command
	// that fails returns what it printed in its [*RunError].
	Output io.Writer
	// Trace receives each git command as it runs, and how the commits a branch has of
	// its own are counted; nil for none.
	Trace func(line string)
}

// Path is one thing brought into a new worktree: From is where it comes from, relative
// to the main checkout unless absolute, and To is where it goes, relative to the
// worktree. A path the configuration lists as a plain string, without from and to, has
// the two the same.
type Path struct {
	From, To string
}

// Outside reports whether the path comes from outside the main checkout.
func (p Path) Outside() bool { return filepath.IsAbs(p.From) }

// Added is what [Add] did.
type Added struct {
	// Path is the worktree's absolute path.
	Path string
	// Branch is the branch checked out in it.
	Branch string
	// How is where the branch came from: "new off <base>", "local", "remote", "fetched
	// from <remote>" for Options.Attach, or "already there" for a worktree that was
	// already there on that branch, and what Options.Onto did with it after a semicolon.
	How string
	// Upstream is the remote branch the worktree pushes to, "" without a remote or when
	// Head is set.
	Upstream string
	// Head is the remote's ref the branch pulls from when it is a pull request's head
	// that no branch of the remote has, a fork's or a deleted one, as "<remote> <ref>"; a
	// push from the worktree goes nowhere then. It is "" otherwise.
	Head string
	// Linked and Copied are the paths brought in.
	Linked, Copied []Path
	// Kept are the paths of Link and Copy already present in the worktree, left as they
	// were, a dangling link among them.
	Kept []Path
	// Missing are the paths of Link and Copy whose From is not there.
	Missing []Path
	// Through are the paths of Link and Copy whose From in the main checkout is a link,
	// or lies under one, which none is brought from.
	Through []Path
	// Outside are the paths of Link and Copy whose To lies under a link that leads out of
	// the worktree, which none is brought to.
	Outside []Path
	// Ran are the commands run, in order.
	Ran []string
}

// Removed is what [Remove] did.
type Removed struct {
	// Path is the removed worktree's absolute path, Branch its branch.
	Path, Branch string
	// Main is the main checkout, where a shell goes next.
	Main string
	// Ran are the commands run before the removal, in order.
	Ran []string
	// Own is how many commits the branch had that nothing else had: no remote branch,
	// not the main checkout, not the base it was cut from.
	Own int
	// Landed is the commit of LandedOn that contains the branch's change after a squash
	// or rebase merge wrote it anew, "" when none does. A branch that landed goes
	// quietly, whatever Own is.
	Landed string
	// LandedOn is the base Landed is on.
	LandedOn string
	// Pushed is set when the branch was pushed to Upstream before it was deleted.
	Pushed bool
	// Upstream is the remote branch of the branch's name, "" without a remote.
	Upstream string
	// BranchDeleted reports whether the branch went with the worktree.
	BranchDeleted bool
}

// Entry is one worktree of the repository.
type Entry struct {
	// Path is absolute; Branch is "" for a detached head.
	Path, Branch string
	// Main marks the main checkout.
	Main bool
	// Composed reports whether a qory compose report is there for it, and Report is that
	// report's path, "" when there is none.
	Composed bool
	Report   string
}

// RunError is a command of Options.Add or Options.Remove that failed. The worktree is
// kept as it is, so the command can be repaired and the verb run again.
type RunError struct {
	// Command is the command as the configuration wrote it, Path the worktree it ran in.
	Command, Path string
	// Verb is the verb that ran it, "add" or "remove".
	Verb string
	// Output is what the command printed, when Options.Output did not take it as it ran.
	Output string
	// Err is the error the command ended with.
	Err error
}

// Error prints the command and the worktree as [exports.Value] prints them, and what
// the command printed with each copy of the command, and each word with an access key
// secret or a run key, as [exports.HideValue] prints it.
func (e *RunError) Error() string {
	msg := fmt.Sprintf("%s in %s: %v; the worktree is kept, repair the command and %s again", exports.Value(e.Command, false), exports.Value(e.Path, false), exports.HideValueError(e.Err, e.Command), e.Verb)
	if out := strings.TrimSpace(e.Output); out != "" {
		msg += "; it printed:\n" + exports.HideValue(out, e.Command)
	}
	return msg
}

func (e *RunError) Unwrap() error { return e.Err }

// Remote is a branch of the remote an add attaches a worktree to, instead of a branch of
// the worktree's own: found by [RemoteBranch] or [PullRequest], fetched, checked out and
// tracked by [Add].
type Remote struct {
	// Branch is the branch on the remote, "" for a pull request whose head no branch of
	// the remote has: one from a fork, or one whose branch is deleted.
	Branch string
	// PR is the pull request's number, 0 for a plain branch.
	PR int
	// Head is the ref the remote publishes the pull request's head under, "" for a
	// plain branch.
	Head string
}

// PullRefs are the refs a remote publishes a pull request's head under, {n} for its
// number: GitHub's and Forgejo's, GitLab's, Bitbucket Server's. [PullRequest] probes
// them in order when Options.PullRef sets none.
var PullRefs = []string{"refs/pull/{n}/head", "refs/merge-requests/{n}/head", "refs/pull-requests/{n}/from"}

// attached reports whether r names anything.
func (r Remote) attached() bool { return r.Branch != "" || r.PR != 0 }

// Name is the local branch the remote's is checked out as: its own name, or pr-<n> for
// a pull request whose head no branch of the remote has.
func (r Remote) Name() string {
	if r.Branch != "" {
		return r.Branch
	}
	return fmt.Sprintf("pr-%d", r.PR)
}

// ref is the ref fetched from the remote, and what the local branch merges from.
func (r Remote) ref() string {
	if r.Branch != "" {
		return "refs/heads/" + r.Branch
	}
	return r.Head
}

// tracking is the remote-tracking ref the fetch lands in: <remote>/<branch> for a branch,
// the pull request's ref under <remote> otherwise, as refs/remotes/origin/pull/7/head.
func (r Remote) tracking(remote string) string {
	if r.Branch != "" {
		return "refs/remotes/" + remote + "/" + r.Branch
	}
	return "refs/remotes/" + remote + "/" + strings.TrimPrefix(r.Head, "refs/")
}

// how is what the branch row says of an attach: where it was fetched from, and the pull
// request it is.
func (r Remote) how(remote string) string {
	if r.PR != 0 {
		return fmt.Sprintf("change request #%d, fetched from %s", r.PR, value(remote))
	}
	return "fetched from " + value(remote)
}

// RemoteBranch finds branch on the repository's remote, for [Add] to attach a worktree
// to. It requests the remote's refs, so a branch pushed from elsewhere is found without a
// fetch, and one the remote does not have is an error that states so. Options.Timeout
// bounds the request and Options.Trace receives it.
func RemoteBranch(main, branch string, o Options) (Remote, error) {
	if err := checkName(branch); err != nil {
		return Remote{}, err
	}
	remote, refs, err := o.runner(main).lsRemote("refs/heads/" + branch)
	if err != nil {
		return Remote{}, err
	}
	if _, ok := refs["refs/heads/"+branch]; !ok {
		return Remote{}, fmt.Errorf("%s has no branch %s; qory worktree add %s cuts a new one", value(remote), value(branch), value(branch))
	}
	return Remote{Branch: branch}, nil
}

// PullRequest finds pull request n on the repository's remote, for [Add] to attach a
// worktree to: the ref the remote publishes its head under, Options.PullRef with {n} for
// the number or each of [PullRefs] in turn when that is "", and the branch of the remote
// at the same commit, which is the pull request's branch when the remote has it. It sends
// no request to a hosting API, so any host that publishes the head as a ref serves; one
// that does not is an error that lists what was looked for. A head that two branches
// point at is an error too, since which one to track is a guess. Options.Timeout bounds
// the request and Options.Trace receives it.
func PullRequest(main string, n int, o Options) (Remote, error) {
	if n < 1 {
		return Remote{}, fmt.Errorf("%d is not a change request number", n)
	}
	patterns := PullRefs
	if o.PullRef != "" {
		patterns = []string{o.PullRef}
	}
	heads := make([]string, len(patterns))
	for i, p := range patterns {
		heads[i] = strings.ReplaceAll(p, "{n}", strconv.Itoa(n))
	}
	remote, refs, err := o.runner(main).lsRemote(append(heads, "refs/heads/*")...)
	if err != nil {
		return Remote{}, err
	}
	r := Remote{PR: n}
	var sha string
	for _, head := range heads {
		if s, ok := refs[head]; ok {
			r.Head, sha = head, s
			break
		}
	}
	if r.Head == "" {
		return r, fmt.Errorf("Set worktree.pr in qory.yaml, or use --branch: change request %d is not on %s. qory looked for %s.", n, value(remote), strings.Join(exports.Values(heads), ", "))
	}
	var branches []string
	for name, s := range refs {
		if b, ok := strings.CutPrefix(name, "refs/heads/"); ok && s == sha {
			branches = append(branches, b)
		}
	}
	sort.Strings(branches)
	switch len(branches) {
	case 0:
	case 1:
		r.Branch = branches[0]
	default:
		return r, fmt.Errorf("change request %d is at the tip of %d branches of %s, %s; --branch selects the one to attach to", n, len(branches), value(remote), strings.Join(exports.Values(branches), ", "))
	}
	return r, nil
}

// lsRemote asks the repository's remote for the refs matching the patterns and returns
// the remote's name and the refs it has, ref to commit.
func (r runner) lsRemote(patterns ...string) (string, map[string]string, error) {
	remote := r.remoteOf()
	if remote == "" {
		return "", nil, errors.New("the repository has no remote to attach to")
	}
	out, err := r.net(r.main, append([]string{"ls-remote", "--refs", remote}, patterns...)...)
	if err != nil {
		return remote, nil, fmt.Errorf("git ls-remote %s: %w", value(remote), err)
	}
	refs := map[string]string{}
	for _, line := range strings.Split(out, "\n") {
		if sha, ref, ok := strings.Cut(line, "\t"); ok {
			refs[ref] = sha
		}
	}
	return remote, refs, nil
}

// checkName refuses what git would not take as a branch name.
func checkName(branch string) error {
	if branch == "" || strings.HasPrefix(branch, "-") || strings.ContainsAny(branch, " ~^:?*[\\") || strings.HasSuffix(branch, "/") || strings.Contains(branch, "..") {
		return fmt.Errorf("%s is not a branch name", exports.Value(branch, true))
	}
	return nil
}

// Main returns the main checkout of the repository containing dir: the first worktree git
// lists, the one whose git directory is the repository's. An error before git ran, a
// git older than 2.38, is returned as it is: no git ran, so it says nothing of whether
// dir is in a working tree.
func Main(dir string) (string, error) {
	// -z ends each line with a NUL byte, so a path with a line end in it stays whole.
	out, err := runner{}.git(dir, "worktree", "list", "--porcelain", "-z")
	if stoppedBeforeGit(err) {
		return "", err
	}
	if err != nil {
		return "", fmt.Errorf("%s is not inside a git working tree", dir)
	}
	for _, line := range strings.Split(out, "\x00") {
		if path, ok := strings.CutPrefix(line, "worktree "); ok {
			return path, nil
		}
	}
	return "", fmt.Errorf("git lists no worktree for %s", dir)
}

// List returns the repository's worktrees, the main checkout first, each composed when
// its report is at the default place, .qory/harness-report.json in it.
func List(main string) ([]Entry, error) { return ListWith(main, nil) }

// ListWith is [List] with reportFor returning where each worktree's report is, for a home
// composed outside the worktree; nil, or "" for a worktree, means the default place.
func ListWith(main string, reportFor func(path string) string) ([]Entry, error) {
	out, err := runner{}.git(main, "worktree", "list", "--porcelain", "-z")
	if err != nil {
		return nil, err
	}
	var entries []Entry
	var cur *Entry
	for _, line := range strings.Split(out, "\x00") {
		switch {
		case strings.HasPrefix(line, "worktree "):
			entries = append(entries, Entry{Path: strings.TrimPrefix(line, "worktree ")})
			cur = &entries[len(entries)-1]
		case strings.HasPrefix(line, "branch ") && cur != nil:
			cur.Branch = strings.TrimPrefix(strings.TrimPrefix(line, "branch "), "refs/heads/")
		}
	}
	for i := range entries {
		entries[i].Main = i == 0
		report := ""
		if reportFor != nil {
			report = reportFor(entries[i].Path)
		}
		if report == "" {
			report = filepath.Join(entries[i].Path, ".qory", "harness-report.json")
		}
		if _, err := os.Stat(report); err == nil {
			entries[i].Composed, entries[i].Report = true, report
		}
	}
	return entries, nil
}

// PathFor is the directory the worktree called name gets, from Options.Dir and
// Options.Name, absolute. The name is the branch, or Options.As when that is set.
func PathFor(main, name string, o Options) string {
	dir := o.Dir
	if dir == "" {
		dir = ".."
	}
	if !filepath.IsAbs(dir) {
		dir = filepath.Join(main, dir)
	}
	tmpl := o.Name
	if tmpl == "" {
		tmpl = "wt-{branch}"
	}
	tmpl = strings.ReplaceAll(tmpl, "{branch}", strings.ReplaceAll(name, "/", "-"))
	tmpl = strings.ReplaceAll(tmpl, "{repo}", filepath.Base(main))
	return filepath.Clean(filepath.Join(dir, tmpl))
}

// Add makes the worktree of branch for the repository whose main checkout is main, and
// prepares it. The remote is fetched first, unless Options.Offline, so the base is the
// remote's tip and a branch pushed from elsewhere is found; a fetch that fails is an
// error, never a quiet fall back to the refs already there. A worktree already on the
// branch is reused, wherever it is, and so is a directory already at the path when it is
// a worktree on that branch; one on another branch is refused. The branch is checked out
// when it exists locally, tracked when it exists on the remote, and cut off the base
// otherwise, with its upstream set to the remote branch of its own name and the base it
// was cut from recorded in its git config. With Options.Attach, the remote's branch is
// fetched and the worktree tracks it: a new local branch starts at it, one that exists
// is fast-forwarded to it when that is possible, and a pull request's head that no
// branch of the remote has is pulled from its ref and pushed nowhere. With
// Options.Onto, a branch that existed is moved or rebased onto Options.Base, see
// [runner.onto]. Then every Options.Link is linked and every Options.Copy copied into
// the worktree, each skipped with a note when its destination is already there or its
// source is not, and every Options.Add is run in the worktree with QORY_WORKTREE,
// QORY_MAIN, QORY_BRANCH and, when the branch's base is recorded, QORY_BASE set; the
// first failing command is a [*RunError].
func Add(main, branch string, o Options) (Added, error) {
	name := branch
	if o.As != "" {
		name = o.As
	}
	a := Added{Path: PathFor(main, name, o), Branch: branch}
	if err := checkName(branch); err != nil {
		return a, err
	}
	if err := checkName(name); err != nil {
		return a, fmt.Errorf("%s is not a worktree name", exports.Value(name, true))
	}
	r := o.runner(main)
	r.lazy = true
	remote := r.remoteOf()
	attach := o.Attach.attached()
	if attach && remote == "" {
		return a, errors.New("the repository has no remote to attach to")
	}
	if remote != "" && !o.Offline {
		if _, err := r.net(main, "fetch", "--quiet", remote); err != nil {
			return a, fmt.Errorf("git fetch %s: %w; add --offline to go on with the refs already fetched", value(remote), err)
		}
	}
	if attach {
		if _, err := r.net(main, "fetch", "--quiet", remote, "+"+o.Attach.ref()+":"+o.Attach.tracking(remote)); err != nil {
			return a, fmt.Errorf("git fetch %s %s: %w", value(remote), value(o.Attach.ref()), err)
		}
	}
	// A base that resolves to nothing is a mistake on every path, not only the one
	// that cuts a new branch off it. From here on the base is the ref it resolved to,
	// the remote's branch when the remote holds one of that name.
	if o.Base != "" {
		b, err := r.resolveBase(remote, o.Base)
		if err != nil {
			return a, err
		}
		o.Base = b.Ref
	}
	// A branch checked out somewhere is that worktree, whatever the name says; git
	// refuses a second checkout of one branch, and the main checkout is no worktree.
	if entries, err := List(main); err == nil {
		for _, e := range entries {
			if e.Branch != branch {
				continue
			}
			if e.Main {
				return a, fmt.Errorf("%s is checked out in the main checkout, %s; a worktree is for another branch", value(branch), main)
			}
			a.Path = e.Path
		}
	}
	existed := true
	if info, err := os.Stat(a.Path); err == nil {
		if !info.IsDir() {
			return a, fmt.Errorf("%s is a file, at the path of the worktree of %s", value(a.Path), value(branch))
		}
		on, err := r.git(a.Path, "branch", "--show-current")
		if stoppedBeforeGit(err) {
			return a, err
		}
		if err != nil {
			return a, fmt.Errorf("%s exists and is not a worktree of this repository", value(a.Path))
		}
		if on != branch {
			return a, fmt.Errorf("%s exists on branch %s, not %s; remove it or pick another branch", value(a.Path), value(on), value(branch))
		}
		a.How = "already there"
	} else {
		if err := os.MkdirAll(filepath.Dir(a.Path), 0o755); err != nil {
			return a, exports.HideError(err)
		}
		local := r.refExists("refs/heads/" + branch)
		onRemote := remote != "" && r.refExists("refs/remotes/"+remote+"/"+branch)
		switch {
		case local:
			if _, err := r.objects(main, "worktree", "add", a.Path, branch); err != nil {
				return a, fmt.Errorf("git worktree add: %w", err)
			}
			a.How = "local"
		case attach:
			if _, err := r.objects(main, "worktree", "add", "--no-track", "-b", branch, a.Path, o.Attach.tracking(remote)); err != nil {
				return a, fmt.Errorf("git worktree add -b %s at %s: %w", value(branch), value(o.Attach.tracking(remote)), err)
			}
			a.How = o.Attach.how(remote)
		case onRemote:
			if _, err := r.objects(main, "worktree", "add", "--track", "-b", branch, a.Path, remote+"/"+branch); err != nil {
				return a, fmt.Errorf("git worktree add: %w", err)
			}
			a.How = "remote"
		default:
			base, err := r.baseRef(remote, o.Base)
			if err != nil {
				return a, err
			}
			if _, err := r.objects(main, "worktree", "add", "--no-track", "-b", branch, a.Path, base); err != nil {
				return a, fmt.Errorf("git worktree add -b %s off %s: %w", value(branch), value(base), err)
			}
			if err := r.recordBase(a.Path, branch, base); err != nil {
				return a, err
			}
			a.How = "new off " + value(base)
			existed = false
		}
	}
	if remote != "" {
		// The upstream is the branch's own name on the remote, set before that branch
		// exists there, so a push creates it and a pull, once it does, reads it. An
		// attached pull request that no branch of the remote holds pulls from the
		// pull request's ref instead, which nothing pushes to.
		merge := "refs/heads/" + branch
		if attach {
			merge = o.Attach.ref()
		}
		if _, err := r.git(a.Path, "config", "branch."+branch+".remote", remote); err != nil {
			return a, err
		}
		if _, err := r.git(a.Path, "config", "branch."+branch+".merge", merge); err != nil {
			return a, err
		}
		if attach && o.Attach.Branch == "" {
			a.Head = remote + " " + o.Attach.Head
		} else {
			a.Upstream = remote + "/" + branch
		}
	}
	if attach && a.How == "local" {
		a.How = o.Attach.how(remote) + "; " + r.fastForward(a.Path, o.Attach.tracking(remote), remote)
	}
	if existed && o.Onto && o.Base != "" {
		if err := r.onto(remote, &a, o); err != nil {
			return a, err
		}
	}
	for _, p := range o.Link {
		switch state := bring(main, a.Path, p, true); state {
		case brought:
			a.Linked = append(a.Linked, p)
		case kept:
			a.Kept = append(a.Kept, p)
		case missing:
			a.Missing = append(a.Missing, p)
		case linked:
			a.Through = append(a.Through, p)
		case outside:
			a.Outside = append(a.Outside, p)
		default:
			return a, exports.HideError(state.err)
		}
	}
	for _, p := range o.Copy {
		switch state := bring(main, a.Path, p, false); state {
		case brought:
			a.Copied = append(a.Copied, p)
		case kept:
			a.Kept = append(a.Kept, p)
		case missing:
			a.Missing = append(a.Missing, p)
		case linked:
			a.Through = append(a.Through, p)
		case outside:
			a.Outside = append(a.Outside, p)
		default:
			return a, exports.HideError(state.err)
		}
	}
	env := hookEnv(a.Path, main, branch, r.recordedBase(branch))
	for _, command := range o.Add {
		if out, err := run(command, a.Path, env, o.Output); err != nil {
			return a, &RunError{Command: command, Path: a.Path, Verb: "add", Output: out, Err: err}
		}
		a.Ran = append(a.Ran, command)
	}
	return a, nil
}

// onto puts the branch of a, which existed before this add, onto o.Base. The branch's
// own commits are the ones past its recorded base, or past the default base when none
// was recorded: with none, the branch is reset to o.Base; with some, they are rebased
// onto it. Either way the user is asked first, unless o.Rebase answers yes, and a no
// keeps the branch where it is, which a.How says. A worktree with uncommitted changes is
// refused, a rebase that stops at a conflict is aborted and the branch left as it was,
// and a branch that already holds o.Base is left alone. The recorded base may be a
// branch that moved on, so --base with the same name rebases onto where it is now.
func (r runner) onto(remote string, a *Added, o Options) error {
	if status, _ := r.objects(a.Path, "status", "--porcelain", "--untracked-files=no"); status != "" {
		return fmt.Errorf("%s has uncommitted changes, so %s stays where it is; commit or stash them to move it onto %s", value(a.Path), value(a.Branch), value(o.Base))
	}
	old := r.recordedBase(a.Branch)
	if old == "" {
		var err error
		if old, err = r.baseRef(remote, ""); err != nil {
			return err
		}
	}
	// A branch that holds the base already sits on it, or on top of it; there is
	// nothing to move. The recorded base may be a branch that moved on since, so the
	// question is asked of the branch's own history, not of the two bases' tips.
	if _, err := r.git(a.Path, "merge-base", "--is-ancestor", o.Base, "HEAD"); err == nil {
		a.How += "; on " + value(o.Base) + " already"
		return r.recordBase(a.Path, a.Branch, o.Base)
	}
	out, err := r.git(a.Path, "rev-list", "--count", old+"..HEAD")
	if err != nil {
		return err
	}
	n, _ := strconv.Atoi(out)
	yes := o.Rebase
	if !yes {
		if o.Ask == nil {
			return fmt.Errorf("%s exists off %s, so --base %s needs an answer: add --rebase to move it onto %s, or leave --base out to keep it", value(a.Branch), value(old), value(o.Base), value(o.Base))
		}
		question := fmt.Sprintf("%s sits on %s with no commits on top of its current base. Move it onto %s? [Y/n] ", value(a.Branch), value(old), value(o.Base))
		if n > 0 {
			question = fmt.Sprintf("%s has %d commit%s off %s. Rebase %s onto %s? [y/N] ", value(a.Branch), n, plural(n), value(old), map[bool]string{true: "them", false: "it"}[n > 1], value(o.Base))
		}
		answer, err := o.Ask(question)
		if err != nil {
			return err
		}
		yes = answer == "y" || answer == "yes" || (n == 0 && answer == "")
	}
	if !yes {
		a.How += "; kept on " + value(old) + ", not moved onto " + value(o.Base)
		return nil
	}
	if n == 0 {
		if _, err := r.objects(a.Path, "reset", "--hard", "--quiet", o.Base); err != nil {
			return fmt.Errorf("git reset --hard %s: %w", value(o.Base), err)
		}
		a.How = "moved onto " + value(o.Base) + "; was on " + value(old)
	} else {
		if _, err := r.objects(a.Path, "rebase", "--quiet", "--onto", o.Base, old, a.Branch); err != nil {
			r.git(a.Path, "rebase", "--abort")
			return fmt.Errorf("rebasing %s onto %s stops at a conflict, so it stays on %s; run git rebase --onto %s %s in %s and resolve it there", value(a.Branch), value(o.Base), value(old), value(o.Base), value(old), value(a.Path))
		}
		a.How = fmt.Sprintf("rebased onto %s; %d commit%s, was on %s", value(o.Base), n, plural(n), value(old))
	}
	return r.recordBase(a.Path, a.Branch, o.Base)
}

// fastForward brings the local branch checked out at path up to the remote-tracking ref
// when that is a fast-forward, and says what it did: the branch was moved, was at the
// ref already, is ahead of it, or has diverged from it and is left as it is. The ref
// is shown as the remote shows it, origin/feature.
func (r runner) fastForward(path, tracking, remote string) string {
	shown := value(strings.TrimPrefix(tracking, "refs/remotes/"))
	before, _ := r.git(path, "rev-parse", "HEAD")
	if _, err := r.objects(path, "merge", "--ff-only", "--quiet", tracking); err != nil {
		return "local branch diverged from " + shown + "; git pull merges"
	}
	after, _ := r.git(path, "rev-parse", "HEAD")
	switch {
	case before != after:
		return "local branch fast-forwarded to " + shown
	case before == r.mustRev(path, tracking):
		return "local branch at " + shown
	default:
		return "local branch ahead of " + shown
	}
}

// mustRev is the commit ref names, "" when it names none.
func (r runner) mustRev(dir, ref string) string {
	sha, _ := r.git(dir, "rev-parse", "--verify", "--quiet", ref+"^{commit}")
	return sha
}

// Remove takes the worktree at path away, after Options.Remove ran in it. It refuses the
// main checkout and a worktree with uncommitted changes to tracked files, the latter
// unless Options.Force. The branch goes with the worktree unless Options.KeepBranch:
// quietly when every commit of it is on a remote branch, in the main checkout or on the
// base it was cut from, or when its change landed on the base by a squash or rebase
// merge, and after a question otherwise, whose answers are to push the branch first,
// keep it, delete it anyway, or stop; Options.DeleteBranch answers delete. The base is
// fetched first, unless Options.Offline, when the branch has commits of its own.
func Remove(main, path string, o Options) (Removed, error) {
	r := o.runner(main)
	r.lazy = true
	rm := Removed{Path: path, Main: main}
	if path == main {
		return rm, fmt.Errorf("%s is the main checkout, not a worktree", value(path))
	}
	branch, err := r.git(path, "branch", "--show-current")
	if stoppedBeforeGit(err) {
		return rm, err
	}
	if err != nil {
		return rm, fmt.Errorf("%s is not a worktree of this repository", value(path))
	}
	// The worktree's HEAD is a run's to write: a name git would take as an option goes
	// to no git command.
	if branch != "" {
		if err := checkName(branch); err != nil {
			return rm, err
		}
	}
	rm.Branch = branch
	// The remote is taken in the worktree, where the push runs.
	if remote := r.remoteIn(path); remote != "" {
		rm.Upstream = remote + "/" + branch
	}
	if !o.Force {
		status, err := r.objects(path, "status", "--porcelain", "--untracked-files=no")
		if err != nil {
			return rm, fmt.Errorf("Check the worktree at %s with git status, or remove it with --force: git status failed: %w", value(path), err)
		}
		if status != "" {
			return rm, fmt.Errorf("%s has uncommitted changes; commit or stash them, or remove with --force", value(path))
		}
	}
	var last string
	if branch != "" {
		rm.Own, last = r.own(path, branch)
	}
	deleteBranch := branch != "" && !o.KeepBranch
	if deleteBranch && rm.Own > 0 {
		// A pull request merged by squash or rebase leaves the branch's commits on no
		// remote branch; its change is on the base in commits of their own, which the
		// base is fetched for, since the merge may be newer than the last fetch.
		if base := r.landingBase(branch); base != "" {
			if !o.Offline && r.fetchBase(base) {
				rm.Own, last = r.own(path, branch)
			}
			if rm.Own > 0 {
				rm.Landed, rm.LandedOn = r.landed(path, base), base
			}
		}
	}
	if deleteBranch {
		if rm.Own > 0 && rm.Landed == "" && !o.DeleteBranch {
			held := fmt.Sprintf("branch %s has %d commit%s that no remote branch, the main checkout or its base has", hostgit.Shown(value(branch)), rm.Own, plural(rm.Own))
			if o.Ask == nil {
				return rm, fmt.Errorf("%s; push them, or remove with --keep-branch or --delete-branch", held)
			}
			answer, err := o.Ask(fmt.Sprintf("%s (last: %s).\n  [p]ush it and delete, [k]eep it, [d]elete it anyway (git reflog finds the commits for 30 days), or [a]bort? [p/k/d/A] ", held, exports.Value(last, true)))
			if err != nil {
				return rm, err
			}
			switch answer {
			case "p", "push":
				if rm.Upstream == "" {
					return rm, errors.New("no remote to push to")
				}
				if _, err := r.net(path, "push", "--quiet", "--set-upstream", strings.SplitN(rm.Upstream, "/", 2)[0], "--", branch); err != nil {
					return rm, fmt.Errorf("git push: %w", err)
				}
				rm.Pushed = true
			case "k", "keep":
				deleteBranch = false
			case "d", "delete":
			default:
				return rm, errors.New("nothing removed")
			}
		}
	}
	env := hookEnv(path, main, branch, r.recordedBase(branch))
	for _, command := range o.Remove {
		if out, err := run(command, path, env, o.Output); err != nil {
			return rm, &RunError{Command: command, Path: path, Verb: "remove", Output: out, Err: err}
		}
		rm.Ran = append(rm.Ran, command)
	}
	// git's own remove refuses untracked files, which a prepared worktree always has,
	// the links and the composed tree say; the checks above are the guard, so git is
	// told to go ahead.
	if _, err := r.git(main, "worktree", "remove", "--force", path); err != nil {
		return rm, fmt.Errorf("git worktree remove: %w", err)
	}
	if deleteBranch {
		// -D, since the check above is stricter than git's own, which wants the branch
		// merged into its upstream or HEAD and knows nothing of the base or other remotes.
		if _, err := r.git(main, "branch", "-D", "--", branch); err != nil {
			if shown := hostgit.Shown(value(branch)); shown != branch && !stoppedBeforeGit(err) {
				// git's message names the branch as it is: it is printed as it can be.
				err = errors.New(strings.ReplaceAll(err.Error(), branch, shown))
			}
			return rm, fmt.Errorf("the worktree is removed, and git branch -D %s failed: %w", hostgit.Shown(value(branch)), err)
		}
		rm.BranchDeleted = true
	}
	return rm, nil
}

// Find returns the worktree the name means: a path, or a branch checked out in one.
func Find(main, name string) (Entry, error) {
	entries, err := List(main)
	if err != nil {
		return Entry{}, err
	}
	if abs, err := filepath.Abs(name); err == nil {
		if real, err := filepath.EvalSymlinks(abs); err == nil {
			abs = real
		}
		for _, e := range entries {
			if e.Path == abs {
				return e, nil
			}
		}
	}
	for _, e := range entries {
		if e.Branch == name && e.Branch != "" {
			return e, nil
		}
	}
	return Entry{}, fmt.Errorf("no worktree is at %s or on a branch of that name; qory worktree list shows them", value(name))
}

// own counts the commits of the worktree's branch that nothing else holds: no remote
// ref, not the main checkout's HEAD, not the base the branch was cut from. It returns the
// count and the subject of the newest one. A branch whose every commit is elsewhere is
// safe to delete, and this is the count that says so. The trace is told what the count
// leaves out and what it found.
func (r runner) own(path, branch string) (int, string) {
	args := []string{"rev-list", "HEAD", "--not", "--remotes"}
	head, err := r.git(r.main, "rev-parse", "HEAD")
	if err == nil {
		args = append(args, head)
	} else {
		head = ""
	}
	base := r.recordedBase(branch)
	if base != "" {
		args = append(args, base)
	}
	r.say("counting the commits only on %s: %s", value(branch), onlyOn(head, base))
	out, err := r.git(path, args...)
	if err != nil || out == "" {
		r.say("%s has no commit that is only on it", value(branch))
		return 0, ""
	}
	commits := strings.Split(out, "\n")
	subject, _ := r.git(path, "log", "-1", "--format=%s", commits[0])
	r.say("%d commit%s only on %s, the newest %s %s", len(commits), plural(len(commits)), value(branch), short(commits[0]), exports.Value(subject, true))
	return len(commits), subject
}

// onlyOn defines, for the trace, the commits [runner.own] counts: on no remote branch, not
// in the main checkout's HEAD when head is read, and not on the recorded base, or on no
// base when base is "". The clauses are joined by ", ", with " and " before the last.
func onlyOn(head, base string) string {
	clauses := []string{"on no remote branch"}
	if head != "" {
		clauses = append(clauses, "not in the main checkout's HEAD "+short(head))
	}
	if base != "" {
		clauses = append(clauses, "not on its recorded base "+value(base))
	} else {
		clauses = append(clauses, "on no base, since none is recorded for it")
	}
	last := len(clauses) - 1
	return strings.Join(clauses[:last], ", ") + " and " + clauses[last]
}

// landingBase is the base a branch's change lands on: its recorded base, else the
// default one, read as [ResolveBase] reads it; "" when there is none.
func (r runner) landingBase(branch string) string {
	b, err := r.resolveBase(r.remoteOf(), r.recordedBase(branch))
	if err != nil {
		return ""
	}
	return b.Ref
}

// fetchBase fetches base when it is a branch of the remote, and reports whether it
// moved. A fetch that fails leaves base as last fetched, and the trace says so.
func (r runner) fetchBase(base string) bool {
	remote := r.remoteOf()
	name, ok := strings.CutPrefix(base, remote+"/")
	if remote == "" || !ok || !r.refExists("refs/remotes/"+base) {
		return false
	}
	before := r.mustRev(r.main, base)
	if _, err := r.net(r.main, "fetch", "--quiet", remote, "+refs/heads/"+name+":refs/remotes/"+base); err != nil {
		r.say("%s is read as last fetched, since the fetch failed: %v", value(base), err)
		return false
	}
	return r.mustRev(r.main, base) != before
}

// landed is the commit of base that carries the branch's change, when a merge wrote
// that change anew instead of taking the branch's commits: a rebase merge, each commit
// replayed, or a squash merge, the whole change in one. Commits are matched by patch,
// the way git cherry matches them, and the newest match is the one returned; "" when
// base carries none of it, or not all of it.
func (r runner) landed(path, base string) string {
	marks, err := r.objects(path, "log", "--cherry-mark", "--right-only", "--no-merges", "--format=%m", base+"...HEAD")
	if err == nil && marks != "" && strings.Trim(strings.ReplaceAll(marks, "\n", ""), "=") == "" {
		if on := r.matching(path, base, "HEAD"); on != "" {
			r.say("every commit of the branch is on %s by patch, the newest as %s", value(base), short(on))
			return on
		}
	}
	// A squash is found by making it here: the branch's tree on the commit where the
	// branch last met base, whose patch is the branch's whole change.
	fork, err := r.git(path, "merge-base", "HEAD", base)
	if err != nil {
		return ""
	}
	tree, err := r.git(path, "rev-parse", "HEAD^{tree}")
	if err != nil {
		return ""
	}
	if forkTree, _ := r.git(path, "rev-parse", fork+"^{tree}"); tree == forkTree {
		return ""
	}
	squash, err := r.git(path, "-c", "user.name=qory", "-c", "user.email=qory@localhost", "commit-tree", "--no-gpg-sign", tree, "-p", fork, "-m", "squash")
	if err != nil {
		return ""
	}
	on := r.matching(path, base, squash)
	if on == "" {
		r.say("%s contains neither the branch's commits nor its whole change as one", value(base))
		return ""
	}
	r.say("the branch's whole change is on %s as %s", value(base), short(on))
	return on
}

// matching is the newest commit of base, since it met commit, whose patch is that of a
// commit on commit's side; "" for none.
func (r runner) matching(path, base, commit string) string {
	out, err := r.objects(path, "log", "--cherry-mark", "--left-only", "--no-merges", "--format=%m%H", base+"..."+commit)
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(out, "\n") {
		if on, ok := strings.CutPrefix(line, "="); ok {
			return on
		}
	}
	return ""
}

// short is the first seven characters of a commit hash.
func short(hash string) string {
	if len(hash) > 7 {
		return hash[:7]
	}
	return hash
}

// baseKey is the git config key, under branch.<name>, that holds the base a branch was
// cut from, so a later add knows what to rebase and a remove what the branch added.
const baseKey = "qory-base"

// recordBase writes base as the branch's recorded base.
func (r runner) recordBase(dir, branch, base string) error {
	_, err := r.git(dir, "config", "branch."+branch+"."+baseKey, base)
	return err
}

// recordedBase is the base recorded for the branch, "" when none was or it no longer
// resolves.
func (r runner) recordedBase(branch string) string {
	base, err := r.git(r.main, "config", "--get", "branch."+branch+"."+baseKey)
	if err != nil || base == "" || !r.resolves(base) {
		return ""
	}
	return base
}

// resolves reports whether ref names a commit of the repository.
func (r runner) resolves(ref string) bool {
	_, err := r.objects(r.main, "rev-parse", "--verify", "--quiet", ref+"^{commit}")
	return err == nil
}

// Base is a base resolved against the repository: the ref git reads and, when that ref is
// a branch, the branch's name.
type Base struct {
	// Branch is the branch's name without a remote before it, what a pull request
	// targets; "" when the base is a tag or a commit.
	Branch string
	// Ref is what git reads: <remote>/<branch> when the remote has the branch, else the
	// base as it was set.
	Ref string
	// From is what selected the base: [FromGiven], [FromRemoteHead] or [FromCheckout].
	From string
}

// What selected a [Base].
const (
	// FromGiven is a base the caller set: --base, or worktree.base of a qory.yaml.
	FromGiven = "given"
	// FromRemoteHead is the remote's HEAD branch, the default.
	FromRemoteHead = "remote HEAD"
	// FromCheckout is the main checkout's current branch, the default of a repository
	// whose remote has no HEAD branch, or that has no remote.
	FromCheckout = "checkout"
)

// ResolveBase resolves the base of the repository whose main checkout is main: the one
// set, else the remote's HEAD branch, else the main checkout's current branch. It reads
// the refs already fetched and reaches no remote.
//
// A set base that is a branch of the remote is read there, as <remote>/<base>, the same
// way the default is, so a clone that never checked the branch out has it and a local
// copy that fell behind is not what new work starts from; heads/<base> selects the local
// branch. Any other base is read as it is set: a tag, a commit, a branch no remote has,
// or <remote>/<branch> written out. One that resolves to nothing is an error that
// states it.
func ResolveBase(main, base string) (Base, error) {
	r := runner{main: main}
	return r.resolveBase(r.remoteOf(), base)
}

func (r runner) resolveBase(remote, base string) (Base, error) {
	if base != "" {
		if remote != "" && r.refExists("refs/remotes/"+remote+"/"+base) {
			return Base{Branch: base, Ref: remote + "/" + base, From: FromGiven}, nil
		}
		if !r.resolves(base) {
			return Base{}, fmt.Errorf("base %s is not a branch, tag or commit of this repository", value(base))
		}
		b := Base{Ref: base, From: FromGiven}
		if name, ok := strings.CutPrefix(base, remote+"/"); ok && remote != "" && r.refExists("refs/remotes/"+base) {
			b.Branch = name
		} else if name := strings.TrimPrefix(strings.TrimPrefix(base, "refs/"), "heads/"); r.refExists("refs/heads/" + name) {
			b.Branch = name
		}
		return b, nil
	}
	if remote != "" {
		if head, err := r.git(r.main, "symbolic-ref", "--quiet", "--short", "refs/remotes/"+remote+"/HEAD"); err == nil && head != "" {
			return Base{Branch: strings.TrimPrefix(head, remote+"/"), Ref: head, From: FromRemoteHead}, nil
		}
	}
	current, err := r.git(r.main, "branch", "--show-current")
	if err != nil || current == "" {
		return Base{}, errors.New("no base: the remote has no HEAD branch and the main checkout is on no branch; pass --base")
	}
	if !r.resolves(current) {
		return Base{}, fmt.Errorf("%s has no commit; a worktree branch starts from a commit, so commit once and add again", value(current))
	}
	return Base{Branch: current, Ref: current, From: FromCheckout}, nil
}

// baseRef is the ref of [runner.resolveBase].
func (r runner) baseRef(remote, base string) (string, error) {
	b, err := r.resolveBase(remote, base)
	return b.Ref, err
}

// remoteOf is the repository's remote, origin when it has one, else the first, "" for none.
func (r runner) remoteOf() string {
	return r.remoteIn(r.main)
}

// remoteIn is [runner.remoteOf] as git in dir lists the remotes: a worktree's
// config.worktree can give it others than the main checkout's.
func (r runner) remoteIn(dir string) string {
	out, err := r.git(dir, "remote")
	if err != nil || out == "" {
		return ""
	}
	remotes := strings.Split(out, "\n")
	for _, name := range remotes {
		if name == "origin" {
			return name
		}
	}
	return remotes[0]
}

// refExists reports whether the fully qualified ref exists.
func (r runner) refExists(ref string) bool {
	_, err := r.git(r.main, "rev-parse", "--verify", "--quiet", ref)
	return err == nil
}

// bringState is what [bring] did with one path.
type bringState struct {
	kind int
	err  error
}

var (
	brought = bringState{kind: 1}
	kept    = bringState{kind: 2}
	missing = bringState{kind: 3}
	linked  = bringState{kind: 4}
	outside = bringState{kind: 5}
)

// bring links, or copies, p into the worktree: a symlink for a link, relative when the
// source is in the main checkout and absolute when it is outside it, a file or
// directory copy otherwise. A destination already in the worktree is kept, a dangling
// link too, whatever became of the source; a source that is not there is missing. A
// source in the main checkout that is a link, or lies under one, is brought from
// nowhere: the checkout may be one a walled run wrote, and its link could lead to any
// file of this machine. A link inside a directory copied is copied as a link. Every write
// goes through an [os.Root] of the worktree, so a destination under a link that leads out
// of the worktree is outside, and nothing is written there.
func bring(main, wt string, p Path, link bool) bringState {
	src := p.From
	if !p.Outside() {
		src = filepath.Join(main, p.From)
	}
	// An entry can end in a slash, of which filepath.Dir and filepath.Base make two folders.
	to := filepath.Clean(p.To)
	dst := filepath.Join(wt, to)
	if _, err := os.Lstat(dst); err == nil {
		return kept
	}
	if _, err := os.Lstat(src); err != nil {
		return missing
	}
	if !p.Outside() && throughLink(main, p.From) {
		return linked
	}
	root, err := os.OpenRoot(wt)
	if err != nil {
		return bringState{err: err}
	}
	defer root.Close()
	parent := withoutLinks(wt, filepath.Dir(to))
	if err := root.MkdirAll(parent, 0o755); err != nil {
		// The os package exports no error for a path that leaves the root.
		if strings.Contains(err.Error(), "escapes from parent") {
			return outside
		}
		return bringState{err: err}
	}
	name := filepath.Join(parent, filepath.Base(to))
	if link {
		target := src
		if !p.Outside() {
			if rel, err := filepath.Rel(filepath.Dir(dst), src); err == nil {
				target = rel
			}
		}
		if err := root.Symlink(target, name); err != nil {
			return bringState{err: err}
		}
		return brought
	}
	if err := copyPath(src, root, name); err != nil {
		return bringState{err: err}
	}
	return brought
}

// withoutLinks is the folder dir of the worktree wt with the links of its existing part
// followed, as an [os.Root] follows no absolute link, not even one that leads into the
// root. A dir that leads out of the worktree is returned as it is.
func withoutLinks(wt, dir string) string {
	base, err := filepath.EvalSymlinks(wt)
	if err != nil {
		return dir
	}
	rest := ""
	for at := filepath.Clean(dir); at != "."; at = filepath.Dir(at) {
		if real, err := filepath.EvalSymlinks(filepath.Join(wt, at)); err == nil {
			if rel, err := filepath.Rel(base, real); err == nil && filepath.IsLocal(rel) {
				return filepath.Join(rel, rest)
			}
			return dir
		}
		rest = filepath.Join(filepath.Base(at), rest)
	}
	return dir
}

// throughLink reports whether rel, under main, is a link or lies under one below main.
func throughLink(main, rel string) bool {
	path := main
	for _, part := range strings.Split(filepath.ToSlash(filepath.Clean(rel)), "/") {
		path = filepath.Join(path, part)
		info, err := os.Lstat(path)
		if err != nil || info.Mode()&os.ModeSymlink != 0 {
			return true
		}
	}
	return false
}

// copyPath copies a file, or a directory with everything below it, to name in root,
// keeping modes. The source is followed if it is a link; a link below it is copied as the
// link it is.
func copyPath(src string, root *os.Root, name string) error {
	info, err := os.Stat(src)
	if err != nil {
		return err
	}
	return copyEntry(src, root, name, info)
}

// copyEntry is [copyPath] of src, whose information is info.
func copyEntry(src string, root *os.Root, name string, info os.FileInfo) error {
	if info.Mode()&os.ModeSymlink != 0 {
		target, err := os.Readlink(src)
		if err != nil {
			return err
		}
		return root.Symlink(target, name)
	}
	if !info.IsDir() {
		data, err := os.ReadFile(src)
		if err != nil {
			return err
		}
		return root.WriteFile(name, data, info.Mode().Perm())
	}
	if err := root.MkdirAll(name, info.Mode().Perm()); err != nil {
		return err
	}
	items, err := os.ReadDir(src)
	if err != nil {
		return err
	}
	for _, it := range items {
		child := filepath.Join(src, it.Name())
		info, err := os.Lstat(child)
		if err != nil {
			return err
		}
		if err := copyEntry(child, root, filepath.Join(name, it.Name()), info); err != nil {
			return err
		}
	}
	return nil
}

// hookEnv is the environment a configured command runs with: the process's own, then
// the worktree, the main checkout, the branch and, when one is recorded, the base.
func hookEnv(dir, main, branch, base string) []string {
	env := append(os.Environ(), "QORY_WORKTREE="+dir, "QORY_MAIN="+main, "QORY_BRANCH="+branch)
	if base != "" {
		env = append(env, "QORY_BASE="+base)
	}
	return env
}

// run executes one configured command through the shell in dir with env. Its output
// goes to out as it runs, or is kept and returned when out is nil, so a failure can
// show it.
func run(command, dir string, env []string, out io.Writer) (string, error) {
	c := exec.Command("sh", "-c", command)
	c.Dir = dir
	c.Env = env
	if out != nil {
		c.Stdout, c.Stderr = out, out
		return "", c.Run()
	}
	var buf bytes.Buffer
	c.Stdout, c.Stderr = &buf, &buf
	err := c.Run()
	return buf.String(), err
}

// runner runs git for one add or remove: in the repository whose main checkout is main,
// with the timeout for the commands that reach the remote, and each command told to
// trace. The zero runner serves the verbs that take no options.
type runner struct {
	main    string
	timeout time.Duration
	trace   func(string)
	// lazy lets the git of [runner.objects] fetch a missing object. [Add] and [Remove] alone
	// set it: a person runs them, and no session does.
	lazy bool
}

// runner is the runner for the repository whose main checkout is main, with o's timeout
// and trace.
func (o Options) runner(main string) runner {
	return runner{main: main, timeout: o.Timeout, trace: o.Trace}
}

// git runs one git command in dir and returns its trimmed output; a failure carries the
// command's own message.
func (r runner) git(dir string, args ...string) (string, error) {
	return r.run(dir, hostgit.Unchecked, 0, args...)
}

// net is [runner.git] for a command that reaches the remote, bounded by the timeout; one
// running past it is stopped and the error says so. Its git is [hostgit.Remote]'s.
func (r runner) net(dir string, args ...string) (string, error) {
	return r.run(dir, hostgit.Remote, r.timeout, args...)
}

// objects is [runner.git] for a command that can need an object which a partial clone leaves
// out. With lazy set, its git is [hostgit.LazyFetch]'s, and no timeout bounds the fetch of the
// object.
func (r runner) objects(dir string, args ...string) (string, error) {
	if !r.lazy {
		return r.git(dir, args...)
	}
	return r.run(dir, hostgit.LazyFetch, 0, args...)
}

func (r runner) run(dir string, command hostgit.Maker, timeout time.Duration, args ...string) (string, error) {
	if r.trace != nil {
		// Each argument, a branch name among them, as it can be printed.
		shown := make([]string, len(args))
		for i, a := range args {
			shown[i] = hostgit.Shown(value(a))
		}
		line := "git " + strings.Join(shown, " ")
		if dir != r.main {
			where := dir
			if rel, err := filepath.Rel(r.main, dir); err == nil {
				where = rel
			}
			line += "  (in " + hostgit.Shown(value(where)) + ")"
		}
		r.trace(line)
	}
	ctx, cancel := context.Background(), func() {}
	if timeout > 0 {
		ctx, cancel = context.WithTimeout(ctx, timeout)
	}
	defer cancel()
	c, err := command(ctx, dir, hostgit.Base(ctx), args...)
	if err != nil {
		return "", &checkError{err: err}
	}
	out, err := c.Output()
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return "", fmt.Errorf("ran past %s and was stopped", timeout)
	}
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) && len(exit.Stderr) > 0 {
			// git's message may print a remote's URL, with a password in its user
			// part, or a ref with a secret.
			return "", exports.HideURLError(errors.New(strings.TrimSpace(string(exit.Stderr))))
		}
		return "", exports.HideURLError(err)
	}
	return strings.TrimSpace(string(out)), nil
}

// checkError is an error before git ran, a [*hostgit.GitVersionError]: no git ran, so it
// says nothing of whether the directory is a working tree.
type checkError struct {
	err error
}

func (e *checkError) Error() string { return e.err.Error() }

func (e *checkError) Unwrap() error { return e.err }

// stoppedBeforeGit reports whether err is a [*checkError]: git did not run, and the error
// goes on as it is, rather than as git's.
func stoppedBeforeGit(err error) bool {
	var stopped *checkError
	return errors.As(err, &stopped)
}

// say tells the trace one line of reasoning, when there is one.
func (r runner) say(format string, args ...any) {
	if r.trace != nil {
		r.trace(fmt.Sprintf(format, args...))
	}
}

// value is v as a message prints it, as [exports.Value] prints it bare: a branch, a base,
// a remote, a ref or a worktree's path.
func value(v string) string { return exports.Value(v, false) }

func plural(n int) string {
	if n == 1 {
		return ""
	}
	return "s"
}
