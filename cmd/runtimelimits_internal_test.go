package cmd

import (
	"encoding/json"
	"slices"
	"testing"
	"time"

	"github.com/qoryai/qory/internal/compose"
	"github.com/qoryai/qory/internal/render"
	"github.com/qoryai/qory/internal/runtimelist"
)

// otterRuntimes is a runtime list with otter, a runtime that no qory code names, whose
// limits cap a shell call at 120000 ms through OTTER_SHELL_MS and run none in the
// background, and plain, a runtime with no limits.
const otterRuntimes = `{"version":1,"runtimes":[
	{"name":"otter","limits":{"shell_call_max_ms":120000,"shell_call_setting":"OTTER_SHELL_MS","background_calls":false}},
	{"name":"plain"}]}`

// otterList is the runtime list of [otterRuntimes].
func otterList(t *testing.T) func() ([]foragerRuntime, error) {
	t.Helper()
	list, err := runtimelist.Read([]byte(otterRuntimes))
	if err != nil {
		t.Fatal(err)
	}
	return func() ([]foragerRuntime, error) { return list, nil }
}

// TestRuntimeLimitsJoinTheInactivityLimit: qory.runtime_limits has the session's
// inactivity limit and the shell-call cap and background calls of the runtime's
// descriptor, each when it is set, false included; it is absent when none is. Claude
// Code and Codex have their descriptors' limits.
func TestRuntimeLimitsJoinTheInactivityLimit(t *testing.T) {
	for _, c := range []struct {
		runtime string
		list    func() ([]foragerRuntime, error)
		limit   time.Duration
		want    string
	}{
		{"otter", otterList(t), 0, `{"shell_call_max_ms":120000,"background_calls":false}`},
		{"otter", otterList(t), 90 * time.Minute, `{"inactivity_ms":5400000,"shell_call_max_ms":120000,"background_calls":false}`},
		{"plain", otterList(t), 0, `null`},
		{"plain", otterList(t), 90 * time.Minute, `{"inactivity_ms":5400000}`},
		{"claude", foragerList, 0, `{"shell_call_max_ms":3600000,"background_calls":true}`},
		{"codex", foragerList, 0, `{"background_calls":true}`},
	} {
		b, err := json.Marshal(runtimeLimitsIn(c.list, c.limit, c.runtime))
		if err != nil || string(b) != c.want {
			t.Errorf("%s, %v: %s (%v), want %s", c.runtime, c.limit, b, err, c.want)
		}
	}
}

// TestTheShellCallCapIsTheDescriptors: the launch gets the descriptor's cap under its
// setting's name as a fixed variable, in place of a default of the harness. A runtime
// with no cap, or with no setting for it, keeps its launch as it is. Claude Code's cap
// is BASH_MAX_TIMEOUT_MS, 3600000; Codex has none.
func TestTheShellCallCapIsTheDescriptors(t *testing.T) {
	launch := func() render.Launch {
		return render.Launch{Fixed: []string{"X=1"}, Defaults: []string{"A=1", "OTTER_SHELL_MS=5", "Z=2"}}
	}
	got := withShellCallCap(launch(), limitsIn(otterList(t), "otter"))
	if want := []string{"OTTER_SHELL_MS=120000", "X=1"}; !slices.Equal(got.Fixed, want) || !slices.Equal(got.Defaults, []string{"A=1", "Z=2"}) {
		t.Errorf("otter: fixed %q, defaults %q", got.Fixed, got.Defaults)
	}
	for _, c := range []struct {
		name string
		list func() ([]foragerRuntime, error)
	}{{"plain", otterList(t)}, {"codex", foragerList}} {
		if got := withShellCallCap(launch(), limitsIn(c.list, c.name)); !slices.Equal(got.Fixed, launch().Fixed) || !slices.Equal(got.Defaults, launch().Defaults) {
			t.Errorf("%s: %+v", c.name, got)
		}
	}
	got = withShellCallCap(render.Launch{}, limitsIn(foragerList, "claude"))
	if !slices.Equal(got.Fixed, []string{"BASH_MAX_TIMEOUT_MS=3600000"}) || got.Defaults != nil {
		t.Errorf("claude: %+v", got)
	}
}

// TestAModuleThatSetsTheCapsVariableIsRefused: for otter, a module that sets
// OTTER_SHELL_MS, in its settings or its env, is refused with the module, the place and
// the descriptor's cap; the configuration's env is not. plain has no cap, so a module may
// set any name.
func TestAModuleThatSetsTheCapsVariableIsRefused(t *testing.T) {
	for _, c := range []struct {
		runtime, from, want string
	}{
		{"otter", "module base, settings/otter/settings.json", "Remove OTTER_SHELL_MS from settings/otter/settings.json of module base.\n  Otter's runtime descriptor sets it to 120000."},
		{"otter", "module base", "Remove OTTER_SHELL_MS from env of module base.\n  Otter's runtime descriptor sets it to 120000."},
		{"otter", "configuration", ""},
		{"plain", "module base", ""},
	} {
		vars := []compose.Var{{Name: "A", Value: "1", From: "module base"}, {Name: "OTTER_SHELL_MS", Value: "5", From: c.from}}
		err := capSetByModule(vars, "Otter", limitsIn(otterList(t), c.runtime))
		switch {
		case c.want == "" && err != nil:
			t.Errorf("%s, %s: %v", c.runtime, c.from, err)
		case c.want != "" && (err == nil || err.Error() != c.want):
			t.Errorf("%s, %s: %v\nwant %s", c.runtime, c.from, err, c.want)
		}
	}
}
