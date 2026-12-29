package cmd_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/qoryai/qory/cmd"
	"github.com/qoryai/qory/internal/parserfetch"
	"github.com/qoryai/qory/internal/runapi"
	"github.com/qoryai/qory/internal/runtemp"
	"github.com/qoryai/qory/internal/testenv"
)

// TestMain runs the package's tests with each run's socket draining for 10ms after the
// runtime exits, in place of Forager's 200 ms: the hooks of these tests' runtimes
// forward their events before the runtime exits, so none needs the longer drain.
func TestMain(m *testing.M) {
	// No test reaches npm: qory run installs its runtime only in the tests of the
	// install, which set a stub registry.
	cmd.SetInstallRuntimes(false)
	// Nor does a session of a member, which gets no parsers but in their test.
	cmd.SetMemberParsers(func(context.Context, io.Writer) (parserfetch.Folder, error) { return parserfetch.Folder{}, nil })
	cmd.KeepTempFolders()
	// CI runs the tests as root, which a walled run stops for. The uid of the check is the
	// uid of wall.user in the tests' forager.yaml, 1000:1000.
	cmd.SetQoryUID(1000)
	// A read of the run API is sent again at once, and not again while the gateway cannot
	// be reached. No request waits for the client's pace.
	runapi.RetryInterval, runapi.RetryBound, runapi.PaceInterval = 0, 0, 0
	// A test that needs qory run prepare as a separate process starts this binary
	// with QORY_TEST_PREPARE set, and the binary is that verb, which looks for the
	// image's copy where QORY_TEST_PREPARE_SEED says when it is set.
	if os.Getenv("QORY_TEST_PREPARE") == "1" {
		if seed := os.Getenv("QORY_TEST_PREPARE_SEED"); seed != "" {
			cmd.SetPrepareSeed(seed)
		}
		root := cmd.Root()
		root.SetArgs([]string{"run", "prepare"})
		os.Exit(cmd.ExitCode(root.Execute()))
	}
	// A test that stops qory apiary login as a separate process starts this binary with
	// the address in QORY_TEST_APIARY_LOGIN.
	if address := os.Getenv("QORY_TEST_APIARY_LOGIN"); address != "" {
		root := cmd.Root()
		root.SetArgs([]string{"apiary", "login", address})
		os.Exit(cmd.ExitCode(root.Execute()))
	}
	// A test that stops qory apiary mcp as a separate process starts this binary with the
	// address in QORY_TEST_APIARY_MCP and the composed home in QORY_TEST_APIARY_MCP_HOME.
	if address := os.Getenv("QORY_TEST_APIARY_MCP"); address != "" {
		cmd.SetMemberHome(os.Getenv("QORY_TEST_APIARY_MCP_HOME"), 0)
		root := cmd.Root()
		root.SetArgs([]string{"apiary", "mcp", address})
		os.Exit(cmd.ExitCode(root.Execute()))
	}
	// A test that needs qory run agent-env as a separate process, since it replaces
	// the process with the launch, starts this binary with QORY_TEST_AGENT_ENV set and
	// the verb's arguments after --.
	if os.Getenv("QORY_TEST_AGENT_ENV") == "1" {
		root := cmd.Root()
		root.SetArgs(append([]string{"run", "agent-env"}, os.Args[slices.Index(os.Args, "--")+1:]...))
		os.Exit(cmd.ExitCode(root.Execute()))
	}
	// A test that needs qory run exec as a separate process, since it replaces the
	// process with the program or exits, starts this binary with QORY_TEST_EXEC set
	// and the verb's arguments after --.
	if os.Getenv("QORY_TEST_EXEC") == "1" {
		root := cmd.Root()
		root.SetArgs(append([]string{"run", "exec"}, os.Args[slices.Index(os.Args, "--")+1:]...))
		os.Exit(cmd.ExitCode(root.Execute()))
	}
	// A test that needs qory to read a run code with the process's descriptor 0 as stdin
	// starts this binary with QORY_TEST_RUN_CODE set and the --run-code-file after --.
	// The binary prints whether the code came from stdin, the error, and the state of
	// descriptor 3, and never the code.
	if os.Getenv("QORY_TEST_RUN_CODE") == "1" {
		fromStdin, err := cmd.GiveRunCode(os.Args[slices.Index(os.Args, "--")+1])
		state := "closed"
		if flags, ferr := unix.FcntlInt(3, unix.F_GETFD, 0); ferr == nil {
			state = "open"
			if flags&unix.FD_CLOEXEC != 0 {
				state = "close-on-exec"
			}
		}
		fmt.Printf("stdin=%t err=%v fd3=%s\n", fromStdin, err, state)
		os.Exit(0)
	}
	// A test that needs a request through a run's engine proxy, as the engine's pull
	// sends it, starts this binary with QORY_TEST_ENGINE_PULL set and, after --, the
	// proxy's URL with its password, the URL to request and the file to write the
	// results into.
	if os.Getenv("QORY_TEST_ENGINE_PULL") == "1" {
		args := os.Args[slices.Index(os.Args, "--")+1:]
		os.Exit(enginePull(args[0], args[1], args[2]))
	}
	// The child of TestForagerRunKeepsThePushCredentialOnThePushProxyAlone and of
	// TestForagerRunReadsTheBranchHeadWithTheReadCredential, which the test starts with its
	// marker and runs only that test, keeps the marker and the SSL_CERT_FILE of its parent
	// through the fixed environment below. The marker without that argument keeps nothing. A
	// child that finds its marker gone fails its test, see realSetup.
	certFile := os.Getenv("SSL_CERT_FILE")
	realMarkers := map[string]string{}
	for marker, name := range map[string]string{
		"QORY_TEST_REAL_PUSH": "TestForagerRunKeepsThePushCredentialOnThePushProxyAlone",
		"QORY_TEST_REAL_HEAD": "TestForagerRunReadsTheBranchHeadWithTheReadCredential",
	} {
		if slices.Contains(os.Args, "-test.run=^"+name+"$") {
			realMarkers[marker] = os.Getenv(marker)
		}
	}
	// The child of each test, or subtest, of a real walled Codex run that runRealCodexChild starts keeps
	// its setup, QORY_TEST_REAL_CODEX_CHILD, in the same way. Without it, the child starts
	// another child binary, which does the same, until the time runs out.
	realCodex := ""
	for _, name := range []string{"TestARealWalledCodexRunReachesTheModelThroughTheGateway", "TestARealWalledCodexRunsAHookOfEtcCodexTurnedOff",
		"TestARealWalledCodexRunsTheGuardHook", "TestARealWalledCodexRunsTheReportsGuardOfTheHarness"} {
		if slices.ContainsFunc(os.Args, func(arg string) bool {
			return arg == "-test.run=^"+name+"$" || strings.HasPrefix(arg, "-test.run=^"+name+"/")
		}) {
			realCodex = os.Getenv("QORY_TEST_REAL_CODEX_CHILD")
		}
	}
	cmd.ShortenSocketGrace(10 * time.Millisecond)
	// Forager joins no session of Claude Code without an installed folder, so the
	// program that such a test's launch names is copied into one.
	standIns, err := os.MkdirTemp("", "qory-stand-in-")
	if err != nil {
		panic(err)
	}
	if err := os.Chmod(standIns, 0o755); err != nil {
		panic(err)
	}
	cmd.SetInstallStandIn(standIns)
	cmd.RunGitSessionsOnHost()
	// No variable of the developer's shell but the fixed ones reaches a session spec.
	testenv.StartFromFixedEnvironment()
	for marker, value := range realMarkers {
		if value != "" {
			os.Setenv(marker, value)
			os.Setenv("SSL_CERT_FILE", certFile)
		}
	}
	if realCodex != "" {
		os.Setenv("QORY_TEST_REAL_CODEX_CHILD", realCodex)
	}
	code := m.Run()
	_ = os.RemoveAll(standIns)
	os.Exit(code)
}

// fixtures is the contract fixture directory, resolved from the working directory the test
// binary starts in, so a test can copy a fixture after it has changed directory.
var fixtures = fixtureDir()

func fixtureDir() string {
	dir, err := os.Getwd()
	if err != nil {
		panic(err)
	}
	return filepath.Join(dir, "..", "contracts", "harness", "v1", "fixtures")
}

// twoModulesStack is the two-modules fixture's document as a delivered stack, a
// qory-stack.yaml: the same modules, and no target, since a stack file carries none.
const twoModulesStack = `apiVersion: qory.dev/v1alpha1
modules:
  - name: core
    source: {path: modules/core}
  - name: nextjs
    source: {path: modules/nextjs}
`

// twoModuleEntries are the entries the two-modules fixture composes, kind/name to the module
// that provides each one.
var twoModuleEntries = map[string]string{
	"agents/reviewer":     "core",
	"commands/ship":       "core",
	"hooks/guard.sh":      "core",
	"mcp/db":              "core",
	"output-styles/terse": "core",
	"skills/e2e":          "nextjs",
	"skills/review":       "core",
	"skills/test":         "core",
}

// shellQuote is s as one word of a shell script.
func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// runTempFolders is the folders in [runtemp.Dir] whose names match pattern now, where a
// run makes its inputs folder and its git scratch repositories.
func runTempFolders(t *testing.T, pattern string) []string {
	t.Helper()
	dir, err := runtemp.Dir()
	if err != nil {
		t.Fatal(err)
	}
	found, err := filepath.Glob(filepath.Join(dir, pattern))
	if err != nil {
		t.Fatal(err)
	}
	return found
}

// emptyDir makes an empty directory the working directory, in an environment that reads
// nothing of the machine's own: HOME, Claude Code's configuration directory, the cache, configuration, state and data directories, git's
// global config and gh's config directory all point at temporary paths, git's system config is off, and colour
// is off. Nothing there names the person, so a command that greets one prints no name.
func emptyDir(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CACHE_HOME", filepath.Join(home, ".cache"))
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("XDG_STATE_HOME", filepath.Join(home, ".local", "state"))
	t.Setenv("XDG_DATA_HOME", filepath.Join(home, ".local", "share"))
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(home, ".gitconfig"))
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GH_CONFIG_DIR", filepath.Join(home, "gh"))
	t.Setenv("NO_COLOR", "1")
	// Claude Code's configuration directory, whose settings file a compose for claude
	// checks, is the one under the temporary HOME.
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	for _, name := range []string{"QORY_ACCESS_KEY_SECRET", "QORY_ACCESS_KEY_ID", "QORY_APIARY_PUBLIC_KEY", "QORY_SERVER_SECRET", "QORY_RUN_KEY"} {
		t.Setenv(name, "")
	}
	dir := tempDir(t)
	t.Chdir(dir)
	return dir
}

// newCheckout makes a git checkout in a temporary directory and makes it the working
// directory, in the environment [emptyDir] sets. The checkout carries its own identity and
// an origin remote, so no command reads the machine's git identity and the title of every
// command is the same in every run.
func newCheckout(t *testing.T) string {
	t.Helper()
	root := checkoutWithNoCommit(t)
	// A walled run that may write works in a copy of the commit at HEAD.
	runGit(t, root, "commit", "--quiet", "--allow-empty", "-m", "first")
	return root
}

// checkoutWithNoCommit is [newCheckout] before its first commit.
func checkoutWithNoCommit(t *testing.T) string {
	t.Helper()
	root := emptyDir(t)
	runGit(t, root, "init", "--quiet", "--initial-branch=main")
	runGit(t, root, "config", "user.name", "Tester")
	runGit(t, root, "config", "user.email", "tester@example.com")
	runGit(t, root, "remote", "add", "origin", "https://git.example.com/acme/app.git")
	return root
}

// runsDir is the folder in which qory run records the runs of the checkout at root:
// under the state directory, named after the checkout and the hash of its real path.
func runsDir(t *testing.T, root string) string {
	t.Helper()
	real, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte(real))
	return filepath.Join(os.Getenv("XDG_STATE_HOME"), "qory", "runs", filepath.Base(real)+"-"+hex.EncodeToString(sum[:])[:12])
}

// recorded is the ids of the runs recorded for the checkout at root, none when its
// folder does not exist.
func recorded(t *testing.T, root string) []string {
	t.Helper()
	entries, err := os.ReadDir(runsDir(t, root))
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	var ids []string
	for _, e := range entries {
		ids = append(ids, e.Name())
	}
	return ids
}

// lastExited is the last dev.qory.run.exited of rec, a record's lines, as
// "state/reason/exit code", or "none" when rec has none, an empty rec included. A line
// that is not JSON fails the test.
func lastExited(t *testing.T, rec []byte) string {
	t.Helper()
	end := "none"
	for _, line := range strings.Split(strings.TrimSpace(string(rec)), "\n") {
		if line == "" {
			continue
		}
		var ev struct {
			Type string `json:"type"`
			Data struct {
				State    string  `json:"state"`
				Reason   string  `json:"reason"`
				ExitCode float64 `json:"exit_code"`
			} `json:"data"`
		}
		if err := json.Unmarshal([]byte(line), &ev); err != nil {
			t.Fatalf("%s: %v", line, err)
		}
		if ev.Type == "dev.qory.run.exited" {
			end = fmt.Sprintf("%s/%s/%v", ev.Data.State, ev.Data.Reason, ev.Data.ExitCode)
		}
	}
	return end
}

// endsOf is how each run recorded for the checkout at root ended, in the order of its
// id: "state/reason/exit code" of its dev.qory.run.exited, such as "failed/no_session/-1"
// for a run whose session never started, or "none" for a record with no end.
func endsOf(t *testing.T, root string) []string {
	t.Helper()
	var ends []string
	for _, id := range recorded(t, root) {
		data, err := os.ReadFile(filepath.Join(runsDir(t, root), id, "events.jsonl"))
		if err != nil {
			t.Fatal(err)
		}
		end := "none"
		for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
			var ev struct {
				Type string `json:"type"`
				Data struct {
					State    string  `json:"state"`
					Reason   string  `json:"reason"`
					ExitCode float64 `json:"exit_code"`
				} `json:"data"`
			}
			if json.Unmarshal([]byte(line), &ev) == nil && ev.Type == "dev.qory.run.exited" {
				end = fmt.Sprintf("%s/%s/%v", ev.Data.State, ev.Data.Reason, ev.Data.ExitCode)
			}
		}
		ends = append(ends, end)
	}
	return ends
}

// repeated is n copies of s.
func repeated(s string, n int) []string {
	out := make([]string, n)
	for i := range out {
		out[i] = s
	}
	return out
}

// tempDir is a temporary directory with its symlinks resolved, so it reads the way git
// reports a checkout root.
func tempDir(t *testing.T) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

// shortTempDir is a temporary directory, removed after the test, whose path leaves room
// for a Unix socket's below it: t.TempDir's can be too long on macOS.
func shortTempDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "q")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	if dir, err = filepath.EvalSymlinks(dir); err != nil {
		t.Fatal(err)
	}
	return dir
}

func runGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	c := exec.Command("git", args...)
	c.Dir = dir
	if out, err := c.CombinedOutput(); err != nil {
		t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
}

// copyFixture copies one contract fixture into dir, without the expected output that the
// contract tests compare against.
func copyFixture(t *testing.T, name, dir string) {
	t.Helper()
	src := filepath.Join(fixtures, name)
	if out, err := exec.Command("cp", "-R", src+"/.", dir).CombinedOutput(); err != nil {
		t.Fatalf("copy %s: %v\n%s", name, err, out)
	}
	if err := os.RemoveAll(filepath.Join(dir, "expected")); err != nil {
		t.Fatal(err)
	}
	// A fixture holds its stack as a qory-stack.yaml, which at a checkout root is a
	// delivered stack that nothing can extend and is refused. The checkout gets the
	// document the way a repository holds its own stack, under harness in qory.yaml.
	file := filepath.Join(dir, "qory-stack.yaml")
	doc, err := os.ReadFile(file)
	if err != nil {
		return
	}
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	writeOwnStack(t, dir, string(doc))
}

// ownStack wraps a stack document as the qory.yaml of a repository holding its own stack:
// the document's apiVersion line stays at the top, and every other line moves under
// harness. The result has one harness: line, so [configure] can add keys to the section.
func ownStack(doc string) string {
	lines := strings.Split(strings.TrimSuffix(doc, "\n"), "\n")
	apiVersion := "apiVersion: qory.dev/v1alpha1"
	for _, line := range lines {
		if strings.HasPrefix(line, "apiVersion:") {
			apiVersion = line
		}
	}
	var b strings.Builder
	b.WriteString(apiVersion + "\nharness:\n")
	for _, line := range lines {
		if strings.HasPrefix(line, "apiVersion:") {
			continue
		}
		if line != "" {
			b.WriteString("  ")
		}
		b.WriteString(line + "\n")
	}
	return b.String()
}

// writeOwnStack writes the stack document as root's qory.yaml through [ownStack].
func writeOwnStack(t *testing.T, root, doc string) {
	t.Helper()
	writeFile(t, filepath.Join(root, "qory.yaml"), ownStack(doc))
}

// machineConfig writes the machine's qory.yaml, the one setup machine writes, under the
// configuration directory [emptyDir] set, with the lines given.
func machineConfig(t *testing.T, doc string) {
	t.Helper()
	writeFile(t, filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "qory", "qory.yaml"), "apiVersion: qory.dev/v1alpha1\n"+doc)
}

// configure adds keys to root's qory.yaml as [writeOwnStack] wrote it: harness lines go
// into the harness section, top lines at the end of the file, each written as given.
func configure(t *testing.T, root string, harness, top []string) {
	t.Helper()
	file := filepath.Join(root, "qory.yaml")
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	doc := string(data)
	if len(harness) > 0 {
		doc = strings.Replace(doc, "harness:\n", "harness:\n  "+strings.Join(harness, "\n  ")+"\n", 1)
	}
	for _, line := range top {
		doc += line + "\n"
	}
	writeFile(t, file, doc)
}

// run executes one qory command line and returns everything it printed. Output and errors
// go to one writer, the way a person reads them.
func run(t *testing.T, args ...string) (string, error) {
	t.Helper()
	var out output
	root := cmd.Root()
	root.SetArgs(args)
	root.SetOut(&out)
	root.SetErr(&out)
	err := root.Execute()
	return out.String(), err
}

// runIn is [run] with stdin, the command's standard input, which holds in.
func runIn(t *testing.T, in string, args ...string) (string, error) {
	t.Helper()
	var out output
	root := cmd.Root()
	root.SetArgs(args)
	root.SetIn(strings.NewReader(in))
	root.SetOut(&out)
	root.SetErr(&out)
	err := root.Execute()
	return out.String(), err
}

// runReading is [run] with stdin as the command's standard input.
func runReading(t *testing.T, stdin io.Reader, args ...string) (string, error) {
	t.Helper()
	var out output
	root := cmd.Root()
	root.SetArgs(args)
	root.SetIn(stdin)
	root.SetOut(&out)
	root.SetErr(&out)
	err := root.Execute()
	return out.String(), err
}

// output is a command's output, stdout and stderr together, which goroutines of the
// command, such as the gateway's reports and the runtime's copied output, write at once.
type output struct {
	mu sync.Mutex
	b  strings.Builder
}

// Write appends p to the output.
func (o *output) Write(p []byte) (int, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.b.Write(p)
}

// String is the output written so far.
func (o *output) String() string {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.b.String()
}

// wants fails the test for every string the output does not carry.
func wants(t *testing.T, out string, want ...string) {
	t.Helper()
	for _, w := range want {
		if !strings.Contains(out, w) {
			t.Errorf("output lacks %q:\n%s", w, out)
		}
	}
}

// lacks fails the test for every string the output carries.
func lacks(t *testing.T, out string, unwanted ...string) {
	t.Helper()
	for _, u := range unwanted {
		if strings.Contains(out, u) {
			t.Errorf("output carries %q and should not:\n%s", u, out)
		}
	}
}

// entryTable reads the entry rows of a printed table, kind/name to module. The rows of two
// columns whose first column names a kind and a name are the entries; a field row such as
// "home  .qory/harness" is not one.
func entryTable(out string) map[string]string {
	rows := map[string]string{}
	for _, line := range strings.Split(out, "\n") {
		f := strings.Fields(line)
		if len(f) == 2 && strings.Contains(f[0], "/") {
			rows[f[0]] = f[1]
		}
	}
	return rows
}

// fieldRows reads the printed rows, key to the values printed under it, in order. A field
// row and a table row read alike: two spaces of indent, the key, two or more spaces, the
// value. A value that holds several items keeps the two spaces between them.
func fieldRows(out string) map[string][]string {
	rows := map[string][]string{}
	for _, line := range strings.Split(out, "\n") {
		body, ok := strings.CutPrefix(line, "  ")
		if !ok || strings.HasPrefix(body, " ") {
			continue
		}
		key, rest, ok := strings.Cut(body, "  ")
		if !ok {
			continue
		}
		rows[key] = append(rows[key], strings.TrimSpace(rest))
	}
	return rows
}

// wantsRow fails the test when the key did not carry the value exactly once.
func wantsRow(t *testing.T, out, key, value string) {
	t.Helper()
	got := fieldRows(out)[key]
	if len(got) != 1 || got[0] != value {
		t.Errorf("row %q = %q, want [%q]:\n%s", key, got, value, out)
	}
}

// wantsNoRow fails when out prints a row named key.
func wantsNoRow(t *testing.T, out, key string) {
	t.Helper()
	if got := fieldRows(out)[key]; len(got) > 0 {
		t.Errorf("row %q = %q, want none:\n%s", key, got, out)
	}
}

// snapshot records the checkout tree: every path to its kind, a link to its target and a
// file to the digest of its content. The git directory is left out, because git writes
// there on its own. Links are read and not followed, so a snapshot never leaves the tree.
func snapshot(t *testing.T, root string) map[string]string {
	t.Helper()
	tree := map[string]string{}
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		if rel == ".git" {
			return fs.SkipDir
		}
		if rel == "." {
			return nil
		}
		switch {
		case d.Type()&fs.ModeSymlink != 0:
			target, err := os.Readlink(path)
			if err != nil {
				return err
			}
			tree[rel] = "link -> " + target
		case d.IsDir():
			tree[rel] = "dir"
		default:
			data, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			sum := sha256.Sum256(data)
			tree[rel] = "file " + hex.EncodeToString(sum[:8])
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return tree
}

// linkTarget is the target of a relative link in the checkout. It fails the test when the
// path is not a link, when the link is absolute, or when it does not resolve.
func linkTarget(t *testing.T, root, name string) string {
	t.Helper()
	path := filepath.Join(root, name)
	info, err := os.Lstat(path)
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	if info.Mode()&fs.ModeSymlink == 0 {
		t.Fatalf("%s is not a link", name)
	}
	target, err := os.Readlink(path)
	if err != nil {
		t.Fatal(err)
	}
	if filepath.IsAbs(target) {
		t.Errorf("%s links to %s, which is absolute", name, target)
	}
	if _, err := os.Stat(path); err != nil {
		t.Errorf("%s links to %s, which does not resolve: %v", name, target, err)
	}
	return target
}

// dirLinks checks that name is a real directory in the checkout holding a relative link
// per child named, each resolving into the home, and returns the link targets by child.
func dirLinks(t *testing.T, root, name string, children ...string) map[string]string {
	t.Helper()
	info, err := os.Lstat(filepath.Join(root, name))
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	if !info.IsDir() || info.Mode()&fs.ModeSymlink != 0 {
		t.Fatalf("%s is %s, want a real directory", name, info.Mode())
	}
	targets := map[string]string{}
	for _, c := range children {
		targets[c] = linkTarget(t, root, filepath.Join(name, c))
	}
	return targets
}

// gone fails the test when any of the paths still exists in the checkout.
func gone(t *testing.T, root string, names ...string) {
	t.Helper()
	for _, name := range names {
		if _, err := os.Lstat(filepath.Join(root, name)); err == nil {
			t.Errorf("%s is still there", name)
		}
	}
}
