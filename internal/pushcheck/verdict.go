package pushcheck

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/qoryai/forager/session"

	"github.com/qoryai/qory/internal/exports"
	"github.com/qoryai/qory/internal/runapi"
	"github.com/qoryai/qory/internal/verdictformat"
)

// verdictType is the artifact type of a verdict document. The run API reads only an
// artifact of the exact type verdict as a verdict: type names are lower case and match
// exactly, and a file named verdict.json in another type is never read as one.
const verdictType = "verdict"

// verdictMembers are the members of a verdict document that the check reads.
var verdictMembers = []string{"verdict", "points", "track", "stage", "full_suite"}

// The first lines of the refusals of [SessionVerdict], [ReviewVerdict] and
// [NoSessionVerdict] for a verdict document: textVerdictNoSession for every document while
// no session runs, textVerdictFix for a verdict that a session that does not judge may not
// record, textVerdictReviewFix for one that a review session may not record, and either of
// those two for a document that cannot be read. A push that [readRunAPIPost] cannot read,
// and a path that is another spelling, have the refusal of [unreadPush].
const (
	textVerdictFix       = "Record escalate or no verdict: a later workflow of the stage judges this work."
	textVerdictReviewFix = "Record changes-requested, escalate or no verdict: qory sends passed after the round."
	textVerdictNoSession = "Post the verdict from a session of the run."
	// textVerdictTrackFix is the first line for a verdict with a track from a session that
	// does not judge.
	textVerdictTrackFix = "Record the verdict with no track: a later workflow of the stage judges this work."
	// textVerdictStageFix and textVerdictReviewStageFix are the first lines for a verdict
	// with a stage from a session that does not judge, and from a review session.
	textVerdictStageFix       = "Record the verdict with no stage: only a session that judges picks the start."
	textVerdictReviewStageFix = "Record the verdict with no stage: qory sends the verdict after the round."
	// textStagePassedFix and textStageFormFix are the first lines for a verdict with a stage
	// from a session that judges: with a kind other than passed, and a stage that breaks
	// the schema.
	// textVerdictReadFix is the first line for a verdict that cannot be read in one way,
	// from a session that judges or in a run that limits no verdict.
	textVerdictReadFix = "Send the verdict as one JSON object, with each member once in lower case."
	// textVerdictSuiteFix is the first line for a verdict with full_suite, from any session.
	textVerdictSuiteFix = "Remove full_suite from the verdict: qory writes it."
	textStagePassedFix  = "Record the stage only with passed."
	textStageFormFix    = "Send the stage as {id, reason}, as contracts/harness/v1/verdict.schema.json defines it."
)

// verdictRule is what a session may record: allows reports whether it may record the
// verdict, and fix is the first line of the refusal of a verdict that it may not and of a
// document that cannot be read. A rule with no allows is the rule of a run with no
// session: no verdict is recorded, whatever the document. noTrack is whether a verdict
// that the rule allows may propose no track: a track is the proposal of a session that
// judges. stageFix is the first line of the refusal of a verdict with a stage: the rule
// allows no stage. stageFirst checks the stage before the kind: a review session's passed
// without the stage may pass on a head that had passed, so the stage is what it fixes.
type verdictRule struct {
	allows     func(verdict string) bool
	fix        string
	noTrack    bool
	stageFix   string
	stageFirst bool
}

var (
	// escalateOnly is the rule of a session whose workflow does not judge.
	escalateOnly = verdictRule{allows: func(v string) bool { return v == runapi.VerdictEscalate }, fix: textVerdictFix, noTrack: true,
		stageFix: textVerdictStageFix}
	// notPassed is the rule of a review session: qory sends the verdict passed.
	notPassed = verdictRule{allows: func(v string) bool {
		return v == runapi.VerdictChangesRequested || v == runapi.VerdictEscalate
	}, fix: textVerdictReviewFix, stageFix: textVerdictReviewStageFix, stageFirst: true}
	// passedAgain is the rule of a review session whose head already had the last passed
	// review: it may also record passed.
	passedAgain = verdictRule{allows: func(v string) bool {
		return notPassed.allows(v) || v == runapi.VerdictPassed
	}, fix: textVerdictReviewFix, stageFix: textVerdictReviewStageFix, stageFirst: true}
	// noSession is the rule of a POST while no session runs.
	noSession = verdictRule{fix: textVerdictNoSession}
)

// SessionVerdict is the check of a POST to the run API from a session whose workflow
// entry has judges set to judges. For a workflow that judges it checks only the stage of a
// verdict, see [stageFailure], that the verdict has no full_suite, see [checkSuite], which
// no session's verdict may have, and that a POST of /verdict or /artifacts can be read in
// one way, see [eachVerdict]. Otherwise a
// later workflow of the stage judges the work, and the session may record escalate or no
// verdict: the result is nil for every POST but one of /verdict and one of /artifacts of
// the type verdict, and for a verdict of [runapi.VerdictEscalate] with no track and no stage. A push of the type
// verdict is a verdict under any name and is checked in each of its files. A verdict of
// any other value, and a body that is no verdict in the run API's form or that can be read
// in more than one way, such as one with a member twice, is a refusal. So is a POST that
// [readRunAPIPost] cannot read in one way, with the texts of [Checker.RunAPICheck]: a
// push body that is no push or has a member twice, and a path that spells /verdict or
// /artifacts in another way. The refusal is the 422 of [Failure.Refusal]; its first line
// has the fix and is at most 100 characters.
func SessionVerdict(judges bool, req session.RunAPIRequest) *session.RunAPIRefusal {
	if judges {
		return stageFailure(req).Refusal()
	}
	return verdictFailure(escalateOnly, req).Refusal()
}

// stageFailure is the failure of a POST from a session that judges: a POST that cannot be
// read in one way, see [eachVerdict], a verdict with full_suite, or with a stage
// and a kind other than passed, or with a stage that breaks the schema, in the body of
// /verdict or in a file of a push of the type verdict. A stage of null is no stage. Every
// other POST passes.
func stageFailure(req session.RunAPIRequest) *Failure {
	return eachVerdict(req, func(top map[string]json.RawMessage) *Failure {
		if failed := checkSuite(top); failed != nil {
			return failed
		}
		return checkStage(top)
	})
}

// eachVerdict is the first failure of check for the verdict documents of a POST: the body
// of /verdict, and each file of a push of the type verdict. A POST of /verdict or
// /artifacts that cannot be read in one way is a failure, as it is for [verdictFailure]:
// the run API may read a member that is there twice in another way than the check, and
// store what the check did not see. A path in another spelling and a push that cannot be
// read have the refusal of [unreadPush], and a verdict that cannot be read the one of
// [unreadVerdict].
func eachVerdict(req session.RunAPIRequest, check func(top map[string]json.RawMessage) *Failure) *Failure {
	post, err := readRunAPIPost(req)
	switch {
	case post.kind == postOther:
		return nil
	case err != nil && (post.kind == postPush || errors.Is(err, errPathSpelling)):
		return unreadPush(err)
	case post.kind == postVerdict && err != nil:
		return unreadVerdict(textVerdictReadFix, err)
	case post.kind == postVerdict:
		return check(post.document)
	case post.artifactType != verdictType:
		return nil
	}
	for _, f := range post.files {
		top, err := members(f.Content, verdictMembers)
		if err != nil {
			return unreadVerdict(textVerdictReadFix, err)
		}
		if failed := check(top); failed != nil {
			return failed
		}
	}
	return nil
}

// unreadVerdict is the failure for a verdict document that [members] could not read, with
// err as its error and fix as the first line.
func unreadVerdict(fix string, err error) *Failure {
	if errors.Is(err, errAmbiguous) {
		return failureThen(fix, "", "The verdict has a member twice, or one that differs only in case.")
	}
	return failureThen(fix, "", fmt.Sprintf("The body is no verdict: %s.", cut(cleanLine(err.Error()))))
}

// SuiteMember is the check of a POST in a run that limits no session's verdict: the
// refusal of a verdict with full_suite, see [checkSuite], in the body of /verdict or in a
// file of a push of the type verdict, and of a POST of /verdict or /artifacts that cannot
// be read in one way, see [eachVerdict]. Every other POST passes, as it does for a session
// that judges.
func SuiteMember(req session.RunAPIRequest) *session.RunAPIRefusal {
	return eachVerdict(req, checkSuite).Refusal()
}

// checkSuite is the failure of a verdict document of a session, whose members are top, that
// has full_suite: only qory writes the result of the full suite, with the verdicts that it
// posts. A full_suite of null is refused too: the member is not the session's.
func checkSuite(top map[string]json.RawMessage) *Failure {
	if _, has := top["full_suite"]; !has {
		return nil
	}
	return failureThen(textVerdictSuiteFix, "", "The session sent full_suite.")
}

// checkStage is the check of [stageFailure] for one verdict document, whose members are top.
func checkStage(top map[string]json.RawMessage) *Failure {
	stage, has := top["stage"]
	if !has || string(bytes.TrimSpace(stage)) == "null" {
		return nil
	}
	var verdict string
	if json.Unmarshal(top["verdict"], &verdict) != nil {
		return failureThen(textStagePassedFix, "", "The verdict is missing or not a string.")
	}
	if verdict != runapi.VerdictPassed {
		return failureThen(textStagePassedFix, "", fmt.Sprintf("The session sent the verdict %s.", exports.Value(cut(cleanLine(verdict)), true)))
	}
	document := append(append([]byte(`{"verdict": "passed", "stage": `), stage...), '}')
	if err := verdictformat.Check(document); err != nil {
		// The error's fix names the schema, as the first line does: only the rules follow.
		_, rules, _ := strings.Cut(err.Error(), ": ")
		return failureThen(textStageFormFix, "", cut(cleanLine(rules)))
	}
	return nil
}

// ReviewVerdict is the check of [SessionVerdict] for a POST from a review session, whose
// verdict qory sends after the round: a verdict of [runapi.VerdictChangesRequested] or
// [runapi.VerdictEscalate] is no refusal, and the verdict passed is one unless
// headHadPassed is true: the head that the session reviews already had the work item's
// last passed review, so the session may record passed again. Any other value, a body
// that cannot be read in one way and a path in another spelling are refusals, as they are
// for a session that does not judge, and the same POSTs are read.
func ReviewVerdict(req session.RunAPIRequest, headHadPassed bool) *session.RunAPIRefusal {
	if headHadPassed {
		return verdictFailure(passedAgain, req).Refusal()
	}
	return verdictFailure(notPassed, req).Refusal()
}

// NoSessionVerdict is the check of [SessionVerdict] for a POST that is checked while no
// session runs: every verdict is a refusal, escalate too, and the same POSTs are read.
// Behind a wall, Forager answers 403 run_api_no_session to a POST that no running session
// sent, such as one of a setup command, before any check. A POST that a session sent
// still reaches this check when Forager checks it after that session's join returned:
// Forager reads the session from the POST's head and may check its body later.
func NoSessionVerdict(req session.RunAPIRequest) *session.RunAPIRefusal {
	return verdictFailure(noSession, req).Refusal()
}

// verdictFailure is the failure of [SessionVerdict], [ReviewVerdict] or
// [NoSessionVerdict], by the rule; nil for a POST that passes.
func verdictFailure(rule verdictRule, req session.RunAPIRequest) *Failure {
	post, err := readRunAPIPost(req)
	switch {
	case post.kind == postOther:
		return nil
	case err != nil && (post.kind == postPush || errors.Is(err, errPathSpelling)):
		return unreadPush(err)
	case post.kind == postVerdict:
		return checkVerdictDocument(rule, post.document, err)
	case post.artifactType != verdictType:
		return nil
	}
	for _, f := range post.files {
		top, err := members(f.Content, verdictMembers)
		if failed := checkVerdictDocument(rule, top, err); failed != nil {
			return failed
		}
	}
	return nil
}

// checkVerdictDocument is the check of [SessionVerdict] for one verdict document, whose
// members are top and whose read failed with err, by the rule.
func checkVerdictDocument(rule verdictRule, top map[string]json.RawMessage, err error) *Failure {
	if rule.allows == nil {
		return failureThen(textVerdictNoSession, "", "The run takes no verdict between its sessions.")
	}
	if err != nil {
		return unreadVerdict(rule.fix, err)
	}
	if failed := checkSuite(top); failed != nil {
		return failed
	}
	var verdict string
	if json.Unmarshal(top["verdict"], &verdict) != nil {
		return failureThen(rule.fix, "", "The verdict is missing or not a string.")
	}
	stage, hasStage := top["stage"]
	hasStage = hasStage && string(bytes.TrimSpace(stage)) != "null"
	if hasStage && rule.stageFirst {
		return failureThen(rule.stageFix, "", "The session sent a stage.")
	}
	if !rule.allows(verdict) {
		return failureThen(rule.fix, "", fmt.Sprintf("The session sent the verdict %s.", exports.Value(cut(cleanLine(verdict)), true)))
	}
	if track, has := top["track"]; rule.noTrack && has && string(bytes.TrimSpace(track)) != "null" {
		return failureThen(textVerdictTrackFix, "", "The session sent a track, and only a session that judges proposes one.")
	}
	if hasStage {
		return failureThen(rule.stageFix, "", "The session sent a stage.")
	}
	return nil
}
