package render

import (
	"path/filepath"
	"slices"
	"strings"

	"github.com/qoryai/forager/wall"
)

// CheckForm is a command form that the session that writes the locked checks or one of
// its agents types, the same on every runtime: Form, the command with the places of
// [CheckForm.Commands] and * for any text; Place, the file under the harness's modules
// folder that writes it, [WorkflowSkill] for the skill or command of the session's
// workflow, "" for a form that the runtime's tests compare in another way; and Lets, what
// a rule of the form lets through that the form does not need, "" for a form with no *.
// A [CheckWriterGuard] turns each into a rule of its runtime.
type CheckForm struct {
	Form, Place, Lets string
}

// WorkflowSkill is the [CheckForm.Place] of a form that the skill or command of the
// session's workflow writes. The stack names that workflow, so qory has no path for it.
const WorkflowSkill = "{workflow}"

// The other files of the harness that write the forms of [checkWriterForms].
const (
	runningSkill     = "core/skills/running-a-workflow/SKILL.md"
	checkWriterAgent = "software-factory/agents/acceptance-check-writer.md"
	exploringSkill   = "software-factory/skills/exploring-code/SKILL.md"
)

// SecretFilesFolder is the folder of the harness home, with forward slashes, whose
// secret-files.txt lists the files of secrets that the grep line of [checkWriterForms]
// leaves out. A runtime that blocks reads outside the working folders opens it.
const SecretFilesFolder = "modules/core/skills/run-artifacts"

// The git commands of the session: the status of the checkout, the diff of the start commit,
// whose last argument is the commit, and the reset to a commit that the checks script prints.
const (
	statusArgs = " status --porcelain --untracked-files=all"
	diffArgs   = " diff --name-only --no-renames"
	gitStatus  = "git" + statusArgs
	gitDiff    = "git" + diffArgs
	gitReset   = "git reset --keep"
)

// checksDiff is the diff of the checks script from a commit to the working folder,
// uncommitted changes included, whose file the session passes to the check reviewer: the
// form up to the commit, and what follows the commit, in "." and, with --folder and its
// name, in the folder of a change request.
const (
	checksDiff      = "{checks} diff --from"
	checksDiffAfter = " --uncommitted"
)

// readFile is the read of a file with each line and its number, which the skills write for
// a file of an artifact folder, such as the build plan.
const readFile = "grep -a -n -- ''"

// The git commands of the session in the folder of a change request other than ".": the
// status and the diff with the arguments of [gitStatus] and [gitDiff], and the stash and the
// reset as step begin prints them for that folder. {request} is the folder's name.
const (
	inRequest        = "git -C .qory/change-requests/{request}"
	gitStatusRequest = inRequest + statusArgs
	gitDiffRequest   = inRequest + diffArgs
	gitStashRequest  = inRequest + " stash push --include-untracked -- ':/' ':!/.qory'"
	gitResetRequest  = inRequest + " reset --keep"
)

// notInACommitID are the characters that a full commit id, 40 or 64 lower-case hex digits,
// does not have, and that a name of a branch, a tag or another revision has, such as
// HEAD~1, main or @{u}. A rule has no form for a count of characters, so a short id
// passes. The list has no :, which a rule that ends in :* reads as a prefix mark on Claude
// Code; a revision of hex digits and : names no commit, so a reset to it fails.
const notInACommitID = "ghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ~^@/._{}"

// checkWriterForms are the commands of the session that writes the locked checks: the forms
// of the checks script, the qory commands of the workflow, each in the one form that its
// skills write, with the lock types pulled by name; the versions script's compare of
// questions; the four git commands of the skills, as they write them; the two find lines
// that list the links of a folder, one level of it or all of it, which every agent with a
// shell types; the three lines with which the agent that writes the checks lists and
// searches files, as it has no Glob or Grep tool: ls -a of a folder, find of a name in a
// folder, and grep -r of a word that leaves out the files of secrets that the harness
// lists; and the read of a file of an artifact folder, [readFile]. The grep -r line
// contains the path of the list in the home, typed out, not $QORY_HARNESS_HOME: in
// don't-ask mode, Claude Code 2.1.346 denies a command with $QORY_HARNESS_HOME, also when
// a rule contains it as typed. For each folder of a change request other than ".", scope,
// freeze, run targeted and the end of the checks step with --folder and its name, and the
// status, the diff, the stash and the reset in the folder. No form runs a command of the
// build plan other than the targeted and the locked checks; [checkWriterDenied] are the
// forms that the session does not type.
var checkWriterForms = []CheckForm{
	{"{checks} resume", WorkflowSkill, ""},
	{"{checks} changes", WorkflowSkill, ""},
	{"{checks} step begin checks {workflow} --inputs {inputs} *", WorkflowSkill,
		"any arguments after the inputs, options and any number of files"},
	{"{checks} notes *", runningSkill, "any agent and any option after it, --files with any path too; notes --tree is denied"},
	{"{checks} scope checks --inputs {inputs}", WorkflowSkill, ""},
	{"{checks} scope checks --inputs {inputs} --folder {request}", WorkflowSkill, ""},
	{"{checks} step end checks done", WorkflowSkill, ""},
	{"{checks} step end checks done --report * --attempt * --pushed {lock}/main/*", WorkflowSkill,
		"any text for the report and the attempts, and after main/"},
	{"{checks} step end checks failed", WorkflowSkill, ""},
	{"{checks} step end checks failed --report *", WorkflowSkill, "any text after --report"},
	{"{checks} step end checks done --folder {request}", WorkflowSkill, ""},
	{"{checks} step end checks failed --folder {request}", WorkflowSkill, ""},
	{"{checks} starts * * 3", runningSkill, "any words for the run and the name, more than two too"},
	{"{checks} begin", runningSkill, ""},
	{"{checks} report * {folder}/.reports/*", runningSkill, "any words for the agent, and any text after .reports/, ../ too"},
	{"{checks} freeze checks --inputs {inputs}", WorkflowSkill, ""},
	{"{checks} freeze checks --inputs {inputs} --folder {request}", WorkflowSkill, ""},
	{"{checks} lock {folder}/{lock}.json --inputs {inputs}", WorkflowSkill, ""},
	{"{checks} run locked --inputs {inputs}", WorkflowSkill, ""},
	{"{checks} run locked * --inputs {inputs}", WorkflowSkill, "any words before --inputs, options and a second --inputs too"},
	{"{checks} check points {folder}/points.json", runningSkill, ""},
	{"{checks} check questions --inputs {inputs} {folder}/questions.json", runningSkill, ""},
	{"{checks} findings open {in}/open-findings.json", runningSkill, ""},
	{"{checks} fixes", runningSkill, ""},
	{checksDiff + " *" + checksDiffAfter, WorkflowSkill,
		"a short commit id, such as 0123abc, a name of hex digits and -, and a word in quotes"},
	{checksDiff + " *" + checksDiffAfter + " --folder {request}", WorkflowSkill,
		"a short commit id, such as 0123abc, a name of hex digits and -, and a word in quotes"},
	{"{checks} run targeted * --inputs {inputs}", checkWriterAgent,
		"any words before --inputs, paths outside the checkout, options and a second --inputs too"},
	{"{checks} run targeted * --inputs {inputs} --folder {request}", checkWriterAgent,
		"any words before --inputs, paths outside the checkout, options and a second --inputs too"},
	{"{qory} work-item show", "", ""},
	{"{qory} artifact pull", "", ""},
	{"{qory} artifact pull {lock}", "", ""},
	{"{qory} run verdict passed", "", ""},
	{"{qory} run verdict escalate --points {folder}/points.json", "", ""},
	{"{qory} run verdict changes-requested --points {folder}/points.json", "", ""},
	{"{qory} artifact push questions {folder}/questions.json", "", ""},
	{"{versions} compare questions * {folder}/questions.json", "", "any text for the version"},
	{gitStatus, "", ""},
	{gitDiff + " *", "", "any one word typed with no leading -, such as HEAD~1, and a word in quotes"},
	{"git stash push --include-untracked -- ':/' ':!/.qory'", "", ""},
	{gitReset + " *", "", "a short commit id, such as 0123abc, a name of hex digits and -, and a word in quotes"},
	{gitStatusRequest, "", ""},
	{gitDiffRequest + " *", "", "any one word typed with no leading -, such as HEAD~1, and a word in quotes"},
	{gitStashRequest, "", ""},
	{gitResetRequest + " *", "", "a short commit id, such as 0123abc, a name of hex digits and -, and a word in quotes"},
	{"find * -name .git -prune -o -type l -print", exploringSkill,
		"any text for the folder; a find action that runs, deletes or writes is denied"},
	{"find * -maxdepth 1 -name .git -prune -o -type l -print", exploringSkill,
		"any text for the folder; a find action that runs, deletes or writes is denied"},
	{"ls -a *", checkWriterAgent, "any folder, outside the checkout too"},
	{"find * -name *", checkWriterAgent,
		"any folder and any name, outside the checkout too; a find action that runs, deletes or writes is denied"},
	{"grep -r -n -I --exclude-from={home}/" + SecretFilesFolder + "/secret-files.txt -- *", checkWriterAgent,
		"any word and any folder, outside the checkout too"},
	{readFile + " {folder}/*", "", "any file of the folder, in a folder below it too"},
}

// checkWriterDenied are the forms that the session does not type, which a runtime denies
// over every form of [checkWriterForms]: the forms of the checks script for other workflows,
// probe and run lint, types and build, which run commands of the build plan, lock --verify,
// check of a lock type, notes --tree, and run targeted with --commands or --artifacts, which
// can run a table or a build plan that the session wrote, in "." and in each folder; each
// find action that runs a command, deletes or writes a file, or reads the paths from a file;
// git diff and git reset with an option or a second argument, such as --output=<file>, or
// with a tab, which a rule of * * does not stop; git reset to a commit with a character of
// [notInACommitID], such as HEAD~1 or main; the diff of the checks script, in "." and in
// each folder, with an option or a second word before --uncommitted, with a word that has
// such a character, or with a tab; and the read of a file with a word that starts with -,
// a second word, a tab, or a .., ? or [ in the path, so that no glob of the shell expands
// to a .. either. The diff and the reset in the folder of a change request get the rules
// of the diff and the reset. Each rule matches the command as typed, so a word in quotes or
// one that the shell builds can pass it. A find rule also stops a word of a path that has
// the action's text, such as tests-exec.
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
	gitDiff + " *\t*",
	gitReset + " -*",
	gitReset + " * *",
	gitReset + " *\t*",
	gitDiffRequest + " -*",
	gitDiffRequest + " * *",
	gitDiffRequest + " *\t*",
	gitResetRequest + " -*",
	gitResetRequest + " * *",
	gitResetRequest + " *\t*",
	checksDiff + " -*",
	checksDiff + " * *" + checksDiffAfter + "*",
	checksDiff + " *\t*",
	readFile + " -*",
	readFile + " * *",
	readFile + " *\t*",
	readFile + " *..*",
	readFile + " *?*",
	readFile + " *[*",
}, slices.Concat(notACommit(gitReset, ""), notACommit(gitResetRequest, ""), notACommit(checksDiff, checksDiffAfter+"*"))...)

// notACommit are the forms of prefix followed by a word with a character of
// [notInACommitID], then after, one form for each character.
func notACommit(prefix, after string) []string {
	var forms []string
	for _, c := range notInACommitID {
		forms = append(forms, prefix+" *"+string(c)+"*"+after)
	}
	return forms
}

// CheckWriterForms are the forms of the session that writes the locked checks, for a
// runtime's tests and docs.
func CheckWriterForms() []CheckForm {
	return slices.Clone(checkWriterForms)
}

// Commands is f's command for p, with skills the folder of the harness's skill
// running-a-workflow in the runtime's home: {checks} and {versions}, its checks.cjs and
// versions.cjs; {home}, the home p.Home, cleaned, with forward slashes; {qory}, qory in the
// wall; {inputs}, the run's inputs.json; {in}, the inputs folder; {folder}, each artifact
// folder of p, one command per folder; {workflow}, the session's workflow; {lock}, each
// lock type of p, one command per type, none with no lock type; {request}, each name of
// p.ChangeRequests, one command per name, none with no name.
func (f CheckForm) Commands(p CheckWriterPlaces, skills string) []string {
	return expandForms([]string{f.Form}, p, skills)
}

// CheckWriterCommands are the commands of [checkWriterForms] for p and the skills folder
// of [CheckForm.Commands], each once, in their order, and deny, those of
// [checkWriterDenied]. A runtime allows each of allow and denies each of deny, with deny
// over allow, and nothing else.
func CheckWriterCommands(p CheckWriterPlaces, skills string) (allow, deny []string) {
	var forms []string
	for _, f := range checkWriterForms {
		forms = append(forms, f.Form)
	}
	return expandForms(forms, p, skills), expandForms(checkWriterDenied, p, skills)
}

// expandForms is each of forms with the places of [CheckForm.Commands], each once.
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
