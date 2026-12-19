package cmd_test

import (
	"encoding/json"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/qoryai/forager/accesskey"
	"github.com/qoryai/integrations/contracts"

	"github.com/qoryai/qory/cmd"
	"github.com/qoryai/qory/internal/apiarydir"
	"github.com/qoryai/qory/internal/foragerdir"
)

// memberKeyID is the id of the member key the tests store.
const memberKeyID = "ak_1123456789abcdef"

// variablesServer stands in for Qory Apiary's variables routes: it verifies a GET under
// the diagnostics key with its timestamp, and a POST under the member key with its body,
// and responds with the status and body it is set to, signed under its signing key. A
// request that does not verify gets an unsigned 401, as Qory Apiary does.
type variablesServer struct {
	*httptest.Server
	signer      *accesskey.Key
	diagnostics *accesskey.Key
	member      *accesskey.Key
	mu          sync.Mutex
	status      int
	body        []byte
	unsigned    bool
	// received counts every request that reached the server, and the last one's method,
	// path as sent, query, body and headers are kept.
	received int
	method   string
	path     string
	query    string
	sent     []byte
	headers  http.Header
}

// variablesKeyed starts a variables server and stores a diagnostics key and a member key
// for it, in the environment emptyDir sets.
func variablesKeyed(t *testing.T) *variablesServer {
	t.Helper()
	emptyDir(t)
	s := &variablesServer{signer: newKey(t), diagnostics: newKey(t), member: newKey(t), status: http.StatusNoContent}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		defer s.mu.Unlock()
		body, _ := io.ReadAll(r.Body)
		s.received++
		s.method, s.path, s.query, s.sent, s.headers = r.Method, r.URL.EscapedPath(), r.URL.RawQuery, body, r.Header.Clone()
		req := accesskey.Request{
			AccessKeyID: r.Header.Get(accesskey.HeaderAccessKeyID),
			InstanceID:  r.Header.Get(accesskey.HeaderInstanceID),
			Method:      r.Method,
			Target:      r.URL.RequestURI(),
		}
		key, id := s.diagnostics, diagnosticsKeyID
		if r.Method == http.MethodPost {
			key, id, req.Body = s.member, memberKeyID, body
		} else {
			req.Timestamp = r.Header.Get(accesskey.HeaderTimestamp)
		}
		sig := r.Header.Get(accesskey.HeaderSignature)
		if req.AccessKeyID != id || r.Header.Get("X-Qory-Contract-Version") != "1" || !key.PublicKey().VerifyRequest(req, sig) {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if !s.unsigned {
			w.Header().Set(accesskey.HeaderSignature, s.signer.SignAnswer(accesskey.Answer{Status: s.status, RequestSignature: sig, Body: s.body}))
		}
		w.WriteHeader(s.status)
		w.Write(s.body)
	}))
	t.Cleanup(s.Close)
	pin := json.RawMessage(`[{"alg":"ed25519","public_key":"` + s.signer.PublicKey().String() + `"}]`)
	storeDiagnosticsKey(t, s.URL, pin, s.diagnostics)
	root, err := apiarydir.Root()
	if err != nil {
		t.Fatal(err)
	}
	if err := apiarydir.Write(root, apiarydir.KindMember, apiarydir.Settings{Server: s.URL, AccessKeyID: memberKeyID, ApiaryPublicKey: pin}, s.member); err != nil {
		t.Fatal(err)
	}
	return s
}

// set sets the server's next status and body.
func (s *variablesServer) set(status int, body []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.status, s.body = status, body
}

// scope is the scope of the server's last request.
func (s *variablesServer) scope(t *testing.T) string {
	t.Helper()
	q, err := url.ParseQuery(s.query)
	if err != nil || len(q) != 1 || len(q["scope"]) != 1 {
		t.Fatalf("query %q", s.query)
	}
	return q.Get("scope")
}

// variablesFixture is a fixture of the variables contract, by its path under
// contracts/diagnostics/v1.
func variablesFixture(t *testing.T, name string) []byte {
	t.Helper()
	b, err := fs.ReadFile(contracts.DiagnosticsFS, name)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// setVariable runs qory apiary variable set with value on standard input and args, and
// fails the test when the output or the error contains the value.
func setVariable(t *testing.T, value string, args ...string) (string, string, error) {
	t.Helper()
	out, errOut, err := runSplit(t, value, append([]string{"apiary", "variable", "set"}, args...)...)
	text := out + errOut
	if err != nil {
		text += err.Error()
	}
	if v := strings.TrimSpace(value); v != "" && strings.Contains(text, v) {
		t.Error("the output or the error contains the value")
	}
	return out, errOut, err
}

func TestApiaryVariableListPrintsOneLinePerName(t *testing.T) {
	s := variablesKeyed(t)
	s.set(http.StatusOK, variablesFixture(t, "fixtures/variables/target.json"))
	out, errOut, err := runApart(t, "apiary", "variable", "list", "--target", "acme/web/tg_0123456789abcdef")
	if err != nil {
		t.Fatalf("list: %v\n%s", err, errOut)
	}
	if s.method != http.MethodGet || s.path != "/v1/variables" || s.scope(t) != "acme/web/tg_0123456789abcdef" {
		t.Errorf("sent %s %s?%s", s.method, s.path, s.query)
	}
	lines := strings.Split(strings.TrimSuffix(out, "\n"), "\n")
	want := [][]string{
		{"API_URL", "organisation", `"https://api.example.com"`, "locked", "inherited"},
		{"TEST_PASSWORD", "workspace", "secret", "-", "inherited"},
		{"TEST_USER", "target", `""`, "-", "set here"},
	}
	if len(lines) != len(want)+1 {
		t.Fatalf("stdout has %d lines, want a title and %d:\n%s", len(lines), len(want), out)
	}
	wantIn(t, lines[0], "acme/web/tg_0123456789abcdef")
	for i, w := range want {
		if got := strings.Join(strings.Fields(lines[i+1]), " "); got != strings.Join(w, " ") {
			t.Errorf("line %d is %q, want %q", i+1, got, strings.Join(w, " "))
		}
	}
	if errOut != "" {
		t.Errorf("stderr is not empty:\n%s", errOut)
	}
}

func TestApiaryVariableListPrintsTheJSONAsSent(t *testing.T) {
	s := variablesKeyed(t)
	body := variablesFixture(t, "fixtures/variables/target.json")
	s.set(http.StatusOK, body)
	out, _, err := runApart(t, "apiary", "variable", "list", "--workspace", "acme/web", "--json")
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSuffix(out, "\n") != strings.TrimSuffix(string(body), "\n") {
		t.Errorf("stdout is not the list as sent:\n%s", out)
	}
	if s.scope(t) != "acme/web" {
		t.Errorf("scope %q", s.scope(t))
	}
}

func TestApiaryVariableListSaysWhenAScopeHasNone(t *testing.T) {
	s := variablesKeyed(t)
	s.set(http.StatusOK, variablesFixture(t, "fixtures/variables/empty.json"))
	out, errOut, err := runApart(t, "apiary", "variable", "list", "--org", "acme")
	if err != nil {
		t.Fatal(err)
	}
	if out != "" || errOut != "acme has no variables or secrets.\n" {
		t.Errorf("stdout %q, stderr %q", out, errOut)
	}
}

// TestApiaryVariableSetSignsTheValueInTheBodyAlone sets a secret with the member key: the
// server verifies the signature over the method, the path, the query and the body, and
// the value is in the body alone.
func TestApiaryVariableSetSignsTheValueInTheBodyAlone(t *testing.T) {
	s := variablesKeyed(t)
	const value = "s3cret-value-for-the-test"
	out, errOut, err := setVariable(t, value+"\n", "TEST_PASSWORD", "--secret", "--workspace", "acme/web")
	if err != nil {
		t.Fatalf("set: %v\n%s", err, errOut)
	}
	if out != "Set TEST_PASSWORD on acme/web.\n" {
		t.Errorf("stdout %q", out)
	}
	if s.method != http.MethodPost || s.path != "/v1/variables/TEST_PASSWORD" || s.scope(t) != "acme/web" {
		t.Errorf("sent %s %s?%s", s.method, s.path, s.query)
	}
	var body contracts.VariableSet
	if err := json.Unmarshal(s.sent, &body); err != nil {
		t.Fatal("the body is not JSON")
	}
	sent, err := time.Parse(time.RFC3339, body.Time)
	if body.Version != 1 || !body.Secret || body.Value != value || err != nil || time.Since(sent) > time.Minute || sent.Location() != time.UTC {
		t.Errorf("the body is not version 1, now, a secret and the value without its line ending")
	}
	if s.headers.Get(accesskey.HeaderTimestamp) != "" || s.headers.Get("Content-Type") != "application/json" {
		t.Errorf("the request has a timestamp, or is not application/json")
	}
	for name, values := range s.headers {
		if strings.Contains(strings.Join(values, " "), value) {
			t.Errorf("the header %s contains the value", name)
		}
	}
	if strings.Contains(s.path+s.query, value) {
		t.Error("the URL contains the value")
	}
	// The signature covers the body: another body does not verify under it.
	req := accesskey.Request{AccessKeyID: memberKeyID, InstanceID: s.headers.Get(accesskey.HeaderInstanceID), Method: http.MethodPost, Target: s.path + "?" + s.query, Body: s.sent}
	sig := s.headers.Get(accesskey.HeaderSignature)
	if !s.member.PublicKey().VerifyRequest(req, sig) {
		t.Error("the signature does not verify over the request")
	}
	req.Body = []byte(strings.Replace(string(s.sent), value, "another", 1))
	if s.member.PublicKey().VerifyRequest(req, sig) {
		t.Error("the signature verifies over another body")
	}
}

func TestApiaryVariableSetTakesOneLineEndingOffTheValue(t *testing.T) {
	for in, want := range map[string]string{
		"value":           "value",
		"value\n":         "value",
		"value\r\n":       "value",
		"first\nsecond\n": "first\nsecond",
		"value\n\n":       "value\n",
		"":                "",
	} {
		s := variablesKeyed(t)
		if _, _, err := setVariable(t, in, "TEST_USER", "--org", "acme"); err != nil {
			t.Fatalf("set %q: %v", in, err)
		}
		var body contracts.VariableSet
		if err := json.Unmarshal(s.sent, &body); err != nil {
			t.Fatal("the body is not JSON")
		}
		if body.Value != want || body.Secret {
			t.Errorf("set %q sent the variable %q, want %q", in, body.Value, want)
		}
	}
}

func TestApiaryVariableUnsetRemovesTheName(t *testing.T) {
	s := variablesKeyed(t)
	out, errOut, err := runApart(t, "apiary", "variable", "unset", "API_URL", "--org", "acme")
	if err != nil {
		t.Fatalf("unset: %v\n%s", err, errOut)
	}
	if out != "Removed API_URL from acme.\n" {
		t.Errorf("stdout %q", out)
	}
	if s.method != http.MethodPost || s.path != "/v1/variables/API_URL/unset" || s.scope(t) != "acme" {
		t.Errorf("sent %s %s?%s", s.method, s.path, s.query)
	}
	var body map[string]any
	if err := json.Unmarshal(s.sent, &body); err != nil || len(body) != 2 || body["version"] != float64(1) || body["time"] == nil {
		t.Errorf("body %s", s.sent)
	}
}

func TestApiaryVariableSetAndUnsetNeedAMemberKey(t *testing.T) {
	for _, args := range [][]string{
		{"set", "API_URL", "--org", "acme"},
		{"unset", "API_URL", "--org", "acme"},
	} {
		s := variablesKeyed(t)
		root, _ := apiarydir.Root()
		host, _ := apiarydir.HostName(s.URL)
		member := apiarydir.KeyDir(root, host, apiarydir.KindMember)
		for _, name := range []string{apiarydir.SecretFile, apiarydir.SettingsFile} {
			if err := os.Remove(member.Path(name)); err != nil {
				t.Fatal(err)
			}
		}
		_, _, err := runSplit(t, "value\n", append([]string{"apiary", "variable"}, args...)...)
		if err == nil {
			t.Fatalf("%s without a member key succeeded", args[0])
		}
		if got := err.Error(); got != "Enrol a member key first: make a code on your account page." {
			t.Errorf("%s: %q", args[0], got)
		}
		if cmd.ExitCode(err) != cmd.ExitInput {
			t.Errorf("%s: exit %d", args[0], cmd.ExitCode(err))
		}
		if s.received != 0 {
			t.Errorf("%s: %d requests sent", args[0], s.received)
		}
	}
}

func TestApiaryVariableStopsAtABadScope(t *testing.T) {
	for _, c := range []struct {
		args []string
		want string
	}{
		{nil, "Pass one of --org, --workspace and --target: "},
		{[]string{"--org", "acme", "--workspace", "acme/web"}, "Pass one of --org, --workspace and --target: "},
		{[]string{"--org", "Acme"}, "Pass --org as the organisation's slug"},
		{[]string{"--workspace", "acme"}, "Pass --workspace as <org>/<workspace>"},
		{[]string{"--target", "acme/web/web"}, "Pass --target as <org>/<workspace>/<target>"},
		{[]string{"--target", "acme/web/tg_0123456789ABCDEF"}, "Pass --target as <org>/<workspace>/<target>"},
	} {
		for _, verb := range []string{"list", "set", "unset"} {
			s := variablesKeyed(t)
			args := []string{"apiary", "variable", verb}
			if verb != "list" {
				args = append(args, "API_URL")
			}
			_, _, err := runSplit(t, "value\n", append(args, c.args...)...)
			if err == nil || !strings.HasPrefix(err.Error(), c.want) {
				t.Errorf("%s %v: %v, want %q", verb, c.args, err, c.want)
			}
			if cmd.ExitCode(err) != cmd.ExitInput {
				t.Errorf("%s %v: exit %d", verb, c.args, cmd.ExitCode(err))
			}
			if s.received != 0 {
				t.Errorf("%s %v: %d requests sent", verb, c.args, s.received)
			}
		}
	}
}

func TestApiaryVariableStopsAtABadName(t *testing.T) {
	for _, args := range [][]string{
		{"1API"},
		{"API-URL"},
		{strings.Repeat("A", 129)},
		{"API_URL", "s3cret-given-as-an-argument"},
		{},
	} {
		for _, verb := range []string{"set", "unset"} {
			s := variablesKeyed(t)
			_, _, err := runSplit(t, "value\n", append(append([]string{"apiary", "variable", verb}, args...), "--org", "acme")...)
			if err == nil || !strings.HasPrefix(err.Error(), "Pass ") {
				t.Errorf("%s %v: %v", verb, args, err)
				continue
			}
			for _, a := range args {
				if a != "API_URL" && strings.Contains(err.Error(), a) {
					t.Errorf("%s %v: the error contains the argument", verb, args)
				}
			}
			if cmd.ExitCode(err) != cmd.ExitInput {
				t.Errorf("%s %v: exit %d", verb, args, cmd.ExitCode(err))
			}
			if s.received != 0 {
				t.Errorf("%s %v: %d requests sent", verb, args, s.received)
			}
		}
	}
}

// TestApiaryVariableSetShowsTheRefusal sets a variable that qory does not send, or that
// Qory Apiary refuses or answers unsigned: each error is the line for the case, and a
// value qory does not send is an input error with no request. <host>, <server> and <dir>
// stand for the server's directory name, its URL and the member key's directory.
func TestApiaryVariableSetShowsTheRefusal(t *testing.T) {
	for _, c := range []struct {
		status   int
		body     string
		want     string
		value    string
		unsigned bool
	}{
		{http.StatusUnprocessableEntity, `{"error":"not_saved","field":"name","message":"is locked above, so it cannot be set here"}`,
			"<host> did not save API_URL on acme/web: name is locked above, so it cannot be set here (not_saved, 422).", "", false},
		{http.StatusForbidden, `{"error":"forbidden"}`,
			"Ask an owner or admin of acme/web to set API_URL: your role cannot change variables (forbidden, 403).", "", false},
		{http.StatusNotFound, `{"error":"not_found"}`,
			"Check acme/web: it does not exist on <host>, or you are not a member of it (not_found, 404).", "", false},
		{http.StatusServiceUnavailable, `{"error":"unavailable"}`,
			"Check API_URL on acme/web with the instance admin of <host>: the request was not accepted: unavailable (503).", "", false},
		{http.StatusUnauthorized, "",
			"Remove access-key-secret and apiary.json from <dir>, then run `qory apiary enrol <server> <code>` again: <host> did not accept the member key " + memberKeyID + " (401).\n" +
				"If the key is still on your account page, set this computer's clock: Qory Apiary refuses a request more than 300 seconds from its clock.", "", false},
		{http.StatusNoContent, "",
			"Check that <server> is the server the member key in <dir> was enrolled with: its response (204) is not signed with the pinned server key, so qory cannot tell whether Qory Apiary saved the change.", "", true},
		{0, "", "Pass a value of at most 16384 bytes on standard input: the value is longer.", strings.Repeat("v", 16385), false},
		{0, "", "Pass the value as UTF-8 text on standard input: the value has bytes that are not UTF-8.", "va\xfflue", false},
	} {
		s := variablesKeyed(t)
		s.set(c.status, []byte(c.body))
		s.unsigned = c.unsigned
		value := c.value
		if value == "" {
			value = "https://api.example.com\n"
		}
		_, _, err := setVariable(t, value, "API_URL", "--workspace", "acme/web")
		root, _ := apiarydir.Root()
		host, _ := apiarydir.HostName(s.URL)
		want := strings.NewReplacer("<host>", host, "<server>", s.URL, "<dir>", string(apiarydir.KeyDir(root, host, apiarydir.KindMember))).Replace(c.want)
		if err == nil || err.Error() != want {
			t.Errorf("%d: %v, want %q", c.status, err, want)
		}
		exit, received := 1, 1
		if c.status == 0 {
			exit, received = cmd.ExitInput, 0
		}
		if cmd.ExitCode(err) != exit {
			t.Errorf("%d: exit %d, want %d", c.status, cmd.ExitCode(err), exit)
		}
		if s.received != received {
			t.Errorf("%d: %d requests sent, want %d", c.status, s.received, received)
		}
	}
}

// TestApiaryEnrolStoresAMemberKeyBesideTheDiagnosticsKey enrols a member code for a
// server with a diagnostics key: the member key goes to the directory member, and the
// diagnostics key stays as it was.
func TestApiaryEnrolStoresAMemberKeyBesideTheDiagnosticsKey(t *testing.T) {
	s := diagnosticsEnrolServer(t)
	dir := storeDiagnosticsKey(t, s.URL, json.RawMessage(s.keys()), newKey(t))
	before, err := os.ReadFile(filepath.Join(dir, apiarydir.SecretFile))
	if err != nil {
		t.Fatal(err)
	}
	s.kind = "member"
	out, _, err := enrolApiary(t, s, s.code(1, false))
	if err != nil {
		t.Fatal(err)
	}
	host := filepath.Base(dir)
	if want := "Enrolled member key ak_0123456789abcdef for " + host + ".\n"; out != want {
		t.Errorf("stdout %q, want %q", out, want)
	}
	member := filepath.Join(dir, apiarydir.MemberDirName)
	wantMode(t, member, 0o700)
	for _, name := range []string{apiarydir.SecretFile, apiarydir.SettingsFile, foragerdir.InstanceFile} {
		wantMode(t, filepath.Join(member, name), 0o600)
	}
	for _, name := range []string{foragerdir.NewSecretFile, foragerdir.PendingFile, foragerdir.AnswerFile} {
		wantNoFile(t, filepath.Join(member, name))
	}
	root, _ := apiarydir.Root()
	key, err := apiarydir.Read(root, host, apiarydir.KindMember)
	if err != nil {
		t.Fatal(err)
	}
	if sent := s.sent(); key.Secret.PublicKey().String() != sent[len(sent)-1].PublicKey {
		t.Error("the member key is not the key the server enrolled")
	}
	after, _ := os.ReadFile(filepath.Join(dir, apiarydir.SecretFile))
	if string(after) != string(before) {
		t.Error("the diagnostics key changed")
	}
	if _, err := apiarydir.Read(root, host, apiarydir.KindDiagnostics); err != nil {
		t.Errorf("the diagnostics key does not read: %v", err)
	}
}

// TestEnrolStopsAtAMemberCode is a qecm_ code given to qory access-key enrol: the command
// stops with an error whose first line points to qory apiary enrol, before a key is made
// or anything is sent.
func TestEnrolStopsAtAMemberCode(t *testing.T) {
	emptyDir(t)
	srv := newEnrolServer(t)
	srv.kind = "member"
	writeFile(t, foragerFile(), commentedForager)
	dir := configDir()
	before := snapshot(t, string(dir))
	code := srv.code(1, false)
	out, errOut, err := runSplit(t, "", "access-key", "enrol", srv.URL, code)
	if err == nil {
		t.Fatal("enrol with a member code succeeded")
	}
	if want := "This is a member code: run `qory apiary enrol <server> <code>`."; firstLine(err.Error()) != want {
		t.Errorf("first line %q does not start with %q", firstLine(err.Error()), want)
	}
	if cmd.ExitCode(err) != cmd.ExitInput {
		t.Errorf("exit %d", cmd.ExitCode(err))
	}
	if out != "" || errOut != "" {
		t.Errorf("printed\n%s%s", out, errOut)
	}
	if n := len(srv.sent()); n != 0 {
		t.Errorf("%d requests reached the server", n)
	}
	after := snapshot(t, string(dir))
	if len(after) != len(before) {
		t.Errorf("files before %v, after %v", before, after)
	}
}
