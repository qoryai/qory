package runtimeinstall_test

import (
	"bufio"
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/qoryai/qory/internal/runtimeinstall"
	rt "github.com/qoryai/qory/internal/runtimeinstall/runtimeinstalltest"
)

// gatewayLine is [rt.GatewayRefusal] without its line break, as an error ends with it.
var gatewayLine = strings.TrimSuffix(rt.GatewayRefusal, "\n")

// proxyFetch installs claude through proxy, from the registry at host when it is not
// empty, and from npm at npmBase otherwise, and returns the install's error.
func proxyFetch(t *testing.T, proxy *rt.Proxy, host, instance, npmBase string) error {
	t.Helper()
	client, err := runtimeinstall.ProxyClient(proxy.URL(), "")
	if err != nil {
		t.Fatal(err)
	}
	fetch := runtimeinstall.NpmFetch(client, npmBase, "linux/amd64")
	if host != "" {
		fetch = runtimeinstall.RegistryFetch(client, host, "linux/amd64", instance)
	}
	_, err = runtimeinstall.Install(context.Background(), runtimeinstall.Options{Keys: rt.Keys(), Fetch: fetch, Runtime: "claude", Folder: t.TempDir()})
	return err
}

// directFetch installs claude with no proxy from the registry at host when it is not
// empty, and from npm at npmBase otherwise, and returns the install's error.
func directFetch(t *testing.T, host, instance, npmBase string) error {
	t.Helper()
	fetch := runtimeinstall.NpmFetch(http.DefaultClient, npmBase, "linux/amd64")
	if host != "" {
		fetch = runtimeinstall.RegistryFetch(http.DefaultClient, host, "linux/amd64", instance)
	}
	_, err := runtimeinstall.Install(context.Background(), runtimeinstall.Options{Keys: rt.Keys(), Fetch: fetch, Runtime: "claude", Folder: t.TempDir()})
	return err
}

// answering is a server on loopback that returns status, with the Content-Type
// contentType and body, to every request.
func answering(t *testing.T, status int, contentType, body string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", contentType)
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(srv.Close)
	return srv
}

// TestTheGatewaysRefusalIsTheErrorsLastLine has the run's gateway return 403, text/plain,
// with its line, to each kind of request of an install: a request to the registry, a
// CONNECT to the registry and to npm, a request to npm, and the request for the
// registry's token. The error is the fix, the cause, and then the gateway's line, whole.
func TestTheGatewaysRefusalIsTheErrorsLastLine(t *testing.T) {
	t.Run("a request to the registry", func(t *testing.T) {
		reg, proxy := rt.StartRegistry(t), rt.StartProxy(t)
		reg.PublishPlain("2.1.320")
		proxy.Refuse(rt.GatewayRefusal)
		err := proxyFetch(t, proxy, reg.Host(), reg.Instance(), "")
		want := "Check that Qory Apiary lets the run pull shared/runtimes/claude\nshared/runtimes/claude:newest returned 403\n" + gatewayLine
		if err == nil || err.Error() != want {
			t.Fatalf("err = %v\nwant %s", err, want)
		}
	})
	t.Run("a CONNECT to the registry", func(t *testing.T) {
		proxy := rt.StartProxy(t)
		proxy.Refuse(rt.GatewayRefusal)
		err := proxyFetch(t, proxy, "registry.example", "", "")
		if err == nil || !strings.HasPrefix(err.Error(), "Check that the run's proxy reaches the registry at registry.example\n") ||
			!strings.HasSuffix(err.Error(), "the run's proxy returned 403 to the CONNECT to registry.example:443\n"+gatewayLine) {
			t.Fatalf("err = %v, want the CONNECT's cause, then the gateway's line", err)
		}
	})
	t.Run("a CONNECT to npm", func(t *testing.T) {
		proxy := rt.StartProxy(t)
		proxy.Refuse(rt.GatewayRefusal)
		err := proxyFetch(t, proxy, "", "", "https://registry.example")
		want := "Set up the instance's registry for this machine, or allow registry.example in the run's policy.\n" +
			"The run's proxy returned 403 to the CONNECT to registry.example:443.\n" + gatewayLine
		if err == nil || err.Error() != want {
			t.Fatalf("err = %v\nwant %s", err, want)
		}
	})
	t.Run("a request to npm", func(t *testing.T) {
		npm := answering(t, http.StatusForbidden, "text/plain; charset=utf-8", rt.GatewayRefusal)
		err := directFetch(t, "", "", npm.URL)
		want := "Check that this machine reaches " + strings.TrimPrefix(npm.URL, "http://") + "\nthe dist-tags of @anthropic-ai/claude-code returned 403\n" + gatewayLine
		if err == nil || err.Error() != want {
			t.Fatalf("err = %v\nwant %s", err, want)
		}
	})
	t.Run("the request for the registry's token", func(t *testing.T) {
		var srv *httptest.Server
		srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			if req.URL.Path == "/registry/token" {
				w.Header().Set("Content-Type", "text/plain; charset=utf-8")
				w.WriteHeader(http.StatusForbidden)
				_, _ = io.WriteString(w, rt.GatewayRefusal)
				return
			}
			w.Header().Set("WWW-Authenticate", `Bearer realm="`+srv.URL+`/registry/token",service="registry.example"`)
			w.WriteHeader(http.StatusUnauthorized)
		}))
		t.Cleanup(srv.Close)
		host := strings.TrimPrefix(srv.URL, "http://")
		err := directFetch(t, host, srv.URL, "")
		want := "Check that Qory Apiary lets the run pull shared/runtimes/claude\nThe token realm at " + host + " returned 403\n" + gatewayLine
		if err == nil || err.Error() != want {
			t.Fatalf("err = %v\nwant %s", err, want)
		}
	})
}

// TestARegistrysOwnTextIsDropped has the registry itself return 403 with its text: as
// text/plain with no line of the gateway, as JSON with a line that looks like the
// gateway's, and as text/plain with more than 2 KiB, whose line that the limit cuts looks
// like the gateway's. The error is the fix and the cause, and none of that text.
func TestARegistrysOwnTextIsDropped(t *testing.T) {
	for _, c := range []struct {
		name, contentType, body string
	}{
		{"text", "text/plain; charset=utf-8", "denied: requested access to the resource is denied\n"},
		{"JSON", "application/json", `{"errors":[{"code":"DENIED","message":"denied"}]}` + "\n" + rt.GatewayRefusal},
		{"a line the limit cuts", "text/plain", strings.Repeat("x", 2000) + "\nqory: " + strings.Repeat("y", 100) + "\n"},
	} {
		t.Run(c.name, func(t *testing.T) {
			reg := answering(t, http.StatusForbidden, c.contentType, c.body)
			err := directFetch(t, strings.TrimPrefix(reg.URL, "http://"), reg.URL, "")
			want := "Check that Qory Apiary lets the run pull shared/runtimes/claude\nshared/runtimes/claude:newest returned 403"
			if err == nil || err.Error() != want {
				t.Fatalf("err = %v\nwant %s", err, want)
			}
		})
	}
	t.Run("a line the connection's close cuts", func(t *testing.T) {
		host, _ := rawServer(t, "HTTP/1.1 403 Forbidden\r\nContent-Type: text/plain\r\nContent-Length: 500\r\n\r\nqory: egress to registry.example:443 den", true)
		err := directFetch(t, host, "http://"+host, "")
		want := "Check that Qory Apiary lets the run pull shared/runtimes/claude\nshared/runtimes/claude:newest returned 403"
		if err == nil || err.Error() != want {
			t.Fatalf("err = %v\nwant %s", err, want)
		}
	})
}

// rawServer is a TCP server on loopback that reads a request's head, writes answer, and
// then closes the connection when closes is set, or waits for the client to close it. It
// returns its host and port, and a channel that is closed once the client closed a
// connection that the server kept open.
func rawServer(t *testing.T, answer string, closes bool) (string, <-chan struct{}) {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	closed := make(chan struct{})
	go func() {
		conn, err := l.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		r := bufio.NewReader(conn)
		for {
			line, err := r.ReadString('\n')
			if err != nil || line == "\r\n" {
				break
			}
		}
		_, _ = io.WriteString(conn, answer)
		if closes {
			return
		}
		_, _ = io.Copy(io.Discard, conn)
		close(closed)
	}()
	return l.Addr().String(), closed
}

// TestAStalledRefusalOfACONNECTFailsAtOnce has the proxy return 403 to the CONNECT with a
// Content-Length of 100 and then send nothing more: the install fails within the stall
// limit with the CONNECT's refusal and no gateway line, and the client closes the
// connection, which ends the read of the body.
func TestAStalledRefusalOfACONNECTFailsAtOnce(t *testing.T) {
	defer runtimeinstall.SetStallLimit(200 * time.Millisecond)()
	host, closed := rawServer(t, "HTTP/1.1 403 Forbidden\r\nContent-Type: text/plain\r\nContent-Length: 100\r\n\r\nqory: egress", false)
	client, err := runtimeinstall.ProxyClient("http://qory:"+rt.ProxyPassword+"@"+host, "")
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	_, err = runtimeinstall.Install(context.Background(), runtimeinstall.Options{Keys: rt.Keys(),
		Fetch:   runtimeinstall.RegistryFetch(client, "registry.example", "linux/amd64", ""),
		Runtime: "claude", Folder: t.TempDir(),
	})
	if err == nil || !strings.HasSuffix(err.Error(), "the run's proxy returned 403 to the CONNECT to registry.example:443") {
		t.Fatalf("err = %v, want the CONNECT's refusal and no gateway line", err)
	}
	if took := time.Since(start); took > 10*time.Second {
		t.Errorf("the install took %s, want it to fail within the stall limit", took)
	}
	select {
	case <-closed:
	case <-time.After(10 * time.Second):
		t.Error("the client kept the stalled connection open")
	}
}

// TestOnlyTheGatewaysLinesOfABodyAreKept has the gateway's two lines among a
// registry's: the error ends with the two lines, in their order, and no other line.
func TestOnlyTheGatewaysLinesOfABodyAreKept(t *testing.T) {
	body := "denied\nqory: send requests to this host as https:// through CONNECT.\r\nnot this\nqory: GET registry.example/v2/ denied by the gateway\n"
	reg := answering(t, http.StatusForbidden, "text/plain", body)
	err := directFetch(t, strings.TrimPrefix(reg.URL, "http://"), reg.URL, "")
	want := "shared/runtimes/claude:newest returned 403\nqory: send requests to this host as https:// through CONNECT.\nqory: GET registry.example/v2/ denied by the gateway"
	if err == nil || !strings.HasSuffix(err.Error(), "\n"+want) {
		t.Fatalf("err = %v\nwant one that ends with %s", err, want)
	}
}
