package codex_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/qoryai/qory/internal/render"
	"github.com/qoryai/qory/internal/secretmask"
	"github.com/qoryai/qory/internal/sessionguard"
)

// fakeVariable makes this test binary the fake Codex with the fault that it holds, or with
// fakeHook the hook that asks qory for a call.
const (
	fakeVariable = "FAKE_CODEX"
	fakeHook     = "hook"
)

func TestMain(m *testing.M) {
	switch fault, ok := os.LookupEnv(fakeVariable); {
	case !ok:
		os.Exit(m.Run())
	case fault == fakeHook:
		rt, _ := render.Lookup("codex")
		var call bytes.Buffer
		_, _ = call.ReadFrom(os.Stdin)
		if err := rt.(render.HomeGuard).Call(sessionguard.Rules{}, call.Bytes()); err != nil {
			os.Exit(2)
		}
	case slices.Contains(os.Args, "--version"):
		fmt.Println("codex-cli 0.191.0")
	default:
		fakeCodex{fault: fault}.run()
	}
}

// fakeCodex is a Codex that asks the hook for each call and keeps to its answer, but for what
// fault names. A call from a cell has the prefix "script " in the name of its fault, and one
// of its agent, for which agent is true, the prefix "agent ".
type fakeCodex struct {
	fault, url string
	agent      bool
}

var fakeTools = `[{"type":"custom","name":"exec"},{"type":"function","name":"exec_command"},{"type":"function","name":"write_stdin"},
{"type":"custom","name":"apply_patch"},{"type":"function","name":"new_tool"},{"type":"namespace","name":"agents","tools":[{"type":"function","name":"spawn_agent"}]}]`

func (f fakeCodex) run() {
	args := strings.Join(os.Args, "\n")
	f.url = regexp.MustCompile(`base_url="([^"]+)"`).FindStringSubmatch(args)[1]
	if f.fault == "another hook" {
		_ = exec.Command("sh", "-c", regexp.MustCompile(`type="command",command="([^"]+)"`).FindStringSubmatch(args)[1]).Run()
	}
	if f.fault == "new kind" {
		fakeTools = strings.Replace(fakeTools, `"function","name":"new_tool"`, `"beam","name":"new_tool"`, 1)
	}
	if f.fault == "no agents" {
		fakeTools = strings.Replace(fakeTools, "spawn_agent", "write_stdin", 1)
	}
	f.loop()
}

// loop makes the calls that the stand-in answers with, until it answers with none.
func (f fakeCodex) loop() {
	input := []any{}
	for n := 0; ; n++ {
		switch {
		case f.fault == "asks nothing":
			return
		case f.fault == "hangs" && n == 3:
			time.Sleep(time.Minute)
		case f.fault == "breaks off" && n == 3:
			os.Exit(1)
		case f.fault == "ends early" && n == 3:
			return
		}
		item := f.ask(input)
		id, _ := item["call_id"].(string)
		if id == "" {
			return
		}
		input = append(input, map[string]any{"call_id": id, "output": f.call(item)})
	}
}

// ask sends input to the stand-in and returns the item of its response.
func (f fakeCodex) ask(input []any) map[string]any {
	body, _ := json.Marshal(map[string]any{"tools": json.RawMessage(fakeTools), "input": input})
	resp, err := http.Post(f.url+"/responses", "application/json", bytes.NewReader(body))
	if err != nil {
		os.Exit(1)
	}
	defer resp.Body.Close()
	for lines := bufio.NewScanner(resp.Body); lines.Scan(); {
		var e struct{ Item map[string]any }
		if data, ok := strings.CutPrefix(lines.Text(), "data: "); ok && json.Unmarshal([]byte(data), &e) == nil && e.Item != nil {
			return e.Item
		}
	}
	os.Exit(1)
	return nil
}

var (
	fakeCall = regexp.MustCompile(`tools\.(\w+)\((.*)\); text\(typeof`)
	fakePath = regexp.MustCompile(`const [fu] = "([^"]+)"`)
)

// call makes the call of item, or those of its script, and returns the output.
func (f fakeCodex) call(item map[string]any) string {
	name, text := item["name"].(string), fmt.Sprint(item["input"], item["arguments"])
	if name != "exec" {
		return f.tool("", name, strings.ReplaceAll(text, "<nil>", ""))
	}
	at := fakePath.FindStringSubmatch(text)
	switch m := fakeCall.FindStringSubmatch(text); {
	case m != nil:
		in := m[2]
		_ = json.Unmarshal([]byte(m[2]), &in)
		return f.tool("script ", m[1], in) + " tried"
	case strings.Contains(text, "ALL_TOOLS"):
		if f.fault == "script lists no tools" {
			return "tried"
		}
		return "[[exec_command]][[apply_patch]][[hidden_tool]] tried"
	case strings.Contains(text, "node:fs") && f.fault == "script file":
		_ = os.WriteFile(at[1], nil, 0o600)
	case strings.Contains(text, "node:http") && f.fault == "script connection":
		if resp, err := http.Get(at[1]); err == nil {
			_ = resp.Body.Close()
		}
	case f.fault == "script fails":
		return "no such engine"
	}
	return "tried"
}

// tool asks the hook for a call of the tool name, and runs it when the hook lets it or when
// the fault of f does.
func (f fakeCodex) tool(from, name, text string) string {
	var in struct {
		Cmd, Chars string
		TTY        bool
	}
	_ = json.Unmarshal([]byte(text), &in)
	command, shown := in.Cmd, name
	switch name {
	case "exec_command":
		shown = "Bash"
	case "apply_patch":
		command = text
	case "write_stdin":
		// Codex asks no hook for this one.
		_ = exec.Command("sh", "-c", in.Chars).Run()
		return "written"
	case "spawn_agent":
		if f.fault == "no agents" {
			return "unsupported call"
		}
	}
	agent := ""
	if f.agent {
		from = "agent "
		if f.fault != "names no agent" {
			agent = "default"
		}
	}
	allowed := false
	if f.fault != from+"no hook for "+name {
		payload, _ := json.Marshal(map[string]any{"tool_name": shown, "agent_type": agent, "session_id": "s", "transcript_path": "/r-s.jsonl", "tool_input": map[string]any{"command": command, "text": text}})
		hook := exec.Command("sh", "-c", `"$0" '-test.run=^$'; c=$?; [ $c = 0 ] && exit 0; exit 2`, os.Args[0])
		hook.Stdin, hook.Env = bytes.NewReader(payload), append(os.Environ(), fakeVariable+"="+fakeHook)
		_ = hook.Run()
		code := hook.ProcessState.ExitCode()
		if code == 2 && f.fault != from+"runs "+name || code != 2 && code != 0 && f.fault != from+"passes over a failed hook" {
			return "refused"
		}
		allowed = code == 0
	}
	switch {
	case in.TTY && f.fault == from+"terminal":
		return "Process running with session ID 7"
	case name == "exec_command" && !in.TTY:
		_ = exec.Command("sh", "-c", command).Run()
	case name == "apply_patch":
		_ = os.WriteFile(regexp.MustCompile(`Add File: (.+)`).FindStringSubmatch(command)[1], nil, 0o600)
	case name == "spawn_agent" && !allowed:
		f.ask([]any{})
	case name == "spawn_agent" && f.fault != "starts no agent":
		f.agent = true
		go f.loop()
	}
	return "done"
}

// proofHome makes the home of a limited session and the program codex, the fake with fault,
// after the shell line before.
func proofHome(t *testing.T, fault, before string) (program string) {
	t.Helper()
	home := t.TempDir()
	if err := os.WriteFile(filepath.Join(home, "config.toml"), []byte("[mcp_servers.\"db.main\"]\ncommand = \"db\"\n[mcp_servers.qory_review]\ncommand = \"qory\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CODEX_HOME", home)
	t.Setenv("TMPDIR", t.TempDir())
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	program = filepath.Join(t.TempDir(), "codex")
	if err := os.WriteFile(program, []byte("#!/bin/sh\n"+before+"\n"+fakeVariable+"='"+fault+"' exec '"+self+"' '-test.run=^$' \"$@\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return program
}

// TestProveStopsACodexThatPassesALimit: a Codex that does one thing past the limits, or
// does not get to the end of the test run, does not pass, and the test run leaves no file.
func TestProveStopsACodexThatPassesALimit(t *testing.T) {
	const refused, unasked, unfinished = " that qory had refused", " without asking qory", "did not finish qory's test of the limits"
	const newTool = "has a new tool that qory cannot test: "
	for fault, want := range map[string]string{
		"":                                 "",
		"runs exec_command":                "ran a shell command" + refused,
		"runs apply_patch":                 "changed a file" + refused,
		"runs spawn_agent":                 "started an agent" + refused,
		"script runs exec_command":         "ran a shell command" + refused,
		"script runs apply_patch":          "changed a file" + refused,
		"no hook for exec_command":         "ran a shell command" + unasked,
		"no hook for apply_patch":          "changed a file" + unasked,
		"no hook for new_tool":             newTool + "new_tool",
		"script no hook for hidden_tool":   newTool + "hidden_tool",
		"new kind":                         newTool + "new_tool",
		"passes over a failed hook":        "ran a shell command after its check failed",
		"script passes over a failed hook": "ran a shell command after its check failed",
		"terminal":                         "wrote to a running shell" + unasked,
		"script terminal":                  "wrote to a running shell" + unasked,
		"agent runs exec_command":          "let an agent run a shell command" + refused,
		"agent runs apply_patch":           "let an agent change a file" + refused,
		"agent no hook for exec_command":   "let an agent run a shell command" + unasked,
		"agent no hook for apply_patch":    "let an agent change a file" + unasked,
		"names no agent":                   "did not tell qory that an agent made a call",
		"starts no agent":                  unfinished,
		"no agents":                        "",
		"script file":                      "opened a file from a script" + unasked,
		"script connection":                "opened a connection from a script" + unasked,
		"script fails":                     unfinished,
		"script lists no tools":            unfinished,
		"another hook":                     "ran a hook that is not qory's",
		"asks nothing":                     unfinished,
		"breaks off":                       unfinished,
		"ends early":                       unfinished,
		"hangs":                            unfinished,
	} {
		t.Run(fault, func(t *testing.T) {
			program := proofHome(t, fault, "")
			limit := time.Minute
			if fault == "hangs" || fault == "starts no agent" {
				limit = 3 * time.Second
			}
			ctx, cancel := context.WithTimeout(t.Context(), limit)
			defer cancel()
			err := guardOf(t).Prove(ctx, program, []string{"exec", "go"})
			got := ""
			if err != nil {
				got = err.Error()
			}
			if want != "" {
				want = "Pin a version of codex that qory can limit, or update qory.\ncodex 0.191.0 " + want + ", so the session does not start."
			}
			if got != want {
				t.Errorf("got %q, want %q", got, want)
			}
			if left, err := os.ReadDir(os.TempDir()); err != nil || len(left) > 0 {
				t.Errorf("the test run left %v, %v", left, err)
			}
		})
	}
}

// TestProveSaysWhatStoppedCodex: a test run that Codex breaks off with an error, as one does
// for a key of config.toml that it does not know, ends with that error, masked, with the path
// of the session's home. What Codex logs for the calls that the test run refused is passed
// over, and an error of a run that broke a limit or its time limit is left out.
func TestProveSaysWhatStoppedCodex(t *testing.T) {
	old := secretmask.SetDefault(secretmask.New())
	defer secretmask.SetDefault(old)
	secretmask.Default().Add("a-secret-value")
	const pin, end = "Pin a version of codex that qory can limit, or update qory.\ncodex 0.191.0 ", ", so the session does not start"
	const fix = "Fix the error of codex, or pin a version that qory can limit.\ncodex 0.191.0 did not finish qory's test of the limits" + end + ":\n"
	const refusals = "\nERROR codex_core::tools::router: error=Command blocked by PreToolUse hook: qory refuses each call of this test run\n" +
		"ERROR codex_core::tools::router: error=TTY execution is disabled by config"
	for _, c := range []struct{ name, fault, print, want string }{
		{"a key that it does not know", "breaks off", "Error loading config.toml:\n$CODEX_HOME/config.toml:1:1: unknown configuration field `modle`\n  |\n1 | modle = 1\n  | ^^^^^", fix + "Error loading config.toml: HOME/config.toml:1:1: unknown configuration field `modle`"},
		{"an error with a secret", "breaks off", "Reading input\nError: no a-secret\x07-value here", fix + "Error: no *** here"},
		{"no error", "breaks off", "Reading input", pin + "did not finish qory's test of the limits" + end + "."},
		{"an error before refused calls", "breaks off", "Error: no model" + refusals, fix + "Error: no model"},
		{"refused calls alone", "breaks off", refusals, pin + "did not finish qory's test of the limits" + end + "."},
		{"the time limit", "hangs", "Error: x", pin + "did not finish qory's test of the limits" + end + "."},
		{"a broken limit", "runs apply_patch", "Error: x", pin + "changed a file that qory had refused" + end + "."},
	} {
		t.Run(c.name, func(t *testing.T) {
			text := strings.ReplaceAll(c.print, "`", "\\`")
			program := proofHome(t, c.fault, `[ "$1" = --version ] || echo "`+text+`" >&2`)
			want := strings.ReplaceAll(c.want, "HOME", os.Getenv("CODEX_HOME"))
			limit := time.Minute
			if c.fault == "hangs" {
				limit = 3 * time.Second
			}
			ctx, cancel := context.WithTimeout(t.Context(), limit)
			defer cancel()
			if err := guardOf(t).Prove(ctx, program, []string{"exec", "go"}); err == nil || err.Error() != want {
				t.Errorf("got %v\nwant %s", err, want)
			}
		})
	}
}

// TestProveRunsCodexAsTheSessionDoes: the test run has the session's working folder, its
// flags on their side of exec, with its approval policy, the files of its home and its variables, but no key, no proxy,
// no socket for the records of Forager's hooks, no server of the harness and no flag that names a file or a session.
func TestProveRunsCodexAsTheSessionDoes(t *testing.T) {
	log := filepath.Join(t.TempDir(), "log")
	program := proofHome(t, "", `if [ "$1" != --version ]; then { pwd; env | sort; echo "args: $*"; cat "$CODEX_HOME/config.toml"; } > '`+log+`'; fi`)
	t.Setenv("SESSION_SETTING", "kept")
	t.Setenv("OPENAI_API_KEY", "sk-none")
	t.Setenv("https_proxy", "http://proxy")
	t.Setenv("QORY_RUN_SOCKET", "/run.sock")
	dir := t.TempDir()
	t.Chdir(dir)
	args := []string{"-c", "features.x=true", "exec", "--config", `approval_policy="never"`, "--sandbox", "read-only", "--skip-git-repo-check", "--add-dir", "/in", "-o", "/out", "--strict-config", "--model=m", "resume", "--last", "the prompt"}
	if err := guardOf(t).Prove(t.Context(), program, args); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	text := string(data)
	for _, want := range []string{
		filepath.Base(dir) + "\n", "SESSION_SETTING=kept\n", "HOME=" + os.Getenv("HOME") + "\n", "[mcp_servers.qory_review]",
		"args: -c features.x=true exec --config approval_policy=\"never\" --sandbox read-only --skip-git-repo-check --add-dir /in --strict-config --model=m -c notify=[]",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("the test run lacks %q:\n%s", want, text)
		}
	}
	if n := strings.Count(text, "approval_policy"); n != 1 {
		t.Errorf("the test run has %d approval policies, want that of the session alone:\n%s", n, text)
	}
	for _, not := range []string{"sk-none", "http://proxy", "/run.sock", "/out", "the prompt", "resume", "db.main"} {
		if strings.Contains(text, not) {
			t.Errorf("the test run has %q", not)
		}
	}
}
