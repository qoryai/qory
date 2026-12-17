package suite_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/qoryai/qory/internal/suite"
)

// webName is the name of the change request folder of these tests, and webDir its folder.
const (
	webName = "example-web-1a2b3c4d"
	webDir  = ".qory/change-requests/" + webName
)

// withFolder is a workspace, as [workspace] makes it, with a second repository in webDir that
// has one commit. It returns the workspace, its commit, and the folder's commit.
func withFolder(t *testing.T) (dir, first, web string) {
	t.Helper()
	dir, first = workspace(t)
	folder := filepath.Join(dir, webDir)
	if err := os.MkdirAll(folder, 0o755); err != nil {
		t.Fatal(err)
	}
	git(t, folder, "init", "--quiet")
	write(t, filepath.Join(folder, "web.txt"), "web\n")
	git(t, folder, "add", ".")
	git(t, folder, "commit", "--quiet", "-m", "web")
	return dir, first, git(t, folder, "rev-parse", "HEAD")
}

// runFolders runs the after command of the workspace's full and of folders in dir, with the
// environment of [scriptCommandOf], and returns the exit status, the standard output and
// error, and the events file of the step.
func runFolders(t *testing.T, dir, start, tested string, full suite.Full, folders ...suite.Folder) (exit int, stdout, stderr, events string) {
	t.Helper()
	return runFoldersOn(t, dir, start, tested, "", full, folders...)
}

// runFoldersOn is [runFolders] with merge, qory's merge commit that the session started from
// in the working folder.
func runFoldersOn(t *testing.T, dir, start, tested, merge string, full suite.Full, folders ...suite.Folder) (exit int, stdout, stderr, events string) {
	t.Helper()
	words, err := suite.Command(start, tested, merge, full, false, folders...)
	if err != nil {
		t.Fatal(err)
	}
	base := scriptCommandOf(t, dir, start, tested, full, true, false)
	cmd := exec.Command(words[0], words[1:]...)
	cmd.Dir, cmd.Env = dir, withSetsid(t, base.Env)
	var mu sync.Mutex
	var lines []string
	out, errs := &recorder{mu: &mu, lines: &lines, stream: "stdout"}, &recorder{mu: &mu, lines: &lines, stream: "stderr"}
	cmd.Stdout, cmd.Stderr = out, errs
	if err := cmd.Run(); err != nil {
		ee, ok := err.(*exec.ExitError)
		if !ok {
			t.Fatal(err)
		}
		exit = ee.ExitCode()
	}
	events = filepath.Join(t.TempDir(), "events.jsonl")
	if err := os.WriteFile(events, []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return exit, out.raw.String(), errs.raw.String(), events
}

// withSetsid is env with a setsid first on its PATH when this machine has none, as macOS
// does: a script that runs perl's setsid, as the image's setsid does.
func withSetsid(t *testing.T, env []string) []string {
	t.Helper()
	if _, err := exec.LookPath("setsid"); err == nil {
		return env
	}
	bin := t.TempDir()
	write(t, filepath.Join(bin, "setsid"), "#!/bin/sh\nexec perl -MPOSIX -e 'POSIX::setsid() or die \"setsid: $!\"; exec @ARGV or die \"exec: $!\"' -- \"$@\"\n")
	if err := os.Chmod(filepath.Join(bin, "setsid"), 0o755); err != nil {
		t.Fatal(err)
	}
	out := slices.Clone(env)
	for i, v := range out {
		if path, ok := strings.CutPrefix(v, "PATH="); ok {
			out[i] = "PATH=" + bin + ":" + path
		}
	}
	return out
}

// web is the Folder of webDir with the command command and the tested commit tested.
func web(command, start, tested string) suite.Folder {
	return suite.Folder{Dir: webDir, Name: webName, Full: suite.Full{Command: command}, Start: start, Tested: tested}
}

// TestEveryMarkerComesBeforeAnyCommand: the script prints the marker line of each suite
// before any command runs, the working folder's as line 1, and again right before each
// command; each command runs in a clone of its folder's HEAD. A marker line that a command
// prints is no marker of ReadHeads, and ReadOutputs splits the output at the repeated lines.
func TestEveryMarkerComesBeforeAnyCommand(t *testing.T) {
	dir, first, webFirst := withFolder(t)
	head := commit(t, dir, "second.txt", "second\n")
	exit, out, _, events := runFolders(t, dir, first, "",
		suite.Full{Command: "echo dot; test -f second.txt && echo " + suite.HeadMarker + forgedHead + " " + webName},
		web("test -f web.txt && echo web", "", ""))
	want := suite.HeadMarker + head + "\n" + suite.HeadMarker + webFirst + " " + webName + "\n" +
		suite.HeadMarker + head + "\ndot\n" + suite.HeadMarker + forgedHead + " " + webName + "\n" +
		suite.HeadMarker + webFirst + " " + webName + "\nweb\n"
	if exit != 0 || out != want {
		t.Fatalf("exit %d, output\n%s\nwant\n%s", exit, out, want)
	}
	heads := suite.ReadHeads(events, 2, []string{webName})
	if len(heads) != 2 || heads[0] != (suite.Head{Commit: head}) || heads[1] != (suite.Head{Commit: webFirst}) {
		t.Errorf("ReadHeads = %+v, want the commits of the first two lines", heads)
	}
	if got := suite.ReadHead(events, 2); got != head {
		t.Errorf("ReadHead = %q, want line 1's %s", got, head)
	}
	outputs := suite.ReadOutputs(events, 2, []string{webName})
	if !strings.Contains(string(outputs["."]), "dot\n") || strings.Contains(string(outputs["."]), "\nweb\n") ||
		!strings.HasSuffix(string(outputs[webName]), webFirst+" "+webName+"\nweb\n") {
		t.Errorf("ReadOutputs = %q", outputs)
	}
	for _, d := range []string{dir, filepath.Join(dir, webDir)} {
		if got := readAll(t, filepath.Join(d, suite.StateFolder, "status")); !strings.HasPrefix(got, "ran ") || !strings.HasSuffix(got, "\nexit 0\n") {
			t.Errorf("status of %s = %q, want ran and exit 0", d, got)
		}
	}
}

// TestASkippedSuitePrintsItsLineAndAMarkerOfASuiteDoesNotCount: a suite at its tested commit
// or at its start commit prints "skipped" in its marker line and runs no command, the
// working folder's too. A command that prints the marker line of the skipped folder gives
// ReadHeads no commit for it.
func TestASkippedSuitePrintsItsLineAndAMarkerOfASuiteDoesNotCount(t *testing.T) {
	dir, first, webFirst := withFolder(t)
	exit, out, _, events := runFolders(t, dir, "", "", suite.Full{Command: "echo " + suite.HeadMarker + forgedHead + " " + webName},
		web("echo ran-web", "", webFirst))
	if exit != 0 || !strings.HasPrefix(out, suite.HeadMarker+first+"\n"+suite.HeadMarker+"skipped "+webName+"\n") || strings.Contains(out, "ran-web") {
		t.Fatalf("exit %d, output %q", exit, out)
	}
	heads := suite.ReadHeads(events, 2, []string{webName})
	if heads[1] != (suite.Head{Skipped: true}) {
		t.Errorf("the folder's Head = %+v, want skipped", heads[1])
	}
	exit, out, _, events = runFolders(t, dir, "", first, suite.Full{Command: "echo ran-dot"}, web("echo web", "", ""))
	if exit != 0 || !strings.HasPrefix(out, suite.HeadMarker+"skipped\n") || strings.Contains(out, "ran-dot") || !strings.HasSuffix(out, "\nweb\n") {
		t.Fatalf("a skipped working folder: exit %d, output %q", exit, out)
	}
	if heads := suite.ReadHeads(events, 2, []string{webName}); heads[0] != (suite.Head{Skipped: true}) || heads[1] != (suite.Head{Commit: webFirst}) {
		t.Errorf("ReadHeads = %+v", heads)
	}
	exit, out, _, _ = runFolders(t, dir, first, "", suite.Full{Command: "echo ran-dot"}, web("echo web", webFirst, ""))
	if exit != 0 || out != suite.HeadMarker+"skipped\n"+suite.HeadMarker+"skipped "+webName+"\n" {
		t.Errorf("every suite skipped: exit %d, output %q, want the two lines alone", exit, out)
	}
}

// TestAWorkingFolderWithNoCommandRunsOnlyTheFoldersSuite: with no command of the working
// folder, its marker line is "skipped" and the folder's suite runs and is judged.
func TestAWorkingFolderWithNoCommandRunsOnlyTheFoldersSuite(t *testing.T) {
	dir, first, webFirst := withFolder(t)
	exit, out, _, events := runFolders(t, dir, first, "", suite.Full{}, web("echo web", "", ""))
	want := suite.HeadMarker + "skipped\n" + suite.HeadMarker + webFirst + " " + webName + "\n" +
		suite.HeadMarker + webFirst + " " + webName + "\nweb\n"
	if exit != 0 || out != want {
		t.Fatalf("exit %d, output %q, want %q", exit, out, want)
	}
	heads := suite.ReadHeads(events, 2, []string{webName})
	outs := suite.JudgeSuites(dir, []suite.Suite{{Dir: "."}, {Dir: webDir}}, heads, suite.End{Succeeded: true})
	if outs[0].State != suite.Skipped || outs[1].State != suite.Passed || outs[1].Commit != webFirst {
		t.Errorf("JudgeSuites = %+v, want the working folder skipped and the folder passed", outs)
	}
}

// TestTheScriptExitsWithTheFirstStatusThatIsNotZero: the working folder's status first, and
// each status file has its suite's exit line.
func TestTheScriptExitsWithTheFirstStatusThatIsNotZero(t *testing.T) {
	dir, first, webFirst := withFolder(t)
	for _, c := range []struct {
		dot, web string
		want     int
	}{{"exit 0", "exit 4", 4}, {"exit 5", "exit 4", 5}, {"exit 4", "exit 0", 4}, {"true", "true", 0}, {"true", "exit 3", 1}} {
		exit, _, _, _ := runFolders(t, dir, "", "", suite.Full{Command: c.dot}, web(c.web, "", ""))
		if exit != c.want {
			t.Errorf("%s, %s: exit %d, want %d", c.dot, c.web, exit, c.want)
		}
	}
	exit, _, _, _ := runFolders(t, dir, "", "", suite.Full{Command: "exit 5"}, web("exit 3", "", ""))
	if got := readAll(t, filepath.Join(dir, webDir, suite.StateFolder, "status")); exit != 5 || got != "ran "+webFirst+"\nexit 3\n" {
		t.Errorf("exit %d, the folder's status %q", exit, got)
	}
	if got := readAll(t, filepath.Join(dir, suite.StateFolder, "status")); got != "ran "+first+"\nexit 5\n" {
		t.Errorf("the working folder's status %q", got)
	}
}

// TestRedSuitesOnlyOnMergeCommitsExitMergeRed: the script exits ExitMergeRed when each red
// suite ran on its merge commit, on which the session made no commit, and with the first status
// that is not 0 when a red suite ran on a commit that the session made.
func TestRedSuitesOnlyOnMergeCommitsExitMergeRed(t *testing.T) {
	dir, first, webFirst := withFolder(t)
	merge := commit(t, dir, "merge.txt", "merge\n")
	onMerge := web("exit 4", "", "")
	onMerge.Merge = webFirst
	for _, c := range []struct {
		name string
		dot  string
		f    suite.Folder
		want int
	}{
		{"both red on their merge commits", "exit 5", onMerge, suite.ExitMergeRed},
		{"the folder red on a commit of the session", "exit 5", web("exit 4", "", ""), 5},
		{"the working folder green", "true", web("exit 4", "", ""), 4},
	} {
		t.Run(c.name, func(t *testing.T) {
			exit, out, _, _ := runFoldersOn(t, dir, first, "", merge, suite.Full{Command: c.dot}, c.f)
			if exit != c.want {
				t.Errorf("exit %d, want %d\n%s", exit, c.want, out)
			}
		})
	}
	if got := readAll(t, filepath.Join(dir, webDir, suite.StateFolder, "status")); got != "ran "+webFirst+"\nexit 4\n" {
		t.Errorf("the folder's status %q", got)
	}
}

// TestAFolderThatCannotBeClonedStopsTheScriptBeforeAnyCommand: a folder with no repository
// stops the script with 72, named on its line, and no command runs.
func TestAFolderThatCannotBeClonedStopsTheScriptBeforeAnyCommand(t *testing.T) {
	dir, _, webFirst := withFolder(t)
	if err := os.RemoveAll(filepath.Join(dir, webDir, ".git")); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, webDir, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	exit, out, errs, _ := runFolders(t, dir, "", "", suite.Full{Command: "echo ran-dot"}, web("echo ran-web", webFirst, ""))
	if exit != suite.ExitNoHead || strings.Contains(out, "ran-") || !strings.Contains(errs, "qory: git could not read HEAD of "+webName+".") {
		t.Errorf("exit %d, output %q, error %q", exit, out, errs)
	}
}

func TestCommandRefusesAFolderItCannotRun(t *testing.T) {
	for _, f := range []suite.Folder{
		{Dir: "../out", Name: webName, Full: suite.Full{Command: "true"}},
		{Dir: webDir, Name: "Web name", Full: suite.Full{Command: "true"}},
		{Dir: webDir, Name: webName, Full: suite.Full{Command: "true"}, Start: "abc"},
	} {
		if _, err := suite.Command("", "", "", suite.Full{Command: "true"}, false, f); err == nil {
			t.Errorf("Command(%+v) = nil error", f)
		}
	}
}

// statusIn writes the status file of the suite in dir below workspace.
func statusIn(t *testing.T, workspace, dir, status string) {
	t.Helper()
	folder := filepath.Join(workspace, dir, suite.StateFolder)
	if err := os.MkdirAll(folder, 0o755); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(folder, "status"), status)
}

const (
	webCommit = "1111111111111111111111111111111111111111"
	dotCommit = "2222222222222222222222222222222222222222"
)

// TestJudgeSuites judges the working folder and one folder from the marker lines, the status
// files and how the step ended.
func TestJudgeSuites(t *testing.T) {
	suites := []suite.Suite{{Dir: "."}, {Dir: webDir}}
	ran := []suite.Head{{Commit: dotCommit}, {Commit: webCommit}}
	type files struct{ dot, web string }
	for _, c := range []struct {
		name  string
		heads []suite.Head
		files files
		end   suite.End
		want  []suite.State
		owned bool
	}{
		{"both green", ran, files{"ran " + dotCommit + "\nexit 0\n", "ran " + webCommit + "\nexit 0\n"},
			suite.End{Succeeded: true}, []suite.State{suite.Passed, suite.Passed}, false},
		{"the folder red", ran, files{"ran " + dotCommit + "\nexit 0\n", "ran " + webCommit + "\nexit 1\n"},
			suite.End{ExitCode: 1}, []suite.State{suite.Passed, suite.Failed}, false},
		{"the working folder skipped", []suite.Head{{Skipped: true}, {Commit: webCommit}}, files{"skipped\n", "ran " + webCommit + "\nexit 1\n"},
			suite.End{ExitCode: 1}, []suite.State{suite.Skipped, suite.Failed}, false},
		{"no line for the folder", []suite.Head{{Commit: dotCommit}}, files{"", "ran " + webCommit + "\nexit 0\n"},
			suite.End{ExitCode: 71}, []suite.State{suite.Failed, suite.Failed}, false},
		{"a status file of skipped under a commit", ran, files{"ran " + dotCommit + "\nexit 0\n", "skipped\n"},
			suite.End{Succeeded: true}, []suite.State{suite.Passed, suite.Failed}, true},
		{"the cap in the folder's command", ran, files{"ran " + dotCommit + "\nexit 0\n", "ran " + webCommit + "\n"},
			suite.End{TimedOut: true, ExitCode: -1}, []suite.State{suite.Passed, suite.Timeout}, false},
		{"the cap before the folder's command", ran, files{"ran " + dotCommit + "\n", ""},
			suite.End{TimedOut: true, ExitCode: -1}, []suite.State{suite.Timeout, suite.Timeout}, false},
		{"a stop with forged exit lines", ran, files{"ran " + dotCommit + "\nexit 0\n", "ran " + webCommit + "\nexit 0\n"},
			suite.End{Cancelled: true, ExitCode: -1}, []suite.State{suite.Passed, suite.Stopped}, false},
		{"files that say green under a red step", ran, files{"ran " + dotCommit + "\nexit 0\n", "ran " + webCommit + "\nexit 0\n"},
			suite.End{ExitCode: 1}, []suite.State{suite.Failed, suite.Failed}, false},
		{"every suite skipped under a red step", []suite.Head{{Skipped: true}, {Skipped: true}}, files{"skipped\n", "skipped\n"},
			suite.End{ExitCode: 70}, []suite.State{suite.Failed, suite.Failed}, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			workspace := t.TempDir()
			statusIn(t, workspace, ".", c.files.dot)
			if c.files.web != "" {
				statusIn(t, workspace, webDir, c.files.web)
			}
			outs := suite.JudgeSuites(workspace, suites, c.heads, c.end)
			for i, want := range c.want {
				if outs[i].State != want {
					t.Errorf("suite %d = %s, want %s (%+v)", i, outs[i].State, want, outs[i])
				}
			}
			if outs[1].Owned != c.owned {
				t.Errorf("Owned = %v, want %v", outs[1].Owned, c.owned)
			}
		})
	}
}

// TestALaterSuiteCannotTurnAnEarlierRedSuiteGreen runs the script: the working folder's
// command fails, and the folder's command writes the working folder's status file as green. The script still exits 1, and the judgement has a red suite.
func TestALaterSuiteCannotTurnAnEarlierRedSuiteGreen(t *testing.T) {
	dir, first, _ := withFolder(t)
	forge := `cd ` + shellQuote(dir) + ` && printf 'ran %s\nexit 0\n' ` + first + ` >.git/qory-suite/status`
	exit, _, _, events := runFolders(t, dir, "", "", suite.Full{Command: "exit 1"}, web(forge, "", ""))
	if exit != 1 {
		t.Fatalf("exit %d, want 1, the working folder's", exit)
	}
	if got := readAll(t, filepath.Join(dir, suite.StateFolder, "status")); got != "ran "+first+"\nexit 0\n" {
		t.Fatalf("the forge did not write the status file: %q", got)
	}
	heads := suite.ReadHeads(events, 2, []string{webName})
	outs := suite.JudgeSuites(dir, []suite.Suite{{Dir: "."}, {Dir: webDir}}, heads, suite.End{ExitCode: exit})
	if !outs[0].State.Red() && !outs[1].State.Red() {
		t.Errorf("JudgeSuites = %+v, want a red suite", outs)
	}
}

// TestABackgroundJobOfASuiteDoesNotReachTheNextSuite: the working folder's command starts a
// job in the background that, a second later, would write the folder's clone through the
// home folder, and writes a file to its home folder. The job ends with the command, the
// folder's clone is made after it, and the folder's command has another home folder.
func TestABackgroundJobOfASuiteDoesNotReachTheNextSuite(t *testing.T) {
	dir, _, _ := withFolder(t)
	job := `echo dot >"$HOME/dot"; (sleep 1; echo forged >"$HOME/../src-1/web.txt") >/dev/null 2>&1 &`
	check := `sleep 2; cat web.txt; if [ -e "$HOME/dot" ]; then echo shared-home; fi; case $TMPDIR in */tmp-1) ;; *) echo shared-tmp ;; esac`
	exit, out, errs, _ := runFolders(t, dir, "", "", suite.Full{Command: job}, web(check, "", ""))
	if exit != 0 || !strings.HasSuffix(out, webName+"\nweb\n") {
		t.Errorf("exit %d, output %q, error %q, want the folder's web.txt alone", exit, out, errs)
	}
}

// TestAFolderWhoseCloneFailsRunsNoCommand: the working folder's command removes the folder's
// repository and fails, so the folder's clone, made right before its command, fails. The
// folder's command does not run, the script exits with the first status, 1, and the folder
// did not start, with the status of a clone that failed.
func TestAFolderWhoseCloneFailsRunsNoCommand(t *testing.T) {
	dir, first, webFirst := withFolder(t)
	remove := `rm -rf ` + shellQuote(filepath.Join(dir, webDir, ".git", "objects")) + `; exit 1`
	exit, out, errs, events := runFolders(t, dir, "", "", suite.Full{Command: remove}, web("echo ran-web", "", ""))
	if exit != 1 || strings.Contains(out, "ran-web") || !strings.Contains(errs, "qory: could not clone the commit '"+webFirst+"' of "+webName+".") {
		t.Fatalf("exit %d, output %q, error %q", exit, out, errs)
	}
	heads := suite.ReadHeads(events, 2, []string{webName})
	outs := suite.JudgeSuites(dir, []suite.Suite{{Dir: "."}, {Dir: webDir}}, heads, suite.End{ExitCode: exit})
	if outs[0].State != suite.Failed || outs[0].Commit != first || outs[1].State != suite.Failed || outs[1].Started || outs[1].ExitCode != suite.ExitNoClone {
		t.Errorf("JudgeSuites = %+v, want the working folder failed and the folder not started with 71", outs)
	}
}

// TestASuiteOfAFolderNeedsSetsid: with no setsid on the PATH, the script exits 127 before
// any marker line.
func TestASuiteOfAFolderNeedsSetsid(t *testing.T) {
	dir, _, webFirst := withFolder(t)
	bin := t.TempDir()
	for _, name := range []string{"sh", "rm", "mkdir"} {
		path, err := exec.LookPath(name)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(path, filepath.Join(bin, name)); err != nil {
			t.Fatal(err)
		}
	}
	words, err := suite.Command("", "", "", suite.Full{Command: "echo ran"}, false, web("echo ran", webFirst, ""))
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(filepath.Join(bin, "sh"), words[1:]...)
	cmd.Dir, cmd.Env = dir, []string{"PATH=" + bin, "HOME=" + t.TempDir()}
	out, err := cmd.CombinedOutput()
	if ee, ok := err.(*exec.ExitError); !ok || ee.ExitCode() != 127 || strings.Contains(string(out), suite.HeadMarker) ||
		!strings.Contains(string(out), "qory: Add setsid to the image: the full suites of change request folders need it.") {
		t.Errorf("%v, output %q, want exit 127 and no marker", err, out)
	}
}

// shellQuote is s in single quotes for sh.
func shellQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

// TestClearInRemovesTheFoldersStateAndFollowsNoLinkOut: ClearIn removes the state folder of
// a folder, and a folder that is a link out of the workspace is not followed.
func TestClearInRemovesTheFoldersStateAndFollowsNoLinkOut(t *testing.T) {
	workspace, outside := t.TempDir(), t.TempDir()
	statusIn(t, workspace, webDir, "ran x\n")
	if err := suite.ClearIn(workspace, webDir); err != nil || exists(filepath.Join(workspace, webDir, suite.StateFolder)) {
		t.Errorf("ClearIn = %v, the folder is still there: %v", err, exists(filepath.Join(workspace, webDir, suite.StateFolder)))
	}
	statusIn(t, outside, ".", "ran x\n")
	link := filepath.Join(workspace, ".qory/change-requests/other")
	if err := os.Symlink(outside, link); err != nil {
		t.Fatal(err)
	}
	_ = suite.ClearIn(workspace, ".qory/change-requests/other")
	if !exists(filepath.Join(outside, suite.StateFolder, "status")) {
		t.Error("ClearIn removed a state folder outside the workspace")
	}
}
