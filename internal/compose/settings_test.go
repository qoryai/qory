package compose_test

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/qoryai/qory/internal/compose"
	"github.com/qoryai/qory/internal/config"
	"github.com/qoryai/qory/internal/prebuild"
	"github.com/qoryai/qory/internal/stack"
)

// writeTree writes a checkout under a fresh temporary directory and returns it. A key ending
// in "/" is an empty directory; every other key is a file holding its value.
func writeTree(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	// A module directory named in files gets a manifest named after it, unless the test
	// writes one itself.
	for name := range files {
		if rest, ok := strings.CutPrefix(name, "modules/"); ok {
			module, _, _ := strings.Cut(rest, "/")
			manifest := "modules/" + module + "/qory-module.yaml"
			if _, ok := files[manifest]; !ok && module != "" {
				files[manifest] = "apiVersion: qory.dev/v1alpha1\nname: " + module + "\n"
			}
		}
	}
	for name, body := range files {
		path := filepath.Join(dir, name)
		if strings.HasSuffix(name, "/") {
			if err := os.MkdirAll(path, 0o755); err != nil {
				t.Fatal(err)
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// loadFor reads the stack at path and sets the target a checkout's document would give
// it, since a stack file carries none: the runtimes named, and no model.
func loadFor(path string, runtimes ...string) (*stack.Stack, error) {
	p, err := stack.Load(path)
	if err != nil {
		return nil, err
	}
	p.Target = stack.Target{Runtimes: runtimes}
	return p, nil
}

// composeTree loads the stack of a written checkout and composes it for claude. The stack
// is named by its absolute path, so the test needs no working directory of its own.
func composeTree(t *testing.T, files map[string]string) (*compose.Result, error) {
	t.Helper()
	return composeTreeFor(t, files, "claude")
}

// composeTreeFor is composeTree for the given runtimes.
func composeTreeFor(t *testing.T, files map[string]string, runtimes ...string) (*compose.Result, error) {
	t.Helper()
	dir := writeTree(t, files)
	p, err := loadFor(filepath.Join(dir, stack.FileName), runtimes...)
	if err != nil {
		return nil, err
	}
	return compose.Compose(p)
}

// twoModules is a stack over modules a and b, in that order.
const twoModules = `apiVersion: qory.dev/v1alpha1
modules:
  - name: a
    source:
      path: modules/a
  - name: b
    source:
      path: modules/b
`

// jsonValue decodes a JSON document into the types the merge works on.
func jsonValue(t *testing.T, doc string) map[string]any {
	t.Helper()
	var v map[string]any
	if err := json.Unmarshal([]byte(doc), &v); err != nil {
		t.Fatal(err)
	}
	return v
}

// TestSettingsMergeTwoModulesIntoOneTargetFile concatenates permissions without a duplicate,
// concatenates hooks, merges env and a nested map key by key, and keeps a list the
// second module repeats unchanged.
func TestSettingsMergeTwoModulesIntoOneTargetFile(t *testing.T) {
	res, err := composeTree(t, map[string]string{
		stack.FileName: twoModules,
		"modules/a/settings/claude/settings.json": `{
			"permissions": {"allow": ["Bash(git status:*)", "Read"], "deny": ["Bash(rm:*)"]},
			"hooks": {"PreToolUse": [{"matcher": "Bash"}]},
			"env": {"QORY_A": "a", "SHARED": "a"},
			"model": "opus",
			"nested": {"deep": {"one": 1}},
			"other": ["a"]
		}`,
		"modules/b/settings/claude/settings.json": `{
			"permissions": {"allow": ["Read", "Bash(git diff:*)"]},
			"hooks": {"PreToolUse": [{"matcher": "Write"}]},
			"env": {"QORY_B": "b", "SHARED": "a"},
			"nested": {"deep": {"two": 2}},
			"other": ["a"]
		}`,
	})
	if err != nil {
		t.Fatal(err)
	}
	want := jsonValue(t, `{
		"permissions": {"allow": ["Bash(git status:*)", "Read", "Bash(git diff:*)"], "deny": ["Bash(rm:*)"]},
		"hooks": {"PreToolUse": [{"matcher": "Bash"}, {"matcher": "Write"}]},
		"env": {"QORY_A": "a", "QORY_B": "b", "SHARED": "a"},
		"model": "opus",
		"nested": {"deep": {"one": 1, "two": 2}},
		"other": ["a"]
	}`)
	got := res.Settings["claude"]["settings.json"]
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("settings:\n%s\nwant:\n%s", indent(t, got), indent(t, want))
	}
}

// TestSettingsFilesAreSorted lists the target files a runtime's modules contributed to, and
// nothing for a runtime no module wrote for.
func TestSettingsFilesAreSorted(t *testing.T) {
	res, err := composeTree(t, map[string]string{
		stack.FileName: twoModules,
		"modules/a/settings/claude/settings.json": "{}",
		"modules/a/settings/claude/mcp.json":      "{}",
		"modules/b/settings/claude/agents.json":   "{}",
		"modules/b/settings/claude/settings.json": "{}",
		"modules/b/settings/codex/config.toml":    "\n",
	})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"agents.json", "mcp.json", "settings.json"}
	if got := res.SettingsFiles("claude"); !reflect.DeepEqual(got, want) {
		t.Fatalf("files %v, want %v", got, want)
	}
	if got := res.SettingsFiles("codex"); !reflect.DeepEqual(got, []string{"config.toml"}) {
		t.Fatalf("codex files %v", got)
	}
	if got := res.SettingsFiles("gemini"); got != nil {
		t.Fatalf("gemini files %v, want none", got)
	}
}

// TestSettingsForSubstitutesTheHarnessHome rewrites every "$QORY_HARNESS_HOME" in a string,
// inside a map and inside a list, and leaves the merged settings themselves alone.
func TestSettingsForSubstitutesTheHarnessHome(t *testing.T) {
	res, err := composeTree(t, map[string]string{
		stack.FileName: twoModules,
		"modules/a/settings/claude/settings.json": `{
			"hooks": {"PreToolUse": [{"command": "$QORY_HARNESS_HOME/hooks/pre.sh"}]},
			"env": {"QORY_HARNESS_HOME": "$QORY_HARNESS_HOME"},
			"paths": ["$QORY_HARNESS_HOME/skills", "plain"],
			"count": 1
		}`,
		"modules/b/": "",
	})
	if err != nil {
		t.Fatal(err)
	}
	home := "/checkout/.qory/harness"
	got := res.SettingsFor("claude", "settings.json", home)
	want := jsonValue(t, `{
		"hooks": {"PreToolUse": [{"command": "`+home+`/hooks/pre.sh"}]},
		"env": {"QORY_HARNESS_HOME": "`+home+`"},
		"paths": ["`+home+`/skills", "plain"],
		"count": 1
	}`)
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("settings:\n%s\nwant:\n%s", indent(t, got), indent(t, want))
	}
	merged := res.Settings["claude"]["settings.json"]["env"].(map[string]any)
	if merged["QORY_HARNESS_HOME"] != "$QORY_HARNESS_HOME" {
		t.Fatalf("the merged settings were rewritten: %v", merged)
	}
	empty := res.SettingsFor("claude", "mcp.json", home)
	if empty == nil || len(empty) != 0 {
		t.Fatalf("a file no module contributed to is %v, want an empty map", empty)
	}
}

// nodeFragment is a settings fragment that starts a hook with $QORY_NODE: in the exec
// form, with the script and Claude Code's ${CLAUDE_PROJECT_DIR} in args, and in a command
// string of the kind another runtime takes.
const nodeFragment = `{"hooks": {"Stop": [{"hooks": [
	{"type": "command", "command": "$QORY_NODE", "args": ["$QORY_HARNESS_HOME/modules/a/hooks/stop.cjs", "${QORY_HARNESS_HOME}/x", "${CLAUDE_PROJECT_DIR}"]},
	{"type": "command", "command": "env -i $QORY_NODE $QORY_HARNESS_HOME/modules/a/hooks/stop.cjs"}
]}]}}`

// TestSettingsForWritesNodesPath is $QORY_NODE in a settings fragment: a run with no wall
// gets the node on the PATH, a walled run the image's /usr/local/bin/node, also with no
// node on the PATH, each as a bare path, in command and in each element of args, as
// $QORY_HARNESS_HOME is. ${CLAUDE_PROJECT_DIR}, which Claude Code fills in, stays as
// written.
func TestSettingsForWritesNodesPath(t *testing.T) {
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "node"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	empty := t.TempDir()
	home := "/checkout/.qory/harness"
	for _, c := range []struct {
		name       string
		walled     bool
		path, node string
	}{
		{"no wall", false, bin, filepath.Join(bin, "node")},
		{"walled", true, bin, "/usr/local/bin/node"},
		{"walled, no node on the PATH", true, empty, "/usr/local/bin/node"},
	} {
		t.Setenv("PATH", c.path)
		dir := writeTree(t, map[string]string{
			stack.FileName: twoModules,
			"modules/a/settings/claude/settings.json": nodeFragment,
			"modules/b/": "",
		})
		p, err := loadFor(filepath.Join(dir, stack.FileName), "claude")
		if err != nil {
			t.Fatal(err)
		}
		res, err := compose.ComposeWith(p, compose.Options{Walled: c.walled})
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		got := res.SettingsFor("claude", "settings.json", home)
		want := jsonValue(t, `{"hooks": {"Stop": [{"hooks": [
			{"type": "command", "command": "`+c.node+`", "args": ["`+home+`/modules/a/hooks/stop.cjs", "`+home+`/x", "${CLAUDE_PROJECT_DIR}"]},
			{"type": "command", "command": "env -i `+c.node+` `+home+`/modules/a/hooks/stop.cjs"}
		]}]}}`)
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s: settings:\n%s\nwant:\n%s", c.name, indent(t, got), indent(t, want))
		}
	}
}

// TestTheWalledNodeIsThePrebuilds is the walled run's node: the path where qory's prebuild
// puts node in an image that has none.
func TestTheWalledNodeIsThePrebuilds(t *testing.T) {
	if compose.WalledNode != prebuild.NodePath {
		t.Errorf("the walled node is %s, want prebuild's %s", compose.WalledNode, prebuild.NodePath)
	}
}

// TestComposeLooksForNodeOnlyForQoryNode is a run with no wall and no node on the PATH: a
// fragment with $QORY_NODE stops the compose with the error of the search, and one
// without composes.
func TestComposeLooksForNodeOnlyForQoryNode(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	if _, err := composeTree(t, map[string]string{
		stack.FileName: twoModules,
		"modules/a/settings/claude/settings.json": nodeFragment,
		"modules/b/": "",
	}); !errors.Is(err, exec.ErrNotFound) {
		t.Errorf("the compose returned %v, want node not found", err)
	}
	res, err := composeTree(t, map[string]string{
		stack.FileName: twoModules,
		"modules/a/settings/claude/settings.json": `{"hooks": {"Stop": [{"hooks": [{"type": "command", "command": "$QORY_HARNESS_HOME/hooks/stop.sh"}]}]}}`,
		"modules/b/": "",
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.Node != "" {
		t.Errorf("the compose found node %q, want none", res.Node)
	}
}

// TestSettingsMergeATomlFragment reads a TOML fragment for the runtime that takes one, with
// its array of tables turned into the list the merge works on.
func TestSettingsMergeATomlFragment(t *testing.T) {
	res, err := composeTreeFor(t, map[string]string{
		stack.FileName: `apiVersion: qory.dev/v1alpha1
modules:
  - name: a
    source:
      path: modules/a
  - name: b
    source:
      path: modules/b
`,
		"modules/a/settings/codex/config.toml": "model = \"gpt-5\"\n\n[permissions]\nallow = [\"read\", \"write\"]\n\n[[hooks]]\nmatcher = \"Bash\"\n\n[stacks.review]\nmodel = \"o3\"\n",
		"modules/b/settings/codex/config.toml": "[permissions]\nallow = [\"write\", \"exec\"]\n\n[[hooks]]\nmatcher = \"Write\"\n\n[stacks.ship]\nmodel = \"gpt-5\"\n",
	}, "codex")
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]any{
		"model":       "gpt-5",
		"permissions": map[string]any{"allow": []any{"read", "write", "exec"}},
		"hooks": []any{
			map[string]any{"matcher": "Bash"},
			map[string]any{"matcher": "Write"},
		},
		"stacks": map[string]any{
			"review": map[string]any{"model": "o3"},
			"ship":   map[string]any{"model": "gpt-5"},
		},
	}
	got := res.Settings["codex"]["config.toml"]
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("settings:\n%#v\nwant:\n%#v", got, want)
	}
}

// TestSettingsRefuseAFragmentQoryCannotRead covers an extension that is neither .json nor
// .toml, and a fragment that does not parse. Every message names the module and the file.
func TestSettingsRefuseAFragmentQoryCannotRead(t *testing.T) {
	cases := []struct {
		name string
		file string
		body string
		want string
	}{
		{"another extension", "settings.yaml", "model: opus\n", "Rename the settings fragment of module a to end in .json or .toml."},
		{"broken json", "settings.json", "{\n", "Correct the JSON in the settings fragment of module a.\n  unexpected end of JSON input"},
		{"broken toml", "settings.toml", "model = \n", "Correct the TOML in the settings fragment of module a.\n  toml: line 1"},
		{"a json list", "settings.json", "[]\n", "Correct the JSON in the settings fragment of module a.\n  json: cannot unmarshal array into Go value"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, err := composeTree(t, map[string]string{
				stack.FileName:                        twoModules,
				"modules/a/settings/claude/" + c.file: c.body,
				"modules/b/":                          "",
			})
			if err == nil {
				t.Fatalf("read %s without an error", c.file)
			}
			if !strings.HasPrefix(err.Error(), c.want) {
				t.Fatalf("error %q does not start with %q", err, c.want)
			}
			if !strings.HasSuffix(err.Error(), c.file+".") {
				t.Fatalf("error %q does not end with the file %q", err, c.file)
			}
		})
	}
}

// readRules is Codex execpolicy rules in the shape of a harness's
// settings/codex/read-access.rules: forbidden rules and no allow rule.
const readRules = `# The shell rules of a read run on Codex.
prefix_rule(pattern=["rm"], decision="forbidden", justification="read run: rm deletes or moves files")
prefix_rule(pattern=["git", "push"], decision="forbidden", justification="read run: git push reaches the network")
`

// TestCodexReadRulesAreKeptForTheRun composes settings/codex/read-access.rules from two
// modules: compose merges neither into config.toml or any other target file, and keeps
// both, joined in module order, each ending in a newline, for a read run.
func TestCodexReadRulesAreKeptForTheRun(t *testing.T) {
	res, err := composeTree(t, map[string]string{
		stack.FileName: twoModules,
		"modules/a/settings/codex/read-access.rules": readRules,
		"modules/a/settings/codex/config.toml":       "model = \"o3\"\n",
		"modules/b/settings/codex/read-access.rules": `prefix_rule(pattern=["curl"], decision="forbidden")`,
	})
	if err != nil {
		t.Fatal(err)
	}
	if want := readRules + "prefix_rule(pattern=[\"curl\"], decision=\"forbidden\")\n"; string(res.CodexReadRules) != want {
		t.Errorf("read rules:\n%s\nwant:\n%s", res.CodexReadRules, want)
	}
	if got := res.SettingsFiles("codex"); !reflect.DeepEqual(got, []string{"config.toml"}) {
		t.Errorf("codex target files %v, want only config.toml", got)
	}
}

// TestCodexReadRulesAreNoneWithoutTheFile leaves CodexReadRules nil for a harness that
// ships no settings/codex/read-access.rules.
func TestCodexReadRulesAreNoneWithoutTheFile(t *testing.T) {
	res, err := composeTree(t, map[string]string{
		stack.FileName:                         twoModules,
		"modules/a/settings/codex/config.toml": "model = \"o3\"\n",
		"modules/b/":                           "",
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.CodexReadRules != nil {
		t.Errorf("read rules %q, want none", res.CodexReadRules)
	}
}

// TestAnExtendingModuleMayShipCodexReadRules is an extending module with
// settings/codex/read-access.rules, under a base stack that lets an extending module set
// no setting: the rules set no key, so the compose keeps them.
func TestAnExtendingModuleMayShipCodexReadRules(t *testing.T) {
	isolateAll(t)
	dir := writeTree(t, map[string]string{
		"base/" + stack.FileName:                         "apiVersion: qory.dev/v1alpha1\nname: core\nextending:\n  kinds: [skills]\nmodules:\n  - name: a\n    source:\n      path: modules/a\n",
		"base/modules/a/qory-module.yaml":                "apiVersion: qory.dev/v1alpha1\nname: a\n",
		"app/" + config.FileName:                         "apiVersion: qory.dev/v1alpha1\nharness:\n  extends: {path: ../base}\n  target:\n    runtime: codex\n  modules:\n    - name: b\n",
		"app/modules/b/qory-module.yaml":                 "apiVersion: qory.dev/v1alpha1\nname: b\n",
		"app/modules/b/settings/codex/read-access.rules": readRules,
	})
	p, err := config.Compose(filepath.Join(dir, "app", config.FileName))
	if err != nil {
		t.Fatal(err)
	}
	merged, base, err := compose.LoadBase(p, "", compose.Options{})
	if err != nil {
		t.Fatal(err)
	}
	res, err := compose.ComposeWith(merged, compose.Options{Base: base})
	if err != nil {
		t.Fatal(err)
	}
	if string(res.CodexReadRules) != readRules {
		t.Errorf("read rules %q, want %q", res.CodexReadRules, readRules)
	}
}

// TestSettingsRefuseAnotherRulesFile accepts read-access.rules only under codex: another
// .rules name, and the same name under another runtime, are refused with the text of any
// other extension.
func TestSettingsRefuseAnotherRulesFile(t *testing.T) {
	for _, file := range []string{"codex/default.rules", "codex/read-access.rule", "claude/read-access.rules"} {
		t.Run(file, func(t *testing.T) {
			_, err := composeTree(t, map[string]string{
				stack.FileName:               twoModules,
				"modules/a/settings/" + file: readRules,
				"modules/b/":                 "",
			})
			want := "Rename the settings fragment of module a to end in .json or .toml.\n  The file is "
			if err == nil || !strings.HasPrefix(err.Error(), want) || !strings.HasSuffix(err.Error(), "/modules/a/settings/"+file+".") {
				t.Fatalf("error %v, want the refusal of any other extension for settings/%s", err, file)
			}
		})
	}
}

// TestExcludeNamesNothingTheModuleShips refuses an exclude that drops nothing, so a renamed
// entry does not leave a stale exclude behind.
func TestExcludeNamesNothingTheModuleShips(t *testing.T) {
	_, err := composeTree(t, map[string]string{
		stack.FileName: `apiVersion: qory.dev/v1alpha1
modules:
  - name: core
    source:
      path: modules/core
    exclude:
      skills: [gone]
`,
		"modules/core/skills/greet/SKILL.md": "# greet\n",
	})
	if err == nil {
		t.Fatal("composed with an exclude that names nothing")
	}
	if want := "Remove skills/gone from the exclude of module core.\n  Module core does not ship skills/gone."; err.Error() != want {
		t.Fatalf("error %q, want %q", err, want)
	}
}

// TestCollisionSuggestKeepsTheLastModule resolves every collision by excluding it from every
// module but the last, and returns the modules to change in the order the caller gives.
func TestCollisionSuggestKeepsTheLastModule(t *testing.T) {
	_, err := composeTree(t, map[string]string{
		stack.FileName: `apiVersion: qory.dev/v1alpha1
modules:
  - name: a
    source:
      path: modules/a
  - name: b
    source:
      path: modules/b
  - name: c
    source:
      path: modules/c
`,
		"modules/a/skills/greet/SKILL.md": "# greet\n",
		"modules/b/skills/greet/SKILL.md": "# greet\n",
		"modules/c/skills/greet/SKILL.md": "# greet\n",
		"modules/a/agents/reviewer.md":    "reviewer\n",
		"modules/c/agents/reviewer.md":    "reviewer\n",
		"modules/b/commands/ship.md":      "ship\n",
	})
	var ce *compose.CollisionError
	if !errors.As(err, &ce) {
		t.Fatalf("error %v, want a *compose.CollisionError", err)
	}
	wantCollisions := []compose.Collision{
		{Kind: "agents", Name: "reviewer", Modules: []string{"a", "c"}},
		{Kind: "skills", Name: "greet", Modules: []string{"a", "b", "c"}},
	}
	if !reflect.DeepEqual(ce.Collisions, wantCollisions) {
		t.Fatalf("collisions %+v, want %+v", ce.Collisions, wantCollisions)
	}
	modules, excludes := ce.Suggest([]string{"a", "b", "c"})
	if !reflect.DeepEqual(modules, []string{"a", "b"}) {
		t.Fatalf("modules %v, want [a b]", modules)
	}
	wantExcludes := map[string]map[string][]string{
		"a": {"agents": {"reviewer"}, "skills": {"greet"}},
		"b": {"skills": {"greet"}},
	}
	if !reflect.DeepEqual(excludes, wantExcludes) {
		t.Fatalf("excludes %v, want %v", excludes, wantExcludes)
	}
	if modules, _ := ce.Suggest([]string{"c", "b", "a"}); !reflect.DeepEqual(modules, []string{"b", "a"}) {
		t.Fatalf("modules %v, want [b a] for the order the caller gave", modules)
	}
	want := "Keep agents/reviewer in one module, and exclude it from the others.\n" +
		"  2 modules provide agents/reviewer: a@working-tree, c@working-tree\n" +
		"  For example:\n" +
		"    a: exclude: {agents: [reviewer]}\n" +
		"\n" +
		"Keep skills/greet in one module, and exclude it from the others.\n" +
		"  3 modules provide skills/greet: a@working-tree, b@working-tree, c@working-tree\n" +
		"  For example:\n" +
		"    a: exclude: {skills: [greet]}\n" +
		"    b: exclude: {skills: [greet]}"
	if ce.Error() != want {
		t.Fatalf("error:\n%s\nwant:\n%s", ce.Error(), want)
	}
}

// TestInstructionsAreConcatenatedInModuleOrder joins every AGENTS.md a module ships, in the
// order the stack lists the modules, with one blank line between them.
func TestInstructionsAreConcatenatedInModuleOrder(t *testing.T) {
	res, err := composeTree(t, map[string]string{
		stack.FileName: `apiVersion: qory.dev/v1alpha1
modules:
  - name: b
    source:
      path: modules/b
  - name: a
    source:
      path: modules/a
  - name: c
    source:
      path: modules/c
`,
		"modules/a/AGENTS.md": "From a.\n\n\n",
		"modules/b/AGENTS.md": "From b.",
		"modules/c/":          "",
	})
	if err != nil {
		t.Fatal(err)
	}
	if want := "From b.\n\nFrom a.\n"; res.Instructions != want {
		t.Fatalf("instructions:\n%s\nwant:\n%s", res.Instructions, want)
	}
}

// TestComposeWithoutInstructions leaves the instructions empty when no module ships one.
func TestComposeWithoutInstructions(t *testing.T) {
	res, err := composeTree(t, map[string]string{
		stack.FileName:                  twoModules,
		"modules/a/commands/ship.md":    "ship\n",
		"modules/b/hooks/pre-commit.sh": "#!/bin/sh\n",
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.Instructions != "" {
		t.Fatalf("instructions %q, want none", res.Instructions)
	}
	// The entries are sorted by kind and name, whatever order the modules come in.
	if len(res.Entries) != 2 ||
		res.Entries[0].Kind != "commands" || res.Entries[0].Module != "a" ||
		res.Entries[1].Kind != "hooks" || res.Entries[1].Module != "b" {
		t.Fatalf("entries %+v", res.Entries)
	}
}

// TestComposeRecordsEveryModule is a stack naming module a whose manifest says acme-core:
// the compose refuses the mismatch; with the entry given by source alone, the manifest's
// name is the module's, and the source and the pin are recorded as written.
func TestComposeRecordsEveryModule(t *testing.T) {
	_, err := composeTree(t, map[string]string{
		stack.FileName:               twoModules,
		"modules/a/qory-module.yaml": "apiVersion: qory.dev/v1alpha1\nname: acme-core\n",
		"modules/a/commands/ship.md": "ship\n",
	})
	if err == nil || err.Error() != "Use one name for the module in qory-stack.yaml and in its qory-module.yaml.\n  The module a at modules/a has the name acme-core in its qory-module.yaml." {
		t.Fatalf("err = %v", err)
	}
	res, err := composeTree(t, map[string]string{
		stack.FileName:                  strings.Replace(twoModules, "  - name: a\n    source:\n      path: modules/a\n", "  - source:\n      path: modules/a\n", 1),
		"modules/a/qory-module.yaml":    "apiVersion: qory.dev/v1alpha1\nname: acme-core\n",
		"modules/a/commands/ship.md":    "ship\n",
		"modules/b/hooks/pre-commit.sh": "#!/bin/sh\n",
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Modules) != 2 {
		t.Fatalf("modules %+v", res.Modules)
	}
	a, b := res.Modules[0], res.Modules[1]
	if a.Name != "acme-core" || a.Source != "modules/a" || a.Pin != "working-tree" || a.Variant != "" {
		t.Errorf("module a: %+v", a)
	}
	if b.Name != "b" || b.Source != "modules/b" {
		t.Errorf("module b: %+v", b)
	}
	if res.Entries[0].Module != "acme-core" {
		t.Errorf("entries: %+v", res.Entries)
	}
}

// TestComposeReadsAModuleByNameAlone is an entry that gives a name and no source: the
// module is read from modules/<name> under the stack's root.
func TestComposeReadsAModuleByNameAlone(t *testing.T) {
	res, err := composeTree(t, map[string]string{
		stack.FileName:               strings.Replace(twoModules, "  - name: a\n    source:\n      path: modules/a\n", "  - name: a\n", 1),
		"modules/a/commands/ship.md": "ship\n",
		"modules/b/":                 "",
	})
	if err != nil {
		t.Fatal(err)
	}
	a := res.Modules[0]
	if a.Name != "a" || a.Source != "modules/a" || !strings.HasSuffix(a.Dir, filepath.Join("modules", "a")) {
		t.Errorf("module a: %+v", a)
	}
	if len(res.Entries) != 1 || res.Entries[0].Module != "a" {
		t.Errorf("entries: %+v", res.Entries)
	}
}

// TestComposeRefuses covers the errors a module raises before its entries are read: a source
// that is not there, a directory without a manifest, a manifest qory turns down, one name
// composed from two sources, and a runtime no variant serves.
func TestComposeRefuses(t *testing.T) {
	cases := []struct {
		name  string
		files map[string]string
		want  string
	}{
		{
			name:  "a source that is not there",
			files: map[string]string{stack.FileName: twoModules, "modules/b/": ""},
			want:  "Check the source of module a.\n  ",
		},
		{
			// The module sits outside modules/, where writeTree adds no manifest of its own.
			name: "a directory without a manifest",
			files: map[string]string{
				stack.FileName: strings.Replace(twoModules, "      path: modules/a\n", "      path: bare/a\n", 1),
				"bare/a/":      "",
				"modules/b/":   "",
			},
			want: "Add qory-module.yaml to the module directory.\n  ",
		},
		{
			name: "one name composed from two sources",
			files: map[string]string{
				stack.FileName:                 strings.Replace(twoModules, "  - name: b\n    source:\n      path: modules/b\n", "  - source:\n      path: modules/dup\n", 1),
				"modules/a/":                   "",
				"modules/dup/qory-module.yaml": "apiVersion: qory.dev/v1alpha1\nname: a\n",
			},
			want: "Remove one of the two sources of module a.\n  Module a is composed from modules/a and from modules/dup.",
		},
		{
			name: "a manifest qory turns down",
			files: map[string]string{
				stack.FileName:               twoModules,
				"modules/a/qory-module.yaml": "apiVersion: qory.dev/v1alpha1\n",
				"modules/b/":                 "",
			},
			want: "Add name to qory-module.yaml.",
		},
		{
			name: "a runtime no variant serves",
			files: map[string]string{
				stack.FileName:               twoModules,
				"modules/a/qory-module.yaml": "apiVersion: qory.dev/v1alpha1\nname: a\nvariants:\n  codex:\n    agents: agents/codex\n  default: fail\n",
				"modules/b/":                 "",
			},
			want: "Select a variant of module a in qory-stack.yaml.\n  The module has no variant for runtime claude, and its default is `fail`.\n  The variants are codex.",
		},
		{
			name: "a forced variant the module has not",
			files: map[string]string{
				stack.FileName:               strings.Replace(twoModules, "      path: modules/a\n", "      path: modules/a\n    variant: amp\n", 1),
				"modules/a/qory-module.yaml": "apiVersion: qory.dev/v1alpha1\nname: a\nvariants:\n  codex:\n    agents: agents/codex\n",
				"modules/b/":                 "",
			},
			want: "Set the variant of module a in qory-stack.yaml to one the module has.\n  Variant \"amp\" is forced, and the module has no such variant.\n  The variants are codex.",
		},
		{
			name: "a skill without a SKILL.md",
			files: map[string]string{
				stack.FileName:                twoModules,
				"modules/a/skills/greet/x.md": "x\n",
				"modules/b/":                  "",
			},
			want: "Add SKILL.md to the folder.\n  skills/greet in module a has no SKILL.md and no skill below it.",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, err := composeTree(t, c.files)
			if err == nil {
				t.Fatal("composed without an error")
			}
			if !strings.Contains(err.Error(), c.want) {
				t.Fatalf("error %q does not name %q", err, c.want)
			}
		})
	}
}

// indent renders a merged settings file for a failure message.
func indent(t *testing.T, v any) string {
	t.Helper()
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// TestComposeOpensTheDirectoryOfEachCopiedModule is two modules, one of which the home
// holds a copy of: that module is marked Copy, its Root is open at the directory the
// compose read it from, DirInfo is that directory, and RealDir its real path. The other
// has no root.
func TestComposeOpensTheDirectoryOfEachCopiedModule(t *testing.T) {
	files := map[string]string{
		stack.FileName:            twoModules,
		"modules/a/agents/one.md": "# one\n",
		"modules/b/agents/two.md": "# two\n",
	}
	res, err := composeTreeWith(t, files, compose.Options{Copies: func(dir string) bool { return filepath.Base(dir) == "a" }})
	if err != nil {
		t.Fatal(err)
	}
	defer res.Close()
	a, b := res.Modules[0], res.Modules[1]
	info, err := os.Stat(a.Dir)
	if err != nil {
		t.Fatal(err)
	}
	if !a.Copy || a.Root == nil || a.DirInfo == nil || !os.SameFile(a.DirInfo, info) {
		t.Errorf("module a: Copy %v, root %v, not open at %s", a.Copy, a.Root, a.Dir)
	} else if _, err := a.Root.Stat("agents"); err != nil {
		t.Errorf("module a: the root has no agents: %v", err)
	}
	if real, err := filepath.EvalSymlinks(a.Dir); err != nil || a.RealDir != real {
		t.Errorf("module a: RealDir %q, want %q (%v)", a.RealDir, real, err)
	}
	if b.Copy || b.Root != nil || b.DirInfo != nil {
		t.Errorf("module b: Copy %v, root %v; want no copy and no root", b.Copy, b.Root)
	}
}
