// Package hostgit is the one way qory runs git on this machine.
//
// Git on this machine reads a repository's configuration from inside it, so a key there
// can make git run a program: a hook, an fsmonitor, a filter, an ssh command. [Command]
// makes every git command qory runs:
//
//   - with the hooks directory and fsmonitor off, the ext:: transport off, submodules
//     left alone, and replace refs and the commit-graph not read, through -c flags that
//     win over every configuration file. A replace ref or a commit-graph can give a
//     commit other parents, so that git on this machine reads a branch's commits as on
//     its base.
//     core.hooksPath covers only the hooks directory: a hook that a configuration
//     defines, hook.<name>.command with hook.<name>.event, still runs;
//   - with the variables that would add configuration or choose another repository or
//     git's programs dropped from the environment, and the pager and the editors set to
//     programs that do nothing. GIT_SSH, GIT_SSH_COMMAND, GIT_ASKPASS,
//     GIT_PROXY_COMMAND, GIT_EXTERNAL_DIFF and XDG_CONFIG_HOME are kept from the
//     person's environment, which is sound only while nothing loads qory's environment
//     from a file a run wrote;
//   - with no protocol and no fetch of a missing object, see [noProtocol]. The one git
//     that reaches a remote, or a repository by its path, is made by [Remote].
//
// [Command]'s git also takes no bare repository that it finds in dir or above it, see
// [explicitBare].
//
// [Unchecked] makes git for a command that reads no repository, such as git config
// --file, with the same flags and the same rules for the environment, applied to an
// environment its caller gives. Both run the first git on the PATH, by its path with its
// symbolic links resolved. [Isolated] makes git that reads no configuration or attribute
// file outside the repository, and [IsolatedEnv] returns that environment for a script
// that runs git by its name, with the folder of that git first on the PATH.
package hostgit

import (
	"bytes"
	"context"
	"crypto/rand"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
)

// flags are the -c flags every git command gets. A -c flag is read after every
// configuration file, so each wins over a repository's setting of the same key, an
// included one too.
var flags = []string{
	"-c", "core.hooksPath=/dev/null",
	"-c", "core.fsmonitor=false",
	"-c", "protocol.ext.allow=never",
	"-c", "diff.ignoreSubmodules=all",
	"-c", "submodule.recurse=false",
	"-c", "fetch.recurseSubmodules=false",
	"-c", "core.useReplaceRefs=false",
	"-c", "core.commitGraph=false",
}

// Flags returns the -c flags that every git command gets, for a git that this package
// does not start, such as each git of the suite's script.
func Flags() []string { return slices.Clone(flags) }

// explicitBare are the flags of [Command] and not of the other gits of this package, which
// also run in bare repositories: those that qory makes, and a person's own in qory worktree.
// With these flags git opens a bare repository only when --git-dir or GIT_DIR names it, not
// one that it finds in a folder of a checkout. A repository of a .git stays allowed.
var explicitBare = []string{"-c", "safe.bareRepository=explicit"}

// pinnedCore are the flags of [PinnedCore].
var pinnedCore = []string{
	"-c", "core.filemode=true", "-c", "core.symlinks=true", "-c", "core.ignorecase=false",
	"-c", "core.precomposeunicode=false", "-c", "core.excludesFile=/dev/null",
}

// PinnedCore returns the -c flags of the core keys of a file system with case, modes and
// symlinks, and of no excludes file, for a git that stages what an agent left: with the
// values that a .git/config may set instead, git add records no change of a file's mode, a
// link that a file replaced, or a name that differs in case alone. The restore of a hook's
// changes takes them. The push step takes them too, with core.ignorecase as the disk of the
// checkout needs it.
func PinnedCore() []string { return slices.Clone(pinnedCore) }

// noProtocol are the variables of every git but the ones of [Remote] and [LazyFetch]. A
// read of an object that a repository with a promisor remote does not have starts git
// fetch, which runs programs of the repository's configuration. GIT_NO_LAZY_FETCH stops
// that fetch on a git that reads it. GIT_ALLOW_PROTOCOL wins over each protocol key of a
// configuration file, and the one protocol it allows has a name made for this process:
// with a name that is known before, such as none, a remote with vcs = none and the alias
// remote-none pass the check and run the alias.
var noProtocol = []string{"GIT_ALLOW_PROTOCOL=" + NoProtocolName(), NoLazyFetch}

// NoProtocolName returns a new name of a protocol that no git has, for GIT_ALLOW_PROTOCOL:
// none- and 26 random letters and digits, see [noProtocol].
func NoProtocolName() string { return "none-" + rand.Text() }

// NoLazyFetch is the variable that stops the fetch of a missing object, which [Remote]'s
// git has too, and so does each git of the suite's script, which runs in a container.
const NoLazyFetch = "GIT_NO_LAZY_FETCH=1"

// NoFetch returns the -c flags of every git with [noProtocol], for a git that does not
// read GIT_NO_LAZY_FETCH: what git fetch runs before it checks the protocol.
func NoFetch() []string { return slices.Clone(noFetch) }

// noFetch are the flags of [NoFetch].
var noFetch = []string{
	"-c", "fetch.bundleURI=",
	"-c", "core.alternateRefsCommand=:",
	"-c", "maintenance.auto=false",
	"-c", "gc.auto=0",
}

// NoProtocol reports whether kv is the variable that gives a git of this package no
// protocol. Code that drops git's variables from such a git's environment keeps it.
func NoProtocol(kv string) bool { return kv == noProtocol[0] }

// dropped are the variables taken out of git's environment: the ones that add
// configuration git would read after the repository's files, the one that chooses git's
// programs, and the ones that choose another repository than the one in dir. The
// variables that choose the global and the system configuration file stay: those
// files are the person's.
var dropped = []string{
	"GIT_CONFIG", "GIT_CONFIG_PARAMETERS", "GIT_CONFIG_COUNT", "GIT_EXEC_PATH",
	"GIT_DIR", "GIT_WORK_TREE", "GIT_COMMON_DIR", "GIT_INDEX_FILE", "GIT_OBJECT_DIRECTORY",
	"GIT_ALTERNATE_OBJECT_DIRECTORIES", "GIT_NAMESPACE",
}

// quiet are the variables set for every git command: no pager, and editors that do
// nothing.
var quiet = []string{"GIT_PAGER=cat", "GIT_EDITOR=:", "GIT_SEQUENCE_EDITOR=:"}

// Env is the environment of every git command [Command] makes, but for [noProtocol], which
// this package adds to the command alone: this process's, without
// the [dropped] variables and every GIT_CONFIG_KEY_<n> and GIT_CONFIG_VALUE_<n>, with
// the PATH's empty and relative entries taken out, /usr/bin:/bin when none is left or
// there is no PATH, and with the pager and the editors set to programs that do nothing.
// git finds its helpers and the programs it runs through the PATH, such as ssh: an
// empty or relative entry is taken from the working folder, which is the checkout, and
// a shell git starts with no PATH takes a default one, which may end in the working
// folder.
func Env() []string { return envFrom(os.Environ()) }

// baseKey is the key of the environment [WithBase] adds to a context.
type baseKey struct{}

// WithBase returns ctx with base as the environment that every git started with it
// starts from, in place of this process's: [Ready] and [Command] take base as [Env]
// takes this process's. A pool that fetches a run's code in its process sets the
// environment of its commands, whose PATH lists no entry in the folder walled runs
// write to.
func WithBase(ctx context.Context, base []string) context.Context {
	return context.WithValue(ctx, baseKey{}, slices.Clone(base))
}

// Base is the environment that a git started with ctx starts from: the one [WithBase]
// set, or this process's.
func Base(ctx context.Context) []string {
	if base, ok := ctx.Value(baseKey{}).([]string); ok {
		return base
	}
	return os.Environ()
}

type fromRootKey struct{}

// FromRoot returns ctx for a git in the checkout of a member: each git started with it starts in
// the root folder and goes to its folder itself. The git of a member can be the shim of a version
// manager, which picks the program that it starts by a file of its working folder, and a
// repository can have that file.
func FromRoot(ctx context.Context) context.Context {
	return context.WithValue(ctx, fromRootKey{}, true)
}

// envOf is [Env] for a git started with ctx: [Base] of ctx in place of this process's
// environment.
func envOf(ctx context.Context) []string { return envFrom(Base(ctx)) }

// envFrom is [Env] with base in place of this process's environment.
func envFrom(base []string) []string {
	var env []string
	path := false
	for _, kv := range base {
		name, value, _ := strings.Cut(kv, "=")
		if drop(name) {
			continue
		}
		if name == "PATH" {
			kv, path = name+"="+absoluteEntries(value), true
		}
		env = append(env, kv)
	}
	if !path {
		env = append(env, "PATH="+fallbackPath)
	}
	return append(env, quiet...)
}

// absoluteEntries is the PATH value path with only its absolute entries, in order; with
// none, [fallbackPath], since a shell git starts may search its working folder for an
// empty PATH.
func absoluteEntries(path string) string {
	var kept []string
	for _, dir := range filepath.SplitList(path) {
		if filepath.IsAbs(dir) {
			kept = append(kept, dir)
		}
	}
	if len(kept) == 0 {
		return fallbackPath
	}
	return strings.Join(kept, string(filepath.ListSeparator))
}

// fallbackPath is the PATH git gets when the person's holds no absolute entry.
const fallbackPath = "/usr/bin:/bin"

func drop(name string) bool {
	if strings.HasPrefix(name, "GIT_CONFIG_KEY_") || strings.HasPrefix(name, "GIT_CONFIG_VALUE_") {
		return true
	}
	for _, d := range dropped {
		if name == d {
			return true
		}
	}
	for _, q := range quiet {
		if n, _, _ := strings.Cut(q, "="); name == n {
			return true
		}
	}
	return false
}

// Command returns git with args, to run in dir. A caller sets the output, adds to Env and
// runs it. It is the git for a folder whose content others can write: git fails in a bare
// repository that --git-dir or GIT_DIR does not name, see [explicitBare]. The error is the
// [*GitVersionError] of a git older than 2.38; with no git, the returned command fails when
// it runs.
func Command(ctx context.Context, dir string, args ...string) (*exec.Cmd, error) {
	if err := Ready(ctx); err != nil {
		return nil, err
	}
	return command(ctx, dir, slices.Concat(explicitBare, args)...), nil
}

// command is git with the flags and environment of [Command], without [Ready]: the git
// [gitIn] finds on the PATH of [Env], made from [Base] of ctx, never one on that PATH
// that Env leaves out.
func command(ctx context.Context, dir string, args ...string) *exec.Cmd {
	return commandIn(ctx, dir, envOf(ctx), args...)
}

// commandIn is [command] with env, which [envFrom] made, in place of [Env]. Every git
// qory runs on this machine is made here, but the ones of [Remote] and [LazyFetch].
func commandIn(ctx context.Context, dir string, env []string, args ...string) *exec.Cmd {
	return commandOf(ctx, dir, slices.Concat(env, noProtocol), slices.Concat(flags, noFetch, args))
}

// commandOf is git with all of its arguments and environment, at [gitIn]'s path. With a ctx of
// [FromRoot], dir is an argument.
func commandOf(ctx context.Context, dir string, env, args []string) *exec.Cmd {
	c := exec.CommandContext(ctx, "git", args...)
	c.Dir = dir
	if abs, err := filepath.Abs(dir); err == nil && ctx.Value(fromRootKey{}) != nil {
		c.Dir, c.Args = string(filepath.Separator), slices.Insert(c.Args, 1, "-C", abs)
	}
	c.Env = env
	c.Path, c.Err = gitIn(c.Env)
	if c.Err == nil {
		// Every git qory runs starts here: a git [Ready] found too old does not start.
		c.Err = known(c.Path)
	}
	return c
}

// Unchecked returns git with args, to run in dir, for a command that reads no
// repository, such as git config --file with GIT_CEILING_DIRECTORIES set so that dir is
// in none. Its environment is base, as [Env] takes this process's: the git it runs is
// the one the PATH of base finds after Env's rules, and it stops, as Command does, on a
// git older than 2.38.
func Unchecked(ctx context.Context, dir string, base []string, args ...string) (*exec.Cmd, error) {
	env := envFrom(base)
	if err := ready(ctx, env); err != nil {
		return nil, err
	}
	return commandIn(ctx, dir, env, args...), nil
}

// Remote is [Unchecked] for the one command that reaches a remote, or a repository by its
// path, such as git fetch, git push or git clone: the protocols are the ones that the
// caller's flags, the configuration and base allow. A folder that a run can write gets a
// git of Remote only after the check of its .git that the push step makes.
func Remote(ctx context.Context, dir string, base []string, args ...string) (*exec.Cmd, error) {
	env := envFrom(base)
	if err := ready(ctx, env); err != nil {
		return nil, err
	}
	return commandOf(ctx, dir, slices.Concat(env, []string{NoLazyFetch}), slices.Concat(flags, args)), nil
}

// AskNothing is the variable that keeps ssh from asking in the terminal, for a git of [Remote]
// in dir with the environment base; none when the person chose the ssh that git runs. The look
// for core.sshCommand reads no configuration of a repository around dir.
func AskNothing(ctx context.Context, dir string, base []string) ([]string, error) {
	if os.Getenv("GIT_SSH_COMMAND") != "" || os.Getenv("GIT_SSH") != "" {
		return nil, nil
	}
	config, err := Unchecked(ctx, dir, base, "config", "--get", "core.sshCommand")
	if err != nil {
		return nil, err
	}
	config.Env = append(config.Env, "GIT_CEILING_DIRECTORIES="+filepath.Dir(dir))
	if out, _ := config.Output(); len(bytes.TrimSpace(out)) > 0 {
		return nil, nil
	}
	return []string{"GIT_SSH_COMMAND=ssh -o BatchMode=yes"}, nil
}

// LazyFetch is [Unchecked] for a git of a person's qory worktree command that needs the
// objects which a partial clone leaves out: git fetches each missing one from the promisor
// remote, with any protocol that the configuration and base allow, as a git that the person
// runs there does. internal/worktree alone calls it.
func LazyFetch(ctx context.Context, dir string, base []string, args ...string) (*exec.Cmd, error) {
	env := envFrom(base)
	if err := ready(ctx, env); err != nil {
		return nil, err
	}
	return commandOf(ctx, dir, env, slices.Concat(flags, args)), nil
}

// gitIn returns the git that the PATH of env finds: the first entry that holds a file
// named git that is regular and may be run, by its path with every symbolic link of the
// entry and of the file resolved, so git runs the file found: a symbolic link pointed
// elsewhere after the search is not followed again. With none, the error is an
// [*exec.Error] for [exec.ErrNotFound].
func gitIn(env []string) (string, error) {
	path := ""
	for _, kv := range env {
		if value, ok := strings.CutPrefix(kv, "PATH="); ok {
			path = value
		}
	}
	for _, dir := range filepath.SplitList(path) {
		file := filepath.Join(dir, "git")
		info, err := os.Stat(file)
		if err != nil || !info.Mode().IsRegular() || info.Mode()&0o111 == 0 {
			continue
		}
		real, err := filepath.EvalSymlinks(file)
		if err != nil || !filepath.IsAbs(real) {
			continue
		}
		return real, nil
	}
	return "git", &exec.Error{Name: "git", Err: exec.ErrNotFound}
}
