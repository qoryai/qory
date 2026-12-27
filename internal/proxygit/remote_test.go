package proxygit_test

import (
	"errors"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"

	"github.com/qoryai/qory/internal/proxygit"
	"github.com/qoryai/qory/internal/proxygit/proxygittest"
)

// TestRemoteRunsOnceForAnAnswer runs git through the proxy for each answer that stays the
// same: git runs once, and no line says that it runs again. The environment asks for
// another language, and git's words stay in English.
func TestRemoteRunsOnceForAnAnswer(t *testing.T) {
	missing := strings.Repeat("ab", 20)
	for _, c := range []struct {
		name string
		set  func(s *proxygittest.Server, p *proxygit.Proxy)
		args []string
		want string
	}{
		{"401", func(s *proxygittest.Server, _ *proxygit.Proxy) {
			s.Require(proxygittest.Credential{Prefix: "acme/", Username: "a", Password: "b"})
		}, []string{"ls-remote", "URL"}, "could not read Username"},
		{"403", func(s *proxygittest.Server, _ *proxygit.Proxy) { s.Refuse("/acme/shop.git/info/refs") }, []string{"ls-remote", "URL"}, "returned error: 403"},
		{"404", nil, []string{"clone", "https://" + proxygittest.Host + "/acme/none.git", "none"}, "not found"},
		{"410", func(s *proxygittest.Server, _ *proxygit.Proxy) { s.FailOnce(410, false) }, []string{"ls-remote", "URL"}, "returned error: 410"},
		{"403 of the proxy", func(s *proxygittest.Server, _ *proxygit.Proxy) { s.FailOnce(403, true) }, []string{"ls-remote", "URL"}, "403"},
		{"missing commit", nil, []string{"fetch", "URL", missing}, "not our ref"},
		{"missing branch", nil, []string{"fetch", "URL", "gone"}, "couldn't find remote ref"},
		{"certificate", func(_ *proxygittest.Server, p *proxygit.Proxy) { p.CABundle = "" }, []string{"ls-remote", "URL"}, "certificate"},
	} {
		t.Run(c.name, func(t *testing.T) {
			s := proxygittest.Start(t)
			s.Repository(t, "acme/shop", "main", map[string]string{"README.md": "shop\n"})
			var lines strings.Builder
			p := s.Proxy
			p.Notice = proxygit.NewNotice(&lines)
			if c.set != nil {
				c.set(s, &p)
			}
			dir := t.TempDir()
			proxygittest.Git(t, dir, "init", "--quiet")
			args := append([]string{}, proxygit.Hardened...)
			for _, a := range c.args {
				if a == "URL" {
					a = s.URL("acme/shop")
				}
				args = append(args, a)
			}
			runs, output := 0, ""
			err := proxygit.Remote(t.Context(), &p, c.args[0], func() (string, error) {
				runs++
				cmd := exec.Command("git", args...)
				cmd.Dir = dir
				cmd.Env = proxygit.Env(append(os.Environ(), "LC_ALL=de_DE.UTF-8", "LANGUAGE=de"), &p)
				b, err := cmd.CombinedOutput()
				output = string(b)
				return output, err
			})
			if err == nil || !strings.Contains(output, c.want) {
				t.Errorf("%v, want git's words %q:\n%s", err, c.want, output)
			}
			if env := proxygit.Env(nil, &p); !slices.Contains(env, "LC_ALL=C") {
				t.Errorf("git's language is not set: %v", env)
			}
			if runs != 1 || lines.String() != "" {
				t.Errorf("git ran %d times, with the lines %q", runs, lines.String())
			}
		})
	}
}

// TestRemoteLeavesOtherGitsAlone is a git that fails with no answer, but through no run's
// proxy, or that pushes: it runs once.
func TestRemoteLeavesOtherGitsAlone(t *testing.T) {
	failed := errors.New("exit status 128")
	for name, c := range map[string]struct {
		p          *proxygit.Proxy
		subcommand string
	}{
		"no proxy":       {nil, "fetch"},
		"an empty proxy": {&proxygit.Proxy{}, "clone"},
		"push":           {&proxygit.Proxy{URL: "http://qory:password@127.0.0.1:9"}, "push"},
	} {
		runs := 0
		err := proxygit.Remote(t.Context(), c.p, c.subcommand, func() (string, error) { runs++; return "fatal: early EOF", failed })
		if err != failed || runs != 1 {
			t.Errorf("%s: %v after %d runs, want 1", name, err, runs)
		}
	}
}

// TestAnsweredReadsTheWordsOfEachLibrary is what git writes with other versions of curl
// and other TLS libraries than this machine's: an answer that stays the same, or a remote
// that is away. A repository's name is not read for one.
func TestAnsweredReadsTheWordsOfEachLibrary(t *testing.T) {
	const url = "fatal: unable to access 'https://git.test/acme/shop.git/': "
	for output, want := range map[string]bool{
		url + "Received HTTP code 403 from proxy after CONNECT":                                     true,
		url + "Received HTTP code 407 from proxy after CONNECT":                                     true,
		url + "CONNECT tunnel failed, response 407":                                                 true,
		url + "server certificate verification failed. CAfile: none CRLfile: none":                  true,
		url + "SSL: no alternative certificate subject name matches target host name 'git.test'":    true,
		"error: Server does not allow request for unadvertised object abab":                         true,
		url + "Received HTTP code 502 from proxy after CONNECT":                                     false,
		url + "CONNECT tunnel failed, response 503":                                                 false,
		url + "The requested URL returned error: 429":                                               false,
		url + "The requested URL returned error: 504":                                               false,
		url + "Proxy CONNECT aborted":                                                               false,
		"error: RPC failed; HTTP 502 curl 22 The requested URL returned error: 502":                 false,
		"error: RPC failed; curl 56 GnuTLS recv error (-9): Error decoding the received TLS packet": false,
		"error: RPC failed; curl 18 Transferred a partial file\nfatal: early EOF":                   false,
		"fatal: unable to access 'https://git.test/acme/certificate.git/': Proxy CONNECT aborted":   false,
	} {
		if got := proxygit.Answered(output); got != want {
			t.Errorf("%q: an answer that stays: %t, want %t", output, got, want)
		}
	}
}
