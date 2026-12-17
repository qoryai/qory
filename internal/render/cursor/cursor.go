// Package cursor renders for Cursor and the Cursor CLI, which read a project's .cursor
// directory for agents, hooks and settings files such as hooks.json, cli.json and
// mcp.json, AGENTS.md at the checkout root, and skills from .agents/skills. All three are
// linked into the checkout, and the MCP servers go into mcp.json as mcpServers. The model
// is a global CLI setting in Cursor and is not written, and in Cursor commands are skills
// and there are no output styles, so both kinds are skipped. A files entry named
// cursor/<path> lands at .cursor/<path>, which is how a module ships a rule as
// .cursor/rules/nextjs-15.mdc.
//
// The paths under .cursor a files entry may not take, see [render.Reserved]:
//
//	mcp.json          Cursor reads it as settings; a module sets those through settings/cursor/mcp.json
//	hooks.json        Cursor reads it as settings; a module sets those through settings/cursor/hooks.json
//	cli.json          Cursor reads it as settings; a module sets those through settings/cursor/cli.json
//	environment.json  Cursor reads it as settings; a module sets those through settings/cursor/environment.json
//	agents            agents are linked there; ship it as agents/<name>
//	hooks             hooks are linked there; ship it as hooks/<name>
//	plugin            qory writes the plugin there
//
// The Cursor CLI also takes a plugin from outside the checkout, --plugin-dir, in the
// layout Claude Code's plugins have, and the runtime's directory contains one at plugin/:
// the skills and the agents linked, and copies of hooks.json as hooks/hooks.json and of
// mcp.json as .mcp.json, since the CLI has no flag for settings. The instructions and the
// files entries are read from the checkout alone. [Template] passes the plugin, and the
// checkout's .cursor never links it.
package cursor

import (
	"os"
	"path/filepath"

	"github.com/qoryai/qory/internal/compose"
	"github.com/qoryai/qory/internal/render"
	"github.com/qoryai/qory/internal/runtimeinstall"
)

// Plugin is the plugin's directory under the runtime's directory in the home, the value
// of --plugin-dir.
const Plugin = "plugin"

// Runtime is the target.runtime value for Cursor, and the name of its directory in the
// home.
const Runtime = "cursor"

// cursor implements [render.Runtime] for Cursor and the Cursor CLI.
type cursor struct{}

func init() { render.Register(cursor{}) }

// Name is the target.runtime value.
func (cursor) Name() string { return Runtime }

// Title is the program's name as a person reads it.
func (cursor) Title() string { return runtimeinstall.DisplayName(Runtime) }

// Links are the hard links .cursor, for the agents, hooks and settings files, and
// .agents/skills, plus a soft AGENTS.md at the checkout root, left out when the compose
// produced no instructions.
func (cursor) Links(res *compose.Result) []render.Link {
	links := []render.Link{
		{Checkout: ".cursor", Home: Runtime, Except: []string{Plugin}},
		{Checkout: ".agents/skills", Home: "skills"},
	}
	if res == nil || res.Instructions != "" {
		links = append(links, render.Link{Checkout: "AGENTS.md", Home: "AGENTS.md", Soft: true})
	}
	return links
}

// CheckoutParts are what the package comment lists as read from the checkout alone.
func (cursor) CheckoutParts() []string { return []string{render.Instructions, render.FilesKind} }

// Skips are commands and output styles, since Cursor folded commands into skills and has
// no output styles.
func (cursor) Skips() []string { return []string{"commands", "output-styles"} }

// Reserved are the four settings files Cursor reads from .cursor, which a settings
// fragment writes, and the agents and hooks directories Render writes.
func (cursor) Reserved() []render.Reserved {
	return []render.Reserved{
		{Path: "mcp.json", Why: "Cursor reads it as settings; a module sets those through settings/cursor/mcp.json"},
		{Path: "hooks.json", Why: "Cursor reads it as settings; a module sets those through settings/cursor/hooks.json"},
		{Path: "cli.json", Why: "Cursor reads it as settings; a module sets those through settings/cursor/cli.json"},
		{Path: "environment.json", Why: "Cursor reads it as settings; a module sets those through settings/cursor/environment.json"},
		{Path: "agents", Why: "agents are linked there; ship it as agents/<name>"},
		{Path: "hooks", Why: "hooks are linked there; ship it as hooks/<name>"},
		{Path: Plugin, Why: "qory writes the plugin there"},
	}
}

// Render links the hook scripts, writes agents/<name>.md with the agent's name,
// description and model, and writes the cursor settings files such as hooks.json,
// cli.json and mcp.json, the last with the MCP servers under mcpServers when the compose
// contains any. The target model reaches no file, because Cursor keeps the model in a
// global CLI setting.
func (cursor) Render(res *compose.Result, dir, home string) error {
	if err := render.PlaceEntries(cursor{}, res, dir, render.Bare, "hooks"); err != nil {
		return err
	}
	if err := render.WriteAgents(res, render.Bare, dir, "agents", ".md", "name", "description", "model"); err != nil {
		return err
	}
	var ensure []string
	if len(res.MCP) > 0 {
		ensure = []string{"mcp.json"}
	}
	err := render.WriteSettings(res, Runtime, dir, home, ensure, func(file string, m map[string]any) {
		if file == "mcp.json" {
			render.PutServers(m, "mcpServers", res.MCPFor(home))
		}
	})
	if err != nil {
		return err
	}
	return renderPlugin(res, dir)
}

// renderPlugin writes the plugin into dir/plugin: the manifest, the skills and agents
// linked, and copies of the hooks and MCP files the runtime wrote beside it, each when
// it was written. The agents are the ones Render wrote, linked again under the plugin.
// The plugin's entries are placed for the bare address: how the Cursor CLI names a
// plugin's agents and skills has not been measured, and a name the runtime does not
// vouch for is not written. A measurement that shows a prefix makes the runtime an
// [render.Addresser] and moves these two calls to it.
func renderPlugin(res *compose.Result, dir string) error {
	plugin := filepath.Join(dir, Plugin)
	if err := render.PlaceEntries(cursor{}, res, plugin, render.Bare, "skills"); err != nil {
		return err
	}
	if err := render.WriteAgents(res, render.Bare, plugin, "agents", ".md", "name", "description", "model"); err != nil {
		return err
	}
	for _, c := range [][2]string{{"hooks.json", filepath.Join("hooks", "hooks.json")}, {"mcp.json", ".mcp.json"}} {
		src := filepath.Join(dir, c[0])
		if _, err := os.Stat(src); err != nil {
			continue
		}
		if err := render.CopyFile(src, plugin, c[1]); err != nil {
			return err
		}
	}
	return render.WriteJSON(plugin, filepath.Join(".cursor-plugin", "plugin.json"), map[string]any{"name": render.PluginName, "description": render.PluginDescription(res)})
}

// Template starts the Cursor CLI with the plugin, which contains the skills, the agents,
// the hooks and the servers.
func (cursor) Template() render.Template {
	return render.Template{Command: "cursor-agent", Args: [][]string{{"--plugin-dir", "${dir}/" + Plugin}}}
}

// AgentEfforts is nil: an agent's file gets the model a tier maps to, and qory writes no
// effort into it. Cursor takes an agent's effort only inside model, as
// <id>[effort=<level>], which qory does not write, so the agent runs at the session's
// effort.
func (cursor) AgentEfforts() []string { return nil }
