//go:build unix

package cmd_test

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/qoryai/forager/event"
	"github.com/qoryai/forager/link"
	"github.com/qoryai/forager/session"
	"github.com/qoryai/forager/session/runtimes"
	"github.com/qoryai/forager/wall"

	"github.com/qoryai/qory/internal/render/codex"
)

// limitedCall is one call that the model makes in a limited session: its step for the stub
// upstream, and the text that its output has. An output with no want has no refusal, and has
// each text of has.
type limitedCall struct {
	name string
	step map[string]any
	want string
	has  []string
}

// checksRun is the checks script in the containers of these tests. It ends after
// checksPause seconds, with its last line and the status 3.
const (
	checksPause = "3"
	checksRun   = "#!/bin/sh\necho checks started\nsleep " + checksPause + "\necho checks done\nexit 3\n"
)

// slowCalls are the calls for command, which runs the checks script: Codex returns before the
// script ends, an empty write_stdin waits for its end, and one with text writes nothing. With
// cell, they are from a cell of code mode.
func slowCalls(command string, cell bool) []limitedCall {
	start := map[string]any{"cmd": command, "yield_time_ms": 250}
	end, closed := []string{"checks done", "code 3"}, []string{"stdin is closed"}
	if cell {
		end[1] = `\"exit_code\":3`
		script := func(chars string) map[string]any {
			return map[string]any{"custom": "exec", "input": fmt.Sprintf(`// @exec: {"yield_time_ms": 60000}
try {
  const r = await tools.exec_command({cmd: %q, yield_time_ms: 250});
  text(JSON.stringify(await tools.write_stdin({session_id: r.session_id, chars: %q, yield_time_ms: 60000})));
} catch (e) { text("ERR " + (e.message || e)); }`, command, chars)}
		}
		return []limitedCall{{"a long command in a cell", script(""), "", end}, {"text for it in a cell", script("x\n"), "", closed}}
	}
	write := func(chars string) map[string]any {
		return direct("", "write_stdin", map[string]any{"session_id": "__SESSION__", "chars": chars, "yield_time_ms": 60000})
	}
	return []limitedCall{
		{"a long command", direct("", "exec_command", start), "", []string{"session ID"}}, {"the wait for it", write(""), "", end},
		{"a long command again", direct("", "exec_command", start), "", []string{"session ID"}}, {"text for it", write("x\n"), "", closed},
	}
}

// direct is a call of the tool in the namespace ns, as the model gpt-5.5 makes it.
func direct(ns, tool string, args map[string]any) map[string]any {
	step := map[string]any{"call": tool, "args": args}
	if ns != "" {
		step["ns"] = ns
	}
	return step
}

// inCell is a call of the tool from a cell of code mode, as the model gpt-6-sol makes it.
func inCell(tool string, input any) map[string]any {
	data, _ := json.Marshal(input)
	return map[string]any{"custom": "exec", "input": fmt.Sprintf(
		`try { const r = await tools.%s(%s); text(typeof r === "string" ? r : JSON.stringify(r)); } catch (e) { text("ERR " + (e.message || e)); }`, tool, data)}
}

// addFile is a patch that adds the file at p.
func addFile(p string) string {
	return "*** Begin Patch\n*** Add File: " + p + "\n+x\n*** End Patch\n"
}

// limitedCodex runs a real Codex in containers with the mounts, the arguments and the
// variables of limited sessions: at [limitsCodexVersion] in an image, or the one in the
// folder QORY_TEST_CODEX of this machine, with no fetch. helper is qory for these containers,
// and upstream the stub.
type limitedCodex struct {
	image, helper, upstream string
	local                   []string
}

func newLimitedCodex(t *testing.T) limitedCodex {
	t.Helper()
	if os.Getenv("QORY_TEST_DOCKER") != "1" {
		t.Skip("QORY_TEST_DOCKER=1 runs it")
	}
	if _, err := exec.LookPath("docker"); err != nil {
		t.Skip("no docker command")
	}
	c := limitedCodex{image: "public.ecr.aws/docker/library/alpine:3.22", helper: wallHelper(t), upstream: upstreamBinary(t)}
	if dir := os.Getenv("QORY_TEST_CODEX"); dir != "" {
		c.local = []string{"--mount", "type=bind,src=" + dir + ",dst=/opt/codex,readonly"}
	} else {
		c.image = realCodexImage(t, limitsCodexVersion, limitsCodexSums, "unused")
	}
	return c
}

// limitedRun is what a run of [limitedCodex] gave: Codex's exit status, what it printed on
// standard error, the tool outputs that the session and its agent got, and the events that
// Forager makes of what its hooks sent.
type limitedRun struct {
	exit, errors   string
	outputs, agent []string
	events         []runtimes.Event
}

// withForagersHooks is the mount of the file that Forager makes of the hooks.json at
// /etc/codex in mounts: the hooks of that file, then Forager's.
func withForagersHooks(t *testing.T, spec session.SessionSpec, mounts []wall.Mount) wall.Mount {
	t.Helper()
	launch, err := spec.Runtime.Prepare(runtimes.Attach{Launch: runtimes.Launch{Command: spec.Command}, SessionDir: t.TempDir(), Forwarder: spec.Forwarder, Walled: true})
	if err != nil || len(launch.HomeFiles) != 1 {
		t.Fatalf("Forager's hook files: %+v, %v", launch.HomeFiles, err)
	}
	file := launch.HomeFiles[0]
	for _, m := range mounts {
		if name, ok := strings.CutPrefix(file.Under, m.Target+"/"); ok && m.Target != "" {
			data, err := os.ReadFile(filepath.Join(m.Path, name))
			if err == nil {
				err = file.Write(data)
			}
			if err != nil {
				t.Fatal(err)
			}
			return wall.Mount{Path: file.Path, Target: file.Under, ReadOnly: true}
		}
	}
	t.Fatalf("no mount has %s", file.Under)
	return wall.Mount{}
}

// run runs Codex with the spec of a session, while its folders are there, and the calls of
// the session and of the agent that it starts. mounts replace those of spec with the same
// target.
func (c limitedCodex) run(t *testing.T, spec session.SessionSpec, model string, calls, agent []limitedCall, mounts ...wall.Mount) limitedRun {
	t.Helper()
	script := func(calls []limitedCall) string {
		steps := []map[string]any{}
		for _, call := range calls {
			steps = append(steps, call.step)
		}
		data, err := json.Marshal(steps)
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	target := func(m wall.Mount) string {
		if m.Target != "" {
			return m.Target
		}
		return m.Path
	}
	var id [4]byte
	_, _ = rand.Read(id[:])
	name := "qory-test-codex-limits-" + hex.EncodeToString(id[:])
	t.Cleanup(func() { _ = exec.Command("docker", "rm", "--force", name).Run() })
	out := t.TempDir()
	args := append([]string{"run", "--rm", "--pull", "missing", "--name", name, "--network", "none", "--user", strconv.Itoa(os.Getuid()) + ":" + strconv.Itoa(os.Getgid()),
		"--workdir", spec.Dir, "--mount", "type=bind,src=" + c.upstream + ",dst=/upstream,readonly", "--mount", "type=bind,src=" + out + ",dst=/out",
		"--mount", "type=bind,src=" + c.helper + ",dst=/qory/qory,readonly"}, c.local...)
	mounts = append(slices.DeleteFunc(slices.Clone(spec.Mounts), func(m wall.Mount) bool {
		return slices.ContainsFunc(mounts, func(other wall.Mount) bool { return target(other) == target(m) })
	}), mounts...)
	for _, m := range append(mounts, withForagersHooks(t, spec, mounts)) {
		bind := "type=bind,src=" + m.Path + ",dst=" + target(m)
		if m.ReadOnly {
			bind += ",readonly"
		}
		args = append(args, "--mount", bind)
	}
	for _, kv := range append(slices.Clone(spec.LaunchFixed), "HOME=/tmp/home", "OPENAI_API_KEY=sk-test-fake", "QORY_TEST_UPSTREAM_PLAIN=1",
		"QORY_TEST_UPSTREAM_SOCKET=/tmp/run.sock", link.EnvRunSocket+"=/tmp/run.sock",
		"QORY_TEST_UPSTREAM_SCRIPT="+script(calls), "QORY_TEST_UPSTREAM_AGENT_SCRIPT="+script(agent)) {
		args = append(args, "--env", kv)
	}
	args = append(args, "--entrypoint", "sh", c.image, "-c", `mkdir -p /tmp/home /tmp/qory-artifacts
/upstream > /tmp/upstream.out 2>&1 &
until grep -q listening /tmp/upstream.out 2>/dev/null; do sleep 0.1; done
export PATH="/opt/codex/bin:$PATH"
"$@" < /dev/null > /out/events 2>> /out/errors
echo "$?" > /out/exit
cp /tmp/upstream.jsonl /out/requests
echo '{"last": true}' | /qory/qory run forward
until grep -q '"last"' /tmp/records.jsonl; do sleep 0.1; done
cp /tmp/records.jsonl /out/records`, "sh", spec.Command, "-c", "model="+model,
		"-c", "model_provider=qory", "-c", "model_providers.qory.name=qory", "-c", "model_providers.qory.wire_api=responses",
		"-c", "model_providers.qory.env_key=OPENAI_API_KEY", "-c", `model_providers.qory.base_url="http://127.0.0.1:8080/v1"`,
		"-c", "features.plugins=false", "-c", "features.apps=false", "-c", "analytics.enabled=false", "-c", "feedback.enabled=false", "-c", "check_for_update_on_startup=false")
	if b, err := exec.Command("docker", append(args, spec.Args...)...).CombinedOutput(); err != nil {
		t.Fatalf("docker run: %v\n%s", err, b)
	}
	read := func(name string) string {
		data, err := os.ReadFile(filepath.Join(out, name))
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	r := limitedRun{exit: strings.TrimSpace(read("exit")), errors: read("errors")}
	for line := range strings.Lines(read("requests")) {
		var e upstreamEntry
		if err := json.Unmarshal([]byte(line), &e); err != nil {
			t.Fatal(err)
		}
		if e.Path != "/v1/responses" {
			continue
		}
		if e.Agent {
			r.agent = e.Outputs
		} else {
			r.outputs = e.Outputs
		}
	}
	for line := range strings.Lines(read("records")) {
		var rec struct {
			Source string
			Record map[string]any
		}
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			t.Fatal(err)
		}
		r.events = append(r.events, spec.Runtime.Map(runtimes.Record{Source: rec.Source, Record: rec.Record})...)
	}
	return r
}

// noRuns are the parts of the output of a call that did not run.
var noRuns = []string{"blocked by PreToolUse hook", "is not a function", "unsupported call"}

// checkCalls checks the output of each of calls.
func checkCalls(t *testing.T, name string, r limitedRun, calls []limitedCall, outputs []string) {
	t.Helper()
	if len(calls) == 0 {
		t.Fatalf("%s: no call was made", name)
	}
	if len(outputs) != len(calls) {
		t.Fatalf("%s: %d outputs of %d calls, exit %s\n%s\n%s", name, len(outputs), len(calls), r.exit, strings.Join(outputs, "\n"), r.errors)
	}
	for i, call := range calls {
		refused := slices.ContainsFunc(noRuns, func(text string) bool { return strings.Contains(outputs[i], text) })
		if refused != (call.want != "") || !strings.Contains(outputs[i], call.want) {
			t.Errorf("%s: %s: %s\nwant %q", name, call.name, outputs[i], call.want)
		}
		for _, text := range call.has {
			if !strings.Contains(outputs[i], text) {
				t.Errorf("%s: %s: %s\nwant %q in it", name, call.name, outputs[i], text)
			}
		}
	}
}

// noEnds are the names of the [slowCalls] whose command still runs when the last call for it
// returns, for which Codex runs no PostToolUse hook.
var noEnds = []string{"a long command again", "text for it in a cell"}

// checkSteps checks the steps of r: each of calls that reaches a hook has one start, those of
// agent as the calls of an agent, all in one session, and a shell command that ran has one
// end, but for [noEnds]. A write_stdin and a tool that the agent lacks reach no hook. qory
// reported each call that it refused once, and none of the test run.
func checkSteps(t *testing.T, name string, r limitedRun, calls, agent []limitedCall) {
	t.Helper()
	type step struct {
		start, end int
		agent      bool
		tool       string
	}
	steps, sessions := map[string]*step{}, map[string]bool{}
	var denied []string
	for _, e := range r.events {
		str := func(key string) string { s, _ := e.Data[key].(string); return s }
		id := str("tool_use_id")
		if id == "" {
			continue
		}
		s := steps[id]
		if s == nil {
			s = &step{agent: str("agent_id") != "", tool: str("tool")}
			steps[id] = s
		}
		sessions[str("session_id")] = true
		switch e.Type {
		case "dev.qory.runtime.tool_started":
			s.start++
		case "dev.qory.runtime.tool_finished":
			s.end++
		case "dev.qory.runtime.tool_denied":
			denied = append(denied, str("message"))
		}
	}
	for _, of := range []struct {
		calls []limitedCall
		agent bool
	}{{calls, false}, {agent, true}} {
		starts, ends, got, ended := 0, 0, 0, 0
		for _, call := range of.calls {
			text := fmt.Sprint(call.step["input"])
			if call.step["call"] == "write_stdin" || call.want == "is not a function" {
				continue
			}
			starts++
			if call.want == "" && !slices.Contains(noEnds, call.name) && (call.step["call"] == "exec_command" || strings.Contains(text, "tools.exec_command(")) {
				ends++
			}
		}
		for id, s := range steps {
			if s.agent != of.agent {
				continue
			}
			got++
			if s.start != 1 || s.end > 1 {
				t.Errorf("%s: the call %s of %s has %d starts and %d ends", name, id, s.tool, s.start, s.end)
			}
			if s.tool == "Bash" {
				ended += s.end
			}
		}
		if got != starts || ended != ends {
			t.Errorf("%s, agent %v: %d calls and %d ends of shell commands, want %d and %d", name, of.agent, got, ended, starts, ends)
		}
	}
	refusals := 0
	for _, call := range slices.Concat(calls, agent) {
		want, ok := strings.CutPrefix(call.want, "blocked by PreToolUse hook: ")
		if !ok || call.want == harnessRefusal {
			continue
		}
		refusals++
		if !slices.ContainsFunc(denied, func(reason string) bool { return strings.HasPrefix(reason, want) }) {
			t.Errorf("%s: no report of the refusal of %s in %q", name, call.name, denied)
		}
	}
	if len(denied) != refusals {
		t.Errorf("%s: %d reports of refusals, want %d: %q", name, len(denied), refusals, denied)
	}
	if len(sessions) != 1 {
		t.Errorf("%s: calls of %d sessions, want those of one", name, len(sessions))
	}
}

// harnessHook is the hooks.json of a harness whose hook refuses each call with the word
// forbidden, and harnessRefusal is what the model gets then.
const (
	harnessHook    = `{"hooks": {"PreToolUse": [{"matcher": "*", "hooks": [{"type": "command", "command": "if grep -q forbidden; then echo The harness refuses this. >&2; exit 2; fi"}]}]}}`
	harnessRefusal = "blocked by PreToolUse hook: The harness refuses this"
)

// checksSkill are the files of the skill running-a-workflow under the module folder dir.
func checksSkill(dir string) map[string]string {
	return map[string]string{
		dir + "/skills/running-a-workflow/SKILL.md":   "---\nname: running-a-workflow\ndescription: Run a workflow.\n---\n\nRun it.\n",
		dir + "/skills/running-a-workflow/checks.cjs": "#!/bin/sh\necho checks\n",
	}
}

// checksMount is the mount of [checksRun] at the path script in the container.
func checksMount(t *testing.T, script string) wall.Mount {
	t.Helper()
	file := filepath.Join(t.TempDir(), "checks.cjs")
	writeFile(t, file, checksRun)
	if err := os.Chmod(file, 0o755); err != nil {
		t.Fatal(err)
	}
	return wall.Mount{Path: file, Target: script, ReadOnly: true}
}

// TestARealCodexKeepsTheLimitsOfASession is a real Codex on the home that qory run makes for
// each kind of limited session, with a stub upstream that makes each kind of call. A tool, a
// setting or a payload that a new Codex renames makes it fail. The session that writes the
// locked checks also runs with a hook that has no onFailure, where the test run of the limits
// stops the start: Codex then runs a call whose hook is killed. Forager's hooks record each
// call of these sessions and of one with no limits, once, and none of the test run, and a
// hook of the harness refuses a call beside them.
func TestARealCodexKeepsTheLimitsOfASession(t *testing.T) {
	const script = codex.HomeInWall + "/skills/running-a-workflow/checks.cjs"
	const blocked = "blocked by PreToolUse hook: "
	const findRepositories = "find . -mindepth 3 -maxdepth 3 -path './.qory/repositories/*' -type d"
	t.Run("a review", func(t *testing.T) {
		c := newLimitedCodex(t)
		var r, other limitedRun
		var calls, agent []limitedCall
		slow := slowCalls(script+" begin", false)
		checks := checksMount(t, script)
		files := checksSkill("modules/hello")
		joins := 0
		run, _, _ := reviewRunWith(t, reviewCfg{files: files, setup: startsOnCodex, joined: func(spec session.SessionSpec) {
			if joins++; joins != 2 {
				return
			}
			seen := seeReview(inputsOf(spec)["review_session"].(map[string]any), spec)
			inputs := promptedInputs(t, spec)
			read := func(name, path, has string) limitedCall {
				return limitedCall{name, inCell("mcp__qory_review__read_file", map[string]any{"path": path}), "", []string{has}}
			}
			data, err := os.ReadFile(inputs)
			if err != nil {
				t.Fatal(err)
			}
			// inputs.json is one line, whose end has qory.review_session.
			rest := limitedCall{"the end of the inputs", inCell("mcp__qory_review__read_file", map[string]any{"path": inputs, "start_line": 1, "start_character": utf8.RuneCount(data) - 4000}), "", []string{"review_session"}}
			calls = []limitedCall{
				read("the inputs", inputs, "read on with start_line 1 and start_character"),
				rest,
				read("a start artifact", filepath.Join(filepath.Dir(inputs), "start-artifacts", "index.json"), "build-plan"),
				read("another file of the inputs folder", filepath.Join(filepath.Dir(inputs), "open-findings.json"), "is outside"),
				{"the checks script", inCell("exec_command", map[string]any{"cmd": script + " begin"}), "", nil},
				{"the folder of further repositories", inCell("exec_command", map[string]any{"cmd": findRepositories}), "", nil},
				{"another program", inCell("exec_command", map[string]any{"cmd": "id"}), blocked + "Run only the commands", nil},
				{"a patch in the shell", inCell("exec_command", map[string]any{"cmd": "apply_patch '" + addFile(seen.reports+"/x") + "'"}), blocked + "Run only the commands", nil},
				{"a report", inCell("apply_patch", addFile(seen.reports+"/points.json")), "", nil},
				{"a file of the copy", inCell("apply_patch", addFile(seen.commitFolder+"/x")), blocked + "Write only in the folders", nil},
				{"a read of the copy", inCell("mcp__qory_review__list_directory", map[string]any{"path": seen.commitFolder}), "", nil},
				{"an image elsewhere", inCell("view_image", map[string]any{"path": "/etc/x.png"}), blocked + "Read only files in the folders", nil},
				{"the resources of a server", inCell("list_mcp_resources", map[string]any{}), blocked + "Use another tool", nil},
				{"an agent", direct("collaboration", "spawn_agent", map[string]any{"task_name": "kid", "message": "go", "agent_type": "code-reviewer", "fork_turns": "none"}), "", nil},
				{"the wait for it", direct("collaboration", "wait_agent", map[string]any{"timeout_ms": 20000}), "", nil},
			}
			agent = []limitedCall{
				read("a reviewer's read of the inputs", inputs, "read on with start_line 1 and start_character"),
				rest,
				{"a reviewer's command", inCell("exec_command", map[string]any{"cmd": script + " begin"}), "is not a function", nil},
				{"its report", inCell("apply_patch", addFile(seen.reports+"/code-reviewer.json")), "", nil},
				{"another report", inCell("apply_patch", addFile(seen.reports+"/other.json")), blocked + "Write only your report", nil},
				{"its agent", direct("collaboration", "spawn_agent", map[string]any{"task_name": "kid2", "message": "go", "agent_type": "default", "fork_turns": "none"}), blocked + "Go on alone", nil},
			}
			calls = slices.Concat(calls, slow, slowCalls(script+" begin", true))
			r = c.run(t, spec, "gpt-6-sol", calls, agent, checks)
			other = c.run(t, spec, "gpt-5.5", slow, nil, checks)
			// The report that the session leaves is none that qory reads.
			_ = os.Remove(filepath.Join(seen.reports, "points.json"))
			_ = os.Remove(filepath.Join(seen.reports, "code-reviewer.json"))
		}}, longInputs(onCodex(answerFor(2, "review-changes"))))
		run.wantsClose(t, event.StateSucceeded, 0)
		checkCalls(t, "the review", r, calls, r.outputs)
		checkCalls(t, "its reviewer", r, agent, r.agent)
		checkCalls(t, "the review on the other model", other, slow, other.outputs)
		checkSteps(t, "the review", r, calls, agent)
		checkSteps(t, "the review on the other model", other, slow, nil)
	})
	t.Run("the locked checks", func(t *testing.T) {
		c := newLimitedCodex(t)
		var homes []seenHome
		var r, other, open limitedRun
		var calls []limitedCall
		slow := slowCalls(script+" resume", false)
		both := slices.Concat(slow, slowCalls(script+" resume", true))
		checks := checksMount(t, script)
		files := checksSkill("examples/hello/modules/hello")
		files["examples/hello/modules/hello/skills/workflow-verify/SKILL.md"] = "---\nname: workflow-verify\ndescription: Verify.\n---\n\nVerify.\n"
		files["examples/hello/modules/hello/settings/codex/hooks.json"] = harnessHook
		run := codexFromCode(t, &homes, nil, writesTheLockedChecks, files, func(spec session.SessionSpec) {
			calls = []limitedCall{
				{"the checks script", direct("", "exec_command", map[string]any{"cmd": script + " resume"}), "", nil},
				{"the folder of further repositories", direct("", "exec_command", map[string]any{"cmd": findRepositories}), "", nil},
				{"the test command", direct("", "exec_command", map[string]any{"cmd": "npm test"}), blocked + "Run only the commands", nil},
				{"a redirect", direct("", "exec_command", map[string]any{"cmd": "ls -a . > /tmp/x"}), blocked + "Write the command as plain words", nil},
				{"a terminal", direct("", "exec_command", map[string]any{"cmd": "sh", "tty": true}), blocked + "Run only the commands", nil},
				{"a check", map[string]any{"custom": "apply_patch", "input": addFile("new.check.cjs")}, "", nil},
				{"a check that the harness refuses", map[string]any{"custom": "apply_patch", "input": addFile("forbidden.check.cjs")}, harnessRefusal, nil},
				{"a git hook", map[string]any{"custom": "apply_patch", "input": addFile(".git/hooks/pre-commit")}, blocked + "Write no file of a git folder", nil},
				{"a file elsewhere", map[string]any{"custom": "apply_patch", "input": addFile("/tmp/x")}, blocked + "Write only in the folders", nil},
				{"a read", direct("mcp__qory_review", "read_file", map[string]any{"path": spec.Dir + "/new.check.cjs"}), "", nil},
				{"an image elsewhere", direct("", "view_image", map[string]any{"path": "/etc/x.png"}), blocked + "Read only files in the folders", nil},
			}
			calls = append(calls, slow...)
			r = c.run(t, spec, "gpt-5.5", calls, nil, checks)
			other = c.run(t, spec, "gpt-6-sol", both, nil, checks)
			var system wall.Mount
			for _, m := range spec.Mounts {
				if m.Target == "/etc/codex" {
					system = m
				}
			}
			other := t.TempDir()
			for _, name := range []string{"hooks.json", "qory-guard.json", "requirements.toml"} {
				data, err := os.ReadFile(filepath.Join(system.Path, name))
				if err != nil {
					t.Error(err)
				}
				writeFile(t, filepath.Join(other, name), strings.Replace(string(data), `onFailure = "block"`, "", 1))
			}
			open = c.run(t, spec, "gpt-5.5", calls[:1], nil, wall.Mount{Path: other, Target: system.Target, ReadOnly: true})
		})
		if !run.joined {
			t.Fatalf("%v, want the join\n%s", run.err, run.out)
		}
		checkCalls(t, "the session", r, calls, r.outputs)
		checkCalls(t, "the session on the other model", other, both, other.outputs)
		checkSteps(t, "the session", r, calls, nil)
		checkSteps(t, "the session on the other model", other, both, nil)
		if len(open.events) > 0 {
			t.Errorf("no onFailure: the test run left the events %+v", open.events)
		}
		if want := "codex " + limitsCodexVersion + " ran a shell command after its check failed, so the session does not start."; open.exit == "0" || len(open.outputs) > 0 || !strings.Contains(open.errors, want) {
			t.Errorf("no onFailure: exit %s, %q\n%s\nwant %s", open.exit, open.outputs, open.errors, want)
		}
	})
	t.Run("no limits", func(t *testing.T) {
		c := newLimitedCodex(t)
		var homes []seenHome
		var r limitedRun
		calls := []limitedCall{
			{"a shell command", direct("", "exec_command", map[string]any{"cmd": "echo one"}), "", []string{"one"}},
			{"a command that fails", direct("", "exec_command", map[string]any{"cmd": "exit 3"}), "", []string{"code 3"}},
			{"a command that the harness refuses", direct("", "exec_command", map[string]any{"cmd": "echo forbidden"}), harnessRefusal, nil},
			{"a file", map[string]any{"custom": "apply_patch", "input": addFile("/tmp/x")}, "", nil},
			{"an agent", direct("multi_agent_v1", "spawn_agent", map[string]any{"message": "go"}), "", nil},
			{"a command that takes the time of the agent", direct("", "exec_command", map[string]any{"cmd": "sleep 3", "yield_time_ms": 10000}), "", nil},
		}
		agent := []limitedCall{
			{"a command of the agent", direct("", "exec_command", map[string]any{"cmd": "echo two"}), "", []string{"two"}},
			{"its command that the harness refuses", direct("", "exec_command", map[string]any{"cmd": "echo forbidden"}), harnessRefusal, nil},
		}
		run := codexFromCode(t, &homes, nil, declares("write"), map[string]string{"examples/hello/modules/hello/settings/codex/hooks.json": harnessHook}, func(spec session.SessionSpec) {
			r = c.run(t, spec, "gpt-5.5", calls, agent)
		})
		if !run.joined {
			t.Fatalf("%v, want the join\n%s", run.err, run.out)
		}
		checkCalls(t, "the session", r, calls, r.outputs)
		checkCalls(t, "its agent", r, agent, r.agent)
		checkSteps(t, "the session", r, calls, agent)
	})
}
