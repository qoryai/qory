package cmd

import (
	"maps"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/qoryai/integrations/contracts"

	"github.com/qoryai/qory/internal/stepmanifest"
)

// TestFailedOnTheChange: a failed check of a criterion in either pass, a step that the app
// stopped and a failed scenario count. A fault of the step film does not. Nothing counts when
// a step has no result, was stopped for another cause or had a failed install.
// failed_scenarios counts in the result file of a harness step alone.
func TestFailedOnTheChange(t *testing.T) {
	const failedApp = `{"pass":"first","result":"failed","cause":"Fix the app."}`
	const endedApp = `{"pass":"first","result":"started","ended":{"cause":"Fix the app: it exited with 3 during the checks."}}`
	const demo = `{"failed_scenarios":[{"scenario":"scenario-2","title":"Pay","cause":"No button."}]}`
	record := func(id, pass, rest string) string {
		return `{"id":"` + id + `","pass":"` + pass + `",` + rest + `}`
	}
	const install = `"state":"ran","install":[{"exit":1,"signal":null,"timed_out":false}]`
	for name, c := range map[string]struct {
		files     map[string]string
		failed    bool
		scenarios int
	}{
		"every step passed":                 {nil, false, 0},
		"an exit status":                    {map[string]string{"first/ac-1-1/result.json": record("ac-1-1", "first", `"state":"ran","exit":1`)}, true, 0},
		"the time limit":                    {map[string]string{"first/ac-1-1/result.json": record("ac-1-1", "first", `"state":"ran","timed_out":true`)}, true, 0},
		"the put-back copy":                 {map[string]string{"second/ac-1-1/result.json": record("ac-1-1", "second", `"state":"ran","exit":1`)}, true, 0},
		"film exits 3":                      {map[string]string{"first/film/result.json": record("film", "first", `"state":"ran","exit":3`)}, false, 0},
		"film out of memory":                {map[string]string{"first/film/result.json": record("film", "first", `"state":"ran","exit":0,"oom_killed":true`)}, false, 0},
		"film at its time limit":            {map[string]string{"first/film/result.json": record("film", "first", `"state":"ran","timed_out":true`)}, false, 0},
		"a scenario beside a fault of film": {map[string]string{"first/film/result": demo, "first/film/result.json": record("film", "first", `"state":"ran","exit":0,"oom_killed":true`)}, true, 1},
		"the app stopped film":              {map[string]string{"first/start.json": endedApp, "first/film/result.json": record("film", "first", `"state":"stopped","stop":"Fix the app: it exited with 3 during the checks."`)}, true, 0},
		"the app ended and film exits 0":    {map[string]string{"first/start.json": endedApp}, true, 0},
		"the app did not start":             {map[string]string{"first/start.json": failedApp, "first/ac-1-1/result.json": record("ac-1-1", "first", `"state":"stopped","stop":"Fix the app."`)}, true, 0},
		"a scenario":                        {map[string]string{"first/film/result": demo}, true, 1},
		"a scenario in another step":        {map[string]string{"first/ac-1-1/result": demo}, false, 0},
		"a scenario with another id":        {map[string]string{"first/film/result": `{"failed_scenarios":[{"scenario":"pay","cause":"No button."}]}`}, false, 0},
		"a result file of no JSON":          {map[string]string{"first/film/result": "ok"}, false, 0},
		"stopped for another cause":         {map[string]string{"first/film/result": demo, "first/ac-1-1/result.json": record("ac-1-1", "first", `"state":"stopped","stop":"Free disk space."`)}, false, 0},
		"a failed install":                  {map[string]string{"first/film/result": demo, "first/ac-1-1/result.json": record("ac-1-1", "first", install)}, false, 0},
		"no result":                         {map[string]string{"first/film/result": demo, "first/ac-1-1/result.json": ""}, false, 0},
		"no result in the put-back copy":    {map[string]string{"first/ac-1-1/result.json": record("ac-1-1", "first", `"state":"ran","exit":1`), "second/ac-1-1/result.json": ""}, false, 0},
	} {
		t.Run(name, func(t *testing.T) {
			results := t.TempDir()
			m := &stepmanifest.Manifest{Steps: []stepmanifest.Step{{ID: "ac-1-1"}, {ID: "film", Harness: true}}, PutBack: &stepmanifest.PutBack{Steps: []string{"ac-1-1"}}}
			writePassRecord(t, results, passFirst, "ac-1-1", 0)
			writePassRecord(t, results, passFirst, "film", 0)
			writePassRecord(t, results, passSecond, "ac-1-1", 0)
			for file, content := range c.files {
				if err := os.WriteFile(filepath.Join(results, file), []byte(content), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			notMet, _ := notMetCriteria(results, m)
			scenarios, failed := failedOnTheChange(results, m, notMet)
			if failed != c.failed || len(scenarios) != c.scenarios {
				t.Fatalf("failed %v with the scenarios %+v, want %v with %d", failed, scenarios, c.failed, c.scenarios)
			}
			if c.scenarios == 1 && !slices.Equal([]string{scenarios[0].name, scenarios[0].text.point, scenarios[0].text.problem}, []string{"scenario-2", `Demo "Pay" failed.`, "No button."}) {
				t.Errorf("the scenario is %+v", scenarios[0])
			}
		})
	}
}

// TestADemoOfAnAppThatEndedHasTheAppsLine: when the app ended in the first pass, the cause of
// a failed scenario gets the app's line, once, and the step film, which exited with 0, has the
// finding of a step that the app stopped. With an app that did not end, neither has it.
func TestADemoOfAnAppThatEndedHasTheAppsLine(t *testing.T) {
	m := &stepmanifest.Manifest{Steps: []stepmanifest.Step{{ID: "film", Harness: true}}}
	const ended = `{"pass":"first","result":"started","ended":{"cause":"` + textAppMemory + `"}}`
	for name, c := range map[string]struct{ start, cause, want string }{
		"ended":                        {ended, "The page did not answer.", "The page did not answer.\n" + textAppMemory},
		"the harness's line":           {ended, "The page did not answer. " + textAppMemory, "The page did not answer. " + textAppMemory},
		"the app was there at the end": {`{"pass":"first","result":"started"}`, "The page did not answer.", "The page did not answer."},
	} {
		t.Run(name, func(t *testing.T) {
			results := t.TempDir()
			writePassRecord(t, results, passFirst, "film", 0)
			for file, content := range map[string]string{"start.json": c.start, "film/result": `{"failed_scenarios":[{"scenario":"scenario-1","title":"Pay","cause":"` + c.cause + `"}]}`} {
				if err := os.WriteFile(filepath.Join(results, passFirst, file), []byte(content), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			scenarios, _ := failedOnTheChange(results, m, nil)
			if len(scenarios) != 1 || scenarios[0].text.problem != c.want {
				t.Errorf("the scenarios are %+v, want one with the cause %q", scenarios, c.want)
			}
			events := where{stage: "verify"}.stepEvents(&refs{}, contracts.Findings{}, results, []string{"film"})
			if c.start != ended {
				if len(events) != 0 {
					t.Errorf("the events are %+v, want none", events)
				}
				return
			}
			if len(events) != 1 || events[0].Point != "A check did not run to its end." || events[0].Problem != textAppMemory ||
				events[0].Fix != "Follow the first sentence of the problem, then push the change." {
				t.Errorf("the events are %+v, want the finding of a step that the app stopped", events)
			}
		})
	}
}

// TestAnsweredTellsARepairedScenarioFromOneThatFailedAgain: the finding of a scenario that the
// builder answered stays answered after a return that does not repeat it. A repeat with the
// same cause makes it false, and the finding of another cause starts with false.
func TestAnsweredTellsARepairedScenarioFromOneThatFailedAgain(t *testing.T) {
	const cause = "The page showed an error."
	for name, c := range map[string]struct {
		fails []verificationFailure
		want  map[string]bool
	}{
		"not repeated":   {nil, map[string]bool{"f1": true}},
		"the same cause": {[]verificationFailure{scenarioFailure("scenario-1", "Pay", cause)}, map[string]bool{"f1": false}},
		"a new cause":    {[]verificationFailure{scenarioFailure("scenario-1", "Pay", "No button.")}, map[string]bool{"f2": false}},
	} {
		t.Run(name, func(t *testing.T) {
			f := apiaryFinding("f1", sourceScenario, "scenario-1", stateOpen, stored(storedRepliedFixed, "build", 1, "Fixed."))
			f.Proof = cause
			found := listing(f)
			for _, fail := range c.fails {
				// Each event of the return is stored as Qory Apiary stores it.
				for _, e := range ledgerWhere.failureEvents(&refs{}, found, fail) {
					switch e.Kind {
					case eventRaise:
						found.Findings = append(found.Findings, apiaryFinding("f2", e.Source.Kind, e.Source.Name, stateOpen))
					case eventRepeat:
						found.Findings[0].Events = append(found.Findings[0].Events, stored(storedRepeated, e.By, 2, ""))
					case eventCloseDismiss:
						found.Findings[0].State = stateDismissed
						found.Findings[0].Events = append(found.Findings[0].Events, stored(storedClosedDismiss, e.By, 2, e.Reason))
					}
				}
			}
			data, err := builderFindings(2, found)
			if err != nil {
				t.Fatal(err)
			}
			_, findings := decodedFile(t, data)
			got := map[string]bool{}
			for _, f := range findings {
				got[f["id"].(string)] = f["answered"].(bool)
			}
			if !maps.Equal(got, c.want) {
				t.Errorf("answered is %v, want %v", got, c.want)
			}
		})
	}
}
