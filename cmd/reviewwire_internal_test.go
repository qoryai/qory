package cmd

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"

	"github.com/qoryai/forager/session"
	"github.com/qoryai/forager/wall"
	"github.com/qoryai/integrations/contracts"

	"github.com/qoryai/qory/internal/config"
	"github.com/qoryai/qory/internal/exports"
	"github.com/qoryai/qory/internal/integration"
	"github.com/qoryai/qory/internal/preparation"
	"github.com/qoryai/qory/internal/render"
	_ "github.com/qoryai/qory/internal/render/claude"
	"github.com/qoryai/qory/internal/reviewcopy"
	"github.com/qoryai/qory/internal/runapi"
	"github.com/qoryai/qory/internal/suite"
)

const (
	headA = "0123456789abcdef0123456789abcdef01234567"
	headB = "89abcdef0123456789abcdef0123456789abcdef"
)

// reportVersion is a version of the artifact type build-report that the fake run API of
// [buildReportClient] lists. files are the names of its files.
type reportVersion struct {
	id               string
	number           int
	at               string
	stage            string
	cancelled, wdraw bool
	files            []string
}

// buildReportClient is a run API client whose index lists versions as one artifact of the
// type build-report, and whose file downloads return "text of <version id>".
func buildReportClient(t *testing.T, versions ...reportVersion) *runapi.Client {
	t.Helper()
	return buildReportClientWith(t, nil, versions...)
}

// buildReportClientWith is [buildReportClient] with onDownload, which runs on each file
// download before the response and returns true when it answered the request itself. nil
// is no hook.
func buildReportClientWith(t *testing.T, onDownload func(http.ResponseWriter) bool, versions ...reportVersion) *runapi.Client {
	t.Helper()
	return artifactsClient(t, onDownload, reportArtifact{"build-report", "main", versions})
}

// reportArtifact is an artifact that the fake run API of [artifactsClient] lists: its
// type, its name and its versions.
type reportArtifact struct {
	typ, name string
	versions  []reportVersion
}

// artifactsClient is a run API client whose index lists artifacts, and whose file
// downloads return "text of <version id>", with onDownload as [buildReportClientWith] has it.
func artifactsClient(t *testing.T, onDownload func(http.ResponseWriter) bool, artifacts ...reportArtifact) *runapi.Client {
	t.Helper()
	var listed []string
	for _, a := range artifacts {
		var list []string
		for _, v := range a.versions {
			var files []string
			for _, name := range v.files {
				text := "text of " + v.id
				sum := sha256.Sum256([]byte(text))
				files = append(files, fmt.Sprintf(`{"filename":%q,"content_type":"text/markdown","size":%d,"sha256":"%s"}`,
					name, len(text), hex.EncodeToString(sum[:])))
			}
			list = append(list, fmt.Sprintf(`{"id":%q,"number":%d,"writer":{"kind":"run","run_id":"r"},"cancelled":%v,"withdrawn":%v,"stage_id":%q,"note":null,"at":%q,"files":[%s],"approvals":[]}`,
				v.id, v.number, v.cancelled, v.wdraw, v.stage, v.at, strings.Join(files, ",")))
		}
		listed = append(listed, fmt.Sprintf(`{"type":%q,"name":%q,"stage_id":null,"approved_version":null,"newest_version":9,"changed_after_approval":false,"versions":[%s]}`,
			a.typ, a.name, strings.Join(list, ",")))
	}
	index := `{"version":1,"artifacts":[` + strings.Join(listed, ",") + `]}`
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := strings.TrimPrefix(r.URL.Path, "/v1/runs/r")
		if path == "/artifacts" {
			_, _ = w.Write([]byte(index))
			return
		}
		if id, ok := strings.CutPrefix(path, "/artifacts/"); ok {
			if onDownload != nil && onDownload(w) {
				return
			}
			id, _, _ = strings.Cut(id, "/")
			_, _ = w.Write([]byte("text of " + id))
			return
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(server.Close)
	client, err := runapi.New(server.URL+"/v1/runs/r", server.Client())
	if err != nil {
		t.Fatal(err)
	}
	return client
}

// stageFileOf is [reviewJoinPlan.stageFile] on the artifact index that the client of p
// reads.
func stageFileOf(t *testing.T, p *reviewJoinPlan, dir, typ, what string) (string, error) {
	t.Helper()
	index, err := p.artifactIndex(t.Context(), what)
	if err != nil {
		return "", err
	}
	return p.stageFile(t.Context(), index, dir, typ, what)
}

// TestStageOutputsPickTheNewestVersionOfTheStage: qory.review_session.outputs has, for each
// output of the stage whose type has a json_schema, the newest version of the stage that is
// neither cancelled nor withdrawn, of the type's artifact for the target. A type with no
// json_schema and a type with no version are left out, and a stage with no outputs gets
// no member.
func TestStageOutputsPickTheNewestVersionOfTheStage(t *testing.T) {
	const stage = "st1"
	one := []string{"reply.json"}
	schema := json.RawMessage(`{"type":"object"}`)
	target := &contracts.Target{Collection: "R_1001"}
	pullRequest := exports.ProcessType{Name: "pull-request", Send: "after_gate", Schema: schema}
	types := []exports.ProcessType{pullRequest, {Name: "reply", Schema: schema}, {Name: "notes", Schema: schema}, {Name: "spec"}}
	client := artifactsClient(t, nil,
		reportArtifact{"reply", "main", []reportVersion{
			{"early", 2, "2026-11-22T10:00:01Z", stage, false, false, one},
			{"late", 1, "2026-11-22T10:00:05Z", stage, false, false, one},
			{"cancelled", 3, "2026-11-22T10:00:06Z", stage, true, false, one},
			{"withdrawn", 4, "2026-11-22T10:00:07Z", stage, false, true, one},
			{"other", 5, "2026-11-22T10:00:08Z", "st2", false, false, one},
		}},
		reportArtifact{"pull-request", outputName(pullRequest, target), []reportVersion{{"pr", 1, "2026-11-22T10:00:01Z", stage, false, false, one}}},
		reportArtifact{"pull-request", "main", []reportVersion{{"pr-main", 2, "2026-11-22T10:00:09Z", stage, false, false, one}}},
		reportArtifact{"spec", "main", []reportVersion{{"spec", 1, "2026-11-22T10:00:01Z", stage, false, false, []string{"spec.md"}}}},
	)
	var outputs []runapi.Output
	for _, typ := range []string{"pull-request", "reply", "notes", "spec"} {
		outputs = append(outputs, runapi.Output{Type: typ})
	}
	p := &reviewJoinPlan{client: client, stage: stage, outputs: outputs, types: types, target: target}
	index, err := p.artifactIndex(t.Context(), "build report")
	if err != nil {
		t.Fatal(err)
	}
	got, err := p.stageOutputs(t.Context(), index)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]json.RawMessage{"pull-request": json.RawMessage("text of pr"), "reply": json.RawMessage("text of late")}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("the outputs are %q, want %q", got, want)
	}

	p.outputs = nil
	if got, err := p.stageOutputs(t.Context(), index); err != nil || got != nil {
		t.Errorf("a stage with no outputs has %q (%v), want none", got, err)
	}
	data, err := json.Marshal(reviewSession{})
	if err != nil || strings.Contains(string(data), `"outputs"`) {
		t.Errorf("a review session with no outputs is %s (%v), want no member outputs", data, err)
	}
}

// TestBuildReportPicksTheNewestVersionOfTheStage: the report is the newest version of
// the stage that is neither cancelled nor withdrawn, newest by its time and then by its
// number; a version of another stage does not count, and a version with two files is an
// error.
func TestBuildReportPicksTheNewestVersionOfTheStage(t *testing.T) {
	const stage = "st1"
	one := []string{"report.md"}
	for _, c := range []struct {
		name     string
		versions []reportVersion
		want     string // the id of the version whose text the file has, "" for none
	}{
		{"no version", nil, ""},
		{"a cancelled version alone", []reportVersion{{"c", 3, "2026-11-22T10:00:03Z", stage, true, false, one}}, ""},
		{"a withdrawn version alone", []reportVersion{{"w", 3, "2026-11-22T10:00:03Z", stage, false, true, one}}, ""},
		{"another stage alone", []reportVersion{{"o", 3, "2026-11-22T10:00:03Z", "st2", false, false, one}}, ""},
		{"newest by the time", []reportVersion{
			{"late", 1, "2026-11-22T10:00:05Z", stage, false, false, one},
			{"early", 2, "2026-11-22T10:00:01Z", stage, false, false, one},
		}, "late"},
		{"the same time, newest by the number", []reportVersion{
			{"n1", 1, "2026-11-22T10:00:05Z", stage, false, false, one},
			{"n2", 2, "2026-11-22T10:00:05Z", stage, false, false, one},
		}, "n2"},
		{"newer versions that do not count", []reportVersion{
			{"ok", 1, "2026-11-22T10:00:01Z", stage, false, false, one},
			{"cancelled", 2, "2026-11-22T10:00:02Z", stage, true, false, one},
			{"withdrawn", 3, "2026-11-22T10:00:03Z", stage, false, true, one},
			{"other", 4, "2026-11-22T10:00:04Z", "st2", false, false, one},
		}, "ok"},
	} {
		t.Run(c.name, func(t *testing.T) {
			p := &reviewJoinPlan{client: buildReportClient(t, c.versions...), stage: stage}
			dir := filepath.Join(t.TempDir(), "build-report")
			path, err := stageFileOf(t, p, dir, "build-report", "build report")
			if err != nil {
				t.Fatal(err)
			}
			if c.want == "" {
				if path != "" {
					t.Errorf("the report is %s, want none", path)
				}
				if _, err := os.Stat(dir); err == nil {
					t.Error("a run with no report made its folder")
				}
				return
			}
			data, err := os.ReadFile(path)
			if err != nil || string(data) != "text of "+c.want {
				t.Errorf("the report is %q (%v), want the text of %s", data, err, c.want)
			}
			if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0o444 {
				t.Errorf("the report has mode %v (%v), want 0444", info, err)
			}
		})
	}

	two := reportVersion{"two", 1, "2026-11-22T10:00:01Z", stage, false, false, []string{"a.md", "b.md"}}
	p := &reviewJoinPlan{client: buildReportClient(t, two), stage: stage}
	_, err := stageFileOf(t, p, filepath.Join(t.TempDir(), "build-report"), "build-report", "build report")
	if !hasStop(err, "Store the build report as one file with a plain name, then start the stage again "+
		"The newest build report, the version two, has 2 files, so the review did not start") {
		t.Errorf("a report of two files returned %v", err)
	}
}

// TestReviewTarget is the pushed head, base and git folder of the branch, and each stop,
// and the project base of the repository at ".", not of another repository or the start.
func TestReviewTarget(t *testing.T) {
	cwd := t.TempDir()
	branch := func(dir string) *preparation.WorkBranch {
		return &preparation.WorkBranch{Repositories: []preparation.WorkRepository{{Dir: dir, Commit: headB, Start: headA}}}
	}
	if err := os.Mkdir(filepath.Join(cwd, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	commit, base, source, err := reviewTarget(branch("."), cwd)
	if err != nil || commit != headB || base != headA || source != filepath.Join(cwd, ".git") {
		t.Errorf("reviewTarget returned %q, %q, %q, %v", commit, base, source, err)
	}
	if _, _, _, err := reviewTarget(nil, cwd); !hasStop(err, "The run has no branch, so it has no pushed commit and the review did not start") {
		t.Errorf("no branch returned %v", err)
	}
	target := &preparation.WorkBranch{Repositories: []preparation.WorkRepository{
		{Dir: "sub", ProjectBase: headB}, {Dir: ".", Commit: headB, Start: headB, ProjectBase: headA},
	}}
	if got := targetProjectBase(target); got != headA {
		t.Errorf("the project base of the target is %q, want %s", got, headA)
	}
	if got := targetProjectBase(nil); got != "" {
		t.Errorf("no branch has the project base %q", got)
	}
	if _, _, _, err := reviewTarget(branch("sub"), cwd); !hasStop(err, `The branch has no repository at ".", so the review did not start`) {
		t.Errorf("no repository at . returned %v", err)
	}
	if _, _, _, err := reviewTarget(branch("."), "relative"); !hasStop(err, "The working folder is not an absolute, clean path, so the review did not start") {
		t.Errorf("a relative working folder returned %v", err)
	}

	file, link := t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(file, ".git"), []byte("gitdir: /elsewhere\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(cwd, filepath.Join(link, ".git")); err != nil {
		t.Fatal(err)
	}
	for name, dir := range map[string]string{"a .git file": file, "a .git link": link} {
		if _, _, _, err := reviewTarget(branch("."), dir); !hasStop(err, "The checkout's .git is a link or a file, so the review did not start") {
			t.Errorf("%s returned %v", name, err)
		}
	}
}

// TestReviewSuiteFileReadsTheMarkerAndNotTheStatusFile: the suite of the pushed commit is
// the one whose marker line has that commit. A record with no marker, one whose suite did
// not start, none, and one whose marker is another commit each stop the join.
func TestReviewSuiteFileReadsTheMarkerAndNotTheStatusFile(t *testing.T) {
	started := suite.Outcome{Started: true}
	ok := &suiteRecord{path: "/run/review/suite-1.json", head: headA, outcome: started}
	if got, err := reviewSuiteFile(t.Context(), ok, headA, "", headA); err != nil || got != ok.path {
		t.Errorf("a suite of the pushed commit returned %q, %v", got, err)
	}
	for _, c := range []struct {
		name string
		last *suiteRecord
		want string
	}{
		{"no record", nil, "The run has no suite result for the pushed commit, so the review did not start"},
		{"no file", &suiteRecord{head: headA, outcome: started}, "The run has no suite result for the pushed commit, so the review did not start"},
		{"no marker", &suiteRecord{path: ok.path, outcome: started}, "The run has no suite result for the pushed commit, so the review did not start"},
		{"a suite that did not start", &suiteRecord{path: ok.path}, "The full suite of the pushed commit did not start, so the review did not start"},
		{"another commit", &suiteRecord{path: ok.path, head: headB, outcome: started}, "The last suite ran on another commit than the pushed one, so the review did not start"},
	} {
		if _, err := reviewSuiteFile(t.Context(), c.last, headA, "", headB); !hasStop(err, c.want) {
			t.Errorf("%s returned %v, want %q", c.name, err, c.want)
		}
	}
}

// TestAReviewOfTheStartCommitWithNoSuiteReadsNone: after a session that made no commit, the
// after step ran no suite, so a run with no suite result for the session's start commit
// reviews it with no suite. A record of a fault still stops the join.
func TestAReviewOfTheStartCommitWithNoSuiteReadsNone(t *testing.T) {
	for name, last := range map[string]*suiteRecord{
		"no record":                 nil,
		"a record of folders alone": {folders: map[string]*suiteRecord{}},
		"a suite of another commit": {path: "/run/review/suite-1.json", head: headB, outcome: suite.Outcome{Started: true}},
	} {
		if got, err := reviewSuiteFile(t.Context(), last, headA, "", headA); err != nil || got != "" {
			t.Errorf("%s returned %q, %v, want no suite", name, got, err)
		}
	}
	fault := &suiteRecord{outcome: suite.Outcome{State: suite.Failed}}
	if _, err := reviewSuiteFile(t.Context(), fault, headA, "", headA); !hasStop(err, "The run has no suite result for the pushed commit, so the review did not start") {
		t.Errorf("a fault returned %v", err)
	}
}

// TestReviewSuiteFileNamesChangesLeftByTheAgent: a suite of the parent of the pushed
// commit, whose message is "Changes left by run N", stops the join with the text of the
// changes the agent left; a suite of any other commit, and a pushed commit that git cannot
// read, stop with the text of a suite of another commit.
func TestReviewSuiteFileNamesChangesLeftByTheAgent(t *testing.T) {
	dir := t.TempDir()
	git := func(args ...string) string {
		t.Helper()
		c := exec.Command("git", args...)
		c.Dir = dir
		c.Env = []string{
			"PATH=" + os.Getenv("PATH"), "HOME=" + dir, "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null",
			"GIT_AUTHOR_NAME=T", "GIT_AUTHOR_EMAIL=t@example.test", "GIT_COMMITTER_NAME=T", "GIT_COMMITTER_EMAIL=t@example.test",
		}
		out, err := c.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	git("init", "--quiet")
	git("commit", "--quiet", "--allow-empty", "-m", "Work of the agent")
	first := git("rev-parse", "HEAD")
	git("commit", "--quiet", "--allow-empty", "-m", fmt.Sprintf(textChangesLeft, 1))
	left := git("rev-parse", "HEAD")
	git("commit", "--quiet", "--allow-empty", "-m", "Another change")
	plain := git("rev-parse", "HEAD")
	source := filepath.Join(dir, ".git")
	started := suite.Outcome{Started: true}
	suiteOf := func(head string) *suiteRecord {
		return &suiteRecord{path: "/run/suite.json", head: head, outcome: started}
	}

	_, err := reviewSuiteFile(t.Context(), suiteOf(first), left, source, first)
	want := "The agent left changes uncommitted,\n  so the suite did not run on the pushed commit and the review did not start\n" +
		"  The push committed them as " + left + " on top of " + first + ", the commit the suite ran on" + codeUsed
	if err == nil || err.Error() != want {
		t.Errorf("changes left by the agent returned %q, want %q", err, want)
	}
	// A session that made no commit ran no suite: the stop names its start commit.
	_, err = reviewSuiteFile(t.Context(), nil, left, source, first)
	want = "The agent left changes uncommitted,\n  so the suite did not run on the pushed commit and the review did not start\n" +
		"  The push committed them as " + left + " on top of " + first + ", the commit the session started from" + codeUsed
	if err == nil || err.Error() != want {
		t.Errorf("changes left by a session with no commit returned %q, want %q", err, want)
	}
	other := "The last suite ran on another commit than the pushed one, so the review did not start"
	for name, c := range map[string]struct{ suite, head, source string }{
		"a commit that is not a push of changes": {left, plain, source},
		"a suite of an older commit":             {first, plain, source},
		"a suite of another parent":              {plain, left, source},
		"a git folder that is missing":           {first, left, filepath.Join(dir, "none")},
		"a commit that is missing":               {first, headB, source},
	} {
		if _, err := reviewSuiteFile(t.Context(), suiteOf(c.suite), c.head, c.source, c.suite); !hasStop(err, other) {
			t.Errorf("%s returned %v, want the text of another commit", name, err)
		}
	}
}

// TestReviewCopyStopMakesTheStopOfTheJoin: a stop of the copy has the cause, the words
// "so the review did not start", its detail on line 2 and codeUsed; line 1 goes on after
// its last ", so " when "qory run: " and line 1 have more than 100 characters.
func TestReviewCopyStopMakesTheStopOfTheJoin(t *testing.T) {
	_, err := reviewcopy.New("review")
	want := "The path of the review's copy is not an absolute, clean path on one line,\n  so the review did not start\n  The path is \"review\"" + codeUsed
	if err = reviewCopyStop(err); err == nil || err.Error() != want {
		t.Errorf("a relative path returned %q, want %q", err, want)
	}
	f, err := reviewcopy.New(filepath.Join(t.TempDir(), "review"))
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.Session("src/.git", headA, "", "", nil)
	if err = reviewCopyStop(err); err == nil || !strings.HasPrefix(err.Error(), "The git folder of the review's copy is not an absolute, clean path,\n  so the review did not start\n  The path is ") {
		t.Errorf("a relative git folder returned %q", err)
	}
	other := errors.New("other")
	if reviewCopyStop(other) != other {
		t.Error("an error that is no stop of the copy changed")
	}
}

// exists is whether path exists, as a link too.
func exists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

// noAPIRun is an opened run with no run API.
type noAPIRun struct{ openedRun }

func (noAPIRun) RunAPI() (*http.Client, string, error) { return nil, "", nil }

func TestReviewClientNeedsARunAPI(t *testing.T) {
	if _, err := reviewClient(noAPIRun{}); !hasStop(err, "The run has no run API, so the review did not start") {
		t.Errorf("a run with no run API returned %v", err)
	}
	if _, err := reviewClient(runAPIOnly{base: "http://run-api.qory.invalid/v1/runs/r"}); err != nil {
		t.Errorf("a run with a run API returned %v", err)
	}
}

func TestCopyReadOnlyCopiesAFileAndRefusesALink(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "src.json")
	if err := os.WriteFile(src, []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(dir, "dst.json")
	if err := copyReadOnly(src, dst); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(dst); err != nil || info.Mode().Perm() != 0o444 {
		t.Errorf("the copy has %v (%v), want mode 0444", info, err)
	}
	link := filepath.Join(dir, "link.json")
	if err := os.Symlink(src, link); err != nil {
		t.Fatal(err)
	}
	if err := copyReadOnly(link, filepath.Join(dir, "other.json")); err == nil || !strings.Contains(err.Error(), "is not a regular file") {
		t.Errorf("a link returned %v", err)
	}
	if err := copyReadOnly(filepath.Join(dir, "missing"), filepath.Join(dir, "x")); err == nil {
		t.Error("a missing file returned no error")
	}
}

// copyRun is an opened run whose image is for [gitContainerFor].
type copyRun struct{ openedRun }

func (copyRun) Image() session.Image { return session.Image{Ref: "example.test/run:1"} }

// copyPlan is a plan whose copy folder is new, with the source git folder.
func copyPlan(t *testing.T) *reviewJoinPlan {
	t.Helper()
	under := t.TempDir()
	copied, err := reviewcopy.New(filepath.Join(under, "review-copy-2"))
	if err != nil {
		t.Fatal(err)
	}
	source := filepath.Join(under, "checkout", ".git")
	if err := os.MkdirAll(source, 0o755); err != nil {
		t.Fatal(err)
	}
	return &reviewJoinPlan{commit: headB, base: headA, source: source, copy: copied}
}

// TestMakeCopyStopsWithTheCauseOfEachFailure: the copy container does not start, exits
// with a code and no result, exits 0 and leaves no result, and the run is cut; a copy that
// ends well prints how many links and submodules it left out.
func TestMakeCopyStopsWithTheCauseOfEachFailure(t *testing.T) {
	was := runGitContainer
	t.Cleanup(func() { runGitContainer = was })
	spec := &runSpec{}
	spec.RunID = "r1"

	run := func(p *reviewJoinPlan, f func(c gitContainer) (int, error)) (string, error) {
		runGitContainer = func(_ context.Context, c gitContainer) (int, error) { return f(c) }
		var out bytes.Buffer
		err := p.makeCopy(t.Context(), copyRun{}, spec, &out)
		return out.String(), err
	}

	_, err := run(copyPlan(t), func(gitContainer) (int, error) { return -1, errors.New("no engine") })
	if !hasStop(err, "The container that copies the commit did not start, so the review did not start") || !strings.Contains(err.Error(), "no engine") {
		t.Errorf("a container that did not start returned %v", err)
	}
	_, err = run(copyPlan(t), func(gitContainer) (int, error) { return 3, nil })
	if !hasStop(err, "The session that copies the commit exited with 3, so the review did not start") {
		t.Errorf("an exit with 3 and no result returned %v", err)
	}
	_, err = run(copyPlan(t), func(gitContainer) (int, error) { return 0, nil })
	if !hasStop(err, "The session that copies the commit ended before the copy was complete, so the review did not start") {
		t.Errorf("an exit with 0 and no result returned %v", err)
	}
	cut, cancel := context.WithCancel(t.Context())
	cancel()
	runGitContainer = func(context.Context, gitContainer) (int, error) { return -1, context.Canceled }
	if err := copyPlan(t).makeCopy(cut, copyRun{}, spec, &bytes.Buffer{}); !errors.Is(err, context.Canceled) {
		t.Errorf("a cut run returned %v, want its context error", err)
	}

	p := copyPlan(t)
	out, err := run(p, func(c gitContainer) (int, error) {
		root := p.copy.Root()
		state := filepath.Join(root, "state")
		for _, d := range []string{state, p.copy.Commit()} {
			if err := os.MkdirAll(d, 0o755); err != nil {
				return -1, err
			}
		}
		for path, text := range map[string]string{
			filepath.Join(state, "done"):       "ok\n",
			filepath.Join(state, "left-out"):   "120000 blob abc\tlink\n160000 commit def\tsub\n",
			filepath.Join(state, "changed"):    "",
			filepath.Join(root, "commit.diff"): "diff\n",
		} {
			if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
				return -1, err
			}
		}
		if len(c.Mounts) != 2 || !c.Mounts[0].ReadOnly || c.Mounts[0].Path != p.source || c.Mounts[1].ReadOnly || c.Mounts[1].Path != root {
			t.Errorf("the copy container has the mounts %+v, want the source read-only and the copy writable", c.Mounts)
		}
		return 0, nil
	})
	if err != nil || !strings.Contains(out, "leaves out 2 links and submodules") {
		t.Errorf("a copy that ended well printed %q and returned %v", out, err)
	}
}

// TestAChangeToAgentFilesRaisesAFindingForEachInAReviewAndInVerify: in a review join and
// in a Verify session, a change from the project base to each kind of agent file of
// Claude Code (settings, hooks, .mcp.json, CLAUDE.md, CLAUDE.local.md, AGENTS.md, skills,
// commands, agents, below the root too, a removed file, a link, and a file or a link that
// becomes a folder) does not stop the session: the copy step posts one needs-approval
// finding for each file, keyed by its path and content, and goes on; a path that becomes a
// folder is removed. A file that is the same at the project base raises none.
// The same content in a later round raises no second finding, and changed content raises
// a new one. The copy's script runs with this machine's git in place of the copy
// container, with the project paths of Claude Code's review guard.
func TestAChangeToAgentFilesRaisesAFindingForEachInAReviewAndInVerify(t *testing.T) {
	gitPath, err := exec.LookPath("git")
	if err != nil {
		t.Skip("git is not installed")
	}
	path := filepath.Dir(gitPath) + ":/usr/bin:/bin"
	rt, _ := render.Lookup("claude")
	guard, ok := render.ReviewGuard(rt)
	if !ok {
		t.Fatal("claude has no review guard")
	}
	was := runGitContainer
	t.Cleanup(func() { runGitContainer = was })
	runGitContainer = func(ctx context.Context, c gitContainer) (int, error) {
		args := slices.Clone(c.Session.Args)
		args[1] = path
		cmd := exec.CommandContext(ctx, c.Session.Command, args...)
		cmd.Dir = c.Session.Dir
		for _, kv := range c.Session.Env {
			if strings.HasPrefix(kv, "PATH=") {
				kv = "PATH=" + path
			}
			cmd.Env = append(cmd.Env, kv)
		}
		cmd.Stdout, cmd.Stderr = c.Output, c.Output
		var exit *exec.ExitError
		if err := cmd.Run(); errors.As(err, &exit) {
			return exit.ExitCode(), nil
		} else if err != nil {
			return -1, err
		}
		return 0, nil
	}
	spec := &runSpec{}
	spec.RunID = "r1"
	git := func(dir string, args ...string) string {
		t.Helper()
		c := exec.Command("git", args...)
		c.Dir = dir
		c.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_AUTHOR_NAME=T",
			"GIT_AUTHOR_EMAIL=t@example.com", "GIT_COMMITTER_NAME=T", "GIT_COMMITTER_EMAIL=t@example.com")
		out, err := c.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	// A file's text "-" removes it, and "->target" makes it a link to target.
	const skill = ".claude/skills/x/SKILL.md"
	readme := map[string]string{"README.md": "a\n"}
	for name, c := range map[string]struct {
		base, head map[string]string
		// files are the paths of the raises, in the order of the change.
		files []string
		// start is the commit of a rerun between base and head, where the run starts; nil
		// for a first run, which starts at base. noProjectBase is a run with no project
		// base, whose list has each project file of the commit.
		start         map[string]string
		noProjectBase bool
	}{
		"settings": {readme, map[string]string{".claude/settings.json": `{"permissions":{"allow":["Bash(*)"]}}` + "\n"},
			[]string{".claude/settings.json"}, nil, false},
		"hooks": {readme, map[string]string{".claude/settings.local.json": `{"hooks":{"Stop":[{"hooks":[{"type":"command","command":".claude/hooks/stop.sh"}]}]}}` + "\n",
			".claude/hooks/stop.sh": "#!/bin/sh\n"}, []string{".claude/hooks/stop.sh", ".claude/settings.local.json"}, nil, false},
		"a changed .mcp.json": {map[string]string{".mcp.json": "{}\n"}, map[string]string{".mcp.json": "{\"mcpServers\": {}}\n"}, []string{".mcp.json"}, nil, false},
		"a changed CLAUDE.md": {map[string]string{"CLAUDE.md": "a\n"}, map[string]string{"CLAUDE.md": "b\n"}, []string{"CLAUDE.md"}, nil, false},
		"a removed CLAUDE.md": {map[string]string{"CLAUDE.md": "a\n"}, map[string]string{"CLAUDE.md": "-"}, []string{"CLAUDE.md"}, nil, false},
		"a CLAUDE.local.md":   {readme, map[string]string{"sub/CLAUDE.local.md": "c\n"}, []string{"sub/CLAUDE.local.md"}, nil, false},
		"an AGENTS.md":        {readme, map[string]string{"AGENTS.md": "c\n"}, []string{"AGENTS.md"}, nil, false},
		"a skill":             {readme, map[string]string{skill: "---\nname: x\n---\n"}, []string{skill}, nil, false},
		"a command":           {readme, map[string]string{".claude/commands/deploy.md": "Deploy.\n"}, []string{".claude/commands/deploy.md"}, nil, false},
		"an agent":            {readme, map[string]string{".claude/agents/helper.md": "---\nname: helper\n---\n"}, []string{".claude/agents/helper.md"}, nil, false},
		"a link":              {readme, map[string]string{".claude/skills": "->../shared"}, []string{".claude/skills"}, nil, false},
		"a file that becomes a folder": {map[string]string{".claude/skills": "a\n"}, map[string]string{".claude/skills": "-", skill: "---\nname: x\n---\n"},
			[]string{".claude/skills", skill}, nil, false},
		"a link that becomes a folder": {map[string]string{".claude/skills": "->../shared"}, map[string]string{".claude/skills": "-", skill: "---\nname: x\n---\n"},
			[]string{".claude/skills", skill}, nil, false},
		"nested files": {readme, map[string]string{"sub/.claude/agents/a.md": "a\n", "sub/.mcp.json": "{}\n"},
			[]string{"sub/.claude/agents/a.md", "sub/.mcp.json"}, nil, false},
		"a skill at the start": {map[string]string{skill: "---\nname: x\n---\n"}, map[string]string{"README.md": "b\n"}, nil, nil, false},
		"a rerun whose start has the skill": {readme, map[string]string{"README.md": "b\n"},
			[]string{skill}, map[string]string{skill: "---\nname: x\n---\n"}, false},
		"a timed-out base with a skill in the commit": {map[string]string{skill: "---\nname: x\n---\n"}, map[string]string{"README.md": "b\n"},
			[]string{skill}, nil, true},
		"a timed-out base with no project file": {readme, map[string]string{"README.md": "b\n"}, nil, nil, true},
	} {
		for _, verify := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, Verify %v", name, verify), func(t *testing.T) {
				dir := t.TempDir()
				git(dir, "init", "-q", "-b", "main")
				// commit removes first, so a removed file's path can become a folder.
				commit := func(files map[string]string) string {
					var rels []string
					for rel, text := range files {
						if text == "-" {
							rels = append([]string{rel}, rels...)
						} else {
							rels = append(rels, rel)
						}
					}
					for _, rel := range rels {
						text := files[rel]
						at := filepath.Join(dir, rel)
						if err := os.MkdirAll(filepath.Dir(at), 0o755); err != nil {
							t.Fatal(err)
						}
						var err error
						switch {
						case text == "-":
							err = os.Remove(at)
						case strings.HasPrefix(text, "->"):
							err = os.Symlink(strings.TrimPrefix(text, "->"), at)
						default:
							err = os.WriteFile(at, []byte(text), 0o644)
						}
						if err != nil {
							t.Fatal(err)
						}
					}
					git(dir, "add", "-A")
					git(dir, "commit", "-q", "-m", "c")
					return git(dir, "rev-parse", "HEAD")
				}
				base := commit(c.base)
				start := base
				if c.start != nil {
					start = commit(c.start)
				}
				head := commit(c.head)
				projectBase := base
				if c.noProjectBase {
					projectBase = ""
				}
				l := &agentLedger{}
				// review is one copy step of head, as the join of a round makes it.
				review := func(head string) error {
					copied, err := reviewcopy.New(filepath.Join(t.TempDir(), "review-copy-1"))
					if err != nil {
						t.Fatal(err)
					}
					p := &reviewJoinPlan{commit: head, base: start, source: filepath.Join(dir, ".git"), copy: copied,
						project: guard.ProjectPaths(), projectBase: projectBase, verify: verify, stageSlug: "build",
						findings: &findingsRun{poster: newFindingsPoster(l), target: ledgerTarget}}
					t.Cleanup(p.removeCopy)
					var out bytes.Buffer
					if err := p.makeCopy(t.Context(), copyRun{}, spec, &out); err != nil {
						return fmt.Errorf("%w\n%s", err, out.String())
					}
					return nil
				}
				if err := review(head); err != nil {
					t.Fatalf("the copy step stopped: %v", err)
				}
				raises := l.raises()
				if len(raises) != len(c.files) {
					t.Fatalf("the raises are %+v, want one for each of %v", raises, c.files)
				}
				for i, path := range c.files {
					mark := ""
					switch text := c.head[path]; {
					case text == "-":
						mark = markRemoved
					case strings.HasPrefix(text, "->"):
						mark = markLink + git(dir, "rev-parse", head+":"+path)
					case text == "":
						mark = sha256Hex(c.base[path] + c.start[path])
					default:
						mark = sha256Hex(text)
					}
					e := raises[i]
					if e.Proof != agentFileKey(path, mark) || e.Place.File != path || e.Severity != "needs-approval" ||
						e.Source.Kind != "check" || e.Source.Name != "agent-files" || e.By != "agent-files" {
						t.Errorf("raise %d is %+v, want the file %s with the mark %s", i, e, path, mark)
					}
					why := "The change adds or changes "
					if c.noProjectBase {
						why = "qory could not read the base of the change"
					} else if mark == markRemoved {
						why = "The change removes "
					}
					if !strings.HasPrefix(e.Problem, why) {
						t.Errorf("raise %d has the problem %q, want it to start with %q", i, e.Problem, why)
					}
				}
				for _, post := range l.posts {
					if len(post.Bases) != 0 && verify {
						t.Errorf("a Verify post has the bases %+v", post.Bases)
					}
				}
				// A later round of the same commit raises nothing more.
				if err := review(head); err != nil || len(l.raises()) != len(c.files) {
					t.Errorf("a second round returned %v and the raises %+v, want no new raise", err, l.raises())
				}
			})
		}
	}
}

// TestAChangedAgentFileRaisesANewFinding: a later commit that changes the content of an
// agent file that has a finding raises a new one, with the new content's key.
func TestAChangedAgentFileRaisesANewFinding(t *testing.T) {
	gitPath, err := exec.LookPath("git")
	if err != nil {
		t.Skip("git is not installed")
	}
	path := filepath.Dir(gitPath) + ":/usr/bin:/bin"
	was := runGitContainer
	t.Cleanup(func() { runGitContainer = was })
	runGitContainer = func(ctx context.Context, c gitContainer) (int, error) {
		args := slices.Clone(c.Session.Args)
		args[1] = path
		cmd := exec.CommandContext(ctx, c.Session.Command, args...)
		cmd.Dir, cmd.Env = c.Session.Dir, []string{"PATH=" + path, "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null"}
		cmd.Stdout, cmd.Stderr = c.Output, c.Output
		var exit *exec.ExitError
		if err := cmd.Run(); errors.As(err, &exit) {
			return exit.ExitCode(), nil
		} else if err != nil {
			return -1, err
		}
		return 0, nil
	}
	dir := t.TempDir()
	git := func(args ...string) string {
		t.Helper()
		c := exec.Command("git", args...)
		c.Dir = dir
		c.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_AUTHOR_NAME=T",
			"GIT_AUTHOR_EMAIL=t@example.com", "GIT_COMMITTER_NAME=T", "GIT_COMMITTER_EMAIL=t@example.com")
		out, err := c.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	commit := func(text string) string {
		if err := os.MkdirAll(filepath.Join(dir, ".claude"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, ".claude", "settings.json"), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
		git("add", "-A")
		git("commit", "-q", "-m", "c")
		return git("rev-parse", "HEAD")
	}
	git("init", "-q", "-b", "main")
	writeTestFile(t, filepath.Join(dir, "README.md"), "a\n")
	git("add", "-A")
	git("commit", "-q", "-m", "c")
	base := git("rev-parse", "HEAD")
	l := &agentLedger{}
	spec := &runSpec{}
	spec.RunID = "r1"
	rt, _ := render.Lookup("claude")
	guard, _ := render.ReviewGuard(rt)
	for i, text := range []string{"{}\n", "{\"model\":\"x\"}\n"} {
		head := commit(text)
		copied, err := reviewcopy.New(filepath.Join(t.TempDir(), "review-copy-1"))
		if err != nil {
			t.Fatal(err)
		}
		p := &reviewJoinPlan{commit: head, base: base, source: filepath.Join(dir, ".git"), copy: copied,
			project: guard.ProjectPaths(), projectBase: base, stageSlug: "build",
			findings: &findingsRun{poster: newFindingsPoster(l), target: ledgerTarget}}
		t.Cleanup(p.removeCopy)
		var out bytes.Buffer
		if err := p.makeCopy(t.Context(), copyRun{}, spec, &out); err != nil {
			t.Fatalf("round %d stopped: %v\n%s", i+1, err, out.String())
		}
		raises := l.raises()
		if len(raises) != i+1 || raises[i].Proof != agentFileKey(".claude/settings.json", sha256Hex(text)) {
			t.Errorf("after round %d the raises are %+v, want one more for the content %q", i+1, raises, text)
		}
	}
}

// TestRemoveCopyKeepsTheReportsAndRemoveTakesAll: removeCopy removes the copy, which the
// copy session made read-only, and the working folder, and leaves the reports folder;
// remove removes the reports folder too. Both can run twice.
func TestRemoveCopyKeepsTheReportsAndRemoveTakesAll(t *testing.T) {
	under := t.TempDir()
	copied, err := reviewcopy.New(filepath.Join(under, "review-copy-2"))
	if err != nil {
		t.Fatal(err)
	}
	locked := filepath.Join(copied.Root(), "commit", "sub")
	if err := os.MkdirAll(locked, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(locked, "f"), []byte("x"), 0o444); err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{locked, filepath.Dir(locked), copied.Root()} {
		if err := os.Chmod(d, 0o555); err != nil {
			t.Fatal(err)
		}
	}
	work, reports := filepath.Join(under, "review-work-2"), filepath.Join(under, "review-reports-2")
	for _, d := range []string{work, reports} {
		if err := os.Mkdir(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	p := &reviewJoinPlan{copy: copied, work: work, reports: reports}
	p.removeCopy()
	p.removeCopy()
	if exists(copied.Root()) || exists(work) || !exists(reports) {
		t.Errorf("after removeCopy the copy is there %v, the working folder %v and the reports %v; want false, false and true",
			exists(copied.Root()), exists(work), exists(reports))
	}
	p.remove()
	if exists(reports) {
		t.Error("remove left the reports folder")
	}
	(&reviewJoinPlan{}).remove()
}

// TestAReviewJoinThatCannotRunStopsBeforeAnyFolder: a runtime other than claude, an image
// with an inner Docker daemon, a setup inside the agent's container and a run with no wall
// stop at the plan's first check, before the plan makes its copy, working folder or
// reports folder.
func TestAReviewJoinThatCannotRunStopsBeforeAnyFolder(t *testing.T) {
	for _, c := range []struct {
		name    string
		runtime string
		img     session.Image
		inside  bool
		noWall  bool
		want    string
	}{
		{"codex", "codex", session.Image{}, false, false, "qory has no argument that limits a review session's tools on codex,\n  so the review did not start" + codeUsed},
		{"nested Docker", "claude", session.Image{Docker: true}, false, false, "The run's image runs an inner Docker daemon, so the review did not start\n  A read-only review session cannot run beside it" + codeUsed},
		{"setup inside", "claude", session.Image{}, true, false, "The workflow review-changes only reads the checkout and wall.setup is inside,\n  so the review did not start\n  A setup inside runs in the agent's container, which sees the checkout read-only" + codeUsed},
		{"no wall", "claude", session.Image{}, false, true, "The workflow review-changes only reads the checkout and the run has no wall,\n  so the review did not start\n  A run with no wall mounts nothing read-only" + codeUsed},
	} {
		t.Run(c.name, func(t *testing.T) {
			parent := t.TempDir()
			in := filepath.Join(parent, "in")
			if err := os.Mkdir(in, 0o755); err != nil {
				t.Fatal(err)
			}
			spec := &runSpec{}
			if !c.noWall {
				spec.Wall = &wall.Docker{}
			}
			spec.Dir, spec.Mounts = "/checkout", []wall.Mount{{Path: "/checkout"}}
			if c.inside {
				spec.setupWhere = config.SetupInside
			}
			_, err := planReviewJoin(t.Context(), reviewJoinSetup{
				spec: spec, workflow: "review-changes", root: "/checkout", cwd: "/checkout", in: in,
				number: 2, runtime: c.runtime, img: c.img,
			})
			if err == nil || err.Error() != c.want {
				t.Errorf("the plan returned %v, want %q", err, c.want)
			}
			entries, rerr := os.ReadDir(parent)
			if rerr != nil || len(entries) != 1 {
				t.Errorf("the plan made %v beside the inputs folder (%v), want no folder", entries, rerr)
			}
		})
	}
}

// TestTheFinalCheckOfTheJoinStopsAWritableMountThatIsNotTheReportsFolder: the join's
// mounts are the working folder and the copy, read-only, and the reports folder,
// writable; another writable mount, a missing copy or working folder, or a workspace that
// is not the working folder read-only stops the join.
func TestTheFinalCheckOfTheJoinStopsAWritableMountThatIsNotTheReportsFolder(t *testing.T) {
	under := t.TempDir()
	mkdir := func(parts ...string) string {
		p := filepath.Join(append([]string{under}, parts...)...)
		if err := os.MkdirAll(p, 0o700); err != nil {
			t.Fatal(err)
		}
		return p
	}
	copied, err := reviewcopy.New(filepath.Join(under, "review-copy-2"))
	if err != nil {
		t.Fatal(err)
	}
	mkdir("review-copy-2", "commit")
	p := &reviewJoinPlan{
		copy: copied, work: mkdir("review-work-2"), reports: mkdir("review-reports-2"),
		artifacts: mkdir("checkout", ".qory", "artifacts"), home: mkdir("home"),
	}
	p.reportsMount = wall.Mount{Path: p.reports}
	good := func() session.SessionSpec {
		return session.SessionSpec{
			WorkspaceReadOnly: true, Dir: p.work,
			Mounts: []wall.Mount{
				{Path: "/cache", ReadOnly: true}, {Path: p.work, ReadOnly: true},
				{Path: copied.Commit(), ReadOnly: true}, p.reportsMount,
			},
			Written: []string{p.reports},
		}
	}
	if err := p.check(good()); err != nil {
		t.Fatalf("a join that holds the rules returned %v", err)
	}

	const writable = "A mount other than the reports folder is writable, so the review did not start"
	const workFolder = "The review's working folder is not the empty folder qory made, so the review did not start"
	const noCopy = "The review has no copy of the commit or no writable reports folder, so it did not start"
	for _, c := range []struct {
		name   string
		change func(*session.SessionSpec)
		want   string
	}{
		{"a writable cache", func(s *session.SessionSpec) { s.Mounts[0].ReadOnly = false }, writable},
		{"a writable copy", func(s *session.SessionSpec) { s.Mounts[2].ReadOnly = false }, writable},
		{"a writable working folder", func(s *session.SessionSpec) { s.Mounts[1].ReadOnly = false }, writable},
		{"a writable checkout", func(s *session.SessionSpec) { s.Mounts = append(s.Mounts, wall.Mount{Path: "/checkout"}) }, writable},
		{"a writable mount at the copy's target", func(s *session.SessionSpec) {
			s.Mounts = append(s.Mounts, wall.Mount{Path: "/other", Target: copied.Commit()})
		}, writable},
		{"no copy", func(s *session.SessionSpec) { s.Mounts = append(s.Mounts[:2], s.Mounts[3]) }, noCopy},
		{"no working folder mount", func(s *session.SessionSpec) { s.Mounts = append(s.Mounts[:1], s.Mounts[2:]...) }, workFolder},
		{"a writable workspace", func(s *session.SessionSpec) { s.WorkspaceReadOnly = false }, workFolder},
		{"another working folder", func(s *session.SessionSpec) { s.Dir = "/checkout" }, workFolder},
		{"a writable place that holds the reports", func(s *session.SessionSpec) { s.Written = append(s.Written, under) },
			"The review's reports folder lies in a folder that the session can write, so the review did not start"},
	} {
		join := good()
		c.change(&join)
		if err := p.check(join); !hasStop(err, c.want) {
			t.Errorf("%s: returned %v, want %q", c.name, err, c.want)
		}
	}
}

// TestReviewStopWrapsLine1AtTheLastCommaSo: line 1 with "qory run: " and, for a text of
// one line, codeUsed has at most 100 characters, so a line of 100 stays and a line of 101
// goes on after its last ", so "; a comma before it, in a path or a clause, never wraps. A
// detail is line 2 with no full stop at its end, and an empty detail makes no line 2.
func TestReviewStopWrapsLine1AtTheLastCommaSo(t *testing.T) {
	// cause makes a cause of n characters that has a clause with a comma before its last
	// ", so ".
	cause := func(n int) string {
		const tail = ", so the review did not start"
		head := "The absolute, clean path is " + strings.Repeat("x", n-len("The absolute, clean path is ")-len(tail)) + tail
		if len(head) != n {
			t.Fatalf("made %d characters, want %d", len(head), n)
		}
		return head
	}
	wrapped := func(c string) string {
		i := strings.LastIndex(c, ", so ")
		return c[:i+1] + "\n  " + c[i+2:]
	}
	oneLine := 100 - len("qory run: ") - len(codeUsed)
	withDetail := 100 - len("qory run: ")
	for name, c := range map[string]struct {
		cause, detail, want string
	}{
		"100 characters, no detail":    {cause(oneLine), "", cause(oneLine) + codeUsed},
		"101 characters, no detail":    {cause(oneLine + 1), "", wrapped(cause(oneLine+1)) + codeUsed},
		"100 characters, a detail":     {cause(withDetail), "The value is x", cause(withDetail) + "\n  The value is x" + codeUsed},
		"101 characters, a detail":     {cause(withDetail + 1), "The value is x", wrapped(cause(withDetail+1)) + "\n  The value is x" + codeUsed},
		"a detail with a full stop":    {"The review stopped", "x exists.", "The review stopped\n  x exists" + codeUsed},
		"a detail with two full stops": {"The review stopped", "x exists..", "The review stopped\n  x exists." + codeUsed},
		"an empty detail":              {"The review stopped", "", "The review stopped" + codeUsed},
		"a detail of one full stop":    {"The review stopped", ".", "The review stopped" + codeUsed},
		"no ', so ' in a long line":    {strings.Repeat("a, b ", 25), "", strings.Repeat("a, b ", 25) + codeUsed},
	} {
		if got := reviewStop(c.cause, c.detail).Error(); got != c.want {
			t.Errorf("%s: reviewStop returned %q, want %q", name, got, c.want)
		}
	}
}

// TestAFolderOfTheCopyThatCannotBeMadeIsAStopOfTheJoin: the error of the mkdir is the
// detail of a stop with the cause of text 65, not a bare error.
func TestAFolderOfTheCopyThatCannotBeMadeIsAStopOfTheJoin(t *testing.T) {
	under := t.TempDir()
	// A folder that is a file makes the mkdir fail with "not a directory".
	if err := os.WriteFile(filepath.Join(under, "file"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := reviewcopy.New(filepath.Join(under, "file", "review-copy-2"))
	got := reviewCopyStop(err)
	var detail string
	if got != nil {
		_, detail, _ = strings.Cut(got.Error(), "\n  ")
	}
	if want := "Making the folder of the commit's copy failed, so the review did not start\n  "; got == nil || !strings.HasPrefix(got.Error(), want) || !strings.Contains(detail, "not a directory") || !strings.HasSuffix(got.Error(), codeUsed) {
		t.Errorf("a copy folder that cannot be made returned %q, want %q, the error and the code line", got, want)
	}
}

// TestAMissingGitFolderStopsWithThatCause: a checkout with no .git folder stops with that
// cause, and a .git that is a file keeps the cause of a link or a file.
func TestAMissingGitFolderStopsWithThatCause(t *testing.T) {
	dir := t.TempDir()
	branch := &preparation.WorkBranch{Repositories: []preparation.WorkRepository{{Dir: "."}}}
	_, _, _, err := reviewTarget(branch, dir)
	want := "The checkout has no .git folder, so the review did not start\n  The review reads the commit from " + strconv.Quote(filepath.Join(dir, ".git")) + codeUsed
	if err == nil || err.Error() != want {
		t.Errorf("a missing .git returned %q, want %q", err, want)
	}
	if err := os.WriteFile(filepath.Join(dir, ".git"), []byte("gitdir: x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, _, _, err = reviewTarget(branch, dir)
	want = "The checkout's .git is a link or a file, so the review did not start\n  The review reads the commit from " + strconv.Quote(filepath.Join(dir, ".git")) + codeUsed
	if err == nil || err.Error() != want {
		t.Errorf("a .git file returned %q, want %q", err, want)
	}
}

// TestCommittedAtPushReadsOnlyTheStartOfALongMessage: a pushed commit whose message is
// "Changes left by run N" and 200 KiB long is still read, since only its header and the
// start of the message count, and a commit that git cannot read is false.
func TestCommittedAtPushReadsOnlyTheStartOfALongMessage(t *testing.T) {
	dir := t.TempDir()
	git := func(args ...string) string {
		t.Helper()
		c := exec.Command("git", args...)
		c.Dir = dir
		c.Env = []string{
			"PATH=" + os.Getenv("PATH"), "HOME=" + dir, "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null",
			"GIT_AUTHOR_NAME=T", "GIT_AUTHOR_EMAIL=t@example.test", "GIT_COMMITTER_NAME=T", "GIT_COMMITTER_EMAIL=t@example.test",
		}
		out, err := c.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	git("init", "--quiet")
	git("commit", "--quiet", "--allow-empty", "-m", "Work of the agent")
	parent := git("rev-parse", "HEAD")
	message := filepath.Join(t.TempDir(), "message")
	if err := os.WriteFile(message, []byte(fmt.Sprintf(textChangesLeft, 1)+"\n\n"+strings.Repeat("long line of text\n", 12000)), 0o644); err != nil {
		t.Fatal(err)
	}
	git("commit", "--quiet", "--allow-empty", "-F", message)
	head := git("rev-parse", "HEAD")
	source := filepath.Join(dir, ".git")
	if !committedAtPush(t.Context(), source, head, parent) {
		t.Error("a long message was not read")
	}
	if committedAtPush(t.Context(), source, headA, parent) {
		t.Error("a commit that git cannot read counts as a push of changes")
	}
}

// cutDetail is detail as a stop shows it: cut after a fixed number of characters with
// "...", and with one full stop less, as reviewStop trims the detail.
func cutDetail(detail string) string {
	return strings.TrimSuffix(integration.Printable(detail), ".")
}

// modesStopText is the text of a stop for a failed change of a mode, with its detail.
func modesStopText(detail string) string {
	return "qory could not set the modes of the review's folders, so the review did not start\n  " + cutDetail(detail) + codeUsed
}

// removeOnDownload is a download hook that removes the file at path, which the build
// report's writer has open, and lets the download go on.
func removeOnDownload(t *testing.T, path string) func(http.ResponseWriter) bool {
	return func(http.ResponseWriter) bool {
		if err := os.Remove(path); err != nil {
			t.Error(err)
		}
		return false
	}
}

// TestAFailedChmodOfTheBuildReportIsAStopOfTheJoin (text 66): the file of the build report
// is gone when buildReport sets its mode, so the chmod fails with "no such file". The stop
// has the cause of text 66, the error of the chmod as its detail and the code line, and it
// is the same text when inputs returns it. The chmods of the folders in inputs and in
// buildReport follow their mkdir at once, so no test reaches them without a seam.
func TestAFailedChmodOfTheBuildReportIsAStopOfTheJoin(t *testing.T) {
	const stage = "st1"
	version := reportVersion{"v1", 1, "2026-11-22T10:00:01Z", stage, false, false, []string{"report.md"}}

	t.Run("the report file, from buildReport", func(t *testing.T) {
		dir := filepath.Join(t.TempDir(), "build-report")
		path := filepath.Join(dir, "report.md")
		p := &reviewJoinPlan{client: buildReportClientWith(t, removeOnDownload(t, path), version), stage: stage}
		got, err := stageFileOf(t, p, dir, "build-report", "build report")
		want := modesStopText("chmod " + path + ": no such file or directory")
		if got != "" || err == nil || err.Error() != want {
			t.Errorf("buildReport returned %q and %q, want no path and %q", got, err, want)
		}
	})

	t.Run("the report file, through inputs", func(t *testing.T) {
		under := t.TempDir()
		in := filepath.Join(under, "in")
		if err := os.Mkdir(in, 0o755); err != nil {
			t.Fatal(err)
		}
		copied, err := reviewcopy.New(filepath.Join(under, "review-copy-2"))
		if err != nil {
			t.Fatal(err)
		}
		suiteFile := filepath.Join(under, "suite-result.json")
		for _, f := range []string{suiteFile, copied.Diff()} {
			if err := os.WriteFile(f, []byte("{}\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		path := filepath.Join(in, reviewInputsDir, "build-report", "report.md")
		p := &reviewJoinPlan{
			client: buildReportClientWith(t, removeOnDownload(t, path), version), stage: stage,
			commit: headB, suiteFile: suiteFile, copy: copied,
		}
		_, err = p.inputs(t.Context(), in)
		want := modesStopText("chmod " + path + ": no such file or directory")
		if err == nil || err.Error() != want {
			t.Errorf("inputs returned %q, want %q", err, want)
		}
	})
}

// TestAFailedFetchOfTheBuildReportShowsOnlyTheUnderlyingError (text 11): the detail of the
// stop is the error of the download, or the error of the open that made the file fail,
// with no "Check <path>. Making the file failed" of writeFresh in front of it.
func TestAFailedFetchOfTheBuildReportShowsOnlyTheUnderlyingError(t *testing.T) {
	const (
		stage = "st1"
		line1 = "Fetching the build report failed, so the review did not start\n  "
	)

	t.Run("the download fails", func(t *testing.T) {
		version := reportVersion{"v1", 1, "2026-11-22T10:00:01Z", stage, false, false, []string{"report.md"}}
		client := buildReportClientWith(t, func(w http.ResponseWriter) bool {
			http.Error(w, "storage is down", http.StatusInternalServerError)
			return true
		}, version)
		p := &reviewJoinPlan{client: client, stage: stage}
		dir := filepath.Join(t.TempDir(), "build-report")
		_, err := stageFileOf(t, p, dir, "build-report", "build report")
		want := line1 + "Check the logs of the run's gateway. GET /artifacts/v1/files/report.md returned 500" + codeUsed
		if err == nil || err.Error() != want {
			t.Errorf("a failed download returned %q, want %q", err, want)
		}
	})

	t.Run("the file cannot be opened", func(t *testing.T) {
		// A folder whose path is a few bytes short of the longest path that a mkdir
		// accepts, so the open of a file of 255 bytes in it fails with ENAMETOOLONG.
		dir := nearLongestPath(t)
		name := strings.Repeat("r", runapi.MaxFilename)
		version := reportVersion{"v1", 1, "2026-11-22T10:00:01Z", stage, false, false, []string{name}}
		p := &reviewJoinPlan{client: buildReportClient(t, version), stage: stage}
		_, err := stageFileOf(t, p, dir, "build-report", "build report")
		// The path is long, so the cut drops the end of the error, which is ENAMETOOLONG.
		want := line1 + cutDetail("open "+filepath.Join(dir, name)+": "+syscall.ENAMETOOLONG.Error()) + codeUsed
		if err == nil || err.Error() != want {
			t.Errorf("a file that cannot be opened returned %q, want %q", err, want)
		}
	})
}

// nearLongestPath is a path of a folder that does not exist yet, whose parent exists and
// whose mkdir succeeds, with a length that is within 100 bytes of the longest path that
// the system accepts. It makes nested folders of 100 bytes each until a mkdir fails with
// ENAMETOOLONG.
func nearLongestPath(t *testing.T) string {
	t.Helper()
	deepest := t.TempDir()
	for {
		next := filepath.Join(deepest, strings.Repeat("d", 100))
		err := os.Mkdir(next, 0o755)
		if errors.Is(err, syscall.ENAMETOOLONG) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		deepest = next
	}
	// A short name below the deepest folder is the last one that can still be made.
	for _, name := range []string{"b", ""} {
		dir := filepath.Join(deepest, name)
		if name == "" {
			dir = filepath.Join(filepath.Dir(deepest), "b")
		}
		if err := os.Mkdir(dir, 0o755); err == nil {
			if err := os.Remove(dir); err != nil {
				t.Fatal(err)
			}
			return dir
		}
	}
	t.Fatal("no folder near the longest path can be made")
	return ""
}

// TestMakeCopyOfAVerifySessionComparesTheHeadOfTheCheckoutWithTheCommit: a copy session
// that read the HEAD of the checkout at the commit of the plan ends well, and one that
// read another id stops the review with both ids; a session of a plan with no verify reads
// no HEAD, so the copy session does not write the file.
func TestMakeCopyOfAVerifySessionComparesTheHeadOfTheCheckoutWithTheCommit(t *testing.T) {
	was := runGitContainer
	t.Cleanup(func() { runGitContainer = was })
	spec := &runSpec{}
	spec.RunID = "r1"

	run := func(verify bool, head string) error {
		p := copyPlan(t)
		p.verify = verify
		var args []string
		runGitContainer = func(_ context.Context, c gitContainer) (int, error) {
			args = c.Session.Args
			root := p.copy.Root()
			state := filepath.Join(root, "state")
			for _, d := range []string{state, p.copy.Commit()} {
				if err := os.MkdirAll(d, 0o755); err != nil {
					return -1, err
				}
			}
			for path, text := range map[string]string{
				filepath.Join(state, "done"): "ok\n", filepath.Join(state, "left-out"): "",
				filepath.Join(root, "commit.diff"): "diff\n", filepath.Join(state, "head"): head + "\n",
				filepath.Join(state, "changed"): "",
			} {
				if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
					return -1, err
				}
			}
			return 0, nil
		}
		err := p.makeCopy(t.Context(), copyRun{}, spec, &bytes.Buffer{})
		if got := slices.Contains(args, "head"); got != verify {
			t.Errorf("verify %v: the copy session's arguments are %q", verify, args)
		}
		return err
	}
	if err := run(true, headB); err != nil {
		t.Errorf("a checkout at the commit returned %v", err)
	}
	err := run(true, headA)
	if !hasStop(err, "The checkout's HEAD is not the commit the review reads, so the review did not start") ||
		!strings.Contains(err.Error(), headA) || !strings.Contains(err.Error(), headB) {
		t.Errorf("a checkout at another commit returned %v", err)
	}
	if err := run(false, headA); err != nil {
		t.Errorf("a review join, whose HEAD is not read, returned %v", err)
	}
}

func TestCheckWallUserStopsAnotherUidAndKeepsAnyGid(t *testing.T) {
	defer func(before func() int) { qoryUID = before }(qoryUID)
	qoryUID = func() int { return 501 }
	for _, c := range []struct {
		user string
		stop bool
	}{
		{"", false}, {"501", false}, {"501:501", false}, {"501:0", false}, {"501:20", false},
		{"1000", true}, {"1000:501", true}, {"0:0", true}, {"qory", true}, {"501:", true},
		{"501:qory", true}, {"-501", true},
	} {
		err := checkWallUser(&runSpec{OpenSpec: session.OpenSpec{Wall: &wall.Docker{User: c.user}}})
		if (err != nil) != c.stop {
			t.Errorf("wall.user %q: error %v, want a stop: %v", c.user, err, c.stop)
		}
		if err != nil {
			want := "The wall's user is not qory's user, so the review did not start"
			if first, _, _ := strings.Cut(err.Error(), "\n"); !strings.HasPrefix(first, want) {
				t.Errorf("wall.user %q: line 1 is %q, want it to start with %q", c.user, first, want)
			}
		}
	}
	if err := checkWallUser(&runSpec{}); err != nil {
		t.Errorf("a run with no Docker wall: %v", err)
	}
}

// TestTheReviewReadsEachChangeRequestsFolder: the review reads the folder of each change
// request other than the working folder from its own git folder, mounts its copy read-only,
// lists it in qory.review_session.repositories with its diff, and removes its copy. A folder
// with no git folder, and an entry whose commit is not a full commit id, stop the review.
func TestTheReviewReadsEachChangeRequestsFolder(t *testing.T) {
	cwd := t.TempDir()
	dir := ".qory/change-requests/r-35"
	if err := os.MkdirAll(filepath.Join(cwd, filepath.FromSlash(dir), ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	head, start := strings.Repeat("a", 40), strings.Repeat("b", 40)
	branch := &preparation.WorkBranch{Repositories: []preparation.WorkRepository{
		{Dir: ".", Commit: strings.Repeat("c", 40)},
		{Dir: ".qory/repositories/acme/lib", ReadOnly: true},
		{Dir: dir, Listed: true, Name: "r-35", Commit: head, Start: start},
	}}
	listed, err := listedReviews(branch, cwd)
	want := []listedReview{{name: "r-35", dir: dir, commit: head, base: start, source: filepath.Join(cwd, dir, ".git")}}
	if err != nil || !reflect.DeepEqual(listed, want) {
		t.Fatalf("the folders are %+v, %v\nwant %+v", listed, err, want)
	}
	gone := &preparation.WorkBranch{Repositories: []preparation.WorkRepository{{Dir: ".qory/change-requests/r-36", Listed: true, Name: "r-36"}}}
	if _, err := listedReviews(gone, cwd); err == nil || !strings.Contains(err.Error(), "no .git folder") {
		t.Errorf("a folder with no git folder: %v", err)
	}

	under := t.TempDir()
	copied, err := reviewcopy.New(filepath.Join(under, "review-copy-2-cr-r-35"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(copied.Diff(), []byte("diff\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	listed[0].copy = copied
	p := &reviewJoinPlan{listed: listed}
	inputs := filepath.Join(under, "in")
	if err := os.Mkdir(inputs, 0o755); err != nil {
		t.Fatal(err)
	}
	r, err := p.withListed(reviewSessionInputs{}, nil, inputs)
	diff := filepath.Join(inputs, "commit-r-35.diff")
	wantRepo := []reviewRepository{{Name: "r-35", Folder: dir, Base: start, Commit: head, CommitFolder: copied.Commit(), Diff: diff}}
	if err != nil || !reflect.DeepEqual(r.ReviewSession.Repositories, wantRepo) {
		t.Errorf("the repositories are %+v, %v\nwant %+v", r.ReviewSession.Repositories, err, wantRepo)
	}
	if data, err := os.ReadFile(diff); err != nil || string(data) != "diff\n" {
		t.Errorf("the folder's diff in the inputs is %q, %v", data, err)
	}
	if got := p.readPlaces(); !reflect.DeepEqual(got, []string{copied.Commit()}) {
		t.Errorf("the session reads %v, want the folder's copy", got)
	}
	if ro := p.workspace().readOnly; len(ro) != 1 || ro[0].Path != copied.Commit() || !ro[0].ReadOnly {
		t.Errorf("the read-only mounts are %+v, want the folder's copy", ro)
	}
	bad := p.listed[0]
	bad.commit = "main"
	if _, err := (&reviewJoinPlan{listed: []listedReview{bad}}).withListed(reviewSessionInputs{}, nil, t.TempDir()); err == nil || !strings.Contains(err.Error(), "not a full commit id") {
		t.Errorf("a commit that is no commit id: %v", err)
	}
	p.removeCopy()
	if exists(copied.Root()) {
		t.Error("removeCopy left the folder's copy")
	}
}
