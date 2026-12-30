//go:build unix

package parserfetch

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/qoryai/qory/images/agent/parsers"
)

const swiftGrammar = "swift grammar"

// computer is a member's computer with an npm that writes the packages of its package.json, and
// a server with the grammar of Swift.
type computer struct {
	t *testing.T
	// bin is the folder of npm, and calls the file with a line for each call of it.
	bin, calls string
	// gets counts the downloads of the Swift grammar.
	gets int
}

func newComputer(t *testing.T) *computer {
	t.Helper()
	c := &computer{t: t, bin: t.TempDir(), calls: filepath.Join(t.TempDir(), "calls")}
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CACHE_HOME", "")
	for _, kv := range os.Environ() {
		if name, value, _ := strings.Cut(kv, "="); strings.HasPrefix(strings.ToLower(name), "npm_config_") {
			t.Setenv(name, value)
			os.Unsetenv(name)
		}
	}
	t.Setenv("PATH", c.bin+":/usr/bin:/bin")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		c.gets++
		fmt.Fprint(w, swiftGrammar)
	}))
	t.Cleanup(server.Close)
	oldURL, oldSum := swiftURL, swiftSHA256
	t.Cleanup(func() { swiftURL, swiftSHA256 = oldURL, oldSum })
	sum := sha256.Sum256([]byte(swiftGrammar))
	swiftURL, swiftSHA256 = server.URL+"/swift.wasm", hex.EncodeToString(sum[:])
	c.npm("")
	return c
}

// manifest is package.json of the list.
func manifest(t *testing.T) (m struct{ Dependencies, DevDependencies map[string]string }) {
	t.Helper()
	b, err := parsers.Files.ReadFile("package.json")
	if err == nil {
		err = json.Unmarshal(b, &m)
	}
	if err != nil {
		t.Fatal(err)
	}
	return m
}

// npm writes the program npm, which runs first before it does its work.
func (c *computer) npm(first string) {
	c.t.Helper()
	m := manifest(c.t)
	var s strings.Builder
	fmt.Fprintf(&s, "#!/bin/sh\necho \"$*\" >> '%s'\n%s\ncase $1 in\nci)\n", c.calls, first)
	s.WriteString("test -f package-lock.json || exit 9\n")
	for _, all := range []map[string]string{m.Dependencies, m.DevDependencies} {
		for name := range all {
			fmt.Fprintf(&s, "mkdir -p 'node_modules/%[1]s' && echo '{}' > 'node_modules/%[1]s/package.json'\n", name)
		}
	}
	for _, g := range parsers.Grammars {
		fmt.Fprintf(&s, "echo '%s' > 'node_modules/%s'\n", g.To, g.From)
	}
	s.WriteString(";;\nprune)\n")
	for name := range m.DevDependencies {
		fmt.Fprintf(&s, "rm -r 'node_modules/%s'\n", name)
	}
	s.WriteString(";;\nesac\n")
	if err := os.WriteFile(filepath.Join(c.bin, "npm"), []byte(s.String()), 0o755); err != nil {
		c.t.Fatal(err)
	}
}

// called is the first word of each call of npm.
func (c *computer) called() (words []string) {
	b, _ := os.ReadFile(c.calls)
	for line := range strings.Lines(string(b)) {
		word, _, _ := strings.Cut(strings.TrimSpace(line), " ")
		words = append(words, word)
	}
	return words
}

// fetches gets the parsers and checks the two folders.
func (c *computer) fetches() Folder {
	c.t.Helper()
	f, err := Fetch(context.Background(), io.Discard)
	if err != nil {
		c.t.Fatal(err)
	}
	m := manifest(c.t)
	for name := range m.Dependencies {
		if _, err := os.Stat(filepath.Join(f.Packages, name, "package.json")); err != nil {
			c.t.Error(err)
		}
	}
	for name := range m.DevDependencies {
		if _, err := os.Stat(filepath.Join(f.Packages, name)); err == nil {
			c.t.Errorf("%s is still there", name)
		}
	}
	want, err := parsers.Files.ReadFile("grammars.json")
	if err != nil {
		c.t.Fatal(err)
	}
	if got, _ := os.ReadFile(filepath.Join(f.Grammars, "grammars.json")); !bytes.Equal(got, want) {
		c.t.Errorf("grammars.json is %s", got)
	}
	var languages map[string]struct{ File string }
	if err := json.Unmarshal(want, &languages); err != nil {
		c.t.Fatal(err)
	}
	for _, l := range languages {
		text := l.File + "\n"
		if l.File == parsers.Swift {
			text = swiftGrammar
		}
		if got, err := os.ReadFile(filepath.Join(f.Grammars, l.File)); string(got) != text {
			c.t.Errorf("%s is %q, %v", l.File, got, err)
		}
	}
	return f
}

// fails gets the parsers and checks the error, and that nothing is left but the lock.
func (c *computer) fails(want string) {
	c.t.Helper()
	f, err := Fetch(context.Background(), io.Discard)
	if err == nil || err.Error() != want || f != (Folder{}) {
		c.t.Errorf("%v, %v, want the error %q", f, err, want)
	}
	if left := c.left(); len(left) > 0 {
		c.t.Errorf("%v is left", left)
	}
}

// left are the names in the folder of the cache but the lock.
func (c *computer) left() (names []string) {
	c.t.Helper()
	cache, err := os.UserCacheDir()
	if err != nil {
		c.t.Fatal(err)
	}
	entries, _ := os.ReadDir(filepath.Join(cache, "qory", "parsers"))
	for _, e := range entries {
		if e.Name() != "lock" {
			names = append(names, e.Name())
		}
	}
	return names
}

func TestTheParsersAreFetchedOnce(t *testing.T) {
	c := newComputer(t)
	f := c.fetches()
	b, _ := os.ReadFile(c.calls)
	if want := "ci --ignore-scripts --no-audit --no-fund --include=dev\n" +
		"prune --package-lock --omit=dev --ignore-scripts --no-audit --no-fund --offline\n"; string(b) != want {
		t.Errorf("the calls are\n%s\nwant\n%s", b, want)
	}
	err := filepath.WalkDir(filepath.Dir(f.Packages), func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		if info, err := d.Info(); err != nil || info.Mode().Perm() != 0o444 {
			t.Errorf("%s: %v, %v", path, info.Mode(), err)
		}
		return nil
	})
	if err != nil {
		t.Error(err)
	}
	// Neither npm nor the network is needed again.
	if err := os.Remove(filepath.Join(c.bin, "npm")); err != nil {
		t.Fatal(err)
	}
	if again := c.fetches(); again != f || c.gets != 1 {
		t.Errorf("%v after %v, with %d downloads", again, f, c.gets)
	}
}

func TestAFailedFetchLeavesNothing(t *testing.T) {
	c := newComputer(t)
	if err := os.Rename(filepath.Join(c.bin, "npm"), filepath.Join(c.bin, "other")); err != nil {
		t.Fatal(err)
	}
	c.fails(ErrNoNpm.Error())

	c.npm("echo 'npm error code E401' >&2; echo 'npm error https://sam:example-password@npm.example/' >&2; exit 1")
	c.fails("npm failed with E401")
	c.npm("exit 7")
	c.fails("npm failed with status 7")

	c.npm("")
	sum := swiftSHA256
	swiftSHA256 = strings.Repeat("0", 64)
	host := strings.TrimSuffix(strings.TrimPrefix(swiftURL, "http://"), "/swift.wasm")
	c.fails("the file from " + host + " has the wrong checksum")
	swiftSHA256 = sum

	missing := httptest.NewServer(http.NotFoundHandler())
	defer missing.Close()
	old := swiftURL
	swiftURL = missing.URL
	c.fails(strings.TrimPrefix(missing.URL, "http://") + " returned 404")
	swiftURL = old

	// Each of them is tried again.
	c.fetches()
}

func TestASlowFetchEnds(t *testing.T) {
	c := newComputer(t)
	old := limit
	limit = time.Second
	t.Cleanup(func() { limit = old })
	c.npm("sleep 60")
	c.fails("it took longer than 0 minutes")
}

// TestAStoppedFetchStartsAgain stops one while npm works, and another one so hard that it could
// not clean up.
func TestAStoppedFetchStartsAgain(t *testing.T) {
	c := newComputer(t)
	c.npm("mkdir node_modules; sleep 60")
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		for len(c.called()) == 0 {
			time.Sleep(10 * time.Millisecond)
		}
		cancel()
	}()
	if _, err := Fetch(ctx, io.Discard); !errors.Is(err, context.Canceled) {
		t.Errorf("the error is %v", err)
	}
	if left := c.left(); len(left) > 0 {
		t.Errorf("%v is left", left)
	}
	c.npm("")
	cache, err := os.UserCacheDir()
	if err != nil {
		t.Fatal(err)
	}
	rest := filepath.Join(cache, "qory", "parsers", "new", "node_modules", "rest")
	if err := os.MkdirAll(rest, 0o755); err != nil {
		t.Fatal(err)
	}
	f := c.fetches()
	if _, err := os.Stat(filepath.Join(f.Packages, "rest")); err == nil {
		t.Error("the rest of the stopped fetch is there")
	}
}

func TestTwoFetchesAtOnce(t *testing.T) {
	c := newComputer(t)
	c.npm("sleep 0.3")
	var wait sync.WaitGroup
	for range 2 {
		wait.Go(func() {
			if _, err := Fetch(context.Background(), io.Discard); err != nil {
				t.Error(err)
			}
		})
	}
	wait.Wait()
	if got := c.called(); !slices.Equal(got, []string{"ci", "prune"}) {
		t.Errorf("the calls are %v", got)
	}
}

func TestAnotherListGetsAnotherFolder(t *testing.T) {
	c := newComputer(t)
	sum := swiftSHA256
	swiftSHA256 = strings.Repeat("0", 64)
	older, err := versionOf()
	if err != nil {
		t.Fatal(err)
	}
	swiftSHA256 = sum
	cache, err := os.UserCacheDir()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(cache, "qory", "parsers", older), 0o755); err != nil {
		t.Fatal(err)
	}
	c.fetches()
	if left := c.left(); len(left) != 2 {
		t.Errorf("the folders are %v", left)
	}
}

// TestNpmGetsOnlyWhatItNeeds has a token in a variable that the member's .npmrc names.
func TestNpmGetsOnlyWhatItNeeds(t *testing.T) {
	c := newComputer(t)
	seen := filepath.Join(t.TempDir(), "seen")
	c.npm("test -e '" + seen + "' || env > '" + seen + "'")
	npmrc := "registry=https://npm.example/\n//npm.example/:_authToken=${EXAMPLE_NPM_TOKEN}\n"
	if err := os.WriteFile(filepath.Join(os.Getenv("HOME"), ".npmrc"), []byte(npmrc), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, value := range map[string]string{
		"EXAMPLE_NPM_TOKEN": "a", "npm_config_cafile": "/example.pem", "HTTPS_PROXY": "http://proxy.example", "EXAMPLE_OTHER_TOKEN": "b", "NODE_OPTIONS": "--no-warnings",
	} {
		t.Setenv(name, value)
	}
	c.fetches()
	b, err := os.ReadFile(seen)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for line := range strings.Lines(string(b)) {
		// The shell sets the last three.
		if name, _, _ := strings.Cut(line, "="); !slices.Contains([]string{"PWD", "SHLVL", "_"}, name) {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	if want := []string{"EXAMPLE_NPM_TOKEN", "HOME", "HTTPS_PROXY", "PATH", "npm_config_cafile"}; !slices.Equal(names, want) {
		t.Errorf("npm got %v, want %v", names, want)
	}
}

// TestNpmReadsNoSettingsOfTheProject asks the npm of this computer for its registry, in a
// project whose .npmrc has another one. It needs no network.
func TestNpmReadsNoSettingsOfTheProject(t *testing.T) {
	real, err := exec.LookPath("npm")
	if err != nil {
		t.Skip("no npm here")
	}
	path := filepath.Dir(real) + ":/usr/bin:/bin"
	newComputer(t)
	t.Setenv("PATH", path)
	project, dir := t.TempDir(), t.TempDir()
	t.Chdir(project)
	for file, text := range map[string]string{
		filepath.Join(project, ".npmrc"):           "registry=https://project.example/\n",
		filepath.Join(project, "package.json"):     "{}",
		filepath.Join(os.Getenv("HOME"), ".npmrc"): "registry=https://member.example/\n",
		filepath.Join(dir, "package.json"):         "{}",
	} {
		if err := os.WriteFile(file, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	var out bytes.Buffer
	if err := npm(context.Background(), dir, &out, "config", "get", "registry"); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	if got := strings.TrimSpace(out.String()); got != "https://member.example/" {
		t.Errorf("the registry is %s", got)
	}
}
