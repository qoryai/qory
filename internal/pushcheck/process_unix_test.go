//go:build unix

package pushcheck_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/qoryai/forager/session"

	"github.com/qoryai/qory/internal/compose"
	"github.com/qoryai/qory/internal/pushcheck"
)

// runsTheProgram makes e run the program of the container on this computer, with the paths
// inside the container replaced by those of its mounts.
func (e *engine) runsTheProgram(t *testing.T) {
	e.start = func(ctx context.Context, stdout, stderr io.Writer) error {
		argv := e.created(t)
		var paths, env []string
		at := map[string]string{}
		image := 0
		for i, a := range argv[:len(argv)-1] {
			switch next := argv[i+1]; a {
			case "--mount":
				parts := strings.Split(next, ",")
				paths = append(paths, strings.TrimPrefix(parts[2], "dst="), strings.TrimPrefix(parts[1], "src="))
			case "--env":
				env = append(env, next)
			case "--entrypoint":
				image = i + 2
				at[a] = next
			case "--workdir":
				at[a] = next
			}
		}
		here := strings.NewReplacer(paths...)
		for i := 1; i < len(paths); i += 2 {
			// inputs.json names the clone.
			if data, err := os.ReadFile(paths[i]); err == nil {
				if err := os.WriteFile(paths[i], []byte(here.Replace(string(data))), 0o644); err != nil {
					return err
				}
			}
		}
		var args []string
		for _, a := range argv[image+1:] {
			args = append(args, here.Replace(a))
		}
		cmd := exec.CommandContext(ctx, at["--entrypoint"], args...)
		cmd.Dir, cmd.Env = here.Replace(at["--workdir"]), append(env, "PATH="+os.Getenv("PATH"))
		cmd.Stdout, cmd.Stderr = stdout, stderr
		cmd.WaitDelay = time.Second
		err := cmd.Run()
		e.state = fmt.Sprintf(`{"Status":"exited","ExitCode":%d,"Error":""}`, cmd.ProcessState.ExitCode())
		return err
	}
}

// TestAProcessAnswersAsAContainerDoes has programs with each end, once in a container and once
// as a process: the refusals are the same. QORY_TEST_DOCKER=1 has a real container.
func TestAProcessAnswersAsAContainerDoes(t *testing.T) {
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	real := os.Getenv("QORY_TEST_DOCKER") == "1" && exec.Command("docker", "image", "inspect", realImage).Run() == nil
	if real {
		defer pushcheck.SetEngineWait(time.Minute)()
	}
	program := filepath.Join(home, "check")
	const inputs = `{"qory":{"start_commits":[{"path":"/work","commit":"c"}]}}`
	for _, c := range []struct{ name, script, message string }{
		{"reads what it gets", `set -e
			test "$1 $2 $4" = "push --inputs --clone"
			grep -q "\"$5\"" "$3"
			grep -q cloned "$5/file"
			grep -q version index.json
			grep -q Spec "$6"
			test "$QORY_SESSION_WORKFLOW" = plan`, ""},
		{"finds", `echo "$(basename "$6"): a finding"; echo; echo another; echo a summary >&2; exit 1`, "Fix each finding"},
		{"finds on stderr", `echo a cause >&2; exit 3`, "Fix each finding"},
		{"finds nothing", `exit 2`, "Fix each finding"},
		{"has no linter", `echo "check: nosuchlinter: not found" >&2; exit 127`, "Fix each finding"},
		{"takes too long", `sleep 30`, "Make the check for spec finish within 30 s"},
	} {
		t.Run(c.name, func(t *testing.T) {
			if err := os.WriteFile(program, []byte("#!/bin/sh\n"+c.script+"\n"), 0o755); err != nil {
				t.Fatal(err)
			}
			answer := func(env []string) *session.RunAPIRefusal {
				t.Helper()
				e := &engine{}
				e.runsTheProgram(t)
				checker := &pushcheck.Checker{
					Home: home, Checks: []compose.PushCheck{{Type: "spec", Command: []string{program, "push"}}},
					Image: realImage, User: fmt.Sprintf("%d:%d", os.Getuid(), os.Getgid()), Env: env,
					Fetch: func(_ context.Context, dir string, _ []string) error {
						return os.WriteFile(filepath.Join(dir, "index.json"), []byte(`{"version":1}`), 0o644)
					},
					Clone: func(_ context.Context, _, at string) (string, error) {
						return "/work", errors.Join(os.Mkdir(at, 0o755), os.WriteFile(filepath.Join(at, "file"), []byte("cloned"), 0o644))
					},
					Inputs: "/inputs/inputs.json", InputsData: []byte(inputs), Limit: 2 * time.Second, Workflow: "plan",
				}
				if !real {
					checker.Engine.Run = e.run
				}
				r, err := checker.RunAPICheck(t.Context(), session.RunAPIRequest{Path: "/artifacts", Body: pushBody(t, "spec", [2]string{"spec.md", "# Spec\n"})})
				if err != nil {
					t.Fatal(err)
				}
				return r
			}
			container, process := answer(nil), answer([]string{"PATH=" + os.Getenv("PATH")})
			if !reflect.DeepEqual(container, process) {
				t.Errorf("a container answers %+v\nand a process %+v", container, process)
			}
			if c.message == "" && process != nil || c.message != "" && (process == nil || !strings.HasPrefix(process.Message, c.message)) {
				t.Errorf("got %+v, want %q", process, c.message)
			}
		})
	}
}

// TestAScopeCheckAnswersAsAContainerDoes is a scope check with each end, once in a container and
// once as a process, which gets the paths of this computer and starts outside the clone.
func TestAScopeCheckAnswersAsAContainerDoes(t *testing.T) {
	home, clone, snapshot := t.TempDir(), t.TempDir(), t.TempDir()
	program := filepath.Join(home, "scope")
	for name, dir := range map[string]string{"cloned": clone, "plan": snapshot} {
		if err := os.WriteFile(filepath.Join(dir, name), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for script, want := range map[string]pushcheck.ScopeEnd{
		`if [ "$2" = --clone ]; then test ! -f cloned && cd "$3" && shift 3 && set -- scope "$@"; fi; test -f cloned && test "$1 $2 $4 $5 $6" = "scope --inputs --base start --artifacts" && grep -q qory "$3" && test -f "$7/plan"`: {},
		`echo Take a.txt out; exit 1`: {ExitCode: 1, Lines: []string{"Take a.txt out"}},
		`sleep 30`:                    {TimedOut: true},
	} {
		if err := os.WriteFile(program, []byte("#!/bin/sh\n"+script+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		for name, env := range map[string][]string{"container": nil, "process": {"PATH=" + os.Getenv("PATH")}} {
			e := &engine{}
			e.runsTheProgram(t)
			c := &pushcheck.Checker{Home: home, Image: "image", Env: env, Inputs: "/inputs/inputs.json", InputsData: []byte(`{"qory":{}}`), Limit: 2 * time.Second}
			c.Engine.Run = e.run
			got, err := c.Scope(t.Context(), []string{program, "scope"}, clone, snapshot, "start", "1:1")
			if err != nil || !reflect.DeepEqual(got, want) {
				t.Errorf("%s of %s: got %+v, %v, want %+v", name, script, got, err, want)
			}
		}
	}
}

// TestAProcessGetsItsVariablesAlone has a variable of qory that the check does not get.
func TestAProcessGetsItsVariablesAlone(t *testing.T) {
	t.Setenv("QORY_TEST_SECRET", "x")
	f := newFixture(t, "#!/bin/sh\ntest -z \"$QORY_TEST_SECRET\" && test \"$HOME\" = /home/me\nexit $?")
	f.c.Env = []string{"HOME=/home/me"}
	if r, err := f.post(t, "/artifacts", pushBody(t, "spec", [2]string{"spec.md", "x"})); r != nil || err != nil {
		t.Errorf("got %+v, %v", r, err)
	}
}

// TestAProcessThatCannotStart has a computer without Node, and a home without the program.
func TestAProcessThatCannotStart(t *testing.T) {
	f := newFixture(t, "#!/usr/bin/env node")
	f.c.Env = []string{"PATH=" + t.TempDir()}
	post := func() *session.RunAPIRefusal {
		t.Helper()
		r, err := f.post(t, "/artifacts", pushBody(t, "spec", [2]string{"spec.md", "x"}))
		if err != nil || r == nil || r.Status != 422 || r.Findings != nil {
			t.Fatalf("got %+v, %v", r, err)
		}
		return r
	}
	if r := post(); !strings.HasPrefix(r.Message, "Install Node.js on this computer, then push again.\n  The check for spec could not start: ") {
		t.Errorf("without Node the text is\n%s", r.Message)
	}
	if err := os.Remove(f.program); err != nil {
		t.Fatal(err)
	}
	if r := post(); !strings.HasPrefix(r.Message, "Install the program of the check, then run again.\n  The program is "+f.program+".\n") {
		t.Errorf("without the program the text is\n%s", r.Message)
	}
	if len(f.e.commands) != 0 {
		t.Errorf("the engine ran %v", f.e.verbs())
	}
}
