package config_test

import (
	"path/filepath"
	"testing"

	"github.com/qoryai/qory/internal/config"
)

// TestCommandsAreTheCheckoutRootsAlone is the commands of the checkout root's file, as
// written, with or without its machine keys; the user's file sets none.
func TestCommandsAreTheCheckoutRootsAlone(t *testing.T) {
	home := hermetic(t)
	write(t, filepath.Join(home, ".config", "qory", "qory.yaml"), "commands: {test: make user-test}\n")
	root := t.TempDir()
	write(t, filepath.Join(root, "qory.yaml"), "commands:\n  install: pnpm install --frozen-lockfile\n  test: pnpm test -- --run\n")
	want := config.Commands{Install: "pnpm install --frozen-lockfile", Test: "pnpm test -- --run"}
	for _, own := range []bool{true, false} {
		c, err := config.Load(root, own)
		if err != nil {
			t.Fatal(err)
		}
		if c.Commands != want {
			t.Errorf("own %v: the commands are %+v", own, c.Commands)
		}
	}
	write(t, filepath.Join(root, "qory.yaml"), "worktree: {dir: ../trees}\n")
	c, err := config.Load(root, true)
	if err != nil {
		t.Fatal(err)
	}
	if c.Commands != (config.Commands{}) {
		t.Errorf("the user's commands were taken as the checkout's: %+v", c.Commands)
	}
}
