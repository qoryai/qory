package cmd

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/qoryai/qory/internal/integration"
)

const (
	baseID   = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	middleID = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	headID   = "cccccccccccccccccccccccccccccccccccccccc"
)

// programScript writes a shell script with body in a new folder and returns its path.
func programScript(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "open-draft")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

// passedDocument is the document of a passed round with a text and one repository on
// git.example.com with two commits, whose draft is the placeholder.
func passedDocument() *draftDocument {
	return &draftDocument{
		Ref:  "qory/wi_1",
		Text: &draftText{Title: "Add a page", Description: "The page lists orders.\nIt has a second line."},
		Repositories: []draftRepository{{
			System: "git.example.com", Path: "acme/shop", Commit: headID,
			Base:    &draftBase{Commit: baseID, Branch: "main"},
			Commits: []draftCommit{{Commit: middleID, Step: "implement"}, {Commit: headID, Step: "unreviewed"}},
			Draft:   placeholder,
		}},
	}
}

// fillScript is a program that prints a whole draft and an address for the base, the middle
// commit and the head.
const fillScript = `echo "draft_number 7"
echo "draft_url https://git.example.com/acme/shop/pull/7"
echo "draft_title $QORY_SUBMIT_TITLE"
echo "draft_state draft"
echo "draft_action opened"
for c in $QORY_SUBMIT_BASE_COMMIT $QORY_SUBMIT_COMMITS; do echo "commit_url $c https://git.example.com/acme/shop/commit/$c"; done
`

// runProgram is [submitProgram.apply] of a program with command on document, with the lines it printed.
func runProgram(t *testing.T, p *submitProgram, document *draftDocument) (*draftDocument, string) {
	t.Helper()
	var out bytes.Buffer
	got, err := p.apply(context.Background(), &out, document, nil)
	if err != nil {
		t.Fatal(err)
	}
	return got, out.String()
}

// TestTheProgramRunsOutsideTheWallWithThePersonsEnvironment is a program on the person's
// machine: it gets the contract's inputs, the person's variables, closed standard input and the
// description in a file, and its draft and addresses are in the stored document.
func TestTheProgramRunsOutsideTheWallWithThePersonsEnvironment(t *testing.T) {
	t.Setenv("GH_TOKEN", "person-login")
	t.Setenv("QORY_SUBMIT_TITLE", "from the shell")
	t.Setenv("QORY_SUBMIT_DRAFT_NUMBER", "99")
	seen := filepath.Join(t.TempDir(), "seen")
	program := &submitProgram{command: []string{programScript(t, `
{
echo "gh=$GH_TOKEN"
echo "system=$QORY_SUBMIT_SYSTEM path=$QORY_SUBMIT_PATH branch=$QORY_SUBMIT_BRANCH"
echo "base=$QORY_SUBMIT_BASE_BRANCH@$QORY_SUBMIT_BASE_COMMIT"
echo "commits=$QORY_SUBMIT_COMMITS"
echo "draft=$QORY_SUBMIT_DRAFT number=${QORY_SUBMIT_DRAFT_NUMBER-unset} previous=${QORY_SUBMIT_PREVIOUS_TITLE-unset}"
echo "title=$QORY_SUBMIT_TITLE"
cat "$QORY_SUBMIT_DESCRIPTION_FILE"
echo "stdin=$(cat | wc -c | tr -d ' ')"
} > `+seen+"\n"+fillScript)}}
	got, printed := runProgram(t, program, passedDocument())
	data, err := os.ReadFile(seen)
	if err != nil {
		t.Fatal(err)
	}
	want := "gh=person-login\nsystem=git.example.com path=acme/shop branch=qory/wi_1\n" +
		"base=main@" + baseID + "\ncommits=" + middleID + " " + headID + "\ndraft=open number=unset previous=unset\n" +
		"title=Add a page\nThe page lists orders.\nIt has a second line.stdin=0\n"
	if string(data) != want {
		t.Errorf("the program saw:\n%s\nwant:\n%s", data, want)
	}
	r := got.Repositories[0]
	if want := `{"number":7,"url":"https://git.example.com/acme/shop/pull/7","title":"Add a page","state":"draft","action":"opened"}`; string(r.Draft) != want {
		t.Errorf("the draft is %s, want %s", r.Draft, want)
	}
	if printed != "" {
		t.Errorf("the step printed %q, want nothing for a program that printed no error line", printed)
	}
}

// TestARoundThatDidNotPassGetsNoDraft is a repository whose draft is not the placeholder: the
// program gets the draft none and no title, and its draft lines are not read.
func TestARoundThatDidNotPassGetsNoDraft(t *testing.T) {
	document := passedDocument()
	document.Repositories[0].Draft = noDraft(noneNotPassed, 0)
	seen := filepath.Join(t.TempDir(), "seen")
	program := &submitProgram{command: []string{programScript(t,
		`echo "$QORY_SUBMIT_DRAFT title=${QORY_SUBMIT_TITLE-unset} file=${QORY_SUBMIT_DESCRIPTION_FILE-unset}" > `+seen+"\n"+fillScript)}}
	got, _ := runProgram(t, program, document)
	data, _ := os.ReadFile(seen)
	if string(data) != "none title=unset file=unset\n" {
		t.Errorf("the program saw %q", data)
	}
	r := got.Repositories[0]
	if string(r.Draft) != `{"none":"not-passed"}` {
		t.Errorf("the repository is %+v, want not-passed", r)
	}
}

// TestAProgramByHowItEnded is each end of a program for the repository whose draft is the
// placeholder: the draft and the lines the step prints.
func TestAProgramByHowItEnded(t *testing.T) {
	for _, c := range []struct {
		name, body, draft string
		printed           []string
	}{
		{"finished with no draft", `echo done >&2`, `{"none":"program-failed","exit":0}`,
			[]string{"qory run: submit program: done", "qory run: The submit program did not print all draft_ lines, so qory has no change request address.", "  Exit code: 0."}},
		{"closed draft", `echo "draft_number 7"
echo "draft_url https://git.example.com/acme/shop/pull/7"
echo "draft_title T"
echo "draft_state merged"
echo "draft_action kept"
`, `{"number":7,"url":"https://git.example.com/acme/shop/pull/7","title":"T","state":"merged","action":"kept"}`, nil},
		{"failed call after its lines", fillScript + "echo 'no permission' >&2\nexit 1", `{"number":7,"url":"https://git.example.com/acme/shop/pull/7","title":"Add a page","state":"draft","action":"opened"}`,
			[]string{"qory run: submit program: no permission"}},
		{"failed call, no draft", "echo 'no permission' >&2\nexit 1", `{"none":"program-failed","exit":1}`,
			[]string{"qory run: submit program: no permission", "qory run: The submit program failed, so qory has no change request address.", "  Exit code: 1."}},
		{"bad input", "exit 2", `{"none":"program-failed","exit":2}`,
			[]string{"qory run: The submit program failed, so qory has no change request address.", "  Exit code: 2."}},
		{"another status", fillScript + "exit 137", `{"none":"program-failed","exit":1}`,
			[]string{"qory run: The submit program failed, so qory has no change request address.", "  Exit code: 137."}},
		{"no login", fillScript + "echo 'Run `gh auth login`, then `qory run` again.' >&2\nexit 3", `{"none":"login-needed","exit":3}`,
			[]string{"qory run: submit program: Run `gh auth login`, then `qory run` again."}},
		{"ended by a signal", fillScript + "kill -9 $$", `{"none":"program-failed","exit":1}`,
			[]string{"qory run: The submit program failed, so qory has no change request address.", "  Exit code: -1."}},
	} {
		t.Run(c.name, func(t *testing.T) {
			got, printed := runProgram(t, &submitProgram{command: []string{programScript(t, c.body)}}, passedDocument())
			r := got.Repositories[0]
			if string(r.Draft) != c.draft {
				t.Errorf("the draft is %s, want %s", r.Draft, c.draft)
			}
			if strings.TrimSuffix(printed, "\n") != strings.Join(c.printed, "\n") {
				t.Errorf("the step printed:\n%s\nwant:\n%s", printed, strings.Join(c.printed, "\n"))
			}
		})
	}
}

// TestATitleWithAZeroWidthJoinerPassesTheHandoffAndTheProgramRead is a title of an emoji sequence,
// which has U+200D: the contract accepts it, so the pull-request output keeps the text and the draft line
// that the program prints with it is recorded.
func TestATitleWithAZeroWidthJoinerPassesTheHandoffAndTheProgramRead(t *testing.T) {
	const title = "Add \U0001F469\u200d\U0001F4BB docs"
	given, err := readHandoff(handoffIn(t, `{"title":"Add \ud83d\udc69\u200d\ud83d\udcbb docs","text":"d"}`))
	if err != nil || given == nil || given.text() == nil || len(given.dropped) != 0 || given.text().Title != title {
		t.Fatalf("the hand-off is %+v, %v, want the text kept with the title %q", given, err, title)
	}
	document := passedDocument()
	document.Text = given.text()
	got, printed := runProgram(t, &submitProgram{command: []string{programScript(t, fillScript)}}, document)
	if want := `"title":"` + title + `"`; !strings.Contains(string(got.Repositories[0].Draft), want) {
		t.Errorf("the draft is %s, want it to have %s; the step printed %q", got.Repositories[0].Draft, want, printed)
	}
}

// TestAProgramPastItsLimitHasNoPullRequestAddress is a program that sleeps past the limit: it
// is stopped, the draft is program-timeout, and the step prints line 1 and the limit.
func TestAProgramPastItsLimitHasNoPullRequestAddress(t *testing.T) {
	program := &submitProgram{command: []string{programScript(t, "exec sleep 30\n")}, limit: 300 * time.Millisecond}
	started := time.Now()
	got, printed := runProgram(t, program, passedDocument())
	if time.Since(started) > 20*time.Second {
		t.Errorf("the program ran %s", time.Since(started))
	}
	if string(got.Repositories[0].Draft) != `{"none":"program-timeout"}` {
		t.Errorf("the draft is %s", got.Repositories[0].Draft)
	}
	if !strings.Contains(printed, "qory run: The submit program ran past its limit, so qory has no change request address.\n") || !strings.Contains(printed, "Limit: 300ms.") {
		t.Errorf("the step printed %q", printed)
	}
}

// TestAProgramsLinesHaveTheWordOfTheRepositorysSystem is a program that fails for a repository
// on git.example.com: with words for the kind pull-request at that system, the line has them, and
// "change request" with words for another system or another kind only.
func TestAProgramsLinesHaveTheWordOfTheRepositorysSystem(t *testing.T) {
	for _, c := range []struct{ system, kind, want string }{
		{"git.example.com", pullRequestType, "merge request"},
		{"other.example.com", pullRequestType, "change request"},
		{"git.example.com", "reply", "change request"},
	} {
		nouns := changeNouns(func(system, kind string) *integration.Noun {
			if system == c.system && kind == c.kind {
				return &integration.Noun{One: "merge request", Other: "merge requests"}
			}
			return nil
		})
		var out bytes.Buffer
		if _, err := (&submitProgram{command: []string{programScript(t, "exit 1")}}).apply(context.Background(), &out, passedDocument(), nouns); err != nil {
			t.Fatal(err)
		}
		if want := "qory run: The submit program failed, so qory has no " + c.want + " address.\n  Exit code: 1.\n"; out.String() != want {
			t.Errorf("words for %s at %s: the step printed %q, want %q", c.kind, c.system, out.String(), want)
		}
	}
	if got := upperFirst(changeNouns(nil).one("git.example.com", pullRequestType)); got != "Change request" {
		t.Errorf("the word at the start of a line with no words is %q", got)
	}
}

// TestAProgramThatDoesNotStartHasNoDraft is a command that is not there.
func TestAProgramThatDoesNotStartHasNoDraft(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "missing")
	got, printed := runProgram(t, &submitProgram{command: []string{missing}}, passedDocument())
	if string(got.Repositories[0].Draft) != `{"none":"program-failed","exit":1}` {
		t.Errorf("the draft is %s", got.Repositories[0].Draft)
	}
	if !strings.HasPrefix(printed, "qory run: The submit program did not start, so the repository has no change request.\n  Cause: ") {
		t.Errorf("the step printed %q", printed)
	}
}

// TestALineThatQoryCannotUseIsLeftOutAndListed is a program that prints a draft whose number is
// wrong, an address on another host and a good address: the draft is not stored, the good
// address is, and the step lists the lines that qory left out.
func TestALineThatQoryCannotUseIsLeftOutAndListed(t *testing.T) {
	body := `echo "draft_number 0"
echo "draft_url https://git.example.com/acme/shop/pull/7"
echo "commit_url $QORY_SUBMIT_BASE_COMMIT https://other.example.com/acme/shop/commit/x"
echo "commit_url $QORY_SUBMIT_BASE_COMMIT https://git.example.com/acme/shop/commit/$QORY_SUBMIT_BASE_COMMIT"
`
	got, printed := runProgram(t, &submitProgram{command: []string{programScript(t, body)}}, passedDocument())
	r := got.Repositories[0]
	if string(r.Draft) != `{"none":"program-failed","exit":0}` {
		t.Errorf("the repository is %+v", r)
	}
	for _, want := range []string{
		"qory run: The submit program printed a line that qory cannot use, so qory left it out.\n  Line 1: the number is not a whole number from 1 to 9223372036854775807, without a leading zero.",
		"  Line 2: the draft needs five lines, and draft_number, draft_title, draft_state, draft_action is missing; the line is left out.",
		"  Line 3: the address is not on the repository's system.",
	} {
		if !strings.Contains(printed, want) {
			t.Errorf("the step did not print %q:\n%s", want, printed)
		}
	}
}

// TestADraftNumberOfThePinnedMaximumIsRecorded is a draft number of 9223372036854775807, the
// largest that the pinned contract takes: the stored document still matches the submission format.
func TestADraftNumberOfThePinnedMaximumIsRecorded(t *testing.T) {
	body := strings.Replace(fillScript, "draft_number 7", "draft_number 9223372036854775807", 1)
	got, printed := runProgram(t, &submitProgram{command: []string{programScript(t, body)}}, passedDocument())
	if want := `{"number":9223372036854775807,`; !strings.HasPrefix(string(got.Repositories[0].Draft), want) {
		t.Errorf("the draft is %s, want it to start with %s; the step printed %q", got.Repositories[0].Draft, want, printed)
	}
}

// TestARepositoryWithTooManyCommitsGetsNoProgram is 101 commits, over the contract's 100.
func TestARepositoryWithTooManyCommitsGetsNoProgram(t *testing.T) {
	document := passedDocument()
	r := &document.Repositories[0]
	r.Commits = nil
	for range maxSubmitCommits + 1 {
		r.Commits = append(r.Commits, draftCommit{Commit: headID, Step: "unreviewed"})
	}
	started := filepath.Join(t.TempDir(), "started")
	got, printed := runProgram(t, &submitProgram{command: []string{programScript(t, "touch "+started+"\n")}}, document)
	if _, err := os.Stat(started); err == nil {
		t.Error("the program started")
	}
	if string(got.Repositories[0].Draft) != `{"none":"program-failed","exit":1}` || !strings.Contains(printed, "the repository has 101 commits, and the program takes at most 100.") {
		t.Errorf("the draft is %s and the step printed %q", got.Repositories[0].Draft, printed)
	}
}

// TestARepositoryThatTheRunDidNotPushGetsNoProgram is an entry with its commit alone.
func TestARepositoryThatTheRunDidNotPushGetsNoProgram(t *testing.T) {
	document := passedDocument()
	document.Repositories = append(document.Repositories, draftRepository{System: "git.example.com", Path: "acme/lib", Commit: baseID, Draft: placeholder})
	started := filepath.Join(t.TempDir(), "count")
	_, _ = runProgram(t, &submitProgram{command: []string{programScript(t, "echo x >> "+started+"\n")}}, document)
	data, _ := os.ReadFile(started)
	if string(data) != "x\n" {
		t.Errorf("the program ran %q times for 2 entries, 1 of them pushed", data)
	}
}

// TestTheProgramsErrorLinesHideASecret is a program that prints a registered secret.
func TestTheProgramsErrorLinesHideASecret(t *testing.T) {
	got, printed := runProgram(t, &submitProgram{command: []string{programScript(t, "echo 'token ghp_abcdefghijklmnopqrstuvwxyz0123456789 end' >&2\n")}}, passedDocument())
	_ = got
	if strings.Contains(printed, "ghp_abcdefghijklmnopqrstuvwxyz0123456789") {
		t.Errorf("the step printed a token: %q", printed)
	}
}

// TestTheProgramGetsNoVariableOfQoryAndNoPrompt is a person's environment with the variables that
// qory runs with (an access key, a server secret, a run key, a status descriptor, a value of the
// contract's inputs) and the person's login and network variables: the program gets none
// whose name starts with QORY_ except the contract's inputs, gets the login and network variables,
// and cannot prompt.
func TestTheProgramGetsNoVariableOfQoryAndNoPrompt(t *testing.T) {
	for name, value := range map[string]string{
		"QORY_ACCESS_KEY_SECRET": "secret-a", "QORY_SERVER_SECRET": "secret-b", "QORY_RUN_KEY": "secret-c",
		"QORY_STATUS_FD": "9", "QORY_SUBMIT_TITLE": "from the shell", "QORY_ANYTHING": "x",
		"GH_TOKEN": "person-login", "SSH_AUTH_SOCK": "/tmp/agent", "HTTPS_PROXY": "http://proxy.test:3128",
		"GIT_TERMINAL_PROMPT": "1", "GH_PROMPT_DISABLED": "0",
	} {
		t.Setenv(name, value)
	}
	seen := filepath.Join(t.TempDir(), "seen")
	program := &submitProgram{command: []string{programScript(t, "env | sort > "+seen+"\n"+fillScript)}}
	runProgram(t, program, passedDocument())
	data, err := os.ReadFile(seen)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for line := range strings.Lines(string(data)) {
		name, value, _ := strings.Cut(strings.TrimSuffix(line, "\n"), "=")
		got[name] = value
	}
	for name := range got {
		if strings.HasPrefix(name, "QORY_") && !strings.HasPrefix(name, "QORY_SUBMIT_") {
			t.Errorf("the program has %s", name)
		}
	}
	if got["QORY_SUBMIT_TITLE"] != "Add a page" {
		t.Errorf("QORY_SUBMIT_TITLE is %q, want the contract's value and not the shell's", got["QORY_SUBMIT_TITLE"])
	}
	for name, want := range map[string]string{"GH_TOKEN": "person-login", "SSH_AUTH_SOCK": "/tmp/agent", "HTTPS_PROXY": "http://proxy.test:3128",
		"GIT_TERMINAL_PROMPT": "0", "GH_PROMPT_DISABLED": "1"} {
		if got[name] != want {
			t.Errorf("%s is %q, want %q", name, got[name], want)
		}
	}
}

// TestAProgramThatEndsWithAHelperHoldingItsOutputHasItsDraft is a program that prints a whole draft,
// starts a helper that keeps the output open, and exits with 0: the wait for the output ends after
// the delay with exec.ErrWaitDelay, which is a normal end, so the draft is stored, not program-failed.
func TestAProgramThatEndsWithAHelperHoldingItsOutputHasItsDraft(t *testing.T) {
	program := &submitProgram{command: []string{programScript(t, fillScript+"sleep 60 &\nexit 0\n")}}
	got, printed := runProgram(t, program, passedDocument())
	if r := got.Repositories[0]; !strings.Contains(string(r.Draft), `"number":7`) {
		t.Errorf("the draft is %s, want the draft of the lines; the step printed %q", r.Draft, printed)
	}
	if strings.Contains(printed, "did not start") || strings.Contains(printed, "failed") {
		t.Errorf("the step printed %q, want no failure", printed)
	}
}

// TestTheProgramHasNoControllingTerminal is a program that tries to open the terminal: it cannot,
// so it can never ask the person a question. It redirects `true`: a failed redirect of the
// special builtin `:` ends dash, which is /bin/sh on Debian.
func TestTheProgramHasNoControllingTerminal(t *testing.T) {
	seen := filepath.Join(t.TempDir(), "seen")
	program := &submitProgram{command: []string{programScript(t, "if true </dev/tty 2>/dev/null; then echo tty; else echo no-tty; fi > "+seen+"\n"+fillScript)}}
	runProgram(t, program, passedDocument())
	data, _ := os.ReadFile(seen)
	if strings.TrimSpace(string(data)) != "no-tty" {
		t.Errorf("the program saw %q", data)
	}
}
