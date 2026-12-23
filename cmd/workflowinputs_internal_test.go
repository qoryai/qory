package cmd

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/qoryai/qory/internal/render"
	"github.com/qoryai/qory/internal/render/codex"
	"github.com/qoryai/qory/internal/report"
	"github.com/qoryai/qory/internal/stack"
)

func TestNewWorkflowInputsJudges(t *testing.T) {
	no, yes := false, true
	workflows := map[string]stack.Workflow{
		"implement-changes": {Judges: &no},
		"review-changes":    {Judges: &yes},
		"plan-the-build":    {},
	}
	for name, want := range map[string]string{
		"implement-changes": `{"judges":false,"name":"implement-changes","module":""}`,
		"review-changes":    `{"judges":true,"name":"review-changes","module":""}`,
		"plan-the-build":    `{"judges":true,"name":"plan-the-build","module":""}`,
		"not-in-the-table":  `{"judges":true,"name":"not-in-the-table","module":""}`,
	} {
		data, err := json.Marshal(newWorkflowInputs(workflows, report.Report{}, name))
		if err != nil {
			t.Fatal(err)
		}
		if string(data) != want {
			t.Errorf("%s: qory.workflow = %s, want %s", name, data, want)
		}
	}
}

// TestQoryInputsHaveTheWorkflowOfARunCode is the qory.workflow member as the session of a
// run code gets it, with the session's workflow as its name and the module of its entry,
// also for a workflow that the stack's table has no entry for, and as a run with no run
// code gets it, which has none.
func TestQoryInputsHaveTheWorkflowOfARunCode(t *testing.T) {
	no := false
	workflows := map[string]stack.Workflow{"implement-changes": {Judges: &no}, "plan-the-build": {}}
	rep := report.Report{Entries: []report.Entry{
		{Kind: "skills", Name: "workflow-implement-changes", Module: "core"},
		{Kind: "commands", Name: "plan-the-build", Module: "harness"},
	}}
	for name, want := range map[string]string{
		"implement-changes": `"workflow":{"judges":false,"name":"implement-changes","module":"core"}`,
		"plan-the-build":    `"workflow":{"judges":true,"name":"plan-the-build","module":"harness"}`,
		"not-in-the-table":  `"workflow":{"judges":true,"name":"not-in-the-table","module":""}`,
	} {
		inputs := newWorkflowInputs(workflows, rep, name)
		data, err := json.Marshal(qoryInputs{Workflow: &inputs})
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(data), want) {
			t.Errorf("%s: qory = %s, want %s", name, data, want)
		}
	}
	data, err := json.Marshal(qoryInputs{})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), `"workflow"`) {
		t.Errorf("a run with no run code: qory = %s, want no workflow member", data)
	}
}

// TestWorkflowModuleIsTheModuleOfTheEntryThatRuns is [workflowModule]: the module of
// workflow-<name> before the one of <name>, and of a skill before the one of a command.
func TestWorkflowModuleIsTheModuleOfTheEntryThatRuns(t *testing.T) {
	rep := report.Report{Entries: []report.Entry{
		{Kind: "commands", Name: "workflow-build", Module: "command-prefixed"},
		{Kind: "skills", Name: "build", Module: "skill-plain"},
		{Kind: "skills", Name: "workflow-build", Module: "skill-prefixed"},
		{Kind: "commands", Name: "review", Module: "command-plain"},
		{Kind: "skills", Name: "review", Module: "skill-plain"},
	}}
	for name, want := range map[string]string{"build": "skill-prefixed", "review": "skill-plain", "other": ""} {
		if got := workflowModule(rep, name); got != want {
			t.Errorf("%s: the module is %q, want %q", name, got, want)
		}
	}
}

// TestARunsPromptGetsOnlyAWorkflowOfTheTable is promptWorkflow for a run with no run code:
// a prompt with no command, a command of no entry, an entry of a workflow that the table
// lacks, a runtime with no reader, a kind the runtime does not place, and a kind it does
// not start from a headless start have no workflow; of two commands, the first one counts;
// a walled Codex run's prompt reads back before the wall's rewrite, and not after it.
func TestARunsPromptGetsOnlyAWorkflowOfTheTable(t *testing.T) {
	workflows := map[string]stack.Workflow{"write-acceptance-checks": {}, "plan-the-build": {}}
	skills := report.Report{Entries: []report.Entry{
		{Kind: "skills", Name: "workflow-write-acceptance-checks"},
		{Kind: "skills", Name: "plan-the-build"},
		{Kind: "skills", Name: "workflow-other"},
	}}
	commands := report.Report{Entries: []report.Entry{{Kind: "commands", Name: "workflow-write-acceptance-checks"}}}
	for _, c := range []struct {
		name, runtime string
		rep           report.Report
		args          []string
		want          string
	}{
		{"no prompt", "claude", skills, nil, ""},
		{"no command", "claude", skills, []string{"-p", "fix the build"}, ""},
		{"a command later in the prompt", "claude", skills, []string{"-p", "run /workflow-write-acceptance-checks"}, ""},
		{"a command of no entry", "claude", skills, []string{"/workflow-unknown"}, ""},
		{"an entry of no workflow in the table", "claude", skills, []string{"/workflow-other"}, ""},
		{"two commands in one argument", "claude", skills, []string{"/plan-the-build /workflow-write-acceptance-checks"}, "plan-the-build"},
		{"two commands as arguments", "claude", skills, []string{"/workflow-write-acceptance-checks", "/plan-the-build"}, "write-acceptance-checks"},
		{"a runtime with no reader", "amp", skills, []string{"/workflow-write-acceptance-checks"}, ""},
		{"a kind the runtime does not place", "codex", commands, []string{"exec", "$workflow-write-acceptance-checks"}, ""},
		{"a skill on a runtime that starts commands", "gemini", skills, []string{"-p", "/workflow-write-acceptance-checks"}, ""},
		{"a skill on OpenCode", "opencode", skills, []string{"run", "--command", "workflow-write-acceptance-checks"}, ""},
		{"a command on a runtime that starts skills", "cursor", commands, []string{"/workflow-write-acceptance-checks"}, ""},
		{"a command on a runtime that starts commands", "gemini", commands, []string{"-p", "/workflow-write-acceptance-checks"}, "write-acceptance-checks"},
		{"a Codex skill", "codex", skills, []string{"exec", "$workflow-write-acceptance-checks 123"}, "write-acceptance-checks"},
	} {
		rt, err := render.Lookup(c.runtime)
		if err != nil {
			t.Fatal(err)
		}
		got, ok := promptWorkflow(rt, c.rep, workflows, c.args)
		if got != c.want || ok != (c.want != "") {
			t.Errorf("%s: got %q, %v, want %q", c.name, got, ok, c.want)
		}
	}
	rt, err := render.Lookup(codex.Runtime)
	if err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()
	skill := filepath.Join(home, codex.Runtime, "skills", "workflow-write-acceptance-checks")
	if err := os.MkdirAll(skill, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(skill, "SKILL.md"), []byte("Write the checks.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	extra := []string{"exec", "$workflow-write-acceptance-checks 123"}
	walled, err := rt.(render.Walled).WalledArgs(extra, home)
	if err != nil {
		t.Fatal(err)
	}
	if got, ok := promptWorkflow(rt, skills, workflows, walled); ok {
		t.Errorf("the walled arguments %q read back as %q", walled, got)
	}
	if got, ok := promptWorkflow(rt, skills, workflows, extra); got != "write-acceptance-checks" || !ok {
		t.Errorf("the arguments before the wall %q read back as %q, %v", extra, got, ok)
	}
}
