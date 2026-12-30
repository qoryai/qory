package preparation

import (
	"cmp"
	"context"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/qoryai/qory/internal/checkout"
	"github.com/qoryai/qory/internal/exports"
	"github.com/qoryai/qory/internal/hostgit"
	"github.com/qoryai/qory/internal/integration"
	"github.com/qoryai/qory/internal/member"
	"github.com/qoryai/qory/internal/proxygit"
	"github.com/qoryai/qory/internal/reviewcopy"
	"github.com/qoryai/qory/internal/secretmask"
)

// The words of the work item's branch in a member's checkout. Each is one format string.
const (
	textMemberSignIn    = "Check that your git can read this repository, then take it again:\n  https://%s/%s\n  %s"
	textMemberSlow      = "Check your git's sign-in for this repository, then take it again: git took too long.\n  https://%s/%s"
	textMemberFetch     = "Take it again: git could not fetch it.\n  %s"
	textMemberOwn       = "Push your branch %s or rename it, then take it again. Only you have:\n%s"
	textMemberGoesOn    = "Goes on with your commits:\n%s"
	textMemberCancelled = "Rename your branch %s, then take it again: it has cancelled commits.\n%s"
	textMemberDetached  = "Make a branch of your commits, then take it again. They are on none:\n%s"
	textMemberElsewhere = "Go on in %[2]s or remove that worktree: the branch %[1]s is checked out there."
	textMemberSwitch    = "Fix this in your checkout, then take it again:\n%s"
	textMemberFiles     = "Check that qory can write its files, then take it again: %w"
	textMemberHalf      = "Run %s, then take it again: git stopped half-way.\n%s"
	textMemberFilter    = "The filter %s is off here: files that need it stay as they are on the server."
	textMemberRequired  = "Fix this in your checkout, then take it again:\n  the configuration of this checkout alone has the filter %s"
	textMemberCommit    = "Hand it back: qory can't commit in a checkout that has a filter of its own (%s)."
	textMemberMore      = "  and %d more"
)

// shownLinesLimit is the most commits, or lines of git, that an error of [SwitchAsMember] has.
const shownLinesLimit = 5

// SwitchAsMember is [RunAt] and [Switch] in the checkout of a member at place, for a run whose
// documents have the target at, and which the member works on in dir, a folder in it: it fetches with the member's git and its sign-in, and
// switches the checkout to the branch of the work item. Without a branch in at, it checks out
// at.Version alone, on no branch, unless HEAD is that commit. The result is the target's
// repository, which at.Branch gets too, with its base.
//
// The caller has checked that the checkout has no changes. from is its remote that is at's
// repository, see [FittingRemote], and cache a folder that the agent cannot write. note is a
// line for the member, "" for none.
//
// The branch starts where a machine starts it, with one difference: when it has commits of
// people on top, at the server, those are in it already, and the push does not have to merge
// them. A branch that the member has is switched to as it is, or moved forward. With commits
// that the server does not have, the work goes on with them when it lacks none of the server's and
// pushes reports true: Commit of the result is the last of them then, Start the one below them, and
// note names them. Else it is an error, as is everything else that could take a commit off a
// branch. All checks are done before the first change. For a target that Qory Apiary
// sent wrong the error is a [*member.UnreadError].
//
// pushes reports whether the session pushes the branch, for the target version, whose files are in
// trees by then. Its error leaves the checkout as it is.
//
// No program starts that the checkout names. The fetch has a repository of its own in cache,
// and shares only the objects with the checkout. The switch runs in the checkout with
// [checkout.Place.NoPrograms], and goes into no submodule. The caller read place when nothing of
// this work had run yet. A filter that the checkout alone defines does not run either, which note
// says; one that is required is an error, since the files are of no use without it.
//
// trees is a folder that gets the files of the target version, in a folder named by its commit,
// which target is. The run composes its harness from them: the agent can write those of the
// checkout. A folder that is there is whole.
func SwitchAsMember(ctx context.Context, place checkout.Place, from MemberRemote, dir, cache, trees string, at Target, pushes func(target string) (bool, error)) (r WorkRepository, target, note string, err error) {
	ctx = hostgit.FromRoot(ctx)
	if err := noRequiredFilter(place, textMemberRequired); err != nil {
		return r, "", "", err
	}
	c, err := openMemberCheckout(ctx, place, from, dir, cache)
	if err != nil {
		return r, "", "", err
	}
	defer c.close()
	if r, target, note, err = c.switchFor(ctx, at, trees, pushes); err != nil {
		return r, "", "", err
	}
	if _, off, err := place.NoPrograms(); err == nil && len(off) > 0 {
		note = strings.TrimPrefix(note+"\n"+fmt.Sprintf(textMemberFilter, filterNames(off, false)), "\n")
	}
	return r, target, note, nil
}

// noRequiredFilter is text with the filters that the checkout at place alone defines and requires,
// and no error for none. No git of qory runs them, so it would write their files as they are at
// the server, and commit them as they are on the disk, such as without the encryption.
func noRequiredFilter(place checkout.Place, text string) error {
	_, off, err := place.NoPrograms()
	if err != nil {
		return notSwitched(err)
	}
	if names := filterNames(off, true); names != "" {
		return fmt.Errorf(text, names)
	}
	return nil
}

// TargetAsMember is the part of [SwitchAsMember] that writes the target version: it fetches the
// commit and leaves the checkout as it is.
func TargetAsMember(ctx context.Context, place checkout.Place, from MemberRemote, dir, cache, trees string, at Target) (target string, err error) {
	ctx = hostgit.FromRoot(ctx)
	if target = strings.ToLower(at.Version); target != "" && !CommitID(target) {
		return "", unreadVersion(at.Version)
	}
	c, err := openMemberCheckout(ctx, place, from, dir, cache)
	if err != nil {
		return "", err
	}
	defer c.close()
	heads, defaultBranch, err := c.connect(ctx, at.System, at.Path)
	if err != nil {
		return "", err
	}
	target = cmp.Or(target, heads[defaultBranch])
	if err := c.fetch(ctx, target); err != nil {
		return "", err
	}
	return target, c.writeTree(ctx, target, trees)
}

// MemberCheckoutAt returns the commit at HEAD of the checkout of a member at place, and whether
// the checkout is still where [SwitchAsMember] left it: on the branch ref, at start or above it,
// or for ref "" at start, on any branch or none. dir is a folder in it. It starts no program that
// the checkout names.
func MemberCheckoutAt(ctx context.Context, place checkout.Place, dir, ref, start string) (head string, there bool) {
	ctx = hostgit.FromRoot(ctx)
	c := &memberCheckout{place: place, dir: dir}
	head, err := c.git(ctx, "rev-parse", "--verify", "--quiet", "HEAD^{commit}")
	head = strings.TrimSpace(head)
	if err != nil || ref == "" {
		return head, err == nil && head == start
	}
	on, _ := c.git(ctx, "symbolic-ref", "--quiet", "HEAD")
	return head, strings.TrimSpace(on) == "refs/heads/"+ref && MemberBranchHas(ctx, place, dir, ref, start)
}

// MemberBranchHas reports whether the branch ref of the checkout of a member at place has commit.
// dir is a folder in it.
func MemberBranchHas(ctx context.Context, place checkout.Place, dir, ref, commit string) bool {
	return MemberCommitHas(ctx, place, dir, "refs/heads/"+ref, commit)
}

// MemberCommitHas reports whether in the checkout at place the commit of is commit or comes after
// it.
func MemberCommitHas(ctx context.Context, place checkout.Place, dir, of, commit string) bool {
	c := &memberCheckout{place: place, dir: dir}
	_, err := c.git(hostgit.FromRoot(ctx), "merge-base", "--is-ancestor", commit, of)
	return err == nil
}

// MemberVersion is the version of the repository r on system, as [WorkBranch.Version] has it
// after the pushes of a run on a machine, for the branch of the checkout of a member at place: the
// commits from the start of the run to head, with a merge as the one commit that brought the
// others in. A run with no commit has those of the branch past base, as [WorkBranch.Standing] has
// them on a machine: an earlier run or another computer made them. It is nil when there is none
// either, or no base. dir is a folder in the checkout.
func MemberVersion(ctx context.Context, place checkout.Place, dir, system string, r WorkRepository, base *BranchBase, head string) ([]Repository, error) {
	c := &memberCheckout{place: place, dir: dir}
	past := func(from string, more ...string) ([]Repository, error) {
		out, err := c.git(hostgit.FromRoot(ctx), slices.Concat([]string{"rev-list", "--reverse"}, more, []string{head, "^" + from, "--"})...)
		if err != nil {
			return nil, err
		}
		var commits []Commit
		for _, id := range strings.Fields(out) {
			commits = append(commits, Commit{Commit: id})
		}
		if len(commits) == 0 {
			return nil, nil
		}
		return withCommit(nil, system, r.Path, head, from, baseBranch(r.DefaultBranch), commits), nil
	}
	version, err := past(r.Start, "--first-parent")
	if version != nil || err != nil || base == nil {
		return version, err
	}
	return past(base.Commit)
}

// writeTree writes the files of commit into the folder of its name in trees, unless it is there.
// No filter runs, so each file has the committed bytes, as in [TargetTree]. The files of a
// submodule are not there.
//
// The agent can write the objects of the checkout, and git does not compare one with its id when
// it reads it. So the files come from a copy that hashes each object again.
func (c *memberCheckout) writeTree(ctx context.Context, commit, trees string) error {
	tree := filepath.Join(trees, commit)
	if _, err := os.Stat(tree); err == nil {
		return nil
	}
	head, err := c.git(ctx, "rev-parse", "--verify", "--quiet", "HEAD^{commit}")
	if err != nil {
		return notSwitched(err)
	}
	if err := c.fetchFiles(ctx, strings.TrimSpace(head), commit); err != nil {
		return err
	}
	files, copied := filepath.Join(c.temp, "tree"), filepath.Join(c.temp, "target")
	info := filepath.Join(c.repository, "objects", "info")
	err = errors.Join(os.Mkdir(files, 0o700), os.MkdirAll(trees, 0o700), os.MkdirAll(info, 0o700),
		os.WriteFile(filepath.Join(info, "alternates"), []byte(c.objects+"\n"), 0o600))
	if err != nil {
		return fmt.Errorf(textMemberFiles, err)
	}
	if err := reviewcopy.CopyObjects(ctx, c.repository, copied, commit); err != nil {
		return damaged(commit, err)
	}
	for _, args := range [][]string{{"read-tree", commit}, {"checkout-index", "--all"}} {
		_, err := runGit(ctx, nil, func(ctx context.Context) (*exec.Cmd, error) {
			cmd, err := hostgit.Isolated(ctx, files, args...)
			if err != nil {
				return nil, err
			}
			cmd.Env = append(cmd.Env, "GIT_DIR="+copied, "GIT_WORK_TREE="+files, "GIT_INDEX_FILE="+filepath.Join(c.temp, "index"))
			return cmd, nil
		}, args[0])
		if err != nil {
			return fmt.Errorf(textMemberFetch, gitLines(err))
		}
	}
	if err := os.Rename(files, tree); err != nil {
		return fmt.Errorf(textMemberFiles, err)
	}
	return nil
}

// damaged is the error of a commit whose objects in the checkout qory cannot use, for err.
func damaged(commit string, err error) error {
	return notSwitched(fmt.Errorf("the copy of commit %s is damaged: %v", shortCommit(commit), err))
}

// checkCommits hashes the commits that the merge bases of start and base rest on, those above them
// and themselves, or with none all commits of both: the agent can write the objects of the checkout,
// and git takes the parents and the tree of a commit as they are there. Other parents can also put a
// commit below a merge base, where git lists it no more. So the parents in the bytes that were
// hashed have to lead from start and from base to each merge base.
func (c *memberCheckout) checkCommits(ctx context.Context, start, base string, mergeBases []string) error {
	whole := *c
	whole.env = c.olderObjects()
	ids, err := c.whole()(ctx, "", slices.Concat([]string{"rev-list", start, base, "--not"}, mergeBases)...)
	if err != nil {
		return notSwitched(err)
	}
	for _, id := range mergeBases {
		ids += id + "\n"
	}
	out, err := whole.run(ctx, false, c.history.dir, c.objects, ids, "cat-file", "--batch")
	if err != nil {
		return notSwitched(err)
	}
	parents := map[string][]string{}
	for id := range strings.Lines(ids) {
		id = strings.TrimSpace(id)
		// <id> commit <size>, the commit, and a line end.
		header, rest, _ := strings.Cut(out, "\n")
		size, err := strconv.Atoi(strings.TrimPrefix(header, id+" commit "))
		if err != nil || size >= len(rest) {
			return damaged(id, errors.New(shownPath(header)))
		}
		var sum hash.Hash = sha1.New()
		if len(id) == 64 {
			sum = sha256.New()
		}
		fmt.Fprintf(sum, "commit %d\x00%s", size, rest[:size])
		if hex.EncodeToString(sum.Sum(nil)) != id {
			return damaged(id, errors.New("its bytes have another id"))
		}
		// git takes the parents right after the tree, and none further down.
		_, after, _ := strings.Cut(rest[:size], "\n")
		for line := range strings.Lines(after) {
			parent, ok := strings.CutPrefix(line, "parent ")
			if !ok {
				break
			}
			parents[id] = append(parents[id], strings.TrimSpace(parent))
		}
		out = rest[size+1:]
	}
	for _, mergeBase := range mergeBases {
		for _, tip := range []string{start, base} {
			if !leadsTo(parents, tip, mergeBase) {
				return damaged(mergeBase, errors.New("it is not below "+shortCommit(tip)))
			}
		}
	}
	return nil
}

// leadsTo reports whether parents, those of each commit, lead from the commit from to the commit
// to. It takes each commit once.
func leadsTo(parents map[string][]string, from, to string) bool {
	seen, next := map[string]bool{from: true}, []string{from}
	for len(next) > 0 {
		id := next[len(next)-1]
		next = next[:len(next)-1]
		if id == to {
			return true
		}
		for _, p := range parents[id] {
			if !seen[p] {
				seen[p], next = true, append(next, p)
			}
		}
	}
	return false
}

// filterNames are the names of filters as a text shows them, with required of the required ones
// alone.
func filterNames(filters []checkout.OffFilter, required bool) string {
	var names []string
	for _, f := range filters {
		if f.Required || !required {
			names = append(names, f.Name)
		}
	}
	return shownPath(strings.Join(names, ", "))
}

// unreadVersion is the error of a target version that is no commit id.
func unreadVersion(version string) error {
	return unreadTarget(fmt.Errorf("target_version: %s is no commit.", shownPath(version)))
}

// switchFor is [SwitchAsMember] once c is open. The files of the target version are written
// before the checkout changes.
func (c *memberCheckout) switchFor(ctx context.Context, at Target, trees string, pushes func(target string) (bool, error)) (r WorkRepository, target, note string, err error) {
	none := WorkRepository{}

	b := at.Branch
	if target = strings.ToLower(at.Version); target != "" && !CommitID(target) {
		return none, "", "", unreadVersion(at.Version)
	}
	var listed *Listed
	if b != nil {
		b.system = at.System
		if i := slices.IndexFunc(at.Listed, func(l Listed) bool { return l.Dir == "." }); i >= 0 {
			listed = &at.Listed[i]
		}
		err := errors.Join(checkBranchNames(ctx, c.read, c.repository, at.Listed), checkPlace(ctx, c.read, c.repository, b.Place, at.Listed), checkGrouped(at.Listed))
		if err != nil {
			return none, "", "", unreadTarget(err)
		}
	}

	heads, defaultBranch, err := c.connect(ctx, at.System, at.Path)
	if err != nil {
		return none, "", "", err
	}
	target = cmp.Or(target, heads[defaultBranch])
	r = WorkRepository{Path: at.Path, Dir: ".", Commit: target, DefaultBranch: defaultBranch}
	if b == nil {
		if err := c.fetch(ctx, target); err != nil {
			return none, "", "", err
		}
		if err := c.writeTree(ctx, target, trees); err != nil {
			return none, "", "", err
		}
		if _, err := pushes(target); err != nil {
			return none, "", "", err
		}
		r.Start = target
		return r, target, "", c.detach(ctx, target)
	}
	if b.Place != "" {
		if err := protectedBranch(placeWhat, b.Place, defaultBranch, nil); err != nil {
			return none, "", "", unreadTarget(err)
		}
	}

	head := heads[b.Ref]
	if listed != nil {
		r = listedRepository(*listed, target, defaultBranch, head)
	}
	start, merges, base, err := c.startAndBase(ctx, b, r, target, heads)
	if err != nil {
		return none, "", "", err
	}
	b.Base = base
	if err := c.checkQory(ctx, b, target, start, cmp.Or(BaseOf(r), defaultBranch)); err != nil {
		return none, "", "", err
	}
	if err := c.writeTree(ctx, target, trees); err != nil {
		return none, "", "", err
	}
	goesOn, err := pushes(target)
	if err != nil {
		return none, "", "", err
	}
	newest := func() (string, error) { return c.newestBase(ctx, r, heads, merges) }
	mine, err := c.switchTo(ctx, b.Ref, start, head, c.cancelled(ctx, at, r), newest, func(mine memberCommits) (bool, error) {
		if mine.below != start {
			if b.Base, err = c.base(ctx, mine.below, mine.merges); err != nil {
				return false, err
			}
			if err := c.checkQory(ctx, b, target, mine.below, cmp.Or(BaseOf(r), defaultBranch)); err != nil {
				return false, err
			}
		}
		return goesOn, nil
	})
	if err != nil {
		return none, "", "", err
	}
	r.New = r.Grouped && head == ""
	r.Commit, r.Start = start, start
	if mine.commit != "" {
		if b.Base, note, err = c.goOn(ctx, &r, mine, head); err != nil {
			return none, "", "", err
		}
	}
	b.Repositories = []WorkRepository{r}
	return r, target, note, nil
}

// startAndBase is where the branch of r, a repository of b, starts, see [memberCheckout.start], and
// its base, see [memberCheckout.base], nil for none. target is the target version, and heads are
// the branches at the server. merges is the commit of the branch that it merges.
func (c *memberCheckout) startAndBase(ctx context.Context, b *WorkBranch, r WorkRepository, target string, heads map[string]string) (start, merges string, base *BranchBase, err error) {
	merges = target
	if of := BaseOf(r); r.Listed && of != "" && of != r.DefaultBranch {
		merges = cmp.Or(heads[of], target)
	}
	start, err = c.start(ctx, b, r, target, heads[b.RefOf(r)], merges)
	if err != nil || r.NoBase {
		return start, merges, nil, err
	}
	base, err = c.base(ctx, start, merges)
	return start, merges, base, err
}

// newestBase fetches the head at the server of the branch that r merges, and returns it: qory can have
// merged one after the target version into commits that no push had. It is merges for no such branch.
func (c *memberCheckout) newestBase(ctx context.Context, r WorkRepository, heads map[string]string, merges string) (string, error) {
	head := heads[cmp.Or(BaseOf(r), r.DefaultBranch)]
	if head == "" || head == merges {
		return merges, nil
	}
	return head, c.fetch(ctx, head)
}

// memberCommits are commits of the member that only the checkout has: commit is the last one, ""
// for none, and below the commit under them, which the server has. merges is the commit of
// [memberCheckout.newestBase].
type memberCommits struct{ commit, below, merges string }

// goOn has r go on with mine, on the branch with head at the server. base is where the branch meets
// the one that it merges, nil for none, and note names the commits.
func (c *memberCheckout) goOn(ctx context.Context, r *WorkRepository, mine memberCommits, head string) (base *BranchBase, note string, err error) {
	r.Commit, r.Start = mine.commit, mine.below
	if !r.NoBase {
		if c.shallow {
			c.history = &history{read: c.whole(), dir: c.history.dir}
		}
		if base, err = c.base(ctx, mine.commit, mine.merges); err != nil {
			return nil, "", err
		}
	}
	commits, err := c.commits(ctx, mine.commit, mine.below, head, mine.merges)
	if err != nil {
		return nil, "", notSwitched(err)
	}
	if len(commits) > 0 {
		note = fmt.Sprintf(textMemberGoesOn, shownLines(commits))
	}
	return base, note, nil
}

// unreadTarget is err, the cause for which qory cannot use what Qory Apiary sent of the target,
// as the error of an answer that it cannot read: neither the member nor an admin can fix it. A
// run on a machine has some of these errors too, with an admin in the fix.
func unreadTarget(err error) error {
	cause := strings.ReplaceAll(err.Error(), "qory run: Ask the instance admin of Qory Apiary to fix ", "")
	return &member.UnreadError{Status: http.StatusOK, Err: errors.New(cause)}
}

// forMember is err, one that a run on a machine has too, as the member reads it.
func forMember(err error) error { return errors.New(strings.TrimPrefix(err.Error(), "qory run: ")) }

// takeError is an error of a member's checkout as the member reads it at a take. cause is the
// error alone, for another reader.
type takeError struct {
	text  string
	cause error
}

func (e *takeError) Error() string { return e.text }

func (e *takeError) Unwrap() error { return e.cause }

// memberCheckout is the checkout of a member, with the repository that fetches for it.
type memberCheckout struct {
	// dir is the folder that the member works in, inside the working tree. Git keeps the
	// folder it runs in, also when the branch does not have it.
	dir   string
	place checkout.Place
	// from is the remote that c fetches from.
	from MemberRemote
	// temp has the repositories that fetch, and is removed at the end.
	temp string
	// repository is a repository with no configuration of the checkout, the refs of the
	// checkout and its folder of objects.
	repository, objects string
	// remote are the options for the remote of repository, "origin".
	remote []string
	// history has the commits that the server has: repository, or for a shallow checkout,
	// where commits have no parents, a repository with the commits alone.
	history *history
	// shallow and partial are how the member made the clone: without the older commits, and
	// without the content of files that were never checked out.
	shallow, partial bool
	// env are more variables of the gits that run runs.
	env []string
}

// openMemberCheckout is the [memberCheckout] of place.
func openMemberCheckout(ctx context.Context, place checkout.Place, from MemberRemote, dir, cache string) (*memberCheckout, error) {
	c := &memberCheckout{place: place, from: from, dir: dir}
	out, err := c.git(ctx, "rev-parse", "--path-format=absolute", "--git-path", "objects", "--git-path", "shallow")
	if err != nil {
		return nil, notSwitched(err)
	}
	objects, shallow, _ := strings.Cut(strings.TrimSuffix(out, "\n"), "\n")
	c.objects = objects
	if out, err := c.git(ctx, "config", "--get-regexp", `^remote\..*\.(promisor|partialclonefilter)$`); err == nil {
		c.partial = true
		for line := range strings.Lines(out) {
			if _, value, _ := strings.Cut(strings.TrimSpace(line), " "); strings.HasPrefix(value, "tree:") {
				return nil, notSwitched(fmt.Errorf("the clone was made with --filter=%s", shownPath(value)))
			}
		}
	}
	refs, err := c.git(ctx, "for-each-ref", "--format=%(objectname) %(refname)", "refs/heads", "refs/remotes", "refs/tags")
	if err != nil {
		return nil, notSwitched(err)
	}

	if c.temp, err = os.MkdirTemp(cache, "fetch-"); err != nil {
		return nil, noFiles(err)
	}
	c.repository = filepath.Join(c.temp, "repository")
	c.history = &history{read: c.read, dir: c.repository}
	if _, err := c.read(ctx, c.repository, "init", "--quiet", "--bare", "--template="); err != nil {
		c.close()
		return nil, notSwitched(err)
	}
	// The refs are in one file: as files of their own, two that differ only in capitals would be
	// one on a disk that does not tell them apart.
	files := map[string][]byte{"packed-refs": []byte(refs)}
	if b, err := os.ReadFile(shallow); err == nil {
		c.shallow = true
		files["shallow"] = b
	}
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(c.repository, name), content, 0o600); err != nil {
			c.close()
			return nil, noFiles(err)
		}
	}
	return c, nil
}

func (c *memberCheckout) close() { os.RemoveAll(c.temp) }

// noFiles is the error of a file of qory that cannot be written.
func noFiles(err error) error { return &takeError{fmt.Errorf(textMemberFiles, err).Error(), err} }

// git runs a git in the checkout. It reaches no remote and no program that the checkout names.
func (c *memberCheckout) git(ctx context.Context, args ...string) (string, error) {
	return c.gitWith("")(ctx, c.dir, args...)
}

// gitWith is the [gitRunner] of [memberCheckout.git], with input and env.
func (c *memberCheckout) gitWith(input string, env ...string) gitRunner {
	return func(ctx context.Context, dir string, args ...string) (string, error) {
		return runGit(ctx, nil, func(ctx context.Context) (*exec.Cmd, error) {
			cmd, err := c.command(ctx, dir, env, args...)
			if err == nil {
				cmd.Stdin = strings.NewReader(input)
			}
			return cmd, err
		}, args[0])
	}
}

// command is a git of [memberCheckout.git] in dir, with env. git deletes no folder that it starts
// in, so one in a sub-folder starts there: the shell of the person can be in it. It is the program
// itself, since a shim would read the files there, see [hostgit.FromRoot].
func (c *memberCheckout) command(ctx context.Context, dir string, env []string, args ...string) (*exec.Cmd, error) {
	none, _, err := c.place.NoPrograms()
	if err != nil {
		return nil, err
	}
	cmd, err := hostgit.Command(ctx, dir, args...)
	if err != nil {
		return nil, err
	}
	cmd.Env = slices.Concat(cmd.Env, none, noPrompt, env)
	if dir != c.place.Root {
		find, err := hostgit.Command(hostgit.FromRoot(ctx), string(filepath.Separator), "--exec-path")
		if err != nil {
			return nil, err
		}
		programs, err := find.Output()
		if err != nil {
			return nil, err
		}
		cmd.Path, cmd.Dir = filepath.Join(strings.TrimSpace(string(programs)), "git"), dir
	}
	return cmd, nil
}

// read is the [gitRunner] of a git in repository, or in the one of history, that reaches no
// remote.
func (c *memberCheckout) read(ctx context.Context, repository string, args ...string) (string, error) {
	objects := ""
	if repository == c.repository {
		objects = c.objects
	}
	return c.run(ctx, false, repository, objects, "", args...)
}

// run runs a git in repository, whose objects are in the folder objects, "" for its own, with
// input. With remote it has the member's sign-in.
func (c *memberCheckout) run(ctx context.Context, remote bool, repository, objects, input string, args ...string) (string, error) {
	return runGit(ctx, nil, func(ctx context.Context) (*exec.Cmd, error) {
		// A clean-up of git in repository would remove the objects of the checkout that no ref
		// in repository has.
		args := slices.Concat(hostgit.NoFetch(), c.remote, args)
		var cmd *exec.Cmd
		var err error
		if remote {
			if cmd, err = memberGit(ctx, c.temp, args); err == nil && c.from.sshCommand != "" && os.Getenv("GIT_SSH_COMMAND") == "" {
				cmd.Env = append(cmd.Env, "GIT_SSH_COMMAND="+c.from.sshCommand)
			}
		} else {
			cmd, err = hostgit.Unchecked(ctx, c.temp, hostgit.Base(ctx), args...)
		}
		if err != nil {
			return nil, err
		}
		cmd.Env = append(cmd.Env, "GIT_DIR="+repository, "GIT_DEFAULT_REF_FORMAT=files")
		if objects != "" {
			cmd.Env = append(cmd.Env, "GIT_OBJECT_DIRECTORY="+objects)
		}
		cmd.Env = append(cmd.Env, c.env...)
		cmd.Stdin = strings.NewReader(input)
		return cmd, nil
	}, args[0])
}

// connect finds out how the member's git reaches the repository path on system, and returns the
// head of each of its branches, and its default branch. The address of the checkout's remote
// comes first, and then the other of https and ssh.
func (c *memberCheckout) connect(ctx context.Context, system, path string) (heads map[string]string, base string, err error) {
	urls := []string{c.from.address, sshURL(system, path)}
	if c.from.ssh {
		urls[1] = repoURL(system, path)
	}
	var out string
	url, err := asMember(ctx, urls, memberHTTPS, func(ctx context.Context, url string) (err error) {
		out, err = c.run(ctx, true, c.repository, c.objects, "", "ls-remote", "--symref", "--", url, "HEAD", "refs/heads/*")
		return err
	})
	switch {
	case errors.Is(err, ErrCloneTime):
		return nil, "", &takeError{fmt.Sprintf(textMemberSlow, shownPath(system), shownPath(path)), err}
	case err != nil:
		return nil, "", &takeError{fmt.Sprintf(textMemberSignIn, shownPath(system), shownPath(path), integration.Printable(exports.HideURLError(err).Error())), err}
	}
	c.remote = []string{"-c", "remote.origin.url=" + url}
	if c.partial {
		c.remote = append(c.remote, "-c", "remote.origin.promisor=true", "-c", "remote.origin.partialclonefilter=blob:none")
	}
	heads = map[string]string{}
	for line := range strings.Lines(out) {
		if id, ref, ok := strings.Cut(strings.TrimSpace(line), "\t"); ok && CommitID(id) {
			if name, ok := strings.CutPrefix(ref, "refs/heads/"); ok {
				heads[name] = id
			}
		}
	}
	return heads, defaultBranch(out), nil
}

// fetch fetches the commits wanted that the checkout does not have into its objects, each by its
// id. An id can be "", for none, or there twice.
func (c *memberCheckout) fetch(ctx context.Context, wanted ...string) error {
	slices.Sort(wanted)
	wanted = slices.DeleteFunc(slices.Compact(wanted), func(id string) bool { return id == "" })
	var ids []string
	for _, id := range wanted {
		if _, err := c.read(ctx, c.repository, "cat-file", "-e", id+"^{commit}"); err != nil {
			ids = append(ids, id)
		}
	}
	if len(ids) > 0 {
		var filter []string
		if c.partial {
			filter = []string{"--filter=blob:none"}
		}
		if err := c.fetchInto(ctx, c.repository, c.objects, "", slices.Concat(filter, []string{"origin"}, ids)); err != nil {
			return err
		}
	}
	if !c.shallow {
		return nil
	}
	c.history = &history{read: c.read, dir: filepath.Join(c.temp, "history")}
	if _, err := c.read(ctx, c.history.dir, "init", "--quiet", "--bare", "--template="); err != nil {
		return notSwitched(err)
	}
	return c.fetchInto(ctx, c.history.dir, "", "", append([]string{"--filter=tree:0", "origin"}, wanted...))
}

// fetchInto is a git fetch with args and input in repository, see [memberCheckout.run].
func (c *memberCheckout) fetchInto(ctx context.Context, repository, objects, input string, args []string) error {
	ctx, cancel := context.WithTimeout(ctx, memberSSH)
	defer cancel()
	args = slices.Concat([]string{"fetch", "--quiet", "--no-tags", "--no-write-fetch-head", "--no-write-commit-graph"}, args)
	_, err := c.run(ctx, true, repository, objects, input, args...)
	var ge *gitError
	if errors.As(err, &ge) && proxygit.NotOurRef.MatchString(ge.output) {
		return notSwitched(err)
	}
	if err != nil {
		return &takeError{fmt.Sprintf(textMemberFetch, integration.Printable(exports.HideURLError(err).Error())), err}
	}
	return nil
}

// start fetches what the branch of r, a repository of b, can start from, and returns the
// commit that it starts at, by the rules of [WorkBranch.startOf] and [fetchListed]. target is
// the target version, head the head of the branch at the server, "" for none, and base that of
// the branch that it merges, by the name of [BaseOf].
//
// A branch that is at the server starts at head, which has the commit of those rules and what
// people pushed since. A head of a cancelled run does not count, as in [checkHead].
func (c *memberCheckout) start(ctx context.Context, b *WorkBranch, r WorkRepository, target, head, base string) (string, error) {
	ref, commit, pushed := b.RefOf(r), "", ""
	switch {
	case !r.Listed:
		commit, pushed = b.CommitOf(b.system, r.Path), b.placeHead(r.Path, b.Collection, b.Place)
		if b.Approved && commit == "" {
			pushed = ""
		}
	case r.Grouped:
		pushed = b.placeHead(r.Path, r.Collection, r.Ref)
	case head == "":
		return "", notSwitched(fmt.Errorf("the branch %s is gone at the server", shownPath(ref)))
	}
	if err := c.fetch(ctx, target, base, commit, pushed, head); err != nil {
		return "", err
	}

	recorded := cmp.Or(commit, pushed)
	if commit != "" && pushed != "" {
		above, err := c.history.descends(ctx, commit, pushed)
		if err != nil {
			return "", notSwitched(err)
		}
		if above {
			recorded = pushed
		}
	}
	switch {
	case head == "" && recorded == "":
		if r.Grouped {
			return base, nil
		}
		return target, nil
	case head != "" && !r.Listed && b.cancelledHead(b.system, r.Path, head):
		return cmp.Or(recorded, target), nil
	case recorded == "":
		return head, nil
	}
	there := false
	if head != "" {
		var err error
		if there, err = c.history.descends(ctx, recorded, head); err != nil {
			return "", notSwitched(err)
		}
	}
	if !there {
		return "", notSwitched(fmt.Errorf("commit %s of the branch %s is gone at the server", shortCommit(recorded), shownPath(ref)))
	}
	return head, nil
}

// base is the [BranchBase] of a branch at start that merges the commit base: nil for no one
// merge base, and when git cannot read it, as in [WorkBranch.setBase]. The checks of a push take
// the changes since it, so commits that are not those of their ids are an error, also when git finds
// no one merge base or fails: what it makes of such commits differs with its version.
func (c *memberCheckout) base(ctx context.Context, start, base string) (*BranchBase, error) {
	bases, err := c.history.mergeBases(ctx, start, base)
	// The history of a shallow checkout came from the server just now, but [memberCheckout.whole]
	// reads the objects of the checkout too.
	if err := c.checkCommits(ctx, start, base, bases); err != nil {
		return nil, err
	}
	if err != nil || len(bases) != 1 {
		return nil, nil
	}
	tree, err := c.history.read(ctx, c.history.dir, "rev-list", "--no-commit-header", "--max-count=1", "--format=%T", bases[0])
	if err != nil {
		return nil, nil
	}
	return &BranchBase{Commit: bases[0], Tree: strings.TrimSpace(tree)}, nil
}

// checkQory is the error of a branch whose .qory at start is not the one of target, as in
// [WorkBranch.checkQory]: qory reads the harness from the one, and its own files lie in the
// other. merges is the branch that it merges.
func (c *memberCheckout) checkQory(ctx context.Context, b *WorkBranch, target, start, merges string) error {
	same, err := sameQory(ctx, c.read, c.repository, target, start)
	if err != nil {
		return notSwitched(forMember(err))
	}
	if same {
		return nil
	}
	return notSwitched(fmt.Errorf("the branch %s at the server has another .qory than %s", shownPath(b.Ref), shownPath(merges)))
}

// switchTo switches the checkout to the branch ref at start. head is its head at the server,
// "" for none, cancelled the commits of cancelled runs on it, and newest is
// [memberCheckout.newestBase]. A branch with commits of the member on top stays at the last of them,
// mine, when goesOn reports true for them.
func (c *memberCheckout) switchTo(ctx context.Context, ref, start, head string, cancelled []string, newest func() (string, error), goesOn func(mine memberCommits) (bool, error)) (mine memberCommits, err error) {
	none := memberCommits{}
	at, on, err := c.checkHead(ctx, start, head)
	if err != nil {
		return none, err
	}
	full := "refs/heads/" + ref
	out, err := c.git(ctx, "for-each-ref", "--format=%(refname) %(objectname) %(worktreepath)", full)
	if err != nil {
		return none, notSwitched(err)
	}
	has, worktree := "", ""
	if name, rest, _ := strings.Cut(strings.TrimSuffix(out, "\n"), " "); name == full {
		has, worktree, _ = strings.Cut(rest, " ")
	}
	if worktree != "" && on != full {
		return none, fmt.Errorf(textMemberElsewhere, shownPath(ref), shownPath(worktree))
	}
	back := false
	if has != "" {
		all := &history{read: c.read, dir: c.repository}
		forward, err := all.descends(ctx, has, start)
		tip := has
		if err == nil && !forward {
			// The merges that qory made and did not push are not the member's.
			if tip, err = c.beforeMerges(ctx, has); err == nil {
				back, err = all.descends(ctx, tip, start)
			}
		}
		if err != nil {
			return none, notSwitched(err)
		}
		merges := ""
		if !forward && !back {
			if merges, err = newest(); err != nil {
				return none, err
			}
			if mine, err = c.ahead(ctx, all, has, start, head, cancelled); err != nil {
				return none, notSwitched(err)
			}
			if mine.commit != "" {
				mine.merges = merges
				on, err := goesOn(mine)
				if err != nil {
					return none, err
				}
				if !on {
					mine = none
				}
			}
		}
		if !forward && !back && mine.commit == "" {
			text := textMemberOwn
			without := append([]string{start, head}, cancelled...)
			commits, err := c.commits(ctx, tip, without...)
			if err == nil && len(commits) == 0 {
				text, without = textMemberCancelled, []string{start}
				commits, err = c.commits(ctx, tip, without...)
			}
			// Those of the base are not the member's, unless the base has the whole branch.
			if mine, err := c.commits(ctx, tip, append(without, merges)...); err == nil && len(mine) > 0 {
				commits = mine
			}
			if err != nil {
				return none, notSwitched(err)
			}
			return none, fmt.Errorf(text, shownPath(ref), shownLines(commits))
		}
	}
	if err := c.fetchFiles(ctx, at, has, start); err != nil {
		return none, err
	}

	// A git that is stopped half-way leaves half of the files.
	ctx = context.WithoutCancel(ctx)
	switch {
	case has == "":
		_, err = c.git(ctx, "switch", "--quiet", "--no-guess", "--no-overwrite-ignore", "--no-track", "-c", ref, start)
	case back:
		_, err = c.git(ctx, "switch", "--quiet", "--no-guess", "--no-overwrite-ignore", "--no-track", "-C", ref, start)
	case on != full:
		_, err = c.git(ctx, "switch", "--quiet", "--no-guess", "--no-overwrite-ignore", ref)
	}
	if err == nil && has != "" && has != start && !back && mine.commit == "" {
		err = c.forward(ctx, ref, start)
	}
	if err != nil {
		return none, c.stopped(ctx, err)
	}
	if head != "" {
		c.follow(ctx, ref, head, has == "")
	}
	return mine, nil
}

// ahead are the commits of the member on the branch at has, when it has all that the server has of
// it. The rest is as in [memberCheckout.switchTo]. A branch that the server does not have can be
// behind its base: the merge of the base comes later. There is none with a cancelled commit.
func (c *memberCheckout) ahead(ctx context.Context, all *history, has, start, head string, cancelled []string) (mine memberCommits, err error) {
	below := start
	if head == "" {
		bases, err := all.mergeBases(ctx, has, start)
		if err != nil || len(bases) != 1 {
			return mine, err
		}
		below = bases[0]
	}
	above, err := all.descends(ctx, below, has)
	if err != nil || !above {
		return mine, err
	}
	commits, err := c.commits(ctx, has, below)
	if err != nil {
		return mine, err
	}
	kept, err := c.commits(ctx, has, append([]string{below, head}, cancelled...)...)
	if err != nil || len(kept) != len(commits) {
		return mine, err
	}
	return memberCommits{commit: has, below: below}, nil
}

// cancelled are the commits of [WorkBranch.Cancelled] at the place of r, a repository of at, that the
// checkout has.
func (c *memberCheckout) cancelled(ctx context.Context, at Target, r WorkRepository) (commits []string) {
	collection, writePath := at.Branch.PlaceOf(r)
	for _, l := range at.Branch.Cancelled {
		if onPlace(l, at.System, r.Path, collection, writePath) && c.has(ctx, l.Commit) {
			commits = append(commits, l.Commit)
		}
	}
	return commits
}

// MemberMergeAlone reports whether in the checkout at place the commit head is a merge that
// [MergeAsMember] made, and all below it but such merges is in the commit pushed. dir is a folder in
// the checkout.
func MemberMergeAlone(ctx context.Context, place checkout.Place, dir, head, pushed string) bool {
	if MemberCommitHas(ctx, place, dir, pushed, head) {
		return false
	}
	c := &memberCheckout{place: place, dir: dir}
	below, err := c.beforeMerges(hostgit.FromRoot(ctx), head)
	return err == nil && MemberCommitHas(ctx, place, dir, pushed, below)
}

// beforeMerges is the commit below the merges at the end of the commits of tip that
// [memberCheckout.merge] made. One that a person amended has their committer: it is theirs.
func (c *memberCheckout) beforeMerges(ctx context.Context, tip string) (string, error) {
	for {
		out, err := c.git(ctx, "rev-list", "--no-commit-header", "--max-count=1", "--format=%P%n%ae%n%ce%n%s", tip)
		if err != nil {
			return "", err
		}
		lines := strings.SplitN(strings.TrimSuffix(out, "\n"), "\n", 4)
		parents := strings.Fields(lines[0])
		if len(lines) != 4 || len(parents) != 2 || lines[1] != commitEmail || lines[2] != commitEmail || !strings.HasPrefix(lines[3], memberMergeSubject) {
			return tip, nil
		}
		tip = parents[0]
	}
}

// forward moves the branch ref, which is checked out, forward to commit. The branch moves only
// when it is still below commit, and with no check of a signature, which would start the
// program that the checkout names for it.
func (c *memberCheckout) forward(ctx context.Context, ref, commit string) error {
	_, err := c.git(context.WithoutCancel(ctx), "-c", "branch."+ref+".mergeOptions=", "merge", "--quiet", "--ff-only", "--no-overwrite-ignore",
		"--no-verify-signatures", "--no-autostash", "--no-stat", commit)
	return err
}

// follow records head as the head of the branch ref at the server, and with first that the
// branch follows it. That is an aid for the member, so an error there, such as an old ref in the
// way, stops nothing.
func (c *memberCheckout) follow(ctx context.Context, ref, head string, first bool) {
	_, _ = c.git(ctx, "update-ref", "refs/remotes/"+c.from.Name+"/"+ref, head)
	if first {
		_, _ = c.git(ctx, "config", "branch."+ref+".remote", c.from.Name)
		_, _ = c.git(ctx, "config", "branch."+ref+".merge", "refs/heads/"+ref)
	}
}

// detach checks out commit, on no branch, unless HEAD is there.
func (c *memberCheckout) detach(ctx context.Context, commit string) error {
	at, _, err := c.checkHead(ctx, commit)
	if err != nil || at == commit {
		return err
	}
	if err := c.fetchFiles(ctx, at, commit); err != nil {
		return err
	}
	if _, err := c.git(context.WithoutCancel(ctx), "switch", "--quiet", "--no-overwrite-ignore", "--detach", commit); err != nil {
		return c.stopped(ctx, err)
	}
	return nil
}

// checkHead is the commit at HEAD of the checkout and the branch that it is on, "" for none.
// It is an error when HEAD is on no branch and has commits that neither a ref nor one of known
// has: a switch would leave them behind.
func (c *memberCheckout) checkHead(ctx context.Context, known ...string) (at, on string, err error) {
	out, err := c.git(ctx, "rev-parse", "--verify", "--quiet", "HEAD^{commit}")
	at = strings.TrimSpace(out)
	if err != nil {
		// A branch with no commit yet.
		return "", "", nil
	}
	if out, err := c.git(ctx, "symbolic-ref", "--quiet", "HEAD"); err == nil {
		return at, strings.TrimSpace(out), nil
	}
	commits, err := c.commits(ctx, at, append([]string{"--branches", "--remotes", "--tags"}, known...)...)
	if err != nil {
		return "", "", notSwitched(err)
	}
	if len(commits) > 0 {
		return "", "", fmt.Errorf(textMemberDetached, shownLines(commits))
	}
	return at, "", nil
}

// commits is a line for each commit that tip has and none of without, newest first.
func (c *memberCheckout) commits(ctx context.Context, tip string, without ...string) ([]string, error) {
	args := []string{"rev-list", "--no-commit-header", "--format=%h %s", tip, "--not"}
	for _, w := range without {
		if w != "" {
			args = append(args, w)
		}
	}
	out, err := c.read(ctx, c.repository, args...)
	return strings.FieldsFunc(out, func(r rune) bool { return r == '\n' }), err
}

// fetchFiles fetches the content of the files that differ between the commit from and each of
// commits into a partial clone. In the checkout, git would fetch them with its configuration.
func (c *memberCheckout) fetchFiles(ctx context.Context, from string, commits ...string) error {
	if !c.partial || from == "" {
		return nil
	}
	var ids strings.Builder
	for _, commit := range commits {
		if commit == "" {
			continue
		}
		out, err := c.read(ctx, c.repository, "diff-tree", "-r", "--raw", "--no-renames", "--diff-filter=d", from, commit)
		if err != nil {
			return notSwitched(err)
		}
		for line := range strings.Lines(out) {
			// :<mode> <mode> <id> <id> <status>, then the path. A submodule has no content here.
			if fields := strings.Fields(line); len(fields) > 4 && fields[1] != "160000" {
				ids.WriteString(fields[3] + "\n")
			}
		}
	}
	if ids.Len() == 0 {
		return nil
	}
	// The server would leave out what a commit that the clone has reaches, and the clone can lack
	// that content.
	files := *c
	files.remote = append(slices.Clone(c.remote), "-c", "fetch.negotiationAlgorithm=noop")
	return files.fetchInto(ctx, c.repository, c.objects, ids.String(), []string{"--filter=blob:none", "--stdin", "origin"})
}

// notSwitched is the error of a checkout that a take cannot use, with the cause or git's lines in
// err.
func notSwitched(err error) error {
	return &takeError{fmt.Sprintf(textMemberSwitch, gitLines(err)), err}
}

// stopped is the error of a git that writes the files of the checkout. One that a filter of the
// member ended, or that was killed, leaves some of the new files: the checkout had no changes
// before, so all of them are git's. The member's drafts in .qory stay out of the stash. Where git
// ignores the folder they do so without a pathspec, and with one git stash ends in an error.
func (c *memberCheckout) stopped(ctx context.Context, err error) error {
	files, _, statusErr := c.place.Uncommitted()
	if statusErr != nil || len(files) == 0 {
		return notSwitched(err)
	}
	fix := "git stash -u"
	if drafts, _ := c.git(context.WithoutCancel(ctx), "--no-optional-locks", "status", "--porcelain", "--ignore-submodules=dirty", "--", ":/"+checkout.Dir); drafts != "" {
		fix += " -- ':!/" + checkout.Dir + "'"
	}
	return fmt.Errorf(textMemberHalf, fix, gitLines(err))
}

// gitLines are the lines that the git of err wrote, as an error shows them.
func gitLines(err error) string {
	text := err.Error()
	if ge := (*gitError)(nil); errors.As(err, &ge) && ge.output != "" {
		text = ge.output
	}
	return shownLines(strings.FieldsFunc(exports.HideURLs(text), func(r rune) bool { return r == '\n' }))
}

// shownLines is at most [shownLinesLimit] of lines as an error shows them.
func shownLines(lines []string) string { return shownWithin(lines, shownLinesLimit) }

// shownWithin is at most limit of lines as an error shows them, each masked before it is cut.
func shownWithin(lines []string, limit int) string {
	var shown []string
	for _, line := range lines[:min(len(lines), limit)] {
		shown = append(shown, "  "+integration.Printable(exports.Value(secretmask.Default().Replace(strings.TrimSpace(line)), false)))
	}
	if more := len(lines) - len(shown); more > 0 {
		shown = append(shown, fmt.Sprintf(textMemberMore, more))
	}
	return strings.Join(shown, "\n")
}

// CloneHead is the commit at HEAD of the clone dir, which [CloneAsMember] made in a folder that
// the agent cannot write.
func CloneHead(ctx context.Context, dir string) (string, error) {
	out, err := runGit(ctx, nil, func(ctx context.Context) (*exec.Cmd, error) {
		return hostgit.Isolated(ctx, dir, "rev-parse", "--verify", "HEAD^{commit}")
	}, "rev-parse")
	return strings.TrimSpace(out), err
}
