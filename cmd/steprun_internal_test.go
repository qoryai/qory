package cmd

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/qoryai/forager/session"
	"github.com/qoryai/forager/wall"
	"github.com/qoryai/integrations/contracts"

	"github.com/qoryai/qory/internal/stepclone"
	"github.com/qoryai/qory/internal/stepmanifest"
)

// commandExports is the shell text before the command of each step of a manifest with no
// inputs: QORY_STEP_OUTPUT has the step's output folder.
const commandExports = "export QORY_STEP_OUTPUT=/run/qory/output && "

// fakeClones makes each step's clone as a folder with files, as [stepclone.Clones] would
// lay it out, with the binds of the read_only places that exist.
type fakeClones struct {
	// files are the files of every clone, by their slash path in it.
	files map[string]string
	// readOnly are the slash paths in the clone that are bound read-only when they exist.
	readOnly []string
	// stop has the line of a [*stepclone.Stop] by "<pass>/<id>".
	stop map[string]string
	// made are the clone folders, in the order they were made.
	made []string
	// fail, when not nil, is called before each clone, and an error it returns is the
	// clone's.
	fail func() error
	// appSecond is second of each AppCopy, and appAvoid avoid of the last.
	appSecond []bool
	appAvoid  []string
	// m is the manifest whose steps Pass has.
	m *stepmanifest.Manifest
}

func (f *fakeClones) First(_ context.Context, id, dir string) (*stepclone.Clone, error) {
	return f.make(passFirst, id, dir)
}

func (f *fakeClones) Second(_ context.Context, id, dir string) (*stepclone.Clone, error) {
	return f.make(passSecond, id, dir)
}

// Pass makes one clone with the binds of every step of the pass but those of f.stop. A step
// gets the binds of its read_only places alone.
func (f *fakeClones) Pass(_ context.Context, dir string, second bool) (*stepclone.PassClone, error) {
	pass := passFirst
	if second {
		pass = passSecond
	}
	c, err := f.make(pass, "", dir)
	if err != nil {
		return nil, err
	}
	out := &stepclone.PassClone{Clone: c, Steps: map[string]stepclone.PassStep{}}
	for _, s := range f.m.Steps {
		if line, ok := f.stop[pass+"/"+s.ID]; ok {
			out.Steps[s.ID] = stepclone.PassStep{Stop: &stepclone.Stop{Line: line}}
			continue
		}
		one := &stepclone.Clone{Dir: dir}
		for _, b := range c.Binds {
			if slices.ContainsFunc(s.ReadOnly, func(p stepmanifest.Place) bool {
				return p.Repository == "" && b.Path == filepath.Join(dir, filepath.FromSlash(p.Path))
			}) {
				one.Binds = append(one.Binds, b)
			}
		}
		out.Steps[s.ID] = stepclone.PassStep{Clone: one}
	}
	return out, nil
}

// AppCopy makes the app copy as a clone of pass "app first" or "app second", and records
// second of each call and avoid of the last.
func (f *fakeClones) AppCopy(_ context.Context, dir string, second bool, avoid []string) (*stepclone.Clone, error) {
	f.appSecond, f.appAvoid = append(f.appSecond, second), avoid
	pass := passFirst
	if second {
		pass = passSecond
	}
	c, err := f.make("app "+pass, "", dir)
	if c != nil {
		c.Binds = nil
	}
	return c, err
}

func (f *fakeClones) SetCaseCause(string) {}

func (f *fakeClones) make(pass, id, dir string) (*stepclone.Clone, error) {
	if line, ok := f.stop[pass+"/"+id]; ok {
		return nil, &stepclone.Stop{Line: line}
	}
	if f.fail != nil {
		if err := f.fail(); err != nil {
			return nil, err
		}
	}
	if err := os.Mkdir(dir, 0o755); err != nil {
		return nil, err
	}
	f.made = append(f.made, dir)
	for rel, text := range f.files {
		p := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return nil, err
		}
		if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
			return nil, err
		}
	}
	c := &stepclone.Clone{Dir: dir}
	for _, rel := range f.readOnly {
		p := filepath.Join(dir, filepath.FromSlash(rel))
		if _, err := os.Lstat(p); err == nil {
			c.Binds = append(c.Binds, wall.Mount{Path: p, ReadOnly: true})
		}
	}
	return c, nil
}

// fakeStepRun is a run whose RunStep records each spec and calls do. StartApp records each
// spec and calls start; calls has each step's name, "start <name>" of each StartApp and
// "remove app" of each RemoveApp, in order. SetupEnv returns env. AppEnded counts its calls
// in asked and calls ended; with none, the app runs.
type fakeStepRun struct {
	specs []session.StepSpec
	do    func(ctx context.Context, spec session.StepSpec) (*session.StepResult, error)
	apps  []session.AppSpec
	start func(ctx context.Context, spec session.AppSpec) (*session.AppResult, error)
	calls []string
	env   []string
	asked int
	ended func(ctx context.Context) (*session.AppEnd, error)
}

func (r *fakeStepRun) StartApp(ctx context.Context, spec session.AppSpec) (*session.AppResult, error) {
	r.apps = append(r.apps, spec)
	r.calls = append(r.calls, "start "+spec.Name)
	if r.start == nil {
		return nil, errors.New("this test starts no app")
	}
	return r.start(ctx, spec)
}

func (r *fakeStepRun) AppEnded(ctx context.Context) (*session.AppEnd, error) {
	r.asked++
	if r.ended == nil {
		return nil, nil
	}
	return r.ended(ctx)
}

func (r *fakeStepRun) RemoveApp(context.Context) error {
	r.calls = append(r.calls, "remove app")
	return nil
}

func (r *fakeStepRun) SetupEnv(session.SessionSpec) ([]string, error) { return r.env, nil }

func (r *fakeStepRun) RunStep(ctx context.Context, spec session.StepSpec) (*session.StepResult, error) {
	r.specs = append(r.specs, spec)
	r.calls = append(r.calls, spec.Name)
	if r.do == nil {
		return exited(0, "ok\n"), nil
	}
	return r.do(ctx, spec)
}

// exited is the result of a command that exited with code after it wrote output.
func exited(code int, output string) *session.StepResult {
	start := time.Date(2026, 11, 27, 10, 0, 0, 0, time.UTC)
	return &session.StepResult{ExitCode: code, Output: []byte(output), Started: start, Ended: start.Add(1500 * time.Millisecond)}
}

// writeIn writes text to rel, a slash path, in the clone at dir.
func writeIn(t *testing.T, dir, rel, text string) {
	t.Helper()
	p := filepath.Join(dir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

// stepCase is a run of steps: a manifest, its clones, the folders they use, and the lines
// that it printed.
type stepCase struct {
	said   []string
	run    *fakeStepRun
	clones *fakeClones
	s      stepsRun
}

// newStepCase is a case for the manifest m of the run's repository alone, with each folder
// in a new temporary folder. The folders are made writable again before the test's
// cleanup removes them.
func newStepCase(t *testing.T, m *stepmanifest.Manifest) *stepCase {
	t.Helper()
	under, clonesDir := t.TempDir(), t.TempDir()
	t.Cleanup(func() { makeWritable(under) })
	c := &stepCase{run: &fakeStepRun{}, clones: &fakeClones{files: map[string]string{}, m: m}}
	said := func(line string) { c.said = append(c.said, line) }
	c.s = stepsRun{run: c.run, clones: c.clones, manifest: m,
		repos:  []stepclone.Repository{{Dir: ".", Commit: strings.Repeat("a", 40), Source: "/source"}},
		source: stepSource{Artifact: "example-lock", Version: 2, File: "example-lock.json", Data: []byte(`{"lock":1}`)},
		under:  under, number: 1, clonesDir: clonesDir, said: said}
	return c
}

// makeWritable sets every folder below dir to mode 0700, so that it can be removed.
func makeWritable(dir string) {
	_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err == nil && d.IsDir() {
			_ = os.Chmod(p, 0o700)
		}
		return nil
	})
}

// oneStep is a manifest of one step, a, with the read_only places places.
func oneStep(places ...stepmanifest.Place) *stepmanifest.Manifest {
	if places == nil {
		places = []stepmanifest.Place{}
	}
	return &stepmanifest.Manifest{Steps: []stepmanifest.Step{
		{ID: "a", Command: "make test", ResultFile: "out/r.xml", Minutes: 3, ReadOnly: places}}}
}

// record reads result.json of pass/id in folder, and its bytes.
func record(t *testing.T, folder, pass, id string) (stepRecord, string) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(folder, pass, id, "result.json"))
	if err != nil {
		t.Fatal(err)
	}
	var rec stepRecord
	if err := json.Unmarshal(data, &rec); err != nil {
		t.Fatal(err)
	}
	return rec, string(data)
}

// sha is the hex SHA-256 of text.
func sha(text string) string {
	sum := sha256.Sum256([]byte(text))
	return hex.EncodeToString(sum[:])
}

func TestRunStepsRunsEachStepInItsClone(t *testing.T) {
	c := newStepCase(t, oneStep(stepmanifest.Place{Path: "tests/a.sh"}))
	c.clones.files["tests/a.sh"] = "locked\n"
	c.clones.readOnly = []string{"tests/a.sh"}
	c.run.do = func(_ context.Context, spec session.StepSpec) (*session.StepResult, error) {
		writeIn(t, spec.Dir, "out/r.xml", "<testsuite/>")
		return exited(3, "one failed\n"), nil
	}
	folder, stops, err := runSteps(context.Background(), c.s)
	if err != nil || len(stops) != 0 {
		t.Fatalf("runSteps: %v, stops %q", err, stops)
	}
	if folder != filepath.Join(c.s.under, "step-results-1") {
		t.Errorf("folder %s, want step-results-1 in %s", folder, c.s.under)
	}
	clones, _ := filepath.EvalSymlinks(c.s.clonesDir)
	want := session.StepSpec{Name: "step first/a", Command: []string{"/bin/sh", "-c", commandExports + installInFolder, "sh", stepHome, ".", "make test"},
		Dir: filepath.Join(clones, "first-a"), Timeout: 3 * time.Minute,
		Mounts: []wall.Mount{{Path: filepath.Join(clones, "first-a", "tests", "a.sh"), ReadOnly: true},
			{Path: filepath.Join(clones, "first-a"+stepHomeSuffix), Target: stepHome},
			{Path: filepath.Join(clones, "first-a"+stepOutputSuffix), Target: "/run/qory/output"}},
		Limits: wall.Limits{ShmSize: "1g"}}
	if len(c.run.specs) != 1 || !reflect.DeepEqual(c.run.specs[0], want) {
		t.Errorf("specs %+v, want %+v", c.run.specs, want)
	}
	for _, m := range c.run.specs[0].Mounts {
		if m.Target != stepHome && m.Target != stepOutput && !strings.HasPrefix(m.Path, c.run.specs[0].Dir+string(filepath.Separator)) {
			t.Errorf("bind %s lies outside the step's folder %s", m.Path, c.run.specs[0].Dir)
		}
	}
	rec, raw := record(t, folder, passFirst, "a")
	if rec.State != "ran" || rec.Exit == nil || *rec.Exit != 3 || rec.Signal != nil || rec.MS == nil || *rec.MS != 1500 {
		t.Errorf("result.json %s, want exit 3 in 1500 ms", raw)
	}
	for _, want := range []string{`"signal":null`, `"stop":null`, `"timed_out":false`, `"install":[]`, `"result_file":{"present":true,`} {
		if !strings.Contains(raw, want) {
			t.Errorf("result.json %s lacks %s", raw, want)
		}
	}
	if _, err := os.Lstat(filepath.Join(folder, passFirst, "a", "install.log")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a step with no install has install.log: %v", err)
	}
	wantPlace := []stepPlaceHash{{Path: "tests/a.sh", Before: sha("locked\n"), After: sha("locked\n")}}
	if !reflect.DeepEqual(rec.ReadOnly, wantPlace) {
		t.Errorf("read_only %+v, want %+v", rec.ReadOnly, wantPlace)
	}
	if !rec.ResultFile.Present || rec.ResultFile.SHA256 == nil || *rec.ResultFile.SHA256 != sha("<testsuite/>") || rec.ResultFile.Refused != nil {
		t.Errorf("result_file %s, want the hash of the Result file", raw)
	}
	if got, err := os.ReadFile(filepath.Join(folder, passFirst, "a", "result")); err != nil || string(got) != "<testsuite/>" {
		t.Errorf("result %q, %v", got, err)
	}
	if got, err := os.ReadFile(filepath.Join(folder, passFirst, "a", "log")); err != nil || string(got) != "one failed\n" {
		t.Errorf("log %q, %v", got, err)
	}
	for _, dir := range c.clones.made {
		if _, err := os.Lstat(dir); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("the clone %s is left: %v", dir, err)
		}
	}
}

func TestRunStepsWritesHowTheCommandEnded(t *testing.T) {
	for _, c := range []struct {
		name          string
		res           session.StepResult
		exit, signal  string
		timedOut, oom bool
	}{
		{"exit", session.StepResult{ExitCode: 1}, "1", "null", false, false},
		{"exit above the signals", session.StepResult{ExitCode: 200}, "200", "null", false, false},
		{"timeout", session.StepResult{ExitCode: 143, Signal: 15, TimedOut: true}, "null", "15", true, false},
		{"signal", session.StepResult{ExitCode: 137, Signal: 9}, "null", "9", false, false},
		{"memory", session.StepResult{ExitCode: 137, Signal: 9, OOMKilled: true}, "null", "9", false, true},
		{"no exit", session.StepResult{ExitCode: -1, TimedOut: true}, "null", "null", true, false},
		{"clock back", session.StepResult{ExitCode: 0, Started: time.Unix(10, 0), Ended: time.Unix(9, 0)}, "0", "null", false, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			sc := newStepCase(t, oneStep())
			sc.run.do = func(context.Context, session.StepSpec) (*session.StepResult, error) {
				res := c.res
				return &res, nil
			}
			folder, _, err := runSteps(context.Background(), sc.s)
			if err != nil {
				t.Fatal(err)
			}
			rec, raw := record(t, folder, passFirst, "a")
			limit := "null"
			if c.timedOut {
				limit = `"minutes"`
			}
			for _, want := range []string{`"exit":` + c.exit, `"signal":` + c.signal, `"read_only":[]`, `"ms":0`,
				fmt.Sprintf(`"timed_out":%v,"limit":%s`, c.timedOut, limit)} {
				if !strings.Contains(raw, want) {
					t.Errorf("result.json %s lacks %s", raw, want)
				}
			}
			if rec.OOMKilled != c.oom || rec.State != "ran" {
				t.Errorf("result.json %s, want timed_out %v and oom_killed %v", raw, c.timedOut, c.oom)
			}
		})
	}
}

func TestRunStepsCopiesOnlyARegularResultFile(t *testing.T) {
	big := strings.Repeat("x", maxResultBytes+1)
	for _, c := range []struct {
		name    string
		make    func(t *testing.T, dir string)
		present bool
		refused string
	}{
		{"none", func(*testing.T, string) {}, false, ""},
		{"a file on the way", func(t *testing.T, dir string) { writeIn(t, dir, "out", "x") }, false, ""},
		{"a link", func(t *testing.T, dir string) {
			writeIn(t, dir, "out/real.xml", "<testsuite/>")
			if err := os.Symlink("real.xml", filepath.Join(dir, "out", "r.xml")); err != nil {
				t.Fatal(err)
			}
		}, true, "Make out/r.xml a regular file on a path with no link: qory copies no link."},
		{"a link on the way", func(t *testing.T, dir string) {
			writeIn(t, dir, "real/r.xml", "<testsuite/>")
			if err := os.Symlink("real", filepath.Join(dir, "out")); err != nil {
				t.Fatal(err)
			}
		}, true, "Make out/r.xml a regular file on a path with no link: qory copies no link."},
		{"a folder", func(t *testing.T, dir string) {
			if err := os.MkdirAll(filepath.Join(dir, "out", "r.xml"), 0o755); err != nil {
				t.Fatal(err)
			}
		}, true, "Make out/r.xml a regular file: qory copies no folder, pipe, socket or device."},
		{"a pipe", func(t *testing.T, dir string) {
			if err := os.MkdirAll(filepath.Join(dir, "out"), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := syscall.Mkfifo(filepath.Join(dir, "out", "r.xml"), 0o644); err != nil {
				t.Fatal(err)
			}
		}, true, "Make out/r.xml a regular file: qory copies no folder, pipe, socket or device."},
		{"a larger file", func(t *testing.T, dir string) { writeIn(t, dir, "out/r.xml", big) },
			true, "Make out/r.xml at most 8 MiB: qory copies no larger Result file."},
		{"the largest file", func(t *testing.T, dir string) { writeIn(t, dir, "out/r.xml", big[1:]) }, true, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			sc := newStepCase(t, oneStep())
			sc.run.do = func(_ context.Context, spec session.StepSpec) (*session.StepResult, error) {
				c.make(t, spec.Dir)
				return exited(0, ""), nil
			}
			folder, _, err := runSteps(context.Background(), sc.s)
			if err != nil {
				t.Fatal(err)
			}
			rec, raw := record(t, folder, passFirst, "a")
			refused := ""
			if rec.ResultFile.Refused != nil {
				refused = *rec.ResultFile.Refused
			}
			if rec.ResultFile.Present != c.present || refused != c.refused {
				t.Errorf("result_file %s, want present %v and refused %q", raw, c.present, c.refused)
			}
			_, err = os.Lstat(filepath.Join(folder, passFirst, "a", "result"))
			if copied := err == nil; copied != (c.present && c.refused == "") || copied != (rec.ResultFile.SHA256 != nil) {
				t.Errorf("result file copied %v with result_file %s", copied, raw)
			}
			if len(c.refused) > 100 {
				t.Errorf("the refusal has %d characters, more than 100", len(c.refused))
			}
		})
	}
}

func TestRunStepsHashesTheReadOnlyPlaces(t *testing.T) {
	sc := newStepCase(t, oneStep(
		stepmanifest.Place{Path: "tests/a.sh"},
		stepmanifest.Place{Path: "tests/missing.sh"},
		stepmanifest.Place{Path: "tests/gone.sh"},
		stepmanifest.Place{Path: "tests/eol.txt"},
		stepmanifest.Place{Path: "tests/link.sh"},
	))
	sc.clones.files["tests/a.sh"] = "before\n"
	sc.clones.files["tests/gone.sh"] = "gone\n"
	sc.clones.files["tests/eol.txt"] = "a\r\nb\r\n"
	sc.clones.files["tests/link.sh"] = "link\n"
	sc.run.do = func(_ context.Context, spec session.StepSpec) (*session.StepResult, error) {
		writeIn(t, spec.Dir, "tests/a.sh", "after\n")
		writeIn(t, spec.Dir, "tests/missing.sh", "made\n")
		if err := os.Remove(filepath.Join(spec.Dir, "tests", "gone.sh")); err != nil {
			t.Fatal(err)
		}
		// A link to a file with the same bytes is no place with a hash.
		writeIn(t, spec.Dir, "tests/real.sh", "link\n")
		if err := os.Remove(filepath.Join(spec.Dir, "tests", "link.sh")); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink("real.sh", filepath.Join(spec.Dir, "tests", "link.sh")); err != nil {
			t.Fatal(err)
		}
		return exited(0, ""), nil
	}
	folder, _, err := runSteps(context.Background(), sc.s)
	if err != nil {
		t.Fatal(err)
	}
	rec, _ := record(t, folder, passFirst, "a")
	want := []stepPlaceHash{
		{Path: "tests/a.sh", Before: sha("before\n"), After: sha("after\n")},
		{Path: "tests/missing.sh", Before: "", After: sha("made\n")},
		{Path: "tests/gone.sh", Before: sha("gone\n"), After: ""},
		{Path: "tests/eol.txt", Before: sha("a\r\nb\r\n"), After: sha("a\r\nb\r\n")},
		{Path: "tests/link.sh", Before: sha("link\n"), After: ""},
	}
	if !reflect.DeepEqual(rec.ReadOnly, want) {
		t.Errorf("read_only %+v, want %+v", rec.ReadOnly, want)
	}
}

func TestRunStepsHashesAPlaceInAFurtherRepository(t *testing.T) {
	sc := newStepCase(t, oneStep(stepmanifest.Place{Repository: "example-org/web", Path: "t/a.sh"}))
	sc.s.repos = append(sc.s.repos, stepclone.Repository{Name: "example-org/web", Dir: "lib/web",
		Commit: strings.Repeat("b", 40), Source: "/web"})
	sc.clones.files["lib/web/t/a.sh"] = "web\n"
	sc.clones.files["t/a.sh"] = "run's\n"
	folder, _, err := runSteps(context.Background(), sc.s)
	if err != nil {
		t.Fatal(err)
	}
	rec, raw := record(t, folder, passFirst, "a")
	if len(rec.ReadOnly) != 1 || rec.ReadOnly[0].Before != sha("web\n") || !strings.Contains(raw, `{"repository":"example-org/web","path":"t/a.sh",`) {
		t.Errorf("result.json %s, want the hash of lib/web/t/a.sh", raw)
	}
}

// TestRunStepsRunsAStepInAChangeRequestFolder runs a step whose repository is a change
// request folder's name in that folder of its clone: its command, its result file and the
// hash of its read_only place are the folder's, and result.json has the name.
func TestRunStepsRunsAStepInAChangeRequestFolder(t *testing.T) {
	const dir = ".qory/change-requests/r-35"
	m := oneStep(stepmanifest.Place{Repository: "r-35", Path: "t/a.sh"})
	m.Steps[0].Repository = "r-35"
	sc := newStepCase(t, m)
	sc.s.repos = append(sc.s.repos, stepclone.Repository{Name: "r-35", Path: "example-org/site", Dir: dir,
		Commit: strings.Repeat("b", 40), Source: "/r-35"})
	sc.clones.files[dir+"/t/a.sh"] = "folder\n"
	sc.clones.files["t/a.sh"] = "run's\n"
	sc.run.do = func(_ context.Context, spec session.StepSpec) (*session.StepResult, error) {
		writeIn(t, filepath.Join(spec.Dir, filepath.FromSlash(dir)), "out/r.xml", "<folder/>")
		return exited(0, ""), nil
	}
	folder, _, err := runSteps(context.Background(), sc.s)
	if err != nil {
		t.Fatal(err)
	}
	if got := sc.run.specs[0].Command; len(got) != 7 || got[5] != dir {
		t.Errorf("command %q, want it in %s", got, dir)
	}
	rec, raw := record(t, folder, passFirst, "a")
	if len(rec.ReadOnly) != 1 || rec.ReadOnly[0].Before != sha("folder\n") || !strings.Contains(raw, `{"repository":"r-35","path":"t/a.sh",`) {
		t.Errorf("result.json %s, want the hash of %s/t/a.sh", raw, dir)
	}
	if got, _ := readFile(t, folder, "first/a/result"); got != "<folder/>" {
		t.Errorf("result %q, want the folder's result file", got)
	}
}

func TestRunStepsCopiesThePlacesAsTheManifestHasThem(t *testing.T) {
	// A path with <, > and &, and an a with a combining accent, which NFC would join.
	m, err := stepmanifest.Parse([]byte(`{"steps":[{"id":"a","command":"true","result_file":"out/r.xml","minutes":1,
		"read_only":[{"path":"tests/a <b> & á.sh"},{"repository":"example-org/web","path":"x.sh"}]}]}`), 0)
	if err != nil {
		t.Fatal(err)
	}
	sc := newStepCase(t, m)
	sc.s.repos = append(sc.s.repos, stepclone.Repository{Name: "example-org/web", Dir: "web", Commit: strings.Repeat("b", 40), Source: "/web"})
	folder, _, err := runSteps(context.Background(), sc.s)
	if err != nil {
		t.Fatal(err)
	}
	_, raw := record(t, folder, passFirst, "a")
	for _, want := range []string{`{"path":"tests/a <b> & a` + "́" + `.sh","before":"","after":""}`,
		`{"repository":"example-org/web","path":"x.sh","before":"","after":""}`} {
		if !strings.Contains(raw, want) {
			t.Errorf("result.json %s lacks %s", raw, want)
		}
	}
}

func TestRunStepsWritesTheSource(t *testing.T) {
	sc := newStepCase(t, oneStep())
	folder, _, err := runSteps(context.Background(), sc.s)
	if err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(folder, "source.json"))
	want := `{"artifact":"example-lock","version":2,"file":"example-lock.json","sha256":"` + sha(`{"lock":1}`) + `"}` + "\n"
	if err != nil || string(got) != want {
		t.Errorf("source.json %q, %v, want %q", got, err, want)
	}
	for _, src := range []stepSource{{Version: 2, File: "f"}, {Artifact: "a", File: "f"}, {Artifact: "a", Version: 1}} {
		err := writeStepSource(t.TempDir(), src)
		if err == nil || !strings.HasPrefix(err.Error(), textStepBug+"the steps have no lock version.\n") {
			t.Errorf("source %+v: %v, want an error that starts with its fix", src, err)
		}
		firstLineFits(t, err)
	}
}

// putBackManifest is a manifest of the steps a and b, with b in put_back.steps.
func putBackManifest() *stepmanifest.Manifest {
	return &stepmanifest.Manifest{
		Steps: []stepmanifest.Step{
			{ID: "a", Command: "a", ResultFile: "r.xml", Minutes: 1, ReadOnly: []stepmanifest.Place{}},
			{ID: "b", Command: "b", ResultFile: "r.xml", Minutes: 2, ReadOnly: []stepmanifest.Place{}},
		},
		PutBack: &stepmanifest.PutBack{Base: []stepmanifest.Base{{Commit: strings.Repeat("c", 40)}},
			Folders: []stepmanifest.Place{{Path: "."}}, Keep: []stepmanifest.Place{}, Steps: []string{"b"}},
	}
}

func TestRunStepsRunsTheSecondPassAfterTheFirst(t *testing.T) {
	sc := newStepCase(t, putBackManifest())
	folder, _, err := runSteps(context.Background(), sc.s)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, s := range sc.run.specs {
		names = append(names, s.Name)
	}
	if want := []string{"step first/a", "step first/b", "step second/b"}; !slices.Equal(names, want) {
		t.Errorf("steps %q, want %q", names, want)
	}
	for _, p := range []string{"first/a", "first/b", "second/b"} {
		pass, id, _ := strings.Cut(p, "/")
		if rec, raw := record(t, folder, pass, id); rec.ID != id || rec.Pass != pass || rec.State != "ran" {
			t.Errorf("%s: result.json %s", p, raw)
		}
	}
}

// stopLines is the line of each of stops, in order.
func stopLines(stops []stepStop) []string {
	lines := make([]string, len(stops))
	for i, s := range stops {
		lines[i] = s.line
	}
	return lines
}

func TestAStopGivesItsStepTheLine(t *testing.T) {
	sc := newStepCase(t, putBackManifest())
	line := "Restore tests/.gitattributes, then run Verify again."
	sc.clones.stop = map[string]string{"second/b": line}
	folder, stops, err := runSteps(context.Background(), sc.s)
	if err != nil {
		t.Fatal(err)
	}
	if len(sc.run.specs) != 2 || !slices.Equal(stops, []stepStop{{step: "second/b", line: line}}) {
		t.Errorf("ran %d steps with stops %q, want 2 and the line of second/b", len(sc.run.specs), stops)
	}
	rec, raw := record(t, folder, passSecond, "b")
	if rec.State != "stopped" || rec.Stop == nil || *rec.Stop != line || rec.Exit != nil || rec.MS != nil ||
		!strings.Contains(raw, `"read_only":[]`) || rec.ResultFile.Present {
		t.Errorf("result.json %s, want the stop line", raw)
	}
	for _, want := range []string{`"timed_out":false`, `"install":[]`, `"result_file":{"present":false,"sha256":null,"refused":null}`} {
		if !strings.Contains(raw, want) {
			t.Errorf("result.json %s lacks %s", raw, want)
		}
	}
	if _, err := os.Lstat(filepath.Join(folder, passSecond, "b", "log")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a stopped step has a log: %v", err)
	}
}

func TestTheTimeLimitStopsEveryStepLeft(t *testing.T) {
	for _, during := range []bool{true, false} {
		sc := newStepCase(t, putBackManifest())
		ctx := newLimitCtx()
		sc.run.do = func(context.Context, session.StepSpec) (*session.StepResult, error) {
			ctx.end()
			if during {
				return exited(-1, "partial\n"), context.DeadlineExceeded
			}
			return exited(0, "done\n"), nil
		}
		folder, stops, err := runSteps(ctx, sc.s)
		if err != nil {
			t.Fatal(err)
		}
		if len(sc.run.specs) != 1 {
			t.Errorf("during %v: %d steps ran, want 1", during, len(sc.run.specs))
		}
		wantFirst := "ran"
		want := []string{textStepTimeBefore, textStepTimeBefore}
		if during {
			wantFirst = "stopped"
			want = append([]string{textStepTimeDuring}, want...)
		}
		if !slices.Equal(stopLines(stops), want) {
			t.Errorf("during %v: stops %q, want %q", during, stops, want)
		}
		if rec, raw := record(t, folder, passFirst, "a"); rec.State != wantFirst {
			t.Errorf("during %v: first/a %s, want %s", during, raw, wantFirst)
		}
		if _, err := os.Lstat(filepath.Join(folder, passFirst, "a", "log")); err != nil {
			t.Errorf("during %v: first/a has no log: %v", during, err)
		}
		for _, p := range []string{"first/b", "second/b"} {
			pass, id, _ := strings.Cut(p, "/")
			if rec, raw := record(t, folder, pass, id); rec.State != "stopped" || *rec.Stop != textStepTimeBefore {
				t.Errorf("during %v: %s %s, want the time line", during, p, raw)
			}
		}
	}
	for _, line := range []string{textStepTimeBefore, textStepTimeDuring} {
		firstLineFits(t, errors.New(line))
	}
}

// firstLineFits fails t when the first line of err, as qory run prints it, has more than
// 100 characters.
func firstLineFits(t *testing.T, err error) {
	t.Helper()
	if err == nil {
		return
	}
	first, _, _ := strings.Cut(err.Error(), "\n")
	if n := utf8.RuneCountInString("qory run: " + first); n > 100 {
		t.Errorf("the first line of %q has %d characters with qory run's prefix, more than 100", err, n)
	}
}

func TestTheTimeLimitDuringACloneOrBeforeTheStart(t *testing.T) {
	// stepclone's errors of a copy of the objects and of a git that the limit stopped, both
	// with ctx's cause.
	cloneErrors := map[string]error{
		"copy":     fmt.Errorf("the copy of the commits by their ids failed: signal: killed: %w", context.DeadlineExceeded),
		"checkout": fmt.Errorf("git checkout failed: signal: killed: \"\": %w", context.DeadlineExceeded),
	}
	for _, where := range []string{"copy", "checkout", "start"} {
		sc := newStepCase(t, oneStep())
		ctx := newLimitCtx()
		if cloneErr, ok := cloneErrors[where]; ok {
			sc.clones.fail = func() error { ctx.end(); return cloneErr }
		}
		sc.run.do = func(context.Context, session.StepSpec) (*session.StepResult, error) {
			ctx.end()
			return nil, context.DeadlineExceeded
		}
		folder, stops, err := runSteps(ctx, sc.s)
		if err != nil {
			t.Fatalf("%s: %v", where, err)
		}
		if rec, raw := record(t, folder, passFirst, "a"); rec.State != "stopped" || !slices.Equal(stopLines(stops), []string{textStepTimeBefore}) {
			t.Errorf("%s: result.json %s, stops %q, want the line of a step that did not start", where, raw, stops)
		}
		if _, err := os.Lstat(filepath.Join(folder, passFirst, "a", "log")); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("%s: a step that did not start has a log: %v", where, err)
		}
	}
	// A clone error that is not ctx's stays an error after the limit, such as a changed git
	// source.
	sc := newStepCase(t, oneStep())
	ctx := newLimitCtx()
	sc.clones.fail = func() error {
		ctx.end()
		return errors.New("Fetch the repository again for a new git source; if the clone fails again, check the disk.")
	}
	if folder, _, err := runSteps(ctx, sc.s); err == nil || folder != "" || len(sc.run.specs) != 0 {
		t.Errorf("a clone error after the limit: %q, %v, want the error and no step", folder, err)
	}
	if entries, err := os.ReadDir(sc.s.under); err != nil || len(entries) != 0 {
		t.Errorf("%s has %v (%v), want nothing", sc.s.under, entries, err)
	}
}

func TestAKeptContainerIsNoTimeStop(t *testing.T) {
	sc := newStepCase(t, oneStep())
	ctx := newLimitCtx()
	sc.run.do = func(context.Context, session.StepSpec) (*session.StepResult, error) {
		ctx.end()
		return exited(-1, ""), wall.ContainerKeptError(errors.New("docker rm failed"))
	}
	folder, _, err := runSteps(ctx, sc.s)
	if !errors.Is(err, wall.ErrContainerKept) || folder != "" {
		t.Fatalf("runSteps: %q, %v, want the kept container's error", folder, err)
	}
	if entries, err := os.ReadDir(sc.s.under); err != nil || len(entries) != 0 {
		t.Errorf("%s has %v (%v), want nothing", sc.s.under, entries, err)
	}
}

// TestADiskStopHasItsEndCode stops each kind of step container for disk space: the error
// keeps Forager's text and has the end code step_out_of_disk. Past the run's time limit the
// stop is the time stop, and a container that may still run gives no code.
func TestADiskStopHasItsEndCode(t *testing.T) {
	stop := errors.New("Free disk space on the machine, or make the step write less: under 1 GiB was left.\n" +
		"The step was stopped after 9 s; its files stay in /clones/first-a.")
	kept := wall.ContainerKeptError(errors.New("docker rm failed"))
	for container, timeLine := range map[string]string{
		"step first/a":           textStepTimeDuring,
		"step first, install[0]": textStepTimeDuring,
		"step resolve/first":     textStepTimeBefore, // the step after the resolver never starts
	} {
		for _, c := range []struct {
			name string
			err  error
			past bool
			code contracts.EndCode
		}{
			{"in time", stop, false, contracts.EndCodeStepOutOfDisk},
			{"past the time limit", stop, true, ""},
			{"kept", kept, false, ""},
		} {
			t.Run(container+", "+c.name, func(t *testing.T) {
				sc := newAppCase(t, oneStep())
				sc.s.manifest.Install = []stepmanifest.Install{{Command: "sh install.sh", Minutes: 1}}
				if container == "step resolve/first" {
					sc.s.manifest.Start.Resolve = "sh resolve.sh"
				} else {
					sc.s.manifest.Start = nil
				}
				ctx := newLimitCtx()
				sc.run.do = func(_ context.Context, spec session.StepSpec) (*session.StepResult, error) {
					if spec.Name != container {
						return exited(0, ""), nil
					}
					if c.past {
						ctx.end()
					}
					res := exited(143, "partial\n")
					res.OutOfDisk = true
					return res, c.err
				}
				_, stops, err := runSteps(ctx, sc.s)
				if c.past {
					if err != nil || !slices.Equal(stopLines(stops), []string{timeLine}) {
						t.Errorf("runSteps: %v, stops %q, want %q", err, stops, timeLine)
					}
					return
				}
				if !errors.Is(err, c.err) || err.Error() != c.err.Error() {
					t.Fatalf("runSteps: %v, want %q", err, c.err)
				}
				if code := endCodeOf(err); code != c.code {
					t.Errorf("end code %q, want %q", code, c.code)
				}
			})
		}
	}
}

func TestACancelDuringAStepIsAnError(t *testing.T) {
	sc := newStepCase(t, oneStep())
	ctx, cancel := context.WithCancel(context.Background())
	sc.run.do = func(context.Context, session.StepSpec) (*session.StepResult, error) {
		cancel()
		return exited(-1, "partial\n"), context.Canceled
	}
	if folder, _, err := runSteps(ctx, sc.s); !errors.Is(err, context.Canceled) || folder != "" {
		t.Errorf("runSteps: %q, %v, want the cancel", folder, err)
	}
	// A cancel before a step names the step on line 2.
	sc = newStepCase(t, putBackManifest())
	ctx, cancel = context.WithCancel(context.Background())
	sc.run.do = func(context.Context, session.StepSpec) (*session.StepResult, error) {
		cancel()
		return exited(0, ""), nil
	}
	sc.s.manifest.Steps[1].ID = strings.Repeat("b", 30)
	sc.s.manifest.PutBack.Steps = []string{sc.s.manifest.Steps[1].ID}
	_, _, err := runSteps(ctx, sc.s)
	want := "Start the run again: it was cancelled before a step.\nThe step is first/" + strings.Repeat("b", 30) + ".\n"
	if !errors.Is(err, context.Canceled) || !strings.HasPrefix(err.Error(), want) {
		t.Errorf("runSteps: %v, want %q", err, want)
	}
	firstLineFits(t, err)
}

func TestAStepWithNoResultIsAnError(t *testing.T) {
	sc := newStepCase(t, oneStep())
	sc.run.do = func(context.Context, session.StepSpec) (*session.StepResult, error) { return nil, nil }
	_, _, err := runSteps(context.Background(), sc.s)
	if err == nil || err.Error() != textStepBug+"a step ended with no result." {
		t.Errorf("runSteps: %v, want the bug line", err)
	}
	firstLineFits(t, err)
}

func TestACutLogEndsWithALine(t *testing.T) {
	for _, output := range []string{"first part", "first part\n"} {
		sc := newStepCase(t, oneStep())
		sc.run.do = func(context.Context, session.StepSpec) (*session.StepResult, error) {
			res := exited(0, output)
			res.OutputCut = true
			return res, nil
		}
		folder, _, err := runSteps(context.Background(), sc.s)
		if err != nil {
			t.Fatal(err)
		}
		got, err := os.ReadFile(filepath.Join(folder, passFirst, "a", "log"))
		if want := "first part\n" + textStepLogCut + "\n"; err != nil || string(got) != want {
			t.Errorf("log %q, %v, want %q", got, err, want)
		}
	}
}

func TestAFailedStepLeavesNoFolder(t *testing.T) {
	sc := newStepCase(t, putBackManifest())
	sc.run.do = func(_ context.Context, spec session.StepSpec) (*session.StepResult, error) {
		if spec.Name == "step first/b" {
			return nil, errors.New("Open another run to run a step: the run is closed.")
		}
		return exited(0, ""), nil
	}
	folder, _, err := runSteps(context.Background(), sc.s)
	if err == nil || err.Error() != "Open another run to run a step: the run is closed." || folder != "" {
		t.Fatalf("runSteps: %q, %v, want Forager's error", folder, err)
	}
	for _, dir := range []string{sc.s.under, sc.s.clonesDir} {
		if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
			t.Errorf("%s has %v (%v), want nothing", dir, entries, err)
		}
	}
	// A clone that fails with no time limit stops the steps the same way.
	sc = newStepCase(t, putBackManifest())
	sc.clones.fail = func() error {
		if len(sc.clones.made) == 1 {
			return errors.New("Fetch the repository again for a new git source.")
		}
		return nil
	}
	if folder, _, err := runSteps(context.Background(), sc.s); err == nil || folder != "" {
		t.Fatalf("a failed clone: %q, %v, want an error", folder, err)
	}
	for _, dir := range []string{sc.s.under, sc.s.clonesDir} {
		if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
			t.Errorf("after a failed clone, %s has %v (%v), want nothing", dir, entries, err)
		}
	}
	// A cancel before a step is no time limit: the run stops.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, _, err := runSteps(ctx, newStepCase(t, oneStep()).s); err == nil || !strings.HasPrefix(err.Error(), "Start the run again:") {
		t.Errorf("a cancelled run: %v, want an error", err)
	}
}

func TestRunStepsFillsTheFolderAtOnce(t *testing.T) {
	sc := newStepCase(t, putBackManifest())
	final := stepResultsDir(sc.s.under, 1)
	sc.run.do = func(context.Context, session.StepSpec) (*session.StepResult, error) {
		if _, err := os.Lstat(final); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("the results folder exists while a step runs: %v", err)
		}
		return exited(0, "log\n"), nil
	}
	folder, _, err := runSteps(context.Background(), sc.s)
	if err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(sc.s.under)
	if err != nil || len(entries) != 1 || entries[0].Name() != "step-results-1" {
		t.Errorf("%s has %v (%v), want the results folder alone", sc.s.under, entries, err)
	}
	err = filepath.WalkDir(folder, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := os.Lstat(p)
		if err != nil {
			return err
		}
		want := fs.FileMode(0o444)
		if d.IsDir() {
			want = 0o555
		}
		if info.Mode().Perm() != want {
			t.Errorf("%s has mode %04o, want %04o", p, info.Mode().Perm(), want)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	// A folder that exists already is not replaced.
	_, _, err = runSteps(context.Background(), sc.s)
	if err == nil || !strings.HasPrefix(err.Error(), textStepBug+"the step results folder exists.\n") {
		t.Errorf("a second fill: %v, want an error", err)
	}
	firstLineFits(t, err)
}

func TestCheckStepResults(t *testing.T) {
	top := t.TempDir()
	t.Cleanup(func() { makeWritable(top) })
	if real, err := filepath.EvalSymlinks(top); err == nil {
		top = real
	}
	results := filepath.Join(top, "step-results-1")
	if err := os.Mkdir(results, 0o555); err != nil {
		t.Fatal(err)
	}
	checkout, artifacts, home := filepath.Join(top, "checkout"), filepath.Join(top, "artifacts"), filepath.Join(top, "home")
	for _, d := range []string{checkout, artifacts, home} {
		if err := os.Mkdir(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	file := filepath.Join(top, "file")
	if err := os.WriteFile(file, nil, 0o444); err != nil {
		t.Fatal(err)
	}
	owner := os.Getuid()
	ro := wall.Mount{Path: results, ReadOnly: true}
	ok := []wall.Mount{{Path: checkout}, ro}
	for _, c := range []struct {
		name                               string
		results, checkout, artifacts, home string
		mounts                             []wall.Mount
		owner                              int
		want                               string
	}{
		{"passes", results, checkout, artifacts, home, ok, owner, ""},
		{"relative", "step-results-1", checkout, artifacts, home, ok, owner, textStepBug + "the step results path is not clean.\n"},
		{"missing", filepath.Join(top, "none"), checkout, artifacts, home, ok, owner, textStepDisk + "qory could not read the step results.\n"},
		{"a file", file, checkout, artifacts, home, ok, owner, textStepBug + "the step results are not a folder.\n"},
		{"in the checkout", results, top, artifacts, home, ok, owner, "Put the run folder outside the checkout"},
		{"holds the home", results, checkout, artifacts, filepath.Join(results, "home"), ok, owner, "Put the run folder outside the checkout"},
		{"no artifact folder", results, checkout, "", home, ok, owner, textStepBug + "a folder of the session is unknown.\n"},
		{"in a written mount", results, checkout, artifacts, home, []wall.Mount{{Path: top}, ro}, owner, "Put the run folder outside every folder that the session can write"},
		{"another owner", results, checkout, artifacts, home, ok, owner + 1, textStepBug + "the step results are writable.\n"},
		{"no mount", results, checkout, artifacts, home, []wall.Mount{{Path: checkout}}, owner, textStepBug + "the session lacks the step results.\n"},
		{"two mounts", results, checkout, artifacts, home, []wall.Mount{ro, ro}, owner, textStepBug + "the session lacks the step results.\n"},
		{"a writable mount", results, checkout, artifacts, home, []wall.Mount{{Path: results}}, owner, textStepBug + "the session could write the results.\n"},
		{"a mount inside", results, checkout, artifacts, home, []wall.Mount{ro, {Path: filepath.Join(results, "first"), ReadOnly: true}}, owner, textStepBug + "the session could write the results.\n"},
		{"a mount at a target", results, checkout, artifacts, home, []wall.Mount{ro, {Path: checkout, Target: results, ReadOnly: true}}, owner, textStepBug + "the session could write the results.\n"},
	} {
		err := checkStepResults(c.results, c.checkout, c.artifacts, c.home, c.mounts, c.owner)
		if c.want == "" && err != nil || c.want != "" && (err == nil || !strings.HasPrefix(err.Error(), c.want)) {
			t.Errorf("%s: %v, want %q", c.name, err, c.want)
		}
		firstLineFits(t, err)
	}
	if err := os.Chmod(results, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := checkStepResults(results, checkout, artifacts, home, ok, owner); err == nil || !strings.HasPrefix(err.Error(), textStepBug+"the step results are writable.\n") {
		t.Errorf("a writable folder: %v, want an error", err)
	}
}

func TestAResultRefusalIsOneShortLine(t *testing.T) {
	// A long path, and one of hidden characters, each of which Escape writes as 8.
	for _, long := range []string{strings.Repeat("ä", 200), strings.Repeat("‮", 200)} {
		for _, format := range []string{textResultLink, textResultType, textResultSize, textResultUnread, textResultOut} {
			line := fmt.Sprintf(format, stepText(long))
			if n := utf8.RuneCountInString(line); n > 100 || strings.ContainsAny(line, "\n‮") {
				t.Errorf("%q has %d characters", line, n)
			}
		}
	}
	if got, want := stepText(strings.Repeat("‮", 5)), strings.Repeat("<U+202E>", 3)+"<U+202…"; got != want {
		t.Errorf("stepText %q, want %q", got, want)
	}
}

func TestTheInputsGetTheStepResults(t *testing.T) {
	for _, c := range []struct{ results, want string }{
		{"", `"start_artifacts":"","agent_variables":[],"session_env":"","credential_variables":[],"runtime":"","agent_models":{},"parsers_path":"","code_grammars":""}}`},
		{"/tmp/step-results-1", `"start_artifacts":"","agent_variables":[],"session_env":"","credential_variables":[],"runtime":"","agent_models":{},"parsers_path":"","code_grammars":"","step_results":"/tmp/step-results-1"}}`},
	} {
		got, err := withQoryMember([]byte(`{}`), qoryInputs{StepResults: c.results})
		if err != nil || !bytes.HasSuffix(bytes.TrimSpace(got), []byte(c.want)) {
			t.Errorf("%q: %s, %v, want the end %s", c.results, got, err, c.want)
		}
	}
}

func TestAStopLineOfTwoLinesGivesTheSessionTheFirst(t *testing.T) {
	sc := newStepCase(t, oneStep())
	line := "Run on Linux, or put the run folder on a case-sensitive volume, then run again.\n" +
		"/example/runs is not case-sensitive."
	sc.clones.stop = map[string]string{"first/a": line}
	folder, stops, err := runSteps(context.Background(), sc.s)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(stops, []stepStop{{step: "first/a", line: line}}) {
		t.Errorf("stops %q, want the whole line", stops)
	}
	first, _, _ := strings.Cut(line, "\n")
	if rec, raw := record(t, folder, passFirst, "a"); rec.Stop == nil || *rec.Stop != first || strings.Contains(raw, "/example/runs") {
		t.Errorf("result.json %s, want the first line alone", raw)
	}
}

func TestAResultRefusalShowsAHiddenCharacter(t *testing.T) {
	sc := newStepCase(t, oneStep())
	sc.s.manifest.Steps[0].ResultFile = "out/‮r.xml"
	sc.run.do = func(_ context.Context, spec session.StepSpec) (*session.StepResult, error) {
		writeIn(t, spec.Dir, "out/real.xml", "<testsuite/>")
		if err := os.Symlink("real.xml", filepath.Join(spec.Dir, "out", "‮r.xml")); err != nil {
			t.Fatal(err)
		}
		return exited(0, ""), nil
	}
	folder, _, err := runSteps(context.Background(), sc.s)
	if err != nil {
		t.Fatal(err)
	}
	rec, raw := record(t, folder, passFirst, "a")
	want := "Make out/<U+202E>r.xml a regular file on a path with no link: qory copies no link."
	if rec.ResultFile.Refused == nil || *rec.ResultFile.Refused != want {
		t.Errorf("result_file %s, want %q", raw, want)
	}
}

func TestAHugeReadOnlyPlaceGetsNoHash(t *testing.T) {
	sc := newStepCase(t, oneStep(stepmanifest.Place{Path: "tests/missing.sh"}))
	sc.run.do = func(_ context.Context, spec session.StepSpec) (*session.StepResult, error) {
		p := filepath.Join(spec.Dir, "tests", "missing.sh")
		writeIn(t, spec.Dir, "tests/missing.sh", "")
		if err := os.Truncate(p, 1<<40); err != nil {
			t.Fatal(err)
		}
		return exited(0, ""), nil
	}
	start := time.Now()
	folder, _, err := runSteps(context.Background(), sc.s)
	if err != nil {
		t.Fatal(err)
	}
	if took := time.Since(start); took > 10*time.Second {
		t.Errorf("runSteps took %s on a 1 TiB file", took)
	}
	rec, raw := record(t, folder, passFirst, "a")
	if len(rec.ReadOnly) != 1 || rec.ReadOnly[0].After != "" {
		t.Errorf("result.json %s, want no hash after the step", raw)
	}
}

func TestTheStepsStopOnAManifestOrFolderError(t *testing.T) {
	m := putBackManifest()
	m.PutBack.Steps = []string{"z"}
	sc := newStepCase(t, m)
	folder, _, err := runSteps(context.Background(), sc.s)
	if want := textStepBug + "put_back.steps has an unknown id.\nThe step is z."; err == nil || err.Error() != want || folder != "" {
		t.Errorf("an unknown id: %q, %v, want %q", folder, err, want)
	}
	firstLineFits(t, err)

	sc = newStepCase(t, oneStep())
	sc.s.clonesDir = filepath.Join(sc.s.clonesDir, "none")
	_, _, err = runSteps(context.Background(), sc.s)
	if err == nil || !strings.HasPrefix(err.Error(), textStepDisk+"qory found no folder for the step copies.\n") {
		t.Errorf("no clones folder: %v", err)
	}
	firstLineFits(t, err)

	sc = newStepCase(t, oneStep(stepmanifest.Place{Repository: "example-org/none", Path: "a.sh"}))
	folder, _, err = runSteps(context.Background(), sc.s)
	if want := textStepBug + "a read_only path has no repository.\nThe repository is example-org/none."; err == nil ||
		err.Error() != want || folder != "" || len(sc.run.specs) != 0 {
		t.Errorf("no repository: %q, %v, want %q", folder, err, want)
	}
	firstLineFits(t, err)
}

func TestAFailedRemovalOfTheCopyIsAnError(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root removes a folder from a read-only folder")
	}
	sc := newStepCase(t, oneStep())
	sc.s.manifest.Steps[0].ID = strings.Repeat("a", 30)
	var parent string
	t.Cleanup(func() {
		if parent != "" {
			_ = os.Chmod(parent, 0o700)
		}
	})
	sc.run.do = func(_ context.Context, spec session.StepSpec) (*session.StepResult, error) {
		parent = filepath.Dir(spec.Dir)
		if err := os.Chmod(parent, 0o500); err != nil {
			t.Fatal(err)
		}
		return exited(0, ""), nil
	}
	folder, _, err := runSteps(context.Background(), sc.s)
	want := textStepDisk + "qory could not remove the copy of a step.\nThe step is first/" + strings.Repeat("a", 30) + ".\n"
	if err == nil || !strings.HasPrefix(err.Error(), want) || folder != "" {
		t.Errorf("runSteps: %q, %v, want %q", folder, err, want)
	}
	firstLineFits(t, err)
}

func TestAnUnreadableResultFileIsRefused(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads a file of mode 0000")
	}
	sc := newStepCase(t, oneStep())
	sc.run.do = func(_ context.Context, spec session.StepSpec) (*session.StepResult, error) {
		writeIn(t, spec.Dir, "out/r.xml", "<testsuite/>")
		if err := os.Chmod(filepath.Join(spec.Dir, "out", "r.xml"), 0); err != nil {
			t.Fatal(err)
		}
		return exited(0, ""), nil
	}
	folder, _, err := runSteps(context.Background(), sc.s)
	if err != nil {
		t.Fatal(err)
	}
	rec, raw := record(t, folder, passFirst, "a")
	if want := "Make out/r.xml readable: qory could not read it after the step."; rec.ResultFile.Refused == nil || *rec.ResultFile.Refused != want {
		t.Errorf("result_file %s, want %q", raw, want)
	}
}

func TestSealStepResultsLeavesNoFolderOnAnError(t *testing.T) {
	under := t.TempDir()
	t.Cleanup(func() { makeWritable(under) })
	staging, final := filepath.Join(under, ".staging"), filepath.Join(under, "step-results-1")
	if err := os.Mkdir(staging, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(filepath.Join(staging, "pipe"), 0o600); err != nil {
		t.Fatal(err)
	}
	err := sealStepResults(staging, final)
	if err == nil || !strings.HasPrefix(err.Error(), textStepDisk+"qory could not make the step results read-only.\n") {
		t.Errorf("a pipe: %v", err)
	}
	firstLineFits(t, err)
	if _, err := os.Lstat(final); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a pipe left the results folder: %v", err)
	}
	// A folder with a file at final is not replaced.
	staging = filepath.Join(under, ".staging-2")
	writeIn(t, staging, "source.json", "{}")
	writeIn(t, final, "x", "")
	err = sealStepResults(staging, final)
	if err == nil || !strings.HasPrefix(err.Error(), textStepDisk+"qory could not put the step results in place.\n") {
		t.Errorf("a folder at final: %v", err)
	}
	firstLineFits(t, err)
}

// addWeb adds the further repository example-org/web, at lib/web in each clone, to sc.
func addWeb(sc *stepCase) {
	sc.s.repos = append(sc.s.repos, stepclone.Repository{Name: "example-org/web", Dir: "lib/web",
		Commit: strings.Repeat("b", 40), Source: "/web"})
}

// isInstall reports whether spec is the step container of an install.
func isInstall(spec session.StepSpec) bool {
	return strings.Contains(spec.Name, ", install[")
}

// readFile is the text of rel in the results folder, and whether it exists.
func readFile(t *testing.T, folder, rel string) (string, bool) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(folder, filepath.FromSlash(rel)))
	if errors.Is(err, fs.ErrNotExist) {
		return "", false
	}
	if err != nil {
		t.Fatal(err)
	}
	return string(data), true
}

func TestTheInstallsRunOnceInEachPass(t *testing.T) {
	m := putBackManifest()
	m.Steps[1].ReadOnly = []stepmanifest.Place{{Path: "tests/b.sh"}}
	m.Install = []stepmanifest.Install{{Command: "sh install.sh", Minutes: 4},
		{Repository: "example-org/web", Command: "make deps", Minutes: 5}}
	sc := newStepCase(t, m)
	addWeb(sc)
	sc.clones.files["tests/b.sh"] = "locked\n"
	sc.clones.readOnly = []string{"tests/b.sh"}
	sc.run.do = func(_ context.Context, spec session.StepSpec) (*session.StepResult, error) {
		return exited(0, spec.Name+"\n"), nil
	}
	folder, stops, err := runSteps(context.Background(), sc.s)
	if err != nil || len(stops) != 0 {
		t.Fatalf("runSteps: %v, stops %q", err, stops)
	}
	var names []string
	for _, s := range sc.run.specs {
		names = append(names, s.Name)
	}
	want := []string{"step first, install[0]", "step first, install[1]", "step first/a", "step first/b",
		"step second, install[0]", "step second, install[1]", "step second/b"}
	if !slices.Equal(names, want) {
		t.Fatalf("steps %q, want %q", names, want)
	}
	// Each install has the folder and the binds of first/b, and the install's minutes. first/a
	// locks nothing.
	specs := []session.StepSpec{sc.run.specs[0], sc.run.specs[1], sc.run.specs[3]}
	if n := len(sc.run.specs[2].Mounts); n != 2 {
		t.Errorf("first/a has %d binds, want its home and its output folder", n)
	}
	wantCommands := [][]string{{"/bin/sh", "-c", installInFolder, "sh", stepHome, ".", "sh install.sh"},
		{"/bin/sh", "-c", installInFolder, "sh", stepHome, "lib/web", "make deps"},
		{"/bin/sh", "-c", commandExports + installInFolder, "sh", stepHome, ".", "b"}}
	for i, minutes := range []time.Duration{4, 5, 2} {
		got := specs[i]
		// The step's command binds its output folder too, after the binds of the installs.
		binds := 2
		if i == 2 {
			binds = 3
		}
		if !slices.Equal(got.Command, wantCommands[i]) || got.Timeout != minutes*time.Minute ||
			got.Dir != specs[2].Dir || len(got.Mounts) != binds || !reflect.DeepEqual(got.Mounts[:2], specs[2].Mounts[:2]) ||
			!got.Mounts[0].ReadOnly || got.Image != "" {
			t.Errorf("spec %+v, want %q for %d minutes with the step's folder and binds", got, wantCommands[i], minutes)
		}
	}
	rec, raw := record(t, folder, passFirst, "b")
	wantInstall := `"install":[{"exit":0,"signal":null,"timed_out":false,"ms":1500},` +
		`{"repository":"example-org/web","exit":0,"signal":null,"timed_out":false,"ms":1500}]`
	if !strings.Contains(raw, wantInstall) || !strings.Contains(raw, `"exit":0,"signal":null,"timed_out":false,"limit":null,"oom_killed":false,"ms":1500,`) {
		t.Errorf("result.json %s, want the step's exit and %s", raw, wantInstall)
	}
	if len(rec.ReadOnly) != 1 || rec.ReadOnly[0].Before != sha("locked\n") || rec.ReadOnly[0].After != sha("locked\n") {
		t.Errorf("read_only %+v, want the locked file unchanged", rec.ReadOnly)
	}
	if log, _ := readFile(t, folder, "first/b/install.log"); log != "step first, install[0]\nstep first, install[1]\n" {
		t.Errorf("install.log %q, want the output of both installs", log)
	}
	if log, _ := readFile(t, folder, "first/b/log"); log != "step first/b\n" {
		t.Errorf("log %q, want the step's output alone", log)
	}
	if _, raw := record(t, folder, passSecond, "b"); !strings.Contains(raw, wantInstall) {
		t.Errorf("second/b: result.json %s, want %s", raw, wantInstall)
	}
}

func TestAFailedInstallRunsNoCommand(t *testing.T) {
	for _, c := range []struct {
		name string
		res  session.StepResult
		want string
	}{
		{"exit", session.StepResult{ExitCode: 2}, `"exit":2,"signal":null,"timed_out":false`},
		{"signal", session.StepResult{ExitCode: 137, Signal: 9}, `"exit":null,"signal":9,"timed_out":false`},
		{"its minutes", session.StepResult{ExitCode: 143, Signal: 15, TimedOut: true}, `"exit":null,"signal":15,"timed_out":true`},
		{"its minutes, no exit", session.StepResult{ExitCode: -1, TimedOut: true}, `"exit":null,"signal":null,"timed_out":true`},
		// A command that handles SIGTERM at its minutes and exits 0.
		{"its minutes, exit 0", session.StepResult{ExitCode: 0, TimedOut: true}, `"exit":0,"signal":null,"timed_out":true`},
		{"no exit", session.StepResult{ExitCode: -1}, `"exit":null,"signal":null,"timed_out":false`},
	} {
		t.Run(c.name, func(t *testing.T) {
			m := oneStep(stepmanifest.Place{Path: "tests/a.sh"})
			m.Install = []stepmanifest.Install{{Command: "sh install.sh", Minutes: 1},
				{Repository: "example-org/web", Command: "make deps", Minutes: 1}, {Command: "never", Minutes: 1}}
			sc := newStepCase(t, m)
			addWeb(sc)
			sc.clones.files["tests/a.sh"] = "locked\n"
			sc.clones.readOnly = []string{"tests/a.sh"}
			sc.run.do = func(_ context.Context, spec session.StepSpec) (*session.StepResult, error) {
				if strings.HasSuffix(spec.Name, "install[1]") {
					res := c.res
					res.Output = []byte("failed\n")
					return &res, nil
				}
				return exited(0, "ok\n"), nil
			}
			folder, stops, err := runSteps(context.Background(), sc.s)
			if err != nil || len(stops) != 0 {
				t.Fatalf("runSteps: %v, stops %q", err, stops)
			}
			if len(sc.run.specs) != 2 || !isInstall(sc.run.specs[1]) {
				t.Errorf("ran %d step containers, want the first two installs alone", len(sc.run.specs))
			}
			rec, raw := record(t, folder, passFirst, "a")
			want := `"state":"ran","stop":null,"exit":null,"signal":null,"timed_out":null,"limit":null,"oom_killed":false,"ms":null,` +
				`"install":[{"exit":0,"signal":null,"timed_out":false,"ms":1500},{"repository":"example-org/web",` + c.want + `,"ms":0}],`
			if !strings.Contains(raw, want) || strings.Contains(raw, "result_file") {
				t.Errorf("result.json %s, want %s and no result_file", raw, want)
			}
			if len(rec.ReadOnly) != 1 || rec.ReadOnly[0].Before != sha("locked\n") || rec.ReadOnly[0].After != sha("locked\n") {
				t.Errorf("read_only %+v, want both hashes", rec.ReadOnly)
			}
			for _, name := range []string{"result", "log"} {
				if _, ok := readFile(t, folder, "first/a/"+name); ok {
					t.Errorf("a step whose install failed has %s", name)
				}
			}
			if log, _ := readFile(t, folder, "first/a/install.log"); log != "ok\nfailed\n" {
				t.Errorf("install.log %q, want the output of both installs that ran", log)
			}
		})
	}
}

func TestAnInstallCannotWriteALockedFile(t *testing.T) {
	m := oneStep(stepmanifest.Place{Path: "tests/a.sh"}, stepmanifest.Place{Path: "tests/missing.sh"})
	m.Install = []stepmanifest.Install{{Command: "sh install.sh", Minutes: 1}}
	sc := newStepCase(t, m)
	sc.clones.files["tests/a.sh"] = "locked\n"
	sc.clones.readOnly = []string{"tests/a.sh", "tests/missing.sh"}
	sc.run.do = func(_ context.Context, spec session.StepSpec) (*session.StepResult, error) {
		if !isInstall(spec) {
			t.Errorf("the step's command ran after a failed install")
			return exited(0, ""), nil
		}
		// The fake writes each place unless the spec binds it read-only, as the engine would.
		refused := false
		for _, rel := range []string{"tests/a.sh", "tests/missing.sh"} {
			p := filepath.Join(spec.Dir, filepath.FromSlash(rel))
			if slices.ContainsFunc(spec.Mounts, func(m wall.Mount) bool { return m.Path == p && m.ReadOnly }) {
				refused = true
				continue
			}
			writeIn(t, spec.Dir, rel, "changed\n")
		}
		if refused {
			return exited(1, "sh: can't create tests/a.sh: Read-only file system\n"), nil
		}
		return exited(0, ""), nil
	}
	folder, _, err := runSteps(context.Background(), sc.s)
	if err != nil {
		t.Fatal(err)
	}
	rec, raw := record(t, folder, passFirst, "a")
	want := []stepPlaceHash{
		{Path: "tests/a.sh", Before: sha("locked\n"), After: sha("locked\n")},
		{Path: "tests/missing.sh", Before: "", After: sha("changed\n")},
	}
	if !reflect.DeepEqual(rec.ReadOnly, want) || !strings.Contains(raw, `"install":[{"exit":1,`) {
		t.Errorf("result.json %s, want the failed install and read_only %+v", raw, want)
	}
}

func TestAnInstallOfAFurtherRepositoryRunsInItsFolder(t *testing.T) {
	// A folder named -, which cd -- - reads as $OLDPWD, and a folder whose name a folder of
	// $CDPATH has too.
	for _, c := range []struct {
		name, dir string
		cdpath    bool
	}{{"a folder", "lib/web", false}, {"a folder named -", "-", false}, {"a folder in CDPATH", "lib", true}} {
		t.Run(c.name, func(t *testing.T) {
			m := oneStep()
			m.Install = []stepmanifest.Install{{Repository: "example-org/web", Command: `echo "it's here" > installed`, Minutes: 1}}
			sc := newStepCase(t, m)
			sc.s.repos = append(sc.s.repos, stepclone.Repository{Name: "example-org/web", Dir: c.dir,
				Commit: strings.Repeat("b", 40), Source: "/web"})
			sc.clones.files[c.dir+"/go.mod"] = "module web\n"
			home := t.TempDir()
			// The test's command gets only these variables, none from this process.
			env := []string{"HOME=" + home, "XDG_CONFIG_HOME=" + filepath.Join(home, "config"),
				"XDG_CACHE_HOME=" + filepath.Join(home, "cache"), "XDG_DATA_HOME=" + filepath.Join(home, "data"),
				"XDG_STATE_HOME=" + filepath.Join(home, "state")}
			cdpath := filepath.Join(home, "cdpath")
			if c.cdpath {
				if err := os.MkdirAll(filepath.Join(cdpath, c.dir), 0o755); err != nil {
					t.Fatal(err)
				}
				env = append(env, "CDPATH="+cdpath)
			}
			sc.run.do = func(_ context.Context, spec session.StepSpec) (*session.StepResult, error) {
				if !isInstall(spec) {
					if got, err := os.ReadFile(filepath.Join(spec.Dir, c.dir, "installed")); err != nil || string(got) != "it's here\n" {
						t.Errorf("%s/installed %q, %v, want the install's output", c.dir, got, err)
					}
					if _, err := os.Lstat(filepath.Join(spec.Dir, "installed")); !errors.Is(err, fs.ErrNotExist) {
						t.Errorf("the install wrote the run's repository: %v", err)
					}
					return exited(0, ""), nil
				}
				// The fake runs the command with this machine's shell in the step's folder.
				cmd := exec.Command(spec.Command[0], spec.Command[1:]...)
				cmd.Dir, cmd.Env = spec.Dir, env
				out, err := cmd.CombinedOutput()
				if err != nil {
					t.Errorf("the install failed: %v, %q", err, out)
				}
				return exited(0, string(out)), nil
			}
			folder, _, err := runSteps(context.Background(), sc.s)
			if err != nil {
				t.Fatal(err)
			}
			if _, raw := record(t, folder, passFirst, "a"); !strings.Contains(raw, `"install":[{"repository":"example-org/web","exit":0,`) {
				t.Errorf("result.json %s, want the install of example-org/web", raw)
			}
			if log, _ := readFile(t, folder, "first/a/install.log"); log != "" {
				t.Errorf("install.log %q, want no output of cd", log)
			}
			if _, err := os.Lstat(filepath.Join(cdpath, c.dir, "installed")); !errors.Is(err, fs.ErrNotExist) {
				t.Errorf("the install ran in the folder of CDPATH: %v", err)
			}
			if len(sc.run.specs) != 2 {
				t.Errorf("ran %d step containers, want the install and the step", len(sc.run.specs))
			}
		})
	}
}

func TestAStepOfAFurtherRepositoryRunsInItsFolder(t *testing.T) {
	m := oneStep()
	m.Steps[0].Repository = "example-org/web"
	m.Steps[0].Command = `printf '<testsuite name="web"/>' > out/r.xml && pwd -P > where`
	sc := newStepCase(t, m)
	addWeb(sc)
	sc.clones.files["lib/web/out/.keep"] = ""
	// The run's repository has a file at the same path, which is not the step's result.
	sc.clones.files["out/r.xml"] = `<testsuite name="run"/>`
	home := t.TempDir()
	// The test's command gets only these variables, none from this process.
	env := []string{"HOME=" + home, "XDG_CONFIG_HOME=" + filepath.Join(home, "config"),
		"XDG_CACHE_HOME=" + filepath.Join(home, "cache"), "XDG_DATA_HOME=" + filepath.Join(home, "data"),
		"XDG_STATE_HOME=" + filepath.Join(home, "state")}
	clones, err := filepath.EvalSymlinks(sc.s.clonesDir)
	if err != nil {
		t.Fatal(err)
	}
	sc.run.do = func(_ context.Context, spec session.StepSpec) (*session.StepResult, error) {
		want := []string{"/bin/sh", "-c", commandExports + installInFolder, "sh", stepHome, "lib/web", m.Steps[0].Command}
		if !slices.Equal(spec.Command, want) || spec.Dir != filepath.Join(clones, "first-a") {
			t.Errorf("command %q in %s, want %q in the clone's top", spec.Command, spec.Dir, want)
		}
		// The fake runs the command with this machine's shell in the step's folder.
		cmd := exec.Command(spec.Command[0], spec.Command[1:]...)
		cmd.Dir, cmd.Env = spec.Dir, env
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Errorf("the step failed: %v, %q", err, out)
		}
		where, err := os.ReadFile(filepath.Join(spec.Dir, "lib", "web", "where"))
		if got := strings.TrimSpace(string(where)); err != nil || got != filepath.Join(spec.Dir, "lib", "web") {
			t.Errorf("the step ran in %q, %v, want lib/web of the clone", got, err)
		}
		return exited(0, string(out)), nil
	}
	folder, stops, err := runSteps(context.Background(), sc.s)
	if err != nil || len(stops) != 0 {
		t.Fatalf("runSteps: %v, stops %q", err, stops)
	}
	rec, raw := record(t, folder, passFirst, "a")
	if got, _ := readFile(t, folder, "first/a/result"); got != `<testsuite name="web"/>` ||
		rec.ResultFile == nil || rec.ResultFile.SHA256 == nil || *rec.ResultFile.SHA256 != sha(`<testsuite name="web"/>`) {
		t.Errorf("result %q and result.json %s, want the file of lib/web", got, raw)
	}
}

func TestAStepOfTheRunsRepositoryByNameRunsAtTheTop(t *testing.T) {
	m := oneStep()
	m.Steps[0].Repository = "example-org/app"
	sc := newStepCase(t, m)
	sc.s.repos[0].Name = "example-org/app"
	addWeb(sc)
	sc.run.do = func(_ context.Context, spec session.StepSpec) (*session.StepResult, error) {
		writeIn(t, spec.Dir, "out/r.xml", "<testsuite/>")
		return exited(0, ""), nil
	}
	folder, _, err := runSteps(context.Background(), sc.s)
	if err != nil {
		t.Fatal(err)
	}
	if len(sc.run.specs) != 1 || !slices.Equal(sc.run.specs[0].Command, []string{"/bin/sh", "-c", commandExports + installInFolder, "sh", stepHome, ".", "make test"}) {
		t.Errorf("specs %+v, want make test at the clone's top", sc.run.specs)
	}
	if got, _ := readFile(t, folder, "first/a/result"); got != "<testsuite/>" {
		t.Errorf("result %q, want the file at the clone's top", got)
	}
}

func TestAStepOfAnUnknownRepositoryIsAnError(t *testing.T) {
	m := oneStep()
	m.Steps[0].Repository = "example-org/none"
	sc := newStepCase(t, m)
	_, _, err := runSteps(context.Background(), sc.s)
	if err == nil || err.Error() != textStepBug+"a step has no repository.\nThe repository is example-org/none." {
		t.Errorf("runSteps: %v, want the bug line", err)
	}
	if len(sc.run.specs) != 0 || len(sc.clones.made) != 0 {
		t.Errorf("made %d clones and ran %d step containers, want none", len(sc.clones.made), len(sc.run.specs))
	}
	firstLineFits(t, err)
}

func TestAResultFileOutsideItsRepositoryIsRefused(t *testing.T) {
	dir := t.TempDir()
	writeIn(t, dir, "x", "top")
	writeIn(t, dir, "lib/x", "lib")
	writeIn(t, dir, "lib/web/r.xml", "web")
	if err := os.Symlink("web", filepath.Join(dir, "lib", "link")); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name, repo, rel, refused string
		present                  bool
	}{
		{"up to the clone's top", "lib/web", "../../x", textResultOut, false},
		{"up to the folder above", "lib/web", "../x", textResultOut, false},
		{"down and up", "lib/web", "a/../../x", textResultOut, false},
		{"absolute", "lib/web", "/x", textResultOut, false},
		{"up from the run's repository", ".", "../x", textResultOut, false},
		{"a link at the repository's folder", "lib/link", "r.xml", textResultLink, true},
		{"in the folder", "lib/web", "r.xml", "", true},
	} {
		t.Run(c.name, func(t *testing.T) {
			dst := filepath.Join(t.TempDir(), "result")
			got, err := copyResultFile(dir, c.repo, c.rel, dst)
			if err != nil {
				t.Fatal(err)
			}
			refused := ""
			if got.Refused != nil {
				refused = *got.Refused
			}
			if want := fmt.Sprintf(c.refused, stepText(c.rel)); c.refused == "" && refused != "" || c.refused != "" && refused != want || got.Present != c.present {
				t.Errorf("result_file %+v, refused %q, want present %v and refused %q", got, refused, c.present, want)
			}
			data, err := os.ReadFile(dst)
			if c.refused != "" && !errors.Is(err, fs.ErrNotExist) || c.refused == "" && string(data) != "web" {
				t.Errorf("copied %q, %v", data, err)
			}
		})
	}
}

func TestTheTimeLimitDuringAnInstall(t *testing.T) {
	for _, started := range []bool{true, false} {
		m := putBackManifest()
		m.Install = []stepmanifest.Install{{Command: "sh install.sh", Minutes: 1}}
		sc := newStepCase(t, m)
		ctx := newLimitCtx()
		sc.run.do = func(context.Context, session.StepSpec) (*session.StepResult, error) {
			ctx.end()
			if started {
				return exited(-1, "partial\n"), context.DeadlineExceeded
			}
			return nil, context.DeadlineExceeded
		}
		folder, stops, err := runSteps(ctx, sc.s)
		if err != nil {
			t.Fatal(err)
		}
		if len(sc.run.specs) != 1 || !isInstall(sc.run.specs[0]) {
			t.Errorf("started %v: %d step containers, want the install alone", started, len(sc.run.specs))
		}
		want := []string{textStepTimeBefore, textStepTimeBefore, textStepTimeBefore}
		if started {
			want[0] = textStepTimeDuring
		}
		if !slices.Equal(stopLines(stops), want) {
			t.Errorf("started %v: stops %q, want %q", started, stops, want)
		}
		if rec, raw := record(t, folder, passFirst, "a"); rec.State != "stopped" || !strings.Contains(raw, `"install":[]`) {
			t.Errorf("started %v: first/a %s, want the time stop", started, raw)
		}
		if log, ok := readFile(t, folder, "first/a/install.log"); ok != started || ok && log != "partial\n" {
			t.Errorf("started %v: install.log %q, %v", started, log, ok)
		}
		if _, ok := readFile(t, folder, "first/a/log"); ok {
			t.Errorf("started %v: the step's command has a log", started)
		}
	}
	// After an install of the step ended, the step has started, even when the next
	// container does not: between two installs, and before the command.
	for _, installs := range []int{2, 1} {
		m := putBackManifest()
		for range installs {
			m.Install = append(m.Install, stepmanifest.Install{Command: "sh install.sh", Minutes: 1})
		}
		sc := newStepCase(t, m)
		ctx := newLimitCtx()
		sc.run.do = func(_ context.Context, spec session.StepSpec) (*session.StepResult, error) {
			if spec.Name == "step first, install[0]" {
				return exited(0, "first\n"), nil
			}
			ctx.end()
			return nil, context.DeadlineExceeded
		}
		folder, stops, err := runSteps(ctx, sc.s)
		if err != nil {
			t.Fatal(err)
		}
		if len(sc.run.specs) != 2 {
			t.Errorf("%d installs: %d step containers, want 2", installs, len(sc.run.specs))
		}
		if want := []string{textStepTimeDuring, textStepTimeBefore, textStepTimeBefore}; !slices.Equal(stopLines(stops), want) {
			t.Errorf("%d installs: stops %q, want %q", installs, stops, want)
		}
		if log, _ := readFile(t, folder, "first/a/install.log"); log != "first\n" {
			t.Errorf("%d installs: install.log %q, want the first install's output", installs, log)
		}
		if _, ok := readFile(t, folder, "first/a/log"); ok {
			t.Errorf("%d installs: the step's command has a log", installs)
		}
	}
}

func TestAnInstallErrorStopsTheSteps(t *testing.T) {
	m := oneStep()
	m.Install = []stepmanifest.Install{{Command: "sh install.sh", Minutes: 1}}
	// A kept container after the time limit, and no result with no error.
	for name, do := range map[string]func(*limitCtx) (*session.StepResult, error){
		"kept": func(ctx *limitCtx) (*session.StepResult, error) {
			ctx.end()
			return exited(-1, ""), wall.ContainerKeptError(errors.New("docker rm failed"))
		},
		"no result": func(*limitCtx) (*session.StepResult, error) { return nil, nil },
	} {
		sc := newStepCase(t, m)
		ctx := newLimitCtx()
		sc.run.do = func(context.Context, session.StepSpec) (*session.StepResult, error) { return do(ctx) }
		folder, _, err := runSteps(ctx, sc.s)
		if err == nil || folder != "" || len(sc.run.specs) != 1 {
			t.Errorf("%s: %q, %v, want an error after the install", name, folder, err)
		}
		if name == "no result" && (err == nil || err.Error() != textStepBug+"an install ended with no result.") {
			t.Errorf("%s: %v, want the bug line", name, err)
		}
		if name == "kept" && !errors.Is(err, wall.ErrContainerKept) {
			t.Errorf("%s: %v, want the kept container's error", name, err)
		}
		firstLineFits(t, err)
		if entries, err := os.ReadDir(sc.s.under); err != nil || len(entries) != 0 {
			t.Errorf("%s: %s has %v (%v), want nothing", name, sc.s.under, entries, err)
		}
	}
	// An install of a repository that the run lacks runs nothing.
	m.Install[0].Repository = "example-org/none"
	sc := newStepCase(t, m)
	_, _, err := runSteps(context.Background(), sc.s)
	if want := textStepBug + "an install has no repository.\nThe repository is example-org/none."; err == nil ||
		err.Error() != want || len(sc.run.specs) != 0 {
		t.Errorf("no repository: %v, want %q", err, want)
	}
	firstLineFits(t, err)
}

func TestTheInstallLogIsCutAt1MiBAndMasked(t *testing.T) {
	masked := "token ***\n"
	rest := strings.Repeat("x", maxInstallLog-len(masked))
	for _, c := range []struct {
		name    string
		outputs []string
		cut     bool
		want    string
	}{
		{"at the limit", []string{masked, rest}, false, masked + rest},
		{"past the limit", []string{masked, rest + "yz"}, false, masked + rest + "\n" + textInstallLogCut + "\n"},
		{"past it by a later install", []string{masked, rest, "z\n"}, false, masked + rest + "\n" + textInstallLogCut + "\n"},
		{"cut by Forager", []string{masked, "x"}, true, masked + "x\n" + textInstallLogCut + "\n"},
	} {
		t.Run(c.name, func(t *testing.T) {
			m := oneStep()
			for range c.outputs {
				m.Install = append(m.Install, stepmanifest.Install{Command: "sh install.sh", Minutes: 1})
			}
			sc := newStepCase(t, m)
			n := 0
			sc.run.do = func(_ context.Context, spec session.StepSpec) (*session.StepResult, error) {
				if !isInstall(spec) {
					return exited(0, ""), nil
				}
				res := exited(0, c.outputs[n])
				res.OutputCut = c.cut && n == len(c.outputs)-1
				n++
				return res, nil
			}
			folder, _, err := runSteps(context.Background(), sc.s)
			if err != nil {
				t.Fatal(err)
			}
			if log, _ := readFile(t, folder, "first/a/install.log"); log != c.want {
				t.Errorf("install.log has %d bytes, want %d", len(log), len(c.want))
			}
		})
	}
}

// TestAStepReadsTheInputsReadOnly runs a step of a manifest with an install and the inputs
// demo-script: the step's command gets the type's folder of the launch snapshot read-only
// at /run/qory/inputs/demo-script, and QORY_STEP_INPUTS; the install gets neither.
func TestAStepReadsTheInputsReadOnly(t *testing.T) {
	m := oneStep()
	m.Inputs = []string{"demo-script"}
	m.Install = []stepmanifest.Install{{Command: "sh install.sh", Minutes: 1}}
	sc := newStepCase(t, m)
	sc.s.snapshot = t.TempDir()
	writeIn(t, sc.s.snapshot, "demo-script/main/v2/script.md", "# Demo\n")
	if _, stops, err := runSteps(context.Background(), sc.s); err != nil || len(stops) != 0 {
		t.Fatalf("runSteps: %v, stops %q", err, stops)
	}
	if len(sc.run.specs) != 2 {
		t.Fatalf("%d step containers, want an install and the command", len(sc.run.specs))
	}
	install, command := sc.run.specs[0], sc.run.specs[1]
	input := wall.Mount{Path: filepath.Join(sc.s.snapshot, "demo-script"), Target: "/run/qory/inputs/demo-script", ReadOnly: true}
	if !slices.Contains(command.Mounts, input) {
		t.Errorf("the command's mounts %+v lack %+v", command.Mounts, input)
	}
	if !strings.Contains(command.Command[2], "QORY_STEP_INPUTS=/run/qory/inputs ") {
		t.Errorf("the command's shell text %q does not set QORY_STEP_INPUTS", command.Command[2])
	}
	if slices.Contains(install.Mounts, input) || install.Command[2] != installInFolder {
		t.Errorf("the install got the inputs: %+v, %q", install.Mounts, install.Command[2])
	}
}

// TestOnlyAStepWithHarnessGetsTheHarnessHome runs two steps with an install: the command
// of the step with harness gets the session's harness home read-only at
// /opt/qory/harness and as its HarnessHome; its installs and the other step get neither.
func TestOnlyAStepWithHarnessGetsTheHarnessHome(t *testing.T) {
	m := oneStep()
	m.Steps = append(m.Steps, stepmanifest.Step{ID: "film", Command: "sh /opt/qory/harness/film.sh",
		ResultFile: "out/film.json", Minutes: 3, ReadOnly: []stepmanifest.Place{}, Harness: true})
	m.Install = []stepmanifest.Install{{Command: "sh install.sh", Minutes: 1}}
	sc := newStepCase(t, m)
	sc.s.spec.HarnessHome = t.TempDir()
	if _, stops, err := runSteps(context.Background(), sc.s); err != nil || len(stops) != 0 {
		t.Fatalf("runSteps: %v, stops %q", err, stops)
	}
	if len(sc.run.specs) != 3 {
		t.Fatalf("%d step containers, want an install and the two commands", len(sc.run.specs))
	}
	harness := wall.Mount{Path: sc.s.spec.HarnessHome, Target: "/opt/qory/harness", ReadOnly: true}
	for _, spec := range sc.run.specs {
		bound := slices.ContainsFunc(spec.Mounts, func(m wall.Mount) bool { return m.Target == harness.Target })
		if spec.Name == "step first/film" {
			if !slices.Contains(spec.Mounts, harness) || spec.HarnessHome != harness.Path {
				t.Errorf("%s has mounts %+v and HarnessHome %q, want %+v and its path", spec.Name, spec.Mounts, spec.HarnessHome, harness)
			}
			continue
		}
		if bound || spec.HarnessHome != "" {
			t.Errorf("%s has mounts %+v and HarnessHome %q, want no harness home", spec.Name, spec.Mounts, spec.HarnessHome)
		}
	}
}

// TestOnlyAStepWithVariablesGetsTheListedVariables runs two steps with an install. The
// command of the step with variables gets the variables of the session's SetupEnv that the
// JSON files directly in the inputs' version folders list, across files and types, each
// once; a listed name that SetupEnv lacks is left out. Its installs and the other step get
// none, nor does a name listed only in a file that is not JSON or lies in a subfolder.
func TestOnlyAStepWithVariablesGetsTheListedVariables(t *testing.T) {
	m := oneStep()
	m.Steps = append(m.Steps, stepmanifest.Step{ID: "film", Command: "sh checks/film.sh",
		ResultFile: "out/film.json", Minutes: 3, ReadOnly: []stepmanifest.Place{}, Variables: true})
	m.Inputs = []string{"demo-script", "design-spec"}
	m.Install = []stepmanifest.Install{{Command: "sh install.sh", Minutes: 1}}
	sc := newStepCase(t, m)
	sc.s.snapshot = t.TempDir()
	writeIn(t, sc.s.snapshot, "demo-script/main/v2/agent.json", `{"variables": ["AGENT_TOKEN", "SHARED_KEY"]}`)
	writeIn(t, sc.s.snapshot, "demo-script/main/v2/script.json", `{"title": "Demo"}`)
	writeIn(t, sc.s.snapshot, "demo-script/main/v2/notes.txt", `{"variables": ["IN_TEXT"]}`)
	writeIn(t, sc.s.snapshot, "demo-script/main/v2/deeper/more.json", `{"variables": ["IN_SUBFOLDER"]}`)
	writeIn(t, sc.s.snapshot, "design-spec/main/v1/spec.json", `{"variables": ["SHARED_KEY", "NOT_IN_RUN", "DESIGN_KEY"]}`)
	sc.run.env = []string{"PATH=/usr/bin", "AGENT_TOKEN=token-1", "DESIGN_KEY=key-2", "SHARED_KEY=key-3",
		"IN_TEXT=text-4", "IN_SUBFOLDER=sub-5"}
	if _, stops, err := runSteps(context.Background(), sc.s); err != nil || len(stops) != 0 {
		t.Fatalf("runSteps: %v, stops %q", err, stops)
	}
	if len(sc.run.specs) != 3 {
		t.Fatalf("%d step containers, want an install and the two commands", len(sc.run.specs))
	}
	want := []string{"AGENT_TOKEN=token-1", "DESIGN_KEY=key-2", "SHARED_KEY=key-3"}
	for _, spec := range sc.run.specs {
		if spec.Name == "step first/film" {
			if !slices.Equal(spec.Env, want) {
				t.Errorf("%s has Env %q, want %q", spec.Name, spec.Env, want)
			}
			continue
		}
		if spec.Env != nil {
			t.Errorf("%s has Env %q, want none", spec.Name, spec.Env)
		}
	}
}

// TestMalformedVariablesStopTheStep runs a step with variables whose input file has a
// top-level variables that is not an array of variable names, or makes the names more than
// 32: no step container runs, and the step stops with the fix line that has the file.
func TestMalformedVariablesStopTheStep(t *testing.T) {
	var many []string
	for i := range 20 {
		many = append(many, fmt.Sprintf(`"FIRST_%d"`, i))
	}
	var more []string
	for i := range 13 {
		more = append(more, fmt.Sprintf(`"SECOND_%d"`, i))
	}
	cases := []struct {
		name  string
		files map[string]string
		file  string
	}{
		{"a string", map[string]string{"agent-variables.json": `{"variables": "AGENT_TOKEN"}`}, "agent-variables.json"},
		{"null", map[string]string{"agent-variables.json": `{"variables": null}`}, "agent-variables.json"},
		{"an object", map[string]string{"agent-variables.json": `{"variables": {"AGENT_TOKEN": true}}`}, "agent-variables.json"},
		{"a number entry", map[string]string{"agent-variables.json": `{"variables": [1]}`}, "agent-variables.json"},
		{"an entry that is no name", map[string]string{"agent-variables.json": `{"variables": ["AGENT-TOKEN"]}`}, "agent-variables.json"},
		{"an empty entry", map[string]string{"agent-variables.json": `{"variables": [""]}`}, "agent-variables.json"},
		{"over 32 names", map[string]string{
			"a.json": `{"variables": [` + strings.Join(many, ", ") + `]}`,
			"b.json": `{"variables": [` + strings.Join(more, ", ") + `]}`,
		}, "b.json"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			m := oneStep()
			m.Steps[0].Variables = true
			m.Inputs = []string{"demo-script"}
			sc := newStepCase(t, m)
			sc.s.snapshot = t.TempDir()
			for name, text := range c.files {
				writeIn(t, sc.s.snapshot, "demo-script/main/v2/"+name, text)
			}
			sc.run.env = []string{"AGENT_TOKEN=token-1"}
			folder, stops, err := runSteps(context.Background(), sc.s)
			if err != nil {
				t.Fatal(err)
			}
			line := "Fix `variables` in demo-script/main/v2/" + c.file + ": list at most 32 variable names."
			if len(sc.run.specs) != 0 || !slices.Equal(stopLines(stops), []string{line}) {
				t.Errorf("ran %d step containers with stops %q, want none and %q", len(sc.run.specs), stops, line)
			}
			if rec, raw := record(t, folder, "first", "a"); rec.State != "stopped" || rec.Stop == nil || *rec.Stop != line {
				t.Errorf("result.json %s, want the line", raw)
			}
		})
	}
}

// TestThirtyTwoVariablesRun runs a step with variables whose input files list 32 names, one
// of them twice: the step runs.
func TestThirtyTwoVariablesRun(t *testing.T) {
	var names []string
	for i := range 32 {
		names = append(names, fmt.Sprintf(`"NAME_%d"`, i))
	}
	m := oneStep()
	m.Steps[0].Variables = true
	m.Inputs = []string{"demo-script"}
	sc := newStepCase(t, m)
	sc.s.snapshot = t.TempDir()
	writeIn(t, sc.s.snapshot, "demo-script/main/v2/a.json", `{"variables": [`+strings.Join(names, ", ")+`]}`)
	writeIn(t, sc.s.snapshot, "demo-script/main/v2/b.json", `{"variables": ["NAME_0"]}`)
	sc.run.env = []string{"NAME_0=zero"}
	if _, stops, err := runSteps(context.Background(), sc.s); err != nil || len(stops) != 0 {
		t.Fatalf("runSteps: %v, stops %q", err, stops)
	}
	if len(sc.run.specs) != 1 || !slices.Equal(sc.run.specs[0].Env, []string{"NAME_0=zero"}) {
		t.Errorf("step containers %+v, want the command with NAME_0", sc.run.specs)
	}
}

// TestAMissingInputTypeStopsEachStep runs a manifest whose inputs name a type that the
// launch snapshot lacks: no step runs, and each step of both passes stops with the line
// that has the type.
func TestAMissingInputTypeStopsEachStep(t *testing.T) {
	m := putBackManifest()
	m.Inputs = []string{"demo-script", "design-spec"}
	sc := newStepCase(t, m)
	sc.s.snapshot = t.TempDir()
	writeIn(t, sc.s.snapshot, "demo-script/main/v1/script.md", "# Demo\n")
	folder, stops, err := runSteps(context.Background(), sc.s)
	if err != nil {
		t.Fatal(err)
	}
	const line = "Have an earlier stage push design-spec: the steps read it."
	if len(sc.run.specs) != 0 || !slices.Equal(stopLines(stops), []string{line, line, line}) {
		t.Errorf("ran %d steps with stops %q, want none and the line for each step", len(sc.run.specs), stops)
	}
	for _, p := range []string{"first/a", "first/b", "second/b"} {
		pass, id, _ := strings.Cut(p, "/")
		if rec, raw := record(t, folder, pass, id); rec.State != "stopped" || rec.Stop == nil || *rec.Stop != line {
			t.Errorf("%s: result.json %s, want the line", p, raw)
		}
	}
	if len(sc.clones.made) != 0 {
		t.Errorf("clones %q, want none", sc.clones.made)
	}
}

// outputOf is the folder that spec binds at /run/qory/output, "" for none.
func outputOf(spec session.StepSpec) string {
	for _, m := range spec.Mounts {
		if m.Target == "/run/qory/output" && !m.ReadOnly {
			return m.Path
		}
	}
	return ""
}

// TestAStepsOutputIsCopied runs a step whose command writes files and a folder to its
// output folder: the step's results have them in output/, and result.json has
// output_refused null.
func TestAStepsOutputIsCopied(t *testing.T) {
	sc := newStepCase(t, oneStep())
	sc.run.do = func(_ context.Context, spec session.StepSpec) (*session.StepResult, error) {
		out := outputOf(spec)
		if out == "" {
			t.Fatalf("%s binds no output folder: %+v", spec.Name, spec.Mounts)
		}
		writeIn(t, out, "film.mp4", "film")
		writeIn(t, out, "frames/001.png", "frame")
		if err := os.Mkdir(filepath.Join(out, "empty"), 0o755); err != nil {
			t.Fatal(err)
		}
		return exited(0, ""), nil
	}
	folder, stops, err := runSteps(context.Background(), sc.s)
	if err != nil || len(stops) != 0 {
		t.Fatalf("runSteps: %v, stops %q", err, stops)
	}
	for rel, want := range map[string]string{"first/a/output/film.mp4": "film", "first/a/output/frames/001.png": "frame"} {
		if got, ok := readFile(t, folder, rel); !ok || got != want {
			t.Errorf("%s is %q (%v), want %q", rel, got, ok, want)
		}
	}
	if info, err := os.Lstat(filepath.Join(folder, "first", "a", "output", "empty")); err != nil || !info.IsDir() {
		t.Errorf("the empty folder was not copied: %v", err)
	}
	if rec, raw := record(t, folder, passFirst, "a"); rec.OutputRefused != nil || !strings.Contains(raw, `"output_refused":null`) {
		t.Errorf("result.json %s, want output_refused null", raw)
	}
}

// TestAnOutputLinkOrPipeIsRefused runs a step whose output folder has an entry other than a
// folder or a regular file: the results have no output/ for the step, result.json has the
// refusal, and the run goes on.
func TestAnOutputLinkOrPipeIsRefused(t *testing.T) {
	for _, c := range []struct {
		name string
		make func(t *testing.T, out string)
	}{
		{"a link to a file", func(t *testing.T, out string) {
			writeIn(t, out, "a.txt", "a")
			if err := os.Symlink("a.txt", filepath.Join(out, "b.txt")); err != nil {
				t.Fatal(err)
			}
		}},
		{"a link to a folder outside", func(t *testing.T, out string) {
			if err := os.Symlink(t.TempDir(), filepath.Join(out, "frames")); err != nil {
				t.Fatal(err)
			}
		}},
		{"a pipe in a folder", func(t *testing.T, out string) {
			writeIn(t, out, "frames/001.png", "frame")
			if err := syscall.Mkfifo(filepath.Join(out, "frames", "pipe"), 0o600); err != nil {
				t.Fatal(err)
			}
		}},
		{"a file that cannot be read", func(t *testing.T, out string) {
			writeIn(t, out, "secret.txt", "x")
			if err := os.Chmod(filepath.Join(out, "secret.txt"), 0); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			if c.name == "a file that cannot be read" && os.Geteuid() == 0 {
				t.Skip("root reads every file")
			}
			sc := newStepCase(t, oneStep())
			sc.run.do = func(_ context.Context, spec session.StepSpec) (*session.StepResult, error) {
				c.make(t, outputOf(spec))
				return exited(0, ""), nil
			}
			folder, _, err := runSteps(context.Background(), sc.s)
			if err != nil {
				t.Fatal(err)
			}
			rec, raw := record(t, folder, passFirst, "a")
			if rec.State != "ran" || rec.OutputRefused == nil || *rec.OutputRefused != textOutputType {
				t.Errorf("result.json %s, want the refusal %q", raw, textOutputType)
			}
			if _, err := os.Lstat(filepath.Join(folder, "first", "a", "output")); !errors.Is(err, fs.ErrNotExist) {
				t.Errorf("a refused output folder was copied: %v", err)
			}
			if left, err := os.ReadDir(sc.s.clonesDir); err != nil || len(left) != 0 {
				t.Errorf("the clones' folder has %v after the step, %v, want nothing", left, err)
			}
		})
	}
}

// TestTheOutputBoundsOfAStepAndTheRun runs three steps with bounds of 10 bytes a step and
// 15 a run: first/a writes 11 bytes in two files and is refused for the step's bound;
// first/b writes 10 and is copied; second/b writes 6, more than the 5 left of the run, and
// is refused for the run's bound.
func TestTheOutputBoundsOfAStepAndTheRun(t *testing.T) {
	step, run := maxStepOutput, maxRunOutput
	t.Cleanup(func() { maxStepOutput, maxRunOutput = step, run })
	maxStepOutput, maxRunOutput = 10, 15
	sc := newStepCase(t, putBackManifest())
	written := map[string][]string{"step first/a": {"123456", "12345"}, "step first/b": {"1234567890"}, "step second/b": {"123456"}}
	sc.run.do = func(_ context.Context, spec session.StepSpec) (*session.StepResult, error) {
		for i, text := range written[spec.Name] {
			writeIn(t, outputOf(spec), fmt.Sprintf("part/%d", i), text)
		}
		return exited(0, ""), nil
	}
	folder, _, err := runSteps(context.Background(), sc.s)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		pass, id, refused string
	}{{passFirst, "a", textOutputStep}, {passFirst, "b", ""}, {passSecond, "b", textOutputRun}} {
		rec, raw := record(t, folder, c.pass, c.id)
		_, statErr := os.Lstat(filepath.Join(folder, c.pass, c.id, "output"))
		if c.refused == "" {
			if rec.OutputRefused != nil || statErr != nil {
				t.Errorf("%s/%s: result.json %s and %v, want the output copied", c.pass, c.id, raw, statErr)
			}
			continue
		}
		if rec.OutputRefused == nil || *rec.OutputRefused != c.refused || !errors.Is(statErr, fs.ErrNotExist) {
			t.Errorf("%s/%s: result.json %s and %v, want %q and no output", c.pass, c.id, raw, statErr, c.refused)
		}
	}
}
