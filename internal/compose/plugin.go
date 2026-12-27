package compose

import (
	"fmt"
	"slices"
	"strings"

	"github.com/qoryai/qory/internal/module"
)

// PluginName is the name a rendered plugin has, which a program puts before the name of
// each of its entries: harness:reviewer. An allow rule for an entry contains it.
const PluginName = "harness"

// mergePlugin merges fragment, a part of the module's Claude Code settings that no file
// of the module contains, into the target file of [module.PluginSettings].
func mergePlugin(res *Result, modName string, fragment map[string]any, checkout bool) error {
	runtime, file, _ := strings.Cut(module.PluginSettings, "/")
	if res.Settings[runtime] == nil {
		res.Settings[runtime] = map[string]map[string]any{}
	}
	if res.Settings[runtime][file] == nil {
		res.Settings[runtime][file] = map[string]any{}
	}
	return mergeFragment(res, runtime, file, modName, fragment, nil, checkout)
}

// allowPlugins gives each module that is a plugin alone, which has no place for settings,
// the permissions.allow rules that its entries need in a run: Skill(harness:<name>) for a
// skill or a command, Agent(harness:<name>) for an agent. The rules cover the composed
// entries of res alone, so an entry that an exclude left out gets none, which would allow
// another module's entry of that name. Two more entries get no rule: a skill or a command
// with the name of another module's command or skill, since one rule covers both, and a
// name with *, ( or ), which a rule reads as a pattern. A module that a checkout adds to a
// base gets rules only when the base lets such a module set permissions.allow.
func allowPlugins(res *Result, opened []openedModule, base *Base) error {
	// shared reports whether another module than e's has a skill or a command of e's name.
	shared := func(e Entry) bool {
		return slices.ContainsFunc(res.Entries, func(o Entry) bool {
			return (o.Kind == "skills" || o.Kind == "commands") && o.Name == e.Name && o.Module != e.Module
		})
	}
	for _, o := range opened {
		added := !o.pl.Base && base != nil
		if !o.m.PluginOnly || added && !settingAllowed("permissions.allow", base.Extending.Settings) {
			continue
		}
		var rules []any
		for _, e := range res.Entries {
			if e.Module != o.m.Name || strings.ContainsAny(e.Name, "*()") {
				continue
			}
			tool := ""
			switch e.Kind {
			case "agents":
				tool = "Agent"
			case "skills", "commands":
				if !shared(e) {
					tool = "Skill"
				}
			}
			// A skill and a command of one name have one rule.
			if rule := tool + "(" + PluginName + ":" + e.Name + ")"; tool != "" && !slices.Contains(rules, any(rule)) {
				rules = append(rules, rule)
			}
		}
		if len(rules) == 0 {
			continue
		}
		if err := mergePlugin(res, o.m.Name, map[string]any{"permissions": map[string]any{"allow": rules}}, added); err != nil {
			return module.Prefixed("module "+shown(o.m.Name), err)
		}
	}
	return nil
}

// checkPluginExtending refuses a plugin that ships an entry of a kind the base does not
// allow, or hooks when it does not allow the kind hooks, with the one exclude that leaves
// out every such part. file is the name of the file that lists the module.
func checkPluginExtending(l *module.Module, base *Base, allowed map[string]bool, file string) error {
	exclude := map[string][]string{}
	var ships []string
	for _, e := range l.Entries {
		if e.Kind != "files" && !allowed[e.Kind] {
			exclude[e.Kind] = append(exclude[e.Kind], e.Name)
			ships = append(ships, shown(e.Kind)+"/"+shown(e.Name))
		}
	}
	if l.Hooks != nil && !allowed["hooks"] {
		exclude["settings"] = append(exclude["settings"], module.PluginSettings)
		ships = append(ships, "hooks in hooks/hooks.json")
	}
	if len(exclude) == 0 {
		return nil
	}
	return refuseParts(l.Name, file, exclude,
		fmt.Sprintf("Module %s ships %s.", shown(l.Name), strings.Join(ships, ", ")),
		fmt.Sprintf("The base stack %s lets an extending module ship %s.", base, kindsText(base.Extending.Kinds)))
}

// checkPluginServers refuses the servers of a plugin that l still has after its excludes
// and that no runtime could start, see [module.CheckServer], with the exclude that leaves
// them out. file is the name of the file that lists the module.
func checkPluginServers(l *module.Module, file string) error {
	var parts []Refused
	for _, e := range l.Entries {
		if e.Kind != "mcp" {
			continue
		}
		if fix, cause := module.CheckServer(l.MCP[e.Name]); fix != "" {
			parts = append(parts, Refused{Entry: Entry{Kind: e.Kind, Name: e.Name}, Cause: cause, Edit: fix})
		}
	}
	if len(parts) == 0 {
		return nil
	}
	return refuseEdits(l.Name, file, "qory cannot give these servers to a runtime.", parts)
}
