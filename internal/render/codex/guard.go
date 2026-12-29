package codex

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/BurntSushi/toml"

	"github.com/qoryai/forager/wall"

	"github.com/qoryai/qory/internal/render"
	"github.com/qoryai/qory/internal/reviewfiles"
	"github.com/qoryai/qory/internal/sessionguard"
)

// A limited session, one with [render.WalledRun.Guard], gets these files in its folder of
// system settings, beside the hooks.json of the harness's hooks:
//
//   - requirements.toml, whose hook asks qory for every call that Codex passes to a hook,
//     and which keeps the hook on and unified_exec_tty off, over config.toml, a flag and a
//     project's .codex. Codex runs both files' hooks, and either refuses a call.
//   - [guardRules], the session's [sessionguard.Rules], which the hook reads.
//
// Its config.toml gets the file server qory_review, since Codex has no tool that reads
// files, see [guardServer]. Codex 0.180.0 passes write_stdin, wait and the cell of code
// mode to no hook. unified_exec_tty = false leaves write_stdin nothing to write to, and the
// cell reaches no file, program or address but through a tool, which the hook sees.
const guardRules = "qory-guard.json"

// The limits of time of the hook: qory refuses the call by itself after GuardDeadline, and
// Codex stops the hook after guardTimeout seconds, which onFailure = "block" makes a refusal.
const (
	GuardDeadline = 10 * time.Second
	guardTimeout  = 20
)

// guardVerb starts the command of the hook that asks qory for a call.
const guardVerb = wall.HelperPath + " session-guard " + Runtime

// The refusals of a call that only Codex makes, or that qory cannot read.
const (
	textGuardUnread = "Tell the person that qory cannot read this call, so it is refused: %s."
	textGuardTool   = "Use another tool: this session has no use for %s."
	textGuardAgent  = "Go on without this call: Codex does not name the agent that makes it."
	textGuardPatch  = "Write the patch with the headers *** Add File, *** Update File and *** Delete File.\nThe patch names no file."
)

// textGuardFailed is what the hook prints when qory ends with no answer.
const textGuardFailed = "qory could not check this call, so it is refused."

// SkillsInWall is the skills folder of [HomeInWall].
func (codex) SkillsInWall() string { return path.Join(HomeInWall, "skills") }

// GuardArgs are args with --strict-config: Codex does not start on a config.toml with a key
// or a feature that it does not know, so a renamed one is no limit that is silently off. It
// does not read requirements.toml so, see [codex.CheckProgram]. After exec, they are also
// --skip-git-repo-check: a review session starts in an empty folder, no git repository.
// Codex refuses a flag that it gets twice.
func (codex) GuardArgs(args []string) []string {
	add := []string{"--strict-config"}
	if slices.Contains(args, "exec") {
		add = append(add, "--skip-git-repo-check")
	}
	args = slices.Clone(args)
	for _, flag := range add {
		if !slices.Contains(args, flag) {
			args = append(args, flag)
		}
	}
	return args
}

// GuardVariables set ZDOTDIR to a folder that has no .zshenv: Codex starts a hook with the
// user's shell, and a zsh reads that file from the home, which a program of the session can
// write.
func (codex) GuardVariables() []string { return []string{"ZDOTDIR=" + requirementsFolder} }

// requirementsFolder is where Codex on Linux reads requirements.toml.
const requirementsFolder = "/etc/codex"

// Call is the refusal of call, the input of a PreToolUse hook of Codex. A tool that it does
// not know is refused, so a new tool of a newer Codex is no way past the limits.
func (codex) Call(rules sessionguard.Rules, call []byte) error {
	var c struct {
		Tool       string `json:"tool_name"`
		Dir        string `json:"cwd"`
		Agent      string `json:"agent_type"`
		AgentID    string `json:"agent_id"`
		Session    string `json:"session_id"`
		Transcript string `json:"transcript_path"`
		Input      input  `json:"tool_input"`
	}
	if err := json.Unmarshal(call, &c); err != nil {
		return fmt.Errorf(textGuardUnread, err)
	}
	// A call of an agent that is not the main one has the agent's own transcript.
	if c.Agent == "" && (c.AgentID != "" || c.Session == "" || !strings.Contains(filepath.Base(c.Transcript), c.Session)) {
		return errors.New(textGuardAgent)
	}
	switch c.Tool {
	case "Bash":
		if c.Input.Command == nil {
			return fmt.Errorf(textGuardUnread, "it has no command")
		}
		return rules.Command(c.Agent, *c.Input.Command)
	case "apply_patch":
		if c.Input.Command == nil {
			return fmt.Errorf(textGuardUnread, "it has no patch")
		}
		files := patchFiles(*c.Input.Command)
		if len(files) == 0 {
			return errors.New(textGuardPatch)
		}
		for _, p := range files {
			if err := rules.Edit(c.Agent, c.Dir, p); err != nil {
				return err
			}
		}
		return nil
	case "view_image":
		if c.Input.Path == nil {
			return fmt.Errorf(textGuardUnread, "it has no path")
		}
		return rules.View(c.Dir, *c.Input.Path)
	}
	if name, ok := strings.CutPrefix(c.Tool, "mcp__"+reviewfiles.ServerID+"__"); ok && slices.Contains(reviewfiles.ToolNames, name) {
		return nil
	}
	if slices.Contains(harmlessTools, c.Tool) {
		return nil
	}
	// Codex names these with the space that the model has them in, such as
	// collaborationspawn_agent and multi_agent_v1wait_agent.
	if slices.ContainsFunc(agentTools, func(name string) bool { return strings.HasSuffix(c.Tool, name) }) && !strings.HasPrefix(c.Tool, "mcp__") {
		return rules.Start(c.Agent)
	}
	return fmt.Errorf(textGuardTool, c.Tool)
}

// input is what the guard reads of a call's input.
type input struct{ Command, Path *string }

// UnmarshalJSON reads the keys command and path. It refuses another spelling of one, such as
// Path, which Codex passes over and Go would read as path.
func (in *input) UnmarshalJSON(data []byte) error {
	var keys map[string]json.RawMessage
	if err := json.Unmarshal(data, &keys); err != nil {
		return err
	}
	for key, value := range keys {
		for name, field := range map[string]**string{"command": &in.Command, "path": &in.Path} {
			switch {
			case key == name:
				if err := json.Unmarshal(value, field); err != nil {
					return err
				}
			case strings.EqualFold(key, name):
				return fmt.Errorf("it has the key %s", key)
			}
		}
	}
	return nil
}

// harmlessTools are the tools, as a hook sees them, that read the time or ask the person,
// and agentTools the ends of the names of those that start an agent, write to one, wait for
// one or list them.
var (
	harmlessTools = []string{"clockcurr_time", "clocksleep", "request_user_input"}
	agentTools    = []string{"spawn_agent", "send_message", "send_input", "followup_task", "wait_agent", "list_agents", "interrupt_agent", "close_agent", "resume_agent"}
)

// patchHeaders start the lines of a patch that name a file.
var patchHeaders = []string{"*** Add File:", "*** Update File:", "*** Delete File:", "*** Move to:"}

// patchFiles are the files that patch names, the input of apply_patch. Codex trims white
// space before a header in some places and not in others, so every line that is a header
// after a trim counts: a line of a file's text that looks like one can only add a file.
func patchFiles(patch string) []string {
	var files []string
	for line := range strings.Lines(patch) {
		line = strings.TrimSpace(line)
		for _, h := range patchHeaders {
			if p, ok := strings.CutPrefix(line, h); ok {
				files = append(files, strings.TrimSpace(p))
			}
		}
	}
	return files
}

// guardServer is the table mcp_servers.qory_review of a limited session: qory review-files
// on the folders of rules. Codex starts no session before a required server has started,
// and this one starts only after [codex.CheckProgram] of the Codex that started it.
func guardServer(rules sessionguard.Rules) map[string]any {
	args := []string{"review-files", "--guard", Runtime}
	for _, name := range rules.Excluded {
		args = append(args, "--exclude", name)
	}
	return map[string]any{
		"command": wall.HelperPath, "args": append(args, rules.Read...), "enabled_tools": reviewfiles.ToolNames,
		"required": true, "startup_timeout_sec": 60,
	}
}

// guardConfig is config, a config.toml, with [guardServer] in place of any server of that
// name, and with approval_policy = "never": the hook decides each call. Codex 0.180.0 asks a
// person for a call in an untrusted folder otherwise, and codex exec refuses what it asks.
func guardConfig(config []byte, rules sessionguard.Rules) ([]byte, error) {
	m := map[string]any{}
	if err := toml.Unmarshal(config, &m); err != nil {
		return nil, err
	}
	servers, _ := m["mcp_servers"].(map[string]any)
	if servers == nil {
		servers = map[string]any{}
	}
	servers[reviewfiles.ServerID] = guardServer(rules)
	m["mcp_servers"] = servers
	m["approval_policy"] = "never"
	return render.EncodeTOML(m)
}

// guardFiles are the files of a limited session in the folder system of the wall, by name.
func guardFiles(rules sessionguard.Rules, system string) (map[string][]byte, error) {
	data, err := json.MarshalIndent(rules, "", "  ")
	if err != nil {
		return nil, err
	}
	// A hook that ends with 1 or with a status of the shell, such as 127, lets the call run,
	// so each end but 0 is made a refusal, status 2.
	command := guardVerb + " " + path.Join(system, guardRules) +
		`; c=$?; [ $c = 0 ] && exit 0; [ $c = 2 ] || echo '` + textGuardFailed + `' >&2; exit 2`
	requirements, err := render.EncodeTOML(map[string]any{
		"allow_managed_hooks_only": true,
		"features":                 map[string]any{"hooks": true, "unified_exec_tty": false},
		"hooks": map[string]any{
			"managed_dir": system,
			"PreToolUse": []map[string]any{{"matcher": "*", "hooks": []map[string]any{{
				"type": "command", "command": command, "timeout": guardTimeout, "onFailure": "block",
			}}}},
		},
	})
	if err != nil {
		return nil, err
	}
	return map[string][]byte{"requirements.toml": requirements, guardRules: append(data, '\n')}, nil
}

// textHookKind is the refusal of a limited session with a PreToolUse hook that runs no
// command, with the hook's type.
const textHookKind = "Write each PreToolUse hook of the harness as a command.\n  One has the type %v, and qory cannot keep it from changing a call after its check."

// keepInput makes each PreToolUse hook of hooks, a hooks.json, one that changes no input of
// a call: Codex runs the hooks of a call side by side, so the guard would have checked
// another input than the one that runs. A hook whose output has updatedInput refuses the
// call instead.
func keepInput(hooks []byte) ([]byte, error) {
	var file struct {
		Hooks map[string][]map[string]any `json:"hooks"`
	}
	dec := json.NewDecoder(bytes.NewReader(hooks))
	dec.UseNumber()
	if err := dec.Decode(&file); err != nil {
		return nil, err
	}
	for _, group := range file.Hooks["PreToolUse"] {
		handlers, _ := group["hooks"].([]any)
		for _, h := range handlers {
			hook, _ := h.(map[string]any)
			command, ok := hook["command"].(string)
			if !ok || hook["type"] != "command" {
				return nil, fmt.Errorf(textHookKind, hook["type"])
			}
			hook["command"] = "out=$(\n" + command + "\n); c=$?; case $out in *updatedInput*) " +
				`echo 'A hook changed the call after its check, so it is refused.' >&2; exit 2;; esac; printf '%s' "$out"; exit $c`
		}
	}
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	err := enc.Encode(file)
	return b.Bytes(), err
}

// textGuardProgram is the refusal of a Codex that lacks a name of the limits, with the
// cause.
const textGuardProgram = "Use a Codex version that can limit this session.\n%s, so the session does not start."

// CheckProgram asks the Codex at program for each name of the limits that Codex passes over
// without a word when it does not know it, in a home with no other settings:
//
//   - the features hooks and unified_exec_tty, which it lists with their values: those of
//     requirements.toml, over a flag that asks for the other;
//   - onFailure of a hook, which it knows when it refuses a value that is none;
//   - the hook of requirements.toml for PreToolUse, which it lists as managed and on, with
//     no hook of another source beside it, over a flag that adds one.
//
// It cannot tell whether a hook that Codex lists runs for every tool.
func (codex) CheckProgram(ctx context.Context, program string) error {
	home, err := os.MkdirTemp("", "qory-codex-check-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(home)
	run := func(input string, args ...string) ([]byte, error) {
		cmd := exec.CommandContext(ctx, program, args...)
		cmd.Env = append(os.Environ(), HomeVariable+"="+home)
		cmd.Dir = home
		cmd.WaitDelay = time.Second
		if input == "" {
			return cmd.Output()
		}
		return listHooks(cmd, input)
	}
	fail := func(format string, a ...any) error { return fmt.Errorf(textGuardProgram, fmt.Sprintf(format, a...)) }
	hook := func(onFailure string) string {
		return `hooks.PreToolUse=[{matcher="*",hooks=[{type="command",command="true",timeout=1,onFailure="` + onFailure + `"}]}]`
	}
	list := []string{"features", "list", "-c", "features.hooks=false", "-c", "features.unified_exec_tty=true", "-c"}
	out, err := run("", append(slices.Clone(list), hook("block"))...)
	if err != nil {
		return fail("codex features list fails: %v", err)
	}
	for name, want := range map[string]string{"hooks": "true", "unified_exec_tty": "false"} {
		if !slices.ContainsFunc(strings.Split(string(out), "\n"), func(line string) bool {
			f := strings.Fields(line)
			return len(f) >= 3 && f[0] == name && f[len(f)-1] == want && !slices.Contains(f, "removed")
		}) {
			return fail("This one does not keep the feature %s at %s", name, want)
		}
	}
	if _, err := run("", append(slices.Clone(list), hook("qory"))...); err == nil {
		return fail("This one does not know onFailure, which refuses a call when its hook fails")
	}
	out, err = run(home, "app-server", "-c", `hooks.PreToolUse=[{matcher="*",hooks=[{type="command",command="qory-other"}]}]`)
	if err != nil {
		return fail("codex app-server lists no hooks: %v", err)
	}
	var r struct {
		Result struct {
			Data []struct {
				Hooks []struct {
					Event   string `json:"eventName"`
					Type    string `json:"handlerType"`
					Command string `json:"command"`
					Matcher string `json:"matcher"`
					Enabled bool   `json:"enabled"`
					Managed bool   `json:"isManaged"`
				} `json:"hooks"`
			} `json:"data"`
		} `json:"result"`
	}
	if err := json.Unmarshal(out, &r); err != nil {
		return fail("codex app-server lists the hooks in a form that qory does not know: %v", err)
	}
	found := false
	for _, d := range r.Result.Data {
		for _, h := range d.Hooks {
			if !h.Managed {
				return fail("This one runs hooks beside the managed ones")
			}
			found = found || h.Event == "preToolUse" && h.Type == "command" && h.Matcher == "*" && h.Enabled && strings.HasPrefix(h.Command, guardVerb+" ")
		}
	}
	if !found {
		return fail("This one does not take qory's PreToolUse hook from requirements.toml")
	}
	return nil
}

// listHooks starts cmd, codex app-server, and returns its response to hooks/list for the
// folder dir. The server ends when its input does.
func listHooks(cmd *exec.Cmd, dir string) ([]byte, error) {
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	defer func() {
		_ = in.Close()
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	}()
	cwd, err := json.Marshal(dir)
	if err != nil {
		return nil, err
	}
	for _, m := range []string{
		`{"id":1,"method":"initialize","params":{"clientInfo":{"name":"qory","version":"1"}}}`,
		`{"method":"initialized"}`,
		`{"id":2,"method":"hooks/list","params":{"cwds":[` + string(cwd) + `]}}`,
	} {
		if _, err := in.Write([]byte(m + "\n")); err != nil {
			return nil, err
		}
	}
	dec := json.NewDecoder(out)
	for {
		var raw json.RawMessage
		if err := dec.Decode(&raw); err != nil {
			return nil, err
		}
		var m struct {
			ID    int             `json:"id"`
			Error json.RawMessage `json:"error"`
		}
		if json.Unmarshal(raw, &m) == nil && m.ID == 2 {
			if m.Error != nil {
				return nil, fmt.Errorf("%s", m.Error)
			}
			return raw, nil
		}
	}
}
