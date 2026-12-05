//go:build unix

package prebuild

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/pem"
	"io"
	"math/big"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// testAuthority is the PEM of a new self-signed authority named name.
func testAuthority(t *testing.T, name string) []byte {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	c := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: name},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign,
	}
	der, err := x509.CreateCertificate(rand.Reader, c, c, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
}

// TestTrustBaseReadsTheAuthoritiesOfARealImage builds, on this machine's engine, an image
// on the one QORY_TEST_AGENT_IMAGE names that adds an authority to its system's, and
// reads the bundle a step trusts for it: the image's authorities, the added one among
// them, then the run's authority, and
// not the authority of the system the build runs on that the run's bundle holds. The
// container it reads from is removed. It runs only with QORY_TEST_DOCKER=1 and
// QORY_TEST_AGENT_IMAGE set to a local image; it pulls nothing.
func TestTrustBaseReadsTheAuthoritiesOfARealImage(t *testing.T) {
	agent := os.Getenv("QORY_TEST_AGENT_IMAGE")
	if os.Getenv("QORY_TEST_DOCKER") != "1" || agent == "" {
		t.Skip("QORY_TEST_DOCKER=1 and QORY_TEST_AGENT_IMAGE, a local image of images/agent, run it")
	}
	var r [4]byte
	_, _ = rand.Read(r[:])
	id := hex.EncodeToString(r[:])
	dir := t.TempDir()
	added, run, system := testAuthority(t, "added by the image"), testAuthority(t, "the run's"), testAuthority(t, "the system's")

	context := filepath.Join(dir, "image")
	if err := os.Mkdir(context, 0o700); err != nil {
		t.Fatal(err)
	}
	for name, data := range map[string][]byte{
		"added.crt":  added,
		"Dockerfile": []byte("FROM " + agent + "\nUSER root\nCOPY added.crt /usr/local/share/ca-certificates/qory-test-added.crt\nRUN update-ca-certificates\n"),
	} {
		if err := os.WriteFile(filepath.Join(context, name), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	tag := "qory-test-base:" + id
	t.Cleanup(func() { _ = exec.Command("docker", "image", "rm", "--force", tag).Run() })
	if out, err := exec.Command("docker", "build", "--quiet", "--tag", tag, context).CombinedOutput(); err != nil {
		t.Fatalf("docker build: %v\n%s", err, out)
	}
	given := filepath.Join(dir, "ca-bundle.pem")
	if err := os.WriteFile(given, append(append([]byte{}, system...), run...), 0o600); err != nil {
		t.Fatal(err)
	}
	local := filepath.Join(dir, "cert.pem")
	if err := os.WriteFile(local, system, 0o600); err != nil {
		t.Fatal(err)
	}
	old := localBundles
	localBundles = func() []string { return []string{local} }
	t.Cleanup(func() { localBundles = old })
	certs := filepath.Join(dir, "certs")
	if err := os.Mkdir(certs, 0o700); err != nil {
		t.Fatal(err)
	}
	b := &build{o: Options{CABundle: given}, e: engine{env: os.Environ()}, name: "qory-test-trust-" + id, certs: certs}
	if err := b.trustBase(t.Context(), tag, ""); err != nil {
		t.Fatalf("trustBase: %v", err)
	}
	got, err := os.ReadFile(filepath.Join(certs, shimBundle))
	if err != nil {
		t.Fatal(err)
	}
	// The image's file is the agent image's authorities and the added one; an engine
	// may add authorities to a container that runs, so the file is not read by running
	// one.
	if n := len(certificates(got)); !bytes.Contains(got, bytes.TrimSpace(added)) || !bytes.HasSuffix(got, run) || n < 100 {
		t.Errorf("a step trusts %d authorities, the added one: %v, the run's last: %v", n, bytes.Contains(got, bytes.TrimSpace(added)), bytes.HasSuffix(got, run))
	}
	if bytes.Contains(got, bytes.TrimSpace(system)) {
		t.Error("a step trusts the authority of the system the build runs on")
	}
	if out, _ := exec.Command("docker", "ps", "--all", "--quiet", "--filter", "name="+b.name).Output(); strings.TrimSpace(string(out)) != "" {
		t.Errorf("the container is left: %s", out)
	}
}

// TestTrustBaseWithoutALog is a base whose pull fails, in a build with no log: the
// steps keep the run's bundle, and nothing is written.
func TestTrustBaseWithoutALog(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "docker"), []byte("#!/bin/sh\necho 'Error response from daemon: manifest unknown' >&2\nexit 1\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	certs := filepath.Join(dir, "certs")
	if err := os.Mkdir(certs, 0o700); err != nil {
		t.Fatal(err)
	}
	given := filepath.Join(dir, "ca-bundle.pem")
	if err := os.WriteFile(given, testAuthority(t, "the run's"), 0o600); err != nil {
		t.Fatal(err)
	}
	b := &build{o: Options{CABundle: given, Out: io.Discard}, e: engine{env: []string{"PATH=" + dir}}, name: "qory-test-nolog", certs: certs}
	if err := b.trustBase(t.Context(), "example.com/acme/base@sha256:"+strings.Repeat("0a", 32), ""); err != nil {
		t.Errorf("trustBase: %v", err)
	}
	if _, err := os.Stat(filepath.Join(certs, shimBundle)); !os.IsNotExist(err) {
		t.Errorf("the bundle changed: %v", err)
	}
}
