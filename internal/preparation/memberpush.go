package preparation

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/qoryai/qory/internal/checkout"
	"github.com/qoryai/qory/internal/exports"
	"github.com/qoryai/qory/internal/hostgit"
	"github.com/qoryai/qory/internal/runapi"
)

// ErrMemberBranch is a checkout that is not on the branch of the work item.
var ErrMemberBranch = errors.New("the checkout is on another branch")

// ErrMemberMoved is a checkout, or a branch at the server, with another commit than the one of the
// checks before the push.
var ErrMemberMoved = errors.New("the branch has another commit")

// MemberBehindError is a branch that has commits at the server which conflict with those of the
// checkout. Head is its head there.
type MemberBehindError struct{ Head string }

func (e *MemberBehindError) Error() string { return "the branch has other commits at the server" }

// MemberConflictError is an open merge with conflict markers left in Files.
type MemberConflictError struct{ Files []string }

func (e *MemberConflictError) Error() string { return "the merge still has conflicts" }

// MemberChangesError is a checkout with changes in Files that no commit has.
type MemberChangesError struct{ Files []string }

func (e *MemberChangesError) Error() string { return "the checkout has changes" }

// MemberLostError is a branch without Commit, the newest commit that the session started with and
// that the server or the base branch has.
type MemberLostError struct{ Commit string }

func (e *MemberLostError) Error() string { return "the branch lost a commit of the server" }

// MemberGitError is a git for a member's checkout that failed. Lines are what it wrote, each
// line indented.
type MemberGitError struct{ Lines string }

func (e *MemberGitError) Error() string { return e.Lines }

// gitWroteLimit is the most lines that a [MemberGitError] has: a server explains a push that it
// refuses in many lines.
const gitWroteLimit = 20

// gitWrote is err, the error of a git, as a [*MemberGitError].
func gitWrote(err error) error {
	if take := (*takeError)(nil); errors.As(err, &take) {
		err = take.cause
	}
	text := err.Error()
	if ge := (*gitError)(nil); errors.As(err, &ge) && ge.output != "" {
		text = ge.output
	}
	lines := slices.DeleteFunc(strings.Split(exports.HideURLs(text), "\n"), func(line string) bool {
		return strings.TrimSpace(strings.TrimPrefix(line, "remote:")) == ""
	})
	return &MemberGitError{shownWithin(lines, gitWroteLimit)}
}

// MemberMerge is a merge with conflicts that qory opened in a member's checkout: Base is the
// commit that it merges, Start the merge-start commit, as [WorkBranch.MergeStart], and Paths the
// files in conflict, each ended by NUL. The zero value is none.
type MemberMerge struct{ Base, Start, Paths string }

// CommitAsMember commits what is left in the checkout of a member at place, on branch, with
// message, by the rules and the author of [commitLeft]: .qory, qory's links and a repository in
// the repository stay out. A merge in progress is committed as a merge, and merge is the one
// that [OpenMergeAsMember] opened, whose .qory its commit has. While that one still has a
// conflict, see [unfinished], it stays open and the error is a [*MemberConflictError]. With
// nothing to commit it does nothing. No program starts that the checkout names, and a filter that
// it requires is an error, as in [SwitchAsMember].
func CommitAsMember(ctx context.Context, place checkout.Place, branch string, merge MemberMerge, message string) error {
	ctx = hostgit.FromRoot(ctx)
	if err := noRequiredFilter(place, textMemberCommit); err != nil {
		return err
	}
	c := &memberCheckout{place: place, dir: place.Root}
	if err := c.on(ctx, branch); err != nil {
		return err
	}
	err := c.commitLeft(context.WithoutCancel(ctx), merge, message)
	if err != nil && !errors.As(err, new(*MemberConflictError)) {
		return gitWrote(err)
	}
	return err
}

// on is [ErrMemberBranch] when the checkout is not on branch.
func (c *memberCheckout) on(ctx context.Context, branch string) error {
	if out, err := c.git(ctx, "symbolic-ref", "--quiet", "HEAD"); err != nil || strings.TrimSpace(out) != "refs/heads/"+branch {
		return ErrMemberBranch
	}
	return nil
}

func (c *memberCheckout) commitLeft(ctx context.Context, merge MemberMerge, message string) error {
	git, dir := c.gitWith(""), c.dir
	merging, err := mergeHeadOf(c.place.GitDir)
	if err != nil {
		return err
	}
	from := "HEAD"
	if merging != "" {
		from = ""
		if merging == merge.Base {
			from = merge.Start
		}
	}
	if from != "" {
		if _, err := git(ctx, dir, "reset", "--quiet", from, "--", checkout.Dir); err != nil {
			return err
		}
	}
	changed, err := changedEntries(ctx, git, dir)
	if err != nil {
		return err
	}
	var paths []string
	for _, entry := range changed {
		// A staged deletion is in the index as it is to be, and git add fails on its path.
		if strings.HasPrefix(entry, "D  ") {
			continue
		}
		path := entry[3:]
		out, err := leftOut(dir, path, nil)
		if err != nil {
			return err
		}
		if !out {
			paths = append(paths, path)
		}
	}
	if len(paths) > 0 {
		// The gitlinks that the add makes are repositories in the repository.
		nested, err := hostgit.AddAll(ctx, c.command, dir, nil, paths)
		if ae := (*hostgit.AddError)(nil); errors.As(err, &ae) {
			return &gitError{line: ae.Error(), exit: -1, output: ae.Stderr}
		}
		if err != nil {
			return err
		}
		if len(nested) > 0 {
			if _, err := c.gitWith(pathspecs(nested))(ctx, dir, "reset", "--quiet", "--pathspec-from-file=-", "--pathspec-file-nul"); err != nil {
				return err
			}
		}
	}
	if merging != "" && merging == merge.Base {
		if err := c.checkFinished(ctx, merge); err != nil {
			return err
		}
	}
	commit := func(ctx context.Context, dir string, args ...string) (string, error) {
		return c.gitWith("", identity...)(ctx, dir, slices.Concat(noMaintenance, args)...)
	}
	if merging == "" {
		return commitIndex(ctx, git, commit, dir, message)
	}
	_, err = commit(ctx, dir, "commit", "--quiet", "--allow-empty", "--no-verify", "--no-gpg-sign", "-m", message)
	return err
}

// checkFinished is a [*MemberConflictError] when the index still has a conflict of merge. The
// files with one are in conflict in the index again, as before the add.
func (c *memberCheckout) checkFinished(ctx context.Context, merge MemberMerge) error {
	var files []string
	for path := range strings.SplitSeq(strings.TrimSuffix(merge.Paths, "\x00"), "\x00") {
		// The checkout has the merge-start commit by its id, so its files are those that qory made.
		open, err := unfinished(ctx, c.gitWith(""), c.dir, c.dir, merge.Start, path, "")
		if err != nil {
			return err
		}
		if open {
			files = append(files, path)
		}
	}
	if len(files) == 0 {
		return nil
	}
	if _, err := c.git(ctx, append([]string{"update-index", "--unresolve", "--"}, files...)...); err != nil {
		return err
	}
	return &MemberConflictError{files}
}

// MemberWork is a branch of a member's checkout, and what qory knows of its commits.
type MemberWork struct {
	// Place, From, Dir and Cache are those of [SwitchAsMember].
	Place      checkout.Place
	From       MemberRemote
	Dir, Cache string
	// System and Path are the repository.
	System, Path string
	// Branch is the branch of the work item, and Listed whether it is the one of a change
	// request of the run documents, which a person can have made.
	Branch string
	Listed bool
	// Head is the commit of the checkout, "" for the one that it has. For [PushAsMember] it is the
	// commit to push, Server the [MemberMerged.Server] of its merges, and BaseCommit the commit of
	// the base branch that it has, "" for none.
	Head, Server, BaseCommit string
	// Session is the commit at which the session started, "" for none to look for: Head can lack
	// what it has, but not what the server has of it.
	Session string
	// Base is the branch that is merged into Branch, "" for none. With Held it is not merged.
	Base string
	Held bool
	// Start is the commit where the work started, which is at the server. Reported is the last
	// commit that qory reported, and Merged the last merge of Base that qory made, each "" for
	// none. What they have was checked before, unless Unchecked: then Merged and Pulled have commits
	// below them that were not.
	Start, Reported, Merged string
	Unchecked               bool
	// Pulled is the last head of the branch at the server that qory merged, or that the member was
	// told to pull, see [MemberBehindError], "" for none: its commits are of other people, so they
	// are not in the result, and are checked for keys alone, when the push brings them to the server.
	Pulled string
	// Merge is the last merge that [OpenMergeAsMember] opened.
	Merge MemberMerge
}

// MemberMerged is the result of [MergeAsMember].
type MemberMerged struct {
	// Head is the commit of the checkout now, and Server the head of the branch at the server, ""
	// for none.
	Head, Server string
	// Conflicts are the files in which the base branch conflicts, nil for none, and BaseCommit
	// is the head of the base branch then. Head is without it.
	Conflicts  []string
	BaseCommit string
	// Base is the head of the base branch when Head has it, nil for none, for a conflict, and with
	// Held.
	Base *BranchBase
}

// MemberMerges are called before the checkout moves to a commit: Session, when Head lacks a part of
// [MemberWork.Session], with the last commit of that one that Head has; Pulled with the head of the
// branch at the server, for [MemberWork.Pulled] of a later call, and Merged with the last commit
// before the merge of the base branch and the merge commit, for [MemberWork.Merged]. After a stop, a
// later call does not check those commits of other people as the ones of the agent.
type MemberMerges struct {
	Session func(commit string)
	Pulled  func(commit string) error
	Merged  func(before, commit string) error
}

// MergeAsMember checks the commits of w, then merges into them the commits that someone pushed to
// its branch, and its base branch, in this order, with the member's git and sign-in. It pushes
// nothing.
//
// check gets a fresh clone of the commits, with the repository and the head, as [FindKey],
// [ChangedPaths] and [WorkRepository.MemberBase] take them. Its error is the error of
// MergeAsMember, and nothing is merged.
//
// The merges are made in a repository in the cache, by the rules of [MergeBase], and the checkout
// moves forward to them. A conflict with the commits at the server is a [*MemberBehindError], and a
// commit of w.Session that the server has and w.Head lacks a [*MemberLostError]. An error of a git is
// a [*MemberGitError]. No program starts that the checkout names.
func MergeAsMember(ctx context.Context, w MemberWork, check func(ctx context.Context, clone string, r WorkRepository, head string) error, on MemberMerges) (MemberMerged, error) {
	ctx = hostgit.FromRoot(ctx)
	none := MemberMerged{}
	c, head, heads, defaultBranch, err := openMemberWork(ctx, w)
	if err != nil {
		return none, err
	}
	defer c.close()
	server, base := heads[w.Branch], ""
	if w.Base != "" {
		base = heads[w.Base]
	}
	if err := c.fetch(ctx, w.Start, server, base); err != nil {
		return none, gitWrote(err)
	}
	c.history = &history{read: c.whole(), dir: c.history.dir}
	all := c.history
	if w.Session != "" {
		since, err := c.sessionOf(ctx, w.Session, head, strings.Fields(server+" "+base))
		if err != nil {
			return none, err
		}
		if since != w.Session {
			on.Session(since)
		}
	}

	// from is where the check starts.
	from, checked := w.Start, []string{w.Reported}
	if !w.Unchecked {
		checked = append(checked, w.Merged, w.Pulled)
	}
	for _, id := range checked {
		if id == "" || !c.has(ctx, id) {
			continue
		}
		above, err := all.descends(ctx, from, id)
		if err != nil {
			return none, gitWrote(err)
		}
		below, err := all.descends(ctx, id, head)
		if err != nil {
			return none, gitWrote(err)
		}
		if above && below {
			from = id
		}
	}
	// fresh has a commit that the push brings to the server, which can have taken a saved one back.
	atServer, fresh := strings.Fields(server+" "+base), ""
	if len(atServer) > 0 {
		if fresh, err = all.read(ctx, all.dir, slices.Concat([]string{"rev-list", "--max-count=1", head}, excluded(atServer), []string{"--"})...); err != nil {
			return none, gitWrote(err)
		}
	}
	checkTo := func(head string, brought mergeConflict) error {
		clone, err := c.clone(ctx, head)
		if err != nil {
			return gitWrote(err)
		}
		r := WorkRepository{Path: w.Path, Dir: ".", Commit: from, Start: w.Start, DefaultBranch: defaultBranch, bases: w.Merge.Base + " " + w.Pulled, atServer: strings.Join(atServer, " "), conflict: brought}
		if base != "" {
			at, err := c.base(ctx, from, base)
			if err != nil {
				return gitWrote(err)
			}
			if at != nil {
				r.base = *at
			}
		} else if err := c.checkCommits(ctx, from, from, []string{from}); err != nil {
			return gitWrote(err)
		}
		return check(ctx, clone, r, head)
	}
	merges, err := c.earlierMerges(ctx, w, from, head, atServer)
	if err != nil {
		return none, gitWrote(err)
	}
	for _, m := range merges {
		if err := checkTo(m.commit, m.brought); err != nil {
			return none, err
		}
		from = m.commit
	}
	if from != head || fresh != "" && len(merges) == 0 {
		brought, err := c.broughtIn(ctx, w, from, head)
		if err != nil {
			return none, gitWrote(err)
		}
		if err := checkTo(head, brought); err != nil {
			return none, err
		}
	}

	merged := MemberMerged{Server: server}
	if server != "" {
		moved, err := c.mergePushed(ctx, all, w, head, server)
		if err != nil {
			return none, err
		}
		if moved != "" {
			if err := on.Pulled(server); err != nil {
				return none, err
			}
			if err := c.moveTo(ctx, w, head, moved); err != nil {
				return none, err
			}
			head = moved
		}
	}
	if base != "" && !w.Held {
		merge, err := c.merge(ctx, all, w.Branch, w.Base, head, base)
		switch {
		case err != nil:
			return none, gitWrote(err)
		case len(merge.conflicts) > 0:
			merged.Conflicts, merged.BaseCommit = merge.conflicts, base
		default:
			if merge.commit != "" {
				if err := on.Merged(head, merge.commit); err != nil {
					return none, err
				}
				if err := c.moveTo(ctx, w, head, merge.commit); err != nil {
					return none, err
				}
				head = merge.commit
			}
			if merged.Base, err = c.base(ctx, base, base); err != nil {
				return none, gitWrote(err)
			}
		}
	}
	merged.Head = head
	return merged, nil
}

// sessionOf is the last commit of start, the one at which the session started, that head has: start
// itself when nothing of it is gone. A commit that is gone and that atServer has is a
// [*MemberLostError]: only one that is nowhere else may be made again.
func (c *memberCheckout) sessionOf(ctx context.Context, start, head string, atServer []string) (string, error) {
	gone := func(but ...string) ([]string, error) {
		out, err := c.history.read(ctx, c.history.dir, slices.Concat([]string{"rev-list", "--topo-order", start, "^" + head}, excluded(but), []string{"--"})...)
		return strings.Fields(out), err
	}
	all, err := gone()
	if err != nil {
		return "", gitWrote(err)
	}
	if len(all) == 0 {
		return start, nil
	}
	here, err := gone(atServer...)
	if err != nil {
		return "", gitWrote(err)
	}
	for _, commit := range all {
		if !slices.Contains(here, commit) {
			return "", &MemberLostError{commit}
		}
	}
	since, err := c.history.mergeBases(ctx, start, head)
	switch {
	case err != nil:
		return "", gitWrote(err)
	case len(since) == 0:
		return "", &MemberLostError{start}
	}
	return since[0], nil
}

// openMemberWork opens the checkout of w for [MergeAsMember] and [PushAsMember], with its commit,
// the heads of the branches at the server and the default branch there. The caller closes it.
func openMemberWork(ctx context.Context, w MemberWork) (c *memberCheckout, head string, heads map[string]string, defaultBranch string, err error) {
	if c, err = openMemberCheckout(ctx, w.Place, w.From, w.Dir, w.Cache); err != nil {
		return nil, "", nil, "", gitWrote(err)
	}
	if head, err = c.headOn(ctx, w); err == nil {
		if heads, defaultBranch, err = c.connect(ctx, w.System, w.Path); err != nil {
			err = gitWrote(err)
		} else {
			err = w.pushable(defaultBranch)
		}
	}
	if err != nil {
		c.close()
		return nil, "", nil, "", err
	}
	return c, head, heads, defaultBranch, nil
}

// headOn is the commit of the checkout, which is on the branch of w and has w.Head.
func (c *memberCheckout) headOn(ctx context.Context, w MemberWork) (string, error) {
	if err := c.on(ctx, w.Branch); err != nil {
		return "", err
	}
	out, err := c.git(ctx, "rev-parse", "--verify", "HEAD")
	if err != nil {
		return "", gitWrote(err)
	}
	head := strings.TrimSpace(out)
	if w.Head != "" && w.Head != head {
		return "", ErrMemberMoved
	}
	return head, nil
}

// moveTo moves the checkout forward from the commit head to commit. The check takes a while, and
// the agent can have switched the checkout or made a commit since.
func (c *memberCheckout) moveTo(ctx context.Context, w MemberWork, head, commit string) error {
	w.Head = head
	if _, err := c.headOn(ctx, w); err != nil {
		return err
	}
	if err := c.forward(ctx, w.Branch, commit); err != nil {
		return gitWrote(err)
	}
	return nil
}

// mergePushed is head with server, the head of the branch at the server: server itself when it
// comes after head, and "" when head has it.
func (c *memberCheckout) mergePushed(ctx context.Context, all *history, w MemberWork, head, server string) (string, error) {
	ahead, err := all.descends(ctx, head, server)
	if err != nil {
		return "", gitWrote(err)
	}
	if ahead && head != server {
		if err := c.fetchFiles(ctx, head, server); err != nil {
			return "", gitWrote(err)
		}
		return server, nil
	}
	merge, err := c.merge(ctx, all, w.Branch, w.Branch, head, server)
	if err != nil {
		return "", gitWrote(err)
	}
	if len(merge.conflicts) > 0 {
		return "", &MemberBehindError{server}
	}
	return merge.commit, nil
}

// MemberPushed is the result of [PushAsMember]: Commits are the newest commits of the pushed one
// that are not reported, as [runapi.PushedCommit] has them, with subjects that are neither masked
// nor cut. Something is false when there was nothing to push.
type MemberPushed struct {
	Something bool
	Commits   []runapi.CommitLine
}

// PushAsMember pushes w.Head, the commit that [MergeAsMember] left in the checkout, with the
// member's git and sign-in. It checks nothing. When the checkout or the branch at the server has
// another commit since, it pushes nothing, and the error is [ErrMemberMoved]. A commit that the
// server has already is in the result, unless w has it as reported.
func PushAsMember(ctx context.Context, w MemberWork) (MemberPushed, error) {
	ctx = hostgit.FromRoot(ctx)
	none := MemberPushed{}
	c, head, heads, _, err := openMemberWork(ctx, w)
	if err != nil {
		return none, err
	}
	defer c.close()
	server := heads[w.Branch]
	if server != w.Server && server != head {
		return none, ErrMemberMoved
	}
	if err := c.fetch(ctx, w.Start); err != nil {
		return none, gitWrote(err)
	}
	c.history = &history{read: c.whole(), dir: c.history.dir}
	unreported := w.Start
	if w.Reported != "" && c.has(ctx, w.Reported) {
		below, err := c.history.descends(ctx, w.Reported, head)
		if err != nil {
			return none, gitWrote(err)
		}
		if below {
			unreported = w.Reported
		}
	}
	if head == unreported || head == w.Pulled {
		return none, nil
	}
	if head != server {
		if err := c.push(ctx, w, head); err != nil {
			return none, err
		}
		c.follow(ctx, w.Branch, head, server == "")
	}
	pushed := MemberPushed{Something: true}
	if pushed.Commits, err = c.commitLines(ctx, head, unreported, w.BaseCommit, w.Merge.Base, w.Pulled); err != nil {
		return none, gitWrote(err)
	}
	return pushed, nil
}

// earlierMerge is a merge commit that brought commits of other people in.
type earlierMerge struct {
	commit  string
	brought mergeConflict
}

// earlierMerges are the merges among the commits of head since from that brought in commits which
// are atServer now, and which [memberCheckout.broughtIn] does not know, oldest first: such as the
// merge of the base by an earlier run. The harness's check takes one merge, so there is a check up
// to each of them.
func (c *memberCheckout) earlierMerges(ctx context.Context, w MemberWork, from, head string, atServer []string) (merges []earlierMerge, err error) {
	out, err := c.history.read(ctx, c.history.dir, "rev-list", "--first-parent", "--merges", "--reverse", "--parents", head, "^"+from, "--")
	if err != nil {
		return nil, err
	}
	for line := range strings.Lines(out) {
		ids := strings.Fields(line)
		if len(ids) != 3 || ids[2] == w.Merge.Base || ids[2] == w.Pulled {
			continue
		}
		there := false
		for _, id := range atServer {
			below, err := c.history.descends(ctx, ids[2], id)
			if err != nil {
				return nil, err
			}
			there = there || below
		}
		if !there {
			continue
		}
		merge, err := c.merge(ctx, c.history, w.Branch, w.Branch, ids[1], ids[2])
		if err != nil {
			return nil, err
		}
		merges = append(merges, earlierMerge{ids[0], mergeConflict{base: ids[2], start: merge.commit}})
	}
	return merges, nil
}

// broughtIn is the merge that brought commits of other people into the commits of head since
// from: the one that [OpenMergeAsMember] opened, or else the member's merge of w.Pulled, with a
// merge-start commit that qory makes for it. Zero is none.
//
// shortcut: one merge, as the harness's check takes one; take each when a push has both.
func (c *memberCheckout) broughtIn(ctx context.Context, w MemberWork, from, head string) (mergeConflict, error) {
	none := mergeConflict{}
	out, err := c.history.read(ctx, c.history.dir, "rev-list", "--merges", "--parents", head, "^"+from, "--")
	if err != nil {
		return none, err
	}
	pulled := ""
	for line := range strings.Lines(out) {
		switch ids := strings.Fields(line); {
		case w.Merge.Base != "" && slices.Contains(ids[1:], w.Merge.Base):
			return mergeConflict{base: w.Merge.Base, start: w.Merge.Start}, nil
		case len(ids) == 3 && ids[2] == w.Pulled:
			pulled = ids[1]
		}
	}
	if pulled == "" {
		return none, nil
	}
	merge, err := c.merge(ctx, c.history, w.Branch, w.Branch, pulled, w.Pulled)
	return mergeConflict{base: w.Pulled, start: merge.commit}, err
}

// MemberBase is what the harness's check of r, which [MergeAsMember] gave to its check, needs to
// know: the commit of the base branch that r.Commit has, zero for none, and the merge-start
// commit of the merge that brought commits of other people in since, "" for none.
func (r WorkRepository) MemberBase() (base BranchBase, mergeStart string) {
	return r.base, r.conflict.start
}

// pushable is the error of a branch that qory never pushes to: the default branch, the base
// branch, and one that is neither qory's nor of a change request.
func (w MemberWork) pushable(defaultBranch string) error {
	if w.Listed && w.Branch != defaultBranch && w.Branch != w.Base {
		return nil
	}
	err := protectedBranch(placeWhat, w.Branch, defaultBranch, []Listed{{BaseRefs: []string{w.Base}}})
	if err != nil {
		return unreadTarget(err)
	}
	return nil
}

// has reports whether the checkout has the commit id.
func (c *memberCheckout) has(ctx context.Context, id string) bool {
	_, err := c.read(ctx, c.repository, "cat-file", "-e", id+"^{commit}")
	return err == nil
}

// whole is a [gitRunner] in the repository of c.history, with env, that has the objects of the
// checkout too and writes new ones there: with it, a shallow checkout has all its history.
func (c *memberCheckout) whole(env ...string) gitRunner {
	w := *c
	w.env = slices.Concat(c.olderObjects(), env)
	return func(ctx context.Context, _ string, args ...string) (string, error) {
		return w.run(ctx, false, c.history.dir, c.objects, "", args...)
	}
}

// olderObjects are the variables with which a git with the objects of the checkout has those of
// c.history too.
func (c *memberCheckout) olderObjects() []string {
	if c.history.dir == c.repository {
		return nil
	}
	return []string{"GIT_ALTERNATE_OBJECT_DIRECTORIES=" + filepath.Join(c.history.dir, "objects")}
}

// clone is a fresh clone of the commit head, checked out, with no configuration, hook or ref of
// the checkout, as [ScopeClone] makes one. It reads the objects of the checkout where they are:
// a member's repository can be large, and one with a part of the objects cannot be fetched from.
func (c *memberCheckout) clone(ctx context.Context, head string) (string, error) {
	dir, git := filepath.Join(c.temp, "check-"+head, "clone"), stepGit(noRemote, "")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", noFiles(err)
	}
	if _, err := git(ctx, dir, "init", "--quiet", "--template="); err != nil {
		return "", err
	}
	objects := c.objects + "\n"
	if c.history.dir != c.repository {
		objects += filepath.Join(c.history.dir, "objects") + "\n"
	}
	if err := os.WriteFile(filepath.Join(dir, ".git", "objects", "info", "alternates"), []byte(objects), 0o600); err != nil {
		return "", noFiles(err)
	}
	_, err := git(ctx, dir, "checkout", "--quiet", "--detach", head)
	return dir, err
}

// memberMerged is a merge in the cache: the merge commit, "" for a base that head has, or the
// conflicts, with the merge-start commit as commit and the unmerged entries.
type memberMerged struct {
	commit             string
	conflicts, entries []string
}

// memberMergeSubject begins the subject of a merge with no conflict.
const memberMergeSubject = "Merge commit '"

// merge merges base, the head of the branch baseRef, into head, the head of ref, by the rules of
// [mergeInto], and writes the commit into the objects of the checkout. No ref moves.
func (c *memberCheckout) merge(ctx context.Context, all *history, ref, baseRef, head, base string) (memberMerged, error) {
	bases, err := all.mergeBases(ctx, head, base)
	if err != nil || slices.Contains(bases, base) {
		return memberMerged{}, err
	}
	if len(c.remote) > 0 {
		if err := c.fetchBases(ctx, bases); err != nil {
			return memberMerged{}, err
		}
		if err := c.fetchFiles(ctx, head, append(bases, base)...); err != nil {
			return memberMerged{}, err
		}
	}
	h := &mergeHistory{commit: c.whole(identity...), dir: c.history.dir, env: append(c.olderObjects(), "GIT_OBJECT_DIRECTORY="+c.objects)}
	tree, entries, clean, err := h.mergeTree(ctx, head, base)
	if err != nil {
		return memberMerged{}, err
	}
	message := fmt.Sprintf(memberMergeSubject+"%s' into %s", base, ref)
	if !clean {
		message = fmt.Sprintf(mergeStartMessage, baseRef)
	}
	commit, err := h.commitTree(ctx, head, base, message, tree)
	return memberMerged{commit, conflictPaths(entries), entries}, err
}

// fetchBases fetches the files of the commits bases into a shallow checkout, which can end above
// them. The repository that fetches is one apart, so c.history stays whole.
func (c *memberCheckout) fetchBases(ctx context.Context, bases []string) error {
	if !c.shallow || len(bases) == 0 {
		return nil
	}
	files := filepath.Join(c.temp, "files")
	if _, err := c.read(ctx, files, "init", "--quiet", "--bare", "--template="); err != nil {
		return err
	}
	return c.fetchInto(ctx, files, c.objects, "", append([]string{"--depth=1", "origin"}, bases...))
}

// push pushes head to the branch of w, and nothing else, as a fast-forward.
func (c *memberCheckout) push(ctx context.Context, w MemberWork, head string) error {
	limited, cancel := context.WithTimeout(ctx, memberSSH)
	defer cancel()
	_, err := c.run(limited, true, c.repository, c.objects, "", "push", "--quiet", "--no-verify", "--no-recurse-submodules",
		"--no-follow-tags", "--no-signed", "--", "origin", head+":refs/heads/"+w.Branch)
	if ge := (*gitError)(nil); errors.As(err, &ge) && pushMoved.MatchString(ge.output) {
		return ErrMemberMoved
	}
	if err != nil {
		return gitWrote(err)
	}
	return nil
}

// commitLines are the newest commits of head that neither from nor one of bases has, a parent
// before its child.
func (c *memberCheckout) commitLines(ctx context.Context, head, from string, bases ...string) ([]runapi.CommitLine, error) {
	args := []string{"rev-list", "--topo-order", "--max-count=" + strconv.Itoa(runapi.MaxCommitLines), "--no-commit-header",
		"--format=%H%n%ct%n%B%x00", head, "^" + from}
	for _, base := range bases {
		if base != "" {
			args = append(args, "^"+base)
		}
	}
	out, err := c.whole()(ctx, "", append(args, "--")...)
	if err != nil {
		return nil, err
	}
	var lines []runapi.CommitLine
	for commit := range strings.SplitSeq(out, "\x00") {
		fields := strings.SplitN(strings.TrimPrefix(commit, "\n"), "\n", 4)
		if len(fields) < 3 {
			continue
		}
		seconds, err := strconv.ParseInt(fields[1], 10, 64)
		if err != nil {
			return nil, err
		}
		lines = append(lines, runapi.CommitLine{Commit: fields[0], Subject: fields[2], Time: time.Unix(seconds, 0).UTC().Format(time.RFC3339)})
	}
	slices.Reverse(lines)
	return lines, nil
}

// OpenMergeAsMember opens the merge of commit, the [MemberMerged.BaseCommit] of w, in the
// checkout of a member: the files have the conflict markers, and MERGE_HEAD is commit. The
// checkout has no changes, else the error is a [*MemberChangesError]. When commit
// merges without a conflict, nothing changes and the result is zero. A merge of commit that is
// open already, after a stop, is the result as it is.
//
// The files and the index come from the merge in the cache, so no merge driver starts that the
// checkout names. Until the merge is open whole, HEAD is on no branch, so a stop on the way
// leaves nothing that [CommitAsMember] or [MergeAsMember] takes.
func OpenMergeAsMember(ctx context.Context, w MemberWork, commit string) (MemberMerge, error) {
	ctx = hostgit.FromRoot(ctx)
	none, place := MemberMerge{}, w.Place
	c, err := openMemberCheckout(ctx, place, w.From, w.Dir, w.Cache)
	if err != nil {
		return none, gitWrote(err)
	}
	defer c.close()
	if err := c.on(ctx, w.Branch); err != nil {
		return none, err
	}
	merging, err := mergeHeadOf(place.GitDir)
	if err != nil {
		return none, gitWrote(err)
	}
	files, _, err := place.Uncommitted()
	if err != nil {
		return none, gitWrote(err)
	}
	if merging != "" && merging != commit {
		files = append(files, "MERGE_HEAD")
	}
	if len(files) > 0 && merging != commit {
		return none, &MemberChangesError{files}
	}
	out, err := c.git(ctx, "rev-parse", "--verify", "HEAD")
	if err != nil {
		return none, gitWrote(err)
	}
	if c.shallow {
		// The commit that both branches have can be one that only the server has.
		if _, _, err := c.connect(ctx, w.System, w.Path); err != nil {
			return none, gitWrote(err)
		}
		if err := c.fetch(ctx, w.Start, commit); err != nil {
			return none, gitWrote(err)
		}
	}
	merge, err := c.merge(ctx, &history{read: c.whole(), dir: c.history.dir}, w.Branch, w.Base, strings.TrimSpace(out), commit)
	if err != nil {
		return none, gitWrote(err)
	}
	if len(merge.conflicts) == 0 {
		return none, nil
	}
	if slices.ContainsFunc(merge.conflicts, inQory) {
		return none, forMember(fmt.Errorf(textMergeQory, w.Base, shownPath(w.Path)))
	}
	if merging == commit {
		start, err := c.git(ctx, "rev-parse", "--verify", MergeStartRef)
		if err != nil {
			return none, gitWrote(err)
		}
		return MemberMerge{Base: commit, Start: strings.TrimSpace(start), Paths: nulEnded(merge.conflicts)}, nil
	}
	if err := c.open(context.WithoutCancel(ctx), w.Branch, commit, merge); err != nil {
		_ = os.Remove(filepath.Join(place.GitDir, "MERGE_HEAD"))
		_, _ = c.git(context.WithoutCancel(ctx), "switch", "--quiet", "--no-guess", "--discard-changes", w.Branch)
		return none, gitWrote(err)
	}
	return MemberMerge{Base: commit, Start: merge.commit, Paths: nulEnded(merge.conflicts)}, nil
}

// nulEnded is each of paths ended by NUL.
func nulEnded(paths []string) string { return strings.Join(paths, "\x00") + "\x00" }

// open is [OpenMergeAsMember] once the merge is made.
func (c *memberCheckout) open(ctx context.Context, branch, base string, merge memberMerged) error {
	if _, err := c.git(ctx, "update-ref", MergeStartRef, merge.commit); err != nil {
		return err
	}
	if _, err := c.git(ctx, "switch", "--quiet", "--no-overwrite-ignore", "--detach", merge.commit); err != nil {
		return err
	}
	// The unmerged entries take the place of the file with the markers.
	var index strings.Builder
	for _, path := range merge.conflicts {
		index.WriteString("0 " + strings.Repeat("0", len(base)) + "\t" + path + "\x00")
	}
	index.WriteString(strings.Join(merge.entries, "\x00") + "\x00")
	if _, err := c.gitWith(index.String())(ctx, c.place.Root, "update-index", "-z", "--index-info"); err != nil {
		return err
	}
	if err := writeMergeHead(c.place.GitDir, base); err != nil {
		return err
	}
	_, err := c.git(ctx, "symbolic-ref", "HEAD", "refs/heads/"+branch)
	return err
}
