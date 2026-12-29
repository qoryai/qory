package cmd

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/qoryai/forager/session"

	"github.com/qoryai/qory/internal/render"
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

// lateGuard is a guard with a short deadline.
type lateGuard struct{ render.HomeGuard }

func (lateGuard) Deadline() time.Duration { return 10 * time.Millisecond }

// TestSessionGuardRefusesACallThatItDoesNotCheckInTime: a call that never comes to its end is
// refused at the deadline of the guard, which is before the end of the hook on Codex.
func TestSessionGuardRefusesACallThatItDoesNotCheckInTime(t *testing.T) {
	rules := filepath.Join(t.TempDir(), "rules.json")
	writeFor(t, rules, "{}")
	guard, err := homeGuardOf("codex")
	if err != nil {
		t.Fatal(err)
	}
	if d := guard.Deadline(); d <= 0 || d >= 20*time.Second {
		t.Errorf("the deadline is %v, want one before the 20 seconds of the hook", d)
	}
	in, w := io.Pipe()
	defer w.Close()
	if err := checkInTime(lateGuard{guard}, rules, in); err == nil || err.Error() != textGuardLate {
		t.Errorf("got %v, want %q", err, textGuardLate)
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
