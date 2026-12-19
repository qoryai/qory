package cmd_test

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/qoryai/forager/accesskey"

	"github.com/qoryai/qory/cmd"
	"github.com/qoryai/qory/internal/config"
	"github.com/qoryai/qory/internal/foragerdir"
)

// enrolServer stands in for a server's enrolment endpoint: it checks each request's
// proof and answers with the status and body it is set to, signed under its signing
// key, or under another key, or not at all. As the contract says, a code it enrolled a
// key with is used, answered 401, and a key it enrolled, a revoked one included, is
// answered a signed 409 key_invalid. It keeps the requests it verified and the
// User-Agent of each.
type enrolServer struct {
	*httptest.Server
	signer *accesskey.Key
	// kind is the kind of key the server's codes enrol, their prefix names and its 201
	// is for: node unless set.
	kind string
	// next is the server's next key, listed after signer while rotate is set.
	next *accesskey.Key
	mu   sync.Mutex
	// status and body are the answer; a nil body is the 201 of [enrolServer.answer] for
	// kind.
	status int
	body   []byte
	// signBy signs the answer, nil for an unsigned one.
	signBy *accesskey.Key
	rotate bool
	// used are the codes the server enrolled a key with, and enrolled the public keys
	// of the keys it holds or has revoked.
	used, enrolled map[string]bool
	requests       []accesskey.EnrolmentRequest
	agents         []string
}

func newEnrolServer(t *testing.T) *enrolServer {
	t.Helper()
	s := &enrolServer{signer: newKey(t), next: newKey(t), kind: "node", status: http.StatusCreated, used: map[string]bool{}, enrolled: map[string]bool{}}
	s.signBy = s.signer
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		defer s.mu.Unlock()
		b, _ := io.ReadAll(r.Body)
		var req accesskey.EnrolmentRequest
		if r.Method != http.MethodPost || r.URL.Path != accesskey.EnrolmentPath || json.Unmarshal(b, &req) != nil || !req.VerifyProof() {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		s.requests = append(s.requests, req)
		s.agents = append(s.agents, r.Header.Get("User-Agent"))
		if s.used[req.Code] {
			w.WriteHeader(http.StatusUnauthorized)
			w.Write([]byte(`{"error":"unauthorized"}`))
			return
		}
		status, body, signBy := s.status, s.body, s.signBy
		if s.enrolled[req.PublicKey] {
			status, body, signBy = http.StatusConflict, []byte(`{"error":"key_invalid","apiary_public_key":`+s.keys()+`}`), s.signer
		}
		if body == nil {
			body = s.answer(s.kind)
		}
		if signBy != nil && status != http.StatusUnauthorized {
			w.Header().Set(accesskey.HeaderSignature, signBy.SignAnswer(accesskey.Answer{Enrolment: true, Status: status, RequestSignature: req.Proof, Body: body}))
		}
		// Only the server's own signed 201 enrols: an unsigned one, or one under
		// another key, stands for an answer that did not come from it.
		if status == http.StatusCreated && signBy == s.signer {
			s.used[req.Code], s.enrolled[req.PublicKey] = true, true
		}
		w.WriteHeader(status)
		w.Write(body)
	}))
	t.Cleanup(s.Close)
	return s
}

// keys is the server's keys as an answer lists them: the signer, then the next key
// while rotate is set.
func (s *enrolServer) keys() string {
	l := `{"alg":"ed25519","public_key":"` + s.signer.PublicKey().String() + `"}`
	if s.rotate {
		l += `,{"alg":"ed25519","public_key":"` + s.next.PublicKey().String() + `"}`
	}
	return "[" + l + "]"
}

// answer is the 201 for an access key of kind: the node nd_0123456789abcdef, the node
// pool np_0123456789abcdef, the gateway ng_0123456789abcdef, the integration
// na_0123456789abcdef, of the kind "adapter", or the diagnostics key dg_0123456789abcdef.
func (s *enrolServer) answer(kind string) []byte {
	id := map[string]string{"node": "nd_", "pool": "np_", "gateway": "ng_", "adapter": "na_", "diagnostics": "dg_", "member": "mb_"}[kind] + "0123456789abcdef"
	return []byte(`{"version":1,"access_key_id":"ak_0123456789abcdef","node_id":"` + id + `","node_kind":"` + kind + `","stored_secrets":false,"apiary_public_key":` + s.keys() + `}`)
}

// refusal is a signed 409 of code, listing the server's keys.
func (s *enrolServer) refusal(code string, names ...string) {
	b, _ := json.Marshal(names)
	s.status = http.StatusConflict
	s.body = []byte(`{"error":"` + code + `","names":` + string(b) + `,"apiary_public_key":` + s.keys() + `}`)
	if len(names) == 0 {
		s.body = []byte(`{"error":"` + code + `","apiary_public_key":` + s.keys() + `}`)
	}
}

// code is an enrolment code of the server for a key of kind, in groups, carrying the
// signer's fingerprint, and the next key's too when both is set.
func (s *enrolServer) code(n byte, both bool) string {
	prefix := map[string]string{"node": accesskey.CodePrefixNode, "pool": accesskey.CodePrefixPool, "gateway": accesskey.CodePrefixGateway, "adapter": accesskey.CodePrefixAdapter, "diagnostics": accesskey.CodePrefixDiagnostics, "member": accesskey.CodePrefixMember}[s.kind]
	c := prefix + "F1XT-0RE0-0000-0000-0000-0000-0" + string('0'+n) + "." + s.signer.Fingerprint()
	if both {
		c += "." + s.next.Fingerprint()
	}
	return c
}

// sent is the requests the server verified.
func (s *enrolServer) sent() []accesskey.EnrolmentRequest {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]accesskey.EnrolmentRequest(nil), s.requests...)
}

// foragerFile is the path of the test environment's forager.yaml.
func foragerFile() string { return filepath.Join(string(configDir()), config.ForagerFileName) }

// readForagerFile reads forager.yaml.
func readForagerFile(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile(foragerFile())
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// heldKey is the access key access-key-secret holds.
func heldKey(t *testing.T) *accesskey.Key {
	t.Helper()
	k, err := configDir().ReadSecret()
	if err != nil {
		t.Fatal(err)
	}
	return k
}

// mode is a file's permission bits.
func mode(t *testing.T, path string) os.FileMode {
	t.Helper()
	info, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	return info.Mode().Perm()
}

// exists reports whether a path exists.
func exists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

// movedAside is the number of secrets moved aside.
func movedAside(t *testing.T) int {
	t.Helper()
	old, err := configDir().OldSecrets()
	if err != nil {
		t.Fatal(err)
	}
	return len(old)
}

// commentedForager is a forager.yaml with comments and sections enrol leaves alone.
// Its gateway section comes last, so a test can add to it.
const commentedForager = `# This machine's forager.yaml.
apiVersion: qory.dev/v1alpha1
session:
  # The name the server shows.
  instance:
    name: build-01
  run:
    timeout: 5h
gateway:
  egress:
    mode: observe  # everything, for now
`

// TestEnrolWritesTheServerSectionAndKeepsTheRest is an enrolment with a code typed in
// groups: qory writes the marker and the secret, mode 0600, in the directory made
// mode 0700, prints the fingerprint before it posts, sends the normalised code, the
// name session.instance.name sets and the User-Agent of Forager's requests, then writes the
// server's URL, the key's id and the pin into forager.yaml, keeping its comments and
// every other key, and removes the pending enrolment.
func TestEnrolWritesTheServerSectionAndKeepsTheRest(t *testing.T) {
	emptyDir(t)
	srv := newEnrolServer(t)
	writeFile(t, foragerFile(), commentedForager)
	out, errOut, err := runSplit(t, "", "access-key", "enrol", srv.URL+"/", srv.code(1, false))
	if err != nil {
		t.Fatalf("%v\n%s%s", err, out, errOut)
	}
	if out != "" {
		t.Errorf("stdout carries %q", out)
	}
	key := heldKey(t)
	fp := key.Fingerprint()
	if want := string(configDir()) + " is now mode 0700: it holds the access key's secret\n" +
		"access key fingerprint " + fp + "\n" +
		"enrolled as ak_0123456789abcdef in the node nd_0123456789abcdef\n" +
		"stored secrets: no\n" +
		"the key is active: runs can start\n" +
		"wrote gateway.server.url, gateway.server.access_key_id and gateway.server.apiary_public_key to " + foragerFile() + "\n"; errOut != want {
		t.Errorf("stderr\n%s\nwant\n%s", errOut, want)
	}
	if strings.Contains(out+errOut, key.Secret()) {
		t.Error("the secret was printed")
	}
	sent := srv.sent()
	if len(sent) != 1 || sent[0].Code != "qecn_F1XT0RE0000000000000000001."+srv.signer.Fingerprint() || sent[0].Name != "build-01" || sent[0].PublicKey != key.PublicKey().String() {
		t.Fatalf("sent %+v", sent)
	}
	if !strings.HasPrefix(srv.agents[0], "qory-forager/") {
		t.Errorf("User-Agent %q", srv.agents[0])
	}
	dir := configDir()
	if m := mode(t, string(dir)); m != 0o700 {
		t.Errorf("the directory is mode %v", m)
	}
	for _, name := range []string{foragerdir.SecretFile, foragerdir.MarkerFile} {
		if m := mode(t, dir.Path(name)); m != 0o600 {
			t.Errorf("%s is mode %v", name, m)
		}
	}
	if exists(dir.Path(foragerdir.PendingFile)) {
		t.Error("enrolment-pending is still there")
	}
	got := readForagerFile(t)
	wants(t, got, "# This machine's forager.yaml.", "mode: observe # everything, for now", "# The name the server shows.", "name: build-01", "timeout: 5h",
		"gateway:\n  egress:\n    mode: observe # everything, for now\n  server:\n    url: "+srv.URL+"\n    access_key_id: ak_0123456789abcdef\n    apiary_public_key:\n      - {alg: ed25519, public_key: "+srv.signer.PublicKey().String()+"}\n")
	if strings.Index(got, "instance:") > strings.Index(got, "run:") || strings.Index(got, "run:") > strings.Index(got, "gateway:") {
		t.Errorf("the sections moved:\n%s", got)
	}
	r, err := config.LoadForager()
	if err != nil {
		t.Fatal(err)
	}
	if r.Server.URL != srv.URL || r.Server.AccessKeyID != "ak_0123456789abcdef" || len(r.Server.Pin) != 1 || r.InstanceName != "build-01" || r.Timeout.Hours() != 5 {
		t.Errorf("forager.yaml reads as %+v, %+v", r, r.Server)
	}
}

// TestEnrolWritesTheServerUnderTheGatewaySection is an enrolment into a forager.yaml
// without a gateway section, which gains one at its end holding server, and into one
// whose gateway section holds egress and credentials with their comments, which keeps
// them and gains server after them, before the session section.
func TestEnrolWritesTheServerUnderTheGatewaySection(t *testing.T) {
	emptyDir(t)
	srv := newEnrolServer(t)
	server := "  server:\n    url: " + srv.URL + "\n    access_key_id: ak_0123456789abcdef\n    apiary_public_key:\n      - {alg: ed25519, public_key: " + srv.signer.PublicKey().String() + "}\n"
	withGateway := "apiVersion: qory.dev/v1alpha1\n" +
		"gateway:\n" +
		"  # The hosts the agent reaches.\n" +
		"  egress:\n" +
		"    mode: enforce\n" +
		"    allow: [api.example.com]\n" +
		"  credentials:\n" +
		"    tracker: # the tracker's token\n" +
		"      env: TRACKER_TOKEN\n" +
		"      hosts: [tracker.example.com]\n" +
		"      auth: {scheme: bearer}\n" +
		"session:\n" +
		"  instance:\n" +
		"    name: build-01\n"
	for i, c := range []struct{ name, file, want string }{
		{"no gateway section", "session:\n  instance:\n    name: build-01\n", "session:\n  instance:\n    name: build-01\ngateway:\n" + server},
		{"a gateway section with egress and credentials", withGateway, strings.Replace(withGateway, "session:\n", server+"session:\n", 1)},
	} {
		os.RemoveAll(string(configDir()))
		writeFile(t, foragerFile(), c.file)
		if out, err := run(t, "access-key", "enrol", srv.URL, srv.code(byte(i+1), false)); err != nil {
			t.Fatalf("%s: %v\n%s", c.name, err, out)
		}
		if got := readForagerFile(t); got != c.want {
			t.Errorf("%s: forager.yaml\n%s\nwant\n%s", c.name, got, c.want)
		}
		r, err := config.LoadForager()
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if r.Server == nil || r.Server.URL != srv.URL || r.Server.AccessKeyID != "ak_0123456789abcdef" || len(r.Server.Pin) != 1 || r.InstanceName != "build-01" {
			t.Errorf("%s: forager.yaml reads as %+v", c.name, r)
		}
		if i == 1 && (r.Egress == nil || r.Egress.Mode != "enforce" || len(r.Credentials) != 1 || r.Credentials[0].Name != "tracker") {
			t.Errorf("%s: the gateway's other keys read as %+v and %+v", c.name, r.Egress, r.Credentials)
		}
	}
}

// TestEnrolCreatesTheForagerFileAndPinsOnlyTheCodesKeys is an enrolment on a machine
// with no forager.yaml during a rotation of the server's key: the answer lists both of
// the server's keys, and the code carries the current key's fingerprint alone, so the
// new file, mode 0600, pins that key alone. A node pool is said as such.
func TestEnrolCreatesTheForagerFileAndPinsOnlyTheCodesKeys(t *testing.T) {
	emptyDir(t)
	srv := newEnrolServer(t)
	srv.rotate = true
	srv.kind = "pool"
	out, err := run(t, "access-key", "enrol", srv.URL, srv.code(1, false))
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	wants(t, out, "in the node pool np_0123456789abcdef", "the key is active: runs can start")
	if m := mode(t, foragerFile()); m != 0o600 {
		t.Errorf("forager.yaml is mode %v", m)
	}
	got := readForagerFile(t)
	if !strings.HasPrefix(got, "apiVersion: qory.dev/v1alpha1\ngateway:\n  server:\n") || strings.Contains(got, srv.next.PublicKey().String()) {
		t.Errorf("forager.yaml:\n%s", got)
	}
	r, err := config.LoadForager()
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Server.Pin) != 1 || r.Server.Pin[0].PublicKey != srv.signer.PublicKey().String() {
		t.Errorf("the pin %v", r.Server.Pin)
	}
}

// TestEnrolSaysWhatTheKeyBelongsTo is an enrolment of a node's key with a qecn_ code, a
// node pool's with a qecp_ code and a gateway's with a qecg_ code: the code is sent with
// its prefix, and the lines after the fingerprint name what the key belongs to and what
// it lets that do.
func TestEnrolSaysWhatTheKeyBelongsTo(t *testing.T) {
	for _, c := range []struct{ kind, prefix, want string }{
		{"node", "qecn_", "enrolled as ak_0123456789abcdef in the node nd_0123456789abcdef\nstored secrets: no\nthe key is active: runs can start\n"},
		{"pool", "qecp_", "enrolled as ak_0123456789abcdef in the node pool np_0123456789abcdef\nstored secrets: no\nthe key is active: runs can start\n"},
		{"gateway", "qecg_", "enrolled as ak_0123456789abcdef in the gateway ng_0123456789abcdef\nstored secrets: no\nthe key is active: the gateway can serve runs\n"},
	} {
		emptyDir(t)
		srv := newEnrolServer(t)
		srv.kind = c.kind
		_, errOut, err := runSplit(t, "", "access-key", "enrol", srv.URL, srv.code(1, false))
		if err != nil {
			t.Fatalf("%s: %v\n%s", c.kind, err, errOut)
		}
		if !strings.Contains(errOut, "access key fingerprint "+heldKey(t).Fingerprint()+"\n"+c.want) {
			t.Errorf("%s: stderr\n%s\nwant the lines\n%s", c.kind, errOut, c.want)
		}
		if sent := srv.sent(); len(sent) != 1 || !strings.HasPrefix(sent[0].Code, c.prefix) {
			t.Errorf("%s: sent %+v", c.kind, sent)
		}
	}
}

// TestEnrolKeepsThePinThereIs is a machine that pins the server's current key, and a
// code made during a rotation, carrying both fingerprints: the answer would pin both,
// and qory writes the key's id and leaves the pin as it is.
func TestEnrolKeepsThePinThereIs(t *testing.T) {
	emptyDir(t)
	srv := newEnrolServer(t)
	srv.rotate = true
	before := "gateway:\n  server:\n    url: " + srv.URL + "  # the server\n    apiary_public_key: " + pinLine(srv.signer) + "  # pinned by hand\n    access_key_id: ak_0000000000000000\nsession:\n  instance:\n    name: build-01\n"
	writeFile(t, foragerFile(), before)
	out, err := run(t, "access-key", "enrol", srv.URL, srv.code(2, true))
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	wants(t, out, "wrote gateway.server.access_key_id to "+foragerFile())
	got := readForagerFile(t)
	if strings.Contains(got, srv.next.PublicKey().String()) || !strings.Contains(got, "# pinned by hand") || !strings.Contains(got, "access_key_id: ak_0123456789abcdef") || strings.Contains(got, "ak_0000000000000000") {
		t.Errorf("forager.yaml:\n%s", got)
	}
}

// TestEnrolRefusesBeforeItMakesAKey is each refusal that comes before a key is made: a
// code for a server the pin does not name, another server than forager.yaml's, a
// code that is not one, a server that is not https, the access key's id or the pin in
// the environment, and a run without a wall that is live. Nothing is written and
// nothing is sent.
func TestEnrolRefusesBeforeItMakesAKey(t *testing.T) {
	emptyDir(t)
	srv := newEnrolServer(t)
	other := newKey(t)
	pinned := "gateway:\n  server:\n    url: " + srv.URL + "\n    apiary_public_key: " + pinLine(other) + "\nsession:\n  instance:\n    name: build-01\n"
	for _, c := range []struct {
		name, file string
		env        map[string]string
		args       []string
		want       string
	}{
		{"another server's code", pinned, nil, []string{srv.URL, srv.code(1, false)}, "the enrolment code is for a server whose key this machine does not pin: the code is from another server, or the pin is out of date"},
		{"another server's code, the pin from the environment", "session:\n  instance:\n    name: build-01\n", map[string]string{"QORY_APIARY_PUBLIC_KEY": `[{"alg":"ed25519","public_key":"` + other.PublicKey().String() + `"}]`}, []string{"--print", srv.URL, srv.code(1, false)}, "the enrolment code is for a server whose key this machine does not pin"},
		{"another server", "gateway:\n  server:\n    url: https://apiary.example\n", nil, []string{srv.URL, srv.code(1, false)}, foragerFile() + " names the server https://apiary.example, and this command " + srv.URL + ": enrol with the server forager.yaml names, or change its gateway.server.url first"},
		{"not a code", "", nil, []string{srv.URL, "qecn_F1XT0RE000000000000000000U." + srv.signer.Fingerprint()}, "which is not a character of Crockford's base32"},
		{"plain http elsewhere", "", nil, []string{"http://apiary.example", srv.code(1, false)}, "Set gateway.server.url to an https URL of a host and an optional port.\n  gateway.server.url for http://apiary.example is http to a host that is not this machine.\n  A server URL is an https URL of a host and an optional port, or an http one to this machine, with nothing after."},
		{"a path", "", nil, []string{"https://apiary.example/x", srv.code(1, false)}, "Set gateway.server.url to an https URL of a host and an optional port.\n  gateway.server.url for https://apiary.example has a path.\n  A server URL is an https URL of a host and an optional port, or an http one to this machine, with nothing after."},
		{"a URL encoded too often", "", nil, []string{"https://apiary.example/%" + strings.Repeat("25", 8) + "41", srv.code(1, false)}, "Set gateway.server.url to an https URL of a host and an optional port.\n  It is percent-encoded more than 8 times.\n  A server URL is an https URL of a host and an optional port, or an http one to this machine, with nothing after."},
		{"http to another loopback address", "", nil, []string{"http://127.0.0.2:8080", srv.code(1, false)}, "the server http://127.0.0.2:8080 is http to a host other than localhost, 127.0.0.1 or [::1], which enrolment does not reach; use https"},
		{"the id in the environment", "", map[string]string{"QORY_ACCESS_KEY_ID": "ak_0123456789abcdef"}, []string{srv.URL, srv.code(1, false)}, "QORY_ACCESS_KEY_ID is set, and qory access-key enrol keeps the key in this machine's files, which it would contradict: unset it, or use --print"},
		{"the secret in the environment", "", map[string]string{"QORY_ACCESS_KEY_SECRET": newKey(t).Secret()}, []string{srv.URL, srv.code(1, false)}, "QORY_ACCESS_KEY_SECRET is set, and qory access-key enrol keeps the key in this machine's files, which it would contradict: unset it, or use --print"},
		{"all three in the environment", "", map[string]string{"QORY_ACCESS_KEY_ID": "ak_0123456789abcdef", "QORY_ACCESS_KEY_SECRET": newKey(t).Secret(), "QORY_APIARY_PUBLIC_KEY": `[{"alg":"ed25519","public_key":"` + srv.signer.PublicKey().String() + `"}]`}, []string{srv.URL, srv.code(1, false)}, "QORY_ACCESS_KEY_ID, QORY_ACCESS_KEY_SECRET and QORY_APIARY_PUBLIC_KEY are set, and qory access-key enrol keeps the key in this machine's files, which they would contradict: unset them, or use --print"},
		{"the pin in the environment", "", map[string]string{"QORY_APIARY_PUBLIC_KEY": `[{"alg":"ed25519","public_key":"` + srv.signer.PublicKey().String() + `"}]`}, []string{srv.URL, srv.code(1, false)}, "QORY_APIARY_PUBLIC_KEY is set, and qory access-key enrol keeps the key"},
	} {
		os.RemoveAll(string(configDir()))
		if c.file != "" {
			writeFile(t, foragerFile(), c.file)
		}
		for k, v := range c.env {
			t.Setenv(k, v)
		}
		_, err := run(t, append([]string{"access-key", "enrol"}, c.args...)...)
		if cmd.ExitCode(err) != cmd.ExitInput || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, want %q", c.name, err, c.want)
		}
		for k := range c.env {
			t.Setenv(k, "")
		}
		dir := configDir()
		for _, name := range []string{foragerdir.SecretFile, foragerdir.NewSecretFile, foragerdir.MarkerFile, foragerdir.PendingFile} {
			if exists(dir.Path(name)) {
				t.Errorf("%s: %s was written", c.name, name)
			}
		}
	}
	if n := len(srv.sent()); n != 0 {
		t.Errorf("%d requests were sent", n)
	}

	// A run without a wall that is live: its lock is held.
	os.RemoveAll(string(configDir()))
	writeFile(t, foragerFile(), "session:\n  instance:\n    name: build-01\n")
	lock, err := configDir().LockRun("0191f2a4-3c5e-7b8d-9e0f-1a2b3c4d5e6f", false)
	if err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"enrol", srv.URL, srv.code(1, false)}, {"enrol", "--print", srv.URL, srv.code(1, false)}} {
		out, err := run(t, append([]string{"access-key"}, args...)...)
		if cmd.ExitCode(err) != cmd.ExitInput || !strings.Contains(err.Error(), "a run without a wall is running on this machine (0191f2a4-3c5e-7b8d-9e0f-1a2b3c4d5e6f): it must end before a key is made") {
			t.Errorf("%v: %v\n%s", args, err, out)
		}
	}
	if exists(configDir().Path(foragerdir.SecretFile)) || exists(configDir().Path(foragerdir.NewSecretFile)) || len(srv.sent()) != 0 {
		t.Error("a key was made while an unwalled run was live")
	}
	lock.Release()
}

// TestEnrolRetriesWithTheSameKey is an answer that does not verify, an unsigned 429
// and a signed 201 under another key, and then the same code again: each keeps the new
// secret in access-key-secret.new and the pending enrolment, writes no access-key-secret
// and nothing into forager.yaml, and the retry sends the same public key. Another code then is refused and keeps the enrolled
// key.
func TestEnrolRetriesWithTheSameKey(t *testing.T) {
	emptyDir(t)
	srv := newEnrolServer(t)
	writeFile(t, foragerFile(), "session:\n  instance:\n    name: build-01\n")
	code := srv.code(3, false)
	dir := configDir()
	for _, c := range []struct {
		name   string
		status int
		body   []byte
		signBy *accesskey.Key
		want   string
	}{
		{"unsigned 429", http.StatusTooManyRequests, []byte(`{"error":"rate_limited"}`), nil, "the server did not enrol the key (HTTP 429, unsigned); try again later"},
		{"unsigned 400", http.StatusBadRequest, []byte(`{"error":"invalid_request"}`), nil, "(HTTP 400, unsigned)"},
		{"signed by another key", http.StatusCreated, nil, newKey(t), "(HTTP 201, unsigned)"},
		{"a signed 409 under another key", http.StatusConflict, []byte(`{"error":"key_limit","apiary_public_key":[{"alg":"ed25519","public_key":"` + srv.signer.PublicKey().String() + `"}]}`), newKey(t), "(HTTP 409, unsigned)"},
	} {
		srv.status, srv.body, srv.signBy = c.status, c.body, c.signBy
		_, err := run(t, "access-key", "enrol", srv.URL, code)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v", c.name, err)
		}
		if exists(dir.Path(foragerdir.SecretFile)) || !exists(dir.Path(foragerdir.NewSecretFile)) || !exists(dir.Path(foragerdir.PendingFile)) || movedAside(t) != 0 {
			t.Errorf("%s: the new secret or the pending enrolment is gone, or access-key-secret was written", c.name)
		}
		if got := readForagerFile(t); got != "session:\n  instance:\n    name: build-01\n" {
			t.Errorf("%s: forager.yaml changed:\n%s", c.name, got)
		}
	}
	srv.status, srv.body, srv.signBy = http.StatusCreated, nil, srv.signer
	head, fingerprint, _ := strings.Cut(code, ".")
	out, err := run(t, "access-key", "enrol", srv.URL, strings.ToLower(head)+"."+fingerprint)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	wants(t, out, "this code was tried within the last 15 minutes: retrying with the key made for it")
	sent := srv.sent()
	for _, r := range sent[1:] {
		if r.PublicKey != sent[0].PublicKey {
			t.Fatal("a retry sent another key")
		}
	}
	if heldKey(t).PublicKey().String() != sent[0].PublicKey {
		t.Error("access-key-secret holds another key")
	}
	if _, err := run(t, "access-key", "enrol", srv.URL, srv.code(4, false)); cmd.ExitCode(err) != cmd.ExitInput || !strings.Contains(err.Error(), keyHere(srv.URL)) {
		t.Errorf("another code: %v", err)
	}
	if len(srv.sent()) != len(sent) || heldKey(t).PublicKey().String() != sent[0].PublicKey || movedAside(t) != 0 {
		t.Error("another code replaced the enrolled key")
	}
}

// keyHere is the refusal of an enrolment with server on a machine that holds a key,
// after the path of access-key-secret.
func keyHere(server string) string {
	return " already holds this machine's access key secret: to move this machine to a new key, run qory access-key enrol --replace " + server + " <code>; for a key kept elsewhere, use --print"
}

// TestEnrolNeverReplacesTheKey is a successful enrolment, then the same command again,
// another code, and the same code once its 15 minutes are over: each is refused before
// it makes a key or sends anything, and names access-key-secret; the secret, Forager
// file and the rest of the directory stay as they are, and nothing is moved aside.
func TestEnrolNeverReplacesTheKey(t *testing.T) {
	emptyDir(t)
	srv := newEnrolServer(t)
	writeFile(t, foragerFile(), "session:\n  instance:\n    name: build-01\n")
	code := srv.code(1, false)
	out, err := run(t, "access-key", "enrol", srv.URL, code)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	dir := configDir()
	key := heldKey(t)
	expired := func() {
		normal, err := accesskey.NormaliseCode(code)
		if err != nil {
			t.Fatal(err)
		}
		if err := dir.WritePending(normal, key.PublicKey(), time.Now().Add(-foragerdir.PendingFor-time.Minute)); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range []struct {
		name  string
		setup func()
		code  string
	}{
		{"the same command again", func() {}, code},
		{"another code", func() {}, srv.code(2, false)},
		{"the same code after its 15 minutes", expired, code},
	} {
		c.setup()
		before := snapshot(t, string(dir))
		_, err := run(t, "access-key", "enrol", srv.URL, c.code)
		if cmd.ExitCode(err) != cmd.ExitInput || err.Error() != dir.Path(foragerdir.SecretFile)+keyHere(srv.URL) {
			t.Errorf("%s: %v", c.name, err)
		}
		after := snapshot(t, string(dir))
		delete(after, filepath.Join("locks", foragerdir.KeyLock))
		delete(before, filepath.Join("locks", foragerdir.KeyLock))
		for p, v := range after {
			if before[p] != v {
				t.Errorf("%s: %s changed", c.name, p)
			}
		}
		if len(after) != len(before) {
			t.Errorf("%s: files before %v, after %v", c.name, before, after)
		}
		if heldKey(t).PublicKey() != key.PublicKey() || movedAside(t) != 0 {
			t.Errorf("%s: the key was replaced", c.name)
		}
		if n := len(srv.sent()); n != 1 {
			t.Errorf("%s: %d enrolments sent", c.name, n)
		}
	}
}

// TestEnrolAfterARefusal is a key_limit, after which the same code succeeds with the
// same key, and a 401, after which the secret made for the code is moved aside and
// another code enrols a new key.
func TestEnrolAfterARefusal(t *testing.T) {
	emptyDir(t)
	srv := newEnrolServer(t)
	writeFile(t, foragerFile(), "session:\n  instance:\n    name: build-01\n")
	srv.refusal("key_limit")
	if _, err := run(t, "access-key", "enrol", srv.URL, srv.code(1, false)); err == nil || !strings.Contains(err.Error(), "the node already holds two keys") {
		t.Fatalf("key_limit: %v", err)
	}
	srv.status, srv.body = http.StatusCreated, nil
	out, err := run(t, "access-key", "enrol", srv.URL, srv.code(1, false))
	if err != nil {
		t.Fatalf("the same code after key_limit: %v\n%s", err, out)
	}
	wants(t, out, "retrying with the key made for it", "enrolled as ak_0123456789abcdef")
	sent := srv.sent()
	if len(sent) != 2 || sent[1].PublicKey != sent[0].PublicKey || heldKey(t).PublicKey().String() != sent[0].PublicKey {
		t.Error("the same code after key_limit did not keep the key")
	}

	emptyDir(t)
	writeFile(t, foragerFile(), "session:\n  instance:\n    name: build-01\n")
	srv.status, srv.body = http.StatusUnauthorized, []byte(`{"error":"unauthorized"}`)
	if _, err := run(t, "access-key", "enrol", srv.URL, srv.code(2, false)); err == nil || !strings.Contains(err.Error(), "this code was used or has expired") {
		t.Fatalf("unauthorized: %v", err)
	}
	if exists(configDir().Path(foragerdir.SecretFile)) || exists(configDir().Path(foragerdir.NewSecretFile)) || movedAside(t) != 1 {
		t.Fatal("the secret made for the used code was not moved aside")
	}
	srv.status, srv.body = http.StatusCreated, nil
	out, err = run(t, "access-key", "enrol", srv.URL, srv.code(3, false))
	if err != nil {
		t.Fatalf("a new code after unauthorized: %v\n%s", err, out)
	}
	sent = srv.sent()
	if last := sent[len(sent)-1]; last.PublicKey == sent[len(sent)-2].PublicKey || heldKey(t).PublicKey().String() != last.PublicKey {
		t.Error("a new code after unauthorized did not make a new key")
	}
	wants(t, readForagerFile(t), "access_key_id: ak_0123456789abcdef")
}

// TestEnrolRetriesOnlyWithTheKeyMadeForTheCode is a key_limit, after which the key made
// for the code, in access-key-secret.new, is moved aside by hand and another key is put
// in access-key-secret by hand, before
// the same code is run again within its 15 minutes: the other key is this machine's
// key, so the same code is refused before it sends anything, as any other code would
// be, and the key is not moved aside.
func TestEnrolRetriesOnlyWithTheKeyMadeForTheCode(t *testing.T) {
	emptyDir(t)
	srv := newEnrolServer(t)
	writeFile(t, foragerFile(), "session:\n  instance:\n    name: build-01\n")
	dir := configDir()
	code := srv.code(1, false)
	srv.refusal("key_limit")
	if _, err := run(t, "access-key", "enrol", srv.URL, code); err == nil || !strings.Contains(err.Error(), "the node already holds two keys") {
		t.Fatalf("key_limit: %v", err)
	}
	if !exists(dir.Path(foragerdir.PendingFile)) {
		t.Fatal("key_limit ended the pending enrolment")
	}
	if err := os.Rename(dir.Path(foragerdir.NewSecretFile), dir.Path("kept-by-hand")); err != nil {
		t.Fatal(err)
	}
	if err := dir.WriteSecret(newKey(t)); err != nil {
		t.Fatal(err)
	}
	mine := heldKey(t)
	srv.status, srv.body = http.StatusUnauthorized, []byte(`{"error":"unauthorized"}`)
	out, err := run(t, "access-key", "enrol", srv.URL, code)
	if cmd.ExitCode(err) != cmd.ExitInput || err.Error() != dir.Path(foragerdir.SecretFile)+keyHere(srv.URL) {
		t.Errorf("the same code over another key: %v", err)
	}
	lacks(t, out, "retrying")
	if n := len(srv.sent()); n != 1 {
		t.Errorf("%d enrolments sent", n)
	}
	if heldKey(t).PublicKey() != mine.PublicKey() || movedAside(t) != 0 {
		t.Error("the machine's access key was moved or replaced")
	}
}

// TestEnrolActsOnTheRefusalsCode is each refusal of the server: unauthorized and a
// signed key_invalid move the secret aside, end the pending enrolment and say a new
// code is needed; a signed key_limit keeps both and says the same command succeeds once
// a key is revoked. forager.yaml stays as it is.
func TestEnrolActsOnTheRefusalsCode(t *testing.T) {
	emptyDir(t)
	srv := newEnrolServer(t)
	dir := configDir()
	for i, c := range []struct {
		name  string
		setup func()
		keep  bool
		want  []string
	}{
		{"unauthorized", func() { srv.status, srv.body = http.StatusUnauthorized, []byte(`{"error":"unauthorized"}`) }, false, []string{
			"this code was used or has expired; if you did not use it, tell your administrator in Qory Apiary, who must revoke the key it enrolled. Enrolling needs a new code; the secret made for it was moved aside to " + dir.Path(foragerdir.OldPrefix),
			"(enrolment: the code was used, has expired or was cancelled: unauthorized (status 401))"}},
		{"key_invalid", func() { srv.refusal("key_invalid", "public_key") }, false, []string{
			"the server refused the key (public_key). Enrolling needs a new code; the secret made for it was moved aside to "}},
		{"key_limit", func() { srv.refusal("key_limit") }, true, []string{
			"the node already holds two keys: once an owner or administrator in Qory Apiary has revoked one, the same command, run within the code's 15 minutes, succeeds"}},
	} {
		os.RemoveAll(string(dir))
		writeFile(t, foragerFile(), "session:\n  instance:\n    name: build-01\n")
		c.setup()
		_, err := run(t, "access-key", "enrol", srv.URL, srv.code(byte(i), false))
		if err == nil || cmd.ExitCode(err) == cmd.ExitInput {
			t.Fatalf("%s: %v", c.name, err)
		}
		wants(t, err.Error(), c.want...)
		if exists(dir.Path(foragerdir.SecretFile)) || exists(dir.Path(foragerdir.NewSecretFile)) != c.keep || exists(dir.Path(foragerdir.PendingFile)) != c.keep || (movedAside(t) == 1) == c.keep {
			t.Errorf("%s: secret %v, new secret %v, pending %v, moved aside %d", c.name, exists(dir.Path(foragerdir.SecretFile)), exists(dir.Path(foragerdir.NewSecretFile)), exists(dir.Path(foragerdir.PendingFile)), movedAside(t))
		}
		if got := readForagerFile(t); got != "session:\n  instance:\n    name: build-01\n" {
			t.Errorf("%s: forager.yaml changed:\n%s", c.name, got)
		}
	}
}

// TestEnrolRateLimitedKeepsTheKey is the server's signed 429, rate_limited: the same
// command later retries, so the secret and the pending enrolment stay, and Forager
// file is not changed; with --print the text is the same. An unsigned 429 is an answer
// that does not verify, as any other.
func TestEnrolRateLimitedKeepsTheKey(t *testing.T) {
	emptyDir(t)
	srv := newEnrolServer(t)
	dir := configDir()
	writeFile(t, foragerFile(), "session:\n  instance:\n    name: build-01\n")
	srv.status, srv.body, srv.signBy = http.StatusTooManyRequests, []byte(`{"error":"rate_limited"}`), nil
	_, err := run(t, "access-key", "enrol", srv.URL, srv.code(1, false))
	if want := "the server did not enrol the key (HTTP 429, unsigned); try again later (enrolment: answer_unsigned (status 429))"; err == nil || err.Error() != want {
		t.Errorf("an unsigned 429: %v, want %q", err, want)
	}
	if !exists(dir.Path(foragerdir.NewSecretFile)) || !exists(dir.Path(foragerdir.PendingFile)) || movedAside(t) != 0 {
		t.Error("an unsigned 429: the secret or the pending enrolment is gone")
	}
	srv.status, srv.body, srv.signBy = http.StatusTooManyRequests, []byte(`{"error":"rate_limited","apiary_public_key":`+srv.keys()+`}`), srv.signer
	_, err = run(t, "access-key", "enrol", srv.URL, srv.code(1, false))
	const want = "the server refused the attempt: this code was tried too often; run the same command again later, within the code's 15 minutes (rate_limited)"
	if err == nil || cmd.ExitCode(err) == cmd.ExitInput || err.Error() != want {
		t.Errorf("a signed 429: %v, want %q", err, want)
	}
	if !exists(dir.Path(foragerdir.NewSecretFile)) || !exists(dir.Path(foragerdir.PendingFile)) || movedAside(t) != 0 {
		t.Error("a signed 429: the secret or the pending enrolment is gone")
	}
	if got := readForagerFile(t); got != "session:\n  instance:\n    name: build-01\n" {
		t.Errorf("forager.yaml changed:\n%s", got)
	}
	if _, _, err := runSplit(t, "", "access-key", "enrol", "--print", srv.URL, srv.code(2, false)); err == nil || err.Error() != want {
		t.Errorf("a signed 429 with --print: %v, want %q", err, want)
	}
}

// TestEnrolAfterTheWorkspaceKeysAreRemoved is a forager.yaml that still holds a
// workspace access key: enrol refuses it, and the refusal says to remove the keys
// first, since enrol reads the file too. Once they are removed and the server section
// keeps only its URL, the same command enrols.
func TestEnrolAfterTheWorkspaceKeysAreRemoved(t *testing.T) {
	emptyDir(t)
	srv := newEnrolServer(t)
	for i, c := range []struct{ keys, want string }{
		{"    access_key: ak_f1xt0re000000000\n    secret: qak_AQIDBAUGBwgJCgsMDQ4PEBESExQVFhcYGRobHB0eHyA\n", "Remove gateway.server.access_key and gateway.server.secret from forager.yaml.\n  gateway.server.access_key is a workspace access key, which servers no longer accept.\n  Then connect this machine as a node: run qory access-key enrol <server> <code>"},
		{"    secret: qak_AQIDBAUGBwgJCgsMDQ4PEBESExQVFhcYGRobHB0eHyA\n", "Remove gateway.server.access_key and gateway.server.secret from forager.yaml.\n  gateway.server.secret is a workspace access key's secret, which servers no longer accept.\n  Then connect this machine as a node: run qory access-key enrol <server> <code>"},
	} {
		os.RemoveAll(string(configDir()))
		writeFile(t, foragerFile(), "gateway:\n  server:\n    url: "+srv.URL+"\n"+c.keys+"session:\n  instance:\n    name: build-01\n")
		_, err := run(t, "access-key", "enrol", srv.URL, srv.code(byte(i), false))
		if err == nil || cmd.ExitCode(err) != cmd.ExitInput {
			t.Fatalf("%d: %v", i, err)
		}
		wants(t, err.Error(), c.want, "is in "+foragerFile())
		if exists(configDir().Path(foragerdir.SecretFile)) || exists(configDir().Path(foragerdir.NewSecretFile)) {
			t.Errorf("%d: a key was made", i)
		}
	}
	if len(srv.sent()) != 0 {
		t.Fatalf("sent %+v", srv.sent())
	}
	writeFile(t, foragerFile(), "gateway:\n  server:\n    url: "+srv.URL+"\nsession:\n  instance:\n    name: build-01\n")
	out, err := run(t, "access-key", "enrol", srv.URL, srv.code(3, false))
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	wants(t, out, "enrolled as ak_0123456789abcdef", "wrote gateway.server.access_key_id and gateway.server.apiary_public_key to "+foragerFile())
	if len(srv.sent()) != 1 {
		t.Errorf("sent %d requests", len(srv.sent()))
	}
}

// TestEnrolRefusesAFixturePin is a server that signs with the Forager contract's
// published fixture signing key: its answer verifies, and qory refuses to pin it.
// --print, on a machine with a key of its own, says nothing was written, and no file of
// the directory changes. Without it, once that key is moved aside by hand, Forager
// file is left as it is, the secret made for the code is moved aside, the pending
// enrolment ends, and the message names the secret's new path.
func TestEnrolRefusesAFixturePin(t *testing.T) {
	emptyDir(t)
	srv := newEnrolServer(t)
	seed, err := base64.RawURLEncoding.DecodeString("QUJDREVGR0hJSktMTU5PUFFSU1RVVldYWVpbXF1eX2A")
	if err != nil {
		t.Fatal(err)
	}
	fixture, err := accesskey.NewKey(seed)
	if err != nil {
		t.Fatal(err)
	}
	srv.signer, srv.signBy = fixture, fixture
	writeFile(t, foragerFile(), "session:\n  instance:\n    name: build-01\n")
	own := newKey(t)
	writeSecret(t, own)
	dir := configDir()
	const refused = "the server's answer lists the Forager contract's published fixture key, whose secret anyone can read: it is no server to pin; "

	// --print writes nothing.
	before := snapshot(t, string(dir))
	out, errOut, err := runSplit(t, "", "access-key", "enrol", "--print", srv.URL, srv.code(2, false))
	if err == nil || err.Error() != refused+"nothing was written" {
		t.Errorf("--print: %v", err)
	}
	if strings.Contains(out, "QORY_") || strings.Contains(errOut, "QORY_ACCESS_KEY_SECRET=") {
		t.Errorf("--print printed the key:\n%s", out)
	}
	after := snapshot(t, string(dir))
	delete(after, "locks")
	delete(after, filepath.Join("locks", foragerdir.KeyLock))
	delete(before, "locks")
	delete(before, filepath.Join("locks", foragerdir.KeyLock))
	for p, v := range after {
		if before[p] != v {
			t.Errorf("--print: %s changed", p)
		}
	}
	if len(after) != len(before) {
		t.Errorf("--print: files before %v, after %v", before, after)
	}

	// Without --print, once the machine's own key is moved aside by hand, Forager
	// file stays and the secret made for the code is moved aside.
	if err := os.Rename(dir.Path(foragerdir.SecretFile), dir.Path("own-secret")); err != nil {
		t.Fatal(err)
	}
	out, errOut, enrolErr := runSplit(t, "", "access-key", "enrol", srv.URL, srv.code(1, false))
	if enrolErr == nil {
		t.Fatalf("enrolled:\n%s%s", out, errOut)
	}
	if strings.Contains(out, "QORY_") || strings.Contains(errOut, "QORY_ACCESS_KEY_SECRET=") {
		t.Errorf("printed the key:\n%s", out)
	}
	old, err := dir.OldSecrets()
	if err != nil || len(old) != 1 {
		t.Fatalf("moved aside %v, %v", old, err)
	}
	b, err := os.ReadFile(dir.Path(old[0]))
	if err != nil {
		t.Fatal(err)
	}
	k, err := foragerdir.ParseSecret(b)
	if err != nil {
		t.Fatal(err)
	}
	sent := srv.sent()
	if k.PublicKey().String() != sent[len(sent)-1].PublicKey {
		t.Fatal("the secret moved aside is not the one made for the code")
	}
	want := refused + "forager.yaml was not changed; the secret made for it was moved aside to " + dir.Path(old[0])
	if enrolErr.Error() != want {
		t.Errorf("the refusal\n%v\nwant\n%s", enrolErr, want)
	}
	if exists(dir.Path(foragerdir.SecretFile)) || exists(dir.Path(foragerdir.NewSecretFile)) || exists(dir.Path(foragerdir.PendingFile)) {
		t.Errorf("secret %v, new secret %v, pending %v", exists(dir.Path(foragerdir.SecretFile)), exists(dir.Path(foragerdir.NewSecretFile)), exists(dir.Path(foragerdir.PendingFile)))
	}
	if got := readForagerFile(t); got != "session:\n  instance:\n    name: build-01\n" {
		t.Errorf("forager.yaml changed:\n%s", got)
	}
}

// TestEnrolPrintWritesNothing is --print on a machine with a key of its own and a
// forager.yaml naming another server and pinning another key, which --print leaves
// aside: stdout is exactly the three settings, unquoted, the pin compact JSON of
// the keys the code carries; stderr says the rest; no file of the directory changes,
// and the machine's own key stays.
func TestEnrolPrintWritesNothing(t *testing.T) {
	emptyDir(t)
	srv := newEnrolServer(t)
	srv.rotate = true
	// The machine's own server and pin are another's: the key is for another machine.
	writeFile(t, foragerFile(), commentedForager+"  server:\n    url: https://apiary.example\n    access_key_id: ak_0000000000000000\n    apiary_public_key: "+pinLine(newKey(t))+"\n")
	own := newKey(t)
	writeSecret(t, own)
	dir := configDir()
	before := snapshot(t, string(dir))
	out, errOut, err := runSplit(t, "", "access-key", "enrol", "--print", srv.URL, srv.code(1, true))
	if err != nil {
		t.Fatalf("%v\n%s%s", err, out, errOut)
	}
	lines := strings.Split(strings.TrimSuffix(out, "\n"), "\n")
	if len(lines) != 3 || !strings.HasPrefix(lines[0], "QORY_ACCESS_KEY_ID=") || !strings.HasPrefix(lines[1], "QORY_ACCESS_KEY_SECRET=") || !strings.HasPrefix(lines[2], "QORY_APIARY_PUBLIC_KEY=") {
		t.Fatalf("stdout:\n%s", out)
	}
	if lines[0] != "QORY_ACCESS_KEY_ID=ak_0123456789abcdef" {
		t.Errorf("the id line %q", lines[0])
	}
	key, err := foragerdir.ParseSecret([]byte(strings.TrimPrefix(lines[1], "QORY_ACCESS_KEY_SECRET=")))
	if err != nil || key.PublicKey().String() != srv.sent()[0].PublicKey {
		t.Errorf("the secret printed is not the key sent: %v", err)
	}
	want := `QORY_APIARY_PUBLIC_KEY=[{"alg":"ed25519","public_key":"` + srv.signer.PublicKey().String() + `"},{"alg":"ed25519","public_key":"` + srv.next.PublicKey().String() + `"}]`
	if lines[2] != want {
		t.Errorf("the pin line %q, want %q", lines[2], want)
	}
	pin, err := accesskey.ParsePin([]byte(strings.TrimPrefix(lines[2], "QORY_APIARY_PUBLIC_KEY=")))
	if err != nil || len(pin) != 2 {
		t.Errorf("the pin printed does not read: %v", err)
	}
	wants(t, errOut, "access key fingerprint "+key.Fingerprint(), "enrolled as ak_0123456789abcdef in the node nd_0123456789abcdef", "stored secrets: no", "the key is active: runs can start",
		"Only QORY_ACCESS_KEY_SECRET belongs in the starter's secret store; QORY_ACCESS_KEY_ID and QORY_APIARY_PUBLIC_KEY are plain settings. No key or setting was written on this machine.")
	if strings.Contains(errOut, key.Secret()) {
		t.Error("stderr carries the secret")
	}
	after := snapshot(t, string(dir))
	delete(after, "locks")
	delete(after, filepath.Join("locks", foragerdir.KeyLock))
	delete(before, "locks")
	for p, v := range after {
		if before[p] != v {
			t.Errorf("%s changed", p)
		}
	}
	if len(after) != len(before) {
		t.Errorf("files before %v, after %v", before, after)
	}
	if heldKey(t).PublicKey() != own.PublicKey() {
		t.Error("the machine's own key changed")
	}

	// A lost answer cannot be retried.
	srv.status, srv.body, srv.signBy = http.StatusServiceUnavailable, []byte(`{}`), nil
	_, _, err = runSplit(t, "", "access-key", "enrol", "--print", srv.URL, srv.code(2, false))
	if err == nil || !strings.Contains(err.Error(), "(HTTP 503, unsigned); try again later; a --print enrolment cannot be retried: get a new code, and have your administrator in Qory Apiary revoke the key ") || !strings.Contains(err.Error(), " should it have been enrolled (") {
		t.Errorf("a lost answer: %v", err)
	}

	// The variables are a CI's own business with --print, on a machine whose forager.yaml
	// sets no server.
	srv.status, srv.body, srv.signBy = http.StatusCreated, nil, srv.signer
	writeFile(t, foragerFile(), commentedForager)
	t.Setenv("QORY_ACCESS_KEY_ID", "ak_0123456789abcdef")
	if _, _, err := runSplit(t, "", "access-key", "enrol", "--print", srv.URL, srv.code(3, false)); err != nil {
		t.Errorf("--print with QORY_ACCESS_KEY_ID set: %v", err)
	}
}

// TestEnrolPrintLeavesTheServerSectionUnread is --print on a machine whose forager.yaml
// sets gateway.server.access_key_id and the pin while QORY_ACCESS_KEY_ID and
// QORY_APIARY_PUBLIC_KEY are set too, which stops a run on a value set in both: the
// key is for another machine, so the server section is not read, and the enrolment
// succeeds under session.instance.name. A file that is not YAML still stops it.
func TestEnrolPrintLeavesTheServerSectionUnread(t *testing.T) {
	emptyDir(t)
	srv := newEnrolServer(t)
	writeFile(t, foragerFile(), commentedForager+"  server:\n    url: https://apiary.example\n    access_key_id: ak_0000000000000000\n    apiary_public_key: "+pinLine(newKey(t))+"\n")
	t.Setenv("QORY_ACCESS_KEY_ID", "ak_0123456789abcdef")
	t.Setenv("QORY_APIARY_PUBLIC_KEY", `[{"alg":"ed25519","public_key":"`+srv.signer.PublicKey().String()+`"}]`)
	out, errOut, err := runSplit(t, "", "access-key", "enrol", "--print", srv.URL, srv.code(1, false))
	if err != nil {
		t.Fatalf("--print with the server section and the variables both set: %v\n%s", err, errOut)
	}
	if !strings.HasPrefix(out, "QORY_ACCESS_KEY_ID=ak_0123456789abcdef\n") {
		t.Errorf("stdout:\n%s", out)
	}
	if sent := srv.sent(); len(sent) != 1 || sent[0].Name != "build-01" {
		t.Errorf("the enrolment sent %+v; want the name build-01", sent)
	}

	writeFile(t, foragerFile(), "session:\n  instance: [build-01\n")
	_, _, err = runSplit(t, "", "access-key", "enrol", "--print", srv.URL, srv.code(2, false))
	if cmd.ExitCode(err) != cmd.ExitInput || !strings.Contains(err.Error(), "The file is "+foragerFile()+".") {
		t.Errorf("--print with a forager.yaml that is not YAML: %v", err)
	}
	if n := len(srv.sent()); n != 1 {
		t.Errorf("%d enrolments sent; a file that is not YAML sends none", n)
	}
}

// TestEnrolGoesThroughVia is qory access-key enrol --via: the enrolment goes to the
// gateway, over TLS checked against --via-ca-file, with its target unchanged, and the
// server gets it from the gateway; forager.yaml then names the gateway in
// gateway.server.via, its CA file as an absolute path, and the line says so. A later
// --replace goes through the gateway forager.yaml names. The flags are checked before a
// key is made, and a gateway whose certificate the system's roots do not trust is no
// way to the server.
func TestEnrolGoesThroughVia(t *testing.T) {
	dir := emptyDir(t)
	srv := newEnrolServer(t)
	g := newViaGateway(t, srv.URL)
	writeFile(t, foragerFile(), "apiVersion: qory.dev/v1alpha1\nsession:\n  instance:\n    name: build-01\n")
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"--via-ca-file", g.caFile}, "--via-ca-file needs --via, the gateway it is the trust of"},
		{[]string{"--via-certificate-sha256", "47DEQpj8HBSa+/TImW+5JCeuQeRkm5NMpJWZG3hSuFU="}, "--via-certificate-sha256 needs --via, the gateway it is the trust of"},
		{[]string{"--via", "http://gateway.example:8443"}, "Set --via to an https URL of a host and an optional port.\n  --via for http://gateway.example:8443 is not https.\n  A via URL is an https URL of a host and an optional port, with nothing after."},
		{[]string{"--via", "https://user:pass@gateway.example"}, "Set --via to an https URL of a host and an optional port.\n  --via for https://gateway.example contains user information.\n  A via URL is an https URL of a host and an optional port, with nothing after."},
		{[]string{"--via", g.URL, "--via-ca-file", filepath.Join(dir, "none.pem")}, "--via-ca-file " + filepath.Join(dir, "none.pem") + ": no such file or directory"},
		{[]string{"--via", g.URL, "--via-ca-file", foragerFile()}, "--via-ca-file " + foragerFile() + " holds no PEM certificate"},
		{[]string{"--via", g.URL, "--via-certificate-sha256", "pin"}, "--via-certificate-sha256 is not the SHA-256 of a public key in standard base64 with padding, 44 characters ending in ="},
	} {
		_, err := run(t, append(append([]string{"access-key", "enrol"}, c.args...), srv.URL, srv.code(1, false))...)
		if err == nil || err.Error() != c.want || cmd.ExitCode(err) != cmd.ExitInput {
			t.Errorf("%v: %v (exit %d)\nwant %q", c.args, err, cmd.ExitCode(err), c.want)
		}
	}
	if exists(configDir().Path(foragerdir.NewSecretFile)) || exists(configDir().Path(foragerdir.SecretFile)) || len(srv.sent()) != 0 {
		t.Fatal("a refused flag made a key or sent the enrolment")
	}

	_, err := run(t, "access-key", "enrol", "--via", g.URL, srv.URL, srv.code(1, false))
	if err == nil || !strings.Contains(err.Error(), "certificate") {
		t.Errorf("a gateway the system does not trust: %v", err)
	}
	if len(srv.sent()) != 0 {
		t.Fatal("the enrolment reached the server past an untrusted gateway")
	}

	t.Chdir(filepath.Dir(g.caFile))
	out, errOut, err := runSplit(t, "", "access-key", "enrol", "--via", g.URL, "--via-ca-file", filepath.Base(g.caFile), srv.URL, srv.code(2, false))
	if err != nil {
		t.Fatalf("%v\n%s%s", err, out, errOut)
	}
	wants(t, errOut, "wrote gateway.server.url, gateway.server.access_key_id, gateway.server.apiary_public_key, gateway.server.via.url and gateway.server.via.ca_file to "+foragerFile()+"\n")
	if relayed := g.relayed(); len(relayed) != 1 || relayed[0] != accesskey.EnrolmentPath || len(srv.sent()) != 1 {
		t.Errorf("the gateway relayed %v, and the server verified %d", relayed, len(srv.sent()))
	}
	wants(t, readForagerFile(t), "    via:\n      url: "+g.URL+"\n      ca_file: "+g.caFile+"\n")
	r, err := config.LoadForager()
	if err != nil {
		t.Fatal(err)
	}
	if r.Server.Via == nil || r.Server.Via.URL != g.URL || r.Server.Via.CAFile != g.caFile {
		t.Errorf("forager.yaml reads gateway.server.via as %+v", r.Server.Via)
	}

	out, errOut, err = runSplit(t, "", "access-key", "enrol", "--replace", srv.URL, srv.code(3, false))
	if err != nil {
		t.Fatalf("--replace: %v\n%s%s", err, out, errOut)
	}
	wants(t, errOut, "wrote gateway.server.access_key_id to "+foragerFile()+"\n")
	if relayed := g.relayed(); len(relayed) != 2 || len(srv.sent()) != 2 {
		t.Errorf("--replace: the gateway relayed %v, and the server verified %d", relayed, len(srv.sent()))
	}
	wants(t, readForagerFile(t), "    via:\n      url: "+g.URL+"\n      ca_file: "+g.caFile+"\n")
}

// TestEnrolViaNamesItsCertificate is qory access-key enrol --via with both
// --via-ca-file and --via-certificate-sha256: the line names each via key written.
func TestEnrolViaNamesItsCertificate(t *testing.T) {
	emptyDir(t)
	srv := newEnrolServer(t)
	g := newViaGateway(t, srv.URL)
	sum := sha256.Sum256(g.Certificate().RawSubjectPublicKeyInfo)
	pin := base64.StdEncoding.EncodeToString(sum[:])
	out, errOut, err := runSplit(t, "", "access-key", "enrol", "--via", g.URL, "--via-ca-file", g.caFile, "--via-certificate-sha256", pin, srv.URL, srv.code(1, false))
	if err != nil {
		t.Fatalf("%v\n%s%s", err, out, errOut)
	}
	wants(t, errOut, "wrote gateway.server.url, gateway.server.access_key_id, gateway.server.apiary_public_key, gateway.server.via.url, gateway.server.via.ca_file and gateway.server.via.certificate_sha256 to "+foragerFile()+"\n")
	wants(t, readForagerFile(t), "    via:\n      url: "+g.URL+"\n      ca_file: "+g.caFile+"\n      certificate_sha256: "+pin+"\n")
}
