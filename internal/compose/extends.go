package compose

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/BurntSushi/toml"
	"github.com/qoryai/forager/accesskey"

	"github.com/qoryai/qory/internal/exports"
	"github.com/qoryai/qory/internal/module"
	"github.com/qoryai/qory/internal/source"
	"github.com/qoryai/qory/internal/stack"
)

// Base is the stack a checkout's qory.yaml appends to, as the report records it.
type Base struct {
	// Name is the base stack's name, or the name of the directory that contains it.
	Name string
	// Source is the extends source as the stack writes it.
	Source string
	// Pin is what the source resolved to: the commit for a git source, "working-tree" for
	// a path.
	Pin string
	// Commit is the full commit id a git source resolved to, "" for a path.
	Commit string
	// Ref is the git source's ref as the stack writes it, "" for a path.
	Ref string
	// Previous is the pin the last compose recorded for the base, when this compose
	// resolved it to another commit, such as a branch that moved; "" otherwise.
	Previous string
	// Warning is set when the base's remote could not be reached and the cached commit was
	// kept; see [source.Resolved.Warning].
	Warning string
	// Extending is what the base lets an extending module ship.
	Extending *stack.Extending
	// Qory is the range of qory versions the base is written for, empty for none. The
	// command checks the running qory against it, as it does the checkout's own.
	Qory stack.Constraint
	// RetiredAPIVersion is the apiVersion the base's file declared when it is a retired
	// spelling of the current one, "" otherwise, so the command can report that the base
	// wants the line rewritten.
	RetiredAPIVersion string
}

// NamedBase is the name the report records for the base of a [source.Named] compose
// whose stack file has no name.
const NamedBase = "base"

// String returns the base for a message, <name>@<pin>.
func (b *Base) String() string { return shown(b.Name) + "@" + b.Pin }

// LoadBase resolves the base stack p extends and returns the stack to compose, the
// base's modules first and closed, with the base recorded for the result. It is
// [stack.Extend] with the base fetched: the extends source selects a directory that
// contains [stack.FileName]; pin is the commit the last report recorded for it, "" for
// none, and the source resolves the way a module's does, with opts.Memo shared with the
// modules. A stack, which extends nothing, comes back as it is with a nil base.
//
// A git source that cannot be fetched is a [*source.FetchError] whose message reports
// that the stack is not reachable from here, because a base is usually reachable from the
// machine that runs the harness and not from every laptop.
//
// With a [source.Named] in opts.Git, each error shows the base as [source.Named.Base]
// does, and a base whose file has no name is recorded as [NamedBase], not by its
// folder, which is part of its address.
func LoadBase(p *stack.Stack, pin string, opts Options) (*stack.Stack, *Base, error) {
	if p.Extends.Path == "" && p.Extends.Git == "" {
		return p, nil, nil
	}
	so := source.Options{Pin: pin, Update: opts.Update, Cache: opts.Cache, Timeout: opts.Timeout, Context: opts.Context, Memo: opts.Memo, Git: opts.Git}
	var named *source.Named
	if opts.Git != nil && opts.Git.Named != nil {
		named = opts.Git.Named
		so.Name = named.Base()
	}
	src, err := source.Resolve(p.Dir(), p.Extends, so)
	var fetch *source.FetchError
	switch {
	case errors.As(err, &fetch):
		return nil, nil, fmt.Errorf("Run qory on a machine that can reach the base stack.\n  The stack %s is not reachable from here: %w", p.Extends.Shown(), err)
	case err != nil && named != nil:
		return nil, nil, fmt.Errorf("Check %s.\n  %w", named.Base(), exports.HideError(err))
	case err != nil:
		return nil, nil, fmt.Errorf("Check the stack in extends.\n  %w\n  extends is %s.", exports.HideError(err), p.Extends.Shown())
	}
	file := filepath.Join(src.Dir, stack.FileName)
	if err := baseInClone(p, src, file, named); err != nil {
		return nil, nil, err
	}
	base, err := stack.Load(file)
	switch {
	case errors.Is(err, os.ErrNotExist) && named != nil:
		return nil, nil, exports.Refuse(fmt.Sprintf("Check the folder of %s.", named.Base()), fmt.Sprintf("The repository of %s has no %s in the folder it is set to.", named.Base(), stack.FileName))
	case errors.Is(err, os.ErrNotExist):
		return nil, nil, exports.Refuse("Check the folder in extends.", fmt.Sprintf("%s contains no %s.", exports.Value(src.Dir, false), stack.FileName),
			"extends is "+p.Extends.Shown()+".")
	case err != nil:
		return nil, nil, exports.HideError(err)
	}
	merged, b, err := ExtendOn(p, base, src.Pin)
	if err != nil {
		return nil, nil, err
	}
	if named != nil && base.Name == "" {
		b.Name = NamedBase
	}
	b.Ref, b.Commit, b.Previous, b.Warning = p.Extends.Ref, src.Commit, src.Previous, src.Warning
	return merged, b, nil
}

// baseInClone stops a git base, src, whose stack file, file, or whose repository's
// qory.yaml, which [stack.Load] reads at the root of the clone, is a link that leads
// outside the clone: the file it leads to could be any file on this machine. With named
// set, the error shows the base by its phrase and no folder. A base read by a path is
// not checked.
func baseInClone(p *stack.Stack, src source.Resolved, file string, named *source.Named) error {
	if src.Clone == "" {
		return nil
	}
	out, err := source.LinksOut(src.Clone, file)
	switch {
	case err != nil:
		return err
	case out && named != nil:
		return exports.Refuse(fmt.Sprintf("Make the %s link in the folder of %s point inside its repository.", stack.FileName, named.Base()),
			fmt.Sprintf("The %s in the folder of %s links outside its repository.", stack.FileName, named.Base()))
	case out:
		return exports.Refuse(fmt.Sprintf("Make the %s link in the base stack point inside the repository.", stack.FileName),
			fmt.Sprintf("The %s of the base stack links outside its repository.", stack.FileName), "extends is "+p.Extends.Shown()+".")
	}
	config, err := exports.File(src.Clone)
	if err != nil || config == "" {
		// A clone with both names is an error the reader of the file reports.
		return nil
	}
	out, err = source.LinksOut(src.Clone, config)
	switch {
	case err != nil:
		return err
	case out && named != nil:
		return exports.Refuse(fmt.Sprintf("Make the %s link at the root of %s point inside its repository.", filepath.Base(config), named.Base()),
			fmt.Sprintf("The %s at the root of %s links outside its repository.", filepath.Base(config), named.Base()))
	case out:
		return exports.Refuse(fmt.Sprintf("Make the %s link at the root of the base stack's repository point inside it.", filepath.Base(config)),
			fmt.Sprintf("The %s at the root of the base stack's repository links outside it.", filepath.Base(config)), "extends is "+p.Extends.Shown()+".")
	}
	return nil
}

// ExtendOn returns the stack the checkout's document p composes on base, a stack the
// caller has read, with the base recorded for the result: [LoadBase] once the base is
// on disk, and what compose -f does with the stack it selects in a checkout whose
// document extends one. p.Extends is the base as the report records it, and pin is
// what it resolved to.
func ExtendOn(p, base *stack.Stack, pin string) (*stack.Stack, *Base, error) {
	merged, err := stack.Extend(base, p)
	if err != nil {
		if p.File == "" {
			return nil, nil, err
		}
		return nil, nil, fmt.Errorf("%w\n  The extending stack is in %s.", err, exports.HidePath(p.File))
	}
	b := &Base{Name: base.Name, Source: p.Extends.String(), Pin: pin, Extending: base.Extending, Qory: base.Qory, RetiredAPIVersion: base.RetiredAPIVersion}
	if b.Name == "" {
		b.Name = filepath.Base(base.Dir())
	}
	return merged, b, nil
}

// checkExtending refuses what an extending module ships beyond what the base allows: an
// entry of a kind outside extending.kinds, a file outside the extending.files prefixes,
// AGENTS.md without extending.instructions, and a settings fragment setting a key outside
// extending.settings. Each message names the module, what it ships and the base. For a
// plugin, whose files the person does not edit, it has the exclude to write in file, the
// name of the file that lists the module.
func checkExtending(l *module.Module, base *Base, file string) error {
	allowed := map[string]bool{}
	for _, k := range base.Extending.Kinds {
		allowed[k] = true
	}
	if l.Manifest != nil && l.Manifest.Plugin {
		if err := checkPluginExtending(l, base, allowed, file); err != nil {
			return err
		}
	}
	for _, e := range l.Entries {
		if e.Kind == "files" {
			if !stack.FileAllowed(e.Name, base.Extending.Files) {
				return exports.Refuse(fmt.Sprintf("Remove the file from module %s.", shown(l.Name)),
					fmt.Sprintf("Module %s ships files/%s.", shown(l.Name), exports.HidePath(e.Name)),
					fmt.Sprintf("The base stack %s lets an extending module ship files under %s.", base, filesText(base.Extending.Files)))
			}
			continue
		}
		if !allowed[e.Kind] {
			return exports.Refuse(fmt.Sprintf("Remove %s/%s from module %s.", shown(e.Kind), shown(e.Name), shown(l.Name)),
				fmt.Sprintf("Module %s ships %s/%s.", shown(l.Name), shown(e.Kind), shown(e.Name)),
				fmt.Sprintf("The base stack %s lets an extending module ship %s.", base, kindsText(base.Extending.Kinds)))
		}
	}
	if l.Instructions != "" && !base.Extending.Instructions {
		return exports.Refuse(fmt.Sprintf("Remove %s from module %s.", module.InstructionsName, shown(l.Name)),
			fmt.Sprintf("Module %s ships %s.", shown(l.Name), module.InstructionsName),
			fmt.Sprintf("The base stack %s lets an extending module ship no instructions.", base))
	}
	runtimes := make([]string, 0, len(l.Settings))
	for rt := range l.Settings {
		runtimes = append(runtimes, rt)
	}
	sort.Strings(runtimes)
	for _, rt := range runtimes {
		files := make([]string, 0, len(l.Settings[rt]))
		for f := range l.Settings[rt] {
			files = append(files, f)
		}
		sort.Strings(files)
		for _, f := range files {
			keys, err := leafKeys(l.Settings[rt][f])
			if err != nil {
				return module.Prefixed("module "+shown(l.Name), err)
			}
			for _, key := range keys {
				if !settingAllowed(key, base.Extending.Settings) {
					return exports.Refuse(fmt.Sprintf("Remove %s from the settings of module %s.", shown(key), shown(l.Name)),
						fmt.Sprintf("Module %s sets %s in settings/%s/%s.", shown(l.Name), shown(key), shown(rt), exports.HidePath(f)),
						fmt.Sprintf("The base stack %s lets an extending module set %s.", base, settingsText(base.Extending.Settings)))
				}
			}
		}
	}
	return nil
}

// settingAllowed reports whether a dotted key path is one of the allowed paths or under
// one of them.
func settingAllowed(key string, allowed []string) bool {
	for _, a := range allowed {
		if key == a || strings.HasPrefix(key, a+".") {
			return true
		}
	}
	return false
}

// leafKeys lists the dotted key paths a settings fragment sets, sorted: every scalar and
// every list, at any depth, and an empty map by its own path.
func leafKeys(path string) ([]string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		err = exports.HideError(err)
		return nil, module.Caused(err, "Check that you can read the settings fragment of "+exports.ModulePlace+".", err.Error())
	}
	doc := map[string]any{}
	switch filepath.Ext(path) {
	case ".json":
		err = json.Unmarshal(data, &doc)
	case ".toml":
		err = toml.Unmarshal(data, &doc)
	default:
		return nil, exports.Refuse("Rename the settings fragment of "+exports.ModulePlace+" to end in .json or .toml.", "A settings fragment ends in .json or .toml.", "The file is "+exports.HidePath(path)+".")
	}
	if err != nil {
		err = exports.HideValueError(err, "")
		return nil, module.Caused(err, "Correct the settings fragment of "+exports.ModulePlace+".", err.Error(), "The file is "+exports.HidePath(path)+".")
	}
	var keys []string
	var walk func(prefix string, v any)
	walk = func(prefix string, v any) {
		m, ok := v.(map[string]any)
		if !ok || len(m) == 0 {
			keys = append(keys, prefix)
			return
		}
		for k, e := range m {
			key := k
			if prefix != "" {
				key = prefix + "." + k
			}
			walk(key, e)
		}
	}
	for k, v := range doc {
		walk(k, v)
	}
	sort.Strings(keys)
	return keys, nil
}

// kindsText lists kinds for a message, "nothing" for none.
func kindsText(kinds []string) string {
	if len(kinds) == 0 {
		return "no entries"
	}
	return strings.Join(accesskey.ShownNames(kinds), ", ")
}

// filesText lists allowed file prefixes for a message, "no path" for none.
func filesText(prefixes []string) string {
	if len(prefixes) == 0 {
		return "no path"
	}
	return strings.Join(exports.Values(prefixes), ", ")
}

// settingsText lists allowed settings paths for a message, "no settings" for none.
func settingsText(keys []string) string {
	if len(keys) == 0 {
		return "no settings"
	}
	return strings.Join(accesskey.ShownNames(keys), ", ")
}
