package hostgit

import (
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Shown is s as it can be printed: as it is, or quoted as Go quotes a string when it
// carries a rune Go does not print as it is, such as a control character, a mark that
// turns the text's direction or one of no width, or is not UTF-8.
func Shown(s string) string {
	if !utf8.ValidString(s) || strings.ContainsFunc(s, func(r rune) bool { return !strconv.IsPrint(r) }) {
		return strconv.Quote(s)
	}
	return s
}

// written are the keys qory and git write in a repository, without a subsection: git
// init's, with the ones git init writes on a file system without symlinks or one that
// ignores case, on macOS, and for a repository of another object or ref format.
var written = []string{
	"core.repositoryformatversion", "core.filemode", "core.bare", "core.logallrefupdates",
	"core.ignorecase", "core.precomposeunicode", "core.symlinks",
	"extensions.objectformat",
}

// writtenValues are the keys that git writes with one of a few values, without a subsection.
var writtenValues = map[string][]string{
	"extensions.refstorage": {"files", "reftable"},
}

// writtenUnder are the variables of the keys qory and git write under a subsection of
// any name: remote add's and clone's refspec, and the branch keys a worktree add, a
// clone and qory write, qory-base among them.
var writtenUnder = map[string][]string{
	"remote": {"fetch"},
	"branch": {"remote", "merge", "qory-base"},
}

// Setting is one entry of a configuration file.
type Setting struct {
	// Key is the entry's key as git prints it.
	Key string
	// Value is the entry's value, "" for an empty one and for none.
	Value string
	// HasValue reports whether the entry has a value, which can be empty.
	HasValue bool
}

// Settings are the entries that list has, the output of git config --list --null, in its order.
// A key that a file has twice is in it twice.
func Settings(list string) []Setting {
	var settings []Setting
	for entry := range strings.SplitSeq(list, "\x00") {
		if entry == "" {
			continue
		}
		key, value, ok := strings.Cut(entry, "\n")
		settings = append(settings, Setting{Key: key, Value: value, HasValue: ok})
	}
	return settings
}

// Written reports whether qory or git writes s: its key, with one of the key's values in
// [writtenValues], or with any value for a key that is not in there.
func Written(s Setting) bool {
	key := s.Key
	if values, ok := writtenValues[key]; ok {
		return s.HasValue && slices.Contains(values, s.Value)
	}
	if slices.Contains(written, key) {
		return true
	}
	section, rest, ok := strings.Cut(key, ".")
	if !ok {
		return false
	}
	i := strings.LastIndex(rest, ".")
	if i <= 0 {
		return false
	}
	return slices.Contains(writtenUnder[section], rest[i+1:])
}

// Identity reports whether key is one of the two keys of a commit's identity, which an
// agent sets to commit, and which make git run no program.
func Identity(key string) bool { return key == "user.name" || key == "user.email" }

// CopyIdentity sets the name and the email that a repository has in its configuration in another
// one, which keeps those that it has. from and to run git in the one and in the other. The
// configuration of a repository includes the files that it names, as for each other git there: a
// clone brings none, so a person set them.
func CopyIdentity(from, to func(args ...string) (string, error)) error {
	for _, key := range []string{"user.name", "user.email"} {
		value, err := from("config", "--local", "--includes", "--get", key)
		if err != nil {
			continue
		}
		if _, err := to("config", "--local", "--includes", "--get", key); err == nil {
			continue
		}
		if _, err := to("config", key, strings.TrimSpace(value)); err != nil {
			return err
		}
	}
	return nil
}
