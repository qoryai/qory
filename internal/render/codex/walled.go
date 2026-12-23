package codex

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	"github.com/BurntSushi/toml"

	"github.com/qoryai/qory/internal/exports"
	"github.com/qoryai/qory/internal/render"
	"github.com/qoryai/qory/internal/stack"
)

// HomeInWall is the folder in the wall where a walled run binds Codex's writable home
// and sets CODEX_HOME: one fixed path in every image, whatever HOME the image sets, so
// qory knows it before the join. The folder is outside /tmp, since Codex 0.167.2 writes
// no helper program, such as apply_patch, in a home under the temporary folder
// (codex-rs/arg0/src/lib.rs).
const HomeInWall = "/var/lib/qory-codex-home"

// SystemDir is the folder of [WriteWalledHome] that a walled run binds read-only at the
// first folder of [WalledRun.System], in place of a file or a folder the image has at
// that path; SystemDir-2 is bound at the second, and so on. Each contains hooks.json
// alone, see [WalledHooks]. Codex 0.170.0 on Linux reads its
// system settings, config.toml and hooks.json, in /etc/codex
// (codex-rs/config/src/loader/mod.rs, SYSTEM_CONFIG_TOML_FILE_UNIX;
// codex-rs/config/src/state.rs, config_folder), and runs a hook of that folder as
// managed: with no stored hash, and also when a hooks.state entry sets enabled = false
// (codex-rs/hooks/src/engine/discovery.rs, hook_trust_status and hook_enabled). The bind
// goes to a link's target, so Forager stops a run whose image has a link there before
// the agent's container starts.
const SystemDir = "etc-codex"

// Bound is one file or folder that a walled Codex run binds read-only at Target: a part
// of the run's Codex home, or the folder of Codex's system settings.
type Bound struct {
	// Path is the path under the home, such as config.toml, [render.HarnessHomeFile] or
	// rules, or [SystemDir] or another folder of system settings.
	Path string
	// Source is the file or folder on this machine, in the folder [WriteWalledHome]
	// writes, which shares no path with any other mount of the run.
	Source string
	// Target is the path in the wall: Path under [HomeInWall], or a folder of
	// [WalledRun.System] for [SystemDir].
	Target string
	// Dir marks a folder.
	Dir bool
}

// boundFiles are the files of a walled run's home that [WriteWalledHome] writes, and
// boundDirs the folders it binds. Codex reads hooks from config.toml and hooks.json of
// the home, sets each variable of .env that is not named CODEX_*, starts the program an
// environments.toml lists, and reads the instructions, rules, skills and agents of its
// home; bound read-only, none of them is one the agent changes for a later Codex process.
// Codex reads AGENTS.override.md ahead of AGENTS.md in its home and passes over one that
// is empty or only white space (codex-rs/codex-home/src/instructions/mod.rs), so an
// empty one keeps AGENTS.md the instructions.
var (
	boundFiles = []string{"config.toml", "hooks.json", ".env", "environments.toml", "AGENTS.override.md", "AGENTS.md"}
	boundDirs  = []string{"rules", "skills", "agents"}
)

// noHooks is the hooks.json of a walled run's home: a file with no hook. The harness's
// hooks are in the hooks.json of [SystemDir].
const noHooks = "{\"hooks\": {}}\n"

// WalledRun is what [WriteWalledHome] needs to know of the run.
type WalledRun struct {
	// Projects are the paths where the run's checkout is in the wall.
	Projects []string
	// Checkouts are the folders on this machine that the wall shows at Projects. qory
	// reads the skills of each one's .codex/skills and .agents/skills.
	Checkouts []string
	// WorkDirs are the paths in the wall of the folder Codex starts in, the run's working
	// folder, at each path where the wall shows it, as given and with its links resolved,
	// since Codex looks up both. Codex trusts that folder for the
	// process when neither it nor its git root has a trust entry, a .git is at or above
	// it and the sandbox gives full access. Its lookup of the git root finds none for a
	// submodule's .git file, and for a worktree whose main .git the wall does not show
	// or shows at another path, as at /workspace (codex-rs/config/src/config_toml.rs,
	// get_active_project). Each one gets an untrusted entry. WorkDirs also has the paths
	// in the wall of each folder that a -C or --cd argument of the run names, see
	// [StartDirs], since Codex starts in such a folder.
	WorkDirs []string
	// Skills are the skills the run may load, from [AllowedSkills]. With [AllSkills],
	// the run may load every skill of the home's skills folder.
	Skills []string
	// Access is what the run may do on its target, stack.AccessRead or
	// stack.AccessWrite.
	Access string
	// Read are the places of a run whose access is read, which [WriteWalledHome] writes
	// as Codex rules in [ReadRulesName].
	Read render.ReadPlaces
	// LinkRoots are the folders, besides the composed home, that a link in the composed
	// home may lead into for the copy of its skills, rules and agents: every folder the
	// compose read a module from and qory's module cache, compose.Result.SourceDirs. A
	// link to anywhere else fails [WriteWalledHome].
	LinkRoots []string
	// HarnessHome is the path of the harness home as the session sees it, the value the
	// session gets as QORY_HARNESS_HOME, for [render.HarnessHomeFile]. With none,
	// [WriteWalledHome] fails.
	HarnessHome string
	// System are the folders in the wall where the runtime reads its system settings,
	// the system_config of its descriptor, /etc/codex for Codex. The run binds a folder
	// with the hooks at each, see [SystemDir]. With none, [WriteWalledHome] fails, and
	// writes nothing.
	System []string
	// Descriptor is the path of this machine's descriptor of Codex as a person reads
	// it, which the refusal of a run with no System names: only such a descriptor can
	// leave system_config out.
	Descriptor string
}

// textNoSystem is the refusal of a walled run with no folder in [WalledRun.System]: its
// fix, with [WalledRun.Descriptor], then its cause.
var textNoSystem = [2]string{
	"Add a system_config folder, such as /etc/codex, to %s.",
	"A walled Codex run puts the harness's hooks there, and the descriptor lists none.",
}

// ReadRulesName is the file in the rules folder of a walled read run's home that
// contains the rules of [WalledRun.Read].
const ReadRulesName = "read-access.rules"

// WriteWalledHome makes the folder files, which must not exist, on this machine apart
// from the writable home and from every other mount of the run, such as
// <user cache>/qory/runs/<run id>/codex-fixed, and writes into it every part of a walled
// run's Codex home that the run binds read-only: the config.toml from dir, the runtime's
// directory of the composed home, with [WalledConfig]'s additions for run.Projects,
// run.WorkDirs and the git roots of run.Checkouts, see [gitRootsInWall], and with every
// skill that is not in run.Skills disabled, a hooks.json with no hook, an empty .env,
// environments.toml and AGENTS.override.md, dir's AGENTS.md, or an empty one, and a copy
// of each folder of [boundDirs] that dir has, with each link replaced by what it leads
// to, see [copyTree], or an empty folder. The copy of rules and agents keeps to
// [walledLimit]. For a run whose access is read, rules/ also contains the rules of
// run.Read as [ReadRulesName], in place of any file of that name in dir's rules; for any
// other access, rules/ is the copy alone. It also writes the folder [SystemDir], and one
// more for each further folder of run.System, mode 0755, with the hooks of dir's
// hooks.json and config.toml in its hooks.json, mode 0644, see [WalledHooks]. It fails,
// and writes nothing, when run.System is empty. A mount with a target may share no path
// on this machine with another mount, so nothing is bound from dir itself, which the run
// mounts as the harness home. The skills are a copy outside the harness home, so the
// harness finds no home in the folders above them: WriteWalledHome also writes
// [render.HarnessHomeFile] with run.HarnessHome, see [render.WriteHarnessHomeFile], and
// fails when that fails. It writes no auth.json. It returns the binds, files first, [render.HarnessHomeFile]
// the last of them, then the folders of the home, then a folder of system settings at
// each folder of run.System, in its order.
//
// The skills disabled are every name, other than run.Skills, of a skill in the copy of
// dir's skills and in run.Checkouts, by [skillNames], and every skill of run.Checkouts
// by its path in the wall, by [checkoutSkillPaths], so a checkout's skill with the name
// of an allowed one is disabled too. When run.Skills contains
// [AllSkills], every name of a skill in the copy of dir's skills counts as in run.Skills.
// A skill that is not there when WriteWalledHome runs keeps its name enabled: one the
// agent writes during the run, and one in ~/.agents/skills of the image. The bind at
// /etc/codex hides any /etc/codex/skills of the image.
func WriteWalledHome(dir, files string, run WalledRun) ([]Bound, error) {
	// Codex reads the harness's hooks only from a folder of run.System.
	if len(run.System) == 0 {
		return nil, exports.Refuse(fmt.Sprintf(textNoSystem[0], run.Descriptor), textNoSystem[1])
	}
	// A folder that exists may have links planted in it; a new one has none.
	if err := os.Mkdir(files, 0o755); err != nil {
		return nil, err
	}
	var dirs []Bound
	for _, name := range boundDirs {
		dst := filepath.Join(files, name)
		if err := os.Mkdir(dst, 0o755); err != nil {
			return nil, err
		}
		if info, err := os.Lstat(filepath.Join(dir, name)); err == nil && info.IsDir() {
			var limit *render.CopyLimit
			if name != "skills" {
				limit = walledLimit(name)
			}
			if err := copyTree(filepath.Join(dir, name), dst, name, append([]string{filepath.Dir(dir)}, run.LinkRoots...), limit); err != nil {
				return nil, err
			}
		}
		dirs = append(dirs, Bound{Path: name, Source: dst, Target: path.Join(HomeInWall, name), Dir: true})
	}
	if run.Access == stack.AccessRead {
		rules, err := codex{}.ReadSettings(nil, "", run.Read)
		if err != nil {
			return nil, err
		}
		p := filepath.Join(files, "rules", ReadRulesName)
		// The copy may have a file of this name from dir's rules.
		if err := os.Remove(p); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return nil, err
		}
		if err := writeNew(p, rules, 0o644); err != nil {
			return nil, err
		}
	}
	type root struct{ path, bound string }
	roots := []root{{path: filepath.Join(files, "skills")}}
	for _, c := range run.Checkouts {
		for _, r := range skillRoots {
			roots = append(roots, root{path: filepath.Join(c, r), bound: c})
		}
	}
	allowed := slices.Clone(run.Skills)
	if slices.Contains(run.Skills, AllSkills) {
		allowed = append(allowed, skillNames(roots[0].path, "")...)
	}
	var disabled []string
	for _, r := range roots {
		for _, n := range skillNames(r.path, r.bound) {
			if !slices.Contains(allowed, n) {
				disabled = append(disabled, n)
			}
		}
	}
	slices.Sort(disabled)
	var disabledPaths []string
	for _, c := range run.Checkouts {
		disabledPaths = append(disabledPaths, checkoutSkillPaths(c, run.Projects)...)
	}
	slices.Sort(disabledPaths)
	config, err := os.ReadFile(filepath.Join(dir, "config.toml"))
	if errors.Is(err, fs.ErrNotExist) {
		config = nil
	} else if err != nil {
		return nil, err
	}
	untrusted := slices.Concat(run.Projects, run.WorkDirs)
	for _, c := range run.Checkouts {
		untrusted = append(untrusted, gitRootsInWall(c, run.Projects)...)
	}
	slices.Sort(untrusted)
	hooksJSON, err := os.ReadFile(filepath.Join(dir, "hooks.json"))
	if errors.Is(err, fs.ErrNotExist) {
		hooksJSON = nil
	} else if err != nil {
		return nil, err
	}
	hooks, err := WalledHooks(hooksJSON, config)
	if err != nil {
		return nil, err
	}
	config, err = WalledConfig(config, slices.Compact(untrusted), slices.Compact(disabled), slices.Compact(disabledPaths))
	if err != nil {
		return nil, err
	}
	agents, err := os.ReadFile(filepath.Join(dir, "AGENTS.md"))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	content := map[string][]byte{"config.toml": config, "hooks.json": []byte(noHooks), "AGENTS.md": agents}
	var out []Bound
	for _, name := range boundFiles {
		p := filepath.Join(files, name)
		// A bind pins the file's inode, so the file is written once, in place, and never
		// replaced by a rename.
		if err := writeNew(p, content[name], 0o644); err != nil {
			return nil, err
		}
		out = append(out, Bound{Path: name, Source: p, Target: path.Join(HomeInWall, name)})
	}
	// The file is bound alone, as each file of boundFiles is: the session writes the home
	// around it, and can neither change the file nor put another in its place.
	homeFile, err := render.WriteHarnessHomeFile(files, run.HarnessHome)
	if err != nil {
		return nil, err
	}
	out = append(out, Bound{Path: render.HarnessHomeFile, Source: homeFile, Target: path.Join(HomeInWall, render.HarnessHomeFile)})
	// Forager refuses two mounts with a target that share a path on this machine, so each
	// folder of run.System gets a separate folder: etc-codex, etc-codex-2 and so on.
	for i, dir := range run.System {
		name := SystemDir
		if i > 0 {
			name = fmt.Sprintf("%s-%d", SystemDir, i+1)
		}
		system := filepath.Join(files, name)
		if err := os.Mkdir(system, 0o755); err != nil {
			return nil, err
		}
		// Mkdir and writeNew take the umask off the mode.
		if err := os.Chmod(system, 0o755); err != nil {
			return nil, err
		}
		p := filepath.Join(system, "hooks.json")
		if err := writeNew(p, hooks, 0o644); err != nil {
			return nil, err
		}
		if err := os.Chmod(p, 0o644); err != nil {
			return nil, err
		}
		dirs = append(dirs, Bound{Path: name, Source: system, Target: dir, Dir: true})
	}
	return append(out, dirs...), nil
}

// textHookGroups is the cause of a hooks table whose event is no list of hook groups,
// with the event.
const textHookGroups = "The event %s is no list, and Codex reads no hook of such a file."

// hookGroupsError is the refusal of a hooks table of file whose event is no list of hook
// groups, in module, or in the merged file for module "", see [hookError].
func hookGroupsError(file, module, event string) error {
	return hookError(file, module, fmt.Sprintf(textHookGroups, event), func(at string) string {
		return "Write each event of the hooks in " + at + " as a list of hook groups."
	})
}

// WalledHooks is the hooks.json that a walled Codex run binds in [SystemDir], from
// hooksJSON and config, the hooks.json and the config.toml of the composed home, either
// nil when the home has none: the key hooks alone, with each event's groups of hooksJSON
// and then those of config's hooks table, the order in which Codex 0.170.0 loads the two
// files of one folder (codex-rs/hooks/src/engine/discovery.rs, discover_handlers). Each
// group is as the compose wrote it, numbers as written. config's hooks.state is left
// out, since Codex keeps no state of a managed hook. Codex reads no hook of a hooks.json
// with a key other than description and hooks (codex-rs/config/src/hook_config.rs,
// HooksFile), so description is left out too. An event whose value is no list fails, with
// [textHookGroups]. So does a group or a hook of either file that Codex cannot decode, see
// [checkHookShapes], before anything is written: Codex reads no hook of a hooks.json with
// one, so one such hook would turn off every hook of the run.
func WalledHooks(hooksJSON, config []byte) ([]byte, error) {
	events := map[string][]any{}
	if len(hooksJSON) > 0 {
		var file struct {
			Hooks map[string]any `json:"hooks"`
		}
		dec := json.NewDecoder(bytes.NewReader(hooksJSON))
		dec.UseNumber()
		if err := dec.Decode(&file); err != nil {
			return nil, fmt.Errorf("read the composed hooks.json: %w", err)
		}
		if err := checkHookShapes("hooks.json", "", file.Hooks); err != nil {
			return nil, err
		}
		for event, v := range file.Hooks {
			groups, ok := v.([]any)
			if !ok {
				return nil, hookGroupsError("hooks.json", "", event)
			}
			events[event] = append(events[event], groups...)
		}
	}
	m := map[string]any{}
	if _, err := toml.NewDecoder(bytes.NewReader(config)).Decode(&m); err != nil {
		return nil, err
	}
	table, _ := m["hooks"].(map[string]any)
	if err := checkHookShapes("config.toml", "", table); err != nil {
		return nil, err
	}
	for event, v := range table {
		if event == "state" {
			continue
		}
		switch groups := v.(type) {
		case []map[string]any:
			for _, g := range groups {
				events[event] = append(events[event], g)
			}
		case []any:
			events[event] = append(events[event], groups...)
		default:
			return nil, hookGroupsError("config.toml", "", event)
		}
	}
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(map[string]any{"hooks": events}); err != nil {
		return nil, fmt.Errorf("write the hooks of the walled run: %w", err)
	}
	return b.Bytes(), nil
}

// writeNew writes data to a new file at p, with mode perm. It fails when anything is at
// p already, a link included, so it never writes through a link to another file.
func writeNew(p string, data []byte, perm os.FileMode) error {
	f, err := os.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_EXCL|syscall.O_NOFOLLOW, perm)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

// checkoutSkillPaths are the paths in the wall of each SKILL.md that [findSkills] finds
// in the skill folders of checkout, for each of projects, the paths where the wall shows
// checkout. Codex compares a skills.config path with a skill's SKILL.md path with every
// link resolved, as Codex sees it in the wall, and falls back to the path it reached
// when that fails (codex-rs/ext/skills/src/loader/host.rs). Both paths are here: the
// file's real path and the path qory reached, each relative to checkout and put under
// each project. A project is taken as Codex resolves it, as for the trust entry of
// [WalledConfig].
func checkoutSkillPaths(checkout string, projects []string) []string {
	realCheckout, err := filepath.EvalSymlinks(checkout)
	if err != nil {
		return nil
	}
	var out []string
	for _, r := range skillRoots {
		for _, f := range findSkills(filepath.Join(checkout, r), checkout) {
			for _, rel := range []string{relTo(realCheckout, f.real), relTo(checkout, f.path)} {
				if rel == "" {
					continue
				}
				for _, p := range projects {
					out = append(out, path.Join(p, rel))
				}
			}
		}
	}
	return out
}

// gitRootsInWall are the paths in the wall, under each of projects, of the folders
// Codex takes as the git repository of checkout when it looks up a project's trust: the
// nearest folder at or above checkout with a .git folder that has HEAD or a .git file,
// and, for a .git file of a worktree, the main repository's folder, the folder of the
// common git folder that the worktree's gitdir file names (codex-rs/git-utils/src/
// trust.rs, resolve_root_git_project_for_trust). As in Codex, a .git link to a folder
// counts as the folder, and a .git link to anything else, or one that leads nowhere,
// gives no root. Codex looks up the trust of the working
// folder, then of that root (codex-rs/config/src/config_toml.rs, get_active_project);
// with neither, it trusts the root for the process, or the working folder when it finds
// no root (app-server thread_processor.rs). Each root is put under each project by its
// path relative to checkout, so a root above checkout is above the project too.
func gitRootsInWall(checkout string, projects []string) []string {
	var roots []string
	for dir := checkout; ; {
		dotGit := filepath.Join(dir, ".git")
		if link, err := os.Lstat(dotGit); err == nil {
			info, err := os.Stat(dotGit)
			if err != nil || !info.IsDir() && link.Mode()&fs.ModeSymlink != 0 {
				break
			}
			if !info.IsDir() {
				roots = append(roots, dir)
				if main := mainRepository(dotGit); main != "" {
					roots = append(roots, main)
				}
				break
			}
			if _, err := os.Stat(filepath.Join(dotGit, "HEAD")); err == nil {
				roots = append(roots, dir)
				break
			}
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	var out []string
	for _, r := range roots {
		rel, err := filepath.Rel(checkout, r)
		if err != nil {
			continue
		}
		for _, p := range projects {
			out = append(out, path.Join(p, filepath.ToSlash(rel)))
		}
	}
	return out
}

// mainRepository is the main repository's folder of the worktree whose .git file is
// dotGit: the folder above the common git folder of the gitdir that dotGit names, when
// that gitdir is <common>/worktrees/<name>; "" otherwise.
func mainRepository(dotGit string) string {
	data, err := readHead(dotGit, 64<<10, true)
	if err != nil {
		return ""
	}
	gitdir, ok := strings.CutPrefix(strings.TrimSpace(string(data)), "gitdir:")
	if !ok {
		return ""
	}
	gitdir = strings.TrimSpace(gitdir)
	if !filepath.IsAbs(gitdir) {
		gitdir = filepath.Join(filepath.Dir(dotGit), gitdir)
	}
	worktrees := filepath.Dir(gitdir)
	if filepath.Base(worktrees) != "worktrees" {
		return ""
	}
	return filepath.Dir(filepath.Dir(worktrees))
}

// relTo is file relative to dir, with forward slashes; "" when file is not below dir.
func relTo(dir, file string) string {
	rel, err := filepath.Rel(dir, file)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return ""
	}
	return filepath.ToSlash(rel)
}

// The refusals of the copy of a folder of a walled run's home, see [walledLimit]: past
// 10,000 entries and past 1 GiB, with the folder, and for a file past 64 MiB, with the
// file's path, each as a path under the home.
const (
	textWalledTooMany      = "Ship fewer files in the modules.\n  codex/%s contains more than 10,000 files, directories and links, the most a walled Codex run takes."
	textWalledTooManyBytes = "Ship fewer files in the modules.\n  The files of codex/%s add up to more than 1 GiB, the most a walled Codex run takes."
	textWalledTooLarge     = "Ship codex/%s under 64 MiB.\n  The file is larger than 64 MiB, the most a walled Codex run takes for one file."
)

// walledLimit is the limit of [WriteWalledHome]'s copy of the folder name of the home,
// rules or agents: the limits of a copy of one entry of a module, see
// [render.LimitFor], with the refusals of a walled run. The skills folder needs none:
// [placeSkills] copied each skill within those limits. A variable so a test can lower
// the limits.
var walledLimit = func(name string) *render.CopyLimit {
	limit := render.LimitFor("")
	limit.TooMany = fmt.Errorf(textWalledTooMany, exports.HidePath(name))
	limit.TooManyBytes = fmt.Errorf(textWalledTooManyBytes, exports.HidePath(name))
	limit.TooLarge = func(path string) error {
		return fmt.Errorf(textWalledTooLarge, exports.HidePath(path))
	}
	return &limit
}

// maxCopiedFile is the largest file a copy without a [render.CopyLimit] takes, the
// skills folder of a walled home: Codex
// 0.167.2 reads no larger file (codex-rs/exec-server/src/local_file_system_read.rs,
// MAX_READ_FILE_BYTES).
const maxCopiedFile = maxSkillSize

// textOutsideLink is the refusal of a link whose target lies outside the composed home
// and every module folder, [WalledRun.LinkRoots] for [WriteWalledHome] and
// compose.Result.SourceDirs for [placeSkills], with the link's path and its target.
const textOutsideLink = "Remove the link `%s` from the harness.\n  It leads to `%s`, outside the harness's modules, and a Codex run copies only files inside them."

// copyTree copies the folder src into dst, which exists, as folders and regular files
// only, with shown, src's path as a refusal shows it; see [treeCopy].
func copyTree(src, dst, shown string, roots []string, limit *render.CopyLimit) error {
	t := newTreeCopy(roots, limit)
	return t.dir(src, dst, shown)
}

// treeCopy is one copy into a Codex home, as folders and regular files only: Codex
// 0.167.2 passes over a SKILL.md that is a link
// (codex-rs/exec-server/src/local_file_system.rs, the walk). A link is followed when its
// target, with every link resolved, lies inside one of the roots, the composed home and
// the module folders: a link to a folder is copied as a folder, and a link to a file as a
// regular file. A link with any other target fails the copy rather than leaving a file
// out, which would change a skill without a word. Every entry named .git is left out, as
// a copy of a module leaves it out. Each file keeps its permission bits without write for
// group and others, see [render.FileMode], and is written new, see [writeNew]. Any other
// kind of file, and a folder that contains itself through a link, is an error.
//
// With a limit, the copy refuses more entries below the folder it starts at, more bytes
// in all, or a larger file, than the limit allows, with the limit's refusals. Without
// one, each file is at most [maxCopiedFile] bytes.
type treeCopy struct {
	roots   []string // the roots with every link resolved
	limit   *render.CopyLimit
	entries int             // the entries copied so far
	written int64           // the bytes copied so far
	open    map[string]bool // the folders being copied, by real path
}

// newTreeCopy is a [treeCopy] that follows links into roots, with limit or none.
func newTreeCopy(roots []string, limit *render.CopyLimit) *treeCopy {
	t := &treeCopy{limit: limit, open: map[string]bool{}}
	for _, r := range roots {
		if real, err := filepath.EvalSymlinks(r); err == nil {
			t.roots = append(t.roots, real)
		}
	}
	return t
}

// failed is err of the copy of the path shown, with the prefix of every copy error and
// without the absolute path a file system error contains.
func failed(shown string, err error) error {
	var pe *fs.PathError
	if errors.As(err, &pe) {
		err = pe.Err
	}
	return fmt.Errorf("copy %s for the Codex home: %w", exports.HidePath(shown), exports.HideError(err))
}

// readBatch is how many entries [treeCopy.dir] reads from a folder at a time, so a limit
// stops the read of a large folder early.
const readBatch = 256

// dir copies the folder src, shown as shown, into dst, which exists.
func (t *treeCopy) dir(src, dst, shown string) error {
	real, err := filepath.EvalSymlinks(src)
	if err != nil {
		return failed(shown, err)
	}
	if t.open[real] {
		return fmt.Errorf("copy %s for the Codex home: the folder contains itself through a link", exports.HidePath(shown))
	}
	t.open[real] = true
	defer delete(t.open, real)
	f, err := os.Open(src)
	if err != nil {
		return failed(shown, err)
	}
	var names []string
	for {
		batch, err := f.ReadDir(readBatch)
		for _, e := range batch {
			if e.Name() == ".git" {
				continue
			}
			if t.limit != nil {
				if t.entries++; t.entries > t.limit.Entries {
					f.Close()
					return t.limit.TooMany
				}
			}
			names = append(names, e.Name())
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			f.Close()
			return failed(shown, err)
		}
	}
	f.Close()
	slices.Sort(names)
	for _, n := range names {
		if err := t.entry(filepath.Join(src, n), filepath.Join(dst, n), path.Join(shown, n)); err != nil {
			return err
		}
	}
	return nil
}

// entry copies the file, folder or link at p, shown as shown, to the new path to.
func (t *treeCopy) entry(p, to, shown string) error {
	info, err := os.Lstat(p)
	if err != nil {
		return failed(shown, err)
	}
	if info.Mode()&fs.ModeSymlink != 0 {
		target, err := filepath.EvalSymlinks(p)
		if err != nil {
			return failed(shown, err)
		}
		if !slices.ContainsFunc(t.roots, func(r string) bool { return within(target, r) }) {
			return fmt.Errorf(textOutsideLink, exports.HidePath(shown), exports.HidePath(target))
		}
		if info, err = os.Stat(target); err != nil {
			return failed(shown, err)
		}
		p = target
	}
	switch {
	case info.IsDir():
		if err := os.Mkdir(to, 0o755); err != nil {
			return failed(shown, err)
		}
		return t.dir(p, to, shown)
	case info.Mode().IsRegular():
		return t.file(p, to, shown, render.FileMode(info.Mode()))
	default:
		return fmt.Errorf("copy %s for the Codex home: it is neither a folder, a regular file nor a link", exports.HidePath(shown))
	}
}

// file copies the regular file src, shown as shown, to a new file to with mode perm:
// within the limit's file size and the bytes it has left, or within [maxCopiedFile]
// bytes without a limit.
func (t *treeCopy) file(src, to, shown string, perm os.FileMode) error {
	if t.limit == nil {
		if err := copyFile(src, to, perm); err != nil {
			return failed(shown, err)
		}
		return nil
	}
	n, err := copyLimited(src, to, perm, t.limit.FileBytes, t.limit.Bytes-t.written)
	t.written += n
	switch {
	case errors.Is(err, errTooLarge):
		return t.limit.TooLarge(shown)
	case errors.Is(err, errPastBudget):
		return t.limit.TooManyBytes
	case err != nil:
		return failed(shown, err)
	}
	return nil
}

// errTooLarge and errPastBudget are what [copyLimited] returns for a file larger than
// its size limit and for a copy past the bytes it has left.
var (
	errTooLarge   = errors.New("the file is larger than the copy takes")
	errPastBudget = errors.New("the copy passes the bytes it may write")
)

// copyFile copies the regular file src to a new file dst with mode perm, see
// [writeNew]. It reads no device or pipe, and fails for a file of more than
// [maxCopiedFile] bytes.
func copyFile(src, dst string, perm os.FileMode) error {
	in, info, err := openRegular(src)
	if err != nil {
		return err
	}
	defer in.Close()
	if info.Size() > maxCopiedFile {
		return fmt.Errorf("it has %d bytes, more than Codex reads, %d", info.Size(), maxCopiedFile)
	}
	n, err := writeCopy(in, dst, perm, maxCopiedFile)
	if err == nil && n > maxCopiedFile {
		err = fmt.Errorf("it grew past %d bytes while qory copied it", maxCopiedFile)
	}
	return err
}

// copyLimited copies the regular file src to a new file dst with mode perm, see
// [writeNew], and returns the bytes it wrote. It reads no device or pipe, and fails with
// [errTooLarge] for a file of more than max bytes, and with [errPastBudget] for one of
// more than left bytes, by the file's size or by what the read returns.
func copyLimited(src, dst string, perm os.FileMode, max, left int64) (int64, error) {
	in, info, err := openRegular(src)
	if err != nil {
		return 0, err
	}
	defer in.Close()
	switch {
	case info.Size() > max:
		return 0, errTooLarge
	case info.Size() > left:
		return 0, errPastBudget
	}
	n, err := writeCopy(in, dst, perm, min(max, left))
	switch {
	case err != nil:
	case n > max:
		err = errTooLarge
	case n > left:
		err = errPastBudget
	}
	return n, err
}

// openRegular opens the file at src for reading, without waiting on a pipe, and fails
// when it is no regular file.
func openRegular(src string) (*os.File, fs.FileInfo, error) {
	in, err := os.OpenFile(src, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, nil, err
	}
	info, err := in.Stat()
	if err != nil {
		in.Close()
		return nil, nil, err
	}
	if !info.Mode().IsRegular() {
		in.Close()
		return nil, nil, errors.New("it is no regular file")
	}
	return in, info, nil
}

// writeCopy writes up to limit+1 bytes of in to a new file dst with mode perm, see
// [writeNew], and returns how many it wrote; more than limit means in had more.
func writeCopy(in io.Reader, dst string, perm os.FileMode, limit int64) (int64, error) {
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL|syscall.O_NOFOLLOW, perm)
	if err != nil {
		return 0, err
	}
	n, err := io.Copy(out, io.LimitReader(in, limit+1))
	if err == nil {
		// The file was made with perm less the umask, so set perm itself.
		err = out.Chmod(perm)
	}
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	return n, err
}

// WalledConfig is config, a config.toml the compose rendered, with what a walled run adds:
// projects."<path>".trust_level = "untrusted" for each of projects, the paths where the
// run's checkout is in the wall, so Codex reads no hook, rule or setting of the
// repository's .codex and writes no trust setting itself. It leaves out config's hooks
// table: the run binds those hooks in /etc/codex, see [WalledHooks], where Codex runs
// them with no hash, so the run needs neither a trusted_hash nor
// --dangerously-bypass-hook-trust, which would trust an agent's hooks too.
//
// It also turns off the skills Codex ships and the skills of a cloud provider, with
// skills.bundled.enabled = false and cloud.skills.enabled = false, and adds a
// skills.config entry with enabled = false for each name of disabled, then one for each
// SKILL.md path of disabledPaths, after the entries config has, since a later entry
// decides (codex-rs/config/src/skills_config.rs). Codex reads skills.config from this
// file alone, never from a repository's .codex.
//
// It sets cli_auth_credentials_store = "ephemeral", so Codex keeps a login in memory
// only and reads no auth.json from the writable home, which the agent could write
// (codex-rs/login/src/auth/storage.rs, EphemeralAuthStorage). Without a login, Codex
// also reads no cloud-config-bundle-cache.json, whose managed hooks would run without
// trust (codex-rs/cloud-config/src/service.rs, load_startup_bundle). A model provider's
// env_key reads its variable and needs no stored login.
//
// It turns off what runs or keeps the agent's files at the start of a later Codex
// process: features.shell_snapshot = false, since the snapshot sources ~/.bashrc and
// ~/.profile in a login shell (codex-rs/core/src/shell_snapshot.rs); allow_login_shell =
// false, so Codex runs commands with bash -c, not bash -lc (codex-rs/core/src/shell.rs);
// features.goals = false, which would continue a goal the agent set
// (codex-rs/ext/goal/src/runtime.rs); and features.memories = false. Codex 0.167.2 turns
// the first three on by default (codex-rs/features/src/lib.rs). It also sets
// features.unified_exec_tty = false, as Render does, so a shell with a terminal takes no
// command through write_stdin, which runs no PreToolUse hook, and web_search =
// "disabled", as Render does, whatever value config has for the key. A --config flag
// and a trusted project's .codex can set them again; projects are untrusted here, and
// the bind at /etc/codex has no config.toml or requirements.toml.
func WalledConfig(config []byte, projects, disabled, disabledPaths []string) ([]byte, error) {
	m := map[string]any{}
	if _, err := toml.NewDecoder(bytes.NewReader(config)).Decode(&m); err != nil {
		return nil, err
	}
	skills, _ := m["skills"].(map[string]any)
	if skills == nil {
		skills = map[string]any{}
	}
	// skills.bundled.enabled = false is the setting that keeps Codex 0.170.0 from installing
	// its system skills into the writable home: it installs them only when bundled skills
	// are on (codex-rs/ext/skills/src/host_service.rs:164 and :293 at rust-v0.170.0, see
	// bundled_skills_enabled_from_stack). A home whose config.toml has no skills table
	// installs them.
	skills["bundled"] = map[string]any{"enabled": false}
	entries, _ := skills["config"].([]map[string]any)
	for _, name := range disabled {
		entries = append(entries, map[string]any{"name": name, "enabled": false})
	}
	for _, p := range disabledPaths {
		entries = append(entries, map[string]any{"path": p, "enabled": false})
	}
	if len(entries) > 0 {
		skills["config"] = entries
	}
	m["skills"] = skills
	cloud, _ := m["cloud"].(map[string]any)
	if cloud == nil {
		cloud = map[string]any{}
	}
	cloud["skills"] = map[string]any{"enabled": false}
	m["cloud"] = cloud
	m["cli_auth_credentials_store"] = "ephemeral"
	m["allow_login_shell"] = false
	features, _ := m["features"].(map[string]any)
	if features == nil {
		features = map[string]any{}
	}
	for _, f := range []string{"shell_snapshot", "goals", "memories", "unified_exec_tty"} {
		features[f] = false
	}
	m["features"] = features
	m["web_search"] = "disabled"
	if len(projects) > 0 {
		trust := map[string]any{}
		for _, p := range projects {
			trust[p] = map[string]any{"trust_level": "untrusted"}
		}
		m["projects"] = trust
	}
	delete(m, "hooks")
	return render.EncodeTOML(m)
}
