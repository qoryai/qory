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

	"github.com/qoryai/forager/event"
	"github.com/qoryai/forager/session"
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
// standard error, and the tool outputs that the session and its agent got.
type limitedRun struct {
	exit, errors   string
	outputs, agent []string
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
	for _, m := range append(slices.DeleteFunc(slices.Clone(spec.Mounts), func(m wall.Mount) bool {
		return slices.ContainsFunc(mounts, func(other wall.Mount) bool { return target(other) == target(m) })
	}), mounts...) {
		bind := "type=bind,src=" + m.Path + ",dst=" + target(m)
		if m.ReadOnly {
			bind += ",readonly"
		}
		args = append(args, "--mount", bind)
	}
	for _, kv := range append(slices.Clone(spec.LaunchFixed), "HOME=/tmp/home", "OPENAI_API_KEY=sk-test-fake", "QORY_TEST_UPSTREAM_PLAIN=1",
		"QORY_TEST_UPSTREAM_SCRIPT="+script(calls), "QORY_TEST_UPSTREAM_AGENT_SCRIPT="+script(agent)) {
		args = append(args, "--env", kv)
	}
	args = append(args, "--entrypoint", "sh", c.image, "-c", `mkdir -p /tmp/home /tmp/qory-artifacts
/upstream > /tmp/upstream.out 2>&1 &
until grep -q listening /tmp/upstream.out 2>/dev/null; do sleep 0.1; done
export PATH="/opt/codex/bin:$PATH"
/qory/qory "$@" < /dev/null > /out/events 2>> /out/errors
echo "$?" > /out/exit
cp /tmp/upstream.jsonl /out/requests`, "sh", "-c", "model="+model,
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
// stops the start: Codex then runs a call whose hook is killed.
func TestARealCodexKeepsTheLimitsOfASession(t *testing.T) {
	const script = codex.HomeInWall + "/skills/running-a-workflow/checks.cjs"
	const blocked = "blocked by PreToolUse hook: "
	const findRepositories = "find . -maxdepth 2 -path ./.qory/repositories -type d"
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
			calls = []limitedCall{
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
		}}, onCodex(answerFor(2, "review-changes")))
		run.wantsClose(t, event.StateSucceeded, 0)
		checkCalls(t, "the review", r, calls, r.outputs)
		checkCalls(t, "its reviewer", r, agent, r.agent)
		checkCalls(t, "the review on the other model", other, slow, other.outputs)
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
		run := codexFromCode(t, &homes, nil, writesTheLockedChecks, files, func(spec session.SessionSpec) {
			calls = []limitedCall{
				{"the checks script", direct("", "exec_command", map[string]any{"cmd": script + " resume"}), "", nil},
				{"the folder of further repositories", direct("", "exec_command", map[string]any{"cmd": findRepositories}), "", nil},
				{"the test command", direct("", "exec_command", map[string]any{"cmd": "npm test"}), blocked + "Run only the commands", nil},
				{"a redirect", direct("", "exec_command", map[string]any{"cmd": "ls -a . > /tmp/x"}), blocked + "Write the command as plain words", nil},
				{"a terminal", direct("", "exec_command", map[string]any{"cmd": "sh", "tty": true}), blocked + "Run only the commands", nil},
				{"a check", map[string]any{"custom": "apply_patch", "input": addFile("new.check.cjs")}, "", nil},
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
		if want := "codex " + limitsCodexVersion + " ran a shell command after its check failed, so the session does not start."; open.exit == "0" || len(open.outputs) > 0 || !strings.Contains(open.errors, want) {
			t.Errorf("no onFailure: exit %s, %q\n%s\nwant %s", open.exit, open.outputs, open.errors, want)
		}
	})
}
