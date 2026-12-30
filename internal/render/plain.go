package render

import (
	"path/filepath"

	"github.com/qoryai/qory/internal/compose"
	"github.com/qoryai/qory/internal/exports"
	"github.com/qoryai/qory/internal/module"
	"github.com/qoryai/qory/internal/stack"
)

// BuildPlain writes the composed home for a program that did not start with the harness, such
// as the one a member works in: qory tells it the path of a file, and each reference in a file
// is the absolute path of another. So one form fits every program, and it is no [Runtime]: no
// document or flag can set it, and the checkout gets no link to it.
//
// The home has skills/, agents/ and commands/, and what the harness's scripts read beside
// them, see [BuildAt]. It has no hooks, settings or MCP servers, which a program reads when it
// starts. An agent's file has its name, its description and the model that tiers, the map for
// the member's program, has for the agent's tier. It has no model when tiers has none for it,
// as for a program whose models qory does not know, and none of a module's fixed ones, which
// are of one program. The tools of an agent are left out too: no program reads them here.
func BuildPlain(res *compose.Result, home string, tiers map[string]stack.Tier) error {
	at := *res
	at.Home, at.Tiers = home, tiers
	addr := PathsIn(home)
	return replaceHome(home, func(stage string) error {
		if err := buildShared(&at, stage, home, addr, "skills", "commands"); err != nil {
			return err
		}
		ofTier := func(src, front map[string]any) {
			if model, _ := src["model"].(string); model != "" {
				if _, ok := module.TierOf(model); !ok {
					delete(front, "model")
				}
			}
		}
		if err := WriteAgentsEffort(&at, addr, stage, "agents", ".md", "", ofTier, "name", "description", "model"); err != nil {
			return err
		}
		return exports.HideError(SetModes(stage))
	})
}

// PathsIn is the address of a program that reads an entry by its path in home, the home of
// [BuildPlain].
func PathsIn(home string) Address {
	return func(kind, name string) string {
		if kind == "skills" {
			return filepath.Join(home, kind, name, "SKILL.md")
		}
		return filepath.Join(home, kind, name+".md")
	}
}
