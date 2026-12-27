package cmd

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/qoryai/forager/accesskey"

	"github.com/qoryai/qory/internal/compose"
	"github.com/qoryai/qory/internal/config"
	"github.com/qoryai/qory/internal/exports"
	"github.com/qoryai/qory/internal/modelplace"
	modulepkg "github.com/qoryai/qory/internal/module"
	"github.com/qoryai/qory/internal/render"
	"github.com/qoryai/qory/internal/ui"
)

// modelVariablesError is the refusal of the model variables a compose found: a fix line
// and a cause line per variable and place, then the [render.ModelCheck.Why] of each
// runtime checked that has one.
type modelVariablesError struct{ lines []string }

func (e *modelVariablesError) Error() string { return strings.Join(e.lines, "\n") }

// checkModelVariables refuses every place that sets one of a runtime's model variables,
// the model.overrides of its Forager descriptor, for a session on this home, for each
// runtime the home holds after the compose that has them: the module's settings fragment
// at the runtime's [render.EnvSetter.EnvAt] and its manifest's export, the configuration's
// env and harness.launch.<runtime>.env. For a [render.ModelChecker] it also refuses them
// in the settings file of the ConfigDir the launch sets, and, with readsSettings, in the
// checkout's settings files and the user's: a home inside the checkout, or a walled run
// with no run key, whose agent reads those. A settings file that is not JSON is not
// checked, and its row comes back; one qory cannot read stops the compose with the read
// error.
func checkModelVariables(res *compose.Result, conf config.Config, runtimes []render.Runtime, at places, readsSettings bool) ([][2]string, error) {
	overrides := map[string][]string{}
	var checked []render.Runtime
	var shared []string
	for _, rt := range runtimes {
		if p, _ := modelplace.Of(rt.Name()); len(p.Overrides) > 0 {
			overrides[rt.Name()] = p.Overrides
			checked = append(checked, rt)
			shared = append(shared, p.Overrides...)
		}
	}
	for _, rt := range checked {
		if err := checkConfigDir(res, conf, runtimes, rt, at); err != nil {
			return nil, err
		}
	}
	var lines []string
	add := func(key, place string) {
		lines = append(lines, "Remove "+key+" from "+place+".\n  "+place+" sets "+key+", a model variable.")
	}
	for _, rt := range checked {
		s, ok := rt.(render.EnvSetter)
		if !ok {
			continue
		}
		file, path := s.EnvAt()
		fragment := "settings/" + rt.Name() + "/" + file
		key := strings.Join(path, ".")
		for _, name := range modelNames(overrides[rt.Name()], envIn(res.Settings[rt.Name()][file], path)) {
			add(key+"."+name, fragment+" in module "+accesskey.ShownName(res.SetBy(fragment+"/"+key+"."+name), false))
		}
	}
	for _, name := range modelNames(shared, res.Exported) {
		add("env."+name, modulepkg.ManifestName+" in module "+accesskey.ShownName(res.Exported[name], false))
	}
	// The configuration's env line has the variable alone; the other lines have the key
	// under env.
	for _, name := range modelNames(shared, conf.Env) {
		add(name, "env in "+ui.Short(conf.Origin("env."+name), at.root))
	}
	for _, rt := range checked {
		if l, ok := conf.Launch[rt.Name()]; ok {
			for _, name := range modelNames(overrides[rt.Name()], l.Env) {
				add("env."+name, "harness.launch."+rt.Name()+".env in "+ui.Short(conf.Origin("harness.launch."+rt.Name()), at.root))
			}
		}
	}
	// Each file is read at path and shown as shown; place is the line's place, shown and
	// what follows it. Its variables are at key, for the runtime's names.
	type file struct {
		path, shown, place string
		key                []string
		names              []string
	}
	under := written(res, runtimes, at)
	var replace []string
	var read []file
	var why []string
	for _, rt := range checked {
		c, ok := rt.(render.ModelChecker)
		if !ok {
			continue
		}
		mc := c.ModelCheck()
		if mc.Why != "" {
			why = append(why, mc.Why)
		}
		name, key := c.EnvAt()
		var files []file
		if readsSettings {
			for _, rel := range mc.Checkout {
				files = append(files, file{filepath.Join(at.root, filepath.FromSlash(rel)), rel, rel + " in the checkout", key, overrides[rt.Name()]})
			}
			if user := userSettings(mc, name); user != "" {
				files = append(files, file{user, ui.Short(user, ""), ui.Short(user, ""), key, overrides[rt.Name()]})
			}
		}
		if path := launchSettings(res, conf, rt, at); path != "" && !slices.ContainsFunc(files, func(f file) bool { return f.path == path }) {
			shown := ui.Short(path, at.root)
			files = append(files, file{path, shown, shown, key, overrides[rt.Name()]})
		}
		// A settings file that is a link into a path the compose writes is refused before
		// any is read: the compose may change what it points at after the check. The
		// checkout's file of the settings file's name is skipped when it is the link qory
		// writes to the home's.
		own := filepath.Join(at.home, rt.Name(), name)
		for _, f := range files {
			steps := fileSteps(f.path, f.place != f.shown)
			if f.place != f.shown && filepath.Base(f.path) == name && len(steps) > 0 && (filepath.Clean(steps[0]) == own || resolvedHome(steps[0]) == resolvedHome(own)) {
				continue
			}
			// The checkout's files and the user's; the ConfigDir file was checked with its
			// value.
			if f.place != f.shown || f.path == userSettings(mc, name) {
				if u, inside := insideAny(steps, under); inside {
					link, into := modulepkg.Escape(exports.Value(f.shown, false)), modulepkg.Escape(exports.Value(ui.Short(u, at.root), false))
					replace = append(replace, "Replace the link "+link+" with a file.\n  "+link+" is a link into "+into+", and qory checks "+link+" for model variables before the compose writes where the link points.")
					continue
				}
			}
			read = append(read, f)
		}
	}
	if len(replace) > 0 {
		return nil, errors.New(strings.Join(replace, "\n"))
	}
	var rows [][2]string
	for _, f := range read {
		env, err := settingsEnv(f.path, f.key)
		var bad *notJSON
		if errors.As(err, &bad) {
			rows = append(rows, [2]string{"skipped", exports.Value(f.shown, false) + "  (not JSON: " + bad.err.Error() + "; qory did not check it for model variables)"})
			continue
		}
		if err != nil {
			return nil, err
		}
		for _, name := range modelNames(f.names, env) {
			add(strings.Join(f.key, ".")+"."+name, f.place)
		}
	}
	if len(lines) > 0 {
		return rows, &modelVariablesError{lines: append(lines, why...)}
	}
	return rows, nil
}

// checkConfigDir refuses a value of rt's [render.ModelCheck.ConfigDir] whose settings the
// compose cannot check: one a module sets, by its export or a settings fragment's
// variables, and one the configuration sets, in env or harness.launch.<runtime>.env, that
// is relative or inside the home. A checkout path a runtime's links take, such as
// .claude/skills, and the checkout-root name a stack links a module as count as inside the
// home: the compose may replace what stands there with a link into it. A runtime that is
// no [render.ModelChecker], or has no ConfigDir, passes.
func checkConfigDir(res *compose.Result, conf config.Config, runtimes []render.Runtime, rt render.Runtime, at places) error {
	c, ok := rt.(render.ModelChecker)
	if !ok || c.ModelCheck().ConfigDir == "" {
		return nil
	}
	configDir := c.ModelCheck().ConfigDir
	title := runtimeTitle(rt)
	var lines []string
	remove := func(key, place string) {
		lines = append(lines, "Remove "+key+" from "+place+".\n  "+place+" sets "+key+", and a module does not choose where "+title+" reads its user settings, because qory checks those settings for model variables.")
	}
	file, path := c.EnvAt()
	fragment := "settings/" + rt.Name() + "/" + file
	key := strings.Join(path, ".")
	if _, ok := envIn(res.Settings[rt.Name()][file], path)[configDir]; ok {
		remove(key+"."+configDir, fragment+" in module "+accesskey.ShownName(res.SetBy(fragment+"/"+key+"."+configDir), false))
	}
	if m, ok := res.Exported[configDir]; ok {
		remove("env."+configDir, modulepkg.ManifestName+" in module "+accesskey.ShownName(m, false))
	}
	cannot := func(where, value string) {
		lines = append(lines, "Set "+configDir+" in "+where+" to an absolute path outside the harness home.\n  "+configDir+" in "+where+" is "+modulepkg.Escape(exports.Value(value, false))+", and qory cannot check the "+title+" settings there for model variables.")
	}
	under := written(res, runtimes, at)
	dir := filepath.Join(at.home, rt.Name())
	if v, ok := conf.Env[configDir]; ok && !checkable(v, at.home, dir, file, under) {
		cannot("env in "+ui.Short(conf.Origin("env."+configDir), at.root), v)
	}
	if l, ok := conf.Launch[rt.Name()]; ok {
		if v, ok := l.Env[configDir]; ok && !checkable(v, at.home, dir, file, under) {
			cannot("harness.launch."+rt.Name()+".env in "+ui.Short(conf.Origin("harness.launch."+rt.Name()), at.root), v)
		}
	}
	if len(lines) > 0 {
		return errors.New(strings.Join(lines, "\n"))
	}
	return nil
}

// written lists the paths the compose writes or may replace with a link: the home, the
// checkout path of each link a runtime of the compose takes, such as .claude/skills, and
// the checkout-root name a stack links each module as. A home outside the checkout is one
// directory per checkout under the --home or harness.home directory, which stands in for
// the home.
func written(res *compose.Result, runtimes []render.Runtime, at places) []string {
	under := []string{at.home}
	if at.dir == "" {
		under[0] = filepath.Dir(at.home)
	}
	for _, rt := range runtimes {
		for _, l := range rt.Links(res) {
			under = append(under, filepath.Join(at.root, l.Checkout))
		}
	}
	for _, m := range res.Modules {
		if m.Link != "" {
			under = append(under, filepath.Join(at.root, m.Link))
		}
	}
	return under
}

// checkable reports whether a settings folder value from the configuration, such as
// CLAUDE_CONFIG_DIR's, is a path qory can check: once ${dir}, ${home} and
// $QORY_HARNESS_HOME are replaced with dir, the runtime's folder in the home, and home's
// paths, it is absolute, filepath.EvalSymlinks resolves it whole, so every part exists and
// every link resolves, and it is outside each path in under, both as written and resolved.
// A path that does not exist yet could become a link into the home, so it is not
// checkable. Its settings file, named name, when it is a link, must lead outside each path
// in under too, at every step of the link and once resolved, since the compose may
// rewrite what the link points through.
func checkable(value, home, dir, name string, under []string) bool {
	v := strings.NewReplacer("${dir}", dir, "${home}", home).Replace(value)
	v = compose.ForHome(v, home).(string)
	if !filepath.IsAbs(v) {
		return false
	}
	seen, _, ok := walk("/", v)
	if !ok {
		return false
	}
	file, _, _ := walk("/", filepath.Join(v, name))
	_, inside := insideAny(append(append([]string{filepath.Clean(v)}, seen...), file...), under)
	return !inside
}

// insideAny reports whether a path in paths is at or under a path in under. Each path in
// under is compared cleaned, resolved whole, and with only its parent resolved: a link the
// compose wrote at it resolves into the home, and a directory that stands there now does
// not. Each path in paths is compared cleaned and with its existing part resolved. The
// path in under that one leads into comes back with true.
func insideAny(paths, under []string) (string, bool) {
	for _, u := range under {
		for _, dir := range []string{filepath.Clean(u), resolvedHome(u), filepath.Join(resolvedHome(filepath.Dir(u)), filepath.Base(u))} {
			for _, p := range paths {
				if within(dir, filepath.Clean(p)) || within(dir, resolvedHome(p)) {
					return u, true
				}
			}
		}
	}
	return "", false
}

// fileSteps are the paths a [walk] of a settings file records from its first link on;
// none when the walk meets no link. A file in the checkout is walked from its folder with
// the links resolved, since the checkout's folder of it is where it belongs; the user's file
// is walked from /. A folder that does not resolve gives none; the read then skips a
// missing file and reports any other error.
func fileSteps(path string, inCheckout bool) []string {
	from, name := "/", path
	if inCheckout {
		dir, err := filepath.EvalSymlinks(filepath.Dir(path))
		if err != nil {
			return nil
		}
		from, name = dir, filepath.Base(path)
	}
	seen, first, _ := walk(from, name)
	if first < 0 {
		return nil
	}
	return seen[first:]
}

// walk resolves path the way the kernel does, component by component from from, a real
// folder such as /. For each component it reads the path so far without following it:
// a folder or file becomes the real path so far; a link has its target recorded as
// written, joined to the real folder so far, and the walk goes on through the target's
// components, from / for an absolute target, then the components left. A .. leads to the
// parent of the real folder so far. It records every real path it reaches, every folder
// and the last file, and each link target. It returns the recorded paths, the index of
// the first link target among them, -1 when it met no link, and false when a component
// is missing or it met more than maxLinks links; the missing path is recorded as well.
func walk(from, path string) ([]string, int, bool) {
	var seen []string
	first, links := -1, 0
	cur := from
	comps := strings.Split(path, string(filepath.Separator))
	if filepath.IsAbs(path) {
		cur = string(filepath.Separator)
	}
	for len(comps) > 0 {
		c := comps[0]
		comps = comps[1:]
		switch c {
		case "", ".":
			continue
		case "..":
			cur = filepath.Dir(cur)
			continue
		}
		next := filepath.Join(cur, c)
		fi, err := os.Lstat(next)
		if err != nil {
			return append(seen, next), first, false
		}
		if fi.Mode()&os.ModeSymlink == 0 {
			cur = next
			seen = append(seen, cur)
			continue
		}
		if links++; links > maxLinks {
			return seen, first, false
		}
		target, err := os.Readlink(next)
		if err != nil {
			return seen, first, false
		}
		if filepath.IsAbs(target) {
			cur = string(filepath.Separator)
		}
		if first < 0 {
			first = len(seen)
		}
		seen = append(seen, filepath.Join(cur, target))
		comps = append(strings.Split(target, string(filepath.Separator)), comps...)
	}
	return seen, first, true
}

// resolvedHome is the home directory path with the links of its longest existing ancestor
// resolved and the rest joined as written, since a first compose has not made the home
// yet.
func resolvedHome(path string) string {
	path = filepath.Clean(path)
	for p := path; ; p = filepath.Dir(p) {
		if r, err := filepath.EvalSymlinks(p); err == nil {
			rel, _ := filepath.Rel(p, path)
			return filepath.Join(r, rel)
		}
		if filepath.Dir(p) == p {
			return path
		}
	}
}

// modelNames are the names of overrides that env sets, sorted.
func modelNames[V any](overrides []string, env map[string]V) []string {
	var names []string
	for name := range env {
		if slices.Contains(overrides, name) {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	return names
}

// envIn is the object at path in settings, nil when there is none.
func envIn(settings map[string]any, path []string) map[string]any {
	var at any = settings
	for _, k := range path {
		m, _ := at.(map[string]any)
		at = m[k]
	}
	env, _ := at.(map[string]any)
	return env
}

// userSettings is the user's settings file, named name, of a runtime with mc: under the
// folder of mc's ConfigDir, else under mc's UserDir in the home folder; "" when the home
// folder is unknown.
func userSettings(mc render.ModelCheck, name string) string {
	if dir := os.Getenv(mc.ConfigDir); dir != "" {
		return filepath.Join(dir, name)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, mc.UserDir, name)
}

// launchSettings is the settings file of the [render.ModelCheck.ConfigDir] value that
// render.LaunchFor gives rt's launch on the home; "" when rt has no ConfigDir, when the
// value is unset or empty, or when the launch variables fail to build. [checkConfigDir]
// has refused a value that is relative or inside the home.
func launchSettings(res *compose.Result, conf config.Config, rt render.Runtime, at places) string {
	c, ok := rt.(render.ModelChecker)
	if !ok || c.ModelCheck().ConfigDir == "" {
		return ""
	}
	override := launchOverride(conf.Launch, rt.Name())
	vars, err := render.LaunchEnv(res, rt, override)
	if err != nil {
		return ""
	}
	l, err := render.LaunchFor(rt, at.home, override, vars)
	if err != nil {
		return ""
	}
	var dir string
	for _, kv := range l.Env() {
		if v, ok := strings.CutPrefix(kv, c.ModelCheck().ConfigDir+"="); ok {
			dir = v
		}
	}
	if dir == "" {
		return ""
	}
	name, _ := c.EnvAt()
	return filepath.Join(dir, name)
}

// notJSON is the JSON decoder's error for a settings file that is not JSON.
type notJSON struct{ err error }

func (e *notJSON) Error() string { return e.err.Error() }

// settingsEnv is the object at key in the settings file at path, nil when the file is
// missing or has none; a link whose target does not exist is not missing. The error is a
// [notJSON] for a file that is not JSON, and the read error for a file qory cannot read.
func settingsEnv(path string, key []string) (map[string]any, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		// A link whose target is not written yet is not a missing file: the target may be
		// written later, and qory cannot check it now.
		if _, lerr := os.Lstat(path); errors.Is(lerr, os.ErrNotExist) {
			return nil, nil
		}
	}
	if err != nil {
		return nil, err
	}
	var settings map[string]any
	if err := json.Unmarshal(data, &settings); err != nil {
		return nil, &notJSON{err: err}
	}
	return envIn(settings, key), nil
}
