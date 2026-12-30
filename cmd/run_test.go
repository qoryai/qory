package cmd_test

import (
	"archive/tar"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/qoryai/forager/accesskey"
	"github.com/qoryai/forager/event"
	"github.com/qoryai/forager/gateway"
	"github.com/qoryai/forager/receiver"
	"github.com/qoryai/forager/session"
	"github.com/qoryai/forager/sink"
	"github.com/qoryai/forager/wall"

	"github.com/qoryai/qory/cmd"
	"github.com/qoryai/qory/internal/foragerdir"
	"github.com/qoryai/qory/internal/ui"
)

// testAccessKey is the access key id of every test's server.
const testAccessKey = "ak_f1xt0re000000000"

// testNode is the node every test's server names in discovery, unless it names
// testGatewayNode, a gateway's node.
const (
	testNode        = "nd_0123456789abcdef"
	testGatewayNode = "ng_0123456789abcdef"
)

// testWorkspace is the one workspace every test's server lists in discovery.
const testWorkspace = "ws_f1xt0re000000000"

// fakeServer stands in for the server Forager reports to: Forager's own
// receiver, which verifies every request under the machine's access key and signs
// every answer under a key of its own, with the configuration document, the run
// endpoint, which answers a run's registration with the run configuration of the
// policy it was given, and a store that keeps the events. It keeps the labels of every
// registration it saw, and counts the requests it refused with a 401.
type fakeServer struct {
	*httptest.Server
	// signer is the server's signing key, which forager.yaml pins; key is the
	// machine's access key, whose secret serverFile writes.
	signer, key *accesskey.Key
	mu          sync.Mutex
	policy      string
	// variables is the JSON of the run configuration's variables, none when empty.
	variables string
	// registered are the labels of every run that registered, in order, each sorted and
	// encoded as a query; runs are their ids.
	registered []string
	// abouts are what each run that registered is about, as its registration sent it,
	// in the same order; empty for none.
	abouts  []string
	runs    map[string]bool
	events  []map[string]any
	refused int
	// agents are the User-Agent of every delivery to /v1/events.
	agents []string
	// instances are the X-Qory-Instance-Id and X-Qory-Instance-Name of every request.
	instances [][2]string
	// refuse, when set, is the run endpoint's signed refusal of every registration.
	refuse *receiver.Refusal
	// revoked, secrets and full make the server know no access key, list secrets in
	// discovery, and answer the registration with instance_limit. stopAll, stopRun and
	// stopRegistered make it want nothing more of a run, a signed 410 without a code: to
	// the registration and every delivery; to every delivery once it holds an event; and
	// to every delivery of a run whose registration it accepted, from the first, which
	// comes as soon as the run starts.
	revoked, secrets, full, stopAll, stopRun, stopRegistered bool
	// onStop, when set, is called each time the server answers a delivery with its 410.
	onStop func()
	// unavailable answers every delivery an unsigned 503, which is no answer.
	unavailable bool
	// onExited, when set, is called once the server keeps a dev.qory.run.exited,
	// before the delivery that carries it is answered.
	onExited func()
	// node is the node discovery names, testNode when empty. Discovery lists the
	// workspace testWorkspace for a node's or node pool's key, and no workspaces for a
	// gateway's, ng_.
	node string
	// handler is the receiver behind the server, whose records a test of a run through a
	// gateway fills ([fakeServer.choose]); keyNode is the node or node pool its records
	// hold the access key under, none when empty; gatewayKey is the access key of the
	// gateway testGatewayNode, testGatewayKey, nil for none.
	handler    *receiver.Handler
	keyNode    string
	gatewayKey *accesskey.Key
	// outcomes are the bodies of every starter's outcome the server was sent; targets
	// the target, the path and the query, of every request.
	outcomes, targets []string
}

// newFakeServer starts a server whose run configuration carries policy, the JSON of a
// security_policy, or names no run section when policy is empty.
func newFakeServer(t *testing.T, policy string) *fakeServer {
	t.Helper()
	f := &fakeServer{policy: policy, signer: newKey(t), key: newKey(t), runs: map[string]bool{}}
	h := &receiver.Handler{
		Signer: f.signer,
		Store:  f,
		Keys: func(id string) (receiver.AccessKey, bool) {
			f.mu.Lock()
			defer f.mu.Unlock()
			if id == testGatewayKey && f.gatewayKey != nil {
				return receiver.AccessKey{PublicKey: f.gatewayKey.PublicKey(), Node: testGatewayNode}, true
			}
			return receiver.AccessKey{PublicKey: f.key.PublicKey(), Node: f.keyNode, StoredSecrets: f.secrets}, id == testAccessKey && !f.revoked
		},
		Configuration: func() ([]byte, string) {
			f.mu.Lock()
			defer f.mu.Unlock()
			node := f.node
			if node == "" {
				node = testNode
			}
			doc := `{"version":1,"node_id":"` + node + `"`
			if !strings.HasPrefix(node, "ng_") {
				doc += `,"workspaces":["` + testWorkspace + `"]`
			}
			doc += `,"events":{"url":"` + f.URL + `/v1/events","types":["*"]},"run":{"url":"` + f.URL + receiver.DefaultRunPath + `"}`
			if f.secrets {
				doc += `,"secrets":{"url":"` + f.URL + `/v1/secrets"}`
			}
			doc += `,"apiary_public_key":[{"alg":"ed25519","public_key":"` + f.signer.PublicKey().String() + `"}]}`
			return []byte(doc), digest(doc)
		},
		RunConfiguration: func(run receiver.Run) ([]byte, string, *receiver.Refusal) {
			f.mu.Lock()
			defer f.mu.Unlock()
			// The hook is asked at the registration, and again at a reload and for every
			// delivery's digest: a run's labels are kept once.
			if !f.runs[run.ID] {
				q := url.Values{}
				for k, v := range run.Labels {
					q.Set(k, v)
				}
				f.registered = append(f.registered, q.Encode())
				f.abouts = append(f.abouts, string(run.About))
				f.runs[run.ID] = true
			}
			if f.refuse != nil {
				return nil, "", f.refuse
			}
			doc := `{"version":1`
			if f.policy != "" {
				doc += `,"security_policy":` + f.policy
			}
			if f.variables != "" {
				doc += `,"variables":` + f.variables
			}
			doc += `}`
			return []byte(doc), digest(doc), nil
		},
		Admit: func(string, string) bool {
			f.mu.Lock()
			defer f.mu.Unlock()
			return !f.full
		},
		Stop: func(runID string) bool {
			f.mu.Lock()
			defer f.mu.Unlock()
			// f.runs holds a run once its registration is answered, so a registration is
			// never stopped by stopRegistered.
			stop := f.stopAll || f.stopRun && len(f.events) > 0 || f.stopRegistered && f.runs[runID]
			if stop && f.onStop != nil {
				f.onStop()
			}
			return stop
		},
	}
	f.handler = h
	f.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body []byte
		if strings.HasSuffix(r.URL.Path, "/outcome") {
			body, _ = io.ReadAll(r.Body)
			r.Body = io.NopCloser(bytes.NewReader(body))
		}
		f.mu.Lock()
		f.instances = append(f.instances, [2]string{r.Header.Get("X-Qory-Instance-Id"), r.Header.Get("X-Qory-Instance-Name")})
		f.targets = append(f.targets, r.URL.RequestURI())
		if body != nil {
			f.outcomes = append(f.outcomes, string(body))
		}
		if r.URL.Path == "/v1/events" {
			f.agents = append(f.agents, r.Header.Get("User-Agent"))
		}
		unavailable := f.unavailable && r.URL.Path == "/v1/events"
		f.mu.Unlock()
		if unavailable {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		rec := &statusRecorder{ResponseWriter: w}
		h.ServeHTTP(rec, r)
		if rec.status == http.StatusUnauthorized {
			f.mu.Lock()
			f.refused++
			f.mu.Unlock()
		}
	}))
	t.Cleanup(f.Close)
	return f
}

// testPool is the node pool a starter's access key belongs to, and testGatewayKey the
// access key id of the gateway testGatewayNode.
const (
	testPool       = "np_0123456789abcdef"
	testGatewayKey = "ak_9atewayk00000000"
)

// choose makes the server's access key a node pool's, testPool, in the workspace
// testWorkspace, whose choice is choice: receiver.Direct, receiver.Default or a gateway,
// testGatewayNode. That gateway lives in the workspace, which it may serve and whose
// default it is, at gatewayURL, with an active access key of its own.
func (f *fakeServer) choose(choice, gatewayURL string, k *accesskey.Key) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.keyNode, f.gatewayKey = testPool, k
	f.handler.Nodes = map[string]receiver.Node{testPool: {Workspace: testWorkspace, Gateway: choice}}
	f.handler.Workspaces = map[string]receiver.Workspace{testWorkspace: {Organisation: "or_0123456789abcdef", Default: testGatewayNode}}
	f.handler.Organisations = map[string]receiver.Organisation{"or_0123456789abcdef": {}}
	f.handler.Gateways = map[string]receiver.Gateway{testGatewayNode: {URL: gatewayURL, Workspace: testWorkspace, AccessKeys: []string{testGatewayKey}}}
}

// newKey is a new Ed25519 key, for an access key or a server's signing key. A key
// whose public key contains qak_ or qrk_ in any case, about 1 in 27,000, is drawn
// again. qory reads a pin with Forager 1056b47d's accesskey.SecretInPinEntry or
// ParsePin, and Forager reads a server document with server.Parse; each refuses a pin's
// public key that starts with qak_ or qrk_ in any case, about 1 in 1,000,000 keys, as
// one that contains a secret, and no test that calls newKey means to prove that
// refusal. The redraw is wider than that rule: those readers accept a valid key that
// contains either text after its first character.
func newKey(t *testing.T) *accesskey.Key {
	t.Helper()
	for {
		k, err := accesskey.Generate()
		if err != nil {
			t.Fatal(err)
		}
		if !accesskey.ContainsSecret(k.PublicKey().String()) {
			return k
		}
	}
}

// statusRecorder remembers the status an answer was written with.
type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (r *statusRecorder) WriteHeader(status int) {
	r.status = status
	r.ResponseWriter.WriteHeader(status)
}

// Seen reports whether the server stored an event id before.
func (f *fakeServer) Seen(id string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, ev := range f.events {
		if ev["id"] == id {
			return true
		}
	}
	return false
}

// Append keeps one event.
func (f *fakeServer) Append(_ string, line []byte) error {
	var ev map[string]any
	if err := json.Unmarshal(line, &ev); err != nil {
		return err
	}
	f.mu.Lock()
	f.events = append(f.events, ev)
	onExited := f.onExited
	f.mu.Unlock()
	if onExited != nil && ev["type"] == "dev.qory.run.exited" {
		onExited()
	}
	return nil
}

// digest is the server's digest of a document, as the contract's headers carry it.
func digest(doc string) string {
	sum := sha256.Sum256([]byte(doc))
	return "sha256=" + hex.EncodeToString(sum[:])
}

// byType is the events the server accepted, by type.
func (f *fakeServer) byType() map[string][]map[string]any {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := map[string][]map[string]any{}
	for _, ev := range f.events {
		typ, _ := ev["type"].(string)
		data, _ := ev["data"].(map[string]any)
		out[typ] = append(out[typ], data)
	}
	return out
}

// pinLine is forager.yaml's apiary_public_key for a server's signing key.
func pinLine(k *accesskey.Key) string {
	return "[{alg: ed25519, public_key: " + k.PublicKey().String() + "}]"
}

// serverFile writes forager.yaml with the fake server as gateway.server, its access key
// id and its pin, and what more the test wants after it, and the machine's access key
// secret beside it, the directory mode 0700. more continues the gateway section when it
// is indented by two spaces, and starts a section of its own when it is not.
func serverFile(t *testing.T, srv *fakeServer, more string) {
	t.Helper()
	writeFile(t, filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "qory", "forager.yaml"), "apiVersion: qory.dev/v1alpha1\ngateway:\n  server:\n    url: "+srv.URL+"\n    access_key_id: "+testAccessKey+"\n    apiary_public_key: "+pinLine(srv.signer)+"\n"+more)
	writeSecret(t, srv.key)
}

// writeSecret writes the machine's access-key-secret, replacing one there, in the
// forager.yaml's directory made mode 0700.
func writeSecret(t *testing.T, k *accesskey.Key) {
	t.Helper()
	dir := foragerdir.Dir(filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "qory"))
	if _, err := dir.Ensure(); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(dir.Path(foragerdir.SecretFile)); err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	if err := dir.WriteSecret(k); err != nil {
		t.Fatal(err)
	}
}

// fakeRuntime writes a program that stands in for a runtime: it prints its run id and
// its arguments, checks that the proxy and the run's socket are in its environment, and
// exits with the status QORY_TEST_EXIT names, 3 when unset.
func fakeRuntime(t *testing.T) string {
	t.Helper()
	script := filepath.Join(t.TempDir(), "fake-runtime")
	writeFile(t, script, `#!/bin/sh
echo "hello from $QORY_RUN_ID with $*"
echo "harness $QORY_HARNESS_HOME A=$A"
test -n "$HTTP_PROXY" || exit 9
test -n "$QORY_RUN_SOCKET" || exit 8
exit ${QORY_TEST_EXIT:-3}
`)
	if err := os.Chmod(script, 0o755); err != nil {
		t.Fatal(err)
	}
	return script
}

// composedForFake composes the two-modules fixture for claude with the fake runtime as
// claude's program, through harness.launch in the user's file, keeping --settings so
// Forager installs its hooks into a copy of the composed settings.
func composedForFake(t *testing.T, root, script string) {
	t.Helper()
	user := filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "qory", "qory.yaml")
	writeFile(t, user, `apiVersion: qory.dev/v1alpha1
harness:
  launch:
    claude:
      command: `+script+`
      args:
        - [--settings, "${dir}/settings.json"]
`)
	if out, err := run(t, "harness", "compose", "--runtime", "claude", "--no-links"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
}

// events reads the events of the one run recorded under the checkout and returns them
// by type, with the run directory.
func events(t *testing.T, root string) (string, map[string][]map[string]any) {
	t.Helper()
	runs, err := os.ReadDir(runsDir(t, root))
	if err != nil {
		t.Fatal(err)
	}
	if len(runs) != 1 {
		t.Fatalf("%d runs recorded, want 1", len(runs))
	}
	dir := filepath.Join(runsDir(t, root), runs[0].Name())
	data, err := os.ReadFile(filepath.Join(dir, "events.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	byType := map[string][]map[string]any{}
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		var ev struct {
			Type string         `json:"type"`
			Data map[string]any `json:"data"`
		}
		if err := json.Unmarshal([]byte(line), &ev); err != nil {
			t.Fatalf("%s: %v", line, err)
		}
		byType[ev.Type] = append(byType[ev.Type], ev.Data)
	}
	return dir, byType
}

// firstSession is the directory of the run's first session in the run directory dir,
// sessions/1, where Forager writes that session's files, such as the copy of Claude
// Code's settings with its hooks.
func firstSession(dir string) string { return filepath.Join(dir, "sessions", "1") }

// sessionStarted is the data of the one session's dev.qory.session.started, which
// has the runtime, its command, its arguments and, behind a wall, the image.
func sessionStarted(t *testing.T, evs map[string][]map[string]any) map[string]any {
	t.Helper()
	started := evs["dev.qory.session.started"]
	if len(started) != 1 {
		t.Fatalf("session.started %v", started)
	}
	return started[0]
}

// sessionApplied is the dev.qory.run.policy_applied of the one session, with the
// variables it got: the run's open records one before it, with none.
func sessionApplied(t *testing.T, evs map[string][]map[string]any) map[string]any {
	t.Helper()
	applied := evs["dev.qory.run.policy_applied"]
	if len(applied) != 2 {
		t.Fatalf("run.policy_applied %v, want the open's and the session's", applied)
	}
	return applied[1]
}

// TestRunRecordsTheSession runs the composed runtime through Forager: the launch
// spec is the template with the configuration over it plus the arguments after --, the
// runtime sees the proxy, the socket and the launch's variables, the policy in the configuration directory is
// applied, the hooks are installed into a copy of the composed settings, the record is
// written in the checkout's folder under the state directory, the last line names it,
// and the exit status is the runtime's, reported once.
func TestRunRecordsTheSession(t *testing.T) {
	root := newCheckout(t)
	copyFixture(t, "two-modules", root)
	script := fakeRuntime(t)
	composedForFake(t, root, script)
	writeFile(t, filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "qory", "forager.yaml"), "apiVersion: qory.dev/v1alpha1\ngateway:\n  egress:\n    mode: enforce\n    allow: [example.com]\n")
	out, err := run(t, "run", "claude", "--", "--extra", "one")
	if err == nil || cmd.ExitCode(err) != 3 || !errors.Is(err, cmd.ErrReported) {
		t.Fatalf("run returned %v (exit %d)\n%s", err, cmd.ExitCode(err), out)
	}
	// The launch's variables reach the runtime: the home, and the fragment's A, which the
	// settings do not hold.
	wants(t, out, "harness "+filepath.Join(root, ".qory", "harness")+" A=core")
	dir, evs := events(t, root)
	wants(t, out, "hello from ", " with --settings ", " --extra one", "claude exited 3\n")
	if !strings.HasSuffix(out, "\nqory run: the record is in "+dir+"\n") {
		t.Errorf("the last line does not name the record %s:\n%s", dir, out)
	}
	if session := sessionStarted(t, evs); session["command"] != cmd.LastStandIn() || session["interactive"] != false {
		t.Errorf("session.started %v", session)
	}
	started := evs["dev.qory.run.started"]
	if len(started) != 1 {
		t.Fatalf("run.started %v", started)
	}
	if labels, _ := started[0]["labels"].(map[string]any); len(labels) != 2 || labels["forge"] != "git.example.com" || labels["repository"] != "acme/app" {
		t.Errorf("the labels from the origin remote: %v", started[0]["labels"])
	}
	if applied := sessionApplied(t, evs); applied["mode"] != "enforce" || applied["source"] != "config" {
		t.Errorf("run.policy_applied %v", applied)
	}
	exited := evs["dev.qory.run.exited"]
	if len(exited) != 1 || exited[0]["exit_code"] != float64(3) || exited[0]["state"] != "failed" {
		t.Errorf("run.exited %v", exited)
	}
	if len(evs[event.RunRegistered]) != 0 || len(evs["dev.qory.ping"]) != 0 {
		t.Error("a run with no server configured was recorded as registered, or pinged")
	}
	log, err := os.ReadFile(filepath.Join(dir, "output.log"))
	if err != nil || !strings.Contains(string(log), "hello from ") {
		t.Errorf("output.log: %v\n%s", err, log)
	}
	settings, err := os.ReadFile(filepath.Join(firstSession(dir), "settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	exe, _ := os.Executable()
	wants(t, string(settings), exe+" run forward", "SessionEnd")
	lacks(t, string(settings), "QORY_HARNESS_HOME")
	// The copy's env has only the fixed variables of Forager's Claude Code descriptor.
	var copied struct {
		Env map[string]string `json:"env"`
	}
	if err := json.Unmarshal(settings, &copied); err != nil {
		t.Fatal(err)
	}
	if want := map[string]string{"CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC": "1", "CLAUDE_CODE_DISABLE_OFFICIAL_MARKETPLACE_AUTOINSTALL": "1", "CLAUDE_CODE_MAX_RETRIES": "15", "DISABLE_AUTOUPDATER": "1"}; !maps.Equal(copied.Env, want) {
		t.Errorf("the settings copy's env is %v, want %v", copied.Env, want)
	}
	if !strings.Contains(string(settings), "\"timeout\"") {
		t.Error("the hook has no timeout")
	}
}

// TestRunExitsZeroQuietly is a runtime that exited 0: no error, a success line naming
// the record, the last line naming it in full, and no policy means observe. The state
// directory, its runs directory and the checkout's folder are this user's alone, mode
// 0700, made so where they were not.
func TestRunExitsZeroQuietly(t *testing.T) {
	root := newCheckout(t)
	copyFixture(t, "two-modules", root)
	composedForFake(t, root, fakeRuntime(t))
	t.Setenv("QORY_TEST_EXIT", "0")
	state := filepath.Join(os.Getenv("XDG_STATE_HOME"), "qory")
	if err := os.MkdirAll(filepath.Join(state, "runs"), 0o755); err != nil {
		t.Fatal(err)
	}
	const id = "0191f2a4-3c5e-7b8d-9e0f-1a2b3c4d5e6f"
	out, err := run(t, "run", "--run-id", id)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	record := filepath.Join(runsDir(t, root), id)
	wants(t, out, "claude exited 0\n")
	if strings.Count(out, "recorded in") != 0 {
		t.Errorf("the record is named twice:\n%s", out)
	}
	if !strings.HasSuffix(out, "\nqory run: the record is in "+record+"\n") {
		t.Errorf("the last line does not name the record %s:\n%s", record, out)
	}
	for _, d := range []string{state, filepath.Join(state, "runs"), runsDir(t, root)} {
		if info, err := os.Stat(d); err != nil || info.Mode().Perm() != 0o700 {
			t.Errorf("%s: %v, %v", d, info.Mode(), err)
		}
	}
	_, evs := events(t, root)
	if applied := sessionApplied(t, evs); applied["mode"] != "observe" || applied["source"] != "none" {
		t.Errorf("run.policy_applied %v", applied)
	}
}

// TestRunRefusesWhatItCannotStart is the runs that never start: a runtime qory cannot
// compose for, two runtimes named, a forager.yaml that does not read, and a stack that
// does not read. All but the runtime leave no record: qory stops each of them before the
// run opens. The runtime is checked by the compose, after the open, so its run's record says
// it failed with no session started.
func TestRunRefusesWhatItCannotStart(t *testing.T) {
	root := newCheckout(t)
	copyFixture(t, "two-modules", root)
	composedForFake(t, root, fakeRuntime(t))
	if _, err := run(t, "run", "claude", "codex"); cmd.ExitCode(err) != cmd.ExitInput {
		t.Errorf("two runtimes: %v", err)
	}
	writeFile(t, filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "qory", "forager.yaml"), "apiVersion: qory.dev/v1alpha1\ngateway:\n  egress:\n    mode: log\n")
	if _, err := run(t, "run"); err == nil || !strings.Contains(err.Error(), "Set gateway.egress.mode to observe or enforce.") {
		t.Errorf("unreadable forager.yaml: %v", err)
	}
	if err := os.Remove(filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "qory", "forager.yaml")); err != nil {
		t.Fatal(err)
	}
	if ids := recorded(t, root); len(ids) != 0 {
		t.Errorf("a run refused before its open left records %v", ids)
	}
	if _, err := run(t, "run", "no-such-runtime"); cmd.ExitCode(err) != cmd.ExitInput {
		t.Errorf("a runtime qory does not know: %v", err)
	}
	if ends := endsOf(t, root); !slices.Equal(ends, []string{"failed/no_session/-1"}) {
		t.Errorf("the run of a runtime qory does not know ended %v", ends)
	}
	clearRuns(t, root)
	configure(t, root, []string{"no-such-key: 1"}, nil)
	if _, err := run(t, "run", "claude"); cmd.ExitCode(err) != cmd.ExitInput {
		t.Errorf("a stack that does not read: %v", err)
	}
	if ids := recorded(t, root); len(ids) != 0 {
		t.Errorf("a run refused before its open left records %v", ids)
	}
}

// TestRunExpandsTheIntegrationsTheMachineDeclares declares integrations found on the
// PATH. qory config describes every one and lists it and the credential it defines. A
// run under a policy of its own describes the ones the policy selects and names the
// program it found: one that does not describe stops the run before it starts, with the
// program's line, and leaves no record, and one the policy does not select is not
// described. With a server, which supplies the policy, every one is described. A name
// the credentials section defines as well is named on a line of its own, and a run does
// not describe that integration, which config still does.
func TestRunExpandsTheIntegrationsTheMachineDeclares(t *testing.T) {
	root := newCheckout(t)
	copyFixture(t, "two-modules", root)
	composedForFake(t, root, fakeRuntime(t))
	bin := t.TempDir()
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	writeFile(t, filepath.Join(bin, "qory-tracker"), "#!/bin/sh\ntest \"$1\" = describe || exit 64\necho '{\"version\": 1, \"name\": \"tracker\", \"title\": \"Tracker\", \"program_version\": \"0.3.0\", \"settings\": {\"type\": \"object\"}, \"roles\": {\"credential\": {\"argument\": \"[A-Z]+\", \"hosts\": [\"tracker.acme.example\"]}}}'\n")
	writeFile(t, filepath.Join(bin, "qory-broken"), "#!/bin/sh\necho 'the settings file is missing' >&2\nexit 1\n")
	for _, p := range []string{"qory-tracker", "qory-broken"} {
		if err := os.Chmod(filepath.Join(bin, p), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	tracker, err := filepath.EvalSymlinks(filepath.Join(bin, "qory-tracker"))
	if err != nil {
		t.Fatal(err)
	}
	broken := filepath.Join(filepath.Dir(tracker), "qory-broken")
	file := filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "qory", "forager.yaml")
	writeFile(t, file, "apiVersion: qory.dev/v1alpha1\ngateway:\n  integrations:\n    tracker: {settings: {project: SHOP}}\n")
	out, err := run(t, "config")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	wants(t, out, "gateway.credentials.tracker", "integration tracker", "gateway.integrations.tracker", tracker+" 0.3.0")
	policy := func(name string) string {
		path := filepath.Join(t.TempDir(), "policy.yaml")
		writeFile(t, path, "version: 1\negress:\n  mode: observe\ncredentials:\n  - {name: "+name+", argument: SHOP}\n")
		return path
	}
	t.Setenv("QORY_TEST_EXIT", "0")
	writeFile(t, file, "apiVersion: qory.dev/v1alpha1\ngateway:\n  integrations:\n    tracker: {settings: {project: SHOP}}\n    broken: {}\n")
	out, err = run(t, "run")
	if err != nil {
		t.Fatalf("a run that selects no integration: %v\n%s", err, out)
	}
	lacks(t, out, "integration tracker", "integration broken")
	if err := os.RemoveAll(runsDir(t, root)); err != nil {
		t.Fatal(err)
	}
	// A policy that selects a credential runs without a wall too: once the integration
	// it selects is described, the gateway starts its credential adapter, which this
	// stub is not.
	out, err = run(t, "run", "--policy", policy("tracker"))
	wants(t, out, "qory run: integration tracker: "+tracker+" 0.3.0\n")
	lacks(t, out, "integration broken")
	if err == nil || !strings.Contains(err.Error(), "credential tracker: the adapter "+tracker+": exit status 64") {
		t.Errorf("a run that selects tracker: %v", err)
	}
	// Forager stopped the run once it had started its record: qory prints the error,
	// then the line that names the record.
	if ids := recorded(t, root); len(ids) != 1 || !strings.HasSuffix(out, "exit status 64: \nqory run: the record is in "+filepath.Join(runsDir(t, root), ids[0])+"\n") || !errors.Is(err, cmd.ErrReported) {
		t.Errorf("a run stopped after its record started: %v, %v\n%s", ids, err, out)
	}
	if err := os.RemoveAll(runsDir(t, root)); err != nil {
		t.Fatal(err)
	}
	want := "Fix the program of gateway.integrations.broken.\n  " + broken + " describe: exit status 1: the settings file is missing."
	if _, err := run(t, "run", "--policy", policy("broken")); cmd.ExitCode(err) != cmd.ExitInput || !strings.Contains(err.Error(), want) {
		t.Errorf("a run that selects broken: %v", err)
	}
	if _, err := run(t, "config"); cmd.ExitCode(err) != cmd.ExitInput || !strings.Contains(err.Error(), want) {
		t.Errorf("config with an integration that does not describe: %v", err)
	}
	if ids := recorded(t, root); len(ids) != 0 {
		t.Error("a run that did not start left a record")
	}
	srv := newFakeServer(t, "")
	walledServerFile(t, srv, "  integrations:\n    broken: {}\n")
	if _, err := run(t, "run"); cmd.ExitCode(err) != cmd.ExitInput || !strings.Contains(err.Error(), want) {
		t.Errorf("a run whose policy the server supplies: %v", err)
	}
	writeFile(t, file, "apiVersion: qory.dev/v1alpha1\ngateway:\n  credentials:\n    tracker:\n      env: TRACKER_TOKEN\n      hosts: [tracker.acme.example]\n      auth: {scheme: bearer}\n  integrations:\n    tracker: {settings: {project: SHOP}}\n"+passingWall(t))
	line := "forager.yaml: gateway.credentials.tracker defines the credential tracker, and gateway.integrations.tracker defines none\n"
	out, err = run(t, "config")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	wants(t, out, "qory config: "+line, tracker+" 0.3.0, shadowed by gateway.credentials.tracker")
	out, err = run(t, "run")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	wants(t, out, "qory run: "+line)
	// A run describes every integration when the server supplies the policy, but one
	// the credentials section shadows defines nothing for it and is not described.
	walledServerFile(t, srv, "  credentials:\n    broken:\n      env: BROKEN_TOKEN\n      hosts: [broken.acme.example]\n      auth: {scheme: bearer}\n  integrations:\n    broken: {}\n")
	out, err = run(t, "run")
	if err != nil {
		t.Fatalf("a run with a shadowed integration that does not describe: %v\n%s", err, out)
	}
	wants(t, out, "qory run: forager.yaml: gateway.credentials.broken defines the credential broken, and gateway.integrations.broken defines none\n")
	if _, err := run(t, "config"); cmd.ExitCode(err) != cmd.ExitInput || !strings.Contains(err.Error(), want) {
		t.Errorf("config describes a shadowed integration: %v", err)
	}
}

// TestConfigRefusesAProgramInTheCheckoutAlone runs qory config from a directory that is
// no git working tree, above the program forager.yaml names: the program is
// described. From a checkout that holds the program, it is refused.
func TestConfigRefusesAProgramInTheCheckoutAlone(t *testing.T) {
	dir := emptyDir(t)
	program := filepath.Join(dir, "tools", "acme-tracker")
	writeFile(t, program, "#!/bin/sh\necho '{\"version\": 1, \"name\": \"tracker\", \"title\": \"Tracker\", \"program_version\": \"0.3.0\", \"settings\": {\"type\": \"object\"}, \"roles\": {\"credential\": {\"argument\": \"[A-Z]+\", \"hosts\": [\"tracker.acme.example\"]}}}'\n")
	if err := os.Chmod(program, 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "qory", "forager.yaml"), "apiVersion: qory.dev/v1alpha1\ngateway:\n  integrations:\n    tracker: {program: "+program+"}\n")
	out, err := run(t, "config")
	if err != nil {
		t.Fatalf("config outside a checkout: %v\n%s", err, out)
	}
	wants(t, out, program+" 0.3.0")
	runGit(t, dir, "init", "--quiet", "--initial-branch=main")
	if _, err := run(t, "config"); cmd.ExitCode(err) != cmd.ExitInput || !strings.Contains(err.Error(), "inside "+dir+", which a run may write") {
		t.Errorf("config in the checkout that holds the program: %v", err)
	}
}

// TestForwardHandsAHookToTheRun is the hidden forward verb: it sends its stdin to the
// socket the environment names as one hooks record, prints nothing and exits 0; with
// no socket in the environment it still exits 0 and says why on stderr.
func TestForwardHandsAHookToTheRun(t *testing.T) {
	emptyDir(t)
	dir, err := os.MkdirTemp("", "qory-test-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	path := filepath.Join(dir, "sock")
	ln, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	got := make(chan string, 1)
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			got <- err.Error()
			return
		}
		defer conn.Close()
		conn.SetReadDeadline(time.Now().Add(5 * time.Second))
		var b strings.Builder
		buf := make([]byte, 4096)
		for {
			n, err := conn.Read(buf)
			b.Write(buf[:n])
			if err != nil {
				break
			}
		}
		got <- b.String()
	}()
	t.Setenv("QORY_RUN_SOCKET", path)
	var out strings.Builder
	root := cmd.Root()
	root.SetArgs([]string{"run", "forward"})
	root.SetIn(strings.NewReader(`{"hook_event_name":"Stop","session_id":"s1"}`))
	root.SetOut(&out)
	root.SetErr(&out)
	if err := root.Execute(); err != nil {
		t.Fatal(err)
	}
	if out.Len() != 0 {
		t.Errorf("forward printed %q", out.String())
	}
	line := <-got
	wants(t, line, `"source":"hooks"`, `"hook_event_name":"Stop"`)
	if c, _, _ := root.Find([]string{"run", "forward"}); !c.Hidden {
		t.Error("forward is in the help")
	}
	t.Setenv("QORY_RUN_SOCKET", "")
	root = cmd.Root()
	root.SetArgs([]string{"run", "forward"})
	root.SetIn(strings.NewReader(`{}`))
	root.SetOut(&out)
	root.SetErr(&out)
	if err := root.Execute(); err != nil {
		t.Fatal(err)
	}
	wants(t, out.String(), "QORY_RUN_SOCKET")
}

// staticELF writes the smallest file the wall takes for a static Linux executable: an
// ELF header with no program headers. Nothing in these tests executes it.
func staticELF(t *testing.T) string {
	t.Helper()
	h := make([]byte, 64)
	copy(h, []byte{0x7f, 'E', 'L', 'F', 2, 1, 1})
	h[16], h[18], h[20] = 2, 0x3e, 1 // an executable, x86-64, version 1
	h[52], h[54], h[58] = 64, 56, 64 // the sizes of the header, a program header, a section header
	path := filepath.Join(t.TempDir(), "qory-linux")
	if err := os.WriteFile(path, h, 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

// fakeDocker writes a program that stands in for docker: it logs every command line,
// answers what the wall reads, a network's gateway and its subnets, and, as Docker
// Engine 28, the engine's version a run with nested Docker asks for, the CPUs of a
// machine with 8 that a run with a CPU limit reads in the relay, adds an IPv6
// subnet to the inside network created with --ipv6, answers that it holds no image by
// reference, as an engine that has not pulled it, and for run logs the environment
// file, prints a line and exits 4, as a container's runtime would. It runs the arms of
// [agentImageAnswers] for the agent image and an agent's container with a transcript
// bind. A container of a push check, a scope check or a step exits 0 and prints nothing.
func fakeDocker(t *testing.T) (string, string) {
	t.Helper()
	dir := t.TempDir()
	log := filepath.Join(dir, "docker.log")
	ipv6 := filepath.Join(dir, "ipv6")
	script := filepath.Join(dir, "docker")
	writeFile(t, script, `#!/bin/sh
echo "$*" >> `+log+`
case "$*" in
"network create "*" --ipv6 "*) : > `+ipv6+` ;;
"network create "*" --internal "*) rm -f `+ipv6+` ;;
"network inspect "*.Subnet*) test -e `+ipv6+` && { echo "172.30.0.0/16 fd00:db8::/64 "; exit 0; } ;;
"image inspect --format {{json .RepoDigests}} "*) echo "Error response from daemon: No such image: $5" >&2; exit 1 ;;
*qory-push-check-*)
	case "$1" in
	create) echo c0ffee ;;
	inspect) echo '{"Status":"exited","ExitCode":0,"Error":""}' ;;
	esac
	exit 0 ;;
"info --format {{json .SecurityOptions}}"*) printf '["name=seccomp,profile=builtin"]\nrunc\n\n'; exit 0 ;;
"exec "*" /qory/qory run relay cpu-files") echo '{"/sys/devices/system/cpu/online":"0-7"}'; exit 0 ;;
"start "*"-step") exit 0 ;;
"inspect "*.State.Status*"-step") echo "exited 0 false"; exit 0 ;;
`+agentImageAnswers(t, dir)+`
esac
case "$1 $2" in
"version --format") echo "28.0.0" ;;
"network inspect")
	case "$*" in
	*.Subnet*) echo "172.30.0.0/16 " ;;
	*) echo "172.30.0.1 " ;;
	esac ;;
"logs "*) echo "relay: listening" ;;
"run "*)
	while [ $# -gt 0 ]; do
		if [ "$1" = --env-file ]; then sed 's/^/env: /' "$2" >> `+log+`; fi
		shift
	done
	echo "inside the container"
	exit 4 ;;
esac
`)
	if err := os.Chmod(script, 0o755); err != nil {
		t.Fatal(err)
	}
	return script, log
}

// agentImageAnswers returns the arms of a shell case on "$*" for a program in place of
// docker, which print what the engine prints for the agent image, and writes the files
// the arms read into dir. For the image's Config, an arm prints a Config with no user and
// HOME=/home/agent. For a docker cp out of a container of it, an arm prints the tar of a
// directory owned by root, mode 0755, for /, /home and /home/agent, and for any other
// path prints "Could not find the file" to stderr and exits 1. An agent's container
// with a transcript bind starts with create and then start --attach: the arm for create
// writes its arguments into a script, and the arm for start --attach runs that script,
// which runs the program again as docker run with them, so the program's arm for run
// starts the container.
func agentImageAnswers(t *testing.T, dir string) string {
	t.Helper()
	var b bytes.Buffer
	w := tar.NewWriter(&b)
	if err := w.WriteHeader(&tar.Header{Name: "agent/", Typeflag: tar.TypeDir, Mode: 0o755, ModTime: time.Unix(0, 0)}); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	dirTar := filepath.Join(dir, "dir.tar")
	if err := os.WriteFile(dirTar, b.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	created := filepath.Join(dir, "created")
	return `"image inspect --format {{json .Config}} "*) echo '{"User":"","Env":["PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin","HOME=/home/agent"]}'; exit 0 ;;
"cp "*":/ -"|"cp "*":/home -"|"cp "*":/home/agent -") cat ` + dirTar + `; exit 0 ;;
"cp "*":/"*" -")
	src=$2
	if [ "$src" = --follow-link ]; then src=$3; fi
	echo "Error response from daemon: Could not find the file ${src#*:} in container ${src%%:*}" >&2
	exit 1 ;;
"create --rm "*)
	shift
	{
		printf "exec '%s' run" "$0"
		for a do printf " '%s'" "$(printf '%s' "$a" | sed "s/'/'\\\\''/g")"; done
	} > ` + created + `
	exit 0 ;;
"start --attach "*) exec /bin/sh ` + created + ` ;;`
}

// containerRun matches a docker run in the fake docker's log: the start of the agent's
// container or of the setup container. The relay's container starts as the run opens,
// with docker create and start.
var containerRun = regexp.MustCompile(`(?m)^run `)

// passingWall is a wall section whose docker is a program that stands in for it and
// runs the agent's container on this machine: the runtime's entrypoint, with its
// arguments, the variables of the container's environment file and PATH alone, and
// the signals the session sends; QORY_TEST_EXIT of the docker command's environment
// passes into it, as the wall passes no variable of Forager's name. The variables of the
// file QORY_TEST_IMAGE_ENV names, when it is set, stand for the image's environment,
// under the container's. The exec step in front of the launch is the real qory run
// exec: this test binary through its QORY_TEST_EXEC hook, with Forager's arguments, in
// place of qory's Linux build inside, which this machine does not have at its path; the
// program after its -- starts through the script again, without the hook's variable.
// The agent-env step of a walled run of Claude Code is skipped, and the launch after its
// -- starts through the script again: the verb makes the agent's home at a fixed path
// of the container, which this machine shares between tests or, on a Mac, has below a
// link. The run's preparation script runs as it is, with a program that exits 0 in place of
// each setup command, which runs through qory's Linux build inside. A run on a machine that holds an access key needs a wall;
// this one lets such a run reach its runtime as an unwalled run would. It runs the arms
// of [agentImageAnswers] for the agent image and an agent's container with a transcript
// bind.
func passingWall(t *testing.T) string {
	t.Helper()
	bin, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	enter := filepath.Join(dir, "enter")
	prepared := filepath.Join(dir, "prepared.sh")
	writeFile(t, enter, `#!/bin/sh
f=$1
shift
if [ "$f" = - ]; then
	unset QORY_TEST_EXEC
else
	if [ -n "$QORY_TEST_IMAGE_ENV" ]; then
		while IFS= read -r line; do
			export "$line"
		done < "$QORY_TEST_IMAGE_ENV"
	fi
	unset QORY_TEST_IMAGE_ENV
	while IFS= read -r line; do
		export "$line"
	done < "$f"
fi
if [ "$1" = `+wall.HelperPath+` ] && [ "$2" = run ] && [ "$3" = exec ]; then
	shift 3
	seen=
	for a do
		shift
		if [ -z "$seen" ] && [ "$a" = -- ]; then
			set -- "$@" -- /bin/sh `+enter+` -
			seen=1
			continue
		fi
		set -- "$@" "$a"
	done
	QORY_TEST_EXEC=1 exec '`+bin+`' -test.run='^$' -- "$@"
fi
if [ "$1" = `+wall.HelperPath+` ] && [ "$2" = run ] && [ "$3" = agent-env ]; then
	while [ $# -gt 0 ] && [ "$1" != -- ]; do shift; done
	shift
	exec /bin/sh `+enter+` - "$@"
fi
if [ "$1" = /bin/sh ] && [ "${2##*/}" = `+session.PreparationScript+` ]; then
	sed "s|^setup .*|true|" "$2" > `+prepared+`
	shift 2
	exec /bin/sh `+prepared+` "$@"
fi
exec "$@"
`)
	script := filepath.Join(dir, "docker")
	writeFile(t, script, `#!/bin/sh
case "$*" in
`+agentImageAnswers(t, dir)+`
esac
case "$1 $2" in
"network inspect") echo "172.30.0.1 " ;;
"logs "*) echo "relay: listening" ;;
"run --rm")
	shift 2
	envfile=
	entry=
	runtimesrc=
	runtimedst=
	while [ $# -gt 0 ]; do
		case "$1" in
		--rm|--interactive|--tty|--init|--no-healthcheck) shift ;;
		--env-file) envfile=$2; shift 2 ;;
		--mount)
			case "$2" in
			*dst=/qory/runtime/*)
				runtimesrc=${2#*src=}; runtimesrc=${runtimesrc%%,*}
				runtimedst=${2#*dst=}; runtimedst=${runtimedst%%,*} ;;
			esac
			shift 2 ;;
		--entrypoint) entry=$2; shift 3; break ;;
		*) shift 2 ;;
		esac
	done
	if [ -n "$runtimedst" ]; then
		for a do
			shift
			case "$a" in
			"$runtimedst"/*) a=$runtimesrc${a#"$runtimedst"} ;;
			esac
			set -- "$@" "$a"
		done
	fi
	exec env -i PATH="$PATH" ${QORY_TEST_EXIT+QORY_TEST_EXIT=$QORY_TEST_EXIT} ${QORY_TEST_IMAGE_ENV+QORY_TEST_IMAGE_ENV=$QORY_TEST_IMAGE_ENV} /bin/sh `+enter+` "$envfile" "$entry" "$@" ;;
esac
`)
	if err := os.Chmod(script, 0o755); err != nil {
		t.Fatal(err)
	}
	return "wall:\n  adapter: docker\n  image: example.com/agent:1\n  command: " + script + "\n  helper: " + staticELF(t) + "\n  user: \"1000:1000\"\n"
}

// walledServerFile is [serverFile] with the wall of [passingWall] after more.
func walledServerFile(t *testing.T, srv *fakeServer, more string) {
	t.Helper()
	serverFile(t, srv, more+passingWall(t))
}

// TestRunRefusesAProgramUnderAReadWriteMount declares an integration whose program is
// in a directory the wall mounts: mounted read-write, --mount or wall.mounts, the
// container could rewrite it, and run and config refuse it; mounted read-only, the run
// describes it and names it.
func TestRunRefusesAProgramUnderAReadWriteMount(t *testing.T) {
	root := newCheckout(t)
	copyFixture(t, "two-modules", root)
	composedForFake(t, root, "claude")
	docker, _ := fakeDocker(t)
	helper := staticELF(t)
	tools := t.TempDir()
	program := filepath.Join(tools, "bin", "acme-tracker")
	writeFile(t, program, "#!/bin/sh\ntest \"$1\" = describe || exit 64\necho '{\"version\": 1, \"name\": \"tracker\", \"title\": \"Tracker\", \"program_version\": \"0.3.0\", \"settings\": {\"type\": \"object\"}, \"roles\": {\"credential\": {\"argument\": \"[A-Z]+\", \"hosts\": [\"tracker.acme.example\"]}}}'\n")
	if err := os.Chmod(program, 0o755); err != nil {
		t.Fatal(err)
	}
	resolvedProgram, err := filepath.EvalSymlinks(program)
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "qory", "forager.yaml")
	wallSection := "wall:\n  adapter: docker\n  image: example.com/agent:1\n  command: " + docker + "\n  helper: " + helper + "\n"
	integrations := "gateway:\n  integrations:\n    tracker: {program: " + program + "}\n"
	writeFile(t, file, "apiVersion: qory.dev/v1alpha1\n"+wallSection+integrations)
	policy := filepath.Join(t.TempDir(), "policy.yaml")
	writeFile(t, policy, "version: 1\negress:\n  mode: observe\ncredentials:\n  - {name: tracker, argument: SHOP}\n")
	refused := "inside " + tools + ", which a run may write"
	if _, err := run(t, "run", "claude", "--policy", policy, "--mount", tools); cmd.ExitCode(err) != cmd.ExitInput || !strings.HasPrefix(err.Error(), "make the mount "+tools+" read-only") {
		t.Errorf("a program under a read-write --mount: %v", err)
	}
	out, err := run(t, "run", "claude", "--policy", policy, "--mount", tools+":ro")
	wants(t, out, "qory run: integration tracker: "+resolvedProgram+" 0.3.0\n")
	if err != nil && strings.Contains(err.Error(), refused) {
		t.Errorf("a program under a read-only --mount: %v", err)
	}
	writeFile(t, file, "apiVersion: qory.dev/v1alpha1\n"+wallSection+"  mounts: ["+tools+"]\n"+integrations)
	if _, err := run(t, "config"); cmd.ExitCode(err) != cmd.ExitInput || !strings.Contains(err.Error(), refused) {
		t.Errorf("config with the program under a read-write wall.mounts: %v", err)
	}
	writeFile(t, file, "apiVersion: qory.dev/v1alpha1\n"+wallSection+"  mounts: [\""+tools+":ro\"]\n"+integrations)
	if out, err := run(t, "config"); err != nil {
		t.Errorf("config with the program under a read-only wall.mounts: %v\n%s", err, out)
	}
}

// TestRunBehindAWall runs the composed runtime behind the Docker wall with a program
// standing in for docker: the wall section and the flags choose the wall and the image,
// the container is shown the checkout and nothing of this machine's environment but
// the variables named, the relay and the forwarder are qory's Linux build inside, the
// record, in the state directory, names the wall, and the exit status is the
// container's. The section names the container's user, because a machine that runs
// the tests as root has none to default to. The run has the route to qory, so the proxy
// URL has the user qory and a password, which tells Forager's forwarder the session, and
// QORY_HOST_URL is set.
func TestRunBehindAWall(t *testing.T) {
	root := newCheckout(t)
	copyFixture(t, "two-modules", root)
	composedForFake(t, root, "claude")
	docker, log := fakeDocker(t)
	helper := staticELF(t)
	foragerFile := filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "qory", "forager.yaml")
	writeFile(t, foragerFile, "wall:\n  adapter: docker\n  image: example.com/agent:1\n  command: "+docker+"\n  helper: "+helper+"\n  env: [AGENT_MODEL_KEY, NOT_SET_HERE]\n  user: \"1000:1000\"\n  cpus: \"2\"\n  memory: 4g\n  pids_limit: 4096\n")
	// The agent gets AGENT_MODEL_KEY and AGENT_FLAG_NAMED without the prefix.
	t.Setenv("AGENT_MODEL_KEY", "not-a-real-key")
	t.Setenv("HOST_ONLY", "stays outside")
	t.Setenv("AGENT_FLAG_NAMED", "goes in")

	sibling := t.TempDir()
	out, err := run(t, "run", "claude", "--image", "example.com/agent:2", "--env", "AGENT_FLAG_NAMED", "--mount", sibling+":ro", "--memory", "8g", "--shm-size", "2g", "--", "-p", "hi")
	if err == nil || cmd.ExitCode(err) != 4 {
		t.Fatalf("run returned %v (exit %d)\n%s", err, cmd.ExitCode(err), out)
	}
	wants(t, out, "inside the container", "claude exited 4")
	data, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	lines := string(data)
	wants(t, lines,
		"network create --internal",
		"--user 1000:1000 --cap-drop ALL",
		"--mount type=bind,src="+sibling+",dst="+sibling+",readonly",
		"--cpus 2 --memory 8g --shm-size 2g --pids-limit 4096",
		",dst=/sys/devices/system/cpu/online,readonly",
		"--entrypoint /qory/qory example.com/agent:2 run relay 3128=",
		"src="+helper+",dst=/qory/qory,readonly",
		"--mount type=bind,src="+copyWork(t, lines)+",dst="+copyWork(t, lines)+" ",
		"--entrypoint /qory/qory example.com/agent:2 run exec --unset ",
		",dst=/qory/runtime/claude,readonly",
		" -- /qory/runtime/claude/bin/claude --settings "+runsDir(t, root),
		" -p hi",
		"env: MODEL_KEY=not-a-real-key", "env: FLAG_NAMED=goes in", "env: HTTPS_PROXY=http://qory:", "@qory-proxy:3128\n", "env: QORY_HOST_URL=http://host.qory.invalid\n", "env: NO_PROXY=localhost,127.0.0.1,::1\n",
		"network rm",
	)
	lacks(t, lines, "HOST_ONLY", "NOT_SET_HERE", "env: PATH=", "env: HOME=", ".qory/runs", "env: AGENT_")
	// The record is bound read-only from the state directory, outside the checkout.
	wants(t, lines, "--mount type=bind,src="+runsDir(t, root)+string(filepath.Separator))
	// With a transcript bind the agent's container is created with the arguments of its
	// run, and the run follows, [agentImageAnswers]: the create's line is not counted.
	work, mounted := copyWork(t, lines), 0
	for _, line := range strings.Split(lines, "\n") {
		if !strings.HasPrefix(line, "create --rm ") {
			mounted += strings.Count(line, " --mount type=bind,src="+work+",")
		}
	}
	if mounted != 1 {
		t.Error("the copy is mounted more than once")
	}
	lacks(t, lines, " --mount type=bind,src="+root+",")
	if strings.Contains(strings.ReplaceAll(lines, "env: MODEL_KEY=not-a-real-key", ""), "not-a-real-key") {
		t.Error("a value of the environment is on a command line")
	}
	dir, evs := events(t, root)
	if started := evs["dev.qory.run.started"]; len(started) != 1 || started[0]["wall"] != "docker" {
		t.Errorf("run.started %v", started)
	}
	if session := sessionStarted(t, evs); session["image"] != "example.com/agent:2" {
		t.Errorf("session.started %v", session)
	} else if session["preparation"] != nil || session["setup_commands"] != nil {
		t.Errorf("a walled run whose run configuration lists no repositories has setup: %v", session)
	}
	settings, err := os.ReadFile(filepath.Join(firstSession(dir), "settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	wants(t, string(settings), "/qory/qory run forward")

	if err := os.RemoveAll(runsDir(t, root)); err != nil {
		t.Fatal(err)
	}
	composedForFake(t, root, fakeRuntime(t))
	// --wall none runs without the section's wall, as this machine's process.
	if out, err := run(t, "run", "claude", "--wall", "none"); cmd.ExitCode(err) != 3 {
		t.Fatalf("--wall none: %v (exit %d)\n%s", err, cmd.ExitCode(err), out)
	}
	if _, evs := events(t, root); evs["dev.qory.run.started"][0]["wall"] != nil || sessionStarted(t, evs)["preparation"] != nil {
		t.Errorf("--wall none still walled or prepared: %v", evs)
	}
}

// TestTheServersVariableWinsOverALaunchDefault is a walled run whose server's run
// configuration sets AGENT_ variables, which the agent gets without the prefix, one of
// the name harness.launch sets too, a default its
// author wrote: the agent gets the server's value, the launch's is left out and reported
// as overridden in dev.qory.run.policy_applied, and a server variable of another name
// reaches the agent; the fragment's A and B are the harness's own defaults. A value of
// --env the server's overrides is left out too, and qory says which host set the name.
func TestTheServersVariableWinsOverALaunchDefault(t *testing.T) {
	root := newCheckout(t)
	copyFixture(t, "two-modules", root)
	writeFile(t, filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "qory", "qory.yaml"), `apiVersion: qory.dev/v1alpha1
harness:
  launch:
    claude:
      command: claude
      args:
        - [--settings, "${dir}/settings.json"]
      env: {SHARED_NAME: from-launch}
`)
	if out, err := run(t, "harness", "compose", "--runtime", "claude", "--no-links"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	docker, log := fakeDocker(t)
	srv := newFakeServer(t, `{"version":1,"egress":{"mode":"observe"}}`)
	srv.variables = `{"AGENT_SHARED_NAME":{"value":"from-server"},"AGENT_SERVER_ONLY":{"value":"from-server"},"AGENT_LOG_LEVEL":{"value":"debug"}}`
	t.Setenv("AGENT_LOG_LEVEL", "info")
	serverFile(t, srv, "wall:\n  adapter: docker\n  image: example.com/agent:1\n  command: "+docker+"\n  helper: "+staticELF(t)+"\n  user: \"1000:1000\"\n")
	out, err := run(t, "run", "claude", "--env", "AGENT_LOG_LEVEL")
	if cmd.ExitCode(err) != 4 {
		t.Fatalf("run returned %v (exit %d)\n%s", err, cmd.ExitCode(err), out)
	}
	host := strings.TrimPrefix(srv.URL, "http://")
	wants(t, out, "qory run: AGENT_LOG_LEVEL from --env is not used: "+host+" sets it\n")
	data, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	wants(t, string(data), "env: SHARED_NAME=from-server\n", "env: SERVER_ONLY=from-server\n", "env: LOG_LEVEL=debug\n")
	lacks(t, string(data), "SHARED_NAME=from-launch")
	_, evs := events(t, root)
	for _, applied := range [][]map[string]any{evs["dev.qory.run.policy_applied"], srv.byType()["dev.qory.run.policy_applied"]} {
		if len(applied) != 2 {
			t.Fatalf("run.policy_applied %v, want the open's and the session's", applied)
		}
		got, _ := json.Marshal(applied[1]["variables"])
		if want := `[{"from":"harness","lost":[],"name":"A"},{"from":"harness","lost":[],"name":"B"},{"from":"apiary","given":"AGENT_LOG_LEVEL","lost":[{"from":"run","given":"AGENT_LOG_LEVEL","why":"overridden"}],"name":"LOG_LEVEL"},{"from":"apiary","given":"AGENT_SERVER_ONLY","lost":[],"name":"SERVER_ONLY"},{"from":"apiary","given":"AGENT_SHARED_NAME","lost":[{"from":"harness","why":"overridden"}],"name":"SHARED_NAME"}]`; string(got) != want {
			t.Errorf("run.policy_applied variables %s, want %s", got, want)
		}
	}
}

// TestRunRefusesAMountOfAnIntegrationsSettingFile is a walled run whose policy selects
// an integration with a <name>_file setting: a mount that is or contains that file
// stops the run before the session starts, as one that holds one of Forager's files, in
// either mode, and so does one that holds a link on the way to it, named as the link. A refused run starts no container, and its record says it failed.
func TestRunRefusesAMountOfAnIntegrationsSettingFile(t *testing.T) {
	root := newCheckout(t)
	copyFixture(t, "two-modules", root)
	composedForFake(t, root, "claude")
	docker, log := fakeDocker(t)
	program := filepath.Join(tempDir(t), "bin", "acme-tracker")
	// The program describes, and answers any other call with a token: the run's open
	// takes the credential before the session's mounts are checked.
	writeFile(t, program, "#!/bin/sh\ntest \"$1\" = describe || { echo '{\"version\": 1, \"token\": \"not-a-real-token\", \"apply\": [{\"hosts\": [\"tracker.acme.example\"], \"scheme\": \"bearer\"}]}'; exit 0; }\necho '{\"version\": 1, \"name\": \"tracker\", \"title\": \"Tracker\", \"program_version\": \"0.3.0\", \"settings\": {\"type\": \"object\"}, \"roles\": {\"credential\": {\"argument\": \"[A-Z]+\", \"hosts\": [\"tracker.acme.example\"]}}}'\n")
	if err := os.Chmod(program, 0o755); err != nil {
		t.Fatal(err)
	}
	keys := tempDir(t)
	token := filepath.Join(keys, "tracker-token")
	writeFile(t, token, "not read\n")
	// The setting's path goes through a link in a directory of its own.
	links := tempDir(t)
	link := filepath.Join(links, "tracker-token")
	if err := os.Symlink(token, link); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "qory", "forager.yaml")
	wallSection := "wall:\n  adapter: docker\n  image: example.com/agent:1\n  command: " + docker + "\n  helper: " + staticELF(t) + "\n  user: \"1000:1000\"\n"
	policy := filepath.Join(tempDir(t), "policy.yaml")
	writeFile(t, policy, "version: 1\negress:\n  mode: observe\ncredentials:\n  - {name: tracker, argument: SHOP}\n")
	for _, c := range []struct{ setting, mount, want string }{
		{token, keys + ":ro", "the mount " + keys + " contains " + token + ", which holds one of Forager's files; the agent could read it, so the run does not start. Mount a narrower path (mount_contains_forager_files)"},
		{token, token + ":ro", "the mount " + token + " is " + token + ", which holds one of Forager's files; the agent could read it, so the run does not start. Mount a narrower path (mount_contains_forager_files)"},
		{link, links + ":ro", "the mount " + links + " contains " + link + ", which leads to one of Forager's files, so the run does not start. Mount a narrower path (mount_contains_forager_files)"},
		{link, keys + ":ro", "the mount " + keys + " contains " + token + ", which holds one of Forager's files; the agent could read it, so the run does not start. Mount a narrower path (mount_contains_forager_files)"},
	} {
		writeFile(t, file, "apiVersion: qory.dev/v1alpha1\n"+wallSection+"gateway:\n  integrations:\n    tracker: {program: "+program+", settings: {project: SHOP, token_file: "+c.setting+"}}\n")
		out, err := run(t, "run", "claude", "--policy", policy, "--mount", c.mount)
		if err == nil || cmd.ExitCode(err) != 1 || err.Error() != c.want {
			t.Errorf("token_file %s, --mount %s: %v (exit %d), want %q\n%s", c.setting, c.mount, err, cmd.ExitCode(err), c.want, out)
		}
		wants(t, out, "the record is in")
	}
	if ends := endsOf(t, root); !slices.Equal(ends, repeated("failed//-1", 4)) {
		t.Errorf("the refused runs ended %v", ends)
	}
	if _, err := os.Stat(log); err == nil {
		data, _ := os.ReadFile(log)
		if containerRun.Match(data) {
			t.Errorf("a container was started:\n%s", data)
		}
	}
}

// TestRunRefusesAMountOfForagersFiles is a walled run with a mount of the home,
// which contains qory's configuration directory, and one of that directory itself:
// Forager stops both runs before the session starts, and qory says the agent could read the
// access key, with how the mount and the directory stand to each other. Without
// access-key-secret in the directory, it says the agent could change one of
// Forager's files, or read it through a read-only mount. A mount of a directory Forager keeps its own files in, the tools'
// sockets, says so, in either mode, and one of qory's state directory says the agent could change the
// run records, or read them through a read-only mount. A run refused so has a record
// that shows it failed, and its last line contains the record's path. Forager stops a
// run whose checkout contains the state directory too.
func TestRunRefusesAMountOfForagersFiles(t *testing.T) {
	root := newCheckout(t)
	copyFixture(t, "two-modules", root)
	composedForFake(t, root, "claude")
	docker, log := fakeDocker(t)
	configDir := filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "qory")
	writeFile(t, filepath.Join(configDir, "forager.yaml"), "wall:\n  adapter: docker\n  image: example.com/agent:1\n  command: "+docker+"\n  helper: "+staticELF(t)+"\n  user: \"1000:1000\"\n")
	home := os.Getenv("HOME")
	// The tools' sockets are made in the system's temporary directory: one apart from
	// the home, so a mount of it holds Forager's files and not the access key.
	tmp := tempDir(t)
	t.Setenv("TMPDIR", tmp)
	secret := filepath.Join(configDir, "access-key-secret")
	stateHome := os.Getenv("XDG_STATE_HOME")
	for _, c := range []struct {
		secret              bool
		mount, want, ending string
	}{
		{false, home + ":ro", "the mount " + home + " contains " + configDir + ", which holds one of Forager's files; the agent could read it, so the run does not start. Mount a narrower path (mount_contains_forager_files)", ""},
		{true, configDir + ":ro", "the mount " + configDir + " is " + configDir + ", which holds this machine's access key; the agent could read the key, so the run does not start. Mount a narrower path (mount_contains_forager_files)", ""},
		{true, tmp + ":ro", "the mount " + tmp + " contains " + filepath.Join(tmp, "qory-tool-"), ", which holds one of Forager's files; the agent could read it, so the run does not start. Mount a narrower path (mount_contains_forager_files)"},
		{true, filepath.Join(stateHome, "qory", "runs") + ":ro", "the mount " + filepath.Join(stateHome, "qory", "runs") + " lies inside " + filepath.Join(stateHome, "qory") + ", which holds qory's run records; the agent could read them, so the run does not start. Mount a narrower path (mount_contains_forager_files)", ""},
	} {
		if c.secret {
			writeFile(t, secret, "not read\n")
		}
		out, err := run(t, "run", "claude", "--mount", c.mount)
		if err == nil || cmd.ExitCode(err) != 1 || !strings.HasPrefix(err.Error(), c.want) || !strings.HasSuffix(err.Error(), c.ending) || c.ending == "" && err.Error() != c.want {
			t.Errorf("--mount %s: %v (exit %d), want %q ... %q\n%s", c.mount, err, cmd.ExitCode(err), c.want, c.ending, out)
		}
		lacks(t, out, "inside the container")
		wants(t, out, "the record is in")
	}
	if ends := endsOf(t, root); !slices.Equal(ends, repeated("failed//-1", 4)) {
		t.Errorf("the refused runs ended %v", ends)
	}
	if _, err := os.Stat(log); err == nil {
		data, _ := os.ReadFile(log)
		if containerRun.Match(data) {
			t.Errorf("a container was started:\n%s", data)
		}
	}
}

// TestRunRefusesAMountOfALinkOnTheWayToTheRecords is a walled run whose state home is
// a link, and one whose state home lies under a link. A read-write mount of the
// directory that contains the link contains the state directory as written, and stops
// the run with exit 2 before anything starts. Forager stops a read-only one
// before anything starts, and the line contains the link's path, as leading to the run
// records.
func TestRunRefusesAMountOfALinkOnTheWayToTheRecords(t *testing.T) {
	root := newCheckout(t)
	copyFixture(t, "two-modules", root)
	composedForFake(t, root, "claude")
	docker, log := fakeDocker(t)
	writeFile(t, filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "qory", "forager.yaml"), "wall:\n  adapter: docker\n  image: example.com/agent:1\n  command: "+docker+"\n  helper: "+staticELF(t)+"\n  user: \"1000:1000\"\n")
	links, real := tempDir(t), tempDir(t)
	home := filepath.Join(links, "state")
	if err := os.Symlink(real, home); err != nil {
		t.Fatal(err)
	}
	above, realAbove := tempDir(t), tempDir(t)
	user := filepath.Join(above, "user")
	if err := os.Symlink(realAbove, user); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		state, mount, want string
		exit               int
	}{
		{home, links, "make the mount " + links + " read-only, with :ro on --mount or in wall.mounts: it contains qory's state directory " + filepath.Join(home, "qory") + ", and a walled run may change any file in a read-write mount", cmd.ExitInput},
		{home, links + ":ro", "the mount " + links + " contains " + home + ", which leads to qory's run records, so the run does not start. Mount a narrower path (mount_contains_forager_files)", 1},
		{filepath.Join(user, ".local", "state"), above, "make the mount " + above + " read-only, with :ro on --mount or in wall.mounts: it contains qory's state directory " + filepath.Join(user, ".local", "state", "qory") + ", and a walled run may change any file in a read-write mount", cmd.ExitInput},
	} {
		t.Setenv("XDG_STATE_HOME", c.state)
		out, err := run(t, "run", "claude", "--mount", c.mount)
		if err == nil || cmd.ExitCode(err) != c.exit || err.Error() != c.want {
			t.Errorf("XDG_STATE_HOME=%s, --mount %s: %v (exit %d), want %q\n%s", c.state, c.mount, err, cmd.ExitCode(err), c.want, out)
		}
	}
	if _, err := os.Stat(log); err == nil {
		data, _ := os.ReadFile(log)
		if containerRun.Match(data) {
			t.Errorf("a container was started:\n%s", data)
		}
	}
}

// TestARunMountsAPartOfTheCheckoutReadOnly is a walled run with read-only mounts of a folder
// in the checkout, directly and through a link in it: the agent's copy of the checkout is
// another folder, so the mounts have no mode to conflict with, and no link the agent can
// change is on their way.
func TestARunMountsAPartOfTheCheckoutReadOnly(t *testing.T) {
	root := newCheckout(t)
	copyFixture(t, "two-modules", root)
	composedForFake(t, root, "claude")
	docker, _ := fakeDocker(t)
	writeFile(t, filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "qory", "forager.yaml"), "wall:\n  adapter: docker\n  image: example.com/agent:1\n  command: "+docker+"\n  helper: "+staticELF(t)+"\n  user: \"1000:1000\"\n")
	vendor := filepath.Join(root, "vendor")
	if err := os.MkdirAll(vendor, 0o755); err != nil {
		t.Fatal(err)
	}
	elsewhere := tempDir(t)
	if err := os.MkdirAll(filepath.Join(elsewhere, "lib"), 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "third_party")
	if err := os.Symlink(elsewhere, link); err != nil {
		t.Fatal(err)
	}
	for _, mount := range []string{vendor, filepath.Join(link, "lib")} {
		out, err := run(t, "run", "claude", "--mount", mount+":ro")
		if cmd.ExitCode(err) != 4 || !strings.Contains(out, "inside the container") {
			t.Errorf("--mount %s:ro: %v (exit %d)\n%s", mount, err, cmd.ExitCode(err), out)
		}
	}
}

// TestRunRefusesAMountOfWhereAConfigLinkLeads is a walled run whose forager.yaml is a
// link to a file in another directory, and a descriptor in runtimes/ a link to one whose
// target does not exist yet: a mount of either directory is refused before anything
// starts, since the agent could change what the next run reads, and qory says it holds
// one of Forager's files.
func TestRunRefusesAMountOfWhereAConfigLinkLeads(t *testing.T) {
	root := newCheckout(t)
	copyFixture(t, "two-modules", root)
	composedForFake(t, root, "claude")
	docker, log := fakeDocker(t)
	configDir := filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "qory")
	dotfiles := tempDir(t)
	target := filepath.Join(dotfiles, "qory", "forager.yaml")
	writeFile(t, target, "wall:\n  adapter: docker\n  image: example.com/agent:1\n  command: "+docker+"\n  helper: "+staticELF(t)+"\n  user: \"1000:1000\"\n")
	if err := os.MkdirAll(filepath.Join(configDir, "runtimes"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, filepath.Join(configDir, "forager.yaml")); err != nil {
		t.Fatal(err)
	}
	later := tempDir(t)
	if err := os.Symlink(filepath.Join(later, "goose.yaml"), filepath.Join(configDir, "runtimes", "goose.yaml")); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ mount, want string }{
		{dotfiles + ":ro", "the mount " + dotfiles + " contains " + target + ", which holds one of Forager's files; the agent could read it, so the run does not start. Mount a narrower path (mount_contains_forager_files)"},
		{later + ":ro", "the mount " + later + " contains " + filepath.Join(configDir, "runtimes", "goose.yaml") + ", which holds one of Forager's files; the agent could read it, so the run does not start. Mount a narrower path (mount_contains_forager_files)"},
	} {
		out, err := run(t, "run", "claude", "--mount", c.mount)
		if err == nil || cmd.ExitCode(err) != 1 || err.Error() != c.want {
			t.Errorf("--mount %s: %v (exit %d), want %q\n%s", c.mount, err, cmd.ExitCode(err), c.want, out)
		}
	}
	if _, err := os.Stat(log); err == nil {
		data, _ := os.ReadFile(log)
		if containerRun.Match(data) {
			t.Errorf("a container was started:\n%s", data)
		}
	}
}

// TestRunRefusesAMountOfALinkOnTheWayToAConfigFile is a walled run whose forager.yaml is
// a link into a directory that is itself a link, and a descriptor in runtimes/ the first
// of two links: a mount of the directory that holds either link on the way is refused
// before anything starts, as one of where they lead is, since the agent could point the
// link elsewhere, and qory names the link as leading to one of Forager's files, which
// a read-only mount could not point elsewhere.
func TestRunRefusesAMountOfALinkOnTheWayToAConfigFile(t *testing.T) {
	root := newCheckout(t)
	copyFixture(t, "two-modules", root)
	composedForFake(t, root, "claude")
	docker, log := fakeDocker(t)
	configDir := filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "qory")
	real, linked := tempDir(t), tempDir(t)
	writeFile(t, filepath.Join(real, "forager.yaml"), "wall:\n  adapter: docker\n  image: example.com/agent:1\n  command: "+docker+"\n  helper: "+staticELF(t)+"\n  user: \"1000:1000\"\n")
	if err := os.Symlink(real, filepath.Join(linked, "dotfiles")); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(configDir, "runtimes"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(linked, "dotfiles", "forager.yaml"), filepath.Join(configDir, "forager.yaml")); err != nil {
		t.Fatal(err)
	}
	hop, last := tempDir(t), tempDir(t)
	writeFile(t, filepath.Join(last, "goose.yaml"), "name: goose\n")
	if err := os.Symlink(filepath.Join(last, "goose.yaml"), filepath.Join(hop, "goose.yaml")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(hop, "goose.yaml"), filepath.Join(configDir, "runtimes", "goose.yaml")); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ mount, path, what string }{
		{hop + ":ro", filepath.Join(hop, "goose.yaml"), "leads to one of Forager's files"},
		{last + ":ro", filepath.Join(last, "goose.yaml"), "holds one of Forager's files; the agent could read it"},
		{linked + ":ro", filepath.Join(linked, "dotfiles"), "leads to one of Forager's files"},
		{real + ":ro", filepath.Join(real, "forager.yaml"), "holds one of Forager's files; the agent could read it"},
	} {
		mount, _, _ := strings.Cut(c.mount, ":")
		want := "the mount " + mount + " contains " + c.path + ", which " + c.what + ", so the run does not start. Mount a narrower path (mount_contains_forager_files)"
		out, err := run(t, "run", "claude", "--mount", c.mount)
		if err == nil || cmd.ExitCode(err) != 1 || err.Error() != want {
			t.Errorf("--mount %s: %v (exit %d), want %q\n%s", c.mount, err, cmd.ExitCode(err), want, out)
		}
	}
	if _, err := os.Stat(log); err == nil {
		data, _ := os.ReadFile(log)
		if containerRun.Match(data) {
			t.Errorf("a container was started:\n%s", data)
		}
	}
}

// TestRunRefusesAMountOfALinkToTheConfigDir is a walled run whose qory configuration
// directory is a link to one elsewhere: a mount of the directory that holds the link is
// refused before anything starts, since the agent could point it at a directory of its
// own, and qory names the link as leading to one of Forager's files, writable or
// read-only, not as holding the access key; a mount of the directory where it leads is
// refused as one that holds the key.
func TestRunRefusesAMountOfALinkToTheConfigDir(t *testing.T) {
	root := newCheckout(t)
	copyFixture(t, "two-modules", root)
	composedForFake(t, root, "claude")
	docker, log := fakeDocker(t)
	configHome := os.Getenv("XDG_CONFIG_HOME")
	configDir := filepath.Join(configHome, "qory")
	elsewhere := tempDir(t)
	real := filepath.Join(elsewhere, "qory")
	if err := os.MkdirAll(configDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(configDir, real); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(real, "forager.yaml"), "wall:\n  adapter: docker\n  image: example.com/agent:1\n  command: "+docker+"\n  helper: "+staticELF(t)+"\n  user: \"1000:1000\"\n")
	writeFile(t, filepath.Join(real, "access-key-secret"), "not read\n")
	if err := os.Symlink(real, configDir); err != nil {
		t.Fatal(err)
	}
	// qory names the link where it is, past the links above it.
	physical, err := filepath.EvalSymlinks(configHome)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ mount, want string }{
		{configHome + ":ro", "the mount " + configHome + " contains " + filepath.Join(physical, "qory") + ", which leads to one of Forager's files, so the run does not start. Mount a narrower path (mount_contains_forager_files)"},
		{elsewhere + ":ro", "the mount " + elsewhere + " contains " + configDir + ", which holds this machine's access key; the agent could read the key, so the run does not start. Mount a narrower path (mount_contains_forager_files)"},
	} {
		out, err := run(t, "run", "claude", "--mount", c.mount)
		if err == nil || cmd.ExitCode(err) != 1 || err.Error() != c.want {
			t.Errorf("--mount %s: %v (exit %d), want %q\n%s", c.mount, err, cmd.ExitCode(err), c.want, out)
		}
	}
	if _, err := os.Stat(log); err == nil {
		data, _ := os.ReadFile(log)
		if containerRun.Match(data) {
			t.Errorf("a container was started:\n%s", data)
		}
	}
}

// TestRunTakesEnvWithoutAWall is --env on a run without a wall: a value no other
// source sets reaches the agent and is recorded as the run's, a value of a name a module
// exports wins over the export, a default, and qory says that a value of a name no source
// may set, PATH, is not used. qory run prints an --env value of 8 bytes or more as ***,
// so the agent's line has *** where such a value reached it.
func TestRunTakesEnvWithoutAWall(t *testing.T) {
	root := newCheckout(t)
	writeFile(t, filepath.Join(root, "modules", "core", "qory-module.yaml"), "apiVersion: qory.dev/v1alpha1\nname: core\nenv:\n  CORE_SCRIPTS: scripts\n")
	writeFile(t, filepath.Join(root, "modules", "core", "scripts", "run.sh"), "#!/bin/sh\n")
	writeFile(t, filepath.Join(root, "qory.yaml"), "apiVersion: qory.dev/v1alpha1\nharness:\n  target:\n    runtime: claude\n  modules:\n    - name: core\n      source: {path: modules/core}\n")
	script := filepath.Join(t.TempDir(), "fake-runtime")
	writeFile(t, script, "#!/bin/sh\necho \"FLAG_NAMED=$FLAG_NAMED CORE_SCRIPTS=$CORE_SCRIPTS\"\n")
	if err := os.Chmod(script, 0o755); err != nil {
		t.Fatal(err)
	}
	composedForFake(t, root, script)
	t.Setenv("FLAG_NAMED", "goes in")
	t.Setenv("CORE_SCRIPTS", "/elsewhere")
	out, err := run(t, "run", "claude", "--env", "FLAG_NAMED", "--env", "CORE_SCRIPTS", "--env", "PATH")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	wants(t, out,
		"qory run: PATH from --env is not used: no source may set it\n",
		"FLAG_NAMED=goes in CORE_SCRIPTS=***\n")
	lacks(t, out, "FLAG_NAMED from --env", "CORE_SCRIPTS from --env")
	_, evs := events(t, root)
	got, _ := json.Marshal(sessionApplied(t, evs)["variables"])
	if want := `[{"from":"run","lost":[{"from":"harness","why":"overridden"},{"from":"shell","why":"overridden"}],"name":"CORE_SCRIPTS"},{"from":"run","lost":[{"from":"shell","why":"overridden"}],"name":"FLAG_NAMED"},{"from":"shell","lost":[{"from":"run","why":"denied"}],"name":"PATH"}]`; string(got) != want {
		t.Errorf("run.policy_applied variables %s, want %s", got, want)
	}
}

// TestAMountRefusalStartsWithTheFixAndShowsTheFlag is a --mount value that is not an
// absolute path, and one that is a path that does not exist: line 1 of each refusal is the
// fix with no "--mount: " before it, and a later line shows that the value is from
// --mount.
func TestAMountRefusalStartsWithTheFixAndShowsTheFlag(t *testing.T) {
	root := newCheckout(t)
	copyFixture(t, "two-modules", root)
	composedForFake(t, root, fakeRuntime(t))
	for _, c := range []struct{ value, first, later string }{
		{"srv", "Write the mount as an absolute path, with :ro after it for a read-only one.", "The value is from --mount."},
		{filepath.Join(root, "no-such-folder"), "Check the path of --mount.", "no-such-folder"},
	} {
		_, err := run(t, "run", "--wall", "docker", "--image", "i", "--mount", c.value)
		if err == nil || cmd.ExitCode(err) != cmd.ExitInput {
			t.Errorf("--mount %s: %v, want exit %d", c.value, err, cmd.ExitInput)
			continue
		}
		if first := strings.SplitN(err.Error(), "\n", 2)[0]; first != c.first {
			t.Errorf("--mount %s: line 1 is %q, want %q", c.value, first, c.first)
		}
		if !strings.Contains(err.Error(), c.later) {
			t.Errorf("--mount %s: %v, want a line with %q", c.value, err, c.later)
		}
	}
}

// TestRunRefusesAWallItCannotBuild pins the refusals before anything starts: a wall
// that is not one, no image, a flag that means nothing without a wall.
func TestRunRefusesAWallItCannotBuild(t *testing.T) {
	root := newCheckout(t)
	copyFixture(t, "two-modules", root)
	composedForFake(t, root, fakeRuntime(t))
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"run", "--wall", "bubblewrap"}, "the walls are docker"},
		{[]string{"run", "--wall", "docker"}, "needs the container's image"},
		{[]string{"run", "--image", "i"}, "behind a wall"},
		{[]string{"run", "--mount", "/srv"}, "behind a wall"},
		{[]string{"run", "--shm-size", "2g"}, "behind a wall"},
		{[]string{"run", "--wall", "docker", "--image", "i", "--mount", "srv"}, "Write the mount as an absolute path"},
		{[]string{"run", "--wall", "docker", "--image", "i", "--env", "QORY_ACCESS_KEY_SECRET"}, "--env QORY_ACCESS_KEY_SECRET: the variable is Forager's and"},
		{[]string{"run", "--wall", "docker", "--image", "i", "--env", "QORY_ACCESS_KEY_ID"}, "Forager's and"},
		{[]string{"run", "--wall", "docker", "--image", "i", "--env", "QORY_APIARY_PUBLIC_KEY"}, "Forager's and"},
		{[]string{"run", "--wall", "docker", "--image", "i", "--env", "QORY_SERVER_SECRET"}, "--env QORY_SERVER_SECRET: the variable is Forager's and never the agent's"},
		{[]string{"run", "--wall", "docker", "--image", "i", "--env", "QORY_RUN_KEY"}, "--env QORY_RUN_KEY: the variable is Forager's and never the agent's"},
		{[]string{"run", "--env", "QORY_RUN_KEY"}, "--env QORY_RUN_KEY: the variable is Forager's and never the agent's"},
		{[]string{"run", "--wall", "docker", "--image", "i", "--env", "AGENT_"}, "remove AGENT_ from --env, or add a name after it, such as AGENT_MAPS_KEY"},
		{[]string{"run", "--wall", "docker", "--image", "i", "--env", "AGENT_PATH"}, "remove AGENT_PATH from --env: --env never sets PATH in a walled run"},
		{[]string{"run", "--label", "issue"}, "not key=value"},
		{[]string{"run", "--label", "Issue=1"}, "label key"},
		{[]string{"run", "--run-id", "../x"}, "not a UUID"},
		{[]string{"run", "--policy", filepath.Join(root, "policy.yaml")}, "inside the checkout"},
	} {
		out, err := run(t, c.args...)
		if cmd.ExitCode(err) != cmd.ExitInput || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%v: %v (exit %d), want %q and exit %d\n%s", c.args, err, cmd.ExitCode(err), c.want, cmd.ExitInput, out)
		}
	}
	if ids := recorded(t, root); len(ids) != 0 {
		t.Error("a refused run left a record")
	}
}

// TestRunBehindARealWall is the run behind Docker itself, for a machine that has an
// engine: QORY_WALL_HELPER names a static Linux build of qory, and without it the test
// is skipped. A shell stands in for the runtime: what it fetches through the proxy
// arrives and is recorded, what it dials around the proxy goes nowhere, and qory's own
// build runs inside as the forwarder. The launch passes the settings of the home, which
// lies in the checkout the wall binds writable, and reads the copy Forager wrote.
func TestRunBehindARealWall(t *testing.T) {
	helper := os.Getenv("QORY_WALL_HELPER")
	if helper == "" {
		t.Skip("QORY_WALL_HELPER names no Linux build of qory")
	}
	if out, err := exec.Command("docker", "version", "--format", "{{.Server.Version}}").CombinedOutput(); err != nil {
		t.Skipf("docker reaches no engine: %s", out)
	}
	// The origin is a container of its own: behind a wall the proxy never dials this
	// machine, so a listener here is what the run must not reach, through the proxy too.
	here := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "this machine") }))
	defer here.Close()
	name := fmt.Sprintf("qory-test-origin-%d", os.Getpid())
	if out, err := exec.Command("docker", "run", "--detach", "--rm", "--name", name, "ghcr.io/qoryai/ci-images:busybox-stable@sha256:73aaf090f3d85aa34ee199857f03fa3a95c8ede2ffd4cc2cdb5b94e566b11662", "sh", "-c", "mkdir /w && echo from the origin > /w/index.html && httpd -f -p 8080 -h /w").CombinedOutput(); err != nil {
		t.Fatalf("the origin: %v: %s", err, out)
	}
	t.Cleanup(func() { exec.Command("docker", "rm", "--force", name).Run() })
	inspected, err := exec.Command("docker", "inspect", "--format", "{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}", name).Output()
	if err != nil {
		t.Fatal(err)
	}
	ip := strings.TrimSpace(string(inspected))
	origin := "http://" + ip + ":8080/"
	root := newCheckout(t)
	sibling := t.TempDir()
	writeFile(t, filepath.Join(sibling, "note"), "from beside the checkout\n")
	copyFixture(t, "two-modules", root)
	writeFile(t, filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "qory", "qory.yaml"), `apiVersion: qory.dev/v1alpha1
harness:
  launch:
    claude:
      command: sh
      args:
        - - -c
          - |
            echo "proxied: $(wget -q -T 5 -O - `+origin+`)"
            echo "this machine: $(NO_PROXY= no_proxy= wget -q -T 5 -O - `+here.URL+` 2>&1)"
            nc -w 3 1.1.1.1 80 </dev/null && echo "direct: connected" || echo "direct: nowhere"
            echo '{"hook_event_name":"SessionEnd","session_id":"s1","reason":"other"}' | /qory/qory run forward; echo "forwarder: $?"
            test -r "$1" && echo "settings: readable"
            echo "sibling: $(cat `+sibling+`/note)"
            touch `+sibling+`/mine 2>/dev/null && echo "sibling: written" || echo "sibling: read-only"
            echo "shm: $(df -k /dev/shm | tail -1 | awk '{print $2}') pids: $(cat /sys/fs/cgroup/pids.max)"
            id -u
        - [--settings, "${dir}/settings.json"]
`)
	if out, err := run(t, "harness", "compose", "--runtime", "claude", "--no-links"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	// The origin's address on Docker's bridge is a private one, and Forager refuses a host in
	// the private ranges unless the node's policy lists the host itself: see
	// contracts/forager/v1/README.md in forager.
	writeFile(t, filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "qory", "forager.yaml"), "wall:\n  adapter: docker\n  image: ghcr.io/qoryai/ci-images:busybox-stable@sha256:73aaf090f3d85aa34ee199857f03fa3a95c8ede2ffd4cc2cdb5b94e566b11662\n  helper: "+helper+"\ngateway:\n  egress:\n    mode: observe\n    allow: [\""+ip+"\"]\n")
	out, err := run(t, "run", "claude", "--mount", sibling+":ro", "--shm-size", "256m", "--pids-limit", "512", "--memory", "512m")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	wants(t, out, "proxied: from the origin", "403", "direct: nowhere", "forwarder: 0", "settings: readable",
		"sibling: from beside the checkout", "sibling: read-only", "shm: 262144 pids: 512")
	lacks(t, out, "direct: connected", "this machine: this machine", "sibling: written")
	_, evs := events(t, root)
	if egress := evs["dev.qory.run.egress"]; len(egress) != 2 || egress[0]["decision"] != "allowed" || egress[0]["rule"] != ip || egress[1]["decision"] != "denied" || egress[1]["rule"] != "wall:own-address" {
		t.Errorf("run.egress %v", egress)
	}
	if runtime.GOOS == "linux" && len(evs["dev.qory.runtime.ended"]) != 1 {
		t.Errorf("the hook did not reach Forager: %v", evs)
	}
}

// TestRunIsNamedLimitedAndUnderItsOwnPolicy is a run started by a system of its own: the
// id and the labels are the caller's, and win over the origin remote's, the run's
// policy file narrows the machine's and never widens it, the runtime is stopped at the
// limit with timeout(1)'s status, and the access key's variables and QORY_SERVER_SECRET
// in qory's environment are not in the session's. With a server configured the run's own
// policy is refused, unless --local keeps the run to the files.
func TestRunIsNamedLimitedAndUnderItsOwnPolicy(t *testing.T) {
	root := newCheckout(t)
	copyFixture(t, "two-modules", root)
	script := filepath.Join(t.TempDir(), "slow-runtime")
	writeFile(t, script, "#!/bin/sh\ntest -z \"$QORY_ACCESS_KEY_SECRET$QORY_ACCESS_KEY_ID$QORY_APIARY_PUBLIC_KEY$QORY_SERVER_SECRET\" || exit 7\nexec sleep 30\n")
	if err := os.Chmod(script, 0o755); err != nil {
		t.Fatal(err)
	}
	composedForFake(t, root, script)
	setVariables := func() {
		t.Setenv("QORY_ACCESS_KEY_SECRET", newKey(t).Secret())
		t.Setenv("QORY_ACCESS_KEY_ID", testAccessKey)
		t.Setenv("QORY_APIARY_PUBLIC_KEY", `[{"alg":"ed25519","public_key":"`+newKey(t).PublicKey().String()+`"}]`)
	}
	setVariables()
	machine := "apiVersion: qory.dev/v1alpha1\ngateway:\n  egress:\n    mode: enforce\n    allow: [\"*.github.com\", api.anthropic.com]\n"
	writeFile(t, filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "qory", "forager.yaml"), machine+"  server:\n    url: https://qory.example\n")
	policy := filepath.Join(t.TempDir(), "run-policy.yaml")
	writeFile(t, policy, "version: 1\negress:\n  mode: enforce\n  allow: [api.github.com, pypi.org]\n")
	if _, err := run(t, "run", "--policy", policy); cmd.ExitCode(err) != cmd.ExitInput || !strings.Contains(err.Error(), "--policy is a run's policy file without a server; with server configured the server's run configuration is the policy") {
		t.Errorf("--policy with a server: %v", err)
	}
	if ids := recorded(t, root); len(ids) != 0 {
		t.Error("a refused run left a record")
	}
	// Without a server section, QORY_SERVER_SECRET is taken and removed as the others are.
	// An access key in qory's environment needs a wall, which passes none of them.
	writeFile(t, filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "qory", "forager.yaml"), machine+passingWall(t))
	setVariables()
	t.Setenv("QORY_SERVER_SECRET", "a-workspace-secret")
	const id = "0191f2a4-3c5e-7b8d-9e0f-1a2b3c4d5e6f"
	out, err := run(t, "run", "--local", "--policy", policy, "--run-id", id, "--label", "run_key=queue/1234", "--label", "issue=77", "--label", "repository=acme/shop", "--timeout", "3s", "--stop-grace", "2s")
	if cmd.ExitCode(err) != 124 {
		t.Fatalf("run returned %v (exit %d)\n%s", err, cmd.ExitCode(err), out)
	}
	// The time limit is said once, in qory's line: the session's own line is left out.
	wants(t, out, "✗ the run was cancelled: it reached the time limit of 3s, and claude was stopped\n")
	lacks(t, out, "stopped at the limit")
	dir, evs := events(t, root)
	if filepath.Base(dir) != id {
		t.Errorf("the run is recorded in %s", dir)
	}
	if labels, _ := evs["dev.qory.run.started"][0]["labels"].(map[string]any); labels["run_key"] != "queue/1234" || labels["issue"] != "77" || labels["repository"] != "acme/shop" || labels["forge"] != "git.example.com" {
		t.Errorf("run.started %v", evs["dev.qory.run.started"])
	}
	applied := evs["dev.qory.run.policy_applied"][0]
	if allow, _ := applied["allow"].([]any); applied["mode"] != "enforce" || len(allow) != 1 || allow[0] != "api.github.com" {
		t.Errorf("run.policy_applied %v", applied)
	}
	if exited := evs["dev.qory.run.exited"][0]; exited["reason"] != "timeout" || exited["state"] != "cancelled" {
		t.Errorf("run.exited %v", exited)
	}
}

// TestRunReportsToTheServer is a run with a server configured: Forager fetches the
// server's configuration, signed with the key and the secret, registers the run at the
// run endpoint with every label of the run (the checkout's forge and repository among
// them), takes the run configuration the server answers as the policy, and posts every
// event where the configuration says; the record says the policy was fetched and from
// where, and begins with the accepted registration, which is never posted.
func TestRunReportsToTheServer(t *testing.T) {
	root := newCheckout(t)
	copyFixture(t, "two-modules", root)
	composedForFake(t, root, fakeRuntime(t))
	srv := newFakeServer(t, `{"version":1,"egress":{"mode":"enforce","allow":["api.example"]}}`)
	walledServerFile(t, srv, "  egress:\n    mode: observe\n")
	t.Setenv("QORY_TEST_EXIT", "0")
	out, err := run(t, "run", "--label", "issue=77")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	wants(t, out, "claude exited 0")
	_, evs := events(t, root)
	applied := sessionApplied(t, evs)
	if allow, _ := applied["allow"].([]any); applied["source"] != "fetched" || applied["mode"] != "enforce" || len(allow) != 1 || allow[0] != "api.example" || applied["url"] != srv.URL+receiver.DefaultRunPath || applied["run_configuration"] != digest(`{"version":1,"security_policy":`+srv.policy+`}`) {
		t.Errorf("run.policy_applied %v", applied)
	}
	if srv.refused != 0 || strings.Join(srv.registered, " ") != "forge=git.example.com&issue=77&repository=acme%2Fapp" {
		t.Errorf("the server refused %d requests and was asked %q", srv.refused, srv.registered)
	}
	dir, _ := events(t, root)
	record, err := os.ReadFile(filepath.Join(dir, "events.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	first, _, _ := strings.Cut(string(record), "\n")
	var line1 struct {
		Type     string         `json:"type"`
		Sequence string         `json:"sequence"`
		Data     map[string]any `json:"data"`
	}
	if err := json.Unmarshal([]byte(first), &line1); err != nil || line1.Type != event.RunRegistered || line1.Sequence != "0000000001" || line1.Data["contract_version"] != float64(1) || line1.Data["interval_seconds"] == nil || line1.Data["forager_version"] == nil || line1.Data["events"] == nil {
		t.Errorf("the record's line 1: %s (%v)", first, err)
	}
	// Line 1 and run.started have Forager's version and qory's, each in its member.
	if line1.Data["forager_version"] != cmd.ForagerVersion() || line1.Data["qory_version"] != cmd.QoryVersion() {
		t.Errorf("the record's line 1 has forager_version %v and qory_version %v, want %q and %q", line1.Data["forager_version"], line1.Data["qory_version"], cmd.ForagerVersion(), cmd.QoryVersion())
	}
	// Line 1 also names the workspace discovery lists, its node, and the instance id
	// the registration was signed with.
	srv.mu.Lock()
	instance := ""
	if len(srv.instances) > 0 {
		instance = srv.instances[0][0]
	}
	srv.mu.Unlock()
	if line1.Data["workspace"] != testWorkspace || line1.Data["node_id"] != testNode || instance == "" || line1.Data["instance_id"] != instance {
		t.Errorf("the record's line 1 names workspace %v, node %v and instance %v, want %s, %s and %q", line1.Data["workspace"], line1.Data["node_id"], line1.Data["instance_id"], testWorkspace, testNode, instance)
	}
	got := srv.byType()
	if len(got[event.RunRegistered]) != 0 || len(got["dev.qory.ping"]) != 0 {
		t.Errorf("the server was posted the registration's line or a ping: %v", got)
	}
	if started := got["dev.qory.run.started"]; len(started) != 1 || started[0]["labels"].(map[string]any)["issue"] != "77" || started[0]["labels"].(map[string]any)["repository"] != "acme/app" {
		t.Errorf("the server's run.started: %v", started)
	} else if started[0]["forager_version"] != cmd.ForagerVersion() || started[0]["qory_version"] != cmd.QoryVersion() {
		t.Errorf("the server's run.started has forager_version %v and qory_version %v, want %q and %q", started[0]["forager_version"], started[0]["qory_version"], cmd.ForagerVersion(), cmd.QoryVersion())
	}
	if len(got["dev.qory.run.exited"]) != 1 || len(got["dev.qory.run.policy_applied"]) != 2 {
		t.Errorf("the server's events: %v", got)
	}

	// A server that names no run configuration leaves the machine's policy; a server
	// that does not answer is no run.
	if err := os.RemoveAll(runsDir(t, root)); err != nil {
		t.Fatal(err)
	}
	srv = newFakeServer(t, "")
	walledServerFile(t, srv, "  egress:\n    mode: enforce\n    allow: [api.example]\n")
	if out, err := run(t, "run"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if _, evs := events(t, root); evs["dev.qory.run.policy_applied"][0]["source"] != "config" || len(srv.byType()["dev.qory.run.exited"]) != 1 {
		t.Errorf("without a run section: %v", evs["dev.qory.run.policy_applied"])
	}
	if err := os.RemoveAll(runsDir(t, root)); err != nil {
		t.Fatal(err)
	}
	gone := newFakeServer(t, "")
	gone.Close()
	walledServerFile(t, gone, "")
	if _, err := run(t, "run"); err == nil || !strings.Contains(err.Error(), gone.URL) {
		t.Errorf("a server that does not answer: %v", err)
	}
	if ids := recorded(t, root); len(ids) != 0 {
		t.Error("a run the server did not answer left a record")
	}
}

// TestResendClosesAndDeliversARunItsForagerLeft is a job's last step: the record of a
// run nobody received, cut short the way a Forager process that died leaves it, is closed with
// the reason and sent whole, once, to the server's events endpoint after its
// configuration was fetched; a run that is not there is the user's mistake. The record
// is found from the checkout, reached through a link too.
func TestResendClosesAndDeliversARunItsForagerLeft(t *testing.T) {
	root := newCheckout(t)
	copyFixture(t, "two-modules", root)
	composedForFake(t, root, fakeRuntime(t))
	srv := newFakeServer(t, "")
	walledServerFile(t, srv, "")
	const id = "0191f2a4-3c5e-7b8d-9e0f-1a2b3c4d5e6f"
	if out, err := run(t, "run", "--local", "--run-id", id); cmd.ExitCode(err) != 3 {
		t.Fatalf("%v\n%s", err, out)
	}
	file := filepath.Join(runsDir(t, root), id, "events.jsonl")
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.SplitAfter(strings.TrimSuffix(string(data), "\n"), "\n")
	writeFile(t, file, strings.Join(lines[:len(lines)-1], ""))
	// A delivered.log, as a run that opened at its server leaves: without it the run
	// had no server, and nothing of it is sent.
	writeFile(t, filepath.Join(runsDir(t, root), id, "delivered.log"), "")

	out, err := run(t, "run", "resend", id)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	wants(t, out, "✓ the record had no end, and now ends as lost: its end was never recorded\n", fmt.Sprintf("%d events were accepted", len(lines)))
	lacks(t, out, "gateway_lost", "closed with the reason")
	got := srv.events
	if last := got[len(got)-1]; len(got) != len(lines) || last["type"] != "dev.qory.run.exited" || last["data"].(map[string]any)["reason"] != "gateway_lost" {
		t.Errorf("the server got %d events, the last %v", len(got), last)
	}
	if out, err := run(t, "run", "resend", id); err != nil || !strings.Contains(out, "0 events were accepted") || len(srv.events) != len(lines) {
		t.Errorf("a second resend: %v\n%s", err, out)
	}
	// Forager's requests carry Forager's version, not qory's.
	srv.mu.Lock()
	agents := srv.agents
	srv.mu.Unlock()
	if want := "qory-forager/" + cmd.ForagerVersion(); len(agents) == 0 || slices.ContainsFunc(agents, func(a string) bool { return a != want }) {
		t.Errorf("the deliveries' User-Agent %q, want %q", agents, want)
	}
	if _, err := run(t, "run", "resend", "0191f2a4-3c5e-7b8d-9e0f-000000000000"); cmd.ExitCode(err) != cmd.ExitInput {
		t.Errorf("a run that is not recorded: %v", err)
	}
	// The checkout reached through a link has the same folder.
	link := filepath.Join(t.TempDir(), "linked")
	if err := os.Symlink(root, link); err != nil {
		t.Fatal(err)
	}
	t.Chdir(link)
	if out, err := run(t, "run", "resend", id); err != nil || !strings.Contains(out, "0 events were accepted") {
		t.Errorf("a resend through a link: %v\n%s", err, out)
	}
}

// The lines qory run resend says of a resend that sends nothing of a run the server
// never opened: Forager's own line that says so is left out.
const (
	resendNotOpen = "✓ the server never opened run %s, so there is nothing to send; its record stays in %s"
	resendStopped = "qory run resend: the server said stop during the run; nothing is sent"
)

// TestResendSendsNothingOfARunTheServerNeverOpened is a record of a run that never
// opened at the server: one whose registration it refused, which left the record
// empty, and one of a run with no server, --local. Each is sent nothing and left as it
// is; qory says that the server never opened the run, Forager's own line that says why
// is left out, and the resend is exit 0. A record's torn lines are still said, and so is
// every line of a run that did open: the torn lines' and the server's stop.
func TestResendSendsNothingOfARunTheServerNeverOpened(t *testing.T) {
	root := newCheckout(t)
	copyFixture(t, "two-modules", root)
	composedForFake(t, root, fakeRuntime(t))
	srv := newFakeServer(t, "")
	walledServerFile(t, srv, "")
	// record runs a run with args, which exits exit, and returns its directory, its
	// events.jsonl and what that held.
	record := func(t *testing.T, id string, exit int, args ...string) (string, string, []byte) {
		t.Helper()
		if out, err := run(t, append([]string{"run", "--run-id", id}, args...)...); cmd.ExitCode(err) != exit {
			t.Fatalf("%v\n%s", err, out)
		}
		dir := filepath.Join(runsDir(t, root), id)
		file := filepath.Join(dir, "events.jsonl")
		before, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		return dir, file, before
	}
	// tear puts a line that is no whole event after the first one of file.
	tear := func(t *testing.T, file string, before []byte) []byte {
		t.Helper()
		first, rest, _ := strings.Cut(string(before), "\n")
		torn := []byte(first + "\nnot an event\n" + rest)
		writeFile(t, file, string(torn))
		return torn
	}
	unchanged := func(t *testing.T, name, dir, file string, before []byte, sent int) {
		t.Helper()
		if len(srv.events) != sent {
			t.Errorf("%s: the server got %d events", name, len(srv.events)-sent)
		}
		if after, err := os.ReadFile(file); err != nil || string(after) != string(before) {
			t.Errorf("%s: the record changed: %v", name, err)
		}
		if _, err := os.Stat(filepath.Join(dir, "delivered.log")); err == nil {
			t.Errorf("%s: the resend wrote a delivered.log", name)
		}
	}

	for _, c := range []struct {
		name, id, forager string
		exit              int
		args              []string
	}{
		{"a registration the server refused", "0191f2a4-3c5e-7b8d-9e0f-1a2b3c4d5eb0", gateway.ResendNotOpened, 1, nil},
		{"a run with no server", "0191f2a4-3c5e-7b8d-9e0f-1a2b3c4d5eb1", gateway.ResendNoServer, 3, []string{"--local"}},
	} {
		srv.full = c.exit == 1
		dir, file, before := record(t, c.id, c.exit, c.args...)
		srv.full = false
		if c.exit == 1 && len(before) != 0 {
			t.Errorf("%s: the record holds %q", c.name, before)
		}
		sent := len(srv.events)
		out, err := run(t, "run", "resend", c.id)
		want := fmt.Sprintf(resendNotOpen, c.id, ui.Short(dir, root)) + "\n"
		if err != nil || out != want {
			t.Errorf("%s: %v (exit %d)\n%q\nwant\n%q", c.name, err, cmd.ExitCode(err), out, want)
		}
		lacks(t, out, c.forager)
		unchanged(t, c.name, dir, file, before, sent)
	}

	// A torn line of a record the server never opened is still said, before qory's line.
	const tornID = "0191f2a4-3c5e-7b8d-9e0f-1a2b3c4d5eb2"
	dir, file, before := record(t, tornID, 3, "--local")
	before = tear(t, file, before)
	sent := len(srv.events)
	out, err := run(t, "run", "resend", tornID)
	want := "qory run resend: " + fmt.Sprintf(gateway.ResendTorn, 1, file) + "\n" + fmt.Sprintf(resendNotOpen, tornID, ui.Short(dir, root)) + "\n"
	if err != nil || out != want {
		t.Errorf("torn lines of a run never opened: %v (exit %d)\n%q\nwant\n%q", err, cmd.ExitCode(err), out, want)
	}
	unchanged(t, "torn lines of a run never opened", dir, file, before, sent)

	// A run that opened: nothing is left out, the torn lines' line nor the server's stop.
	const stopID = "0191f2a4-3c5e-7b8d-9e0f-1a2b3c4d5eb3"
	dir, file, before = record(t, stopID, 3)
	tear(t, file, before)
	writeFile(t, filepath.Join(dir, "delivered.log"), "stopped\n")
	out, err = run(t, "run", "resend", stopID)
	if cmd.ExitCode(err) != 1 {
		t.Fatalf("a run the server stopped: %v\n%s", err, out)
	}
	wants(t, out, "qory run resend: "+fmt.Sprintf(gateway.ResendTorn, 1, file)+"\n"+resendStopped+"\n")
	lacks(t, out, "never opened")
}

// The lines qory run resend says of a server that wants no more events of a run.
const (
	// resendStoppedNow is the server's signed 410 during the resend, a format of the run
	// id, what it accepted, what was not sent and the run directory.
	resendStoppedNow = "✗ the server wants no more events of the run %s; %d were accepted and %d were not sent; they stay in %s"
	// resendServerStop is Forager's line of the server's 410, which qory's own line says
	// in a resend, so it is left out.
	resendServerStop = "the server wants no more events of this run"
	// resendNotAccepted is a server that did not accept within --wait, a format of what
	// it accepted, what it did not and the run directory.
	resendNotAccepted = "✗ %d events were accepted and %d were not; %s/undelivered contains them"
)

// TestResendSaysTheServerWantsNoMoreEvents is a resend to the server, of a run that had
// a gateway of its own, of a record that owes the server more events than one batch holds. A
// server that answers a signed 410 during the resend is sent nothing more: qory says what
// it accepted before and what was not sent, which stays in the run directory, none of it
// under undelivered/, exit 1. A server that stopped the run during the run is sent
// nothing, and Forager's line says so alone, exit 1. One that accepts nothing within
// --wait is said as before.
func TestResendSaysTheServerWantsNoMoreEvents(t *testing.T) {
	root := newCheckout(t)
	copyFixture(t, "two-modules", root)
	composedForFake(t, root, fakeRuntime(t))
	srv := newFakeServer(t, "")
	walledServerFile(t, srv, "")
	// record runs a run with no server, and makes its record that of a run that opened
	// at its server, which accepted nothing of it, with more events than one batch
	// holds. It returns the run directory, its events.jsonl, what that holds and how many
	// events it owes.
	record := func(t *testing.T, id string) (string, string, []byte, int) {
		t.Helper()
		if out, err := run(t, "run", "--local", "--run-id", id); cmd.ExitCode(err) != 3 {
			t.Fatalf("%v\n%s", err, out)
		}
		dir := filepath.Join(runsDir(t, root), id)
		file := filepath.Join(dir, "events.jsonl")
		data, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		lines := strings.SplitAfter(strings.TrimSuffix(string(data), "\n"), "\n")
		decode := func(line string) map[string]any {
			var ev map[string]any
			if err := json.Unmarshal([]byte(line), &ev); err != nil {
				t.Fatal(err)
			}
			return ev
		}
		exited := decode(lines[len(lines)-1])
		seq, err := strconv.Atoi(exited["sequence"].(string))
		if err != nil || exited["type"] != "dev.qory.run.exited" {
			t.Fatalf("the record's last event: %v", exited)
		}
		// Copies of the event after run.started, each of an id and a sequence of its
		// own, before run.exited.
		var b strings.Builder
		for _, l := range lines[:len(lines)-1] {
			b.WriteString(l)
		}
		const more = 2 * sink.BatchEvents
		for i := range more + 1 {
			ev := decode(lines[1])
			if i == more {
				ev = exited
			}
			ev["id"], ev["sequence"] = event.NewID(), strconv.Itoa(seq+i)
			line, err := json.Marshal(ev)
			if err != nil {
				t.Fatal(err)
			}
			b.Write(append(line, '\n'))
		}
		writeFile(t, file, b.String())
		writeFile(t, filepath.Join(dir, "delivered.log"), "")
		return dir, file, []byte(b.String()), len(lines) + more
	}
	// stays checks that a resend left the record as it was, and spooled nothing.
	stays := func(t *testing.T, name, dir, file string, before []byte) {
		t.Helper()
		if after, err := os.ReadFile(file); err != nil || string(after) != string(before) {
			t.Errorf("%s: the record changed: %v", name, err)
		}
		if _, err := os.Stat(filepath.Join(dir, "undelivered")); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("%s: undelivered/ is there: %v", name, err)
		}
	}

	// A 410 after the server accepted a batch: what it accepted and what was not sent.
	srv.stopRun = true
	const laterID = "0191f2a4-3c5e-7b8d-9e0f-1a2b3c4d5ec0"
	dir, file, before, owed := record(t, laterID)
	out, err := run(t, "run", "resend", laterID)
	sent := len(srv.events)
	want := fmt.Sprintf(resendStoppedNow, laterID, sent, owed-sent, ui.Short(dir, root)) + "\n"
	if cmd.ExitCode(err) != 1 || out != want || sent == 0 || sent == owed {
		t.Errorf("a 410 after a batch: %v (exit %d), %d of %d sent\n%q\nwant\n%q", err, cmd.ExitCode(err), sent, owed, out, want)
	}
	lacks(t, out, "undelivered", resendServerStop, "the run goes on")
	stays(t, "a 410 after a batch", dir, file, before)

	// A 410 to the first batch: nothing was accepted.
	srv.stopRun, srv.stopAll = false, true
	const firstID = "0191f2a4-3c5e-7b8d-9e0f-1a2b3c4d5ec1"
	dir, file, before, owed = record(t, firstID)
	out, err = run(t, "run", "resend", firstID)
	want = fmt.Sprintf(resendStoppedNow, firstID, 0, owed, ui.Short(dir, root)) + "\n"
	if cmd.ExitCode(err) != 1 || out != want || len(srv.events) != sent {
		t.Errorf("a 410 to the first batch: %v (exit %d)\n%q\nwant\n%q", err, cmd.ExitCode(err), out, want)
	}
	stays(t, "a 410 to the first batch", dir, file, before)

	// A server that stopped the run during the run is sent nothing: Forager's line alone
	// says so, and the resend fails.
	srv.stopAll = false
	const duringID = "0191f2a4-3c5e-7b8d-9e0f-1a2b3c4d5ec2"
	dir, file, before, _ = record(t, duringID)
	writeFile(t, filepath.Join(dir, "delivered.log"), "stopped\n")
	out, err = run(t, "run", "resend", duringID)
	want = resendStopped + "\n"
	if cmd.ExitCode(err) != 1 || out != want || len(srv.events) != sent {
		t.Errorf("a stop during the run: %v (exit %d)\n%q\nwant\n%q", err, cmd.ExitCode(err), out, want)
	}
	stays(t, "a stop during the run", dir, file, before)

	// A server that accepts nothing within --wait: what was not accepted is spooled, and
	// qory's line alone says so: Forager's line of it is left out.
	srv.unavailable = true
	const awayID = "0191f2a4-3c5e-7b8d-9e0f-1a2b3c4d5ec3"
	dir, _, _, owed = record(t, awayID)
	// The server answers every try a 503, so a short --wait says the same as a long one.
	out, err = run(t, "run", "resend", awayID, "--wait", "300ms")
	want = fmt.Sprintf(resendNotAccepted, 0, owed, ui.Short(dir, root)) + "\n"
	if cmd.ExitCode(err) != 1 || out != want {
		t.Errorf("a server away: %v (exit %d)\n%q\nwant\n%q", err, cmd.ExitCode(err), out, want)
	}
	if _, err := os.Stat(filepath.Join(dir, "undelivered")); err != nil {
		t.Errorf("a server away: %v", err)
	}
}

// TestRunRunsARuntimeTheForagerShipsNothingFor pins that qory run is not Claude Code's:
// a runtime with no descriptor runs bare, the run recorded and the session not, with no
// settings written for it; and a descriptor of the machine's makes its output events
// and says which signal asks it to leave.
func TestRunRunsARuntimeTheForagerShipsNothingFor(t *testing.T) {
	root := newCheckout(t)
	copyFixture(t, "two-modules", root)
	script := filepath.Join(t.TempDir(), "fake-gemini")
	writeFile(t, script, `#!/bin/sh
echo '{"kind":"done","text":"all good","session":"s-1","ok":true}'
test -n "$QORY_TEST_WAIT" || exit 0
trap 'exit 7' HUP
trap '' TERM
sleep 30 & wait
`)
	if err := os.Chmod(script, 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "qory", "qory.yaml"), `apiVersion: qory.dev/v1alpha1
harness:
  launch:
    gemini:
      command: `+script+`
      args: []
`)
	if out, err := run(t, "harness", "compose", "--runtime", "gemini", "--no-links"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	out, err := run(t, "run", "gemini", "--headless")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	wants(t, out, "gemini exited 0")
	dir, evs := events(t, root)
	if started := sessionStarted(t, evs); started["runtime"] != "gemini" || started["runtime_version"] != nil {
		t.Errorf("session.started %v", started)
	}
	if len(evs["dev.qory.runtime.result"]) != 0 || len(evs["dev.qory.run.exited"]) != 1 {
		t.Errorf("a bare runtime's events: %v", evs)
	}
	if _, err := os.Stat(filepath.Join(firstSession(dir), "settings.json")); !os.IsNotExist(err) {
		t.Error("Claude Code's settings were written for another runtime")
	}
	if err := os.RemoveAll(runsDir(t, root)); err != nil {
		t.Fatal(err)
	}

	writeFile(t, filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "qory", cmd.DescriptorsDir, "gemini.yaml"), `version: 1
runtime: gemini
sources:
  output: {format: jsonl}
stop: {signal: SIGHUP}
rules:
  - source: output
    match: {kind: done}
    type: dev.qory.runtime.result
    data: {session_id: session, outcome: text, is_error: ok}
`)
	t.Setenv("QORY_TEST_WAIT", "1")
	// A short grace: the runtime's sleep holds its output open until the grace ends, 10s by default.
	out, err = run(t, "run", "gemini", "--headless", "--timeout", "500ms", "--stop-grace", "1s")
	if cmd.ExitCode(err) != 124 {
		t.Fatalf("%v\n%s", err, out)
	}
	_, evs = events(t, root)
	if started := sessionStarted(t, evs); started["runtime_version"] != nil {
		t.Errorf("session.started %v", started)
	}
	if result := evs["dev.qory.runtime.result"]; len(result) != 1 || result[0]["outcome"] != "all good" {
		t.Errorf("runtime.result %v", result)
	}
	if exited := evs["dev.qory.session.exited"]; len(exited) != 1 || exited[0]["exit_code"] != float64(7) {
		t.Errorf("the descriptor's signal did not ask it to leave: %v", exited)
	}
}

// TestRunInACheckoutOfARunWhoseContainerCannotBeCheckedStops runs a walled run whose
// wall the script in place of docker cannot remove, so Forager keeps its entry. While
// docker ps lists none of that run's containers, the next walled run of the same
// checkout starts. Once docker ps exits 1, Forager stops the next run before the wall
// with the line that lists the docker ps command and the registry entry to delete, and
// the wall runs nothing.
func TestRunInACheckoutOfARunWhoseContainerCannotBeCheckedStops(t *testing.T) {
	root := newCheckout(t)
	copyFixture(t, "two-modules", root)
	composedForFake(t, root, "claude")
	dir := t.TempDir()
	log := filepath.Join(dir, "docker.log")
	docker := filepath.Join(dir, "docker")
	// As fakeDocker, with an engine id and a context, but removing a container or a
	// network fails, and once the file "unreachable" exists, so does listing a run's
	// containers.
	writeFile(t, docker, `#!/bin/sh
echo "$*" >> `+log+`
case "$*" in
"ps --all "*label=dev.qory.run=*) test -e `+filepath.Join(dir, "unreachable")+` && { echo "cannot connect" >&2; exit 1; } ;;
`+agentImageAnswers(t, dir)+`
esac
case "$1 $2" in
"info --format") echo "ENGINE-0001" ;;
"context show") echo "default" ;;
"network inspect") echo "172.30.0.1 " ;;
"network rm") echo "busy" >&2; exit 1 ;;
"rm "*) echo "busy" >&2; exit 1 ;;
"logs "*) echo "relay: listening" ;;
"run "*) echo "inside the container"; exit 4 ;;
esac
`)
	if err := os.Chmod(docker, 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "qory", "forager.yaml"), "wall:\n  adapter: docker\n  image: example.com/agent:1\n  command: "+docker+"\n  helper: "+staticELF(t)+"\n  user: \"1000:1000\"\n")
	out, err := run(t, "run", "claude")
	if err == nil {
		t.Fatalf("the earlier run succeeded\n%s", out)
	}
	wants(t, out, "inside the container")
	if out, err := run(t, "run", "claude"); cmd.ExitCode(err) != 4 {
		t.Fatalf("a run beside an earlier one the engine says is over: %v (exit %d)\n%s", err, cmd.ExitCode(err), out)
	}
	if ids := recorded(t, root); len(ids) != 2 {
		t.Fatalf("earlier runs %v", ids)
	}
	writeFile(t, filepath.Join(dir, "unreachable"), "")
	if err := os.Remove(log); err != nil {
		t.Fatal(err)
	}
	_, err = run(t, "run", "claude")
	// Forager names the one entry left in its registry under the state directory:
	// the second run's, whose wall was left too. The first run's went once the engine
	// said it held none of its containers.
	walled := filepath.Join(os.Getenv("XDG_STATE_HOME"), "qory-forager", "walled")
	ids := recorded(t, root)
	slices.Sort(ids)
	entry := filepath.Join(walled, ids[len(ids)-1])
	if _, statErr := os.Stat(entry); statErr != nil {
		t.Fatalf("no registry entry for the second run: %v", statErr)
	}
	want := "The check for a container of an earlier walled run failed, so the run does not start. If docker ps --all --filter label=dev.qory.run=" + ids[len(ids)-1] + " lists no container, or the Docker engine of that run no longer exists, delete " + entry + " (engine_unreachable)"
	if err == nil || err.Error() != want {
		t.Fatalf("a run beside an earlier one the engine cannot be asked about: %v, want %q", err, want)
	}
	data, _ := os.ReadFile(log)
	lacks(t, string(data), "run ", "network create")
	if ids := recorded(t, root); len(ids) != 2 {
		t.Errorf("the refused run left a record: %v", ids)
	}
}

// TestRunRefusesARunIDUsedBefore gives --run-id a run of this checkout already used: the
// session refuses it before the run makes anything, qory says so and how to go on, names
// no record, since the folder of that id is the other run's, and leaves that folder as
// it was.
func TestRunRefusesARunIDUsedBefore(t *testing.T) {
	root := newCheckout(t)
	copyFixture(t, "two-modules", root)
	composedForFake(t, root, fakeRuntime(t))
	t.Setenv("QORY_TEST_EXIT", "0")
	const id = "0191f2a4-3c5e-7b8d-9e0f-1a2b3c4d5e6f"
	if out, err := run(t, "run", "--run-id", id); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	folder := filepath.Join(runsDir(t, root), id)
	before := snapshot(t, folder)
	out, err := run(t, "run", "--run-id", id)
	want := "the run id " + id + " is already used by another run; leave out --run-id, or give a new one"
	if cmd.ExitCode(err) != 1 || err == nil || err.Error() != want {
		t.Fatalf("a run id used before: %v (exit %d), want %q\n%s", err, cmd.ExitCode(err), want, out)
	}
	lacks(t, out, "the record is in", "the server closed the run", "hello from")
	if after := snapshot(t, folder); !maps.Equal(before, after) {
		t.Errorf("the refused run changed the first run's folder:\nbefore %v\nafter  %v", before, after)
	}
}
