package agentenv_test

import (
	"reflect"
	"slices"
	"testing"

	"github.com/qoryai/qory/internal/agentenv"
)

// claudeCode is what Claude Code's descriptor adds: its env_prefixes and a denied name.
var claudeCode = agentenv.Runtime{Prefixes: []string{"CLAUDE_", "ANTHROPIC_"}, Denies: []string{"BUN_OPTIONS"}}

// TestWidens is each fixed prefix and name, and each prefix and denied name of the
// runtime given, matched exactly and case included, and the variables that stay
// allowed, another runtime's among them.
func TestWidens(t *testing.T) {
	for _, name := range []string{"ANTHROPIC_API_KEY", "ANTHROPIC_", "CLAUDE_CONFIG_DIR", "QORY_RUN_KEY", "MCP_SERVERS", "OTEL_EXPORTER_OTLP_ENDPOINT",
		"NODE_OPTIONS", "NODE_PATH", "LD_PRELOAD", "LD_AUDIT", "BASH_ENV", "ENV", "BUN_OPTIONS"} {
		if !agentenv.Widens(name, claudeCode) {
			t.Errorf("%s does not widen", name)
		}
	}
	for _, name := range []string{"anthropic_api_key", "Claude_X", "XANTHROPIC_KEY", "ENVIRONMENT", "env", "NODE_OPTIONS_X", "LD_LIBRARY_PATH",
		"HTTPS_PROXY", "https_proxy", "NO_PROXY", "SSL_CERT_FILE", "NODE_EXTRA_CA_CERTS", "PATH", "GOPATH", "CARGO_HOME", "ANTHROPIC",
		"CODEX_HOME", "OPENAI_BASE_URL", "BUN_OPTIONS_X"} {
		if agentenv.Widens(name, claudeCode) {
			t.Errorf("%s widens", name)
		}
	}
}

// TestWidensForEachRuntime is the fixed prefixes alone with no runtime, and the prefixes
// and denied names of each runtime given, a runtime that only a descriptor describes
// among them.
func TestWidensForEachRuntime(t *testing.T) {
	gemini := agentenv.Runtime{Prefixes: []string{"GEMINI_"}, Denies: []string{"GOOGLE_GEMINI_BASE_URL"}}
	if got, want := agentenv.Prefixes(), []string{"QORY_", "MCP_", "OTEL_"}; !slices.Equal(got, want) {
		t.Errorf("Prefixes is %v, want %v", got, want)
	}
	if got, want := agentenv.Prefixes(claudeCode, gemini), []string{"QORY_", "MCP_", "OTEL_", "CLAUDE_", "ANTHROPIC_", "GEMINI_"}; !slices.Equal(got, want) {
		t.Errorf("Prefixes is %v, want %v", got, want)
	}
	for name, want := range map[string]bool{"GEMINI_CLI_HOME": true, "GOOGLE_GEMINI_BASE_URL": true, "QORY_X": true, "CLAUDE_X": false, "BUN_OPTIONS": false} {
		if got := agentenv.Widens(name, gemini); got != want {
			t.Errorf("Widens(%s, gemini) is %v, want %v", name, got, want)
		}
	}
	if agentenv.Widens("CLAUDE_X") || !agentenv.Widens("QORY_X") {
		t.Error("with no runtime, a runtime's prefix widens or a fixed one does not")
	}
}

// TestWidening is the names that widen, in their order, each once.
func TestWidening(t *testing.T) {
	got := agentenv.Widening([]string{"PATH", "QORY_X", "ENV", "HOME", "QORY_X", "LD_PRELOAD", "CLAUDE_X"}, claudeCode)
	if want := []string{"QORY_X", "ENV", "LD_PRELOAD", "CLAUDE_X"}; !reflect.DeepEqual(got, want) {
		t.Errorf("Widening is %v, want %v", got, want)
	}
	if got := agentenv.Widening([]string{"PATH"}); got != nil {
		t.Errorf("Widening is %v", got)
	}
}
