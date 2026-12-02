package cmd_test

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/qoryai/forager/session"

	"github.com/qoryai/qory/cmd"
	"github.com/qoryai/qory/internal/checkout"
)

// leftFixture is [committedFixture] with a wall whose docker lists two containers and one
// network for the run [otherRunID], or fails to list them when listing is false, and passes
// every other command to the fake docker. It returns the home that --home of the returned
// arguments sets, the file beside it that contains the id of the run that holds the home,
// and the log of the commands.
func leftFixture(t *testing.T, listing bool) (args []string, home, file, log string) {
	t.Helper()
	root, _ := committedFixture(t)
	docker, _ := fakeDocker(t)
	dir := t.TempDir()
	log = filepath.Join(dir, "left.log")
	answer := `"ps --all --quiet --filter label="*) echo c1 c2; exit 0 ;;
"network ls --quiet --filter label="*) echo n1; exit 0 ;;`
	if !listing {
		answer = `"ps --all --quiet --filter label="*|"network ls --quiet --filter label="*) echo "no engine" >&2; exit 1 ;;`
	}
	script := filepath.Join(dir, "docker")
	writeFile(t, script, `#!/bin/sh
echo "$*" >> `+log+`
case "$*" in
*`+otherRunID+`*)
	case "$*" in
	`+answer+`
	"rm --force --volumes "*|"network rm "*) exit 0 ;;
	esac ;;
esac
exec `+docker+` "$@"
`)
	if err := os.Chmod(script, 0o755); err != nil {
		t.Fatal(err)
	}
	walledBy(t, script)
	given := filepath.Join(tempDir(t), "homes")
	home = filepath.Join(given, checkout.Key(root))
	if err := os.MkdirAll(given, 0o755); err != nil {
		t.Fatal(err)
	}
	return []string{"run", "claude", "--home", given, "--", "-p", "hi"}, home, home + ".run", log
}

// logged is the text of the log of [leftFixture], empty when no command ran.
func logged(t *testing.T, log string) string {
	t.Helper()
	data, err := os.ReadFile(log)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	return string(data)
}

// leftLine is the line of a run that removed n containers and networks of [otherRunID].
const leftLine = "qory run: removed 3 containers and networks that the earlier run " + otherRunID + " left\n"

// TestARunReapsWhatAKilledRunOfItsHomeLeft is a walled run of a home beside which a run
// that was killed left its id: before the agent starts, the run removes the containers and
// the network with that run's label and says so in one line. While the agent runs, the
// file contains this run's id, and after the run no file is left.
func TestARunReapsWhatAKilledRunOfItsHomeLeft(t *testing.T) {
	args, _, file, log := leftFixture(t, true)
	writeFile(t, file, otherRunID+"\n")
	var before, during string
	agentInCopy(t, func(session.SessionSpec) {
		before = logged(t, log)
		data, _ := os.ReadFile(file)
		during = strings.TrimSpace(string(data))
	})
	out, err := run(t, args...)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	for _, want := range []string{
		"ps --all --quiet --filter label=dev.qory.run=" + otherRunID + "\n",
		"rm --force --volumes c1\n", "rm --force --volumes c2\n",
		"network ls --quiet --filter label=dev.qory.run=" + otherRunID + "\n",
		"network rm n1\n",
	} {
		if !strings.Contains(before, want) {
			t.Errorf("before the agent started, docker did not run %q:\n%s", want, before)
		}
	}
	if strings.Count(out, leftLine) != 1 {
		t.Errorf("the run printed no line %q once:\n%s", leftLine, out)
	}
	if session.CheckRunID(during) != nil || during == otherRunID {
		t.Errorf("during the run the file contains %q, want this run's id", during)
	}
	if _, err := os.Lstat(file); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the file after the run ended: %v, want none", err)
	}
}

// TestARunLeavesNoRunFileWhenItEnds is a run of a home with no file of an earlier run: it
// lists no container of another run and prints no line about one. A walled run has its id
// in the file while the agent runs, and an unwalled run writes no file; neither leaves a
// file when it ends.
func TestARunLeavesNoRunFileWhenItEnds(t *testing.T) {
	t.Run("a walled run", func(t *testing.T) {
		args, _, file, log := leftFixture(t, true)
		var during string
		agentInCopy(t, func(session.SessionSpec) {
			data, _ := os.ReadFile(file)
			during = strings.TrimSpace(string(data))
		})
		out, err := run(t, args...)
		if err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		if session.CheckRunID(during) != nil {
			t.Errorf("during the run the file contains %q, want the run's id", during)
		}
		if _, err := os.Lstat(file); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("the file after the run ended: %v, want none", err)
		}
		if lines := logged(t, log); strings.Contains(lines, "ps --all") || strings.Contains(out, "the earlier run") {
			t.Errorf("the run reaped with no earlier run:\n%s\n%s", lines, out)
		}
	})
	t.Run("an unwalled run", func(t *testing.T) {
		root, _ := committedFixture(t)
		file := filepath.Join(root, ".qory", "harness.run")
		var during error
		agentInCopy(t, func(session.SessionSpec) { _, during = os.Lstat(file) })
		if out, err := run(t, "run", "claude", "--wall", "none", "--", "-p", "hi"); err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		if _, err := os.Lstat(file); !errors.Is(during, os.ErrNotExist) || !errors.Is(err, os.ErrNotExist) {
			t.Errorf("the file of an unwalled run: %v during the run, %v after, want none", during, err)
		}
	})
}

// TestAnUnreadableRunFileDoesNotStopTheRun is a walled run of a home whose file of an
// earlier run is not a run id alone, is a folder, or is a link: the run reaps nothing,
// replaces the file with its id, runs the agent and leaves no file. What a link leads to
// stays as it was.
func TestAnUnreadableRunFileDoesNotStopTheRun(t *testing.T) {
	elsewhere := filepath.Join(t.TempDir(), "id")
	for name, put := range map[string]func(t *testing.T, file string){
		"other text": func(t *testing.T, file string) { writeFile(t, file, "run "+otherRunID+"\npid 4242\n") },
		"a folder": func(t *testing.T, file string) {
			if err := os.Mkdir(file, 0o755); err != nil {
				t.Fatal(err)
			}
		},
		"a link": func(t *testing.T, file string) {
			writeFile(t, elsewhere, otherRunID+"\n")
			if err := os.Symlink(elsewhere, file); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			args, _, file, log := leftFixture(t, true)
			put(t, file)
			var during string
			agentInCopy(t, func(session.SessionSpec) {
				data, _ := os.ReadFile(file)
				during = strings.TrimSpace(string(data))
			})
			out, err := run(t, args...)
			if err != nil {
				t.Fatalf("%v\n%s", err, out)
			}
			if lines := logged(t, log); strings.Contains(lines, otherRunID) || strings.Contains(out, "the earlier run") {
				t.Errorf("the run reaped from a file that is no run id:\n%s\n%s", lines, out)
			}
			if session.CheckRunID(during) != nil || during == otherRunID {
				t.Errorf("during the run the file contains %q, want this run's id", during)
			}
			if _, err := os.Lstat(file); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("the file after the run ended: %v, want none", err)
			}
			if name == "a link" {
				if data, err := os.ReadFile(elsewhere); err != nil || string(data) != otherRunID+"\n" {
					t.Errorf("what the link leads to: %q, %v, want it unchanged", data, err)
				}
			}
		})
	}
}

// TestAFailedReapDoesNotStopTheRun is a walled run of a home with the id of a run that was
// killed, on an engine that cannot list that run's containers: the run prints the fix
// with that run's label and the failure, removes the file, and runs the agent.
func TestAFailedReapDoesNotStopTheRun(t *testing.T) {
	args, _, file, _ := leftFixture(t, false)
	writeFile(t, file, otherRunID+"\n")
	ran := false
	agentInCopy(t, func(session.SessionSpec) { ran = true })
	out, err := run(t, args...)
	if err != nil || !ran {
		t.Fatalf("%v, the agent ran %v\n%s", err, ran, out)
	}
	fix := "qory run: remove the containers and networks with the label dev.qory.run=" + otherRunID + ": the removal of what that earlier run left failed: "
	if !strings.Contains(out, fix) || strings.Contains(out, "containers and networks that the earlier run") {
		t.Errorf("the run printed no line %q, or a line of a removal:\n%s", fix, out)
	}
	if _, err := os.Lstat(file); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the file after the run ended: %v, want none", err)
	}
}

// TestARunFromARunCodeWritesItsIDOnceItIsKnown is a walled run from a run code with --home:
// its id is known once the code is redeemed, and the file beside the lock contains it
// while the agent's session runs. No file is left when the run ends.
func TestARunFromARunCodeWritesItsIDOnceItIsKnown(t *testing.T) {
	home := filepath.Join(tempDir(t), "homes")
	files := func() []string {
		found, _ := filepath.Glob(filepath.Join(home, "*.run"))
		return found
	}
	var during string
	r := codeHarness{
		before: func() []string { walledByDocker(t); return []string{"--home", home} },
		joined: func(session.SessionSpec) {
			for _, f := range files() {
				data, _ := os.ReadFile(f)
				during += string(data)
			}
		},
	}.run(t)
	if !errors.Is(r.err, cmd.ErrJoinedNowhere) {
		t.Fatalf("%v (exit %d)\n%s", r.err, cmd.ExitCode(r.err), r.out)
	}
	if during != keyRunID+"\n" {
		t.Errorf("during the session the file contains %q, want the id %s of the run key", during, keyRunID)
	}
	if left := files(); len(left) != 0 {
		t.Errorf("the run left %v when it ended", left)
	}
}

// TestAnUnwalledRunReapsWhatAKilledWalledRunLeft is a run with --wall none of a home beside
// which a walled run that was killed left its id, on a machine whose forager.yaml has a
// wall: the run removes that run's containers and network with the wall's command, says
// so, and leaves no file.
func TestAnUnwalledRunReapsWhatAKilledWalledRunLeft(t *testing.T) {
	args, _, file, log := leftFixture(t, true)
	writeFile(t, file, otherRunID+"\n")
	ran := false
	agentInCopy(t, func(session.SessionSpec) { ran = true })
	out, err := run(t, append([]string{"run", "claude", "--wall", "none"}, args[2:]...)...)
	if err != nil || !ran {
		t.Fatalf("%v, the agent ran %v\n%s", err, ran, out)
	}
	lines := logged(t, log)
	for _, want := range []string{"ps --all --quiet --filter label=dev.qory.run=" + otherRunID + "\n", "network rm n1\n"} {
		if !strings.Contains(lines, want) {
			t.Errorf("docker did not run %q:\n%s", want, lines)
		}
	}
	if strings.Count(out, leftLine) != 1 {
		t.Errorf("the run printed no line %q once:\n%s", leftLine, out)
	}
	if _, err := os.Lstat(file); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the file after the run ended: %v, want none", err)
	}
}

// TestARunThatStopsWithAnErrorLeavesNoRunFile is a walled run whose session fails after
// the run wrote its id beside the lock: the run exits with the error and leaves no file.
func TestARunThatStopsWithAnErrorLeavesNoRunFile(t *testing.T) {
	args, _, file, _ := leftFixture(t, true)
	var during error
	t.Cleanup(cmd.SetJoinResult(func(session.SessionSpec) (*session.Result, error) {
		_, during = os.Lstat(file)
		return nil, errors.New("the session failed")
	}))
	out, err := run(t, args...)
	if err == nil || during != nil {
		t.Fatalf("the run: %v, the file during the session: %v, want an error and a file\n%s", err, during, out)
	}
	if _, err := os.Lstat(file); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the file after the run stopped: %v, want none", err)
	}
}
