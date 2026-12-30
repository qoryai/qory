package render

import (
	"bytes"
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
	"syscall"
	"unicode"

	"github.com/BurntSushi/toml"
	"github.com/qoryai/forager/accesskey"
	"gopkg.in/yaml.v3"

	"github.com/qoryai/qory/internal/checkout"
	"github.com/qoryai/qory/internal/compose"
	"github.com/qoryai/qory/internal/exports"
	"github.com/qoryai/qory/internal/hostgit"
	"github.com/qoryai/qory/internal/module"
)

// Link is one path in a checkout that points into the composed home.
//
// A link whose home path is a file is one symlink. A link whose home path is a directory,
// such as .claude, is written as a real directory in the checkout containing one symlink
// per entry of it, a file or a directory such as .claude/skills, so the checkout keeps
// its own files beside them: Claude Code writes .claude/settings.local.json when a person
// answers a permission prompt, and a repository may own .github/agents. [LinkInto] has
// the rules.
type Link struct {
	// Checkout is the path relative to the checkout root, such as ".claude".
	Checkout string
	// Home is the path inside the home the link points at, "" being the home itself.
	Home string
	// Soft marks a link that yields to whatever qory did not write at its path.
	Soft bool
	// Except lists the entries of a directory link's home directory that get no link in
	// the checkout, such as the plugin a runtime renders for a launch from outside it.
	Except []string
}

// Linked is what [LinkInto] did besides writing links, for the caller to report.
type Linked struct {
	// Skipped are the checkout paths of soft links passed over because something qory did
	// not write stands there, such as "AGENTS.md" or ".github/agents/triage.agent.md".
	Skipped []string
	// Replaced are the checkout paths whose tracked, unmodified file or directory was
	// removed for a link under force. git checkout -- restores each of them.
	Replaced []string
	// Excluded are the lines the link step put into the clone-local exclude file, or found
	// there, each as written: the qory directory's line and one line per link, such as
	// "/.qory" and "/.claude/agents". A checkout outside git has the lines here and none in
	// a file, so a reader checks them with [InExclude].
	Excluded []string
}

// ForeignPathError is the refusal to remove or replace a path qory did not write. The
// command module matches it with errors.As and exits with its own status for it.
type ForeignPathError struct {
	// Path is the absolute checkout path that stands in the way.
	Path string
	// Target is the link target when Path is a symlink, "" when it is a file or directory.
	Target string
	// Reason is set when force was requested and refused, and states why.
	Reason string
	// Above marks a symlinked directory above the path a link goes to, which qory writes
	// no link through and force does not replace.
	Above bool
}

// Error returns the path and what qory found there.
func (e *ForeignPathError) Error() string {
	switch {
	case e.Reason != "":
		return fmt.Sprintf("%s %s; qory does not replace it", exports.HidePath(e.Path), e.Reason)
	case e.Target != "":
		return fmt.Sprintf("%s links to %s, which qory did not write; qory does not replace it", exports.HidePath(e.Path), exports.Value(e.Target, false))
	default:
		return fmt.Sprintf("%s is not a link qory wrote; qory does not replace it", exports.HidePath(e.Path))
	}
}

// Reserved is one path under a runtime's directory that a files entry may not take,
// because the runtime writes or links something there or the program reads it as its
// own configuration. [CheckFiles] refuses a files entry at the path or, when the path is
// a directory and not Exact, anywhere under it. Each segment compares with [strings.EqualFold],
// as a disk that ignores case finds it.
type Reserved struct {
	// Path is the path under the runtime's directory with forward slashes, a file such as
	// "settings.json" or a directory such as "skills". A directory reserves its whole
	// subtree, matched by path segment: "skills" covers "skills/x" and not
	// "skills-private/x".
	Path string
	// Why is the clause the refusal ends with, after "and": what stands at the path and
	// where the module ships the file instead, such as "qory writes it".
	Why string
	// Exact reserves the path alone and not its subtree: a directory the runtime links
	// one entry at a time, such as claude's "rules", where a module ships files below the
	// path and not a file at it.
	Exact bool
	// Refusal, when set, is the whole refusal in place of the one Why ends, with the
	// entry's path up to the end of Path, as files/<runtime>/<path> in the module's
	// spelling, for its first %s and the module's name for its second.
	Refusal string
}

// FilesKind is the entry kind of a file a module ships as it is, at
// files/<runtime>/<path> in the module, for the runtime's directory in the checkout.
const FilesKind = "files"

// Runtime renders for one program that runs the harness. A package under internal/render
// implements it for one program and registers the implementation from its init.
type Runtime interface {
	// Name is the target.runtime value.
	Name() string
	// Render writes the runtime's own files into dir, the runtime's directory inside a
	// staging copy of the home. Paths written into files contain home, where the tree
	// ends up. The shared parts, AGENTS.md, skills/ and hooks/, are already at the home's
	// root. [Build] links the runtime's files entries into dir after Render returns.
	Render(res *compose.Result, dir, home string) error
	// Links are the paths a checkout needs so the program reads the home. A nil res
	// requests the full set, which is what [Unlink] removes.
	Links(res *compose.Result) []Link
	// Skips are the entry kinds the runtime has no place for.
	Skips() []string
	// Reserved are the paths under the runtime's directory a files entry may not take.
	Reserved() []Reserved
}

// Launcher is a runtime whose program takes the harness from outside the checkout, so a
// home composed without links into the checkout reaches it too: the runtime renders
// what the program takes from outside into its directory in the home, such as a plugin
// or a configuration directory, and Template defines how to start the program on it. A
// runtime that does not implement it reads its harness through the links alone.
type Launcher interface {
	// Template is how the program is started on a home, see [Template].
	Template() Template
}

// CheckoutReader is a [Launcher] whose program reads part of a harness from the checkout alone,
// so that part does not reach a session on a home with no links into the checkout.
type CheckoutReader interface {
	// CheckoutParts are the parts it reads from the checkout alone, in the order a line lists
	// them: an entry kind, [Instructions], or [FilesKind] for the runtime's files entries.
	CheckoutParts() []string
}

// Instructions is the part of a harness that the root AGENTS.md of its home contains, in a
// [CheckoutReader]'s list.
const Instructions = "instructions"

// CheckoutOnly lists the parts of the composed harness res that rt reads from the checkout alone:
// each of [CheckoutReader.CheckoutParts] that the compose wrote. It is nil for a runtime that gets
// everything from the home.
func CheckoutOnly(rt Runtime, res *compose.Result) []string {
	reader, ok := rt.(CheckoutReader)
	if !ok {
		return nil
	}
	var parts []string
	for _, part := range reader.CheckoutParts() {
		wrote := part == Instructions && res.Instructions != "" ||
			slices.ContainsFunc(res.Entries, func(e compose.Entry) bool {
				if part == FilesKind {
					_, ok := FileFor(e, rt.Name())
					return ok
				}
				return e.Kind == part
			})
		if wrote {
			parts = append(parts, part)
		}
	}
	return parts
}

// AgentModel is a [Runtime] that writes the model id an agent's tier maps to into the
// agent's file. A runtime that does not implement it writes no model for a tier.
type AgentModel interface {
	// AgentEfforts are the effort values the runtime's agent file takes, nil for a
	// runtime that writes no effort into an agent.
	AgentEfforts() []string
}

// AloneModel is an [AgentModel] that writes the agents' tiers only into a home composed
// for it alone. One tier map serves every runtime of a home, so in a home composed for
// several runtimes its agents would get model ids meant for another runtime's provider.
type AloneModel interface {
	AgentModel
	// TiersAlone marks the runtime; it does nothing.
	TiersAlone()
}

// TierWriter is rt as an [AgentModel] and true when rt writes the agents' tiers in a home
// composed for runtimes: false for a runtime that writes none, and for an [AloneModel] in
// a home with more than one runtime.
func TierWriter(rt Runtime, runtimes []Runtime) (AgentModel, bool) {
	am, ok := rt.(AgentModel)
	if !ok {
		return nil, false
	}
	if _, alone := rt.(AloneModel); alone && len(runtimes) > 1 {
		return nil, false
	}
	return am, true
}

// TierFront returns an agent file with its tier written into the frontmatter keys model
// and effort, the form of an agent file that takes both: the mapped model id, and the
// entry's effort when it sets one, in place of the agent's. An agent whose tier has no
// map gets no model line, so it runs on the main model, and keeps its effort.
func TierFront(res *compose.Result, e compose.Entry, data []byte) []byte {
	t, ok := res.Tiers[e.Tier]
	if !ok {
		return module.SetFront(data, "model", "")
	}
	data = module.SetFront(data, "model", t.Model)
	if t.Effort != "" {
		data = module.SetFront(data, "effort", t.Effort)
	}
	return data
}

// AgentFront returns an agent file as the runtime rt that reads the file whole gets it:
// with its tier written as [TierFront] writes it, when the agent has one, without the
// frontmatter key paths, which qory reads and not every runtime accepts, with the
// frontmatter name set to the entry's name when the file has none, and, for a reviewer
// of a review session, see [IsReviewAgent], written so that it runs no command, as the
// [CommandGuard] rt writes it. Claude Code registers a plugin's agent by its frontmatter
// name, so a name other than the entry's would take the place of another agent: that is
// an error for every agent, the reviewer or not. It also returns an error for an agent
// whose frontmatter qory cannot read, for one that the CommandGuard rt stops, and for a
// reviewer when rt is no CommandGuard. Only Claude Code's agent files are written
// through it.
func AgentFront(rt Runtime, res *compose.Result, e compose.Entry, data []byte) ([]byte, error) {
	review := IsReviewAgent(res, e)
	kind := AgentFile
	if review {
		kind = ReviewerAgent
	}
	// SetFront gives data with a spaced fence a second frontmatter, so check first.
	if err := CheckFence(data, e.Path, kind); err != nil {
		return nil, err
	}
	src, err := SplitAgent(data, e.Path, kind)
	if err != nil {
		return nil, err
	}
	named, err := checkName(src.Keys, e)
	if err != nil {
		return nil, err
	}
	guard, ok := rt.(CommandGuard)
	if review && !ok {
		return nil, fmt.Errorf("Compose the reviewer agent %[1]s for a runtime that can deny it commands, then run again\n"+
			"  qory cannot write the reviewer agent %[1]s so that it runs no command", exports.HidePath(e.Path))
	}
	if ok {
		// Check the file as written, before the edits below change it.
		if err := guard.CheckAgent(AgentCheck{
			Data: data, Source: src, Path: e.Path, Name: e.Name,
			Review: review, ReviewSession: HasReviewSession(res),
		}); err != nil {
			return nil, err
		}
	}
	if e.Tier != "" {
		data = TierFront(res, e, data)
	}
	if e.Paths != nil {
		data = module.SetFront(data, "paths", "")
	}
	if review {
		return guard.WithoutCommands(data, e.Path, e.Name)
	}
	if !named {
		data = module.SetFront(data, "name", e.Name)
		if doc, err := module.ParseDocument(data, e.Path); err != nil || doc.Front["name"] != e.Name {
			file := AgentFile + " " + exports.HidePath(e.Path)
			return nil, &Edit{Do: "Fix the frontmatter", In: "of the", File: file,
				Cause: "qory cannot add name: " + exports.Value(e.Name, false) + " to the frontmatter of the " + file}
		}
	}
	return data, nil
}

// checkName returns an error when keys, the frontmatter of the agent e, sets a name other
// than the entry's, and reports whether it sets the entry's name.
func checkName(keys map[string]any, e compose.Entry) (bool, error) {
	v, ok := keys["name"]
	if !ok || v == nil {
		return false, nil
	}
	if s, isString := v.(string); isString && s == e.Name {
		return true, nil
	}
	return false, &Edit{Do: "Set name to " + exports.Value(e.Name, false), In: "in the", File: AgentFile + " " + exports.HidePath(e.Path), Then: ", or rename the file",
		Cause: "The frontmatter has name: " + exports.Value(fmt.Sprint(v), true) + ", and Claude Code registers an agent by that name, not by its file name"}
}

// Declarer is a runtime whose program reaches hosts of its own, such as its model
// endpoint, which no module declares. When the modules of a harness declare egress, the
// compose adds these to the report's union under the runtime's name, so a stack does not
// have to know the endpoint; when none declares, they are not needed, since the run's
// policy stands as it is.
type Declarer interface {
	// Egress are the hosts the program reaches, in the grammar of a module's egress key.
	Egress() []string
}

// Template is how a runtime's program is started on the harness in a home: the program,
// groups of arguments, and environment variables, each referring to the home's files
// through two placeholders, ${home} for the home and ${dir} for the runtime's directory
// in it. A runtime ships its own as the default, and the configuration's harness.launch
// key overrides any field of it. [LaunchFor] resolves one against a home.
type Template struct {
	// Command is the program, as found on the PATH or by its path.
	Command string
	// Args are the arguments in groups, such as a flag and its value. A group containing
	// a path under ${home} or ${dir} that the compose did not write, such as mcp.json
	// without a server, is left out whole, so a flag never refers to a file that is not
	// there.
	Args [][]string
	// Env are the variables set for the program, under the same rule as a group.
	Env map[string]string
}

// EnvSetter is a runtime whose program reads environment variables from a settings
// file. The variables a settings fragment sets there are the launch's, a default each,
// see [compose.Result.LaunchEnv], and the runtime writes them nowhere in the file.
type EnvSetter interface {
	// EnvAt is the target file and the key path under which a fragment sets variables.
	EnvAt() (file string, path []string)
}

// ModelChecker is an [EnvSetter] whose model variables, the model.overrides of its Forager
// descriptor, the compose also checks in places of the runtime's own, see [ModelCheck].
// Every runtime with model.overrides is checked in the places all share: a fragment's
// variables at [EnvSetter.EnvAt], the modules' exports, and the configuration's env and
// harness.launch.<runtime>.env.
type ModelChecker interface {
	EnvSetter
	// ModelCheck is the runtime's own data for the check.
	ModelCheck() ModelCheck
}

// ModelCheck is a runtime's own data for the check of its model variables. Each
// settings file is JSON, with the variables at [EnvSetter.EnvAt]'s key path; the user's
// file is named as EnvAt's file.
type ModelCheck struct {
	// Why is the refusal's last line.
	Why string
	// ConfigDir is the variable that sets the folder of the user's settings file; the
	// check refuses a value it cannot check.
	ConfigDir string
	// UserDir is that folder, from the user's home folder, when ConfigDir is unset.
	UserDir string
	// Checkout are the settings files the program reads in the checkout, from its root,
	// with / between the parts.
	Checkout []string
}

// Headless is a [Launcher] whose program runs one prompt with no terminal, writes the
// session's output to stdout and exits: how a run from a run code starts its workflow.
// A runtime that does not implement it has no headless start, and such a run of it
// stops before anything is fetched.
type Headless interface {
	// HeadlessArgs are the arguments after the launch's that run the skill or command of
	// kind, skills or commands, registered as name, with arg after it, and exit, with in,
	// a folder outside the checkout, readable to the program when it has a flag for that.
	// False for a kind the program runs by no name from a headless start.
	HeadlessArgs(kind, name, arg, in string) ([]string, bool)
}

// Titled is a [Runtime] with a name for people, such as Claude Code for claude.
type Titled interface {
	// Title is the program's name as a person reads it.
	Title() string
}

// TitleOf is rt's [Titled.Title], or its name for a runtime with none.
func TitleOf(rt Runtime) string {
	if t, ok := rt.(Titled); ok {
		return t.Title()
	}
	return rt.Name()
}

// HookTruster is a runtime whose program runs a home's hook in a run without a wall only
// when the home trusts it. A walled run binds every hook where the program runs it.
type HookTruster interface {
	// UntrustedHooks are the hooks of res, for a home at home, that the home does not
	// trust, so the program skips them in a run without a wall.
	UntrustedHooks(res *compose.Result, home string) []UntrustedHook
}

// UntrustedHook is a hook of [HookTruster.UntrustedHooks]: Hook is where the hook is in
// its settings file, as a person finds it there, and Reason is why the home does not
// trust it.
type UntrustedHook struct {
	Hook, Reason string
}

// HookStarter is a [Headless] runtime that starts the session of an agent hook, whose main
// agent is the hook's agent. A runtime that does not implement it starts no such session,
// and the hook is red.
type HookStarter interface {
	// HookArgs are the arguments after the launch's that run prompt with agent, the hook's
	// agent as the runtime registers it, as the main agent, and exit, with in as at
	// [Headless.HeadlessArgs].
	HookArgs(agent, prompt, in string) []string
}

// PromptReader is a [Headless] runtime that reads back the command at the start of the
// prompt of a run's arguments, in the form of its [Headless.HeadlessArgs]: how a run with
// no run code finds its workflow. A runtime that does not implement it has no such read.
type PromptReader interface {
	// PromptAddress is the registered name of the skill or command at the start of the
	// prompt in args, a run's arguments after --, in the form HeadlessArgs writes, also
	// with the prompt's words as separate arguments. False when the prompt starts with
	// no command.
	PromptAddress(args []string) (addr string, ok bool)
}

// Arity is how a runtime's CLI reads the words after a flag that takes a value, see
// [Flags]. The zero Arity is a flag that takes no value.
type Arity int

const (
	// One is a flag whose value is the next word, also a word that starts with -.
	One Arity = iota + 1
	// Many is a flag whose values are the next words up to the first flag, a word that
	// starts with - and is longer than -, so a prompt right after its values is one of them.
	Many
	// Optional is a flag whose value is the next word unless that word is a flag.
	Optional
	// Prompt is a flag whose value is the prompt.
	Prompt
)

// Flags is the flags of a runtime's CLI that take a value, each with its [Arity], so that
// qory reads a run's arguments as the CLI does. A flag that is not in Flags takes no
// value. A word is read as a flag of Flags in three forms:
//   - the whole word, such as --model or -m, with its values in the next words;
//   - --flag=value, with no value in the next words;
//   - a group of short flags, such as -abc: the first letter whose flag is in Flags
//     decides. As the last letter, it takes its values from the next words; before the
//     last letter, the rest of the word, after any =, is its value, as in -mx or -m=x.
//
// A Prompt flag with its value in the word has that value as the prompt.
type Flags map[string]Arity

// flagOf is the arity of the flag of f in word, in a form of [Flags], with inline true
// and the value when the value is in the word. Zero for a word with no flag of f.
func (f Flags) flagOf(word string) (arity Arity, value string, inline bool) {
	if a, ok := f[word]; ok {
		return a, "", false
	}
	if name, value, ok := strings.Cut(word, "="); ok && strings.HasPrefix(name, "--") {
		return f[name], value, f[name] != 0
	}
	if len(word) < 3 || word[0] != '-' || word[1] == '-' {
		return 0, "", false
	}
	for k := 1; k < len(word) && word[k] != '='; k++ {
		a, ok := f["-"+word[k:k+1]]
		switch {
		case !ok:
			continue
		case k == len(word)-1:
			return a, "", false
		}
		return a, strings.TrimPrefix(word[k+1:], "="), true
	}
	return 0, "", false
}

// isFlag is whether word is read as a flag: it starts with - and is longer than -.
func isFlag(word string) bool {
	return len(word) > 1 && word[0] == '-'
}

// After is the index of the word after args[i] and the values that the CLI reads for it,
// at most len(args): i+1 for a word that is no flag of f or has its value in it.
func (f Flags) After(args []string, i int) int {
	j := i + 1
	arity, _, inline := f.flagOf(args[i])
	if inline {
		return j
	}
	switch arity {
	case One, Prompt:
		j = i + 2
	case Optional:
		if j < len(args) && !isFlag(args[j]) {
			j++
		}
	case Many:
		for j < len(args) && !isFlag(args[j]) {
			j++
		}
	}
	return min(j, len(args))
}

// PromptCommand is the name after mark, such as / or $, in the first word of the prompt
// in args, read with the flags of a runtime's CLI: the value of a Prompt flag, the first
// argument that is no flag and no value of a flag, or the argument after --. The word
// ends at the first white space, such as a space, a tab or a line break. False when that
// word does not start with mark followed by a name, and when args have no prompt; a later
// word or argument is never read, so of two commands the first one counts.
func PromptCommand(args []string, mark string, flags Flags) (string, bool) {
	for i := 0; i < len(args); i = flags.After(args, i) {
		a := args[i]
		arity, value, inline := flags.flagOf(a)
		switch {
		case arity == Prompt && inline:
			return promptName(value, mark)
		case a == "--", arity == Prompt:
			if i+1 == len(args) {
				return "", false
			}
			return promptName(args[i+1], mark)
		case strings.HasPrefix(a, "-"):
			continue
		}
		return promptName(a, mark)
	}
	return "", false
}

// promptName is the name after mark in the first word of prompt, which ends at the first
// white space. False when that word does not start with mark followed by a name.
func promptName(prompt, mark string) (string, bool) {
	word := prompt
	if end := strings.IndexFunc(prompt, unicode.IsSpace); end >= 0 {
		word = prompt[:end]
	}
	if name, ok := strings.CutPrefix(word, mark); ok && name != "" {
		return name, true
	}
	return "", false
}

// Dispatcher is a [Launcher] whose launch arguments differ on a dispatched run, one
// given a run key, which works on a repository this machine does not trust. A runtime
// that does not implement it starts a dispatched run with the launch's arguments.
type Dispatcher interface {
	// DispatchedArgs are args, the launch's arguments, as a dispatched run passes them.
	DispatchedArgs(args []string) []string
}

// Walled is a [Launcher] whose launch arguments differ behind a wall, where the wall is
// the limit of what the program may change. A runtime that does not implement it starts
// a walled run with the launch's arguments.
type Walled interface {
	// WalledArgs are args, the launch's arguments, as a walled run passes them, or an
	// error when args set what a walled run takes from qory and Forager alone; the run
	// then stops before the launch. home is the composed harness home.
	WalledArgs(args []string, home string) ([]string, error)
}

// ArgsChecker is a [Launcher] whose launch arguments a run without a wall checks too. A
// walled run checks them in [Walled].
type ArgsChecker interface {
	// CheckArgs is an error when args, the launch's arguments, set what every run takes
	// from qory alone; the run then stops before the launch.
	CheckArgs(args []string) error
}

// SettingsInliner is a [Launcher] whose settings file a run passes to Forager as its
// JSON, read from the home by qory, after the home's check: Forager reads no file of
// the home. The flag takes a file or the JSON itself.
type SettingsInliner interface {
	// SettingsFlag is the launch's flag for the settings, such as --settings.
	SettingsFlag() string
}

// ReadGuard is a runtime that limits a run that only reads the checkout to
// [ReadPlaces]. A runtime with no ReadGuard gets no read rules from qory; the read-only
// mount of the checkout is the boundary. A [SettingsInliner] adds its guard by
// implementing the method in its package, with no change to shared code. A runtime that
// reads the rules from a file of its home writes that file in its walled home, as Codex
// does, which qory's code for that home calls.
type ReadGuard interface {
	// ReadSettings returns the runtime's rules for a run limited to p, which never edits
	// p.NoEdit, runs p.Commands and never p.Denied, reads p.Read and edits only p.Edit,
	// in as much of that as the runtime can state. For a [SettingsInliner], settings is the settings of the
	// harness as one JSON object, and the result is their JSON with the rules added and
	// every other key as it is; shown is the settings file as an error shows it, "" for
	// none. For a runtime that reads the rules from a file of its home, settings is nil
	// and the result is the file. The error starts with the fix.
	ReadSettings(settings map[string]any, shown string, p ReadPlaces) ([]byte, error)
}

// ReadPlaces are the places and commands of a run that only reads the checkout, which
// [ReadGuard.ReadSettings] limits its session to.
type ReadPlaces struct {
	// NoEdit are the folders that the session never edits, such as the checkout.
	NoEdit []string
	// Commands are the commands that the session may run, each the words that a command
	// line starts with, which the session may run with any arguments after them.
	Commands [][]string
	// Denied are the commands that the session may not run, each the words that a
	// command line starts with, from the read_denied_commands of the composed modules.
	Denied [][]string
	// Read are the folders that the session reads beside the checkout, in this order.
	Read []string
	// Edit are the folders of Read that the session edits too.
	Edit []string
}

// AgentHomer is a [Launcher] whose program reads its configuration directory from a
// variable. A walled run sets the variable to a new, empty folder inside the container,
// so nothing the image has there reaches the agent.
type AgentHomer interface {
	// AgentHomeVariable is the variable, such as CLAUDE_CONFIG_DIR.
	AgentHomeVariable() string
}

// HomePreparer is an [AgentHomer] whose program reads a file of its configuration
// directory at its start that a walled run writes, such as an approval that the program
// would ask the person for. A runtime that does not implement it starts on an empty
// directory.
type HomePreparer interface {
	AgentHomer
	// PrepareHome writes the file into home, the new, empty configuration directory in the
	// agent's container, right before the program starts. getenv reads the environment of
	// the agent's container. An error that is [fs.ErrExist] is for something in home that
	// PrepareHome did not write.
	PrepareHome(home string, getenv func(string) string) error
}

// TranscriptLinker is an [AgentHomer] whose program writes the transcripts of its
// sessions in a folder of its configuration directory. On a walled run, qory links that
// folder to the place where Forager binds the run's transcript folder, the runtime
// descriptor's resume.prefix below the agent's HOME, so the transcripts reach the
// machine and a continuation of a paused run resumes from them. A runtime that does not
// implement it gets no link.
type TranscriptLinker interface {
	AgentHomer
	// TranscriptFolder is the folder, relative to the configuration directory and with
	// no .. name, such as projects.
	TranscriptFolder() string
	// SavedResults lets the session read the files that the program saves its long tool
	// results in, inside the transcript folder: through the link, the program refuses
	// them. folder is where the program saves those of this session, relative to
	// [TranscriptLinker.TranscriptFolder], and launch is args, the launch's arguments,
	// with the ones that open it, for a program that starts in the folder cwd with its
	// configuration directory at home. id becomes the session's id when args give none.
	// launch is args and folder "" when folder is not known before the start.
	SavedResults(args []string, home, cwd, id string) (launch []string, folder string)
}

// HarnessHomeFile is the name of the file that has the path of the harness home, for a
// walled run of a runtime whose skills the run copies out of the harness home, as a
// walled Codex run does. The harness looks for its home in the folders above its skills,
// and finds none above a copy, so it reads the path in this file, which the run binds
// read-only beside the skills folder: the session can neither change nor replace it.
// [WriteHarnessHomeFile] writes the file, and [CheckFiles] refuses a module that ships
// it for any runtime.
const HarnessHomeFile = "qory-harness-home"

// WriteHarnessHomeFile writes [HarnessHomeFile] as a new file in dir, a folder on this
// machine that the session cannot write, and returns the file's path, which the run binds
// read-only at the name [HarnessHomeFile] beside the skills folder in the wall. The
// content is home and one line break: home is the path of the harness home as the
// session sees it, the value the session gets as QORY_HARNESS_HOME. The file has mode
// 0644 whatever the umask, so a session of any user reads it. A home that is no absolute
// path, or that has a line break, fails, and so does a write where anything is at the
// file's path already, a link included: the open follows no link.
func WriteHarnessHomeFile(dir, home string) (string, error) {
	if !filepath.IsAbs(home) || strings.ContainsAny(home, "\r\n") {
		// The fix has each place a line break comes from: --home, which also replaces
		// harness.home and the cache folder, and the name of the checkout's folder, which
		// is in the path of every home outside the checkout.
		return "", exports.Refuse("Give --home an absolute path, with no line break in it or in the checkout folder's name.",
			"A walled run writes the path of the harness home in one line of a file, and "+exports.Value(home, true)+" is not such a path.")
	}
	p := filepath.Join(dir, HarnessHomeFile)
	f, err := os.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_EXCL|openFlags, 0o644)
	if err == nil {
		_, err = f.WriteString(home + "\n")
		// OpenFile takes the umask off the mode. The first failure is the cause.
		if modeErr := f.Chmod(0o644); err == nil {
			err = modeErr
		}
		if closeErr := f.Close(); err == nil {
			err = closeErr
		}
	}
	if err != nil {
		return "", exports.Refuse("Check the disk of the file in the next line, then start the run again.",
			"The write of the file with the path of the harness home failed: "+strings.TrimSuffix(exports.HideError(err).Error(), ".")+".")
	}
	return p, nil
}

// LaunchEnv is the variables the harness sets when the runtime's program starts, beside
// the launch template's and QORY_HARNESS_HOME, see [compose.Result.LaunchEnv], with
// override the configuration's harness.launch.<runtime>, nil when it has none. A variable
// whose name the runtime's own template sets is left out: the template's value is fixed,
// see [LaunchFor]. A runtime without a launch template gets none.
func LaunchEnv(res *compose.Result, p Runtime, override *Template) ([]compose.Var, error) {
	if _, ok := p.(Launcher); !ok {
		return nil, nil
	}
	var file string
	var path []string
	if s, ok := p.(EnvSetter); ok {
		file, path = s.EnvAt()
	}
	vars, err := res.LaunchEnv(p.Name(), file, path...)
	if err != nil {
		return nil, err
	}
	own := ownEnv(p, override)
	out := vars[:0]
	for _, v := range vars {
		if _, ok := own[v.Name]; !ok {
			out = append(out, v)
		}
	}
	if len(out) == 0 {
		return nil, nil
	}
	return out, nil
}

// ownEnv is the variables of the runtime's own launch template, which are fixed and which
// no variable of the harness replaces; none when override's env replaces the template's,
// whose variables are then defaults the harness's layer over.
func ownEnv(p Runtime, override *Template) map[string]string {
	l, ok := p.(Launcher)
	if !ok || (override != nil && override.Env != nil) {
		return nil
	}
	return l.Template().Env
}

// DropEnv removes the key path where a fragment sets variables from a settings map, and
// each map on the way that is empty after it, so the file a runtime writes holds no
// variable of the harness.
func DropEnv(m map[string]any, path []string) {
	if len(path) == 0 {
		return
	}
	if len(path) == 1 {
		delete(m, path[0])
		return
	}
	sub, ok := m[path[0]].(map[string]any)
	if !ok {
		return
	}
	DropEnv(sub, path[1:])
	if len(sub) == 0 {
		delete(m, path[0])
	}
}

// Launch is a [Template] resolved against a home: what starts the program. Its
// environment is QORY_HARNESS_HOME, Fixed and Defaults, three sets with no name in two.
type Launch struct {
	// Command is the program.
	Command string
	// Args are the arguments, every placeholder replaced and every group containing a
	// missing path left out.
	Args []string
	// HarnessHome is the home, which the program gets as QORY_HARNESS_HOME.
	HarnessHome string
	// Fixed are the variables whose values are qory's own computations, NAME=value sorted
	// by name: the runtime's own template's, and nothing else.
	Fixed []string
	// Defaults are the variables whose values an author wrote, NAME=value sorted by name:
	// the configuration's env, the env of harness.launch, what a settings fragment sets,
	// and what the modules export. A placeholder in one is replaced and leaves it a
	// default.
	Defaults []string
}

// Env is the launch's whole environment, NAME=value: QORY_HARNESS_HOME first, then the
// fixed variables, then the defaults.
func (l Launch) Env() []string {
	out := []string{"QORY_HARNESS_HOME=" + l.HarnessHome}
	out = append(out, l.Fixed...)
	return append(out, l.Defaults...)
}

// LaunchFor resolves the runtime's launch template against home: the runtime's own, with
// every field the override sets in its place, and its environment with the harness's
// variables, harness, beside the template's. The runtime's own template variables are
// fixed, and a harness variable of the same name does not replace one. When the
// override's env replaced the runtime's, its variables are defaults and the harness's
// layer over them. Every harness variable is a default, a module's export included: what
// a report records of them fixes nothing.
// A runtime without a template is an error stating that its program reads the harness
// from the checkout alone, through the links a compose writes there.
func LaunchFor(p Runtime, home string, override *Template, harness []compose.Var) (Launch, error) {
	l, ok := p.(Launcher)
	if !ok {
		return Launch{}, fmt.Errorf("%s reads its harness from the checkout alone, through the links a compose with harness.links: checkout writes; qory renders no launch spec for it", p.Name())
	}
	t := l.Template()
	own := true
	if override != nil {
		if override.Command != "" {
			t.Command = override.Command
		}
		if override.Args != nil {
			t.Args = override.Args
		}
		if override.Env != nil {
			t.Env = override.Env
			own = false
		}
	}
	dir := filepath.Join(home, p.Name())
	out := Launch{Command: t.Command, HarnessHome: home}
	for _, group := range t.Args {
		words, ok := resolveWords(group, home, dir)
		if ok {
			out.Args = append(out.Args, words...)
		}
	}
	values := map[string]string{}
	fixed := map[string]bool{}
	for _, name := range sortedKeys(t.Env) {
		words, ok := resolveWords([]string{t.Env[name]}, home, dir)
		if !ok {
			continue
		}
		values[name], fixed[name] = words[0], own
	}
	for _, v := range harness {
		if _, ok := t.Env[v.Name]; own && ok {
			continue
		}
		values[v.Name], fixed[v.Name] = compose.ForHome(v.Value, home).(string), false
	}
	for _, name := range sortedKeys(values) {
		if fixed[name] {
			out.Fixed = append(out.Fixed, name+"="+values[name])
		} else {
			out.Defaults = append(out.Defaults, name+"="+values[name])
		}
	}
	return out, nil
}

// resolveWords replaces the placeholders in a group of words and reports whether every
// path a word names under the home is there. The path is what follows a placeholder to
// the end of the word, so "@${dir}/mcp.json" names mcp.json.
func resolveWords(group []string, home, dir string) ([]string, bool) {
	out := make([]string, len(group))
	for i, w := range group {
		for _, ph := range [][2]string{{"${dir}", dir}, {"${home}", home}} {
			if at := strings.Index(w, ph[0]+"/"); at >= 0 {
				path := ph[1] + w[at+len(ph[0]):]
				if _, err := os.Stat(path); err != nil {
					return nil, false
				}
			}
		}
		out[i] = strings.NewReplacer("${dir}", dir, "${home}", home).Replace(w)
	}
	return out, true
}

// sortedKeys lists a map's keys in order, so a launch's variables come out the same
// every time.
func sortedKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// CopyFile copies the file at src to dir/name through [WriteFile], for a runtime that
// passes a file it wrote to its program twice over, once in place and once in a plugin.
func CopyFile(src, dir, name string) error {
	data, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	return WriteFile(dir, name, data)
}

// WritePlugin writes the manifest a plugin in Claude Code's layout starts with, at
// dir/<manifestDir>/plugin.json, setting the plugin's name to [PluginName] with the
// stack's description, places the composed skills and commands under dir for the plugin's
// address, see [PluginAddress], and copies the agents with their references resolved the
// same way: Claude Code reads a plugin's agents directory by entry type and passes over a
// link there, where it follows one in a checkout's .claude/agents and a plugin's skills,
// so a linked agent registers nowhere and a copied one as <plugin>:<name>. An agent of a
// module the home holds a copy of is read the way the copy reads its files. rt is the
// runtime the agents are written for, see [AgentFront].
func WritePlugin(rt Runtime, res *compose.Result, dir, manifestDir string, extra map[string]any) error {
	if err := PlaceEntries(rt, res, dir, PluginAddress, "skills", "commands"); err != nil {
		return err
	}
	for _, e := range res.Entries {
		if e.Kind != "agents" {
			continue
		}
		data, err := readSource(res, e)
		if errors.Is(err, errLeftOut) {
			continue
		}
		if err != nil {
			return err
		}
		data, err = AgentFront(rt, res, e, []byte(res.Document(e, string(data), PluginAddress)))
		if err != nil {
			return err
		}
		if err := WriteFile(dir, filepath.Join("agents", e.Name+".md"), data); err != nil {
			return err
		}
	}
	manifest := map[string]any{"name": PluginName, "description": PluginDescription(res)}
	for k, v := range extra {
		manifest[k] = v
	}
	return WriteJSON(dir, filepath.Join(manifestDir, "plugin.json"), manifest)
}

// PluginName is the name a rendered plugin's manifest declares, the prefix a program puts
// before the plugin's agents, skills and commands: harness:reviewer for the agent,
// /harness:review for the skill. It is the same for every stack, so a launcher and its
// prompts can refer to a skill without knowing the stack. [PluginAddress] is the same
// fact as an [Address], and the one source of both the manifest and every name written
// for the plugin's path.
const PluginName = compose.PluginName

// CheckoutSkillRules are the Skill(harness:...) rules in permissions.allow of the
// settings/claude/settings.json fragments of the modules that a checkout adds to the
// stack it extends, [compose.Result.CheckoutFragments], as written, in module order, with
// no rule twice. A runtime keeps them beside the stack's allowed_skills.
func CheckoutSkillRules(res *compose.Result) []string {
	var out []string
	for _, fragment := range res.CheckoutFragments["claude"]["settings.json"] {
		perms, _ := fragment["permissions"].(map[string]any)
		allow, _ := perms["allow"].([]any)
		for _, rule := range allow {
			if s, ok := rule.(string); ok && strings.HasPrefix(s, "Skill("+PluginName+":") && !slices.Contains(out, s) {
				out = append(out, s)
			}
		}
	}
	return out
}

// PluginAddress is the address of a plugin named [PluginName]: every kind registers as
// harness:<name>.
var PluginAddress = Prefixed(PluginName)

// PluginDescription is a rendered plugin's description: the stack's, when it has one.
func PluginDescription(res *compose.Result) string {
	if res.Stack != nil && res.Stack.Description != "" {
		return res.Stack.Description
	}
	return "The harness qory composed for this checkout."
}

// runtimes holds every registered runtime by its target.runtime value.
var runtimes = map[string]Runtime{}

// Register adds a runtime, and the runtime package's init is the only caller. A second
// runtime of the same name replaces the first. The name joins [module.RuntimeFolders].
func Register(p Runtime) {
	runtimes[p.Name()] = p
	module.RegisterRuntime(p.Name())
}

// Lookup returns the runtime registered for a target.runtime value. The error for a name
// nothing registered lists the names that are.
func Lookup(name string) (Runtime, error) {
	p, ok := runtimes[name]
	if !ok {
		return nil, fmt.Errorf("runtime %s is not one this qory renders; runtimes: %s", accesskey.ShownName(name, true), strings.Join(Names(), ", "))
	}
	return p, nil
}

// Names lists the registered runtimes in alphabetical order.
func Names() []string {
	var names []string
	for n := range runtimes {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}

// SkillFolders are the folders, relative to a checkout, that rt's program reads skills
// from, as rt's links place them: the checkout path of the link to the home's skills,
// such as .agents/skills, or the skills folder under the link to the runtime's directory
// when the runtime reserves it for the skills, such as .claude/skills.
func SkillFolders(rt Runtime) []string {
	ownSkills := slices.ContainsFunc(rt.Reserved(), func(r Reserved) bool { return r.Path == "skills" && !r.Exact })
	var folders []string
	for _, l := range rt.Links(nil) {
		switch {
		case l.Home == "skills":
			folders = append(folders, l.Checkout)
		case l.Home == rt.Name() && ownSkills && !slices.Contains(l.Except, "skills"):
			folders = append(folders, l.Checkout+"/skills")
		}
	}
	return folders
}

// Composed reports the runtimes the home already contains, by the directories in it that
// are named after a registered runtime. It returns nothing when the home does not exist,
// which is the first compose of a checkout. A directory of any other name is ignored, so
// a home written by a qory build that renders more runtimes loses only what this build
// cannot render.
func Composed(home string) []Runtime {
	entries, err := os.ReadDir(home)
	if err != nil {
		return nil
	}
	var found []Runtime
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		if p, ok := runtimes[e.Name()]; ok {
			found = append(found, p)
		}
	}
	sort.Slice(found, func(i, j int) bool { return found[i].Name() < found[j].Name() })
	return found
}

// Build writes the composed home for one or more runtimes. It stages the tree with
// [BuildAt] in home with ".tmp" appended, discarding whatever that path contained, then
// removes the old home and renames the staging directory over it. A failure before the
// rename leaves the previous home as it was.
//
// Every runtime the home is to contain must be passed in one call, because the rename
// replaces the whole tree. A caller composing for one runtime passes the runtimes already
// in the home alongside it, which [Composed] reports, so that the links of a checkout
// composed for several runtimes keep resolving and stay current. Build with no runtime is
// an error.
func Build(res *compose.Result, home string, runtimes ...Runtime) error {
	if len(runtimes) == 0 {
		return errors.New("build needs at least one runtime")
	}
	return replaceHome(home, func(stage string) error { return BuildAt(res, stage, home, runtimes...) })
}

// replaceHome puts the tree that build writes into stage, a folder beside home, in place of
// home, see [Build].
func replaceHome(home string, build func(stage string) error) (err error) {
	if err := CheckHome(home); err != nil {
		return err
	}
	tmp := home + ".tmp"
	if err := os.RemoveAll(tmp); err != nil {
		return err
	}
	defer func() {
		if err != nil {
			_ = os.RemoveAll(tmp)
		}
	}()
	if err := build(tmp); err != nil {
		return err
	}
	if err := os.RemoveAll(home); err != nil {
		return err
	}
	return os.Rename(tmp, home)
}

// CheckHome refuses a home that [Build] does not write: a link, or anything that is not a
// folder, at the home or at the folder that holds it, as a [*ForeignPathError]. The qory
// directory and the home are qory's own, and a symlink at either, which a repository can
// commit, would carry the tree and the remove wherever it points. A path that does not
// exist yet is fine. CheckHome only reads, so a dry run calls it too.
func CheckHome(home string) error {
	for _, path := range []string{filepath.Dir(home), home} {
		if err := realDir(path); err != nil {
			return err
		}
	}
	return nil
}

// checkHookPath refuses a home whose path has a character that a shell reads between double
// quotes, ", $ or a backtick, when the settings of one of runtimes have hooks: a hook's
// command contains the path, and a shell would run a part of it, such as the $(id) of a
// worktree's folder feat$(id). A backslash stays: before any other character, a shell reads
// it as plain text there.
func checkHookPath(res *compose.Result, home string, runtimes []Runtime) error {
	last := strings.LastIndexAny(home, "\"$`")
	hooks := slices.ContainsFunc(runtimes, func(rt Runtime) bool {
		for _, file := range res.Settings[rt.Name()] {
			if _, ok := file["hooks"]; ok {
				return true
			}
		}
		return false
	})
	if last < 0 || !hooks {
		return nil
	}
	folder := home
	if end := strings.IndexByte(home[last:], filepath.Separator); end >= 0 {
		folder = home[:last+end]
	}
	return exports.Refuse("Move or rename the folder, so its path has no \", $ or `.",
		"The folder is "+exports.HidePath(folder)+".",
		"The harness has hooks, and a shell would run a part of this path as a command.",
		"For a worktree, use another folder name: git worktree move <folder> <new folder>.")
}

// BuildAt writes the composed tree into stage, addressed as home: the paths written into
// files, such as $QORY_HARNESS_HOME and a server's command, contain home, where the tree
// is read from, while the files themselves go under stage. [Build] stages beside the home
// and renames; a check stages elsewhere and compares. BuildAt links every module's
// directory as modules/<name>, links the shared skills and hooks for the bare address and
// writes AGENTS.md at the staging root with its references resolved the same way, since
// every checkout link reads them, push-checks.json beside it when a module declares a
// push check, [PushChecksFile], scope-checks.json when a module declares a scope check,
// [ScopeChecksFile], hooks.json when the checkout lists a workflow hook,
// [HooksFile], roles.json when the harness has a role, [RolesFile], and role-notes.json,
// [RoleNotesFile], then calls each runtime's Render for the subdirectory named after it and
// links the runtime's files entries into that subdirectory. Last, it sets the modes of the
// tree with [SetModes], so a home and a check's stage have the same modes. The links
// point at the modules by absolute path, so a tree staged anywhere contains the same
// links. A module the home holds a copy of, see [compose.Module.Copy], is copied in place
// of each link, and its modules/<name> comes first: a copy of one of its entries leaves
// out .git as the copy of the module does, so it is part of the module's copy, and the
// module's limit of 10,000 entries bounds each such copy.
//
// The files come after Render, so a files entry at a path Render wrote fails the build.
// [CheckFiles] refuses such an entry before a build, and the failure here is the check
// that a runtime's reserved table missed a path. A home whose path a shell could run in a
// hook's command fails it before the first write, see [checkHookPath].
func BuildAt(res *compose.Result, stage, home string, runtimes ...Runtime) error {
	if len(runtimes) == 0 {
		return errors.New("build needs at least one runtime")
	}
	if err := checkHookPath(res, home, runtimes); err != nil {
		return err
	}
	at := *res
	at.Home = home
	res = &at
	if err := buildShared(res, stage, home, Bare, "skills", "hooks"); err != nil {
		return err
	}
	for _, p := range runtimes {
		dir := filepath.Join(stage, p.Name())
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
		// An AloneModel in a home of several runtimes renders with no tier map, so its
		// agents get no model, see [TierWriter].
		r := res
		if _, alone := p.(AloneModel); alone && len(runtimes) > 1 && res.Tiers != nil {
			noTiers := *res
			noTiers.Tiers = nil
			r = &noTiers
		}
		if err := p.Render(r, dir, home); err != nil {
			return err
		}
		if err := linkFiles(res, p, dir); err != nil {
			return err
		}
	}
	// The paths of a module's copy may contain an access key secret.
	return exports.HideError(SetModes(stage))
}

// buildShared writes into stage the parts of a home that belong to no runtime: the modules,
// the entries of kinds, the instructions and the lists that the harness's scripts and qory
// read, see [BuildAt]. A reference in them is what addr returns.
func buildShared(res *compose.Result, stage, home string, addr Address, kinds ...string) error {
	if err := os.MkdirAll(stage, 0o755); err != nil {
		return err
	}
	if err := linkModules(res, stage); err != nil {
		return err
	}
	if err := PlaceEntries(nil, res, stage, addr, kinds...); err != nil {
		return err
	}
	if res.Instructions != "" {
		if err := WriteFile(stage, "AGENTS.md", []byte(res.Substitute(res.Instructions, addr))); err != nil {
			return err
		}
	}
	if err := writePushChecks(res, stage, home); err != nil {
		return err
	}
	if err := writeScopeChecks(res, stage, home); err != nil {
		return err
	}
	if err := writeHooks(res, stage); err != nil {
		return err
	}
	if err := writeRoles(res, stage); err != nil {
		return err
	}
	return writeRoleNotes(res, stage)
}

// SetModes gives every directory under root, root included, mode 0755, and every regular
// file 0644, or 0755 when its owner may run it, whatever the umask was. A link is not
// followed and keeps its target's mode, so a linked module keeps the modes of its source.
// In a walled run or a run whose harness is hidden every module is a copy, see
// [compose.Module.Copy].
func SetModes(root string) error {
	return filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if t := d.Type(); !t.IsDir() && !t.IsRegular() {
			return nil
		}
		return setMode(path, func(m fs.FileMode) (fs.FileMode, bool) {
			switch {
			case m.IsDir():
				return 0o755, true
			case m.IsRegular() && m&0o100 != 0:
				return 0o755, true
			case m.IsRegular():
				return 0o644, true
			}
			return 0, false
		})
	})
}

// setMode sets the file at path to the mode that want returns for the file's mode, its type
// bits included, when want returns true and that mode is another than the file's
// permission, setuid, setgid and sticky bits. The mode is set through a descriptor opened
// with O_NOFOLLOW, so a link that takes the file's place is an error of the open and its
// target keeps its mode. When the mode is already the one want returns, nothing is opened.
func setMode(path string, want func(fs.FileMode) (fs.FileMode, bool)) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if mode, ok := want(info.Mode()); !ok || mode == specialAndPerm(info.Mode()) {
		return nil
	}
	f, err := os.OpenFile(path, os.O_RDONLY|openFlags, 0)
	if err != nil {
		return err
	}
	defer f.Close()
	info, err = f.Stat()
	if err != nil {
		return err
	}
	mode, ok := want(info.Mode())
	if !ok || mode == specialAndPerm(info.Mode()) {
		return nil
	}
	return f.Chmod(mode)
}

// specialAndPerm is m's permission, setuid, setgid and sticky bits.
func specialAndPerm(m fs.FileMode) fs.FileMode {
	return m & (fs.ModePerm | fs.ModeSetuid | fs.ModeSetgid | fs.ModeSticky)
}

// PushChecksFile is the file at the root of a home with the push checks the modules
// declare, written only when a module declares one.
const PushChecksFile = "push-checks.json"

// PushChecks is the content of [PushChecksFile]: each check with its program's absolute
// path in the home.
type PushChecks struct {
	PushChecks []compose.PushCheck `json:"push_checks"`
}

// writePushChecks writes [PushChecksFile] into stage, with each program's path in home;
// nothing when no module declares a push check.
func writePushChecks(res *compose.Result, stage, home string) error {
	checks := res.PushChecksFor(home)
	if len(checks) == 0 {
		return nil
	}
	data, err := json.MarshalIndent(PushChecks{PushChecks: checks}, "", "  ")
	if err != nil {
		return err
	}
	return WriteFile(stage, PushChecksFile, append(data, '\n'))
}

// ScopeChecksFile is the file at the root of a home with the scope checks the modules
// declare, written only when a module declares one.
const ScopeChecksFile = "scope-checks.json"

// ScopeChecks is the content of [ScopeChecksFile]: the check of each plan type, with its
// program's absolute path in the home.
type ScopeChecks struct {
	ScopeChecks map[string]compose.ScopeCheck `json:"scope_checks"`
}

// writeScopeChecks writes [ScopeChecksFile] into stage, with each program's path in home;
// nothing when no module declares a scope check.
func writeScopeChecks(res *compose.Result, stage, home string) error {
	checks := res.ScopeChecksFor(home)
	if len(checks) == 0 {
		return nil
	}
	data, err := json.MarshalIndent(ScopeChecks{ScopeChecks: checks}, "", "  ")
	if err != nil {
		return err
	}
	return WriteFile(stage, ScopeChecksFile, append(data, '\n'))
}

// HooksFile is the file at the root of a home with the workflow hooks of the checkout's
// qory.yaml, written only when it lists one. The workflows' files do not change with it.
const HooksFile = "hooks.json"

// Hooks is the content of [HooksFile]: each workflow hook in the order of harness.hooks,
// a program by its path from the directory of qory.yaml.
type Hooks struct {
	Hooks []compose.Hook `json:"hooks"`
}

// writeHooks writes [HooksFile] into stage; nothing when the checkout lists no hook.
func writeHooks(res *compose.Result, stage string) error {
	if len(res.Hooks) == 0 {
		return nil
	}
	data, err := json.MarshalIndent(Hooks{Hooks: res.Hooks}, "", "  ")
	if err != nil {
		return err
	}
	return WriteFile(stage, HooksFile, append(data, '\n'))
}

// RolesFile is the file at the root of a home with the roles of the composed harness,
// for a script that starts the members of a group, written only when the harness has a
// role.
const RolesFile = "roles.json"

// Roles is the content of [RolesFile]: one row per role, and per member of a group role.
type Roles struct {
	Roles []RoleRow `json:"roles"`
}

// RoleRow is one row of [Roles]: a role and the agent that fills it.
type RoleRow struct {
	// Role is the role as a reference writes it, <kind>/<role>.
	Role string `json:"role"`
	// Agent is the name of the entry that fills the role, or one member of a group.
	Agent string `json:"agent"`
	// From is the layer that set the name: base, provides <module> or bind.
	From string `json:"from"`
	// Group marks a member of a group role.
	Group bool `json:"group,omitempty"`
	// Paths are the globs of a member's frontmatter paths, from the checkout root;
	// absent for a member without them, which reads every change, and for a single role.
	Paths []string `json:"paths,omitempty"`
}

// writeRoles writes [RolesFile] into stage: each role of res and each member of a group
// role, in the order of [compose.Result.Roles], a member the checkout's bind replaced
// left out; nothing when the harness has no role.
func writeRoles(res *compose.Result, stage string) error {
	var rows []RoleRow
	for _, r := range res.Roles {
		if r.Replaced {
			continue
		}
		row := RoleRow{Role: r.Role, Agent: r.Name, From: r.From, Group: r.Group}
		if r.Group {
			kind, _, _ := strings.Cut(r.Role, "/")
			for _, e := range res.Entries {
				if e.Kind == kind && e.Name == r.Name {
					row.Paths = e.Paths
				}
			}
		}
		rows = append(rows, row)
	}
	if len(rows) == 0 {
		return nil
	}
	data, err := json.MarshalIndent(Roles{Roles: rows}, "", "  ")
	if err != nil {
		return err
	}
	return WriteFile(stage, RolesFile, append(data, '\n'))
}

// RoleNotesFile is the file at the root of a home with the notes of the composed harness,
// for a script that attaches them to the start of an agent. It is always written, with an
// empty list when the harness has no note. It lists the notes by layer, 0 first, then by
// module in stack order, then by name within a module, the order in which the script
// picks the notes for a file. It is not the notes.json of a push check.
const RoleNotesFile = "role-notes.json"

// RoleNotes is the content of [RoleNotesFile].
type RoleNotes struct {
	Notes []RoleNoteRow `json:"notes"`
}

// RoleNoteRow is one row of [RoleNotes]: a skill that is a note.
type RoleNoteRow struct {
	// Name is the skill's name; the body is skills/<name>/SKILL.md in the home.
	Name string `json:"name"`
	// Roles are the roles the note is for, each <kind>/<role> as roles.json writes a role,
	// a group role such as agents/reviewers as written.
	Roles []string `json:"roles"`
	// Paths are the globs of the skill's frontmatter paths, from the checkout root, as
	// written.
	Paths []string `json:"paths"`
	// Module is the module the skill comes from.
	Module string `json:"module"`
	// Layer is 0 for a module of the checkout's qory.yaml, or of the stack composed when
	// it extends none, and 1 for a module of the base stack it extends.
	Layer int `json:"layer"`
}

// writeRoleNotes writes [RoleNotesFile] into stage: one row per note, in the order of
// [compose.Result.RoleNotes], and {"notes": []} when there is none.
func writeRoleNotes(res *compose.Result, stage string) error {
	rows := []RoleNoteRow{}
	for _, n := range res.RoleNotes() {
		rows = append(rows, RoleNoteRow{Name: n.Name, Roles: n.Roles, Paths: n.Paths, Module: n.Module, Layer: n.Layer})
	}
	data, err := json.MarshalIndent(RoleNotes{Notes: rows}, "", "  ")
	if err != nil {
		return err
	}
	return WriteFile(stage, RoleNotesFile, append(data, '\n'))
}

// Difference is one path at which two trees differ, as [Diff] reports it.
type Difference struct {
	// Path is the path relative to the trees' roots, with forward slashes.
	Path string
	// What is how the trees differ there: "changed" for a file whose bytes or executable
	// bit differ, "missing" for a path the first tree contains and the second does not,
	// "extra" for one only the second contains, "target" for a link pointing elsewhere,
	// and "kind" for a file where the other tree contains a directory or a link.
	What string
}

// Diff compares the tree at want with the tree at have and lists every path at which they
// differ, sorted by path. A link is compared by its target and not followed, a file by
// its bytes and its executable bit, and a directory in both trees is the same whatever it
// contains, since what it contains is compared on its own. A check renders the home again
// into a scratch directory and calls Diff with that as want and the home as have, so
// "missing" is a path a compose writes and "extra" one it removes. A root that does not
// exist is an empty tree.
//
// cache is the directory git sources are fetched to, "" for none. Two links whose targets
// are both inside it point into clones, one per commit, so they are compared by what they
// point at: the paths, the bytes, the executable bit and the kind of everything under
// the targets, with a clone's .git left out. A branch that moved to a commit whose
// module is the same then leaves the home up to date. A target that is not there differs.
func Diff(want, have, cache string) ([]Difference, error) {
	a, err := readTree(want)
	if err != nil {
		return nil, err
	}
	b, err := readTree(have)
	if err != nil {
		return nil, err
	}
	paths := map[string]bool{}
	for p := range a {
		paths[p] = true
	}
	for p := range b {
		paths[p] = true
	}
	var out []Difference
	for p := range paths {
		x, inA := a[p]
		y, inB := b[p]
		switch {
		case !inB:
			out = append(out, Difference{p, "missing"})
		case !inA:
			out = append(out, Difference{p, "extra"})
		case x.kind != y.kind:
			out = append(out, Difference{p, "kind"})
		case x.kind == "link" && x.body != y.body:
			same, err := sameClone(absTarget(want, p, x.body), absTarget(have, p, y.body), cache)
			if err != nil {
				return nil, err
			}
			if !same {
				out = append(out, Difference{p, "target"})
			}
		case x.kind == "file" && (x.body != y.body || x.exec != y.exec):
			out = append(out, Difference{p, "changed"})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out, nil
}

// absTarget is the absolute target of the link at key under root, whose target reads
// target.
func absTarget(root, key, target string) string {
	if filepath.IsAbs(target) {
		return filepath.Clean(target)
	}
	return filepath.Join(root, filepath.Dir(filepath.FromSlash(key)), target)
}

// sameClone reports whether a and b, two link targets, are both inside cache and hold the
// same content, as [Diff] compares a link into a clone. Each target and the cache are
// taken with every symlink resolved, so a target that reaches outside the cache through a
// link inside a clone is not inside it, and its content is never read. A target, or a
// cache, that is not there is not the same.
func sameClone(a, b, cache string) (bool, error) {
	if cache == "" {
		return false, nil
	}
	root, err := filepath.EvalSymlinks(cache)
	if err != nil {
		return false, nil
	}
	var trees []map[string]node
	for _, target := range []string{a, b} {
		real, err := filepath.EvalSymlinks(target)
		if err != nil || !below(real, root) {
			return false, nil
		}
		tree, err := contents(real)
		if err != nil || tree == nil {
			return false, err
		}
		trees = append(trees, tree)
	}
	return maps.Equal(trees[0], trees[1]), nil
}

// below reports whether path is below root, both without symlinks.
func below(path, root string) bool {
	rel, err := filepath.Rel(root, path)
	return err == nil && rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// contents records everything under root, a directory or a single file with no symlink
// in its path, keyed relative to root with forward slashes: a link by its target, never
// followed, a file by its bytes and whether it is executable. A .git directory is left
// out, since git tracks none and a clone's own is not content. A root that is not there
// is nil.
func contents(root string) (map[string]node, error) {
	if _, err := os.Lstat(root); errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	nodes := map[string]node{}
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && d.Name() == ".git" && path != root {
			return filepath.SkipDir
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		key := filepath.ToSlash(rel)
		switch {
		case d.Type()&fs.ModeSymlink != 0:
			target, err := os.Readlink(path)
			if err != nil {
				return err
			}
			nodes[key] = node{kind: "link", body: target}
		case d.IsDir():
			nodes[key] = node{kind: "dir"}
		default:
			info, err := d.Info()
			if err != nil {
				return err
			}
			data, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			kind := "file"
			if info.Mode()&0o111 != 0 {
				kind = "executable"
			}
			nodes[key] = node{kind: kind, body: string(data)}
		}
		return nil
	})
	return nodes, err
}

// node is one path of a tree as [readTree] records it: its kind, "dir", "link" or "file",
// the link's target or the file's bytes, and whether the file has an executable bit.
type node struct {
	kind string
	body string
	exec bool
}

// readTree records every path under root, links not followed, keyed relative to root
// with forward slashes, a file with its bytes and whether it is executable. A root that
// does not exist is an empty tree.
func readTree(root string) (map[string]node, error) {
	nodes := map[string]node{}
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			if path == root && errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			return err
		}
		if path == root {
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		key := filepath.ToSlash(rel)
		switch {
		case d.Type()&fs.ModeSymlink != 0:
			target, err := os.Readlink(path)
			if err != nil {
				return err
			}
			nodes[key] = node{kind: "link", body: target}
		case d.IsDir():
			nodes[key] = node{kind: "dir"}
		default:
			info, err := d.Info()
			if err != nil {
				return err
			}
			data, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			nodes[key] = node{kind: "file", body: string(data), exec: info.Mode()&0o111 != 0}
		}
		return nil
	})
	return nodes, err
}

// realDir refuses a path that exists and is not a real directory: a symlink or a file
// where qory keeps its own tree is a [*ForeignPathError], because qory writes through
// nothing it did not make. A path that does not exist yet is fine.
func realDir(path string) error {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		target, _ := os.Readlink(path)
		return &ForeignPathError{Path: path, Target: target}
	}
	if !info.IsDir() {
		return &ForeignPathError{Path: path}
	}
	return nil
}

// textWrittenFile is the refusal of a [WrittenPathError], with the entry's path and the
// module's name.
const textWrittenFile = "Remove `%s` from module %s.\n  qory writes a file at that path for this runtime, such as a settings fragment of a module."

// WrittenPathError is the refusal of a files entry at a path where the build already
// wrote a file for the runtime, or below such a file. [CheckFiles] refuses the paths of
// [Reserved] before the build, so the file is mostly one Render writes from a settings
// fragment, whose name the modules choose.
type WrittenPathError struct {
	// Path is the entry up to the file the build wrote, files/<runtime>/<path> as the
	// module spells it.
	Path string
	// Module is the name of the module that ships the entry.
	Module string
}

// Error is [textWrittenFile] with the path and the module.
func (e *WrittenPathError) Error() string {
	return fmt.Sprintf(textWrittenFile, accesskey.ShownName(e.Path, false), accesskey.ShownName(e.Module, false))
}

// writtenFile returns the [WrittenPathError] of e, a files entry whose directories, link
// or copy failed with err in root, the runtime's directory in the stage, when err says a
// file stands at the entry's path (it exists) or above it (not a directory). The path
// ends at the first segment where root has something other than a directory, or at the
// entry when there is none. Other errors pass through as err.
func writtenFile(root *os.Root, e compose.Entry, err error) error {
	if root == nil || !errors.Is(err, fs.ErrExist) && !errors.Is(err, syscall.ENOTDIR) {
		return err
	}
	segs := strings.Split(e.Name, "/")
	n := len(segs)
	for i := 2; i < len(segs); i++ {
		if info, lerr := root.Lstat(filepath.Join(segs[1:i]...)); lerr == nil && !info.IsDir() {
			n = i
			break
		}
	}
	return &WrittenPathError{Path: "files/" + strings.Join(segs[:n], "/"), Module: e.Module}
}

// linkFiles writes one symlink per files entry of the runtime at dir/<path>, pointing at
// the file in its module, or a copy of the file when the home holds a copy of the module,
// and creates the directories between. Every directory and link is made through a root at
// dir, so none lands through a link out of dir, such as a skill the home links to another
// module. A runtime whose Skips names the files kind gets
// none. A path the build already wrote, or a path below a file it wrote, is a
// [WrittenPathError]: [CheckFiles] refuses the [Reserved] paths before the build, and the
// build refuses a path Render wrote from a settings fragment.
func linkFiles(res *compose.Result, p Runtime, dir string) error {
	if contains(p.Skips(), FilesKind) {
		return nil
	}
	out := &stageRoot{dir: dir}
	defer out.Close()
	for _, e := range res.Entries {
		path, ok := FileFor(e, p.Name())
		if !ok {
			continue
		}
		name := filepath.FromSlash(path)
		root, err := out.get()
		if err == nil {
			err = root.MkdirAll(filepath.Dir(name), 0o755)
		}
		if err != nil {
			return writtenFile(root, e, fmt.Errorf("files/%s from module %s: %w", accesskey.ShownName(e.Name, false), accesskey.ShownName(e.Module, false), exports.HideError(err)))
		}
		if m, copied := moduleOf(res, e.Module); copied {
			if err := copyEntry(m, e.Path, root, name, nil, leftOut(res, m)); err != nil {
				return writtenFile(root, e, err)
			}
			continue
		}
		if err := root.Symlink(e.Path, name); err != nil {
			return writtenFile(root, e, fmt.Errorf("files/%s from module %s: %w", accesskey.ShownName(e.Name, false), accesskey.ShownName(e.Module, false), exports.HideError(err)))
		}
	}
	return nil
}

// FileFor returns the path under the runtime's directory a files entry lands at, such as
// "rules/nextjs-15.md" for the entry named "claude/rules/nextjs-15.md", and whether e is
// a files entry for the runtime. An entry of another kind or for another runtime is not.
func FileFor(e compose.Entry, runtime string) (string, bool) {
	if e.Kind != FilesKind {
		return "", false
	}
	rt, path, ok := strings.Cut(e.Name, "/")
	if !ok || rt != runtime {
		return "", false
	}
	return path, true
}

// The refusals of [harnessPath], with the entry's path up to the segment the harness
// reads, as files/<runtime>/<path> in the module's spelling, and the module's name.
const (
	textHarnessHomeFile = "Remove `%s` from module %s.\n  The harness takes the path of its home from a file of that name, so a module cannot ship one."
	textHarnessModules  = "Remove `%s` from module %s.\n  The harness takes a folder that has `modules/core/qory-module.yaml` as its home."
)

// harnessPath returns the number of segments of segs, a path under a runtime's
// directory, up to the first segment the harness reads when it looks for its home, and
// the refusal for it, or 0 and "" for a path the harness does not read. The harness reads
// [HarnessHomeFile] in the folder that has skills/, and every folder from the one that
// has skills/ upward, the first that has modules/core/qory-module.yaml. A folder of a
// runtime's directory at any depth can hold skills/, such as copilot's workspace/.github,
// so the segments match at any depth, and modules also at the top. Segments compare
// with [strings.EqualFold], as a disk that ignores case finds them.
func harnessPath(segs []string) (int, string) {
	for i, s := range segs {
		switch {
		case strings.EqualFold(s, HarnessHomeFile):
			return i + 1, textHarnessHomeFile
		case strings.EqualFold(s, "modules") && (i == 0 || len(segs) >= i+3 && strings.EqualFold(segs[i+1], "core") && strings.EqualFold(segs[i+2], "qory-module.yaml")):
			return i + 1, textHarnessModules
		}
	}
	return 0, ""
}

// reservedAt returns the number of segments of segs, a path under a runtime's directory,
// that r reserves, or 0 when r does not cover the path. Segments compare with
// [strings.EqualFold], as a disk that ignores case finds them: Settings.local.json is
// settings.local.json there.
func reservedAt(segs []string, r Reserved) int {
	rs := strings.Split(r.Path, "/")
	if len(segs) < len(rs) || r.Exact && len(segs) != len(rs) {
		return 0
	}
	for i, s := range rs {
		if !strings.EqualFold(segs[i], s) {
			return 0
		}
	}
	return len(rs)
}

// CheckFiles refuses a files entry whose first segment is no registered runtime, or whose
// path the harness reads when it looks for its home, see [harnessPath], or whose path the
// runtime reserves, and returns the first refusal in the result's order. Every entry is
// checked, for the target runtime or not, so a module shipping a wrong file is refused
// wherever it composes. The command module calls it right after the compose, before
// [Build].
//
// The refusal states the module and the entry as it sits in the module,
// files/<runtime>/<path>, and ends with the runtime's [Reserved] clause, or with the
// runtimes qory renders when the first segment is none of them. A [Reserved] with a
// Refusal is refused with that text.
func CheckFiles(res *compose.Result) error {
	for _, e := range res.Entries {
		if e.Kind != FilesKind {
			continue
		}
		segs := strings.Split(e.Name, "/")
		rt := segs[0]
		p, ok := runtimes[rt]
		if !ok {
			return fmt.Errorf("module %s ships files/%s, and %s is not a runtime qory renders; runtimes: %s", accesskey.ShownName(e.Module, false), accesskey.ShownName(e.Name, false), accesskey.ShownName(rt, false), strings.Join(Names(), ", "))
		}
		// shipped is the entry's path up to the end of n segments under the runtime's
		// directory, as the module spells it.
		shipped := func(n int) string {
			return accesskey.ShownName("files/"+strings.Join(segs[:1+n], "/"), false)
		}
		if n, text := harnessPath(segs[1:]); n > 0 {
			return fmt.Errorf(text, shipped(n), accesskey.ShownName(e.Module, false))
		}
		for _, r := range p.Reserved() {
			n := reservedAt(segs[1:], r)
			if n == 0 {
				continue
			}
			if r.Refusal != "" {
				return fmt.Errorf(r.Refusal, shipped(n), accesskey.ShownName(e.Module, false))
			}
			return fmt.Errorf("module %s ships files/%s, and %s", accesskey.ShownName(e.Module, false), accesskey.ShownName(e.Name, false), r.Why)
		}
	}
	return nil
}

// LinkInto makes the checkout at root read the home through the runtime's links, and
// returns what it passed over and what it replaced. Every link is relative, so a checkout
// that moves keeps them valid, and every link and the qory directory go into the
// clone-local exclude file, each link's line leaving the file with the link. home is the
// composed tree under that qory directory.
//
// A link to a file is one symlink. A link to a directory is a real directory in the
// checkout containing one symlink per entry of the home's directory, a file or a
// directory such as .claude/skills, so the checkout's own files there stay:
// .claude/settings.local.json beside qory's .claude/settings.json. A symlink qory wrote
// at the directory's path is removed and the directory made; a directory the home leaves
// empty gets no directory and no link.
//
// A path containing something qory did not write is a [*ForeignPathError] for a hard link
// and is passed over for a soft one, and so is a path behind a directory the checkout
// links elsewhere, such as a committed .github symlink, since nothing there is qory's.
// With force, a tracked and unmodified file or directory of the checkout is removed first
// and its path recorded, for either kind of link; anything untracked or modified is
// refused, because git checkout -- cannot restore it.
//
// LinkInto also removes what a previous compose linked and this one does not: a link the
// runtime does not request, such as AGENTS.override.md when the compose produces no
// instructions, a file inside a linked directory the home does not have, and a link the
// runtime wrote for a files entry the compose does not contain, such as
// .github/instructions/web.instructions.md, which Links with a nil result cannot list.
// For the last, LinkInto walks the checkout directories the runtime's links stand in,
// such as .github, and removes every symlink into the runtime's directory in the home
// that the current links do not request, then each directory that is left empty. It
// removes only links that point into the qory directory. It stops at the first error, so
// the links before it are already written.
func LinkInto(p Runtime, res *compose.Result, root, home string, force bool) (Linked, error) {
	var out Linked
	if err := exclude(root, "/"+checkout.Dir); err != nil {
		return out, err
	}
	out.Excluded = append(out.Excluded, "/"+checkout.Dir)
	current := p.Links(res)
	for _, l := range current {
		src := filepath.Join(home, l.Home)
		info, err := os.Stat(src)
		if err != nil {
			return out, err
		}
		path := filepath.Join(root, l.Checkout)
		if err := inside(root, path); err != nil {
			if l.Soft {
				out.Skipped = append(out.Skipped, l.Checkout)
				continue
			}
			return out, err
		}
		if !info.IsDir() {
			if err := link(root, path, src, l, force, &out); err != nil {
				return out, err
			}
			continue
		}
		skip, err := clearForDir(root, path, l, force, &out)
		if err != nil {
			return out, err
		}
		if skip {
			continue
		}
		children, err := os.ReadDir(src)
		if err != nil {
			return out, err
		}
		keep := map[string]bool{}
		for _, c := range children {
			if contains(l.Except, c.Name()) {
				continue
			}
			keep[c.Name()] = true
			child := Link{Checkout: l.Checkout + "/" + c.Name(), Soft: l.Soft}
			if err := link(root, filepath.Join(path, c.Name()), filepath.Join(src, c.Name()), child, force, &out); err != nil {
				return out, err
			}
		}
		if err := prune(root, path, keep); err != nil {
			return out, err
		}
	}
	for _, l := range p.Links(nil) {
		if asksFor(current, l.Checkout) {
			continue
		}
		path := filepath.Join(root, l.Checkout)
		if err := inside(root, path); err != nil {
			continue
		}
		if err := prune(root, path, nil); err != nil {
			return out, err
		}
	}
	if _, err := takeBack(p, root, current); err != nil {
		return out, err
	}
	return out, nil
}

// takeBack removes the runtime's links that current does not ask for from the checkout
// directories the runtime's declared links stand in, such as .github for copilot, and
// returns their checkout paths. A link is the runtime's when it is a relative symlink
// resolving into the runtime's directory in the home, which is where the links of files
// entries point and no other runtime's link does. A link at a current link's path, or
// inside a current directory link, stays. A directory a removal left empty is removed,
// up to and including the one walked. A symlink is never followed, so nothing behind a
// directory the checkout links elsewhere is touched. With no current links, every such
// link goes, which is what [Unlink] asks for.
func takeBack(p Runtime, root string, current []Link) ([]string, error) {
	qoryDir, err := realQoryDir(root)
	if err != nil {
		return nil, nil
	}
	prefix := filepath.Join(qoryDir, "harness", p.Name()) + string(filepath.Separator)
	var removed []string
	for _, dir := range nestedDirs(p.Links(nil)) {
		path := filepath.Join(root, dir)
		info, err := os.Lstat(path)
		if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			continue
		}
		if err := takeBackIn(root, path, prefix, current, &removed); err != nil {
			return removed, err
		}
	}
	return removed, nil
}

// takeBackIn is [takeBack] for one real directory, appending each removed link's checkout
// path to removed.
func takeBackIn(root, dir, prefix string, current []Link, removed *[]string) error {
	items, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	before := len(*removed)
	for _, it := range items {
		path := filepath.Join(dir, it.Name())
		if it.IsDir() {
			if err := takeBackIn(root, path, prefix, current, removed); err != nil {
				return err
			}
			continue
		}
		if it.Type()&os.ModeSymlink == 0 {
			continue
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if asksForOrHolds(current, rel) {
			continue
		}
		target, err := linkTarget(path)
		if err != nil {
			return err
		}
		if !strings.HasPrefix(target, prefix) {
			continue
		}
		own, err := unlinkOwn(root, path)
		if err != nil {
			return err
		}
		if own {
			*removed = append(*removed, rel)
		}
	}
	if len(*removed) > before {
		_ = os.Remove(dir)
	}
	return nil
}

// asksForOrHolds reports whether the links hold one at the checkout path or one whose
// directory the path is inside, such as .github/agents for .github/agents/reviewer.agent.md.
func asksForOrHolds(links []Link, path string) bool {
	for _, l := range links {
		if l.Checkout == path || strings.HasPrefix(path, l.Checkout+"/") {
			return true
		}
	}
	return false
}

// nestedDirs lists, sorted and once each, the first path segment of every link that stands
// inside a directory of the checkout, such as .github for .github/agents; a link at the
// checkout root, such as AGENTS.md or .claude, names none.
func nestedDirs(links []Link) []string {
	seen := map[string]bool{}
	var dirs []string
	for _, l := range links {
		first, _, ok := strings.Cut(l.Checkout, "/")
		if !ok || seen[first] {
			continue
		}
		seen[first] = true
		dirs = append(dirs, first)
	}
	sort.Strings(dirs)
	return dirs
}

// link writes one symlink at path pointing at src, relative, and excludes it. What stands
// at path decides: a link qory wrote is replaced; a foreign path is replaced under force
// when git can restore it, else passed over for a soft link and an error for a hard one.
func link(root, path, src string, l Link, force bool, out *Linked) error {
	err := removeOwnLink(root, path)
	var foreign *ForeignPathError
	if errors.As(err, &foreign) {
		switch {
		case force:
			reason, err := checkout.Restorable(root, path)
			if err != nil {
				return err
			}
			if reason != "" {
				return &ForeignPathError{Path: path, Reason: reason}
			}
			if err := os.RemoveAll(path); err != nil {
				return err
			}
			out.Replaced = append(out.Replaced, l.Checkout)
		case l.Soft:
			out.Skipped = append(out.Skipped, l.Checkout)
			return nil
		default:
			return err
		}
	} else if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	target, err := filepath.Rel(filepath.Dir(path), src)
	if err != nil {
		return err
	}
	if err := os.Symlink(target, path); err != nil {
		return err
	}
	line := excludePattern(l.Checkout)
	if err := exclude(root, line); err != nil {
		return err
	}
	out.Excluded = append(out.Excluded, line)
	return nil
}

// clearForDir makes room for a real directory at path. A directory already there, the
// checkout's own, is left for the links to go into. A symlink qory wrote there is removed.
// A symlink qory did not write, or a file, is foreign and follows the rules of [link]:
// replaced under force when git can restore it, passed over for a soft link, which
// clearForDir reports as skip, and a [*ForeignPathError] for a hard one.
func clearForDir(root, path string, l Link, force bool, out *Linked) (skip bool, err error) {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if info.IsDir() {
		return false, nil
	}
	err = removeOwnLink(root, path)
	if info.Mode()&os.ModeSymlink == 0 {
		err = &ForeignPathError{Path: path}
	}
	var foreign *ForeignPathError
	if !errors.As(err, &foreign) {
		return false, err
	}
	switch {
	case force:
		reason, err := checkout.Restorable(root, path)
		if err != nil {
			return false, err
		}
		if reason != "" {
			return false, &ForeignPathError{Path: path, Reason: reason}
		}
		if err := os.RemoveAll(path); err != nil {
			return false, err
		}
		out.Replaced = append(out.Replaced, l.Checkout)
		return false, nil
	case l.Soft:
		out.Skipped = append(out.Skipped, l.Checkout)
		return true, nil
	default:
		return false, err
	}
}

// inside checks that no directory between root and path is a symlink, so a link is
// written, pruned or removed where the checkout is and not wherever a repository's own
// .github symlink points. The first symlink found is a [*ForeignPathError].
func inside(root, path string) error {
	rel, err := filepath.Rel(root, filepath.Dir(path))
	if err != nil {
		return err
	}
	dir := root
	for _, part := range strings.Split(rel, string(filepath.Separator)) {
		if part == "." || part == "" {
			continue
		}
		dir = filepath.Join(dir, part)
		info, err := os.Lstat(dir)
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			target, _ := os.Readlink(dir)
			return &ForeignPathError{Path: dir, Target: target, Above: true}
		}
	}
	return nil
}

// asksFor reports whether the links hold one at the checkout path.
func asksFor(links []Link, path string) bool {
	for _, l := range links {
		if l.Checkout == path {
			return true
		}
	}
	return false
}

// prune removes what qory wrote at path that the compose no longer asks for: a symlink
// into the qory directory, or, in a real directory, every such symlink whose name keep does
// not hold, and then the directory itself when nothing is left in it. Anything else at path
// or inside it is left alone, and a path that does not exist is nothing to prune.
func prune(root, path string, keep map[string]bool) error {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !info.IsDir() {
		_, err := unlinkOwn(root, path)
		return err
	}
	items, err := os.ReadDir(path)
	if err != nil {
		return err
	}
	removed := 0
	for _, it := range items {
		if keep[it.Name()] {
			continue
		}
		own, err := unlinkOwn(root, filepath.Join(path, it.Name()))
		if err != nil {
			return err
		}
		if own {
			removed++
		}
	}
	if removed > 0 {
		_ = os.Remove(path)
	}
	return nil
}

// Unlink removes the runtime's links that qory wrote and returns their checkout paths as
// the runtime declares them: ".claude" once for the links inside it. A link that one of
// the others also declares, such as .agents/skills or AGENTS.md, is left for it, which is
// how one runtime leaves a checkout composed for several. A directory the links left
// empty, .claude itself or a parent such as .agents, is removed too, and a directory
// nothing was removed from is left as it was.
//
// Anything else at a link's path is not qory's to remove: a hard link's path fails, and a
// soft link's path is left alone, which is how a checkout's own AGENTS.md survives.
// Inside a linked directory only the symlinks into the qory directory go, so
// .claude/settings.local.json stays and so does the directory containing it. A link the
// runtime wrote for a files entry, which Links with a nil result cannot list, goes the
// way [LinkInto] removes one and is returned by its own path, such as
// .github/instructions/web.instructions.md. Each removed link's line leaves the
// clone-local exclude file with it. Unlink leaves the home for the caller to remove, and
// the qory directory's own line with it, through [RemoveExclude].
func Unlink(p Runtime, root string, others ...Runtime) ([]string, error) {
	shared := map[string]bool{}
	for _, o := range others {
		for _, l := range o.Links(nil) {
			shared[l.Checkout] = true
		}
	}
	var removed []string
	for _, l := range p.Links(nil) {
		if shared[l.Checkout] {
			continue
		}
		path := filepath.Join(root, l.Checkout)
		if err := inside(root, path); err != nil {
			// A symlinked parent is the checkout's own; what lies behind it is not
			// qory's to remove.
			continue
		}
		info, err := os.Lstat(path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return removed, err
		}
		if info.IsDir() {
			n, err := removeOwnLinks(root, path)
			if err != nil {
				return removed, err
			}
			if n == 0 {
				continue
			}
			removed = append(removed, l.Checkout)
			_ = os.Remove(path)
		} else {
			if err := removeOwnLink(root, path); err != nil {
				if l.Soft {
					continue
				}
				return removed, err
			}
			if err := unexclude(root, excludePattern(l.Checkout)); err != nil {
				return removed, err
			}
			removed = append(removed, l.Checkout)
		}
		if parent := filepath.Dir(path); parent != root {
			_ = os.Remove(parent)
		}
	}
	files, err := takeBack(p, root, nil)
	removed = append(removed, files...)
	return removed, err
}

// LinkModules writes the links a stack requests to its modules: for every module with a
// Link, a hard link at root/<Link> pointing, relative, at home/modules/<name>, under the
// rules of a hard file link of [LinkInto]: a path qory did not write is a
// [*ForeignPathError], and so is a symlinked parent, or replaced under force when git can
// restore it, with its path recorded; anything untracked or modified is refused with the
// reason git returns. The link is hard because permission rules and scripts refer to the
// path. Every link written is listed in the clone-local exclude file. LinkModules then
// removes the links of previous, the names a previous compose linked, that no module
// links now, when qory wrote them; a name that now contains something else is left alone.
//
// Before it writes anything, a Link at a path a registered runtime links, or at the qory
// directory, is refused with an error that states the runtime, because a module link
// there takes the place of the runtime's link.
func LinkModules(res *compose.Result, root, home string, previous []string, force bool) (Linked, error) {
	var out Linked
	for _, l := range res.Modules {
		if l.Link == "" {
			continue
		}
		if err := moduleLinkFree(l.Link); err != nil {
			return out, err
		}
	}
	current := map[string]bool{}
	for _, l := range res.Modules {
		if l.Link == "" {
			continue
		}
		current[l.Link] = true
		src := filepath.Join(home, "modules", l.Name)
		if _, err := os.Stat(src); err != nil {
			return out, err
		}
		path := filepath.Join(root, l.Link)
		hard := Link{Checkout: l.Link, Home: "modules/" + l.Name}
		if err := inside(root, path); err != nil {
			return out, err
		}
		if err := link(root, path, src, hard, force, &out); err != nil {
			return out, err
		}
	}
	for _, name := range previous {
		if current[name] {
			continue
		}
		path := filepath.Join(root, name)
		if err := inside(root, path); err != nil {
			continue
		}
		if _, err := unlinkOwn(root, path); err != nil {
			return out, err
		}
	}
	return out, nil
}

// moduleLinkFree refuses a module link name that a registered runtime links or that is the
// qory directory.
func moduleLinkFree(name string) error {
	if name == checkout.Dir {
		return fmt.Errorf("link %s is qory's directory", name)
	}
	for _, rt := range Names() {
		for _, l := range runtimes[rt].Links(nil) {
			if l.Checkout == name {
				return fmt.Errorf("link %s is where the %s runtime links %s", name, rt, l.Checkout)
			}
		}
	}
	return nil
}

// UnlinkModules removes the module links of the names in links that qory wrote, each with
// its exclude line, and returns the names it removed. A name containing anything else, or
// nothing, is passed over and no error.
func UnlinkModules(root string, links []string) ([]string, error) {
	var removed []string
	for _, name := range links {
		path := filepath.Join(root, name)
		if err := inside(root, path); err != nil {
			continue
		}
		own, err := unlinkOwn(root, path)
		if err != nil {
			return removed, err
		}
		if own {
			removed = append(removed, name)
		}
	}
	return removed, nil
}

// modulesPrefix is what the target of a module link starts with, from the checkout root:
// the qory directory, the home and its modules directory.
var modulesPrefix = filepath.Join(checkout.Dir, "harness", "modules") + string(filepath.Separator)

// UnlinkModuleLinks removes every module link in the checkout root without the report
// that lists them, which is how a remove works after rm -rf .qory. It reads the root's
// own entries and takes each symlink whose relative target, cleaned, is under
// .qory/harness/modules, under the rules of [UnlinkModules], each with its exclude line,
// and returns the names removed in sorted order. A symlink to anywhere else, an absolute
// one, and a link inside a directory stay.
func UnlinkModuleLinks(root string) ([]string, error) {
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil, err
	}
	var removed []string
	for _, e := range entries {
		if e.Type()&os.ModeSymlink == 0 {
			continue
		}
		path := filepath.Join(root, e.Name())
		target, err := os.Readlink(path)
		if err != nil {
			return removed, err
		}
		if filepath.IsAbs(target) || !strings.HasPrefix(filepath.Clean(target), modulesPrefix) {
			continue
		}
		own, err := unlinkOwn(root, path)
		if err != nil {
			return removed, err
		}
		if own {
			removed = append(removed, e.Name())
		}
	}
	sort.Strings(removed)
	return removed, nil
}

// removeOwnLinks removes every symlink into the checkout's qory directory inside dir, with
// its exclude line, and returns how many it removed. Files, directories and other links
// stay.
func removeOwnLinks(root, dir string) (int, error) {
	items, err := os.ReadDir(dir)
	if err != nil {
		return 0, err
	}
	n := 0
	for _, it := range items {
		own, err := unlinkOwn(root, filepath.Join(dir, it.Name()))
		if err != nil {
			return n, err
		}
		if own {
			n++
		}
	}
	return n, nil
}

// unlinkOwn removes path when it is a link qory wrote into this checkout, takes its line
// out of the exclude file, and reports whether it did. Anything else at path, or nothing,
// is left alone and reads as false.
func unlinkOwn(root, path string) (bool, error) {
	own, err := ownLink(root, path)
	if err != nil || !own {
		return false, err
	}
	if err := os.Remove(path); err != nil {
		return false, err
	}
	line, err := excludeLine(root, path)
	if err != nil {
		return false, err
	}
	return true, unexclude(root, line)
}

// excludeLine is the exclude file's line for path: a slash and the path relative to
// root, with forward slashes, the way [exclude] writes a link's line.
func excludeLine(root, path string) (string, error) {
	rel, err := filepath.Rel(root, path)
	if err != nil {
		return "", err
	}
	return excludePattern(filepath.ToSlash(rel)), nil
}

// excludePattern is the exclude file's line for the checkout path rel, with forward
// slashes: anchored at the root by its slash, and with every character an exclude
// pattern reads as a wildcard or an escape, and a trailing space, escaped, so the line
// excludes that path and no other.
func excludePattern(rel string) string {
	var b strings.Builder
	b.WriteString("/")
	for i, r := range rel {
		if strings.ContainsRune(`\*?[`, r) || r == ' ' && i == len(rel)-1 {
			b.WriteByte('\\')
		}
		b.WriteRune(r)
	}
	return b.String()
}

// OpenFlags are the flags that keep a read of a checkout's file from following a link at
// its path, waiting on a pipe there, or making it the terminal of the process.
const OpenFlags = openFlags

// OwnLink is [ownLink], for a caller that leaves qory's links out of a commit.
func OwnLink(root, path string) (bool, error) { return ownLink(root, path) }

// ownLink reports whether path is a link qory wrote into this checkout: a relative symlink
// that resolves, from the directory it really stands in, into the checkout's own qory
// directory. A link into another checkout's qory directory, reached through a symlinked
// parent say, is not qory's here. A path that does not exist reads as not qory's. A qory
// directory that is gone, after rm -rf .qory say, still has its place under the resolved
// root, so the links left dangling are still qory's and a remove takes them.
func ownLink(root, path string) (bool, error) {
	resolved, err := linkTarget(path)
	if err != nil || resolved == "" {
		return false, err
	}
	qoryDir, err := realQoryDir(root)
	if err != nil {
		return false, nil
	}
	return resolved == qoryDir || strings.HasPrefix(resolved, qoryDir+string(filepath.Separator)), nil
}

// linkTarget is where the relative symlink at path points: its target joined to the
// directory it really stands in, every symlink above resolved, and cleaned. It is "" for
// a path that does not exist, is not a symlink, holds an absolute target, or stands in a
// directory that cannot be resolved.
func linkTarget(path string) (string, error) {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if info.Mode()&os.ModeSymlink == 0 {
		return "", nil
	}
	target, err := os.Readlink(path)
	if err != nil {
		return "", err
	}
	if filepath.IsAbs(target) {
		return "", nil
	}
	parent, err := filepath.EvalSymlinks(filepath.Dir(path))
	if err != nil {
		return "", nil
	}
	return filepath.Clean(filepath.Join(parent, target)), nil
}

// realQoryDir is the checkout's qory directory with every symlink above it resolved, the
// form a link's resolved target takes. When the directory does not exist, it is the
// resolved root joined with [checkout.Dir]. Any other failure to resolve it is an error.
func realQoryDir(root string) (string, error) {
	dir := checkout.QoryDir(root)
	if _, err := os.Lstat(dir); errors.Is(err, os.ErrNotExist) {
		resolved, err := filepath.EvalSymlinks(root)
		if err != nil {
			return "", err
		}
		return filepath.Clean(filepath.Join(resolved, checkout.Dir)), nil
	}
	return filepath.EvalSymlinks(dir)
}

// removeOwnLink removes path when it is a link qory wrote into this checkout. A path that
// does not exist is nothing to remove and no error. A regular file, a directory, or a
// link pointing elsewhere is a [*ForeignPathError] naming what stands in the way, and it
// is the check that keeps a render from eating a repository's own files.
func removeOwnLink(root, path string) error {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink == 0 {
		return &ForeignPathError{Path: path}
	}
	own, err := ownLink(root, path)
	if err != nil {
		return err
	}
	if !own {
		target, _ := os.Readlink(path)
		return &ForeignPathError{Path: path, Target: target}
	}
	return os.Remove(path)
}

// exclude appends one line to the checkout's clone-local exclude file, once. A checkout
// outside git has no such file, and then there is nothing to exclude and no error. For a
// checkout of [WithNoGit] it is [ExcludeWithNoGit].
func exclude(root, line string) error {
	if gitless(root) {
		return ExcludeWithNoGit(root, line)
	}
	file, err := checkout.ExcludeFile(root)
	if file == "" || err != nil {
		return err
	}
	data, err := readExclude(file)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	for _, l := range strings.Split(string(data), "\n") {
		if strings.TrimSpace(l) == line {
			return nil
		}
	}
	text := string(data)
	if text != "" && !strings.HasSuffix(text, "\n") {
		text += "\n"
	}
	return writeExclude(file, text+line+"\n")
}

// readExclude reads the exclude file, never through a link at its path: a link there is
// refused, so the file it leads to, a key say, is never copied into the exclude file,
// and so is anything that is not a regular file, before it is opened, so no device or
// socket there is ever opened. The file is opened without following a link and without
// becoming a terminal's, and the file opened must be a regular one. No file is
// [os.ErrNotExist].
func readExclude(file string) ([]byte, error) {
	if info, err := os.Lstat(file); err != nil {
		return nil, err
	} else if info.Mode()&os.ModeSymlink != 0 {
		target, _ := os.Readlink(file)
		return nil, fmt.Errorf("%s is a link to %s; qory reads the exclude file only when it is no link", hostgit.Shown(file), hostgit.Shown(target))
	} else if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not a regular file; qory reads the exclude file only when it is one", hostgit.Shown(file))
	}
	f, err := os.OpenFile(file, os.O_RDONLY|openFlags, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not a regular file; qory reads the exclude file only when it is one", hostgit.Shown(file))
	}
	return io.ReadAll(f)
}

// writeExclude writes the exclude file with text: into the folder that holds it, which
// is no link, through a new temporary file beside it renamed into place, so a link at
// the file is replaced and never written through.
func writeExclude(file, text string) error {
	dir := filepath.Dir(file)
	if info, err := os.Lstat(dir); err == nil && info.Mode()&os.ModeSymlink != 0 {
		target, _ := os.Readlink(dir)
		return fmt.Errorf("%s is a link to %s; qory writes the exclude file only in a folder that is no link", hostgit.Shown(dir), hostgit.Shown(target))
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".exclude.*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	_, err = f.WriteString(text)
	if err == nil {
		err = f.Chmod(0o644)
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		err = os.Rename(tmp, file)
	}
	if err != nil {
		os.Remove(tmp)
	}
	return err
}

// InExclude returns the lines of lines that the checkout's clone-local exclude file
// contains exactly as qory writes them, sorted, each once, and an empty slice, never nil,
// when it contains none. A checkout outside git has no such file and gets none. For a
// checkout of [WithNoGit] the file is read the way [ExcludeWithNoGit] reads it, with no
// git. With no lines, InExclude reads no file, so a checkout that a home outside it leaves
// untouched is not read either.
func InExclude(root string, lines []string) ([]string, error) {
	out := []string{}
	if len(lines) == 0 {
		return out, nil
	}
	data, err := readExcludeOf(root)
	if err != nil {
		return out, err
	}
	// exclude compares each line with its spaces trimmed, so it also counts " /.qory" as
	// the line /.qory. InExclude counts only the line as qory writes it, which is the line
	// a reader of the field finds in the file.
	present := map[string]bool{}
	for _, l := range strings.Split(string(data), "\n") {
		present[l] = true
	}
	for _, l := range lines {
		if present[l] && !slices.Contains(out, l) {
			out = append(out, l)
		}
	}
	sort.Strings(out)
	return out, nil
}

// LinkLines returns the lines of lines whose path has a link qory wrote into the checkout
// at root, see [ownLink], in the order given. A line that [excludePattern] does not write
// for a path inside the checkout, such as one with a wildcard, is left out, and so is a
// line whose path has a symlinked directory above it.
func LinkLines(root string, lines []string) ([]string, error) {
	var out []string
	for _, line := range lines {
		rel, ok := excludedPath(line)
		if !ok || !filepath.IsLocal(filepath.FromSlash(rel)) {
			continue
		}
		path := filepath.Join(root, filepath.FromSlash(rel))
		if inside(root, path) != nil {
			continue
		}
		own, err := ownLink(root, path)
		if err != nil {
			return out, err
		}
		if own {
			out = append(out, line)
		}
	}
	return out, nil
}

// excludedPath is the checkout path, with forward slashes, that line excludes when
// [excludePattern] wrote line for it, and false for any other line.
func excludedPath(line string) (string, bool) {
	rest, ok := strings.CutPrefix(line, "/")
	if !ok {
		return "", false
	}
	var b strings.Builder
	escaped := false
	for _, r := range rest {
		if r == '\\' && !escaped {
			escaped = true
			continue
		}
		escaped = false
		b.WriteRune(r)
	}
	rel := b.String()
	return rel, rel != "" && excludePattern(rel) == line
}

// readExcludeOf reads the checkout's clone-local exclude file, nil when there is none: with
// git, through [readExclude], or for a checkout of [WithNoGit] at .git/info/exclude
// through an [os.Root] of root, under the rules of [ExcludeWithNoGit].
func readExcludeOf(root string) ([]byte, error) {
	if !gitless(root) {
		file, err := checkout.ExcludeFile(root)
		if file == "" || err != nil {
			return nil, err
		}
		data, err := readExclude(file)
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return data, err
	}
	r, err := os.OpenRoot(root)
	if err != nil {
		return nil, err
	}
	defer r.Close()
	if err := plainFolder(r, ".git", false); errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	data, err := readInRoot(r, ".git/info/exclude")
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	return data, err
}

// RemoveExclude takes one line out of the checkout's clone-local exclude file, the way
// the links take theirs when they go. The command module calls it for the qory directory's
// own line once it has removed the directory.
func RemoveExclude(root, line string) error { return unexclude(root, line) }

// Exclude puts one line into the checkout's clone-local exclude file, once. The command
// module calls it for the qory directory when a compose writes the home into it and no
// links, since [LinkInto] is what excludes the directory otherwise.
func Exclude(root, line string) error { return exclude(root, line) }

// unexclude removes every line of the checkout's clone-local exclude file that reads as
// line, and leaves the file's other bytes as they are. The file is the repository's, one
// for every worktree of it, so the line stays while another worktree still has something
// at the path it names: that worktree composed it, and its own remove takes the line in
// turn. A file without the line, no file, or a checkout outside git is nothing to change
// and no error. A checkout of [WithNoGit] keeps the line, since whether another worktree
// holds the path is git's answer. The line then still hides the path: a file made there
// later is ignored by git, and a run's push leaves it out, until a compose that runs git
// removes the line.
func unexclude(root, line string) error {
	if gitless(root) {
		return nil
	}
	file, err := checkout.ExcludeFile(root)
	if file == "" || err != nil {
		return err
	}
	data, err := readExclude(file)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var kept []string
	found := false
	for _, l := range strings.SplitAfter(string(data), "\n") {
		if strings.TrimSpace(l) == line {
			found = true
			continue
		}
		kept = append(kept, l)
	}
	if !found {
		return nil
	}
	if held, err := heldElsewhere(root, line); held || err != nil {
		return err
	}
	return writeExclude(file, strings.Join(kept, ""))
}

// heldElsewhere reports whether a worktree of the repository other than root has
// something, a dangling link included, at the path an exclude line names. Git lists
// worktrees by their real paths, so root is told apart by its real path. The error is
// that of [checkout.Worktrees]: a git older than 2.38.
func heldElsewhere(root, line string) (bool, error) {
	self := root
	if resolved, err := filepath.EvalSymlinks(root); err == nil {
		self = resolved
	}
	rel := filepath.FromSlash(strings.TrimPrefix(line, "/"))
	worktrees, err := checkout.Worktrees(root)
	if err != nil {
		return false, err
	}
	for _, wt := range worktrees {
		if wt == self {
			continue
		}
		if _, err := os.Lstat(filepath.Join(wt, rel)); err == nil {
			return true, nil
		}
	}
	return false, nil
}

// leftOut is the absolute paths in the module m that the stack's only or exclude left out,
// which a copy of m leaves out too, for a module of a walled run, see
// [compose.Module.Walled]. It is nil for any other module, whose copy keeps them.
func leftOut(res *compose.Result, m compose.Module) []string {
	if !m.Walled {
		return nil
	}
	var leave []string
	for _, x := range res.Excludes {
		if x.Module == m.Name && x.Path != "" {
			leave = append(leave, x.Path)
		}
	}
	return leave
}

// linkModules writes one symlink per module at dir/modules/<name>, pointing at the module's
// directory, so a settings fragment or a hook reaches a module's other files as
// $QORY_HARNESS_HOME/modules/<name>/<path>. A module the home holds a copy of, see
// [compose.Module.Copy], is copied there instead, without its .git, and for a walled run
// without what the stack's only or exclude left out of it, see [leftOut].
func linkModules(res *compose.Result, dir string) error {
	modules := filepath.Join(dir, "modules")
	if err := os.MkdirAll(modules, 0o755); err != nil {
		return err
	}
	out := &stageRoot{dir: modules}
	defer out.Close()
	for _, l := range res.Modules {
		if l.Copy {
			root, err := out.get()
			if err != nil {
				return err
			}
			if err := copyModule(l, root, l.Name, leftOut(res, l)); err != nil {
				return err
			}
			continue
		}
		if err := os.Symlink(l.Dir, filepath.Join(modules, l.Name)); err != nil {
			return err
		}
	}
	return nil
}

// Skipped lists the composed entries of the kinds a runtime has no place for, as
// "<kind>/<name>", in the order the compose produced them. The compose prints the list so
// an entry that went nowhere is announced rather than silently dropped. A files entry is
// listed only when it is for the runtime, as "files/goose/<path>": one for another runtime
// is neither rendered nor skipped, like a settings fragment for another runtime.
func Skipped(p Runtime, res *compose.Result) []string {
	skip := map[string]bool{}
	for _, k := range p.Skips() {
		skip[k] = true
	}
	var out []string
	for _, e := range res.Entries {
		if !skip[e.Kind] {
			continue
		}
		if e.Kind == FilesKind {
			if _, ok := FileFor(e, p.Name()); !ok {
				continue
			}
		}
		out = append(out, e.Kind+"/"+e.Name)
	}
	return out
}

// WriteSettings writes the runtime's merged settings files into dir, one per target file
// a module contributed a fragment to, with every $QORY_HARNESS_HOME already replaced by
// home. A ".toml" name is encoded as TOML, every other name as indented JSON.
//
// patch, when it is not nil, is called with each file's name and its merged map before
// the encoding, and changing the map there is how a runtime writes the target model.
// Names in ensure are written even when no module contributed to them, so a model reaches
// a file that otherwise does not exist.
func WriteSettings(res *compose.Result, runtime, dir, home string, ensure []string, patch func(file string, m map[string]any)) error {
	return WriteSettingsAs(res, runtime, dir, home, ensure, patch, nil)
}

// WriteSettingsAs is [WriteSettings] with each file written to dir as name(file). ensure
// and patch take the target file names. A nil name keeps the target file name.
func WriteSettingsAs(res *compose.Result, runtime, dir, home string, ensure []string, patch func(file string, m map[string]any), name func(file string) string) error {
	files := res.SettingsFiles(runtime)
	for _, e := range ensure {
		found := false
		for _, f := range files {
			if f == e {
				found = true
			}
		}
		if !found {
			files = append(files, e)
		}
	}
	for _, file := range files {
		m := res.SettingsFor(runtime, file, home)
		if patch != nil {
			patch(file, m)
		}
		out := file
		if name != nil {
			out = name(file)
		}
		if filepath.Ext(file) == ".toml" {
			data, err := EncodeTOML(m)
			if err != nil {
				return err
			}
			if err := WriteFile(dir, out, data); err != nil {
				return err
			}
			continue
		}
		if err := WriteJSON(dir, out, m); err != nil {
			return err
		}
	}
	return nil
}

// EncodeTOML encodes a settings map as TOML. A list whose every element is a map becomes
// an array of tables, which the encoder does not do for a list of the untyped maps a JSON
// or YAML decoder produces.
func EncodeTOML(m map[string]any) ([]byte, error) {
	var b bytes.Buffer
	if err := toml.NewEncoder(&b).Encode(tables(m)); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}

// tables retypes a value for the TOML encoder: a []any of maps becomes a
// []map[string]any, the shape the encoder emits as an array of tables. A list with one
// non-map element is left as it is, because a mixed list is no array of tables.
func tables(v any) any {
	switch x := v.(type) {
	case map[string]any:
		out := map[string]any{}
		for k, e := range x {
			out[k] = tables(e)
		}
		return out
	case []any:
		allMaps := len(x) > 0
		for _, e := range x {
			if _, ok := e.(map[string]any); !ok {
				allMaps = false
			}
		}
		if !allMaps {
			return x
		}
		out := make([]map[string]any, len(x))
		for i, e := range x {
			out[i] = tables(e).(map[string]any)
		}
		return out
	default:
		return v
	}
}

// WriteAgents writes one Markdown file per composed agent at dir/sub/<name><suffix>,
// where suffix contains the runtime's extension, such as ".agent.md", with every
// reference resolved for the path addr addresses. Each file is the agent's body under
// frontmatter containing only the keys in keep that the source agent has, so a key one
// runtime reads does not reach another. When keep lists "name" and the source has none,
// the entry's name fills it. The keys come out in alphabetical order, not the order of
// keep.
func WriteAgents(res *compose.Result, addr Address, dir, sub, suffix string, keep ...string) error {
	return WriteAgentsEffort(res, addr, dir, sub, suffix, "", nil, keep...)
}

// WriteAgentsEffort is [WriteAgents] for a runtime whose agent file takes an effort value
// in the frontmatter key effortKey: an agent whose tier's entry sets an effort gets it
// there, beside the tier's model. An empty effortKey writes no effort, as WriteAgents.
// When adjust is not nil, it gets the source agent's frontmatter as src and may change
// front, the keys to write, before they are written.
func WriteAgentsEffort(res *compose.Result, addr Address, dir, sub, suffix, effortKey string, adjust func(src, front map[string]any), keep ...string) error {
	for _, e := range res.Entries {
		if e.Kind != "agents" {
			continue
		}
		doc, err := ReadDocument(res, addr, e)
		if err != nil {
			return err
		}
		front := map[string]any{}
		for _, k := range keep {
			if v, ok := doc.Front[k]; ok {
				front[k] = v
			}
		}
		if _, ok := front["name"]; !ok && contains(keep, "name") {
			front["name"] = e.Name
		}
		if e.Tier != "" {
			delete(front, "model")
			if t, ok := res.Tiers[e.Tier]; ok && contains(keep, "model") {
				front["model"] = t.Model
				if effortKey != "" && t.Effort != "" {
					front[effortKey] = t.Effort
				}
			}
		}
		if adjust != nil {
			adjust(doc.Front, front)
		}
		var b bytes.Buffer
		b.WriteString("---\n")
		data, err := yaml.Marshal(front)
		if err != nil {
			return err
		}
		b.Write(data)
		b.WriteString("---\n\n")
		b.WriteString(doc.Body)
		if err := WriteFile(dir, filepath.Join(sub, e.Name+suffix), b.Bytes()); err != nil {
			return err
		}
	}
	return nil
}

// contains reports whether list holds s.
func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// PutServers merges the MCP servers into m under key, on top of whatever a settings
// fragment put there, so a server declared as an entry wins over one written into a
// fragment by hand. It leaves m alone when servers is nil.
func PutServers(m map[string]any, key string, servers map[string]any) {
	if servers == nil {
		return
	}
	existing, _ := m[key].(map[string]any)
	if existing == nil {
		existing = map[string]any{}
	}
	for name, v := range servers {
		existing[name] = v
	}
	m[key] = existing
}

// WriteJSON writes v as indented JSON with a trailing newline to dir/name, through
// [WriteFile].
func WriteJSON(dir, name string, v any) error {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return WriteFile(dir, name, append(data, '\n'))
}

// WriteFile writes data to dir/name with mode 0644, creating the parent directories and
// overwriting a file already there. name may contain separators, such as
// "agents/reviewer.md".
func WriteFile(dir, name string, data []byte) error {
	path := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, data, 0o644)
}
