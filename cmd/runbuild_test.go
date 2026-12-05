package cmd_test

import (
	"context"
	"errors"
	"net/http"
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

	"github.com/qoryai/forager/event"
	"github.com/qoryai/forager/server"
	"github.com/qoryai/forager/session"
	"github.com/qoryai/integrations/contracts"

	"github.com/qoryai/qory/cmd"
	"github.com/qoryai/qory/internal/proxygit/proxygittest"
)

// buildAgent is a wall.image pinned by its digest.
const buildAgent = "registry.example.com/agents/qory@sha256:1111111111111111111111111111111111111111111111111111111111111111"

// buildImages are wall.images with the image a build runs in, and wall.prebuild_image
// naming it, as lines of the wall section.
const buildImages = "  images:\n    prebuild: {ref: registry.example.com/agents/prebuild@sha256:3333333333333333333333333333333333333333333333333333333333333333, runtime: sysbox-runc, docker: true}\n  prebuild_image: prebuild\n"

// The places of the documents' build, see [withBuild], the digests a build's result has
// for them, and the result, as qory run prebuild-step writes it.
const (
	buildTarget      = "registry.example.com/targets/0123456789abcdef"
	buildEnvironment = "registry.example.com/environments/0123456789abcdef"
	buildDigest      = "sha256:4444444444444444444444444444444444444444444444444444444444444444"
	buildEnvDigest   = "sha256:5555555555555555555555555555555555555555555555555555555555555555"
	builtResult      = `{"target":{"name":"` + buildTarget + `","digest":"` + buildDigest + `","size":42},"environment":{"name":"` + buildEnvironment + `","digest":"` + buildEnvDigest + `"}}`
)

// withBuild sets the documents' build, with its places under registry.example.com.
func withBuild(d map[string]any) {
	d["build"] = map[string]any{
		"environment_ref":         "env-3f2a91c4",
		"image_destination":       buildTarget,
		"environment_destination": buildEnvironment,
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
	p := newPushRepo(t, access)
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
// closes failed machine_setup_invalid. With every setting, wall.image by a tag too, the run
// builds and goes on to its session.
func TestARunWithABuildNeedsTheMachinesBuildSettings(t *testing.T) {
	const wallLine = "qory run: set wall.image, wall.user and wall.prebuild_image in forager.yaml: a run that builds its target's image needs them; the code is used\n"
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
		{"every setting", "pool:\n  registry: registry.example.com\n  run_config: /srv/pool/runs\n", "  image: " + buildAgent + "\n  user: \"1000:1000\"\n" + buildImages, ""},
		{"image by tag", "", "  image: example.com/agent:1\n  user: \"1000:1000\"\n" + buildImages, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			p := newPushRepo(t, "read")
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
// documents have a build, on a machine whose forager.yaml has no wall section: the run
// stops with the fix on its line, exit 1, closes failed machine_setup_invalid, and its
// session never joins.
func TestARunWithABuildNeedsTheMachinesBuildSettingsWithNoWall(t *testing.T) {
	p := newPushRepo(t, "read")
	writeFile(t, filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "qory", "forager.yaml"), "pool:\n  registry: registry.example.com\n  run_config: /srv/pool/runs\n")
	p.change = withBuild
	r := p.run(t, func(string) { t.Error("the session joined") }, nil)
	if cmd.ExitCode(r.err) != 1 {
		t.Errorf("%v (exit %d), want 1\n%s", r.err, cmd.ExitCode(r.err), r.out)
	}
	wants(t, r.out, "qory run: set wall.image, wall.user and wall.prebuild_image in forager.yaml: a run that builds its target's image needs them; the code is used\n")
	wantsMachineSetupInvalid(t, r.closes, r.calls)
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
	// writes into its own folder alone.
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
	if len(builds) != 1 {
		t.Fatalf("%d build joins", len(builds))
	}
	b := builds[0]
	folder := filepath.Join(os.Getenv("XDG_STATE_HOME"), "qory", "pool", "runs", r.runID)
	real, _ := filepath.EvalSymlinks(filepath.Dir(folder))
	if b.Dir != filepath.Join(real, r.runID, "work") || !slices.Equal(b.Written, []string{b.Dir, filepath.Join(real, r.runID, "out")}) || len(b.Mounts) != 1 || b.Mounts[0].Path != filepath.Join(real, r.runID, "out") {
		t.Errorf("the build join works in %s, writes %q, mounts %+v", b.Dir, b.Written, b.Mounts)
	}
	if !b.Build || b.Runtime != nil || b.Env == nil || len(b.Env) != 0 || !reflect.DeepEqual(b.Variables, session.Variables{Deny: []string{"*"}}) || b.LaunchFixed != nil || b.LaunchDefaults != nil {
		t.Errorf("the build join has build %v, env %q, variables %+v, launch %q %q", b.Build, b.Env, b.Variables, b.LaunchFixed, b.LaunchDefaults)
	}
	if !slices.Equal(b.ForagerFiles, []string{filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "qory")}) {
		t.Errorf("the build join's Forager files are %q", b.ForagerFiles)
	}
	want := session.Built{Image: buildTarget + "@" + buildDigest, Size: 42, Commit: p.first, EnvironmentRef: "env-3f2a91c4", EnvironmentImage: buildEnvironment + "@" + buildEnvDigest}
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

// TestARunBuildsOnceForAllItsSessions is a run of two sessions whose documents have a
// build: the build join, dev.qory.run.built and the switch come once, before session 1.
func TestARunBuildsOnceForAllItsSessions(t *testing.T) {
	p, _ := sharedPushRepo(t, laterAnswer(2, "claude", "example-provider-2", 30))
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

// TestARunWhoseBuildFailsEndsBeforeItsSession is a run whose build fails: the run closes
// failed with the build's end code, or, past the build's limit, cancelled with timeout
// and exit 124, with the build's cause once on the last lines. Nothing is written to
// dev.qory.run.built, the image is not switched or fetched, and no session joins.
func TestARunWhoseBuildFailsEndsBeforeItsSession(t *testing.T) {
	for _, c := range []struct {
		name   string
		join   func(t *testing.T) func(context.Context, session.SessionSpec) (*session.Result, error)
		reason string
		state  string
		exit   int
		want   string
	}{
		{"no session", func(*testing.T) func(context.Context, session.SessionSpec) (*session.Result, error) {
			return func(context.Context, session.SessionSpec) (*session.Result, error) {
				return nil, errors.New("the wall did not start")
			}
		}, string(contracts.EndCodePrebuildFailed), event.StateFailed, 1,
			"qory run: build: check the wall and wall.prebuild_image in the run configuration's forager.yaml: the build's session behind the wall did not start: the wall did not start\n"},
		{"environment image missing", func(t *testing.T) func(context.Context, session.SessionSpec) (*session.Result, error) {
			return standIn(t, `{"error":"build: the environment image is not in its registry","image_missing":true}`, 1)
		}, string(contracts.EndCodeEnvironmentImageMissing), event.StateFailed, 1, "qory run: build: the environment image is not in its registry\n"},
		{"image too large", func(t *testing.T) func(context.Context, session.SessionSpec) (*session.Result, error) {
			return standIn(t, `{"error":"build: the image is too large","image_too_large":true}`, 1)
		}, string(contracts.EndCodePrebuiltImageTooLarge), event.StateFailed, 1, "qory run: build: the image is too large\n"},
		{"build failed", func(t *testing.T) func(context.Context, session.SessionSpec) (*session.Result, error) {
			return standIn(t, `{"error":"build: the devcontainer build failed"}`, 1)
		}, string(contracts.EndCodePrebuildFailed), event.StateFailed, 1, "qory run: build: the devcontainer build failed\n"},
		{"no result", func(t *testing.T) func(context.Context, session.SessionSpec) (*session.Result, error) {
			return standIn(t, "", 3)
		}, string(contracts.EndCodePrebuildFailed), event.StateFailed, 1, "qory run: build: check the build's lines behind the wall: its result, out/result.json, could not be read: "},
		{"past its limit", func(t *testing.T) func(context.Context, session.SessionSpec) (*session.Result, error) {
			return standIn(t, `{"error":"build: the build ran past its limit of 30 minutes and was stopped","timed_out":true}`, 1)
		}, event.ReasonTimeout, event.StateCancelled, 124,
			"the run was cancelled during the build of the environment image:\n  the build may take at most 30 minutes; the code is used\n"},
	} {
		t.Run(c.name, func(t *testing.T) {
			p := buildRepo(t, "read")
			p.buildJoin = c.join(t)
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

// TestTheSwitchIsSentAgainWithTheSameImage is a run whose gateway answers the switch 503
// twice, as it does while it reopens the run: the run sends the same image three times,
// and then goes on to its session. A gateway that answers 503 a third time ends the run
// failed, with no fourth switch and no session.
func TestTheSwitchIsSentAgainWithTheSameImage(t *testing.T) {
	t.Cleanup(cmd.SetSwitchWait(time.Millisecond))
	for _, c := range []struct {
		name    string
		busy    int
		session bool
	}{
		{"two 503s", 2, true},
		{"three 503s", 3, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			p := buildRepo(t, "read")
			var mu sync.Mutex
			var refs []string
			p.switchImage = func(_ context.Context, ref string) (session.Image, error) {
				mu.Lock()
				defer mu.Unlock()
				refs = append(refs, ref)
				if len(refs) <= c.busy {
					return session.Image{}, &server.StatusError{What: "the switch", Status: http.StatusServiceUnavailable}
				}
				return session.Image{Ref: ref}, nil
			}
			joined := false
			r := p.run(t, func(string) { joined = true }, nil)
			want := buildTarget + "@" + buildDigest
			if len(refs) != 3 || slices.ContainsFunc(refs, func(ref string) bool { return ref != want }) {
				t.Errorf("switched to %q", refs)
			}
			if joined != c.session || (r.err == nil) != c.session {
				t.Errorf("joined %v, %v\n%s", joined, r.err, r.out)
			}
		})
	}
}

// TestARunWithABuildStopsBeforeItWhenItCannotBuild is a run whose documents have a build:
// with a policy that selects another image than wall.prebuild_image, the run closes failed
// machine_setup_invalid; with a policy that is not the server's run configuration, it
// closes failed. Neither fetches nor builds.
func TestARunWithABuildStopsBeforeItWhenItCannotBuild(t *testing.T) {
	for _, c := range []struct {
		name, image, source, reason, want string
	}{
		{"another image", "example.com/other:1", "fetched", string(contracts.EndCodeMachineSetupInvalid),
			"qory run: ask Qory Apiary's instance admin: the run's policy selects the image example.com/other:1, and a run that builds its target's image starts in wall.prebuild_image; the code is used\n"},
		{"the machine's policy", "", "config", "",
			"qory run: build: set a run configuration for the run's workspace in Qory Apiary: the build runs under its policy alone, and the run's policy is the gateway's machine's\n"},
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

// TestABuildingReadRunChecksTheImageItSwitchesTo is a read run whose documents have a
// build: it opens in the build's image, which has nested Docker, and its read rules check
// the image it switches to. An image by reference passes; one with nested Docker stops
// the run read_needs_no_nested_docker before the image's fetch and the session.
func TestABuildingReadRunChecksTheImageItSwitchesTo(t *testing.T) {
	for _, c := range []struct {
		name   string
		docker bool
	}{
		{"by reference", false},
		{"with nested Docker", true},
	} {
		t.Run(c.name, func(t *testing.T) {
			p := buildRepo(t, "read")
			p.switchImage = func(_ context.Context, ref string) (session.Image, error) {
				return session.Image{Ref: ref, Docker: c.docker}, nil
			}
			joined := false
			r := p.run(t, func(string) { joined = true }, nil)
			if !c.docker {
				if r.err != nil || !joined {
					t.Errorf("%v: %q\n%s", r.err, r.calls, r.out)
				}
				return
			}
			if len(r.closes) != 1 || r.closes[0].Reason != event.ReasonReadNeedsNoNestedDocker {
				t.Errorf("the run closed with %+v\n%s", r.closes, r.out)
			}
			if slices.Contains(r.calls, "fetch image") || joined {
				t.Errorf("the run went on: %q", r.calls)
			}
		})
	}
}

// TestARunThatFetchesNothingStillFetchesForItsBuild is a read run whose documents have a
// build, a harness document and inputs that list destinations, so it fetches none of its
// repositories: it still has the one fetch step, which fetches the head of the target's
// default branch for the build and no repository of the run, and then builds.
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
	if len(names) != 1 {
		t.Errorf("the fetch steps are %q, want one", names)
	}
	wants(t, r.out, "qory run: fetching "+proxygittest.Host+"/acme/site at its default branch's head to build the environment image\n")
	if n := strings.Count(r.out, "qory run: fetched acme/site at "); n != 1 {
		t.Errorf("%d fetches of acme/site, want the build's alone\n%s", n, r.out)
	}
	before(t, r.calls, "build join", "switch image")
}
