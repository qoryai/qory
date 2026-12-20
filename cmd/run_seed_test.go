package cmd_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/qoryai/qory/cmd"
	devimage "github.com/qoryai/qory/internal/prebuild"
	"github.com/qoryai/qory/internal/runtimelist"
	"github.com/qoryai/qory/internal/secretmask"
)

// TestRunSeedIsHidden is the seed verb a run's build runs inside a container: in
// the tree, hidden from the help and the command reference.
func TestRunSeedIsHidden(t *testing.T) {
	if c, _, _ := cmd.Root().Find([]string{"run", "seed"}); c == nil || c.Name() != "seed" || !c.Hidden {
		t.Error("qory run seed is not a hidden verb")
	}
	out, err := run(t, "run", "--help")
	if err != nil {
		t.Fatal(err)
	}
	lacks(t, out, "seed")
}

// TestRunSeedExitsWithItsCause is the seed verb's failures: a refusal of the image, the
// tree or the configuration, such as a seed folder a command wrote in, exits 3; a failed
// lifecycle command, also one a signal to the verb stopped, 4; and any other failure 1,
// so the build can tell them apart.
func TestRunSeedExitsWithItsCause(t *testing.T) {
	for _, c := range []struct {
		name   string
		config string
		seeded bool
		exit   int
	}{
		{"no configuration", "", false, 3},
		{"a failed command", `{"image": "alpine", "onCreateCommand": "exit 2"}`, false, 4},
		{"a seed folder that holds files", `{"image": "alpine", "onCreateCommand": "true"}`, true, 1},
		// The verb is the container's first process: a command that signals it stops the
		// commands, and the verb ends with their failure, never killed by the signal.
		{"a command that signals the verb", `{"image": "alpine", "onCreateCommand": "kill -HUP $PPID; sleep 5"}`, false, 4},
		{"a command that writes in the seed folder", `{"image": "alpine", "onCreateCommand": "mkdir ../seed/x"}`, false, 3},
	} {
		t.Run(c.name, func(t *testing.T) {
			root := t.TempDir()
			p := devimage.SeedPaths{Workspace: filepath.Join(root, "workspace"), Seed: filepath.Join(root, "seed"), Hooks: filepath.Join(root, "hooks"),
				Proxy: filepath.Join(root, "proxy")}
			for _, dir := range []string{filepath.Join(p.Workspace, ".devcontainer"), p.Seed, p.Proxy} {
				if err := os.MkdirAll(dir, 0o755); err != nil {
					t.Fatal(err)
				}
			}
			list, err := runtimelist.Encode([]runtimelist.Runtime{{Name: "claude", Title: "Claude Code", SystemConfig: []string{filepath.Join(root, "managed")}}})
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(p.Proxy, devimage.RuntimesFile), list, 0o644); err != nil {
				t.Fatal(err)
			}
			if c.config != "" {
				if err := os.WriteFile(filepath.Join(p.Workspace, ".devcontainer", "devcontainer.json"), []byte(c.config), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			if c.seeded {
				if err := os.WriteFile(filepath.Join(p.Seed, "x"), nil, 0o644); err != nil {
					t.Fatal(err)
				}
			}
			t.Cleanup(cmd.SetSeedPaths(p))
			if _, err := run(t, "run", "seed"); cmd.ExitCode(err) != c.exit {
				t.Errorf("qory run seed: %v, exit %d, want %d", err, cmd.ExitCode(err), c.exit)
			}
		})
	}
}

// TestRunPrebuildAndFetchOnlyAreGone checks that qory run has no prebuild verb and no
// --fetch-only flag, and qory run prepare no --fetch-only flag: a pool fetches and
// builds a prebuild in its process.
func TestRunPrebuildAndFetchOnlyAreGone(t *testing.T) {
	if c, _, _ := cmd.Root().Find([]string{"run", "prebuild"}); c != nil && c.Name() == "prebuild" {
		t.Error("qory run prebuild is a verb")
	}
	for _, path := range [][]string{{"run"}, {"run", "prepare"}} {
		c, _, err := cmd.Root().Find(path)
		if err != nil {
			t.Fatal(err)
		}
		if c.Flags().Lookup("fetch-only") != nil {
			t.Errorf("qory %v has --fetch-only", path)
		}
	}
	if _, err := run(t, "run", "--fetch-only"); err == nil || cmd.ExitCode(err) != cmd.ExitInput {
		t.Errorf("qory run --fetch-only: %v, exit %d", err, cmd.ExitCode(err))
	}
}

// TestRunPrebuildStepIsHidden is the verb that a run that builds its target's image runs
// behind its wall: in the tree, hidden from the help and the command reference. A wrong
// argument is an input error, before anything is built.
func TestRunPrebuildStepIsHidden(t *testing.T) {
	if c, _, _ := cmd.Root().Find([]string{"run", "prebuild-step"}); c == nil || c.Name() != "prebuild-step" || !c.Hidden {
		t.Error("qory run prebuild-step is not a hidden verb")
	}
	out, err := run(t, "run", "--help")
	if err != nil {
		t.Fatal(err)
	}
	lacks(t, out, "prebuild-step")
	if _, err := run(t, "run", "prebuild-step", "--out", "relative"); err == nil || cmd.ExitCode(err) != cmd.ExitInput {
		t.Errorf("a relative --out: %v, exit %d", err, cmd.ExitCode(err))
	}
	if _, err := run(t, "run", "prebuild-step", "--tag", "x"); err == nil || cmd.ExitCode(err) != cmd.ExitInput {
		t.Errorf("an unknown flag: %v, exit %d", err, cmd.ExitCode(err))
	}
}

// TestRunPrebuildStepHidesTheProxysPassword is a prebuild-step whose environment has a
// proxy with a password, and whose build prints that password and fails with it: the
// output and the result have it hidden.
func TestRunPrebuildStepHidesTheProxysPassword(t *testing.T) {
	const password = "pr0xy-pa55word-of-the-step"
	old := secretmask.SetDefault(secretmask.New())
	defer secretmask.SetDefault(old)
	defer cmd.SetBuildPrebuildStep(func(_ context.Context, o devimage.Options) (devimage.Result, error) {
		fmt.Fprintln(o.Out, "build: through "+password)
		fmt.Fprintln(o.Log, "docker: through "+password)
		return devimage.Result{}, errors.New("no route through " + password)
	})()
	t.Chdir(t.TempDir())
	t.Setenv("HTTPS_PROXY", "http://qory:"+password+"@proxy.example.com:3128")
	out := t.TempDir()
	if err := os.WriteFile(filepath.Join(out, devimage.RuntimesFile), []byte(`{"runtimes": []}`), 0o600); err != nil {
		t.Fatal(err)
	}
	printed, err := run(t, "run", "prebuild-step", "--out", out, "--run-id", "0191f2a4-3c5e-7b8d-9e0f-1a2b3c4d5e6f",
		"--image-destination", "registry.example/targets/0123456789abcdef", "--environment-destination", "registry.example/environments/0123456789abcdef",
		"--user", "1000:1000")
	if err == nil {
		t.Fatal("the step succeeded")
	}
	result, rerr := os.ReadFile(filepath.Join(out, "result.json"))
	if rerr != nil {
		t.Fatal(rerr)
	}
	lacks(t, printed+string(result), password)
	hidden := secretmask.Placeholder
	for _, want := range []string{"build: through " + hidden, "docker: through " + hidden, "no route through " + hidden} {
		if !strings.Contains(printed, want) {
			t.Errorf("printed\n%s\nwithout %q", printed, want)
		}
	}
	if !strings.Contains(string(result), "no route through "+hidden) {
		t.Errorf("the result is %s", result)
	}
}
