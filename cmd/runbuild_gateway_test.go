package cmd_test

import (
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/qoryai/forager/accesskey"
	"github.com/qoryai/forager/gateway"
	"github.com/qoryai/forager/receiver"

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
// log of the [fakeDocker] it wraps, each line after "build env: ", writes [builtResult]
// to out, the build's out folder, and exits 0. Any other command is fakeDocker's.
func buildingDocker(t *testing.T, out string) (string, string) {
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
	printf '%s' '`+builtResult+`' > `+filepath.Join(out, "result.json")+`
	exit 0 ;;
esac
exec `+inner+` "$@"
`)
	if err := os.Chmod(script, 0o755); err != nil {
		t.Fatal(err)
	}
	return script, log
}

// TestARunBuildsItsImageAtARealGateway is a read run whose documents have a build, at a
// gateway of Forager's in this process whose control plane's run configuration has a
// security policy and the variables SERVER_VALUE and AGENT_SERVER_VALUE; --env passes
// ENV_VALUE and AGENT_ENV_VALUE. The run opens in
// wall.prebuild_image's image, the build join runs a stand-in of qory run prebuild-step
// that writes a valid result, and the run writes dev.qory.run.built, switches to the
// built image, fetches it and joins session 1, whose container exits 4. Nothing joins
// and no step runs before the switch. The build's container gets QORY_RUN_ID and the
// proxy with no password, and none of the run's variables, from the server or --env.
//
// It is skipped: Forager refuses the build join's deny list, *, which a pattern of
// nothing but * cannot be, and refuses SetRunAPICheck after the build join, so the run
// stops before its push checks are on.
func TestARunBuildsItsImageAtARealGateway(t *testing.T) {
	t.Skip("Forager refuses the build join's Variables.Deny [*] and SetRunAPICheck after the build join")
	t.Setenv("ENV_VALUE", "from-env")
	t.Setenv("AGENT_ENV_VALUE", "from-env")
	p := newPushRepo(t, "read")
	out := filepath.Join(os.Getenv("XDG_STATE_HOME"), "qory", "pool", "runs", keyRunID, "out")
	docker, log := buildingDocker(t, out)
	writeFile(t, filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "qory", "forager.yaml"), buildYAML(t, docker, buildAgent)+"  images_allow: [registry.example.com/targets/]\n")
	p.change = withBuild
	p.real = true
	p.gatewayServer = buildControl(t)
	p.flags = append(p.flags, "--env", "ENV_VALUE", "--env", "AGENT_ENV_VALUE")
	var calls []string
	p.onCall = func(call string) { calls = append(calls, call) }
	r := p.run(t, nil, nil)
	if !strings.Contains(r.out, "exited 4") {
		t.Fatalf("session 1 did not run: %v (exit %d)\n%s\n%q", r.err, cmd.ExitCode(r.err), r.out, calls)
	}
	for _, pair := range [][2]string{{"build join", "built"}, {"built", "switch image"}, {"switch image", "fetch image"}, {"fetch image", "join"}} {
		before(t, calls, pair[0], pair[1])
	}
	switched := strings.Join(calls[:max(slices.Index(calls, "switch image"), 0)], "\n")
	for _, call := range []string{"join", "setup", "fetch image"} {
		if strings.Contains("\n"+switched+"\n", "\n"+call+"\n") {
			t.Errorf("the run called %s before the switch: %q", call, calls)
		}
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
		t.Fatalf("the build's container had no environment file:\n%s", data)
	}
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
