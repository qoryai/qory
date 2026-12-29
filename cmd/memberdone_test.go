package cmd_test

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/qoryai/qory/cmd"
	"github.com/qoryai/qory/internal/member/membertest"
	"github.com/qoryai/qory/internal/membersession"
)

const (
	thenTake = "Show the user the result, then call take."
	suiteFix = "Fix the cause below, then call done again."
)

// endCheck is an end check as a harness has it: it finds what the file .qory/artifacts/problem
// has, and leaves a fault at its third try.
const endCheck = `'use strict';
const fs = require('fs');
const path = require('path');
exports.check = ({ cwd, script }) => {
  const at = (name) => path.join(cwd, '.qory', name);
  const read = (name) => { try { return fs.readFileSync(at(name), 'utf8'); } catch { return ''; } };
  fs.mkdirSync(at('artifacts'), { recursive: true });
  fs.appendFileSync(at('artifacts/checks'), path.relative(process.env.QORY_HARNESS_HOME, script) + '\n');
  const problem = read('artifacts/problem');
  if (!problem) return { status: 0, text: 'fine' };
  if (problem === 'wait') Atomics.wait(new Int32Array(new SharedArrayBuffer(4)), 0, 0, 60000);
  const tries = Number(read('artifacts/tries')) + 1;
  fs.writeFileSync(at('artifacts/tries'), String(tries));
  if (tries < 3) return { status: 1, text: problem };
  if (problem === 'loop') return { status: 0, text: 'loop\nCheck 3 of 3, so the next round runs it again.' };
  fs.mkdirSync(at('outbox'), { recursive: true });
  fs.writeFileSync(at('outbox/fault.json'), JSON.stringify({ module: 'core', reason: 'The work was not finished.' }));
  return { status: 2, text: problem };
};
exports.clearCache = (root) => fs.appendFileSync(path.join(root, '.qory', 'artifacts', 'checks'), 'cleared\n');
`

// doneProcess is a process.yaml with one type for the outputs of a stage.
const doneProcess = `artifact_types:
  - name: report
    base_view: structured
    size_limit: 65536
    max_files: 1
    json_schema:
      type: object
      required: [text]
      properties:
        text: {type: string}
        commits: {type: array, x-qory-fill: pushed-commits}
`

// doneProject is a member's project whose harness has an end check, on a Qory Apiary that keeps
// what a run sends it.
type doneProject struct {
	*memberProject
	// sent is each POST of the run that arrived, "<name>" or "<name> <detail>", in order.
	sent []string
	// stored are the contents of the versions, by their type.
	stored []storedVersion
	// others are the artifacts of other runs, as an index has them.
	others []any
	// next is the answer to next-session, and asked the body of the last request.
	next  string
	asked map[string]any
	// lost is the name of the POSTs whose first answer gets lost.
	lost map[string]bool
	// refused is the name of the POSTs whose next answer is a refusal.
	refused map[string]bool
	// pushes is how often the session was pushed, and refusal the error of a push.
	pushes  int
	refusal error
	// ended is the answer when qory asks whether the run goes on and goesOn says no, with the number
	// asks of the question, nil for a run that goes on.
	asks   int
	goesOn func(ask int) bool
	ended  membertest.Reply
	// realPush puts qory's push back in place of the one of the test.
	realPush func()
}

type storedVersion struct{ typ, name, filename, content string }

func newDoneProject(t *testing.T) *doneProject {
	t.Helper()
	d := &doneProject{memberProject: newMemberProject(t), next: `{"next":"end"}`, lost: map[string]bool{}, refused: map[string]bool{}, others: []any{}}
	d.harness = "example-org/work"
	d.git.Repository(t, d.harness, "main", map[string]string{
		"qory-module.yaml":  "apiVersion: qory.dev/v1alpha1\nname: flow\nroles:\n  agents:\n    reviewers: many\nprovides:\n  agents:\n    reviewers: [checker]\n",
		"agents/checker.md": "---\nname: checker\ndescription: Check.\n---\n\nCheck.\n",
		"process.yaml":      doneProcess,
		"skills/working-in-a-member-session/SKILL.md": memberSkill,
		"skills/workflow-build/SKILL.md":              workflowSkill("build"),
		"skills/workflow-shape/SKILL.md":              workflowSkill("shape"),
		"skills/workflow-explore/SKILL.md":            workflowSkill("explore"),
		"skills/workflow-verify/SKILL.md":             workflowSkill("verify"),
		"skills/workflow-review/SKILL.md":             workflowSkill("review"),
		"skills/workflow-check/SKILL.md":              workflowSkill("check"),
		"skills/workflow-resolve-conflicts/SKILL.md":  workflowSkill("resolve-conflicts"),
	})
	d.git.Repository(t, "example-org/core", "main", map[string]string{
		"qory-module.yaml":   "apiVersion: qory.dev/v1alpha1\nname: core\n",
		"hooks/end-gate.cjs": endCheck,
	})
	d.change = func(_, documents map[string]any) {
		source := func(repository string) any {
			return map[string]any{"git": d.git.URL(repository), "ref": "main"}
		}
		documents["harness"] = map[string]any{"harness": map[string]any{
			"modules": []any{map[string]any{"name": "core", "source": source("example-org/core")}, map[string]any{"name": "flow", "source": source(d.harness)}},
			"workflows": map[string]any{"build": map[string]any{"name": "Build", "access": "write"}, "shape": map[string]any{"name": "Shape", "access": "write"},
				"resolve-conflicts": map[string]any{"name": "Resolve conflicts", "access": "write"}, "explore": map[string]any{"name": "Explore", "access": "read"},
				"verify": map[string]any{"name": "Verify", "access": "write", "before_session": map[string]any{"artifact": "check-lock", "member": "step_manifest",
					"pinned_by": map[string]any{"artifact": "check-criteria", "member": "criteria.version"}, "pushed_by": "write-checks"}},
				"check":  map[string]any{"name": "Check", "access": "write-no-push"},
				"review": map[string]any{"name": "Review", "access": "read", "review_group": "reviewers"}},
		}}
	}
	d.serve("artifacts", d.store)
	d.serve("next-session", func(r membertest.Request) (string, membertest.Reply) {
		d.asked = nil
		if err := json.Unmarshal(r.Body, &d.asked); err != nil {
			t.Error(err)
		}
		return "", ok(200, d.next)
	})
	d.serve("findings", func(membertest.Request) (string, membertest.Reply) {
		return "bases", ok(200, `{"created":[],"open_blocking":[]}`)
	})
	d.serve("pushed-commits", func(membertest.Request) (string, membertest.Reply) { return "", ok(204, "") })
	d.serve("end", func(r membertest.Request) (string, membertest.Reply) { return string(r.Body), ok(204, "") })
	d.serve("verdict", func(r membertest.Request) (string, membertest.Reply) {
		var body struct{ Verdict string }
		_ = json.Unmarshal(r.Body, &body)
		return body.Verdict, ok(201, `{"version":1,"artifact":{"type":"verdict","name":"main","version":{"id":"vd_1","number":1}}}`)
	})
	d.Reply(http.MethodGet, runPath+"/artifacts", membertest.Reply{Of: d.index})
	d.realPush = cmd.SetMemberPusher(cmd.TestPusher{
		CommitLeft: func(root, _ string) error {
			if gitIn(t, root, "status", "--porcelain") != "" {
				runGit(t, root, "add", "-A")
				runGit(t, root, "commit", "--quiet", "-m", "Changes left by run 57")
			}
			return nil
		},
		Push: func(root, ref string) (string, error) {
			head := strings.TrimSpace(gitIn(t, root, "rev-parse", "HEAD"))
			if d.refusal != nil {
				return "", d.refusal
			}
			if head == d.head || len(d.pushed) > 0 && d.pushed[len(d.pushed)-1] == head {
				return "", nil
			}
			runGit(t, root, "push", "--quiet", d.bare("acme/app"), "HEAD:refs/heads/"+ref)
			d.pushes++
			d.pushed = append(d.pushed, head)
			return "Pushed to " + ref + ".", nil
		},
		OpenMerge: func(string, string) (bool, error) { return false, nil },
	})
	t.Cleanup(d.realPush)
	return d
}

// serve answers the POSTs of the run's call name with f, which returns the detail for sent too, and
// those of the run otherRun, see [folderProject.other].
func (d *doneProject) serve(name string, f func(membertest.Request) (string, membertest.Reply)) {
	reply := membertest.Reply{Of: func(r membertest.Request) membertest.Reply {
		if name == "pushed-commits" && asksOnly(r) {
			return d.lives()
		}
		if d.refused[name] {
			d.refused[name] = false
			d.sent = append(d.sent, name+" refused")
			return ok(409, `{"error":"stage_closed"}`)
		}
		detail, reply := f(r)
		d.sent = append(d.sent, strings.TrimSpace(name+" "+detail))
		if d.lost[name] {
			d.lost[name] = false
			return membertest.Reply{Lost: true}
		}
		return reply
	}}
	for _, run := range []string{takenRun, otherRun} {
		d.Reply(http.MethodPost, "/v1/runs/"+run+"/"+name, reply)
	}
}

// asksOnly reports whether r, a report of pushed commits, has none: qory then asks whether the run
// goes on.
func asksOnly(r membertest.Request) bool { return string(r.Body) == `{"repositories":[]}` }

// lives is the answer to that question.
func (d *doneProject) lives() membertest.Reply {
	d.asks++
	if d.goesOn != nil && !d.goesOn(d.asks) {
		return d.ended
	}
	return ok(http.StatusBadRequest, `{"error":"invalid_request","names":["repositories"]}`)
}

func (d *doneProject) store(r membertest.Request) (string, membertest.Reply) {
	var body struct {
		Type, Name string
		Files      []struct {
			Filename string
			Content  []byte `json:"content_base64"`
		}
	}
	if err := json.Unmarshal(r.Body, &body); err != nil || len(body.Files) != 1 {
		d.t.Errorf("the POST of an output: %v\n%s", err, r.Body)
		return "", ok(400, `{"error":"invalid"}`)
	}
	d.stored = append(d.stored, storedVersion{body.Type, body.Name, body.Files[0].Filename, string(body.Files[0].Content)})
	return body.Type, ok(201, fmt.Sprintf(`{"version":1,"artifact":{"type":%q,"name":%q,"version":{"id":"av_%d","number":1}}}`, body.Type, body.Name, len(d.stored)))
}

func (d *doneProject) index(membertest.Request) membertest.Reply {
	list := slices.Clone(d.others)
	for i, v := range d.stored {
		sum := sha256.Sum256([]byte(v.content))
		list = append(list, map[string]any{"type": v.typ, "name": v.name, "newest_version": 1, "versions": []any{map[string]any{
			"id": fmt.Sprintf("av_%d", i+1), "number": 1, "stage_id": "st_8w3k0q9t2v", "at": "2026-11-02T09:00:00Z", "writer": map[string]any{"kind": "run", "run_id": takenRun},
			"files":     []any{map[string]any{"filename": v.filename, "content_type": "application/json", "size": len(v.content), "sha256": hex.EncodeToString(sum[:])}},
			"approvals": []any{},
		}}})
	}
	b, err := json.Marshal(map[string]any{"version": 1, "artifacts": list})
	if err != nil {
		d.t.Error(err)
	}
	return ok(200, string(b))
}

// nextSession is an answer to next-session that starts the session number of workflow.
func nextSession(number int, workflow string) string {
	return fmt.Sprintf(`{"next":"session","session":%d,"workflow":%q,"type_settings":{},"inputs":{"version":1,"run":{"attempt":1},"domain":"software"}}`, number, workflow)
}

// done calls done, and waits for the end of its job.
func (d *doneProject) done() (text string, failed bool) {
	d.t.Helper()
	text, failed = d.p.call("done", `{}`)
	if failed {
		return text, failed
	}
	if text != "Started. Call get_result." {
		d.t.Fatalf("done returns %q", text)
	}
	return d.result()
}

func (d *doneProject) result() (text string, failed bool) {
	d.t.Helper()
	text, failed = d.p.call("get_result", `{}`)
	for strings.HasPrefix(text, stillPrepares) {
		text, failed = d.p.call("get_result", `{}`)
	}
	return text, failed
}

// ends calls done, whose result must be text.
func (d *doneProject) ends(text string) {
	d.t.Helper()
	if got, failed := d.done(); failed || got != text {
		d.t.Fatalf("failed is %v:\n%s\nwant\n%s", failed, got, text)
	}
}

// returns calls done, whose error must be text.
func (d *doneProject) returns(text string) {
	d.t.Helper()
	if got, failed := d.done(); !failed || got != text {
		d.t.Fatalf("failed is %v:\n%s\nwant\n%s", failed, got, text)
	}
}

// has checks what the run sent.
func (d *doneProject) has(sent ...string) {
	d.t.Helper()
	if got, want := strings.Join(d.sent, "\n"), strings.Join(sent, "\n"); got != want {
		d.t.Errorf("the run sent\n%s\nwant\n%s", got, want)
	}
}

// works commits a change of the agent and leaves the output report.
func (d *doneProject) works() {
	d.t.Helper()
	writeFile(d.t, filepath.Join(d.root, "app.txt"), "work\n")
	runGit(d.t, d.root, "commit", "--quiet", "-a", "-m", "work")
	d.reports("Done.")
}

func (d *doneProject) reports(text string) {
	d.t.Helper()
	writeFile(d.t, filepath.Join(d.root, ".qory", "outbox", "report", "report.json"), fmt.Sprintf(`{"text":%q}`, text))
}

func (d *doneProject) problem(text string) {
	d.t.Helper()
	writeFile(d.t, filepath.Join(d.root, ".qory", "artifacts", "problem"), text)
}

func needsNode(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip(err)
	}
}

// TestAMembersRun is a run of two workflows: an output each, a push of the first, then the next
// workflow by take, and then the end.
func TestAMembersRun(t *testing.T) {
	needsNode(t)
	d := newDoneProject(t)
	d.takes(1, "build", "report")
	d.open("claude-code")
	d.p.fails("done", `{}`, workEnded)
	d.ready("build", "\nOutputs: report", onBranch)
	d.works()
	writeFile(t, filepath.Join(d.root, "left.txt"), "left\n")
	d.next = nextSession(2, "shape")
	d.ends("Pushed to " + memberBranch + ".\nStored: report.\n" + thenTake)
	d.has("artifacts report", "findings bases", "next-session")
	first := d.pushed[0]
	if left := gitIn(t, d.root, "log", "--format=%s", d.head+".."+first); left != "Changes left by run 57\nwork\n" {
		t.Errorf("the commits are\n%s", left)
	}
	var report struct {
		Text    string
		Commits []struct{ Address struct{ Path string } }
	}
	if err := json.Unmarshal([]byte(d.stored[0].content), &report); err != nil || report.Text != "Done." || len(report.Commits) != 2 || report.Commits[1].Address.Path != first {
		t.Errorf("the output is %s, %v", d.stored[0].content, err)
	}
	wantFile(t, filepath.Join(d.root, ".qory", "artifacts", "checks"), "hooks/end-gate.cjs\ncleared\n")

	d.takes(2, "shape", "report")
	inputs := d.ready("shape", "\nOutputs: report", onBranch)
	d.at(memberBranch, first)
	has(t, inputs, map[string]any{"session": 2, "start_commits": []any{map[string]any{"path": d.root, "commit": first}}})
	previous := inputs["previous_session"].(map[string]any)
	delete(previous, "ms")
	has(t, d.asked, map[string]any{"session": 1, "draft_version": first, "state": "succeeded"})
	has(t, map[string]any{"previous": previous}, map[string]any{"previous": map[string]any{
		"number": 1, "workflow": "build", "state": "ran", "stop": nil, "exit": nil, "signal": nil, "timed_out": false, "limit": nil,
	}})
	d.next = `{"next":"end"}`
	d.ends(thenTake)
	d.has("artifacts report", "findings bases", "next-session", "findings bases", "next-session", `end {"state":"succeeded"}`)
	// Nothing happens twice.
	d.ends(thenTake)
	d.has("artifacts report", "findings bases", "next-session", "findings bases", "next-session", `end {"state":"succeeded"}`)
}

// TestAMembersExploreEnds is a session that only reads: it stores and pushes nothing.
func TestAMembersExploreEnds(t *testing.T) {
	needsNode(t)
	d := newDoneProject(t)
	change := d.change
	d.change = func(run, documents map[string]any) {
		change(run, documents)
		documents["access"] = "read"
		delete(documents, "write_place")
	}
	d.takes(1, "explore")
	d.open("codex-mcp-client")
	// The harness leaves its fault in the outbox.
	outbox := filepath.Join(d.root, ".qory", "outbox")
	has(t, d.ready("explore", "", "\nCheckout: commit "+d.head[:12]), map[string]any{"outbox": outbox})
	wantFile(t, filepath.Join(outbox, ".gitignore"), "*\n")
	d.reports("Not one of a session that only reads.")
	d.problem("Write the summary first.")
	d.returns("Write the summary first.")
	if err := os.Remove(filepath.Join(d.root, ".qory", "artifacts", "problem")); err != nil {
		t.Fatal(err)
	}
	d.ends(thenTake)
	d.has("next-session", `end {"state":"succeeded"}`)
	if d.pushes != 0 {
		t.Errorf("%d pushes", d.pushes)
	}
}

// TestARunThatIsNotShared has one session: its end goes out with no request for a next one, once,
// also after a stop before it.
func TestARunThatIsNotShared(t *testing.T) {
	needsNode(t)
	d := newDoneProject(t)
	change := d.change
	d.change = func(run, documents map[string]any) {
		change(run, documents)
		delete(documents, "shared_run")
	}
	d.takes(1, "shape", "report")
	d.open("claude-code")
	d.ready("shape", "\nOutputs: report", onBranch)
	d.works()
	d.refused["end"] = true
	d.returns("Call done again. If it fails again, show the user the cause:\n  stage_closed (status 409)")
	d.ends("Pushed to " + memberBranch + ".\nStored: report.\n" + thenTake)
	d.has("artifacts report", "findings bases", "end refused", `end {"state":"succeeded"}`)
}

// TestTheEndCheckFindsSomething returns what the end check finds, and pushes nothing. The last
// try ends the run.
func TestTheEndCheckFindsSomething(t *testing.T) {
	needsNode(t)
	d := newDoneProject(t)
	d.takes(1, "build", "report")
	d.open("claude-code")
	d.ready("build", "\nOutputs: report", onBranch)
	d.works()
	d.problem("Write the summary first.")
	d.returns("Write the summary first.")
	d.has()
	if err := os.Remove(filepath.Join(d.root, ".qory", "artifacts", "problem")); err != nil {
		t.Fatal(err)
	}
	d.ends("Pushed to " + memberBranch + ".\nStored: report.\n" + thenTake)
	d.has("artifacts report", "findings bases", "next-session", `end {"state":"succeeded"}`)
}

// TestTheFaultOfASessionThatReads ends the run with the fault too.
func TestTheFaultOfASessionThatReads(t *testing.T) {
	needsNode(t)
	d := newDoneProject(t)
	d.takes(2, "explore")
	d.open("claude-code")
	writeFile(t, filepath.Join(d.root, ".qory", "outbox", "fault.json"), `{"module": "core", "reason": "Of an earlier session."}`)
	d.ready("explore", "", onBranch)
	d.problem("Write the summary first.")
	d.returns("Write the summary first.")
	d.returns("Write the summary first.")
	if text, failed := d.done(); failed || !strings.Contains(text, "The work was not finished.") {
		t.Errorf("failed is %v: %s", failed, text)
	}
	d.has(`end {"state":"failed","reason":"harness_invalid","fault":{"module":"core","from":"workspace"}}`)
}

// TestTheLastEndCheckOfARound is a last try with no fault, after which the run goes on: the member
// hears what the check found, also after a stop.
func TestTheLastEndCheckOfARound(t *testing.T) {
	needsNode(t)
	d := newDoneProject(t)
	d.takes(1, "build", "report")
	d.open("claude-code")
	d.ready("build", "\nOutputs: report", onBranch)
	d.works()
	d.problem("a\u202eb\nc")
	d.returns("a<U+202E>b\nc")
	d.problem("loop")
	d.returns("loop")
	d.refused["next-session"] = true
	if text, failed := d.done(); !failed {
		t.Fatalf("done returns %s", text)
	}
	d.ends("loop\nCheck 3 of 3, so the next round runs it again.\nPushed to " + memberBranch + ".\nStored: report.\n" + thenTake)
}

func TestTheEndCheckFindsItToTheLastTry(t *testing.T) {
	needsNode(t)
	d := newDoneProject(t)
	d.takes(1, "build", "report")
	d.open("claude-code")
	d.ready("build", "\nOutputs: report", onBranch)
	d.works()
	d.problem("Write the summary first.")
	d.returns("Write the summary first.")
	d.returns("Write the summary first.")
	stop := errors.New("closed")
	stopped := false
	t.Cleanup(cmd.SetMemberStop(func(membersession.Step) error {
		if !stopped {
			stopped = true
			return stop
		}
		return nil
	}))
	if text, failed := d.done(); !failed || !strings.HasSuffix(text, "closed") {
		t.Fatalf("failed is %v: %s", failed, text)
	}
	d.ends("Show the user this, then call take. The run has failed:\n  The work was not finished.")
	d.has(`end {"state":"failed","reason":"harness_invalid","fault":{"module":"core","from":"workspace"}}`)
	if d.pushes != 0 || len(d.stored) != 0 {
		t.Errorf("%d pushes and the outputs %v", d.pushes, d.stored)
	}
	if b, _ := os.ReadFile(filepath.Join(d.root, ".qory", "artifacts", "tries")); string(b) != "3" {
		t.Errorf("%s tries", b)
	}
}

// TestDoneGoesOnAfterAStop stops the work after each step, in the program or with it, and calls
// done again: nothing is pushed, stored or sent twice.
func TestDoneGoesOnAfterAStop(t *testing.T) {
	needsNode(t)
	stop := errors.New("closed")
	for _, step := range []membersession.Step{membersession.StepChecked, membersession.StepMerged, membersession.StepTested, membersession.StepPushed, membersession.StepStored, membersession.StepAsked, membersession.StepEnded} {
		for _, reopen := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/%v", step, reopen), func(t *testing.T) {
				d := newDoneProject(t)
				d.takes(1, "build", "report")
				d.open("claude-code")
				d.ready("build", "\nOutputs: report", onBranch)
				d.works()
				stopped := false
				t.Cleanup(cmd.SetMemberStop(func(s membersession.Step) error {
					if s == step && !stopped {
						stopped = true
						return stop
					}
					return nil
				}))
				if text, failed := d.done(); !failed || text != "Call done again. If it fails again, show the user the cause:\n  closed" {
					t.Fatalf("failed is %v: %s", failed, text)
				}
				if reopen {
					d.open("claude-code")
					text, failed := d.take()
					pushed := step != membersession.StepChecked && step != membersession.StepMerged && step != membersession.StepTested
					if failed || strings.Contains(text, "Then call done: the work of this workflow is finished.") != pushed {
						t.Fatalf("failed is %v: %s", failed, text)
					}
				}
				d.ends("Pushed to " + memberBranch + ".\nStored: report.\n" + thenTake)
				d.has("artifacts report", "findings bases", "next-session", `end {"state":"succeeded"}`)
				if d.pushes != 1 {
					t.Errorf("%d pushes", d.pushes)
				}
			})
		}
	}
}

// TestALostAnswerOfDone loses the answer of a call: a POST of an output that got through is
// not sent again.
func TestALostAnswerOfDone(t *testing.T) {
	needsNode(t)
	for name, sent := range map[string][]string{
		"next-session": {"artifacts report", "findings bases", "next-session", "next-session", `end {"state":"succeeded"}`},
		"end":          {"artifacts report", "findings bases", "next-session", `end {"state":"succeeded"}`, `end {"state":"succeeded"}`},
		"artifacts":    {"artifacts report", "findings bases", "next-session", `end {"state":"succeeded"}`},
	} {
		t.Run(name, func(t *testing.T) {
			d := newDoneProject(t)
			d.takes(1, "build", "report")
			d.open("claude-code")
			d.ready("build", "\nOutputs: report", onBranch)
			d.works()
			d.lost[name] = true
			d.ends("Pushed to " + memberBranch + ".\nStored: report.\n" + thenTake)
			d.has(sent...)
		})
	}
}

// TestAPushIsRefused returns the refusal as it is. Nothing after it runs, and the next done
// starts with the checks.
func TestAPushIsRefused(t *testing.T) {
	needsNode(t)
	d := newDoneProject(t)
	d.takes(1, "build", "report")
	d.open("claude-code")
	d.ready("build", "\nOutputs: report", onBranch)
	d.works()
	d.refusal = errors.New("Nothing pushed. Not in the plan: a.txt.")
	d.returns("Nothing pushed. Not in the plan: a.txt.")
	d.has()
	d.refusal = nil
	d.ends("Pushed to " + memberBranch + ".\nStored: report.\n" + thenTake)
	wantFile(t, filepath.Join(d.root, ".qory", "artifacts", "checks"), strings.Repeat("hooks/end-gate.cjs\ncleared\n", 2))
}

// TestAnOutputIsNotValid returns what is wrong with an output before the push.
func TestAnOutputIsNotValid(t *testing.T) {
	needsNode(t)
	d := newDoneProject(t)
	d.takes(1, "build", "report")
	d.open("claude-code")
	d.ready("build", "\nOutputs: report", onBranch)
	d.works()
	writeFile(t, filepath.Join(d.root, ".qory", "outbox", "report", "report.json"), `{}`)
	text, failed := d.done()
	if !failed || !strings.Contains(text, "report") || !strings.HasSuffix(text, "\nThen call done again.") || strings.Contains(text, "qory run") {
		t.Errorf("failed is %v: %s", failed, text)
	}
	if d.has(); d.pushes != 0 {
		t.Errorf("%d pushes", d.pushes)
	}
}

// TestTheFullSuiteIsRed returns the end of a red suite and pushes nothing; the next done, on a
// commit that fixes it, goes on. A green commit is not tested again.
func TestTheFullSuiteIsRed(t *testing.T) {
	needsNode(t)
	t.Cleanup(cmd.SetFullSuite(true))
	d := newDoneProject(t)
	d.head = d.colleague("main", "qory.yaml", "commands:\n  test: sh test.sh\n", "test.sh", "echo ran >> '"+filepath.Join(tempDir(t), "runs")+"'; echo broken; exit 1\n")
	raised := ""
	d.Reply(http.MethodGet, runPath+"/findings", membertest.Reply{Of: func(membertest.Request) membertest.Reply {
		return ok(200, `{"bases":[],"findings":[`+raised+`]}`)
	}})
	d.serve("findings", func(r membertest.Request) (string, membertest.Reply) {
		var body struct{ Events []map[string]any }
		if err := json.Unmarshal(r.Body, &body); err != nil || len(body.Events) != 1 {
			t.Errorf("the findings: %v\n%s", err, r.Body)
			return "", ok(400, `{"error":"invalid"}`)
		}
		e := body.Events[0]
		created, open := `{"ref":"r1","id":"f1"}`, 1
		if e["kind"] != "raise" {
			created = ""
		}
		if e["kind"] == "repeat" {
			return "repeat", ok(200, `{"created":[],"open_blocking":[{"stage":"st_8w3k0q9t2v","count":1}]}`)
		}
		if e["kind"] == "close_fixed" {
			open = 0
		}
		e["id"], e["state"], e["disputed"], e["events"] = "f1", "open", false, []any{map[string]any{
			"kind": "raised", "round": 1, "stage": e["stage"], "actor": map[string]any{"kind": "qory", "name": "suite"}}}
		kind := fmt.Sprint(e["kind"])
		delete(e, "kind")
		delete(e, "by")
		delete(e, "ref")
		b, _ := json.Marshal(e)
		raised = string(b)
		return kind, ok(200, fmt.Sprintf(`{"created":[%s],"open_blocking":[{"stage":"st_8w3k0q9t2v","count":%d}]}`, created, open))
	})
	d.takes(1, "build", "report")
	d.open("claude-code")
	d.ready("build", "\nOutputs: report", onBranch)
	d.works()
	text, failed := d.done()
	if !failed || !strings.HasSuffix(text, "\nThe full suite failed: its command exited with status 1.\n"+suiteFix+"\nbroken") {
		t.Fatalf("failed is %v: %s", failed, text)
	}
	if text, failed = d.done(); !failed || !strings.HasSuffix(text, "\n"+suiteFix+"\nbroken") {
		t.Errorf("without a new commit, failed is %v: %s", failed, text)
	}
	if d.has("findings raise", "verdict changes-requested", "findings repeat"); d.pushes != 0 {
		t.Errorf("%d pushes", d.pushes)
	}
	writeFile(t, filepath.Join(d.root, "test.sh"), "echo fine\n")
	runGit(t, d.root, "commit", "--quiet", "-a", "-m", "fix")
	d.ends("Pushed to " + memberBranch + ".\nStored: report.\n" + thenTake)
	d.has("findings raise", "verdict changes-requested", "findings repeat", "findings close_fixed", "verdict passed", "artifacts report", "next-session", `end {"state":"succeeded"}`)
}

// TestTwoDonesAtOnce refuses the second, and a take, while the first runs.
func TestTwoDonesAtOnce(t *testing.T) {
	needsNode(t)
	d := newDoneProject(t)
	d.takes(1, "build", "report")
	d.open("claude-code")
	d.ready("build", "\nOutputs: report", onBranch)
	d.works()
	goOn := make(chan struct{})
	t.Cleanup(cmd.SetMemberStop(func(s membersession.Step) error {
		if s == membersession.StepChecked {
			<-goOn
		}
		return nil
	}))
	if text, failed := d.p.call("done", `{}`); failed {
		t.Fatal(text)
	}
	other := "Call get_result until it ends, then try again: other work still runs."
	d.p.fails("done", `{}`, other)
	d.p.fails("take", take341, other)
	close(goOn)
	if text, failed := d.result(); failed {
		t.Fatal(text)
	}
	if d.has("artifacts report", "findings bases", "next-session", `end {"state":"succeeded"}`); d.pushes != 1 {
		t.Errorf("%d pushes", d.pushes)
	}
}

// TestAGreenSuiteIsNotRunAgain closes the program after a green suite: the next done, on the same
// commit, goes on without it.
func TestAGreenSuiteIsNotRunAgain(t *testing.T) {
	needsNode(t)
	t.Cleanup(cmd.SetFullSuite(true))
	d := newDoneProject(t)
	ran := filepath.Join(tempDir(t), "ran")
	d.head = d.colleague("main", "qory.yaml", "commands:\n  test: sh test.sh\n", "test.sh", "echo ran >> '"+ran+"'\n")
	d.takes(1, "build", "report")
	d.open("claude-code")
	d.ready("build", "\nOutputs: report", onBranch)
	d.works()
	stopped := false
	t.Cleanup(cmd.SetMemberStop(func(s membersession.Step) error {
		if s == membersession.StepTested && !stopped {
			stopped = true
			return errors.New("closed")
		}
		return nil
	}))
	if text, failed := d.done(); !failed {
		t.Fatal(text)
	}
	d.open("claude-code")
	d.ready("build", "\nOutputs: report", onBranch)
	d.ends("Pushed to " + memberBranch + ".\nStored: report.\n" + thenTake)
	wantFile(t, ran, "ran\n")
}

// TestTheEndOfTheProgramStopsDone ends the program, and hands the work item back, while the end
// check runs: neither waits for it, and done goes on in the next program.
func TestTheEndOfTheProgramStopsDone(t *testing.T) {
	needsNode(t)
	d := newDoneProject(t)
	d.takes(1, "build", "report")
	d.open("claude-code")
	d.ready("build", "\nOutputs: report", onBranch)
	d.works()
	d.problem("wait")
	checks := filepath.Join(d.root, ".qory", "artifacts", "checks")
	started := func() {
		t.Helper()
		if text, failed := d.p.call("done", `{}`); failed {
			t.Fatal(text)
		}
		for range 200 {
			if _, err := os.Stat(checks); err == nil {
				return
			}
			time.Sleep(50 * time.Millisecond)
		}
		t.Fatal("the end check did not start")
	}
	start := time.Now()
	started()
	d.open("claude-code")
	if err := errors.Join(os.Remove(checks), os.Remove(filepath.Join(d.root, ".qory", "artifacts", "problem"))); err != nil {
		t.Fatal(err)
	}
	d.ready("build", "\nOutputs: report", onBranch)
	d.has()
	d.next = nextSession(2, "shape")
	d.ends("Pushed to " + memberBranch + ".\nStored: report.\n" + thenTake)

	d.takes(2, "shape", "report")
	d.ready("shape", "\nOutputs: report", onBranch)
	sent := len(d.sent)
	d.problem("wait")
	if err := os.Remove(checks); err != nil {
		t.Fatal(err)
	}
	started()
	d.Reply(http.MethodPost, "/v1/work-items/wi_8Kx2mQ4vT9/hand-back", ok(204, ""))
	if text, failed := d.p.call("hand_back", `{}`); failed {
		t.Error(text)
	}
	if took := time.Since(start); took > 50*time.Second || len(d.sent) != sent {
		t.Errorf("it took %v, and the run sent %q", took, d.sent[sent:])
	}
}

// TestTheWorkItemIsFreed has another member free the work item in the first session of a run or a later
// one: before done, which then says so and leaves the work alone, and while the suite runs. Without an
// answer nothing is pushed either.
func TestTheWorkItemIsFreed(t *testing.T) {
	needsNode(t)
	freed, away := ok(http.StatusConflict, `{"error":"run_ended"}`), membertest.Reply{Lost: true}
	for _, session := range []int{1, 2} {
		for _, tt := range []struct {
			name  string
			ended membertest.Reply
			// asks is how often the run goes on.
			asks int
			text string
		}{
			{"before", freed, 0, workEnded},
			{"at the suite", freed, 1, workEnded},
			{"away before", away, 0, "Check that "},
			{"away at the suite", away, 1, "Check that "},
		} {
			t.Run(fmt.Sprintf("%s in session %d", tt.name, session), func(t *testing.T) {
				d := newDoneProject(t)
				d.pushesForReal()
				ran := d.hasSuite("true")
				d.takes(1, "build")
				d.open("claude-code")
				d.ready("build", "", onBranch)
				if session == 2 {
					d.commits("first\n")
					d.next = nextSession(2, "build")
					d.ends("Pushed to " + memberBranch + ".\n" + thenTake)
					d.takes(2, "build")
					d.ready("build", "", onBranch)
				}
				_ = os.Remove(ran)
				pushed, head := d.server(), d.commit("HEAD")
				writeFile(t, filepath.Join(d.root, "app.txt"), "work\n")
				d.sent, d.asks, d.ended = nil, 0, tt.ended
				d.goesOn = func(ask int) bool { return ask <= tt.asks }
				if text, failed := d.done(); !failed || !strings.HasPrefix(text, tt.text) || tt.text != workEnded && !strings.Contains(text, " is reachable, then call done again: ") {
					t.Errorf("failed is %v: %s", failed, text)
				}
				// The suite posts its base.
				if d.has([]string{"findings bases"}[:tt.asks]...); d.server() != pushed {
					t.Errorf("the server has %q, want %q", d.server(), pushed)
				}
				_, err := os.Stat(ran)
				if left := gitIn(t, d.root, "status", "--porcelain"); tt.asks == 0 && (err == nil || d.commit("HEAD") != head || left != " M app.txt\n") {
					t.Errorf("the suite ran: %v, and the checkout has %q at %s", err == nil, left, d.commit("HEAD"))
				}
				if tt.asks == 1 && err != nil {
					t.Error("the suite did not run")
				}
			})
		}
	}
}

// TestAFreedWorkItemIsHandedBack has the member hand back a work item that another member freed. One
// whose run ended by done is still the member's.
func TestAFreedWorkItemIsHandedBack(t *testing.T) {
	needsNode(t)
	for _, freed := range []bool{true, false} {
		d := newDoneProject(t)
		d.takes(1, "build")
		d.open("claude-code")
		d.ready("build", "", onBranch)
		want := "Nothing to hand back: work item 341 is no longer yours."
		if !freed {
			d.works()
			d.ends("Pushed to " + memberBranch + ".\n" + thenTake)
			want = "Work item 341 is handed back."
		}
		d.goesOn, d.ended = func(int) bool { return false }, ok(http.StatusConflict, `{"error":"run_ended"}`)
		d.Reply(http.MethodPost, handBackPath, ok(http.StatusNoContent, ""))
		d.p.want("hand_back", `{}`, want)
		// The member may have it on another computer, whose run a hand back would end.
		if sent := len(d.Requests(http.MethodPost, handBackPath)) > 0; sent == freed {
			t.Errorf("freed is %v, and the hand back is sent: %v", freed, sent)
		}
		d.p.want("hand_back", `{}`, "Nothing to hand back: this folder has no work item.")
	}
}

// TestTakeEndsTheRun closes the program after the answer that ends the run, before the end is
// sent: take sends it. The next run then starts without the one before.
func TestTakeEndsTheRun(t *testing.T) {
	needsNode(t)
	d := newDoneProject(t)
	d.takes(1, "build", "report")
	d.open("claude-code")
	d.ready("build", "\nOutputs: report", onBranch)
	d.works()
	t.Cleanup(cmd.SetMemberStop(func(s membersession.Step) error {
		if s == membersession.StepAsked {
			return errors.New("closed")
		}
		return nil
	}))
	if text, failed := d.done(); !failed {
		t.Fatal(text)
	}
	d.open("claude-code")
	change := d.change
	d.change = func(run, documents map[string]any) {
		change(run, documents)
		run["next_session"] = map[string]any{"next": "end"}
	}
	d.takes(1, "build", "report")
	ended := answer(t, "nothing-due")
	d.Reply(http.MethodPost, takePath, append([]membertest.Reply{d.taken}, ended)...)
	d.p.want("take", take341, "Work item 341 is yours: https://control.example.com/work-items/wi_8Kx2mQ4vT9\nStage: Build, round 1 of 3\nNothing to do now: the stage is done.")
	d.has("artifacts report", "findings bases", "next-session", `end {"state":"succeeded"}`)
	d.p.fails("done", `{}`, workEnded)
}

// TestAReviewIsNotTaken refuses the review of a run that is not shared: no session of it pushed.
func TestAReviewIsNotTaken(t *testing.T) {
	d := newDoneProject(t)
	change := d.change
	d.change = func(run, documents map[string]any) {
		change(run, documents)
		delete(documents, "shared_run")
	}
	d.takes(1, "review")
	d.open("claude-code")
	if text, failed := d.take(); !failed || text != "Hand it back, so that a machine goes on: this review does not run on your computer yet." {
		t.Errorf("failed is %v: %s", failed, text)
	}
}

// TestTheMergeWithTheConflictsIsOpened opens it once, and the inputs have its start.
func TestTheMergeWithTheConflictsIsOpened(t *testing.T) {
	d := newDoneProject(t)
	start := strings.Repeat("d", 40)
	opened := 0
	t.Cleanup(cmd.SetMemberPusher(cmd.TestPusher{
		Push:       func(string, string) (string, error) { return "", nil },
		OpenMerge:  func(string, string) (bool, error) { opened++; return true, nil },
		MergeStart: func() string { return start },
	}))
	d.takes(2, "resolve-conflicts")
	d.open("claude-code")
	for range 2 {
		has(t, d.ready("resolve-conflicts", "", onBranch), map[string]any{"merge_start": start})
	}
	if opened != 1 {
		t.Errorf("the merge is opened %d times", opened)
	}
}

// TestTheChecksRunBeforeVerify runs the locked steps once before the session, and the inputs
// have their results.
func TestTheChecksRunBeforeVerify(t *testing.T) {
	d := newDoneProject(t)
	t.Cleanup(cmd.SetPlainStepClones())
	ran := filepath.Join(tempDir(t), "ran")
	lock := fmt.Sprintf(`{"criteria": {"version": 1}, "step_manifest": {"steps": [{"id": "a", "command": "echo ran >> '%s'; exit 1", "result_file": "out/a.json", "minutes": 5, "read_only": []}]}}`, ran)
	sum := sha256.Sum256([]byte(lock))
	version := func(typ, id, workflow string, files ...any) any {
		return map[string]any{"type": typ, "name": "main", "stage_id": nil, "approved_version": id, "newest_version": 1, "changed_after_approval": false,
			"versions": []any{map[string]any{"id": id, "number": 1, "stage_id": nil, "at": "2026-11-02T09:00:00Z", "cancelled": false, "withdrawn": false, "note": nil,
				"writer": map[string]any{"kind": "run", "run_id": "r1", "workflow": workflow}, "files": append([]any{}, files...), "approvals": []any{}}}}
	}
	d.others = []any{version("check-criteria", "av_cr", "write-criteria"),
		version("check-lock", "av_lk", "write-checks", map[string]any{"filename": "check-lock.json", "content_type": "application/json", "size": len(lock), "sha256": hex.EncodeToString(sum[:])})}
	d.Reply(http.MethodGet, runPath+"/artifacts/av_lk/files/check-lock.json", ok(200, lock))
	t.Cleanup(func() {
		// The results are read-only.
		_ = filepath.WalkDir(d.cache(), func(path string, e fs.DirEntry, _ error) error {
			if e != nil && e.IsDir() {
				return os.Chmod(path, 0o700)
			}
			return nil
		})
	})
	d.takes(1, "verify")
	d.open("claude-code")
	for range 2 {
		text, failed := d.take()
		log := filepath.Join(d.cache(), "steps", "steps.log")
		if failed || !strings.Contains(text, "\nOutput of the checks: ") {
			t.Fatalf("failed is %v: %s\n%s", failed, text, log)
		}
		results, _ := d.inputs()["step_results"].(string)
		if b, err := os.ReadFile(filepath.Join(results, "first", "a", "result.json")); err != nil {
			t.Errorf("%v\n%s", err, b)
		}
	}
	if got, err := os.ReadFile(ran); string(got) != "ran\n" {
		b, _ := os.ReadFile(filepath.Join(d.cache(), "steps", "steps.log"))
		t.Errorf("the step wrote %q, %v\n%s", got, err, b)
	}
}

// pushesForReal has the project push with qory's push, in workflows with a plan whose check
// refuses the file outside.txt.
func (d *doneProject) pushesForReal() {
	d.t.Helper()
	d.takesPushes()
	change := d.change
	d.change = func(run, documents map[string]any) {
		change(run, documents)
		workflows := documents["harness"].(map[string]any)["harness"].(map[string]any)["workflows"].(map[string]any)
		for _, name := range []string{"build", "shape", "resolve-conflicts"} {
			workflows[name].(map[string]any)["plan"] = "change-plan"
		}
	}
}

// takesPushes is [doneProject.pushesForReal] without the plan in the workflows.
func (d *doneProject) takesPushes() {
	d.t.Helper()
	d.realPush()
	runGit(d.t, d.bare("acme/app"), "config", "http.receivepack", "true")
	work := filepath.Join(tempDir(d.t), "core")
	runGit(d.t, tempDir(d.t), "clone", "--quiet", d.bare("example-org/core"), work)
	writeFile(d.t, filepath.Join(work, "qory-module.yaml"), "apiVersion: qory.dev/v1alpha1\nname: core\nscope_checks:\n  change-plan: [checks/scope.sh]\n")
	writeFile(d.t, filepath.Join(work, "checks", "scope.sh"), "#!/bin/sh\ntest \"$1\" != --folder || shift 2\ntest ! -f \"$2/outside.txt\" || { echo outside.txt; exit 1; }\n")
	if err := os.Chmod(filepath.Join(work, "checks", "scope.sh"), 0o755); err != nil {
		d.t.Fatal(err)
	}
	runGit(d.t, work, "add", "-A")
	runGit(d.t, work, "-c", "user.name=Example", "-c", "user.email=example@example.com", "commit", "--quiet", "-m", "a scope check")
	runGit(d.t, work, "push", "--quiet", "origin", "HEAD")
	d.serve("pushed-commits", func(r membertest.Request) (string, membertest.Reply) {
		var body struct {
			Commits []struct{ Commit string } `json:"repositories"`
		}
		if err := json.Unmarshal(r.Body, &body); err != nil || len(body.Commits) != 1 {
			d.t.Errorf("the report of a push: %v\n%s", err, r.Body)
			return "", ok(400, `{"error":"invalid"}`)
		}
		d.pushed = append(d.pushed, body.Commits[0].Commit)
		return r.Query.Get("session"), ok(204, "")
	})
}

// commit is the commit of rev in the checkout.
func (d *doneProject) commit(rev string) string {
	d.t.Helper()
	return strings.TrimSpace(gitIn(d.t, d.root, "rev-parse", rev))
}

// asksWith checks what the last next-session request says of the base.
func (d *doneProject) asksWith(base, version string) {
	d.t.Helper()
	if d.asked["base"] != base || d.asked["base_version"] != version {
		d.t.Errorf("the request has the base %v at %v, want %s at %s", d.asked["base"], d.asked["base_version"], base, version)
	}
}

// startsAt checks where the inputs say that the session starts and that its branch meets the base.
func (d *doneProject) startsAt(inputs map[string]any, commit, base string) {
	d.t.Helper()
	has(d.t, inputs, map[string]any{"start_commits": []any{map[string]any{"path": d.root, "commit": commit}}})
	if got, _ := inputs["branch_base"].(map[string]any); got["commit"] != base {
		d.t.Errorf("the branch meets its base at %v, want %s", got["commit"], base)
	}
}

// TestAMembersRunIsPushed is a run with qory's push: after a check that refuses the work, and again
// after a report that did not get through. The base is merged before the first workflow and before
// the push, which has both merges.
func TestAMembersRunIsPushed(t *testing.T) {
	needsNode(t)
	d := newDoneProject(t)
	d.pushesForReal()
	first := d.colleague("main", "base.txt", "1\n")
	d.takes(1, "build", "report")
	d.open("claude-code")
	d.startsAt(d.ready("build", "\nOutputs: report", onBranch), d.commit("HEAD"), first)
	if d.commit("HEAD^2") != first {
		t.Error("the base is not merged before the first workflow")
	}
	if d.has(); d.server() != "" {
		t.Error("the merge is pushed before the first workflow")
	}

	d.works()
	writeFile(t, filepath.Join(d.root, "outside.txt"), "x\n")
	d.returns("Nothing pushed. Not in the plan:\n  outside.txt")
	runGit(t, d.root, "rm", "--quiet", "outside.txt")
	runGit(t, d.root, "commit", "--quiet", "-m", "take it out")

	second := d.colleague("main", "base.txt", "2\n")
	d.refused["pushed-commits"] = true
	d.next = nextSession(2, "shape")
	if text, failed := d.done(); !failed || !strings.HasPrefix(text, "Call done again. If it fails again, show the user the cause:\n  ") {
		t.Fatalf("failed is %v: %s", failed, text)
	}
	d.ends("Pushed to " + memberBranch + ".\nStored: report.\n" + thenTake)
	d.asksWith("merged", second)
	d.has("pushed-commits refused", "pushed-commits 1", "artifacts report", "findings bases", "next-session")
	if at := strings.TrimSpace(gitIn(t, d.bare("acme/app"), "rev-parse", memberBranch)); at != d.commit("HEAD") || d.pushed[len(d.pushed)-1] != at {
		t.Errorf("the server has %s, and the reports are %v", at, d.pushed)
	}

	d.takes(2, "shape", "report")
	d.startsAt(d.ready("shape", "\nOutputs: report", onBranch), d.commit("HEAD"), second)
	d.reports("Shaped.")
	d.next = `{"next":"end"}`
	d.ends("Stored: report.\n" + thenTake)
	d.asksWith("current", second)
}

// TestTheConflictOfAPush is a push whose work conflicts with the base: the next workflow has the
// merge open, and the one after it nothing of it.
func TestTheConflictOfAPush(t *testing.T) {
	needsNode(t)
	d := newDoneProject(t)
	d.pushesForReal()
	d.takes(1, "build")
	d.open("claude-code")
	d.ready("build", "", onBranch)
	writeFile(t, filepath.Join(d.root, "app.txt"), "work\n")
	base := d.colleague("main", "app.txt", "base\n")
	d.next = nextSession(2, "resolve-conflicts")
	d.ends("Pushed to " + memberBranch + ". It conflicts with main in: app.txt.\n" + thenTake)
	d.asksWith("conflicted", base)

	d.takes(2, "resolve-conflicts")
	inputs := d.ready("resolve-conflicts", "", onBranch)
	d.startsAt(inputs, d.commit("HEAD"), d.head)
	has(t, inputs, map[string]any{"merge_start": d.commit("refs/qory/merge-start")})
	if d.commit("MERGE_HEAD") != base {
		t.Error("the merge is not open")
	}
	d.returns("Nothing pushed. These files are still in conflict: app.txt.")
	writeFile(t, filepath.Join(d.root, "app.txt"), "both\n")
	d.next = nextSession(3, "shape")
	d.ends("Pushed to " + memberBranch + ".\n" + thenTake)
	d.asksWith("current", base)

	d.takes(3, "shape")
	inputs = d.ready("shape", "", onBranch)
	d.startsAt(inputs, d.commit("HEAD"), base)
	has(t, inputs, map[string]any{"merge_start": nil})
}

// TestOnlyAnEndedRunIsOver has the refusals of done: the run is over after run_ended, and after a
// 404 to the findings alone.
func TestOnlyAnEndedRunIsOver(t *testing.T) {
	needsNode(t)
	const unknown = "Call done again. If it fails again, show the user the cause:\n  " + noRun
	notFound := ok(http.StatusNotFound, `{"error":"not_found"}`)
	for _, tt := range []struct{ name, text string }{{"artifacts", unknown}, {"next-session", unknown}, {"findings", workEnded}} {
		t.Run(tt.name, func(t *testing.T) {
			d := newDoneProject(t)
			d.takes(1, "build", "report")
			d.open("claude-code")
			d.ready("build", "\nOutputs: report", onBranch)
			d.works()
			d.Reply(http.MethodPost, runPath+"/"+tt.name, notFound)
			d.returns(tt.text)
		})
	}
}

// commits makes a commit with content in app.txt in the checkout, and returns its id.
func (d *doneProject) commits(content string) string {
	d.t.Helper()
	writeFile(d.t, filepath.Join(d.root, "app.txt"), content)
	runGit(d.t, d.root, "commit", "--quiet", "-a", "-m", strings.TrimSpace(content))
	return d.commit("HEAD")
}

// server is the commit of the work item's branch at the server, "" for none.
func (d *doneProject) server() string {
	d.t.Helper()
	return strings.TrimSpace(gitIn(d.t, d.bare("acme/app"), "for-each-ref", "--format=%(objectname)", "refs/heads/"+memberBranch))
}

// onceAt runs f at the first stop at step.
func (d *doneProject) onceAt(step membersession.Step, f func()) {
	d.t.Helper()
	d.t.Cleanup(cmd.SetMemberStop(func(s membersession.Step) error {
		if s == step && f != nil {
			f()
			f = nil
		}
		return nil
	}))
}

// hasSuite gives the project a full suite, the script test, whose runs write the content of
// app.txt to the file that it returns.
func (d *doneProject) hasSuite(test string) (ran string) {
	d.t.Helper()
	d.t.Cleanup(cmd.SetFullSuite(true))
	ran = filepath.Join(tempDir(d.t), "ran")
	d.head = d.colleague("main", "qory.yaml", "commands:\n  test: sh test.sh\n", "test.sh", "cat app.txt >> '"+ran+"'; "+test+"\n")
	return ran
}

// TestACommitDuringDone is one after the checks: it is not pushed, and the next done checks it.
func TestACommitDuringDone(t *testing.T) {
	needsNode(t)
	d := newDoneProject(t)
	d.pushesForReal()
	ran := d.hasSuite("! grep -q broken app.txt")
	d.takes(1, "build", "report")
	d.open("claude-code")
	d.ready("build", "\nOutputs: report", onBranch)
	d.works()
	d.onceAt(membersession.StepTested, func() { d.commits("broken\n") })
	d.returns("Nothing pushed. Call done again: the branch has another commit since the checks.")
	if at := d.server(); at != "" {
		t.Errorf("the server has %s", at)
	}
	if text, failed := d.done(); !failed || !strings.HasPrefix(text, "the full suite failed on "+d.commit("HEAD")[:12]) {
		t.Errorf("failed is %v: %s", failed, text)
	}
	wantFile(t, ran, "work\nbroken\n")
}

// TestTheReportOfAMergeIsRefused: the version of the work is still the commit before the merge of
// the base, and the suite of the merge does not run again.
func TestTheReportOfAMergeIsRefused(t *testing.T) {
	needsNode(t)
	d := newDoneProject(t)
	d.pushesForReal()
	ran := d.hasSuite("true")
	d.takes(1, "build", "report")
	d.open("claude-code")
	d.ready("build", "\nOutputs: report", onBranch)
	d.works()
	work := d.commit("HEAD")
	base := d.colleague("main", "base.txt", "1\n")
	d.refused["pushed-commits"] = true
	if text, failed := d.done(); !failed {
		t.Fatalf("done returns %s", text)
	}
	d.ends("Pushed to " + memberBranch + ".\nStored: report.\n" + thenTake)
	d.asksWith("merged", base)
	if d.asked["draft_version"] != work || d.commit("HEAD^") != work {
		t.Errorf("the version is %v, want %s", d.asked["draft_version"], work)
	}
	wantFile(t, ran, "work\n")
}

// TestAnOlderQoryApiaryRefusesTheReport is one that takes no commits in the report of a push, at a
// done and at the take that pushes the merge of the base. The report goes out once it is updated.
func TestAnOlderQoryApiaryRefusesTheReport(t *testing.T) {
	needsNode(t)
	const cause = "Send 1 to 64 repositories, each with system, path, collection, write_path and a full commit id."
	refused := func(again string) string {
		return "Pushed to " + memberBranch + ", but Qory Apiary did not take the report. Ask an admin to update Qory Apiary, then " + again + ".\n  " + cause
	}
	older := ok(400, `{"error":"invalid_request","message":"`+cause+`"}`)
	var reported []string
	updated := func(r membertest.Request) (string, membertest.Reply) {
		var push struct {
			Repositories []struct{ Commit string }
		}
		if err := json.Unmarshal(r.Body, &push); err != nil {
			t.Error(err)
		}
		for _, p := range push.Repositories {
			reported = append(reported, p.Commit)
		}
		return "", ok(204, "")
	}
	wantReport := func(d *doneProject) {
		t.Helper()
		if want := []string{d.server()}; !slices.Equal(reported, want) {
			t.Errorf("the report has %v, want %v", reported, want)
		}
		reported = nil
	}

	d := newDoneProject(t)
	d.pushesForReal()
	d.takes(1, "build", "report")
	d.open("claude-code")
	d.ready("build", "\nOutputs: report", onBranch)
	d.works()
	d.Reply(http.MethodPost, runPath+"/pushed-commits", older)
	for range 2 {
		d.returns(refused("call done again"))
	}
	if d.server() != d.commit("HEAD") {
		t.Errorf("the server has %q", d.server())
	}
	d.serve("pushed-commits", updated)
	d.ends("Pushed to " + memberBranch + ".\nStored: report.\n" + thenTake)
	wantReport(d)

	d = newDoneProject(t)
	d.pushesForReal()
	d.colleague("main", "base.txt", "1\n")
	d.takes(1, "check")
	d.open("claude-code")
	d.Reply(http.MethodPost, runPath+"/pushed-commits", older)
	if text, failed := d.take(); !failed || text != refused("take it again") {
		t.Errorf("failed is %v: %s", failed, text)
	}
	d.serve("pushed-commits", updated)
	d.ready("check", "", onBranch)
	wantReport(d)
}

// TestADroppedCommit: qory merged the base at the start, the check refuses the agent's commit, and the
// agent goes back to the start. The next done tests the start and pushes it, and the request has it
// as the version.
func TestADroppedCommit(t *testing.T) {
	needsNode(t)
	d := newDoneProject(t)
	d.pushesForReal()
	ran := d.hasSuite("true")
	base := d.colleague("main", "base.txt", "1\n")
	d.takes(1, "build")
	d.open("claude-code")
	d.ready("build", "", onBranch)
	start := d.commit("HEAD")
	if d.commit("HEAD^2") != base {
		t.Fatal("the base is not merged before the first workflow")
	}
	writeFile(t, filepath.Join(d.root, "outside.txt"), "x\n")
	runGit(t, d.root, "add", "-A")
	d.commits("dropped\n")
	d.returns("Nothing pushed. Not in the plan:\n  outside.txt")
	// The merge is only here, but not what it brought.
	runGit(t, d.root, "reset", "--quiet", "--hard", "HEAD~2")
	d.returns("Bring commit " + base[:12] + " back into " + memberBranch + ", then call done again: the session started from it.")
	runGit(t, d.root, "reset", "--quiet", "--hard", start)
	d.ends("Pushed to " + memberBranch + ".\n" + thenTake)
	d.asksWith("merged", base)
	if d.asked["draft_version"] != start || d.server() != start {
		t.Errorf("the version is %v and the server has %s, want %s", d.asked["draft_version"], d.server(), start)
	}
	wantFile(t, ran, "one\n")
}

// TestACommitAfterThePush is one that the agent makes after a done whose output was refused: the next
// done checks and pushes it before it stores the output.
func TestACommitAfterThePush(t *testing.T) {
	needsNode(t)
	d := newDoneProject(t)
	d.pushesForReal()
	d.takes(1, "build", "report")
	d.open("claude-code")
	d.ready("build", "\nOutputs: report", onBranch)
	d.works()
	d.refused["artifacts"] = true
	if text, failed := d.done(); !failed {
		t.Fatalf("done returns %s", text)
	}
	pushed := d.server()
	writeFile(t, filepath.Join(d.root, "outside.txt"), "x\n")
	runGit(t, d.root, "add", "-A")
	d.commits("more\n")
	d.returns("Nothing pushed. Not in the plan:\n  outside.txt")
	if at := d.server(); at != pushed || len(d.stored) != 0 {
		t.Errorf("the server has %s, and the outputs are %v", at, d.stored)
	}
	runGit(t, d.root, "rm", "--quiet", "outside.txt")
	last := d.commits("less\n")
	d.ends("Pushed to " + memberBranch + ".\nStored: report.\n" + thenTake)
	if d.server() != last || d.asked["draft_version"] != last || !strings.Contains(d.stored[0].content, last) {
		t.Errorf("the server has %s, the version is %v, and the output %s, want %s", d.server(), d.asked["draft_version"], d.stored[0].content, last)
	}
}

// TestAnOutputOfTheCommitsBefore is one that qory fills from the push, of a run that adds no commit
// to the branch of an earlier one.
func TestAnOutputOfTheCommitsBefore(t *testing.T) {
	needsNode(t)
	d := newDoneProject(t)
	d.pushesForReal()
	before := d.colleague(memberBranch, "app.txt", "of the run before\n")
	d.takes(1, "build", "report")
	d.open("claude-code")
	d.ready("build", "\nOutputs: report", onBranch)
	d.at(memberBranch, before)
	d.reports("Done.")
	d.ends("Stored: report.\n" + thenTake)
	if len(d.stored) != 1 || !strings.Contains(d.stored[0].content, before) {
		t.Errorf("the outputs are %v, want one with %s", d.stored, before)
	}
}

// TestAnOutputWithNoCommit is one of a branch that has none: the session goes on without it.
func TestAnOutputWithNoCommit(t *testing.T) {
	needsNode(t)
	d := newDoneProject(t)
	d.pushesForReal()
	d.takes(1, "build", "report")
	d.open("claude-code")
	d.ready("build", "\nOutputs: report", onBranch)
	d.reports("Done.")
	d.ends("Not stored: report. The branch has no commit.\n" + thenTake)
	d.has("findings bases", "next-session", `end {"state":"succeeded"}`)
}

// TestAnOutputOfAnOpenChangeRequest is one that names the branch of a new change request, of a run
// that works on an open one: the answer says that it is not stored.
func TestAnOutputOfAnOpenChangeRequest(t *testing.T) {
	needsNode(t)
	d := newDoneProject(t)
	d.pushesForReal()
	flow := filepath.Join(tempDir(t), "flow")
	runGit(t, tempDir(t), "clone", "--quiet", d.bare(d.harness), flow)
	writeFile(t, filepath.Join(flow, "process.yaml"), strings.Replace(doneProcess, "commits: {type: array, x-qory-fill: pushed-commits}", "branch: {type: string, x-qory-fill: pushed-branch}", 1))
	runGit(t, flow, "commit", "--quiet", "-a", "-m", "Name the branch")
	runGit(t, flow, "push", "--quiet", "origin", "HEAD:main")
	d.colleague("fix", "app.txt", "of the change request\n")
	change := d.change
	d.change = func(run, documents map[string]any) {
		change(run, documents)
		documents["change_requests"] = []any{map[string]any{"collection": "R_1001", "ref": "!7", "write_path": "fix", "why": "source"}}
		documents["must_understand"] = []any{"/change_requests"}
	}
	d.takes(1, "build", "report")
	d.open("claude-code")
	d.ready("build", "\nOutputs: report", "\nBranch: fix")
	d.works()
	d.ends("Pushed to fix.\nNot stored: report. The work is in a change request that was open before.\n" + thenTake)
}

// TestARunThatEndedAtItsSuite is one whose suite is red when Qory Apiary refuses the finding.
func TestARunThatEndedAtItsSuite(t *testing.T) {
	needsNode(t)
	d := newDoneProject(t)
	d.pushesForReal()
	d.hasSuite("false")
	d.takes(1, "build", "report")
	d.open("claude-code")
	d.ready("build", "\nOutputs: report", onBranch)
	d.works()
	d.Reply(http.MethodPost, runPath+"/findings", ok(http.StatusConflict, `{"error":"run_ended"}`))
	d.returns(workEnded)
}

// TestTheStartOfASessionIsGone is a checkout on the right branch, on which the agent amended the
// commit that the session started from.
func TestTheStartOfASessionIsGone(t *testing.T) {
	needsNode(t)
	d := newDoneProject(t)
	d.pushesForReal()
	d.takes(1, "build", "report")
	d.open("claude-code")
	d.ready("build", "\nOutputs: report", onBranch)
	start := d.commit("HEAD")
	runGit(t, d.root, "commit", "--quiet", "--amend", "-m", "amended")
	d.reports("Done.")
	d.returns("Bring commit " + start[:12] + " back into " + memberBranch + ", then call done again: the session started from it.")
	runGit(t, d.root, "switch", "--quiet", "--detach", start)
	runGit(t, d.root, "branch", "--force", memberBranch, start)
	d.returns("Nothing pushed. Run git switch " + memberBranch + " first.")
}

// TestAnOutputThatIsNotStored is one that Qory Apiary refuses, and that the agent then deletes: the
// answer does not name it.
func TestAnOutputThatIsNotStored(t *testing.T) {
	needsNode(t)
	d := newDoneProject(t)
	d.pushesForReal()
	d.takes(1, "build", "report")
	d.open("claude-code")
	d.ready("build", "\nOutputs: report", onBranch)
	d.works()
	d.refused["artifacts"] = true
	if text, failed := d.done(); !failed {
		t.Fatalf("done returns %s", text)
	}
	if err := os.RemoveAll(filepath.Join(d.root, ".qory", "outbox", "report")); err != nil {
		t.Fatal(err)
	}
	d.ends("Pushed to " + memberBranch + ".\n" + thenTake)
}

// TestTheProgramsOfTheHarnessFindQory: the folder of qory is the last one of their PATH.
func TestTheProgramsOfTheHarnessFindQory(t *testing.T) {
	needsNode(t)
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	d := newDoneProject(t)
	d.pushesForReal()
	d.hasSuite("test \"${PATH##*:}\" = '" + filepath.Dir(self) + "'")
	d.takes(1, "build", "report")
	d.open("claude-code")
	d.ready("build", "\nOutputs: report", onBranch)
	d.works()
	d.ends("Pushed to " + memberBranch + ".\nStored: report.\n" + thenTake)
}

// TestACommitAfterTheOutputs is one that the agent makes after done stored the output and Qory Apiary
// refused the next request: the agent writes the output again, which then has the commit.
func TestACommitAfterTheOutputs(t *testing.T) {
	needsNode(t)
	d := newDoneProject(t)
	d.pushesForReal()
	d.takes(1, "build", "report")
	d.open("claude-code")
	d.ready("build", "\nOutputs: report", onBranch)
	d.works()
	d.refused["next-session"] = true
	if text, failed := d.done(); !failed || len(d.stored) != 1 {
		t.Fatalf("done returns %s, and the outputs are %v", text, d.stored)
	}
	pushed := d.server()
	last := d.commits("more\n")
	d.returns("Write report again in .qory/outbox, then call done again: the branch has a new commit since.")
	if at := d.server(); at != pushed {
		t.Errorf("the server has %s, want %s", at, pushed)
	}
	d.reports("Done again.")
	d.ends("Pushed to " + memberBranch + ".\nStored: report.\n" + thenTake)
	if len(d.stored) != 2 || !strings.Contains(d.stored[1].content, last) || d.asked["draft_version"] != last {
		t.Errorf("the outputs are %v, and the version is %v, want %s", d.stored, d.asked["draft_version"], last)
	}
}
