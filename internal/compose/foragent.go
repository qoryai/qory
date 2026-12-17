package compose

import (
	"slices"
	"strings"
)

// ForAgent is r for the home of a session that runs as the composed agent name, such as
// the agent of a workflow hook: a copy of r whose entries are that agent and the skills
// it reaches, with [Result.Agent] set to name. A skill is reached when the agent's
// documents, or those of a skill reached, reference it, a role resolved to its entry or
// to each member of its group. The copy has no other agent, skill, command or output
// style; every other kind, the modules and the settings are r's. The copy shares r's
// module roots, so close r, not the copy.
func (r *Result) ForAgent(name string) *Result {
	byKey := map[string]Entry{}
	for _, e := range r.Entries {
		byKey[e.Kind+"/"+e.Name] = e
	}
	keep := map[string]bool{"agents/" + name: true}
	todo := []string{"agents/" + name}
	for len(todo) > 0 {
		e := byKey[todo[0]]
		todo = todo[1:]
		for _, ref := range e.References {
			for _, key := range r.resolved(ref) {
				if strings.HasPrefix(key, "skills/") && !keep[key] {
					keep[key] = true
					todo = append(todo, key)
				}
			}
		}
	}
	out := *r
	out.Agent = name
	out.Entries = slices.DeleteFunc(slices.Clone(r.Entries), func(e Entry) bool {
		switch e.Kind {
		case "agents", "skills", "commands", "output-styles":
			return !keep[e.Kind+"/"+e.Name]
		}
		return false
	})
	return &out
}

// resolved is the entries that ref, a <kind>/<name> reference as written, resolves to:
// the entry a role is bound to, each member of a group role, or ref itself.
func (r *Result) resolved(ref string) []string {
	kind, name, _ := strings.Cut(ref, "/")
	if members, ok := r.Groups[ref]; ok {
		out := make([]string, len(members))
		for i, m := range members {
			out[i] = kind + "/" + m
		}
		return out
	}
	kind, name = r.Resolve(kind, name)
	return []string{kind + "/" + name}
}
