package render

import (
	"path/filepath"
	"slices"
	"strings"

	"github.com/qoryai/forager/wall"
)

// CheckForm is a command form that the session that writes the locked checks or one of
// its agents types, the same on every runtime: Form, the command with the places of
// [CheckWriterCommands] and * for any text; and Lets, what a rule of the form lets through
// that the form does not need, "" for a form with no *. A [CheckWriterGuard] turns each
// into a rule of its runtime.
type CheckForm struct {
	Form, Lets string
}

// SecretFilesFolder is the folder of the harness home, with forward slashes, whose
// secret-files.txt lists the files of secrets that the grep line of [checkWriterForms]
// leaves out. A runtime that blocks reads outside the working folders opens it.
const SecretFilesFolder = "modules/core/skills/run-artifacts"

// The git commands of the session: the status of the checkout, the diff of the start commit,
// whose last argument is the commit, the stash of every change outside .qory, which ends
// before the *' of ':!/[.]qory/*', and the reset to a commit that the checks script prints.
// With git 2.55, only ':!/[.]qory/*' keeps every file of .qory out of the stash, tracked or
// not, with git ignoring /.qory or not. Where git ignores /.qory, the stash with ':!/.qory'
// exits 1 and leaves the changes in place. ':!/[.]qory/' stashes the files of .qory where
// the checkout tracks files under .qory.
//
// shortcut: oldStashArgs is the stash that the harness writes up to its change to
// ':!/[.]qory/*'; remove it when no harness writes ':!/.qory'.
const (
	statusArgs   = " status --porcelain --untracked-files=all"
	diffArgs     = " diff --name-only --no-renames"
	stashArgs    = " stash push --include-untracked -- ':/' ':!/[.]qory/"
	oldStashArgs = " stash push --include-untracked -- ':/' ':!/.qory'"
	gitStatus    = "git" + statusArgs
	gitDiff      = "git" + diffArgs
	gitStash     = "git" + stashArgs
	gitReset     = "git reset --keep"
)

// The git commands of the session in the folder of a change request other than ".": the
// status, the diff and the stashes with the arguments of [gitStatus], [gitDiff] and
// [gitStash], and the reset as step begin prints it for that folder. {request} is the
// folder's name.
const (
	inRequest        = "git -C .qory/change-requests/{request}"
	gitStatusRequest = inRequest + statusArgs
	gitDiffRequest   = inRequest + diffArgs
	gitStashRequest  = inRequest + stashArgs
	gitResetRequest  = inRequest + " reset --keep"
)

// notInACommitID are the characters that a full commit id, 40 or 64 lower-case hex digits,
// does not have, and that a name of a branch, a tag or another revision has, such as
// HEAD~1, main or @{u}. A rule has no form for a count of characters, so a short id
// passes. The list has no :, which a rule that ends in :* reads as a prefix mark on Claude
// Code; a revision of hex digits and : names no commit, so a reset to it fails.
const notInACommitID = "ghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ~^@/._{}"

// notInTheStash are the characters with which the * of the stash rule could take in a second
// command or a redirect with no space before it, such as ':!/[.]qory/';id” or
// ':!/[.]qory/'$(id)”. The stash as the skills write it has none of them.
const notInTheStash = "$`&;|<>("

// checkWriterForms are the commands of the session that writes the locked checks: the forms
// of the checks script, the qory commands of the workflow, each in the one form that its
// skills write, with the lock types pulled by name; the versions script's compare of
// questions and its time, of a lock type's version and with no argument; the four git
// commands of the skills, as they write them, with the stash in two forms; the two find lines
// that list the links of a folder, one level of it or all of it, which every agent with a
// shell types; and the three lines with which the agent that writes the checks lists and
// searches files, as it has no Glob or Grep tool: ls -a of a folder, find of a name in a
// folder, and grep -r of a word that leaves out the files of secrets that the harness
// lists. The grep line contains the path of the list in the home, typed out, not
// $QORY_HARNESS_HOME: in don't-ask mode, Claude Code 2.1.346 denies a command with
// $QORY_HARNESS_HOME, also when a rule contains it as typed. For each folder of a change
// request other than ".", scope, freeze, run targeted and the end of the checks step with
// --folder and its name, and the status, the diff, the two stashes and the reset in the folder. No
// form runs a command of the build plan other than the targeted and the locked checks;
// [checkWriterDenied] are the forms that the session does not type.
var checkWriterForms = []CheckForm{
	{"{checks} resume", ""},
	{"{checks} changes", ""},
	{"{checks} step begin checks {workflow} --inputs {inputs} *",
		"any arguments after the inputs, options and any number of files"},
	{"{checks} notes *", "any agent and any option after it, --files with any path too; notes --tree is denied"},
	{"{checks} scope checks --inputs {inputs}", ""},
	{"{checks} scope checks --inputs {inputs} --folder {request}", ""},
	{"{checks} step end checks done", ""},
	{"{checks} step end checks done --report * --attempt * --pushed {lock}/main/*",
		"any text for the report and the attempts, and after main/"},
	{"{checks} step end checks failed", ""},
	{"{checks} step end checks failed --report *", "any text after --report"},
	{"{checks} step end checks done --folder {request}", ""},
	{"{checks} step end checks failed --folder {request}", ""},
	{"{checks} starts * * *", "any words for the run, the name and the limit, more than three too"},
	{"{checks} begin", ""},
	{"{checks} end {folder}/ --inputs {inputs}", ""},
	{"{checks} report * {folder}/.reports/*", "any words for the agent, and any text after .reports/, ../ too"},
	{"{checks} freeze checks --inputs {inputs}", ""},
	{"{checks} freeze checks --inputs {inputs} --folder {request}", ""},
	{"{checks} lock {folder}/{lock}.json --inputs {inputs}", ""},
	{"{checks} run locked --inputs {inputs}", ""},
	{"{checks} run locked * --inputs {inputs}", "any words before --inputs, options and a second --inputs too"},
	{"{checks} check points {folder}/points.json", ""},
	{"{checks} check questions --inputs {inputs} {folder}/questions.json", ""},
	{"{checks} findings open {in}/open-findings.json", ""},
	{"{checks} fixes", ""},
	{"{checks} diff --from * --uncommitted",
		"any words between --from and --uncommitted, options and names such as HEAD~1 too"},
	{"{checks} run targeted * --inputs {inputs}",
		"any words before --inputs, paths outside the checkout, options and a second --inputs too"},
	{"{checks} run targeted * --inputs {inputs} --folder {request}",
		"any words before --inputs, paths outside the checkout, options and a second --inputs too"},
	{"{qory} work-item show", ""},
	{"{qory} artifact pull", ""},
	{"{qory} artifact pull {lock}", ""},
	{"{qory} run verdict passed", ""},
	{"{qory} run verdict escalate --points {folder}/points.json", ""},
	{"{qory} run verdict changes-requested --points {folder}/points.json", ""},
	{"{qory} artifact push questions {folder}/questions.json", ""},
	{"{versions} compare questions * {folder}/questions.json", "any text for the version"},
	{"{versions} time {lock} *", "any text for the version"},
	{"{versions} time", ""},
	{gitStatus, ""},
	{gitDiff + " *", "any one word typed with no leading -, such as HEAD~1, and a word in quotes"},
	{gitStash + "*'",
		"any text with no space after [.]qory/, such as x, which leaves only .qory/x out of the stash; " +
			"a space, and so a further pathspec, is denied"},
	{"git" + oldStashArgs, ""},
	{gitReset + " *", "a short commit id, such as 0123abc, a name of hex digits and -, and a word in quotes"},
	{gitStatusRequest, ""},
	{gitDiffRequest + " *", "any one word typed with no leading -, such as HEAD~1, and a word in quotes"},
	{gitStashRequest + "*'",
		"any text with no space after [.]qory/, such as x, which leaves only .qory/x out of the stash; " +
			"a space, and so a further pathspec, is denied"},
	{inRequest + oldStashArgs, ""},
	{gitResetRequest + " *", "a short commit id, such as 0123abc, a name of hex digits and -, and a word in quotes"},
	{"find * -name .git -prune -o -type l -print",
		"any text for the folder; a find action that runs, deletes or writes is denied"},
	{"find * -maxdepth 1 -name .git -prune -o -type l -print",
		"any text for the folder; a find action that runs, deletes or writes is denied"},
	{"ls -a *", "any folder, outside the checkout too"},
	{"find * -name *",
		"any folder and any name, outside the checkout too; a find action that runs, deletes or writes is denied"},
	{"grep -r -n -I --exclude-from={home}/" + SecretFilesFolder + "/secret-files.txt -- *",
		"any word and any folder, outside the checkout too"},
}

// checkWriterDenied are the forms that the session does not type, which a runtime denies
// over every form of [checkWriterForms]: the forms of the checks script for other workflows,
// probe and run lint, types and build, which run commands of the build plan, lock --verify,
// check of a lock type, notes --tree, and run targeted with --commands or --artifacts, which
// can run a table or a build plan that the session wrote, in "." and in each folder; each
// find action that runs a command, deletes or writes a file, or reads the paths from a file;
// git diff and git reset with an option or a second argument, such as --output=<file>; the
// stash with a space after [.]qory/, such as a further pathspec ':!/src', with nothing after
// [.]qory/, or with a character of [notInTheStash] after [.]qory/; and git reset to a commit
// with a character of [notInACommitID], such as HEAD~1 or main. ':!/[.]qory/' stashes the
// files of .qory where the checkout tracks files under .qory. The diff, the stash and the
// reset in the folder of a change request get the rules of the diff, the stash and the
// reset. Each rule matches the command as typed, so a word in quotes or one that the shell
// builds can pass it. A find rule also stops a word of a path that has the action's text,
// such as tests-exec.
var checkWriterDenied = append([]string{
	"{checks} probe *",
	"{checks} run lint *",
	"{checks} run types *",
	"{checks} run build *",
	"{checks} lock *--verify*",
	"{checks} run targeted *--commands*",
	"{checks} run targeted *--artifacts*",
	"{checks} check {lock} *",
	"{checks} notes *--tree*",
	"find *-exec*",
	"find *-ok*",
	"find *-delete*",
	"find *-fprint*",
	"find *-fls*",
	"find *-files0-from*",
	gitDiff + " -*",
	gitDiff + " * *",
	gitStash + "* *",
	gitStash + "'",
	gitReset + " -*",
	gitReset + " * *",
	gitDiffRequest + " -*",
	gitDiffRequest + " * *",
	gitStashRequest + "* *",
	gitStashRequest + "'",
	gitResetRequest + " -*",
	gitResetRequest + " * *",
}, slices.Concat(withACharOf(gitReset+" ", notInACommitID), withACharOf(gitResetRequest+" ", notInACommitID),
	withACharOf(gitStash, notInTheStash), withACharOf(gitStashRequest, notInTheStash))...)

// withACharOf are the forms of prefix followed by text with a character of chars, one form
// for each character.
func withACharOf(prefix, chars string) []string {
	var forms []string
	for _, c := range chars {
		forms = append(forms, prefix+"*"+string(c)+"*")
	}
	return forms
}

// CheckWriterCommands are the commands of [checkWriterForms] for p, each once, in their
// order, and deny, those of [checkWriterDenied]. A runtime allows each of allow and denies
// each of deny, with deny over allow, and nothing else. skills is the folder of the
// harness's skill running-a-workflow in the runtime's home. The places of a form are:
// {checks} and {versions}, its checks.cjs and versions.cjs; {home}, the home p.Home,
// cleaned, with forward slashes; {qory}, qory in the wall; {inputs}, the run's
// inputs.json; {in}, the inputs folder; {folder}, each artifact folder of p, one command
// per folder; {workflow}, the session's workflow; {lock}, each lock type of p, one command
// per type, none with no lock type; {request}, each name of p.ChangeRequests, one command
// per name, none with no name.
func CheckWriterCommands(p CheckWriterPlaces, skills string) (allow, deny []string) {
	var forms []string
	for _, f := range checkWriterForms {
		forms = append(forms, f.Form)
	}
	return expandForms(forms, p, skills), expandForms(checkWriterDenied, p, skills)
}

// expandForms is each of forms with the places of [CheckWriterCommands], each once.
func expandForms(forms []string, p CheckWriterPlaces, skills string) []string {
	var out []string
	for _, form := range forms {
		folders, locks, requests := []string{""}, []string{""}, []string{""}
		if strings.Contains(form, "{folder}") {
			folders = p.Artifacts
		}
		if strings.Contains(form, "{lock}") {
			locks = p.Locks
		}
		if strings.Contains(form, "{request}") {
			requests = p.ChangeRequests
		}
		for _, folder := range folders {
			for _, lock := range locks {
				for _, request := range requests {
					c := strings.NewReplacer("{checks}", skills+"/checks.cjs", "{versions}", skills+"/versions.cjs",
						"{home}", filepath.ToSlash(filepath.Clean(p.Home)),
						"{qory}", wall.HelperPath, "{inputs}", p.Inputs+"/inputs.json", "{in}", p.Inputs,
						"{folder}", folder, "{workflow}", p.Workflow, "{lock}", lock, "{request}", request).Replace(form)
					if !slices.Contains(out, c) {
						out = append(out, c)
					}
				}
			}
		}
	}
	return out
}
