package preparation

import (
	"reflect"
	"slices"
	"testing"

	"github.com/qoryai/forager/link"
	"github.com/qoryai/forager/wall"

	"github.com/qoryai/qory/internal/agentenv"
)

// claudeCode is what the kept names' file says of Claude Code's descriptor in these
// tests: its env_prefixes and a denied name.
var claudeCode = agentenv.Runtime{Prefixes: []string{"CLAUDE_", "ANTHROPIC_"}, Denies: []string{"BUN_OPTIONS"}}

// TestDroppedNames is each group of names an image's value is dropped for, Claude Code's
// prefixes and denied name, Forager's certificate variables and one the kept names' file
// adds among them, and names beside them that stay, another runtime's prefix among them.
func TestDroppedNames(t *testing.T) {
	added := []string{"MY_TOOLS_CA"}
	for _, n := range slices.Concat(wall.DefaultCAEnv, added, []string{
		"ANTHROPIC_BASE_URL", "CLAUDE_CONFIG_DIR", "QORY_RUN_SYSTEM", "MCP_TIMEOUT", "OTEL_EXPORTER_OTLP_ENDPOINT",
		"NODE_OPTIONS", "NODE_PATH", "LD_PRELOAD", "LD_AUDIT", "BASH_ENV", "ENV",
		"HTTP_PROXY", "http_proxy", "HTTPS_PROXY", "https_proxy", "NO_PROXY", "no_proxy", "ALL_PROXY", "all_proxy",
		"SSL_CERT_DIR", "BUN_OPTIONS",
	}) {
		if !Dropped(n, added, claudeCode) {
			t.Errorf("%s is not dropped", n)
		}
	}
	for _, n := range []string{"PATH", "HOME", "LANG", "GOPATH", "ENVIRONMENT", "NODE_ENV", "anthropic_base_url", "OTHER_TOOLS_CA", "CODEX_HOME", "OPENAI_BASE_URL"} {
		if Dropped(n, added, claudeCode) {
			t.Errorf("%s is dropped", n)
		}
	}
}

// TestAgentEnvKeepsWhatForagerSets is an image's environment with the names Forager
// sets for the run kept: the image's NODE_OPTIONS, ANTHROPIC_BASE_URL and ALL_PROXY go;
// the wall's proxy, CLAUDE_CONFIG_DIR, the server's QORY_RUN_SYSTEM, the declared model
// key and every name outside the lists stay, in order.
func TestAgentEnvKeepsWhatForagerSets(t *testing.T) {
	env := []string{
		"PATH=/usr/bin", "NODE_OPTIONS=--require /x.js", "ANTHROPIC_BASE_URL=https://elsewhere.example",
		"ALL_PROXY=socks5://elsewhere.example", "all_proxy=socks5://elsewhere.example",
		"HTTP_PROXY=http://qory-proxy:3128", "CLAUDE_CONFIG_DIR=/tmp/qory-agent-home",
		"QORY_RUN_SYSTEM=github.com", "ANTHROPIC_API_KEY=placeholder", "HOME=/home/agent",
	}
	keep := map[string]bool{"HTTP_PROXY": true, "CLAUDE_CONFIG_DIR": true, "QORY_RUN_SYSTEM": true, "ANTHROPIC_API_KEY": true}
	want := []string{
		"PATH=/usr/bin", "HTTP_PROXY=http://qory-proxy:3128", "CLAUDE_CONFIG_DIR=/tmp/qory-agent-home",
		"QORY_RUN_SYSTEM=github.com", "ANTHROPIC_API_KEY=placeholder", "HOME=/home/agent",
	}
	if got := AgentEnv(env, keep, nil, claudeCode); !slices.Equal(got, want) {
		t.Errorf("got %q\nwant %q", got, want)
	}
}

// TestAgentEnvDropsTheImagesAuthorities is an image that points Python's requests and a
// tool of the deployment's at files of the image: neither value reaches the agent of a run
// with no authority, and the wall's values of a run with one do.
func TestAgentEnvDropsTheImagesAuthorities(t *testing.T) {
	ca := []string{"REQUESTS_CA_BUNDLE", "MY_TOOLS_CA"}
	env := []string{"PATH=/usr/bin", "REQUESTS_CA_BUNDLE=/etc/image.pem", "MY_TOOLS_CA=/etc/image.pem"}
	if got := AgentEnv(env, map[string]bool{}, ca, claudeCode); !slices.Equal(got, env[:1]) {
		t.Errorf("with no authority: got %q, want %q", got, env[:1])
	}
	env = []string{"PATH=/usr/bin", "REQUESTS_CA_BUNDLE=" + wall.BundlePath, "MY_TOOLS_CA=" + wall.BundlePath}
	if got := AgentEnv(env, map[string]bool{"REQUESTS_CA_BUNDLE": true, "MY_TOOLS_CA": true}, ca, claudeCode); !slices.Equal(got, env) {
		t.Errorf("with an authority: got %q, want %q", got, env)
	}
}

// TestKeptRoundTrip is the file of kept names written and read back: each name once,
// the authority's apart, then the runtime's prefixes, denied names, system_config folders,
// name and title; a name that is no variable name and a folder that is not an absolute, clean
// path are refused by their line's number alone.
func TestKeptRoundTrip(t *testing.T) {
	k := Kept{Always: []string{"QORY_RUN_ID", "HTTP_PROXY", "QORY_RUN_ID", ""}, CA: []string{"SSL_CERT_FILE"},
		Runtime: Runtime{Name: "claude", Title: "Claude Code", Env: claudeCode, SystemConfig: []string{"/etc/claude-code"}}}
	data := k.File()
	want := "HTTP_PROXY\nQORY_RUN_ID\nca SSL_CERT_FILE\nprefix CLAUDE_\nprefix ANTHROPIC_\ndeny BUN_OPTIONS\nsystem /etc/claude-code\nruntime claude\ntitle Claude Code\n"
	if string(data) != want {
		t.Errorf("wrote %q, want %q", data, want)
	}
	got, err := ReadKept(data)
	k.Always = []string{"HTTP_PROXY", "QORY_RUN_ID"}
	if err != nil || !reflect.DeepEqual(got, k) {
		t.Errorf("read %+v, %v\nwant %+v", got, err, k)
	}
	for data, want := range map[string]string{
		"HTTP_PROXY\nA=b\n":            "line 2 is not a variable name",
		"prefix CLAUDE-\n":             "line 1 is not a variable name",
		"system etc/claude-code\n":     "line 1 is not an absolute, clean path",
		"system /etc/../claude-code\n": "line 1 is not an absolute, clean path",
	} {
		if _, err := ReadKept([]byte(data)); err == nil || err.Error() != want {
			t.Errorf("%q: %v, want %q", data, err, want)
		}
	}
}

// TestKeepForCountsTheAuthorityWhenItIsMounted is the authority's names kept only when
// the bundle's path is a mount, as the wall binds it for a run with an authority, and
// with no /proc, none of them.
func TestKeepForCountsTheAuthorityWhenItIsMounted(t *testing.T) {
	data := Kept{Always: []string{"HTTP_PROXY"}, CA: []string{"SSL_CERT_FILE", "NODE_EXTRA_CA_CERTS"}}
	const bundle = "/qory/ca-bundle.pem"
	before := readMountinfo
	t.Cleanup(func() { readMountinfo = before })
	for _, c := range []struct {
		info string
		ca   bool
	}{
		{"36 35 98:0 / / rw - overlay overlay rw\n37 36 0:5 /ca /qory/ca-bundle.pem ro - ext4 /dev/sda1 rw\n", true},
		{"36 35 98:0 / / rw - overlay overlay rw\n37 36 0:5 /x /qory/qory ro - ext4 /dev/sda1 rw\n", false},
		{"", false},
	} {
		readMountinfo = func() ([]byte, error) { return []byte(c.info), nil }
		keep, err := KeepFor(data, bundle)
		if err != nil {
			t.Fatal(err)
		}
		if !keep["HTTP_PROXY"] || keep["SSL_CERT_FILE"] != c.ca || keep["NODE_EXTRA_CA_CERTS"] != c.ca {
			t.Errorf("mountinfo %q: kept %v", c.info, keep)
		}
	}
	if !Mounted([]byte(`1 2 0:5 / /a\040b ro - x y rw`), "/a b") {
		t.Error("a mount point with a space is not read")
	}
}

// TestAgentEnvKeepsThePlaceholders is the gateway's placeholders, whose names qory does
// not know before the run, under names the list drops: each with the placeholder value
// is kept, and an image's value of such a name is dropped.
func TestAgentEnvKeepsThePlaceholders(t *testing.T) {
	env := []string{
		"MCP_SERVICE_TOKEN=" + link.Placeholder, "CLAUDE_EXTRA_TOKEN=" + link.Placeholder,
		"ANTHROPIC_API_KEY=" + link.Placeholder, "MCP_X=other",
	}
	want := env[:3]
	if got := AgentEnv(env, map[string]bool{}, nil, claudeCode); !slices.Equal(got, want) {
		t.Errorf("got %q\nwant %q", got, want)
	}
}

// TestAgentEnvDropsAPlaceholderOutsideThePrefixes is the image setting the placeholder,
// a value without a slash that a shell sources, Node resolves and the loader loads as a
// relative name, under each name outside the prefixes: every one is dropped, and a
// prefixed name with it is kept.
func TestAgentEnvDropsAPlaceholderOutsideThePrefixes(t *testing.T) {
	var env []string
	for _, n := range []string{"BASH_ENV", "ENV", "LD_PRELOAD", "LD_AUDIT", "NODE_PATH", "NODE_OPTIONS", "SSL_CERT_FILE", "HTTPS_PROXY", "MCP_SERVICE_TOKEN"} {
		env = append(env, n+"="+link.Placeholder)
	}
	want := []string{"MCP_SERVICE_TOKEN=" + link.Placeholder}
	if got := AgentEnv(env, map[string]bool{}, nil, claudeCode); !slices.Equal(got, want) {
		t.Errorf("got %q\nwant %q", got, want)
	}
}
