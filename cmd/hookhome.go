package cmd

import (
	"fmt"
	"path/filepath"

	"github.com/qoryai/qory/internal/compose"
	"github.com/qoryai/qory/internal/hookrun"
	"github.com/qoryai/qory/internal/render"
)

// hookHomesOf is where and for which session [composeHome] renders the homes of the
// agent hooks, see [buildHookHomes]: the hooks at the end of workflow in session number,
// each home in the folder under, the folder of the run's inputs folder.
type hookHomesOf struct {
	workflow string
	under    string
	number   int
	// plain has the homes in the form of [render.BuildPlain], for a member's program, which
	// starts the agent itself.
	plain bool
}

// hookHome is the home of the session of one agent hook, which [buildHookHomes] renders.
type hookHome struct {
	// hook is the agent hook.
	hook compose.Hook
	// dir is the home, see [hookHomeDir].
	dir string
	// models is, by runtime, the model that the home writes for the hook's agent, see
	// [agentModels], for each runtime the home is built for that writes one.
	models map[string]string
}

// hookHomeDir is the home of the session of the agent hook with the index index at the end
// of workflow session number: <under>/hook-home-<number>-<index>. under is the folder of
// the run's inputs folder, outside the run's folder, since Forager refuses a mount of a
// folder in the run's folder.
func hookHomeDir(under string, number, index int) string {
	return filepath.Join(under, fmt.Sprintf("hook-home-%d-%d", number, index))
}

// buildHookHomes renders, for each agent hook at the end of the workflow of at, a home
// from res, the result of the session's compose, for runtimes, the session's runtimes:
// the hook's agent and the skills it reaches, see [compose.Result.ForAgent], and modules/
// as the session's home has it, with the model each runtime starts the hook's agent on,
// see [hookHome.models]. It runs before res is closed, since a module of a walled run is a
// copy read through its root.
func buildHookHomes(res *compose.Result, at hookHomesOf, runtimes []render.Runtime) ([]hookHome, error) {
	var out []hookHome
	names := make([]string, 0, len(runtimes))
	for _, rt := range runtimes {
		names = append(names, rt.Name())
	}
	for _, h := range hookrun.At(res.Hooks, at.workflow, hookrun.PointEnd) {
		if h.Agent == "" {
			continue
		}
		agent := res.ForAgent(h.Agent)
		dir := hookHomeDir(at.under, at.number, h.Index)
		var err error
		if at.plain {
			err = render.BuildPlain(agent, dir, res.Tiers)
		} else {
			err = render.Build(agent, dir, runtimes...)
		}
		if err != nil {
			return nil, err
		}
		models := map[string]string{}
		for _, rt := range runtimes {
			m, err := agentModels(res, rt, names)
			if err != nil {
				return nil, err
			}
			if model, ok := m[h.Agent]; ok {
				models[rt.Name()] = model
			}
		}
		out = append(out, hookHome{hook: h, dir: dir, models: models})
	}
	return out, nil
}
