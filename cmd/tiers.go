package cmd

import (
	"fmt"
	"slices"
	"strings"

	"github.com/qoryai/forager/accesskey"

	"github.com/qoryai/qory/internal/compose"
	"github.com/qoryai/qory/internal/config"
	"github.com/qoryai/qory/internal/exports"
	"github.com/qoryai/qory/internal/module"
	"github.com/qoryai/qory/internal/render"
	"github.com/qoryai/qory/internal/stack"
	"github.com/qoryai/qory/internal/ui"
)

// tierFlag is the From of a tier entry the command line set: its model from --tier, and
// its effort, when it has one, from --tier-effort.
const tierFlag = "--tier"

// tierEffortFlag is the flag that sets the effort of a tier entry of the command line.
const tierEffortFlag = "--tier-effort"

// tierFlags reads the values of --tier, each <tier>=<model id>, and of --tier-effort,
// each <tier>=<effort>, into one map by tier: the command line's entries, each with the
// model of --tier and the effort of --tier-effort. A value of another form, a name that
// is not a tier, a tier given twice to one flag, a model that is a tier placeholder and
// an effort for a tier --tier does not map each return an error with the value as given.
// An entry comes whole from one source, so an effort on the command line is for the model
// that --tier maps the tier to.
func tierFlags(values, efforts []string) (map[string]stack.Tier, error) {
	tiers := map[string]stack.Tier{}
	for _, value := range values {
		name, model, ok := strings.Cut(value, "=")
		if !ok || name == "" || model == "" || module.HasControl(value) {
			return nil, fmt.Errorf("--tier %s: write --tier <tier>=<model id>, such as --tier light=claude-haiku-5-5", module.Escape(exports.Value(value, false)))
		}
		if !module.IsTier(name) {
			return nil, module.NotATier("--tier "+exports.Value(value, false), accesskey.ShownName(name, false))
		}
		if _, given := tiers[name]; given {
			return nil, fmt.Errorf("--tier %s is given twice; give each tier once", name)
		}
		if _, placeholder := module.TierOf(model); placeholder {
			return nil, exports.Refuse(fmt.Sprintf("--tier %s: write a model id, not a tier placeholder.", exports.Value(value, false)), fmt.Sprintf("%s goes only in an agent's model.", exports.Value(model, false)))
		}
		tiers[name] = stack.Tier{Model: model, From: tierFlag}
	}
	given := map[string]bool{}
	for _, value := range efforts {
		name, effort, ok := strings.Cut(value, "=")
		if !ok || name == "" || effort == "" || module.HasControl(value) {
			return nil, fmt.Errorf("%s %s: write %s <tier>=<effort>, such as %s thinking=high", tierEffortFlag, module.Escape(exports.Value(value, false)), tierEffortFlag, tierEffortFlag)
		}
		if !module.IsTier(name) {
			return nil, module.NotATier(tierEffortFlag+" "+exports.Value(value, false), accesskey.ShownName(name, false))
		}
		if given[name] {
			return nil, fmt.Errorf("%s %s is given twice; give each tier once", tierEffortFlag, name)
		}
		given[name] = true
		t, mapped := tiers[name]
		if !mapped {
			return nil, fmt.Errorf("%s %s: give %s %s=<model id> as well; the effort is for the model that %s maps the tier to", tierEffortFlag, exports.Value(value, false), tierFlag, name, tierFlag)
		}
		t.Effort = effort
		tiers[name] = t
	}
	return tiers, nil
}

// resolveTiers is the tier map a compose writes: per tier, the flag's entry, else the
// machine's, else the repository's, each entry whole from the one source.
func resolveTiers(flags map[string]stack.Tier, conf config.Config) map[string]stack.Tier {
	out := map[string]stack.Tier{}
	for _, name := range module.Tiers {
		for _, from := range []map[string]stack.Tier{flags, conf.Tiers, conf.RepoTiers} {
			if t, ok := from[name]; ok {
				out[name] = t
				break
			}
		}
	}
	return out
}

// mainModelTier refuses a main model that is a tier placeholder, from the document's
// target.model, the configuration's harness.model or --model, each with where it is set.
func mainModelTier(p *stack.Stack, conf config.Config, model string) error {
	for _, c := range []struct{ key, file, value string }{
		{"target.model", p.File, p.Target.Model},
		{"harness.model", conf.Origin("harness.model"), conf.Model},
		{"--model", "", model},
	} {
		if _, ok := module.TierOf(c.value); ok {
			lines := []string{fmt.Sprintf("%s is a tier placeholder, which goes only in an agent's model.", exports.Value(c.value, false))}
			if c.file != "" {
				lines = append(lines, c.key+" is in "+exports.HidePath(c.file)+".")
			}
			return exports.Refuse("Set "+c.key+" to a model id, not a tier placeholder.", lines...)
		}
	}
	return nil
}

// tierAgents lists, per tier, the composed agents that set it, in name order.
func tierAgents(res *compose.Result) map[string][]string {
	out := map[string][]string{}
	for _, e := range res.Entries {
		if e.Kind == "agents" && e.Tier != "" {
			out[e.Tier] = append(out[e.Tier], e.Name)
		}
	}
	return out
}

// agentModels is qory.agent_models of a session on rt, composed as res into a home for the
// runtimes named home: each agent with a tier that has a map, and the tier's model, when rt
// writes that model into the agent's file, see [render.TierWriter]; {} when rt writes none.
//
// shortcut: an agent whose file sets a model id is not listed, though a runtime that keeps
// the id, as Claude Code does, starts it on that id; list it once a harness agent sets one,
// with a renderer method that says whether the runtime keeps it.
func agentModels(res *compose.Result, rt render.Runtime, home []string) (map[string]string, error) {
	out := map[string]string{}
	runtimes := make([]render.Runtime, 0, len(home))
	for _, name := range home {
		r, err := render.Lookup(name)
		if err != nil {
			return nil, err
		}
		runtimes = append(runtimes, r)
	}
	if _, ok := render.TierWriter(rt, runtimes); !ok || !writesAgents(rt) {
		return out, nil
	}
	for tier, agents := range tierAgents(res) {
		t, mapped := res.Tiers[tier]
		if !mapped {
			continue
		}
		for _, name := range agents {
			out[name] = t.Model
		}
	}
	return out, nil
}

// writesAgents reports whether the runtime places agents at all; a runtime that skips the
// kind already has a row for it.
func writesAgents(rt render.Runtime) bool { return !slices.Contains(rt.Skips(), "agents") }

// checkTierEfforts refuses a tier's effort that a runtime writing efforts into its agents
// does not take, for a tier an agent sets, see [render.TierWriter]. from is shortened
// against root.
func checkTierEfforts(res *compose.Result, runtimes []render.Runtime, root string) error {
	used := tierAgents(res)
	for _, rt := range runtimes {
		am, ok := render.TierWriter(rt, runtimes)
		if !ok || am.AgentEfforts() == nil || !writesAgents(rt) {
			continue
		}
		for _, name := range module.Tiers {
			t, mapped := res.Tiers[name]
			if !mapped || t.Effort == "" || len(used[name]) == 0 || slices.Contains(am.AgentEfforts(), t.Effort) {
				continue
			}
			return fmt.Errorf("Set tier %[1]s's effort to one of %[2]s.\n  Tier %[1]s's effort is %[3]s, which is not an effort of %[4]s agents (from %[5]s)", name, strings.Join(am.AgentEfforts(), ", "), exports.Value(t.Effort, false), rt.Name(), tierEffortFrom(t, root))
		}
	}
	return nil
}

// shownTierValue is a tier entry as [config.TierValue] writes it, with the model and the
// effort as [exports.Value] prints them.
func shownTierValue(t stack.Tier) string {
	return config.TierValue(stack.Tier{Model: exports.Value(t.Model, false), Effort: exports.Value(t.Effort, false)})
}

// tierFrom is where a tier entry came from, for a row or a message: for an entry of the
// command line, --tier, and --tier-effort beside it when the entry has an effort.
func tierFrom(t stack.Tier, root string) string {
	if t.From == tierFlag {
		if t.Effort != "" {
			return tierFlag + " and " + tierEffortFlag
		}
		return tierFlag
	}
	return ui.Short(t.From, root)
}

// tierEffortFrom is where a tier entry's effort came from, for a message: --tier-effort
// for an entry of the command line, since --tier sets no effort, else the entry's file.
func tierEffortFrom(t stack.Tier, root string) string {
	if t.From == tierFlag {
		return tierEffortFlag
	}
	return tierFrom(t, root)
}

// tierRows are the rows of a compose for the tiers its agents set: each tier with the
// model it maps to or that it has none, then, per runtime, a tier's model or effort the
// runtime does not write into its agents in a home of runtimes, see [render.TierWriter].
func tierRows(res *compose.Result, runtimes []render.Runtime, root string) [][2]string {
	used := tierAgents(res)
	who := func(agents []string) (string, bool) {
		if len(agents) == 1 {
			return "agent " + accesskey.ShownName(agents[0], false), false
		}
		return "agents " + strings.Join(accesskey.ShownNames(agents), ", "), true
	}
	var rows [][2]string
	for _, name := range module.Tiers {
		agents := used[name]
		if len(agents) == 0 {
			continue
		}
		w, many := who(agents)
		if t, ok := res.Tiers[name]; ok {
			rows = append(rows, [2]string{"tier", name + "  " + shownTierValue(t) + "  (" + w + "; from " + tierFrom(t, root) + ")"})
			continue
		}
		verbs := "gets no model and runs"
		if many {
			verbs = "get no model and run"
		}
		rows = append(rows, [2]string{"tier", name + "  not mapped  (" + w + " " + verbs + " on the main model; map it with --tier " + name + "=<model id> or harness.tiers)"})
	}
	for _, rt := range runtimes {
		if !writesAgents(rt) {
			continue
		}
		am, writesModel := render.TierWriter(rt, runtimes)
		for _, name := range module.Tiers {
			t, ok := res.Tiers[name]
			if !ok || len(used[name]) == 0 {
				continue
			}
			w, many := who(used[name])
			verb := "runs"
			if many {
				verb = "run"
			}
			_, alone := rt.(render.AloneModel)
			switch {
			case !writesModel && alone:
				rows = append(rows, [2]string{"skipped", "tier " + name + " for " + rt.Name() + "  (qory writes tiers into " + rt.Name() + " agents only in a home composed for " + rt.Name() + " alone; " + w + " " + verb + " on the main model)"})
			case !writesModel:
				rows = append(rows, [2]string{"skipped", "tier " + name + " for " + rt.Name() + "  (" + rt.Name() + " agents have no model setting; " + w + " " + verb + " on the main model)"})
			case t.Effort != "" && am.AgentEfforts() == nil:
				rows = append(rows, [2]string{"skipped", "effort " + exports.Value(t.Effort, false) + " of tier " + name + " for " + rt.Name() + "  (qory writes no effort into " + rt.Name() + " agents; " + w + " " + verb + " at the session's effort)"})
			}
		}
	}
	return rows
}

// untrustedHookRows are the rows of a compose for each hook of a [render.HookTruster] in
// runtimes that the home does not trust, see [render.HookTruster.UntrustedHooks].
func untrustedHookRows(res *compose.Result, runtimes []render.Runtime, home string) [][2]string {
	var rows [][2]string
	for _, rt := range runtimes {
		ht, ok := rt.(render.HookTruster)
		if !ok {
			continue
		}
		for _, u := range ht.UntrustedHooks(res, home) {
			rows = append(rows, [2]string{"skipped", u.Hook + " for " + rt.Name() + "  (" + u.Reason + "; " + render.TitleOf(rt) + " skips it in a run without a wall)"})
		}
	}
	return rows
}
