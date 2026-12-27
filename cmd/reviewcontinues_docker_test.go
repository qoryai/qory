//go:build unix

package cmd_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/qoryai/forager/event"

	"github.com/qoryai/qory/cmd"
)

// resumedReviewAgent is the program of the agent's container in
// [TestARealContinuedReviewResumesInAnotherWorkingFolder], in place of Claude Code: it prints
// its arguments, and the path and the text of each transcript in its home, and writes the
// report of code-reviewer, with no finding.
const resumedReviewAgent = `#!/bin/sh
[ -w . ] || echo "agent: a review session"
echo "agent: args $*"
reports=$(sed -n 's/.*"reports": *"\([^"]*\)".*/\1/p' "$QORY_HARNESS_HOME/inputs.json")
echo '` + cleanReport + `' >"$reports/code-reviewer.json" || exit 8
cd "$HOME/.claude/projects" || exit 7
find . -type f | while read -r f; do echo "agent: file $f"; echo "agent: text $(cat "$f")"; done
`

// TestARealContinuedReviewResumesInAnotherWorkingFolder is a run that starts at a review
// behind a real wall on this machine's engine, at a gateway whose fake Qory Apiary has the
// paused run's resume. The transcript's folder has the name of the paused run's working
// folder, and the review has another one: its program still starts with --resume and the
// paused run's session id, and the transcript is in its home at the path it had. It runs only
// with QORY_TEST_DOCKER=1 and docker on the PATH, and not as root. The wall runs as the uid
// and gid of this process, which own the transcript's folder.
func TestARealContinuedReviewResumesInAnotherWorkingFolder(t *testing.T) {
	if os.Getenv("QORY_TEST_DOCKER") != "1" {
		t.Skip("QORY_TEST_DOCKER=1 runs it")
	}
	if _, err := exec.LookPath("docker"); err != nil {
		t.Skip("no docker command")
	}
	if os.Geteuid() == 0 {
		t.Skip("a walled run takes the uid of qory from a user that is not root")
	}
	uid := strconv.Itoa(os.Geteuid())
	t.Cleanup(cmd.SetQoryUID(os.Geteuid()))
	helper, image := realWallImageWith(t, "resumed-review", resumedReviewAgent, "RUN adduser -D -u "+uid+" agent\n")
	p, _ := sharedPushRepoWith(t, reviewFiles, reviewWorkflows)
	p.real = true
	const transcript = "-work-paused/" + pausedSessionID + ".jsonl"
	startResumeControl(t, "~/.claude/projects/"+transcript)
	p.gatewayServer = codeGatewayServer
	p.flags = []string{"--home", filepath.Join(tempDir(t), "home")}
	executableScope(t, p)
	suiteServed(t, p, nil)
	p.api.setRound(1, 2)
	change := p.change
	p.change = func(d map[string]any) {
		change(d)
		d["workflow"], d["base_held"] = "review-changes", true
	}
	fakeLaunch(t, "/usr/local/bin/resumed-review")
	writeFile(t, filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "qory", "forager.yaml"),
		"wall:\n  adapter: docker\n  helper: "+helper+"\n  user: \""+uid+":"+strconv.Itoa(os.Getegid())+"\"\n  image: "+image+"\n")
	r := p.run(t, nil, nil)
	r.wantsClose(t, event.StateSucceeded, 0)
	wants(t, r.out, "agent: a review session", "--resume "+pausedSessionID, "agent: file ./"+transcript, "agent: text "+pausedTranscript)
}
