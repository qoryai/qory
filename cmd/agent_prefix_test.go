package cmd_test

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/qoryai/forager/session"

	"github.com/qoryai/qory/cmd"
	"github.com/qoryai/qory/internal/proxygit/proxygittest"
)

// TestTheSetupAndTheAgentSplitTheVariables is a walled run from a control plane that
// lists acme/shop, set up outside, whose environment Forager resolves at a gateway in
// this process. --env passes DEPLOY_TARGET, AGENT_MAPS_KEY, SHARED and AGENT_SHARED, and
// wall.env LOG_DIR and DEPLOY_TARGET. The setup container gets each name without
// AGENT_ under its name, AGENT_MAPS_KEY as MAPS_KEY, and SHARED's value over
// AGENT_SHARED's; the agent gets only MAPS_KEY and AGENT_SHARED's value as SHARED. The
// gateway in this process has no control plane, so Forager's SetupEnv here has no server
// values: QORY_RUN_SYSTEM and QORY_RUN_REPOSITORIES are not checked in the setup.
// TestAWalledRunSaysWhichValuesTheAgentDoesNotGet checks that the agent gets both.
//
// --env passes OPENAI_API_KEY too, a model key of the deny list that is not Claude
// Code's, so the run key's check of its model's credential and of forge tokens lets it
// through. Neither container gets it, and Forager prints its fix as the setup's
// variables resolve. The session's variables resolve where this test's join gives
// OnVariables the record Forager's join gives: OPENAI_API_KEY from --env, left out as
// not_agent, which the deny list would leave out as AGENT_OPENAI_API_KEY too. As the
// setup container got the run's variables, qory run says only that the value is not
// used, and not the line of a run without a setup container.
func TestTheSetupAndTheAgentSplitTheVariables(t *testing.T) {
	for name, v := range map[string]string{"DEPLOY_TARGET": "staging", "AGENT_MAPS_KEY": "maps", "SHARED": "plain", "AGENT_SHARED": "agent", "LOG_DIR": "/var/log/app", "OPENAI_API_KEY": "fake-model-key-for-a-test"} {
		t.Setenv(name, v)
	}
	h := newHostFetch(t, "", "main")
	docker, _ := fakeDocker(t)
	writeFile(t, filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "qory", "forager.yaml"), "wall:\n  adapter: docker\n  image: example.com/agent:1\n  command: "+docker+"\n  helper: "+staticELF(t)+"\n  user: \"1000:1000\"\n  env: [LOG_DIR, DEPLOY_TARGET]\n")
	gw := newKeyedGateway(t)
	key := mintRunKey(t, keyRunID, gw.url())
	t.Setenv("QORY_RUN_KEY", "")
	var setups []session.SetupSpec
	var agent []string
	var agentErr error
	_, _, restore := cmd.OpenNowhereWith(cmd.Nowhere{
		System: proxygittest.Host, Repositories: "acme/shop",
		Proxy: h.server.Proxy.URL, CABundle: h.server.Proxy.CABundle, Dir: h.runDir,
		StackProxy: h.server.Stack.URL, StackCABundle: h.server.Stack.CABundle,
		AtGateway: true, RealEnv: true,
		OnAgentEnv: func(env []string, err error) { agent, agentErr = env, err },
		Setup: func(s session.SetupSpec) error {
			setups = append(setups, s)
			return nil
		},
	})
	defer restore()
	defer cmd.SetJoinSession(func(s session.SessionSpec) {
		if s.OnVariables != nil {
			s.OnVariables(session.Applied{{Name: "OPENAI_API_KEY", Lost: []session.Loss{{From: session.FromRun, Why: session.WhyNotAgent, WithPrefix: session.WhyDenied}}}})
		}
	})()
	out, err := run(t, "run", "claude", "--home", t.TempDir(), "--run-key-fd", descriptor(t, key),
		"--env", "DEPLOY_TARGET", "--env", "AGENT_MAPS_KEY", "--env", "SHARED", "--env", "AGENT_SHARED", "--env", "OPENAI_API_KEY")
	if !errors.Is(err, cmd.ErrJoinedNowhere) || len(setups) != 1 || agentErr != nil {
		t.Fatalf("%d setups, the agent's environment's error %v, %v (exit %d)\n%s", len(setups), agentErr, err, cmd.ExitCode(err), out)
	}
	wants(t, out, "qory run: OPENAI_API_KEY from --env is not used: no source may set it\n", "qory run: Remove OPENAI_API_KEY from --env: the gateway gives the agent its model key.\nWithout a run key, define the key under gateway.credentials in forager.yaml.\n")
	lacks(t, out, "define a model key under gateway.credentials", "fake-model-key-for-a-test")
	for _, env := range [][]string{setups[0].Env, agent} {
		for _, kv := range env {
			if strings.HasPrefix(kv, "OPENAI_API_KEY=") {
				t.Error("a container gets OPENAI_API_KEY")
			}
		}
	}
	setup := setups[0].Env
	for _, kv := range []string{"DEPLOY_TARGET=staging", "LOG_DIR=/var/log/app", "MAPS_KEY=maps", "SHARED=plain"} {
		if !slices.Contains(setup, kv) {
			t.Errorf("the setup's variables lack %s", strings.SplitN(kv, "=", 2)[0])
		}
	}
	for _, kv := range []string{"MAPS_KEY=maps", "SHARED=agent"} {
		if !slices.Contains(agent, kv) {
			t.Errorf("the agent's variables lack %s", kv)
		}
	}
	for _, env := range [][]string{setup, agent} {
		for _, kv := range env {
			if strings.HasPrefix(kv, "AGENT_") {
				t.Errorf("a container gets %s", strings.SplitN(kv, "=", 2)[0])
			}
		}
	}
	for _, kv := range agent {
		if name, _, _ := strings.Cut(kv, "="); name == "DEPLOY_TARGET" || name == "LOG_DIR" {
			t.Errorf("the agent's variables have %s", name)
		}
	}
}

// TestAWalledRunSaysWhichValuesTheAgentDoesNotGet is a walled run against the server,
// whose run configuration lists no repositories, so the run starts no setup container,
// with wall.setup absent and set to inside; with no repositories no setup command runs,
// so Forager's line for a setup in the agent's container is not shown here. The run
// configuration sets AGENT_SHARED, PLAIN_SERVER, QORY_RUN_SYSTEM and an empty
// QORY_RUN_REPOSITORIES. --env passes AGENT_SHARED, DEPLOY_TARGET and DOCKER_CERT_PATH,
// and wall.env DEPLOY_TARGET, LOG_DIR and DOCKER_TLS_VERIFY. The agent gets the server's
// AGENT_SHARED as SHARED, QORY_RUN_SYSTEM and QORY_RUN_REPOSITORIES, and none of the
// names without AGENT_. qory run says that AGENT_SHARED from --env is not used, by the name
// --env gives, and prints the notice once for DEPLOY_TARGET, from --env, and once for
// LOG_DIR, from wall.env. Forager's deny list lists the two DOCKER_ names, so they get no
// notice: DOCKER_CERT_PATH from --env gets the line of why it is not used, and
// DOCKER_TLS_VERIFY from wall.env none. --env and wall.env pass CLAUDE_CONFIG_DIR, which
// only Claude Code's list denies: --env's value gets the line that the runtime sets it,
// and neither gets the notice. --env passes GH_TOKEN, a forge token, and wall.env
// OPENAI_API_KEY, a model key: with no setup container, each gets the refusal of its
// AGENT_ name, citing the name as passed, and the agent gets neither.
func TestAWalledRunSaysWhichValuesTheAgentDoesNotGet(t *testing.T) {
	for name, where := range map[string]string{"no setup container": "", "setup inside": "inside"} {
		t.Run(name, func(t *testing.T) {
			root := newCheckout(t)
			copyFixture(t, "two-modules", root)
			composedForFake(t, root, "claude")
			docker, log := fakeDocker(t)
			srv := newFakeServer(t, `{"version":1,"egress":{"mode":"observe"}}`)
			srv.variables = `{"AGENT_SHARED":{"value":"from-server"},"PLAIN_SERVER":{"value":"from-server"},"QORY_RUN_SYSTEM":{"value":"git.example.com"},"QORY_RUN_REPOSITORIES":{"value":""}}`
			section := "wall:\n  adapter: docker\n  image: example.com/agent:1\n  command: " + docker + "\n  helper: " + staticELF(t) + "\n  user: \"1000:1000\"\n  env: [DEPLOY_TARGET, LOG_DIR, DOCKER_TLS_VERIFY, OPENAI_API_KEY, CLAUDE_CONFIG_DIR]\n"
			if where != "" {
				section += "  setup: " + where + "\n"
			}
			serverFile(t, srv, section)
			t.Setenv("AGENT_SHARED", "from-run")
			t.Setenv("DEPLOY_TARGET", "staging")
			t.Setenv("LOG_DIR", "/var/log/app")
			t.Setenv("DOCKER_CERT_PATH", "/nonexistent/certs")
			t.Setenv("DOCKER_TLS_VERIFY", "")
			t.Setenv("GH_TOKEN", "not-a-token")
			t.Setenv("OPENAI_API_KEY", "not-a-key")
			t.Setenv("CLAUDE_CONFIG_DIR", "/nonexistent/claude")
			out, err := run(t, "run", "claude", "--env", "AGENT_SHARED", "--env", "DEPLOY_TARGET", "--env", "DOCKER_CERT_PATH", "--env", "GH_TOKEN", "--env", "CLAUDE_CONFIG_DIR")
			if cmd.ExitCode(err) != 4 {
				t.Fatalf("run returned %v (exit %d)\n%s", err, cmd.ExitCode(err), out)
			}
			host := strings.TrimPrefix(srv.URL, "http://")
			deploy := "qory run: use AGENT_DEPLOY_TARGET in --env: the agent gets only AGENT_ names\n"
			logDir := "qory run: use AGENT_LOG_DIR in wall.env: the agent gets only AGENT_ names\n"
			wants(t, out, "qory run: AGENT_SHARED from --env is not used: "+host+" sets it\n", deploy, logDir,
				"qory run: DOCKER_CERT_PATH from --env is not used: no source may set it\n",
				"qory run: CLAUDE_CONFIG_DIR from --env is not used: the agent's runtime sets it, so a run never takes it from --env\n",
				"qory run: remove GH_TOKEN from --env: the gateway gives the agent its forge token\n"+
					"  Without a run key, define the token under gateway.credentials in forager.yaml.\n",
				"qory run: Remove wall.env[3].\n"+
					"  It is OPENAI_API_KEY, and the gateway gives the agent its model key.\n"+
					"  Without a run key, define a model key under gateway.credentials in forager.yaml.\n"+
					"  wall.env is in ")
			lacks(t, out, "AGENT_DOCKER_CERT_PATH", "AGENT_DOCKER_TLS_VERIFY", "DOCKER_TLS_VERIFY from", "GH_TOKEN from --env is not used", "AGENT_GH_TOKEN", "AGENT_OPENAI_API_KEY", "AGENT_CLAUDE_CONFIG_DIR")
			if n := strings.Count(out, deploy); n != 1 {
				t.Errorf("the notice for DEPLOY_TARGET is printed %d times\n%s", n, out)
			}
			if n := strings.Count(out, logDir); n != 1 {
				t.Errorf("the notice for LOG_DIR is printed %d times\n%s", n, out)
			}
			lacks(t, out, "AGENT_DEPLOY_TARGET in wall.env", "PLAIN_SERVER", "not_agent")
			data, err := os.ReadFile(log)
			if err != nil {
				t.Fatal(err)
			}
			wants(t, string(data), "env: SHARED=from-server\n", "env: QORY_RUN_SYSTEM=git.example.com\n", "env: QORY_RUN_REPOSITORIES=\n")
			lacks(t, string(data), "DEPLOY_TARGET=", "LOG_DIR=", "PLAIN_SERVER=", "AGENT_SHARED=", "from-run", "not-a-token", "not-a-key")
		})
	}
}
