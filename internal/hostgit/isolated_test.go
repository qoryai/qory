package hostgit_test

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/qoryai/qory/internal/hostgit"
)

// TestIsolatedReadsNoConfigurationOutsideTheRepository is a person with a global
// configuration that sets an identity and an attribute file that marks every file
// binary, with a GIT_ATTR_SOURCE, and with GIT_GLOB_PATHSPECS: Isolated's git reads none
// of them, and reads the repository's .gitattributes and configuration.
func TestIsolatedReadsNoConfigurationOutsideTheRepository(t *testing.T) {
	home := hermetic(t)
	dir := newRepo(t)
	attributes := filepath.Join(home, "attributes")
	if err := os.WriteFile(attributes, []byte("* binary\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	global := "[user]\n\tname = Global\n[core]\n\tattributesFile = " + attributes + "\n"
	if err := os.WriteFile(os.Getenv("GIT_CONFIG_GLOBAL"), []byte(global), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".gitattributes"), []byte("*.md diff=markdown\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_ATTR_SOURCE", "HEAD")
	t.Setenv("GIT_CONFIG_NOSYSTEM", "0")
	// With it, git stops on --literal-pathspecs.
	t.Setenv("GIT_GLOB_PATHSPECS", "1")
	run := func(args ...string) string {
		t.Helper()
		c, err := hostgit.Isolated(context.Background(), dir, args...)
		if err != nil {
			t.Fatal(err)
		}
		// git config exits 1 for a key that it finds in no file it reads.
		out, err := c.Output()
		var ee *exec.ExitError
		if err != nil && !(errors.As(err, &ee) && ee.ExitCode() == 1) {
			t.Fatalf("git %v: %v", args, err)
		}
		return strings.TrimSpace(string(out))
	}
	if got := run("config", "user.name"); got != "Tester" {
		t.Errorf("user.name is %q, want the repository's Tester", got)
	}
	if got := run("config", "--global", "user.name"); got != "" {
		t.Errorf("the global configuration was read: user.name %q", got)
	}
	if got := run("check-attr", "binary", "diff", "--", "README.md"); got != "README.md: binary: unspecified\nREADME.md: diff: markdown" {
		t.Errorf("attributes:\n%s", got)
	}
	if got := run("--literal-pathspecs", "ls-files", "--", "README.md"); got != "README.md" {
		t.Errorf("ls-files with literal pathspecs listed %q", got)
	}
}

// TestIsolatedEnvPutsTheGitFirst: the environment for a script has the folder of the git
// that Isolated runs first on its PATH, the variables of Isolated, and no protocol.
func TestIsolatedEnvPutsTheGitFirst(t *testing.T) {
	hermetic(t)
	t.Setenv("GIT_CONFIG_GLOBAL", "/tmp/example-gitconfig")
	env, err := hostgit.IsolatedEnv(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	c, err := hostgit.Isolated(context.Background(), t.TempDir(), "version")
	if err != nil {
		t.Fatal(err)
	}
	var path string
	for _, kv := range env {
		if value, ok := strings.CutPrefix(kv, "PATH="); ok {
			path = value
		}
	}
	if first, _, _ := strings.Cut(path, string(filepath.ListSeparator)); first != filepath.Dir(c.Path) {
		t.Errorf("the PATH starts with %s, want %s", first, filepath.Dir(c.Path))
	}
	for _, want := range []string{"GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_ATTR_NOSYSTEM=1",
		"GIT_TERMINAL_PROMPT=0", hostgit.NoLazyFetch} {
		if !slices.Contains(env, want) {
			t.Errorf("%s is missing", want)
		}
	}
	if slices.Contains(env, "GIT_CONFIG_GLOBAL=/tmp/example-gitconfig") {
		t.Error("the person's global configuration file is kept")
	}
	if !slices.ContainsFunc(env, hostgit.NoProtocol) {
		t.Error("the environment allows a protocol")
	}
	for _, flag := range []string{"core.attributesFile=/dev/null", "core.excludesFile=/dev/null"} {
		if !slices.Contains(c.Args, flag) {
			t.Errorf("args %q have no %s", c.Args, flag)
		}
	}
}

// TestIsolatedTakesNoDiffSetting is a person with GIT_EXTERNAL_DIFF, a program that
// prints "external", or with GIT_DIFF_OPTS=--unified=0: Isolated's git diff of a changed
// middle line prints the patch of git with the lines around the change.
func TestIsolatedTakesNoDiffSetting(t *testing.T) {
	for name, value := range map[string]func(dir string) string{
		"GIT_EXTERNAL_DIFF": func(dir string) string {
			program := filepath.Join(dir, "external.sh")
			if err := os.WriteFile(program, []byte("#!/bin/sh\necho external\n"), 0o755); err != nil {
				t.Fatal(err)
			}
			return program
		},
		"GIT_DIFF_OPTS": func(string) string { return "--unified=0" },
	} {
		t.Run(name, func(t *testing.T) {
			hermetic(t)
			dir := newRepo(t)
			readme := filepath.Join(dir, "README.md")
			if err := os.WriteFile(readme, []byte("one\ntwo\nthree\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			git(t, dir, "commit", "-q", "-am", "three lines")
			if err := os.WriteFile(readme, []byte("one\nTWO\nthree\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			t.Setenv(name, value(t.TempDir()))
			c, err := hostgit.Isolated(context.Background(), dir, "diff")
			if err != nil {
				t.Fatal(err)
			}
			out, err := c.Output()
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(string(out), "\n one\n-two\n+TWO\n three\n") {
				t.Errorf("the diff is not git's patch with the lines around the change:\n%s", out)
			}
		})
	}
}
