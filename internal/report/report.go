package report

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/qoryai/forager/accesskey"

	"github.com/qoryai/qory/internal/compose"
	"github.com/qoryai/qory/internal/exports"
	"github.com/qoryai/qory/internal/ui"
)

// Version is the report format version a [New] report contains.
const Version = 1

// NoLinks is the Links value of a compose that wrote nothing into the checkout.
const NoLinks = "none"

// Module is one composed module.
type Module struct {
	// Name is the module's name as its manifest declares it, the name excludes and entries
	// use.
	Name string `json:"name"`
	// Description is the module's description from its manifest, absent when it has none.
	Description string `json:"description,omitempty"`
	// Source is the stack's source as text: the path of a path source, <git>#<ref> for a
	// git source, either followed by " module <name>" for an export.
	Source string `json:"source"`
	// Pin is what the source resolved to: "working-tree" for a path, the commit for a git
	// source.
	Pin string `json:"pin"`
	// Dirty is set when git saw uncommitted changes under the module's directory.
	Dirty bool `json:"dirty,omitempty"`
	// Variant is the variant chosen for the target runtime, absent for a module without one.
	Variant string `json:"variant,omitempty"`
	// Link is the checkout-root name that links to the module's directory, absent when
	// the stack sets none.
	Link string `json:"link,omitempty"`
	// Copied marks a module whose directory lies in the checkout, composed into a home
	// outside it, and every module of a walled run: the home contains copies of its files
	// in place of links to them, so an edit to the module reaches the home on the next
	// compose. Absent otherwise.
	Copied bool `json:"copied,omitempty"`
	// Base marks a module of the base stack, when a checkout's qory.yaml extends one.
	Base bool `json:"base,omitempty"`
}

// Base is the stack a checkout's qory.yaml extends.
type Base struct {
	// Name is the base stack's name.
	Name string `json:"name"`
	// Source is the extends source as the stack writes it.
	Source string `json:"source"`
	// Pin is what the source resolved to: the commit for a git source, "working-tree" for
	// a path.
	Pin string `json:"pin"`
}

// Build is the qory that wrote the report, so two reports of one checkout, from a
// runner and a laptop, show whether the same qory composed them.
type Build struct {
	// Version is the version without a leading v: the release, the tag of a source build
	// at that tag, or the pseudo-version of a source build between tags.
	Version string `json:"version"`
	// Commit is the commit the binary was built from, "" when the build contains none.
	Commit string `json:"commit,omitempty"`
	// Source is "release" for a release build and "source" for a go install or go build.
	Source string `json:"source"`
}

// Entry is one composed entry.
type Entry struct {
	// Kind is one of skills, agents, commands, output-styles, hooks, mcp and files.
	Kind string `json:"kind"`
	// Name is the entry's name within its kind.
	Name string `json:"name"`
	// Module is the name of the module that provides the entry.
	Module string `json:"module"`
	// For is the entry, as <kind>/<name>, that required this one, when the module's only
	// block brought it in for that entry rather than listing it; absent otherwise.
	For string `json:"for,omitempty"`
	// References are the entries the entry's documents reference, as <kind>/<name> keys
	// as written, a role's name included; absent when it references none.
	References []string `json:"references,omitempty"`
	// Tier is the tier the agent's model sets as a placeholder, absent for an agent with
	// a model id or none, and for every other kind.
	Tier string `json:"tier,omitempty"`
}

// Role is one role of the harness and the entry that fills it.
type Role struct {
	// Role is the role as a reference writes it, <kind>/<role>.
	Role string `json:"role"`
	// Agent is the name of the entry of the role's kind that fills the role.
	Agent string `json:"agent"`
	// From is the layer that set the name: "base" for the bind of the stack the
	// checkout's qory.yaml extends, "provides <module>" for a module's provides, and
	// "bind" for the bind of the document composed.
	From string `json:"from"`
	// Group marks a member of a group role, a role that several agents fill: the report
	// has one row per member.
	Group bool `json:"group,omitempty"`
	// Replaced marks a member of a group role that the bind of the document composed
	// replaced, so a reader sees which member the checkout dropped. It fills nothing.
	Replaced bool `json:"replaced,omitempty"`
}

// Tier is the entry a tier the agents use maps to.
type Tier struct {
	// Model is the model id the agents of the tier get.
	Model string `json:"model"`
	// Effort is the effort value the entry sets, absent when it sets none.
	Effort string `json:"effort,omitempty"`
	// From is where the entry was set: --tier, or the absolute path of the qory.yaml.
	From string `json:"from"`
}

// Session is one session of a run in [Report.Sessions]: the gateway's number of the session,
// the runtime it ran on, and the tiers of its compose, as [Report.Tiers] has them, absent when
// no tier has a map.
type Session struct {
	Session int             `json:"session"`
	Runtime string          `json:"runtime"`
	Tiers   map[string]Tier `json:"tiers,omitempty"`
}

// Exclude is one excluded entry.
type Exclude struct {
	// Module is the module the entry was dropped from.
	Module string `json:"module"`
	// Kind is the entry kind the exclude lists.
	Kind string `json:"kind"`
	// Name is the dropped entry's name.
	Name string `json:"name"`
}

// Runtimes are the runtime names of a target. It reads a JSON string, one runtime, as
// well as an array.
type Runtimes []string

// UnmarshalJSON accepts one name or an array of names.
func (r *Runtimes) UnmarshalJSON(data []byte) error {
	var one string
	if err := json.Unmarshal(data, &one); err == nil {
		*r = Runtimes{one}
		return nil
	}
	var many []string
	if err := json.Unmarshal(data, &many); err != nil {
		return fmt.Errorf("target.runtime is one runtime name or a list of them: %w", err)
	}
	*r = many
	return nil
}

// Target is the runtimes and the model the harness was rendered for.
type Target struct {
	// Runtimes are the programs the home contains after the compose, such as claude or
	// codex: the ones the compose targeted first, in the order the stack lists them,
	// then the ones a previous compose wrote, refreshed. The field is always an array, of
	// one name when the home contains one.
	Runtimes Runtimes `json:"runtime"`
	// Model is the model written into the runtime's settings, absent when the stack
	// sets none.
	Model string `json:"model,omitempty"`
	// Effort is the effort value the main agent runs at, absent when the compose has
	// none. A launch passes it in the place the runtime's descriptor lists, such as the flag
	// --effort for claude.
	Effort string `json:"effort,omitempty"`
}

// Worktree is what the report contains of the configuration's worktree section.
type Worktree struct {
	// Base is the repository's base branch, worktree.base resolved.
	Base *WorktreeBase `json:"base,omitempty"`
}

// WorktreeBase is the repository's base branch, resolved against the refs already fetched
// when the report was written: where new work starts, what a pull request targets, what a
// diff is taken against. A reader gets the answer, not worktree.base as written, so it
// derives nothing itself.
type WorktreeBase struct {
	// Branch is the branch's name with no remote before it, what a pull request targets;
	// absent when worktree.base is a tag or a commit.
	Branch string `json:"branch,omitempty"`
	// Ref is what git reads, for a diff or a merge: <remote>/<branch> when the remote
	// has the branch, else the base as the configuration wrote it.
	Ref string `json:"ref"`
	// Source is what selected the base: the absolute path of the file that set
	// worktree.base, "remote HEAD" for the remote's HEAD branch, or "checkout" for the
	// main checkout's current branch, the default of a repository whose remote has no
	// HEAD branch.
	Source string `json:"source"`
}

// Report is one report: the stack and its target, the checkout and home written into, the
// modules with their pins, the entries with their modules, and the excludes.
type Report struct {
	// Version is the format version, the Version constant for a report New built.
	Version int `json:"version"`
	// Stack is the stack's name, from the stack or from the checkout's remote.
	Stack string `json:"stack"`
	// Description is the stack's description, absent when it has none.
	Description string `json:"description,omitempty"`
	// File is the absolute path of the stack file that was composed.
	File string `json:"file"`
	// Target is the runtime and model the harness was rendered for.
	Target Target `json:"target"`
	// Checkout is the absolute path of the git working tree composed into.
	Checkout string `json:"checkout"`
	// Home is the absolute path of the composed tree: .qory/harness in the checkout, or a
	// directory outside it, one per checkout under the root harness.home defines.
	Home string `json:"home"`
	// Links is "none" when the compose wrote nothing into the checkout, no link and no
	// exclude line, so a runtime reads the home through its launch spec; absent when the
	// checkout links into the home.
	Links string `json:"links,omitempty"`
	// Modules are the stack's modules in order.
	Modules []Module `json:"modules"`
	// Entries are the composed entries, sorted by kind then name.
	Entries []Entry `json:"entries"`
	// Excludes are the entries the modules left out, in module order.
	Excludes []Exclude `json:"excludes"`
	// ExcludeLines are the lines the compose keeps in the checkout's .git/info/exclude,
	// each as written there, such as /.qory and /.claude/agents, sorted and each once: the
	// qory directory's line and one line per link that stands in this checkout. Empty when
	// the compose keeps none, as for a home outside the checkout. The repository's
	// worktrees share one exclude file, and the field lists only the lines of this
	// checkout's compose. A tool that checks the exclude file accepts these lines.
	ExcludeLines []string `json:"exclude_lines"`
	// Replaced are the checkout paths whose tracked file or directory the compose removed
	// under --force to put a link there, absent when it replaced none. git checkout --
	// restores each of them, and qory harness remove prints that.
	Replaced []string `json:"replaced,omitempty"`
	// Env are the variables the harness exports, name to value with $QORY_HARNESS_HOME in
	// place of the home, absent when it exports none.
	Env map[string]string `json:"env,omitempty"`
	// LaunchEnv is, per runtime the home holds that has a launch template, the variables
	// the harness sets when the runtime's program starts, beside the template's and
	// QORY_HARNESS_HOME, sorted by name; a runtime the harness sets none for is left out,
	// and so is the field when it sets none for any.
	LaunchEnv map[string][]Var `json:"launch_env,omitempty"`
	// Bind is the harness's single roles, <kind>/<role> to the name of the entry that
	// fills the role, from the base's bind, the modules' provides and the checkout's
	// bind; absent when no single role is set. A group role is in Roles alone.
	Bind map[string]string `json:"bind,omitempty"`
	// Roles are the roles of Bind and one row per member of a group role, sorted by
	// role, each with the layer that set its name, a group's members in their order and
	// the members the checkout's bind replaced after them; absent when no role is set.
	Roles []Role `json:"roles,omitempty"`
	// Tiers is, for each tier an agent sets that has a map, the entry it maps to; a tier
	// an agent sets that is absent here has no map. Absent when no such tier has one.
	Tiers map[string]Tier `json:"tiers,omitempty"`
	// Sessions are the sessions of a run whose documents set shared_run, one row for each
	// session composed so far, in order, each with the runtime and the tier map of its
	// compose; absent for any other compose. qory run writes them after each session's
	// compose, so the report shows what each session ran.
	Sessions []Session `json:"sessions,omitempty"`
	// Egress is the union of the hosts the modules declared, sorted by host, each with
	// the modules that declared it, the target runtime among them for the hosts its
	// program reaches. Absent when no module declares egress, which leaves a run's policy
	// as it is; an empty list when the modules declare egress and list no host between
	// them, which under an enforce policy reaches nothing.
	Egress []Egress `json:"egress,omitzero"`
	// Extensions are the stack's extensions, copied as written, absent when it has
	// none.
	Extensions map[string]any `json:"extensions,omitempty"`
	// Base is the stack the checkout's qory.yaml extends, absent for a stack.
	Base *Base `json:"base,omitempty"`
	// Worktree is the worktree section of the configuration as the compose resolved it,
	// absent when the repository has no base to resolve.
	Worktree *Worktree `json:"worktree,omitempty"`
	// Qory is the build that wrote the report, absent when the build contains no version.
	// The command sets it after [New], which has no information about the binary.
	Qory *Build `json:"qory,omitempty"`
}

// Var is one variable the harness sets when a runtime's program starts.
type Var struct {
	// Name is the variable's name.
	Name string `json:"name"`
	// Value is the value with $QORY_HARNESS_HOME in place of the home.
	Value string `json:"value"`
	// From is where the value comes from: "module <name>" for a module's export,
	// "module <name>, settings/<runtime>/<file>" for a settings fragment's variable, and
	// "configuration" for the configuration's env.
	From string `json:"from"`
	// Fixed is false: every variable of the harness is a default, a value an author
	// wrote, a module's export included. The field stays for a reader of version 1, and
	// a run reads nothing from it: true in a stored report fixes nothing.
	Fixed bool `json:"fixed"`
}

// Vars is a compose's variables in the report's shape.
func Vars(vars []compose.Var) []Var {
	out := make([]Var, 0, len(vars))
	for _, v := range vars {
		out = append(out, Var{Name: v.Name, Value: v.Value, From: v.From})
	}
	return out
}

// ComposeVars is the report's variables in a compose's shape, for a launch: each a
// default, whatever its fixed field says.
func ComposeVars(vars []Var) []compose.Var {
	out := make([]compose.Var, 0, len(vars))
	for _, v := range vars {
		out = append(out, compose.Var{Name: v.Name, Value: v.Value, From: v.From})
	}
	return out
}

// Egress is one declared host and who declared it.
type Egress struct {
	// Host is the declaration as written: a lower-case name or a *. suffix.
	Host string `json:"host"`
	// Modules are the modules that declared it, in stack order, a runtime by its name.
	Modules []string `json:"modules"`
}

// AddEgress adds hosts declared by name, a module's or a runtime's, to the union,
// keeping the hosts sorted and each declarer once per host.
func (r *Report) AddEgress(name string, hosts []string) {
	if r.Egress == nil {
		r.Egress = []Egress{}
	}
	for _, host := range hosts {
		i := sort.Search(len(r.Egress), func(i int) bool { return r.Egress[i].Host >= host })
		if i < len(r.Egress) && r.Egress[i].Host == host {
			if !slices.Contains(r.Egress[i].Modules, name) {
				r.Egress[i].Modules = append(r.Egress[i].Modules, name)
			}
			continue
		}
		r.Egress = slices.Insert(r.Egress, i, Egress{Host: host, Modules: []string{name}})
	}
}

// Hosts are the declared hosts alone, sorted, for Forager: nil when the report has
// no declaration, empty when it declares nothing.
func (r Report) Hosts() []string {
	if r.Egress == nil {
		return nil
	}
	hosts := make([]string, 0, len(r.Egress))
	for _, e := range r.Egress {
		hosts = append(hosts, e.Host)
	}
	return hosts
}

// New builds the report of a result rendered into home for a checkout. The name is the
// stack's name, which the caller resolves, because a stack without one is named after
// the checkout. Modules, entries, excludes and exclude lines come out as empty arrays
// rather than null; env and extensions are left out when empty. The caller fills the
// exclude lines once its link step has run.
func New(res *compose.Result, name, checkout, home string) Report {
	r := Report{
		Version:      Version,
		Stack:        name,
		Description:  res.Stack.Description,
		File:         res.Stack.File,
		Target:       Target{Runtimes: Runtimes(res.Stack.Target.Runtimes), Model: res.Stack.Target.Model, Effort: res.Stack.Target.Effort},
		Checkout:     checkout,
		Home:         home,
		Modules:      []Module{},
		Entries:      []Entry{},
		Excludes:     []Exclude{},
		ExcludeLines: []string{},
		Extensions:   res.Stack.Extensions,
	}
	if len(res.Env) > 0 {
		r.Env = res.Env
	}
	if len(res.Bind) > 0 {
		r.Bind = res.Bind
	}
	for _, role := range res.Roles {
		r.Roles = append(r.Roles, Role{Role: role.Role, Agent: role.Name, From: role.From, Group: role.Group, Replaced: role.Replaced})
	}
	if res.Base != nil {
		r.Base = &Base{Name: res.Base.Name, Source: res.Base.Source, Pin: res.Base.Pin}
	}
	for _, l := range res.Modules {
		r.Modules = append(r.Modules, Module{Name: l.Name, Description: l.Description, Source: l.Source, Pin: l.Pin, Dirty: l.Dirty, Variant: l.Variant, Link: l.Link, Copied: l.Copy, Base: l.Base})
		if l.Egress != nil {
			r.AddEgress(l.Name, l.Egress)
		}
	}
	for _, e := range res.Entries {
		r.Entries = append(r.Entries, Entry{Kind: e.Kind, Name: e.Name, Module: e.Module, For: e.For, References: e.References, Tier: e.Tier})
	}
	for name, t := range res.Tiers {
		if r.Tiers == nil {
			r.Tiers = map[string]Tier{}
		}
		r.Tiers[name] = Tier{Model: t.Model, Effort: t.Effort, From: t.From}
	}
	for _, x := range res.Excludes {
		r.Excludes = append(r.Excludes, Exclude{Module: x.Module, Kind: x.Kind, Name: x.Name})
	}
	return r
}

// Write stores the report as indented JSON with a trailing newline, creating the parent
// directories. It replaces what is at path, a report or a link, through a new temporary
// file beside it renamed into place, so it never writes through a link to a file
// elsewhere.
func Write(path string, r Report) error {
	data, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, "."+filepath.Base(path)+".*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	_, err = f.Write(append(data, '\n'))
	if err == nil {
		err = f.Chmod(0o644)
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		err = os.Rename(tmp, path)
	}
	if err != nil {
		os.Remove(tmp)
	}
	return err
}

// Read loads a stored report. It does not check the version, so a caller that reads only one
// version compares [Report.Version] itself. A missing file returns the os error, which a
// caller matches with errors.Is and [os.ErrNotExist].
func Read(path string) (Report, error) {
	var r Report
	data, err := os.ReadFile(path)
	if err != nil {
		return r, err
	}
	if err := json.Unmarshal(data, &r); err != nil {
		return r, fmt.Errorf("%s: %w", path, err)
	}
	return r, nil
}

// Print writes the report for a person: the stack and target, the paths, then the modules,
// the entries and the excludes as tables, with the excludes left out when there are none.
// Paths are shortened against the checkout. Print returns nil; the error result is there for
// the callers that check one.
func (r Report) Print(w io.Writer) error {
	u := ui.New(w)
	u.Title(accesskey.ShownName(r.Stack, false), strings.TrimSpace(strings.Join(accesskey.ShownNames(r.Target.Runtimes), ", ")+" "+exports.Value(r.Target.Model, false)))
	return r.PrintBody(w)
}

// PrintBody writes everything [Report.Print] writes except the title line, for a caller that
// has printed a title of its own.
func (r Report) PrintBody(w io.Writer) error {
	u := ui.New(w)
	fields := [][2]string{{"file", exports.Value(ui.Short(r.File, r.Checkout), false)}}
	if r.Description != "" {
		fields = append(fields, [2]string{"about", exports.Value(r.Description, false)})
	}
	if r.Base != nil {
		fields = append(fields, [2]string{"extends", accesskey.ShownName(r.Base.Name, false) + "  " + exports.URL(r.Base.Source) + "  " + r.Base.Pin})
	}
	fields = append(fields, [2]string{"checkout", exports.Value(ui.Short(r.Checkout, ""), false)}, [2]string{"home", exports.Value(ui.Short(r.Home, r.Checkout), false)})
	if r.Links != "" {
		fields = append(fields, [2]string{"links", r.Links})
	}
	if r.Target.Effort != "" {
		fields = append(fields, [2]string{"effort", exports.Value(r.Target.Effort, false)})
	}
	if r.Worktree != nil && r.Worktree.Base != nil {
		b := r.Worktree.Base
		fields = append(fields, [2]string{"base branch", exports.Value(b.Ref, false) + "  (" + exports.Value(ui.Short(b.Source, r.Checkout), false) + ")"})
	}
	if r.Qory != nil {
		fields = append(fields, [2]string{"qory", strings.TrimSpace(r.Qory.Version + "  " + r.Qory.Commit + "  " + r.Qory.Source)})
	}
	u.Fields(fields)
	u.Blank()
	u.Heading("Modules")
	var rows [][]string
	for _, l := range r.Modules {
		pin := l.Pin
		if l.Dirty {
			pin += " (dirty)"
		}
		row := []string{accesskey.ShownName(l.Name, false), exports.URL(l.Source), pin}
		if l.Variant != "" {
			row = append(row, "variant "+accesskey.ShownName(l.Variant, false))
		}
		if l.Link != "" {
			row = append(row, "linked as "+accesskey.ShownName(l.Link, false))
		}
		if l.Copied {
			row = append(row, "copied")
		}
		if l.Base {
			row = append(row, "base")
		}
		if l.Description != "" {
			row = append(row, exports.Value(l.Description, false))
		}
		rows = append(rows, row)
	}
	u.Table(rows)
	u.Blank()
	u.Heading("Entries")
	rows = nil
	for _, e := range r.Entries {
		row := []string{accesskey.ShownName(e.Kind+"/"+e.Name, false), accesskey.ShownName(e.Module, false)}
		if e.For != "" {
			row = append(row, "required by "+accesskey.ShownName(e.For, false))
		}
		if len(e.References) > 0 {
			row = append(row, "references "+strings.Join(accesskey.ShownNames(e.References), ", "))
		}
		rows = append(rows, row)
	}
	u.Table(rows)
	if len(r.Bind) > 0 || len(r.Roles) > 0 {
		u.Blank()
		u.Heading("Bind")
		rows = nil
		// layer is a row's from column, the module's name printed as a name is.
		layer := func(f string) string {
			layer, module, _ := strings.Cut(f, " ")
			if module != "" {
				layer += " " + accesskey.ShownName(module, false)
			}
			return layer
		}
		listed := map[string]bool{}
		for _, role := range r.Roles {
			row := []string{accesskey.ShownName(role.Role, false), accesskey.ShownName(role.Agent, false), layer(role.From)}
			switch {
			case role.Replaced:
				row = append(row, "replaced by bind")
			case role.Group:
				row = append(row, "group")
			}
			listed[role.Role] = true
			rows = append(rows, row)
		}
		// A report written before roles has the bind alone.
		for _, role := range sorted(r.Bind) {
			if !listed[role] {
				rows = append(rows, []string{accesskey.ShownName(role, false), accesskey.ShownName(r.Bind[role], false)})
			}
		}
		u.Table(rows)
	}
	if r.Egress != nil {
		u.Blank()
		u.Heading("Egress")
		rows = nil
		for _, e := range r.Egress {
			rows = append(rows, []string{e.Host, strings.Join(accesskey.ShownNames(e.Modules), ", ")})
		}
		if len(rows) == 0 {
			u.Text("declared: nothing")
		}
		u.Table(rows)
	}
	if len(r.Excludes) > 0 {
		u.Blank()
		u.Heading("Excludes")
		rows = nil
		for _, x := range r.Excludes {
			rows = append(rows, []string{accesskey.ShownName(x.Module, false), accesskey.ShownName(x.Kind+"/"+x.Name, false)})
		}
		u.Table(rows)
	}
	if rows := r.envRows(); len(rows) > 0 {
		u.Blank()
		u.Heading("Env")
		u.Table(rows)
	}
	if len(r.Extensions) > 0 {
		u.Blank()
		u.Heading("Extensions")
		rows = nil
		for _, key := range sorted(r.Extensions) {
			// A map's keys take a row each, one level down; any other value is one row.
			if values, ok := r.Extensions[key].(map[string]any); ok && len(values) > 0 {
				for _, sub := range sorted(values) {
					value, _ := json.Marshal(values[sub])
					rows = append(rows, []string{accesskey.ShownName(key+"."+sub, false), exports.Value(string(value), false)})
				}
				continue
			}
			value, _ := json.Marshal(r.Extensions[key])
			rows = append(rows, []string{accesskey.ShownName(key, false), exports.Value(string(value), false)})
		}
		u.Table(rows)
	}
	return nil
}

// envRows are the Env table's rows: every variable a launch sets, once for all the
// runtimes it is the same for, as a default, which every one of them is, and where it
// comes from. A report without launch variables, for a runtime with no launch template,
// lists the exported variables as they are.
func (r Report) envRows() [][]string {
	var rows [][]string
	if len(r.LaunchEnv) == 0 {
		for _, name := range sorted(r.Env) {
			rows = append(rows, []string{accesskey.ShownName(name, false), exports.Value(r.Env[name], false)})
		}
		return rows
	}
	seen := map[Var]bool{}
	var vars []Var
	for _, rt := range r.Target.Runtimes {
		for _, v := range r.LaunchEnv[rt] {
			if !seen[v] {
				seen[v] = true
				vars = append(vars, v)
			}
		}
	}
	sort.SliceStable(vars, func(i, j int) bool { return vars[i].Name < vars[j].Name })
	for _, v := range vars {
		rows = append(rows, []string{accesskey.ShownName(v.Name, false), exports.Value(v.Value, false), "default, " + exports.HidePath(v.From)})
	}
	return rows
}

// sorted lists a map's keys in order, so the printed rows do not follow map order.
func sorted[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
