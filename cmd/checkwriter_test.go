package cmd_test

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/qoryai/qory/cmd"
	"github.com/qoryai/qory/internal/proxygit/proxygittest"
)

// writesTheLockedChecks is the stack file f with the workflow hello declared write, and a
// workflow verify whose before_session.pushed_by is hello, so a session of hello writes
// the locked checks of check-lock.
func writesTheLockedChecks(f string) string {
	return f + "workflows:\n  hello:\n    name: Hello\n    access: write\n  verify:\n    name: Verify\n    access: write-no-push\n" +
		"    before_session: {artifact: check-lock, member: step_manifest, pinned_by: {artifact: check-criteria, member: criteria.version}, pushed_by: hello}\n"
}

// TestASessionThatWritesTheLockedChecksGetsTheWallsSettings is a walled run from a run code
// whose workflow a before_session.pushed_by names: it joins with the checkout writable, and
// Claude Code's settings set dontAsk, allow the checks script, the pull of the lock type and
// git's stash and reset as step begin prints them, deny every edit of a git folder of the
// checkout, and have no rule for another artifact command.
func TestASessionThatWritesTheLockedChecksGetsTheWallsSettings(t *testing.T) {
	home := filepath.Join(tempDir(t), "home")
	r := runFromCodeLinks(t, func(string) []string {
		docker, _ := fakeDocker(t)
		writeFile(t, filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "qory", "forager.yaml"),
			"wall:\n  adapter: docker\n  command: "+docker+"\n  helper: "+staticELF(t)+"\n  user: \"1000:1000\"\n  image: "+readImage+"\n")
		return nil
	}, []string{"--home", home}, writesTheLockedChecks, nil,
		map[string]string{"examples/hello/modules/hello/skills/workflow-verify/SKILL.md": "---\nname: workflow-verify\ndescription: Verify.\n---\n\nVerify.\n"}, nil)
	if !r.joined {
		t.Fatalf("%v (exit %d), want the join\n%s", r.err, cmd.ExitCode(r.err), r.out)
	}
	if r.spec.WorkspaceReadOnly {
		t.Error("the session binds the workspace read-only")
	}
	settings := settingsOf(t, r.spec.Args)
	// The session's home is a folder under --home, the folder of the checks script's rules.
	m := regexp.MustCompile(`"Bash\((/[^"]*)/claude/plugin/skills/running-a-workflow/checks\.cjs resume\)"`).FindStringSubmatch(settings)
	if m == nil || !strings.HasPrefix(m[1], home+"/") {
		t.Fatalf("no rule of checks.cjs resume under %s: %s", home, settings)
	}
	wants(t, settings, `"defaultMode": "dontAsk"`, `"disableBypassPermissionsMode": "disable"`,
		`/claude/plugin/skills/running-a-workflow/checks.cjs step begin checks hello --inputs `,
		`/claude/plugin/skills/running-a-workflow/checks.cjs lock /tmp/qory-artifacts/check-lock.json --inputs `,
		`/claude/plugin/skills/running-a-workflow/checks.cjs probe *)"`, `"Bash(/qory/qory artifact pull check-lock)"`,
		`"Bash(git reset --keep *)"`, `"Bash(git reset --keep *~*)"`,
		`"Bash(git stash push --include-untracked -- ':/' ':!/[.]qory/*')"`,
		`"Bash(git stash push --include-untracked -- ':/' ':!/[.]qory/* *)"`,
		`"Bash(git stash push --include-untracked -- ':/' ':!/[.]qory/')"`,
		`"Bash(git stash push --include-untracked -- ':/' ':!/.qory')"`,
		`"Edit(/`+r.spec.Dir+`/**/.git/**)"`, `"Edit(//workspace/**/.git/**)"`, `"Edit(/`+r.spec.Dir+`/**)"`,
		`/claude/plugin/skills/running-a-workflow/checks.cjs lock `+r.spec.Dir+`/.qory/artifacts/check-lock.json --inputs `,
		`/claude/plugin/skills/running-a-workflow/checks.cjs lock /workspace/.qory/artifacts/check-lock.json --inputs `,
		`"Bash(grep -r -n -I --exclude-from=`+m[1]+`/modules/core/skills/run-artifacts/secret-files.txt -- *)"`,
		`/modules/core/skills/run-artifacts"`)
	lacks(t, settings, `"Bash(/qory/qory artifact *)"`, `"Bash(/qory/qory artifact push *)"`, `checks.cjs *)"`,
		`--exclude-from=$QORY_HARNESS_HOME`)
}

// TestASessionThatWritesTheLockedChecksGetsTheRulesOfEachChangeRequestFolder is the run of
// [TestASessionThatWritesTheLockedChecksGetsTheWallsSettings] with the change request #7 of
// a read target, in a folder other than ".": the settings end the checks step with
// --folder and its name, and stash and reset in that folder.
func TestASessionThatWritesTheLockedChecksGetsTheRulesOfEachChangeRequestFolder(t *testing.T) {
	listsRepositories(t)
	r := runFromCodeLinks(t, func(string) []string {
		docker, _ := fakeDocker(t)
		writeFile(t, filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "qory", "forager.yaml"),
			"wall:\n  adapter: docker\n  command: "+docker+"\n  helper: "+staticELF(t)+"\n  user: \"1000:1000\"\n  image: "+readImage+"\n")
		return nil
	}, []string{"--home", filepath.Join(tempDir(t), "home")}, writesTheLockedChecks, func(d map[string]any) {
		d["read_targets"] = []any{map[string]any{"collection": "R_2002", "address": map[string]any{"system": proxygittest.Host, "path": "acme/shop"}}}
		d["change_requests"] = []any{map[string]any{"collection": "R_2002", "ref": "#7", "write_path": "main", "why": "named"}}
		d["must_understand"] = []any{"/change_requests"}
		d["shared_run"] = false
	}, map[string]string{"examples/hello/modules/hello/skills/workflow-verify/SKILL.md": "---\nname: workflow-verify\ndescription: Verify.\n---\n\nVerify.\n"}, nil)
	if !r.joined {
		t.Fatalf("%v (exit %d), want the join\n%s", r.err, cmd.ExitCode(r.err), r.out)
	}
	settings := settingsOf(t, r.spec.Args)
	wants(t, settings, `/claude/plugin/skills/running-a-workflow/checks.cjs step end checks done --folder r-2002-7-`,
		`/claude/plugin/skills/running-a-workflow/checks.cjs step end checks failed --folder r-2002-7-`,
		`"Bash(git -C .qory/change-requests/r-2002-7-`, `"Bash(git reset --keep *)"`)
	lacks(t, settings, `--folder .)`, `-C . `)
}

// TestASessionThatWritesTheLockedChecksOfAReadWorkflowKeepsTheTempStore is the run of
// [TestASessionThatWritesTheLockedChecksGetsTheWallsSettings] with the workflow hello
// declared read: the checkout is read-only, so artifact pull writes in /tmp/qory-artifacts,
// and the settings name no .qory/artifacts.
func TestASessionThatWritesTheLockedChecksOfAReadWorkflowKeepsTheTempStore(t *testing.T) {
	r := runFromCodeLinks(t, func(string) []string {
		docker, _ := fakeDocker(t)
		writeFile(t, filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "qory", "forager.yaml"),
			"wall:\n  adapter: docker\n  command: "+docker+"\n  helper: "+staticELF(t)+"\n  user: \"1000:1000\"\n  image: "+readImage+"\n")
		return nil
	}, []string{"--home", filepath.Join(tempDir(t), "home")}, func(f string) string {
		return strings.Replace(writesTheLockedChecks(f), "  hello:\n    name: Hello\n    access: write\n", "  hello:\n    name: Hello\n    access: read\n", 1)
	}, nil, map[string]string{"examples/hello/modules/hello/skills/workflow-verify/SKILL.md": "---\nname: workflow-verify\ndescription: Verify.\n---\n\nVerify.\n"}, nil)
	if !r.joined {
		t.Fatalf("%v (exit %d), want the join\n%s", r.err, cmd.ExitCode(r.err), r.out)
	}
	settings := settingsOf(t, r.spec.Args)
	wants(t, settings, `"defaultMode": "dontAsk"`,
		`/claude/plugin/skills/running-a-workflow/checks.cjs lock /tmp/qory-artifacts/check-lock.json --inputs `,
		`/modules/core/skills/run-artifacts"`)
	lacks(t, settings, `.qory/artifacts`)
}

// TestAWriteWorkflowThatNoPushedByNamesGetsNoWall is a walled run from a run code of a write
// workflow that no before_session.pushed_by names: its settings have neither dontAsk nor the
// reset rule of the session that writes the locked checks. A run changes the test's working
// folder, so this run is a separate test.
func TestAWriteWorkflowThatNoPushedByNamesGetsNoWall(t *testing.T) {
	plain, _ := readRunDocuments(t, nil, declares("write"), nil, readImage, "")
	if !plain.joined {
		t.Fatalf("a write workflow: %v (exit %d)\n%s", plain.err, cmd.ExitCode(plain.err), plain.out)
	}
	for i, a := range plain.spec.Args {
		if a == "--settings" && i+1 < len(plain.spec.Args) {
			lacks(t, plain.spec.Args[i+1], `"dontAsk"`, `git reset --keep`)
		}
	}
}
