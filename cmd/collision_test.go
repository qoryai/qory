package cmd_test

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/qoryai/qory/cmd"
)

// TestCollisionOutput composes the collision fixture from a checkout, with its stack in
// qory.yaml and in qory-stack.yaml, and checks that the output names what happened and
// prints the stack lines that fix it, for the file that was read.
func TestCollisionOutput(t *testing.T) {
	for _, file := range []string{"qory.yaml", "qory-stack.yaml"} {
		t.Run(file, func(t *testing.T) { testCollisionOutput(t, file) })
	}
}

func testCollisionOutput(t *testing.T, file string) {
	root := newCheckout(t)
	copyFixture(t, "collision-fails", root)
	args := []string{"harness", "compose"}
	if file == "qory-stack.yaml" {
		// A stack file has the members of qory.yaml's harness section at the top, no target,
		// and an extending block at a repository's root.
		config := filepath.Join(root, "qory.yaml")
		text := strings.Replace(readText(t, config), "harness:\n  target:\n    runtime: claude\n    model: opus\n", "", 1)
		writeFile(t, filepath.Join(root, file), strings.ReplaceAll(text, "\n  ", "\n")+"extending:\n  kinds: [skills]\n")
		if err := os.Remove(config); err != nil {
			t.Fatal(err)
		}
		args = append(args, "--runtime", "claude")
	}
	out, err := run(t, args...)
	if !errors.Is(err, cmd.ErrReported) {
		t.Fatalf("err = %v, want one marked reported", err)
	}
	if cmd.ExitCode(err) != cmd.ExitCollision {
		t.Errorf("exit code %d, want %d", cmd.ExitCode(err), cmd.ExitCollision)
	}
	for _, want := range []string{"skills/test is provided by 3 modules", "Fix", "- name: core", "- name: nextjs", "skills: [test]", "For example, in " + file + ":"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "- name: team") {
		t.Errorf("the kept module got an exclude:\n%s", out)
	}
}
