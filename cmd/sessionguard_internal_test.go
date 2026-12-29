package cmd

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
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
