//go:build unix

package cmd

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/qoryai/qory/internal/foragerdir"
	"github.com/qoryai/qory/internal/hostrun"
	"github.com/qoryai/qory/internal/preparation"
	"github.com/qoryai/qory/internal/worktree"
)

// newMemberSteps are the steps of a member's session whose lock has the step manifest
// manifest. The checkout is a linked worktree of a repository that has the file page, and in
// it is the checkout docs of a further repository. $TOP is the folder of all of it.
func newMemberSteps(t *testing.T, manifest string) (s memberSteps, top string, log *bytes.Buffer) {
	t.Helper()
	t.Cleanup(SetPlainStepClones())
	fakeDocker(t)
	top, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	log = &bytes.Buffer{}
	main, checkout := filepath.Join(top, "main"), filepath.Join(top, "work")
	commit := newRepo(t, main, "page", "from the commit\n")
	writeIn(t, main, ".env", "TOKEN=main\n")
	gitIn(t, main, "worktree", "add", "--quiet", "--detach", checkout)
	writeIn(t, checkout, "page", "not committed\n")
	// The further repository is a worktree too, and has a hooks folder as a member can set it.
	docs := newRepo(t, filepath.Join(top, "docs"), "guide", "guide\n")
	gitIn(t, filepath.Join(top, "docs"), "config", "core.hooksPath", ".githooks")
	gitIn(t, filepath.Join(top, "docs"), "worktree", "add", "--quiet", "--detach", filepath.Join(checkout, "docs"))
	for _, dir := range []string{"run", "home"} {
		if err := os.Mkdir(filepath.Join(top, dir), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	// The results are read-only.
	t.Cleanup(func() { _ = removeMemberSteps(foragerdir.Dir(filepath.Join(top, "run"))) })
	snapshot := lockSnapshot(t, 1)
	writeIn(t, snapshot, "check-setup/main/v1/setup.json", `{"variables":["STRIPE_TEST_KEY","MAIL_TEST_KEY"]}`)
	api := newLockAPI(t, 1, []lockVersion{{n: 1, writer: byChecks, content: `{"criteria": {"version": 1}, "step_manifest": ` + manifest + `}`}})
	return memberSteps{client: api.client, workflow: "verify", before: lockBefore, snapshot: snapshot, home: filepath.Join(top, "home"),
		checkout: checkout, commit: commit, runtime: "claude", run: foragerdir.Dir(filepath.Join(top, "run")), number: 1, log: log,
		branch: &preparation.WorkBranch{Repositories: []preparation.WorkRepository{
			{Path: "acme/shop", Dir: "."}, {Path: "acme/docs", Dir: "docs", Commit: docs}}},
		paths: []worktree.Path{{From: ".env", To: ".env"}, {From: "gone", To: "gone"}, {From: filepath.Join(top, "keys"), To: "keys"}},
		env:   []string{"PATH=" + os.Getenv("PATH"), "HOME=" + top, "TOP=" + top, "STRIPE_TEST_KEY=sk-test-1234567", "MAIL_TEST_KEY="},
	}, top, log
}

// memberManifest is a manifest with one step that takes variables and runs command.
func memberManifest(command string) string {
	return fmt.Sprintf(`{"inputs": ["check-setup"], "steps": [{"id": "a", "command": %q, "result_file": "out/a.json", "minutes": 5, "read_only": [], "variables": true}]}`, command)
}

// TestTheStepsBeforeAMembersSession: a step runs on the commit, not on what the member has
// not committed, with the further repository, the member's .env and the environment. The
// results stay and all else goes, and a second call starts from nothing.
func TestTheStepsBeforeAMembersSession(t *testing.T) {
	s, top, log := newMemberSteps(t, memberManifest(`cat page docs/guide .env; echo "key $STRIPE_TEST_KEY"; exit 1`))
	for range 2 {
		log.Reset()
		res, err := s.runBefore(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		want := "from the commit\nguide\nTOKEN=main\nkey ***\n"
		if got, _ := readFile(t, res.folder, "first/a/log"); got != want {
			t.Errorf("the step wrote\n%s\nwant\n%s", got, want)
		}
		if want := "[qory] Copied from the checkout: .env.\n[qory] gone is not in the copies: the checkout does not have it.\n[qory] keys is not in the copies: its source does not exist.\n[qory] step first/a\n" + want; log.String() != want {
			t.Errorf("the log has\n%s\nwant\n%s", log, want)
		}
		if b, err := os.ReadFile(res.log); err != nil || string(b) != log.String() {
			t.Errorf("%v, the file of the log has\n%s", err, b)
		}
		if rec, raw := record(t, res.folder, passFirst, "a"); rec.Exit == nil || *rec.Exit != 1 || res.plan == nil || res.unlocked != nil {
			t.Errorf("result.json %s, results %+v", raw, res)
		}
		if got := names(t, string(s.run)); !slices.Equal(got, []string{memberStepsDir}) {
			t.Errorf("the run's folder has %q", got)
		}
		if got := names(t, filepath.Dir(res.folder)); !slices.Equal(got, []string{filepath.Base(res.folder), memberStepsLog}) {
			t.Errorf("the steps left %q beside the results", got)
		}
	}
	if got := gitIn(t, filepath.Join(top, "main"), "worktree", "list"); strings.Count(got, "\n") != 1 {
		t.Errorf("the repository has the worktrees\n%s", got)
	}
}

// TestAVariableThatTheProgramDidNotGive is named before a step starts, in the words of the
// member's program. One that is set to nothing is given.
func TestAVariableThatTheProgramDidNotGive(t *testing.T) {
	for _, tt := range []struct {
		runtime string
		lacks   []string
		want    string
	}{
		{"claude", []string{"STRIPE_TEST_KEY="}, "Set STRIPE_TEST_KEY in your shell and start Claude Code again: the checks need it."},
		{"codex", []string{"STRIPE_TEST_KEY="}, "Add STRIPE_TEST_KEY to env_vars of qory in Codex's config and start Codex again: the checks need it."},
		{"claude", []string{"STRIPE_TEST_KEY=", "MAIL_TEST_KEY="}, "Set STRIPE_TEST_KEY, MAIL_TEST_KEY in your shell and start Claude Code again: the checks need them."},
	} {
		s, top, _ := newMemberSteps(t, memberManifest(`echo ran >"$TOP/ran"`))
		s.runtime = tt.runtime
		s.env = slices.DeleteFunc(s.env, func(kv string) bool {
			return slices.ContainsFunc(tt.lacks, func(name string) bool { return strings.HasPrefix(kv, name) })
		})
		if _, err := s.runBefore(t.Context()); err == nil || err.Error() != tt.want {
			t.Errorf("%v, want %q", err, tt.want)
		}
		if _, err := os.Stat(filepath.Join(top, "ran")); err == nil {
			t.Error("a step ran")
		}
		if left := names(t, string(s.run)); len(left) != 0 {
			t.Errorf("the run's folder has %q", left)
		}
	}
}

// TestACheckoutWithoutTheHistoryOfTheChecks: qory asks the member to fetch the commit that
// the checks were locked at, and does not reach the forge.
func TestACheckoutWithoutTheHistoryOfTheChecks(t *testing.T) {
	base := strings.Repeat("c", 40)
	s, _, _ := newMemberSteps(t, `{"steps": [{"id": "a", "command": "true", "result_file": "out/a.json", "minutes": 5, "read_only": []}], `+
		`"put_back": {"base": [{"commit": "`+base+`"}], "folders": [{"path": "tests"}], "keep": [], "steps": ["a"]}}`)
	want := "Fetch the whole history of acme/shop, then start the checks again: commit cccccccccccc is not in it."
	if _, err := s.runBefore(t.Context()); err == nil || err.Error() != want {
		t.Errorf("%v, want %q", err, want)
	}
}

// TestTheLogOfALongStepHasAllOfIt: the last line of the step's log says so, and a job's log
// has only a part.
func TestTheLogOfALongStepHasAllOfIt(t *testing.T) {
	s, _, _ := newMemberSteps(t, memberManifest(`head -c 3000000 /dev/zero | tr '\0' x; echo; echo end`))
	job := hostrun.NewLog(&bytes.Buffer{})
	s.log = job
	res, err := s.runBefore(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := readFile(t, res.folder, "first/a/log"); !strings.HasSuffix(got, "x\n"+textStepLogCut+"\n") {
		t.Errorf("the log of the step ends with %q", got[max(0, len(got)-200):])
	}
	b, err := os.ReadFile(res.log)
	if err != nil || strings.Count(string(b), "x") < 3000000 || !strings.HasSuffix(string(b), "x\nend\n") {
		t.Errorf("%v, %d bytes in the run's log", err, len(b))
	}
}

// TestTheLogOfTheStepsHasALimit: its last line says so.
func TestTheLogOfTheStepsHasALimit(t *testing.T) {
	most := maxStepsLog
	t.Cleanup(func() { maxStepsLog = most })
	maxStepsLog = 100
	s, _, _ := newMemberSteps(t, memberManifest(`head -c 3000 /dev/zero | tr '\0' x`))
	s.paths = nil
	res, err := s.runBefore(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	start := "[qory] step first/a\n"
	want := start + strings.Repeat("x", 100-len(start)) + "\n" + textStepsLogCut + "\n"
	if b, err := os.ReadFile(res.log); err != nil || string(b) != want {
		t.Errorf("%v, the log is %q, want %q", err, b, want)
	}
}

// TestTheKeysOfTheMemberAreInNoRecord: a step prints a key of a copied file.
func TestTheKeysOfTheMemberAreInNoRecord(t *testing.T) {
	s, top, log := newMemberSteps(t, memberManifest(`cat .env; exit 1`))
	writeIn(t, filepath.Join(top, "main"), ".env", "MAIL_API_KEY=plain-words-of-steps\n")
	res, err := s.runBefore(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	files := tree(t, filepath.Dir(res.folder))
	files["log"] = log.String()
	for name, text := range files {
		if strings.Contains(text, "plain-words") {
			t.Errorf("%s has the key: %s", name, text)
		}
	}
	if got, _ := readFile(t, res.folder, "first/a/log"); got != "MAIL_API_KEY=***\n" {
		t.Errorf("the step wrote %q", got)
	}
}

// TestAnAppThatEndsFailsItsPass: another server takes the port while the app starts, and the
// app ends when it finds that. The step that had passed against the other server is stopped
// with the others, and start.log has the app's error.
func TestAnAppThatEndsFailsItsPass(t *testing.T) {
	port := freePort(t)
	s, top, _ := newMemberSteps(t, fmt.Sprintf(`{"start": {"command": "sleep 2; exec \"$SELF\" -test.run='^TestAppHelper$' -- app %d", "port": %d, "minutes": 1}, "steps": [`+
		`{"id": "ac-1-1", "command": "curl -sS -f \"${QORY_APP_ADDRESS}\" && echo ran >>\"$TOP/ran\"", "result_file": "r", "minutes": 1, "read_only": []},`+
		`{"id": "ac-2-1", "command": "sleep 4; echo ran >>\"$TOP/ran\"", "result_file": "r", "minutes": 1, "read_only": []}]}`, port, port))
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	s.env = append(s.env, "SELF="+self)
	other := &http.Server{Addr: "127.0.0.1:" + strconv.Itoa(port), Handler: http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})}
	defer other.Close()
	time.AfterFunc(time.Second, func() { _ = other.ListenAndServe() })
	res, err := s.runBefore(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(top, "ran")); string(b) != "ran\nran\n" {
		t.Errorf("the steps that succeeded wrote %q, want both", b)
	}
	want := "Fix the app: it exited with 1 during the checks."
	for _, id := range []string{"ac-1-1", "ac-2-1"} {
		if rec, raw := record(t, res.folder, passFirst, id); rec.State != "stopped" || rec.Stop == nil || *rec.Stop != want {
			t.Errorf("%s: result.json %s, want stopped with %q", id, raw, want)
		}
	}
	if len(res.notMet) != 2 {
		t.Errorf("not met: %q, want both criteria", res.notMet)
	}
	if got := startJSON(t, res.folder, passFirst); !strings.Contains(got, `"result":"started"`) || !strings.Contains(got, `"ended":{"cause":"`+want+`","exit":1`) {
		t.Errorf("start.json %s", got)
	}
	if got, _ := readFile(t, res.folder, "first/start.log"); !strings.Contains(got, "address already in use") {
		t.Errorf("start.log %q, want the app's error", got)
	}
	err = filepath.WalkDir(res.folder, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if info, err := d.Info(); err != nil || info.Mode().Perm()&0o222 != 0 {
			t.Errorf("%s has mode %v, %v, want read-only", p, info.Mode(), err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// TestTheClonesOnAVolumeThatIsNotThere: after a restart of a Mac the disk image with the
// clones of a killed server is not attached. The link stays until the next steps attach it.
func TestTheClonesOnAVolumeThatIsNotThere(t *testing.T) {
	s, top, _ := newMemberSteps(t, memberManifest("true"))
	volume, away := filepath.Join(top, "volume"), filepath.Join(top, "away")
	left := filepath.Join(volume, "runs", "run-1")
	writeIn(t, left, "first-a/page", "page")
	under := s.run.Path(memberStepsDir)
	writeIn(t, under, stepSourcesDir+"/0/HEAD", "head")
	if err := os.Symlink(left, filepath.Join(under, clonesLink+"run-1")); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(volume, away); err != nil {
		t.Fatal(err)
	}
	if err := removeMemberSteps(s.run); err != nil {
		t.Fatal(err)
	}
	if got := names(t, under); !slices.Equal(got, []string{clonesLink + "run-1"}) {
		t.Fatalf("the folder of the steps has %q, want the link", got)
	}

	attach := stepClonesDirOf
	t.Cleanup(func() { stepClonesDirOf = attach })
	stepClonesDirOf = func(context.Context, string, stepClones) (string, func() error) {
		clones := filepath.Join(volume, "runs", "run-2")
		if err := errors.Join(os.Rename(away, volume), os.Mkdir(clones, 0o700)); err != nil {
			t.Error(err)
		}
		return clones, func() error { return os.RemoveAll(clones) }
	}
	if _, err := s.runBefore(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got := names(t, filepath.Join(volume, "runs")); len(got) != 0 {
		t.Errorf("the volume has %q", got)
	}
	if err := removeMemberSteps(s.run); err != nil {
		t.Fatal(err)
	}
	if got := names(t, string(s.run)); len(got) != 0 {
		t.Errorf("the run's folder has %q", got)
	}
}
