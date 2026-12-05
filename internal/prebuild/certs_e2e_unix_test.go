//go:build unix

package prebuild_test

import (
	"archive/tar"
	"bufio"
	"bytes"
	"compress/gzip"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io"
	"math/big"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/qoryai/qory/internal/prebuild"
)

// terminatedHost is the host the test's proxy ends TLS for, as the run's proxy does for a
// host the run holds a credential for; terminatedBody is what it answers.
const (
	terminatedHost = "files.test"
	terminatedBody = "fetched through the proxy\n"
)

// authority is a certificate authority of the test: its certificate as PEM, and the
// certificate it signed for [terminatedHost].
type authority struct {
	pem  []byte
	leaf tls.Certificate
}

// newAuthority makes an authority and a certificate for [terminatedHost].
func newAuthority(t *testing.T) authority {
	t.Helper()
	ca := newSigner(t, "qory test authority")
	leaf, err := ca.sign(terminatedHost)
	if err != nil {
		t.Fatal(err)
	}
	return authority{pem: ca.pem, leaf: leaf}
}

// signer is a certificate authority of the test that signs a certificate for a host:
// its certificate, as PEM too, and its key.
type signer struct {
	cert *x509.Certificate
	key  *ecdsa.PrivateKey
	pem  []byte
}

// newSigner makes a [signer] named name, valid for an hour either side of now.
func newSigner(t *testing.T, name string) signer {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	ca := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: name},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign,
	}
	der, err := x509.CreateCertificate(rand.Reader, ca, ca, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	if ca, err = x509.ParseCertificate(der); err != nil {
		t.Fatal(err)
	}
	return signer{cert: ca, key: key, pem: pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})}
}

// sign makes a certificate for host that s signs.
func (s signer) sign(host string) (tls.Certificate, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return tls.Certificate{}, err
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 62))
	if err != nil {
		return tls.Certificate{}, err
	}
	leaf := &x509.Certificate{
		SerialNumber: serial, Subject: pkix.Name{CommonName: host},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	if ip := net.ParseIP(host); ip != nil {
		leaf.IPAddresses = []net.IP{ip}
	} else {
		leaf.DNSNames = []string{host}
	}
	der, err := x509.CreateCertificate(rand.Reader, leaf, s.cert, &key.PublicKey, s.key)
	if err != nil {
		return tls.Certificate{}, err
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}, nil
}

// interceptingProxy is an HTTP proxy that the build's steps reach: for a CONNECT to
// [terminatedHost] it ends TLS with the authority's certificate and answers each request
// with [terminatedBody]; it refuses every other request with 403, so the build reaches
// nothing outside this machine. paths are the paths it answered.
type interceptingProxy struct {
	mu    sync.Mutex
	paths []string
	tls   *tls.Config
}

// ServeHTTP handles one request to the proxy.
func (p *interceptingProxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodConnect || r.Host != terminatedHost+":443" {
		http.Error(w, "the test's proxy reaches "+terminatedHost+" alone", http.StatusForbidden)
		return
	}
	conn, _, err := http.NewResponseController(w).Hijack()
	if err != nil {
		return
	}
	defer conn.Close()
	if _, err := io.WriteString(conn, "HTTP/1.1 200 Connection established\r\n\r\n"); err != nil {
		return
	}
	s := tls.Server(conn, p.tls)
	req, err := http.ReadRequest(bufio.NewReader(s))
	if err != nil {
		return
	}
	p.mu.Lock()
	p.paths = append(p.paths, req.URL.Path)
	p.mu.Unlock()
	_, _ = io.WriteString(s, "HTTP/1.1 200 OK\r\nContent-Length: "+strconv.Itoa(len(terminatedBody))+"\r\nConnection: close\r\n\r\n"+terminatedBody)
}

// answered are the paths the proxy answered so far.
func (p *interceptingProxy) answered() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]string{}, p.paths...)
}

// startProxy starts an [interceptingProxy] where the engine's containers reach it and
// returns it and its URL as they reach it, [serveForContainers].
func startProxy(t *testing.T, a authority) (*interceptingProxy, string) {
	t.Helper()
	p := &interceptingProxy{tls: &tls.Config{Certificates: []tls.Certificate{a.leaf}}}
	return p, serveForContainers(t, p)
}

// serveForContainers serves h where the engine's containers reach it until the test
// ends, and returns its URL as they reach it: on macOS, whose engine runs in a virtual
// machine, the host's loopback as host.docker.internal; on Linux, the address of the
// default bridge's gateway.
func serveForContainers(t *testing.T, h http.Handler) string {
	t.Helper()
	listen, host := "127.0.0.1:0", "host.docker.internal"
	if runtime.GOOS == "linux" {
		host = docker(t, "network", "inspect", "bridge", "--format", "{{(index .IPAM.Config 0).Gateway}}")
		listen = net.JoinHostPort(host, "0")
	}
	l, err := net.Listen("tcp", listen)
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: h, ReadHeaderTimeout: 10 * time.Second}
	go func() { _ = srv.Serve(l) }()
	t.Cleanup(func() { _ = srv.Close() })
	_, port, _ := net.SplitHostPort(l.Addr().String())
	return "http://" + net.JoinHostPort(host, port)
}

// buildPrograms builds qory for the engine's Linux, which the build's helper steps run,
// and for this machine, which [prebuild.SetShimProgram] makes the docker shim, so the
// build runs devcontainer build's docker commands through qory's main, as a run does.
// It returns the Linux program's path.
func buildPrograms(t *testing.T, dir string) string {
	t.Helper()
	platform := docker(t, "version", "--format", "{{.Server.Os}}/{{.Server.Arch}}")
	_, arch, _ := strings.Cut(platform, "/")
	helper := filepath.Join(dir, "qory-linux")
	build := exec.Command("go", "build", "-buildvcs=false", "-o", helper, ".")
	build.Dir = filepath.Join("..", "..")
	build.Env = append(os.Environ(), "CGO_ENABLED=0", "GOOS=linux", "GOARCH="+arch)
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}
	host := filepath.Join(dir, "qory")
	hostBuild := exec.Command("go", "build", "-buildvcs=false", "-o", host, ".")
	hostBuild.Dir = filepath.Join("..", "..")
	if out, err := hostBuild.CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}
	prebuild.SetShimProgram(t, host)
	return helper
}

// writeRepo writes the files of a repository in the new folder dir.
func writeRepo(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for name, content := range files {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		mode := os.FileMode(0o644)
		if strings.HasSuffix(name, ".sh") {
			mode = 0o755
		}
		if err := os.WriteFile(p, []byte(content), mode); err != nil {
			t.Fatal(err)
		}
	}
}

// layersContain reports, for each of markers, whether a layer or a file of docker save's
// archive of ref holds it, gzip-compressed blobs read uncompressed.
func layersContain(t *testing.T, ref string, markers ...[]byte) []bool {
	t.Helper()
	c := exec.Command("docker", "save", ref)
	out, err := c.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Wait() }()
	found := make([]bool, len(markers))
	tr := tar.NewReader(out)
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatalf("docker save %s: %v", ref, err)
		}
		if h.Size == 0 {
			continue
		}
		br := bufio.NewReaderSize(tr, 1<<20)
		var r io.Reader = br
		if magic, _ := br.Peek(2); len(magic) == 2 && magic[0] == 0x1f && magic[1] == 0x8b {
			if zr, err := gzip.NewReader(br); err == nil {
				r = zr
			}
		}
		streamContains(r, markers, found)
	}
	return found
}

// streamContains sets found[i] when r holds markers[i], read to its end in parts that
// overlap by the longest marker's length.
func streamContains(r io.Reader, markers [][]byte, found []bool) {
	longest := 0
	for _, m := range markers {
		longest = max(longest, len(m))
	}
	buf := make([]byte, 1<<20)
	var tail []byte
	for {
		n, err := r.Read(buf)
		window := append(tail, buf[:n]...)
		for i, m := range markers {
			if bytes.Contains(window, m) {
				found[i] = true
			}
		}
		tail = append([]byte{}, window[max(0, len(window)-longest+1):]...)
		if err != nil {
			return
		}
	}
}

// TestBuildGivesEachStepTheRunsAuthorityWithDocker builds, on this machine's engine with
// the reference devcontainer command, behind a proxy in the test that ends TLS for
// files.test with a certificate of a test authority, as the run's proxy does for a host
// the run holds a credential for: a configuration with a local feature whose install
// script, and a Dockerfile whose RUN, fetch from files.test with curl.
//
// Without the run's bundle the build fails, curl exiting 60, first with the Dockerfile's
// RUN, then, with a Dockerfile that does not fetch, with the feature's. With the bundle,
// which holds the test authority, both fetch, and the built image's environment sets none
// of the bundle's variables, and no layer of docker save holds the authority.
//
// The Dockerfile starts from the image QORY_TEST_AGENT_IMAGE names, which images/agent
// builds: it has curl, node, Chromium, ffmpeg and the fonts, so the tools step's apt-get
// runs from the image's packages once the Dockerfile removes its apt sources, and the
// build reaches no host but the proxy. It runs only with QORY_TEST_DOCKER=1, docker with
// its buildx plugin, the devcontainer command at [prebuild.CLIVersion] on the PATH, and
// QORY_TEST_AGENT_IMAGE set to a local image; it pulls nothing.
func TestBuildGivesEachStepTheRunsAuthorityWithDocker(t *testing.T) {
	skipUnlessDocker(t, true)
	base := os.Getenv("QORY_TEST_AGENT_IMAGE")
	if base == "" {
		t.Skip("QORY_TEST_AGENT_IMAGE names the local image of images/agent the test builds from")
	}
	var r [4]byte
	_, _ = rand.Read(r[:])
	id := hex.EncodeToString(r[:])
	dir := t.TempDir()
	name := "qory-prebuild-e2e-" + id

	helper := buildPrograms(t, dir)
	// The parsers: none, which the tools step's check takes; node is the image's.
	parsers := filepath.Join(dir, "parsers")
	writeRepo(t, parsers, map[string]string{"package.json": `{"dependencies":{}}`, "node_modules/.keep": ""})

	a := newAuthority(t)
	proxy, proxyURL := startProxy(t, a)
	bundle := filepath.Join(dir, "bundle.pem")
	if err := os.WriteFile(bundle, a.pem, 0o600); err != nil {
		t.Fatal(err)
	}
	config := dockerConfigWith(t, map[string]string{"httpProxy": proxyURL, "httpsProxy": proxyURL})

	feature := map[string]string{
		".devcontainer/feat/devcontainer-feature.json": `{"id": "feat", "version": "1.0.0", "name": "Fetches from files.test"}`,
		".devcontainer/feat/install.sh":                "#!/bin/sh\nset -e\ncurl -sS --fail https://" + terminatedHost + "/feature?build=" + id + " -o /feature.txt\n",
		".devcontainer/devcontainer.json":              `{"build": {"dockerfile": "Dockerfile"}, "features": {"./feat": {}}, "onCreateCommand": "true"}`,
		".git/HEAD":                                    "ref: refs/heads/main\n",
	}
	// The base's name ends with a variable that has no value, so the build does not pull
	// it to read its digest, and the tools step's apt-get reads no source: the image has
	// its packages.
	offline := "ARG NO_SUFFIX\nFROM " + base + "${NO_SUFFIX}\nUSER root\nRUN rm -f /etc/apt/sources.list /etc/apt/sources.list.d/*\n"
	// The query, new for each run of the test, keeps the engine's cache of an earlier
	// run from standing in for the steps.
	fetching := offline + "RUN curl -sS --fail https://" + terminatedHost + "/dockerfile?build=" + id + " -o /dockerfile.txt\n"
	repo := func(sub, dockerfile string) string {
		p := filepath.Join(dir, sub)
		files := map[string]string{".devcontainer/Dockerfile": dockerfile}
		for k, v := range feature {
			files[k] = v
		}
		writeRepo(t, p, files)
		return p
	}
	options := func(repo, tag, bundle string, log io.Writer) prebuild.Options {
		return prebuild.Options{
			Repository: repo, User: "1234:2345", Tag: tag, Name: name,
			Helper: helper, SeedArgs: []string{"run", "seed"}, Env: append(os.Environ(), "DOCKER_CONFIG="+config),
			Out: io.Discard, Log: log, Parsers: parsers, Walled: true, CABundle: bundle,
		}
	}

	// Without the bundle, as before the fix: the Dockerfile's RUN fails, then the
	// feature's.
	for _, c := range []struct{ what, dockerfile, step string }{
		{"the Dockerfile's RUN", fetching, "RUN curl -sS --fail https://" + terminatedHost + "/dockerfile"},
		{"the feature", offline, "Fetches from files.test"},
	} {
		var log bytes.Buffer
		tag := "qory-test-prebuilt:" + id + "-without"
		t.Cleanup(func() { _ = exec.Command("docker", "image", "rm", "--force", tag).Run() })
		_, err := prebuild.Build(t.Context(), options(repo("without-"+strings.Fields(c.what)[1], c.dockerfile), tag, "", &log))
		if err == nil || !strings.Contains(log.String(), "(60) SSL certificate problem") || !strings.Contains(log.String(), "exit code: 60") || !strings.Contains(log.String(), c.step) {
			t.Errorf("without the bundle, %s: %v\n%s", c.what, err, log.String())
		}
	}
	if paths := proxy.answered(); len(paths) != 0 {
		t.Errorf("without the bundle the proxy answered %q", paths)
	}

	var log bytes.Buffer
	tag := "qory-test-prebuilt:" + id
	t.Cleanup(func() { _ = exec.Command("docker", "image", "rm", "--force", tag).Run() })
	res, err := prebuild.Build(t.Context(), options(repo("with", fetching), tag, bundle, &log))
	if err != nil {
		t.Fatalf("Build: %v\n%s", err, log.String())
	}
	if res.Environment != "" {
		docker(t, "image", "rm", res.Environment)
	}
	if got := strings.Join(proxy.answered(), " "); got != "/dockerfile /feature" {
		t.Errorf("the proxy answered %q", got)
	}
	got := docker(t, "run", "--rm", "--network", "none", "--entrypoint", "/bin/sh", tag, "-c",
		"cat /dockerfile.txt /feature.txt; test -e /run/qory/ca.pem && echo the bundle is in the image; true")
	if got != strings.TrimSpace(terminatedBody+terminatedBody) {
		t.Errorf("in the image:\n%s", got)
	}
	var cfg struct{ Env []string }
	if err := json.Unmarshal([]byte(docker(t, "image", "inspect", "--format", "{{json .Config}}", tag)), &cfg); err != nil {
		t.Fatal(err)
	}
	for _, kv := range cfg.Env {
		for _, v := range []string{"SSL_CERT_FILE", "CURL_CA_BUNDLE", "REQUESTS_CA_BUNDLE", "NODE_EXTRA_CA_CERTS", "GIT_SSL_CAINFO"} {
			if strings.HasPrefix(kv, v+"=") {
				t.Errorf("the image's environment sets %s", kv)
			}
		}
	}
	// A line of the authority's PEM that no other certificate has.
	lines := strings.Split(strings.TrimSpace(string(a.pem)), "\n")
	marker := []byte(lines[len(lines)/2])
	if history := docker(t, "history", "--no-trunc", tag); strings.Contains(history, string(marker)) || strings.Contains(history, "qory_ca") {
		t.Errorf("docker history shows the bundle or its mount:\n%s", history)
	}
	// What the steps fetched is in a layer, so the archive is read; the authority is in
	// none.
	if found := layersContain(t, tag, marker, []byte(terminatedBody)); found[0] || !found[1] {
		t.Errorf("the test authority is in a layer: %v; the fetched file is: %v", found[0], found[1])
	}
	if left := docker(t, "image", "ls", "--quiet", "--filter", "reference="+name+"*"); left != "" {
		t.Errorf("images are left: %s", left)
	}
}
