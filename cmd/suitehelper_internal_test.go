package cmd

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/qoryai/forager/event"
	"github.com/qoryai/forager/session"
	"github.com/qoryai/forager/sink"
	"github.com/qoryai/integrations/contracts"

	"github.com/qoryai/qory/internal/runapi"
	"github.com/qoryai/qory/internal/stack"
	"github.com/qoryai/qory/internal/suite"
	"github.com/qoryai/qory/internal/verdictformat"
)

// commandsHeader is the header of a Commands table with the Result format column.
const commandsHeader = "| Kind | Command | Test files | Result file | Result format | Source |\n|---|---|---|---|---|---|\n"

const buildPlanText = "# Build plan\n\n## Commands\n\n" + commandsHeader +
	"| targeted | `go test ./a` | `a_test.go` | `t.xml` | junit | s |\n| full | `make test` | none | `junit.xml` | junit | s |\n"

// fakeAPI is a run API for a run r1: the artifact index and the files of the versions it has,
// and the verdicts that were posted to it.
type fakeAPI struct {
	t   *testing.T
	srv *httptest.Server

	mu       sync.Mutex
	versions []fakeVersion
	// verdictStatus is the status POST verdict returns, 201 when 0, and verdictDelay is how
	// long it takes before it returns.
	verdictStatus int
	verdictDelay  time.Duration
	// failFiles is whether a request for the file of a version answers 500.
	failFiles  bool
	posted     []string
	indexCalls int
	// stage is the stage object of GET work-item, stage Build in round 1 of 2 when empty.
	stage string
}

type fakeVersion struct {
	artifact, name string
	number         int
	runID          string
	cancelled      bool
	withdrawn      bool
	// approved is whether a gate approved this version of its artifact.
	approved      bool
	file, content string
}

func newFakeAPI(t *testing.T) *fakeAPI {
	t.Helper()
	f := &fakeAPI{t: t}
	f.srv = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeAPI) base() string { return f.srv.URL + "/v1/runs/r1" }

// add makes a version that run runID wrote.
func (f *fakeAPI) add(v fakeVersion) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.versions = append(f.versions, v)
}

// withPlan adds the build plan with text, as the work item's launch plan.
func (f *fakeAPI) withPlan(text string) {
	f.add(fakeVersion{artifact: "build-plan", name: "main", number: 1, runID: "r0", file: "build-plan.md", content: text})
}

func (f *fakeAPI) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	path := strings.TrimPrefix(r.URL.Path, "/v1/runs/r1")
	switch {
	case r.Method == http.MethodGet && path == "/artifacts":
		f.indexCalls++
		type file struct {
			Filename string `json:"filename"`
			Size     int    `json:"size"`
			SHA256   string `json:"sha256"`
		}
		type version struct {
			ID        string        `json:"id"`
			Number    int           `json:"number"`
			Writer    runapi.Writer `json:"writer"`
			Cancelled bool          `json:"cancelled"`
			Withdrawn bool          `json:"withdrawn"`
			Files     []file        `json:"files"`
		}
		type artifact struct {
			Type     string    `json:"type"`
			Name     string    `json:"name"`
			Newest   int       `json:"newest_version"`
			Approved *string   `json:"approved_version"`
			Versions []version `json:"versions"`
		}
		var order []string
		by := map[string]*artifact{}
		for _, v := range f.versions {
			key := v.artifact + "/" + v.name
			a := by[key]
			if a == nil {
				a = &artifact{Type: v.artifact, Name: v.name}
				by[key] = a
				order = append(order, key)
			}
			sum := sha256.Sum256([]byte(v.content))
			id := fmt.Sprintf("%s-%s-%d", v.artifact, v.name, v.number)
			if v.approved {
				a.Approved = &id
			}
			a.Versions = append(a.Versions, version{
				ID: id, Number: v.number,
				Writer:    runapi.Writer{Kind: "run", RunID: v.runID},
				Cancelled: v.cancelled, Withdrawn: v.withdrawn,
				Files: []file{{v.file, len(v.content), hex.EncodeToString(sum[:])}},
			})
			a.Newest = max(a.Newest, v.number)
		}
		out := struct {
			Version   int         `json:"version"`
			Artifacts []*artifact `json:"artifacts"`
		}{Version: 1}
		for _, key := range order {
			out.Artifacts = append(out.Artifacts, by[key])
		}
		_ = json.NewEncoder(w).Encode(out)
	case r.Method == http.MethodGet && strings.Contains(path, "/files/") && f.failFiles:
		http.Error(w, "down", http.StatusInternalServerError)
	case r.Method == http.MethodGet && strings.Contains(path, "/files/"):
		for _, v := range f.versions {
			if strings.HasPrefix(path, fmt.Sprintf("/artifacts/%s-%s-%d/files/", v.artifact, v.name, v.number)) {
				_, _ = io.WriteString(w, v.content)
				return
			}
		}
		http.NotFound(w, r)
	case r.Method == http.MethodGet && path == "/work-item":
		stage := cmp.Or(f.stage, `{"id":"st_8w3k0q9t2v","name":"Build","slug":"build","round":1,"rounds":2}`)
		_, _ = fmt.Fprintf(w, `{"version":1,"work_item":{"id":"w","number":1},"run":{"id":"r1"},"stage":%s,"inputs":[],"outputs":[],"verdict":null,"pushed_commits":[]}`, stage)
	case r.Method == http.MethodPost && path == "/verdict":
		body, _ := io.ReadAll(r.Body)
		f.posted = append(f.posted, string(body))
		time.Sleep(f.verdictDelay)
		if f.verdictStatus != 0 {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(f.verdictStatus)
			_, _ = io.WriteString(w, `{"version":1,"error":"unavailable","message":"try later"}`)
			return
		}
		w.WriteHeader(http.StatusCreated)
		_, _ = io.WriteString(w, `{"version":1,"artifact":{"type":"verdict","name":"main","version":{"id":"v","number":9}}}`)
	default:
		http.NotFound(w, r)
	}
}

// fullSuiteMember is the member full_suite of a posted verdict, which has no object in it.
var fullSuiteMember = regexp.MustCompile(`,"full_suite":(\{[^{}]*\})`)

// verdicts are the posted verdicts without their full_suite, which [fakeAPI.suites] has.
func (f *fakeAPI) verdicts() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for _, body := range f.posted {
		out = append(out, fullSuiteMember.ReplaceAllString(body, ""))
	}
	return out
}

// suites is full_suite of each posted verdict, "" for a verdict with none.
func (f *fakeAPI) suites() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for _, body := range f.posted {
		member := ""
		if m := fullSuiteMember.FindStringSubmatch(body); m != nil {
			member = m[1]
		}
		out = append(out, member)
	}
	return out
}

// apiRun is an opened run whose run API is api, with the folder dir.
type apiRun struct {
	openedRun
	api *fakeAPI
	dir string
	// client is the run API's HTTP client, http.DefaultClient when nil.
	client *http.Client
}

func (r apiRun) RunAPI() (*http.Client, string, error) {
	if r.client != nil {
		return r.client, r.api.base(), nil
	}
	return http.DefaultClient, r.api.base(), nil
}
func (r apiRun) Dir() string          { return r.dir }
func (r apiRun) Image() session.Image { return session.Image{Ref: "example.test/build:1"} }

// helperRun is a suiteRun for a workspace and a run folder, the lines it said, and the api.
type helperRun struct {
	*suiteRun
	api       *fakeAPI
	said      *[]string
	workspace string
	runDir    string
}

const (
	suiteSHA    = "0123456789abcdef0123456789abcdef01234567"
	redResult   = `<testsuite><testcase name="a"/><testcase name="b"><failure/></testcase></testsuite>`
	greenResult = `<testsuite><testcase name="a"/><testcase name="b"/></testsuite>`
	bodyChanges = `{"verdict":"changes-requested","points":[{"text":"The full suite failed: 1 of 2 tests failed.","action":"run_again"}]}`
)

// newHelper is the suiteRun of a run whose session exited, with a fake run API.
func newHelper(t *testing.T) helperRun {
	t.Helper()
	api := newFakeAPI(t)
	var said []string
	var mu sync.Mutex
	dir, runDir := t.TempDir(), t.TempDir()
	r := &suiteRun{
		run: apiRun{api: api, dir: runDir}, runID: "r1", minutes: 7, dir: dir,
		full: suite.Full{Command: "make test", ResultFile: "junit.xml", Format: "junit"},
		said: func(line string) { mu.Lock(); said = append(said, line); mu.Unlock() },
	}
	return helperRun{r, api, &said, dir, runDir}
}

// state writes the files of the script's end to the workspace: the status file and, when
// result is not "", the result copy.
func (h helperRun) state(t *testing.T, status, result string) {
	t.Helper()
	folder := filepath.Join(h.workspace, suite.StateFolder)
	if err := os.MkdirAll(folder, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(folder, "status"), []byte(status+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if result != "" {
		if err := os.WriteFile(filepath.Join(folder, "result"), []byte(result), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// after runs the helper as run.go does with the after step's end, no stop and no limit.
func (h helperRun) after(end *session.AfterResult, out session.Outcome) (session.Outcome, error) {
	var res *session.Result
	if end != nil {
		res = &session.Result{After: end}
	}
	return h.suiteRun.after(context.Background(), context.Background(), time.Time{}, res, out)
}

// succeeded is the outcome of a session that succeeded.
var succeeded = session.Outcome{State: event.StateSucceeded}

// ranRed is the end of a suite whose command ran and wrote red counts and exited 1.
func ranRed(t *testing.T, h helperRun) *session.AfterResult {
	h.state(t, "ran "+suiteSHA, redResult)
	return &session.AfterResult{Step: 2, State: event.StateFailed, ExitCode: 1}
}

// TestARedSuitePostsChangesRequestedAfterTheSessionAndTheRunSucceeds: a suite that ends red
// posts one changes-requested verdict with one point, over a passed verdict and over none, and
// the run closes as its session did: it does not end failed, and qory run exits 0.
func TestARedSuitePostsChangesRequestedAfterTheSessionAndTheRunSucceeds(t *testing.T) {
	for _, c := range []struct {
		name  string
		agent []fakeVersion
	}{
		{"no verdict", nil},
		{"a passed verdict", []fakeVersion{{artifact: "verdict", name: "main", number: 1, runID: "r1", file: "verdict.json", content: `{"verdict":"passed"}`}}},
		{"an escalate of an earlier run only", []fakeVersion{
			{artifact: "verdict", name: "main", number: 1, runID: "r0", file: "verdict.json", content: `{"verdict":"escalate","points":[{"text":"x","action":"answer","question":"q1"}]}`},
		}},
		{"a cancelled escalate of this run", []fakeVersion{
			{artifact: "verdict", name: "main", number: 1, runID: "r1", cancelled: true, file: "verdict.json", content: `{"verdict":"escalate","points":[{"text":"x","action":"run_again"}]}`},
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			h := newHelper(t)
			for _, v := range c.agent {
				h.api.add(v)
			}
			// The run's events are local and the step had no refusal: the point has one line.
			writeEvents(t, h.runDir, afterStarted(3, 2), afterExited(4, 2))
			got, err := h.after(ranRed(t, h), succeeded)
			if err != nil || got != succeeded {
				t.Errorf("outcome %+v, error %v, want the session's outcome", got, err)
			}
			if posted := h.api.verdicts(); len(posted) != 1 || posted[0] != bodyChanges {
				t.Errorf("posted %q, want one %s", posted, bodyChanges)
			}
		})
	}
}

// TestAGreenSuiteAndASkippedSuitePostNothing: neither reads the artifact index, and a suite
// that did not run and a session that did not succeed post nothing either. The agent's verdict,
// of a kind that this qory does not know, stands unchanged.
func TestAGreenSuiteAndASkippedSuitePostNothing(t *testing.T) {
	for _, c := range []struct {
		name    string
		status  string
		result  string
		end     *session.AfterResult
		session session.Outcome
	}{
		{"green", "ran " + suiteSHA, greenResult, &session.AfterResult{Step: 2, State: event.StateSucceeded}, succeeded},
		{"skipped", "skipped", "", &session.AfterResult{Step: 2, State: event.StateSucceeded}, succeeded},
		{"skipped tests", "ran " + suiteSHA, `<testsuite><testcase name="a"><skipped/></testcase></testsuite>`, &session.AfterResult{Step: 2, State: event.StateSucceeded}, succeeded},
		{"a failed session", "ran " + suiteSHA, redResult, &session.AfterResult{Step: 2, State: event.StateFailed, ExitCode: 1}, session.Outcome{State: event.StateFailed, ExitCode: 3}},
	} {
		t.Run(c.name, func(t *testing.T) {
			h := newHelper(t)
			h.api.add(fakeVersion{artifact: "verdict", name: "main", number: 1, runID: "r1", file: "verdict.json", content: `{"verdict":"approve-spend","points":[{"text":"Approve the spend.","action":"approve_spend"}]}`})
			if c.status != "" {
				h.state(t, c.status, c.result)
			}
			got, err := h.after(c.end, c.session)
			if err != nil || got != c.session {
				t.Errorf("outcome %+v, error %v", got, err)
			}
			if posted := h.api.verdicts(); len(posted) != 0 {
				t.Errorf("posted %q", posted)
			}
			if h.api.indexCalls != 0 {
				t.Errorf("the helper read the artifact index %d times", h.api.indexCalls)
			}
		})
	}
}

// TestTheFirstLineOfThePointFollowsHowTheSuiteEnded: each end of a red suite has its first line:
// 0 tests, unreadable counts, totals that do not match, the cap and a script that never started.
func TestTheFirstLineOfThePointFollowsHowTheSuiteEnded(t *testing.T) {
	for _, c := range []struct {
		name, status, result string
		end                  session.AfterResult
		want                 string
	}{
		{"0 tests", "ran " + suiteSHA, `<testsuite tests="0"/>`, session.AfterResult{State: event.StateSucceeded}, "The full suite ran 0 tests, so it proves nothing."},
		{"unreadable counts", "ran " + suiteSHA, "tests: 4 passed", session.AfterResult{State: event.StateFailed, ExitCode: 2}, "The full suite failed: its command exited with status 2."},
		{"no result file", "ran " + suiteSHA, "", session.AfterResult{State: event.StateFailed, ExitCode: 5}, "The full suite failed: its command exited with status 5."},
		{"totals that do not match", "ran " + suiteSHA, `<testsuite tests="9"><testcase/></testsuite>`, session.AfterResult{State: event.StateSucceeded}, "The full suite failed: the totals of its result file do not match its testcases."},
		{"the cap", "ran " + suiteSHA, "", session.AfterResult{State: event.StateCancelled, Reason: event.ReasonTimeout, ExitCode: 143}, "The full suite did not finish: the after step reached its limit of 7 minutes."},
	} {
		t.Run(c.name, func(t *testing.T) {
			h := newHelper(t)
			if c.status != "" {
				h.state(t, c.status, c.result)
			}
			end := c.end
			end.Step = 2
			writeEvents(t, h.runDir, afterStarted(3, 2), afterExited(4, 2))
			got, err := h.after(&end, succeeded)
			if err != nil || got != succeeded {
				t.Errorf("outcome %+v, error %v, want the session's outcome", got, err)
			}
			want := `{"verdict":"changes-requested","points":[{"text":"` + c.want + `","action":"run_again"}]}`
			if posted := h.api.verdicts(); len(posted) != 1 || posted[0] != want {
				t.Errorf("posted %q, want %s", posted, want)
			}
		})
	}
}

// afterStarted and afterExited are the lines of the events file for the after step number n.
func afterStarted(seq, n int) string {
	return fmt.Sprintf(`{"type":"dev.qory.run.step_started","sequence":"%010d","data":{"step":%d,"name":"after","kind":"after"}}`, seq, n)
}

func afterExited(seq, n int) string {
	return fmt.Sprintf(`{"type":"dev.qory.run.step_exited","sequence":"%010d","data":{"step":%d,"state":"failed","exit_code":1}}`, seq, n)
}

func refusedEvent(seq int, host, decision string) string {
	return fmt.Sprintf(`{"type":"dev.qory.run.egress","sequence":"%010d","data":{"host":%q,"port":443,"method":"CONNECT","decision":%q}}`, seq, host, decision)
}

func writeEvents(t *testing.T, runDir string, lines ...string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(runDir, "events.jsonl"), []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}

// TestARefusedHostIsNamedInThePoint: the first line of the point of a red suite has the refused
// host when the run's events have one in the after step, and the fix is the second line when
// the step had a denial or the events are not local.
func TestARefusedHostIsNamedInThePoint(t *testing.T) {
	for _, c := range []struct {
		name   string
		events []string
		text   string
		fix    string
	}{
		{"one host", []string{afterStarted(3, 2), refusedEvent(4, "registry.example", "denied"), afterExited(5, 2)},
			"Allow registry.example in the run's policy, or change the suite: it failed after the refusal.", textPointDenied},
		{"three hosts", []string{afterStarted(3, 2), refusedEvent(4, "a.example", "denied"), refusedEvent(5, "b.example", "denied"), refusedEvent(6, "c.example", "denied"), afterExited(7, 2)},
			"Allow a.example and 2 more in the run's policy, or change the suite: it failed after the refusals.", textPointDenied},
		{"a refusal before the step", []string{refusedEvent(1, "early.example", "denied"), afterStarted(3, 2), afterExited(5, 2)},
			"The full suite failed: 1 of 2 tests failed.", ""},
		{"a refusal after the step", []string{afterStarted(3, 2), afterExited(5, 2), refusedEvent(6, "late.example", "denied")},
			"The full suite failed: 1 of 2 tests failed.", ""},
		{"an allowed connection", []string{afterStarted(3, 2), refusedEvent(4, "ok.example", "allowed"), afterExited(5, 2)},
			"The full suite failed: 1 of 2 tests failed.", ""},
		{"a denial of a host with no valid name", []string{afterStarted(3, 2), refusedEvent(4, "bad host", "denied"), afterExited(5, 2)},
			"The full suite failed: 1 of 2 tests failed.", textPointDenied},
		{"events that are not local", nil,
			"The full suite failed: 1 of 2 tests failed.", textPointDenied},
	} {
		t.Run(c.name, func(t *testing.T) {
			h := newHelper(t)
			if c.events != nil {
				writeEvents(t, h.runDir, c.events...)
			}
			if _, err := h.after(ranRed(t, h), succeeded); err != nil {
				t.Fatal(err)
			}
			var v struct {
				Points []runapi.Point `json:"points"`
			}
			posted := h.api.verdicts()
			if len(posted) != 1 {
				t.Fatalf("posted %q", posted)
			}
			if err := json.Unmarshal([]byte(posted[0]), &v); err != nil || len(v.Points) != 1 {
				t.Fatalf("posted %q: %v", posted, err)
			}
			if v.Points[0].Text != c.text || v.Points[0].Fix != c.fix {
				t.Errorf("point %+v, want text %q, fix %q", v.Points[0], c.text, c.fix)
			}
		})
	}
}

// TestACommandThatCouldNotRunGetsNoConnectionsFix: in a run whose events are not here, a
// suite whose command exited with 126 or 127 gets no fix that points to refused
// connections, and one that exited with 1 gets it; with a refusal in the run's events, a
// suite that exited with 127 gets it too.
func TestACommandThatCouldNotRunGetsNoConnectionsFix(t *testing.T) {
	for _, c := range []struct {
		exit    int
		refused suite.Refused
		fix     string
	}{
		{127, suite.Refused{}, ""},
		{126, suite.Refused{}, ""},
		{127, suite.Refused{Local: true, Denied: 1}, textPointDenied},
		{1, suite.Refused{}, textPointDenied},
	} {
		got := suite.Outcome{State: suite.Failed, Started: true, ExitCode: c.exit}
		if p := suitePoint(got, c.refused, 60); p.Fix != c.fix {
			t.Errorf("exit %d, %+v: fix %q, want %q", c.exit, c.refused, p.Fix, c.fix)
		}
	}
}

// TestTheHostLineHasAtMost100CharactersAndAValidVerdict: a host of 253 characters is cut, with and
// without "and N more", and the verdict passes the verdict format.
func TestTheHostLineHasAtMost100CharactersAndAValidVerdict(t *testing.T) {
	long := strings.Repeat("a", 60) + "." + strings.Repeat("b", 60) + "." + strings.Repeat("c", 60) + "." + strings.Repeat("d", 60) + ".example"
	if len(long) < 250 || len(long) > 253 {
		t.Fatalf("the test host has %d characters", len(long))
	}
	for _, hosts := range [][]string{{long}, {long, "b.example"}, slices.Repeat([]string{long}, 12), {"a.example"}} {
		line := hostsLine(hosts)
		if len(line) > 100 {
			t.Errorf("%d hosts: the line has %d characters: %q", len(hosts), len(line), line)
		}
		if !strings.HasPrefix(line, "Allow ") || !strings.Contains(line, "in the run's policy") {
			t.Errorf("the line %q lost its words", line)
		}
		if len(hosts) > 1 && !strings.Contains(line, " and ") {
			t.Errorf("the line %q has no count of the other hosts", line)
		}
		body, err := runapi.VerdictBody(runapi.VerdictChangesRequested, []runapi.Point{{Text: line, Action: "run_again", Fix: textPointDenied}}, nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		if err := verdictformat.Check(body); err != nil {
			t.Errorf("the verdict for %q: %v", line, err)
		}
	}
	if got := hostsLine([]string{long}); !strings.Contains(got, "...") || len(got) != 100 {
		t.Errorf("a long host is not shown cut to a line of 100 characters: %q", got)
	}
	// The words around the host take 77 characters, so a host of 23 fits whole and one of 24 or
	// 30 is cut; with "and 1 more" and the plural the host has 11.
	whole := strings.Repeat("a", 15) + ".example"
	if got := hostsLine([]string{whole}); !strings.Contains(got, " "+whole+" ") || len(got) != 100 {
		t.Errorf("a host of %d characters is cut: %q", len(whole), got)
	}
	for _, host := range []string{whole + "x", strings.Repeat("a", 22) + ".example"} {
		if got := hostsLine([]string{host}); !strings.Contains(got, "...") || len(got) != 100 || strings.Contains(got, host) {
			t.Errorf("a host of %d characters is not cut to 100: %q", len(host), got)
		}
	}
	if got := hostsLine([]string{"a.example", "b", "c"}); got != "Allow a.example and 2 more in the run's policy, or change the suite: it failed after the refusals." {
		t.Errorf("line %q", got)
	}
}

// TestASuiteThatCannotStartPostsAnEscalate: a suite whose command never ran is a setup fault that
// no change to the code mends. Over no verdict and over passed, qory posts escalate with the one
// point; over an escalate of the agent it adds the point; over a changes-requested of the agent
// it posts escalate with the agent's points and track and the point; over 20 points it posts
// nothing. The run closes as its session did.
func TestASuiteThatCannotStartPostsAnEscalate(t *testing.T) {
	defer func(was string) { goos = was }(goos)
	goos = "linux"
	point := func(i int) string { return fmt.Sprintf(`{"text":"Point %d.","action":"run_again"}`, i) }
	twenty := make([]string, 20)
	for i := range twenty {
		twenty[i] = point(i + 1)
	}
	for _, c := range []struct {
		name  string
		agent string
		end   session.AfterResult
		want  string
	}{
		{"the after step could not run", "", session.AfterResult{State: event.StateFailed, ExitCode: -1}, `{"verdict":"escalate","points":[{"text":"The full suite did not start, because its container did not start.","action":"run_again"}]}`},
		{"no folder", "", session.AfterResult{State: event.StateFailed, ExitCode: 70}, `{"verdict":"escalate","points":[{"text":"The full suite did not start: the script could not make a folder it needs.","action":"run_again"}]}`},
		{"no clone", "", session.AfterResult{State: event.StateFailed, ExitCode: 71}, `{"verdict":"escalate","points":[{"text":"The full suite did not start: git could not clone HEAD of the workspace.","action":"run_again"}]}`},
		{"no HEAD", "", session.AfterResult{State: event.StateFailed, ExitCode: 72}, `{"verdict":"escalate","points":[{"text":"The full suite did not start: git could not read HEAD of the workspace.","action":"run_again"}]}`},
		{"no shell", "", session.AfterResult{State: event.StateFailed, ExitCode: 127}, `{"verdict":"escalate","points":[{"text":"The full suite did not start: the image may lack sh or git (exit 127).","action":"run_again"}]}`},
		{"over passed", `{"verdict":"passed"}`, session.AfterResult{State: event.StateFailed, ExitCode: 71}, `{"verdict":"escalate","points":[{"text":"The full suite did not start: git could not clone HEAD of the workspace.","action":"run_again"}]}`},
		{"over an escalate", `{"verdict":"escalate","points":[{"text":"Pick one.","action":"answer","question":"q1"}]}`, session.AfterResult{State: event.StateFailed, ExitCode: 71},
			`{"verdict":"escalate","points":[{"text":"Pick one.","action":"answer","question":"q1"},{"text":"The full suite did not start: git could not clone HEAD of the workspace.","action":"run_again"}]}`},
		{"over a changes-requested", `{"verdict":"changes-requested","points":[` + point(1) + `],"track":{"id":"small","reason":"One file."}}`, session.AfterResult{State: event.StateFailed, ExitCode: 71},
			`{"verdict":"escalate","points":[` + point(1) + `,{"text":"The full suite did not start: git could not clone HEAD of the workspace.","action":"run_again"}],"track":{"id":"small","reason":"One file."}}`},
		{"over a changes-requested with 20 points", `{"verdict":"changes-requested","points":[` + strings.Join(twenty, ",") + `]}`, session.AfterResult{State: event.StateFailed, ExitCode: 71}, ""},
		// escalate has no go_back point: the agent's go_back point is posted as run_again.
		{"over a changes-requested with a go_back point", `{"verdict":"changes-requested","points":[{"text":"The plan lacks a criterion.","action":"go_back","fix":"Add it."},` + point(1) + `]}`, session.AfterResult{State: event.StateFailed, ExitCode: 71},
			`{"verdict":"escalate","points":[{"text":"The plan lacks a criterion.","action":"run_again","fix":"Add it."},` + point(1) + `,{"text":"The full suite did not start: git could not clone HEAD of the workspace.","action":"run_again"}]}`},
		{"over an unknown kind", `{"verdict":"approve-spend","points":[` + point(1) + `]}`, session.AfterResult{State: event.StateFailed, ExitCode: 71},
			`{"verdict":"escalate","points":[` + point(1) + `,{"text":"The full suite did not start: git could not clone HEAD of the workspace.","action":"run_again"}]}`},
	} {
		t.Run(c.name, func(t *testing.T) {
			h := newHelper(t)
			if c.agent != "" {
				h.api.add(fakeVersion{artifact: "verdict", name: "main", number: 1, runID: "r1", file: "verdict.json", content: c.agent})
			}
			end := c.end
			end.Step = 2
			got, err := h.after(&end, succeeded)
			if err != nil || got != succeeded {
				t.Errorf("outcome %+v, error %v, want the session's outcome", got, err)
			}
			posted := h.api.verdicts()
			switch {
			case c.want == "" && len(posted) != 0:
				t.Errorf("posted %q, want nothing", posted)
			case c.want != "" && (len(posted) != 1 || posted[0] != c.want):
				t.Errorf("posted %q, want %s", posted, c.want)
			}
		})
	}
}

// TestTheVerdictOfASuiteHasItsResult is full_suite of the verdict that qory posts for a
// suite that did not pass. A suite whose command started 90 seconds before the after step
// ended is failed with 1.5 minutes, at its time limit too, and never more than the limit of
// 7 minutes; it has the three counts when the result file has them, and none otherwise. A
// suite that did not start is not_run with the reason, and has no minutes and no counts. A
// suite that a stop cut after its command started is failed with its minutes.
func TestTheVerdictOfASuiteHasItsResult(t *testing.T) {
	timeout := &session.AfterResult{Step: 2, State: event.StateCancelled, Reason: event.ReasonTimeout, ExitCode: -1}
	failed := func(code int) *session.AfterResult {
		return &session.AfterResult{Step: 2, State: event.StateFailed, ExitCode: code}
	}
	for _, c := range []struct {
		name           string
		status, result string
		ago            time.Duration
		end            *session.AfterResult
		want           string
	}{
		{"failed with counts", "ran " + suiteSHA, redResult, 90 * time.Second, failed(1), `{"state":"failed","passed":1,"failed":1,"skipped":0,"minutes":1.5}`},
		{"failed with a skipped test", "ran " + suiteSHA, `<testsuite><testcase name="a"/><testcase name="b"><failure/></testcase><testcase name="c"><skipped/></testcase></testsuite>`,
			90 * time.Second, failed(1), `{"state":"failed","passed":1,"failed":1,"skipped":1,"minutes":1.5}`},
		{"failed with no result file", "ran " + suiteSHA, "", 90 * time.Second, failed(1), `{"state":"failed","minutes":1.5}`},
		{"failed with totals that do not match", "ran " + suiteSHA, `<testsuite tests="3"><testcase name="a"/></testsuite>`, 90 * time.Second, failed(1), `{"state":"failed","minutes":1.5}`},
		{"the time limit", "ran " + suiteSHA, "", 90 * time.Second, timeout, `{"state":"failed","minutes":1.5}`},
		{"longer than the time limit", "ran " + suiteSHA, "", 20 * time.Minute, timeout, `{"state":"failed","minutes":7}`},
		{"a stop after the command started", "ran " + suiteSHA, "", 90 * time.Second, &session.AfterResult{Step: 2, State: event.StateCancelled, ExitCode: -1}, `{"state":"failed","minutes":1.5}`},
		{"did not start", "", "", 0, failed(71), `{"state":"not_run","reason":"The run's machine could not start it."}`},
		{"the time limit before the command", "", "", 0, timeout, `{"state":"not_run","reason":"The setup took all of the suite's 7 minutes."}`},
	} {
		t.Run(c.name, func(t *testing.T) {
			defer func(was string) { goos = was }(goos)
			goos = "linux"
			h := newHelper(t)
			if c.status != "" {
				h.state(t, c.status, c.result)
				at := time.Now().Add(-c.ago)
				if err := os.Chtimes(filepath.Join(h.workspace, suite.StateFolder, "status"), at, at); err != nil {
					t.Fatal(err)
				}
			}
			writeEvents(t, h.runDir, afterStarted(3, 2), afterExited(4, 2))
			// A stop ends the run with exit 1 after the post; every other end returns no error.
			stopped := c.end.State == event.StateCancelled && c.end.Reason == ""
			if _, err := h.after(c.end, succeeded); (err != nil) != stopped {
				t.Fatal(err)
			}
			if got := h.api.suites(); len(got) != 1 || got[0] != c.want {
				t.Errorf("full_suite of the posted verdicts is %q, want %s", got, c.want)
			}
		})
	}
}

// markerAt is the event of the marker line of the after step 2, which Forager recorded at
// the time at: the script prints the line right before the suite's command starts.
func markerAt(at time.Time) string {
	line := base64.StdEncoding.EncodeToString([]byte(suite.HeadMarker + suiteSHA + "\n"))
	return fmt.Sprintf(`{"type":"dev.qory.run.log","time":%q,"sequence":"0000000004","data":{"stream":"stdout","bytes":%q,"step":2}}`,
		at.UTC().Format(time.RFC3339Nano), line)
}

// TestASuiteWithNoEventsFileTakesItsMarkerFromTheSessionsRecord: a run whose gateway runs
// elsewhere has no events.jsonl on this machine. Its suite record takes the marker commit
// from session.jsonl, so the next session's after step skips that commit; with neither
// file, the record has no commit.
func TestASuiteWithNoEventsFileTakesItsMarkerFromTheSessionsRecord(t *testing.T) {
	for _, c := range []struct {
		name    string
		session bool
		want    string
	}{
		{"the session's record", true, suiteSHA},
		{"no record", false, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			h := newHelper(t)
			h.state(t, "ran "+suiteSHA, redResult)
			if c.session {
				lines := strings.Join([]string{afterStarted(3, 2), markerAt(time.Now()), afterExited(5, 2)}, "\n") + "\n"
				if err := os.WriteFile(filepath.Join(h.runDir, sink.SessionFile), []byte(lines), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := h.after(&session.AfterResult{Step: 2, State: event.StateFailed, ExitCode: 127}, succeeded); err != nil {
				t.Fatal(err)
			}
			if got := testedCommit(h.record); got != c.want {
				t.Errorf("the tested commit is %q, want %q", got, c.want)
			}
		})
	}
}

// TestTheStartsOfFolderSuitesComeFromTheSessionsRecordWithNoEventsFile: with no
// events.jsonl, the start of each suite of a step with folders is read from session.jsonl.
func TestTheStartsOfFolderSuitesComeFromTheSessionsRecordWithNoEventsFile(t *testing.T) {
	h := newHelper(t)
	h.folders = []*folderRun{{name: "web", dir: "web"}}
	at := time.Now().UTC().Truncate(time.Millisecond)
	out := strings.Repeat(suite.HeadMarker+suiteSHA+"\n"+suite.HeadMarker+suiteSHA+" web\n", 2)
	line := fmt.Sprintf(`{"type":"dev.qory.run.log","time":%q,"sequence":"0000000004","data":{"stream":"stdout","bytes":%q,"step":2}}`,
		at.Format(time.RFC3339Nano), base64.StdEncoding.EncodeToString([]byte(out)))
	if err := os.WriteFile(filepath.Join(h.runDir, sink.SessionFile), []byte(line+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	starts := h.startsOf(2)
	if len(starts) != 2 || !starts[0].Time.Equal(at) || !starts[1].Time.Equal(at) {
		t.Errorf("the starts are %+v, want both at %v", starts, at)
	}
}

// TestTheMinutesOfASuiteRunFromTheStartInTheRunsEvents is the minutes of full_suite when the
// run's events have the marker line, 90 seconds before the end, and the status file, which
// the suite's code can write, is 5 minutes old: the minutes are 1.5. A suite whose command
// wrote the status file "skipped" ran, so it is failed, with no reason and no counts, and
// those minutes; with no marker line in the events its verdict has no full_suite, since
// the time of the status file is the suite's code's.
func TestTheMinutesOfASuiteRunFromTheStartInTheRunsEvents(t *testing.T) {
	for _, c := range []struct {
		name, status, result string
		marker               bool
		want                 string
	}{
		{"a red suite", "ran " + suiteSHA, redResult, true, `{"state":"failed","passed":1,"failed":1,"skipped":0,"minutes":1.5}`},
		{"a status that the command wrote", "skipped", redResult, true, `{"state":"failed","minutes":1.5}`},
		{"a status that the command wrote, no marker", "skipped", redResult, false, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			h := newHelper(t)
			// HEAD is not the tested commit, so the status "skipped" is not the script's.
			newRepo(t, h.workspace, "a.txt", "a\n")
			h.tested = "1212121212121212121212121212121212121212"
			h.state(t, c.status, c.result)
			old := time.Now().Add(-5 * time.Minute)
			if err := os.Chtimes(filepath.Join(h.workspace, suite.StateFolder, "status"), old, old); err != nil {
				t.Fatal(err)
			}
			events := []string{afterStarted(3, 2)}
			if c.marker {
				events = append(events, markerAt(time.Now().Add(-90*time.Second)))
			}
			writeEvents(t, h.runDir, append(events, afterExited(5, 2))...)
			end := &session.AfterResult{Step: 2, State: event.StateFailed, ExitCode: 1}
			if c.status == "skipped" {
				end = &session.AfterResult{Step: 2, State: event.StateSucceeded}
			}
			if _, err := h.after(end, succeeded); err != nil {
				t.Fatal(err)
			}
			if got := h.api.suites(); len(got) != 1 || got[0] != c.want {
				t.Errorf("full_suite of the posted verdicts is %q, want %q", got, c.want)
			}
		})
	}
}

// TestAPointThatBecomesRunAgainLosesItsQuestion is [escalatePoints]: in the escalate that
// qory posts, a point with an action other than answer becomes run_again and loses its
// question, which only an answer point has; its text and fix stay, and an answer point
// stays as it is.
func TestAPointThatBecomesRunAgainLosesItsQuestion(t *testing.T) {
	got := escalatePoints([]runapi.Point{
		{Text: "a", Action: runapi.ActionGoBack, Fix: "f"},
		{Text: "b", Action: "approve_spend", Question: "q1", Fix: "g"},
		{Text: "c", Action: runapi.ActionAnswer, Question: "q2"},
	})
	want := []runapi.Point{
		{Text: "a", Action: runapi.ActionRunAgain, Fix: "f"},
		{Text: "b", Action: runapi.ActionRunAgain, Fix: "g"},
		{Text: "c", Action: runapi.ActionAnswer, Question: "q2"},
	}
	if !slices.Equal(got, want) {
		t.Errorf("the points are %+v, want %+v", got, want)
	}
}

// TestAPassedVerdictKeepsItsTrackUnderARedSuite: the verdict that qory posts over a passed verdict
// of the agent has the agent's track, for a red suite and for one that did not start.
func TestAPassedVerdictKeepsItsTrackUnderARedSuite(t *testing.T) {
	const track = `"track":{"id":"small","reason":"One file."}`
	for _, c := range []struct {
		name string
		end  session.AfterResult
		want string
	}{
		{"red", session.AfterResult{Step: 2, State: event.StateFailed, ExitCode: 1}, `{"verdict":"changes-requested","points":[{"text":"The full suite failed: 1 of 2 tests failed.","action":"run_again"}],` + track + `}`},
		{"not started", session.AfterResult{Step: 2, State: event.StateFailed, ExitCode: 71}, `{"verdict":"escalate","points":[{"text":"The full suite did not start: git could not clone HEAD of the workspace.","action":"run_again"}],` + track + `}`},
	} {
		t.Run(c.name, func(t *testing.T) {
			h := newHelper(t)
			h.api.add(fakeVersion{artifact: "verdict", name: "main", number: 1, runID: "r1", file: "verdict.json", content: `{"verdict":"passed",` + track + `}`})
			if c.name == "red" {
				h.state(t, "ran "+suiteSHA, redResult)
			}
			writeEvents(t, h.runDir, afterStarted(3, 2), afterExited(4, 2))
			end := c.end
			if _, err := h.after(&end, succeeded); err != nil {
				t.Fatal(err)
			}
			if posted := h.api.verdicts(); len(posted) != 1 || posted[0] != c.want {
				t.Errorf("posted %q, want %s", posted, c.want)
			}
		})
	}
}

// TestARedSuiteDropsTheStageOfAPassedVerdict: the verdict that qory posts over a passed verdict
// of the agent keeps the agent's track and leaves out its stage, which comes only with passed.
func TestARedSuiteDropsTheStageOfAPassedVerdict(t *testing.T) {
	const track = `"track":{"id":"small","reason":"One file."}`
	h := newHelper(t)
	h.api.add(fakeVersion{artifact: "verdict", name: "main", number: 1, runID: "r1", file: "verdict.json",
		content: `{"verdict":"passed",` + track + `,"stage":{"id":"st_0000000001","reason":"The code is written."}}`})
	h.state(t, "ran "+suiteSHA, redResult)
	writeEvents(t, h.runDir, afterStarted(3, 2), afterExited(4, 2))
	if _, err := h.after(&session.AfterResult{Step: 2, State: event.StateFailed, ExitCode: 1}, succeeded); err != nil {
		t.Fatal(err)
	}
	want := `{"verdict":"changes-requested","points":[{"text":"The full suite failed: 1 of 2 tests failed.","action":"run_again"}],` + track + `}`
	if posted := h.api.verdicts(); len(posted) != 1 || posted[0] != want {
		t.Errorf("posted %q, want %s", posted, want)
	}
}

// TestASuiteThatStartsAndFailsPostsChangesRequested: a command that ran and exited other than 0,
// as `npm ci` does when it fails, is red, not a setup fault: it gets changes-requested.
func TestASuiteThatStartsAndFailsPostsChangesRequested(t *testing.T) {
	h := newHelper(t)
	h.state(t, "ran "+suiteSHA, "")
	writeEvents(t, h.runDir, afterStarted(3, 2), afterExited(4, 2))
	if _, err := h.after(&session.AfterResult{Step: 2, State: event.StateFailed, ExitCode: 1}, succeeded); err != nil {
		t.Fatal(err)
	}
	want := `{"verdict":"changes-requested","points":[{"text":"The full suite failed: its command exited with status 1.","action":"run_again"}]}`
	if posted := h.api.verdicts(); len(posted) != 1 || posted[0] != want {
		t.Errorf("posted %q, want %s", posted, want)
	}
}

// TestAHostTextThatTheVerdictFormatRefusesIsLeftOut: a host text that makes the verdict invalid
// is dropped from the line, and the point stays valid, so the post does not fail.
func TestAHostTextThatTheVerdictFormatRefusesIsLeftOut(t *testing.T) {
	got := suite.Outcome{State: suite.Failed, Started: true, ExitCode: 1, Counts: &suite.Counts{Tests: 2, Failed: 1}}
	for _, host := range []string{"fe80::1%a\nb", "<b>x</b>\n", "x\u202ey", "a\tb"} {
		p := suitePoint(got, suite.Refused{Local: true, Denied: 1, Hosts: []string{host}}, 60)
		if strings.Contains(p.Text, "Allow") || p.Text != "The full suite failed: 1 of 2 tests failed." || !validPoint(p) {
			t.Errorf("host %q: point %+v", host, p)
		}
	}
	if p := suitePoint(got, suite.Refused{Local: true, Denied: 1, Hosts: []string{"registry.example"}}, 60); !strings.HasPrefix(p.Text, "Allow registry.example") {
		t.Errorf("a valid host is left out: %+v", p)
	}
}

// TestAnAgentsVerdictStandsOverARedSuite: a changes-requested stands as it is; an escalate stands
// with the red suite as one more point, with its points and its track kept in order; an escalate
// with 20 points stands unchanged. A kind that this qory does not know becomes escalate, as an
// escalate does, and its point with an action that escalate does not take becomes run_again.
func TestAnAgentsVerdictStandsOverARedSuite(t *testing.T) {
	point := func(i int) string { return fmt.Sprintf(`{"text":"Point %d.","action":"run_again"}`, i) }
	points := func(n int) string {
		var p []string
		for i := 1; i <= n; i++ {
			p = append(p, point(i))
		}
		return strings.Join(p, ",")
	}
	suitePointText := `{"text":"The full suite failed: 1 of 2 tests failed.","action":"run_again"}`
	for _, c := range []struct {
		name, agent, want string
	}{
		{"changes-requested", `{"verdict":"changes-requested","points":[` + point(1) + `]}`, ""},
		{"escalate", `{"verdict":"escalate","points":[{"text":"Pick one.","action":"answer","question":"q1"}]}`,
			`{"verdict":"escalate","points":[{"text":"Pick one.","action":"answer","question":"q1"},` + suitePointText + `]}`},
		{"escalate with a track", `{"verdict":"escalate","points":[` + point(1) + `],"track":{"id":"small","reason":"One file."}}`,
			`{"verdict":"escalate","points":[` + point(1) + `,` + suitePointText + `],"track":{"id":"small","reason":"One file."}}`},
		{"escalate with 19 points", `{"verdict":"escalate","points":[` + points(19) + `]}`, `{"verdict":"escalate","points":[` + points(19) + `,` + suitePointText + `]}`},
		{"escalate with 20 points", `{"verdict":"escalate","points":[` + points(20) + `]}`, ""},
		{"an unknown kind", `{"verdict":"approve-spend","points":[{"text":"Approve the spend.","action":"approve_spend"}],"track":{"id":"small","reason":"One file."}}`,
			`{"verdict":"escalate","points":[{"text":"Approve the spend.","action":"run_again"},` + suitePointText + `],"track":{"id":"small","reason":"One file."}}`},
		{"an unknown kind with 20 points", `{"verdict":"approve-spend","points":[` + points(20) + `]}`, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			h := newHelper(t)
			h.api.add(fakeVersion{artifact: "verdict", name: "main", number: 1, runID: "r1", file: "verdict.json", content: c.agent})
			writeEvents(t, h.runDir, afterStarted(3, 2), afterExited(4, 2))
			if got, err := h.after(ranRed(t, h), succeeded); err != nil || got != succeeded {
				t.Errorf("outcome %+v, error %v", got, err)
			}
			posted := h.api.verdicts()
			switch {
			case c.want == "" && len(posted) != 0:
				t.Errorf("posted %q, want nothing", posted)
			case c.want != "" && (len(posted) != 1 || posted[0] != c.want):
				t.Errorf("posted %q, want %s", posted, c.want)
			}
		})
	}
}

// TestAVerdictMemberInAnotherCaseIsNotRead reads the agent's verdict.json with a second
// member written in another case, such as "Verdict", "Points", or "Text" in a point,
// before and after the defined one: the verdict keeps the defined members' values. A
// build that matches member names in any case fails here.
func TestAVerdictMemberInAnotherCaseIsNotRead(t *testing.T) {
	// body has a slot before and after the members of the verdict, of its point and of its
	// track.
	const body = `{%s"verdict":"escalate","points":[{%s"text":"Pick one.","action":"answer","question":"q1"%s}],` +
		`"track":{%s"id":"small","reason":"One file."%s}%s}`
	want := &priorVerdict{
		verdict: runapi.VerdictEscalate,
		points:  []runapi.Point{{Text: "Pick one.", Action: "answer", Question: "q1"}},
		track:   &runapi.Track{ID: "small", Reason: "One file."},
	}
	// before and after are the slots of body before and after the members of each object.
	before := map[string]int{"verdict": 0, "point": 1, "track": 3}
	after := map[string]int{"verdict": 5, "point": 2, "track": 4}
	for _, c := range []struct {
		object, variant string
	}{
		{"verdict", `"Verdict":"passed"`},
		{"verdict", `"Points":[]`},
		{"verdict", `"TRACK":null`},
		{"point", `"Text":"Other."`},
		{"point", `"ACTION":"run_again"`},
		{"point", `"Question":"q2"`},
		{"point", `"Fix":"Other."`},
		{"track", `"ID":"large"`},
		{"track", `"Reason":"Other."`},
	} {
		for _, at := range []string{"before", "after"} {
			slots := make([]any, 6)
			for i := range slots {
				slots[i] = ""
			}
			if at == "before" {
				slots[before[c.object]] = c.variant + ","
			} else {
				slots[after[c.object]] = "," + c.variant
			}
			t.Run(c.variant+" "+at, func(t *testing.T) {
				h := newHelper(t)
				h.api.add(fakeVersion{artifact: "verdict", name: "main", number: 1, runID: "r1", file: "verdict.json", content: fmt.Sprintf(body, slots...)})
				client, err := runapi.New(h.api.base(), http.DefaultClient)
				if err != nil {
					t.Fatal(err)
				}
				got, err := agentVerdict(t.Context(), client, "r1")
				if err != nil || !reflect.DeepEqual(got, want) {
					t.Errorf("read %+v, %v, want %+v", got, err, want)
				}
			})
		}
	}
}

// TestAFailedPostDoesNotEndTheRunPassed: the run API rejects the verdict, or the agent's verdict
// cannot be read: the run closes failed with exit status 1, and the line has the fix first. A
// post that gets a 503 or a 409 closes with run_api_failed; a verdict that qory does not send
// closes with no end code.
func TestAFailedPostDoesNotEndTheRunPassed(t *testing.T) {
	was := submissionWait
	submissionWait = func(context.Context, time.Duration) error { return nil }
	t.Cleanup(func() { submissionWait = was })
	called := string(contracts.EndCodeRunAPIFailed)
	for _, c := range []struct {
		name   string
		setup  func(h helperRun)
		posts  int
		reason string
	}{
		{"the run API answers 503", func(h helperRun) { h.api.verdictStatus = http.StatusServiceUnavailable }, maxSubmissionTries, called},
		{"the run API answers 409", func(h helperRun) { h.api.verdictStatus = http.StatusConflict }, 1, called},
		{"the agent's verdict is no valid verdict", func(h helperRun) {
			h.api.add(fakeVersion{artifact: "verdict", name: "main", number: 1, runID: "r1", file: "verdict.json", content: `{"verdict":"escalate","points":[{"text":"` + strings.Repeat("a", 600) + `","action":"run_again"}]}`})
		}, 0, ""},
		{"the verdict file is no JSON", func(h helperRun) {
			h.api.add(fakeVersion{artifact: "verdict", name: "main", number: 1, runID: "r1", file: "verdict.json", content: "passed"})
		}, 0, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			h := newHelper(t)
			c.setup(h)
			got, err := h.after(ranRed(t, h), succeeded)
			if got.State != event.StateFailed || got.ExitCode != 1 || got.Reason != c.reason {
				t.Errorf("outcome %+v, want failed with 1 and the reason %q", got, c.reason)
			}
			if ExitCode(err) != 1 {
				t.Errorf("error %v, exit status %d, want 1", err, ExitCode(err))
			}
			if n := len(h.api.verdicts()); n != c.posts {
				t.Errorf("%d posts, want %d", n, c.posts)
			}
			var line string
			for _, l := range *h.said {
				if strings.HasPrefix(l, "Take the work item in again") {
					line = l
				}
			}
			if line == "" {
				t.Fatalf("lines %q have no fix line", *h.said)
			}
			if first, _, _ := strings.Cut(line, "\n"); len(first) > 100 {
				t.Errorf("the first line has %d characters: %q", len(first), first)
			}
		})
	}
}

// waitForEnd is a transport that sends nothing and returns when the request's context ends.
type waitForEnd struct{}

func (waitForEnd) RoundTrip(r *http.Request) (*http.Response, error) {
	<-r.Context().Done()
	return nil, r.Context().Err()
}

// TestACutPostHasNoEndCode: a second signal that ended the post's context before qory could
// read the agent's verdict closes the run failed with no end code, since no call failed. A
// request that times out while the post's context is live closes it with run_api_failed.
func TestACutPostHasNoEndCode(t *testing.T) {
	for _, c := range []struct {
		name    string
		client  *http.Client
		stopped bool
		reason  string
	}{
		{"cut by a second signal", &http.Client{Transport: waitForEnd{}}, true, ""},
		{"timed out", &http.Client{Transport: waitForEnd{}, Timeout: 50 * time.Millisecond}, false,
			string(contracts.EndCodeRunAPIFailed)},
	} {
		t.Run(c.name, func(t *testing.T) {
			h := newHelper(t)
			h.run = apiRun{api: h.api, dir: h.runDir, client: c.client}
			again, stop := context.WithCancel(context.Background())
			defer stop()
			if c.stopped {
				stop()
			}
			res := &session.Result{After: ranRed(t, h)}
			got, err := h.suiteRun.after(context.Background(), again, time.Time{}, res, succeeded)
			if got.State != event.StateFailed || got.ExitCode != 1 || got.Reason != c.reason {
				t.Errorf("outcome %+v, want failed with 1 and the reason %q", got, c.reason)
			}
			if ExitCode(err) != 1 {
				t.Errorf("error %v, exit status %d, want 1", err, ExitCode(err))
			}
		})
	}
}

// TestAStopDuringTheAfterStepClosesTheRunCancelled: a stop of qory run cuts the after step of a
// session that succeeded. The run does not close succeeded over a suite that did not finish: qory
// posts the verdict of the red suite with one try, and closes the run cancelled with the reason
// interrupted and exit status 1, also when that post fails.
func TestAStopDuringTheAfterStepClosesTheRunCancelled(t *testing.T) {
	for _, c := range []struct {
		name   string
		status int
		posts  int
	}{
		{"the post goes through", 0, 1},
		{"the post fails", http.StatusServiceUnavailable, 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			h := newHelper(t)
			h.api.verdictStatus = c.status
			h.state(t, "ran "+suiteSHA, "")
			got, err := h.after(&session.AfterResult{Step: 2, State: event.StateCancelled, ExitCode: -1}, succeeded)
			if got.State != event.StateCancelled || got.Reason != event.ReasonInterrupted || got.ExitCode != -1 {
				t.Errorf("outcome %+v, want cancelled, interrupted, -1", got)
			}
			if ExitCode(err) != 1 {
				t.Errorf("exit status %d, want 1", ExitCode(err))
			}
			posted := h.api.verdicts()
			want := `{"verdict":"changes-requested","points":[{"text":"The full suite did not finish: the run was stopped.","action":"run_again"}]}`
			if len(posted) != c.posts || posted[0] != want {
				t.Errorf("posted %q, want %d of %s", posted, c.posts, want)
			}
		})
	}
}

// TestAStopDuringTheAfterStepPostsTheFindingOfTheSuite: a stop that cuts the suite of a
// session that succeeded posts the red verdict first, then raises the check finding
// suite. Each post is limited to 5 seconds: the verdict takes 1.2 seconds, and the post of
// the finding still has more than 4.5 seconds left.
func TestAStopDuringTheAfterStepPostsTheFindingOfTheSuite(t *testing.T) {
	h := newHelper(t)
	h.api.verdictDelay = 1200 * time.Millisecond
	fake := newFakeApiary()
	var snapshot runapi.Snapshot
	if err := json.Unmarshal([]byte(`{"stage":{"id":"st_8w3k0q9t2v","name":"Build","slug":"build","round":1,"rounds":2,"state":null}}`), &snapshot); err != nil {
		t.Fatal(err)
	}
	var verdictsBefore int
	var left time.Duration
	fake.onPost = func(ctx context.Context) {
		verdictsBefore = len(h.api.verdicts())
		if deadline, ok := ctx.Deadline(); ok {
			left = time.Until(deadline)
		}
	}
	h.suiteRun.findings = &findingsRun{poster: newFindingsPoster(fake), run: h.suiteRun.run, code: &codeRun{snapshot: &snapshot}, target: ledgerTarget}
	h.state(t, "ran "+suiteSHA, "")
	if _, err := h.after(&session.AfterResult{Step: 2, State: event.StateCancelled, ExitCode: -1}, succeeded); ExitCode(err) != 1 {
		t.Fatalf("exit status %d, want 1", ExitCode(err))
	}
	if len(fake.bodies) != 1 || len(fake.bodies[0].Events) != 1 {
		t.Fatalf("the posts are %+v, want one with one event", fake.bodies)
	}
	e := fake.bodies[0].Events[0]
	if e.Kind != eventRaise || e.By != checkSuite || e.Stage != buildStage || e.Point != textPointStopped {
		t.Errorf("the event is %+v, want a raise of suite on the stage %s with the point of a stopped suite", e, buildStage)
	}
	if len(h.api.verdicts()) != 1 || verdictsBefore != 1 {
		t.Errorf("%d verdicts posted, %d before the finding, want 1 and 1", len(h.api.verdicts()), verdictsBefore)
	}
	if left < 4500*time.Millisecond {
		t.Errorf("the post of the finding had %v left, want a limit of 5 seconds for each post", left)
	}
}

// TestAStopDuringTheAfterStepStopsWithTheCauseOfTheFinding: a finding of the suite that
// cannot be posted prints the cause first, with the code is used, and the verdict was
// posted before it.
func TestAStopDuringTheAfterStepStopsWithTheCauseOfTheFinding(t *testing.T) {
	h := newHelper(t)
	fake := newFakeApiary()
	fake.postFate = func(int) postOutcome {
		return postOutcome{err: apiaryRefusal(http.StatusBadRequest, "invalid_request")}
	}
	var snapshot runapi.Snapshot
	if err := json.Unmarshal([]byte(`{"stage":{"id":"st_aaa","name":"Build","slug":"build","round":1,"rounds":2,"state":null}}`), &snapshot); err != nil {
		t.Fatal(err)
	}
	var said []string
	h.suiteRun.said = func(l string) { said = append(said, l) }
	h.suiteRun.findings = &findingsRun{poster: newFindingsPoster(fake), run: h.suiteRun.run, code: &codeRun{snapshot: &snapshot}, target: ledgerTarget}
	h.state(t, "ran "+suiteSHA, "")
	if _, err := h.after(&session.AfterResult{Step: 2, State: event.StateCancelled, ExitCode: -1}, succeeded); ExitCode(err) != 1 {
		t.Fatalf("exit status %d, want 1", ExitCode(err))
	}
	last := said[len(said)-1]
	first, _, _ := strings.Cut(last, "\n")
	if first != "Findings batch 1 of 1 is not stored, so the session did not end" || !strings.HasSuffix(last, codeUsed) || len(h.api.verdicts()) != 1 {
		t.Errorf("the last line is %q with %d verdicts, want the cause first and the verdict posted", last, len(h.api.verdicts()))
	}
}

// TestTheStateFolderIsRemovedAfterEveryEnd: after the helper judged, nothing of the script's
// files stays in the workspace for the copy step and the push step, whatever the end was.
func TestTheStateFolderIsRemovedAfterEveryEnd(t *testing.T) {
	for _, c := range []struct {
		name string
		end  *session.AfterResult
		out  session.Outcome
	}{
		{"red", &session.AfterResult{Step: 2, State: event.StateFailed, ExitCode: 1}, succeeded},
		{"green", &session.AfterResult{Step: 2, State: event.StateSucceeded}, succeeded},
		{"no after step", nil, succeeded},
		{"a failed session", &session.AfterResult{Step: 2, State: event.StateFailed, ExitCode: 1}, session.Outcome{State: event.StateFailed}},
	} {
		t.Run(c.name, func(t *testing.T) {
			h := newHelper(t)
			h.state(t, "ran "+suiteSHA, redResult)
			h.after(c.end, c.out)
			if _, err := os.Lstat(filepath.Join(h.workspace, suite.StateFolder)); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("the state folder stays: %v", err)
			}
		})
	}
}

// TestTheSuiteCapIsTheTimeLimitOfTheAfterStep: the cap of the repository, or 60 minutes, is the
// after step's time limit.
func TestTheSuiteCapIsTheTimeLimitOfTheAfterStep(t *testing.T) {
	for _, c := range []struct {
		name       string
		extensions map[string]any
		want       time.Duration
	}{
		{"no setting", nil, 60 * time.Minute},
		{"a setting", map[string]any{"software-factory": map[string]any{"command_limits_minutes": map[string]any{"full_suite": 2}}}, 2 * time.Minute},
		{"a setting above 60", map[string]any{"software-factory": map[string]any{"command_limits_minutes": map[string]any{"full_suite": 90}}}, 60 * time.Minute},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := workspaceRepo(t)
			api := newFakeAPI(t)
			api.withPlan(buildPlanText)
			spec := &runSpec{}
			spec.Dir = dir
			var said []string
			r := openSuites(context.Background(), suiteSetup{
				workflow: "fix", plan: "build-plan", written: true,
				run: apiRun{api: api, dir: t.TempDir()}, spec: spec, runID: "r1", walled: true, fullSuite: true,
				extensions: c.extensions, said: func(l string) { said = append(said, l) },
			})
			if r == nil {
				t.Fatalf("no suite: %q", said)
			}
			if spec.AfterTimeout != c.want {
				t.Errorf("AfterTimeout = %v, want %v", spec.AfterTimeout, c.want)
			}
		})
	}
}

// workspaceRepo is a folder with a git repository with one commit.
func workspaceRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	for _, args := range [][]string{{"init", "--quiet"}, {"-c", "user.name=T", "-c", "user.email=t@example.com", "commit", "--quiet", "--allow-empty", "-m", "first"}} {
		cmd := exec.Command("git", args...)
		cmd.Dir, cmd.Env = dir, append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	return dir
}

// TestOpenSuitesSetsTheAfterStepOnlyWhereTheSessionRunsTheSuite: with fullSuite true, a walled
// write run with a full row and a git folder gets After; each other case gets none.
func TestOpenSuitesSetsTheAfterStepOnlyWhereTheSessionRunsTheSuite(t *testing.T) {
	for _, c := range []struct {
		name      string
		fullSuite bool
		walled    bool
		readOnly  bool
		plan      string
		noGit     bool
		wantAfter bool
		fault     bool
		line      string
	}{
		{"full_suite is true", true, true, false, buildPlanText, false, true, false, ""},
		{"full_suite is false", false, true, false, buildPlanText, false, false, false, ""},
		{"no wall", true, false, false, buildPlanText, false, false, false, ""},
		{"a read run", true, true, true, buildPlanText, false, false, false, ""},
		{"no full row", true, true, false, "# Plan\n\n## Commands\n\n" + commandsHeader + "| fast | `a` | none | none | none | s |\n", false, false, true, "Add a row of kind full to Commands in build-plan.\n  The full suite did not start: build-plan has no full command."},
		{"an unknown format", true, true, false, "# Plan\n\n## Commands\n\n" + commandsHeader + "| full | `make test` | none | `r.json` | tap | s |\n", false, false, true,
			"Set the Result format of the full row in the plan to a format qory reads: junit.\n  The plan's full row has the Result format tap."},
		{"no format", true, true, false, "# Plan\n\n## Commands\n\n" + commandsHeader + "| full | `make test` | none | `r.xml` | none | s |\n", false, false, true,
			"Set the Result format of the full row in the plan to a format qory reads: junit.\n  The plan's full row has no Result format."},
		{"no Result format column", true, true, false, "# Plan\n\n## Commands\n\n| Kind | Command | Result file | Source |\n|---|---|---|---|\n| full | `make test` | `junit.xml` | s |\n", false, true, false, ""},
		{"an empty Result format", true, true, false, "# Plan\n\n## Commands\n\n" + commandsHeader + "| full | `make test` | none | `r.xml` | | s |\n", false, false, true,
			"Set the Result format of the full row in the plan to a format qory reads: junit.\n  The plan's full row has no Result format."},
		{"a format and no result file", true, true, false, "# Plan\n\n## Commands\n\n" + commandsHeader + "| full | `make test` | none | none | junit | s |\n", false, false, true,
			"Set the Result format of the full row in the plan to none: the row has no Result file.\n  The plan's full row has the Result format junit."},
		{"a column name with a hidden character", true, true, false, "# Plan\n\n## Commands\n\n| Kind | Command | Result file | Com‮mand |\n|---|---|---|---|\n| full | `make test` | `r.xml` | x |\n", false, false, true,
			"Add the table Commands with the columns Kind, Command and Result file.\n  The plan's Commands table has a hidden character in \"Com\\u202emand\"."},
		{"a format with a hidden character", true, true, false, "# Plan\n\n## Commands\n\n" + commandsHeader + "| full | `make test` | none | `r.xml` | jun‮it | s |\n", false, false, true,
			"Set the Result format of the full row in the plan to a format qory reads: junit.\n  The plan's full row has the Result format \"jun\\u202eit\"."},
		{"no plan", true, true, false, "", false, false, true, "Write a build-plan with a full row in Commands, then push it.\n  The full suite did not start: the work item has no usable build-plan."},
		{"no git folder", true, true, false, buildPlanText, true, false, true, "The full suite did not start: the session's folder has no .git folder."},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := workspaceRepo(t)
			if c.noGit {
				if err := os.RemoveAll(filepath.Join(dir, ".git")); err != nil {
					t.Fatal(err)
				}
			}
			api := newFakeAPI(t)
			if c.plan != "" {
				api.withPlan(c.plan)
			}
			spec := &runSpec{}
			spec.Dir = dir
			var said []string
			r := openSuites(context.Background(), suiteSetup{
				workflow: "fix", plan: "build-plan", written: true,
				run: apiRun{api: api, dir: t.TempDir()}, spec: spec, runID: "r1", walled: c.walled, readOnly: c.readOnly, fullSuite: c.fullSuite,
				said: func(l string) { said = append(said, l) },
			})
			if (r != nil) != (c.wantAfter || c.fault) || (len(spec.After) > 0) != c.wantAfter || (r != nil && r.fault != nil) != c.fault {
				t.Fatalf("suite %v, After %q, want After %v and fault %v", r != nil, spec.After, c.wantAfter, c.fault)
			}
			if c.line == "" && len(said) != 0 || c.line != "" && (len(said) != 1 || !strings.HasPrefix(said[0], c.line)) {
				t.Errorf("lines %q, want one that starts %q", said, c.line)
			}
			if c.wantAfter {
				if spec.After[4] != "make test" || spec.After[5] != "junit.xml" || len(spec.After[6]) != 40 {
					t.Errorf("After = %q", spec.After)
				}
			}
		})
	}
}

// TestTheTestedCommitIsTheMarkerCommitOfALastSuiteWithAResultFile: the after step of a
// session has as its tested commit the commit of the marker line of the run's last suite
// record, and "" for no record, a record with no result file, a record with no marker, and
// a record whose only commit is the one of the status file, which the suite's code can
// write.
func TestTheTestedCommitIsTheMarkerCommitOfALastSuiteWithAResultFile(t *testing.T) {
	for _, c := range []struct {
		name string
		last *suiteRecord
		want string
	}{
		{"no record", nil, ""},
		{"a suite that ran", &suiteRecord{path: "/x/suite-1.json", head: suiteSHA, outcome: suite.Outcome{Started: true}}, suiteSHA},
		{"no result file", &suiteRecord{head: suiteSHA, outcome: suite.Outcome{Started: true}}, ""},
		{"no marker", &suiteRecord{path: "/x/suite-1.json", outcome: suite.Outcome{Started: true, Commit: suiteSHA}}, ""},
		{"a suite that did not start", &suiteRecord{path: "/x/suite-1.json"}, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			api := newFakeAPI(t)
			api.withPlan(buildPlanText)
			spec := &runSpec{}
			spec.Dir = workspaceRepo(t)
			r := openSuites(context.Background(), suiteSetup{
				workflow: "fix", plan: "build-plan", written: true, last: c.last,
				run: apiRun{api: api, dir: t.TempDir()}, spec: spec, runID: "r1", walled: true, fullSuite: true, said: func(string) {},
			})
			if r == nil || len(spec.After) != 10 || spec.After[7] != c.want || len(spec.After[6]) != 40 {
				t.Errorf("suite %v, After %q, want the tested commit %q after the start commit", r, spec.After, c.want)
			}
		})
	}
}

// TestTheAfterCommandHasTheLaunchPlansCommandNotAPushedOne: the plan is read once at the launch;
// a plan that the work item gets after it changes no word of After.
func TestTheAfterCommandHasTheLaunchPlansCommandNotAPushedOne(t *testing.T) {
	api := newFakeAPI(t)
	api.withPlan(buildPlanText)
	spec := &runSpec{}
	spec.Dir = workspaceRepo(t)
	r := openSuites(context.Background(), suiteSetup{
		workflow: "fix", plan: "build-plan", written: true,
		run: apiRun{api: api, dir: t.TempDir()}, spec: spec, runID: "r1", walled: true, fullSuite: true, said: func(string) {},
	})
	if r == nil {
		t.Fatal("no suite")
	}
	before := slices.Clone(spec.After)
	// The agent pushes a plan with another command during the session.
	api.add(fakeVersion{artifact: "build-plan", name: "main", number: 2, runID: "r1", file: "build-plan.md", content: strings.Replace(buildPlanText, "make test", "true", 1)})
	if !slices.Equal(before, spec.After) || before[4] != "make test" {
		t.Errorf("After = %q, want the launch plan's command", spec.After)
	}
	if r.full.Command != "make test" {
		t.Errorf("the judged row is %q", r.full.Command)
	}
	if api.indexCalls != 1 {
		t.Errorf("the plan was read %d times, want 1", api.indexCalls)
	}
}

// TestLaunchFullReadsTheNewestUsableVersionOfTheBuildPlan: the plan is the artifact build-plan
// named main, or its one name; a version that a person cancelled is passed over, and a withdrawn name,
// a name that is not main among several, and a version with no plan file give none.
func TestLaunchFullReadsTheNewestUsableVersionOfTheBuildPlan(t *testing.T) {
	other := strings.Replace(buildPlanText, "make test", "make other", 1)
	third := strings.Replace(buildPlanText, "make test", "make third", 1)
	plan := func(name string, number int, text string) fakeVersion {
		return fakeVersion{artifact: "build-plan", name: name, number: number, runID: "r0", file: "build-plan.md", content: text}
	}
	for _, c := range []struct {
		name     string
		versions []fakeVersion
		want     string
		none     bool
	}{
		{"the newest version", []fakeVersion{plan("main", 1, other), plan("main", 2, buildPlanText)}, "make test", false},
		{"a cancelled newest version", []fakeVersion{plan("main", 1, other), {artifact: "build-plan", name: "main", number: 2, runID: "r0", cancelled: true, file: "build-plan.md", content: third}}, "make other", false},
		{"one name that is not main", []fakeVersion{plan("draft", 1, buildPlanText)}, "make test", false},
		{"two names and no main", []fakeVersion{plan("a", 1, buildPlanText), plan("b", 1, other)}, "", true},
		{"main among several", []fakeVersion{plan("a", 1, other), plan("main", 1, buildPlanText)}, "make test", false},
		{"a withdrawn name", []fakeVersion{plan("main", 1, buildPlanText), {artifact: "build-plan", name: "main", number: 2, runID: "r0", withdrawn: true, file: "x"}}, "", true},
		{"no plan file", []fakeVersion{{artifact: "build-plan", name: "main", number: 1, runID: "r0", file: "notes.md", content: buildPlanText}}, "", true},
		{"no build plan", []fakeVersion{{artifact: "verdict", name: "main", number: 1, runID: "r0", file: "verdict.json", content: "{}"}}, "", true},
	} {
		t.Run(c.name, func(t *testing.T) {
			api := newFakeAPI(t)
			for _, v := range c.versions {
				api.add(v)
			}
			full, err := launchFull(context.Background(), apiRun{api: api, dir: t.TempDir()}, "build-plan", true)
			if c.none != (err != nil) || full.Command != c.want && !c.none {
				t.Errorf("launchFull = %+v, %v, want command %q, none %v", full, err, c.want, c.none)
			}
			if c.none && !errors.Is(err, errNoPlan) {
				t.Errorf("error %v is no errNoPlan", err)
			}
		})
	}
}

// TestTheSuiteCommandComesFromTheApprovedPlanWhenTheStageDoesNotWriteIt is a plan type with an
// approved version 1 and a newer version 2 with another command: a run whose stage does not
// write the type gets the command of version 1, and a run whose stage writes it gets version 2's.
func TestTheSuiteCommandComesFromTheApprovedPlanWhenTheStageDoesNotWriteIt(t *testing.T) {
	api := newFakeAPI(t)
	api.add(fakeVersion{artifact: "build-plan", name: "main", number: 1, runID: "r0", approved: true, file: "build-plan.md", content: buildPlanText})
	api.add(fakeVersion{artifact: "build-plan", name: "main", number: 2, runID: "r1", file: "build-plan.md", content: strings.Replace(buildPlanText, "make test", "make newer", 1)})
	for written, want := range map[bool]string{false: "make test", true: "make newer"} {
		full, err := launchFull(context.Background(), apiRun{api: api, dir: t.TempDir()}, "build-plan", written)
		if err != nil || full.Command != want {
			t.Errorf("written %v: launchFull = %+v, %v, want command %q", written, full, err, want)
		}
	}
}

// TestAnUnwrittenPlanTypeIsReadFromTheArtifactThatAGateApproved is a plan type that the stage
// does not write, approved under the name other, and a newer artifact of the type named main that a
// session pushed with no approval: the command is the approved artifact's. Two approved artifacts
// with none named main give [errNoPlan], and not [errPlanNotApproved], which is for no approved one.
func TestAnUnwrittenPlanTypeIsReadFromTheArtifactThatAGateApproved(t *testing.T) {
	plan := func(name string, approved bool, command string) fakeVersion {
		return fakeVersion{artifact: "proposal", name: name, number: 1, runID: "r0", approved: approved, file: "proposal.md", content: strings.Replace(buildPlanText, "make test", command, 1)}
	}
	for _, c := range []struct {
		name     string
		versions []fakeVersion
		want     string
		err      error
	}{
		{"the approved one is not main", []fakeVersion{plan("main", false, "true"), plan("other", true, "make approved")}, "make approved", nil},
		{"main is approved too", []fakeVersion{plan("main", true, "make main"), plan("other", true, "make approved")}, "make main", nil},
		{"two approved and no main", []fakeVersion{plan("a", true, "make a"), plan("b", true, "make b")}, "", errNoPlan},
		{"none approved", []fakeVersion{plan("main", false, "true"), plan("other", false, "true")}, "", errPlanNotApproved},
	} {
		t.Run(c.name, func(t *testing.T) {
			api := newFakeAPI(t)
			for _, v := range c.versions {
				api.add(v)
			}
			full, err := launchFull(context.Background(), apiRun{api: api, dir: t.TempDir()}, "proposal", false)
			if !errors.Is(err, c.err) || (c.err == errNoPlan && errors.Is(err, errPlanNotApproved)) || full.Command != c.want {
				t.Errorf("launchFull = %+v, %v, want command %q, error %v", full, err, c.want, c.err)
			}
		})
	}
}

// TestAPushedProposalChangesNoSuiteCommandOfALaterSession is the plan type proposal, approved
// with the command make test: a session whose stage does not write it pushes version 2 with the
// command true, and the suite of the next session still has make test.
func TestAPushedProposalChangesNoSuiteCommandOfALaterSession(t *testing.T) {
	api := newFakeAPI(t)
	api.add(fakeVersion{artifact: "proposal", name: "main", number: 1, runID: "r0", approved: true, file: "proposal.md", content: buildPlanText})
	// One workspace for both calls: two repositories made in different seconds have
	// different head commits, which the command has as its start.
	dir := workspaceRepo(t)
	after := func() []string {
		spec := &runSpec{}
		spec.Dir = dir
		r := openSuites(context.Background(), suiteSetup{
			workflow: "fix", plan: "proposal",
			run: apiRun{api: api, dir: t.TempDir()}, spec: spec, runID: "r1", walled: true, fullSuite: true, said: func(string) {},
		})
		if r == nil || r.fault != nil {
			t.Fatalf("suite %+v", r)
		}
		return spec.After
	}
	before := after()
	api.add(fakeVersion{artifact: "proposal", name: "main", number: 2, runID: "r1", file: "proposal.md", content: strings.Replace(buildPlanText, "make test", "true", 1)})
	// The argument before the last is the script's random protocol name, new for each call.
	proto := len(before) - 2
	if got := after(); before[4] != "make test" || len(got) != len(before) || !slices.Equal(got[:proto], before[:proto]) || got[proto+1] != before[proto+1] {
		t.Errorf("After = %q, want %q", got, before)
	}
}

// TestAnUnwrittenPlanTypeWithNoApprovedVersionIsAnUnfixableFault is a build plan that no gate
// approved, for a stage that does not write it: the suite does not start, the fault is not
// fixable, has the text and the fix of [textFaultNotApproved], and posts escalate.
func TestAnUnwrittenPlanTypeWithNoApprovedVersionIsAnUnfixableFault(t *testing.T) {
	h := newHelper(t)
	h.api.withPlan(buildPlanText)
	spec := &runSpec{}
	spec.Dir = workspaceRepo(t)
	r := openSuites(context.Background(), suiteSetup{
		workflow: "fix", plan: "build-plan",
		run: apiRun{api: h.api, dir: h.runDir}, spec: spec, runID: "r1", walled: true, fullSuite: true, said: func(string) {},
	})
	if r == nil || r.fault == nil || len(spec.After) != 0 {
		t.Fatalf("suite %v, After %q, want a fault and no After", r != nil, spec.After)
	}
	const text, fix = "The full suite did not start: no gate approved a build-plan.", "Approve a build-plan at its gate, then run again."
	if r.fault.fixable || r.fault.kind() != kindUnfixable || r.fault.point.Text != text || r.fault.point.Fix != fix {
		t.Errorf("fault %+v, want an unfixable one with the text %q and the fix %q", r.fault, text, fix)
	}
	if want := fix + "\n  " + text; r.fault.line() != want {
		t.Errorf("line %q, want %q", r.fault.line(), want)
	}
	h.fault = r.fault
	if _, err := h.after(nil, succeeded); err != nil {
		t.Fatal(err)
	}
	want := `{"verdict":"escalate","points":[{"text":"` + text + `","action":"run_again","fix":"` + fix + `"}]}`
	if posted := h.api.verdicts(); len(posted) != 1 || posted[0] != want {
		t.Errorf("posted %q, want %s", posted, want)
	}
}

// TestARunWithNoCodeGetsNoWrittenTypes is a run with no run code, and one with no work item
// snapshot: neither writes a type, so its sessions read the approved version. A stage's types
// come in the order of its outputs.
func TestARunWithNoCodeGetsNoWrittenTypes(t *testing.T) {
	var none *codeRun
	if got := none.writtenTypes(); got != nil {
		t.Errorf("a nil run writes %v", got)
	}
	if got := (&codeRun{}).writtenTypes(); got != nil {
		t.Errorf("a run with no snapshot writes %v", got)
	}
	if got := stageRun(runapi.Output{Type: "build-plan"}, runapi.Output{Type: "verdict"}).writtenTypes(); !slices.Equal(got, []string{"build-plan", "verdict"}) {
		t.Errorf("the stage writes %v", got)
	}
}

// TestThePointTextsHaveAtMost100Characters: each first line of a point that qory posts has at most
// 100 characters, passes the verdict format, and does not end with two full stops.
func TestThePointTextsHaveAtMost100Characters(t *testing.T) {
	for _, text := range []string{
		fmt.Sprintf(textPointFailed, 100000, 100000), fmt.Sprintf(textPointExit, -1), textPointNoTests, textPointMismatch,
		fmt.Sprintf(textPointNoStartExit, 125), textPointNoStartShell, textPointNoStartMac, textPointNoStartNone, textPointNoStartFolder,
		textPointNoStartClone, textPointNoStartHead, fmt.Sprintf(textPointNoStartCap, 60), fmt.Sprintf(textPointTimeout, 60), textPointStopped,
		textPointDenied,
	} {
		if len(text) > 100 || !validPoint(runapi.Point{Text: text, Action: "run_again"}) || strings.HasSuffix(text, "..") {
			t.Errorf("the point text %q has %d characters, valid %v", text, len(text), validPoint(runapi.Point{Text: text, Action: "run_again"}))
		}
	}
	// A plan type and a workflow name of 20 characters, a normal length for both.
	const planType, workflow = "change-request-plan", "implement-the-fix-wf"
	for _, text := range []string{
		fmt.Sprintf(textFaultNoTable, planType), fmt.Sprintf(textFaultNoFull, planType), fmt.Sprintf(textFixNoFull, planType),
		fmt.Sprintf(textFaultNoPlanIn, workflow),
		fmt.Sprintf(textFaultNoPlan, planType), fmt.Sprintf(textFixNoPlan, planType), fmt.Sprintf(textFaultNotApproved, planType), fmt.Sprintf(textFixNotApproved, planType), fmt.Sprintf(textFixWriter, planType), fmt.Sprintf(textFaultTooBig, planType),
		fmt.Sprintf(textFixTooBig, planType), fmt.Sprintf(textFaultNoCmd, planType), fmt.Sprintf(textFaultPlanRead, planType),
	} {
		if len(text) > 100 || !validPoint(runapi.Point{Text: text, Action: "run_again"}) {
			t.Errorf("the point text %q has %d characters, valid %v", text, len(text), validPoint(runapi.Point{Text: text, Action: "run_again"}))
		}
	}
	for _, f := range allFaults() {
		if len(f.point.Text) > 100 || !validPoint(f.point) || f.fixable && f.point.Fix == "" {
			t.Errorf("fault %+v: text of %d characters, valid %v", f, len(f.point.Text), validPoint(f.point))
		}
	}
}

func allFaults() []*suiteFault {
	return []*suiteFault{
		faultOf(suite.ErrNoCommands, "build-plan", true), faultOf(suite.ErrNoFull, "build-plan", true), faultOf(suite.ErrNoCommand, "build-plan", true), faultOf(suite.ErrBadCommand, "build-plan", true),
		faultOf(suite.ErrBadResultFile, "build-plan", true), faultOf(errNoPlan, "build-plan", true), faultOf(errPlanNotApproved, "build-plan", true), faultOf(errNoPlan, "acceptance-lock", false), faultOf(errPlanTooBig, "build-plan", true), faultOf(suite.ErrBadStart, "build-plan", true), faultOf(errors.New("x"), "build-plan", true),
		noGitFault(), noAfterFault(), noRunAPIFault(), noPlanFault("fix"),
		faultOf(&suite.FormatError{Format: strings.Repeat("‮", 40)}, "build-plan", true), faultOf(&suite.FormatError{}, "build-plan", true),
		faultOf(&suite.FormatError{Format: "junit", NoFile: true}, "build-plan", true),
		faultOf(&suite.ColumnError{Problem: suite.ColumnMissing, Column: "Result file"}, "build-plan", true),
		faultOf(&suite.ColumnError{Problem: suite.ColumnTwice, Column: "Result format"}, "build-plan", true),
		faultOf(&suite.ColumnError{Problem: suite.ColumnSpelled, Column: "Result format", Cell: strings.Repeat("‮", 40)}, "build-plan", true),
		faultOf(&suite.ColumnError{Problem: suite.ColumnHidden, Cell: strings.Repeat("‮", 40)}, "build-plan", true),
	}
}

// TestTheLinesOfQoryRunStartWithTheFixInAtMost100Characters: qory run prints each line after "qory run: ",
// so the first line of each, without the prefix "qory run: ", has at most 90 characters. A fault with a fix prints the fix
// first and the cause on the next line, and a line shortens a point text that is longer.
func TestTheLinesOfQoryRunStartWithTheFixInAtMost100Characters(t *testing.T) {
	lines := []string{
		textSuiteSkipped, textSuiteHasLast, textSuiteGreen, textSuiteCut, fmt.Sprintf(textSuiteStands, "changes-requested"),
		fmt.Sprintf(textSuitePosted, "changes-requested"), textSuiteNoRoom, fmt.Sprintf(textSuiteNoPost, "x"), fmt.Sprintf(textSuiteNoClear, "x"), fmt.Sprintf(textSuiteNoFile, "x"),
		endedLine(suite.Outcome{State: suite.Timeout, Commit: suiteSHA, Counts: &suite.Counts{Tests: 100000, Failed: 100000}}),
		endedLine(suite.Outcome{State: suite.Passed, Commit: suiteSHA, Counts: &suite.Counts{Tests: 100000}}),
	}
	for _, f := range allFaults() {
		lines = append(lines, f.line(), shownLine(f.point.Text))
		if f.point.Fix != "" && !strings.HasPrefix(f.line(), f.point.Fix+"\n") {
			t.Errorf("the line of the fault %q does not start with its fix: %q", f.point.Text, f.line())
		}
	}
	for _, text := range []string{
		fmt.Sprintf(textPointNoStartExit, 125), fmt.Sprintf(textPointNoStartExit, 100000), textPointNoStartMac, textPointNoStartNone,
		textPointNoStartShell, textPointNoStartFolder, textPointNoStartClone, textPointNoStartHead, fmt.Sprintf(textPointNoStartCap, 60),
	} {
		lines = append(lines, shownLine(text))
	}
	for _, line := range lines {
		first, _, _ := strings.Cut(line, "\n")
		if len(first) > 90 {
			t.Errorf("the first line %q has %d characters, want at most 90 before \"qory run: \"", first, len(first))
		}
		if strings.HasSuffix(strings.TrimSpace(line), "..") && !strings.HasSuffix(strings.TrimSpace(line), "...") || strings.Contains(line, ".. ") {
			t.Errorf("the line %q has two full stops", line)
		}
	}
	if got := shownLine(textPointNoStartMac); got == textPointNoStartMac || !strings.Contains(got, "Linux") {
		t.Errorf("the macOS line is %q", got)
	}
}

// TestTheTextForAContainerThatDidNotStart: on macOS the point says that the full suite needs a Linux
// machine; elsewhere it gives the exit status of the container, or says that it did not start. Each
// first line has at most 100 characters, and no line ends with two full stops.
func TestTheTextForAContainerThatDidNotStart(t *testing.T) {
	defer func(was string) { goos = was }(goos)
	for _, c := range []struct {
		goos string
		exit int
		want string
	}{
		{"darwin", -1, textPointNoStartMac},
		{"darwin", 125, textPointNoStartMac},
		{"linux", -1, "The full suite did not start, because its container did not start."},
		{"linux", 125, "The full suite did not start, because its container exited with status 125."},
		{"linux", 3, "The full suite did not start, because its container exited with status 3."},
		{"darwin", 71, textPointNoStartClone},
		{"linux", 127, textPointNoStartShell},
	} {
		goos = c.goos
		got := notStartedLine(c.exit)
		if got != c.want || len(got) > 100 || strings.HasSuffix(got, "..") {
			t.Errorf("%s, exit %d: %q, want %q", c.goos, c.exit, got, c.want)
		}
	}
	if textPointNoStartMac != "The full suite needs a Linux machine, and this run's machine runs Docker on macOS." {
		t.Errorf("the macOS text is %q", textPointNoStartMac)
	}
	// The line at the end of the run has the same cause in fewer words, to fit after "qory run: ".
	h := newHelper(t)
	goos = "darwin"
	h.after(&session.AfterResult{Step: 2, State: event.StateFailed, ExitCode: 125}, succeeded)
	if len(*h.said) == 0 || (*h.said)[0] != textShownMac {
		t.Errorf("lines %q", *h.said)
	}
}

// TestTheHostLineAtTheBoundaryOfAndNMore: with "and N more" the host has 11 characters for N of one
// digit and 10 for N of two digits; a host that fits stays whole, one character more is cut, and a cut
// host never ends in "." or "-" before "...".
func TestTheHostLineAtTheBoundaryOfAndNMore(t *testing.T) {
	for _, c := range []struct {
		more  int
		fit   int
		wants string
	}{{1, 11, "and 1 more"}, {12, 10, "and 12 more"}} {
		hosts := make([]string, c.more+1)
		for i := range hosts {
			hosts[i] = "other.example"
		}
		hosts[0] = strings.Repeat("a", c.fit)
		whole := hostsLine(hosts)
		if len(whole) != 100 || !strings.Contains(whole, " "+hosts[0]+" "+c.wants+" in the run's policy") {
			t.Errorf("%d more, a host of %d characters: %q (%d)", c.more, c.fit, whole, len(whole))
		}
		hosts[0] += "a"
		cut := hostsLine(hosts)
		if len(cut) > 100 || !strings.Contains(cut, strings.Repeat("a", c.fit-3)+"... "+c.wants) {
			t.Errorf("%d more, a host of %d characters: %q (%d)", c.more, c.fit+1, cut, len(cut))
		}
	}
	for _, host := range []string{"a.example.com.example", "abcdefghijk-lm-nop.example"} {
		got := hostsLine([]string{host})
		if strings.Contains(got, ".... ") || strings.Contains(got, "-... ") || strings.Contains(got, ".... ") {
			t.Errorf("the cut host in %q ends in a dot or a hyphen", got)
		}
	}
	if got := cutHost("abc.def.example", 7); got != "abc..." {
		t.Errorf("cutHost = %q", got)
	}
	if got := cutHost("abcd.efg.example", 8); got != "abcd..." {
		t.Errorf("cutHost = %q", got)
	}
}

// TestTheProgressLinesAreOneSentence: the line of a suite that ended names its state, the short commit
// and the counts.
func TestTheProgressLinesAreOneSentence(t *testing.T) {
	for _, c := range []struct {
		got  suite.Outcome
		want string
	}{
		{suite.Outcome{State: suite.Passed, Commit: suiteSHA, Counts: &suite.Counts{Tests: 2}}, "the full suite passed on 0123456789ab: 2 tests"},
		{suite.Outcome{State: suite.Failed, Commit: suiteSHA, Counts: &suite.Counts{Tests: 2, Failed: 1}}, "the full suite failed on 0123456789ab: 1 of 2 tests failed"},
		{suite.Outcome{State: suite.Timeout, Commit: suiteSHA}, "the full suite timed out on 0123456789ab"},
		{suite.Outcome{State: suite.Failed}, "the full suite failed"},
	} {
		if got := endedLine(c.got); got != c.want {
			t.Errorf("endedLine = %q, want %q", got, c.want)
		}
	}
}

// TestLaunchFullReadsTheFileOfThePlanTypeAndNoOther: the plan type change-plan is read from the
// artifact of that type, in the file change-plan.md; a build-plan with a full row, and a
// change-plan whose file has another name, give none.
func TestLaunchFullReadsTheFileOfThePlanTypeAndNoOther(t *testing.T) {
	change := fakeVersion{artifact: "change-plan", name: "main", number: 1, runID: "r0", file: "change-plan.md", content: strings.Replace(buildPlanText, "make test", "make change", 1)}
	build := fakeVersion{artifact: "build-plan", name: "main", number: 1, runID: "r0", file: "build-plan.md", content: buildPlanText}
	for _, c := range []struct {
		name     string
		versions []fakeVersion
		want     string
		none     bool
	}{
		{"the type and its file", []fakeVersion{build, change}, "make change", false},
		{"only a build plan", []fakeVersion{build}, "", true},
		{"a file of another name", []fakeVersion{{artifact: "change-plan", name: "main", number: 1, runID: "r0", file: "build-plan.md", content: buildPlanText}}, "", true},
	} {
		t.Run(c.name, func(t *testing.T) {
			api := newFakeAPI(t)
			for _, v := range c.versions {
				api.add(v)
			}
			full, err := launchFull(context.Background(), apiRun{api: api, dir: t.TempDir()}, "change-plan", true)
			if c.none != (err != nil) || !c.none && full.Command != c.want {
				t.Errorf("launchFull = %+v, %v, want command %q, none %v", full, err, c.want, c.none)
			}
			if c.none && !errors.Is(err, errNoPlan) {
				t.Errorf("error %v is no errNoPlan", err)
			}
		})
	}
}

// TestAWorkflowWithNoPlanGetsTheAfterStepThatChecksWhetherHeadMoved: with no plan type, openSuites reads
// no plan, sets the after step with the command noPlanCommand and no result file, and the
// start commit as its tested commit, whatever the last suite record is, and keeps the
// fault for a session that moved HEAD; the fault has no fix, and the agent cannot mend it.
func TestAWorkflowWithNoPlanGetsTheAfterStepThatChecksWhetherHeadMoved(t *testing.T) {
	api := newFakeAPI(t)
	spec := &runSpec{}
	spec.Dir = workspaceRepo(t)
	r := openSuites(context.Background(), suiteSetup{
		run: apiRun{api: api, dir: t.TempDir()}, spec: spec, runID: "r1", walled: true, fullSuite: true,
		workflow: "fix", said: func(string) {}, last: &suiteRecord{path: "/x/suite-1.json", head: suiteSHA},
	})
	if r == nil || r.fault != nil || r.noPlan == nil || len(spec.After) != 10 || spec.After[4] != noPlanCommand || spec.After[5] != "" || spec.After[7] != spec.After[6] || spec.After[6] == "" {
		t.Fatalf("suite %+v, After %q", r, spec.After)
	}
	if api.indexCalls != 0 {
		t.Errorf("the run API was read %d times, want 0", api.indexCalls)
	}
	const text = "Set workflows.fix.plan in the stack: the workflow has no plan."
	if r.noPlan.point.Text != text || r.noPlan.fixable || r.noPlan.point.Fix != "" || len(text) > 100 || !validPoint(r.noPlan.point) {
		t.Errorf("fault %+v", r.noPlan)
	}
}

// TestPlanOfReadsThePlanTypeOfTheRunsWorkflow: the run's workflow and its plan type come from the
// stack's workflows; a workflow that names none, one the stack lacks, and a run with no run code give
// no plan type.
func TestPlanOfReadsThePlanTypeOfTheRunsWorkflow(t *testing.T) {
	workflows := map[string]stack.Workflow{"fix": {Access: stack.AccessWrite, Plan: "change-plan"}, "docs": {Access: stack.AccessWrite}}
	for _, c := range []struct {
		name         string
		code         *codeRun
		workflow, pl string
	}{
		{"a plan", &codeRun{workflow: "fix"}, "fix", "change-plan"},
		{"no plan", &codeRun{workflow: "docs"}, "docs", ""},
		{"no such workflow", &codeRun{workflow: "other"}, "other", ""},
		{"no run code", nil, "", ""},
	} {
		if w, p := planOf(c.code, workflows); w != c.workflow || p != c.pl {
			t.Errorf("%s: planOf = %q, %q, want %q, %q", c.name, w, p, c.workflow, c.pl)
		}
	}
}

// TestAnApprovedVersionThatWasWithdrawnIsNotApproved is a build plan whose approved
// version v1 was withdrawn, with a newer v2 that no gate approved, for a stage that does
// not write the type: the suite does not start for want of an approved version, and v2 is
// not read.
func TestAnApprovedVersionThatWasWithdrawnIsNotApproved(t *testing.T) {
	api := newFakeAPI(t)
	api.add(fakeVersion{artifact: "build-plan", name: "main", number: 1, runID: "r0", approved: true, withdrawn: true, file: "build-plan.md", content: buildPlanText})
	api.add(fakeVersion{artifact: "build-plan", name: "main", number: 2, runID: "r0", file: "build-plan.md", content: buildPlanText})
	_, err := launchFull(context.Background(), apiRun{api: api, dir: t.TempDir()}, "build-plan", false)
	if !errors.Is(err, errPlanNotApproved) {
		t.Errorf("launchFull error = %v, want %v", err, errPlanNotApproved)
	}
}
