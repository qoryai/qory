package cmd

import (
	"context"
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/qoryai/integrations/contracts"

	"github.com/qoryai/qory/internal/runapi"
	"github.com/qoryai/qory/internal/stepmanifest"
)

// The return of a work item whose checks failed before session 1: qory raises the findings
// that the review after Verify raises for the same failures, sends the verdict
// changes-requested and asks for the next session as after session 1. No session starts.

const (
	// textChecksFailed is the line of a run whose checks failed before session 1.
	textChecksFailed = "A check or a demo failed before session 1, so no session starts."
	// textMergeRed is the line of a run whose tests failed on qory's merge of the base before
	// session 1, and its stop when the work item cannot return, with the base's branch.
	textMergeRed = "The tests failed after %s was merged in, so no agent starts"
	// textNoReturn is the stop of such a run whose next-session answer starts a session,
	// against the canReturn of [stageNow].
	textNoReturn = "Qory Apiary started a session after the failed check, although the work item can return"
	// textNotReturned ends the cause of a stop before the work item was returned.
	textNotReturned = "the work item was not returned"
)

// failedOnTheChange reports whether the steps of m before session 1 failed on the change,
// from results, the folder of their results: a criterion of notMet, see [notMetCriteria], a
// step of the first pass that the app stopped, or a demo scenario, one of scenarios. A step
// that names no criterion and failed otherwise does not count: its tool failed, not the
// change. A step of either pass that says nothing about the change, [stepNotJudged], makes it
// false: the sessions start.
func failedOnTheChange(results string, m *stepmanifest.Manifest, notMet map[string]string) (scenarios []verificationFailure, failed bool) {
	failed = len(notMet) > 0
	for _, s := range m.Steps {
		_, end := readStepEnd(results, passFirst, s.ID)
		if end == stepNotJudged {
			return nil, false
		}
		failed = failed || end == stepAppStopped
	}
	if m.PutBack != nil {
		for _, id := range m.PutBack.Steps {
			if _, end := readStepEnd(results, passSecond, id); end == stepNotJudged {
				return nil, false
			}
		}
	}
	scenarios = failedScenarios(results, m)
	return scenarios, failed || len(scenarios) > 0
}

// failedScenarios is the failure of each demo scenario in failed_scenarios of the result
// file of a step of m with harness, in the first pass. A file without the member, or one that
// qory cannot read, has none. When the app ended in that pass, the cause has the app's line
// too: the step ran before qory wrote it.
func failedScenarios(results string, m *stepmanifest.Manifest) []verificationFailure {
	var out []verificationFailure
	seen := map[string]bool{}
	start, _ := readStartRecord(results, passFirst)
	for _, s := range m.Steps {
		if !s.Harness {
			continue
		}
		data, err := os.ReadFile(filepath.Join(results, passFirst, s.ID, "result"))
		if err != nil {
			continue
		}
		var file struct {
			FailedScenarios []struct {
				Scenario string `json:"scenario,case:strict"`
				Title    string `json:"title,case:strict"`
				Cause    string `json:"cause,case:strict"`
			} `json:"failed_scenarios,case:strict"`
		}
		if json.Unmarshal(data, &file) != nil {
			continue
		}
		for _, f := range file.FailedScenarios {
			if scenarioForm.MatchString(f.Scenario) && !seen[f.Scenario] {
				seen[f.Scenario] = true
				if start.Ended != nil && !strings.Contains(f.Cause, start.Ended.Cause) {
					f.Cause += "\n" + start.Ended.Cause
				}
				out = append(out, scenarioFailure(f.Scenario, f.Title, f.Cause))
			}
		}
	}
	return out
}

// stageToReturn reads the stage of the work item, whose canReturn says whether the work item
// can return before session 1.
func (f *findingsRun) stageToReturn(ctx context.Context) (stageNow, error) {
	client, err := f.client(textNotReturned)
	if err != nil {
		return stageNow{}, err
	}
	return readStage(ctx, client, textNotReturned)
}

// returnFailed posts the findings of the steps that failed on the change, see
// [failedOnTheChange], on stage, and sends the verdict changes-requested. notMet is the criteria that
// are not met, with the point as a member reads it. It first writes put-back.json, whose
// files are in the causes, with no copy for a reviewer. It closes no finding of a criterion
// or a scenario: a check that passed is less than a verification, so the review after Verify
// closes them.
func (f *findingsRun) returnFailed(ctx context.Context, stage stageNow, steps *stepsPlan, results string, notMet map[string]string, scenarios []verificationFailure) error {
	if steps.manifest.PutBack != nil {
		file, err := putBackFileOf(ctx, steps, func(int) (string, error) { return "", nil })
		if err != nil {
			return putBackListStop(textPutBackReturn, err)
		}
		if err := writePutBackFile(filepath.Join(results, passSecond), file); err != nil {
			return putBackStop(textPutBackReturn, err)
		}
	}
	client, err := f.client(textNotReturned)
	if err != nil {
		return err
	}
	w := where{f.target, stage.id}
	causes := criterionCauses(results, steps.manifest)
	_, _, err = f.poster.round(ctx, f.occasion(), textNotReturned, func(found contracts.Findings) ([]contracts.FindingBase, []contracts.FindingsPostEvent, error) {
		r := &refs{}
		var events []contracts.FindingsPostEvent
		for _, id := range slices.Sorted(maps.Keys(notMet)) {
			events = append(events, w.failureEvents(r, found, notMetFailure(id, notMet[id], causes[id]))...)
		}
		for _, s := range scenarios {
			events = append(events, w.failureEvents(r, found, s)...)
		}
		return f.bases(found), append(events, w.stepEvents(r, found, results, firstPassSteps(steps))...), nil
	})
	if err != nil {
		return err
	}
	if err := postVerdict(ctx, client, runapi.VerdictChangesRequested, nil, nil, maxSubmissionTries); err != nil {
		return withCause(reviewStop("Posting the verdict of the checks failed, so "+textNotReturned, shownError(err)), err)
	}
	return nil
}
