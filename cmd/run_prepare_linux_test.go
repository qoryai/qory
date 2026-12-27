//go:build linux

package cmd_test

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/qoryai/forager/session/runtimes"

	"github.com/qoryai/qory/internal/preparation"
)

// agentHomeFree skips the test unless qory run agent-env can make the agent's home at
// [preparation.AgentHome] on this machine: nothing is there yet, no folder above it is
// a symbolic link, and Claude Code's managed settings are not at /etc/claude-code. It
// sets CLAUDE_CONFIG_DIR to the agent's home, as a walled run of Claude Code
// has it, and removes the home once the test is over.
func agentHomeFree(t *testing.T) {
	t.Helper()
	if _, err := os.Lstat(preparation.AgentHome); !errors.Is(err, os.ErrNotExist) {
		t.Skipf("%s is in use: %v", preparation.AgentHome, err)
	}
	if _, err := os.Lstat("/etc/claude-code"); !errors.Is(err, os.ErrNotExist) {
		t.Skipf("/etc/claude-code is in use: %v", err)
	}
	for dir := filepath.Dir(preparation.AgentHome); ; dir = filepath.Dir(dir) {
		fi, err := os.Lstat(dir)
		if err != nil || fi.Mode()&os.ModeSymlink != 0 {
			t.Skipf("%s cannot hold the agent's home: %v", dir, err)
		}
		if dir == filepath.Dir(dir) {
			break
		}
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(preparation.AgentHome); err != nil {
			t.Error(err)
		}
	})
	t.Setenv("CLAUDE_CONFIG_DIR", preparation.AgentHome)
}

// TestRunPrepareLeavesTheAgentHome is a dispatched walled run of Claude Code whose
// repository qory run fetched on the host: qory run prepare runs postCreateCommand and
// postStartCommand and makes no agent's home, which qory run agent-env makes later.
func TestRunPrepareLeavesTheAgentHome(t *testing.T) {
	dir, _ := prepareRemote(t, map[string]string{
		".devcontainer.json": `{"postCreateCommand": "echo create", "postStartCommand": "echo start"}`,
	})
	fetchedOnHost(t, dir)
	agentHomeFree(t)
	out, err := run(t, "run", "prepare")
	if err != nil {
		t.Fatalf("qory run prepare: %v\n%s", err, out)
	}
	want := "create\nstart\n" +
		"qory run prepare: ran postCreateCommand and postStartCommand in Xs\n" + setupLogLine
	if got := shownPrepare(out); got != want {
		t.Errorf("printed %q, want %q", got, want)
	}
	if _, err := os.Lstat(preparation.AgentHome); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the agent's home was made: %v", err)
	}
}

// agentEnv runs qory run agent-env as a separate process with CLAUDE_CONFIG_DIR at the
// agent's home and a launch that lists the home, and returns its stdout, its stderr and
// its error. The process starts in a new folder that it can write, so the verb makes no
// folder of a read run's artifact files, [preparation.TempStore], also when the checkout
// is mounted read-only.
func agentEnv(t *testing.T) (string, string, error) {
	t.Helper()
	return agentEnvLinking(t, nil)
}

// agentEnvLinking is [agentEnv] with the words link between the kept names' file and --,
// and the variables env added to its environment.
func agentEnvLinking(t *testing.T, link []string, env ...string) (string, string, error) {
	t.Helper()
	file := filepath.Join(t.TempDir(), "kept")
	if err := os.WriteFile(file, preparation.Kept{Always: []string{"CLAUDE_CONFIG_DIR"}, Runtime: preparation.Runtime{Name: "claude"}}.File(), 0o644); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	args := slices.Concat([]string{"-test.run=^$", "--", file}, link, []string{"--", "ls", "-A", preparation.AgentHome})
	c := exec.Command(os.Args[0], args...)
	c.Stdout, c.Stderr, c.Dir = &stdout, &stderr, t.TempDir()
	c.Env = append([]string{"QORY_TEST_AGENT_ENV=1", "PATH=" + os.Getenv("PATH"), "CLAUDE_CONFIG_DIR=" + preparation.AgentHome}, env...)
	err := c.Run()
	return stdout.String(), stderr.String(), err
}

// TestAgentEnvMakesTheAgentHomeFirst is the agent of a walled run of Claude
// Code started through qory run agent-env, after the setup commands: the verb makes the
// agent's home, an empty folder of mode 0700, before the launch starts and finds it.
func TestAgentEnvMakesTheAgentHomeFirst(t *testing.T) {
	agentHomeFree(t)
	stdout, stderr, err := agentEnv(t)
	if err != nil || stdout != "" || stderr != "" {
		t.Fatalf("%v, printed %q and %q", err, stdout, stderr)
	}
	fi, err := os.Lstat(preparation.AgentHome)
	if err != nil {
		t.Fatalf("the agent's home was not made: %v", err)
	}
	if !fi.IsDir() || fi.Mode().Perm() != 0o700 {
		t.Errorf("the agent's home is %s, want a folder of mode 0700", fi.Mode())
	}
}

// TestAgentEnvLinksTheTranscriptsAfterTheHome is qory run agent-env with a folder and a
// place to link, at a mount: the verb first makes the agent's home fresh and then links
// the folder of the home to the place below HOME, so the check of the home passes and the
// launch lists the link. /proc, a mount on Linux, stands in for the place where Forager
// binds the run's transcript folder, with HOME set to /.
func TestAgentEnvLinksTheTranscriptsAfterTheHome(t *testing.T) {
	info, err := os.ReadFile("/proc/self/mountinfo")
	if err != nil || !preparation.Mounted(info, "/proc") {
		t.Skipf("no mount at /proc: %v", err)
	}
	agentHomeFree(t)
	stdout, stderr, err := agentEnvLinking(t, []string{"projects", "proc"}, "HOME=/")
	if err != nil || stdout != "projects\n" || stderr != "" {
		t.Fatalf("%v, printed %q and %q", err, stdout, stderr)
	}
	if target, err := os.Readlink(filepath.Join(preparation.AgentHome, "projects")); err != nil || target != "/proc" {
		t.Errorf("the link leads to %q (%v), want /proc", target, err)
	}
	if fi, err := os.Lstat(preparation.AgentHome); err != nil || !fi.IsDir() || fi.Mode().Perm() != 0o700 {
		t.Errorf("the agent's home is %v (%v), want a folder of mode 0700", fi, err)
	}
}

// TestAgentEnvOpensTheSavedResultsOfTheSession is a walled session of Claude Code whose
// transcripts are linked to the mount below HOME, with settings as a read run has them:
// the launch opens one folder of the agent's home, the one where Claude Code saves this
// session's long tool results, and the folder is there when the program starts. Through
// the link, Claude Code 2.1.358 refuses the agent a Read of those files, and it leaves out
// an added folder that does not exist at its start. /dev/shm, a mount that a test can
// write, stands in for the place where Forager binds the run's transcript folder.
func TestAgentEnvOpensTheSavedResultsOfTheSession(t *testing.T) {
	const conversation = "11111111-2222-4333-8444-555555555555"
	info, err := os.ReadFile("/proc/self/mountinfo")
	if err != nil || !preparation.Mounted(info, "/dev/shm") {
		t.Skipf("no mount at /dev/shm: %v", err)
	}
	for name, resume := range map[string][]string{
		"a new conversation":       nil,
		"a continued conversation": {"--resume", conversation},
	} {
		t.Run(name, func(t *testing.T) {
			agentHomeFree(t)
			work := t.TempDir()
			slug := regexp.MustCompile("[^A-Za-z0-9]").ReplaceAllString(work, "-")
			t.Cleanup(func() { _ = os.RemoveAll(filepath.Join("/dev/shm", slug)) })
			file := filepath.Join(t.TempDir(), "kept")
			if err := os.WriteFile(file, preparation.Kept{Always: []string{"CLAUDE_CONFIG_DIR"}, Runtime: preparation.Runtime{Name: "claude"}}.File(), 0o644); err != nil {
				t.Fatal(err)
			}
			settings := `{"permissions":{"defaultMode":"dontAsk","blockReadsOutsideWorkingDirectories":true,"additionalDirectories":["/tmp/qory-artifacts"]}}`
			program := filepath.Join(t.TempDir(), "agent")
			if err := os.WriteFile(program, []byte("#!/bin/sh\nprintf '%s\\n' \"$@\"\n"), 0o755); err != nil {
				t.Fatal(err)
			}
			args := slices.Concat([]string{"-test.run=^$", "--", file, "projects", "dev/shm", "--", program, "--settings", settings, "-p", "go"}, resume)
			c := exec.Command(os.Args[0], args...)
			c.Dir = work
			c.Env = []string{"QORY_TEST_AGENT_ENV=1", "PATH=" + os.Getenv("PATH"), "HOME=/", "CLAUDE_CONFIG_DIR=" + preparation.AgentHome}
			out, err := c.CombinedOutput()
			if err != nil {
				t.Fatalf("%v\n%s", err, out)
			}
			launch := strings.Split(strings.TrimSuffix(string(out), "\n"), "\n")
			var opened []string
			id := conversation
			for _, a := range launch {
				if folder, ok := strings.CutPrefix(a, "--add-dir="); ok {
					opened = append(opened, folder)
				}
				if given, ok := strings.CutPrefix(a, "--session-id="); ok && resume == nil {
					id = given
				} else if ok {
					t.Errorf("the launch %q sets a session id beside --resume, which Claude Code refuses", launch)
				}
			}
			if len(opened) != 1 {
				t.Fatalf("the launch %q opens the folders %q, want the one of the session's saved results", launch, opened)
			}
			if resume == nil && id == conversation {
				t.Fatalf("the launch %q sets no session id", launch)
			}
			if want := filepath.Join(preparation.AgentHome, "projects", slug, id, "tool-results"); opened[0] != want {
				t.Errorf("the launch opens %s, want %s", opened[0], want)
			}
			if fi, err := os.Stat(opened[0]); err != nil || !fi.IsDir() || fi.Mode().Perm() != 0o700 {
				t.Errorf("the folder of the saved results at the start is %v (%v), want a folder of mode 0700", fi, err)
			}
			if given := slices.Concat([]string{"--settings", settings, "-p", "go"}, resume); len(launch) < len(given) || !slices.Equal(launch[len(launch)-len(given):], given) {
				t.Errorf("the launch %q changes the arguments it was given", launch)
			}
		})
	}
}

// TestAgentEnvRefusesAnAgentHomeTheSetupMade is a file or a folder at the agent's home
// before qory run agent-env starts, as a setup command or the image may leave one: the
// verb prints one line, exits non-zero, and the launch does not start.
func TestAgentEnvRefusesAnAgentHomeTheSetupMade(t *testing.T) {
	for name, make := range map[string]func() error{
		"a file":   func() error { return os.WriteFile(preparation.AgentHome, nil, 0o644) },
		"a folder": func() error { return os.Mkdir(preparation.AgentHome, 0o755) },
	} {
		t.Run(name, func(t *testing.T) {
			agentHomeFree(t)
			if err := make(); err != nil {
				t.Fatal(err)
			}
			stdout, stderr, err := agentEnv(t)
			want := "qory run agent-env: remove " + preparation.AgentHome + " from the image and from the setup commands\n  qory makes the agent's home only where nothing is, so the run does not start\n"
			if stderr != want || stdout != "" {
				t.Errorf("printed %q and %q, want %q", stdout, stderr, want)
			}
			if err == nil {
				t.Error("qory run agent-env exited 0")
			}
		})
	}
}

// TestAgentEnvApprovesTheStandIn is the agent of a walled run of Claude Code started
// through qory run agent-env, a person's run and a run given a run key alike, which
// start the verb with the same words: with Forager's stand-in as the API key, the verb
// writes .claude.json with the stand-in's approval, mode 0600, into the fresh home
// before the launch starts and finds it; with a real key or none, it writes nothing.
func TestAgentEnvApprovesTheStandIn(t *testing.T) {
	for name, c := range map[string]struct {
		env  []string
		want string
	}{
		"a run with the stand-in": {[]string{"ANTHROPIC_API_KEY=" + runtimes.Placeholder}, ".claude.json\n"},
		"a run with a real key":   {[]string{"ANTHROPIC_API_KEY=real-key-example"}, ""},
		"a run with no key":       {nil, ""},
	} {
		t.Run(name, func(t *testing.T) {
			agentHomeFree(t)
			stdout, stderr, err := agentEnvLinking(t, nil, c.env...)
			if err != nil || stdout != c.want || stderr != "" {
				t.Fatalf("%v, printed %q and %q, want %q", err, stdout, stderr, c.want)
			}
			if c.want == "" {
				return
			}
			path := filepath.Join(preparation.AgentHome, ".claude.json")
			data, err := os.ReadFile(path)
			key := strings.TrimSpace(runtimes.Placeholder)
			want := `{"customApiKeyResponses":{"approved":["` + key[len(key)-20:] + `"],"rejected":[]}}`
			if err != nil || string(data) != want {
				t.Errorf(".claude.json is %s (%v), want %s", data, err, want)
			}
			if fi, err := os.Lstat(path); err != nil || fi.Mode().Perm() != 0o600 {
				t.Errorf(".claude.json is %v (%v), want mode 0600", fi, err)
			}
		})
	}
}
