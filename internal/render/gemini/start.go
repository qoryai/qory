package gemini

import "github.com/qoryai/qory/internal/render"

// HeadlessArgs are Gemini CLI's prompt mode: the session's events as JSON lines on
// stdout, in added to the folders Gemini CLI reads, and the prompt /<name> <arg>, which
// runs a command. A headless session loads no skill as a command, so a skill has no form.
// Source: gemini --help and https://geminicli.com/docs/cli/headless, Gemini CLI 0.59.0.
func (gemini) HeadlessArgs(kind, name, arg, in string) ([]string, bool) {
	if kind != "commands" {
		return nil, false
	}
	return []string{"--output-format", "stream-json", "--include-directories", in, "-p", "/" + name + " " + arg}, true
}

// flags is Gemini CLI's flags that take a value. Gemini CLI parses its arguments with
// yargs: a string flag takes the next word unless that word is a flag, so it is Optional,
// and a flag declared with nargs 1, which takes a list, such as --include-directories,
// takes one word each time it is given. -p, --prompt and -i, --prompt-interactive take
// the prompt.
// Source: google-gemini/gemini-cli v0.71.1, packages/cli/src/config/config.ts.
var flags = render.Flags{
	"--admin-policy":             render.One,
	"--allowed-mcp-server-names": render.One,
	"--allowed-tools":            render.One,
	"--approval-mode":            render.Optional,
	"--delete-session":           render.Optional,
	"-e":                         render.One,
	"--extensions":               render.One,
	"--fake-responses":           render.Optional,
	"--include-directories":      render.One,
	"-m":                         render.Optional,
	"--model":                    render.Optional,
	"-o":                         render.Optional,
	"--output-format":            render.Optional,
	"--policy":                   render.One,
	"--record-responses":         render.Optional,
	"--session-file":             render.Optional,
	"--session-id":               render.Optional,

	"-r":         render.Optional,
	"--resume":   render.Optional,
	"-w":         render.Optional,
	"--worktree": render.Optional,

	"-i":                   render.Prompt,
	"-p":                   render.Prompt,
	"--prompt":             render.Prompt,
	"--prompt-interactive": render.Prompt,
}

// PromptAddress is the name of /<name> at the start of the prompt of [HeadlessArgs], the
// value of -p, or of a prompt that a person types, with the values of the flags before it
// skipped.
func (gemini) PromptAddress(args []string) (string, bool) {
	return render.PromptCommand(args, "/", flags)
}
