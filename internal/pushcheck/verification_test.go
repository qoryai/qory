package pushcheck

import (
	"encoding/base64"
	"testing"

	"github.com/qoryai/forager/session"
)

// stepsNotMet is qory's judgement of a run whose locked check of ac-2 passed on the commit
// and failed in the put-back copy.
var stepsNotMet = map[string]string{"ac-2": "Locked check ac-2-1 failed with exit status 1 in the put-back copy."}

// verificationWith is a verification of one commit whose matrix has rows.
func verificationWith(rows string) string {
	return `{"target_version":"c0ffee","criteria_version":1,"matrix":[` + rows + `],"not_verified":[],"failed_scenarios":[],"model_families":["x"]}`
}

// TestVerificationAboveStepsRefusesARaisedState is a verification that has as met a
// criterion whose locked check did not succeed: the 422 says which criterion to change, with
// the step's point as the cause, also for a withdrawal with files and on the push step.
func TestVerificationAboveStepsRefusesARaisedState(t *testing.T) {
	raised := verificationWith(`{"criterion":"ac-1","state":"met","evidence":"e"},{"criterion":"ac-2","state":"met","evidence":"e"}`)
	const want = "Change the state of ac-2 in the verification from met to not_met, and push again.\n" +
		"  Locked check ac-2-1 failed with exit status 1 in the put-back copy."
	r := VerificationAboveStepsPost(stepsNotMet, session.RunAPIRequest{Path: "/artifacts", Body: verdictPush(t, "verification", raised)})
	wantRefusal(t, "a push", r, "Change the state of ac-2", "Locked check ac-2-1 failed")
	if r != nil && r.Message != want {
		t.Errorf("the refusal is %q, want %q", r.Message, want)
	}
	withdrawal := []byte(`{"type":"verification","name":"main","withdraw":true,"files":[{"filename":"verification.json","content_base64":"` +
		base64.StdEncoding.EncodeToString([]byte(raised)) + `"}]}`)
	wantRefusal(t, "a withdrawal with files", VerificationAboveStepsPost(stepsNotMet, session.RunAPIRequest{Path: "/artifacts", Body: withdrawal}),
		"Change the state of ac-2", "in the put-back copy")
	f := VerificationAboveSteps(stepsNotMet, "verification", []File{{Name: "verification.json", Content: []byte(raised)}})
	if f == nil || f.Step != "Change the state of ac-2 in the verification from met to not_met.\n  Locked check ac-2-1 failed with exit status 1 in the put-back copy." {
		t.Errorf("the push step's failure is %+v", f)
	}
}

// TestVerificationAboveStepsStoresWhatTheStepsAllow is a verification whose states match or
// are lower than qory's judgement: it passes, and so does a criterion with no step, such as
// one that a demo checks, a run with no steps, another type, and a file that the review
// counts as no verification.
func TestVerificationAboveStepsStoresWhatTheStepsAllow(t *testing.T) {
	push := func(typ, content string) session.RunAPIRequest {
		return session.RunAPIRequest{Path: "/artifacts", Body: verdictPush(t, typ, content)}
	}
	for _, c := range []struct {
		name   string
		notMet map[string]string
		req    session.RunAPIRequest
	}{
		{"the state of the steps", stepsNotMet, push("verification", verificationWith(`{"criterion":"ac-2","state":"not_met","evidence":"e"}`))},
		{"not verified", stepsNotMet, push("verification",
			`{"target_version":"c0ffee","criteria_version":1,"matrix":[],"not_verified":[{"criterion":"ac-2","reason":"r"}],"failed_scenarios":[]}`)},
		{"a met criterion whose checks passed", stepsNotMet, push("verification", verificationWith(`{"criterion":"ac-1","state":"met","evidence":"e"}`))},
		{"a demo criterion", stepsNotMet, push("verification", verificationWith(`{"criterion":"ac-3","state":"met","evidence":"Demo video: scenario 1"}`))},
		{"a run with no steps", nil, push("verification", verificationWith(`{"criterion":"ac-2","state":"met","evidence":"e"}`))},
		{"another type", stepsNotMet, push("notes", verificationWith(`{"criterion":"ac-2","state":"met","evidence":"e"}`))},
		{"no JSON", stepsNotMet, push("verification", `nope`)},
		{"a matrix that is no list", stepsNotMet, push("verification", `{"matrix":{"criterion":"ac-2","state":"met"}}`)},
		{"a withdrawal", stepsNotMet, session.RunAPIRequest{Path: "/artifacts", Body: []byte(`{"type":"verification","name":"main","withdraw":true}`)}},
		{"another path", stepsNotMet, session.RunAPIRequest{Path: "/verdict", Body: []byte(`{"verdict":"passed"}`)}},
	} {
		wantRefusal(t, c.name, VerificationAboveStepsPost(c.notMet, c.req), "", "")
	}
}

// TestVerificationAboveStepsStopsAFileThatCannotBeRead is a verification whose matrix, or a
// row of it, has a member twice or in another case: a reader could take another state than
// the check did, so the push is refused.
func TestVerificationAboveStepsStopsAFileThatCannotBeRead(t *testing.T) {
	for _, c := range []struct{ name, content string }{
		{"matrix twice", `{"matrix":[{"criterion":"ac-2","state":"not_met"}],"matrix":[{"criterion":"ac-2","state":"met"}]}`},
		{"matrix in another case", `{"Matrix":[{"criterion":"ac-2","state":"met"}]}`},
		{"state twice", verificationWith(`{"criterion":"ac-2","state":"not_met","state":"met","evidence":"e"}`)},
		{"criterion in another case", verificationWith(`{"Criterion":"ac-2","state":"met","evidence":"e"}`)},
	} {
		r := VerificationAboveStepsPost(stepsNotMet, session.RunAPIRequest{Path: "/artifacts", Body: verdictPush(t, "verification", c.content)})
		wantRefusal(t, c.name, r, "Send each member of the push once", "Send each member of the push once")
	}
}
