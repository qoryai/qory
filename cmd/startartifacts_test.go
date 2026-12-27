package cmd_test

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/qoryai/forager/accesskey"
	"github.com/qoryai/forager/event"
	"github.com/qoryai/forager/gateway"
	"github.com/qoryai/forager/receiver"
	"github.com/qoryai/forager/runkey"
	"github.com/qoryai/forager/server"
	"github.com/qoryai/forager/session"

	"github.com/qoryai/qory/cmd"
)

// front is the one address of a separate gateway, as a load balancer is: it passes each
// connection to the gateway behind it while away is nil. With away set, it gives each
// connection to away and closes it.
type front struct {
	addr, behind string
	mu           sync.Mutex
	ln           net.Listener
	away         func(net.Conn)
	open         map[net.Conn]bool
}

// listen takes connections at the front's address, a free one of 127.0.0.1 the first time.
func (f *front) listen(t *testing.T) {
	t.Helper()
	if f.addr == "" {
		f.addr = "127.0.0.1:0"
	}
	ln, err := net.Listen("tcp", f.addr)
	if err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	f.ln, f.addr = ln, ln.Addr().String()
	f.mu.Unlock()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go f.pass(c)
		}
	}()
}

func (f *front) pass(c net.Conn) {
	defer c.Close()
	f.mu.Lock()
	away, behind := f.away, f.behind
	f.mu.Unlock()
	if away != nil {
		away(c)
		return
	}
	up, err := net.Dial("tcp", behind)
	if err != nil {
		return
	}
	defer up.Close()
	f.mu.Lock()
	f.open[c] = true
	f.mu.Unlock()
	go func() {
		_, _ = io.Copy(up, c)
		up.Close()
	}()
	_, _ = io.Copy(c, up)
	f.mu.Lock()
	delete(f.open, c)
	f.mu.Unlock()
}

// goAway closes the open connections and gives each later one to away; with away nil,
// nothing listens at the address.
func (f *front) goAway(away func(net.Conn)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.away = away; away == nil {
		f.ln.Close()
	}
	for c := range f.open {
		c.Close()
	}
}

// comeBack passes connections to the gateway again.
func (f *front) comeBack(t *testing.T) {
	t.Helper()
	f.mu.Lock()
	refused := f.away == nil
	f.away = nil
	f.mu.Unlock()
	if refused {
		f.listen(t)
	}
}

// startSeparateRun starts a gateway behind a front, with a fake Qory Apiary whose run API
// is api, and opens a run at it by its run key. pair is the gateway's certificate and key.
func startSeparateRun(t *testing.T, api *signedRunAPI) (r *session.Run, f *front, pair tls.Certificate) {
	t.Helper()
	key, signer := newKey(t), newKey(t)
	pinned := accesskey.Pin{{Alg: "ed25519", PublicKey: signer.PublicKey().String()}}
	pin, _ := json.Marshal(pinned)
	digestOf := func(b []byte) string {
		sum := sha256.Sum256(b)
		return "sha256=" + hex.EncodeToString(sum[:])
	}
	var apiary *httptest.Server
	apiary = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		runPath, ofRun := strings.CutPrefix(req.URL.Path, receiver.DefaultRunPath+"/")
		_, path, _ := strings.Cut(runPath, "/")
		if ofRun && api.serve(signer, w, req, path) {
			return
		}
		discovery := []byte(`{"version":1,"node_id":"` + testGatewayNode + `","apiary_public_key":` + string(pin) +
			`,"events":{"url":"` + apiary.URL + receiver.DefaultEventsPath + `","types":["*"]},"run":{"url":"` + apiary.URL + receiver.DefaultRunPath + `"}}`)
		status, body := http.StatusOK, receiver.NoPolicy
		answer := accesskey.Answer{RequestSignature: req.Header.Get(server.HeaderSignature), Configuration: digestOf(discovery)}
		switch {
		case req.URL.Path == server.WellKnown:
			body = discovery
		case ofRun && (path == "attach" || path == ""):
			w.Header().Set("ETag", `"`+digestOf(receiver.NoPolicy)+`"`)
		case req.URL.Path == receiver.DefaultEventsPath:
			status, body = http.StatusAccepted, nil
		default:
			http.NotFound(w, req)
			return
		}
		if req.URL.Path != server.WellKnown {
			answer.RunConfiguration = digestOf(receiver.NoPolicy)
			w.Header().Set(server.HeaderRunConfiguration, answer.RunConfiguration)
		}
		answer.Status, answer.Body = status, body
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store, no-transform")
		w.Header().Set(server.HeaderConfiguration, answer.Configuration)
		w.Header().Set(server.HeaderSignature, signer.SignAnswer(answer))
		w.WriteHeader(status)
		_, _ = w.Write(body)
	}))
	t.Cleanup(apiary.Close)

	// The certificate of httptest is for 127.0.0.1, and is its own authority.
	certified := httptest.NewTLSServer(nil)
	certified.Close()
	pair = certified.TLS.Certificates[0]
	private, err := x509.MarshalPKCS8PrivateKey(pair.PrivateKey)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	certFile, keyFile := filepath.Join(dir, "gateway.pem"), filepath.Join(dir, "gateway.key")
	writeFile(t, certFile, string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: pair.Certificate[0]})))
	writeFile(t, keyFile, string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: private})))

	ctx := context.Background()
	records := t.TempDir()
	g, err := gateway.Start(ctx, gateway.Config{
		RunDir: func(id string) string { return filepath.Join(records, id) }, Listen: "127.0.0.1:0", Version: "test",
		TLS:    &gateway.TLS{CertFile: certFile, KeyFile: keyFile},
		Server: &gateway.Server{Version: 1, URL: apiary.URL, AccessKeyID: gatewayAccessKey, ApiaryPublicKey: pinned, AccessKey: key, InstanceID: "i_test"},
		Report: func(string) {},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		closing, stop := context.WithTimeout(ctx, 10*time.Second)
		defer stop()
		_, _ = g.Close(closing)
	})
	f = &front{behind: g.Addr(), open: map[net.Conn]bool{}}
	f.listen(t)
	t.Cleanup(func() { f.goAway(nil) })

	runID, now := event.NewRunID(), time.Now().UTC().Truncate(time.Second)
	runKey, err := runkey.Key{
		RunID: runID, Workspace: "ws_0123456789abcdef", NodeID: "np_0123456789abcdef", Gateway: testGatewayNode,
		InstanceID: "i_gYKDhIWGh4iJiouMjY6PkA", GatewayURL: "https://" + f.addr, GatewayKeys: []accesskey.PublicKey{key.PublicKey()},
		Issued: now, AttachBy: now.Add(10 * time.Minute),
	}.Sign(signer)
	if err != nil {
		t.Fatal(err)
	}
	r, err = session.Open(ctx, session.OpenSpec{
		RunID: runID, RunsDir: t.TempDir(), Report: func(string) {},
		Gateway: session.RemoteGateway{RunKey: runKey, TLS: server.RemoteTLS{CAFile: certFile}},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		closing, stop := context.WithTimeout(ctx, 10*time.Second)
		defer stop()
		_, _ = r.Close(closing, session.Outcome{State: event.StateSucceeded})
	})
	return r, f, pair
}

// TestTheRunAPIWaitsForAGatewayThatIsAway is the fetch of a session's start artifacts, and a
// POST through the same client, while a separate gateway is away for 1 second: nothing
// listens at its address, or each connection closes while the gateway proves its key. Both
// pass once the gateway is back, and the fetch has the run API's artifact.
func TestTheRunAPIWaitsForAGatewayThatIsAway(t *testing.T) {
	for name, cut := range map[string]bool{"nothing listens": false, "closed at the proof": true} {
		t.Run(name, func(t *testing.T) {
			api := &signedRunAPI{}
			r, f, pair := startSeparateRun(t, api)
			client, base, err := r.RunAPI()
			if err != nil {
				t.Fatal(err)
			}
			var away func(net.Conn)
			if cut {
				away = func(c net.Conn) { _ = tls.Server(c, &tls.Config{Certificates: []tls.Certificate{pair}}).Handshake() }
			}
			f.goAway(away)

			in := t.TempDir()
			fetched, posted := make(chan error, 1), make(chan error, 1)
			go func() {
				_, err := cmd.LaunchSnapshot(context.Background(), r, in, "brief")
				fetched <- err
			}()
			go func() {
				resp, err := client.Post(base+"/artifacts", "application/json", strings.NewReader(`{"type":"brief"}`))
				if err == nil {
					resp.Body.Close()
					if resp.StatusCode != http.StatusCreated {
						err = fmt.Errorf("status %d", resp.StatusCode)
					}
				}
				posted <- err
			}()
			time.Sleep(time.Second)
			f.comeBack(t)
			if err := <-fetched; err != nil {
				t.Errorf("the fetch of the start artifacts failed: %v", err)
			} else {
				wantFile(t, filepath.Join(in, "start-artifacts", "brief", "main", "v1", gatewayArtifactFile), gatewayArtifactText)
			}
			if err := <-posted; err != nil {
				t.Errorf("the POST failed: %v", err)
			}
			api.mu.Lock()
			defer api.mu.Unlock()
			if len(api.pushes) != 1 && !t.Failed() {
				t.Errorf("the run API got %d POSTs, want 1", len(api.pushes))
			}
		})
	}
}
