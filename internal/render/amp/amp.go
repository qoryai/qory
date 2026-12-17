// Package amp renders for Amp, which reads a project's .amp directory for its settings,
// AGENTS.md at the checkout root, and skills from .agents/skills. All three are linked
// into the checkout, and the MCP servers go into settings.json as amp.mcpServers. Amp
// picks the model through its own modes, so the target model is not written, and it
// defines agents, commands and output styles through plugins rather than project files,
// so those three kinds are skipped. A files entry named amp/<path> lands at .amp/<path>.
//
// The paths under .amp a files entry may not take, see [render.Reserved]:
//
//	settings.json  Amp reads it as settings; a module sets those through settings/amp/settings.json
//
// Amp also takes its settings file from --settings-file, so the servers and the
// permissions reach a session from outside the checkout; the skills, the instructions and
// the files entries are read from the checkout alone. [Template] passes the file.
package amp

import (
	"github.com/qoryai/qory/internal/compose"
	"github.com/qoryai/qory/internal/render"
	"github.com/qoryai/qory/internal/runtimeinstall"
)

// Runtime is the target.runtime value for Amp, and the name of its directory in the home.
const Runtime = "amp"

// amp implements [render.Runtime] for Amp.
type amp struct{}

func init() { render.Register(amp{}) }

// Name is the target.runtime value.
func (amp) Name() string { return Runtime }

// Title is the program's name as a person reads it.
func (amp) Title() string { return runtimeinstall.DisplayName(Runtime) }

// Links are the hard links .amp, for the settings, and .agents/skills, plus a soft
// AGENTS.md at the checkout root, left out when the compose produced no instructions.
func (amp) Links(res *compose.Result) []render.Link {
	links := []render.Link{
		{Checkout: ".amp", Home: Runtime},
		{Checkout: ".agents/skills", Home: "skills"},
	}
	if res == nil || res.Instructions != "" {
		links = append(links, render.Link{Checkout: "AGENTS.md", Home: "AGENTS.md", Soft: true})
	}
	return links
}

// CheckoutParts are what the package comment lists as read from the checkout alone.
func (amp) CheckoutParts() []string { return []string{"skills", render.Instructions, render.FilesKind} }

// Skips are agents, commands and output styles, which Amp defines through plugins rather
// than project files.
func (amp) Skips() []string { return []string{"agents", "commands", "output-styles"} }

// Reserved is settings.json, the one file Amp reads from .amp, which a settings fragment
// writes.
func (amp) Reserved() []render.Reserved {
	return []render.Reserved{
		{Path: "settings.json", Why: "Amp reads it as settings; a module sets those through settings/amp/settings.json"},
	}
}

// Render writes the amp settings files, such as settings.json, which gets the MCP servers
// under amp.mcpServers when the compose contains any, and nothing else. The target model
// reaches no file, because Amp picks the model through its own modes.
func (amp) Render(res *compose.Result, dir, home string) error {
	var ensure []string
	if len(res.MCP) > 0 {
		ensure = []string{"settings.json"}
	}
	return render.WriteSettings(res, Runtime, dir, home, ensure, func(file string, m map[string]any) {
		if file == "settings.json" {
			render.PutServers(m, "amp.mcpServers", res.MCPFor(home))
		}
	})
}

// Template starts Amp with the runtime's settings file, when the compose wrote one.
func (amp) Template() render.Template {
	return render.Template{Command: "amp", Args: [][]string{{"--settings-file", "${dir}/settings.json"}}}
}
