// Package copilot renders for GitHub Copilot CLI, which reads agents from .github/agents,
// every *.json hook file in .github/hooks, AGENTS.md at the checkout root, and skills from
// .agents/skills. All four are linked into the checkout, the two under .github softly, so
// a repository's agents and hooks keep their place. The harness's hook files are linked as
// .github/hooks/qory-<name>, see [hookFile]. The model is a user setting in Copilot and is
// not written, and Copilot CLI reads no project prompt files and has no output styles, so
// commands and output styles are skipped. .github is the repository's, so a files entry named copilot/<path> is not
// reached through a directory link: each gets a soft link at .github/<path>, which is how
// a module ships .github/copilot-instructions.md or
// .github/instructions/web.instructions.md.
//
// The paths under .github a files entry may not take, see [render.Reserved]:
//
//	agents     agents are linked there; ship it as agents/<name>
//	hooks      hooks are linked there; ship it as hooks/<name>
//	workflows  GitHub runs it on every push
//	mcp.json   qory starts Copilot with it; ship a server as mcp/<name>.json
//	workspace  qory puts the skills and agents there; ship them as skills/<name> and agents/<name>.md
//
// Copilot CLI also takes a harness from outside the checkout: --add-dir loads a
// directory's .github/skills and .github/agents as trusted configuration, and
// --additional-mcp-config takes a file of servers for one session. The runtime's
// directory contains workspace/.github with the skills linked and the agents written, and
// mcp.json with the servers when the compose contains one, so the MCP kind has a place
// there and is not skipped. The hooks, the instructions and the files entries are read
// from the checkout alone. [Template] passes both.
package copilot

import (
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/qoryai/qory/internal/compose"
	"github.com/qoryai/qory/internal/render"
	"github.com/qoryai/qory/internal/runtimeinstall"
)

// Runtime is the target.runtime value for GitHub Copilot CLI, and the name of its
// directory in the home.
const Runtime = "copilot"

// hookFile is the name in hooks/ and .github/hooks of settings/copilot/<file>: qory-<file>.
// Copilot CLI loads every *.json in .github/hooks, so a repository's hooks.json stays and
// runs too. A file qory did not write at a qory- name is passed over, like any soft link.
func hookFile(file string) string { return "qory-" + file }

// copilot implements [render.Runtime] for GitHub Copilot CLI.
type copilot struct{}

func init() { render.Register(copilot{}) }

// Name is the target.runtime value.
func (copilot) Name() string { return Runtime }

// Title is the program's name as a person reads it.
func (copilot) Title() string { return runtimeinstall.DisplayName(Runtime) }

// Links are soft .github/agents and .github/hooks, into the subdirectories of the
// runtime's directory, a hard .agents/skills, a soft AGENTS.md at the checkout root, and
// one soft .github/<path> per files entry of the runtime, pointing at copilot/<path>.
// Everything under .github is soft because a repository commonly owns it, and AGENTS.md
// is left out when the compose produced no instructions. A nil res lists no files links,
// because only a compose knows them; [render.LinkInto] and [render.Unlink] find the ones
// a previous compose wrote by their targets.
func (copilot) Links(res *compose.Result) []render.Link {
	links := []render.Link{
		{Checkout: ".github/agents", Home: Runtime + "/agents", Soft: true},
		{Checkout: ".github/hooks", Home: Runtime + "/hooks", Soft: true},
		{Checkout: ".agents/skills", Home: "skills"},
	}
	if res == nil || res.Instructions != "" {
		links = append(links, render.Link{Checkout: "AGENTS.md", Home: "AGENTS.md", Soft: true})
	}
	if res != nil {
		for _, e := range res.Entries {
			if path, ok := render.FileFor(e, Runtime); ok {
				links = append(links, render.Link{Checkout: ".github/" + path, Home: Runtime + "/" + path, Soft: true})
			}
		}
	}
	return links
}

// CheckoutParts are what the package comment lists as read from the checkout alone.
func (copilot) CheckoutParts() []string {
	return []string{"hooks", render.Instructions, render.FilesKind}
}

// Skips are commands and output styles: Copilot CLI reads no project prompt files and has
// no output styles.
func (copilot) Skips() []string { return []string{"commands", "output-styles"} }

// textMCPFile is the refusal of a module that ships mcp.json, with the path the module
// ships and the module's name, see [render.Reserved].
const textMCPFile = "Remove `%s` from module %s.\n  qory starts Copilot with a file of that name that has the MCP servers of the modules; ship a server as `mcp/<name>.json`."

// textWorkspace is the refusal of a module that ships a file under workspace, with the
// path the module ships and the module's name, see [render.Reserved].
const textWorkspace = "Remove `%s` from module %s.\n  qory puts the skills and agents of the modules there for Copilot; ship a skill as `skills/<name>` and an agent as `agents/<name>.md`."

// Reserved are the agents and hooks directories Render writes, workflows, where a file is
// a GitHub Actions workflow the repository did not commit, and mcp.json and workspace,
// which Render writes for a launch from outside the checkout.
func (copilot) Reserved() []render.Reserved {
	return []render.Reserved{
		{Path: "agents", Why: "agents are linked there; ship it as agents/<name>"},
		{Path: "hooks", Why: "hooks are linked there; ship it as hooks/<name>"},
		{Path: "workflows", Why: "GitHub runs it on every push"},
		{Path: "mcp.json", Refusal: textMCPFile},
		{Path: "workspace", Refusal: textWorkspace},
	}
}

// effortKey is the frontmatter key a Copilot CLI agent file takes its effort value in.
const effortKey = "reasoning-effort"

// editTools are the tool names that Copilot CLI maps to its edit tools, as an agent's
// tools key writes them, in any case. The harness's guard of the files an agent writes
// takes the same Copilot tools as writes.
var editTools = []string{"Write", "Edit", "MultiEdit", "NotebookEdit", "edit", "create", "apply_patch", "str_replace_editor"}

// isEdit reports whether the tool t is one of [editTools], in any case.
func isEdit(t string) bool {
	return slices.ContainsFunc(editTools, func(e string) bool { return strings.EqualFold(e, t) })
}

// noEdit takes the tools in [editTools] out of front's tools when src has writes: [], an
// agent that may write no file. Claude Code and Codex keep such an agent from writing,
// and Copilot CLI has nothing that does, so the agent gets no tool that edits files.
// tools keeps its form, a comma-separated string or a list, and is an empty list when
// nothing is left. A tools key that is missing, null or * stays as it is, and so does a
// string with no such tool.
//
// shortcut: an agent with no tools key, or *, keeps every tool on Copilot CLI, the edit
// tools too; replace when qory knows every tool of Copilot CLI.
func noEdit(src, front map[string]any) {
	if writes, ok := src["writes"].([]any); !ok || len(writes) != 0 {
		return
	}
	switch tools := front["tools"].(type) {
	case string:
		var kept []string
		dropped := false
		for _, t := range strings.Split(tools, ",") {
			if t = strings.TrimSpace(t); isEdit(t) {
				dropped = true
			} else if t != "" {
				kept = append(kept, t)
			}
		}
		switch {
		case !dropped:
		case len(kept) == 0:
			front["tools"] = []any{}
		default:
			front["tools"] = strings.Join(kept, ", ")
		}
	case []any:
		kept := []any{}
		for _, t := range tools {
			if s, ok := t.(string); !ok || !isEdit(s) {
				kept = append(kept, t)
			}
		}
		front["tools"] = kept
	}
}

// Render writes agents/<name>.agent.md per agent with the agent's name, description,
// tools and model, and the effort of the agent's tier entry as reasoning-effort, and each
// settings/copilot/<name> file into hooks/ under the name [hookFile] returns, so
// settings/copilot/hooks.json reaches .github/hooks/qory-hooks.json.
// An agent with writes: [] gets no tool that edits files, see [noEdit].
// Both directories are created even when nothing goes in them. The target model reaches
// no file, because Copilot keeps the model in a user setting.
func (copilot) Render(res *compose.Result, dir, home string) error {
	for _, sub := range []string{"agents", "hooks"} {
		if err := os.MkdirAll(filepath.Join(dir, sub), 0o755); err != nil {
			return err
		}
	}
	if err := render.WriteAgentsEffort(res, render.Bare, dir, "agents", ".agent.md", effortKey, noEdit, "name", "description", "tools", "model"); err != nil {
		return err
	}
	if err := render.WriteSettingsAs(res, Runtime, filepath.Join(dir, "hooks"), home, nil, nil, hookFile); err != nil {
		return err
	}
	if servers := res.MCPFor(home); servers != nil {
		if err := render.WriteJSON(dir, "mcp.json", map[string]any{"mcpServers": servers}); err != nil {
			return err
		}
	}
	github := filepath.Join(dir, "workspace", ".github")
	if err := render.PlaceEntries(copilot{}, res, github, render.Bare, "skills"); err != nil {
		return err
	}
	return render.WriteAgentsEffort(res, render.Bare, github, "agents", ".agent.md", effortKey, noEdit, "name", "description", "tools", "model")
}

// Template starts Copilot CLI with the workspace directory for the skills and agents,
// and the servers when the compose wrote them.
func (copilot) Template() render.Template {
	return render.Template{Command: "copilot", Args: [][]string{{"--add-dir", "${dir}/workspace"}, {"--additional-mcp-config", "@${dir}/mcp.json"}}}
}

// AgentEfforts are the levels Copilot CLI names for an agent file's reasoning-effort
// across its models (CLI changelog 1.0.66 and 1.0.88). Which of them a model offers
// depends on the model; Copilot CLI reports a level the model does not offer and leaves
// it unapplied.
func (copilot) AgentEfforts() []string {
	return []string{"minimal", "low", "medium", "high", "xhigh", "max"}
}
