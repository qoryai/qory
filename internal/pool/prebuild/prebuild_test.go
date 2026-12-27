package prebuild_test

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
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/qoryai/forager/accesskey"
	"github.com/qoryai/forager/session"
	"github.com/qoryai/forager/wall"
	"github.com/qoryai/integrations/contracts"
	"golang.org/x/sys/unix"

	"github.com/qoryai/qory/internal/again"
	"github.com/qoryai/qory/internal/pool/explore"
	"github.com/qoryai/qory/internal/pool/prebuild"
	devimage "github.com/qoryai/qory/internal/prebuild"
	"github.com/qoryai/qory/internal/preparation"
	"github.com/qoryai/qory/internal/proxygit"
	"github.com/qoryai/qory/internal/runtimelist"
	"github.com/qoryai/qory/internal/testenv"
)

// The fakes' script and reports are in the runs' configuration directory, the one
// place of the test's that their allow-listed environment names.
const (
	scriptFile = "fake.json"
	readyFile  = "ready"
	askedFile  = "asked"
)

// script is what the fakes do: the fetch, the join and the build, in this process, and
// docker, a program.
type script struct {
	// Join is the join's end: "" runs the step, "fail" fails before it starts. Result
	// is what is left of the step's result once it ran: "" as the step wrote it, "link" a
	// link to it, "large" a file of 1 MiB and one byte, "member" one with a member it
	// does not take, "elsewhere" one whose target image is under another name, "gone"
	// none, "fifo" a named pipe. Exit is the session's exit code, 0 unless set.
	Join   string
	Result string
	Exit   int
	// Fetch is the fetch's end: "" fetches, leaving Head and Commit in work/.git;
	// "fail" fails; "none" fetches nothing, as for a target that is not a repository on
	// the run's host; "block" waits for its context.
	Fetch string
	// NoSystem makes the run's host of its repositories "", as for a run configuration
	// that sets no QORY_RUN_SYSTEM.
	NoSystem bool
	// Head is what the fetch leaves in work/.git: "branch", a loose ref, "packed", a
	// packed ref, "detached", or "garbage"; Commit is the id it leaves.
	Head   string
	Commit string
	// Build is the build's end: "" builds, "none" finds no configuration, "fail"
	// fails, "refused" refuses, "limit" reaches its limit, "block" waits for its
	// context, "missing" finds no environment image in its registry, "unreachable"
	// reaches no registry for the environment image.
	Build string
	// EnvironmentImage is the run's environment image, "" for none.
	EnvironmentImage string
	// Push is docker push's exit status; Block "push" makes it wait for SIGTERM and
	// exit 1, and Block "manifest" makes docker buildx imagetools inspect wait so.
	Push  int
	Block string
	// Inspect is what docker image inspect prints.
	Inspect string
	// Manifests are what docker buildx imagetools inspect --raw prints of each digest:
	// the bytes of its manifest. A digest not in it is not found, and exits 1.
	Manifests map[string]string
	// Environment is the environment image the fake build keeps apart, "" for none,
	// and Base the base image it reports.
	Environment string
	Base        string
}

// report is what a fake saw, written to report-<step>.json.
type report struct {
	Env      []string
	Args     []string
	Dir      string
	FD3Pipe  bool
	Problems []string
}

// fd3Pipe reports whether descriptor 3 is open, a pipe, and inherited, as a key's would
// be: FD_CLOEXEC is clear on it. On macOS the Go runtime's kqueue is descriptor 3 of a
// fake, and reads as a pipe, but the runtime sets FD_CLOEXEC on it.
func fd3Pipe() bool {
	var st syscall.Stat_t
	if syscall.Fstat(3, &st) != nil || st.Mode&syscall.S_IFMT != syscall.S_IFIFO {
		return false
	}
	flags, err := unix.FcntlInt(3, unix.F_GETFD, 0)
	return err == nil && flags&unix.FD_CLOEXEC == 0
}

// TestMain runs the fakes when the test binary is started as git or docker, and otherwise
// the tests, from the environment of [testenv.FixedEnvironment]. A fake keeps the
// environment its starter set.
func TestMain(m *testing.M) {
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "init":
			os.Exit(fakeGit())
		case "push", "image", "buildx":
			os.Exit(fakeDocker(fd3Pipe()))
		}
	}
	testenv.StartFromFixedEnvironment()
	os.Exit(m.Run())
}

// fakeGit is git init --quiet <dir>: it makes <dir>/.git.
func fakeGit() int {
	if err := os.MkdirAll(filepath.Join(os.Args[len(os.Args)-1], ".git"), 0o700); err != nil {
		return 96
	}
	return 0
}

// stepOf is the step a fake docker's arguments are.
func stepOf(args []string) string {
	switch {
	case len(args) > 0 && args[0] == "push":
		return "push"
	case len(args) > 1 && args[0] == "image" && args[1] == "inspect":
		return "inspect"
	case len(args) > 1 && args[0] == "image" && args[1] == "rm":
		return "rm"
	case len(args) > 2 && args[0] == "buildx" && args[1] == "imagetools" && args[2] == "inspect":
		return "manifest"
	}
	return "unknown"
}

// readScript is the script in dir.
func readScript(dir string) (script, error) {
	var s script
	b, err := os.ReadFile(filepath.Join(dir, scriptFile))
	if err != nil {
		return s, err
	}
	return s, json.Unmarshal(b, &s)
}

// writeReport writes rep as the report of step in dir.
func writeReport(dir, step string, rep report) error {
	out, _ := json.Marshal(rep)
	return os.WriteFile(filepath.Join(dir, "report-"+step+".json"), out, 0o600)
}

// fakeDocker is docker push, docker image inspect or docker buildx imagetools inspect,
// as the script in $HOME sets it: the step's push gets HOME of the session, which the
// fake join sets to the runs' configuration directory. Each reference that docker
// buildx imagetools inspect is run with is appended to the file asked there.
func fakeDocker(fd3 bool) int {
	config := os.Getenv("HOME")
	s, err := readScript(config)
	if err != nil {
		return 90
	}
	step := stepOf(os.Args[1:])
	cwd, _ := os.Getwd()
	rep := report{Env: os.Environ(), Args: os.Args[1:], Dir: cwd, FD3Pipe: fd3}
	for _, a := range os.Args {
		if accesskey.ContainsSecret(a) {
			rep.Problems = append(rep.Problems, "an argument holds a secret")
		}
	}
	for _, kv := range rep.Env {
		if accesskey.ContainsSecret(kv) {
			rep.Problems = append(rep.Problems, "a variable holds a secret")
		}
	}
	code := 0
	switch step {
	case "push":
		code = s.Push
	case "inspect":
		fmt.Println(s.Inspect)
	case "manifest":
		ref := os.Args[len(os.Args)-1]
		f, err := os.OpenFile(filepath.Join(config, askedFile), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
		if err != nil {
			return 93
		}
		fmt.Fprintln(f, ref)
		f.Close()
		_, digest, _ := strings.Cut(ref, "@")
		if body, ok := s.Manifests[digest]; ok {
			fmt.Print(body)
		} else {
			fmt.Fprintf(os.Stderr, "ERROR: %s: not found\n", ref)
			code = 1
		}
	}
	if err := writeReport(config, step, rep); err != nil {
		return 92
	}
	// Each tag docker push ran with is appended to the file pushed, with the docker
	// configuration it got.
	if step == "push" {
		f, err := os.OpenFile(filepath.Join(config, "pushed"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
		if err != nil {
			return 92
		}
		fmt.Fprintln(f, os.Args[len(os.Args)-1])
		f.Close()
		b, _ := os.ReadFile(filepath.Join(os.Getenv("DOCKER_CONFIG"), "config.json"))
		os.WriteFile(filepath.Join(config, "push-config.json"), b, 0o600)
	}
	if step != "inspect" && step != "manifest" {
		fmt.Println(step, "says hello")
		fmt.Fprintln(os.Stderr, step, "warns")
	}
	if s.Block == step {
		c := make(chan os.Signal, 1)
		signal.Notify(c, syscall.SIGTERM)
		os.WriteFile(filepath.Join(config, readyFile), nil, 0o600)
		<-c
		return 1
	}
	return code
}

// writeHead leaves in git, a .git folder, what a fetch of commit leaves, as head says.
func writeHead(git, head, commit string) error {
	switch head {
	case "branch":
		if err := os.MkdirAll(filepath.Join(git, "refs", "heads"), 0o700); err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(git, "HEAD"), []byte("ref: refs/heads/main\n"), 0o600); err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(git, "refs", "heads", "main"), []byte(commit+"\n"), 0o600)
	case "packed":
		if err := os.WriteFile(filepath.Join(git, "HEAD"), []byte("ref: refs/heads/main\n"), 0o600); err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(git, "packed-refs"), []byte("# pack-refs with: peeled fully-peeled sorted \n"+commit+" refs/heads/main\n"), 0o600)
	case "detached":
		return os.WriteFile(filepath.Join(git, "HEAD"), []byte(commit+"\n"), 0o600)
	case "garbage":
		return os.WriteFile(filepath.Join(git, "HEAD"), []byte("not a head\n"), 0o600)
	}
	return nil
}

// sum is the SHA-256 of b, in hex.
func sum(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

// fakeProxy is the host proxy's URL that the fake run returns, with a password.
const fakeProxy = "http://qory:hostproxypassword@127.0.0.1:9"

// fakeRun is the open run the parts work with: it records the host proxy's start and
// the build's result Built was called with.
type fakeRun struct {
	e       *env
	proxies int
	// reported is each result Built was called with.
	reported []session.Built
}

func (r *fakeRun) Built(b session.Built) error {
	r.reported = append(r.reported, b)
	return r.e.reportErr
}

func (r *fakeRun) HostProxy() session.HostProxy {
	r.proxies++
	return session.HostProxy{ProxyURL: fakeProxy, CABundle: "/run/ca-bundle.pem"}
}

// Join is the fake join: it records the spec and runs the step in this process, as the
// qory helper behind the wall would.
func (r *fakeRun) Join(ctx context.Context, spec session.SessionSpec) (*session.Result, error) {
	return r.e.join(ctx, spec)
}

// stepEnv is the environment the fake join gives the step: what the wall gives a
// session, HOME at the runs' configuration directory, where the fakes' script is, and
// variables the push takes none of. Its proxies have a password, [proxyPassword]: one
// that the push gets without it, and one with an @ that is not a URL with a user, which
// the push does not get.
func (e *env) stepEnv() []string {
	return []string{
		"PATH=/usr/bin:/bin", "HOME=" + e.settings.RunConfig, "HTTPS_PROXY=http://qory:" + proxyPassword + "@10.0.0.1:3128",
		"http_proxy=http:/qory:" + proxyPassword + "@10.0.0.1:3128", "NO_PROXY=localhost", "SSL_CERT_FILE=/qory/ca-bundle.pem",
		"DOCKER_CONFIG=/run/qory/docker", "QORY_NOT_PASSED=1",
	}
}

// proxyPassword is the password of the proxies of [env.stepEnv].
const proxyPassword = "pr0xy-pa55word-of-the-run"

// join records spec, then runs the step its arguments select, in this process, with
// the fake build and docker, and leaves its result as the script's Result has it.
func (e *env) join(ctx context.Context, spec session.SessionSpec) (*session.Result, error) {
	e.mu.Lock()
	e.joins = append(e.joins, spec)
	e.mu.Unlock()
	if e.script.Join == "fail" {
		return nil, errors.New("the image prebuild of the wall could not start")
	}
	if len(spec.Args) < len(prebuild.StepArgs) || !slices.Equal(spec.Args[:len(prebuild.StepArgs)], prebuild.StepArgs) {
		return nil, fmt.Errorf("the session's arguments %q are not the step's", spec.Args)
	}
	st, err := prebuild.ParseStep(spec.Args[len(prebuild.StepArgs):])
	if err != nil {
		return nil, err
	}
	docker := e.docker
	if docker == "" {
		docker = os.Args[0]
	}
	stepErr := prebuild.RunStep(ctx, st, prebuild.StepSettings{
		Dir: spec.Dir, Env: e.stepEnv(), Docker: docker, Build: e.build, Out: spec.Stdout, Log: spec.Stderr, Grace: time.Second,
	})
	code := e.script.Exit
	if stepErr != nil && code == 0 {
		code = 1
	}
	result := filepath.Join(st.Out, prebuild.ResultFile)
	switch e.script.Result {
	case "link":
		os.Rename(result, result+".real")
		os.Symlink(result+".real", result)
	case "large":
		os.WriteFile(result, bytes.Repeat([]byte(" "), 1<<20+1), 0o600)
	case "member":
		os.WriteFile(result, []byte(`{"error":"x","more":1}`), 0o600)
	case "elsewhere":
		b, _ := os.ReadFile(result)
		os.WriteFile(result, bytes.ReplaceAll(b, []byte(`"name":"`+testDestination+`"`), []byte(`"name":"localhost:5001/elsewhere"`)), 0o600)
	case "gone":
		os.Remove(result)
	case "fifo":
		os.Remove(result)
		syscall.Mkfifo(result, 0o600)
	}
	return &session.Result{ExitCode: code}, nil
}

func (r *fakeRun) System() string {
	if r.e.script.NoSystem {
		return ""
	}
	return "github.com"
}

// fetch is the fake fetch, in this process.
func (e *env) fetch(ctx context.Context, dir string, base []string, getenv func(string) string, at preparation.Target, p proxygit.Proxy, out io.Writer) (bool, error) {
	e.mu.Lock()
	e.fetched = append(e.fetched, fetched{dir: dir, base: base, system: getenv("QORY_RUN_SYSTEM"), list: getenv("QORY_RUN_REPOSITORIES"), at: at, proxy: p})
	e.mu.Unlock()
	if err := writeReport(e.settings.RunConfig, "fetch", report{Args: []string{"fetch"}}); err != nil {
		return false, err
	}
	switch e.script.Fetch {
	case "fail":
		return false, errors.New("qory run: add a credential for github.com that reads acme/shop to the run configuration, then run again. The fetch of acme/shop through the run's gateway failed: fatal: could not read from " + p.URL)
	case "none":
		return false, nil
	case "block":
		e.ready()
		<-ctx.Done()
		return false, errors.New("qory run: git fetch was stopped")
	}
	if err := writeHead(filepath.Join(dir, ".git"), e.script.Head, e.script.Commit); err != nil {
		return false, err
	}
	fmt.Fprintln(out, "qory run: fetched acme/shop at 8c9d0e1f2a3b in 0.1s")
	return true, nil
}

// build is the fake build, in this process.
func (e *env) build(ctx context.Context, o devimage.Options) (devimage.Result, error) {
	e.mu.Lock()
	e.built = append(e.built, o)
	e.mu.Unlock()
	if err := writeReport(e.settings.RunConfig, "build", report{Env: o.Env, Args: []string{"build"}}); err != nil {
		return devimage.Result{}, err
	}
	fmt.Fprintln(o.Out, "build: built "+o.Tag+" in 1.0s: 123 B")
	fmt.Fprintln(o.Log, "build warns")
	switch e.script.Build {
	case "none":
		return devimage.Result{}, devimage.ErrNoConfiguration
	case "fail":
		return devimage.Result{}, errors.New("devcontainer build did not build the image: exit 1")
	case "commands":
		return devimage.Result{}, &devimage.CauseError{Cause: devimage.CauseCommandsFailed, Err: errors.New("devcontainer build did not build the image: exit code: 3")}
	case "configrefused":
		return devimage.Result{}, &devimage.CauseError{Cause: devimage.CauseConfigRefused, Err: &devimage.RefusedError{Err: errors.New(".devcontainer/devcontainer.json sets dockerComposeFile")}}
	case "refused":
		return devimage.Result{}, &devimage.RefusedError{Err: errors.New("set wall.user to uid:gid, two numbers, neither of them 0")}
	case "limit":
		return devimage.Result{}, devimage.ErrLimit
	case "toobig":
		return devimage.Result{}, &devimage.RefusedError{Err: tooLargeError{testTooBig}}
	case "missing":
		return devimage.Result{}, pullError{why: "Error response from daemon: manifest for r.example/env:1 not found: manifest unknown: manifest unknown", missing: true}
	case "unreachable":
		return devimage.Result{}, pullError{why: `Error response from daemon: Get "https://r.example/v2/": dial tcp: lookup r.example: no such host`}
	case "block":
		e.ready()
		<-ctx.Done()
		return devimage.Result{}, devimage.ErrStopped
	}
	return devimage.Result{Target: o.Tag, Environment: e.script.Environment, Base: e.script.Base}, nil
}

// testTooBig is the build's refusal of an image over the run's largest size, as
// internal/prebuild writes it.
const testTooBig = "The repository's image is over the limit for an environment image.\n  The image is 5.0 GB (5000000001 bytes).\n  The limit is 5.0 GB (5000000000 bytes). The image is removed."

// pullError is the fake build's failed pull of the environment image, as the build
// returns it: [devimage.ErrImageMissing] when missing is set.
type pullError struct {
	why     string
	missing bool
}

// Error is the build's text of the pull.
func (e pullError) Error() string {
	return "check that the Docker engine reaches the registry of r.example/env:1: docker pull exited with an error: " + e.why
}

// Is reports whether target is [devimage.ErrImageMissing], for a missing image.
func (e pullError) Is(target error) bool { return e.missing && target == devimage.ErrImageMissing }

// tooLargeError is the build's text of an image over the limit, as [devimage.ErrImageTooLarge].
type tooLargeError struct{ text string }

// Error is the build's text.
func (e tooLargeError) Error() string { return e.text }

// Is reports whether target is [devimage.ErrImageTooLarge].
func (e tooLargeError) Is(target error) bool { return target == devimage.ErrImageTooLarge }

// ready marks that a fake waits for its context.
func (e *env) ready() {
	os.WriteFile(filepath.Join(e.settings.RunConfig, readyFile), nil, 0o600)
}

// fetched is what the fake fetch was given.
type fetched struct {
	dir, system, list string
	at                preparation.Target
	base              []string
	proxy             proxygit.Proxy
}

// testKey is a run key's shape, with no meaning.
const testKey = "qrk_eyJ0ZXN0IjoidGhlIHByZWJ1aWxkIGxhdW5jaGVyIn0.c2lnbmF0dXJlLW9mLW5vdGhpbmc"

// testRunID is a run id.
const testRunID = "0191f2a4-3c5e-7b8d-9e0f-1a2b3c4d5e6f"

// testCommit is the commit the fake fetch leaves.
const testCommit = "8c9d0e1f2a3b4c5d6e7f8091a2b3c4d5e6f70819"

// testEnvironmentRef is the build's environment_ref.
const testEnvironmentRef = "3f2a1b0c9d8e"

// testDestination and testEnvironmentDestination are the run's image_destination and
// environment_destination.
const (
	testDestination            = "localhost:5001/targets/0123456789abcdef"
	testEnvironmentDestination = "localhost:5001/environments/0123456789abcdef"
)

// testTag and testEnvironmentTag are the tags of the target image and of the
// environment image.
const (
	testTag            = testDestination + ":" + testRunID
	testEnvironmentTag = testEnvironmentDestination + ":" + testRunID
)

// testBase is a base image the build reports.
const testBase = "registry.example.com/base@sha256:2222222222222222222222222222222222222222222222222222222222222222"

// put makes docker buildx imagetools inspect --raw print body for its digest, or for
// digest when that is set, and returns the digest it prints body for.
func (e *env) put(body, digest string) string {
	if digest == "" {
		digest = "sha256:" + sum([]byte(body))
	}
	if e.script.Manifests == nil {
		e.script.Manifests = map[string]string{}
	}
	e.script.Manifests[digest] = body
	return digest
}

// asked is each reference docker buildx imagetools inspect ran with, in order.
func (e *env) asked(t *testing.T) []string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(e.settings.RunConfig, askedFile))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	return strings.Fields(string(b))
}

// manifestOf is an image manifest whose config and layers have the sizes given.
func manifestOf(mediaType string, config int64, layers ...int64) string {
	var ls []string
	for i, l := range layers {
		ls = append(ls, fmt.Sprintf(`{"mediaType":"application/vnd.oci.image.layer.v1.tar+gzip","digest":"sha256:%064d","size":%d}`, i+1, l))
	}
	mt := ""
	if mediaType != "" {
		mt = `"mediaType":"` + mediaType + `",`
	}
	return `{"schemaVersion":2,` + mt + `"config":{"mediaType":"application/vnd.oci.image.config.v1+json","digest":"sha256:` + strings.Repeat("c", 64) + `","size":` + fmt.Sprint(config) + `},"layers":[` + strings.Join(ls, ",") + `]}`
}

// env is one build's directories, fakes and log.
type env struct {
	settings  prebuild.Settings
	home      string
	elsewhere string
	script    script
	mu        sync.Mutex
	logs      []string
	// reportErr is what the fake run's Built returns.
	reportErr error
	// run is the open run of the build, fetched what the fetch was given, and built the
	// build's options.
	run     *fakeRun
	fetched []fetched
	built   []devimage.Options
	// joins are the join's specs.
	joins []session.SessionSpec
	// largest is the run's LargestImageBytes, 0 for none.
	largest int64
	// moduleEnv is the run's ModuleEnv, nil for none.
	moduleEnv []string
	// runtimes are the run's Runtimes, nil for none.
	runtimes []runtimelist.Runtime
	// docker is the step's StepSettings.Docker; "" is this test program, the fake docker.
	docker string
	// changed takes the run's environment places away after the commit's read, as qory
	// run does for a build whose environment definition changed after Qory Apiary listed
	// it.
	changed bool
}

func (e *env) log(line string) { e.mu.Lock(); e.logs = append(e.logs, line); e.mu.Unlock() }

func (e *env) lines() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return slices.Clone(e.logs)
}

// newEnv is a build's directories, with HOME at one of them, and a script whose
// digest is that of an image manifest of 100 + 20 + 3 bytes, which docker buildx
// imagetools inspect prints: a run that succeeds. The program's environment holds what
// no command may get.
func newEnv(t *testing.T) *env {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	e := &env{home: filepath.Join(root, "home"), elsewhere: filepath.Join(root, "elsewhere")}
	e.settings = prebuild.Settings{
		State: filepath.Join(root, "state"), RunConfig: filepath.Join(root, "runconfig"),
		User: "1000:1000", Exec: []string{"/qory/qory", "run", "exec"}, Limits: wall.Limits{CPUs: "2", PIDs: 512},
		Git: os.Args[0], Log: e.log,
	}
	e.settings.Fetch = e.fetch
	for _, d := range []string{e.home, e.settings.RunConfig} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("HOME", e.home)
	t.Setenv("QORY_RUN_KEY", testKey)
	t.Setenv("QORY_ACCESS_KEY_SECRET", "qak_notakey")
	t.Setenv("ANTHROPIC_API_KEY", "sk-test")
	t.Setenv("XDG_STATE_HOME", e.elsewhere)
	e.script = script{Head: "branch", Commit: testCommit}
	digest := e.put(manifestOf("application/vnd.oci.image.manifest.v1+json", 100, 20, 3), "")
	e.inspect(digest, "linux", "arm64", "")
	return e
}

// inspect makes docker image inspect name the image in the registry by digest, of the
// platform given, under the image_destination and the environment_destination alike.
func (e *env) inspect(digest, os, arch, variant string) {
	b, _ := json.Marshal(map[string]any{
		"repo_digests": []string{"elsewhere.example.com/other@sha256:" + strings.Repeat("e", 64), testDestination + "@" + digest, testEnvironmentDestination + "@" + digest},
		"os":           os, "architecture": arch, "variant": variant,
	})
	e.script.Inspect = string(b)
}

// buildEnd is what a build through the parts came to: the build folder, the
// dev.qory.run.built it wrote, and the end code of a failure, "" for none.
type buildEnd struct {
	Dir   string
	Image session.Built
	Code  contracts.EndCode
}

// launch runs the build of the test's run through its parts, and cancels ctx once a
// fake waits when stop is set.
func (e *env) launch(t *testing.T, stop bool) (buildEnd, error) {
	t.Helper()
	return e.launchIn(t, context.Background(), stop)
}

// launchIn is launch with a ctx under parent.
func (e *env) launchIn(t *testing.T, parent context.Context, stop bool) (buildEnd, error) {
	t.Helper()
	b, _ := json.Marshal(e.script)
	if err := os.WriteFile(filepath.Join(e.settings.RunConfig, scriptFile), b, 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	if stop {
		go func() {
			deadline := time.Now().Add(30 * time.Second)
			for time.Now().Before(deadline) {
				if _, err := os.Stat(filepath.Join(e.settings.RunConfig, readyFile)); err == nil {
					break
				}
				time.Sleep(20 * time.Millisecond)
			}
			cancel()
		}()
	}
	run := testRun(e.script.EnvironmentImage)
	run.LargestImageBytes, run.ModuleEnv, run.Runtimes = e.largest, e.moduleEnv, e.runtimes
	return e.buildParts(ctx, run)
}

// buildParts runs the parts in the order a caller runs them, on the fake open run: the checks
// of the places, the build folder under the pool's runs folder, the fetch through the
// run's host proxy, the commit, the step's session, its result and the report. As qory
// run has it, a failure of the folder, the fetch or the commit has the end code
// target_fetch_failed, a target that is not a repository and a failure of the session or
// the report build_platform_failed, and a failure of the build the code of its result.
func (e *env) buildParts(ctx context.Context, r prebuild.Run) (res buildEnd, err error) {
	res.Code = contracts.EndCodeBuildPlatformFailed
	if err := prebuild.CheckPlaces(placesOf(r)); err != nil {
		return res, err
	}
	fetchFailed := func(err error) (buildEnd, error) {
		if ctx.Err() == nil && !prebuild.NotRepository(err) {
			res.Code = contracts.EndCodeTargetFetchFailed
		}
		return res, err
	}
	parent := explore.RunsDir(e.settings.State)
	if err := os.MkdirAll(parent, 0o700); err != nil {
		return fetchFailed(err)
	}
	if res.Dir, err = e.settings.MakeDir(ctx, parent, r.RunID); err != nil {
		return fetchFailed(err)
	}
	e.run = &fakeRun{e: e}
	work, state := filepath.Join(res.Dir, "work"), filepath.Join(res.Dir, "state")
	if err := e.settings.FetchHead(ctx, e.run.HostProxy(), e.run.System(), r, work, state); err != nil {
		return fetchFailed(err)
	}
	commit, err := prebuild.Commit(work)
	if err != nil {
		return fetchFailed(err)
	}
	if e.changed {
		r.EnvironmentDestination, r.EnvironmentImage = "", ""
	}
	joined, err := e.settings.JoinBuild(ctx, e.run, r, res.Dir)
	if err != nil {
		return res, err
	}
	b, code, err := prebuild.ReadBuild(ctx, r, res.Dir, joined)
	if err != nil {
		res.Code = code
		return res, err
	}
	b.Commit, b.EnvironmentRef = commit, testEnvironmentRef
	res.Image = b
	if err := prebuild.Report(e.run, b); err != nil {
		return res, err
	}
	res.Code = ""
	return res, nil
}

// testRun is the test's run: with the environment_destination, or with
// environment_image envImage when that is set.
func testRun(envImage string) prebuild.Run {
	target := &contracts.Target{Collection: "repositories", Address: &contracts.TargetAddress{System: "github.com", Path: "acme/shop"}}
	r := prebuild.Run{RunID: testRunID, Target: target, ImageDestination: testDestination, EnvironmentImage: envImage}
	if envImage == "" {
		r.EnvironmentDestination = testEnvironmentDestination
	}
	return r
}

// tags is each tag in the file pushed, in order.
func (e *env) tags(t *testing.T, name string) []string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(e.settings.RunConfig, name))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		t.Fatal(err)
	}
	return strings.Fields(string(b))
}

// reported is what the fake run's Built was called with.
func (e *env) reported() []session.Built {
	if e.run == nil {
		return nil
	}
	return e.run.reported
}

// report is a fake's report of the step, ok false when it did not run.
func (e *env) report(t *testing.T, step string) (report, bool) {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(e.settings.RunConfig, "report-"+step+".json"))
	if err != nil {
		return report{}, false
	}
	var r report
	if err := json.Unmarshal(b, &r); err != nil {
		t.Fatal(err)
	}
	return r, true
}

// steps is the steps that ran, in the order of the pipeline.
func (e *env) steps(t *testing.T) []string {
	var ran []string
	for _, s := range []string{"fetch", "build", "push", "inspect", "manifest"} {
		if _, ok := e.report(t, s); ok {
			ran = append(ran, s)
		}
	}
	return ran
}

// noLeak fails when the key, what starts a secret or the host proxy's password is in a
// log line, in err, in a command's arguments or environment, or in a file under the
// build's directories, and when a command wrote under this process's HOME or
// XDG_STATE_HOME.
func (e *env) noLeak(t *testing.T, err error) {
	t.Helper()
	texts := e.lines()
	if err != nil {
		texts = append(texts, err.Error())
	}
	for _, step := range []string{"fetch", "build", "push", "inspect", "manifest"} {
		if r, ok := e.report(t, step); ok {
			texts = append(append(texts, r.Args...), r.Env...)
			for _, p := range r.Problems {
				t.Errorf("%s: %s", step, p)
			}
			if r.FD3Pipe {
				t.Errorf("%s got a descriptor 3", step)
			}
		}
	}
	for _, s := range texts {
		if strings.Contains(s, testKey[4:24]) || accesskey.ContainsSecret(s) || strings.Contains(s, "hostproxypassword") {
			t.Errorf("a secret is in %q", s)
		}
	}
	for _, dir := range []string{filepath.Join(e.home, ".local", "state"), e.elsewhere} {
		if _, err := os.Lstat(dir); !os.IsNotExist(err) {
			t.Errorf("%s is there: %v", dir, err)
		}
	}
	for _, dir := range []string{e.settings.State, e.settings.RunConfig, e.home} {
		filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
			// A result the step left as a named pipe stays in the build folder: no read of it.
			if err != nil || !d.Type().IsRegular() {
				return nil
			}
			b, err := os.ReadFile(path)
			if err != nil {
				t.Errorf("%s: %v", path, err)
				return nil
			}
			if bytes.Contains(b, []byte(testKey[4:24])) || accesskey.ContainsSecret(string(b)) {
				t.Errorf("a secret is in the file %s", path)
			}
			return nil
		})
	}
}

// testEnvImage is a run's environment image, by digest.
const testEnvImage = "r.example/env@sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

// TestBuildRows follows each end of a build through its parts: whether it failed, the
// steps that ran, the end code of the failure, and whether Built was called.
func TestBuildRows(t *testing.T) {
	all := []string{"fetch", "build", "push", "inspect", "manifest"}
	noManifest := []string{"fetch", "build", "push", "inspect"}
	built := []string{"fetch", "build"}
	const (
		failed    = contracts.EndCodeBuildPlatformFailed
		fetch     = contracts.EndCodeTargetFetchFailed
		noConfig  = contracts.EndCodeBuildConfigMissing
		badConfig = contracts.EndCodeBuildConfigRefused
		commands  = contracts.EndCodeBuildCommandsFailed
		missing   = contracts.EndCodeEnvironmentImageMissing
		tooLarge  = contracts.EndCodePrebuiltImageTooLarge
	)
	for _, c := range []struct {
		name     string
		edit     func(*env)
		stop     bool
		failed   bool
		steps    []string
		code     contracts.EndCode
		reported bool
	}{
		{"succeeded", func(*env) {}, false, false, all, "", true},
		{"fetch failed", func(e *env) { e.script.Fetch = "fail" }, false, true, []string{"fetch"}, fetch, false},
		{"target not a repository", func(e *env) { e.script.Fetch = "none" }, false, true, []string{"fetch"}, failed, false},
		{"no commit", func(e *env) { e.script.Head = "garbage" }, false, true, []string{"fetch"}, fetch, false},
		{"packed ref", func(e *env) { e.script.Head = "packed" }, false, false, all, "", true},
		{"no configuration", func(e *env) { e.script.Build = "none" }, false, true, built, noConfig, false},
		{"configuration refused", func(e *env) { e.script.Build = "configrefused" }, false, true, built, badConfig, false},
		{"commands failed", func(e *env) { e.script.Build = "commands" }, false, true, built, commands, false},
		{"build failed with no cause", func(e *env) { e.script.Build = "fail" }, false, true, built, failed, false},
		{"build refused", func(e *env) { e.script.Build = "refused" }, false, true, built, failed, false},
		{"build at its time limit", func(e *env) { e.script.Build = "limit" }, false, true, built, failed, false},
		{"image over the limit", func(e *env) { e.largest, e.script.Build = 5000000000, "toobig" }, false, true, built, tooLarge, false},
		{"built from an environment image", func(e *env) { e.script.EnvironmentImage = testEnvImage }, false, false, all, "", true},
		{"environment image not in its registry", func(e *env) { e.script.EnvironmentImage, e.script.Build = testEnvImage, "missing" }, false, true, built, missing, false},
		{"environment image's registry unreachable", func(e *env) { e.script.EnvironmentImage, e.script.Build = testEnvImage, "unreachable" }, false, true, built, failed, false},
		{"stopped during the build from an environment image", func(e *env) { e.script.EnvironmentImage, e.script.Build = testEnvImage, "block" }, true, true, built, failed, false},
		{"push failed", func(e *env) { e.script.Push = 1 }, false, true, []string{"fetch", "build", "push"}, failed, false},
		{"no digest in the registry", func(e *env) {
			e.script.Inspect = `{"repo_digests":["elsewhere.example.com/x@sha256:` + strings.Repeat("e", 64) + `"],"os":"linux","architecture":"arm64","variant":""}`
		}, false, true, noManifest, failed, false},
		{"digest not of the shape", func(e *env) { e.inspect("sha256:ABC", "linux", "arm64", "") }, false, true, noManifest, failed, false},
		{"manifest not in the registry", func(e *env) { e.inspect("sha256:"+strings.Repeat("0", 64), "linux", "arm64", "") }, false, true, all, failed, false},
		{"manifest's bytes not of its digest", func(e *env) {
			d := e.put(manifestOf("", 1, 1), "sha256:"+strings.Repeat("a", 64))
			e.inspect(d, "linux", "arm64", "")
		}, false, true, all, failed, false},
		{"built refused", func(e *env) { e.reportErr = errors.New("write the build's result once per run") }, false, true, all, failed, true},
		{"stopped during the fetch", func(e *env) { e.script.Fetch = "block" }, true, true, []string{"fetch"}, failed, false},
		{"stopped during the build", func(e *env) { e.script.Build = "block" }, true, true, built, failed, false},
		{"stopped during the push", func(e *env) { e.script.Block = "push" }, true, true, []string{"fetch", "build", "push"}, failed, false},
		{"join failed", func(e *env) { e.script.Join = "fail" }, false, true, []string{"fetch"}, failed, false},
		{"result is a link", func(e *env) { e.script.Result = "link" }, false, true, all, failed, false},
		{"result too large", func(e *env) { e.script.Result = "large" }, false, true, all, failed, false},
		{"result with another member", func(e *env) { e.script.Result = "member" }, false, true, all, failed, false},
		{"result for another place", func(e *env) { e.script.Result = "elsewhere" }, false, true, all, failed, false},
		{"no result", func(e *env) { e.script.Result = "gone" }, false, true, all, failed, false},
		{"result is a named pipe", func(e *env) { e.script.Result = "fifo" }, false, true, all, failed, false},
		{"session exited 3", func(e *env) { e.script.Exit = 3 }, false, true, all, failed, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newEnv(t)
			c.edit(e)
			res, err := e.launch(t, c.stop)
			if (err != nil) != c.failed {
				t.Errorf("err %v, want failed %v", err, c.failed)
			}
			if got := e.steps(t); !slices.Equal(got, c.steps) {
				t.Errorf("steps %q, want %q", got, c.steps)
			}
			if res.Code != c.code {
				t.Errorf("the end code is %q, want %q", res.Code, c.code)
			}
			if e.script.EnvironmentImage != "" && (len(e.built) != 1 || e.built[0].EnvironmentImage != testEnvImage) {
				t.Errorf("the build was given %+v", e.built)
			}
			if got := len(e.reported()); got != map[bool]int{true: 1}[c.reported] {
				t.Errorf("Built called %d times, want %v", got, c.reported)
			}
			e.noLeak(t, err)
		})
	}
}

// TestFetchHeadErrors gives the error of each failed fetch without qory run's prefix,
// its fix first, and with the host proxy's password hidden. A target that is not a
// repository, or a run with no host for its repositories, is [prebuild.NotRepository] and
// ends with build_platform_failed; a failed fetch is not, and ends with
// target_fetch_failed.
func TestFetchHeadErrors(t *testing.T) {
	for _, c := range []struct {
		edit func(*env)
		want string
	}{
		{func(e *env) { e.script.Fetch = "none" }, "build: The run's target is not a repository, so the build did not start\n  The target has no address on github.com, the host of the run's repositories, and the build builds a repository."},
		{func(e *env) { e.script.Fetch, e.script.NoSystem = "none", true }, "build: The run's target is not a repository, so the build did not start\n  The run has no host for its repositories, and the build builds a repository."},
	} {
		e := newEnv(t)
		c.edit(e)
		res, err := e.launch(t, false)
		if err == nil || err.Error() != c.want {
			t.Errorf("%v, want %q", err, c.want)
		}
		if !prebuild.NotRepository(err) || res.Code != contracts.EndCodeBuildPlatformFailed {
			t.Errorf("%v: not a repository %t, end code %q", err, prebuild.NotRepository(err), res.Code)
		}
	}
	e := newEnv(t)
	e.script.Fetch = "fail"
	res, err := e.launch(t, false)
	if err == nil || !strings.HasPrefix(err.Error(), "add a credential for github.com that reads acme/shop") {
		t.Errorf("%v, want the fetch's line without its prefix", err)
	}
	if prebuild.NotRepository(err) || res.Code != contracts.EndCodeTargetFetchFailed {
		t.Errorf("%v: not a repository %t, end code %q", err, prebuild.NotRepository(err), res.Code)
	}
	e.noLeak(t, err)
}

func TestBuildDigestNotOfTheShape(t *testing.T) {
	for _, d := range []string{"sha256:ABC", "sha256:" + strings.Repeat("a", 63) + "/x", "sha512:" + strings.Repeat("a", 64)} {
		e := newEnv(t)
		e.inspect(d, "linux", "arm64", "")
		res, err := e.launch(t, false)
		if err == nil || res.Code != contracts.EndCodeBuildPlatformFailed {
			t.Errorf("%s: end code %q, err %v", d, res.Code, err)
		}
		if got := e.asked(t); len(got) != 0 {
			t.Errorf("%s: docker buildx imagetools inspect ran with %q", d, got)
		}
	}
	e := newEnv(t)
	e.script.Inspect = `{"repo_digests":["elsewhere.example.com/x@sha256:` + strings.Repeat("e", 64) + `"],"os":"linux","architecture":"arm64","variant":""}`
	if _, err := e.launch(t, false); err == nil || err.Error() != "check docker push's lines behind the wall: docker image inspect lists no digest of the pushed image in the registry" {
		t.Errorf("no digest: %v", err)
	}
}

// TestHostProgramsByNameAreFoundOnTheCleanedPATH finds git, when Git is not set, on the
// PATH every command gets: with an empty file of that name in an entry in the runs folder
// alone, none is found, the build fails with exec's error at that program's step, and
// no later step runs. No docker runs on this machine.
func TestHostProgramsByNameAreFoundOnTheCleanedPATH(t *testing.T) {
	for _, c := range []struct {
		name, want string
		edit       func(*prebuild.Settings)
		ran        []string
	}{
		{"git", "git init: ", func(s *prebuild.Settings) { s.Git = "" }, nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newEnv(t)
			c.edit(&e.settings)
			hostbin := filepath.Join(explore.RunsDir(e.settings.State), "hostbin")
			if err := os.MkdirAll(hostbin, 0o700); err != nil {
				t.Fatal(err)
			}
			for _, n := range []string{"git", "docker"} {
				if err := os.WriteFile(filepath.Join(hostbin, n), nil, 0o700); err != nil {
					t.Fatal(err)
				}
			}
			t.Setenv("PATH", hostbin)
			_, err := e.launch(t, false)
			if !errors.Is(err, exec.ErrNotFound) || !strings.HasPrefix(err.Error(), c.want) {
				t.Errorf("%v, want exec.ErrNotFound after %q", err, c.want)
			}
			for _, step := range []string{"fetch", "build", "push", "inspect", "manifest"} {
				if _, ran := e.report(t, step); ran != slices.Contains(c.ran, step) {
					t.Errorf("%s ran %v", step, ran)
				}
			}
		})
	}
}

// TestTheFetchRunsNoGitFromTheRunsFolder runs the fetch of [preparation.RunPrebuild] with a
// git in an entry of the runs folder first on the pool's PATH, where a walled run could
// write it: that git does not run, because the fetch's git starts from the environment
// of the pool's commands, and the fetch through the closed proxy port fails after
// git on the cleaned PATH ran.
func TestTheFetchRunsNoGitFromTheRunsFolder(t *testing.T) {
	defer func(d time.Duration) { again.Limit = d }(again.Limit)
	again.Limit = 0
	git, err := exec.LookPath("git")
	if err != nil {
		t.Skip("no git on this machine")
	}
	e := newEnv(t)
	e.settings.Fetch, e.settings.Git = nil, ""
	hostbin := filepath.Join(explore.RunsDir(e.settings.State), "hostbin")
	if err := os.MkdirAll(hostbin, 0o700); err != nil {
		t.Fatal(err)
	}
	ran := filepath.Join(e.home, "planted-git-ran")
	planted := "#!/bin/sh\necho ran >> '" + ran + "'\nexec '" + git + "' \"$@\"\n"
	if err := os.WriteFile(filepath.Join(hostbin, "git"), []byte(planted), 0o700); err != nil {
		t.Fatal(err)
	}
	sep := string(os.PathListSeparator)
	t.Setenv("PATH", strings.Join([]string{hostbin, filepath.Dir(git), "/usr/bin", "/bin"}, sep))
	// The fetch's hold on work is in the records of walled runs under the pool's
	// XDG_STATE_HOME.
	t.Setenv("XDG_STATE_HOME", filepath.Join(e.home, "pool-state"))
	_, err = e.launch(t, false)
	if _, statErr := os.Stat(ran); statErr == nil {
		t.Error("the git in the runs folder ran")
	}
	if err == nil || len(e.built) != 0 {
		t.Fatalf("%v: want the fetch through the closed proxy port to fail", err)
	}
	// The run code of the run is used, so its work item is taken in again.
	if !strings.Contains(err.Error(), ", then take the work item in again in Qory Apiary: the fetch of ") || !strings.HasSuffix(err.Error(), "; the code is used") {
		t.Errorf("the line is %q", err)
	}
	if !strings.Contains(err.Error(), "acme/shop") {
		t.Errorf("%v, want the fetch's line for acme/shop", err)
	}
	e.noLeak(t, err)
}

// TestBuildCommands runs the fetch in this process, and the step through the fake
// join: the fetch goes into work through the run's host proxy with the allowed
// environment, and a PATH that has no entry in the pool's runs folder; one session joins,
// with the helper's step as its command, work as its folder, out writable, and no
// variable, model key or environment of this machine's; the step builds walled and
// pushes with a docker configuration that has no login, the proxies without their user
// name and password, and none of the variables of the session that the push does not
// take.
func TestBuildCommands(t *testing.T) {
	t.Setenv("DOCKER_CONTEXT", "orbstack")
	t.Setenv("CI", "true")
	e := newEnv(t)
	runs := explore.RunsDir(e.settings.State)
	sep := string(os.PathListSeparator)
	t.Setenv("PATH", strings.Join([]string{filepath.Join(runs, testRunID, "work"), "/usr/bin", "", "bin", e.settings.State + "/pool/x/../runs", "/bin"}, sep))
	res, err := e.launch(t, false)
	if err != nil {
		t.Fatal(err)
	}
	dir := explore.Dir(e.settings.State, testRunID)
	work, state, out := filepath.Join(dir, "work"), filepath.Join(dir, "state"), filepath.Join(dir, "out")
	tag := testTag
	digest := "sha256:" + sum([]byte(manifestOf("application/vnd.oci.image.manifest.v1+json", 100, 20, 3)))
	// The fetch takes the documents' target alone, and no getenv value lists a repository.
	if len(e.fetched) != 1 || e.fetched[0].dir != work || e.fetched[0].system != "github.com" || e.fetched[0].list != "" ||
		e.fetched[0].at.System != "github.com" || e.fetched[0].at.Path != "acme/shop" || e.fetched[0].at.Reads != nil ||
		e.fetched[0].proxy.URL != fakeProxy || e.fetched[0].proxy.CABundle != "/run/ca-bundle.pem" || e.run.proxies != 1 {
		t.Errorf("the fetch was given %+v", e.fetched)
	}
	for _, kv := range e.fetched[0].base {
		n := kv[:strings.IndexByte(kv, '=')]
		if !slices.Contains([]string{"PATH", "HOME", "TMPDIR", "LANG", "DOCKER_HOST", "DOCKER_CONTEXT", "XDG_CONFIG_HOME", "XDG_STATE_HOME"}, n) {
			t.Errorf("the fetch got %s", n)
		}
	}
	for _, want := range []string{"XDG_CONFIG_HOME=" + e.settings.RunConfig, "XDG_STATE_HOME=" + state, "PATH=/usr/bin" + sep + "/bin"} {
		if !slices.Contains(e.fetched[0].base, want) {
			t.Errorf("the fetch's environment has no %s: %q", want, e.fetched[0].base)
		}
	}
	if len(e.joins) != 1 {
		t.Fatalf("joined %d times", len(e.joins))
	}
	j := e.joins[0]
	wantArgs := append(slices.Clone(prebuild.StepArgs), "--out", out, "--run-id", testRunID, "--image-destination", testDestination,
		"--environment-destination", testEnvironmentDestination, "--user", "1000:1000")
	if j.Command != "/qory/qory" || !slices.Equal(j.Args, wantArgs) || j.Dir != work || j.Runtime != nil {
		t.Errorf("the session runs %s %q in %s, runtime %v", j.Command, j.Args, j.Dir, j.Runtime)
	}
	if !slices.Equal(j.Mounts, []wall.Mount{{Path: out}}) || !slices.Equal(j.Written, []string{work, out}) ||
		!slices.Equal(j.Exec, e.settings.Exec) || j.Limits != e.settings.Limits ||
		!slices.Equal(j.ForagerFiles, []string{filepath.Join(e.settings.RunConfig, "qory")}) {
		t.Errorf("the session's mounts %+v, written %q, exec %q, limits %+v, forager files %q", j.Mounts, j.Written, j.Exec, j.Limits, j.ForagerFiles)
	}
	// The session is the run's build join, and gets nothing of this machine's or the
	// run's: an empty environment, no variable, no launch values and no model key, which
	// a bare runtime behind a wall does not take; Forager leaves the server's variables
	// out of a build session. It may take the build's limit and the time of its push.
	if !j.Build || j.Env == nil || len(j.Env) != 0 || !reflect.DeepEqual(j.Variables, session.Variables{}) || j.Timeout != prebuild.JoinLimit ||
		j.LaunchFixed != nil || j.LaunchDefaults != nil || j.ModelProviderCredentialName != "" || j.HarnessHome != "" || len(j.Harness) != 0 || len(j.Setup) != 0 || j.Interactive {
		t.Errorf("the session got build %v, env %q, variables %+v, launch %q %q, model key %v, harness %q %v, setup %v", j.Build, j.Env, j.Variables, j.LaunchFixed, j.LaunchDefaults, j.ModelProviderCredentialName != "", j.HarnessHome, j.Harness, j.Setup)
	}
	if len(e.built) != 1 {
		t.Fatalf("built %d times", len(e.built))
	}
	o := e.built[0]
	if o.Repository != work || o.User != "1000:1000" || o.Tag != tag || o.Helper != "/qory/qory" || !slices.Equal(o.SeedArgs, []string{"run", "seed"}) ||
		o.EnvironmentTag != testEnvironmentTag || o.EnvironmentImage != "" || !o.Walled || !slices.Equal(o.Env, e.stepEnv()) {
		t.Errorf("the build's options %+v", o)
	}
	for _, c := range []struct {
		step string
		args []string
	}{
		{"push", []string{"push", tag}},
		{"inspect", []string{"image", "inspect", "--format", `{"repo_digests":{{json .RepoDigests}},"os":{{json .Os}},"architecture":{{json .Architecture}},"variant":{{json .Variant}}}`, tag}},
		{"manifest", []string{"buildx", "imagetools", "inspect", "--raw", testDestination + "@" + digest}},
	} {
		r, ok := e.report(t, c.step)
		if !ok {
			t.Errorf("%s did not run", c.step)
			continue
		}
		if !slices.Equal(r.Args, c.args) {
			t.Errorf("%s's arguments\n%q\nwant\n%q", c.step, r.Args, c.args)
		}
		if strings.HasPrefix(r.Dir, dir) || strings.HasPrefix(r.Dir, e.settings.RunConfig) {
			t.Errorf("%s ran in %s", c.step, r.Dir)
		}
		// Each docker command gets the proxy without its user name and password.
		if !slices.Contains(r.Env, "HTTPS_PROXY=http://10.0.0.1:3128") || !slices.Contains(r.Env, "NO_PROXY=localhost") {
			t.Errorf("%s did not get the proxies", c.step)
		}
		var config string
		for _, kv := range r.Env {
			n, v, _ := strings.Cut(kv, "=")
			if !slices.Contains([]string{"PATH", "HOME", "HTTPS_PROXY", "NO_PROXY", "SSL_CERT_FILE", "DOCKER_CONFIG"}, n) {
				t.Errorf("%s got %s", c.step, n)
			}
			if strings.Contains(v, proxyPassword) || strings.Contains(v, "qory:") {
				t.Errorf("%s got the proxy's password in %s", c.step, n)
			}
			if n == "DOCKER_CONFIG" {
				config = v
			}
		}
		if config == "" || config == "/run/qory/docker" || filepath.Base(config) != filepath.Base(r.Dir) {
			t.Errorf("%s's docker configuration is %q, in %s", c.step, config, r.Dir)
		}
		if _, err := os.Stat(config); !os.IsNotExist(err) {
			t.Errorf("%s's docker configuration is left: %v", c.step, err)
		}
	}
	if b, err := os.ReadFile(filepath.Join(e.settings.RunConfig, "push-config.json")); err != nil || string(b) != "{}" {
		t.Errorf("docker push read the configuration %q, %v; want one with no login", b, err)
	}
	want := session.Built{Image: testDestination + "@" + digest, Size: 123, EnvironmentRef: testEnvironmentRef, Commit: testCommit}
	if res.Image != want || !slices.Equal(e.reported(), []session.Built{want}) {
		t.Errorf("image %+v, reported %+v, want %+v", res.Image, e.reported(), want)
	}
	if got := e.tags(t, "pushed"); !slices.Equal(got, []string{tag}) {
		t.Errorf("docker push pushed %q, want the target image alone, since the build kept no environment image", got)
	}
	if got := e.asked(t); !slices.Equal(got, []string{testDestination + "@" + digest}) {
		t.Errorf("docker buildx imagetools inspect ran with %q", got)
	}
	lines := e.lines()
	for _, want := range []string{"fetched acme/shop at 8c9d0e1f2a3b in 0.1s", "build: built " + tag + " in 1.0s: 123 B", "build warns", "push warns"} {
		if !slices.Contains(lines, want) {
			t.Errorf("no log line %q in %q", want, lines)
		}
	}
	e.noLeak(t, err)
}

// TestBuildPushesTheEnvironmentImage is a build that keeps an environment image apart,
// tagged <environment_destination>:<run_id>: the build pushes it, then the target image
// at <image_destination>:<run_id>, writes dev.qory.run.built with both by digest and the
// base image.
func TestBuildPushesTheEnvironmentImage(t *testing.T) {
	e := newEnv(t)
	e.script.Environment, e.script.Base = testEnvironmentTag, testBase
	if _, err := e.launch(t, false); err != nil {
		t.Fatal(err)
	}
	if got := e.tags(t, "pushed"); !slices.Equal(got, []string{testEnvironmentTag, testTag}) {
		t.Errorf("docker push pushed %q, want the environment image, then the target image", got)
	}
	digest := "sha256:" + sum([]byte(manifestOf("application/vnd.oci.image.manifest.v1+json", 100, 20, 3)))
	want := session.Built{
		Image: testDestination + "@" + digest, Size: 123, Commit: testCommit, EnvironmentRef: testEnvironmentRef,
		EnvironmentImage: testEnvironmentDestination + "@" + digest, Base: testBase,
	}
	if !slices.Equal(e.reported(), []session.Built{want}) {
		t.Errorf("Built with %+v, want %+v", e.reported(), want)
	}
}

// TestBuildFromAnEnvironmentImagePushesNoEnvironmentImage is a run with
// environment_image: the build starts from it with no environment tag, pushes the target image alone, and dev.qory.run.built has environment_image as the
// run set it.
func TestBuildFromAnEnvironmentImagePushesNoEnvironmentImage(t *testing.T) {
	e := newEnv(t)
	e.script.EnvironmentImage = testEnvImage
	if _, err := e.launch(t, false); err != nil {
		t.Fatal(err)
	}
	if len(e.built) != 1 || e.built[0].EnvironmentImage != testEnvImage || e.built[0].EnvironmentTag != "" || e.built[0].NoEnvironment || e.built[0].Tag != testTag {
		t.Errorf("the build was given %+v", e.built)
	}
	if got := e.tags(t, "pushed"); !slices.Equal(got, []string{testTag}) {
		t.Errorf("docker push pushed %q, want the target image alone", got)
	}
	if r := e.reported(); len(r) != 1 || r[0].EnvironmentImage != testEnvImage || r[0].Base != "" {
		t.Errorf("Built with %+v", r)
	}
}

// TestBuildWithAChangedDefinitionKeepsNoEnvironmentImage is a run that gets neither
// environment place, as one whose environment definition changed after Qory Apiary
// listed it: the step takes it, the build gets no environment tag and no environment
// image, the step pushes the target image alone though the build kept an environment
// image apart, and dev.qory.run.built has no environment image. The build is told to
// keep no environment image. An environment image
// missing from its registry is then build_platform_failed.
func TestBuildWithAChangedDefinitionKeepsNoEnvironmentImage(t *testing.T) {
	for name, envImage := range map[string]string{"environment destination": "", "environment image": testEnvImage} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			e.changed = true
			e.script.EnvironmentImage, e.script.Environment = envImage, testEnvironmentTag
			if _, err := e.launch(t, false); err != nil {
				t.Fatal(err)
			}
			if len(e.built) != 1 || e.built[0].EnvironmentImage != "" || e.built[0].EnvironmentTag != "" || !e.built[0].NoEnvironment || e.built[0].Tag != testTag {
				t.Errorf("the build was given %+v", e.built)
			}
			if got := e.tags(t, "pushed"); !slices.Equal(got, []string{testTag}) {
				t.Errorf("docker push pushed %q, want the target image alone", got)
			}
			if r := e.reported(); len(r) != 1 || r[0].EnvironmentImage != "" || r[0].Image == "" {
				t.Errorf("Built with %+v", r)
			}
		})
	}
	t.Run("environment image missing", func(t *testing.T) {
		e := newEnv(t)
		e.changed = true
		e.script.EnvironmentImage, e.script.Build = testEnvImage, "missing"
		res, err := e.launch(t, false)
		if err == nil || res.Code != contracts.EndCodeBuildPlatformFailed || len(e.reported()) != 0 {
			t.Errorf("%v, end code %q, reported %+v", err, res.Code, e.reported())
		}
	})
}

// TestBuildEnvironmentPushFails is a push of the environment image that fails: the
// target image is not pushed, nothing is reported, and the end code is
// build_platform_failed.
func TestBuildEnvironmentPushFails(t *testing.T) {
	e := newEnv(t)
	e.script.Environment, e.script.Push = testEnvironmentTag, 1
	res, err := e.launch(t, false)
	if err == nil || err.Error() != "check docker push's lines behind the wall, and that the run's egress reaches the registry: docker push exited 1" {
		t.Errorf("%v, want docker push's exit", err)
	}
	if got := e.tags(t, "pushed"); !slices.Equal(got, []string{testEnvironmentTag}) {
		t.Errorf("docker push pushed %q", got)
	}
	if len(e.reported()) != 0 || res.Code != contracts.EndCodeBuildPlatformFailed {
		t.Errorf("reported %+v, end code %q", e.reported(), res.Code)
	}
	e.noLeak(t, err)
}

// TestBuildWithoutConfiguration is a repository with no development container
// configuration: the build's line, through the step and its result, is the fix after
// build: , nothing is pushed or reported, and the end code is build_config_missing.
func TestBuildWithoutConfiguration(t *testing.T) {
	e := newEnv(t)
	e.script.Build = "none"
	res, err := e.launch(t, false)
	const want = "build: add a development container configuration, such as .devcontainer/devcontainer.json, to the target's default branch: the build found none"
	if err == nil || err.Error() != want {
		t.Errorf("%v, want %q", err, want)
	}
	if !prebuild.WroteError(err) {
		t.Errorf("%v is not the error the step wrote to its result", err)
	}
	if got := e.tags(t, "pushed"); len(got) != 0 {
		t.Errorf("docker push pushed %q", got)
	}
	if len(e.reported()) != 0 || res.Code != contracts.EndCodeBuildConfigMissing {
		t.Errorf("reported %+v, end code %q", e.reported(), res.Code)
	}
	e.noLeak(t, err)
}

// TestBuildPushNotStarted is a step whose docker does not exist: docker push does not
// start, nothing is pushed or reported, and the error starts with the fix, the image of
// wall.prebuild_image.
func TestBuildPushNotStarted(t *testing.T) {
	e := newEnv(t)
	e.docker = filepath.Join(t.TempDir(), "docker")
	res, err := e.launch(t, false)
	const want = "check that the image of wall.prebuild_image has docker on its PATH: docker push could not be started: "
	if err == nil || !strings.HasPrefix(err.Error(), want) {
		t.Errorf("%v, want it to start with %q", err, want)
	}
	if len(e.reported()) != 0 || res.Code != contracts.EndCodeBuildPlatformFailed {
		t.Errorf("reported %+v, end code %q", e.reported(), res.Code)
	}
	e.noLeak(t, err)
}

// TestBuildImageInspectNotRead is a docker image inspect of the pushed image whose
// output is not one image, or lists two digests of it under its name: the store fails
// with the fix, docker in the image of wall.prebuild_image, and nothing is reported.
func TestBuildImageInspectNotRead(t *testing.T) {
	two, _ := json.Marshal(map[string]any{
		"repo_digests": []string{testDestination + "@sha256:" + strings.Repeat("a", 64), testDestination + "@sha256:" + strings.Repeat("b", 64)},
		"os":           "linux", "architecture": "arm64",
	})
	for _, c := range []struct{ name, inspect, want string }{
		{"not JSON", "not an image", "check docker in the image of wall.prebuild_image: docker image inspect printed no image that qory reads"},
		{"two digests", string(two), "check docker in the image of wall.prebuild_image: docker image inspect lists two digests of the image in the registry"},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newEnv(t)
			e.script.Inspect = c.inspect
			res, err := e.launch(t, false)
			if err == nil || err.Error() != c.want {
				t.Errorf("%v, want %q", err, c.want)
			}
			if len(e.reported()) != 0 || res.Code != contracts.EndCodeBuildPlatformFailed {
				t.Errorf("reported %+v, end code %q", e.reported(), res.Code)
			}
			e.noLeak(t, err)
		})
	}
}

func TestBuildIndex(t *testing.T) {
	const oci, index = "application/vnd.oci.image.manifest.v1+json", "application/vnd.oci.image.index.v1+json"
	for _, c := range []struct {
		name    string
		entries func(e *env) []string
		variant string
		size    int64
	}{
		{"one image and its attestation", func(e *env) []string {
			img := e.put(manifestOf(oci, 10, 5), "")
			att := e.put(manifestOf(oci, 1, 1), "")
			return []string{
				`{"mediaType":"` + oci + `","digest":"` + img + `","size":1,"platform":{"os":"linux","architecture":"arm64","variant":"v8"}}`,
				`{"mediaType":"` + oci + `","digest":"` + att + `","size":1,"platform":{"os":"unknown","architecture":"unknown"},"annotations":{"vnd.docker.reference.type":"attestation-manifest"}}`,
			}
		}, "", 15},
		{"the platform's image among two", func(e *env) []string {
			amd := e.put(manifestOf(oci, 30, 30), "")
			arm := e.put(manifestOf(oci, 7, 7), "")
			return []string{
				`{"mediaType":"` + oci + `","digest":"` + amd + `","size":1,"platform":{"os":"linux","architecture":"amd64"}}`,
				`{"mediaType":"` + oci + `","digest":"` + arm + `","size":1,"platform":{"os":"linux","architecture":"arm64","variant":"v8"}}`,
			}
		}, "v8", 14},
		{"the platform's image among two, no variant", func(e *env) []string {
			amd := e.put(manifestOf(oci, 30, 30), "")
			arm := e.put(manifestOf(oci, 8, 8), "")
			return []string{
				`{"mediaType":"` + oci + `","digest":"` + amd + `","size":1,"platform":{"os":"linux","architecture":"amd64"}}`,
				`{"mediaType":"` + oci + `","digest":"` + arm + `","size":1,"platform":{"os":"linux","architecture":"arm64"}}`,
			}
		}, "", 16},
		{"an attestation of the platform", func(e *env) []string {
			att := e.put(manifestOf(oci, 1, 1), "")
			return []string{`{"mediaType":"` + oci + `","digest":"` + att + `","size":1,"platform":{"os":"linux","architecture":"arm64"},"annotations":{"vnd.docker.reference.type":"attestation-manifest"}}`}
		}, "", 0},
		{"two of the platform", func(e *env) []string {
			a := e.put(manifestOf(oci, 1, 2), "")
			b := e.put(manifestOf(oci, 3, 4), "")
			return []string{
				`{"mediaType":"` + oci + `","digest":"` + a + `","size":1,"platform":{"os":"linux","architecture":"arm64"}}`,
				`{"mediaType":"` + oci + `","digest":"` + b + `","size":1,"platform":{"os":"linux","architecture":"arm64"}}`,
			}
		}, "", 0},
		{"another variant", func(e *env) []string {
			a := e.put(manifestOf(oci, 1, 2), "")
			return []string{`{"mediaType":"` + oci + `","digest":"` + a + `","size":1,"platform":{"os":"linux","architecture":"arm64","variant":"v7"}}`}
		}, "v8", 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newEnv(t)
			idx := e.put(`{"schemaVersion":2,"mediaType":"`+index+`","manifests":[`+strings.Join(c.entries(e), ",")+`]}`, "")
			e.inspect(idx, "linux", "arm64", c.variant)
			res, err := e.launch(t, false)
			if c.size == 0 {
				if err == nil || res.Code != contracts.EndCodeBuildPlatformFailed {
					t.Errorf("end code %q, err %v", res.Code, err)
				}
				return
			}
			if err != nil || res.Image.Size != c.size || res.Image.Image != testDestination+"@"+idx {
				t.Errorf("image %+v, err %v; want size %d of the index's digest", res.Image, err, c.size)
			}
			if got := e.asked(t); len(got) != 2 || got[0] != testDestination+"@"+idx {
				t.Errorf("docker buildx imagetools inspect ran with %q; want the index, then its manifest", got)
			}
		})
	}
}

// TestBuildNoMediaType reads a manifest and an index that have no media type, as the
// OCI image specification allows: one that lists manifests is an index, any other an
// image's manifest.
func TestBuildNoMediaType(t *testing.T) {
	e := newEnv(t)
	e.inspect(e.put(manifestOf("", 4, 5, 6), ""), "linux", "arm64", "")
	if res, err := e.launch(t, false); err != nil || res.Image.Size != 15 {
		t.Errorf("a manifest: size %d, err %v; want 15", res.Image.Size, err)
	}
	e = newEnv(t)
	img := e.put(manifestOf("", 2, 3), "")
	idx := e.put(`{"schemaVersion":2,"manifests":[{"mediaType":"application/vnd.oci.image.manifest.v1+json","digest":"`+img+`","size":1,"platform":{"os":"linux","architecture":"arm64"}}]}`, "")
	e.inspect(idx, "linux", "arm64", "")
	if res, err := e.launch(t, false); err != nil || res.Image.Size != 5 {
		t.Errorf("an index: size %d, err %v; want 5", res.Image.Size, err)
	}
}

// TestBuildStoppedDuringTheManifestRead stops the pool program while docker buildx
// imagetools inspect runs, by a cancel and by the end of the build's deadline: the
// error is a stop during the push, not a fix for docker, and nothing is reported.
func TestBuildStoppedDuringTheManifestRead(t *testing.T) {
	for _, c := range []struct {
		name string
		stop bool
		ctx  func() (context.Context, context.CancelFunc)
	}{
		{"cancelled", true, func() (context.Context, context.CancelFunc) { return context.WithCancel(context.Background()) }},
		{"deadline", false, func() (context.Context, context.CancelFunc) {
			return context.WithTimeout(context.Background(), 5*time.Second)
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newEnv(t)
			e.script.Block = "manifest"
			ctx, cancel := c.ctx()
			defer cancel()
			_, err := e.launchIn(t, ctx, c.stop)
			if err == nil || !strings.HasPrefix(err.Error(), "start the run again with a new run code: the run was cancelled during the push: ") {
				t.Errorf("%v, want the stop during the push", err)
			}
			if len(e.reported()) != 0 {
				t.Errorf("reported %+v", e.reported())
			}
			if got := e.asked(t); len(got) != 1 {
				t.Errorf("docker buildx imagetools inspect ran with %q; want one read", got)
			}
			e.noLeak(t, err)
		})
	}
}

// TestBuildManifestReadAtItsTimeLimit fails the store when docker buildx imagetools
// inspect runs past the read's time limit, while the build goes on: the error starts
// with its fix, then the limit.
func TestBuildManifestReadAtItsTimeLimit(t *testing.T) {
	defer prebuild.SetManifestTimeout(200 * time.Millisecond)()
	e := newEnv(t)
	e.script.Block = "manifest"
	_, err := e.launch(t, false)
	want := "check that the image of wall.prebuild_image has docker buildx and that the run's egress reaches the registry localhost:5001: docker buildx imagetools inspect --raw of the pushed image failed: it ran past its time limit of 200ms"
	if err == nil || err.Error() != want {
		t.Errorf("%v, want %q", err, want)
	}
	e.noLeak(t, err)
}

// TestBuildManifestNotRead fails the store when docker buildx imagetools inspect
// exits 1: the error starts with its fix, then the registry's host and how the command
// ended, and docker's error line is in the log.
func TestBuildManifestNotRead(t *testing.T) {
	e := newEnv(t)
	missing := "sha256:" + strings.Repeat("0", 64)
	e.inspect(missing, "linux", "arm64", "")
	_, err := e.launch(t, false)
	want := "check that the image of wall.prebuild_image has docker buildx and that the run's egress reaches the registry localhost:5001: docker buildx imagetools inspect --raw of the pushed image failed: exit status 1"
	if err == nil || err.Error() != want {
		t.Errorf("%v, want %q", err, want)
	}
	if len(e.reported()) != 0 {
		t.Errorf("reported %+v", e.reported())
	}
	line := "ERROR: " + testDestination + "@" + missing + ": not found"
	if !slices.Contains(e.lines(), line) {
		t.Errorf("no log line %q in %q", line, e.lines())
	}
	e.noLeak(t, err)
}

// TestBuildRefused is a run whose run id or places the parts refuse before anything is
// fetched: no build folder is made and no step runs.
func TestBuildRefused(t *testing.T) {
	for _, c := range []struct {
		name string
		edit func(*prebuild.Run)
	}{
		{"run id", func(r *prebuild.Run) { r.RunID = "../escape" }},
		{"image destination with a tag", func(r *prebuild.Run) { r.ImageDestination += ":1" }},
		{"image destination with no host", func(r *prebuild.Run) { r.ImageDestination = "qory/env" }},
		{"no image destination", func(r *prebuild.Run) { r.ImageDestination = "" }},
		{"environment destination with a digest", func(r *prebuild.Run) { r.EnvironmentDestination = testEnvImage }},
		{"both environment members", func(r *prebuild.Run) { r.EnvironmentImage = testEnvImage }},
		{"neither environment member", func(r *prebuild.Run) { r.EnvironmentDestination = "" }},
		{"environment image by tag", func(r *prebuild.Run) {
			r.EnvironmentDestination, r.EnvironmentImage = "", "r.example/env:1"
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newEnv(t)
			b, _ := json.Marshal(e.script)
			os.WriteFile(filepath.Join(e.settings.RunConfig, scriptFile), b, 0o600)
			r := testRun("")
			c.edit(&r)
			res, err := e.buildParts(context.Background(), r)
			if err == nil {
				t.Fatal("built")
			}
			if res.Dir != "" || e.run != nil {
				t.Errorf("result %+v, run %v", res, e.run != nil)
			}
			if entries, _ := os.ReadDir(explore.RunsDir(e.settings.State)); len(entries) != 0 {
				t.Errorf("the runs folder has %d entries", len(entries))
			}
			if got := e.steps(t); len(got) != 0 {
				t.Errorf("steps %q ran", got)
			}
			e.noLeak(t, err)
		})
	}
}

// TestCheckPlacesRefuses gives the error of places at the registry that no build takes,
// its fix first.
func TestCheckPlacesRefuses(t *testing.T) {
	const (
		notAPlace = "ask Qory Apiary's instance admin: the run's %s is not a place at a registry, a host and a path of at most 255 characters with no tag and no digest"
		upper     = "ask Qory Apiary's instance admin: the run's %s has upper-case letters, and qory writes images to dev.qory.run.built by lower-case references alone"
		secret    = "ask Qory Apiary's instance admin: the run's %s contains qak_, qrk_, qecr_, qecn_, qecp_, qecg_, qeci_, qecd_ or qecm_, which start a secret, and qory writes no image with them to dev.qory.run.built"
		notPinned = "ask Qory Apiary's instance admin: the run's environment_image is not an image pinned by digest, NAME@sha256: and 64 hexadecimal digits with no tag, NAME at most 255 characters"
	)
	digest := "@sha256:" + strings.Repeat("a", 64)
	fromImage := func(image string) func(*prebuild.Run) {
		return func(r *prebuild.Run) { r.EnvironmentDestination, r.EnvironmentImage = "", image }
	}
	for _, c := range []struct {
		name string
		edit func(*prebuild.Run)
		want string
	}{
		{"no registry host", func(r *prebuild.Run) { r.ImageDestination = "qory/env" }, fmt.Sprintf(notAPlace, "image_destination")},
		{"a tag", func(r *prebuild.Run) { r.EnvironmentDestination += ":1" }, fmt.Sprintf(notAPlace, "environment_destination")},
		{"too long", func(r *prebuild.Run) { r.ImageDestination = "registry.example.com/" + strings.Repeat("a", 240) }, fmt.Sprintf(notAPlace, "image_destination")},
		{"upper-case host", func(r *prebuild.Run) { r.ImageDestination = "Registry.Example.com/targets/x" }, fmt.Sprintf(upper, "image_destination")},
		{"upper-case path", func(r *prebuild.Run) { r.EnvironmentDestination = "registry.example.com/Environments/x" }, fmt.Sprintf(upper, "environment_destination")},
		{"qak_", func(r *prebuild.Run) { r.ImageDestination = "registry.example.com/qak_x" }, fmt.Sprintf(secret, "image_destination")},
		{"qecr_", func(r *prebuild.Run) { r.EnvironmentDestination = "registry.example.com/qecr_x" }, fmt.Sprintf(secret, "environment_destination")},
		{"both", func(r *prebuild.Run) { r.EnvironmentImage = testEnvImage }, "ask Qory Apiary's instance admin: the run has both or neither of environment_destination and environment_image, and a build takes one"},
		{"environment image by tag", fromImage("r.example/env:1"), notPinned},
		{"environment image with tag and digest", fromImage("r.example/env:1" + digest), notPinned},
		{"environment image upper-case host", fromImage("Registry.example.com/env" + digest), fmt.Sprintf(upper, "environment_image")},
		{"environment image qrk_", fromImage("registry.example.com/qrk_env" + digest), fmt.Sprintf(secret, "environment_image")},
		{"QeCn_", func(r *prebuild.Run) { r.ImageDestination = "registry.example.com/QeCn_x" }, fmt.Sprintf(secret, "image_destination")},
		{"qECP_", func(r *prebuild.Run) { r.EnvironmentDestination = "registry.example.com/qECP_x" }, fmt.Sprintf(secret, "environment_destination")},
		{"environment image QecG_", fromImage("registry.example.com/QecG_env" + digest), fmt.Sprintf(secret, "environment_image")},
		{"qEcI_", func(r *prebuild.Run) { r.ImageDestination = "registry.example.com/qEcI_x" }, fmt.Sprintf(secret, "image_destination")},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := testRun("")
			c.edit(&r)
			if err := prebuild.CheckPlaces(placesOf(r)); err == nil || err.Error() != c.want {
				t.Errorf("%v, want %q", err, c.want)
			}
		})
	}
}

// TestCheckPlacesTakesTheContractsPlaces is a run whose image_destination and
// environment_destination are each a lower-case place that image_place of the run
// contract's documents.schema.json accepts, hyphens inside a host's label included: the
// check passes. A place that image_place refuses is not a place at a registry.
func TestCheckPlacesTakesTheContractsPlaces(t *testing.T) {
	const notAPlace = "ask Qory Apiary's instance admin: the run's %s is not a place at a registry, a host and a path of at most 255 characters with no tag and no digest"
	for _, place := range []string{
		"xn--bcher-kva.example.com/targets/x",
		"my--registry.example.com/targets/x",
		"my-registry.example.com:5000/targets/x",
		"registry.example.com/a.b/c_d/e__f/g-h/i---j",
		"registry:5000/env",
		"localhost/env",
		"localhost:5000/env",
		"registry.example.com/" + strings.Repeat("a", 234),
	} {
		for _, member := range []string{"image_destination", "environment_destination"} {
			r := testRun("")
			if member == "image_destination" {
				r.ImageDestination = place
			} else {
				r.EnvironmentDestination = place
			}
			if err := prebuild.CheckPlaces(placesOf(r)); err != nil {
				t.Errorf("%s %s: %v", member, place, err)
			}
		}
	}
	for _, place := range []string{
		"-registry.example.com/env",
		"registry-.example.com/env",
		"registry..example.com/env",
		"reg_istry.example.com/env",
		"registry.example.com:123456/env",
		"registry.example.com:/env",
		"localhost.:5000/env",
		"registry/env",
		"registry.example.com/env-",
		"registry.example.com/a___b",
	} {
		r := testRun("")
		r.ImageDestination = place
		if err := prebuild.CheckPlaces(placesOf(r)); err == nil || err.Error() != fmt.Sprintf(notAPlace, "image_destination") {
			t.Errorf("%s: %v, want %q", place, err, fmt.Sprintf(notAPlace, "image_destination"))
		}
	}
}

// placesOf is r's places.
func placesOf(r prebuild.Run) prebuild.Places {
	return prebuild.Places{ImageDestination: r.ImageDestination, EnvironmentDestination: r.EnvironmentDestination, EnvironmentImage: r.EnvironmentImage}
}
