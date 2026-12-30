package compose

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/BurntSushi/toml"
	"github.com/qoryai/forager/accesskey"

	"github.com/qoryai/qory/internal/exports"
	"github.com/qoryai/qory/internal/module"
	"github.com/qoryai/qory/internal/source"
	"github.com/qoryai/qory/internal/stack"
)

// Module is a stack module resolved to a directory.
type Module struct {
	// Name is the module's name as its manifest declares it, the name excludes, the tree
	// and messages use.
	Name string
	// Description is the manifest's description, "" for none.
	Description string
	// Dir is the absolute directory the module was read from.
	Dir string
	// Source is the stack's source as text: the path of a path source, <git>#<ref> for a
	// git source, either followed by " module <name>" for an export.
	Source string
	// Pin is what the source resolved to: "working-tree" for a path, the commit for a git
	// source.
	Pin string
	// Commit is the full commit id a git source resolved to, "" for a path source.
	Commit string
	// Ref is the git source's ref as the stack writes it, "" for a path source.
	Ref string
	// Previous is the pin the last compose recorded for the source, when this compose
	// resolved it to another commit, such as a branch that moved; "" otherwise.
	Previous string
	// Warning is set when the git source's remote could not be reached and the cached
	// commit was kept; see [source.Resolved.Warning].
	Warning string
	// Dirty is set when git sees uncommitted changes under Dir.
	Dirty bool
	// Variant is the variant chosen for the target runtime, "" for a module without one.
	Variant string
	// Link is the checkout-root name the stack links the module's directory as, "" for
	// none.
	Link string
	// Base marks a module of the base stack, when a checkout's qory.yaml extends one.
	Base bool
	// BaseName, on a base module, is the name the checkout's qory.yaml lists it by to
	// exclude from it, [stack.Module.BaseName]: "" for one the checkout cannot list.
	BaseName string
	// RetiredAPIVersion is the apiVersion the module's manifest declared when it is a
	// retired spelling of the current one, "" otherwise, so the command can report that
	// the manifest wants the line rewritten.
	RetiredAPIVersion string
	// Egress are the hosts the manifest declares the module reaches, sorted; nil when
	// it declares none, empty when it declares that it reaches nothing. An exclude or
	// an only leaves it as it is: a module composed at all declares.
	Egress []string
	// Unread are the parts of a plugin that qory does not read, see [module.Module.Unread];
	// nil for none.
	Unread []string
	// ListedIn is the name of the file that lists the module, where an exclude for it goes.
	ListedIn string
	// Copy marks a module whose directory lies in the checkout, as written or with every
	// link resolved, composed into a home outside the checkout, and every module of a
	// walled run or of a run whose harness is hidden: the home contains copies of its
	// files in place of links to them, so a walled run, which can write the checkout,
	// cannot change what the runtime loads, and reads a module whose directory the
	// container does not see, and the home of a hidden harness contains no link. The
	// compose sets it, once per module, as [Options.Copies] decides.
	Copy bool
	// Walled marks a module marked Copy for a walled run, see [Options.Walled], which
	// copies it wherever its directory lies.
	Walled bool
	// Hidden marks a module marked Copy for a run whose harness is hidden, see
	// [Options.Hidden], which copies it wherever its directory lies.
	Hidden bool
	// Root is the directory of a module marked Copy, opened before the compose read the
	// manifest; nil for any other module, or when the directory could not be opened. The
	// compose reads the bytes of the manifest, AGENTS.md, the settings fragments, the MCP
	// servers and the hooks through Root, and a copy of the module reads every file
	// through it, so what the home receives from the module comes from the directory
	// Root was opened at, whatever a link on the way to Dir leads to later. Which files
	// the module has is read by path. Root stays open until [Result.Close].
	Root *os.Root
	// RealDir is the real path of Root's directory, recorded as the root opened: the
	// directory Dir led to with every link resolved, when that is the directory Root is;
	// "" otherwise. An absolute link inside the module is followed only into it, see
	// [module.ResolveIn].
	RealDir string
	// DirInfo is the directory Root is, as Root's Stat of "." returned it; nil with Root.
	// A copy refuses the module unless Dir, with every link resolved, is still this
	// directory, since the copy follows a link inside the module by that path.
	DirInfo fs.FileInfo
}

// Entry is one entry of the composed tree and the module it came from.
type Entry struct {
	// Kind is one of skills, agents, commands, output-styles, hooks, mcp and files.
	Kind string
	// Name is the entry's name within its kind, one per kind across the composed tree.
	Name string
	// Module is the name of the module that provides the entry.
	Module string
	// Path is absolute: the skill directory, the markdown file, the hook script or the
	// MCP server's JSON file.
	Path string
	// For is the entry, as <kind>/<name>, that required this one, when an only block
	// brought it in for that entry rather than listing it; "" for an entry composed in
	// its own right.
	For string
	// References are the entries the entry's documents reference, as sorted <kind>/<name>
	// keys as written, a role's name included; nil for an entry that references none.
	References []string
	// Tier is the tier an agent's model sets as a placeholder; "" for an agent with a
	// model id or none, and for every other kind.
	Tier string
	// Front is, per key of References that a document's frontmatter references, the
	// first such document, relative to the module root; nil for none.
	Front map[string]string
	// In is, per key of References, the first document that references it, relative to
	// the module root.
	In map[string]string
	// Paths are the globs an agent's frontmatter paths sets, the files of a change the
	// agent reads; nil for an agent without the key, which reads every change.
	Paths []string
	// Note is the note a skill is, see [module.Note]; nil for a skill without the
	// frontmatter key notes_for and for every other kind.
	Note *module.Note
	// PluginRoot is set for an entry with [module.PluginRoot] in one of its documents, which
	// [Result.Document] replaces.
	PluginRoot bool
}

// Exclude is one entry a module left out.
type Exclude struct {
	// Module is the module the entry was dropped from.
	Module string
	// Kind is the entry kind the exclude listed.
	Kind string
	// Name is the dropped entry's name.
	Name string
	// Path is the absolute path of the dropped entry, AGENTS.md or settings fragment in
	// the module, which a copy of the module leaves out; "" for an exported variable.
	Path string
	// Listed is set when the exclude of the checkout's qory.yaml left the entry out of a
	// base module: the name qory.yaml lists the module by. It is "" for an entry the
	// module's exclude or only block left out.
	Listed string
}

// rawFiles and hookFiles hold each settings file, as <runtime>/<file>, whose fragments a
// compose keeps besides the merge, see [RegisterRaw] and [RegisterHooks].
var rawFiles, hookFiles = map[string]bool{}, map[string]bool{}

// RegisterRaw makes a compose keep the bytes of every module's settings/<runtime>/<file>
// fragment in [Result.RawFragments]. A renderer calls it at init, for a file whose
// fragments it reads as written.
func RegisterRaw(runtime, file string) { rawFiles[runtime+"/"+file] = true }

// RegisterHooks makes a compose keep the hooks of every module's
// settings/<runtime>/<file> fragment in [Result.HooksFragments]. A renderer calls it at
// init, for a file whose hooks it checks per module.
func RegisterHooks(runtime, file string) { hookFiles[runtime+"/"+file] = true }

// HooksFragment is the hooks of one module's settings fragment.
type HooksFragment struct {
	// Module is the module's name, and File the fragment's file, such as hooks.json.
	Module, File string
	// Hooks is the value of the fragment's hooks key, as decoded.
	Hooks any
}

// Result is a composed stack: what a renderer writes and what the report records.
type Result struct {
	// Stack is the stack that was composed.
	Stack *stack.Stack
	// Modules are the stack's modules, resolved, in stack order.
	Modules []Module
	// Entries are the composed entries, sorted by kind then name.
	Entries []Entry
	// Excludes are the entries the modules left out, in module order, by kind.
	Excludes []Exclude
	// Settings are the merged fragments: per runtime, per target file, in module order.
	Settings map[string]map[string]map[string]any
	// RawFragments are, per runtime and per file of [RegisterRaw], the bytes of every
	// module's fragment, as written, in module order; nil when no module ships one. The
	// fragments are also merged into Settings like any other; the Codex renderer reads
	// its hooks.json ones to tell a number such as 2.0, which Codex refuses, from 2,
	// which the merge cannot.
	RawFragments map[string]map[string][][]byte
	// HooksFragments are, per runtime, the hooks of every module's fragment of a file of
	// [RegisterHooks] that has a hooks key, as decoded, before the merge, in module
	// order. The runtime's renderer checks each one, so a hook that its program cannot
	// read is found by its module and its place in that module's file.
	HooksFragments map[string][]HooksFragment
	// CheckoutFragments are, per runtime and per target file, the settings fragments of
	// the modules that a checkout's qory.yaml adds to the stack it extends, as decoded,
	// before the merge, in module order; nil when the compose extends no stack or no such
	// module ships a fragment. They are also merged into Settings. A renderer reads them
	// to keep what the checkout allows beside the stack's [stack.Stack.AllowedSkills].
	CheckoutFragments map[string]map[string][]map[string]any
	// MCP contains the composed MCP servers by name, each the object its module's
	// mcp/<name>.json contains, with every $QORY_HARNESS_HOME as written, before
	// substitution. [Result.MCPFor] renders it for a home.
	MCP map[string]map[string]any
	// Node is the absolute path of node that every $QORY_NODE in a settings fragment
	// becomes: [walledNode] for a walled run, the node on the PATH otherwise; ""
	// when no fragment has $QORY_NODE.
	Node string
	// Instructions are the modules' AGENTS.md files joined by a blank line, or "".
	Instructions string
	// Bind is the harness's single roles, <kind>/<role> to the name of the entry that
	// fills the role, every one checked against the composed entries; nil when no single
	// role is set. Roles is the same, with where each name comes from.
	Bind map[string]string
	// Groups is the harness's group roles, <kind>/<role> to the names of the agents
	// that fill the role, in their order, every one checked against the composed
	// entries: each group role a module declares many, nil for a group with no member.
	// Nil when no module declares one.
	Groups map[string][]string
	// Roles are the roles of Bind and the members of Groups, sorted by role, each with
	// the layer that set it, a group's members in their order, then the members the
	// checkout's bind replaced.
	Roles []Role
	// Env are the variables the harness exports, name to value, with every
	// $QORY_HARNESS_HOME as written, before substitution: what the module manifests
	// export, as $QORY_HARNESS_HOME/modules/<name>/<path> or an absolute path outside
	// the module as it is, and the configuration's
	// variables over them. [Result.EnvFor] renders it for a home.
	Env map[string]string
	// Exported is, for each name in Env whose value a module's manifest exports, that
	// module. A name the configuration sets is not in it, since its value is the
	// configuration's.
	Exported map[string]string
	// Base is the stack the checkout's qory.yaml extends, nil for a stack that extends
	// none.
	Base *Base
	// Tiers is, for each tier an agent sets that [Options.Tiers] maps, the entry it maps
	// to; nil when there is none. An agent whose tier is absent here has no map.
	Tiers map[string]stack.Tier
	// PushChecks are the checks the modules declare for the files of an artifact type,
	// sorted by type, one per type; nil when no module declares one. [Result.PushChecksFor]
	// renders them for a home.
	PushChecks []PushCheck
	// SubmitProgram is the program of the submit step that a module declares; nil when no
	// module declares one. [Result.SubmitProgramFor] renders it for a home.
	SubmitProgram *SubmitProgram
	// Fetch are the fetch commands of the modules, each module's in the order of its
	// manifest, the modules in compose order; nil when no module declares one.
	Fetch []string
	// ReadDeniedCommands are the read_denied_commands of the modules, each command once,
	// in compose order; nil when no module declares one.
	ReadDeniedCommands [][]string
	// GeneratedFolders are the folder names the modules add to the generated folders, each
	// module's in the order of its manifest, the modules in compose order; nil when no module
	// declares one.
	GeneratedFolders []string
	// ScopeChecks are the scope checks the modules of the base stack declare, by the
	// artifact type of a plan; nil when no module declares one. A module that a checkout
	// adds to the base declares none that counts, since the repository under work must
	// not supply the check of the plan that the base's workflow names.
	ScopeChecks map[string]ScopeCheck
	// Hooks are the workflow hooks of the checkout's qory.yaml, in its order, each
	// checked against the base stack; nil when it lists none. A build writes them into
	// hooks.json.
	Hooks []Hook
	// Cache is the folder git sources are fetched to, [Options.Cache] or
	// [source.CacheDir]; "" when neither is known.
	Cache string
	// Agent is the agent that the session of the home runs as, set by [Result.ForAgent];
	// "" for a home that a workflow starts in.
	Agent string
	// Home is the home that the tree is rendered for, as a session sees it; "" before a
	// build. [Result.Document] writes it into the documents of a plugin.
	Home string
	// roots are the module roots the compose opened, which [Result.Close] closes.
	roots []*os.Root
	// setBy is the module that set each settings leaf, keyed
	// settings/<runtime>/<file>/<dotted.key.path>, so a later fragment setting the same
	// path to another value names both modules.
	setBy map[string]string
}

// Options are the choices a caller makes for one compose.
type Options struct {
	// Update fetches every git source again, a tag and a commit id included, instead of
	// reading the pin or the cached resolution.
	Update bool
	// Pins are the commits the checkout was composed from last time, by source as the
	// last report recorded it: a tag stays on its commit, and a branch, which takes the
	// remote's commit, keeps its pin only when the remote cannot be reached.
	Pins map[string]string
	// Cache is the directory git sources are fetched to, "" for [source.CacheDir].
	Cache string
	// Timeout is the longest one git command may run, 0 for no limit.
	Timeout time.Duration
	// Memo is shared by every git source of one compose, the base stack's included, so one
	// URL at one ref lands on one commit; nil makes one for the modules of this call.
	Memo *source.Memo
	// Git, when set, fetches every git source through a run's stack proxy, see
	// [source.Git]; nil fetches with the person's git.
	Git *source.Git
	// Context, when set, stops every git command of the compose once it ends, see
	// [source.Options.Context]; nil stops none.
	Context context.Context
	// Env are the configuration's variables, written over what the modules export.
	Env map[string]string
	// Base is the base stack [LoadBase] resolved, recorded in the result and enforced on
	// the modules that are not its own; nil for a stack that extends none.
	Base *Base
	// Tiers is the tier map the agents' tiers resolve against, by tier, each entry whole
	// from one source; a tier absent from it has no map.
	Tiers map[string]stack.Tier
	// Copies reports whether the home holds copies of the files of the module at dir,
	// the module's absolute directory as written, see [Module.Copy]; nil for a home that
	// holds none. The compose opens such a module's directory before it reads the
	// manifest, see [Module.Root]. Close the result after the build with [Result.Close].
	Copies func(dir string) bool
	// Walled is set for the compose of a walled run, whose Copies copies every module. It
	// also sets [Result.Node] to /usr/local/bin/node, see [walledNode].
	Walled bool
	// Hidden is set for the compose of a run whose harness is hidden, whose Copies copies
	// every module as well, so the home contains no link.
	Hidden bool
	// Checkout is the root of the checkout the harness is composed for. The program of a
	// workflow hook is a file in the commit HooksAt of that checkout, and [Hook.Run] has
	// its path in git from it; "" takes the directory of the stack's document.
	Checkout string
	// HooksAt is the full id of the commit that the programs of the workflow hooks are
	// checked in: the commit that a run reads them from, which may be another than HEAD of
	// the checkout at the compose. "" is HEAD.
	HooksAt string
	// HooksChecked is set when an earlier compose of the run checked the programs of these
	// same hooks in the commit that the hooks read them from: this compose then runs no git
	// and takes each program by its path from the checkout's root.
	HooksChecked bool
	// StackAs, when set, is the stack as an error of the compose shows it in place of its
	// file, for a stack whose file is a copy that the person does not edit, such as the
	// workspace's harness in Qory Apiary.
	StackAs string
}

// beforeManifest and afterManifest, when a test sets them, run with each module's
// directory just before and just after the compose reads its manifest.
var beforeManifest, afterManifest func(dir string)

// beforeMerge, when a test sets it, runs with the path of each settings fragment just
// before the compose reads it to merge it.
var beforeMerge func(path string)

// Compose is [ComposeWith] and the default options.
func Compose(p *stack.Stack) (*Result, error) { return ComposeWith(p, Options{}) }

// ComposeWith reads every module, applies each one's exclude or only block and refuses a
// collision. The result
// contains one entry per kind and name, the settings merged per runtime and target file,
// the MCP servers by name, and the modules' instructions joined. A collision returns a
// [*CollisionError], which a caller matches with errors.As, and a git source that cannot
// be fetched a [*source.FetchError]. The package comment has the order of the rules and
// the merge semantics.
func ComposeWith(p *stack.Stack, opts Options) (_ *Result, err error) {
	cache := opts.Cache
	if cache == "" {
		cache, _ = source.CacheDir()
	}
	res := &Result{Stack: p, Base: opts.Base, Cache: cache, Settings: map[string]map[string]map[string]any{}, MCP: map[string]map[string]any{}, Env: map[string]string{}, Exported: map[string]string{}, setBy: map[string]string{}}
	defer func() {
		if err != nil {
			res.Close()
		}
	}()
	if opts.Memo == nil {
		opts.Memo = source.NewMemo()
	}
	// Every module's manifest is read before the first module's entries, so that the
	// roles the modules provide are set before an only follows a reference.
	opened := make([]openedModule, 0, len(p.Modules))
	dirs := map[string]string{}
	// declared is every entry, as <kind>/<name>, that the modules of the stack whose
	// workflows the compose checks compose, see [workflowsShipped].
	declared := map[string]bool{}
	// open resolves the module pl at ps and reads its manifest. who names the module in
	// a message.
	open := func(pl stack.Module, ps stack.Source) (openedModule, error) {
		who := "module " + accesskey.ShownName(pl.Name, false)
		if pl.Name == "" {
			who = "module at " + ps.Shown()
		}
		so := source.Options{Pin: opts.Pins[ps.String()], Update: opts.Update, Cache: opts.Cache, Timeout: opts.Timeout, Context: opts.Context, Memo: opts.Memo, Git: opts.Git}
		if opts.Git != nil && opts.Git.Named != nil {
			so.Name = opts.Git.Named.Module(pl.Name)
		}
		if pl.Base && opts.Base != nil && ps.Git != "" && ps.Git == p.Extends.Git && ps.Ref == p.Extends.Ref {
			// A base module in the base's own clone was fetched with the base this compose:
			// it has the base's pin, the memo puts it on the base's commit, and no update
			// fetches it again. One from another repository resolves as any module does.
			so.Pin, so.Update = opts.Base.Pin, false
		}
		src, err := source.Resolve(p.DirOf(pl), ps, so)
		if err != nil {
			// The directory of a module listed by name is that name.
			fix := exports.Fit("Check the source of " + who + ".")
			if pl.Name == "" {
				fix = "Check the source of a module in the stack.\n  The module is at " + ps.Shown() + "."
			}
			return openedModule{}, fmt.Errorf("%s\n  %w", fix, exports.HideError(err))
		}
		o := openedModule{pl: pl, ps: ps, src: src}
		if opts.Copies != nil {
			if abs, err := filepath.Abs(src.Dir); err == nil && opts.Copies(abs) {
				o.copied = true
				o.root, o.rootInfo, o.realDir = openRoot(res, src.Dir)
			}
		}
		if beforeManifest != nil {
			beforeManifest(src.Dir)
		}
		if o.root != nil {
			o.m, err = module.ReadManifestIn(o.root, src.Dir)
		} else {
			o.m, err = module.ReadManifest(src.Dir)
		}
		if err != nil {
			return openedModule{}, module.Prefixed(who, err)
		}
		if afterManifest != nil {
			afterManifest(src.Dir)
		}
		if pl.Name != "" && o.m.Name != pl.Name {
			return openedModule{}, exports.Refuse(fmt.Sprintf("Use one name for the module in %s and in its %s.", listedIn(p, pl), o.m.NameFile()),
				fmt.Sprintf("The module %s at %s has the name %s in its %s.", accesskey.ShownName(pl.Name, false), ps.Shown(), accesskey.ShownName(o.m.Name, false), o.m.NameFile()))
		}
		return o, nil
	}
	// add checks the module o against the modules before it, and appends it.
	add := func(o openedModule) error {
		if other, ok := dirs[o.m.Name]; ok {
			return exports.Refuse(fmt.Sprintf("Remove one of the two sources of module %s.", accesskey.ShownName(o.m.Name, false)),
				fmt.Sprintf("Module %s is composed from %s and from %s.", accesskey.ShownName(o.m.Name, false), other, o.ps.Shown()))
		}
		dirs[o.m.Name] = o.ps.Shown()
		if !o.pl.Base && opts.Base != nil {
			if err := checkProvides(o.m, opts.Base); err != nil {
				return err
			}
		}
		opened = append(opened, o)
		return nil
	}
	for _, pl := range p.Modules {
		o, err := open(pl, p.SourceOf(pl))
		if err != nil {
			return nil, err
		}
		if err := add(o); err != nil {
			return nil, err
		}
	}
	// The roles before the selection: a provided entry that the providing module's exclude
	// lists provides nothing, and a role that two modules provide keeps the name of the
	// layer below. The roles are set again once the selection is known.
	roles, groups, _ := setRoles(p, opened, excludedBy, true)
	res.Bind, res.Groups = flatRoles(roles), groups
	owners := map[string][]string{}
	paths := map[string]string{}
	fors := map[string]string{}
	refs := map[string][]string{}
	tiers := map[string]string{}
	// sites are, per entry, where its documents reference each entry, and an agent's
	// paths.
	sites := map[string]module.Entry{}
	servers := map[string]map[string]any{}
	exporters := map[string]string{}
	// checkers is the module that declares the push check of each type.
	checkers := map[string]string{}
	var instructions []string
	requires := map[string]map[string][]Need{}
	read := map[string]*module.Module{}
	checkoutExcludes := map[string]map[string][]string{}
	for _, o := range opened {
		pl, ps, src, root, rootInfo, realDir, copied, m := o.pl, o.ps, o.src, o.root, o.rootInfo, o.realDir, o.copied, o.m
		name := m.Name
		variant, err := selectVariant(m, pl, p.Target.Runtimes, name, listedIn(p, pl))
		if err != nil {
			return nil, exports.Prefixed("module "+accesskey.ShownName(name, false), err)
		}
		// A module read through a root reads every file's bytes through it, so a link on
		// the way to its directory that leads elsewhere since the root opened changes
		// nothing the home receives.
		readFile := os.ReadFile
		if root != nil {
			readFile = module.ReadThrough(root, src.Dir, realDir)
		}
		l, err := module.ReadWith(name, src.Dir, m, variant, readFile)
		if err != nil {
			return nil, err
		}
		read[name] = l
		rl := Module{Name: name, Description: m.Description, Dir: l.Dir, Source: ps.String(), Pin: src.Pin, Commit: src.Commit, Ref: ps.Ref, Previous: src.Previous, Warning: src.Warning, Dirty: src.Dirty, Variant: variant, Link: pl.Link, Base: pl.Base, BaseName: pl.BaseName, RetiredAPIVersion: m.RetiredAPIVersion, Egress: m.Egress, Unread: l.Unread, ListedIn: listedIn(p, pl), Copy: copied, Walled: copied && opts.Walled, Hidden: copied && opts.Hidden, Root: root, RealDir: realDir, DirInfo: rootInfo}
		requires[name] = needs(l, m.Requires, res.Bind, res.Groups)
		// The selection comes first, so that what the base allows and what the module
		// exports are checked on what the module contributes, not on what it ships.
		env, pulled, err := applySelection(l, pl, m.Env, requires[name], res)
		if err != nil {
			return nil, err
		}
		// The base's workflows are checked on what its modules ship, before a checkout's
		// exclude drops an entry that a module of the repository may ship instead.
		if pl.Base || opts.Base == nil {
			for _, e := range l.Entries {
				declared[e.Kind+"/"+e.Name] = true
			}
		}
		if err := applyCheckoutExclude(l, pl, res, opts.Base); err != nil {
			return nil, err
		}
		if !pl.CheckoutExclude.Empty() {
			checkoutExcludes[name] = pl.CheckoutExclude.Kinds
		}
		if !pl.Base && opts.Base != nil {
			if err := checkExtending(l, opts.Base, listedIn(p, pl)); err != nil {
				return nil, err
			}
		}
		if err := checkPluginServers(l, listedIn(p, pl)); err != nil {
			return nil, err
		}
		if err := exportEnv(res, exporters, name, env, opts.Env); err != nil {
			return nil, err
		}
		if err := addPushChecks(res, checkers, l.Dir, root, name, m.PushChecks); err != nil {
			return nil, err
		}
		if err := addSubmitProgram(res, l.Dir, root, name, m.SubmitProgram); err != nil {
			return nil, err
		}
		res.Fetch = append(res.Fetch, m.Fetch...)
		for _, command := range m.ReadDeniedCommands {
			if !slices.ContainsFunc(res.ReadDeniedCommands, func(c []string) bool { return slices.Equal(c, command) }) {
				res.ReadDeniedCommands = append(res.ReadDeniedCommands, command)
			}
		}
		res.GeneratedFolders = append(res.GeneratedFolders, m.GeneratedFolders...)
		// A module that a checkout adds declares no scope check that counts.
		if pl.Base || opts.Base == nil {
			if err := addScopeChecks(res, l.Dir, root, name, m.ScopeChecks); err != nil {
				return nil, err
			}
		}
		res.Modules = append(res.Modules, rl)
		for _, e := range l.Entries {
			key := e.Kind + "/" + e.Name
			owners[key] = append(owners[key], name)
			paths[key+"@"+name] = e.Path
			if by, ok := pulled[key]; ok {
				fors[key+"@"+name] = by
			}
			refs[key+"@"+name] = e.References
			tiers[key+"@"+name] = e.Tier
			sites[key+"@"+name] = e
			if e.Kind == "mcp" {
				servers[key+"@"+name] = l.MCP[e.Name]
			}
		}
		for runtime, files := range l.Settings {
			if res.Settings[runtime] == nil {
				res.Settings[runtime] = map[string]map[string]any{}
			}
			for file, path := range files {
				if rawFiles[runtime+"/"+file] {
					data, err := readFile(path)
					if err != nil {
						return nil, exports.HideError(err)
					}
					if res.RawFragments == nil {
						res.RawFragments = map[string]map[string][][]byte{}
					}
					if res.RawFragments[runtime] == nil {
						res.RawFragments[runtime] = map[string][][]byte{}
					}
					res.RawFragments[runtime][file] = append(res.RawFragments[runtime][file], data)
				}
				if res.Settings[runtime][file] == nil {
					res.Settings[runtime][file] = map[string]any{}
				}
				if beforeMerge != nil {
					beforeMerge(path)
				}
				if err := mergeFile(res, runtime, file, path, name, opts.Env, readFile, !pl.Base && opts.Base != nil); err != nil {
					return nil, module.Prefixed("module "+shown(name), err)
				}
			}
		}
		if l.Hooks != nil {
			if err := mergePlugin(res, name, map[string]any{"hooks": l.Hooks}, !pl.Base && opts.Base != nil); err != nil {
				return nil, module.Prefixed("module "+shown(name), err)
			}
		}
		if l.Instructions != "" {
			data, err := readFile(l.Instructions)
			if err != nil {
				return nil, exports.HideError(err)
			}
			instructions = append(instructions, strings.TrimRight(string(data), "\n"))
		}
	}
	if err := collisions(owners, res.Modules, opts.Base, checkoutExcludes, p); err != nil {
		return nil, err
	}
	if err := exportsAgainstSettings(res, exporters, opts.Env); err != nil {
		return nil, err
	}
	for key, ls := range owners {
		kind, name, _ := strings.Cut(key, "/")
		res.Entries = append(res.Entries, Entry{Kind: kind, Name: name, Module: ls[0], Path: paths[key+"@"+ls[0]], For: fors[key+"@"+ls[0]], References: refs[key+"@"+ls[0]], Tier: tiers[key+"@"+ls[0]], Front: sites[key+"@"+ls[0]].Front, In: sites[key+"@"+ls[0]].In, Paths: sites[key+"@"+ls[0]].Paths, Note: sites[key+"@"+ls[0]].Note, PluginRoot: sites[key+"@"+ls[0]].PluginRoot})
		if tier := tiers[key+"@"+ls[0]]; tier != "" {
			if t, ok := opts.Tiers[tier]; ok {
				if res.Tiers == nil {
					res.Tiers = map[string]stack.Tier{}
				}
				res.Tiers[tier] = t
			}
		}
		if kind == "mcp" {
			res.MCP[name] = servers[key+"@"+ls[0]]
		}
	}
	sort.Slice(res.Entries, func(i, j int) bool {
		if res.Entries[i].Kind != res.Entries[j].Kind {
			return res.Entries[i].Kind < res.Entries[j].Kind
		}
		return res.Entries[i].Name < res.Entries[j].Name
	})
	if err := allowPlugins(res, opened, opts.Base); err != nil {
		return nil, err
	}
	// The roles again, now that the selection is known: a provided entry that a block
	// left out provides nothing.
	composed := map[string]bool{}
	for _, e := range res.Entries {
		composed[e.Kind+"/"+e.Name] = true
	}
	leftOut := func(_ openedModule, kind, name string) bool {
		return !composed[kind+"/"+name] && excludeOf(res, kind, name) != nil
	}
	res.Roles, res.Groups, err = setRoles(p, opened, leftOut, false)
	if err != nil {
		return nil, err
	}
	res.Bind = flatRoles(res.Roles)
	for _, o := range opened {
		requires[o.m.Name] = needs(read[o.m.Name], o.m.Requires, res.Bind, res.Groups)
	}
	dropped := droppedProviders(opened, leftOut)
	started, replaced := workflowRoles(res, dropped, opts.Base, opts.StackAs)
	if err := checkResolved(res, requires, dropped, started, replaced); err != nil {
		return nil, err
	}
	if err := workflowsShipped(p, declared, opts.Base, opts.StackAs); err != nil {
		return nil, err
	}
	if err := checkPlans(res, p, opts.Base, opts.StackAs); err != nil {
		return nil, err
	}
	if err := checkReviewGroups(res, p, opts.Base, opts.StackAs); err != nil {
		return nil, err
	}
	if err := checkReviewers(res, p, dropped, opts.Base, opts.StackAs); err != nil {
		return nil, err
	}
	if err := checkHooks(res, p, opts); err != nil {
		return nil, err
	}
	if err := checkContracts(res, opened); err != nil {
		return nil, err
	}
	if err := checkNotes(res); err != nil {
		return nil, err
	}
	if len(instructions) > 0 {
		res.Instructions = strings.Join(instructions, "\n\n") + "\n"
	}
	for name, value := range opts.Env {
		res.Env[name] = value
	}
	if usesNode(res) {
		if res.Node, err = nodePath(opts.Walled); err != nil {
			return nil, err
		}
	}
	sort.Slice(res.PushChecks, func(i, j int) bool { return res.PushChecks[i].Type < res.PushChecks[j].Type })
	return res, nil
}

// PushCheck is one check the composed harness declares for the files of an artifact
// type.
type PushCheck struct {
	// Type is the artifact type the check is for.
	Type string `json:"type"`
	// Module is the module that declares the check.
	Module string `json:"module"`
	// Command is the program and its arguments. The program is
	// $QORY_HARNESS_HOME/modules/<module>/<path>, before substitution.
	Command []string `json:"command"`
	// Reads are the other artifact types the check reads; nil for none.
	Reads []string `json:"reads,omitempty"`
}

// verdictType is the artifact type of a run's verdict, which qory run verdict sends to
// a path of the run API that push checks do not check.
const verdictType = "verdict"

// addPushChecks adds the push checks of the module name at dir to the result. A check
// for [verdictType] fails the compose, and so does a type that another module already
// declares a check for, a program that is not a file in the module, read through root
// when it is not nil, and one in an entry the module's exclude or only leaves out, since
// the home can leave out such an entry.
func addPushChecks(res *Result, checkers map[string]string, dir string, root *os.Root, name string, checks []module.PushCheck) error {
	if len(checks) == 0 {
		return nil
	}
	if root == nil {
		opened, err := os.OpenRoot(dir)
		if err != nil {
			return exports.HideError(err)
		}
		defer opened.Close()
		root = opened
	}
	for _, c := range checks {
		if c.Type == verdictType {
			return exports.Errorf("Remove the push check for %s from module %s.\n  qory run verdict sends a verdict, and push checks do not cover it.", verdictType, shown(name))
		}
		if other, ok := checkers[c.Type]; ok {
			return duplicatePushCheck(c.Type, other, name)
		}
		checkers[c.Type] = name
		program := c.Command[0]
		shownProgram := exports.Value(filepath.ToSlash(program), false)
		info, err := root.Stat(program)
		if err != nil {
			return exports.Errorf("Add the program of the push check to its module, or change its path.\n  Module %s has no file at %s, the program of the push check for %s.", shown(name), shownProgram, c.Type)
		}
		if !info.Mode().IsRegular() {
			return exports.Errorf("Set the program of the push check to a file in its module.\n  %s of module %s is not a file, and it is the program of the push check for %s.", shownProgram, shown(name), c.Type)
		}
		if e, ok := excludedProgram(res, dir, name, program); ok {
			return exports.Errorf("Keep the program of the push check in its module, or move it out of the left-out entry.\n  The program %s of the push check for %s is in %s/%s, and an exclude or only of module %s leaves %s/%s out.",
				shownProgram, c.Type, e.Kind, shown(e.Name), shown(name), e.Kind, shown(e.Name))
		}
		command := append([]string{"$QORY_HARNESS_HOME/modules/" + name + "/" + filepath.ToSlash(program)}, c.Command[1:]...)
		res.PushChecks = append(res.PushChecks, PushCheck{Type: c.Type, Module: name, Command: command, Reads: c.Reads})
	}
	return nil
}

// SubmitProgram is the program of the submit step that the composed harness declares.
type SubmitProgram struct {
	// Module is the module that declares the program.
	Module string `json:"module"`
	// Command is the program and its arguments. The program is
	// $QORY_HARNESS_HOME/modules/<module>/<path>, before substitution.
	Command []string `json:"command"`
}

// addSubmitProgram sets the submit program of the module name at dir in the result. A
// second module that declares one fails the compose, and so does a program that is not a
// file in the module, read through root when it is not nil, and one in an entry the
// module's exclude or only leaves out.
func addSubmitProgram(res *Result, dir string, root *os.Root, name string, program *module.SubmitProgram) error {
	if program == nil {
		return nil
	}
	if res.SubmitProgram != nil {
		return exports.Errorf("Remove submit_program from module %s or module %s.\n  A composed harness has one submit program, and both modules declare one.", shown(res.SubmitProgram.Module), shown(name))
	}
	if root == nil {
		opened, err := os.OpenRoot(dir)
		if err != nil {
			return exports.HideError(err)
		}
		defer opened.Close()
		root = opened
	}
	path := program.Command[0]
	shownProgram := exports.Value(filepath.ToSlash(path), false)
	info, err := root.Stat(path)
	if err != nil {
		return exports.Errorf("Add %s to module %s, or change its submit_program.\n  Module %s has no file at %s.", shownProgram, shown(name), shown(name), shownProgram)
	}
	if !info.Mode().IsRegular() {
		return exports.Errorf("Set the submit_program of module %s to a program file.\n  %s is not a file.", shown(name), shownProgram)
	}
	if e, ok := excludedProgram(res, dir, name, path); ok {
		return exports.Errorf("%s\n  The submit_program of module %s is in %s/%s, and an exclude or only of module %s leaves %s/%s out.",
			altFix(fmt.Sprintf("Keep %s/%s in module %s", e.Kind, shown(e.Name), shown(name)), "move "+shownProgram+" out of it"), shown(name), e.Kind, shown(e.Name), shown(name), e.Kind, shown(e.Name))
	}
	command := append([]string{"$QORY_HARNESS_HOME/modules/" + name + "/" + filepath.ToSlash(path)}, program.Command[1:]...)
	res.SubmitProgram = &SubmitProgram{Module: name, Command: command}
	return nil
}

// SubmitProgramFor is a copy of the submit program rendered for a home, with every
// $QORY_HARNESS_HOME in the command replaced the way [Result.PushChecksFor] replaces it;
// nil when no module declares one.
func (r *Result) SubmitProgramFor(home string) *SubmitProgram {
	if r.SubmitProgram == nil {
		return nil
	}
	command := make([]string, len(r.SubmitProgram.Command))
	for i, word := range r.SubmitProgram.Command {
		command[i] = ForHome(word, home).(string)
	}
	return &SubmitProgram{Module: r.SubmitProgram.Module, Command: command}
}

// duplicatePushCheck is the refusal for a type that the modules first and second both
// declare a push check for, shaped as [duplicateScopeCheck] is: the fix has the type and
// the modules when it has at most [exports.LineMax] characters, and otherwise has none of
// them, and the second line has them.
func duplicatePushCheck(typ, first, second string) error {
	if fix := fmt.Sprintf("Remove the push check for %s from module %s or module %s.", typ, shown(first), shown(second)); fits(fix) {
		return exports.Errorf("%s\n  A type has one push check, and both modules declare one.", fix)
	}
	return exports.Errorf("Remove the push check for the type from one of the two modules.\n  Modules %s and %s both declare one for %s, and a type has one push check.", shown(first), shown(second), typ)
}

// excludedProgram is the entry that the exclude or only of module name at dir leaves out
// and that holds the program, a path inside the module, so the home can leave the program
// out.
func excludedProgram(res *Result, dir, name, program string) (Exclude, bool) {
	for _, e := range res.Excludes {
		if e.Module != name || e.Path == "" {
			continue
		}
		entry, err := filepath.Rel(dir, e.Path)
		if err != nil || entry != program && !strings.HasPrefix(program, entry+string(filepath.Separator)) {
			continue
		}
		return e, true
	}
	return Exclude{}, false
}

// ScopeCheck is the scope check the composed harness declares for the plan of one
// artifact type: one command, written to take --base <start commit> and --artifacts
// <folder> as its last arguments, and --inputs <inputs.json> before --base, and to exit 0 when
// the plan holds.
type ScopeCheck struct {
	// Module is the module of the base stack that declares the check.
	Module string `json:"module"`
	// Command is the program and its arguments, as the manifest has them. The program is
	// $QORY_HARNESS_HOME/modules/<module>/<path>, before substitution.
	Command []string `json:"command"`
}

// addScopeChecks adds the scope checks of the module name at dir to the result. A type
// that another module already declares a scope check for fails the compose, and so does
// a program that is not a file in the module, read through root when it is not nil, and
// one in an entry the module's exclude or only leaves out, since the home can leave out
// such an entry.
func addScopeChecks(res *Result, dir string, root *os.Root, name string, checks map[string][]string) error {
	if len(checks) == 0 {
		return nil
	}
	if root == nil {
		opened, err := os.OpenRoot(dir)
		if err != nil {
			return exports.HideError(err)
		}
		defer opened.Close()
		root = opened
	}
	for _, typ := range slices.Sorted(maps.Keys(checks)) {
		if other, ok := res.ScopeChecks[typ]; ok {
			return duplicateScopeCheck(typ, other.Module, name)
		}
		c := checks[typ]
		program := c[0]
		shownProgram := exports.Value(filepath.ToSlash(program), false)
		info, err := root.Stat(program)
		if err != nil {
			return exports.Errorf("Add the program of the scope check to its module, or change its path.\n  Module %s has no file at %s, the program of the scope check for %s.", shown(name), shownProgram, typ)
		}
		if !info.Mode().IsRegular() {
			return exports.Errorf("Set the program of the scope check to a file in its module.\n  %s of module %s is not a file, and it is the program of the scope check for %s.", shownProgram, shown(name), typ)
		}
		if e, ok := excludedProgram(res, dir, name, program); ok {
			return exports.Errorf("Keep the program of the scope check in its module, or move it out of the left-out entry.\n  The program %s of the scope check for %s is in %s/%s, and an exclude or only of module %s leaves %s/%s out.",
				shownProgram, typ, e.Kind, shown(e.Name), shown(name), e.Kind, shown(e.Name))
		}
		if res.ScopeChecks == nil {
			res.ScopeChecks = map[string]ScopeCheck{}
		}
		res.ScopeChecks[typ] = ScopeCheck{Module: name, Command: append([]string{"$QORY_HARNESS_HOME/modules/" + name + "/" + filepath.ToSlash(program)}, c[1:]...)}
	}
	return nil
}

// duplicateScopeCheck is the refusal for a type that the modules first and second both
// declare a scope check for. The fix line names the type and the modules when it fits in
// 98 characters. Otherwise the fix line is the same without the values, and the second
// line has them, so no length of a name or a type moves the fix past 98 characters.
func duplicateScopeCheck(typ, first, second string) error {
	if fix := fmt.Sprintf("Remove the scope check for %s from module %s or %s.", typ, shown(first), shown(second)); fits(fix) {
		return exports.Errorf("%s\n  A type has one scope check, and both modules declare one.", fix)
	}
	return exports.Errorf("Remove the scope check for the type from one of the two modules.\n  Modules %s and %s both declare one for %s, and a type has one scope check.", shown(first), shown(second), typ)
}

// checkPlans refuses a workflow of the stack whose plan type no module of the base stack
// declares a scope check for, for the first such workflow in sorted order, so no plan
// goes unchecked. The refusal is one line when it fits in 98 characters, and the
// alternative moves to a second line otherwise, as [altFix] does. The check is the compose's, since the stack alone does not
// know its modules.
func checkPlans(res *Result, p *stack.Stack, base *Base, as string) error {
	for _, name := range slices.Sorted(maps.Keys(p.Workflows)) {
		plan := p.Workflows[name].Plan
		if plan == "" {
			continue
		}
		if _, ok := res.ScopeChecks[plan]; !ok {
			return exports.Errorf("%s\n  No module of the stack declares a scope check for %s.\n  workflows.%s is in %s.", altFix(fmt.Sprintf("Add a scope check for %s to a module's scope_checks", plan), fmt.Sprintf("remove `plan: %s` from %s in the stack", plan, name)), plan, name, stackFile(p, base, as))
		}
	}
	return nil
}

// checkReviewGroups refuses a workflow of the stack whose review_group is no group role
// of the composed harness, or is one with no member, for the first such workflow in sorted
// order. The group is the key agents/<review_group> of [Result.Groups], which has the
// key for each group role a module declares, nil for one with no member. The check is
// the compose's, since the stack alone does not know its modules.
func checkReviewGroups(res *Result, p *stack.Stack, base *Base, as string) error {
	for _, name := range slices.Sorted(maps.Keys(p.Workflows)) {
		group := p.Workflows[name].ReviewGroup
		if group == "" {
			continue
		}
		members, ok := res.Groups["agents/"+group]
		switch {
		case !ok:
			return exports.Errorf("Change review_group of %s to a group role.\n  No module of the stack declares the group role %s.\n  workflows.%s is in %s.", name, shownKey("agents/"+group), name, stackFile(p, base, as))
		case len(members) == 0:
			return exports.Errorf("%s\n  The group role %s has no member.\n  workflows.%s is in %s.", altFix("Fill "+shownKey("agents/"+group), fmt.Sprintf("change review_group of %s", name)), shownKey("agents/"+group), name, stackFile(p, base, as))
		}
	}
	return nil
}

// ReviewersOf is the agents that the reviewers of the workflow name, in the stack, lead to,
// in their order, each once: a role is the agent that fills it. Nil when the workflow has no
// reviewers, also when it has a review_group.
func (r *Result) ReviewersOf(name string) []string {
	var agents []string
	for _, reviewer := range r.Stack.Workflows[name].Reviewers {
		if _, agent := r.Resolve("agents", reviewer); !slices.Contains(agents, agent) {
			agents = append(agents, agent)
		}
	}
	return agents
}

// checkReviewers refuses a workflow of the stack whose reviewers have a name that is no
// agent of the composed harness, see [Result.ReviewersOf], for the first such name of the
// first such workflow in sorted order. The fix is in the checkout's exclude when that left
// out the agent, or one that a module provides the role with, as dropped has them. The check
// is the compose's, since the stack alone does not know its modules.
func checkReviewers(res *Result, p *stack.Stack, dropped map[string][]Role, base *Base, as string) error {
	for _, name := range slices.Sorted(maps.Keys(p.Workflows)) {
		for _, reviewer := range p.Workflows[name].Reviewers {
			_, agent := res.Resolve("agents", reviewer)
			if slices.ContainsFunc(res.Entries, func(e Entry) bool { return e.Kind == "agents" && e.Name == agent }) {
				continue
			}
			in := fmt.Sprintf("workflows.%s is in %s.", name, stackFile(p, base, as))
			agents := []string{agent}
			for _, r := range dropped["agents/"+reviewer] {
				agents = append(agents, r.Name)
			}
			for _, a := range agents {
				if x := excludeOf(res, "agents", a); x != nil && x.Listed != "" {
					role := ""
					if a != reviewer {
						role = ", by the role " + shown(reviewer)
					}
					return exports.Errorf("%s\n  The reviewers of the workflow %s have it%s.\n  %s", altFix(fmt.Sprintf("Take %s out of exclude in %s", shownKey("agents/"+a), p.ConfigFile()), "add a module that ships it"), name, role, in)
				}
			}
			return exports.Errorf("Change reviewers of %s to agents.\n  %s is no agent of the harness, and no role that one agent fills.\n  %s", name, shownKey("agents/"+reviewer), in)
		}
	}
	return nil
}

// stackFile is the file that defines the stack as a refusal prints it: the qory-stack.yaml
// of the base stack a checkout extends, with the base's name and pin, the name the caller
// gives a stack it did not read from a file, or the file of the stack.
func stackFile(p *stack.Stack, base *Base, as string) string {
	switch {
	case base != nil:
		return "the " + stack.FileName + " of the base stack " + base.String()
	case as != "":
		return as
	case p.File != "":
		return filepath.Base(p.File)
	}
	return "the stack"
}

// PushChecksFor is a copy of the push checks rendered for a home, with every
// $QORY_HARNESS_HOME in a command replaced the way [Result.SettingsFor] replaces it; nil
// when there is none.
func (r *Result) PushChecksFor(home string) []PushCheck {
	if len(r.PushChecks) == 0 {
		return nil
	}
	out := make([]PushCheck, len(r.PushChecks))
	for i, c := range r.PushChecks {
		command := make([]string, len(c.Command))
		for j, word := range c.Command {
			command[j] = ForHome(word, home).(string)
		}
		out[i] = PushCheck{Type: c.Type, Module: c.Module, Command: command, Reads: slices.Clone(c.Reads)}
	}
	return out
}

// ScopeChecksFor is a copy of the scope checks rendered for a home, with every
// $QORY_HARNESS_HOME in a command replaced the way [Result.PushChecksFor] replaces it; nil
// when there is none.
func (r *Result) ScopeChecksFor(home string) map[string]ScopeCheck {
	if len(r.ScopeChecks) == 0 {
		return nil
	}
	out := make(map[string]ScopeCheck, len(r.ScopeChecks))
	for typ, c := range r.ScopeChecks {
		command := make([]string, len(c.Command))
		for i, word := range c.Command {
			command[i] = ForHome(word, home).(string)
		}
		out[typ] = ScopeCheck{Module: c.Module, Command: command}
	}
	return out
}

// workflowsShipped checks that each workflow of p is a skill or command that composed
// contains, under either name of [stack.WorkflowEntries], the entries of the modules of
// the stack that lists the workflows, after their exclude or only blocks: base's modules
// for a stack that extends base, and p's modules for one that extends none. A module that
// a checkout adds to a base does not count, since the base lists the workflows. Each
// workflow without one is a line of the error, in sorted order, which shows a stack that
// extends none as as, when set, and otherwise by its file.
func workflowsShipped(p *stack.Stack, composed map[string]bool, base *Base, as string) error {
	var lines []string
	for _, name := range slices.Sorted(maps.Keys(p.Workflows)) {
		if slices.ContainsFunc(stack.WorkflowEntries(name), func(entry string) bool {
			return composed["skills/"+entry] || composed["commands/"+entry]
		}) {
			continue
		}
		w, prefixed := shown(name), shown(stack.WorkflowEntry(name))
		if base != nil {
			fix := fmt.Sprintf("Add skill or command %s to a module of %s, or remove workflow %s.", prefixed, base.String(), w)
			if !fits(fix) {
				// The cause lines name the base stack.
				fix = fmt.Sprintf("Add skill or command %s to a module, or remove workflow %s.", prefixed, w)
			}
			lines = append(lines, fmt.Sprintf("%s\n  The base stack %s declares the workflow %s in its %s.\n  No module of %s ships a skill or command %s or %s.", fix, base.String(), w, stack.FileName, base.String(), prefixed, w))
			continue
		}
		in := "the stack"
		switch {
		case as != "":
			in = as
		case p.File != "":
			in += " in " + filepath.Base(p.File)
		}
		fix := fmt.Sprintf("Add skill or command %s to a module of %s, or remove workflow %s.", prefixed, in, w)
		if !fits(fix) {
			// The cause lines name the stack.
			fix = fmt.Sprintf("Add skill or command %s to a module, or remove workflow %s.", prefixed, w)
		}
		lines = append(lines, fmt.Sprintf("%s\n  %s declares the workflow %s.\n  No module of %s ships a skill or command %s or %s.", fix, upperFirst(in), w, in, prefixed, w))
	}
	if len(lines) == 0 {
		return nil
	}
	return errors.New(exports.Fit(strings.Join(lines, "\n")))
}

// exportEnv adds a module's exported variables to the result, a path inside the module
// as $QORY_HARNESS_HOME/modules/<module>/<path>, the path left out for ".", and an
// absolute path as it is, never joined to the module's folder. Two modules
// exporting one name with different values is an error, since neither is the one to
// keep, unless the configuration's env, decided, names it. The same value twice is fine.
func exportEnv(res *Result, exporters map[string]string, module string, env, decided map[string]string) error {
	names := make([]string, 0, len(env))
	for name := range env {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		value := env[name]
		if !filepath.IsAbs(value) {
			value = "$QORY_HARNESS_HOME/modules/" + module
			if env[name] != "." {
				value += "/" + filepath.ToSlash(env[name])
			}
		}
		if _, settled := decided[name]; settled {
			continue
		}
		if other, ok := exporters[name]; ok && res.Env[name] != value {
			return exports.Refuse(fmt.Sprintf("Set env %s in %s to decide its value.", shown(name), res.Stack.ConfigFile()),
				fmt.Sprintf("Modules %s and %s export %s with different values.", shown(other), shown(module), shown(name)))
		}
		exporters[name] = module
		res.Env[name] = value
		res.Exported[name] = module
	}
	return nil
}

// EnvFor is a copy of the exported variables rendered for a home, with every
// $QORY_HARNESS_HOME replaced the way [Result.SettingsFor] replaces it. It is empty, not
// nil, when nothing is exported.
func (r *Result) EnvFor(home string) map[string]string {
	out := map[string]string{}
	for name, value := range r.Env {
		out[name] = ForHome(value, home).(string)
	}
	return out
}

// Var is one variable the harness sets when a runtime's program starts, beside the
// variables of the runtime's launch template and QORY_HARNESS_HOME.
type Var struct {
	// Name is the variable's name.
	Name string
	// Value is the value with every $QORY_HARNESS_HOME as written, before substitution.
	Value string
	// From is where the value comes from: "module <name>" for a variable the module's
	// manifest exports, "module <name>, settings/<runtime>/<file>" for one a settings
	// fragment of the module sets, and "configuration" for the configuration's env.
	// Every one of them is a default, a value an author wrote: a module's export too.
	From string
}

// LaunchEnv is the variables the harness sets when the runtime's program starts, sorted
// by name. They layer the way the environment always has: the variables the runtime's
// settings fragments set under the key path in file, then what the modules export over
// them, then the configuration's env over both. A runtime whose settings have no place for
// variables passes file as "". Every variable is a default, a module's export included:
// only the runtime's own launch template and QORY_HARNESS_HOME are fixed, and neither is
// one of them. A fragment's value that is not a string, a number or a boolean is an
// error, since a variable holds text.
func (r *Result) LaunchEnv(runtime, file string, path ...string) ([]Var, error) {
	vars := map[string]Var{}
	if file != "" {
		prefix := "settings/" + runtime + "/" + file
		key := strings.Join(path, ".")
		var at any = r.Settings[runtime][file]
		for _, k := range path {
			m, _ := at.(map[string]any)
			at = m[k]
		}
		env, _ := at.(map[string]any)
		for _, name := range sortedKeys(env) {
			if name == "QORY_HARNESS_HOME" {
				continue
			}
			value, ok := envValue(env[name])
			if !ok {
				return nil, exports.Refuse(fmt.Sprintf("Set %s.%s to a string, a number, or a boolean.", key, shown(name)),
					"A variable's value is text.",
					fmt.Sprintf("%s.%s is in %s.", key, shown(name), exports.HidePath(prefix)))
			}
			vars[name] = Var{Name: name, Value: value, From: "module " + r.setBy[prefix+"/"+key+"."+name] + ", " + prefix}
		}
	}
	for name, value := range r.Env {
		v := Var{Name: name, Value: value, From: "configuration"}
		if module, ok := r.Exported[name]; ok {
			v.From = "module " + module
		}
		vars[name] = v
	}
	out := make([]Var, 0, len(vars))
	for _, name := range sortedKeys(vars) {
		out = append(out, vars[name])
	}
	return out, nil
}

// envValue is a settings value as a variable's text: a string as it is, a number and a
// boolean as they print. It is false for any other value.
func envValue(v any) (string, bool) {
	switch v := v.(type) {
	case string:
		return v, true
	case bool:
		return strconv.FormatBool(v), true
	case float64:
		return strconv.FormatFloat(v, 'f', -1, 64), true
	case int64:
		return strconv.FormatInt(v, 10), true
	}
	return "", false
}

// selectVariant picks the one variant of a module that serves every targeted runtime.
//
// A variant exists so that a module can ship different material to different runtimes,
// and a target that lists several runtimes can therefore select two different things of a
// module at once. The composed tree contains one copy of each entry, so there is nothing
// to render in that case: the compose refuses and lists both runtimes, the way it refuses
// a collision. A module with no variants, or one whose variants resolve the same way for
// every targeted runtime, composes for all of them.
func selectVariant(m *module.Manifest, pl stack.Module, runtimes stack.Runtimes, name, declared string) (string, error) {
	first, err := module.SelectVariant(m, pl.Variant, runtimes.First(), declared)
	if err != nil {
		return "", err
	}
	for _, r := range runtimes[1:] {
		v, err := module.SelectVariant(m, pl.Variant, r, declared)
		if err != nil {
			return "", err
		}
		if v != first {
			return "", exports.Refuse(altFix(fmt.Sprintf("Select one variant of module %s for both runtimes", shown(name)), "compose one runtime at a time"),
				fmt.Sprintf("Module %s reads from %s for %s and from %s for %s.", shown(name), variantName(first), shown(runtimes.First()), variantName(v), shown(r)))
		}
	}
	return first, nil
}

// variantName names a variant in a message, including the empty one.
func variantName(v string) string {
	if v == "" {
		return "the module root"
	}
	return "variant " + shown(v)
}

// shown is a name a person wrote as a compose refusal prints it, as
// [accesskey.ShownName] prints it unquoted.
func shown(name string) string { return accesskey.ShownName(name, false) }

// described is an entry as a refusal prints it, as [module.Describe] prints it with the
// name as [accesskey.ShownName] prints it.
func described(kind, name string) string { return module.Describe(shown(kind), shown(name)) }

// upperFirst is s with its first letter in upper case, for a line that starts with a
// phrase such as "the stack in qory.yaml".
func upperFirst(s string) string {
	if s == "" || !unicode.IsLower(rune(s[0])) {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

// Need is one thing a composed entry needs beside it: an entry its manifest's requires
// lists, or one its documents reference.
type Need struct {
	// Key is the entry needed, as <kind>/<name>, a role resolved to the entry the stack
	// binds it to.
	Key string
	// Role is the reference as written when it selected a bound role, "" otherwise.
	Role string
	// Reference marks a need a document's reference made, as against the manifest's
	// requires.
	Reference bool
}

// needs joins, per entry of the module, what the manifest's requires names and what the
// entry's documents reference, a reference to a bound role resolved to the entry it is
// bound to, and a reference to a group role to each of its members. Each key comes once
// per entry, the manifest's first, then the references in their sorted order.
func needs(l *module.Module, requires map[string][]string, bind map[string]string, groups map[string][]string) map[string][]Need {
	out := map[string][]Need{}
	for key, list := range requires {
		for _, need := range list {
			out[key] = append(out[key], Need{Key: need})
		}
	}
	for _, e := range l.Entries {
		key := e.Kind + "/" + e.Name
		for _, ref := range e.References {
			kind, _, _ := strings.Cut(ref, "/")
			list := []Need{{Key: ref, Reference: true}}
			if to, ok := bind[ref]; ok {
				list = []Need{{Key: kind + "/" + to, Role: ref, Reference: true}}
			} else if members, ok := groups[ref]; ok {
				// A group with no member needs nothing here; [checkResolved] refuses a
				// reference to it.
				list = nil
				for _, m := range members {
					list = append(list, Need{Key: kind + "/" + m, Role: ref, Reference: true})
				}
			}
			for _, need := range list {
				dup := false
				for _, have := range out[key] {
					if have.Key == need.Key {
						dup = true
						break
					}
				}
				if !dup {
					out[key] = append(out[key], need)
				}
			}
		}
	}
	return out
}

// UnresolvedError is the compose refusing what does not resolve against the composed
// entries: a workflow that starts an agent role nothing fills, a binding to an entry that
// is not composed, a role bound while an entry of its name is composed, a requirement or
// a reference that nothing composed meets. Every failure comes at once, one line each,
// the workflows first, then the bindings, then the entries in their sorted order, so one
// compose lists every site there is to fix. A workflow's failure is a fix line and an
// indented cause line.
type UnresolvedError struct {
	// Lines are the failures, one per line, in the order they print.
	Lines []string
}

func (e *UnresolvedError) Error() string { return exports.Fit(strings.Join(e.Lines, "\n")) }

// checkResolved returns an error for a compose in which a role, a requirement or a
// reference does not resolve. started are the failures of [workflowRoles], which come
// first, and replaced the pairs of an entry and a reference they stand for, for which
// checkResolved adds no line. requires contains each module's needs by module name, keyed
// <kind>/<name>. A needed entry may come from any module, since a name is composed once;
// an entry that was left out has no needs to meet. A role is checked once, with the layer
// that set it, and a reference through it adds no line: the role is what there is to fix.
// The message says why an entry is missing: a module's exclude left it out, a module
// provides the role with an entry a block left out (dropped, keyed by role), or no
// module ships it, and for a reference that no role of that name is set either.
func checkResolved(res *Result, requires map[string]map[string][]Need, dropped map[string][]Role, started []string, replaced map[string]bool) error {
	composed := map[string]bool{}
	for _, e := range res.Entries {
		composed[e.Kind+"/"+e.Name] = true
	}
	leftOut := func(kind, name string) string {
		x := excludeOf(res, kind, name)
		if x == nil {
			return ""
		}
		return x.Module
	}
	lines := slices.Clone(started)
	named := map[string]bool{}
	for _, r := range res.Roles {
		if r.Replaced {
			continue
		}
		role, to := r.Role, r.Name
		kind, name, _ := strings.Cut(role, "/")
		if composed[role] && !named[role] {
			// A group's members share the role's name, which is checked once.
			named[role] = true
			for _, e := range res.Entries {
				if e.Kind != kind || e.Name != name {
					continue
				}
				if r.Module != "" {
					lines = append(lines, fmt.Sprintf("Rename role provides.%s in module %s.\n  Module %s ships %s, and a role's name is no entry's.", bindKey(role), checkoutName(res, r.Module), checkoutName(res, e.Module), described(kind, name)))
					continue
				}
				lines = append(lines, fmt.Sprintf("Rename role %s in bind, or rename %s in module %s.\n  The bind defines role %s, and module %s ships %s: a role and an entry cannot share a name.", bindKey(role), described(kind, name), checkoutName(res, e.Module), bindKey(role), checkoutName(res, e.Module), described(kind, name)))
			}
		}
		if composed[kind+"/"+to] {
			continue
		}
		if by := leftOut(kind, to); r.Group && (by == "" || r.Module != "") {
			if fixedLists(res, r) > 0 {
				// The reader edits no list of the base stack: a module of qory.yaml that
				// ships the agent fills the member.
				fix := fmt.Sprintf("Ask the base stack's maintainer to ship %s.", described(kind, to))
				if baseAllowsAgents(res) {
					fix = fmt.Sprintf("Ship %s in a module of %s, or ask the base stack's maintainer to ship it.", described(kind, to), docFile(res.Stack))
					if !fits(fix) {
						// The cause line names the agent.
						fix = fmt.Sprintf("Ship the agent in a module of %s, or ask the base stack's maintainer to ship it.", docFile(res.Stack))
					}
				}
				lists := listsOf(res, r)
				these := "this list adds it:"
				if len(lists) > 1 {
					these = "these lists add it:"
				}
				lines = append(lines, fmt.Sprintf("%s\n  No module ships %s, and %s%s", fix, described(kind, to), these, itemLines(lists)))
				continue
			}
			// Each list that adds the member is in the fix, so that following it removes
			// the member.
			lead := "Ship " + described(kind, to) + ", or "
			remove, items, many := addedBy(lead, listsOf(res, r))
			cause := fmt.Sprintf("No module ships %s.", described(kind, to))
			switch {
			case many:
				cause = fmt.Sprintf("No module ships %s, and these lists add it:%s", described(kind, to), items)
			case items != "":
				cause = fmt.Sprintf("No module ships %s, and this list adds it:%s", described(kind, to), items)
			}
			lines = append(lines, fmt.Sprintf("%s%s.\n  %s", lead, remove, cause))
			continue
		} else if r.Group {
			// A member only a bind adds, which a module's exclude or only left out.
			lead := "Compose " + described(kind, to) + ", or "
			remove, items, _ := addedBy(lead, listsOf(res, r))
			cause := fmt.Sprintf("Module %s leaves out %s.", checkoutName(res, by), described(kind, to))
			if x := excludeOf(res, kind, to); x != nil && x.Listed != "" {
				cause = fmt.Sprintf("The exclude of module %s in %s leaves out %s.", shown(x.Listed), res.Stack.ConfigFile(), described(kind, to))
			}
			if items != "" {
				cause += "\n  This list adds " + described(kind, to) + ":" + items
			}
			lines = append(lines, fmt.Sprintf("%s%s.\n  %s", lead, remove, cause))
			continue
		}
		if r.Module != "" {
			// A provided entry that an exclude left out provides nothing, see [setRoles].
			lines = append(lines, fmt.Sprintf("%s\n  No module ships %s.", altFix(fmt.Sprintf("Ship %s in a module", described(kind, to)), fmt.Sprintf("remove provides.%s.%s from module %s", shown(kind), shown(name), checkoutName(res, r.Module))), described(kind, to)))
			continue
		}
		if by := leftOut(kind, to); by != "" {
			lines = append(lines, fmt.Sprintf("Keep %s in module %s, or change bind %s.\n  The bind %s selects %s, and module %s leaves it out.", described(kind, to), checkoutName(res, by), bindKey(role), bindKey(role), described(kind, to), checkoutName(res, by)))
			continue
		}
		lines = append(lines, fmt.Sprintf("Ship %s in a module, or change bind %s.\n  The bind %s selects %s, and no module ships it.", described(kind, to), bindKey(role), bindKey(role), described(kind, to)))
	}
	for _, e := range res.Entries {
		for _, ref := range e.References {
			members, group := res.Groups[ref]
			if !group {
				continue
			}
			if file, ok := e.Front[ref]; ok {
				lines = append(lines, fmt.Sprintf("Remove ${qory:%s} from the front matter.\n  A group resolves to a list.\n  The reference is in the front matter of %s of module %s.", shown(ref), exports.HidePath(file), checkoutName(res, e.Module)))
				continue
			}
			if len(members) == 0 {
				lines = append(lines, noMember(res, e, ref))
			}
		}
		for _, need := range requires[e.Module][e.Kind+"/"+e.Name] {
			if composed[need.Key] || need.Role != "" || need.Reference && replaced[e.Kind+"/"+e.Name+" "+need.Key] {
				continue
			}
			kind, name, _ := strings.Cut(need.Key, "/")
			verb := "requires"
			if need.Reference {
				verb = "references"
			}
			// entry is the cause, the entry and what it needs; drop is the fix that removes
			// the need.
			entry := fmt.Sprintf("The %s of module %s %s %s", described(e.Kind, e.Name), checkoutName(res, e.Module), verb, described(kind, name))
			drop := "remove it from the requires of " + described(e.Kind, e.Name)
			if need.Reference {
				drop = "remove the reference from " + described(e.Kind, e.Name)
			}
			if x := excludeOf(res, kind, name); x != nil && x.Listed != "" {
				lines = append(lines, fmt.Sprintf("%s\n  %s.\n  The exclude of module %s in %s leaves %s out.", altFix(fmt.Sprintf("Remove %s from the exclude of module %s", shownKey(need.Key), shown(x.Listed)), "ship it in a module of the repository"), entry, shown(x.Listed), res.Stack.ConfigFile(), described(kind, name)))
				continue
			}
			if by := leftOut(kind, name); by != "" {
				lines = append(lines, fmt.Sprintf("Keep %s in module %s, or %s.\n  %s, and module %s leaves it out.", described(kind, name), checkoutName(res, by), drop, entry, checkoutName(res, by)))
				continue
			}
			if ps := dropped[need.Key]; need.Reference && len(ps) > 0 {
				for _, r := range ps {
					provided := fmt.Sprintf("%s, which module %s provides as %s.", entry, checkoutName(res, r.Module), described(kind, r.Name))
					if x := excludeOf(res, kind, r.Name); x != nil && x.Listed != "" {
						lines = append(lines, fmt.Sprintf("%s\n  %s\n  The exclude of module %s in %s leaves %s out.", altFix(fmt.Sprintf("Remove %s from the exclude of module %s", shownKey(kind+"/"+r.Name), shown(x.Listed)), "ship it in a module of the repository"), provided, shown(x.Listed), res.Stack.ConfigFile(), described(kind, r.Name)))
						continue
					}
					by := checkoutName(res, leftOut(kind, r.Name))
					lines = append(lines, fmt.Sprintf("Keep %s in module %s, or bind %s to another %s.\n  %s\n  Module %s leaves out %s.", described(kind, r.Name), by, bindKey(need.Key), strings.TrimSuffix(described(kind, ""), " "), provided, by, described(kind, r.Name)))
				}
				continue
			}
			if need.Reference {
				fix := fmt.Sprintf("Ship %s, bind %s in %s, or %s.", described(kind, name), bindKey(need.Key), docFile(res.Stack), drop)
				if !fits(fix) {
					// The cause line names the entry with the reference.
					fix = fmt.Sprintf("Ship %s, bind %s in %s, or remove the reference.", described(kind, name), bindKey(need.Key), docFile(res.Stack))
				}
				lines = append(lines, fmt.Sprintf("%s\n  %s. No module ships or provides it, and the stack does not bind it.", fix, entry))
				continue
			}
			lines = append(lines, fmt.Sprintf("Ship %s in a module, or %s.\n  %s, and no module ships it.", described(kind, name), drop, entry))
		}
	}
	if len(lines) == 0 {
		return nil
	}
	return &UnresolvedError{Lines: lines}
}

// noMember is the refusal of the reference to ref, a group role with no member, in a
// document of the entry e. A document of a base module is one the reader of a checkout's
// qory.yaml does not edit: the fix offers a module in qory.yaml that provides members,
// when the base lets an extending module ship agents, or asks the base stack's
// maintainer, and the cause line names the document.
func noMember(res *Result, e Entry, ref string) string {
	file := exports.HidePath(e.In[ref])
	if !baseModule(res, e.Module) || res.Base == nil {
		return fmt.Sprintf("Fill %s, or remove the reference to it.\n  The group %[1]s has no member.\n  The reference is in %s of module %s.", shown(ref), file, checkoutName(res, e.Module))
	}
	fix := fmt.Sprintf("Ask the base stack's maintainer to fill %s.", shownKey(ref))
	if baseAllowsAgents(res) {
		fix = fmt.Sprintf("Add a module to %s that provides %s, or ask the base stack's maintainer.", docFile(res.Stack), shownKey(ref))
	}
	return fmt.Sprintf("%s\n  %s of module %s references %s, and the group has no member.", fix, file, checkoutName(res, e.Module), shownKey(ref))
}

// excludeOf is the first exclude in res that left out the entry of kind and name, nil
// when none did.
func excludeOf(res *Result, kind, name string) *Exclude {
	for i, x := range res.Excludes {
		if x.Kind == kind && x.Name == name {
			return &res.Excludes[i]
		}
	}
	return nil
}

// Resolve is the entry a reference to kind and name means: the entry that fills the role,
// when the name is a role of that kind in [Result.Bind], else the name itself.
func (r *Result) Resolve(kind, name string) (string, string) {
	if to, ok := r.Bind[kind+"/"+name]; ok {
		return kind, to
	}
	return kind, name
}

// Substitute replaces every reference in text with the name address returns for the
// entry it resolves to, a role resolved through the bindings first. A renderer passes the
// address of the path it writes for: the name the program registers the entry under
// there.
func (r *Result) Substitute(text string, address func(kind, name string) string) string {
	return module.Substitute(text, func(kind, name string) string {
		if members, ok := r.Groups[kind+"/"+name]; ok {
			names := make([]string, len(members))
			for i, m := range members {
				names[i] = address(kind, m)
			}
			return strings.Join(names, ", ")
		}
		return address(r.Resolve(kind, name))
	})
}

// Document is text, a document of the entry e, for [Result.Home]: its references are
// replaced as [Result.Substitute] replaces them, and in a plugin's entry each
// [module.PluginRoot] with the module's folder in the home.
func (r *Result) Document(e Entry, text string, address func(kind, name string) string) string {
	if e.PluginRoot {
		text = strings.ReplaceAll(text, module.PluginRoot, r.Home+"/modules/"+e.Module)
	}
	return r.Substitute(text, address)
}

// applySelection applies the module's exclude and only blocks, reducing the module in
// place to what it contributes and recording every entry and part left out in res. It
// returns the exported variables that remain and, for each entry an only block brought
// in without naming it, the entry that required it. A name that matches nothing the
// module ships is an error, so a module that stops shipping something is noticed rather
// than composed without it. Kinds and names are walked in sorted order, so the recorded
// excludes and the first error do not follow map order.
//
// Under exclude, what is named is left out. Under only, what is named is kept, and so is
// what the kept entries need from this module, transitively, as the manifest's requires
// declares it and the entries' documents reference it, see [needs]; a kind the block
// does not name contributes no entry beyond those, and a part it does not name is left
// out. An exclude beside an only names entries the only brought in, to leave them out
// after all; a requirement left out that way has to come from another module, which
// [checkResolved] sees to.
func applySelection(l *module.Module, pl stack.Module, env map[string]string, requires map[string][]Need, res *Result) (map[string]string, map[string]string, error) {
	sel, only := pl.Exclude, false
	if !pl.Only.Empty() {
		sel, only = pl.Only, true
	}
	block := "exclude"
	if only {
		block = "only"
	}
	if sel.Empty() {
		return env, nil, nil
	}
	shipped := map[string]bool{}
	for _, e := range l.Entries {
		shipped[e.Kind+"/"+e.Name] = true
	}
	// named is every entry the block names, checked against what the module ships.
	named := map[string]bool{}
	for _, kind := range sel.KindNames() {
		for _, name := range sel.Kinds[kind] {
			if !shipped[kind+"/"+name] {
				return nil, nil, exports.Errorf("Remove %s/%s from the %s of module %s.\n  Module %s does not ship %s/%s.", shown(kind), shown(name), block, shown(l.Name), shown(l.Name), shown(kind), shown(name))
			}
			named[kind+"/"+name] = true
		}
	}
	// Under only, the named entries bring in what they require from this module, each
	// pulled entry recording the first entry that needed it, in sorted order.
	pulled := map[string]string{}
	if only {
		queue := sortedKeys(named)
		for len(queue) > 0 {
			key := queue[0]
			queue = queue[1:]
			for _, n := range requires[key] {
				need := n.Key
				if !shipped[need] || named[need] {
					continue
				}
				if _, seen := pulled[need]; seen {
					continue
				}
				pulled[need] = key
				queue = append(queue, need)
			}
		}
		// An exclude beside the only names entries the only brought in, and nothing else:
		// one it did not bring in would name nothing the module contributes.
		for _, kind := range pl.Exclude.KindNames() {
			for _, name := range pl.Exclude.Kinds[kind] {
				key := kind + "/" + name
				if _, ok := pulled[key]; !ok {
					if !shipped[key] {
						return nil, nil, exports.Errorf("Remove %s from the exclude of module %s.\n  Module %s does not ship %s.", shown(key), shown(l.Name), shown(l.Name), shown(key))
					}
					return nil, nil, exports.Errorf("Remove %s from the exclude of module %s.\n  The only of module %s does not bring in %s, so the exclude selects nothing.", shown(key), shown(l.Name), shown(l.Name), shown(key))
				}
				delete(pulled, key)
			}
		}
	}
	var kept []module.Entry
	for _, e := range l.Entries {
		key := e.Kind + "/" + e.Name
		_, isPulled := pulled[key]
		if (named[key] || isPulled) != only {
			res.Excludes = append(res.Excludes, Exclude{Module: l.Name, Kind: e.Kind, Name: e.Name, Path: e.Path})
			continue
		}
		kept = append(kept, e)
	}
	l.Entries = kept
	// The instruction section: named means true in the block.
	if sel.Instructions && l.Instructions == "" {
		return nil, nil, exports.Errorf("Remove instructions from the %s of module %s.\n  Module %s has no %s.", block, shown(l.Name), shown(l.Name), module.InstructionsName)
	}
	if l.Instructions != "" && sel.Instructions != only {
		res.Excludes = append(res.Excludes, Exclude{Module: l.Name, Kind: "instructions", Name: module.InstructionsName, Path: l.Instructions})
		l.Instructions = ""
	}
	// The settings fragments, named as <runtime>/<file>.
	fragments := map[string]bool{}
	for runtime, files := range l.Settings {
		for file := range files {
			fragments[runtime+"/"+file] = true
		}
	}
	if l.Hooks != nil {
		fragments[module.PluginSettings] = true
	}
	if sel.Settings.All && len(fragments) == 0 {
		return nil, nil, exports.Errorf("Remove settings from the %s of module %s.\n  Module %s has no settings fragment.", block, shown(l.Name), shown(l.Name))
	}
	for _, name := range sel.Settings.Names {
		if !fragments[name] {
			return nil, nil, exports.Errorf("Remove settings/%s from the %s of module %s.\n  Module %s does not ship settings/%s.", exports.HidePath(name), block, shown(l.Name), shown(l.Name), exports.HidePath(name))
		}
	}
	for _, name := range sortedKeys(fragments) {
		keep := sel.Settings.All || slices.Contains(sel.Settings.Names, name)
		if keep == only {
			continue
		}
		if name == module.PluginSettings && l.Hooks != nil {
			res.Excludes = append(res.Excludes, Exclude{Module: l.Name, Kind: "settings", Name: name, Path: l.HooksFile})
			l.Hooks = nil
		}
		runtime, file, _ := strings.Cut(name, "/")
		path, ok := l.Settings[runtime][file]
		if !ok {
			continue
		}
		delete(l.Settings[runtime], file)
		if len(l.Settings[runtime]) == 0 {
			delete(l.Settings, runtime)
		}
		res.Excludes = append(res.Excludes, Exclude{Module: l.Name, Kind: "settings", Name: name, Path: path})
	}
	// The exported variables.
	if sel.Env.All && len(env) == 0 {
		return nil, nil, exports.Errorf("Remove env from the %s of module %s.\n  Module %s exports no variable.", block, shown(l.Name), shown(l.Name))
	}
	for _, name := range sel.Env.Names {
		if _, ok := env[name]; !ok {
			return nil, nil, exports.Errorf("Remove env %s from the %s of module %s.\n  Module %s exports no variable %s.", shown(name), block, shown(l.Name), shown(l.Name), shown(name))
		}
	}
	remaining := map[string]string{}
	for _, name := range sortedKeys(env) {
		keep := sel.Env.All || slices.Contains(sel.Env.Names, name)
		if keep == only {
			remaining[name] = env[name]
			continue
		}
		res.Excludes = append(res.Excludes, Exclude{Module: l.Name, Kind: "env", Name: name})
	}
	return remaining, pulled, nil
}

// applyCheckoutExclude leaves out of base module l, listed as pl, the entries the
// checkout's qory.yaml excludes from it, [stack.Module.CheckoutExclude], after the base's
// exclude or only block, and records each one in res. An entry the base module does not
// compose is an error, so a base that stops shipping an entry is noticed. Kinds and
// names are walked in sorted order.
func applyCheckoutExclude(l *module.Module, pl stack.Module, res *Result, base *Base) error {
	sel := pl.CheckoutExclude
	if sel.Empty() {
		return nil
	}
	named := map[string]bool{}
	for _, kind := range sel.KindNames() {
		for _, name := range sel.Kinds[kind] {
			named[kind+"/"+name] = true
		}
	}
	composed := map[string]bool{}
	for _, e := range l.Entries {
		composed[e.Kind+"/"+e.Name] = true
	}
	for _, key := range sortedKeys(named) {
		if !composed[key] {
			stackText := "the base stack"
			if base != nil {
				stackText += " " + base.String()
			}
			return exports.Errorf("Remove %s from the exclude of module %s in %s.\n  %s composes no %s from module %s.", shownKey(key), shown(pl.BaseName), res.Stack.ConfigFile(), upperFirst(stackText), shownKey(key), shown(l.Name))
		}
	}
	var kept []module.Entry
	for _, e := range l.Entries {
		if named[e.Kind+"/"+e.Name] {
			res.Excludes = append(res.Excludes, Exclude{Module: l.Name, Kind: e.Kind, Name: e.Name, Path: e.Path, Listed: pl.BaseName})
			continue
		}
		kept = append(kept, e)
	}
	l.Entries = kept
	return nil
}

// shownKey is a <kind>/<name> key for a message: a file's path as [exports.HidePath]
// shows it, any other name as [shown] does.
func shownKey(key string) string {
	kind, name, _ := strings.Cut(key, "/")
	if kind == "files" {
		return "files/" + exports.HidePath(name)
	}
	return shown(kind) + "/" + shown(name)
}

// bindKey is a <kind>/<role> key as a fix line names it in bind: <kind>.<role>, the
// form bind takes in qory.yaml.
func bindKey(key string) string {
	kind, role, _ := strings.Cut(key, "/")
	return shown(kind) + "." + shown(role)
}

// Collision is one entry name that more than one module provides.
type Collision struct {
	// Kind is the entry kind the collision is in.
	Kind string
	// Name is the entry name more than one module provides.
	Name string
	// Modules provide the entry, in stack order.
	Modules []string
	// Base is the base stack, as <name>@<pin>, when one of the modules is the base's: the
	// exclude that resolves the collision for a base module goes in the checkout's
	// qory.yaml, on an entry that lists the base module by its name.
	Base string
	// Added are the modules a checkout adds to the base, in stack order, when one of the
	// modules is the base's.
	Added []string
	// Rename is set for a collision of base modules alone when one to exclude the entry from
	// is a module the checkout's qory.yaml cannot list, [Module.BaseName] "": no exclude
	// resolves the collision.
	Rename bool
}

// excluding are the modules that the suggested excludes leave the entry out of: the
// modules a checkout adds when the base ships the entry too, since the base's workflows
// use it, and every module but the last otherwise.
func (c Collision) excluding() []string {
	if len(c.Added) > 0 {
		return c.Added
	}
	return c.Modules[:len(c.Modules)-1]
}

// CollisionError is the compose refusing an undeclared collision. [Compose] returns it
// for every colliding entry at once, and the command module matches it with errors.As to
// print the modules involved and the excludes that resolve them.
type CollisionError struct {
	// Collisions are the colliding entries, sorted by kind then name.
	Collisions []Collision
	// Pins maps a module name to its pin, for the message.
	Pins map[string]string
	// Sources maps a module name to its source as text, for the command's table.
	Sources map[string]string
	// Order lists the module names in stack order, for [CollisionError.Suggest].
	Order []string
	// InBase marks the base's modules that the checkout's qory.yaml can list to exclude
	// from them, by module name.
	InBase map[string]bool
	// Listed maps the name of each module InBase marks to the name qory.yaml lists it by,
	// [Module.BaseName], which differs from the module's name for a module the base
	// lists by an export of another name.
	Listed map[string]string
	// Excluded is the exclude the checkout's qory.yaml lists for a base module, by the
	// module's name, then by kind, absent for a module it lists none for.
	Excluded map[string]map[string][]string
	// File is the name of the file that lists the modules: the file the stack was read
	// from, or for a checkout with a base, qory.yaml or harness.yaml; "" when the stack was
	// not read from a file.
	File string
}

// Suggest returns, per module, the excludes that resolve every collision by keeping the
// base's entry when the base ships it, and the last module's otherwise. The modules result contains the names that need an
// exclude, in the order of the order argument, which a caller passes in stack order. The
// excludes result is keyed by module name, then by kind, and contains the entry names
// that module excludes. A collision with [Collision.Rename] set has no exclude.
func (e *CollisionError) Suggest(order []string) (modules []string, excludes map[string]map[string][]string) {
	excludes = map[string]map[string][]string{}
	for _, c := range e.Collisions {
		if c.Rename {
			continue
		}
		for _, l := range c.excluding() {
			if excludes[l] == nil {
				excludes[l] = map[string][]string{}
			}
			excludes[l][c.Kind] = append(excludes[l][c.Kind], c.Name)
		}
	}
	for _, l := range order {
		if excludes[l] != nil {
			modules = append(modules, l)
		}
	}
	return modules, excludes
}

// ExcludeName is the name an exclude for module l is written under: the name qory.yaml
// lists a base module by, the module's name otherwise.
func (e *CollisionError) ExcludeName(l string) string {
	if e.InBase[l] {
		return e.Listed[l]
	}
	return l
}

// ExcludeOf is the whole exclude to write for module l, with excludes from
// [CollisionError.Suggest]: for a base module, the exclude qory.yaml lists for it with the
// suggested entries added, each name once; for another module, the suggested entries.
func (e *CollisionError) ExcludeOf(l string, excludes map[string]map[string][]string) map[string][]string {
	if !e.InBase[l] || len(e.Excluded[l]) == 0 {
		return excludes[l]
	}
	out := map[string][]string{}
	for _, from := range []map[string][]string{e.Excluded[l], excludes[l]} {
		for kind, names := range from {
			for _, name := range names {
				if !slices.Contains(out[kind], name) {
					out[kind] = append(out[kind], name)
				}
			}
		}
	}
	return out
}

// Error is the plain-text form: each collision with the modules that ship it and their
// pins, then the excludes that resolve it. Collisions are separated by a blank line and
// the text has no trailing newline. The fixtures under contracts/harness/v1 contain it
// verbatim. The line for a base module contains the whole exclude to write for it in
// qory.yaml, the entries of every collision included.
func (e *CollisionError) Error() string {
	_, excludes := e.Suggest(e.Order)
	file := e.File
	if file == "" {
		file = exports.FileName
	}
	var b strings.Builder
	for i, c := range e.Collisions {
		if i > 0 {
			b.WriteString("\n")
		}
		var named []string
		width := 0
		for _, l := range c.Modules {
			named = append(named, shown(l)+"@"+e.Pins[l])
			if len(shown(e.ExcludeName(l)))+1 > width {
				width = len(shown(e.ExcludeName(l))) + 1
			}
		}
		entry := shown(c.Kind) + "/" + shown(c.Name)
		provide := fmt.Sprintf("  %d modules provide %s: %s\n", len(c.Modules), entry, strings.Join(named, ", "))
		if c.Rename {
			fmt.Fprintf(&b, "Rename your %s.\n%s  %s belongs to the base stack %s.\n", entry, provide, entry, shown(c.Base))
			continue
		}
		fmt.Fprintf(&b, "Keep %s in one module, and exclude it from the others.\n%s  For example:\n", entry, provide)
		var replaced []string
		for _, l := range c.excluding() {
			block := "{" + shown(c.Kind) + ": [" + shown(c.Name) + "]}"
			if e.InBase[l] {
				block = flowBlock(e.ExcludeOf(l, excludes))
				if len(e.Excluded[l]) > 0 {
					replaced = append(replaced, shown(e.ExcludeName(l)))
				}
			}
			fmt.Fprintf(&b, "    %-*s exclude: %s\n", width, shown(e.ExcludeName(l))+":", block)
		}
		if c.Base != "" {
			fmt.Fprintf(&b, "  write the exclude in %s, under harness.modules", file)
			if len(replaced) > 0 {
				fmt.Fprintf(&b, ", in place of the exclude %s lists for %s", file, strings.Join(replaced, ", "))
			}
			b.WriteString("\n")
		}
	}
	return exports.Fit(strings.TrimRight(b.String(), "\n"))
}

// flowBlock writes an exclude in YAML's flow form, kinds sorted: {agents: [a], skills:
// [b, c]}.
func flowBlock(kinds map[string][]string) string {
	var parts []string
	for _, kind := range sortedKeys(kinds) {
		parts = append(parts, shown(kind)+": ["+strings.Join(accesskey.ShownNames(kinds[kind]), ", ")+"]")
	}
	return "{" + strings.Join(parts, ", ") + "}"
}

// collisions builds the CollisionError for every entry more than one module owns, and
// returns nil when no name is owned twice. checkoutExcludes is the exclude qory.yaml lists
// for each base module, by module name. Keys are sorted, so the message does not follow
// map order.
func collisions(owners map[string][]string, modules []Module, base *Base, checkoutExcludes map[string]map[string][]string, p *stack.Stack) error {
	pin := map[string]string{}
	sources := map[string]string{}
	inBase := map[string]bool{}
	listable := map[string]bool{}
	listed := map[string]string{}
	var order []string
	for _, l := range modules {
		pin[l.Name] = l.Pin
		sources[l.Name] = l.Source
		inBase[l.Name] = l.Base
		if l.Base && l.BaseName != "" {
			listable[l.Name] = true
			listed[l.Name] = l.BaseName
		}
		order = append(order, l.Name)
	}
	var keys []string
	for key, ls := range owners {
		if len(ls) > 1 {
			keys = append(keys, key)
		}
	}
	if len(keys) == 0 {
		return nil
	}
	sort.Strings(keys)
	e := &CollisionError{Pins: pin, Sources: sources, Order: order, InBase: listable, Listed: listed, Excluded: checkoutExcludes}
	if p.File != "" {
		e.File = filepath.Base(p.File)
		if base != nil {
			e.File = p.ConfigFile()
		}
	}
	for _, key := range keys {
		kind, name, _ := strings.Cut(key, "/")
		c := Collision{Kind: kind, Name: name, Modules: owners[key]}
		unlisted := false
		for i, l := range owners[key] {
			switch {
			case base == nil:
			case !inBase[l]:
				c.Added = append(c.Added, l)
			default:
				c.Base = base.String()
				unlisted = unlisted || i < len(owners[key])-1 && !listable[l]
			}
		}
		if c.Base == "" {
			c.Added = nil
		}
		c.Rename = unlisted && len(c.Added) == 0
		e.Collisions = append(e.Collisions, c)
	}
	return e
}

// mergeFile decodes one settings fragment of the named module, read with readFile, and
// folds it into the result's target file for the runtime. The extension decides the format, and a TOML
// document is normalized to the types the JSON decoder produces. The top-level key
// decides how lists combine, and the mode applies to the whole subtree under that key.
// A key path another module set to a different value is an error, unless it is env.<NAME>
// and decided lists NAME: the configuration's value is written then, whatever the
// fragments set.
func mergeFile(res *Result, runtime, file, path, modName string, decided map[string]string, readFile func(string) ([]byte, error), checkout bool) error {
	data, err := readFile(path)
	if err != nil {
		return exports.ReadErrorOf("the settings fragment of module "+shown(modName), path, err)
	}
	src := map[string]any{}
	switch filepath.Ext(path) {
	case ".json":
		if err := json.Unmarshal(data, &src); err != nil {
			err = exports.HideValueError(err, "")
			return module.Caused(err, fmt.Sprintf("Correct the JSON in the settings fragment of module %s.", shown(modName)),
				err.Error(), "The file is "+exports.HidePath(path)+".")
		}
	case ".toml":
		if err := toml.Unmarshal(data, &src); err != nil {
			err = exports.HideValueError(err, "")
			return module.Caused(err, fmt.Sprintf("Correct the TOML in the settings fragment of module %s.", shown(modName)),
				err.Error(), "The file is "+exports.HidePath(path)+".")
		}
		src = normalize(src).(map[string]any)
	default:
		return exports.Refuse(fmt.Sprintf("Rename the settings fragment of module %s to end in .json or .toml.", shown(modName)),
			"A settings fragment ends in .json or .toml.", "The file is "+exports.HidePath(path)+".")
	}
	return mergeFragment(res, runtime, file, modName, src, decided, checkout)
}

// mergeFragment is [mergeFile] for the decoded fragment src.
func mergeFragment(res *Result, runtime, file, modName string, src map[string]any, decided map[string]string, checkout bool) error {
	if checkout {
		if res.CheckoutFragments == nil {
			res.CheckoutFragments = map[string]map[string][]map[string]any{}
		}
		if res.CheckoutFragments[runtime] == nil {
			res.CheckoutFragments[runtime] = map[string][]map[string]any{}
		}
		res.CheckoutFragments[runtime][file] = append(res.CheckoutFragments[runtime][file], src)
	}
	if hooks, ok := src["hooks"]; ok && hookFiles[runtime+"/"+file] {
		if res.HooksFragments == nil {
			res.HooksFragments = map[string][]HooksFragment{}
		}
		res.HooksFragments[runtime] = append(res.HooksFragments[runtime], HooksFragment{Module: modName, File: file, Hooks: hooks})
	}
	m := &merger{file: "settings/" + runtime + "/" + file, module: modName, setBy: res.setBy}
	dst := res.Settings[runtime][file]
	for _, key := range sortedKeys(src) {
		v := src[key]
		mode := once
		switch key {
		case "permissions":
			mode = concatDedupe
		case "hooks":
			mode = concat
		case "env":
			v = m.decide(v, decided)
		}
		merged, err := m.merge(dst[key], v, key, mode)
		if err != nil {
			return err
		}
		dst[key] = merged
	}
	return nil
}

// listMode says how merge combines two lists: once takes a list as one value that a
// second module may repeat and not change, concat appends the later list, concatDedupe
// appends the elements the earlier list does not already hold.
type listMode int

const (
	once listMode = iota
	concat
	concatDedupe
)

// merger folds one module's fragment into one target file and records which module set
// each leaf.
type merger struct {
	// file is settings/<runtime>/<file>, the prefix of the setBy keys and the messages.
	file string
	// module is the module whose fragment is merged.
	module string
	// setBy is [Result.setBy], shared across the modules.
	setBy map[string]string
}

// decide writes the configuration's value over every key of a fragment's env map the
// configuration names, so the fragments' values for it are never compared. Any other
// value is returned as is.
func (m *merger) decide(v any, decided map[string]string) any {
	env, ok := v.(map[string]any)
	if !ok {
		return v
	}
	for name := range env {
		if value, ok := decided[name]; ok {
			env[name] = value
		}
	}
	return env
}

// merge folds src into dst at path and returns the result. Maps merge by key; lists
// follow mode; a scalar, a list in mode once and a value whose type differs from dst's
// are one leaf: the first module sets it, another may repeat the value and not change it.
func (m *merger) merge(dst, src any, path string, mode listMode) (any, error) {
	key := m.file + "/" + path
	switch s := src.(type) {
	case map[string]any:
		d, ok := dst.(map[string]any)
		if dst != nil && !ok {
			return nil, m.collision(path)
		}
		if !ok {
			d = map[string]any{}
			m.setBy[key] = m.module
		}
		for _, k := range sortedKeys(s) {
			v, err := m.merge(d[k], s[k], path+"."+k, mode)
			if err != nil {
				return nil, err
			}
			d[k] = v
		}
		return d, nil
	case []any:
		if d, ok := dst.([]any); ok && mode != once {
			out := append([]any{}, d...)
			for _, v := range s {
				if mode == concatDedupe && contains(out, v) {
					continue
				}
				out = append(out, v)
			}
			return out, nil
		}
	}
	if dst != nil && !reflect.DeepEqual(dst, src) {
		return nil, m.collision(path)
	}
	if _, set := m.setBy[key]; !set {
		m.setBy[key] = m.module
	}
	return src, nil
}

// SetBy is the module whose fragment set a settings leaf, by its key
// settings/<runtime>/<file>/<dotted.key.path>, such as
// settings/claude/settings.json/env.ANTHROPIC_MODEL; "" for a key no fragment set.
func (r *Result) SetBy(key string) string { return r.setBy[key] }

// collision is the error for a key path two modules set to different values.
func (m *merger) collision(path string) error {
	first := shown(m.setBy[m.file+"/"+path])
	return exports.Refuse(fmt.Sprintf("Set %s to one value in both modules.", shown(path)),
		fmt.Sprintf("Modules %s and %s set %s to different values.", first, shown(m.module), shown(path)),
		fmt.Sprintf("%s is in %s.", shown(path), exports.HidePath(m.file)))
}

// exportsAgainstSettings refuses a variable a module's manifest exports that a fragment's
// env map sets to a different value, for every runtime and target file, unless decided
// names it. Runtimes, files and names are walked in sorted order, so the error does not
// follow map order.
func exportsAgainstSettings(res *Result, exporters map[string]string, decided map[string]string) error {
	for _, runtime := range sortedKeys(res.Settings) {
		for _, file := range sortedKeys(res.Settings[runtime]) {
			env, _ := res.Settings[runtime][file]["env"].(map[string]any)
			for _, name := range sortedKeys(env) {
				exporter, exported := exporters[name]
				if _, settled := decided[name]; settled || !exported || reflect.DeepEqual(env[name], res.Env[name]) {
					continue
				}
				prefix := "settings/" + runtime + "/" + file
				return exports.Refuse(fmt.Sprintf("Set env %s in %s to decide its value.", shown(name), res.Stack.ConfigFile()),
					fmt.Sprintf("Module %s sets env.%s and module %s exports it, with different values.", shown(res.setBy[prefix+"/env."+name]), shown(name), shown(exporter)),
					fmt.Sprintf("env.%s is in %s.", shown(name), exports.HidePath(prefix)))
			}
		}
	}
	return nil
}

// sortedKeys is the keys of a map, sorted.
func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// contains reports whether list holds v, compared by printed form, so a number and the
// string of the same digits count as one element.
func contains(list []any, v any) bool {
	for _, x := range list {
		if fmt.Sprint(x) == fmt.Sprint(v) {
			return true
		}
	}
	return false
}

// SettingsFor is a copy of one merged settings file rendered for a home: every
// "$QORY_HARNESS_HOME" and "${QORY_HARNESS_HOME}" in a string becomes the home path, and
// every "$QORY_NODE" [Result.Node], at any depth, so also in each element of a hook's
// args. The copy shares nothing with [Result.Settings], so the caller may write to it. A
// file no module contributed to is an empty map.
func (r *Result) SettingsFor(runtime, file, home string) map[string]any {
	src := r.Settings[runtime][file]
	if src == nil {
		src = map[string]any{}
	}
	return substitute(ForHome(src, home), nodePlaceholder, r.Node).(map[string]any)
}

// nodePlaceholder is the text in a settings fragment that [Result.SettingsFor] replaces
// with [Result.Node].
const nodePlaceholder = "$QORY_NODE"

// walledNode is node's path in the image of a walled run, where qory's prebuild puts node
// in an image that has none. It is prebuild.NodePath, which this package cannot import:
// prebuild imports it.
const walledNode = "/usr/local/bin/node"

// textNoNode is the error of a computer without node, with the error of the search.
const textNoNode = "Install Node, and put `node` on your `PATH`. The harness's hooks run on it.\n  %w"

// nodePath is the absolute path of node for a run: [walledNode], where the image
// of a walled run has it, or the node on qory's PATH for a run with no wall.
func nodePath(walled bool) (string, error) {
	if walled {
		return walledNode, nil
	}
	node, err := exec.LookPath("node")
	if errors.Is(err, exec.ErrNotFound) {
		return "", fmt.Errorf(textNoNode, err)
	}
	return node, err
}

// hasText reports whether a string inside v, at any depth, contains text.
func hasText(v any, text string) bool {
	switch x := v.(type) {
	case string:
		return strings.Contains(x, text)
	case map[string]any:
		for _, e := range x {
			if hasText(e, text) {
				return true
			}
		}
	case []any:
		return slices.ContainsFunc(x, func(e any) bool { return hasText(e, text) })
	}
	return false
}

// usesNode reports whether a merged settings file of res has [nodePlaceholder].
func usesNode(res *Result) bool {
	for _, files := range res.Settings {
		for _, file := range files {
			if hasText(file, nodePlaceholder) {
				return true
			}
		}
	}
	return false
}

// SourceDirs are the folders the compose read its modules from: each module's Dir and,
// when it differs, its RealDir, in module order without repeats, then [Result.Cache]
// when it is known. qory copies a file that a link in a Codex home leads to only when it
// lies in the composed home or in one of them.
func (r *Result) SourceDirs() []string {
	var dirs []string
	for _, m := range r.Modules {
		for _, d := range []string{m.Dir, m.RealDir} {
			if d != "" && !slices.Contains(dirs, d) {
				dirs = append(dirs, d)
			}
		}
	}
	if r.Cache != "" && !slices.Contains(dirs, r.Cache) {
		dirs = append(dirs, r.Cache)
	}
	return dirs
}

// MCPFor is a copy of the composed MCP servers rendered for a home, name to object, with
// every $QORY_HARNESS_HOME replaced the way [Result.SettingsFor] replaces it, and without
// the description, which is a note to the module's readers and not a key a runtime
// starts a server with. It is nil when no module ships a server.
func (r *Result) MCPFor(home string) map[string]any {
	if len(r.MCP) == 0 {
		return nil
	}
	out := map[string]any{}
	for name, server := range r.MCP {
		rendered := ForHome(server, home).(map[string]any)
		delete(rendered, "description")
		out[name] = rendered
	}
	return out
}

// ForHome is a copy of a decoded settings value with every "$QORY_HARNESS_HOME" and
// "${QORY_HARNESS_HOME}" inside a string replaced by home, at any depth. The copy shares
// nothing mutable with v.
func ForHome(v any, home string) any {
	out := substitute(v, "${QORY_HARNESS_HOME}", home)
	return substitute(out, "$QORY_HARNESS_HOME", home)
}

// SettingsFiles lists the target files modules contributed to for a runtime, sorted by
// name. A runtime no module ships a fragment for lists nothing.
func (r *Result) SettingsFiles(runtime string) []string {
	var files []string
	for f := range r.Settings[runtime] {
		files = append(files, f)
	}
	sort.Strings(files)
	return files
}

// normalize turns the map types a TOML decoder produces into the JSON ones merge works
// on. A TOML array of tables decodes as []map[string]any, which merge does not read as a
// list.
func normalize(v any) any {
	switch x := v.(type) {
	case map[string]any:
		for k, e := range x {
			x[k] = normalize(e)
		}
		return x
	case []map[string]any:
		out := make([]any, len(x))
		for i, e := range x {
			out[i] = normalize(e)
		}
		return out
	case []any:
		for i, e := range x {
			x[i] = normalize(e)
		}
		return x
	default:
		return v
	}
}

// substitute returns a copy of v with every occurrence of from inside a string replaced
// by to. It rebuilds the maps and lists it walks, so the result shares nothing mutable
// with v.
func substitute(v any, from, to string) any {
	switch x := v.(type) {
	case string:
		return strings.ReplaceAll(x, from, to)
	case map[string]any:
		out := map[string]any{}
		for k, e := range x {
			out[k] = substitute(e, from, to)
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, e := range x {
			out[i] = substitute(e, from, to)
		}
		return out
	default:
		return v
	}
}

// openRoot opens the module directory dir as a root for res, see [Module.Root], with
// what the root is and its real path, see [Module.RealDir]. All are empty when dir cannot
// be opened: the compose then reads the manifest by path and can succeed, and a copy of
// the module is refused at the build.
func openRoot(res *Result, dir string) (*os.Root, fs.FileInfo, string) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, nil, ""
	}
	info, err := root.Stat(".")
	if err != nil {
		root.Close()
		return nil, nil, ""
	}
	res.roots = append(res.roots, root)
	real, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return root, info, ""
	}
	if at, err := os.Stat(real); err != nil || !os.SameFile(at, info) {
		return root, info, ""
	}
	return root, info, real
}

// Close closes the module roots the compose opened, see [Module.Root]. A nil
// result has none.
func (r *Result) Close() {
	if r == nil {
		return
	}
	for _, root := range r.roots {
		root.Close()
	}
	r.roots = nil
}

// declaringFile is the name of the file that declares the stack p: qory-stack.yaml, or
// qory.yaml for a harness section, as p was read from it. A stack with no file is the
// stack file name.
func declaringFile(p *stack.Stack) string {
	if p.File == "" {
		return stack.FileName
	}
	return filepath.Base(p.File)
}

// listedIn is the name of the file that lists the module pl: the file that declares the
// stack p, or the stack file for a module of the base stack, which the base lists.
func listedIn(p *stack.Stack, pl stack.Module) string {
	if pl.Base {
		return stack.FileName
	}
	return declaringFile(p)
}
