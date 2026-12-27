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
	"strings"
	"testing"
	"time"

	"github.com/qoryai/qory/internal/prebuild"
)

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
