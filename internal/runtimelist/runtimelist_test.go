package runtimelist_test

import (
	"io/fs"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/qoryai/forager/contracts"
	"github.com/qoryai/qory/internal/runtimelist"
)

// TestForagersListReads is Forager's runtime list as qory reads it: Claude Code's and
// Codex's folders of system settings, protected folders and variable prefixes, a
// denied name of each, and an install block and limits for each. The runtimeinstall
// tests and the cmd limits tests read what the blocks and the limits hold.
func TestForagersListReads(t *testing.T) {
	b, err := fs.ReadFile(contracts.FS, "runtimes.json")
	if err != nil {
		t.Fatal(err)
	}
	got, err := runtimelist.Read(b)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]runtimelist.Runtime{
		"claude": {Name: "claude", Title: "Claude Code", SystemConfig: []string{"/etc/claude-code"}, ProtectedFolders: []string{".claude"}, EnvPrefixes: []string{"CLAUDE_", "ANTHROPIC_"}},
		"codex":  {Name: "codex", Title: "Codex", SystemConfig: []string{"/etc/codex"}, ProtectedFolders: []string{".codex"}, EnvPrefixes: []string{"CODEX_"}},
	}
	denied := map[string]string{"claude": "BUN_OPTIONS", "codex": "OPENAI_BASE_URL"}
	if len(got) != len(want) {
		t.Fatalf("%d runtimes, want %d: %+v", len(got), len(want), got)
	}
	for _, rt := range got {
		if !slices.Contains(rt.Denies, denied[rt.Name]) {
			t.Errorf("%s denies %v, without %s", rt.Name, rt.Denies, denied[rt.Name])
		}
		if rt.Install == nil || rt.Limits == nil {
			t.Errorf("%s has install %v and limits %v, want both", rt.Name, rt.Install, rt.Limits)
		}
		rt.Denies, rt.Fixed, rt.AgentVariables, rt.Install, rt.Limits = nil, nil, nil, nil, nil
		if !reflect.DeepEqual(rt, want[rt.Name]) {
			t.Errorf("%+v, want %+v", rt, want[rt.Name])
		}
	}
}

// TestRuntimesAreReadByTheRuleOfTheContract reads runtime lists: a runtime object with
// a member qory does not read loads, and a must_understand of members qory reads is
// met. A must_understand that lists another member is an error with the runtime's
// place. A fixed member in another case, before or after the defined one, never fills
// it.
func TestRuntimesAreReadByTheRuleOfTheContract(t *testing.T) {
	for _, c := range []struct {
		name, runtime, want string
	}{
		{"an unknown member", `{"name":"claude","fixed":{"A":"1"},"zz":{"x":1}}`, ""},
		{"must understand what qory reads", `{"name":"claude","fixed":{"A":"1"},"must_understand":["/name","/fixed/A","/system_config"]}`, ""},
		{"a variant before", `{"FIXED":{"A":"2"},"name":"claude","fixed":{"A":"1"}}`, ""},
		{"a variant after", `{"name":"claude","fixed":{"A":"1"},"Fixed":{"A":"2"}}`, ""},
		{"must understand an unknown member", `{"name":"claude","fixed":{"A":"1"},"zz":1,"must_understand":["/zz"]}`, `runtimes.json: runtime 2: use a reader that defines "/zz"`},
		{"must understand a scheme", `{"name":"claude","fixed":{"A":"1"},"model":{"keys":[{"auth":{"scheme":"zz"}}]},"must_understand":["/model/keys/0/auth/scheme"]}`, `runtime 2: use a reader that defines "/model/keys/0/auth/scheme"`},
		{"must_understand of another shape", `{"name":"claude","fixed":{"A":"1"},"must_understand":"/name"}`, "runtime 2: set must_understand to a list of JSON Pointers"},
	} {
		list, err := runtimelist.Read([]byte(`{"version":1,"runtimes":[{"name":"codex"},` + c.runtime + `]}`))
		switch {
		case c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want)):
			t.Errorf("%s: %v, want %q", c.name, err, c.want)
		case c.want == "" && err != nil:
			t.Errorf("%s: %v", c.name, err)
		case c.want == "" && (len(list) != 2 || list[1].Name != "claude" || !reflect.DeepEqual(list[1].Fixed, map[string]string{"A": "1"})):
			t.Errorf("%s: %+v", c.name, list)
		}
	}
}

// TestEncodeReadsBack is a run's runtimes encoded and read again: the same list.
func TestEncodeReadsBack(t *testing.T) {
	list := []runtimelist.Runtime{{Name: "gemini", Title: "Gemini CLI", SystemConfig: []string{"/etc/gemini-cli"}, EnvPrefixes: []string{"GEMINI_"}, Denies: []string{"GOOGLE_GEMINI_BASE_URL"}}}
	b, err := runtimelist.Encode(list)
	if err != nil {
		t.Fatal(err)
	}
	got, err := runtimelist.Read(b)
	if err != nil || !reflect.DeepEqual(got, list) {
		t.Errorf("Read(Encode) = %+v, %v; want %+v", got, err, list)
	}
}
