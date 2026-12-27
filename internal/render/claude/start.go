package claude

import (
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/qoryai/qory/internal/render"
)

// emptyMCP is the MCP list a dispatched run of Claude Code is given when the harness has
// none: no server.
const emptyMCP = `{"mcpServers":{}}`

// HeadlessArgs are Claude Code's print mode: the session's events as JSON lines on
// stdout, in added to the folders Claude Code reads, and the prompt /<name> <arg>, the
// form of a skill and a command alike.
func (claude) HeadlessArgs(kind, name, arg, in string) ([]string, bool) {
	return []string{"--output-format", "stream-json", "--verbose", "--add-dir", in, "-p", "/" + name + " " + arg}, true
}

// HookArgs are [claude.HeadlessArgs] with prompt as it is and --agent, so the agent is
// the session's main agent.
func (claude) HookArgs(agent, prompt, in string) []string {
	return []string{"--agent", agent, "--output-format", "stream-json", "--verbose", "--add-dir", in, "-p", prompt}
}

// flags is Claude Code's flags that take a value. -p, --print takes none, and --debug and
// --tmux take one only after =. --teleport is left out: the reference does not show its
// form. --betas is listed as One; if it took several words, a command right after it
// would be read where Claude Code reads none.
// Source: https://code.claude.com/docs/en/cli-reference, read on 2026-11-27.
var flags = render.Flags{
	"--advisor":                            render.One,
	"--agent":                              render.One,
	"--agents":                             render.One,
	"--append-subagent-system-prompt":      render.One,
	"--append-subagent-system-prompt-file": render.One,
	"--append-system-prompt":               render.One,
	"--append-system-prompt-file":          render.One,
	"--autocompact":                        render.One,
	"--betas":                              render.One,
	"--correlation-id":                     render.One,
	"--debug-file":                         render.One,
	"--effort":                             render.One,
	"--environment":                        render.One,
	"--exec":                               render.One,
	"--fallback-model":                     render.One,
	"--input-format":                       render.One,
	"--json-schema":                        render.One,
	"--max-budget-usd":                     render.One,
	"--max-turns":                          render.One,
	"--metadata":                           render.One,
	"--model":                              render.One,
	"-n":                                   render.One,
	"--name":                               render.One,
	"--output-format":                      render.One,
	"--permission-mode":                    render.One,
	"--permission-prompt-tool":             render.One,
	"--permission-prompts":                 render.One,
	"--plugin-dir":                         render.One,
	"--plugin-url":                         render.One,
	"--ref":                                render.One,
	"--remote-control-session-name-prefix": render.One,
	"--session-id":                         render.One,
	"--setting-sources":                    render.One,
	"--settings":                           render.One,
	"--system-prompt":                      render.One,
	"--system-prompt-file":                 render.One,
	"--system-prompt-snapshot":             render.One,
	"--teammate-mode":                      render.One,
	"--tools":                              render.One,

	"--add-dir":       render.Many,
	"--allowedTools":  render.Many,
	"--allowed-tools": render.Many,
	"--channels":      render.Many,
	"--dangerously-load-development-channels": render.Many,
	"--disallowedTools":                       render.Many,
	"--disallowed-tools":                      render.Many,
	"--mcp-config":                            render.Many,

	"--cloud":          render.Optional,
	"--from-pr":        render.Optional,
	"--rc":             render.Optional,
	"--remote":         render.Optional,
	"--remote-control": render.Optional,
	"-r":               render.Optional,
	"--resume":         render.Optional,
	"-w":               render.Optional,
	"--worktree":       render.Optional,
}

// PromptAddress is the name of /<name> at the start of the prompt of [HeadlessArgs], or of
// a prompt that a person types, with the values of the flags before it skipped.
func (claude) PromptAddress(args []string) (string, bool) {
	return render.PromptCommand(args, "/", flags)
}

// DispatchedArgs are args with --strict-mcp-config, so Claude Code loads no MCP server
// but those of --mcp-config, --mcp-config with the harness's list, or an empty one
// when the harness has none, and --setting-sources user, which replaces any other value
// of it, so no settings of the checkout's .claude are read. The flags go before the
// arguments given after --, and the last is one that takes a single value, so
// --mcp-config, which takes several, never takes a word of those.
func (claude) DispatchedArgs(args []string) []string {
	out := make([]string, 0, len(args)+5)
	hasMCP := false
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--strict-mcp-config", strings.HasPrefix(a, "--setting-sources="):
			continue
		case a == "--setting-sources":
			i++
			continue
		case a == "--mcp-config", strings.HasPrefix(a, "--mcp-config="):
			hasMCP = true
		}
		out = append(out, a)
	}
	if !hasMCP {
		out = append(out, "--mcp-config", emptyMCP)
	}
	return append(out, "--strict-mcp-config", "--setting-sources", "user")
}

// SettingsFlag is --settings, which takes settings.json's path or its JSON.
func (claude) SettingsFlag() string { return "--settings" }

// AgentHomeVariable is CLAUDE_CONFIG_DIR: Claude Code reads its settings, CLAUDE.md,
// plugins, memory, .claude.json and transcripts from that folder.
func (claude) AgentHomeVariable() string { return "CLAUDE_CONFIG_DIR" }

// TranscriptFolder is projects: Claude Code writes each session's transcript at
// projects/<slug of the working folder>/<session id>.jsonl in its configuration
// directory.
func (claude) TranscriptFolder() string { return "projects" }

// sessionID is the shape of a session id of Claude Code, a UUID. --resume takes other
// words too, such as a session's name.
var sessionID = regexp.MustCompile(`^[0-9a-fA-F]{8}(-[0-9a-fA-F]{4}){3}-[0-9a-fA-F]{12}$`)

// maxSlug is the length up to which Claude Code names the folder of a working folder with
// its slug alone.
const maxSlug = 200

// notSlug is a character that Claude Code replaces with - in a slug.
var notSlug = regexp.MustCompile("[^a-zA-Z0-9]")

// SavedResults is projects/<slug of the working folder>/<session id>/tool-results, where
// Claude Code saves each long tool result as a file, opened with --add-dir by its path in
// the configuration directory, the one that Claude Code gives the agent. The session's
// transcript and those of other sessions stay outside that folder, so Claude Code still
// refuses them. The session id is the one of --resume or --session-id, or id, set with
// --session-id. A launch that continues or picks a conversation in another way has an id
// that only Claude Code knows, so it is as given.
//
// shortcut: no folder for a working folder whose slug is over [maxSlug], when a run's
// working folder has such a path; Claude Code adds a hash to that slug.
func (claude) SavedResults(args []string, home, cwd, id string) ([]string, string) {
	given := ""
	for i := 0; i < len(args) && args[i] != "--"; i = flags.After(args, i) {
		name, value, inWord := strings.Cut(args[i], "=")
		switch name {
		case "--resume", "-r", "--session-id":
			if !inWord && flags.After(args, i) > i+1 {
				value = args[i+1]
			}
			if !sessionID.MatchString(value) {
				return args, ""
			}
			given = value
		case "--continue", "-c", "--fork-session", "--from-pr", "--teleport":
			return args, ""
		}
	}
	slug := notSlug.ReplaceAllString(cwd, "-")
	if len(slug) > maxSlug {
		return args, ""
	}
	// Each flag has its value in the word: --add-dir takes several words, and would take
	// the prompt after it.
	var added []string
	if given == "" {
		given = id
		added = []string{"--session-id=" + id}
	}
	folder := filepath.Join(slug, given, "tool-results")
	added = append(added, "--add-dir="+filepath.Join(home, claude{}.TranscriptFolder(), folder))
	return slices.Concat(added, args), folder
}
