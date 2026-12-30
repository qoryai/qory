package cmd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/qoryai/forager/event"
	"github.com/qoryai/forager/mask"
	"github.com/qoryai/forager/session"
	"github.com/qoryai/integrations/contracts"

	"github.com/qoryai/qory/internal/exports"
	"github.com/qoryai/qory/internal/provisioner"
	"github.com/qoryai/qory/internal/render"
	"github.com/qoryai/qory/internal/runapi"
	"github.com/qoryai/qory/internal/stack"
)

// plainRun is a run with its calls and its folder alone: no container and no gateway.
type plainRun struct {
	*fakeApiary
	api *fakeAPI
	dir string
}

func (r plainRun) RunAPI() (*http.Client, string, error) {
	return http.DefaultClient, r.api.base(), nil
}
func (r plainRun) Dir() string { return r.dir }

// buildRun is a plainRun and the documents of its session of the workflow build, which writes
// for the work item w, whose stage stores a reply. The work item has the open finding f1.
func buildRun(t *testing.T) (plainRun, *codeRun, *findingsRun) {
	t.Helper()
	run := plainRun{fakeApiary: newFakeApiary(), api: newFakeAPI(t), dir: t.TempDir()}
	run.findings = []contracts.Finding{apiaryFinding("f1", sourceCheck, checkSuite, stateOpen)}
	code := &codeRun{inputs: []byte(`{"work_item":{"id":"w"}}`), workItem: "w", workflow: "build", access: stack.AccessWrite, targetRef: &ledgerTarget}
	if err := code.readWorkItem(t.Context(), run, time.Time{}); err != nil {
		t.Fatal(err)
	}
	code.snapshot.Outputs = []runapi.Output{{Type: "reply", Required: true}}
	return run, code, newFindingsRun(run, code, "r1", func(string) {})
}

// TestComposeWorkflowComposesOneSession composes a checkout for two workflows with no run: the
// home has the workflow's skill, and what the harness declares is each workflow's.
func TestComposeWorkflowComposesOneSession(t *testing.T) {
	hermeticHome(t)
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for file, text := range map[string]string{
		"qory.yaml": "apiVersion: qory.dev/v1alpha1\nharness:\n  target:\n    runtime: claude\n  modules:\n" +
			"    - name: local\n      source: {path: harness}\n  workflows:\n" +
			"    build:\n      name: Build\n      access: write\n      plan: build-plan\n      reviewers: [checker]\n" +
			"    look:\n      name: Look\n      access: read\n      judges: false\n",
		"harness/qory-module.yaml":               "apiVersion: qory.dev/v1alpha1\nname: local\nscope_checks:\n  build-plan: [checks/scope.sh]\n",
		"harness/checks/scope.sh":                "#!/bin/sh\n",
		"harness/agents/checker.md":              "---\nname: checker\ndescription: Check.\n---\n\nCheck.\n",
		"harness/skills/workflow-build/SKILL.md": "---\nname: workflow-build\ndescription: Build.\n---\n\nBuild.\n",
		"harness/skills/workflow-look/SKILL.md":  "---\nname: workflow-look\ndescription: Look.\n---\n\nLook.\n",
	} {
		path := filepath.Join(root, file)
		if err := errors.Join(os.MkdirAll(filepath.Dir(path), 0o755), os.WriteFile(path, []byte(text), 0o644)); err != nil {
			t.Fatal(err)
		}
	}
	rt, err := render.Lookup("claude")
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		workflow, plan string
		judges         bool
	}{{"build", "build-plan", true}, {"look", "", false}} {
		home := filepath.Join(t.TempDir(), "home")
		var lines bytes.Buffer
		h, err := composeWorkflow(&lines, workflowCompose{
			options: composeOptions{dir: root}, at: places{root: root, home: home, report: reportFor(home)},
			code: &codeRun{workflow: c.workflow}, dispatched: true,
		})
		if err != nil {
			t.Fatalf("%s: %v\n%s", c.workflow, err, lines.String())
		}
		if h.planWorkflow != c.workflow || h.planType != c.plan || h.judges != c.judges {
			t.Errorf("%s: the harness has the workflow %q, the plan type %q and judges %v, want %q and %v", c.workflow, h.planWorkflow, h.planType, h.judges, c.plan, c.judges)
		}
		if found, _ := filepath.Glob(filepath.Join(home, "claude", "plugin", "skills", "workflow-"+c.workflow, "SKILL.md")); len(found) != 1 {
			t.Errorf("%s: the home has no skill of the workflow", c.workflow)
		}
		q, err := h.inputs(&codeRun{workflow: c.workflow}, rt)
		if err != nil {
			t.Fatal(err)
		}
		if q.Runtime != "claude" || q.Workflow == nil || q.ParsersPath != parsersPath {
			t.Errorf("%s: the member qory is %+v, want the runtime claude, the workflow and the parsers' folder", c.workflow, q)
		}
		// The reviewers are for a session of a member alone.
		want := fmt.Sprintf(`{"judges":%v,"name":%q,"module":"local"}`, c.judges, c.workflow)
		if b, err := json.Marshal(q.Workflow); err != nil || string(b) != want {
			t.Errorf("%s: qory.workflow is %s, %v, want %s", c.workflow, b, err, want)
		}
	}
}

// TestASessionWithNoContainerGetsItsInputs prepares two sessions that write in a run with no
// container: each gets its launch snapshot, the open findings, an empty outbox, and inputs.json
// with the paths of this machine, also in the home. The files go from a home that stays.
func TestASessionWithNoContainerGetsItsInputs(t *testing.T) {
	run, code, findings := buildRun(t)
	run.api.add(fakeVersion{artifact: "build-plan", name: "main", number: 1, runID: "earlier", approved: true, file: "build-plan.md", content: "# Plan"})
	in, home, root := t.TempDir(), t.TempDir(), t.TempDir()
	for n := 1; n <= 2; n++ {
		if err := os.MkdirAll(outboxPath(root), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := removeSessionInputs(in, home); err != nil {
			t.Fatal(err)
		}
		snapshot, err := launchSnapshot(t.Context(), run, in, []string{"build-plan"}, code.writtenTypes())
		if err != nil || !exists(filepath.Join(snapshot, "index.json")) {
			t.Fatalf("session %d: the snapshot is %q: %v", n, snapshot, err)
		}
		outputs, err := prepareWriter(t.Context(), io.Discard, writerSetup{
			code: code, findings: findings, level: stack.AccessWrite, in: in, root: root, types: []exports.ProcessType{{Name: "reply"}},
		})
		if err != nil {
			t.Fatal(err)
		}
		if outputs == nil || outputs.root != root || exists(outboxPath(root)) {
			t.Errorf("session %d: the outputs are %+v, and the outbox is there: %v", n, outputs, exists(outboxPath(root)))
		}
		written, done, err := writeSessionInputs(t.Context(), sessionInputs{
			code: code, dispatched: true, in: in, home: home, homeStays: true, cwd: root, shapes: []mask.Shape{addedShape},
			qory: qoryInputs{RunID: "r1", Outbox: outboxPath(root), StartArtifacts: filepath.Join(in, startArtifactsDir)},
			said: func(line string) { t.Error(line) },
		})
		if err != nil {
			t.Fatal(err)
		}
		if written.file != filepath.Join(in, inputsFile) || written.agent.Outbox != outboxPath(root) {
			t.Errorf("session %d: wrote %s with the outbox %s", n, written.file, written.agent.Outbox)
		}
		for dir, want := range map[string][]string{
			in:   {inputsFile, openFindingsFile, outputsFile, startArtifactsDir},
			home: {inputsFile, keyShapesFile, outputsFile},
		} {
			if got := names(t, dir); !slices.Equal(got, want) {
				t.Errorf("session %d: %s has %q, want %q", n, dir, got, want)
			}
		}
		data, _ := os.ReadFile(filepath.Join(home, inputsFile))
		var inputs struct {
			WorkItem struct{ ID string } `json:"work_item"`
			Qory     qoryInputs          `json:"qory"`
		}
		if err := json.Unmarshal(data, &inputs); err != nil || inputs.WorkItem.ID != "w" || inputs.Qory.RunID != "r1" || inputs.Qory.KeyShapes != keyShapesFile {
			t.Errorf("session %d: the home's inputs.json is %s: %v", n, data, err)
		}
		done()
		if left := names(t, home); len(left) != 0 {
			t.Errorf("session %d: the home still has %q", n, left)
		}
	}
	// A session that reads gets no open findings and stores nothing.
	outputs, err := prepareWriter(t.Context(), io.Discard, writerSetup{code: code, findings: findings, level: stack.AccessRead, in: in, root: root})
	if err != nil || outputs != nil || exists(filepath.Join(in, openFindingsFile)) {
		t.Errorf("a session that reads has the outputs %+v and the open findings: %v, %v", outputs, exists(filepath.Join(in, openFindingsFile)), err)
	}
}

// TestFinishSessionPostsBeforeItAsks finishes a session that wrote, in a run with no container:
// the reply of its build ledger goes out first, then the caller's step runs, and then the
// next-session request goes out.
func TestFinishSessionPostsBeforeItAsks(t *testing.T) {
	const ledger = `{"steps":[{"id":"fix:f1","reply":{"kind":"fixed","reason":"Fixed."}}]}`
	stop := errors.New("the base is not merged")
	for _, c := range []struct {
		name         string
		state        string
		noRequest    bool
		ended        string
		stop         error
		wantPosts    int
		wantRequests int
	}{
		{name: "it succeeded", state: event.StateSucceeded, wantPosts: 1, wantRequests: 1},
		{name: "it failed", state: event.StateFailed, wantRequests: 1},
		{name: "the run goes on without a request", state: event.StateSucceeded, noRequest: true, wantPosts: 1},
		{name: "the run is over", state: event.StateSucceeded, ended: "the run is over", wantPosts: 1},
		{name: "the step before the request failed", state: event.StateSucceeded, stop: stop, wantPosts: 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			run, _, findings := buildRun(t)
			run.api.add(fakeVersion{artifact: "build-ledger", name: "main", number: 1, runID: "r1", stage: buildStage, file: "build-ledger.json", content: ledger})
			var requests []string
			end := sessionEnd{
				session: 1, outcome: session.Outcome{State: c.state}, findings: findings, posts: true, w: io.Discard,
				facts: func() provisioner.DraftFacts { return provisioner.DraftFacts{} },
				before: func() (string, error) {
					if run.posts != c.wantPosts || len(requests) != 0 {
						t.Errorf("before the request, %d posts and %d requests went out, want %d and 0", run.posts, len(requests), c.wantPosts)
					}
					return c.ended, c.stop
				},
			}
			if !c.noRequest {
				end.send = func(_ context.Context, body []byte) ([]byte, error) {
					requests = append(requests, string(body))
					return []byte(endAnswer), nil
				}
			}
			next, err := finishSession(t.Context(), end)
			if !errors.Is(err, c.stop) || next.ended != c.ended || next.fault != nil {
				t.Errorf("finishSession returned %+v and %v", next, err)
			}
			if len(requests) != c.wantRequests || (next.answer.Next == contracts.NextSessionKindEnd) != (c.wantRequests == 1) {
				t.Errorf("%d requests went out, want %d, and the answer is %+v", len(requests), c.wantRequests, next.answer)
			}
			if c.wantPosts == 1 && (len(run.bodies) != 1 || len(run.bodies[0].Events) != 1 || !strings.HasPrefix(run.bodies[0].Events[0].Kind, "reply")) {
				t.Errorf("the posts are %+v, want the reply to f1", run.bodies)
			}
		})
	}
}
