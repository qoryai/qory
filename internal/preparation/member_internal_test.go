//go:build unix

package preparation

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/qoryai/qory/internal/proxygit/proxygittest"
)

// memberClone is a server whose repository acme/web wants a sign-in over https, a git for the
// member, and dest, where nothing is.
func memberClone(t *testing.T) (dest string) {
	t.Helper()
	needGit(t)
	s := proxygittest.Start(t)
	for _, name := range []string{"HTTPS_PROXY", "https_proxy"} {
		t.Setenv(name, s.Proxy.URL)
	}
	t.Setenv("GIT_SSL_CAINFO", s.Proxy.CABundle)
	s.Repository(t, "acme/web", "main", map[string]string{"README.md": "web\n"})
	s.Require(proxygittest.Credential{Prefix: "acme", Username: "u", Password: "p"})
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(t.TempDir(), "gitconfig"))
	return filepath.Join(t.TempDir(), "repository")
}

// memberConfig sets key in the member's configuration.
func memberConfig(t *testing.T, key, value string) {
	t.Helper()
	run(t, t.TempDir(), "config", "--global", key, value)
}

// ssh is a program in place of ssh that writes name and its arguments to the file ran and fails.
func ssh(t *testing.T, name string) (program string, ran func() string) {
	t.Helper()
	dir := t.TempDir()
	program = filepath.Join(dir, "ssh")
	if err := os.WriteFile(program, []byte("#!/bin/sh\necho "+name+" $* >>"+dir+"/ran\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return program, func() string {
		b, _ := os.ReadFile(filepath.Join(dir, "ran"))
		return strings.TrimSpace(string(b))
	}
}

// TestCloneAsMemberTakesTheMembersSSH has each way in which a member names an ssh, and a
// repository around the folder that names another: git runs the member's.
func TestCloneAsMemberTakesTheMembersSSH(t *testing.T) {
	for _, way := range []string{"core.sshCommand", "GIT_SSH", "GIT_SSH_COMMAND"} {
		t.Run(way, func(t *testing.T) {
			dest := memberClone(t)
			other, otherRan := ssh(t, "other")
			run(t, filepath.Dir(filepath.Dir(dest)), "init", "--quiet")
			run(t, filepath.Dir(filepath.Dir(dest)), "config", "core.sshCommand", other)
			program, ran := ssh(t, "member")
			if way == "core.sshCommand" {
				memberConfig(t, way, program)
			} else {
				t.Setenv(way, program)
			}
			if err := CloneAsMember(t.Context(), proxygittest.Host, "acme/web", dest); err == nil || errors.Is(err, ErrCloneTime) {
				t.Errorf("got %v", err)
			}
			if got := ran(); !strings.HasPrefix(got, "member") || otherRan() != "" {
				t.Errorf("git ran %q and %q", got, otherRan())
			}
		})
	}
	t.Run("of a checkout alone", func(t *testing.T) {
		dest := memberClone(t)
		other, otherRan := ssh(t, "other")
		around := filepath.Dir(filepath.Dir(dest))
		run(t, around, "init", "--quiet")
		run(t, around, "config", "core.sshCommand", other)
		program, ran := ssh(t, "path")
		t.Setenv("PATH", filepath.Dir(program)+string(filepath.ListSeparator)+os.Getenv("PATH"))
		if err := CloneAsMember(t.Context(), proxygittest.Host, "acme/web", dest); err == nil {
			t.Error("the clone passes")
		}
		if !strings.Contains(ran(), "BatchMode=yes") || otherRan() != "" {
			t.Errorf("git ran %q and %q", ran(), otherRan())
		}
	})
}

// TestCloneAsMemberWaitsForNoSignIn has a sign-in over https that nobody answers: the clone
// goes on over ssh, into an empty place, and says when neither came in time.
func TestCloneAsMemberWaitsForNoSignIn(t *testing.T) {
	old := memberHTTPS
	memberHTTPS = 2 * time.Second
	t.Cleanup(func() { memberHTTPS = old })
	dest := memberClone(t)
	// What a git leaves that was stopped.
	memberConfig(t, "credential.helper", "!mkdir -p '"+dest+"' && touch '"+dest+"/part' && trap '' TERM && sleep 60 #")
	program, ran := ssh(t, "ssh")
	t.Setenv("GIT_SSH_COMMAND", program)
	start := time.Now()
	if err := CloneAsMember(t.Context(), proxygittest.Host, "acme/web", dest); !errors.Is(err, ErrCloneTime) {
		t.Errorf("got %v", err)
	}
	if d := time.Since(start); d > 30*time.Second {
		t.Errorf("the clone took %v", d)
	}
	// git starts no ssh for a folder that has files.
	if ran() == "" {
		t.Error("ssh did not run")
	}
}
