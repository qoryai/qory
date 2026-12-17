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
}

// hookHome is the home of the session of one agent hook, which [buildHookHomes] renders.
type hookHome struct {
	// hook is the agent hook.
	hook compose.Hook
	// dir is the home, see [hookHomeDir].
	dir string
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
// as the session's home has it. It runs before res is closed, since a module of a walled
// run is a copy read through its root.
func buildHookHomes(res *compose.Result, at hookHomesOf, runtimes []render.Runtime) ([]hookHome, error) {
	var out []hookHome
	for _, h := range hookrun.At(res.Hooks, at.workflow, hookrun.PointEnd) {
		if h.Agent == "" {
			continue
		}
		agent := res.ForAgent(h.Agent)
		dir := hookHomeDir(at.under, at.number, h.Index)
		if err := render.Build(agent, dir, runtimes...); err != nil {
			return nil, err
		}
		out = append(out, hookHome{hook: h, dir: dir})
	}
	return out, nil
}
