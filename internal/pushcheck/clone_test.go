package pushcheck_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/qoryai/qory/internal/compose"
	"github.com/qoryai/qory/internal/pushcheck"
	"github.com/qoryai/qory/internal/runapi"
)

// The clone tests' working folder, as qory.start_commits has it, and the test file of the
// session's commit.
const (
	workFolder = "/work/repo"
	testFile   = "tests/orders.check.cjs"
	committed  = "test('orders', () => assert.equal(total(), 3))\n"
)

// mountSource is the source of the mount at dst of e's last create, and whether it is
// read-only; "" for none. e.mounts has the mounts of every create, so the last one wins.
func mountSource(e *engine, dst string) (string, bool) {
	for _, m := range slices.Backward(e.mounts) {
		if strings.Contains(m+",", ",dst="+dst+",") {
			return strings.TrimPrefix(strings.Split(m, ",")[1], "src="), strings.HasSuffix(m, ",readonly")
		}
	}
	return "", false
}

// lockFixture is a fixture with a push check of acceptance-lock, the run's inputs.json, and
// a Clone that clones the session's commit, a folder with [testFile], for that type alone.
// Its engine runs a stand-in of the harness's gate: the lock passes when each of its files
// has the SHA-256 of that file in the clone that the inputs copy points the working folder
// to, read-only. cloned counts the clones.
func lockFixture(t *testing.T) (f *fixture, cloned *int) {
	t.Helper()
	f = newFixture(t, "#!/usr/bin/env node")
	f.c.Checks = append(f.c.Checks, compose.PushCheck{Type: "acceptance-lock", Module: "core", Command: []string{f.program, "push", "acceptance-lock"}})
	inputs := filepath.Join(t.TempDir(), "inputs.json")
	data := `{"qory":{"start_commits":[{"path":"` + workFolder + `","commit":"abc"}],"start_artifacts":"/in/start-artifacts"}}`
	if err := os.WriteFile(inputs, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	f.c.Inputs, f.c.InputsData = inputs, []byte(data)
	cloned = new(int)
	f.c.Clone = func(_ context.Context, artifactType, at string) (string, error) {
		if artifactType != "acceptance-lock" {
			return "", nil
		}
		*cloned++
		if err := os.MkdirAll(filepath.Join(at, "tests"), 0o700); err != nil {
			return "", err
		}
		return workFolder, os.WriteFile(filepath.Join(at, testFile), []byte(committed), 0o600)
	}
	f.e.start = func(_ context.Context, stdout, _ io.Writer) error {
		gate := func() string {
			clone, readOnly := mountSource(f.e, pushcheck.CloneDir)
			if clone == "" || !readOnly {
				return "the clone is not mounted read-only"
			}
			copied, _ := mountSource(f.e, inputs)
			var in struct {
				Qory struct {
					StartCommits   []struct{ Path string } `json:"start_commits"`
					StartArtifacts string                  `json:"start_artifacts"`
				}
			}
			if b, err := os.ReadFile(copied); err != nil || json.Unmarshal(b, &in) != nil || len(in.Qory.StartCommits) != 1 ||
				in.Qory.StartCommits[0].Path != pushcheck.CloneDir || in.Qory.StartArtifacts != "/in/start-artifacts" {
				return "the inputs copy does not point the working folder at the clone"
			}
			pushed, _ := mountSource(f.e, pushcheck.FilesDir)
			var lock struct {
				Files []struct{ Path, SHA256 string }
			}
			if b, err := os.ReadFile(filepath.Join(pushed, "acceptance-lock.json")); err != nil || json.Unmarshal(b, &lock) != nil {
				return "acceptance-lock.json is no lock"
			}
			for _, file := range lock.Files {
				b, err := os.ReadFile(filepath.Join(clone, file.Path))
				sum := sha256.Sum256(b)
				if err != nil || hex.EncodeToString(sum[:]) != file.SHA256 {
					return fmt.Sprintf("acceptance-lock.json: %s is not the file of the session's commit", file.Path)
				}
			}
			return ""
		}
		if finding := gate(); finding != "" {
			io.WriteString(stdout, finding+"\n")
			f.e.state = `{"Status":"exited","ExitCode":1,"Error":""}`
			return errors.New("exit status")
		}
		f.e.state = ""
		return nil
	}
	return f, cloned
}

// lastCreate is the argv of e's last create, nil for none.
func lastCreate(e *engine) []string {
	for _, c := range slices.Backward(e.commands) {
		if c[1] == "create" {
			return c
		}
	}
	return nil
}

// lockOf is an acceptance-lock.json with one file of content at [testFile].
func lockOf(content string) string {
	sum := sha256.Sum256([]byte(content))
	return `{"files":[{"path":"` + testFile + `","sha256":"` + hex.EncodeToString(sum[:]) + `"}]}`
}

// TestThePushCheckOfALockReadsTheSessionsCommitFromAReadOnlyClone: the lock that the
// checks script's lock verb writes, with the hash of the committed test, passes; a weaker
// lock, with the hash of another test, such as one that a test file pushes past the lock
// verb, is refused with the gate's finding. The clone is mounted read-only at CloneDir, the
// inputs copy points the working folder at it, and it is gone after each check.
func TestThePushCheckOfALockReadsTheSessionsCommitFromAReadOnlyClone(t *testing.T) {
	f, cloned := lockFixture(t)
	f.c.Dir = t.TempDir()
	if r, err := f.post(t, "/artifacts", pushBody(t, "acceptance-lock", [2]string{"acceptance-lock.json", lockOf(committed)})); r != nil || err != nil {
		t.Fatalf("the lock of the lock verb: %+v, %v, want it to pass", r, err)
	}
	// The program gets --clone after --inputs, before the pushed files' paths.
	args := lastCreate(f.e)
	if want := []string{"--inputs", f.c.Inputs, "--clone", pushcheck.CloneDir, pushcheck.FilesDir + "/acceptance-lock.json"}; len(args) < len(want) ||
		!slices.Equal(args[len(args)-len(want):], want) {
		t.Errorf("the check's arguments end with %q, want %q", args, want)
	}
	weaker := "test('orders', () => {})\n"
	r, err := f.post(t, "/artifacts", pushBody(t, "acceptance-lock", [2]string{"acceptance-lock.json", lockOf(weaker)}))
	if err != nil || r == nil || !strings.Contains(r.Message+"\n"+strings.Join(r.Findings, "\n"), "acceptance-lock.json: "+testFile+" is not the file of the session's commit") {
		t.Fatalf("a weaker lock: %+v, %v, want the gate's finding", r, err)
	}
	if *cloned != 2 {
		t.Errorf("%d clones, want one per push", *cloned)
	}
	entries, _ := os.ReadDir(f.c.Dir)
	if len(entries) != 0 {
		t.Errorf("the checker's folder keeps %v after the checks", entries)
	}
}

// TestOnlyALockTypeGetsTheClone: a push of another type gets no clone mount, and its
// inputs copy has the working folder as qory wrote it.
func TestOnlyALockTypeGetsTheClone(t *testing.T) {
	f, cloned := lockFixture(t)
	f.e.exit(0, "", "")
	if _, err := f.post(t, "/artifacts", pushBody(t, "spec", [2]string{"spec.md", "x"})); err != nil {
		t.Fatal(err)
	}
	if src, _ := mountSource(f.e, pushcheck.CloneDir); src != "" || *cloned != 0 {
		t.Errorf("a spec push mounts %q at %s after %d clones, want none", src, pushcheck.CloneDir, *cloned)
	}
	if args := lastCreate(f.e); slices.Contains(args, "--clone") {
		t.Errorf("a spec push gets --clone: %q", args)
	}
}

// TestAFailedCloneStopsTheCheck: a clone that fails stops the check with an error that has
// the cause, and starts no container.
func TestAFailedCloneStopsTheCheck(t *testing.T) {
	f, _ := lockFixture(t)
	f.c.Clone = func(context.Context, string, string) (string, error) {
		return "", errors.New("commit 1234567 does not descend from commit 89abcde, where the session started")
	}
	_, err := f.post(t, "/artifacts", pushBody(t, "acceptance-lock", [2]string{"acceptance-lock.json", lockOf(committed)}))
	want := "the clone of the session's commit for the check of acceptance-lock failed: commit 1234567 does not descend from commit 89abcde, where the session started"
	if err == nil || err.Error() != want {
		t.Errorf("got %v, want %q", err, want)
	}
	for _, c := range f.e.commands {
		if c[1] == "create" {
			t.Errorf("a container was created: %v", c)
		}
	}
}

// TestARefusedCloneIsAFailure: a clone that Clone refuses is a 422 push_check_failed with
// the cause, masked, and starts no container.
func TestARefusedCloneIsAFailure(t *testing.T) {
	f, _ := lockFixture(t)
	f.c.Clone = func(context.Context, string, string) (string, error) {
		return "", fmt.Errorf("the clone: %w", &pushcheck.Refused{Cause: "The check of repository org/secret-repo failed: it has the hard link .qory/x."})
	}
	f.c.Mask = func(s string) string { return strings.ReplaceAll(s, "secret", "***") }
	refusal, err := f.post(t, "/artifacts", pushBody(t, "acceptance-lock", [2]string{"acceptance-lock.json", lockOf(committed)}))
	want := "Fix the cause below, and push again.\n  The check of repository org/***-repo failed: it has the hard link .qory/x."
	if err != nil || refusal == nil || refusal.Status != http.StatusUnprocessableEntity || refusal.Code != runapi.CodePushCheckFailed || refusal.Message != want {
		t.Errorf("got %+v, %v, want 422 %s with %q", refusal, err, runapi.CodePushCheckFailed, want)
	}
	for _, c := range f.e.commands {
		if c[1] == "create" {
			t.Errorf("a container was created: %v", c)
		}
	}
}

// TestCloneInputsPointsTheFolderAtTheClone: the entry of qory.start_commits for the folder,
// by path or after its links, gets the clone's path; every other entry and member stays,
// qory.start_artifacts too; data that is no inputs.json comes back as it is.
func TestCloneInputsPointsTheFolderAtTheClone(t *testing.T) {
	dir := t.TempDir()
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(dir, link); err != nil {
		t.Fatal(err)
	}
	data := `{"track":"t","qory":{"start_artifacts":"/in/a","start_commits":[{"path":"` + link + `","commit":"c1"},{"path":"/other","commit":"c2"}]}}`
	var got map[string]any
	if err := json.Unmarshal(pushcheck.CloneInputs([]byte(data), dir, pushcheck.CloneDir), &got); err != nil {
		t.Fatal(err)
	}
	qory := got["qory"].(map[string]any)
	entries := qory["start_commits"].([]any)
	if entries[0].(map[string]any)["path"] != pushcheck.CloneDir || entries[1].(map[string]any)["path"] != "/other" ||
		qory["start_artifacts"] != "/in/a" || got["track"] != "t" {
		t.Errorf("got %v", got)
	}
	if out := pushcheck.CloneInputs([]byte("[1]"), dir, pushcheck.CloneDir); string(out) != "[1]" {
		t.Errorf("no inputs.json: %s", out)
	}
}
