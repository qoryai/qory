package cmd

import (
	"context"
	"encoding/base64"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/qoryai/forager/link"
	"github.com/qoryai/forager/session"
	"github.com/qoryai/forager/wall"
	"github.com/qoryai/qory/internal/compose"
	"github.com/qoryai/qory/internal/exports"
	"github.com/qoryai/qory/internal/pushcheck"
	"github.com/qoryai/qory/internal/runapi"
)

// engineScript is a docker command whose context show prints the contexts in order,
// one a call, the last one again once they run out, and whose info prints the id of
// the engine the context selects, id-<DOCKER_CONTEXT>, and exits 1 for the context none.
func engineScript(t *testing.T, contexts ...string) string {
	t.Helper()
	dir := t.TempDir()
	list := filepath.Join(dir, "contexts")
	content := ""
	for _, c := range contexts {
		content += c + "\n"
	}
	if err := os.WriteFile(list, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	script := filepath.Join(dir, "docker")
	body := "#!/bin/sh\ncase \"$1\" in\ncontext)\n\thead -n 1 " + list + "\n\tif [ \"$(wc -l < " + list + ")\" -gt 1 ]; then sed -i.bak 1d " + list + "; fi ;;\ninfo) [ \"$DOCKER_CONTEXT\" != none ] || exit 1; echo \"id-$DOCKER_CONTEXT\" ;;\nesac\n"
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	return script
}

// unsetenv unsets name for the test.
func unsetenv(t *testing.T, name string) {
	t.Helper()
	t.Setenv(name, "")
	if err := os.Unsetenv(name); err != nil {
		t.Fatal(err)
	}
}

// TestTheChecksEngineIsTheWalls is the engine of a run's push checks: with a selection
// the wall recorded, and an engine that has the id it had then, the wall's command by
// its absolute path with that selection; with none recorded, the wall's command with
// this process's environment; with a selection that reaches another engine now, an
// error with the fix first.
func TestTheChecksEngineIsTheWalls(t *testing.T) {
	unsetenv(t, "DOCKER_HOST")
	unsetenv(t, "DOCKER_CONTEXT")
	t.Setenv("DOCKER_CONFIG", "/wall/config")
	ctx := context.Background()

	script := engineScript(t, "a")
	d := &wall.Docker{Command: script}
	if got, err := checkEngine(ctx, d, false); err != nil || got.Command != script || got.Env != nil {
		t.Errorf("with no recorded selection: %+v, %v, want the wall's command alone", got, err)
	}
	d.Engine(ctx)
	got, err := checkEngine(ctx, d, false)
	if err != nil || got.Command != script || !slices.Contains(got.Env, "DOCKER_CONTEXT=a") || !slices.Contains(got.Env, "DOCKER_CONFIG=/wall/config") {
		t.Errorf("with the recorded selection: %+v, want the command and the selection", got)
	}

	// The context changed after the open: the new selection reaches another engine.
	for fromCode, want := range map[bool]string{
		false: `Switch the engine back to the one the run started on, and run again.
  The push checks would run on the engine "id-b", and the run's containers are on the engine "id-a".`,
		true: `The push checks and the run's containers are not on the same engine.
  The push checks would run on the engine "id-b", and the run's containers are on the engine "id-a"; the code is used`,
	} {
		other := engineScript(t, "a", "b")
		d = &wall.Docker{Command: other}
		d.Engine(ctx)
		if got, err := checkEngine(ctx, d, fromCode); err == nil || err.Error() != want {
			t.Errorf("with another engine now, from a run code %v: %+v, %v, want %q", fromCode, got, err, want)
		}
	}
}

// runAPIOnly is an opened run with a run API, for the load of its push checks: RunAPI
// returns base and err, Dir returns dir, and Image returns registry.example/run:1. Its
// other methods are not called.
type runAPIOnly struct {
	openedRun
	base, dir string
	err       error
}

func (r runAPIOnly) RunAPI() (*http.Client, string, error) {
	return http.DefaultClient, r.base, r.err
}

func (r runAPIOnly) Dir() string { return r.dir }

func (r runAPIOnly) Image() session.Image { return session.Image{Ref: "registry.example/run:1"} }

// TestTheLoadOfPushChecksStopsWithItsLine is each stop of the load, with the line of a run
// with no run code and the line of a run from a run code.
func TestTheLoadOfPushChecksStopsWithItsLine(t *testing.T) {
	was := loadPushChecks
	t.Cleanup(func() { loadPushChecks = was })
	closed := errors.New("Open another run to reach the run API: this run is closed.")
	const goodAPI = "http://run-api.qory.invalid/v1/runs/r1"
	home := t.TempDir()
	gone := filepath.Join(t.TempDir(), "gone")
	folder := filepath.Join(gone, pushChecksDir)
	folderCause := "mkdir " + folder + ": no such file or directory"
	unsetenv(t, "DOCKER_HOST")
	unsetenv(t, "DOCKER_CONTEXT")
	// The wall recorded context a at the open, and the next selection reads context b.
	otherEngine := &wall.Docker{Command: engineScript(t, "a", "b")}
	otherEngine.Engine(context.Background())
	// The same, with the next selection on an engine whose id cannot be read.
	noIDEngine := &wall.Docker{Command: engineScript(t, "a", "none")}
	noIDEngine.Engine(context.Background())
	// An engine that answers every command with exit 0, as one that has every image.
	present, _ := loggingEngine(t, "")
	// An engine that does not have the image registry.example/agent:1.
	noImage := filepath.Join(t.TempDir(), "docker")
	if err := os.WriteFile(noImage, []byte("#!/bin/sh\ncase \"$*\" in\n\"image inspect --format {{.Id}} registry.example/agent:1\")\n\techo 'Error response from daemon: No such image: registry.example/agent:1' >&2\n\texit 1 ;;\nesac\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name       string
		run        runAPIOnly
		unread     bool
		noWall     bool
		docker     *wall.Docker
		image      string
		fromApiary bool
		want       string
		fromCode   string
	}{
		{name: "not from Qory Apiary", run: runAPIOnly{err: closed}},
		{
			name:       "a run API that fails",
			run:        runAPIOnly{err: closed},
			fromApiary: true,
			want:       "Open the run through a gateway that sends the run API address, and run again.\n  The push checks read the artifacts through the run API, which failed: Open another run to reach the run API: this run is closed.",
			fromCode:   "The push checks read the artifacts through the run API, which failed: Open another run to reach the run API: this run is closed; the code is used",
		},
		{
			name:       "a bad address",
			run:        runAPIOnly{base: "ftp://run-api.qory.invalid/v1/runs/r1"},
			fromApiary: true,
			want:       "Update the run's gateway, and run again.\n  The run API address that the gateway sent is not one the push checks can use: Set the run API's base URL to http://run-api.qory.invalid/v1/runs/<run id>. It needs http or https and no user, query or fragment. The value without those is \"ftp://run-api.qory.invalid/v1/runs/r1\".",
			fromCode:   "The push checks cannot use the run API address that the gateway sent.\n" + `  Cause: Set the run API's base URL to http://run-api.qory.invalid/v1/runs/<run id>. It needs http or https and no user, query or fragment. The value without those is "ftp://run-api.qory.invalid/v1/runs/r1"; the code is used`,
		},
		{
			name:       "a wall that is not docker",
			noWall:     true,
			fromApiary: true,
			want:       "Set wall.adapter to docker, and run again.\n  The push checks of " + home + " run in containers of the docker wall alone.",
			fromCode:   "The push checks need the docker wall, and this run has no docker wall.\n  The push checks of " + home + " run in containers of the docker wall alone; the code is used",
		},
		{
			name:       "no folder",
			run:        runAPIOnly{base: goodAPI, dir: gone},
			docker:     &wall.Docker{Command: present},
			image:      "registry.example/agent:1",
			fromApiary: true,
			want:       "Check the folder of the push checks' files, and run again.\n  The folder is " + folder + ", and making it failed: " + folderCause + ".",
			fromCode:   "qory could not make the folder of the push checks' files.\n  Making " + folder + " failed: " + folderCause + "; the code is used",
		},
		{
			name:       "another engine",
			run:        runAPIOnly{base: goodAPI},
			docker:     otherEngine,
			fromApiary: true,
			want:       "Switch the engine back to the one the run started on, and run again.\n  The push checks would run on the engine \"id-b\", and the run's containers are on the engine \"id-a\".",
			fromCode:   "The push checks and the run's containers are not on the same engine.\n" + `  The push checks would run on the engine "id-b", and the run's containers are on the engine "id-a"; the code is used`,
		},
		{
			name:       "an engine whose id cannot be read",
			run:        runAPIOnly{base: goodAPI},
			docker:     noIDEngine,
			fromApiary: true,
			want:       "Switch the engine back to the one the run started on, and run again.\n  The push checks would run on the engine with no id, and the run's containers are on the engine \"id-a\".",
			fromCode:   "The push checks and the run's containers are not on the same engine.\n" + `  The push checks would run on the engine with no id, and the run's containers are on the engine "id-a"; the code is used`,
		},
		{
			name:       "no default image",
			run:        runAPIOnly{base: goodAPI},
			docker:     &wall.Docker{Command: noImage},
			image:      "registry.example/agent:1",
			fromApiary: true,
			want:       "Pull the wall's default image onto this machine, and run again.\n  Push checks run in it, and the engine does not have the image registry.example/agent:1.",
			fromCode:   "The engine does not have the wall's default image, which push checks run in.\n  The image is registry.example/agent:1; the code is used",
		},
		{
			name:     "push checks that do not read",
			unread:   true,
			want:     "Compose the harness again, and run again.\n  The push checks in /h/push-checks.json could not be read: a cause.",
			fromCode: "The push checks in /h/push-checks.json could not be read: a cause; the code is used",
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			loadPushChecks = func(string) ([]compose.PushCheck, error) {
				if c.unread {
					return nil, &pushcheck.UnreadError{File: "/h/push-checks.json", Cause: "a cause"}
				}
				return []compose.PushCheck{{Type: "proposal"}}, nil
			}
			spec := &runSpec{}
			spec.Image = c.image
			if c.docker != nil {
				spec.Wall = c.docker
			} else if !c.noWall {
				spec.Wall = &wall.Docker{}
			}
			for fromCode, want := range map[bool]string{false: c.want, true: c.fromCode} {
				checker, err := pushChecker(context.Background(), c.run, home, "r1", spec, c.fromApiary, fromCode)
				if checker != nil {
					t.Errorf("from a run code %v: checker %v, want none", fromCode, checker)
				}
				got := ""
				if err != nil {
					got = err.Error()
				}
				if got != want {
					t.Errorf("from a run code %v: error %q, want %q", fromCode, got, want)
				}
			}
		})
	}
}

// stubChecks makes the load of push checks return one check for proposal, for the test.
func stubChecks(t *testing.T) {
	t.Helper()
	was := loadPushChecks
	t.Cleanup(func() { loadPushChecks = was })
	loadPushChecks = func(string) ([]compose.PushCheck, error) {
		return []compose.PushCheck{{Type: "proposal"}}, nil
	}
}

// loggingEngine is a docker command that writes each command line to the log it
// returns, and answers an image inspect with errOut on stderr and exit 1 when errOut is
// not empty. Every other command exits 0 and prints nothing.
func loggingEngine(t *testing.T, errOut string) (string, string) {
	t.Helper()
	dir := t.TempDir()
	log := filepath.Join(dir, "engine.log")
	script := filepath.Join(dir, "docker")
	body := "#!/bin/sh\necho \"$*\" >> " + log + "\n"
	if errOut != "" {
		body += "case \"$1 $2\" in\n\"image inspect\") echo '" + errOut + "' >&2; exit 1 ;;\nesac\n"
	}
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	return script, log
}

// TestAnInspectThatFailsLetsTheRunGoOn is an engine whose image inspect fails for
// another cause than a missing image: the load returns the checker and no error, so the
// run goes on, and a check that cannot start fails its push later.
func TestAnInspectThatFailsLetsTheRunGoOn(t *testing.T) {
	stubChecks(t)
	docker, log := loggingEngine(t, "Cannot connect to the Docker daemon at unix:///var/run/docker.sock. Is the docker daemon running?")
	spec := &runSpec{}
	spec.Wall, spec.Image = &wall.Docker{Command: docker}, "registry.example/agent:1"
	run := runAPIOnly{base: "http://run-api.qory.invalid/v1/runs/r1", dir: t.TempDir()}
	checker, err := pushChecker(context.Background(), run, t.TempDir(), "r1", spec, true, false)
	if err != nil || checker == nil {
		t.Fatalf("pushChecker = %v, %v, want a checker and no error", checker, err)
	}
	if checker.Image != "registry.example/agent:1" {
		t.Errorf("the checks' image is %q, want registry.example/agent:1", checker.Image)
	}
	if data, _ := os.ReadFile(log); !strings.Contains(string(data), "image inspect --format {{.Id}} registry.example/agent:1") {
		t.Errorf("the engine did not get the inspect:\n%s", data)
	}
}

// runtimesEngine is a docker command that writes each command line to the log it returns
// and answers `info --format {{json .Runtimes}}` with out on stdout and exit code code,
// with errOut on stderr. Every other command exits 0 and prints nothing.
func runtimesEngine(t *testing.T, out string, code int, errOut string) (string, string) {
	t.Helper()
	dir := t.TempDir()
	log := filepath.Join(dir, "engine.log")
	script := filepath.Join(dir, "docker")
	body := "#!/bin/sh\necho \"$*\" >> " + log + "\ncase \"$1 $2\" in\n\"info --format\") echo '" + out + "'; echo '" + errOut + "' >&2; exit " + strconv.Itoa(code) + " ;;\nesac\n"
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	return script, log
}

// runsc is the checks' runtime in the tests of the runtime's load check.
const runsc = "runsc"

// gvisorRun is an opened run of a walled run whose policy selected an image that runs
// under runsc, while the default image of wall.images has no runtime.
func gvisorRun(t *testing.T) (openedRun, *runSpec) {
	t.Helper()
	spec := &runSpec{}
	spec.Image = "plain"
	spec.Images = []session.Image{{Name: "plain", Ref: "registry.example/plain:1"}, {Name: "gvisor", Ref: "registry.example/gvisor:1", Runtime: runsc}}
	run := imageOnlyAPI{imageAPI: imageAPI{runAPIOnly: runAPIOnly{base: "http://run-api.qory.invalid/v1/runs/r1", dir: t.TempDir()}}, img: spec.Images[1]}
	return run, spec
}

// TestAMissingRuntimeStopsTheLoad is a run whose checks run under runsc on an engine whose
// runtimes do not list it: the load stops with the fix line and the runtime on the next
// line, for a run from a run code and for one with none, and no container of a check is
// created.
func TestAMissingRuntimeStopsTheLoad(t *testing.T) {
	stubChecks(t)
	for fromCode, want := range map[bool]string{
		false: "Install the container runtime on the engine, and run again.\n  The push checks' container runs under the runtime runsc, and the engine does not have it.",
		true:  "The engine does not have the runtime of the push checks' container.\n  The runtime is runsc; the code is used",
	} {
		docker, log := runtimesEngine(t, `{"runc":{"path":"runc"},"sysbox-runc":{"path":"sysbox-runc"}}`, 0, "")
		run, spec := gvisorRun(t)
		spec.Wall = &wall.Docker{Command: docker}
		checker, err := pushChecker(context.Background(), run, t.TempDir(), "r1", spec, true, fromCode)
		if checker != nil || err == nil || err.Error() != want {
			t.Errorf("from a run code %v: %v, %v, want no checker and %q", fromCode, checker != nil, err, want)
		}
		data, _ := os.ReadFile(log)
		if !strings.Contains(string(data), "info --format {{json .Runtimes}}") {
			t.Errorf("from a run code %v: the engine did not get the info:\n%s", fromCode, data)
		}
		if strings.Contains(string(data), "create") || strings.Contains(string(data), "start") {
			t.Errorf("from a run code %v: a check's container was made:\n%s", fromCode, data)
		}
	}
}

// TestAMissingRuntimeOfTheDefaultStopsTheLoad is a default image with runtime runsc, which
// the engine does not have, and a run whose selected image has no runtime: the checks run
// under the default's runtime, and the load stops, not the first push.
func TestAMissingRuntimeOfTheDefaultStopsTheLoad(t *testing.T) {
	stubChecks(t)
	docker, _ := runtimesEngine(t, `{"runc":{}}`, 0, "")
	run, spec := gvisorRun(t)
	spec.Wall, spec.Image = &wall.Docker{Command: docker}, "gvisor"
	run = imageOnlyAPI{imageAPI: run.(imageOnlyAPI).imageAPI, img: spec.Images[0]}
	checker, err := pushChecker(context.Background(), run, t.TempDir(), "r1", spec, true, false)
	want := "Install the container runtime on the engine, and run again.\n  The push checks' container runs under the runtime runsc, and the engine does not have it."
	if checker != nil || err == nil || err.Error() != want {
		t.Errorf("pushChecker = %v, %v, want no checker and %q", checker != nil, err, want)
	}
}

// TestAMissingRuntimeOfARunWithNoDefaultStopsTheLoad is the same stop for a run with no
// default image, whose image of the policy has the runtime.
func TestAMissingRuntimeOfARunWithNoDefaultStopsTheLoad(t *testing.T) {
	stubChecks(t)
	docker, _ := runtimesEngine(t, `{"runc":{}}`, 0, "")
	run, spec := gvisorRun(t)
	spec.Wall, spec.Image = &wall.Docker{Command: docker}, ""
	checker, err := pushChecker(context.Background(), run, t.TempDir(), "r1", spec, true, false)
	if checker != nil || err == nil || !strings.HasPrefix(err.Error(), "Install the container runtime on the engine, and run again.\n") {
		t.Errorf("pushChecker = %v, %v, want no checker and the fix line", checker != nil, err)
	}
}

// TestARuntimeTheEngineHasLetsTheLoadGoOn is a run whose checks run under runsc on an
// engine that lists it: the load returns the checker.
func TestARuntimeTheEngineHasLetsTheLoadGoOn(t *testing.T) {
	stubChecks(t)
	docker, log := runtimesEngine(t, `{"runc":{"path":"runc"},"runsc":{"path":"runsc"}}`, 0, "")
	run, spec := gvisorRun(t)
	spec.Wall = &wall.Docker{Command: docker}
	checker, err := pushChecker(context.Background(), run, t.TempDir(), "r1", spec, true, false)
	if err != nil || checker == nil || checker.Runtime != runsc {
		t.Errorf("pushChecker = %v, %v, want a checker of runtime runsc", checker != nil, err)
	}
	if data, _ := os.ReadFile(log); !strings.Contains(string(data), "info --format {{json .Runtimes}}") {
		t.Errorf("the engine did not get the info:\n%s", data)
	}
}

// TestAnEngineInfoThatFailsLetsTheRunGoOn is an engine whose info fails, or whose runtimes
// do not read as Docker's list, such as Podman's: the load returns the checker and no
// error, as it does for an image inspect that fails, and a check that cannot start fails
// its push later.
func TestAnEngineInfoThatFailsLetsTheRunGoOn(t *testing.T) {
	stubChecks(t)
	for name, c := range map[string]struct {
		out     string
		code    int
		errOut  string
		wantErr bool
	}{
		"not reachable": {code: 1, errOut: "Cannot connect to the Docker daemon at unix:///var/run/docker.sock. Is the docker daemon running?"},
		"no list":       {out: "null"},
		"not a list":    {out: "<no value>"},
	} {
		t.Run(name, func(t *testing.T) {
			docker, log := runtimesEngine(t, c.out, c.code, c.errOut)
			run, spec := gvisorRun(t)
			spec.Wall = &wall.Docker{Command: docker}
			checker, err := pushChecker(context.Background(), run, t.TempDir(), "r1", spec, true, false)
			if err != nil || checker == nil {
				t.Errorf("pushChecker = %v, %v, want a checker and no error", checker != nil, err)
			}
			if data, _ := os.ReadFile(log); !strings.Contains(string(data), "info --format {{json .Runtimes}}") {
				t.Errorf("the engine did not get the info:\n%s", data)
			}
		})
	}
}

// runtimeNamed is a run whose selected image, and so the checks, run under runtime, on an
// engine whose list has runc alone, and the load of its checks for a run from a run code,
// fromCode, or with none.
func runtimeNamed(t *testing.T, runtime string, fromCode bool) (*pushcheck.Checker, error) {
	t.Helper()
	docker, _ := runtimesEngine(t, `{"runc":{}}`, 0, "")
	run, spec := gvisorRun(t)
	spec.Wall = &wall.Docker{Command: docker}
	spec.Images[1].Runtime = runtime
	run = imageOnlyAPI{imageAPI: run.(imageOnlyAPI).imageAPI, img: spec.Images[1]}
	return pushChecker(context.Background(), run, t.TempDir(), "r1", spec, true, fromCode)
}

// TestADottedRuntimeNameTheListOmitsLetsTheLoadGoOn is a runtime that Docker starts as a
// containerd shim, a name with a "." after a first part and no "/", that docker info does
// not list: the load returns the checker.
func TestADottedRuntimeNameTheListOmitsLetsTheLoadGoOn(t *testing.T) {
	stubChecks(t)
	for _, name := range []string{"io.containerd.runsc.v1", "com.example.shim.v1"} {
		checker, err := runtimeNamed(t, name, false)
		if err != nil || checker == nil {
			t.Errorf("runtime %q: %v, %v, want a checker and no error", name, checker != nil, err)
		}
	}
}

// TestARuntimeNameWithASlashStopsTheLoad is a runtime named like a path: Docker refuses
// the name, so the load stops with a line to fix the name when the list omits it.
func TestARuntimeNameWithASlashStopsTheLoad(t *testing.T) {
	stubChecks(t)
	for fromCode, want := range map[bool]string{
		false: "Fix the runtime name in wall.images, and run again.\n  The push checks' container runs under the runtime /x/runsc, and Docker accepts no runtime name with a \"/\".",
		true:  "Docker accepts no runtime name with a \"/\".\n  The push checks' container runs under the runtime /x/runsc; the code is used",
	} {
		checker, err := runtimeNamed(t, "/x/runsc", fromCode)
		if checker != nil || err == nil || err.Error() != want {
			t.Errorf("from a run code %v: %v, %v, want no checker and %q", fromCode, checker != nil, err, want)
		}
	}
}

// TestARuntimeNameOfNoShimStopsWithTheInstallLine is a name with no "." that the
// list omits, and one that starts with a ".": Docker has no such runtime, so the load
// stops with the install line.
func TestARuntimeNameOfNoShimStopsWithTheInstallLine(t *testing.T) {
	stubChecks(t)
	for _, name := range []string{"runsc2", ".shim.v1"} {
		checker, err := runtimeNamed(t, name, false)
		if checker != nil || err == nil || !strings.HasPrefix(err.Error(), "Install the container runtime on the engine, and run again.\n") {
			t.Errorf("runtime %q: %v, %v, want no checker and the install line", name, checker != nil, err)
		}
	}
}

// TestARuntimeLineStartsWithAFixOf100Characters is the first line of the stop for a
// missing runtime, with "qory run: " in front, as it reaches the terminal: at most 100
// characters, for a run with a run code and one with none, and whatever the runtime's name
// is.
func TestARuntimeLineStartsWithAFixOf100Characters(t *testing.T) {
	stubChecks(t)
	for _, c := range []struct {
		fromCode bool
		runtime  string
	}{
		{false, "a-runtime-with-a-long-name-" + strings.Repeat("x", 60)},
		{true, "a-runtime-with-a-long-name-" + strings.Repeat("x", 60)},
		{false, "/a-runtime-with-a-long-name-" + strings.Repeat("x", 60)},
		{true, "/a-runtime-with-a-long-name-" + strings.Repeat("x", 60)},
	} {
		fromCode := c.fromCode
		_, err := runtimeNamed(t, c.runtime, fromCode)
		if err == nil {
			t.Fatalf("from a run code %v: no error", fromCode)
		}
		first, _, _ := strings.Cut(err.Error(), "\n")
		if n := len("qory run: " + first); n > 100 {
			t.Errorf("from a run code %v: the first line is %d characters: %q", fromCode, n, first)
		}
		if strings.Contains(first, "runtime-with-a-long-name") {
			t.Errorf("from a run code %v: the first line has the runtime's name: %q", fromCode, first)
		}
	}
}

// TestTheCausesOfARunCodeHaveAShortFirstLine is the stops of a run from a run code that have
// their names and details on line 2: line 1 has at most 100 characters with "qory run: ".
func TestTheCausesOfARunCodeHaveAShortFirstLine(t *testing.T) {
	for _, text := range []string{
		textChecksNoWallFromCode, textChecksBadRunAPIFromCode, textChecksEngineFromCode, textChecksNoFolderFromCode,
		textChecksNoDefaultFromCode, textChecksNoImageFromCode, textChecksNotSetFromCode,
		textStepsNoRepository, textStepsBeside, textNotOnBranch, textNotOnDefault,
		textLaterNoCommit, textContainerKept, textSetupBeforeNext,
	} {
		first, second, _ := strings.Cut(text, "\n")
		if n := len("qory run: " + first); n > 100 || !strings.HasPrefix(second, "  ") {
			t.Errorf("the first line has %d characters, want at most 100 and an indented line 2: %q", n, text)
		}
	}
}

// TestACheckImageThatIsNoReferenceStops is a default image, or a run's image with no
// default, whose value is no image reference, such as one that starts with -: the load
// stops with the fix line, and no command of the engine gets the value.
func TestACheckImageThatIsNoReferenceStops(t *testing.T) {
	stubChecks(t)
	for _, c := range []struct{ image, runImage, shown string }{
		{image: "--privileged", shown: `"--privileged"`},
		{runImage: "-v/:/host", shown: `"-v/:/host"`},
	} {
		lines := map[bool]string{
			false: "Set wall.image or --image to an image reference, and run again.\n  Push checks cannot start from " + c.shown + ". A reference starts with a letter or a digit and has only letters, digits, and . _ / : @ -.",
			true:  "Push checks cannot start from " + c.shown + ", which is not an image reference; the code is used",
		}
		if c.image == "" {
			// A run from a run code with no default image stops before its run's image is
			// read: see TestARunCodeWithNoDefaultImageStops.
			delete(lines, true)
		}
		for fromCode, want := range lines {
			docker, log := loggingEngine(t, "")
			spec := &runSpec{}
			spec.Wall, spec.Image = &wall.Docker{Command: docker}, c.image
			run := imageAPI{runAPIOnly: runAPIOnly{base: "http://run-api.qory.invalid/v1/runs/r1", dir: t.TempDir()}, ref: c.runImage}
			checker, err := pushChecker(context.Background(), run, t.TempDir(), "r1", spec, true, fromCode)
			if checker != nil || err == nil || err.Error() != want {
				t.Errorf("%q, from a run code %v: %v, %v, want %q", c.shown, fromCode, checker, err, want)
			}
			if data, _ := os.ReadFile(log); strings.Contains(string(data), strings.Trim(c.shown, `"`)) {
				t.Errorf("%q: the engine got the value:\n%s", c.shown, data)
			}
		}
	}
}

// TestARunCodeWithNoDefaultImageStops is a run from a run code with push checks and
// neither --image nor wall.image, whose run's image its policy from the server selects:
// the load stops with the fix line before any command of the engine runs, since that
// image may be built from the repository. A run with no run code runs the checks in the
// run's image.
func TestARunCodeWithNoDefaultImageStops(t *testing.T) {
	stubChecks(t)
	docker, log := loggingEngine(t, "")
	spec := &runSpec{}
	spec.Wall = &wall.Docker{Command: docker}
	run := imageAPI{runAPIOnly: runAPIOnly{base: "http://run-api.qory.invalid/v1/runs/r1", dir: t.TempDir()}, ref: "registry.example/devcontainer:1"}
	checker, err := pushChecker(context.Background(), run, t.TempDir(), "r1", spec, true, true)
	want := "This run has no default image for the push checks.\n  Push checks run in the wall's default image; the code is used"
	if checker != nil || err == nil || err.Error() != want {
		t.Fatalf("from a run code: %v, %v, want %q", checker, err, want)
	}
	if data, _ := os.ReadFile(log); strings.Contains(string(data), "devcontainer") {
		t.Errorf("the engine got the run's image:\n%s", data)
	}
	checker, err = pushChecker(context.Background(), run, t.TempDir(), "r1", spec, true, false)
	if err != nil || checker == nil || checker.Image != "registry.example/devcontainer:1" {
		t.Fatalf("with no run code: %v, %v, want a checker of registry.example/devcontainer:1", checker, err)
	}
}

// imageAPI is [runAPIOnly] whose Image returns ref.
type imageAPI struct {
	runAPIOnly
	ref string
}

func (r imageAPI) Image() session.Image { return session.Image{Ref: r.ref} }

// imageOnly is an opened run whose Image returns img. Its other methods are not called.
type imageOnly struct {
	openedRun
	img session.Image
}

func (r imageOnly) Image() session.Image { return r.img }

// TestPushChecksRunInTheWallsDefaultImage is the image of a run's push checks: the ref of
// the image of wall.images that the default names, the default as a reference, and the
// run's image only for a run with no default.
func TestPushChecksRunInTheWallsDefaultImage(t *testing.T) {
	run := imageOnly{img: session.Image{Name: "devcontainer", Ref: "registry.example/devcontainer:1"}}
	images := []session.Image{{Name: "agent", Ref: "registry.example/agent:1"}, {Name: "devcontainer", Ref: "registry.example/devcontainer:1"}}
	for _, c := range []struct{ image, want string }{
		{"agent", "registry.example/agent:1"},
		{"registry.example/other:2", "registry.example/other:2"},
		{"", "registry.example/devcontainer:1"},
	} {
		spec := &runSpec{}
		spec.Image, spec.Images = c.image, images
		if got := checkImage(run, spec); got != c.want {
			t.Errorf("the default %q: %q, want %q", c.image, got, c.want)
		}
	}
}

// TestPushChecksRunUnderTheRunsRuntime is the runtime of a run's push checks: the runtime
// of the image that the run's policy selected, when it has one, so a check never runs
// under a weaker runtime than the run's container; otherwise the one Forager gives the
// default image, the runtime of the entry that the default names, none for a default that
// is a reference, and the run's image's for a run with no default.
func TestPushChecksRunUnderTheRunsRuntime(t *testing.T) {
	images := []session.Image{
		{Name: "agent", Ref: "registry.example/agent:1", Runtime: "runsc"},
		{Name: "plain", Ref: "registry.example/plain:1"},
		{Name: "devcontainer", Ref: "registry.example/devcontainer:1", Runtime: "kata"},
	}
	for _, c := range []struct {
		name, image string
		run         session.Image
		want        string
	}{
		{"selected entry with a runtime, default with none", "plain", session.Image{Name: "gvisor", Ref: "registry.example/gvisor:1", Runtime: "runsc"}, "runsc"},
		{"selected entry with a runtime, default with another", "devcontainer", session.Image{Name: "gvisor", Ref: "registry.example/gvisor:1", Runtime: "runsc"}, "runsc"},
		{"selected entry with a runtime, default a reference", "registry.example/other:2", session.Image{Name: "gvisor", Ref: "registry.example/gvisor:1", Runtime: "runsc"}, "runsc"},
		{"selected entry with a runtime, no default", "", session.Image{Name: "gvisor", Ref: "registry.example/gvisor:1", Runtime: "runsc"}, "runsc"},
		{"selected entry with none, default with a runtime", "agent", session.Image{Name: "plain", Ref: "registry.example/plain:1"}, "runsc"},
		{"selected entry with none, default with another", "devcontainer", session.Image{Name: "plain", Ref: "registry.example/plain:1"}, "kata"},
		{"selected entry with none, default with none", "plain", session.Image{Name: "plain", Ref: "registry.example/plain:1"}, ""},
		{"selected entry with none, default a reference", "registry.example/other:2", session.Image{Name: "plain", Ref: "registry.example/plain:1"}, ""},
		{"selected entry with none, no default", "", session.Image{Name: "plain", Ref: "registry.example/plain:1"}, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			spec := &runSpec{}
			spec.Image, spec.Images = c.image, images
			if got := checkRuntime(imageOnly{img: c.run}, spec); got != c.want {
				t.Errorf("the default %q, the run's image %q: runtime %q, want %q", c.image, c.run.Name, got, c.want)
			}
		})
	}
}

// TestTheLoadedCheckerHasTheRuntime is the checker that pushChecker returns for a default
// that names an image of wall.images with a runtime, and for one with none.
func TestTheLoadedCheckerHasTheRuntime(t *testing.T) {
	stubChecks(t)
	images := []session.Image{{Name: "agent", Ref: "registry.example/agent:1", Runtime: "runsc"}, {Name: "plain", Ref: "registry.example/plain:1"}}
	for image, want := range map[string]string{"agent": "runsc", "plain": ""} {
		docker, _ := loggingEngine(t, "")
		spec := &runSpec{}
		spec.Wall, spec.Image, spec.Images = &wall.Docker{Command: docker}, image, images
		run := runAPIOnly{base: "http://run-api.qory.invalid/v1/runs/r1", dir: t.TempDir()}
		checker, err := pushChecker(context.Background(), run, t.TempDir(), "r1", spec, true, false)
		if err != nil || checker == nil || checker.Runtime != want {
			t.Fatalf("the default %q: %v, %v, want a checker of runtime %q", image, checker, err, want)
		}
	}
}

// TestTheLoadedCheckerOfARunWithNoDefaultHasTheRunsRuntime is a run with no default
// image: pushChecker returns a checker of the run's image and of its runtime.
func TestTheLoadedCheckerOfARunWithNoDefaultHasTheRunsRuntime(t *testing.T) {
	stubChecks(t)
	docker, _ := loggingEngine(t, "")
	spec := &runSpec{}
	spec.Wall = &wall.Docker{Command: docker}
	run := imageOnlyAPI{imageAPI: imageAPI{runAPIOnly: runAPIOnly{base: "http://run-api.qory.invalid/v1/runs/r1", dir: t.TempDir()}}, img: session.Image{Name: "agent", Ref: "registry.example/agent:1", Runtime: "runsc"}}
	checker, err := pushChecker(context.Background(), run, t.TempDir(), "r1", spec, true, false)
	if err != nil || checker == nil || checker.Image != "registry.example/agent:1" || checker.Runtime != "runsc" {
		t.Fatalf("with no default: %v, %v, want a checker of registry.example/agent:1 and runtime runsc", checker, err)
	}
}

// TestTheLoadedCheckerRunsUnderTheSelectedImagesRuntime is a run whose policy selects an
// entry of wall.images with runsc while the default entry has no runtime: pushChecker
// returns a checker of the default image and of runtime runsc.
func TestTheLoadedCheckerRunsUnderTheSelectedImagesRuntime(t *testing.T) {
	stubChecks(t)
	docker, _ := loggingEngine(t, "")
	spec := &runSpec{}
	spec.Wall, spec.Image = &wall.Docker{Command: docker}, "plain"
	spec.Images = []session.Image{{Name: "plain", Ref: "registry.example/plain:1"}, {Name: "gvisor", Ref: "registry.example/gvisor:1", Runtime: "runsc"}}
	run := imageOnlyAPI{imageAPI: imageAPI{runAPIOnly: runAPIOnly{base: "http://run-api.qory.invalid/v1/runs/r1", dir: t.TempDir()}}, img: session.Image{Name: "gvisor", Ref: "registry.example/gvisor:1", Runtime: "runsc"}}
	checker, err := pushChecker(context.Background(), run, t.TempDir(), "r1", spec, true, true)
	if err != nil || checker == nil {
		t.Fatalf("pushChecker = %v, %v, want a checker", checker != nil, err)
	}
	if checker.Image != "registry.example/plain:1" || checker.Runtime != "runsc" {
		t.Errorf("the checker is of image %q and runtime %q, want registry.example/plain:1 and runsc", checker.Image, checker.Runtime)
	}
}

// imageOnlyAPI is [imageAPI] whose Image returns img, with its runtime.
type imageOnlyAPI struct {
	imageAPI
	img session.Image
}

func (r imageOnlyAPI) Image() session.Image { return r.img }

// checkNotSet is an opened run whose SetRunAPICheck returns err.
type checkNotSet struct {
	openedRun
	err error
}

func (r checkNotSet) SetRunAPICheck(func(context.Context, session.RunAPIRequest) (*session.RunAPIRefusal, error)) error {
	return r.err
}

// TestACheckThatIsNotSetStopsWithItsLine is the line of a check that could not be turned
// on, in a run with no run code and in a run from a run code, each with exit 1.
func TestACheckThatIsNotSetStopsWithItsLine(t *testing.T) {
	run := checkNotSet{err: errors.New("Call SetRunAPICheck before Setup: the setup started.")}
	for fromCode, want := range map[bool]string{
		false: "Run again.\n  Turning on the push checks for the POSTs from behind the wall failed, so the run stopped before the setup: Call SetRunAPICheck before Setup: the setup started.",
		true:  "qory could not turn on the push checks, so the run stopped before the setup.\n  Turning on the push checks for the POSTs from behind the wall failed: Call SetRunAPICheck before Setup: the setup started; the code is used",
	} {
		p := &runPushChecks{checker: &pushcheck.Checker{}, fromCode: fromCode}
		err := p.set(run, false)
		if err == nil || err.Error() != want {
			t.Errorf("from a run code %v: %v, want %q", fromCode, err, want)
		}
		if code := ExitCode(err); code != 1 {
			t.Errorf("from a run code %v: exit %d, want 1", fromCode, code)
		}
	}
}

// TestAnAgentThatCouldChangeThePushChecksStops is each line of [pushChecksWritable], in a
// run with no run code and in a run from a run code, each with the exit status of input.
func TestAnAgentThatCouldChangeThePushChecksStops(t *testing.T) {
	root := t.TempDir()
	inside := filepath.Join(root, "home")
	if err := os.Mkdir(inside, 0o755); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(t.TempDir(), "home")
	mount := filepath.Join(outside, "mounted")
	for _, c := range []struct {
		name, home, want, fromCode string
		writable                   []string
	}{
		{
			name: "a home in the checkout", home: inside,
			want:     "Set harness.home to a folder outside the checkout for a walled run.\n  The harness home " + inside + " is inside the checkout, where the agent can change the push checks.",
			fromCode: "Set harness.home to a folder outside the checkout for a walled run.\n  The harness home " + inside + " is inside the checkout, where the agent can change the push checks; the code is used",
		},
		{
			name: "a mount in the home", home: outside, writable: []string{mount},
			want:     "Mount " + mount + " read-only, or move it out of the harness home, for a walled run with push checks.\n  The mount " + mount + " is writable and lies in the harness home, so the agent could change the push checks.",
			fromCode: "Mount " + mount + " read-only, or move it out of the harness home, for a walled run with push checks.\n  The mount " + mount + " is writable and lies in the harness home, so the agent could change the push checks; the code is used",
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			pr := &prepared{at: places{root: root, home: c.home}, res: &compose.Result{PushChecks: []compose.PushCheck{{Type: "spec"}}}}
			for fromCode, want := range map[bool]string{false: c.want, true: c.fromCode} {
				o := composeOptions{run: true, walled: true, fromCode: fromCode, writable: c.writable}
				err := pushChecksWritable(o, pr)
				if err == nil || err.Error() != want {
					t.Errorf("from a run code %v: %v, want %q", fromCode, err, want)
				}
				if code := ExitCode(err); code != ExitInput {
					t.Errorf("from a run code %v: exit %d, want %d", fromCode, code, ExitInput)
				}
			}
		})
	}
}

// TestThePushChecksGetTheRunsInputs is the load of a run's push checks: the checker gets
// the path of the run's inputs.json and the bytes qory wrote there, and none for a run
// with none.
func TestThePushChecksGetTheRunsInputs(t *testing.T) {
	was := loadPushChecks
	t.Cleanup(func() { loadPushChecks = was })
	loadPushChecks = func(string) ([]compose.PushCheck, error) {
		return []compose.PushCheck{{Type: "proposal"}}, nil
	}
	unsetenv(t, "DOCKER_HOST")
	unsetenv(t, "DOCKER_CONTEXT")
	for _, inputs := range []string{filepath.Join(t.TempDir(), "in", inputsFile), ""} {
		var data []byte
		if inputs != "" {
			data = []byte(`{"qory":{"harness_extensions":{}}}`)
		}
		p := &runPushChecks{inputs: inputs, inputsData: data}
		spec := &runSpec{}
		spec.Wall = &wall.Docker{Command: engineScript(t, "a")}
		run := runAPIOnly{base: "http://run-api.qory.invalid/v1/runs/r1", dir: t.TempDir()}
		done, err := p.load(context.Background(), run, t.TempDir(), "r1", spec, true)
		if err != nil {
			t.Fatalf("with %q: %v", inputs, err)
		}
		done()
		if got := p.current(); got == nil || got.Inputs != inputs || !slices.Equal(got.InputsData, data) {
			t.Errorf("with %q: the checker %+v", inputs, got)
		}
	}
}

// TestALaterSessionsPushChecksReplaceTheChecksOfTheSessionBefore is the checker of session
// 1 and a home composed again for session 2, with other push checks and other inputs: next
// keeps the checker, with session 2's checks and inputs. A run from a run code whose home
// has a push check qory cannot read gets the line of that run, and the checker stays. A
// run with no checker, whose home has no push check, loads none.
func TestALaterSessionsPushChecksReplaceTheChecksOfTheSessionBefore(t *testing.T) {
	old := []compose.PushCheck{{Type: "build-plan", Module: "first"}}
	later := []compose.PushCheck{{Type: "build-plan", Module: "second"}}
	var got []compose.PushCheck
	var err error
	before := loadPushChecks
	t.Cleanup(func() { loadPushChecks = before })
	loadPushChecks = func(string) ([]compose.PushCheck, error) { return got, err }

	c := &pushcheck.Checker{Checks: old, Inputs: "/runs/1/in/inputs.json", InputsData: []byte(`{"version":1}`)}
	p := &runPushChecks{checker: c, fromCode: true, inputs: "/runs/1/in/inputs.json", inputsData: []byte(`{"version":1,"run":{"attempt":2}}`)}
	got = later
	if _, e := p.next(context.Background(), nil, "/homes/1", "run", &runSpec{}, true); e != nil {
		t.Fatal(e)
	}
	if p.current() != c || len(c.Checks) != 1 || c.Checks[0].Module != "second" || string(c.InputsData) != `{"version":1,"run":{"attempt":2}}` {
		t.Errorf("after next the checker is %+v", p.current())
	}

	got, err = nil, &pushcheck.UnreadError{File: "push-checks.json", Cause: "unexpected end of JSON input"}
	_, e := p.next(context.Background(), nil, "/homes/1", "run", &runSpec{}, true)
	if e == nil || !strings.Contains(e.Error(), "push-checks.json") || len(c.Checks) != 1 || c.Checks[0].Module != "second" {
		t.Errorf("next with an unread file: %v, checks %+v", e, c.Checks)
	}

	empty := &runPushChecks{fromCode: true}
	got, err = nil, nil
	if _, e := empty.next(context.Background(), nil, "/homes/1", "run", &runSpec{}, true); e != nil || empty.current() != nil {
		t.Errorf("next with no checks: %v, checker %+v", e, empty.current())
	}
}

// TestTheVerdictRuleOfARunFollowsTheSession is the verdict rule of a run whose check has
// no checker: it is off until limitVerdicts, stops every verdict while no session runs,
// follows the judges of the session that joins, and is off again once the join returns.
func TestTheVerdictRuleOfARunFollowsTheSession(t *testing.T) {
	verdict := func(v string) session.RunAPIRequest {
		return session.RunAPIRequest{Path: "/verdict", Body: []byte(`{"verdict":"` + v + `"}`)}
	}
	other := session.RunAPIRequest{Path: "/pushed-commits", Body: []byte(`{}`)}
	refused := func(what string, p *runPushChecks, req session.RunAPIRequest, want bool) {
		t.Helper()
		r, err := p.runAPICheck(context.Background(), req)
		if err != nil || (r != nil) != want {
			t.Errorf("%s: got %+v, %v, want refusal %t", what, r, err, want)
		}
		if r != nil && (r.Status != http.StatusUnprocessableEntity || r.Code != "push_check_failed") {
			t.Errorf("%s: refusal is %d %s", what, r.Status, r.Code)
		}
	}
	p := &runPushChecks{}
	refused("no rule", p, verdict("passed"), false)
	p.limitVerdicts()
	refused("no session, passed", p, verdict("passed"), true)
	refused("no session, escalate", p, verdict("escalate"), true)
	refused("no session, another POST", p, other, false)
	p.joining(joinNone, nil, "")
	refused("judges false, passed", p, verdict("passed"), true)
	refused("judges false, escalate", p, verdict("escalate"), false)
	refused("judges false, another POST", p, other, false)
	p.joined()
	refused("after the join, escalate", p, verdict("escalate"), true)
	p.joining(joinJudges, nil, "")
	refused("judges true, passed", p, verdict("passed"), false)
	p.joined()
	refused("after the join of a session that judges", p, verdict("passed"), true)
	p.joining(joinReviews, nil, "")
	refused("review join, passed", p, verdict("passed"), true)
	refused("review join, changes-requested", p, verdict("changes-requested"), false)
	refused("review join, escalate", p, verdict("escalate"), false)
	refused("review join, another POST", p, other, false)
	p.joined()
	refused("after the join of a review session", p, verdict("changes-requested"), true)
}

// TestAHookSessionStoresNothing checks the rule of a hook session: while one runs, every
// POST is refused with the line of [pushcheck.HookSessionPost], with or without the verdict
// rule, before the checker. In every other mode, and with no session, a POST reaches the
// checker: a push with a file named twice gets the checker's line, and a verdict and a
// withdrawal, which the checker passes, pass. A POST that carries the number of a hook
// session is refused after that session's join, also while a later session runs.
func TestAHookSessionStoresNothing(t *testing.T) {
	const line = "Write your findings to the report file: a hook session records no verdict and pushes no artifact."
	twice := session.RunAPIRequest{Path: "/artifacts", Body: []byte(`{"type":"build-plan","name":"main","files":[` +
		`{"filename":"a.md","content_base64":"YQ=="},{"filename":"a.md","content_base64":"Yg=="}]}`)}
	checks := func() *runPushChecks {
		p := &runPushChecks{checker: &pushcheck.Checker{Checks: []compose.PushCheck{{Type: "build-plan"}}}, dispatched: true}
		p.setInputs("/in/inputs.json", []byte(`{"qory":{}}`))
		return p
	}
	requests := map[string]session.RunAPIRequest{"push with a file named twice": twice}
	for name, req := range storingRequests {
		requests[name] = req
	}
	for _, verdicts := range []bool{false, true} {
		p := checks()
		if verdicts {
			p.limitVerdicts()
		}
		p.joiningHook(2)
		for name, req := range requests {
			r, err := p.runAPICheck(context.Background(), req)
			if err != nil || r == nil || r.Message != line || r.Status != http.StatusUnprocessableEntity || r.Code != "push_check_failed" {
				t.Errorf("a hook session, verdict rule %t: the %s got %+v, %v", verdicts, name, r, err)
			}
		}
	}
	modes := map[string]func(*runPushChecks){
		"no session":     func(*runPushChecks) {},
		"after the hook": func(p *runPushChecks) { p.joiningHook(2); p.joined() },
		"joinNone":       func(p *runPushChecks) { p.joining(joinNone, nil, "") },
		"joinJudges":     func(p *runPushChecks) { p.joining(joinJudges, nil, "") },
		"joinReviews":    func(p *runPushChecks) { p.joining(joinReviews, nil, "") },
	}
	for mode, set := range modes {
		p := checks()
		set(p)
		r, err := p.runAPICheck(context.Background(), twice)
		if err != nil || r == nil || !strings.HasPrefix(r.Message, "Give each file a different name") {
			t.Errorf("%s: the push with a file named twice got %+v, %v", mode, r, err)
		}
		for _, name := range []string{"verdict", "withdrawal"} {
			if r, err := p.runAPICheck(context.Background(), storingRequests[name]); r != nil || err != nil {
				t.Errorf("%s: the %s got %+v, %v", mode, name, r, err)
			}
		}
	}

	from := func(n string) session.RunAPIRequest {
		req := twice
		req.Header = http.Header{link.QorySessionHeader: {n}}
		return req
	}
	p := checks()
	p.joiningHook(2)
	p.joined()
	p.joining(joinJudges, nil, "")
	if r, err := p.runAPICheck(context.Background(), from("2")); err != nil || r == nil || r.Message != line {
		t.Errorf("during session 3, the POST of hook session 2 got %+v, %v", r, err)
	}
	if r, err := p.runAPICheck(context.Background(), from("3")); err != nil || r == nil || !strings.HasPrefix(r.Message, "Give each file a different name") {
		t.Errorf("during session 3, its POST got %+v, %v", r, err)
	}
	p.joined()
	p.joiningHook(4)
	p.joined()
	p.joining(joinJudges, nil, "")
	for _, n := range []string{"2", "4"} {
		if r, err := p.runAPICheck(context.Background(), from(n)); err != nil || r == nil || r.Message != line {
			t.Errorf("during session 5, the POST of hook session %s got %+v, %v", n, r, err)
		}
	}
}

// TestAPushCheckGetsTheWorkflowOfTheSessionThatRuns is a push check of session 1's
// workflow, one between two sessions and one of session 2's: the check's container has
// QORY_SESSION_WORKFLOW with the workflow of the session that runs, and none between
// sessions.
func TestAPushCheckGetsTheWorkflowOfTheSessionThatRuns(t *testing.T) {
	home := t.TempDir()
	program := filepath.Join(home, "check")
	if err := os.WriteFile(program, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	var env [][]string
	engine := func(_ context.Context, argv []string, stdout, _ io.Writer) error {
		switch argv[1] {
		case "create":
			var vars []string
			for i, a := range argv[:len(argv)-1] {
				if a == "--env" {
					vars = append(vars, argv[i+1])
				}
			}
			env = append(env, vars)
		case "inspect":
			io.WriteString(stdout, `{"Status":"exited","ExitCode":0,"Error":""}`+"\n")
		}
		return nil
	}
	p := &runPushChecks{checker: &pushcheck.Checker{
		Home: home, Checks: []compose.PushCheck{{Type: "spec", Command: []string{program}}},
		Image: "registry.example/agent:1", User: "1000:1000",
		Engine: pushcheck.Engine{Command: "docker", Run: engine},
		Fetch: func(_ context.Context, dir string, _ []string) error {
			return os.WriteFile(filepath.Join(dir, "index.json"), []byte(`{"version":1,"artifacts":[]}`), 0o644)
		},
	}}
	body := `{"type":"spec","name":"main","files":[{"filename":"spec.md","content_type":"text/markdown","content_base64":"eA=="}]}`
	push := func() {
		t.Helper()
		if r, err := p.runAPICheck(context.Background(), session.RunAPIRequest{Path: "/artifacts", Body: []byte(body)}); r != nil || err != nil {
			t.Fatalf("the check: %+v, %v", r, err)
		}
	}
	p.joining(joinJudges, nil, "build")
	push()
	p.joined()
	push()
	p.joining(joinJudges, nil, "verify")
	push()
	p.joined()
	want := [][]string{{"QORY_SESSION_WORKFLOW=build"}, nil, {"QORY_SESSION_WORKFLOW=verify"}}
	if len(env) != len(want) {
		t.Fatalf("the variables of the checks' containers are %q, want %q", env, want)
	}
	for i := range want {
		if !slices.Equal(env[i], want[i]) {
			t.Errorf("the variables of the checks' containers are %q, want %q", env, want)
			break
		}
	}
	if p.current().Workflow != "" {
		t.Errorf("the run's checker has the workflow %q, want none", p.current().Workflow)
	}
}

// TestThePushStepsCheckHasNoFetchLimit is the fetch of the check of an output that the push
// step stores, which has no time limit, and of a session's push, which has one.
func TestThePushStepsCheckHasNoFetchLimit(t *testing.T) {
	stop := errors.New("the fetch ends here")
	limited := false
	p := &runPushChecks{checker: &pushcheck.Checker{
		Checks: []compose.PushCheck{{Type: "spec", Command: []string{"/check"}}},
		Fetch: func(ctx context.Context, _ string, _ []string) error {
			_, limited = ctx.Deadline()
			return stop
		},
	}}
	push := runapi.Push{Type: "spec", Files: []runapi.PushFile{{Filename: "spec.md", Content: []byte("x")}}}
	if err := checkOutputVersion(context.Background(), p, nil, push); err == nil || limited {
		t.Errorf("the push step's fetch has a limit: %v, and the check ended with %v", limited, err)
	}
	body := `{"type":"spec","name":"main","files":[{"filename":"spec.md","content_type":"text/markdown","content_base64":"eA=="}]}`
	if _, err := p.runAPICheck(context.Background(), session.RunAPIRequest{Path: "/artifacts", Body: []byte(body)}); !errors.Is(err, stop) || !limited {
		t.Errorf("the fetch of a session's push has a limit: %v, and the check ended with %v", limited, err)
	}
}

// TestAReviewSessionRecordsPassedOnAHeadThatHadPassed is the verdict rule of a review
// session: passed is stored only when the newest verdict of the session's workflow is
// passed, in the work item's current stage, on the head that the session reviews, and the
// checkout's HEAD is still that head. A later verdict of another workflow changes nothing.
// Each other case keeps today's refusal, word for word, and changes-requested and escalate
// need no read of the work item.
func TestAReviewSessionRecordsPassedOnAHeadThatHadPassed(t *testing.T) {
	const (
		head     = "1111111111111111111111111111111111111111"
		other    = "2222222222222222222222222222222222222222"
		workflow = "review-a-small-change"
	)
	checkoutDir := t.TempDir()
	gitDir := filepath.Join(checkoutDir, ".git")
	for _, d := range []string{"refs/heads", "objects"} {
		if err := os.MkdirAll(filepath.Join(gitDir, d), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	writeFile := func(name, content string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(gitDir, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	writeFile("HEAD", "ref: refs/heads/work\n")
	writeFile("refs/heads/work", head+"\n")

	var answer atomic.Value  // the work item's verdict members, "" for a 500
	var current atomic.Value // the stage member of the work item
	current.Store(`{"id":"st_verify","round":1,"rounds":3}`)
	var reads atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reads.Add(1)
		if r.Method != http.MethodGet || r.URL.Path != "/v1/runs/run-1/work-item" {
			t.Errorf("request %s %s", r.Method, r.URL.Path)
		}
		verdicts := answer.Load().(string)
		if verdicts == "" {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"version":1,"work_item":{"id":"wi_1","number":1,"url":"https://example.test/wi_1","take_in":{"number":1}},` +
			`"run":{"id":"run-1","number":1},"stage":` + current.Load().(string) + `,"inputs":[],"outputs":[],` + verdicts + `}`))
	}))
	t.Cleanup(server.Close)
	client, err := runapi.New(server.URL+"/v1/runs/run-1", server.Client())
	if err != nil {
		t.Fatal(err)
	}

	post := func(v string) session.RunAPIRequest {
		return session.RunAPIRequest{Path: "/verdict", Body: []byte(`{"verdict":"` + v + `"}`)}
	}
	push := session.RunAPIRequest{Path: "/artifacts", Body: []byte(`{"type":"verdict","name":"main","files":[{"filename":"verdict.json","content_base64":"` +
		base64.StdEncoding.EncodeToString([]byte(`{"verdict":"passed"}`)) + `"}]}`)}
	today := pushcheck.ReviewVerdict(post("passed"), false)
	if today == nil {
		t.Fatal("a review session's passed is not refused without a passed head")
	}
	// of is the work item's members verdict and verdicts, with the newest verdict of each
	// workflow, the newest first.
	of := func(verdicts ...string) string {
		return `"verdict":` + verdicts[0] + `,"verdicts":[` + strings.Join(verdicts, ",") + `]`
	}
	// given is a verdict of the stage st_verify, the work item's current stage, with
	// draft_version and workflow left out when "".
	given := func(verdict, draft, flow string) string {
		v := `{"verdict":"` + verdict + `","version":{"id":"av_1","number":1},"stage":"st_verify"`
		if draft != "" {
			v += `,"draft_version":"` + draft + `"`
		}
		if flow != "" {
			v += `,"workflow":"` + flow + `"`
		}
		return v + "}"
	}
	p := &runPushChecks{}
	p.limitVerdicts()
	p.joining(joinReviews, &reviewedHead{head: head, checkout: checkoutDir, workflow: workflow, client: client}, "")
	check := func(what string, req session.RunAPIRequest, allowed bool) {
		t.Helper()
		r, err := p.runAPICheck(context.Background(), req)
		switch {
		case err != nil:
			t.Errorf("%s: %v", what, err)
		case allowed && r != nil:
			t.Errorf("%s: refused with %q", what, r.Message)
		case !allowed && (r == nil || r.Message != today.Message || r.Code != today.Code || r.Status != today.Status):
			t.Errorf("%s: got %+v, want today's refusal %+v", what, r, today)
		}
	}

	answer.Store(of(given("passed", head, workflow)))
	check("all three match", post("passed"), true)
	check("all three match, a push of the type verdict", push, true)
	answer.Store(of(given("changes-requested", head, "record-demos"), given("passed", head, workflow)))
	check("another workflow's changes-requested came later", post("passed"), true)
	check("another workflow's changes-requested came later, a push of the type verdict", push, true)
	answer.Store(of(`{"verdict":7,"version":"av_2","draft_version":7,"workflow":7,"stage":7}`, given("passed", head, workflow)))
	check("a later verdict whose members have another type", post("passed"), true)
	answer.Store(of(given("passed", head, workflow)))
	withStage := session.RunAPIRequest{Path: "/verdict", Body: []byte(`{"verdict":"passed","stage":{"id":"st_0000000001","reason":"One."}}`)}
	if r, err := p.runAPICheck(context.Background(), withStage); err != nil || r == nil ||
		r.Message != "Record the verdict with no stage: qory sends the verdict after the round.\n  The session sent a stage." {
		t.Errorf("all three match, passed with a stage: got %+v, %v, want the line of the stage", r, err)
	}
	for _, c := range []struct{ what, verdicts string }{
		{"the workflow's changes-requested, after another workflow's passed", of(given("changes-requested", head, workflow), given("passed", head, "record-demos"))},
		{"the workflow's passed on another commit, before another workflow's on the head", of(given("passed", head, "record-demos"), given("passed", other, workflow))},
		{"the verdict is escalate", of(given("escalate", head, workflow))},
		{"draft_version differs", of(given("passed", other, workflow))},
		{"no verdict of the workflow", of(given("passed", head, "build"))},
		{"draft_version is absent", of(given("passed", "", workflow))},
		{"workflow is absent", of(given("passed", head, ""))},
		{"both are absent", of(given("passed", "", ""))},
		{"the work item has no verdict", `"verdict":null,"verdicts":[]`},
		{"the response has no verdicts", `"verdict":` + given("passed", head, workflow)},
		{"GET work-item fails", ""},
	} {
		answer.Store(c.verdicts)
		check(c.what, post("passed"), false)
		check(c.what+", a push of the type verdict", push, false)
	}
	// raw is the verdict passed with the members draft_version, workflow and stage as given,
	// as JSON; a stage of "" leaves the member out.
	raw := func(draft, flow, stage string) string {
		v := `{"verdict":"passed","version":{"id":"av_1","number":1},"draft_version":` + draft + `,"workflow":` + flow
		if stage != "" {
			v += `,"stage":` + stage
		}
		return v + "}"
	}
	const verify = `"st_verify"`
	sameHead, sameFlow := `"`+head+`"`, `"`+workflow+`"`
	for _, c := range []struct{ what, verdict string }{
		{"draft_version is null", raw("null", `"`+workflow+`"`, verify)},
		{"workflow is null", raw(`"`+head+`"`, "null", verify)},
		{"draft_version is a number", raw("7", `"`+workflow+`"`, verify)},
		{"workflow is a number", raw(`"`+head+`"`, "7", verify)},
		{"draft_version is an object", raw(`{"id":"`+head+`"}`, `"`+workflow+`"`, verify)},
		{"workflow is a list", raw(`"`+head+`"`, `["`+workflow+`"]`, verify)},
		{"draft_version is empty", raw(`""`, `"`+workflow+`"`, verify)},
		{"workflow is empty", raw(`"`+head+`"`, `""`, verify)},
		{"stage is absent", raw(sameHead, sameFlow, "")},
		{"stage is null", raw(sameHead, sameFlow, "null")},
		{"stage is a number", raw(sameHead, sameFlow, "7")},
		{"stage is an object", raw(sameHead, sameFlow, `{"id":"st_verify"}`)},
		{"stage is empty", raw(sameHead, sameFlow, `""`)},
		{"a passed of the Build stage, seen from the Verify stage", raw(sameHead, sameFlow, `"st_build"`)},
	} {
		answer.Store(of(c.verdict))
		check(c.what, post("passed"), false)
		check(c.what+", a push of the type verdict", push, false)
	}

	answer.Store(of(given("passed", head, workflow)))
	writeFile("refs/heads/work", other+"\n")
	check("the checkout moved after the session started", post("passed"), false)
	writeFile("refs/heads/work", head+"\n")
	check("the checkout is back at the head", post("passed"), true)

	answer.Store(of(raw(sameHead, sameFlow, verify)))
	check("all three members as strings", post("passed"), true)
	// The work item's stage is read as the review reads it: with no id or no valid round,
	// no verdict is of the current stage.
	for _, c := range []struct{ what, stage string }{
		{"the work item's stage has no id", `{"round":1,"rounds":3}`},
		{"the work item's stage has no valid round", `{"id":"st_verify","round":4,"rounds":3}`},
		{"the work item is in no stage", `{}`},
	} {
		current.Store(c.stage)
		answer.Store(of(raw(sameHead, sameFlow, verify)))
		check(c.what, post("passed"), false)
		answer.Store(of(raw(sameHead, sameFlow, `""`)))
		check(c.what+", a verdict of the stage \"\"", post("passed"), false)
	}
	answer.Store(of(raw(sameHead, sameFlow, verify)))
	current.Store(`{"id":"st_verify","round":1,"rounds":3}`)
	check("the work item is back in the stage", post("passed"), true)

	// A body that the rule refuses also on a head that had passed reads no work item, and
	// changes-requested and escalate need none.
	answer.Store(of(given("passed", head, workflow)))
	reads.Store(0)
	check("changes-requested", post("changes-requested"), true)
	check("escalate", post("escalate"), true)
	for _, c := range []struct{ what, body string }{
		{"approved", `{"verdict":"approved"}`},
		{"Passed", `{"verdict":"Passed"}`},
		{"a verdict twice", `{"verdict":"passed","verdict":"escalate"}`},
		{"a body that is no JSON", `nope`},
		{"a verdict that is no string", `{"verdict":7}`},
	} {
		req := session.RunAPIRequest{Path: "/verdict", Body: []byte(c.body)}
		want := pushcheck.ReviewVerdict(req, false)
		if want == nil {
			t.Fatalf("%s: the rule of a review session allows it", c.what)
		}
		if r, err := p.runAPICheck(context.Background(), req); err != nil || r == nil || r.Message != want.Message {
			t.Errorf("%s: got %+v and %v, want today's refusal %+v", c.what, r, err, want)
		}
	}
	if n := reads.Load(); n != 0 {
		t.Errorf("these POSTs read the work item %d times, want 0", n)
	}
	// A session with no workflow or no client of the run API never records passed, also
	// when the work item's verdict has an empty workflow.
	for _, c := range []struct {
		what     string
		reviewed *reviewedHead
		verdict  string
	}{
		{"no workflow", &reviewedHead{head: head, checkout: checkoutDir, client: client}, raw(`"`+head+`"`, `""`, verify)},
		{"no client", &reviewedHead{head: head, checkout: checkoutDir, workflow: workflow}, given("passed", head, workflow)},
	} {
		p.joined()
		p.joining(joinReviews, c.reviewed, "")
		answer.Store(of(c.verdict))
		check(c.what, post("passed"), false)
	}

	p.joined()
	p.joining(joinReviews, nil, "")
	answer.Store(of(given("passed", head, workflow)))
	check("a review session with no reviewed head", post("passed"), false)
	p.joined()
	p.joining(joinNone, &reviewedHead{head: head, checkout: checkoutDir, workflow: workflow, client: client}, "")
	if r, _ := p.runAPICheck(context.Background(), post("passed")); r == nil {
		t.Error("a session that does not judge recorded passed")
	}
	p.joined()
	if r, _ := p.runAPICheck(context.Background(), post("passed")); r == nil {
		t.Error("passed was recorded while no session runs")
	}
}

// TestAReviewPlanGivesTheHeadItReviews is the head that a review join's check of passed
// reads: the plan's commit, the checkout whose .git the plan reads it from, its workflow
// and its client.
func TestAReviewPlanGivesTheHeadItReviews(t *testing.T) {
	client, err := runapi.New("http://run-api.qory.invalid/v1/runs/run-1", http.DefaultClient)
	if err != nil {
		t.Fatal(err)
	}
	p := &reviewJoinPlan{commit: "1111111111111111111111111111111111111111", source: "/work/checkout/.git", workflow: "review-changes", client: client}
	got := p.reviewed()
	if got.head != p.commit || got.checkout != "/work/checkout" || got.workflow != p.workflow || got.client != client {
		t.Errorf("reviewed = %+v", got)
	}
}

// TestJoinModeOf is the mode of each pair of judges and review join: a workflow with
// judges false limits the verdicts of its session to escalate, a review join or not, and
// a review join of a workflow that judges may not record passed.
func TestJoinModeOf(t *testing.T) {
	for _, c := range []struct {
		judges, review bool
		want           joinMode
	}{
		{true, false, joinJudges},
		{true, true, joinReviews},
		{false, false, joinNone},
		{false, true, joinNone},
	} {
		if got := joinModeOf(c.judges, c.review); got != c.want {
			t.Errorf("joinModeOf(%t, %t) = %d, want %d", c.judges, c.review, got, c.want)
		}
	}
	if joinMode(0) != joinNone {
		t.Errorf("the zero mode is %d, want joinNone", joinMode(0))
	}
}

// TestTheRuleOfTheMembersThatQoryFillsNeedsNeitherVerdictsNorAChecker is a run whose
// check has no checker and no verdict rule: with the types of a composed process.yaml
// that mark members, a push of such a type that sets one gets the line of the outbox, and
// a push that sets none, a verdict and a push of another type pass. A run whose types
// mark nothing stops no push.
func TestTheRuleOfTheMembersThatQoryFillsNeedsNeitherVerdictsNorAChecker(t *testing.T) {
	push := func(typ, content string) session.RunAPIRequest {
		return session.RunAPIRequest{Path: "/artifacts", Body: []byte(`{"type":"` + typ + `","name":"main","files":[{"filename":"a.json","content_base64":"` +
			base64.StdEncoding.EncodeToString([]byte(content)) + `"}]}`)}
	}
	check := func(what string, p *runPushChecks, req session.RunAPIRequest, want string) {
		t.Helper()
		r, err := p.runAPICheck(context.Background(), req)
		switch {
		case err != nil:
			t.Errorf("%s: error %v", what, err)
		case want == "" && r != nil:
			t.Errorf("%s: refusal %q, want none", what, r.Message)
		case want != "" && (r == nil || r.Message != want):
			t.Errorf("%s: got %+v, want the refusal %q", what, r, want)
		}
	}
	const line = "Remove base from the pull-request output: qory fills it at the push."
	p := &runPushChecks{}
	check("no types", p, push("pull-request", `{"base":1}`), "")
	if p.marksFill() {
		t.Error("a run with no types marks a member that qory fills")
	}
	p.setTypes([]exports.ProcessType{pullRequestSchemaType(t), {Name: "notes"}})
	if !p.marksFill() {
		t.Error("a run with a type that marks members marks none")
	}
	check("a marked member", p, push("pull-request", `{"title":"A","base":{}}`), line)
	check("another marked member", p, push("pull-request", `{"title":"A","branch":"x"}`), "Remove branch from the pull-request output: qory fills it at the push.")
	check("no marked member", p, push("pull-request", `{"title":"A"}`), "")
	check("a type that marks none", p, push("notes", `{"base":1}`), "")
	check("a verdict", p, session.RunAPIRequest{Path: "/verdict", Body: []byte(`{"verdict":"passed"}`)}, "")
	p.setTypes([]exports.ProcessType{{Name: "pull-request"}})
	if p.marksFill() {
		t.Error("a run whose types mark nothing marks a member that qory fills")
	}
	check("types that mark nothing", p, push("pull-request", `{"base":1}`), "")
}
