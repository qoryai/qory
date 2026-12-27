package module

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode"

	"github.com/qoryai/forager/accesskey"

	"github.com/qoryai/qory/internal/exports"
	"github.com/qoryai/qory/internal/stack"
)

// PluginRoot is the text in a plugin's documents, servers and hooks that stands for the
// plugin's folder: modules/<name> in the home.
const PluginRoot = "${CLAUDE_PLUGIN_ROOT}"

// PluginSettings is the settings fragment, as <runtime>/<file>, that a plugin's hooks are
// part of, the name an exclude or an only lists them under.
const PluginSettings = "claude/settings.json"

// pluginServers and pluginHooks are the files of a plugin that contain its MCP servers
// and its hooks, and pluginWorkflows the folder of its workflows, which qory does not
// read, all relative to the plugin's folder.
const (
	pluginServers   = ".mcp.json"
	pluginHooks     = "hooks/hooks.json"
	pluginWorkflows = "workflows"
)

// unreadKeys are the keys of a plugin.json that add a part qory does not read, sorted.
// The ones that name a kind set another path for it than the folder qory reads.
var unreadKeys = []string{"agents", "commands", "hooks", "lspServers", "mcpServers", "outputStyles", "skills", "userConfig"}

// readPluginManifest is the manifest of a folder with the plugin.json that data contains,
// path as the errors print it: the name and the description, and in unread the keys of
// [unreadKeys] that the file has. Every other key is ignored. A name that is not one path
// segment is refused, since the home contains the plugin at modules/<name>.
func readPluginManifest(path string, data []byte) (*Manifest, error) {
	refuse := func(fix string, lines ...string) error {
		return exports.Refuse(fix, append(lines, "The file is "+path+".")...)
	}
	doc := map[string]json.RawMessage{}
	if err := json.Unmarshal(data, &doc); err != nil {
		err = exports.HideValueError(err, "")
		return nil, Caused(err, "Correct the JSON of "+exports.PluginFileName+".", err.Error(), "The file is "+path+".")
	}
	m := &Manifest{APIVersion: stack.APIVersion, Plugin: true, PluginOnly: true}
	for _, field := range []struct {
		key string
		to  *string
	}{{"name", &m.Name}, {"description", &m.Description}} {
		if raw, ok := doc[field.key]; ok && json.Unmarshal(raw, field.to) != nil {
			return nil, refuse("Set "+field.key+" in "+exports.PluginFileName+" to a string.", field.key+" is not a string.")
		}
	}
	if m.Name == "" {
		return nil, refuse("Add name to "+exports.PluginFileName+".", exports.PluginFileName+" has no name, and it defines the module's name.")
	}
	if !exports.Segment(m.Name) {
		return nil, refuse("Set name in "+exports.PluginFileName+" to one path segment.",
			"The name is "+accesskey.ShownName(m.Name, true)+". A name contains no slash, backslash, @, or leading dot.")
	}
	if i := strings.IndexFunc(m.Name, func(r rune) bool { return !unicode.IsPrint(r) }); i >= 0 {
		return nil, refuse("Set name in "+exports.PluginFileName+" to printable characters.",
			fmt.Sprintf("The name has the character %U.", []rune(m.Name[i:])[0]))
	}
	for _, key := range unreadKeys {
		if _, ok := doc[key]; ok {
			m.unread = append(m.unread, key)
		}
	}
	return m, nil
}

// readPlugin adds to l the parts that the module at l.Dir has as a plugin and the folders
// of the kinds do not cover: a mcp entry per server of .mcp.json, and the hooks of
// hooks/hooks.json. [PluginRoot] in either becomes the module's folder in the home, see
// [pluginHook] for a hook's command. A server is not checked here: the compose does it
// with [CheckServer] once the excludes are applied, so an exclude leaves out a server
// that qory does not take.
func readPlugin(l *Module, readFile func(string) ([]byte, error)) error {
	servers, err := pluginObject(l, pluginServers, readFile)
	if err != nil {
		return err
	}
	root := "${QORY_HARNESS_HOME}/modules/" + l.Name
	if inner, ok := servers["mcpServers"]; ok {
		if servers, ok = inner.(map[string]any); !ok {
			return exports.Refuse("Set mcpServers in "+pluginServers+" to an object.", "mcpServers is not an object.", "The file is "+pluginServers+" in "+exports.ModulePlace+".")
		}
	}
	for _, name := range slices.Sorted(maps.Keys(servers)) {
		shown := accesskey.ShownName(name, false)
		if !exports.Segment(name) {
			return exports.Refuse("Set the name of each MCP server to one path segment.",
				"The server name "+shown+" in "+pluginServers+" of "+exports.ModulePlace+" is not one path segment.")
		}
		if _, twice := l.MCP[name]; twice {
			return exports.Refuse("Remove one of the two MCP servers "+shown+" from "+exports.ModulePlace+".", "The MCP server "+shown+" of "+exports.ModulePlace+" is in mcp/ and in "+pluginServers+".")
		}
		if l.MCP == nil {
			l.MCP = map[string]map[string]any{}
		}
		l.MCP[name], _ = withRoot(servers[name], root, nil).(map[string]any)
		l.Entries = append(l.Entries, Entry{Kind: "mcp", Name: name, Path: filepath.Join(l.Dir, pluginServers)})
	}
	doc, err := pluginObject(l, pluginHooks, readFile)
	if err != nil {
		return err
	}
	if hooks, ok := doc["hooks"]; ok {
		if l.Hooks, ok = withRoot(hooks, root, pluginHook(l.Name)).(map[string]any); !ok {
			return exports.Refuse("Set hooks in "+pluginHooks+" to an object.", "hooks is not an object.", "The file is "+pluginHooks+" in "+exports.ModulePlace+".")
		}
		l.HooksFile = filepath.Join(l.Dir, filepath.FromSlash(pluginHooks))
	}
	if _, ok := doc["modules"]; ok {
		l.Unread = append(l.Unread, "modules in "+pluginHooks)
	}
	if fi, err := os.Stat(filepath.Join(l.Dir, pluginWorkflows)); err == nil && fi.IsDir() {
		l.Unread = append(l.Unread, pluginWorkflows+"/")
	}
	return nil
}

// withRoot is a copy of v, a decoded JSON value, with [PluginRoot] in each string replaced
// by root. command, when it is not nil, writes the command of each hook of type command.
func withRoot(v any, root string, command func(string) string) any {
	switch v := v.(type) {
	case string:
		return strings.ReplaceAll(v, PluginRoot, root)
	case []any:
		out := make([]any, len(v))
		for i, e := range v {
			out[i] = withRoot(e, root, command)
		}
		return out
	case map[string]any:
		out := make(map[string]any, len(v))
		for k, e := range v {
			out[k] = withRoot(e, root, command)
		}
		if text, ok := v["command"].(string); ok && command != nil && v["type"] == "command" {
			out["command"] = command(text)
		}
		return out
	}
	return v
}

// pluginHook returns the function that writes a command of the hooks of the plugin name:
// it sets CLAUDE_PLUGIN_ROOT for the command and the programs it starts, as Claude Code
// does for a plugin. In the command, [PluginRoot] becomes $CLAUDE_PLUGIN_ROOT, so the shell
// reads no character of the name as part of the command. The braces go because Claude Code
// runs no hook of a settings.json with [PluginRoot] in its command. In the assignment, a
// backslash is before each character that a shell reads in double quotes.
func pluginHook(name string) func(string) string {
	quoted := strings.NewReplacer("\\", "\\\\", `"`, `\"`, "$", `\$`, "`", "\\`").Replace(name)
	return func(command string) string {
		return `export CLAUDE_PLUGIN_ROOT="${QORY_HARNESS_HOME}/modules/` + quoted + `"; ` +
			strings.ReplaceAll(command, PluginRoot, "$CLAUDE_PLUGIN_ROOT")
	}
}

// pluginObject is the JSON object in the plugin's file at rel, nil when the plugin has no
// such file. A file that leads out of the module is refused before it is read, and so is
// one with a tier placeholder.
func pluginObject(l *Module, rel string, readFile func(string) ([]byte, error)) (map[string]any, error) {
	path := filepath.Join(l.Dir, filepath.FromSlash(rel))
	if _, err := os.Lstat(path); errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err := inside(l.Dir, path); err != nil {
		if out := linkOut(rel, err); out != nil {
			return nil, out
		}
		return nil, err
	}
	data, err := readFile(path)
	if err != nil {
		return nil, exports.HideError(err)
	}
	if err := NoTier(string(data)); err != nil {
		return nil, exports.AtPath(rel, err)
	}
	var doc map[string]any
	if err := json.Unmarshal(data, &doc); err != nil {
		return nil, jsonObjectRefusal(rel, "does not contain a JSON object: "+exports.HideValueError(err, "").Error())
	}
	return doc, nil
}

// hasPluginHooks reports whether the module at dir has hooks/hooks.json, whose folder is
// then a plugin's: its other files are the module's files and no hook entries.
func hasPluginHooks(dir string) bool {
	_, err := os.Lstat(filepath.Join(dir, filepath.FromSlash(pluginHooks)))
	return err == nil
}
