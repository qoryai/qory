package cmd_test

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/qoryai/forager/event"

	"github.com/qoryai/qory/cmd"
	"github.com/qoryai/qory/internal/proxygit/proxygittest"
	"github.com/qoryai/qory/internal/stepclone"
)

// addCommits adds n commits to main of the bare repository bare and returns them, oldest
// first.
func addCommits(t *testing.T, bare string, n int) []string {
	t.Helper()
	work := tempDir(t)
	proxygittest.Git(t, work, "clone", "--quiet", bare, ".")
	var added []string
	for i := range n {
		writeFile(t, filepath.Join(work, "count.txt"), fmt.Sprintf("%d\n", i))
		commitAll(t, work, fmt.Sprintf("Commit %d", i))
		added = append(added, proxygittest.Git(t, work, "rev-parse", "HEAD"))
	}
	proxygittest.Git(t, work, "push", "--quiet", "origin", "main")
	return added
}

// historyRepo is a [stepsRepo] of acme/site and the further repository acme/lib, each with
// eight commits on main above its first one; the run starts at the newest commit of
// acme/site. It returns the steps and the eight commits of each, oldest first.
func historyRepo(t *testing.T) (s *stepsRepo, site, lib []string) {
	t.Helper()
	s = newStepsRepo(t, nil)
	site = addCommits(t, s.bare, 8)
	s.first = site[len(site)-1]
	s.h.server.Repository(t, "acme/lib", "main", map[string]string{"lib.txt": "lib\n"})
	lib = addCommits(t, filepath.Join(s.h.server.Root, "acme", "lib.git"), 8)
	s.repositories = "acme/site,acme/lib"
	return s, site, lib
}

// historyLock is a document of check-lock for criteria 3 with the step check, whose
// put_back has the entries bases, and with commit as its member commit when it is not "".
// The folder checks is put back in the run's repository when bases has an entry for it,
// else in acme/lib.
func historyLock(commit string, bases ...string) string {
	member := ""
	if commit != "" {
		member = fmt.Sprintf(`"commit": %q, `, commit)
	}
	folder := `{"repository": "acme/lib", "path": "checks"}`
	for _, b := range bases {
		if !strings.Contains(b, `"repository"`) {
			folder = `{"path": "checks"}`
		}
	}
	return `{"criteria": {"version": 3}, ` + member + `"step_manifest": {"steps": [{"id": "check", "command": "sh run.sh", ` +
		`"result_file": "out/check.json", "minutes": 5, "read_only": []}], "put_back": {"base": [` + strings.Join(bases, ", ") +
		`], "folders": [` + folder + `], "keep": [], "steps": ["check"]}}}`
}

// baseOf is a put_back.base entry of commit, for the run's repository when repository is "".
func baseOf(repository, commit string) string {
	if repository == "" {
		return fmt.Sprintf(`{"commit": %q}`, commit)
	}
	return fmt.Sprintf(`{"repository": %q, "commit": %q}`, repository, commit)
}

// ancestorIn reports whether git merge-base --is-ancestor of commit and HEAD exits 0 in the
// repository at dir.
func ancestorIn(dir, commit string) bool {
	c := exec.Command("git", "merge-base", "--is-ancestor", commit, "HEAD")
	c.Dir = dir
	c.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+os.DevNull)
	return c.Run() == nil
}

// TestASessionGetsTheHistoryDownToEachPutBackBase is a run whose lock has a put_back.base
// six commits below the head in the run's repository and in acme/lib, and its commit three
// below the head: when the session starts, git finds each as an ancestor of the head in its
// checkout, and both checkouts are still shallow.
func TestASessionGetsTheHistoryDownToEachPutBackBase(t *testing.T) {
	t.Cleanup(cmd.SetHistoryFetch(2, 2000))
	s, site, lib := historyRepo(t)
	s.locks = []lockOf{{historyLock(site[4], baseOf("", site[1]), baseOf("acme/lib", lib[1])), "write-checks"}}
	var found []string
	r := s.run(t, func(dir string) {
		libDir := filepath.Join(dir, ".qory", "repositories", "acme", "lib")
		for _, c := range []struct{ name, dir, commit string }{
			{"the run's base", dir, site[1]}, {"the lock's commit", dir, site[4]}, {"acme/lib's base", libDir, lib[1]},
		} {
			if ancestorIn(c.dir, c.commit) {
				found = append(found, c.name)
			}
		}
		for _, d := range []string{dir, libDir} {
			if _, err := os.Stat(filepath.Join(d, ".git", "shallow")); err != nil {
				t.Errorf("%s is not shallow: %v", d, err)
			}
		}
	}, nil)
	if r.err != nil {
		t.Fatalf("%v\n%s", r.err, r.out)
	}
	if want := "the run's base, the lock's commit, acme/lib's base"; strings.Join(found, ", ") != want {
		t.Errorf("the session found %q as ancestors, want %s\n%s", found, want, r.out)
	}
}

// TestTheLockCommitComesWithAFurtherBaseAlone is a lock whose put_back.base is of acme/lib
// alone: the run's checkout still gets the history down to the lock's commit, three below
// the head, which the checks look for there.
func TestTheLockCommitComesWithAFurtherBaseAlone(t *testing.T) {
	t.Cleanup(cmd.SetHistoryFetch(2, 2000))
	s, site, lib := historyRepo(t)
	s.locks = []lockOf{{historyLock(site[4], baseOf("acme/lib", lib[1])), "write-checks"}}
	var found []string
	r := s.run(t, func(dir string) {
		if ancestorIn(dir, site[4]) {
			found = append(found, "the lock's commit")
		}
		if ancestorIn(filepath.Join(dir, ".qory", "repositories", "acme", "lib"), lib[1]) {
			found = append(found, "acme/lib's base")
		}
	}, nil)
	if r.err != nil {
		t.Fatalf("%v\n%s", r.err, r.out)
	}
	if want := "the lock's commit, acme/lib's base"; strings.Join(found, ", ") != want {
		t.Errorf("the session found %q as ancestors, want %s\n%s", found, want, r.out)
	}
}

// TestARunWithNoPutBackBaseFetchesNoHistory is a lock with no put_back: the session's
// checkout has the head alone, as the fetch at depth one left it.
func TestARunWithNoPutBackBaseFetchesNoHistory(t *testing.T) {
	t.Cleanup(cmd.SetHistoryFetch(2, 2000))
	s, _, _ := historyRepo(t)
	s.locks = []lockOf{{stepsLock(3, "check"), "write-checks"}}
	count := ""
	r := s.run(t, func(dir string) { count = proxygittest.Git(t, dir, "rev-list", "--count", "HEAD") }, nil)
	if r.err != nil {
		t.Fatalf("%v\n%s", r.err, r.out)
	}
	if count != "1" {
		t.Errorf("the checkout has %s commits, want the head alone", count)
	}
}

// TestTheStepsGetTheCommitThatTheBranchWasCutFrom is a run on a branch with a commit above
// main, and with acme/lib at its default branch: the steps' clone of the run's repository
// gets the commit of main that the branch was cut from, which its git source has with its
// files, and that of acme/lib gets no base. The step runs.
func TestTheStepsGetTheCommitThatTheBranchWasCutFrom(t *testing.T) {
	s, _, lib := historyRepo(t)
	s.locks = []lockOf{{stepsLock(3, "check"), "write-checks"}}
	head := s.earlierPush(t)
	s.api.pushedCommits = fmt.Sprintf(`[{"system":%q,"path":"acme/site","collection":"R_1001","write_path":"qory/wi_8Kx2mQ4vT9","commit":%q,"run_id":"run_old","cancelled":false,"at":"2026-11-16T09:00:00Z"}]`, proxygittest.Host, head)
	var got []string
	files := ""
	t.Cleanup(cmd.SetStepRepositories(func(repos []stepclone.Repository) {
		for _, r := range repos {
			got = append(got, r.Name+" "+r.Commit+" "+strings.Join(r.Bases, " "))
		}
		files = proxygittest.Git(t, repos[0].Source, "ls-tree", "--name-only", s.first, "count.txt", "earlier.txt")
	}))
	r := s.run(t, nil, nil)
	if want := []string{"acme/site " + head + " " + s.first, "acme/lib " + lib[7] + " "}; !slices.Equal(got, want) {
		t.Errorf("the clones get %q, want %q\n%s", got, want, r.out)
	}
	if files != "count.txt" {
		t.Errorf("the base commit has the files %q in the git source, want count.txt alone", files)
	}
	if len(s.specs) != 1 {
		t.Errorf("%d steps ran, want 1\n%s", len(s.specs), r.out)
	}
}

// TestTheStepsGetTheBaseThatTheBranchHadAtTheLock is a run on a branch that was cut from main's
// first commit, whose checks were locked at its one commit, and that an earlier run then merged
// main's head into: the steps' clone gets main's head and the commit that the branch was cut
// from, which the git source has with its files.
func TestTheStepsGetTheBaseThatTheBranchHadAtTheLock(t *testing.T) {
	s, site, _ := historyRepo(t)
	work := tempDir(t)
	proxygittest.Git(t, work, "clone", "--quiet", s.bare, ".")
	proxygittest.Git(t, work, "checkout", "--quiet", "--detach", site[0])
	writeFile(t, filepath.Join(work, "check.txt"), "check\n")
	commitAll(t, work, "Lock the checks")
	lock := gitHead(t, work)
	proxygittest.Git(t, work, "-c", "user.name=Example", "-c", "user.email=example@example.com", "merge", "--quiet", "--no-ff", "-m", "Merge main", site[7])
	proxygittest.Git(t, work, "push", "--quiet", "origin", "HEAD:refs/heads/qory/"+workItem)
	s.api.pushedCommits = fmt.Sprintf(`[{"system":%q,"path":"acme/site","collection":"R_1001","write_path":"qory/wi_8Kx2mQ4vT9","commit":%q,"run_id":"run_old","cancelled":false,"at":"2026-11-16T09:00:00Z"}]`, proxygittest.Host, gitHead(t, work))
	s.locks = []lockOf{{historyLock(lock, baseOf("", lock)), "write-checks"}}
	var bases []string
	count := ""
	t.Cleanup(cmd.SetStepRepositories(func(repos []stepclone.Repository) {
		bases = repos[0].Bases
		count = proxygittest.Git(t, repos[0].Source, "show", site[0]+":count.txt")
	}))
	r := s.run(t, nil, nil)
	if want := []string{site[7], site[0]}; !slices.Equal(bases, want) || count != "0" {
		t.Errorf("the clones get the bases %q, and the old one has count.txt %q, want %q and 0\n%s", bases, count, want, r.out)
	}
}

// stopsBeforeTheSession checks that r stopped before the setup with the line want, and
// that no step or session ran.
func stopsBeforeTheSession(t *testing.T, s *stepsRepo, r pushed, want string) {
	t.Helper()
	wants(t, r.out, want)
	if order := stepsOrder(r.calls); len(order) != 0 {
		t.Errorf("calls %q, want none of the setup, the steps or the join", order)
	}
	if s.session != nil || len(s.specs) != 0 {
		t.Errorf("the session joined or a step ran\n%s", r.out)
	}
	r.wantsClose(t, event.StateFailed, 1)
}

// TestABaseBelowTheLimitStopsTheRun is a put_back.base six commits below the head with a
// limit of four: the run stops before the session with the line for the run's repository.
func TestABaseBelowTheLimitStopsTheRun(t *testing.T) {
	t.Cleanup(cmd.SetHistoryFetch(2, 4))
	s, site, lib := historyRepo(t)
	s.locks = []lockOf{{historyLock("", baseOf("", site[1]), baseOf("acme/lib", lib[6])), "write-checks"}}
	r := s.run(t, nil, nil)
	stopsBeforeTheSession(t, s, r, "qory run: The commit of a version of an artifact is not in the history that qory fetched.\n"+
		"  Version 1 of check-lock, which the workflow write-checks pushed, was written at commit "+site[1][:12]+" of acme/site. "+
		"That commit is not among the 4 commits below commit "+
		site[7][:12]+", which this run checks out; the code is used\n")
}

// TestALockCommitOffTheBranchStopsTheRun is a lock whose commit is on no line of the run's
// history: the run stops before the session with the line for the run's repository.
func TestALockCommitOffTheBranchStopsTheRun(t *testing.T) {
	t.Cleanup(cmd.SetHistoryFetch(2, 2000))
	s, site, _ := historyRepo(t)
	work := tempDir(t)
	proxygittest.Git(t, work, "clone", "--quiet", s.bare, ".")
	proxygittest.Git(t, work, "checkout", "--quiet", "-b", "side", site[2])
	writeFile(t, filepath.Join(work, "side.txt"), "side\n")
	commitAll(t, work, "A side commit")
	side := proxygittest.Git(t, work, "rev-parse", "HEAD")
	proxygittest.Git(t, work, "push", "--quiet", "origin", "side")
	s.locks = []lockOf{{historyLock(side, baseOf("", site[5])), "write-checks"}}
	r := s.run(t, nil, nil)
	stopsBeforeTheSession(t, s, r, "qory run: The commit of a version of an artifact is not in the history that qory fetched.\n"+
		"  Version 1 of check-lock, which the workflow write-checks pushed, was written at commit "+side[:12]+" of acme/site. "+
		"That commit is not among the 2000 commits below commit "+
		site[7][:12]+", which this run checks out; the code is used\n")
}

// TestAFurtherBaseOffItsDefaultBranchStopsTheRun is a put_back.base of acme/lib on a branch
// that is not its default branch: the fetches reach the start of acme/lib's history, and
// the run stops before the session with the line for a further repository.
func TestAFurtherBaseOffItsDefaultBranchStopsTheRun(t *testing.T) {
	t.Cleanup(cmd.SetHistoryFetch(2, 2000))
	s, site, lib := historyRepo(t)
	work := tempDir(t)
	proxygittest.Git(t, work, "clone", "--quiet", filepath.Join(s.h.server.Root, "acme", "lib.git"), ".")
	proxygittest.Git(t, work, "checkout", "--quiet", "-b", "side", lib[3])
	writeFile(t, filepath.Join(work, "side.txt"), "side\n")
	commitAll(t, work, "A side commit")
	side := proxygittest.Git(t, work, "rev-parse", "HEAD")
	proxygittest.Git(t, work, "push", "--quiet", "origin", "side")
	s.locks = []lockOf{{historyLock(site[7], baseOf("", site[5]), baseOf("acme/lib", side)), "write-checks"}}
	r := s.run(t, nil, nil)
	stopsBeforeTheSession(t, s, r, "qory run: The commit of a version of an artifact is not in the history that qory fetched.\n"+
		"  Version 1 of check-lock, which the workflow write-checks pushed, was written at commit "+side[:12]+" of acme/lib. "+
		"That commit is not among the 2000 commits below commit "+
		lib[7][:12]+", the head of the default branch of acme/lib; the code is used\n")
}

// TestAFailedHistoryFetchStopsTheRun is a forge that refuses every fetch after the fetch
// step: the fetch of the history fails, and the run stops before the session with git's line.
func TestAFailedHistoryFetchStopsTheRun(t *testing.T) {
	t.Cleanup(cmd.SetHistoryFetch(2, 2000))
	s, site, lib := historyRepo(t)
	s.locks = []lockOf{{historyLock("", baseOf("", site[1]), baseOf("acme/lib", lib[1])), "write-checks"}}
	refused := false
	s.onCall = func(call string) {
		if call == "host proxy closed" && !refused {
			refused = true
			s.h.server.Refuse("/acme/site.git/git-upload-pack")
		}
	}
	r := s.run(t, nil, nil)
	stopsBeforeTheSession(t, s, r, "qory run: The fetch of the history of repository acme/site failed.\n"+
		"  git fetch below commit "+site[7][:12]+" from "+proxygittest.Host+" failed: ")
}
