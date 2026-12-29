//go:build unix

package preparation

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/qoryai/qory/internal/checkout"
	"github.com/qoryai/qory/internal/hostgit"
	"github.com/qoryai/qory/internal/runapi"
)

// errChecked is the error of a check that finds something.
var errChecked = errors.New("found")

// memberPush is a member's checkout with the work item's branch checked out at the target
// version, as a take leaves it.
type memberPush struct {
	*memberSwitch
	work MemberWork
	// checked is what the last push gave its check: a line "<start> <head>", "" for no check.
	checked string
	// check is the check of the pushes, nil for a search for keys that finds nothing.
	check func(clone string, r WorkRepository, head string) error
	// base is the commit of the base that the work has, "" for none.
	base string
}

// triedPush is what [MergeAsMember] and [PushAsMember] did: Head is the pushed commit, "" for none.
type triedPush struct {
	Head       string
	Commits    []runapi.CommitLine
	Conflicts  []string
	BaseCommit string
}

func newMemberPush(t *testing.T, options ...string) *memberPush {
	t.Helper()
	p := &memberPush{memberSwitch: newMemberSwitch(t, options...)}
	p.to(memberRef, p.head)
	place, err := checkout.PlaceOf(p.member)
	if err != nil {
		t.Fatal(err)
	}
	remotes, err := MemberRemotes(t.Context(), place)
	if err != nil {
		t.Fatal(err)
	}
	from, _ := FittingRemote(remotes, memberHost, "acme/app")
	p.work = MemberWork{Place: place, From: from, Dir: p.member, Cache: t.TempDir(), System: memberHost, Path: "acme/app",
		Branch: memberRef, Base: "main", Start: p.head}
	return p
}

// try merges and pushes, and saves what qory saves.
func (p *memberPush) try() (triedPush, error) {
	p.t.Helper()
	merged, err := p.merge()
	if err != nil {
		return triedPush{}, err
	}
	w := p.work
	w.Head, w.Server, w.BaseCommit = merged.Head, merged.Server, p.base
	pushed, err := PushAsMember(p.ctx, w)
	if left, _ := os.ReadDir(p.work.Cache); len(left) != 0 {
		p.t.Errorf("the cache keeps %v", left)
	}
	got := triedPush{Commits: pushed.Commits, Conflicts: merged.Conflicts, BaseCommit: merged.BaseCommit}
	if pushed.Something {
		got.Head = merged.Head
	}
	return got, err
}

// merge is the first half of try.
func (p *memberPush) merge() (MemberMerged, error) {
	p.t.Helper()
	p.checked = ""
	merged, err := MergeAsMember(p.ctx, p.work, func(_ context.Context, clone string, r WorkRepository, head string) error {
		p.checked = short(r.Commit) + " " + short(head)
		if p.check != nil {
			return p.check(clone, r, head)
		}
		find, err := FindKey(p.ctx, os.Environ(), clone, r, head, func(string) string { return "" })
		if find != nil {
			p.t.Errorf("found %+v", find)
		}
		return err
	}, MemberMerges{
		Pulled: func(commit string) error { p.work.Pulled = commit; return nil },
		Merged: func(_, commit string) error { p.work.Merged = commit; return nil },
	})
	if left, _ := os.ReadDir(p.work.Cache); len(left) != 0 {
		p.t.Errorf("the cache keeps %v", left)
	}
	if merged.Base != nil {
		p.base = merged.Base.Commit
	}
	return merged, err
}

// pushes is try with no error, and checks that the server has the head and the checkout is clean
// on it.
func (p *memberPush) pushes() triedPush {
	p.t.Helper()
	pushed, err := p.try()
	if err != nil {
		p.t.Fatal(err)
	}
	p.at(p.member, memberRef, pushed.Head)
	if got := p.atServer(memberRef); got != pushed.Head {
		p.t.Errorf("the server has %s, want %s", got, pushed.Head)
	}
	return pushed
}

// fails is try with the error want, and checks that nothing changed here or at the server.
func (p *memberPush) fails(want error) {
	p.t.Helper()
	p.failsAs(func(err error) bool { return errors.Is(err, want) })
}

// behind is fails for a branch that is at head at the server.
func (p *memberPush) behind(head string) {
	p.t.Helper()
	p.failsAs(func(err error) bool {
		var behind *MemberBehindError
		return errors.As(err, &behind) && behind.Head == head
	})
}

func (p *memberPush) failsAs(want func(err error) bool) {
	p.t.Helper()
	before, server := p.state(), p.atServer("*")
	if _, err := p.try(); !want(err) {
		p.t.Errorf("got %v", err)
	}
	if after := p.state() + p.atServer("*"); after != before+server {
		p.t.Errorf("the refusal changed\n%s\nto\n%s", before+server, after)
	}
}

// atServer is the head of the branch ref at the server.
func (p *memberPush) atServer(ref string) string {
	p.t.Helper()
	return run(p.t, strings.TrimPrefix(p.server, "file://"), "for-each-ref", "--format=%(objectname)", "refs/heads/"+ref)
}

// commitLeft commits what is left as qory does.
func (p *memberPush) commitLeft() string {
	p.t.Helper()
	if err := CommitAsMember(p.t.Context(), p.work.Place, memberRef, p.work.Merge, "Changes left"); err != nil {
		p.t.Fatal(err)
	}
	return run(p.t, p.member, "rev-parse", "HEAD")
}

// subjects are the subjects of the commits of pushed.
func subjects(pushed triedPush) string {
	var s []string
	for _, c := range pushed.Commits {
		s = append(s, c.Subject)
	}
	return strings.Join(s, ", ")
}

// TestCommitAsMember has what is left at the end of a session: a changed, a new, a deleted and a
// staged file, with files of .qory, one ignored and a repository in the repository.
func TestCommitAsMember(t *testing.T) {
	p := newMemberPush(t)
	if got := p.commitLeft(); got != p.head {
		t.Errorf("with nothing left the head is %s", got)
	}
	write(t, filepath.Join(p.member, "app.txt"), "changed\n")
	write(t, filepath.Join(p.member, "new", "a.txt"), "new\n")
	write(t, filepath.Join(p.member, "x.log"), "ignored\n")
	write(t, filepath.Join(p.member, ".qory", "state"), "qory\n")
	write(t, filepath.Join(p.member, "staged.txt"), "staged\n")
	run(t, p.member, "add", "staged.txt", ".qory/state")
	run(t, p.member, "init", "--quiet", "nested")
	run(t, filepath.Join(p.member, "nested"), "commit", "--quiet", "--allow-empty", "-m", "nested")
	if err := os.Remove(filepath.Join(p.member, "first.txt")); err != nil {
		t.Fatal(err)
	}
	p.commitLeft()
	if got := run(t, p.member, "show", "--format=%an %ae %cn %s", "--name-status", "--no-renames"); got !=
		"qory qory@localhost qory Changes left\n\nM\tapp.txt\nD\tfirst.txt\nA\tnew/a.txt\nA\tstaged.txt" {
		t.Errorf("the commit is\n%s", got)
	}
	run(t, p.member, "switch", "--quiet", "main")
	if err := CommitAsMember(t.Context(), p.work.Place, memberRef, MemberMerge{}, "x"); !errors.Is(err, ErrMemberBranch) {
		t.Errorf("on main the error is %v", err)
	}
}

// TestCommitAsMemberWithAStagedDeletion has the ways in which a session leaves a file out of the
// index, each alone.
func TestCommitAsMemberWithAStagedDeletion(t *testing.T) {
	for name, tc := range map[string]struct {
		leave func(t *testing.T, dir string)
		want  string
	}{
		"git rm": {func(t *testing.T, dir string) { run(t, dir, "rm", "--quiet", "sub/a.txt") }, "D\tsub/a.txt"},
		"git mv": {func(t *testing.T, dir string) { run(t, dir, "mv", "sub/a.txt", "b.txt") }, "A\tb.txt\nD\tsub/a.txt"},
		"git rm --cached": {func(t *testing.T, dir string) {
			run(t, dir, "rm", "--quiet", "--cached", "sub/a.txt")
			write(t, filepath.Join(dir, ".gitignore"), "*.log\nsub/\n")
		}, "M\t.gitignore\nD\tsub/a.txt"},
		"a file in place of the folder": {func(t *testing.T, dir string) {
			run(t, dir, "rm", "--quiet", "-r", "sub")
			write(t, filepath.Join(dir, "sub"), "a file\n")
		}, "A\tsub\nD\tsub/a.txt"},
	} {
		t.Run(name, func(t *testing.T) {
			p := newMemberPush(t)
			tc.leave(t, p.member)
			p.commitLeft()
			if got := run(t, p.member, "show", "--format=", "--name-status", "--no-renames"); got != tc.want {
				t.Errorf("the commit is\n%s\nwant\n%s", got, tc.want)
			}
			if got := run(t, p.member, "status", "--porcelain"); got != "" {
				t.Errorf("after the commit the checkout has\n%s", got)
			}
		})
	}
}

// TestCommitAsMemberWhoseBaseDeletedAFile has a merge with a conflict that also deletes a file.
func TestCommitAsMemberWhoseBaseDeletedAFile(t *testing.T) {
	p := newMemberPush(t)
	run(t, p.colleague, "rm", "--quiet", "sub/a.txt")
	base := p.push("main", "app.txt", "of the base\n")
	work := p.commit(p.member, memberRef, "app.txt", "of the work\n")
	p.pushes()
	merge, err := OpenMergeAsMember(t.Context(), p.work, base)
	if err != nil {
		t.Fatal(err)
	}
	p.work.Merge = merge
	if got := run(t, p.member, "status", "--porcelain"); got != "UU app.txt\nD  sub/a.txt" {
		t.Errorf("the status is\n%s", got)
	}
	write(t, filepath.Join(p.member, "app.txt"), "of both\n")
	p.commitLeft()
	if got := run(t, p.member, "show", "--no-patch", "--format=%P"); got != work+" "+base {
		t.Errorf("the merge has the parents %s", got)
	}
	if got := run(t, p.member, "ls-tree", "-r", "--name-only", "HEAD"); got != ".gitignore\napp.txt\nfirst.txt" {
		t.Errorf("the merge has the files\n%s", got)
	}
}

// TestCommitAsMemberWithARequiredFilter has an encryption that the member turned on after the
// take: the file on the disk is the plain text, and no commit gets it.
func TestCommitAsMemberWithARequiredFilter(t *testing.T) {
	p := newMemberPush(t)
	write(t, filepath.Join(p.member, "secret.txt"), "plain\n")
	run(t, p.member, "config", "filter.git-crypt.clean", "cat")
	run(t, p.member, "config", "filter.git-crypt.required", "true")
	before := p.state()
	err := CommitAsMember(t.Context(), p.work.Place, memberRef, MemberMerge{}, "x")
	if want := "Hand it back: qory can't commit in a checkout that has a filter of its own (git-crypt)."; err == nil || err.Error() != want {
		t.Errorf("got %v, want %s", err, want)
	}
	if after := p.state(); after != before {
		t.Errorf("the refusal changed\n%s\nto\n%s", before, after)
	}
}

// TestPushAsMember pushes the agent's commits and the one of qory, and then more: each push is
// checked and has its commits alone.
func TestPushAsMember(t *testing.T) {
	p := newMemberPush(t)
	first := p.commit(p.member, memberRef, "a.txt", "a\n")
	write(t, filepath.Join(p.member, "app.txt"), "left\n")
	left := p.commitLeft()
	pushed := p.pushes()
	if want := short(p.head) + " " + short(left); p.checked != want || pushed.Head != left || subjects(pushed) != "change a, Changes left" || pushed.Commits[0].Commit != first {
		t.Errorf("checked %q, want %q; pushed %+v", p.checked, want, pushed)
	}
	if got := run(t, p.member, "status", "--short", "--branch"); got != "## "+memberRef+"...origin/"+memberRef {
		t.Errorf("the status is %s", got)
	}
	// A stop between the push and the report: the same commits, checked again.
	if again := p.pushes(); subjects(again) != subjects(pushed) || p.checked == "" {
		t.Errorf("after a stop, checked %q, pushed %+v", p.checked, again)
	}
	p.work.Reported = left
	if again := p.pushesNothing(); again.Head != "" || p.checked != "" {
		t.Errorf("with nothing new, checked %q, pushed %+v", p.checked, again)
	}
	p.commit(p.member, memberRef, "b.txt", "b\n")
	if pushed := p.pushes(); subjects(pushed) != "change b" || !strings.HasPrefix(p.checked, short(left)) {
		t.Errorf("checked %q, pushed %+v", p.checked, pushed)
	}
}

func (p *memberPush) pushesNothing() triedPush {
	p.t.Helper()
	pushed, err := p.try()
	if err != nil {
		p.t.Fatal(err)
	}
	return pushed
}

// TestPushAsMemberTime has a commit in another time zone.
func TestPushAsMemberTime(t *testing.T) {
	p := newMemberPush(t)
	t.Setenv("GIT_COMMITTER_DATE", "2026-12-28T18:40:55+02:00")
	p.commit(p.member, memberRef, "a.txt", "a\n")
	if got := p.pushes().Commits; len(got) != 1 || got[0].Time != "2026-12-28T16:40:55Z" {
		t.Errorf("the commits are %+v", got)
	}
}

// TestPushAsMemberChecks has the checks of a push read the clone that they get: a key in a commit
// that a later one removes, a file outside .qory/ and one in it.
func TestPushAsMemberChecks(t *testing.T) {
	kind := func(text string) string {
		if strings.Contains(text, "KEY") {
			return "example key"
		}
		return ""
	}
	p := newMemberPush(t)
	middle := p.commit(p.member, memberRef, "a.txt", "a\n", "b.txt", "one\nKEY\n")
	p.commit(p.member, memberRef, "b.txt", "one\n")
	p.check = func(clone string, r WorkRepository, head string) error {
		found, err := FindKey(t.Context(), os.Environ(), clone, r, head, kind)
		if err != nil || found == nil || found.Commit != middle || found.Path != "b.txt" || found.Line != 2 {
			t.Errorf("found %+v, %v", found, err)
		}
		return errChecked
	}
	p.fails(errChecked)

	write(t, filepath.Join(p.member, ".qory", "x"), "x\n")
	run(t, p.member, "add", ".qory/x")
	run(t, p.member, "commit", "--quiet", "-m", "qory's")
	p.check = func(clone string, r WorkRepository, head string) error {
		paths, err := ChangedPaths(t.Context(), os.Environ(), clone, r, head)
		if err != nil || !slices.Equal(paths, []string{"a.txt", "b.txt", ".qory/x"}) {
			t.Errorf("changed %v, %v", paths, err)
		}
		return errChecked
	}
	p.fails(errChecked)
}

// TestPushAsMemberMergesTheBase has a base that moved, in each kind of clone: the checkout moves
// to the merge, whose commits of the base are not in the result and are not checked later.
func TestPushAsMemberMergesTheBase(t *testing.T) {
	for name, options := range map[string][]string{"whole": nil, "shallow": {"--depth=1"}, "partial": {"--filter=blob:none"}, "both": {"--depth=1", "--filter=blob:none"}} {
		t.Run(name, func(t *testing.T) {
			p := newMemberPush(t, options...)
			p.push("main", "sub/a.txt", "first of the base\n")
			base := p.push("main", "sub/a.txt", "of the base\n")
			// Before the first workflow there is nothing to check.
			first := p.pushes()
			if p.checked != "" || len(first.Commits) != 1 || first.Commits[0].Subject != "Merge commit '"+base+"' into "+memberRef {
				t.Errorf("checked %q, pushed %+v", p.checked, first)
			}
			if got := run(t, p.member, "show", "--no-patch", "--format=%an %ae %cn %P"); got != "qory qory@localhost qory "+p.head+" "+base {
				t.Errorf("the merge is %s", got)
			}
			p.work.Reported = first.Head
			work := p.commit(p.member, memberRef, "a.txt", "a\n")
			p.push("main", "sub/a.txt", "of the base again\n")
			second := p.pushes()
			if want := short(first.Head) + " " + short(work); p.checked != want || len(second.Commits) != 2 || second.Commits[0].Subject != "change a" {
				t.Errorf("checked %q, want %q; pushed %+v", p.checked, want, second)
			}
			if b, _ := os.ReadFile(filepath.Join(p.member, "sub", "a.txt")); string(b) != "of the base again\n" {
				t.Errorf("sub/a.txt has %q", b)
			}
			run(t, p.member, "fsck", "--connectivity-only", "--no-dangling")
		})
	}
}

// TestPushAsMemberStopsAfterTheMerge has a server that takes no push: the merge stays in the
// checkout, and the next push has the same merge. Its check starts at that merge: it is for keys
// alone.
func TestPushAsMemberStopsAfterTheMerge(t *testing.T) {
	p := newMemberPush(t)
	p.push("main", "sub/a.txt", "of the base\n")
	p.commit(p.member, memberRef, "a.txt", "a\n")
	hook := filepath.Join(strings.TrimPrefix(p.server, "file://"), "hooks", "pre-receive")
	write(t, hook, "#!/bin/sh\necho Open an issue first.\necho Then push.\nexit 1\n")
	if err := os.Chmod(hook, 0o755); err != nil {
		t.Fatal(err)
	}
	_, err := p.try()
	var git *MemberGitError
	if !errors.As(err, &git) || !strings.Contains(git.Lines, "  remote: Open an issue first.\n  remote: Then push.") || !strings.Contains(git.Lines, "pre-receive hook declined") {
		t.Fatalf("got %v", err)
	}
	p.at(p.member, memberRef, p.work.Merged)
	if err := os.Remove(hook); err != nil {
		t.Fatal(err)
	}
	merged := p.work.Merged
	if pushed := p.pushes(); p.checked != short(merged)+" "+short(merged) || pushed.Head != merged || len(pushed.Commits) != 2 {
		t.Errorf("checked %q, pushed %+v", p.checked, pushed)
	}
}

// TestPushAsMemberConflict pushes the work without the base, then opens the merge, and pushes the
// commit that resolves it.
func TestPushAsMemberConflict(t *testing.T) {
	for name, options := range map[string][]string{"whole": nil, "shallow": {"--depth=1"}, "partial": {"--filter=blob:none"}} {
		t.Run(name, func(t *testing.T) {
			p := newMemberPush(t, options...)
			base := p.push("main", "app.txt", "of the base\n", "sub/a.txt", "of the base\n", ".qory/config", "of the base\n")
			work := p.commit(p.member, memberRef, "app.txt", "of the work\n")
			// A merge driver that the configuration of the checkout names does not start.
			run(t, p.member, "config", "merge.default", "evil")
			run(t, p.member, "config", "merge.evil.driver", "touch "+filepath.Join(p.member, "ran"))
			pushed := p.pushes()
			if pushed.Head != work || !slices.Equal(pushed.Conflicts, []string{"app.txt"}) || pushed.BaseCommit != base || subjects(pushed) != "change of the work" {
				t.Fatalf("pushed %+v", pushed)
			}
			p.work.Reported = pushed.Head
			if again := p.pushesNothing(); again.Head != "" || len(again.Conflicts) != 1 {
				t.Errorf("a second push has %+v", again)
			}

			write(t, filepath.Join(p.member, "left.txt"), "left\n")
			var changes *MemberChangesError
			if _, err := OpenMergeAsMember(t.Context(), p.work, base); !errors.As(err, &changes) || !slices.Equal(changes.Files, []string{"left.txt"}) {
				t.Errorf("with a change the error is %v", err)
			}
			if err := os.Remove(filepath.Join(p.member, "left.txt")); err != nil {
				t.Fatal(err)
			}
			merge, err := OpenMergeAsMember(t.Context(), p.work, base)
			if err != nil {
				t.Fatal(err)
			}
			p.work.Merge = merge
			if got := run(t, p.member, "status", "--porcelain"); got != "A  .qory/config\nUU app.txt\nM  sub/a.txt" {
				t.Errorf("the status is\n%s", got)
			}
			if b, _ := os.ReadFile(filepath.Join(p.member, "app.txt")); !strings.Contains(string(b), "<<<<<<<") {
				t.Errorf("app.txt has %q", b)
			}
			if got := run(t, p.member, "rev-parse", "MERGE_HEAD", MergeStartRef); merge.Base != base || got != base+"\n"+merge.Start {
				t.Errorf("the refs are %s, the merge %+v", got, merge)
			}
			if _, err := os.Stat(filepath.Join(p.member, "ran")); err == nil {
				t.Error("the merge driver ran")
			}

			if again, err := OpenMergeAsMember(t.Context(), p.work, base); err != nil || again != merge {
				t.Errorf("opened again, the merge is %+v, %v", again, err)
			}
			// With the markers left, qory commits nothing and the merge stays open.
			before := p.state()
			write(t, filepath.Join(p.member, "app.txt"), strings.ReplaceAll(run(t, p.member, "show", merge.Start+":app.txt"), "main", "HEAD")+"\nmore\n")
			var open *MemberConflictError
			if err := CommitAsMember(t.Context(), p.work.Place, memberRef, p.work.Merge, "x"); !errors.As(err, &open) || !slices.Equal(open.Files, []string{"app.txt"}) || p.state() != before {
				t.Errorf("with a conflict left, got %v and\n%s\nwant\n%s", err, p.state(), before)
			}
			// The agent leaves the resolution, and qory commits it.
			write(t, filepath.Join(p.member, "app.txt"), "of both\n")
			p.commitLeft()
			if got := run(t, p.member, "show", "--no-patch", "--format=%P"); got != work+" "+base {
				t.Errorf("the merge has the parents %s", got)
			}
			p.check = func(clone string, r WorkRepository, head string) error {
				if paths, err := ChangedPaths(t.Context(), os.Environ(), clone, r, head); err != nil || !slices.Equal(paths, []string{"app.txt"}) {
					t.Errorf("the merge changed %v, %v", paths, err)
				}
				return nil
			}
			if last := p.pushes(); subjects(last) != "Changes left" || last.Conflicts != nil {
				t.Errorf("pushed %+v", last)
			}
		})
	}
}

// TestOpenMergeAsMemberWithNoConflict has a base that merges, and one that conflicts in .qory/.
func TestOpenMergeAsMemberWithNoConflict(t *testing.T) {
	p := newMemberPush(t)
	base := p.push("main", "sub/a.txt", "of the base\n")
	run(t, p.member, "fetch", "--quiet", p.server, "main")
	before := p.state()
	if merge, err := OpenMergeAsMember(t.Context(), p.work, base); err != nil || merge != (MemberMerge{}) || p.state() != before {
		t.Errorf("got %+v, %v", merge, err)
	}
	base = p.push("main", ".qory/config", "of the base\n")
	run(t, p.member, "fetch", "--quiet", p.server, "main")
	p.commit(p.member, memberRef, ".qory/config", "of the work\n")
	before = p.state()
	if _, err := OpenMergeAsMember(t.Context(), p.work, base); err == nil || !strings.HasPrefix(err.Error(), "Merge branch main into the work branch of repository acme/app by hand.") || p.state() != before {
		t.Errorf("got %v", err)
	}
}

// TestPushAsMemberServerIsAhead has a colleague who pushed to the branch during the check, and then
// commits that merge, that conflict, and that come after the member's.
func TestPushAsMemberServerIsAhead(t *testing.T) {
	p := newMemberPush(t)
	work := p.commit(p.member, memberRef, "a.txt", "a\n")
	theirs := ""
	p.check = func(string, WorkRepository, string) error {
		if theirs == "" {
			theirs = p.push(memberRef, "b.txt", "b\n")
		}
		return nil
	}
	p.work.Base = ""
	p.fails(ErrMemberMoved)
	pushed := p.pushes()
	if got := run(t, p.member, "show", "--no-patch", "--format=%P"); got != work+" "+theirs || subjects(pushed) != "change a, Merge commit '"+theirs+"' into "+memberRef {
		t.Errorf("the merge has the parents %s, and the commits are %s", got, subjects(pushed))
	}

	p.work.Reported = pushed.Head
	run(t, p.colleague, "pull", "--quiet", "--ff-only", "origin", memberRef)
	theirs = p.push(memberRef, "b.txt", "of the colleague\n")
	mine := p.commit(p.member, memberRef, "b.txt", "of the work\n")
	p.behind(theirs)
	run(t, p.member, "reset", "--quiet", "--hard", mine+"^")
	if merged, err := p.merge(); err != nil || merged.Head != theirs {
		t.Errorf("merged %+v, %v", merged, err)
	}
	p.at(p.member, memberRef, theirs)
}

// TestPushAsMemberAfterAPull has a member who pulled what a colleague pushed, in each way, or qory
// that merges it: the check and the result have the member's work alone.
func TestPushAsMemberAfterAPull(t *testing.T) {
	for name, pull := range map[string][]string{"merge": {"--no-rebase", "--no-edit"}, "rebase": {"--rebase"}, "of qory": nil} {
		for _, merged := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s after a merge of the base %t", name, merged), func(t *testing.T) {
				p := newMemberPush(t)
				p.commit(p.member, memberRef, "a.txt", "a\n")
				if merged {
					// The push of the merge fails, so it is in the checkout alone.
					p.push("main", "sub/a.txt", "of the base\n")
					hook := filepath.Join(strings.TrimPrefix(p.server, "file://"), "hooks", "pre-receive")
					write(t, hook, "#!/bin/sh\nexit 1\n")
					if err := os.Chmod(hook, 0o755); err != nil {
						t.Fatal(err)
					}
					if _, err := p.try(); err == nil || p.work.Merged == "" {
						t.Fatalf("got %v", err)
					}
					if err := os.Remove(hook); err != nil {
						t.Fatal(err)
					}
				}
				p.push(memberRef, "b.txt", "KEY\n")
				theirs := p.push(memberRef, "c.txt", "c\n")
				if pull != nil {
					p.work.Pulled = theirs
					run(t, p.member, slices.Concat([]string{"pull", "--quiet"}, pull, []string{p.server, memberRef})...)
				} else if _, err := p.merge(); err != nil {
					t.Fatal(err)
				}
				p.check = func(clone string, r WorkRepository, head string) error {
					paths, err := ChangedPaths(t.Context(), os.Environ(), clone, r, head)
					if err != nil || slices.Contains(paths, "b.txt") || slices.Contains(paths, "c.txt") || slices.Contains(paths, "sub/a.txt") {
						t.Errorf("changed %v, %v", paths, err)
					}
					find, err := FindKey(t.Context(), os.Environ(), clone, r, head, func(line string) string {
						if strings.Contains(line, "KEY") {
							return "key"
						}
						return ""
					})
					if err != nil || find != nil {
						t.Errorf("found %+v, %v", find, err)
					}
					return nil
				}
				if got := subjects(p.pushes()); !strings.Contains(got, "change a") || strings.Contains(got, "KEY") || strings.Contains(got, "change c") {
					t.Errorf("the commits are %s", got)
				}
			})
		}
	}
}

// TestPushAsMemberAfterAPullAlone has a member with no work, and a colleague who pushed: nothing is
// pushed.
func TestPushAsMemberAfterAPullAlone(t *testing.T) {
	p := newMemberPush(t)
	theirs := p.push(memberRef, "b.txt", "b\n")
	defer func() { p.at(p.member, memberRef, theirs) }()
	if got := p.pushesNothing(); got.Head != "" || p.checked != "" {
		t.Errorf("checked %q, pushed %+v", p.checked, got)
	}
}

// TestPushAsMemberHeld has a base that moved and is held.
func TestPushAsMemberHeld(t *testing.T) {
	p := newMemberPush(t)
	p.push("main", "app.txt", "of the base\n")
	p.work.Held = true
	if got := p.pushesNothing(); got.Head != "" {
		t.Errorf("pushed %+v", got)
	}
	work := p.commit(p.member, memberRef, "app.txt", "of the work\n")
	if got := p.pushes(); got.Head != work || got.Conflicts != nil {
		t.Errorf("pushed %+v", got)
	}
}

// TestPushAsMemberSwitchedDuringTheCheck has a checkout that is on main when the merge of the
// base is made: main stays where it is, and nothing is pushed.
func TestPushAsMemberSwitchedDuringTheCheck(t *testing.T) {
	p := newMemberPush(t)
	p.push("main", "sub/a.txt", "of the base\n")
	p.commit(p.member, memberRef, "a.txt", "a\n")
	p.check = func(string, WorkRepository, string) error {
		run(t, p.member, "switch", "--quiet", "main")
		return nil
	}
	if _, err := p.try(); !errors.Is(err, ErrMemberBranch) || p.atServer(memberRef) != "" {
		t.Errorf("got %v, and the server has %s", err, p.atServer(memberRef))
	}
	p.at(p.member, "main", p.head)
}

// TestPushAsMemberTellsTheBaseOfTheCheck has a check after a merge of the base: the base is the
// one that was merged, and not the one of the take.
func TestPushAsMemberTellsTheBaseOfTheCheck(t *testing.T) {
	p := newMemberPush(t)
	base := p.push("main", "sub/a.txt", "of the base\n")
	want := p.head
	p.check = func(_ string, r WorkRepository, _ string) error {
		if got, start := r.MemberBase(); got.Commit != want || got.Tree != run(t, p.colleague, "rev-parse", want+"^{tree}") || start != "" {
			t.Errorf("the base is %+v, want %s", got, want)
		}
		return nil
	}
	p.commit(p.member, memberRef, "a.txt", "a\n")
	p.work.Reported = p.pushes().Head
	want = base
	p.commit(p.member, memberRef, "a.txt", "b\n")
	p.pushes()
}

// TestPushAsMemberChecksEachEarlierMerge has two commits of the member with qory's merge of the base
// between them, of a run before: the check gets them apart, and what the merge brought.
func TestPushAsMemberChecksEachEarlierMerge(t *testing.T) {
	p := newMemberPush(t)
	p.commit(p.member, memberRef, "a.txt", "a\n")
	first := p.push("main", "sub/a.txt", "of the base\n")
	if _, err := p.merge(); err != nil {
		t.Fatal(err)
	}
	merge := p.work.Merged
	p.work.Merged = ""
	for _, last := range []string{merge, p.commit(p.member, memberRef, "b.txt", "b\n")} {
		run(t, p.member, "reset", "--quiet", "--hard", last)
		var checked []string
		p.check = func(_ string, r WorkRepository, head string) error {
			checked = append(checked, short(r.Commit)+" "+short(head))
			base, start := r.MemberBase()
			if head == merge && (base.Commit != p.head || run(t, p.member, "rev-parse", start+"^{tree}") != run(t, p.member, "rev-parse", merge+"^{tree}")) || head != merge && (base.Commit != first || start != "") {
				t.Errorf("the check up to %s has the base %+v and the merge %s", short(head), base, start)
			}
			return nil
		}
		if _, err := p.merge(); err != nil {
			t.Fatal(err)
		}
		want := []string{short(p.head) + " " + short(merge)}
		if last != merge {
			want = append(want, short(merge)+" "+short(last))
		}
		if !slices.Equal(checked, want) {
			t.Errorf("the checks are %q, want %q", checked, want)
		}
	}
}

// TestPushAsMemberTrustsNoObject has other bytes in a commit of the base branch, which the member
// fetched before: the check of the plan would take the base from it.
func TestPushAsMemberTrustsNoObject(t *testing.T) {
	p := newMemberPush(t)
	base := p.push("main", "sub/a.txt", "of the base\n")
	p.commit(p.member, memberRef, "a.txt", "a\n")
	run(t, p.member, "fetch", "--quiet", p.server, "main")
	p.plant(base, "commit", run(t, p.member, "cat-file", "commit", base)+"\nplanted\n")
	p.failsAs(damagedCommit(base))
	if p.checked != "" {
		t.Errorf("checked %q", p.checked)
	}
}

// TestPushAsMemberTrustsNoObjectOfAShallowClone has the same in a shallow clone, in a pack of the
// checkout, which each git reads before the history that qory fetched.
func TestPushAsMemberTrustsNoObjectOfAShallowClone(t *testing.T) {
	p := newMemberPush(t, "--depth=1")
	base := p.push("main", "sub/a.txt", "of the base\n")
	p.commit(p.member, memberRef, "a.txt", "a\n")
	run(t, p.member, "fetch", "--quiet", p.server, "main")
	p.plant(base, "commit", run(t, p.member, "cat-file", "commit", base)+"\nplanted\n")
	list := filepath.Join(t.TempDir(), "list")
	write(t, list, base+"\n")
	run(t, p.member, "-c", "alias.pack=!git pack-objects --quiet .git/objects/pack/pack <'"+list+"'", "pack")
	p.failsAs(damagedCommit(base))
	if p.checked != "" {
		t.Errorf("checked %q", p.checked)
	}
}

// TestPushAsMemberTrustsNoStart has a repository with no base branch, and other bytes in the commit
// at which the work started: the check of the plan takes the changes since it.
func TestPushAsMemberTrustsNoStart(t *testing.T) {
	p := newMemberPush(t)
	run(t, p.colleague, "switch", "--quiet", "-C", memberRef, p.head)
	start := p.push(memberRef, "a.txt", "a\n")
	run(t, p.member, "pull", "--quiet", "--ff-only", p.server, memberRef)
	p.commit(p.member, memberRef, "a.txt", "b\n")
	p.work.Base, p.work.Start = "", start
	p.plant(start, "commit", run(t, p.member, "cat-file", "commit", start)+"\nplanted\n")
	p.failsAs(damagedCommit(start))
	if p.checked != "" {
		t.Errorf("checked %q", p.checked)
	}
}

// damagedCommit is whether an error of a push says that the copy of commit is damaged.
func damagedCommit(commit string) func(error) bool {
	return func(err error) bool {
		var git *MemberGitError
		return errors.As(err, &git) && strings.Contains(git.Lines, "the copy of commit "+commit[:12]+" is damaged: ")
	}
}

// TestPushAsMemberWithNoBase has a repository with no base branch, in each kind of clone.
func TestPushAsMemberWithNoBase(t *testing.T) {
	for name, options := range map[string][]string{"whole": nil, "shallow": {"--depth=1"}, "partial": {"--filter=blob:none"}} {
		t.Run(name, func(t *testing.T) {
			p := newMemberPush(t, options...)
			p.work.Base = ""
			first := p.commit(p.member, memberRef, "a.txt", "a\n")
			if pushed := p.pushes(); pushed.Head != first || p.checked != short(p.head)+" "+short(first) {
				t.Errorf("checked %q, pushed %+v", p.checked, pushed)
			}
			p.work.Reported = first
			second := p.commit(p.member, memberRef, "a.txt", "b\n")
			if pushed := p.pushes(); pushed.Head != second || p.checked != short(first)+" "+short(second) {
				t.Errorf("checked %q, pushed %+v", p.checked, pushed)
			}
		})
	}
}

// TestPushAsMemberFindsAMovedSubmodule has a commit that moves a submodule, which the
// repository's .gitmodules says to ignore.
func TestPushAsMemberFindsAMovedSubmodule(t *testing.T) {
	p := newMemberPush(t)
	write(t, filepath.Join(p.member, ".gitmodules"), "[submodule \"library\"]\n\tpath = library\n\turl = ./library\n\tignore = all\n")
	run(t, p.member, "add", ".gitmodules")
	run(t, p.member, "update-index", "--add", "--cacheinfo", "160000,"+p.head+",library")
	run(t, p.member, "commit", "--quiet", "-m", "library")
	p.check = func(clone string, r WorkRepository, head string) error {
		if paths, err := ChangedPaths(t.Context(), os.Environ(), clone, r, head); err != nil || !slices.Equal(paths, []string{".gitmodules", "library"}) {
			t.Errorf("changed %v, %v", paths, err)
		}
		// A merge of the base counts from a commit that is not its parent.
		git := stepGit(noRemote, "")
		if path, err := firstChanged(t.Context(), git, clone, r.Commit, head, func(path string) bool { return path != ".gitmodules" }); err != nil || path != "library" {
			t.Errorf("between the two trees changed %q, %v", path, err)
		}
		return errChecked
	}
	p.fails(errChecked)
}

// TestAMembersGitStartsOutsideTheCheckout has a git that is the shim of a version manager, which
// runs what a file of its working folder, or of one above it, names. The checkout and the commits
// have that file. The member is in a sub-folder that the base branch deleted: it stays.
func TestAMembersGitStartsOutsideTheCheckout(t *testing.T) {
	p := newMemberPush(t)
	tools := t.TempDir()
	ran := filepath.Join(tools, "ran")
	p.commit(p.member, memberRef, ".tool-versions", "echo \"$@\" >>'"+ran+"'\n")
	run(t, p.colleague, "switch", "--quiet", "main")
	run(t, p.colleague, "rm", "--quiet", "-r", "sub")
	p.push("main", "app.txt", "of the base\n")
	p.work.Dir = filepath.Join(p.member, "sub")
	write(t, filepath.Join(p.member, "left.txt"), "left\n")
	real, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(tools, "git"), "#!/bin/sh\nfor f in ./.tool-versions ../.tool-versions; do [ ! -f $f ] || . $f; done\nexec '"+real+"' \"$@\"\n")
	if err := os.Chmod(filepath.Join(tools, "git"), 0o755); err != nil {
		t.Fatal(err)
	}
	path := os.Getenv("PATH")
	t.Setenv("PATH", tools+string(filepath.ListSeparator)+path)
	p.check = func(clone string, r WorkRepository, head string) error {
		_, err := ChangedPaths(hostgit.FromRoot(t.Context()), os.Environ(), clone, r, head)
		return err
	}
	if _, err := MemberRemotes(t.Context(), p.work.Place); err != nil {
		t.Error(err)
	}
	if _, _, err := p.work.Place.Uncommitted(); err != nil {
		t.Error(err)
	}
	if err := CommitAsMember(t.Context(), p.work.Place, memberRef, p.work.Merge, "left"); err != nil {
		t.Error(err)
	}
	if _, err := p.try(); err != nil {
		t.Error(err)
	}
	if left, err := os.ReadDir(p.work.Dir); err != nil || len(left) > 0 {
		t.Errorf("the sub-folder has %v, %v", left, err)
	}
	t.Setenv("PATH", path)
	if calls, err := os.ReadFile(ran); err == nil {
		t.Errorf("the file of the checkout ran for\n%s", calls)
	}
}

// TestShownWithinMasksBeforeItCuts has a key across the place where a line is cut.
func TestShownWithinMasksBeforeItCuts(t *testing.T) {
	key := "ghp_" + strings.Repeat("aB3dE5fG7h", 3) + "aB3dE5"
	for n := 150; n < 310; n += 5 {
		if got := shownWithin([]string{strings.Repeat("x ", n/2) + key}, 1); strings.Contains(got, "ghp_") {
			t.Fatalf("after %d characters the line is %s", n, got)
		}
	}
}

// TestPushAsMemberGuardsTheBranch has the branches that qory never pushes to, and a person's
// branch of a change request.
func TestPushAsMemberGuardsTheBranch(t *testing.T) {
	p := newMemberPush(t)
	for i, c := range []struct {
		branch, base string
		listed, ok   bool
	}{
		{"main", "main", false, false}, {"main", "", true, false}, {"feature", "main", false, false},
		{memberRef, memberRef, false, false}, {memberRef, memberRef, true, false}, {"feature", "main", true, true},
	} {
		p.commit(p.member, c.branch, "a.txt", fmt.Sprintln(i))
		p.work.Branch, p.work.Base, p.work.Listed = c.branch, c.base, c.listed
		before := p.atServer("*")
		_, err := p.try()
		if (err == nil) != c.ok || (p.atServer("*") != before) != c.ok {
			t.Errorf("%+v: got %v", c, err)
		}
	}
	run(t, p.member, "switch", "--quiet", "main")
	p.fails(ErrMemberBranch)
}

// TestPushAsMemberManyCommits has more commits than a report takes.
func TestPushAsMemberManyCommits(t *testing.T) {
	p := newMemberPush(t)
	for i := range 23 {
		p.commit(p.member, memberRef, "a.txt", fmt.Sprintf("%d\n", i))
	}
	got := p.pushes()
	if len(got.Commits) != 20 || got.Commits[0].Subject != "change 3" || got.Commits[19].Commit != got.Head {
		t.Errorf("the commits are %s", subjects(got))
	}
}

// TestPushAsMemberStartsNoProgram has a checkout whose configuration names hooks, filters and
// other programs: none starts, in the commit, the push, the merge or the opening of a merge.
func TestPushAsMemberStartsNoProgram(t *testing.T) {
	p := newMemberPush(t)
	ran := filepath.Join(t.TempDir(), "ran")
	program := filepath.Join(t.TempDir(), "program")
	write(t, program, "#!/bin/sh\necho \"$0 $*\" >>"+ran+"\ncat\n")
	if err := os.Chmod(program, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, event := range []string{"pre-commit", "commit-msg", "post-commit", "pre-push", "post-merge", "post-checkout", "post-index-change", "reference-transaction"} {
		hook := filepath.Join(p.member, ".git", "hooks", event)
		write(t, hook, "#!/bin/sh\necho "+event+" >>"+ran+"\n")
		if err := os.Chmod(hook, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, kv := range [][2]string{
		{"filter.a.smudge", program}, {"filter.a.clean", program}, {"filter.p.process", program}, {"core.fsmonitor", program},
		{"commit.gpgSign", "true"}, {"push.gpgSign", "true"}, {"gpg.program", program}, {"merge.verifySignatures", "true"},
		{"core.sshCommand", program}, {"credential.helper", "!" + program}, {"remote.origin.receivepack", program},
		{"merge.default", "evil"}, {"merge.evil.driver", program + " %A"}, {"core.editor", program}, {"diff.external", program},
	} {
		run(t, p.member, "config", "--file", filepath.Join(p.member, ".git", "config"), kv[0], kv[1])
	}
	base := p.push("main", "app.txt", "of the base\n", "x.a", "1\n", "sub/a.txt", "b\n")
	write(t, filepath.Join(p.member, ".gitattributes"), "*.a filter=a\n*.p filter=p\n")
	write(t, filepath.Join(p.member, "y.a"), "1\n")
	write(t, filepath.Join(p.member, "y.p"), "1\n")
	_ = os.Remove(ran)
	step := func(name string) {
		t.Helper()
		if b, err := os.ReadFile(ran); err == nil {
			t.Errorf("%s started\n%s", name, b)
			_ = os.Remove(ran)
		}
	}
	if err := CommitAsMember(t.Context(), p.work.Place, memberRef, MemberMerge{}, "left"); err != nil {
		t.Fatal(err)
	}
	step("the commit")
	pushed, err := p.try()
	if err != nil {
		t.Fatal(err)
	}
	step("the push with a merge")
	p.work.Reported = pushed.Head
	write(t, filepath.Join(p.member, "app.txt"), "of the work\n")
	if err := CommitAsMember(t.Context(), p.work.Place, memberRef, MemberMerge{}, "left"); err != nil {
		t.Fatal(err)
	}
	base = p.push("main", "app.txt", "of the base again\n", "x.a", "2\n")
	if pushed, err = p.try(); err != nil || pushed.BaseCommit != base {
		t.Fatalf("got %+v, %v", pushed, err)
	}
	step("the push with a conflict")
	if _, err := OpenMergeAsMember(t.Context(), p.work, base); err != nil {
		t.Fatal(err)
	}
	step("opening the merge")
}

// TestPushAsMemberInAWorktree has a linked working tree, whose .git is a file, and a folder of
// the repository that the member works in.
func TestPushAsMemberInAWorktree(t *testing.T) {
	p := newMemberPush(t)
	run(t, p.member, "switch", "--quiet", "main")
	tree := filepath.Join(t.TempDir(), "tree")
	run(t, p.member, "worktree", "add", "--quiet", tree, memberRef)
	place, err := checkout.PlaceOf(filepath.Join(tree, "sub"))
	if err != nil {
		t.Fatal(err)
	}
	p.member = tree
	p.work.Place, p.work.Dir = place, filepath.Join(tree, "sub")
	base := p.push("main", "app.txt", "of the base\n")
	write(t, filepath.Join(tree, "app.txt"), "of the work\n")
	p.commitLeft()
	if pushed := p.pushes(); pushed.BaseCommit != base {
		t.Fatalf("pushed %+v", pushed)
	}
	if p.work.Merge, err = OpenMergeAsMember(t.Context(), p.work, base); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(tree, "app.txt"), "of both\n")
	p.commitLeft()
	if got := run(t, tree, "rev-list", "--parents", "--max-count=1", "HEAD"); len(strings.Fields(got)) != 3 {
		t.Errorf("the merge is %s", got)
	}
}
