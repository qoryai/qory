package provisioner_test

import (
	"bytes"
	"encoding/json"
	"io/fs"
	"path"
	"slices"
	"strings"
	"testing"

	"github.com/qoryai/integrations/contracts"

	"github.com/qoryai/qory/internal/provisioner"
)

// answerOf is the run/v1 next-session-answer fixture name, with change applied to its
// members first when change is not nil.
func answerOf(t *testing.T, name string, change func(map[string]any)) []byte {
	t.Helper()
	b, err := fs.ReadFile(contracts.RunFS, "fixtures/next-session-answer/"+name)
	if err != nil {
		t.Fatal(err)
	}
	if change == nil {
		return b
	}
	var a map[string]any
	if err := json.Unmarshal(b, &a); err != nil {
		t.Fatal(err)
	}
	change(a)
	if b, err = json.Marshal(a); err != nil {
		t.Fatal(err)
	}
	return b
}

// TestEveryNextSessionAnswerFixtureIsRead reads each of the contract's next-session
// answer fixtures: each passes, a session with its workflow and inputs, an end with
// nothing else.
func TestEveryNextSessionAnswerFixtureIsRead(t *testing.T) {
	names, err := fs.Glob(contracts.RunFS, "fixtures/next-session-answer/*.json")
	if err != nil || len(names) == 0 {
		t.Fatalf("no fixtures: %v", err)
	}
	for _, name := range names {
		a, err := provisioner.ReadNextSessionAnswer(answerOf(t, path.Base(name), nil))
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		switch a.Next {
		case contracts.NextSessionKindEnd:
			if a.Workflow != "" || a.Inputs != nil {
				t.Errorf("%s: an end has a session's members: %+v", name, a)
			}
		case contracts.NextSessionKindSession:
			if a.Workflow == "" || len(a.Inputs) == 0 || a.Session < 1 {
				t.Errorf("%s: a session lacks members: %+v", name, a)
			}
		default:
			t.Errorf("%s: next is %q", name, a.Next)
		}
	}
}

// TestANextSessionAnswerOutsideTheSchemaIsRefused is an answer whose must_understand lists
// a member that qory does not read, one with no workflow, one with both shapes, one that
// is not JSON, and one whose model choice lists an effort its model does not have: each
// is refused, and no error contains a value of the answer.
func TestANextSessionAnswerOutsideTheSchemaIsRefused(t *testing.T) {
	for name, body := range map[string][]byte{
		"must_understand of an unknown member": answerOf(t, "session.json", func(a map[string]any) {
			a["branch"], a["must_understand"] = "main", []string{"/branch"}
		}),
		"no workflow": answerOf(t, "session.json", func(a map[string]any) { delete(a, "workflow") }),
		"both shapes": answerOf(t, "end.json", func(a map[string]any) { a["workflow"] = "hello" }),
		"not JSON":    []byte(`{"next":`),
		"effort not listed": answerOf(t, "session.json", func(a map[string]any) {
			a["model_choice"].(map[string]any)["effort"] = "max"
		}),
	} {
		_, err := provisioner.ReadNextSessionAnswer(body)
		if err == nil {
			t.Errorf("%s: read, want a refusal", name)
			continue
		}
		for _, v := range []string{"write-acceptance-checks", "example-large", "example-provider-1", "main", "hello"} {
			if strings.Contains(err.Error(), v) {
				t.Errorf("%s: the error %q contains %q", name, err, v)
			}
		}
	}
}

// TestANextSessionAnswerMemberThatIsNotDefinedIsNotRead is an answer with a member that
// the schema does not define, and one with a second workflow written in capitals after
// the defined one: each is read, with the defined workflow.
func TestANextSessionAnswerMemberThatIsNotDefinedIsNotRead(t *testing.T) {
	want, err := provisioner.ReadNextSessionAnswer(answerOf(t, "session.json", nil))
	if err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string][]byte{
		"unknown member": answerOf(t, "session.json", func(a map[string]any) { a["branch"] = "main" }),
		"WORKFLOW":       append(bytes.TrimSuffix(bytes.TrimSpace(answerOf(t, "session.json", nil)), []byte("}")), []byte(`,"WORKFLOW":"other"}`)...),
	} {
		a, err := provisioner.ReadNextSessionAnswer(body)
		if err != nil || a.Workflow != want.Workflow {
			t.Errorf("%s: %q, %v, want %q", name, a.Workflow, err, want.Workflow)
		}
	}
}

// TestTheNextSessionBodyPassesItsSchema is the body of the request after a session that
// succeeded with no reason, after one cancelled at its time limit, and before the first
// session: each passes the schema, reason null for none, and state and reason null before
// the first session. The bodies with no facts about the draft are the bytes that qory
// sent before the draft facts existed. A state for session 0, no state for session 1, and
// a reason for session 0 are refused.
func TestTheNextSessionBodyPassesItsSchema(t *testing.T) {
	for _, c := range []struct {
		session       int
		state, reason string
		want          string
	}{
		{1, "succeeded", "", `{"session":1,"state":"succeeded","reason":null}`},
		{2, "cancelled", "timeout", `{"session":2,"state":"cancelled","reason":"timeout"}`},
		{0, "", "", `{"session":0,"state":null,"reason":null}`},
	} {
		body, err := provisioner.NextSessionBody(c.session, c.state, c.reason, provisioner.DraftFacts{})
		if err != nil || string(body) != c.want {
			t.Errorf("NextSessionBody(%d, %q, %q) = %s, %v, want %s", c.session, c.state, c.reason, body, err, c.want)
		}
	}
	for _, c := range []struct {
		session       int
		state, reason string
	}{{0, "succeeded", ""}, {1, "", ""}, {0, "", "timeout"}} {
		if body, err := provisioner.NextSessionBody(c.session, c.state, c.reason, provisioner.DraftFacts{}); err == nil {
			t.Errorf("NextSessionBody(%d, %q, %q) = %s, want a refusal", c.session, c.state, c.reason, body)
		}
	}
}

// TestEachDraftFactSentIsListedInMustUnderstand is the request with each fact about the
// draft set or not: a fact that is "" is left out, each fact sent is listed in
// must_understand, in the order of the members, and each body passes the schema.
func TestEachDraftFactSentIsListedInMustUnderstand(t *testing.T) {
	const draft, base = "0123456789abcdef0123456789abcdef01234567", "89abcdef0123456789abcdef0123456789abcdef"
	for _, c := range []struct {
		session int
		state   string
		d       provisioner.DraftFacts
		want    string
	}{
		{1, "succeeded", provisioner.DraftFacts{DraftVersion: draft},
			`{"session":1,"state":"succeeded","reason":null,"draft_version":"` + draft + `","must_understand":["/draft_version"]}`},
		{1, "succeeded", provisioner.DraftFacts{Base: contracts.NextSessionBaseCurrent},
			`{"session":1,"state":"succeeded","reason":null,"base":"current","must_understand":["/base"]}`},
		{1, "succeeded", provisioner.DraftFacts{BaseVersion: base},
			`{"session":1,"state":"succeeded","reason":null,"base_version":"` + base + `","must_understand":["/base_version"]}`},
		{2, "failed", provisioner.DraftFacts{DraftVersion: draft, Base: contracts.NextSessionBaseConflicted, BaseVersion: base},
			`{"session":2,"state":"failed","reason":null,"draft_version":"` + draft + `","base":"conflicted","base_version":"` + base + `","must_understand":["/draft_version","/base","/base_version"]}`},
		{0, "", provisioner.DraftFacts{Base: contracts.NextSessionBaseMerged, BaseVersion: base},
			`{"session":0,"state":null,"reason":null,"base":"merged","base_version":"` + base + `","must_understand":["/base","/base_version"]}`},
		{1, "succeeded", provisioner.DraftFacts{DraftVersion: draft, ChangeRequests: []contracts.NextSessionChangeRequest{{Name: "r-1001-35-0a1b2c3d", DraftVersion: draft, Base: contracts.NextSessionBaseConflicted, BaseVersion: base}}},
			`{"session":1,"state":"succeeded","reason":null,"draft_version":"` + draft + `","change_requests":[{"name":"r-1001-35-0a1b2c3d","draft_version":"` + draft + `","base":"conflicted","base_version":"` + base + `"}],"must_understand":["/draft_version","/change_requests"]}`},
		{0, "", provisioner.DraftFacts{ChangeRequests: []contracts.NextSessionChangeRequest{{Name: "r-35", Base: contracts.NextSessionBaseMerged, BaseVersion: base}}},
			`{"session":0,"state":null,"reason":null,"change_requests":[{"name":"r-35","base":"merged","base_version":"` + base + `"}],"must_understand":["/change_requests"]}`},
	} {
		body, err := provisioner.NextSessionBody(c.session, c.state, "", c.d)
		if err != nil || string(body) != c.want {
			t.Errorf("NextSessionBody(%d, %+v) = %s, %v, want %s", c.session, c.d, body, err, c.want)
		}
	}
}

// TestTheRequestBeforeTheFirstSessionHasNoDraftVersion is session 0 with a draft
// version, alone and beside a merge of the base: each is refused with no value of the
// request in the error. Session 0 with a merge of the base alone passes.
func TestTheRequestBeforeTheFirstSessionHasNoDraftVersion(t *testing.T) {
	const base = "89abcdef0123456789abcdef0123456789abcdef"
	for _, d := range []provisioner.DraftFacts{
		{DraftVersion: "abc"},
		{DraftVersion: "abc", Base: contracts.NextSessionBaseMerged, BaseVersion: base},
		{ChangeRequests: []contracts.NextSessionChangeRequest{{Name: "r-35", DraftVersion: "abc"}}},
	} {
		body, err := provisioner.NextSessionBody(0, "", "", d)
		if err == nil {
			t.Errorf("%+v: %s passed, want a refusal", d, body)
			continue
		}
		if strings.Contains(err.Error(), "abc") || strings.Contains(err.Error(), base) {
			t.Errorf("%+v: the error %q contains a value of the request", d, err)
		}
	}
	if _, err := provisioner.NextSessionBody(0, "", "", provisioner.DraftFacts{Base: contracts.NextSessionBaseMerged, BaseVersion: base}); err != nil {
		t.Errorf("session 0 with a merge of the base: %v", err)
	}
}

// TestTheBaseOfTheNextSessionRequestIsOneOfThree is the request with each value of base
// that the contract defines, each passing, and with other values and a draft version
// outside the contract's limits, each refused with no value of the request in the error.
func TestTheBaseOfTheNextSessionRequestIsOneOfThree(t *testing.T) {
	for _, b := range []string{contracts.NextSessionBaseCurrent, contracts.NextSessionBaseMerged, contracts.NextSessionBaseConflicted} {
		if _, err := provisioner.NextSessionBody(1, "succeeded", "", provisioner.DraftFacts{Base: b}); err != nil {
			t.Errorf("base %q: %v", b, err)
		}
	}
	for name, d := range map[string]provisioner.DraftFacts{
		"base rebased":                    {Base: "rebased"},
		"base Merged":                     {Base: "Merged"},
		"draft version of 257 characters": {DraftVersion: "rebased" + strings.Repeat("a", 250)},
		"draft version with a line feed":  {DraftVersion: "rebased\n"},
		"base version with a line feed":   {BaseVersion: "rebased\n"},
	} {
		body, err := provisioner.NextSessionBody(1, "succeeded", "", d)
		if err == nil {
			t.Errorf("%s: %s passed, want a refusal", name, body)
			continue
		}
		if strings.Contains(err.Error(), "rebased") || strings.Contains(err.Error(), "Merged") {
			t.Errorf("%s: the error %q contains a value of the request", name, err)
		}
	}
}

// TestEveryNextSessionRequestFixtureIsWrittenAsIs writes each of the contract's
// next-session request fixtures with no must_understand through NextSessionBody, from its
// members: the body is the fixture, compacted, so qory writes the members as the contract
// does.
func TestEveryNextSessionRequestFixtureIsWrittenAsIs(t *testing.T) {
	names, err := fs.Glob(contracts.RunFS, "fixtures/next-session-request/*.json")
	if err != nil || len(names) == 0 {
		t.Fatalf("no fixtures: %v", err)
	}
	written := 0
	for _, name := range names {
		b, err := fs.ReadFile(contracts.RunFS, name)
		if err != nil {
			t.Fatal(err)
		}
		var r contracts.NextSessionRequest
		if err := json.Unmarshal(b, &r); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if len(r.MustUnderstand) > 0 || r.DraftVersion != "" || r.Base != "" || r.BaseVersion != "" {
			continue
		}
		var state, reason string
		if r.State != nil {
			state = *r.State
		}
		if r.Reason != nil {
			reason = *r.Reason
		}
		body, err := provisioner.NextSessionBody(r.Session, state, reason, provisioner.DraftFacts{})
		var want bytes.Buffer
		if cerr := json.Compact(&want, b); cerr != nil {
			t.Fatal(cerr)
		}
		if err != nil || string(body) != want.String() {
			t.Errorf("%s: %s, %v, want %s", name, body, err, want.String())
		}
		written++
	}
	if written == 0 {
		t.Error("no fixture without draft facts")
	}
}

// TestALaterSessionsSettingsComeFromItsModelChoice is SettingsOf: a choice with a model,
// an effort and tiers gives their flags and its runtime; a choice with only a runtime
// gives that runtime and no flag; no choice gives the runtime of the run settings and no
// flag, so session 1's model and tiers do not carry over.
func TestALaterSessionsSettingsComeFromItsModelChoice(t *testing.T) {
	rs := &contracts.RunSettings{Runtime: "claude", Model: "example-large", Tiers: &contracts.Tiers{Light: &contracts.Tier{Model: "example-small"}}}
	runtime, flags := provisioner.SettingsOf(&contracts.ModelChoice{Runtime: "codex", Model: "example-medium", Effort: "high", Tiers: &contracts.Tiers{Thinking: &contracts.Tier{Model: "example-medium", Effort: "high"}}}, rs)
	want := []provisioner.Setting{{"model", "example-medium"}, {"effort", "high"}, {"tier", "thinking=example-medium"}, {"tier-effort", "thinking=high"}}
	if runtime != "codex" || !slices.Equal(flags, want) {
		t.Errorf("a full choice: %s %v, want codex %v", runtime, flags, want)
	}
	if runtime, flags = provisioner.SettingsOf(&contracts.ModelChoice{Runtime: "codex"}, rs); runtime != "codex" || flags != nil {
		t.Errorf("a runtime alone: %s %v, want codex and no flag", runtime, flags)
	}
	if runtime, flags = provisioner.SettingsOf(&contracts.ModelChoice{Model: "example-medium"}, rs); runtime != "claude" || len(flags) != 1 {
		t.Errorf("a choice with no runtime: %s %v, want claude and one flag", runtime, flags)
	}
	if runtime, flags = provisioner.SettingsOf(nil, rs); runtime != "claude" || flags != nil {
		t.Errorf("no choice: %s %v, want claude and no flag", runtime, flags)
	}
}
