// Package sessionguard decides the tool calls of a session whose commands and files qory
// limits: a review session, and the session that writes the locked checks. It knows no
// runtime. A runtime whose settings cannot state the limits asks it for each call, through
// a hook, see [github.com/qoryai/qory/internal/render.HomeGuard].
package sessionguard

import (
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Rules are the limits of one session.
type Rules struct {
	// Commands are the forms of the commands that the session may run, and Denied those that
	// it may not, over Commands. A * in a form is any text, and \* the character *.
	Commands []string `json:"commands"`
	Denied   []string `json:"denied,omitempty"`
	// Read are the folders whose files the session may read, and the files that it may read
	// alone, which [Rules.View] shows none of, since they are no images. Excluded are the names
	// of the files that it may not read, each a pattern of [path.Match].
	Read     []string `json:"read"`
	Excluded []string `json:"excluded,omitempty"`
	// Write are the folders whose files the session may write, but in no git folder, and
	// NoEdit those it may not write, over Write.
	Write  []string `json:"write"`
	NoEdit []string `json:"no_edit,omitempty"`
	// Reviewers are the agents of a review: each runs no command, starts no agent and
	// writes one file, <name>.json in a folder of Write.
	Reviewers []string `json:"reviewers,omitempty"`
}

// The refusals. The agent reads them, so each starts with what to do instead.
const (
	textReviewerCommand = "Read files with qory_review: a reviewer runs no command."
	textCommand         = "Run only the commands that your workflow's skills list, as they write them. Read files with qory_review.\nThe command %s is none of them."
	textUnread          = "Write the command as plain words, with any special character in single quotes, and no redirect, variable, substitution or comment. Read files with qory_review.\nqory cannot read %s in the command."
	textReviewerStart   = "Go on alone: a reviewer starts no agent and writes to none."
	textReviewerEdit    = "Write only your report, %s.json, in the reports folder.\nThe call writes %s."
	textEdit            = "Write only in the folders that this session may change: %s.\nThe call writes %s."
	textGit             = "Write no file of a git folder.\nThe call writes %s."
	textRead            = "Read only files in the folders of this session: %s.\nThe call reads %s."
	textExcluded        = "Leave this file out: it can hold secrets.\nThe call reads %s."
)

// reviewer reports whether agent, "" for the session's main agent, is a reviewer.
func (r Rules) reviewer(agent string) bool { return agent != "" && slices.Contains(r.Reviewers, agent) }

// Start returns the refusal of a call with which agent starts another agent or writes to
// one, nil when it may.
func (r Rules) Start(agent string) error {
	if r.reviewer(agent) {
		return errors.New(textReviewerStart)
	}
	return nil
}

// Command returns the refusal of text, a shell command of agent, nil when agent may run it:
// each simple command of text matches a form of r.Commands and none of r.Denied. A form is
// matched with the words as the shell passes them, so quotes hide no word from it.
func (r Rules) Command(agent, text string) error {
	if r.reviewer(agent) {
		return errors.New(textReviewerCommand)
	}
	commands, err := split(text)
	if err != nil {
		return err
	}
	for _, words := range commands {
		denied := slices.ContainsFunc(r.Denied, func(form string) bool { return matches(form, words, " ") })
		if denied || !slices.ContainsFunc(r.Commands, func(form string) bool { return matches(form, words, "\x00") }) {
			return fmt.Errorf(textCommand, Shown(strings.Join(words, " ")))
		}
	}
	return nil
}

// Edit returns the refusal of a call of agent that writes, moves or deletes the file at p, a
// path absolute or relative to the folder dir, nil when agent may.
func (r Rules) Edit(agent, dir, p string) error {
	named, opened, err := places(dir, p)
	if err != nil {
		return fmt.Errorf(textEdit, strings.Join(r.Write, ", "), Shown(p))
	}
	for _, real := range opened {
		if r.reviewer(agent) {
			if !slices.ContainsFunc(r.Write, func(w string) bool { return real == filepath.Join(realOf(w), agent+".json") }) {
				return fmt.Errorf(textReviewerEdit, agent, Shown(p))
			}
			continue
		}
		if inside(r.NoEdit, real) || !inside(r.Write, real) {
			return fmt.Errorf(textEdit, strings.Join(r.Write, ", "), Shown(p))
		}
		if inGit(named) || inGit(real) {
			return fmt.Errorf(textGit, Shown(p))
		}
	}
	return nil
}

// View returns the refusal of a call that reads the file at p, a path absolute or relative
// to the folder dir, nil when the session may read it.
func (r Rules) View(dir, p string) error {
	named, opened, err := places(dir, p)
	if err != nil {
		return fmt.Errorf(textRead, strings.Join(r.Read, ", "), Shown(p))
	}
	for _, real := range opened {
		if !inside(r.Read, real) {
			return fmt.Errorf(textRead, strings.Join(r.Read, ", "), Shown(p))
		}
		if Excludes(r.Excluded, named) || Excludes(r.Excluded, real) {
			return fmt.Errorf(textExcluded, Shown(p))
		}
	}
	return nil
}

// places are p, absolute or relative to dir, as it is named, and each file that a runtime
// can open for it: p as the operating system resolves it, a link before a .. that follows
// it, and p with each .. taken by name first, as Codex does.
func places(dir, p string) (named string, opened []string, err error) {
	named = p
	if !filepath.IsAbs(p) {
		named = dir + "/" + p
	}
	if p == "" {
		return "", nil, errors.New("no path")
	}
	for _, form := range []string{named, filepath.Clean(named)} {
		real, err := realPath(form)
		if err != nil {
			return "", nil, err
		}
		opened = append(opened, real)
	}
	return named, opened, nil
}

// inside reports whether p, a real path, is below one of folders.
func inside(folders []string, p string) bool {
	return slices.ContainsFunc(folders, func(f string) bool { return Within(realOf(f), p) })
}

// Excludes reports whether the name of the file at p matches one of patterns, in any case of
// its letters, as a disk that ignores case reads it.
func Excludes(patterns []string, p string) bool {
	fold := func(name string) string { return strings.ToLower(strings.ToUpper(name)) }
	return slices.ContainsFunc(patterns, func(pattern string) bool {
		ok, _ := path.Match(fold(pattern), fold(filepath.Base(p)))
		return ok
	})
}

// Shown is text as a refusal prints it: quoted, and cut at 200 characters.
func Shown(text string) string {
	if utf8.RuneCountInString(text) > 200 {
		text = string([]rune(text)[:200]) + "…"
	}
	return strconv.Quote(text)
}

// inGit reports whether a part of p is a git folder or file, .git, in any case of its
// letters, as a disk that ignores case reads it.
func inGit(p string) bool {
	return slices.ContainsFunc(strings.Split(p, "/"), func(part string) bool { return strings.EqualFold(part, ".git") })
}

// Within reports whether p is a path below dir, both clean and absolute.
func Within(dir, p string) bool {
	return strings.HasPrefix(p, strings.TrimSuffix(dir, "/")+"/")
}

// realOf is [realPath] of folder, or folder itself when that fails.
func realOf(folder string) string {
	if real, err := realPath(folder); err == nil {
		return real
	}
	return filepath.Clean(folder)
}

// maxLinks is how many links [realPath] follows, as Linux does.
const maxLinks = 40

// realPath is p, an absolute path, with each link and .. resolved as the operating system
// does. The part of p that is not there yet stays as it is. It fails for a path with too
// many links, and for a folder that it cannot read.
func realPath(p string) (string, error) {
	if !filepath.IsAbs(p) || strings.ContainsRune(p, 0) {
		return "", errors.New("no absolute path")
	}
	cur, todo, links := "/", strings.Split(p, "/"), 0
	for len(todo) > 0 {
		name := todo[0]
		todo = todo[1:]
		switch name {
		case "", ".":
			continue
		case "..":
			cur = filepath.Dir(cur)
			continue
		}
		next := filepath.Join(cur, name)
		info, err := os.Lstat(next)
		switch {
		case errors.Is(err, os.ErrNotExist):
		case err != nil:
			return "", err
		case info.Mode()&os.ModeSymlink != 0:
			if links++; links > maxLinks {
				return "", errors.New("too many links")
			}
			target, err := os.Readlink(next)
			if err != nil {
				return "", err
			}
			if filepath.IsAbs(target) {
				cur = "/"
			}
			todo = append(strings.Split(target, "/"), todo...)
			continue
		}
		cur = next
	}
	return cur, nil
}
