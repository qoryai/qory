package stepclone

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	"golang.org/x/text/unicode/norm"
)

// change is a path of a repository that the put-back sets back: removed when the change
// added it, and otherwise checked out from the repository's base commit.
type change struct {
	path  string
	added bool
}

// stopLine is the end of each stop's second line.
const stopLine = "qory made no copy and ran no second run."

// fold is p as a file system that ignores the case and the Unicode form of names compares
// it. The stops compare so, which stops more, rather than less.
func fold(p string) string { return strings.ToLower(norm.NFC.String(p)) }

// within reports whether p is place or lies under it. It compares the two as the caller
// gives them: as written, or both folded with [fold].
func within(p, place string) bool { return p == place || strings.HasPrefix(p, place+"/") }

// folders are the put_back folders of each repository, by index.
func (c *Clones) folders() map[int][]string {
	out := map[int][]string{}
	for _, f := range c.m.PutBack.Folders {
		i := c.index[f.Repository]
		out[i] = append(out[i], f.Path)
	}
	return out
}

// kept are the read_only places of every step and the keep places of repository i.
func (c *Clones) kept(i int) []string {
	var out []string
	for _, s := range c.m.Steps {
		for _, p := range s.ReadOnly {
			if c.index[p.Repository] == i {
				out = append(out, p.Path)
			}
		}
	}
	for _, p := range c.m.PutBack.Keep {
		if c.index[p.Repository] == i {
			out = append(out, p.Path)
		}
	}
	return out
}

// diff runs git diff with args on the private source of repository r. Submodules are
// listed too, which the flags of hostgit leave out.
func diff(ctx context.Context, r Repository, args ...string) ([]byte, error) {
	out, err := git(ctx, r.Source, "", nil, append([]string{"diff", "-z", "--no-renames", "--ignore-submodules=none"},
		args...)...)
	if err != nil {
		return nil, fmt.Errorf("Make the private git source of the repository again: its diff failed.\n"+
			"Repository %s: %w", cut(r.Name), err)
	}
	return out, nil
}

// secondRunStop is a [*Stop] when the base commit and the commit under review differ in
// the top .gitmodules, or in a .gitattributes, in any case, in, below or above a
// put_back folder: git reads both when it writes the put-back copy.
func (c *Clones) secondRunStop(ctx context.Context) error {
	folders := c.folders()
	for _, i := range slices.Sorted(maps.Keys(folders)) {
		r := c.repos[i]
		out, err := diff(ctx, r, "--name-only", c.base[i], r.Commit)
		if err != nil {
			return err
		}
		for _, p := range strings.Split(string(out), "\x00") {
			folded := fold(p)
			if folded != ".gitmodules" && (path.Base(folded) != ".gitattributes" || !readFor(path.Dir(folded), folders[i])) {
				continue
			}
			return &Stop{Line: fmt.Sprintf("Undo the change to .gitattributes or .gitmodules for a second run.\n"+
				"%s of %s differs from its base commit %s, and git reads it when it writes the put-back copy; %s",
				cut(p), repositoryName(r, i == c.index[""]), c.base[i][:12], stopLine)}
		}
	}
	return nil
}

// readFor reports whether git reads a .gitattributes in the folder dir, "." for the top,
// folded, when it writes a file in one of folders: dir is a folder, a folder below one,
// or a folder above one.
func readFor(dir string, folders []string) bool {
	for _, f := range folders {
		f = fold(f)
		if f == "." || dir == "." || within(dir, f) || strings.HasPrefix(f, dir+"/") {
			return true
		}
	}
	return false
}

// repositoryName is r as a line prints it: "the run's repository" when run is set.
func repositoryName(r Repository, run bool) string {
	if run {
		return "the run's repository"
	}
	return "repository " + cut(r.Name)
}

// putBackPlan is, by repository index, each path in a put_back folder ("." is the top)
// that differs from the base, outside the kept places as written. It is a [*Stop] for a
// path above a kept place, or at, in or above a nested further repository's folder.
func (c *Clones) putBackPlan(ctx context.Context) (map[int][]change, error) {
	plan := map[int][]change{}
	folders := c.folders()
	for _, i := range slices.Sorted(maps.Keys(folders)) {
		r := c.repos[i]
		kept := c.kept(i)
		nested := c.nested(i)
		seen := map[string]bool{}
		for _, f := range folders[i] {
			args := []string{"--name-status", c.base[i], r.Commit, "--"}
			if f != "." {
				args = append(args, ":(literal)"+f)
			}
			out, err := diff(ctx, r, args...)
			if err != nil {
				return nil, err
			}
			changes, err := nameStatus(out)
			if err != nil {
				return nil, err
			}
			for _, ch := range changes {
				p := fold(ch.path)
				if seen[ch.path] || slices.ContainsFunc(kept, func(k string) bool { return within(ch.path, k) }) {
					continue
				}
				seen[ch.path] = true
				for _, n := range nested {
					if within(p, n.dir) || strings.HasPrefix(n.dir, p+"/") {
						return nil, &Stop{Line: fmt.Sprintf("Keep put_back.folders off the folder of a further "+
							"repository.\nThe put-back of %s would set back %s, at the folder of repository %s; %s",
							repositoryName(r, i == c.index[""]), cut(ch.path), cut(n.name), stopLine)}
					}
				}
				for _, k := range kept {
					if !ch.added && strings.HasPrefix(fold(k), p+"/") {
						return nil, c.underFile(i, ch.path, k)
					}
				}
				plan[i] = append(plan[i], ch)
			}
		}
	}
	return plan, nil
}

// underFile is the [*Stop] for a read_only or keep place, place, under file, a path where
// the base commit of repository i has a file: the put-back copy cannot have both.
func (c *Clones) underFile(i int, file, place string) *Stop {
	return &Stop{Line: fmt.Sprintf("Remove the read_only or put_back.keep place under a file of the base commit.\n"+
		"The base commit of %s has a file at %s, so the put-back copy cannot keep %s; %s",
		repositoryName(c.repos[i], i == c.index[""]), cut(file), cut(place), stopLine)}
}

// nestedRepository is a further repository whose folder lies inside another repository's.
type nestedRepository struct {
	// name is the repository's name, and dir its folder from the other repository's top,
	// folded.
	name, dir string
}

// nested are the repositories whose folders lie inside the folder of repository i.
func (c *Clones) nested(i int) []nestedRepository {
	var out []nestedRepository
	top := c.repos[i].Dir
	for j, r := range c.repos {
		switch {
		case j == i || r.Dir == ".":
		case top == ".":
			out = append(out, nestedRepository{r.Name, fold(r.Dir)})
		case strings.HasPrefix(r.Dir, top+"/"):
			out = append(out, nestedRepository{r.Name, fold(strings.TrimPrefix(r.Dir, top+"/"))})
		}
	}
	return out
}

// nameStatus reads the output of git diff -z --name-status: a status letter, then the
// path, each ended by a NUL. With --no-renames, each status is A, D, M or T.
func nameStatus(out []byte) ([]change, error) {
	fields := strings.Split(strings.TrimSuffix(string(out), "\x00"), "\x00")
	if len(fields) == 1 && fields[0] == "" {
		return nil, nil
	}
	if len(fields)%2 != 0 {
		return nil, errors.New("Report a qory bug at github.com/qoryai/qory/issues: git diff gave an unknown list.\n" +
			"The list has an odd number of fields.")
	}
	var changes []change
	for i := 0; i < len(fields); i += 2 {
		switch fields[i] {
		case "A", "D", "M", "T":
		default:
			return nil, fmt.Errorf("Report a qory bug at github.com/qoryai/qory/issues: git diff gave an unknown list.\n"+
				"The list has the status %s.", cut(fields[i]))
		}
		changes = append(changes, change{path: fields[i+1], added: fields[i] == "A"})
	}
	return changes, nil
}

// putBack removes each added path of repository i, with the folders left empty, from its
// clone at folder, root, and the index, then checks out the other paths from the base. A
// link at or above a read_only or keep place is a [*Stop], from [Clones.linkStop].
func (c *Clones) putBack(ctx context.Context, root *os.Root, folder string, i int, changes []change) error {
	if err := c.linkStop(root, i, c.kept(i), true); err != nil {
		return err
	}
	var restore, removed []string
	for _, ch := range changes {
		if !ch.added {
			restore = append(restore, ch.path)
			continue
		}
		// os.Root follows a link inside the root on the way to a name. On a volume that
		// ignores case, the clone can have a link where the commit has a folder;
		// [caseStop] stops there first, and this check stays as a second guard.
		if d := path.Dir(ch.path); d != "." {
			at, err := linkOn(root, d)
			if err != nil {
				return err
			}
			if at != "" {
				return &Stop{Line: fmt.Sprintf("Remove the link on the way to a file that the put-back removes, "+
					"for a second run.\n%s of %s is a link on the way to %s, which the commit under review adds; %s",
					cut(at), repositoryName(c.repos[i], i == c.index[""]), cut(ch.path), stopLine)}
			}
		}
		if err := root.RemoveAll(filepath.FromSlash(ch.path)); err != nil {
			return local(err)
		}
		removed = append(removed, ch.path)
		for d := path.Dir(ch.path); d != "."; d = path.Dir(d) {
			// A folder that still has an entry stays.
			if root.Remove(filepath.FromSlash(d)) != nil {
				break
			}
		}
	}
	// The index then has the work tree's files: git status lists the put-back as staged.
	for _, run := range []struct {
		paths []string
		args  []string
	}{
		{removed, []string{"rm", "--quiet", "--cached", "--ignore-unmatch"}},
		{restore, []string{"checkout", "--quiet", c.base[i]}},
	} {
		if len(run.paths) == 0 {
			continue
		}
		args := slices.Concat([]string{"--literal-pathspecs"}, run.args,
			[]string{"--pathspec-from-file=-", "--pathspec-file-nul"})
		if _, err := git(ctx, filepath.Join(folder, ".git"), folder, []byte(strings.Join(run.paths, "\x00")),
			args...); err != nil {
			return fmt.Errorf("Fetch the repository again for a new git source; if the put-back fails again, "+
				"check the disk.\nRepository %s: %w", cut(c.repos[i].Name), err)
		}
	}
	return nil
}

// linkStop is a [*Stop] when a name on the way to one of places of repository i, the place
// included, is a link in its clone, root: the commit under review writes the links. The
// stop is the put-back's when second is set, and the binds' otherwise.
func (c *Clones) linkStop(root *os.Root, i int, places []string, second bool) error {
	for _, place := range places {
		at, err := linkOn(root, place)
		if err != nil {
			return err
		}
		if at != "" {
			where := fmt.Sprintf("%s of %s is a link on the way to the place %s", cut(at),
				repositoryName(c.repos[i], i == c.index[""]), cut(place))
			if at == place {
				where = fmt.Sprintf("The place %s of %s is a link", cut(place), repositoryName(c.repos[i], i == c.index[""]))
			}
			if !second {
				return &Stop{Line: "Replace the link at or above a read_only place for the step.\n" +
					where + "; qory removed the clone and ran no step."}
			}
			return &Stop{Line: "Replace the link at or above a read_only or put_back.keep place for a second run.\n" +
				where + "; " + stopLine}
		}
	}
	return nil
}

// linkOn is the first name on the way to p in root, p included, that is a link, or "" for
// none. The walk ends at the first name that does not exist.
func linkOn(root *os.Root, p string) (string, error) {
	names := strings.Split(p, "/")
	for k := range names {
		at := path.Join(names[:k+1]...)
		fi, err := root.Lstat(filepath.FromSlash(at))
		if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) {
			return "", nil
		}
		if err != nil {
			return "", local(err)
		}
		if fi.Mode()&fs.ModeSymlink != 0 {
			return at, nil
		}
	}
	return "", nil
}
