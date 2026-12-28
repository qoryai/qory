package hostgit

import (
	"context"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
)

// isolatedFlags are the -c flags that [Isolated] adds to [Command]'s: no attribute file
// and no exclude file outside the repository.
var isolatedFlags = []string{"-c", "core.attributesFile=/dev/null", "-c", "core.excludesFile=/dev/null"}

// isolatedEnv are the variables that [Isolated] sets: no system and no global
// configuration file, no system attribute file, and no prompt.
var isolatedEnv = []string{
	"GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_ATTR_NOSYSTEM=1", "GIT_TERMINAL_PROMPT=0",
}

// isolatedDropped are the variables that [isolatedFrom] takes out before it adds
// [isolatedEnv]: the person's choice of configuration and attribute files,
// GIT_ATTR_SOURCE, the global pathspec settings, and an external diff program.
var isolatedDropped = []string{
	"GIT_CONFIG_NOSYSTEM", "GIT_CONFIG_GLOBAL", "GIT_CONFIG_SYSTEM", "GIT_ATTR_NOSYSTEM",
	"GIT_ATTR_SOURCE", "GIT_TERMINAL_PROMPT", "GIT_GLOB_PATHSPECS", "GIT_NOGLOB_PATHSPECS",
	"GIT_ICASE_PATHSPECS", "GIT_LITERAL_PATHSPECS", "GIT_EXTERNAL_DIFF", "GIT_DIFF_OPTS",
}

// Isolated is [Command] for a git that reads no configuration and no attributes from
// outside the repository: the system and the global configuration files are off, and so
// are core.attributesFile, core.excludesFile and the system's attribute file. It has
// Command's flags but for [explicitBare], so it reads no replace ref, and its environment
// has no protocol and no fetch of a missing object. qory makes the step clones of a run
// with it, so that a setting of this machine does not change the files that a step reads.
func Isolated(ctx context.Context, dir string, args ...string) (*exec.Cmd, error) {
	if err := Ready(ctx); err != nil {
		return nil, err
	}
	return commandIn(ctx, dir, isolatedFrom(envOf(ctx)), slices.Concat(isolatedFlags, args)...), nil
}

// IsolatedEnv is the environment of [Isolated]'s git, with no protocol and no fetch of a
// missing object, for a script that runs git by its name, such as the script of
// reviewcopy.FreshObjects: the folder of the git that Isolated runs is first on its PATH.
// The script passes its git the -c flags it needs. The error is the [*GitVersionError] of
// a git older than 2.38, or an [*exec.Error] when there is no git.
func IsolatedEnv(ctx context.Context) ([]string, error) {
	if err := Ready(ctx); err != nil {
		return nil, err
	}
	env := isolatedFrom(envOf(ctx))
	git, err := gitIn(env)
	if err != nil {
		return nil, err
	}
	for i, kv := range env {
		if value, ok := strings.CutPrefix(kv, "PATH="); ok {
			env[i] = "PATH=" + filepath.Dir(git) + string(filepath.ListSeparator) + value
		}
	}
	return slices.Concat(env, noProtocol), nil
}

// isolatedFrom is env, which [envFrom] made, without [isolatedDropped] and with
// [isolatedEnv].
func isolatedFrom(env []string) []string {
	out := slices.DeleteFunc(slices.Clone(env), func(kv string) bool {
		name, _, _ := strings.Cut(kv, "=")
		return slices.Contains(isolatedDropped, name)
	})
	return append(out, isolatedEnv...)
}
