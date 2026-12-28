package cmd_test

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"log"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	xterm "github.com/charmbracelet/x/term"
	"github.com/creack/pty"
	"github.com/qoryai/forager/accesskey"
	"golang.org/x/sys/unix"

	"github.com/qoryai/qory/cmd"
	"github.com/qoryai/qory/internal/apiarydir"
	"github.com/qoryai/qory/internal/foragerdir"
)

// The person of the log-in tests.
const (
	loginEmail    = "dana@example.com"
	loginPassword = "correct horse <battery>"
	mailedCode    = "K7QM-2XVD"
)

// loginReply is one answer of a [loginServer] in place of its usual one.
type loginReply struct {
	status int
	body   string
	header map[string]string
	// lost closes the connection with no answer, once the server did its part.
	lost bool
}

// loginServer stands in for Qory Apiary's log-in: POST /v1/login/code and /v1/login, the
// enrolment of a member key and the signed GET /v1/member. It takes [loginPassword], and
// [mailedCode] with the attempt it returned last.
type loginServer struct {
	*httptest.Server
	enrol *enrolServer
	mu    sync.Mutex
	// replies are the next answers by path, before the usual ones.
	replies map[string][]loginReply
	// got are the bodies of the requests by path, and mails how many codes were asked for.
	got   map[string][]string
	mails int
	// member is the name of the member in GET /v1/member.
	member string
}

func newLoginServer(t *testing.T) *loginServer {
	t.Helper()
	emptyDir(t)
	t.Setenv("CODEX_HOME", t.TempDir())
	t.Cleanup(cmd.SetLoginPause(0))
	s := &loginServer{enrol: newEnrolServer(t), replies: map[string][]loginReply{}, got: map[string][]string{}, member: "dana"}
	s.enrol.kind = "member"
	s.Server = httptest.NewServer(http.HandlerFunc(s.serve))
	t.Cleanup(s.Close)
	return s
}

func (s *loginServer) serve(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	path := r.URL.Path
	b, _ := io.ReadAll(r.Body)
	s.got[path] = append(s.got[path], string(b))
	var reply *loginReply
	if q := s.replies[path]; len(q) > 0 {
		reply, s.replies[path] = &q[0], q[1:]
	}
	if reply != nil && !reply.lost {
		for k, v := range reply.header {
			w.Header().Set(k, v)
		}
		w.WriteHeader(reply.status)
		io.WriteString(w, reply.body)
		return
	}
	answer := httptest.NewRecorder()
	switch path {
	case "/v1/login/code":
		s.mails++
		answer.WriteString(`{"version":1,"attempt":"` + s.attempt() + `"}`)
	case "/v1/login":
		s.login(answer, b)
	case accesskey.EnrolmentPath:
		s.enrolKey(answer, b)
	case "/v1/member":
		s.whoami(answer, r)
	default:
		answer.WriteHeader(http.StatusNotFound)
	}
	if reply != nil {
		if c, _, err := http.NewResponseController(w).Hijack(); err == nil {
			c.Close()
		}
		return
	}
	for k, v := range answer.Header() {
		w.Header()[k] = v
	}
	w.WriteHeader(answer.Code)
	w.Write(answer.Body.Bytes())
}

// attempt is the attempt of the code asked for last.
func (s *loginServer) attempt() string { return strings.Repeat("a", s.mails) }

func (s *loginServer) login(w http.ResponseWriter, b []byte) {
	var req map[string]any
	_ = json.Unmarshal(b, &req)
	if req["email"] != loginEmail || (req["password"] != loginPassword && (req["code"] != mailedCode || req["attempt"] != s.attempt())) {
		w.WriteHeader(http.StatusUnauthorized)
		io.WriteString(w, `{"error":"unauthorized"}`)
		return
	}
	w.WriteHeader(http.StatusCreated)
	io.WriteString(w, `{"version":1,"enrolment_code":"`+s.enrol.code(byte(len(s.got["/v1/login"])), false)+`","member":"dana","added":1}`)
}

// enrolKey enrols a key as the enrolment server does, and answers the same code with the
// same key again.
func (s *loginServer) enrolKey(w http.ResponseWriter, b []byte) {
	var req accesskey.EnrolmentRequest
	_ = json.Unmarshal(b, &req)
	if sent := s.enrol.sent(); len(sent) > 0 && sent[len(sent)-1].Code == req.Code && sent[len(sent)-1].PublicKey == req.PublicKey {
		s.enrol.mu.Lock()
		delete(s.enrol.used, req.Code)
		delete(s.enrol.enrolled, req.PublicKey)
		s.enrol.mu.Unlock()
	}
	s.enrol.Config.Handler.ServeHTTP(w, httptest.NewRequest(http.MethodPost, accesskey.EnrolmentPath, strings.NewReader(string(b))))
}

func (s *loginServer) whoami(w http.ResponseWriter, r *http.Request) {
	sig := r.Header.Get(accesskey.HeaderSignature)
	req := accesskey.Request{
		AccessKeyID: r.Header.Get(accesskey.HeaderAccessKeyID),
		InstanceID:  r.Header.Get(accesskey.HeaderInstanceID),
		Method:      r.Method,
		Target:      r.URL.RequestURI(),
		Timestamp:   r.Header.Get(accesskey.HeaderTimestamp),
	}
	sent := s.enrol.sent()
	if len(sent) == 0 {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	if key, err := accesskey.ParsePublicKey(sent[len(sent)-1].PublicKey); err != nil || !key.VerifyRequest(req, sig) {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	body, _ := json.Marshal(map[string]any{"version": 1, "member": s.member, "computer": "dana-macbook"})
	w.Header().Set(accesskey.HeaderSignature, s.enrol.signer.SignAnswer(accesskey.Answer{Status: http.StatusOK, RequestSignature: sig, Body: body}))
	w.Write(body)
}

// reply queues answers to requests for path.
func (s *loginServer) reply(path string, replies ...loginReply) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.replies[path] = append(s.replies[path], replies...)
}

// requests are the bodies of the requests for path.
func (s *loginServer) requests(path string) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.got[path])
}

// keyDir is the directory of the member key.
func (s *loginServer) keyDir(t *testing.T) foragerdir.Dir {
	t.Helper()
	dir, _ := apiaryDirOf(t, s.URL)
	return foragerdir.Dir(filepath.Join(dir, apiarydir.MemberDirName))
}

// standInProgram writes a program into the directory bin that keeps its arguments in
// bin/<name>.log and one MCP entry in bin/<name>.entry. mcp add fails like Claude Code's
// when the entry is there and name is claude, and codex writes config.toml as Codex does.
// With a file bin/<name>.slow-<verb>, mcp <verb> takes a second before it does anything.
func standInProgram(t *testing.T, bin, name string) {
	t.Helper()
	script := `#!/bin/sh
echo "$*" >> "` + bin + `/` + name + `.log"
entry="` + bin + `/` + name + `.entry"
[ -e "` + bin + `/` + name + `.slow-$2" ] && /bin/sleep 1
case "$2" in
remove) [ -e "$entry" ] || { echo "No MCP server named qory" >&2; exit 1; }; /bin/rm "$entry" ;;
add) if [ ` + name + ` = claude ] && [ -e "$entry" ]; then echo "MCP server qory already exists in user config" >&2; exit 1; fi
  echo "$*" > "$entry"
  if [ ` + name + ` = codex ]; then
    printf '# mine\n\n[mcp_servers.qory]\ncommand = "%s"\nargs = ["%s", "%s", "%s"]\n\n[tui]\n' "$5" "$6" "$7" "$8" > "$CODEX_HOME/config.toml"
  fi ;;
esac
`
	if err := os.WriteFile(filepath.Join(bin, name), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
}

// standInPrograms makes a PATH of one directory with a stand-in for each of names.
func standInPrograms(t *testing.T, names ...string) string {
	t.Helper()
	bin := tempDir(t)
	for _, name := range names {
		standInProgram(t, bin, name)
	}
	t.Setenv("PATH", bin)
	return bin
}

// loginRun is one qory apiary login on a pseudo-terminal.
type loginRun struct {
	t      *testing.T
	person *os.File
	tty    *os.File
	shown  *output
	seen   int
	done   chan error
}

// startLogin starts qory apiary login for s with a pseudo-terminal as its input, its
// output and its errors.
func startLogin(t *testing.T, s *loginServer) *loginRun {
	t.Helper()
	person, tty, err := pty.Open()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { tty.Close(); person.Close() })
	l := &loginRun{t: t, person: person, tty: tty, shown: &output{}, done: make(chan error, 1)}
	go func() { _, _ = io.Copy(l.shown, person) }()
	root := cmd.Root()
	root.SetArgs([]string{"apiary", "login", s.URL})
	root.SetIn(tty)
	root.SetOut(tty)
	root.SetErr(tty)
	go func() { l.done <- root.Execute() }()
	return l
}

// expect waits until the terminal shows text after what was expected before.
func (l *loginRun) expect(text string) {
	l.t.Helper()
	for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(2 * time.Millisecond) {
		if at := strings.Index(l.shown.String()[l.seen:], text); at >= 0 {
			l.seen += at + len(text)
			return
		}
	}
	l.t.Fatalf("the terminal does not show %q; it shows:\n%s", text, l.shown.String())
}

// types waits for each prompt and types the line after it.
func (l *loginRun) types(promptsAndLines ...string) {
	l.t.Helper()
	for i := 0; i < len(promptsAndLines); i += 2 {
		l.expect(promptsAndLines[i])
		if _, err := l.person.WriteString(promptsAndLines[i+1] + "\n"); err != nil {
			l.t.Fatal(err)
		}
	}
}

// end waits for the command's end and returns what the terminal showed and the command's
// error. It fails the test when the terminal, the error or a file contains the password,
// or a file or the error the code from the email.
func (l *loginRun) end() (string, error) {
	l.t.Helper()
	var err error
	select {
	case err = <-l.done:
	case <-time.After(60 * time.Second):
		l.t.Fatalf("the log-in does not end; the terminal shows:\n%s", l.shown.String())
	}
	// What the command wrote reaches the other side in order: this mark is its end.
	io.WriteString(l.tty, "\x04")
	l.expect("\x04")
	text := strings.ReplaceAll(strings.TrimSuffix(l.shown.String(), "\x04"), "\r\n", "\n")
	if strings.Contains(text, loginPassword) || (err != nil && (strings.Contains(err.Error(), loginPassword) || strings.Contains(err.Error(), mailedCode))) {
		l.t.Errorf("the terminal or the error contains the password or the code: %v\n%s", err, text)
	}
	walk := filepath.WalkDir(os.Getenv("HOME"), func(path string, d fs.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() {
			return err
		}
		b, err := os.ReadFile(path)
		if strings.Contains(string(b), loginPassword) || strings.Contains(string(b), mailedCode) {
			l.t.Errorf("%s contains the password or the code", path)
		}
		return err
	})
	if walk != nil {
		l.t.Fatal(walk)
	}
	return text, err
}

// wantLoggedIn fails the test unless the directory of the member key has the key that the
// server enrolled last, private, and nothing of an enrolment that stopped.
func wantLoggedIn(t *testing.T, s *loginServer) {
	t.Helper()
	dir := s.keyDir(t)
	wantMode(t, string(dir), 0o700)
	for _, name := range []string{apiarydir.SecretFile, apiarydir.SettingsFile, foragerdir.InstanceFile} {
		wantMode(t, dir.Path(name), 0o600)
	}
	for _, name := range []string{foragerdir.NewSecretFile, foragerdir.PendingFile, foragerdir.AnswerFile} {
		wantNoFile(t, dir.Path(name))
	}
	sent := s.enrol.sent()
	if k, err := dir.ReadSecret(); err != nil || k.PublicKey().String() != sent[len(sent)-1].PublicKey {
		t.Errorf("access-key-secret is not the key the server enrolled last: %v", err)
	}
}

// wantLoginError fails the test when err is not want.
func wantLoginError(t *testing.T, err error, want string) {
	t.Helper()
	if err == nil || err.Error() != want {
		t.Errorf("the error is\n%v\nwant\n%s", err, want)
	}
}

const loggedInLines = "✓ Logged in as dana on dana-macbook\n✓ Added to Claude Code and Codex\n" + codexLine

// codexLine is the line of the SSH agent, which follows an add to Codex.
const codexLine = "✓ Codex now passes your SSH agent to qory\n"

// TestApiaryLogin logs in with the password, and runs again: the second run makes no new
// key and adds qory to both programs again.
func TestApiaryLogin(t *testing.T) {
	s := newLoginServer(t)
	bin := standInPrograms(t, "claude", "codex")
	l := startLogin(t, s)
	l.types("Email: ", loginEmail, "Password: ", loginPassword)
	text, err := l.end()
	if err != nil {
		t.Fatal(err)
	}
	if want := "Email: " + loginEmail + "\nPassword: \n" + loggedInLines; text != want {
		t.Errorf("the terminal shows\n%s\nwant\n%s", text, want)
	}
	wantLoggedIn(t, s)
	var sent map[string]any
	if err := json.Unmarshal([]byte(s.requests("/v1/login")[0]), &sent); err != nil || len(sent) != 4 || sent["version"] != float64(1) || sent["computer"] != s.enrol.sent()[0].Name {
		t.Errorf("the log-in sent the members %v", sent)
	}
	if text, err = startLogin(t, s).end(); err != nil || text != loggedInLines {
		t.Errorf("the second log-in: %v\n%s", err, text)
	}
	if n := len(s.requests("/v1/login")); n != 1 {
		t.Errorf("%d log-ins were sent, want 1", n)
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	config, err := os.ReadFile(filepath.Join(os.Getenv("CODEX_HOME"), "config.toml"))
	if want := "# mine\n\n[mcp_servers.qory]\ncommand = \"" + self + "\"\nargs = [\"apiary\", \"mcp\", \"" + s.URL + "\"]\nenv_vars = [\"SSH_AUTH_SOCK\"]\n\n[tui]\n"; err != nil || string(config) != want {
		t.Errorf("Codex's config.toml is\n%s\nwant\n%s", config, want)
	}
	entry := " -- " + self + " apiary mcp " + s.URL + "\n"
	for name, want := range map[string]string{
		"claude": strings.Repeat("mcp remove --scope user qory\nmcp add --scope user qory"+entry, 2),
		"codex":  strings.Repeat("mcp add qory"+entry, 2),
	} {
		if b, err := os.ReadFile(filepath.Join(bin, name+".log")); err != nil || string(b) != want {
			t.Errorf("%s ran with\n%s\nwant\n%s", name, b, want)
		}
	}
}

// TestApiaryLoginWithACodeByEmail presses Enter at the password, types a wrong code, gets
// a new one and logs in with it.
func TestApiaryLoginWithACodeByEmail(t *testing.T) {
	s := newLoginServer(t)
	standInPrograms(t, "claude", "codex")
	l := startLogin(t, s)
	l.types("Email: ", loginEmail, "Password: ", "wrong",
		"Wrong email or password. To get a code by email, press Enter at Password.\r\nPassword: ", "",
		"Code from the email: ", "XXXX-XXXX",
		"That code doesn't work. To get a new one, press Enter.\r\nCode from the email: ", "",
		"Code from the email: ", mailedCode)
	if text, err := l.end(); err != nil || !strings.HasSuffix(text, "Code from the email: "+mailedCode+"\n"+loggedInLines) {
		t.Errorf("%v\n%s", err, text)
	}
	wantLoggedIn(t, s)
	if n := len(s.requests("/v1/login/code")); n != 2 {
		t.Errorf("%d codes were asked for, want 2", n)
	}
}

// TestApiaryLoginRefused is each refusal of a log-in: the error, and no key.
func TestApiaryLoginRefused(t *testing.T) {
	const login, code = "/v1/login", "/v1/login/code"
	for _, c := range []struct {
		name, path string
		replies    []loginReply
		types      []string
		want       string
	}{
		{"wrong password three times", "", nil,
			[]string{"Password: ", "a", "Password: ", "b", "Password: ", "c"},
			"Check your email and password, then run this again."},
		{"wrong code three times", "", nil,
			[]string{"Password: ", "", "Code from the email: ", "a", "Code from the email: ", "b", "Code from the email: ", "c"},
			"Run this again to get a new code."},
		{"too many passwords", login, []loginReply{{status: 429, body: `{"error":"rate_limited"}`, header: map[string]string{"Retry-After": "61"}}},
			[]string{"Password: ", loginPassword},
			"Wait 2 minutes, then run this again: too many tries."},
		{"too many codes", code, []loginReply{{status: 429, body: `{"error":"rate_limited"}`, header: map[string]string{"Retry-After": "45"}}},
			[]string{"Password: ", ""},
			"Wait 45 seconds, then run this again: too many tries."},
		{"switched off since the check", login, []loginReply{{status: 404}},
			[]string{"Password: ", loginPassword},
			"Logging in from the terminal isn't available on <address>."},
		{"an email and a password that are too long", code, []loginReply{{status: 400, body: `{"error":"invalid_request"}`}},
			[]string{"Password: ", "", "Wrong email or password. To get a code by email, press Enter at Password.\r\nPassword: ", "b", "Password: ", "c"},
			"Check your email and password, then run this again."},
		{"a redirect", login, []loginReply{{status: 307, header: map[string]string{"Location": "/elsewhere"}}},
			[]string{"Password: ", loginPassword},
			"Try again in a few minutes, or update qory: <address> gave an answer that qory can't read (307)."},
		{"an answer with no code", login, []loginReply{{status: 201, body: `{"version":1,"member":"dana"}`}},
			[]string{"Password: ", loginPassword},
			"Try again in a few minutes, or update qory: <address> gave an answer that qory can't read (201)."},
		{"a server that does not work", login, []loginReply{{status: 502}, {status: 502}, {status: 502}},
			[]string{"Password: ", loginPassword},
			"Try again in a few minutes, or update qory: <address> gave an answer that qory can't read (502)."},
	} {
		t.Run(c.name, func(t *testing.T) {
			s := newLoginServer(t)
			bin := standInPrograms(t, "claude", "codex")
			s.reply(c.path, c.replies...)
			l := startLogin(t, s)
			l.types(append([]string{"Email: ", loginEmail}, c.types...)...)
			_, err := l.end()
			wantLoginError(t, err, strings.ReplaceAll(c.want, "<address>", s.URL))
			wantNoFile(t, s.keyDir(t).Path(apiarydir.SecretFile))
			wantNoFile(t, filepath.Join(bin, "codex.log"))
			if n := len(s.requests("/elsewhere")); n != 0 {
				t.Errorf("the redirect was followed %d times", n)
			}
		})
	}
}

// TestApiaryLoginWithNoMail asks for the password again where the server sends no email.
func TestApiaryLoginWithNoMail(t *testing.T) {
	s := newLoginServer(t)
	standInPrograms(t, "claude", "codex")
	s.reply("/v1/login/code", loginReply{status: 409, body: `{"error":"no_mail"}`})
	l := startLogin(t, s)
	l.types("Email: ", loginEmail, "Password: ", "",
		"This Qory Apiary sends no email. Set a password on your account page first.\r\nPassword: ", loginPassword)
	if _, err := l.end(); err != nil {
		t.Fatal(err)
	}
	wantLoggedIn(t, s)
}

// TestApiaryLoginAfterALostAnswer loses one answer of each call: the password and the
// enrolment are sent again, and a code from an email is replaced with a new one.
func TestApiaryLoginAfterALostAnswer(t *testing.T) {
	lost := loginReply{lost: true}
	t.Run("password", func(t *testing.T) {
		s := newLoginServer(t)
		standInPrograms(t, "claude", "codex")
		for _, path := range []string{"/v1/login", accesskey.EnrolmentPath} {
			s.reply(path, lost)
		}
		s.reply("/v1/member", lost, loginReply{status: 401}, lost)
		l := startLogin(t, s)
		l.types("Email: ", loginEmail, "Password: ", loginPassword)
		if _, err := l.end(); err != nil {
			t.Fatal(err)
		}
		wantLoggedIn(t, s)
		if sent := s.enrol.sent(); len(sent) != 2 || sent[0].PublicKey != sent[1].PublicKey {
			t.Errorf("%d enrolments, want 2 of one key", len(sent))
		}
	})
	t.Run("code", func(t *testing.T) {
		s := newLoginServer(t)
		standInPrograms(t, "claude", "codex")
		s.reply("/v1/login/code", lost)
		s.reply("/v1/login", lost)
		l := startLogin(t, s)
		l.types("Email: ", loginEmail, "Password: ", "", "Code from the email: ", mailedCode,
			"That code doesn't work. To get a new one, press Enter.\r\nCode from the email: ", "",
			"Code from the email: ", mailedCode)
		if _, err := l.end(); err != nil {
			t.Fatal(err)
		}
		wantLoggedIn(t, s)
		if a, b := len(s.requests("/v1/login")), len(s.requests("/v1/login/code")); a != 2 || b != 3 {
			t.Errorf("%d log-ins and %d codes were asked for, want 2 and 3", a, b)
		}
	})
}

// storeMemberKey stores a member key that s does not know.
func storeMemberKey(t *testing.T, s *loginServer) *accesskey.Key {
	t.Helper()
	root, err := apiarydir.Root()
	if err != nil {
		t.Fatal(err)
	}
	key := newKey(t)
	pin := json.RawMessage(`[{"alg":"ed25519","public_key":"` + s.enrol.signer.PublicKey().String() + `"}]`)
	if err := apiarydir.Write(root, apiarydir.KindMember, apiarydir.Settings{Server: s.URL, AccessKeyID: memberKeyID, ApiaryPublicKey: pin}, key); err != nil {
		t.Fatal(err)
	}
	return key
}

// TestApiaryLoginReplacesAKeyThatIsRefused finds a key that the server answers with 401:
// it stays while the person has not logged in, and moves aside once they have.
func TestApiaryLoginReplacesAKeyThatIsRefused(t *testing.T) {
	s := newLoginServer(t)
	standInPrograms(t, "claude", "codex")
	old := storeMemberKey(t, s)
	dir := s.keyDir(t)
	l := startLogin(t, s)
	l.types("Email: ", "\x04")
	if text, err := l.end(); !errors.Is(err, cmd.ErrReported) || strings.Contains(text, "Password") {
		t.Errorf("a log-in stopped at the email: %v\n%s", err, text)
	}
	if !dir.SameSecret(old) {
		t.Error("the old key is gone before the person logged in")
	}
	l = startLogin(t, s)
	l.types("Email: ", loginEmail, "Password: ", loginPassword)
	if _, err := l.end(); err != nil {
		t.Fatal(err)
	}
	wantLoggedIn(t, s)
	aside, _ := filepath.Glob(dir.Path(foragerdir.OldPrefix + "*"))
	if len(aside) != 1 {
		t.Fatalf("%d secrets are aside, want 1", len(aside))
	}
	wantMode(t, aside[0], 0o600)
	if b, _ := os.ReadFile(aside[0]); strings.TrimSpace(string(b)) != old.Secret() {
		t.Error("the secret aside is not the old key's")
	}
}

// TestApiaryLoginKeepsTheKeyWithoutAnAnswer finds a key and gets no usable answer about it:
// it asks nothing and keeps the key.
func TestApiaryLoginKeepsTheKeyWithoutAnAnswer(t *testing.T) {
	for _, c := range []struct {
		name  string
		reply loginReply
		want  string
	}{
		{"no answer", loginReply{lost: true}, "Check the address and your connection, then run this again: no answer from <address>.\nEOF."},
		{"503", loginReply{status: 503}, "Try again in a few minutes, or update qory: <address> gave an answer that qory can't read (503)."},
		{"404", loginReply{status: 404}, "Logging in from the terminal isn't available on <address>."},
	} {
		t.Run(c.name, func(t *testing.T) {
			s := newLoginServer(t)
			key := storeMemberKey(t, s)
			s.reply("/v1/member", c.reply, c.reply, c.reply)
			text, err := startLogin(t, s).end()
			wantLoginError(t, err, strings.ReplaceAll(c.want, "<address>", s.URL))
			if text != "" || !s.keyDir(t).SameSecret(key) {
				t.Errorf("the key is gone, or the terminal shows %q", text)
			}
		})
	}
}

// TestApiaryLoginChecksTheServerFirst finds no key and a server that takes no log-in: it
// asks for nothing.
func TestApiaryLoginChecksTheServerFirst(t *testing.T) {
	for _, c := range []struct {
		name  string
		reply loginReply
		want  string
	}{
		{"404", loginReply{status: 404}, "Logging in from the terminal isn't available on <address>."},
		{"no answer", loginReply{lost: true}, "Check the address and your connection, then run this again: no answer from <address>.\nEOF."},
		{"200", loginReply{status: 200}, "Try again in a few minutes, or update qory: <address> gave an answer that qory can't read (200)."},
	} {
		t.Run(c.name, func(t *testing.T) {
			s := newLoginServer(t)
			s.reply("/v1/member", c.reply, c.reply, c.reply)
			text, err := startLogin(t, s).end()
			wantLoginError(t, err, strings.ReplaceAll(c.want, "<address>", s.URL))
			if text != "" {
				t.Errorf("the terminal shows %q", text)
			}
		})
	}
}

// TestApiaryLoginWithAWrongClock is a computer whose clock is off. The enrolment's 401 is
// the clock's error, and so is a stored key's when the server's Date shows it: the key
// stays, and nothing is asked.
func TestApiaryLoginWithAWrongClock(t *testing.T) {
	const want = "Check this computer's clock, then run this again: the log-in was not accepted."
	t.Run("enrolment", func(t *testing.T) {
		s := newLoginServer(t)
		s.reply(accesskey.EnrolmentPath, loginReply{status: 401, body: `{"error":"unauthorized"}`})
		l := startLogin(t, s)
		l.types("Email: ", loginEmail, "Password: ", loginPassword)
		_, err := l.end()
		wantLoginError(t, err, want)
	})
	t.Run("stored key", func(t *testing.T) {
		s := newLoginServer(t)
		key := storeMemberKey(t, s)
		date := time.Now().Add(6 * time.Minute).UTC().Format(http.TimeFormat)
		s.reply("/v1/member", loginReply{status: 401, header: map[string]string{"Date": date}})
		text, err := startLogin(t, s).end()
		wantLoginError(t, err, want)
		if text != "" || !s.keyDir(t).SameSecret(key) {
			t.Errorf("the key is gone, or the terminal shows %q", text)
		}
	})
}

// TestApiaryLoginAfterAStop stops the enrolment after each of its steps. After the answer
// the next log-in finishes it and asks nothing; before, it asks again.
func TestApiaryLoginAfterAStop(t *testing.T) {
	for _, step := range []string{"answer", "secret", "settings", "pending"} {
		t.Run(step, func(t *testing.T) {
			s := newLoginServer(t)
			standInPrograms(t, "claude", "codex")
			restore := cmd.SetAfterStep(func(got string) error {
				if got == step {
					return errors.New("stopped here")
				}
				return nil
			})
			t.Cleanup(restore)
			l := startLogin(t, s)
			l.types("Email: ", loginEmail, "Password: ", loginPassword)
			if _, err := l.end(); err == nil {
				t.Fatal("the log-in did not stop")
			}
			restore()
			if text, err := startLogin(t, s).end(); err != nil || text != loggedInLines {
				t.Errorf("the next log-in: %v\n%s", err, text)
			}
			wantLoggedIn(t, s)
		})
	}
	t.Run("no answer", func(t *testing.T) {
		s := newLoginServer(t)
		standInPrograms(t, "claude", "codex")
		s.reply(accesskey.EnrolmentPath, loginReply{lost: true}, loginReply{lost: true}, loginReply{lost: true})
		for range 2 {
			l := startLogin(t, s)
			l.types("Email: ", loginEmail, "Password: ", loginPassword)
			_, err := l.end()
			if len(s.requests("/v1/login")) == 2 && err != nil {
				t.Fatal(err)
			}
		}
		wantLoggedIn(t, s)
	})
}

// TestApiaryLoginWithTooManyComputers is the enrolment's key_limit.
func TestApiaryLoginWithTooManyComputers(t *testing.T) {
	s := newLoginServer(t)
	s.enrol.refusal(accesskey.CodeKeyLimit)
	l := startLogin(t, s)
	l.types("Email: ", loginEmail, "Password: ", loginPassword)
	_, err := l.end()
	wantLoginError(t, err, "Log out a computer on your account page, then run this again: you are logged in on too many.")
}

// TestApiaryLoginShowsTypingAfterASignal stops the log-in at the password: the terminal
// shows what is typed again, and no error is printed.
func TestApiaryLoginShowsTypingAfterASignal(t *testing.T) {
	s := newLoginServer(t)
	l := startLogin(t, s)
	l.types("Email: ", loginEmail)
	l.expect("Password: ")
	shows := func() bool {
		state, err := xterm.GetState(l.tty.Fd())
		if err != nil {
			t.Fatal(err)
		}
		return state.Lflag&unix.ECHO != 0
	}
	if shows() {
		t.Error("the terminal shows the password")
	}
	if err := syscall.Kill(os.Getpid(), syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	if _, err := l.end(); !errors.Is(err, cmd.ErrReported) || cmd.ExitCode(err) != 1 {
		t.Errorf("the error is %v, exit %d", err, cmd.ExitCode(err))
	}
	if !shows() {
		t.Error("the terminal does not show what is typed after the signal")
	}
	if n := len(s.requests("/v1/login")); n != 0 {
		t.Errorf("%d log-ins were sent", n)
	}
}

// startLoginProcess starts qory apiary login for s as [startLogin] does, in a process of its
// own with attr.
func startLoginProcess(t *testing.T, s *loginServer, attr *syscall.SysProcAttr) (*loginRun, *exec.Cmd) {
	t.Helper()
	person, tty, err := pty.Open()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { tty.Close(); person.Close() })
	l := &loginRun{t: t, person: person, tty: tty, shown: &output{}}
	go func() { _, _ = io.Copy(l.shown, person) }()
	qory := exec.Command(os.Args[0])
	qory.Env = append(os.Environ(), "QORY_TEST_APIARY_LOGIN="+s.URL)
	qory.Stdin, qory.Stdout, qory.Stderr = tty, tty, tty
	qory.SysProcAttr = attr
	if err := qory.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = qory.Process.Kill() })
	return l, qory
}

// TestApiaryLoginStoppedWhileItAddsQory presses Ctrl-C while a program runs: that program
// gets its whole entry, and the next one is not started.
func TestApiaryLoginStoppedWhileItAddsQory(t *testing.T) {
	for _, c := range []struct {
		program, verb string
		lines         string
		exit          int
	}{
		{"claude", "remove", "✓ Added to Claude Code\n", 1},
		{"claude", "add", "✓ Added to Claude Code\n", 1},
		{"codex", "add", "✓ Added to Claude Code and Codex\n" + codexLine, 0},
	} {
		t.Run(c.program+" "+c.verb, func(t *testing.T) {
			s := newLoginServer(t)
			bin := standInPrograms(t, "claude", "codex")
			for _, name := range []string{"claude.entry", c.program + ".slow-" + c.verb} {
				if err := os.WriteFile(filepath.Join(bin, name), nil, 0o600); err != nil {
					t.Fatal(err)
				}
			}
			l, qory := startLoginProcess(t, s, &syscall.SysProcAttr{Setsid: true, Setctty: true})
			l.types("Email: ", loginEmail, "Password: ", loginPassword)
			started := func() bool {
				b, _ := os.ReadFile(filepath.Join(bin, c.program+".log"))
				return strings.Contains(string(b), "mcp "+c.verb)
			}
			for deadline := time.Now().Add(20 * time.Second); !started(); time.Sleep(2 * time.Millisecond) {
				if time.Now().After(deadline) {
					t.Fatalf("mcp %s does not start; the terminal shows\n%s", c.verb, l.shown.String())
				}
			}
			if _, err := l.person.WriteString("\x03"); err != nil {
				t.Fatal(err)
			}
			l.expect(strings.ReplaceAll(c.lines, "\n", "\r\n"))
			if err := qory.Wait(); qory.ProcessState.ExitCode() != c.exit {
				t.Errorf("the log-in ended with %v, want exit %d", err, c.exit)
			}
			if b, err := os.ReadFile(filepath.Join(bin, "claude.entry")); err != nil || !strings.HasSuffix(string(b), "apiary mcp "+s.URL+"\n") {
				t.Errorf("Claude Code's entry is %q: %v", b, err)
			}
			if c.program == "claude" {
				wantNoFile(t, filepath.Join(bin, "codex.log"))
			}
		})
	}
}

// TestApiaryLoginDropsAHalfTypedPassword stops the log-in with a SIGTERM in the middle of
// the password: the next program at the terminal does not read what was typed.
func TestApiaryLoginDropsAHalfTypedPassword(t *testing.T) {
	s := newLoginServer(t)
	l, qory := startLoginProcess(t, s, nil)
	person, tty := l.person, l.tty
	l.types("Email: ", loginEmail)
	l.expect("Password: ")
	if _, err := person.WriteString("half"); err != nil {
		t.Fatal(err)
	}
	if err := qory.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	if err := qory.Wait(); qory.ProcessState.ExitCode() != 1 {
		t.Errorf("the log-in ended with %v", err)
	}
	if _, err := person.WriteString("next\n"); err != nil {
		t.Fatal(err)
	}
	b := make([]byte, 100)
	if n, err := tty.Read(b); err != nil || string(b[:n]) != "next\n" {
		t.Errorf("the next program reads %q: %v", b[:n], err)
	}
}

// certificateServer is a TLS server whose certificate has a name with an escape sequence
// and a line break, and is for no address. Go checks the certificate, since a Mac's check
// has other errors.
func certificateServer(t *testing.T) string {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	cert := &x509.Certificate{SerialNumber: big.NewInt(1), NotAfter: time.Now().Add(time.Hour), DNSNames: []string{"a\x1b[2J\nb.example"}}
	der, err := x509.CreateCertificate(rand.Reader, cert, cert, key.Public(), key)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewUnstartedServer(http.NotFoundHandler())
	srv.TLS = &tls.Config{Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: key}}}
	srv.Config.ErrorLog = log.New(io.Discard, "", 0)
	srv.StartTLS()
	t.Cleanup(srv.Close)
	before := http.DefaultTransport
	http.DefaultTransport = &http.Transport{TLSClientConfig: &tls.Config{RootCAs: x509.NewCertPool()}}
	t.Cleanup(func() { http.DefaultTransport = before })
	return strings.Replace(srv.URL, "127.0.0.1", "localhost", 1)
}

// TestACertificatesNamesAreCleaned prints the error of a certificate that is for another
// name, from each command that sends to Qory Apiary.
func TestACertificatesNamesAreCleaned(t *testing.T) {
	const cause = "certificate is valid for a<U+001B>[2J b.example, not localhost"
	t.Run("log-in", func(t *testing.T) {
		s := newLoginServer(t)
		s.URL = certificateServer(t)
		text, err := startLogin(t, s).end()
		wantLoginError(t, err, "Check the address and your connection, then run this again: no answer from "+s.URL+".\ntls: failed to verify certificate: x509: "+cause+".")
		if text != "" {
			t.Errorf("the terminal shows %q", text)
		}
	})
	for _, c := range []struct {
		name string
		args func(t *testing.T) []string
	}{
		{"apiary enrol", func(t *testing.T) []string {
			emptyDir(t)
			s := newEnrolServer(t)
			s.kind = apiarydir.KindMember
			return []string{"apiary", "enrol", certificateServer(t), s.code(1, false)}
		}},
		{"apiary run list", func(t *testing.T) []string {
			emptyDir(t)
			storeDiagnosticsKey(t, certificateServer(t), json.RawMessage(newEnrolServer(t).keys()), newKey(t))
			return []string{"apiary", "run", "list"}
		}},
		{"access-key enrol", func(t *testing.T) []string {
			emptyDir(t)
			return []string{"access-key", "enrol", certificateServer(t), newEnrolServer(t).code(1, false)}
		}},
		{"access-key enrol --print", func(t *testing.T) []string {
			emptyDir(t)
			return []string{"access-key", "enrol", "--print", certificateServer(t), newEnrolServer(t).code(1, false)}
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			_, _, err := runApart(t, c.args(t)...)
			if err == nil || !strings.Contains(err.Error(), cause) || strings.Contains(err.Error(), "\x1b") {
				t.Errorf("the error is %q", err)
			}
		})
	}
}

// TestApiaryLoginNeedsATerminal runs the log-in with pipes: it sends nothing.
func TestApiaryLoginNeedsATerminal(t *testing.T) {
	s := newLoginServer(t)
	storeMemberKey(t, s)
	_, _, err := runApart(t, "apiary", "login", s.URL)
	wantLoginError(t, err, "Run this in your own terminal.")
	if n := len(s.requests("/v1/member")); n != 0 {
		t.Errorf("%d requests were sent", n)
	}
}

// TestApiaryLoginCleansTheServersText prints a member's name with an escape sequence.
func TestApiaryLoginCleansTheServersText(t *testing.T) {
	s := newLoginServer(t)
	standInPrograms(t, "claude", "codex")
	s.member = "da\x1b[2Jna\n✓"
	l := startLogin(t, s)
	l.types("Email: ", loginEmail, "Password: ", loginPassword)
	if text, err := l.end(); err != nil || !strings.Contains(text, "✓ Logged in as da<U+001B>[2Jna ✓ on dana-macbook\n") {
		t.Errorf("%v\n%s", err, text)
	}
}

// TestApiaryLoginConnectsThePrograms is a computer with one of the programs, with none,
// and with one that fails.
func TestApiaryLoginConnectsThePrograms(t *testing.T) {
	for _, c := range []struct {
		name     string
		programs []string
		fails    string
		line     string
		want     string
	}{
		{"Claude Code alone", []string{"claude"}, "", "✓ Added to Claude Code\n", ""},
		{"Codex alone", []string{"codex"}, "", "✓ Added to Codex\n" + codexLine, ""},
		{"none", nil, "", "", "Claude Code or Codex not found. Install one, then run this again."},
		{"Claude Code fails", []string{"codex"}, "claude", "✓ Added to Codex\n" + codexLine, "Fix this in Claude Code, then run this again: Error: the settings do not read line 2"},
	} {
		t.Run(c.name, func(t *testing.T) {
			s := newLoginServer(t)
			bin := standInPrograms(t, c.programs...)
			if c.fails != "" {
				if err := os.WriteFile(filepath.Join(bin, c.fails), []byte("#!/bin/sh\necho 'Error: the settings do not read'\necho 'line 2' >&2\nexit 1\n"), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			l := startLogin(t, s)
			l.types("Email: ", loginEmail, "Password: ", loginPassword)
			text, err := l.end()
			if !strings.HasSuffix(text, "✓ Logged in as dana on dana-macbook\n"+c.line) {
				t.Errorf("the terminal shows\n%s", text)
			}
			if c.want == "" && err != nil {
				t.Error(err)
			}
			if c.want != "" {
				wantLoginError(t, err, c.want)
				if code := cmd.ExitCode(err); code != 1 {
					t.Errorf("exit %d, want 1", code)
				}
			}
			wantLoggedIn(t, s)
		})
	}
}

// TestApiaryLoginAddsTheLinkOfQory has a link to this program as qory on the PATH, as
// Homebrew makes one: the entry has the link, which an update keeps.
func TestApiaryLoginAddsTheLinkOfQory(t *testing.T) {
	s := newLoginServer(t)
	bin := standInPrograms(t, "codex")
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(self, filepath.Join(bin, "qory")); err != nil {
		t.Fatal(err)
	}
	l := startLogin(t, s)
	l.types("Email: ", loginEmail, "Password: ", loginPassword)
	if _, err := l.end(); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(bin, "codex.entry")); string(b) != "mcp add qory -- "+filepath.Join(bin, "qory")+" apiary mcp "+s.URL+"\n" {
		t.Errorf("the entry is %s", b)
	}
}

// TestApiaryMCP starts the MCP server that the programs start, lists its tools and closes
// its input. It and the log-in are in no help.
func TestApiaryMCP(t *testing.T) {
	emptyDir(t)
	var out output
	root := cmd.Root()
	root.SetArgs([]string{"apiary", "mcp", "https://apiary.example"})
	root.SetIn(strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}` + "\n"))
	root.SetOut(&out)
	if err := root.Execute(); err != nil || out.String() != `{"jsonrpc":"2.0","id":1,"result":{"tools":[]}}`+"\n" {
		t.Errorf("%v: %s", err, out.String())
	}
	help, _, err := runApart(t, "apiary", "--help")
	if err != nil {
		t.Fatal(err)
	}
	lacks(t, help, "login", "mcp")
}
