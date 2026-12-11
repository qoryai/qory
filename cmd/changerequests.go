package cmd

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"path"
	"slices"
	"strings"

	"github.com/qoryai/integrations/contracts"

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
		return nil, nil, nil, fmt.Errorf(textChangeRequestOutside, shownRef(doc.ChangeRequests[0].Ref))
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
			return nil, nil, nil, fmt.Errorf(textChangeRequestOutside, shownRef(c.Ref))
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
		name := changeRequestName(group[0].Collection, group[0].Ref)
		var bases []string
		for _, c := range group {
			name = min(name, changeRequestName(c.Collection, c.Ref))
			bases = append(bases, c.BaseRef)
		}
		dir := path.Join(preparation.ChangeRequests, name)
		if dot != nil && f == *dot {
			dir = "."
		}
		names[f], dirs[f] = name, dir
		listed = append(listed, preparation.Listed{Name: name, Ref: group[0].Ref, Path: repositories[f.collection], Dir: dir, WritePath: f.writePath, BaseRefs: bases})
	}
	for _, c := range doc.ChangeRequests {
		f := folder{c.Collection, c.WritePath}
		entries = append(entries, changeRequestEntry{Name: names[f], Folder: dirs[f], Collection: sourcetext.Escape(c.Collection),
			Ref: sourcetext.Escape(c.Ref), Why: c.Why, WritePath: sourcetext.Escape(c.WritePath), BaseRef: sourcetext.Escape(c.BaseRef)})
	}
	return listed, entries, readsOf(doc, listed), nil
}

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
// such member.
func changeRequestInputs(entries []changeRequestEntry, branch *preparation.WorkBranch) []changeRequestEntry {
	if entries == nil {
		return nil
	}
	out := slices.Clone(entries)
	for n := range out {
		e := &out[n]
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
