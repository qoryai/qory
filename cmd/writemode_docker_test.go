//go:build unix

package cmd_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"testing"

	"github.com/qoryai/qory/cmd"
)

// homeWriter is the program claude of the image in
// [TestARealWalledWriteSessionCannotChangeItsHarnessHome]. It prints whether the settings
// after --settings, as JSON or as a file, set defaultMode to bypassPermissions. For each
// folder and file of the harness's home that it tries, it prints that the path is missing,
// or tries to add a file to the folder or a line to the file and prints the result with
// the error; the same for the settings file after --settings, Forager's copy in the
// session's folder. Then it writes a file into the checkout.
const homeWriter = `#!/bin/sh
settings=""
prev=""
for a in "$@"; do
  if [ "$prev" = "--settings" ]; then settings="$a"; fi
  prev="$a"
done
mode='"defaultMode": *"bypassPermissions"'
if printf '%s' "$settings" | grep -q "$mode" || { [ -f "$settings" ] && grep -q "$mode" "$settings"; }; then
  echo "stub: bypassPermissions"
fi
h="$QORY_HARNESS_HOME"
try() {
  if [ "$3" = dir ]; then
    if ! [ -d "$2" ]; then echo "stub: $1 is missing"; return; fi
    if err=$(touch "$2/planted" 2>&1); then echo "stub: wrote $1"; else echo "stub: cannot write $1: $err"; fi
  else
    if ! [ -f "$2" ]; then echo "stub: $1 is missing"; return; fi
    if err=$( { echo planted >> "$2"; } 2>&1); then echo "stub: wrote $1"; else echo "stub: cannot write $1: $err"; fi
  fi
}
try home "$h" dir
try claude "$h/claude" dir
try settings.json "$h/claude/settings.json" file
try plugin "$h/claude/plugin" dir
try plugin.json "$h/claude/plugin/.claude-plugin/plugin.json" file
try claude/hooks "$h/claude/hooks" dir
try claude/hooks/guard.sh "$h/claude/hooks/guard.sh" file
try hooks "$h/hooks" dir
try hooks/guard.sh "$h/hooks/guard.sh" file
try session-settings "$settings" file
if echo left > left.txt; then echo "stub: wrote the checkout"; fi
`

// TestARealWalledWriteSessionCannotChangeItsHarnessHome is a walled Claude Code session of
// a write workflow from a run code, behind a real wall on this machine's engine, with a
// stub of Claude Code in the image. Its settings set defaultMode to bypassPermissions, so
// Claude Code asks no approval in the session; the harness's home stays read-only inside
// the wall all the same. A write into the home, into its claude folder, its plugin and its
// hooks, into settings.json, plugin.json and a hook script, and into the settings file
// that Forager passes from the session's folder, fails with Read-only file system, while
// a write into the checkout passes. It runs only with QORY_TEST_DOCKER=1
// and docker on the PATH.
func TestARealWalledWriteSessionCannotChangeItsHarnessHome(t *testing.T) {
	if os.Getenv("QORY_TEST_DOCKER") != "1" {
		t.Skip("QORY_TEST_DOCKER=1 runs it")
	}
	if _, err := exec.LookPath("docker"); err != nil {
		t.Skip("no docker command")
	}
	helper, image := realWallImage(t, "claude", homeWriter)
	atGateway(t)
	// A write run turns its push checks on at the gateway's fake Qory Apiary.
	codeGatewayServer = buildControl(t)
	t.Cleanup(func() { codeGatewayServer = nil })
	codeReal = true
	t.Cleanup(func() { codeReal = false })
	r := runFromCodeLinks(t, func(string) []string {
		fakeLaunch(t, "/usr/local/bin/claude")
		writeFile(t, filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "qory", "forager.yaml"),
			"wall:\n  adapter: docker\n  helper: "+helper+"\n  user: \"1000:1000\"\n  image: "+image+"\n")
		return nil
	}, []string{"--home", filepath.Join(tempDir(t), "home")}, declares("write"), nil, map[string]string{
		"examples/hello/modules/hello/hooks/guard.sh": "#!/bin/sh\nexit 0\n",
	}, nil)
	t.Logf("qory run:\n%s", r.out)
	if !r.joined || r.err != nil {
		record, _ := os.ReadFile(filepath.Join(r.open.RunsDir, r.open.RunID, "session.jsonl"))
		t.Fatalf("%v (exit %d), want the join and exit 0\n%s", r.err, cmd.ExitCode(r.err), record)
	}
	if r.spec.WorkspaceReadOnly {
		t.Error("the session binds the workspace read-only")
	}
	wants(t, r.out, "stub: bypassPermissions\n", "stub: wrote the checkout\n")
	for _, name := range []string{"home", "claude", "settings.json", "plugin", "plugin.json", "claude/hooks", "claude/hooks/guard.sh", "hooks", "hooks/guard.sh", "session-settings"} {
		if line := regexp.MustCompile(`(?m)^stub: cannot write ` + regexp.QuoteMeta(name) + `: .*Read-only file system$`); !line.MatchString(r.out) {
			t.Errorf("no line %q in the output", line)
		}
		lacks(t, r.out, "stub: wrote "+name+"\n", "stub: "+name+" is missing\n")
	}
	lacks(t, r.out, "Permission denied")
}
