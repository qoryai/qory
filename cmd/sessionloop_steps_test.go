package cmd_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/qoryai/forager/event"
	"github.com/qoryai/forager/session"
	"github.com/qoryai/forager/wall"

	"github.com/qoryai/qory/cmd"
	"github.com/qoryai/qory/internal/compose"
	"github.com/qoryai/qory/internal/hookrun"
	"github.com/qoryai/qory/internal/runtemp"
	"github.com/qoryai/qory/internal/stepclone"
)

// stepsBefore is the before_session of the workflow hello in a run of [newStepsRepo]: the
// step manifest in check-lock, pinned by criteria.version to check-criteria, pushed by
// write-checks.
const stepsBefore = "    before_session: {artifact: check-lock, member: step_manifest, " +
	"pinned_by: {artifact: check-criteria, member: criteria.version}, pushed_by: write-checks}"

// stepsLock is a document of check-lock for the criteria version criteria with the one
// step id, whose result file is out/<id>.json.
func stepsLock(criteria int, id string) string {
	return fmt.Sprintf(`{"criteria": {"version": %d}, "step_manifest": {"steps": [{"id": %q, "command": "sh run.sh", `+
		`"result_file": "out/%s.json", "minutes": 5, "read_only": []}]}}`, criteria, id, id)
}

// lockOf is a version of check-lock: its document, and the workflow of the run that wrote
// it, "" for a run with no workflow and "person" for a person.
type lockOf struct{ doc, writer string }

// seen is what the session of a [stepsRepo] saw as it joined.
type seen struct {
	spec    session.SessionSpec
	results string
	// source and record are source.json and result.json of the step check, result its
	// result file, and mode the mode of the results folder.
	source, record, result string
	mode                   fs.FileMode
	// inCheckout is whether the session's checkout has the step's result file, and store
	// the entries of its artifact folder.
	inCheckout bool
	store      []string
	// inputs is the read-only mount of the session that has inputs.json.
	inputs string
}

// stepsRepo is a write run of the workflow hello, which declares [stepsBefore], with the
// run API of a work item whose check-criteria has the approved version 3, and the newer
// version newer when it is above 3, which no gate approved, and whose check-lock has the
// versions locks. Each version of check-criteria has the file check-criteria.json:
// approvedDoc for version 3 when it is set, and [criteriaDoc] otherwise.
type stepsRepo struct {
	*pushRepo
	mu          sync.Mutex
	locks       []lockOf
	newer       int
	approvedDoc string
	// draft makes version 3 of check-criteria one that no gate approved.
	draft bool
	// specs are the specs of each step, setups each setup spec, and session what the agent's
	// session saw.
	specs   []session.StepSpec
	setups  []session.SetupSpec
	session *seen
	// step, when set, runs in each step's clone, as the step's command would.
	step func(dir string)
}

// newStepsRepo is a [stepsRepo] with the repository files extra.
func newStepsRepo(t *testing.T, extra map[string]string, locks ...lockOf) *stepsRepo {
	t.Helper()
	return stepsOn(t, newPushRepoWith(t, "write\n"+helloPlan+stepsBefore, extra), locks...)
}

// stepsOn gives p the run API of a [stepsRepo] with the versions locks, after the index,
// the other requests and the session's mounts that p serves and sees already.
func stepsOn(t *testing.T, p *pushRepo, locks ...lockOf) *stepsRepo {
	t.Helper()
	t.Cleanup(cmd.SetPlainStepClones())
	s := &stepsRepo{pushRepo: p, locks: locks}
	served, other, mountsOf := p.api.index, p.api.other, p.mountsOf
	p.api.index = func(n int, w http.ResponseWriter) bool {
		rec := httptest.NewRecorder()
		if served == nil || !served(n, rec) {
			p.api.writeIndex(rec)
		}
		var index map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &index); err != nil {
			t.Error(err)
			return false
		}
		index["artifacts"] = append(index["artifacts"].([]any), s.artifacts()...)
		json.NewEncoder(w).Encode(index)
		return true
	}
	p.api.other = func(w http.ResponseWriter, r *http.Request) bool {
		var n int
		if _, err := fmt.Sscanf(r.URL.Path, "/v1/runs/r/artifacts/cr_%d/files/check-criteria.json", &n); err == nil && (n == 3 || n == s.newer) {
			w.Write([]byte(s.criteriaOf(n)))
			return true
		}
		if _, err := fmt.Sscanf(r.URL.Path, "/v1/runs/r/artifacts/lk_%d/files/check-lock.json", &n); err != nil || n < 1 || n > len(s.locks) {
			return other != nil && other(w, r)
		}
		w.Write([]byte(s.locks[n-1].doc))
		return true
	}
	p.onSetup = func(spec session.SetupSpec) {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.setups = append(s.setups, spec)
	}
	p.mountsOf = func(spec session.SessionSpec) {
		s.session = see(spec)
		if mountsOf != nil {
			mountsOf(spec)
		}
	}
	p.runStep = func(_ context.Context, spec session.StepSpec) (*session.StepResult, error) {
		s.mu.Lock()
		s.specs = append(s.specs, spec)
		s.mu.Unlock()
		if s.step != nil {
			s.step(spec.Dir)
		}
		return &session.StepResult{Step: 1, ExitCode: 0, Output: []byte("checked\n")}, nil
	}
	return s
}

// see reads what the session of spec sees: the results at qory.step_results of its
// inputs.json, and its checkout. The results go when the run ends, so they are read here.
func see(spec session.SessionSpec) *seen {
	v := &seen{spec: spec}
	v.results, _ = inputsOf(spec)["step_results"].(string)
	for _, m := range spec.Mounts {
		if _, err := os.Lstat(filepath.Join(m.Path, "inputs.json")); err == nil && m.ReadOnly {
			v.inputs = m.Path
		}
	}
	read := func(rel string) string {
		data, _ := os.ReadFile(filepath.Join(v.results, filepath.FromSlash(rel)))
		return string(data)
	}
	if v.results != "" {
		v.source, v.record, v.result = read("source.json"), read("first/check/result.json"), read("first/check/result")
		if info, err := os.Lstat(v.results); err == nil {
			v.mode = info.Mode()
		}
	}
	_, err := os.Lstat(filepath.Join(spec.Dir, "out", "check.json"))
	v.inCheckout = err == nil
	entries, _ := os.ReadDir(filepath.Join(spec.Dir, ".qory", "artifacts"))
	for _, e := range entries {
		v.store = append(v.store, e.Name())
	}
	return v
}

// artifacts are the artifacts that s adds to the index: check-criteria with the approved
// version 3, and check-lock with s.locks.
func (s *stepsRepo) artifacts() []any {
	file := func(n int) []any {
		doc := s.criteriaOf(n)
		sum := sha256.Sum256([]byte(doc))
		return []any{map[string]any{"filename": "check-criteria.json", "content_type": "application/json", "size": len(doc), "sha256": hex.EncodeToString(sum[:])}}
	}
	criteria := map[string]any{"type": "check-criteria", "name": "main", "approved_version": "cr_3", "newest_version": 3,
		"versions": []any{map[string]any{"id": "cr_3", "number": 3, "stage_id": "st_x", "at": "2026-11-02T08:00:00Z",
			"writer": map[string]any{"kind": "run", "run_id": "r-criteria"}, "files": file(3), "approvals": []any{}}}}
	if s.draft {
		criteria["approved_version"] = nil
	}
	if s.newer > 3 {
		criteria["newest_version"] = s.newer
		criteria["versions"] = append(criteria["versions"].([]any), map[string]any{"id": fmt.Sprintf("cr_%d", s.newer), "number": s.newer,
			"stage_id": "st_x", "at": "2026-11-02T09:00:00Z", "writer": map[string]any{"kind": "run", "run_id": "r-criteria-newer"},
			"files": file(s.newer), "approvals": []any{}})
	}
	if len(s.locks) == 0 {
		return []any{criteria}
	}
	var versions []any
	for i, lock := range s.locks {
		sum := sha256.Sum256([]byte(lock.doc))
		writer := map[string]any{"kind": "run", "run_id": fmt.Sprintf("r-lock-%d", i+1)}
		switch lock.writer {
		case "person":
			writer = map[string]any{"kind": "person", "name": "Ada"}
		case "":
		default:
			writer["workflow"] = lock.writer
		}
		versions = append(versions, map[string]any{"id": fmt.Sprintf("lk_%d", i+1), "number": i + 1, "stage_id": "st_x",
			"at": "2026-11-02T08:30:00Z", "writer": writer, "approvals": []any{},
			"files": []any{map[string]any{"filename": "check-lock.json", "content_type": "application/json", "size": len(lock.doc), "sha256": hex.EncodeToString(sum[:])}}})
	}
	lock := map[string]any{"type": "check-lock", "name": "main", "newest_version": len(s.locks), "versions": versions}
	return []any{criteria, lock}
}

// criteriaDoc is the document of check-criteria with the one criterion ac-1, which tests
// check.
const criteriaDoc = `{"summary":"The price page shows the new price.","criteria":[{"id":"ac-1","text":"The page shows 12.50.","check":"Tests"}]}`

// criteriaOf is the document of version n of check-criteria.
func (s *stepsRepo) criteriaOf(n int) string {
	if n == 3 && s.approvedDoc != "" {
		return s.approvedDoc
	}
	return criteriaDoc
}

// stepsOrder is calls up to the first removal of the setup container, with only the setup,
// the steps and that removal. The push step removes the setup container again after the
// session, which Forager takes as done.
func stepsOrder(calls []string) []string {
	if i := slices.Index(calls, "remove setup"); i >= 0 {
		calls = calls[:i+1]
	}
	return slices.DeleteFunc(slices.Clone(calls), func(c string) bool {
		return c != "setup" && !strings.HasPrefix(c, "run step ") && c != "remove setup"
	})
}

// TestTheStepsRunBeforeTheSessionThatReadsTheirResults is a write run of a workflow with steps
// before its session: the setup starts unprivileged, the step runs beside it, the setup goes
// after the step and before the join, and the session gets the results read-only, with
// source.json and the step's result.json and result file, at the path that inputs.json has
// in qory.step_results. The step's result file is in the results and not in the session's
// checkout: a check's result comes from the step results alone. Of three versions of the
// lock, the newest that write-checks pushed for criteria 3 runs, not the earlier one of
// write-checks that it replaces or a newer one of another workflow. The results go when
// the run ends.
func TestTheStepsRunBeforeTheSessionThatReadsTheirResults(t *testing.T) {
	s := newStepsRepo(t, nil, lockOf{stepsLock(3, "earlier"), "write-checks"},
		lockOf{stepsLock(3, "check"), "write-checks"}, lockOf{stepsLock(3, "other"), "implement-changes"})
	s.step = func(dir string) { writeFile(t, filepath.Join(dir, "out", "check.json"), `{"passed":true}`) }
	r := s.run(t, nil, nil)
	if r.err != nil {
		t.Fatalf("%v\n%s", r.err, r.out)
	}
	if want := []string{"setup", "run step first/check", "remove setup"}; !slices.Equal(stepsOrder(r.calls), want) {
		t.Errorf("calls %q, want %q", stepsOrder(r.calls), want)
	}
	if len(s.setups) != 1 || !s.setups[0].Unprivileged {
		t.Errorf("setups %+v, want one with Unprivileged", s.setups)
	}
	v := s.session
	if v == nil || v.results == "" || filepath.Base(v.results) != "step-results-1" {
		t.Fatalf("the session saw %+v\n%s", v, r.out)
	}
	mounts := 0
	for _, m := range v.spec.Mounts {
		if m.Path == v.results {
			mounts++
			if !m.ReadOnly || m.Target != "" {
				t.Errorf("the results are mounted %+v", m)
			}
		}
	}
	if mounts != 1 || v.mode.Perm() != 0o555 {
		t.Errorf("the session mounts the results %d times, mode %v", mounts, v.mode)
	}
	if v.result != `{"passed":true}` || !strings.Contains(v.record, `"id":"check"`) || !strings.Contains(v.record, `"exit":0`) {
		t.Errorf("result %q, result.json %s", v.result, v.record)
	}
	if !strings.Contains(v.source, `"version":2`) || !strings.Contains(v.source, `"artifact":"check-lock"`) {
		t.Errorf("source.json %s, want version 2 of check-lock", v.source)
	}
	if v.inCheckout {
		t.Error("the step's result file is in the session's checkout")
	}
	if _, err := os.Lstat(v.results); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the results stayed after the run: %v", err)
	}
}

// TestTheSetupGoesBeforeTheAppOfAManifestWithStart: with the manifest's start, the setup
// container goes before the app's start, and so before the first step, which reaches the
// app at its address; the app container goes before the session joins.
func TestTheSetupGoesBeforeTheAppOfAManifestWithStart(t *testing.T) {
	lock := `{"criteria": {"version": 3}, "step_manifest": {"steps": [{"id": "check", "command": "sh run.sh", ` +
		`"result_file": "out/check.json", "minutes": 5, "read_only": []}], "start": {"command": "sh start.sh", "port": 8080, "minutes": 5}}}`
	s := newStepsRepo(t, nil, lockOf{lock, "write-checks"})
	s.startApp = func(context.Context, session.AppSpec) (*session.AppResult, error) {
		return &session.AppResult{Address: "qory-app:8080"}, nil
	}
	r := s.run(t, nil, nil)
	if r.err != nil {
		t.Fatalf("%v\n%s", r.err, r.out)
	}
	var calls []string
	for _, c := range r.calls {
		if c == "setup" || c == "remove setup" || c == "remove app" || strings.HasPrefix(c, "run step ") || strings.HasPrefix(c, "start app ") {
			calls = append(calls, c)
		}
	}
	if want := []string{"setup", "remove setup", "start app start/first", "run step first/check", "remove app"}; !slices.Equal(calls[:min(len(calls), 5)], want) {
		t.Errorf("calls %q, want %q first", calls, want)
	}
	if len(s.specs) != 1 || !slices.Contains(s.specs[0].Command, "http://qory-app:8080/") {
		t.Errorf("the steps %+v, want one with the app's address", s.specs)
	}
	if s.session == nil {
		t.Errorf("the session did not join\n%s", r.out)
	}
}

// TestNothingBeforeTheSessionWritesWhatItReads is what the session relies on: a step and a
// setup command cannot write the step results, source.json among them, the session's
// $QORY_HARNESS_HOME or inputs.json, or its artifact folder. Each step container binds its
// clone alone, beside the results and outside the checkout, the harness home and the
// inputs folder. The setup container binds the checkout: the results lie outside it, and
// the artifact folder, which the setup wrote, is empty by the join.
//
// shortcut: no workflow hook runs here. The hooks at session 1's start bind the checkout and
// run before the setup, so before the steps and the emptying of the artifact folder; a test
// with a hook would show it.
func TestNothingBeforeTheSessionWritesWhatItReads(t *testing.T) {
	s := newStepsRepo(t, nil, lockOf{stepsLock(3, "check"), "write-checks"})
	s.setup = func(dir string) {
		writeFile(t, filepath.Join(dir, ".qory", "artifacts", "left", "by-setup.json"), "{}")
	}
	r := s.run(t, nil, nil)
	if r.err != nil {
		t.Fatalf("%v\n%s", r.err, r.out)
	}
	v := s.session
	if v == nil || v.results == "" || len(s.specs) != 1 || len(s.setups) != 1 {
		t.Fatalf("session %+v, steps %d, setups %d\n%s", v, len(s.specs), len(s.setups), r.out)
	}
	if len(v.store) != 0 {
		t.Errorf("the session's artifact folder has %q", v.store)
	}
	inputs := v.inputs
	under := filepath.Dir(v.results)
	if inputs == "" || filepath.Dir(inputs) != under {
		t.Fatalf("the inputs folder is %q, want one beside the results", inputs)
	}
	reads := map[string]string{"the step results": v.results, "the harness home": v.spec.HarnessHome,
		"the inputs folder": inputs, "the artifact folder": filepath.Join(v.spec.Dir, ".qory", "artifacts")}
	step := s.specs[0]
	places := []string{step.Dir}
	for _, m := range step.Mounts {
		places = append(places, m.Path)
	}
	for _, p := range places {
		if !within(filepath.Join(under, "step-clones"), p) {
			t.Errorf("the step binds %s, outside its clones folder", p)
		}
		for what, read := range reads {
			if within(read, p) || within(p, read) {
				t.Errorf("the step binds %s, which reaches %s %s", p, what, read)
			}
		}
	}
	setup := s.setups[0].Dir
	for what, read := range map[string]string{"the step results": v.results, "the harness home": v.spec.HarnessHome, "the inputs folder": inputs} {
		if within(setup, read) || within(read, setup) {
			t.Errorf("the setup and the hooks write %s, which reaches %s %s", setup, what, read)
		}
	}
	if setup != v.spec.Dir {
		t.Errorf("the setup ran in %s, the session in %s", setup, v.spec.Dir)
	}
}

// within reports whether path is dir or lies under it, by its clean, absolute name.
func within(dir, path string) bool {
	rel, err := filepath.Rel(dir, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// TestNoLockOfTheWorkflowStopsTheRunBeforeTheSetup is a run whose versions of check-lock for
// the approved criteria come from another workflow, a run with no workflow and a person: it
// stops before the setup, with the line that starts with its fix, and runs no step.
func TestNoLockOfTheWorkflowStopsTheRunBeforeTheSetup(t *testing.T) {
	s := newStepsRepo(t, nil, lockOf{stepsLock(3, "a"), "implement-changes"}, lockOf{stepsLock(3, "b"), ""},
		lockOf{stepsLock(3, "c"), "person"}, lockOf{stepsLock(2, "d"), "write-checks"})
	r := s.run(t, nil, nil)
	want := "qory run: Run the workflow write-checks so that it pushes check-lock for version 3 of check-criteria, then take the work item in again.\n" +
		"  The workflow hello runs the steps of that version before its session, and the work item has no such version; the code is used"
	if !strings.Contains(r.out, want) {
		t.Errorf("the output lacks\n%s\n%s", want, r.out)
	}
	if order := stepsOrder(r.calls); len(order) != 0 {
		t.Errorf("calls %q, want none of the setup, the steps or the join", order)
	}
	r.wantsClose(t, "failed", 1)
}

// TestARunCutShortDuringAStepEndsBeforeTheSession is a run that gets SIGTERM while its step
// runs: the step ends with the run, the run closes cancelled, which removes its step
// containers with it, qory makes no separate removal of the setup, the session does not join, and
// the step's clone is gone.
func TestARunCutShortDuringAStepEndsBeforeTheSession(t *testing.T) {
	s := newStepsRepo(t, nil, lockOf{stepsLock(3, "check"), "write-checks"})
	var clone string
	s.runStep = func(ctx context.Context, spec session.StepSpec) (*session.StepResult, error) {
		clone = spec.Dir
		term(t)
		<-ctx.Done()
		return nil, ctx.Err()
	}
	r := s.run(t, nil, nil)
	if clone == "" {
		t.Fatalf("no step ran\n%s", r.out)
	}
	if s.session != nil {
		t.Error("the session joined")
	}
	if want := []string{"setup", "run step first/check"}; !slices.Equal(stepsOrder(r.calls), want) {
		t.Errorf("calls %q, want %q", stepsOrder(r.calls), want)
	}
	if len(r.closes) != 1 || r.closes[0].State != event.StateCancelled || r.closes[0].Reason != event.ReasonInterrupted {
		t.Errorf("the run closed with %+v, want cancelled on the signal\n%s", r.closes, r.out)
	}
	if _, err := os.Lstat(filepath.Dir(clone)); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the step's clones stayed after the run: %v", err)
	}
}

// TestAStepWhoseCloneStopsGivesTheSessionItsLine is a step whose clone stepclone cannot make:
// the step does not run, the person sees its line after "qory run:", and the session starts
// with a result.json of the step that is stopped with that line.
func TestAStepWhoseCloneStopsGivesTheSessionItsLine(t *testing.T) {
	s := newStepsRepo(t, nil, lockOf{stepsLock(3, "check"), "write-checks"})
	t.Cleanup(cmd.SetStepCloneStop("Run on Linux, then run again."))
	r := s.run(t, nil, nil)
	if r.err != nil {
		t.Fatalf("%v\n%s", r.err, r.out)
	}
	wants(t, r.out, "qory run: Run on Linux, then run again.\n  Step first/check stopped, and its result has this line. "+
		"The session starts with the results of every step.\n")
	if len(s.specs) != 0 {
		t.Errorf("%d steps ran, want none", len(s.specs))
	}
	v := s.session
	if v == nil || !strings.Contains(v.record, `"state":"stopped"`) || !strings.Contains(v.record, `"stop":"Run on Linux, then run again."`) {
		t.Errorf("the session saw %+v\n%s", v, r.out)
	}
}

// TestTheStepClonesGoInTheFolderForTheirVolume is a run whose step clones go in another
// folder, as on a Mac whose disk ignores letter case they go on a disk image: qory asks for
// the folder once, with the setup's deadline, for the default folder step-clones; the step
// runs in its clone in the folder, whose name has a space as an image's mount point can; and
// the folder's removal runs once, after the step, as the run ends.
func TestTheStepClonesGoInTheFolderForTheirVolume(t *testing.T) {
	s := newStepsRepo(t, nil, lockOf{stepsLock(3, "check"), "write-checks"})
	folder := filepath.Join(t.TempDir(), "qory-steps-501 1", "runs", "run-1")
	if err := os.MkdirAll(folder, 0o700); err != nil {
		t.Fatal(err)
	}
	removed, stepsThen := 0, -1
	calls, restore := cmd.SetStepClonesDir(folder, func() error {
		removed++
		stepsThen = len(s.specs)
		return nil
	})
	t.Cleanup(restore)
	r := s.run(t, nil, nil)
	if r.err != nil || s.session == nil {
		t.Fatalf("%v, the session joined: %v\n%s", r.err, s.session != nil, r.out)
	}
	if len(*calls) != 1 || !(*calls)[0].Deadline || filepath.Base((*calls)[0].Dir) != "step-clones" {
		t.Errorf("calls %+v, want one for step-clones with a deadline", *calls)
	}
	real, err := filepath.EvalSymlinks(folder)
	if err != nil {
		t.Fatal(err)
	}
	if len(s.specs) != 1 || filepath.Dir(s.specs[0].Dir) != real {
		t.Errorf("the steps ran in %+v, want one clone in %q", s.specs, real)
	}
	if removed != 1 || stepsThen != 1 {
		t.Errorf("the folder was removed %d times, after %d steps, want once after 1", removed, stepsThen)
	}
}

// TestTheStepClonesGoOnTheDiskOfTheCacheFolder is a run with a step whose TMPDIR is a new
// folder, as on a system whose temporary folder is in memory: the step runs in its clone
// in a qory-inputs- folder of [runtemp.Dir], not in TMPDIR, and the run removes the
// qory-inputs- folder as it ends.
func TestTheStepClonesGoOnTheDiskOfTheCacheFolder(t *testing.T) {
	s := newStepsRepo(t, nil, lockOf{stepsLock(3, "check"), "write-checks"})
	t.Setenv("TMPDIR", t.TempDir())
	r := s.run(t, nil, nil)
	if r.err != nil || s.session == nil {
		t.Fatalf("%v, the session joined: %v\n%s", r.err, s.session != nil, r.out)
	}
	dir, err := runtemp.Dir()
	if err != nil {
		t.Fatal(err)
	}
	if dir, err = filepath.EvalSymlinks(dir); err != nil {
		t.Fatal(err)
	}
	if len(s.specs) != 1 {
		t.Fatalf("%d steps ran, want 1\n%s", len(s.specs), r.out)
	}
	clones := filepath.Dir(s.specs[0].Dir)
	if top := filepath.Dir(clones); filepath.Base(clones) != "step-clones" || filepath.Dir(top) != dir ||
		!strings.HasPrefix(filepath.Base(top), "qory-inputs-") {
		t.Errorf("the step ran in %s, want a clone in %s/qory-inputs-*/step-clones", s.specs[0].Dir, dir)
	}
	if left := runTempFolders(t, "qory-inputs-*"); len(left) != 0 {
		t.Errorf("the run left %q", left)
	}
}

// TestARunRemovesTheOldFoldersOfKilledRuns is a run that starts with three folders in
// [runtemp.Dir]: a qory-inputs- folder older than [runtemp.MaxAge], which a killed run left,
// goes; a fresh qory-merge- folder and an old folder of another name stay.
func TestARunRemovesTheOldFoldersOfKilledRuns(t *testing.T) {
	p := newPushRepo(t, "write")
	dir, err := runtemp.Dir()
	if err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-runtemp.MaxAge - time.Hour)
	folders := map[string]bool{"qory-inputs-1": false, "qory-merge-2": true, "other-3": true}
	for name := range folders {
		path := filepath.Join(dir, name, "in")
		if err := os.MkdirAll(path, 0o700); err != nil {
			t.Fatal(err)
		}
		if name != "qory-merge-2" {
			for _, p := range []string{path, filepath.Dir(path)} {
				if err := os.Chtimes(p, old, old); err != nil {
					t.Fatal(err)
				}
			}
		}
	}
	r := p.run(t, nil, nil)
	if r.err != nil {
		t.Fatalf("%v\n%s", r.err, r.out)
	}
	for name, want := range folders {
		if _, err := os.Stat(filepath.Join(dir, name)); (err == nil) != want {
			t.Errorf("%s is there: %v, want %v", name, err == nil, want)
		}
	}
}

// TestARunWhoseSetupFailsRemovesTheStepFolder is a run whose setup fails after qory chose the
// folder of the step clones: no step runs, the session does not join, and the folder's
// removal runs once, after the run's close.
func TestARunWhoseSetupFailsRemovesTheStepFolder(t *testing.T) {
	s := newStepsRepo(t, nil, lockOf{stepsLock(3, "check"), "write-checks"})
	s.setupErr = errors.New("setup failed")
	closed, removed, afterClose := false, 0, false
	s.onClose = func(session.Outcome) { closed = true }
	calls, restore := cmd.SetStepClonesDir(t.TempDir(), func() error {
		removed++
		afterClose = closed
		return nil
	})
	t.Cleanup(restore)
	r := s.run(t, nil, nil)
	if s.session != nil || len(s.specs) != 0 || len(r.closes) != 1 {
		t.Errorf("the session joined: %v, %d steps ran, closes %+v, want none, none, one\n%s", s.session != nil, len(s.specs), r.closes, r.out)
	}
	if len(*calls) != 1 || removed != 1 || !afterClose {
		t.Errorf("%d calls, the folder removed %d times, after the close: %v, want one, once, true\n%s", len(*calls), removed, afterClose, r.out)
	}
}

// TestARunWhoseRunAPIFailsStopsBeforeTheSetup is a run of a workflow with steps before its
// session whose run API cannot be reached: it stops before the setup with the line that
// starts with its fix, so nothing empties the artifact folder, and no step or session runs.
func TestARunWhoseRunAPIFailsStopsBeforeTheSetup(t *testing.T) {
	s := newStepsRepo(t, nil, lockOf{stepsLock(3, "check"), "write-checks"})
	s.runAPIErr = func() error { return errors.New("the run API is not there") }
	r := s.run(t, nil, nil)
	wants(t, r.out, "qory run: Run this workflow from a Qory Apiary that serves the work item's artifacts, then take the work item in again.\n"+
		"  The workflow hello runs the steps of a version of check-lock before its session, and this run cannot read the work item's artifacts; the code is used\n")
	if order := stepsOrder(r.calls); len(order) != 0 {
		t.Errorf("calls %q, want none of the setup, the steps or the join", order)
	}
	if s.session != nil || len(s.specs) != 0 {
		t.Errorf("the session joined or a step ran\n%s", r.out)
	}
	r.wantsClose(t, event.StateFailed, 1)
}

// TestTheStepsReadTheCommitThatTheSetupCannotChange is a run whose setup takes the objects
// folder out of the checkout's .git, and whose step puts it back: the step still runs, and
// its clone has the file of the commit under work, because qory copied the commit before the
// setup. A copy made after the setup would find no objects folder, and no step would run.
func TestTheStepsReadTheCommitThatTheSetupCannotChange(t *testing.T) {
	s := newStepsRepo(t, nil, lockOf{stepsLock(3, "check"), "write-checks"})
	checkoutGit := ""
	s.setup = func(dir string) {
		checkoutGit = filepath.Join(dir, ".git")
		if err := os.Rename(filepath.Join(checkoutGit, "objects"), filepath.Join(checkoutGit, "objects.gone")); err != nil {
			t.Error(err)
		}
	}
	readme := ""
	s.step = func(dir string) {
		data, err := os.ReadFile(filepath.Join(dir, "README.md"))
		if err != nil {
			t.Error(err)
		}
		readme = string(data)
		if err := os.Rename(filepath.Join(checkoutGit, "objects.gone"), filepath.Join(checkoutGit, "objects")); err != nil {
			t.Error(err)
		}
	}
	r := s.run(t, nil, nil)
	if len(s.specs) != 1 {
		t.Fatalf("%d steps ran, want 1\n%s", len(s.specs), r.out)
	}
	if readme != "acme/site\n" {
		t.Errorf("the step's clone has README.md %q, want the commit's %q", readme, "acme/site\n")
	}
}

// TestAFileThatTheSetupLeavesInAnIgnoredFolderDoesNotReachAStep is a run whose setup
// writes a file into a folder of the checkout that .gitignore lists, and whose step writes
// that file as its result when its clone has it: the clone, which stepclone makes as in
// qory run, has the commit's files and not that one, so the session reads the result that
// the step wrote. On a disk that ignores letter case, as on a Mac, stepclone makes no
// clone, and the test is skipped.
func TestAFileThatTheSetupLeavesInAnIgnoredFolderDoesNotReachAStep(t *testing.T) {
	folds, err := stepclone.FoldsCase(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if folds {
		t.Skip("the temporary folder is on a disk that ignores letter case")
	}
	s := newStepsRepo(t, map[string]string{".gitignore": "cache/\n"}, lockOf{stepsLock(3, "check"), "write-checks"})
	t.Cleanup(cmd.SetStepcloneClones())
	planted := ""
	s.setup = func(dir string) {
		planted = filepath.Join(dir, "cache", "check.json")
		writeFile(t, planted, `{"passed":false}`)
	}
	s.step = func(dir string) {
		if _, err := os.Lstat(planted); err != nil {
			t.Errorf("the setup's file is not in the checkout: %v", err)
		}
		if _, err := os.Lstat(filepath.Join(dir, "README.md")); err != nil {
			t.Errorf("the step's clone has no README.md: %v", err)
		}
		result := `{"passed":true}`
		if data, err := os.ReadFile(filepath.Join(dir, "cache", "check.json")); err == nil {
			result = string(data)
		}
		writeFile(t, filepath.Join(dir, "out", "check.json"), result)
	}
	r := s.run(t, nil, nil)
	if len(s.specs) != 1 || s.session == nil {
		t.Fatalf("%d steps ran, and the session joined: %t\n%s", len(s.specs), s.session != nil, r.out)
	}
	if s.session.result != `{"passed":true}` {
		t.Errorf("the session reads the step's result %q, want %q", s.session.result, `{"passed":true}`)
	}
}

// TestAStartHookRunsBeforeTheSetupAndBindsNoStepFolder is a run whose hook is at the start of
// hello: the hook runs before the setup, and no bind of its container reaches the folders of
// the steps, the step results, the inputs folder or the harness home.
func TestAStartHookRunsBeforeTheSetupAndBindsNoStepFolder(t *testing.T) {
	s := newStepsRepo(t, map[string]string{"scripts/check.sh": "#!/bin/sh\n"}, lockOf{stepsLock(3, "check"), "write-checks"})
	start := pushHook
	start.At, start.PointAt = "before-hello", hookrun.PointStart
	t.Cleanup(cmd.SetReadHooks(func(string) ([]compose.Hook, error) { return []compose.Hook{start}, nil }))
	var binds []wall.Mount
	setupsAtHook := -1
	t.Cleanup(cmd.SetHookMounts(func(m []wall.Mount) int {
		s.mu.Lock()
		defer s.mu.Unlock()
		binds, setupsAtHook = m, len(s.setups)
		return 0
	}))
	r := s.run(t, nil, nil)
	if r.err != nil {
		t.Fatalf("%v\n%s", r.err, r.out)
	}
	v := s.session
	if v == nil || v.results == "" || v.inputs == "" || len(binds) == 0 {
		t.Fatalf("the session saw %+v, the hook bound %+v\n%s", v, binds, r.out)
	}
	if setupsAtHook != 0 {
		t.Errorf("the hook ran after %d setups, want before the setup", setupsAtHook)
	}
	under := filepath.Dir(v.results)
	places := map[string]string{
		"the git sources": filepath.Join(under, "step-sources"), "the clones": filepath.Join(under, "step-clones"),
		"the step results": v.results, "the inputs folder": v.inputs, "the harness home": v.spec.HarnessHome,
	}
	for _, m := range binds {
		for what, place := range places {
			if within(place, m.Path) || within(m.Path, place) {
				t.Errorf("the hook binds %s, which reaches %s %s", m.Path, what, place)
			}
		}
	}
}

// TestTheSessionGetsTheTimeTheStepsLeft is a run with a time limit of 15 minutes whose steps
// take 4m0.3s: the session's limit is what the steps left, in whole seconds, 10m59s.
func TestTheSessionGetsTheTimeTheStepsLeft(t *testing.T) {
	t.Cleanup(cmd.SetStepsTook(4*time.Minute + 300*time.Millisecond))
	s := newStepsRepo(t, nil, lockOf{stepsLock(3, "check"), "write-checks"})
	s.change = func(d map[string]any) { d["time_limit_minutes"] = 15 }
	r := s.run(t, nil, nil)
	if r.err != nil {
		t.Fatalf("%v\n%s", r.err, r.out)
	}
	v := s.session
	if v == nil {
		t.Fatalf("the session did not join\n%s", r.out)
	}
	if got := v.spec.Timeout; got != 10*time.Minute+59*time.Second {
		t.Errorf("the session's limit is %s, want 10m59s", got)
	}
}

// TestStepsThatUseTheLimitEndTheRun is a run with a time limit of 15 minutes whose steps take
// all 15: the run ends as a session at its time limit does, cancelled with timeout and exit
// 124, and the session does not join.
func TestStepsThatUseTheLimitEndTheRun(t *testing.T) {
	t.Cleanup(cmd.SetStepsTook(15 * time.Minute))
	s := newStepsRepo(t, nil, lockOf{stepsLock(3, "check"), "write-checks"})
	s.change = func(d map[string]any) { d["time_limit_minutes"] = 15 }
	r := s.run(t, nil, nil)
	if s.session != nil {
		t.Error("the session joined")
	}
	wants(t, r.out, "Give the run a longer time limit: its checks before the agent used all of 15 minutes.\n")
	if len(r.closes) != 1 || r.closes[0].State != event.StateCancelled || r.closes[0].Reason != event.ReasonTimeout {
		t.Errorf("the run closed with %+v\n%s", r.closes, r.out)
	}
	if got := cmd.ExitCode(r.err); got != 124 {
		t.Errorf("exit %d, want 124\n%s", got, r.out)
	}
}
