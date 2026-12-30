package cmd_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/qoryai/forager/accesskey"

	"github.com/qoryai/qory/cmd"
	"github.com/qoryai/qory/internal/apiarydir"
	"github.com/qoryai/qory/internal/foragerdir"
)

// diagnosticsRunID is the run of the diagnostics fixture.
const diagnosticsRunID = "rn_0123456789abcdef"

// diagnosticsNotARunID is the first line of the error for a value that is not a run id.
const diagnosticsNotARunID = "Use the run's id, rn_ and 16 characters: this command takes only that id."

// diagnosticsFixture is the path of a diagnostics document of the diagnostics
// contract's fixtures, resolved before any test changes the working directory. It is
// read only by the tests that use it: this binary also runs as qory in other
// directories, where testdata is not.
var diagnosticsFixture, _ = filepath.Abs(filepath.Join("testdata", "diagnostics.json"))

// diagnosticsKeyID is the id of the diagnostics key the tests store.
const diagnosticsKeyID = "ak_0123456789abcdef"

// diagnosticsServer stands in for Qory Apiary's diagnostics route and its run list: it
// verifies each request's signature under the diagnostics key with its timestamp, and
// responds with the status and body it is set to, signed under its signing key unless
// unsigned is set. A request that does not verify gets an unsigned 401, as Qory Apiary
// does.
type diagnosticsServer struct {
	*httptest.Server
	signer   *accesskey.Key
	client   *accesskey.Key
	mu       sync.Mutex
	status   int
	body     []byte
	unsigned bool
	// requests counts the requests that verified, and headers keeps the last one's.
	requests int
	headers  http.Header
	// received counts every request that reached the server, path keeps the last
	// one's path as sent, and query its query.
	received int
	path     string
	query    string
	// pages has the response to a verified request by its query, in place of status and
	// body, and queries keeps the query of each verified request.
	pages   map[string]diagnosticsPage
	queries []string
}

// diagnosticsPage is one response of the diagnostics server: a status and a body, signed
// unless unsigned is set. With drop, the server closes the connection instead.
type diagnosticsPage struct {
	status   int
	body     string
	unsigned bool
	drop     bool
}

func newDiagnosticsServer(t *testing.T, client *accesskey.Key) *diagnosticsServer {
	t.Helper()
	body, err := os.ReadFile(diagnosticsFixture)
	if err != nil {
		t.Fatal(err)
	}
	s := &diagnosticsServer{signer: newKey(t), client: client, status: http.StatusOK, body: body}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.received++
		s.path = r.URL.EscapedPath()
		s.query = r.URL.RawQuery
		sig := r.Header.Get(accesskey.HeaderSignature)
		req := accesskey.Request{
			AccessKeyID: r.Header.Get(accesskey.HeaderAccessKeyID),
			InstanceID:  r.Header.Get(accesskey.HeaderInstanceID),
			Method:      r.Method,
			Target:      r.URL.RequestURI(),
			Timestamp:   r.Header.Get(accesskey.HeaderTimestamp),
		}
		if r.Method != http.MethodGet || req.AccessKeyID != diagnosticsKeyID || req.Timestamp == "" ||
			r.Header.Get("X-Qory-Contract-Version") != "1" || !s.client.PublicKey().VerifyRequest(req, sig) {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if r.URL.Path != "/v1/runs/"+diagnosticsRunID+"/diagnostics" && r.URL.Path != "/v1/runs" {
			s.respond(w, sig, http.StatusNotFound, []byte(`{"error":"not_found"}`))
			return
		}
		s.requests++
		s.headers = r.Header.Clone()
		s.queries = append(s.queries, r.URL.RawQuery)
		if page, ok := s.pages[r.URL.RawQuery]; ok {
			if page.drop {
				panic(http.ErrAbortHandler)
			}
			s.unsigned = page.unsigned
			s.respond(w, sig, page.status, []byte(page.body))
			return
		}
		s.respond(w, sig, s.status, s.body)
	}))
	t.Cleanup(s.Close)
	return s
}

// respond writes status and body, signed for the request of signature sig unless the
// server is set to respond unsigned or the status is 401.
func (s *diagnosticsServer) respond(w http.ResponseWriter, sig string, status int, body []byte) {
	if !s.unsigned && status != http.StatusUnauthorized {
		w.Header().Set(accesskey.HeaderSignature, s.signer.SignAnswer(accesskey.Answer{Status: status, RequestSignature: sig, Body: body}))
	}
	w.WriteHeader(status)
	w.Write(body)
}

// set sets the server's next status and body, and whether it signs them.
func (s *diagnosticsServer) set(status int, body []byte, unsigned bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.status, s.body, s.unsigned = status, body, unsigned
}

// pin is the server's key as apiary.json lists it.
func (s *diagnosticsServer) pin() json.RawMessage {
	return json.RawMessage(`[{"alg":"ed25519","public_key":"` + s.signer.PublicKey().String() + `"}]`)
}

// storeDiagnosticsKey writes key as the diagnostics key for the server at serverURL with
// the pin pin, under the configuration directory emptyDir set, and returns the server's
// directory.
func storeDiagnosticsKey(t *testing.T, serverURL string, pin json.RawMessage, key *accesskey.Key) string {
	t.Helper()
	root, err := apiarydir.Root()
	if err != nil {
		t.Fatal(err)
	}
	if err := apiarydir.Write(root, apiarydir.KindDiagnostics, apiarydir.Settings{Server: serverURL, AccessKeyID: diagnosticsKeyID, ApiaryPublicKey: pin}, key); err != nil {
		t.Fatal(err)
	}
	host, err := apiarydir.HostName(serverURL)
	if err != nil {
		t.Fatal(err)
	}
	return filepath.Join(root, host)
}

// diagnoseKeyed starts a diagnostics server and stores a diagnostics key for it, in the
// environment emptyDir sets.
func diagnoseKeyed(t *testing.T) (*diagnosticsServer, string) {
	t.Helper()
	emptyDir(t)
	key := newKey(t)
	s := newDiagnosticsServer(t, key)
	dir := storeDiagnosticsKey(t, s.URL, s.pin(), key)
	return s, dir
}

func TestApiaryDiagnosePrintsTheVerifiedDocumentAlone(t *testing.T) {
	s, _ := diagnoseKeyed(t)
	out, errOut, err := runApart(t, "apiary", "run", "diagnose", diagnosticsRunID)
	if err != nil {
		t.Fatalf("diagnose: %v\n%s", err, errOut)
	}
	if out != string(s.body) {
		t.Errorf("stdout is not the document as sent:\n%s", out)
	}
	if errOut != "" {
		t.Errorf("stderr is not empty:\n%s", errOut)
	}
	h := s.headers
	if h.Get(accesskey.HeaderInstanceID) == "" || h.Get(accesskey.HeaderInstanceName) == "" {
		t.Errorf("the request lacks the instance id or name: %v", h)
	}
	if h.Get("Cookie") != "" || h.Get("Content-Length") != "" {
		t.Errorf("the request has a cookie or a body: %v", h)
	}
}

func TestApiaryDiagnoseEndsTheDocumentWithALineEnding(t *testing.T) {
	s, _ := diagnoseKeyed(t)
	s.set(http.StatusOK, []byte(`{"version":1}`), false)
	out, _, err := runApart(t, "apiary", "run", "diagnose", diagnosticsRunID)
	if err != nil {
		t.Fatal(err)
	}
	if out != `{"version":1}`+"\n" {
		t.Errorf("stdout %q", out)
	}
}

// TestApiaryDiagnoseSendsTheRunIDAlone is a run id after a run number on the same server:
// only the run id reaches the server, as typed on the path, and qory prints the document.
func TestApiaryDiagnoseSendsTheRunIDAlone(t *testing.T) {
	s, _ := diagnoseKeyed(t)
	if _, _, err := runApart(t, "apiary", "run", "diagnose", "18342"); err == nil {
		t.Fatal("diagnose of a run number succeeded")
	}
	out, errOut, err := runApart(t, "apiary", "run", "diagnose", diagnosticsRunID)
	if err != nil {
		t.Fatalf("diagnose: %v\n%s", err, errOut)
	}
	if want := "/v1/runs/" + diagnosticsRunID + "/diagnostics"; s.path != want {
		t.Errorf("path %q, want %q", s.path, want)
	}
	if out != string(s.body) || s.requests != 1 || s.received != 1 {
		t.Errorf("%d requests, %d verified, stdout:\n%s", s.received, s.requests, out)
	}
}

// diagnoseLongRun is a first document that leaves out the events 1 to 5, with bytes that a
// decode and encode would change. longRunEvents are its events as sent.
const (
	diagnoseLongRun = "{ \"version\":1,\"run\":{\"events\":[{\"sequence\":1}],\"events_omitted\":9},\n\"events\" : [ " +
		longRunEvents + " ] ,\t\"events_omitted\" : 5, \"log\":{\"text\":\"<\\u003c\\/ \"},\"later\":1.0 }\n"
	longRunEvents = `{"sequence":6,"data":{"b":1.0,"a":"<\u003c"}}, {"sequence" : 7}`
)

func TestApiaryDiagnoseJoinsThePagesOfALongRun(t *testing.T) {
	s, _ := diagnoseKeyed(t)
	s.set(http.StatusOK, []byte(diagnoseLongRun), false)
	const (
		four  = `{ "sequence":4, "data":{"z":1e2,"a":"\u00e9\/&"} }`
		five  = `{"data":{"sequence":1,"n":12345678901234567890},"sequence":5}`
		one   = `{"sequence":1,"Sequence":9}`
		three = `{"sequence":3}`
	)
	s.pages = map[string]diagnosticsPage{
		"events_before=6": {status: http.StatusOK, body: `{"version":1,"events":[` + four + " ,\n" + five + `],"events_omitted":2}`},
		// The count comes first, and the run has no event 2.
		"events_before=4": {status: http.StatusOK, body: `{"events_omitted":0,"events":[` + one + `,` + three + `],"version":1}`},
	}
	out, errOut, err := runApart(t, "apiary", "run", "diagnose", diagnosticsRunID)
	if err != nil {
		t.Fatalf("diagnose: %v\n%s", err, errOut)
	}
	want := strings.Replace(diagnoseLongRun, "[ "+longRunEvents, "["+one+","+three+","+four+","+five+", "+longRunEvents, 1)
	want = strings.Replace(want, `"events_omitted" : 5`, `"events_omitted" : 0`, 1)
	if out != want {
		t.Errorf("stdout:\n%s\nwant:\n%s", out, want)
	}
	if got := strings.Join(s.queries, " "); got != " events_before=6 events_before=4" {
		t.Errorf("queries %q", got)
	}
	if errOut != "" {
		t.Errorf("stderr is not empty:\n%s", errOut)
	}
}

// TestApiaryDiagnoseJoinsAfterTheCount is a first document with events_omitted before
// events.
func TestApiaryDiagnoseJoinsAfterTheCount(t *testing.T) {
	s, _ := diagnoseKeyed(t)
	s.set(http.StatusOK, []byte(`{"events_omitted":10,"events":[{"sequence":11}],"version":1}`), false)
	s.pages = map[string]diagnosticsPage{
		"events_before=11": {status: http.StatusOK, body: `{"version":1,"events":[{"sequence":10}],"events_omitted":9}`},
		// The retention removed the other events: the page is empty.
		"events_before=10": {status: http.StatusOK, body: `{"version":1,"events":[],"events_omitted":0}`},
	}
	out, _, err := runApart(t, "apiary", "run", "diagnose", diagnosticsRunID)
	if err != nil {
		t.Fatal(err)
	}
	if want := `{"events_omitted":9,"events":[{"sequence":10},{"sequence":11}],"version":1}` + "\n"; out != want {
		t.Errorf("stdout %q, want %q", out, want)
	}
}

// TestApiaryDiagnoseOfAServerWithoutPages is a server that ignores events_before and
// returns the whole document again: qory prints it once, as it came.
func TestApiaryDiagnoseOfAServerWithoutPages(t *testing.T) {
	s, _ := diagnoseKeyed(t)
	s.set(http.StatusOK, []byte(diagnoseLongRun), false)
	out, errOut, err := runApart(t, "apiary", "run", "diagnose", diagnosticsRunID)
	if err != nil {
		t.Fatalf("diagnose: %v\n%s", err, errOut)
	}
	if out != diagnoseLongRun || s.requests != 2 {
		t.Errorf("%d requests, stdout:\n%s", s.requests, out)
	}
	// The second document has one earlier event more: only that one is added.
	s.pages = map[string]diagnosticsPage{
		"events_before=6": {status: http.StatusOK, body: `{"events":[{"sequence":5},` + longRunEvents + `],"events_omitted":4}`},
	}
	out, _, err = runApart(t, "apiary", "run", "diagnose", diagnosticsRunID)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(out, `{"sequence":5}`) != 1 || strings.Count(out, longRunEvents) != 1 {
		t.Errorf("an event is not there once:\n%s", out)
	}
	wantIn(t, out, `"events_omitted" : 4`)
}

// TestApiaryDiagnoseWithoutEventsToStartFrom is a first document without an event whose
// sequence a page could start before, or with nothing left out: qory sends one request and
// prints the document as it came.
func TestApiaryDiagnoseWithoutEventsToStartFrom(t *testing.T) {
	s, _ := diagnoseKeyed(t)
	for _, doc := range []string{
		`{"version":1,"events":[ ],"events_omitted":12}` + "\n",
		`{"version":1,"events":[{"sequence":1} ],"events_omitted":0}` + "\n",
		`{"version":1,"events":[{"sequence":3}]}` + "\n",
	} {
		s.requests = 0
		s.set(http.StatusOK, []byte(doc), false)
		out, _, err := runApart(t, "apiary", "run", "diagnose", diagnosticsRunID)
		if err != nil {
			t.Fatal(err)
		}
		if out != doc || s.requests != 1 {
			t.Errorf("%d requests, stdout %q, want %q", s.requests, out, doc)
		}
	}
}

// TestApiaryDiagnosePrintsNothingWhenALaterPageFails is an error on the second page, after
// a page that came: the command fails with the error of that cause and prints no document.
func TestApiaryDiagnosePrintsNothingWhenALaterPageFails(t *testing.T) {
	s, _ := diagnoseKeyed(t)
	s.set(http.StatusOK, []byte(diagnoseLongRun), false)
	page := `{"version":1,"events":[{"sequence":5}],"events_omitted":4}`
	for name, c := range map[string]struct {
		page diagnosticsPage
		want string
	}{
		"network":       {diagnosticsPage{drop: true}, "Check that " + s.URL + " is reachable: "},
		"refusal":       {diagnosticsPage{status: http.StatusBadRequest, body: `{"error":"invalid_request","parameter":"events_before"}`}, "the request was not accepted: invalid_request (400)."},
		"unsigned":      {diagnosticsPage{status: http.StatusOK, body: page, unsigned: true}, "is not signed with the pinned server key, so qory printed nothing"},
		"not a page":    {diagnosticsPage{status: http.StatusOK, body: `{"version":1}`}, "the response does not follow events.schema.json, so qory printed nothing."},
		"over the size": {diagnosticsPage{status: http.StatusOK, body: page + strings.Repeat(" ", 8<<20)}, "larger than 8 MiB"},
	} {
		t.Run(name, func(t *testing.T) {
			s.set(http.StatusOK, []byte(diagnoseLongRun), false)
			s.pages = map[string]diagnosticsPage{"events_before=6": {status: http.StatusOK, body: page}, "events_before=5": c.page}
			out, _, err := runApart(t, "apiary", "run", "diagnose", diagnosticsRunID)
			if err == nil || out != "" || cmd.ExitCode(err) != 1 {
				t.Fatalf("err %v, exit %d, stdout %q", err, cmd.ExitCode(err), out)
			}
			wantIn(t, firstLine(err.Error()), c.want)
		})
	}
}

func TestApiaryDiagnoseNotFound(t *testing.T) {
	const run = "rn_1123456789abcdef"
	s, _ := diagnoseKeyed(t)
	out, _, err := runApart(t, "apiary", "run", "diagnose", run)
	if err == nil {
		t.Fatalf("diagnose of a run the server does not have, %s, succeeded", run)
	}
	if want := "Check the run id: " + hostOf(t) + " has no run " + run + " (not_found)."; firstLine(err.Error()) != want {
		t.Errorf("first line %q, want %q", firstLine(err.Error()), want)
	}
	if out != "" || cmd.ExitCode(err) != 1 {
		t.Errorf("%s: stdout %q, exit %d", run, out, cmd.ExitCode(err))
	}
	if want := "/v1/runs/" + run + "/diagnostics"; s.received != 1 || s.path != want {
		t.Errorf("%s: %d requests, path %q, want one to %q", run, s.received, s.path, want)
	}
}

func TestApiaryDiagnoseUnauthorized(t *testing.T) {
	emptyDir(t)
	// The server verifies under another key: the stored one gets the unsigned 401.
	s := newDiagnosticsServer(t, newKey(t))
	dir := storeDiagnosticsKey(t, s.URL, s.pin(), newKey(t))
	out, _, err := runApart(t, "apiary", "run", "diagnose", diagnosticsRunID)
	if err == nil {
		t.Fatal("diagnose with a key the server does not accept succeeded")
	}
	want := "Remove access-key-secret and apiary.json from " + dir + ", then run `qory apiary enrol " + s.URL + " <code>` again: " + hostOf(t) + " did not accept the diagnostics key " + diagnosticsKeyID + " (401)."
	if firstLine(err.Error()) != want {
		t.Errorf("first line %q, want %q", firstLine(err.Error()), want)
	}
	if out != "" {
		t.Errorf("stdout %q", out)
	}
}

func TestApiaryDiagnoseSignedRefusalOfAnotherCode(t *testing.T) {
	s, _ := diagnoseKeyed(t)
	s.set(http.StatusConflict, []byte(`{"error":"acme_conflict"}`), false)
	_, _, err := runApart(t, "apiary", "run", "diagnose", diagnosticsRunID)
	if err == nil {
		t.Fatal("diagnose of a refused request succeeded")
	}
	if want := "Check the run with the instance admin of " + hostOf(t) + ": the request was not accepted: acme_conflict (409)."; firstLine(err.Error()) != want {
		t.Errorf("first line %q, want %q", firstLine(err.Error()), want)
	}
}

func TestApiaryDiagnoseSignedRefusal(t *testing.T) {
	s, _ := diagnoseKeyed(t)
	s.set(http.StatusBadRequest, []byte(`{"error":"unsupported_contract_version"}`), false)
	_, _, err := runApart(t, "apiary", "run", "diagnose", diagnosticsRunID)
	if err == nil {
		t.Fatal("diagnose of a refused request succeeded")
	}
	if want := "Update qory to a release that works with " + hostOf(t) + ": the request was not accepted: unsupported_contract_version (400)."; firstLine(err.Error()) != want {
		t.Errorf("first line %q, want %q", firstLine(err.Error()), want)
	}
}

func TestApiaryDiagnoseUnsignedPrintsNothing(t *testing.T) {
	s, _ := diagnoseKeyed(t)
	s.set(http.StatusOK, s.body, true)
	out, _, err := runApart(t, "apiary", "run", "diagnose", diagnosticsRunID)
	if err == nil {
		t.Fatal("diagnose of an unsigned 200 succeeded")
	}
	if out != "" {
		t.Errorf("an unsigned document reached stdout:\n%s", out)
	}
	wantIn(t, firstLine(err.Error()), "is not signed with the pinned server key, so qory printed nothing")
}

func TestApiaryDiagnoseSignedUnderAnotherKeyPrintsNothing(t *testing.T) {
	s, _ := diagnoseKeyed(t)
	s.mu.Lock()
	s.signer = newKey(t)
	s.mu.Unlock()
	out, _, err := runApart(t, "apiary", "run", "diagnose", diagnosticsRunID)
	if err == nil || out != "" {
		t.Fatalf("diagnose of a document signed under another key: err %v, stdout %q", err, out)
	}
	wantIn(t, firstLine(err.Error()), "is not signed with the pinned server key")
}

func TestApiaryDiagnoseStopsAtADocumentOverTheLimit(t *testing.T) {
	s, _ := diagnoseKeyed(t)
	big := append([]byte(`{"version":1,"pad":"`), bytes.Repeat([]byte("a"), 8<<20)...)
	big = append(big, []byte(`"}`)...)
	s.set(http.StatusOK, big, false)
	out, _, err := runApart(t, "apiary", "run", "diagnose", diagnosticsRunID)
	if err == nil || out != "" {
		t.Fatalf("diagnose of a document over 8 MiB: err %v, stdout %d bytes", err, len(out))
	}
	wantIn(t, firstLine(err.Error()), "larger than 8 MiB")
	// Over the most qory reads, the body is not verified at all.
	s.set(http.StatusOK, append(big, bytes.Repeat([]byte(" "), 64<<10)...), false)
	out, _, err = runApart(t, "apiary", "run", "diagnose", diagnosticsRunID)
	if err == nil || out != "" {
		t.Fatalf("diagnose of a body over the read limit: err %v, stdout %d bytes", err, len(out))
	}
	wantIn(t, firstLine(err.Error()), "is not signed with the pinned server key")
}

// TestApiaryDiagnoseStopsAtARunNumber is a run number, the smallest and the largest that
// Qory Apiary stores among them: qory stops before any request, with the fix and the cause
// on a first line under 100 characters and the value after it.
func TestApiaryDiagnoseStopsAtARunNumber(t *testing.T) {
	s, _ := diagnoseKeyed(t)
	for _, run := range []string{"1", "18342", "9223372036854775807"} {
		out, _, err := runApart(t, "apiary", "run", "diagnose", run)
		if err == nil {
			t.Fatalf("diagnose %q succeeded", run)
		}
		if cmd.ExitCode(err) != cmd.ExitInput || out != "" {
			t.Errorf("diagnose %q: exit %d, stdout %q", run, cmd.ExitCode(err), out)
		}
		if got := firstLine(err.Error()); got != diagnosticsNotARunID || len(got) >= 100 {
			t.Errorf("first line %q, want %q, under 100 characters", got, diagnosticsNotARunID)
		}
		wantIn(t, err.Error(), "\nYou passed \""+run+"\".")
	}
	if s.received != 0 {
		t.Errorf("a run number reached the server %d times", s.received)
	}
}

// TestApiaryDiagnoseStopsAtABadRun is a value that is neither a run id nor a run number:
// qory stops before any request. A value of any length leaves the first line as it is.
func TestApiaryDiagnoseStopsAtABadRun(t *testing.T) {
	s, _ := diagnoseKeyed(t)
	for _, run := range []string{
		"rn_0123456789abcdeF", "rn_0123456789abcdei", "rn_0123", "wi_0123456789abcdef", "rn_0123456789abcdef0",
		"RN_0123456789abcdef", " rn_0123456789abcdef", "rn_0123456789abcdef\n", strings.Repeat("x", 200),
		"018342", "0", "9223372036854775808", "99999999999999999999", "#5", "Run 5", "-5", "+5", "5 ", "",
		"１８３４２", "5\n",
	} {
		// -- lets a value that starts with a dash reach the command as its argument.
		out, _, err := runApart(t, "apiary", "run", "diagnose", "--", run)
		if err == nil {
			t.Fatalf("diagnose %q succeeded", run)
		}
		if cmd.ExitCode(err) != cmd.ExitInput || out != "" {
			t.Errorf("diagnose %q: exit %d, stdout %q", run, cmd.ExitCode(err), out)
		}
		if got := firstLine(err.Error()); got != diagnosticsNotARunID {
			t.Errorf("diagnose %q: first line %q, want %q", run, got, diagnosticsNotARunID)
		}
	}
	if s.received != 0 {
		t.Errorf("a bad run reached the server %d times", s.received)
	}
}

// TestApiaryDiagnoseSendsEveryLetterOfARunID is a run id of the letters after f in the
// alphabet of run ids: the id reaches the server, which has no such run.
func TestApiaryDiagnoseSendsEveryLetterOfARunID(t *testing.T) {
	const run = "rn_ghjkmnpqrstvwxyz"
	s, _ := diagnoseKeyed(t)
	_, _, err := runApart(t, "apiary", "run", "diagnose", run)
	if err == nil {
		t.Fatalf("diagnose of a run the server does not have, %s, succeeded", run)
	}
	if want := "/v1/runs/" + run + "/diagnostics"; s.received != 1 || s.path != want {
		t.Errorf("%d requests, path %q, want one to %q: %v", s.received, s.path, want, err)
	}
}

// TestApiaryDiagnoseStopsAtARunNumberWithoutAKey is a run number on a computer with no
// diagnostics key: the error is about the run id, so the check runs before the key is read.
func TestApiaryDiagnoseStopsAtARunNumberWithoutAKey(t *testing.T) {
	emptyDir(t)
	_, _, err := runApart(t, "apiary", "run", "diagnose", "18342")
	if err == nil {
		t.Fatal("diagnose of a run number succeeded")
	}
	if got := firstLine(err.Error()); got != diagnosticsNotARunID {
		t.Errorf("first line %q, want %q", got, diagnosticsNotARunID)
	}
	if cmd.ExitCode(err) != cmd.ExitInput {
		t.Errorf("exit %d", cmd.ExitCode(err))
	}
}

// TestApiaryDiagnoseHidesASecretInTheValue is an access key secret passed as the run: the
// error has a phrase in place of the value, and no output contains the secret.
func TestApiaryDiagnoseHidesASecretInTheValue(t *testing.T) {
	const run = "qak_AQIDBAUGBwgJCgsMDQ4PEBESExQVFhcYGRobHB0eHyA"
	s, _ := diagnoseKeyed(t)
	out, errOut, err := runApart(t, "apiary", "run", "diagnose", run)
	if err == nil {
		t.Fatal("diagnose of a secret succeeded")
	}
	if got := firstLine(err.Error()); got != diagnosticsNotARunID {
		t.Errorf("first line %q, want %q", got, diagnosticsNotARunID)
	}
	wantIn(t, err.Error(), "\nYou passed (a value that contains an access key secret).")
	if all := strings.ToLower(out + errOut + err.Error()); strings.Contains(all, "qak_") {
		t.Errorf("the output contains the secret: %s", all)
	}
	if s.received != 0 {
		t.Errorf("the secret reached the server %d times", s.received)
	}
}

func TestApiaryDiagnoseTakesOneRun(t *testing.T) {
	s, _ := diagnoseKeyed(t)
	for _, args := range [][]string{{}, {diagnosticsRunID, diagnosticsRunID}} {
		_, _, err := runApart(t, append([]string{"apiary", "run", "diagnose"}, args...)...)
		if want := "Pass one run id, such as rn_0123456789abcdef: qory apiary run diagnose takes one run."; err == nil || firstLine(err.Error()) != want {
			t.Errorf("diagnose %q: %v, want %q", args, err, want)
		}
		if cmd.ExitCode(err) != cmd.ExitInput {
			t.Errorf("diagnose %q: exit %d", args, cmd.ExitCode(err))
		}
	}
	if s.received != 0 {
		t.Errorf("the server got %d requests", s.received)
	}
}

func TestApiaryDiagnoseWithoutAKey(t *testing.T) {
	emptyDir(t)
	root, _ := apiarydir.Root()
	_, _, err := runApart(t, "apiary", "run", "diagnose", diagnosticsRunID)
	if err == nil {
		t.Fatal("diagnose without a key succeeded")
	}
	if want := "Run `qory apiary enrol <server> <code>` first: no diagnostics key in " + root + "."; firstLine(err.Error()) != want {
		t.Errorf("first line %q, want %q", firstLine(err.Error()), want)
	}
	if cmd.ExitCode(err) != cmd.ExitInput {
		t.Errorf("exit %d", cmd.ExitCode(err))
	}
}

func TestApiaryDiagnoseWithSeveralKeys(t *testing.T) {
	s, dir := diagnoseKeyed(t)
	other := newKey(t)
	storeDiagnosticsKey(t, "https://apiary.example", s.pin(), other)
	root := filepath.Dir(dir)
	_, _, err := runApart(t, "apiary", "run", "diagnose", diagnosticsRunID)
	if err == nil {
		t.Fatal("diagnose with keys for two servers and no --server succeeded")
	}
	want := "Pass --server <url>: diagnostics keys for several servers are in " + root + ": apiary.example, " + filepath.Base(dir) + "."
	if firstLine(err.Error()) != want {
		t.Errorf("first line %q, want %q", firstLine(err.Error()), want)
	}
	if cmd.ExitCode(err) != cmd.ExitInput {
		t.Errorf("exit %d", cmd.ExitCode(err))
	}
	// --server selects the test server's key.
	out, errOut, err := runApart(t, "apiary", "run", "diagnose", diagnosticsRunID, "--server", s.URL)
	if err != nil {
		t.Fatalf("diagnose --server: %v\n%s", err, errOut)
	}
	if out != string(s.body) {
		t.Errorf("stdout is not the document:\n%s", out)
	}
	// The error for --server of a server without a key contains its directory.
	_, _, err = runApart(t, "apiary", "run", "diagnose", diagnosticsRunID, "--server", "https://other.example:8443")
	if want := "Run `qory apiary enrol https://other.example:8443 <code>` first: no diagnostics key in " + filepath.Join(root, "other.example_8443") + "."; err == nil || firstLine(err.Error()) != want {
		t.Errorf("diagnose --server for no key: %v, want %q", err, want)
	}
}

func TestApiaryDiagnoseStopsAtASecretOthersCanRead(t *testing.T) {
	s, dir := diagnoseKeyed(t)
	secret := filepath.Join(dir, apiarydir.SecretFile)
	if err := os.Chmod(secret, 0o644); err != nil {
		t.Fatal(err)
	}
	out, _, err := runApart(t, "apiary", "run", "diagnose", diagnosticsRunID)
	if err == nil || out != "" {
		t.Fatalf("diagnose with a secret of mode 0644: err %v, stdout %q", err, out)
	}
	if want := "Run `chmod 600 " + secret + "`"; !strings.HasPrefix(firstLine(err.Error()), want) {
		t.Errorf("first line %q does not start with %q", firstLine(err.Error()), want)
	}
	if s.requests != 0 {
		t.Errorf("the request went out with a secret others can read")
	}
}

func TestApiaryDiagnoseNetworkError(t *testing.T) {
	s, _ := diagnoseKeyed(t)
	url := s.URL
	s.Close()
	_, _, err := runApart(t, "apiary", "run", "diagnose", diagnosticsRunID)
	if err == nil {
		t.Fatal("diagnose of a server that is gone succeeded")
	}
	wantIn(t, firstLine(err.Error()), "Check that "+url+" is reachable: ")
}

func TestApiaryDiagnoseNeverPrintsTheSecretOrTheSignature(t *testing.T) {
	emptyDir(t)
	key := newKey(t)
	s := newDiagnosticsServer(t, newKey(t))
	dir := storeDiagnosticsKey(t, s.URL, s.pin(), key)
	b, err := os.ReadFile(filepath.Join(dir, apiarydir.SecretFile))
	if err != nil {
		t.Fatal(err)
	}
	out, errOut, err := runApart(t, "apiary", "run", "diagnose", diagnosticsRunID)
	if err == nil {
		t.Fatal("diagnose with a key the server does not accept succeeded")
	}
	all := out + errOut + err.Error()
	for _, unwanted := range []string{strings.TrimSpace(string(b)), accesskey.SecretPrefix, accesskey.HeaderSignature, accesskey.HeaderTimestamp} {
		if strings.Contains(all, unwanted) {
			t.Errorf("the output contains %q:\n%s", unwanted, all)
		}
	}
}

func TestApiaryDiagnoseCountsOnlyDirectoriesWithAKey(t *testing.T) {
	s, dir := diagnoseKeyed(t)
	// A directory whose key was moved aside, as a refused enrolment leaves it, is no
	// server with a key.
	other := filepath.Join(filepath.Dir(dir), "apiary.example")
	if err := os.Mkdir(other, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(other, apiarydir.SecretFile+".old.1700000000"), []byte("x\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	out, errOut, err := runApart(t, "apiary", "run", "diagnose", diagnosticsRunID)
	if err != nil {
		t.Fatalf("diagnose: %v\n%s", err, errOut)
	}
	if out != string(s.body) {
		t.Errorf("stdout is not the document:\n%s", out)
	}
}

func TestApiaryDiagnoseStopsAtAServerURLWithAFragment(t *testing.T) {
	s, _ := diagnoseKeyed(t)
	for _, server := range []string{s.URL + "#", s.URL + "#x", s.URL + "/#"} {
		_, _, err := runApart(t, "apiary", "run", "diagnose", diagnosticsRunID, "--server", server)
		want := "Give the server as a URL of its host alone, such as https://apiary.example: the URL has a \"#\"."
		if err == nil || firstLine(err.Error()) != want {
			t.Errorf("--server %s: %v, want %q", server, err, want)
		}
		if cmd.ExitCode(err) != cmd.ExitInput {
			t.Errorf("--server %s: exit %d", server, cmd.ExitCode(err))
		}
	}
	if s.requests != 0 {
		t.Errorf("%d requests sent", s.requests)
	}
}

// hostOf is the name of the one server directory the test stored.
func hostOf(t *testing.T) string {
	t.Helper()
	root, err := apiarydir.Root()
	if err != nil {
		t.Fatal(err)
	}
	hosts, err := apiarydir.Hosts(root, apiarydir.KindDiagnostics)
	if err != nil || len(hosts) != 1 {
		t.Fatalf("hosts %v, %v", hosts, err)
	}
	return hosts[0]
}

// wantIn fails the test when s does not contain want.
func wantIn(t *testing.T, s, want string) {
	t.Helper()
	if !strings.Contains(s, want) {
		t.Errorf("%q lacks %q", s, want)
	}
}

// unwritableInstanceID makes the server directory dir unwritable, with no instance-id
// in it, so the command uses an instance id for its process alone. It skips under root,
// which writes the directory anyway.
func unwritableInstanceID(t *testing.T, dir string) {
	t.Helper()
	if os.Geteuid() == 0 {
		t.Skip("root writes a directory of mode 0500")
	}
	if err := os.Remove(filepath.Join(dir, foragerdir.InstanceFile)); err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(dir, 0o700) })
}

// TestApiaryDiagnoseSaysAnInstanceIDForThisProcess is a server directory where the
// instance id cannot be written: the line about it starts with the command's name.
func TestApiaryDiagnoseSaysAnInstanceIDForThisProcess(t *testing.T) {
	s, dir := diagnoseKeyed(t)
	unwritableInstanceID(t, dir)
	out, errOut, err := runApart(t, "apiary", "run", "diagnose", diagnosticsRunID)
	if err != nil {
		t.Fatalf("diagnose: %v\n%s", err, errOut)
	}
	if !strings.HasPrefix(errOut, "qory apiary run diagnose: instance ") || out != string(s.body) {
		t.Errorf("stderr %q, stdout %d bytes", errOut, len(out))
	}
}
