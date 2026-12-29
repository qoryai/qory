//go:build unix

package preparation

import (
	"bytes"
	"compress/zlib"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"

	"github.com/qoryai/qory/internal/checkout"
	"github.com/qoryai/qory/internal/member"
)

const (
	memberRef  = "qory/wi_8Kx2mQ4vT9"
	memberHost = "git.example.com"
)

// memberSwitch is a server with the repository acme/app, a colleague's clone of it, and the
// member's checkout, both on main.
type memberSwitch struct {
	t                       *testing.T
	colleague, member, head string
	branch                  *WorkBranch
	listed                  []Listed
	// server is the address of the repository at the server, and ctx that of the switches.
	server string
	ctx    context.Context
	// note is what the last switch says, and tree the folder of the target version.
	note, tree string
	// pushes is whether the session pushes.
	pushes bool
}

// newMemberSwitch makes the checkout with a clone that has options.
func newMemberSwitch(t *testing.T, options ...string) *memberSwitch {
	t.Helper()
	needGit(t)
	base := t.TempDir()
	remote(t, base, "acme/app", "main", map[string]string{"app.txt": "one\n", ".gitignore": "*.log\n", "sub/a.txt": "a\n"})
	server := filepath.Join(base, "acme", "app.git")
	run(t, server, "config", "uploadpack.allowFilter", "true")
	s := &memberSwitch{t: t, colleague: filepath.Join(t.TempDir(), "colleague"), member: filepath.Join(t.TempDir(), "app"),
		branch: &WorkBranch{Ref: memberRef, Place: memberRef, Collection: "R_1"}, server: "file://" + server, ctx: t.Context()}
	run(t, base, "clone", "--quiet", s.server, s.colleague)
	s.clone(options...)
	s.head = run(t, s.member, "rev-parse", "HEAD")
	return s
}

// clone makes the member's checkout. No test runs the person's ssh.
func (s *memberSwitch) clone(options ...string) {
	s.t.Helper()
	s.t.Setenv("GIT_SSH_COMMAND", "false")
	run(s.t, s.t.TempDir(), slices.Concat([]string{"clone", "--quiet"}, options, []string{s.server, s.member})...)
	run(s.t, s.member, "config", "remote.origin.url", "https://"+memberHost+"/acme/app.git")
	run(s.t, s.member, "config", "remote.origin.pushurl", s.server)
}

// commit commits the files, a name and a content by turns, on the branch ref in dir.
func (s *memberSwitch) commit(dir, ref string, files ...string) string {
	s.t.Helper()
	if run(s.t, dir, "branch", "--list", ref) == "" {
		run(s.t, dir, "switch", "--quiet", "-c", ref)
	} else {
		run(s.t, dir, "switch", "--quiet", ref)
	}
	for i := 0; i < len(files); i += 2 {
		write(s.t, filepath.Join(dir, files[i]), files[i+1])
	}
	run(s.t, dir, "add", "-A")
	run(s.t, dir, "commit", "--quiet", "-m", "change "+strings.TrimSpace(files[1]))
	return run(s.t, dir, "rev-parse", "HEAD")
}

// push is a commit of the colleague that is at the server.
func (s *memberSwitch) push(ref string, files ...string) string {
	s.t.Helper()
	id := s.commit(s.colleague, ref, files...)
	run(s.t, s.colleague, "push", "--quiet", "origin", ref)
	return id
}

// fixThis begins the refusals of a checkout, with the cause below.
const fixThis = "Fix this in your checkout, then take it again:\n"

// landed is commit as a run pushed it to the work item's branch.
func landed(commit string) []Landed {
	return []Landed{{System: memberHost, Path: "acme/app", Commit: commit, Collection: "R_1", WritePath: memberRef}}
}

func (s *memberSwitch) switchIn(dir string) (WorkRepository, error) {
	s.t.Helper()
	place, err := checkout.PlaceOf(dir)
	if err != nil {
		s.t.Fatal(err)
	}
	return s.switchAt(place, dir)
}

func (s *memberSwitch) switchAt(place checkout.Place, dir string) (WorkRepository, error) {
	s.t.Helper()
	cache := s.t.TempDir()
	remotes, err := MemberRemotes(s.t.Context(), place)
	if err != nil {
		s.t.Fatal(err)
	}
	from, ok := FittingRemote(remotes, memberHost, "acme/app")
	if !ok {
		s.t.Fatalf("no remote fits: %+v", remotes)
	}
	trees := s.t.TempDir()
	r, target, note, err := SwitchAsMember(s.ctx, place, from, dir, cache, trees, Target{System: memberHost, Path: "acme/app", Version: s.head, Branch: s.branch, Listed: s.listed}, func(string) (bool, error) { return s.pushes, nil })
	if left, _ := os.ReadDir(cache); len(left) != 0 {
		s.t.Errorf("the cache keeps %v", left)
	}
	s.note, s.tree = note, filepath.Join(trees, target)
	return r, err
}

// to switches the checkout and checks that it is clean on ref, "" for none, at commit.
func (s *memberSwitch) to(ref, commit string) WorkRepository {
	s.t.Helper()
	r, err := s.switchIn(s.member)
	if err != nil {
		s.t.Fatal(err)
	}
	s.at(s.member, ref, commit)
	if r.Commit != commit || r.Start != commit {
		s.t.Errorf("the result has %s and %s, want %s", r.Commit, r.Start, commit)
	}
	return r
}

func (s *memberSwitch) at(dir, ref, commit string) {
	s.t.Helper()
	if got := run(s.t, dir, "branch", "--show-current"); got != ref {
		s.t.Errorf("the checkout is on %q, want %q", got, ref)
	}
	if got := run(s.t, dir, "rev-parse", "HEAD"); got != commit {
		s.t.Errorf("the checkout is at %s, want %s", got, commit)
	}
	if got := run(s.t, dir, "status", "--porcelain"); got != "" {
		s.t.Errorf("the checkout has changes:\n%s", got)
	}
}

// state is what a refused switch must leave as it was.
func (s *memberSwitch) state() string {
	return strings.Join([]string{run(s.t, s.member, "for-each-ref"), run(s.t, s.member, "rev-parse", "HEAD"), run(s.t, s.member, "branch", "--show-current"),
		run(s.t, s.member, "status", "--porcelain"), run(s.t, s.member, "config", "--local", "--list")}, "\n--\n")
}

// refused switches the checkout, and checks the error and that nothing changed.
func (s *memberSwitch) refused(want string) error {
	s.t.Helper()
	before := s.state()
	_, err := s.switchIn(s.member)
	if err == nil || err.Error() != want {
		s.t.Errorf("got\n%v\nwant\n%s", err, want)
	}
	if after := s.state(); after != before {
		s.t.Errorf("the refusal changed\n%s\nto\n%s", before, after)
	}
	return err
}

func short(commit string) string { return commit[:7] }

// TestSwitchAsMemberMakesTheBranch has the first session: the branch starts at the target
// version, also when the main branch moved, and the checkout keeps its remote and its config.
func TestSwitchAsMemberMakesTheBranch(t *testing.T) {
	s := newMemberSwitch(t)
	s.push("main", "app.txt", "later\n")
	config := run(t, s.member, "config", "--local", "--list")
	r := s.to(memberRef, s.head)
	if got := run(t, s.member, "config", "--local", "--list"); got != config {
		t.Errorf("the configuration is\n%s\nwant\n%s", got, config)
	}
	if r.DefaultBranch != "main" || s.branch.Base == nil || s.branch.Base.Commit != s.head || s.branch.Base.Tree != run(t, s.member, "rev-parse", s.head+"^{tree}") {
		t.Errorf("the result is %+v, with the base %+v", r, s.branch.Base)
	}
	if got := run(t, s.colleague, "ls-remote", "origin", "refs/heads/"+memberRef); got != "" {
		t.Errorf("the server has %s", got)
	}
	// The next take, with a newer target version, moves a branch with no commits forward.
	s.head = run(t, s.colleague, "rev-parse", "main")
	s.to(memberRef, s.head)
}

// TestSwitchAsMemberTakesTheBranchOfTheServer has a branch with a run's commit and one of a
// person on top.
func TestSwitchAsMemberTakesTheBranchOfTheServer(t *testing.T) {
	s := newMemberSwitch(t)
	s.branch.Pushed = landed(s.push(memberRef, "app.txt", "two\n"))
	person := s.push(memberRef, "new.txt", "three\n")
	s.to(memberRef, person)
	if got := run(t, s.member, "status", "--short", "--branch"); got != "## "+memberRef+"...origin/"+memberRef {
		t.Errorf("the status is %s", got)
	}
	if s.branch.Base.Commit != s.head {
		t.Errorf("the base is %s, want %s", s.branch.Base.Commit, s.head)
	}
	s.to(memberRef, person)

	next := s.push(memberRef, "app.txt", "four\n")
	s.to(memberRef, next)
	run(t, s.member, "switch", "--quiet", "main")
	next = s.push(memberRef, "app.txt", "five\n")
	s.to(memberRef, next)
	if got := run(t, s.member, "rev-parse", "main"); got != s.head {
		t.Errorf("main moved to %s", got)
	}
}

// TestSwitchAsMemberKeepsTheMembersCommits has a branch of the member with commits that the
// start does not have.
func TestSwitchAsMemberKeepsTheMembersCommits(t *testing.T) {
	const own = "Push your branch " + memberRef + " or rename it, then take it again. Only you have:\n  "
	for name, on := range map[string]string{"on the branch": memberRef, "on main": "main"} {
		t.Run(name, func(t *testing.T) {
			s := newMemberSwitch(t)
			mine := s.commit(s.member, memberRef, "mine.txt", "mine\n")
			run(t, s.member, "switch", "--quiet", on)
			s.refused(own + short(mine) + " change mine")

			run(t, s.member, "push", "--quiet", "origin", memberRef)
			run(t, s.member, "switch", "--quiet", memberRef)
			more := s.commit(s.member, memberRef, "mine.txt", "more\n")
			run(t, s.member, "switch", "--quiet", on)
			s.refused(own + short(more) + " change more")

			s.commit(s.colleague, memberRef, "app.txt", "theirs\n")
			run(t, s.colleague, "push", "--quiet", "--force", "origin", memberRef)
			s.refused(own + short(more) + " change more\n  " + short(mine) + " change mine")
		})
	}
	t.Run("many", func(t *testing.T) {
		s := newMemberSwitch(t)
		for _, n := range []string{"1", "2", "3", "4", "5", "6", "7"} {
			s.commit(s.member, memberRef, "mine.txt", n)
		}
		_, err := s.switchIn(s.member)
		if err == nil || !strings.HasSuffix(err.Error(), " change 3\n  and 2 more") {
			t.Errorf("got %v", err)
		}
	})
	t.Run("on no branch", func(t *testing.T) {
		s := newMemberSwitch(t)
		run(t, s.member, "switch", "--quiet", "--detach")
		write(t, filepath.Join(s.member, "mine.txt"), "mine\n")
		run(t, s.member, "add", "-A")
		run(t, s.member, "commit", "--quiet", "-m", "mine")
		mine := run(t, s.member, "rev-parse", "HEAD")
		want := "Make a branch of your commits, then take it again. They are on none:\n  " + short(mine) + " mine"
		s.refused(want)
		s.branch = nil
		s.refused(want)
	})
	t.Run("of a cancelled run", func(t *testing.T) {
		s := newMemberSwitch(t)
		kept := s.push(memberRef, "app.txt", "kept\n")
		gone := s.push(memberRef, "app.txt", "gone\n")
		s.branch.Pushed, s.branch.Cancelled = landed(kept), landed(gone)
		s.to(memberRef, kept)
		run(t, s.member, "merge", "--quiet", "--ff-only", gone)
		s.refused("Rename your branch " + memberRef + ", then take it again: it has cancelled commits.\n  " + short(gone) + " change gone")
	})
}

// TestSwitchAsMemberGoesOnWithTheMembersCommits has a session that pushes: a branch with commits on
// top of what the server has goes on with them, also with qory's merges between them.
func TestSwitchAsMemberGoesOnWithTheMembersCommits(t *testing.T) {
	const goesOn, own = "Goes on with your commits:\n  ", "Push your branch " + memberRef + " or rename it, then take it again. Only you have:\n  "
	goes := func(s *memberSwitch, below, base, note string) {
		s.t.Helper()
		has := run(s.t, s.member, "rev-parse", memberRef)
		r, err := s.switchIn(s.member)
		if err != nil {
			s.t.Fatal(err)
		}
		s.at(s.member, memberRef, has)
		if r.Commit != has || r.Start != below || s.branch.Base == nil || s.branch.Base.Commit != base || s.note != note {
			s.t.Errorf("the result is %+v, with the base %+v and the note %q; want %s, %s, %s and %q", r, s.branch.Base, s.note, has, below, base, note)
		}
	}
	for name, options := range map[string][]string{"a clone": nil, "a shallow clone": {"--depth=1", "--no-single-branch"}} {
		t.Run(name, func(t *testing.T) {
			s := newMemberSwitch(t, options...)
			s.pushes = true
			first := s.head
			mine := s.commit(s.member, memberRef, "mine.txt", "mine\n")
			run(t, s.member, "switch", "--quiet", "main")
			goes(s, first, first, goesOn+short(mine)+" change mine")

			// Its base has moved since, and the server does not have the branch.
			s.head = s.push("main", "app.txt", "later\n")
			goes(s, first, first, goesOn+short(mine)+" change mine")

			run(t, s.member, "push", "--quiet", "origin", memberRef)
			goes(s, mine, first, "")
			more := s.commit(s.member, memberRef, "mine.txt", "more\n")
			goes(s, mine, first, goesOn+short(more)+" change more")

			s.commit(s.colleague, memberRef, "app.txt", "theirs\n")
			run(t, s.colleague, "push", "--quiet", "--force", "origin", memberRef)
			s.refused(own + short(more) + " change more\n  " + short(mine) + " change mine")
		})
	}
	t.Run("with a merge of qory", func(t *testing.T) {
		s := newMemberSwitch(t)
		s.pushes = true
		s.commit(s.member, memberRef, "mine.txt", "mine\n")
		s.head = s.push("main", "app.txt", "later\n")
		s.mergeOfQory()
		has := run(t, s.member, "rev-parse", "HEAD")
		lines := strings.ReplaceAll(run(t, s.member, "log", "--format=%h %s", "HEAD", "--not", "origin/main"), "\n", "\n  ")
		goes(s, s.head, s.head, goesOn+lines)
		if got := run(t, s.member, "rev-parse", "HEAD"); got != has {
			t.Errorf("the branch is at %s, want %s", got, has)
		}
	})
	t.Run("on a cancelled commit", func(t *testing.T) {
		s := newMemberSwitch(t)
		s.pushes = true
		kept := s.push(memberRef, "app.txt", "kept\n")
		gone := s.push(memberRef, "app.txt", "gone\n")
		s.branch.Pushed, s.branch.Cancelled = landed(kept), landed(gone)
		s.to(memberRef, kept)
		run(t, s.member, "merge", "--quiet", "--ff-only", gone)
		mine := s.commit(s.member, memberRef, "mine.txt", "mine\n")
		s.refused(own + short(mine) + " change mine")
	})
	t.Run("on a cancelled commit that the server lost", func(t *testing.T) {
		s := newMemberSwitch(t)
		s.pushes = true
		gone := s.push(memberRef, "app.txt", "gone\n")
		s.branch.Cancelled = append(landed(strings.Repeat("a", 40)), landed(gone)...)
		run(t, s.member, "fetch", "--quiet", s.server, "+refs/heads/"+memberRef+":refs/heads/"+memberRef)
		run(t, s.colleague, "push", "--quiet", "origin", ":"+memberRef)
		s.refused("Rename your branch " + memberRef + ", then take it again: it has cancelled commits.\n  " + short(gone) + " change gone")
	})
}

// mergeOfQory merges main of the server into the member's branch as qory does.
func (s *memberSwitch) mergeOfQory() {
	s.t.Helper()
	run(s.t, s.member, "fetch", "--quiet", s.server, "+refs/heads/*:refs/remotes/origin/*")
	run(s.t, s.member, "merge", "--quiet", "--no-ff", "--no-commit", "origin/main")
	commit := exec.Command("git", "commit", "--quiet", "-m", memberMergeSubject+"main'")
	commit.Dir = s.member
	commit.Env = append(os.Environ(), "GIT_AUTHOR_NAME=qory", "GIT_AUTHOR_EMAIL="+commitEmail, "GIT_COMMITTER_NAME=qory", "GIT_COMMITTER_EMAIL="+commitEmail)
	if out, err := commit.CombinedOutput(); err != nil {
		s.t.Fatalf("%v\n%s", err, out)
	}
}

// TestSwitchAsMemberKeepsAnAmendedMerge has a merge of qory at the end of the branch: it goes, but
// not once the member amended it.
func TestSwitchAsMemberKeepsAnAmendedMerge(t *testing.T) {
	for _, amended := range []bool{false, true} {
		s := newMemberSwitch(t)
		s.pushes = true
		first := s.head
		s.to(memberRef, first)
		s.push("main", "app.txt", "later\n")
		s.mergeOfQory()
		if amended {
			write(t, filepath.Join(s.member, "app.txt"), "fixed\n")
			run(t, s.member, "commit", "--quiet", "--all", "--amend", "--no-edit")
		}
		want := first
		if amended {
			want = run(t, s.member, "rev-parse", "HEAD")
		}
		if _, err := s.switchIn(s.member); err != nil {
			t.Fatal(err)
		}
		s.at(s.member, memberRef, want)
	}
}

// TestSwitchAsMemberMissesACommit has a branch at the server that lost the commit of a run.
func TestSwitchAsMemberMissesACommit(t *testing.T) {
	s := newMemberSwitch(t)
	pushed := s.push(memberRef, "app.txt", "two\n")
	s.branch.Pushed = landed(pushed)
	want := fixThis + "  commit " + pushed[:12] + " of the branch " + memberRef + " is gone at the server"
	run(t, s.colleague, "push", "--quiet", "--delete", "origin", memberRef)
	s.refused(want)
	run(t, s.colleague, "reset", "--quiet", "--hard", s.head)
	s.push(memberRef, "app.txt", "other\n")
	s.refused(want)
}

// TestSwitchAsMemberReads has a stage that changes no code.
func TestSwitchAsMemberReads(t *testing.T) {
	s := newMemberSwitch(t)
	s.branch = nil
	s.to("main", s.head)
	old := s.head
	s.head = s.push("main", "app.txt", "later\n")
	s.to("", s.head)
	if got := run(t, s.member, "rev-parse", "main"); got != old {
		t.Errorf("main moved to %s", got)
	}
	// The commit is on no branch of the member, and no commit of theirs.
	s.head = s.push("main", "app.txt", "latest\n")
	s.to("", s.head)
}

// TestSwitchAsMemberInOtherCheckouts has the folders and the clones that people work in.
func TestSwitchAsMemberInOtherCheckouts(t *testing.T) {
	t.Run("another worktree", func(t *testing.T) {
		s := newMemberSwitch(t)
		other := filepath.Join(t.TempDir(), "other")
		run(t, s.member, "worktree", "add", "--quiet", "-b", memberRef, other)
		other, _ = filepath.EvalSymlinks(other)
		s.refused("Go on in " + other + " or remove that worktree: the branch " + memberRef + " is checked out there.")
		next := s.push(memberRef, "app.txt", "two\n")
		if _, err := s.switchIn(other); err != nil {
			t.Fatal(err)
		}
		s.at(other, memberRef, next)
		s.at(s.member, "main", s.head)
	})
	t.Run("a sub-folder that the branch does not have", func(t *testing.T) {
		s := newMemberSwitch(t)
		run(t, s.colleague, "switch", "--quiet", "-c", memberRef)
		run(t, s.colleague, "rm", "--quiet", "-r", "sub")
		next := s.push(memberRef, "app.txt", "two\n")
		sub := filepath.Join(s.member, "sub")
		if _, err := s.switchIn(sub); err != nil {
			t.Fatal(err)
		}
		s.at(s.member, memberRef, next)
		if _, err := os.Stat(sub); err != nil {
			t.Error(err)
		}
	})
	for name, options := range map[string][]string{"shallow": {"--depth=1"}, "partial": {"--filter=blob:none"}} {
		t.Run(name, func(t *testing.T) {
			s := newMemberSwitch(t)
			first := s.push(memberRef, "app.txt", "two\n", "sub/a.txt", "b\n")
			s.push("main", "app.txt", "main\n")
			s.push("main", "app.txt", "main again\n")
			s.member = filepath.Join(filepath.Dir(s.member), "clone")
			s.clone(options...)
			base := s.head
			s.head = run(t, s.member, "rev-parse", "HEAD")
			s.branch.Pushed = landed(first)
			s.to(memberRef, first)
			s.treeHas("app.txt", "main again\n")
			s.treeHas("sub/a.txt", "a\n")
			if s.branch.Base == nil || s.branch.Base.Commit != base || s.branch.Base.Tree != run(t, s.colleague, "rev-parse", base+"^{tree}") {
				t.Errorf("the base is %+v, want %s", s.branch.Base, base)
			}
			// The file has again the content of the older commit, which the clone never had.
			next := s.push(memberRef, "app.txt", "one\n")
			s.to(memberRef, next)
			if b, _ := os.ReadFile(filepath.Join(s.member, "app.txt")); string(b) != "one\n" {
				t.Errorf("app.txt has %q", b)
			}
			run(t, s.member, "fsck", "--connectivity-only")
		})
	}
}

// TestSwitchAsMemberChecksQory has a branch whose .qory is not the one of the target version.
func TestSwitchAsMemberChecksQory(t *testing.T) {
	s := newMemberSwitch(t)
	s.push(memberRef, "app.txt", "two\n")
	s.head = s.push("main", ".qory/qory.yaml", "harness: {}\n")
	want := fixThis + "  the branch " + memberRef + " at the server has another .qory than main"
	s.refused(want)
	s.push(memberRef, ".qory/qory.yaml", "other\n")
	s.refused(want)
}

// TestSwitchAsMemberKeepsAnIgnoredFile has an ignored file of the member that the branch
// would replace.
func TestSwitchAsMemberKeepsAnIgnoredFile(t *testing.T) {
	s := newMemberSwitch(t)
	run(t, s.colleague, "switch", "--quiet", "-c", memberRef)
	write(t, filepath.Join(s.colleague, "my.log"), "theirs\n")
	run(t, s.colleague, "add", "--force", "my.log")
	s.push(memberRef, "app.txt", "two\n")
	for _, on := range []string{"main", memberRef} {
		if on == memberRef {
			run(t, s.member, "switch", "--quiet", "--no-track", "-c", on)
		}
		write(t, filepath.Join(s.member, "my.log"), "mine\n")
		before := s.state()
		_, err := s.switchIn(s.member)
		if err == nil || !strings.HasPrefix(err.Error(), fixThis) || !strings.Contains(err.Error(), "\n  my.log\n") {
			t.Errorf("got %v", err)
		}
		if b, _ := os.ReadFile(filepath.Join(s.member, "my.log")); string(b) != "mine\n" {
			t.Errorf("my.log has %q", b)
		}
		if after := s.state(); on == "main" && !strings.HasPrefix(after, before) {
			t.Errorf("the refusal changed\n%s\nto\n%s", before, after)
		}
	}
}

// TestSwitchAsMemberOnAChangeRequest has the branch of a person, which merges another branch
// than the default one.
func TestSwitchAsMemberOnAChangeRequest(t *testing.T) {
	s := newMemberSwitch(t)
	base := s.push("release", "app.txt", "release\n")
	next := s.push("fix", "new.txt", "two\n")
	s.branch.Ref = "fix"
	s.listed = []Listed{{Dir: ".", Path: "acme/app", Ref: "!7", WritePath: "fix", BaseRefs: []string{"release"}, Collection: "R_1"}}
	r := s.to("fix", next)
	if !r.Listed || r.Ref != "fix" || r.BaseRef != "release" || s.branch.Base == nil || s.branch.Base.Commit != base {
		t.Errorf("the result is %+v, with the base %+v", r, s.branch.Base)
	}
	run(t, s.colleague, "push", "--quiet", "--delete", "origin", "fix")
	s.refused(fixThis + "  the branch fix is gone at the server")
}

// TestSwitchAsMemberNoRepository has a server that git cannot read, over https and over ssh.
func TestSwitchAsMemberNoRepository(t *testing.T) {
	s := newMemberSwitch(t)
	program, ran := ssh(t, "ssh")
	t.Setenv("GIT_SSH_COMMAND", program)
	setBase(t, t.TempDir())
	before := s.state()
	_, err := s.switchIn(s.member)
	if err == nil || !strings.HasPrefix(err.Error(), "Check that your git can read this repository, then take it again:\n  https://git.example.com/acme/app\n  fatal: ") {
		t.Errorf("got %v", err)
	}
	if ran() == "" {
		t.Error("ssh did not run")
	}
	if s.state() != before {
		t.Error("the refusal changed the checkout")
	}
}

// TestSwitchAsMemberStartsNoProgram has each program that the files of a checkout can name for
// a switch or a fetch, in .git/config, in .git/hooks and in a submodule.
func TestSwitchAsMemberStartsNoProgram(t *testing.T) {
	s := newMemberSwitch(t)
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(t.TempDir(), "gitconfig"))
	ran := filepath.Join(t.TempDir(), "ran")
	program := filepath.Join(t.TempDir(), "program")
	if err := os.WriteFile(program, []byte("#!/bin/sh\necho \"$0 $*\" >>"+ran+"\ncat\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	// A submodule, whose .git the agent changes.
	library := t.TempDir()
	run(t, library, "init", "--quiet", "-b", "main")
	write(t, filepath.Join(library, "a.txt"), "a\n")
	write(t, filepath.Join(library, ".gitattributes"), "* filter=sub\n")
	run(t, library, "add", "-A")
	run(t, library, "commit", "--quiet", "-m", "library")
	run(t, s.colleague, "-c", "protocol.file.allow=always", "submodule", "--quiet", "add", library, "library")
	run(t, s.colleague, "config", "--file", ".gitmodules", "submodule.library.ignore", "none")
	run(t, s.colleague, "config", "--file", ".gitmodules", "submodule.library.update", "checkout")
	s.head = s.push("main", ".gitattributes", "*.a filter=a\n*.p filter=p\n*.mine filter=mine\n", "x.a", "1\n", "x.p", "1\n", "x.mine", "1\n")
	run(t, s.member, "pull", "--quiet", "--ff-only", s.server, "main")
	run(t, s.member, "-c", "protocol.file.allow=always", "submodule", "--quiet", "update", "--init")
	run(t, filepath.Join(s.member, "library"), "config", "filter.sub.clean", program+" submodule")
	run(t, filepath.Join(s.member, "library"), "config", "core.fsmonitor", program)

	s.push(memberRef, "x.a", "2\n", "x.p", "2\n", "x.mine", "2\n")
	run(t, s.colleague, "-C", "library", "commit", "--quiet", "--allow-empty", "-m", "next")
	s.push(memberRef, "app.txt", "two\n")

	config := filepath.Join(s.member, ".git", "config")
	for _, kv := range [][2]string{
		{"filter.a.smudge", program + " smudge"}, {"filter.a.clean", program + " clean"},
		{"filter.p.process", program + " process"},
		{"filter.mine.smudge", program + " of the checkout"}, {"filter.mine.required", "true"},
		{"hook.h.command", program + " hook"}, {"hook.h.event", "post-checkout"},
		{"core.fsmonitor", program}, {"core.hooksPath", filepath.Dir(program)},
		{"merge.verifySignatures", "true"}, {"gpg.program", program}, {"branch." + memberRef + ".mergeOptions", "--verify-signatures"},
		{"core.sshCommand", program}, {"credential.helper", "!" + program}, {"core.askPass", program},
		{"remote.origin.uploadpack", program}, {"remote.origin.proxy", "http://127.0.0.1:1"}, {"remote.origin.vcs", "evil"}, {"core.gitProxy", program},
		{"submodule.recurse", "true"}, {"submodule.library.update", "!" + program}, {"diff.external", program}, {"core.pager", program},
	} {
		run(t, s.member, "config", "--file", config, kv[0], kv[1])
	}
	for _, event := range []string{"reference-transaction", "post-index-change", "post-merge"} {
		run(t, s.member, "config", "--file", config, "--add", "hook.h.event", event)
	}
	for _, event := range []string{"post-checkout", "reference-transaction", "post-index-change", "post-merge"} {
		for _, dir := range []string{filepath.Join(s.member, ".git", "hooks"), filepath.Dir(program)} {
			write(t, filepath.Join(dir, event), "#!/bin/sh\necho hook >>"+ran+"\n")
			if err := os.Chmod(filepath.Join(dir, event), 0o755); err != nil {
				t.Fatal(err)
			}
		}
	}
	// A git in a folder of the PATH that is in the checkout, as a relative entry.
	write(t, filepath.Join(s.member, ".git", "bin", "git"), "#!/bin/sh\necho git >>"+ran+"\n")
	if err := os.Chmod(filepath.Join(s.member, ".git", "bin", "git"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Chdir(s.member)
	// The member's filter of the same name.
	run(t, t.TempDir(), "config", "--global", "filter.mine.smudge", "sed s/2/two/")
	run(t, t.TempDir(), "config", "--global", "filter.mine.clean", "sed s/two/2/")

	path := os.Getenv("PATH")
	switchIt := func(step string) {
		t.Helper()
		t.Setenv("PATH", ".git/bin"+string(filepath.ListSeparator)+path)
		_, err := s.switchIn(s.member)
		t.Setenv("PATH", path)
		if err != nil {
			t.Fatal(err)
		}
		if b, err := os.ReadFile(ran); err == nil {
			t.Errorf("%s started\n%s", step, b)
			_ = os.Truncate(ran, 0)
		}
	}
	switchIt("the switch")
	if b, _ := os.ReadFile(filepath.Join(s.member, "x.mine")); string(b) != "two\n" {
		t.Errorf("the member's filter left %q", b)
	}
	place, err := checkout.PlaceOf(s.member)
	if err != nil {
		t.Fatal(err)
	}
	files, submodules, err := place.Uncommitted()
	if err != nil || len(submodules) != 1 || len(files) != 0 {
		t.Errorf("the switch left the changes %v and the submodules %v: %v", files, submodules, err)
	}

	s.push(memberRef, "x.a", "3\n", "x.p", "3\n")
	switchIt("moving the branch forward")
	s.branch = nil
	s.head = s.push("main", "x.a", "4\n", "x.p", "4\n")
	switchIt("the switch to a commit")
	if b, _ := os.ReadFile(filepath.Join(s.member, "x.a")); string(b) != "4\n" {
		t.Errorf("x.a has %q", b)
	}
}

// TestSwitchAsMemberReadsTheConfigurationAgain has a file that the configuration of the
// checkout includes, which the branch brings with a filter and a hook: the next git of the same
// switch starts neither.
func TestSwitchAsMemberReadsTheConfigurationAgain(t *testing.T) {
	s := newMemberSwitch(t)
	ran := filepath.Join(t.TempDir(), "ran")
	run(t, s.member, "config", "include.path", "../shared.gitconfig")
	s.push(memberRef, ".gitattributes", "*.a filter=a\n", "x.a", "1\n",
		"shared.gitconfig", "[filter \"a\"]\n\tsmudge = echo smudge >>"+ran+"\n[hook \"h\"]\n\tevent = post-index-change\n\tcommand = echo hook >>"+ran+"\n")
	run(t, s.member, "fetch", "--quiet", s.server, memberRef)
	run(t, s.member, "branch", "--quiet", memberRef, "FETCH_HEAD")
	next := s.push(memberRef, "x.a", "2\n")
	if _, err := s.switchIn(s.member); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(ran); err == nil {
		t.Errorf("the switch started\n%s", b)
	}
	if b, _ := os.ReadFile(filepath.Join(s.member, "x.a")); string(b) != "2\n" {
		t.Errorf("x.a has %q", b)
	}
	if got := strings.TrimSpace(run(t, s.member, "rev-parse", memberRef)); got != next {
		t.Errorf("the branch is at %s, want %s", got, next)
	}
}

// TestSwitchAsMemberStaysInTheCheckout has a .git that an agent put into the member's folder
// since, whose working tree is elsewhere.
func TestSwitchAsMemberStaysInTheCheckout(t *testing.T) {
	s := newMemberSwitch(t)
	sub, elsewhere := filepath.Join(s.member, "sub"), t.TempDir()
	place, err := checkout.PlaceOf(sub)
	if err != nil {
		t.Fatal(err)
	}
	next := s.push(memberRef, "app.txt", "two\n")
	run(t, sub, "init", "--quiet")
	run(t, sub, "config", "core.worktree", elsewhere)
	if _, err := s.switchAt(place, sub); err != nil {
		t.Fatal(err)
	}
	if got := run(t, s.member, "rev-parse", "HEAD"); got != next {
		t.Errorf("the checkout is at %s, want %s", got, next)
	}
	if left, _ := os.ReadDir(elsewhere); len(left) != 0 {
		t.Errorf("the switch wrote %v", left)
	}
}

// TestSwitchAsMemberWithBranchesOfOneName has two branches that differ in capitals alone.
func TestSwitchAsMemberWithBranchesOfOneName(t *testing.T) {
	s := newMemberSwitch(t)
	server := strings.TrimPrefix(s.server, "file://")
	other := s.push("other", "app.txt", "other\n")
	write(t, filepath.Join(server, "packed-refs"), s.head+" refs/heads/Fix/Login\n"+other+" refs/heads/fix/login\n"+s.head+" refs/heads/main\n")
	s.member = filepath.Join(t.TempDir(), "app")
	s.clone()
	s.to(memberRef, s.head)
}

// TestSwitchAsMemberStopsHalfWay has a filter of the member that fails on one of the files, and
// one that ends git, which leaves the lock of the index: git then says to remove it. The command
// of the text brings the checkout back, also from a folder in it, and keeps the member's drafts in .qory, with that
// folder ignored or not.
func TestSwitchAsMemberStopsHalfWay(t *testing.T) {
	s := newMemberSwitch(t)
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(t.TempDir(), "gitconfig"))
	run(t, t.TempDir(), "config", "--global", "filter.z.clean", "cat")
	run(t, t.TempDir(), "config", "--global", "filter.z.required", "true")
	next := s.push(memberRef, "app.txt", "two\n", "new.txt", "new\n", "z.z", "z\n", ".gitattributes", "*.z filter=z\n")
	place, err := checkout.PlaceOf(s.member)
	if err != nil {
		t.Fatal(err)
	}
	draft := filepath.Join(s.member, ".qory", "draft.md")
	write(t, draft, "draft\n")
	lock := filepath.Join(place.GitDir, "index.lock")
	work := s.branch
	for _, c := range []struct {
		name, smudge, exclude, fix, command, wrote string
		branch                                     *WorkBranch
	}{
		{name: "a branch", smudge: "echo no sign-in >&2; false", wrote: "no sign-in\n", branch: work, fix: "git stash -u -- ':!/.qory'", command: "git stash -u -- ':!/.qory'"},
		{name: "a commit", smudge: "echo no sign-in >&2; false", wrote: "no sign-in\n", fix: "git stash -u -- ':!/.qory'", command: "git stash -u -- ':!/.qory'"},
		{name: "a killed git", smudge: "kill -9 $PPID", branch: work,
			fix: "git stash -u -- ':!/.qory'", command: "rm '" + lock + "' && git stash -u -- ':!/.qory'"},
		{name: "an ignored .qory", smudge: "echo no sign-in >&2; false", wrote: "no sign-in\n", exclude: "/.qory\n", branch: work, fix: "git stash -u", command: "git stash -u"},
	} {
		t.Run(c.name, func(t *testing.T) {
			run(t, t.TempDir(), "config", "--global", "filter.z.smudge", c.smudge)
			write(t, filepath.Join(place.GitDir, "info", "exclude"), c.exclude)
			before := run(t, s.member, "status", "--porcelain")
			s.branch, s.head = c.branch, run(t, s.member, "rev-parse", "HEAD")
			if c.branch == nil {
				s.head = next
			}
			refs := run(t, s.member, "for-each-ref")
			_, err := s.switchIn(s.member)
			if want := "Run " + c.fix + ", then take it again: git stopped half-way.\n  " + c.wrote; err == nil || !strings.HasPrefix(err.Error(), want) {
				t.Errorf("got\n%v\nwant\n%s", err, want)
			}
			if got := run(t, s.member, "for-each-ref"); got != refs || run(t, s.member, "branch", "--show-current") != "main" {
				t.Errorf("the refs are\n%s\nwant\n%s", got, refs)
			}
			undo := exec.Command("sh", "-c", c.command)
			undo.Dir = filepath.Join(s.member, "sub")
			if out, err := undo.CombinedOutput(); err != nil {
				t.Fatalf("%s: %v\n%s", c.command, err, out)
			}
			if got := run(t, s.member, "status", "--porcelain"); got != before {
				t.Errorf("the checkout has the changes\n%s\nwant\n%s", got, before)
			}
			if b, _ := os.ReadFile(draft); string(b) != "draft\n" {
				t.Errorf("the draft has %q", b)
			}
			run(t, s.member, "stash", "drop", "--quiet")
		})
	}
	run(t, t.TempDir(), "config", "--global", "filter.z.smudge", "cat")
	s.branch, s.head = nil, next
	s.to("", next)
}

// TestSwitchAsMemberEndsWhatItStarted has a program that closes while git writes the files.
func TestSwitchAsMemberEndsWhatItStarted(t *testing.T) {
	s := newMemberSwitch(t)
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(t.TempDir(), "gitconfig"))
	pipes := t.TempDir()
	started, closed := filepath.Join(pipes, "started"), filepath.Join(pipes, "closed")
	for _, pipe := range []string{started, closed} {
		if err := syscall.Mkfifo(pipe, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	run(t, t.TempDir(), "config", "--global", "filter.w.smudge", "echo >'"+started+"'; read x <'"+closed+"'; cat")
	next := s.push(memberRef, "w.w", "w\n", ".gitattributes", "*.w filter=w\n")
	ctx, cancel := context.WithCancel(t.Context())
	s.ctx = ctx
	go func() {
		_, _ = os.ReadFile(started)
		cancel()
		_ = os.WriteFile(closed, []byte("\n"), 0o600)
	}()
	s.to(memberRef, next)
}

// TestSwitchAsMemberNamesAFilterThatIsOff has a filter in the configuration of the checkout
// alone, and one that the member's has too.
func TestSwitchAsMemberNamesAFilterThatIsOff(t *testing.T) {
	s := newMemberSwitch(t)
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(t.TempDir(), "gitconfig"))
	run(t, t.TempDir(), "config", "--global", "filter.lfs.smudge", "cat")
	run(t, s.member, "config", "filter.lfs.smudge", "cat")
	s.to(memberRef, s.head)
	if s.note != "" {
		t.Errorf("the note is %s", s.note)
	}
	run(t, s.member, "config", "filter.git-crypt.smudge", "cat")
	run(t, s.member, "config", "filter.git-crypt.clean", "cat")
	s.to(memberRef, s.head)
	if want := "The filter git-crypt is off here: files that need it stay as they are on the server."; s.note != want {
		t.Errorf("the note is %q, want %q", s.note, want)
	}
}

// TestSwitchAsMemberWithARequiredFilter has a filter that the checkout alone defines and
// requires, as git-crypt sets it up, and one that it does not require.
func TestSwitchAsMemberWithARequiredFilter(t *testing.T) {
	s := newMemberSwitch(t)
	s.push(memberRef, "app.txt", "two\n")
	run(t, s.member, "config", "filter.other.smudge", "cat")
	run(t, s.member, "config", "filter.git-crypt.smudge", "cat")
	const want = fixThis + "  the configuration of this checkout alone has the filter git-crypt"
	run(t, s.member, "config", "filter.git-crypt.required", "true")
	s.refused(want)
	run(t, s.member, "config", "filter.git-crypt.required", "Yes")
	s.refused(want)
	run(t, s.member, "config", "filter.git-crypt.required", "false")
	if _, err := s.switchIn(s.member); err != nil {
		t.Error(err)
	}
}

// TestSwitchAsMemberWithAnOldRef has a ref of a branch qory, which is gone at the server, in the
// place of the folder qory.
func TestSwitchAsMemberWithAnOldRef(t *testing.T) {
	s := newMemberSwitch(t)
	run(t, s.member, "update-ref", "refs/remotes/origin/qory", "HEAD")
	next := s.push(memberRef, "app.txt", "two\n")
	s.to(memberRef, next)
	s.to(memberRef, next)
}

// TestSwitchAsMemberWithoutTrees has a clone that leaves out the folders.
func TestSwitchAsMemberWithoutTrees(t *testing.T) {
	s := newMemberSwitch(t)
	s.member = filepath.Join(t.TempDir(), "app")
	s.clone("--filter=tree:0")
	s.refused(fixThis + "  the clone was made with --filter=tree:0")
}

// TestSwitchAsMemberStartRules has where the branch starts, and the documents that it stops on.
func TestSwitchAsMemberStartRules(t *testing.T) {
	const unread = "the answer (200) is not one of the contract: "
	version := func(commit string) []Repository {
		return []Repository{{System: memberHost, Path: "acme/app", Commit: commit}}
	}
	grouped := func(s *memberSwitch) {
		s.listed = []Listed{{Dir: ".", Path: "acme/app", Ref: "!7", WritePath: "qory/group", BaseRefs: []string{""}, Collection: "R_2", Grouped: true}}
		s.branch.Ref = "qory/group"
	}
	// first and second are commits of a run on the work item's branch at the server.
	for name, tt := range map[string]struct {
		change func(s *memberSwitch, first, second string)
		// start is where the branch starts: "target", "first" or "second"; err is the error in place of it.
		start, err string
	}{
		"nothing recorded":  {func(*memberSwitch, string, string) {}, "second", ""},
		"the version alone": {func(s *memberSwitch, first, _ string) { s.branch.Version = version(first) }, "second", ""},
		"the version, then a push": {func(s *memberSwitch, first, second string) {
			s.branch.Version, s.branch.Pushed = version(first), landed(second)
		}, "second", ""},
		"a cancelled push on the push": {func(s *memberSwitch, first, second string) {
			s.branch.Pushed, s.branch.Cancelled = landed(first), landed(second)
		}, "first", ""},
		"a cancelled push on the version": {func(s *memberSwitch, first, second string) {
			s.branch.Version, s.branch.Cancelled = version(first), landed(second)
		}, "first", ""},
		"a cancelled push, and a push after the version": {func(s *memberSwitch, first, second string) {
			s.branch.Version, s.branch.Pushed, s.branch.Cancelled = version(s.head), landed(first), landed(second)
		}, "first", ""},
		"a cancelled push alone": {func(s *memberSwitch, _, second string) { s.branch.Cancelled = landed(second) }, "target", ""},
		"approved without a commit, on a cancelled push": {func(s *memberSwitch, first, second string) {
			s.branch.Approved, s.branch.Pushed, s.branch.Cancelled = true, landed(first), landed(second)
		}, "target", ""},
		"no target version":                  {func(s *memberSwitch, _, _ string) { s.head = "" }, "second", ""},
		"a grouped branch that is not there": {func(s *memberSwitch, _, _ string) { grouped(s) }, "target", ""},
		"a grouped branch that lost its commit": {func(s *memberSwitch, first, _ string) {
			grouped(s)
			s.branch.Pushed = []Landed{{System: memberHost, Path: "acme/app", Commit: first, Collection: "R_2", WritePath: "qory/group"}}
		}, "", fixThis + "  commit FIRST of the branch qory/group is gone at the server"},
		"target_version":            {func(s *memberSwitch, _, _ string) { s.head = "main" }, "", unread + "target_version: main is no commit."},
		"a place that is no name":   {func(s *memberSwitch, _, _ string) { s.branch.Place = "qory/a..b" }, "", unread + "write_place: ref qory/a..b is no branch name."},
		"a place that is an option": {func(s *memberSwitch, _, _ string) { s.branch.Place = "--force" }, "", unread + "write_place: ref --force is no branch name."},
		"a place of the team":       {func(s *memberSwitch, _, _ string) { s.branch.Place = "main" }, "", unread + "write_place: branch main does not start with qory/."},
		"a branch that is no name": {func(s *memberSwitch, _, _ string) {
			grouped(s)
			s.listed[0].WritePath = "qory/a b"
		}, "", unread + "change request !7: write_path qory/a b is no branch name."},
		"the default branch": {func(s *memberSwitch, _, _ string) {
			run(s.t, s.colleague, "push", "--quiet", "origin", "main:qory/main")
			run(s.t, strings.TrimPrefix(s.server, "file://"), "symbolic-ref", "HEAD", "refs/heads/qory/main")
			s.branch.Ref, s.branch.Place = "qory/main", "qory/main"
		}, "", unread + "write_place: qory does not write to qory/main, a branch that changes merge into."},
	} {
		t.Run(name, func(t *testing.T) {
			s := newMemberSwitch(t)
			commits := map[string]string{"target": s.head, "first": s.push(memberRef, "app.txt", "first\n"), "second": s.push(memberRef, "app.txt", "second\n")}
			tt.change(s, commits["first"], commits["second"])
			if tt.err != "" {
				err := s.refused(strings.Replace(tt.err, "FIRST", commits["first"][:12], 1))
				if ofAnswer := (*member.UnreadError)(nil); errors.As(err, &ofAnswer) != strings.HasPrefix(tt.err, unread) {
					t.Errorf("the error is a %T", err)
				}
				return
			}
			if r := s.to(s.branch.Ref, commits[tt.start]); r.New != r.Grouped {
				t.Errorf("the result is %+v", r)
			}
		})
	}
}

func (s *memberSwitch) treeHas(file, want string) {
	s.t.Helper()
	if b, err := os.ReadFile(filepath.Join(s.tree, file)); err != nil || string(b) != want {
		s.t.Errorf("%s of the target version is %q, %v, want %q", file, b, err, want)
	}
}

// TestSwitchAsMemberWritesTheTargetVersion has a branch with another content than the target
// version, whose files go to a folder as they are committed: no filter of the member runs.
func TestSwitchAsMemberWritesTheTargetVersion(t *testing.T) {
	s := newMemberSwitch(t)
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(t.TempDir(), "gitconfig"))
	run(t, t.TempDir(), "config", "--global", "filter.big.smudge", "sed s/^/filtered/")
	s.head = s.push("main", ".gitattributes", "app.txt filter=big\n", "app.txt", "target\n")
	s.push(memberRef, "app.txt", "branch\n")
	if _, err := s.switchIn(s.member); err != nil {
		t.Fatal(err)
	}
	s.treeHas("app.txt", "target\n")
	s.treeHas("sub/a.txt", "a\n")
}

// TestMemberCheckoutAt has a checkout that is where the switch left it, or further, and one that
// is somewhere else.
func TestMemberCheckoutAt(t *testing.T) {
	s := newMemberSwitch(t)
	s.to(memberRef, s.head)
	place, err := checkout.PlaceOf(s.member)
	if err != nil {
		t.Fatal(err)
	}
	at := func(ref, start, want string, wantThere bool) {
		t.Helper()
		if head, there := MemberCheckoutAt(t.Context(), place, s.member, ref, start); there != wantThere || there && head != want {
			t.Errorf("%q at %s: got %s and %v, want %s and %v", ref, start, head, there, want, wantThere)
		}
	}
	at(memberRef, s.head, s.head, true)
	next := s.commit(s.member, memberRef, "app.txt", "work\n")
	at(memberRef, s.head, next, true)
	at("other", s.head, "", false)
	at("", next, next, true)
	at("", s.head, "", false)
	run(t, s.member, "reset", "--quiet", "--hard", s.head)
	at(memberRef, next, "", false)
	run(t, s.member, "switch", "--quiet", "--detach")
	at("", s.head, s.head, true)
}

// plant writes content as the object id of the checkout, as anyone who can write there can.
func (s *memberSwitch) plant(id, kind, content string) {
	s.t.Helper()
	var b bytes.Buffer
	z := zlib.NewWriter(&b)
	fmt.Fprintf(z, "%s %d\x00%s", kind, len(content), content)
	z.Close()
	object := filepath.Join(s.member, ".git", "objects", id[:2], id[2:])
	if err := os.MkdirAll(filepath.Dir(object), 0o755); err != nil {
		s.t.Fatal(err)
	}
	if err := os.Remove(object); err != nil && !errors.Is(err, fs.ErrNotExist) {
		s.t.Fatal(err)
	}
	if err := os.WriteFile(object, b.Bytes(), 0o444); err != nil {
		s.t.Fatal(err)
	}
}

// TestSwitchAsMemberTrustsNoObject has an object of the checkout with other bytes than its id
// says: a file of the target version, and a commit that the base of the branch rests on.
func TestSwitchAsMemberTrustsNoObject(t *testing.T) {
	fix := func(commit string) string {
		return fixThis + "  the copy of commit " + commit[:12] + " is damaged: "
	}
	for _, name := range []string{"file", "commit"} {
		t.Run(name, func(t *testing.T) {
			s := newMemberSwitch(t)
			first := s.push(memberRef, "app.txt", "first\n")
			second := s.push(memberRef, "app.txt", "second\n")
			target := s.push("main", "app.txt", "target\n")
			run(t, s.member, "fetch", "--quiet", s.server, memberRef, "main")
			before := run(t, s.member, "rev-parse", "HEAD")
			want := fix(target)
			if name == "file" {
				s.plant(run(t, s.member, "rev-parse", target+":app.txt"), "blob", "planted\n")
			} else {
				// The branch then seems to start at the target version.
				want = fix(first)
				content := run(t, s.member, "cat-file", "commit", first)
				s.plant(first, "commit", strings.Replace(content, "parent "+run(t, s.member, "rev-parse", first+"^"), "parent "+target, 1)+"\n")
			}
			s.head = target
			if _, err := s.switchIn(s.member); err == nil || !strings.HasPrefix(err.Error(), want) {
				t.Errorf("the error is %v, want %q", err, want)
			}
			if at := run(t, s.member, "rev-parse", "HEAD"); at != before || at == second {
				t.Errorf("the checkout went to %s", at)
			}
		})
	}
}

// TestSwitchAsMemberTakesNoForgedBase has the commit at which the branch left main with the first
// commit of the branch as its parent, so for git the branch left main one commit later, and that
// commit is no change of the branch. As it is, a branch that merged main has main's commit as base.
func TestSwitchAsMemberTakesNoForgedBase(t *testing.T) {
	for _, forged := range []bool{false, true} {
		t.Run(fmt.Sprintf("forged is %v", forged), func(t *testing.T) {
			s := newMemberSwitch(t)
			at := func(minute int) string {
				date := fmt.Sprintf("%d +0000", 1799053200+60*minute)
				t.Setenv("GIT_COMMITTER_DATE", date)
				return date
			}
			date := at(1)
			left := s.push("main", "app.txt", "left\n")
			run(t, s.colleague, "switch", "--quiet", "-C", memberRef, left)
			at(2)
			first := s.push(memberRef, "one.txt", "1\n")
			at(3)
			s.push(memberRef, "two.txt", "2\n")
			want := left
			if !forged {
				want = s.push("main", "main.txt", "main\n")
				run(t, s.colleague, "switch", "--quiet", memberRef)
				run(t, s.colleague, "-c", "user.name=Example", "-c", "user.email=example@example.com", "merge", "--quiet", "--no-edit", "main")
				run(t, s.colleague, "push", "--quiet", s.server, memberRef)
			}
			newer := at(4)
			s.head = s.push("main", "main.txt", "target\n")
			run(t, s.member, "fetch", "--quiet", s.server, memberRef, "main")
			if !forged {
				if _, err := s.switchIn(s.member); err != nil || s.branch.Base == nil || s.branch.Base.Commit != want {
					t.Errorf("the base is %+v, %v, want %s", s.branch.Base, err, want)
				}
				return
			}
			content := run(t, s.member, "cat-file", "commit", left)
			// git takes the newest commit first, so the forged one is newer than the first of the branch.
			forge := strings.NewReplacer("parent "+run(t, s.member, "rev-parse", left+"^"), "parent "+first, date, newer)
			s.plant(left, "commit", forge.Replace(content)+"\n")
			if _, err := s.switchIn(s.member); err == nil || !strings.HasPrefix(err.Error(), fixThis+"  the copy of commit ") {
				t.Errorf("the error is %v, and the base %+v, want %s", err, s.branch.Base, want)
			}
		})
	}
}

// TestSwitchAsMemberWithNoOneMergeBase has a branch that shares no commit with main, and one that
// merged main while main merged it: qory switches, and the branch has no base.
func TestSwitchAsMemberWithNoOneMergeBase(t *testing.T) {
	for _, name := range []string{"none", "two"} {
		t.Run(name, func(t *testing.T) {
			s := newMemberSwitch(t)
			theirs := func(args ...string) string {
				return run(t, s.colleague, append([]string{"-c", "user.name=Example", "-c", "user.email=example@example.com"}, args...)...)
			}
			if name == "none" {
				theirs("switch", "--quiet", "--orphan", memberRef)
				s.push(memberRef, "one.txt", "1\n")
			} else {
				ours := s.push("main", "main.txt", "main\n")
				theirs("switch", "--quiet", "-C", memberRef, s.head)
				first := s.push(memberRef, "one.txt", "1\n")
				theirs("merge", "--quiet", "--no-edit", ours)
				theirs("push", "--quiet", s.server, memberRef)
				theirs("switch", "--quiet", "main")
				theirs("merge", "--quiet", "--no-edit", first)
				theirs("push", "--quiet", s.server, "main")
				s.head = theirs("rev-parse", "main")
			}
			if _, err := s.switchIn(s.member); err != nil || s.branch.Base != nil {
				t.Errorf("the base is %+v, %v, want none", s.branch.Base, err)
			}
			if at, want := run(t, s.member, "rev-parse", "HEAD"), theirs("rev-parse", memberRef); at != want {
				t.Errorf("the checkout is at %s, want %s", at, want)
			}
		})
	}
}

// TestTargetAsMember writes the target version alone.
func TestTargetAsMember(t *testing.T) {
	s := newMemberSwitch(t)
	before := run(t, s.member, "rev-parse", "HEAD")
	next := s.push("main", "app.txt", "next\n")
	write(t, filepath.Join(s.member, "app.txt"), "mine\n")
	place, err := checkout.PlaceOf(s.member)
	if err != nil {
		t.Fatal(err)
	}
	remotes, err := MemberRemotes(t.Context(), place)
	if err != nil {
		t.Fatal(err)
	}
	from, _ := FittingRemote(remotes, memberHost, "acme/app")
	trees := t.TempDir()
	target, err := TargetAsMember(t.Context(), place, from, s.member, t.TempDir(), trees, Target{System: memberHost, Path: "acme/app", Version: next})
	if err != nil || target != next {
		t.Fatalf("got %s, %v, want %s", target, err, next)
	}
	s.tree = filepath.Join(trees, next)
	s.treeHas("app.txt", "next\n")
	if b, _ := os.ReadFile(filepath.Join(s.member, "app.txt")); string(b) != "mine\n" || run(t, s.member, "rev-parse", "HEAD") != before {
		t.Errorf("the checkout changed: %q", b)
	}
}

// TestReviewAsMember gets a commit of the branch and the newer of its two bases, with their files,
// in each kind of clone, and leaves the checkout as it is.
func TestReviewAsMember(t *testing.T) {
	for name, options := range map[string][]string{"full": nil, "shallow": {"--depth=1"}, "partial": {"--filter=blob:none"}} {
		t.Run(name, func(t *testing.T) {
			s := newMemberSwitch(t, options...)
			stored := s.head
			cut := s.push("main", "main.txt", "main\n")
			run(t, s.colleague, "switch", "--quiet", "-c", memberRef)
			commit := s.push(memberRef, "app.txt", "work\n")
			write(t, filepath.Join(s.member, "app.txt"), "mine\n")
			place, err := checkout.PlaceOf(s.member)
			if err != nil {
				t.Fatal(err)
			}
			remotes, err := MemberRemotes(t.Context(), place)
			if err != nil {
				t.Fatal(err)
			}
			from, _ := FittingRemote(remotes, memberHost, "acme/app")
			source, base, err := ReviewAsMember(t.Context(), place, from, s.member, t.TempDir(),
				MemberReview{System: memberHost, Path: "acme/app", Commit: commit, Stored: stored, Cut: cut})
			if err != nil || base != cut {
				t.Fatalf("the base is %s, %v, want %s", base, err, cut)
			}
			if !sameFolder(t, source, filepath.Join(s.member, ".git")) {
				t.Errorf("the source is %s", source)
			}
			t.Setenv("GIT_NO_LAZY_FETCH", "1")
			for _, file := range []string{commit + ":app.txt", commit + ":sub/a.txt", base + ":app.txt", base + ":main.txt"} {
				run(t, s.member, "cat-file", "blob", file)
			}
			if b, _ := os.ReadFile(filepath.Join(s.member, "app.txt")); string(b) != "mine\n" || run(t, s.member, "rev-parse", "HEAD") != s.head {
				t.Errorf("the checkout changed: %q", b)
			}
		})
	}
}

func sameFolder(t *testing.T, a, b string) bool {
	t.Helper()
	one, err := os.Stat(a)
	other, err2 := os.Stat(b)
	if err != nil || err2 != nil {
		t.Fatal(err, err2)
	}
	return os.SameFile(one, other)
}

// TestMemberVersion has the commits of the session and one merge of the base: the merge brings
// no commit of a colleague.
func TestMemberVersion(t *testing.T) {
	s := newMemberSwitch(t)
	place, err := checkout.PlaceOf(s.member)
	if err != nil {
		t.Fatal(err)
	}
	r := WorkRepository{Path: "acme/app", Dir: ".", Start: s.head, DefaultBranch: "main"}
	if v, err := MemberVersion(t.Context(), place, s.member, memberHost, r, nil, s.head); v != nil || err != nil {
		t.Errorf("a session with no commit has %+v, %v", v, err)
	}
	first := s.commit(s.member, memberRef, "app.txt", "two\n")
	s.commit(s.member, "main", "base.txt", "base\n")
	run(t, s.member, "switch", "--quiet", memberRef)
	run(t, s.member, "merge", "--quiet", "--no-edit", "main")
	merge := run(t, s.member, "rev-parse", "HEAD")
	v, err := MemberVersion(t.Context(), place, s.member, memberHost, r, nil, merge)
	if err != nil || len(v) != 1 || v[0].Path != "acme/app" || v[0].Commit != merge || !slices.Equal(v[0].Commits, []Commit{{Commit: first}, {Commit: merge}}) {
		t.Errorf("the version is %+v, %v, want the commits %s and %s", v, err, first, merge)
	}
	// The next run adds no commit.
	base := s.head
	r.Start = merge
	v, err = MemberVersion(t.Context(), place, s.member, memberHost, r, &BranchBase{Commit: base}, merge)
	if err != nil || len(v) != 1 || v[0].Commit != merge || v[0].Base.Commit != base || len(v[0].Commits) != 3 {
		t.Errorf("the version of the branch is %+v, %v, want its commits past %s", v, err, base)
	}
}
