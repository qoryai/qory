// Package membertest is a stand-in for Qory Apiary in tests of a member's calls: take,
// decide, hand back and the calls of a run that the member has.
package membertest

import (
	"bytes"
	"encoding/json"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/qoryai/forager/accesskey"
	"github.com/qoryai/integrations/contracts"
	"github.com/santhosh-tekuri/jsonschema/v6"
)

// KeyID is the id of the member key that the server knows, and NextKeyID that of the one after
// [Server.NewKey].
const (
	KeyID     = "ak_fedcba9876543210"
	NextKeyID = "ak_0123456789abcdef"
)

// Reply is one answer of the server.
type Reply struct {
	Status int
	Body   string
	Header http.Header
	// Unsigned leaves the signature out, as of a proxy before Qory Apiary.
	Unsigned bool
	// Lost closes the connection in place of an answer.
	Lost bool
	// Before, when set, runs before the answer.
	Before func()
	// Of, when set, gives the answer to the request, in place of this one.
	Of func(Request) Reply
}

// Request is one request that the server accepted: signed, new and in time.
type Request struct {
	Method, Path string
	Query        url.Values
	Body         []byte
	// Time is the time of the request, from its query, its body or its header.
	Time int64
}

// Server is the stand-in. It answers a request that is not signed with the member key, that
// it saw before or whose time is off with an unsigned 401. A request that breaks the
// contract in another way fails the test.
type Server struct {
	*httptest.Server
	// Signer signs the answers, and Client is the member key.
	Signer, Client *accesskey.Key

	t        testing.TB
	mu       sync.Mutex
	keyID    string
	replies  map[string][]Reply
	requests []Request
	seen     map[string]bool
	// single are the paths of next-session of the runs in the answers to take that are not shared.
	single map[string]bool
}

// New starts a server.
func New(t testing.TB) *Server {
	t.Helper()
	s := &Server{t: t, keyID: KeyID, Signer: key(t), Client: key(t), replies: map[string][]Reply{}, seen: map[string]bool{}, single: map[string]bool{}}
	s.Server = httptest.NewServer(http.HandlerFunc(s.serve))
	t.Cleanup(s.Close)
	return s
}

// NewKey replaces the member key, as a log-out and a new log-in do: its id is [NextKeyID].
func (s *Server) NewKey() {
	s.t.Helper()
	next := key(s.t)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.Client, s.keyID = next, NextKeyID
}

func key(t testing.TB) *accesskey.Key {
	t.Helper()
	k, err := accesskey.Generate()
	if err != nil {
		t.Fatal(err)
	}
	return k
}

// Pin is the public key of the server's answers, as a key's settings have it.
func (s *Server) Pin() json.RawMessage {
	return json.RawMessage(`[{"alg":"ed25519","public_key":"` + s.Signer.PublicKey().String() + `"}]`)
}

// Reply sets the answers to method and path, in order. The last one is for every later
// request too.
func (s *Server) Reply(method, path string, replies ...Reply) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.replies[method+" "+path] = replies
}

// Requests are the accepted requests of method to path, in order.
func (s *Server) Requests(method, path string) []Request {
	s.mu.Lock()
	defer s.mu.Unlock()
	var got []Request
	for _, r := range s.requests {
		if r.Method == method && r.Path == path {
			got = append(got, r)
		}
	}
	return got
}

// Later is a clock that is past the time of each accepted request, for a program that starts after
// another: two equal requests of one second have one signature, and the server refuses the second. A
// program with more than one in a second gives them the times of the next seconds.
func (s *Server) Later() func() time.Time {
	s.mu.Lock()
	defer s.mu.Unlock()
	newest := int64(0)
	for _, r := range s.requests {
		newest = max(newest, r.Time)
	}
	ahead := max(0, time.Until(time.Unix(newest+1, 0)))
	return func() time.Time { return time.Now().Add(ahead) }
}

// Fixture is the answer with status and the fixture name of the member contract, such as
// take-answer/run.json.
func Fixture(t testing.TB, status int, name string) Reply {
	t.Helper()
	return Reply{Status: status, Body: string(read(t, contracts.MemberFS, "fixtures/"+name))}
}

// RunFixture is [Fixture] for a fixture of the run contract.
func RunFixture(t testing.TB, status int, name string) Reply {
	t.Helper()
	return Reply{Status: status, Body: string(read(t, contracts.RunFS, "fixtures/"+name))}
}

func read(t testing.TB, from fs.FS, name string) []byte {
	t.Helper()
	b, err := fs.ReadFile(from, name)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func (s *Server) serve(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(r.Body)
	if err != nil {
		s.t.Errorf("%s %s: %v", r.Method, r.URL, err)
	}
	sig := r.Header.Get(accesskey.HeaderSignature)
	reply := s.answer(r, sig, body)
	if reply.Before != nil {
		reply.Before()
	}
	if reply.Lost {
		if c, _, err := http.NewResponseController(w).Hijack(); err == nil {
			c.Close()
		}
		return
	}
	for name, values := range reply.Header {
		w.Header()[name] = values
	}
	if !reply.Unsigned && reply.Status != http.StatusUnauthorized {
		w.Header().Set(accesskey.HeaderSignature, s.Signer.SignAnswer(accesskey.Answer{Status: reply.Status, RequestSignature: sig, Body: []byte(reply.Body)}))
	}
	w.WriteHeader(reply.Status)
	io.WriteString(w, reply.Body)
}

// answer checks the request and returns the next answer to it.
func (s *Server) answer(r *http.Request, sig string, body []byte) Reply {
	s.mu.Lock()
	defer s.mu.Unlock()
	refused := Reply{Status: http.StatusUnauthorized, Body: `{"error":"unauthorized"}`}
	signed := accesskey.Request{
		AccessKeyID: r.Header.Get(accesskey.HeaderAccessKeyID),
		InstanceID:  r.Header.Get(accesskey.HeaderInstanceID),
		Method:      r.Method,
		Target:      r.URL.RequestURI(),
		Timestamp:   r.Header.Get(accesskey.HeaderTimestamp),
	}
	if r.Method == http.MethodPost {
		signed.Body = body
	}
	if signed.AccessKeyID != s.keyID || s.seen[sig] || !s.Client.PublicKey().VerifyRequest(signed, sig) {
		return refused
	}
	s.seen[sig] = true
	if v := r.Header.Get("X-Qory-Contract-Version"); v != "1" {
		s.t.Errorf("%s %s has the contract version %q, want 1", r.Method, r.URL, v)
	}
	got := Request{Method: r.Method, Path: r.URL.EscapedPath(), Query: r.URL.Query(), Body: body}
	got.Time = s.checkTime(r, got)
	if d := time.Since(time.Unix(got.Time, 0)); d.Abs() > 5*time.Minute {
		return refused
	}
	s.requests = append(s.requests, got)
	name := r.Method + " " + got.Path
	replies := s.replies[name]
	if len(replies) == 0 || s.single[got.Path] {
		return Reply{Status: http.StatusNotFound, Body: `{"error":"not_found"}`}
	}
	if len(replies) > 1 {
		s.replies[name] = replies[1:]
	}
	if replies[0].Of != nil {
		return replies[0].Of(got)
	}
	if memberSchema(got.Path) == "take.schema.json" {
		s.noteRun(replies[0].Body)
	}
	return replies[0]
}

// noteRun reads from the answer to a take whether its run is shared: Qory Apiary answers 404 to a
// next-session of one that is not.
func (s *Server) noteRun(take string) {
	var answer struct {
		Run struct {
			ID        string `json:"run_id"`
			Documents struct {
				Shared bool `json:"shared_run"`
			} `json:"documents"`
		} `json:"run"`
	}
	_ = json.Unmarshal([]byte(take), &answer)
	s.single["/v1/runs/"+answer.Run.ID+"/next-session"] = !answer.Run.Documents.Shared
}

// checkTime checks the query and the body of a request, and returns its time.
func (s *Server) checkTime(r *http.Request, got Request) int64 {
	switch schema := memberSchema(got.Path); {
	case schema != "":
		if r.URL.RawQuery != "" {
			s.t.Errorf("%s %s has a query, want none", r.Method, r.URL)
		}
		s.checkBody(schema, got.Body)
		var doc struct{ Time time.Time }
		_ = json.Unmarshal(got.Body, &doc)
		return doc.Time.Unix()
	case r.Method == http.MethodPost:
		at, err := strconv.ParseInt(got.Query.Get("time"), 10, 64)
		if want := "session=" + got.Query.Get("session") + "&time=" + got.Query.Get("time"); err != nil || r.URL.RawQuery != want {
			s.t.Errorf("POST %s, want the query session=<n>&time=<seconds>", r.URL)
		}
		return at
	default:
		want := "session=" + got.Query.Get("session")
		if strings.HasPrefix(got.Path, "/v1/work-items/") {
			want = ""
		}
		if r.URL.RawQuery != want {
			s.t.Errorf("GET %s, want the query %q", r.URL, want)
		}
		at, _ := strconv.ParseInt(r.Header.Get(accesskey.HeaderTimestamp), 10, 64)
		return at
	}
}

// memberSchema is the schema of the body of a request to path, "" for a call of a run.
func memberSchema(path string) string {
	const items = "/v1/work-items/"
	if path == items+"take" {
		return "take.schema.json"
	}
	if strings.HasPrefix(path, items) && strings.HasSuffix(path, "/hand-back") {
		return "hand-back.schema.json"
	}
	if strings.HasPrefix(path, items) && strings.HasSuffix(path, "/decide") {
		return "decide.schema.json"
	}
	return ""
}

func (s *Server) checkBody(name string, body []byte) {
	schema, err := contracts.CompileMember(name)
	if err != nil {
		s.t.Error(err)
		return
	}
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(body))
	if err == nil {
		err = schema.Validate(doc)
	}
	if err != nil {
		s.t.Errorf("the body breaks %s: %v\n%s", name, err, body)
	}
}
