package sessionguard_test

import (
	"os"
	"strings"
	"testing"

	"github.com/qoryai/qory/internal/sessionguard"
)

// commands are rules with a form of each kind: with a last word of any text, with no *,
// with a * in a word, with the character *, and denied.
var commands = sessionguard.Rules{
	Commands:  []string{"/s/checks.cjs *", "/qory/qory run verdict passed", "find * -name *", "git stash -- ':!/x/*'", `du './r/\*' -s`},
	Denied:    []string{"find *-exec*", "git stash -- ':!/x/* *'", "/s/checks.cjs *--tree*"},
	Reviewers: []string{"correctness-reviewer"},
}

// TestCommand: each simple command of a text needs a form, a quote hides no word, and what
// a shell could turn into another command is refused.
func TestCommand(t *testing.T) {
	for _, c := range []struct {
		name, text string
		allowed    bool
	}{
		{"a form", "/s/checks.cjs run targeted a", true},
		{"the bare command of a form with a last *", "/s/checks.cjs", true},
		{"a form with no *", "/qory/qory run verdict passed", true},
		{"a word after a form with no *", "/qory/qory run verdict passed x", false},
		{"another command", "npm test", false},
		{"a longer first word", "/s/checks.cjsx a", false},
		{"no command", "", false},
		{"white space alone", " \n\t", false},
		{"two commands", "/s/checks.cjs a && /s/checks.cjs b; /s/checks.cjs c\n/s/checks.cjs d", true},
		{"a pipe of two", "/s/checks.cjs a | /s/checks.cjs b", true},
		{"a second command after &&", "/s/checks.cjs a && npm test", false},
		{"a second command after ;", "/s/checks.cjs a;npm test", false},
		{"a second command after a line break", "/s/checks.cjs a\nnpm test", false},
		{"a second command after &", "/s/checks.cjs a & npm test", false},
		{"in the background", "/s/checks.cjs a &", false},
		{"an operator with no command before it", "&& /s/checks.cjs a", false},
		{"a separator in single quotes", "/s/checks.cjs 'a; npm test'", true},
		{"a separator in double quotes", `/s/checks.cjs "a && b"`, true},
		{"a variable in single quotes", "/s/checks.cjs '$HOME `id`'", true},
		{"a variable in double quotes", `/s/checks.cjs "$HOME"`, false},
		{"a substitution in double quotes", "/s/checks.cjs \"`id`\"", false},
		{"a backslash in double quotes", `/s/checks.cjs "a\"b"`, false},
		{"a variable", "/s/checks.cjs $HOME", false},
		{"a substitution", "/s/checks.cjs $(id)", false},
		{"a substitution with backticks", "/s/checks.cjs `id`", false},
		{"a process substitution", "/s/checks.cjs <(id)", false},
		{"a redirect", "/s/checks.cjs a >x", false},
		{"a redirect of errors", "/s/checks.cjs a 2>x", false},
		{"a here document", "/s/checks.cjs a <<EOF\nx\nEOF", false},
		{"a group", "(/s/checks.cjs a)", false},
		{"braces", "/s/checks.cjs {a,b}", false},
		{"a wildcard", "/s/checks.cjs *.go", false},
		{"a backslash", `/s/checks.cjs a\ b`, false},
		{"a line that goes on", "/s/checks.cjs a \\\n b", false},
		{"a comment", "/s/checks.cjs a # b", false},
		{"a # in a word", "/s/checks.cjs a#b", true},
		{"a home folder", "/s/checks.cjs ~/x", false},
		{"a quote with no end", "/s/checks.cjs 'a", false},
		{"a double quote with no end", `/s/checks.cjs "a`, false},
		{"a carriage return", "/s/checks.cjs a\rnpm test", false},
		{"an assignment before the command", "X=1 /s/checks.cjs a", false},
		{"a quoted command name", "'/s/checks.cjs' a", true},
		{"a denied word", "find . -name x -exec id +", false},
		{"a denied word in quotes", "find . -name x '-exec' id +", false},
		{"a denied word in parts", `find . -name x -ex"ec" id +`, false},
		{"a denied option in quotes", "/s/checks.cjs notes '--tree'", false},
		{"a command in one quoted word", "'find . -name x'", false},
		{"a form with quotes", "git stash -- ':!/x/*'", true},
		{"a form with other quotes", `git stash -- ":!/x/*"`, true},
		{"a second word past a form with quotes", "git stash -- ':!/x/*' ':!/y'", false},
		{"the character *", "du './r/*' -s", true},
		{"the character * with no quotes, a wildcard", "du ./r/* -s", false},
		{"a word for the character *", "du './r/x' -s", false},
		{"nothing for the character *", "du './r/' -s", false},
		{"more words for the character *", "du './r/*' -a './r/*' -s", false},
		{"a word after a form with the character *", "du './r/*' -s x", false},
	} {
		if err := commands.Command("", c.text); (err == nil) != c.allowed {
			t.Errorf("%s: %q: allowed is %v, want %v: %v", c.name, c.text, err == nil, c.allowed, err)
		}
	}
}

// TestAReviewerRunsNoCommandAndStartsNoAgent: a reviewer's calls are refused where those of
// the session's main agent and of another agent are not.
func TestAReviewerRunsNoCommandAndStartsNoAgent(t *testing.T) {
	const own = "/s/checks.cjs a"
	for _, agent := range []string{"", "implementer"} {
		if commands.Command(agent, own) != nil || commands.Start(agent) != nil {
			t.Errorf("the agent %q may not run a command or start an agent", agent)
		}
	}
	if err := commands.Command("correctness-reviewer", own); err == nil || !strings.Contains(err.Error(), "qory_review") {
		t.Errorf("a reviewer's command: %v", err)
	}
	if commands.Start("correctness-reviewer") == nil {
		t.Error("a reviewer starts an agent")
	}
}

// TestEditAndView: a file is judged by the path that the operating system opens, so a link
// and a .. lead out of no folder, and no agent writes a git folder.
func TestEditAndView(t *testing.T) {
	root := t.TempDir()
	at := func(p string) string { return root + "/" + p }
	for _, dir := range []string{"copy/src", "reports", "reports/a/b", "outside", "copy/sub/.git"} {
		if err := os.MkdirAll(at(dir), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for link, target := range map[string]string{
		"reports/out": at("outside"), "reports/up": "../outside", "reports/dangling": at("outside/new.md"),
		"reports/loop": "loop", "reports/hidden": at("copy/.env"), "copy/meta": "sub/.git", "reports/r.json": at("outside/r.json"),
		"linked": at("reports"), "reports/deep": at("reports/a/b"),
	} {
		if err := os.Symlink(target, at(link)); err != nil {
			t.Fatal(err)
		}
	}
	review := sessionguard.Rules{
		Read: []string{at("copy"), at("reports")}, Excluded: []string{".env*"},
		Write: []string{at("reports")}, NoEdit: []string{at("copy")}, Reviewers: []string{"r", "correctness-reviewer"},
	}
	writer := sessionguard.Rules{Read: []string{at("copy")}, Write: []string{at("copy")}}
	for _, c := range []struct {
		name, agent, path string
		rules             sessionguard.Rules
		allowed           bool
	}{
		{"a file of the reports", "", at("reports/points.json"), review, true},
		{"a new folder of the reports", "", at("reports/a/b.md"), review, true},
		{"a relative path", "", "../reports/points.json", review, true},
		{"through a link to the reports", "", at("linked/points.json"), review, true},
		{"the reports folder itself", "", at("reports"), review, false},
		{"the copy", "", at("copy/src/a.go"), review, false},
		{"a relative path in the copy", "", "src/a.go", review, false},
		{"out through ..", "", at("reports/../outside/x"), review, false},
		{"out through a link", "", at("reports/out/x"), review, false},
		{"out through a relative link", "", at("reports/up/x"), review, false},
		{"out for the system, inside by name", "", at("reports/out/../x"), review, false},
		{"inside for the system, out by name", "", at("reports/deep/../../x"), review, false},
		{"a link to a file that is not there", "", at("reports/dangling"), review, false},
		{"a link to itself", "", at("reports/loop"), review, false},
		{"a folder with a longer name", "", at("reports-2/x"), review, false},
		{"no path", "", "", review, false},
		{"a path with a NUL", "", at("reports/a\x00b"), review, false},
		{"a reviewer's report", "correctness-reviewer", at("reports/correctness-reviewer.json"), review, true},
		{"another reviewer's report", "correctness-reviewer", at("reports/r.json"), review, false},
		{"a reviewer's report below a folder", "correctness-reviewer", at("reports/a/correctness-reviewer.json"), review, false},
		{"a reviewer's report that is a link", "r", at("reports/r.json"), review, false},
		{"the checkout", "", at("copy/src/a.go"), writer, true},
		{"a git folder", "", at("copy/.git/hooks/pre-commit"), writer, false},
		{"a git file", "", at("copy/.git"), writer, false},
		{"a git folder further down", "", at("copy/sub/.git/config"), writer, false},
		{"a git folder in capitals", "", at("copy/sub/.GIT/config"), writer, false},
		{"a git folder through a link", "", at("copy/meta/config"), writer, false},
		{"a name that starts as a git folder's", "", at("copy/.gitignore"), writer, true},
	} {
		if err := c.rules.Edit(c.agent, at("copy"), c.path); (err == nil) != c.allowed {
			t.Errorf("edit %s: allowed is %v, want %v: %v", c.name, err == nil, c.allowed, err)
		}
	}
	for _, c := range []struct {
		name, path string
		allowed    bool
	}{
		{"the copy", at("copy/src/a.png"), true},
		{"a relative path", "src/a.png", true},
		{"outside", at("outside/a.png"), false},
		{"out through a link", at("reports/out/a.png"), false},
		{"a file of secrets", at("copy/.env.local"), false},
		{"a file of secrets in capitals", at("copy/.ENV.local"), false},
		{"a file of secrets through a link", at("reports/hidden"), false},
	} {
		if err := review.View(at("copy"), c.path); (err == nil) != c.allowed {
			t.Errorf("view %s: allowed is %v, want %v: %v", c.name, err == nil, c.allowed, err)
		}
	}
}
