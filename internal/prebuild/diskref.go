package prebuild

import (
	"bytes"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
)

// errNotInGit is a file on disk that no git tree has: neither a folder, a regular file
// nor a symbolic link.
var errNotInGit = errors.New("not a folder, a regular file or a symbolic link")

// onDisk reports whether object of repo, the folder .devcontainer or the file
// .devcontainer.json, is on disk what ref is the git object id of, hashed from the bytes
// on disk with no filter, as git hash-object --no-filters and git mktree would. A file
// git checked out differently from its blob, through .gitattributes, a repeated tree
// entry or names that differ only in case on a disk that folds case, gives another id.
// The folder must be a folder with no empty folder at any depth, and no symbolic link
// [linkStaysIn] refuses; the file must be a regular file. A ref of 40 digits is hashed
// with SHA-1, one of 64 with SHA-256.
func onDisk(repo, object, ref string) bool {
	var newHash func() hash.Hash
	switch len(ref) {
	case 2 * sha1.Size:
		newHash = sha1.New
	case 2 * sha256.Size:
		newHash = sha256.New
	default:
		return false
	}
	p := filepath.Join(repo, object)
	info, err := os.Lstat(p)
	if err != nil {
		return false
	}
	var id []byte
	switch {
	case object == definitionFolder && info.IsDir():
		id, err = treeID(repo, definitionFolder, newHash)
	case object == definitionFile && info.Mode().IsRegular():
		id, err = fileID(p, info, newHash)
	default:
		return false
	}
	return err == nil && hex.EncodeToString(id) == ref
}

// treeID is the git object id of the folder rel of repo, from what is on disk. An empty
// folder is an error: git keeps no tree for one, and checks one out only as the place of
// a submodule, here maybe one from outside the ref, such as .DEVCONTAINER/cache on a
// disk that folds case. A symbolic link that [linkStaysIn] refuses is an error too.
func treeID(repo, rel string, newHash func() hash.Hash) ([]byte, error) {
	entries, err := os.ReadDir(filepath.Join(repo, filepath.FromSlash(rel)))
	if err != nil {
		return nil, err
	}
	type entry struct {
		mode, name string
		tree       bool
		id         []byte
	}
	var kept []entry
	for _, d := range entries {
		at := path.Join(rel, d.Name())
		p := filepath.Join(repo, filepath.FromSlash(at))
		info, err := os.Lstat(p)
		if err != nil {
			return nil, err
		}
		e := entry{name: d.Name()}
		switch m := info.Mode(); {
		case m.IsDir():
			e.mode, e.tree = "40000", true
			if e.id, err = treeID(repo, at, newHash); err != nil {
				return nil, err
			}
		case m&fs.ModeSymlink != 0:
			target, err := os.Readlink(p)
			if err != nil {
				return nil, err
			}
			if !linkStaysIn(repo, at) {
				return nil, fmt.Errorf("%s leads out of %s", at, definitionFolder)
			}
			e.mode, e.id = "120000", objectID(newHash, "blob", []byte(target))
		case m.IsRegular():
			e.mode = "100644"
			if m.Perm()&0o100 != 0 {
				e.mode = "100755"
			}
			if e.id, err = fileID(p, info, newHash); err != nil {
				return nil, err
			}
		default:
			return nil, fmt.Errorf("%s is %w", at, errNotInGit)
		}
		kept = append(kept, e)
	}
	if len(kept) == 0 {
		return nil, fmt.Errorf("%s is an empty folder", rel)
	}
	// git orders a tree's entries by name, a folder's name as if it ended with /.
	key := func(e entry) string {
		if e.tree {
			return e.name + "/"
		}
		return e.name
	}
	slices.SortFunc(kept, func(a, b entry) int { return strings.Compare(key(a), key(b)) })
	var body bytes.Buffer
	for _, e := range kept {
		body.WriteString(e.mode + " " + e.name + "\x00")
		body.Write(e.id)
	}
	return objectID(newHash, "tree", body.Bytes()), nil
}

// fileID is the git object id of the regular file p, info its Lstat, from its bytes: it
// opens p without following a link, and refuses a file whose size changed.
func fileID(p string, info fs.FileInfo, newHash func() hash.Hash) ([]byte, error) {
	f, err := os.OpenFile(p, os.O_RDONLY|noFollow, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil || !opened.Mode().IsRegular() || !os.SameFile(info, opened) {
		return nil, fmt.Errorf("%s changed while it was read", p)
	}
	h := newHash()
	fmt.Fprintf(h, "blob %d\x00", opened.Size())
	n, err := io.Copy(h, f)
	if err != nil {
		return nil, err
	}
	if n != opened.Size() {
		return nil, fmt.Errorf("%s changed while it was read", p)
	}
	return h.Sum(nil), nil
}

// linkHops is the most links [linkStaysIn] follows for one link, as many as Linux
// follows for one path.
const linkHops = 40

// linkStaysIn reports whether the symbolic link at of repo, a path with slashes in
// [definitionFolder], leads to something that is there in the folder, walked one part
// of its text at a time as the system resolves it: each link on the way is read and
// followed from its folder, so a .. after a link to a folder goes up from where that
// link leads. Every step must stay in the folder; the root of repo is allowed on the
// way, so ../.devcontainer/x is in it, but nothing else outside it is. A text that is
// absolute, a part that is not there, a file with more parts after it, or more than
// [linkHops] links is refused.
func linkStaysIn(repo, at string) bool {
	in := func(cur []string) bool { return len(cur) > 0 && cur[0] == definitionFolder }
	cur := strings.Split(path.Dir(at), "/")
	var todo []string
	follow := func(link string) bool {
		target, err := os.Readlink(link)
		if err != nil || filepath.IsAbs(target) || path.IsAbs(filepath.ToSlash(target)) || target == "" {
			return false
		}
		todo = append(strings.Split(filepath.ToSlash(target), "/"), todo...)
		return true
	}
	if !follow(filepath.Join(repo, filepath.FromSlash(at))) {
		return false
	}
	for hops := 0; len(todo) > 0; {
		part := todo[0]
		todo = todo[1:]
		switch part {
		case "", ".":
			continue
		case "..":
			if len(cur) == 0 {
				return false
			}
			cur = cur[:len(cur)-1]
			if len(cur) > 0 && !in(cur) {
				return false
			}
			continue
		}
		cur = append(cur, part)
		if !in(cur) {
			return false
		}
		p := filepath.Join(repo, filepath.FromSlash(strings.Join(cur, "/")))
		info, err := os.Lstat(p)
		switch {
		case err != nil:
			return false
		case info.Mode()&fs.ModeSymlink != 0:
			if hops++; hops > linkHops {
				return false
			}
			cur = cur[:len(cur)-1]
			if !follow(p) {
				return false
			}
		case !info.IsDir() && slices.ContainsFunc(todo, func(s string) bool { return s != "" && s != "." }):
			return false
		}
	}
	return in(cur)
}

// objectID is the git object id of the object of kind with body.
func objectID(newHash func() hash.Hash, kind string, body []byte) []byte {
	h := newHash()
	fmt.Fprintf(h, "%s %d\x00", kind, len(body))
	h.Write(body)
	return h.Sum(nil)
}
