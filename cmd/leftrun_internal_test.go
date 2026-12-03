package cmd

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/qoryai/forager/wall"

	"github.com/qoryai/qory/internal/config"
	"github.com/qoryai/qory/internal/foragerdir"
)

// earlierRunID is the id of the run that was killed.
const earlierRunID = "0192f0c1-7d4e-7a2b-8c3d-4e5f6a7b8c9e"

// leftFile is the file of a home in a new folder with the id of the run that was killed,
// a program that stands in for docker and lists one container of that run, and the log
// of its commands.
func leftFile(t *testing.T) (l *leftRun, docker, log string) {
	t.Helper()
	dir := t.TempDir()
	log = filepath.Join(dir, "docker.log")
	docker = filepath.Join(dir, "docker")
	script := "#!/bin/sh\necho \"$*\" >> " + log + "\ncase \"$1\" in ps) echo c1 ;; esac\n"
	if err := os.WriteFile(docker, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	l = &leftRun{path: filepath.Join(dir, "home.run")}
	if err := os.WriteFile(l.path, []byte(earlierRunID+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return l, docker, log
}

// wantLeft fails the test unless the file of l is there when kept, or gone when not, and
// the docker of log ran a removal when reaped, or no command when not.
func wantLeft(t *testing.T, l *leftRun, log string, kept, reaped bool) {
	t.Helper()
	if _, err := os.Lstat(l.path); errors.Is(err, os.ErrNotExist) == kept {
		t.Errorf("the file: %v, want it kept %v", err, kept)
	}
	data, _ := os.ReadFile(log)
	if got := strings.Contains(string(data), "rm --force --volumes c1\n"); got != reaped || !reaped && len(data) > 0 {
		t.Errorf("docker ran %q, want a removal %v", data, reaped)
	}
}

// TestARunWalledByItsFlagsReapsWithItsWall is the reap of a run whose wall comes from its
// flags, on a machine whose forager.yaml has no wall section: the run's wall removes what
// the earlier run left, and the file goes. A run with no wall on such a machine reaps
// nothing and keeps the file for a later run with a wall, also when it ends.
func TestARunWalledByItsFlagsReapsWithItsWall(t *testing.T) {
	t.Run("the run has a wall", func(t *testing.T) {
		l, docker, log := leftFile(t)
		var lines []string
		l.reap(context.Background(), leftReaper(&wall.Docker{Command: docker}, &config.Forager{}), "", func(s string) { lines = append(lines, s) })
		wantLeft(t, l, log, false, true)
		if want := "removed 1 containers and networks that the earlier run " + earlierRunID + " left"; len(lines) != 1 || lines[0] != want {
			t.Errorf("the lines %q, want %q", lines, want)
		}
	})
	t.Run("the wall section alone", func(t *testing.T) {
		l, docker, log := leftFile(t)
		l.reap(context.Background(), leftReaper(nil, &config.Forager{Wall: &config.ForagerWall{Command: docker}}), "", func(string) {})
		wantLeft(t, l, log, false, true)
	})
	t.Run("no wall", func(t *testing.T) {
		l, _, log := leftFile(t)
		l.reap(context.Background(), leftReaper(nil, nil), "", func(s string) { t.Errorf("the line %q", s) })
		l.note("", false)
		l.forget()
		wantLeft(t, l, log, true, false)
	})
}

// TestTheReapSkipsARunThatIsRunning is the reap of an id whose run holds its run lock in
// the directory of forager.yaml: nothing is removed and the file stays. Once that run has
// ended, the reap removes what the earlier run left, and the file.
func TestTheReapSkipsARunThatIsRunning(t *testing.T) {
	l, docker, log := leftFile(t)
	dir := foragerdir.Dir(t.TempDir())
	running, err := dir.LockRun(earlierRunID, true)
	if err != nil {
		t.Fatal(err)
	}
	reaper := leftReaper(&wall.Docker{Command: docker}, nil)
	l.reap(context.Background(), reaper, dir, func(s string) { t.Errorf("the line %q", s) })
	wantLeft(t, l, log, true, false)
	running.Release()
	l.reap(context.Background(), reaper, dir, func(string) {})
	wantLeft(t, l, log, false, true)
}
