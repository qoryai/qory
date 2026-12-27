package preparation

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/qoryai/qory/internal/again"
	"github.com/qoryai/qory/internal/proxygit"
	"github.com/qoryai/qory/internal/proxygit/proxygittest"
)

// TestFetchesThroughTheHostProxy fetches the run's repository and a further one over
// https, from a host only the host proxy leads to, with the proxy's password: the line
// says the commit, origin is the https URL, and no file of the working folder, its .git
// included, and no line contains the password or a credential. A fetch with another
// password is denied by the proxy and fails in the line that names the fix.
func TestFetchesThroughTheHostProxy(t *testing.T) {
	needGit(t)
	s := proxygittest.Start(t)
	head := s.Repository(t, "acme/shop", "main", map[string]string{"README.md": "shop\n"})
	s.Repository(t, "acme/lib", "main", map[string]string{"README.md": "lib\n"})
	dir := emptyFolder(t)
	var report strings.Builder
	fetched, err := RunAt(context.Background(), dir, os.Environ(), env(proxygittest.Host, "acme/shop,acme/lib"), Target{}, s.Proxy, &report)
	if err != nil || !fetched {
		t.Fatalf("%v, %v", fetched, err)
	}
	if want := "qory run: fetched acme/shop at " + head[:12] + " and 1 further repository in "; !strings.HasPrefix(report.String(), want) {
		t.Errorf("the line is %q, want %q…", report.String(), want)
	}
	if got := run(t, dir, "remote", "get-url", "origin"); got != s.URL("acme/shop") {
		t.Errorf("origin is %s", got)
	}
	if s.Tunnels() == 0 {
		t.Error("no request went through the host proxy")
	}
	noneHolds(t, dir, proxygittest.Password)
	if strings.Contains(report.String(), proxygittest.Password) {
		t.Errorf("the line contains the password: %s", report.String())
	}
	if got, _ := os.ReadFile(filepath.Join(dir, ".git", "config")); strings.Contains(string(got), "proxy") || strings.Contains(string(got), "credential") || strings.Contains(string(got), "sslcainfo") {
		t.Errorf("git's configuration names the proxy or a credential:\n%s", got)
	}

	wrong := s.Proxy
	wrong.URL = strings.Replace(wrong.URL, proxygittest.Password, "another-password", 1)
	_, err = RunAt(context.Background(), emptyFolder(t), os.Environ(), env(proxygittest.Host, "acme/shop"), Target{}, wrong, &report)
	prefix := "qory run: check that the run's policy allows git.test and that git.test is reachable, then run again. The fetch of acme/shop through the run's gateway failed: "
	if err == nil || !strings.HasPrefix(err.Error(), prefix) || strings.Contains(err.Error(), "another-password") || strings.Contains(err.Error(), "\n") {
		t.Errorf("a denied fetch: %v, want one line starting %q", err, prefix)
	}
	if s.Denied() == 0 {
		t.Error("the proxy denied no request")
	}
}

// TestAFetchThatFailsForAMomentIsFetchedAgain is a transfer that a restarting gateway cuts,
// of the run's repository and of a further one, and a 502 of the proxy's: the repository is
// fetched again once the proxy answers, one line says so, and the working folder has both.
// When the clone of the further one waits, the cut clone's folder is gone.
func TestAFetchThatFailsForAMomentIsFetchedAgain(t *testing.T) {
	needGit(t)
	// Hex of random bytes, so git's pack stays larger than where the transfer is cut.
	large := make([]byte, 1<<20)
	rand.Read(large)
	for _, cut := range []string{"acme/shop", "acme/lib", ""} {
		t.Run("cut="+cut, func(t *testing.T) {
			s := proxygittest.Start(t)
			for _, path := range []string{"acme/shop", "acme/lib"} {
				files := map[string]string{"README.md": path + "\n"}
				if path == cut {
					files["large.txt"] = hex.EncodeToString(large)
				}
				s.Repository(t, path, "main", files)
			}
			if cut == "" {
				s.FailOnce(502, true)
			} else {
				s.CutOnce(256<<10, time.Second)
			}
			dir := emptyFolder(t)
			lib := filepath.Join(dir, ".qory", "repositories", "acme", "lib")
			var lines strings.Builder
			proxy := s.Proxy
			proxy.Notice = proxygit.NewNotice(writerFunc(func(b []byte) {
				lines.Write(b)
				if _, err := os.Lstat(lib); !os.IsNotExist(err) {
					t.Errorf("the clone's folder is there before the clone runs again: %v", err)
				}
			}))
			var report strings.Builder
			if _, err := RunAt(context.Background(), dir, os.Environ(), env(proxygittest.Host, "acme/shop,acme/lib"), Target{}, proxy, &report); err != nil {
				t.Fatalf("the repositories were not fetched: %v", err)
			}
			if cut != "" && !s.Cut() {
				t.Error("the transfer was not cut")
			}
			if want := "qory run: a download failed; trying again for up to 2 minutes\n"; lines.String() != want {
				t.Errorf("the lines are %q, want %q", lines.String(), want)
			}
			for path, folder := range map[string]string{"acme/shop": dir, "acme/lib": lib} {
				if b, err := os.ReadFile(filepath.Join(folder, "README.md")); string(b) != path+"\n" {
					t.Errorf("%s: README.md is %q (%v)", path, b, err)
				}
			}
		})
	}
}

// TestAStopEndsTheWaitOfARepositorysFetch is a run stopped while a fetch waits to run again:
// the wait ends at once, and the error is that git was stopped.
func TestAStopEndsTheWaitOfARepositorysFetch(t *testing.T) {
	needGit(t)
	s := proxygittest.Start(t)
	s.Repository(t, "acme/shop", "main", map[string]string{"README.md": "shop\n"})
	s.FailOnce(502, true)
	ctx, stop := context.WithCancel(t.Context())
	proxy := s.Proxy
	proxy.Notice = proxygit.NewNotice(writerFunc(func([]byte) { stop() }))
	_, err := RunAt(ctx, emptyFolder(t), os.Environ(), env(proxygittest.Host, "acme/shop"), Target{}, proxy, &strings.Builder{})
	if err == nil || !strings.HasSuffix(err.Error(), "git ls-remote was stopped before it finished") {
		t.Errorf("%v, want the stop", err)
	}
}

// writerFunc is a writer that passes what is written to a function.
type writerFunc func([]byte)

func (f writerFunc) Write(b []byte) (int, error) { f(b); return len(b), nil }

// TestFetchesOnlyOverHTTPS is a fetch whose URL is file://, with the protocols the run
// allows: git does not fetch it.
func TestFetchesOnlyOverHTTPS(t *testing.T) {
	defer func(d time.Duration) { again.Limit = d }(again.Limit)
	again.Limit = 0
	needGit(t)
	base := t.TempDir()
	remote(t, base, "acme/shop", "main", nil)
	protocols = proxygit.HTTPSOnly
	_, err := prepare(context.Background(), emptyFolder(t), env("git.example.com", "acme/shop"))
	if err == nil || !strings.Contains(err.Error(), "transport 'file' not allowed") {
		t.Errorf("a file URL: %v", err)
	}
}

// noneHolds fails the test when a file under dir contains value.
func noneHolds(t *testing.T, dir, value string) {
	t.Helper()
	filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() {
			return nil
		}
		if b, _ := os.ReadFile(path); strings.Contains(string(b), value) {
			t.Errorf("%s contains the password", path)
		}
		return nil
	})
}
