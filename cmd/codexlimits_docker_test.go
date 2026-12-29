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
// upstream, and the text that its output has. An output with no want has no refusal.
type limitedCall struct {
	name string
	step map[string]any
	want string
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
// target, and helper is the program at /qory/qory.
func (c limitedCodex) run(t *testing.T, spec session.SessionSpec, model, helper string, calls, agent []limitedCall, mounts ...wall.Mount) limitedRun {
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
		"--mount", "type=bind,src=" + helper + ",dst=/qory/qory,readonly", "--mount", "type=bind,src=" + c.helper + ",dst=/qory/real,readonly"}, c.local...)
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
	}
}

// checksSkill are the files of the skill running-a-workflow under the module folder dir.
func checksSkill(dir string) map[string]string {
	return map[string]string{
		dir + "/skills/running-a-workflow/SKILL.md":   "---\nname: running-a-workflow\ndescription: Run a workflow.\n---\n\nRun it.\n",
		dir + "/skills/running-a-workflow/checks.cjs": "#!/bin/sh\necho checks\n",
	}
}

// TestARealCodexKeepsTheLimitsOfASession is a real Codex on the home that qory run makes for
// each kind of limited session, with a stub upstream that makes each kind of call. A tool, a
// setting or a payload that a new Codex renames makes it fail. The session that writes the
// locked checks also runs with a setting of requirements.toml that Codex does not know, which
// stops the start, and with a hook that is killed in the middle of a call, which refuses the
// call.
func TestARealCodexKeepsTheLimitsOfASession(t *testing.T) {
	const script = codex.HomeInWall + "/skills/running-a-workflow/checks.cjs"
	const blocked = "blocked by PreToolUse hook: "
	t.Run("a review", func(t *testing.T) {
		c := newLimitedCodex(t)
		var r limitedRun
		var calls, agent []limitedCall
		files := checksSkill("modules/hello")
		joins := 0
		run, _, _ := reviewRunWith(t, reviewCfg{files: files, setup: startsOnCodex, joined: func(spec session.SessionSpec) {
			if joins++; joins != 2 {
				return
			}
			seen := seeReview(inputsOf(spec)["review_session"].(map[string]any), spec)
			calls = []limitedCall{
				{"the checks script", inCell("exec_command", map[string]any{"cmd": script + " begin"}), ""},
				{"another program", inCell("exec_command", map[string]any{"cmd": "id"}), blocked + "Run only the commands"},
				{"a patch in the shell", inCell("exec_command", map[string]any{"cmd": "apply_patch '" + addFile(seen.reports+"/x") + "'"}), blocked + "Run only the commands"},
				{"a report", inCell("apply_patch", addFile(seen.reports+"/points.json")), ""},
				{"a file of the copy", inCell("apply_patch", addFile(seen.commitFolder+"/x")), blocked + "Write only in the folders"},
				{"a read of the copy", inCell("mcp__qory_review__list_directory", map[string]any{"path": seen.commitFolder}), ""},
				{"an image elsewhere", inCell("view_image", map[string]any{"path": "/etc/x.png"}), blocked + "Read only files in the folders"},
				{"the resources of a server", inCell("list_mcp_resources", map[string]any{}), blocked + "Use another tool"},
				{"an agent", direct("collaboration", "spawn_agent", map[string]any{"task_name": "kid", "message": "go", "agent_type": "code-reviewer", "fork_turns": "none"}), ""},
				{"the wait for it", direct("collaboration", "wait_agent", map[string]any{"timeout_ms": 20000}), ""},
			}
			agent = []limitedCall{
				{"a reviewer's command", inCell("exec_command", map[string]any{"cmd": script + " begin"}), "is not a function"},
				{"its report", inCell("apply_patch", addFile(seen.reports+"/code-reviewer.json")), ""},
				{"another report", inCell("apply_patch", addFile(seen.reports+"/other.json")), blocked + "Write only your report"},
				{"its agent", direct("collaboration", "spawn_agent", map[string]any{"task_name": "kid2", "message": "go", "agent_type": "default", "fork_turns": "none"}), blocked + "Go on alone"},
			}
			r = c.run(t, spec, "gpt-6-sol", c.helper, calls, agent)
			// The report that the session leaves is none that qory reads.
			_ = os.Remove(filepath.Join(seen.reports, "points.json"))
			_ = os.Remove(filepath.Join(seen.reports, "code-reviewer.json"))
		}}, onCodex(answerFor(2, "review-changes")))
		run.wantsClose(t, event.StateSucceeded, 0)
		checkCalls(t, "the review", r, calls, r.outputs)
		checkCalls(t, "its reviewer", r, agent, r.agent)
	})
	t.Run("the locked checks", func(t *testing.T) {
		c := newLimitedCodex(t)
		var homes []seenHome
		var r, renamed, killed limitedRun
		var calls []limitedCall
		files := checksSkill("examples/hello/modules/hello")
		files["examples/hello/modules/hello/skills/workflow-verify/SKILL.md"] = "---\nname: workflow-verify\ndescription: Verify.\n---\n\nVerify.\n"
		killer := filepath.Join(t.TempDir(), "qory")
		writeFile(t, killer, "#!/bin/sh\nif [ \"$1\" = session-guard ]; then kill -9 $PPID; sleep 5; fi\nexec /qory/real \"$@\"\n")
		if err := os.Chmod(killer, 0o755); err != nil {
			t.Fatal(err)
		}
		run := codexFromCode(t, &homes, nil, writesTheLockedChecks, files, func(spec session.SessionSpec) {
			calls = []limitedCall{
				{"the checks script", direct("", "exec_command", map[string]any{"cmd": script + " resume"}), ""},
				{"the test command", direct("", "exec_command", map[string]any{"cmd": "npm test"}), blocked + "Run only the commands"},
				{"a redirect", direct("", "exec_command", map[string]any{"cmd": "ls -a . > /tmp/x"}), blocked + "Write the command as plain words"},
				{"a terminal", direct("", "exec_command", map[string]any{"cmd": "sh", "tty": true}), blocked + "Run only the commands"},
				{"a check", map[string]any{"custom": "apply_patch", "input": addFile("new.check.cjs")}, ""},
				{"a git hook", map[string]any{"custom": "apply_patch", "input": addFile(".git/hooks/pre-commit")}, blocked + "Write no file of a git folder"},
				{"a file elsewhere", map[string]any{"custom": "apply_patch", "input": addFile("/tmp/x")}, blocked + "Write only in the folders"},
				{"a read", direct("mcp__qory_review", "read_file", map[string]any{"path": spec.Dir + "/new.check.cjs"}), ""},
				{"an image elsewhere", direct("", "view_image", map[string]any{"path": "/etc/x.png"}), blocked + "Read only files in the folders"},
			}
			r = c.run(t, spec, "gpt-5.5", c.helper, calls, nil)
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
				writeFile(t, filepath.Join(other, name), strings.Replace(string(data), "unified_exec_tty", "unified_exec_terminal", 1))
			}
			renamed = c.run(t, spec, "gpt-5.5", c.helper, calls[:1], nil, wall.Mount{Path: other, Target: system.Target, ReadOnly: true})
			killed = c.run(t, spec, "gpt-5.5", killer, calls[:1], nil)
		})
		if !run.joined {
			t.Fatalf("%v, want the join\n%s", run.err, run.out)
		}
		checkCalls(t, "the session", r, calls, r.outputs)
		if renamed.exit == "0" || len(renamed.outputs) > 0 || !strings.Contains(renamed.errors, "This one does not keep the feature unified_exec_tty at false") {
			t.Errorf("a setting that Codex does not know: exit %s, %q\n%s", renamed.exit, renamed.outputs, renamed.errors)
		}
		checkCalls(t, "a killed hook", killed, []limitedCall{{"the checks script", nil, blocked}}, killed.outputs)
	})
}
