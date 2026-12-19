package claude

import (
	"slices"
	"strings"

	"github.com/qoryai/qory/internal/render"
)

// ReadSettings is settings, Claude Code's settings, as JSON with these rules added, each
// once, and every other key as it is, with < > & unescaped:
//
//   - permissions.deny: NotebookEdit, an Edit rule for each folder of p.NoEdit, and two
//     Bash rules for each command of p.Denied, its words joined by spaces, with and
//     without the arguments after them. An Edit rule covers the Write tool too, and a
//     bare Edit or Write would remove the tool from the agent, also in the folders of
//     p.Edit. A deny wins over any allow that the composed settings contain.
//   - permissions.allow: a Bash rule for each command of p.Commands, its words joined
//     by spaces, then a Read rule for each folder of p.Read, each followed by an Edit
//     rule when the folder is one of p.Edit.
//   - permissions.additionalDirectories: p.Read, so that the session can read them under
//     permissions.blockReadsOutsideWorkingDirectories, which a composed module can set
//     and which stops a Read rule there.
//   - permissions.defaultMode: dontAsk, which denies, without a prompt, every tool that
//     no rule allows.
//   - disableAutoMode and permissions.disableBypassPermissionsMode: "disable", so the
//     agent cannot switch to auto or bypassPermissions.
//
// A permissions that is no object, and an allow, a deny or an additionalDirectories that
// is no array, stop it.
func (claude) ReadSettings(settings map[string]any, shown string, p render.ReadPlaces) ([]byte, error) {
	deny := []string{"NotebookEdit"}
	for _, dir := range p.NoEdit {
		if rule := pathRule("Edit", dir); !slices.Contains(deny, rule) {
			deny = append(deny, rule)
		}
	}
	for _, command := range p.Denied {
		words := strings.Join(command, " ")
		for _, rule := range []string{"Bash(" + words + " *)", "Bash(" + words + ")"} {
			if !slices.Contains(deny, rule) {
				deny = append(deny, rule)
			}
		}
	}
	var allow []string
	for _, command := range p.Commands {
		allow = append(allow, "Bash("+strings.Join(command, " ")+" *)")
	}
	for _, dir := range p.Read {
		allow = append(allow, pathRule("Read", dir))
		if slices.Contains(p.Edit, dir) {
			allow = append(allow, pathRule("Edit", dir))
		}
	}
	settings["disableAutoMode"] = "disable"
	return withRules(settings, shown, "a run of a read workflow", deny, allow, p.Read)
}
