package cmd_test

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"

	"github.com/qoryai/forager/event"
	"github.com/qoryai/forager/session"

	"github.com/qoryai/qory/cmd"
	"github.com/qoryai/qory/internal/compose"
	"github.com/qoryai/qory/internal/hookrun"
)

// stageJoin is what a session of [stageRun] saw at its join: how many hook containers had run,
// qory.start_hooks of each inputs.json that the session mounts, the record files beside each,
// by the entry's file, and the folders of those inputs.json files.
type stageJoin struct {
	hooks   int
	starts  [][]map[string]any
	files   []map[string]hookrun.Record
	folders []string
}

// stageRun is a shared write run of three sessions, record-demos then verify-implementation
// twice, with the process section of testdata/start-hooks/process.yaml in the module hello,
// whose stage st_0000000002 runs both, and a hook at before-matrix, the start of
// verify-implementation, that exits exit. The run's home is from --home, so it keeps no copy of
// the run's files. process is the documents' process, nil for none. It returns the sessions'
// joins and the verdicts posted.
func stageRun(t *testing.T, process map[string]any, exit int) ([]stageJoin, []string) {
	t.Helper()
	section, err := os.ReadFile(filepath.Join("testdata", "start-hooks", "process.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	files := map[string]string{
		"modules/hello/process.yaml":                                   pullRequestProcess + string(section),
		"scripts/matrix.sh":                                            "#!/bin/sh\n",
		"modules/hello/skills/workflow-record-demos/SKILL.md":          "---\nname: workflow-record-demos\ndescription: Record.\n---\n\nRecord.\n",
		"modules/hello/skills/workflow-verify-implementation/SKILL.md": "---\nname: workflow-verify-implementation\ndescription: Verify.\n---\n\nVerify.\n",
	}
	workflows := map[string]any{
		"record-demos":          map[string]any{"access": "write", "plan": "build-plan"},
		"verify-implementation": map[string]any{"access": "write", "plan": "build-plan"},
	}
	p, requests := sharedPushRepoWith(t, files, workflows, answerFor(2, "verify-implementation"), answerFor(3, "verify-implementation"))
	p.noOutput = true
	change := p.change
	p.change = func(d map[string]any) {
		change(d)
		d["workflow"] = "record-demos"
		if process != nil {
			d["process"] = process
		}
	}
	matrix := compose.Hook{
		Workflow: "verify-implementation", At: "before-matrix", PointAt: hookrun.PointStart, Kind: "check",
		Name: "matrix.sh", Run: []string{"scripts/matrix.sh"}, Required: true, TimeoutSeconds: 60, Index: 0,
	}
	t.Cleanup(cmd.SetReadHooks(func(string) ([]compose.Hook, error) { return []compose.Hook{matrix}, nil }))
	ran := 0
	t.Cleanup(cmd.SetHookContainer(func(string) int { ran++; return exit }))
	verdicts := verdictAPI(p)
	var joins []stageJoin
	p.mountsOf = func(spec session.SessionSpec) {
		j := stageJoin{hooks: ran}
		for _, m := range spec.Mounts {
			data, err := os.ReadFile(filepath.Join(m.Path, "inputs.json"))
			if !m.ReadOnly || err != nil {
				continue
			}
			var inputs struct {
				Qory struct {
					StartHooks []map[string]any `json:"start_hooks"`
				}
			}
			if err := json.Unmarshal(data, &inputs); err != nil {
				t.Fatal(err)
			}
			j.starts = append(j.starts, inputs.Qory.StartHooks)
			j.folders = append(j.folders, m.Path)
			records := map[string]hookrun.Record{}
			for _, e := range inputs.Qory.StartHooks {
				file, _ := e["file"].(string)
				var r hookrun.Record
				data, err := os.ReadFile(filepath.Join(m.Path, filepath.FromSlash(file)))
				if err == nil {
					err = json.Unmarshal(data, &r)
				}
				if err != nil {
					t.Errorf("the record file %s beside %s: %v", file, m.Path, err)
				}
				records[file] = r
			}
			j.files = append(j.files, records)
		}
		joins = append(joins, j)
	}
	r := p.run(t, func(string) {}, numbered())
	r.wantsClose(t, event.StateSucceeded, 0)
	if len(joins) != 3 || requests() != 3 {
		t.Fatalf("%d joins and %d next-session requests, want 3 and 3\n%s", len(joins), requests(), r.out)
	}
	for _, folder := range joins[2].folders {
		if _, err := os.Stat(filepath.Join(folder, "start-hooks")); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("start-hooks is in %s after the run: %v", folder, err)
		}
	}
	return joins, *verdicts
}

// TestSession1RunsTheStartHookOfALaterWorkflowOfItsStage is a [stageRun] whose documents name
// the stage st_0000000002: the hook of verify-implementation runs once, before session 1, of
// record-demos, joins. Session 1's inputs list no start hook, and it posts no verdict. Each
// inputs.json of sessions 2 and 3, in the inputs folder and in the home, lists the hook's
// record, with its file beside it, written again for session 3; neither is left once the run
// ended. A red record makes sessions 2 and 3 post changes-requested with the hook's point; a
// green one posts nothing.
func TestSession1RunsTheStartHookOfALaterWorkflowOfItsStage(t *testing.T) {
	for _, c := range []struct {
		state string
		exit  int
	}{{"red", 1}, {"green", 0}} {
		t.Run(c.state, func(t *testing.T) {
			joins, verdicts := stageRun(t, map[string]any{"id": "pr_0000000001", "stage": "st_0000000002"}, c.exit)
			for i, j := range joins {
				if j.hooks != 1 {
					t.Errorf("the hook had run %d times at session %d's join, want 1", j.hooks, i+1)
				}
			}
			for _, starts := range joins[0].starts {
				if starts != nil {
					t.Errorf("session 1's inputs list %v", starts)
				}
			}
			want := []map[string]any{{"workflow": "verify-implementation", "point": "before-matrix", "hook": "matrix.sh", "state": c.state, "file": "start-hooks/0.json"}}
			for n, j := range joins[1:] {
				if len(j.starts) != 2 {
					t.Fatalf("session %d mounts %d inputs.json, want the inputs folder's and the home's", n+2, len(j.starts))
				}
				for i, starts := range j.starts {
					if !reflect.DeepEqual(starts, want) {
						t.Errorf("session %d's inputs list %v, want %v", n+2, starts, want)
					}
					if r := j.files[i]["start-hooks/0.json"]; r.Name != "matrix.sh" || r.Verdict != c.state || r.ExitCode != c.exit {
						t.Errorf("session %d's record file has %+v", n+2, r)
					}
				}
			}
			var posted []string
			if c.exit != 0 {
				point := `{"verdict":"changes-requested","points":[{"text":"The hook matrix.sh failed: it exited with status 1.","action":"run_again"}]}`
				posted = []string{point, point}
			}
			if !slices.Equal(verdicts, posted) {
				t.Errorf("posted %q, want %q", verdicts, posted)
			}
		})
	}
}

// TestAStartHookOutOfTheRunsStageIsRedInItsSession is a [stageRun] with no process, and one
// whose stage id is not in the process file: no hook runs, the inputs of sessions 2 and 3 list
// no start hook, and each posts changes-requested with the point that its workflow is not in
// the run's stage.
func TestAStartHookOutOfTheRunsStageIsRedInItsSession(t *testing.T) {
	for name, process := range map[string]map[string]any{
		"no process":  nil,
		"other stage": {"id": "pr_0000000001", "stage": "st_0000000009"},
	} {
		t.Run(name, func(t *testing.T) {
			joins, verdicts := stageRun(t, process, 1)
			if joins[2].hooks != 0 {
				t.Errorf("the hook ran %d times", joins[2].hooks)
			}
			for _, j := range joins[1:] {
				for _, starts := range j.starts {
					if starts != nil {
						t.Errorf("a later session's inputs list %v", starts)
					}
				}
			}
			point := `{"verdict":"changes-requested","points":[{"text":"The hook matrix.sh did not run: its workflow is not in the run's stage.","action":"run_again"}]}`
			if want := []string{point, point}; !slices.Equal(verdicts, want) {
				t.Errorf("posted %q, want %q", verdicts, want)
			}
		})
	}
}
