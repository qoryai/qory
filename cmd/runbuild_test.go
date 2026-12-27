package cmd_test

import (
	"context"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/qoryai/forager/accesskey"
	"github.com/qoryai/forager/event"
	codes "github.com/qoryai/forager/refusal"
	"github.com/qoryai/forager/server"
	"github.com/qoryai/forager/session"
	"github.com/qoryai/forager/wall"
	"github.com/qoryai/integrations/contracts"

	"github.com/qoryai/qory/cmd"
	"github.com/qoryai/qory/internal/pool/prebuild"
	"github.com/qoryai/qory/internal/preparation"
	"github.com/qoryai/qory/internal/proxygit"
	"github.com/qoryai/qory/internal/proxygit/proxygittest"
)

// buildAgent is a wall.image pinned by its digest.
const buildAgent = "registry.example.com/agents/qory@sha256:1111111111111111111111111111111111111111111111111111111111111111"

// buildImages are wall.images with the image a build runs in, wall.prebuild_image
// naming it, and wall.images_allow covering the built image's place, as lines of the
// wall section.
const buildImages = "  images:\n    prebuild: {ref: registry.example.com/agents/prebuild@sha256:3333333333333333333333333333333333333333333333333333333333333333, runtime: sysbox-runc, docker: true}\n  prebuild_image: prebuild\n  images_allow: [registry.example.com/targets/]\n"

// The places of the documents' build, see [withBuild], the digests a build's result has
// for them, and the result, as qory run prebuild-step writes it.
const (
	buildTarget      = "registry.example.com/targets/0123456789abcdef"
	buildEnvironment = "registry.example.com/environments/0123456789abcdef"
	buildDigest      = "sha256:4444444444444444444444444444444444444444444444444444444444444444"
	buildEnvDigest   = "sha256:5555555555555555555555555555555555555555555555555555555555555555"
	builtResult      = `{"target":{"name":"` + buildTarget + `","digest":"` + buildDigest + `","size":42},"environment":{"name":"` + buildEnvironment + `","digest":"` + buildEnvDigest + `"}}`
)

// The development container configuration of the target of a run that builds, see
// [buildFiles], and its environment_ref: the id of the blob .devcontainer.json, as git
// hash-object gives it.
const (
	buildConfig = `{"image":"registry.example.com/base:1"}` + "\n"
	buildEnvRef = "c17c9c60fb533e2c1e89cea4e91faa994bc43b63"
)

// buildFiles are the files a target that builds has besides the module hello: its
// configuration, [buildConfig], as .devcontainer.json.
func buildFiles() map[string]string { return map[string]string{".devcontainer.json": buildConfig} }

// withBuild sets the documents' build, with its places under registry.example.com and the
// environment_ref of [buildFiles].
func withBuild(d map[string]any) {
	d["build"] = map[string]any{
		"environment_ref":         buildEnvRef,
		"image_destination":       buildTarget,
		"environment_destination": buildEnvironment,
	}
}

// withBuildSet is [withBuild] with the build's member set to value.
func withBuildSet(member string, value any) func(map[string]any) {
	return func(d map[string]any) {
		withBuild(d)
		d["build"].(map[string]any)[member] = value
	}
}

// buildYAML is a forager.yaml whose wall runs the fake docker docker, with every setting a
// run that builds takes, and wall.image image.
func buildYAML(t *testing.T, docker, image string) string {
	t.Helper()
	return "pool:\n  registry: registry.example.com\n  run_config: /srv/pool/runs\nwall:\n  adapter: docker\n  command: " + docker +
		"\n  helper: " + staticELF(t) + "\n  image: " + image + "\n  user: \"1000:1000\"\n" + buildImages
}

// standIn is a build join that writes result, when not "", to its out folder, its one
// mount, as qory run prebuild-step does, and exits code.
func standIn(t *testing.T, result string, code int) func(context.Context, session.SessionSpec) (*session.Result, error) {
	return func(_ context.Context, spec session.SessionSpec) (*session.Result, error) {
		if result != "" {
			writeFile(t, filepath.Join(spec.Mounts[0].Path, "result.json"), result)
		}
		state := event.StateSucceeded
		if code != 0 {
			state = event.StateFailed
		}
		return &session.Result{State: state, ExitCode: code}, nil
	}
}

// buildRepo is a [pushRepo] at access whose documents have a build, on a machine with every
// setting the build takes, under the server's policy; its build join writes
// [builtResult].
func buildRepo(t *testing.T, access string) *pushRepo {
	t.Helper()
	return buildRepoWith(t, access, buildFiles())
}

// buildRepoWith is [buildRepo] with the files in the target in place of [buildFiles].
func buildRepoWith(t *testing.T, access string, files map[string]string) *pushRepo {
	t.Helper()
	p := newPushRepoWith(t, access, files)
	docker, _ := fakeDocker(t)
	writeFile(t, filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "qory", "forager.yaml"), buildYAML(t, docker, buildAgent))
	p.change = withBuild
	p.policySource = "fetched"
	p.buildJoin = standIn(t, builtResult, 0)
	return p
}

// before fails the test unless first comes before then in calls, each once.
func before(t *testing.T, calls []string, first, then string) {
	t.Helper()
	i, j := slices.Index(calls, first), slices.Index(calls, then)
	if i < 0 || j < 0 || i > j {
		t.Errorf("%q is not before %q in %q", first, then, calls)
	}
}

// TestARunWithABuildNeedsTheMachinesBuildSettings is a run from a run code whose documents
// have a build, on machines whose forager.yaml lacks a setting the build takes: wall.image,
// wall.user or wall.prebuild_image, or a pool.registry that the build's places are not
// under. The run stops before any container starts, with the fix on its line, exit 1, and
// closes failed machine_setup_invalid. With every setting, wall.image by a tag too, and
// with a mapping entry of wall.images_allow alone covering image_destination, the run
// builds and goes on to its session.
func TestARunWithABuildNeedsTheMachinesBuildSettings(t *testing.T) {
	const wallLine = "qory run: set wall.image, wall.user and wall.prebuild_image in forager.yaml: qory needs them to build the target's image; the code is used\n"
	const registry = "pool:\n  registry: registry.example.com/targets\n  run_config: /srv/pool/runs\n"
	for _, c := range []struct {
		// pool is the pool section of forager.yaml, wall the lines of its wall section after
		// the adapter, the command and the helper.
		name, pool, wall, want string
	}{
		{"no user", "", "  image: " + buildAgent + "\n" + buildImages, wallLine},
		{"no prebuild image", "", "  image: " + buildAgent + "\n  user: \"1000:1000\"\n", wallLine},
		{"places off the registry", registry, "  image: " + buildAgent + "\n  user: \"1000:1000\"\n" + buildImages,
			"qory run: set pool.registry to the registry of Qory Apiary's QORY_REGISTRY, or ask its instance admin: the run's environment_destination is not under \"registry.example.com/targets\"; the code is used\n"},
		{"no images_allow for the built image", "", "  image: " + buildAgent + "\n  user: \"1000:1000\"\n" + strings.Replace(buildImages, "registry.example.com/targets/", "registry.example.com/other/", 1),
			"qory run: add registry.example.com/targets/0123456789abcdef to wall.images_allow in forager.yaml: a run that builds its target's image starts in the image it pushes there; the code is used\n"},
		{"every setting", "pool:\n  registry: registry.example.com\n  run_config: /srv/pool/runs\n", "  image: " + buildAgent + "\n  user: \"1000:1000\"\n" + buildImages, ""},
		{"image by tag", "", "  image: example.com/agent:1\n  user: \"1000:1000\"\n" + buildImages, ""},
		{"a mapping entry of images_allow for the built image", "", "  image: " + buildAgent + "\n  user: \"1000:1000\"\n" + strings.Replace(buildImages, "[registry.example.com/targets/]", "[registry.example.com/other/, {prefix: registry.example.com/targets/, runtime: sysbox-runc, docker: true}]", 1), ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			p := newPushRepoWith(t, "read", buildFiles())
			docker, log := fakeDocker(t)
			writeFile(t, filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "qory", "forager.yaml"),
				c.pool+"wall:\n  adapter: docker\n  command: "+docker+"\n  helper: "+staticELF(t)+"\n"+c.wall)
			p.change = withBuild
			p.policySource = "fetched"
			p.buildJoin = standIn(t, builtResult, 0)
			joined := false
			r := p.run(t, func(string) { joined = true }, nil)
			if c.want == "" {
				if r.err != nil {
					t.Fatalf("%v\n%s", r.err, r.out)
				}
				if len(r.closes) != 1 || r.closes[0].Reason == string(contracts.EndCodeMachineSetupInvalid) {
					t.Errorf("the run closed with %+v", r.closes)
				}
				before(t, r.calls, "build join", "setup")
				if !joined {
					t.Error("the session did not join")
				}
				return
			}
			if cmd.ExitCode(r.err) != 1 {
				t.Errorf("%v (exit %d), want 1\n%s", r.err, cmd.ExitCode(r.err), r.out)
			}
			wants(t, r.out, c.want)
			wantsMachineSetupInvalid(t, r.closes, r.calls)
			wantsNoEngineCommand(t, log)
			if slices.Contains(r.calls, "build join") {
				t.Errorf("the build joined: %q", r.calls)
			}
		})
	}
}

// TestARunWithABuildNeedsTheMachinesBuildSettingsWithNoWall is a run from a run code whose
// documents have a build, on a machine whose forager.yaml has no wall section, or with the
// build's settings and --wall none: the run stops with the line that it needs a wall,
// exit 1, closes failed machine_setup_invalid, and its session never joins.
func TestARunWithABuildNeedsTheMachinesBuildSettingsWithNoWall(t *testing.T) {
	const pool = "pool:\n  registry: registry.example.com\n  run_config: /srv/pool/runs\n"
	for name, flags := range map[string][]string{"no wall section": nil, "--wall none": {"--wall", "none"}} {
		t.Run(name, func(t *testing.T) {
			p := newPushRepo(t, "read")
			yaml := pool
			if flags != nil {
				docker, _ := fakeDocker(t)
				yaml = buildYAML(t, docker, buildAgent)
			}
			writeFile(t, filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "qory", "forager.yaml"), yaml)
			p.flags = append(p.flags, flags...)
			p.change = withBuild
			r := p.run(t, func(string) { t.Error("the session joined") }, nil)
			if cmd.ExitCode(r.err) != 1 {
				t.Errorf("%v (exit %d), want 1\n%s", r.err, cmd.ExitCode(r.err), r.out)
			}
			wants(t, r.out, "qory run: set wall.adapter to docker in forager.yaml, with no --wall none: a run that builds its target's image runs behind a wall; the code is used\n")
			wantsMachineSetupInvalid(t, r.closes, r.calls)
		})
	}
}

// TestARunBuildsItsImageBeforeAnythingReadsIt is a read run whose documents have a build.
// It opens with wall.image as its default, the whole wall.images table, and
// wall.prebuild_image to start in. The fetch step fetches the head of the target's
// default branch into a build folder in qory's state directory, after a line that says
// so, and exits before the compose. The build join comes next: it gets no variable, an
// empty environment, the build folder and its out folder alone. Then
// dev.qory.run.built has the built image by the digest of its result, the fetched
// commit and the environment_ref, the run switches to that image, and only then fetches
// its image and joins session 1, which sees the checkout read-only. The build folder is
// gone once the run ends.
func TestARunBuildsItsImageBeforeAnythingReadsIt(t *testing.T) {
	p := buildRepo(t, "read")
	var open session.OpenSpec
	p.onOpen = func(s session.OpenSpec) { open = s }
	var builds []session.SessionSpec
	// was is the checkout as the build starts, and now as session 1 joins: the build
	// writes into the build folder alone.
	var was, now string
	p.buildJoin = func(ctx context.Context, s session.SessionSpec) (*session.Result, error) {
		builds = append(builds, s)
		was = checkoutState(t, p.h.dir)
		return standIn(t, builtResult, 0)(ctx, s)
	}
	var built []session.Built
	p.built = func(b session.Built) error {
		built = append(built, b)
		return nil
	}
	var refs []string
	p.switchImage = func(_ context.Context, ref string) (session.Image, error) {
		refs = append(refs, ref)
		return session.Image{Ref: ref}, nil
	}
	var agent session.SessionSpec
	p.mountsOf = func(s session.SessionSpec) { agent = s }
	// calls is the run's calls when session 1 joins.
	var calls []string
	p.onCall = func(call string) { calls = append(calls, call) }
	var atJoin []string
	r := p.run(t, func(string) { atJoin, now = slices.Clone(calls), checkoutState(t, p.h.dir) }, nil)
	if r.err != nil {
		t.Fatalf("%v\n%s", r.err, r.out)
	}
	if open.Image != buildAgent || open.StartImage != "prebuild" || len(open.Images) != 1 || open.Images[0].Name != "prebuild" {
		t.Errorf("the run opened with the image %q, start %q, images %+v", open.Image, open.StartImage, open.Images)
	}
	for _, pair := range [][2]string{{"host proxy closed", "build join"}, {"build join", "built"}, {"built", "switch image"}, {"switch image", "fetch image"}, {"fetch image", "setup"}} {
		before(t, r.calls, pair[0], pair[1])
	}
	if !slices.Contains(atJoin, "fetch image") {
		t.Errorf("session 1 joined after the calls %q", atJoin)
	}
	switched := slices.Index(r.calls, "switch image")
	for _, call := range r.calls[:max(switched, 0)] {
		if call == "setup" || call == "join" || call == "fetch image" || strings.HasPrefix(call, "run ") {
			t.Errorf("the run called %s before the switch: %q", call, r.calls)
		}
	}
	// The fetch step, with the build's line and the fetch, exits before the compose.
	var kinds []string
	fetchLog := ""
	for _, e := range r.steps {
		switch {
		case e.Type == "step_started":
			kinds = append(kinds, e.Kind)
		case e.Type == "log" && len(kinds) == 1:
			fetchLog += e.Line
		}
	}
	if len(kinds) < 2 || kinds[0] != event.StepFetch || kinds[1] != event.StepCompose {
		t.Errorf("the steps are %q", kinds)
	}
	wants(t, fetchLog, "qory run: fetching "+proxygittest.Host+"/acme/site at its default branch's head to build the environment image\n")
	lacks(t, r.out, "development container configuration changed", "shares none")
	if len(builds) != 1 {
		t.Fatalf("%d build joins", len(builds))
	}
	b := builds[0]
	folder := filepath.Join(os.Getenv("XDG_STATE_HOME"), "qory", "pool", "runs", r.runID)
	real, _ := filepath.EvalSymlinks(filepath.Dir(folder))
	if b.Dir != filepath.Join(real, r.runID, "work") || !slices.Equal(b.Written, []string{b.Dir, filepath.Join(real, r.runID, "out")}) || len(b.Mounts) != 1 || b.Mounts[0].Path != filepath.Join(real, r.runID, "out") {
		t.Errorf("the build join works in %s, writes %q, mounts %+v", b.Dir, b.Written, b.Mounts)
	}
	if !b.Build || b.Runtime != nil || b.Env == nil || len(b.Env) != 0 || !reflect.DeepEqual(b.Variables, session.Variables{}) || b.LaunchFixed != nil || b.LaunchDefaults != nil || b.Timeout != prebuild.JoinLimit {
		t.Errorf("the build join has build %v, env %q, variables %+v, launch %q %q, time limit %s", b.Build, b.Env, b.Variables, b.LaunchFixed, b.LaunchDefaults, b.Timeout)
	}
	if !slices.Equal(b.ForagerFiles, []string{filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "qory")}) {
		t.Errorf("the build join's Forager files are %q", b.ForagerFiles)
	}
	want := session.Built{Image: buildTarget + "@" + buildDigest, Size: 42, Commit: p.first, EnvironmentRef: buildEnvRef, EnvironmentImage: buildEnvironment + "@" + buildEnvDigest}
	if len(built) != 1 || built[0] != want {
		t.Errorf("built %+v, want %+v", built, want)
	}
	if !slices.Equal(refs, []string{buildTarget + "@" + buildDigest}) {
		t.Errorf("switched to %q", refs)
	}
	if !agent.WorkspaceReadOnly || agent.Dir == b.Dir {
		t.Errorf("the agent's workspace %s, read-only %v", agent.Dir, agent.WorkspaceReadOnly)
	}
	if _, err := os.Stat(folder); !os.IsNotExist(err) {
		t.Errorf("the build folder is left: %v", err)
	}
	if was == "" || now != was {
		t.Errorf("the checkout changed: %q, was %q", now, was)
	}
}

// TestARunsBuildGetsTheModulesVariables is a run that builds, whose module exports a
// package manager's store: the build join's step gets it in --module-env, and the join's
// environment stays empty.
func TestARunsBuildGetsTheModulesVariables(t *testing.T) {
	files := buildFiles()
	hello := helloFiles(t)
	files["modules/hello/qory-module.yaml"] = hello["examples/hello/modules/hello/qory-module.yaml"] + helloScope + "env:\n  pnpm_config_store_dir: /tmp/pnpm-store\n"
	p := buildRepoWith(t, "read", files)
	var builds []session.SessionSpec
	p.buildJoin = func(ctx context.Context, s session.SessionSpec) (*session.Result, error) {
		builds = append(builds, s)
		return standIn(t, builtResult, 0)(ctx, s)
	}
	r := p.run(t, nil, nil)
	if r.err != nil {
		t.Fatalf("%v\n%s", r.err, r.out)
	}
	if len(builds) != 1 {
		t.Fatalf("%d build joins", len(builds))
	}
	args := builds[0].Args
	i := slices.Index(args, "--module-env")
	if i < 0 || i+1 >= len(args) || args[i+1] != `["pnpm_config_store_dir=/tmp/pnpm-store"]` || len(builds[0].Env) != 0 {
		t.Errorf("the build join has the arguments %q and the environment %q", args, builds[0].Env)
	}
}

// checkoutState is the head, "" for none, and the status of the git checkout dir.
func checkoutState(t *testing.T, dir string) string {
	t.Helper()
	head, _ := exec.Command("git", "-C", dir, "rev-parse", "--verify", "-q", "HEAD^{commit}").Output()
	status, err := exec.Command("git", "-C", dir, "status", "--porcelain", "--untracked-files=all").Output()
	if err != nil {
		t.Fatalf("git status: %v", err)
	}
	return string(head) + string(status)
}

// qoryOfFile is the member qory of the inputs.json at path; nil when the file has none.
func qoryOfFile(t *testing.T, path string) map[string]any {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	qory, _ := doc["qory"].(map[string]any)
	return qory
}

// sessionPaths is qory.outbox and the path of each entry of qory.start_commits of qory.
func sessionPaths(qory map[string]any) (outbox string, starts []string) {
	outbox, _ = qory["outbox"].(string)
	commits, _ := qory["start_commits"].([]any)
	for _, c := range commits {
		entry, _ := c.(map[string]any)
		path, _ := entry["path"].(string)
		starts = append(starts, path)
	}
	return outbox, starts
}

// TestAWriteRunThatBuildsGetsItsPathsInTheWall is a write run whose documents have a
// build, so its session runs in the built image, by reference, which shows the checkout
// at /workspace: the inputs.json the session reads, in its inputs folder and in its home,
// has qory.outbox and qory.start_commits below /workspace. The push's scope check reads
// the paths on this machine, so it finds the target's entry and reads it at its clone.
func TestAWriteRunThatBuildsGetsItsPathsInTheWall(t *testing.T) {
	docker, log := scopeDocker(t, "exit 0", "")
	p := newPushRepoWith(t, "write", buildFiles())
	writeFile(t, filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "qory", "forager.yaml"), buildYAML(t, docker, buildAgent))
	p.change = withBuild
	p.policySource = "fetched"
	p.buildJoin = standIn(t, builtResult, 0)
	p.noOutput = true
	// read is the member qory of the session's inputs.json, in its inputs folder and in its
	// home, as the session starts.
	var agent session.SessionSpec
	var read []map[string]any
	p.mountsOf = func(s session.SessionSpec) {
		agent = s
		read = append(read, inputsOf(s), qoryOfFile(t, filepath.Join(s.HarnessHome, "inputs.json")))
	}
	r := p.run(t, func(dir string) {
		leavesApp(t)(dir)
		writeFile(t, filepath.Join(dir, ".qory", "outbox", "pull-request", "pull-request.json"), `{"title":"Add a page"}`)
	}, nil)
	r.wantsClose(t, event.StateSucceeded, 0)
	if !slices.Contains(r.calls, "switch image") || agent.Dir != p.h.dir {
		t.Fatalf("the run did not switch, or the session works in %s: %q", agent.Dir, r.calls)
	}
	if len(read) != 2 {
		t.Fatalf("%d sessions read inputs.json", len(read)/2)
	}
	for _, qory := range read {
		if outbox, starts := sessionPaths(qory); outbox != "/workspace/.qory/outbox" || !slices.Equal(starts, []string{"/workspace"}) {
			t.Errorf("the session reads the outbox %q and start_commits %q, want /workspace/.qory/outbox and [/workspace]", outbox, starts)
		}
	}
	if _, starts := sessionPaths(qoryOfFile(t, filepath.Join(filepath.Dir(log), "inputs.json"))); !slices.Equal(starts, []string{"/qory-push-check/artifacts"}) {
		t.Errorf("the scope check reads start_commits %q, want [/qory-push-check/artifacts]", starts)
	}
}

// TestAWriteRunStopsWhenItsPathsInTheWallAreRefused is a write run whose documents have a
// build, whose Inside fails after the switch: a refusal of the mounts and a plain error
// each stop the run before its session joins, as an error of the steps before the join
// does: the error's line, failed with no end code, and exit 1.
func TestAWriteRunStopsWhenItsPathsInTheWallAreRefused(t *testing.T) {
	conflict := &session.Refusal{Code: codes.MountTargetConflict, Names: []string{"/srv/cache", "/srv/work"},
		Detail: "Set the target of the mount /srv/cache outside /workspace, the workspace inside"}
	for _, c := range []struct {
		name string
		err  error
		line string
	}{
		{"a refusal", conflict, "Set the target of the mount /srv/cache outside /workspace, the workspace inside: mount_target_conflict: /srv/cache, /srv/work"},
		{"an error", errors.New("open a new run for the session's paths: the run is closed"), "open a new run for the session's paths: the run is closed"},
	} {
		t.Run(c.name, func(t *testing.T) {
			docker, _ := scopeDocker(t, "exit 0", "")
			p := newPushRepoWith(t, "write", buildFiles())
			writeFile(t, filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "qory", "forager.yaml"), buildYAML(t, docker, buildAgent))
			p.change = withBuild
			p.policySource = "fetched"
			p.buildJoin = standIn(t, builtResult, 0)
			p.insideErr = c.err
			r := p.run(t, nil, nil)
			if r.err == nil || r.err.Error() != c.line {
				t.Errorf("the run ended with %v, want %q\n%s", r.err, c.line, r.out)
			}
			wants(t, r.out, "✗ "+c.line+"\n")
			r.wantsClose(t, event.StateFailed, 1)
			r.wantsReason(t, "")
			if !slices.Contains(r.calls, "switch image") || slices.Contains(r.calls, "join") {
				t.Errorf("the run did not switch, or its session joined: %q", r.calls)
			}
		})
	}
}

// TestARunBuildsOnceForAllItsSessions is a run of two sessions whose documents have a
// build: the build join, dev.qory.run.built and the switch come once, before session 1.
func TestARunBuildsOnceForAllItsSessions(t *testing.T) {
	p, _ := sharedPushRepoWith(t, buildFiles(), nil, laterAnswer(2, "claude", "example-provider-2", 30))
	docker, _ := fakeDocker(t)
	writeFile(t, filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "qory", "forager.yaml"), buildYAML(t, docker, buildAgent))
	shared := p.change
	p.change = func(d map[string]any) {
		shared(d)
		withBuild(d)
	}
	p.policySource = "fetched"
	p.buildJoin = standIn(t, builtResult, 0)
	p.noOutput = true
	sessions := 0
	r := p.run(t, func(string) { sessions++ }, numbered())
	if r.err != nil {
		t.Fatalf("%v\n%s", r.err, r.out)
	}
	count := func(call string) int {
		n := 0
		for _, c := range r.calls {
			if c == call {
				n++
			}
		}
		return n
	}
	if count("build join") != 1 || count("built") != 1 || count("switch image") != 1 || sessions != 2 {
		t.Errorf("%d sessions, the calls are %q", sessions, r.calls)
	}
	before(t, r.calls, "switch image", "setup")
}

// TestALaterSessionOfARunThatBuildsGetsItsPathsInTheWall is a run of two sessions whose
// documents have a build, so each session runs in the built image, by reference: the
// inputs.json that session 2 reads, in its inputs folder and in its home, has qory.outbox
// and qory.start_commits below /workspace, as session 1's has.
func TestALaterSessionOfARunThatBuildsGetsItsPathsInTheWall(t *testing.T) {
	p, _ := sharedPushRepoWith(t, buildFiles(), nil, laterAnswer(2, "claude", "example-provider-2", 30))
	docker, _ := fakeDocker(t)
	writeFile(t, filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "qory", "forager.yaml"), buildYAML(t, docker, buildAgent))
	shared := p.change
	p.change = func(d map[string]any) {
		shared(d)
		withBuild(d)
	}
	p.policySource = "fetched"
	p.buildJoin = standIn(t, builtResult, 0)
	p.noOutput = true
	var read []map[string]any
	p.mountsOf = func(s session.SessionSpec) {
		read = append(read, inputsOf(s), qoryOfFile(t, filepath.Join(s.HarnessHome, "inputs.json")))
	}
	r := p.run(t, nil, numbered())
	if r.err != nil {
		t.Fatalf("%v\n%s", r.err, r.out)
	}
	if len(read) != 4 {
		t.Fatalf("%d sessions read inputs.json, want 2", len(read)/2)
	}
	for i, qory := range read {
		if outbox, starts := sessionPaths(qory); outbox != "/workspace/.qory/outbox" || !slices.Equal(starts, []string{"/workspace"}) {
			t.Errorf("session %d reads the outbox %q and start_commits %q, want /workspace/.qory/outbox and [/workspace]", i/2+1, outbox, starts)
		}
	}
}

// TestABuildWithARefNotOfGitSharesNoEnvironmentImage is a run whose build's
// environment_ref is not a git object id, as for a place that is not a git repository:
// with an environment destination or an environment image, the build join gets neither
// --environment-destination nor --environment-image, dev.qory.run.built has no
// environment image and the documents' environment_ref, and no line says why.
func TestABuildWithARefNotOfGitSharesNoEnvironmentImage(t *testing.T) {
	const (
		listed     = "env-3f2a91c4"
		targetOnly = `{"target":{"name":"` + buildTarget + `","digest":"` + buildDigest + `","size":42}}`
	)
	for name, image := range map[string]bool{"with an environment destination": false, "with an environment image": true} {
		t.Run(name, func(t *testing.T) {
			p := buildRepo(t, "read")
			p.change = func(d map[string]any) {
				withBuildSet("environment_ref", listed)(d)
				if image {
					b := d["build"].(map[string]any)
					b["environment_image"] = buildEnvironment + "@" + buildEnvDigest
					delete(b, "environment_destination")
				}
			}
			var args []string
			p.buildJoin = func(ctx context.Context, s session.SessionSpec) (*session.Result, error) {
				args = s.Args
				return standIn(t, targetOnly, 0)(ctx, s)
			}
			var built []session.Built
			p.built = func(b session.Built) error {
				built = append(built, b)
				return nil
			}
			r := p.run(t, nil, nil)
			if r.err != nil {
				t.Fatalf("%v\n%s", r.err, r.out)
			}
			if len(args) == 0 || slices.Contains(args, "--environment-destination") || slices.Contains(args, "--environment-image") {
				t.Errorf("the build join got %q", args)
			}
			lacks(t, r.out, "development container configuration changed", "shares none", "environment image with other builds")
			want := session.Built{Image: buildTarget + "@" + buildDigest, Size: 42, Commit: p.first, EnvironmentRef: listed}
			if len(built) != 1 || built[0] != want {
				t.Errorf("built %+v, want %+v", built, want)
			}
		})
	}
}

// TestABuildWhoseConfigurationChangedSharesNoEnvironmentImage is a run whose build's
// environment_ref is not the one of the configuration at the fetched commit, as when a
// member pushed another configuration after Qory Apiary listed it. The fetch step says so
// in one line. The build join gets neither --environment-destination nor
// --environment-image, and dev.qory.run.built has no environment image and the
// documents' environment_ref. A result with an environment image fails the build, and an
// environment image missing from its registry ends with build_platform_failed, not
// environment_image_missing.
func TestABuildWhoseConfigurationChangedSharesNoEnvironmentImage(t *testing.T) {
	const (
		listed     = "0123456789abcdef0123456789abcdef01234567"
		targetOnly = `{"target":{"name":"` + buildTarget + `","digest":"` + buildDigest + `","size":42}}`
		line       = "qory run: no action needed: the target's development container configuration changed after Qory Apiary read it, so this build shares no environment image with other builds\n"
	)
	withDestination := withBuildSet("environment_ref", listed)
	withImage := func(d map[string]any) {
		withBuildSet("environment_ref", listed)(d)
		b := d["build"].(map[string]any)
		b["environment_image"] = buildEnvironment + "@" + buildEnvDigest
		delete(b, "environment_destination")
	}
	for _, c := range []struct {
		name   string
		change func(map[string]any)
		result string
		code   int
		// reason is the reason of the run's close, "" for a build that passed.
		reason string
	}{
		{"with an environment destination", withDestination, targetOnly, 0, ""},
		{"with an environment image", withImage, targetOnly, 0, ""},
		{"a result with an environment image", withDestination, builtResult, 0, string(contracts.EndCodeBuildPlatformFailed)},
		{"an environment image missing", withImage, `{"error":"build: the environment image is not in its registry","image_missing":true}`, 1, string(contracts.EndCodeBuildPlatformFailed)},
	} {
		t.Run(c.name, func(t *testing.T) {
			p := buildRepo(t, "read")
			p.change = c.change
			var args []string
			p.buildJoin = func(ctx context.Context, s session.SessionSpec) (*session.Result, error) {
				args = s.Args
				return standIn(t, c.result, c.code)(ctx, s)
			}
			var built []session.Built
			p.built = func(b session.Built) error {
				built = append(built, b)
				return nil
			}
			r := p.run(t, nil, nil)
			if len(args) == 0 || slices.Contains(args, "--environment-destination") || slices.Contains(args, "--environment-image") {
				t.Errorf("the build join got %q", args)
			}
			fetchLog := ""
			kinds := 0
			for _, e := range r.steps {
				switch {
				case e.Type == "step_started":
					kinds++
				case e.Type == "log" && kinds == 1:
					fetchLog += e.Line
				}
			}
			if n := strings.Count(fetchLog, line); n != 1 {
				t.Errorf("the fetch step has the line %d times:\n%s", n, fetchLog)
			}
			if c.reason != "" {
				if len(r.closes) != 1 || r.closes[0].Reason != c.reason || len(built) != 0 {
					t.Errorf("the run closed with %+v, built %+v; want %s", r.closes, built, c.reason)
				}
				return
			}
			if r.err != nil {
				t.Fatalf("%v\n%s", r.err, r.out)
			}
			want := session.Built{Image: buildTarget + "@" + buildDigest, Size: 42, Commit: p.first, EnvironmentRef: listed}
			if len(built) != 1 || built[0] != want {
				t.Errorf("built %+v, want %+v", built, want)
			}
		})
	}
}

// TestABuildFromFilesOutsideItsRefSharesNoEnvironmentImage is a run whose build's
// environment_ref is the one at the fetched commit, of a target whose environment image
// is built from a file outside the folder or file that ref is the id of: a configuration
// at the root beside a folder .devcontainer with none, a Dockerfile beside
// .devcontainer.json, or a build context outside .devcontainer/; or of a target whose
// .devcontainer on disk is not that object, by a .gitattributes rule that changes a file
// in it on checkout. The fetch step says which in one line, the build join gets neither
// --environment-destination nor --environment-image, and dev.qory.run.built has no
// environment image.
func TestABuildFromFilesOutsideItsRefSharesNoEnvironmentImage(t *testing.T) {
	const (
		dockerfile = "FROM registry.example.com/base:1\n"
		targetOnly = `{"target":{"name":"` + buildTarget + `","digest":"` + buildDigest + `","size":42}}`
		outside    = "qory run: keep devcontainer.json, its Dockerfile, build context and local features in .devcontainer/ to share the environment image with other builds: this build reads files outside .devcontainer/, so it shares none\n"
		onDisk     = "qory run: remove the .gitattributes rules, submodules and outward links that change .devcontainer/ or .devcontainer.json on checkout to share the environment image with other builds: the checked-out files differ from the commit, so this build shares none\n"
	)
	for _, c := range []struct {
		name, object string
		files        map[string]string
		image        bool
		line         string
	}{
		{"a configuration at the root beside a folder", ".devcontainer", map[string]string{".devcontainer/README.md": "notes\n", ".devcontainer.json": buildConfig}, false, outside},
		{"a configuration at the root beside a folder, with an environment image", ".devcontainer", map[string]string{".devcontainer/README.md": "notes\n", ".devcontainer.json": buildConfig}, true, outside},
		{"a Dockerfile beside .devcontainer.json", ".devcontainer.json", map[string]string{".devcontainer.json": `{"build":{"dockerfile":"Dockerfile"}}`, "Dockerfile": dockerfile}, false, outside},
		{"a build context outside .devcontainer", ".devcontainer", map[string]string{
			".devcontainer/devcontainer.json": `{"build":{"dockerfile":"Dockerfile","context":".."}}`, ".devcontainer/Dockerfile": dockerfile}, false, outside},
		{"a .gitattributes rule that changes .devcontainer on checkout", ".devcontainer", map[string]string{
			".devcontainer/devcontainer.json": buildConfig, ".devcontainer/notes.txt": "notes\n", ".gitattributes": ".devcontainer/notes.txt text eol=crlf\n"}, false, onDisk},
	} {
		t.Run(c.name, func(t *testing.T) {
			p := buildRepoWith(t, "read", c.files)
			ref := proxygittest.Git(t, p.bare, "rev-parse", "main:"+c.object)
			p.change = func(d map[string]any) {
				withBuildSet("environment_ref", ref)(d)
				if c.image {
					b := d["build"].(map[string]any)
					b["environment_image"] = buildEnvironment + "@" + buildEnvDigest
					delete(b, "environment_destination")
				}
			}
			var args []string
			p.buildJoin = func(ctx context.Context, s session.SessionSpec) (*session.Result, error) {
				args = s.Args
				return standIn(t, targetOnly, 0)(ctx, s)
			}
			var built []session.Built
			p.built = func(b session.Built) error {
				built = append(built, b)
				return nil
			}
			r := p.run(t, nil, nil)
			if r.err != nil {
				t.Fatalf("%v\n%s", r.err, r.out)
			}
			if len(args) == 0 || slices.Contains(args, "--environment-destination") || slices.Contains(args, "--environment-image") {
				t.Errorf("the build join got %q", args)
			}
			fetchLog := ""
			kinds := 0
			for _, e := range r.steps {
				switch {
				case e.Type == "step_started":
					kinds++
				case e.Type == "log" && kinds == 1:
					fetchLog += e.Line
				}
			}
			other := map[string]string{outside: onDisk, onDisk: outside}[c.line]
			if n := strings.Count(fetchLog, c.line); n != 1 || strings.Contains(fetchLog, other) || strings.Contains(fetchLog, "changed after Qory Apiary read it") {
				t.Errorf("the fetch step has the line %d times:\n%s", n, fetchLog)
			}
			want := session.Built{Image: buildTarget + "@" + buildDigest, Size: 42, Commit: p.first, EnvironmentRef: ref}
			if len(built) != 1 || built[0] != want {
				t.Errorf("built %+v, want %+v", built, want)
			}
		})
	}
}

// TestARunWhoseBuildFailsEndsBeforeItsSession is a run whose build join fails: the gateway
// refuses it, it gets no answer, the session does not start, the build writes an error,
// it writes no result or one that is a FIFO or a link, it runs past its limit, its
// session runs past its outer bound, or Qory Apiary closes the run during it.
// Each ends the run before its session, with its line once, writes no
// dev.qory.run.built and switches to no image. The build's last
// line in the record joins the line only when the build wrote no error.
func TestARunWhoseBuildFailsEndsBeforeItsSession(t *testing.T) {
	type join = func(context.Context, session.SessionSpec) (*session.Result, error)
	// lastLine is a build join that writes the build's last line to the run's record, as
	// Forager writes the session's output, then joins as j does.
	lastLine := func(p *pushRepo, j join) join {
		return func(ctx context.Context, spec session.SessionSpec) (*session.Result, error) {
			f, err := os.OpenFile(p.record(), os.O_APPEND|os.O_WRONLY, 0)
			if err != nil {
				return nil, err
			}
			defer f.Close()
			for _, e := range []map[string]any{
				{"type": event.StepStarted, "data": map[string]any{"step": 1, "kind": event.StepBuildJoin}},
				{"type": event.RunLog, "data": map[string]any{"step": 1, "stream": "stderr", "bytes": base64.StdEncoding.EncodeToString([]byte("ERROR: failed to solve: exit code 1\n"))}},
			} {
				line, err := json.Marshal(e)
				if err != nil {
					return nil, err
				}
				if _, err := f.Write(append(line, '\n')); err != nil {
					return nil, err
				}
			}
			return j(ctx, spec)
		}
	}
	fails := func(err error) func(*testing.T, *pushRepo) join {
		return func(*testing.T, *pushRepo) join {
			return func(context.Context, session.SessionSpec) (*session.Result, error) { return nil, err }
		}
	}
	ends := func(res session.Result) func(*testing.T, *pushRepo) join {
		return func(*testing.T, *pushRepo) join {
			return func(context.Context, session.SessionSpec) (*session.Result, error) { return &res, nil }
		}
	}
	const noAnswer = "qory run: build: The start of the build got no response from the gateway, so qory cannot tell whether the build ran\n"
	for _, c := range []struct {
		name   string
		join   func(*testing.T, *pushRepo) join
		reason string
		state  string
		exit   int
		want   string
		lacks  string
	}{
		{"refused", fails(&accesskey.Refusal{Code: "build_join_used", Status: http.StatusConflict}), string(contracts.EndCodeBuildPlatformFailed), event.StateFailed, 1,
			"qory run: build: The gateway returned an error for the start of the build: build_join_used", ""},
		{"no answer", fails(&url.Error{Op: "Post", URL: "http://127.0.0.1:9/runs", Err: io.EOF}), string(contracts.EndCodeBuildPlatformFailed), event.StateFailed, 1, noAnswer, "Open a new run"},
		{"no session", fails(errors.New("the wall did not start")), string(contracts.EndCodeBuildPlatformFailed), event.StateFailed, 1,
			"qory run: build: check the wall and wall.prebuild_image in the run configuration's forager.yaml: the build's session behind the wall did not start: the wall did not start\n", ""},
		{"environment image missing", func(t *testing.T, p *pushRepo) join {
			p.change = func(d map[string]any) {
				withBuildSet("environment_image", buildEnvironment+"@"+buildEnvDigest)(d)
				delete(d["build"].(map[string]any), "environment_destination")
			}
			return standIn(t, `{"error":"build: the environment image is not in its registry","image_missing":true}`, 1)
		}, string(contracts.EndCodeEnvironmentImageMissing), event.StateFailed, 1, "qory run: build: the environment image is not in its registry\n", ""},
		{"image too large", func(t *testing.T, p *pushRepo) join {
			p.change = withBuildSet("largest_prebuilt_image_bytes", 1000)
			return standIn(t, `{"error":"build: the image is too large","image_too_large":true}`, 1)
		}, string(contracts.EndCodePrebuiltImageTooLarge), event.StateFailed, 1, "qory run: build: the image is too large\n", ""},
		// A flag the run's documents do not back is Qory's side.
		{"a forged environment image missing", func(t *testing.T, _ *pushRepo) join {
			return standIn(t, `{"error":"build: the environment image is not in its registry","image_missing":true}`, 1)
		}, string(contracts.EndCodeBuildPlatformFailed), event.StateFailed, 1, "qory run: build: the environment image is not in its registry\n", ""},
		{"a forged image too large", func(t *testing.T, _ *pushRepo) join {
			return standIn(t, `{"error":"build: the image is too large","image_too_large":true}`, 1)
		}, string(contracts.EndCodeBuildPlatformFailed), event.StateFailed, 1, "qory run: build: the image is too large\n", ""},
		{"build failed", func(t *testing.T, p *pushRepo) join {
			return lastLine(p, standIn(t, `{"error":"build: the devcontainer build failed"}`, 1))
		}, string(contracts.EndCodeBuildPlatformFailed), event.StateFailed, 1, "qory run: build: the devcontainer build failed\n", "the build's last line"},
		{"no configuration", func(t *testing.T, _ *pushRepo) join {
			return standIn(t, `{"error":"build: add .devcontainer/devcontainer.json","cause":"config_missing"}`, 1)
		}, string(contracts.EndCodeBuildConfigMissing), event.StateFailed, 1, "qory run: build: add .devcontainer/devcontainer.json\n", ""},
		{"configuration refused", func(t *testing.T, _ *pushRepo) join {
			return standIn(t, `{"error":"build: remove dockerComposeFile","cause":"config_refused"}`, 1)
		}, string(contracts.EndCodeBuildConfigRefused), event.StateFailed, 1, "qory run: build: remove dockerComposeFile\n", ""},
		{"commands failed", func(t *testing.T, _ *pushRepo) join {
			return standIn(t, `{"error":"build: onCreateCommand exited with status 2","cause":"commands_failed"}`, 1)
		}, string(contracts.EndCodeBuildCommandsFailed), event.StateFailed, 1, "qory run: build: onCreateCommand exited with status 2\n", ""},
		{"a cause it does not know", func(t *testing.T, _ *pushRepo) join {
			return standIn(t, `{"error":"build: the devcontainer build failed","cause":"build_config_refused"}`, 1)
		}, string(contracts.EndCodeBuildPlatformFailed), event.StateFailed, 1, "qory run: build: the devcontainer build failed\n", ""},
		{"no result", func(t *testing.T, _ *pushRepo) join {
			return standIn(t, "", 3)
		}, string(contracts.EndCodeBuildPlatformFailed), event.StateFailed, 1, "qory run: build: check the build's lines behind the wall: its result, out/result.json, could not be read: ", "the build's last line"},
		{"a FIFO for its result", func(t *testing.T, _ *pushRepo) join {
			return func(_ context.Context, spec session.SessionSpec) (*session.Result, error) {
				if err := syscall.Mkfifo(filepath.Join(spec.Mounts[0].Path, "result.json"), 0o600); err != nil {
					t.Fatal(err)
				}
				return &session.Result{State: event.StateSucceeded}, nil
			}
		}, string(contracts.EndCodeBuildPlatformFailed), event.StateFailed, 1, "qory run: build: check the build's lines behind the wall: its result, out/result.json, could not be read: ", ""},
		{"a link for its result", func(t *testing.T, _ *pushRepo) join {
			return func(_ context.Context, spec session.SessionSpec) (*session.Result, error) {
				if err := os.Symlink("/dev/zero", filepath.Join(spec.Mounts[0].Path, "result.json")); err != nil {
					t.Fatal(err)
				}
				return &session.Result{State: event.StateSucceeded}, nil
			}
		}, string(contracts.EndCodeBuildPlatformFailed), event.StateFailed, 1, "qory run: build: check the build's lines behind the wall: its result, out/result.json, could not be read: ", ""},
		{"no result, a last line", func(t *testing.T, p *pushRepo) join {
			return lastLine(p, standIn(t, "", 3))
		}, string(contracts.EndCodeBuildPlatformFailed), event.StateFailed, 1, "\n  the build's last line: ERROR: failed to solve: exit code 1\n", ""},
		{"past its limit", func(t *testing.T, _ *pushRepo) join {
			return standIn(t, `{"error":"build: the build ran past its limit of 30 minutes and was stopped","timed_out":true}`, 1)
		}, event.ReasonTimeout, event.StateCancelled, 124,
			"the run was cancelled during the build of the environment image:\n  the build may take at most 30 minutes; the code is used\n", ""},
		{"session past its bound", ends(session.Result{State: event.StateCancelled, Reason: event.ReasonTimeout, TimedOut: true, ExitCode: -1}), event.ReasonTimeout, event.StateCancelled, 124,
			"the run was cancelled during the build of the environment image:\n  the build and its push may take at most 40 minutes; the code is used\n", ""},
		{"run closed, stopped", ends(session.Result{RunClosed: true, ClosedReason: event.ReasonStopped, State: event.StateCancelled, ExitCode: -1}), "", event.StateFailed, 1,
			"the run was cancelled, with no outcome given, and the build was stopped\n", "out/result.json"},
		{"run closed, session lost", ends(session.Result{RunClosed: true, ClosedReason: event.ReasonSessionLost, State: event.StateCancelled, ExitCode: -1}), "", event.StateFailed, 1,
			"the run was lost: it lost contact with the gateway for ", "out/result.json"},
		{"run closed, batch refused", ends(session.Result{RunClosed: true, ClosedReason: event.ReasonBatchRefused, State: event.StateCancelled, ExitCode: -1}), "", event.StateFailed, 1,
			"the run failed: its events could not be recorded, and the build was stopped\n", "out/result.json"},
		{"run ended at the build join", fails(&accesskey.Refusal{Code: event.ReasonStopped, Status: http.StatusGone, Text: "the run has ended already"}), "", event.StateFailed, 1,
			"the run was cancelled, with no outcome given, and the build was stopped\n", "build: "},
	} {
		t.Run(c.name, func(t *testing.T) {
			p := buildRepo(t, "read")
			p.buildJoin = c.join(t, p)
			p.built = func(session.Built) error {
				t.Error("the run wrote dev.qory.run.built")
				return nil
			}
			r := p.run(t, func(string) { t.Error("the session joined") }, nil)
			if cmd.ExitCode(r.err) != c.exit {
				t.Errorf("%v (exit %d), want %d\n%s", r.err, cmd.ExitCode(r.err), c.exit, r.out)
			}
			if len(r.closes) != 1 || r.closes[0].State != c.state || r.closes[0].Reason != c.reason {
				t.Errorf("the run closed with %+v, want %s %s", r.closes, c.state, c.reason)
			}
			wants(t, r.out, c.want)
			if n := strings.Count(r.out, c.want); n != 1 {
				t.Errorf("the output has %q %d times:\n%s", c.want, n, r.out)
			}
			if c.lacks != "" {
				lacks(t, r.out, c.lacks)
			}
			for _, call := range []string{"switch image", "fetch image", "setup"} {
				if slices.Contains(r.calls, call) {
					t.Errorf("the run called %s: %q", call, r.calls)
				}
			}
		})
	}
}

// TestARunStoppedDuringItsBuildEndsAsAStop is a run that qory run's SIGTERM stops during
// its build join: it closes cancelled with interrupted, exit 1, as any run stopped before
// its session does, and not with a build's end code.
func TestARunStoppedDuringItsBuildEndsAsAStop(t *testing.T) {
	p := buildRepo(t, "read")
	p.buildJoin = func(ctx context.Context, _ session.SessionSpec) (*session.Result, error) {
		if err := syscall.Kill(os.Getpid(), syscall.SIGTERM); err != nil {
			t.Fatal(err)
		}
		select {
		case <-ctx.Done():
		case <-time.After(30 * time.Second):
			t.Error("the build join was not stopped")
		}
		return &session.Result{State: event.StateCancelled, Cancelled: true, ExitCode: -1}, nil
	}
	r := p.run(t, func(string) { t.Error("the session joined") }, nil)
	if cmd.ExitCode(r.err) != 1 {
		t.Errorf("%v (exit %d), want 1\n%s", r.err, cmd.ExitCode(r.err), r.out)
	}
	if len(r.closes) != 1 || r.closes[0].State != event.StateCancelled || r.closes[0].Reason != event.ReasonInterrupted {
		t.Errorf("the run closed with %+v", r.closes)
	}
	if slices.Contains(r.calls, "switch image") {
		t.Errorf("the run switched its image: %q", r.calls)
	}
}

// TestTheSwitchIsSentAgainWithTheSameImage is a run whose gateway answers the switch to the
// built image in turn with errors, then with the image:
//   - two 503s, as while the gateway reopens the run, or Forager's errors that ask for the
//     same switch again, also when they wrap a 502 or a 429, or requests with no answer, as
//     while the gateway restarts: the run sends the same image again, and goes on to its
//     session;
//   - 503s until the time for the switch is over, or a send that gets no answer: the run
//     closes failed build_platform_failed, with a line for the person, having sent the same
//     image each time;
//   - image_not_allowed: the run sends it once and closes failed machine_setup_invalid;
//   - a 410: the run ended at Qory Apiary, and ends as a run it closed;
//   - an error that may have left a container running, in Forager's words: qory's line
//     says so, with none of Forager's words, also when its cause is a timeout;
//   - another error, as one of Forager's before the request: the run sends it once and closes failed build_platform_failed.
func TestTheSwitchIsSentAgainWithTheSameImage(t *testing.T) {
	busy := &server.StatusError{What: "the switch", Status: http.StatusServiceUnavailable}
	again := errors.New("Call SwitchImage again with the same reference: the wall did not start in the switched image.")
	back := errors.New("Switch the image again once the gateway is back: it did not accept the build join's last events within 10s.")
	wrapped := fmt.Errorf("Call SwitchImage again with the same reference: %w", &server.StatusError{What: "the switch", Status: http.StatusBadGateway})
	wrappedRefusal := fmt.Errorf("Call SwitchImage again with the same reference: %w", &accesskey.Refusal{Code: "too_many", Status: http.StatusTooManyRequests})
	hang := errors.New("no answer")
	const (
		failedLine = "qory run: The run built its image, and could not start in that image; the code is used\n"
		keptLine   = "qory run: The run built its image, and could not start in that image. A container of the run may still run; the code is used\n"
	)
	for _, c := range []struct {
		name    string
		errs    []error
		always  bool
		sends   int
		session bool
		reason  string
		want    string
	}{
		{"two 503s", []error{busy, busy}, false, 3, true, "", ""},
		{"Forager's errors", []error{again, back}, false, 3, true, "", ""},
		{"Forager's errors around a 502 and a 429", []error{wrapped, wrappedRefusal}, false, 3, true, "", ""},
		{"a gateway that restarts", []error{
			fmt.Errorf("the switch_image request: %w", &net.OpError{Op: "dial", Net: "tcp", Err: syscall.ECONNREFUSED}),
			fmt.Errorf("the switch_image request: %w", &net.OpError{Op: "read", Net: "tcp", Err: syscall.ECONNRESET}),
			fmt.Errorf("the switch_image request: %w", io.EOF),
			fmt.Errorf("the switch_image request: %w", context.DeadlineExceeded),
			&server.GatewayKeyError{URL: "https://gateway.example.com", Unproven: true},
		}, false, 6, true, "", ""},
		{"an answer under another key", []error{&server.GatewayKeyError{URL: "https://gateway.example.com"}}, false, 1, false, string(contracts.EndCodeBuildPlatformFailed), failedLine},
		{"503s until the time is over", []error{busy}, true, 0, false, string(contracts.EndCodeBuildPlatformFailed), failedLine},
		{"a send with no answer", []error{hang}, false, 1, false, string(contracts.EndCodeBuildPlatformFailed), failedLine},
		{"a 410", []error{&accesskey.Refusal{Code: event.ReasonBatchRefused, Status: http.StatusGone, Text: "the image was not switched: the run has ended already"}}, false, 1, false, "",
			"the run failed: its events could not be recorded, and the build was stopped\n"},
		{"a container kept, named", []error{wall.ContainerKeptError(errors.New("Remove the kept container, then close the run: Forager could not remove it, and it may still run.\nThe kept container is qory-step-1; remove it with \"docker rm -f qory-step-1\"."))}, false, 1, false,
			string(contracts.EndCodeBuildPlatformFailed), keptLine},
		{"a container kept", []error{wall.ContainerKeptError(errors.New("Close the run: a container of the run could not be removed and may still run."))}, false, 1, false,
			string(contracts.EndCodeBuildPlatformFailed), keptLine},
		{"a container of the opening wall kept", []error{wall.ContainerKeptError(errors.New("Close the run: a container of the opening image's wall could not be removed and may still run."))}, false, 1, false,
			string(contracts.EndCodeBuildPlatformFailed), keptLine},
		{"a container kept after a timeout", []error{wall.ContainerKeptError(fmt.Errorf("Close the run: a container of the run may still run: %w", context.DeadlineExceeded))}, false, 1, false,
			string(contracts.EndCodeBuildPlatformFailed), keptLine},
		{"image not allowed", []error{&accesskey.Refusal{Code: "image_not_allowed", Status: http.StatusForbidden}}, false, 1, false, string(contracts.EndCodeMachineSetupInvalid),
			"qory run: add registry.example.com/targets/0123456789abcdef to wall.images_allow in forager.yaml: a run that builds its target's image starts in the image it pushes there; the code is used\n"},
		{"no build join", []error{errors.New("Join the build session first, with SessionSpec.Build, then switch the image: the run had no build join.")}, false, 1, false, string(contracts.EndCodeBuildPlatformFailed), failedLine},
		{"another error", []error{errors.New("Open a new run to switch to another image: the run switched to x, and switches once.")}, false, 1, false, string(contracts.EndCodeBuildPlatformFailed), failedLine},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Cleanup(cmd.SetSwitchWait(time.Millisecond, 300*time.Millisecond))
			p := buildRepo(t, "read")
			var mu sync.Mutex
			var refs []string
			p.switchImage = func(ctx context.Context, ref string) (session.Image, error) {
				mu.Lock()
				defer mu.Unlock()
				refs = append(refs, ref)
				switch {
				case c.errs[0] == hang:
					select {
					case <-ctx.Done():
					case <-time.After(30 * time.Second):
						t.Error("the switch's send did not end at the time for the switch")
					}
					return session.Image{}, ctx.Err()
				case c.always:
					return session.Image{}, c.errs[0]
				case len(refs) <= len(c.errs):
					return session.Image{}, c.errs[len(refs)-1]
				}
				return session.Image{Ref: ref}, nil
			}
			joined := false
			r := p.run(t, func(string) { joined = true }, nil)
			want := buildTarget + "@" + buildDigest
			if slices.ContainsFunc(refs, func(ref string) bool { return ref != want }) || c.sends > 0 && len(refs) != c.sends || c.always && len(refs) < 3 {
				t.Errorf("switched to %q", refs)
			}
			if joined != c.session || (r.err == nil) != c.session {
				t.Errorf("joined %v, %v\n%s", joined, r.err, r.out)
			}
			if c.session {
				return
			}
			if len(r.closes) != 1 || r.closes[0].State != event.StateFailed || r.closes[0].Reason != c.reason {
				t.Errorf("the run closed with %+v, want %s", r.closes, c.reason)
			}
			wants(t, r.out, c.want)
			lacks(t, r.out, "SwitchImage", "Open a new run", "Close the run", "Forager", "kept container", ".;")
		})
	}
}

// TestASwitchAtAGatewayThatIsAwayIsSentAgain is the switch over Forager's link to a separate
// gateway that is away: nothing listens, the connection closes before TLS, or it closes while
// the gateway proves its key. The switch is sent again after each error.
func TestASwitchAtAGatewayThatIsAwayIsSentAgain(t *testing.T) {
	certified := httptest.NewTLSServer(nil)
	defer certified.Close()
	ca := filepath.Join(t.TempDir(), "ca.pem")
	writeFile(t, ca, string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: certified.Certificate().Raw})))
	for name, answer := range map[string]func(net.Conn){
		"nothing listens":     nil,
		"closed before TLS":   func(net.Conn) {},
		"closed at the proof": func(c net.Conn) { _ = tls.Server(c, certified.TLS).Handshake() },
	} {
		t.Run(name, func(t *testing.T) {
			ln, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			defer ln.Close()
			if answer == nil {
				ln.Close()
			}
			go func() {
				for {
					c, err := ln.Accept()
					if err != nil {
						return
					}
					answer(c)
					c.Close()
				}
			}()
			runID := event.NewRunID()
			gateway := "https://" + ln.Addr().String()
			link, err := server.NewRemoteLink(mintRunKey(t, runID, gateway), server.RemoteTLS{CAFile: ca}, "qory-test", nil)
			if err != nil {
				t.Fatal(err)
			}
			_, err = link.SwitchImage(context.Background(), gateway+"/qory-link/v1/runs", runID, buildTarget+"@"+buildDigest)
			if err == nil || !cmd.SwitchAgain(err) {
				t.Errorf("the switch is not sent again after %v", err)
			}
			var key *server.GatewayKeyError
			if errors.As(err, &key) != (name == "closed at the proof") {
				t.Errorf("the error is %v", err)
			}
		})
	}
}

// TestARunWithABuildStopsBeforeItWhenItCannotBuild is a run whose documents have a build:
// with a policy that selects another image than wall.prebuild_image, the run closes failed
// machine_setup_invalid; with a policy that is not the server's run configuration, it
// closes failed machine_setup_invalid too. Neither fetches nor builds.
func TestARunWithABuildStopsBeforeItWhenItCannotBuild(t *testing.T) {
	for _, c := range []struct {
		name, image, source, reason, want string
	}{
		{"another image", "example.com/other:1", "fetched", string(contracts.EndCodeMachineSetupInvalid),
			"qory run: ask Qory Apiary's instance admin: the run's policy selects the image example.com/other:1, and a run that builds its target's image starts in wall.prebuild_image; the code is used\n"},
		{"the machine's policy", "", "config", string(contracts.EndCodeMachineSetupInvalid),
			"qory run: build: set a run configuration for the run's workspace in Qory Apiary: the build runs under its policy alone, and the run's policy is the gateway's machine's; the code is used\n"},
	} {
		t.Run(c.name, func(t *testing.T) {
			p := buildRepo(t, "read")
			p.policyImage, p.policySource = c.image, c.source
			r := p.run(t, func(string) { t.Error("the session joined") }, nil)
			if cmd.ExitCode(r.err) != 1 {
				t.Errorf("%v (exit %d), want 1\n%s", r.err, cmd.ExitCode(r.err), r.out)
			}
			if len(r.closes) != 1 || r.closes[0].State != event.StateFailed || r.closes[0].Reason != c.reason {
				t.Errorf("the run closed with %+v", r.closes)
			}
			wants(t, r.out, c.want)
			if slices.Contains(r.calls, "host proxy") || slices.Contains(r.calls, "build join") {
				t.Errorf("the run fetched or built: %q", r.calls)
			}
		})
	}
}

// TestABuildingReadRunJoinsWithoutDocker is a read run whose documents have a build: it
// opens in the build's image, which has Docker, and switches to the image it built. On an
// image by reference and on one with Docker, its session joins with the workspace
// read-only and no Docker daemon.
func TestABuildingReadRunJoinsWithoutDocker(t *testing.T) {
	for _, c := range []struct {
		name   string
		docker bool
	}{
		{"by reference", false},
		{"with Docker", true},
	} {
		t.Run(c.name, func(t *testing.T) {
			p := buildRepo(t, "read")
			p.switchImage = func(_ context.Context, ref string) (session.Image, error) {
				return session.Image{Ref: ref, Docker: c.docker}, nil
			}
			var joined []session.SessionSpec
			p.mountsOf = func(spec session.SessionSpec) { joined = append(joined, spec) }
			r := p.run(t, nil, nil)
			if r.err != nil || len(joined) != 1 {
				t.Fatalf("%v: %q\n%s", r.err, r.calls, r.out)
			}
			if !joined[0].WorkspaceReadOnly || joined[0].Docker {
				t.Errorf("read-only %v, Docker %v, want read-only and no Docker", joined[0].WorkspaceReadOnly, joined[0].Docker)
			}
		})
	}
}

// TestARunThatFetchesNothingStillFetchesForItsBuild is a read run whose documents have a
// build, a harness document and inputs that list destinations, so it fetches none of its
// repositories: it still has the one fetch step, named for the target, which fetches the
// head of the target's default branch for the build and no repository of the run, and
// then builds.
func TestARunThatFetchesNothingStillFetchesForItsBuild(t *testing.T) {
	files := harnessFiles(t, "read")
	p := buildRepo(t, "read")
	harness := servedHarness(t, p.h, files)
	p.change = func(d map[string]any) {
		withBuild(d)
		d["inputs"].(map[string]any)["destinations"] = siteDestinations
		d["access"] = "read"
		d["harness"] = harness
	}
	joined := false
	r := p.run(t, func(string) { joined = true }, nil)
	if r.err != nil || !joined {
		t.Fatalf("%v (exit %d), joined %v\n%s", r.err, cmd.ExitCode(r.err), joined, r.out)
	}
	var names []string
	for _, e := range r.steps {
		if e.Type == "step_started" && e.Kind == event.StepFetch {
			names = append(names, e.Name)
		}
	}
	if len(names) != 1 || names[0] != "fetch "+proxygittest.Host+"/acme/site" {
		t.Errorf("the fetch steps are %q, want one, for the target", names)
	}
	wants(t, r.out, "qory run: fetching "+proxygittest.Host+"/acme/site at its default branch's head to build the environment image\n")
	if n := strings.Count(r.out, "qory run: fetched acme/site at "); n != 1 {
		t.Errorf("%d fetches of acme/site, want the build's alone\n%s", n, r.out)
	}
	before(t, r.calls, "build join", "switch image")
}

// TestABuildsFailedFetchEndsTheRun is a run whose fetch for the build fails: the run
// closes failed target_fetch_failed, exit 1, with the fetch's line once. A target the
// fetch finds no repository for, as when the run has no system for it, closes failed
// build_platform_failed. Neither builds nor joins.
func TestABuildsFailedFetchEndsTheRun(t *testing.T) {
	for _, c := range []struct {
		name    string
		fetched bool
		err     error
		reason  contracts.EndCode
		want    string
	}{
		{"the fetch failed", false, errors.New("git fetch exited with status 128"), contracts.EndCodeTargetFetchFailed, "git fetch exited with status 128"},
		{"no repository", false, nil, contracts.EndCodeBuildPlatformFailed, "qory run: build: "},
		// The fetch leaves HEAD at a commit the repository does not have, so git cannot
		// read its environment_ref.
		{"no commit to read the environment_ref of", true, nil, contracts.EndCodeTargetFetchFailed,
			"qory run: The read of the environment definition in the fetched repository failed: git ls-tree: exit status 128; the code is used\n"},
	} {
		t.Run(c.name, func(t *testing.T) {
			p := buildRepo(t, "read")
			t.Cleanup(cmd.SetBuildFetch(time.Minute, func(_ context.Context, dir string, _ []string, _ func(string) string, _ preparation.Target, _ proxygit.Proxy, _ io.Writer) (bool, error) {
				if c.fetched {
					head, err := os.ReadFile(filepath.Join(dir, ".git", "HEAD"))
					if err != nil {
						return false, err
					}
					ref := strings.TrimSpace(strings.TrimPrefix(string(head), "ref: "))
					writeFile(t, filepath.Join(dir, ".git", filepath.FromSlash(ref)), strings.Repeat("ab", 20)+"\n")
				}
				return c.fetched, c.err
			}))
			p.buildJoin = func(context.Context, session.SessionSpec) (*session.Result, error) {
				t.Error("the run built")
				return nil, errors.New("built")
			}
			r := p.run(t, func(string) { t.Error("the session joined") }, nil)
			if cmd.ExitCode(r.err) != 1 {
				t.Errorf("%v (exit %d), want 1\n%s", r.err, cmd.ExitCode(r.err), r.out)
			}
			if len(r.closes) != 1 || r.closes[0].State != event.StateFailed || r.closes[0].Reason != string(c.reason) {
				t.Errorf("the run closed with %+v, want failed %s", r.closes, c.reason)
			}
			if n := strings.Count(r.out, c.want); n != 1 {
				t.Errorf("the output has %q %d times:\n%s", c.want, n, r.out)
			}
		})
	}
}

// TestABuildsRunWithNoHostProxyEndsTheRun is a run that builds its image whose host
// proxy does not open: the fetch for the build fails, and the run closes failed
// target_fetch_failed, exit 1, with the line of a run whose host proxy did not open.
func TestABuildsRunWithNoHostProxyEndsTheRun(t *testing.T) {
	p := buildRepo(t, "read")
	p.proxyErr = func() error { return errors.New("the run's session is joining") }
	p.buildJoin = func(context.Context, session.SessionSpec) (*session.Result, error) {
		t.Error("the run built")
		return nil, errors.New("built")
	}
	r := p.run(t, func(string) { t.Error("the session joined") }, nil)
	if cmd.ExitCode(r.err) != 1 {
		t.Errorf("%v (exit %d), want 1\n%s", r.err, cmd.ExitCode(r.err), r.out)
	}
	if len(r.closes) != 1 || r.closes[0].State != event.StateFailed || r.closes[0].Reason != string(contracts.EndCodeTargetFetchFailed) {
		t.Errorf("the run closed with %+v, want failed %s", r.closes, contracts.EndCodeTargetFetchFailed)
	}
	wants(t, r.out, "did not open: the run's session is joining")
}

// TestABuildsFetchPastItsLimitOrStoppedEndsTheRun is a run whose fetch for the build runs
// past its limit: the run closes cancelled timeout, exit 124, with the line that names the
// fetch's limit; or one that qory run's SIGTERM stops during that fetch: the run closes
// cancelled interrupted, exit 1. Neither builds nor joins. The stopped fetch's limit is an
// hour, so the limit cannot end it before the stop does.
func TestABuildsFetchPastItsLimitOrStoppedEndsTheRun(t *testing.T) {
	for _, c := range []struct {
		name   string
		stop   bool
		limit  time.Duration
		reason string
		exit   int
		want   string
	}{
		{"past its limit", false, 200 * time.Millisecond, event.ReasonTimeout, 124,
			"the run was cancelled during the fetch of the target's default branch for the build:\n  the fetch for the build may take at most 15 minutes; the code is used\n"},
		{"stopped", true, time.Hour, event.ReasonInterrupted, 1, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			p := buildRepo(t, "read")
			t.Cleanup(cmd.SetBuildFetch(c.limit, func(ctx context.Context, _ string, _ []string, _ func(string) string, _ preparation.Target, _ proxygit.Proxy, _ io.Writer) (bool, error) {
				if c.stop {
					if err := syscall.Kill(os.Getpid(), syscall.SIGTERM); err != nil {
						t.Error(err)
					}
				}
				select {
				case <-ctx.Done():
				case <-time.After(30 * time.Second):
					t.Error("the fetch was not stopped")
				}
				return false, ctx.Err()
			}))
			p.buildJoin = func(context.Context, session.SessionSpec) (*session.Result, error) {
				t.Error("the run built")
				return nil, errors.New("built")
			}
			r := p.run(t, func(string) { t.Error("the session joined") }, nil)
			if cmd.ExitCode(r.err) != c.exit {
				t.Errorf("%v (exit %d), want %d\n%s", r.err, cmd.ExitCode(r.err), c.exit, r.out)
			}
			if len(r.closes) != 1 || r.closes[0].State != event.StateCancelled || r.closes[0].Reason != c.reason {
				t.Errorf("the run closed with %+v, want %s", r.closes, c.reason)
			}
			if c.want != "" {
				wants(t, r.out, c.want)
			}
		})
	}
}
