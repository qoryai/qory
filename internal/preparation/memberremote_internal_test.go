//go:build unix

package preparation

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/qoryai/qory/internal/checkout"
)

// aliasSSH is a program in place of ssh for which the host work is git.example.com, and old
// one that it cannot tell. Any other call of it runs the command of git in base, as
// the server at that host would.
func aliasSSH(t *testing.T, base string) string {
	t.Helper()
	program := filepath.Join(t.TempDir(), "ssh")
	write(t, program, `#!/bin/sh
for command; do :; done
case " $* " in *" -G -- "*)
  case "$command" in
  work) printf 'user git\nhostname Git.Example.com\nport 22\n' ;;
  443) printf 'hostname ssh.github.com\n' ;;
  inside) printf 'hostname 10.0.0.5\n' ;;
  old) echo "unknown option -- G" >&2; exit 255 ;;
  *) printf 'hostname %s\n' "$command" ;;
  esac
  exit
esac
echo "$*" >>'`+base+`/ssh'
cd '`+base+`' && exec sh -c "$command"
`)
	if err := os.Chmod(program, 0o755); err != nil {
		t.Fatal(err)
	}
	return program
}

// remotesOf are the remotes of a new checkout with those of addresses, a name and an address by
// turns.
func remotesOf(t *testing.T, addresses ...string) []MemberRemote {
	t.Helper()
	dir := t.TempDir()
	run(t, dir, "init", "--quiet")
	for i := 0; i < len(addresses); i += 2 {
		run(t, dir, "config", "remote."+addresses[i]+".url", addresses[i+1])
	}
	place, err := checkout.PlaceOf(dir)
	if err != nil {
		t.Fatal(err)
	}
	remotes, err := MemberRemotes(t.Context(), place)
	if err != nil {
		t.Fatal(err)
	}
	return remotes
}

// TestMemberRemotesReadsAddresses has the ways in which people write the address of a remote,
// with its host, what qory fetches from, and whether it is acme/app on git.example.com.
func TestMemberRemotesReadsAddresses(t *testing.T) {
	needGit(t)
	t.Setenv("GIT_SSH_COMMAND", "'"+aliasSSH(t, t.TempDir())+"'")
	for address, want := range map[string]struct {
		system, fetches string
		fits            bool
	}{
		"https://git.example.com/acme/app.git":                      {"git.example.com", "https://git.example.com/acme/app.git", true},
		"https://alex:secret@Git.Example.com/Acme/App":              {"git.example.com", "https://Git.Example.com/Acme/App", true},
		"https://alex%40example.com@git.example.com/acme/app":       {"git.example.com", "https://alex%40example.com@git.example.com/acme/app", true},
		"https://git.example.com:8443/acme/app/":                    {"git.example.com", "https://git.example.com:8443/acme/app", true},
		"http://alex@git.example.com:8080/acme/app.git":             {"git.example.com", "https://git.example.com/acme/app.git", true},
		"git@git.example.com:acme/app.git":                          {"git.example.com", "git@git.example.com:acme/app.git", true},
		"ssh://git@git.example.com:2222/acme/app.git":               {"git.example.com", "ssh://git@git.example.com:2222/acme/app.git", true},
		"work:acme/app.git":                                         {"git.example.com", "work:acme/app.git", true},
		"ssh://git@work/acme/app":                                   {"git.example.com", "ssh://git@work/acme/app", true},
		"git@old:acme/app":                                          {"old", "git@old:acme/app", false},
		"git@inside:acme/app":                                       {"inside", "git@inside:acme/app", false},
		"git@443:acme/app":                                          {"github.com", "git@443:acme/app", false},
		"ssh://git@ssh.github.com:443/acme/app":                     {"github.com", "ssh://git@ssh.github.com:443/acme/app", false},
		"https://git.example.com/tester/app.git":                    {"git.example.com", "https://git.example.com/tester/app.git", false},
		"https://other.example.com/acme/app.git":                    {"other.example.com", "https://other.example.com/acme/app.git", false},
		"/srv/acme/app.git":                                         {},
		"file:///srv/acme/app.git":                                  {},
		"ext::sh -c acme/app":                                       {},
		"ssh://-oProxyCommand=x/acme/app":                           {},
		"-oProxyCommand=x:acme/app":                                 {},
		"-x@git.example.com:acme/app":                               {},
		"ssh://git%40other.example.com%2F@git.example.com/acme/app": {},
		"git%40other.example.com@git.example.com:acme/app":          {},
		"https://git.example.com/acme/../app":                       {},
		"git@git.example.com:acme/app;id":                           {},
		"ssh://git@git.example.com:22222222222/acme/app":            {},
		"https://git.example.com/acme/app.git?service=one":          {},
	} {
		remotes := remotesOf(t, "origin", address)
		if want.system == "" {
			if len(remotes) != 0 {
				t.Errorf("%s gives %+v, want none", address, remotes)
			}
			continue
		}
		if len(remotes) != 1 || remotes[0].System != want.system || remotes[0].address != want.fetches || remotes[0].Fits(memberHost, "acme/app") != want.fits {
			t.Errorf("%s gives %+v, want %+v", address, remotes, want)
		}
	}
}

// TestMemberRemotesWaitsForNoSSH has an ssh that runs past its time: the host stays as written.
func TestMemberRemotesWaitsForNoSSH(t *testing.T) {
	needGit(t)
	t.Setenv("GIT_SSH_COMMAND", "'"+aliasSSH(t, t.TempDir())+"'")
	old := sshTime
	sshTime = 0
	t.Cleanup(func() { sshTime = old })
	if got := remotesOf(t, "origin", "git@work:acme/app.git"); len(got) != 1 || got[0].System != "work" {
		t.Errorf("got %+v", got)
	}
}

// TestFittingRemote has a fork's checkout, and one with several remotes of the target.
func TestFittingRemote(t *testing.T) {
	needGit(t)
	const fork, target = "https://git.example.com/tester/app.git", "https://git.example.com/acme/app.git"
	for want, addresses := range map[string][]string{
		"upstream": {"zeta", target, "origin", fork, "upstream", target},
		"origin":   {"alpha", target, "origin", target},
		"":         {"origin", fork, "other", "https://git.example.com/acme/other.git"},
	} {
		if got, ok := FittingRemote(remotesOf(t, addresses...), memberHost, "acme/app"); got.Name != want || ok != (want != "") {
			t.Errorf("%v gives %q, want %q", addresses, got.Name, want)
		}
	}
}

// TestSwitchAsMemberFromAnotherRemote has a fork's checkout, whose upstream is at an alias of
// the member's ssh, which the member's configuration names for this checkout alone. The
// checkout names an ssh too, which does not run.
func TestSwitchAsMemberFromAnotherRemote(t *testing.T) {
	s := newMemberSwitch(t)
	base := strings.TrimPrefix(strings.TrimSuffix(s.server, "/acme/app.git"), "file://")
	global := filepath.Join(t.TempDir(), "gitconfig")
	write(t, global+"-work", "[core]\n\tsshCommand = '"+aliasSSH(t, base)+"' -i key\n")
	member, _ := filepath.EvalSymlinks(s.member)
	write(t, global, "[includeIf \"gitdir:"+member+"/\"]\n\tpath = "+global+"-work\n")
	t.Setenv("GIT_CONFIG_GLOBAL", global)
	t.Setenv("GIT_SSH_COMMAND", "")
	other, otherRan := ssh(t, "other")
	run(t, s.member, "config", "core.sshCommand", other)
	run(t, s.member, "config", "remote.origin.url", "https://"+memberHost+"/tester/app.git")
	run(t, s.member, "config", "remote.upstream.url", "git@work:acme/app.git")

	next := s.push(memberRef, "app.txt", "two\n")
	s.to(memberRef, next)
	if got := run(t, s.member, "config", "branch."+memberRef+".remote"); got != "upstream" {
		t.Errorf("the branch follows %s", got)
	}
	if got := run(t, s.member, "rev-parse", "refs/remotes/upstream/"+memberRef); got != next {
		t.Errorf("upstream is at %s, want %s", got, next)
	}
	b, _ := os.ReadFile(filepath.Join(base, "ssh"))
	if !strings.Contains(string(b), "git@work git-upload-pack 'acme/app.git'") || otherRan() != "" {
		t.Errorf("ssh ran %q and %q", b, otherRan())
	}
}

// TestARemoteOfAnotherRepository keeps the user, the host and the port of the checkout's remote.
func TestARemoteOfAnotherRepository(t *testing.T) {
	for address, want := range map[string]string{
		"https://dev@git.example.com:8443/acme/app.git": "https://dev@git.example.com:8443/acme/web.git",
		"https://git.example.com/acme/app":              "https://git.example.com/acme/web.git",
		"git@work.example:acme/app.git":                 "git@work.example:acme/web.git",
		"ssh://git@git.example.com:2222/acme/app/":      "ssh://git@git.example.com:2222/acme/web.git",
	} {
		r, ok := parseRemote(address)
		if got := r.Of("acme/web"); !ok || got.address != want || got.Path != "acme/web" || got.Name != "origin" || got.ssh != r.ssh {
			t.Errorf("%s: %+v, want %s", address, got, want)
		}
	}
}
