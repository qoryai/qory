package cmd

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/qoryai/integrations/contracts"

	"github.com/qoryai/qory/internal/runapi"
	"github.com/qoryai/qory/internal/stack"
)

// snapshotAPI is a run API whose index has build-plan with an approved v1, a newer v2
// and a cancelled v3, a proposal with an approved v1 and a newer v2, and a spec with no
// approved version. Each version has one file, whose content is its id.
func snapshotAPI(t *testing.T) *runapi.Client {
	t.Helper()
	file := func(id string) string {
		sum := sha256.Sum256([]byte(id))
		return fmt.Sprintf(`{"filename":"f.md","content_type":"text/markdown","size":%d,"sha256":"%s"}`, len(id), hex.EncodeToString(sum[:]))
	}
	version := func(id string, n int, cancelled bool) string {
		return fmt.Sprintf(`{"id":"%s","number":%d,"writer":{"kind":"run","run_id":"r"},"cancelled":%v,"withdrawn":false,"stage_id":null,"note":null,"at":"2026-11-22T10:00:0%dZ","files":[%s],"approvals":[]}`, id, n, cancelled, n, file(id))
	}
	index := `{"version":1,"artifacts":[` +
		`{"type":"build-plan","name":"main","stage_id":null,"approved_version":"bp1","newest_version":3,"changed_after_approval":true,"versions":[` + version("bp1", 1, false) + `,` + version("bp2", 2, false) + `,` + version("bp3", 3, true) + `]},` +
		`{"type":"proposal","name":"main","stage_id":null,"approved_version":"pr1","newest_version":2,"changed_after_approval":true,"versions":[` + version("pr1", 1, false) + `,` + version("pr2", 2, false) + `]},` +
		`{"type":"spec","name":"main","stage_id":null,"approved_version":null,"newest_version":1,"changed_after_approval":false,"versions":[` + version("sp1", 1, false) + `]}]}`
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := strings.TrimPrefix(r.URL.Path, "/v1/runs/r")
		if path == "/artifacts" {
			io.WriteString(w, index)
			return
		}
		id, ok := strings.CutPrefix(path, "/artifacts/")
		id, _, _ = strings.Cut(id, "/")
		if !ok || id == "" {
			http.NotFound(w, r)
			return
		}
		io.WriteString(w, id)
	}))
	t.Cleanup(server.Close)
	client, err := runapi.New(server.URL+"/v1/runs/r", server.Client())
	if err != nil {
		t.Fatal(err)
	}
	return client
}

// TestALaunchSnapshotHoldsThePlanAndTheApprovedVersions is the launch snapshot of a session
// whose plan type is build-plan: the newest build plan that is not cancelled, the approved
// proposal, and no spec, which no gate approved. index.json lists those versions alone, so
// newest_version is each one's number, and approved_version is null for a build plan that
// is not the approved one. A later session's snapshot replaces both copies whole; with no
// plan type, it has the approved build plan.
func TestALaunchSnapshotHoldsThePlanAndTheApprovedVersions(t *testing.T) {
	client := snapshotAPI(t)
	runDir, in := t.TempDir(), t.TempDir()
	snapshot, err := startArtifacts(t.Context(), client, runDir, in, []string{"build-plan"}, []string{"build-plan"})
	if err != nil {
		t.Fatal(err)
	}
	if snapshot != filepath.Join(runDir, startArtifactsDir) {
		t.Errorf("snapshot at %s", snapshot)
	}
	for _, dir := range []string{snapshot, filepath.Join(in, startArtifactsDir)} {
		for path, want := range map[string]string{"build-plan/main/v2/f.md": "bp2", "proposal/main/v1/f.md": "pr1"} {
			if got, err := os.ReadFile(filepath.Join(dir, path)); err != nil || string(got) != want {
				t.Errorf("%s in %s: %q, %v", path, dir, got, err)
			}
		}
		for _, absent := range []string{"build-plan/main/v1", "build-plan/main/v3", "proposal/main/v2", "spec"} {
			if _, err := os.Stat(filepath.Join(dir, absent)); !os.IsNotExist(err) {
				t.Errorf("%s has %s: %v", dir, absent, err)
			}
		}
		var index struct {
			Artifacts []struct {
				Type            string            `json:"type"`
				Newest          int               `json:"newest_version"`
				Approved        *string           `json:"approved_version"`
				Changed         bool              `json:"changed_after_approval"`
				Versions        []json.RawMessage `json:"versions"`
				VersionsNumbers []struct {
					ID string `json:"id"`
				} `json:"-"`
			} `json:"artifacts"`
		}
		data, err := os.ReadFile(filepath.Join(dir, "index.json"))
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(data, &index); err != nil {
			t.Fatal(err)
		}
		if heads, versions := strings.Count(string(data), "\n{\"approved_version\":"), strings.Count(string(data), "\n{\"id\":"); heads != 2 || versions != 2 {
			t.Errorf("index.json in %s has %d lines of a head and %d of a version, want 2 and 2:\n%s", dir, heads, versions, data)
		}
		if len(index.Artifacts) != 2 || index.Artifacts[0].Type != "build-plan" || index.Artifacts[0].Newest != 2 ||
			index.Artifacts[0].Approved != nil || len(index.Artifacts[0].Versions) != 1 || !strings.Contains(string(index.Artifacts[0].Versions[0]), `"bp2"`) ||
			index.Artifacts[1].Type != "proposal" || index.Artifacts[1].Newest != 1 || index.Artifacts[1].Approved == nil ||
			*index.Artifacts[1].Approved != "pr1" || len(index.Artifacts[1].Versions) != 1 || !index.Artifacts[1].Changed {
			t.Errorf("index.json in %s:\n%s", dir, data)
		}
	}

	stale := filepath.Join(in, startArtifactsDir, "left.txt")
	if err := os.WriteFile(stale, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := startArtifacts(t.Context(), client, runDir, in, nil, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(stale); !os.IsNotExist(err) {
		t.Errorf("a later session keeps the earlier copy: %v", err)
	}
	if _, err := os.Stat(filepath.Join(in, startArtifactsDir, "build-plan", "main", "v1")); err != nil {
		t.Errorf("a session with no plan type lacks the approved build plan: %v", err)
	}
	if _, err := os.Stat(filepath.Join(in, startArtifactsDir, "build-plan", "main", "v2")); !os.IsNotExist(err) {
		t.Errorf("a session with no plan type has the newest build plan: %v", err)
	}
}

// TestALaunchSnapshotOfManyFilesWaitsForTheRateLimit is an approved mockup of 25 files on a
// gateway that takes 10 requests a second and returns 429 past them: the snapshot has
// every file.
func TestALaunchSnapshotOfManyFilesWaitsForTheRateLimit(t *testing.T) {
	const count = 25
	name := func(i int) string { return fmt.Sprintf("screen-%02d.html", i) }
	files := make([]string, count)
	for i := range files {
		sum := sha256.Sum256([]byte(name(i)))
		files[i] = fmt.Sprintf(`{"filename":"%s","content_type":"text/html","size":%d,"sha256":"%s"}`, name(i), len(name(i)), hex.EncodeToString(sum[:]))
	}
	index := `{"version":1,"artifacts":[{"type":"mockup","name":"main","stage_id":null,"approved_version":"m1","newest_version":1,"changed_after_approval":false,"versions":[` +
		`{"id":"m1","number":1,"writer":{"kind":"run","run_id":"r"},"cancelled":false,"withdrawn":false,"stage_id":null,"note":null,"at":"2026-11-22T10:00:00Z","files":[` + strings.Join(files, ",") + `],"approvals":[]}]}]}`

	// The client sends one request at a time, but each comes on a goroutine of the server.
	var mu sync.Mutex
	var second time.Time
	taken, limited := 0, 0
	allow := func() bool {
		mu.Lock()
		defer mu.Unlock()
		if now := time.Now(); now.Sub(second) >= time.Second {
			second, taken = now, 0
		}
		if taken == 10 {
			limited++
			return false
		}
		taken++
		return true
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !allow() {
			w.Header().Set("Retry-After", "1")
			w.WriteHeader(http.StatusTooManyRequests)
			io.WriteString(w, `{"error":"rate_limited"}`)
			return
		}
		if strings.HasSuffix(r.URL.Path, "/artifacts") {
			io.WriteString(w, index)
			return
		}
		io.WriteString(w, filepath.Base(r.URL.Path))
	}))
	t.Cleanup(server.Close)
	client, err := runapi.New(server.URL+"/v1/runs/r", server.Client())
	if err != nil {
		t.Fatal(err)
	}

	dir := t.TempDir()
	if err := fetchStartArtifacts(t.Context(), client, dir, nil, nil); err != nil {
		t.Fatal(err)
	}
	for i := range count {
		if got, err := os.ReadFile(filepath.Join(dir, "mockup/main/v1", name(i))); err != nil || string(got) != name(i) {
			t.Errorf("%s: %q, %v", name(i), got, err)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if limited == 0 {
		t.Error("the server limited no request")
	}
}

// TestAReviewSessionsSnapshotHasTheNewestVersionOfEveryPlanTypeTheStageWrites is the stack of
// the build loop: three workflows declare build-plan, and review-changes has a review_group
// and no plan. A review session whose stage writes both plan types has the newest build plan,
// the version that implement-changes pushed, and the newest proposal. One whose stage writes
// build-plan alone has the approved proposal. A session of implement-changes keeps build-plan
// alone, and a session of a workflow with no plan keeps no plan type.
func TestAReviewSessionsSnapshotHasTheNewestVersionOfEveryPlanTypeTheStageWrites(t *testing.T) {
	workflows := map[string]stack.Workflow{
		"plan-the-build":          {Access: stack.AccessWrite, Plan: "build-plan"},
		"write-acceptance-checks": {Access: stack.AccessWrite, Plan: "build-plan"},
		"implement-changes":       {Access: stack.AccessWrite, Plan: "build-plan"},
		"propose-changes":         {Access: stack.AccessWrite, Plan: "proposal"},
		"review-changes":          {Access: stack.AccessRead, ReviewGroup: "reviewers"},
	}
	review := snapshotPlanTypes(workflows, "review-changes", "")
	if !slices.Equal(review, []string{"build-plan", "proposal"}) {
		t.Errorf("review-changes plan types = %v, want [build-plan proposal]", review)
	}
	if own := snapshotPlanTypes(workflows, "implement-changes", "build-plan"); !slices.Equal(own, []string{"build-plan"}) {
		t.Errorf("implement-changes plan types = %v, want [build-plan]", own)
	}
	if none := snapshotPlanTypes(workflows, "verify-a-ticket", ""); none != nil {
		t.Errorf("a session with no plan type has %v, want none", none)
	}
	in := t.TempDir()
	if _, err := startArtifacts(t.Context(), snapshotAPI(t), t.TempDir(), in, review, review); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(filepath.Join(in, startArtifactsDir, "build-plan/main/v2/f.md")); err != nil || string(got) != "bp2" {
		t.Errorf("the review session's snapshot lacks the newest build plan: %q, %v", got, err)
	}
	if got, err := os.ReadFile(filepath.Join(in, startArtifactsDir, "proposal/main/v2/f.md")); err != nil || string(got) != "pr2" {
		t.Errorf("the review session's snapshot lacks the newest proposal: %q, %v", got, err)
	}
	if _, err := os.Stat(filepath.Join(in, startArtifactsDir, "spec")); err == nil {
		t.Error("the review session's snapshot has the spec, which is no plan type and has no approved version")
	}

	in = t.TempDir()
	if _, err := startArtifacts(t.Context(), snapshotAPI(t), t.TempDir(), in, review, []string{"build-plan"}); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(filepath.Join(in, startArtifactsDir, "proposal/main/v1/f.md")); err != nil || string(got) != "pr1" {
		t.Errorf("a stage that does not write proposal lacks the approved proposal: %q, %v", got, err)
	}
	if _, err := os.Stat(filepath.Join(in, startArtifactsDir, "proposal/main/v2")); err == nil {
		t.Error("a stage that does not write proposal has the newest proposal")
	}
}

// snapshotFile is the content of path in the snapshot of a session whose plan types are
// plans and whose stage writes the types written, "" for no file.
func snapshotFile(t *testing.T, path string, plans, written []string) string {
	t.Helper()
	in := t.TempDir()
	if _, err := startArtifacts(t.Context(), snapshotAPI(t), t.TempDir(), in, plans, written); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(in, startArtifactsDir, path))
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return string(got)
}

// TestASnapshotTakesTheApprovedVersionOfAPlanTypeTheStageDoesNotWrite is a plan type in the
// session's plan types that its stage writes no output of: the snapshot has the approved
// build plan, v1, not the newer v2 that another session pushed.
func TestASnapshotTakesTheApprovedVersionOfAPlanTypeTheStageDoesNotWrite(t *testing.T) {
	plans := []string{"build-plan"}
	if got := snapshotFile(t, "build-plan/main/v1/f.md", plans, []string{"verdict"}); got != "bp1" {
		t.Errorf("the approved build plan is %q, want bp1", got)
	}
	if got := snapshotFile(t, "build-plan/main/v2/f.md", plans, nil); got != "" {
		t.Errorf("the newest build plan is in the snapshot: %q", got)
	}
}

// TestASnapshotTakesTheNewestVersionOfAPlanTypeTheStageWrites is a stage whose outputs have
// build-plan: the snapshot has v2, the newest that is not cancelled.
func TestASnapshotTakesTheNewestVersionOfAPlanTypeTheStageWrites(t *testing.T) {
	plans := []string{"build-plan"}
	if got := snapshotFile(t, "build-plan/main/v2/f.md", plans, []string{"build-plan"}); got != "bp2" {
		t.Errorf("the newest build plan is %q, want bp2", got)
	}
	// A written type that is no plan type of the session is read as any other artifact is.
	if got := snapshotFile(t, "build-plan/main/v1/f.md", nil, []string{"build-plan"}); got != "bp1" {
		t.Errorf("the approved build plan is %q, want bp1", got)
	}
}

// TestAnUnwrittenPlanTypeWithNoApprovedVersionHasNoSnapshotVersion is the spec artifact, which
// no gate approved: the snapshot has no version of it unless the stage writes it.
func TestAnUnwrittenPlanTypeWithNoApprovedVersionHasNoSnapshotVersion(t *testing.T) {
	spec := runapi.Artifact{Type: "spec", Versions: []runapi.Version{{ID: "sp1"}}}
	if v := snapshotVersion(spec, []string{"spec"}, nil); v != nil {
		t.Errorf("version %+v of an unwritten type with no approved version", v)
	}
	if v := snapshotVersion(spec, []string{"spec"}, []string{"spec"}); v == nil || v.ID != "sp1" {
		t.Errorf("version %+v of a written type, want sp1", v)
	}
}

// TestALaunchSnapshotThatFailsEndsRunAPIFailed is a run API that is not reachable: the
// session does not start, and the run closes run_api_failed, with the cause on line 2.
func TestALaunchSnapshotThatFailsEndsRunAPIFailed(t *testing.T) {
	client, err := runapi.New("http://127.0.0.1:1/v1/runs/r", http.DefaultClient)
	if err != nil {
		t.Fatal(err)
	}
	_, err = startArtifacts(t.Context(), client, t.TempDir(), t.TempDir(), []string{"build-plan"}, []string{"build-plan"})
	if endCodeOf(err) != contracts.EndCodeRunAPIFailed ||
		!strings.HasPrefix(err.Error(), "The fetch of the session's start artifacts failed, so the agent did not start.\n  Cause: ") {
		t.Errorf("got %v", err)
	}
}

// TestALaunchSnapshotWithNoRunAPIIsEmpty is a run with no run API: the snapshot has an
// index.json with no artifact.
func TestALaunchSnapshotWithNoRunAPIIsEmpty(t *testing.T) {
	in := t.TempDir()
	if _, err := startArtifacts(t.Context(), nil, t.TempDir(), in, []string{"build-plan"}, []string{"build-plan"}); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(filepath.Join(in, startArtifactsDir, "index.json")); err != nil || string(data) != "{\"artifacts\":[]}\n" {
		t.Errorf("index.json: %q, %v", data, err)
	}
}

// TestALaterSessionGetsANewLaunchSnapshot is two launch snapshots of one run: the second
// has none of the files that were in the folders before it, in the run folder and in the
// inputs folder.
func TestALaterSessionGetsANewLaunchSnapshot(t *testing.T) {
	client := snapshotAPI(t)
	runDir, in := t.TempDir(), t.TempDir()
	for range 2 {
		snapshot, err := startArtifacts(t.Context(), client, runDir, in, []string{"build-plan"}, []string{"build-plan"})
		if err != nil {
			t.Fatal(err)
		}
		for _, dir := range []string{snapshot, filepath.Join(in, startArtifactsDir)} {
			if _, err := os.Stat(filepath.Join(dir, "stray.md")); err == nil {
				t.Errorf("%s keeps a file of the session before", dir)
			}
			if err := os.WriteFile(filepath.Join(dir, "stray.md"), []byte("x"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
}

// TestALaunchSnapshotThatCannotBeCopiedEndsMachineSetupInvalid is an inputs folder that
// qory cannot write: the session does not start, and the run closes machine_setup_invalid,
// with the cause on line 2.
func TestALaunchSnapshotThatCannotBeCopiedEndsMachineSetupInvalid(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root writes a folder of mode 0500")
	}
	in := t.TempDir()
	if err := os.Chmod(in, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(in, 0o700) })
	_, err := startArtifacts(t.Context(), nil, t.TempDir(), in, []string{"build-plan"}, []string{"build-plan"})
	var ended *reasonError
	if !errors.As(err, &ended) || ended.code != string(contracts.EndCodeMachineSetupInvalid) ||
		!strings.HasPrefix(err.Error(), "copying the session's start artifacts on this machine failed, so the agent did not start.\n  Cause: copying the start artifacts to the inputs folder failed: ") {
		t.Errorf("got %v", err)
	}
}

// TestPlanVersionOfATypeTheStageDoesNotWriteIsTheApprovedOneAlone is an artifact with
// versions v1 to v3: the stage that does not write the type gets the approved version, and
// none when the artifact has no approved version, when the approved one was withdrawn, and
// when the index has an approved version id that the artifact does not list.
func TestPlanVersionOfATypeTheStageDoesNotWriteIsTheApprovedOneAlone(t *testing.T) {
	id := func(s string) *string { return &s }
	versions := []runapi.Version{{ID: "v1", Number: 1}, {ID: "v2", Number: 2, Withdrawn: true}, {ID: "v3", Number: 3}}
	for name, c := range map[string]struct {
		approved *string
		want     string
	}{
		"an approved version":  {id("v1"), "v1"},
		"none approved":        {nil, ""},
		"a withdrawn one":      {id("v2"), ""},
		"a version not listed": {id("v9"), ""},
	} {
		t.Run(name, func(t *testing.T) {
			got := planVersion(runapi.Artifact{Type: "build-plan", ApprovedVersion: c.approved, Versions: versions}, false)
			if c.want == "" && got != nil || c.want != "" && (got == nil || got.ID != c.want) {
				t.Errorf("planVersion = %+v, want %q", got, c.want)
			}
		})
	}
}

// TestABeforeSessionPinNeedsItsApprovedVersionInTheSnapshot is the pinned_by artifact type
// of a workflow's before_session, check-criteria, in the artifacts of a launch snapshot.
// The check takes the approved version of the one artifact of the type, and of the one
// named main among several, as readPlan does. It stops, with the fix first, when the stage
// writes the type, when no artifact of the type has an approved version, when the approved
// one was withdrawn, when main's approved version is withdrawn while another artifact has
// one, and when several artifacts have an approved version and none is named main. A
// withdrawn artifact does not count, nor a type the stage writes that is no plan type. Each
// stop is checked for a run with a run key and a run from a run code; only the stop for a
// type the stage writes has an end code, harness_invalid.
func TestABeforeSessionPinNeedsItsApprovedVersionInTheSnapshot(t *testing.T) {
	id := func(s string) *string { return &s }
	before := stack.BeforeSession{Artifact: "check-lock", Member: "step_manifest",
		PinnedBy: stack.PinnedBy{Artifact: "check-criteria", Member: "criteria.version"}, PushedBy: "write-checks"}
	criteria := func(name string, approved *string, versions ...runapi.Version) runapi.Artifact {
		return runapi.Artifact{Type: "check-criteria", Name: name, ApprovedVersion: approved, Versions: versions}
	}
	v1, v2 := runapi.Version{ID: "c1", Number: 1}, runapi.Version{ID: "c2", Number: 2}
	gone := runapi.Version{ID: "c3", Number: 3, Withdrawn: true}
	// The lock itself has no approved version: only pinned_by's type needs one.
	lock := runapi.Artifact{Type: "check-lock", Name: "main", Versions: []runapi.Version{{ID: "l1", Number: 1}}}
	// Each stop as a run with a run key and as a run from a run code gives it.
	notApproved := [2]string{
		"Approve a version of the artifact that this workflow needs, then run again.\n" +
			"  The workflow verify needs an approved version of check-criteria, and the work item has none.",
		"Approve a version of the artifact this workflow needs, then take the work item in again.\n" +
			"  The workflow verify needs an approved version of check-criteria in Qory Apiary, and the work item has none" + codeUsed,
	}
	written := "Remove the type of before_session.pinned_by from this stage's outputs in the process.\n" +
		"  The workflow verify needs the approved version of check-criteria, and this stage writes check-criteria, so the workflow would read its newest version" + codeUsed
	for _, c := range []struct {
		name             string
		artifacts        []runapi.Artifact
		plans, written   []string
		wantName, wantID string
		wantErr          [2]string
		wantCode         contracts.EndCode
	}{
		{name: "the approved version", artifacts: []runapi.Artifact{lock, criteria("main", id("c1"), v1, v2)}, wantName: "main", wantID: "c1"},
		{name: "one artifact not named main", artifacts: []runapi.Artifact{criteria("spec", id("c2"), v1, v2)}, wantName: "spec", wantID: "c2"},
		{name: "main among several", artifacts: []runapi.Artifact{criteria("a", id("c1"), v1), criteria("main", id("c2"), v2)}, wantName: "main", wantID: "c2"},
		{name: "one approved among several", artifacts: []runapi.Artifact{criteria("a", nil, v1), criteria("b", id("c2"), v2)}, wantName: "b", wantID: "c2"},
		{name: "a withdrawn artifact beside one", artifacts: []runapi.Artifact{criteria("a", id("c1"), v1, gone), criteria("b", id("c2"), v2)}, wantName: "b", wantID: "c2"},
		{name: "a plan type the stage does not write", artifacts: []runapi.Artifact{criteria("main", id("c1"), v1, v2)}, plans: []string{"check-criteria"}, written: []string{"verdict"}, wantName: "main", wantID: "c1"},
		{name: "a type the stage writes that is no plan type", artifacts: []runapi.Artifact{criteria("main", id("c1"), v1, v2)}, written: []string{"check-criteria"}, wantName: "main", wantID: "c1"},
		{name: "none approved", artifacts: []runapi.Artifact{lock, criteria("main", nil, v1, v2)}, wantErr: notApproved},
		{name: "no artifact of the type", artifacts: []runapi.Artifact{lock}, wantErr: notApproved},
		{name: "no artifact", wantErr: notApproved},
		{name: "the approved one withdrawn", artifacts: []runapi.Artifact{criteria("main", id("c3"), v1, gone)}, wantErr: notApproved},
		{name: "the approved version not listed", artifacts: []runapi.Artifact{criteria("main", id("c9"), v1)}, wantErr: notApproved},
		{name: "main's approved version does not qualify", artifacts: []runapi.Artifact{criteria("main", id("c3"), v1, gone, runapi.Version{ID: "c4", Number: 4}), criteria("b", id("c2"), v2)}, wantErr: notApproved},
		{name: "the stage writes the type", artifacts: []runapi.Artifact{criteria("main", id("c1"), v1, v2)}, plans: []string{"check-criteria"}, written: []string{"check-criteria"},
			wantErr: [2]string{written, written}, wantCode: contracts.EndCodeHarnessInvalid},
		{name: "several and none named main", artifacts: []runapi.Artifact{criteria("a", id("c1"), v1), criteria("b", id("c2"), v2)},
			wantErr: [2]string{
				"Withdraw all but one of the artifacts that this workflow needs, or approve one named main.\n" +
					"  The workflow verify needs one approved version of check-criteria, and the work item has approved versions of 2 such artifacts, none named main.",
				"Withdraw all but one of the artifacts that this workflow needs, or approve one named main.\n" +
					"  Then take the work item in again in Qory Apiary. The workflow verify needs one approved version of check-criteria, and the work item has approved versions of 2 such artifacts, none named main" + codeUsed,
			}},
	} {
		for i, fromCode := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, from a run code %t", c.name, fromCode), func(t *testing.T) {
				artifact, version, err := beforeSessionVersion(c.artifacts, c.plans, c.written, "verify", before, fromCode)
				if want := c.wantErr[i]; want != "" {
					if err == nil || err.Error() != want {
						t.Errorf("the stop is %v, want:\n%s", err, want)
					}
					var reason *reasonError
					if got := errors.As(err, &reason); got != (c.wantCode != "") || got && reason.code != string(c.wantCode) {
						t.Errorf("the stop %#v, want the end code %q", err, c.wantCode)
					}
					return
				}
				if err != nil || artifact.Name != c.wantName || version.ID != c.wantID {
					t.Errorf("got %s %s, %v; want %s %s", artifact.Name, version.ID, err, c.wantName, c.wantID)
				}
			})
		}
	}
}
