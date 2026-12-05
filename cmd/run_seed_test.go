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
	"github.com/qoryai/qory/internal/secretmask"
)

// TestRunSeedIsHidden is the seed verb a pool's prebuild runs inside a container: in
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

// TestRunPrebuildStepIsHidden is the verb a prebuild from a run code runs behind the
// wall of its run: in the tree, hidden from the help and the command reference. A wrong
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
		fmt.Fprintln(o.Out, "prebuild: through "+password)
		fmt.Fprintln(o.Log, "docker: through "+password)
		return devimage.Result{}, errors.New("no route through " + password)
	})()
	t.Chdir(t.TempDir())
	t.Setenv("HTTPS_PROXY", "http://qory:"+password+"@proxy.example.com:3128")
	out := t.TempDir()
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
	for _, want := range []string{"prebuild: through " + hidden, "docker: through " + hidden, "no route through " + hidden} {
		if !strings.Contains(printed, want) {
			t.Errorf("printed\n%s\nwithout %q", printed, want)
		}
	}
	if !strings.Contains(string(result), "no route through "+hidden) {
		t.Errorf("the result is %s", result)
	}
}
