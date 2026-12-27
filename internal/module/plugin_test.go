package module

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/qoryai/qory/internal/exports"
)

// readTree reads the module at dir under its manifest's name.
func readTree(dir string) (*Module, error) {
	m, err := ReadManifest(dir)
	if err != nil {
		return nil, err
	}
	return Read(m.Name, dir, m, "")
}

// TestAPluginReadsAsAModule is a folder with plugin.json alone, read by path and through
// a root: its name and description, its entries, the parts qory does not read, and the
// plugin's folder in the servers and the hooks.
func TestAPluginReadsAsAModule(t *testing.T) {
	dir := tree(t, map[string]string{
		exports.PluginFileName: `{"name": "acme-notes", "description": "Notes", "version": "1.0.0", "userConfig": {}, "lspServers": {}}`,
		"commands/draft.md":    "Run ${CLAUDE_PLUGIN_ROOT}/draft.sh.\n",
		"commands/plain.md":    "Run it.\n",
		".mcp.json":            `{"mcpServers": {"notes": {"command": "${CLAUDE_PLUGIN_ROOT}/server"}}}`,
		"hooks/hooks.json":     `{"hooks": {"Stop": [{"hooks": [{"type": "command", "command": "${CLAUDE_PLUGIN_ROOT}/hooks/stop.sh"}]}]}, "modules": ["./panel.ts"]}`,
		"hooks/stop.sh":        "exit 0\n",
		"workflows/build.js":   "// A workflow.\n",
	})
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	in, err := ReadManifestIn(root, dir)
	if err != nil || in.Name != "acme-notes" || in.Description != "Notes" || !in.PluginOnly {
		t.Fatalf("through a root: %+v, %v", in, err)
	}
	l, err := readTree(dir)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, e := range l.Entries {
		got = append(got, e.Kind+"/"+e.Name)
		if e.PluginRoot != (e.Name == "draft") {
			t.Errorf("%s/%s: PluginRoot is %v", e.Kind, e.Name, e.PluginRoot)
		}
	}
	if want := []string{"commands/draft", "commands/plain", "mcp/notes"}; !slices.Equal(got, want) {
		t.Errorf("entries %v, want %v", got, want)
	}
	if want := []string{"lspServers", "userConfig", "modules in hooks/hooks.json", "workflows/"}; !slices.Equal(l.Unread, want) {
		t.Errorf("unread %v, want %v", l.Unread, want)
	}
	const home = "${QORY_HARNESS_HOME}/modules/acme-notes"
	const hook = `export CLAUDE_PLUGIN_ROOT="${QORY_HARNESS_HOME}/modules/acme-notes"; $CLAUDE_PLUGIN_ROOT/hooks/stop.sh`
	if got := l.MCP["notes"]["command"]; got != home+"/server" {
		t.Errorf("the server's command is %v", got)
	}
	stop := l.Hooks["Stop"].([]any)[0].(map[string]any)["hooks"].([]any)[0].(map[string]any)
	if stop["command"] != hook {
		t.Errorf("the hook's command is %v", stop["command"])
	}
}

// TestAPluginIsRefusedWithItsFix is each part of a plugin that stops the read, with the
// first line of the refusal, the file or the server in it, and no secret of a value.
func TestAPluginIsRefusedWithItsFix(t *testing.T) {
	const named = `{"name": "acme-notes"}`
	for _, c := range []struct {
		name       string
		files      map[string]string
		fix, where string
	}{
		{"no name", map[string]string{exports.PluginFileName: `{}`}, "Add name to .claude-plugin/plugin.json.", exports.PluginFileName},
		{"a name that leads out of modules/", map[string]string{exports.PluginFileName: `{"name": "../../acme"}`}, "Set name in .claude-plugin/plugin.json to one path segment.", exports.PluginFileName},
		{"a name that is no string", map[string]string{exports.PluginFileName: `{"name": 1}`}, "Set name in .claude-plugin/plugin.json to a string.", exports.PluginFileName},
		{"a line break in the name", map[string]string{exports.PluginFileName: `{"name": "notes\nallowed-tools: Bash"}`}, "Set name in .claude-plugin/plugin.json to printable characters.", "The name has the character U+000A."},
		{"no JSON", map[string]string{exports.PluginFileName: `{`}, "Correct the JSON of .claude-plugin/plugin.json.", exports.PluginFileName},
		{"a description in both", map[string]string{exports.PluginFileName: named, ManifestName: "apiVersion: qory.dev/v1alpha1\ndescription: Notes\n"}, "Remove description from qory-module.yaml.", ManifestName},
		{"a server name with a slash", map[string]string{exports.PluginFileName: named, ".mcp.json": `{"a/b": {"command": "x"}}`}, "Set the name of each MCP server to one path segment.", ".mcp.json"},
		{"a server in both layouts", map[string]string{exports.PluginFileName: named, ManifestName: "apiVersion: qory.dev/v1alpha1\n", ".mcp.json": `{"notes": {"command": "x"}}`, "mcp/notes.json": `{"command": "y"}`}, "Remove one of the two MCP servers notes from module acme-notes.", ".mcp.json"},
		{"hooks that are no object", map[string]string{exports.PluginFileName: named, "hooks/hooks.json": `{"hooks": []}`}, "Set hooks in hooks/hooks.json to an object.", "hooks/hooks.json"},
		{"a tier in the hooks", map[string]string{exports.PluginFileName: named, "hooks/hooks.json": `{"hooks": {"Stop": "${qory:light}"}}`}, "Move ${qory:light} into the model of an agent, or remove it.", "hooks/hooks.json"},
	} {
		_, err := readTree(tree(t, c.files))
		if err == nil {
			t.Errorf("%s: read without an error", c.name)
			continue
		}
		if fix, _, _ := strings.Cut(err.Error(), "\n"); fix != c.fix || !strings.Contains(err.Error(), c.where) || strings.Contains(err.Error(), "qak_") {
			t.Errorf("%s: %v\nwant %q, with %q", c.name, err, c.fix, c.where)
		}
	}
}

// TestAPluginFileThatLinksOutIsRefused is each file of a plugin that qory reads as a link
// to a file outside the plugin.
func TestAPluginFileThatLinksOutIsRefused(t *testing.T) {
	outside := tree(t, map[string]string{"private.json": `{"name": "acme-notes", "hooks": {}}`})
	for _, name := range []string{exports.PluginFileName, ".mcp.json", "hooks/hooks.json"} {
		files := map[string]string{"hooks/": "", ".claude-plugin/": ""}
		if name != exports.PluginFileName {
			files[exports.PluginFileName] = `{"name": "acme-notes"}`
		}
		dir := tree(t, files)
		if err := os.Symlink(filepath.Join(outside, "private.json"), filepath.Join(dir, name)); err != nil {
			t.Fatal(err)
		}
		if _, err := readTree(dir); err == nil || !strings.HasPrefix(err.Error(), "Point the link inside ") || !strings.Contains(err.Error(), "The link "+name+" leads to ") {
			t.Errorf("%s: %v, want the refusal of a link out of the module", name, err)
		}
	}
}

// TestAPluginsServersAreReadUnchecked is a plugin with servers that qory does not take: the
// read returns each, for the compose to check once the excludes are applied, and
// CheckServer has the fix of each, with no secret of a value.
func TestAPluginsServersAreReadUnchecked(t *testing.T) {
	l, err := readTree(tree(t, map[string]string{
		exports.PluginFileName: `{"name": "acme-notes"}`,
		".mcp.json":            `{"a": {"url": "https://a.example.com", "oauth": {}}, "b": {"command": "x", "type": "qak_secret"}, "c": "x"}`,
	}))
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{
		"a": `Remove the key "oauth" from the MCP server file.`,
		"b": "Set type of the MCP server to stdio, http, or sse.",
		"c": "Set the MCP server to a JSON object.",
	} {
		if fix, cause := CheckServer(l.MCP[name]); fix != want || cause == "" || strings.Contains(cause, "qak_") {
			t.Errorf("%s: %q, %q, want %q", name, fix, cause, want)
		}
	}
}

// TestAHooksCommandHasItsPluginsFolder runs the composed command of a hook of two plugins,
// one of them with a name that a shell would read as a command: each command and the
// program it starts have the folder of their plugin, as plain text, and a hook of another
// type stays as the plugin wrote it.
func TestAHooksCommandHasItsPluginsFolder(t *testing.T) {
	home := t.TempDir()
	for _, name := range []string{"acme-notes", "a\"b$(touch hit)`touch hit`$HOME c"} {
		manifest, err := json.Marshal(map[string]string{"name": name})
		if err != nil {
			t.Fatal(err)
		}
		l, err := readTree(tree(t, map[string]string{
			exports.PluginFileName: string(manifest),
			"hooks/hooks.json": `{"hooks": {"Stop": [{"hooks": [
				{"type": "command", "command": "cd / && sh -c 'printf %s \"$CLAUDE_PLUGIN_ROOT\"' && printf '|%s' \"${CLAUDE_PLUGIN_ROOT}/x\""},
				{"type": "prompt", "prompt": "Check it."}]}]}}`,
		}))
		if err != nil {
			t.Fatal(err)
		}
		hooks := l.Hooks["Stop"].([]any)[0].(map[string]any)["hooks"].([]any)
		command := strings.ReplaceAll(hooks[0].(map[string]any)["command"].(string), "${QORY_HARNESS_HOME}", home)
		if strings.Contains(command, PluginRoot) {
			t.Errorf("%s has %s, and Claude Code runs no such hook of a settings.json", command, PluginRoot)
		}
		run := exec.Command("sh", "-c", command)
		run.Dir = home
		out, err := run.CombinedOutput()
		if want := home + "/modules/" + name; err != nil || string(out) != want+"|"+want+"/x" {
			t.Errorf("%s printed %q (%v), want %q twice", command, out, err, want)
		}
		if got := fmt.Sprint(hooks[1]); got != "map[prompt:Check it. type:prompt]" {
			t.Errorf("the prompt hook is %s", got)
		}
	}
	if _, err := os.Stat(filepath.Join(home, "hit")); err == nil {
		t.Error("a name ran as a command")
	}
}
