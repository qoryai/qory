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
	"testing"
	"time"

	"github.com/qoryai/integrations/contracts"

	"github.com/qoryai/qory/internal/runapi"
	"github.com/qoryai/qory/internal/stack"
)

// lockBefore is the before_session of the tests: the lock check-lock, its member
// step_manifest, pinned by criteria.version to check-criteria, pushed by write-checks.
var lockBefore = stack.BeforeSession{Artifact: "check-lock", Member: "step_manifest",
	PinnedBy: stack.PinnedBy{Artifact: "check-criteria", Member: "criteria.version"}, PushedBy: "write-checks"}

// lockStep is a step manifest with the one step id.
func lockStep(id string) string {
	return `{"steps": [{"id": "` + id + `", "command": "sh run.sh", "result_file": "out/` + id + `.json", "minutes": 5, "read_only": []}]}`
}

// lockVersion is a version of check-lock for its index: the number n, the writer, as the
// JSON of writer, and the file check-lock.json with content. It is withdrawn or cancelled
// as the flags say.
type lockVersion struct {
	n                   int
	writer, content     string
	withdrawn, canceled bool
	filename            string
}

// lockAPI serves a run API whose index has the artifacts of [lockBefore]: check-criteria with
// an approved version criteria, and the versions of check-lock under the name main, or
// under names when it is not empty, one artifact for each. downloads counts the downloads.
type lockAPI struct {
	client    *runapi.Client
	downloads int
	files     map[string]string
}

func newLockAPI(t *testing.T, criteria int, versions []lockVersion, names ...string) *lockAPI {
	t.Helper()
	a := &lockAPI{files: map[string]string{}}
	var entries []string
	for _, v := range versions {
		id := fmt.Sprintf("lk%d", v.n)
		name := v.filename
		if name == "" {
			name = "check-lock.json"
		}
		a.files[id] = v.content
		sum := sha256.Sum256([]byte(v.content))
		entries = append(entries, fmt.Sprintf(`{"id":%q,"number":%d,"writer":%s,"cancelled":%v,"withdrawn":%v,"stage_id":null,"note":null,`+
			`"at":"2026-11-27T10:00:00Z","files":[{"filename":%q,"content_type":"application/json","size":%d,"sha256":%q}],"approvals":[]}`,
			id, v.n, v.writer, v.canceled, v.withdrawn, name, len(v.content), hex.EncodeToString(sum[:])))
	}
	var locks []string
	if len(names) == 0 {
		names = []string{"main"}
	}
	for _, name := range names {
		locks = append(locks, fmt.Sprintf(`{"type":"check-lock","name":%q,"stage_id":null,"approved_version":null,"newest_version":%d,`+
			`"changed_after_approval":false,"versions":[%s]}`, name, len(versions), strings.Join(entries, ",")))
	}
	criteriaEntry := fmt.Sprintf(`{"type":"check-criteria","name":"main","stage_id":null,"approved_version":"cr%d","newest_version":%d,`+
		`"changed_after_approval":false,"versions":[{"id":"cr%d","number":%d,"writer":{"kind":"run","run_id":"r"},"cancelled":false,`+
		`"withdrawn":false,"stage_id":null,"note":null,"at":"2026-11-27T09:00:00Z","files":[],"approvals":[]}]}`, criteria, criteria, criteria, criteria)
	index := `{"version":1,"artifacts":[` + strings.Join(append([]string{criteriaEntry}, locks...), ",") + `]}`
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := strings.TrimPrefix(r.URL.Path, "/v1/runs/r")
		if path == "/artifacts" {
			io.WriteString(w, index)
			return
		}
		rest, _ := strings.CutPrefix(path, "/artifacts/")
		id, _, _ := strings.Cut(rest, "/")
		content, ok := a.files[id]
		if !ok {
			http.NotFound(w, r)
			return
		}
		a.downloads++
		io.WriteString(w, content)
	}))
	t.Cleanup(server.Close)
	client, err := runapi.New(server.URL+"/v1/runs/r", server.Client())
	if err != nil {
		t.Fatal(err)
	}
	a.client = client
	return a
}

// lockSnapshot is the folder of a launch snapshot whose index.json has the version criteria
// of check-criteria, approved.
func lockSnapshot(t *testing.T, criteria int) string {
	t.Helper()
	dir := t.TempDir()
	index := fmt.Sprintf(`{"version":1,"artifacts":[{"type":"check-criteria","name":"main","stage_id":null,"approved_version":"cr%d",`+
		`"newest_version":%d,"changed_after_approval":false,"versions":[{"id":"cr%d","number":%d,"writer":{"kind":"run","run_id":"r"},`+
		`"cancelled":false,"withdrawn":false,"stage_id":null,"note":null,"at":"2026-11-27T09:00:00Z","files":[],"approvals":[]}]}]}`,
		criteria, criteria, criteria, criteria)
	if err := os.WriteFile(filepath.Join(dir, indexFile), []byte(index), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

// lockDoc is a lock document for criteria version criteria with the manifest of the one
// step id.
func lockDoc(criteria int, id string) string {
	return fmt.Sprintf(`{"criteria": {"version": %d}, "step_manifest": %s}`, criteria, lockStep(id))
}

// Writers of a version of check-lock.
const (
	byChecks = `{"kind":"run","run_id":"r1","workflow":"write-checks"}`
	byOther  = `{"kind":"run","run_id":"r2","workflow":"implement-changes"}`
	byNull   = `{"kind":"run","run_id":"r3","workflow":null}`
	byNoName = `{"kind":"run","run_id":"r4"}`
	byPerson = `{"kind":"person","name":"Ada"}`
)

// TestAWorkItemWithNoVersionOfItsCriteriaHasNone is what counts as acceptance criteria: any
// version of the pinned type, also one that no gate approved or that is withdrawn, but not
// one of a run that a member cancelled, unless a gate approved it. A failed read stops the
// run with the stop of a lock that is not read; a server with the feature workflow_model
// off, and a run with no run API, leave the stop to [readStepManifest].
func TestAWorkItemWithNoVersionOfItsCriteriaHasNone(t *testing.T) {
	version := func(n int, more string) string {
		return fmt.Sprintf(`{"id":"cr%d","number":%d,"writer":{"kind":"run","run_id":"r"}%s}`, n, n, more)
	}
	artifact := func(typ string, versions ...string) string {
		return fmt.Sprintf(`{"type":%q,"name":"main","approved_version":null,"versions":[%s]}`, typ, strings.Join(versions, ","))
	}
	withdrawal, cancelled := `,"withdrawn":true`, `,"cancelled":true`
	serve := func(status int, body string) *runapi.Client {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(status)
			io.WriteString(w, body)
		}))
		t.Cleanup(server.Close)
		client, err := runapi.New(server.URL+"/v1/runs/r", server.Client())
		if err != nil {
			t.Fatal(err)
		}
		return client
	}
	for name, c := range map[string]struct {
		artifacts string
		want      bool
	}{
		"no artifact":                         {"", true},
		"a lock alone":                        {artifact("check-lock", version(1, "")), true},
		"a draft":                             {artifact("check-criteria", version(1, "")), false},
		"withdrawn":                           {artifact("check-criteria", version(1, ""), version(2, withdrawal)), false},
		"a withdrawal of a cancelled run's":   {artifact("check-criteria", version(1, cancelled), version(2, withdrawal)), false},
		"a cancelled run's":                   {artifact("check-criteria", version(1, cancelled)), true},
		"a cancelled run's, approved":         {strings.Replace(artifact("check-criteria", version(1, cancelled)), `"approved_version":null`, `"approved_version":"cr1"`, 1), false},
		"a cancelled run's and another run's": {artifact("check-criteria", version(1, ""), version(2, cancelled)), false},
	} {
		got, err := noCriteria(t.Context(), serve(http.StatusOK, `{"version":1,"artifacts":[`+c.artifacts+`]}`), lockBefore, "verify")
		if got != c.want || err != nil {
			t.Errorf("%s: %v, %v, want %v", name, got, err, c.want)
		}
	}
	_, err := noCriteria(t.Context(), serve(http.StatusForbidden, `{"error":{"code":"forbidden","message":"no"}}`), lockBefore, "verify")
	if err == nil || !strings.HasPrefix(err.Error(), "Take the work item in again in Qory Apiary: reading the versions of check-lock failed, so the steps of verify did not run.") {
		t.Errorf("a failed read returned %v", err)
	}
	if none, err := noCriteria(t.Context(), serve(http.StatusNotFound, ""), lockBefore, "verify"); none || err != nil {
		t.Errorf("workflow_model off: %v, %v, want neither", none, err)
	}
	if none, err := noCriteria(t.Context(), nil, lockBefore, "verify"); none || err != nil {
		t.Errorf("no run API: %v, %v, want neither", none, err)
	}
}

// TestCriteriaThatNoTestChecksNeedNoSteps reads the approved version 3 of check-criteria
// in the launch snapshot: when a demo or a person checks each live criterion, the session
// runs no steps and reads that version and its live ids. Person and Demo count only in the
// schema's form: the exact word, or "Demo: " and a title on one line. A criterion whose
// check is Tests, or another text, and a file that the snapshot lacks or that is no
// document of acceptance criteria leave the steps to [readStepManifest].
func TestCriteriaThatNoTestChecksNeedNoSteps(t *testing.T) {
	criterion := func(id, check, more string) string {
		return fmt.Sprintf(`{"id":%q,"text":"t","check":%q%s}`, id, check, more)
	}
	doc := func(criteria ...string) string {
		return `{"summary":"s","criteria":[` + strings.Join(criteria, ",") + `]}`
	}
	removed := `,"removed":{"reason":"r"}`
	for name, c := range map[string]struct {
		doc  string
		file string
		want []string
	}{
		"a demo and a person":   {doc: doc(criterion("ac-1", "Demo: Open the page", ""), criterion("ac-2", "Person", "")), want: []string{"ac-1", "ac-2"}},
		"a removed Tests":       {doc: doc(criterion("ac-1", "Person", ""), criterion("ac-2", "Tests", removed)), want: []string{"ac-1"}},
		"one Tests":             {doc: doc(criterion("ac-1", "Demo: Open the page", ""), criterion("ac-2", "Tests", ""))},
		"Person and a space":    {doc: doc(criterion("ac-1", "Person ", ""))},
		"person":                {doc: doc(criterion("ac-1", "person", ""))},
		"Demo with no title":    {doc: doc(criterion("ac-1", "Demo: ", ""))},
		"Demo with no space":    {doc: doc(criterion("ac-1", "Demo:Open the page", ""))},
		"Demo on two lines":     {doc: doc(criterion("ac-1", "Demo: Open\nthe page", ""))},
		"Demo with a return":    {doc: doc(criterion("ac-1", "Demo: Open\rthe page", ""))},
		"another check":         {doc: doc(criterion("ac-1", "Open the page.", ""))},
		"no document":           {doc: `{"summary":"s"}`},
		"no file in the folder": {doc: doc(criterion("ac-1", "Person", "")), file: "other.json"},
	} {
		dir := lockSnapshot(t, 3)
		data, err := os.ReadFile(filepath.Join(dir, indexFile))
		if err != nil {
			t.Fatal(err)
		}
		index := strings.Replace(string(data), `"files":[]`,
			`"files":[{"filename":"check-criteria.json","content_type":"application/json","size":1,"sha256":"00"}]`, 1)
		if err := os.WriteFile(filepath.Join(dir, indexFile), []byte(index), 0o644); err != nil {
			t.Fatal(err)
		}
		file := c.file
		if file == "" {
			file = "check-criteria.json"
		}
		version := filepath.Join(dir, "check-criteria", "main", "v3")
		if err := os.MkdirAll(version, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(version, file), []byte(c.doc), 0o644); err != nil {
			t.Fatal(err)
		}
		got := untestedCriteria(dir, nil, nil, "verify", lockBefore)
		switch {
		case c.want == nil && got != nil:
			t.Errorf("%s: %+v, want the steps to run", name, *got)
		case c.want != nil && (got == nil || got.none || got.number != 3 || !slices.Equal(got.ids, c.want)):
			t.Errorf("%s: %+v, want version 3 with %q", name, got, c.want)
		}
	}
	if got := untestedCriteria("", nil, nil, "verify", lockBefore); got != nil {
		t.Errorf("with no snapshot: %+v, want nil", *got)
	}
}

// TestTheNewestLockOfThePushingWorkflowForTheApprovedCriteriaRuns reads the manifest of
// the newest version that write-checks pushed for criteria version 3, a lock made again:
// not the earlier one for criteria 3 that it replaces, not the version for criteria 2, and
// not a newer version of another workflow, of a run with no workflow, or of a person. A
// newer withdrawn or cancelled version of the workflow does not count either.
func TestTheNewestLockOfThePushingWorkflowForTheApprovedCriteriaRuns(t *testing.T) {
	versions := []lockVersion{
		{n: 1, writer: byChecks, content: lockDoc(2, "older")},
		{n: 2, writer: byChecks, content: lockDoc(3, "pinned")},
		{n: 4, writer: byChecks, content: lockDoc(3, "relocked")},
		{n: 3, writer: byChecks, content: lockDoc(3, "between")},
		{n: 5, writer: byChecks, content: lockDoc(4, "newer-criteria")},
		{n: 6, writer: byChecks, content: lockDoc(3, "withdrawn"), withdrawn: true},
		{n: 7, writer: byChecks, content: lockDoc(3, "cancelled"), canceled: true},
		{n: 8, writer: byOther, content: lockDoc(3, "other")},
		{n: 9, writer: byNull, content: lockDoc(3, "null")},
		{n: 10, writer: byPerson, content: lockDoc(3, "person")},
		{n: 11, writer: byNoName, content: lockDoc(3, "no-name")},
	}
	api := newLockAPI(t, 3, versions)
	m, src, _, err := readStepManifest(t.Context(), api.client, lockSnapshot(t, 3), nil, nil, "verify", lockBefore, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if len(m.Steps) != 1 || m.Steps[0].ID != "relocked" {
		t.Errorf("ran the manifest %+v, want the step relocked", m.Steps)
	}
	if src.Artifact != "check-lock" || src.Version != 4 || src.File != "check-lock.json" || string(src.Data) != lockDoc(3, "relocked") {
		t.Errorf("source %+v %q, want version 4 and its file", src, src.Data)
	}
}

// TestALockOfTheCriteriaRunsWhenNoNewerOneCounts runs the newer of two versions that
// write-checks pushed for criteria 3 when each version above them for criteria 3 is
// withdrawn, cancelled or of another workflow.
func TestALockOfTheCriteriaRunsWhenNoNewerOneCounts(t *testing.T) {
	for name, newer := range map[string]lockVersion{
		"withdrawn":        {n: 3, writer: byChecks, content: lockDoc(3, "newer"), withdrawn: true},
		"cancelled":        {n: 3, writer: byChecks, content: lockDoc(3, "newer"), canceled: true},
		"another workflow": {n: 3, writer: byOther, content: lockDoc(3, "newer")},
	} {
		api := newLockAPI(t, 3, []lockVersion{{n: 1, writer: byChecks, content: lockDoc(3, "first")},
			{n: 2, writer: byChecks, content: lockDoc(3, "pinned")}, newer})
		m, src, _, err := readStepManifest(t.Context(), api.client, lockSnapshot(t, 3), nil, nil, "verify", lockBefore, time.Hour)
		if err != nil || len(m.Steps) != 1 || m.Steps[0].ID != "pinned" || src.Version != 2 {
			t.Errorf("%s: ran %+v of version %d (%v), want the step pinned of version 2", name, m, src.Version, err)
		}
	}
}

// TestNoLockOfThePushingWorkflowStopsTheRun stops a run whose versions for the approved
// criteria come from another workflow, a run with no workflow or a person, and a run whose
// lock has no version at all, with the line that starts with its fix.
func TestNoLockOfThePushingWorkflowStopsTheRun(t *testing.T) {
	want := "Run the workflow write-checks so that it pushes check-lock for version 3 of check-criteria, then take the work item in again.\n" +
		"  The workflow verify runs the steps of that version before its session, and the work item has no such version; the code is used"
	for name, versions := range map[string][]lockVersion{
		"other writers": {{n: 1, writer: byOther, content: lockDoc(3, "a")}, {n: 2, writer: byNull, content: lockDoc(3, "b")},
			{n: 3, writer: byPerson, content: lockDoc(3, "c")}},
		"another criteria": {{n: 1, writer: byChecks, content: lockDoc(2, "a")}},
		"no version":       nil,
	} {
		api := newLockAPI(t, 3, versions)
		_, _, _, err := readStepManifest(t.Context(), api.client, lockSnapshot(t, 3), nil, nil, "verify", lockBefore, time.Hour)
		if err == nil || err.Error() != want {
			t.Errorf("%s: %v, want\n%s", name, err, want)
		}
	}
}

// TestALockThatCannotBeReadStopsTheRun stops on a version of the pushing workflow whose
// document qory cannot read, before an earlier version of the same criteria, and on a
// pinned version with no step manifest: each closes harness_invalid.
func TestALockThatCannotBeReadStopsTheRun(t *testing.T) {
	for name, c := range map[string]struct {
		v    lockVersion
		what string
	}{
		"not JSON":     {lockVersion{n: 2, writer: byChecks, content: "not json"}, "is not one JSON object in check-lock.json"},
		"a JSON array": {lockVersion{n: 2, writer: byChecks, content: "[]"}, "is not one JSON object in check-lock.json"},
		"another file": {lockVersion{n: 2, writer: byChecks, content: lockDoc(3, "a"), filename: "lock.json"}, "has 1 files, and qory reads only the file check-lock.json"},
		"no manifest":  {lockVersion{n: 2, writer: byChecks, content: `{"criteria": {"version": 3}}`}, "has no member step_manifest"},
	} {
		api := newLockAPI(t, 3, []lockVersion{{n: 1, writer: byChecks, content: lockDoc(3, "earlier")}, c.v})
		_, _, _, err := readStepManifest(t.Context(), api.client, lockSnapshot(t, 3), nil, nil, "verify", lockBefore, time.Hour)
		want := "Have the workflow write-checks push a version of check-lock that has its steps, then take the work item in again.\n" +
			"  Version 2 of check-lock " + c.what + ", so the steps of verify did not run; the code is used"
		if err == nil || err.Error() != want || !endCodeIs(err, contracts.EndCodeHarnessInvalid) {
			t.Errorf("%s: %v, want\n%s", name, err, want)
		}
	}
}

// TestTheCriteriaMemberIsAWholeNumber pins a lock only by the digits of the approved
// version: a string, a fraction, an exponent or a missing object never match.
func TestTheCriteriaMemberIsAWholeNumber(t *testing.T) {
	doc := func(criteria string) map[string]json.RawMessage {
		var d map[string]json.RawMessage
		if err := json.Unmarshal([]byte(`{"criteria": `+criteria+`}`), &d); err != nil {
			t.Fatal(err)
		}
		return d
	}
	for criteria, want := range map[string]bool{
		`{"version": 3}`: true, `{"version":  3 }`: true, `{"version": "3"}`: false, `{"version": 3.0}`: false,
		`{"version": 3e0}`: false, `{"version": -3}`: false, `{}`: false, `[3]`: false, `3`: false,
	} {
		if got := pinnedTo(doc(criteria), "criteria.version", 3); got != want {
			t.Errorf("%s: %v, want %v", criteria, got, want)
		}
	}
}

// TestSeveralLocksNoneMainStopTheRun stops when the work item has two artifacts of the
// lock type and neither is named main; with one named main, that one is read.
func TestSeveralLocksNoneMainStopTheRun(t *testing.T) {
	versions := []lockVersion{{n: 1, writer: byChecks, content: lockDoc(3, "a")}}
	api := newLockAPI(t, 3, versions, "first", "second")
	_, _, _, err := readStepManifest(t.Context(), api.client, lockSnapshot(t, 3), nil, nil, "verify", lockBefore, time.Hour)
	want := "Have the workflow write-checks push check-lock under the name main, then take the work item in again.\n" +
		"  The work item has 2 artifacts of check-lock and none is named main, so qory cannot tell which one has the steps of verify; the code is used"
	if err == nil || err.Error() != want {
		t.Errorf("%v, want\n%s", err, want)
	}
	api = newLockAPI(t, 3, versions, "first", "main")
	if _, src, _, err := readStepManifest(t.Context(), api.client, lockSnapshot(t, 3), nil, nil, "verify", lockBefore, time.Hour); err != nil || src.Version != 1 {
		t.Errorf("with main: %+v, %v", src, err)
	}
}

// TestARefusedManifestStopsTheRun stops on a manifest that the reader refuses, with the
// reader's fix first and the version on the last line, harness_invalid; a step's minutes
// over the run's time limit is refused too.
func TestARefusedManifestStopsTheRun(t *testing.T) {
	api := newLockAPI(t, 3, []lockVersion{{n: 4, writer: byChecks, content: lockDoc(3, "a")}})
	_, _, _, err := readStepManifest(t.Context(), api.client, lockSnapshot(t, 3), nil, nil, "verify", lockBefore, 2*time.Minute)
	want := "Set minutes of step a to at most 2, the run's time limit.\n  The step has 5.\n" +
		"  The steps are in version 4 of check-lock, which the workflow write-checks pushed, so none of them ran; the code is used"
	if err == nil || err.Error() != want || !endCodeIs(err, contracts.EndCodeHarnessInvalid) {
		t.Errorf("%v, want\n%s", err, want)
	}
}

// TestARunThatCannotReadArtifactsStops stops a run with no run API, with no snapshot, and
// one whose server has the artifacts off, with the line for such a run: no version can be
// approved there.
func TestARunThatCannotReadArtifactsStops(t *testing.T) {
	want := "Run this workflow from a Qory Apiary that serves the work item's artifacts, then take the work item in again.\n" +
		"  The workflow verify runs the steps of a version of check-lock before its session, and this run cannot read the work item's artifacts; the code is used"
	off := httptest.NewServer(http.NotFoundHandler())
	t.Cleanup(off.Close)
	offClient, err := runapi.New(off.URL+"/v1/runs/r", off.Client())
	if err != nil {
		t.Fatal(err)
	}
	api := newLockAPI(t, 3, nil)
	for name, c := range map[string]struct {
		client   *runapi.Client
		snapshot string
	}{
		"no run API":  {nil, lockSnapshot(t, 3)},
		"no snapshot": {api.client, ""},
		"feature off": {offClient, lockSnapshot(t, 3)},
	} {
		_, _, _, err := readStepManifest(t.Context(), c.client, c.snapshot, nil, nil, "verify", lockBefore, time.Hour)
		if err == nil || err.Error() != want {
			t.Errorf("%s: %v, want\n%s", name, err, want)
		}
	}
}

// TestTheCriteriaComeFromTheSnapshot pins the lock to the criteria version that the
// session's snapshot has, not to a newer approval that the run API shows later.
func TestTheCriteriaComeFromTheSnapshot(t *testing.T) {
	api := newLockAPI(t, 4, []lockVersion{{n: 1, writer: byChecks, content: lockDoc(3, "three")},
		{n: 2, writer: byChecks, content: lockDoc(4, "four")}})
	m, _, criteria, err := readStepManifest(t.Context(), api.client, lockSnapshot(t, 3), nil, nil, "verify", lockBefore, time.Hour)
	if err != nil || m.Steps[0].ID != "three" || criteria.Number != 3 {
		t.Fatalf("%+v, criteria %d, %v, want the lock of criteria 3", m, criteria.Number, err)
	}
	// A snapshot with no approved criteria stops as beforeSessionVersion does.
	empty := t.TempDir()
	if err := os.WriteFile(filepath.Join(empty, indexFile), []byte(`{"artifacts":[]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	_, _, _, err = readStepManifest(t.Context(), api.client, empty, nil, nil, "verify", lockBefore, time.Hour)
	if err == nil || !strings.HasPrefix(err.Error(), "Approve a version of the artifact this workflow needs") {
		t.Errorf("%v, want the stop of no approved version", err)
	}
	var reason *reasonError
	if errors.As(err, &reason) {
		t.Errorf("the stop of no approved version has the end code %s", reason.code)
	}
}
