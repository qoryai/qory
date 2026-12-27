package render

import (
	"bytes"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/qoryai/qory/internal/compose"
	"github.com/qoryai/qory/internal/exports"
	"github.com/qoryai/qory/internal/module"
)

// IsReviewAgent reports whether e is a member of a group role that the review_group of a
// workflow of the stack names: a reviewer of a review session, whose agent file runs no
// command, see [CommandGuard].
func IsReviewAgent(res *compose.Result, e compose.Entry) bool {
	if e.Kind != "agents" || res.Stack == nil {
		return false
	}
	for _, w := range res.Stack.Workflows {
		if w.ReviewGroup != "" && slices.Contains(res.Groups["agents/"+w.ReviewGroup], e.Name) {
			return true
		}
	}
	return false
}

// HasReviewSession reports whether a workflow of the stack of res has a review_group,
// so that a review session may start any agent of the harness.
func HasReviewSession(res *compose.Result) bool {
	if res.Stack == nil {
		return false
	}
	for _, w := range res.Stack.Workflows {
		if w.ReviewGroup != "" {
			return true
		}
	}
	return false
}

// CommandGuard is a runtime that can run a review session: it writes the agent file of a
// reviewer so that the agent cannot run a command, and it has the arguments and the
// settings that limit the session's main agent to the commands of a review. For a
// runtime that is not one, the agent file of a reviewer stops the build, and a review
// session stops before it starts. A run applies the settings only for a guard that is a
// [SettingsInliner] too, see [ReviewGuard]. A runtime adds its guard by implementing
// these methods in its package, with no change to shared code.
type CommandGuard interface {
	// CheckAgent returns an error, with the fix first, for a, an agent file as the module
	// wrote it, before qory edits it. It must stop every file that the runtime could read
	// in another way than qory does. It reads a.Source and parses the file no further.
	CheckAgent(a AgentCheck) error
	// CheckEntry returns an error, with the fix first, for d, a skill or a command of a
	// stack with a review session as the runtime reads it, see [EntryCheck], when its
	// frontmatter may set a key that the check does not allow: with such a key, the
	// runtime can allow the review session a tool or a command past its settings. It
	// reads d.Source.
	CheckEntry(d EntryCheck) error
	// WithoutCommands returns data, the agent file of the reviewer name at path, written
	// so that the agent cannot run a command, or an error with the fix first. It must
	// fail closed: a file that it cannot write in that form stops the build.
	WithoutCommands(data []byte, path, name string) ([]byte, error)
	// ReviewArgs are the arguments that limit the tools of a review session's main
	// agent.
	ReviewArgs() []string
	// ReviewSettings returns settings, the settings of the harness as one JSON object,
	// as the JSON of the settings of a review session at p: its main agent may run only
	// the commands of a review, read only p.Read, edit only p.Write and never p.NoEdit,
	// and the runtime denies, with no prompt, every other command and edit. Every other
	// key of settings stays as it is. shown is the settings file as an error shows it,
	// "" for none. The error starts with the fix.
	ReviewSettings(settings map[string]any, shown string, p ReviewPlaces) ([]byte, error)
}

// ReviewPlaces are the places of a review session that [CommandGuard.ReviewSettings]
// limits its main agent to.
type ReviewPlaces struct {
	// Home is the harness's home.
	Home string
	// Read are the folders that the session reads, in this order.
	Read []string
	// Write is the one folder that the session writes, one of Read.
	Write string
	// NoEdit are the folders that the session must never edit, such as the copy that it
	// reviews.
	NoEdit []string
}

// ReviewGuard returns rt as the [CommandGuard] of a review session, or false when rt is
// no CommandGuard or no [SettingsInliner]: a run passes the settings of
// [CommandGuard.ReviewSettings] with the flag of the SettingsInliner, so a guard without
// one cannot apply them.
func ReviewGuard(rt Runtime) (CommandGuard, bool) {
	guard, ok := rt.(CommandGuard)
	if _, inlines := rt.(SettingsInliner); !ok || !inlines {
		return nil, false
	}
	return guard, true
}

// CheckWriterGuard is a runtime that writes the settings of the session that writes the
// locked checks: the session of a workflow that the before_session.pushed_by of a workflow
// of the stack names. Its settings allow only the commands of that session, so a command
// cannot change the harness's home, push a lock past the checks script, or run tests past
// it. A runtime with no CheckWriterGuard, or with no [SettingsInliner], stops that session
// before it starts, see [CheckWriterGuardOf]. A runtime adds its guard by implementing the
// method in its package, with no change to shared code.
type CheckWriterGuard interface {
	// CheckWriterSettings returns settings, the settings of the harness as one JSON object,
	// as the JSON of the settings of the session at p: the runtime denies, with no prompt,
	// every command that is not one of the session, and every edit of a git folder. Every
	// other key of settings stays as it is. shown is the settings file as an error shows
	// it, "" for none. The error starts with the fix.
	CheckWriterSettings(settings map[string]any, shown string, p CheckWriterPlaces) ([]byte, error)
}

// CheckWriterPlaces are the places of the session that writes the locked checks, which
// [CheckWriterGuard.CheckWriterSettings] limits its agents to.
type CheckWriterPlaces struct {
	// Home is the harness's home.
	Home string
	// Artifacts are the folders of the run's artifact files, where artifact pull writes:
	// the session may use any of them, so each gets the rules of the artifact folder.
	Artifacts []string
	// Locks are the artifact types whose versions the session pushes, each the
	// before_session.artifact of a workflow whose pushed_by is the session's workflow.
	Locks []string
	// Write are the folders of the checkout that the session edits, in this order.
	Write []string
	// Inputs is the run's inputs folder, with inputs.json, outputs.json and
	// open-findings.json, at the same path in the wall.
	Inputs string
	// Workflow is the name of the session's workflow.
	Workflow string
	// ChangeRequests are the names of the run's change request folders other than ".", each
	// at .qory/change-requests/<name> in the checkout, each once.
	ChangeRequests []string
}

// CheckWriterGuardOf returns rt as the [CheckWriterGuard] of the session that writes the
// locked checks, or false when rt is no CheckWriterGuard or no [SettingsInliner], as
// [ReviewGuard] does.
func CheckWriterGuardOf(rt Runtime) (CheckWriterGuard, bool) {
	guard, ok := rt.(CheckWriterGuard)
	if _, inlines := rt.(SettingsInliner); !ok || !inlines {
		return nil, false
	}
	return guard, true
}

// Edit is the refusal of a file of a module that asks for an edit of it.
type Edit struct {
	// Do is the edit, such as "Remove the key tools", and Then its rest after the file, such
	// as ", or remove it", or "". In joins File to Do, such as "from the", and File is what
	// the error calls the file: its kind and its path.
	Do, In, File, Then string
	// Cause is why the runtime or qory does not take the file, with no full stop at its end.
	Cause string
	// Err is the error that caused the refusal, nil for none.
	Err error
}

// Error is the edit with the file on line 1, and the cause on line 2. A cause without the
// file has it on line 3, since a dispatched run shows no line 1.
func (e *Edit) Error() string {
	in := e.In
	if !strings.HasPrefix(in, ",") {
		in = " " + in
	}
	text := e.Do + in + " " + e.File + e.Then + ", then run again\n  " + e.Cause
	if !strings.Contains(e.Cause, e.File) {
		text += ".\n  The file is the " + e.File + "."
	}
	return text
}

// Unwrap returns the error that caused the refusal.
func (e *Edit) Unwrap() error { return e.Err }

// Row is the edit without the file, a sentence for a list whose rows name the file.
func (e *Edit) Row() string { return e.Do + e.Then + "." }

// RowCause is the cause without the file, a sentence for the same list.
func (e *Edit) RowCause() string {
	return strings.Replace(e.Cause, " of the "+e.File, "", 1) + "."
}

// EntryCheck is the file of a skill or a command that [CommandGuard.CheckEntry] checks.
type EntryCheck struct {
	// Data is the file as the runtime reads it, with its references and [module.PluginRoot]
	// replaced, and Source is Data split by [SplitAgent].
	Data   []byte
	Source AgentSource
	// Path is the file's path, and Kind is what an error calls the file: [SkillFile] or
	// [CommandFile].
	Path, Kind string
}

// The kinds of an [EntryCheck].
const (
	SkillFile   = "skill"
	CommandFile = "command"
)

// AgentCheck is an agent file that [CommandGuard.CheckAgent] checks.
type AgentCheck struct {
	// Data is the file as the module wrote it, and Source is Data split by [SplitAgent].
	Data   []byte
	Source AgentSource
	// Path is the file's path, and Name the name of its entry.
	Path, Name string
	// Review is whether the agent is a reviewer of a review session, see
	// [IsReviewAgent], and ReviewSession whether the stack has a review session, see
	// [HasReviewSession].
	Review, ReviewSession bool
}

// ReviewerAgent is what an error calls the file of a reviewer, and AgentFile any other.
const (
	ReviewerAgent = "reviewer agent"
	AgentFile     = "agent"
)

// AgentSource is an agent file split at its frontmatter.
type AgentSource struct {
	// Front is the frontmatter between the fences as written, "" with HasFront false.
	Front    string
	HasFront bool
	// Rest is everything after the closing fence's line, as written.
	Rest string
	// Keys is the frontmatter as [module.ParseDocument] decodes it.
	Keys map[string]any
}

// MaxAgentFront is the largest frontmatter of an agent file that qory reads, see
// [module.MaxAgentFront]. The compose stops a larger one first.
const MaxAgentFront = module.MaxAgentFront

// SplitAgent splits data, and returns the error of [module.ParseDocument], as the fix of
// the file of the kind kind, for data whose frontmatter does not parse. A frontmatter of
// more than [MaxAgentFront] bytes stops it before the parse. A byte order mark is
// dropped, as Claude Code does.
func SplitAgent(data []byte, path, kind string) (AgentSource, error) {
	file := kind + " " + exports.HidePath(path)
	data = bytes.TrimPrefix(data, []byte("\ufeff"))
	text := string(data)
	src, closed := AgentSource{Rest: text}, true
	if first, _, _ := strings.Cut(text, "\n"); strings.TrimSuffix(first, "\r") == "---" {
		closed = false
		start := len(first) + 1
		for pos := start; pos < len(text) && !closed; {
			line, next := text[pos:], len(text)
			if i := strings.IndexByte(line, '\n'); i >= 0 {
				line, next = line[:i], pos+i+1
			}
			if strings.TrimRight(line, " \t\r") == "---" {
				src = AgentSource{Front: strings.TrimSuffix(text[start:pos], "\n"), HasFront: true, Rest: text[next:]}
				closed = true
			}
			pos = next
		}
	}
	if n := len(module.FrontText(data)); n > MaxAgentFront {
		return AgentSource{}, &Edit{Do: "Shorten the frontmatter", In: "of the", File: file, Then: " to 64 KiB or less",
			Cause: fmt.Sprintf("The frontmatter of the %s has %d bytes", file, n)}
	}
	doc, err := module.ParseDocument(data, path)
	if yaml := errors.Unwrap(err); yaml != nil {
		return AgentSource{}, &Edit{Do: "Fix the frontmatter", In: "of the", File: file, Err: err,
			Cause: "The frontmatter of the " + file + " does not parse: " + strings.Join(strings.Fields(yaml.Error()), " ")}
	}
	if err != nil || !closed {
		return AgentSource{}, &Edit{Do: "Fix the frontmatter", In: "of the", File: file, Err: err,
			Cause: "The frontmatter of the " + file + " is not closed"}
	}
	// [module.ParseDocument] drops a second byte order mark, and Claude Code does not.
	if src.HasFront {
		src.Keys = doc.Front
	}
	return src, nil
}

// CheckFence returns an error when the first line of data is the frontmatter fence with
// spaces or tabs after it: [module.ParseDocument] and [module.SetFront] read only a bare
// fence as the start of frontmatter, so they would treat the file as having none. kind is
// what the error calls the file.
func CheckFence(data []byte, path, kind string) error {
	first, _, _ := strings.Cut(strings.TrimPrefix(string(data), "\ufeff"), "\n")
	first = strings.TrimSuffix(first, "\r")
	if first != "---" && strings.TrimRight(first, " \t") == "---" {
		return &Edit{Do: "Remove the spaces after --- on line 1", In: "of the", File: kind + " " + exports.HidePath(path),
			Cause: "Line 1 has a space or a tab after ---, and qory reads the frontmatter only when line 1 is exactly ---"}
	}
	return nil
}
