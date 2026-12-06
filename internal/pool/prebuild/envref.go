package prebuild

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/qoryai/qory/internal/pool/child"
	"github.com/qoryai/qory/internal/pool/explore"
)

// The paths of a repository's environment definition, at its root.
const (
	definitionFolder = ".devcontainer"
	definitionFile   = ".devcontainer.json"
)

// oidShape is a git object id: SHA-1's 40 lower-case hexadecimal digits, or SHA-256's 64.
var oidShape = regexp.MustCompile(`^(?:[0-9a-f]{40}|[0-9a-f]{64})$`)

// treeEntry is one entry of a git tree: its object's type, blob, tree or commit, and id.
type treeEntry struct{ kind, id string }

// EnvironmentRef is the environment_ref of the commit commit of the git working tree
// work, by the rule the GitHub adapter reads it at the head of the default branch: the
// id of the tree .devcontainer when that path is a tree; else, when .devcontainer is
// absent or another kind of object, the id of the blob .devcontainer.json when that
// path is a blob; else "". object is the path whose id ref is, "" for none. A tree
// with either name twice, which only a crafted tree has, has none: git checks out one of
// the two entries and the ref may be the other's. git ls-tree reads the two entries from
// work/.git, with XDG_STATE_HOME at state; the caller runs it before any session can
// write work/.git. It reads State, RunConfig, Git and Log of s.
func (s Settings) EnvironmentRef(ctx context.Context, work, state, commit string) (ref, object string, err error) {
	if !oidShape.MatchString(commit) {
		return "", "", errors.New("git ls-tree: the commit is not a git object id")
	}
	git := s.Git
	if git == "" {
		git = "git"
	}
	git, err = child.Program(git, explore.RunsDir(s.State))
	if err != nil {
		return "", "", fmt.Errorf("git ls-tree: %w", err)
	}
	cmd := exec.CommandContext(ctx, git, "--git-dir="+filepath.Join(work, ".git"), "--literal-pathspecs",
		"ls-tree", "-z", "--full-tree", commit, "--", definitionFolder, definitionFile)
	cmd.Env = append(child.Env(s.RunConfig, state, explore.RunsDir(s.State)), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+os.DevNull)
	var stdout bytes.Buffer
	stderr, flush := maskedLines(s.lines())
	cmd.Stdout, cmd.Stderr = &stdout, stderr
	err = cmd.Run()
	flush()
	if err != nil {
		return "", "", fmt.Errorf("git ls-tree: %w", err)
	}
	entries, twice, err := parseTree(stdout.String())
	if err != nil || twice {
		return "", "", err
	}
	ref, object = environmentRef(entries)
	return ref, object, nil
}

// parseTree reads the entries of git ls-tree -z, "<mode> <type> <id>\t<path>" each,
// ended by NUL, into a map by path; twice is true when a path is there more than once.
// An entry whose id is not a git object id is an error.
func parseTree(out string) (entries map[string]treeEntry, twice bool, err error) {
	entries = map[string]treeEntry{}
	for record := range strings.SplitSeq(out, "\x00") {
		if record == "" {
			continue
		}
		meta, name, ok := strings.Cut(record, "\t")
		fields := strings.Fields(meta)
		if !ok || len(fields) != 3 || !oidShape.MatchString(fields[2]) {
			return nil, false, fmt.Errorf("git ls-tree: an entry is not <mode> <type> <id>: %q", record)
		}
		if _, ok := entries[name]; ok {
			twice = true
		}
		entries[name] = treeEntry{kind: fields[1], id: fields[2]}
	}
	return entries, twice, nil
}

// GitObjectID reports whether ref is a git object id, as the environment_ref of a git
// repository is: 40 or 64 lower-case hexadecimal digits.
func GitObjectID(ref string) bool { return oidShape.MatchString(ref) }

// environmentRef is the environment_ref of the root entries, and the path whose id it
// is: .devcontainer's id when it is a tree; else .devcontainer.json's when it is a
// blob, a symbolic link included; else "" and "".
func environmentRef(entries map[string]treeEntry) (string, string) {
	if e, ok := entries[definitionFolder]; ok && e.kind == "tree" {
		return e.id, definitionFolder
	}
	if e, ok := entries[definitionFile]; ok && e.kind == "blob" {
		return e.id, definitionFile
	}
	return "", ""
}
