package cmd

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/qoryai/integrations/contracts"

	"github.com/qoryai/qory/internal/config"
	"github.com/qoryai/qory/internal/exports"
	"github.com/qoryai/qory/internal/integration"
	"github.com/qoryai/qory/internal/preparation"
	"github.com/qoryai/qory/internal/sourcetext"
)

// This file is the one place where the change requests of the run documents become the
// folders that a run works in and the list that the agents read: the names, the folders and
// the entries of [qoryInputs.ChangeRequests].

// changeRequestEntry is one entry of [qoryInputs.ChangeRequests]: a change request of the
// documents with the members of the contract, and Name and Folder, the folder that the run
// works on it in. Name is the folder's name, which a file reference takes as its container,
// "<name>: <path>"; Folder is "." or .qory/change-requests/<name>, relative to the working
// folder. Text from the documents has each hidden character written as <U+XXXX>.
type changeRequestEntry struct {
	Name       string `json:"name"`
	Folder     string `json:"folder"`
	Collection string `json:"collection"`
	Ref        string `json:"ref"`
	Why        string `json:"why"`
	WritePath  string `json:"write_path"`
	BaseRef    string `json:"base_ref,omitempty"`
	// MergeStart, UnfinishedMergeCommits and BranchBase are those of the folder, as the
	// members of the same names of [qoryInputs] are for the working folder; each is set when
	// the session starts, see [changeRequestInputs], and no member when empty. The run-wide
	// base_held holds the merge of every folder.
	MergeStart             string     `json:"merge_start,omitempty"`
	UnfinishedMergeCommits []string   `json:"unfinished_merge_commits,omitempty"`
	BranchBase             *inputBase `json:"branch_base,omitempty"`
	// HarnessExtensions is harness.extensions of the folder's qory.yaml or harness.yaml at its
	// start commit, see [codeRun.readFolderExtensions], {} for none; for ".", the run's
	// [qoryInputs.HarnessExtensions].
	HarnessExtensions map[string]any `json:"harness_extensions"`
	// Commands are the commands of the same file, read with HarnessExtensions; for ".", the
	// run's [qoryInputs.Commands].
	Commands config.Commands `json:"commands"`
}

// maxNameSlug is the most characters of the readable part of a folder's name.
const maxNameSlug = 40

// changeRequestName is the name of the folder of the change request ref of collection: the
// two in lower-case letters and digits, each other run of characters one "-", cut to
// [maxNameSlug], then "-" and the first 8 hexadecimal digits of the SHA-256 of both. The
// digits keep two change requests apart whose letters differ only in case or punctuation,
// on a disk that ignores case too, and the name does not depend on the order of the list.
// It never starts with "-" or ".", and has no ":" or space.
func changeRequestName(collection, ref string) string {
	var b strings.Builder
	dash := false
	for _, r := range strings.ToLower(collection + "-" + ref) {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' {
			b.WriteRune(r)
			dash = false
		} else if !dash && b.Len() > 0 {
			b.WriteByte('-')
			dash = true
		}
	}
	slug := strings.TrimRight(b.String()[:min(b.Len(), maxNameSlug)], "-")
	sum := sha256.Sum256([]byte(collection + "\x00" + ref))
	digits := hex.EncodeToString(sum[:4])
	if slug == "" {
		return digits
	}
	return slug + "-" + digits
}

// changeRequestFolders is the folder of each change request of doc and the entries that
// the agents read, one per change request, in the documents' order. A change request is in
// the repository of the target, or of a read target, with its collection: the target's
// repository has the change request of the work item's source, why "source", in the working
// folder ".", and every other one in .qory/change-requests/<name>. Change requests with the
// same collection and write_path share one folder, so no branch is pushed from two folders:
// the working folder when it is one of them, else the folder whose name sorts first. Each
// folder lists its change requests' base_refs; the fetch, which reads the default branch,
// decides its base. reads is the
// address of each read target that has none of the change requests: a repository with a
// change request is checked out only in that change request's folder. A change request
// whose collection is neither the target's nor a read target's with an address, or a
// target with no address, stops the run with [textChangeRequestOutside].
func changeRequestFolders(doc contracts.Documents) (listed []preparation.Listed, entries []changeRequestEntry, reads []preparation.Read, err error) {
	if len(doc.ChangeRequests) == 0 {
		return nil, nil, readsOf(doc, nil), nil
	}
	repositories := map[string]string{}
	if doc.Target != nil && doc.Target.Address != nil {
		repositories[doc.Target.Collection] = doc.Target.Address.Path
	}
	for _, r := range doc.ReadTargets {
		if r.Address != nil {
			repositories[r.Collection] = r.Address.Path
		}
	}
	// A run with no repository as its target fetches no repository, and writes to none.
	if doc.Target == nil || doc.Target.Address == nil {
		return nil, nil, nil, fmt.Errorf(textChangeRequestOutside, shownRef(refOf(doc.ChangeRequests[0])))
	}
	target := doc.Target.Collection
	// A folder is one branch of one repository: the change requests with its collection and
	// write_path, in the documents' order.
	type folder struct {
		collection, writePath string
	}
	var order []folder
	groups := map[folder][]contracts.RunChangeRequest{}
	var dot *folder
	for _, c := range doc.ChangeRequests {
		if _, ok := repositories[c.Collection]; !ok {
			return nil, nil, nil, fmt.Errorf(textChangeRequestOutside, shownRef(refOf(c)))
		}
		f := folder{c.Collection, c.WritePath}
		if _, ok := groups[f]; !ok {
			order = append(order, f)
		}
		groups[f] = append(groups[f], c)
		if dot == nil && c.Collection == target && c.Why == contracts.ChangeRequestSource {
			dot = &f
		}
	}
	names := map[folder]string{}
	dirs := map[folder]string{}
	for _, f := range order {
		group := groups[f]
		name := changeRequestName(group[0].Collection, refOf(group[0]))
		var bases []string
		// A folder with a person's change request is a person's branch, also when another of
		// its change requests is grouped. A grouped folder is on a branch that qory alone
		// writes only when the branch starts with qory/: any other branch is a person's.
		grouped := strings.HasPrefix(f.writePath, preparation.BranchPrefix)
		for _, c := range group {
			name = min(name, changeRequestName(c.Collection, refOf(c)))
			bases = append(bases, c.BaseRef)
			grouped = grouped && c.Why == contracts.ChangeRequestGrouped
		}
		dir := path.Join(preparation.ChangeRequests, name)
		if dot != nil && f == *dot {
			dir = "."
		}
		names[f], dirs[f] = name, dir
		listed = append(listed, preparation.Listed{Name: name, Ref: refOf(group[0]), Path: repositories[f.collection], Dir: dir, WritePath: f.writePath,
			BaseRefs: bases, Collection: f.collection, Grouped: grouped})
	}
	for _, c := range doc.ChangeRequests {
		f := folder{c.Collection, c.WritePath}
		entries = append(entries, changeRequestEntry{Name: names[f], Folder: dirs[f], Collection: sourcetext.Escape(c.Collection),
			Ref: sourcetext.Escape(c.Ref), Why: c.Why, WritePath: sourcetext.Escape(c.WritePath), BaseRef: sourcetext.Escape(c.BaseRef)})
	}
	return listed, entries, readsOf(doc, listed), nil
}

// refOf is the ref of c as a folder's name and a line take it: its write_path for a grouped
// change request with no ref, whose work item has no change request yet.
func refOf(c contracts.RunChangeRequest) string { return cmp.Or(c.Ref, c.WritePath) }

// readsOf is the address of each read target of doc that has one, in their order, except a
// repository of listed: it is checked out in a change request's folder alone.
func readsOf(doc contracts.Documents, listed []preparation.Listed) []preparation.Read {
	var out []preparation.Read
	for _, r := range doc.ReadTargets {
		if r.Address == nil {
			continue
		}
		if slices.ContainsFunc(listed, func(l preparation.Listed) bool {
			return preparation.SameRepository(r.Address.System, l.Path, r.Address.Path)
		}) {
			continue
		}
		out = append(out, preparation.Read{System: r.Address.System, Path: r.Address.Path})
	}
	return out
}

// fromChangeRequest reports whether the work item of the run came from a change request of
// the documents: one with why "source".
func (c *codeRun) fromChangeRequest() bool {
	return slices.ContainsFunc(c.changeRequests, func(e changeRequestEntry) bool { return e.Why == contracts.ChangeRequestSource })
}

// shownRef is the ref of a change request as a line shows it.
func shownRef(ref string) string { return integration.Printable(exports.Value(ref, false)) }

// changeRequestInputs is entries, as the session that starts reads them: each with the merge
// state and the base of its folder in branch. An entry whose folder branch lacks keeps no
// such member. The entry of "." has extensions and commands, the run's harness extensions
// and commands, and every entry with no extensions has {}.
func changeRequestInputs(entries []changeRequestEntry, branch *preparation.WorkBranch, extensions map[string]any, commands config.Commands) []changeRequestEntry {
	if entries == nil {
		return nil
	}
	out := slices.Clone(entries)
	for n := range out {
		e := &out[n]
		if e.Folder == "." {
			e.HarnessExtensions, e.Commands = extensions, commands
		}
		if e.HarnessExtensions == nil {
			e.HarnessExtensions = map[string]any{}
		}
		e.MergeStart, e.UnfinishedMergeCommits, e.BranchBase = "", nil, nil
		i := folderIndex(branch, e.Folder)
		if i < 0 {
			continue
		}
		e.MergeStart, e.UnfinishedMergeCommits = branch.MergeStartIn(i), branch.UnfinishedMergeCommitsIn(i)
		if base := branch.BaseIn(i); base != nil {
			e.BranchBase = &inputBase{Commit: base.Commit, Tree: base.Tree}
		}
	}
	return out
}

// requestFolderNames is the name of each folder of entries other than ".", each once, in
// their order: a session that writes the locked checks runs its checks and git in each.
func requestFolderNames(entries []changeRequestEntry) []string {
	var names []string
	for _, e := range entries {
		if e.Folder != "." && !slices.Contains(names, e.Name) {
			names = append(names, e.Name)
		}
	}
	return names
}

// folderIndex is the index in branch's repositories of the writable folder dir, -1 for none
// and for no branch.
func folderIndex(branch *preparation.WorkBranch, dir string) int {
	if branch == nil {
		return -1
	}
	return slices.IndexFunc(branch.Repositories, func(r preparation.WorkRepository) bool { return !r.ReadOnly && r.Dir == dir })
}

// hasListed reports whether branch has the folder of a listed change request. The push step
// of such a run runs git on this machine in a folder under .qory/change-requests, after a
// check for a link on the way to it, so the agent's container must be gone before the check.
func hasListed(branch *preparation.WorkBranch) bool {
	return branch != nil && slices.ContainsFunc(branch.Repositories, func(r preparation.WorkRepository) bool { return r.Listed })
}

// maxFolderFile is the most bytes of a folder's qory.yaml or harness.yaml that qory reads, as
// for a development container configuration.
const maxFolderFile = 1 << 20

// Lines of a folder's qory.yaml or harness.yaml that qory does not read: the file's name, the
// change request's ref and the cause; the folder, the commit and the cause.
const (
	textFolderFileRefused = "Make %[1]s a regular file of at most 1 MiB in change request %[2]s.\n  qory does not read %[1]s of change request %[2]s: %[3]s"
	textFolderFileUnread  = "The read of %s at commit %s failed: %s"
)

// readFolderExtensions sets HarnessExtensions and Commands of each entry of c.changeRequests
// whose folder is not ".": harness.extensions and commands of the folder's qory.yaml or
// harness.yaml at the commit that the checkout is at, qory's merge of the base
// included, {} and none when the commit has neither or
// branch lacks the folder. git reads the commit with [preparation.CommitFiles], never the
// files that a session can write. A file stops the run as the working folder's file
// would, see [config.Extensions] and [stopCompose], with the file's path in the working folder
// cwd in the line, and so do both names in one commit, a file that is a link, no
// regular file or more than [maxFolderFile] bytes, and a failed read. It reads once a run: a
// later call finds every entry set and reads nothing, so a later session gets the same values.
func (c *codeRun) readFolderExtensions(ctx context.Context, branch *preparation.WorkBranch, cwd string) error {
	if c == nil {
		return nil
	}
	type file struct {
		extensions map[string]any
		commands   config.Commands
	}
	read := map[string]file{}
	for n := range c.changeRequests {
		e := &c.changeRequests[n]
		if e.Folder == "." || e.HarnessExtensions != nil {
			continue
		}
		if got, ok := read[e.Folder]; ok {
			e.HarnessExtensions, e.Commands = got.extensions, got.commands
			continue
		}
		extensions, commands, err := c.folderExtensions(ctx, branch, cwd, *e)
		if err != nil {
			return stopCompose(composeCause(err, error.Error), err)
		}
		read[e.Folder] = file{extensions, commands}
		e.HarnessExtensions, e.Commands = extensions, commands
	}
	return nil
}

// folderExtensions is harness.extensions and the commands of the folder of e, as
// [codeRun.readFolderExtensions] reads them.
func (c *codeRun) folderExtensions(ctx context.Context, branch *preparation.WorkBranch, cwd string, e changeRequestEntry) (map[string]any, config.Commands, error) {
	i := folderIndex(branch, e.Folder)
	if i < 0 {
		return map[string]any{}, config.Commands{}, nil
	}
	commit := branch.Repositories[i].AtCheckout().Commit
	folder := filepath.Join(cwd, filepath.FromSlash(e.Folder))
	read := preparation.CommitFiles
	if c.byMember {
		read = preparation.MemberCommitFiles
	}
	files, err := read(ctx, os.Environ(), cwd, folder, commit, config.Names, maxFolderFile)
	var refused *preparation.CommitFileError
	switch {
	case errors.As(err, &refused):
		return nil, config.Commands{}, input(fmt.Errorf(textFolderFileRefused, exports.Value(refused.Name, false), shownRef(e.Ref), refused.Cause))
	case err != nil:
		return nil, config.Commands{}, fmt.Errorf(textFolderFileUnread, exports.Value(e.Folder, false), shortCommit(commit), integration.Printable(err.Error()))
	case len(files) > 1:
		return nil, config.Commands{}, input(exports.BothFiles(e.Folder + " at commit " + shortCommit(commit)))
	}
	for name, data := range files {
		at := path.Join(e.Folder, name)
		extensions, commands, qory, err := config.Extensions(at, data)
		if err != nil {
			return nil, config.Commands{}, input(err)
		}
		if err := newQoryChecks(cwd).check(at, "the file", qory); err != nil {
			return nil, config.Commands{}, err
		}
		return extensions, commands, nil
	}
	return map[string]any{}, config.Commands{}, nil
}
