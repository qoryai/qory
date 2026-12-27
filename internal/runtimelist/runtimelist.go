// Package runtimelist reads Forager's runtime list, the contract's runtimes.json: for
// each runtime Forager ships a descriptor for, its name and title, the variables Forager
// sets in each launch of it and those it sets in the processes it starts, what qory
// keeps from an agent: the folders of the runtime's system-wide settings, the folders of
// a project that hold its settings, and the variables that change what it does; where
// qory installs its program from; and its limits on the agent's shell calls.
package runtimelist

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"sync"

	"github.com/qoryai/forager/contracts"
	integrations "github.com/qoryai/integrations/contracts"
)

// Runtime is one runtime of the list. Only these members are read, by exact case.
type Runtime struct {
	// Name is the runtime's name, such as claude.
	Name string `json:"name,case:strict"`
	// Title is the program's name as a person reads it, such as Claude Code.
	Title string `json:"title,case:strict"`
	// Fixed is the values Forager sets in every launch of the runtime, by name.
	Fixed map[string]string `json:"fixed,case:strict"`
	// AgentVariables is the names the runtime sets in the processes it starts, to mark
	// them as run by an agent.
	AgentVariables []string `json:"agent_variables,case:strict"`
	// SystemConfig is the folders, absolute paths, where the runtime reads settings
	// that apply over a user's, such as /etc/claude-code.
	SystemConfig []string `json:"system_config,case:strict"`
	// ProtectedFolders is the names of the folders of a project that hold the
	// runtime's settings for it, such as .claude.
	ProtectedFolders []string `json:"protected_folders,case:strict"`
	// EnvPrefixes is the first characters of the variables the runtime reads its
	// settings from, such as CLAUDE_.
	EnvPrefixes []string `json:"env_prefixes,case:strict"`
	// Denies is the variables the session leaves out of a server's set for the
	// runtime, its descriptor's secrets.denies.
	Denies []string `json:"denies,case:strict"`
	// Install is where qory installs the runtime's program from, nil for a runtime
	// that qory does not install.
	Install *Install `json:"install,omitempty,case:strict"`
	// Limits is the runtime's limits on the agent's shell calls, nil when it has none.
	Limits *Limits `json:"limits,omitempty,case:strict"`
}

// Install is a runtime's install block: Source, the npm package whose dist-tag DistTag is
// the newest version; Platforms, the package of each platform's build, in the order
// written; and Layout, where the program is in that package.
type Install struct {
	Source struct {
		Package string `json:"package,case:strict"`
		DistTag string `json:"dist_tag,case:strict"`
	} `json:"source,case:strict"`
	Platforms []Platform `json:"platforms,case:strict"`
	Layout    struct {
		// Program is the program's path in the tarball, or in the folder when Folder has
		// one for the platform.
		Program string `json:"program,case:strict"`
		// Folder is, by <os>/<arch>, the tarball's folder that an install extracts whole.
		Folder map[string]string `json:"folder,case:strict"`
		// Files are the other files that the folder must contain.
		Files []string `json:"files,case:strict"`
		// PlatformFiles is, by <os>/<arch>, the list for a platform whose folder has
		// other files, in place of Files.
		PlatformFiles map[string][]string `json:"platform_files,case:strict"`
	} `json:"layout,case:strict"`
}

// Platform is one build of a runtime: its OS and architecture as an OCI platform names
// them, the npm package that has the build, and Suffix, what follows the runtime's
// version in the version of Package that has the build.
type Platform struct {
	OS      string `json:"os,case:strict"`
	Arch    string `json:"arch,case:strict"`
	Package string `json:"package,case:strict"`
	Suffix  string `json:"suffix,case:strict"`
}

// Name is the platform as <os>/<arch>, such as linux/amd64.
func (p Platform) Name() string { return p.OS + "/" + p.Arch }

// Limits is a runtime's limits on the agent's shell calls: ShellCallMaxMS, the most
// milliseconds one shell call runs, nil when the runtime has no such cap;
// ShellCallSetting, the variable that sets the cap, empty when the runtime has none; and
// BackgroundCalls, whether the runtime can run a shell call in the background, nil when
// the descriptor does not say.
type Limits struct {
	ShellCallMaxMS   *int64 `json:"shell_call_max_ms,case:strict"`
	ShellCallSetting string `json:"shell_call_setting,case:strict"`
	BackgroundCalls  *bool  `json:"background_calls,case:strict"`
}

// textUnread is the error of a runtime list that does not read, with its cause.
const textUnread = "Install qory again: its list of runtimes can't be read.\n%w"

// Forager is Forager's runtime list, the runtimes.json compiled into qory, in its order:
// the runtimes Forager ships a descriptor for. It is read once, see [From].
var Forager = sync.OnceValues(func() ([]Runtime, error) {
	return From(func() ([]byte, error) { return fs.ReadFile(contracts.FS, "runtimes.json") })
})

// From reads the runtime list that read returns, with [Read]. An error of either is
// wrapped once: Install qory again, then the cause.
func From(read func() ([]byte, error)) ([]Runtime, error) {
	b, err := read()
	if err == nil {
		var list []Runtime
		if list, err = Read(b); err == nil {
			return list, nil
		}
	}
	return nil, fmt.Errorf(textUnread, err)
}

// Read reads b, a runtimes.json, in its order. A member of a runtime that [Runtime] does
// not define is not read. A runtime whose must_understand lists such a member, or is not
// a list of JSON Pointers, is an error, which contains the runtime's place in the list.
func Read(b []byte) ([]Runtime, error) {
	var list struct {
		Runtimes []json.RawMessage `json:"runtimes,case:strict"`
	}
	if err := json.Unmarshal(b, &list); err != nil {
		return nil, fmt.Errorf("runtimes.json: %w", err)
	}
	out := make([]Runtime, 0, len(list.Runtimes))
	for i, raw := range list.Runtimes {
		if err := integrations.CheckMustUnderstand(raw, Runtime{}); err != nil {
			return nil, fmt.Errorf("runtimes.json: runtime %d: %w", i+1, err)
		}
		var rt Runtime
		if err := json.Unmarshal(raw, &rt); err != nil {
			return nil, fmt.Errorf("runtimes.json: runtime %d: %w", i+1, err)
		}
		out = append(out, rt)
	}
	return out, nil
}

// Encode is list as a runtimes.json that [Read] reads back: the runtimes of one run,
// which qory hands from the host to the build behind the run's wall.
func Encode(list []Runtime) ([]byte, error) {
	return json.Marshal(struct {
		Runtimes []Runtime `json:"runtimes"`
	}{list})
}
