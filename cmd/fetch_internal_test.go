package cmd

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/qoryai/qory/internal/config"
)

// TestTheSuiteRunsTheFetchCommandsBetweenInstallAndTest: the after step's command of the
// working folder runs the install command, then each fetch command, then the test command.
// A fetch command that fails stops the command with its exit status, as a failed install
// does: the next fetch command and the test do not run.
func TestTheSuiteRunsTheFetchCommandsBetweenInstallAndTest(t *testing.T) {
	commands := config.Commands{Install: "echo install >> order", Test: "echo test >> order"}
	for _, c := range []struct {
		name  string
		fetch []string
		exit  int
		order string
	}{
		{"two fetch commands", []string{"echo fetch1 >> order", "echo fetch2 >> order"}, 0, "install\nfetch1\nfetch2\ntest\n"},
		{"a failed fetch", []string{"echo fetch1 >> order", "(exit 7)", "echo fetch2 >> order"}, 7, "install\nfetch1\n"},
	} {
		t.Run(c.name, func(t *testing.T) {
			spec := &runSpec{}
			spec.Dir = workspaceRepo(t)
			r := openSuites(context.Background(), suiteSetup{
				commands: commands, fetch: c.fetch,
				run: apiRun{api: newFakeAPI(t), dir: t.TempDir()}, spec: spec, runID: "r1", walled: true, fullSuite: true, said: func(string) {},
			})
			if r == nil || len(spec.After) < 5 {
				t.Fatalf("suite %v, After %q", r, spec.After)
			}
			dir := t.TempDir()
			sh := exec.Command("/bin/sh", "-c", spec.After[4])
			sh.Dir = dir
			code := 0
			var exited *exec.ExitError
			if err := sh.Run(); errors.As(err, &exited) {
				code = exited.ExitCode()
			} else if err != nil {
				t.Fatal(err)
			}
			if code != c.exit {
				t.Errorf("exit %d, want %d", code, c.exit)
			}
			got, _ := os.ReadFile(filepath.Join(dir, "order"))
			if string(got) != c.order {
				t.Errorf("order %q, want %q", got, c.order)
			}
		})
	}
}
