package cmd_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/qoryai/integrations/contracts"

	"github.com/qoryai/qory/cmd"
)

// buildAgent is a wall.image pinned by its digest.
const buildAgent = "registry.example.com/agents/qory@sha256:1111111111111111111111111111111111111111111111111111111111111111"

// buildImages are wall.images with the image a build runs in, and wall.prebuild_image
// naming it, as lines of the wall section.
const buildImages = "  images:\n    prebuild: {ref: registry.example.com/agents/prebuild@sha256:3333333333333333333333333333333333333333333333333333333333333333, runtime: sysbox-runc, docker: true}\n  prebuild_image: prebuild\n"

// withBuild sets the documents' build, with its places under registry.example.com.
func withBuild(d map[string]any) {
	d["build"] = map[string]any{
		"environment_ref":         "env-3f2a91c4",
		"image_destination":       "registry.example.com/targets/0123456789abcdef",
		"environment_destination": "registry.example.com/environments/0123456789abcdef",
	}
}

// TestARunWithABuildNeedsTheMachinesBuildSettings is a run from a run code whose documents
// have a build, on machines whose forager.yaml lacks a setting the build takes: wall.image
// pinned by its digest, wall.user or wall.prebuild_image, or a pool.registry that the
// build's places are not under. The run stops before any container starts, with the fix
// on its line, exit 1, and closes failed machine_setup_invalid. With every setting, the
// run goes on to its session.
func TestARunWithABuildNeedsTheMachinesBuildSettings(t *testing.T) {
	const wallLine = "qory run: set wall.image, pinned by its digest, wall.user and wall.prebuild_image in forager.yaml: a run that builds its target's image needs them; the code is used\n"
	const registry = "pool:\n  registry: registry.example.com/targets\n  run_config: /srv/pool/runs\n"
	for _, c := range []struct {
		// pool is the pool section of forager.yaml, wall the lines of its wall section after
		// the adapter, the command and the helper.
		name, pool, wall, want string
	}{
		{"image by tag", "", "  image: example.com/agent:1\n  user: \"1000:1000\"\n" + buildImages, wallLine},
		{"no user", "", "  image: " + buildAgent + "\n" + buildImages, wallLine},
		{"no prebuild image", "", "  image: " + buildAgent + "\n  user: \"1000:1000\"\n", wallLine},
		{"places off the registry", registry, "  image: " + buildAgent + "\n  user: \"1000:1000\"\n" + buildImages,
			"qory run: set pool.registry to the registry of Qory Apiary's QORY_REGISTRY, or ask its instance admin: the run's environment_destination is not under \"registry.example.com/targets\"; the code is used\n"},
		{"every setting", "pool:\n  registry: registry.example.com\n  run_config: /srv/pool/runs\n", "  image: " + buildAgent + "\n  user: \"1000:1000\"\n" + buildImages, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			p := newPushRepo(t, "read")
			docker, log := fakeDocker(t)
			writeFile(t, filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "qory", "forager.yaml"),
				c.pool+"wall:\n  adapter: docker\n  command: "+docker+"\n  helper: "+staticELF(t)+"\n"+c.wall)
			p.change = withBuild
			r := p.run(t, nil, nil)
			if c.want == "" {
				if r.err != nil {
					t.Fatalf("%v\n%s", r.err, r.out)
				}
				if len(r.closes) != 1 || r.closes[0].Reason == string(contracts.EndCodeMachineSetupInvalid) {
					t.Errorf("the run closed with %+v", r.closes)
				}
				return
			}
			if cmd.ExitCode(r.err) != 1 {
				t.Errorf("%v (exit %d), want 1\n%s", r.err, cmd.ExitCode(r.err), r.out)
			}
			wants(t, r.out, c.want)
			wantsMachineSetupInvalid(t, r.closes, r.calls)
			wantsNoEngineCommand(t, log)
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
	wants(t, r.out, "qory run: set wall.image, pinned by its digest, wall.user and wall.prebuild_image in forager.yaml: a run that builds its target's image needs them; the code is used\n")
	wantsMachineSetupInvalid(t, r.closes, r.calls)
}
