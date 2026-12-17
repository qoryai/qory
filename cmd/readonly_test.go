package cmd_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/qoryai/forager/session"
	"github.com/qoryai/forager/wall"

	"github.com/qoryai/qory/cmd"
)

// declares is a stack file change that declares the workflow hello with access, "" for
// a workflow with no access.
func declares(access string) func(string) string {
	return func(s string) string {
		s += "workflows:\n  hello:\n    name: Hello\n"
		if access == "" {
			return s + "    tier: light\n"
		}
		return s + "    access: " + access + "\n"
	}
}

// writesHello is the stack file f with the workflow hello declared write, so a run from
// a run code behind a wall sees the checkout writable; a file that declares workflows
// stays as it is.
func writesHello(f string) string {
	if strings.Contains(f, "\nworkflows:") {
		return f
	}
	return f + "workflows:\n  hello:\n    name: Hello\n    access: write\n"
}

// lowered sets access in a run's documents to read.
func lowered(d map[string]any) { d["access"] = "read" }

// noPush sets access in a run's documents to write-no-push.
func noPush(d map[string]any) { d["access"] = "write-no-push" }

// readRun is a walled run from a run code whose workflow hello the stack file, changed
// by stackFile, declares, with the fake docker and the wall section of forager.yaml
// whose wall.image is image, with more after it; it returns the run and the fake
// docker's log.
func readRun(t *testing.T, stackFile func(string) string, image, more string) (codeRun, string) {
	t.Helper()
	return readRunArgs(t, nil, stackFile, image, more)
}

// readRunArgs is [readRun] with the flags args.
func readRunArgs(t *testing.T, args []string, stackFile func(string) string, image, more string) (codeRun, string) {
	t.Helper()
	return readRunDocuments(t, args, stackFile, nil, image, more)
}

// readRunDocuments is [readRunArgs] with the documents changed by change.
func readRunDocuments(t *testing.T, args []string, stackFile func(string) string, change func(map[string]any), image, more string) (codeRun, string) {
	t.Helper()
	var log string
	r := runFromCodeWith(t, func(string) []string {
		var docker string
		docker, log = fakeDocker(t)
		writeFile(t, filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "qory", "forager.yaml"),
			"wall:\n  adapter: docker\n  command: "+docker+"\n  helper: "+staticELF(t)+"\n  user: \"1000:1000\"\n  image: "+image+"\n"+more)
		return nil
	}, append([]string{"--home", filepath.Join(tempDir(t), "home")}, args...), stackFile, change)
	return r, log
}

// checkoutMounts is the mounts of spec that are, or contain, its working folder.
func checkoutMounts(spec session.SessionSpec) []wall.Mount {
	var out []wall.Mount
	for _, m := range spec.Mounts {
		if rel, err := filepath.Rel(m.Path, spec.Dir); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			out = append(out, m)
		}
	}
	return out
}

// TestAReadRunSeesTheCheckoutReadOnly is a walled run from a run code that only reads:
// its documents have access write and the stack declares its workflow with access read,
// with no access, or not at all, or its documents have access read and the stack
// declares its workflow write or write-no-push, or its documents have access
// write-no-push and the stack declares its workflow read or not at all. The session
// binds the workspace read-only, the checkout's mount is read-only, the checkout stays
// among the places the run may write, and Claude Code's settings deny the edit tools,
// allow the commands of a work item and qory destination clone on /qory/qory in Bash,
// allow reads of the folder of the clones, and set defaultMode to dontAsk.
func TestAReadRunSeesTheCheckoutReadOnly(t *testing.T) {
	for _, c := range []struct {
		name      string
		stackFile func(string) string
		change    func(map[string]any)
	}{
		{"access read", declares("read"), nil},
		{"no access", declares(""), nil},
		{"undeclared", nil, nil},
		{"lowered by the documents", declares("write"), lowered},
		{"write-no-push lowered by the documents", declares("write-no-push"), lowered},
		{"read by the stack, write-no-push in the documents", declares("read"), noPush},
		{"undeclared, write-no-push in the documents", nil, noPush},
	} {
		t.Run(c.name, func(t *testing.T) {
			r, _ := readRunDocuments(t, nil, c.stackFile, c.change, readImage, "")
			if !r.joined {
				t.Fatalf("%v (exit %d), want the join\n%s", r.err, cmd.ExitCode(r.err), r.out)
			}
			if !r.spec.WorkspaceReadOnly {
				t.Error("the session does not bind the workspace read-only")
			}
			if got := checkoutMounts(r.spec); len(got) != 1 || got[0] != (wall.Mount{Path: r.spec.Dir, ReadOnly: true}) {
				t.Errorf("the mounts of the checkout are %+v, want %s read-only alone", got, r.spec.Dir)
			}
			if !slices.Contains(r.spec.Written, r.spec.Dir) {
				t.Errorf("Written %q has no checkout %s", r.spec.Written, r.spec.Dir)
			}
			settings := settingsOf(t, r.spec.Args)
			wants(t, settings, `"Edit(/`+r.spec.Dir+`/**)"`, `"Edit(//workspace/**)"`, `"NotebookEdit"`,
				`"Bash(/qory/qory artifact *)"`, `"Bash(/qory/qory run verdict *)"`, `"Bash(/qory/qory work-item *)"`,
				`"Read(//tmp/qory-artifacts/**)"`, `"Edit(//tmp/qory-artifacts/**)"`, `"defaultMode": "dontAsk"`,
				`"Bash(/qory/qory destination *)"`, `"Read(//tmp/qory-destinations/**)"`)
			lacks(t, settings, `"Edit"`, `"Write"`, `"Bash(/qory/qory *)"`, `"Edit(//tmp/qory-destinations/**)"`, `"bypassPermissions"`)
		})
	}
}

// TestAReadRunOpensTheStoreToAComposedBlock is a read run whose module sets
// blockReadsOutsideWorkingDirectories in its settings, as the software factory's does: the
// compose keeps the setting, and the settings of the launch list the store and the folder
// of the clones in additionalDirectories, without which Read there fails on Claude Code.
func TestAReadRunOpensTheStoreToAComposedBlock(t *testing.T) {
	r := runFromCodeLinks(t, func(string) []string {
		docker, _ := fakeDocker(t)
		writeFile(t, filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "qory", "forager.yaml"),
			"wall:\n  adapter: docker\n  command: "+docker+"\n  helper: "+staticELF(t)+"\n  user: \"1000:1000\"\n  image: "+readImage+"\n")
		return nil
	}, []string{"--home", filepath.Join(tempDir(t), "home")}, declares("read"), nil, map[string]string{
		"examples/hello/modules/hello/settings/claude/settings.json": `{"permissions": {"blockReadsOutsideWorkingDirectories": true}}`,
	}, nil)
	if !r.joined {
		t.Fatalf("%v (exit %d), want the join\n%s", r.err, cmd.ExitCode(r.err), r.out)
	}
	wants(t, settingsOf(t, r.spec.Args), `"blockReadsOutsideWorkingDirectories": true`, `"additionalDirectories": [`, `"/tmp/qory-artifacts"`, `"/tmp/qory-destinations"`)
}

// TestAWriteWorkflowSeesTheCheckoutWritable is a walled run from a run code whose
// workflow the stack declares with access write and whose documents have access write:
// the workspace and the checkout's mount stay writable, and Claude Code's settings get
// defaultMode bypassPermissions and no rules from qory.
func TestAWriteWorkflowSeesTheCheckoutWritable(t *testing.T) {
	r := runFromCodeWith(t, func(string) []string {
		docker, _ := fakeDocker(t)
		writeFile(t, filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "qory", "forager.yaml"),
			"wall:\n  adapter: docker\n  command: "+docker+"\n  helper: "+staticELF(t)+"\n  user: \"1000:1000\"\n  image: "+readImage+"\n")
		return nil
	}, []string{"--home", filepath.Join(tempDir(t), "home")}, declares("write"), nil)
	if !r.joined {
		t.Fatalf("%v (exit %d), want the join\n%s", r.err, cmd.ExitCode(r.err), r.out)
	}
	if r.spec.WorkspaceReadOnly {
		t.Error("the session binds the workspace read-only")
	}
	if got := checkoutMounts(r.spec); len(got) != 1 || got[0] != (wall.Mount{Path: r.spec.Dir}) {
		t.Errorf("the mounts of the checkout are %+v, want %s writable alone", got, r.spec.Dir)
	}
	settings := settingsOf(t, r.spec.Args)
	wants(t, settings, `"defaultMode": "bypassPermissions"`)
	lacks(t, settings, "/qory/qory", "dontAsk", "NotebookEdit", "additionalDirectories", "qory-destinations")
}

// TestAWalledWriteSessionTurnsOffAComposedReadBlock is a walled write run whose module
// sets blockReadsOutsideWorkingDirectories in its settings, as the software factory's
// does: the settings of the launch set it to false. With it, Claude Code asks approval
// for a read outside the working folders also in bypassPermissions mode, and a session
// with nobody to answer is denied.
func TestAWalledWriteSessionTurnsOffAComposedReadBlock(t *testing.T) {
	r := runFromCodeLinks(t, func(string) []string {
		docker, _ := fakeDocker(t)
		writeFile(t, filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "qory", "forager.yaml"),
			"wall:\n  adapter: docker\n  command: "+docker+"\n  helper: "+staticELF(t)+"\n  user: \"1000:1000\"\n  image: "+readImage+"\n")
		return nil
	}, []string{"--home", filepath.Join(tempDir(t), "home")}, declares("write"), nil, map[string]string{
		"examples/hello/modules/hello/settings/claude/settings.json": `{"permissions": {"blockReadsOutsideWorkingDirectories": true}}`,
	}, nil)
	if !r.joined {
		t.Fatalf("%v (exit %d), want the join\n%s", r.err, cmd.ExitCode(r.err), r.out)
	}
	settings := settingsOf(t, r.spec.Args)
	wants(t, settings, `"defaultMode": "bypassPermissions"`, `"blockReadsOutsideWorkingDirectories": false`)
	lacks(t, settings, `"blockReadsOutsideWorkingDirectories": true`)
}

// noTarget leaves out the target of a run's documents, and with it access and
// target_version, so the workflow's access in the stack applies alone.
func noTarget(d map[string]any) {
	delete(d, "target")
	delete(d, "access")
	delete(d, "target_version")
}

// writeRuns are the runs from a run code of the workflow hello that do not only read
// the checkout, each with the access its stack file declares: one whose documents have
// access write, one whose documents have no target, so no access, one whose documents
// have access write-no-push, and the same with a workflow declared write-no-push.
var writeRuns = []struct {
	name, declared string
	change         func(map[string]any)
}{
	{"access write", "write", nil},
	{"no target", "write", noTarget},
	{"documents write-no-push", "write", noPush},
	{"workflow write-no-push, documents write", "write-no-push", nil},
	{"workflow and documents write-no-push", "write-no-push", noPush},
	{"workflow write-no-push, no target", "write-no-push", noTarget},
}

// stopText is the text of a stop in the form of a review session's stops: the cause, then
// the detail on a line indented by two spaces, then "; the code is used". A cause that is
// over 100 characters with "qory run: " goes on after its last ", so " on the next line.
func stopText(cause, detail string) string {
	if i := strings.LastIndex(cause, ", so "); i >= 0 && len("qory run: ")+len(cause) > 100 {
		cause = cause[:i+1] + "\n  " + cause[i+2:]
	}
	return cause + "\n  " + detail + "; the code is used"
}

// writeNeedsWallLine is the line of a run of [writeRuns] with no wall.
const writeNeedsWallLine = "The workflow hello writes to the checkout and the run has no wall,\n  so the run did not start\n  A run with no wall runs the agent as this machine's user; the code is used"

// TestAWriteRunWithNoWallStops is each run of [writeRuns] with no wall: it stops after
// the compose, before the image's fetch, the setup and the join, exit 1, with its line,
// and closes failed with write_needs_wall and -1.
func TestAWriteRunWithNoWallStops(t *testing.T) {
	for _, c := range writeRuns {
		t.Run(c.name, func(t *testing.T) {
			r := runFromCode(t, declares(c.declared), c.change)
			checkStopped(t, r, "", "write_needs_wall")
			wants(t, r.out+r.err.Error(), writeNeedsWallLine)
		})
	}
}

// TestAGatewayTakesTheCloseOfAWriteRunWithNoWall is each run of
// [TestAWriteRunWithNoWallStops] opened and closed at a gateway of Forager's in this
// process: the gateway accepts the close, so the last run.exited of the gateway's record
// and of the session's is failed with write_needs_wall and -1, and neither record
// contains batch_refused.
func TestAGatewayTakesTheCloseOfAWriteRunWithNoWall(t *testing.T) {
	atGateway(t)
	for _, c := range writeRuns {
		t.Run(c.name, func(t *testing.T) {
			r := runFromCode(t, declares(c.declared), c.change)
			checkStopped(t, r, "", "write_needs_wall")
			wants(t, r.out+r.err.Error(), writeNeedsWallLine)
			checkGatewayRecord(t, r, "write_needs_wall")
		})
	}
}

// TestAWriteRunBehindAWallStarts is each run of [writeRuns] behind a wall: it joins, with
// the workspace and the checkout's mount writable.
func TestAWriteRunBehindAWallStarts(t *testing.T) {
	for _, c := range writeRuns {
		t.Run(c.name, func(t *testing.T) {
			r, _ := readRunDocuments(t, nil, declares(c.declared), c.change, readImage, "")
			if !r.joined {
				t.Fatalf("%v (exit %d), want the join\n%s", r.err, cmd.ExitCode(r.err), r.out)
			}
			if r.spec.WorkspaceReadOnly {
				t.Error("the session binds the workspace read-only")
			}
			if got := checkoutMounts(r.spec); len(got) != 1 || got[0] != (wall.Mount{Path: r.spec.Dir}) {
				t.Errorf("the mounts of the checkout are %+v, want %s writable alone", got, r.spec.Dir)
			}
		})
	}
}

// TestAPersonsRunWithNoWallStarts is a run you start yourself, with no run code and no
// wall: it has no access, so the runtime starts and its exit status, 3, is the run's.
func TestAPersonsRunWithNoWallStarts(t *testing.T) {
	root := newCheckout(t)
	copyFixture(t, "two-modules", root)
	composedForFake(t, root, fakeRuntime(t))
	out, err := run(t, "run", "claude")
	if cmd.ExitCode(err) != 3 {
		t.Fatalf("run returned %v (exit %d), want the runtime's exit 3\n%s", err, cmd.ExitCode(err), out)
	}
	wants(t, out, "hello from ")
	lacks(t, out, "write_needs_wall")
}

// settingsOf is the value of --settings in args, Claude Code's settings as JSON.
func settingsOf(t *testing.T, args []string) string {
	t.Helper()
	i := slices.Index(args, "--settings")
	if i < 0 || i+1 >= len(args) {
		t.Fatalf("no --settings in %q", args)
	}
	return args[i+1]
}

// TestARunKeyRunSeesTheCheckoutWritable is a walled run given a run key and no run
// code, which starts no workflow: the workspace and the checkout's mount stay writable.
func TestARunKeyRunSeesTheCheckoutWritable(t *testing.T) {
	h := newHostFetch(t, "", "main")
	r := runSetUp(t, h, "", "", nil)
	if len(r.joins) != 1 {
		t.Fatalf("%d joins, %v (exit %d)\n%s", len(r.joins), r.err, cmd.ExitCode(r.err), r.out)
	}
	j := r.joins[0]
	if j.WorkspaceReadOnly {
		t.Error("the session binds the workspace read-only")
	}
	for _, m := range checkoutMounts(j) {
		if m.ReadOnly {
			t.Errorf("the checkout's mount %+v is read-only", m)
		}
	}
}

// readImage is the wall.image of a read run's forager.yaml: a reference.
const readImage = "example.com/agent:1"

// readImages is a wall.images section with an entry with nested Docker and one without.
const readImages = "  images:\n    nested:\n      ref: example.com/nested:1\n      runtime: sysbox-runc\n      docker: true\n" +
	"    plain:\n      ref: example.com/plain:1\n"

// Each of these is the image of a run on an entry of [readImages], as the gateway's run
// answer sets it.
var (
	nestedEntry = session.Image{Name: "nested", Ref: "example.com/nested:1", Runtime: "sysbox-runc", Docker: true}
	plainEntry  = session.Image{Name: "plain", Ref: "example.com/plain:1"}
)

// selectsImage has the policy of the runs of test t select image, [cmd.Nowhere]
// PolicyImage, for the rest of the test.
func selectsImage(t *testing.T, image string) {
	t.Helper()
	codePolicyImage = image
	t.Cleanup(func() { codePolicyImage = "" })
}

// atGateway has the runs of test t open at a gateway of Forager's in this process, for
// the rest of the test.
func atGateway(t *testing.T) {
	t.Helper()
	codeAtGateway = true
	t.Cleanup(func() { codeAtGateway = false })
}

// readRefusals are the runs from a run code of the workflow hello, which the stack does
// not declare, so read, that cannot see the checkout read-only: each with its wall.image
// and the rest of its wall section, "" for no wall, the image its policy selects, its
// reason and the line qory run prints.
var readRefusals = []struct {
	name, image, wall, policy, reason, line string
}{
	{"no wall", "", "", "", "read_needs_wall",
		"The workflow hello only reads the checkout and the run has no wall,\n  so the run did not start\n  A run with no wall mounts nothing read-only; the code is used"},
	{"setup inside", readImage, "  setup: inside\n", "", "read_needs_setup_outside",
		"The workflow hello only reads the checkout and wall.setup is inside,\n  so the run did not start\n  A setup inside runs in the agent's container, which sees the checkout read-only; the code is used"},
	{"nested Docker", pinnedImage, readImages, "nested", "read_needs_no_nested_docker",
		"The workflow hello only reads the checkout, so the run did not start\n  The image nested runs nested Docker, and beside it the checkout cannot be made read-only; the code is used"},
}

// refusedRead runs the run of a refusal of [readRefusals] with image and wall.
func refusedRead(t *testing.T, image, wall string) (codeRun, string) {
	t.Helper()
	return refusedDocuments(t, nil, nil, image, wall)
}

// refusedDocuments is [refusedRead] with the stack file changed by stackFile and the
// documents by change.
func refusedDocuments(t *testing.T, stackFile func(string) string, change func(map[string]any), image, wall string) (codeRun, string) {
	t.Helper()
	if image == "" {
		return runFromCode(t, stackFile, change), ""
	}
	return readRunDocuments(t, nil, stackFile, change, image, wall)
}

// checkStopped checks that r stopped before the join, exit 1, closed failed with reason
// and -1, made no call that starts anything, and that the fake docker's log, "" for no
// fake docker, shows no container started but the relay, which a real open starts
// before the compose.
func checkStopped(t *testing.T, r codeRun, log, reason string) {
	t.Helper()
	if r.joined || cmd.ExitCode(r.err) != 1 {
		t.Fatalf("%v (exit %d), want exit 1 before the join\n%s", r.err, cmd.ExitCode(r.err), r.out)
	}
	if want := []session.Outcome{{State: "failed", Reason: reason, ExitCode: -1}}; !slices.Equal(r.closes, want) {
		t.Errorf("the run closed with %v, want %v", r.closes, want)
	}
	for _, call := range []string{"fetch image", "setup env", "setup", "join"} {
		if slices.Contains(r.calls, call) {
			t.Errorf("the calls %v contain %s", r.calls, call)
		}
	}
	if log != "" {
		b, _ := os.ReadFile(log)
		for _, line := range strings.Split(string(b), "\n") {
			if (strings.HasPrefix(line, "run ") || strings.HasPrefix(line, "create ")) && !strings.Contains(line, "-relay ") {
				t.Errorf("docker started a container: %s", line)
			}
		}
	}
}

// checkGatewayRecord checks that the last run.exited of the gateway's record of r,
// events.jsonl, and of the session's, session.jsonl, is failed with reason and -1, and
// that neither record, nor r's output, contains batch_refused.
func checkGatewayRecord(t *testing.T, r codeRun, reason string) {
	t.Helper()
	dir := filepath.Join(r.open.RunsDir, r.open.RunID)
	for _, file := range []string{"events.jsonl", "session.jsonl"} {
		b, err := os.ReadFile(filepath.Join(dir, file))
		if err != nil {
			t.Fatal(err)
		}
		if got, want := lastExited(t, b), "failed/"+reason+"/-1"; got != want {
			t.Errorf("%s ends the run %s, want %s\n%s", file, got, want, b)
		}
		lacks(t, string(b), "batch_refused")
	}
	lacks(t, r.out, "batch_refused")
}

// TestAReadWorkflowThatCannotBeReadOnlyStops is a run from a run code of a read
// workflow with no wall, with wall.setup inside, and on an image with nested Docker that
// its policy selects while wall.image is a pinned reference: each stops after the
// compose, before the image's fetch, the setup and the join, exit 1, with its line,
// closes failed with its reason and -1, and starts no container.
func TestAReadWorkflowThatCannotBeReadOnlyStops(t *testing.T) {
	for _, c := range readRefusals {
		t.Run(c.name, func(t *testing.T) {
			selectsImage(t, c.policy)
			r, log := refusedRead(t, c.image, c.wall)
			checkStopped(t, r, log, c.reason)
			wants(t, r.out+r.err.Error(), c.line)
		})
	}
}

// TestALoweredRunThatCannotBeReadOnlyStops is each run of
// [TestAReadWorkflowThatCannotBeReadOnlyStops] with its workflow declared write and
// access read in its documents: no wall, wall.setup inside and an image with nested
// Docker each stop it in the same way, with the same line and reason, and no agent or
// container starts.
func TestALoweredRunThatCannotBeReadOnlyStops(t *testing.T) {
	for _, c := range readRefusals {
		t.Run(c.name, func(t *testing.T) {
			selectsImage(t, c.policy)
			r, log := refusedDocuments(t, declares("write"), lowered, c.image, c.wall)
			checkStopped(t, r, log, c.reason)
			wants(t, r.out+r.err.Error(), c.line)
		})
	}
}

// TestAGatewayTakesTheCloseOfAReadWorkflowThatCannotBeReadOnly is each run of
// [TestAReadWorkflowThatCannotBeReadOnlyStops] opened and closed at a gateway of
// Forager's in this process, whose policy selects the image: the gateway accepts the
// close, so the last run.exited of the gateway's record, events.jsonl, and of the
// session's, session.jsonl, is failed with the reason and -1, and neither record
// contains batch_refused.
func TestAGatewayTakesTheCloseOfAReadWorkflowThatCannotBeReadOnly(t *testing.T) {
	atGateway(t)
	for _, c := range readRefusals {
		t.Run(c.name, func(t *testing.T) {
			selectsImage(t, c.policy)
			r, _ := refusedRead(t, c.image, c.wall)
			checkStopped(t, r, "", c.reason)
			wants(t, r.out+r.err.Error(), c.line)
			checkGatewayRecord(t, r, c.reason)
		})
	}
}

// readImageRuns are the ways the image of a run from a run code is selected, each with
// its wall.image, its flags and the image its policy selects: run with an entry of
// [readImages] named entry, the other entry named other, which the selection must beat.
var readImageRuns = []struct {
	name  string
	image func(entry, other string) (wallImage string, args []string, policy string)
}{
	{"a policy over a pinned wall.image", func(entry, _ string) (string, []string, string) { return pinnedImage, nil, entry }},
	{"a policy over wall.image", func(entry, other string) (string, []string, string) { return other, nil, entry }},
	{"a policy over --image", func(entry, other string) (string, []string, string) {
		return pinnedImage, []string{"--image", other}, entry
	}},
	{"wall.image by name", func(entry, _ string) (string, []string, string) { return entry, nil, "" }},
	{"--image by name", func(entry, _ string) (string, []string, string) {
		return pinnedImage, []string{"--image", entry}, ""
	}},
	{"--image over wall.image", func(entry, other string) (string, []string, string) {
		return other, []string{"--image", entry}, ""
	}},
}

// TestAReadWorkflowStopsOnNestedDockerHoweverItsImageIsSelected is a run from a run
// code of a read workflow whose image is an entry of wall.images with docker: true,
// selected by the policy, --image or wall.image: with no gateway, and at a gateway of
// Forager's in this process, Image returns the whole entry, the run stops before the
// join, exit 1, closes failed with read_needs_no_nested_docker and -1, and starts no
// container. The line shows the entry's name.
func TestAReadWorkflowStopsOnNestedDockerHoweverItsImageIsSelected(t *testing.T) {
	const reason = "read_needs_no_nested_docker"
	for _, c := range readImageRuns {
		image, args, policy := c.image("nested", "plain")
		for where, gateway := range map[string]bool{"with no gateway": false, "at a gateway": true} {
			t.Run(c.name+" "+where, func(t *testing.T) {
				selectsImage(t, policy)
				if gateway {
					atGateway(t)
				}
				r, log := readRunArgs(t, args, nil, image, readImages)
				checkStopped(t, r, log, reason)
				wants(t, r.out+r.err.Error(), "image nested runs nested Docker")
				if r.image != nestedEntry {
					t.Errorf("Image returned %+v, want %+v", r.image, nestedEntry)
				}
				if gateway {
					checkGatewayRecord(t, r, reason)
				}
			})
		}
	}
}

// TestAReadWorkflowOnAnImageWithoutNestedDockerRuns is a walled run from a run code of a
// read workflow whose image is an entry of wall.images with no nested Docker, selected
// by the policy, --image or wall.image, over an entry with nested Docker where one is
// set: with no gateway, and at a gateway of Forager's in this process, the run joins
// with the checkout read-only.
func TestAReadWorkflowOnAnImageWithoutNestedDockerRuns(t *testing.T) {
	for _, c := range readImageRuns {
		image, args, policy := c.image("plain", "nested")
		for where, gateway := range map[string]bool{"with no gateway": false, "at a gateway": true} {
			t.Run(c.name+" "+where, func(t *testing.T) {
				selectsImage(t, policy)
				if gateway {
					atGateway(t)
				}
				r, _ := readRunArgs(t, args, nil, image, readImages)
				if !r.joined {
					t.Fatalf("%v (exit %d), want the join\n%s", r.err, cmd.ExitCode(r.err), r.out)
				}
				if !r.spec.WorkspaceReadOnly {
					t.Error("the session does not bind the workspace read-only")
				}
				if got := checkoutMounts(r.spec); len(got) != 1 || got[0] != (wall.Mount{Path: r.spec.Dir, ReadOnly: true}) {
					t.Errorf("the mounts of the checkout are %+v, want %s read-only alone", got, r.spec.Dir)
				}
				if r.image != plainEntry {
					t.Errorf("Image returned %+v, want %+v", r.image, plainEntry)
				}
			})
		}
	}
}

// listsRepositories has the documents of the runs of test t set the target
// example-org/hello, so each run fetches it and has a setup, for the rest of the test.
func listsRepositories(t *testing.T) {
	t.Helper()
	codeTarget = "example-org/hello"
	t.Cleanup(func() { codeTarget = "" })
}

// removesSetupWith has each run of test t use remove as its RemoveSetup, for the rest of
// the test.
func removesSetupWith(t *testing.T, remove func(context.Context) error) {
	t.Helper()
	codeRemoveSetup = remove
	t.Cleanup(func() { codeRemoveSetup = nil })
}

// onlyCalls is calls with every call that is not in want left out.
func onlyCalls(calls, want []string) []string {
	var out []string
	for _, c := range calls {
		if slices.Contains(want, c) {
			out = append(out, c)
		}
	}
	return out
}

// TestAReadRunRemovesTheSetupContainerBeforeTheJoin is a walled read run, one with a
// setup, and one whose run configuration lists no repositories, which has none: the run
// removes the setup container after the setup and before the join, with no step open,
// which the fake's RemoveSetup checks, and with no condition on the setup.
func TestAReadRunRemovesTheSetupContainerBeforeTheJoin(t *testing.T) {
	order := []string{"setup", "remove setup", "join"}
	for name, c := range map[string]struct {
		lists bool
		want  []string
	}{
		"with a setup": {true, order},
		"with none":    {false, []string{"remove setup", "join"}},
	} {
		t.Run(name, func(t *testing.T) {
			if c.lists {
				listsRepositories(t)
			}
			r, _ := readRun(t, nil, readImage, "")
			if !r.joined {
				t.Fatalf("%v (exit %d), want the join\n%s", r.err, cmd.ExitCode(r.err), r.out)
			}
			if got := onlyCalls(r.calls, order); !slices.Equal(got, c.want) {
				t.Errorf("the calls %v, want %v", got, c.want)
			}
		})
	}
}

// TestAReadRunsSetupWorksInACopy is a read run with a setup that writes a key and a file: both
// stay in the copy, the agent has the copy read-only, the person's repository stays as it was,
// and nothing comes back.
func TestAReadRunsSetupWorksInACopy(t *testing.T) {
	listsRepositories(t)
	canary := filepath.Join(tempDir(t), "canary")
	var setupDir, root string
	codeSetup = func(spec session.SetupSpec) error {
		setupDir = spec.Dir
		root, _ = os.Getwd()
		config := filepath.Join(spec.Dir, ".git", "config")
		data, err := os.ReadFile(config)
		if err != nil {
			return err
		}
		writeFile(t, config, string(data)+"[core]\n\tfsmonitor = touch "+canary+"\n")
		writeFile(t, filepath.Join(spec.Dir, "setup.txt"), "the setup\n")
		return nil
	}
	t.Cleanup(func() { codeSetup = nil })
	r, _ := readRun(t, nil, readImage, "")
	if !r.joined {
		t.Fatalf("%v (exit %d), want the join\n%s", r.err, cmd.ExitCode(r.err), r.out)
	}
	if setupDir == "" || setupDir == root {
		t.Fatalf("the setup ran in %q, the checkout is %q", setupDir, root)
	}
	if r.spec.Dir != setupDir || !r.spec.WorkspaceReadOnly {
		t.Errorf("the session starts in %s, read-only %v; the setup ran in %s", r.spec.Dir, r.spec.WorkspaceReadOnly, setupDir)
	}
	for _, m := range checkoutMounts(r.spec) {
		if !m.ReadOnly {
			t.Errorf("the session has the read-write mount %s", m.Path)
		}
		if m.Path == root {
			t.Errorf("the session has the checkout %s", root)
		}
	}
	data, err := os.ReadFile(filepath.Join(root, ".git", "config"))
	if err != nil {
		t.Fatal(err)
	}
	lacks(t, string(data), canary)
	if _, err := os.Lstat(filepath.Join(root, "setup.txt")); err == nil {
		t.Error("the setup's file reached the checkout")
	}
	if got := gitOutput(t, root, "for-each-ref", "refs/heads/qory/"); got != "" {
		t.Errorf("a branch came back: %s", got)
	}
	if _, err := os.Lstat(setupDir); err == nil {
		t.Errorf("the copy %s stays", setupDir)
	}
}

// TestAReadRunWithAReadWriteMountStops is a read run with a read-write mount from --mount: the
// run stops with exit 2, before the join, with the cause alone. A read-only mount passes.
func TestAReadRunWithAReadWriteMountStops(t *testing.T) {
	mount := tempDir(t)
	t.Run("read-write", func(t *testing.T) {
		r, _ := readRunArgs(t, []string{"--mount", mount}, nil, readImage, "")
		if r.joined || cmd.ExitCode(r.err) != cmd.ExitInput {
			t.Fatalf("%v (exit %d), want exit %d before the join\n%s", r.err, cmd.ExitCode(r.err), cmd.ExitInput, r.out)
		}
		wants(t, r.err.Error(), stopText("The mount "+mount+" is writable, so the run did not start", "A walled run reads the checkout or works in a copy of it, and a writable mount lets the agent write the machine's files"))
	})
	t.Run("read-only", func(t *testing.T) {
		r, _ := readRunArgs(t, []string{"--mount", mount + ":ro"}, nil, readImage, "")
		if !r.joined {
			t.Fatalf("%v (exit %d), want the join\n%s", r.err, cmd.ExitCode(r.err), r.out)
		}
	})
}

// TestAReadRunAtTheHomeFolderStops is a read run with no setup in a checkout that is the home
// folder or contains it, which it would bind: the run stops before the join, with the
// cause alone. With a setup, the run binds a copy and passes.
func TestAReadRunAtTheHomeFolderStops(t *testing.T) {
	for name, below := range map[string]string{"at the home folder": "", "above the home folder": "below"} {
		t.Run(name, func(t *testing.T) {
			var docker string
			r := runFromCodeWith(t, func(string) []string {
				root, err := os.Getwd()
				if err != nil {
					t.Fatal(err)
				}
				t.Setenv("HOME", filepath.Join(root, below))
				t.Setenv("XDG_STATE_HOME", tempDir(t))
				t.Setenv("XDG_CACHE_HOME", tempDir(t))
				docker, _ = fakeDocker(t)
				writeFile(t, filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "qory", "forager.yaml"),
					"wall:\n  adapter: docker\n  command: "+docker+"\n  helper: "+staticELF(t)+"\n  user: \"1000:1000\"\n  image: "+readImage+"\n")
				return nil
			}, []string{"--home", filepath.Join(tempDir(t), "home")}, nil, nil)
			if r.joined || cmd.ExitCode(r.err) != cmd.ExitInput {
				t.Fatalf("%v (exit %d), want exit %d before the join\n%s", r.err, cmd.ExitCode(r.err), cmd.ExitInput, r.out)
			}
			// The first line wraps at ", so " when it is long, see [stopText].
			joined := strings.ReplaceAll(r.err.Error(), ",\n  so the run", ", so the run")
			wants(t, joined, "The folder ", "your home folder", ", so the run did not start\n  A read run binds the folder into the agent's container; the code is used")
		})
	}
}

// TestACodeWriteRunAtTheHomeFolderStops is a walled write run from a run code, which gets
// no copy and binds the checkout itself, in a checkout that is the home folder or contains
// qory's state directory: the run stops before the join, exit 2, with the cause first, and
// closes failed with no reason and -1, as a read run at the home folder does. A checkout
// that is neither joins.
func TestACodeWriteRunAtTheHomeFolderStops(t *testing.T) {
	for name, c := range map[string]struct {
		home, cache bool
		state       string
		want        string
	}{
		"at the home folder":                {home: true, want: "is your home folder"},
		"above qory's state directory":      {state: "state", want: "contains qory's state directory "},
		"above the runs' copies":            {cache: true, want: "contains the folder of the runs' copies "},
		"in a folder that contains neither": {},
	} {
		t.Run(name, func(t *testing.T) {
			r := runFromCodeWith(t, func(string) []string {
				root, err := os.Getwd()
				if err != nil {
					t.Fatal(err)
				}
				t.Setenv("HOME", tempDir(t))
				if c.home {
					t.Setenv("HOME", root)
				}
				t.Setenv("XDG_STATE_HOME", tempDir(t))
				if c.state != "" {
					t.Setenv("XDG_STATE_HOME", filepath.Join(root, c.state))
				}
				t.Setenv("XDG_CACHE_HOME", tempDir(t))
				if c.cache {
					cacheIn(t, filepath.Join(root, "cache"))
				}
				docker, _ := fakeDocker(t)
				writeFile(t, filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "qory", "forager.yaml"),
					"wall:\n  adapter: docker\n  command: "+docker+"\n  helper: "+staticELF(t)+"\n  user: \"1000:1000\"\n  image: "+readImage+"\n")
				return nil
			}, []string{"--home", filepath.Join(tempDir(t), "home")}, declares("write"), nil)
			if c.want == "" {
				if !r.joined {
					t.Fatalf("%v (exit %d), want the join\n%s", r.err, cmd.ExitCode(r.err), r.out)
				}
				return
			}
			if r.joined || cmd.ExitCode(r.err) != cmd.ExitInput {
				t.Fatalf("%v (exit %d), want exit %d before the join\n%s", r.err, cmd.ExitCode(r.err), cmd.ExitInput, r.out)
			}
			// The first line wraps at ", so " when it is long, see [stopText].
			joined := strings.ReplaceAll(r.err.Error(), ",\n  so the run", ", so the run")
			wants(t, joined, "The folder ", c.want, ", so the run did not start\n  A write run from a run code binds the folder into the agent's container; the code is used")
			if want := (session.Outcome{State: "failed", ExitCode: -1}); len(r.closes) != 1 || r.closes[0] != want {
				t.Errorf("the closes %+v, want %+v", r.closes, want)
			}
		})
	}
}

// cacheIn makes the user cache folder, as os.UserCacheDir finds it, lie in dir, with HOME outside
// dir: on macOS through a link from Library in a new home folder, elsewhere with XDG_CACHE_HOME.
func cacheIn(t *testing.T, dir string) {
	t.Helper()
	if runtime.GOOS != "darwin" {
		t.Setenv("XDG_CACHE_HOME", dir)
		return
	}
	if err := os.MkdirAll(filepath.Join(dir, "Caches"), 0o755); err != nil {
		t.Fatal(err)
	}
	home := tempDir(t)
	if err := os.Symlink(dir, filepath.Join(home, "Library")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
}

// TestAWriteRunKeepsTheSetupContainer is a walled write run with a setup: it never calls
// RemoveSetup, so the setup container stays up.
func TestAWriteRunKeepsTheSetupContainer(t *testing.T) {
	listsRepositories(t)
	r, _ := readRun(t, declares("write"), readImage, "")
	if !r.joined {
		t.Fatalf("%v (exit %d), want the join\n%s", r.err, cmd.ExitCode(r.err), r.out)
	}
	if got, want := onlyCalls(r.calls, []string{"setup", "remove setup", "join"}), []string{"setup", "join"}; !slices.Equal(got, want) {
		t.Errorf("the calls %v, want %v", got, want)
	}
}

// TestAReadRunWhoseSetupContainerStaysStops is a read run whose RemoveSetup fails: it
// stops before the join, exit 1, closes failed with read_needs_setup_removed and -1, and
// its line has the error, with a phrase in place of an error that contains a secret.
func TestAReadRunWhoseSetupContainerStaysStops(t *testing.T) {
	const head = "The setup container of this run was not removed, so the session did not start\n  A process in the container could write the checkout: "
	const tail = "; the code is used"
	secret := "qak_" + strings.Repeat("a", 43)
	for name, c := range map[string]struct {
		err  error
		want string
	}{
		"an error":                   {errors.New("the removal failed"), "the removal failed"},
		"an error that has a secret": {errors.New("the removal failed with " + secret), "(a value that contains an access key secret)"},
	} {
		t.Run(name, func(t *testing.T) {
			listsRepositories(t)
			removesSetupWith(t, func(context.Context) error { return c.err })
			r, _ := readRun(t, nil, readImage, "")
			checkRemovalStopped(t, r, session.Outcome{State: "failed", Reason: "read_needs_setup_removed", ExitCode: -1}, 1)
			wants(t, r.out+r.err.Error(), head+c.want+tail)
			lacks(t, r.out+r.err.Error(), secret)
		})
	}
}

// TestAGatewayTakesTheCloseOfAReadRunWhoseSetupContainerStays is the run of
// [TestAReadRunWhoseSetupContainerStaysStops] at a gateway of Forager's in this process:
// the gateway accepts the close, so the records end with the reason and contain no
// batch_refused.
func TestAGatewayTakesTheCloseOfAReadRunWhoseSetupContainerStays(t *testing.T) {
	atGateway(t)
	listsRepositories(t)
	removesSetupWith(t, func(context.Context) error { return errors.New("the removal failed") })
	r, _ := readRun(t, nil, readImage, "")
	const reason = "read_needs_setup_removed"
	checkRemovalStopped(t, r, session.Outcome{State: "failed", Reason: reason, ExitCode: -1}, 1)
	checkGatewayRecord(t, r, reason)
}

// checkRemovalStopped checks that r, a run that reached RemoveSetup, stopped before the
// join with the exit status code and closed with out alone.
func checkRemovalStopped(t *testing.T, r codeRun, out session.Outcome, code int) {
	t.Helper()
	if r.joined || cmd.ExitCode(r.err) != code {
		t.Fatalf("%v (exit %d), want exit %d before the join\n%s", r.err, cmd.ExitCode(r.err), code, r.out)
	}
	if !slices.Equal(r.closes, []session.Outcome{out}) {
		t.Errorf("the run closed with %v, want %v", r.closes, out)
	}
	if slices.Contains(r.calls, "join") || !slices.Contains(r.calls, "remove setup") {
		t.Errorf("the calls: %v", r.calls)
	}
}

// TestASetupLimitDuringTheSetupContainersRemovalEndsAsInASetup is a read run whose setup's
// limit, made 15s here, ends while RemoveSetup runs: RemoveSetup's context ends at the
// limit, and the run takes the path of a setup that the limit cut short: cancelled with
// timeout, exit 124, and the line of the setup's limit, which names the removal, with no
// read_needs_setup_removed. The session's time limit of 1h does not change it.
func TestASetupLimitDuringTheSetupContainersRemovalEndsAsInASetup(t *testing.T) {
	listsRepositories(t)
	removesSetupWith(t, func(ctx context.Context) error {
		<-ctx.Done()
		return fmt.Errorf("the removal stopped: %w", ctx.Err())
	})
	defer cmd.SetSetupLimit(15 * time.Second)()
	r, _ := readRunDocuments(t, nil, func(s string) string { return s + "workflows:\n  hello: {name: Hello}\n" }, func(d map[string]any) { d["time_limit_minutes"] = 60 }, readImage, "")
	checkRemovalStopped(t, r, session.Outcome{State: "cancelled", Reason: "timeout", ExitCode: 124}, 124)
	wants(t, r.out+r.err.Error(), "✗ the run was cancelled during the removal of the setup container:\n  the steps before ")
	lacks(t, r.out+r.err.Error(), "read_needs_setup_removed")
}

// TestASignalDuringTheSetupContainersRemovalEndsAsInASetup is a read run that gets
// SIGINT while RemoveSetup runs: the run takes the path of a setup that a signal cut
// short: cancelled with interrupted, exit 1, and the line of the signal, with no
// read_needs_setup_removed.
func TestASignalDuringTheSetupContainersRemovalEndsAsInASetup(t *testing.T) {
	listsRepositories(t)
	removesSetupWith(t, func(ctx context.Context) error {
		if err := syscall.Kill(os.Getpid(), syscall.SIGINT); err != nil {
			return err
		}
		<-ctx.Done()
		return fmt.Errorf("the removal stopped: %w", ctx.Err())
	})
	r, _ := readRun(t, nil, readImage, "")
	checkRemovalStopped(t, r, session.Outcome{State: "cancelled", Reason: "interrupted", ExitCode: -1}, 1)
	wants(t, r.out+r.err.Error(), "the run was cancelled: qory run got SIGINT before ")
	lacks(t, r.out+r.err.Error(), "read_needs_setup_removed")
}

// TestAWalledCodexReadRunWithNoRepositoriesHasNoSetup is a walled Codex run from a run code
// that only reads and lists no repositories: its workspace is bound read-only, and Forager
// runs no setup step beside it, so its session joins with no setup.
func TestAWalledCodexReadRunWithNoRepositoriesHasNoSetup(t *testing.T) {
	r := runFromCodeLinks(t, func(string) []string {
		docker, _ := fakeDocker(t)
		writeFile(t, filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "qory", "forager.yaml"),
			"wall:\n  adapter: docker\n  command: "+docker+"\n  helper: "+staticELF(t)+"\n  user: \"1000:1000\"\n  image: "+readImage+"\n")
		return nil
	}, []string{"--home", filepath.Join(tempDir(t), "home")}, declares("read"), func(d map[string]any) {
		d["run_settings"] = map[string]any{"runtime": "codex"}
	}, map[string]string{
		"examples/hello/modules/hello/skills/workflow-hello/SKILL.md": "---\nname: workflow-hello\ndescription: Say hello.\n---\n\nSay hello.\n",
	}, nil)
	if !r.joined {
		t.Fatalf("%v (exit %d), want the join\n%s", r.err, cmd.ExitCode(r.err), r.out)
	}
	wants(t, r.out, " on codex\n")
	if !r.spec.WorkspaceReadOnly || len(r.spec.Setup) != 0 || len(r.spec.SetupRunner) != 0 {
		t.Errorf("read-only %v, setup %q through %q", r.spec.WorkspaceReadOnly, r.spec.Setup, r.spec.SetupRunner)
	}
}
