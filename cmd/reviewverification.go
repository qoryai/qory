package cmd

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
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
	// byVerification writes the events of the check finding verification. The harness
	// reserves the name, so no agent writes a report under it. The events of the finding of
	// a criterion are by [byLockedChecks], and those of a scenario by byDemoEvidence.
	byVerification = "verification"
	byDemoEvidence = "demo-evidence"
	// demoEvidenceType is the artifact type of the result of one demo scenario. The
	// artifact's name is the scenario's id, and its file has the scenario's title.
	demoEvidenceType = "demo-evidence"
	// sourceCriterion and sourceScenario are the source kinds of the finding of an
	// acceptance criterion and of a demo scenario, named by the criterion's or the
	// scenario's id.
	sourceCriterion = "criterion"
	sourceScenario  = "scenario"
	// byLockedChecks writes the events of the findings from the step results and of the
	// findings of a criterion, and lockedCheck starts the name of the check of one step: locked-check-<step id>.
	byLockedChecks = "locked-checks"
	lockedCheck    = "locked-check-"
)

// verificationFile is the members of a verification that qory reads, see
// contracts/harness/v1/verification.schema.json.
type verificationFile struct {
	TargetVersion   string `json:"target_version,case:strict"`
	CriteriaVersion *int   `json:"criteria_version,case:strict"`
	Matrix          *[]struct {
		Criterion string `json:"criterion,case:strict"`
		State     string `json:"state,case:strict"`
		Evidence  string `json:"evidence,case:strict"`
	} `json:"matrix,case:strict"`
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

// criteriaVersion is the version of the acceptance criteria that the run reads, the
// approved one in the launch snapshot of the session that the steps run before, see
// [beforeSessionVersion], to which the lock is pinned: its number; why, the cause when qory
// cannot read its file, "" otherwise; and ids, the ids of its criteria that are not
// removed, see [liveCriterionIDs], nil when qory did not read its file. A newer version in
// the work item's artifacts that no gate approved does not count. none is whether the work
// item has no acceptance criteria, see [noCriteria]: number and why are then unused.
type criteriaVersion struct {
	none   bool
	number int
	why    string
	ids    []string
}

// untestedForm is the checks of a criterion that a person or a demo verifies: the pattern
// of check in contracts/harness/v1/acceptance-criteria.schema.json,
// ^(Tests|Person|Demo: [^\r\n]+)$, less Tests, which a locked check verifies. The title
// has the same class as in the schema: no carriage return and no line feed.
var untestedForm = regexp.MustCompile(`^(?:Person|Demo: [^\r\n]+)$`)

// untestedCheck reports whether check, the check of a criterion, is one that a person or a
// demo verifies: exactly "Person", or "Demo: " and a title, see [untestedForm].
func untestedCheck(check any) bool {
	text, _ := check.(string)
	return untestedForm.MatchString(text)
}

// liveCriterionIDs is the ids of the criteria of data, a document of the acceptance
// criteria format, that are not removed, in the order of the document: of an id that the
// document has twice, its last entry counts. A removed that is null counts as none, as
// the harness reads it. untested is whether the check of each of them passes
// [untestedCheck]. ok is false for a document that is no JSON object with a list criteria.
func liveCriterionIDs(data []byte) (ids []string, untested, ok bool) {
	var doc struct {
		Criteria *[]struct {
			ID      string          `json:"id"`
			Check   any             `json:"check"`
			Removed json.RawMessage `json:"removed"`
		} `json:"criteria"`
	}
	if json.Unmarshal(data, &doc) != nil || doc.Criteria == nil {
		return nil, false, false
	}
	removed, checks := map[string]bool{}, map[string]any{}
	for _, c := range *doc.Criteria {
		if _, seen := removed[c.ID]; !seen {
			ids = append(ids, c.ID)
		}
		removed[c.ID] = c.Removed != nil && string(c.Removed) != "null"
		checks[c.ID] = c.Check
	}
	ids = slices.DeleteFunc(ids, func(id string) bool { return removed[id] })
	return ids, !slices.ContainsFunc(ids, func(id string) bool { return !untestedCheck(checks[id]) }), true
}

// failedScenarioIDs is the ids of the failed scenarios of data, the bytes of a
// verification; nil when data does not read.
func failedScenarioIDs(data []byte) []string {
	var v verificationFile
	if json.Unmarshal(data, &v) != nil || v.FailedScenarios == nil {
		return nil
	}
	var ids []string
	for _, f := range *v.FailedScenarios {
		ids = append(ids, f.Scenario)
	}
	return ids
}

// readVerification is the failures that data, the bytes of a verification, records for
// commit and criteria, the version of the acceptance criteria that the run reads: one for
// each matrix row that is not_met, each criterion of criteria.ids that matrix does not
// list, and each failed scenario; and judged, the state of each criterion that matrix has
// as met or as person, which a person judges and which is no failure. cause is why data
// is no verification of commit and criteria that qory can read, "" when it is one, and
// point the point of its finding: no bytes; no JSON object, a required member that is
// missing, an id or a state that the schema does not have, a target_version other than
// commit, or an empty matrix, which checked no criterion; a criteria_version other than
// criteria's number; and criteria that qory cannot read. Such a verification counts as
// none. With criteria.none, a verification needs no criterion and no criteria_version,
// and qory does not use the one it has. titles is the titles of the failed scenarios by id,
// see [reviewJoinPlan.scenarioTitles].
func readVerification(data []byte, commit string, criteria criteriaVersion, titles map[string]string) (failures []verificationFailure, judged map[string]string, point, cause string) {
	var v verificationFile
	unread := func(cause string) ([]verificationFailure, map[string]string, string, string) {
		return nil, nil, textVerificationUnread, cause
	}
	switch {
	case len(data) == 0:
		return nil, nil, textNoVerification, "The stage has no version of the verification."
	case json.Unmarshal(data, &v) != nil:
		return unread("The newest verification is no JSON object with the members of a verification.")
	case v.Matrix == nil:
		return unread("The newest verification has no matrix.")
	case v.FailedScenarios == nil:
		return unread("The newest verification has no failed_scenarios.")
	case !criteria.none && v.CriteriaVersion == nil:
		return unread("The newest verification has no criteria_version.")
	case v.TargetVersion != commit:
		return unread(fmt.Sprintf("The target_version of the newest verification is %s, and the review reads commit %s.",
			strconv.Quote(v.TargetVersion), commit))
	case criteria.why != "":
		return nil, nil, textCriteriaUnread, criteria.why
	case !criteria.none && *v.CriteriaVersion != criteria.number:
		return nil, nil, textOlderCriteria, fmt.Sprintf("The verification checked version %d of the acceptance criteria, not version %d.",
			*v.CriteriaVersion, criteria.number)
	case !criteria.none && len(*v.Matrix) == 0:
		return unread("The matrix of the newest verification is empty, so it checked no acceptance criterion.")
	}
	otherID := func(what, id string) string {
		return fmt.Sprintf("The newest verification has the %s id %s, which has another form than the format allows.", what, strconv.Quote(id))
	}
	judged = map[string]string{}
	for _, row := range *v.Matrix {
		switch {
		case !criterionForm.MatchString(row.Criterion):
			return unread(otherID("criterion", row.Criterion))
		case row.State == "met", row.State == "person":
			judged[row.Criterion] = row.State
		case row.State == "not_met":
			shown := strings.ToUpper(row.Criterion)
			failures = append(failures, verificationFailure{sourceCriterion, row.Criterion, checkText{
				point:   fmt.Sprintf("%s is not met.", shown),
				problem: row.Evidence,
				fix:     fmt.Sprintf("Change the work so that the check of %s passes, then push the change.", shown),
			}})
		default:
			return unread(fmt.Sprintf("The newest verification has the state %s for %s, and a state is met, not_met or person.", strconv.Quote(row.State), row.Criterion))
		}
	}
	listed := map[string]bool{}
	for _, row := range *v.Matrix {
		listed[row.Criterion] = true
	}
	for _, id := range criteria.ids {
		if !listed[id] {
			shown := strings.ToUpper(id)
			failures = append(failures, verificationFailure{sourceCriterion, id, checkText{
				point:   fmt.Sprintf("%s was not verified.", shown),
				problem: "The verification does not list it.",
				fix:     fmt.Sprintf("Start the stage again from the work item so that Verify checks %s.", shown),
			}})
		}
	}
	for _, f := range *v.FailedScenarios {
		if !scenarioForm.MatchString(f.Scenario) {
			return unread(otherID("scenario", f.Scenario))
		}
		failures = append(failures, scenarioFailure(f.Scenario, titles[f.Scenario], f.Cause))
	}
	return failures, judged, "", ""
}

// scenarioFailure is the failure of the demo scenario id because of cause. A member knows a
// scenario by its title, so the point and the fix have the title, and never the id.
func scenarioFailure(id, title, cause string) verificationFailure {
	point, demo := "A demo failed.", "the demo"
	if title != "" {
		demo = `"` + title + `"`
		point = fmt.Sprintf("Demo %s failed.", demo)
	}
	return verificationFailure{sourceScenario, id, checkText{
		point:   point,
		problem: cause,
		fix:     fmt.Sprintf("Fix the cause, then push the change so that %s runs on the new commit.", demo),
	}}
}

// notMetFailure is the failure of the criterion id, which the step results have as not met,
// see [notMetCriteria], with cause, its cause of [criterionCauses], as the proof.
func notMetFailure(id, problem, cause string) verificationFailure {
	shown := strings.ToUpper(id)
	return verificationFailure{sourceCriterion, id, checkText{
		point:   fmt.Sprintf("%s is not met.", shown),
		problem: problem,
		fix:     fmt.Sprintf("Make the locked checks of %s pass.", shown),
		proof:   cause,
	}}
}

// sourceFailed is the events for the source kind and name whose check failed: a raise of a
// blocking finding by by when none is open for the stage, and a repeat of each open one
// otherwise. The texts are masked and cut to the limits of a finding; an empty problem is
// the point, and an empty proof the problem. An open finding of a criterion or a scenario
// whose proof is not the new one closes as dismissed with [textCauseChanged], since Build
// reads the cause in the proof; when no open one is left, the new finding is raised.
func (w where) sourceFailed(r *refs, found contracts.Findings, by, kind, name string, t checkText) []contracts.FindingsPostEvent {
	point := oneLine(maskText(t.point), maxPoint)
	problem := cut(maskText(t.problem), maxProof)
	if strings.TrimSpace(problem) == "" {
		problem = point
	}
	proof := cut(maskText(t.proof), maxProof)
	if strings.TrimSpace(proof) == "" {
		proof = problem
	}
	var events []contracts.FindingsPostEvent
	repeated := false
	for _, f := range found.Findings {
		if f.Stage != w.stage || f.State != stateOpen || f.Source.Kind != kind || f.Source.Name != name {
			continue
		}
		if (kind == sourceCriterion || kind == sourceScenario) && f.Proof != proof {
			events = append(events, contracts.FindingsPostEvent{Kind: eventCloseDismiss, By: by, ID: f.ID, Reason: textCauseChanged})
			continue
		}
		events = append(events, contracts.FindingsPostEvent{Kind: eventRepeat, By: by, ID: f.ID})
		repeated = true
	}
	if repeated {
		return events
	}
	return append(events, w.raiseOf(r, by, kind, name, reviewround.Blocking,
		contracts.FindingPlace{Quote: point}, point, problem, t.fix, proof))
}

// textCauseChanged is the reason of the close of an open finding of a criterion or a
// scenario whose cause changed, see [where.sourceFailed].
const textCauseChanged = "The cause changed."

// failureEvents is [where.sourceFailed]'s events for f.
func (w where) failureEvents(r *refs, found contracts.Findings, f verificationFailure) []contracts.FindingsPostEvent {
	return w.sourceFailed(r, found, bySource(f.kind), f.kind, f.name, f.text)
}

// bySource is the by of the events of a finding of the source kind from the verification:
// [byLockedChecks] for a criterion, [byDemoEvidence] for a scenario.
func bySource(kind string) string {
	if kind == sourceScenario {
		return byDemoEvidence
	}
	return byLockedChecks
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
// stored none, textVerificationUnread for one whose newest qory cannot read as a
// verification of the commit, textOlderCriteria for one whose newest checked another
// version of the acceptance criteria than the run reads, with its fix textVerifyAgain,
// and textCriteriaUnread for criteria of the run that qory cannot read, with its fix
// textStartAgain.
const (
	textNoVerification     = "Verify stored no verification for this commit."
	textVerificationUnread = "The stage has no verification of this commit that qory can read."
	textOlderCriteria      = "Verify stored no verification of the newest acceptance criteria."
	textVerifyAgain        = "Verify again on the newest acceptance criteria."
	textCriteriaUnread     = "The acceptance criteria could not be read."
	textStartAgain         = "Start the stage again."
)

// verificationEvents is the events of the findings from data, the bytes of the newest
// verification of the stage, for the review of commit on criteria, the acceptance
// criteria that the run reads. A stage with no verification of commit and criteria that
// qory can read, see [readVerification], raises the blocking check finding verification,
// or repeats the open one, and leaves each finding of a criterion or a scenario as it is.
// A verification of commit closes that finding, and raises or repeats one blocking
// finding for each failure. It closes an open finding of a criterion when matrix has the
// criterion as met or person and it has no failure, or when criteria no longer have it or
// have it removed, and repeats one of another criterion that it leaves out, which no
// check shows as met. It closes each open finding of a scenario that it no longer records
// as failed. Each criterion of notMet, the run's judgement of the criteria from its step
// results, see [notMetCriteria], raises or repeats its blocking finding, whatever the
// verification records, also one that qory cannot read: a verification of an earlier run
// may have it as met. The raise of a criterion with a cause in causes, see
// [criterionCauses], has that cause as its proof; its problem stays the row's evidence.
// titles is as [readVerification] takes it.
func (w where) verificationEvents(r *refs, found contracts.Findings, data []byte, commit string, criteria criteriaVersion, titles, notMet, causes map[string]string) []contracts.FindingsPostEvent {
	failures, judged, point, cause := readVerification(data, commit, criteria, titles)
	for i, f := range failures {
		if f.kind == sourceCriterion {
			failures[i].text.proof = causes[f.name]
		}
	}
	// Each criterion of notMet is a failure. With a verification that qory can read, it
	// follows the verification's failures, so a criterion that the verification has as
	// not_met or does not list keeps that finding, with the cause; otherwise fromSteps has
	// its events.
	var fromSteps []contracts.FindingsPostEvent
	for _, id := range slices.Sorted(maps.Keys(notMet)) {
		if slices.ContainsFunc(failures, func(f verificationFailure) bool { return f.kind == sourceCriterion && f.name == id }) {
			continue
		}
		f := notMetFailure(id, notMet[id], causes[id])
		if cause == "" {
			failures = append(failures, f)
			continue
		}
		fromSteps = append(fromSteps, w.failureEvents(r, found, f)...)
	}
	if cause != "" {
		fix := "Start the stage again from the work item so that Verify runs on this commit. If the finding comes back, read the cause in the log of Verify's session."
		switch point {
		case textOlderCriteria:
			fix = textVerifyAgain
		case textCriteriaUnread:
			fix = textStartAgain
		}
		problem := cause
		if !criteria.none {
			problem += " So no acceptance criterion counts as checked."
		}
		return append(w.sourceFailed(r, found, byVerification, sourceCheck, verificationType, checkText{point: point, problem: problem, fix: fix}), fromSteps...)
	}
	events := w.sourcePassed(found, byVerification, sourceCheck, func(name string) bool { return name == verificationType },
		"The stage has a verification of this commit.")
	failed := map[string]bool{}
	for _, f := range failures {
		// A file that has a criterion in matrix twice gets one finding, from the first.
		if failed[f.kind+" "+f.name] {
			continue
		}
		failed[f.kind+" "+f.name] = true
		events = append(events, w.failureEvents(r, found, f)...)
	}
	events = append(events, w.sourcePassed(found, byLockedChecks, sourceCriterion, func(name string) bool {
		return judged[name] == "met" && !failed[sourceCriterion+" "+name]
	}, "The verification of this commit records the criterion as met.")...)
	events = append(events, w.sourcePassed(found, byLockedChecks, sourceCriterion, func(name string) bool {
		return judged[name] == "person" && !failed[sourceCriterion+" "+name]
	}, "The verification of this commit has the criterion for a person to judge.")...)
	// A criterion that the verification leaves out was not checked: its finding stays open,
	// unless the criteria that the run reads no longer have it, or have it removed.
	for _, f := range found.Findings {
		n := f.Source.Name
		if f.Stage != w.stage || f.State != stateOpen || f.Source.Kind != sourceCriterion || judged[n] != "" || failed[sourceCriterion+" "+n] {
			continue
		}
		if criteria.ids != nil && !slices.Contains(criteria.ids, n) {
			events = append(events, contracts.FindingsPostEvent{Kind: eventCloseFixed, By: byLockedChecks, ID: f.ID,
				Reason: "The acceptance criteria no longer have this criterion."})
			continue
		}
		events = append(events, contracts.FindingsPostEvent{Kind: eventRepeat, By: byLockedChecks, ID: f.ID})
	}
	return append(events, w.sourcePassed(found, byDemoEvidence, sourceScenario, func(name string) bool {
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

// stepSignal is the name of signal n in [signalNames], else its number.
func stepSignal(n int) string {
	if name, known := signalNames[n]; known {
		return name
	}
	return strconv.Itoa(n)
}

// maxStepRecord is the most bytes of a step's result.json that qory reads.
const maxStepRecord = 1 << 20

// stepEnd is what the result of a step says about the change.
type stepEnd int

const (
	// stepPassed is a step whose command ran and exited with 0.
	stepPassed stepEnd = iota
	// stepFailed is a step whose command failed.
	stepFailed
	// stepAppStopped is a step of a pass whose app did not start or had ended.
	stepAppStopped
	// stepNotJudged is a step that says nothing about the change: it has no result that qory
	// can read, an install before it failed, or it was stopped for another cause than the app.
	stepNotJudged
)

// lockedCheckFailure is [readStepEnd]'s text of the step id of pass; ok is false for a step
// that passed.
func lockedCheckFailure(results, pass, id string) (t checkText, ok bool) {
	t, end := readStepEnd(results, pass, id)
	return t, end != stepPassed
}

// readStepEnd is how the step id of pass, passFirst or passSecond, ended, from its
// result.json in results, the folder of the step results, and the point and the problem of
// its finding, none for a step that passed. One step has one finding, of the first cause
// in this order: no result that qory can read, a step that did not run, that qory stopped,
// or that failed when the app of its pass had ended, a failed install, the
// step's time limit, out of memory, a signal, and an exit status other than 0. A step that
// names no criterion, such as the one that films the demos, exits with 0 also when the app
// ended before all of its work: with an app that ended, it counts as stopped by it.
func readStepEnd(results, pass, id string) (t checkText, end stepEnd) {
	fix := fmt.Sprintf("Fix the cause, then push the change so that locked check %s runs on the new commit.", id)
	const again = "Start the stage again from the work item so that qory runs the locked checks again."
	// why is the cause of a result that qory cannot read, with no path of the machine.
	why := ""
	var rec stepRecord
	file := filepath.Join(results, pass, id, "result.json")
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
	if err == nil && (rec.ID != id || rec.Pass != pass || rec.State != "ran" && rec.State != "stopped") {
		err, why = errors.New("another result"), "it is not the result of this step"
	}
	failedInstall := slices.ContainsFunc(rec.Install, func(i installRecord) bool {
		return i.TimedOut || i.Signal != nil || i.Exit == nil || *i.Exit != 0
	})
	switch {
	case err != nil:
		problem := fmt.Sprintf("qory could not read %s/%s/result.json: %s.", pass, id, strings.TrimSuffix(why, "."))
		if errors.Is(err, fs.ErrNotExist) {
			problem = "qory found no result.json for this step."
		}
		return checkText{point: fmt.Sprintf("Locked check %s has no result.", id), problem: problem, fix: again}, stepNotJudged
	case rec.State == "stopped":
		if rec.Stop == nil || strings.TrimSpace(*rec.Stop) == "" {
			return checkText{point: fmt.Sprintf("Locked check %s did not run to its end.", id), fix: again}, stepNotJudged
		}
		if stoppedByApp(results, pass, *rec.Stop) {
			// The work item goes back to Build.
			return stoppedText(id, *rec.Stop, "push the change."), stepAppStopped
		}
		return stoppedText(id, *rec.Stop, "start the stage again from the work item."), stepNotJudged
	case failedInstall:
		return checkText{point: fmt.Sprintf("An install before locked check %s failed, so the check did not run.", id), fix: fix}, stepNotJudged
	case rec.TimedOut != nil && *rec.TimedOut:
		return checkText{point: fmt.Sprintf("Locked check %s was stopped at its time limit.", id), fix: fix}, stepFailed
	case rec.OOMKilled:
		return checkText{point: fmt.Sprintf("Locked check %s was stopped because it used more memory than the run allows.", id), fix: fix}, stepFailed
	case rec.Signal != nil:
		return checkText{point: fmt.Sprintf("Locked check %s was stopped by signal %s.", id, stepSignal(*rec.Signal)), fix: fix}, stepFailed
	case rec.Exit == nil || *rec.Exit != 0:
		status := "no exit status"
		if rec.Exit != nil {
			status = "exit status " + strconv.Itoa(*rec.Exit)
		}
		return checkText{point: fmt.Sprintf("Locked check %s failed with %s.", id, status), fix: fix}, stepFailed
	}
	if start, _ := readStartRecord(results, pass); start.Ended != nil && !stepOfCriterion.MatchString(id) {
		return stoppedText(id, start.Ended.Cause, "push the change."), stepAppStopped
	}
	return checkText{}, stepPassed
}

// stoppedText is the text of the step id that stop, its stop line, stopped; then is what a
// person does after the first sentence of stop.
func stoppedText(id, stop, then string) checkText {
	return checkText{point: fmt.Sprintf("Locked check %s did not run to its end.", id), problem: stop,
		fix: "Follow the first sentence of the problem, then " + then}
}

// shownCheckPoint is point, a point of [lockedCheckFailure] for the step id, as a member
// reads it: with the criterion that the id names, see [stepOfCriterion], in place of the id,
// and with no name for an id of another form.
func shownCheckPoint(point, id string) string {
	name := "check"
	if c := stepOfCriterion.FindStringSubmatch(id); c != nil {
		name = "check of " + strings.ToUpper(c[1])
	}
	return strings.NewReplacer("Locked check "+id, "A "+name, "locked check "+id, "a "+name).Replace(point)
}

// stepEvents is the events of the findings from the step results in results, for the
// steps ids of the first pass: one blocking check finding locked-check-<id> for each step
// that [lockedCheckFailure] finds, raised or repeated, and a close of each open finding of a
// locked check that has none now, and, with another reason, one of a step that the
// manifest no longer has. The point is [shownCheckPoint]'s, and the other texts have the
// step's id: with no problem in the result, the problem is the point with the id. The
// second pass runs the checks again in the put-back copy and raises no finding here: the
// reviewers judge its results, and the finding of the step's criterion has its cause, see
// [criterionCauses].
func (w where) stepEvents(r *refs, found contracts.Findings, results string, ids []string) []contracts.FindingsPostEvent {
	var events []contracts.FindingsPostEvent
	failed := map[string]bool{}
	for _, id := range ids {
		t, ok := lockedCheckFailure(results, passFirst, id)
		if !ok {
			continue
		}
		failed[lockedCheck+id] = true
		if t.problem == "" {
			t.problem = t.point
		}
		t.point = shownCheckPoint(t.point, id)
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
