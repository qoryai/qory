package claude

import (
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/qoryai/qory/internal/render"
)

// checkWriterSkills is the folder of the skill running-a-workflow in the plugin of the
// harness home, with the checks script of [reviewChecksScript] and versions.cjs.
func checkWriterSkills(home string) string {
	return filepath.Dir(reviewChecksScript(home))
}

// bashRules are the Bash rules of commands, the commands of [render.CheckWriterCommands],
// as Claude Code matches them (https://code.claude.com/docs/en/permissions, "Wildcard
// patterns", "Compound commands" and "Wrappers"):
//
//   - A rule matches the whole command text, and * matches any text, spaces included. A
//     rule with no * matches one exact command, and a rule that ends in " *", its only *,
//     also matches the bare command.
//   - Claude Code splits a command at &&, ||, ;, |, |&, & and newlines, and every part must
//     match a rule, so "<checks script> resume; npm test" needs a rule for npm test.
//   - An allow rule does not match past a leading assignment, other than of a variable that
//     Claude Code lists as known-safe. Each command starts with an absolute path, git, find,
//     ls or grep, never with *, so QORY_HARNESS_HOME=/x <checks script> matches no rule. A deny
//     rule matches past any leading assignment.
//   - In don't-ask mode, Claude Code 2.1.346 denies a command with $QORY_HARNESS_HOME,
//     also when a rule contains it as typed, so each rule contains the path typed out.
//     TestClaudeCodeDeniesTheHomeVariableNotTheReadBlock shows it.
//   - A subagent gets the session's rules (https://code.claude.com/docs/en/sub-agents,
//     "Built-in subagents" and "Restrict which tools a subagent can use"), so the rule of
//     run targeted covers the agent that writes the checks.
//
// shortcut: the list of known-safe variables is not published, so no test shows that
// QORY_HARNESS_HOME is not on it; replace this note when Claude Code publishes the list.
// shortcut: the docs state for deny and ask rules alone that a command inside $( ) is
// checked; no test shows that an allow rule does not cover one in an argument.
// shortcut: Claude Code runs its read-only commands, such as cat, ls, grep, find and the
// read-only forms of git, with no rule in every mode ("Read-only commands"), so dontAsk does
// not deny those.
// shortcut: git is found on PATH; the session can edit no folder of PATH that the image
// sets, see [render.CheckWriterPlaces.Write].
// shortcut: a rule has no form for 40 or 64 hex digits. The deny rules refuse, as typed, an
// option or a second word after git diff and git reset --keep, and a character that no
// commit id has after the reset; a word in quotes, a short id or a name of hex digits and -
// still passes. The stash and the reset run the hooks of the checkout's .git, and git status
// runs its core.fsmonitor. The file tools write no .git, but a program that the session
// starts, such as the tests that run targeted runs, can write .git/hooks or .git/config, and
// a folder that the session fills with HEAD, objects and refs is a repository for a git
// that starts in it. That gives the session no more than run targeted gives it behind the
// wall, and qory checks the checkout before the host's git reads it after the run.
func bashRules(commands []string) []string {
	rules := make([]string, 0, len(commands))
	for _, c := range commands {
		rules = append(rules, "Bash("+c+")")
	}
	return rules
}

// gitFolderRules are the Edit rules of every git folder under dir, at any depth, the
// folder or file .git itself included, such as the one of a further repository under
// .qory/repositories. An Edit rule covers every tool that edits files.
func gitFolderRules(dir string) []string {
	base := "Edit(/" + ruleGlob.Replace(dir) + "/**/.git"
	return []string{base + ")", base + "/**)"}
}

// CheckWriterSettings is settings, Claude Code's settings, as JSON with these changes, each
// rule once, and every other key as it is, with < > & unescaped:
//
//   - permissions.allow: every Bash rule of settings removed, so the composed settings add
//     no command; then the [bashRules] of the allowed commands of
//     [render.CheckWriterCommands] for p, an Edit rule for each folder of p.Write, and a
//     Read and an Edit rule for each folder of p.Artifacts.
//   - permissions.deny: the [bashRules] of its denied commands, and [gitFolderRules] of
//     each folder of p.Write, so no file tool writes a hook or a config entry of a .git;
//     a program that the session runs can still write one, see [bashRules].
//   - permissions.additionalDirectories: each folder of p.Artifacts outside the folders of
//     p.Write, such as /tmp/qory-artifacts, then the folder of the home with the list of
//     secret files, [render.SecretFilesFolder], which the grep line reads when
//     permissions.blockReadsOutsideWorkingDirectories is set. The checkout's
//     .qory/artifacts is left out, as it lies in the checkout, where the session starts.
//     qory's note at preparation.FreshHome (internal/preparation/home.go) says that Claude
//     Code reads the list when it starts and leaves out a folder that does not exist then;
//     FreshHome makes /tmp/qory-artifacts only for a run that cannot write its checkout.
//   - permissions.defaultMode: dontAsk, which denies every command and edit that no rule
//     allows, without a prompt, and permissions.disableBypassPermissionsMode, with
//     disableAutoMode, "disable", so no mode of the session runs a tool that no rule allows.
//     The settings bind every agent of the session.
//   - disableSkillShellExecution and disableBundledSkills: true, as ReviewSettings sets
//     them.
//
// A home, an artifact folder, an inputs folder, a workflow, a lock type or a name of a
// change request folder with a * stops it, because a Bash rule reads the * as any text. An
// empty p.Inputs, no p.Artifacts or p.Write, an empty folder of either, or an empty name of
// a change request folder stops it, because its rule would cover every file or the
// checkout. A permissions that is no object, and an allow, a deny or an
// additionalDirectories that is no array, stop it.
func (claude) CheckWriterSettings(settings map[string]any, shown string, p render.CheckWriterPlaces) ([]byte, error) {
	for _, v := range slices.Concat([]string{p.Home}, p.Artifacts, []string{p.Inputs, p.Workflow}, p.Locks, p.ChangeRequests) {
		if strings.Contains(v, "*") {
			return nil, fmt.Errorf("remove the * from %s: a Bash rule reads it as any text, so the run does not start", v)
		}
	}
	if p.Inputs == "" || len(p.Artifacts) == 0 || slices.Contains(p.Artifacts, "") || len(p.Write) == 0 || slices.Contains(p.Write, "") ||
		slices.Contains(p.ChangeRequests, "") {
		return nil, errors.New("give each folder of the session that writes the locked checks a path: an empty one would cover every file, so the run does not start")
	}
	commands, denied := render.CheckWriterCommands(p, checkWriterSkills(p.Home))
	allow, deny := bashRules(commands), bashRules(denied)
	for _, dir := range p.Write {
		for _, rule := range gitFolderRules(dir) {
			if !slices.Contains(deny, rule) {
				deny = append(deny, rule)
			}
		}
		allow = append(allow, pathRule("Edit", dir))
	}
	var outside []string
	for _, dir := range p.Artifacts {
		allow = append(allow, pathRule("Read", dir), pathRule("Edit", dir))
		if !slices.ContainsFunc(p.Write, func(w string) bool { return dir == w || strings.HasPrefix(dir, strings.TrimSuffix(w, "/")+"/") }) {
			outside = append(outside, dir)
		}
	}
	withoutBashRules(settings)
	settings["disableSkillShellExecution"] = true
	settings["disableBundledSkills"] = true
	settings["disableAutoMode"] = "disable"
	// The grep line reads the list of secret files in the home, outside the working folders.
	outside = append(outside, filepath.Join(p.Home, filepath.FromSlash(render.SecretFilesFolder)))
	return withRules(settings, shown, "the session that writes the locked checks", deny, allow, outside)
}

// withoutBashRules removes each Bash rule from permissions.allow of settings: the tool name
// Bash alone or with a pattern. A permissions that is no object, or an allow that is no
// array, stays as it is, and [addRules] stops it.
func withoutBashRules(settings map[string]any) {
	permissions, ok := settings["permissions"].(map[string]any)
	if !ok {
		return
	}
	allow, ok := permissions["allow"].([]any)
	if !ok {
		return
	}
	permissions["allow"] = slices.DeleteFunc(slices.Clone(allow), func(v any) bool {
		rule, _ := v.(string)
		rule = strings.TrimSpace(rule)
		return rule == "Bash" || strings.HasPrefix(rule, "Bash(")
	})
}
