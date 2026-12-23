package cmd

import (
	"fmt"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/qoryai/forager/session/runtimes"
	"github.com/qoryai/forager/wall"
	"github.com/qoryai/qory/internal/config"

	"github.com/qoryai/qory/internal/exports"
	"github.com/qoryai/qory/internal/hostgit"
	"github.com/qoryai/qory/internal/render"
	"github.com/qoryai/qory/internal/render/codex"
	"github.com/qoryai/qory/internal/runcopy"
	"github.com/qoryai/qory/internal/stack"
	"github.com/qoryai/qory/internal/ui"
)

// The folders of a walled Codex run in the run's folder, <user cache>/qory/runs/<run id>:
// the writable Codex home, and the files and folders the run binds read-only over it.
// They share no path with each other or with the copy, as Forager asks of a mount with a
// target.
const (
	codexHomeName  = "codex-home"
	codexFixedName = "codex-fixed"
)

// writeWalledHome writes the read-only parts of a walled Codex run's home; a test
// replaces it to fail partway.
var writeWalledHome = codex.WriteWalledHome

// systemConfig is the system_config of rt's descriptor: the folders in the wall where
// the runtime reads its system settings, such as /etc/codex. It is none for a runtime
// with no descriptor.
func systemConfig(rt runtimes.Runtime) []string {
	if s, ok := rt.(runtimes.SystemConfigPaths); ok {
		return s.SystemConfigPaths()
	}
	return nil
}

// codexDescriptorShown is the path of this machine's descriptor of Codex, which qory
// reads in place of Forager's, as a person reads it, with the home directory as ~.
func codexDescriptorShown() string {
	name := codex.Runtime + ".yaml"
	dir, err := config.UserDir()
	if err != nil || dir == "" {
		return "~/.config/qory/" + DescriptorsDir + "/" + name
	}
	return ui.Short(filepath.Join(dir, DescriptorsDir, name), "")
}

// withCodexHome is the fixed variables and the defaults of a walled Codex run, with
// CODEX_HOME at [codex.HomeInWall] among the fixed ones and in neither set otherwise. A
// fixed value wins over every other source, and the runtime's deny list leaves it in.
func withCodexHome(fixed, defaults []string) ([]string, []string) {
	other := func(kv string) bool { return strings.HasPrefix(kv, codex.HomeVariable+"=") }
	fixed = slices.DeleteFunc(slices.Clone(fixed), other)
	defaults = slices.DeleteFunc(slices.Clone(defaults), other)
	fixed = append(fixed, codex.HomeVariable+"="+codex.HomeInWall)
	slices.Sort(fixed)
	return fixed, defaults
}

// walledCodexHome makes the Codex home of a walled Codex run in root, the run's folder,
// and returns its mounts. The writable home is the new folder codex-home, bound at
// [codex.HomeInWall]: Codex writes its sessions, its temporary files and its state
// database there. [codex.WriteWalledHome] writes the rest into the new folder codex-fixed,
// from the runtime's directory of the composed home under harnessHome, and each part is
// bound read-only at its target, one name below [codex.HomeInWall], and its folder of
// system settings at each folder of system, the runtime's system_config, see
// [systemConfig]. codex-fixed gets the
// modes of [render.SetModes], whatever the umask was. checkout is the folder
// the run binds as its checkout, the copy or the person's checkout, at its path; the
// trust entries and the disabled skills of the checkout are written for that path and for
// /workspace, where a run whose policy names its image by its reference sees it. workDir
// is the run's working folder, at or below checkout, and each folder that a -C or --cd
// argument in args, the run's Codex arguments, names: each gets untrusted entries at its
// path and under /workspace, as given and with its links resolved, see
// [startDirsInWall] and [codex.WalledRun.WorkDirs]. A run whose
// access is read, readOnly, gets the rules of [readPlaces] of checkout and
// parts.readDenied in rules/read-access.rules.
//
// The path in qory-harness-home, see [codex.WalledRun.HarnessHome], is harnessHome as it
// is: the session sees the home at that path and gets it as QORY_HARNESS_HOME. A walled
// run binds its home at the home's path on this machine, see [enclose]. Forager gives
// the session another path for two folders only, and no walled run has its home in
// either.
//
// The first is the outermost mount that contains the folder the run runs in, in a run
// whose policy names its image by its reference. The home is not there, for three
// reasons:
//   - [homeInFolders] stops a home in the checkout or in the working folder, and a copy
//     is a new folder under qory/runs in the user's cache.
//   - In a run that writes, a mount around that folder and the home would be writable
//     around the home, which is bound read-only, and Forager refuses such a mount.
//   - A run that only reads is a run from a run code, and [codeRun.reportExposed] stops
//     a mount that contains the harness report, which is beside the home, or that
//     overlaps qory's folder in the user's cache.
//
// The second is the folder of the installed runtime, see [useInstalledRuntime]. The
// home is one of the run's mounts, and Forager refuses a mount that is, contains or
// lies inside that folder.
func walledCodexHome(root, harnessHome, checkout, workDir string, args []string, readOnly bool, parts codexParts, system []string) ([]wall.Mount, error) {
	home := filepath.Join(root, codexHomeName)
	if err := os.Mkdir(home, 0o700); err != nil {
		return nil, err
	}
	access := stack.AccessWrite
	if readOnly {
		access = stack.AccessRead
	}
	projects := []string{checkout}
	if checkout != workspaceInWall {
		projects = append(projects, workspaceInWall)
	}
	// The working folder gets the entries of -C . beside those of the arguments.
	workDirs := startDirsInWall(checkout, workDir, append([]string{"."}, codex.StartDirs(args)...))
	fixed := filepath.Join(root, codexFixedName)
	binds, err := writeWalledHome(filepath.Join(harnessHome, codex.Runtime), fixed, codex.WalledRun{
		Projects:    projects,
		Checkouts:   []string{checkout},
		WorkDirs:    workDirs,
		Skills:      parts.skills,
		Access:      access,
		Read:        readPlaces(checkout, parts.readDenied),
		LinkRoots:   parts.sourceDirs,
		HarnessHome: harnessHome,
		System:      system,
		Descriptor:  codexDescriptorShown(),
	})
	if err != nil {
		return nil, err
	}
	// As in a compose, the error hides any access key secret in its paths.
	if err := exports.HideError(render.SetModes(fixed)); err != nil {
		return nil, err
	}
	mounts := []wall.Mount{{Path: home, Target: codex.HomeInWall}}
	for _, b := range binds {
		mounts = append(mounts, wall.Mount{Path: b.Source, ReadOnly: true, Target: b.Target})
	}
	return mounts, nil
}

// startDirsInWall are the paths in the wall of dirs, the values of a walled Codex run's
// -C and --cd arguments, for a run whose checkout is checkout and whose working folder
// is workDir. The wall shows checkout at its path, or at /workspace with the working
// folder at the same path below it. For each of those two paths, each value is resolved
// as Codex resolves it (codex-rs at main 17a0e6f6, not the 0.167.2 tag): a relative
// value against the working folder, with . and .. taken by name and no link followed
// (utils/absolute-path/src/absolutize.rs). Codex looks up the trust of that path with
// every link resolved first, and then of the path as it is
// (config/src/project_trust.rs, from_paths). codex exec also loads a first config for
// the value with every link resolved, a link before a .. that follows it
// (exec/src/lib.rs, canonicalize_existing_preserving_symlinks). All three are returned;
// see [resolveInWall]. A path at or below checkout's path or /workspace is returned at
// the other one too. A path outside both stays as it resolves, also when it escapes the
// checkout.
func startDirsInWall(checkout, workDir string, dirs []string) []string {
	if len(dirs) == 0 {
		return nil
	}
	if workDir == "" {
		workDir = checkout
	}
	type form struct{ at, cwd string }
	forms := []form{{checkout, filepath.ToSlash(workDir)}}
	rel, err := filepath.Rel(realPath(checkout), realPath(workDir))
	if err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && checkout != workspaceInWall {
		forms = append(forms, form{workspaceInWall, path.Join(workspaceInWall, filepath.ToSlash(rel))})
	}
	var found []string
	for _, f := range forms {
		for _, d := range dirs {
			d = filepath.ToSlash(d)
			if !path.IsAbs(d) {
				d = f.cwd + "/" + d
			}
			lexical := path.Clean(d)
			found = append(found, lexical, resolveInWall(lexical, f.at, checkout), resolveInWall(d, f.at, checkout))
		}
	}
	var out []string
	for _, p := range found {
		out = append(out, p)
		for _, f := range forms {
			if r, ok := belowInWall(f.at, p); ok {
				for _, g := range forms {
					out = append(out, path.Join(g.at, r))
				}
			}
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// resolveInWall is p, an absolute path in a wall that shows checkout at at, with
// each link resolved, as the operating system resolves it, a link before a .. that
// follows it. A link at or below at is read from checkout on this machine. A name
// outside at is taken as it is: the wall has it from the image, which qory does not
// read. After [maxLinkHops] links, the rest of p is taken as it is.
func resolveInWall(p, at, checkout string) string {
	todo := strings.Split(p, "/")
	cur := "/"
	for hops := 0; len(todo) > 0; {
		name := todo[0]
		todo = todo[1:]
		switch name {
		case "", ".":
			continue
		case "..":
			cur = path.Dir(cur)
			continue
		}
		next := path.Join(cur, name)
		cur = next
		r, ok := belowInWall(at, next)
		if !ok || r == "." || hops >= maxLinkHops {
			continue
		}
		target, err := os.Readlink(filepath.Join(checkout, filepath.FromSlash(r)))
		if err != nil {
			continue
		}
		hops++
		cur = path.Dir(next)
		if path.IsAbs(target) {
			cur = "/"
		}
		todo = append(strings.Split(filepath.ToSlash(target), "/"), todo...)
	}
	return cur
}

// belowInWall is p relative to dir, both clean absolute paths in the wall, and true when
// p is dir or below it.
func belowInWall(dir, p string) (string, bool) {
	if p == dir {
		return ".", true
	}
	r, ok := strings.CutPrefix(p, strings.TrimSuffix(dir, "/")+"/")
	return r, ok
}

// removeCodexHome removes the folders of [walledCodexHome] from root, the folder of a
// run's copy, when the run ends, also when the copy stays, and before each later Codex
// session of a run. report prints a line of qory run for each folder it could not remove;
// stayed and err are the first such folder and its error, "" and nil when every folder went.
// The error can name a file inside the folder, which an agent could write, so the line has
// it quoted, see [shownRemoval].
func removeCodexHome(root string, report func(string)) (stayed string, err error) {
	for _, name := range []string{codexHomeName, codexFixedName} {
		path := filepath.Join(root, name)
		if _, err := os.Lstat(path); err != nil {
			continue
		}
		if removeErr := runcopy.RemoveFolder(path); removeErr != nil {
			report(removalLine(path, removeErr))
			if err == nil {
				stayed, err = path, removeErr
			}
		}
	}
	return stayed, err
}

// shownRemoval is the error of a removal of a folder that an agent could write, such as a
// Codex home, for a line: quoted when it has a newline, an escape byte or another byte that
// is not printable, which a name in the folder can bring.
func shownRemoval(err error) string { return hostgit.Shown(exports.HideError(err).Error()) }

// removalLine is the line of qory run for the folder at path, which an agent could write,
// that qory could not remove, with the removal's error err, see [shownRemoval].
func removalLine(path string, err error) string {
	return fmt.Sprintf(textCopyNoRemove, exports.Value(path, false), shownRemoval(err))
}

// laterCodexHomeStop is the stop of session n of a run whose Codex home of the session
// before, the folder stayed, could not be removed, with the removal's error err.
func laterCodexHomeStop(n int, stayed string, err error) error {
	return &runLineError{fmt.Errorf(textLaterCodexHome, n-1, hostgit.Shown(exports.Value(stayed, false)), n, shownRemoval(err), codeUsed)}
}
