package cmd_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/qoryai/forager/event"
	"github.com/qoryai/forager/session"
	"github.com/qoryai/integrations/contracts"

	"github.com/qoryai/qory/cmd"
	"github.com/qoryai/qory/internal/proxygit/proxygittest"
)

// scopeDocker is the fake docker of [fakeDocker] whose scope check's container, the one
// whose create has --base, copies index.json of its snapshot and its read-only inputs.json
// beside the log, and runs as start: "exit N" prints out and exits N, "sleep" runs past
// any limit, and "engine" fails the create as an engine that is not reachable. The create
// of each scope check goes to the log it returns.
func scopeDocker(t *testing.T, start, out string) (string, string) {
	t.Helper()
	docker, _ := fakeDocker(t)
	dir := tempDir(t)
	log := filepath.Join(dir, "scope.log")
	writeFile(t, filepath.Join(dir, "output"), out)
	code := "0"
	if n, ok := strings.CutPrefix(start, "exit "); ok {
		code = n
	}
	script := filepath.Join(dir, "docker")
	writeFile(t, script, `#!/bin/sh
case "$1 $*" in
"create "*" --base "*)
	echo "$*" >> `+log+`
	files=$(echo "$*" | sed -n 's/.*src=\([^,]*\),dst=\/qory-push-check\/files,.*/\1/p')
	cp "$files/index.json" `+dir+`/index.json
	inputs=$(echo "$*" | sed -n 's/.*src=\([^,]*\),dst=[^ ,]*inputs.json,readonly.*/\1/p')
	test -z "$inputs" || cp "$inputs" `+dir+`/inputs.json
	: > `+dir+`/scope-$3
	if [ "`+start+`" = engine ]; then echo "Cannot connect to the Docker daemon" >&2; exit 1; fi
	echo c0ffee; exit 0 ;;
esac
case "$1" in
start)
	test -e `+dir+`/scope-$3 || exec `+docker+` "$@"
	if [ "`+start+`" = sleep ]; then exec sleep 30; fi
	cat `+dir+`/output; exit `+code+` ;;
inspect)
	test -e `+dir+`/scope-$4 || exec `+docker+` "$@"
	echo '{"Status":"exited","ExitCode":`+code+`,"Error":""}'; exit 0 ;;
esac
exec `+docker+` "$@"
`)
	if err := os.Chmod(script, 0o755); err != nil {
		t.Fatal(err)
	}
	return script, log
}

// scopedRepo is a [newPushRepo] at write access, whose workflow has the plan type
// change-plan, behind the wall of docker.
func scopedRepo(t *testing.T, docker string) *pushRepo {
	t.Helper()
	p := newPushRepo(t, "write")
	walledBy(t, docker)
	p.flags = []string{"--home", filepath.Join(tempDir(t), "home")}
	return p
}

// leavesApp is a session that leaves src/app.go.
func leavesApp(t *testing.T) func(string) {
	return func(dir string) { writeFile(t, filepath.Join(dir, "src", "app.go"), "package app\n") }
}

// wantsNoPush fails the test unless r closed failed with code and exit 1, its output has
// want, and the forge has no branch of the run.
func (p *pushRepo) wantsNoPush(t *testing.T, r pushed, code contracts.EndCode, want string) {
	t.Helper()
	if len(r.closes) != 1 || r.closes[0].State != event.StateFailed || r.closes[0].Reason != string(code) {
		t.Errorf("the run closed with %+v, want failed %s", r.closes, code)
	}
	wants(t, r.out, want)
	if head := p.branchHead(t); head != "" {
		t.Errorf("the forge has the branch at %s\n%s", head, r.out)
	}
}

// TestCommitsOutsideThePlanStopTheirPush is a session whose scope check exits 1 with its
// findings: nothing is pushed, the run ends push_scope_refused, and the line has the
// repository, the plan type, the commits and the findings. The check ran on the clone with
// --inputs at the session's inputs.json, read-only, --base at the session's start and --artifacts
// at the snapshot, read-only, and the clone writable.
func TestCommitsOutsideThePlanStopTheirPush(t *testing.T) {
	docker, log := scopeDocker(t, "exit 1", "src/app.go: outside the plan\n")
	p := scopedRepo(t, docker)
	r := p.run(t, leavesApp(t), nil)
	p.wantsNoPush(t, r, contracts.EndCodePushScopeRefused, "qory run: The commits do not pass the scope check of the session's plan, so qory pushed nothing.\n  Repository acme/site, plan type change-plan, commits "+p.first[:12]+" to ")
	wants(t, r.out, ".\n  src/app.go: outside the plan\n")
	created := checkLog(t, log)
	for _, want := range []string{"/modules/hello/checks/scope.sh example.com/agent:1 --inputs ", "/in/inputs.json --base " + p.first + " --artifacts /qory-push-check/files\n", "/in/inputs.json,readonly", "/clone,dst=/qory-push-check/artifacts ", "/artifacts,dst=/qory-push-check/files,readonly", " --network none "} {
		if !strings.Contains(created, want) {
			t.Errorf("the scope check's create lacks %q:\n%s", want, created)
		}
	}
	// The check's copy of inputs.json has the paths of its container, so the harness's scope
	// verb finds its checkout and its snapshot.
	data, err := os.ReadFile(filepath.Join(filepath.Dir(log), "inputs.json"))
	if err != nil {
		t.Fatal(err)
	}
	var inputs struct {
		Qory struct {
			StartCommits   []struct{ Path, Commit string } `json:"start_commits"`
			StartArtifacts string                          `json:"start_artifacts"`
		}
	}
	if err := json.Unmarshal(data, &inputs); err != nil {
		t.Fatal(err)
	}
	if got := inputs.Qory.StartCommits; len(got) != 1 || got[0].Path != "/qory-push-check/artifacts" || got[0].Commit != p.first || inputs.Qory.StartArtifacts != "/qory-push-check/files" {
		t.Errorf("the check's inputs.json has %s, want start_commits with /qory-push-check/artifacts at %s and start_artifacts /qory-push-check/files", data, p.first)
	}
}

// TestCommitsInThePlanPush is a session that pulled artifacts and left files, whose scope
// check passes: the push lands.
func TestCommitsInThePlanPush(t *testing.T) {
	docker, log := scopeDocker(t, "exit 0", "")
	p := scopedRepo(t, docker)
	r := p.run(t, func(dir string) {
		writeFile(t, filepath.Join(dir, ".qory", "artifacts", "index.json"), "{\"artifacts\":[]}\n")
		writeFile(t, filepath.Join(dir, "src", "app.go"), "package app\n")
	}, nil)
	r.wantsClose(t, event.StateSucceeded, 0)
	if p.branchHead(t) == "" || checkLog(t, log) == "" {
		t.Errorf("the push did not land after a scope check:\n%s", r.out)
	}
}

// TestAWorkflowWithNoPlanPushesNoChangedFile is a workflow with no plan: a commit that
// changes src/app.go stops the push with push_scope_refused and runs no container; one
// that changes only a file under .qory/ passes.
func TestAWorkflowWithNoPlanPushesNoChangedFile(t *testing.T) {
	docker, log := scopeDocker(t, "exit 1", "")
	p := scopedRepo(t, docker)
	t.Cleanup(cmd.SetPlan("hello", ""))
	r := p.run(t, func(dir string) {
		leavesApp(t)(dir)
		commitAll(t, dir, "Add the app")
	}, nil)
	p.wantsNoPush(t, r, contracts.EndCodePushScopeRefused, "qory run: this workflow has no plan, so its commits may change no file outside .qory/; qory pushed nothing.\n  Workflow hello. Repository acme/site. Commit ")
	wants(t, r.out, " changes src/app.go.\n")
	if got := checkLog(t, log); got != "" {
		t.Errorf("a scope check's container ran:\n%s", got)
	}
}

// TestAReadTargetsCommitPassesTheScopeCheck is a run with no plan and the read target
// acme/lib, in which the agent commits a change of lib.txt: the scope check skips acme/lib, so
// the target's commit, which changes only .qory/, is pushed, and acme/lib gets no branch.
// inputs.json has two entries in start_commits: the working folder, and the read target's
// folder with read_only true.
func TestAReadTargetsCommitPassesTheScopeCheck(t *testing.T) {
	docker, _ := scopeDocker(t, "exit 0", "")
	p := scopedRepo(t, docker)
	t.Cleanup(cmd.SetPlan("hello", ""))
	p.h.server.Repository(t, "acme/lib", "main", map[string]string{"lib.txt": "lib\n"})
	libBare := filepath.Join(p.h.server.Root, "acme", "lib.git")
	proxygittest.Git(t, libBare, "config", "http.receivepack", "true")
	p.repositories = "acme/site,acme/lib"
	type start struct {
		Path     string
		ReadOnly bool `json:"read_only"`
	}
	var starts []start
	p.mountsOf = func(spec session.SessionSpec) {
		for _, m := range spec.Mounts {
			data, err := os.ReadFile(filepath.Join(m.Path, "inputs.json"))
			if !m.ReadOnly || filepath.Base(m.Path) != "in" || err != nil {
				continue
			}
			var inputs struct {
				Qory struct {
					StartCommits []start `json:"start_commits"`
				}
			}
			if err := json.Unmarshal(data, &inputs); err != nil {
				t.Fatal(err)
			}
			starts = append(starts, inputs.Qory.StartCommits...)
		}
	}
	r := p.run(t, func(dir string) {
		writeFile(t, filepath.Join(dir, ".qory", "build", "notes.md"), "notes\n")
		commitAll(t, dir, "Add notes")
		lib := filepath.Join(dir, ".qory", "repositories", "acme", "lib")
		writeFile(t, filepath.Join(lib, "lib.txt"), "changed\n")
		commitAll(t, lib, "Change lib")
	}, nil)
	r.wantsClose(t, event.StateSucceeded, 0)
	if p.branchHead(t) == "" {
		t.Errorf("the target's branch is missing on the forge\n%s", r.out)
	}
	lacks(t, r.out, "Repository acme/lib")
	if got := proxygittest.Git(t, libBare, "for-each-ref", "refs/heads/qory/"); got != "" {
		t.Errorf("acme/lib has %s", got)
	}
	lib := filepath.Join(".qory", "repositories", "acme", "lib")
	if len(starts) != 2 || filepath.Base(starts[0].Path) != filepath.Base(p.h.dir) || starts[0].ReadOnly ||
		starts[1].Path != filepath.Join(starts[0].Path, lib) || !starts[1].ReadOnly {
		t.Errorf("start_commits has %+v, want the working folder %s, then its %s with read_only true", starts, p.h.dir, lib)
	}
}

// TestAScopeCheckThatDoesNotPassStopsEveryPush is each way a scope check fails closed: an
// exit 2 or 3 ends harness_invalid, with a cause also when the check printed nothing, a check past its limit push_scope_refused, a home with no
// scope-checks.json harness_invalid, a clone that fails repository_check_failed, and an
// engine that fails machine_setup_invalid. Nothing is pushed.
func TestAScopeCheckThatDoesNotPassStopsEveryPush(t *testing.T) {
	notRun := "qory run: qory could not run the scope check of the session's plan, so it pushed nothing.\n  Repository acme/site.\n  Cause: "
	for _, c := range []struct {
		name, start string
		code        contracts.EndCode
		want        string
		setUp       func(t *testing.T)
		silent      bool
	}{
		{name: "exit 2", start: "exit 2", code: contracts.EndCodeHarnessInvalid, want: "qory run: The scope check of the session's plan ended with an error, so qory pushed nothing.\n  Repository acme/site.\n  Cause: usage: scope --plan\n"},
		{name: "exit 3", start: "exit 3", code: contracts.EndCodeHarnessInvalid, want: "  Cause: usage: scope --plan\n"},
		{name: "exit 2 with no output", start: "exit 2", code: contracts.EndCodeHarnessInvalid, want: "  Repository acme/site.\n  Cause: The check exited with 2 and printed nothing.\n", silent: true},
		{name: "a timeout", start: "sleep", code: contracts.EndCodePushScopeRefused, want: "qory run: The scope check of the session's plan did not end within 30 seconds; qory pushed nothing.\n  Repository acme/site.\n",
			setUp: func(t *testing.T) { t.Cleanup(cmd.SetScopeCheckLimit(300 * time.Millisecond)) }},
		{name: "no scope-checks.json", start: "exit 0", code: contracts.EndCodeHarnessInvalid, want: notRun + "the home has no scope checks, so no module declares one for the plan type change-plan.\n",
			setUp: func(t *testing.T) { t.Cleanup(cmd.SetNoScopeChecks()) }},
		{name: "a failed clone", start: "exit 0", code: contracts.EndCodeRepositoryCheckFailed, want: notRun + "git init failed: no space left.\n",
			setUp: func(t *testing.T) { t.Cleanup(cmd.SetScopeClone(errors.New("git init failed: no space left"))) }},
		{name: "a failed engine", start: "engine", code: contracts.EndCodeMachineSetupInvalid, want: notRun + "the engine did not create the check's container: Cannot connect to the Docker daemon"},
	} {
		t.Run(c.name, func(t *testing.T) {
			out := "usage: scope --plan\n"
			if c.silent {
				out = ""
			}
			docker, _ := scopeDocker(t, c.start, out)
			p := scopedRepo(t, docker)
			if c.setUp != nil {
				c.setUp(t)
			}
			r := p.run(t, leavesApp(t), nil)
			p.wantsNoPush(t, r, c.code, c.want)
		})
	}
}

// TestEachSessionsScopeCheckStartsAtItsStart is a shared run of two sessions with a plan:
// session 1's commits are checked from the run's start, and session 2's from the commit
// that session 1 pushed.
func TestEachSessionsScopeCheckStartsAtItsStart(t *testing.T) {
	p, _ := sharedPushRepo(t, laterAnswer(2, "claude", "example-provider-2", 30))
	p.noOutput = true
	docker, log := scopeDocker(t, "exit 0", "")
	walledBy(t, docker)
	var heads []string
	r := p.run(t, func(d string) {
		writeFile(t, filepath.Join(d, "n"+strconv.Itoa(len(heads))+".txt"), "n\n")
		commitAll(t, d, "Add a file")
		heads = append(heads, gitHead(t, d))
	}, numbered())
	r.wantsClose(t, event.StateSucceeded, 0)
	var bases []string
	for _, line := range strings.Split(strings.TrimSpace(checkLog(t, log)), "\n") {
		_, base, _ := strings.Cut(line, " --base ")
		base, _, _ = strings.Cut(base, " ")
		bases = append(bases, base)
	}
	if len(heads) != 2 || len(bases) != 2 || bases[0] != p.first || bases[1] != heads[0] {
		t.Errorf("the scope checks' bases are %v, want %s and the head of session 1, %v\n%s", bases, p.first, heads, r.out)
	}
}

// TestAScopeCheckerMadeInSession2GetsTheSessionsInputs is a shared run whose home declares no scope
// check for session 1 and one for session 2, and whose session 1 commits nothing: the scope checker
// is made in session 2, and the check of session 2's push gets --inputs and a read-only inputs.json.
func TestAScopeCheckerMadeInSession2GetsTheSessionsInputs(t *testing.T) {
	p, _ := sharedPushRepo(t, laterAnswer(2, "claude", "example-provider-2", 30))
	p.noOutput = true
	docker, log := scopeDocker(t, "exit 0", "")
	walledBy(t, docker)
	t.Cleanup(cmd.SetScopeChecksFromSession2())
	n := 0
	r := p.run(t, func(d string) {
		if n++; n == 2 {
			writeFile(t, filepath.Join(d, "n.txt"), "n\n")
			commitAll(t, d, "Add a file")
		}
	}, numbered())
	r.wantsClose(t, event.StateSucceeded, 0)
	lines := strings.Split(strings.TrimSpace(checkLog(t, log)), "\n")
	if len(lines) != 1 || !strings.Contains(lines[0], " --inputs ") || !strings.Contains(lines[0], "/in/inputs.json,readonly") {
		t.Errorf("the scope checks' creates are %q, want one with --inputs and a read-only inputs.json\n%s", lines, r.out)
	}
}

// TestTheScopeCheckReadsTheLaunchSnapshot is a session whose agent writes a newer plan into
// .qory/artifacts of the checkout, while the run API's index changes after the launch: the
// scope check reads the index of the session's launch snapshot, as the agent read it in
// the inputs folder.
func TestTheScopeCheckReadsTheLaunchSnapshot(t *testing.T) {
	docker, log := scopeDocker(t, "exit 0", "")
	p := scopedRepo(t, docker)
	p.api.index = func(n int, w http.ResponseWriter) bool {
		fmt.Fprintf(w, `{"version":1,"read":%d,"artifacts":[]}`, n)
		return true
	}
	var launched string
	p.mountsOf = func(spec session.SessionSpec) {
		for _, m := range spec.Mounts {
			if data, err := os.ReadFile(filepath.Join(m.Path, "start-artifacts", "index.json")); err == nil {
				launched = string(data)
			}
		}
	}
	r := p.run(t, func(dir string) {
		writeFile(t, filepath.Join(dir, ".qory", "artifacts", "index.json"), `{"version":1,"read":99,"artifacts":[]}`)
		leavesApp(t)(dir)
	}, nil)
	r.wantsClose(t, event.StateSucceeded, 0)
	checked := checkLog(t, filepath.Join(filepath.Dir(log), "index.json"))
	if launched == "" || checked != launched {
		t.Errorf("the scope check read %q, want the launch snapshot %q", checked, launched)
	}
}

// TestALaunchSnapshotThatFailsStopsTheSession is a run whose read of the artifact index for
// the launch snapshot fails: the agent does not start, and the run closes run_api_failed.
func TestALaunchSnapshotThatFailsStopsTheSession(t *testing.T) {
	docker, _ := scopeDocker(t, "exit 0", "")
	p := scopedRepo(t, docker)
	p.api.index = func(n int, w http.ResponseWriter) bool {
		if n < 2 {
			return false
		}
		failing(w, http.StatusInternalServerError, "internal", "")
		return true
	}
	joined := false
	r := p.run(t, func(string) { joined = true }, nil)
	if joined || len(r.closes) != 1 || r.closes[0].Reason != string(contracts.EndCodeRunAPIFailed) {
		t.Errorf("joined %v, closed %+v, want no join and run_api_failed\n%s", joined, r.closes, r.out)
	}
	wants(t, r.out, "qory run: The fetch of the session's start artifacts failed, so the agent did not start.\n  Cause: ")
}
