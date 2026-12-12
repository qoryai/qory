package claude_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/qoryai/qory/internal/render"
)

// variableGrep is the grep line of the agent that writes the checks with the variable of the
// home, as the rule contained it before qory typed the path out.
const variableGrep = "grep -r -n -I --exclude-from=$QORY_HARNESS_HOME/" + render.SecretFilesFolder + "/secret-files.txt -- "

// TestClaudeCodeDeniesTheHomeVariableNotTheReadBlock runs the claude on PATH in don't-ask
// mode and shows why Claude Code denies the grep line with $QORY_HARNESS_HOME: because of
// the variable, or because of permissions.blockReadsOutsideWorkingDirectories. Each run has
// qory's settings for the session that writes the locked checks, with
// blockReadsOutsideWorkingDirectories false or true, and also a rule that contains the grep
// with the variable as typed, so each grep has a rule. A fake model on the loopback returns
// one Bash call, the grep with the variable or the grep with the home's path typed out, and
// the test checks whether the grep ran. It needs no model key and no network. It is skipped
// without claude, with a claude that does not run in that environment, and with a Claude
// Code whose denial text has no "don't ask mode".
func TestClaudeCodeDeniesTheHomeVariableNotTheReadBlock(t *testing.T) {
	claudePath, err := exec.LookPath("claude")
	if err != nil {
		t.Skip("claude is not on PATH")
	}
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	harness, work, artifactsDir := filepath.Join(dir, "harness"), filepath.Join(dir, "work"), filepath.Join(dir, "artifacts")
	for file, text := range map[string]string{
		filepath.Join(harness, render.SecretFilesFolder, "secret-files.txt"): ".env\n",
		filepath.Join(work, "a.txt"):                                         "word\n",
		filepath.Join(artifactsDir, "points.json"):                           "{}\n",
	} {
		if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// The proxy is a closed port on the loopback, so a request to any host but the fake
	// model fails.
	closed, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	proxy := "http://" + closed.Addr().String()
	if err := closed.Close(); err != nil {
		t.Fatal(err)
	}
	tmp := filepath.Join(dir, "tmp")
	env := []string{
		"PATH=/usr/bin:/bin", "HOME=" + filepath.Join(dir, "home"), "TMPDIR=" + tmp, "CLAUDE_CODE_TMPDIR=" + tmp,
		"CLAUDE_CONFIG_DIR=" + filepath.Join(dir, "home", ".claude"), "QORY_HARNESS_HOME=" + harness,
		"CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1", "DISABLE_AUTOUPDATER=1",
		"HTTPS_PROXY=" + proxy, "HTTP_PROXY=" + proxy, "NO_PROXY=127.0.0.1",
	}
	if err := os.MkdirAll(tmp, 0o755); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	version := exec.CommandContext(ctx, claudePath, "--version")
	version.Env = env
	version.WaitDelay = 5 * time.Second
	// A wrapper on PATH, such as a terminal's shim, may not find Claude Code with this env.
	out, err := version.Output()
	if err != nil || !strings.Contains(string(out), "Claude Code") {
		t.Skipf("%s --version printed no Claude Code version in a fresh environment: %v", claudePath, err)
	}
	claudeVersion := strings.TrimSpace(string(out))
	places := render.CheckWriterPlaces{Home: harness, Artifacts: []string{artifactsDir}, Write: []string{work},
		Inputs: filepath.Join(dir, "in"), Workflow: "write-acceptance-checks"}
	commands := []struct{ name, command string }{
		{"with the variable", variableGrep + "word ."},
		{"with the path typed out", "grep -r -n -I --exclude-from=" + filepath.Join(harness, render.SecretFilesFolder, "secret-files.txt") + " -- word ."},
	}
	ran := map[string]bool{}
	for _, block := range []bool{false, true} {
		data, err := checkWriterGuard(t).CheckWriterSettings(map[string]any{
			"permissions": map[string]any{"blockReadsOutsideWorkingDirectories": block},
		}, "settings.json", places)
		if err != nil {
			t.Fatal(err)
		}
		var settings map[string]any
		if err := json.Unmarshal(data, &settings); err != nil {
			t.Fatal(err)
		}
		p := settings["permissions"].(map[string]any)
		p["allow"] = append(p["allow"].([]any), "Bash("+variableGrep+"*)")
		data, err = json.Marshal(settings)
		if err != nil {
			t.Fatal(err)
		}
		for i, c := range commands {
			key := fmt.Sprintf("%s, blockReadsOutsideWorkingDirectories %v", c.name, block)
			var result string
			ran[key], result = runsBash(t, claudePath, env, work, string(data), c.command)
			t.Logf("Claude Code %s, grep %s: ran %v", claudeVersion, key, ran[key])
			switch {
			case ran[key]:
			case i == 1:
				t.Errorf("Claude Code %s denied the grep %s: %s", claudeVersion, key, result)
			case !strings.Contains(result, "don't ask mode"):
				t.Skipf("Claude Code %s did not run the grep %s, and its result has no \"don't ask mode\"; "+
					"check the result and update this test: %s", claudeVersion, key, result)
			}
		}
	}
	free := ran["with the variable, blockReadsOutsideWorkingDirectories false"]
	blocked := ran["with the variable, blockReadsOutsideWorkingDirectories true"]
	switch {
	case !free && !blocked:
		t.Logf("Claude Code %s denies the grep because of the variable: it denies it with a rule that contains it, also with no read block.", claudeVersion)
	case free && !blocked:
		t.Errorf("Claude Code %s denies the grep with the variable only with the read block on.", claudeVersion)
	default:
		t.Errorf("Claude Code %s ran the grep with the variable (no read block: %v, read block: %v).", claudeVersion, free, blocked)
	}
}

// runsBash reports whether Claude Code, run with settings in dir and env, ran command, and
// the tool result that Claude Code sent: a fake model on the loopback returns command as
// its one Bash call, then ends the turn. The command ran when the grep's output,
// a.txt:1:word, is in the tool result.
func runsBash(t *testing.T, claudePath string, env []string, dir, settings, command string) (bool, string) {
	t.Helper()
	var mu sync.Mutex
	var results []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/messages" {
			http.NotFound(w, r)
			return
		}
		body, err := io.ReadAll(r.Body)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		var req struct {
			Stream   bool `json:"stream"`
			Messages []struct {
				Content json.RawMessage `json:"content"`
			} `json:"messages"`
			Tools []struct {
				Name string `json:"name"`
			} `json:"tools"`
		}
		if err := json.Unmarshal(body, &req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		answered, bash := false, false
		for _, m := range req.Messages {
			var blocks []struct {
				Type    string          `json:"type"`
				Content json.RawMessage `json:"content"`
			}
			if json.Unmarshal(m.Content, &blocks) != nil {
				continue
			}
			for _, b := range blocks {
				if b.Type == "tool_result" {
					answered = true
					mu.Lock()
					results = append(results, string(b.Content))
					mu.Unlock()
				}
			}
		}
		for _, tool := range req.Tools {
			bash = bash || tool.Name == "Bash"
		}
		writeMessage(w, req.Stream, bash && !answered, command)
	}))
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	run := exec.CommandContext(ctx, claudePath, "-p", "Search the files.", "--output-format", "json",
		"--model", "claude-sonnet-4-5", "--settings", settings)
	run.Dir = dir
	run.WaitDelay = 5 * time.Second
	run.Env = append(append([]string{}, env...), "ANTHROPIC_BASE_URL="+server.URL, "ANTHROPIC_API_KEY=not-a-key")
	if out, err := run.CombinedOutput(); err != nil {
		t.Fatalf("claude: %v\n%s", err, out)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(results) == 0 {
		t.Fatalf("Claude Code sent no result of %q", command)
	}
	result := strings.Join(results, "\n")
	return strings.Contains(result, "a.txt:1:word"), result
}

// writeMessage writes the fake model's answer: with tool, one Bash call of command, and
// otherwise the end of the turn; as events when stream is set, and as one message
// otherwise.
func writeMessage(w http.ResponseWriter, stream, tool bool, command string) {
	input, _ := json.Marshal(map[string]string{"command": command})
	block, stop := `{"type":"text","text":"Done."}`, "end_turn"
	if tool {
		block, stop = `{"type":"tool_use","id":"toolu_01","name":"Bash","input":`+string(input)+`}`, "tool_use"
	}
	const start = `{"id":"msg_01","type":"message","role":"assistant","model":"claude-sonnet-4-5","content":%s,` +
		`"stop_reason":%s,"stop_sequence":null,"usage":{"input_tokens":1,"output_tokens":1}}`
	if !stream {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, start, "["+block+"]", `"`+stop+`"`)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	event := func(name, data string) { fmt.Fprintf(w, "event: %s\ndata: %s\n\n", name, data) }
	event("message_start", `{"type":"message_start","message":`+fmt.Sprintf(start, "[]", "null")+`}`)
	if tool {
		partial, _ := json.Marshal(string(input))
		event("content_block_start", `{"type":"content_block_start","index":0,"content_block":{"type":"tool_use","id":"toolu_01","name":"Bash","input":{}}}`)
		event("content_block_delta", `{"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":`+string(partial)+`}}`)
	} else {
		event("content_block_start", `{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`)
		event("content_block_delta", `{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"Done."}}`)
	}
	event("content_block_stop", `{"type":"content_block_stop","index":0}`)
	event("message_delta", `{"type":"message_delta","delta":{"stop_reason":"`+stop+`","stop_sequence":null},"usage":{"output_tokens":1}}`)
	event("message_stop", `{"type":"message_stop"}`)
}
