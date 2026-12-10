package provisioner

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sync"

	"github.com/qoryai/integrations/contracts"
	"github.com/santhosh-tekuri/jsonschema/v6"
)

// The names of run/v1's schemas of the next-session request and its answer.
const (
	nextSessionRequestSchema = "next-session-request.schema.json"
	nextSessionAnswerSchema  = "next-session-answer.schema.json"
)

// compiledAnswer is run/v1 next-session-answer.schema.json, compiled once.
var compiledAnswer = sync.OnceValues(func() (*jsonschema.Schema, error) {
	s, err := contracts.CompileRun(nextSessionAnswerSchema)
	if err != nil {
		return nil, fmt.Errorf("the contract's schema %s does not compile", nextSessionAnswerSchema)
	}
	return s, nil
})

// compiledRequest is run/v1 next-session-request.schema.json, compiled once.
var compiledRequest = sync.OnceValues(func() (*jsonschema.Schema, error) {
	s, err := contracts.CompileRun(nextSessionRequestSchema)
	if err != nil {
		return nil, fmt.Errorf("the contract's schema %s does not compile", nextSessionRequestSchema)
	}
	return s, nil
})

// DraftFacts are the members of the next-session request about the work item's draft,
// each left out of the request when "": the draft's version when the session ended, and
// the result of the merge of the base, one of [contracts.NextSessionBaseCurrent],
// [contracts.NextSessionBaseMerged] or [contracts.NextSessionBaseConflicted], with the
// version of the base that qory merged or tried to merge.
type DraftFacts struct {
	DraftVersion, Base, BaseVersion string
	// ChangeRequests is the same facts for the folder of each change request other than the
	// working folder, by its name; nil for none.
	ChangeRequests []contracts.NextSessionChangeRequest
}

// NextSessionBody is the body of the next-session request after the session numbered
// session by Forager, which ended in state with reason, "" for none, and with the facts d
// about the draft. Session 0 is the request before the first session, with state and
// reason "", which the body writes as null, and no DraftVersion, in no folder either. Each
// member of d that is sent is listed in must_understand. The body is run/v1 next-session-request.schema.json,
// checked against that schema before it is sent.
func NextSessionBody(session int, state, reason string, d DraftFacts) ([]byte, error) {
	// The schema cannot express it: before the first session no session ended, so there
	// is no draft version. A merge of the base before it is reported.
	if session == 0 && (d.DraftVersion != "" || slices.ContainsFunc(d.ChangeRequests, func(c contracts.NextSessionChangeRequest) bool { return c.DraftVersion != "" })) {
		return nil, errors.New("the request before the first session has a draft version, which only a session that ended has")
	}
	req := contracts.NextSessionRequest{Session: session, DraftVersion: d.DraftVersion, Base: d.Base, BaseVersion: d.BaseVersion, ChangeRequests: d.ChangeRequests}
	if state != "" {
		req.State = &state
	}
	if reason != "" {
		req.Reason = &reason
	}
	for _, m := range []struct{ value, pointer string }{{d.DraftVersion, "/draft_version"}, {d.Base, "/base"}, {d.BaseVersion, "/base_version"}} {
		if m.value != "" {
			req.MustUnderstand = append(req.MustUnderstand, m.pointer)
		}
	}
	// A reader that dropped the folders' facts would restart a folder's merge on a wrong base.
	if len(d.ChangeRequests) > 0 {
		req.MustUnderstand = append(req.MustUnderstand, "/change_requests")
	}
	body, err := json.Marshal(req)
	if err != nil {
		return nil, err
	}
	s, err := compiledRequest()
	if err != nil {
		return nil, err
	}
	var checked contracts.NextSessionRequest
	if err := readChecked(s, nextSessionRequestSchema, body, &checked); err != nil {
		return nil, err
	}
	return body, nil
}

// ReadNextSessionAnswer reads body, the answer to the next-session request, run/v1
// next-session-answer.schema.json. The schema checks the bytes before they are decoded.
// Then the rules that the schema states and cannot check are checked: the inputs,
// compacted, are at most contracts.MaxInputs bytes, and the model choice is checked as
// [checkRunSettings] checks run settings. The error contains the schema's name or a
// byte count, never a value of body.
func ReadNextSessionAnswer(body []byte) (contracts.NextSessionAnswer, error) {
	s, err := compiledAnswer()
	if err != nil {
		return contracts.NextSessionAnswer{}, err
	}
	var a contracts.NextSessionAnswer
	if err := readChecked(s, nextSessionAnswerSchema, body, &a); err != nil {
		return contracts.NextSessionAnswer{}, err
	}
	if a.Next == contracts.NextSessionKindEnd {
		return a, nil
	}
	var inputs bytes.Buffer
	if json.Compact(&inputs, a.Inputs) != nil || inputs.Len() > contracts.MaxInputs {
		return contracts.NextSessionAnswer{}, fmt.Errorf("its inputs are larger than %d bytes", contracts.MaxInputs)
	}
	if c := a.ModelChoice; c != nil {
		rs := &contracts.RunSettings{Runtime: c.Runtime, Model: c.Model, Effort: c.Effort, ProviderModels: c.ProviderModels, Tiers: c.Tiers}
		if err := checkRunSettings(nextSessionAnswerSchema, rs); err != nil {
			return contracts.NextSessionAnswer{}, err
		}
	}
	return a, nil
}
