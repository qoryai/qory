package pushcheck

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/qoryai/qory/internal/compose"
	"github.com/qoryai/qory/internal/exports"
	"github.com/qoryai/qory/internal/render"
)

// LoadScope reads the scope checks of the home at home, by plan type, from
// [render.ScopeChecksFile]; nil when the home has no such file, as a harness whose modules
// declare no scope check. A file that cannot be read, or a check with no absolute path of
// a program, is an error, the cause alone.
func LoadScope(home string) (map[string]compose.ScopeCheck, error) {
	file := filepath.Join(home, render.ScopeChecksFile)
	data, err := os.ReadFile(file)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("the scope checks in %s could not be read: %w", exports.Value(file, false), exports.HideError(err))
	}
	var checks render.ScopeChecks
	if err := json.Unmarshal(data, &checks); err != nil {
		return nil, fmt.Errorf("%s is not JSON in the form the compose writes: %w", exports.Value(file, false), err)
	}
	for typ, c := range checks.ScopeChecks {
		if len(c.Command) == 0 || !filepath.IsAbs(c.Command[0]) {
			return nil, fmt.Errorf("the scope check for %s in %s has no absolute path of a program", exports.Value(typ, true), exports.Value(file, false))
		}
	}
	return checks.ScopeChecks, nil
}

// maxScopeLines is the most lines of a scope check that its end keeps.
const maxScopeLines = 50

// ScopeEnd is how a scope check ended: TimedOut for a program that ran past the limit,
// NotStarted the cause of a program that did not start, and otherwise the program's exit
// code with its lines, as [Checker.Check] reads a check's findings, at most 50.
type ScopeEnd struct {
	TimedOut   bool
	NotStarted string
	ExitCode   int
	Lines      []string
}

// Scope runs command, the scope check of a plan type with its program's absolute path in
// the home, within [Budget], on clone, a fresh clone of a session's commits, as the
// writable working folder, with snapshot, the session's launch snapshot, read-only at
// [FilesDir], as the user user: command's arguments, then --inputs [Checker.Inputs] when the
// checker has it, then --base base --artifacts [FilesDir]. The container mounts a copy of
// [Checker.InputsData] read-only at [Checker.Inputs]. The container is the checker's, see
// [Checker.Check]. With [Checker.Env] set, command runs as a process, with the paths of
// snapshot and the copy, without user, in a folder of [Checker.Dir] and with --clone clone: a
// version manager picks the interpreter of command by a file of the working folder, and a commit
// can have that file. The engine's failures are errors.
func (c *Checker) Scope(ctx context.Context, command []string, clone, snapshot, base, user string) (ScopeEnd, error) {
	ctx, cancel := context.WithTimeout(ctx, Budget)
	defer cancel()
	args := slices.Clone(command[1:])
	scoped := *c
	scoped.User = user
	// The harness's git writes objects, so the clone alone is writable: it is a fresh copy
	// that qory removes after the check.
	binds := []bind{{src: c.Home, dst: c.Home}, {src: clone, dst: WorkDir, writable: true},
		{src: snapshot, dst: FilesDir}}
	dir, err := c.tempFolder()
	if err != nil {
		return ScopeEnd{}, err
	}
	defer os.RemoveAll(dir)
	if c.Env != nil {
		args = append(args, "--clone", clone)
	}
	if c.Inputs != "" {
		copied, err := copyInputs(c.Inputs, c.InputsData, dir)
		if err != nil {
			return ScopeEnd{}, err
		}
		binds = append(binds, bind{src: copied, dst: c.Inputs})
		args = append(args, "--inputs", c.seen(copied, c.Inputs))
	}
	args = append(args, "--base", base, "--artifacts", c.seen(snapshot, FilesDir))
	end, err := scoped.run(ctx, container{program: command[0], args: args, binds: binds, workdir: c.seen(dir, WorkDir)})
	switch {
	case err != nil:
		return ScopeEnd{}, err
	case end.timedOut:
		return ScopeEnd{TimedOut: true}, nil
	case end.startErr != "":
		return ScopeEnd{NotStarted: strings.TrimSuffix(c.mask(cleanLine(end.startErr)), ".")}, nil
	case end.exitCode == 0:
		return ScopeEnd{}, nil
	}
	lines := findings(end.exitCode, end.stdout, end.stderr, c.mask)
	if len(lines) > maxScopeLines {
		lines = lines[:maxScopeLines]
	}
	return ScopeEnd{ExitCode: end.exitCode, Lines: lines}, nil
}

// ScopeUser is the uid:gid a scope check runs as, this process's: the owner of the clone it
// reads, since git stops on a repository of another user. A walled run of qory as root stops
// before its first container, so it is never root's.
// shortcut: a rootless engine maps uids, so git's owner check there fails closed; replace
// it when qory supports such an engine for scope checks.
func ScopeUser() string { return fmt.Sprintf("%d:%d", os.Getuid(), os.Getgid()) }

// ScopeInputs returns data, the run's inputs.json, as the scope check of the repository in
// folder reads it in its container: qory.start_artifacts is files, where the container has the
// launch snapshot, and the path of the entry of qory.start_commits for folder is work, where
// it has the clone. With no entry for folder, the copy gets one, with the path work and commit,
// the commit the check starts from, as qory writes the entry of a checked folder. The harness's
// scope verb ends with exit 3 when --artifacts is not qory.start_artifacts, or when no entry's
// path is the checkout it runs in. Every other member and entry keeps its value. Data that is
// not an inputs.json with those members comes back unchanged, and the check refuses it.
func ScopeInputs(data []byte, folder, commit, work, files string) []byte {
	return withPaths(data, folder, commit, work, files, nil)
}

// ScopeInputsSince is [ScopeInputs] of a check that starts at commit, whatever the entry for
// folder has: a member's push checks no commit again that an earlier push of the session checked.
// members take the place of those members of qory: qory.branch_base and qory.merge_start of an
// earlier commit would let the check pass the files that a merge of the base brought.
func ScopeInputsSince(data []byte, folder, commit, work, files string, members map[string]any) []byte {
	return withPaths(data, folder, commit, work, files, func(entry, qory map[string]json.RawMessage) {
		entry["commit"], _ = json.Marshal(commit)
		for name, value := range members {
			qory[name], _ = json.Marshal(value)
		}
	})
}

// FolderInputs returns data, the run's inputs.json, as the scope check of the folder of the
// change request whose entry of qory.change_requests has name reads it: qory.merge_start,
// qory.unfinished_merge_commits and qory.branch_base are that entry's, and absent when the
// entry has none, so a check measures the folder's commits as it measures the working
// folder's. Data with no such entry comes back unchanged.
func FolderInputs(data []byte, name string) []byte {
	var top, qory map[string]json.RawMessage
	var entries []map[string]json.RawMessage
	if json.Unmarshal(data, &top) != nil || json.Unmarshal(top["qory"], &qory) != nil || json.Unmarshal(qory["change_requests"], &entries) != nil {
		return data
	}
	for _, e := range entries {
		var got string
		if json.Unmarshal(e["name"], &got) != nil || got != name {
			continue
		}
		for _, member := range []string{"merge_start", "unfinished_merge_commits", "branch_base"} {
			if v, ok := e[member]; ok {
				qory[member] = v
			} else {
				delete(qory, member)
			}
		}
		var err error
		if top["qory"], err = json.Marshal(qory); err != nil {
			return data
		}
		out, err := json.Marshal(top)
		if err != nil {
			return data
		}
		return out
	}
	return data
}

// CloneInputs returns data, the run's inputs.json, as a push check with the clone of
// [Checker.Clone] reads it in its container: the path of the entry of qory.start_commits for
// folder is clone, where the container has the clone. Every other member and entry keeps
// its value, qory.start_artifacts too, and no entry is added. Data that is not an inputs.json
// with those members comes back unchanged.
func CloneInputs(data []byte, folder, clone string) []byte {
	return withPaths(data, folder, "", clone, "", nil)
}

// withPaths is [ScopeInputs], with qory.start_artifacts as it is when files is "", and with no
// entry added when commit is "". change, when set, changes the entry for folder and qory.
func withPaths(data []byte, folder, commit, work, files string, change func(entry, qory map[string]json.RawMessage)) []byte {
	var top, qory map[string]json.RawMessage
	var entries []map[string]json.RawMessage
	if json.Unmarshal(data, &top) != nil || json.Unmarshal(top["qory"], &qory) != nil || json.Unmarshal(qory["start_commits"], &entries) != nil {
		return data
	}
	found := false
	for _, e := range entries {
		var path string
		if json.Unmarshal(e["path"], &path) == nil && sameFolder(path, folder) {
			e["path"], _ = json.Marshal(work)
			if change != nil {
				change(e, qory)
			}
			found = true
		}
	}
	if !found && commit != "" {
		path, _ := json.Marshal(work)
		start, _ := json.Marshal(commit)
		added := map[string]json.RawMessage{"path": path, "commit": start}
		if change != nil {
			change(added, qory)
		}
		entries = append(entries, added)
	}
	var artifacts string
	if json.Unmarshal(qory["start_artifacts"], &artifacts) == nil && artifacts != "" && files != "" {
		qory["start_artifacts"], _ = json.Marshal(files)
	}
	var err error
	if qory["start_commits"], err = json.Marshal(entries); err != nil {
		return data
	}
	if top["qory"], err = json.Marshal(qory); err != nil {
		return data
	}
	out, err := json.Marshal(top)
	if err != nil {
		return data
	}
	return out
}

// sameFolder is whether a and b are one folder, by path or after the links in them.
func sameFolder(a, b string) bool {
	if filepath.Clean(a) == filepath.Clean(b) {
		return true
	}
	ra, errA := filepath.EvalSymlinks(a)
	rb, errB := filepath.EvalSymlinks(b)
	return errA == nil && errB == nil && ra == rb
}
