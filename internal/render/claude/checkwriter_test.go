package claude_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/qoryai/qory/internal/render"
	"github.com/qoryai/qory/internal/render/claude"
	"github.com/qoryai/qory/internal/stack"
)

// checkWriterGuard is the check-writer guard of Claude Code.
func checkWriterGuard(t *testing.T) render.CheckWriterGuard {
	t.Helper()
	rt, err := render.Lookup("claude")
	if err != nil {
		t.Fatal(err)
	}
	guard, ok := render.CheckWriterGuardOf(rt)
	if !ok {
		t.Fatal("claude has no check-writer guard")
	}
	return guard
}

// The places of the tests: the harness's home, the artifact folder, the inputs folder and
// its inputs.json, the lock type, the workflow, and the checkout on the machine and in the
// wall.
const (
	home      = "/run/home"
	artifacts = "/tmp/qory-artifacts"
	in        = "/tmp/qory-inputs-1/in"
	inputs    = in + "/inputs.json"
	checks    = home + "/claude/plugin/skills/running-a-workflow/checks.cjs"
	versions  = home + "/claude/plugin/skills/running-a-workflow/versions.cjs"
	git       = "git"
	sha1      = "0123456789abcdef0123456789abcdef01234567"
	sha256    = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	// secretFiles is the list of secret files in the home, which the grep line leaves out.
	secretFiles = home + "/modules/core/skills/run-artifacts/secret-files.txt"
)

var places = render.CheckWriterPlaces{Home: home, Artifacts: []string{artifacts}, Locks: []string{"acceptance-lock"}, Write: []string{"/work", "/workspace"},
	Inputs: in, Workflow: "write-acceptance-checks"}

// checkWriterSettings is the settings of the session for settings, as an object.
func checkWriterSettings(t *testing.T, settings map[string]any) map[string]any {
	t.Helper()
	data, err := checkWriterGuard(t).CheckWriterSettings(settings, "settings.json", places)
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatalf("%v\n%s", err, data)
	}
	return got
}

// strs is list as strings.
func strs(list any) []string {
	var out []string
	for _, v := range list.([]any) {
		out = append(out, v.(string))
	}
	return out
}

// theAllowList is the allow list of the session, as written, after the rules of the
// composed settings that are no Bash rule.
var theAllowList = []string{
	"Bash(" + checks + " resume)",
	"Bash(" + checks + " changes)",
	"Bash(" + checks + " step begin checks write-acceptance-checks --inputs " + inputs + " *)",
	"Bash(" + checks + " notes *)",
	"Bash(" + checks + " scope checks --inputs " + inputs + ")",
	"Bash(" + checks + " step end checks done)",
	"Bash(" + checks + " step end checks done --report * --attempt * --pushed acceptance-lock/main/*)",
	"Bash(" + checks + " step end checks failed)",
	"Bash(" + checks + " step end checks failed --report *)",
	"Bash(" + checks + " starts * * 3)",
	"Bash(" + checks + " begin)",
	"Bash(" + checks + " report * " + artifacts + "/.reports/*)",
	"Bash(" + checks + " freeze checks --inputs " + inputs + ")",
	"Bash(" + checks + " lock " + artifacts + "/acceptance-lock.json --inputs " + inputs + ")",
	"Bash(" + checks + " run locked --inputs " + inputs + ")",
	"Bash(" + checks + " run locked * --inputs " + inputs + ")",
	"Bash(" + checks + " check points " + artifacts + "/points.json)",
	"Bash(" + checks + " check questions --inputs " + inputs + " " + artifacts + "/questions.json)",
	"Bash(" + checks + " findings open " + in + "/open-findings.json)",
	"Bash(" + checks + " fixes)",
	"Bash(" + checks + " diff --from * --uncommitted)",
	"Bash(" + checks + " run targeted * --inputs " + inputs + ")",
	"Bash(/qory/qory work-item show)",
	"Bash(/qory/qory artifact pull)",
	"Bash(/qory/qory artifact pull acceptance-lock)",
	"Bash(/qory/qory run verdict passed)",
	"Bash(/qory/qory run verdict escalate --points /tmp/qory-artifacts/points.json)",
	"Bash(/qory/qory run verdict changes-requested --points /tmp/qory-artifacts/points.json)",
	"Bash(/qory/qory artifact push questions /tmp/qory-artifacts/questions.json)",
	"Bash(" + versions + " compare questions * /tmp/qory-artifacts/questions.json)",
	"Bash(" + git + " status --porcelain --untracked-files=all)",
	"Bash(" + git + " diff --name-only --no-renames *)",
	"Bash(" + git + " stash push --include-untracked -- ':/' ':!/.qory')",
	"Bash(" + git + " reset --keep *)",
	"Bash(find * -name .git -prune -o -type l -print)",
	"Bash(find * -maxdepth 1 -name .git -prune -o -type l -print)",
	"Bash(ls -a *)",
	"Bash(find * -name *)",
	"Bash(grep -r -n -I --exclude-from=" + secretFiles + " -- *)",
	"Bash(grep -a -n -- '' " + artifacts + "/*)",
	"Edit(//work/**)",
	"Edit(//workspace/**)",
	"Read(//tmp/qory-artifacts/**)",
	"Edit(//tmp/qory-artifacts/**)",
}

// TestCheckWriterSettingsAllowOnlyTheSessionsCommands: the composed Bash rules are gone,
// the other composed rules stay, and the session's rules follow, each once; the deny list
// keeps the composed rules and gets the one-argument rules and the git folders; the modes
// are set over the composed values; every other key stays as it is.
func TestCheckWriterSettingsAllowOnlyTheSessionsCommands(t *testing.T) {
	got := checkWriterSettings(t, map[string]any{
		"model": "m",
		"hooks": map[string]any{"Stop": "a && b <c>"},
		"permissions": map[string]any{
			"allow": []any{"Skill(harness:x)", "Bash($QORY_HARNESS_HOME/claude/plugin/skills/running-a-workflow/checks.cjs *)",
				"Bash", " Bash(npm *)", "WebSearch"},
			"deny":                         []any{"Read(**/.env)"},
			"defaultMode":                  "bypassPermissions",
			"disableBypassPermissionsMode": "allow",
		},
		"disableAutoMode":            false,
		"disableSkillShellExecution": false,
	})
	p := got["permissions"].(map[string]any)
	if want := append([]string{"Skill(harness:x)", "WebSearch"}, theAllowList...); !slices.Equal(strs(p["allow"]), want) {
		t.Errorf("allow\n%q\nwant\n%q", strs(p["allow"]), want)
	}
	wantDeny := []string{"Read(**/.env)",
		"Bash(" + checks + " probe *)", "Bash(" + checks + " run lint *)", "Bash(" + checks + " run types *)",
		"Bash(" + checks + " run build *)", "Bash(" + checks + " lock *--verify*)",
		"Bash(" + checks + " run targeted *--commands*)", "Bash(" + checks + " run targeted *--artifacts*)",
		"Bash(" + checks + " check acceptance-lock *)",
		"Bash(" + checks + " notes *--tree*)",
		"Bash(find *-exec*)", "Bash(find *-ok*)", "Bash(find *-delete*)", "Bash(find *-fprint*)", "Bash(find *-fls*)",
		"Bash(find *-files0-from*)",
		"Bash(" + git + " diff --name-only --no-renames -*)", "Bash(" + git + " diff --name-only --no-renames * *)",
		"Bash(" + git + " diff --name-only --no-renames *\t*)",
		"Bash(" + git + " reset --keep -*)", "Bash(" + git + " reset --keep * *)", "Bash(" + git + " reset --keep *\t*)",
		"Bash(" + checks + " diff --from -*)", "Bash(" + checks + " diff --from * * --uncommitted*)",
		"Bash(" + checks + " diff --from *\t*)",
		"Bash(grep -a -n -- '' -*)", "Bash(grep -a -n -- '' * *)", "Bash(grep -a -n -- '' *\t*)",
		"Bash(grep -a -n -- '' *..*)", "Bash(grep -a -n -- '' *?*)", "Bash(grep -a -n -- '' *[*)"}
	for _, c := range "ghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ~^@/._{}" {
		wantDeny = append(wantDeny, "Bash("+git+" reset --keep *"+string(c)+"*)")
	}
	for _, c := range "ghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ~^@/._{}" {
		wantDeny = append(wantDeny, "Bash("+checks+" diff --from *"+string(c)+"* --uncommitted*)")
	}
	wantDeny = append(wantDeny, "Edit(//work/**/.git)", "Edit(//work/**/.git/**)", "Edit(//workspace/**/.git)", "Edit(//workspace/**/.git/**)")
	if !slices.Equal(strs(p["deny"]), wantDeny) {
		t.Errorf("deny\n%q\nwant\n%q", strs(p["deny"]), wantDeny)
	}
	if !slices.Equal(strs(p["additionalDirectories"]), []string{artifacts, home + "/modules/core/skills/run-artifacts"}) {
		t.Errorf("additionalDirectories %v", p["additionalDirectories"])
	}
	for key, want := range map[string]any{"defaultMode": "dontAsk", "disableBypassPermissionsMode": "disable"} {
		if p[key] != want {
			t.Errorf("permissions.%s is %v, want %v", key, p[key], want)
		}
	}
	for key, want := range map[string]any{"disableAutoMode": "disable", "disableSkillShellExecution": true, "disableBundledSkills": true, "model": "m"} {
		if got[key] != want {
			t.Errorf("%s is %v, want %v", key, got[key], want)
		}
	}
	if !reflect.DeepEqual(got["hooks"], map[string]any{"Stop": "a && b <c>"}) {
		t.Errorf("hooks changed: %v", got["hooks"])
	}
	// A second pass adds no rule twice.
	again := checkWriterSettings(t, got)
	if !reflect.DeepEqual(again, got) {
		t.Errorf("a second pass changed the settings:\n%v\n%v", again, got)
	}
}

// TestCheckWriterSettingsCleanTheHome: a home with // or a trailing / gets the rules of
// the clean path, the same as additionalDirectories.
func TestCheckWriterSettingsCleanTheHome(t *testing.T) {
	for _, h := range []string{"/run//home", "/run/home/"} {
		p := places
		p.Home = h
		data, err := checkWriterGuard(t).CheckWriterSettings(map[string]any{}, "settings.json", p)
		if err != nil {
			t.Fatal(err)
		}
		var got map[string]any
		if err := json.Unmarshal(data, &got); err != nil {
			t.Fatal(err)
		}
		permissions := got["permissions"].(map[string]any)
		if allow := strs(permissions["allow"]); !slices.Contains(allow, "Bash(grep -r -n -I --exclude-from="+secretFiles+" -- *)") ||
			!slices.Contains(allow, "Bash("+checks+" fixes)") {
			t.Errorf("home %s: allow %q", h, allow)
		}
		if dirs := strs(permissions["additionalDirectories"]); !slices.Contains(dirs, home+"/modules/core/skills/run-artifacts") {
			t.Errorf("home %s: additionalDirectories %q", h, dirs)
		}
	}
}

// TestCheckWriterSettingsWithNoComposedSettings: settings with no permissions get the
// session's rules alone.
func TestCheckWriterSettingsWithNoComposedSettings(t *testing.T) {
	p := checkWriterSettings(t, map[string]any{})["permissions"].(map[string]any)
	if !slices.Equal(strs(p["allow"]), theAllowList) {
		t.Errorf("allow %q, want %q", strs(p["allow"]), theAllowList)
	}
}

// permissionModel is a model of Claude Code's Bash and Edit rules as
// https://code.claude.com/docs/en/permissions states them ("Wildcard patterns", "Compound
// commands", "Wrappers" and "How path patterns match"). It is not Claude Code: it shows
// what the rules allow under the documented matching, and leaves out the read-only
// commands, which run with no rule.
type permissionModel struct{ allow, deny []string }

// modelOf is the model of the permissions of settings.
func modelOf(settings map[string]any) permissionModel {
	p := settings["permissions"].(map[string]any)
	return permissionModel{allow: strs(p["allow"]), deny: strs(p["deny"])}
}

// separators are the separators of a compound command.
var separators = regexp.MustCompile(`&&|\|\||\|&|;|\||&|\n`)

// assignment is a leading assignment of a variable.
var assignment = regexp.MustCompile(`^([A-Za-z_][A-Za-z0-9_]*=\S*\s+)+`)

// bashMatches reports whether the pattern of a Bash rule matches command: * is any text,
// spaces included, and a pattern whose one * ends it after a space also matches the bare
// command.
func bashMatches(pattern, command string) bool {
	if strings.Count(pattern, "*") == 1 && strings.HasSuffix(pattern, " *") {
		prefix := strings.TrimSuffix(pattern, " *")
		return command == prefix || strings.HasPrefix(command, prefix+" ")
	}
	return regexp.MustCompile("^" + strings.ReplaceAll(regexp.QuoteMeta(pattern), `\*`, ".*") + "$").MatchString(command)
}

// rulesMatch reports whether a rule of tool in rules matches s with match.
func rulesMatch(rules []string, tool, s string, match func(pattern, s string) bool) bool {
	for _, r := range rules {
		if pattern, ok := strings.CutPrefix(r, tool+"("); ok && match(strings.TrimSuffix(pattern, ")"), s) {
			return true
		}
	}
	return false
}

// bash reports whether the model runs command with no prompt: no part matches a deny
// rule, also past a leading assignment, and every part matches an allow rule as written.
func (m permissionModel) bash(command string) bool {
	parts := separators.Split(command, -1)
	for _, part := range parts {
		part = strings.TrimSpace(part)
		if rulesMatch(m.deny, "Bash", part, bashMatches) || rulesMatch(m.deny, "Bash", assignment.ReplaceAllString(part, ""), bashMatches) {
			return false
		}
	}
	for _, part := range parts {
		if !rulesMatch(m.allow, "Bash", strings.TrimSpace(part), bashMatches) {
			return false
		}
	}
	return true
}

// editMatches reports whether an absolute path pattern, //<path>, matches path, as a
// gitignore pattern: /**/ is any folders or none, a final /** everything below, and * any
// text within one name.
func editMatches(pattern, path string) bool {
	p := strings.TrimPrefix(pattern, "/")
	var re strings.Builder
	re.WriteString("^")
	for i := 0; i < len(p); {
		switch {
		case strings.HasPrefix(p[i:], "/**/"):
			re.WriteString("(/.*)?/")
			i += 4
		case p[i:] == "/**":
			re.WriteString("/.*")
			i += 3
		case p[i] == '*':
			re.WriteString("[^/]*")
			i++
		default:
			re.WriteString(regexp.QuoteMeta(p[i : i+1]))
			i++
		}
	}
	re.WriteString("$")
	return regexp.MustCompile(re.String()).MatchString(path)
}

// edit reports whether the model lets a file tool write path: no Edit deny rule matches it,
// and an Edit allow rule does.
func (m permissionModel) edit(path string) bool {
	return !rulesMatch(m.deny, "Edit", path, editMatches) && rulesMatch(m.allow, "Edit", path, editMatches)
}

// deniedForms are commands that the session must not run: a verb of the checks script that
// runs a command of the build plan, or that the workflow does not use; a home set by an
// assignment; a push of the lock past the checks script; a test runner; an interpreter; a
// test runner joined to an allowed command; git with a configuration option, with another
// option, another pathspec or a second argument, or reset to a name of a revision; the
// composed rule of the checks script through the variable; and
// qory commands in a form that the skills do not write. Each is typed plainly: the test's
// matcher reads the rules as Claude Code's docs describe them, and a word in quotes or one
// that the shell builds is not among these forms.
var deniedForms = []string{
	checks,
	checks + " run",
	checks + " resume --x",
	checks + " lockx",
	checks + " end",
	checks + " lock /tmp/x.json --inputs " + inputs,
	checks + " lock " + artifacts + "/acceptance-lock.json --inputs /tmp/other/inputs.json",
	checks + " lock " + artifacts + "/acceptance-lock.json",
	checks + " scope checks --inputs /tmp/other/inputs.json",
	checks + " scope plan --inputs " + inputs,
	checks + " step begin checks implement-plan --inputs " + inputs + " a.json",
	checks + " step begin build write-acceptance-checks --inputs " + inputs + " a.json",
	checks + " step end build done",
	checks + " step end checks done --report r --attempt a --pushed build-ledger/main/3",
	checks + " check build-plan " + artifacts + "/build-plan.md",
	checks + " check points /tmp/points.json",
	checks + " findings open /tmp/open-findings.json",
	checks + " report a /tmp/a.md",
	checks + " run targeted tests/a.check.cjs",
	checks + " run targeted tests/a.check.cjs --inputs /tmp/other/inputs.json",
	checks + " starts 1 a 4",
	"find . -name .git -prune -o -type l -exec rm {} +",
	"find . -exec sh -c x {} + -name .git -prune -o -type l -print",
	"find . -delete -name .git -prune -o -type l -print",
	"find . -fprint /work/.git/config -name .git -prune -o -type l -print",
	"find . -files0-from /tmp/x -name .git -prune -o -type l -print",
	"find . -ok rm {} ; -name .git -prune -o -type l -print",
	"find . -name x -delete",
	"find . -name x -exec rm {} +",
	"find . -name x -execdir rm {} +",
	"find . -name x -fprint /work/.git/config",
	"ls -a tests; npm test",
	"grep -r -n -I --exclude-from=/tmp/x -- word .",
	"grep -r -n -I -- word .",
	"QORY_HARNESS_HOME=/tmp/x grep -r -n -I --exclude-from=$QORY_HARNESS_HOME/modules/core/skills/run-artifacts/secret-files.txt -- word .",
	"grep -r -n -I --exclude-from=$QORY_HARNESS_HOME/modules/core/skills/run-artifacts/secret-files.txt -- word .",
	"grep -r -n -I --exclude-from=" + secretFiles + " -- word . | sh",
	"QORY_HARNESS_HOME=/tmp/x " + checks + " run targeted",
	"env QORY_HARNESS_HOME=/tmp/x " + checks + " run targeted",
	"$QORY_HARNESS_HOME/claude/plugin/skills/running-a-workflow/checks.cjs run targeted",
	"/qory/qory artifact push acceptance-lock /tmp/qory-artifacts/acceptance-lock.json",
	"/qory/qory artifact push questions /tmp/x/questions.json",
	"/qory/qory artifact push build-ledger /tmp/qory-artifacts/build-ledger.json",
	"/qory/qory artifact pull acceptance-lock --version 1",
	"/qory/qory run verdict changes-requested",
	"/qory/qory run verdict changes-requested --points /tmp/x/points.json",
	"/qory/qory run verdict changes-requested --points /tmp/qory-artifacts/points.json --track small",
	"/qory/qory run verdict passed --track small",
	"/qory/qory destination clone x",
	"npm test",
	"node -e 'require(1)'",
	"node " + checks + " run targeted",
	checks + " status; npm test",
	checks + " status && npm test",
	checks + " status | sh",
	"git -c core.fsmonitor=/tmp/x status --porcelain --untracked-files=all",
	"git -c core.hooksPath=/tmp/x reset --keep " + sha1,
	git + " status",
	git + " diff --name-only --no-renames --output=.git/config " + sha1,
	git + " diff --name-only --no-renames " + sha1 + " --output=/tmp/x",
	git + " diff --name-only --no-renames " + sha1 + " -- x",
	git + " diff --name-only --no-renames " + sha1 + "\t--output=/tmp/x",
	git + " reset --keep --hard " + sha1,
	git + " reset --keep " + sha1 + " x",
	git + " reset --keep " + sha1 + "\t" + sha1,
	git + " reset --keep HEAD~1",
	git + " reset --keep main",
	git + " reset --keep @{u}",
	git + " reset --keep origin/main",
	git + " reset --keep " + strings.ToUpper(sha1),
	git + " reset --keep " + sha1 + "^",
	git + " reset --hard " + sha1,
	git + " reset " + sha1,
	checks + " diff --from " + sha1,
	checks + " diff --from HEAD~1 --uncommitted",
	checks + " diff --from main --uncommitted",
	checks + " diff --from " + sha1 + " " + sha1 + " --uncommitted",
	checks + " diff --from --output=/work/.git/config --uncommitted",
	checks + " diff --from " + sha1 + " --output=/tmp/x --uncommitted",
	checks + " diff --from " + sha1 + " --uncommitted x",
	checks + " diff --from " + sha1 + "\t" + sha1 + " --uncommitted",
	"grep -a -n -- '' " + artifacts + "/build-plan/main/v2/build-plan.md x",
	"grep -a -n -- '' " + artifacts + "/build-plan/main/v2/build-plan.md\t/work/.env",
	"grep -a -n -- '' " + artifacts + "/?./?./work/.env",
	"grep -a -n -- '' " + artifacts + "/[.][.]/work/.env",
	"grep -a -n -- '' " + artifacts + "/build-plan/main/v2/build-plan.md /work/.env",
	"grep -a -n -- '' " + artifacts + "/../../work/.env",
	"grep -a -n -- '' /work/.env",
	"grep -a -n -- '' -r " + artifacts + "/x",
	"grep -a -n -- 'x' " + artifacts + "/build-plan/main/v2/build-plan.md",
	"grep -a -n -- '' " + artifacts + "/x | sh",
	git + " stash push",
	git + " stash push --include-untracked -- ':/'",
	git + " stash push --include-untracked -- ':/' ':!/.qory' ':!/src'",
	git + " stash push -- ':/' ':!/.qory'",
	git + " stash pop",
	git + " stash drop",
	git + " commit -m x",
	versions + " copy questions 1",
	versions + " compare build-plan 1 /tmp/qory-artifacts/build-plan.md",
}

// allowedForms are the commands of the session, as its skills write them.
var allowedForms = []string{
	checks + " resume",
	checks + " changes",
	checks + " step begin checks write-acceptance-checks --inputs " + inputs + " " + artifacts + "/criteria.json " +
		artifacts + "/build-plan.md /run/home/SKILL.md /run/home/agent.md",
	checks + " notes acceptance-check-writer",
	checks + " notes acceptance-check-writer --files " + artifacts + "/.notes/acceptance-check-writer-files.txt",
	checks + " scope checks --inputs " + inputs,
	checks + " step end checks done",
	checks + " step end checks done --report " + artifacts + "/.reports/check-reviewer-1.md --attempt " +
		"acceptance-check-writer,writer,heavy check-reviewer,reviewer,light --pushed acceptance-lock/main/4",
	checks + " step end checks failed",
	checks + " step end checks failed --report " + artifacts + "/.reports/check-reviewer-2.md",
	checks + " starts 7 acceptance-check-writer 3",
	checks + " begin",
	checks + " report check-reviewer " + artifacts + "/.reports/check-reviewer-1.md",
	checks + " freeze checks --inputs " + inputs,
	checks + " lock " + artifacts + "/acceptance-lock.json --inputs " + inputs,
	checks + " run locked --inputs " + inputs,
	checks + " run locked c-1 c-2 --inputs " + inputs,
	checks + " check points " + artifacts + "/points.json",
	checks + " check questions --inputs " + inputs + " " + artifacts + "/questions.json",
	checks + " findings open " + in + "/open-findings.json",
	checks + " fixes",
	checks + " diff --from " + sha1 + " --uncommitted",
	checks + " diff --from " + sha256 + " --uncommitted",
	checks + " run targeted tests/a.check.cjs tests/b.check.cjs --inputs " + inputs,
	"find .qory/repositories/org/lib -name .git -prune -o -type l -print",
	"find src -maxdepth 1 -name .git -prune -o -type l -print",
	"ls -a tests",
	"ls -a /tmp/qory-artifacts/build-plan/main/v2",
	"find . -name '*.check.cjs'",
	"find /workspace/src -name orders.ts",
	"grep -r -n -I --exclude-from=" + secretFiles + " -- 'createOrder' src",
	"grep -r -n -I --exclude-from=" + secretFiles + " -- total .",
	"grep -a -n -- '' " + artifacts + "/build-plan/main/v2/build-plan.md",
	"grep -a -n -- '' " + artifacts + "/acceptance-criteria/main/v1/acceptance-criteria.json",
	"/qory/qory work-item show",
	"/qory/qory artifact pull",
	"/qory/qory artifact pull acceptance-lock",
	"/qory/qory run verdict passed",
	"/qory/qory run verdict escalate --points /tmp/qory-artifacts/points.json",
	"/qory/qory run verdict changes-requested --points /tmp/qory-artifacts/points.json",
	"/qory/qory artifact push questions /tmp/qory-artifacts/questions.json",
	versions + " compare questions 3 /tmp/qory-artifacts/questions.json",
	git + " status --porcelain --untracked-files=all",
	git + " diff --name-only --no-renames " + sha1,
	git + " diff --name-only --no-renames " + sha256,
	git + " stash push --include-untracked -- ':/' ':!/.qory'",
	git + " reset --keep " + sha1,
	git + " reset --keep " + sha256,
}

// TestCheckWriterRulesDenyEachFormPastTheWall: under the model of the documented
// matching, the settings run each allowed form and deny each denied one, also with the
// composed rules of the harness's core.
func TestCheckWriterRulesDenyEachFormPastTheWall(t *testing.T) {
	m := modelOf(checkWriterSettings(t, map[string]any{"permissions": map[string]any{"allow": []any{
		"Bash($QORY_HARNESS_HOME/claude/plugin/skills/running-a-workflow/versions.cjs *)",
		"Bash($QORY_HARNESS_HOME/claude/plugin/skills/running-a-workflow/checks.cjs *)",
	}}}))
	for _, c := range deniedForms {
		if m.bash(c) {
			t.Errorf("the rules run %q", c)
		}
	}
	for _, c := range allowedForms {
		if !m.bash(c) {
			t.Errorf("the rules deny %q", c)
		}
	}
	// No rule starts with *, so no rule matches a command after an assignment.
	for _, r := range m.allow {
		if strings.HasPrefix(r, "Bash(*") || r == "Bash" {
			t.Errorf("the rule %q matches any program", r)
		}
	}
}

// TestTheSessionStashesAndResetsOnlyAsStepBeginPrints checks the two commands that step
// begin prints after a failed step: the stash of every change outside .qory, and the reset
// to a full commit id of 40 or 64 hex digits, each in that one form. Another pathspec, an
// option such as --hard, a name of a revision and another stash command are denied. A short
// id passes: a rule has no form for a count of characters.
func TestTheSessionStashesAndResetsOnlyAsStepBeginPrints(t *testing.T) {
	m := modelOf(checkWriterSettings(t, map[string]any{}))
	for _, c := range []string{
		"git stash push --include-untracked -- ':/' ':!/.qory'",
		"git reset --keep " + sha1,
		"git reset --keep " + sha256,
	} {
		if !m.bash(c) {
			t.Errorf("the rules deny %q", c)
		}
	}
	for _, c := range []string{
		"git stash push --include-untracked -- ':/' ':!/src'",
		"git stash push --include-untracked -- ':/'",
		"git stash push --include-untracked",
		"git stash push --keep-index --include-untracked -- ':/' ':!/.qory'",
		"git stash pop",
		"git reset --hard " + sha1,
		"git reset --keep --hard " + sha1,
		"git reset --keep HEAD~1",
		"git reset --keep main",
		"git reset --keep " + sha1 + " -- x",
		"git reset " + sha1,
	} {
		if m.bash(c) {
			t.Errorf("the rules run %q", c)
		}
	}
	if !m.bash("git reset --keep " + sha1[:7]) {
		t.Error("a short id is denied: the note on notInACommitID is out of date")
	}
}

// notTyped are the forms of the checks script that the session does not type, with the
// arguments that they take, each also after an assignment.
var notTyped = []string{
	"probe", "probe --inputs " + inputs, "probe --inputs " + inputs + " --plan " + artifacts + "/build-plan.md",
	"run lint", "run lint --inputs " + inputs, "run types", "run types --inputs " + inputs, "run build", "run build --inputs " + inputs,
	"lock --verify", "lock --verify --version 2", "lock " + artifacts + "/acceptance-lock.json --verify",
	"lock " + artifacts + "/acceptance-lock.json --inputs " + inputs + " --verify",
	"check acceptance-lock " + artifacts + "/acceptance-lock.json",
	"check acceptance-lock --inputs " + inputs + " " + artifacts + "/acceptance-lock.json",
	"notes --tree", "notes acceptance-check-writer --tree", "notes acceptance-check-writer --files x --tree",
	"run targeted a.check.cjs --commands x --inputs " + inputs,
	"run targeted a.check.cjs --inputs " + inputs + " --commands x --inputs " + inputs,
	"run targeted a.check.cjs --commands=x --inputs " + inputs,
	"run targeted a.check.cjs --artifacts x --inputs " + inputs,
	"run targeted a.check.cjs --inputs " + inputs + " --artifacts x --inputs " + inputs,
	"run targeted a.check.cjs --artifacts=x --inputs " + inputs,
}

// TestNoRuleAllowsAFormThatTheSessionDoesNotType fails when the settings run a form of the
// checks script that the session does not type, such as probe or run lint, which run
// commands of the build plan: under the model, the allow rules with the deny rules of the
// settings refuse each, as typed and after an assignment of the home. A form that an allow
// rule matches is reported too, with the rule, so a new rule that a deny rule hides shows.
func TestNoRuleAllowsAFormThatTheSessionDoesNotType(t *testing.T) {
	m := modelOf(checkWriterSettings(t, map[string]any{}))
	for _, form := range notTyped {
		for _, c := range []string{checks + " " + form, "QORY_HARNESS_HOME=" + home + " " + checks + " " + form} {
			if m.bash(c) {
				t.Errorf("the rules run %q", c)
			}
		}
		for _, r := range m.allow {
			pattern, ok := strings.CutPrefix(r, "Bash(")
			if ok && bashMatches(strings.TrimSuffix(pattern, ")"), checks+" "+form) {
				t.Logf("the allow rule %q matches %q, and a deny rule stops it", r, form)
			}
		}
	}
}

// TestCheckWriterRulesDenyEveryEditOfAGitFolder: a file tool writes the checkout and the
// artifact folder, but no file in a git folder at any depth, nor the .git file itself.
func TestCheckWriterRulesDenyEveryEditOfAGitFolder(t *testing.T) {
	m := modelOf(checkWriterSettings(t, map[string]any{}))
	for _, path := range []string{"/work/.git", "/work/.git/config", "/work/.git/hooks/pre-commit",
		"/work/.qory/repositories/lib/.git/config", "/work/sub/.git/info/attributes", "/workspace/.git/config",
		"/home/agent/.gitconfig", "/etc/gitconfig"} {
		if m.edit(path) {
			t.Errorf("a file tool writes %s", path)
		}
	}
	for _, path := range []string{"/work/tests/orders.check.cjs", "/work/.gitignore", "/work/.github/workflows/x.yml",
		"/workspace/tests/a.cjs", "/tmp/qory-artifacts/acceptance-lock.json"} {
		if !m.edit(path) {
			t.Errorf("a file tool cannot write %s", path)
		}
	}
}

// TestCheckWriterSettingsBindEveryAgentOfTheSession: Claude Code applies the settings of a
// session to every agent that it starts, so a subagent, such as the check writer or the
// check reviewer, gets the same rules. Composed settings cannot loosen them: defaultMode
// is dontAsk over any composed mode, bypass and auto mode are off, skill shell lines are
// off, and no composed Bash rule is left for a subagent to use.
func TestCheckWriterSettingsBindEveryAgentOfTheSession(t *testing.T) {
	for _, mode := range []string{"bypassPermissions", "acceptEdits", "auto", "default"} {
		got := checkWriterSettings(t, map[string]any{
			"permissions":                map[string]any{"defaultMode": mode, "allow": []any{"Bash(npm test)"}},
			"disableAutoMode":            false,
			"disableSkillShellExecution": false,
		})
		p := got["permissions"].(map[string]any)
		if p["defaultMode"] != "dontAsk" || p["disableBypassPermissionsMode"] != "disable" || got["disableAutoMode"] != "disable" || got["disableSkillShellExecution"] != true {
			t.Errorf("composed mode %s: %v", mode, got)
		}
		if m := modelOf(got); m.bash("npm test") {
			t.Errorf("composed mode %s: a subagent runs npm test", mode)
		}
	}
}

// TestCheckWriterSettingsStops: a * in the home, an artifact folder, the inputs folder, the
// workflow, a lock type or a change request folder's name, no artifact folder or an empty
// one, an empty inputs folder, no checkout folder or an empty one, and an empty change
// request folder's name stop the settings with the fix first, and so do
// permissions that are no object.
func TestCheckWriterSettingsStops(t *testing.T) {
	for name, c := range map[string]struct {
		p    render.CheckWriterPlaces
		want string
	}{
		"home":        {render.CheckWriterPlaces{Home: "/h*", Artifacts: []string{artifacts}, Write: []string{"/w"}}, "remove the * from /h*: a Bash rule reads it as any text, so the run does not start"},
		"artifacts":   {render.CheckWriterPlaces{Home: home, Artifacts: []string{"/a*"}, Write: []string{"/w"}}, "remove the * from /a*: a Bash rule reads it as any text, so the run does not start"},
		"lock":        {render.CheckWriterPlaces{Home: home, Artifacts: []string{artifacts}, Locks: []string{"l*"}, Write: []string{"/w"}}, "remove the * from l*: a Bash rule reads it as any text, so the run does not start"},
		"inputs":      {render.CheckWriterPlaces{Home: home, Artifacts: []string{artifacts}, Inputs: "/i*", Write: []string{"/w"}}, "remove the * from /i*: a Bash rule reads it as any text, so the run does not start"},
		"workflow":    {render.CheckWriterPlaces{Home: home, Artifacts: []string{artifacts}, Inputs: in, Workflow: "w*", Write: []string{"/w"}}, "remove the * from w*: a Bash rule reads it as any text, so the run does not start"},
		"no folder":   {render.CheckWriterPlaces{Home: home, Artifacts: []string{artifacts}, Inputs: in}, "give each folder of the session that writes the locked checks a path: an empty one would cover every file, so the run does not start"},
		"empty":       {render.CheckWriterPlaces{Home: home, Artifacts: []string{artifacts}, Inputs: in, Write: []string{""}}, "give each folder of the session that writes the locked checks a path: an empty one would cover every file, so the run does not start"},
		"no store":    {render.CheckWriterPlaces{Home: home, Inputs: in, Write: []string{"/w"}}, "give each folder of the session that writes the locked checks a path: an empty one would cover every file, so the run does not start"},
		"empty store": {render.CheckWriterPlaces{Home: home, Artifacts: []string{artifacts, ""}, Inputs: in, Write: []string{"/w"}}, "give each folder of the session that writes the locked checks a path: an empty one would cover every file, so the run does not start"},
		"no inputs":   {render.CheckWriterPlaces{Home: home, Artifacts: []string{artifacts}, Write: []string{"/w"}}, "give each folder of the session that writes the locked checks a path: an empty one would cover every file, so the run does not start"},
		"request":     {render.CheckWriterPlaces{Home: home, Artifacts: []string{artifacts}, Inputs: in, Write: []string{"/w"}, ChangeRequests: []string{"a-*"}}, "remove the * from a-*: a Bash rule reads it as any text, so the run does not start"},
		"no request":  {render.CheckWriterPlaces{Home: home, Artifacts: []string{artifacts}, Inputs: in, Write: []string{"/w"}, ChangeRequests: []string{lib, ""}}, "give each folder of the session that writes the locked checks a path: an empty one would cover every file, so the run does not start"},
	} {
		if _, err := checkWriterGuard(t).CheckWriterSettings(map[string]any{}, "", c.p); err == nil || err.Error() != c.want {
			t.Errorf("%s: %v, want %q", name, err, c.want)
		}
	}
	_, err := checkWriterGuard(t).CheckWriterSettings(map[string]any{"permissions": []any{}}, "settings.json", places)
	want := "set permissions in the Claude Code settings settings.json to a JSON object: " +
		"the session that writes the locked checks adds rules to it, so the run does not start"
	if err == nil || err.Error() != want {
		t.Errorf("permissions that is no object: %v, want %q", err, want)
	}
}

// skillCommand is a command of the session as the harness's skills write it: the text in
// file, a path under the harness's modules folder, with its whitespace on one line, and
// the command that the agent types for it.
type skillCommand struct{ file, text, typed string }

// writeChecks is the skill of the session's workflow, which the module software-factory
// ships.
var writeChecks = "software-factory/skills/" + stack.WorkflowEntry(places.Workflow) + "/SKILL.md"

// The other skill files that write the session's commands.
const (
	runArtifacts    = "core/skills/run-artifacts/SKILL.md"
	runningWorkflow = "core/skills/running-a-workflow/SKILL.md"
	softwareFlow    = "software-factory/skills/running-a-software-workflow/SKILL.md"
	ledger          = "software-factory/skills/running-a-software-workflow/lib/ledger.cjs"
)

// skillCommands are the commands that the main agent of the workflow types outside the
// checks script, each with the text of the skill that writes it. The forms of the checks
// script are compared through claude.CheckWriterForms.
var skillCommands = []skillCommand{
	{runArtifacts, "`/qory/qory artifact pull` first, with no argument", "/qory/qory artifact pull"},
	{writeChecks, "`<qory> work-item show`", "/qory/qory work-item show"},
	{runningWorkflow, "`<qory> artifact push questions <folder>/questions.json`", "/qory/qory artifact push questions /tmp/qory-artifacts/questions.json"},
	{runningWorkflow, "`<qory> run verdict escalate --points <folder>/points.json`", "/qory/qory run verdict escalate --points /tmp/qory-artifacts/points.json"},
	{runningWorkflow, "`<qory> run verdict changes-requested --points <folder>/points.json`", "/qory/qory run verdict changes-requested --points /tmp/qory-artifacts/points.json"},
	{writeChecks, "`<qory> run verdict passed`", "/qory/qory run verdict passed"},
	{runningWorkflow, "<skill folder>/versions.cjs compare <type> <N> <file>...", versions + " compare questions 2 /tmp/qory-artifacts/questions.json"},
	{writeChecks, "`grep -a -n -- '' <path>`", "grep -a -n -- '' " + artifacts + "/build-plan/main/v2/build-plan.md"},
	{writeChecks, "`" + git + " status --porcelain --untracked-files=all`", git + " status --porcelain --untracked-files=all"},
	{writeChecks, "`" + git + " diff --name-only --no-renames <start commit>`", git + " diff --name-only --no-renames " + sha1},
	{ledger, "Run " + git + " stash push --include-untracked -- ':/' ':!/.qory'", git + " stash push --include-untracked -- ':/' ':!/.qory'"},
	{ledger, "Run " + git + " reset --keep ", git + " reset --keep " + sha256},
}

// placeholders is form as a pattern of the text of a skill or an agent, which writes one or
// more placeholders for each *, each such as <folder> or '<word>', in single quotes or not,
// with a space between two: find <folder> -name '<pattern>' for find * -name *. It writes
// one placeholder for {home}, such as <harness home>.
func placeholders(form string) *regexp.Regexp {
	one := `'?<[a-z ]+>'?`
	pattern := strings.ReplaceAll(regexp.QuoteMeta(form), `\*`, one+"(?: "+one+")*")
	return regexp.MustCompile(strings.ReplaceAll(pattern, regexp.QuoteMeta("{home}"), one))
}

// TestCheckWriterCommandsAreTheSkillsCommands compares the allow list with the skills of the
// harness checkout at QORY_TEST_HARNESS, the harness that qory builds against: each command
// that the session types is in its skill in the form of the rule, and the rules run it;
// each form of the checks script and each other line with a place is in the file of its
// place; each Bash
// rule of the list runs one of them; and the pull of the lock type is in the skills. It is
// skipped without QORY_TEST_HARNESS.
func TestCheckWriterCommandsAreTheSkillsCommands(t *testing.T) {
	harness := os.Getenv("QORY_TEST_HARNESS")
	if harness == "" {
		t.Skip("QORY_TEST_HARNESS=<a harness checkout> runs it")
	}
	text := map[string]string{}
	read := func(file string) string {
		if _, ok := text[file]; !ok {
			data, err := os.ReadFile(filepath.Join(harness, "modules", file))
			if err != nil {
				t.Fatal(err)
			}
			text[file] = strings.Join(strings.Fields(string(data)), " ")
		}
		return text[file]
	}
	for _, c := range skillCommands {
		read(c.file)
	}
	data, err := os.ReadFile(filepath.Join(harness, "modules", runArtifacts))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.Join(strings.Fields(string(data)), " "), "`<qory> artifact pull <type>`") {
		t.Errorf("%s has no pull of one type, which the rule of the lock type runs", runArtifacts)
	}
	m := modelOf(checkWriterSettings(t, map[string]any{}))
	used := map[string]bool{}
	for _, c := range skillCommands {
		if !strings.Contains(text[c.file], c.text) {
			t.Errorf("%s does not write %q", c.file, c.text)
		}
		if !m.bash(c.typed) {
			t.Errorf("the rules deny %q", c.typed)
		}
		for _, r := range m.allow {
			if pattern, ok := strings.CutPrefix(r, "Bash("); ok && bashMatches(strings.TrimSuffix(pattern, ")"), c.typed) {
				used[r] = true
			}
		}
	}
	// Each form of the checks script is in the file of its place, after checks.cjs, up to
	// its first place or *; a find line, with <folder> for its *.
	for _, f := range render.CheckWriterForms() {
		if f.Place == "" {
			continue
		}
		// The skills write a form of the checks script in short, such as `step end checks
		// done`, or with a parameter, such as `check <type> --inputs <input file> <file>...`,
		// so the test reads its verb, the first word, after a backquote or checks.cjs. Any
		// other line is in its file as it is, with a placeholder such as <folder> for each *.
		file := f.Place
		if file == render.WorkflowSkill {
			file = writeChecks
		}
		text := read(file)
		if rest, ok := strings.CutPrefix(f.Form, "{checks} "); ok {
			verb := strings.Fields(rest)[0]
			if !strings.Contains(text, "`"+verb) && !strings.Contains(text, "checks.cjs "+verb) {
				t.Errorf("%s does not write the verb %s of %s", file, verb, f.Form)
			}
		} else if want := placeholders(f.Form); !want.MatchString(text) {
			t.Errorf("%s does not write %s", file, want)
		}
		for _, c := range f.Commands(places, claude.CheckWriterSkills(home)) {
			used["Bash("+c+")"] = true
		}
	}
	used["Bash(/qory/qory artifact pull acceptance-lock)"] = true
	for _, r := range m.allow {
		if strings.HasPrefix(r, "Bash(") && !used[r] {
			t.Errorf("no command of the skills uses the rule %q", r)
		}
	}
}

// typedFiles are the files of the harness, under its modules folder, from which the session
// that writes the locked checks, or its agent with a shell, takes the commands it types: the
// workflow's skill, the agent, and the agent's skill.
var typedFiles = []string{writeChecks, "software-factory/agents/acceptance-check-writer.md",
	"software-factory/skills/writing-acceptance-checks/SKILL.md"}

// commandStarts are the starts of a command in a skill: a script of the skill folder, qory
// in the wall, git, grep, find and ls.
var commandStarts = []string{"<skill folder>/checks.cjs ", "<skill folder>/versions.cjs ", "<qory> ", "git ", "grep ", "find ", "ls "}

// samples are the values of the placeholders of the skills' commands. The read of a file
// gets a file of the artifact folder, each --inputs the run's inputs.json, and each <name>
// a change request folder of [requestPlaces].
var samples = strings.NewReplacer(
	"'' <path>", "'' "+artifacts+"/build-plan/main/v2/build-plan.md",
	"<skill folder>", claude.CheckWriterSkills(home), "<qory>", "/qory/qory", "<inputs>", inputs,
	"<folder>", artifacts, "<start commit>", sha1, "<commit>", sha1, "<harness home>", home, "<criterion>", "ac-1",
	"<path>", "tests/a.check.cjs", "<run>", "7", "<n>", "1", "<pattern>", "*.check.cjs",
	"<word>", "total", "<name>", lib, "...", "")

// named are the commands that a skill names by their first words, such as `git stash push`
// in the Failures section of the workflow's skill. The session types the full form, which
// the skill writes too.
var named = []string{"git stash push"}

// The parts of a skill's text: a fenced code block with its language, a code span, and
// the placeholder after --inputs.
var (
	fenced     = regexp.MustCompile("(?s)```([a-z]*)\n(.*?)```")
	codeSpan   = regexp.MustCompile("`([^`]+)`")
	inputsSlot = regexp.MustCompile(`--inputs <[^>]+>`)
)

// skillsCommands are the commands that the session types from file of the harness at
// harness: each code span, and each line of a fenced block with no language or a shell,
// that starts as one of [commandStarts], with its whitespace on one line.
func skillsCommands(t *testing.T, harness, file string) []string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(harness, "modules", file))
	if err != nil {
		t.Fatal(err)
	}
	var lines []string
	for _, block := range fenced.FindAllStringSubmatch(string(data), -1) {
		if slices.Contains([]string{"", "sh", "bash", "shell"}, block[1]) {
			lines = append(lines, strings.Split(block[2], "\n")...)
		}
	}
	text := strings.Join(strings.Fields(fenced.ReplaceAllString(string(data), "")), " ")
	for _, span := range codeSpan.FindAllStringSubmatch(text, -1) {
		lines = append(lines, span[1])
	}
	var out []string
	for _, line := range lines {
		line = strings.Join(strings.Fields(line), " ")
		if slices.ContainsFunc(commandStarts, func(s string) bool { return strings.HasPrefix(line, s) }) && !slices.Contains(out, line) {
			out = append(out, line)
		}
	}
	return out
}

// TestTheSkillsCommandsAreCheckWriterCommands compares the skills of the harness checkout
// at QORY_TEST_HARNESS with the rules, from the skills to the rules: each command that the
// session types from [typedFiles], with a sample value for each placeholder, matches
// an allow rule and no deny rule of a run with the change request folders of
// [requestPlaces], under the model of the documented matching. A command of [named] is
// left out. It is skipped without QORY_TEST_HARNESS.
//
// shortcut: the shared skills running-a-workflow, running-a-software-workflow,
// run-artifacts and exploring-code list the commands of every workflow and agent, and
// read-only commands, so the test leaves them out; their commands of this session are in
// skillCommands and the forms. Replace this note when a skill marks the commands of each
// workflow.
func TestTheSkillsCommandsAreCheckWriterCommands(t *testing.T) {
	harness := os.Getenv("QORY_TEST_HARNESS")
	if harness == "" {
		t.Skip("QORY_TEST_HARNESS=<a harness checkout> runs it")
	}
	settings, err := checkWriterGuard(t).CheckWriterSettings(map[string]any{}, "", requestPlaces)
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal(settings, &got); err != nil {
		t.Fatal(err)
	}
	m := modelOf(got)
	for _, file := range typedFiles {
		commands := skillsCommands(t, harness, file)
		if len(commands) == 0 {
			t.Errorf("the session types no command from %s", file)
		}
		for _, c := range commands {
			if slices.Contains(named, c) {
				continue
			}
			typed := samples.Replace(inputsSlot.ReplaceAllString(c, "--inputs "+inputs))
			if strings.ContainsAny(typed, "<>") {
				t.Errorf("%s: give each placeholder of %q a sample value", file, c)
				continue
			}
			if !m.bash(typed) {
				t.Errorf("the session types %q from %s, and the rules deny %q", c, file, typed)
			}
		}
	}
}

// The names of two change request folders other than "." and their folders in the checkout.
const (
	lib    = "r-2002-7-0a1b2c3d"
	docs   = "r-1001-35-9f8e7d6c"
	libDir = ".qory/change-requests/" + lib
)

// requestPlaces are [places] with the change request folders lib and docs.
var requestPlaces = func() render.CheckWriterPlaces {
	p := places
	p.ChangeRequests = []string{lib, docs}
	return p
}()

// TestEachChangeRequestFolderGetsTheStepEndTheStashAndTheReset: a run with change request
// folders other than "." gets, for each, scope, freeze, run targeted and the two ends of the
// checks step with --folder and the name, and the status, the diff, the stash and the reset
// in the folder, the diff and the reset each with the deny rules of the diff and the reset
// of "."; every other rule stays as with no folder. In a folder, the diff or the reset with
// an option or a second word, the reset to a name of a revision, any other status or stash,
// a folder of another name or a pattern, and "." or a read target with -C are refused.
func TestEachChangeRequestFolderGetsTheStepEndTheStashAndTheReset(t *testing.T) {
	got, err := checkWriterGuard(t).CheckWriterSettings(map[string]any{}, "", requestPlaces)
	if err != nil {
		t.Fatal(err)
	}
	var settings map[string]any
	if err := json.Unmarshal(got, &settings); err != nil {
		t.Fatal(err)
	}
	none := checkWriterSettings(t, map[string]any{})["permissions"].(map[string]any)
	p := settings["permissions"].(map[string]any)
	var wantAllow, wantDeny []string
	for _, rule := range []string{
		checks + " scope checks --inputs " + inputs + " --folder ",
		checks + " step end checks done --folder ",
		checks + " step end checks failed --folder ",
		checks + " freeze checks --inputs " + inputs + " --folder ",
		checks + " diff --from * --uncommitted --folder ",
		checks + " run targeted * --inputs " + inputs + " --folder ",
	} {
		for _, name := range requestPlaces.ChangeRequests {
			wantAllow = append(wantAllow, "Bash("+rule+name+")")
		}
	}
	for _, rule := range []string{
		" status --porcelain --untracked-files=all",
		" diff --name-only --no-renames *",
		" stash push --include-untracked -- ':/' ':!/.qory'",
		" reset --keep *",
	} {
		for _, name := range requestPlaces.ChangeRequests {
			wantAllow = append(wantAllow, "Bash(git -C .qory/change-requests/"+name+rule+")")
		}
	}
	for _, rule := range []string{" diff --name-only --no-renames -*", " diff --name-only --no-renames * *",
		" diff --name-only --no-renames *\t*", " reset --keep -*", " reset --keep * *", " reset --keep *\t*"} {
		for _, name := range requestPlaces.ChangeRequests {
			wantDeny = append(wantDeny, "Bash(git -C .qory/change-requests/"+name+rule+")")
		}
	}
	for _, c := range "ghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ~^@/._{}" {
		for _, name := range requestPlaces.ChangeRequests {
			wantDeny = append(wantDeny, "Bash(git -C .qory/change-requests/"+name+" reset --keep *"+string(c)+"*)")
		}
	}
	added := func(list, without []string) []string {
		return slices.DeleteFunc(slices.Clone(list), func(r string) bool { return slices.Contains(without, r) })
	}
	if a := added(strs(p["allow"]), strs(none["allow"])); !slices.Equal(a, wantAllow) {
		t.Errorf("added allow\n%q\nwant\n%q", a, wantAllow)
	}
	if d := added(strs(p["deny"]), strs(none["deny"])); !slices.Equal(d, wantDeny) {
		t.Errorf("added deny\n%q\nwant\n%q", d, wantDeny)
	}
	if missing := added(strs(none["allow"]), strs(p["allow"])); len(missing) > 0 {
		t.Errorf("allow rules gone: %q", missing)
	}
	if missing := added(strs(none["deny"]), strs(p["deny"])); len(missing) > 0 {
		t.Errorf("deny rules gone: %q", missing)
	}
	m := modelOf(settings)
	for _, c := range []string{
		checks + " step end checks done --folder " + lib,
		checks + " step end checks failed --folder " + docs,
		checks + " scope checks --inputs " + inputs + " --folder " + lib,
		checks + " freeze checks --inputs " + inputs + " --folder " + docs,
		checks + " run targeted checks/a.check.cjs checks/b.check.cjs --inputs " + inputs + " --folder " + lib,
		checks + " diff --from " + sha1 + " --uncommitted --folder " + lib,
		checks + " diff --from " + sha256 + " --uncommitted --folder " + docs,
		checks + " diff --from " + sha1 + " --uncommitted",
		"git -C " + libDir + " status --porcelain --untracked-files=all",
		"git -C " + libDir + " diff --name-only --no-renames " + sha1,
		"git -C .qory/change-requests/" + docs + " diff --name-only --no-renames " + sha256,
		"git -C " + libDir + " stash push --include-untracked -- ':/' ':!/.qory'",
		"git -C " + libDir + " reset --keep " + sha1,
		"git -C .qory/change-requests/" + docs + " reset --keep " + sha256,
	} {
		if !m.bash(c) {
			t.Errorf("the rules deny %q", c)
		}
	}
	for _, c := range []string{
		checks + " step end checks done --folder r-2002-7-0a1b2c3",
		checks + " step end checks done --folder " + lib + "0",
		checks + " step end checks done --folder .",
		checks + " step end checks done --folder *",
		checks + " step end checks failed --folder " + lib + " x",
		checks + " step end checks done --folder " + lib + " --report r --attempt a --pushed acceptance-lock/main/3",
		checks + " scope checks --inputs " + inputs + " --folder r-9999-1-00000000",
		checks + " scope checks --inputs " + inputs + " --folder " + lib + "0",
		checks + " scope checks --inputs " + inputs + " --folder " + lib + " x",
		checks + " scope checks --inputs " + inputs + " --folder r-2002-7-0a1b2c3",
		checks + " scope checks --inputs " + inputs + " --folder .",
		checks + " scope checks --inputs /tmp/x.json --folder " + lib,
		checks + " freeze checks --inputs " + inputs + " --folder " + docs + " --all",
		checks + " freeze checks --inputs " + inputs + " --folder r-9999-1-00000000",
		checks + " freeze checks --inputs " + inputs + " --folder *",
		checks + " run targeted a.check.cjs --inputs " + inputs + " --folder r-9999-1-00000000",
		checks + " diff --from " + sha1 + " --uncommitted --folder r-9999-1-00000000",
		checks + " diff --from " + sha1 + " --uncommitted --folder " + lib + "0",
		checks + " diff --from " + sha1 + " --uncommitted --folder " + lib + " x",
		checks + " diff --from " + sha1 + " --uncommitted --folder " + lib + "\tx",
		checks + " diff --from " + sha1 + " --uncommitted --folder .",
		checks + " diff --from " + sha1 + " --folder r-9999-1-00000000 --uncommitted",
		checks + " diff --from " + sha1 + " --folder=r-9999-1-00000000 --uncommitted",
		checks + " diff --from " + sha1 + " --folder r-9999-1-00000000 --uncommitted --folder " + lib,
		checks + " diff --from " + sha1 + " --uncommitted --uncommitted --folder " + lib,
		checks + " diff --from " + sha1 + " " + sha1 + " --uncommitted --folder " + lib,
		checks + " diff --from HEAD~1 --uncommitted --folder " + lib,
		checks + " diff --from --output=/work/x --uncommitted --folder " + lib,
		checks + " diff --from " + sha1 + "\t" + sha1 + " --uncommitted --folder " + lib,
		checks + " run targeted a.check.cjs --inputs " + inputs + " --folder " + lib + "0",
		checks + " run targeted a.check.cjs --inputs " + inputs + " --folder " + lib + " x",
		checks + " run targeted a.check.cjs --inputs /tmp/x.json --folder " + lib,
		checks + " run lint --inputs " + inputs + " --folder " + lib,
		checks + " run targeted a.check.cjs --commands x --inputs " + inputs + " --folder " + lib,
		checks + " run targeted a.check.cjs --inputs " + inputs + " --commands x --inputs " + inputs + " --folder " + lib,
		checks + " run targeted a.check.cjs --commands=x --inputs " + inputs + " --folder " + docs,
		checks + " run targeted a.check.cjs --artifacts x --inputs " + inputs + " --folder " + lib,
		checks + " run targeted a.check.cjs --inputs " + inputs + " --artifacts x --inputs " + inputs + " --folder " + lib,
		checks + " run targeted a.check.cjs --artifacts=x --inputs " + inputs + " --folder " + docs,
		"git -C " + libDir + " status",
		"git -C " + libDir + " status --porcelain --untracked-files=all --ignored",
		"git -C " + libDir + " status --porcelain",
		"git -C " + libDir + " diff --name-only --no-renames --output=/work/x " + sha1,
		"git -C " + libDir + " diff --name-only --no-renames --output=/work/x",
		"git -C " + libDir + " diff --name-only --no-renames " + sha1 + " -- x",
		"git -C " + libDir + " diff --name-only --no-renames " + sha1 + " x",
		"git -C " + libDir + " diff --name-only --no-renames " + sha1 + "\t--output=/work/x",
		"git -C " + libDir + " diff " + sha1,
		"git -C .qory/change-requests/r-9999-1-00000000 status --porcelain --untracked-files=all",
		"git -C .qory/change-requests/r-9999-1-00000000 diff --name-only --no-renames " + sha1,
		"git -C " + libDir + "0 diff --name-only --no-renames " + sha1,
		"git -C .qory/change-requests/* diff --name-only --no-renames " + sha1,
		"git -C . status --porcelain --untracked-files=all",
		"git -C .qory/repositories/org/lib diff --name-only --no-renames " + sha1,
		"git -C " + libDir + " reset --keep --hard " + sha1,
		"git -C " + libDir + " reset --keep " + sha1 + " x",
		"git -C " + libDir + " reset --keep " + sha1 + "\t" + sha1,
		"git -C " + libDir + " reset --keep HEAD~1",
		"git -C " + libDir + " reset --keep main",
		"git -C " + libDir + " reset --keep @{u}",
		"git -C " + libDir + " reset --hard " + sha1,
		"git -C " + libDir + " stash pop",
		"git -C " + libDir + " stash push --include-untracked -- ':/'",
		"git -C " + libDir + " stash push --include-untracked -- ':/' ':!/.qory' ':!/src'",
		"git -C " + libDir + " commit -m x",
		"git -C " + libDir + "/../.. reset --keep " + sha1,
		"git -C " + libDir + "0 reset --keep " + sha1,
		"git -C .qory/change-requests/r-9999-1-00000000 reset --keep " + sha1,
		"git -C .qory/change-requests/* reset --keep " + sha1,
		"git -C .qory/change-requests/*/ stash push --include-untracked -- ':/' ':!/.qory'",
		"git -C . reset --keep " + sha1,
		"git -C . stash push --include-untracked -- ':/' ':!/.qory'",
		"git -C .qory/repositories/org/lib reset --keep " + sha1,
		"git -C .qory/repositories/org/lib stash push --include-untracked -- ':/' ':!/.qory'",
		"git -C /work reset --keep " + sha1,
	} {
		if m.bash(c) {
			t.Errorf("the rules run %q", c)
		}
	}
}
