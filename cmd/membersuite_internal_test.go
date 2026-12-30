//go:build unix

package cmd

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/qoryai/forager/event"
	"github.com/qoryai/forager/session"

	"github.com/qoryai/qory/internal/config"
	"github.com/qoryai/qory/internal/hostrun"
	"github.com/qoryai/qory/internal/preparation"
	"github.com/qoryai/qory/internal/runapi"
	"github.com/qoryai/qory/internal/secretmask"
	"github.com/qoryai/qory/internal/suite"
	"github.com/qoryai/qory/internal/testenv"
	"github.com/qoryai/qory/internal/worktree"
)

// memberProject is a member's checkout with a commit of its session, on which the full suite
// runs, and the run API and the log of the suites.
type memberProject struct {
	memberSuites
	t   *testing.T
	api *fakeAPI
	out *bytes.Buffer
	// commit is the commit of the session.
	commit string
}

// newMemberProject has test.sh in the commit of the session, which test runs.
func newMemberProject(t *testing.T, test string) *memberProject {
	t.Helper()
	bin, runDir := t.TempDir(), t.TempDir()
	// No test asks the computer's Docker: this one has nothing.
	writeScript(t, filepath.Join(bin, "docker"), "")
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	dir := workspaceRepo(t)
	p := &memberProject{t: t, api: newFakeAPI(t), out: &bytes.Buffer{}}
	p.memberSuites = memberSuites{
		suiteSetup: suiteSetup{
			run: apiRun{api: p.api, dir: runDir}, runID: "r1", fullSuite: true, session: 1,
			commands: config.Commands{Test: "./test.sh"}, heads: map[string]string{".": p.git(dir, "rev-parse", "HEAD")},
		},
		checkout: dir, env: os.Environ(), log: p.out,
	}
	p.commit = p.commitScript(dir, test)
	p.commits = map[string]string{".": p.commit}
	return p
}

func writeScript(t *testing.T, path, script string) {
	t.Helper()
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+script+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
}

func (p *memberProject) git(dir string, args ...string) string {
	p.t.Helper()
	cmd := exec.Command("git", slices.Concat(testenv.NoMaintenance, []string{"-C", dir, "-c", "user.name=T", "-c", "user.email=t@example.com"}, args)...)
	cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1")
	out, err := cmd.CombinedOutput()
	if err != nil {
		p.t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// commitScript commits test.sh in dir and returns the commit.
func (p *memberProject) commitScript(dir, script string) string {
	p.t.Helper()
	writeScript(p.t, filepath.Join(dir, "test.sh"), script)
	p.git(dir, "add", "test.sh")
	p.git(dir, "commit", "--quiet", "-m", "change")
	return p.git(dir, "rev-parse", "HEAD")
}

// left fails when the directory of the run has something else than want.
func (p *memberProject) left(want ...string) {
	p.t.Helper()
	entries, err := os.ReadDir(p.memberSuites.run.Dir())
	if err != nil {
		p.t.Fatal(err)
	}
	var got []string
	for _, e := range entries {
		got = append(got, e.Name())
	}
	if !slices.Equal(got, want) {
		p.t.Errorf("the directory of the run has %q, want %q", got, want)
	}
}

// ran runs the suites, which must end with text.
func (p *memberProject) ran(text string) *memberSuitesEnd {
	p.t.Helper()
	end, err := p.runAfter(p.t.Context())
	if err != nil || end == nil {
		p.t.Fatalf("got %+v, %v", end, err)
	}
	if got := end.text(); got != text {
		p.t.Errorf("got the text %q, want %q", got, text)
	}
	return end
}

// result is the suite result file name of the run.
func (p *memberProject) result(name string) (r suite.Result) {
	p.t.Helper()
	b, err := os.ReadFile(filepath.Join(p.memberSuites.run.Dir(), reviewDir, name))
	if err == nil {
		err = json.Unmarshal(b, &r)
	}
	if err != nil {
		p.t.Fatal(err)
	}
	return r
}

const redFix = "Fix the cause below, then call done again."

// TestTheMembersSuiteIsGreen runs install, fetch and test on the commit, without what the
// member changed since, and with the file that worktree.copy names. The next call, on the same
// commit, runs none, as after a session with no commit.
func TestTheMembersSuiteIsGreen(t *testing.T) {
	p := newMemberProject(t, "cat deps fetched .env; echo committed")
	p.commands.Install, p.fetch = "echo installed > deps", []string{"echo fetched > fetched"}
	p.paths = []worktree.Path{{From: ".env", To: ".env"}, {From: "certs", To: "certs"}, {From: filepath.Join(p.checkout, "..", "keys"), To: "keys"}}
	writeScript(t, filepath.Join(p.checkout, "test.sh"), "echo changed; exit 1")
	if err := os.WriteFile(filepath.Join(p.checkout, ".env"), []byte("PORT=1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	end := p.ran("the full suite passed on " + p.commit[:12])
	output := "installed\nfetched\nPORT=1\ncommitted\n"
	if got, want := p.result("suite-1.json"), suite.NewResult(0, []byte(output)); got != want {
		t.Errorf("the result is %+v, want %+v", got, want)
	}
	if got := p.out.String(); !strings.HasPrefix(got, "[qory] Copied from the checkout: .env.\n[qory] certs is not in the copies: the checkout does not have it.\n"+
		"[qory] keys is not in the copies: its source does not exist.\n"+output) {
		t.Errorf("the log is %q", got)
	}
	p.left(reviewDir)
	if _, err := os.Stat(filepath.Join(p.checkout, "deps")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the suite wrote into the checkout: %v", err)
	}

	p.last = end.suites.kept(t.Context(), p.last)
	if want := (suite.Outcome{State: suite.Passed, Commit: p.commit, Started: true}); p.last.outcome != want || testedCommit(p.last) != p.commit {
		t.Errorf("the record is %+v", p.last)
	}
	p.session = 2
	end = p.ran(textSuiteHasLast)
	if got := end.suites.kept(t.Context(), p.last); got != p.last {
		t.Errorf("the record is %+v, want the one before", got)
	}
}

// TestTheMembersRedSuite has the text and the posts of a red suite.
func TestTheMembersRedSuite(t *testing.T) {
	for name, c := range map[string]struct {
		install, test string
		exit          int
		output        string
	}{
		"test":    {"", "echo 'price_test: got 9, want 10'; exit 3", 3, "price_test: got 9, want 10"},
		"install": {"echo 'no such package' >&2; (exit 4)", "echo tested", 4, "no such package"},
		// The signal goes to the whole group: a shell that still ran would add "Killed" on Linux.
		"signal": {"", "echo stopping; kill -KILL 0", 137, "stopping"},
	} {
		t.Run(name, func(t *testing.T) {
			p := newMemberProject(t, c.test)
			p.commands.Install = c.install
			point := "The full suite failed: its command exited with status " + strconv.Itoa(c.exit) + "."
			end := p.ran(strings.Join([]string{"the full suite failed on " + p.commit[:12], point, redFix, c.output}, "\n"))
			if got, want := p.result("suite-1.json"), suite.NewResult(c.exit, []byte(c.output+"\n")); got != want {
				t.Errorf("the result is %+v, want %+v", got, want)
			}
			p.left(reviewDir)
			out, err := end.suites.report(t.Context(), t.Context(), time.Time{}, end.judged, session.Outcome{State: event.StateSucceeded})
			if err != nil || out.State != event.StateSucceeded {
				t.Errorf("got %+v, %v", out, err)
			}
			want := `{"verdict":"changes-requested","points":[{"text":"` + point + `","action":"run_again"}]}`
			if got := p.api.verdicts(); !slices.Equal(got, []string{want}) {
				t.Errorf("posted %q, want %q", got, want)
			}
		})
	}
}

// slowSuite is a suite whose two processes, in the file pids, run until they are stopped.
func slowSuite(t *testing.T) (p *memberProject, pids string) {
	t.Helper()
	pids = filepath.Join(t.TempDir(), "pids")
	return newMemberProject(t, "echo waiting; sleep 300 & echo $$ $! > '"+pids+".new'; mv '"+pids+".new' '"+pids+"'; wait"), pids
}

// suiteEnded fails when a process of the file pids still runs.
func suiteEnded(t *testing.T, pids string) {
	t.Helper()
	b, err := os.ReadFile(pids)
	if err != nil {
		t.Fatal(err)
	}
	for _, word := range strings.Fields(string(b)) {
		pid, err := strconv.Atoi(word)
		if err != nil {
			t.Fatal(err)
		}
		ended := false
		for range 500 {
			if ended = testenv.Ended(pid); ended {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		if !ended {
			t.Errorf("the process %d of the suite still runs", pid)
		}
	}
}

// TestTheMembersSuiteAtItsLimit is a red suite whose processes ended.
func TestTheMembersSuiteAtItsLimit(t *testing.T) {
	minute := suiteMinutes
	t.Cleanup(func() { suiteMinutes = minute })
	suiteMinutes = time.Second
	p, pids := slowSuite(t)
	p.extensions = map[string]any{"software-factory": map[string]any{"command_limits_minutes": map[string]any{"full_suite": 1}}}
	end := p.ran(strings.Join([]string{"the full suite timed out on " + p.commit[:12],
		"The full suite did not finish: it reached its limit of 1 minute.", redFix, "waiting"}, "\n"))
	if end.judged.got.State != suite.Timeout || end.judged.kind != kindRed {
		t.Errorf("judged %+v", end.judged)
	}
	suiteEnded(t, pids)
	p.left(reviewDir)
}

// TestTheMembersSuiteIsCancelled leaves no result, so the next call runs the suite.
func TestTheMembersSuiteIsCancelled(t *testing.T) {
	p, pids := slowSuite(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go func() {
		for ctx.Err() == nil {
			if _, err := os.Stat(pids); err == nil {
				cancel()
			}
			time.Sleep(10 * time.Millisecond)
		}
	}()
	if end, err := p.runAfter(ctx); end != nil || !errors.Is(err, context.Canceled) {
		t.Errorf("got %+v, %v", end, err)
	}
	suiteEnded(t, pids)
	p.left()
}

// TestTheMembersSuiteDoesNotRun has a session with no commit, and those with no full suite.
func TestTheMembersSuiteDoesNotRun(t *testing.T) {
	p := newMemberProject(t, "exit 1")
	p.heads = p.commits
	p.ran(textSuiteNoNew)
	p.left()
	for name, set := range map[string]func(*memberSuites){
		"no test command":     func(s *memberSuites) { s.commands.Test = "" },
		"full_suite is false": func(s *memberSuites) { s.fullSuite = false },
	} {
		s := p.memberSuites
		set(&s)
		if end, err := s.runAfter(t.Context()); end != nil || err != nil {
			t.Errorf("%s: got %+v, %v", name, end, err)
		}
	}
}

// TestTheMembersSuiteWithoutACopy is an error that leaves nothing and judges nothing.
func TestTheMembersSuiteWithoutACopy(t *testing.T) {
	p := newMemberProject(t, "exit 0")
	p.commits = map[string]string{".": suiteSHA}
	end, err := p.runAfter(t.Context())
	if end != nil || err == nil || !strings.HasPrefix(err.Error(), textSuiteNoCopy+"\n") {
		t.Errorf("got %+v, %v", end, err)
	}
	p.left()
}

// TestTheMembersSuitesOfAFolder run after the checkout's, each on its commit, and the texts
// name the folder. A second call for the session, on a new commit, replaces the result.
func TestTheMembersSuitesOfAFolder(t *testing.T) {
	p := newMemberProject(t, "echo shop")
	web := p.withFolder("echo web is red; exit 1")
	of := " of acme/web"
	end := p.ran(strings.Join([]string{"the full suite passed on " + p.commit[:12], "the full suite" + of + " failed on " + p.commits[webFolder][:12],
		"The full suite" + of + " failed: its command exited with status 1.", redFix, "web is red"}, "\n"))
	if got, want := p.result("suite-1-"+webEntry+".json"), suite.NewResult(1, []byte("web is red\n")); got != want {
		t.Errorf("the result is %+v, want %+v", got, want)
	}
	p.last = end.suites.kept(t.Context(), nil)
	p.commits[webFolder] = p.commitScript(web, "echo web is green")
	end = p.ran(textSuiteHasLast + "\nthe full suite" + of + " passed on " + p.commits[webFolder][:12])
	if got, want := p.result("suite-1-"+webEntry+".json"), suite.NewResult(0, []byte("web is green\n")); got != want {
		t.Errorf("the result is %+v, want %+v", got, want)
	}
	if end.judged.ending.State != suite.Passed || end.suites.kept(t.Context(), p.last).folder(webEntry).head != p.commits[webFolder] {
		t.Errorf("judged %+v", end.judged)
	}
	p.left(reviewDir)
}

// withFolder adds the change request folder webFolder, whose commit of the session has test.sh.
func (p *memberProject) withFolder(script string) (dir string) {
	p.t.Helper()
	p.heads[webFolder] = folderRepo(p.t, p.checkout, webFolder)
	dir = filepath.Join(p.checkout, filepath.FromSlash(webFolder))
	p.commits[webFolder] = p.commitScript(dir, script)
	p.folderCommands = map[string]config.Commands{webEntry: {Test: "./test.sh"}}
	p.branch = &preparation.WorkBranch{Repositories: []preparation.WorkRepository{{Dir: "."}, {Dir: webFolder, Listed: true, Name: webEntry, Path: "acme/web"}}}
	return dir
}

// verdict posts the verdict of end and returns it.
func (p *memberProject) verdict(end *memberSuitesEnd) []string {
	p.t.Helper()
	before := len(p.api.verdicts())
	if _, err := end.suites.report(p.t.Context(), p.t.Context(), time.Time{}, end.judged, session.Outcome{State: event.StateSucceeded}); err != nil {
		p.t.Error(err)
	}
	return p.api.verdicts()[before:]
}

// TestTheMembersRedSuiteRunsAgain has a suite that fails until its port is free: each call on
// the same commit runs it, and the one that passes closes the finding. A green one, the
// checkout's while the folder's is red too, does not run again. The same goes for a commit that
// is qory's merge of the base.
func TestTheMembersRedSuiteRunsAgain(t *testing.T) {
	for _, c := range []struct {
		name  string
		merge bool
	}{{}, {merge: true}, {name: "acme/web"}} {
		name := c.name
		t.Run(fmt.Sprintf("%s, merge %v", cmp.Or(name, "checkout"), c.merge), func(t *testing.T) {
			free := filepath.Join(t.TempDir(), "free")
			script := "[ -e '" + free + "' ] || { echo the port is taken; exit 1; }"
			p, of, green := newMemberProject(t, script), "", ""
			commit := p.commit
			if name != "" {
				p = newMemberProject(t, "exit 0")
				p.withFolder(script)
				commit, of, green = p.commits[webFolder], " of "+name, "the full suite passed on "+p.commit[:12]+"\n"
			}
			failed, passed := "the full suite"+of+" failed on "+commit[:12], "the full suite"+of+" passed on "+commit[:12]
			if c.merge {
				p.merges = map[string]string{".": commit}
				p.branch = &preparation.WorkBranch{Repositories: []preparation.WorkRepository{{Dir: ".", DefaultBranch: "main"}}}
				failed, passed = fmt.Sprintf(textSuiteMergeRed, "main"), fmt.Sprintf(textSuiteMergeGreen, "main")
			}
			fake := newFakeApiary()
			var snapshot runapi.Snapshot
			if err := json.Unmarshal([]byte(`{"stage":{"id":"st_8w3k0q9t2v","name":"Build","slug":"build","round":1,"rounds":2,"state":null}}`), &snapshot); err != nil {
				t.Fatal(err)
			}
			p.findings = &findingsRun{poster: newFindingsPoster(fake), run: p.memberSuites.run, runID: "r1", code: &codeRun{snapshot: &snapshot}, target: ledgerTarget}
			call := func(text, event string) {
				t.Helper()
				end := p.ran(text)
				p.verdict(end)
				if n := len(fake.bodies); n == 0 || len(fake.bodies[n-1].Events) != 1 || fake.bodies[n-1].Events[0].Kind != event {
					t.Errorf("the posts are %+v, want %s last", fake.bodies, event)
				} else if e := fake.bodies[n-1].Events[0]; event == eventRaise && e.Fix != "Fix the cause in the proof." {
					t.Errorf("the finding says %q", e.Fix)
				}
				p.last = end.suites.kept(t.Context(), p.last)
			}
			red := strings.Join([]string{failed, "The full suite" + of + " failed: its command exited with status 1.", redFix, "the port is taken"}, "\n")
			call(green+red, eventRaise)
			if green != "" {
				green = textSuiteHasLast + "\n"
			}
			call(green+red, eventRepeat)
			if err := os.WriteFile(free, nil, 0o600); err != nil {
				t.Fatal(err)
			}
			call(green+passed, eventCloseFixed)
			p.ran(green + textFor(name, textSuiteHasLast, textSuiteHasLastIn))
		})
	}
}

// TestTheMembersSuiteWithoutACommit is an error, and not a suite that has a result.
func TestTheMembersSuiteWithoutACommit(t *testing.T) {
	for dir, want := range map[string]string{
		".":       "The full suite did not start: git could not read HEAD of the workspace.",
		webFolder: "The full suite of acme/web did not start: git could not read its HEAD.",
	} {
		p := newMemberProject(t, "exit 0")
		p.withFolder("exit 0")
		p.commits[dir] = ""
		if end, err := p.runAfter(t.Context()); end != nil || err == nil || err.Error() != want {
			t.Errorf("%s: got %+v, %v, want %q", dir, end, err, want)
		}
	}
}

// TestASuiteWritesNothingOfTheMembers has the member's shell with a Python environment of the
// checkout: the suite of the checkout and that of a folder write into it by its path.
func TestASuiteWritesNothingOfTheMembers(t *testing.T) {
	const install = `mkdir -p "$VIRTUAL_ENV" && echo suite > "$VIRTUAL_ENV/installed" && echo "$HERE"`
	p := newMemberProject(t, install)
	web := p.withFolder(install)
	venv := filepath.Join(p.checkout, ".venv")
	if err := os.Mkdir(venv, 0o755); err != nil {
		t.Fatal(err)
	}
	p.env = append(p.env, "VIRTUAL_ENV="+venv, "HERE="+web)
	p.ran("the full suite passed on " + p.commit[:12] + "\nthe full suite of acme/web passed on " + p.commits[webFolder][:12])
	if entries, err := os.ReadDir(venv); err != nil || len(entries) != 0 {
		t.Errorf("the member's environment has %v, %v", entries, err)
	}
	if log := p.out.String(); strings.Contains(log, p.checkout) || !strings.Contains(log, "/clone\n") {
		t.Errorf("the log is %q", log)
	}
	p.left(reviewDir)
}

// TestACopiedScriptRunsTheCommit has a script in a copied folder that names the checkout, as
// the tools of a Python environment do: it does not run what the member did not commit.
func TestACopiedScriptRunsTheCommit(t *testing.T) {
	p := newMemberProject(t, "deps/bin/check")
	writeScript(t, filepath.Join(p.checkout, "code.sh"), "echo committed")
	p.git(p.checkout, "add", "code.sh")
	p.git(p.checkout, "commit", "--quiet", "-m", "code")
	p.commit = p.git(p.checkout, "rev-parse", "HEAD")
	p.commits["."] = p.commit
	writeScript(t, filepath.Join(p.checkout, "code.sh"), "echo not committed; exit 1")
	if err := os.MkdirAll(filepath.Join(p.checkout, "deps", "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeScript(t, filepath.Join(p.checkout, "deps", "bin", "check"), "exec '"+p.checkout+"/code.sh'")
	p.paths = []worktree.Path{{From: "deps", To: "deps"}}
	p.ran("the full suite passed on " + p.commit[:12])
	if got, want := p.result("suite-1.json"), suite.NewResult(0, []byte("committed\n")); got != want {
		t.Errorf("the result is %+v, want %+v", got, want)
	}
}

// TestTheKeysOfTheMemberStayHere: a red test prints the variables of the member, those of the
// program and those of a copied file. No key of them is in what qory keeps, says or posts.
func TestTheKeysOfTheMemberStayHere(t *testing.T) {
	const print = `echo "$SHOP_API_KEY $DATABASE_URL $SHOP_REGION"; cat .env; exit 1`
	p := newMemberProject(t, print)
	p.withFolder(print)
	p.env = append(p.env, "SHOP_API_KEY=plain-words-of-program", "DATABASE_URL=postgres://shop:pass-of-program@localhost/shop", "SHOP_REGION=north-of-here")
	maskMemberVariables(p.env)
	file := "# SHOP_TOKEN=\nexport MAIL_API_KEY=\"plain-words-of-file\"\nCACHE_URL='redis://:pass-of-file@localhost'\nPAY_SECRET=words-before-comment # test\nTHEME=dark-and-blue\n"
	if err := os.WriteFile(filepath.Join(p.checkout, ".env"), []byte(file), 0o600); err != nil {
		t.Fatal(err)
	}
	p.paths = []worktree.Path{{From: ".env", To: ".env"}}
	// The log of a job.
	log := hostrun.NewLog(p.out)
	p.log = log
	end, err := p.runAfter(t.Context())
	if err := errors.Join(err, log.Close()); err != nil {
		t.Fatal(err)
	}
	check := end.judged.ending.check()
	seen := []string{p.out.String(), end.text(), check.point, check.problem, check.proof, strings.Join(p.verdict(end), "\n")}
	for _, name := range []string{"suite-1.json", "suite-1-" + webEntry + ".json"} {
		b, err := os.ReadFile(filepath.Join(p.memberSuites.run.Dir(), reviewDir, name))
		if err != nil {
			t.Fatal(err)
		}
		seen = append(seen, string(b))
	}
	for i, text := range seen {
		for _, key := range []string{"plain-words", "pass-of", "words-before"} {
			if strings.Contains(text, key) {
				t.Errorf("text %d has %s: %s", i, key, text)
			}
		}
	}
	if text := end.text(); !strings.Contains(text, "north-of-here") || !strings.Contains(text, "dark-and-blue") {
		t.Errorf("the text has no other value: %s", text)
	}
}

// TestAWordIsNotMasked: the names of files stay whole when a password is a word, as does a path.
func TestAWordIsNotMasked(t *testing.T) {
	before := secretmask.SetDefault(secretmask.New())
	t.Cleanup(func() { secretmask.SetDefault(before) })
	maskMemberVariables([]string{"DB_PASSWORD=password", "DATABASE_URL=postgres://shop:postgres@localhost/shop", "KEY_FILE=/usr/local/keys/shop.pem",
		"MAIL_PASSWORD=password-1", "CACHE_URL=redis://:longerthanaword@localhost", "PAY_SECRET=/x9Kd+aa/b7Qz=="})
	text := "password_reset.rb postgres:16 /usr/local/keys/shop.pem "
	if got, want := maskText(text+"password-1 longerthanaword /x9Kd+aa/b7Qz=="), text+"*** *** ***"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

// TestTheMembersSuiteThatCannotPost: the agent reads why.
func TestTheMembersSuiteThatCannotPost(t *testing.T) {
	p := newMemberProject(t, "exit 1")
	p.api.verdictStatus = 403
	end, err := p.runAfter(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if out, err := end.suites.report(t.Context(), t.Context(), time.Time{}, end.judged, session.Outcome{State: event.StateSucceeded}); err == nil || out.State != event.StateFailed {
		t.Errorf("got %+v, %v", out, err)
	}
	if text := end.text(); !strings.Contains(text, "\nqory could not post the suite's verdict.\n  ") {
		t.Errorf("the text is %q", text)
	}
}

// TestAPushCanHaveAMaskedValueOfTheMembers: the password of a local database is masked in what
// the agent reads and in the proof, and is no secret in a commit. A key with a known form is.
func TestAPushCanHaveAMaskedValueOfTheMembers(t *testing.T) {
	before := secretmask.SetDefault(secretmask.New())
	t.Cleanup(func() { secretmask.SetDefault(before) })
	p := newMemberProject(t, `echo "$POSTGRES_PASSWORD $CACHE_URL"; exit 1`)
	p.env = append(p.env, "POSTGRES_PASSWORD=postgres-shop", "CACHE_URL=redis://:redis-shop@localhost")
	maskMemberVariables(p.env)
	end, err := p.runAfter(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if proof := end.judged.ending.check().proof; proof != "*** redis://:***@localhost" || !strings.Contains(end.text(), "\n"+proof) {
		t.Errorf("the proof is %q, the text %q", proof, end.text())
	}
	check := func(line string) error {
		if err := os.WriteFile(filepath.Join(p.checkout, "compose.yaml"), []byte(line+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		p.git(p.checkout, "add", "compose.yaml")
		p.git(p.checkout, "commit", "--quiet", "-m", "compose")
		return keyCheck(t.Context(), freshClone{clone: p.checkout, r: preparation.WorkRepository{Path: "acme/shop", Dir: ".", Commit: p.commit}, head: p.git(p.checkout, "rev-parse", "HEAD")})
	}
	if err := check("image: postgres-shop # redis-shop"); err != nil {
		t.Errorf("the push of an ordinary word: %v", err)
	}
	if err := check("key: ghp_" + strings.Repeat("a1B", 12)); err == nil || !strings.Contains(err.Error(), "GitHub") {
		t.Errorf("the push of a key: %v", err)
	}
}
