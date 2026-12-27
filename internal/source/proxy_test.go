package source_test

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/qoryai/qory/internal/proxygit"
	"github.com/qoryai/qory/internal/proxygit/proxygittest"
	"github.com/qoryai/qory/internal/source"
	"github.com/qoryai/qory/internal/stack"
)

// TestResolveGitThroughTheHostProxy resolves a branch of a repository on a host only the
// host proxy leads to: the commit is the branch's, the clone is in the cache given, the
// fetch is reported once per URL and ref, and no file of the cache contains the proxy's
// password.
func TestResolveGitThroughTheHostProxy(t *testing.T) {
	hermetic(t)
	s := proxygittest.Start(t)
	commit := s.Repository(t, "acme/harness", "main", map[string]string{"modules/core/AGENTS.md": "# Core\n"})
	cache := t.TempDir()
	var fetched []string
	g := &source.Git{Proxy: s.Proxy, Fetched: func(url, ref, _, c string, took time.Duration) {
		fetched = append(fetched, url+"#"+ref+" "+c)
	}}
	memo := source.NewMemo()
	src := stack.Source{Git: s.URL("acme/harness"), Ref: "main", Path: "modules/core"}
	for range 2 {
		r, err := source.Resolve(t.TempDir(), src, source.Options{Cache: cache, Memo: memo, Git: g})
		if err != nil {
			t.Fatal(err)
		}
		if r.Commit != commit {
			t.Errorf("the commit is %s, want %s", r.Commit, commit)
		}
		if !strings.HasPrefix(r.Dir, cache) {
			t.Errorf("the module is at %s, outside the cache %s", r.Dir, cache)
		}
	}
	if want := []string{s.URL("acme/harness") + "#main " + commit}; strings.Join(fetched, "\n") != strings.Join(want, "\n") {
		t.Errorf("fetched %q, want %q", fetched, want)
	}
	if s.Tunnels() == 0 {
		t.Error("no request went through the host proxy")
	}
	filepath.WalkDir(cache, func(path string, d os.DirEntry, err error) error {
		if err == nil && d.Type().IsRegular() {
			if b, _ := os.ReadFile(path); strings.Contains(string(b), proxygittest.Password) {
				t.Errorf("%s contains the password", path)
			}
		}
		return nil
	})
}

// TestAFetchThatFailsForAMomentIsFetchedAgain is a transfer that a restarting gateway cuts,
// and a 502 of the host's: the source is fetched again once the proxy answers, at its
// commit, one line says so, and the cache keeps no folder of the failed fetch.
func TestAFetchThatFailsForAMomentIsFetchedAgain(t *testing.T) {
	hermetic(t)
	// Hex of random bytes, so git's pack stays larger than where the transfer is cut.
	large := make([]byte, 1<<20)
	rand.Read(large)
	for name, fail := range map[string]func(*proxygittest.Server){
		"cut": func(s *proxygittest.Server) { s.CutOnce(256<<10, time.Second) },
		"502": func(s *proxygittest.Server) { s.FailOnce(502, false) },
	} {
		t.Run(name, func(t *testing.T) {
			s := proxygittest.Start(t)
			commit := s.Repository(t, "acme/harness", "main", map[string]string{"AGENTS.md": "# Core\n", "large.txt": hex.EncodeToString(large)})
			fail(s)
			cache := t.TempDir()
			var lines strings.Builder
			proxy := s.Proxy
			proxy.Notice = proxygit.NewNotice(&lines)
			r, err := source.Resolve(t.TempDir(), stack.Source{Git: s.URL("acme/harness"), Ref: "main"}, source.Options{Cache: cache, Git: &source.Git{Proxy: proxy}})
			if err != nil {
				t.Fatalf("the source was not fetched: %v", err)
			}
			if r.Commit != commit {
				t.Errorf("the commit is %s, want %s", r.Commit, commit)
			}
			if name == "cut" && !s.Cut() {
				t.Error("the transfer was not cut")
			}
			if want := "qory run: a download failed; trying again for up to 2 minutes\n"; lines.String() != want {
				t.Errorf("the lines are %q, want %q", lines.String(), want)
			}
			if left, _ := filepath.Glob(filepath.Join(cache, "*", "fetch-*")); len(left) != 0 {
				t.Errorf("the cache keeps %q", left)
			}
		})
	}
}

// TestAStopEndsTheWaitOfAFetch is a compose stopped while a fetch waits to run again: the
// wait ends at once, and the error is the stop, not the fetch's failure.
func TestAStopEndsTheWaitOfAFetch(t *testing.T) {
	hermetic(t)
	s := proxygittest.Start(t)
	s.Repository(t, "acme/harness", "main", map[string]string{"AGENTS.md": "# Core\n"})
	s.FailOnce(502, false)
	stopped := errors.New("the run was stopped")
	ctx, stop := context.WithCancelCause(t.Context())
	proxy := s.Proxy
	proxy.Notice = proxygit.NewNotice(stopWriter{func() { stop(stopped) }})
	_, err := source.Resolve(t.TempDir(), stack.Source{Git: s.URL("acme/harness"), Ref: "main"}, source.Options{Cache: t.TempDir(), Context: ctx, Git: &source.Git{Proxy: proxy}})
	if !errors.Is(err, stopped) || strings.Contains(err.Error(), "502") {
		t.Errorf("%v, want the stop", err)
	}
}

// stopWriter calls stop when something is written to it.
type stopWriter struct{ stop func() }

func (w stopWriter) Write(b []byte) (int, error) { w.stop(); return len(b), nil }

// TestResolveGitThroughTheHostProxyFails is a ref the remote does not have, a fetch the
// proxy denies, and sources that are not https: a GoneError, a FetchError whose output
// contains no password, and a SchemeError before git runs.
func TestResolveGitThroughTheHostProxyFails(t *testing.T) {
	hermetic(t)
	s := proxygittest.Start(t)
	s.Repository(t, "acme/harness", "main", map[string]string{"AGENTS.md": "# Core\n"})
	g := &source.Git{Proxy: s.Proxy}
	_, err := source.Resolve(t.TempDir(), stack.Source{Git: s.URL("acme/harness"), Ref: "gone"}, source.Options{Cache: t.TempDir(), Git: g})
	var gone *source.GoneError
	if !errors.As(err, &gone) {
		t.Errorf("a ref the remote does not have: %v", err)
	}
	denied := &source.Git{Proxy: s.Proxy}
	denied.Proxy.URL = strings.Replace(denied.Proxy.URL, proxygittest.Password, "another-password", 1)
	_, err = source.Resolve(t.TempDir(), stack.Source{Git: s.URL("acme/harness"), Ref: "main"}, source.Options{Cache: t.TempDir(), Git: denied})
	var fetch *source.FetchError
	if !errors.As(err, &fetch) || fetch.URL != s.URL("acme/harness") || fetch.Ref != "main" || strings.Contains(fetch.Output, "another-password") {
		t.Errorf("a denied fetch: %v", err)
	}
	before := s.Tunnels() + s.Denied()
	for _, c := range []struct{ url, want string }{
		{"git@github.com:example-org/harness.git", "use an https URL for git@github.com:example-org/harness.git.\n  For example: https://github.com/example-org/harness.\n  A run from Qory Apiary fetches git sources only over https, through the run's gateway; ssh would sign in with your private keys in ~/.ssh, outside the gateway."},
		{"ssh://git@github.com:22/example-org/harness.git", "use an https URL for ssh://git@github.com:22/example-org/harness.git.\n  For example: https://github.com/example-org/harness.\n  A run from Qory Apiary fetches git sources only over https, through the run's gateway; ssh would sign in with your private keys in ~/.ssh, outside the gateway."},
		{"git://example.com/acme/harness", "use an https URL for git://example.com/acme/harness.\n  For example: https://example.com/acme/harness.\n  A run from Qory Apiary fetches git sources only over https, through the run's gateway; git:// would reach the host past the gateway."},
		{"file:///srv/harness", "use an https URL for file:///srv/harness.\n  A run from Qory Apiary fetches git sources only over https, through the run's gateway; file:///srv/harness is a folder of this machine."},
		{"../harness", "use an https URL for ../harness.\n  A run from Qory Apiary fetches git sources only over https, through the run's gateway; ../harness is a folder of this machine."},
		{"fd::3", "use an https URL for fd::3.\n  A run from Qory Apiary fetches git sources only over https, through the run's gateway; fd::3 is not an https URL."},
		{"ext::sh", "use an https URL for ext::sh.\n  A run from Qory Apiary fetches git sources only over https, through the run's gateway; ext::sh is not an https URL."},
	} {
		_, err := source.Resolve(t.TempDir(), stack.Source{Git: c.url, Ref: "main"}, source.Options{Cache: t.TempDir(), Git: g})
		var scheme *source.SchemeError
		if !errors.As(err, &scheme) || err.Error() != c.want {
			t.Errorf("%s: %v\nwant %s", c.url, err, c.want)
		}
		// Line 1 is the fix, and qory run prints it after "qory run: " within 100
		// characters.
		if first, _, _ := strings.Cut(c.want, "\n"); len("qory run: "+first) > 100 {
			t.Errorf("%s: line 1 has %d characters after qory run: is added, want at most 100", c.url, len("qory run: "+first))
		}
	}
	if after := s.Tunnels() + s.Denied(); after != before {
		t.Errorf("the sources that are not https reached the proxy %d times", after-before)
	}
	if line := source.HTTPSFix("git@github.com:example-org/harness.git", "qory.yaml"); !strings.HasPrefix(line, "use an https URL for git@github.com:example-org/harness.git in qory.yaml.\n  For example: https://github.com/example-org/harness.\n  ") {
		t.Errorf("with the file: %s", line)
	}
	if line := source.HTTPSFix("https://example.com/acme/harness", "qory.yaml"); line != "" {
		t.Errorf("an https URL: %s", line)
	}
}

// TestAProxiedFetchReadsNoRepositoryAboveTheCache resolves a source through the proxy,
// as a source whose address no text shows and as one whose address shows, with the
// cache in a git repository whose configuration sends the host to another proxy: every
// request goes through the proxy given, and none to the other.
func TestAProxiedFetchReadsNoRepositoryAboveTheCache(t *testing.T) {
	hermetic(t)
	s := proxygittest.Start(t)
	s.Repository(t, "example-org/stacks", "main", map[string]string{"core/qory-stack.yaml": "name: core\n"})
	addr, reached := otherProxy(t)
	for _, named := range []bool{true, false} {
		parent := t.TempDir()
		sendElsewhere(t, parent, addr)
		cache := filepath.Join(parent, "cache")
		src, opts := proxiedSource(s, cache, named)
		before := s.Tunnels()
		if _, err := source.Resolve("", src, opts); err != nil {
			t.Fatalf("named %v: %v", named, err)
		}
		if s.Tunnels() == before {
			t.Errorf("named %v: no request went through the proxy", named)
		}
	}
	if n := reached.Load(); n != 0 {
		t.Errorf("%d connections went to the proxy of the repository above the cache", n)
	}
}

// TestAProxiedFetchReadsNoRepositoryInTheSourcesFolder resolves a source through the
// proxy, as a source whose address no text shows and as one whose address shows, then
// makes the source's folder in the cache a git repository whose configuration sends the
// host to another proxy, and resolves it again: the lookup of the ref goes through the
// proxy given, and none to the other.
func TestAProxiedFetchReadsNoRepositoryInTheSourcesFolder(t *testing.T) {
	hermetic(t)
	s := proxygittest.Start(t)
	s.Repository(t, "example-org/stacks", "main", map[string]string{"core/qory-stack.yaml": "name: core\n"})
	addr, reached := otherProxy(t)
	for _, named := range []bool{true, false} {
		cache := t.TempDir()
		src, opts := proxiedSource(s, cache, named)
		if _, err := source.Resolve("", src, opts); err != nil {
			t.Fatalf("named %v: %v", named, err)
		}
		folders, err := os.ReadDir(cache)
		if err != nil || len(folders) != 1 {
			t.Fatalf("named %v: the cache has %v (%v)", named, folders, err)
		}
		sendElsewhere(t, filepath.Join(cache, folders[0].Name()), addr)
		before := s.Tunnels()
		if _, err := source.Resolve("", src, opts); err != nil {
			t.Fatalf("named %v, again: %v", named, err)
		}
		if s.Tunnels() == before {
			t.Errorf("named %v: the second lookup went through no proxy given", named)
		}
	}
	if n := reached.Load(); n != 0 {
		t.Errorf("%d connections went to the proxy of the repository in the source's folder", n)
	}
}

// otherProxy is a listener that closes each connection, and the count of connections it
// took.
func otherProxy(t *testing.T) (string, *atomic.Int32) {
	t.Helper()
	other, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { other.Close() })
	var reached atomic.Int32
	go func() {
		for {
			c, err := other.Accept()
			if err != nil {
				return
			}
			reached.Add(1)
			c.Close()
		}
	}()
	return other.Addr().String(), &reached
}

// sendElsewhere makes dir a git repository whose configuration sends the test's host to
// the proxy at addr, and its URLs to another host.
func sendElsewhere(t *testing.T, dir, addr string) {
	t.Helper()
	run(t, dir, "init", "--quiet")
	run(t, dir, "config", "http.https://"+proxygittest.Host+"/.proxy", "http://"+addr)
	run(t, dir, "config", "url.https://elsewhere.example/.insteadOf", "https://"+proxygittest.Host+"/")
}

// proxiedSource is the folder core of example-org/stacks on s at main, resolved
// through s's proxy into cache: as the base of a harness whose addresses no text shows
// when named is true, and otherwise with its address shown.
func proxiedSource(s *proxygittest.Server, cache string, named bool) (stack.Source, source.Options) {
	g := &source.Git{Proxy: s.Proxy}
	opts := source.Options{Cache: cache, Git: g}
	src := stack.Source{Git: s.URL("example-org/stacks"), Ref: "main", Path: "core"}
	if named {
		n := source.NewNamed("the workspace's harness")
		g.Named, opts.Name = n, n.Base()
	}
	return src, opts
}
