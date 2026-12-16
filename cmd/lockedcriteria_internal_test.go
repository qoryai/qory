package cmd

import (
	"context"
	"encoding/base64"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/qoryai/forager/session"

	"github.com/qoryai/qory/internal/pushcheck"
	"github.com/qoryai/qory/internal/stepmanifest"
)

// writePassRecord writes result.json of the step id of pass in results, with exit.
func writePassRecord(t *testing.T, results, pass, id string, exit int) {
	t.Helper()
	dir := filepath.Join(results, pass, id)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	record := fmt.Sprintf(`{"id":%q,"pass":%q,"state":"ran","stop":null,"exit":%d,"signal":null,"timed_out":false,"oom_killed":false,"install":[]}`, id, pass, exit)
	if err := os.WriteFile(filepath.Join(dir, "result.json"), []byte(record), 0o644); err != nil {
		t.Fatal(err)
	}
}

// putBackRun is the step results of a run whose locked checks all pass on the commit: ac-1
// with two checks that pass in the put-back copy too, ac-2 with a check that fails there,
// ac-3 with a check that has no result there, and a step whose id names no criterion.
func putBackRun(t *testing.T) (string, *stepmanifest.Manifest) {
	t.Helper()
	results := t.TempDir()
	m := &stepmanifest.Manifest{PutBack: &stepmanifest.PutBack{Steps: []string{"ac-1-1", "ac-1-2", "ac-2-1", "ac-3-1", "lint"}}}
	for _, id := range []string{"ac-1-1", "ac-1-2", "ac-2-1", "ac-3-1", "lint"} {
		m.Steps = append(m.Steps, stepmanifest.Step{ID: id})
		writePassRecord(t, results, passFirst, id, 0)
	}
	writePassRecord(t, results, passSecond, "ac-1-1", 0)
	writePassRecord(t, results, passSecond, "ac-1-2", 0)
	writePassRecord(t, results, passSecond, "ac-2-1", 1)
	writePassRecord(t, results, passSecond, "lint", 1)
	return results, m
}

// TestNotMetCriteriaJudgesBothPasses: a criterion whose check passes on the commit and fails
// in the put-back copy, or has no result there, is not met; one whose checks pass in both is
// not in the judgement, and neither is a step whose id names no criterion. A check that
// fails on the commit makes its criterion not met with the first pass's point.
func TestNotMetCriteriaJudgesBothPasses(t *testing.T) {
	results, m := putBackRun(t)
	want := map[string]string{
		"ac-2": "Locked check ac-2-1 failed with exit status 1 in the put-back copy.",
		"ac-3": "Locked check ac-3-1 has no result in the put-back copy.",
	}
	if got := notMetCriteria(results, m); !maps.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
	writePassRecord(t, results, passFirst, "ac-1-2", 2)
	want["ac-1"] = "Locked check ac-1-2 failed with exit status 2."
	if got := notMetCriteria(results, m); !maps.Equal(got, want) {
		t.Errorf("after a failure on the commit, got %q, want %q", got, want)
	}
	m.PutBack = nil
	if got := notMetCriteria(results, m); !maps.Equal(got, map[string]string{"ac-1": want["ac-1"]}) {
		t.Errorf("with no put-back pass, got %q", got)
	}
}

// TestTheRunRefusesAVerificationAboveTheSteps: once qory keeps its judgement, a session's
// POST and the push step both refuse a verification that has ac-2 as met, and store one
// that has it as not_met.
func TestTheRunRefusesAVerificationAboveTheSteps(t *testing.T) {
	results, m := putBackRun(t)
	p := &runPushChecks{}
	p.setNotMet(notMetCriteria(results, m))
	file := func(state string) string {
		return `{"target_version":"c0ffee","criteria_version":1,"matrix":[{"criterion":"ac-2","state":"` + state +
			`","evidence":"e"}],"not_verified":[],"failed_scenarios":[],"model_families":["x"]}`
	}
	const cause = "Locked check ac-2-1 failed with exit status 1 in the put-back copy."
	for state, refused := range map[string]bool{"met": true, "not_met": false} {
		body := `{"type":"verification","name":"main","files":[{"filename":"verification.json","content_base64":"` +
			base64.StdEncoding.EncodeToString([]byte(file(state))) + `"}]}`
		r, err := p.runAPICheck(context.Background(), session.RunAPIRequest{Path: "/artifacts", Body: []byte(body)})
		if err != nil || (r != nil) != refused || refused && !strings.HasSuffix(r.Message, cause) {
			t.Errorf("%s: the POST got %+v, %v", state, r, err)
		}
		f, err := p.check(context.Background(), "verification", []pushcheck.File{{Name: "verification.json", Content: []byte(file(state))}})
		if err != nil || (f != nil) != refused || refused && !strings.HasSuffix(f.Step, cause) {
			t.Errorf("%s: the push step got %+v, %v", state, f, err)
		}
	}
}
