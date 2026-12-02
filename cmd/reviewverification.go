package cmd

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/qoryai/integrations/contracts"

	"github.com/qoryai/qory/internal/reviewround"
)

// The findings that qory raises for the result of Verify, in the round of the review join
// after Verify, see [planVerifyReview]. Verify's session does not judge its work: qory
// reads the verification that it stored and the results of the steps before it, and each
// failure is a blocking finding of the stage, so the verdict passed needs none of them
// open. Each finding closes in a later round whose verification or step result no longer
// has the failure.

const (
	// verificationType is the artifact type of the verification, see
	// contracts/harness/v1/verification.schema.json.
	verificationType = "verification"
	// byVerification writes the events of the findings from the verification. The harness
	// reserves the name, so no agent writes a report under it.
	byVerification = "verification"
	// sourceCriterion and sourceScenario are the source kinds of the finding of an
	// acceptance criterion and of a demo scenario, named by the criterion's or the
	// scenario's id.
	sourceCriterion = "criterion"
	sourceScenario  = "scenario"
	// byLockedChecks writes the events of the findings from the step results, and
	// lockedCheck starts the name of the check of one step: locked-check-<step id>.
	byLockedChecks = "locked-checks"
	lockedCheck    = "locked-check-"
)

// verificationFile is the members of a verification that qory reads, see
// contracts/harness/v1/verification.schema.json.
type verificationFile struct {
	TargetVersion string `json:"target_version,case:strict"`
	Matrix        *[]struct {
		Criterion string `json:"criterion,case:strict"`
		State     string `json:"state,case:strict"`
		Evidence  string `json:"evidence,case:strict"`
	} `json:"matrix,case:strict"`
	NotVerified *[]struct {
		Criterion string `json:"criterion,case:strict"`
		Reason    string `json:"reason,case:strict"`
	} `json:"not_verified,case:strict"`
	FailedScenarios *[]struct {
		Scenario string `json:"scenario,case:strict"`
		Cause    string `json:"cause,case:strict"`
	} `json:"failed_scenarios,case:strict"`
}

// The forms of a criterion id and of a scenario id, as the schema has them.
var (
	criterionForm = regexp.MustCompile(`^ac-[1-9][0-9]{0,3}$`)
	scenarioForm  = regexp.MustCompile(`^scenario-[1-9][0-9]?$`)
)

// verificationFailure is one failure that a verification records: the source of its
// finding and the texts.
type verificationFailure struct {
	kind, name string
	text       checkText
}

// readVerification is the failures that data, the bytes of a verification, records for
// commit: one for each matrix row that is not_met, each criterion that was not verified
// and each failed scenario; and met, the criteria that matrix has as met. cause is why
// data is no verification of commit that qory can read, "" when it is one: no JSON
// object, a required member that is missing, an id or a state that the schema does not
// have, a target_version other than commit, or a matrix and a not_verified that are both
// empty, which checked no criterion. Such a verification counts as none, and so do no
// bytes, with the cause "".
func readVerification(data []byte, commit string) (failures []verificationFailure, met map[string]bool, cause string) {
	var v verificationFile
	switch {
	case len(data) == 0:
		return nil, nil, "The stage has no version of the verification."
	case json.Unmarshal(data, &v) != nil:
		return nil, nil, "The newest verification is no JSON object with the members of a verification."
	case v.Matrix == nil:
		return nil, nil, "The newest verification has no matrix."
	case v.NotVerified == nil:
		return nil, nil, "The newest verification has no not_verified."
	case v.FailedScenarios == nil:
		return nil, nil, "The newest verification has no failed_scenarios."
	case v.TargetVersion != commit:
		return nil, nil, fmt.Sprintf("The target_version of the newest verification is %s, and the review reads commit %s.",
			strconv.Quote(v.TargetVersion), commit)
	case len(*v.Matrix) == 0 && len(*v.NotVerified) == 0:
		return nil, nil, "The matrix and not_verified of the newest verification are both empty, so it checked no acceptance criterion."
	}
	otherID := func(what, id string) string {
		return fmt.Sprintf("The newest verification has the %s id %s, which has another form than the format allows.", what, strconv.Quote(id))
	}
	met = map[string]bool{}
	for _, row := range *v.Matrix {
		switch {
		case !criterionForm.MatchString(row.Criterion):
			return nil, nil, otherID("criterion", row.Criterion)
		case row.State == "met":
			met[row.Criterion] = true
		case row.State == "not_met":
			failures = append(failures, verificationFailure{sourceCriterion, row.Criterion, checkText{
				point:   fmt.Sprintf("Acceptance criterion %s is not met.", row.Criterion),
				problem: row.Evidence,
				fix:     fmt.Sprintf("Change the work so that the check of %s passes, then push the change.", row.Criterion),
			}})
		default:
			return nil, nil, fmt.Sprintf("The newest verification has the state %s for %s, and a state is met or not_met.", strconv.Quote(row.State), row.Criterion)
		}
	}
	for _, n := range *v.NotVerified {
		if !criterionForm.MatchString(n.Criterion) {
			return nil, nil, otherID("criterion", n.Criterion)
		}
		failures = append(failures, verificationFailure{sourceCriterion, n.Criterion, checkText{
			point:   fmt.Sprintf("Acceptance criterion %s was not verified.", n.Criterion),
			problem: n.Reason,
			fix:     fmt.Sprintf("Fix what kept the check of %s from running, then push the change.", n.Criterion),
		}})
	}
	for _, f := range *v.FailedScenarios {
		if !scenarioForm.MatchString(f.Scenario) {
			return nil, nil, otherID("scenario", f.Scenario)
		}
		failures = append(failures, verificationFailure{sourceScenario, f.Scenario, checkText{
			point:   fmt.Sprintf("Demo %s failed.", f.Scenario),
			problem: f.Cause,
			fix:     fmt.Sprintf("Fix the cause, then push the change so that %s runs on the new commit.", f.Scenario),
		}})
	}
	return failures, met, ""
}

// sourceFailed is the events for the source kind and name whose check failed: a raise of a
// blocking finding by by when none is open for the stage, and a repeat of each open one
// otherwise. The texts are masked and cut to the limits of a finding; an empty problem or
// proof is the point.
func (w where) sourceFailed(r *refs, found contracts.Findings, by, kind, name string, t checkText) []contracts.FindingsPostEvent {
	var events []contracts.FindingsPostEvent
	for _, f := range found.Findings {
		if f.Stage == w.stage && f.State == stateOpen && f.Source.Kind == kind && f.Source.Name == name {
			events = append(events, contracts.FindingsPostEvent{Kind: eventRepeat, By: by, ID: f.ID})
		}
	}
	if len(events) > 0 {
		return events
	}
	point := oneLine(maskText(t.point), maxPoint)
	problem := cut(maskText(t.problem), maxProof)
	if strings.TrimSpace(problem) == "" {
		problem = point
	}
	proof := cut(maskText(t.proof), maxProof)
	if strings.TrimSpace(proof) == "" {
		proof = problem
	}
	return []contracts.FindingsPostEvent{w.raiseOf(r, by, kind, name, reviewround.Blocking,
		contracts.FindingPlace{Quote: point}, point, problem, t.fix, proof)}
}

// sourcePassed is a close_fixed by by, with the reason, for each open finding of the stage
// whose source has kind and for whose name passed is true.
func (w where) sourcePassed(found contracts.Findings, by, kind string, passed func(name string) bool, reason string) []contracts.FindingsPostEvent {
	var events []contracts.FindingsPostEvent
	for _, f := range found.Findings {
		if f.Stage == w.stage && f.State == stateOpen && f.Source.Kind == kind && passed(f.Source.Name) {
			events = append(events, contracts.FindingsPostEvent{Kind: eventCloseFixed, By: by, ID: f.ID, Reason: reason})
		}
	}
	return events
}

// The points of the check finding verification: textNoVerification for a stage that
// stored none, and textVerificationUnread for one whose newest qory cannot read as a
// verification of the commit.
const (
	textNoVerification     = "Verify stored no verification for this commit."
	textVerificationUnread = "The stage has no verification of this commit that qory can read."
)

// verificationEvents is the events of the findings from data, the bytes of the newest
// verification of the stage, for the review of commit. A stage with no verification of
// commit that qory can read, see [readVerification], raises the blocking check finding
// verification, or repeats the open one, and leaves each finding of a criterion or a
// scenario as it is. A verification of commit closes that finding, and raises or repeats
// one blocking finding for each failure. It closes an open finding of a criterion only
// when matrix has the criterion as met, and repeats one of a criterion that it leaves
// out, which no check shows as met. It closes each open finding of a scenario that it no
// longer records as failed.
func (w where) verificationEvents(r *refs, found contracts.Findings, data []byte, commit string) []contracts.FindingsPostEvent {
	failures, met, cause := readVerification(data, commit)
	if cause != "" {
		point := textVerificationUnread
		if len(data) == 0 {
			point = textNoVerification
		}
		return w.sourceFailed(r, found, byVerification, sourceCheck, verificationType, checkText{
			point:   point,
			problem: cause + " So no acceptance criterion counts as checked.",
			fix:     "Start the stage again from the work item so that Verify runs on this commit. If the finding comes back, read the cause in the log of Verify's session.",
		})
	}
	events := w.sourcePassed(found, byVerification, sourceCheck, func(name string) bool { return name == verificationType },
		"The stage has a verification of this commit.")
	failed := map[string]bool{}
	for _, f := range failures {
		// A criterion is in matrix or in not_verified, and a file that has it in both gets one
		// finding, from the first.
		if failed[f.kind+" "+f.name] {
			continue
		}
		failed[f.kind+" "+f.name] = true
		events = append(events, w.sourceFailed(r, found, byVerification, f.kind, f.name, f.text)...)
	}
	events = append(events, w.sourcePassed(found, byVerification, sourceCriterion, func(name string) bool {
		return met[name] && !failed[sourceCriterion+" "+name]
	}, "The verification of this commit records the criterion as met.")...)
	// A criterion that the verification leaves out was not checked: its finding stays open.
	for _, f := range found.Findings {
		if n := f.Source.Name; f.Stage == w.stage && f.State == stateOpen && f.Source.Kind == sourceCriterion && !met[n] && !failed[sourceCriterion+" "+n] {
			events = append(events, contracts.FindingsPostEvent{Kind: eventRepeat, By: byVerification, ID: f.ID})
		}
	}
	return append(events, w.sourcePassed(found, byVerification, sourceScenario, func(name string) bool {
		return !failed[sourceScenario+" "+name]
	}, "The verification of this commit records no failure of the scenario.")...)
}

// firstPassSteps is the ids of the steps of p's first pass, in the manifest's order.
func firstPassSteps(p *stepsPlan) []string {
	if p == nil || p.manifest == nil {
		return nil
	}
	ids := make([]string, 0, len(p.manifest.Steps))
	for _, s := range p.manifest.Steps {
		ids = append(ids, s.ID)
	}
	return ids
}

// signalNames is the names of the signals of Linux, which the step containers run on, by
// number.
var signalNames = map[int]string{1: "HUP", 2: "INT", 3: "QUIT", 4: "ILL", 6: "ABRT", 7: "BUS", 8: "FPE", 9: "KILL",
	11: "SEGV", 13: "PIPE", 14: "ALRM", 15: "TERM"}

// maxStepRecord is the most bytes of a step's result.json that qory reads.
const maxStepRecord = 1 << 20

// lockedCheckFailure is the point and the problem of the finding of the step id of the first
// pass, from its result.json in results, the folder of the step results; ok is false for a
// step whose command ran and exited with 0. One step has one finding, of the first cause
// in this order: no result that qory can read, a step that did not run or that qory
// stopped, a failed install, the step's time limit, out of memory, a signal, and an exit
// status other than 0.
func lockedCheckFailure(results, id string) (t checkText, ok bool) {
	fix := fmt.Sprintf("Fix the cause, then push the change so that locked check %s runs on the new commit.", id)
	const again = "Start the stage again from the work item so that qory runs the locked checks again."
	// why is the cause of a result that qory cannot read, with no path of the machine.
	why := ""
	var rec stepRecord
	file := filepath.Join(results, passFirst, id, "result.json")
	info, err := os.Lstat(file)
	if err == nil && (!info.Mode().IsRegular() || info.Size() > maxStepRecord) {
		err, why = errors.New("no regular file"), "it is not a regular file of at most 1 MiB"
	}
	var data []byte
	if err == nil {
		data, err = os.ReadFile(file)
	}
	if err != nil && why == "" {
		why = "the file cannot be read"
	}
	if err == nil {
		if err = json.Unmarshal(data, &rec); err != nil {
			why = "it is no JSON object of a step's result"
		}
	}
	if err == nil && (rec.ID != id || rec.Pass != passFirst || rec.State != "ran" && rec.State != "stopped") {
		err, why = errors.New("another result"), "it is not the result of this step"
	}
	failedInstall := slices.ContainsFunc(rec.Install, func(i installRecord) bool {
		return i.TimedOut || i.Signal != nil || i.Exit == nil || *i.Exit != 0
	})
	switch {
	case err != nil:
		problem := fmt.Sprintf("qory could not read %s/%s/result.json: %s.", passFirst, id, strings.TrimSuffix(why, "."))
		if errors.Is(err, fs.ErrNotExist) {
			problem = "qory found no result.json for this step."
		}
		return checkText{point: fmt.Sprintf("Locked check %s has no result.", id), problem: problem, fix: again}, true
	case rec.State == "stopped":
		if rec.Stop == nil || strings.TrimSpace(*rec.Stop) == "" {
			return checkText{point: fmt.Sprintf("Locked check %s did not run to its end.", id), fix: again}, true
		}
		return checkText{point: fmt.Sprintf("Locked check %s did not run to its end.", id), problem: *rec.Stop,
			fix: "Follow the first sentence of the problem, then start the stage again from the work item."}, true
	case failedInstall:
		return checkText{point: fmt.Sprintf("An install before locked check %s failed, so the check did not run.", id), fix: fix}, true
	case rec.TimedOut != nil && *rec.TimedOut:
		return checkText{point: fmt.Sprintf("Locked check %s was stopped at its time limit.", id), fix: fix}, true
	case rec.OOMKilled:
		return checkText{point: fmt.Sprintf("Locked check %s was stopped because it used more memory than the run allows.", id), fix: fix}, true
	case rec.Signal != nil:
		name, known := signalNames[*rec.Signal]
		if !known {
			name = strconv.Itoa(*rec.Signal)
		}
		return checkText{point: fmt.Sprintf("Locked check %s was stopped by signal %s.", id, name), fix: fix}, true
	case rec.Exit == nil || *rec.Exit != 0:
		status := "no exit status"
		if rec.Exit != nil {
			status = "exit status " + strconv.Itoa(*rec.Exit)
		}
		return checkText{point: fmt.Sprintf("Locked check %s failed with %s.", id, status), fix: fix}, true
	}
	return checkText{}, false
}

// stepEvents is the events of the findings from the step results in results, for the
// steps ids of the first pass: one blocking check finding locked-check-<id> for each step
// that [lockedCheckFailure] finds, raised or repeated, and a close of each open finding of a
// locked check that has none now, and, with another reason, one of a step that the
// manifest no longer has. The
// second pass runs the checks again in the put-back copy, where a failure is what the
// reviewers judge, so it raises no finding here.
func (w where) stepEvents(r *refs, found contracts.Findings, results string, ids []string) []contracts.FindingsPostEvent {
	var events []contracts.FindingsPostEvent
	failed := map[string]bool{}
	for _, id := range ids {
		t, ok := lockedCheckFailure(results, id)
		if !ok {
			continue
		}
		failed[lockedCheck+id] = true
		t.proof = fmt.Sprintf("The step's record is first/%s/result.json in the step results, and its output is first/%s/log.", id, id)
		events = append(events, w.sourceFailed(r, found, byLockedChecks, sourceCheck, lockedCheck+id, t)...)
	}
	events = append(events, w.sourcePassed(found, byLockedChecks, sourceCheck, func(name string) bool {
		return strings.HasPrefix(name, lockedCheck) && !failed[name] && slices.Contains(ids, strings.TrimPrefix(name, lockedCheck))
	}, "The locked check passed on this commit.")...)
	return append(events, w.sourcePassed(found, byLockedChecks, sourceCheck, func(name string) bool {
		return strings.HasPrefix(name, lockedCheck) && !slices.Contains(ids, strings.TrimPrefix(name, lockedCheck))
	}, "The lock no longer has this check.")...)
}
