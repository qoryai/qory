//go:build unix

package cmd_test

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/qoryai/qory/cmd"
	"github.com/qoryai/qory/internal/apiarydir"
	"github.com/qoryai/qory/internal/compose"
	"github.com/qoryai/qory/internal/member/membertest"
	"github.com/qoryai/qory/internal/render"
	"github.com/qoryai/qory/internal/stack"
)

// checkedSession is a member's session of workflow in a harness with a push check for the
// brief: it wants the word done in the brief, and reads the brief that is stored.
func checkedSession(t *testing.T, workflow string) memberSession {
	t.Helper()
	root := newCheckout(t)
	home := t.TempDir()
	program := filepath.Join(home, "check")
	script := `#!/bin/sh
grep -q "stored" brief/main/v1/brief.md && test "$1" = --inputs && test -f "$2" || exit 3
grep -q done "$3" && exit 0
echo "$(basename "$3"): write done."
exit 1
`
	if err := os.WriteFile(program, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	checks, err := json.Marshal(render.PushChecks{PushChecks: []compose.PushCheck{{Type: "brief", Module: "core", Command: []string{program}}}})
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(home, render.PushChecksFile), string(checks))
	judges := false
	s, _ := memberServer(t)
	t.Cleanup(cmd.SetMemberRules(home, filepath.Join(root, ".qory", "inputs.json"), workflow, map[string]stack.Workflow{"build": {Judges: &judges}, "verify": {}}))
	s.Reply(http.MethodPost, takePath, answer(t, "run"))
	s.Reply(http.MethodGet, runPath+"/work-item", ok(200, aWorkItem))
	s.Reply(http.MethodGet, runPath+"/artifacts", ok(200, indexOf(artifactEntry("brief", "main", "", 1, versionEntry("av_1", 1, fileEntry("brief.md", "stored"))))))
	s.Reply(http.MethodGet, runPath+"/artifacts/av_1/files/brief.md", ok(200, "stored"))
	p := openProgram(t, s, "claude-code", "")
	p.want("take", take341, taken341)
	return memberSession{s, p, root, nil}
}

// TestAMembersPushIsChecked has a brief that the push check refuses and one that it takes, the
// second also after a new log-in and after the end of the run.
func TestAMembersPushIsChecked(t *testing.T) {
	s := checkedSession(t, "build")
	s.Reply(http.MethodPost, runPath+"/artifacts", ok(201, stored3))
	writeFile(t, briefToGet, "text")
	want := "Fix each finding below and push again.\n  The check for brief failed:\nbrief.md: write done."
	if _, err := run(t, "artifact", "push", "brief", briefToGet); err == nil || err.Error() != want || cmd.ExitCode(err) != cmd.ExitArtifactRefused {
		t.Errorf("the push of a bad brief: %v", err)
	}
	s.nothingKept()
	if n := len(s.Requests(http.MethodPost, runPath+"/artifacts")); n != 0 {
		t.Errorf("%d briefs are sent", n)
	}
	writeFile(t, briefToGet, "done")
	if out, err := run(t, "artifact", "push", "brief", briefToGet); err != nil {
		t.Errorf("the push of a good brief: %v\n%s", err, out)
	}
	s.NewKey()
	keys, err := apiarydir.Root()
	if err != nil {
		t.Fatal(err)
	}
	host, err := apiarydir.HostName(s.URL)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(string(apiarydir.KeyDir(keys, host, apiarydir.KindMember))); err != nil {
		t.Fatal(err)
	}
	logInAs(t, s.Server, membertest.NextKeyID)
	if out, err := run(t, "artifact", "push", "brief", briefToGet); err != nil {
		t.Errorf("the push after a new log-in: %v\n%s", err, out)
	}
	s.Reply(http.MethodGet, runPath+"/work-item", ok(409, `{"error":"run_ended"}`))
	if _, err := run(t, "artifact", "push", "brief", briefToGet); err == nil || err.Error() != workEnded {
		t.Errorf("the push after the end: %v", err)
	}
}

// TestAMembersVerdictIsChecked has a session of a workflow that does not judge and of one
// that does.
func TestAMembersVerdictIsChecked(t *testing.T) {
	for workflow, passes := range map[string]bool{"build": false, "verify": true} {
		t.Run(workflow, func(t *testing.T) {
			s := checkedSession(t, workflow)
			s.Reply(http.MethodPost, runPath+"/verdict", ok(201, strings.ReplaceAll(stored3, "brief", "verdict")))
			out, err := run(t, "run", "verdict", "passed")
			if passes != (err == nil) || !passes && !strings.HasPrefix(err.Error(), "Record escalate or no verdict: a later workflow of the stage judges this work.\n") {
				t.Errorf("the verdict: %v\n%s", err, out)
			}
			if n := len(s.Requests(http.MethodPost, runPath+"/verdict")); passes != (n == 1) {
				t.Errorf("%d verdicts are sent", n)
			}
		})
	}
}
