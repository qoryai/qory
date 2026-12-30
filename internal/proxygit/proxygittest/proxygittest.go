// Package proxygittest serves git repositories over https on this machine, behind
// stand-ins for a run's host proxy and stack proxy, for the tests of the fetches through
// them. The repositories are at https://git.test/<path>.git, a host that no resolver
// resolves, so a git reaches them only through a proxy, which takes only CONNECT
// requests with the proxy's password and leads only to the server. The server's
// certificate is from a certificate authority the test makes, which the CA bundle file
// contains. [Server.Require] and [Server.StackSets] stand in for a private repository
// and a run configuration's harness credential.
package proxygittest

import (
	"bufio"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/pem"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/cgi"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/qoryai/qory/internal/proxygit"
	"github.com/qoryai/qory/internal/testenv"
)

// Host is the host the server answers for.
const Host = "git.test"

// Password is the password of the stand-in proxy.
const Password = "proxygittest-password-0123456789"

// Server is git over https behind a stand-in host proxy.
type Server struct {
	// Root is the folder the repositories are in, each at <path>.git.
	Root string
	// Proxy is the host proxy as a fetch uses it: its URL with [Password], and the CA
	// bundle.
	Proxy proxygit.Proxy
	// Stack is a second stand-in proxy to the same server, for a run's stack proxy, with
	// the same password and CA bundle as Proxy and a count of its tunnels apart from
	// Proxy's: [Server.StackTunnels].
	Stack proxygit.Proxy

	mu           sync.Mutex
	tunnels      int
	stackTunnels int
	denied       int
	required     *Credential
	stackSets    *Credential
	refused      string
	gitAuth      int
	// cutAfter and away are what [Server.CutOnce] set, cutAfter 0 once the cut is done,
	// and back is when the proxies answer again after it.
	cutAfter int64
	away     time.Duration
	back     time.Time
	// failing and failingProxy are what [Server.FailOnce] set, 0 once it is done.
	failing, failingProxy int
}

// Credential is a basic credential for the repositories whose path starts with Prefix,
// such as private/ for private/harness.git.
type Credential struct {
	Prefix, Username, Password string
}

// header is the Authorization header of c.
func (c *Credential) header() string {
	return "Basic " + base64.StdEncoding.EncodeToString([]byte(c.Username+":"+c.Password))
}

// covers is true for a request whose path is in a repository under c's prefix.
func (c *Credential) covers(path string) bool {
	return c != nil && strings.HasPrefix(path, "/"+c.Prefix)
}

// Require makes the server return 401 to each request for a repository under c.Prefix
// that does not have c in its Authorization header.
func (s *Server) Require(c Credential) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.required = &c
}

// Refuse makes the server return 403 to each request for path, as a run's proxy does for
// a path that no path rule covers.
func (s *Server) Refuse(path string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.refused = path
}

// StackSets makes the stand-in stack proxy, [Server.Stack], read each request it leads
// to the server, as a run's stack proxy does on the host of a harness credential, with
// the server's certificate, and set c on the requests for a repository under c.Prefix.
// Other requests pass with no Authorization header.
func (s *Server) StackSets(c Credential) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.stackSets = &c
}

// CutOnce makes the proxies cut one transfer, as a run's gateway does when it restarts:
// the first connection that led n bytes from the server closes there, and no connection
// gets an answer for away after it, while the proxies hold it open.
func (s *Server) CutOnce(n int64, away time.Duration) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cutAfter, s.away = n, away
}

// FailOnce makes one request fail with status: the next one that reaches the server, or,
// with proxy set, the next CONNECT, which a proxy then answers itself.
func (s *Server) FailOnce(status int, proxy bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if proxy {
		s.failingProxy = status
		return
	}
	s.failing = status
}

// Cut reports whether the cut of [Server.CutOnce] happened.
func (s *Server) Cut() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return !s.back.IsZero()
}

// lead copies what the server sends on up to c, until the cut of [Server.CutOnce] when
// this connection is the first to reach it.
func (s *Server) lead(c io.Writer, up io.Reader) {
	s.mu.Lock()
	n := s.cutAfter
	s.mu.Unlock()
	if n > 0 {
		if _, err := io.CopyN(c, up, n); err != nil {
			return
		}
		s.mu.Lock()
		cut := s.cutAfter > 0
		if cut {
			s.cutAfter, s.back = 0, time.Now().Add(s.away)
		}
		s.mu.Unlock()
		if cut {
			return
		}
	}
	io.Copy(c, up)
}

// hold waits until the proxies answer again after a cut.
func (s *Server) hold() {
	s.mu.Lock()
	back := s.back
	s.mu.Unlock()
	time.Sleep(time.Until(back))
}

// GitAuthorizations is how many requests reached the server, or the stand-in stack
// proxy that [Server.StackSets] set up, with an Authorization header from git.
func (s *Server) GitAuthorizations() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.gitAuth
}

// Start serves the repositories under a new folder, [Server.Root], until the test ends.
// It skips the test when git or git http-backend is not there.
func Start(t *testing.T) *Server {
	t.Helper()
	out, err := exec.Command("git", "--exec-path").Output()
	if err != nil {
		t.Skip("git is not installed")
	}
	backend := filepath.Join(strings.TrimSpace(string(out)), "git-http-backend")
	if _, err := os.Stat(backend); err != nil {
		t.Skip("git http-backend is not installed")
	}
	s := &Server{Root: t.TempDir()}
	caPEM, cert := certificates(t)
	bundle := filepath.Join(t.TempDir(), "ca-bundle.pem")
	if err := os.WriteFile(bundle, caPEM, 0o644); err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	git := &cgi.Handler{Path: backend, Env: []string{"GIT_PROJECT_ROOT=" + s.Root, "GIT_HTTP_EXPORT_ALL=1", "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=" + os.DevNull}, Stderr: io.Discard}
	server := s.serve(ln, cert, func(w http.ResponseWriter, r *http.Request) {
		s.countGitAuthorization(r)
		s.check(git, w, r)
	})
	t.Cleanup(func() { server.Close() })
	// reader is the part of the stand-in stack proxy that reads the requests and sets
	// the credential of [Server.StackSets].
	rl, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	reader := s.serve(rl, cert, func(w http.ResponseWriter, r *http.Request) {
		s.countGitAuthorization(r)
		r.Header.Del("Authorization")
		s.mu.Lock()
		c := s.stackSets
		s.mu.Unlock()
		if c.covers(r.URL.Path) {
			r.Header.Set("Authorization", c.header())
		}
		s.check(git, w, r)
	})
	t.Cleanup(func() { reader.Close() })
	direct := func() string { return ln.Addr().String() }
	stack := func() string {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.stackSets != nil {
			return rl.Addr().String()
		}
		return ln.Addr().String()
	}
	for _, p := range []struct {
		to      *proxygit.Proxy
		tunnels *int
		addr    func() string
	}{{&s.Proxy, &s.tunnels, direct}, {&s.Stack, &s.stackTunnels, stack}} {
		proxy, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { proxy.Close() })
		go s.serveProxy(proxy, p.addr, p.tunnels)
		*p.to = proxygit.Proxy{URL: "http://qory:" + Password + "@" + proxy.Addr().String(), CABundle: bundle}
	}
	return s
}

// serve serves handler over https on ln with cert until the server is closed.
func (s *Server) serve(ln net.Listener, cert tls.Certificate, handler http.HandlerFunc) *http.Server {
	srv := &http.Server{Handler: handler, TLSConfig: &tls.Config{Certificates: []tls.Certificate{cert}}}
	go srv.ServeTLS(ln, "", "")
	return srv
}

// countGitAuthorization counts r when it has an Authorization header, which only git
// sets before the stand-in stack proxy reads the request.
func (s *Server) countGitAuthorization(r *http.Request) {
	if r.Header.Get("Authorization") == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.gitAuth++
}

// check serves r with git, or returns 401 when r is for a repository under the prefix
// of [Server.Require] without its credential.
func (s *Server) check(git http.Handler, w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	c, refused, failing := s.required, s.refused, s.failing
	s.failing = 0
	s.mu.Unlock()
	if failing != 0 {
		w.WriteHeader(failing)
		return
	}
	if refused != "" && r.URL.Path == refused {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	if c.covers(r.URL.Path) && r.Header.Get("Authorization") != c.header() {
		w.Header().Set("WWW-Authenticate", `Basic realm="git"`)
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	git.ServeHTTP(w, r)
}

// URL is the https URL of the repository at path.
func (s *Server) URL(path string) string { return "https://" + Host + "/" + path + ".git" }

// Tunnels is how many connections the proxy, [Server.Proxy], led to the server.
func (s *Server) Tunnels() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.tunnels
}

// StackTunnels is how many connections the second proxy, [Server.Stack], led to the
// server.
func (s *Server) StackTunnels() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.stackTunnels
}

// Denied is how many requests the proxy answered with no tunnel.
func (s *Server) Denied() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.denied
}

// serveProxy answers each connection of ln: a CONNECT to [Host]:443 with the password
// is led to the server at the address addr returns, counted in tunnels, and any other
// request gets a 407 or a 403.
func (s *Server) serveProxy(ln net.Listener, addr func() string, tunnels *int) {
	want := "Basic " + base64.StdEncoding.EncodeToString([]byte("qory:"+Password))
	for {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		go func() {
			defer c.Close()
			br := bufio.NewReader(c)
			req, err := http.ReadRequest(br)
			if err != nil {
				return
			}
			switch {
			case req.Header.Get("Proxy-Authorization") != want:
				s.deny()
				io.WriteString(c, "HTTP/1.1 407 Proxy Authentication Required\r\nProxy-Authenticate: Basic realm=\"qory\"\r\nContent-Length: 0\r\nConnection: close\r\n\r\n")
				return
			case req.Method != http.MethodConnect || req.Host != Host+":443":
				s.deny()
				io.WriteString(c, "HTTP/1.1 403 Forbidden\r\nContent-Length: 0\r\nConnection: close\r\n\r\n")
				return
			}
			s.hold()
			s.mu.Lock()
			failing := s.failingProxy
			s.failingProxy = 0
			s.mu.Unlock()
			if failing != 0 {
				fmt.Fprintf(c, "HTTP/1.1 %d %s\r\nContent-Length: 0\r\nConnection: close\r\n\r\n", failing, http.StatusText(failing))
				return
			}
			up, err := net.Dial("tcp", addr())
			if err != nil {
				return
			}
			defer up.Close()
			s.mu.Lock()
			*tunnels++
			s.mu.Unlock()
			io.WriteString(c, "HTTP/1.1 200 Connection established\r\n\r\n")
			done := make(chan struct{}, 2)
			go func() { io.Copy(up, br); done <- struct{}{} }()
			go func() { s.lead(c, up); done <- struct{}{} }()
			<-done
		}()
	}
}

func (s *Server) deny() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.denied++
}

// Repository makes the bare repository <path>.git under Root from a new repository with
// one commit on branch, its default, that has files, and returns that commit.
func (s *Server) Repository(t *testing.T, path, branch string, files map[string]string) string {
	t.Helper()
	return s.RepositoryWithLinks(t, path, branch, files, nil)
}

// RepositoryWithLinks is [Server.Repository] with links as well: each key of links is
// the path of a symbolic link in the commit, and its value is the link's target.
func (s *Server) RepositoryWithLinks(t *testing.T, path, branch string, files, links map[string]string) string {
	t.Helper()
	work := t.TempDir()
	Git(t, work, "init", "--quiet", "-b", branch)
	for name, content := range files {
		file := filepath.Join(work, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for name, target := range links {
		link := filepath.Join(work, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, link); err != nil {
			t.Fatal(err)
		}
	}
	Git(t, work, "add", "-A")
	Git(t, work, "-c", "user.name=Example", "-c", "user.email=example@example.com", "commit", "--quiet", "-m", "first")
	dest := filepath.Join(s.Root, filepath.FromSlash(path)+".git")
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		t.Fatal(err)
	}
	// A push to the server gets the options from the repository alone.
	Git(t, s.Root, slices.Concat([]string{"clone", "--quiet", "--bare"}, testenv.NoMaintenance, []string{work, dest})...)
	return Git(t, work, "rev-parse", "HEAD")
}

// Git runs git in dir with args, with no configuration of the user's or the system's,
// and returns its output, trimmed; it fails the test on an error.
func Git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", slices.Concat(testenv.NoMaintenance, args)...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+os.DevNull)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return strings.TrimSpace(string(out))
}

// certificates makes a certificate authority and a certificate for [Host] it signed, and
// returns the authority's certificate as PEM and the server's certificate with its key.
func certificates(t *testing.T) ([]byte, tls.Certificate) {
	t.Helper()
	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	ca := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "proxygittest CA"},
		NotBefore:             now.Add(-time.Hour),
		NotAfter:              now.Add(24 * time.Hour),
		IsCA:                  true,
		KeyUsage:              x509.KeyUsageCertSign,
		BasicConstraintsValid: true,
	}
	caDER, err := x509.CreateCertificate(rand.Reader, ca, ca, &caKey.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	leaf := &x509.Certificate{
		SerialNumber: big.NewInt(2),
		Subject:      pkix.Name{CommonName: Host},
		DNSNames:     []string{Host},
		NotBefore:    now.Add(-time.Hour),
		NotAfter:     now.Add(24 * time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	caCert, err := x509.ParseCertificate(caDER)
	if err != nil {
		t.Fatal(err)
	}
	leafDER, err := x509.CreateCertificate(rand.Reader, leaf, caCert, &key.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caDER}), tls.Certificate{Certificate: [][]byte{leafDER}, PrivateKey: key}
}
