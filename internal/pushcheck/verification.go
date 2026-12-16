package pushcheck

import (
	"encoding/json"
	"errors"
	"fmt"

	"github.com/qoryai/forager/session"
)

// verificationType is the artifact type of a verification, see
// contracts/harness/v1/verification.schema.json.
const verificationType = "verification"

// textAboveSteps is the fix of a verification that has a criterion as met that the step
// results have as not met, with the criterion.
const textAboveSteps = "Change the state of %s in the verification from met to not_met"

// VerificationAboveSteps is the check of a push of artifactType with files against notMet,
// qory's judgement of the criteria from the results of the steps before the session: the
// point of a failed step by criterion id. A push of a verification whose file has a row of
// matrix with a criterion of notMet and the state met fails, for the first such row, with
// the step's point as the cause. Another type, a file that is no JSON object or whose
// matrix is no list, and a row that is no object, pass: the review after Verify counts such
// a verification as none. A file or a row with a member twice, or with one whose name
// differs from matrix, criterion or state only in case, fails as [unreadPush] has it. With
// notMet empty, every push passes.
func VerificationAboveSteps(notMet map[string]string, artifactType string, files []File) *Failure {
	if len(notMet) == 0 || artifactType != verificationType {
		return nil
	}
	for _, f := range files {
		top, err := members(f.Content, []string{"matrix"})
		if errors.Is(err, errAmbiguous) {
			return unreadPush(err)
		}
		var rows []json.RawMessage
		if err != nil || json.Unmarshal(top["matrix"], &rows) != nil {
			continue
		}
		for _, raw := range rows {
			row, err := members(raw, []string{"criterion", "state"})
			if errors.Is(err, errAmbiguous) {
				return unreadPush(err)
			}
			var criterion, state string
			if err != nil || json.Unmarshal(row["criterion"], &criterion) != nil || json.Unmarshal(row["state"], &state) != nil {
				continue
			}
			if point, ok := notMet[criterion]; ok && state == "met" {
				// criterion is a key of notMet, a criterion id with no character to hide.
				return failure(fmt.Sprintf(textAboveSteps, criterion), point)
			}
		}
	}
	return nil
}

// VerificationAboveStepsPost is [VerificationAboveSteps] of a POST to the run API: a push of
// /artifacts, a withdrawal with files too, as its 422. A POST of another path, and a
// withdrawal with no files, pass. With notMet not empty, a POST of /artifacts that
// [readRunAPIPost] cannot read in one way is the refusal of [unreadPush].
func VerificationAboveStepsPost(notMet map[string]string, req session.RunAPIRequest) *session.RunAPIRefusal {
	if len(notMet) == 0 {
		return nil
	}
	post, err := readRunAPIPost(req)
	switch {
	case post.kind != postPush:
		return nil
	case err != nil:
		return unreadPush(err).Refusal()
	}
	return VerificationAboveSteps(notMet, post.artifactType, post.files).Refusal()
}
