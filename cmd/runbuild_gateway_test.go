package cmd_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/qoryai/forager/accesskey"
	"github.com/qoryai/forager/gateway"
	"github.com/qoryai/forager/receiver"
	"github.com/qoryai/forager/session"

	"github.com/qoryai/qory/cmd"
)

// buildControl starts a control plane in this process whose run configuration of every
// run has a security policy, so the run's policy is the server's, and the variables
// SERVER_VALUE and AGENT_SERVER_VALUE, and returns it as the control plane of a gateway.
func buildControl(t *testing.T) *gateway.Server {
	t.Helper()
	key, signer := newKey(t), newKey(t)
	store, err := receiver.OpenFile(filepath.Join(t.TempDir(), "received.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	var srv *httptest.Server
	h := &receiver.Handler{
		Keys: func(id string) (receiver.AccessKey, bool) {
			return receiver.AccessKey{PublicKey: key.PublicKey()}, id == gatewayAccessKey
		},
		Signer: signer,
		Store:  store,
		Configuration: func() ([]byte, string) {
			doc := `{"version":1,"node_id":"nd_f1xt0re00000000e","workspaces":["ws_f1xt0re00000000e"]` +
				`,"apiary_public_key":[{"alg":"ed25519","public_key":"` + signer.PublicKey().String() + `"}]` +
				`,"events":{"url":"` + srv.URL + receiver.DefaultEventsPath + `","types":["*"]},"run":{"url":"` + srv.URL + receiver.DefaultRunPath + `"}}`
			return []byte(doc), digest(doc)
		},
		RunConfiguration: func(receiver.Run) ([]byte, string, *receiver.Refusal) {
			doc := `{"version":1,"security_policy":{"version":1,"egress":{"mode":"observe"}},"variables":{"SERVER_VALUE":{"value":"from-the-server"},"AGENT_SERVER_VALUE":{"value":"from-the-server"}}}`
			return []byte(doc), digest(doc), nil
		},
	}
	srv = httptest.NewServer(h)
	t.Cleanup(srv.Close)
	pin := accesskey.Pin{{Alg: "ed25519", PublicKey: signer.PublicKey().String()}}
	return &gateway.Server{Version: 1, URL: srv.URL, AccessKeyID: gatewayAccessKey, ApiaryPublicKey: pin, AccessKey: key, InstanceID: "i_test"}
}

// buildingDocker writes a program in place of docker that stands in for the build: a
// container whose command runs qory run prebuild-step logs its environment file to the
// log of the [fakeDocker] it wraps, each line after "build env: ", writes result to out,
// the build's out folder, and exits 0. Any other command is fakeDocker's.
func buildingDocker(t *testing.T, out, result string) (string, string) {
	t.Helper()
	inner, log := fakeDocker(t)
	script := filepath.Join(t.TempDir(), "docker")
	writeFile(t, script, `#!/bin/sh
case "$*" in
"run "*prebuild-step*)
	for a in "$@"; do
		if [ "$prev" = --env-file ]; then sed 's/^/build env: /' "$a" >> `+log+`; fi
		prev="$a"
	done
	printf '%s' '`+result+`' > `+filepath.Join(out, "result.json")+`
	exit 0 ;;
esac
exec `+inner+` "$@"
`)
	if err := os.Chmod(script, 0o755); err != nil {
		t.Fatal(err)
	}
	return script, log
}

// builtRegistry starts a registry in this process, on loopback, that has the target image
// the build pushed, at buildDigest under qory/targets/0123456789abcdef, and returns its
// host. The run's proxy, under the server's policy, reaches no loopback address, so the
// check of the switched image stops there, with no request to the outside.
func builtRegistry(t *testing.T) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v2/qory/targets/0123456789abcdef/manifests/"+buildDigest {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Docker-Content-Digest", buildDigest)
		w.Header().Set("Content-Type", "application/vnd.oci.image.manifest.v1+json")
	}))
	t.Cleanup(srv.Close)
	return srv.Listener.Addr().String()
}

// TestARunBuildsItsImageAtARealGateway is a read run whose documents have a build, at a
// gateway of Forager's in this process whose control plane's run configuration has a
// security policy and the variables SERVER_VALUE and AGENT_SERVER_VALUE; --env passes
// ENV_VALUE and AGENT_ENV_VALUE. The run opens in wall.prebuild_image's image, the build
// join runs a stand-in of qory run prebuild-step that writes a valid result, and the run
// writes dev.qory.run.built, switches to the built image, sets its run API check, which
// the gateway takes after the build join and the switch, then fetches the image and
// starts the setup. Nothing joins and no step runs before the switch. The build's
// container gets QORY_RUN_ID and the proxy with no password, and none of the run's
// variables, from the server or --env, AGENT_ names included.
//
// The run stops at the setup, before session 1: Forager checks the built image's
// manifest at its registry through the run's proxy, which needs the network for any
// registry but one on loopback, and refuses loopback under a server's policy.
func TestARunBuildsItsImageAtARealGateway(t *testing.T) {
	t.Setenv("ENV_VALUE", "from-env")
	t.Setenv("AGENT_ENV_VALUE", "from-env")
	p := newPushRepo(t, "read")
	out := filepath.Join(os.Getenv("XDG_STATE_HOME"), "qory", "pool", "runs", keyRunID, "out")
	host := builtRegistry(t)
	at := func(v string) string { return strings.ReplaceAll(v, "registry.example.com/", host+"/qory/") }
	docker, log := buildingDocker(t, out, at(builtResult))
	yaml := strings.Replace(buildYAML(t, docker, buildAgent), "registry: registry.example.com\n", "registry: "+host+"/qory\n", 1)
	writeFile(t, filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "qory", "forager.yaml"), strings.Replace(yaml, "images_allow: [registry.example.com/targets/]", "images_allow: ["+host+"/qory/targets/]", 1))
	p.change = func(d map[string]any) {
		withBuild(d)
		b := d["build"].(map[string]any)
		b["image_destination"], b["environment_destination"] = at(buildTarget), at(buildEnvironment)
	}
	p.real = true
	p.gatewayServer = buildControl(t)
	p.flags = append(p.flags, "--env", "ENV_VALUE", "--env", "AGENT_ENV_VALUE")
	var calls []string
	p.onCall = func(call string) { calls = append(calls, call) }
	set := false
	p.onSetCheck = func(func(context.Context, session.RunAPIRequest) (*session.RunAPIRefusal, error)) error {
		set = true
		return nil
	}
	r := p.run(t, nil, nil)
	t.Logf("calls: %q", calls)
	t.Logf("output:\n%s", r.out)
	for _, pair := range [][2]string{{"build join", "built"}, {"built", "switch image"}, {"switch image", "set run API check"}, {"set run API check", "fetch image"}, {"fetch image", "setup"}} {
		before(t, calls, pair[0], pair[1])
	}
	switched := strings.Join(calls[:max(slices.Index(calls, "switch image"), 0)], "\n")
	for _, call := range []string{"join", "setup", "fetch image", "set run API check"} {
		if strings.Contains("\n"+switched+"\n", "\n"+call+"\n") {
			t.Errorf("the run called %s before the switch: %q", call, calls)
		}
	}
	// The gateway took the check: a refusal stops the run before the setup, with
	// "Turning on the push checks".
	if !set || strings.Contains(r.out, "Turning on the push checks") {
		t.Errorf("the run API check was not set after the switch\n%s", r.out)
	}
	built := host + "/qory/targets/0123456789abcdef@" + buildDigest
	if slices.Contains(calls, "join") || cmd.ExitCode(r.err) != 1 || !strings.Contains(r.out, "image_access_denied: "+built) {
		t.Errorf("the run did not stop at the check of %s: %v (exit %d)\n%s", built, r.err, cmd.ExitCode(r.err), r.out)
	}
	data, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	var build []string
	for line := range strings.Lines(string(data)) {
		if v, ok := strings.CutPrefix(line, "build env: "); ok {
			build = append(build, strings.TrimSuffix(v, "\n"))
		}
	}
	if len(build) == 0 {
		t.Fatal("the build's container had no environment file")
	}
	names := make([]string, 0, len(build))
	for _, kv := range build {
		n, _, _ := strings.Cut(kv, "=")
		names = append(names, n)
	}
	t.Logf("the build's variables, by name: %q", names)
	has := func(name string) (string, bool) {
		for _, kv := range build {
			if n, v, _ := strings.Cut(kv, "="); n == name {
				return v, true
			}
		}
		return "", false
	}
	if v, ok := has("QORY_RUN_ID"); !ok || v != keyRunID {
		t.Errorf("the build's QORY_RUN_ID is %q, %v", v, ok)
	}
	for _, name := range []string{"HTTPS_PROXY", "https_proxy"} {
		if v, ok := has(name); ok && strings.Contains(v, "@") {
			t.Errorf("the build's %s has a password", name)
		}
	}
	if _, ok := has("HTTPS_PROXY"); !ok {
		if _, ok := has("https_proxy"); !ok {
			t.Error("the build has no proxy")
		}
	}
	for _, name := range []string{"SERVER_VALUE", "AGENT_SERVER_VALUE", "ENV_VALUE", "AGENT_ENV_VALUE"} {
		if _, ok := has(name); ok {
			t.Errorf("the build gets the run's variable %s", name)
		}
	}
	if strings.Contains(string(data), "from-the-server") || strings.Contains(string(data), "from-env") {
		t.Error("a value of the run's variables reached the build")
	}
}
