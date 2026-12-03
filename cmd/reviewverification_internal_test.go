package cmd

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/qoryai/integrations/contracts"
)

const verifiedCommit = "1111111111111111111111111111111111111111"

// verificationOf is a verification of commit with the members rows, notVerified and
// failed, each the items of its array.
func verificationOf(commit, rows, notVerified, failed string) []byte {
	return []byte(fmt.Sprintf(`{"target_version":%q,"matrix":[%s],"not_verified":[%s],"failed_scenarios":[%s],"model_families":["example"]}`,
		commit, rows, notVerified, failed))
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
// gives one failure for each not_met row, each criterion that was not verified and each
// failed scenario; any file that is not a verification of the commit counts as none.
func TestReadVerificationCountsOnlyAVerificationOfTheCommit(t *testing.T) {
	met := `{"criterion":"ac-1","state":"met","evidence":"The check passed."}`
	failures, isMet, cause := readVerification(verificationOf(verifiedCommit, met+`,{"criterion":"ac-2","state":"not_met","evidence":"The check failed: exit 1."}`,
		`{"criterion":"ac-3","reason":"The service did not start."}`, `{"scenario":"scenario-2","cause":"The page showed an error."}`), verifiedCommit)
	if cause != "" || len(failures) != 3 || len(isMet) != 1 || !isMet["ac-1"] {
		t.Fatalf("got %d failures, the met criteria %v and the cause %q, want 3, ac-1 and none", len(failures), isMet, cause)
	}
	want := []verificationFailure{
		{sourceCriterion, "ac-2", checkText{point: "Acceptance criterion ac-2 is not met.", problem: "The check failed: exit 1.",
			fix: "Change the work so that the check of ac-2 passes, then push the change."}},
		{sourceCriterion, "ac-3", checkText{point: "Acceptance criterion ac-3 was not verified.", problem: "The service did not start.",
			fix: "Fix what kept the check of ac-3 from running, then push the change."}},
		{sourceScenario, "scenario-2", checkText{point: "Demo scenario-2 failed.", problem: "The page showed an error.",
			fix: "Fix the cause, then push the change so that scenario-2 runs on the new commit."}},
	}
	if !slices.Equal(failures, want) {
		t.Errorf("the failures are %+v, want %+v", failures, want)
	}
	if failures, _, cause := readVerification(verificationOf(verifiedCommit, met, "", ""), verifiedCommit); cause != "" || len(failures) != 0 {
		t.Errorf("a verification with every criterion met gave %+v, cause %q", failures, cause)
	}
	if _, _, cause := readVerification(verificationOf(verifiedCommit, "", `{"criterion":"ac-3","reason":"x"}`, ""), verifiedCommit); cause != "" {
		t.Errorf("a verification with one criterion that was not verified is not read: %s", cause)
	}
	for name, c := range map[string]struct {
		data  []byte
		cause string
	}{
		"no file":             {nil, "The stage has no version of the verification."},
		"no JSON":             {[]byte("matrix"), "The newest verification is no JSON object with the members of a verification."},
		"another commit":      {verificationOf(strings.Repeat("2", 40), met, "", ""), `The target_version of the newest verification is "` + strings.Repeat("2", 40) + `", and the review reads commit ` + verifiedCommit + "."},
		"no failed_scenarios": {[]byte(fmt.Sprintf(`{"target_version":%q,"matrix":[],"not_verified":[]}`, verifiedCommit)), "The newest verification has no failed_scenarios."},
		"no matrix":           {[]byte(fmt.Sprintf(`{"target_version":%q,"not_verified":[],"failed_scenarios":[]}`, verifiedCommit)), "The newest verification has no matrix."},
		"no criterion at all": {verificationOf(verifiedCommit, "", "", ""), "The matrix and not_verified of the newest verification are both empty, so it checked no acceptance criterion."},
		"only a scenario":     {verificationOf(verifiedCommit, "", "", `{"scenario":"scenario-1","cause":"x"}`), "The matrix and not_verified of the newest verification are both empty, so it checked no acceptance criterion."},
		"another state":       {verificationOf(verifiedCommit, `{"criterion":"ac-1","state":"passed","evidence":"x"}`, "", ""), `The newest verification has the state "passed" for ac-1, and a state is met or not_met.`},
		"another criterion":   {verificationOf(verifiedCommit, `{"criterion":"AC 1","state":"met","evidence":"x"}`, "", ""), `The newest verification has the criterion id "AC 1", which has another form than the format allows.`},
		"another scenario":    {verificationOf(verifiedCommit, met, "", `{"scenario":"demo","cause":"x"}`), `The newest verification has the scenario id "demo", which has another form than the format allows.`},
	} {
		if failures, isMet, cause := readVerification(c.data, verifiedCommit); cause != c.cause || failures != nil || isMet != nil {
			t.Errorf("%s: the cause is %q with %v and %v, want %q and nothing read", name, cause, failures, isMet, c.cause)
		}
	}
}

// TestVerificationEventsRaiseRepeatAndCloseByTheVerification: with no verification of the
// commit, the check finding verification is raised, or repeated while it is open, and the
// findings of the criteria stay. A verification closes it, raises a finding for a new
// failure, repeats the open finding of a criterion that still fails, and closes the open
// finding of a criterion that it records as met and of a scenario that it no longer
// records as failed. The open finding of a criterion that it leaves out is repeated, not
// closed: no check shows that criterion as met. A stored verification that qory cannot
// read has another point than none, with the cause in the problem. A finding of another
// stage or of a reviewer gets no event.
func TestVerificationEventsRaiseRepeatAndCloseByTheVerification(t *testing.T) {
	w := where{stage: "verify"}
	other := openFinding("f9", sourceCriterion, "ac-1")
	other.Stage = "build"
	found := contracts.Findings{Findings: []contracts.Finding{
		openFinding("f1", sourceCriterion, "ac-1"), openFinding("f2", sourceCriterion, "ac-2"),
		openFinding("f3", sourceScenario, "scenario-1"), openFinding("f4", sourceReviewer, "tamper-reviewer"), other,
	}}
	none := w.verificationEvents(&refs{}, found, nil, verifiedCommit)
	if got, want := shownEvents(none), []string{"raise verification check/verification"}; !slices.Equal(got, want) {
		t.Fatalf("no verification gave %q, want %q", got, want)
	}
	if e := none[0]; e.Point != "Verify stored no verification for this commit." || e.Severity != "blocking" || e.Stage != "verify" ||
		e.Problem != "The stage has no version of the verification. So no acceptance criterion counts as checked." || e.Fix == "" || e.Proof == "" || e.Place == nil || e.Place.Quote != e.Point {
		t.Errorf("the raise is %+v", e)
	}
	unread := w.verificationEvents(&refs{}, found, verificationOf(verifiedCommit, "", "", ""), verifiedCommit)
	if len(unread) != 1 || unread[0].Point != "The stage has no verification of this commit that qory can read." ||
		!strings.HasPrefix(unread[0].Problem, "The matrix and not_verified of the newest verification are both empty") {
		t.Errorf("a verification that checked no criterion gave %+v", unread)
	}
	found.Findings = append(found.Findings, openFinding("f5", sourceCheck, verificationType))
	if got, want := shownEvents(w.verificationEvents(&refs{}, found, []byte("{}"), verifiedCommit)), []string{"repeat verification f5"}; !slices.Equal(got, want) {
		t.Errorf("no verification, with the finding open, gave %q, want %q", got, want)
	}
	data := verificationOf(verifiedCommit, `{"criterion":"ac-1","state":"met","evidence":"ok"},{"criterion":"ac-2","state":"not_met","evidence":"exit 1"}`,
		`{"criterion":"ac-3","reason":"no service"}`, "")
	got := shownEvents(w.verificationEvents(&refs{}, found, data, verifiedCommit))
	want := []string{"close_fixed verification f5", "repeat verification f2", "raise verification criterion/ac-3",
		"close_fixed verification f1", "close_fixed verification f3"}
	if !slices.Equal(got, want) {
		t.Errorf("a verification gave %q, want %q", got, want)
	}
	// The next verification leaves ac-2 out and has ac-1 as met: f2 stays open.
	left := verificationOf(verifiedCommit, `{"criterion":"ac-1","state":"met","evidence":"ok"}`, "", "")
	got = shownEvents(w.verificationEvents(&refs{}, found, left, verifiedCommit))
	want = []string{"close_fixed verification f5", "close_fixed verification f1", "repeat verification f2", "close_fixed verification f3"}
	if !slices.Equal(got, want) {
		t.Errorf("a verification that leaves ac-2 out gave %q, want %q", got, want)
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
		got, failed := lockedCheckFailure(results, "check")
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

// TestStepEventsRaiseOneFindingForEachFailedStepAndCloseTheRest: a step of the first pass
// with no pass raises the check finding locked-check-<id>, or repeats the open one; the
// open finding of a step that passes now, and of a step that the manifest no longer has,
// closes. The second pass raises none.
func TestStepEventsRaiseOneFindingForEachFailedStepAndCloseTheRest(t *testing.T) {
	results := t.TempDir()
	pass := `{"id":"%s","pass":"first","state":"ran","stop":null,"exit":%d,"signal":null,"timed_out":false,"oom_killed":false,"install":[]}`
	writeStepRecord(t, results, "a", fmt.Sprintf(pass, "a", 0))
	writeStepRecord(t, results, "b", fmt.Sprintf(pass, "b", 1))
	writeStepRecord(t, results, "c", fmt.Sprintf(pass, "c", 2))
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
	events := where{stage: "verify"}.stepEvents(&refs{}, found, results, []string{"a", "b", "c", "d"})
	want := []string{"repeat locked-checks f2", "raise locked-checks check/locked-check-c", "raise locked-checks check/locked-check-d",
		"close_fixed locked-checks f1", "close_fixed locked-checks f3"}
	if got := shownEvents(events); !slices.Equal(got, want) {
		t.Fatalf("got %q, want %q", got, want)
	}
	if events[3].Reason != "The locked check passed on this commit." || events[4].Reason != "The lock no longer has this check." {
		t.Errorf("the close reasons are %q and %q", events[3].Reason, events[4].Reason)
	}
	if e := events[2]; e.Point != "Locked check d has no result." || e.Problem != "qory found no result.json for this step." {
		t.Errorf("the raise of a step with no result.json is %+v", e)
	}
	if e := events[1]; e.Point != "Locked check c failed with exit status 2." || e.Severity != "blocking" ||
		!strings.Contains(e.Proof, "first/c/result.json") {
		t.Errorf("the raise is %+v", e)
	}
}
