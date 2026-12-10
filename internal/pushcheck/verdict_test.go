package pushcheck

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/qoryai/forager/session"

	"github.com/qoryai/qory/internal/runapi"
)

const (
	fixText          = "Record escalate or no verdict: a later workflow of the stage judges this work."
	reviewFixText    = "Record changes-requested, escalate or no verdict: qory sends passed after the round."
	noSessionFixText = "Post the verdict from a session of the run."
	pathFix          = "Send the POST to the run's /verdict or /artifacts path."
	readFixText      = "Send the verdict as one JSON object, with each member once in lower case."
)

// wantRefusal checks that r is the 422 refusal of a push check with text in its message,
// or, for text "", that r is nil. A fix that is not "" starts the message.
func wantRefusal(t *testing.T, name string, r *session.RunAPIRefusal, fix, text string) {
	t.Helper()
	if text == "" {
		if r != nil {
			t.Errorf("%s: refusal %q, want none", name, r.Message)
		}
		return
	}
	if r == nil {
		t.Errorf("%s: no refusal", name)
		return
	}
	if r.Status != http.StatusUnprocessableEntity || r.Code != runapi.CodePushCheckFailed {
		t.Errorf("%s: status %d code %q, want 422 %q", name, r.Status, r.Code, runapi.CodePushCheckFailed)
	}
	first, _, _ := strings.Cut(r.Message, "\n")
	if (fix != "" && !strings.HasPrefix(first, fix)) || len(first) > 100 {
		t.Errorf("%s: first line %q (%d characters) is not %q", name, first, len(first), fix)
	}
	if !strings.Contains(r.Message, text) {
		t.Errorf("%s: message %q has no %q", name, r.Message, text)
	}
}

func TestSessionVerdict(t *testing.T) {
	for _, c := range []struct {
		name    string
		path    string
		body    string
		refused string // text the message has, "" for no refusal
	}{
		{"escalate is stored", "/verdict", `{"verdict":"escalate","points":[{"text":"x"}]}`, ""},
		{"passed is refused", "/verdict", `{"verdict":"passed"}`, `The session sent the verdict "passed".`},
		{"changes-requested is refused", "/verdict", `{"verdict":"changes-requested"}`, `"changes-requested"`},
		{"another case is refused", "/verdict", `{"verdict":"Escalate"}`, "Escalate"},
		{"a verdict twice is refused", "/verdict", `{"verdict":"escalate","verdict":"passed"}`, "a member twice"},
		{"a verdict twice, passed first", "/verdict", `{"verdict":"passed","verdict":"escalate"}`, "a member twice"},
		{"a name in another case is refused", "/verdict", `{"verdict":"escalate","VERDICT":"passed"}`, "differs only in case"},
		{"no verdict is refused", "/verdict", `{"points":[]}`, "missing or not a string"},
		{"a number is refused", "/verdict", `{"verdict":1}`, "missing or not a string"},
		{"not an object is refused", "/verdict", `[]`, "The body is no verdict"},
		{"not JSON is refused", "/verdict", `nope`, "The body is no verdict"},
		{"another POST is not checked", "/pushed-commits", `nope`, ""},
		{"next-session is not checked", "/next-session", `{"verdict":"passed"}`, ""},
	} {
		r := SessionVerdict(false, session.RunAPIRequest{Path: c.path, Body: []byte(c.body)})
		wantRefusal(t, c.name, r, fixText, c.refused)
	}
}

// TestSessionVerdictRefusesATrack: a session that does not judge proposes no track, also
// with escalate, in a POST and in a pushed file. A track of null is none, and a session
// that judges and a review session keep theirs.
func TestSessionVerdictRefusesATrack(t *testing.T) {
	const (
		trackFix = "Record the verdict with no track: a later workflow of the stage judges this work."
		why      = "The session sent a track, and only a session that judges proposes one."
		track    = `{"verdict":"escalate","track":{"id":"small-change","reason":"One file."}}`
	)
	post := session.RunAPIRequest{Path: "/verdict", Body: []byte(track)}
	wantRefusal(t, "a POST with a track", SessionVerdict(false, post), trackFix, why)
	push := session.RunAPIRequest{Path: "/artifacts", Body: []byte(`{"type":"verdict","name":"main","files":[{"filename":"v.json","content_base64":"` +
		base64.StdEncoding.EncodeToString([]byte(track)) + `"}]}`)}
	wantRefusal(t, "a push with a track", SessionVerdict(false, push), trackFix, why)
	null := session.RunAPIRequest{Path: "/verdict", Body: []byte(`{"verdict":"escalate","track":null}`)}
	wantRefusal(t, "a track of null", SessionVerdict(false, null), "", "")
	wantRefusal(t, "a session that judges", SessionVerdict(true, post), "", "")
	wantRefusal(t, "a review session", ReviewVerdict(post, false), "", "")
	passed := session.RunAPIRequest{Path: "/verdict", Body: []byte(`{"verdict":"passed","track":{"id":"small-change","reason":"One file."}}`)}
	wantRefusal(t, "passed with a track", SessionVerdict(false, passed), fixText, `The session sent the verdict "passed".`)
}

// TestSessionVerdictChecksAStage: a session that judges sends a stage only with passed and
// in the schema's form, in a POST and in a pushed file; a session that does not judge and
// a review session send none. A stage of null is none, and a body that cannot be read
// passes a session that judges, as it did before.
func TestSessionVerdictChecksAStage(t *testing.T) {
	const (
		stage      = `{"id":"st_0000000001","reason":"The code is written."}`
		passedFix  = "Record the stage only with passed."
		formFix    = "Send the stage as {id, reason}, as contracts/harness/v1/verdict.schema.json defines it."
		noJudgeFix = "Record the verdict with no stage: only a session that judges picks the start."
		reviewFix  = "Record the verdict with no stage: qory sends the verdict after the round."
		sentAStage = "The session sent a stage."
	)
	reasonOf := func(n int) string { return `{"id":"st_0000000001","reason":"` + strings.Repeat("a", n) + `"}` }
	for _, c := range []struct {
		name, verdict, stage string
		fix, refused         string
	}{
		{"passed with a stage", "passed", stage, "", ""},
		{"a stage of null", "changes-requested", "null", "", ""},
		{"changes-requested with a stage", "changes-requested", stage, passedFix, `The session sent the verdict "changes-requested".`},
		{"escalate with a stage", "escalate", stage, passedFix, `"escalate"`},
		{"a bad id", "passed", `{"id":"build","reason":"The code is written."}`, formFix, "/stage/id"},
		{"no reason", "passed", `{"id":"st_0000000001"}`, formFix, "reason"},
		{"a reason of 301 characters", "passed", reasonOf(301), formFix, "/stage/reason"},
		{"a reason of 300 characters", "passed", reasonOf(300), "", ""},
		{"a reason on two lines", "passed", `{"id":"st_0000000001","reason":"One.\nTwo."}`, formFix, "/stage/reason"},
		{"another member", "passed", `{"id":"st_0000000001","reason":"One.","why":"x"}`, formFix, "why"},
		{"a string", "passed", `"build"`, formFix, "/stage"},
		{"no verdict", "", stage, passedFix, "The verdict is missing or not a string."},
	} {
		document := `{"verdict":"` + c.verdict + `","stage":` + c.stage + `}`
		if c.verdict == "" {
			document = `{"stage":` + c.stage + `}`
		}
		post := session.RunAPIRequest{Path: "/verdict", Body: []byte(document)}
		wantRefusal(t, c.name+", POST", SessionVerdict(true, post), c.fix, c.refused)
		push := session.RunAPIRequest{Path: "/artifacts", Body: verdictPush(t, "verdict", document)}
		wantRefusal(t, c.name+", push", SessionVerdict(true, push), c.fix, c.refused)
	}
	bad := SessionVerdict(true, session.RunAPIRequest{Path: "/verdict", Body: []byte(`{"verdict":"passed","stage":{"id":"build","reason":"One."}}`)})
	if bad == nil || strings.Count(bad.Message, "verdict.schema.json") != 1 {
		t.Errorf("a bad id: the refusal names the schema once: %+v", bad)
	}
	// A verdict that cannot be read in one way is refused: the run API may read it another way.
	for body, cause := range map[string]string{`nope`: "The body is no verdict", `{"verdict":"changes-requested","stage":{},"verdict":"passed"}`: "a member twice"} {
		wantRefusal(t, "a body that cannot be read: "+body, SessionVerdict(true, session.RunAPIRequest{Path: "/verdict", Body: []byte(body)}), readFixText, cause)
		push := session.RunAPIRequest{Path: "/artifacts", Body: verdictPush(t, "verdict", body)}
		wantRefusal(t, "a pushed file that cannot be read: "+body, SessionVerdict(true, push), readFixText, cause)
	}
	other := session.RunAPIRequest{Path: "/verdict", Body: []byte(`{"verdict":"escalate","Stage":` + stage + `}`)}
	wantRefusal(t, "Stage from a session that does not judge", SessionVerdict(false, other), fixText, "differs only in case")
	wantRefusal(t, "Stage from a review session", ReviewVerdict(other, false), reviewFixText, "differs only in case")
	escalate := session.RunAPIRequest{Path: "/verdict", Body: []byte(`{"verdict":"escalate","stage":` + stage + `}`)}
	wantRefusal(t, "a session that does not judge", SessionVerdict(false, escalate), noJudgeFix, sentAStage)
	passedPost := session.RunAPIRequest{Path: "/verdict", Body: []byte(`{"verdict":"passed","stage":` + stage + `}`)}
	wantRefusal(t, "passed with a stage from a session that does not judge", SessionVerdict(false, passedPost), fixText, `The session sent the verdict "passed".`)
	wantRefusal(t, "a review session", ReviewVerdict(escalate, false), reviewFix, sentAStage)
	passed := session.RunAPIRequest{Path: "/artifacts", Body: verdictPush(t, "verdict", `{"verdict":"passed","stage":`+stage+`}`)}
	wantRefusal(t, "a review session on a head that had passed", ReviewVerdict(passed, true), reviewFix, sentAStage)
	null := session.RunAPIRequest{Path: "/verdict", Body: []byte(`{"verdict":"escalate","stage":null}`)}
	wantRefusal(t, "a stage of null from a session that does not judge", SessionVerdict(false, null), "", "")
}

func TestSessionVerdictCutsALongVerdict(t *testing.T) {
	r := SessionVerdict(false, session.RunAPIRequest{Path: "/verdict", Body: []byte(`{"verdict":"` + strings.Repeat("a\\u0007", 5000) + `"}`)})
	if r == nil || len(r.Message) > 1500 || strings.ContainsRune(r.Message, 7) {
		t.Errorf("refusal %+v", r)
	}
}

// verdictPush is the body of a POST of /artifacts of artifactType with one file.
func verdictPush(t *testing.T, artifactType, content string) []byte {
	t.Helper()
	body, err := json.Marshal(map[string]any{"type": artifactType, "name": "main", "files": []map[string]any{
		{"filename": "verdict.json", "content_type": "application/json", "content_base64": []byte(content)},
	}})
	if err != nil {
		t.Fatal(err)
	}
	return body
}

func TestSessionVerdictChecksAPushOfTheTypeVerdict(t *testing.T) {
	for _, c := range []struct {
		name    string
		body    []byte
		refused string
	}{
		{"escalate pushed", verdictPush(t, "verdict", `{"verdict":"escalate","points":[{"text":"x"}]}`), ""},
		{"passed pushed", verdictPush(t, "verdict", `{"verdict":"passed"}`), `"passed"`},
		{"changes-requested pushed", verdictPush(t, "verdict", `{"verdict":"changes-requested"}`), `"changes-requested"`},
		{"a file that is no verdict", verdictPush(t, "verdict", `nope`), "The body is no verdict"},
		{"another type is not read as a verdict", verdictPush(t, "spec", `{"verdict":"passed"}`), ""},
		{"a type in another case is not read as a verdict", verdictPush(t, "Verdict", `{"verdict":"passed"}`), ""},
		{"a withdrawal has no file", []byte(`{"type":"verdict","name":"main","withdraw":true}`), ""},
	} {
		r := SessionVerdict(false, session.RunAPIRequest{Path: "/artifacts", Body: c.body})
		wantRefusal(t, c.name, r, fixText, c.refused)
	}
}

// A push of the type verdict is a verdict under every name.
func TestSessionVerdictIgnoresTheNameOfAPush(t *testing.T) {
	for _, name := range []string{"main", "other", ""} {
		body, err := json.Marshal(map[string]any{"type": "verdict", "name": name, "files": []map[string]any{
			{"filename": "verdict.json", "content_base64": []byte(`{"verdict":"passed"}`)},
		}})
		if err != nil {
			t.Fatal(err)
		}
		wantRefusal(t, "name "+name, SessionVerdict(false, session.RunAPIRequest{Path: "/artifacts", Body: body}), fixText, `"passed"`)
	}
}

// A body that the run API and a JSON reader that takes the last member could read in two
// ways is stopped, for a push and for a verdict, with the member in both orders.
func TestSessionVerdictRefusesAnAmbiguousPOST(t *testing.T) {
	file := `[{"filename":"v.json","content_base64":"` + "eyJ2ZXJkaWN0IjoicGFzc2VkIn0=" + `"}]`
	for _, c := range []struct {
		name, path, body, text string
	}{
		{"type verdict first", "/artifacts", `{"type":"verdict","type":"note","files":` + file + `}`, "Send each member of the push once"},
		{"type verdict last", "/artifacts", `{"type":"note","type":"verdict","files":` + file + `}`, "Send each member of the push once"},
		{"a name in another case", "/artifacts", `{"type":"note","TYPE":"verdict","files":` + file + `}`, "Send each member of the push once"},
		{"files twice", "/artifacts", `{"type":"note","files":[],"files":` + file + `}`, "Send each member of the push once"},
		{"a file member twice", "/artifacts", `{"type":"verdict","files":[{"filename":"a","filename":"b","content_base64":""}]}`, "Send each member of the push once"},
		{"not a push", "/artifacts", `nope`, "Send the push as qory artifact push sends it"},
		{"verdict first", "/verdict", `{"verdict":"escalate","verdict":"passed"}`, "a member twice"},
		{"verdict last", "/verdict", `{"verdict":"passed","verdict":"escalate"}`, "a member twice"},
	} {
		req := session.RunAPIRequest{Path: c.path, Body: []byte(c.body)}
		wantRefusal(t, c.name+", no judges", SessionVerdict(false, req), "", c.text)
		noSession := c.text
		if c.path == "/verdict" {
			noSession = noSessionFixText
		}
		wantRefusal(t, c.name+", no session", NoSessionVerdict(req), "", noSession)
		wantRefusal(t, c.name+", judges", SessionVerdict(true, req), "", c.text)
		wantRefusal(t, c.name+", a run that limits no verdict", SuiteMember(req), "", c.text)
	}
}

// The paths of the table are other spellings of /verdict and /artifacts, and the check
// stops each. Forager cuts the query and decodes the escapes before it passes the path, so
// only the slash spellings reach the check in a run; the other rows keep the check safe
// for a caller that passes the path as it is. The gateway sends on as a verdict or a push
// only the exact /verdict and /artifacts.
func TestSessionVerdictRefusesAPathSpelling(t *testing.T) {
	passed := []byte(`{"verdict":"passed"}`)
	push := verdictPush(t, "verdict", `{"verdict":"passed"}`)
	for _, c := range []struct {
		path string
		body []byte
	}{
		{"/verdict/", passed}, {"//verdict", passed}, {"/verdict//", passed}, {"/verdict?x=1", passed},
		{"/verdict#x", passed}, {"/%76erdict", passed},
		{"/artifacts/", push}, {"//artifacts", push}, {"/artifacts?x=1", push}, {"/%61rtifacts", push},
	} {
		req := session.RunAPIRequest{Path: c.path, Body: c.body}
		text := "The path of the POST is another spelling of it."
		wantRefusal(t, c.path+", no judges", SessionVerdict(false, req), pathFix, text)
		wantRefusal(t, c.path+", no session", NoSessionVerdict(req), pathFix, text)
		wantRefusal(t, c.path+", judges", SessionVerdict(true, req), pathFix, text)
		wantRefusal(t, c.path+", a run that limits no verdict", SuiteMember(req), pathFix, text)
	}
	// Spellings that are other paths: the gateway reads each as no verdict and no push, since
	// it reads no empty segment, no dot segment, and no segment with a slash.
	for _, path := range []string{"/Verdict", "/VERDICT", "/verdicts", "/artifact", "/Artifacts", "/verdict/x", "/%zz",
		"/verdict%2f", "/./verdict", "/../verdict"} {
		req := session.RunAPIRequest{Path: path, Body: passed}
		wantRefusal(t, path, SessionVerdict(false, req), "", "")
		wantRefusal(t, path+", no session", NoSessionVerdict(req), "", "")
	}
}

// Without a session, every verdict is stopped, escalate too.
func TestNoSessionVerdict(t *testing.T) {
	for _, v := range []string{"passed", "changes-requested", "escalate"} {
		for _, req := range []session.RunAPIRequest{
			{Path: "/verdict", Body: []byte(`{"verdict":"` + v + `"}`)},
			{Path: "/artifacts", Body: verdictPush(t, "verdict", `{"verdict":"`+v+`"}`)},
		} {
			wantRefusal(t, v+" on "+req.Path, NoSessionVerdict(req), noSessionFixText, "The run takes no verdict between its sessions.")
		}
	}
	// A verdict that cannot be read has the same refusal.
	for _, req := range []session.RunAPIRequest{
		{Path: "/verdict", Body: []byte(`nope`)},
		{Path: "/verdict", Body: []byte(`{}`)},
		{Path: "/artifacts", Body: verdictPush(t, "verdict", `nope`)},
	} {
		wantRefusal(t, string(req.Body)+" on "+req.Path, NoSessionVerdict(req), noSessionFixText, "The run takes no verdict between its sessions.")
	}
	for _, req := range []session.RunAPIRequest{
		{Path: "/pushed-commits", Body: []byte(`nope`)},
		{Path: "/next-session", Body: []byte(`{}`)},
		{Path: "/artifacts", Body: verdictPush(t, "note", `{"verdict":"passed"}`)},
	} {
		wantRefusal(t, req.Path, NoSessionVerdict(req), "", "")
	}
}

// A workflow that judges, or that sets no judges, may record any verdict; the cmd package
// reads an unset judges as true, see workflowJudges.
func TestSessionVerdictByJudges(t *testing.T) {
	verdicts := []string{"passed", "changes-requested", "escalate"}
	for _, c := range []struct {
		name    string
		judges  bool
		refused map[string]bool
	}{
		{"judges true", true, map[string]bool{}},
		{"judges false", false, map[string]bool{"passed": true, "changes-requested": true}},
	} {
		for _, v := range verdicts {
			for _, req := range []session.RunAPIRequest{
				{Path: "/verdict", Body: []byte(`{"verdict":"` + v + `"}`)},
				{Path: "/artifacts", Body: verdictPush(t, "verdict", `{"verdict":"`+v+`"}`)},
			} {
				r := SessionVerdict(c.judges, req)
				if (r != nil) != c.refused[v] {
					t.Errorf("%s, %s on %s: refusal %v, refused want %t", c.name, v, req.Path, r, c.refused[v])
				}
			}
		}
	}
}

// A review session may record changes-requested and escalate, and not passed: qory sends
// passed after the round. The refusal has its fix first and the verdict on the next line.
func TestReviewVerdict(t *testing.T) {
	for _, c := range []struct {
		name    string
		path    string
		body    string
		refused string // text the message has, "" for no refusal
	}{
		{"passed is refused", "/verdict", `{"verdict":"passed"}`, `The session sent the verdict "passed".`},
		{"changes-requested is stored", "/verdict", `{"verdict":"changes-requested","points":[{"text":"x"}]}`, ""},
		{"changes-requested with run_again points is stored", "/verdict", `{"verdict":"changes-requested","points":[{"text":"The checks failed.","action":"run_again"}]}`, ""},
		{"escalate is stored", "/verdict", `{"verdict":"escalate"}`, ""},
		{"another case is refused", "/verdict", `{"verdict":"Passed"}`, `"Passed"`},
		{"another value is refused", "/verdict", `{"verdict":"approved"}`, `"approved"`},
		{"a verdict twice is refused", "/verdict", `{"verdict":"escalate","verdict":"passed"}`, "a member twice"},
		{"a verdict twice, passed first", "/verdict", `{"verdict":"passed","verdict":"escalate"}`, "a member twice"},
		{"a name in another case is refused", "/verdict", `{"verdict":"escalate","VERDICT":"passed"}`, "differs only in case"},
		{"no verdict is refused", "/verdict", `{"points":[]}`, "missing or not a string"},
		{"a number is refused", "/verdict", `{"verdict":1}`, "missing or not a string"},
		{"not an object is refused", "/verdict", `[]`, "The body is no verdict"},
		{"not JSON is refused", "/verdict", `nope`, "The body is no verdict"},
		{"another POST is not checked", "/pushed-commits", `nope`, ""},
		{"next-session is not checked", "/next-session", `{"verdict":"passed"}`, ""},
	} {
		wantRefusal(t, c.name, ReviewVerdict(session.RunAPIRequest{Path: c.path, Body: []byte(c.body)}, false), reviewFixText, c.refused)
	}
	r := ReviewVerdict(session.RunAPIRequest{Path: "/verdict", Body: []byte(`{"verdict":"passed"}`)}, false)
	if r == nil || r.Message != reviewFixText+"\n  The session sent the verdict \"passed\"." {
		t.Errorf("the message of passed is %+v", r)
	}
}

// A review session whose head already had the last passed review may record passed too,
// in a POST and in a push of the type verdict; every other value and every body that
// cannot be read in one way is refused as without it, with the same text.
func TestReviewVerdictAllowsPassedOnAHeadThatHadPassed(t *testing.T) {
	for _, c := range []struct {
		name, path string
		body       []byte
		refused    string
	}{
		{"passed is stored", "/verdict", []byte(`{"verdict":"passed"}`), ""},
		{"passed with a track is stored", "/verdict", []byte(`{"verdict":"passed","track":{"id":"small-change","reason":"One file."}}`), ""},
		{"passed pushed is stored", "/artifacts", verdictPush(t, "verdict", `{"verdict":"passed"}`), ""},
		{"changes-requested is stored", "/verdict", []byte(`{"verdict":"changes-requested"}`), ""},
		{"escalate is stored", "/verdict", []byte(`{"verdict":"escalate"}`), ""},
		{"another case is refused", "/verdict", []byte(`{"verdict":"Passed"}`), `"Passed"`},
		{"another value is refused", "/verdict", []byte(`{"verdict":"approved"}`), `"approved"`},
		{"a verdict twice is refused", "/verdict", []byte(`{"verdict":"passed","verdict":"escalate"}`), "a member twice"},
		{"a pushed file that is no verdict is refused", "/artifacts", verdictPush(t, "verdict", `nope`), "The body is no verdict"},
	} {
		req := session.RunAPIRequest{Path: c.path, Body: c.body}
		got := ReviewVerdict(req, true)
		wantRefusal(t, c.name, got, reviewFixText, c.refused)
		if before := ReviewVerdict(req, false); got != nil && (before == nil || got.Message != before.Message) {
			t.Errorf("%s: the refusal is %+v, and without a passed head %+v", c.name, got, before)
		}
	}
}

// A push of the type verdict is a verdict under any name, and a review session may not
// push passed.
func TestReviewVerdictChecksAPushOfTheTypeVerdict(t *testing.T) {
	for _, c := range []struct {
		name    string
		body    []byte
		refused string
	}{
		{"changes-requested pushed", verdictPush(t, "verdict", `{"verdict":"changes-requested"}`), ""},
		{"changes-requested with run_again points pushed", verdictPush(t, "verdict", `{"verdict":"changes-requested","points":[{"text":"The checks failed.","action":"run_again","fix":"Fix the link."}]}`), ""},
		{"escalate pushed", verdictPush(t, "verdict", `{"verdict":"escalate"}`), ""},
		{"passed pushed", verdictPush(t, "verdict", `{"verdict":"passed"}`), `"passed"`},
		{"a file that is no verdict", verdictPush(t, "verdict", `nope`), "The body is no verdict"},
		{"another type is not read as a verdict", verdictPush(t, "spec", `{"verdict":"passed"}`), ""},
		{"a type in another case is not read as a verdict", verdictPush(t, "Verdict", `{"verdict":"passed"}`), ""},
		{"a withdrawal has no file", []byte(`{"type":"verdict","name":"main","withdraw":true}`), ""},
	} {
		wantRefusal(t, c.name, ReviewVerdict(session.RunAPIRequest{Path: "/artifacts", Body: c.body}, false), reviewFixText, c.refused)
	}
	for _, name := range []string{"main", "other", ""} {
		body, err := json.Marshal(map[string]any{"type": "verdict", "name": name, "files": []map[string]any{
			{"filename": "verdict.json", "content_base64": []byte(`{"verdict":"passed"}`)},
		}})
		if err != nil {
			t.Fatal(err)
		}
		wantRefusal(t, "name "+name, ReviewVerdict(session.RunAPIRequest{Path: "/artifacts", Body: body}, false), reviewFixText, `"passed"`)
	}
}

// A body that is read in two ways, a push that cannot be read, and a path in another
// spelling are stopped for a review session as for a session that does not judge.
func TestReviewVerdictStopsWhatASessionThatDoesNotJudgeIsStopped(t *testing.T) {
	file := `[{"filename":"v.json","content_base64":"` + "eyJ2ZXJkaWN0IjoicGFzc2VkIn0=" + `"}]`
	for _, c := range []struct{ path, body, text string }{
		{"/artifacts", `{"type":"verdict","type":"note","files":` + file + `}`, "Send each member of the push once"},
		{"/artifacts", `{"type":"note","type":"verdict","files":` + file + `}`, "Send each member of the push once"},
		{"/artifacts", `nope`, "Send the push as qory artifact push sends it"},
		{"/verdict", `{"verdict":"passed","verdict":"escalate"}`, "a member twice"},
	} {
		req := session.RunAPIRequest{Path: c.path, Body: []byte(c.body)}
		wantRefusal(t, c.path+" "+c.body, ReviewVerdict(req, false), "", c.text)
		if got, want := ReviewVerdict(req, false), SessionVerdict(false, req); c.path == "/artifacts" && (got == nil || want == nil || got.Message != want.Message) {
			t.Errorf("%s: review %+v, session that does not judge %+v", c.path, got, want)
		}
	}
	passed := []byte(`{"verdict":"passed"}`)
	push := verdictPush(t, "verdict", `{"verdict":"passed"}`)
	for _, c := range []struct {
		path string
		body []byte
	}{
		{"/verdict/", passed}, {"//verdict", passed}, {"/verdict?x=1", passed}, {"/%76erdict", passed},
		{"/artifacts/", push}, {"/artifacts?x=1", push}, {"/%61rtifacts", push},
	} {
		req := session.RunAPIRequest{Path: c.path, Body: c.body}
		wantRefusal(t, c.path, ReviewVerdict(req, false), pathFix, "The path of the POST is another spelling of it.")
	}
	for _, path := range []string{"/Verdict", "/verdicts", "/verdict/x", "/%zz"} {
		wantRefusal(t, path, ReviewVerdict(session.RunAPIRequest{Path: path, Body: passed}, false), "", "")
	}
}

// TestNoSessionsVerdictHasFullSuite is a verdict with full_suite, which only qory writes: a
// session that judges, one that does not, a review session and one whose head had passed
// each get the refusal, for a POST of /verdict and for a pushed file of the type verdict,
// also where the session may record the verdict's kind and for a full_suite of null. The
// same verdicts with no full_suite pass, and so does a file of another type.
func TestNoSessionsVerdictHasFullSuite(t *testing.T) {
	const fix = "Remove full_suite from the verdict: qory writes it."
	const suite = `"full_suite":{"state":"passed","minutes":1}`
	modes := []struct {
		name, verdict string
		check         func(session.RunAPIRequest) *session.RunAPIRefusal
	}{
		{"judges", `"verdict":"passed"`, func(r session.RunAPIRequest) *session.RunAPIRefusal { return SessionVerdict(true, r) }},
		{"does not judge", `"verdict":"escalate","points":[{"text":"x","action":"run_again"}]`, func(r session.RunAPIRequest) *session.RunAPIRefusal { return SessionVerdict(false, r) }},
		{"review", `"verdict":"changes-requested"`, func(r session.RunAPIRequest) *session.RunAPIRefusal { return ReviewVerdict(r, false) }},
		{"review of a head that had passed", `"verdict":"passed"`, func(r session.RunAPIRequest) *session.RunAPIRefusal { return ReviewVerdict(r, true) }},
		{"a run that limits no verdict", `"verdict":"changes-requested"`, SuiteMember},
	}
	for _, m := range modes {
		for _, c := range []struct {
			name, doc string
			refused   bool
		}{
			{"no full_suite", `{` + m.verdict + `}`, false},
			{"full_suite", `{` + m.verdict + `,` + suite + `}`, true},
			{"full_suite of null", `{` + m.verdict + `,"full_suite":null}`, true},
		} {
			text := ""
			if c.refused {
				text = "The session sent full_suite."
			}
			wantRefusal(t, m.name+", POST, "+c.name, m.check(session.RunAPIRequest{Path: "/verdict", Body: []byte(c.doc)}), fix, text)
			wantRefusal(t, m.name+", push, "+c.name, m.check(session.RunAPIRequest{Path: "/artifacts", Body: verdictPush(t, "verdict", c.doc)}), fix, text)
			wantRefusal(t, m.name+", push of another type, "+c.name, m.check(session.RunAPIRequest{Path: "/artifacts", Body: verdictPush(t, "spec", c.doc)}), fix, "")
		}
	}
	// A session cannot get full_suite past the check in a POST that two readers read in two
	// ways: each is refused where a session judges and in a run that limits no verdict, as
	// it is for the other sessions.
	file := func(doc string) string {
		return `[{"filename":"v.json","content_base64":"` + base64.StdEncoding.EncodeToString([]byte(doc)) + `"}]`
	}
	plain := `{"verdict":"passed",` + suite + `}`
	for _, c := range []struct {
		name, path, body, text string
	}{
		{"full_suite twice", "/verdict", `{"verdict":"passed",` + suite + `,` + suite + `}`, "a member twice"},
		{"verdict twice", "/verdict", `{"verdict":"passed","verdict":"passed",` + suite + `}`, "a member twice"},
		{"full_suite in another case", "/verdict", `{"verdict":"passed","Full_Suite":{"state":"passed","minutes":1}}`, "differs only in case"},
		{"a byte order mark", "/verdict", "\ufeff" + plain, "The body is no verdict"},
		{"two objects", "/verdict", plain + `{}`, "The body is no verdict"},
		{"an array", "/verdict", `[` + plain + `]`, "The body is no verdict"},
		{"a trailing slash", "/verdict/", plain, "another spelling"},
		{"a doubled slash", "//verdict", plain, "another spelling"},
		{"a push with the type twice", "/artifacts", `{"type":"verdict","type":"verdict","files":` + file(plain) + `}`, "Send each member of the push once"},
		{"a push with the type twice, another type last", "/artifacts", `{"type":"verdict","type":"note","files":` + file(plain) + `}`, "Send each member of the push once"},
		{"a pushed file with a member twice", "/artifacts", `{"type":"verdict","files":` + file(`{"verdict":"passed",`+suite+`,`+suite+`}`) + `}`, "a member twice"},
		{"a pushed file that is no object", "/artifacts", `{"type":"verdict","files":` + file(`[`+plain+`]`) + `}`, "The body is no verdict"},
		{"a push to a trailing slash", "/artifacts/", `{"type":"verdict","files":` + file(plain) + `}`, "another spelling"},
	} {
		req := session.RunAPIRequest{Path: c.path, Body: []byte(c.body)}
		for _, m := range modes {
			wantRefusal(t, m.name+", "+c.name, m.check(req), "", c.text)
		}
	}
	// While no session runs, every verdict has the refusal of that rule.
	r := NoSessionVerdict(session.RunAPIRequest{Path: "/verdict", Body: []byte(`{"verdict":"escalate",` + suite + `}`)})
	wantRefusal(t, "no session", r, noSessionFixText, "The run takes no verdict between its sessions.")
}
