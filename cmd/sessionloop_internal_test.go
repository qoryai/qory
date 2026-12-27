package cmd

import (
	"encoding/json"
	"errors"
	"io/fs"
	"slices"
	"strings"
	"testing"

	"github.com/qoryai/integrations/contracts"

	"github.com/qoryai/qory/internal/forge"
	"github.com/qoryai/qory/internal/preparation"
	"github.com/qoryai/qory/internal/provisioner"
)

// nextAnswerFixture is the next-session answer of the fixture name of contracts/run/v1.
func nextAnswerFixture(t *testing.T, name string) contracts.NextSessionAnswer {
	t.Helper()
	b, err := fs.ReadFile(contracts.RunFS, "fixtures/next-session-answer/"+name)
	if err != nil {
		t.Fatal(err)
	}
	a, err := provisioner.ReadNextSessionAnswer(b)
	if err != nil {
		t.Fatal(err)
	}
	return a
}

// sharedCodeRun is the codeRun of documents that set shared_run, with a harness document
// that defines a stack of the module tools and the workflows example and
// write-acceptance-checks, on claude with the model example-small.
func sharedCodeRun(t *testing.T) *codeRun {
	t.Helper()
	h := &contracts.HarnessDocument{Harness: contracts.HarnessSection{
		Modules: []contracts.HarnessModule{{Name: "tools", Source: contracts.HarnessSource{Git: "https://code.example.com/team/tools.git", Ref: "main"}}},
		Workflows: map[string]contracts.HarnessWorkflow{
			"example":                 {Access: "write"},
			"write-acceptance-checks": {Access: "write", Plan: "build-plan", Tier: "thinking"},
		},
	}}
	r, err := codeRunOf(contracts.Documents{Inputs: json.RawMessage(`{"version":1}`), Harness: h, Workflow: "example", SharedRun: true, TimeLimitMinutes: 120, RunSettings: &contracts.RunSettings{Runtime: "claude", Model: "example-small"}})
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// TestTheRunsForgesApplyToEveryLaterSession is a run whose documents add
// forge.example.com with case_fold: session 1 and a later session on another runtime
// compare its paths in any case. A run whose documents add no forge compares them in
// exact case.
func TestTheRunsForgesApplyToEveryLaterSession(t *testing.T) {
	t.Cleanup(forge.Use(nil))
	same := func() bool { return preparation.SameRepository("forge.example.com", "Acme/Shop", "acme/shop") }
	forges := map[string]contracts.Forge{"forge.example.com": {
		Kind: "github", Name: "Example Forge", CaseFold: true, PathRule: "^[^/]+/[^/]+$", DownloadURL: "https://{host}/{path}/{file}",
	}}
	r, err := codeRunOf(contracts.Documents{Inputs: json.RawMessage(`{"version":1}`), Workflow: "example", SharedRun: true, RunSettings: &contracts.RunSettings{Runtime: "claude", Forges: forges}})
	if err != nil {
		t.Fatal(err)
	}
	if !same() {
		t.Error("session 1 compares the paths of forge.example.com in exact case")
	}
	if err := r.next(nextAnswerFixture(t, "session-runtime-with-model.json")); err != nil {
		t.Fatal(err)
	}
	if r.runtime != "codex" || !same() {
		t.Errorf("session 2 on %s compares the paths of forge.example.com in exact case", r.runtime)
	}
	if _, err := codeRunOf(contracts.Documents{Inputs: json.RawMessage(`{"version":1}`), Workflow: "example", RunSettings: &contracts.RunSettings{Runtime: "claude"}}); err != nil {
		t.Fatal(err)
	}
	if same() {
		t.Error("a run with no forges compares the paths of forge.example.com in any case")
	}
}

// TestAForgeOfAKindQoryDoesNotHandleStopsTheRun is documents that add forge.example.com
// as a pagure forge, a kind that no entry of the forge file has: the run stops with the
// host and the kind, and sets no forge.
func TestAForgeOfAKindQoryDoesNotHandleStopsTheRun(t *testing.T) {
	t.Cleanup(forge.Use(nil))
	forges := map[string]contracts.Forge{"forge.example.com": {
		Kind: "pagure", Name: "Example Forge", CaseFold: true, PathRule: "^[^/]+$", DownloadURL: "https://{host}/{path}/{file}",
	}}
	_, err := codeRunOf(contracts.Documents{Inputs: json.RawMessage(`{"version":1}`), Workflow: "example", RunSettings: &contracts.RunSettings{Runtime: "claude", Forges: forges}})
	want := "Qory Apiary lists forge.example.com as a pagure forge, which this qory does not handle; the code is used.\n  Update qory."
	if err == nil || err.Error() != want {
		t.Errorf("%v\nwant %s", err, want)
	}
	if _, ok := forge.Lookup("forge.example.com"); ok {
		t.Error("forge.example.com is set")
	}
}

// TestALaterSessionTakesItsAnswersRuntimeWorkflowAndKey is a run of claude whose
// next-session answer starts write-acceptance-checks on codex with the model
// example-large, its tiers, the key example-provider-1, 60 minutes and no full suite: the
// run's runtime, compose flags, harness, workflow, inputs, key, limit and suite are the
// answer's, and the harness's target is codex, with each workflow's plan and tier. The
// compose flags of an answer with no model choice keep the documents' runtime and set no
// model.
func TestALaterSessionTakesItsAnswersRuntimeWorkflowAndKey(t *testing.T) {
	r := sharedCodeRun(t)
	if !r.shared || r.modelCredential != "" {
		t.Fatalf("session 1: shared %v, key %q", r.shared, r.modelCredential)
	}
	if err := r.next(nextAnswerFixture(t, "session-runtime-with-model.json")); err != nil {
		t.Fatal(err)
	}
	if r.runtime != "codex" || r.workflow != "write-acceptance-checks" || r.modelCredential != "example-provider-1" || r.minutes != 60 || r.fullSuite {
		t.Errorf("session 2: runtime %q, workflow %q, key %q, %d minutes, full suite %v", r.runtime, r.workflow, r.modelCredential, r.minutes, r.fullSuite)
	}
	var inputs struct{ Run struct{ Attempt int } }
	if err := json.Unmarshal(r.inputs, &inputs); err != nil || inputs.Run.Attempt != 1 {
		t.Errorf("session 2's inputs are %s", r.inputs)
	}
	var doc struct {
		Harness struct {
			Target    struct{ Runtime string }             `json:"target"`
			Workflows map[string]contracts.HarnessWorkflow `json:"workflows"`
		} `json:"harness"`
	}
	if err := json.Unmarshal(r.harness, &doc); err != nil {
		t.Fatal(err)
	}
	if w := doc.Harness.Workflows["write-acceptance-checks"]; doc.Harness.Target.Runtime != "codex" || w.Plan != "build-plan" || w.Tier != "thinking" {
		t.Errorf("session 2's harness.yaml has:\n%s", r.harness)
	}
	var o composeOptions
	o.tiers, o.effort = []string{"old=example-old"}, "low"
	r.applyTo(&o)
	if o.model != "example-large" || o.effort != "high" || !slices.Equal(o.tiers, []string{"light=example-small", "thinking=example-large"}) || !slices.Equal(o.tierEfforts, []string{"thinking=high"}) {
		t.Errorf("session 2's compose flags: model %q, effort %q, tiers %q, tier efforts %q", o.model, o.effort, o.tiers, o.tierEfforts)
	}

	if err := r.next(nextAnswerFixture(t, "session-without-provider.json")); err != nil {
		t.Fatal(err)
	}
	if r.runtime != "claude" || r.modelCredential != "" || !r.fullSuite || r.minutes != 15 {
		t.Errorf("session 3: runtime %q, key %q, full suite %v, %d minutes", r.runtime, r.modelCredential, r.fullSuite, r.minutes)
	}
	r.applyTo(&o)
	if o.model != "" || o.effort != "" || o.tiers != nil || o.tierEfforts != nil {
		t.Errorf("session 3's compose flags: model %q, effort %q, tiers %q, tier efforts %q", o.model, o.effort, o.tiers, o.tierEfforts)
	}
}

// TestALaterSessionKeepsAHarnessThatExtendsAStack is a run of claude whose harness
// document extends a stack, and whose next-session answer starts a session on codex: the
// harness.yaml of session 2 is the document as it came, with no target.runtime, as
// session 1 has it.
func TestALaterSessionKeepsAHarnessThatExtendsAStack(t *testing.T) {
	h := &contracts.HarnessDocument{Harness: contracts.HarnessSection{
		Extends: &contracts.HarnessBase{Git: "https://code.example.com/team/stacks", Ref: "release-7", Path: "stacks/core"},
		Modules: []contracts.HarnessModule{{Name: "tools", Source: contracts.HarnessSource{Git: "https://code.example.com/team/tools.git", Ref: "main"}}},
	}}
	r, err := codeRunOf(contracts.Documents{Inputs: json.RawMessage(`{"version":1}`), Harness: h, Workflow: "example", SharedRun: true, RunSettings: &contracts.RunSettings{Runtime: "claude"}})
	if err != nil {
		t.Fatal(err)
	}
	want, err := json.MarshalIndent(h, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	want = append(want, '\n')
	if string(r.harness) != string(want) {
		t.Fatalf("session 1's harness.yaml has:\n%s\nwant:\n%s", r.harness, want)
	}
	if err := r.next(nextAnswerFixture(t, "session-runtime-with-model.json")); err != nil {
		t.Fatal(err)
	}
	if r.runtime != "codex" || string(r.harness) != string(want) {
		t.Errorf("session 2 on %q has the harness.yaml:\n%s\nwant:\n%s", r.runtime, r.harness, want)
	}
}

// TestALaterSessionOnARuntimeQoryDoesNotRunStops is a next-session answer of the runtime
// example-runtime: the run's session stays as it was and the error contains the runtime.
func TestALaterSessionOnARuntimeQoryDoesNotRunStops(t *testing.T) {
	r := sharedCodeRun(t)
	a := nextAnswerFixture(t, "session-runtime-only.json")
	a.ModelChoice.Runtime = "example-runtime"
	err := r.next(a)
	if err == nil || !strings.Contains(err.Error(), "example-runtime") {
		t.Fatalf("next: %v", err)
	}
	if r.runtime != "claude" || r.workflow != "example" {
		t.Errorf("after the error the run has %q and %q", r.runtime, r.workflow)
	}
}

// TestALaterSessionForAnotherWorkItemStops is a run of the work item wi_one whose
// next-session answer has inputs for wi_two, for no work item, and for a member WORK_ITEM in
// another letter case: each stops the session with a line and no end code, as Qory Apiary
// answered the request, and the run's session stays as it was. Inputs for wi_one start the session. A run whose subject is
// not a work item takes any inputs.
func TestALaterSessionForAnotherWorkItemStops(t *testing.T) {
	documents := func(kind string) contracts.Documents {
		return contracts.Documents{
			Inputs: json.RawMessage(`{"version":1}`), Workflow: "example", SharedRun: true,
			Subject:     &contracts.Subject{Kind: kind, ID: "wi_one"},
			RunSettings: &contracts.RunSettings{Runtime: "claude"},
		}
	}
	answer := func(inputs string) contracts.NextSessionAnswer {
		a := nextAnswerFixture(t, "session-runtime-only.json")
		a.Inputs = json.RawMessage(inputs)
		return a
	}
	for name, c := range map[string]struct{ inputs, shown string }{
		"another work item": {`{"version":1,"work_item":{"id":"wi_two"}}`, "has the work item wi_two in inputs.work_item.id"},
		"no work item":      {`{"version":1}`, "has no work item in inputs.work_item.id"},
		"another case":      {`{"version":1,"WORK_ITEM":{"id":"wi_one"}}`, "has no work item in inputs.work_item.id"},
	} {
		t.Run(name, func(t *testing.T) {
			r, err := codeRunOf(documents(provisioner.SubjectWorkItem))
			if err != nil {
				t.Fatal(err)
			}
			err = r.next(answer(c.inputs))
			var coded interface{ EndCode() contracts.EndCode }
			if err == nil || errors.As(err, &coded) {
				t.Fatalf("next: %T %v, want an error with no end code", err, err)
			}
			want := "Report this run to your Qory Apiary admin: its next step belongs to a different work item.\n" +
				"  The answer to the next-session request " + c.shown + ", and the run is for the work item wi_one; the code is used"
			if err.Error() != want {
				t.Errorf("the line is %q, want %q", err, want)
			}
			if line, _, _ := strings.Cut("qory run: "+err.Error(), "\n"); len(line) > 100 {
				t.Errorf("line 1 has %d characters, want at most 100: %s", len(line), line)
			}
			if r.workflow != "example" || string(r.inputs) != `{"version":1}` {
				t.Errorf("after the error the run has the workflow %q and the inputs %s", r.workflow, r.inputs)
			}
		})
	}
	r, err := codeRunOf(documents(provisioner.SubjectWorkItem))
	if err != nil {
		t.Fatal(err)
	}
	if err := r.next(answer(`{"version":2,"work_item":{"id":"wi_one"}}`)); err != nil || string(r.inputs) != `{"version":2,"work_item":{"id":"wi_one"}}` {
		t.Errorf("the run's work item: %v, inputs %s", err, r.inputs)
	}
	other, err := codeRunOf(documents("ticket"))
	if err != nil {
		t.Fatal(err)
	}
	if err := other.next(answer(`{"version":1,"work_item":{"id":"wi_two"}}`)); err != nil {
		t.Errorf("a run whose subject is a ticket: %v", err)
	}
}

// TestAPushBetweenSessionsNeedsProofThatTheAgentStopped is the proof before a push of a
// run of several sessions: a walled run with no container left passes; a run with no
// wall and a run with a container kept get the line that starts with their fix.
func TestAPushBetweenSessionsNeedsProofThatTheAgentStopped(t *testing.T) {
	if err := agentStopProof(true, false, "qory pushed nothing"); err != nil {
		t.Errorf("walled, nothing kept: %v", err)
	}
	for _, c := range []struct {
		walled, kept bool
		want         string
	}{
		{false, false, "Run the stage behind a wall.\n  Without one, "},
		{false, true, "Run the stage behind a wall.\n  Without one, "},
		{true, true, "A container of the session may still run and write the working folder.\n  Because of that container, "},
	} {
		err := agentStopProof(c.walled, c.kept, "qory pushed nothing")
		var line *runLineError
		if !errors.As(err, &line) || !strings.HasPrefix(err.Error(), c.want) || !strings.HasSuffix(err.Error(), "qory pushed nothing"+codeUsed) {
			t.Errorf("walled %v, kept %v: %v, want a line that starts %q", c.walled, c.kept, err, c.want)
		}
	}
}
