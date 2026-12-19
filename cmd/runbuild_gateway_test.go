package cmd_test

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/qoryai/forager/accesskey"
	"github.com/qoryai/forager/gateway"
	"github.com/qoryai/forager/receiver"
	"github.com/qoryai/forager/session"

	"github.com/qoryai/qory/cmd"
)

// buildControl starts a fake Qory Apiary in this process whose run configuration of every
// run has a security policy, so the run's policy is the server's, and the variables
// SERVER_VALUE and AGENT_SERVER_VALUE, and returns it for a gateway to use as Qory Apiary.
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
			doc := `{"version":1,"security_policy":{"version":1,"egress":{"mode":"observe","allow":["localhost"]}},"variables":{"SERVER_VALUE":{"value":"from-the-server"},"AGENT_SERVER_VALUE":{"value":"from-the-server"}}}`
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
// the build's out folder, and exits 0. The engine holds the built image, under
// qory/targets/, by its digest, and it runs as the wall's user. Any other command is fakeDocker's.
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
"run --detach "*)
	echo 5e7c0ffee
	exit 0 ;;
"image inspect --format {{json .RepoDigests}} "*/qory/targets/*)
	printf '["%s"]\n' "$5"
	exit 0 ;;
"image inspect --format {{json .Config}} "*/qory/targets/*)
	echo '{"User":"1000:1000","Env":["PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin","HOME=/home/agent"]}'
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
	_, port, err := net.SplitHostPort(srv.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	return "localhost:" + port
}

// TestARunBuildsItsImageAtARealGateway is a read run whose documents have a build, at a
// gateway of Forager's in this process whose fake Qory Apiary's run configuration has a
// security policy and the variables SERVER_VALUE and AGENT_SERVER_VALUE; --env passes
// ENV_VALUE and AGENT_ENV_VALUE. The build pushes to a registry on loopback, named
// localhost, which the machine's policy and the server's policy allow, so the run's
// proxy reaches it. The run opens in wall.prebuild_image's image, the build join runs a
// stand-in of qory run prebuild-step that writes a valid result, and the run writes
// dev.qory.run.built, switches to the built image, sets its run API check, which the
// gateway takes after the build join and the switch, fetches the image, which the
// gateway checks at the registry, runs the setup and joins session 1 in the built image,
// whose container exits 4. Nothing joins and no step runs before the switch. The build's
// container gets QORY_RUN_ID and the proxy with no password, and none of the run's
// variables, from the server or --env, AGENT_ names included. The check the gateway
// holds answers a POST of session 1, as the forwarder would ask it.
func TestARunBuildsItsImageAtARealGateway(t *testing.T) {
	t.Setenv("ENV_VALUE", "from-env")
	t.Setenv("AGENT_ENV_VALUE", "from-env")
	p := newPushRepoWith(t, "read", buildFiles())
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
	p.gatewayAllow, p.gatewayObserve = []string{"localhost"}, true
	p.flags = append(p.flags, "--env", "ENV_VALUE", "--env", "AGENT_ENV_VALUE")
	var calls []string
	var check func(context.Context, session.RunAPIRequest) (*session.RunAPIRefusal, error)
	p.onSetCheck = func(c func(context.Context, session.RunAPIRequest) (*session.RunAPIRefusal, error)) error {
		check = c
		return nil
	}
	// At session 1's join, the check answers what the forwarder would ask it of a POST
	// from session 1's container.
	var answers []string
	var refused *session.RunAPIRefusal
	p.onCall = func(call string) {
		calls = append(calls, call)
		if call != "join" || check == nil {
			return
		}
		for _, req := range []session.RunAPIRequest{
			{Path: "/verdict", Body: []byte(`{"verdict":"passed"}`)},
			{Path: "/artifacts", Body: []byte(`not json`)},
		} {
			refusal, err := check(context.Background(), req)
			if req.Path == "/artifacts" {
				refused = refusal
			}
			answers = append(answers, fmt.Sprintf("POST %s %s: refusal %+v, error %v", req.Path, req.Body, refusal, err))
		}
	}
	r := p.run(t, nil, nil)
	t.Logf("calls: %q", calls)
	for _, a := range answers {
		t.Log("session 1:", a)
	}
	t.Logf("output:\n%s", r.out)
	for _, pair := range [][2]string{{"build join", "built"}, {"built", "switch image"}, {"switch image", "set run API check"}, {"set run API check", "fetch image"}, {"fetch image", "setup"}, {"setup", "join"}} {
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
	if check == nil || strings.Contains(r.out, "Turning on the push checks") {
		t.Errorf("the run API check was not set after the switch\n%s", r.out)
	}
	if cmd.ExitCode(r.err) != 4 || !strings.Contains(r.out, "claude exited 4") {
		t.Fatalf("session 1 did not run: %v (exit %d)\n%s", r.err, cmd.ExitCode(r.err), r.out)
	}
	// The push check refuses a push that does not read, from session 1 as from any.
	if refused == nil || refused.Code != "push_check_failed" {
		t.Errorf("session 1's push that does not read got %+v", refused)
	}
	built := host + "/qory/targets/0123456789abcdef@" + buildDigest
	if docker, err := os.ReadFile(log); err != nil || !regexp.MustCompile(`(?m)^run --rm --interactive --name qory-\S+-agent .* `+regexp.QuoteMeta(built)+` `).Match(docker) {
		t.Errorf("session 1's container did not run in %s: %v", built, err)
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
	// The docker log has session 1's environment too, which gets the run's variables.
	if lines := strings.Join(build, "\n"); strings.Contains(lines, "from-the-server") || strings.Contains(lines, "from-env") {
		t.Error("a value of the run's variables reached the build")
	}
}
