package cmd

import (
	"strconv"
	"strings"
	"testing"

	"github.com/qoryai/forager/session/runtimes"
	"github.com/qoryai/forager/session/runtimes/catalog"

	"github.com/qoryai/qory/internal/config"
	"github.com/qoryai/qory/internal/exports"
)

// TestEnvRefusesAnAgentName is each refusal of an --env name with AGENT_ in a walled
// run: an input error that starts with its fix and contains the name as passed, never a
// value, and whose first line has at most exports.LineMax characters, so with the cross
// it fits in 100. A name that would make the line longer is shortened in it, and a last
// line contains the whole name. A name whose rest is not a variable's name is quoted, so
// a newline or an escape byte in it is printed escaped.
func TestEnvRefusesAnAgentName(t *testing.T) {
	const forge = ": the gateway gives the agent its forge token\n  Without a run key, define the token under gateway.credentials in forager.yaml."
	const model = ": the gateway gives the agent its model key\n  Without a run key, define a model key under gateway.credentials in forager.yaml."
	for _, c := range []struct{ name, want string }{
		{"AGENT_", "remove AGENT_ from --env, or add a name after it, such as AGENT_MAPS_KEY"},
		{"AGENT_9X", "rename \"AGENT_9X\" in --env: after AGENT_ use A-Z, a-z, 0-9 and _, not a digit first"},
		{"AGENT_X-Y", "rename \"AGENT_X-Y\" in --env: after AGENT_ use A-Z, a-z, 0-9 and _, not a digit first"},
		{"AGENT_\x1b[2K\nX", "rename \"AGENT_\\x1b[2K\\nX\" in --env: after AGENT_ use A-Z, a-z, 0-9 and _, not a digit first"},
		{"AGENT_PATH", "remove AGENT_PATH from --env: --env never sets PATH in a walled run"},
		{"AGENT_path", "remove AGENT_path from --env: --env never sets path in a walled run"},
		{"AGENT_HOME", "remove AGENT_HOME from --env: --env never sets HOME in a walled run"},
		{"AGENT_QORY_X", "remove AGENT_QORY_X from --env: --env never sets QORY_X in a walled run"},
		{"AGENT_QORY_RUN_KEY", "remove AGENT_QORY_RUN_KEY from --env: --env never sets QORY_RUN_KEY in a walled run"},
		{"AGENT_http_proxy", "remove AGENT_http_proxy from --env: --env never sets http_proxy in a walled run"},
		{"AGENT_NODE_EXTRA_CA_CERTS", "remove AGENT_NODE_EXTRA_CA_CERTS from --env: --env never sets NODE_EXTRA_CA_CERTS in a walled run"},
		{"AGENT_GH_TOKEN", "remove AGENT_GH_TOKEN from --env" + forge},
		{"AGENT_GH_TOKEN=forge-token-value", "remove AGENT_GH_TOKEN from --env" + forge},
		{"AGENT_GH_ENTERPRISE_TOKEN", "remove AGENT_GH_ENTERPRISE_TOKEN from --env" + forge},
		{"AGENT_GITHUB_ENTERPRISE_TOKEN", "remove AGENT_GITHUB_ENTERPRISE_TOKEN from --env" + forge},
		{"AGENT_ANTHROPIC_API_KEY", "remove AGENT_ANTHROPIC_API_KEY from --env" + model},
		{"AGENT_ANTHROPIC_AUTH_TOKEN", "remove AGENT_ANTHROPIC_AUTH_TOKEN from --env" + model},
		{"AGENT_CLAUDE_CODE_OAUTH_TOKEN", "remove AGENT_CLAUDE_CODE_OAUTH_TOKEN from --env" + model},
	} {
		if first, _, _ := strings.Cut(c.want, "\n"); len([]rune(first)) > exports.LineMax {
			t.Errorf("%s: the first line has %d characters, more than %d", c.name, len([]rune(first)), exports.LineMax)
		}
		_, err := passedVariables([]string{"AGENT_MAPS_KEY", c.name}, true)
		if err == nil || ExitCode(err) != ExitInput || err.Error() != c.want {
			t.Errorf("%s: %v (exit %d), want %q, exit %d", c.name, err, ExitCode(err), c.want, ExitInput)
		}
	}
}

// TestEnvRefusesALongQuotedNameInALine is the refusal of an --env name whose rest is not
// a variable's name and whose quoted form, counted as printed, is long: a name of 24
// characters, which the quotes make 26, and names with several escaped bytes, each of
// which prints as 2 or 4 characters. The first line has at most exports.LineMax
// characters, with the name shortened in it, a last line gives the whole quoted name, and
// no line has a control byte.
func TestEnvRefusesALongQuotedNameInALine(t *testing.T) {
	for _, name := range []string{
		"AGENT_MY-SERVICE-API-KEY",
		"AGENT_9" + strings.Repeat("x", 17),
		"AGENT_" + strings.Repeat("\x1b", 5) + "X",
		"AGENT_X-" + strings.Repeat("ab\n", 5),
		"AGENT_" + strings.Repeat("\n", 18),
	} {
		_, err := passedVariables([]string{name}, true)
		if err == nil || ExitCode(err) != ExitInput {
			t.Fatalf("%q: %v (exit %d), want an input error", name, err, ExitCode(err))
		}
		text := err.Error()
		lines := strings.Split(text, "\n")
		if n := len([]rune(lines[0])); n > exports.LineMax || !strings.HasPrefix(lines[0], `rename "AGENT_`) || !strings.HasSuffix(lines[0], " in --env: "+config.TextAgentShape) {
			t.Errorf("%q: the first line, %d characters:\n%s", name, n, lines[0])
		}
		if last := lines[len(lines)-1]; !strings.HasPrefix(last, "  The full name of ") || !strings.HasSuffix(last, " is "+strconv.Quote(name)+".") {
			t.Errorf("%q: the last line:\n%s", name, last)
		}
		if strings.ContainsFunc(strings.Join(lines, ""), func(r rune) bool { return r < 0x20 || r == 0x7f }) {
			t.Errorf("%q: a line has a control byte: %q", name, text)
		}
	}
}

// TestEnvTakesAnAgentName is the --env names a run passes as they are: in a walled run,
// an allowed name after AGENT_, AGENT_AGENT_X, and names with AGENT_ elsewhere or in
// another case; in an unwalled run, which the rule does not cover, any AGENT_ name.
func TestEnvTakesAnAgentName(t *testing.T) {
	t.Setenv("AGENT_MAPS_KEY", "maps-value")
	t.Setenv("AGENT_AGENT_X", "x-value")
	walled := []string{"AGENT_MAPS_KEY", "AGENT_AGENT_X", "AGENTX", "MY_AGENT_PATH", "agent_path", "MAPS_KEY"}
	got, err := passedVariables(walled, true)
	if err != nil {
		t.Fatal(err)
	}
	if want := "AGENT_MAPS_KEY=maps-value AGENT_AGENT_X=x-value"; strings.Join(got, " ") != want {
		t.Errorf("passed %d variables, want AGENT_MAPS_KEY and AGENT_AGENT_X", len(got))
	}
	if _, err := passedVariables([]string{"AGENT_", "AGENT_9X", "AGENT_PATH", "AGENT_GH_TOKEN"}, false); err != nil {
		t.Errorf("an unwalled run: %v", err)
	}
}

// TestEncloseChecksAgentNamesBehindAWallOnly is enclose with --env AGENT_PATH: a run
// with no wall, or with --wall none over forager.yaml's wall, passes it, and a run
// behind a wall, by --wall or by forager.yaml, refuses it.
func TestEncloseChecksAgentNamesBehindAWallOnly(t *testing.T) {
	walledFile := &config.Forager{Wall: &config.ForagerWall{Adapter: config.WallDocker}}
	const refused = "remove AGENT_PATH from --env: --env never sets PATH in a walled run"
	for _, c := range []struct {
		what string
		r    *config.Forager
		o    wallOptions
		want string
	}{
		{"no wall", nil, wallOptions{}, ""},
		{"--wall none", walledFile, wallOptions{name: wallOff}, ""},
		{"--wall docker", nil, wallOptions{name: config.WallDocker, image: "i"}, refused},
		{"a wall in forager.yaml", walledFile, wallOptions{image: "i"}, refused},
	} {
		c.o.env = []string{"AGENT_PATH"}
		var spec runSpec
		err := enclose(&spec, c.r, c.o, "", false, "", t.TempDir(), t.TempDir())
		switch {
		case c.want == "" && err != nil:
			t.Errorf("%s: %v, want no refusal", c.what, err)
		case c.want != "" && (err == nil || err.Error() != c.want):
			t.Errorf("%s: %v, want %q", c.what, err, c.want)
		}
	}
}

// TestEnvAgentNameFitsTheLine is a long name: the first line of its refusal has at most
// exports.LineMax characters, and the refusal still contains the whole name.
func TestEnvAgentNameFitsTheLine(t *testing.T) {
	name := "AGENT_QORY_" + strings.Repeat("LONG_NAME_", 6)
	err := agentNamePassed(name)
	if err == nil {
		t.Fatal("no refusal")
	}
	first, _, _ := strings.Cut(err.Error(), "\n")
	if len([]rune(first)) > exports.LineMax || !strings.HasPrefix(first, "remove ") || !strings.Contains(err.Error(), name) {
		t.Errorf("refusal %q: want a first line of at most %d characters that starts with its fix, and the whole name", err, exports.LineMax)
	}
}

// TestModelCredentialPassedStripsThePrefix is a model key's and a forge token's variable
// with AGENT_ in a walled run given a run key: each is stopped with the name as passed.
func TestModelCredentialPassedStripsThePrefix(t *testing.T) {
	rt, err := catalog.Lookup("claude", "")
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		env, wallEnv []string
		want         string
	}{
		{[]string{"AGENT_ANTHROPIC_API_KEY=x"}, nil, "remove AGENT_ANTHROPIC_API_KEY from --env: a walled run given a run key takes the model's credential only through the gateway"},
		{nil, []string{"AGENT_CLAUDE_CODE_OAUTH_TOKEN"}, "remove AGENT_CLAUDE_CODE_OAUTH_TOKEN from wall.env in forager.yaml: a walled run given a run key takes the model's credential only through the gateway"},
		{[]string{"AGENT_GH_TOKEN"}, nil, "remove AGENT_GH_TOKEN from --env: a walled run given a run key takes a forge token only through the gateway"},
	} {
		if err := modelCredentialPassed(rt, c.env, c.wallEnv); err == nil || err.Error() != c.want {
			t.Errorf("%v %v: %v, want %q", c.env, c.wallEnv, err, c.want)
		}
	}
	if err := modelCredentialPassed(runtimes.Bare("other"), []string{"AGENT_MAPS_KEY", "AGENT_AGENT_GH_TOKEN"}, []string{"AGENTGH_TOKEN"}); err != nil {
		t.Errorf("names that are no credential after the prefix: %v", err)
	}
}
