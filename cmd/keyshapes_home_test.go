package cmd_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/qoryai/forager/mask"
	"github.com/qoryai/forager/session"

	"github.com/qoryai/qory/cmd"
	"github.com/qoryai/qory/internal/secretmask"
)

// addedShapesYAML is forager.yaml's mask.shapes with one key shape that no default shape
// has, and credential_variables with a name and a prefix.
const addedShapesYAML = "mask:\n  shapes:\n    - {name: cloud-token, prefix: ck_, any_case: false, blank: false, word_start: true, alphabet: A-Za-z0-9, min: 20, max: 64}\n" +
	"credential_variables: [SHOP_TOKEN, \"CLOUD_*\"]\n"

// addedShapes is the key shapes of [addedShapesYAML].
var addedShapes = []mask.Shape{{Name: "cloud-token", Prefix: "ck_", WordStart: true, Alphabet: "A-Za-z0-9", Min: 20, Max: 64}}

// machineAdds appends lines to the machine's forager.yaml, which may not exist yet.
func machineAdds(t *testing.T, lines string) {
	t.Helper()
	file := filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "qory", "forager.yaml")
	data, err := os.ReadFile(file)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	writeFile(t, file, string(data)+lines)
}

// homeShapes is what a home has of the key shapes at a join: the bytes and mode of
// key-shapes.json, nil when there is none, and the members key_shapes and
// credential_variables of qory in its inputs.json.
type homeShapes struct {
	file        []byte
	mode        os.FileMode
	keyShapes   json.RawMessage
	credentials []string
	hasMember   bool
}

// shapesAt reads the key shapes of the home at a join.
func shapesAt(t *testing.T, home string) homeShapes {
	t.Helper()
	var h homeShapes
	path := filepath.Join(home, "key-shapes.json")
	if info, err := os.Stat(path); err == nil {
		h.mode = info.Mode().Perm()
		if h.file, err = os.ReadFile(path); err != nil {
			t.Fatal(err)
		}
	}
	inputs, err := os.ReadFile(filepath.Join(home, "inputs.json"))
	if err != nil {
		t.Fatalf("the home has no inputs.json at the join: %v", err)
	}
	q := qoryMembers(t, string(inputs))
	h.keyShapes, h.hasMember = q["key_shapes"]
	if err := json.Unmarshal(q["credential_variables"], &h.credentials); err != nil || h.credentials == nil {
		t.Errorf("qory.credential_variables is %s (%v), want a list", q["credential_variables"], err)
	}
	return h
}

// addsTheShapes checks h, the key shapes of a home of a run whose forager.yaml is
// [addedShapesYAML]: key-shapes.json has the added shapes alone, mode 0444, inputs.json names
// it by its bare name, and qory.credential_variables has the names of runtime and the
// machine's, sorted.
func (h homeShapes) addsTheShapes(t *testing.T, what string, runtime []string) {
	t.Helper()
	if string(h.file) != string(mask.ShapesJSON(addedShapes)) || h.mode != 0o444 {
		t.Errorf("%s: key-shapes.json is %q, mode %v, want the added shapes alone, mode 0444", what, h.file, h.mode)
	}
	if string(h.keyShapes) != `"key-shapes.json"` {
		t.Errorf("%s: qory.key_shapes is %s, want \"key-shapes.json\"", what, h.keyShapes)
	}
	for _, name := range append([]string{"SHOP_TOKEN", "CLOUD_*"}, runtime...) {
		if !slices.Contains(h.credentials, name) {
			t.Errorf("%s: qory.credential_variables %v lacks %s", what, h.credentials, name)
		}
	}
	if !slices.IsSorted(h.credentials) {
		t.Errorf("%s: qory.credential_variables %v is not sorted", what, h.credentials)
	}
}

// claudeCredentials are names of the variables of Claude Code's credentials, and
// claudeCredentialsMember the member credential_variables of qory, after a comma, that a
// session on Claude Code gets on a machine that adds none.
var claudeCredentials = []string{"ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN", "CLAUDE_CODE_OAUTH_TOKEN"}

const claudeCredentialsMember = `,"credential_variables":["ANTHROPIC_API_KEY","ANTHROPIC_AUTH_TOKEN","CLAUDE_CODE_OAUTH_TOKEN"]`

// sessionMembers is the members runtime, model, agent_models, parsers_path and
// code_grammars of qory, after a comma, of a session on runtime with model, "" for none,
// whose harness has no agent with a mapped tier.
// claudeLimits is the member qory.runtime_limits of a session of Claude Code with no
// inactivity limit: the limits of Claude Code's descriptor.
const claudeLimits = `,"runtime_limits":{"shell_call_max_ms":3600000,"background_calls":true}`

func sessionMembers(runtime, model string) string {
	members := `,"runtime":"` + runtime + `"`
	if model != "" {
		members += `,"model":"` + model + `"`
	}
	return members + `,"agent_models":{},"parsers_path":"/opt/qory/parsers/node_modules","code_grammars":"/opt/qory/parsers/grammars"`
}

// TestAPersonsRunGetsTheKeyShapesThatTheMachineAdds is a person's unwalled run. With mask.shapes
// and credential_variables in forager.yaml, the home has key-shapes.json while the agent runs,
// inputs.json names it and lists Claude Code's names and the machine's, and the file is gone
// after the run. With no forager.yaml, the home has no key-shapes.json, inputs.json has no
// qory.key_shapes, and qory.credential_variables has Claude Code's names alone.
func TestAPersonsRunGetsTheKeyShapesThatTheMachineAdds(t *testing.T) {
	for name, adds := range map[string]bool{"shapes added": true, "no forager.yaml": false} {
		t.Run(name, func(t *testing.T) {
			root, _ := committedFixture(t)
			home := filepath.Join(root, ".qory", "harness")
			if adds {
				machineAdds(t, addedShapesYAML)
			}
			var got homeShapes
			agentInCopy(t, func(s session.SessionSpec) { got = shapesAt(t, s.HarnessHome) })
			out, err := run(t, "run", "claude", "--wall", "none", "--", "-p", "hi")
			if err != nil {
				t.Fatalf("%v (exit %d)\n%s", err, cmd.ExitCode(err), out)
			}
			if adds {
				got.addsTheShapes(t, "the run", claudeCredentials)
			} else {
				if got.file != nil || got.hasMember {
					t.Errorf("a machine that adds no shape: key-shapes.json is %q and qory.key_shapes %s, want neither", got.file, got.keyShapes)
				}
				if !slices.Equal(got.credentials, slices.Sorted(slices.Values(got.credentials))) || slices.Contains(got.credentials, "SHOP_TOKEN") {
					t.Errorf("qory.credential_variables is %v, want Claude Code's names alone, sorted", got.credentials)
				}
				for _, want := range claudeCredentials {
					if !slices.Contains(got.credentials, want) {
						t.Errorf("qory.credential_variables %v lacks %s", got.credentials, want)
					}
				}
			}
			if _, err := os.Lstat(filepath.Join(home, "key-shapes.json")); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("the home has key-shapes.json after the run: %v", err)
			}
		})
	}
}

// TestEachSessionGetsTheKeyShapesAndItsRuntimesCredentials is a run from a run code of two
// sessions, claude then codex, with --home, on a machine whose forager.yaml adds a key shape
// and two credential names: each session's home has key-shapes.json and inputs.json names it,
// session 1 lists Claude Code's names and session 2 the machine's and none of Claude Code's.
// The file of session 1 does not stop session 2, and the given home has none after the run.
func TestEachSessionGetsTheKeyShapesAndItsRuntimesCredentials(t *testing.T) {
	sessions := map[int]homeShapes{}
	r := runLoop(t, loopSetup{
		forager: addedShapesYAML,
		answers: []string{laterAnswer(2, "codex", "example-provider-2", 30)},
		joined:  func(n int, spec session.SessionSpec) { sessions[n] = shapesAt(t, spec.HarnessHome) },
	})
	if r.err != nil || len(r.joins) != 2 {
		t.Fatalf("%d joins, %v (exit %d)\n%s", len(r.joins), r.err, cmd.ExitCode(r.err), r.out)
	}
	sessions[1].addsTheShapes(t, "session 1", claudeCredentials)
	sessions[2].addsTheShapes(t, "session 2", nil)
	for _, name := range claudeCredentials {
		if slices.Contains(sessions[2].credentials, name) {
			t.Errorf("session 2 on codex has Claude Code's %s in %v", name, sessions[2].credentials)
		}
	}
	found, _ := filepath.Glob(filepath.Join(r.home, "*", "key-shapes.json"))
	if len(found) != 0 {
		t.Errorf("the given home has %v after the run, want no key-shapes.json", found)
	}
}

// TestEachSessionListsTheRunsSessionSecretsAsCredentials is a run from a run code of two
// sessions, claude then codex, on a machine whose forager.yaml adds two credential names.
// With session secrets in the run configuration, each session's qory.credential_variables
// has their names beside the runtime's and the machine's, sorted, each once; with none, it
// has the runtime's and the machine's alone.
func TestEachSessionListsTheRunsSessionSecretsAsCredentials(t *testing.T) {
	machine := []string{"CLOUD_*", "SHOP_TOKEN"}
	for name, secrets := range map[string][]string{"session secrets": {"ANTHROPIC_API_KEY", "SIGNING_KEY"}, "none": nil} {
		t.Run(name, func(t *testing.T) {
			sessions := map[int]homeShapes{}
			r := runLoop(t, loopSetup{
				forager: addedShapesYAML,
				answers: []string{laterAnswer(2, "codex", "example-provider-2", 30)},
				nowhere: func(n *cmd.Nowhere) { n.SessionSecrets = secrets },
				joined:  func(n int, spec session.SessionSpec) { sessions[n] = shapesAt(t, spec.HarnessHome) },
			})
			if r.err != nil || len(r.joins) != 2 {
				t.Fatalf("%d joins, %v (exit %d)\n%s", len(r.joins), r.err, cmd.ExitCode(r.err), r.out)
			}
			want := slices.Compact(slices.Sorted(slices.Values(slices.Concat(claudeCredentials, machine, secrets))))
			if got := sessions[1].credentials; !slices.Equal(got, want) {
				t.Errorf("session 1: qory.credential_variables is %v, want %v", got, want)
			}
			got := sessions[2].credentials
			for _, n := range slices.Concat(machine, secrets) {
				if !slices.Contains(got, n) {
					t.Errorf("session 2: qory.credential_variables %v lacks %s", got, n)
				}
			}
			if secrets == nil && slices.Contains(got, "SIGNING_KEY") {
				t.Errorf("session 2 of a run with no session secrets: qory.credential_variables is %v", got)
			}
			if !slices.IsSorted(got) || len(slices.Compact(slices.Clone(got))) != len(got) {
				t.Errorf("session 2: qory.credential_variables %v is not sorted with each once", got)
			}
		})
	}
}

// TestARunFromARunCodeGetsTheKeyShapesInItsHome is a run from a run code with no --home, on a
// machine that adds a key shape: the home that qory makes for the run has key-shapes.json at
// the join, mode 0444, inputs.json names it, and the home is gone after the run.
func TestARunFromARunCodeGetsTheKeyShapesInItsHome(t *testing.T) {
	var home string
	var got homeShapes
	r := codeHarness{
		perRunHome: true,
		before: func() []string {
			machineAdds(t, addedShapesYAML)
			return nil
		},
		joined: func(s session.SessionSpec) {
			home = s.HarnessHome
			got = shapesAt(t, s.HarnessHome)
		},
	}.run(t)
	if !errors.Is(r.err, cmd.ErrJoinedNowhere) || !r.joined {
		t.Fatalf("%v (exit %d), want the join\n%s", r.err, cmd.ExitCode(r.err), r.out)
	}
	if filepath.Base(home) != keyRunID {
		t.Errorf("the home is %s, want the folder %s", home, keyRunID)
	}
	got.addsTheShapes(t, "the run", claudeCredentials)
	if _, err := os.Lstat(home); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the home stays after the run: %v", err)
	}
}

// TestARunWhoseHomeHasAKeyShapesFileStops is a run with --home, on a machine that adds a key
// shape, where a key-shapes.json appears in the composed home before qory writes the file, or
// the home becomes read-only: a run from a run code stops with the fix for a work item, and a
// person's run with the fix for the person, each with exit 1 before the join. A file that
// appeared stays as it was, and the home has no inputs.json.
func TestARunWhoseHomeHasAKeyShapesFileStops(t *testing.T) {
	type meanwhile func(t *testing.T, home string)
	appears := func(t *testing.T, home string) { writeFile(t, filepath.Join(home, "key-shapes.json"), "{}\n") }
	readOnly := func(t *testing.T, home string) {
		if err := os.Chmod(home, 0o555); err != nil {
			t.Fatal(err)
		}
	}
	cases := []struct {
		name   string
		change meanwhile
		code   string
		person string
		left   string
	}{
		{"a file appears", appears,
			"Remove key-shapes.json from the home or omit --home and harness.home, then take the work item in again.\nThe home %s has key-shapes.json, where qory writes the run's files. With no --home or harness.home, a run gets a home for that run alone; the code is used",
			"Remove key-shapes.json from the harness home, then run the command again.\nThe home %s has key-shapes.json, where qory writes the run's files.",
			"{}\n"},
		{"the home is read-only", readOnly,
			"Make the run's home writable for qory, then take the work item in again in Qory Apiary.\nWriting the run's files to %s/key-shapes.json failed: ",
			"Make the harness home writable for you, then run the command again.\nWriting the run's files to %s/key-shapes.json failed: ",
			""},
	}
	for _, c := range cases {
		t.Run(c.name+", run code", func(t *testing.T) {
			if c.left == "" && os.Geteuid() == 0 {
				t.Skip("root writes to a read-only folder")
			}
			given := filepath.Join(tempDir(t), "homes")
			var home string
			t.Cleanup(cmd.BeforeInstallStandIn(func() {
				homes, err := filepath.Glob(filepath.Join(given, "*", "claude"))
				if err != nil || len(homes) != 1 {
					t.Errorf("the composed homes are %v (%v), want one", homes, err)
					return
				}
				home = filepath.Dir(homes[0])
				t.Cleanup(func() { _ = os.Chmod(home, 0o755) })
				c.change(t, home)
			}))
			r := codeHarness{before: func() []string {
				machineAdds(t, addedShapesYAML)
				return []string{"--home", given}
			}}.run(t)
			if r.joined || cmd.ExitCode(r.err) != 1 {
				t.Fatalf("%v (exit %d), joined %v, want exit 1 before the join\n%s", r.err, cmd.ExitCode(r.err), r.joined, r.out)
			}
			wants(t, r.err.Error(), fmt.Sprintf(c.code, home))
			lacks(t, r.err.Error(), "run the command again")
			leftAsItWas(t, home, c.left)
		})
		t.Run(c.name+", a person's run", func(t *testing.T) {
			if c.left == "" && os.Geteuid() == 0 {
				t.Skip("root writes to a read-only folder")
			}
			root, _, _ := localProgramCheckout(t)
			home := filepath.Join(root, ".qory", "harness")
			machineAdds(t, addedShapesYAML)
			t.Cleanup(func() { _ = os.Chmod(home, 0o755) })
			t.Cleanup(cmd.BeforeInstallStandIn(func() { c.change(t, home) }))
			joined := false
			agentInCopy(t, func(session.SessionSpec) { joined = true })
			out, err := run(t, "run", "claude", "--wall", "none", "--", "-p", "hi")
			if cmd.ExitCode(err) != 1 || joined {
				t.Fatalf("%v (exit %d), joined %v, want exit 1 before the join\n%s", err, cmd.ExitCode(err), joined, out)
			}
			wants(t, err.Error(), fmt.Sprintf(c.person, home))
			lacks(t, out+err.Error(), "the code is used", "work item")
			leftAsItWas(t, home, c.left)
		})
	}
}

// leftAsItWas fails the test when home has an inputs.json, or a key-shapes.json other than
// left, "" for none.
func leftAsItWas(t *testing.T, home, left string) {
	t.Helper()
	if data, _ := os.ReadFile(filepath.Join(home, "key-shapes.json")); string(data) != left {
		t.Errorf("key-shapes.json in the home is %q after the run, want %q", data, left)
	}
	if _, err := os.Lstat(filepath.Join(home, "inputs.json")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the home has inputs.json after the stop: %v", err)
	}
}

// TestARunKeepsTheKeyShapesItReadFirst is a person's run on a machine whose forager.yaml
// adds a key shape, and mask.shapes changed in the file after the run read it, before
// the compose of its session: the run goes on with the shapes it read first. While the
// agent runs, the process's mask list replaces a key of the first shape and leaves one of
// the shape the file has then, and the session's home has the first in key-shapes.json.
func TestARunKeepsTheKeyShapesItReadFirst(t *testing.T) {
	committedFixture(t)
	machineAdds(t, addedShapesYAML)
	file := filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "qory", "forager.yaml")
	changed := false
	t.Cleanup(cmd.SetBeforeStartGateway(func() {
		writeFile(t, file, strings.Replace(addedShapesYAML, "cloud-token, prefix: ck_", "cloud-session, prefix: cs_", 1))
		changed = true
	}))
	const firstKey, laterKey = "ck_A1b2C3d4E5f6G7h8I9j0K1l2", "cs_A1b2C3d4E5f6G7h8I9j0K1l2"
	var got homeShapes
	var masked string
	agentInCopy(t, func(s session.SessionSpec) {
		got = shapesAt(t, s.HarnessHome)
		masked = secretmask.Default().Replace(firstKey + " " + laterKey)
	})
	out, err := run(t, "run", "claude", "--wall", "none", "--", "-p", "hi")
	if err != nil {
		t.Fatalf("%v (exit %d)\n%s", err, cmd.ExitCode(err), out)
	}
	if !changed {
		t.Fatal("the run started no gateway, so mask.shapes did not change during the run")
	}
	if want := "*** " + laterKey; masked != want {
		t.Errorf("the run's mask list made %q, want %q", masked, want)
	}
	got.addsTheShapes(t, "the run", claudeCredentials)
}
