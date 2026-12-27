package compose

import (
	"fmt"

	"github.com/qoryai/qory/internal/exports"
	"github.com/qoryai/qory/internal/stack"
)

// refuseParts refuses parts of the module name with the exclude that leaves them out, by
// kind, to write in file, the name of the file that lists the module. lines are sentences
// that follow it.
func refuseParts(name, file string, exclude map[string][]string, lines ...string) error {
	return exports.Refuse(fmt.Sprintf("Add these parts to the exclude of module %s in %s.", shown(name), file),
		append([]string{"The parts are " + flowBlock(exclude) + "."}, lines...)...)
}

// Refused is an entry that qory refuses, and Edit the edit of its file that qory asks
// for, a sentence without the file.
type Refused struct {
	Entry Entry
	Edit  string
}

// RefuseEntries refuses parts, entries of the module name that the checks of a review
// session refuse, see [refuseEdits].
func RefuseEntries(res *Result, name string, parts []Refused) error {
	file := stack.FileName
	for _, m := range res.Modules {
		if m.Name == name {
			file = m.ListedIn
		}
	}
	return refuseEdits(name, file, "The stack has a review session, and their frontmatter does not pass its checks.", parts)
}

// refuseEdits refuses parts of the module name, which file lists, for the reason why, a
// sentence, for the person who composes the module: it has the exclude to write first,
// since a module may come from a source that the person does not edit, and then the edit
// of each part.
func refuseEdits(name, file, why string, parts []Refused) error {
	exclude := map[string][]string{}
	lines := []string{why, "Or, if you maintain the module, edit them:"}
	for _, p := range parts {
		exclude[p.Entry.Kind] = append(exclude[p.Entry.Kind], p.Entry.Name)
		lines = append(lines, "  "+shown(p.Entry.Kind)+"/"+shown(p.Entry.Name)+": "+p.Edit)
	}
	return refuseParts(name, file, exclude, lines...)
}
