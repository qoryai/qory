package cmd

import (
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/qoryai/qory/internal/config"
	"github.com/qoryai/qory/internal/secretmask"
	"github.com/qoryai/qory/internal/worktree"
)

// maskMemberVariables adds to the process's mask list the keys among the values of env, the
// environment that the member's program gave qory: the commands of the project print them, and
// what they print goes to Qory Apiary. The key check of a push does not look for them: the
// password of a local database, such as postgres, is an ordinary word of a project.
func maskMemberVariables(env []string) {
	for _, kv := range env {
		if name, value, ok := strings.Cut(kv, "="); ok {
			maskMemberVariable(name, value)
		}
	}
}

// maskMemberVariable adds value when the name of its variable tells of a key or value has the
// form of one, and the password when value is a URL. Any other value stays: with that of HOME,
// each path would be masked.
func maskMemberVariable(name, value string) {
	one := secretmask.New()
	one.AddVariable(name, value)
	if one.KeyKind(value) != "" {
		maskOnly(value)
	}
	password := secretmask.New()
	password.AddURLPassword(value)
	for _, value := range password.Values() {
		maskOnly(value)
	}
}

// maskOnly adds value as that of a variable whose name tells of no key, which
// [secretmask.Set.KeyKind] does not find. It leaves out a value that other texts have too: a
// short word, such as the password "password" of a local database, and a path.
func maskOnly(value string) {
	if !shortWord.MatchString(value) && !onComputer(value) {
		secretmask.Default().AddVariable("", value)
	}
}

// shortWord is a value of lower-case letters alone, as many as a word has.
var shortWord = regexp.MustCompile(`^[a-z]{1,12}$`)

// onComputer reports whether value is an absolute path: its first folder is there. A key in
// base64 can start with a slash too.
func onComputer(value string) bool {
	rest, ok := strings.CutPrefix(value, "/")
	if !ok {
		return false
	}
	first, _, _ := strings.Cut(rest, "/")
	_, err := os.Lstat("/" + first)
	return first != "" && err == nil
}

// memberPaths are the entries of worktree.link and worktree.copy of the checkout at root, those
// that qory read before an error of its configuration.
func memberPaths(root string) []worktree.Path {
	conf, _ := config.Load(root, true)
	return paths(slices.Concat(conf.Worktree.Link, conf.Worktree.Copy))
}

// maxVariablesFile is the most bytes that qory reads of a file with variables.
const maxVariablesFile = 1 << 20

// maskMemberFiles is [maskMemberVariables] for the lines NAME=value of each file that paths,
// the entries of worktree.link and worktree.copy, names itself, such as .env. A file in a
// folder that they name is not read, and neither is one that cannot be: it is in no copy.
func maskMemberFiles(checkout string, paths []worktree.Path) {
	checkouts := []string{checkout}
	if main, err := worktree.MemberMain(checkout); err == nil {
		checkouts = append(checkouts, main)
	}
	for _, p := range paths {
		for _, dir := range checkouts {
			file := p.From
			if !p.Outside() {
				file = filepath.Join(dir, p.From)
			}
			for _, line := range strings.Split(variablesFile(file), "\n") {
				name, value, ok := strings.Cut(strings.TrimPrefix(strings.TrimSpace(line), "export "), "=")
				if ok && !strings.HasPrefix(name, "#") {
					maskMemberVariable(strings.TrimSpace(name), unquoted(value))
				}
			}
		}
	}
}

// variablesFile is the text of the regular file at path, "" for none.
func variablesFile(path string) string {
	if info, err := os.Stat(path); err != nil || !info.Mode().IsRegular() {
		return ""
	}
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	b, _ := io.ReadAll(io.LimitReader(f, maxVariablesFile))
	return string(b)
}

// unquoted is the value of a line NAME=value without its quotes, or without the comment after
// a value that has none.
func unquoted(value string) string {
	value = strings.TrimSpace(value)
	if value != "" && strings.IndexByte(`"'`, value[0]) >= 0 {
		if in, _, closed := strings.Cut(value[1:], value[:1]); closed {
			return in
		}
	}
	value, _, _ = strings.Cut(value, " #")
	return strings.TrimSpace(value)
}
