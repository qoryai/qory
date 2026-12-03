package cursor

import "github.com/qoryai/qory/internal/render"

// HeadlessArgs are the Cursor CLI's print mode: the session's events as JSON lines on
// stdout, in added to the workspace's folders, and the prompt /<name> <arg>, which runs a
// skill. Cursor renders no command, so a command has no form.
// Source: cursor-agent --help and https://cursor.com/docs/cli/headless, Cursor CLI 2026.09.10-fd3934a.
func (cursor) HeadlessArgs(kind, name, arg, in string) ([]string, bool) {
	if kind != "skills" {
		return nil, false
	}
	return []string{"--print", "--output-format", "stream-json", "--add-dir", in, "/" + name + " " + arg}, true
}

// flags is the Cursor CLI's flags that take a value. -p, --print takes none.
// Source: https://cursor.com/docs/cli/reference/parameters, read on 2026-11-27, and, for
// --add-dir, cursor-agent --help, Cursor CLI 2026.09.10-fd3934a.
var flags = render.Flags{
	"--add-dir":       render.One,
	"--api-key":       render.One,
	"-H":              render.One,
	"--header":        render.One,
	"--mode":          render.One,
	"--model":         render.One,
	"--output-format": render.One,
	"--plugin-dir":    render.One,
	"--sandbox":       render.One,
	"--workspace":     render.One,
	"--worktree-base": render.One,

	"--resume":   render.Optional,
	"-w":         render.Optional,
	"--worktree": render.Optional,
}

// PromptAddress is the name of /<name> at the start of the prompt of [HeadlessArgs], or of
// a prompt that a person types, with the values of the flags before it skipped.
func (cursor) PromptAddress(args []string) (string, bool) {
	return render.PromptCommand(args, "/", flags)
}
