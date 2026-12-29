package cmd_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/qoryai/qory/cmd"
	"github.com/qoryai/qory/internal/member/membertest"
	"github.com/qoryai/qory/internal/membersession"
	"github.com/qoryai/qory/internal/proxygit/proxygittest"
)

// hookBase is a stack with a point at the start and at the end of its workflows, and hookStages is
// a stage with both workflows.
const (
	hookBase = `apiVersion: qory.dev/v1alpha1
name: software
modules:
  - name: core
    source: {git: %s, ref: main}
  - name: flow
    source: {git: %s, ref: main}
workflows:
  build:
    name: Build
    access: write
    hook_points:
      before-build: {at: start, kinds: [check, enrich]}
      after-build: {at: end, kinds: [check, review, enrich]}
  shape:
    name: Shape
    access: write
    hook_points:
      before-shape: {at: start, kinds: [check, enrich]}
      after-shape: {at: end, kinds: [check, review, enrich]}
extending:
  kinds: [agents, skills]
  hooks: {per_point: 5, per_workflow: 10, timeout: 10m}
`
	hookStages = `process:
  schema: qory.process/v1
  work_stage: st_8w3k0q9t2v
  stages:
    - id: st_8w3k0q9t2v
      name: Build
      sequence: [{workflow: build}, {workflow: shape}]
`
)

// hookProject is a [doneProject] whose harness is that of the target version, with hooks, on a
// Qory Apiary that keeps the findings.
type hookProject struct {
	*doneProject
	// runs is a file outside the checkout that the programs of the hooks write to.
	runs string
	// findings and bases are those of the run, as a read has them.
	findings []map[string]any
	bases    []any
}

// newHookProject has the entries of harness.hooks in hooks. files are files of the target version,
// a name and a content by turns, in which RUNS is the path of [hookProject.runs].
func newHookProject(t *testing.T, hooks string, files ...string) *hookProject {
	t.Helper()
	needsNode(t)
	h := &hookProject{doneProject: newDoneProject(t), runs: filepath.Join(tempDir(t), "runs")}
	h.harness = "example-org/software"
	h.git.Repository(t, "example-org/base", "main", map[string]string{
		"software/qory-stack.yaml": fmt.Sprintf(hookBase, h.git.URL("example-org/core"), h.git.URL(h.harness)),
	})
	h.git.Repository(t, h.harness, "main", map[string]string{
		"qory-module.yaml":                            "apiVersion: qory.dev/v1alpha1\nname: flow\n",
		"process.yaml":                                doneProcess + hookStages,
		"agents/licence-reviewer.md":                  "---\nname: licence-reviewer\ndescription: Review the licences.\nmodel: ${qory:light}\n---\n\nFollow ${qory:skills/workflow-shape}.\n",
		"skills/working-in-a-member-session/SKILL.md": memberSkill,
		"skills/workflow-build/SKILL.md":              workflowSkill("build"),
		"skills/workflow-shape/SKILL.md":              workflowSkill("shape"),
	})
	files = append(slices.Clone(files), "qory.yaml", "apiVersion: qory.dev/v1alpha1\nharness:\n  extends: {git: "+h.git.URL("example-org/base")+
		", ref: main, path: software}\n  target:\n    runtime: claude\n  tiers: {light: claude-haiku-5-5}\n  hooks:\n"+hooks)
	for i := 1; i < len(files); i += 2 {
		files[i] = strings.ReplaceAll(files[i], "RUNS", "'"+h.runs+"'")
	}
	h.ofProject = true
	h.head = h.colleague("main", files...)
	h.change = func(_, documents map[string]any) {
		documents["process"] = map[string]any{"id": "pr_6t2m9k4v0q", "stage": "st_8w3k0q9t2v"}
	}
	h.ledger()
	return h
}

// ledger keeps the findings that arrive. Each event goes into sent as "<kind> <problem or id>".
func (h *hookProject) ledger() {
	h.Reply(http.MethodGet, runPath+"/findings", membertest.Reply{Of: func(membertest.Request) membertest.Reply {
		b, err := json.Marshal(map[string]any{"bases": append([]any{}, h.bases...), "findings": append([]map[string]any{}, h.findings...)})
		if err != nil {
			h.t.Error(err)
		}
		return ok(200, string(b))
	}})
	h.serve("findings", func(r membertest.Request) (string, membertest.Reply) {
		var body struct {
			Bases  []any
			Events []map[string]any
		}
		if err := json.Unmarshal(r.Body, &body); err != nil {
			h.t.Errorf("the findings: %v\n%s", err, r.Body)
		}
		h.bases = append(h.bases, body.Bases...)
		if len(body.Events) == 0 {
			return "bases", ok(200, `{"created":[],"open_blocking":[]}`)
		}
		created, said := []any{}, []string{}
		for _, e := range body.Events {
			kind := fmt.Sprint(e["kind"])
			if kind != "raise" {
				said = append(said, kind+" "+fmt.Sprint(e["id"]))
				h.follows(kind, e)
				continue
			}
			said = append(said, fmt.Sprintf("raise %v %v", e["by"], e["severity"]))
			id := fmt.Sprintf("f%d", len(h.findings)+1)
			created = append(created, map[string]any{"ref": e["ref"], "id": id})
			e["id"], e["state"], e["disputed"], e["events"] = id, "open", false, []any{map[string]any{
				"kind": "raised", "round": 1, "stage": e["stage"], "actor": map[string]any{"kind": "qory", "name": e["by"]}}}
			for _, name := range []string{"kind", "by", "ref"} {
				delete(e, name)
			}
			h.findings = append(h.findings, e)
		}
		open := 0
		for _, f := range h.findings {
			if f["severity"] == "blocking" && f["state"] == "open" {
				open++
			}
		}
		b, err := json.Marshal(map[string]any{"created": created, "open_blocking": []any{map[string]any{"stage": "st_8w3k0q9t2v", "count": open}}})
		if err != nil {
			h.t.Error(err)
		}
		return strings.Join(said, ", "), ok(200, string(b))
	})
}

// follows adds the event e, a repeat or a close, to its finding.
func (h *hookProject) follows(kind string, e map[string]any) {
	i := slices.IndexFunc(h.findings, func(f map[string]any) bool { return f["id"] == e["id"] })
	if i < 0 {
		h.t.Errorf("%s of %v, which is no finding", kind, e["id"])
		return
	}
	stored := "repeated"
	if kind == "close_fixed" {
		stored = "closed_fixed"
		h.findings[i]["state"] = "fixed"
	}
	h.findings[i]["events"] = append(h.findings[i]["events"].([]any), map[string]any{
		"kind": stored, "round": 1, "stage": "st_8w3k0q9t2v", "actor": map[string]any{"kind": "qory", "name": e["by"]}})
}

const (
	checkAfterBuild = "    - {at: after-build, kind: check, run: scripts/check.sh --all}\n"
	agentAfterBuild = "    - {at: after-build, kind: review, agent: licence-reviewer}\n"
	checkFailed     = "The hook check.sh failed: it exited with status 3.\n"
	noLicence       = `{"severity":"blocking","quote":"left-pad","problem":"No licence.","fix":"Remove it.","proof":"broken rule: licences","point":"Remove left-pad."}`
	pushedAndStored = "Pushed to " + memberBranch + ".\nStored: report.\n" + thenTake
)

// starts takes the work item for the first workflow and commits the agent's work.
func (h *hookProject) starts() {
	h.t.Helper()
	h.takes(1, "build", "report")
	h.open("claude-code")
	h.ready("build", "\nOutputs: report", onBranch)
	h.works()
}

// wants checks the lines that the programs of the hooks wrote.
func (h *hookProject) wants(lines ...string) {
	h.t.Helper()
	b, _ := os.ReadFile(h.runs)
	if got := strings.TrimSuffix(string(b), "\n"); got != strings.Join(lines, "\n") {
		h.t.Errorf("the hooks wrote\n%s\nwant\n%s", got, strings.Join(lines, "\n"))
	}
}

// asks calls done, which must ask for the agent of the first hook, and returns the path of its
// report.
func (h *hookProject) asks() string {
	h.t.Helper()
	home, report := filepath.Join(h.cache(), "hook-home-1-0"), filepath.Join(h.root, ".qory", "runs", takenRun, "hooks", "1-0", "licence-reviewer.json")
	h.ends("Start a new agent for the hook licence-reviewer, on the model in its text if you can. Never do its work yourself. Tell it:" +
		"\n  Read this first and follow it: " + home + "/agents/licence-reviewer.md" +
		"\n  Inputs: " + home + "/inputs.json" +
		"\n  Review the work in " + h.root + " and write your report to " + report + "." +
		"\nWhen it has ended, call done again.")
	wantFile(h.t, home+"/agents/licence-reviewer.md", "---\ndescription: Review the licences.\nmodel: claude-haiku-5-5\nname: licence-reviewer\n---\n\nFollow "+
		home+"/skills/workflow-shape/SKILL.md.\n")
	has(h.t, h.hookInputs("1-0"), map[string]any{"session": 1, "hook_session": map[string]any{"report": report}})
	return report
}

// reviews calls done, which must ask for the agent of the hook at, <session>-<index>, and writes the
// report of that agent with findings.
func (h *hookProject) reviews(at, findings string) {
	h.t.Helper()
	if text, failed := h.done(); failed || !strings.HasPrefix(text, "Start a new agent for the hook licence-reviewer") {
		h.t.Fatalf("failed is %v: %s", failed, text)
	}
	writeFile(h.t, filepath.Join(h.ofAgent(at), "licence-reviewer.json"), `{"reviewer":"licence-reviewer","findings":[`+findings+`]}`)
}

// hookInputs is the member qory of the inputs of the agent of the hook at.
func (h *hookProject) hookInputs(at string) map[string]any {
	h.t.Helper()
	b, err := os.ReadFile(filepath.Join(h.cache(), "hook-home-"+at, "inputs.json"))
	if err != nil {
		h.t.Fatal(err)
	}
	var inputs struct{ Qory map[string]any }
	if err := json.Unmarshal(b, &inputs); err != nil {
		h.t.Fatal(err)
	}
	return inputs.Qory
}

// ofAgent is the folder of the report and the notes of the agent of the hook at.
func (h *hookProject) ofAgent(at string) string {
	return filepath.Join(h.root, ".qory", "runs", takenRun, "hooks", at)
}

// stopsOnce has the work stop once at the n-th hook that ended, with the posts as one more.
func stopsOnce(t *testing.T, n int) {
	t.Cleanup(cmd.SetMemberStop(func(s membersession.Step) error {
		if s == membersession.StepHooked {
			if n--; n == 0 {
				return errors.New("closed")
			}
		}
		return nil
	}))
}

// TestAHookAfterAMembersWorkflow runs the program of the target version on a copy of the commit.
// A red one is a finding and the verdict, and stops neither the push nor the outputs.
func TestAHookAfterAMembersWorkflow(t *testing.T) {
	t.Setenv("APP_ROOT", "")
	h := newHookProject(t, checkAfterBuild, "scripts/check.sh", "#!/bin/sh\necho \"check $*, $(cat app.txt)\" >> RUNS\n"+
		"echo changed > app.txt\necho new > new.txt\necho by its path > \"$APP_ROOT/app.txt\"\nexit 3\n")
	t.Setenv("APP_ROOT", h.root)
	h.starts()
	writeFile(t, filepath.Join(h.root, "scripts", "check.sh"), "#!/bin/sh\necho changed by the agent >> '"+h.runs+"'\n")
	runGit(t, h.root, "commit", "--quiet", "-a", "-m", "a weaker check")
	h.ends(checkFailed + pushedAndStored)
	h.wants("check --all, work")
	h.has("findings raise hook-0 blocking", "verdict changes-requested", "artifacts report", "next-session", `end {"state":"succeeded"}`)
	has(t, h.findings[0], map[string]any{"problem": "it exited with status 3", "point": strings.TrimSpace(checkFailed), "place": map[string]any{"quote": "scripts/check.sh --all"}})
	if status := gitIn(t, h.root, "status", "--porcelain"); status != "" || h.pushes != 1 {
		t.Errorf("%d pushes, and the checkout has\n%s", h.pushes, status)
	}
	wantFile(t, filepath.Join(h.root, "app.txt"), "work\n")
}

// TestAMembersAgentReadsARedHook has the last lines of the hook in the text of done, masked, also
// when the program was closed after the hook. The finding does not have them.
func TestAMembersAgentReadsARedHook(t *testing.T) {
	key := "ghp_" + strings.Repeat("aB3dE5fG7h", 3) + "aB3dE5"
	h := newHookProject(t, checkAfterBuild, "scripts/check.sh", "#!/bin/sh\necho first of all\nseq 1 300\necho 'the key is "+key+"'\necho broken in app.txt >&2\nexit 3\n")
	h.starts()
	stopsOnce(t, 1)
	if text, failed := h.done(); !failed || strings.Contains(text, key) {
		t.Fatalf("failed is %v: %s", failed, text)
	}
	text, failed := h.done()
	if failed || !strings.HasPrefix(text, checkFailed+"  ") || !strings.HasSuffix(text, "\n  300\n  the key is ***\n  broken in app.txt\n"+pushedAndStored) ||
		strings.Contains(text, "first of all") {
		t.Errorf("failed is %v: %s", failed, text)
	}
	if b, _ := json.Marshal(h.findings); len(h.findings) != 1 || strings.Contains(string(b), "broken in app.txt") {
		t.Errorf("the findings are %s", b)
	}
}

// TestTheBaseOfALocalMerge goes to the findings with the push of the merge, not before.
func TestTheBaseOfALocalMerge(t *testing.T) {
	needsNode(t)
	h := &hookProject{doneProject: newDoneProject(t)}
	h.pushesForReal()
	h.ledger()
	base := h.colleague("main", "base.txt", "1\n")
	h.takes(1, "build")
	h.open("claude-code")
	h.ready("build", "", onBranch)
	h.next = nextSession(2, "build")
	h.ends(thenTake)
	if h.commit("HEAD^2") != base || h.server() != "" || len(h.bases) != 0 {
		t.Errorf("the server has %q, and the bases are %v", h.server(), h.bases)
	}
	h.takes(2, "build", "report")
	h.ready("build", "\nOutputs: report", onBranch)
	h.works()
	h.ends(pushedAndStored)
	if b, _ := json.Marshal(h.bases); len(h.bases) != 1 || !strings.Contains(string(b), base) {
		t.Errorf("the bases are %s, want %s", b, base)
	}
}

// TestAGreenHookAfterAMembersWorkflow says nothing. It does not run again on its commit when the push
// is refused, and it runs on the commit after it: a red result there counts.
func TestAGreenHookAfterAMembersWorkflow(t *testing.T) {
	h := newHookProject(t, checkAfterBuild, "scripts/check.sh", "#!/bin/sh\necho \"ran on $(cat app.txt)\" >> RUNS\ngrep -q ^work app.txt || exit 3\n")
	h.starts()
	h.refusal = errors.New("Nothing pushed. Not in the plan: a.txt.")
	h.returns("Nothing pushed. Not in the plan: a.txt.")
	h.returns("Nothing pushed. Not in the plan: a.txt.")
	h.wants("ran on work")
	h.has("findings bases")
	h.refusal = nil
	writeFile(t, filepath.Join(h.root, "app.txt"), "more work\n")
	h.ends(checkFailed + pushedAndStored)
	h.wants("ran on work", "ran on more work")
	h.has("findings bases", "findings raise hook-0 blocking", "verdict changes-requested", "artifacts report", "next-session", `end {"state":"succeeded"}`)
}

// TestAFixAfterARedHookOfAMember closes the finding of the hook.
func TestAFixAfterARedHookOfAMember(t *testing.T) {
	h := newHookProject(t, checkAfterBuild, "scripts/check.sh", "#!/bin/sh\necho ran >> RUNS\ntest -e fix.txt || exit 3\n")
	h.starts()
	h.refusal = errors.New("Nothing pushed. Not in the plan: a.txt.")
	h.returns("Nothing pushed. Not in the plan: a.txt.")
	h.has("findings raise hook-0 blocking", "verdict changes-requested")
	h.refusal = nil
	writeFile(t, filepath.Join(h.root, "fix.txt"), "fix\n")
	h.ends(pushedAndStored)
	h.wants("ran", "ran")
	h.has("findings raise hook-0 blocking", "verdict changes-requested", "findings close_fixed f1", "verdict passed", "artifacts report", "next-session", `end {"state":"succeeded"}`)
}

// TestTheHooksOfAMemberFindTheDependencies that one install brought for all at the end of the session,
// in one copy: what a hook changed is undone before the next, but for what git ignores. A hook at the
// start has none.
func TestTheHooksOfAMemberFindTheDependencies(t *testing.T) {
	const look = "#!/bin/sh\necho \"$1: $(cat app.txt) $(ls) $(ls deps 2>/dev/null)\" | tr '\\n' ' ' >> RUNS\necho >> RUNS\n" +
		"[ $1 = first ] || echo by $1 > deps/$1\necho changed > app.txt\necho new > new.txt\n"
	h := newHookProject(t, "    - {at: before-build, kind: check, run: scripts/look.sh first}\n    - {at: after-build, kind: check, run: scripts/look.sh second}\n"+
		agentAfterBuild+"    - {at: after-build, kind: check, name: third, run: scripts/look.sh third}\n"+
		"commands:\n  install: echo installed >> RUNS && mkdir deps && touch deps/one && echo changed > app.txt && touch lock\n",
		"scripts/look.sh", look, ".gitignore", "deps\n", "app.txt", "start\n")
	h.starts()
	h.reviews("1-2", "")
	copies := func() []string {
		found, _ := filepath.Glob(filepath.Join(h.cache(), "qory-job-*"))
		return found
	}
	if len(copies()) != 1 {
		t.Errorf("the copies are %q, want one for the hooks after the agent", copies())
	}
	h.ends(pushedAndStored)
	h.wants("first: start app.txt qory.yaml scripts sub  ",
		"installed", "second: work app.txt deps qory.yaml scripts sub one ", "third: work app.txt deps qory.yaml scripts sub one second ")
	if len(copies()) != 0 {
		t.Errorf("the copies %q stay", copies())
	}
}

// TestAHookOfAMemberReadsQory as on a machine: it reads the outputs, the read targets and what else the
// session has in .qory, and changes nothing there. It does not find the harness that the member
// composed, with their sign-in, nor the calls of the agent's commands. Root can write what is
// read-only, so as root the hook only looks for a file with the permission to write, as it does always.
func TestAHookOfAMemberReadsQory(t *testing.T) {
	h := newHookProject(t, "    - {at: after-build, kind: check, name: one, run: scripts/look.sh}\n    - {at: after-build, kind: check, name: two, run: scripts/look.sh}\n",
		"scripts/look.sh", "#!/bin/sh\ncd .qory\nif [ $(id -u) != 0 ]; then\n"+
			"  echo changed 2>/dev/null > outbox/report/report.json\n  touch new outbox/new 2>/dev/null\nfi\n"+
			"echo $(find . ! -type l -perm -200) $(cat outbox/report/report.json repositories/acme/docs/README.md build/changes.json; git --no-optional-locks -C repositories/acme/docs status --porcelain) $(ls) >> RUNS\n")
	h.git.Repository(t, "acme/docs", "main", map[string]string{"README.md": "docs\n"})
	change := h.change
	h.change = func(run, documents map[string]any) {
		change(run, documents)
		documents["read_targets"] = []any{map[string]any{"collection": "R_2", "address": map[string]any{"system": proxygittest.Host, "path": "acme/docs"}}}
	}
	h.starts()
	writeFile(t, filepath.Join(h.root, ".qory", "build", "changes.json"), "changes\n")
	writeFile(t, filepath.Join(h.root, ".qory", "harness", "auth.json"), "a sign-in\n")
	h.ends(pushedAndStored)
	const saw = `{"text":"Done."}docs changes artifacts build outbox repositories`
	h.wants(saw, saw)
	wantFile(t, filepath.Join(h.root, ".qory", "build", "changes.json"), "changes\n")
	if copies, _ := filepath.Glob(filepath.Join(h.cache(), "qory-job-*")); len(copies) != 0 {
		t.Errorf("the copies %q stay", copies)
	}
}

// TestAHookOfAMemberChangesNothingInGit of its copy, as on a machine: the next hook finds nothing staged
// and no new setting, also at the start, and the copy goes.
func TestAHookOfAMemberChangesNothingInGit(t *testing.T) {
	h := newHookProject(t, "    - {at: before-build, kind: check, name: one, run: scripts/look.sh}\n    - {at: before-build, kind: check, name: two, run: scripts/look.sh}\n"+
		"    - {at: after-build, kind: check, name: three, run: scripts/look.sh}\n    - {at: after-build, kind: check, name: four, run: scripts/look.sh}\n"+
		"commands:\n  install: touch .git/by-install\n",
		"scripts/look.sh", "#!/bin/sh\necho \"staged $(git diff --cached --name-only), key $(git config example.key)$(ls .git/by-install 2>/dev/null)\" >> RUNS\n"+
			"echo changed > app.txt\ngit add -A 2>/dev/null\ngit config example.key changed 2>/dev/null\nexit 0\n")
	h.starts()
	h.ends(pushedAndStored)
	h.wants("staged , key ", "staged , key ", "staged , key .git/by-install", "staged , key .git/by-install")
	if copies, _ := filepath.Glob(filepath.Join(h.cache(), "qory-job-*")); len(copies) != 0 {
		t.Errorf("the copies %q stay", copies)
	}
}

// TestAnInstallThatFailsForTheHooksOfAMember makes each of them red, and none runs.
func TestAnInstallThatFailsForTheHooksOfAMember(t *testing.T) {
	h := newHookProject(t, checkAfterBuild+"    - {at: after-build, kind: check, name: other, run: scripts/check.sh}\n"+
		"commands:\n  install: echo installed >> RUNS && exit 7\n", "scripts/check.sh", "#!/bin/sh\necho ran >> RUNS\n")
	h.starts()
	h.ends("The hook check.sh failed: the install of the dependencies exited with status 7.\n" +
		"The hook other failed: the install of the dependencies exited with status 7.\n" + pushedAndStored)
	h.wants("installed")
	h.has("findings raise hook-0 blocking, raise hook-1 blocking", "verdict changes-requested", "artifacts report", "next-session", `end {"state":"succeeded"}`)
	has(t, h.findings[0], map[string]any{"point": "The hook check.sh did not run: the install of the dependencies exited with status 7."})
}

// TestAnInstallOfAMemberThatLeavesARepository in a folder that git does not ignore makes the hooks red
// with that cause, as on a machine, and the work goes on.
func TestAnInstallOfAMemberThatLeavesARepository(t *testing.T) {
	h := newHookProject(t, checkAfterBuild+"commands:\n  install: git init --quiet vendored\n", "scripts/check.sh", "#!/bin/sh\necho ran >> RUNS\n")
	h.starts()
	h.ends("The hook check.sh failed: the checkout has a repository in vendored.\n" + pushedAndStored)
	h.wants()
	h.has("findings raise hook-0 blocking", "verdict changes-requested", "artifacts report", "next-session", `end {"state":"succeeded"}`)
}

// TestAnInstallOfAMemberThatSetsHooksOfGit, as the install of husky does, leaves the program hooks
// green, and qory's git and that of a hook start nothing from that folder.
func TestAnInstallOfAMemberThatSetsHooksOfGit(t *testing.T) {
	h := newHookProject(t, "    - {at: after-build, kind: check, name: one, run: scripts/check.sh}\n    - {at: after-build, kind: check, name: two, run: scripts/check.sh}\n"+
		"commands:\n  install: sh scripts/install.sh\n",
		"scripts/check.sh", "#!/bin/sh\necho \"ran $(cat app.txt) [$(git config core.hooksPath)]\" >> RUNS\necho changed > app.txt\n",
		"scripts/install.sh", "set -e\nmkdir -p .husky/_\necho '*' > .husky/_/.gitignore\n"+
			"for name in post-checkout post-index-change pre-commit pre-push reference-transaction; do\n"+
			"  printf '#!/bin/sh\\necho started %s >> RUNS\\n' \"$name\" > .husky/_/$name\n  chmod +x .husky/_/$name\ndone\n"+
			"git config core.hooksPath .husky/_\n")
	h.starts()
	h.ends(pushedAndStored)
	h.wants("ran work []", "ran work []")
	h.has("findings bases", "artifacts report", "next-session", `end {"state":"succeeded"}`)
}

// TestAHookOfAMemberPastItsLimit is stopped with what it started, and red.
func TestAHookOfAMemberPastItsLimit(t *testing.T) {
	h := newHookProject(t, "    - {at: after-build, kind: check, run: scripts/check.sh, timeout: 1s}\n",
		"scripts/check.sh", "#!/bin/sh\necho ran >> RUNS\n(sleep 3; echo late >> RUNS) &\nsleep 60\n")
	h.starts()
	h.ends("The hook check.sh failed: it ran past its limit of 1 seconds.\n" + pushedAndStored)
	time.Sleep(3 * time.Second)
	h.wants("ran")
	h.has("findings raise hook-0 blocking", "verdict changes-requested", "artifacts report", "next-session", `end {"state":"succeeded"}`)
}

// TestAHookOfAMemberThatCannotStart has the status that it has in a container.
func TestAHookOfAMemberThatCannotStart(t *testing.T) {
	h := newHookProject(t, checkAfterBuild, "scripts/check.sh", "#!/no/such/program\n")
	h.starts()
	h.ends("The hook check.sh failed: it exited with status 127.\n" + pushedAndStored)
}

// TestTheNotesOfAMembersHook reach the inputs of the next session, and nothing else that the hook
// writes stays.
func TestTheNotesOfAMembersHook(t *testing.T) {
	h := newHookProject(t, "    - {at: after-build, kind: enrich, run: scripts/notes.sh}\n",
		"scripts/notes.sh", "#!/bin/sh\necho 'Mind the cart.' > \"$QORY_HOOK_NOTES\"\necho new > new.txt\n")
	h.starts()
	h.next = nextSession(2, "shape")
	h.ends(pushedAndStored)
	h.takes(2, "shape", "report")
	inputs := h.ready("shape", "\nOutputs: report", onBranch)
	has(t, inputs, map[string]any{"hook_notes": []any{map[string]any{"point": "after-build", "hook": "notes.sh", "file": "hook-notes/1-0.md"}}})
	wantFile(t, filepath.Join(h.cache(), "home", "hook-notes", "1-0.md"), "Mind the cart.\n")
	if _, err := os.Stat(filepath.Join(h.root, "new.txt")); err == nil {
		t.Error("the checkout has a file of the hook")
	}
}

// TestTheNotesOfAMembersHookThatRanAgain are those of its last run: after a commit since, and after a
// session that started again as its branch was gone. The notes of a hook at the start stay.
func TestTheNotesOfAMembersHookThatRanAgain(t *testing.T) {
	h := newHookProject(t, "    - {at: before-build, kind: enrich, run: scripts/first.sh}\n    - {at: after-build, kind: enrich, run: scripts/notes.sh}\n",
		"scripts/first.sh", "#!/bin/sh\necho First. > \"$QORY_HOOK_NOTES\"\n",
		"scripts/notes.sh", "#!/bin/sh\necho \"On $(cat app.txt).\" > \"$QORY_HOOK_NOTES\"\n")
	h.starts()
	h.refusal = errors.New("Nothing pushed. Not in the plan: a.txt.")
	h.returns("Nothing pushed. Not in the plan: a.txt.")
	writeFile(t, filepath.Join(h.root, "app.txt"), "more work\n")
	h.returns("Nothing pushed. Not in the plan: a.txt.")
	h.refusal = nil
	runGit(t, h.root, "switch", "--quiet", "--detach", "HEAD~2")
	runGit(t, h.root, "branch", "--quiet", "-D", memberBranch)
	h.open("claude-code")
	first := map[string]any{"point": "before-build", "hook": "first.sh", "file": "hook-notes/1-0.md"}
	has(t, h.ready("build", "\nOutputs: report", onBranch), map[string]any{"hook_notes": []any{first}})
	h.works()
	h.next = nextSession(2, "shape")
	h.ends(pushedAndStored)
	h.takes(2, "shape", "report")
	inputs := h.ready("shape", "\nOutputs: report", onBranch)
	has(t, inputs, map[string]any{"hook_notes": []any{first, map[string]any{"point": "after-build", "hook": "notes.sh", "file": "hook-notes/1-1.md"}}})
	wantFile(t, filepath.Join(h.cache(), "home", "hook-notes", "1-1.md"), "On work.\n")
}

// TestHooksBeforeAMembersWorkflow runs the hooks at the start of each workflow of the stage before
// the first one. The verdict of the one for the second workflow counts in its session.
func TestHooksBeforeAMembersWorkflow(t *testing.T) {
	h := newHookProject(t, "    - {at: before-build, kind: check, run: scripts/first.sh}\n    - {at: before-shape, kind: check, run: scripts/second.sh}\n",
		"scripts/first.sh", "#!/bin/sh\necho first >> RUNS\n", "scripts/second.sh", "#!/bin/sh\necho second >> RUNS\nexit 3\n")
	h.starts()
	h.wants("first", "second")
	h.open("claude-code")
	h.ready("build", "\nOutputs: report", onBranch)
	h.next = nextSession(2, "shape")
	h.ends(pushedAndStored)
	h.has("findings bases", "artifacts report", "next-session")
	h.takes(2, "shape", "report")
	inputs := h.ready("shape", "\nOutputs: report", onBranch)
	has(t, inputs, map[string]any{"start_hooks": []any{map[string]any{"workflow": "shape", "point": "before-shape", "hook": "second.sh", "state": "red", "file": "start-hooks/1.json"}}})
	h.next, h.sent = `{"next":"end"}`, nil
	h.ends("The hook second.sh failed: it exited with status 3.\n" + thenTake)
	h.has("findings raise hook-1 blocking", "verdict changes-requested", "next-session", `end {"state":"succeeded"}`)
	h.wants("first", "second")
}

// TestAnAgentOfAMembersHook has done say how to start the agent, and the next done read its report,
// or find none.
func TestAnAgentOfAMembersHook(t *testing.T) {
	for _, c := range []struct{ name, report, failed, posted string }{
		{"clear", `{"reviewer":"licence-reviewer","findings":[]}`, "", ""},
		{"a finding", `{"reviewer":"licence-reviewer","findings":[` + noLicence + `]}`, "its report has a blocking finding", "hook-0"},
		{"no report", "", "it wrote no report", "hook-0-run"},
		{"not valid", `{"reviewer":"licence-reviewer"}`, "its report is not in the review form: ", "hook-0-run"},
	} {
		t.Run(c.name, func(t *testing.T) {
			h := newHookProject(t, agentAfterBuild)
			h.starts()
			report := h.asks()
			if h.has(); h.pushes != 0 {
				t.Errorf("%d pushes", h.pushes)
			}
			if c.report != "" {
				writeFile(t, report, c.report)
			}
			text, failed := h.done()
			want := []string{"findings raise " + c.posted + " blocking", "verdict changes-requested", "artifacts report"}
			if c.failed == "" {
				want = []string{"findings bases", "artifacts report"}
			}
			h.has(append(want, "next-session", `end {"state":"succeeded"}`)...)
			says := "The hook licence-reviewer failed: " + c.failed
			if failed || strings.HasPrefix(text, says) != (c.failed != "") || !strings.HasSuffix(text, pushedAndStored) {
				t.Errorf("failed is %v: %s", failed, text)
			}
		})
	}
}

// TestTheNotesOfAnAgentOfAMembersHook reach the agent of the hook after it, and the next session.
func TestTheNotesOfAnAgentOfAMembersHook(t *testing.T) {
	h := newHookProject(t, "    - {at: after-build, kind: enrich, agent: licence-reviewer, name: notes}\n"+agentAfterBuild)
	h.starts()
	text, failed := h.done()
	if to := "\n  Write your notes to " + h.ofAgent("1-0") + "/notes.md.\n"; failed || !strings.Contains(text, to) {
		t.Fatalf("failed is %v: %s\nwant %s", failed, text, to)
	}
	writeFile(t, filepath.Join(h.ofAgent("1-0"), "licence-reviewer.json"), `{"reviewer":"licence-reviewer","findings":[]}`)
	writeFile(t, filepath.Join(h.ofAgent("1-0"), "notes.md"), "Mind the cart.\n")
	h.reviews("1-1", "")
	want := map[string]any{"hook_notes": []any{map[string]any{"point": "after-build", "hook": "notes", "file": "hook-notes/1-0.md"}}}
	has(t, h.hookInputs("1-1"), want)
	wantFile(t, filepath.Join(h.cache(), "hook-home-1-1", "hook-notes", "1-0.md"), "Mind the cart.\n")
	h.next = nextSession(2, "shape")
	h.ends(pushedAndStored)
	h.takes(2, "shape", "report")
	has(t, h.ready("shape", "\nOutputs: report", onBranch), want)
	wantFile(t, filepath.Join(h.cache(), "home", "hook-notes", "1-0.md"), "Mind the cart.\n")
}

// TestAnAgentOfAMembersHookClosesItsFinding of an earlier session, which it gets, by its id.
func TestAnAgentOfAMembersHookClosesItsFinding(t *testing.T) {
	h := newHookProject(t, agentAfterBuild)
	h.starts()
	h.reviews("1-0", noLicence)
	if _, there := h.hookInputs("1-0")["hook_session"].(map[string]any)["previous_findings"]; there {
		t.Error("the first agent gets findings")
	}
	h.next = nextSession(2, "build")
	h.ends("The hook licence-reviewer failed: its report has a blocking finding.\n" + pushedAndStored)
	h.takes(2, "build", "report")
	h.ready("build", "\nOutputs: report", onBranch)
	writeFile(t, filepath.Join(h.root, "app.txt"), "fixed\n")
	h.reports("Done again.")
	h.reviews("2-0", "")
	previous := h.hookInputs("2-0")["hook_session"].(map[string]any)["previous_findings"]
	b, err := os.ReadFile(fmt.Sprint(previous))
	if err != nil || !strings.Contains(string(b), `"id":"f1"`) && !strings.Contains(string(b), `"id": "f1"`) {
		t.Errorf("the findings of before are %s, %v", b, err)
	}
	writeFile(t, filepath.Join(h.ofAgent("2-0"), "licence-reviewer.json"),
		`{"reviewer":"licence-reviewer","findings":[],"closes":[{"id":"f1","state":"fixed","reason":"It is gone."}]}`)
	h.next, h.sent = `{"next":"end"}`, nil
	h.ends(pushedAndStored)
	h.has("findings close_fixed f1", "verdict passed", "artifacts report", "next-session", `end {"state":"succeeded"}`)
}

// TestWhatTheAgentOfAMembersHookLeaves is removed or committed first, and the hooks run on the commit.
func TestWhatTheAgentOfAMembersHookLeaves(t *testing.T) {
	h := newHookProject(t, checkAfterBuild+agentAfterBuild, "scripts/check.sh", "#!/bin/sh\necho ran >> RUNS\ntest ! -e left.txt || exit 3\n")
	h.starts()
	h.reviews("1-1", "")
	head := gitIn(t, h.root, "rev-parse", "HEAD")
	writeFile(t, filepath.Join(h.root, "left.txt"), "left\n")
	h.returns("Remove or commit left.txt, then call done again.")
	if now := gitIn(t, h.root, "rev-parse", "HEAD"); now != head {
		t.Errorf("done committed %s", now)
	}
	h.wants("ran")
	runGit(t, h.root, "add", "left.txt")
	runGit(t, h.root, "commit", "--quiet", "-m", "what the agent of the hook left")
	h.reviews("1-1", "")
	h.ends(checkFailed + pushedAndStored)
	h.wants("ran", "ran")
}

// TestTheFindingsOfAMembersHooksArriveOnce when the verdict after them does not: the next done sends the
// verdict alone.
func TestTheFindingsOfAMembersHooksArriveOnce(t *testing.T) {
	h := newHookProject(t, agentAfterBuild+checkAfterBuild, "scripts/check.sh", "#!/bin/sh\necho ran >> RUNS\nexit 3\n")
	h.starts()
	h.reviews("1-0", noLicence)
	h.refused["verdict"] = true
	if text, failed := h.done(); !failed || !strings.HasPrefix(text, "Call done again.") {
		t.Fatalf("failed is %v: %s", failed, text)
	}
	h.ends("The hook licence-reviewer failed: its report has a blocking finding.\n" + checkFailed + pushedAndStored)
	h.wants("ran")
	h.has("findings raise hook-0 blocking, raise hook-1 blocking", "verdict refused", "verdict changes-requested",
		"artifacts report", "next-session", `end {"state":"succeeded"}`)
}

// TestTheHooksOfAMemberGoOnAfterAStop stops the work after each hook, and after the posts, in the
// program or with it: no hook runs twice, and nothing is posted twice.
func TestTheHooksOfAMemberGoOnAfterAStop(t *testing.T) {
	for n := 1; n <= 3; n++ {
		for _, reopen := range []bool{false, true} {
			t.Run(fmt.Sprintf("%d/%v", n, reopen), func(t *testing.T) {
				h := newHookProject(t, agentAfterBuild+checkAfterBuild, "scripts/check.sh", "#!/bin/sh\necho ran >> RUNS\nexit 3\n")
				h.starts()
				writeFile(t, h.asks(), `{"reviewer":"licence-reviewer","findings":[]}`)
				stopsOnce(t, n)
				h.returns("Call done again. If it fails again, show the user the cause:\n  closed")
				if reopen {
					h.open("claude-code")
					h.ready("build", "\nOutputs: report", onBranch)
				}
				h.ends(checkFailed + pushedAndStored)
				h.wants("ran")
				h.has("findings raise hook-1 blocking", "verdict changes-requested", "artifacts report", "next-session", `end {"state":"succeeded"}`)
			})
		}
	}
}

// TestAProgramThatWasClosedAsksForTheAgentAgain when the agent wrote no report, and not when it did.
func TestAProgramThatWasClosedAsksForTheAgentAgain(t *testing.T) {
	h := newHookProject(t, agentAfterBuild)
	h.starts()
	h.asks()
	h.open("claude-code")
	h.ready("build", "\nOutputs: report", onBranch)
	writeFile(t, h.asks(), `{"reviewer":"licence-reviewer","findings":[]}`)
	h.open("claude-code")
	h.ready("build", "\nOutputs: report", onBranch)
	h.ends(pushedAndStored)
}

// TestTheEndOfTheProgramStopsAHook ends the program while a hook runs: the hook has no result, and
// runs in the next program.
func TestTheEndOfTheProgramStopsAHook(t *testing.T) {
	h := newHookProject(t, checkAfterBuild, "scripts/check.sh", "#!/bin/sh\necho ran >> RUNS\n[ $(wc -l < RUNS) -gt 1 ] || sleep 60\n")
	h.starts()
	if text, failed := h.p.call("done", `{}`); failed {
		t.Fatal(text)
	}
	for start := time.Now(); ; time.Sleep(20 * time.Millisecond) {
		if _, err := os.Stat(h.runs); err == nil {
			break
		}
		if time.Since(start) > time.Minute {
			t.Fatal("the hook did not start")
		}
	}
	h.open("claude-code")
	h.ready("build", "\nOutputs: report", onBranch)
	h.ends(pushedAndStored)
	h.wants("ran", "ran")
}
