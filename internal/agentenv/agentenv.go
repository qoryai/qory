// Package agentenv names the environment variables that change what the agent does
// beyond what its run sets: its runtime's and qory's settings, its telemetry, its tool
// servers, and what a program or a shell loads before it starts. A run's build
// stops on an image or a development container configuration that sets one, and a
// walled run of Claude Code drops the image's values of them, but for the gateway's
// placeholders. Both guard against the values an image or a configuration leaves in
// place, not against a program of the image or a command of the repository, which runs
// as the agent's user in the agent's container; against those, the boundary is the
// wall. This is the one list of them; whatever else reads them reads it here.
package agentenv

import (
	"slices"
	"strings"
)

// fixedPrefixes start the names of qory's, the tool servers' and OpenTelemetry's
// variables.
var fixedPrefixes = []string{"QORY_", "MCP_", "OTEL_"}

// Names are the variables that load code into a program or a shell before it starts:
// node's options and module path, the dynamic linker's preload and audit libraries,
// and the files bash and sh read first.
var Names = []string{"NODE_OPTIONS", "NODE_PATH", "LD_PRELOAD", "LD_AUDIT", "BASH_ENV", "ENV"}

// Runtime is what one runtime adds to the variables that change what the agent does,
// from its descriptor: Prefixes, its env_prefixes, such as CLAUDE_, and Denies, its
// secrets.denies, such as OPENAI_BASE_URL.
type Runtime struct {
	Prefixes, Denies []string
}

// Prefixes start the names of qory's, the tool servers' and OpenTelemetry's variables,
// and those of the variables each of runtimes reads its settings from.
func Prefixes(runtimes ...Runtime) []string {
	out := slices.Clone(fixedPrefixes)
	for _, rt := range runtimes {
		out = append(out, rt.Prefixes...)
	}
	return out
}

// Widens reports whether name is one of [Names], starts with one of [Prefixes] of
// runtimes, or is one that one of runtimes denies. Names are compared exactly, case
// included, as the environment compares them.
func Widens(name string, runtimes ...Runtime) bool {
	for _, p := range Prefixes(runtimes...) {
		if strings.HasPrefix(name, p) {
			return true
		}
	}
	if slices.Contains(Names, name) {
		return true
	}
	return slices.ContainsFunc(runtimes, func(rt Runtime) bool { return slices.Contains(rt.Denies, name) })
}

// Widening is the names among names that [Widens] reports for runtimes, in their order,
// each once.
func Widening(names []string, runtimes ...Runtime) []string {
	var out []string
	for _, n := range names {
		if Widens(n, runtimes...) && !slices.Contains(out, n) {
			out = append(out, n)
		}
	}
	return out
}
