package config_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/qoryai/qory/internal/config"
)

// TestCheckAgentName is each kind of name a walled run passes: one without AGENT_ in
// exact case is as it is, and one with it is checked as the agent's container gets it,
// the prefix removed once, against Forager's names and the deny list in any case.
func TestCheckAgentName(t *testing.T) {
	for _, c := range []struct {
		name, rest string
		fault      config.AgentFault
	}{
		{"AGENT_MAPS_KEY", "MAPS_KEY", config.AgentNameFine},
		{"AGENT_AGENT_X", "AGENT_X", config.AgentNameFine},
		{"AGENT__X", "_X", config.AgentNameFine},
		{"AGENTX", "AGENTX", config.AgentNameFine},
		{"MY_AGENT_PATH", "MY_AGENT_PATH", config.AgentNameFine},
		{"agent_path", "agent_path", config.AgentNameFine},
		{"Agent_PATH", "Agent_PATH", config.AgentNameFine},
		{"PATH", "PATH", config.AgentNameFine},
		{"AGENT_", "", config.AgentNameEmpty},
		{"AGENT_9X", "9X", config.AgentNameInvalid},
		{"AGENT_X-Y", "X-Y", config.AgentNameInvalid},
		{"AGENT_PATH", "PATH", config.AgentNameForagers},
		{"AGENT_path", "path", config.AgentNameForagers},
		{"AGENT_HOME", "HOME", config.AgentNameForagers},
		{"AGENT_LD_PRELOAD", "LD_PRELOAD", config.AgentNameForagers},
		{"AGENT_SSL_CERT_FILE", "SSL_CERT_FILE", config.AgentNameForagers},
		{"AGENT_HTTPS_PROXY", "HTTPS_PROXY", config.AgentNameForagers},
		{"AGENT_no_proxy", "no_proxy", config.AgentNameForagers},
		{"AGENT_QORY_X", "QORY_X", config.AgentNameForagers},
		{"AGENT_qory_run_id", "qory_run_id", config.AgentNameForagers},
		{"AGENT_QORY_RUN_KEY", "QORY_RUN_KEY", config.AgentNameForagers},
		{"AGENT_GH_TOKEN", "GH_TOKEN", config.AgentNameForgeToken},
		{"AGENT_gitlab_token", "gitlab_token", config.AgentNameForgeToken},
		{"AGENT_ANTHROPIC_API_KEY", "ANTHROPIC_API_KEY", config.AgentNameModelKey},
		{"AGENT_openai_api_key", "openai_api_key", config.AgentNameModelKey},
	} {
		rest, fault, err := config.CheckAgentName(c.name)
		if err != nil || rest != c.rest || fault != c.fault {
			t.Errorf("%s: %q, fault %d, %v; want %q, fault %d", c.name, rest, fault, err, c.rest, c.fault)
		}
	}
}

// TestDeniedMatchesNamesAndPatterns is the deny list's names and patterns, matched whole
// in any case; its forge tokens and model keys are left to CheckAgentName.
func TestDeniedMatchesNamesAndPatterns(t *testing.T) {
	for name, want := range map[string]bool{
		"PATH": true, "path": true, "DOCKER_HOST": true, "HTTP_PROXY": true, "x_proxy": true,
		"QORY_ANYTHING": true, "QORY_": true, "MAPS_KEY": false, "PATHS": false, "MY_PATH": false,
		"PROXY": false, "GH_TOKEN": false, "ANTHROPIC_API_KEY": false,
	} {
		if got, err := config.Denied(name); err != nil || got != want {
			t.Errorf("Denied(%s) = %t, %v; want %t", name, got, err, want)
		}
	}
}

// TestWallEnvRefusesAnAgentName is each refusal of a wall.env entry with AGENT_: the
// fix, the entry as written, and the file.
func TestWallEnvRefusesAnAgentName(t *testing.T) {
	hermetic(t)
	for _, c := range []struct{ name, want string }{
		{"AGENT_", "Remove wall.env[1], or add a name after AGENT_ in it, such as AGENT_MAPS_KEY.\n  It is AGENT_ alone."},
		{"AGENT_9X", "Rename wall.env[1]: after AGENT_ use A-Z, a-z, 0-9 and _, not a digit first.\n  It is AGENT_9X."},
		{"AGENT_PATH", "Remove wall.env[1].\n  It is AGENT_PATH, and wall.env never sets PATH."},
		{"AGENT_path", "Remove wall.env[1].\n  It is AGENT_path, and wall.env never sets path."},
		{"AGENT_QORY_RUN_KEY", "Remove wall.env[1].\n  It is AGENT_QORY_RUN_KEY, and wall.env never sets QORY_RUN_KEY."},
		{"AGENT_HTTPS_PROXY", "Remove wall.env[1].\n  It is AGENT_HTTPS_PROXY, and wall.env never sets HTTPS_PROXY."},
		{"AGENT_GH_TOKEN", "Remove wall.env[1].\n  It is AGENT_GH_TOKEN, and the gateway gives the agent its forge token.\n  Without a run key, define the token under gateway.credentials in forager.yaml."},
		{"AGENT_ANTHROPIC_API_KEY", "Remove wall.env[1].\n  It is AGENT_ANTHROPIC_API_KEY, and the gateway gives the agent its model key.\n  Without a run key, define a model key under gateway.credentials in forager.yaml."},
	} {
		path := foragerFile(t, "wall: {adapter: docker, env: [AGENT_MAPS_KEY, "+c.name+"]}\n")
		_, err := config.Load(t.TempDir(), true)
		want := c.want + "\n  wall.env is in " + path + "."
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: error %v, want %q", c.name, err, want)
		}
	}
}

// TestWallEnvTakesAnAgentName is the wall.env entries a walled run passes as they are:
// an allowed name after AGENT_, AGENT_AGENT_X, and names with AGENT_ elsewhere or in
// another case.
func TestWallEnvTakesAnAgentName(t *testing.T) {
	hermetic(t)
	want := []string{"AGENT_MAPS_KEY", "AGENT_AGENT_X", "AGENTX", "MY_AGENT_PATH", "agent_path"}
	foragerFile(t, "wall: {adapter: docker, env: ["+strings.Join(want, ", ")+"]}\n")
	conf, err := config.Load(t.TempDir(), true)
	if err != nil {
		t.Fatal(err)
	}
	if got := conf.Forager.Wall.Env; !slices.Equal(got, want) {
		t.Errorf("wall.env %v, want %v", got, want)
	}
}
