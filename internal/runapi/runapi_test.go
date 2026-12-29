package runapi_test

import (
	"bytes"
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
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/qoryai/qory/internal/runapi"
)

// The examples of Core's docs/contract/run-api.md, with the points of
// contracts/harness/v1/verdict.schema.json in place of the text gaps.
const (
	snapshotExample = `{
  "version": 1,
  "work_item": {"id": "wi_1", "number": 12, "url": "https://example.test/wi_1", "take_in": {"number": 2}},
  "run": {"id": "run-1", "number": 57, "workflow": "capture-demo", "round": 2},
  "stage": {"id": "st_1", "name": "Build", "slug": "build", "round": 2, "rounds": 3, "state": "running"},
  "inputs": [
    {"type": "acceptance-criteria", "required": true, "version": {"id": "av_1", "number": 2}}
  ],
  "outputs": [
    {"type": "demo-video", "required": true, "version": null, "check": "missing"}
  ],
  "verdict": {"verdict": "escalate", "points": [{"text": "The checks failed on the cart page.", "action": "run_again"}], "version": {"id": "av_2", "number": 1}},
  "verdicts": [{"verdict": "escalate", "workflow": "capture-demo", "version": {"id": "av_2", "number": 1}}],
  "points": [{"text": "The ticket does not say which cart is empty.", "action": "answer", "question": "q1"}],
  "ticket": {"external_ref": "T-1", "url": "https://example.test/T-1", "title": "A title", "body": "A body",
             "filed_by": {"name": "Dana", "kind": "person"}, "filed_at": "2026-10-31T09:00:00Z", "collection": "c"},
  "instruction": {"text": "Go", "by": {"name": "dana"}, "at": "2026-10-31T09:00:00Z"},
  "comments": [],
  "comments_omitted": 0,
  "answers": [],
  "notes": [
    {"kind": "request_changes", "stage_id": "st_1", "by": {"name": "dana"},
     "note": "Add the empty cart.", "artifact_version_id": "av_1", "at": "2026-10-31T09:00:00Z"}
  ]
}`

	noStageExample = `{
  "version": 1,
  "work_item": {"id": "wi_1", "number": 12, "url": "https://example.test/wi_1"},
  "run": {"id": "run-1", "number": 57, "workflow": null, "round": null},
  "stage": {"id": null, "name": null, "slug": null, "round": null, "rounds": null, "state": null},
  "inputs": [],
  "outputs": [],
  "verdict": null,
  "points": null,
  "comments": [],
  "comments_omitted": 0,
  "answers": [],
  "notes": []
}`

	indexExample = `{
  "version": 1,
  "artifacts": [
    {
      "type": "demo-video",
      "name": "main",
      "stage_id": "st_1",
      "approved_version": "av_1",
      "newest_version": 2,
      "changed_after_approval": true,
      "versions": [
        {
          "id": "av_2",
          "number": 2,
          "writer": {"kind": "run", "run_id": "run-1"},
          "cancelled": true,
          "stage_id": "st_1",
          "note": null,
          "at": "2026-10-31T09:00:00Z",
          "files": [{"filename": "demo.mp4", "content_type": "video/mp4", "size": 1048576, "sha256": "abc"}],
          "approvals": [{"by": {"name": "dana"}, "stage_id": "st_1", "at": "2026-10-31T09:00:00Z"}]
        }
      ]
    }
  ]
}`

	pushedExample = `{"version": 1, "artifact": {"type": "screenshot", "name": "checkout", "version": {"id": "av_3", "number": 3}}}`
)

// serve returns a client whose base URL is on a test server with handler, as the gateway
// has it: <gateway>/v1/runs/run-1.
func serve(t *testing.T, handler http.HandlerFunc) *runapi.Client {
	t.Helper()

	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)

	client, err := runapi.New(server.URL+"/v1/runs/run-1", server.Client())
	if err != nil {
		t.Fatal(err)
	}

	return client
}

func TestMain(m *testing.M) {
	runapi.RetryInterval, runapi.RetryBound, runapi.PaceInterval = 0, 0, 0
	os.Exit(m.Run())
}

// respond returns a handler that writes status and body as JSON.
func respond(status int, body string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}
}

func TestNewChecksTheBaseURL(t *testing.T) {
	for _, base := range []string{
		"",
		"gateway:8080/v1/runs/1",
		"ftp://gateway/v1/runs/1",
		"http://",
		"http://user:secret@gateway/v1/runs/1",
		"http://gateway/v1/runs/1?x=1",
		"http://gateway/v1/runs/1#x",
		"http://gateway/v1/runs/1?",
		"http://gateway/v1/runs/1#",
		"http://gateway\x7f/v1",
		"http://user:secret@gateway:notaport/v1",
		"http://user:s3/cret@gateway/v1/runs/1",
		"ftp://gateway/v1?token=secret",
	} {
		_, err := runapi.New(base, http.DefaultClient)
		if err == nil {
			t.Errorf("New(%q) returned no error", base)
			continue
		}

		if !strings.HasPrefix(err.Error(), "Set the run API's base URL") {
			t.Errorf("New(%q): %q does not start with the fix", base, err)
		}

		if strings.Contains(err.Error(), "secret") || strings.Contains(err.Error(), "s3") {
			t.Errorf("New(%q): %q contains the password", base, err)
		}
	}

	if _, err := runapi.New("http://gateway/v1/runs/1", nil); err == nil {
		t.Error("New with a nil client returned no error")
	}
}

func TestATrailingSlashOnTheBaseURLIsTheSameURL(t *testing.T) {
	var path string

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path = r.URL.Path
		respond(http.StatusOK, snapshotExample)(w, r)
	}))
	defer server.Close()

	client, err := runapi.New(server.URL+"/v1/runs/run-1/", server.Client())
	if err != nil {
		t.Fatal(err)
	}

	if _, err := client.WorkItem(context.Background()); err != nil {
		t.Fatal(err)
	}

	if path != "/v1/runs/run-1/work-item" {
		t.Errorf("path = %q", path)
	}
}

func TestWorkItemReadsTheSnapshot(t *testing.T) {
	client := serve(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/v1/runs/run-1/work-item" {
			t.Errorf("request = %s %s", r.Method, r.URL.Path)
		}

		// The container holds no key: every signature and identity header is the gateway's.
		for name := range r.Header {
			if strings.HasPrefix(name, "X-Qory") || name == "Authorization" {
				t.Errorf("the client sent %s", name)
			}
		}

		if accept := r.Header.Get("Accept"); accept != "" {
			t.Errorf("Accept = %q; the run API returns 406 for anything but JSON", accept)
		}

		respond(http.StatusOK, snapshotExample)(w, r)
	})

	snapshot, err := client.WorkItem(context.Background())
	if err != nil {
		t.Fatal(err)
	}

	if snapshot.WorkItem.ID != "wi_1" || snapshot.WorkItem.Number != 12 || snapshot.WorkItem.TakeIn.Number != 2 {
		t.Errorf("work item = %+v", snapshot.WorkItem)
	}

	if snapshot.Run.Number != 57 || *snapshot.Run.Workflow != "capture-demo" || *snapshot.Run.Round != 2 || *snapshot.Stage.Name != "Build" ||
		*snapshot.Stage.Slug != "build" {
		t.Errorf("run = %+v, stage = %+v", snapshot.Run, snapshot.Stage)
	}

	if snapshot.Inputs[0].Version.ID != "av_1" || snapshot.Outputs[0].Version != nil ||
		snapshot.Outputs[0].Check != "missing" {
		t.Errorf("inputs = %+v, outputs = %+v", snapshot.Inputs, snapshot.Outputs)
	}

	if len(snapshot.Verdicts) != 1 || string(snapshot.Verdicts[0].Verdict) != `"escalate"` {
		t.Errorf("verdicts = %+v", snapshot.Verdicts)
	}

	// A caller prints the whole work item, ticket and notes included, from Raw.
	if string(snapshot.Raw) != snapshotExample {
		t.Errorf("Raw = %s", snapshot.Raw)
	}
}

// TestWorkItemReadsAnyShapeOfPoints reads a work item whose points and verdict points
// have another shape than the verdict format: the client has no member for them.
func TestWorkItemReadsAnyShapeOfPoints(t *testing.T) {
	other := snapshotExample
	for _, r := range [][2]string{
		{`"points": [{"text": "The ticket`, `"points": "one text", "other": [{"text": "The ticket`},
		{`"points": [{"text": "The checks`, `"points": {"text": "The checks`},
		{`"action": "run_again"}], "version"`, `"action": "run_again"}, "version"`},
	} {
		if strings.Count(other, r[0]) != 1 {
			t.Fatalf("the example has %d of %s, want 1", strings.Count(other, r[0]), r[0])
		}
		other = strings.Replace(other, r[0], r[1], 1)
	}

	snapshot, err := serve(t, respond(http.StatusOK, other)).WorkItem(context.Background())
	if err != nil {
		t.Fatal(err)
	}

	if snapshot.WorkItem.ID != "wi_1" {
		t.Errorf("work item = %+v", snapshot.WorkItem)
	}
}

// TestWorkItemReadsTheVerdicts keeps each member of an entry of verdicts as the run API
// sends it, nil when it sends none, in the order of the response. A value of another type,
// such as 7, is kept too, and the rest of the work item is read.
func TestWorkItemReadsTheVerdicts(t *testing.T) {
	const sha = "0123456789abcdef0123456789abcdef01234567"
	old := `"verdicts": [`
	if strings.Count(snapshotExample, old) != 1 {
		t.Fatalf("the example has %d of %s, want 1", strings.Count(snapshotExample, old), old)
	}
	for _, c := range []struct {
		name, entry                     string
		verdict, draft, workflow, stage string
	}{
		{name: "all members", entry: `{"verdict": "passed", "draft_version": "` + sha + `", "workflow": "review-a-small-change", "stage": "st_1"}`,
			verdict: `"passed"`, draft: `"` + sha + `"`, workflow: `"review-a-small-change"`, stage: `"st_1"`},
		{name: "no draft_version and no stage", entry: `{"verdict": "passed", "workflow": "review-a-small-change"}`, verdict: `"passed"`, workflow: `"review-a-small-change"`},
		{name: "null", entry: `{"verdict": null, "draft_version": null, "workflow": null, "stage": null}`, verdict: "null", draft: "null", workflow: "null", stage: "null"},
		{name: "another type", entry: `{"verdict": 7, "version": "av_3", "draft_version": 7, "workflow": {"name": 7}, "stage": [7]}`,
			verdict: "7", draft: "7", workflow: `{"name": 7}`, stage: "[7]"},
	} {
		other := strings.Replace(snapshotExample, old, old+c.entry+", ", 1)
		snapshot, err := serve(t, respond(http.StatusOK, other)).WorkItem(context.Background())
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if snapshot.WorkItem.ID == "" || snapshot.Run.ID == "" {
			t.Errorf("%s: the work item %+v and the run %+v were not read", c.name, snapshot.WorkItem, snapshot.Run)
		}
		if len(snapshot.Verdicts) != 2 || string(snapshot.Verdicts[1].Verdict) != `"escalate"` {
			t.Fatalf("%s: verdicts = %+v", c.name, snapshot.Verdicts)
		}
		v := snapshot.Verdicts[0]
		for _, m := range []struct {
			member string
			got    []byte
			want   string
		}{{"verdict", v.Verdict, c.verdict}, {"draft_version", v.DraftVersion, c.draft}, {"workflow", v.Workflow, c.workflow}, {"stage", v.Stage, c.stage}} {
			if string(m.got) != m.want || (m.want == "") != (m.got == nil) {
				t.Errorf("%s: %s = %q, want %q", c.name, m.member, m.got, m.want)
			}
		}
	}
}

// TestWorkItemReadsAStageWithMembersItDoesNotName reads a work item whose stage has
// members that Snapshot does not name, such as criteria_locked: the read keeps the named
// members, and Raw has the stage as the run API returned it.
func TestWorkItemReadsAStageWithMembersItDoesNotName(t *testing.T) {
	for _, locked := range []string{"true", "false"} {
		old := `"stage": {"id": "st_1",`
		stage := `"stage": {"criteria_locked": ` + locked + `, "later": {"a": [1]}, "id": "st_1",`
		if strings.Count(snapshotExample, old) != 1 {
			t.Fatalf("the example has %d of %s, want 1", strings.Count(snapshotExample, old), old)
		}
		other := strings.Replace(snapshotExample, old, stage, 1)

		snapshot, err := serve(t, respond(http.StatusOK, other)).WorkItem(context.Background())
		if err != nil {
			t.Fatalf("criteria_locked %s: %v", locked, err)
		}

		if *snapshot.Stage.ID != "st_1" || *snapshot.Stage.Slug != "build" || *snapshot.Stage.Rounds != 3 {
			t.Errorf("criteria_locked %s: stage = %+v", locked, snapshot.Stage)
		}

		if string(snapshot.Raw) != other {
			t.Errorf("criteria_locked %s: Raw = %s", locked, snapshot.Raw)
		}
	}
}

// TestWorkItemReadsWhetherTheWorkItemCanReturn: a run with no can_return, or with null, is one
// whose work item cannot return.
func TestWorkItemReadsWhetherTheWorkItemCanReturn(t *testing.T) {
	for member, want := range map[string]bool{"": false, `, "can_return": null`: false, `, "can_return": false`: false, `, "can_return": true`: true} {
		snapshot, err := serve(t, respond(http.StatusOK, `{"version": 1, "run": {"id": "run-1"`+member+`}}`)).WorkItem(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if snapshot.Run.CanReturn != want {
			t.Errorf("a run with %q: CanReturn is %v, want %v", member, snapshot.Run.CanReturn, want)
		}
	}
}

func TestWorkItemReadsAWorkItemInNoStage(t *testing.T) {
	snapshot, err := serve(t, respond(http.StatusOK, noStageExample)).WorkItem(context.Background())
	if err != nil {
		t.Fatal(err)
	}

	if snapshot.Stage.ID != nil || snapshot.Stage.Name != nil || snapshot.Stage.Slug != nil || snapshot.Run.Workflow != nil ||
		snapshot.Verdicts != nil {
		t.Errorf("snapshot = %+v", snapshot)
	}
}

func TestArtifactsReadsTheIndex(t *testing.T) {
	client := serve(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/v1/runs/run-1/artifacts" {
			t.Errorf("request = %s %s", r.Method, r.URL.Path)
		}

		respond(http.StatusOK, indexExample)(w, r)
	})

	index, err := client.Artifacts(context.Background())
	if err != nil {
		t.Fatal(err)
	}

	artifact := index.Artifacts[0]
	if artifact.Type != "demo-video" || *artifact.ApprovedVersion != "av_1" || artifact.NewestVersion != 2 ||
		!artifact.ChangedAfterApproval {
		t.Errorf("artifact = %+v", artifact)
	}

	version := artifact.Versions[0]
	if version.Writer.Kind != "run" || version.Writer.RunID != "run-1" || !version.Cancelled || version.Note != nil ||
		version.Files[0].Size != 1048576 || version.Approvals[0].By.Name != "dana" {
		t.Errorf("version = %+v", version)
	}

	if string(index.Raw) != indexExample {
		t.Errorf("Raw = %s", index.Raw)
	}
}

func file(name string, content []byte) runapi.File {
	sum := sha256.Sum256(content)

	return runapi.File{Filename: name, Size: int64(len(content)), SHA256: hex.EncodeToString(sum[:])}
}

func TestDownloadEscapesTheNameAndChecksTheBytes(t *testing.T) {
	content := []byte("the bytes")
	name := "a b?c#d%e é.png"

	client := serve(t, func(w http.ResponseWriter, r *http.Request) {
		want := "/v1/runs/run-1/artifacts/av_1/files/a%20b%3Fc%23d%25e%20%C3%A9.png"
		if r.RequestURI != want {
			t.Errorf("RequestURI = %q, want %q", r.RequestURI, want)
		}

		_, _ = w.Write(content)
	})

	var out bytes.Buffer
	if err := client.Download(context.Background(), "av_1", file(name, content), &out); err != nil {
		t.Fatal(err)
	}

	if !bytes.Equal(out.Bytes(), content) {
		t.Errorf("bytes = %q", out.Bytes())
	}
}

func TestDownloadSendsNothingButOnePathSegment(t *testing.T) {
	client := serve(t, func(_ http.ResponseWriter, r *http.Request) {
		t.Errorf("request sent: %s", r.RequestURI)
	})

	for _, c := range []struct{ version, name string }{
		{"", "a.png"}, {".", "a.png"}, {"..", "a.png"}, {"a/b", "a.png"},
		{"av_1", ""}, {"av_1", "."}, {"av_1", ".."}, {"av_1", "../a.png"}, {"av_1", `a\b.png`}, {"av_1", "a\x00.png"},
		{"av_1", "a\n.png"}, {"av_1", "a\x7f.png"},
	} {
		err := client.Download(context.Background(), c.version, runapi.File{Filename: c.name}, io.Discard)
		if err == nil || !strings.HasPrefix(err.Error(), "Pull the file by a version id") {
			t.Errorf("Download(%q, %q) = %v", c.version, c.name, err)
		}
	}
}

func TestDownloadFailsOnBytesThatDoNotMatchTheIndex(t *testing.T) {
	content := []byte("the bytes")

	for name, entry := range map[string]runapi.File{
		"shorter in the index": {Filename: "a", Size: 3, SHA256: file("a", content).SHA256},
		"longer in the index":  {Filename: "a", Size: 90, SHA256: file("a", content).SHA256},
		"another digest":       {Filename: "a", Size: int64(len(content)), SHA256: strings.Repeat("0", 64)},
	} {
		t.Run(name, func(t *testing.T) {
			client := serve(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(content) })

			err := client.Download(context.Background(), "av_1", entry, io.Discard)
			if err == nil || !strings.HasPrefix(err.Error(), "Pull a again.") {
				t.Errorf("err = %v", err)
			}
		})
	}
}

// failingWriter is a destination that is full.
type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) { return 0, errors.New("no space left on device") }

func TestDownloadReportsAFailedWriteApartFromTheResponse(t *testing.T) {
	content := []byte("the bytes")
	client := serve(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(content) })

	err := client.Download(context.Background(), "av_1", file("a", content), failingWriter{})
	if err == nil || !strings.HasPrefix(err.Error(), "Check where a is written, then pull it again.") ||
		!strings.Contains(err.Error(), "no space left on device") {
		t.Errorf("err = %v", err)
	}
}

// TestDownloadFailsOnAConnectionThatEndsEarly is a file whose connection ends after part of
// it: the download fails, and is not sent again, since part of the file is written.
func TestDownloadFailsOnAConnectionThatEndsEarly(t *testing.T) {
	retrying(t, 0, time.Minute)

	content := []byte("the bytes")

	client, counts := answers(t, func(_ int, w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(content[:4])
		w.(http.Flusher).Flush()
		panic(http.ErrAbortHandler)
	})

	err := client.Download(context.Background(), "av_1", file("a", content), io.Discard)
	if err == nil || !strings.HasPrefix(err.Error(), "Pull a again.") || !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Errorf("err = %v", err)
	}

	if requests := counts(); requests != 1 {
		t.Errorf("requests = %d, want 1", requests)
	}
}

func TestDownloadReadsNoMoreThanTheIndexLists(t *testing.T) {
	entry := runapi.File{Filename: "a", Size: 3, SHA256: strings.Repeat("0", 64)}
	client := serve(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(make([]byte, 1<<20)) })

	var out bytes.Buffer
	if err := client.Download(context.Background(), "av_1", entry, &out); err == nil {
		t.Fatal("no error")
	}

	if out.Len() > 4 {
		t.Errorf("wrote %d bytes", out.Len())
	}
}

func TestDownloadReportsAnErrorStatus(t *testing.T) {
	client := serve(t, respond(http.StatusNotFound, `{"error":"not_found"}`))

	err := client.Download(context.Background(), "av_1", file("a", nil), io.Discard)
	if !runapi.HasCode(err, runapi.CodeNotFound) {
		t.Fatalf("err = %v", err)
	}

	want := "Pull the artifact index again, and use a version id and a filename from it. " +
		"GET /artifacts/av_1/files/a returned 404 not_found."
	if err.Error() != want {
		t.Errorf("err = %q", err)
	}
}

func TestPushArtifactSendsTheBodyTheRunAPIReads(t *testing.T) {
	content := []byte{0xff, 0x00, 0xfe}

	client := serve(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/runs/run-1/artifacts" {
			t.Errorf("request = %s %s", r.Method, r.URL.Path)
		}

		if got := r.Header.Get("Content-Type"); got != "application/json" {
			t.Errorf("Content-Type = %q", got)
		}

		raw, _ := io.ReadAll(r.Body)

		var body map[string]any
		if err := json.Unmarshal(raw, &body); err != nil {
			t.Fatal(err)
		}

		want := fmt.Sprintf(`{"type":"screenshot","name":"checkout","note":"After the fix.",`+
			`"files":[{"filename":"checkout.png","content_type":"image/png","content_base64":%q}]}`,
			base64.StdEncoding.EncodeToString(content))
		if string(raw) != want {
			t.Errorf("body = %s", raw)
		}

		respond(http.StatusCreated, pushedExample)(w, r)
	})

	pushed, err := client.PushArtifact(context.Background(), runapi.Push{
		Type: "screenshot", Name: "checkout", Note: "After the fix.",
		Files: []runapi.PushFile{{Filename: "checkout.png", ContentType: "image/png", Content: content}},
	})
	if err != nil {
		t.Fatal(err)
	}

	if pushed.Type != "screenshot" || pushed.Name != "checkout" || pushed.Version.ID != "av_3" || pushed.Version.Number != 3 {
		t.Errorf("pushed = %+v", pushed)
	}
}

func TestPushArtifactLeavesOutAnEmptyNameAndNote(t *testing.T) {
	client := serve(t, func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)

		// A nil Content is an empty file: the run API returns 400 for null.
		want := `{"type":"screenshot","files":[{"filename":"a.png","content_type":"image/png","content_base64":""}]}`
		if string(raw) != want {
			t.Errorf("body = %s", raw)
		}

		respond(http.StatusCreated, pushedExample)(w, r)
	})

	_, err := client.PushArtifact(context.Background(), runapi.Push{
		Type: "screenshot", Files: []runapi.PushFile{{Filename: "a.png", ContentType: "image/png"}},
	})
	if err != nil {
		t.Fatal(err)
	}
}

// TestProcessTypesAreTheFourThatApiaryReads pins the list: Qory Apiary's run API refuses a
// withdrawal of these types with 422 type_not_withdrawable.
func TestProcessTypesAreTheFourThatApiaryReads(t *testing.T) {
	want := []string{"questions", "review-comments", "verdict", "proposal"}
	if fmt.Sprint(runapi.ProcessTypes) != fmt.Sprint(want) {
		t.Errorf("ProcessTypes = %v, want %v", runapi.ProcessTypes, want)
	}
}

func TestPushArtifactSendsAWithdrawalWithNoFiles(t *testing.T) {
	client := serve(t, func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)

		want := `{"type":"demo-script","name":"scenario-2","withdraw":true,"files":[]}`
		if string(raw) != want {
			t.Errorf("body = %s", raw)
		}

		respond(http.StatusCreated, pushedExample)(w, r)
	})

	_, err := client.PushArtifact(context.Background(), runapi.Push{Type: "demo-script", Name: "scenario-2", Withdraw: true})
	if err != nil {
		t.Fatal(err)
	}
}

func TestArtifactsReadsAWithdrawnVersion(t *testing.T) {
	index := `{"version":1,"artifacts":[{"type":"demo-script","name":"scenario-2","stage_id":null,"approved_version":null,` +
		`"newest_version":2,"changed_after_approval":false,"versions":[` +
		`{"id":"av_1","number":1,"writer":{"kind":"run","run_id":"r"},"cancelled":false,"withdrawn":false,"files":[],"approvals":[]},` +
		`{"id":"av_2","number":2,"writer":{"kind":"run","run_id":"r"},"cancelled":false,"withdrawn":true,"files":[],"approvals":[]}]}]}`

	client := serve(t, respond(http.StatusOK, index))

	got, err := client.Artifacts(context.Background())
	if err != nil {
		t.Fatal(err)
	}

	versions := got.Artifacts[0].Versions
	if versions[0].Withdrawn || !versions[1].Withdrawn || len(versions[1].Files) != 0 {
		t.Errorf("versions = %+v", versions)
	}
}

// TestArtifactsReadsTheWritersWorkflow reads writer.workflow of each version: a string for
// a run with a workflow, nil for null and for a version with no member, as a person's.
func TestArtifactsReadsTheWritersWorkflow(t *testing.T) {
	index := `{"version":1,"artifacts":[{"type":"check-lock","name":"main","stage_id":null,"approved_version":null,` +
		`"newest_version":3,"changed_after_approval":false,"versions":[` +
		`{"id":"av_1","number":1,"writer":{"kind":"run","run_id":"r","workflow":"write-checks"},"cancelled":false,"withdrawn":false,"files":[],"approvals":[]},` +
		`{"id":"av_2","number":2,"writer":{"kind":"run","run_id":"r","workflow":null},"cancelled":false,"withdrawn":false,"files":[],"approvals":[]},` +
		`{"id":"av_3","number":3,"writer":{"kind":"person","name":"Ada"},"cancelled":false,"withdrawn":false,"files":[],"approvals":[]}]}]}`

	client := serve(t, respond(http.StatusOK, index))

	got, err := client.Artifacts(context.Background())
	if err != nil {
		t.Fatal(err)
	}

	versions := got.Artifacts[0].Versions
	if w := versions[0].Writer.Workflow; w == nil || *w != "write-checks" {
		t.Errorf("version 1 has the workflow %v, want write-checks", w)
	}
	for _, v := range versions[1:] {
		if v.Writer.Workflow != nil {
			t.Errorf("version %d has the workflow %q, want none", v.Number, *v.Writer.Workflow)
		}
	}
}

func TestPushArtifactSendsNothingOverTheLimit(t *testing.T) {
	client := serve(t, func(_ http.ResponseWriter, r *http.Request) {
		t.Errorf("request sent: %s", r.RequestURI)
	})

	for name, content := range map[string][]byte{
		// Base64 makes 3 bytes 4: the content alone passes the limit.
		"files": make([]byte, runapi.MaxBody/4*3+3),
		// The encoded files fit, and the members around them pass the limit.
		"whole request": make([]byte, runapi.MaxBody/4*3),
	} {
		t.Run(name, func(t *testing.T) {
			_, err := client.PushArtifact(context.Background(), runapi.Push{
				Type:  "demo-video",
				Files: []runapi.PushFile{{Filename: "a.mp4", ContentType: "video/mp4", Content: content}},
			})
			if !runapi.HasCode(err, runapi.CodePayloadTooLarge) {
				t.Fatalf("err = %v", err)
			}

			if !strings.HasPrefix(err.Error(), "Shrink the files of this version of demo-video") {
				t.Errorf("err = %q", err)
			}
		})
	}
}

func TestPushArtifactSendsNoMoreFilesThanTheRunAPITakes(t *testing.T) {
	client := serve(t, func(_ http.ResponseWriter, r *http.Request) {
		t.Errorf("request sent: %s", r.RequestURI)
	})

	_, err := client.PushArtifact(context.Background(), runapi.Push{
		Type: "screenshot", Files: make([]runapi.PushFile, runapi.MaxFiles+1),
	})
	if !runapi.HasCode(err, runapi.CodeTooManyFiles) {
		t.Fatalf("err = %v", err)
	}

	if want := "Push at most 100 files in one version of screenshot. This version has 101."; err.Error() != want {
		t.Errorf("err = %q", err)
	}
}

func TestAnUnavailablePushSaysToReadTheIndexFirst(t *testing.T) {
	for name, body := range map[string]string{
		"no message": `{"error":"unavailable"}`,
		"a message":  `{"error":"unavailable","message":"Retry the request."}`,
	} {
		t.Run(name, func(t *testing.T) {
			client := serve(t, respond(http.StatusServiceUnavailable, body))

			_, err := client.PushVerdict(context.Background(), runapi.VerdictPassed, nil, nil, nil)

			want := "Read the artifact index, and try again if the version is not there. " +
				"POST /verdict may have stored it (503 unavailable)."
			if err == nil || err.Error() != want {
				t.Errorf("err = %v", err)
			}
		})
	}
}

func TestPushVerdictSendsTheBodyTheRunAPIReads(t *testing.T) {
	for _, c := range []struct {
		verdict string
		points  []runapi.Point
		want    string
	}{
		{runapi.VerdictChangesRequested, nil, `{"verdict":"changes-requested"}`},
		{runapi.VerdictEscalate, []runapi.Point{
			{Text: "The spec does not say which customers see the price.", Action: runapi.ActionAnswer, Question: "q4"},
			{Text: "The checks script failed.", Action: runapi.ActionRunAgain},
		}, `{"verdict":"escalate","points":[{"text":"The spec does not say which customers see the price.","action":"answer","question":"q4"},` +
			`{"text":"The checks script failed.","action":"run_again"}]}`},
		{runapi.VerdictChangesRequested, []runapi.Point{
			{Text: "The checks script failed.", Action: runapi.ActionRunAgain, Fix: "Fix the link to /docs/start."},
		}, `{"verdict":"changes-requested","points":[{"text":"The checks script failed.","action":"run_again","fix":"Fix the link to /docs/start."}]}`},
		// Escaped, 20 points of 500 of these would pass the limit of the body.
		{runapi.VerdictEscalate, []runapi.Point{{Text: "a < b & c", Action: runapi.ActionRunAgain}},
			`{"verdict":"escalate","points":[{"text":"a < b & c","action":"run_again"}]}`},
	} {
		client := serve(t, func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodPost || r.URL.Path != "/v1/runs/run-1/verdict" {
				t.Errorf("request = %s %s", r.Method, r.URL.Path)
			}

			if raw, _ := io.ReadAll(r.Body); string(raw) != c.want {
				t.Errorf("body = %s", raw)
			}

			respond(http.StatusCreated,
				`{"version": 1, "artifact": {"type": "verdict", "name": "main", "version": {"id": "av_4", "number": 4}}}`)(w, r)
		})

		pushed, err := client.PushVerdict(context.Background(), c.verdict, c.points, nil, nil)
		if err != nil {
			t.Fatal(err)
		}

		if pushed.Type != "verdict" || pushed.Version.Number != 4 {
			t.Errorf("pushed = %+v", pushed)
		}
	}
}

// TestPushVerdictSendsTheTrack sends track after points, as the member track, and stage
// after track, as the member stage, and sends no member for a nil track or stage.
func TestPushVerdictSendsTheTrack(t *testing.T) {
	points := []runapi.Point{{Text: "The checks script failed.", Action: runapi.ActionRunAgain}}
	stage := &runapi.Stage{ID: "st_0000000001", Reason: "The code is written."}

	for _, c := range []struct {
		verdict string
		points  []runapi.Point
		track   *runapi.Track
		stage   *runapi.Stage
		want    string
	}{
		{runapi.VerdictPassed, nil, &runapi.Track{ID: "small-change", Reason: "One file < two & more."}, nil,
			`{"verdict":"passed","track":{"id":"small-change","reason":"One file < two & more."}}`},
		{runapi.VerdictChangesRequested, points, &runapi.Track{ID: "standard", Reason: "A person decides."}, nil,
			`{"verdict":"changes-requested","points":[{"text":"The checks script failed.","action":"run_again"}],` +
				`"track":{"id":"standard","reason":"A person decides."}}`},
		{runapi.VerdictPassed, nil, nil, nil, `{"verdict":"passed"}`},
		{runapi.VerdictPassed, nil, nil, stage, `{"verdict":"passed","stage":{"id":"st_0000000001","reason":"The code is written."}}`},
		{runapi.VerdictPassed, nil, &runapi.Track{ID: "small-change", Reason: "One file."}, stage,
			`{"verdict":"passed","track":{"id":"small-change","reason":"One file."},"stage":{"id":"st_0000000001","reason":"The code is written."}}`},
	} {
		client := serve(t, func(w http.ResponseWriter, r *http.Request) {
			if raw, _ := io.ReadAll(r.Body); string(raw) != c.want {
				t.Errorf("body = %s, want %s", raw, c.want)
			}

			respond(http.StatusCreated,
				`{"version": 1, "artifact": {"type": "verdict", "name": "main", "version": {"id": "av_4", "number": 4}}}`)(w, r)
		})

		if _, err := client.PushVerdict(context.Background(), c.verdict, c.points, c.track, c.stage); err != nil {
			t.Fatal(err)
		}
	}
}

func TestErrorsStartWithTheFix(t *testing.T) {
	const get = "GET /work-item"

	for _, c := range []struct {
		name   string
		status int
		header string
		body   string
		code   string
		want   string
	}{
		{
			"a message of the run API", http.StatusUnprocessableEntity, "",
			`{"error":"unknown_type","type":"submission","message":"Define the artifact type submission in the workspace's Artifact types, then run the round again."}`,
			runapi.CodeUnknownType,
			"Define the artifact type submission in the workspace's Artifact types, then run the round again.",
		},
		{
			"invalid request", http.StatusBadRequest, "", `{"error":"invalid_request","names":["files[0].filename"]}`,
			runapi.CodeInvalidRequest, "Fix files[0].filename in the request. GET /work-item returned 400 invalid_request.",
		},
		{
			"unauthorized", http.StatusUnauthorized, "", `{"error":"unauthorized"}`, runapi.CodeUnauthorized,
			"Check the access key of the run's gateway in Qory Apiary, and the clock of the gateway's host. " +
				"GET /work-item did not verify (401 unauthorized).",
		},
		{
			"an unknown run", http.StatusNotFound, "", `{"error":"not_found"}`, runapi.CodeNotFound,
			"Check the run id in the run API's base URL. GET /work-item returned 404 not_found: the run is unknown, " +
				"goes through another gateway, or has no work item.",
		},
		{
			"the error page", http.StatusNotFound, "", `<html>Not Found</html>`, "",
			"Turn on the feature workflow_model in Qory Apiary, and check that the run's gateway forwards the run API. " +
				"GET /work-item returned 404 with no error code.",
		},
		{
			"inputs", http.StatusConflict, "", `{"error":"inputs_invalid"}`, runapi.CodeInputsInvalid,
			"Fix the ticket or the work item. One of its values breaks the rules for a run's inputs " +
				"(GET /work-item returned 409 inputs_invalid).",
		},
		{
			"ticket", http.StatusGone, "", `{"error":"ticket_gone"}`, runapi.CodeTicketGone,
			"Take the ticket in again. The ticket of this work item is no longer in Qory Apiary " +
				"(GET /work-item returned 410 ticket_gone).",
		},
		{
			"too large", http.StatusRequestEntityTooLarge, "", `{"error":"payload_too_large"}`, runapi.CodePayloadTooLarge,
			"Shrink the request to at most 33554432 bytes encoded. GET /work-item returned 413 payload_too_large.",
		},
		{
			"rate limit", http.StatusTooManyRequests, "12", `{"error":"rate_limited"}`, runapi.CodeRateLimited,
			"Try again in 12 seconds. The gateway's access key is over its rate limit (GET /work-item returned 429 rate_limited).",
		},
		{
			"rate limit of one second", http.StatusTooManyRequests, "1", `{"error":"rate_limited"}`, runapi.CodeRateLimited,
			"Try again in 1 second. The gateway's access key is over its rate limit (GET /work-item returned 429 rate_limited).",
		},
		{
			"rate limit with no wait", http.StatusTooManyRequests, "", `{"error":"rate_limited"}`, runapi.CodeRateLimited,
			"Try again in a minute. The gateway's access key is over its rate limit (GET /work-item returned 429 rate_limited).",
		},
		{
			"an answer of the gateway's route", http.StatusBadGateway, "",
			`{"error":"answer_unverified","message":"Check the access key of the run's gateway."}`,
			runapi.CodeAnswerUnverified, "Check the access key of the run's gateway.",
		},
		{
			"unavailable", http.StatusServiceUnavailable, "", `{"error":"unavailable"}`, runapi.CodeUnavailable,
			"Try again. Qory Apiary could not complete GET /work-item (503 unavailable).",
		},
		{
			"another code", http.StatusTeapot, "", `{"error":"teapot"}`, "teapot",
			"Check the logs of the run's gateway. GET /work-item returned 418 teapot.",
		},
		{
			"no JSON", http.StatusBadGateway, "", `bad gateway`, "",
			"Check the logs of the run's gateway. GET /work-item returned 502.",
		},
		{
			"another success", http.StatusNoContent, "", ``, "",
			"Check the logs of the run's gateway. GET /work-item returned 204.",
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			// A 429 waits at least 1 second, so none is sent again.
			readDeadline(t, time.Second)

			client := serve(t, func(w http.ResponseWriter, r *http.Request) {
				if c.header != "" {
					w.Header().Set("Retry-After", c.header)
				}

				respond(c.status, c.body)(w, r)
			})

			_, err := client.WorkItem(context.Background())

			var apiError *runapi.Error
			if !errors.As(err, &apiError) {
				t.Fatalf("err = %v", err)
			}

			if apiError.Status != c.status || apiError.Code != c.code || apiError.Request != get {
				t.Errorf("error = %+v", apiError)
			}

			if err.Error() != c.want {
				t.Errorf("err = %q\nwant  %q", err, c.want)
			}
		})
	}
}

func TestATooLargeVerdictHasTheVerdictLimit(t *testing.T) {
	client := serve(t, respond(http.StatusRequestEntityTooLarge, `{"error":"payload_too_large"}`))

	_, err := client.PushVerdict(context.Background(), runapi.VerdictPassed, nil, nil, nil)

	want := "Shrink the request to at most 65536 bytes encoded. POST /verdict returned 413 payload_too_large."
	if err == nil || err.Error() != want {
		t.Errorf("err = %v", err)
	}
}

func TestAPushErrorHasItsMembers(t *testing.T) {
	client := serve(t, respond(http.StatusUnprocessableEntity,
		`{"error":"too_large","type":"demo-video","limit":209715200,"message":"Shrink the files of one version of demo-video to at most 209715200 bytes together."}`))

	_, err := client.PushArtifact(context.Background(), runapi.Push{Type: "demo-video"})

	var apiError *runapi.Error
	if !errors.As(err, &apiError) {
		t.Fatalf("err = %v", err)
	}

	if apiError.Type != "demo-video" || apiError.Limit != 209715200 || apiError.Code != runapi.CodeTooLarge {
		t.Errorf("error = %+v", apiError)
	}
}

// TestAnAnswerMemberInAnotherCaseIsNotRead reads each answer of the run API with a second
// member written in another case after the defined one, such as "Version" beside
// "version": the client keeps the defined member's value. A build that matches member
// names in any case fails here.
func TestAnAnswerMemberInAnotherCaseIsNotRead(t *testing.T) {
	snapshot := strings.Replace(snapshotExample, `"notes": [`, `"pushed_commits": [{"system": "github", "path": "o/r",`+
		` "commit": "abc", "run_id": "run-0", "cancelled": false, "at": "2026-10-30T09:00:00Z"}],
  "notes": [`, 1)
	// read is the answer body as the client reads it, without Raw.
	read := map[string]func(t *testing.T, body string) (any, error){
		"work item": func(t *testing.T, body string) (any, error) {
			got, err := serve(t, respond(http.StatusOK, body)).WorkItem(context.Background())
			if got != nil {
				got.Raw = nil
			}
			return got, err
		},
		"index": func(t *testing.T, body string) (any, error) {
			got, err := serve(t, respond(http.StatusOK, body)).Artifacts(context.Background())
			if got != nil {
				got.Raw = nil
			}
			return got, err
		},
		"push": func(t *testing.T, body string) (any, error) {
			return serve(t, respond(http.StatusCreated, body)).PushArtifact(context.Background(), runapi.Push{Type: "screenshot"})
		},
		"error": func(t *testing.T, body string) (any, error) {
			_, err := serve(t, respond(http.StatusUnprocessableEntity, body)).PushArtifact(context.Background(), runapi.Push{Type: "screenshot"})
			return nil, err
		},
	}
	tooLarge := `{"error":"too_large","type":"demo-video","limit":1,"names":["a"],"message":"m","findings":["f"]}`
	for _, c := range []struct {
		answer, body, defined, variant string
	}{
		{"work item", snapshot, `"version": 1,`, `"Version": 2,`},
		{"work item", snapshot, `"url": "https://example.test/wi_1"`, `, "ID": "wi_2"`},
		{"work item", snapshot, `"workflow": "capture-demo", "round": 2`, `, "Number": 58`},
		{"work item", snapshot, `"state": "running"`, `, "Name": "Other"`},
		{"work item", snapshot, `"version": {"id": "av_1", "number": 2}`, `, "Required": false`},
		{"work item", snapshot, `{"id": "av_1", "number": 2`, `, "ID": "av_9"`},
		{"work item", snapshot, `"check": "missing"`, `, "Check": "passed"`},
		{"work item", snapshot, `"verdict": "escalate", "workflow": "capture-demo"`, `, "Verdict": "passed"`},
		{"work item", snapshot, `"at": "2026-10-30T09:00:00Z"`, `, "Commit": "def"`},
		{"work item", snapshot, `"comments_omitted": 0,`, ` "Inputs": [], "Notes": [], "Run": {"number": 1},`},
		{"index", indexExample, `"version": 1,`, `"Version": 2,`},
		{"index", indexExample, `"newest_version": 2,`, ` "Newest_Version": 3,`},
		{"index", indexExample, `"cancelled": true,`, ` "Cancelled": false,`},
		{"index", indexExample, `"run_id": "run-1"`, `, "Kind": "person"`},
		{"index", indexExample, `"sha256": "abc"`, `, "Size": 1`},
		{"index", indexExample, `"by": {"name": "dana"`, `, "Name": "eve"`},
		{"index", indexExample, "\n    }\n  ]", `, "Artifacts": []`},
		{"push", pushedExample, `"number": 3`, `, "Number": 4`},
		{"push", pushedExample, `"name": "checkout"`, `, "Name": "other"`},
		{"push", pushedExample, `"number": 3}}`, `, "Artifact": {"name": "other"}`},
		{"error", tooLarge, `"error":"too_large"`, `,"Error":"other"`},
		{"error", tooLarge, `"findings":["f"]`, `,"Type":"other","Limit":2,"Names":[],"Message":"","Findings":[]`},
	} {
		t.Run(c.answer+" "+c.variant, func(t *testing.T) {
			if strings.Count(c.body, c.defined) != 1 {
				t.Fatalf("the body has %q %d times, want once", c.defined, strings.Count(c.body, c.defined))
			}
			body := strings.Replace(c.body, c.defined, c.defined+c.variant, 1)
			want, wantErr := read[c.answer](t, c.body)
			got, err := read[c.answer](t, body)
			if !reflect.DeepEqual(got, want) || !reflect.DeepEqual(err, wantErr) {
				t.Errorf("read %+v, %v, want %+v, %v", got, err, want, wantErr)
			}
		})
	}
}

// TestAWorkItemWithNoRunNumberIsRead is a response with no run number: only the push step
// uses the number, so the client returns the snapshot with 0.
func TestAWorkItemWithNoRunNumberIsRead(t *testing.T) {
	snapshot, err := serve(t, respond(http.StatusOK, `{"version":1,"run":{"id":"run-1"}}`)).WorkItem(context.Background())
	if err != nil {
		t.Fatal(err)
	}

	if snapshot.Run.Number != 0 {
		t.Errorf("run = %+v", snapshot.Run)
	}
}

func TestResponsesTheClientCannotRead(t *testing.T) {
	for name, c := range map[string]struct {
		body string
		want string
	}{
		"no JSON":         {`<html>`, "Check the run's gateway. The response to GET /work-item is not the run API's JSON"},
		"another shape":   {`{"version":1,"inputs":"none"}`, "Check the run's gateway. The response to GET /work-item is not the run API's JSON"},
		"newer version":   {`{"version":2}`, "Update qory. This qory reads version 1 of the run API, and GET /work-item returned version 2."},
		"no version":      {`{}`, "Check the run's gateway. The response to GET /work-item has no version."},
		"a long response": {`{"version":1,"x":"` + strings.Repeat("a", 16<<20) + `"}`, "Check the run's gateway. The response to GET /work-item is over"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := serve(t, respond(http.StatusOK, c.body)).WorkItem(context.Background())
			if err == nil || !strings.HasPrefix(err.Error(), c.want) {
				t.Errorf("err = %v", err)
			}
		})
	}
}

func TestAGatewayThatCannotBeReachedIsReported(t *testing.T) {
	server := httptest.NewServer(http.NotFoundHandler())
	base := server.URL + "/v1/runs/run-1"
	server.Close()

	client, err := runapi.New(base, http.DefaultClient)
	if err != nil {
		t.Fatal(err)
	}

	_, err = client.WorkItem(context.Background())

	want := "Check that the run's gateway is reachable at " + base + ". GET /work-item failed: "
	if err == nil || !strings.HasPrefix(err.Error(), want) {
		t.Errorf("err = %v", err)
	}
}

func TestACancelledContextIsNotAGatewayError(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	_, err := serve(t, respond(http.StatusOK, snapshotExample)).WorkItem(ctx)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}

	if !strings.HasPrefix(err.Error(), "Run the command again.") {
		t.Errorf("err = %q", err)
	}
}

func TestPushVerdictSendsTheRunsRequest(t *testing.T) {
	const body = `{"verdict":"escalate","points":[{"text":"The checks script failed.","action":"run_again"}],"track":{"id":"small","reason":"One file."}}`
	var headers http.Header
	client := serve(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/runs/run-1/verdict" {
			t.Errorf("request = %s %s", r.Method, r.URL.Path)
		}
		headers = r.Header.Clone()
		if raw, _ := io.ReadAll(r.Body); string(raw) != body {
			t.Errorf("body = %s", raw)
		}
		respond(http.StatusCreated,
			`{"version": 1, "artifact": {"type": "verdict", "name": "main", "version": {"id": "av_4", "number": 4}}}`)(w, r)
	})

	pushed, err := client.PushVerdict(context.Background(), runapi.VerdictEscalate,
		[]runapi.Point{{Text: "The checks script failed.", Action: runapi.ActionRunAgain}},
		&runapi.Track{ID: "small", Reason: "One file."}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if pushed.Type != "verdict" || pushed.Version.Number != 4 {
		t.Errorf("pushed = %+v", pushed)
	}
	if got := headers.Get("Content-Type"); got != "application/json" {
		t.Errorf("Content-Type = %q", got)
	}
}

func TestPushVerdictMapsTheErrorsOfThePost(t *testing.T) {
	for _, c := range []struct {
		name   string
		status int
		body   string
		code   string
	}{
		{"a refused document", http.StatusUnprocessableEntity, `{"error":"invalid_verdict","message":"Fix the verdict."}`, "invalid_verdict"},
		{"a missing run", http.StatusNotFound, `{"error":"unknown_run"}`, "unknown_run"},
		{"a rate limit", http.StatusTooManyRequests, `{"error":"rate_limited"}`, runapi.CodeRateLimited},
		{"an unavailable run API", http.StatusServiceUnavailable, `{"error":"unavailable"}`, "unavailable"},
	} {
		t.Run(c.name, func(t *testing.T) {
			client := serve(t, respond(c.status, c.body))

			_, err := client.PushVerdict(context.Background(), runapi.VerdictPassed, nil, nil, nil)

			var apiError *runapi.Error
			if !errors.As(err, &apiError) || apiError.Status != c.status || apiError.Code != c.code || apiError.Request != "POST /verdict" {
				t.Fatalf("err = %v, error = %+v", err, apiError)
			}
		})
	}
}

// verdictOfBytes returns one point such that the body of an escalate verdict with it has
// exactly size bytes.
func verdictOfBytes(t *testing.T, size int) []runapi.Point {
	t.Helper()

	empty, err := runapi.VerdictBody(runapi.VerdictEscalate, []runapi.Point{{Action: runapi.ActionRunAgain}}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}

	return []runapi.Point{{Text: strings.Repeat("a", size-len(empty)), Action: runapi.ActionRunAgain}}
}

func TestPushVerdictRefusesABodyOverTheVerdictLimit(t *testing.T) {
	client := serve(t, func(http.ResponseWriter, *http.Request) { t.Error("a request went out") })

	_, err := client.PushVerdict(context.Background(), runapi.VerdictEscalate, verdictOfBytes(t, 64<<10+1), nil, nil)

	var apiError *runapi.Error
	if !errors.As(err, &apiError) || apiError.Code != runapi.CodePayloadTooLarge || apiError.Limit != 64<<10 {
		t.Fatalf("err = %v", err)
	}
}

func TestPushVerdictAcceptsABodyOfExactlyTheLimit(t *testing.T) {
	var got int
	client := serve(t, func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		got = len(raw)
		respond(http.StatusCreated,
			`{"version": 1, "artifact": {"type": "verdict", "name": "main", "version": {"id": "av_4", "number": 4}}}`)(w, r)
	})

	if _, err := client.PushVerdict(context.Background(), runapi.VerdictEscalate, verdictOfBytes(t, 64<<10), nil, nil); err != nil {
		t.Fatal(err)
	}
	if got != 64<<10 {
		t.Errorf("the server read %d bytes, want %d", got, 64<<10)
	}
}

func TestPushedCommitsBodyIsTheBodyTheRunAPIReads(t *testing.T) {
	const commit = "0123456789abcdef0123456789abcdef01234567"

	body, err := runapi.PushedCommitsBody([]runapi.PushedCommit{
		{System: "github.com", Path: "acme/web", Collection: "R_1001", WritePath: "qory/wi_1", Commit: commit},
		{System: "github.com", Path: "acme/lib", Collection: "R_1002", WritePath: "pr-34", Commit: strings.Repeat("b", 64)},
	})
	if err != nil {
		t.Fatal(err)
	}

	want := `{"repositories":[{"system":"github.com","path":"acme/web","collection":"R_1001","write_path":"qory/wi_1","commit":"` + commit +
		`"},{"system":"github.com","path":"acme/lib","collection":"R_1002","write_path":"pr-34","commit":"` + strings.Repeat("b", 64) + `"}]}`
	if string(body) != want {
		t.Errorf("body = %s, want %s", body, want)
	}
}

func TestPushedCommitsBodyRejectsAnInvalidList(t *testing.T) {
	good := runapi.PushedCommit{System: "s", Path: "p", Collection: "c", WritePath: "w", Commit: strings.Repeat("a", 40)}

	for name, commits := range map[string][]runapi.PushedCommit{
		"none":          nil,
		"65":            append(make([]runapi.PushedCommit, 64), good),
		"short":         {{System: "s", Path: "p", Collection: "c", WritePath: "w", Commit: "abc1234"}},
		"uppercase":     {{System: "s", Path: "p", Collection: "c", WritePath: "w", Commit: strings.Repeat("A", 40)}},
		"no collection": {{System: "s", Path: "p", WritePath: "w", Commit: strings.Repeat("a", 40)}},
		"no write_path": {{System: "s", Path: "p", Collection: "c", Commit: strings.Repeat("a", 40)}},
	} {
		if body, err := runapi.PushedCommitsBody(commits); body != nil || !runapi.HasCode(err, runapi.CodeInvalidRequest) {
			t.Errorf("%s: body = %s, err = %v, want invalid_request", name, body, err)
		}
	}
}

// pushedBody is the body that qory sends for commits.
func pushedBody(t *testing.T, commits []runapi.PushedCommit) []byte {
	t.Helper()

	body, err := runapi.EncodePushedCommits(commits)
	if err != nil {
		t.Fatal(err)
	}

	return body
}

func TestSplitPushedCommitsKeepsOrderAndBothLimits(t *testing.T) {
	quotes := strings.Repeat(`"`, 256)

	var commits []runapi.PushedCommit
	for i := range 128 {
		commits = append(commits, runapi.PushedCommit{System: quotes, Path: quotes, Commit: fmt.Sprintf("%064x", i)})
	}

	// 64 of these rows encode to more than the byte limit, so the byte limit cuts first.
	if got := len(pushedBody(t, commits[:runapi.MaxPushedCommits])); got <= runapi.MaxPushedCommitsBytes {
		t.Fatalf("64 rows encode to %d bytes, want more than %d", got, runapi.MaxPushedCommitsBytes)
	}

	calls := runapi.SplitPushedCommits(commits)

	if rowLimitCalls := (len(commits) + runapi.MaxPushedCommits - 1) / runapi.MaxPushedCommits; len(calls) <= rowLimitCalls {
		t.Errorf("%d calls, want more than the %d that the row limit gives", len(calls), rowLimitCalls)
	}

	var joined []runapi.PushedCommit

	for i, call := range calls {
		size := len(pushedBody(t, call))
		if len(call) == 0 || len(call) > runapi.MaxPushedCommits || size > runapi.MaxPushedCommitsBytes {
			t.Errorf("call %d has %d repositories and %d bytes", i, len(call), size)
		}

		// Each call but the last is the longest that fits: the next row would break a limit.
		if i < len(calls)-1 && len(call) < runapi.MaxPushedCommits {
			next := slices.Concat(call, calls[i+1][:1])
			if got := len(pushedBody(t, next)); got <= runapi.MaxPushedCommitsBytes {
				t.Errorf("call %d has %d repositories and %d bytes, and the next row fits (%d bytes)", i, len(call), size, got)
			}
		}

		joined = append(joined, call...)
	}

	if !reflect.DeepEqual(joined, commits) {
		t.Errorf("the calls have %d repositories in another order than the %d given", len(joined), len(commits))
	}

	if got := runapi.SplitPushedCommits(nil); got != nil {
		t.Errorf("no commits are the calls %v", got)
	}

	commit := strings.Repeat("a", 64)
	huge := runapi.PushedCommit{System: strings.Repeat("x", 70000), Path: "p", Commit: commit}
	if got := runapi.SplitPushedCommits([]runapi.PushedCommit{commits[0], huge, commits[1]}); len(got) != 3 {
		t.Errorf("a repository over the limit alone gives %d calls, want 3", len(got))
	}
}

// TestSplitPushedCommitsCountsTheCommits has places with 20 commits of the longest subjects,
// which take several calls, and a place alone, which fits in one.
func TestSplitPushedCommitsCountsTheCommits(t *testing.T) {
	id := strings.Repeat("a", 64)
	lines := make([]runapi.CommitLine, runapi.MaxCommitLines)
	for i := range lines {
		lines[i] = runapi.CommitLine{Commit: id, Subject: strings.Repeat("😀", runapi.MaxCommitSubject), Time: "2026-12-28T16:40:55Z"}
	}
	place := runapi.PushedCommit{System: "s", Path: "p", Collection: "c", WritePath: "w", Commit: id, Commits: lines}
	calls := runapi.SplitPushedCommits(slices.Repeat([]runapi.PushedCommit{place}, 7))
	n := 0
	for _, call := range calls {
		if size := len(pushedBody(t, call)); size > runapi.MaxPushedCommitsBytes {
			t.Errorf("a call has %d bytes, want at most %d", size, runapi.MaxPushedCommitsBytes)
		}
		n += len(call)
	}
	if n != 7 || len(calls) != 3 {
		t.Errorf("%d calls have %d places, want 3 calls with 7", len(calls), n)
	}
}

func TestSplitPushedCommitsKeepsABodyOfExactlyTheLimitInOneCall(t *testing.T) {
	commit := strings.Repeat("a", 64)
	first := runapi.PushedCommit{System: "s", Path: "p", Commit: commit}

	// The second row's system is padded with plain bytes until the body has the limit's size.
	withPadding := func(n int) []runapi.PushedCommit {
		return []runapi.PushedCommit{first, {System: strings.Repeat("x", n), Path: "p", Commit: commit}}
	}

	padding := runapi.MaxPushedCommitsBytes - len(pushedBody(t, withPadding(0)))

	exact := withPadding(padding)
	if got := len(pushedBody(t, exact)); got != runapi.MaxPushedCommitsBytes {
		t.Fatalf("the list encodes to %d bytes, want %d", got, runapi.MaxPushedCommitsBytes)
	}

	if got := runapi.SplitPushedCommits(exact); len(got) != 1 || len(got[0]) != 2 {
		t.Errorf("a body of %d bytes gives %d calls, want 1 call of 2 repositories", runapi.MaxPushedCommitsBytes, len(got))
	}

	over := withPadding(padding + 1)
	if got := len(pushedBody(t, over)); got != runapi.MaxPushedCommitsBytes+1 {
		t.Fatalf("the list encodes to %d bytes, want %d", got, runapi.MaxPushedCommitsBytes+1)
	}

	if got := runapi.SplitPushedCommits(over); len(got) != 2 || len(got[0]) != 1 || len(got[1]) != 1 {
		t.Errorf("a body of %d bytes gives %d calls, want 2 calls of 1 repository", runapi.MaxPushedCommitsBytes+1, len(got))
	}
}

// isCall reports whether err is a [runapi.CallError].
func isCall(err error) bool { return errors.As(err, new(*runapi.CallError)) }

// TestASentRequestThatFailsIsACallError is every failure of a request that the client sent: an
// error status, a gateway it cannot reach, a response it cannot read, and the bytes of a
// download that differ from the index. Each is a CallError, with the text of its cause.
func TestASentRequestThatFailsIsACallError(t *testing.T) {
	server := httptest.NewServer(http.NotFoundHandler())
	gone, err := runapi.New(server.URL+"/v1/runs/run-1", http.DefaultClient)
	server.Close()
	if err != nil {
		t.Fatal(err)
	}
	content := []byte("the bytes")
	for name, call := range map[string]func() error{
		"error status": func() error {
			_, err := serve(t, respond(http.StatusInternalServerError, `{"error":"unavailable"}`)).Artifacts(context.Background())
			return err
		},
		"no response": func() error { _, err := gone.WorkItem(context.Background()); return err },
		"no JSON": func() error {
			_, err := serve(t, respond(http.StatusOK, `<html>`)).WorkItem(context.Background())
			return err
		},
		"post answered 422": func() error {
			_, err := serve(t, respond(http.StatusUnprocessableEntity, `{"error":"unknown_type"}`)).
				PushArtifact(context.Background(), runapi.Push{Type: "demo-video"})
			return err
		},
		"download status": func() error {
			return serve(t, respond(http.StatusNotFound, `{"error":"not_found"}`)).
				Download(context.Background(), "av_1", file("a", nil), io.Discard)
		},
		"download bytes": func() error {
			client := serve(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(content) })
			entry := runapi.File{Filename: "a", Size: int64(len(content)), SHA256: strings.Repeat("0", 64)}
			return client.Download(context.Background(), "av_1", entry, io.Discard)
		},
	} {
		t.Run(name, func(t *testing.T) {
			err := call()
			if !isCall(err) {
				t.Fatalf("err = %v (%T), want a CallError", err, err)
			}
			var called *runapi.CallError
			errors.As(err, &called)
			if called.Error() != errors.Unwrap(called).Error() {
				t.Errorf("the CallError says %q, its cause %q", called, errors.Unwrap(called))
			}
		})
	}
}

// TestARequestNeverSentIsNoCallError is a failure before or apart from the request: a path that
// cannot be one, a version or a verdict over its limit, and a download whose write fails. None
// is a CallError.
func TestARequestNeverSentIsNoCallError(t *testing.T) {
	content := []byte("the bytes")
	sends := func(t *testing.T) *runapi.Client {
		return serve(t, func(_ http.ResponseWriter, r *http.Request) { t.Errorf("request sent: %s", r.RequestURI) })
	}
	for name, call := range map[string]func(t *testing.T) error{
		"no path segment": func(t *testing.T) error {
			return sends(t).Download(context.Background(), "..", runapi.File{Filename: "a"}, io.Discard)
		},
		"version over the limit": func(t *testing.T) error {
			_, err := sends(t).PushArtifact(context.Background(), runapi.Push{
				Type:  "demo-video",
				Files: []runapi.PushFile{{Filename: "a.mp4", Content: make([]byte, runapi.MaxBody/4*3+3)}},
			})
			return err
		},
		"verdict over the limit": func(t *testing.T) error {
			_, err := sends(t).PushVerdict(context.Background(), runapi.VerdictEscalate, verdictOfBytes(t, 64<<10+1), nil, nil)
			return err
		},
		"failed write": func(t *testing.T) error {
			client := serve(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(content) })
			return client.Download(context.Background(), "av_1", file("a", content), failingWriter{})
		},
	} {
		t.Run(name, func(t *testing.T) {
			if err := call(t); err == nil || isCall(err) {
				t.Errorf("err = %v (%T), want an error that is no CallError", err, err)
			}
		})
	}
}

// TestAnErrorOfTheRunAPIShowsItsHiddenCharacters is an error status whose message,
// findings, names and code have hidden characters, such as U+202E and U+E0041 written
// as JSON escapes: each line of the error has them written as <U+XXXX>, and the code
// stays as the run API sent it. The type of an error has them written the same way.
func TestAnErrorOfTheRunAPIShowsItsHiddenCharacters(t *testing.T) {
	for _, c := range []struct{ name, body, want string }{
		{
			"message and findings",
			`{"error":"push_check_failed","message":"Fix each finding below.‮","findings":["spec.md: no Goal󠁁"]}`,
			"Fix each finding below.<U+202E>\nspec.md: no Goal<U+E0041>",
		},
		{
			"names", `{"error":"invalid_request","names":["files[0].‮filename"]}`,
			"Fix files[0].<U+202E>filename in the request. GET /work-item returned 422 invalid_request.",
		},
		{
			"code", `{"error":"refused‮"}`,
			"Check the logs of the run's gateway. GET /work-item returned 422 refused<U+202E>.",
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			_, err := serve(t, respond(http.StatusUnprocessableEntity, c.body)).WorkItem(context.Background())
			if err == nil || err.Error() != c.want {
				t.Errorf("err = %q, want %q", err, c.want)
			}
		})
	}
	_, err := serve(t, respond(http.StatusUnprocessableEntity, `{"error":"refused‮"}`)).WorkItem(context.Background())
	if !runapi.HasCode(err, "refused‮") {
		t.Errorf("err = %v, want the code as sent", err)
	}

	var apiError *runapi.Error
	_, err = serve(t, respond(http.StatusUnprocessableEntity, `{"error":"too_many_files","type":"spec\u202e"}`)).WorkItem(context.Background())
	if !errors.As(err, &apiError) || apiError.Type != "spec<U+202E>" {
		t.Errorf("err = %v, want the type spec<U+202E>", err)
	}
}

// TestADownloadErrorShowsTheHiddenCharactersOfTheFileName is a download of a file whose
// name has U+202E, and whose bytes fail the check against the index: the error has the
// name with U+202E written as <U+202E>. So has the error of a file whose SHA-256 in the
// index has U+202E.
func TestADownloadErrorShowsTheHiddenCharactersOfTheFileName(t *testing.T) {
	content := []byte("the bytes")
	entry := runapi.File{Filename: "notes‮txt.exe", Size: 90, SHA256: file("a", content).SHA256}
	client := serve(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(content) })

	err := client.Download(context.Background(), "av_1", entry, io.Discard)
	if err == nil || !strings.HasPrefix(err.Error(), "Pull notes<U+202E>txt.exe again.") || strings.ContainsRune(err.Error(), '‮') {
		t.Errorf("err = %q", err)
	}

	err = client.Download(context.Background(), "av_1", file("notes‮txt.exe", content), failingWriter{})
	if err == nil || !strings.HasPrefix(err.Error(), "Check where notes<U+202E>txt.exe is written, then pull it again.") {
		t.Errorf("err = %q", err)
	}

	entry = runapi.File{Filename: "notes.txt", Size: int64(len(content)), SHA256: "ab\u202ecd"}
	err = client.Download(context.Background(), "av_1", entry, io.Discard)
	if err == nil || !strings.HasSuffix(err.Error(), ", and the index lists ab<U+202E>cd.") {
		t.Errorf("err = %q", err)
	}
}
