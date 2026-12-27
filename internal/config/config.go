// Package config reads qory.yaml: the repository's own document and the machine's.
//
// One schema under one of two names, qory.yaml or harness.yaml, read at three levels.
// The user's own file, $XDG_CONFIG_HOME/qory/qory.yaml or ~/.config/qory/qory.yaml, and
// the files of the checkout's ancestor directories contain the machine's choices; the
// file in the checkout root is committed with the repository and contains what the
// repository needs. Every key may appear at any level and the nearest file wins, so qory
// runs the same with no file at all: every setting has a default. Files are read in this
// order, each overriding the one before it: the user's, the ancestors' that the current
// user owns, the farthest first, the checkout root's. A command line flag overrides every
// file. A directory contains one of the two names, never both.
//
//	apiVersion: qory.dev/v1alpha1 # optional; the newest format this qory reads when left out, and a retired spelling reads as it
//	qory: ">=0.3.0"              # the qory versions this file is written for
//	harness:
//	  runtime: [claude, codex]   # instead of the document's target.runtime
//	  model: opus                # instead of the document's target.model
//	  force: true                # replace a tracked, unmodified file where a link goes
//	  update: always             # fetch every git source again on each compose
//	  home: ~/.cache/qory/homes  # where the harness is composed: .qory/harness in the checkout, or a root outside it
//	  links: none                # what the checkout gets: links into the home, or nothing
//	  launch:                    # how a runtime's program is started on the home, over the runtime's own
//	    claude: {command: /opt/claude/bin/claude}
//	    codex: {env: {CODEX_HOME: "${dir}"}}
//	  extends: {git: git@git.example.com:acme/harness, ref: main, stack: nextjs-15}
//	  target: {runtime: claude, model: opus}  # what this checkout composes the base for
//	  modules:                   # with extends: the stack this checkout extends and its own modules
//	    - name: app              # extends may be left out when compose -f selects the base
//	worktree:
//	  dir: ..                    # where worktrees go, relative to the main checkout
//	  name: wt-{branch}          # what a worktree's directory is called
//	  base: main                 # the repository's base branch; a new worktree branch starts from it
//	  pr: refs/pull/{n}/head     # the ref the remote publishes pull request {n}'s head under
//	  branch: delete             # what worktree remove does with the branch: delete or keep
//	  link: [.env]               # linked from the main checkout into a new worktree
//	  copy: [config/local.json]  # copied once into a new worktree
//	    # or {from: ~/secrets/app.env, to: .env}: a path from outside the checkout
//	  run:
//	    add: [pnpm install]      # run in a new worktree, after links and copies
//	    remove: []               # run in a worktree before it is removed
//	git:
//	  timeout: 10m               # the longest one git command may run
//	  cache: /var/cache/qory     # where git sources are fetched to
//	env:
//	  HARNESS_PROFILE: nextjs    # set in every launch, a default
//	exports:                     # what this repository publishes for others, by name
//	  dir: ./harness             # where stacks/ and modules/ are; default: the root
//	  stacks: [nextjs]           # harness/stacks/nextjs/qory-stack.yaml
//	  modules: [core, nextjs]    # harness/modules/<name>/qory-module.yaml
//
// The machine's forager.yaml, beside the user's qory.yaml and nowhere else,
// defines what qory run does on this machine; [LoadForager] reads it and [Load] returns it:
//
//	apiVersion: qory.dev/v1alpha1
//	gateway:
//	  egress:                      # the run policy: absent is observe everything
//	    mode: enforce              # or observe: record every connection, deny only what deny lists
//	    allow: [api.anthropic.com, "*.github.com"]
//	    deny: [gist.github.com]    # denied in either mode, whatever allow lists
//	  server:                      # the server every run reports to; absent is files only
//	    url: https://qory.example  # a scheme and a host
//	    access_key_id: ak_f1xt0re000000000   # or QORY_ACCESS_KEY_ID; its secret is access-key-secret
//	    apiary_public_key:         # the pin, or QORY_APIARY_PUBLIC_KEY
//	      - {alg: ed25519, public_key: <the server's key>}
//	session:
//	  instance:
//	    name: build-01             # this instance's display name; the host name by default
//
// [Load] discovers and reads the files, [Config] is the result, and [Config.Rows] lists
// where each value came from. [DiscoverStack] finds what a checkout composes, its
// qory-stack.yaml or the harness section of its qory.yaml, and [LoadStack] reads it.
// The exports section is the checkout root's alone: [Load] checks that every export it
// lists is there, and [github.com/qoryai/qory/internal/exports] reads it for a source
// that selects one.
package config

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/qoryai/forager/accesskey"
	"gopkg.in/yaml.v3"

	"github.com/qoryai/qory/internal/exports"
	"github.com/qoryai/qory/internal/module"
	"github.com/qoryai/qory/internal/source"
	"github.com/qoryai/qory/internal/stack"
)

// FileName is the configuration's file name, in the user's configuration directory, in an
// ancestor of the checkout, or in the checkout root.
const FileName = exports.FileName

// AltFileName is the file's second name, for a repository whose committed file does not
// mention the tool that reads it. It is read exactly as [FileName] is, at every level,
// and a directory contains one of the two names, never both.
const AltFileName = exports.AltFileName

// Names are the file's two names, in the order a directory is searched.
var Names = []string{FileName, AltFileName}

// IsDocument reports whether path has one of the file's two names, and so is read
// through its harness section rather than as a stack.
func IsDocument(path string) bool {
	base := filepath.Base(path)
	return base == FileName || base == AltFileName
}

// FileIn returns the configuration file dir contains, "" for none, and an error for a
// directory that contains both names, since one file at each level is the rule and
// neither name comes first.
func FileIn(dir string) (string, error) { return exports.File(dir) }

// DefaultTimeout is how long one git command may run before the compose stops it.
const DefaultTimeout = 10 * time.Minute

// DefaultWorktreeDir is where worktrees go when no file sets it: the main checkout's
// parent.
const DefaultWorktreeDir = ".."

// DefaultWorktreeName is what a worktree's directory is called when no file sets it.
// {branch} is the branch with every slash made a dash, {repo} the main checkout's
// directory name.
const DefaultWorktreeName = "wt-{branch}"

// DefaultWorktreeBranch is what a remove does with the branch when no file sets it: delete
// it.
const DefaultWorktreeBranch = "delete"

// DefaultHome is where the harness is composed when no file sets it: .qory/harness in the
// checkout, with the report beside it.
const DefaultHome = ".qory/harness"

// The values of harness.links: what the checkout gets from a compose.
const (
	// LinksCheckout writes the runtime's links and the module links into the checkout,
	// each excluded from git. It needs a home inside the checkout.
	LinksCheckout = "checkout"
	// LinksNone writes no link into the checkout: a runtime reads the home through the
	// launch spec qory harness launch prints. With the home at .qory/harness, compose
	// still writes the /.qory exclude line.
	LinksNone = "none"
)

// Default is the origin of a value no file set.
const Default = "default"

// Git contains the settings of the git sources.
type Git struct {
	// Timeout is the longest one git command may run.
	Timeout time.Duration
	// Cache is the directory git sources are fetched to, "" for [source.CacheDir].
	Cache string
}

// Worktree contains what a worktree of the repository needs and where the machine puts it.
type Worktree struct {
	// Dir is where worktrees go, relative to the main checkout unless absolute.
	Dir string
	// Name is the template of a worktree's directory name, see [DefaultWorktreeName].
	Name string
	// Base is the repository's base branch, which a new worktree branch starts from and
	// the report contains resolved; "" for the remote's HEAD.
	Base string
	// PR is the ref the remote publishes a pull request's head under, {n} for its number,
	// "" for the ones GitHub, GitLab and Bitbucket Server publish.
	PR string
	// Branch is what a remove does with the worktree's branch: "delete" or "keep".
	Branch string
	// Link are paths linked into a new worktree.
	Link []Path
	// Copy are paths copied once into a new worktree.
	Copy []Path
	// Add are the commands run in a new worktree after links and copies, in order.
	Add []string
	// Remove are the commands run in a worktree before it is removed, in order.
	Remove []string
}

// Launch is harness.launch.<runtime>: what a file sets of how the runtime's program is
// started on a home. A field left nil is the runtime's own. ${home} in a value is the
// home, ${dir} the runtime's directory in it, and an argument group that refers to a file
// under either that the compose did not write is left out of the launch.
type Launch struct {
	// Command is the program, "" for the runtime's own.
	Command string
	// Args are the arguments in groups, such as a flag and its value; nil for the runtime's
	// own, an empty list for none.
	Args [][]string
	// Env are the variables set for the program; nil for the runtime's own, an empty
	// map for none.
	Env map[string]string
}

// launchSection is harness.launch.<runtime> as written: a command, args as a list whose
// items are a group, a list of words, or one word, and env as a mapping.
type launchSection struct {
	Command *string           `yaml:"command,omitempty"`
	Args    *[]argGroup       `yaml:"args,omitempty"`
	Env     map[string]string `yaml:"env,omitempty"`
}

// argGroup is one item of harness.launch.<runtime>.args: a list of words, or a word on
// its own, which is a group of one.
type argGroup []string

// UnmarshalYAML reads a scalar as a group of one word and a sequence as the words.
func (g *argGroup) UnmarshalYAML(node *yaml.Node) error {
	if node.Kind == yaml.ScalarNode {
		var word string
		if err := node.Decode(&word); err != nil {
			return err
		}
		*g = argGroup{word}
		return nil
	}
	var words []string
	if err := node.Decode(&words); err != nil {
		return err
	}
	*g = words
	return nil
}

// Path is one entry of worktree.link or worktree.copy: where it comes from and where it
// goes in the worktree. A path written alone is inside the checkout and goes to the same
// path; {from: <path>, to: <path>} brings a path from anywhere, From absolute with a
// leading ~ expanded, To relative to the worktree.
type Path struct {
	// From is the source: relative to the main checkout, or absolute.
	From string
	// To is the destination, relative to the worktree.
	To string
}

// String is the entry as a row prints it: the path alone when the two are the same,
// else "from -> to", each path as [exports.Value] prints it.
func (p Path) String() string {
	if p.From == p.To {
		return exports.Value(p.To, false)
	}
	return exports.Value(p.From, false) + " -> " + exports.Value(p.To, false)
}

// pathEntry is a worktree.link or worktree.copy entry as written: a string, or a
// mapping with from and to.
type pathEntry struct {
	From, To string
	// mapping says the entry was written as {from, to}, so an absolute from is meant.
	mapping bool
}

// UnmarshalYAML reads a string as From, and a mapping's from and to.
func (e *pathEntry) UnmarshalYAML(node *yaml.Node) error {
	if node.Kind == yaml.ScalarNode {
		return node.Decode(&e.From)
	}
	var m struct {
		From *string `yaml:"from"`
		To   *string `yaml:"to"`
	}
	if err := node.Decode(&m); err != nil {
		return err
	}
	e.mapping = true
	if m.From != nil {
		e.From = *m.From
	}
	if m.To != nil {
		e.To = *m.To
	}
	return nil
}

// Requirement is one file's qory key: the range of qory versions it is written for.
type Requirement struct {
	// File is the qory.yaml that sets the range.
	File string
	// Qory is the range.
	Qory stack.Constraint
}

// Retired is one file's apiVersion when it is a retired spelling of the current one, one
// of [exports.RetiredAPIVersions]: the file was read as [stack.APIVersion] and wants the
// line rewritten.
type Retired struct {
	// File is the qory.yaml that declares the version.
	File string
	// APIVersion is the retired spelling the file declares.
	APIVersion string
}

// Commands are the commands a repository sets in the commands section of its qory.yaml or
// harness.yaml: each one shell line, run as written, "" for a key the file does not set.
type Commands struct {
	Install string `yaml:"install,omitempty" json:"install,omitempty"`
	Lint    string `yaml:"lint,omitempty" json:"lint,omitempty"`
	Types   string `yaml:"types,omitempty" json:"types,omitempty"`
	Build   string `yaml:"build,omitempty" json:"build,omitempty"`
	Test    string `yaml:"test,omitempty" json:"test,omitempty"`
}

// Config is the effective configuration: the defaults, overridden by every file read.
type Config struct {
	// Qory are the ranges of qory versions the files set, one per file with a qory key,
	// in the order the files were read. Every range has to be met; a file's own range is
	// read under extends as well, since it can only narrow what the base allows.
	Qory []Requirement
	// Retired are the files declaring a retired apiVersion, in the order they were read,
	// so a compose can report which want the line rewritten.
	Retired []Retired
	// Runtime replaces the document's target.runtime, nil to keep the document's.
	Runtime stack.Runtimes
	// Model replaces the document's target.model, "" to keep the document's.
	Model string
	// Effort is the effort value the main agent runs at, written in the place the
	// runtime's descriptor lists for the effort; "" for none, from no key or an empty one.
	// The descriptor lists the values the runtime takes.
	Effort string
	// Tiers is the machine's tier map, harness.tiers of every file but the checkout
	// root's, by tier, the nearer file's entry for each; nil when no file sets one.
	Tiers map[string]stack.Tier
	// RepoTiers is the repository's tier map, harness.tiers of the checkout root's file,
	// read under extends as well; nil when that file sets none.
	RepoTiers map[string]stack.Tier
	// Force replaces a tracked, unmodified file of the checkout where a link goes.
	Force bool
	// Update fetches every git source again on each compose.
	Update bool
	// Home is where the harness is composed, as the file wrote it with a leading ~
	// expanded: "" for [DefaultHome], a relative path under the checkout root, or an
	// absolute path outside the checkout, a root that contains one home per checkout.
	Home string
	// Links is what the checkout gets: [LinksCheckout] for links into the home,
	// [LinksNone] for no link, "" to follow the home: links when it is inside the
	// checkout, no link when it is outside. With "", a qory run with no wall also
	// writes no link when the last compose wrote none.
	Links string
	// Launch is how a runtime's program is started on the home, by runtime name, for
	// the runtimes a file sets; each field set stands in for the runtime's own.
	Launch map[string]Launch
	// Worktree contains the worktree settings.
	Worktree Worktree
	// Git contains the git settings.
	Git Git
	// Env are the variables set in every runtime's launch, on top of what the modules
	// export.
	Env map[string]string
	// Exports is what the repository publishes, from the exports section of the checkout
	// root's file; nil when it lists none. A section in any other file is read and left
	// out, since an export is a repository's.
	Exports *exports.Exports
	// Forager is the machine's forager.yaml, [ForagerFileName] under [UserDir]; nil when
	// there is none.
	Forager *Forager
	// Commands are the repository's commands, from the commands section of the checkout
	// root's file; every other file's section is left out.
	Commands Commands
	// Files are the files read, in the order they were applied.
	Files []string
	// Ignored are the keys the checkout root's file sets that a compose under extends
	// leaves out, such as harness.model, git and env, in the order the file is read; nil
	// when the file sets none or its machine harness settings are read.
	Ignored []string
	// origins maps a row key to the file that set it, or [Default].
	origins map[string]string
}

// file is qory.yaml as written. Every key is optional, and a pointer that stays nil is a
// key the file did not name, which leaves the value as it was.
type file struct {
	APIVersion string           `yaml:"apiVersion"`
	Qory       stack.Constraint `yaml:"qory,omitempty"`
	Harness    *harnessSection  `yaml:"harness,omitempty"`
	Worktree   *worktreeSection `yaml:"worktree,omitempty"`
	Git        *struct {
		Timeout *string `yaml:"timeout,omitempty"`
		Cache   *string `yaml:"cache,omitempty"`
	} `yaml:"git,omitempty"`
	Env      map[string]string `yaml:"env,omitempty"`
	Exports  *exports.Section  `yaml:"exports,omitempty"`
	Commands *Commands         `yaml:"commands,omitempty"`

	// retired is the apiVersion the file declared when it is a retired spelling of
	// [stack.APIVersion], which APIVersion then holds; "" otherwise. Set by [read].
	retired string
}

// harnessSection is the harness key: the machine's choices for a compose, and in a
// checkout's file its document, the checkout's own stack as a target and modules, or the
// stack it extends, the target it composes it for and the modules it appends.
type harnessSection struct {
	Runtime     *stack.Runtimes          `yaml:"runtime,omitempty"`
	Model       *string                  `yaml:"model,omitempty"`
	Effort      *string                  `yaml:"effort,omitempty"`
	Tiers       map[string]yaml.Node     `yaml:"tiers,omitempty"`
	Force       *bool                    `yaml:"force,omitempty"`
	Update      *string                  `yaml:"update,omitempty"`
	Home        *string                  `yaml:"home,omitempty"`
	Links       *string                  `yaml:"links,omitempty"`
	Launch      map[string]launchSection `yaml:"launch,omitempty"`
	Name        string                   `yaml:"name,omitempty"`
	Description string                   `yaml:"description,omitempty"`
	Extends     stack.Source             `yaml:"extends,omitempty"`
	Target      stack.Target             `yaml:"target,omitempty"`
	Modules     []stack.Module           `yaml:"modules,omitempty"`
	Bind        stack.Fills              `yaml:"bind,omitempty"`
	Extensions  map[string]any           `yaml:"extensions,omitempty"`
	// Workflows are the workflows of the stack the section defines, as a stack file
	// sets them; a section that extends a stack takes the base's and sets none.
	Workflows map[string]stack.Workflow `yaml:"workflows,omitempty"`
	// RuntimePins are the versions of the runtimes that qory run installs, as a stack file
	// sets them; only the checkout root's file sets them, see [Config.apply].
	RuntimePins map[string]stack.RuntimePin `yaml:"runtimes,omitempty"`
	// Hooks are the workflow hooks the checkout adds at the hook points of the stack it
	// extends; a section that defines a stack sets none.
	Hooks []stack.Hook `yaml:"hooks,omitempty"`
}

// composes reports whether the section carries a compose document: modules, extends,
// bindings, extensions, workflows, runtimes or hooks. A section of machine harness
// settings alone is not a document.
func (h *harnessSection) composes() bool {
	return h != nil && (len(h.Modules) > 0 || h.extends() || h.Bind.Len() > 0 || len(h.Extensions) > 0 || len(h.Workflows) > 0 || len(h.RuntimePins) > 0 || len(h.Hooks) > 0)
}

// extends reports whether the section names a stack to extend, by directory or by export.
func (h *harnessSection) extends() bool {
	return h.Extends.Path != "" || h.Extends.Git != "" || h.Extends.Ref != "" || h.Extends.Stack != "" || h.Extends.Module != ""
}

// worktreeSection is the worktree key.
type worktreeSection struct {
	Dir    *string     `yaml:"dir,omitempty"`
	Name   *string     `yaml:"name,omitempty"`
	Base   *string     `yaml:"base,omitempty"`
	PR     *string     `yaml:"pr,omitempty"`
	Branch *string     `yaml:"branch,omitempty"`
	Link   []pathEntry `yaml:"link,omitempty"`
	Copy   []pathEntry `yaml:"copy,omitempty"`
	Run    *struct {
		Add    []string `yaml:"add,omitempty"`
		Remove []string `yaml:"remove,omitempty"`
	} `yaml:"run,omitempty"`
}

// envName is the shape of an environment variable name.
var envName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// fixedKeys are the row keys every configuration has, in the order [Config.Rows] prints them.
var fixedKeys = []string{"harness.runtime", "harness.model", "harness.effort", "harness.force", "harness.update", "harness.home", "harness.links", "worktree.dir", "worktree.name", "worktree.base", "worktree.branch", "git.timeout", "git.cache"}

// Defaults is the configuration with no file read: the stack's runtime and model, no
// force, no update, worktrees beside the main checkout as wt-<branch> off the remote's
// HEAD with nothing linked, copied or run and the branch deleted on remove,
// [DefaultTimeout], the cache under [source.CacheDir], and no variables.
func Defaults() Config {
	c := Config{Worktree: Worktree{Dir: DefaultWorktreeDir, Name: DefaultWorktreeName, Branch: DefaultWorktreeBranch}, Git: Git{Timeout: DefaultTimeout}, Env: map[string]string{}, origins: map[string]string{}}
	for _, key := range fixedKeys {
		c.origins[key] = Default
	}
	return c
}

// Load returns the effective configuration for the checkout at root: the defaults, then
// every file [Discover] finds, applied in order. An error contains the path of the file
// it comes from.
// With own false, the checkout's own file contributes its worktree section and its
// exports only: its harness, git and env keys are left out, which is how a compose of a
// stack that extends a closed base keeps the checkout's authors from configuring the
// runner. The root file's exports are checked: an export whose directory contains no
// document is an error that lists it, so the section stays true to the tree.
func Load(root string, own bool) (Config, error) {
	c := Defaults()
	root, err := filepath.Abs(root)
	if err != nil {
		return c, err
	}
	files, err := Discover(root)
	if err != nil {
		return c, err
	}
	if c.Forager, err = LoadForager(); err != nil {
		return c, err
	}
	user, err := UserDir()
	if err != nil {
		return c, err
	}
	for _, path := range files {
		dir := filepath.Dir(path)
		f, err := c.apply(path, own || dir != root, dir == root, user != "" && dir == user)
		if err != nil {
			return c, err
		}
		if f.Exports != nil && filepath.Dir(path) == root {
			c.Exports = f.Exports.At(root, path)
			if err := c.Exports.Verify(); err != nil {
				return c, err
			}
		}
	}
	return c, nil
}

// LoadUser returns the configuration of the user's own file alone, the qory.yaml in
// [UserDir], over the defaults: the defaults when there is none. A walled run takes
// harness.home from it alone: a walled run never mounts that directory, which holds
// Forager's files, while another qory.yaml may lie in a place its agent can write.
func LoadUser() (Config, error) {
	c := Defaults()
	dir, err := UserDir()
	if err != nil || dir == "" {
		return c, err
	}
	path, err := FileIn(dir)
	if err != nil || path == "" {
		return c, err
	}
	_, err = c.apply(path, true, false, true)
	return c, err
}

// Discover lists the configuration files for the checkout at root, in the order they
// apply: the user's file under [UserDir], the files of the ancestor directories the
// current user owns, farthest first, and the file in root, each under either of [Names].
// A file that is not there is not listed; a directory that contains both names is an
// error.
// root is absolute, so the checkout's own file is the one whose directory is root.
func Discover(root string) ([]string, error) {
	var files []string
	dir, err := UserDir()
	if err != nil {
		return nil, err
	}
	if dir != "" {
		path, err := FileIn(dir)
		if err != nil {
			return nil, err
		}
		if path != "" {
			files = append(files, path)
		}
	}
	root, err = filepath.Abs(root)
	if err != nil {
		return files, nil
	}
	var ancestors []string
	for dir := filepath.Dir(root); ; dir = filepath.Dir(dir) {
		path, err := FileIn(dir)
		if err != nil {
			return nil, err
		}
		if path != "" && ownedFile(path) {
			ancestors = append(ancestors, path)
		}
		if dir == filepath.Dir(dir) {
			break
		}
	}
	for i := len(ancestors) - 1; i >= 0; i-- {
		files = append(files, ancestors[i])
	}
	path, err := FileIn(root)
	if err != nil {
		return nil, err
	}
	if path != "" {
		files = append(files, path)
	}
	return files, nil
}

// DiscoverStack finds what the checkout at root composes and returns its path: the
// qory-stack.yaml in root, or root's qory.yaml when its harness section lists modules or
// a stack to extend; else the nearest ancestor directory's, when the current user owns the
// file. A directory that contains both is an error that lists them. The error for none
// contains root and does not wrap an error a caller can match.
//
// A qory-stack.yaml in root is a stack delivered to be extended, and one with no
// extending block is refused: nothing can extend it, so it is a repository's own stack
// in the wrong file, and the error states where that goes. The rule is discovery's alone:
// the same file selected with -f, in an ancestor directory, or through extends is read as
// it is.
func DiscoverStack(root string) (string, error) {
	root, err := filepath.Abs(root)
	if err != nil {
		return "", err
	}
	if found, err := composeIn(root, false); found != "" || err != nil {
		if err == nil && filepath.Base(found) == stack.FileName {
			if err := closedAtRoot(found); err != nil {
				return "", err
			}
		}
		return found, err
	}
	for dir := filepath.Dir(root); ; dir = filepath.Dir(dir) {
		if found, err := composeIn(dir, true); found != "" || err != nil {
			return found, err
		}
		if dir == filepath.Dir(dir) {
			break
		}
	}
	return "", exports.Refuse(fmt.Sprintf("Add a %s, or a harness section to %s or %s.", stack.FileName, FileName, AltFileName), fmt.Sprintf("%s has none of them, and no ancestor directory you own has a %s or a %s whose harness section lists modules or a stack to extend.", exports.HidePath(root), stack.FileName, FileName))
}

// Document returns the checkout root's own document: its [FileName] or [AltFileName]
// when the harness section composes, "" for none. It is what compose -f selects a base
// for. A file that cannot be read is that error.
func Document(root string) (string, error) {
	path, err := FileIn(root)
	if err != nil || path == "" {
		return "", err
	}
	f, err := read(path)
	if err != nil {
		return "", err
	}
	if !f.Harness.composes() {
		return "", nil
	}
	return path, nil
}

// Extensions is harness.extensions of data, the content of a qory.yaml or harness.yaml at
// the root of a repository of the run other than the working folder, {} for none, its
// commands, and the file's qory key, which the caller checks against the running qory. path
// is the file as a refusal shows it. The file is read and checked as [Load] reads and checks
// the checkout's file when its harness keys, git and env are left out. The document under
// harness is not composed, so the compose's checks of it do not run, and neither does the
// check that each export's folder has a document.
func Extensions(path string, data []byte) (map[string]any, Commands, stack.Constraint, error) {
	f, err := parse(path, data)
	if err != nil {
		return nil, Commands{}, stack.Constraint{}, err
	}
	c := Defaults()
	if err := c.applyFile(path, f, false, true, false); err != nil {
		return nil, Commands{}, stack.Constraint{}, err
	}
	if f.Harness == nil || len(f.Harness.Extensions) == 0 {
		return map[string]any{}, c.Commands, f.Qory, nil
	}
	return f.Harness.Extensions, c.Commands, f.Qory, nil
}

// closedAtRoot reads the qory-stack.yaml at path, found in a checkout root, and returns
// the error for one that declares no extending block. A file that does not load returns
// its load error, the same one [LoadStack] would.
func closedAtRoot(path string) error {
	p, err := stack.Load(path)
	if err != nil {
		return err
	}
	if p.Extending == nil {
		return exports.Refuse("Add an extending block to the stack, or move it under harness in "+FileName+".", "A stack at a repository root is delivered to be extended, and this one declares no extending block.", "A repository's stack goes under harness in "+FileName+", which qory setup repo writes.", "The stack is in "+exports.HidePath(path)+".")
	}
	return nil
}

// composeIn returns the one document dir holds for a compose, "" for none, and an error
// for both. With owned, dir is an ancestor's, a file the current user does not own does
// not count, and a qory.yaml whose harness section pins a runtime is refused, since it
// would be the compose document: a pin makes the harness section compose. A qory.yaml
// that cannot be read is that error, so a mistake in it is reported where it is.
func composeIn(dir string, owned bool) (string, error) {
	var found []string
	if path := filepath.Join(dir, stack.FileName); exists(path) && (!owned || ownedFile(path)) {
		found = append(found, path)
	}
	path, err := FileIn(dir)
	if err != nil {
		return "", err
	}
	if path != "" && (!owned || ownedFile(path)) {
		f, err := read(path)
		if err != nil {
			return "", err
		}
		if owned {
			if err := ancestorPin(path, f); err != nil {
				return "", err
			}
		}
		if f.Harness.composes() {
			found = append(found, path)
		}
	}
	switch len(found) {
	case 0:
		return "", nil
	case 1:
		return found[0], nil
	}
	return "", exports.Refuse(fmt.Sprintf("Remove %s, or the harness section of %s.", stack.FileName, filepath.Base(path)), fmt.Sprintf("%s contains both, and a directory contains one of the two.", exports.HidePath(dir)))
}

// SelectedDocument is the refusal of the qory.yaml or harness.yaml at path, which compose
// -f selected, when the file is in an ancestor directory of the checkout at root and its
// harness section pins a runtime, as [DiscoverStack] refuses an ancestor's document that
// pins; nil for any other file. A file that cannot be read is that error.
func SelectedDocument(root, path string) error {
	if !IsDocument(path) {
		return nil
	}
	path, err := filepath.Abs(path)
	if err != nil {
		return err
	}
	root, err = filepath.Abs(root)
	if err != nil {
		return err
	}
	rel, err := filepath.Rel(resolved(filepath.Dir(path)), resolved(root))
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return nil
	}
	f, err := read(path)
	if err != nil {
		return err
	}
	return ancestorPin(path, f)
}

// resolved is path with its links resolved, or path when that fails, so that a folder
// reached through a link, such as /tmp on macOS, compares equal to its target.
func resolved(path string) string {
	if r, err := filepath.EvalSymlinks(path); err == nil {
		return r
	}
	return path
}

// ancestorPin is the refusal of f, the qory.yaml at path in an ancestor directory and the
// compose document, when its harness section pins a runtime; nil otherwise.
func ancestorPin(path string, f file) error {
	if f.Harness != nil && len(f.Harness.RuntimePins) > 0 {
		return pinOutsideCheckout(path)
	}
	return nil
}

// LoadStack reads the document at path as [DiscoverStack] or -f selected it: a
// qory-stack.yaml with [stack.Load], a qory.yaml or harness.yaml through its harness
// section with [Compose].
func LoadStack(path string) (*stack.Stack, error) {
	if IsDocument(path) {
		return Compose(path)
	}
	return stack.Load(path)
}

// Compose reads the harness section of the qory.yaml at path as the checkout's document:
// its own stack, a target and modules, or the stack it extends, with the target it
// composes it for and the modules it appends, and the name, description and extensions
// beside them. A file whose harness section contains no document is an error, and so is
// one with neither a target nor a stack to extend: that document composes on the base
// compose -f selects, see [OnBase].
func Compose(path string) (*stack.Stack, error) {
	return compose(path, stack.NewCompose)
}

// ComposeRunDocument is [Compose] for the harness document of a run's documents, which
// qory run writes to a file in the run's folder: its workflows may have no name, see
// [stack.NewRunDocument]. No other file is read so.
func ComposeRunDocument(path string) (*stack.Stack, error) {
	return compose(path, stack.NewRunDocument)
}

// compose is [Compose] with validate validating the section's document.
func compose(path string, validate func(string, *stack.Stack) (*stack.Stack, error)) (*stack.Stack, error) {
	f, err := read(path)
	if err != nil {
		return nil, err
	}
	if !f.Harness.composes() {
		return nil, exports.Refuse("Add modules, a stack to extend, or extensions to the harness section.", "The section lists none of them.", "harness is in "+exports.HidePath(path)+".")
	}
	if !f.Harness.extends() && len(f.Harness.Target.Runtimes) == 0 {
		return nil, exports.Refuse("Set target.runtime in the harness section, or extend a stack.", "The section sets neither. It contains this repository's stack, a target and its modules, or it extends one, or it leaves extends out for the base that qory harness compose -f <stack> selects.", "harness is in "+exports.HidePath(path)+".")
	}
	return validate(path, f.document())
}

// OnBase reads the harness section of the qory.yaml at path as the checkout's document
// composed on the stack file base, which compose -f selected: base's directory takes the
// place of whatever extends selects, as if the document had set it there, so a document
// may leave extends out and contain only what is the repository's own, its target, its
// modules and its extensions. The source the document set under extends is returned
// beside the stack, empty for none, so the compose can report what -f replaced. The
// document's target is kept, as it is under extends: a target does not mark a
// repository's own stack, since a delivered stack contains none.
func OnBase(path, base string) (*stack.Stack, stack.Source, error) {
	f, err := read(path)
	if err != nil {
		return nil, stack.Source{}, err
	}
	if !f.Harness.composes() {
		return nil, stack.Source{}, exports.Refuse("Add modules, a stack to extend, or extensions to the harness section.", "The section lists none of them.", "harness is in "+exports.HidePath(path)+".")
	}
	// The stack -f selects is the base, so the document composes as one that extends a
	// stack, and the base's workflows apply; the document's extends may be absent.
	if len(f.Harness.Workflows) > 0 {
		return nil, stack.Source{}, exports.Refuse(fmt.Sprintf("Remove workflows from %s, or leave out -f.", filepath.Base(path)), "-f selects the base, and its workflows apply.", "harness.workflows is in "+exports.HidePath(path)+".")
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, stack.Source{}, err
	}
	baseDir, err := filepath.Abs(filepath.Dir(base))
	if err != nil {
		return nil, stack.Source{}, err
	}
	dir := baseDir
	if rel, err := filepath.Rel(filepath.Dir(abs), baseDir); err == nil {
		dir = rel
	}
	p := f.document()
	named := p.Extends
	p.Extends = stack.Source{Path: dir}
	p, err = stack.NewCompose(path, p)
	return p, named, err
}

// document is the file's harness section as the stack it holds, before validation.
func (f file) document() *stack.Stack {
	h := f.Harness
	return &stack.Stack{APIVersion: f.APIVersion, RetiredAPIVersion: f.retired, Qory: f.Qory, Name: h.Name, Description: h.Description, Extends: h.Extends, Target: h.Target, Modules: h.Modules, Bind: h.Bind, Extensions: h.Extensions, Workflows: h.Workflows, RuntimePins: h.RuntimePins, Hooks: h.Hooks}
}

// ErrRelativeConfigHome is the refusal of an XDG_CONFIG_HOME that is no absolute path,
// which [UserDir] returns before anything is read from the directory it would name.
var ErrRelativeConfigHome error = exports.Refuse("Set XDG_CONFIG_HOME to an absolute path.", "qory reads its configuration only from an absolute path, so that it does not change with the working folder.")

// UserDir is the user's configuration directory: $XDG_CONFIG_HOME/qory, else
// ~/.config/qory, and "" when neither can be found. An XDG_CONFIG_HOME that is set but
// is no absolute path is [ErrRelativeConfigHome], so that the directory never moves with
// the working folder.
func UserDir() (string, error) {
	if base := os.Getenv("XDG_CONFIG_HOME"); base != "" {
		if !filepath.IsAbs(base) {
			return "", ErrRelativeConfigHome
		}
		return filepath.Join(base, "qory"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", nil
	}
	return filepath.Join(home, ".config", "qory"), nil
}

// exists reports whether a regular file, or a link to one, is at path.
func exists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

// ownedFile reports whether the current user owns the file at path.
func ownedFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && stack.OwnedByCurrentUser(info)
}

// pinOutsideCheckout is the refusal of harness.runtimes in the file at path: the user's
// file, or an ancestor's that is the compose document. Only the checkout root's file and
// the base stack pin a runtime.
func pinOutsideCheckout(path string) error {
	return exports.Refuse("Move runtimes to the checkout's "+FileName+" or to the base "+stack.FileName+".",
		"Only the checkout's "+FileName+" and the base stack pin a runtime's version.",
		"harness.runtimes is in "+exports.HidePath(path)+".")
}

// apply reads one file, sets the keys it names and returns the file as read. With
// machine false, only the worktree section, the qory key and the tiers are taken: the
// other harness keys, git and env are the machine's and left out. With root, the file is
// the checkout root's: its tiers are the repository's map, and its commands the
// repository's; any other file's tiers are the machine's, and its commands are left out. With user, the file is the user's, in [UserDir], and harness.runtimes in it
// is refused. An ancestor's harness.runtimes is left unread, as its other compose keys
// are; [composeIn] refuses it when that file is the compose document. A refusal prints a
// value the file sets as [exports.Value] prints it, and a variable's or a tier's name as
// [accesskey.ShownName] prints it.
func (c *Config) apply(path string, machine, root, user bool) (file, error) {
	f, err := read(path)
	if err != nil {
		return f, err
	}
	return f, c.applyFile(path, f, machine, root, user)
}

// applyFile is [Config.apply] of f, the file read at path.
func (c *Config) applyFile(path string, f file, machine, root, user bool) error {
	c.Files = append(c.Files, path)
	if !f.Qory.Empty() {
		c.Qory = append(c.Qory, Requirement{File: path, Qory: f.Qory})
	}
	if f.retired != "" {
		c.Retired = append(c.Retired, Retired{File: path, APIVersion: f.retired})
	}
	if err := c.applyWorktree(path, f.Worktree); err != nil {
		return err
	}
	if f.Harness != nil && len(f.Harness.RuntimePins) > 0 && user {
		return pinOutsideCheckout(path)
	}
	if f.Harness != nil && f.Harness.Tiers != nil {
		if err := c.applyTiers(path, f.Harness.Tiers, root); err != nil {
			return err
		}
	}
	if root && f.Commands != nil {
		c.Commands = *f.Commands
	}
	if !machine {
		c.Ignored = f.machineSettings()
		return nil
	}
	if h := f.Harness; h != nil {
		if h.Runtime != nil {
			if len(*h.Runtime) == 0 {
				return exports.Refuse("Set harness.runtime to one runtime or a list of them.", "harness.runtime is empty.", "harness.runtime is in "+exports.HidePath(path)+".")
			}
			if err := h.Runtime.ValidateAs("harness.runtime"); err != nil {
				return exports.HideValueError(exports.AtPath(path, err), "")
			}
			c.Runtime = *h.Runtime
			c.origins["harness.runtime"] = path
		}
		if h.Model != nil {
			c.Model = *h.Model
			c.origins["harness.model"] = path
		}
		if h.Effort != nil {
			c.Effort = *h.Effort
			c.origins["harness.effort"] = path
		}
		if h.Force != nil {
			c.Force = *h.Force
			c.origins["harness.force"] = path
		}
		if h.Update != nil {
			switch *h.Update {
			case "always":
				c.Update = true
			case "never":
				c.Update = false
			default:
				return exports.Refuse("Set harness.update to always or never.", fmt.Sprintf("The value is %s.", exports.Value(*h.Update, true)), "harness.update is in "+exports.HidePath(path)+".")
			}
			c.origins["harness.update"] = path
		}
		if h.Home != nil {
			dir := *h.Home
			if dir == "" {
				return exports.Refuse("Set harness.home to a path under the checkout, or to a directory outside it.", "harness.home is empty.", "harness.home is in "+exports.HidePath(path)+".")
			}
			if dir == "~" || strings.HasPrefix(dir, "~/") {
				home, err := os.UserHomeDir()
				if err != nil {
					return caused(err, exports.Refuse("Set HOME, or write harness.home as an absolute path.", fmt.Sprintf("harness.home is %s, and the home directory is unknown: %s.", exports.Value(dir, false), err), "harness.home is in "+exports.HidePath(path)+"."))
				}
				dir = filepath.Join(home, dir[1:])
			}
			c.Home = filepath.Clean(dir)
			c.origins["harness.home"] = path
		}
		if h.Links != nil {
			switch *h.Links {
			case LinksCheckout, LinksNone:
				c.Links = *h.Links
			default:
				return exports.Refuse(fmt.Sprintf("Set harness.links to %s or %s.", LinksCheckout, LinksNone), fmt.Sprintf("The value is %s.", exports.Value(*h.Links, true)), "harness.links is in "+exports.HidePath(path)+".")
			}
			c.origins["harness.links"] = path
		}
		for _, name := range sortedNames(h.Launch) {
			l, err := launchOf(path, name, h.Launch[name])
			if err != nil {
				return err
			}
			if c.Launch == nil {
				c.Launch = map[string]Launch{}
			}
			c.Launch[name] = l
			c.origins["harness.launch."+name] = path
		}
	}
	if f.Git != nil {
		if f.Git.Timeout != nil {
			d, err := time.ParseDuration(*f.Git.Timeout)
			if err != nil || d <= 0 {
				return exports.Refuse("Set git.timeout to a duration above zero, such as 10m.", fmt.Sprintf("The value is %s.", exports.Value(*f.Git.Timeout, true)), "git.timeout is in "+exports.HidePath(path)+".")
			}
			c.Git.Timeout = d
			c.origins["git.timeout"] = path
		}
		if f.Git.Cache != nil {
			dir := *f.Git.Cache
			if dir == "" {
				return exports.Refuse("Set git.cache to a directory, or remove it.", "git.cache is empty.", "git.cache is in "+exports.HidePath(path)+".")
			}
			if !filepath.IsAbs(dir) {
				dir = filepath.Join(filepath.Dir(path), dir)
			}
			c.Git.Cache = filepath.Clean(dir)
			c.origins["git.cache"] = path
		}
	}
	for name, value := range f.Env {
		if !envName.MatchString(name) {
			return exports.Refuse("Rename each variable in env to an environment variable name.", fmt.Sprintf("%s is not an environment variable name.", accesskey.ShownName(name, false)), "env is in "+exports.HidePath(path)+".")
		}
		if name == "QORY_HARNESS_HOME" {
			return exports.Refuse("Remove env.QORY_HARNESS_HOME.", "QORY_HARNESS_HOME is qory's, so the configuration exports another name.", "env is in "+exports.HidePath(path)+".")
		}
		c.Env[name] = value
		c.origins["env."+name] = path
	}
	return nil
}

// applyTiers checks each entry of a file's harness.tiers and adds it to the repository's
// map for the checkout root's file, else to the machine's, over an entry an earlier file
// set for the tier. An entry is a model id, or a mapping of model and an optional effort.
func (c *Config) applyTiers(path string, tiers map[string]yaml.Node, root bool) error {
	for _, name := range sortedNames(tiers) {
		key := "harness.tiers." + name
		if !module.IsTier(name) {
			shown := accesskey.ShownName(name, false)
			// The refusal of the module package, with the file at its end.
			lines := strings.Split(module.NotATier("harness.tiers."+shown, shown).Error(), "\n")
			for i := range lines[1:] {
				lines[i+1] = strings.TrimPrefix(lines[i+1], "  ")
			}
			return exports.Refuse(lines[0], append(lines[1:], "The file is "+exports.HidePath(path)+".")...)
		}
		node := tiers[name]
		t, ok := tierEntry(&node)
		if !ok {
			return exports.Refuse(fmt.Sprintf("Set %s to a model id, or to {model: <model id>, effort: <value>}.", key), key+" is not a model id or a map with model and effort.", key+" is in "+exports.HidePath(path)+".")
		}
		if _, placeholder := module.TierOf(t.Model); placeholder {
			return exports.Refuse(fmt.Sprintf("Set %s to a model id.", key), fmt.Sprintf("%s is a tier placeholder, which goes only in an agent's model.", exports.Value(t.Model, false)), key+" is in "+exports.HidePath(path)+".")
		}
		t.From = path
		if root {
			if c.RepoTiers == nil {
				c.RepoTiers = map[string]stack.Tier{}
			}
			c.RepoTiers[name] = t
			continue
		}
		if c.Tiers == nil {
			c.Tiers = map[string]stack.Tier{}
		}
		c.Tiers[name] = t
		c.origins[key] = path
	}
	return nil
}

// tierEntry reads one tier entry: a string that is the model id, or a mapping with a
// model string and an optional effort string, neither empty and no other key.
func tierEntry(node *yaml.Node) (stack.Tier, bool) {
	var t stack.Tier
	switch node.Kind {
	case yaml.ScalarNode:
		if node.Tag != "!!str" || node.Value == "" || module.HasControl(node.Value) {
			return t, false
		}
		t.Model = node.Value
		return t, true
	case yaml.MappingNode:
		for i := 0; i+1 < len(node.Content); i += 2 {
			k, v := node.Content[i], node.Content[i+1]
			if v.Kind != yaml.ScalarNode || v.Tag != "!!str" || v.Value == "" || module.HasControl(v.Value) {
				return t, false
			}
			switch k.Value {
			case "model":
				t.Model = v.Value
			case "effort":
				t.Effort = v.Value
			default:
				return t, false
			}
		}
		return t, t.Model != ""
	}
	return t, false
}

// machineSettings lists the machine harness settings the file sets, the harness keys
// that are not its document, then git and env.
func (f file) machineSettings() []string {
	var keys []string
	if h := f.Harness; h != nil {
		for _, k := range []struct {
			name string
			set  bool
		}{
			{"runtime", h.Runtime != nil}, {"model", h.Model != nil}, {"effort", h.Effort != nil}, {"force", h.Force != nil},
			{"update", h.Update != nil}, {"home", h.Home != nil}, {"links", h.Links != nil},
			{"launch", h.Launch != nil},
		} {
			if k.set {
				keys = append(keys, "harness."+k.name)
			}
		}
	}
	if f.Git != nil && (f.Git.Timeout != nil || f.Git.Cache != nil) {
		keys = append(keys, "git")
	}
	if len(f.Env) > 0 {
		keys = append(keys, "env")
	}
	return keys
}

// applyWorktree sets the worktree keys the section names. A list replaces the one before
// it; the nearest file's list is the one in force. A refusal prints a value the section
// sets as [exports.Value] prints it.
func (c *Config) applyWorktree(path string, w *worktreeSection) error {
	if w == nil {
		return nil
	}
	if w.Dir != nil {
		if *w.Dir == "" {
			return exports.Refuse("Set worktree.dir to a directory, or remove it.", "worktree.dir is empty. A directory is relative to the main checkout unless absolute.", "worktree.dir is in "+exports.HidePath(path)+".")
		}
		c.Worktree.Dir = *w.Dir
		c.origins["worktree.dir"] = path
	}
	if w.Name != nil {
		if !strings.Contains(*w.Name, "{branch}") {
			return exports.Refuse("Add {branch} to worktree.name.", fmt.Sprintf("worktree.name is %s, and without {branch} two worktrees share one directory.", exports.Value(*w.Name, true)), "worktree.name is in "+exports.HidePath(path)+".")
		}
		if strings.ContainsAny(*w.Name, `/\`) {
			return exports.Refuse("Remove the slash from worktree.name.", fmt.Sprintf("worktree.name is %s. It is one directory name under worktree.dir.", exports.Value(*w.Name, true)), "worktree.name is in "+exports.HidePath(path)+".")
		}
		c.Worktree.Name = *w.Name
		c.origins["worktree.name"] = path
	}
	if w.Base != nil {
		c.Worktree.Base = *w.Base
		c.origins["worktree.base"] = path
	}
	if w.PR != nil {
		if !strings.HasPrefix(*w.PR, "refs/") || !strings.Contains(*w.PR, "{n}") {
			return exports.Refuse("Set worktree.pr to a ref under refs/ with {n}, as refs/pull/{n}/head.", fmt.Sprintf("worktree.pr is %s, and {n} stands for the change request number.", exports.Value(*w.PR, true)), "worktree.pr is in "+exports.HidePath(path)+".")
		}
		c.Worktree.PR = *w.PR
		c.origins["worktree.pr"] = path
	}
	if w.Branch != nil {
		if *w.Branch != "delete" && *w.Branch != "keep" {
			return exports.Refuse("Set worktree.branch to delete or keep.", fmt.Sprintf("The value is %s.", exports.Value(*w.Branch, true)), "worktree.branch is in "+exports.HidePath(path)+".")
		}
		c.Worktree.Branch = *w.Branch
		c.origins["worktree.branch"] = path
	}
	for _, list := range []struct {
		key     string
		entries []pathEntry
		into    *[]Path
	}{{"worktree.link", w.Link, &c.Worktree.Link}, {"worktree.copy", w.Copy, &c.Worktree.Copy}} {
		if list.entries == nil {
			continue
		}
		paths := []Path{}
		for _, e := range list.entries {
			p, err := worktreePath(path, list.key, e)
			if err != nil {
				return err
			}
			paths = append(paths, p)
		}
		*list.into = paths
		c.origins[list.key] = path
	}
	if w.Run != nil {
		if w.Run.Add != nil {
			c.Worktree.Add = append([]string(nil), w.Run.Add...)
			c.origins["worktree.run.add"] = path
		}
		if w.Run.Remove != nil {
			c.Worktree.Remove = append([]string(nil), w.Run.Remove...)
			c.origins["worktree.run.remove"] = path
		}
	}
	return nil
}

// worktreePath checks one worktree.link or worktree.copy entry of the file at path and
// returns it as a [Path]. A path named alone, or a from written relative, is inside the
// checkout and goes to the same path unless to says otherwise; a from that is absolute
// or starts with ~ comes from outside the checkout and needs a to. A to is relative and
// stays inside the worktree. A refusal prints a path as [exports.Value] prints it.
func worktreePath(path, key string, e pathEntry) (Path, error) {
	from := e.From
	if from == "" {
		return Path{}, exports.Refuse(fmt.Sprintf("Give every entry of %s a path.", key), "An entry is a path inside the checkout, or {from: <path>, to: <path in the worktree>}, and one has none.", key+" is in "+exports.HidePath(path)+".")
	}
	if from == "~" || strings.HasPrefix(from, "~/") {
		home, err := os.UserHomeDir()
		if err != nil {
			return Path{}, caused(err, exports.Refuse(fmt.Sprintf("Set HOME, or write the entry of %s without ~.", key), fmt.Sprintf("%s lists %s, and the home directory is unknown: %s.", key, exports.Value(from, false), err), key+" is in "+exports.HidePath(path)+"."))
		}
		from = filepath.Join(home, from[1:])
	}
	to := e.To
	switch {
	case filepath.IsAbs(from) && !e.mapping:
		return Path{}, exports.Refuse(fmt.Sprintf("Write the entry of %s with a from and a to.", key), fmt.Sprintf("%s lists %s, which is not a path inside the checkout.", key, exports.Value(e.From, true)), fmt.Sprintf("Write it as {from: %s, to: <path in the worktree>}.", exports.Value(e.From, false)), key+" is in "+exports.HidePath(path)+".")
	case filepath.IsAbs(from):
		from = filepath.Clean(from)
		if to == "" {
			return Path{}, exports.Refuse(fmt.Sprintf("Add a to to the entry of %s.", key), fmt.Sprintf("%s lists %s with no to, and a path from outside the checkout sets where it goes.", key, exports.Value(e.From, false)), fmt.Sprintf("Write it as {from: %s, to: <path in the worktree>}.", exports.Value(e.From, false)), key+" is in "+exports.HidePath(path)+".")
		}
	default:
		if !insideRel(from) {
			return Path{}, exports.Refuse(fmt.Sprintf("Set the entry of %s to a path inside the checkout.", key), fmt.Sprintf("%s lists %s, which is not one.", key, exports.Value(from, true)), key+" is in "+exports.HidePath(path)+".")
		}
		if to == "" {
			to = from
		}
	}
	if !insideRel(to) {
		return Path{}, exports.Refuse(fmt.Sprintf("Set the to of the entry of %s to a path inside the worktree.", key), fmt.Sprintf("%s maps %s to %s, which is not one.", key, exports.Value(e.From, false), exports.Value(to, true)), key+" is in "+exports.HidePath(path)+".")
	}
	return Path{From: from, To: to}, nil
}

// insideRel reports whether p is a relative path that stays inside the directory it is
// relative to.
func insideRel(p string) bool {
	clean := filepath.Clean(p)
	return p != "" && !filepath.IsAbs(p) && clean != "." && clean != ".." && !strings.HasPrefix(clean, ".."+string(filepath.Separator))
}

// read decodes one file. An unknown key is an error, and so are a YAML alias, a second
// document and an apiVersion other than [stack.APIVersion] or a retired spelling of it.
// A file naming no apiVersion is read as the newest format this qory reads, which is
// that one: the file is a repository's or a machine's own, not a delivered document, so
// it need carry no version to bump. A file naming a retired spelling is read as that
// format too, and the spelling is kept so the compose can say the line wants rewriting.
func read(path string) (file, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return file{}, exports.ReadError(path, err)
	}
	return parse(path, data)
}

// parse is [read] of data, the content of the file at path.
func parse(path string, data []byte) (file, error) {
	var f file
	if err := exports.RefuseAliases(path, data); err != nil {
		return f, err
	}
	dec := yaml.NewDecoder(strings.NewReader(string(data)))
	dec.KnownFields(true)
	if err := dec.Decode(&f); err != nil && !errors.Is(err, io.EOF) {
		return f, exports.DecodeError(path, err)
	}
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return f, exports.Refuse("Keep one YAML document in the configuration file.", "A configuration is one document, and the file contains more.", "The file is "+exports.HidePath(path)+".")
	}
	if f.APIVersion == "" {
		f.APIVersion = stack.APIVersion
	}
	current, err := exports.ResolveAPIVersion(f.APIVersion)
	if err != nil {
		return f, exports.AtPath(path, err)
	}
	if current != f.APIVersion {
		f.retired, f.APIVersion = f.APIVersion, current
	}
	if f.Exports != nil {
		if err := f.Exports.Validate(); err != nil {
			return f, exports.AtPath(path, err)
		}
	}
	return f, nil
}

// launchOf reads one harness.launch entry: the command has to be a word when set, every
// argument group a word or more, and every variable an environment variable name other
// than qory's own. A refusal prints the runtime's name and a variable's name as
// [accesskey.ShownName] prints them.
func launchOf(path, name string, l launchSection) (Launch, error) {
	key := "harness.launch." + accesskey.ShownName(name, false)
	var out Launch
	if l.Command != nil {
		if strings.TrimSpace(*l.Command) == "" {
			return out, exports.Refuse(fmt.Sprintf("Set %s.command to the program, or remove it.", key), "An empty command is no program. Leave it out for the runtime's program.", key+" is in "+exports.HidePath(path)+".")
		}
		out.Command = *l.Command
	}
	if l.Args != nil {
		out.Args = [][]string{}
		for i, g := range *l.Args {
			if len(g) == 0 {
				return out, exports.Refuse(fmt.Sprintf("Set %s.args[%d] to a word or a list of words.", key, i), "The group is empty.", key+" is in "+exports.HidePath(path)+".")
			}
			out.Args = append(out.Args, []string(g))
		}
	}
	if l.Env != nil {
		out.Env = map[string]string{}
		for k, v := range l.Env {
			if !envName.MatchString(k) {
				return out, exports.Refuse(fmt.Sprintf("Rename each variable in %s.env to an environment variable name.", key), fmt.Sprintf("%s is not an environment variable name.", accesskey.ShownName(k, false)), key+" is in "+exports.HidePath(path)+".")
			}
			if k == "QORY_HARNESS_HOME" {
				return out, exports.Refuse(fmt.Sprintf("Remove QORY_HARNESS_HOME from %s.env.", key), "Every launch sets it to the home.", key+" is in "+exports.HidePath(path)+".")
			}
			out.Env[k] = v
		}
	}
	return out, nil
}

// sortedNames lists a map's keys in order, so the rows and the origins do not follow
// map order.
func sortedNames[V any](m map[string]V) []string {
	names := make([]string, 0, len(m))
	for k := range m {
		names = append(names, k)
	}
	sort.Strings(names)
	return names
}

// String is the entry as a row prints it: the variables, the command and the groups on
// one line, with a field the runtime's own left out. A variable's name prints as
// [accesskey.ShownName] prints it, and its value, the command and each word of a group
// as [exports.Value] prints them.
func (l Launch) String() string {
	var parts []string
	for _, k := range sortedNames(l.Env) {
		parts = append(parts, accesskey.ShownName(k, false)+"="+exports.Value(l.Env[k], false))
	}
	if l.Command != "" {
		parts = append(parts, exports.Value(l.Command, false))
	}
	for _, g := range l.Args {
		parts = append(parts, strings.Join(exports.Values(g), " "))
	}
	return strings.Join(parts, " ")
}

// Row is one effective value and where it came from.
type Row struct {
	// Key is the setting as the file writes it: harness.runtime, git.timeout, env.NAME.
	Key string
	// Value is the effective value as text; "(stack)" for a runtime or model the stack
	// decides, "(remote HEAD)" for a worktree base no file set.
	Value string
	// Origin is the file that set the value, or [Default].
	Origin string
}

// Origin is the file that set the key, written as a row writes it, or [Default].
func (c Config) Origin(key string) string {
	if o, ok := c.origins[key]; ok {
		return o
	}
	return Default
}

// SetBy lists, in name order, the keys under section, such as "worktree", whose value
// came from the file at path.
func (c Config) SetBy(path, section string) []string {
	var keys []string
	for _, key := range sortedNames(c.origins) {
		if strings.HasPrefix(key, section+".") && c.origins[key] == path {
			keys = append(keys, key)
		}
	}
	return keys
}

// Rows lists every effective value with its origin: the qory ranges when a file sets
// one, the fixed keys, the worktree lists that are set, the variables after them in
// name order, and the exports when the root's file lists any. A value a file sets prints
// as [exports.Value] prints it, and a name in a key or a value as [accesskey.ShownName]
// prints it.
func (c Config) Rows() []Row {
	runtime, model, effort := "(stack)", "(stack)", "(none)"
	if c.Runtime != nil {
		runtime = strings.Join(exports.Values(c.Runtime), ", ")
	}
	if c.Model != "" {
		model = exports.Value(c.Model, false)
	}
	if c.Effort != "" {
		effort = exports.Value(c.Effort, false)
	}
	update := "never"
	if c.Update {
		update = "always"
	}
	base := exports.Value(c.Worktree.Base, false)
	if base == "" {
		base = "(remote HEAD)"
	}
	home, links := exports.Value(c.Home, false), c.Links
	if home == "" {
		home = DefaultHome
	}
	if links == "" {
		links = "(by home)"
	}
	cache := exports.Value(c.Git.Cache, false)
	if cache == "" {
		cache, _ = source.CacheDir()
	}
	var rows []Row
	for _, r := range c.Qory {
		rows = append(rows, Row{"qory", r.Qory.String(), r.File})
	}
	rows = append(rows,
		Row{"harness.runtime", runtime, c.origins["harness.runtime"]},
		Row{"harness.model", model, c.origins["harness.model"]},
		Row{"harness.effort", effort, c.origins["harness.effort"]},
		Row{"harness.force", fmt.Sprint(c.Force), c.origins["harness.force"]},
		Row{"harness.update", update, c.origins["harness.update"]},
		Row{"harness.home", home, c.origins["harness.home"]},
		Row{"harness.links", links, c.origins["harness.links"]},
		Row{"worktree.dir", exports.Value(c.Worktree.Dir, false), c.origins["worktree.dir"]},
		Row{"worktree.name", exports.Value(c.Worktree.Name, false), c.origins["worktree.name"]},
		Row{"worktree.base", base, c.origins["worktree.base"]},
		Row{"worktree.branch", c.Worktree.Branch, c.origins["worktree.branch"]},
	)
	if c.Worktree.PR != "" {
		rows = append(rows, Row{"worktree.pr", exports.Value(c.Worktree.PR, false), c.origins["worktree.pr"]})
	}
	for _, list := range []struct {
		key   string
		items []string
	}{{"worktree.link", pathStrings(c.Worktree.Link)}, {"worktree.copy", pathStrings(c.Worktree.Copy)}, {"worktree.run.add", exports.Values(c.Worktree.Add)}, {"worktree.run.remove", exports.Values(c.Worktree.Remove)}} {
		if len(list.items) > 0 {
			rows = append(rows, Row{list.key, strings.Join(list.items, ", "), c.origins[list.key]})
		}
	}
	for _, name := range module.Tiers {
		t, ok := c.Tiers[name]
		if !ok {
			if t, ok = c.RepoTiers[name]; !ok {
				continue
			}
		}
		rows = append(rows, Row{"harness.tiers." + name, TierValue(t), t.From})
	}
	for _, name := range sortedNames(c.Launch) {
		rows = append(rows, Row{"harness.launch." + accesskey.ShownName(name, false), c.Launch[name].String(), c.origins["harness.launch."+name]})
	}
	rows = append(rows,
		Row{"git.timeout", c.Git.Timeout.String(), c.origins["git.timeout"]},
		Row{"git.cache", cache, c.origins["git.cache"]},
	)
	names := make([]string, 0, len(c.Env))
	for name := range c.Env {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		rows = append(rows, Row{"env." + accesskey.ShownName(name, false), exports.Value(c.Env[name], false), c.origins["env."+name]})
	}
	rows = append(rows, c.Forager.Rows()...)
	if e := c.Exports; e != nil {
		rows = append(rows,
			Row{"exports.dir.stacks", exports.Value(e.Dir.Stacks, false), e.File},
			Row{"exports.dir.modules", exports.Value(e.Dir.Modules, false), e.File},
			Row{"exports.stacks", listOrNone(accesskey.ShownNames(e.Stacks)), e.File},
			Row{"exports.modules", listOrNone(moduleEntries(e)), e.File},
		)
	}
	return rows
}

// TierValue is a tier entry as a row prints it: the model id, then the effort when the
// entry sets one, "claude-opus-5-5, effort max", each as [exports.Value] prints it.
func TierValue(t stack.Tier) string {
	if t.Effort == "" {
		return exports.Value(t.Model, false)
	}
	return exports.Value(t.Model, false) + ", effort " + exports.Value(t.Effort, false)
}

// pathStrings is each path as [Path.String] prints it.
func pathStrings(paths []Path) []string {
	var out []string
	for _, p := range paths {
		out = append(out, p.String())
	}
	return out
}

// moduleEntries is the modules of e as exports.modules writes them, each name as
// [accesskey.ShownNames] prints it: the name, or {name: <name>, path: <path>} for a
// module listed with a path.
func moduleEntries(e *exports.Exports) []string {
	if len(e.Paths) == 0 {
		return accesskey.ShownNames(e.Modules)
	}
	var entries []string
	for _, name := range e.Modules {
		entry := accesskey.ShownName(name, false)
		if path, ok := e.Paths[name]; ok {
			entry = "{name: " + entry + ", path: " + exports.Value(path, false) + "}"
		}
		entries = append(entries, entry)
	}
	return entries
}

// listOrNone joins names for a row, "(none)" for an empty list.
func listOrNone(names []string) string {
	if len(names) == 0 {
		return "(none)"
	}
	return strings.Join(names, ", ")
}
