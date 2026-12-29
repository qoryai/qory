package checkout

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/url"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/qoryai/qory/internal/hostgit"
)

// Root returns the checkout root for dir: git's toplevel for dir, or dir made absolute
// when dir is outside a working tree or git is not installed. The returned path is always
// absolute. Root fails when dir cannot be made absolute, and with the
// [*hostgit.GitVersionError] of a git older than 2.38.
func Root(dir string) (string, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	out, err := gitPath(hostgit.FromRoot(context.Background()), abs, "rev-parse", "--show-toplevel")
	if stopped(err) {
		return "", err
	}
	if err != nil {
		return abs, nil
	}
	return out, nil
}

// Place is where a checkout is: Root of its working tree, and its git folder, GitDir. A folder
// outside a checkout has no GitDir. A git with [Place.Env] works on this checkout, whatever an
// agent has put into the folder that git runs in, such as a .git, since the place was read.
type Place struct{ Root, GitDir string }

// PlaceOf returns the [Place] of the checkout that dir is in, with the root of [Root].
func PlaceOf(dir string) (Place, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return Place{}, err
	}
	ctx := hostgit.FromRoot(context.Background())
	root, err := gitPath(ctx, abs, "rev-parse", "--show-toplevel")
	if stopped(err) {
		return Place{}, err
	}
	if err != nil {
		return Place{Root: abs}, nil
	}
	gitDir, err := gitPath(ctx, abs, "rev-parse", "--absolute-git-dir")
	return Place{root, gitDir}, err
}

// Env are the variables with which git works on the checkout p.
func (p Place) Env() []string { return []string{"GIT_DIR=" + p.GitDir, "GIT_WORK_TREE=" + p.Root} }

// remotePath is the path part of a remote URL: what follows the host in a URL with a
// scheme, or the colon in an scp-like remote such as git@git.example.com:acme/app.git.
var remotePath = regexp.MustCompile(`^(?:[a-z+]+://[^/]*/|[^/]+:)?(.*)$`)

// RepoKey returns owner/name from the origin remote of the checkout at root, so
// git@git.example.com:acme/app.git and https://git.example.com/acme/app both return
// acme/app: the last two segments of the remote's path, without a .git suffix or a
// trailing slash. It returns the base name of root when root has no origin remote, when
// git cannot be run, or when the path has fewer than two segments, so a host is never
// taken for an owner. The error is the [*hostgit.GitVersionError] of a git older than
// 2.38.
func RepoKey(root string) (string, error) {
	url, err := git(root, "remote", "get-url", "origin")
	if stopped(err) {
		return "", err
	}
	if err == nil {
		path := strings.TrimSuffix(strings.TrimSuffix(remotePath.FindStringSubmatch(url)[1], "/"), ".git")
		parts := strings.Split(path, "/")
		if n := len(parts); n >= 2 && parts[n-1] != "" && parts[n-2] != "" {
			return parts[n-2] + "/" + parts[n-1], nil
		}
	}
	return filepath.Base(root), nil
}

// Origin returns the forge and the repository of the origin remote of the checkout at
// root, the labels a run sends to a receiver: the forge is the remote's host, and the
// repository its path without the leading slash and a trailing .git, so
// git@git.example.com:acme/app.git, ssh://git@git.example.com:2222/acme/app and
// https://git.example.com/acme/app all return git.example.com and acme/app. A user and a
// port are not part of the host. It returns ok false, and nothing else, when root has no
// origin remote, when git cannot be run, when the remote is a path of this machine, a
// file:// URL or a bare path, or when the host or the path is empty: a run of a
// repository that is nowhere else has no forge and no repository, and nothing invents
// one. The error is the [*hostgit.GitVersionError] of a git older than 2.38.
func Origin(root string) (forge, repository string, ok bool, err error) {
	remote, err := git(root, "remote", "get-url", "origin")
	if stopped(err) {
		return "", "", false, err
	}
	if err != nil {
		return "", "", false, nil
	}
	var host, path string
	switch {
	case strings.Contains(remote, "://"):
		u, err := url.Parse(remote)
		if err != nil {
			return "", "", false, nil
		}
		switch u.Scheme {
		case "ssh", "https", "http":
		default:
			return "", "", false, nil
		}
		host, path = u.Hostname(), u.Path
	case scpRemote.MatchString(remote):
		m := scpRemote.FindStringSubmatch(remote)
		host, path = m[1], m[2]
	default:
		return "", "", false, nil
	}
	path = strings.TrimSuffix(strings.TrimSuffix(strings.TrimPrefix(path, "/"), "/"), ".git")
	if host == "" || path == "" {
		return "", "", false, nil
	}
	return strings.ToLower(host), path, true, nil
}

// scpRemote is the scp-like remote, [user@]host:path, which has no scheme: the host is
// everything before the first colon, and a slash before the colon makes it a local path.
var scpRemote = regexp.MustCompile(`^(?:[^@/:]+@)?([^@/:]+):(.*)$`)

// Dir is the directory qory keeps in a checkout, excluded from git: the composed harness
// and its report.
const Dir = ".qory"

// Key identifies the checkout at root among every checkout on the machine, for its home
// under a directory outside it: the root's base name, so a person reads which checkout a
// home is for, and eight hex digits of the SHA-256 of the root's real path, so two
// checkouts of one name, such as a main checkout and a worktree of it, get two homes. The
// root's symlinks are resolved first, so a checkout reached through two paths has one
// key.
func Key(root string) string {
	real := root
	if resolved, err := filepath.EvalSymlinks(root); err == nil {
		real = resolved
	}
	sum := sha256.Sum256([]byte(real))
	return filepath.Base(real) + "-" + hex.EncodeToString(sum[:4])
}

// QoryDir returns the checkout's qory directory, [Dir] inside root. It joins the paths
// and does not create the directory or check that it exists.
func QoryDir(root string) string { return filepath.Join(root, Dir) }

// Init makes dir a git repository, for a directory that is inside none: the compose
// writes into a checkout only, so an example written outside one could not be composed.
func Init(dir string) error {
	_, err := git(dir, "init", "--quiet")
	return err
}

// ExcludeFile returns the absolute path of the clone-local exclude file of the checkout
// at root, info/exclude inside the git directory, which a worktree or a separate git
// directory can put outside root. It returns "" when root is outside a working tree or
// git is not installed. The file itself need not exist. The error is the
// [*hostgit.GitVersionError] of a git older than 2.38.
func ExcludeFile(root string) (string, error) {
	out, err := gitPath(context.Background(), root, "rev-parse", "--git-path", "info/exclude")
	if stopped(err) {
		return "", err
	}
	if err != nil {
		return "", nil
	}
	if !filepath.IsAbs(out) {
		out = filepath.Join(root, out)
	}
	return out, nil
}

// Worktrees returns the working trees of the repository that contains root, as git lists
// them, the one at root among them. They all share the repository's one [ExcludeFile], so
// a line in it hides the path it contains in every one of them at once. It returns nil
// when root is outside a working tree or git is not installed. The error is the
// [*hostgit.GitVersionError] of a git older than 2.38.
func Worktrees(root string) ([]string, error) {
	// -z ends each line with a NUL byte, so a path with a line end in it stays whole.
	out, err := git(root, "worktree", "list", "--porcelain", "-z")
	if stopped(err) {
		return nil, err
	}
	if err != nil {
		return nil, nil
	}
	var paths []string
	for _, line := range strings.Split(out, "\x00") {
		if path, ok := strings.CutPrefix(line, "worktree "); ok {
			paths = append(paths, path)
		}
	}
	return paths, nil
}

// Restorable reports whether git checkout -- could bring path back after qory removes
// it, which is when path is tracked and unmodified. It returns "" then, and otherwise
// the reason, phrased to follow the path in a message: "is not tracked in git", "has
// uncommitted changes" or "contains files git does not track". A directory counts as
// tracked when it contains a tracked file, and as not restorable when git status reports
// anything under it, an untracked or an ignored file included, because checkout does not
// bring those back. A path outside a working tree, or a host without git, is not
// restorable. The error is the [*hostgit.GitVersionError] of a git older than 2.38.
func Restorable(root, path string) (string, error) {
	rel, err := filepath.Rel(root, path)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "is outside the checkout", nil
	}
	if _, err := git(root, "ls-files", "--error-unmatch", "--", rel); err != nil {
		if stopped(err) {
			return "", err
		}
		return "is not tracked in git", nil
	}
	// --untracked-files=all overrides a status.showUntrackedFiles=no in the repository's
	// configuration, which would hide the untracked files under a tracked directory.
	out, err := git(root, "status", "--porcelain", "--ignored", "--untracked-files=all", "--", rel)
	switch {
	case stopped(err):
		return "", err
	case err != nil:
		return "has uncommitted changes", nil
	case strings.Contains("\n"+out, "\n??") || strings.Contains("\n"+out, "\n!!"):
		return "contains files git does not track", nil
	case out != "":
		return "has uncommitted changes", nil
	}
	return "", nil
}

// Changes lists what git status reports under path, the files a git checkout -- of path
// would not bring back: modified, staged, deleted, untracked and ignored, each relative
// to the checkout root with forward slashes, in git's order. A path outside a working
// tree, or a host without git, lists none. The error is the [*hostgit.GitVersionError]
// of a git older than 2.38.
func Changes(root, path string) ([]string, error) {
	rel, err := filepath.Rel(root, path)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return nil, nil
	}
	cmd, err := hostgit.Command(context.Background(), root, "status", "--porcelain", "-z", "--ignored", "--untracked-files=all", "--", rel)
	if err != nil {
		return nil, err
	}
	out, err := cmd.Output()
	if err != nil {
		return nil, nil
	}
	var paths []string
	entries := strings.Split(string(out), "\x00")
	for i := 0; i < len(entries); i++ {
		e := entries[i]
		if len(e) < 4 {
			continue
		}
		paths = append(paths, e[3:])
		// A rename or a copy carries the path it came from as the next entry.
		if e[0] == 'R' || e[0] == 'C' {
			i++
		}
	}
	return paths, nil
}

// Uncommitted returns the files of the checkout p with changes that no commit has:
// changed, staged, deleted and untracked ones, without ignored ones and those of [Dir]. A
// folder with only untracked files is one entry that ends in a slash. submodules are the
// submodules at another commit than the one that the checkout has for them.
//
// It starts no program that the checkout names, since an agent can write the checkout: git
// goes into no submodule, whatever .gitmodules says, writes no index, which would run a hook
// of the configuration, and runs only the filters of the person's configuration.
func (p Place) Uncommitted() (files, submodules []string, err error) {
	none, _, err := p.NoPrograms()
	if err != nil {
		return nil, nil, err
	}
	cmd, err := hostgit.Command(hostgit.FromRoot(context.Background()), p.Root, "--no-optional-locks", "status", "--porcelain=v2", "-z",
		"--untracked-files=normal", "--ignore-submodules=dirty", "--", ".", ":(exclude)"+Dir)
	if err != nil {
		return nil, nil, err
	}
	cmd.Env = append(cmd.Env, none...)
	out, err := cmd.Output()
	if err != nil {
		return nil, nil, err
	}
	// The number of fields of an entry by its kind, the path last. The third says whether it
	// is a submodule.
	count := map[string]int{"1": 9, "2": 10, "u": 11, "?": 2}
	entries := strings.Split(string(out), "\x00")
	for i := 0; i < len(entries); i++ {
		kind, _, _ := strings.Cut(entries[i], " ")
		fields := strings.SplitN(entries[i], " ", max(count[kind], 1))
		if len(fields) != count[kind] {
			continue
		}
		path := fields[len(fields)-1]
		if len(fields) > 2 && strings.HasPrefix(fields[2], "S") {
			submodules = append(submodules, path)
		} else {
			files = append(files, path)
		}
		if kind == "2" {
			// The name of before a rename or a copy is the next entry.
			i++
		}
	}
	return files, submodules, nil
}

// OffFilter is a filter that only the configuration of a checkout defines.
type OffFilter struct {
	// Name is its name, such as git-crypt.
	Name string
	// Required is true when the checkout sets it as required: its files are of no use without
	// it.
	Required bool
}

// NoPrograms are the variables of [Place.Env], and those with which a git that writes the
// working tree or the index starts no program that the configuration of p defines, in .git/config or a
// file that it includes, which can be one of the checkout: no filter and no hook. A filter
// that the person's configuration defines too runs as defined there. Each git needs a new call
// right before it: the git before it can have written a file that the configuration includes.
// off are the filters that only the checkout defines, by name, which do not run.
//
// shortcut: a change of an included file between this and git's start is not seen; replace it
// when git can leave out the includes of a repository's configuration.
func (p Place) NoPrograms() (env []string, off []OffFilter, err error) {
	cmd, err := hostgit.Command(hostgit.FromRoot(context.Background()), p.Root, "config", "--show-scope", "--includes", "-z", "--get-regexp", `^(filter|hook)\.`)
	if err != nil {
		return nil, nil, err
	}
	cmd.Env = append(cmd.Env, p.Env()...)
	out, err := cmd.Output()
	var none *exec.ExitError
	if errors.As(err, &none) && none.ExitCode() == 1 {
		return p.Env(), nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	person, own, needed := map[string]string{}, map[string]bool{}, map[string]bool{}
	var names, hooks []string
	fields := strings.Split(string(out), "\x00")
	for i := 0; i+1 < len(fields); i += 2 {
		key, value, set := strings.Cut(fields[i+1], "\n")
		name := key[:strings.LastIndex(key, ".")]
		if strings.HasPrefix(key, "hook.") {
			hooks = append(hooks, name)
			continue
		}
		if scope := fields[i]; scope == "system" || scope == "global" {
			person[key] = value
			continue
		}
		own[key] = true
		if key == name+".required" {
			// A key with no value is true.
			needed[name] = !set || !slices.Contains([]string{"", "0", "false", "no", "off"}, strings.ToLower(value))
		}
		names = append(names, name)
	}
	slices.Sort(names)
	var set [][2]string
	for _, name := range slices.Compact(names) {
		if person[name+".clean"]+person[name+".smudge"]+person[name+".process"] == "" {
			off = append(off, OffFilter{Name: strings.TrimPrefix(name, "filter."), Required: needed[name]})
		}
		required := cmp.Or(person[name+".required"], "false")
		// An empty process also turns the two others off, so only what the checkout defines is set.
		for _, key := range []string{name + ".clean", name + ".smudge", name + ".process"} {
			if own[key] {
				set = append(set, [2]string{key, person[key]})
				if person[key] == "" {
					required = "false"
				}
			}
		}
		set = append(set, [2]string{name + ".required", required})
	}
	slices.Sort(hooks)
	for _, name := range slices.Compact(hooks) {
		set = append(set, [2]string{name + ".enabled", "false"})
	}
	env = append(p.Env(), "GIT_CONFIG_COUNT="+strconv.Itoa(len(set)))
	for i, kv := range set {
		n := strconv.Itoa(i)
		env = append(env, "GIT_CONFIG_KEY_"+n+"="+kv[0], "GIT_CONFIG_VALUE_"+n+"="+kv[1])
	}
	return env, off, nil
}

// git runs one git command in dir through [hostgit.Command] and returns its standard
// output with surrounding space trimmed. The error carries git's message in the Stderr
// field of [os/exec.ExitError], and every caller in this package discards it and falls back
// instead, because a directory outside a working tree is a normal case here and not a
// failure; an error before git ran, a [*hostgit.GitVersionError], is a [*checkError],
// which each caller returns.
func git(dir string, args ...string) (string, error) {
	cmd, err := hostgit.Command(context.Background(), dir, args...)
	if err != nil {
		return "", &checkError{err: err}
	}
	out, err := cmd.Output()
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}

// gitPath runs one git command in dir that prints one path, as [git] does, and returns
// the path: git prints it unchanged and then one line end, so a line end or a space in
// the path, also at its end, stays.
func gitPath(ctx context.Context, dir string, args ...string) (string, error) {
	cmd, err := hostgit.Command(ctx, dir, args...)
	if err != nil {
		return "", &checkError{err: err}
	}
	out, err := cmd.Output()
	if err != nil {
		return "", err
	}
	return strings.TrimSuffix(string(out), "\n"), nil
}

// checkError is an error before git ran: no git ran, so it says nothing of whether dir is
// a working tree.
type checkError struct {
	err error
}

func (e *checkError) Error() string { return e.err.Error() }

func (e *checkError) Unwrap() error { return e.err }

// stopped reports whether err kept git from running, which a caller returns rather than
// reading as no working tree.
func stopped(err error) bool {
	var c *checkError
	return errors.As(err, &c)
}
