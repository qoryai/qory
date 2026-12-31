// Package stepclone makes the folders that the steps of a step manifest run in. Each step
// gets a clone of the run's repositories, laid out as the session's working folder: the
// run's repository at the top and each further repository at its folder, each at its
// commit under review, made from the repository's private git source alone. Every file of
// the clone is writable, and the step's read_only places are bound read-only. The second
// run gets the put-back copy: a clone whose put_back folders are set back to their
// repository's base commit, apart from the read_only and keep places.
package stepclone

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/qoryai/forager/session"
	"github.com/qoryai/forager/wall"

	"github.com/qoryai/qory/internal/hostgit"
	"github.com/qoryai/qory/internal/reviewcopy"
	"github.com/qoryai/qory/internal/stepmanifest"
)

// Repository is one repository of the run.
type Repository struct {
	// Name is the repository as a step manifest writes it: the folder's name for the folder
	// of a change request, else its path on the run's system.
	Name string
	// Path is the path on the run's system of a change request folder's repository, "" for
	// any other repository, whose Name is its path.
	Path string
	// Dir is its folder relative to the working folder, with / between names: "." for
	// the run's repository.
	Dir string
	// Commit is the commit under review, a full id.
	Commit string
	// Bases are the commits that the repository's branch met its base at, full ids: each clone
	// has each of them with its files, beside Commit.
	Bases []string
	// Source is the repository's private git source, which preparation.GitSource made.
	Source string
}

// Clone is the folder that one step runs in.
type Clone struct {
	// Dir is the working folder on this machine.
	Dir string
	// Binds are, parents first, each folder on the way to a read_only place of the step,
	// bound writable onto itself so that the step cannot rename it, then the read_only
	// places, bound read-only. Each is at its path on this machine, with no Target.
	Binds []wall.Mount
	// Missing are the step's read_only places that the clone does not have: they get no
	// bind, since a bind of a path that does not exist fails.
	Missing []stepmanifest.Place
}

// Stop is the reason that a step does not run: the clone's volume ignores case, a link
// is on the way to a locked place, or the put-back copy would not show the base state.
// Line starts with its fix. No clone or copy is left.
type Stop struct{ Line string }

func (s *Stop) Error() string { return s.Line }

// Clones makes the clones of the steps of one manifest.
type Clones struct {
	m     *stepmanifest.Manifest
	repos []Repository
	// index is each name of a repository, "" for the run's repository, with its index in
	// repos.
	index map[string]int
	// base is the base commit of each repository with a put_back.base entry, by index.
	base map[int]string
	// caseCause is the line that [Clones.SetCaseCause] set, "" when none.
	caseCause string
}

// SetCaseCause sets line, why the clones' folder is not on a case-sensitive volume, as
// the last line of each stop for a volume that ignores case.
func (c *Clones) SetCaseCause(line string) { c.caseCause = line }

// commitID is the form of a full commit id.
var commitID = regexp.MustCompile(`^(?:[0-9a-f]{40}|[0-9a-f]{64})$`)

// maxValue is the most characters of a name or path that an error prints.
const maxValue = 60

// New checks repos, the run's repositories, against m, a manifest that
// [stepmanifest.Parse] read, and returns the clones of its steps. Exactly one repository
// has the folder "."; each other has a clean, relative folder that no other repository
// has, outside every .git. A put_back list with the run's repository both by its name and
// by no name is an error, since both mean one repository, and so is a repository of m that
// is both a change request folder's name and the path of a repository of the run. The
// error's first line starts with its fix.
func New(m *stepmanifest.Manifest, repos []Repository) (*Clones, error) {
	c := &Clones{m: m, repos: slices.Clone(repos), index: map[string]int{}, base: map[int]string{}}
	run := slices.IndexFunc(repos, func(r Repository) bool { return r.Dir == "." })
	if run < 0 {
		return nil, errors.New(`Give stepclone.New the run's repository: no repository has the folder ".".`)
	}
	if err := c.namesAndPaths(); err != nil {
		return nil, err
	}
	c.index[""] = run
	dirs := map[string]bool{}
	for i, r := range repos {
		if err := checkRepository(r, i == run); err != nil {
			return nil, err
		}
		if dirs[r.Dir] {
			return nil, fmt.Errorf("Give each repository a different folder.\nTwo have the folder %s.", cut(r.Dir))
		}
		dirs[r.Dir] = true
		if r.Name == "" {
			continue
		}
		if _, ok := c.index[r.Name]; ok {
			return nil, fmt.Errorf("Give each repository a different name.\nTwo have the name %s.", cut(r.Name))
		}
		c.index[r.Name] = i
	}
	if err := c.knownRepositories(); err != nil {
		return nil, err
	}
	if m.PutBack == nil {
		return c, nil
	}
	if err := c.oneNameEach(); err != nil {
		return nil, err
	}
	for i, b := range m.PutBack.Base {
		at := c.index[b.Repository]
		if !commitID.MatchString(b.Commit) || len(b.Commit) != len(repos[at].Commit) {
			return nil, fmt.Errorf("Write put_back.base[%d] as a full commit id of %d characters.\nThe commit is %s.",
				i, len(repos[at].Commit), cut(b.Commit))
		}
		c.base[at] = b.Commit
	}
	for i, f := range m.PutBack.Folders {
		if at := c.index[f.Repository]; c.base[at] == "" {
			return nil, fmt.Errorf("Add a put_back.base entry for the repository of put_back.folders[%d].\n"+
				"The folder is in %s.", i, repositoryName(c.repos[at], at == c.index[""]))
		}
	}
	return c, nil
}

// namesAndPaths returns an error for a repository of m, as [Clones.eachRepository] walks
// them, that is both the name of a change request folder and the path of a repository of
// the run, a folder's repository too, in any case of letters, as the harness that writes
// the manifest compares them.
func (c *Clones) namesAndPaths() error {
	folders, paths := map[string]bool{}, map[string]bool{}
	for _, r := range c.repos {
		if r.Path != "" {
			folders[r.Name] = true
		}
		paths[strings.ToLower(cmp.Or(r.Path, r.Name))] = true
	}
	return c.eachRepository(func(repo, where string) error {
		if folders[repo] && paths[strings.ToLower(repo)] {
			return fmt.Errorf("Use a repository of the run for %s.\n"+
				"%s is the name of a change request folder and the path of a repository of the run.", cut(where), cut(repo))
		}
		return nil
	})
}

// knownRepositories returns an error for a repository of a step, a place, an install or
// put_back.base that is not one of the run's, as [stepmanifest.Manifest.CheckPlaces]
// does, before any clone.
func (c *Clones) knownRepositories() error {
	return c.eachRepository(func(repo, where string) error {
		if _, ok := c.index[repo]; ok {
			return nil
		}
		return fmt.Errorf("Use a repository of the run for %s.\nThe run has no repository %s.", cut(where), cut(repo))
	})
}

// eachRepository calls check with the repository of each step, read_only place, install,
// put_back.base, put_back.folders and put_back.keep entry of the manifest, and where it
// is, and returns the first error.
func (c *Clones) eachRepository(check func(repo, where string) error) error {
	for _, s := range c.m.Steps {
		if err := check(s.Repository, "step "+cut(s.ID)); err != nil {
			return err
		}
		for i, p := range s.ReadOnly {
			if err := check(p.Repository, fmt.Sprintf("read_only[%d] of step %s", i, cut(s.ID))); err != nil {
				return err
			}
		}
	}
	for i, in := range c.m.Install {
		if err := check(in.Repository, fmt.Sprintf("install[%d]", i)); err != nil {
			return err
		}
	}
	if c.m.PutBack == nil {
		return nil
	}
	for i, b := range c.m.PutBack.Base {
		if err := check(b.Repository, fmt.Sprintf("put_back.base[%d]", i)); err != nil {
			return err
		}
	}
	for _, l := range []struct {
		name   string
		places []stepmanifest.Place
	}{{"put_back.folders", c.m.PutBack.Folders}, {"put_back.keep", c.m.PutBack.Keep}} {
		for i, p := range l.places {
			if err := check(p.Repository, fmt.Sprintf("%s[%d]", l.name, i)); err != nil {
				return err
			}
		}
	}
	return nil
}

// checkRepository returns an error unless the folder, the commit and the source of r,
// the run's repository when run is true, have their forms.
func checkRepository(r Repository, run bool) error {
	if !run {
		names := strings.Split(r.Dir, "/")
		if r.Name == "" || r.Dir == "" || path.Clean(r.Dir) != r.Dir || path.IsAbs(r.Dir) || r.Dir == "." ||
			slices.ContainsFunc(names, func(n string) bool { return n == ".." || strings.EqualFold(n, ".git") }) {
			return fmt.Errorf("Give each further repository a name and a clean, relative folder outside .git.\n"+
				"Repository %s has the folder %s.", cut(r.Name), cut(r.Dir))
		}
	}
	if !commitID.MatchString(r.Commit) {
		return fmt.Errorf("Give each repository its commit under review as a full id.\n"+
			"Repository %s has the commit %s.", cut(r.Name), cut(r.Commit))
	}
	if !filepath.IsAbs(r.Source) || filepath.Clean(r.Source) != r.Source {
		return fmt.Errorf("Give each repository the absolute path of its private git source.\n"+
			"Repository %s has the path %s.", cut(r.Name), cut(r.Source))
	}
	return nil
}

// oneNameEach returns an error for a list of put_back that has an entry with no
// repository and an entry with the run's repository's name.
func (c *Clones) oneNameEach() error {
	name := c.repos[c.index[""]].Name
	if name == "" {
		return nil
	}
	pb := c.m.PutBack
	lists := []struct {
		name  string
		repos []string
	}{
		{"put_back.base", mapped(pb.Base, func(b stepmanifest.Base) string { return b.Repository })},
		{"put_back.folders", mapped(pb.Folders, func(p stepmanifest.Place) string { return p.Repository })},
		{"put_back.keep", mapped(pb.Keep, func(p stepmanifest.Place) string { return p.Repository })},
	}
	for _, l := range lists {
		if slices.Contains(l.repos, "") && slices.Contains(l.repos, name) {
			return fmt.Errorf("Name the run's repository in %s one way: with no repository, or by name.\n"+
				"It has entries both with no repository and as %s, which mean one repository.", l.name, cut(name))
		}
	}
	return nil
}

// mapped is f of each item of list.
func mapped[T any](list []T, f func(T) string) []string {
	out := make([]string, len(list))
	for i, item := range list {
		out[i] = f(item)
	}
	return out
}

// First makes the clone of the step with id for the first run at dir, an absolute path
// that does not exist yet: each repository at its commit under review. It checks the
// places of the manifest on the clone, then returns the binds of the step's read_only
// places. On an error it leaves no folder at dir.
func (c *Clones) First(ctx context.Context, id, dir string) (*Clone, error) {
	s, err := c.step(id, dir)
	if err != nil {
		return nil, err
	}
	return c.firstCopy(ctx, dir, func(roots map[string]*os.Root) (*Clone, error) { return c.binds(roots, dir, s) })
}

// firstCopy makes the clone at dir, as [Clones.First] says, and returns what then returns on
// it.
func (c *Clones) firstCopy(ctx context.Context, dir string,
	then func(roots map[string]*os.Root) (*Clone, error)) (*Clone, error) {
	return c.clone(ctx, dir, false, func(roots map[string]*os.Root) (*Clone, error) {
		if err := c.m.CheckPlaces(roots, c.repoFolders()); err != nil {
			return nil, err
		}
		return then(roots)
	})
}

// PassClone is the clone that the installs of a pass run in: its Binds are those of the
// read_only places of every step of the pass that does not stop.
type PassClone struct {
	*Clone
	// Steps has, by id, what [Clones.First] or [Clones.Second] would return for each step of
	// the pass at the same Dir: its clone, or its stop.
	Steps map[string]PassStep
}

// PassStep is one step of a [PassClone]: Clone, or Stop when the step does not run.
type PassStep struct {
	Clone *Clone
	Stop  *Stop
}

// Pass makes the clone of a pass at dir, for the installs that all its steps share: that of
// [Clones.First] for every step, or with second that of [Clones.Second] for put_back.steps.
// A copy of the clone that keeps the files' times has a clean index: git does not compare
// what a copy changes. A stop of every step is the error. Pass does not check dir, as
// [Clones.AppCopy] does not.
func (c *Clones) Pass(ctx context.Context, dir string, second bool) (*PassClone, error) {
	copyOf, steps := c.firstCopy, c.m.Steps
	if second {
		if c.m.PutBack == nil {
			return nil, errors.New("Add put_back to the manifest for a second pass.")
		}
		copyOf = c.putBackCopy
		steps = slices.DeleteFunc(slices.Clone(steps), func(s stepmanifest.Step) bool {
			return !slices.Contains(c.m.PutBack.Steps, s.ID)
		})
	}
	out := &PassClone{Steps: map[string]PassStep{}}
	clone, err := copyOf(ctx, dir, func(roots map[string]*os.Root) (*Clone, error) {
		var all stepmanifest.Step
		for _, s := range steps {
			one, err := c.binds(roots, dir, s)
			var stop *Stop
			if err != nil && !errors.As(err, &stop) {
				return nil, err
			}
			out.Steps[s.ID] = PassStep{Clone: one, Stop: stop}
			if stop == nil {
				all.ReadOnly = append(all.ReadOnly, s.ReadOnly...)
			}
		}
		for _, r := range c.repos {
			if err := copyableIndex(filepath.Join(dir, filepath.FromSlash(r.Dir), ".git", "config")); err != nil {
				return nil, local(err)
			}
		}
		return c.binds(roots, dir, all)
	})
	if err != nil {
		return nil, err
	}
	out.Clone = clone
	return out, nil
}

// copyableIndex adds to the git configuration at file that git compares a file with the
// index by its size and its time of change in whole seconds, and not by its inode or its
// times in parts of a second, which a copy can change.
func copyableIndex(file string) error {
	f, err := os.OpenFile(file, os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		return err
	}
	_, err = f.WriteString("[core]\n\ttrustctime = false\n\tcheckStat = minimal\n")
	return errors.Join(err, f.Close())
}

// Second makes the put-back copy of the step with id for the second run at dir, as
// [Clones.First] makes its clone, after the stop check of the second run, which returns
// a [*Stop] and makes no copy. In each repository with a folder in put_back.folders, each
// file that the change adds under a folder is removed, and each that it changes or
// deletes is set back to the repository's base commit, apart from the read_only places of
// every step and the keep places. It checks the places of the manifest on the clone
// before and after the put-back.
func (c *Clones) Second(ctx context.Context, id, dir string) (*Clone, error) {
	s, err := c.step(id, dir)
	if err != nil {
		return nil, err
	}
	if c.m.PutBack == nil || !slices.Contains(c.m.PutBack.Steps, id) {
		return nil, fmt.Errorf("Add the step to put_back.steps, or run it in the first run alone.\n"+
			"The step is %s.", cut(id))
	}
	return c.putBackCopy(ctx, dir, func(roots map[string]*os.Root) (*Clone, error) { return c.binds(roots, dir, s) })
}

// putBackCopy makes the put-back copy at dir, as [Clones.Second] says, and returns what then
// returns on it.
func (c *Clones) putBackCopy(ctx context.Context, dir string,
	then func(roots map[string]*os.Root) (*Clone, error)) (*Clone, error) {
	if err := c.secondRunStop(ctx); err != nil {
		return nil, err
	}
	back, err := c.putBackPlan(ctx)
	if err != nil {
		return nil, err
	}
	return c.clone(ctx, dir, true, func(roots map[string]*os.Root) (*Clone, error) {
		if err := c.m.CheckPlaces(roots, c.repoFolders()); err != nil {
			return nil, err
		}
		for i, b := range back {
			if err := c.putBack(ctx, roots[c.repos[i].Name], filepath.Join(dir, filepath.FromSlash(c.repos[i].Dir)), i, b); err != nil {
				return nil, err
			}
		}
		// The put-back changed the clone: check the places again before the binds.
		if err := c.m.CheckPlaces(roots, c.repoFolders()); err != nil {
			return nil, err
		}
		return then(roots)
	})
}

// AppCopy makes the app copy of a pass at dir, a path that does not exist yet: the clone
// of [Clones.First], or the put-back copy of [Clones.Second] when second is set, with
// their stops and no binds. AppCopy does not check dir: qory's steps give it an absolute,
// clean path in the folder of the step clones. Before the copy, it returns an error when
// dir is, lies inside or holds a place of avoid, compared after links, or when a link on
// the way to dir or to a place cannot be resolved: each place of avoid is one that a
// container of the run binds writable or works in. On an error it leaves no folder at dir.
func (c *Clones) AppCopy(ctx context.Context, dir string, second bool, avoid []string) (*Clone, error) {
	const overlaps = "Report a qory bug at github.com/qoryai/qory/issues: the app copy overlaps a container's folder.\n"
	real, err := resolved(dir)
	if err != nil {
		return nil, fmt.Errorf(overlaps+"qory could not resolve %s: %s", cut(dir), cut(err.Error()))
	}
	for _, place := range avoid {
		at, err := resolved(place)
		if err != nil {
			return nil, fmt.Errorf(overlaps+"qory could not resolve %s: %s", cut(place), cut(err.Error()))
		}
		if how := session.Overlap(at, real); how != "" {
			return nil, fmt.Errorf(overlaps+"%s %s the copy at %s.", cut(place), how, cut(dir))
		}
	}
	done := func(map[string]*os.Root) (*Clone, error) { return &Clone{Dir: dir}, nil }
	if !second {
		return c.firstCopy(ctx, dir, done)
	}
	if c.m.PutBack == nil {
		return nil, errors.New("Add put_back to the manifest for an app copy of the second pass.")
	}
	return c.putBackCopy(ctx, dir, done)
}

// resolved is p, an absolute path, with each link on the way to the nearest part of it that
// exists replaced by its target, and the names below that part as they are. The error is
// that of a part that exists, or may exist, and cannot be resolved, such as a loop of links.
func resolved(p string) (string, error) {
	var below []string
	for at := p; ; at = filepath.Dir(at) {
		real, err := filepath.EvalSymlinks(at)
		if err == nil {
			return filepath.Join(append([]string{real}, below...)...), nil
		}
		if !errors.Is(err, fs.ErrNotExist) || at == filepath.Dir(at) {
			return "", err
		}
		below = append([]string{filepath.Base(at)}, below...)
	}
}

// step is the step with id, after a check of dir.
func (c *Clones) step(id, dir string) (stepmanifest.Step, error) {
	if !filepath.IsAbs(dir) || filepath.Clean(dir) != dir {
		return stepmanifest.Step{}, fmt.Errorf("Give the clone of a step an absolute, clean path.\n"+
			"Step %s has the path %s.", cut(id), cut(dir))
	}
	i := slices.IndexFunc(c.m.Steps, func(s stepmanifest.Step) bool { return s.ID == id })
	if i < 0 {
		return stepmanifest.Step{}, fmt.Errorf("Run a step of the manifest.\nThe manifest has no step %s.", cut(id))
	}
	return c.m.Steps[i], nil
}

// clone makes the clone at dir, with each repository's put_back.base commit too when
// withBase is set, opens a root for each repository, and returns what then returns. It
// removes dir when it returns an error.
func (c *Clones) clone(ctx context.Context, dir string, withBase bool,
	then func(roots map[string]*os.Root) (*Clone, error)) (out *Clone, err error) {
	if err := os.Mkdir(dir, 0o755); err != nil {
		return nil, fmt.Errorf("Give the clone a new path in a folder that exists.\n%w", err)
	}
	defer func() {
		if err != nil {
			os.RemoveAll(dir)
		}
	}()
	if err := caseStop(dir, c.caseCause); err != nil {
		return nil, err
	}
	top, err := os.OpenRoot(dir)
	if err != nil {
		return nil, local(err)
	}
	defer top.Close()
	// The run's repository first, then each further one, a folder before those in it.
	order := make([]int, len(c.repos))
	for i := range order {
		order[i] = i
	}
	slices.SortStableFunc(order, func(a, b int) int {
		da, db := c.repos[a].Dir, c.repos[b].Dir
		if da == "." || db == "." {
			return boolInt(db == ".") - boolInt(da == ".")
		}
		return strings.Compare(da, db)
	})
	roots := map[string]*os.Root{}
	defer func() {
		for _, r := range roots {
			r.Close()
		}
	}()
	for _, i := range order {
		r := c.repos[i]
		if r.Dir != "." {
			if err := makeFolder(top, r); err != nil {
				return nil, err
			}
		}
		ids := []string{r.Commit}
		for _, b := range r.Bases {
			if !slices.Contains(ids, b) {
				ids = append(ids, b)
			}
		}
		if b, ok := c.base[i]; withBase && ok && !slices.Contains(ids, b) {
			ids = append(ids, b)
		}
		if err := checkout(ctx, filepath.Join(dir, filepath.FromSlash(r.Dir)), r, ids); err != nil {
			return nil, err
		}
		// roots has the run's repository by "" and by its name.
		names := []string{r.Name}
		if r.Dir == "." && r.Name != "" {
			names = append(names, "")
		}
		for _, name := range names {
			root, err := top.OpenRoot(filepath.FromSlash(r.Dir))
			if err != nil {
				return nil, local(err)
			}
			roots[name] = root
		}
	}
	return then(roots)
}

// repoFolders has the folder of each repository by name, and the run's repository's by ""
// as well, as roots has them, for [stepmanifest.Manifest.CheckPlaces].
func (c *Clones) repoFolders() map[string]string {
	dirs := map[string]string{}
	for _, r := range c.repos {
		dirs[r.Name] = r.Dir
		if r.Dir == "." {
			dirs[""] = "."
		}
	}
	return dirs
}

// boolInt is 1 for true.
func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// makeFolder makes the folder of r below top: each name on its way that exists must be a
// folder and not a link, and the last must not exist, since the run's repository would
// then have files where r goes.
func makeFolder(top *os.Root, r Repository) error {
	names := strings.Split(r.Dir, "/")
	for i := range names {
		at := filepath.FromSlash(path.Join(names[:i+1]...))
		fi, err := top.Lstat(at)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			if err := top.Mkdir(at, 0o755); err != nil {
				return local(err)
			}
			continue
		case err != nil:
			return local(err)
		case i == len(names)-1 || !fi.IsDir():
			return fmt.Errorf("Remove the path of a further repository from the run's repository.\n"+
				"The run's repository has %s, where repository %s goes.", cut(path.Join(names[:i+1]...)), cut(r.Name))
		}
	}
	return nil
}

// checkout makes the git folder of folder from r's private source with ids, then checks
// out r.Commit, detached. The git folder lists ids as shallow, so git reads no parent of
// them.
func checkout(ctx context.Context, folder string, r Repository, ids []string) error {
	gitDir := filepath.Join(folder, ".git")
	if err := reviewcopy.CopyObjects(ctx, r.Source, gitDir, ids...); err != nil {
		return cloneFailed(r, endedBy(ctx, err))
	}
	if err := os.WriteFile(filepath.Join(gitDir, "shallow"), []byte(strings.Join(ids, "\n")+"\n"), 0o644); err != nil {
		return cloneFailed(r, err)
	}
	// shortcut: the clone's .git has no exclude line for the further repositories' folders
	// and no core.ignorecase, so git status differs from the session's checkout; add both
	// when a locked check reads the state of git.
	if _, err := git(ctx, gitDir, folder, nil, "checkout", "--quiet", "--detach", r.Commit); err != nil {
		return cloneFailed(r, err)
	}
	return nil
}

// cloneFailed is the error of the clone of r that failed with err: a source whose
// objects fail the hash check, a git error, or a disk error.
func cloneFailed(r Repository, err error) error {
	return fmt.Errorf("%s\nRepository %s: %w", "Fetch the repository again for a new git source; if the clone fails again, check the disk.", cut(r.Name), err)
}

// caseOf is the check of the volume of a new clone; tests replace it.
var caseOf = foldsCase

// caseProbe and caseProbeOther are one name in two cases: the probe file of [foldsCase].
const caseProbe, caseProbeOther = "case-probe", "CASE-PROBE"

// foldsCase reports whether the volume of dir, a new and empty folder, finds a file by its
// name in the other case. It makes the file caseProbe in dir, looks up caseProbeOther, and
// removes the file before it returns. The error is that of a create, look-up or remove.
func foldsCase(dir string) (folds bool, err error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return false, err
	}
	defer root.Close()
	f, err := root.OpenFile(caseProbe, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return false, err
	}
	defer func() {
		if rmErr := root.Remove(caseProbe); rmErr != nil && err == nil {
			folds, err = false, rmErr
		}
	}()
	if err := f.Close(); err != nil {
		return false, err
	}
	a, err := root.Lstat(caseProbe)
	if err != nil {
		return false, err
	}
	b, err := root.Lstat(caseProbeOther)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return os.SameFile(a, b), nil
}

// FoldsCase is [foldsCase], for the choice of the folder that the clones go in.
func FoldsCase(dir string) (bool, error) { return foldsCase(dir) }

// caseStop is a [*Stop] unless the volume of dir, a new clone, compares case: on one that
// ignores case, a step reaches a locked file through its name in another case, and a
// writable folder bind can be a locked folder in another case. A stop ends with cause,
// when cause is not "".
func caseStop(dir, cause string) error {
	const fix = "Run on Linux, or put the run folder on a case-sensitive volume, then run again.\n"
	const end = "; qory made no copy and ran no step."
	if cause != "" {
		cause = "\n" + cause
	}
	folds, err := caseOf(dir)
	if err != nil {
		return &Stop{Line: fix + fmt.Sprintf("The check of whether %s is on a volume that ignores case failed: %s",
			filepath.Dir(dir), cut(err.Error())) + end + cause}
	}
	if folds {
		return &Stop{Line: fix + fmt.Sprintf("%s is on a volume that ignores case: %s and %s are one file",
			filepath.Dir(dir), caseProbe, caseProbeOther) + end + cause}
	}
	return nil
}

// local is the error of a file operation on this machine that failed with err.
func local(err error) error {
	return fmt.Errorf("Check the clone's folder on this machine: a file operation failed.\n%w", err)
}

// git runs [hostgit.Isolated]'s git on the git folder gitDir, with the work tree
// workTree unless it is "", input on its stdin, and returns what it printed on stdout.
// The error starts with the subcommand, the first of args that is no option, if any.
func git(ctx context.Context, gitDir, workTree string, input []byte, args ...string) ([]byte, error) {
	// git reads a pathspec from its working directory: the work tree's top, if any.
	pre, dir := []string{"--git-dir=" + gitDir}, gitDir
	if workTree != "" {
		pre, dir = append(pre, "--work-tree="+workTree), workTree
	}
	cmd, err := hostgit.Isolated(ctx, dir, slices.Concat(pre, args)...)
	if err != nil {
		return nil, fmt.Errorf("Install git 2.38 or later on this machine.\n%w", err)
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdin = bytes.NewReader(input)
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		line := strings.TrimSpace(stderr.String())
		if i := strings.LastIndexByte(line, '\n'); i >= 0 {
			line = line[i+1:]
		}
		name := "git"
		if i := slices.IndexFunc(args, func(a string) bool { return !strings.HasPrefix(a, "-") }); i >= 0 {
			name += " " + args[i]
		}
		return nil, endedBy(ctx, fmt.Errorf("%s failed: %w: %q", name, err, cut(line)))
	}
	return stdout.Bytes(), nil
}

// endedBy is err, and also ctx's cause once ctx has ended: a git that ctx stopped fails
// with its exit, which does not say that ctx stopped it.
func endedBy(ctx context.Context, err error) error {
	if ctx.Err() == nil {
		return err
	}
	return fmt.Errorf("%w: %w", err, context.Cause(ctx))
}

// binds are the binds of the read_only places of s in the clone at dir ([mounts]), and
// the places that the clone lacks. A link at or above a place in roots, the clone's
// repositories, is a [*Stop] ([Clones.linkStop]).
func (c *Clones) binds(roots map[string]*os.Root, dir string, s stepmanifest.Step) (*Clone, error) {
	for _, p := range s.ReadOnly {
		i := c.index[p.Repository]
		if err := c.linkStop(roots[p.Repository], i, []string{p.Path}, false); err != nil {
			return nil, err
		}
	}
	out := &Clone{Dir: dir}
	real, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return nil, local(err)
	}
	var rels []string
	for _, p := range s.ReadOnly {
		r := c.repos[c.index[p.Repository]]
		at, err := filepath.EvalSymlinks(filepath.Join(real, filepath.FromSlash(r.Dir), filepath.FromSlash(p.Path)))
		if errors.Is(err, fs.ErrNotExist) {
			out.Missing = append(out.Missing, p)
			continue
		}
		if err != nil {
			return nil, local(err)
		}
		rel, err := filepath.Rel(real, at)
		if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return nil, fmt.Errorf("Fix a read_only place that leads out of the clone.\nStep %s has the place %s.",
				cut(s.ID), cut(p.Path))
		}
		rels = append(rels, rel)
	}
	if out.Binds, err = mounts(real, rels); err != nil {
		return nil, err
	}
	return out, nil
}

// mounts are the binds of the read-only places at the paths rels below the clone at real:
// each folder on the way to a place, once and parents first, bound writable onto itself,
// so that a step cannot rename it and move the place, then the places ([outermost]). A
// place one name below real needs no folder bind: the working folder is a mount point
// (forager session/mounts.go:843-869, wall/step.go:80 and 122-124 at 0166a1e4). Paths are
// compared as written: [caseStop] stops on a volume where two cases name one folder.
func mounts(real string, rels []string) ([]wall.Mount, error) {
	var all []wall.Mount
	for _, rel := range rels {
		all = append(all, readOnly(filepath.Join(real, rel)))
	}
	places := outermost(all)
	var folders []wall.Mount
	for _, m := range places {
		rel, err := filepath.Rel(real, m.Path)
		if err != nil {
			return nil, local(err)
		}
		names := strings.Split(rel, string(filepath.Separator))
		for k := 1; k < len(names); k++ {
			folder := filepath.Join(append([]string{real}, names[:k]...)...)
			if !slices.ContainsFunc(folders, func(o wall.Mount) bool { return o.Path == folder }) {
				folders = append(folders, wall.Mount{Path: folder})
			}
		}
	}
	for _, f := range folders {
		if slices.ContainsFunc(places, func(p wall.Mount) bool { return under(f.Path, p.Path) }) {
			return nil, fmt.Errorf("Report a qory bug at github.com/qoryai/qory/issues: a read-only path would be "+
				"writable.\nThe folder is %s.", cut(f.Path))
		}
	}
	return append(folders, places...), nil
}

// readOnly is the read-only bind of the place at p on this machine, which the step
// container shows at the same path relative to the working folder.
func readOnly(p string) wall.Mount { return wall.Mount{Path: p, ReadOnly: true} }

// under reports whether p is dir or lies inside it.
func under(p, dir string) bool {
	return p == dir || strings.HasPrefix(p, dir+string(filepath.Separator))
}

// outermost are the mounts of all without one at the Path of an earlier one or inside the
// Path of another, by the paths as written: on a file system that compares case, "Tests"
// and "tests/x.sh" are two places, and each needs its bind.
func outermost(all []wall.Mount) []wall.Mount {
	var out []wall.Mount
	for _, m := range all {
		if !slices.ContainsFunc(all, func(o wall.Mount) bool { return m.Path != o.Path && under(m.Path, o.Path) }) &&
			!slices.ContainsFunc(out, func(o wall.Mount) bool { return o.Path == m.Path }) {
			out = append(out, m)
		}
	}
	return out
}

// cut is text, cut to at most [maxValue] characters with … after what is cut, and
// quoted when it has a character that a line does not show.
func cut(text string) string {
	if utf8.RuneCountInString(text) > maxValue {
		text = string([]rune(text)[:maxValue]) + "…"
	}
	if strings.ContainsFunc(text, func(r rune) bool { return r < 0x20 || r == 0x7f }) {
		return fmt.Sprintf("%q", text)
	}
	return text
}
