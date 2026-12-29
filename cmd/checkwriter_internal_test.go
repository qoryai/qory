package cmd

import (
	"context"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/qoryai/forager/session"

	"github.com/qoryai/qory/internal/compose"
	"github.com/qoryai/qory/internal/preparation"
	"github.com/qoryai/qory/internal/pushcheck"
	"github.com/qoryai/qory/internal/render"
	"github.com/qoryai/qory/internal/runapi"
	"github.com/qoryai/qory/internal/stack"
	"github.com/qoryai/qory/internal/testenv"
)

// TestLockTypesAreTheArtifactsThatAPushedBySelects: a workflow that the pushed_by of one or
// more workflows names gets each of their artifact types once, sorted; any other gets none.
func TestLockTypesAreTheArtifactsThatAPushedBySelects(t *testing.T) {
	before := func(artifact, by string) stack.Workflow {
		return stack.Workflow{BeforeSession: &stack.BeforeSession{Artifact: artifact, Member: "step_manifest", PushedBy: by}}
	}
	workflows := map[string]stack.Workflow{
		"write-checks": {Access: stack.AccessWrite},
		"verify":       before("check-lock", "write-checks"),
		"verify-again": before("check-lock", "write-checks"),
		"replay":       before("a-replay", "write-checks"),
		"fix-replay":   before("replay-lock", "fix"),
		"fix":          {},
	}
	if got := lockTypes(workflows, "write-checks"); !slices.Equal(got, []string{"a-replay", "check-lock"}) {
		t.Errorf("write-checks: %q", got)
	}
	if got := lockTypes(workflows, "fix"); !slices.Equal(got, []string{"replay-lock"}) {
		t.Errorf("fix: %q", got)
	}
	for _, name := range []string{"verify", "nothing", ""} {
		if got := lockTypes(workflows, name); got != nil {
			t.Errorf("%s: %q, want none", name, got)
		}
	}
}

// TestACheckWriterSessionStopsOnARuntimeWithNoGuard: a runtime that inlines settings
// with no check-writer guard, and one that inlines no settings stop the session before it
// starts, with the line that names the runtimes with a guard and this one, exactly as qory
// run prints it. Claude Code and Codex get the folders, with the checkout on the machine and
// in the wall.
func TestACheckWriterSessionStopsOnARuntimeWithNoGuard(t *testing.T) {
	for name, rt := range map[string]render.Runtime{"fake": inlinerOnly{}, "plain": guardOnly{}} {
		folders, err := checkWriterFoldersOf(rt, name, []string{"check-lock"}, "/work", "/in", "write-checks", false, nil)
		want := "qory run: Use Claude Code or Codex for this workflow. Only on Claude Code or Codex can qory limit the commands of the session that writes the locked checks; " + name + " has no such limit."
		if folders != nil || err == nil || "qory run: "+err.Error() != want {
			t.Errorf("%s: folders %v and %v, want the line %q", name, folders, err, want)
		}
		if _, ok := err.(*runLineError); !ok {
			t.Errorf("%s: %T is no line of qory run", name, err)
		}
	}
	claudeRT, err := render.Lookup("claude")
	if err != nil {
		t.Fatal(err)
	}
	codexRT, err := render.Lookup("codex")
	if err != nil {
		t.Fatal(err)
	}
	if folders, err := checkWriterFoldersOf(codexRT, "codex", []string{"check-lock"}, "/work", "/in", "write-checks", false, nil); err != nil || folders.limits().Home == nil {
		t.Errorf("codex: %+v, %v", folders, err)
	}
	folders, err := checkWriterFoldersOf(claudeRT, "claude", []string{"check-lock"}, "/work", "/in", "write-checks", false, nil)
	if err != nil || folders == nil || folders.writer == nil || !slices.Equal(folders.writer.write, []string{"/work", workspaceInWall}) ||
		!slices.Equal(folders.writer.locks, []string{"check-lock"}) || folders.writer.in != "/in" || folders.writer.workflow != "write-checks" {
		t.Errorf("claude: %+v, %v", folders, err)
	}
	if folders, _ := checkWriterFoldersOf(claudeRT, "claude", nil, workspaceInWall, "/in", "write-checks", false, nil); !slices.Equal(folders.writer.write, []string{workspaceInWall}) {
		t.Errorf("a checkout at %s: %q", workspaceInWall, folders.writer.write)
	}
}

// checkWriterFolders are the folders of the session that writes the locked checks of
// check-lock on Claude Code, of the workflow write-checks, with the checkout at /work and
// the inputs folder at /in.
func checkWriterFolders(t *testing.T) *reviewFolders {
	t.Helper()
	rt, err := render.Lookup("claude")
	if err != nil {
		t.Fatal(err)
	}
	folders, err := checkWriterFoldersOf(rt, "claude", []string{"check-lock"}, "/work", "/in", "write-checks", false, nil)
	if err != nil {
		t.Fatal(err)
	}
	return folders
}

// TestInlineSettingsOfACheckWriterSession: the file's settings lose their Bash rules and get
// the session's rules and dontAsk, the grep rule with the home's path typed out and no
// variable; settings that the launch passes as JSON get the same; a launch with no settings
// gets --settings with the rules alone. A write session that writes no locked checks keeps the
// file's bytes.
func TestInlineSettingsOfACheckWriterSession(t *testing.T) {
	content := `{"permissions": {"allow": ["Skill(a)", "Bash($QORY_HARNESS_HOME/claude/plugin/skills/running-a-workflow/checks.cjs *)"]}}`
	home, file := settingsHome(t, content)
	checks := "Bash(" + filepath.Join(home, "claude", "plugin", "skills", "running-a-workflow", "checks.cjs") +
		" step begin checks write-checks --inputs /in/inputs.json *)"
	grep := "Bash(grep -r -n -I --exclude-from=" + home + "/modules/core/skills/run-artifacts/secret-files.txt -- *)"
	check := func(name, settings string) {
		t.Helper()
		p := permissionsOf(t, settings)
		allow := p["allow"].([]any)
		if p["defaultMode"] != "dontAsk" || !slices.Contains(allow, any(checks)) ||
			!slices.Contains(allow, any("Bash(/qory/qory artifact pull *)")) ||
			!slices.Contains(p["deny"].([]any), any("Edit(//work/**/.git/**)")) ||
			strings.Contains(settings, "$QORY_HARNESS_HOME") || !slices.Contains(allow, any(grep)) {
			t.Errorf("%s: settings %s", name, settings)
		}
	}
	got, err := inlineSettings(claudeSettings, []string{"--settings", file}, []string{"-p", "hi"}, home, "", checkWriterFolders(t), false)
	if err != nil || len(got) != 4 || !slices.Equal(got[2:], []string{"-p", "hi"}) {
		t.Fatalf("got %q, %v", got, err)
	}
	check("the file", got[1])
	if !slices.Contains(permissionsOf(t, got[1])["allow"].([]any), any("Skill(a)")) {
		t.Errorf("the file's other rule is gone: %s", got[1])
	}
	got, err = inlineSettings(claudeSettings, []string{"--settings=" + content}, nil, home, "", checkWriterFolders(t), false)
	if err != nil || len(got) != 1 {
		t.Fatalf("JSON of the launch: %q, %v", got, err)
	}
	check("JSON of the launch", strings.TrimPrefix(got[0], "--settings="))
	got, err = inlineSettings(claudeSettings, []string{"--verbose"}, nil, home, "", checkWriterFolders(t), false)
	if err != nil || len(got) != 3 || got[1] != "--settings" {
		t.Fatalf("no settings: %q, %v", got, err)
	}
	check("no settings", got[2])
	_, err = inlineSettings(claudeSettings, []string{"--settings", `{"permissions": []}`}, nil, home, "", checkWriterFolders(t), false)
	if want := "set permissions in the Claude Code settings of the launch to a JSON object: the session that writes the locked checks adds rules to it, so the run does not start"; err == nil || err.Error() != want || ExitCode(err) != ExitInput {
		t.Errorf("permissions that is no object: %v (exit %d), want %q", err, ExitCode(err), want)
	}
}

// TestACheckWriterSessionGetsTheArtifactFolderItUses: the settings that qory run passes
// allow report, check points, run verdict escalate and run verdict changes-requested on
// the folder where artifact pull writes in the session. A checkout that the session can
// write keeps its artifacts in .qory/artifacts, at each path of the checkout, and
// /tmp/qory-artifacts stays for a session that has pulled nothing; a checkout that it
// cannot write uses /tmp/qory-artifacts alone. A checkout path with a *, which a rule reads as any text, gets
// no rules for its .qory/artifacts, and the run still starts. The additional directories
// are /tmp/qory-artifacts and the folder of the home with the list of secret files that
// the grep line reads.
func TestACheckWriterSessionGetsTheArtifactFolderItUses(t *testing.T) {
	rt, err := render.Lookup("claude")
	if err != nil {
		t.Fatal(err)
	}
	home, _ := settingsHome(t, "{}")
	checks := filepath.Join(home, "claude", "plugin", "skills", "running-a-workflow", "checks.cjs")
	rules := func(folder string) []string {
		return []string{
			"Bash(" + checks + " report * " + folder + "/.reports/*)",
			"Bash(" + checks + " check points " + folder + "/points.json)",
			"Bash(/qory/qory run verdict escalate --points " + folder + "/points.json)",
			"Bash(/qory/qory run verdict changes-requested --points " + folder + "/points.json)",
			"Read(/" + folder + "/**)",
			"Edit(/" + folder + "/**)",
		}
	}
	for name, c := range map[string]struct {
		root     string
		readOnly bool
		allowed  []string
		refused  []string
	}{
		"a writable checkout in the wall": {workspaceInWall, false,
			[]string{"/workspace/.qory/artifacts", "/tmp/qory-artifacts"}, []string{"/work/.qory/artifacts"}},
		"a writable checkout at its path": {"/work", false,
			[]string{"/work/.qory/artifacts", "/workspace/.qory/artifacts", "/tmp/qory-artifacts"}, nil},
		"a checkout path with a *": {"/wo*rk", false,
			[]string{"/workspace/.qory/artifacts", "/tmp/qory-artifacts"}, []string{"/wo*rk/.qory/artifacts"}},
		"a read-only checkout": {"/work", true,
			[]string{"/tmp/qory-artifacts"}, []string{"/work/.qory/artifacts", "/workspace/.qory/artifacts"}},
	} {
		folders, err := checkWriterFoldersOf(rt, "claude", []string{"check-lock"}, c.root, "/in", "write-checks", c.readOnly, nil)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		got, err := inlineSettings(claudeSettings, []string{"--verbose"}, nil, home, "", folders, true)
		if err != nil || len(got) != 3 {
			t.Fatalf("%s: %q, %v", name, got, err)
		}
		p := permissionsOf(t, got[2])
		allow := p["allow"].([]any)
		dirs := p["additionalDirectories"].([]any)
		for _, folder := range c.allowed {
			for _, rule := range rules(folder) {
				if !slices.Contains(allow, any(rule)) {
					t.Errorf("%s: no rule %s in %s", name, rule, got[2])
				}
			}
			// Only a folder outside the checkout is an additional directory: one on that list
			// must exist when Claude Code starts, and .qory/artifacts may not.
			if outside := folder == "/tmp/qory-artifacts"; slices.Contains(dirs, any(folder)) != outside {
				t.Errorf("%s: %s outside the checkout %v, additional directories %v", name, folder, outside, dirs)
			}
		}
		want := filepath.Join(home, "modules", "core", "skills", "run-artifacts")
		if !slices.Contains(dirs, any(want)) || len(dirs) != 2 {
			t.Errorf("%s: additional directories %v, want /tmp/qory-artifacts and %s", name, dirs, want)
		}
		for _, folder := range c.refused {
			if strings.Contains(got[2], folder) {
				t.Errorf("%s: the settings name %s: %s", name, folder, got[2])
			}
		}
	}
}

// gitIn runs git with args in dir, with a test identity and no configuration of
// this machine, and returns its output.
func gitIn(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", slices.Concat(testenv.NoMaintenance, []string{"-c", "user.name=t", "-c", "user.email=t@example.com", "-C", dir}, args)...)
	cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_TERMINAL_PROMPT=0")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// newRepo is a git repository at dir with one commit of file with content, and that
// commit.
func newRepo(t *testing.T, dir, file, content string) string {
	t.Helper()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	gitIn(t, dir, "init", "--quiet")
	writeTestFile(t, filepath.Join(dir, filepath.FromSlash(file)), content)
	gitIn(t, dir, "add", "-A")
	gitIn(t, dir, "commit", "--quiet", "-m", "start")
	return gitIn(t, dir, "rev-parse", "HEAD")
}

// TestTheLockCloneIsTheSessionsHead: for a push of a lock type of the session, lockClone
// clones the head of the target in the working folder, past the session's start, each read
// target at its start commit, in its folder under .qory/repositories, and the folder of a
// listed change request at its head, past its start, and returns the target's folder; a
// push of another type, a session with no lock types and a read target get no clone, and a
// head that does not descend from the start is an error.
func TestTheLockCloneIsTheSessionsHead(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	repo := filepath.Join(t.TempDir(), "repo")
	start := newRepo(t, repo, "tests/a.check.cjs", "start\n")
	writeTestFile(t, filepath.Join(repo, "tests", "a.check.cjs"), "locked\n")
	gitIn(t, repo, "commit", "--quiet", "-am", "freeze")
	// Two further repositories, one in the folder of the other's owner; a commit past the
	// start of one, which no push of the run makes and the clone leaves out.
	lib := filepath.Join(repo, ".qory", "repositories", "org", "lib")
	libStart := newRepo(t, lib, "tests/lib.check.cjs", "lib start\n")
	writeTestFile(t, filepath.Join(lib, "tests", "lib.check.cjs"), "lib later\n")
	gitIn(t, lib, "commit", "--quiet", "-am", "later")
	tools := filepath.Join(repo, ".qory", "repositories", "org", "tools")
	toolsStart := newRepo(t, tools, "README", "tools\n")
	// The folder of a listed change request, with a commit past its start that a push of
	// the run moves.
	pr := filepath.Join(repo, ".qory", "change-requests", "r-35")
	prStart := newRepo(t, pr, "tests/pr.check.cjs", "pr start\n")
	writeTestFile(t, filepath.Join(pr, "tests", "pr.check.cjs"), "pr locked\n")
	gitIn(t, pr, "commit", "--quiet", "-am", "freeze")
	prHead := gitIn(t, pr, "rev-parse", "HEAD")

	branch := &preparation.WorkBranch{Repositories: []preparation.WorkRepository{{Path: "org/repo", Dir: ".", Commit: start},
		{Path: "org/tools", Dir: ".qory/repositories/org/tools", Commit: toolsStart, ReadOnly: true},
		{Path: "org/lib", Dir: ".qory/repositories/org/lib", Commit: libStart, ReadOnly: true},
		{Path: "org/repo", Dir: ".qory/change-requests/r-35", Commit: prStart, Listed: true, Name: "r-35"}}}
	p := &runPushChecks{}
	p.setLocks([]string{"check-lock"}, branch, repo)
	at := filepath.Join(t.TempDir(), "clone")
	folder, err := p.lockClone(context.Background(), "check-lock", at)
	if err != nil || folder != repo {
		t.Fatalf("lockClone = %q, %v, want %q", folder, err, repo)
	}
	for file, want := range map[string]string{"tests/a.check.cjs": "locked\n", ".qory/repositories/org/lib/tests/lib.check.cjs": "lib start\n",
		".qory/repositories/org/tools/README": "tools\n", ".qory/change-requests/r-35/tests/pr.check.cjs": "pr locked\n"} {
		if b, err := os.ReadFile(filepath.Join(at, filepath.FromSlash(file))); err != nil || string(b) != want {
			t.Errorf("the clone has %q, %v at %s, want %q", b, err, file, want)
		}
	}
	if head := gitIn(t, filepath.Join(at, ".qory", "repositories", "org", "lib"), "rev-parse", "HEAD"); head != libStart {
		t.Errorf("the clone of org/lib is at %s, want its start %s", head, libStart)
	}
	if head := gitIn(t, filepath.Join(at, ".qory", "change-requests", "r-35"), "rev-parse", "HEAD"); head != prHead {
		t.Errorf("the clone of the change request's folder is at %s, want its head %s", head, prHead)
	}
	for name, c := range map[string]struct {
		types []string
		typ   string
		read  bool
	}{
		"another type":  {[]string{"check-lock"}, "spec", false},
		"no lock types": {nil, "check-lock", false},
		"a read target": {[]string{"check-lock"}, "check-lock", true},
	} {
		b := &preparation.WorkBranch{Repositories: []preparation.WorkRepository{{Path: "org/repo", Dir: ".", Commit: start, ReadOnly: c.read}}}
		p.setLocks(c.types, b, repo)
		other := filepath.Join(t.TempDir(), "clone")
		if folder, err := p.lockClone(context.Background(), c.typ, other); folder != "" || err != nil {
			t.Errorf("%s: %q, %v, want no clone", name, folder, err)
		}
		if _, err := os.Stat(other); !os.IsNotExist(err) {
			t.Errorf("%s: a clone was made: %v", name, err)
		}
	}
	gitIn(t, repo, "checkout", "--quiet", "--orphan", "other")
	gitIn(t, repo, "commit", "--quiet", "-m", "unrelated")
	p.setLocks([]string{"check-lock"}, branch, repo)
	if _, err := p.lockClone(context.Background(), "check-lock", filepath.Join(t.TempDir(), "clone")); err == nil || !strings.Contains(err.Error(), "where the session started") {
		t.Errorf("a head that does not descend from the start: %v", err)
	}
}

// TestTheLockCloneStopsOnALinkOnTheWayToAFolder: a session that left a link in place of a
// read target, or of the folder of a listed change request, gets no lock clone. The link is
// to a repository that has the start commit, so the clone would fetch it through the link.
func TestTheLockCloneStopsOnALinkOnTheWayToAFolder(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	for name, further := range map[string]preparation.WorkRepository{
		"a read target":     {Path: "org/lib", Dir: ".qory/repositories/org/lib", ReadOnly: true},
		"a change request":  {Path: "org/repo", Dir: ".qory/change-requests/r-35", Listed: true, Name: "r-35"},
		"a folder above it": {Path: "org/lib", Dir: ".qory/repositories/org/lib/deep", ReadOnly: true},
	} {
		t.Run(name, func(t *testing.T) {
			repo := filepath.Join(t.TempDir(), "repo")
			start := newRepo(t, repo, "README", "x\n")
			link := strings.TrimSuffix(further.Dir, "/deep")
			outside := filepath.Join(t.TempDir(), "moved")
			further.Commit = newRepo(t, filepath.Join(outside, strings.TrimPrefix(further.Dir, link)), "README", "lib\n")
			at := filepath.Join(repo, filepath.FromSlash(link))
			if err := os.MkdirAll(filepath.Dir(at), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(outside, at); err != nil {
				t.Fatal(err)
			}
			p := &runPushChecks{}
			p.setLocks([]string{"check-lock"}, &preparation.WorkBranch{Repositories: []preparation.WorkRepository{{Path: "org/repo", Dir: ".", Commit: start}, further}}, repo)
			_, err := p.lockClone(context.Background(), "check-lock", filepath.Join(t.TempDir(), "clone"))
			if want := "The check of repository " + further.Path + " failed: it has the link " + link + ", and git would read and write through that link."; err == nil || err.Error() != want {
				t.Errorf("got %v, want %q", err, want)
			}
		})
	}
}

// TestTheLockCloneKeepsFurtherRepositoriesInTheClone: a session's commit that has .qory as
// a link, to a folder outside the clone, stops the clone of a further repository before it
// writes there.
func TestTheLockCloneKeepsFurtherRepositoriesInTheClone(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	repo := filepath.Join(t.TempDir(), "repo")
	start := newRepo(t, repo, "README", "x\n")
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(repo, ".qory")); err != nil {
		t.Fatal(err)
	}
	gitIn(t, repo, "add", ".qory")
	gitIn(t, repo, "commit", "--quiet", "-m", "link")
	// The further repository's working folder is outside the session's checkout here, so the
	// link in the commit does not stand in its way on the machine.
	lib := filepath.Join(t.TempDir(), "lib")
	libStart := newRepo(t, lib, "README", "lib\n")
	p := &runPushChecks{}
	p.setLocks([]string{"check-lock"}, &preparation.WorkBranch{Repositories: []preparation.WorkRepository{{Path: "org/repo", Dir: ".", Commit: start},
		{Path: "org/lib", Dir: ".qory/repositories/org/lib", Commit: libStart, ReadOnly: true}}}, repo)
	startClone = func(ctx context.Context, base []string, _, _, top, rel string, r preparation.WorkRepository) error {
		return preparation.StartClone(ctx, base, lib, lib, top, rel, r)
	}
	t.Cleanup(func() { startClone = preparation.StartClone })
	_, err := p.lockClone(context.Background(), "check-lock", filepath.Join(t.TempDir(), "clone"))
	if want := "The check of repository org/repo failed: the commit has .qory as a link or a file, where qory places repository org/lib."; err == nil || err.Error() != want {
		t.Errorf("got %v, want %q", err, want)
	}
	if entries, _ := os.ReadDir(outside); len(entries) != 0 {
		t.Errorf("the clone wrote %v outside it", entries)
	}
}

// lockPush is the check of a push of check-lock by the session of a repository at repo,
// org/repo, with a push check of that type whose clone is [runPushChecks.lockClone].
func lockPush(t *testing.T, repo, start string) (*session.RunAPIRefusal, error) {
	t.Helper()
	p := &runPushChecks{checker: &pushcheck.Checker{
		Checks: []compose.PushCheck{{Type: "check-lock", Command: []string{"/home/checks/lock"}}},
		Fetch:  func(context.Context, string, []string) error { return nil },
		Dir:    t.TempDir(),
	}}
	p.checker.Clone = p.lockClone
	p.setLocks([]string{"check-lock"}, &preparation.WorkBranch{Repositories: []preparation.WorkRepository{{Path: "org/repo", Dir: ".", Commit: start}}}, repo)
	body := `{"type":"check-lock","name":"main","files":[{"filename":"check-lock.json","content_type":"application/json","content_base64":"e30="}]}`
	return p.runAPICheck(context.Background(), session.RunAPIRequest{Path: "/artifacts", Body: []byte(body)})
}

// TestALockCloneThatTheCheckRefusesIsAFinalRefusal: a hard link under .qory in the
// session's working folder refuses the push of a lock with 422 push_check_failed and the
// check's line, not with the 503 of a check that did not finish, so the agent does not
// push again unchanged.
func TestALockCloneThatTheCheckRefusesIsAFinalRefusal(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	repo := filepath.Join(t.TempDir(), "repo")
	start := newRepo(t, repo, "README", "x\n")
	other := filepath.Join(t.TempDir(), "tool")
	writeTestFile(t, other, "tool\n")
	if err := os.MkdirAll(filepath.Join(repo, ".qory", "builds"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(other, filepath.Join(repo, ".qory", "builds", "tool")); err != nil {
		t.Fatal(err)
	}
	refusal, err := lockPush(t, repo, start)
	want := "Fix the cause below, and push again.\n  The check of repository org/repo failed: it has the hard link .qory/builds/tool, and a write to it would change another file."
	if err != nil || refusal == nil || refusal.Status != http.StatusUnprocessableEntity || refusal.Code != runapi.CodePushCheckFailed || refusal.Message != want {
		t.Errorf("got %+v, %v, want 422 %s with %q", refusal, err, runapi.CodePushCheckFailed, want)
	}
}

// TestALockCloneThatCannotBeCheckedStaysAnError: a check of the working folder that git
// cannot run, here on a configuration that git cannot read, is an error, which the run API
// answers with 503 push_check_unavailable, and no refusal.
func TestALockCloneThatCannotBeCheckedStaysAnError(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	repo := filepath.Join(t.TempDir(), "repo")
	start := newRepo(t, repo, "README", "x\n")
	writeTestFile(t, filepath.Join(repo, ".git", "config"), "[core\n")
	refusal, err := lockPush(t, repo, start)
	if refusal != nil || err == nil || !strings.Contains(err.Error(), "the clone of the session's commit for the check of check-lock failed: git failed: ") {
		t.Errorf("got %+v, %v, want an error of git", refusal, err)
	}
}

// TestACheckWriterSessionEndsAndResetsInEachChangeRequestFolder: the session that writes
// the locked checks gets scope, freeze, run targeted and the end of its step with --folder,
// and the status, the diff, the stash and the reset in the folder of each change request
// other than ".", each folder once, by the name and at the folder of its entries; none for
// "." or for a read target with no change request.
func TestACheckWriterSessionEndsAndResetsInEachChangeRequestFolder(t *testing.T) {
	read := item("#7", "lib-7", "named", "")
	read["collection"] = "R_2002"
	reads := []map[string]any{
		{"collection": "R_2002", "address": map[string]any{"system": "code.example.com", "path": "acme/lib"}},
		{"collection": "R_3003", "address": map[string]any{"system": "code.example.com", "path": "acme/docs"}},
	}
	r, err := changeRequestRun(t, []map[string]any{item("#34", "pr-34", "source", ""), item("#35", "pr-35", "named", ""),
		item("#36", "pr-35", "named", ""), read}, reads)
	if err != nil {
		t.Fatal(err)
	}
	names := requestFolderNames(r.changeRequests)
	want := []string{min(changeRequestName("R_1001", "#35"), changeRequestName("R_1001", "#36")), changeRequestName("R_2002", "#7")}
	if !slices.Equal(names, want) {
		t.Fatalf("the names are %q, want %q", names, want)
	}
	for _, e := range r.changeRequests {
		if e.Folder != "." && e.Folder != preparation.ChangeRequests+"/"+e.Name {
			t.Errorf("the entry %+v is not at %s/<name>", e, preparation.ChangeRequests)
		}
	}
	rt, err := render.Lookup("claude")
	if err != nil {
		t.Fatal(err)
	}
	home, _ := settingsHome(t, "{}")
	checks := filepath.Join(home, "claude", "plugin", "skills", "running-a-workflow", "checks.cjs")
	folders, err := checkWriterFoldersOf(rt, "claude", []string{"check-lock"}, "/work", "/in", "write-checks", false, names)
	if err != nil {
		t.Fatal(err)
	}
	got, err := inlineSettings(claudeSettings, []string{"--verbose"}, nil, home, "", folders, true)
	if err != nil || len(got) != 3 {
		t.Fatalf("%q, %v", got, err)
	}
	p := permissionsOf(t, got[2])
	allow, deny := p["allow"].([]any), p["deny"].([]any)
	for _, name := range names {
		for _, rule := range []string{
			"Bash(" + checks + " step end checks done --folder " + name + ")",
			"Bash(" + checks + " step end checks failed --folder " + name + ")",
			"Bash(" + checks + " scope checks --inputs /in/inputs.json --folder " + name + ")",
			"Bash(" + checks + " freeze checks --inputs /in/inputs.json --folder " + name + ")",
			"Bash(" + checks + " run targeted * --inputs /in/inputs.json --folder " + name + ")",
			"Bash(git -C " + preparation.ChangeRequests + "/" + name + " status --porcelain --untracked-files=all)",
			"Bash(git -C " + preparation.ChangeRequests + "/" + name + " diff --name-only --no-renames *)",
			"Bash(git -C " + preparation.ChangeRequests + "/" + name + " stash push --include-untracked -- ':/' ':!/[.]qory/*')",
			"Bash(git -C " + preparation.ChangeRequests + "/" + name + " reset --keep *)",
		} {
			if !slices.Contains(allow, any(rule)) {
				t.Errorf("no rule %s in %s", rule, got[2])
			}
		}
		for _, rule := range []string{
			"Bash(git -C " + preparation.ChangeRequests + "/" + name + " diff --name-only --no-renames -*)",
			"Bash(git -C " + preparation.ChangeRequests + "/" + name + " diff --name-only --no-renames * *)",
			"Bash(git -C " + preparation.ChangeRequests + "/" + name + " stash push --include-untracked -- ':/' ':!/[.]qory/* *)",
			"Bash(git -C " + preparation.ChangeRequests + "/" + name + " stash push --include-untracked -- ':/' ':!/[.]qory/')",
			"Bash(git -C " + preparation.ChangeRequests + "/" + name + " reset --keep * *)",
		} {
			if !slices.Contains(deny, any(rule)) {
				t.Errorf("no deny rule %s in %s", rule, got[2])
			}
		}
	}
	for _, other := range []string{"--folder .", "-C . ", "-C " + preparation.ChangeRequests + "/. ", "acme", "':!/.qory'"} {
		if strings.Contains(got[2], other) {
			t.Errorf("a rule has %q: %s", other, got[2])
		}
	}
}
