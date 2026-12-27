package compose_test

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/qoryai/qory/internal/compose"
	"github.com/qoryai/qory/internal/config"
	"github.com/qoryai/qory/internal/stack"
)

// pluginTree is a checkout whose qory.yaml extends a base with the skill deploy and adds
// the plugin acme-notes, with files added to the plugin, and with extending.settings of
// the base set to settings.
func pluginTree(t *testing.T, settings string, files map[string]string) string {
	t.Helper()
	all := map[string]string{
		"base/" + stack.FileName:                               "apiVersion: qory.dev/v1alpha1\nname: web\nextending:\n  kinds: [skills, commands]\n  settings: " + settings + "\nmodules:\n  - name: core\n    source:\n      path: modules/core\n",
		"base/modules/core/qory-module.yaml":                   "apiVersion: qory.dev/v1alpha1\nname: core\n",
		"base/modules/core/commands/ship.md":                   "Ship it.\n",
		"base/modules/core/skills/deploy/SKILL.md":             "# Deploy\n",
		"app/" + config.FileName:                               "apiVersion: qory.dev/v1alpha1\nharness:\n  extends: {path: ../base}\n  target: {runtime: claude}\n  modules:\n    - name: acme-notes\n",
		"app/modules/acme-notes/.claude-plugin/plugin.json":    `{"name": "acme-notes"}`,
		"app/modules/acme-notes/skills/release-notes/SKILL.md": "# Notes\n",
	}
	for name, text := range files {
		all["app/modules/acme-notes/"+name] = text
	}
	return writeTree(t, all)
}

// allowRules is permissions.allow of the composed Claude Code settings.
func allowRules(res *compose.Result) string {
	perms, _ := res.Settings["claude"]["settings.json"]["permissions"].(map[string]any)
	return fmt.Sprint(perms["allow"])
}

// TestTheRulesOfAPluginCoverItsEntriesAlone is a plugin with a command that has the name
// of the base's skill, and with a skill named *: neither gets a rule, since the rule
// would allow a skill of another module.
func TestTheRulesOfAPluginCoverItsEntriesAlone(t *testing.T) {
	res, err := composeExtending(t, pluginTree(t, "[permissions.allow]", map[string]string{
		"commands/deploy.md":        "Deploy it.\n",
		"commands/draft.md":         "Draft it.\n",
		"commands/release-notes.md": "Write them.\n",
		"skills/ship/SKILL.md":      "# Ship\n",
		"skills/*/SKILL.md":         "# All\n",
	}))
	if err != nil {
		t.Fatal(err)
	}
	if got, want := allowRules(res), "[Skill(harness:draft) Skill(harness:release-notes)]"; got != want {
		t.Errorf("rules %s, want %s", got, want)
	}
}

// TestAPluginGetsNoRulesThatTheBaseWithholds is a base that does not let an added module
// set permissions.allow: the plugin composes, and gets no rule.
func TestAPluginGetsNoRulesThatTheBaseWithholds(t *testing.T) {
	res, err := composeExtending(t, pluginTree(t, "[permissions.deny]", nil))
	if err != nil {
		t.Fatal(err)
	}
	if got := allowRules(res); got != "<nil>" {
		t.Errorf("rules %s, want none", got)
	}
}

// TestAPluginListedUnderAnotherNameIsRefused has the file that defines a plugin's name in
// the refusal.
func TestAPluginListedUnderAnotherNameIsRefused(t *testing.T) {
	_, err := composeTree(t, map[string]string{
		stack.FileName: "apiVersion: qory.dev/v1alpha1\nmodules:\n  - name: notes\n    source: {path: plugins/notes}\n",
		"plugins/notes/.claude-plugin/plugin.json": `{"name": "acme-notes"}`,
	})
	want := "Use one name for the module in qory-stack.yaml and in its .claude-plugin/plugin.json.\n  The module notes at " + "plugins/notes"
	if err == nil || !strings.HasPrefix(err.Error(), want) || !strings.HasSuffix(err.Error(), " has the name acme-notes in its .claude-plugin/plugin.json.") {
		t.Errorf("%v, want %s", err, want)
	}
}

// TestAPluginThatCollidesWithTheStackIsTheOneToExclude is a plugin with the skill that the
// base's core ships: the example leaves it out of the plugin, and the plugin composes with
// that exclude.
func TestAPluginThatCollidesWithTheStackIsTheOneToExclude(t *testing.T) {
	dir := pluginTree(t, "[permissions.allow]", map[string]string{"skills/deploy/SKILL.md": "# Mine\n"})
	_, err := composeExtending(t, dir)
	want := `Keep skills/deploy in one module, and exclude it from the others.
  2 modules provide skills/deploy: core@working-tree, acme-notes@working-tree
  For example:
    acme-notes: exclude: {skills: [deploy]}
  write the exclude in qory.yaml, under harness.modules`
	if err == nil || err.Error() != want {
		t.Fatalf("%v\nwant %s", err, want)
	}
	qory := filepath.Join(dir, "app", config.FileName)
	data, err := os.ReadFile(qory)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(qory, append(data, "      exclude: {skills: [deploy]}\n"...), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := composeExtending(t, dir); err != nil {
		t.Errorf("with the exclude: %v", err)
	}
}

// TestAPluginsServerThatQoryRefusesTakesAnExclude is a stack with a plugin of three
// servers, two of which no runtime could start: one refusal has the exclude of both, and
// with it the plugin composes with the third.
func TestAPluginsServerThatQoryRefusesTakesAnExclude(t *testing.T) {
	files := map[string]string{
		stack.FileName: "apiVersion: qory.dev/v1alpha1\nmodules:\n  - name: acme-chat\n    source: {path: plugins/acme-chat}\n",
		"plugins/acme-chat/.claude-plugin/plugin.json": `{"name": "acme-chat"}`,
		"plugins/acme-chat/.mcp.json":                  `{"chat": {"url": "https://chat.example.com", "oauth": {}}, "notes": {"command": "notes"}, "old": {}}`,
	}
	_, err := composeTree(t, files)
	want := `Add these parts to the exclude of module acme-chat in qory-stack.yaml.
  Module acme-chat has the parts {mcp: [chat, old]}.
  qory cannot give these servers to a runtime.
    mcp/chat: The MCP server has the unknown key "oauth". A server has only type, command, args, env, url, headers, and description.
    mcp/old: The MCP server sets neither command nor url, and a server sets one of them.
  Or, if you maintain the module, edit them:
    mcp/chat: Remove the key "oauth" from the MCP server file.
    mcp/old: Add command or url to the MCP server file.`
	if err == nil || err.Error() != want {
		t.Fatalf("%v\nwant %s", err, want)
	}
	files[stack.FileName] += "    exclude: {mcp: [chat, old]}\n"
	res, err := composeTree(t, files)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.MCP) != 1 || res.MCP["notes"] == nil {
		t.Errorf("servers %v, want notes alone", res.MCP)
	}
}

// TestTwoPluginsHooksKeepTheirFolders is a stack of two plugins, each with a hook whose
// script prints CLAUDE_PLUGIN_ROOT: the composed commands, run with sh, print the folder
// of each plugin in the home.
func TestTwoPluginsHooksKeepTheirFolders(t *testing.T) {
	files := map[string]string{stack.FileName: "apiVersion: qory.dev/v1alpha1\nmodules:\n"}
	home := t.TempDir()
	want := ""
	for _, name := range []string{"acme-guard", "acme-notes"} {
		files[stack.FileName] += "  - name: " + name + "\n    source: {path: plugins/" + name + "}\n"
		files["plugins/"+name+"/.claude-plugin/plugin.json"] = `{"name": "` + name + `"}`
		files["plugins/"+name+"/hooks/hooks.json"] = `{"hooks": {"Stop": [{"hooks": [{"type": "command", "command": "sh \"${CLAUDE_PLUGIN_ROOT}/hooks/where.sh\""}]}]}}`
		script := filepath.Join(home, "modules", name, "hooks", "where.sh")
		if err := os.MkdirAll(filepath.Dir(script), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(script, []byte("echo \"$CLAUDE_PLUGIN_ROOT\"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		want += filepath.Join(home, "modules", name) + "\n"
	}
	res, err := composeTree(t, files)
	if err != nil {
		t.Fatal(err)
	}
	got := ""
	for _, group := range res.SettingsFor("claude", "settings.json", home)["hooks"].(map[string]any)["Stop"].([]any) {
		command := group.(map[string]any)["hooks"].([]any)[0].(map[string]any)["command"].(string)
		out, err := exec.Command("sh", "-c", command).CombinedOutput()
		if err != nil {
			t.Errorf("%s: %v\n%s", command, err, out)
		}
		got += string(out)
	}
	if got != want {
		t.Errorf("the hooks print\n%swant\n%s", got, want)
	}
}
