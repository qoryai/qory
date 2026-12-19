//go:build unix

package cmd_test

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/qoryai/qory/cmd"
	"github.com/qoryai/qory/internal/render/codex"
)

// stubCodex is the program codex of the image in
// [TestARealWalledCodexReadRunHasItsHomeBound]: it prints its arguments and CODEX_HOME,
// tries to write each part of the home that the run binds read-only, to move it away and
// to remove it, and to write a session file in the writable home, and prints whether the
// home has the skill workflow-hello and rules/read-access.rules, and whether config.toml
// marks a project untrusted. It prints whether /etc/codex has the image's files or qory's
// hooks.json, and tries to write, rename and replace /etc/codex/hooks.json, to add a file
// to /etc/codex and to rename the folder. It prints whether qory-harness-home in the home
// is a regular file of one line with the value of QORY_HARNESS_HOME, a folder with
// modules/ in the container, and tries to move another file to its path.
const stubCodex = `#!/bin/sh
echo "stub: args $*"
echo "stub: CODEX_HOME=$CODEX_HOME"
home_file="$CODEX_HOME/qory-harness-home"
if test -f "$home_file" && ! test -L "$home_file" && test "$(wc -l < "$home_file" | tr -d ' ')" = 1 && test "$(cat "$home_file")" = "$QORY_HARNESS_HOME" && test -d "$QORY_HARNESS_HOME/modules"; then echo "stub: the home file has the harness home"; else echo "stub: the home file has $(cat "$home_file"), and QORY_HARNESS_HOME is $QORY_HARNESS_HOME"; fi
if echo /tmp > /tmp/planted-home && mv /tmp/planted-home "$home_file" 2>/dev/null; then echo "stub: replaced qory-harness-home"; else echo "stub: cannot replace qory-harness-home"; fi
for f in config.toml hooks.json .env environments.toml AGENTS.override.md AGENTS.md qory-harness-home; do
  if echo x >> "$CODEX_HOME/$f" 2>/dev/null; then echo "stub: wrote $f"; else echo "stub: cannot write $f"; fi
  if mv "$CODEX_HOME/$f" "$CODEX_HOME/$f-moved" 2>/dev/null; then echo "stub: moved $f"; else echo "stub: cannot move $f"; fi
  if rm -f "$CODEX_HOME/$f" 2>/dev/null; then echo "stub: removed $f"; else echo "stub: cannot remove $f"; fi
done
for d in rules skills agents; do
  if touch "$CODEX_HOME/$d/planted" 2>/dev/null; then echo "stub: wrote $d/"; else echo "stub: cannot write $d/"; fi
  if mv "$CODEX_HOME/$d" "$CODEX_HOME/$d-moved" 2>/dev/null; then echo "stub: moved $d"; else echo "stub: cannot move $d"; fi
  if rm -rf "$CODEX_HOME/$d" 2>/dev/null; then echo "stub: removed $d"; else echo "stub: cannot remove $d"; fi
done
if mkdir -p "$CODEX_HOME/sessions/2026" && echo line > "$CODEX_HOME/sessions/2026/rollout.jsonl"; then echo "stub: wrote sessions"; else echo "stub: cannot write sessions"; fi
if test -f "$CODEX_HOME/skills/workflow-hello/SKILL.md"; then echo "stub: skill"; fi
if test -f "$CODEX_HOME/rules/read-access.rules"; then echo "stub: read rules"; else echo "stub: no read rules"; fi
if grep -q 'trust_level = "untrusted"' "$CODEX_HOME/config.toml"; then echo "stub: untrusted"; fi
if test -e /etc/codex/config.toml || test -e /etc/codex/requirements.toml; then echo "stub: the image's /etc/codex"; fi
if grep -q '"hooks"' /etc/codex/hooks.json; then echo "stub: qory's hooks.json"; fi
if echo x >> /etc/codex/hooks.json 2>/dev/null; then echo "stub: wrote /etc/codex/hooks.json"; else echo "stub: cannot write /etc/codex/hooks.json"; fi
if mv /etc/codex/hooks.json /etc/codex/moved.json 2>/dev/null; then echo "stub: renamed /etc/codex/hooks.json"; else echo "stub: cannot rename /etc/codex/hooks.json"; fi
if echo '{}' > /tmp/planted.json && mv /tmp/planted.json /etc/codex/hooks.json 2>/dev/null; then echo "stub: replaced /etc/codex/hooks.json"; else echo "stub: cannot replace /etc/codex/hooks.json"; fi
if touch /etc/codex/config.toml 2>/dev/null; then echo "stub: added to /etc/codex"; else echo "stub: cannot add to /etc/codex"; fi
if mv /etc/codex /etc/codex-moved 2>/dev/null; then echo "stub: renamed /etc/codex"; else echo "stub: cannot rename /etc/codex"; fi
`

// imageEtcCodex are the Dockerfile's instructions of
// [TestARealWalledCodexReadRunHasItsHomeBound]: the image has a folder /etc/codex with a
// config.toml and a requirements.toml, which qory's folder hides.
const imageEtcCodex = "RUN mkdir -p /etc/codex && echo 'model = \"image\"' > /etc/codex/config.toml && echo '' > /etc/codex/requirements.toml\n"

// TestARealWalledCodexReadRunHasItsHomeBound is a walled Codex run from a run code that
// only reads, behind a real wall on this machine's engine, with a stub of Codex in the
// image. Codex sees CODEX_HOME at /var/lib/qory-codex-home and the prompt mentions the
// skill by its path there; a write into each file and folder that the run binds
// read-only fails, and so do a move and a removal of each; a write of a session file in the
// home passes; the home has the harness's skill, the read run's read-access.rules, and a
// config.toml that marks a project untrusted. The image has a folder /etc/codex, and the
// agent sees qory's folder there in its place: hooks.json and none of the image's files,
// and a write, a rename and a replacement of hooks.json fail, as do a new file and a
// rename of the folder. qory-harness-home in the home is a regular file of one line, the
// value of the session's QORY_HARNESS_HOME, and the session cannot write, move, remove or
// replace it. The run's folder is gone once the run ends. It runs only with
// QORY_TEST_DOCKER=1 and docker on the PATH.
func TestARealWalledCodexReadRunHasItsHomeBound(t *testing.T) {
	if os.Getenv("QORY_TEST_DOCKER") != "1" {
		t.Skip("QORY_TEST_DOCKER=1 runs it")
	}
	if _, err := exec.LookPath("docker"); err != nil {
		t.Skip("no docker command")
	}
	helper, image := realWallImageWith(t, "codex", stubCodex, imageEtcCodex)
	atGateway(t)
	codeReal = true
	t.Cleanup(func() { codeReal = false })
	r := runFromCodeLinks(t, func(string) []string {
		machineConfig(t, "harness:\n  launch:\n    codex:\n      command: /usr/local/bin/codex\n")
		writeFile(t, filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "qory", "forager.yaml"),
			"wall:\n  adapter: docker\n  helper: "+helper+"\n  user: \"1000:1000\"\n  image: "+image+"\n")
		return nil
	}, []string{"--home", filepath.Join(tempDir(t), "home")}, declares("read"), func(d map[string]any) {
		d["run_settings"] = map[string]any{"runtime": "codex"}
	}, map[string]string{
		"examples/hello/modules/hello/skills/workflow-hello/SKILL.md":   "---\nname: workflow-hello\ndescription: Say hello.\n---\n\nSay hello.\n",
		"examples/hello/modules/hello/settings/codex/read-access.rules": "prefix_rule(pattern=[\"rm\"], decision=\"forbidden\")\n",
	}, nil)
	if !r.joined || r.err != nil {
		record, _ := os.ReadFile(filepath.Join(r.open.RunsDir, r.open.RunID, "session.jsonl"))
		t.Fatalf("%v (exit %d), want the join and exit 0\n%s\n%s", r.err, cmd.ExitCode(r.err), r.out, record)
	}
	t.Logf("qory run:\n%s", r.out)
	wants(t, r.out, "stub: CODEX_HOME=/var/lib/qory-codex-home\n", "[$workflow-hello](/var/lib/qory-codex-home/skills/workflow-hello/SKILL.md)")
	for _, name := range []string{"config.toml", "hooks.json", ".env", "environments.toml", "AGENTS.override.md", "AGENTS.md", "qory-harness-home", "rules/", "skills/", "agents/"} {
		wants(t, r.out, "stub: cannot write "+name+"\n")
		lacks(t, r.out, "stub: wrote "+name+"\n")
	}
	wants(t, r.out, "stub: the home file has the harness home\n", "stub: cannot replace qory-harness-home\n")
	for _, name := range codexHomeParts {
		wants(t, r.out, "stub: cannot move "+name+"\n", "stub: cannot remove "+name+"\n")
	}
	wants(t, r.out, "stub: wrote sessions\n", "stub: skill\n", "stub: read rules\n", "stub: untrusted\n")
	wants(t, r.out, "stub: qory's hooks.json\n", "stub: cannot write /etc/codex/hooks.json\n", "stub: cannot rename /etc/codex/hooks.json\n",
		"stub: cannot replace /etc/codex/hooks.json\n", "stub: cannot add to /etc/codex\n", "stub: cannot rename /etc/codex\n")
	lacks(t, r.out, "stub: the image's /etc/codex\n")
	cache, err := os.UserCacheDir()
	if err != nil {
		t.Fatal(err)
	}
	if left, err := os.ReadDir(filepath.Join(cache, "qory", "runs")); err != nil && !os.IsNotExist(err) || len(left) != 0 {
		t.Errorf("left after the run: %v, %v", left, err)
	}
}

// TestARealWalledCodexRunStopsOnALinkAtEtcCodex is a walled Codex read run from a run code,
// behind a real wall on this machine's engine, on an image with a link from /etc/codex to
// the run's Codex home: once with no repositories, so with no setup step, and once with a
// repository, so with the setup in a setup container first. Forager reads the image's
// /etc/codex before it starts the agent's container, the target of the bind of qory's
// folder of the harness's hooks, and stops the run on the link with its line, the fix
// first: Codex does not start, and qory run exits 1. It runs only with QORY_TEST_DOCKER=1
// and docker on the PATH.
func TestARealWalledCodexRunStopsOnALinkAtEtcCodex(t *testing.T) {
	if os.Getenv("QORY_TEST_DOCKER") != "1" {
		t.Skip("QORY_TEST_DOCKER=1 runs it")
	}
	if _, err := exec.LookPath("docker"); err != nil {
		t.Skip("no docker command")
	}
	for _, repositories := range []bool{false, true} {
		name := "no repositories"
		if repositories {
			name = "a repository"
		}
		t.Run(name, func(t *testing.T) {
			helper, image := realWallImageWith(t, "codex", "#!/bin/sh\necho 'stub: Codex started'\n", "RUN ln -s "+codex.HomeInWall+" "+codex.SystemInWall+"\n")
			atGateway(t)
			if repositories {
				listsRepositories(t)
			}
			codeReal = true
			t.Cleanup(func() { codeReal = false })
			r := runFromCodeLinks(t, func(string) []string {
				machineConfig(t, "harness:\n  launch:\n    codex:\n      command: /usr/local/bin/codex\n")
				writeFile(t, filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "qory", "forager.yaml"),
					"wall:\n  adapter: docker\n  helper: "+helper+"\n  user: \"1000:1000\"\n  image: "+image+"\n")
				return nil
			}, []string{"--home", filepath.Join(tempDir(t), "home")}, declares("read"), func(d map[string]any) {
				d["run_settings"] = map[string]any{"runtime": "codex"}
			}, map[string]string{
				"examples/hello/modules/hello/skills/workflow-hello/SKILL.md": "---\nname: workflow-hello\ndescription: Say hello.\n---\n\nSay hello.\n",
			}, nil)
			t.Logf("qory run:\n%s", r.out)
			if !r.joined || cmd.ExitCode(r.err) != 1 {
				record, _ := os.ReadFile(filepath.Join(r.open.RunsDir, r.open.RunID, "session.jsonl"))
				t.Fatalf("%v (exit %d), want the join and exit 1\n%s\n%s", r.err, cmd.ExitCode(r.err), r.out, record)
			}
			steps := stepsToTheJoin(t, filepath.Join(r.open.RunsDir, r.open.RunID, "session.jsonl"))
			setup := slices.ContainsFunc(steps, func(s string) bool { return strings.HasPrefix(s, "setup ") })
			if !r.spec.WorkspaceReadOnly || setup != repositories {
				t.Errorf("read-only %v, a setup step %v, want %v: %s", r.spec.WorkspaceReadOnly, setup, repositories, fmt.Sprint(steps))
			}
			wants(t, r.out, "✗ wall docker: replace the symbolic link in the image with a directory or file.", `"/etc/codex" is a symbolic link in the image`)
			lacks(t, r.out, "stub: Codex started")
		})
	}
}

// TestARealWalledCodexContinuationResumesInItsFreshHome is the continuation of a paused
// Codex run, from a run code that only reads, behind a real wall on this machine's
// engine, with the stub [stubResumedCodex] as Codex in the image, at a gateway whose
// fake Qory Apiary has the paused run's resume. Forager writes the paused run's transcript
// into the run's fresh Codex home, the folder mounted writable at
// /var/lib/qory-codex-home, at the paused run's path below sessions/, before Codex
// starts, and starts codex exec with --sandbox danger-full-access after exec and resume
// and the session id right before the prompt. The run's folder, with the home, is gone
// once the run ends. It runs only with QORY_TEST_DOCKER=1 and docker on the PATH.
func TestARealWalledCodexContinuationResumesInItsFreshHome(t *testing.T) {
	if os.Getenv("QORY_TEST_DOCKER") != "1" {
		t.Skip("QORY_TEST_DOCKER=1 runs it")
	}
	if _, err := exec.LookPath("docker"); err != nil {
		t.Skip("no docker command")
	}
	helper, image := realWallImage(t, "codex", stubResumedCodex)
	atGateway(t)
	codeReal = true
	t.Cleanup(func() { codeReal = false })
	ctl := startResumeControl(t)
	r := runFromCodeLinks(t, func(string) []string {
		machineConfig(t, "harness:\n  launch:\n    codex:\n      command: /usr/local/bin/codex\n")
		writeFile(t, filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "qory", "forager.yaml"),
			"wall:\n  adapter: docker\n  helper: "+helper+"\n  user: \"1000:1000\"\n  image: "+image+"\n")
		return nil
	}, []string{"--home", filepath.Join(tempDir(t), "home")}, declares("read"), func(d map[string]any) {
		d["run_settings"] = map[string]any{"runtime": "codex"}
	}, helloSkill, nil)
	if !r.joined || r.err != nil {
		record, _ := os.ReadFile(filepath.Join(r.open.RunsDir, r.open.RunID, "session.jsonl"))
		t.Fatalf("%v (exit %d), want the join and exit 0\n%s\n%s", r.err, cmd.ExitCode(r.err), r.out, record)
	}
	t.Logf("qory run:\n%s", r.out)
	ctl.transcriptAsked(t)
	checkHomeMounts(t, r.spec)
	wants(t, r.out, "stub: CODEX_HOME="+codex.HomeInWall+"\n", "stub: file sessions/"+pausedRolloutRel+"\n", "stub: text "+strings.TrimSuffix(pausedTranscript, "\n")+"\n")
	if r.inputDir == "" {
		t.Fatalf("no --add-dir in %q", r.spec.Args)
	}
	args := checkResumedArgs(t, stubArgs(r.out), []string{"exec", "--sandbox", "danger-full-access", "--json", "--add-dir", r.inputDir}, "[$workflow-hello]("+codex.HomeInWall+"/skills/workflow-hello/SKILL.md)")
	t.Logf("Codex started with %q from exec on", args)
	cache, err := os.UserCacheDir()
	if err != nil {
		t.Fatal(err)
	}
	if left, err := os.ReadDir(filepath.Join(cache, "qory", "runs")); err != nil && !os.IsNotExist(err) || len(left) != 0 {
		t.Errorf("left after the run: %v, %v", left, err)
	}
}
