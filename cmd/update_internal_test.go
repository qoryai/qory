package cmd

import (
	"slices"
	"strings"
	"testing"

	"github.com/qoryai/forager/session"
	"github.com/qoryai/forager/wall"

	"github.com/qoryai/qory/internal/config"
	"github.com/qoryai/qory/internal/pool/prebuild"
	"github.com/qoryai/qory/internal/ui"
)

// TestNoticeIsABoxWithTheVersionsAndTheCommand pins the notice a command ends with when
// a newer release exists: a frame, the two versions, the changelog and qory update.
func TestNoticeIsABoxWithTheVersionsAndTheCommand(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	var out strings.Builder
	notice(ui.New(&out), "0.4.0", "0.5.0")
	for _, want := range []string{
		"╔═", "═╗", "╚═", "═╝",
		"║                  Update available! 0.4.0 → 0.5.0                  ║",
		"║   Changelog: https://github.com/qoryai/qory/releases/tag/v0.5.0   ║",
		"║                   Run \"qory update\" to update.                    ║",
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("the notice lacks %q:\n%s", want, out.String())
		}
	}
	if !strings.HasPrefix(out.String(), "\n  ╔") || !strings.HasSuffix(out.String(), "╝\n\n") {
		t.Errorf("the notice is not set off by blank lines:\n%q", out.String())
	}
}

// TestStartUpdateCheckIsSilentOffATerminal pins that the daily look is skipped when the
// output is not a terminal, and when QORY_NO_UPDATE_CHECK or CI is set, by asking that
// the returned function prints nothing to a buffer with a release version behind
// anything.
func TestStartUpdateCheckIsSilentOffATerminal(t *testing.T) {
	was := Version
	t.Cleanup(func() { Version = was })
	Version = "0.0.1"
	var out strings.Builder
	StartUpdateCheck(&out, nil)()
	if out.Len() != 0 {
		t.Errorf("a buffer got a notice:\n%s", out.String())
	}
}

// TestNoUpdateCheckInsideTheWall feeds the command lines enclose gives the wall to run
// the qory binary as the relay, the start of a nested Docker and its filter on the
// daemon's socket, the hook forwarder, the exec step and the hold of the setup
// container, and the setup commands with their runner inside the wall, to the check
// that keeps the look for a release out of the container: each is a verb the wall runs
// inside, with -v before it too, and no verb a person runs is. The setup command is qory run prepare from the qory inside.
func TestNoUpdateCheckInsideTheWall(t *testing.T) {
	var spec runSpec
	r := &config.Forager{Wall: &config.ForagerWall{Adapter: config.WallDocker, Image: "example.com/agent:1", Helper: "/opt/qory/qory-linux", Setup: config.SetupInside}}
	if err := enclose(&spec, r, wallOptions{}, "", false, "/usr/local/bin/qory", t.TempDir(), t.TempDir()); err != nil {
		t.Fatal(err)
	}
	if err := runSetup(t.Context(), nil, &spec, false, ""); err != nil {
		t.Fatal(err)
	}
	d, ok := spec.Wall.(*wall.Docker)
	setup := spec.SessionSpec.Setup
	if !ok || spec.Forwarder[0] != wall.HelperPath || len(setup) != 1 || len(spec.SetupRunner) == 0 || spec.SetupRunner[0] != wall.HelperPath {
		t.Fatalf("the wall is %#v, the forwarder %v, the setup %v through %v", spec.Wall, spec.Forwarder, setup, spec.SetupRunner)
	}
	if want := []string{wall.HelperPath, "run", "prepare"}; setup[0].Name != "prepare" || !slices.Equal(setup[0].Args, want) {
		t.Errorf("the setup command is %v, want prepare: %v", setup[0], want)
	}
	if want := []string{wall.HelperPath, "run", "setup-command"}; !slices.Equal(spec.SetupRunner, want) {
		t.Errorf("the setup runner is %v, want %v", spec.SetupRunner, want)
	}
	if want := []string{"run", "hold"}; !slices.Equal(d.HoldArgs, want) {
		t.Errorf("the hold is %v, want %v", d.HoldArgs, want)
	}
	for _, args := range [][]string{
		append(slices.Clone(d.RelayArgs), "3128=172.30.0.1:40000"),
		append(slices.Clone(d.NestArgs), "--dir", "/w", "--user", "1000:1000", "--", "claude", "--settings", "/w/settings.json"),
		append(slices.Clone(d.NestArgs), "--filter", "--dir", "/w", "--owner", "1000:1000"),
		spec.Forwarder[1:],
		setup[0].Args[1:],
		append(slices.Clone(spec.SetupRunner[1:]), "1", "--", wall.HelperPath, "run", "prepare"),
		d.HoldArgs,
		append(slices.Clone(spec.Exec[1:]), "--unset", "CLAUDE_CONFIG_DIR", "--", "/bin/sh", "-c", "true"),
		append(slices.Clone(prebuild.StepArgs), "--out", "/w/out", "--run-id", "0191f2a4-3c5e-7b8d-9e0f-1a2b3c4d5e6f"),
		{"destination", "clone", "tg_web0000000000000"},
	} {
		if !walledVerb(args) {
			t.Errorf("%v: not a verb the wall runs inside", args)
		}
		if !walledVerb(append([]string{"-v"}, args...)) {
			t.Errorf("-v %v: not a verb the wall runs inside", args)
		}
	}
	for _, args := range [][]string{
		{"run", "claude", "--", "-p", "hi"},
		{"run", "--image", "go-docker"},
		{"run", "resend", "0191f2a4-3c5e-7b8d-9e0f-1a2b3c4d5e6f"},
		{"run"},
		{"config"},
		{"no-such-verb"},
		nil,
	} {
		if walledVerb(args) {
			t.Errorf("%v: read as a verb the wall runs inside", args)
		}
	}
}

// TestEveryWalledRunStartsThroughExec holds enclose, where qory builds the spec of every
// walled run, to setting SessionSpec.Exec to the helper inside the container in its exec mode,
// which Forager needs for a walled run: the default image, one the policy selects,
// --image, and --wall docker. A run without a wall gets none.
func TestEveryWalledRunStartsThroughExec(t *testing.T) {
	want := []string{wall.HelperPath, "run", "exec"}
	section := &config.ForagerWall{Adapter: config.WallDocker, Image: "example.com/agent:1", Helper: "/opt/qory/qory-linux",
		Images: []config.ForagerImage{{Name: "go", Ref: "example.com/agent-go:1"}}}
	for _, c := range []struct {
		name     string
		r        *config.Forager
		o        wallOptions
		selected string
	}{
		{"the default image", &config.Forager{Wall: section}, wallOptions{}, ""},
		{"the policy's image", &config.Forager{Wall: section}, wallOptions{}, "go"},
		{"--image", &config.Forager{Wall: section}, wallOptions{image: "example.com/other:2"}, ""},
		{"--wall docker", &config.Forager{Wall: &config.ForagerWall{Helper: "/opt/qory/qory-linux"}}, wallOptions{name: config.WallDocker, image: "example.com/agent:1"}, ""},
	} {
		var spec runSpec
		if err := enclose(&spec, c.r, c.o, c.selected, false, "/opt/qory/qory-linux", t.TempDir(), t.TempDir()); err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if spec.Wall == nil || !slices.Equal(spec.Exec, want) {
			t.Errorf("%s: the wall is %#v, Exec %v, want %v", c.name, spec.Wall, spec.Exec, want)
		}
	}
	var spec runSpec
	if err := enclose(&spec, &config.Forager{Wall: section}, wallOptions{name: wallOff}, "", false, "/opt/qory/qory-linux", t.TempDir(), t.TempDir()); err != nil {
		t.Fatal(err)
	}
	if spec.Wall != nil || spec.Exec != nil {
		t.Errorf("without a wall: the wall is %#v, Exec %v", spec.Wall, spec.Exec)
	}
}

// TestWallImagesAllowGoesToForager holds enclose to passing wall.images_allow to
// Forager as OpenSpec.ImagesAllow, its mapping entries as OpenSpec.ImagePrefixes, and none
// when the file lists none. A policy that names its image by a reference pinned by digest
// is Forager's to allow or refuse under the list, not qory's to refuse as a name
// wall.images does not define; and a list without a default image, a list of mapping
// entries alone included, is refused as input.
func TestWallImagesAllowGoesToForager(t *testing.T) {
	const ref = "registry.example/agents/go@sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	allow := []string{"registry.example/agents/", "ghcr.io/acme"}
	prefixes := []session.ImagePrefix{{Prefix: "registry.example/org/", Runtime: "sysbox-runc", Docker: true}, {Prefix: "ghcr.io/other/"}}
	section := func(image string, allow []string, prefixes []session.ImagePrefix) *config.Forager {
		return &config.Forager{Wall: &config.ForagerWall{Adapter: config.WallDocker, Image: image, Helper: "/opt/qory/qory-linux", ImagesAllow: allow, ImagePrefixes: prefixes}}
	}
	for _, c := range []struct {
		name         string
		r            *config.Forager
		o            wallOptions
		selected     string
		want         []string
		wantPrefixes []session.ImagePrefix
	}{
		{"the list", section("example.com/agent:1", allow, nil), wallOptions{}, "", allow, nil},
		{"the list, a policy's reference", section("example.com/agent:1", allow, nil), wallOptions{}, ref, allow, nil},
		{"the list, --image the default", section("", allow, nil), wallOptions{image: "example.com/agent:1"}, ref, allow, nil},
		{"both forms", section("example.com/agent:1", allow, prefixes), wallOptions{}, ref, allow, prefixes},
		{"mapping entries alone", section("example.com/agent:1", nil, prefixes), wallOptions{}, ref, nil, prefixes},
		{"none", section("example.com/agent:1", nil, nil), wallOptions{}, "", nil, nil},
		{"none, a policy's reference", section("example.com/agent:1", nil, nil), wallOptions{}, ref, nil, nil},
	} {
		var spec runSpec
		if err := enclose(&spec, c.r, c.o, c.selected, false, "/opt/qory/qory-linux", t.TempDir(), t.TempDir()); err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if !slices.Equal(spec.ImagesAllow, c.want) || (c.want == nil) != (spec.ImagesAllow == nil) {
			t.Errorf("%s: OpenSpec.ImagesAllow is %q, want %q", c.name, spec.ImagesAllow, c.want)
		}
		if !slices.Equal(spec.ImagePrefixes, c.wantPrefixes) {
			t.Errorf("%s: OpenSpec.ImagePrefixes is %+v, want %+v", c.name, spec.ImagePrefixes, c.wantPrefixes)
		}
	}
	want := "wall.images_allow in forager.yaml needs a default image: --image, or wall.image"
	for name, r := range map[string]*config.Forager{"a list": section("", allow, nil), "a list of mapping entries": section("", nil, prefixes)} {
		var spec runSpec
		err := enclose(&spec, r, wallOptions{}, ref, false, "/opt/qory/qory-linux", t.TempDir(), t.TempDir())
		if err == nil || err.Error() != want || ExitCode(err) != ExitInput {
			t.Errorf("%s without a default: %v (exit %d), want %q", name, err, ExitCode(err), want)
		}
	}
}
