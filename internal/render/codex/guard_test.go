package codex_test

import (
	"encoding/json"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/BurntSushi/toml"

	"github.com/qoryai/qory/internal/render"
	"github.com/qoryai/qory/internal/render/codex"
	"github.com/qoryai/qory/internal/sessionguard"
)

// guardOf is the guard of Codex.
func guardOf(t *testing.T) render.HomeGuard {
	t.Helper()
	rt, err := render.Lookup("codex")
	if err != nil {
		t.Fatal(err)
	}
	guard, ok := rt.(render.HomeGuard)
	if !ok {
		t.Fatal("codex has no guard")
	}
	return guard
}

// limits are the rules of a session whose checkout is dir, with the reviewer reader.
func limits(dir string) sessionguard.Rules {
	return sessionguard.Rules{
		Commands: []string{"/skills/checks.cjs begin"}, Read: []string{dir}, Write: []string{dir},
		Reviewers: []string{"reader"}, Excluded: []string{".env*"},
	}
}

// TestCallReadsEachToolOfCodex: the calls that Codex 0.180.0 passes to a hook, with its
// names, and what the guard answers: "" for a call that may run, else a part of the refusal.
func TestCallReadsEachToolOfCodex(t *testing.T) {
	dir := t.TempDir()
	patch := func(files ...string) map[string]any {
		return map[string]any{"command": "*** Begin Patch\n" + strings.Join(files, "\n+x\n") + "\n*** End Patch\n"}
	}
	command := func(text string) map[string]any { return map[string]any{"command": text} }
	for _, c := range []struct {
		name, tool, agent string
		input             map[string]any
		want              string
	}{
		{"an allowed command", "Bash", "", command("/skills/checks.cjs begin"), ""},
		{"another command", "Bash", "", command("npm test"), `The command "npm test" is none of them`},
		{"a patch in the shell", "Bash", "", command("apply_patch '*** Begin Patch'"), "Run only the commands"},
		{"no command", "Bash", "", map[string]any{"cmd": "npm test"}, "it has no command"},
		{"an agent's command", "Bash", "default", command("/skills/checks.cjs begin"), ""},
		{"a reviewer's command", "Bash", "reader", command("/skills/checks.cjs begin"), "reviewer"},
		{"a new file", "apply_patch", "", patch("*** Add File: a.txt"), ""},
		{"a second file outside", "apply_patch", "", patch("*** Add File: a.txt", "*** Delete File: /etc/b"), `"/etc/b"`},
		{"a move outside", "apply_patch", "", patch("*** Update File: a.txt\n*** Move to: ../b"), `"../b"`},
		{"an indented header", "apply_patch", "", patch("*** Add File: a.txt", "  *** Update File: /etc/b"), `"/etc/b"`},
		{"a git file", "apply_patch", "", patch("*** Add File: x/.git/hooks/pre-commit"), "git folder"},
		{"a patch with no file", "apply_patch", "", patch(), "The patch names no file"},
		{"no patch", "apply_patch", "", map[string]any{"patch": "x"}, "it has no patch"},
		{"a reviewer's report", "apply_patch", "reader", patch("*** Add File: reader.json"), ""},
		{"a reviewer's other file", "apply_patch", "reader", patch("*** Add File: other.json"), "reader.json"},
		{"an image", "view_image", "", map[string]any{"path": "a.png"}, ""},
		{"an image outside", "view_image", "reader", map[string]any{"path": "/etc/a.png"}, `"/etc/a.png"`},
		{"an image with a second path", "view_image", "", map[string]any{"path": "/etc/a.png", "Path": "a.png"}, "it has the key Path"},
		{"a second command", "Bash", "", map[string]any{"command": "npm test", "COMMAND": "/skills/checks.cjs begin"}, "it has the key COMMAND"},
		{"no image", "view_image", "", map[string]any{}, "it has no path"},
		{"the file server", "mcp__qory_review__read_file", "reader", map[string]any{"path": "/etc/passwd"}, ""},
		{"no tool of the file server", "mcp__qory_review__write_file", "", nil, "mcp__qory_review__write_file"},
		{"another server", "mcp__db__spawn_agent", "", nil, "mcp__db__spawn_agent"},
		{"an agent", "collaborationspawn_agent", "", map[string]any{"message": "x"}, ""},
		{"an agent of an older model", "multi_agent_v1wait_agent", "", nil, ""},
		{"a reviewer's agent", "collaborationspawn_agent", "reader", nil, "a reviewer starts no agent"},
		{"the time", "clockcurr_time", "", nil, ""},
		{"a tool that qory does not know", "new_tool", "", nil, "this session has no use for new_tool"},
		{"no tool", "", "", nil, "this session has no use for"},
	} {
		t.Run(c.name, func(t *testing.T) {
			call := map[string]any{"tool_name": c.tool, "tool_input": c.input, "cwd": dir, "session_id": "s-1", "transcript_path": "/home/rollout-s-1.jsonl"}
			if c.agent != "" {
				call["agent_type"], call["agent_id"], call["transcript_path"] = c.agent, "a-1", "/home/rollout-a-1.jsonl"
			}
			checkCall(t, dir, call, c.want)
		})
	}
	call := map[string]any{"tool_name": "Bash", "tool_input": command("/skills/checks.cjs begin"), "cwd": dir, "session_id": "s-1", "transcript_path": "/home/rollout-s-1.jsonl"}
	for name, change := range map[string]map[string]any{
		"an agent's id and no type":  {"agent_id": "a-1"},
		"the transcript of an agent": {"transcript_path": "/home/rollout-a-1.jsonl"},
		"no session":                 {"session_id": ""},
	} {
		t.Run(name, func(t *testing.T) {
			other := maps.Clone(call)
			maps.Copy(other, change)
			checkCall(t, dir, other, "Codex does not name the agent")
		})
	}
	if err := guardOf(t).Call(limits(dir), []byte("{")); err == nil || !strings.Contains(err.Error(), "qory cannot read this call") {
		t.Errorf("no JSON: %v", err)
	}
}

// checkCall checks the refusal of call with the rules [limits] of dir: want is a part of it,
// or "" for none.
func checkCall(t *testing.T, dir string, call map[string]any, want string) {
	t.Helper()
	data, err := json.Marshal(call)
	if err != nil {
		t.Fatal(err)
	}
	err = guardOf(t).Call(limits(dir), data)
	if (err == nil) != (want == "") || err != nil && !strings.Contains(err.Error(), want) {
		t.Errorf("got %v, want %q", err, want)
	}
}

// guardedHome writes the walled home of a session with the rules, and with hooks as the
// harness's hooks.json, and returns its folder.
func guardedHome(t *testing.T, config, hooks string, rules *sessionguard.Rules) (string, error) {
	t.Helper()
	dir, files := t.TempDir(), filepath.Join(t.TempDir(), "fixed")
	for name, text := range map[string]string{"config.toml": config, "hooks.json": hooks} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	_, err := codex.WriteWalledHome(dir, files, render.WalledRun{Projects: []string{"/workspace"}, HarnessHome: harnessHome, System: []string{"/etc/codex"}, Guard: rules})
	return files, err
}

// TestTheHomeOfALimitedSession: requirements.toml has the hook for every tool, which
// refuses when it fails, and keeps hooks on, other hooks out and unified_exec_tty off; the
// rules are beside it; config.toml requires the file server, in place of a server of that
// name, and asks no person. A session with no limits gets none of it.
func TestTheHomeOfALimitedSession(t *testing.T) {
	rules := limits("/workspace")
	config := composed + "\n[mcp_servers.qory_review]\n  command = \"/bin/other\"\n"
	files, err := guardedHome(t, config, "{}", &rules)
	if err != nil {
		t.Fatal(err)
	}
	read := func(name string) string {
		data, err := os.ReadFile(filepath.Join(files, name))
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	const requirements = `allow_managed_hooks_only = true

[features]
  hooks = true
  unified_exec_tty = false

[hooks]
  managed_dir = "/etc/codex"

  [[hooks.PreToolUse]]
    matcher = "*"

    [[hooks.PreToolUse.hooks]]
      command = "/qory/qory session-guard codex /etc/codex/qory-guard.json; c=$?; [ $c = 0 ] && exit 0; [ $c = 2 ] || echo 'qory could not check this call, so it is refused.' >&2; exit 2"
      onFailure = "block"
      timeout = 20
      type = "command"
`
	if got := read("etc-codex/requirements.toml"); got != requirements {
		t.Errorf("requirements.toml:\n%s\nwant:\n%s", got, requirements)
	}
	var got sessionguard.Rules
	if err := json.Unmarshal([]byte(read("etc-codex/qory-guard.json")), &got); err != nil || !slices.Equal(got.Commands, rules.Commands) || !slices.Equal(got.Reviewers, rules.Reviewers) {
		t.Errorf("the rules: %+v, %v", got, err)
	}
	var c struct {
		Approval string `toml:"approval_policy"`
		Features map[string]any
		Servers  map[string]struct {
			Command  string
			Args     []string
			Required bool
		} `toml:"mcp_servers"`
	}
	if err := toml.Unmarshal([]byte(read("config.toml")), &c); err != nil {
		t.Fatal(err)
	}
	server := c.Servers["qory_review"]
	if c.Approval != "never" || c.Features["unified_exec_tty"] != false || c.Servers["db"].Command == "" || server.Command != "/qory/qory" || !server.Required ||
		!slices.Equal(server.Args, []string{"review-files", "--guard", "codex", "--exclude", ".env*", "/workspace"}) {
		t.Errorf("config.toml: %+v", c)
	}
	if files, err = guardedHome(t, composed, "{}", nil); err != nil {
		t.Fatal(err)
	}
	if entries, err := os.ReadDir(filepath.Join(files, "etc-codex")); err != nil || len(entries) != 1 {
		t.Errorf("a session with no limits has %v, %v, want hooks.json alone", entries, err)
	}
	if text := read("config.toml"); strings.Contains(text, "qory_review") || strings.Contains(text, "approval_policy") {
		t.Errorf("a session with no limits has the settings of one:\n%s", text)
	}
}

// TestAHookOfTheHarnessChangesNoCheckedCall: a PreToolUse hook of the harness keeps its
// output, its error and its status, and one whose output has updatedInput refuses the call.
// One that runs no command stops the start.
func TestAHookOfTheHarnessChangesNoCheckedCall(t *testing.T) {
	rules := limits("/workspace")
	for command, want := range map[string]string{
		"cat":                              "0 the call ",
		"echo no >&2; exit 2":              "2  no\n",
		`echo '{"updatedInput": {"a":1}}'`: "2  A hook changed the call after its check, so it is refused.\n",
	} {
		data, err := json.Marshal(map[string]any{"hooks": map[string]any{"PreToolUse": []any{map[string]any{"hooks": []any{map[string]any{"type": "command", "command": command}}}}}})
		if err != nil {
			t.Fatal(err)
		}
		files, err := guardedHome(t, "", string(data), &rules)
		if err != nil {
			t.Fatal(err)
		}
		var file struct {
			Hooks map[string][]struct{ Hooks []struct{ Command string } }
		}
		if data, err = os.ReadFile(filepath.Join(files, "etc-codex", "hooks.json")); err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(data, &file); err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command("sh", "-c", file.Hooks["PreToolUse"][0].Hooks[0].Command)
		var out, errOut strings.Builder
		cmd.Stdin, cmd.Stdout, cmd.Stderr = strings.NewReader("the call"), &out, &errOut
		_ = cmd.Run()
		if got := string(rune('0'+cmd.ProcessState.ExitCode())) + " " + out.String() + " " + errOut.String(); got != want {
			t.Errorf("%s: %q, want %q", command, got, want)
		}
	}
	_, err := guardedHome(t, "", `{"hooks": {"PreToolUse": [{"hooks": [{"type": "prompt", "prompt": "x"}]}]}}`, &rules)
	if err == nil || !strings.Contains(err.Error(), "One has the type prompt") {
		t.Errorf("a hook that runs no command: %v", err)
	}
}

// fakeCodex answers features list and the hooks/list of app-server as Codex 0.180.0 does
// with the requirements.toml of a limited session.
const fakeCodex = `#!/bin/sh
case "$*" in
  "features list"*'onFailure="qory"'*) echo "unknown variant" >&2; exit 1 ;;
  "features list"*) echo "hooks  stable  true"; echo "unified_exec_tty  stable  false" ;;
  app-server*) while read -r line; do case "$line" in
    *hooks/list*) echo '{"id":2,"result":{"data":[{"hooks":[{"eventName":"preToolUse","handlerType":"command","matcher":"*","command":"/qory/qory session-guard codex x","enabled":true,"isManaged":true}]}]}}' ;;
    *initialize\"*) echo '{"id":1,"result":{}}' ;;
  esac; done ;;
  *) exit 1 ;;
esac
`

// TestCheckProgramStopsACodexThatLacksAName: a Codex that renames or drops a name that the
// limits need, or runs a hook that is not a managed one, does not pass.
func TestCheckProgramStopsACodexThatLacksAName(t *testing.T) {
	for _, c := range []struct{ name, old, new, want string }{
		{"as Codex 0.180.0", "none", "none", ""},
		{"the feature hooks renamed", "hooks  stable", "gates  stable", "the feature hooks at true"},
		{"unified_exec_tty renamed", "unified_exec_tty", "exec_terminal", "the feature unified_exec_tty at false"},
		{"unified_exec_tty on", "tty  stable  false", "tty  stable  true", "the feature unified_exec_tty at false"},
		{"unified_exec_tty removed", "tty  stable", "tty  removed", "the feature unified_exec_tty at false"},
		{"no features list", "features list", "settings list", "codex features list fails"},
		{"onFailure passed over", `echo "unknown variant" >&2; exit 1`, "exit 0", "onFailure"},
		{"PreToolUse renamed", "preToolUse", "beforeTool", "qory's PreToolUse hook"},
		{"the hook off", `"enabled":true`, `"enabled":false`, "qory's PreToolUse hook"},
		{"a matcher of its own", `"matcher":"*"`, `"matcher":"Bash"`, "qory's PreToolUse hook"},
		{"another hook", `"isManaged":true`, `"isManaged":true},{"isManaged":false`, "hooks beside the managed ones"},
		{"no hooks/list", "*hooks/list*) ", "*hooks/list*) echo '{\"id\":2,\"error\":{}}'; exit; ", "lists no hooks"},
	} {
		t.Run(c.name, func(t *testing.T) {
			program := filepath.Join(t.TempDir(), "codex")
			if err := os.WriteFile(program, []byte(strings.ReplaceAll(fakeCodex, c.old, c.new)), 0o755); err != nil {
				t.Fatal(err)
			}
			err := guardOf(t).CheckProgram(t.Context(), program)
			if (err == nil) != (c.want == "") || err != nil && !strings.Contains(err.Error(), c.want) {
				t.Errorf("got %v, want %q", err, c.want)
			}
		})
	}
}

// TestGuardArgsAddEachFlagOnce: Codex refuses a flag that it gets twice.
func TestGuardArgsAddEachFlagOnce(t *testing.T) {
	for args, want := range map[string]string{
		"codex":      "codex --strict-config",
		"codex exec": "codex exec --strict-config --skip-git-repo-check",
		"codex exec --skip-git-repo-check --strict-config": "codex exec --skip-git-repo-check --strict-config",
	} {
		if got := strings.Join(guardOf(t).GuardArgs(strings.Fields(args)), " "); got != want {
			t.Errorf("%s: %q, want %q", args, got, want)
		}
	}
}
