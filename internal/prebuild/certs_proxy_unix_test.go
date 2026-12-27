//go:build unix

package prebuild_test

import (
	"bufio"
	"bytes"
	"crypto/rand"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/qoryai/forager/wall"

	"github.com/qoryai/qory/internal/prebuild"
)

// The images and the feature [TestBuildTrustsTheRunsCertificatesBehindAnInterceptingProxy]
// fetches from public registries.
const (
	// proxyTestBase is Node 24 on Debian trixie, slim, the base images/agent starts from,
	// Docker Hub's official image. Amazon's public copy refuses a pull once a runner's
	// address has pulled too much.
	proxyTestBase = "docker.io/library/node:24.21.0-trixie-slim@sha256:8ec5d7557396cfe32d21c3f9c13072355ceab22b584578ca4bb28af31120cffe"
	// proxyTestRegistry is the registry the test starts, to serve the base it pushes.
	proxyTestRegistry = "docker.io/library/registry:2.8.3@sha256:a3d8aaa63ed8681a604f1dea0aa03f100d5895b6a58ace528858a7b332415373"
	// proxyTestFeature installs pnpm with npm, from a program its install script first
	// downloads from github.com with curl.
	proxyTestFeature = "ghcr.io/devcontainers-extra/features/pnpm:2.0.5"
	// proxyTestPnpm is the pnpm version the feature installs.
	proxyTestPnpm = "9.15.0"
	// baseHost is the host the proxy answers itself, with a certificate of the authority
	// only the base image trusts; baseBody is what it answers.
	baseHost = "base-only.test"
	baseBody = "trusted through the base image\n"
)

// forwardingProxy is an HTTP proxy that ends TLS for every host a CONNECT names, with a
// certificate its signer makes for that host, and forwards each request to the host over
// TLS that this machine's authorities check, as a proxy that ends TLS for each host does.
// It answers [baseHost] itself, with base's certificate, and forwards a plain HTTP
// request as it is.
type forwardingProxy struct {
	signer  signer
	base    tls.Certificate
	inner   *http.Server
	tunnels *tunnels
	up      *httputil.ReverseProxy

	mu     sync.Mutex
	leaves map[string]*tls.Certificate
	hosts  []string
	errs   []string
}

// newForwardingProxy returns a [forwardingProxy] whose forwarding stops when the test
// ends.
func newForwardingProxy(t *testing.T, s signer, base tls.Certificate) *forwardingProxy {
	t.Helper()
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil
	p := &forwardingProxy{signer: s, base: base, leaves: map[string]*tls.Certificate{}, tunnels: newTunnels()}
	p.up = &httputil.ReverseProxy{
		Rewrite: func(r *httputil.ProxyRequest) {
			u := *r.In.URL
			if r.In.TLS != nil {
				u.Scheme, u.Host = "https", r.In.Host
			}
			r.Out.URL = &u
			r.Out.Host = u.Host
		},
		Transport: transport,
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			p.failed(r.Host + ": " + err.Error())
			w.WriteHeader(http.StatusBadGateway)
		},
	}
	// A client that drops a connection during its handshake is not the test's failure.
	p.inner = &http.Server{Handler: http.HandlerFunc(p.serveTerminated), ReadHeaderTimeout: 30 * time.Second, ErrorLog: log.New(io.Discard, "", 0)}
	go func() { _ = p.inner.Serve(p.tunnels) }()
	t.Cleanup(func() { _ = p.inner.Close() })
	return p
}

// ServeHTTP handles one request to the proxy: a CONNECT, or a plain HTTP request.
func (p *forwardingProxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodConnect {
		if r.URL.Scheme != "http" || r.URL.Host == "" {
			http.Error(w, "the test's proxy takes CONNECT and http:// requests", http.StatusBadRequest)
			return
		}
		p.saw("http://" + r.URL.Host)
		p.up.ServeHTTP(w, r)
		return
	}
	host, port, err := net.SplitHostPort(r.Host)
	if err != nil || port != "443" {
		http.Error(w, "the test's proxy reaches port 443 alone", http.StatusForbidden)
		return
	}
	p.saw(host)
	conn, rw, err := http.NewResponseController(w).Hijack()
	if err != nil {
		return
	}
	if _, err := io.WriteString(conn, "HTTP/1.1 200 Connection established\r\n\r\n"); err != nil {
		_ = conn.Close()
		return
	}
	buffered := &bufferedConn{Conn: conn, r: rw.Reader}
	if host == baseHost {
		go p.answerBase(buffered)
		return
	}
	p.tunnels.add(tls.Server(buffered, &tls.Config{GetCertificate: p.leaf, NextProtos: []string{"http/1.1"}}))
}

// serveTerminated forwards a request that came through a CONNECT to the host it named.
func (p *forwardingProxy) serveTerminated(w http.ResponseWriter, r *http.Request) {
	host := r.Host
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	if r.TLS == nil || r.TLS.ServerName != host {
		http.Error(w, "the request's host is not the one its TLS named", http.StatusForbidden)
		return
	}
	p.up.ServeHTTP(w, r)
}

// answerBase answers one request on conn, ended with base's certificate, with [baseBody].
func (p *forwardingProxy) answerBase(conn net.Conn) {
	defer conn.Close()
	s := tls.Server(conn, &tls.Config{Certificates: []tls.Certificate{p.base}})
	if _, err := http.ReadRequest(bufio.NewReader(s)); err != nil {
		return
	}
	_, _ = io.WriteString(s, "HTTP/1.1 200 OK\r\nContent-Length: "+strconv.Itoa(len(baseBody))+"\r\nConnection: close\r\n\r\n"+baseBody)
}

// leaf is the certificate for the host a TLS client asks for, made once.
func (p *forwardingProxy) leaf(hello *tls.ClientHelloInfo) (*tls.Certificate, error) {
	if hello.ServerName == "" {
		return nil, errors.New("the client named no host")
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if c, ok := p.leaves[hello.ServerName]; ok {
		return c, nil
	}
	c, err := p.signer.sign(hello.ServerName)
	if err != nil {
		return nil, err
	}
	p.leaves[hello.ServerName] = &c
	return &c, nil
}

// saw records a host the proxy was asked for.
func (p *forwardingProxy) saw(host string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !slices.Contains(p.hosts, host) {
		p.hosts = append(p.hosts, host)
	}
}

// failed records a request the proxy could not forward.
func (p *forwardingProxy) failed(why string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.errs = append(p.errs, why)
}

// seen returns the hosts the proxy was asked for and the requests it could not forward,
// and starts both lists again.
func (p *forwardingProxy) seen() (hosts, errs []string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	hosts, errs = p.hosts, p.errs
	p.hosts, p.errs = nil, nil
	return hosts, errs
}

// bufferedConn is a hijacked connection that reads first what the proxy's server read
// ahead.
type bufferedConn struct {
	net.Conn
	r *bufio.Reader
}

// Read reads from the read-ahead buffer, then from the connection.
func (c *bufferedConn) Read(b []byte) (int, error) { return c.r.Read(b) }

// tunnels is a [net.Listener] of the connections a CONNECT ended TLS on.
type tunnels struct {
	conns chan net.Conn
	done  chan struct{}
	once  sync.Once
}

// newTunnels returns an open [tunnels].
func newTunnels() *tunnels {
	return &tunnels{conns: make(chan net.Conn), done: make(chan struct{})}
}

// add hands conn to the server that accepts from l, or closes it when l is closed.
func (l *tunnels) add(conn net.Conn) {
	select {
	case l.conns <- conn:
	case <-l.done:
		_ = conn.Close()
	}
}

// Accept returns the next connection.
func (l *tunnels) Accept() (net.Conn, error) {
	select {
	case c := <-l.conns:
		return c, nil
	case <-l.done:
		return nil, net.ErrClosed
	}
}

// Close stops l.
func (l *tunnels) Close() error {
	l.once.Do(func() { close(l.done) })
	return nil
}

// Addr is no address: l has none.
func (l *tunnels) Addr() net.Addr { return &net.TCPAddr{} }

// pushBase starts a registry, builds an image from [proxyTestBase] with curl and with
// base's authority added to its store of authorities, pushes it, removes it from the
// engine, and returns it by digest. The registry and the image go when the test ends.
//
// The devcontainer command reads the base's details from a registry named localhost
// over http, and from one at another host over https, and pulls the base itself when it
// cannot. The name has two parts after the registry, as the command reads a single part
// as an image of Docker Hub. So the command does not pull the base, as for a registry on
// the internet, and qory pulls it.
func pushBase(t *testing.T, dir, id string, base signer) string {
	t.Helper()
	registry := "qory-test-registry-" + id
	t.Cleanup(func() { _ = exec.Command("docker", "rm", "--force", "--volumes", registry).Run() })
	docker(t, "run", "--detach", "--name", registry, "--publish", "127.0.0.1::5000", proxyTestRegistry)
	published := docker(t, "port", registry, "5000/tcp")
	_, port, err := net.SplitHostPort(strings.Fields(published)[0])
	if err != nil {
		t.Fatalf("docker port: %q", published)
	}
	tag := "localhost:" + port + "/qory-test/base-" + id + ":1"
	context := filepath.Join(dir, "base")
	writeRepo(t, context, map[string]string{
		"authority.pem": string(base.pem),
		"Dockerfile": "FROM " + proxyTestBase + "\n" +
			"RUN apt-get update && apt-get install --yes --no-install-recommends ca-certificates curl && rm -rf /var/lib/apt/lists/*\n" +
			"COPY authority.pem /tmp/authority.pem\n" +
			"RUN cat /tmp/authority.pem >> /etc/ssl/certs/ca-certificates.crt && rm /tmp/authority.pem\n",
	})
	t.Cleanup(func() { _ = exec.Command("docker", "image", "rm", "--force", tag).Run() })
	// The registry takes a moment to listen.
	for i := 0; ; i++ {
		resp, err := http.Get("http://127.0.0.1:" + port + "/v2/")
		if err == nil {
			_ = resp.Body.Close()
			break
		}
		if i == 30 {
			t.Fatalf("the registry does not answer: %v", err)
		}
		time.Sleep(time.Second)
	}
	// One manifest of Docker's media type, which the devcontainer command asks for first.
	metadata := filepath.Join(dir, "base-metadata.json")
	docker(t, "buildx", "build", "--quiet", "--provenance=false", "--sbom=false", "--metadata-file", metadata,
		"--output", "type=image,name="+tag+",push=true,oci-mediatypes=false", context)
	data, err := os.ReadFile(metadata)
	if err != nil {
		t.Fatal(err)
	}
	var m struct {
		Digest string `json:"containerimage.digest"`
	}
	if err := json.Unmarshal(data, &m); err != nil || m.Digest == "" {
		t.Fatalf("the base's digest: %v\n%s", err, data)
	}
	pinned := strings.TrimSuffix(tag, ":1") + "@" + m.Digest
	t.Cleanup(func() { _ = exec.Command("docker", "image", "rm", "--force", pinned).Run() })
	_ = exec.Command("docker", "image", "rm", tag).Run()
	if err := exec.Command("docker", "image", "inspect", pinned).Run(); err == nil {
		t.Fatalf("the engine still has %s", pinned)
	}
	return pinned
}

// TestBuildTrustsTheRunsCertificatesBehindAnInterceptingProxy builds, on this machine's
// engine with the reference devcontainer command, a configuration with a public feature
// that installs pnpm, behind a proxy in the test that ends TLS for every host with a
// certificate of a test authority and forwards each request to the host: the feature's
// install script first downloads a program from github.com with curl, which then fetches
// a feature from ghcr.io, whose script installs pnpm with npm.
//
// The base is pinned by digest in a registry the test starts, and the engine does not
// have it before the build, so qory pulls it to read its authorities. It trusts a second
// test authority, which signs the one host the proxy answers itself, and the
// Dockerfile's RUN fetches from that host.
//
// With the run's bundle, which holds the first authority, the build passes: the image
// has pnpm and what the RUN fetched, its environment sets none of the bundle's
// variables, and neither docker history nor a layer of docker save holds the authority.
// Without it, as before the fix, the feature's curl exits 60.
//
// It needs the network, to pull the images and the feature and for the feature's
// downloads, and runs only with QORY_TEST_DOCKER=1, QORY_TEST_NETWORK=1, docker with its
// buildx plugin, and the devcontainer command at [prebuild.CLIVersion] on the PATH.
func TestBuildTrustsTheRunsCertificatesBehindAnInterceptingProxy(t *testing.T) {
	skipUnlessDocker(t, true)
	if os.Getenv("QORY_TEST_NETWORK") != "1" {
		t.Skip("QORY_TEST_NETWORK=1 runs it: it fetches from public registries")
	}
	var r [4]byte
	_, _ = rand.Read(r[:])
	id := hex.EncodeToString(r[:])
	dir := t.TempDir()
	name := "qory-prebuild-proxy-" + id
	helper := buildPrograms(t, dir)
	// The parsers: none, and no grammar, with a web-tree-sitter whose Parser the tools
	// step's grammar check starts.
	parsers := filepath.Join(dir, "parsers")
	writeRepo(t, parsers, map[string]string{
		"package.json":                              `{"dependencies":{}}`,
		"grammars/grammars.json":                    `{}`,
		"node_modules/web-tree-sitter/package.json": `{"name":"web-tree-sitter","main":"index.js"}`,
		"node_modules/web-tree-sitter/index.js":     "exports.Parser = class { static async init() {} };\nexports.Language = class {};\n",
	})

	run := newSigner(t, "qory test authority of the run")
	only := newSigner(t, "qory test authority of the base")
	baseLeaf, err := only.sign(baseHost)
	if err != nil {
		t.Fatal(err)
	}
	pinned := pushBase(t, dir, id, only)

	proxy := newForwardingProxy(t, run, baseLeaf)
	proxyURL := serveForContainers(t, proxy)
	config := dockerConfigWith(t, map[string]string{"httpProxy": proxyURL, "httpsProxy": proxyURL})
	bundle := filepath.Join(dir, "bundle.pem")
	if err := os.WriteFile(bundle, run.pem, 0o600); err != nil {
		t.Fatal(err)
	}
	repo := filepath.Join(dir, "repo")
	writeRepo(t, repo, map[string]string{
		".devcontainer/devcontainer.json": `{"build": {"dockerfile": "Dockerfile"}, "features": {"` + proxyTestFeature + `": {"version": "` + proxyTestPnpm + `"}}, "onCreateCommand": "true"}`,
		// The query, new for each run of the test, keeps the engine's cache of an earlier
		// run from standing in for the steps.
		".devcontainer/Dockerfile": "FROM " + pinned + "\nRUN curl -sS --fail https://" + baseHost + "/dockerfile?build=" + id + " -o /dockerfile.txt\n",
		".git/HEAD":                "ref: refs/heads/main\n",
	})
	options := func(tag, bundle string, out, log io.Writer) prebuild.Options {
		return prebuild.Options{
			Repository: repo, User: "1234:2345", Tag: tag, Name: name,
			Helper: helper, SeedArgs: []string{"run", "seed"}, Env: append(os.Environ(), "DOCKER_CONFIG="+config),
			Out: out, Log: log, Parsers: parsers, Walled: true, CABundle: bundle,
		}
	}

	var out, log bytes.Buffer
	tag := "qory-test-prebuilt:" + id
	t.Cleanup(func() { _ = exec.Command("docker", "image", "rm", "--force", tag).Run() })
	res, err := prebuild.Build(t.Context(), options(tag, bundle, &out, &log))
	hosts, errs := proxy.seen()
	t.Logf("with the bundle the proxy was asked for %s", strings.Join(hosts, " "))
	if err != nil {
		t.Fatalf("Build: %v\nthe proxy could not forward %q\n%s", err, errs, log.String())
	}
	if res.Environment != "" {
		docker(t, "image", "rm", res.Environment)
	}
	if want := "build: pulled the base image " + pinned + " in "; !strings.Contains(out.String(), want) {
		t.Errorf("the build printed\n%s\nits log:\n%s", out.String(), log.String())
	}
	for _, h := range []string{"github.com", baseHost} {
		if !slices.Contains(hosts, h) {
			t.Errorf("the proxy was not asked for %s", h)
		}
	}
	got := docker(t, "run", "--rm", "--network", "none", "--entrypoint", "/bin/sh", tag, "-c",
		"pnpm --version; cat /dockerfile.txt; test -e /run/qory/ca.pem && echo the bundle is in the image; true")
	if want := proxyTestPnpm + "\n" + strings.TrimSpace(baseBody); got != want {
		t.Errorf("in the image:\n%s", got)
	}
	var cfg struct{ Env []string }
	if err := json.Unmarshal([]byte(docker(t, "image", "inspect", "--format", "{{json .Config}}", tag)), &cfg); err != nil {
		t.Fatal(err)
	}
	for _, kv := range cfg.Env {
		for _, v := range wall.DefaultCAEnv {
			if strings.HasPrefix(kv, v+"=") {
				t.Errorf("the image's environment sets %s", kv)
			}
		}
	}
	// A line of the run's authority that no other certificate has.
	lines := strings.Split(strings.TrimSpace(string(run.pem)), "\n")
	marker := []byte(lines[len(lines)/2])
	if history := docker(t, "history", "--no-trunc", tag); strings.Contains(history, string(marker)) || strings.Contains(history, "qory_ca") {
		t.Errorf("docker history shows the bundle or its mount:\n%s", history)
	}
	if found := layersContain(t, tag, marker, []byte(baseBody)); found[0] || !found[1] {
		t.Errorf("the run's authority is in a layer: %v; the fetched file is: %v", found[0], found[1])
	}

	// Without the bundle, as before the fix: the base's RUN trusts its own store, and the
	// feature's curl to github.com fails.
	log.Reset()
	without := tag + "-without"
	t.Cleanup(func() { _ = exec.Command("docker", "image", "rm", "--force", without).Run() })
	_, err = prebuild.Build(t.Context(), options(without, "", io.Discard, &log))
	hosts, _ = proxy.seen()
	if err == nil || !strings.Contains(log.String(), `Feature "Pnpm (via npm)"`) || !strings.Contains(log.String(), "exit code: 60") {
		t.Errorf("without the bundle: %v\n%s", err, log.String())
	}
	if !slices.Contains(hosts, "github.com") {
		t.Errorf("without the bundle the proxy was asked for %q", hosts)
	}
	if left := docker(t, "image", "ls", "--quiet", "--filter", "reference="+name+"*"); left != "" {
		t.Errorf("images are left: %s", left)
	}
	if left := docker(t, "ps", "--all", "--quiet", "--filter", "name="+name); left != "" {
		t.Errorf("containers are left: %s", left)
	}
}
