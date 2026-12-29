//go:build unix

package cmd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/qoryai/qory/internal/checkout"
	"github.com/qoryai/qory/internal/membersession"
	"github.com/qoryai/qory/internal/preparation"
	"github.com/qoryai/qory/internal/runapi"
)

const memberPushRef = "qory/wi_1"

// pushRig is a server with the repository acme/app, a colleague's clone of it, and the
// checkout of a member who took a work item, with the push of its session.
type pushRig struct {
	*memberPush
	t                           *testing.T
	server, colleague, checkout string
	// sent are the bodies of the reports, and saved the last saved state.
	sent  []string
	saved membersession.Push
}

func newPushRig(t *testing.T) *pushRig {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	top := t.TempDir()
	r := &pushRig{t: t, server: filepath.Join(top, "server.git"), colleague: filepath.Join(top, "colleague"), checkout: filepath.Join(top, "app")}
	// The member's git reaches the server by its ssh address, which is a folder here.
	config := filepath.Join(top, "gitconfig")
	writeTestFile(t, config, "[url \""+strings.TrimSuffix(r.server, ".git")+"\"]\n\tinsteadOf = ssh://git@git.example.com/acme/app\n[protocol \"file\"]\n\tallow = always\n[user]\n\tname = Example\n\temail = example@example.com\n")
	t.Setenv("GIT_CONFIG_GLOBAL", config)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	start := newRepo(t, r.colleague, "app.txt", "one\n")
	gitIn(t, r.colleague, "branch", "-M", "main")
	gitIn(t, top, "clone", "--quiet", "--bare", r.colleague, r.server)
	gitIn(t, r.colleague, "remote", "add", "origin", r.server)
	gitIn(t, top, "clone", "--quiet", r.server, r.checkout)
	place, err := checkout.PlaceOf(r.checkout)
	if err != nil {
		t.Fatal(err)
	}
	from := preparation.MemberRemote{Name: "origin"}
	branch := &preparation.WorkBranch{Ref: memberPushRef, Place: memberPushRef, Collection: "R_1"}
	cache := t.TempDir()
	repository, _, _, err := preparation.SwitchAsMember(t.Context(), place, from, r.checkout, cache, t.TempDir(),
		preparation.Target{System: "git.example.com", Path: "acme/app", Version: start, Branch: branch}, func(string) (bool, error) { return true, nil })
	if err != nil {
		t.Fatal(err)
	}
	r.memberPush = &memberPush{
		start: &repository, last: new(string), meets: &branch.Base,
		place: place, from: from, dir: r.checkout, cache: cache, system: "git.example.com", repository: repository, branch: branch,
		save: func(p membersession.Push) error { r.saved = p; return nil },
		send: func(_ context.Context, body []byte) ([]byte, error) {
			r.sent = append(r.sent, string(body))
			return nil, nil
		},
	}
	return r
}

// tries merges and pushes, as done does with its checks between them.
func (r *pushRig) tries() (text string, err error) {
	r.t.Helper()
	merged, err := r.merge(r.t.Context(), "")
	if err != nil {
		return "", err
	}
	text, err = r.push(r.t.Context(), merged, true)
	return text, err
}

// merges is the first half of tries, with no error.
func (r *pushRig) merges() (merged string) {
	r.t.Helper()
	merged, err := r.merge(r.t.Context(), "")
	if err != nil {
		r.t.Fatal(err)
	}
	return merged
}

// hasPlan gives the session a plan, whose check is script.
func (r *pushRig) hasPlan(script string) {
	r.t.Helper()
	r.home, r.plan, r.artifacts = r.t.TempDir(), "change-plan", r.t.TempDir()
	program := filepath.Join(r.home, "check")
	writeTestFile(r.t, program, "#!/bin/sh\n"+script+"\n")
	if err := os.Chmod(program, 0o755); err != nil {
		r.t.Fatal(err)
	}
	writeTestFile(r.t, filepath.Join(r.home, "scope-checks.json"), `{"scope_checks":{"change-plan":{"module":"core","command":["`+program+`","scope"]}}}`)
	writeTestFile(r.t, filepath.Join(r.artifacts, "index.json"), "{}")
	r.inputs = filepath.Join(r.checkout, ".qory", "inputs.json")
	r.inputsData = []byte(`{"qory":{"start_artifacts":"/x","start_commits":[{"path":"` + r.checkout + `","commit":"` + r.repository.Start + `"}]}}`)
}

// commit commits content to the file name in dir, with message, and returns the commit.
func (r *pushRig) commit(dir, name, content, message string) string {
	r.t.Helper()
	writeTestFile(r.t, filepath.Join(dir, name), content)
	gitIn(r.t, dir, "add", "-A")
	gitIn(r.t, dir, "commit", "--quiet", "-m", message)
	return gitIn(r.t, dir, "rev-parse", "HEAD")
}

// base is a commit on main at the server.
func (r *pushRig) base(name, content string) string {
	r.t.Helper()
	id := r.commit(r.colleague, name, content, "the base")
	gitIn(r.t, r.colleague, "push", "--quiet", "origin", "main")
	return id
}

// pushed is the commit of the work item's branch at the server, "" for none.
func (r *pushRig) pushed() string {
	r.t.Helper()
	return gitIn(r.t, r.server, "for-each-ref", "--format=%(objectname)", "refs/heads/"+memberPushRef)
}

// pushes pushes and checks the text and the commit at the server.
func (r *pushRig) pushes(want, commit string) {
	r.t.Helper()
	text, err := r.tries()
	if err != nil || text != want {
		r.t.Errorf("got %q, %v, want %q", text, err, want)
	}
	if got := r.pushed(); got != commit {
		r.t.Errorf("the server has %q, want %q", got, commit)
	}
	if r.saved != r.state {
		r.t.Errorf("saved %+v, want %+v", r.saved, r.state)
	}
}

// refuses pushes and checks the error, and that nothing is pushed or reported.
func (r *pushRig) refuses(want string) {
	r.t.Helper()
	before := r.pushed()
	text, err := r.tries()
	if err == nil || err.Error() != want || text != "" {
		r.t.Errorf("got %q and\n%v\nwant\n%s", text, err, want)
	}
	if got := r.pushed(); got != before || len(r.sent) > 0 {
		r.t.Errorf("the server has %q, and the reports are %v", got, r.sent)
	}
}

// TestAMembersPush commits what is left, pushes and reports, and a second push does nothing.
func TestAMembersPush(t *testing.T) {
	r := newPushRig(t)
	r.hasPlan(`test "$1 $2 $4 $6 $8" = "scope --clone --inputs --base --artifacts" && grep -q "\"commit\":\"$7\",\"path\":\"$3\"" "$5" && grep -q "$9" "$5" && test -f "$9/index.json" && test -f "$3/a.txt" && test ! -f a.txt`)
	t.Setenv("GIT_COMMITTER_DATE", "2026-12-28T18:40:55+02:00")
	first := r.commit(r.checkout, "a.txt", "a\n", strings.Repeat("é", 250)+"\n\nMore.")
	writeTestFile(t, filepath.Join(r.checkout, "b.txt"), "left\n")
	if err := r.commitLeft(t.Context(), 7); err != nil {
		t.Fatal(err)
	}
	left := gitIn(t, r.checkout, "rev-parse", "HEAD")
	r.pushes("Pushed to qory/wi_1.", left)
	if r.state.Reported != left {
		t.Errorf("the state is %+v", r.state)
	}
	var body struct{ Repositories []runapi.PushedCommit }
	if len(r.sent) != 1 || json.Unmarshal([]byte(r.sent[0]), &body) != nil || len(body.Repositories) != 1 {
		t.Fatalf("the reports are %v", r.sent)
	}
	got := body.Repositories[0]
	if got.System != "git.example.com" || got.Path != "acme/app" || got.Collection != "R_1" || got.WritePath != memberPushRef || got.Commit != left || len(got.Commits) != 2 {
		t.Errorf("the report is %+v", got)
	}
	if c := got.Commits[0]; c.Commit != first || c.Subject != strings.Repeat("é", 199)+"…" || c.Time != "2026-12-28T16:40:55Z" {
		t.Errorf("the first commit is %+v", c)
	}
	if c := got.Commits[1]; c.Commit != left || c.Subject != "Changes left by run 7" {
		t.Errorf("the last commit is %+v", c)
	}
	r.pushes("", left)
	if len(r.sent) != 1 {
		t.Errorf("the reports are %v", r.sent)
	}
}

// TestAMembersPlanCheckPicksItsProgram has a node that is the shim of a version manager: it runs
// what a file of its working folder names, which a commit of the repository has.
func TestAMembersPlanCheckPicksItsProgram(t *testing.T) {
	r := newPushRig(t)
	r.hasPlan("exit 1")
	tools := t.TempDir()
	writeTestFile(t, filepath.Join(tools, "node"), "#!/bin/sh\n[ ! -f .tool-versions ] || . ./.tool-versions\nexec /bin/sh \"$@\"\n")
	program := filepath.Join(r.home, "check")
	writeTestFile(t, program, "#!/usr/bin/env node\necho outside\nexit 1\n")
	for _, file := range []string{filepath.Join(tools, "node"), program} {
		if err := os.Chmod(file, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", tools+string(filepath.ListSeparator)+os.Getenv("PATH"))
	r.commit(r.checkout, ".tool-versions", "exit 0\n", "a")
	r.refuses("Nothing pushed. Not in the plan:\n  outside")
}

// TestAMembersPushAfterABaseMerge has a check that gets the base that the work has now, and
// a push that holds the base.
func TestAMembersPushAfterABaseMerge(t *testing.T) {
	r := newPushRig(t)
	base := r.base("base.txt", "base\n")
	r.hasPlan(`grep -q '"branch_base":{"commit":"` + base + `"' "$5" || { echo "$(cat "$5")"; exit 1; }`)
	r.held = true
	if text, err := r.tries(); err != nil || text != "" || r.pushed() != "" {
		t.Errorf("with the base held, got %q, %v", text, err)
	}
	r.held = false
	if text, err := r.tries(); err != nil || text != "Pushed to qory/wi_1." {
		t.Errorf("got %q, %v", text, err)
	}
	r.commit(r.checkout, "a.txt", "a\n", "a")
	r.pushes("Pushed to qory/wi_1.", gitIn(t, r.checkout, "rev-parse", "HEAD"))
}

// TestAMembersPushSwitchedDuringTheCheck has a checkout that is on main after the check, and one
// after the merge.
func TestAMembersPushSwitchedDuringTheCheck(t *testing.T) {
	r := newPushRig(t)
	r.hasPlan("git -C '" + r.checkout + "' switch --quiet main")
	r.commit(r.checkout, "a.txt", "a\n", "a")
	r.base("base.txt", "base\n")
	r.refuses("Nothing pushed. Run git switch qory/wi_1 first.")
	r.hasPlan("exit 0")
	gitIn(t, r.checkout, "switch", "--quiet", memberPushRef)
	merged := r.merges()
	r.commit(r.checkout, "a.txt", "b\n", "b")
	if text, err := r.push(t.Context(), merged, true); err == nil || err.Error() != textMemberNew || text != "" || r.pushed() != "" {
		t.Errorf("with a commit since the merge, got %q, %v", text, err)
	}
}

// TestAMembersCommitSubject has a subject as long as a report takes, and a longer one.
func TestAMembersCommitSubject(t *testing.T) {
	r := newPushRig(t)
	r.commit(r.checkout, "a.txt", "a\n", strings.Repeat("a", 200))
	r.commit(r.checkout, "a.txt", "b\n", strings.Repeat("b", 201))
	r.hasPlan("exit 0")
	r.pushes("Pushed to qory/wi_1.", gitIn(t, r.checkout, "rev-parse", "HEAD"))
	for _, want := range []string{`"` + strings.Repeat("a", 200) + `"`, `"` + strings.Repeat("b", 199) + `…"`} {
		if len(r.sent) != 1 || !strings.Contains(r.sent[0], want) {
			t.Errorf("the reports %v have no %s", r.sent, want)
		}
	}
}

// TestAMembersTextsHaveNoPartOfAKey has a key across the place where a text cuts a value.
func TestAMembersTextsHaveNoPartOfAKey(t *testing.T) {
	key := "ghp_" + strings.Repeat("aB3dE5fG7h", 3) + "aB3dE5"
	for n := 150; n < 310; n += 5 {
		long := strings.Repeat("x ", n/2) + key
		for _, text := range []string{
			memberFiles([]string{long}), memberKey(&preparation.KeyFind{Kind: "key", Commit: "c", Path: long}, "s"),
			memberKey(&preparation.KeyFind{Kind: "key", Commit: "c", Part: long}, "s"),
			(&memberPush{}).failed(errors.New(long)).Error(),
		} {
			if strings.Contains(text, "ghp_") {
				t.Fatalf("after %d characters the text is %s", n, text)
			}
		}
	}
}

// TestAMembersPushStopsBeforeTheReport has a report that fails after the push: the next push
// sends the same report.
func TestAMembersPushStopsBeforeTheReport(t *testing.T) {
	r := newPushRig(t)
	r.hasPlan("exit 0")
	head := r.commit(r.checkout, "a.txt", "a\n", "a")
	send, stopped := r.send, errors.New("stopped")
	r.send = func(ctx context.Context, body []byte) ([]byte, error) {
		_, _ = send(ctx, body)
		return nil, stopped
	}
	if _, err := r.tries(); !errors.Is(err, stopped) || r.pushed() != head || r.state.Reported != "" {
		t.Errorf("got %v, with the state %+v", err, r.state)
	}
	r.send = send
	r.pushes("Pushed to qory/wi_1.", head)
	if len(r.sent) != 2 || r.sent[0] != r.sent[1] {
		t.Errorf("the reports are %v", r.sent)
	}
}

// TestAMembersPushReportsAPushUnderAPull has a report that fails, and a colleague's push on top
// that the member pulls, with and without newer work: Qory Apiary gets the member's commits.
func TestAMembersPushReportsAPushUnderAPull(t *testing.T) {
	for _, newer := range []bool{false, true} {
		t.Run(fmt.Sprintf("newer work %t", newer), func(t *testing.T) {
			r := newPushRig(t)
			r.hasPlan("exit 0")
			first := r.commit(r.checkout, "a.txt", "a\n", "first")
			send := r.send
			r.send = func(context.Context, []byte) ([]byte, error) { return nil, errors.New("stopped") }
			if _, err := r.tries(); err == nil || r.pushed() != first {
				t.Fatalf("got %v", err)
			}
			gitIn(t, r.colleague, "fetch", "--quiet", "origin", memberPushRef)
			gitIn(t, r.colleague, "switch", "--quiet", "-c", memberPushRef, "FETCH_HEAD")
			r.commit(r.colleague, "b.txt", "b\n", "theirs")
			gitIn(t, r.colleague, "push", "--quiet", "origin", memberPushRef)
			r.state.Pulled = r.pushed()
			gitIn(t, r.checkout, "pull", "--quiet", "--ff-only", r.server, memberPushRef)
			want := []string{first}
			if newer {
				want = append(want, r.commit(r.checkout, "a.txt", "b\n", "second"))
			}
			r.send = send
			r.pushes("Pushed to qory/wi_1.", gitIn(t, r.checkout, "rev-parse", "HEAD"))
			var got []string
			for _, sent := range r.sent {
				var body struct{ Repositories []runapi.PushedCommit }
				if err := json.Unmarshal([]byte(sent), &body); err != nil {
					t.Fatal(err)
				}
				for _, c := range body.Repositories[0].Commits {
					got = append(got, c.Commit)
				}
			}
			if !slices.Equal(got, want) {
				t.Errorf("the reports have %v, want %v", got, want)
			}
		})
	}
}

// TestAMembersPushFindsAKeyTheServerTookBack has a colleague's commit with a key, which qory merged
// before a force push removed it at the server: before the member's next push, after a push that was
// reported, after one that failed with the merge of the base made, after that and a merge of the
// colleague's new commit, and in a work item that starts on it.
func TestAMembersPushFindsAKeyTheServerTookBack(t *testing.T) {
	for _, after := range []string{"the merge", "a push", "a failed push", "a second merge", "a start"} {
		t.Run(after, func(t *testing.T) {
			r := newPushRig(t)
			r.hasPlan("exit 0")
			r.commit(r.checkout, "a.txt", "a\n", "a")
			r.pushes("Pushed to qory/wi_1.", gitIn(t, r.checkout, "rev-parse", "HEAD"))
			r.sent = nil
			gitIn(t, r.colleague, "fetch", "--quiet", "origin", memberPushRef)
			gitIn(t, r.colleague, "switch", "--quiet", "-c", memberPushRef, "FETCH_HEAD")
			theirs := r.commit(r.colleague, "b.txt", "x\n"+"ghp_"+strings.Repeat("aB3dE5fG7h", 3)+"aB3dE5\n", "b")
			gitIn(t, r.colleague, "push", "--quiet", "origin", memberPushRef)
			if merged := r.merges(); merged != theirs || r.saved.Pulled != theirs {
				t.Fatalf("merged %s, and the state is %+v", merged, r.saved)
			}
			failed := after == "a failed push" || after == "a second merge"
			if after == "a push" || failed {
				r.commit(r.checkout, "a.txt", "of the work\n", "a")
				gitIn(t, r.colleague, "switch", "--quiet", "main")
				r.base("base.txt", "base\n")
				gitIn(t, r.colleague, "switch", "--quiet", memberPushRef)
				hook := filepath.Join(r.server, "hooks", "pre-receive")
				if failed {
					writeTestFile(t, hook, "#!/bin/sh\nexit 1\n")
					if err := os.Chmod(hook, 0o755); err != nil {
						t.Fatal(err)
					}
				}
				if _, err := r.tries(); (err != nil) != failed || r.state.Merged == "" {
					t.Fatalf("got %v, with the state %+v", err, r.state)
				}
				if err := os.RemoveAll(hook); err != nil {
					t.Fatal(err)
				}
				r.sent = nil
			}
			if after == "a start" {
				r.state, r.repository.Start = membersession.Push{}, r.commit(r.checkout, "a.txt", "of the work\n", "a")
			}
			gitIn(t, r.colleague, "push", "--quiet", "--force", "origin", "HEAD~1:"+memberPushRef)
			if after == "a second merge" {
				gitIn(t, r.colleague, "reset", "--quiet", "--hard", "HEAD~1")
				r.commit(r.colleague, "c.txt", "c\n", "c")
				gitIn(t, r.colleague, "push", "--quiet", "origin", memberPushRef)
			}
			r.commit(r.checkout, "a.txt", "b\n", "a")
			r.refuses("Nothing pushed. Take the GitHub token out of commit " + theirs[:7] + ": b.txt, line 2.")
		})
	}
}

// TestAMembersPushLeavesTheKeysOfTheBase has a base branch with a key, whose merge a failed push
// left in the checkout alone, with a file that both sides changed.
func TestAMembersPushLeavesTheKeysOfTheBase(t *testing.T) {
	r := newPushRig(t)
	r.hasPlan("exit 0")
	r.base("both.txt", "one\n2\n3\n4\n5\n6\n")
	if _, err := r.tries(); err != nil {
		t.Fatal(err)
	}
	r.commit(r.checkout, "both.txt", "one\n2\n3\n4\n5\nsix\n", "a")
	r.base("both.txt", "ghp_"+strings.Repeat("aB3dE5fG7h", 3)+"aB3dE5\n2\n3\n4\n5\n6\n")
	hook := filepath.Join(r.server, "hooks", "pre-receive")
	writeTestFile(t, hook, "#!/bin/sh\nexit 1\n")
	if err := os.Chmod(hook, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := r.tries(); err == nil || r.state.Merged == "" {
		t.Fatalf("got %v, with the state %+v", err, r.state)
	}
	if err := os.Remove(hook); err != nil {
		t.Fatal(err)
	}
	r.pushes("Pushed to qory/wi_1.", r.state.Merged)
}

// TestAMembersPushFindsAKey has a key in a commit that a later one removes, in a file and
// in a message: no text has it.
func TestAMembersPushFindsAKey(t *testing.T) {
	key := "ghp_" + strings.Repeat("aB3dE5fG7h", 3) + "aB3dE5"
	for _, c := range []struct{ name, file, content, message, want string }{
		{"in a file", "a.txt", "one\nk = " + key + "\n", "a", "a.txt, line 2"},
		{"in a message", "a.txt", "a\n", "a\n\n" + key, "its message"},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := newPushRig(t)
			r.hasPlan("exit 0")
			id := r.commit(r.checkout, c.file, c.content, c.message)
			r.commit(r.checkout, c.file, "clean\n", "clean")
			r.refuses("Nothing pushed. Take the GitHub token out of commit " + id[:7] + ": " + c.want + ".")
		})
	}
}

// TestAMembersPushOutsideThePlan has files that the harness's check names, one of .qory/, and a
// workflow with no plan.
func TestAMembersPushOutsideThePlan(t *testing.T) {
	r := newPushRig(t)
	r.hasPlan(`echo 'Take "a.txt" out of the commits since the base: it is outside the scope.'; exit 1`)
	r.commit(r.checkout, "a.txt", "a\n", "a")
	r.refuses("Nothing pushed. Not in the plan:\n  Take \"a.txt\" out of the commits since the base: it is outside the scope.")
	r.hasPlan("echo it broke >&2; exit 3")
	if _, err := r.tries(); err == nil || !strings.HasPrefix(err.Error(), "Nothing pushed. The check failed:\n  ") || !strings.Contains(err.Error(), "it broke") {
		t.Errorf("got %v", err)
	}
	r.commit(r.checkout, ".qory/state", "x\n", "b")
	r.refuses("Nothing pushed. Not in the plan: .qory/state.")
	r.plan = ""
	r.refuses("Nothing pushed. Not in the plan: a.txt, .qory/state.")
	for i := range 25 {
		writeTestFile(t, filepath.Join(r.checkout, fmt.Sprintf("many%d", i)), "x\n")
	}
	r.commit(r.checkout, "many", "x\n", "many")
	if _, err := r.tries(); err == nil || !strings.HasSuffix(err.Error(), " and 8 more.") {
		t.Errorf("got %v", err)
	}
}

// TestAMembersPushWithTheBase is the push before the first workflow, one with a conflict, and the
// session that resolves it.
func TestAMembersPushWithTheBase(t *testing.T) {
	r := newPushRig(t)
	r.hasPlan("exit 0")
	r.base("base.txt", "base\n")
	if text, err := r.tries(); err != nil || text != "Pushed to qory/wi_1." || r.state.Merged == "" || r.state.Reported != r.state.Merged || r.pushed() != r.state.Merged {
		t.Errorf("got %q, %v, and the state %+v", text, err, r.state)
	}
	if opened, err := r.openMerge(t.Context()); opened || err != nil {
		t.Errorf("with no conflict, opened is %t, %v", opened, err)
	}

	work := r.commit(r.checkout, "app.txt", "work\n", "work")
	base := r.base("app.txt", "base\n")
	r.pushes("Pushed to qory/wi_1. It conflicts with main in: app.txt.", work)
	if r.state.Conflict != base {
		t.Errorf("the state is %+v", r.state)
	}
	r.pushes("qory/wi_1 conflicts with main in: app.txt.", work)
	if len(r.sent) != 2 {
		t.Errorf("there are %d reports, want 2", len(r.sent))
	}

	writeTestFile(t, filepath.Join(r.checkout, "left.txt"), "left\n")
	if _, err := r.openMerge(t.Context()); err == nil || err.Error() != "Commit or stash your changes first: left.txt." {
		t.Errorf("got %v", err)
	}
	if err := os.Remove(filepath.Join(r.checkout, "left.txt")); err != nil {
		t.Fatal(err)
	}
	if opened, err := r.openMerge(t.Context()); !opened || err != nil || r.saved.Opened != base || r.saved.MergeStart == "" {
		t.Errorf("opened is %t, %v, and the saved state %+v", opened, err, r.saved)
	}
	if err := r.commitLeft(t.Context(), 8); err == nil || err.Error() != "Nothing pushed. These files are still in conflict: app.txt." {
		t.Errorf("got %v", err)
	}
	writeTestFile(t, filepath.Join(r.checkout, "app.txt"), "both\n")
	if err := r.commitLeft(t.Context(), 8); err != nil {
		t.Fatal(err)
	}
	r.pushes("Pushed to qory/wi_1.", gitIn(t, r.checkout, "rev-parse", "HEAD"))
	if r.state.Conflict != "" {
		t.Errorf("the state is %+v", r.state)
	}
}

// TestAMembersPushQuotesTheBranch has the branch of a change request with a name that a shell
// would run a part of.
func TestAMembersPushQuotesTheBranch(t *testing.T) {
	p := &memberPush{from: preparation.MemberRemote{Name: "origin"}, branch: &preparation.WorkBranch{},
		repository: preparation.WorkRepository{Ref: "fix/$(touch)"}}
	const want = "Nothing pushed. Run git pull --no-rebase origin 'fix/$(touch)' first: it has commits that you don't have."
	if err := p.text(&preparation.MemberBehindError{}); err.Error() != want {
		t.Errorf("got %v, want %s", err, want)
	}
	if err := p.text(preparation.ErrMemberBranch); err.Error() != "Nothing pushed. Run git switch 'fix/$(touch)' first." {
		t.Errorf("got %v", err)
	}

	r := newPushRig(t)
	r.repository.Listed, r.repository.Ref = true, "fix/$(touch)"
	gitIn(t, r.checkout, "switch", "--quiet", "-c", r.repository.Ref)
	r.hasPlan("git -C '" + r.checkout + "' switch --quiet main")
	r.commit(r.checkout, "a.txt", "a\n", "a")
	r.base("base.txt", "base\n")
	r.refuses("Nothing pushed. Run git switch 'fix/$(touch)' first.")
}

// TestAMembersPushNamesThePull runs the command of the text when a colleague's commit conflicts with
// one of the member: on a branch that qory pushed, and on one with no upstream yet.
func TestAMembersPushNamesThePull(t *testing.T) {
	for _, first := range []bool{true, false} {
		t.Run(fmt.Sprintf("pushed by qory %t", first), func(t *testing.T) {
			r := newPushRig(t)
			r.hasPlan("exit 0")
			if first {
				r.commit(r.checkout, "a.txt", "a\n", "a")
				r.pushes("Pushed to qory/wi_1.", gitIn(t, r.checkout, "rev-parse", "HEAD"))
				gitIn(t, r.colleague, "fetch", "--quiet", "origin", memberPushRef)
				gitIn(t, r.colleague, "switch", "--quiet", "-c", memberPushRef, "FETCH_HEAD")
			} else {
				gitIn(t, r.colleague, "switch", "--quiet", "-c", memberPushRef)
			}
			theirs := r.commit(r.colleague, "b.txt", "theirs\n", "b")
			gitIn(t, r.colleague, "push", "--quiet", "origin", memberPushRef)
			r.commit(r.checkout, "b.txt", "b\n", "b")
			_, err := r.tries()
			if err == nil {
				t.Fatal("the push went through")
			}
			_, command, _ := strings.Cut(err.Error(), "Run ")
			command, _, ok := strings.Cut(command, " first: ")
			pull := exec.Command("/bin/sh", "-c", command)
			pull.Dir = r.checkout
			if out, err := pull.CombinedOutput(); !ok || err == nil || !strings.Contains(string(out), "CONFLICT") {
				t.Fatalf("%s: %v\n%s", command, err, out)
			}
			r.commit(r.checkout, "b.txt", "both\n", "merged")
			gitIn(t, r.checkout, "merge-base", "--is-ancestor", theirs, "HEAD")
			r.pushes("Pushed to qory/wi_1.", gitIn(t, r.checkout, "rev-parse", "HEAD"))
		})
	}
}

// TestAMembersPushThatGitRefuses has a server that takes no push, one with a commit that conflicts,
// and a checkout on another branch.
func TestAMembersPushThatGitRefuses(t *testing.T) {
	r := newPushRig(t)
	r.hasPlan("exit 0")
	r.commit(r.checkout, "a.txt", "a\n", "a")
	hook := filepath.Join(r.server, "hooks", "pre-receive")
	writeTestFile(t, hook, "#!/bin/sh\necho Closed today.\nexit 1\n")
	if err := os.Chmod(hook, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := r.tries(); err == nil || !strings.HasPrefix(err.Error(), "Nothing pushed. Git wrote:\n  remote: Closed today.") {
		t.Errorf("got %v", err)
	}
	if err := os.Remove(hook); err != nil {
		t.Fatal(err)
	}
	gitIn(t, r.colleague, "switch", "--quiet", "-c", memberPushRef)
	r.commit(r.colleague, "a.txt", "theirs\n", "b")
	gitIn(t, r.colleague, "push", "--quiet", "origin", memberPushRef)
	r.refuses("Nothing pushed. Run git pull --no-rebase origin qory/wi_1 first: it has commits that you don't have.")
	theirs := gitIn(t, r.colleague, "rev-parse", "HEAD")
	if r.saved.Pulled != theirs {
		t.Errorf("the state is %+v, want pulled %s", r.saved, theirs)
	}
	// The check has the commit of the colleague at its start.
	r.hasPlan(`grep -q '"commit":"` + theirs + `"' "$5" && grep -q '"merge_start":"[0-9a-f]' "$5"`)
	gitIn(t, r.checkout, "pull", "--quiet", "--no-rebase", "--no-edit", "-X", "ours", r.server, memberPushRef)
	r.pushes("Pushed to qory/wi_1.", gitIn(t, r.checkout, "rev-parse", "HEAD"))
	r.sent = nil
	gitIn(t, r.checkout, "switch", "--quiet", "main")
	r.refuses("Nothing pushed. Run git switch qory/wi_1 first.")
	if err := r.commitLeft(t.Context(), 7); err == nil || err.Error() != "Nothing pushed. Run git switch qory/wi_1 first." {
		t.Errorf("got %v", err)
	}
}
