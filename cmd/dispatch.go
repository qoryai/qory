package cmd

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/qoryai/forager/session/runtimes"

	"github.com/qoryai/qory/internal/config"
	"github.com/qoryai/qory/internal/exports"
	"github.com/qoryai/qory/internal/preparation"
	"github.com/qoryai/qory/internal/render"
	"github.com/qoryai/qory/internal/report"
)

// dispatchedArgs are the launch arguments of a dispatched run of rt, one given a run
// key: the runtime's [render.Dispatcher] arguments, and args as given for a runtime that
// is none.
func dispatchedArgs(rt render.Runtime, args []string) []string {
	if d, ok := rt.(render.Dispatcher); ok {
		return d.DispatchedArgs(args)
	}
	return args
}

// walledArgs are the launch arguments of a walled run of rt whose composed harness home is
// home: the runtime's [render.Walled] arguments or its refusal of args, and args as given
// for a runtime that is none.
func walledArgs(rt render.Runtime, args []string, home string) ([]string, error) {
	if w, ok := rt.(render.Walled); ok {
		return w.WalledArgs(args, home)
	}
	return args, nil
}

// withAgentHome is the fixed variables of a walled run of a runtime that is a
// [render.AgentHomer], with its variable, name, pointing at [preparation.AgentHome],
// which qory run agent-env makes new and empty as the last step before the agent starts
// when name is [preparation.EnvAgentHome], Claude Code's.
// A fixed value wins over every other source, and the runtime's deny list leaves it in.
func withAgentHome(fixed []string, name string) []string {
	out := slices.DeleteFunc(slices.Clone(fixed), func(kv string) bool {
		return strings.HasPrefix(kv, name+"=")
	})
	out = append(out, name+"="+preparation.AgentHome)
	slices.Sort(out)
	return out
}

// transcriptLinkFor is the transcript link of a walled run whose renderer is
// a [render.TranscriptLinker] and whose runtime rt has a descriptor with resume: the
// renderer's folder, linked to resume.prefix without its ~/ and its last /, where Forager
// binds the run's transcript folder below HOME. It makes the checks Forager makes before
// it binds that folder: resume.path is resume.prefix followed by
// {cwd_slug}/{session_id}.jsonl, and the place is a clean relative path,
// [preparation.Relative]. Any other run, and a run that fails a check, gets none.
func transcriptLinkFor(renderer render.Runtime, rt runtimes.Runtime) transcriptLink {
	l, ok := renderer.(render.TranscriptLinker)
	if !ok {
		return transcriptLink{}
	}
	r, ok := rt.(runtimes.Resumes)
	if !ok {
		return transcriptLink{}
	}
	rs, ok := r.Resume()
	if !ok || rs.Path != rs.Prefix+"{cwd_slug}/{session_id}.jsonl" {
		return transcriptLink{}
	}
	under := strings.TrimSuffix(strings.TrimPrefix(rs.Prefix, "~/"), "/")
	folder := l.TranscriptFolder()
	if !preparation.Relative(under) || !preparation.Relative(folder) {
		return transcriptLink{}
	}
	return transcriptLink{folder: folder, under: under}
}

// homeInFolder stops a walled run or a run given a run key whose harness home is inside the folder at
// root, the folder the run runs in, by their paths or with their links resolved: such
// a run writes nothing into that folder, no home, no link and no exclude line, since
// the repository's files and commands can change what is there.
func homeInFolder(root, home string) error {
	if !within(root, home) && !within(realPath(root), realPath(home)) {
		return nil
	}
	return input(fmt.Errorf("set --home to a folder outside %[1]s: %[2]s is inside %[1]s, and a walled run or a run with a run key writes no harness into the folder it runs in", exports.Value(root, false), exports.Value(home, false)))
}

// cacheHomes is the root of the homes of walled runs and runs given a run key when neither
// --home nor harness.home sets one: qory/homes under the user's cache directory, ~/Library/Caches
// on macOS and $XDG_CACHE_HOME or ~/.cache on Linux, one folder per checkout under it, as
// <name>-<hash>. qory run takes [runHomeAt] of that folder. The root is
// not under qory's state directory: a walled run mounts its home, and Forager stops
// a run with a mount inside that directory, which contains the run records. root is the
// checkout the run runs in, which the error of a failed lookup prints.
func cacheHomes(root string) (string, error) {
	base, err := os.UserCacheDir()
	if err == nil {
		// A relative HOME makes a relative cache directory: the home, which the agent gets
		// as QORY_HARNESS_HOME, is absolute, from the working directory.
		base, err = filepath.Abs(base)
	}
	if err != nil {
		return "", input(fmt.Errorf("set HOME, or give --home a folder outside %s: a walled run or a run with a run key composes its harness under the cache directory, and the lookup of that directory failed: %w", exports.Value(root, false), err))
	}
	return filepath.Join(base, "qory", "homes"), nil
}

// runHomesDir is the folder under [cacheHomes] of the homes of qory run's runs. A checkout's
// folder there ends in a hash, see [checkout.Key], so it is never this one.
const runHomesDir = "runs"

// runHomeAt is at, a checkout's folder under [cacheHomes], for the run id of a run given a run
// key or a run code, or of a person's walled run: the home is runs/<name>-<hash>/<id> there,
// which [removeRunHome] removes, so a second run leaves the first run's home as it is. The
// report is runs/<name>-<hash>-report.json, so a module keeps its pin between runs. A --home of
// the root writes and removes only <name>-<hash> and its report, and neither is in runs.
func runHomeAt(at places, id string) places {
	runs := filepath.Join(filepath.Dir(at.home), runHomesDir, filepath.Base(at.home))
	at.home, at.report = filepath.Join(runs, id), reportFor(runs)
	return at
}

// withCacheHome is conf with the home of a walled run or a run given a run key in the checkout
// at root: harness.home, else [cacheHomes].
func withCacheHome(root string, conf config.Config) (config.Config, error) {
	if conf.Home != "" {
		return conf, nil
	}
	homes, err := cacheHomes(root)
	if err != nil {
		return conf, err
	}
	conf.Home = homes
	return conf, nil
}

// runHomesKept is set by the tests that read a run's home once the run is over.
var runHomesKept bool

// removeRunHome removes the home of a run of [runHomeAt], and what a compose cut short left
// beside it, when the run ends. report prints a line of qory run.
func removeRunHome(home string, report func(string)) {
	if runHomesKept {
		return
	}
	for _, path := range []string{home, home + ".tmp"} {
		if err := os.RemoveAll(path); err != nil {
			report(fmt.Sprintf(textCopyNoRemove, exports.Value(path, false), shownError(err)))
		}
	}
}

// locateRun is [locate] for qory run and qory run resend: given a run key or a run code,
// keyed, the checkout's qory.yaml sets no env key and no machine harness setting, such
// as harness.launch, as under extends, so the repository a dispatched run works on does
// not configure how it starts. composes is set for qory run, which composes the harness:
// the home is outside the checkout unless --home or harness.home puts it inside, see
// [withCacheHome], and a home inside the checkout or inside the working directory stops
// the run with [homeInFolder] before any other check of the home, and before anything
// is written. Without keyed, walled reports whether the configuration starts a wall: a run
// with no wall takes the home as [locate] does, and a walled run takes it as a keyed one. A
// run with no wall and no --home keeps no links when harness.links is unset and the
// report of the home at [config.DefaultHome] says the last compose wrote none. A
// walled run is a run with no links, whatever harness.links sets: it writes nothing into the
// folder it runs in.
func locateRun(o homeOptions, keyed, composes bool, walled func(config.Config) bool) (places, config.Config, error) {
	if !keyed {
		if !composes {
			return locate(o)
		}
		return locateWith(o, func(root string) (config.Config, error) {
			conf, err := configFor(root)
			if err != nil {
				return conf, err
			}
			if !walled(conf) {
				if o.home == "" && conf.Links == "" && homeReportsNoLinks(root, conf) {
					conf.Links = config.LinksNone
				}
				return conf, nil
			}
			conf.Links = config.LinksNone
			if o.home != "" {
				return conf, nil
			}
			return withCacheHome(root, conf)
		}, func(root, home string) error {
			// A configuration that does not load stops the run where locateWith loads it.
			if conf, err := configFor(root); err != nil || !walled(conf) {
				return nil
			}
			return homeInFolders(root, home)
		})
	}
	var check func(root, home string) error
	if composes {
		check = homeInFolders
	}
	return locateWith(o, func(root string) (config.Config, error) {
		if err := configInCheckout(root); err != nil {
			return config.Defaults(), input(err)
		}
		conf, err := config.Load(root, false)
		if err != nil {
			return conf, input(err)
		}
		if composes && walled != nil && walled(conf) {
			conf.Links = config.LinksNone
		}
		if !composes || o.home != "" {
			return conf, nil
		}
		return withCacheHome(root, conf)
	}, check)
}

// homeReportsNoLinks reports whether the checkout at root has its home at
// [config.DefaultHome] under conf, and [noLinksAtDefaultHome] is true for root.
func homeReportsNoLinks(root string, conf config.Config) bool {
	home, err := configuredHome(root, conf, homeOptions{})
	return err == nil && home == filepath.Join(root, config.DefaultHome) && noLinksAtDefaultHome(root)
}

// noLinksAtDefaultHome reports whether the last compose at the checkout's
// [config.DefaultHome] wrote no link, as one with --no-links does. A missing or
// unreadable report counts as links.
func noLinksAtDefaultHome(root string) bool {
	rep, err := report.Read(reportFor(filepath.Join(root, config.DefaultHome)))
	return err == nil && rep.Links == report.NoLinks
}

// homeInFolders is [homeInFolder] for the checkout at root, then for the working
// directory, the folder the session runs in: a home --home names by its report is for
// the checkout the report names, which may be another one.
func homeInFolders(root, home string) error {
	if err := homeInFolder(root, home); err != nil {
		return err
	}
	cwd, err := os.Getwd()
	if err != nil {
		return input(fmt.Errorf("change to a folder that exists and that you can read, and run again: the lookup of the working directory failed: %w", err))
	}
	return homeInFolder(cwd, home)
}
