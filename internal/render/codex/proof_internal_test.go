package codex

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// TestAnAgentThatEndsWhileItWaits: a Codex that ends before the session has the answer to the
// start of its agent did not finish the test run, and started no agent that qory had refused.
func TestAnAgentThatEndsWhileItWaits(t *testing.T) {
	p := &proof{dir: t.TempDir(), tries: []try{{name: "spawn_agent"}, {agent: true, name: "exec_command"}}}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	p.ServeHTTP(httptest.NewRecorder(), httptest.NewRequestWithContext(ctx, http.MethodPost, "/v1/responses", strings.NewReader("{}")))
	if p.fault != textUnfinished {
		t.Errorf("the fault is %q, want %q", p.fault, textUnfinished)
	}
}
