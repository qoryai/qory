package cmd

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/qoryai/integrations/contracts"

	"github.com/qoryai/qory/internal/runapi"
)

const verifiedCommit = "1111111111111111111111111111111111111111"

// runCriteria3 is the acceptance criteria version that the run of the tests reads: version 3.
var runCriteria3 = criteriaVersion{number: 3}

// verificationOf is a verification of commit on version 3 of the acceptance criteria with
// the members rows and failed, each the items of its array.
func verificationOf(commit, rows, failed string) []byte {
	return verificationOn(commit, 3, rows, failed)
}

// verificationOn is [verificationOf] on version criteria of the acceptance criteria.
func verificationOn(commit string, criteria int, rows, failed string) []byte {
	return []byte(fmt.Sprintf(`{"target_version":%q,"criteria_version":%d,"matrix":[%s],"failed_scenarios":[%s],"model_families":["example"]}`,
		commit, criteria, rows, failed))
}

// shownEvents is each event as "<kind> <by> <source kind>/<source name or id>".
func shownEvents(events []contracts.FindingsPostEvent) []string {
	var out []string
	for _, e := range events {
		what := e.ID
		if e.Source != nil {
			what = e.Source.Kind + "/" + e.Source.Name
		}
		out = append(out, e.Kind+" "+e.By+" "+what)
	}
	return out
}

// openFinding is an open blocking finding of the stage verify with the source.
func openFinding(id, kind, name string) contracts.Finding {
	return contracts.Finding{ID: id, Stage: "verify", State: stateOpen, Severity: "blocking", Source: contracts.FindingSource{Kind: kind, Name: name}}
}

// TestReadVerificationCountsOnlyAVerificationOfTheCommit: a verification of the commit
// gives one failure for each not_met row and each failed scenario, with the scenario's
// title and never its id; any file that is not a verification of the commit counts as none.
func TestReadVerificationCountsOnlyAVerificationOfTheCommit(t *testing.T) {
	met := `{"criterion":"ac-1","state":"met","evidence":"The check passed."}`
	failures, judged, _, cause := readVerification(verificationOf(verifiedCommit, met+`,{"criterion":"ac-2","state":"not_met","evidence":"The check failed: exit 1."}`,
		`{"scenario":"scenario-2","cause":"The page showed an error."},{"scenario":"scenario-3","cause":"The app did not start."}`), verifiedCommit, runCriteria3,
		map[string]string{"scenario-2": "Read the new hours"})
	if cause != "" || len(failures) != 3 || !maps.Equal(judged, map[string]string{"ac-1": "met"}) {
		t.Fatalf("got %d failures, the judged criteria %v and the cause %q, want 3, ac-1 met and none", len(failures), judged, cause)
	}
	want := []verificationFailure{
		{sourceCriterion, "ac-2", checkText{point: "AC-2 is not met.", problem: "The check failed: exit 1.",
			fix: "Change the work so that the check of AC-2 passes, then push the change."}},
		{sourceScenario, "scenario-2", checkText{point: `Demo "Read the new hours" failed.`, problem: "The page showed an error.",
			fix: `Fix the cause, then push the change so that "Read the new hours" runs on the new commit.`}},
		{sourceScenario, "scenario-3", checkText{point: "A demo failed.", problem: "The app did not start.",
			fix: "Fix the cause, then push the change so that the demo runs on the new commit."}},
	}
	if !slices.Equal(failures, want) {
		t.Errorf("the failures are %+v, want %+v", failures, want)
	}
	if failures, _, _, cause := readVerification(verificationOf(verifiedCommit, met, ""), verifiedCommit, runCriteria3, nil); cause != "" || len(failures) != 0 {
		t.Errorf("a verification with every criterion met gave %+v, cause %q", failures, cause)
	}
	person := verificationOf(verifiedCommit, met+`,{"criterion":"ac-2","state":"person","proof":[{"type":"screenshot","file":"scenario-1-step-2.png"}]}`, "")
	person = []byte(strings.Replace(string(person), `"model_families"`, `"sensitive_areas":[{"area":"payments","files":["src/pay.go"]}],"model_families"`, 1))
	if failures, judged, _, cause := readVerification(person, verifiedCommit, runCriteria3, nil); cause != "" || len(failures) != 0 ||
		!maps.Equal(judged, map[string]string{"ac-1": "met", "ac-2": "person"}) {
		t.Errorf("a verification with a row that a person judges gave %+v, the judged criteria %v and the cause %q", failures, judged, cause)
	}
	if _, _, _, cause := readVerification(verificationOf(verifiedCommit, `{"criterion":"ac-3","state":"not_met","evidence":"x"}`, ""), verifiedCommit, runCriteria3, nil); cause != "" {
		t.Errorf("a verification with one criterion that is not met is not read: %s", cause)
	}
	older := `The verification checked version 2 of the acceptance criteria, not version 3.`
	for name, c := range map[string]struct {
		data     []byte
		criteria criteriaVersion
		point    string
		cause    string
	}{
		"no file":             {nil, runCriteria3, textNoVerification, "The stage has no version of the verification."},
		"no JSON":             {[]byte("matrix"), runCriteria3, textVerificationUnread, "The newest verification is no JSON object with the members of a verification."},
		"another commit":      {verificationOf(strings.Repeat("2", 40), met, ""), runCriteria3, textVerificationUnread, `The target_version of the newest verification is "` + strings.Repeat("2", 40) + `", and the review reads commit ` + verifiedCommit + "."},
		"no failed_scenarios": {[]byte(fmt.Sprintf(`{"target_version":%q,"criteria_version":3,"matrix":[]}`, verifiedCommit)), runCriteria3, textVerificationUnread, "The newest verification has no failed_scenarios."},
		"no matrix":           {[]byte(fmt.Sprintf(`{"target_version":%q,"criteria_version":3,"failed_scenarios":[]}`, verifiedCommit)), runCriteria3, textVerificationUnread, "The newest verification has no matrix."},
		"no criteria_version": {[]byte(fmt.Sprintf(`{"target_version":%q,"matrix":[%s],"failed_scenarios":[]}`, verifiedCommit, met)), runCriteria3, textVerificationUnread, "The newest verification has no criteria_version."},
		"older criteria":      {verificationOn(verifiedCommit, 2, met, ""), runCriteria3, textOlderCriteria, older},
		"newer criteria":      {verificationOn(verifiedCommit, 4, met, ""), runCriteria3, textOlderCriteria, `The verification checked version 4 of the acceptance criteria, not version 3.`},
		"unread criteria":     {verificationOf(verifiedCommit, met, ""), criteriaVersion{number: 3, why: "Version 3 of the acceptance criteria has more than 16 MiB."}, textCriteriaUnread, "Version 3 of the acceptance criteria has more than 16 MiB."},
		"no criterion at all": {verificationOf(verifiedCommit, "", ""), runCriteria3, textVerificationUnread, "The matrix of the newest verification is empty, so it checked no acceptance criterion."},
		"only a scenario":     {verificationOf(verifiedCommit, "", `{"scenario":"scenario-1","cause":"x"}`), runCriteria3, textVerificationUnread, "The matrix of the newest verification is empty, so it checked no acceptance criterion."},
		"another state":       {verificationOf(verifiedCommit, `{"criterion":"ac-1","state":"passed","evidence":"x"}`, ""), runCriteria3, textVerificationUnread, `The newest verification has the state "passed" for ac-1, and a state is met, not_met or person.`},
		"another criterion":   {verificationOf(verifiedCommit, `{"criterion":"AC 1","state":"met","evidence":"x"}`, ""), runCriteria3, textVerificationUnread, `The newest verification has the criterion id "AC 1", which has another form than the format allows.`},
		"another scenario":    {verificationOf(verifiedCommit, met, `{"scenario":"demo","cause":"x"}`), runCriteria3, textVerificationUnread, `The newest verification has the scenario id "demo", which has another form than the format allows.`},
	} {
		if failures, judged, point, cause := readVerification(c.data, verifiedCommit, c.criteria, nil); point != c.point || cause != c.cause || failures != nil || judged != nil {
			t.Errorf("%s: the point is %q and the cause %q with %v and %v, want %q, %q and nothing read", name, point, cause, failures, judged, c.point, c.cause)
		}
	}
}

// TestAWorkItemWithNoCriteriaNeedsNoCriterionVerified: with no acceptance criteria, a
// verification that lists no criterion is read, with any criteria_version or none, and
// the open finding of a criterion closes; a failed scenario is still a failure. No
// verification, and one of another commit, still count as none, and the problem of their
// finding says nothing of acceptance criteria.
func TestAWorkItemWithNoCriteriaNeedsNoCriterionVerified(t *testing.T) {
	none := criteriaVersion{none: true, ids: []string{}}
	w := where{stage: "verify"}
	found := contracts.Findings{Findings: []contracts.Finding{openFinding("f4", sourceCriterion, "ac-4")}}
	noVersion := []byte(fmt.Sprintf(`{"target_version":%q,"matrix":[],"failed_scenarios":[]}`, verifiedCommit))
	for name, c := range map[string]struct {
		data []byte
		want []string
	}{
		"no criteria_version": {noVersion, []string{"close_fixed locked-checks f4"}},
		"a criteria_version":  {verificationOn(verifiedCommit, 1, "", ""), []string{"close_fixed locked-checks f4"}},
		"a failed scenario": {verificationOn(verifiedCommit, 1, "", `{"scenario":"scenario-1","cause":"x"}`),
			[]string{"raise demo-evidence scenario/scenario-1", "close_fixed locked-checks f4"}},
		"no verification": {nil, []string{"raise verification check/verification"}},
		"another commit":  {verificationOn(strings.Repeat("2", 40), 1, "", ""), []string{"raise verification check/verification"}},
	} {
		events := w.verificationEvents(&refs{}, found, c.data, verifiedCommit, none, nil, nil, nil)
		if got := shownEvents(events); !slices.Equal(got, c.want) {
			t.Errorf("%s: the events are %q, want %q", name, got, c.want)
		}
		if strings.Contains(events[0].Problem, "criterion") {
			t.Errorf("%s: the problem is %q", name, events[0].Problem)
		}
	}
	if events := w.verificationEvents(&refs{}, found, noVersion, verifiedCommit, none, nil, nil, nil); events[0].Reason != "The acceptance criteria no longer have this criterion." {
		t.Errorf("the reason is %q", events[0].Reason)
	}
}

// TestLiveCriterionIDsLeaveOutTheRemoved: the ids are those of the criteria that are not
// removed, in the order of the document, with the last entry of an id counting; a
// document with no list criteria is not read.
func TestLiveCriterionIDsLeaveOutTheRemoved(t *testing.T) {
	for _, c := range []struct {
		doc  string
		ids  []string
		read bool
	}{
		{`{"summary":"s","criteria":[{"id":"ac-1","text":"t","check":"Tests"},{"id":"ac-2","text":"t","check":"Tests","removed":{"reason":"r"}},{"id":"ac-3","text":"t","check":"Tests"}]}`, []string{"ac-1", "ac-3"}, true},
		{`{"criteria":[{"id":"ac-1"},{"id":"ac-2"},{"id":"ac-1","removed":{"reason":"r"}}]}`, []string{"ac-2"}, true},
		{`{"criteria":[{"id":"ac-1","removed":null}]}`, []string{"ac-1"}, true},
		{`{"criteria":[{"id":"ac-1","removed":{"reason":"r"}}]}`, []string{}, true},
		{`{"summary":"s"}`, nil, false},
		{`[]`, nil, false},
		{`not json`, nil, false},
	} {
		ids, _, ok := liveCriterionIDs([]byte(c.doc))
		if ok != c.read || !slices.Equal(ids, c.ids) {
			t.Errorf("%s: got %q and %v, want %q and %v", c.doc, ids, ok, c.ids, c.read)
		}
	}
}

// TestACriterionThatTheVerificationLeavesOutIsNotVerified: each live criterion of the
// run's acceptance criteria that matrix does not list is one failure, raised once, or its
// open finding repeated once.
func TestACriterionThatTheVerificationLeavesOutIsNotVerified(t *testing.T) {
	criteria := criteriaVersion{number: 3, ids: []string{"ac-1", "ac-2", "ac-3"}}
	data := verificationOf(verifiedCommit, `{"criterion":"ac-1","state":"met","evidence":"ok"},{"criterion":"ac-3","state":"not_met","evidence":"no service"}`, "")
	failures, judged, _, cause := readVerification(data, verifiedCommit, criteria, nil)
	want := []verificationFailure{
		{sourceCriterion, "ac-3", checkText{point: "AC-3 is not met.", problem: "no service",
			fix: "Change the work so that the check of AC-3 passes, then push the change."}},
		{sourceCriterion, "ac-2", checkText{point: "AC-2 was not verified.", problem: "The verification does not list it.",
			fix: "Start the stage again from the work item so that Verify checks AC-2."}},
	}
	if cause != "" || judged["ac-1"] != "met" || !slices.Equal(failures, want) {
		t.Errorf("got %+v, %v and the cause %q, want %+v", failures, judged, cause, want)
	}
	w := where{stage: "verify"}
	if got, want := shownEvents(w.verificationEvents(&refs{}, contracts.Findings{}, data, verifiedCommit, criteria, nil, nil, nil)),
		[]string{"raise locked-checks criterion/ac-3", "raise locked-checks criterion/ac-2"}; !slices.Equal(got, want) {
		t.Errorf("no open finding gave %q, want %q", got, want)
	}
	f2 := openFinding("f2", sourceCriterion, "ac-2")
	f2.Proof = "The verification does not list it."
	found := contracts.Findings{Findings: []contracts.Finding{f2}}
	if got, want := shownEvents(w.verificationEvents(&refs{}, found, data, verifiedCommit, criteria, nil, nil, nil)),
		[]string{"raise locked-checks criterion/ac-3", "repeat locked-checks f2"}; !slices.Equal(got, want) {
		t.Errorf("an open finding of ac-2 gave %q, want %q", got, want)
	}
}

// TestTheFindingOfARemovedCriterionCloses: the open finding of a criterion that the
// criteria of the run no longer have, or have removed, closes; with criteria that qory
// did not read, it is repeated.
func TestTheFindingOfARemovedCriterionCloses(t *testing.T) {
	w := where{stage: "verify"}
	found := contracts.Findings{Findings: []contracts.Finding{openFinding("f4", sourceCriterion, "ac-4")}}
	data := verificationOf(verifiedCommit, `{"criterion":"ac-1","state":"met","evidence":"ok"}`, "")
	events := w.verificationEvents(&refs{}, found, data, verifiedCommit, criteriaVersion{number: 3, ids: []string{"ac-1"}}, nil, nil, nil)
	if got, want := shownEvents(events), []string{"close_fixed locked-checks f4"}; !slices.Equal(got, want) ||
		events[0].Reason != "The acceptance criteria no longer have this criterion." {
		t.Errorf("a removed criterion gave %q: %+v, want %q", got, events, want)
	}
	if got, want := shownEvents(w.verificationEvents(&refs{}, found, data, verifiedCommit, runCriteria3, nil, nil, nil)), []string{"repeat locked-checks f4"}; !slices.Equal(got, want) {
		t.Errorf("criteria with no ids gave %q, want %q", got, want)
	}
}

// TestVerificationEventsRaiseRepeatAndCloseByTheVerification: with no verification of the
// commit, the check finding verification is raised, or repeated while it is open, and the
// findings of the criteria stay. A verification closes it, raises a finding for a new
// failure, repeats the open finding of a criterion that still fails, and closes the open
// finding of a criterion that it records as met or for a person to judge, unless the step
// results have it as not met, and of a scenario that it no longer records as failed. The
// open finding of a criterion that it leaves out is repeated, not closed: no check shows
// that criterion as met. A stored verification that qory cannot read has another point
// than none, with the cause in the problem. A finding of another stage or of a reviewer
// gets no event.
func TestVerificationEventsRaiseRepeatAndCloseByTheVerification(t *testing.T) {
	w := where{stage: "verify"}
	other := openFinding("f9", sourceCriterion, "ac-1")
	other.Stage = "build"
	f2 := openFinding("f2", sourceCriterion, "ac-2")
	f2.Proof = "exit 1"
	found := contracts.Findings{Findings: []contracts.Finding{
		openFinding("f1", sourceCriterion, "ac-1"), f2,
		openFinding("f3", sourceScenario, "scenario-1"), openFinding("f4", sourceReviewer, "tamper-reviewer"), other,
	}}
	none := w.verificationEvents(&refs{}, found, nil, verifiedCommit, runCriteria3, nil, nil, nil)
	if got, want := shownEvents(none), []string{"raise verification check/verification"}; !slices.Equal(got, want) {
		t.Fatalf("no verification gave %q, want %q", got, want)
	}
	if e := none[0]; e.Point != "Verify stored no verification for this commit." || e.Severity != "blocking" || e.Stage != "verify" ||
		e.Problem != "The stage has no version of the verification. So no acceptance criterion counts as checked." || e.Fix == "" || e.Proof == "" || e.Place == nil || e.Place.Quote != e.Point {
		t.Errorf("the raise is %+v", e)
	}
	unread := w.verificationEvents(&refs{}, found, verificationOf(verifiedCommit, "", ""), verifiedCommit, runCriteria3, nil, nil, nil)
	if len(unread) != 1 || unread[0].Point != "The stage has no verification of this commit that qory can read." ||
		!strings.HasPrefix(unread[0].Problem, "The matrix of the newest verification is empty") {
		t.Errorf("a verification that checked no criterion gave %+v", unread)
	}
	// An earlier round's verification of the same commit, on criteria version 2, counts as
	// none when the run reads version 3: the criteria of ac-1 stay open.
	stale := w.verificationEvents(&refs{}, found, verificationOn(verifiedCommit, 2, `{"criterion":"ac-1","state":"met","evidence":"ok"}`, ""), verifiedCommit, runCriteria3, nil, nil, nil)
	if got, want := shownEvents(stale), []string{"raise verification check/verification"}; !slices.Equal(got, want) ||
		stale[0].Point != "Verify stored no verification of the newest acceptance criteria." ||
		stale[0].Problem != "The verification checked version 2 of the acceptance criteria, not version 3. So no acceptance criterion counts as checked." ||
		stale[0].Fix != "Verify again on the newest acceptance criteria." {
		t.Errorf("a verification of older criteria gave %q: %+v", got, stale)
	}
	unreadCriteria := w.verificationEvents(&refs{}, found, verificationOf(verifiedCommit, `{"criterion":"ac-1","state":"met","evidence":"ok"}`, ""), verifiedCommit,
		criteriaVersion{number: 3, why: "Version 3 of the acceptance criteria has more than 16 MiB."}, nil, nil, nil)
	if len(unreadCriteria) != 1 || unreadCriteria[0].Point != "The acceptance criteria could not be read." ||
		unreadCriteria[0].Fix != "Start the stage again." {
		t.Errorf("criteria that qory cannot read gave %+v", unreadCriteria)
	}
	found.Findings = append(found.Findings, openFinding("f5", sourceCheck, verificationType))
	if got, want := shownEvents(w.verificationEvents(&refs{}, found, []byte("{}"), verifiedCommit, runCriteria3, nil, nil, nil)), []string{"repeat verification f5"}; !slices.Equal(got, want) {
		t.Errorf("no verification, with the finding open, gave %q, want %q", got, want)
	}
	if got, want := shownEvents(w.verificationEvents(&refs{}, found, verificationOn(verifiedCommit, 2, `{"criterion":"ac-1","state":"met","evidence":"ok"}`, ""), verifiedCommit, runCriteria3, nil, nil, nil)),
		[]string{"repeat verification f5"}; !slices.Equal(got, want) {
		t.Errorf("a verification of older criteria, with the finding open, gave %q, want %q", got, want)
	}
	data := verificationOf(verifiedCommit, `{"criterion":"ac-1","state":"met","evidence":"ok"},{"criterion":"ac-2","state":"not_met","evidence":"exit 1"},`+
		`{"criterion":"ac-3","state":"not_met","evidence":"no service"}`, "")
	got := shownEvents(w.verificationEvents(&refs{}, found, data, verifiedCommit, runCriteria3, nil, nil, nil))
	want := []string{"close_fixed verification f5", "repeat locked-checks f2", "raise locked-checks criterion/ac-3",
		"close_fixed locked-checks f1", "close_fixed demo-evidence f3"}
	if !slices.Equal(got, want) {
		t.Errorf("a verification gave %q, want %q", got, want)
	}
	// The next verification leaves ac-2 out and has ac-1 as met: f2 stays open.
	left := verificationOf(verifiedCommit, `{"criterion":"ac-1","state":"met","evidence":"ok"}`, "")
	got = shownEvents(w.verificationEvents(&refs{}, found, left, verifiedCommit, runCriteria3, nil, nil, nil))
	want = []string{"close_fixed verification f5", "close_fixed locked-checks f1", "repeat locked-checks f2", "close_fixed demo-evidence f3"}
	if !slices.Equal(got, want) {
		t.Errorf("a verification that leaves ac-2 out gave %q, want %q", got, want)
	}
	// The next verification has ac-2 for a person to judge: f2 closes, unless the step
	// results have ac-2 as not met.
	person := verificationOf(verifiedCommit, `{"criterion":"ac-1","state":"met","evidence":"ok"},`+
		`{"criterion":"ac-2","state":"person","proof":[{"type":"screenshot","file":"scenario-1-step-2.png"}]}`, "")
	events := w.verificationEvents(&refs{}, found, person, verifiedCommit, runCriteria3, nil, nil, nil)
	want = []string{"close_fixed verification f5", "close_fixed locked-checks f1", "close_fixed locked-checks f2", "close_fixed demo-evidence f3"}
	if got = shownEvents(events); !slices.Equal(got, want) || events[2].Reason != "The verification of this commit has the criterion for a person to judge." {
		t.Errorf("a verification with ac-2 for a person gave %q: %+v, want %q", got, events, want)
	}
	found.Findings[1].Proof = "Locked check ac-2-1 failed."
	got = shownEvents(w.verificationEvents(&refs{}, found, person, verifiedCommit, runCriteria3, nil, map[string]string{"ac-2": "Locked check ac-2-1 failed."}, nil))
	want = []string{"close_fixed verification f5", "repeat locked-checks f2", "close_fixed locked-checks f1", "close_fixed demo-evidence f3"}
	if !slices.Equal(got, want) {
		t.Errorf("a person row of a criterion that the steps have as not met gave %q, want %q", got, want)
	}
}

// writeStepRecord writes result.json of the step id of the first pass in results.
func writeStepRecord(t *testing.T, results, id, record string) {
	t.Helper()
	dir := filepath.Join(results, passFirst, id)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "result.json"), []byte(record), 0o644); err != nil {
		t.Fatal(err)
	}
}

// TestLockedCheckFailureHasOneCauseForEachStep is the point of the finding of a step for
// each way that its result is no pass, with the first cause when a record has several, and
// no finding for a step that exited with 0.
func TestLockedCheckFailureHasOneCauseForEachStep(t *testing.T) {
	record := func(rest string) string {
		return `{"id":"check","pass":"first","state":"ran","stop":null,"install":[],"read_only":[],` + rest + `}`
	}
	for _, c := range []struct{ name, record, point string }{
		{"exit 0", record(`"exit":0,"signal":null,"timed_out":false,"limit":null,"oom_killed":false,"ms":5`), ""},
		{"no file", "", "Locked check check has no result."},
		{"no JSON", "{", "Locked check check has no result."},
		{"the record of another step", strings.Replace(record(`"exit":0`), `"id":"check"`, `"id":"other"`, 1), "Locked check check has no result."},
		{"stopped", `{"id":"check","pass":"first","state":"stopped","stop":"Give the run a longer time limit, then run it again: time ran out before this step.","install":[]}`,
			"Locked check check did not run to its end."},
		{"exit 1", record(`"exit":1,"signal":null,"timed_out":false,"oom_killed":false`), "Locked check check failed with exit status 1."},
		{"a signal", record(`"exit":null,"signal":15,"timed_out":false,"oom_killed":false`), "Locked check check was stopped by signal TERM."},
		{"a signal with no name", record(`"exit":null,"signal":40,"timed_out":false,"oom_killed":false`), "Locked check check was stopped by signal 40."},
		{"out of memory, with its signal", record(`"exit":null,"signal":9,"timed_out":false,"oom_killed":true`),
			"Locked check check was stopped because it used more memory than the run allows."},
		{"the time limit, with its signal", record(`"exit":null,"signal":9,"timed_out":true,"limit":"minutes","oom_killed":false`),
			"Locked check check was stopped at its time limit."},
		{"a failed install", `{"id":"check","pass":"first","state":"ran","stop":null,"exit":null,"signal":null,"timed_out":null,"install":[{"exit":0,"signal":null,"timed_out":false,"ms":1},{"exit":2,"signal":null,"timed_out":false,"ms":1}]}`,
			"An install before locked check check failed, so the check did not run."},
		{"no exit status", record(`"exit":null,"signal":null,"timed_out":false,"oom_killed":false`), "Locked check check failed with no exit status."},
	} {
		results := t.TempDir()
		if c.record != "" {
			writeStepRecord(t, results, "check", c.record)
		}
		got, failed := lockedCheckFailure(results, passFirst, "check")
		if failed != (c.point != "") || got.point != c.point {
			t.Errorf("%s: the point is %q (failed %v), want %q", c.name, got.point, failed, c.point)
		}
		if failed && got.fix == "" {
			t.Errorf("%s: the finding has no fix", c.name)
		}
		if strings.Contains(got.problem, results) {
			t.Errorf("%s: the problem %q has a path of the machine", c.name, got.problem)
		}
	}
}

// TestAMembersPointOfALockedCheckHasTheCriterionAndNoStepID: each form of the point of
// [lockedCheckFailure] has the criterion of the step's id, and an id of another form gives
// no name.
func TestAMembersPointOfALockedCheckHasTheCriterionAndNoStepID(t *testing.T) {
	results := t.TempDir()
	const ran = `"stop":null,"exit":null,"signal":null,"timed_out":false,"oom_killed":false,"install":[]`
	for _, c := range []struct{ state, members, want string }{
		{"", "", " has no result."},
		{"stopped", `"stop":"The app did not start."`, " did not run to its end."},
		{"ran", strings.Replace(ran, `"timed_out":false`, `"timed_out":true`, 1), " was stopped at its time limit."},
		{"ran", strings.Replace(ran, `"oom_killed":false`, `"oom_killed":true`, 1), " was stopped because it used more memory than the run allows."},
		{"ran", strings.Replace(ran, `"signal":null`, `"signal":9`, 1), " was stopped by signal KILL."},
		{"ran", strings.Replace(ran, `"exit":null`, `"exit":1`, 1), " failed with exit status 1."},
		{"ran", strings.Replace(ran, `"install":[]`, `"install":[{"exit":1}]`, 1), ""},
	} {
		for id, name := range map[string]string{"ac-2-1": "check of AC-2", "film": "check"} {
			if c.state != "" {
				writeStepRecord(t, results, id, fmt.Sprintf(`{"id":%q,"pass":"first","state":%q,%s}`, id, c.state, c.members))
			}
			failure, _ := lockedCheckFailure(results, passFirst, id)
			want := "A " + name + c.want
			if c.want == "" {
				want = "An install before a " + name + " failed, so the check did not run."
			}
			if got := shownCheckPoint(failure.point, id); got != want {
				t.Errorf("the point is %q, want %q", got, want)
			}
		}
	}
}

// TestStepEventsRaiseOneFindingForEachFailedStepAndCloseTheRest: a step of the first pass
// with no pass raises the check finding locked-check-<id>, or repeats the open one; the
// open finding of a step that passes now, and of a step that the manifest no longer has,
// closes. The second pass raises none.
func TestStepEventsRaiseOneFindingForEachFailedStepAndCloseTheRest(t *testing.T) {
	results := t.TempDir()
	pass := `{"id":"%s","pass":"first","state":"ran","stop":null,"exit":%d,"signal":null,"timed_out":false,"oom_killed":false,"install":[]}`
	writeStepRecord(t, results, "a", fmt.Sprintf(pass, "a", 0))
	writeStepRecord(t, results, "b", fmt.Sprintf(pass, "b", 1))
	writeStepRecord(t, results, "ac-2-1", fmt.Sprintf(pass, "ac-2-1", 2))
	if err := os.MkdirAll(filepath.Join(results, passSecond, "a"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(results, passSecond, "a", "result.json"), []byte(strings.Replace(fmt.Sprintf(pass, "a", 1), "first", "second", 1)), 0o644); err != nil {
		t.Fatal(err)
	}
	found := contracts.Findings{Findings: []contracts.Finding{
		openFinding("f1", sourceCheck, "locked-check-a"), openFinding("f2", sourceCheck, "locked-check-b"),
		openFinding("f3", sourceCheck, "locked-check-gone"), openFinding("f4", sourceCheck, "suite"),
	}}
	events := where{stage: "verify"}.stepEvents(&refs{}, found, results, []string{"a", "b", "ac-2-1", "d"})
	want := []string{"repeat locked-checks f2", "raise locked-checks check/locked-check-ac-2-1", "raise locked-checks check/locked-check-d",
		"close_fixed locked-checks f1", "close_fixed locked-checks f3"}
	if got := shownEvents(events); !slices.Equal(got, want) {
		t.Fatalf("got %q, want %q", got, want)
	}
	if events[3].Reason != "The locked check passed on this commit." || events[4].Reason != "The lock no longer has this check." {
		t.Errorf("the close reasons are %q and %q", events[3].Reason, events[4].Reason)
	}
	if e := events[2]; e.Point != "A check has no result." || e.Problem != "qory found no result.json for this step." {
		t.Errorf("the raise of a step with no result.json is %+v", e)
	}
	if e := events[1]; e.Point != "A check of AC-2 failed with exit status 2." ||
		e.Problem != "Locked check ac-2-1 failed with exit status 2." || e.Severity != "blocking" ||
		!strings.Contains(e.Proof, "first/ac-2-1/result.json") {
		t.Errorf("the raise is %+v", e)
	}
}

// TestCriteriaIDsReadTheFileOfTheRunsVersion: the ids come from the one file
// check-criteria.json of the version; a version with another number of files or another
// name, more than 16 MiB, or a file that is no document of acceptance criteria has a
// cause, and a failed download stops the review.
func TestCriteriaIDsReadTheFileOfTheRunsVersion(t *testing.T) {
	const doc = `{"summary":"s","criteria":[{"id":"ac-1","text":"t","check":"Tests"},{"id":"ac-2","text":"t","check":"Tests","removed":{"reason":"r"}}]}`
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/runs/r/artifacts/cr_3/files/check-criteria.json":
			_, _ = w.Write([]byte(doc))
		case "/v1/runs/r/artifacts/cr_4/files/check-criteria.json":
			_, _ = w.Write([]byte(`{"summary":"s"}`))
		default:
			http.Error(w, "storage is down", http.StatusInternalServerError)
		}
	}))
	t.Cleanup(server.Close)
	client, err := runapi.New(server.URL+"/v1/runs/r", server.Client())
	if err != nil {
		t.Fatal(err)
	}
	p := &reviewJoinPlan{client: client, steps: &stepsPlan{criteriaType: "check-criteria"}}
	file := func(name, content string) runapi.File {
		sum := sha256.Sum256([]byte(content))
		return runapi.File{Filename: name, ContentType: "application/json", Size: int64(len(content)), SHA256: hex.EncodeToString(sum[:])}
	}
	for _, c := range []struct {
		name string
		v    runapi.Version
		ids  []string
		why  string
		stop bool
	}{
		{"the live ids", runapi.Version{ID: "cr_3", Number: 3, Files: []runapi.File{file("check-criteria.json", doc)}}, []string{"ac-1"}, "", false},
		{"no file", runapi.Version{ID: "cr_3", Number: 3}, nil, "Version 3 of the acceptance criteria has no one file check-criteria.json.", false},
		{"two files", runapi.Version{ID: "cr_3", Number: 3, Files: []runapi.File{file("check-criteria.json", doc), file("notes.md", "x")}}, nil,
			"Version 3 of the acceptance criteria has no one file check-criteria.json.", false},
		{"another name", runapi.Version{ID: "cr_3", Number: 3, Files: []runapi.File{file("criteria.json", doc)}}, nil,
			"Version 3 of the acceptance criteria has no one file check-criteria.json.", false},
		{"too large", runapi.Version{ID: "cr_3", Number: 3, Files: []runapi.File{{Filename: "check-criteria.json", Size: maxLockFileBytes + 1}}}, nil,
			"Version 3 of the acceptance criteria has more than 16 MiB.", false},
		{"no criteria", runapi.Version{ID: "cr_4", Number: 4, Files: []runapi.File{file("check-criteria.json", `{"summary":"s"}`)}}, nil,
			"Version 4 of the acceptance criteria is no document of acceptance criteria.", false},
		{"a failed download", runapi.Version{ID: "cr_5", Number: 5, Files: []runapi.File{file("check-criteria.json", doc)}}, nil, "", true},
	} {
		ids, why, err := p.criteriaIDs(t.Context(), c.v)
		if !slices.Equal(ids, c.ids) || why != c.why || (err != nil) != c.stop ||
			c.stop && !strings.HasPrefix(err.Error(), "Fetching the acceptance criteria failed, so the review did not start") {
			t.Errorf("%s: got %q, %q and %v, want %q, %q and a stop %v", c.name, ids, why, err, c.ids, c.why, c.stop)
		}
	}
}

// TestTheStepsOfTheRunOutrankAnOlderMet is a stage whose newest verification, of an earlier
// run on the same commit, has ac-1 as met, while this run's locked check of ac-1 failed in
// the put-back copy: the review raises the blocking finding of ac-1, with the step's point
// as its problem and the cause as its proof, or repeats the open one, also when qory cannot
// read the verification.
func TestTheStepsOfTheRunOutrankAnOlderMet(t *testing.T) {
	w := where{stage: "verify"}
	notMet := map[string]string{"ac-1": "Locked check ac-1-1 failed with exit status 1 in the put-back copy."}
	older := verificationOf(verifiedCommit, `{"criterion":"ac-1","state":"met","evidence":"ok"}`, "")
	causes := map[string]string{"ac-1": notMet["ac-1"] + "\nFiles put back to their base for the put-back copy: \"tests/a.test\"."}
	events := w.verificationEvents(&refs{}, contracts.Findings{}, older, verifiedCommit, runCriteria3, nil, notMet, causes)
	if got, want := shownEvents(events), []string{"raise locked-checks criterion/ac-1"}; !slices.Equal(got, want) {
		t.Fatalf("got %q, want %q", got, want)
	}
	if e := events[0]; e.Severity != "blocking" || e.Point != "AC-1 is not met." || e.Problem != notMet["ac-1"] || e.Proof != causes["ac-1"] {
		t.Errorf("the raise is %+v", e)
	}
	f1 := openFinding("f1", sourceCriterion, "ac-1")
	f1.Proof = causes["ac-1"]
	found := contracts.Findings{Findings: []contracts.Finding{f1}}
	if got, want := shownEvents(w.verificationEvents(&refs{}, found, older, verifiedCommit, runCriteria3, nil, notMet, causes)),
		[]string{"repeat locked-checks f1"}; !slices.Equal(got, want) {
		t.Errorf("with the finding open, got %q, want %q", got, want)
	}
	if got, want := shownEvents(w.verificationEvents(&refs{}, found, []byte("{}"), verifiedCommit, runCriteria3, nil, notMet, causes)),
		[]string{"raise verification check/verification", "repeat locked-checks f1"}; !slices.Equal(got, want) {
		t.Errorf("with a verification that qory cannot read, got %q, want %q", got, want)
	}
}

// TestAChangedCauseClosesTheOpenFindingAndRaisesANewOne: an open finding of a criterion or a
// scenario whose proof is not the new cause closes as dismissed, with the reason "The cause
// changed.", and the new finding has the new cause as its proof; one whose proof is the
// cause is repeated.
func TestAChangedCauseClosesTheOpenFindingAndRaisesANewOne(t *testing.T) {
	w := where{stage: "verify"}
	notMet := map[string]string{"ac-1": "Locked check ac-1-1 failed with exit status 1."}
	row := verificationOf(verifiedCommit, `{"criterion":"ac-1","state":"not_met","evidence":"The footer shows 10.00."}`, "")
	causes := map[string]string{"ac-1": "Locked check ac-1-1 failed with exit status 1."}
	f1 := openFinding("f1", sourceCriterion, "ac-1")
	f1.Proof = "Locked check ac-1-1 failed with exit status 1 in the put-back copy."
	found := contracts.Findings{Findings: []contracts.Finding{f1}}
	events := w.verificationEvents(&refs{}, found, row, verifiedCommit, runCriteria3, nil, notMet, causes)
	if got, want := shownEvents(events), []string{"close_dismissed locked-checks f1", "raise locked-checks criterion/ac-1"}; !slices.Equal(got, want) {
		t.Fatalf("a changed cause gave %q, want %q", got, want)
	}
	if events[0].Reason != "The cause changed." || events[1].Proof != causes["ac-1"] || events[1].Problem != "The footer shows 10.00." {
		t.Errorf("the close is %+v and the raise %+v", events[0], events[1])
	}
	found.Findings[0].Proof = causes["ac-1"]
	if got, want := shownEvents(w.verificationEvents(&refs{}, found, row, verifiedCommit, runCriteria3, nil, notMet, causes)),
		[]string{"repeat locked-checks f1"}; !slices.Equal(got, want) {
		t.Errorf("the same cause gave %q, want %q", got, want)
	}
	f2 := openFinding("f2", sourceScenario, "scenario-1")
	f2.Proof = "The page showed an error."
	found = contracts.Findings{Findings: []contracts.Finding{f2}}
	for cause, want := range map[string][]string{
		f2.Proof:                 {"repeat demo-evidence f2"},
		"The button is missing.": {"close_dismissed demo-evidence f2", "raise demo-evidence scenario/scenario-1"},
	} {
		if got := shownEvents(w.failureEvents(&refs{}, found, scenarioFailure("scenario-1", "Read the new hours", cause))); !slices.Equal(got, want) {
			t.Errorf("the scenario's cause %q gave %q, want %q", cause, got, want)
		}
	}
}

// TestTheFixOfACheckThatTheAppStopped: a check whose stop line is the cause of an app that
// did not start, or that ended, is fixed with a push. Any other stopped check, also in such a
// pass, and a check in a pass with no start.json, needs the stage again.
func TestTheFixOfACheckThatTheAppStopped(t *testing.T) {
	const push = "Follow the first sentence of the problem, then push the change."
	const again = "Follow the first sentence of the problem, then start the stage again from the work item."
	const failed = `{"pass":"first","result":"failed","cause":"Fix the app."}`
	const ended = `{"pass":"first","result":"started","cause":null,"ended":{"cause":"Fix the app.","exit":3,"signal":null,"oom_killed":false}}`
	for name, tc := range map[string]struct{ start, stop, fix string }{
		"did not start":              {failed, "Fix the app.", push},
		"ended":                      {ended, "Fix the app.", push},
		"another stop, no start":     {failed, "Give the run more time.", again},
		"another stop, ended":        {ended, "Give the run more time.", again},
		"the app started and stayed": {`{"pass":"first","result":"started","cause":null}`, "Fix the app.", again},
		"no start.json":              {"", "Fix the app.", again},
	} {
		results := t.TempDir()
		writeStepRecord(t, results, "ac-1-1", `{"id":"ac-1-1","pass":"first","state":"stopped","stop":"`+tc.stop+`","install":[]}`)
		if tc.start != "" {
			if err := os.WriteFile(filepath.Join(results, passFirst, "start.json"), []byte(tc.start), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		if got, _ := lockedCheckFailure(results, passFirst, "ac-1-1"); got.fix != tc.fix {
			t.Errorf("%s: the fix is %q, want %q", name, got.fix, tc.fix)
		}
	}
}
