package opencode

import (
	"strings"

	"github.com/qoryai/qory/internal/render"
)

// HeadlessArgs are opencode run: the session's events as JSON lines on stdout, and the
// command name with arg as its arguments. OpenCode has no flag that adds a folder, so in
// is not passed, and it runs no skill by its name, so a skill has no form.
// Source: opencode run --help and https://opencode.ai/docs/cli/, OpenCode 1.18.31.
func (opencode) HeadlessArgs(kind, name, arg, in string) ([]string, bool) {
	if kind != "commands" {
		return nil, false
	}
	return []string{"run", "--format", "json", "--command", name, arg}, true
}

// flags is the flags of opencode run that take a value, --log-level of every opencode
// command among them. OpenCode parses its arguments with yargs: a string or number flag
// takes the next word unless that word is a flag, so it is Optional, and --file takes
// the next words up to a flag.
// Source: anomalyco/opencode v1.18.31, packages/opencode/src/cli/cmd/run.ts, the same
// in v1.19.6.
var flags = render.Flags{
	"--agent":        render.Optional,
	"--attach":       render.Optional,
	"--command":      render.Optional,
	"--dir":          render.Optional,
	"--format":       render.Optional,
	"--log-level":    render.Optional,
	"-m":             render.Optional,
	"--model":        render.Optional,
	"-p":             render.Optional,
	"--password":     render.Optional,
	"--port":         render.Optional,
	"--replay-limit": render.Optional,
	"-s":             render.Optional,
	"--session":      render.Optional,
	"--title":        render.Optional,
	"-u":             render.Optional,
	"--username":     render.Optional,
	"--variant":      render.Optional,

	"-f":     render.Many,
	"--file": render.Many,
}

// PromptAddress is the value of --command, as [HeadlessArgs] passes it or as
// --command=<name>, before any --, with the values of the other flags skipped, so the
// value of another flag is not read as --command. A --command followed by a flag has no
// value, as OpenCode reads it. False when args have no such value.
func (opencode) PromptAddress(args []string) (string, bool) {
	for i := 0; i < len(args); i = flags.After(args, i) {
		a := args[i]
		switch {
		case a == "--":
			return "", false
		case a == "--command":
			if i+1 == len(args) || strings.HasPrefix(args[i+1], "-") && len(args[i+1]) > 1 {
				continue
			}
			return args[i+1], args[i+1] != ""
		case strings.HasPrefix(a, "--command="):
			name := strings.TrimPrefix(a, "--command=")
			return name, name != ""
		}
	}
	return "", false
}
