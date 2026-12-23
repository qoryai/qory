package prebuild

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/qoryai/forager/accesskey"
	"github.com/qoryai/qory/internal/devcontainer"
	"github.com/qoryai/qory/internal/exports"
	"github.com/qoryai/qory/internal/integration"
	"github.com/qoryai/qory/internal/runtimelist"
)

// The words of the seed step, inside the container. textRan and textNoCommand name a
// lifecycle command's member.
const (
	textRan          = prefix + "ran %s in %s"
	textNoCommand    = prefix + "%s is not set; nothing to run"
	textStored       = prefix + "moved " + Workspace + " to " + SeedPath + " in %s"
	textManaged      = "the image has something at %s, where %s reads settings that apply over yours; no image is made with anything there"
	textHomeShared   = prefix + "HOME, %s, is not a folder the wall user writes in; the commands run with it all the same"
	textHomeRelative = "HOME, %s, is not an absolute path; the commands do not run with it"
	textHomeInTree   = "HOME, %s, is in " + Workspace + " or " + SeedPath + ", whose files the image keeps as the repository's tree; the commands do not run with it"
	textHooksTaken   = "the image has something at " + HooksPath + ", where a run mounts its hook socket's folder; nothing may be there"
	textSeedTaken    = SeedPath + " is not an empty folder; the seed step stores the tree there"
	textNoConfig     = Workspace + " holds no development container configuration"
	textNotMoved     = "%s could not be moved to " + SeedPath + ": %s"
	textOddInSeed    = "%s is neither a file, a folder nor a link, and is not moved to " + SeedPath
	containerEnvKey  = "containerEnv"
	remoteEnvKey     = "remoteEnv"
)

// SeedPaths are where the seed step works: [Workspace], [SeedPath], [HooksPath] and
// [ProxyPath] in the container. A test sets others.
type SeedPaths struct {
	Workspace, Seed, Hooks, Proxy string
}

// ContainerPaths are the seed step's paths in the image's container.
var ContainerPaths = SeedPaths{Workspace: Workspace, Seed: SeedPath, Hooks: HooksPath, Proxy: ProxyPath}

// maxProxyFile is the most bytes the seed step reads of [ProxyFile].
const maxProxyFile = 64 << 10

// ProxyEntry is a line of [ProxyFile]: a variable's name and its value.
var ProxyEntry = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*=[^\x00\n]*$`)

// textProxyFile is a [ProxyFile] the seed step does not read.
const textProxyFile = "check the run's proxy in " + ProxyPath + ": it does not read as lines of NAME=value, and the commands do not run without it"

// proxyEnv is what a build behind a wall binds at p.Proxy for the commands: the lines of
// its [ProxyFile], NAME=value, none when there is no such file. A file that is a link,
// is not a regular file, is larger than [maxProxyFile] or has a line of another form is
// refused.
func proxyEnv(p SeedPaths) ([]string, error) {
	if p.Proxy == "" {
		return nil, nil
	}
	file := filepath.Join(p.Proxy, ProxyFile)
	info, err := os.Lstat(file)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil, nil
	case err != nil || !info.Mode().IsRegular() || info.Size() > maxProxyFile:
		return nil, errors.New(textProxyFile)
	}
	data, err := os.ReadFile(file)
	if err != nil || len(data) > maxProxyFile {
		return nil, errors.New(textProxyFile)
	}
	var out []string
	for _, line := range strings.Split(strings.TrimSuffix(string(data), "\n"), "\n") {
		if line == "" {
			continue
		}
		if !ProxyEntry.MatchString(line) {
			return nil, errors.New(textProxyFile)
		}
		out = append(out, line)
	}
	return out, nil
}

// Seed is the step the build runs inside a container of the image, as the wall
// user: it checks nothing is at the hooks' path or at a system_config folder of the
// run's runtimes, [RuntimesFile] in p.Proxy, before the commands and again after them,
// as [checkFree] has it, reads the configuration the repository copied to the workspace
// holds, runs its onCreateCommand, then its updateContentCommand, in the workspace, and
// moves every entry of the workspace into the seed folder, which leaves the workspace
// empty. It prints a line on out for each command and for the move, and the commands'
// output goes to log.
//
// The commands' environment is env, the container's, with containerEnv, then
// remoteEnv, added, each value's variables replaced as [devcontainer.Vars] has them:
// ${containerWorkspaceFolder} is the workspace, and ${containerEnv:NAME} reads env and
// what is added before it. A failed command is named, never its text. Their HOME is
// the last that environment sets: the image's, or one containerEnv or remoteEnv sets.
// A relative HOME, which the commands would read from the workspace, and a HOME in the
// workspace or the seed folder are refused before they run: their caches would become
// the repository's tree. A HOME the wall user cannot write in is a line, and the commands
// run all the same.
//
// Its error has a cause, as [CauseOf] reads it and [SeedStatus] turns it into the step's
// exit status: [CauseConfigRefused] for a refusal of the image, the tree or the
// configuration; [CauseCommandsFailed] for a command that failed; and
// [CausePlatformFailed] for any other failure, such as a seed folder that is not empty
// before the commands, a proxy file it cannot read, or a tree it cannot move. A seed
// folder a command wrote in is [CauseConfigRefused]. A command that a stop of ctx ended
// is [CauseCommandsFailed].
func Seed(ctx context.Context, p SeedPaths, env []string, out, log io.Writer) error {
	b, err := os.ReadFile(filepath.Join(p.Proxy, RuntimesFile))
	if err != nil {
		return fmt.Errorf("read the run's runtimes: %w", err)
	}
	runtimes, err := runtimelist.Read(b)
	if err != nil {
		return err
	}
	if err := checkFree(p, runtimes); err != nil {
		return withCause(CauseConfigRefused, err)
	}
	if entries, err := os.ReadDir(p.Seed); err != nil || len(entries) > 0 {
		return errors.New(textSeedTaken)
	}
	cfg, err := devcontainer.Load(p.Workspace)
	if err != nil {
		return withCause(CauseConfigRefused, err)
	}
	if cfg == nil {
		return withCause(CauseConfigRefused, errors.New(textNoConfig))
	}
	// Behind a wall the commands reach the outside through the run's proxy, and get the
	// harness modules' variables, which the container's environment does not set, so the
	// image never keeps them: they come from the folder bound at p.Proxy, and the
	// configuration's values win over them.
	proxied, err := proxyEnv(p)
	if err != nil {
		return err
	}
	vars := devcontainer.Vars{WorkspaceFolder: Workspace, WorkspaceFolderBasename: filepath.Base(Workspace), Env: append(slices.Clone(env), proxied...)}
	for _, m := range []struct {
		member string
		values map[string]string
	}{{containerEnvKey, cfg.ContainerEnv}, {remoteEnvKey, cfg.RemoteEnv}} {
		added, err := expandEnv(vars, m.member, m.values)
		if err != nil {
			return withCause(CauseConfigRefused, err)
		}
		vars.Env = append(vars.Env, added...)
	}
	if home, ok := lookupEnv(vars.Env, "HOME"); ok && home != "" {
		if !path.IsAbs(home) {
			return withCause(CauseConfigRefused, fmt.Errorf(textHomeRelative, integration.Printable(exports.Value(home, false))))
		}
		if inTree(home, p) {
			return withCause(CauseConfigRefused, fmt.Errorf(textHomeInTree, integration.Printable(exports.Value(home, false))))
		}
		if !writable(home) {
			fmt.Fprintf(out, textHomeShared+"\n", integration.Printable(exports.Value(home, false)))
		}
	}
	for _, c := range []devcontainer.Command{cfg.OnCreate, cfg.UpdateContent} {
		if c.Empty() {
			fmt.Fprintf(out, textNoCommand+"\n", c.Member)
			continue
		}
		expanded, err := c.Expand(vars)
		if err != nil {
			return withCause(CauseConfigRefused, err)
		}
		took, err := devcontainer.Run(ctx, expanded, p.Workspace, vars.Env, log, log)
		if err != nil {
			return withCause(CauseCommandsFailed, err)
		}
		fmt.Fprintf(out, textRan+"\n", c.Member, seconds(took))
	}
	// A command that wrote in the seed folder would mix its files into the tree.
	if entries, err := os.ReadDir(p.Seed); err != nil || len(entries) > 0 {
		return withCause(CauseConfigRefused, errors.New(textSeedTaken))
	}
	start := time.Now()
	if err := moveEntries(p.Workspace, p.Seed); err != nil {
		return err
	}
	if err := checkFree(p, runtimes); err != nil {
		return withCause(CauseConfigRefused, err)
	}
	fmt.Fprintf(out, textStored+"\n", seconds(time.Since(start)))
	return nil
}

// checkFree refuses a container with anything at the hooks' path or at a system_config
// folder of runtimes, the run's, since each reads settings there that apply over a
// user's: a folder, a file or a link, even one that leads nowhere, and a
// path the wall user cannot look at. The container is what is committed as the image, so
// the step checks before the commands and again after them, as the image will be.
func checkFree(p SeedPaths, runtimes []runtimelist.Runtime) error {
	if _, err := os.Lstat(p.Hooks); !errors.Is(err, fs.ErrNotExist) {
		return errors.New(textHooksTaken)
	}
	for _, rt := range runtimes {
		for _, dir := range rt.SystemConfig {
			if _, err := os.Lstat(dir); !errors.Is(err, fs.ErrNotExist) {
				return fmt.Errorf(textManaged, dir, rt.Title)
			}
		}
	}
	return nil
}

// inTree reports whether home, an absolute path, is the workspace or the seed folder,
// or in one of them.
func inTree(home string, p SeedPaths) bool {
	home = path.Clean(home)
	for _, dir := range []string{p.Workspace, p.Seed} {
		if home == dir || strings.HasPrefix(home, strings.TrimSuffix(dir, "/")+"/") {
			return true
		}
	}
	return false
}

// lookupEnv is the value env sets name to, the last when it sets it more than once.
func lookupEnv(env []string, name string) (string, bool) {
	value, found := "", false
	for _, kv := range env {
		if k, v, ok := strings.Cut(kv, "="); ok && k == name {
			value, found = v, true
		}
	}
	return value, found
}

// writable reports whether this process can make a file in the folder dir: it makes
// one and removes it.
func writable(dir string) bool {
	f, err := os.CreateTemp(dir, ".qory-prebuild-*")
	if err != nil {
		return false
	}
	name := f.Name()
	f.Close()
	return os.Remove(name) == nil
}

// expandEnv is values as NAME=value entries, in the order of their names, each value's
// variables replaced; member names the object for an error.
func expandEnv(vars devcontainer.Vars, member string, values map[string]string) ([]string, error) {
	names := make([]string, 0, len(values))
	for name := range values {
		names = append(names, name)
	}
	slices.Sort(names)
	var out []string
	for _, name := range names {
		v, err := vars.Expand(member+"."+integration.Printable(accesskey.ShownName(name, false)), values[name])
		if err != nil {
			return nil, err
		}
		out = append(out, name+"="+v)
	}
	return out, nil
}

// moveEntries moves every entry of from into to, which is empty. An entry is renamed;
// one the file system cannot rename across its layers, such as a folder of the image's
// below the container's layer, is copied, then removed.
func moveEntries(from, to string) error {
	entries, err := os.ReadDir(from)
	if err != nil {
		return err
	}
	for _, e := range entries {
		src, dst := filepath.Join(from, e.Name()), filepath.Join(to, e.Name())
		err := rename(src, dst)
		if errors.Is(err, syscall.EXDEV) {
			err = copyTree(src, dst)
			if err == nil {
				err = removeTree(src)
			}
		}
		if err != nil {
			return fmt.Errorf(textNotMoved, integration.Printable(exports.HidePath(e.Name())), integration.Printable(reason(err)))
		}
	}
	return nil
}

// rename renames src to dst. A folder without write permission cannot be moved to
// another folder, since its .. entry changes, as a command such as go mod download
// leaves one: it is made writable for the rename, and gets its bits back after.
func rename(src, dst string) error {
	err := os.Rename(src, dst)
	if !errors.Is(err, fs.ErrPermission) {
		return err
	}
	info, lerr := os.Lstat(src)
	if lerr != nil || !info.IsDir() || info.Mode().Perm()&0o200 != 0 {
		return err
	}
	if os.Chmod(src, info.Mode().Perm()|0o200) != nil {
		return err
	}
	if err := os.Rename(src, dst); err != nil {
		_ = os.Chmod(src, info.Mode().Perm())
		return err
	}
	return os.Chmod(dst, info.Mode().Perm())
}

// reason is err without the path a [fs.PathError] or [os.LinkError] names.
func reason(err error) string {
	var pe *fs.PathError
	var le *os.LinkError
	switch {
	case errors.As(err, &pe):
		return pe.Err.Error()
	case errors.As(err, &le):
		return le.Err.Error()
	}
	return err.Error()
}

// copyTree copies the folder, file or link at src to dst, keeping permission bits; a
// folder is made writable while it is filled and gets its bits after.
func copyTree(src, dst string) error {
	info, err := os.Lstat(src)
	if err != nil {
		return err
	}
	switch {
	case info.Mode()&fs.ModeSymlink != 0:
		target, err := os.Readlink(src)
		if err != nil {
			return err
		}
		return os.Symlink(target, dst)
	case info.Mode().IsRegular():
		return copyRegular(src, dst, info.Mode().Perm())
	case info.IsDir():
		if err := os.Mkdir(dst, 0o700); err != nil {
			return err
		}
		entries, err := os.ReadDir(src)
		if err != nil {
			return err
		}
		for _, e := range entries {
			if err := copyTree(filepath.Join(src, e.Name()), filepath.Join(dst, e.Name())); err != nil {
				return err
			}
		}
		return os.Chmod(dst, info.Mode().Perm())
	}
	return fmt.Errorf(textOddInSeed, integration.Printable(exports.HidePath(filepath.Base(src))))
}

// copyRegular copies the regular file src to dst, a new file of mode perm.
func copyRegular(src, dst string, perm fs.FileMode) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	if err := out.Close(); err != nil {
		return err
	}
	return os.Chmod(dst, perm)
}

// removeTree removes path and what it holds, making each folder writable first, since
// a command may leave folders without write permission, as Go's module cache does.
func removeTree(path string) error {
	_ = filepath.WalkDir(path, func(p string, d fs.DirEntry, err error) error {
		if err == nil && d.IsDir() {
			_ = os.Chmod(p, 0o700)
		}
		return nil
	})
	return os.RemoveAll(path)
}

// seconds is d as a line has it: seconds, with one decimal.
func seconds(d time.Duration) string {
	return fmt.Sprintf("%.1fs", d.Seconds())
}
