package cmd

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/qoryai/forager/event"
	"github.com/qoryai/forager/session"
	"github.com/qoryai/forager/wall"
	"github.com/qoryai/integrations/contracts"

	"github.com/qoryai/qory/internal/config"
	"github.com/qoryai/qory/internal/preparation"
	"github.com/qoryai/qory/internal/reviewcopy"
	"github.com/qoryai/qory/internal/runapi"
	"github.com/qoryai/qory/internal/suite"
)

// webEntry is the name of the change request folder of these tests, webFolder its folder,
// and webSHA the commit its suite runs on.
const (
	webEntry  = "example-web-1a2b3c4d"
	webFolder = ".qory/change-requests/" + webEntry
	webSHA    = "fedcba9876543210fedcba9876543210fedcba98"
)

// withWeb adds the suite of webFolder to h.
func withWeb(h helperRun) *folderRun {
	f := &folderRun{name: webEntry, dir: webFolder, full: suite.Full{Command: "npm test"}}
	h.folders = append(h.folders, f)
	return f
}

// stateIn writes the status file of the suite in dir of h's workspace.
func stateIn(t *testing.T, h helperRun, dir, status string) {
	t.Helper()
	folder := filepath.Join(h.workspace, filepath.FromSlash(dir), suite.StateFolder)
	if err := os.MkdirAll(folder, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(folder, "status"), []byte(status), 0o644); err != nil {
		t.Fatal(err)
	}
}

// markers writes the events of after step 2 whose first lines of output are the marker lines
// of the working folder, dot, and of the folder, web: a commit or "skipped".
func markers(t *testing.T, h helperRun, dot, web string) {
	t.Helper()
	writeEvents(t, h.runDir, afterStarted(1, 2),
		outputLine(2, suite.HeadMarker+dot+"\n"+suite.HeadMarker+web+" "+webEntry+"\n"),
		outputLine(3, suite.HeadMarker+dot+"\ndot output\n"),
		outputLine(4, suite.HeadMarker+web+" "+webEntry+"\nweb output\n"))
}

// redStep is the end of an after step whose script exited 1.
var redStep = &session.AfterResult{Step: 2, State: event.StateFailed, ExitCode: 1}

// TestAMergeRedStepKeepsTheFolderSuiteRed: an after step that Forager ended succeeded on
// suite.ExitMergeRed is red, so the folder's suite keeps the status of its exit line and
// stays red, and the working folder's green suite is in doubt.
func TestAMergeRedStepKeepsTheFolderSuiteRed(t *testing.T) {
	h := newHelper(t)
	withWeb(h)
	h.merge = suiteSHA
	markers(t, h, suiteSHA, webSHA)
	stateIn(t, h, ".", "ran "+suiteSHA+"\nexit 0\n")
	stateIn(t, h, webFolder, "ran "+webSHA+"\nexit 1\n")
	end := &session.AfterResult{Step: 2, State: event.StateSucceeded, ExitCode: suite.ExitMergeRed}
	if got, err := h.after(end, succeeded); err != nil || got != succeeded {
		t.Fatalf("outcome %+v, error %v", got, err)
	}
	if f := h.folders[0].record; f == nil || f.outcome.State != suite.Failed || f.outcome.ExitCode != 1 {
		t.Errorf("the folder's record %+v, want failed with status 1", f)
	}
	if h.record == nil || h.record.outcome.State != suite.Passed || !h.record.doubt {
		t.Errorf("the working folder's record %+v, want passed in doubt", h.record)
	}
}

// TestTheMergeLineNeedsEverySuiteOnItsMergeCommit: the working folder's suite passed on its
// merge commit. With the folder's suite red on its own merge commit, the line says some
// failed; with the folder's suite on a commit of the session, the line is the ended line.
func TestTheMergeLineNeedsEverySuiteOnItsMergeCommit(t *testing.T) {
	for _, c := range []struct {
		name, merge, want string
	}{
		{"the folder on its merge commit", webSHA, fmt.Sprintf(textSuiteMergeRed, "main")},
		{"the folder on a commit of the session", "", "the full suite passed on 0123456789ab"},
	} {
		t.Run(c.name, func(t *testing.T) {
			h := newHelper(t)
			f := withWeb(h)
			h.merge, h.base, f.merge = suiteSHA, "main", c.merge
			markers(t, h, suiteSHA, webSHA)
			stateIn(t, h, ".", "ran "+suiteSHA+"\nexit 0\n")
			stateIn(t, h, webFolder, "ran "+webSHA+"\nexit 1\n")
			if _, err := h.after(redStep, succeeded); err != nil {
				t.Fatal(err)
			}
			if !slices.Contains(*h.said, c.want) {
				t.Errorf("lines %q, want %q", *h.said, c.want)
			}
		})
	}
}

// TestARedFolderSuiteAddsAPointThatNamesTheFolder: with the working folder's suite green and
// the folder's red, qory posts changes-requested with the folder's point; with both red, the
// verdict has both points.
func TestARedFolderSuiteAddsAPointThatNamesTheFolder(t *testing.T) {
	h := newHelper(t)
	withWeb(h)
	markers(t, h, suiteSHA, webSHA)
	stateIn(t, h, ".", "ran "+suiteSHA+"\nexit 0\n")
	stateIn(t, h, webFolder, "ran "+webSHA+"\nexit 1\n")
	if got, err := h.after(redStep, succeeded); err != nil || got != succeeded {
		t.Fatalf("outcome %+v, error %v", got, err)
	}
	want := `{"verdict":"changes-requested","points":[{"text":"The full suite of ` + webEntry + ` failed: its command exited with status 1.","action":"run_again"}]}`
	if got := h.api.verdicts(); len(got) != 1 || got[0] != want {
		t.Errorf("posted %q, want %s", got, want)
	}
	lines := strings.Join(*h.said, "\n")
	if !strings.Contains(lines, "the full suite passed on 0123456789ab") ||
		!strings.Contains(lines, "the full suite of "+webEntry+" failed on fedcba987654") || strings.Contains(lines, textSuiteGreen) {
		t.Errorf("lines %q", *h.said)
	}
	if h.record == nil || h.record.outcome.State != suite.Passed || h.folders[0].record == nil || h.folders[0].record.outcome.State != suite.Failed ||
		!strings.HasSuffix(h.folders[0].record.path, "suite-0-"+webEntry+".json") || h.folders[0].record.head != webSHA {
		t.Errorf("records %+v, %+v", h.record, h.folders[0].record)
	}
	data, err := os.ReadFile(h.folders[0].record.path)
	var result suite.Result
	if err == nil {
		err = json.Unmarshal(data, &result)
	}
	if err != nil || !strings.Contains(result.OutputTail, "web output") || strings.Contains(result.OutputTail, "dot output") {
		t.Errorf("the folder's result file %+v, %v", result, err)
	}

	h = newHelper(t)
	withWeb(h)
	markers(t, h, suiteSHA, webSHA)
	stateIn(t, h, ".", "ran "+suiteSHA+"\nexit 1\n")
	stateIn(t, h, webFolder, "ran "+webSHA+"\nexit 1\n")
	if _, err := h.after(redStep, succeeded); err != nil {
		t.Fatal(err)
	}
	want = `{"verdict":"changes-requested","points":[{"text":"The full suite failed: its command exited with status 1.","action":"run_again"},` +
		`{"text":"The full suite of ` + webEntry + ` failed: its command exited with status 1.","action":"run_again"}]}`
	if got := h.api.verdicts(); len(got) != 1 || got[0] != want {
		t.Errorf("both red: posted %q, want %s", got, want)
	}
}

// TestAFolderSuiteAfterASkippedWorkingFolderPostsTheFoldersPoint: a session that skipped the
// working folder's suite and ran a red folder's posts the folder's point, and the working
// folder has no new record.
func TestAFolderSuiteAfterASkippedWorkingFolderPostsTheFoldersPoint(t *testing.T) {
	h := newHelper(t)
	withWeb(h)
	h.last = &suiteRecord{path: "/x/suite-1.json", head: suiteSHA, outcome: suite.Outcome{State: suite.Passed, Started: true}}
	markers(t, h, "skipped", webSHA)
	stateIn(t, h, ".", "skipped\n")
	stateIn(t, h, webFolder, "ran "+webSHA+"\nexit 1\n")
	if _, err := h.after(redStep, succeeded); err != nil {
		t.Fatal(err)
	}
	want := `{"verdict":"changes-requested","points":[{"text":"The full suite of ` + webEntry + ` failed: its command exited with status 1.","action":"run_again"}]}`
	if got := h.api.verdicts(); len(got) != 1 || got[0] != want {
		t.Errorf("posted %q, want %s", got, want)
	}
	if h.record != nil {
		t.Errorf("the working folder has the record %+v, want none", h.record)
	}
}

// TestAFolderSuiteAtTheLimitIsATimeout: the folder's command that the limit cut gets the point
// of a timeout with the step's limit, and the working folder's, which ended, passes.
func TestAFolderSuiteAtTheLimitIsATimeout(t *testing.T) {
	h := newHelper(t)
	h.minutes = 14
	withWeb(h)
	markers(t, h, suiteSHA, webSHA)
	stateIn(t, h, ".", "ran "+suiteSHA+"\nexit 0\n")
	stateIn(t, h, webFolder, "ran "+webSHA+"\n")
	end := &session.AfterResult{Step: 2, State: event.StateFailed, Reason: event.ReasonTimeout, ExitCode: -1}
	if _, err := h.after(end, succeeded); err != nil {
		t.Fatal(err)
	}
	want := `{"verdict":"changes-requested","points":[{"text":"The full suite of ` + webEntry + ` did not finish: the after step reached its limit of 14 minutes.","action":"run_again"}]}`
	if got := h.api.verdicts(); len(got) != 1 || got[0] != want {
		t.Errorf("posted %q, want %s", got, want)
	}
}

// TestEveryFoldersStateIsRemovedAfterTheStep: the state folder of each suite is gone after
// the after step, whatever its end.
func TestEveryFoldersStateIsRemovedAfterTheStep(t *testing.T) {
	h := newHelper(t)
	withWeb(h)
	markers(t, h, suiteSHA, webSHA)
	stateIn(t, h, ".", "ran "+suiteSHA+"\nexit 0\n")
	stateIn(t, h, webFolder, "ran "+webSHA+"\nexit 0\n")
	if _, err := h.after(&session.AfterResult{Step: 2, State: event.StateSucceeded}, succeeded); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{".", webFolder} {
		if _, err := os.Lstat(filepath.Join(h.workspace, filepath.FromSlash(dir), suite.StateFolder)); err == nil {
			t.Errorf("the state folder of %s is still there", dir)
		}
	}
	if got := h.api.verdicts(); len(got) != 0 || !slicesContain(*h.said, textSuiteGreen) {
		t.Errorf("posted %q, lines %q, want no verdict and the green line", got, *h.said)
	}
}

func slicesContain(lines []string, want string) bool {
	for _, l := range lines {
		if l == want {
			return true
		}
	}
	return false
}

// TestALaterSuiteCannotTurnAnEarlierRedOneGreenAcrossSessions: in a step that exited 1, the
// working folder's files say red, and the folder's say green, which its code could have
// written. The working folder is red, and the folder's green record is no tested commit:
// the next session runs the folder's suite again.
func TestALaterSuiteCannotTurnAnEarlierRedOneGreenAcrossSessions(t *testing.T) {
	h := newHelper(t)
	withWeb(h)
	markers(t, h, suiteSHA, webSHA)
	stateIn(t, h, ".", "ran "+suiteSHA+"\nexit 1\n")
	stateIn(t, h, webFolder, "ran "+webSHA+"\nexit 0\n")
	if _, err := h.after(redStep, succeeded); err != nil {
		t.Fatal(err)
	}
	kept := h.kept(context.Background(), nil)
	web := kept.folder(webEntry)
	if kept.outcome.State != suite.Failed || web == nil || web.outcome.State != suite.Passed || !web.doubt || testedCommit(web) != "" {
		t.Fatalf("kept %+v, the folder's %+v, want a red working folder and a folder with no tested commit", kept, web)
	}
	if testedCommit(kept) != suiteSHA {
		t.Errorf("the working folder's tested commit %q, want %s", testedCommit(kept), suiteSHA)
	}
	// The forged green moves no red: a step that exited 1 with every file green is red.
	h = newHelper(t)
	withWeb(h)
	markers(t, h, suiteSHA, webSHA)
	stateIn(t, h, ".", "ran "+suiteSHA+"\nexit 0\n")
	stateIn(t, h, webFolder, "ran "+webSHA+"\nexit 0\n")
	if _, err := h.after(redStep, succeeded); err != nil {
		t.Fatal(err)
	}
	if got := h.api.verdicts(); len(got) != 1 || !strings.Contains(got[0], "changes-requested") {
		t.Errorf("posted %q, want changes-requested", got)
	}
}

// folderRepo makes dir below workspace a repository with one commit, and returns the commit.
func folderRepo(t *testing.T, workspace, dir string) string {
	t.Helper()
	folder := filepath.Join(workspace, filepath.FromSlash(dir))
	if err := os.MkdirAll(folder, 0o755); err != nil {
		t.Fatal(err)
	}
	var head string
	for _, args := range [][]string{{"init", "--quiet"}, {"-c", "user.name=T", "-c", "user.email=t@example.com", "commit", "--quiet", "--allow-empty", "-m", "first"}, {"rev-parse", "HEAD"}} {
		cmd := exec.Command("git", args...)
		cmd.Dir, cmd.Env = folder, append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		head = strings.TrimSpace(string(out))
	}
	return head
}

// TestOpenSuitesRunsTheSuiteOfEachFolderWithATest: a folder whose commands set a test runs
// after the working folder's, with its install before it and its tested commit from the
// record before; a folder with no test runs none; a folder with no .git folder is the folder's
// fault; the step's limit is the suite's limit for each suite that runs.
func TestOpenSuitesRunsTheSuiteOfEachFolderWithATest(t *testing.T) {
	const api, bare = "example-api-0a0b0c0d", "example-bare-2c2c2c2c"
	dir := workspaceRepo(t)
	webStart := folderRepo(t, dir, webFolder)
	folderRepo(t, dir, ".qory/change-requests/"+api)
	if err := os.MkdirAll(filepath.Join(dir, ".qory/change-requests", bare), 0o755); err != nil {
		t.Fatal(err)
	}
	folders := map[string]config.Commands{
		webEntry: {Install: "npm ci", Test: "npm test"},
		api:      {Install: "make deps"},
		bare:     {Test: "make"},
	}
	branch := &preparation.WorkBranch{Repositories: []preparation.WorkRepository{{Dir: "."}}}
	for _, name := range []string{webEntry, api, bare} {
		branch.Repositories = append(branch.Repositories, preparation.WorkRepository{Dir: ".qory/change-requests/" + name, Listed: true, Name: name})
	}
	for _, c := range []struct {
		name   string
		last   *suiteRecord
		tested string
	}{
		{"a record of the folder", &suiteRecord{folders: map[string]*suiteRecord{webEntry: {path: "/x/s.json", head: webSHA}}}, webSHA},
		{"a record in doubt", &suiteRecord{folders: map[string]*suiteRecord{webEntry: {path: "/x/s.json", head: webSHA, doubt: true}}}, ""},
		{"no record", nil, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			spec := &runSpec{}
			spec.Dir = dir
			var said []string
			r := openSuites(context.Background(), suiteSetup{
				commands: config.Commands{Test: "make test"}, folderCommands: folders, branch: branch, last: c.last,
				run: apiRun{api: newFakeAPI(t), dir: t.TempDir()}, spec: spec, runID: "r1", walled: true, fullSuite: true,
				said: func(l string) { said = append(said, l) },
			})
			if r == nil || r.fault != nil || len(said) != 0 {
				t.Fatalf("suite %+v, lines %q", r, said)
			}
			want := []string{webFolder, webEntry, "npm ci && npm test", webStart, c.tested, ""}
			if len(spec.After) != 16 || spec.After[4] != "make test" || !reflect.DeepEqual(spec.After[10:], want) {
				t.Errorf("After %q, want the folder's words %q", spec.After, want)
			}
			if spec.AfterTimeout != 120*time.Minute || r.minutes != 120 {
				t.Errorf("AfterTimeout %v, minutes %d, want two suites of 60 minutes", spec.AfterTimeout, r.minutes)
			}
			var names []string
			for _, f := range r.folders {
				names = append(names, f.name)
			}
			if !reflect.DeepEqual(names, []string{webEntry, bare}) || r.folders[0].fault != nil {
				t.Fatalf("folders %q", names)
			}
			if p := r.folders[1].fault.point; p.Text != "The full suite of "+bare+" did not start: its folder has no .git folder." {
				t.Errorf("the folder with no .git folder: %+v", p)
			}
		})
	}
}

// TestAFolderFaultIsARedFolderSuite: the fault of a folder with no .git folder is a point of the
// verdict and a record that did not start, while the working folder's suite runs alone.
func TestAFolderFaultIsARedFolderSuite(t *testing.T) {
	h := newHelper(t)
	f := withWeb(h)
	f.fault = noGitFolderFault(webEntry)
	writeEvents(t, h.runDir, afterStarted(1, 2), headLine(2, suiteSHA))
	h.state(t, "ran "+suiteSHA)
	if _, err := h.after(&session.AfterResult{Step: 2, State: event.StateSucceeded}, succeeded); err != nil {
		t.Fatal(err)
	}
	want := `{"verdict":"escalate","points":[{"text":"The full suite of ` + webEntry + ` did not start: its folder has no .git folder.","action":"run_again"}]}`
	if got := h.api.verdicts(); len(got) != 1 || got[0] != want {
		t.Errorf("posted %q, want %s", got, want)
	}
	if f.record == nil || !f.faulted || f.record.outcome.State != suite.Failed {
		t.Errorf("the folder's record %+v", f.record)
	}
}

// TestTheFindingOfTheSuiteIsOneForEveryFolder: the findings get one ending of all suites: red
// when one is red, also a skipped one whose record before is red, with each red point in the
// problem; passed when none is red.
func TestTheFindingOfTheSuiteIsOneForEveryFolder(t *testing.T) {
	const dotPoint, webPoint = "The full suite failed: its command exited with status 1.", "The full suite of " + webEntry + " failed: its command exited with status 1."
	red := &suiteRecord{outcome: suite.Outcome{State: suite.Failed}, point: webPoint}
	for _, c := range []struct {
		name     string
		dot, web suite.State
		last     *suiteRecord
		want     suiteEnding
	}{
		{"the folder red", suite.Passed, suite.Failed, nil, suiteEnding{State: suite.Failed, Point: webPoint, Problem: webPoint}},
		{"both red", suite.Failed, suite.Failed, nil, suiteEnding{State: suite.Failed, Point: dotPoint, Problem: dotPoint + " " + webPoint}},
		{"the folder skipped on a red record", suite.Passed, suite.Skipped, &suiteRecord{folders: map[string]*suiteRecord{webEntry: red}},
			suiteEnding{State: suite.Failed, Point: webPoint, Problem: webPoint}},
		{"both green", suite.Passed, suite.Passed, nil, suiteEnding{State: suite.Passed}},
		{"both skipped", suite.Skipped, suite.Skipped, nil, suiteEnding{State: suite.Skipped}},
	} {
		t.Run(c.name, func(t *testing.T) {
			h := newHelper(t)
			f := withWeb(h)
			h.last = c.last
			f.got = suite.Outcome{State: c.web, Started: c.web != suite.Skipped}
			if c.web.Red() {
				f.point = webPoint
			}
			var point *runapi.Point
			if c.dot.Red() {
				point = &runapi.Point{Text: dotPoint}
			}
			got := h.endingAll(nil, suite.Outcome{State: c.dot, Started: true}, point, nil)
			if got != c.want {
				t.Errorf("ending %+v, want %+v", got, c.want)
			}
		})
	}
	events, err := where{ledgerTarget, "build"}.suiteEvents(&refs{}, suiteEnding{State: suite.Failed, Point: dotPoint, Problem: dotPoint + " " + webPoint}, contracts.Findings{})
	if err != nil || len(events) != 1 || events[0].Point != dotPoint || events[0].Problem != dotPoint+" "+webPoint {
		t.Errorf("events %+v, %v", events, err)
	}
}

// TestTheFoldersPointsTakeTheRoomThatIsLeft: the folders' points follow the others up to 20
// points, and the rest are left out.
func TestTheFoldersPointsTakeTheRoomThatIsLeft(t *testing.T) {
	var agent []string
	for i := 1; i <= 18; i++ {
		agent = append(agent, fmt.Sprintf(`{"text":"Point %d.","action":"run_again"}`, i))
	}
	h := newHelper(t)
	h.api.add(fakeVersion{artifact: "verdict", name: "main", number: 1, runID: "r1", file: "verdict.json",
		content: `{"verdict":"escalate","points":[` + strings.Join(agent, ",") + `]}`})
	h.extra = []runapi.Point{{Text: "Web one.", Action: "run_again"}, {Text: "Web two.", Action: "run_again"}}
	if _, err := h.post(context.Background(), runapi.Point{Text: "Dot.", Action: "run_again"}, kindRed, 1); err != nil {
		t.Fatal(err)
	}
	got := h.api.verdicts()
	if len(got) != 1 {
		t.Fatalf("posted %q", got)
	}
	var v struct{ Points []runapi.Point }
	if err := json.Unmarshal([]byte(got[0]), &v); err != nil || len(v.Points) != 20 || v.Points[18].Text != "Dot." || v.Points[19].Text != "Web one." {
		t.Errorf("points %+v, %v, want 20 that end with the working folder's and the first folder's", v.Points, err)
	}
}

// TestTheTextsOfAFoldersSuiteNameTheFolder: each point, fix and line of a folder's suite is a
// text for folders that names the folder.
func TestTheTextsOfAFoldersSuiteNameTheFolder(t *testing.T) {
	const n = "web-1"
	w := suiteText{name: n, folders: true}
	ran := suite.Outcome{State: suite.Failed, Started: true, Commit: webSHA}
	cases := []struct{ got, want string }{
		{suitePointIn(ran, suite.Refused{Local: true, Denied: 1, Hosts: []string{"a.example"}}, 60, w).Text, "Allow a.example in the run's policy, or change the suite of web-1: it failed after the refusal."},
		{suitePointIn(ran, suite.Refused{Local: true}, 60, w).Text, "The full suite of web-1 failed: its command exited with status 0."},
		{suitePointIn(suite.Outcome{State: suite.Timeout, Started: true}, suite.Refused{Local: true}, 120, w).Text, "The full suite of web-1 did not finish: the after step reached its limit of 120 minutes."},
		{notStartedLineIn(suite.ExitNoClone, w), "The full suite of web-1 did not start: git could not clone its commit."},
		{notStartedLineIn(suite.ExitNoState, suiteText{folders: true, at: n}), "The full suite did not start: the script could not make a folder it needs in web-1."},
		{notStartedLineIn(suite.ExitNoHead, suiteText{folders: true, at: n}), "The full suite did not start: git could not read HEAD of web-1."},
		{notStartedLineIn(127, w), "The full suite of web-1 did not start: the image may lack sh, git or setsid (exit 127)."},
		{notStartedLineIn(127, suiteText{folders: true}), "The full suite did not start: the image may lack sh, git or setsid (exit 127)."},
		{notStartedLineIn(127, suiteText{}), "The full suite did not start: the image may lack sh or git (exit 127)."},
		{endedLineIn(suite.Outcome{State: suite.Failed, Commit: webSHA}, n), "the full suite of web-1 failed on fedcba987654"},
	}
	for _, c := range cases {
		if c.got != c.want {
			t.Errorf("got %q, want %q", c.got, c.want)
		}
	}
}

// TestTheReviewReadsTheSuiteOfEachFolderWithATest: a folder whose commands set a test gets its
// suite result as suite_result of its entry; one whose suite ran on another commit stops the
// review, with the folder on line 2, and one with no suite result stops it, unless the commit
// is the one the session started at there; one with no test has no suite_result, and with commits
// gets the line that it has no test command. A folder with a test and no suite result, as in
// a run whose documents turn the suite off, gets no such line.
func TestTheReviewReadsTheSuiteOfEachFolderWithATest(t *testing.T) {
	under := t.TempDir()
	file := filepath.Join(under, "suite-1-"+webEntry+".json")
	if err := os.WriteFile(file, []byte(`{"exit":0}`), 0o600); err != nil {
		t.Fatal(err)
	}
	ran := &suiteRecord{path: file, head: webSHA, outcome: suite.Outcome{State: suite.Passed, Started: true}}
	last := &suiteRecord{folders: map[string]*suiteRecord{webEntry: ran}}
	listed := []listedReview{{name: webEntry, dir: webFolder, commit: webSHA, base: suiteSHA}, {name: "example-api-0a0b0c0d", commit: webSHA, base: suiteSHA}}
	if err := listedSuites(context.Background(), listed, last, nil); err != nil || listed[0].suiteFile != file || listed[1].suiteFile != "" {
		t.Fatalf("listedSuites = %v, files %q, %q", err, listed[0].suiteFile, listed[1].suiteFile)
	}
	other := []listedReview{{name: webEntry, commit: strings.Repeat("c", 40)}}
	if err := listedSuites(context.Background(), other, last, nil); !hasStop(err, "The last suite ran on another commit than the pushed one, so the review did not start") ||
		!strings.Contains(err.Error(), "\n  The folder is "+webEntry+". The review reads ") {
		t.Errorf("a suite of another commit: %v", err)
	}
	none := &suiteRecord{folders: map[string]*suiteRecord{webEntry: nil}}
	if err := listedSuites(context.Background(), []listedReview{{name: webEntry, commit: webSHA}}, none, nil); !hasStop(err, "The run has no suite result for the pushed commit") {
		t.Errorf("a section with no record: %v", err)
	}
	unchanged := []listedReview{{name: webEntry, commit: webSHA}}
	if err := listedSuites(context.Background(), unchanged, none, map[string]string{webEntry: webSHA}); err != nil || unchanged[0].suiteFile != "" {
		t.Errorf("a folder in which the session made no commit = %v, file %q", err, unchanged[0].suiteFile)
	}

	var out bytes.Buffer
	p := &reviewJoinPlan{}
	listed[1].noTest = true
	p.sayNoSuite(&out, listed[1])
	p.sayNoSuite(&out, listed[0])
	p.sayNoSuite(&out, listedReview{name: "example-api-0a0b0c0d", commit: webSHA, base: webSHA, noTest: true})
	p.sayNoSuite(&out, listedReview{name: "example-web-0a0b0c0d", commit: webSHA, base: suiteSHA})
	(&reviewJoinPlan{verify: true}).sayNoSuite(&out, listed[1])
	if want := "example-api-0a0b0c0d has no test command in qory.yaml.\n"; out.String() != want {
		t.Errorf("lines %q, want %q", out.String(), want)
	}

	copied, err := reviewcopy.New(filepath.Join(under, "review-copy-2-cr-"+webEntry))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(copied.Diff(), []byte("diff\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	listed[0].copy = copied
	inputs := filepath.Join(under, "in")
	if err := os.Mkdir(inputs, 0o755); err != nil {
		t.Fatal(err)
	}
	r, err := (&reviewJoinPlan{listed: listed[:1]}).withListed(reviewSessionInputs{}, nil, inputs)
	result := filepath.Join(inputs, "suite-result-"+webEntry+".json")
	if err != nil || len(r.ReviewSession.Repositories) != 1 || r.ReviewSession.Repositories[0].SuiteResult != result {
		t.Fatalf("the repositories %+v, %v", r.ReviewSession.Repositories, err)
	}
	if info, err := os.Stat(result); err != nil || info.Mode().Perm() != 0o444 {
		t.Errorf("the copy of the suite result: %v, %v", info, err)
	}
	if body, _ := json.Marshal(r.ReviewSession.Repositories[0]); !strings.Contains(string(body), `"suite_result":"`+result+`"`) {
		t.Errorf("the entry %s", body)
	}
	bad := r.ReviewSession.Repositories[0]
	bad.SuiteResult = "suite-result.json"
	if err := bad.check(); err == nil {
		t.Error("check takes a suite_result that is not absolute")
	}
	bad.SuiteResult = ""
	if err := bad.check(); err != nil {
		t.Errorf("check refuses an entry with no suite_result: %v", err)
	}
}

// TestTheReviewJoinStopsOnAFoldersSuiteOfAnotherCommit: the plan of a review join reads the
// suite of each folder with a test, and stops before any folder is made when that suite
// ran on another commit than the folder's pushed one.
func TestTheReviewJoinStopsOnAFoldersSuiteOfAnotherCommit(t *testing.T) {
	cwd := t.TempDir()
	for _, dir := range []string{".git", filepath.Join(webFolder, ".git")} {
		if err := os.MkdirAll(filepath.Join(cwd, filepath.FromSlash(dir)), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	branch := &preparation.WorkBranch{Repositories: []preparation.WorkRepository{
		{Dir: ".", Commit: suiteSHA},
		{Dir: webFolder, Listed: true, Name: webEntry, Commit: webSHA, Start: suiteSHA},
	}}
	last := &suiteRecord{folders: map[string]*suiteRecord{webEntry: {path: "/x/s.json", head: strings.Repeat("c", 40)}}}
	spec := &runSpec{}
	spec.Wall, spec.Dir, spec.Mounts = &wall.Docker{}, cwd, []wall.Mount{{Path: cwd}}
	_, err := planReviewJoin(t.Context(), reviewJoinSetup{
		spec: spec, workflow: "review-implementation", root: cwd, cwd: cwd, in: t.TempDir(),
		number: 2, runtime: "claude", branch: branch, suite: last,
	})
	if !hasStop(err, "The last suite ran on another commit than the pushed one, so the review did not start") ||
		!strings.Contains(err.Error(), "The folder is "+webEntry+".") {
		t.Errorf("the plan returned %v, want the stop of the folder's suite", err)
	}
}

// TestAFolderWithATestRunsItsSuiteWhenTheWorkingFolderSetsNone: with no test of the working
// folder, the after step runs the folder's suite alone, qory prints no line of the working
// folder's suite, and the review reads the folder's suite and none of the working folder.
func TestAFolderWithATestRunsItsSuiteWhenTheWorkingFolderSetsNone(t *testing.T) {
	dir := workspaceRepo(t)
	webStart := folderRepo(t, dir, webFolder)
	branch := &preparation.WorkBranch{Repositories: []preparation.WorkRepository{
		{Dir: ".", Path: "acme/app", Commit: suiteSHA},
		{Dir: webFolder, Listed: true, Name: webEntry, Commit: webSHA, Start: suiteSHA},
	}}
	spec := &runSpec{}
	spec.Dir = dir
	r := openSuites(context.Background(), suiteSetup{
		folderCommands: map[string]config.Commands{webEntry: {Test: "npm test"}}, branch: branch,
		run: apiRun{api: newFakeAPI(t), dir: t.TempDir()}, spec: spec, runID: "r1", walled: true, fullSuite: true,
		said: func(l string) { t.Errorf("openSuites printed %q", l) },
	})
	if r == nil || r.fault != nil || !r.noTest {
		t.Fatalf("suite %+v", r)
	}
	want := []string{webFolder, webEntry, "npm test", webStart, "", ""}
	if len(spec.After) != 16 || spec.After[4] != "" || !reflect.DeepEqual(spec.After[10:], want) {
		t.Errorf("After %q, want no command of the working folder and the folder's words %q", spec.After, want)
	}
	if spec.AfterTimeout != 60*time.Minute {
		t.Errorf("AfterTimeout %v, want one suite of 60 minutes", spec.AfterTimeout)
	}

	h := newHelper(t)
	h.noTest, h.full = true, suite.Full{}
	withWeb(h)
	markers(t, h, "skipped", webSHA)
	stateIn(t, h, ".", "skipped\n")
	stateIn(t, h, webFolder, "ran "+webSHA+"\nexit 0\n")
	if got, err := h.after(&session.AfterResult{Step: 2, State: event.StateSucceeded}, succeeded); err != nil || got != succeeded {
		t.Fatalf("outcome %+v, error %v", got, err)
	}
	if lines := *h.said; !reflect.DeepEqual(lines, []string{"the full suite of " + webEntry + " passed on fedcba987654"}) {
		t.Errorf("lines %q, want the folder's line alone", lines)
	}
	if got := h.api.verdicts(); len(got) != 0 {
		t.Errorf("posted %q", got)
	}
	kept := h.kept(context.Background(), nil)
	ran := kept.folder(webEntry)
	if ran == nil || ran.path == "" || ran.head != webSHA || kept.path != "" {
		t.Fatalf("kept %+v, the folder's %+v", kept, ran)
	}

	cwd := t.TempDir()
	for _, d := range []string{".git", filepath.Join(webFolder, ".git")} {
		if err := os.MkdirAll(filepath.Join(cwd, filepath.FromSlash(d)), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	join := &runSpec{}
	join.Wall, join.Dir, join.Mounts = &wall.Docker{}, cwd, []wall.Mount{{Path: cwd}}
	setup := reviewJoinSetup{
		run: noAPIRun{}, spec: join, workflow: "review-implementation", root: cwd, cwd: cwd, in: t.TempDir(),
		number: 2, runtime: "claude", branch: branch, suite: kept, noTest: true,
	}
	if _, err := planReviewJoin(t.Context(), setup); !hasStop(err, "The run has no run API, so the review did not start") {
		t.Errorf("the plan returned %v, want it past the suites, to the run API", err)
	}
	setup.noTest = false
	if _, err := planReviewJoin(t.Context(), setup); !hasStop(err, "The run has no suite result for the pushed commit") {
		t.Errorf("with a test of the working folder the plan returned %v, want the stop of its suite", err)
	}

	under := t.TempDir()
	in := filepath.Join(under, "in")
	if err := os.Mkdir(in, 0o755); err != nil {
		t.Fatal(err)
	}
	var copies []reviewcopy.Folder
	for _, name := range []string{"review-copy-2", "review-copy-2-cr-" + webEntry} {
		c, err := reviewcopy.New(filepath.Join(under, name))
		if err == nil {
			err = os.WriteFile(c.Diff(), []byte("diff\n"), 0o644)
		}
		if err != nil {
			t.Fatal(err)
		}
		copies = append(copies, c)
	}
	p := &reviewJoinPlan{
		client: buildReportClientWith(t, nil), stage: "st1", commit: suiteSHA, copy: copies[0],
		reports: filepath.Join(under, "reports"), noTest: true,
		listed: []listedReview{{name: webEntry, dir: webFolder, commit: webSHA, base: suiteSHA, suiteFile: ran.path, copy: copies[1]}},
	}
	got, err := p.inputs(t.Context(), in)
	if err != nil || got.ReviewSession.SuiteResult != "" || len(got.ReviewSession.Repositories) != 1 ||
		got.ReviewSession.Repositories[0].SuiteResult != filepath.Join(in, reviewInputsDir, "suite-result-"+webEntry+".json") {
		t.Fatalf("inputs %+v, %v, want the folder's suite_result alone", got.ReviewSession, err)
	}

	var out bytes.Buffer
	p = &reviewJoinPlan{name: workingFolderName(branch), noTest: true, commit: webSHA, base: suiteSHA}
	p.sayNoSuite(&out, listedReview{name: p.name, commit: p.commit, base: p.base, noTest: p.noTest})
	if want := "acme/app has no test command in qory.yaml.\n"; out.String() != want {
		t.Errorf("lines %q, want %q", out.String(), want)
	}
	branch.Repositories[0].Name = "example-app-0a0b0c0d"
	if got := workingFolderName(branch); got != "example-app-0a0b0c0d" {
		t.Errorf("the name of a working folder of a change request is %q", got)
	}
}

// TestASkippedFolderKeepsItsEarlierRecord: a session whose folder's suite is skipped keeps the
// folder's record of before, so the review reads it and the next session skips it again.
func TestASkippedFolderKeepsItsEarlierRecord(t *testing.T) {
	h := newHelper(t)
	withWeb(h)
	earlier := &suiteRecord{path: "/x/suite-1-" + webEntry + ".json", head: webSHA, outcome: suite.Outcome{State: suite.Passed, Started: true}}
	h.last = &suiteRecord{path: "/x/suite-1.json", head: suiteSHA, folders: map[string]*suiteRecord{webEntry: earlier}}
	markers(t, h, suiteSHA, "skipped")
	stateIn(t, h, ".", "ran "+suiteSHA+"\nexit 0\n")
	stateIn(t, h, webFolder, "skipped\n")
	if _, err := h.after(&session.AfterResult{Step: 2, State: event.StateSucceeded}, succeeded); err != nil {
		t.Fatal(err)
	}
	kept := h.kept(context.Background(), h.last)
	if got := kept.folder(webEntry); got != earlier || testedCommit(got) != webSHA {
		t.Errorf("the folder's record %+v, want the one of before", got)
	}
}

// timedOutput is outputLine with the time minute:second past 10:00 of the day.
func timedOutput(seq, minute, second int, text string) string {
	return fmt.Sprintf(`{"type":"dev.qory.run.log","sequence":"%010d","time":"2026-12-11T10:%02d:%02dZ","data":{"stream":"stdout","bytes":%q,"step":2}}`,
		seq, minute, second, base64.StdEncoding.EncodeToString([]byte(text)))
}

// TestEachSuitesPointNamesTheHostsRefusedWhileItRan: the proxy refused one host while the
// working folder's command ran and another while the folder's ran; each point names its
// host alone.
func TestEachSuitesPointNamesTheHostsRefusedWhileItRan(t *testing.T) {
	h := newHelper(t)
	withWeb(h)
	writeEvents(t, h.runDir, afterStarted(1, 2),
		timedOutput(2, 0, 1, suite.HeadMarker+suiteSHA+"\n"+suite.HeadMarker+webSHA+" "+webEntry+"\n"),
		timedOutput(3, 0, 2, suite.HeadMarker+suiteSHA+"\n"),
		refusedEvent(4, "dot.example", "denied"),
		timedOutput(5, 3, 2, suite.HeadMarker+webSHA+" "+webEntry+"\n"),
		refusedEvent(6, "web.example", "denied"),
		afterExited(7, 2))
	stateIn(t, h, ".", "ran "+suiteSHA+"\nexit 1\n")
	stateIn(t, h, webFolder, "ran "+webSHA+"\nexit 1\n")
	if _, err := h.after(redStep, succeeded); err != nil {
		t.Fatal(err)
	}
	got := h.api.verdicts()
	if len(got) != 1 || !strings.Contains(got[0], `"Allow dot.example in the run's policy, or change the suite: it failed after the refusal."`) ||
		!strings.Contains(got[0], `"Allow web.example in the run's policy, or change the suite of `+webEntry+`: it failed after the refusal."`) {
		t.Errorf("posted %q, want each suite's host in its point", got)
	}
}

// TestAStepThatStoppedInAFolderNamesIt: the script read the working folder's HEAD and stopped
// at the folder's: the point names the folder, not the workspace.
func TestAStepThatStoppedInAFolderNamesIt(t *testing.T) {
	h := newHelper(t)
	withWeb(h)
	writeEvents(t, h.runDir, afterStarted(1, 2), headLine(2, suiteSHA), afterExited(3, 2))
	if _, err := h.after(&session.AfterResult{Step: 2, State: event.StateFailed, ExitCode: suite.ExitNoHead}, succeeded); err != nil {
		t.Fatal(err)
	}
	want := `{"verdict":"escalate","points":[{"text":"The full suite did not start: git could not read HEAD of ` + webEntry + `.","action":"run_again"}]}`
	if got := h.api.verdicts(); len(got) != 1 || got[0] != want {
		t.Errorf("posted %q, want %s", got, want)
	}
}
