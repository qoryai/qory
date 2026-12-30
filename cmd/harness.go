package cmd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/qoryai/forager/accesskey"
	"github.com/qoryai/forager/session"
	"github.com/spf13/cobra"

	"github.com/qoryai/qory/internal/checkout"
	"github.com/qoryai/qory/internal/compose"
	"github.com/qoryai/qory/internal/config"
	"github.com/qoryai/qory/internal/exports"
	"github.com/qoryai/qory/internal/hostgit"
	"github.com/qoryai/qory/internal/render"
	"github.com/qoryai/qory/internal/report"
	"github.com/qoryai/qory/internal/runcopy"
	"github.com/qoryai/qory/internal/runtimelist"
	"github.com/qoryai/qory/internal/sessionguard"
	"github.com/qoryai/qory/internal/source"
	"github.com/qoryai/qory/internal/stack"
	"github.com/qoryai/qory/internal/ui"
	"github.com/qoryai/qory/internal/worktree"

	// Blank imports for their side effect: each runtime package registers itself with the
	// render package in its own init, and this list is therefore the set of runtimes this
	// build can render for. A new runtime package is reachable once it is imported here.
	_ "github.com/qoryai/qory/internal/render/amp"
	_ "github.com/qoryai/qory/internal/render/any"
	_ "github.com/qoryai/qory/internal/render/claude"
	_ "github.com/qoryai/qory/internal/render/codex"
	_ "github.com/qoryai/qory/internal/render/copilot"
	_ "github.com/qoryai/qory/internal/render/cursor"
	_ "github.com/qoryai/qory/internal/render/gemini"
	_ "github.com/qoryai/qory/internal/render/goose"
	_ "github.com/qoryai/qory/internal/render/opencode"
)

// newHarness is the harness noun. It holds no behaviour of its own; cobra prints its
// subcommands when it is run without one.
func newHarness() *cobra.Command {
	harness := &cobra.Command{
		Use:     "harness",
		Aliases: []string{"h"},
		Short:   "Build the agent's harness from modules",
		Long: `Build the agent's harness from modules.

A harness is what an agent reads: instructions, skills, agents, commands, settings and
MCP servers. A module is one piece of it. The stack in qory.yaml lists modules in order.
compose builds one tree from them, for every agent the stack targets.

More: https://github.com/qoryai/qory/blob/main/docs/harness.md`,
		// A verb this noun does not have is an input error, not a help page and exit 0.
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) > 0 {
				return input(fmt.Errorf("unknown command %s for %q", exports.Value(args[0], true), cmd.CommandPath()))
			}
			return cmd.Help()
		},
	}
	harness.AddCommand(newCompose("compose", "c"), newInspect("inspect", "i"), newRemove("remove", "r"), newLaunch("launch", "l"))
	return harness
}

// shortcuts builds the top-level hc, hi, hr and hl commands. They are the same
// constructors as the harness verbs, so the two names cannot drift apart, and they are
// hidden from help because the harness noun is where the tool is meant to be read.
func shortcuts() []*cobra.Command {
	var cmds []*cobra.Command
	for _, c := range []*cobra.Command{newCompose("hc"), newInspect("hi"), newRemove("hr"), newLaunch("hl")} {
		c.Hidden = true
		cmds = append(cmds, c)
	}
	return cmds
}

// places holds the paths every harness verb works with, all absolute, and whether the
// checkout links into the home.
type places struct {
	root   string // the root of the checkout the harness is composed for
	dir    string // the .qory directory in it, which the tool owns entirely; "" when the home is outside the checkout
	home   string // the composed tree: .qory/harness, or its directory under the root harness.home names
	report string // the report of the last compose, beside the home as <home>-report.json
	links  bool   // whether the checkout gets links into the home and exclude lines for them
}

// homeOptions is what a verb was told about the home on its command line: --home, "" for
// the configuration's, and --no-links.
type homeOptions struct {
	home    string
	noLinks bool
}

// reportFor is the report's path for a home, beside it.
func reportFor(home string) string { return home + "-report.json" }

// locate finds the places a verb works with, and the configuration of their checkout:
// from the --home flag, when it names a composed home whose report says which checkout
// it is for, so a verb runs from either side of the pair; else from the checkout the
// process stands in and its configuration.
func locate(o homeOptions) (places, config.Config, error) {
	return locateWith(o, configFor, nil)
}

// locateWith is [locate] with load reading the checkout's configuration. check, when
// not nil, is called with the checkout's root and the home before any other check of
// the home: the home --home names with its report, or the one [configuredHome] sets.
func locateWith(o homeOptions, load func(root string) (config.Config, error), check func(root, home string) error) (places, config.Config, error) {
	at, ok, err := placesFromReport(o)
	if err != nil {
		return at, config.Config{}, err
	}
	root, git := at.root, true
	if ok {
		if check != nil {
			if err := check(at.root, at.home); err != nil {
				return places{}, config.Config{}, err
			}
		}
		if err := reportedNeedsGit(at); err != nil {
			return places{}, config.Config{}, err
		}
	} else if root, git, err = locateRoot(""); err != nil {
		return places{}, config.Config{}, err
	}
	conf, err := load(root)
	if err != nil {
		return places{}, conf, err
	}
	if !ok {
		if check != nil {
			home, err := configuredHome(root, conf, o)
			if err != nil {
				return places{}, conf, err
			}
			if err := check(root, home); err != nil {
				return places{}, conf, err
			}
		}
		at, err = placesIn(root, git, conf, o)
	}
	return at, conf, err
}

// placesFromReport reads the --home flag as a composed home: when a report stands beside
// the directory it names, the report says which checkout the home is for and whether the
// checkout links into it, and the verb needs no checkout to stand in. It reports false
// when the flag is empty or names no such home.
func placesFromReport(o homeOptions) (places, bool, error) {
	if o.home == "" {
		return places{}, false, nil
	}
	home, err := filepath.Abs(o.home)
	if err != nil {
		return places{}, false, err
	}
	rep, err := report.Read(reportFor(home))
	if errors.Is(err, os.ErrNotExist) || err == nil && rep.Checkout == "" {
		return places{}, false, nil
	}
	if err != nil {
		return places{}, false, exports.HideValueError(err, reportFor(home))
	}
	at := places{root: rep.Checkout, home: home, report: reportFor(home), links: rep.Links != report.NoLinks && !o.noLinks}
	// A home is the checkout's .qory/harness, the one home inside a checkout, or a home
	// outside it; any other home is taken as one outside, whatever its report says, so
	// a verb touches nothing of the checkout beyond it.
	if home == filepath.Join(at.root, config.DefaultHome) {
		at.dir = checkout.QoryDir(at.root)
		if info, err := os.Lstat(at.dir); err == nil && (info.Mode()&os.ModeSymlink != 0 || !info.IsDir()) {
			target, _ := os.Readlink(at.dir)
			return places{}, false, &render.ForeignPathError{Path: at.dir, Target: target}
		}
	} else {
		at.links = false
	}
	return at, true, nil
}

// locateRoot finds the checkout holding dir, "" for the working directory, and reports
// whether it is a git working tree. Outside one, the checkout is dir itself with its
// links resolved, as git resolves its top level, and [homeNeedsGit] stops the verb
// unless the home is outside the folder.
func locateRoot(dir string) (string, bool, error) {
	if dir == "" {
		cwd, err := os.Getwd()
		if err != nil {
			return "", false, err
		}
		dir = cwd
	}
	root, err := checkout.Root(dir)
	if err != nil {
		return "", false, err
	}
	git, err := workingTree(root)
	if err != nil {
		return "", false, err
	}
	if !git {
		if real, err := filepath.EvalSymlinks(root); err == nil {
			root = real
		}
	}
	return root, git, nil
}

// workingTree reports whether root is in a git working tree: whether git finds an
// exclude file for it.
func workingTree(root string) (bool, error) {
	file, err := checkout.ExcludeFile(root)
	return file != "", err
}

// placesIn is [placesFor] for the checkout at root, git false when root is not a git
// working tree. Outside git, a home inside the folder, by its path or with its links
// resolved, stops the verb before any check of placesFor, with [needsGit]'s line, and so
// does a home that placesFor puts inside it.
func placesIn(root string, git bool, conf config.Config, o homeOptions) (places, error) {
	if !git {
		home, err := configuredHome(root, conf, o)
		if err != nil {
			return places{}, err
		}
		if within(root, home) || within(root, realPath(home)) {
			return places{}, needsGit(root)
		}
	}
	at, err := placesFor(root, conf, o)
	if err != nil {
		return at, err
	}
	return at, homeNeedsGit(at, git)
}

// reportedNeedsGit is [homeNeedsGit] for places read from a report beside --home: the
// checkout the report is for has to be a git working tree when the home is inside it.
// For a home outside it, git does not run.
func reportedNeedsGit(at places) error {
	if homeNeedsGit(at, false) == nil {
		return nil
	}
	git, err := workingTree(at.root)
	if err != nil {
		return err
	}
	return homeNeedsGit(at, git)
}

// homeNeedsGit stops a verb in a folder that is not a git working tree, git false, unless
// the home is outside the folder, its links resolved: a home inside it is written into
// .qory, linked into the folder and excluded through git, and a folder outside git has no
// exclude file. A home outside writes nothing into the folder.
func homeNeedsGit(at places, git bool) error {
	if git || at.dir == "" && !at.links && !within(at.root, realPath(at.home)) {
		return nil
	}
	return needsGit(at.root)
}

// needsGit is the error for a home inside the folder at root, which is not a git working
// tree.
func needsGit(root string) error {
	return input(fmt.Errorf("set --home or harness.home to a folder outside %[1]s, or run git init in %[1]s: a home inside a folder needs a git working tree there, and %[1]s is not one", exports.Value(root, false)))
}

// configFor reads the configuration a verb other than compose works with for the
// checkout at root: the checkout's own harness keys left out under extends, the way a
// compose leaves them out, and read when the checkout holds no stack at all.
func configFor(root string) (config.Config, error) {
	own := true
	if file, err := config.DiscoverStack(root); err == nil {
		if p, err := config.LoadStack(file); err == nil {
			own = p.Extends.Path == "" && p.Extends.Git == ""
		}
	}
	conf, err := config.Load(root, own)
	if err != nil {
		return conf, input(err)
	}
	return conf, maskAddedShapes(conf.Forager)
}

// placesFor derives the places for the checkout at root from the configuration and the
// flags. The home is --home, else harness.home, else [config.DefaultHome], a relative
// value under the checkout root. A home inside the checkout is .qory/harness and nothing
// else, and .qory has to be a real directory or absent, not a symlink, such as one a
// repository committed, because everything qory writes and removes there goes through
// that path. A home outside the checkout is a root containing one home per checkout, with
// the name [checkout.Key] returns, so one directory serves every checkout and every worktree, and the
// checkout gets no links: harness.links: checkout stops the compose there, except on a walled run,
// which [locateRun] makes a run with no links. Inside, the links are written unless harness.links: none
// or --no-links.
func placesFor(root string, conf config.Config, o homeOptions) (places, error) {
	home, err := configuredHome(root, conf, o)
	if err != nil {
		return places{}, err
	}
	if !within(root, home) {
		// The root's own symlinks are resolved so the tree stands where the directory
		// really is; the home under it is qory's own and is checked by the build.
		if real, err := filepath.EvalSymlinks(home); err == nil {
			home = real
		}
		if conf.Links == config.LinksCheckout && !o.noLinks {
			return places{}, input(fmt.Errorf("harness.links: checkout needs the home inside the checkout, %s; the home is %s", config.DefaultHome, exports.Value(home, false)))
		}
		home = filepath.Join(home, checkout.Key(root))
		return places{root: root, home: home, report: reportFor(home)}, nil
	}
	if home != filepath.Join(root, config.DefaultHome) {
		return places{}, input(fmt.Errorf("a home inside the checkout is %s; %s is not it, and a home elsewhere goes outside the checkout", config.DefaultHome, exports.Value(ui.Short(home, root), false)))
	}
	qdir := checkout.QoryDir(root)
	if info, err := os.Lstat(qdir); err == nil && (info.Mode()&os.ModeSymlink != 0 || !info.IsDir()) {
		target, _ := os.Readlink(qdir)
		return places{}, &render.ForeignPathError{Path: qdir, Target: target}
	}
	return places{root: root, dir: qdir, home: home, report: reportFor(home), links: !o.noLinks && conf.Links != config.LinksNone}, nil
}

// configuredHome is the home that --home, else harness.home, else [config.DefaultHome]
// sets for the checkout at root: absolute and clean, a relative value under root.
func configuredHome(root string, conf config.Config, o homeOptions) (string, error) {
	var home string
	switch {
	case o.home != "":
		abs, err := filepath.Abs(o.home)
		if err != nil {
			return "", err
		}
		home = abs
	case conf.Home != "":
		home = conf.Home
	default:
		home = config.DefaultHome
	}
	if !filepath.IsAbs(home) {
		home = filepath.Join(root, home)
	}
	return filepath.Clean(home), nil
}

// placesAt is the places of the checkout at root under its configuration and no flags,
// for a worktree verb that needs to know where a worktree's home is.
func placesAt(root string) (places, error) {
	conf, err := configFor(root)
	if err != nil {
		return places{}, err
	}
	return placesFor(root, conf, homeOptions{})
}

// within reports whether path is root or below it, both absolute and clean.
func within(root, path string) bool {
	rel, err := filepath.Rel(root, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// homeFlags adds --home to a harness verb.
func homeFlags(c *cobra.Command, o *homeOptions) {
	c.Flags().StringVar(&o.home, "home", "", "where the harness is composed: a directory outside the checkout, one home per checkout under it, or "+config.DefaultHome+" (qory.yaml: harness.home)")
}

// newCompose builds the compose verb under the given name and aliases.
//
// The order of the run matters and is this: locate the checkout, read the configuration,
// discover or load the stack, apply the configuration's runtime and model and then the
// --runtime and --model flags on top of it, look the runtime up before doing any work so
// an unknown name fails early, print the title, compose, and only then touch the disk.
// Nothing is written before the compose succeeds, so a collision or an unreadable module
// leaves the checkout exactly as it was.
//
// -f names the document to compose instead of discovering one. A stack it names, in a
// checkout whose own document extends a stack, is that document's base in place of what
// extends names, and the document may leave extends out altogether: a runner that holds
// the stack tree supplies the base, and the checkout's file carries only what is the
// repository's own. -f also takes a stack reference, <https URL>#<ref>:<folder>: the
// folder is fetched as a git module is, see [compose.LoadReference], and its
// qory-stack.yaml is the stack -f selects.
//
// Writing is four steps in a fixed order: [render.Build] renders the home tree,
// [render.LinkInto] links it into the checkout, [render.LinkModules] writes the module
// links the stack names, and [report.Write] records what happened. The report is
// written last, so a report on disk means a compose went through; the one exception is a
// link step that failed after replacing a file, which writes the report so that remove
// still knows what to restore. A --dry-run checks the home's path as [render.Build] does
// and renders the home tree into a scratch directory, as a check does, so every refusal
// of the build stops it as it stops a compose, then prints the report and writes nothing.
// It skips the steps that hold the home and write the links, the exclude line and the
// report, so what stops those steps, such as a run that uses the home or a file where a
// link goes, stops only a compose. A --check renders the tree again into a scratch
// directory, compares it with the home and exits with [ExitStale] when they differ; the
// merged outputs are generated copies, so an edit to a module's instructions or settings
// leaves the home behind until the next compose, and a check is how a CI gate sees that.
// --force lets a link replace a tracked, unmodified file of the checkout, and the report
// records every path it replaced so remove can print how to get it back. --update fetches
// every git source again. Both flags have their standing value in qory.yaml, and a flag
// set on the command line, such as --force=false, wins over the file.
func newCompose(use string, aliases ...string) *cobra.Command {
	var shared composeOptions
	var runtime string
	var dryRun, check, force, update bool
	var h homeOptions
	c := &cobra.Command{
		Use:     use,
		Aliases: aliases,
		Short:   "Build the harness into the checkout you stand in",
		Long: `Build the harness from the stack's modules into the checkout you stand in.

The tree goes to .qory/harness. Each agent's paths link into it. Git does not see it.
When two modules provide the same entry, compose refuses until the stack picks one.

With --home, or harness.home in qory.yaml, the tree goes outside the checkout, one home
per checkout. The checkout then gets nothing. qory harness launch prints how an agent
reads such a home. A folder that is not a git working tree composes only with such a
home. --no-links writes the tree to .qory/harness with no link; compose still writes the
/.qory exclude line.

--verbose prints each entry and the module it came from.

While a qory run uses the home, compose stops with exit 1 and writes nothing: wait for
that run to end, or set another --home or harness.home. --dry-run does not stop then.

More: https://github.com/qoryai/qory/blob/main/docs/harness.md`,
		Example: `  qory harness compose                   # build the harness here
  qory harness compose --runtime codex   # for Codex instead
  qory harness compose --dry-run         # print the report a compose would write; write nothing
  qory harness compose --check           # in CI: exit 6 when the tree is behind`,
		Args: noArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			defer buzzing(cmd)()
			o := shared
			o.runtime, o.dryRun, o.check, o.verbose, o.homeOptions = runtime, dryRun, check, verbose(cmd), h
			if cmd.Flags().Changed("force") {
				if check {
					return input(errors.New("--check writes nothing, so --force has nothing to replace"))
				}
				o.force = &force
			}
			if cmd.Flags().Changed("update") {
				o.update = &update
			}
			return runCompose(cmd.OutOrStdout(), cmd.ErrOrStderr(), o)
		},
	}
	composeFlags(c, &shared)
	c.Flags().StringVar(&runtime, "runtime", "", "render for these runtimes instead of target.runtime, comma separated ("+strings.Join(render.Names(), ", ")+"; qory.yaml: runtime)")
	c.Flags().BoolVar(&dryRun, "dry-run", false, "build the harness in a temporary folder, print the report, and write nothing")
	c.Flags().BoolVar(&check, "check", false, "compare the home with the stack and modules, write nothing, and exit 6 when a file, a link or a launch variable differs; the checkout's links and the rest of the report are not compared")
	c.Flags().BoolVar(&force, "force", false, "replace a tracked, unmodified file where a link goes; git checkout -- restores it (qory.yaml: force)")
	c.Flags().BoolVar(&update, "update", false, "fetch every git source again, not the cached clone (qory.yaml: update)")
	homeFlags(c, &h)
	c.Flags().BoolVar(&h.noLinks, "no-links", false, "write no link into the checkout; with the home at .qory/harness, compose still writes the /.qory exclude line; harness launch prints how an agent reads the home (qory.yaml: harness.links: none)")
	return c
}

// composeFlags adds the flags that set what a compose builds to c, into o: -f, --model,
// --effort, --tier and --tier-effort. qory harness compose and qory run both call it, so the flags mean the same
// on both. Each later compose flag that qory run takes too is added here, for both
// commands.
func composeFlags(c *cobra.Command, o *composeOptions) {
	c.Flags().StringVarP(&o.file, "file", "f", "", "the qory-stack.yaml, qory.yaml or harness.yaml to compose instead of the one found, or a stack's folder in a git repository as <https URL>#<ref>:<folder>; when the checkout's document extends a stack, this one is its base")
	c.Flags().StringVar(&o.model, "model", "", "write this model instead of target.model (qory.yaml: model)")
	c.Flags().StringVar(&o.effort, "effort", "", "run the main agent at this effort value, one of the values the runtime's descriptor lists, such as high (qory.yaml: harness.effort)")
	c.Flags().StringArrayVar(&o.tiers, "tier", nil, "map a tier to a model id for each agent whose model is ${qory:<tier>}, as <tier>=<model id>; repeat it for each tier (tiers: light, balanced, thinking; qory.yaml: harness.tiers)")
	c.Flags().StringArrayVar(&o.tierEfforts, "tier-effort", nil, "set the effort value for each agent whose model is ${qory:<tier>}, as <tier>=<effort>, beside --tier <tier>=<model id>; repeat it for each tier")
}

// composeOptions is what one compose is told: the checkout to compose, "" for the working
// directory's, and the flags of the compose verb, with force and update nil when the flag
// was not given so the configuration decides.
type composeOptions struct {
	dir            string
	file           string
	runtime, model string
	effort         string   // the value of --effort
	tiers          []string // the values of --tier, each <tier>=<model id>
	tierEfforts    []string // the values of --tier-effort, each <tier>=<effort>
	dryRun         bool
	check          bool
	verbose        bool
	force, update  *bool
	homeOptions
	// at, when set, is the places the compose writes, which qory run located for the
	// session it starts, in place of the ones the compose would locate.
	at *places
	// run marks the compose of a qory run: no title, and the warnings kept for the run to
	// print on its stderr.
	run bool
	// inCheckout is set for a run given a run key: every path source that a file inside
	// the checkout lists resolves inside the checkout, every git source it lists is an
	// https URL, the compose reads no git or env key of the checkout's qory.yaml and no
	// machine harness setting, such as model or launch, and it starts as if there were
	// no report.
	inCheckout bool
	// walled is set for a run behind a wall: the home contains copies of every module's
	// files, see [copies].
	walled bool
	// writable are the paths of a walled run's mounts that the container may write.
	writable []string
	// hidden is set for a run whose documents set harness_hidden: the home contains
	// copies of every module's files, as for a walled run, so it contains no link.
	hidden bool
	// git, when set, fetches every git source through a run's stack proxy, into cache, the
	// run's cache: the compose of a run from Qory Apiary, see [source.Git]. With a
	// [source.Named], no text shows the address of a git source.
	git   *source.Git
	cache string
	// ctx, when set, stops every git command of the compose once it ends: qory run's
	// setup context, see [setupLimit].
	ctx context.Context
	// checkedAs, when set, is the harness as a text shows it, such as the workspace's
	// harness, for a compose whose git goes through the run's stack proxy, which sets
	// the run configuration's harness credentials: [compose.CheckBase] checks the URL of the base before it is fetched,
	// and [compose.CheckAddresses] the modules' URLs once the base is read, before any
	// module is fetched.
	checkedAs string
	// fromDocuments is set for the compose of the harness document of a run from a run
	// code, whose file is the copy in the run directory: the compose's errors show a
	// stack that the document defines as checkedAs in Qory Apiary.
	fromDocuments bool
	// fromCode is set for the compose of a run from a run code: a line of
	// [pushChecksWritable] ends with [codeUsed].
	fromCode bool
	// memo, when set, is the memo of the compose's git sources, which qory run shares
	// between the composes of a run's sessions: sealed after the first, it makes a later
	// compose read the run's cache at the first compose's commits, see [source.Memo.Seal].
	// nil makes a memo for this compose alone.
	memo *source.Memo
	// sessions, when set, changes the report before the compose writes it, under the
	// compose's lock: qory run adds the rows of a run of several sessions, see
	// [report.Report.Sessions].
	sessions func(*report.Report)
	// launched, when set, is the report of the run's first compose: the compose of a later
	// session takes its worktree section, so it runs no git that reads objects of the
	// checkout, which a session before could write.
	launched *report.Report
	// launchedConf, when set, is the configuration of the run's first compose, every
	// section of it: the compose of a later session reads no qory.yaml, which a session
	// before could write in the checkout, such as harness.tiers.
	launchedConf *config.Config
	// shapesAdded is set for the compose of a qory run, which added the key shapes of
	// forager.yaml to the mask list when it first read the file: the compose leaves the
	// list as it is, so the run masks with the shapes of that read, even when mask.shapes
	// changes in the file during the run.
	shapesAdded bool
	// alone is set for the compose of a later session of a qory run in the home that the
	// run made for itself: the home holds the session's runtime alone, see
	// [composeOptions.homeRuntimes].
	alone bool
	// root, when set, is the folder the compose reads the checkout's harness file and its
	// path modules from, in place of the checkout: a later session's copy of the commit that
	// session 1 composed, see [laterTarget]. The rules of inCheckout hold for it, the stack's
	// name is the first compose's, and the hooks' programs are not checked again, see
	// [compose.Options.HooksChecked].
	root string
	// plain is set for a session of a member: the home has the form of [render.BuildPlain]
	// and none of a runtime.
	plain bool
	// hooksAt is the commit the compose checks the hooks' programs in, the one a run reads
	// them from, see [compose.Options.HooksAt]; "" is HEAD.
	hooksAt string
	// hookHomes, when set, is the session whose agent hooks get a home rendered right
	// after the home, see [buildHookHomes].
	hookHomes *hookHomesOf
}

// homeRuntimes is every runtime the home holds after a compose for targets, see
// [allRuntimes]. A later session of a run composes for its runtime alone, as a home of one
// runtime gets the tiers of an [render.AloneModel]: the build replaces the home whole, so
// the runtime of the session before leaves it. The runtime's install is outside the home,
// so qory still installs each runtime once per run.
func (o composeOptions) homeRuntimes(home string, targets []render.Runtime) []render.Runtime {
	if o.alone {
		return targets
	}
	return allRuntimes(home, targets)
}

// named is the harness o composes with no address shown, see [source.Named]; nil for any
// other compose.
func (o composeOptions) named() *source.Named {
	if o.git == nil {
		return nil
	}
	return o.git.Named
}

// staleError is what a --check returns when the home does not match what the stack and
// modules say now, or when nothing is composed. [ExitCode] gives it [ExitStale].
type staleError struct {
	// Differences are the paths that differ, empty when nothing is composed.
	Differences []render.Difference
}

// Error says what to do; the paths were printed as rows before the error went up.
func (e *staleError) Error() string {
	if len(e.Differences) == 0 {
		return "nothing composed here; run qory harness compose"
	}
	return "stale: run qory harness compose"
}

// runCheck is --check: it renders the prepared compose into a scratch directory,
// addressed as the home, and compares the two trees. The runtimes are the ones a compose
// builds, the targets and the ones a previous compose wrote, so the comparison is against
// the tree a compose writes. A home that matches prints up to date and the rows a
// compose prints; one that differs prints one row per path and returns a [*staleError].
// A link into a clone of a git source is compared by what the clone holds, so a branch
// that moved to a commit whose files are the same is up to date. The variables the
// compose sets in each launch are compared with the report's launch_env, the one place
// they are kept, see [envDifferences]. The links from the checkout into the home and the
// rest of the report are not compared: a missing link is a foreign path or a remove, and
// the rest of the report changes when the home does.
func runCheck(out io.Writer, pr *prepared) error {
	u := pr.u
	if _, err := os.Stat(pr.at.home); err != nil {
		return &staleError{}
	}
	all := allRuntimes(pr.at.home, pr.targets)
	var differences []render.Difference
	if err := buildInStage(pr.res, pr.at.home, all, func(stage string) (err error) {
		differences, err = render.Diff(stage, pr.at.home, pr.cache)
		return err
	}); err != nil {
		return err
	}
	env, err := launchEnv(pr.res, all, pr.launch)
	if err != nil {
		return input(err)
	}
	differences = append(differences, envDifferences(env, pr.previous.LaunchEnv)...)
	differences = append(differences, effortDifference(pr.rep.Target.Effort, pr.previous.Target.Effort)...)
	rows := [][2]string{{"home", exports.Value(ui.Short(pr.at.home, pr.at.root), false)}}
	if len(differences) == 0 {
		u.Success("up to date")
		u.Fields(append(rows, pr.rows...))
		return nil
	}
	for _, d := range differences {
		rows = append(rows, [2]string{exports.HidePath(d.Path), d.What})
	}
	u.Fields(append(rows, pr.rows...))
	return &staleError{Differences: differences}
}

// buildInStage builds res for runtimes into a new temporary stage, addressed as home, see
// [render.BuildAt], hands the stage to use, when use is not nil, and removes the stage's
// folder after. A check compares the stage with the home; a dry run builds it so that the
// build's refusals stop the dry run as they stop a compose.
func buildInStage(res *compose.Result, home string, runtimes []render.Runtime, use func(stage string) error) error {
	tmp, stage, err := checkStage()
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	if err := render.BuildAt(res, stage, home, runtimes...); err != nil {
		return err
	}
	if use == nil {
		return nil
	}
	return use(stage)
}

// checkStage is [newCheckStage]; a test replaces it to see where a check or a dry run
// builds.
var checkStage = newCheckStage

// newCheckStage makes a new temporary directory, tmp, mode 0700, and returns it with stage,
// the path in it where a check or a dry run builds the home, which does not exist yet. The
// build gives stage mode 0755, and tmp keeps other users from listing it or reading the
// module copies in it.
func newCheckStage() (tmp, stage string, err error) {
	tmp, err = os.MkdirTemp("", "qory-check-")
	if err != nil {
		return "", "", err
	}
	return tmp, filepath.Join(tmp, "home"), nil
}

// envDifferences compares the variables a compose sets in each runtime's launch, want,
// with the ones the last compose recorded in the report, have, which is the only place
// they are kept. Each name that differs is one [render.Difference] at
// launch_env/<runtime>/<NAME>: "changed" for another value, source or kind, "missing" for
// one the compose sets and the report lacks, "extra" for one the compose no longer sets.
func envDifferences(want, have map[string][]report.Var) []render.Difference {
	var out []render.Difference
	runtimes := map[string]bool{}
	for rt := range want {
		runtimes[rt] = true
	}
	for rt := range have {
		runtimes[rt] = true
	}
	for _, rt := range slices.Sorted(maps.Keys(runtimes)) {
		w, h := map[string]report.Var{}, map[string]report.Var{}
		for _, v := range want[rt] {
			w[v.Name] = v
		}
		for _, v := range have[rt] {
			h[v.Name] = v
		}
		names := map[string]bool{}
		for name := range w {
			names[name] = true
		}
		for name := range h {
			names[name] = true
		}
		for _, name := range slices.Sorted(maps.Keys(names)) {
			wv, inWant := w[name]
			hv, inHave := h[name]
			what := ""
			switch {
			case !inHave:
				what = "missing"
			case !inWant:
				what = "extra"
			case wv != hv:
				what = "changed"
			default:
				continue
			}
			out = append(out, render.Difference{Path: "launch_env/" + rt + "/" + name, What: what})
		}
	}
	return out
}

// prepared is a compose that has been read and composed but not written: what
// [prepare] hands to the compose, the dry run and the check.
type prepared struct {
	at       places
	res      *compose.Result
	rep      report.Report
	previous report.Report
	targets  []render.Runtime
	launch   map[string]config.Launch // the configuration's harness.launch, which decides whether a template's variables are its own
	force    bool
	noGit    bool   // the link step runs no git in the checkout: a run given a run key that asks for force, see [render.WithNoGit]
	forceAt  string // the file that sets harness.force, shortened, for the refusal of [gitFolderInRun]; "" for --force
	// everyCompose is the last line of a refusal of the link step, see [keepOnEveryCompose].
	everyCompose string
	cache        string      // where git sources are fetched, so a check compares a link into a clone by what it holds
	rows         [][2]string // the rows every outcome prints after its own: skipped keys, unchecked ranges
	warnings     []string    // the warnings printed, one per git source whose remote could not be reached
	u            *ui.UI
	conf         config.Config // the configuration that the compose read
}

// runCompose is the compose verb's body, for the verb and for a worktree add, which
// composes the worktree it made. out gets the rows, errOut the collision text. With
// check set it compares instead of writing, see [runCheck].
func runCompose(out, errOut io.Writer, o composeOptions) error {
	_, err := composeHome(out, errOut, o)
	return err
}

// composed is what a compose that wrote the home hands back: the report it wrote, the
// runtimes it composed for, and the warnings it printed, for qory run's line.
type composed struct {
	rep      report.Report
	targets  []render.Runtime
	warnings []string
	// harness is the git sources the compose resolved, with their commits, as
	// [harnessSources] lists them.
	harness []session.HarnessSource
	// workflows are the composed stack's workflows, nil for none.
	workflows map[string]stack.Workflow
	// runtimes are the composed stack's pins of the runtimes' versions, nil for none.
	runtimes map[string]stack.RuntimePin
	// pinFile is the name of the checkout's file when the base was fetched over git, ""
	// otherwise: the fix line of a pin that the registry does not have uses it in place
	// of the base's file, which is in a cache clone, see [installRuntime].
	pinFile string
	// checkoutOnly is, per runtime composed for, what [render.CheckoutOnly] lists.
	checkoutOnly map[string][]string
	// submitProgram is the composed harness's submit program, its command with the home's
	// path in it; nil when no module declares one.
	submitProgram *compose.SubmitProgram
	// walled is what a walled run writes its home from, see [walledParts].
	walled walledParts
	// res is the compose's result, which lists the members of each group role.
	res *compose.Result
	// conf is the configuration that the compose read, see [composeOptions.launchedConf].
	conf config.Config
	// hookHomes are the homes of the session's agent hooks, see
	// [composeOptions.hookHomes]; nil for none.
	hookHomes []hookHome
}

// walledParts are the parts of a compose that [render.WalledPreparer.WriteWalledHome]
// reads besides the composed home: the skills the run may load,
// [render.WalledPreparer.AllowedSkills], by the runtime's name, the folders the
// compose read its modules from, compose.Result.SourceDirs, and the commands that a read
// run may not run, compose.Result.ReadDeniedCommands.
type walledParts struct {
	skills     map[string][]string
	sourceDirs []string
	readDenied [][]string
	// reviewers are the names of the agents of the harness's reviews, see
	// [render.IsReviewAgent].
	reviewers []string
	// limits are those of the one session that the home is for, see [guardRules], which no
	// compose sets; nil for a session with none.
	limits *sessionguard.Rules
}

// composeHome is [runCompose] returning what it composed; nil after a check or a dry
// run, which write nothing.
func composeHome(out, errOut io.Writer, o composeOptions) (*composed, error) {
	pr, err := prepare(out, errOut, o)
	if err != nil {
		return nil, err
	}
	defer pr.res.Close()
	if err := pushChecksWritable(o, pr); err != nil {
		return nil, err
	}
	if o.check {
		return nil, runCheck(out, pr)
	}
	at, res, rep, previous, targets, force, u := pr.at, pr.res, pr.rep, pr.previous, pr.targets, pr.force, pr.u
	skippedConfig := pr.rows
	// A verb's compose holds the home as a run does, so it neither replaces the home of a run
	// that reads it nor is replaced by one. A worktree add composes the home of a worktree it
	// just made, and qory run holds its own home before it composes. A dry run writes nothing
	// to the home, so it holds nothing.
	if !o.dryRun && !o.run && o.at == nil {
		lock, err := lockHomeAt(at, "")
		if err != nil {
			return nil, err
		}
		defer lock.Release()
	}
	// A checkout can be composed for several runtimes at once, and can have been
	// composed for others before. The home is one tree that a build replaces
	// whole, so every runtime it is to hold goes into one call: the targets and
	// the runtimes already there, whose links would otherwise stop resolving.
	all := o.homeRuntimes(at.home, targets)
	// The report's target is every runtime the home holds after this compose,
	// the targets first, since the harness was rendered for all of them.
	rep.Target.Runtimes = nil
	for _, rt := range all {
		rep.Target.Runtimes = append(rep.Target.Runtimes, rt.Name())
	}
	if rep.LaunchEnv, err = launchEnv(res, all, pr.launch); err != nil {
		return nil, input(err)
	}
	// A dry run checks the home's path as the build does and builds the home into a
	// temporary stage, as a check does, so the build's refusals stop it as they stop a
	// compose. It skips the hold on the home and the writes after the build, so what
	// stops those steps stops only a compose.
	if o.dryRun {
		if err := render.CheckHome(at.home); err != nil {
			return nil, err
		}
		if err := buildInStage(res, at.home, all, nil); err != nil {
			return nil, err
		}
		if err := rep.PrintBody(out); err != nil {
			return nil, err
		}
		u.Blank()
		u.Success("dry run: nothing written")
		u.Fields(skippedConfig)
		return nil, nil
	}
	if o.plain {
		err = render.BuildPlain(res, at.home, res.Tiers)
	} else {
		err = render.Build(res, at.home, all...)
	}
	if err != nil {
		return nil, err
	}
	var hookHomes []hookHome
	if o.hookHomes != nil {
		if hookHomes, err = buildHookHomes(res, *o.hookHomes, targets); err != nil {
			return nil, err
		}
	}
	if err := write(out, o, at, res, rep, previous, targets, all, force, pr.noGit, pr.forceAt, pr.everyCompose, skippedConfig, u); err != nil {
		return nil, err
	}
	var workflows map[string]stack.Workflow
	var runtimes map[string]stack.RuntimePin
	var pinFile string
	if res.Stack != nil {
		workflows, runtimes = res.Stack.Workflows, res.Stack.RuntimePins
		if res.Base != nil && res.Base.Commit != "" {
			pinFile = res.Stack.ConfigFile()
		}
	}
	checkoutOnly, skills := map[string][]string{}, map[string][]string{}
	for _, rt := range targets {
		checkoutOnly[rt.Name()] = render.CheckoutOnly(rt, res)
		if p, ok := rt.(render.WalledPreparer); ok {
			skills[rt.Name()] = p.AllowedSkills(res)
		}
	}
	parts := walledParts{skills: skills, sourceDirs: res.SourceDirs(), readDenied: res.ReadDeniedCommands}
	for _, e := range res.Entries {
		if render.IsReviewAgent(res, e) {
			parts.reviewers = append(parts.reviewers, e.Name)
		}
	}
	return &composed{rep: rep, targets: targets, warnings: pr.warnings, harness: harnessSources(res, o.named()), workflows: workflows, runtimes: runtimes, pinFile: pinFile, checkoutOnly: checkoutOnly, submitProgram: res.SubmitProgramFor(at.home), walled: parts, res: res, conf: pr.conf, hookHomes: hookHomes}, nil
}

// pushChecksWritable stops a walled run before the home is written when a module
// declares a push check and the agent could change the checks: when the home is inside
// the checkout, and when a mount the container may write is at or inside the home. A
// walled run whose home is inside the checkout or the working directory stops earlier,
// see [homeInFolders]; this check is a backstop. A read-write mount at or inside the home
// stops only a run from a run code here; any other walled run stops on a read-write mount
// other than the checkout's before the run opens, see [writableMount]. A home without push
// checks starts as before. Each line of a run from a run code ends with [codeUsed].
func pushChecksWritable(o composeOptions, pr *prepared) error {
	if !o.run || !o.walled || len(pr.res.PushChecks) == 0 {
		return nil
	}
	ending := "."
	if o.fromCode {
		ending = codeUsed
	}
	if reallyWithin(pr.at.root, pr.at.home) {
		return input(fmt.Errorf("Set harness.home to a folder outside the checkout for a walled run.\n  The harness home %s is inside the checkout, where the agent can change the push checks%s", exports.Value(pr.at.home, false), ending))
	}
	for _, path := range o.writable {
		if liesIn(path, pr.at.home) {
			return input(fmt.Errorf("Mount %[1]s read-only, or move it out of the harness home, for a walled run with push checks.\n  The mount %[1]s is writable and lies in the harness home, so the agent could change the push checks%[2]s", exports.Value(path, false), ending))
		}
	}
	return nil
}

// launchEnv is, per runtime with a launch template, the variables the harness sets when
// its program starts, as the report records them, with launch the configuration's
// harness.launch; nil when it sets none. A module that sets the runtime's shell-call
// cap is refused, see [capSetByModule].
func launchEnv(res *compose.Result, runtimes []render.Runtime, launch map[string]config.Launch) (map[string][]report.Var, error) {
	var out map[string][]report.Var
	for _, rt := range runtimes {
		vars, err := render.LaunchEnv(res, rt, launchOverride(launch, rt.Name()))
		if err != nil {
			return nil, err
		}
		if err := capSetByModule(vars, runtimeTitle(rt), limitsIn(foragerList, rt.Name())); err != nil {
			return nil, err
		}
		if len(vars) == 0 {
			continue
		}
		if out == nil {
			out = map[string][]report.Var{}
		}
		out[rt.Name()] = report.Vars(vars)
	}
	return out, nil
}

// capSetByModule refuses a variable of vars that a module sets, in its settings or its
// env, whose name is limits.shell_call_setting of the runtime's descriptor, the runtime
// whose title is title: the descriptor is the one source of the shell-call cap, see
// [withShellCallCap]. A value in the configuration's env is not refused; the cap
// replaces it. nil when the runtime has no cap or no module sets the name.
func capSetByModule(vars []compose.Var, title string, limits *runtimelist.Limits) error {
	if limits == nil || limits.ShellCallSetting == "" || limits.ShellCallMaxMS == nil {
		return nil
	}
	for _, v := range vars {
		from, ok := strings.CutPrefix(v.From, "module ")
		if v.Name != limits.ShellCallSetting || !ok {
			continue
		}
		module, file, inSettings := strings.Cut(from, ", ")
		place := "env"
		if inSettings {
			place = file
		}
		return exports.Refuse(fmt.Sprintf("Remove %s from %s of module %s.", v.Name, place, accesskey.ShownName(module, false)),
			fmt.Sprintf("%s's runtime descriptor sets it to %d.", title, *limits.ShellCallMaxMS))
	}
	return nil
}

// allRuntimes is every runtime the home holds after a compose for targets: the targets
// first, then the runtimes composed into home earlier, which the build refreshes so their
// links keep resolving.
func allRuntimes(home string, targets []render.Runtime) []render.Runtime {
	targeted := map[string]bool{}
	for _, rt := range targets {
		targeted[rt.Name()] = true
	}
	all := append([]render.Runtime{}, targets...)
	for _, other := range render.Composed(home) {
		if !targeted[other.Name()] {
			all = append(all, other)
		}
	}
	return all
}

// prepare does everything a compose does before it touches the disk: it locates the
// checkout, reads the configuration, discovers or loads the stack, checks every document's
// qory key, resolves the base, applies the configuration's runtime and model and then the
// --runtime and --model flags, looks every runtime up, prints the title, composes, and
// builds the report. A collision is printed on errOut and comes back marked reported.
func prepare(out, errOut io.Writer, o composeOptions) (pr *prepared, err error) {
	// A path of -f that contains a key or a code, such as qrk_, prints as a phrase in
	// each error of the compose, see [exports.HideValueError].
	defer func() { err = exports.HideValueError(err, o.file) }()
	flagTiers, err := tierFlags(o.tiers, o.tierEfforts)
	if err != nil {
		return nil, input(err)
	}
	// A --home naming a composed home says which checkout it is for; otherwise the
	// checkout is the one the process, or the worktree add, stands in.
	at, located, err := placesFromReport(o.homeOptions)
	if err != nil {
		return nil, err
	}
	if located && o.at == nil {
		if err := reportedNeedsGit(at); err != nil {
			return nil, err
		}
	}
	if o.at != nil {
		at, located = *o.at, true
	}
	root, git := at.root, true
	if !located {
		if root, git, err = locateRoot(o.dir); err != nil {
			return nil, err
		}
		if err := runcopy.InRunCopies(root); err != nil {
			return nil, input(err)
		}
	}
	if o.root != "" {
		root = o.root
	}
	if o.inCheckout {
		if err := configInCheckout(root); err != nil {
			return nil, input(o.outsideOf(err, at.root))
		}
	}
	file := o.file
	ref, byRef, err := stack.ParseReference(o.file)
	if err != nil {
		return nil, input(err)
	}
	if file == "" {
		if file, err = config.DiscoverStack(root); err != nil {
			return nil, input(err)
		}
		// Discovery reads the folders above root too, and a later session reads only the
		// files of its copy of a commit.
		if o.root != "" && !within(realPath(o.root), realPath(file)) {
			return nil, input(&runLineError{fmt.Errorf(textLaterAbove, o.used())})
		}
	}
	retired := newRetiredRows(root)
	// Every document with a qory key is checked against the running qory as it is
	// read, before anything is fetched or written: the configuration files, the stack,
	// and the base once extends has resolved it.
	checks := newQoryChecks(root)
	// A checkout that extends a closed base says what it composes the base for in
	// its document's target, and the harness, git and env keys of its own
	// qory.yaml are not read: the runner's configuration is the only one that
	// stands over the document.
	// A run given a run key reads them from no checkout's qory.yaml either, as
	// [locateRun] does, so the repository a dispatched run works on sets no git or env
	// key and no machine harness setting, such as model or launch.
	var conf config.Config
	// checkoutKeys is whether conf has the harness keys of the checkout's file.
	checkoutKeys := false
	loadConf := func(extends bool) (err error) {
		// A later session of a run takes the first compose's configuration whole.
		if o.launchedConf != nil {
			conf = *o.launchedConf
			return nil
		}
		checkoutKeys = !extends && !o.inCheckout
		if conf, err = config.Load(root, checkoutKeys); err != nil {
			return input(err)
		}
		if o.shapesAdded {
			return nil
		}
		return maskAddedShapes(conf.Forager)
	}
	checkConf := func() error {
		for _, r := range conf.Qory {
			if err := checks.check(r.File, "the file", r.Qory); err != nil {
				return err
			}
		}
		for _, r := range conf.Retired {
			retired.add(r.File, r.APIVersion)
		}
		return nil
	}
	update := false
	updateFrom := func() {
		update = conf.Update
		if o.update != nil {
			update = *o.update
		}
	}
	memo := o.memo
	if memo == nil {
		memo = source.NewMemo()
	}
	var p *stack.Stack
	var fetched source.Resolved
	if byRef {
		// A stack reference is fetched before the stack is read, so the configuration
		// that sets how git fetches is read first: the keys of the checkout's qory.yaml are
		// left out when its document composes on the stack, as under extends.
		doc, err := config.Document(root)
		if err != nil {
			return nil, input(err)
		}
		if err := loadConf(doc != ""); err != nil {
			return nil, err
		}
		if err := checkConf(); err != nil {
			return nil, err
		}
		updateFrom()
		fetchOpts := compose.Options{Update: update, Cache: conf.Git.Cache, Timeout: conf.Git.Timeout, Context: o.ctx, Memo: memo}
		if o.git != nil {
			fetchOpts.Git, fetchOpts.Cache = o.git, o.cache
		}
		if o.checkedAs != "" {
			if err := compose.CheckReference(ref); err != nil {
				return nil, input(err)
			}
		}
		if p, fetched, err = compose.LoadReference(ref, fetchOpts); err != nil {
			return nil, composeError(err)
		}
	} else {
		// A document that -f selects in an ancestor directory is refused for a pin, as
		// [config.DiscoverStack] refuses it.
		if o.file != "" {
			if err := config.SelectedDocument(root, file); err != nil {
				return nil, input(err)
			}
		}
		load := config.LoadStack
		if o.fromDocuments {
			// The run's harness document, whose workflows have no name.
			load = config.ComposeRunDocument
		}
		if p, err = load(file); err != nil {
			return nil, input(err)
		}
	}
	retired.add(p.File, p.RetiredAPIVersion)
	// A stack named with -f, in a checkout whose own document extends one, is that
	// document's base, in place of what extends names: the document composes on it,
	// its modules appended and its extensions over the base's. That is how a runner
	// holding the stack tree supplies the base, and the checkout's file need name no
	// version, ref or URL of it. A checkout without a document composes the stack
	// alone, as it always has. A stack reference is a stack, whatever its folder.
	var base *stack.Stack
	var named stack.Source
	if byRef || o.file != "" && !config.IsDocument(file) {
		doc, err := config.Document(root)
		if err != nil {
			return nil, input(err)
		}
		if doc != "" {
			base = p
			if p, named, err = config.OnBase(doc, base.File); err != nil {
				return nil, input(err)
			}
			retired.add(p.File, p.RetiredAPIVersion)
		}
	}
	extends := p.Extends.Path != "" || p.Extends.Git != ""
	doc := p
	if !byRef {
		if err := loadConf(extends); err != nil {
			return nil, err
		}
		updateFrom()
	}
	if !located {
		if at, err = placesIn(root, git, conf, o.homeOptions); err != nil {
			return nil, err
		}
	}
	if !byRef {
		if err := checkConf(); err != nil {
			return nil, err
		}
	}
	if err := checks.check(p.File, "the stack", p.Qory); err != nil {
		return nil, err
	}
	force := conf.Force
	// forceAt is the file that sets harness.force, shortened against the checkout, for a
	// refusal that names it; "" when --force sets force.
	forceAt := exports.HidePath(ui.Short(conf.Origin("harness.force"), at.root))
	if o.force != nil {
		force, forceAt = *o.force, ""
	}
	// A run given a run key replaces nothing that qory did not write, force or not: whether
	// git tracks a path, unchanged, comes from the checkout's .git, and a process of the run
	// could write it. A link that finds a path in its way stops, see [foreignInRun]. No run
	// with a run key writes a link today: its home is never inside the checkout, see
	// [homeInFolders], so it never reaches the link step. This stays as a guard, so that a
	// later change that lets such a run write links does not let it replace a path. Under
	// the force it asks for, its link step runs no git in the checkout either, see
	// [render.WithNoGit]; the compose before it still does.
	noGit := o.inCheckout && force
	if o.inCheckout {
		force = false
	}
	// The last report pins each git module, and the base, to the commit it was
	// composed from: a tag stays there, a branch takes the remote's commit and keeps
	// the pin only offline, and an edited ref resolves anew. The memo puts every
	// source at one URL and ref, the base included, on one commit for this compose.
	previous, _ := report.Read(at.report)
	if o.inCheckout {
		// A report for a run given a run key pins, replaces and links nothing: a branch
		// of the repository can commit one into the checkout, so the compose starts as
		// if there were none.
		previous = report.Report{}
	}
	pins := map[string]string{}
	for _, l := range previous.Modules {
		if l.Pin != source.WorkingTree {
			pins[l.Source] = l.Pin
		}
	}
	opts := compose.Options{Update: update, Pins: pins, Cache: conf.Git.Cache, Timeout: conf.Git.Timeout, Context: o.ctx, Env: conf.Env, Memo: memo, Tiers: resolveTiers(flagTiers, conf), Copies: copies(at, o.walled || o.hidden), Walled: o.walled, Hidden: o.hidden, Checkout: root, HooksAt: o.hooksAt}
	// A later session that composes from the copy of target_version checks no program of a
	// hook again, and runs no git for it: session 1 composed the same harness file, read from
	// the checkout at target_version before the switch to the branch, and checked these hooks'
	// programs in target_version, the commit that every session's hooks read them from, see
	// [hookPin].
	opts.HooksChecked = o.root != ""
	if o.fromDocuments && o.checkedAs != "" {
		opts.StackAs = o.checkedAs + " in Qory Apiary"
	}
	if o.git != nil {
		opts.Git, opts.Cache = o.git, o.cache
	}
	var basePin string
	if previous.Base != nil && previous.Base.Source == p.Extends.String() {
		basePin = previous.Base.Pin
	}
	// A run given a run key reads no folder outside the checkout that a file in the
	// checkout lists, and fetches its git sources over https only: the stack it extends
	// is checked before it is read, and the modules once the base's modules are beside
	// them.
	var docIn bool
	n := o.named()
	if n != nil {
		compose.NameSources(doc, n)
	}
	if o.inCheckout {
		if docIn, err = extendsInCheckout(doc, base, root, o.file == "" || base != nil); err != nil {
			return nil, input(o.outsideOf(err, at.root))
		}
	}
	if o.checkedAs != "" && base == nil {
		if err := compose.CheckBase(doc, o.checkedAs); err != nil {
			return nil, input(err)
		}
	}
	if base != nil {
		p, opts.Base, err = compose.ExtendOn(p, base, source.WorkingTree)
		if err == nil && byRef {
			// The base is the reference, as the report records it, on the commit it
			// resolved to.
			b := opts.Base
			b.Source, b.Pin, b.Commit, b.Ref, b.Warning = ref.String(), fetched.Pin, fetched.Commit, ref.Ref, fetched.Warning
		}
	} else {
		p, opts.Base, err = compose.LoadBase(p, basePin, opts)
	}
	if err != nil {
		return nil, composeError(err)
	}
	if n != nil {
		compose.NameSources(p, n)
	}
	// The rule of a run given a run key comes first, so a source that is not https gets
	// the fix of https before the fix of its user part.
	if o.inCheckout {
		if err := modulesInCheckout(p, doc, base, root, docIn); err != nil {
			return nil, input(o.outsideOf(err, at.root))
		}
	}
	if o.checkedAs != "" {
		if err := compose.CheckAddresses(p, o.checkedAs); err != nil {
			return nil, input(err)
		}
	}
	if opts.Base != nil {
		if err := checks.check(p.File, "the base stack "+shownBase(opts.Base), opts.Base.Qory); err != nil {
			return nil, err
		}
		if base == nil {
			retired.add("the base stack "+shownBase(opts.Base), opts.Base.RetiredAPIVersion)
		}
	}
	if err := mainModelTier(p, conf, o.model); err != nil {
		return nil, input(err)
	}
	effort, effortFrom := runEffort(o.effort, conf, at.root)
	if err := applyTarget(p, opts.Base, conf, o.runtime, o.model, effort); err != nil {
		return nil, input(err)
	}
	// Every targeted runtime is looked up before anything is composed, so an
	// unknown name fails before the disk is touched.
	var targets []render.Runtime
	for _, name := range p.Target.Runtimes {
		rt, err := render.Lookup(name)
		if err != nil {
			return nil, input(err)
		}
		targets = append(targets, rt)
	}
	effortRows, err := checkRunEffort(effort, effortFrom, targets)
	if err != nil {
		return nil, input(err)
	}
	name := p.Name
	switch {
	case name == "" && (o.root != "" || o.launched != nil):
		// A later session takes session 1's name and reads no .git of the checkout, which a
		// session before could write.
		if o.launched == nil {
			return nil, &runLineError{fmt.Errorf(textLaterNoName, o.used())}
		}
		name = o.launched.Stack
	case name == "":
		if name, err = checkout.RepoKey(at.root); err != nil {
			return nil, err
		}
	}
	u := ui.New(out)
	// The runtimes passed render.Lookup above, so each is a runtime qory knows. qory run
	// prints no title: it prints the lines that start with "qory run:", and its errors
	// under qory's title.
	if !o.run {
		u.Title(accesskey.ShownName(name, false), strings.TrimSpace(p.Target.Runtimes.String()+" "+exports.Value(p.Target.Model, false)))
	}
	res, err := compose.ComposeWith(p, opts)
	var collision *compose.CollisionError
	switch {
	case errors.As(err, &collision):
		printCollision(ui.New(errOut), collision, o.named(), o.inCheckout)
		return nil, reported(err)
	case err != nil:
		return nil, composeError(err)
	}
	// The module roots stay open until the build is done; runCompose closes them, and
	// every refusal below does.
	defer func() {
		if pr == nil {
			res.Close()
		}
	}()
	if err := render.CheckFiles(res); err != nil {
		return nil, input(err)
	}
	// The runtimes the home holds after this compose, the targets and the ones a previous
	// compose wrote, all get the agents' tiers.
	all := o.homeRuntimes(at.home, targets)
	if err := checkTierEfforts(res, all, at.root); err != nil {
		return nil, input(err)
	}
	envRows, err := checkModelVariables(res, conf, all, at, at.dir != "" || o.run && o.walled && !o.inCheckout)
	if err != nil {
		return nil, input(err)
	}
	moved, warnings := resolvedRows(res, u)
	for _, m := range res.Modules {
		retired.add("module "+accesskey.ShownName(m.Name, false), m.RetiredAPIVersion)
	}
	rep := report.New(res, name, at.root, at.home)
	if rep.LaunchEnv, err = launchEnv(res, targets, conf.Launch); err != nil {
		return nil, input(err)
	}
	if !at.links {
		rep.Links = report.NoLinks
	}
	// A runtime's own hosts join the declaration when there is one, under the
	// runtime's name, so a stack that declares needs to know no endpoint.
	if rep.Egress != nil {
		for _, rt := range targets {
			if d, ok := rt.(render.Declarer); ok {
				rep.AddEgress(rt.Name(), d.Egress())
			}
		}
	}
	// The report says which qory wrote it, so a runner's report and a laptop's can be
	// compared; a build with no version, a source build without version control, is
	// left out rather than recorded as nothing.
	if b := build(); b.Version != "" {
		rep.Qory = &report.Build{Version: b.Version, Commit: b.Commit, Source: b.Source}
	}
	// A run given a run key reads no base branch for the report: no step of a run reads it
	// there, and the read runs git in a checkout that the run can write.
	var baseErr error
	if o.launched != nil {
		rep.Worktree = o.launched.Worktree
	} else if !o.inCheckout {
		rep.Worktree, baseErr = reportBase(at.root, conf)
	}
	// The machine harness settings of a qory.yaml at the checkout root are not read
	// under extends, and a row says so, on a dry run as well, so the person who wrote
	// them learns that the base stack decides.
	skippedConfig := moved
	if base != nil {
		what := "(set by -f)"
		if named.Path != "" || named.Git != "" {
			what = "(set by -f, in place of extends " + named.Shown() + ")"
		}
		from := exports.HidePath(ui.Short(base.File, at.root))
		if byRef {
			from = ref.Shown()
		}
		skippedConfig = append(skippedConfig, [2]string{"base", from + "  " + what})
	}
	if own, _ := config.FileIn(root); extends && own != "" {
		skippedConfig = append(skippedConfig, ownFileRows(own, doc, conf, o.inCheckout)...)
	}
	if baseErr != nil {
		skippedConfig = append(skippedConfig, [2]string{"skipped", "worktree.base  (" + exports.HideValueError(baseErr, conf.Worktree.Base).Error() + "; the report lists no base)"})
	}
	skippedConfig = append(skippedConfig, pluginRows(res)...)
	skippedConfig = append(skippedConfig, effortRows...)
	skippedConfig = append(skippedConfig, tierRows(res, all, at.root)...)
	skippedConfig = append(skippedConfig, untrustedHookRows(res, all, at.home)...)
	skippedConfig = append(skippedConfig, envRows...)
	skippedConfig = append(skippedConfig, checks.rows...)
	skippedConfig = append(skippedConfig, retired.rows...)
	cache := opts.Cache
	if cache == "" {
		cache, _ = source.CacheDir()
	}
	return &prepared{at: at, res: res, rep: rep, previous: previous, targets: targets, launch: conf.Launch, force: force, noGit: noGit, forceAt: forceAt, everyCompose: keepOnEveryCompose(conf, root, checkoutKeys), cache: cache, rows: skippedConfig, warnings: warnings, u: u, conf: conf}, nil
}

// copies decides, for the compose, whether the home contains copies of a module's files.
// With all set, every module is copied. A walled run copies every module: the container
// sees no module outside the checkout, whether a folder of this machine or a git source
// fetched into qory's cache or the run directory, at the path a link leads to. A run
// whose harness is hidden copies every module too: Forager masks the text of the home's
// files and fails the join on a link in the home. Otherwise, the home contains copies
// when it is outside the checkout and the module's directory lies in the checkout, as
// written or with every link resolved, against the checkout root as given and resolved: a
// walled run can write the checkout, so a link from the home into it would let the run
// change what the runtime loads. A home inside the checkout then keeps its links, since
// a copy there would end live editing.
func copies(at places, all bool) func(dir string) bool {
	if all {
		return func(string) bool { return true }
	}
	if at.dir != "" {
		return nil
	}
	roots := []string{at.root, resolved(at.root)}
	return func(dir string) bool {
		dirs := []string{dir, resolved(dir)}
		for _, root := range roots {
			for _, d := range dirs {
				if within(root, d) {
					return true
				}
			}
		}
		return false
	}
}

// resolved is path with every link resolved, or path as it is when it cannot be
// resolved.
func resolved(path string) string {
	if real, err := filepath.EvalSymlinks(path); err == nil {
		return real
	}
	return path
}

// resolvedRows prints a warning for each git source whose remote could not be reached, one
// per URL and ref, and returns a row for the base and each module whose source resolved
// to another commit than the last compose recorded, such as a branch that moved: the
// name, the ref, and the old and new pins. It returns the warnings too.
func resolvedRows(res *compose.Result, u *ui.UI) ([][2]string, []string) {
	var rows [][2]string
	var warnings []string
	if b := res.Base; b != nil {
		if b.Warning != "" {
			warnings = append(warnings, b.Warning)
		}
		if b.Previous != "" {
			rows = append(rows, [2]string{"extends", accesskey.ShownName(b.Name, false) + "  " + exports.Value(b.Ref, false) + " " + b.Previous + " → " + b.Pin})
		}
	}
	for _, l := range res.Modules {
		if l.Warning != "" && !slices.Contains(warnings, l.Warning) {
			warnings = append(warnings, l.Warning)
		}
		if l.Previous != "" {
			rows = append(rows, [2]string{"module", accesskey.ShownName(l.Name, false) + "  " + exports.Value(l.Ref, false) + " " + l.Previous + " → " + l.Pin})
		}
	}
	for _, w := range warnings {
		u.Warn("%s", w)
	}
	return rows, warnings
}

// pluginRows are a row per plugin with parts that qory does not read, which names them.
func pluginRows(res *compose.Result) [][2]string {
	var rows [][2]string
	for _, m := range res.Modules {
		if len(m.Unread) > 0 {
			rows = append(rows, [2]string{"skipped", strings.Join(m.Unread, ", ") + " of module " + accesskey.ShownName(m.Name, false) + "  (qory does not read these parts of a plugin)"})
		}
	}
	return rows
}

// ownFileRows are the rows for the checkout's own qory.yaml under extends: what the
// compose read from it, its document and its worktree keys, and the keys it sets that
// the compose left out, which only the files of the machine set under extends. doc is
// the document the compose read before the base was put under it; it is the own file's
// when it was read from there. noBase leaves worktree.base out: a compose of a run given a
// run key reads no base branch, see [composeOptions.inCheckout].
func ownFileRows(own string, doc *stack.Stack, conf config.Config, noBase bool) [][2]string {
	name := filepath.Base(own)
	var read []string
	if same(doc.File, own) {
		if t := strings.TrimSpace(strings.Join(accesskey.ShownNames(doc.Target.Runtimes), ", ") + " " + exports.Value(doc.Target.Model, false)); t != "" {
			read = append(read, "target "+t)
		}
		if n := len(doc.Modules); n > 0 {
			read = append(read, count(n, "module", "modules"))
		}
		if n := doc.Bind.Len(); n > 0 {
			read = append(read, count(n, "binding", "bindings"))
		}
		if n := len(doc.Extensions); n > 0 {
			read = append(read, count(n, "extension", "extensions"))
		}
	}
	for _, key := range conf.SetBy(own, "worktree") {
		if key == "worktree.base" {
			if noBase {
				continue
			}
			key += " " + exports.Value(conf.Worktree.Base, false)
		}
		read = append(read, key)
	}
	var rows [][2]string
	if len(read) > 0 {
		rows = append(rows, [2]string{"read", name + "  (" + strings.Join(read, ", ") + ")"})
	}
	if len(conf.Ignored) > 0 {
		user := "your " + name
		if dir, err := config.UserDir(); err == nil && dir != "" {
			user = ui.Short(filepath.Join(dir, name), "")
		}
		rows = append(rows, [2]string{"ignored", name + ": " + strings.Join(accesskey.ShownNames(conf.Ignored), ", ") + "  (under extends, only " + user + " and the files above the checkout set these)"})
	}
	return rows
}

// same reports whether two paths name one file once made absolute and clean.
func same(a, b string) bool {
	a, errA := filepath.Abs(a)
	b, errB := filepath.Abs(b)
	return errA == nil && errB == nil && a == b
}

// reportBase resolves the configuration's worktree.base for the report of the checkout at
// root, so a program beside qory reads the repository's base branch instead of deriving
// it. It reads local refs alone. A repository with no base to default to, one with no
// commit or a main checkout on no branch, gets no base and no error; a worktree.base that
// names nothing gets the error, which the compose prints as a row and goes on.
func reportBase(root string, conf config.Config) (*report.Worktree, error) {
	main, err := worktree.Main(root)
	if err != nil {
		return nil, nil
	}
	b, err := worktree.ResolveBase(main, conf.Worktree.Base)
	if err != nil {
		if conf.Worktree.Base == "" {
			err = nil
		}
		return nil, err
	}
	source := b.From
	if b.From == worktree.FromGiven {
		source = conf.Origin("worktree.base")
	}
	return &report.Worktree{Base: &report.WorktreeBase{Branch: b.Branch, Ref: b.Ref, Source: source}}, nil
}

// write is the second half of a compose, after [render.Build] has replaced the home:
// the links into the checkout, the module links, the report, and the rows. all is every
// runtime the home now holds, the targets first. With noGit set, the link step runs no git
// in the checkout, see [render.WithNoGit], and forceAt is the file that sets harness.force,
// which its refusal names. everyCompose is the last line of a refusal of the link step,
// see [keepOnEveryCompose].
func write(out io.Writer, o composeOptions, at places, res *compose.Result, rep, previous report.Report, targets, all []render.Runtime, force, noGit bool, forceAt, everyCompose string, skippedConfig [][2]string, u *ui.UI) error {
	// A path replaced by a previous compose stays replaced: the report keeps
	// listing it until remove takes its link, so the restore hint is not lost to a
	// second compose. A link step that fails has replaced what it replaced, so the
	// report is written on that path too when it contains a replaced path, before
	// the error goes up; a compose that replaced nothing leaves the report as it
	// was, so a report on disk still means a compose that went through.
	rep.Replaced = previous.Replaced
	linked := map[string]render.Linked{}
	var moduleLinks render.Linked
	var takenBack []string
	// The report's exclude lines are the lines this compose wrote, and the lines of the
	// previous report whose link qory wrote still stands, that the exclude file contains
	// after the link step: a line whose link went drops out, and so does a line that
	// someone else added to the file and the report. A run with a run key starts from no
	// previous report, and under WithNoGit unexclude leaves lines in the file, so the file
	// can then contain a line of qory that the report does not list; no run reaches this
	// link step today, see composeOptions.inCheckout.
	var lines []string
	fill := func(extra ...string) error {
		kept, err := render.LinkLines(at.root, previous.ExcludeLines)
		if err != nil {
			return err
		}
		rep.ExcludeLines, err = render.InExclude(at.root, slices.Concat(lines, kept, extra))
		return err
	}
	record := func(l render.Linked, err error) error {
		for _, path := range l.Replaced {
			if !slices.Contains(rep.Replaced, path) {
				rep.Replaced = append(rep.Replaced, path)
			}
		}
		lines = append(lines, l.Excluded...)
		if err != nil && len(rep.Replaced) > 0 {
			_ = fill()
			_ = report.Write(at.report, rep)
		}
		return err
	}
	switch {
	case at.links:
		// The scope of noGit covers the link step alone and ends with it, on every return.
		err := func() error {
			if noGit {
				defer render.WithNoGit(at.root)()
			}
			for _, rt := range all {
				l, err := render.LinkInto(rt, res, at.root, at.home, force)
				linked[rt.Name()] = l
				if err := record(l, err); err != nil {
					if refused := gitFolderInRun(err, o.used(), forceAt); refused != nil {
						return refused
					}
					return explainForeign(err, o, at.root, rep.Replaced, force, everyCompose)
				}
			}
			var previousLinks []string
			for _, l := range previous.Modules {
				if l.Link != "" {
					previousLinks = append(previousLinks, l.Link)
				}
			}
			var err error
			moduleLinks, err = render.LinkModules(res, at.root, at.home, previousLinks, force)
			if err := record(moduleLinks, err); err != nil {
				if refused := gitFolderInRun(err, o.used(), forceAt); refused != nil {
					return refused
				}
				return composeError(explainForeign(err, o, at.root, rep.Replaced, force, everyCompose))
			}
			// fill runs before the scope of noGit ends, so it reads the exclude file
			// without git.
			return fill()
		}()
		if err != nil {
			return err
		}
	case at.dir != "":
		// The home is in the checkout and nothing links to it: the qory directory is
		// qory's and kept out of git, and the links a previous compose wrote are removed
		// the way a compose removes what it does not link.
		if err := render.Exclude(at.root, "/"+checkout.Dir); err != nil {
			return err
		}
		var err error
		if takenBack, err = unlinkAll(at.root); err != nil {
			return err
		}
		if err := fill("/" + checkout.Dir); err != nil {
			return err
		}
	}
	if o.sessions != nil {
		o.sessions(&rep)
	}
	if err := report.Write(at.report, rep); err != nil {
		return err
	}
	if o.verbose {
		var rows [][]string
		for _, e := range rep.Entries {
			rows = append(rows, []string{accesskey.ShownName(e.Kind+"/"+e.Name, false), accesskey.ShownName(e.Module, false)})
		}
		u.Table(rows)
	}
	u.Success("composed %s from %s %s", count(len(rep.Entries), "entry", "entries"), count(len(rep.Modules), "module", "modules"), ui.Pot)
	rows := [][2]string{{"home", exports.Value(ui.Short(at.home, at.root), false)}}
	for _, path := range takenBack {
		rows = append(rows, [2]string{"removed", exports.HidePath(path) + "  (linked by a previous compose; the checkout gets no links)"})
	}
	for _, rt := range all {
		var links []string
		for _, l := range rt.Links(res) {
			if slices.Contains(linked[rt.Name()].Skipped, l.Checkout) {
				continue
			}
			links = append(links, l.Checkout)
		}
		row := strings.Join(links, "  ")
		if !at.links {
			row = "no links  (" + launchHint(rt) + ")"
		}
		if !slices.Contains(targets, rt) {
			row += "  (composed here by a previous compose, refreshed)"
		}
		rows = append(rows, [2]string{rt.Name(), row})
		if kept := linked[rt.Name()].Skipped; len(kept) > 0 {
			rows = append(rows, [2]string{"kept", strings.Join(kept, "  ") + "  (the checkout's files or directories; not linked)"})
		}
		if replaced := linked[rt.Name()].Replaced; len(replaced) > 0 {
			rows = append(rows, [2]string{"replaced", strings.Join(replaced, "  ") + "  (the checkout's file or directory; git checkout -- restores it)"})
		}
		for _, s := range render.Skipped(rt, res) {
			rows = append(rows, [2]string{"skipped", accesskey.ShownName(s, false) + "  (no place in " + rt.Name() + ")"})
		}
	}
	rows = append(rows, skippedConfig...)
	for _, l := range res.Modules {
		if l.Link == "" {
			continue
		}
		switch {
		case !at.links:
			rows = append(rows, [2]string{"link", accesskey.ShownName(l.Link, false) + "  (module " + accesskey.ShownName(l.Name, false) + "; not written, the checkout gets no links)"})
		case slices.Contains(moduleLinks.Replaced, l.Link):
			rows = append(rows, [2]string{"replaced", accesskey.ShownName(l.Link, false) + "  (the checkout's file or directory; git checkout -- restores it)"})
		default:
			rows = append(rows, [2]string{"link", accesskey.ShownName(l.Link, false) + "  (module " + accesskey.ShownName(l.Name, false) + ")"})
		}
	}
	for _, l := range res.Modules {
		if l.Copy {
			rows = append(rows, [2]string{"copied", exports.HidePath(l.Source) + "  (module " + accesskey.ShownName(l.Name, false) + " lies in the checkout, which a walled run can write, so the home contains copies; an edit reaches it on the next compose)"})
		}
	}
	u.Fields(rows)
	return nil
}

// launchHint says how a runtime reads a home the checkout does not link to: the launch
// verb for a runtime that has a launch spec, and for one that has none, that it reads
// the harness through links alone.
func launchHint(rt render.Runtime) string {
	if _, ok := rt.(render.Launcher); ok {
		return "qory harness launch --runtime " + rt.Name() + " prints how to start it"
	}
	return rt.Name() + " reads its harness through links alone; compose with harness.links: checkout"
}

// applyTarget puts the configuration's runtime and model, then the --runtime and --model
// flags, over the document's target, with the effort of the compose, and checks the
// result: a runtime from one of the three, and, under a base stack that lists what it is
// written for in extending.target, a target inside that, whichever of the three set it.
func applyTarget(p *stack.Stack, base *compose.Base, conf config.Config, runtime, model, effort string) error {
	want := p.Target
	if conf.Runtime != nil {
		want.Runtimes = conf.Runtime
	}
	if conf.Model != "" {
		want.Model = conf.Model
	}
	if runtime != "" {
		want.Runtimes = stack.Runtimes(strings.Split(runtime, ","))
		for i, r := range want.Runtimes {
			want.Runtimes[i] = strings.TrimSpace(r)
		}
	}
	if model != "" {
		want.Model = model
	}
	want.Effort = effort
	// The refusal shows where the list came from: the flag, the configuration, or the
	// document, whose path is printed as a message prints one.
	var invalid error
	switch {
	case runtime != "":
		invalid = want.Runtimes.ValidateAt("--runtime", "--runtime sets it.")
	case conf.Runtime != nil:
		invalid = want.Runtimes.ValidateAt("harness.runtime", "harness.runtime in the configuration sets it.")
	default:
		invalid = want.Runtimes.Validate()
		if invalid != nil && p.File != "" {
			invalid = exports.AtPath(exports.HidePath(p.File), invalid)
		}
	}
	if invalid != nil {
		if len(want.Runtimes) == 0 && base != nil {
			return exports.Refuse("Set target.runtime beside extends, or set the runtime in the configuration or with --runtime.", fmt.Sprintf("target.runtime is required, and the base stack %s defines no target.", shownBase(base)))
		}
		return invalid
	}
	if base != nil && base.Extending != nil {
		if err := base.Extending.Target.Check(want, shownBase(base)); err != nil {
			return err
		}
	}
	p.Target = want
	return nil
}

// shownBase is the base stack as a message prints it, name@pin as [compose.Base.String]
// writes it, with the name as [accesskey.ShownName] prints it.
func shownBase(b *compose.Base) string { return accesskey.ShownName(b.Name, false) + "@" + b.Pin }

// composeError classifies what a compose returned: a git source that could not be fetched
// and a file the operating system would not read are failures of the machine, left as
// they are; everything else is a mistake in the stack or a module, an input error. A ref
// the remote no longer has is an input error that reads as the source's own message, with
// no module or extends before it, since it names the URL and the ref itself. When the
// message contains an access key secret or a run key, it reads the same with only the
// secret hidden, as [exports.HideError] prints it.
func composeError(err error) error {
	var gone *source.GoneError
	if errors.As(err, &gone) {
		return input(exports.HideError(gone))
	}
	var fetch *source.FetchError
	var pathErr *fs.PathError
	if errors.As(err, &fetch) || errors.As(err, &pathErr) && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return input(err)
}

// ErrReported marks an error a command has already printed itself, with more detail than
// a single line could carry. The main package matches it with errors.Is and prints nothing
// further. A collision is the one case: [printCollision] shows the modules involved
// and the stack lines that resolve it, and the command returns the collision wrapped so
// that [ExitCode] sees it.
var ErrReported = errors.New("reported")

// reportedError wraps an error a command printed itself. It matches [ErrReported] and
// unwraps to the error it carries.
type reportedError struct{ err error }

// Error is the wrapped error's text.
func (e reportedError) Error() string { return e.err.Error() }

// Unwrap returns the wrapped error, so errors.As reaches a collision inside.
func (e reportedError) Unwrap() error { return e.err }

// Is matches [ErrReported] and nothing else.
func (e reportedError) Is(target error) bool { return target == ErrReported }

// reported wraps err as one the command has printed. A nil err stays nil.
func reported(err error) error {
	if err == nil {
		return nil
	}
	return reportedError{err}
}

// inputError wraps an error in what the person handed the command: the command line, the
// stack, a module, a fragment. [ExitCode] gives it its own status.
type inputError struct{ err error }

// Error is the wrapped error's text.
func (e inputError) Error() string { return e.err.Error() }

// Unwrap returns the wrapped error.
func (e inputError) Unwrap() error { return e.err }

// input wraps err as an error in the input. A nil err stays nil, so a check that passed
// can be wrapped as it is returned.
func input(err error) error {
	if err == nil {
		return err
	}
	return inputError{err}
}

// The exit statuses of the qory command. A caller that branches on the status
// distinguishes a mistake in its input from a collision and from a path qory left alone,
// and everything else from all three.
const (
	// ExitInput is a mistake in the command line or an input file: a flag or an argument
	// that does not exist, a stack, a module or a fragment that does not read.
	ExitInput = 2
	// ExitCollision is a compose refused because two modules ship the same entry.
	ExitCollision = 3
	// ExitForeign is a path qory refuses to replace or remove, because it did not write it.
	ExitForeign = 4
	// ExitVersion is a document whose qory key excludes the running qory.
	ExitVersion = 5
	// ExitStale is a --check that found the home behind the stack and modules, or
	// nothing composed.
	ExitStale = 6
	// ExitNoWorkItem is qory work-item show with no work item, on a command that has no
	// collision: the harness verbs use the same number for ExitCollision.
	ExitNoWorkItem = 3
	// ExitArtifactRefused is a push that failed the run API's check of its type, a limit or
	// its decision, or a verdict for which the run API returns 422 invalid_artifact, on a
	// command that has no foreign path: the harness verbs use the same number for ExitForeign.
	ExitArtifactRefused = 4
)

// ExitCode is the status a process exits with for err: 0 for nil, the runtime's own
// status for a qory run whose runtime exited with one, [ExitInput], [ExitCollision],
// [ExitForeign], [ExitVersion], [ExitStale], [ExitNoWorkItem] or [ExitArtifactRefused] for
// the errors each stands for, and 1 for
// every other failure, such as a git source that could not be fetched or a file that could not be
// written. A command unknown to the tree is an input error too; cobra reports it as a
// plain error whose text starts with "unknown command", which is the one place this
// package reads an error's text.
func ExitCode(err error) int {
	var in inputError
	var collision *compose.CollisionError
	var foreign *render.ForeignPathError
	var written *render.WrittenPathError
	var version *versionError
	var stale *staleError
	var git *hostgit.GitVersionError
	var noWorkItem noWorkItemError
	switch {
	case err == nil:
		return 0
	case exitStatusOf(err):
		code, _ := exitStatus(err)
		return code
	case errors.As(err, &noWorkItem):
		return ExitNoWorkItem
	case artifactRefused(err):
		return ExitArtifactRefused
	case errors.As(err, &collision):
		return ExitCollision
	case errors.As(err, &foreign):
		return ExitForeign
	case errors.As(err, &version):
		return ExitVersion
	case errors.As(err, &stale):
		return ExitStale
	case errors.As(err, &git):
		// A git older than 2.38 exits with 1, also where a verb marks the error as input.
		return 1
	case errors.As(err, &in), errors.As(err, &written), strings.HasPrefix(err.Error(), "unknown command"):
		return ExitInput
	default:
		return 1
	}
}

// foreignError is a [*render.ForeignPathError] worded for the person. The compose's link
// step words it as the fix, what stands at the path, what a previous compose did there,
// and whether --force replaces it; remove --runtime words a folder where a run keeps its
// copy of inputs.json as the fix, first. It unwraps to the refusal, so [ExitCode] and
// errors.As see it.
type foreignError struct {
	err  *render.ForeignPathError
	text string
}

// Error is the worded refusal. Its first line is the fix.
func (e *foreignError) Error() string { return e.text }

// Unwrap returns the refusal it words.
func (e *foreignError) Unwrap() error { return e.err }

// maxChanges is how many changed files a refusal names before it counts the rest.
const maxChanges = 5

// explainForeign words a refusal of the compose's link step, err, for the checkout at
// root, and returns any other error as it is, and a symlinked directory above a link's path
// too, which no flag replaces. It states only what qory knows: what git says of the
// path, whether replaced, the paths the report lists as replaced by a previous compose,
// names it, and whether --force replaces it. Its first line is the fix: a compose with
// --no-links, which leaves the path as it is and removes the links this compose wrote
// before it stopped, under every harness.links value. It prints no --force command,
// because --force deletes the path from the working tree. Its last line is everyCompose.
// The command it prints has each -f, --runtime, --model, --effort, --home, --tier and
// --tier-effort value of o that the person gave, so it composes the same stack for the
// same runtime, model and home. For qory run, --runtime is the run's runtime argument,
// and the command has no --home: the run does not pass its --home to o. A run given a
// run key, o.inCheckout, runs no git in the checkout here, whose .git a process of the
// run could write: its refusal says what stands at the path from the file system alone,
// see [foreignInRun]. No such run reaches the link step today, see
// [composeOptions.inCheckout]'s guard in prepare.
func explainForeign(err error, o composeOptions, root string, replaced []string, force bool, everyCompose string) error {
	var foreign *render.ForeignPathError
	if !errors.As(err, &foreign) {
		return err
	}
	if o.inCheckout {
		return foreignInRun(foreign, root, o.used())
	}
	if foreign.Above {
		return err
	}
	rel, relErr := filepath.Rel(root, foreign.Path)
	if relErr != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return err
	}
	rel = filepath.ToSlash(rel)
	file := o.file
	reason, refused := checkout.Restorable(root, foreign.Path)
	if refused != nil {
		return refused
	}
	if reason == "" && force {
		return err
	}
	tracked := reason != "is not tracked in git"
	var what string
	info, statErr := os.Lstat(foreign.Path)
	switch {
	case statErr != nil:
		return err
	case info.Mode()&os.ModeSymlink != 0:
		what = "a link to " + foreign.Target
	case info.IsDir() && tracked:
		what = "a tracked directory"
	case info.IsDir():
		what = "a directory git does not track"
	case tracked:
		what = "a tracked file"
	default:
		what = "a file git does not track"
	}
	command := "qory harness compose"
	if file != "" {
		command += " -f " + exports.URL(file)
	}
	for _, flag := range []struct{ name, value string }{{"runtime", o.runtime}, {"model", o.model}, {"effort", o.effort}} {
		if flag.value != "" {
			command += " --" + flag.name + " " + exports.Value(flag.value, false)
		}
	}
	for _, tier := range o.tiers {
		command += " --tier " + exports.Value(tier, false)
	}
	for _, effort := range o.tierEfforts {
		command += " --tier-effort " + exports.Value(effort, false)
	}
	if o.home != "" {
		command += " --home " + exports.Value(o.home, false)
	}
	lines := []string{
		"To keep " + rel + " as it is, compose with no links in the checkout: " + command + " --no-links",
		rel + " is " + what + ", not a link qory wrote.",
	}
	again := ""
	if slices.Contains(replaced, rel) {
		lines = append(lines, "A previous compose replaced it (the report lists it as replaced); it has been restored since.")
		again = " again"
	}
	switch {
	case reason == "":
		lines = append(lines, "It has no local changes, so --force would delete it"+again+" and write a link in its place.",
			"Until git checkout -- "+rel+" restores it, git status lists it as changed.")
	case !tracked:
		lines = append(lines, flagRefuses(force)+": git does not track it, so git checkout -- could not restore it.")
	default:
		changes, refused := checkout.Changes(root, foreign.Path)
		if refused != nil {
			return refused
		}
		named := changes
		if len(changes) > maxChanges {
			named = append(slices.Clip(changes[:maxChanges]), fmt.Sprintf("and %d more", len(changes)-maxChanges))
		}
		line := flagRefuses(force) + ": it " + reason + ", which git checkout -- would not bring back"
		if len(named) > 0 && !slices.Equal(named, []string{rel}) {
			line += ": " + strings.Join(named, ", ")
		}
		lines = append(lines, line+".")
	}
	lines = append(lines, everyCompose)
	return &foreignError{err: foreign, text: exports.HidePath(strings.Join(lines, "\n"))}
}

// keepOnEveryCompose is the line that says how every later compose in the checkout at root
// keeps a path qory did not write: harness.links: none, under which a compose writes no
// link into the checkout. It names a file whose harness.links the compose reads: the file
// that sets it, else the checkout's file when checkoutKeys says the compose reads its
// harness keys, which it does not under extends, else the person's qory.yaml in
// [config.UserDir]. The file is shortened against root.
func keepOnEveryCompose(conf config.Config, root string, checkoutKeys bool) string {
	if conf.Links != "" {
		at := exports.HidePath(ui.Short(conf.Origin("harness.links"), root))
		return "To keep it on every compose, change harness.links: " + conf.Links + " to harness.links: " + config.LinksNone + " in " + at + "."
	}
	at := "your " + config.FileName
	if dir, err := config.UserDir(); err == nil && dir != "" {
		at = ui.Short(filepath.Join(dir, config.FileName), "")
	}
	if checkoutKeys {
		for _, file := range conf.Files {
			if same(filepath.Dir(file), root) {
				at = ui.Short(file, root)
			}
		}
	}
	return "To keep it on every compose, set harness.links: " + config.LinksNone + " in " + exports.HidePath(at) + "."
}

// The refusal of a run's link step for a path qory did not write: its fix, for a run with a
// run key alone, and its cause, with the path, what stands there and [codeUsed] for a run
// from a run code.
const (
	textForeignInRunKey  = "Rename or remove the path in the repository."
	textForeignInRunLine = "%s is %s, where qory writes a link to the harness, and a run replaces nothing that qory did not write%s"
)

// foreignInRun words a run's refusal of its link step for foreign, in the checkout at root,
// from the file system alone: a link and its target, a folder or a file, a path under a
// folder that is a link, or "in the way" when qory cannot tell. used is [codeUsed] or
// "". It runs no git, so it cannot say whether git tracks the path. The path, from root when
// it is inside it, and a link's target are quoted when they hold a byte that a line cannot
// show.
func foreignInRun(foreign *render.ForeignPathError, root, used string) error {
	shown := foreign.Path
	if rel, err := filepath.Rel(root, foreign.Path); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		shown = filepath.ToSlash(rel)
	}
	what := "in the way"
	if info, err := os.Lstat(foreign.Path); err == nil {
		switch {
		case info.Mode()&os.ModeSymlink != 0:
			target := foreign.Target
			if target == "" {
				target, _ = os.Readlink(foreign.Path)
			}
			what = "a link to " + hostgit.Shown(exports.Value(target, false))
		case info.IsDir():
			what = "a folder"
		default:
			what = "a file"
		}
	}
	if foreign.Above {
		what = "under a folder that is a link"
	}
	text := fmt.Sprintf(textForeignInRunLine, hostgit.Shown(shown), what, used)
	if used == "" {
		text = textForeignInRunKey + "\n  " + text
	}
	return &foreignError{err: foreign, text: exports.HidePath(text)}
}

// The refusal of a run's link step under force for a .git that is not a clone's plain
// folder, see [render.ExcludeWithNoGit]: its fix, for a run with a run key alone, its
// cause, with what stands in .git, and the file that sets harness.force. The text of a run
// from a run code is the cause and that file on one line, with [codeUsed] at its end.
// A run given a run key never reads harness.force from the qory.yaml of the repository, so
// the text has the file.
const (
	textGitFolderInRunKey  = "Set harness.force: false or use a fresh clone of the repository."
	textGitFolderInRunLine = "%s, and under force a run writes to .git only when .git is the plain folder of a clone"
	textGitFolderInRunAt   = "harness.force is in %s"
)

// gitFolderInRun words err, the refusal of a run's link step to write the exclude file of
// .git with no git, see [render.WithNoGit]: its fix first, but for a run from a run code,
// then what stands in .git, then forceAt, the file that sets harness.force, unless it is
// "". used is [codeUsed] or "". It returns nil for any other error.
func gitFolderInRun(err error, used, forceAt string) error {
	var refused *render.GitFolderError
	if !errors.As(err, &refused) {
		return nil
	}
	cause, at := fmt.Sprintf(textGitFolderInRunLine, refused.Error()), ""
	if forceAt != "" {
		at = fmt.Sprintf(textGitFolderInRunAt, forceAt)
	}
	if used != "" {
		if at != "" {
			cause += "; " + at
		}
		return errors.New(cause + used)
	}
	text := textGitFolderInRunKey + "\n  " + cause
	if at != "" {
		text += "\n  " + at + "."
	}
	return errors.New(text)
}

// flagRefuses opens the line that says --force does not replace a path: it refused, when
// the compose ran with it, and would refuse otherwise.
func flagRefuses(force bool) string {
	if force {
		return "--force does not replace it"
	}
	return "--force would not replace it either"
}

// collisionFile is the name of the file the checkout's modules are listed in, as the
// compose read it: qory.yaml or harness.yaml.
func collisionFile(e *compose.CollisionError) string {
	if e.File == "" {
		return config.FileName
	}
	return e.File
}

// printCollision prints what happened, the modules involved, and the stack lines that
// resolve it, see [compose.CollisionError.Suggest]. A base module's lines
// are the whole entry to write in qory.yaml, with the exclude qory.yaml lists for it. With
// causeOnly, for a run from Qory Apiary, it prints no line that resolves the collision.
func printCollision(u *ui.UI, e *compose.CollisionError, n *source.Named, causeOnly bool) {
	for _, c := range e.Collisions {
		u.Fail(fmt.Errorf("%s is provided by %d modules", accesskey.ShownName(c.Kind+"/"+c.Name, false), len(c.Modules)))
		var rows [][]string
		for _, l := range c.Modules {
			from := exports.URL(e.Sources[l])
			if phrase, ok := namedOf(n, e.Sources[l]); ok {
				from = phrase
			}
			rows = append(rows, []string{accesskey.ShownName(l, false), from, e.Pins[l]})
		}
		u.Table(rows)
		if c.Rename {
			line := "It belongs to the base stack " + accesskey.ShownName(c.Base, false)
			if !causeOnly {
				line += "; rename yours"
			}
			u.Text(line + ".")
			continue
		}
		for _, l := range c.Modules {
			if !e.InBase[l] || c.Base == "" {
				continue
			}
			line := "Module " + accesskey.ShownName(l, false) + " belongs to the base stack " + accesskey.ShownName(c.Base, false)
			if e.ExcludeName(l) != l && !causeOnly {
				line += "; list it in " + collisionFile(e) + " as " + accesskey.ShownName(e.ExcludeName(l), false)
			}
			u.Text(line + ".")
		}
	}
	if causeOnly {
		return
	}
	modules, excludes := e.Suggest(e.Order)
	if len(modules) == 0 {
		return
	}
	u.Blank()
	u.Heading("Fix")
	where := "qory-stack.yaml"
	if e.File != "" {
		where = accesskey.ShownName(e.File, false)
	}
	for _, c := range e.Collisions {
		if c.Base != "" {
			where = collisionFile(e) + ", under harness.modules"
		}
	}
	u.Text("Keep one and exclude it from the others. For example, in " + where + ":")
	for _, l := range modules {
		u.Blank()
		name := accesskey.ShownName(e.ExcludeName(l), false)
		switch {
		case e.InBase[l] && len(e.Excluded[l]) > 0:
			// qory.yaml lists the module already: a second entry would list it twice.
			u.Text("Replace the entry of module " + name + " with:")
			u.Code("- name: "+name, "  exclude:")
		case e.InBase[l]:
			// A base module is listed by its name with the exclude alone.
			u.Code("- name: "+name, "  exclude:")
		default:
			u.Code("- name: "+name, "  ...", "  exclude:")
		}
		block := e.ExcludeOf(l, excludes)
		var kinds []string
		for k := range block {
			kinds = append(kinds, k)
		}
		sort.Strings(kinds)
		for _, k := range kinds {
			u.Code("    " + k + ": [" + strings.Join(accesskey.ShownNames(block[k]), ", ") + "]")
		}
	}
}

// newInspect builds the inspect verb, which reads the report of the last compose and
// prints it. It reads nothing but the report, so it reports the harness as it was composed,
// not the modules as they are now, and it refuses a report of a version it does not read.
func newInspect(use string, aliases ...string) *cobra.Command {
	var h homeOptions
	c := &cobra.Command{
		Use:     use,
		Aliases: aliases,
		Short:   "Show where every entry of the harness came from",
		Long: `Print the report of the composed harness: every entry, and the module it came from.

--verbose adds nothing here.`,
		Args: noArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			at, _, err := locate(h)
			if err != nil {
				return err
			}
			rep, err := readReport(at)
			if err != nil {
				return err
			}
			return rep.Print(cmd.OutOrStdout())
		},
	}
	homeFlags(c, &h)
	return c
}

// readReport reads the report of the last compose for the places, and refuses a report
// of a version this qory does not read. Nothing composed is a plain error naming the
// compose verb.
func readReport(at places) (report.Report, error) {
	rep, err := report.Read(at.report)
	if errors.Is(err, os.ErrNotExist) {
		return rep, fmt.Errorf("no composed harness for %s; run qory harness compose", at.root)
	}
	if err != nil {
		return rep, exports.HideValueError(err, at.report)
	}
	if rep.Version != report.Version {
		return rep, input(fmt.Errorf("%s: report version %d is not one this qory reads; versions: %d", exports.Value(at.report, false), rep.Version, report.Version))
	}
	return rep, nil
}

// newLaunch builds the launch verb, which prints what starts a runtime's program on the
// composed home: the program, its arguments and its environment, from the runtime's own
// launch template with the configuration's harness.launch over it, resolved against the
// home. A launcher evals the line and knows nothing of the home's layout. The runtime is
// --runtime, or the one runtime the harness is composed for; a runtime whose program
// reads its harness from the checkout alone has no launch template, and the verb says so.
func newLaunch(use string, aliases ...string) *cobra.Command {
	var runtime, address string
	var asJSON bool
	var h homeOptions
	c := &cobra.Command{
		Use:     use,
		Aliases: aliases,
		Short:   "Print the command that starts an agent on the harness",
		Long: `Print the command that starts an agent on the composed harness.

The command is one line, quoted for a POSIX shell. Run it as it is, with your
arguments after it. It is the agent's launch template; harness.launch.<runtime> in
qory.yaml changes it. The paths are absolute, so the line works from anywhere.

--json prints the same as one JSON object, with the name the session gives each composed
agent, skill and command. --address <kind>/<name> prints one of those names alone.

An agent that reads its harness from the checkout alone has no launch template.

--verbose adds nothing here.

More: https://github.com/qoryai/qory/blob/main/docs/harness.md#a-home-outside-the-checkout`,
		Example: `  eval "$(qory harness launch --runtime claude)"   # start Claude Code on the harness
  qory harness launch --json                       # the same, as JSON, for a launcher
  qory harness launch --address skills/deploy      # the name the session gives a skill`,
		Args: noArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			at, conf, err := locate(h)
			if err != nil {
				return err
			}
			rep, err := readReport(at)
			if err != nil {
				return err
			}
			if err := ownHome(at, rep, "a launch", "qory prints no launch"); err != nil {
				return err
			}
			name, launch, err := resolveLaunch(rep, conf, runtime, at.home)
			if err != nil {
				return err
			}
			// What the line starts takes the harness's defaults as a run does: a name the
			// deny list holds is left out.
			if launch.Defaults, err = allowedDefaults(launch.Defaults); err != nil {
				return err
			}
			rt, err := render.Lookup(name)
			if err != nil {
				return input(err)
			}
			keys := make([]string, 0, len(rep.Entries))
			for _, e := range rep.Entries {
				keys = append(keys, e.Kind+"/"+e.Name)
			}
			addresses := render.Addresses(keys, rep.Bind, render.AddressOf(rt), rt.Skips())
			if address != "" {
				kind, entry, _ := strings.Cut(address, "/")
				registered, ok := addresses[kind][entry]
				if !ok {
					return input(fmt.Errorf("%s is not an agent, skill, command or role the harness is composed with for %s; --json lists them under addresses", exports.Value(address, false), name))
				}
				_, err = fmt.Fprintln(cmd.OutOrStdout(), registered)
				return err
			}
			if asJSON {
				data, err := json.MarshalIndent(launchJSON{Command: launch.Command, Args: append([]string{}, launch.Args...), Env: envMap(launch.Env()), Addresses: addresses}, "", "  ")
				if err != nil {
					return err
				}
				_, err = fmt.Fprintln(cmd.OutOrStdout(), string(data))
				return err
			}
			_, err = fmt.Fprintln(cmd.OutOrStdout(), shellLine(launch))
			return err
		},
	}
	c.Flags().StringVar(&runtime, "runtime", "", "the runtime to start, one the harness is composed for; the only one when left out")
	c.Flags().BoolVar(&asJSON, "json", false, "print the command, arguments, variables and registered names as one JSON object")
	c.Flags().StringVar(&address, "address", "", "print only the name the session gives this <kind>/<name> or role, such as skills/deploy")
	homeFlags(c, &h)
	return c
}

// launchJSON is what --json prints: the arguments always an array, the variables, at
// least QORY_HARNESS_HOME, and the registered names per kind, left out when the harness
// holds no agent, skill or command the runtime places.
type launchJSON struct {
	Command   string                       `json:"command"`
	Args      []string                     `json:"args"`
	Env       map[string]string            `json:"env,omitempty"`
	Addresses map[string]map[string]string `json:"addresses,omitempty"`
}

// envMap is NAME=value pairs as a map, for --json.
func envMap(env []string) map[string]string {
	out := make(map[string]string, len(env))
	for _, kv := range env {
		name, value, _ := strings.Cut(kv, "=")
		out[name] = value
	}
	return out
}

// shellLine is a launch as one line a POSIX shell reads back as the same command: the
// variables through env, QORY_HARNESS_HOME, then the fixed ones, then the defaults, then
// the program and its arguments, a word of plain characters as it is and anything else in
// single quotes with its own single quotes escaped.
func shellLine(l render.Launch) string {
	words := []string{"env"}
	for _, kv := range l.Env() {
		words = append(words, shellQuote(kv))
	}
	words = append(words, shellQuote(l.Command))
	for _, a := range l.Args {
		words = append(words, shellQuote(a))
	}
	return strings.Join(words, " ")
}

// sortedKeys lists a map's keys in order.
func sortedKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// shellQuote is one word for [shellLine].
func shellQuote(s string) string {
	if s != "" && strings.IndexFunc(s, func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("-_./=:@%+,", r))
	}) < 0 {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// newRemove builds the remove verb. It unlinks for every registered runtime, not only the
// one the stack targets, because a checkout may have been composed for several runtimes
// in turn, and then removes the whole .qory directory. With --runtime it unlinks that
// runtime alone and drops its directory from the home, leaving the rest composed, unless
// it was the last one. Unlinking touches only links this tool wrote and pointed into
// .qory; a file or directory of the checkout's own at the same path is left alone. The
// first unlink error is returned after every runtime has been tried, so one foreign path
// does not leave the rest of the harness behind. When the last compose replaced files of
// the checkout under --force, remove names them and the git command that restores them.
func newRemove(use string, aliases ...string) *cobra.Command {
	var runtime string
	var h homeOptions
	c := &cobra.Command{
		Use:     use,
		Aliases: aliases,
		Short:   "Remove the harness and its links from the checkout",
		Long: `Remove the composed harness and its links from the checkout. A home in the checkout goes with
everything in the .qory directory, also .qory/artifacts and .qory/work-item.json, except
.qory/harness.lock, the lock of the home, which stays with its line in .git/info/exclude.
--runtime does the same when it removes the last composed runtime.

A home outside the checkout, under --home or harness.home, is removed with its report; its
lock file, <home>.lock beside it, stays. The checkout is not touched: nothing was written there.

While a qory run uses the home, remove stops with exit 1 and removes nothing: wait for
that run to end.`,
		Args: noArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			at, _, err := locate(h)
			if err != nil {
				return err
			}
			// A home that a run holds is not removed from under it.
			if _, err := os.Lstat(at.home); had(at) || err == nil {
				lock, err := lockHomeAt(at, "")
				if err != nil {
					return err
				}
				defer lock.Release()
			}
			u := ui.New(cmd.OutOrStdout())
			rep, _ := report.Read(at.report)
			name := rep.Stack
			if name == "" {
				if name, err = checkout.RepoKey(at.root); err != nil {
					return err
				}
			}
			u.Title(accesskey.ShownName(name, false))
			if runtime != "" {
				rt, err := render.Lookup(runtime)
				if err != nil {
					return input(err)
				}
				return removeRuntime(u, at, rt)
			}
			if at.dir == "" {
				return removeOutside(u, at)
			}
			removedAny, unlinkErr := unlinkAll(at.root)
			for _, path := range removedAny {
				u.Success("removed %s", exports.HidePath(path))
			}
			present := had(at)
			if err := removeDir(u, at); err != nil {
				return err
			}
			if !present && len(removedAny) == 0 {
				u.Text("nothing composed here")
			}
			restoreHint(u, at.root, rep.Replaced)
			return unlinkErr
		},
	}
	c.Flags().StringVar(&runtime, "runtime", "", "remove this runtime's links and directory, and a run's inputs.json, outputs.json and key-shapes.json in the home, and keep the rest composed; the last composed runtime removes the whole home")
	homeFlags(c, &h)
	return c
}

// unlinkAll takes every link qory wrote into the checkout at root, for every runtime
// and every module, and returns their checkout paths. The first error comes back after
// every runtime has been tried, so one foreign path does not leave the rest behind.
func unlinkAll(root string) ([]string, error) {
	var removed []string
	var first error
	for _, name := range render.Names() {
		rt, _ := render.Lookup(name)
		gone, err := render.Unlink(rt, root)
		removed = append(removed, gone...)
		if err != nil && first == nil {
			first = err
		}
	}
	gone, err := render.UnlinkModuleLinks(root)
	removed = append(removed, gone...)
	if err != nil && first == nil {
		first = err
	}
	return removed, first
}

// removeOutside removes a home outside the checkout: the tree, its report and a staging
// directory a failed build left, and says so for each that was there. The checkout is
// left alone, since a compose into such a home writes nothing into it.
func removeOutside(u *ui.UI, at places) error {
	removed := false
	for _, path := range []string{at.home, at.report, at.home + ".tmp"} {
		if _, err := os.Lstat(path); err != nil {
			continue
		}
		if err := os.RemoveAll(path); err != nil {
			return err
		}
		u.Success("removed %s", exports.Value(ui.Short(path, ""), false))
		removed = true
	}
	if !removed {
		u.Text("nothing composed here")
	}
	return nil
}

// textInputsFolder stops a remove --runtime that finds a folder, %s, where a run keeps
// its copy of inputs.json or outputs.json, or its file of the key shapes.
const textInputsFolder = "Remove the folder %s, then run the command again.\n" +
	"  A run keeps a file of that name there, and qory removes only that file."

// removeRuntime takes one runtime out of a composed checkout: its links, except the ones
// another runtime in the home shares, its directory in the home, and its name in the
// report's target, and the copies of a run's inputs.json and outputs.json and its file of
// the key shapes in the home. When it was the last runtime in the home, the whole harness
// goes, the way remove without --runtime takes it.
// A replaced file whose link went is named with the git command that restores it, and
// drops out of the report.
func removeRuntime(u *ui.UI, at places, rt render.Runtime) error {
	// A link at the home would take the removal into the folder it leads to.
	if info, err := os.Lstat(at.home); err == nil && info.Mode()&os.ModeSymlink != 0 {
		target, _ := os.Readlink(at.home)
		return &render.ForeignPathError{Path: at.home, Target: target}
	}
	var others []render.Runtime
	composed := false
	for _, o := range render.Composed(at.home) {
		if o.Name() != rt.Name() {
			others = append(others, o)
		} else {
			composed = true
		}
	}
	// A folder where a run keeps its copy of inputs.json or outputs.json, or its file of the
	// key shapes, is not one qory wrote, so a remove that would take the file stops before
	// it removes anything, with [ExitForeign]: one that takes the whole home takes the
	// folder with it, and one for a runtime the home does not hold removes nothing.
	copies := []string{filepath.Join(at.home, inputsFile), filepath.Join(at.home, outputsFile), filepath.Join(at.home, keyShapesFile)}
	for _, copied := range copies {
		if info, err := os.Lstat(copied); err == nil && info.IsDir() && composed && len(others) > 0 {
			return &foreignError{
				err:  &render.ForeignPathError{Path: copied},
				text: fmt.Sprintf(textInputsFolder, exports.Value(ui.Short(copied, at.root), false)),
			}
		}
	}
	rep, _ := report.Read(at.report)
	var removed []string
	if at.dir != "" {
		// A home in the checkout may have been linked by an earlier compose, whatever
		// this one wrote; a home outside it never was.
		var err error
		removed, err = render.Unlink(rt, at.root, others...)
		for _, path := range removed {
			u.Success("removed %s", exports.HidePath(path))
		}
		if err != nil {
			return err
		}
	}
	dir := filepath.Join(at.home, rt.Name())
	if _, statErr := os.Stat(dir); statErr == nil {
		if err := os.RemoveAll(dir); err != nil {
			return err
		}
		u.Success("removed %s", exports.Value(ui.Short(dir, at.root), false))
	} else if len(removed) == 0 {
		u.Text("nothing composed here for " + rt.Name())
		return nil
	}
	if len(others) == 0 {
		if at.dir == "" {
			return removeOutside(u, at)
		}
		gone, err := render.UnlinkModuleLinks(at.root)
		for _, path := range gone {
			u.Success("removed %s", exports.HidePath(path))
		}
		if err != nil {
			return err
		}
		if err := removeDir(u, at); err != nil {
			return err
		}
		restoreHint(u, at.root, rep.Replaced)
		return nil
	}
	var gone []string
	rep.Replaced = slices.DeleteFunc(rep.Replaced, func(path string) bool {
		for _, r := range removed {
			if path == r || strings.HasPrefix(path, r+"/") {
				gone = append(gone, path)
				return true
			}
		}
		return false
	})
	restoreHint(u, at.root, gone)
	// With no report, there is none to keep current: the home says what is composed.
	if rep.Version != 0 {
		rep.Target.Runtimes = nil
		for _, o := range others {
			rep.Target.Runtimes = append(rep.Target.Runtimes, o.Name())
		}
		for rt := range rep.LaunchEnv {
			if !slices.Contains(rep.Target.Runtimes, rt) {
				delete(rep.LaunchEnv, rt)
			}
		}
		// Unlink removed the lines of the links it removed, except where another worktree
		// has something at the path. The report keeps the lines whose link still stands,
		// and the qory directory's line while the home is in the checkout, that the file
		// still contains.
		kept, err := render.LinkLines(at.root, rep.ExcludeLines)
		if err != nil {
			return err
		}
		if at.dir != "" {
			kept = append(kept, "/"+checkout.Dir)
		}
		if rep.ExcludeLines, err = render.InExclude(at.root, kept); err != nil {
			return err
		}
		if err := report.Write(at.report, rep); err != nil {
			return err
		}
	}
	// A copy of inputs.json or outputs.json, or a file of the key shapes, that a run left in
	// the home, such as a run that was killed, makes --check report the home as stale until
	// the next compose, so it goes as it goes with the whole home. It goes after the report
	// is written, so the report is right even when its removal fails. The remove holds the
	// home's lock, so no run reads the file while it goes. A folder there stays: qory did
	// not write it, and the stop above names it whenever the runtime is in the home.
	for _, copied := range copies {
		if info, err := os.Lstat(copied); err == nil && !info.IsDir() {
			if err := os.Remove(copied); err != nil {
				return err
			}
			u.Success("removed %s", exports.Value(ui.Short(copied, at.root), false))
		}
	}
	return nil
}

// had reports whether the qory directory has something to remove before a remove takes it,
// so the remove can say whether it removed anything: the lock file of the home does not
// count. It is read before [removeDir] runs.
func had(at places) bool {
	entries, err := os.ReadDir(at.dir)
	if err != nil {
		return false
	}
	lock := filepath.Base(at.home) + homeLockSuffix
	for _, e := range entries {
		if e.Name() != lock {
			return true
		}
	}
	return false
}

// removeDir removes what the qory directory has and says so when it was there: everything
// but the lock file of the home, harness.lock. The lock file stays, as the file and the same
// inode, because a run that opened it before the remove locks that inode, and a new file
// would let two runs hold the home. The exclude line stays with it, so git sees no
// untracked file. A qory directory with no lock file goes whole, with its exclude line. The
// line goes because the directory does: a stale line would hide a .qory the repository
// later adds. It stays while another worktree of the repository has a .qory of its own,
// since the exclude file is one for all of them and that worktree still needs the line; its
// own remove takes it.
func removeDir(u *ui.UI, at places) error {
	present := had(at)
	info, err := os.Lstat(at.dir)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	kept := false
	if err == nil && info.IsDir() {
		entries, err := os.ReadDir(at.dir)
		if err != nil {
			return err
		}
		lock := filepath.Base(at.home) + homeLockSuffix
		for _, e := range entries {
			if e.Name() == lock {
				kept = true
				continue
			}
			if err := os.RemoveAll(filepath.Join(at.dir, e.Name())); err != nil {
				return err
			}
		}
	} else if err == nil {
		// A link at the qory directory goes alone, not what it leads to.
		if err := os.Remove(at.dir); err != nil {
			return err
		}
	}
	if !kept {
		if err := render.RemoveExclude(at.root, "/"+checkout.Dir); err != nil {
			return err
		}
	}
	if present {
		line := ui.Short(at.dir, at.root)
		if kept {
			line += ", except " + filepath.Base(at.home) + homeLockSuffix + ", the lock of its home"
		}
		u.Success("removed %s", line)
	}
	return nil
}

// restoreHint tells the person how to get back the checkout's own files a compose replaced
// under --force, now that their links are gone. The paths are relative to the checkout
// root, so the command names the root when the person stands elsewhere.
func restoreHint(u *ui.UI, root string, replaced []string) {
	if len(replaced) == 0 {
		return
	}
	command := "git checkout -- " + strings.Join(replaced, " ")
	cwd, _ := os.Getwd()
	if here, err := filepath.EvalSymlinks(cwd); err == nil {
		cwd = here
	}
	if there, err := filepath.EvalSymlinks(root); err == nil && cwd != there {
		command = "git -C " + ui.Short(root, "") + " checkout -- " + strings.Join(replaced, " ")
	}
	u.Blank()
	u.Text("The compose replaced files of the checkout. To restore them:")
	u.Code(command)
}

// count is "1 module" and "2 modules", because a message that reads wrong makes a person
// doubt the number too.
func count(n int, one, many string) string {
	if n == 1 {
		return fmt.Sprintf("%d %s", n, one)
	}
	return fmt.Sprintf("%d %s", n, many)
}
