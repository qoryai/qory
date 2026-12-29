package cmd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/qoryai/forager/session"

	"github.com/qoryai/qory/internal/render"
	"github.com/qoryai/qory/internal/sessionguard"
)

// TestSessionGuardEndsWithARefusalForWhatItCannotCheck: the verb of the hook ends with 0 and
// no output for a call that may run, and with 2 and the reason for any other: a refused call,
// one that is no JSON, rules that are missing or broken, and a runtime with no guard.
func TestSessionGuardEndsWithARefusalForWhatItCannotCheck(t *testing.T) {
	dir := t.TempDir()
	rules, broken := filepath.Join(dir, "rules.json"), filepath.Join(dir, "broken.json")
	for p, text := range map[string]string{rules: `{"commands": ["ls -a *"]}`, broken: "{"} {
		if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	call := func(command string) string {
		return `{"tool_name":"Bash","tool_input":{"command":"` + command + `"},"cwd":"/","session_id":"s","transcript_path":"/r-s.jsonl"}`
	}
	for _, c := range []struct{ name, runtime, rules, in, want string }{
		{"an allowed command", "codex", rules, call("ls -a /x"), ""},
		{"another command", "codex", rules, call("id"), `"id" is none of them`},
		{"no JSON", "codex", rules, "", "qory cannot read this call"},
		{"no rules", "codex", filepath.Join(dir, "none.json"), call("ls -a /x"), "none.json"},
		{"broken rules", "codex", broken, call("ls -a /x"), "unexpected end of JSON"},
		{"a runtime with no guard", "gemini", rules, call("ls -a /x"), "Name a runtime that asks qory for each call"},
	} {
		t.Run(c.name, func(t *testing.T) {
			verb := newSessionGuard()
			var out, errOut bytes.Buffer
			verb.SetArgs([]string{c.runtime, c.rules})
			verb.SetIn(strings.NewReader(c.in))
			verb.SetOut(&out)
			verb.SetErr(&errOut)
			verb.SilenceErrors, verb.SilenceUsage = true, true
			err := verb.Execute()
			if c.want == "" {
				if err != nil || out.Len()+errOut.Len() > 0 {
					t.Errorf("%v, %q, %q, want no output", err, out.String(), errOut.String())
				}
				return
			}
			if ExitCode(err) != exitRefused || !strings.Contains(errOut.String(), c.want) || out.Len() > 0 {
				t.Errorf("exit %d, %q, %q, want 2 and %q", ExitCode(err), out.String(), errOut.String(), c.want)
			}
		})
	}
}

// runSocket sets QORY_RUN_SOCKET to a socket of the test. The function it returns closes the
// socket and returns the lines that it got.
func runSocket(t *testing.T) (lines func() string) {
	t.Helper()
	// A socket's path has a short limit, which t.TempDir can pass.
	dir, err := os.MkdirTemp("", "q")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	path := filepath.Join(dir, "sock")
	ln, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	t.Setenv("QORY_RUN_SOCKET", path)
	return func() string {
		// A connection that waits is accepted before the deadline ends the loop.
		_ = ln.(*net.UnixListener).SetDeadline(time.Now().Add(100 * time.Millisecond))
		var got []byte
		for {
			conn, err := ln.Accept()
			if err != nil {
				return string(got)
			}
			data, _ := io.ReadAll(conn)
			got = append(got, data...)
			conn.Close()
		}
	}
}

// denied is the line with the report of a refusal, with the fields of ids.
func denied(t *testing.T, ids map[string]any, reason string) string {
	t.Helper()
	record := maps.Clone(ids)
	record["hook_event_name"], record["reason"] = "ToolDenied", reason
	data, err := json.Marshal(record)
	if err != nil {
		t.Fatal(err)
	}
	return `{"source":"hooks","record":` + string(data) + "}\n"
}

// guardCall runs the verb of the hook with rules that allow ls alone, and returns its exit
// status and what it printed.
func guardCall(t *testing.T, call string) (int, string) {
	t.Helper()
	rules := filepath.Join(t.TempDir(), "rules.json")
	writeFor(t, rules, `{"commands": ["ls"]}`)
	verb := newSessionGuard()
	var out bytes.Buffer
	verb.SetArgs([]string{"codex", rules})
	verb.SetIn(strings.NewReader(call))
	verb.SetOut(&out)
	verb.SetErr(&out)
	verb.SilenceErrors, verb.SilenceUsage = true, true
	return ExitCode(verb.Execute()), out.String()
}

// TestSessionGuardReportsARefusal: a refused call sends one record, with the ids of the call
// that the hook's input has and the refusal as its reason. A call that may run sends none, and
// neither does one that is no JSON.
func TestSessionGuardReportsARefusal(t *testing.T) {
	main := map[string]any{"session_id": "s", "tool_name": "Bash", "tool_use_id": "u"}
	agent := map[string]any{"session_id": "s", "tool_name": "Bash", "tool_use_id": "u", "agent_id": "a", "agent_type": "default"}
	call := func(ids map[string]any, command string) string {
		input := maps.Clone(ids)
		maps.Copy(input, map[string]any{"hook_event_name": "PreToolUse", "cwd": "/", "transcript_path": "/r-s.jsonl", "tool_input": map[string]any{"command": command}})
		data, err := json.Marshal(input)
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	for _, c := range []struct {
		name, call string
		ids        map[string]any
		status     int
	}{
		{"a refused call", call(main, "id"), main, exitRefused},
		{"one of an agent", call(agent, "id"), agent, exitRefused},
		{"an allowed call", call(main, "ls"), nil, 0},
		{"no JSON", "{", nil, exitRefused},
	} {
		t.Run(c.name, func(t *testing.T) {
			lines := runSocket(t)
			status, out := guardCall(t, c.call)
			want := ""
			if c.ids != nil {
				want = denied(t, c.ids, strings.TrimSuffix(out, "\n"))
			}
			if got := lines(); status != c.status || got != want {
				t.Errorf("exit %d, sent %q\nwant %d, %q", status, got, c.status, want)
			}
		})
	}
}

// TestSessionGuardRefusesWithoutItsReport: a refusal has the same text and the same status
// with no socket to report to, and with a session that reads nothing of a report that is
// larger than the socket's buffer.
func TestSessionGuardRefusesWithoutItsReport(t *testing.T) {
	tool := strings.Repeat("x", 4<<20)
	call := `{"tool_name":"` + tool + `","session_id":"s","transcript_path":"/r-s.jsonl"}`
	want := "Use another tool: this session has no use for " + tool + ".\n"
	file := filepath.Join(t.TempDir(), "file")
	writeFor(t, file, "")
	for name, set := range map[string]func(t *testing.T){
		"no variable":                  func(t *testing.T) { t.Setenv("QORY_RUN_SOCKET", "") },
		"no socket":                    func(t *testing.T) { t.Setenv("QORY_RUN_SOCKET", file+"-none") },
		"a file in its place":          func(t *testing.T) { t.Setenv("QORY_RUN_SOCKET", file) },
		"a session that reads nothing": func(t *testing.T) { runSocket(t) },
	} {
		t.Run(name, func(t *testing.T) {
			set(t)
			start := time.Now()
			if status, out := guardCall(t, call); status != exitRefused || out != want {
				t.Errorf("exit %d, %.80q, want 2 and %.80q", status, out, want)
			}
			if d := time.Since(start); d > 5*time.Second {
				t.Errorf("the refusal took %v", d)
			}
		})
	}
}

// lateGuard is a guard with a short deadline, whose check of a call waits for the end of
// checked.
type lateGuard struct {
	render.HomeGuard
	checked chan struct{}
}

func (lateGuard) Deadline() time.Duration { return 100 * time.Millisecond }

func (g lateGuard) Call(sessionguard.Rules, []byte) error {
	<-g.checked
	return nil
}

// TestSessionGuardRefusesACallThatItDoesNotCheckInTime: a call that never comes to its end is
// refused at the deadline of the guard, which is before the end of the hook on Codex, also
// with the time of the report. So is one whose check takes longer, and its refusal is reported.
func TestSessionGuardRefusesACallThatItDoesNotCheckInTime(t *testing.T) {
	rules := filepath.Join(t.TempDir(), "rules.json")
	writeFor(t, rules, "{}")
	guard, err := homeGuardOf("codex")
	if err != nil {
		t.Fatal(err)
	}
	if d := guard.Deadline(); d <= 0 || d+reportTime >= 20*time.Second {
		t.Errorf("the deadline is %v, want one before the 20 seconds of the hook, with %v for the report", d, reportTime)
	}
	in, w := io.Pipe()
	defer w.Close()
	late := lateGuard{guard, make(chan struct{})}
	defer close(late.checked)
	if call, err := checkInTime(late, rules, in); err == nil || err.Error() != textGuardLate || call != nil {
		t.Errorf("got %q, %v, want %q", call, err, textGuardLate)
	}
	call, err := checkInTime(late, rules, strings.NewReader(`{"tool_use_id":"u"}`))
	if err == nil || err.Error() != textGuardLate {
		t.Fatalf("got %v, want %q", err, textGuardLate)
	}
	lines := runSocket(t)
	reportRefusal(call, err.Error())
	if got, want := lines(), denied(t, map[string]any{"tool_use_id": "u"}, textGuardLate); got != want {
		t.Errorf("sent %q, want %q", got, want)
	}
}

// testedGuard is a guard whose test run notes what it gets, and then does change.
type testedGuard struct {
	render.HomeGuard
	program string
	args    []string
	env     []string
	dir     string
	change  func(program string)
	err     error
}

func (g *testedGuard) Prove(_ context.Context, program string, args []string) error {
	g.program, g.args, g.env = program, slices.Clone(args), os.Environ()
	g.dir, _ = os.Getwd()
	if g.change != nil {
		g.change(program)
	}
	return g.err
}

// TestALimitedSessionStartsWhatWasTested: the session gets the program file, the arguments,
// the variables and the working folder of its test run, with the settings that Forager puts
// first. It does not start after a test run that fails, or on another file than the tested.
func TestALimitedSessionStartsWhatWasTested(t *testing.T) {
	for _, c := range []struct {
		name, want string
		change     func(program string)
		err        error
	}{
		{name: "a pass"},
		{name: "a failed test run", want: "no pass", err: errors.New("no pass")},
		{name: "another file in its place", want: "changed while qory tested it", change: func(program string) {
			writeFor(t, program+".new", "#!/bin/sh\nexit 1\n")
			if err := os.Rename(program+".new", program); err != nil {
				t.Error(err)
			}
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			bin := t.TempDir()
			writeFor(t, filepath.Join(bin, "codex"), "#!/bin/sh\n")
			t.Setenv("PATH", bin)
			t.Chdir(t.TempDir())
			guard := &testedGuard{change: c.change, err: c.err}
			var started testedGuard
			// The verb itself gets the words as qory run and Forager put them together.
			spec, err := throughProof(session.SessionSpec{Command: "codex", Args: []string{"exec", "--model", "m", "go"}}, "codex")
			if err != nil {
				t.Fatal(err)
			}
			command, words, err := Root().Find(append([]string{"--config", "a=b"}, spec.Args...))
			if err != nil || command.Name() != "limited-session" || !walledVerb(append([]string{"--config", "a=b"}, spec.Args...)) || spec.Command != "/qory/qory" {
				t.Fatalf("%s, %v, %s", command.Name(), err, spec.Command)
			}
			err = limitedSession(t.Context(), words, func(name string) (render.HomeGuard, error) {
				if name != "codex" {
					t.Errorf("the runtime %q", name)
				}
				return guard, nil
			}, func(program string, args, env []string) error {
				err := started.Prove(t.Context(), program, args)
				started.env = env
				return err
			})
			if c.want != "" {
				if err == nil || !strings.Contains(err.Error(), c.want) || started.program != "" {
					t.Errorf("%v, started %q, want %q", err, started.program, c.want)
				}
				return
			}
			if err != nil || started.program != filepath.Join(bin, "codex") || started.program != guard.program || started.dir != guard.dir ||
				!slices.Equal(started.env, guard.env) || !slices.Equal(started.args, append([]string{"codex"}, guard.args...)) ||
				!slices.Equal(guard.args, []string{"--config", "a=b", "exec", "--model", "m", "go"}) {
				t.Errorf("%v\ntested  %q %q in %s\nstarted %q %q in %s", err, guard.program, guard.args, guard.dir, started.program, started.args, started.dir)
			}
		})
	}
}

func writeFor(t *testing.T, name, text string) {
	t.Helper()
	if err := os.WriteFile(name, []byte(text), 0o755); err != nil {
		t.Fatal(err)
	}
}
