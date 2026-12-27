package runtimeinstall_test

import (
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"syscall"
	"testing"

	"github.com/qoryai/qory/internal/runtimeinstall"
	rt "github.com/qoryai/qory/internal/runtimeinstall/runtimeinstalltest"
)

// TestCutIsABrokenConnectionAlone tells a connection that broke from an answer that stays
// the same.
func TestCutIsABrokenConnectionAlone(t *testing.T) {
	for name, c := range map[string]struct {
		err  error
		want bool
	}{
		"a body that ends early": {fmt.Errorf("the download stopped: %w", io.ErrUnexpectedEOF), true},
		"a reset":                {&net.OpError{Op: "read", Err: syscall.ECONNRESET}, true},
		"no response":            {fmt.Errorf("the request failed: %w", &url.Error{Op: "Get", URL: "https://npm.example", Err: io.EOF}), true},
		"a wrong certificate":    {&url.Error{Op: "Get", URL: "https://npm.example", Err: &tls.CertificateVerificationError{Err: x509.UnknownAuthorityError{}}}, false},
		"a wrong checksum":       {errors.New("the tarball does not match the checksum"), false},
	} {
		if got := runtimeinstall.Cut(c.err); got != c.want {
			t.Errorf("%s: %t, want %t", name, got, c.want)
		}
	}
}

// TestCutIsNotAProxyThatRefuses is an install whose CONNECT the run's proxy refuses: the
// run's policy decides it, so the install does not run again.
func TestCutIsNotAProxyThatRefuses(t *testing.T) {
	proxy := rt.StartProxy(t)
	proxy.Deny(403)
	client, err := runtimeinstall.ProxyClient(proxy.URL(), "")
	if err != nil {
		t.Fatal(err)
	}
	_, err = runtimeinstall.Install(t.Context(), runtimeinstall.Options{
		Fetch: runtimeinstall.NpmFetch(client, "https://npm.example", "linux/arm64"), Runtime: "claude", Folder: t.TempDir(), Keys: rt.Keys(),
	})
	if err == nil || runtimeinstall.Cut(err) {
		t.Errorf("%v: want an error that is no cut", err)
	}
}
