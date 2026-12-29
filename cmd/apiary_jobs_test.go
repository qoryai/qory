//go:build unix

package cmd_test

import (
	"bufio"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/qoryai/qory/cmd"
	"github.com/qoryai/qory/internal/member/membertest"
	"github.com/qoryai/qory/internal/membersession"
	"github.com/qoryai/qory/internal/testenv"
)

const (
	checkStarted = "Started. Call get_result."
	runBuild     = `{"args":["run","build"]}`
	stillRuns    = "Still running: run build, since "
)

// newHome is a composed home whose checks script prints its arguments. lint is red, types has
// a long output, tools runs a tool of the project, env prints its .env, and build runs until it is stopped: the ids of its two processes are then in
// the file pids of the home.
func newHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	script := filepath.Join(home, "skills", "running-a-workflow", "checks.cjs")
	if err := os.MkdirAll(filepath.Dir(script), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(script, []byte(`#!/bin/sh
echo "$@"
case "$2" in
tools) acme-test ;;
lint) echo "Remove the unused variable: main.go:3." >&2; exit 1 ;;
types) i=0; while [ $i -lt 4000 ]; do echo "line $i of many"; i=$((i+1)); done ;;
env) cat .env; exit 1 ;;
build) sleep 300 & echo "$$ $!" >"`+home+`/pids.new"; mv "`+home+`/pids.new" "`+home+`/pids"; wait ;;
esac
`), 0o755); err != nil {
		t.Fatal(err)
	}
	return home
}

// startCheckSession is a program that took work item 341, whose run has the composed home.
func startCheckSession(t *testing.T, home string, wait time.Duration) memberSession {
	t.Helper()
	root := newCheckout(t)
	s, _ := memberServer(t)
	t.Cleanup(cmd.SetMemberHome(home, wait))
	s.Reply(http.MethodPost, takePath, answer(t, "run"))
	p := openProgram(t, s, "claude-code", "")
	p.want("take", take341, taken341)
	return memberSession{Server: s, program: p, root: root}
}

// processes are the processes of the check build, once it runs.
func processes(t *testing.T, home string) (pids []int) {
	t.Helper()
	var b []byte
	for range 1000 {
		var err error
		if b, err = os.ReadFile(filepath.Join(home, "pids")); err == nil {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	for _, field := range strings.Fields(string(b)) {
		pid, err := strconv.Atoi(field)
		if err != nil {
			t.Fatal(err)
		}
		pids = append(pids, pid)
	}
	if len(pids) != 2 {
		t.Fatalf("the check has the processes %v", pids)
	}
	return pids
}

// wantEnded fails when a process of pids still runs.
func wantEnded(t *testing.T, pids []int) {
	t.Helper()
	for _, pid := range pids {
		ended := false
		for range 500 {
			if ended = testenv.Ended(pid); ended {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		if !ended {
			t.Errorf("the process %d of the check still runs", pid)
		}
	}
}

// TestRunCheck has the output and the exit status of the checks script for its arguments.
func TestRunCheck(t *testing.T) {
	home := newHome(t)
	s := startCheckSession(t, home, time.Minute)
	inputs := " --inputs " + home + "/inputs.json"
	for arguments, want := range map[string]string{
		`{"args":["run","targeted","a_test.go","b c_test.go","--folder","docs"]}`: "run targeted a_test.go b c_test.go --folder docs" + inputs + "\nExit status: 0",
		`{"args":["demo","run","checkout-1"]}`:                                    "demo run checkout-1" + inputs + "\nExit status: 0",
		`{"args":["run","lint"]}`:                                                 "run lint" + inputs + "\nRemove the unused variable: main.go:3.\nExit status: 1",
	} {
		s.want("run_checks", arguments, checkStarted)
		s.want("get_result", `{}`, want)
		s.want("get_result", `{}`, want)
	}

	s.want("run_checks", `{"args":["run","types"]}`, checkStarted)
	text, failed := s.call("get_result", `{}`)
	first, rest, _ := strings.Cut(text, "\n")
	log := strings.TrimSuffix(strings.TrimPrefix(first, "Only the end of the output is here. The log is "), ".")
	if b, err := os.ReadFile(log); failed || err != nil || !strings.Contains(string(b), "line 0 of many\n") {
		t.Errorf("the log is not in %q: %v", first, err)
	}
	if len(rest) > 30_100 || !strings.HasSuffix(rest, "line 3999 of many\nExit status: 0") {
		t.Errorf("the output has %d bytes and ends with %q", len(rest), rest[max(0, len(rest)-60):])
	}
}

// TestRunCheckRefused starts no check without a run or a composed home, with no arguments
// and with the --inputs that qory adds.
func TestRunCheckRefused(t *testing.T) {
	newCheckout(t)
	s, _ := memberServer(t)
	p := openProgram(t, s, "claude-code", "")
	p.fails("run_checks", runBuild, workEnded)
	p.fails("get_result", `{}`, workEnded)
	s.Reply(http.MethodPost, takePath, answer(t, "run"))
	p.want("take", take341, taken341)
	p.fails("run_checks", runBuild, "Take the work item again, then run this again.")
	for _, arguments := range []string{`{}`, `{"args":[]}`, `{"args":["run","lint","--inputs","other.json"]}`} {
		p.fails("run_checks", arguments, "Give args the words after checks.cjs, without --inputs: qory adds it.")
	}
}

// TestCheckEnds has a check run until its work item is handed back, another run takes its
// place, or the program closes.
func TestCheckEnds(t *testing.T) {
	for name, end := range map[string]func(memberSession){
		"hand back": func(s memberSession) {
			s.Reply(http.MethodPost, handBackPath, membertest.Reply{Status: http.StatusNoContent})
			s.want("hand_back", `{}`, "Work item 341 is handed back.")
		},
		"another run": func(s memberSession) {
			s.Reply(http.MethodPost, takePath, answer(s.t, "run", takenRun, otherRun))
			s.want("take", take341, taken341)
			s.want("get_result", `{}`, taken341)
		},
		"closed": func(s memberSession) { s.close() },
	} {
		t.Run(name, func(t *testing.T) {
			home := newHome(t)
			s := startCheckSession(t, home, time.Millisecond)
			s.want("run_checks", runBuild, checkStarted)
			pids := processes(t, home)
			if text, failed := s.call("get_result", `{}`); failed || !strings.HasPrefix(text, stillRuns) {
				t.Errorf("failed is %v, and the text is %q", failed, text)
			}
			s.fails("run_checks", runBuild, "Call get_result until it ends, then try again: other work still runs.")
			// The same run goes on with its check.
			s.want("take", take341, taken341)
			if text, _ := s.call("get_result", `{}`); !strings.HasPrefix(text, stillRuns) {
				t.Errorf("after a take of the same run: %q", text)
			}
			end(s)
			wantEnded(t, pids)
		})
	}
}

// serverProcess is a qory apiary mcp in a process of its own.
type serverProcess struct {
	*program
	server *exec.Cmd
}

// startServer starts qory apiary mcp in the working directory as a separate process, whose
// takes give the composed home.
func startServer(t *testing.T, s *membertest.Server, name, home string) serverProcess {
	t.Helper()
	server := exec.Command(os.Args[0], "-test.run=^$")
	server.Env = append(os.Environ(), "QORY_TEST_APIARY_MCP="+s.URL, "QORY_TEST_APIARY_MCP_HOME="+home)
	in, err := server.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := server.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := server.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = server.Process.Kill(); _ = server.Wait() })
	p := &program{t: t, in: in, lines: bufio.NewScanner(out)}
	p.initialize(name)
	return serverProcess{p, server}
}

// result is the text of get_result at the end of the job.
func (p serverProcess) result() string {
	p.t.Helper()
	for range 1000 {
		if text, _ := p.call("get_result", `{}`); !strings.HasPrefix(text, "Still running: ") {
			return text
		}
		time.Sleep(10 * time.Millisecond)
	}
	p.t.Fatal("the job does not end")
	return ""
}

// TestCheckEndsWithASignal stops qory apiary mcp, a separate process, while a check runs.
func TestCheckEndsWithASignal(t *testing.T) {
	for _, sig := range []syscall.Signal{syscall.SIGTERM, syscall.SIGINT, syscall.SIGHUP} {
		t.Run(fmt.Sprint(sig), func(t *testing.T) {
			newCheckout(t)
			s, _ := memberServer(t)
			s.Reply(http.MethodPost, takePath, answer(t, "run"))
			home := newHome(t)
			p := startServer(t, s, "claude-code", home)
			p.want("take", take341, taken341)
			p.want("run_checks", runBuild, checkStarted)
			pids := processes(t, home)
			if err := p.server.Process.Signal(sig); err != nil {
				t.Fatal(err)
			}
			if m, more := p.read(); more {
				t.Errorf("the server sent %v", m)
			}
			if err := p.server.Wait(); err != nil {
				t.Errorf("the server ended with %v", err)
			}
			wantEnded(t, pids)
		})
	}
}

// twoServers are the server of Codex's main agent, which took work item 341, and the server
// that Codex starts for an agent of it, in one checkout.
func twoServers(t *testing.T, home string) (s *membertest.Server, first, second serverProcess) {
	t.Helper()
	newCheckout(t)
	s, _ = memberServer(t)
	s.Reply(http.MethodPost, takePath, answer(t, "run"))
	first, second = startServer(t, s, "codex-mcp-client", home), startServer(t, s, "codex-mcp-client", home)
	second.fails("run_checks", runBuild, workEnded)
	second.fails("get_result", `{}`, workEnded)
	first.want("take", take341, taken341)
	return s, first, second
}

const (
	otherWorkRuns = "Try again in a minute: other work still runs."
	runLint       = `{"args":["run","lint"]}`
)

// TestCheckOfAnAgentWithItsServer runs checks in the server without a take, one at a time with
// those of the other.
func TestCheckOfAnAgentWithItsServer(t *testing.T) {
	home := newHome(t)
	s, first, second := twoServers(t, home)
	lint := "run lint --inputs " + home + "/inputs.json\nRemove the unused variable: main.go:3.\nExit status: 1"
	second.fails("get_result", `{}`, "Start it first: nothing is running, and there is no result.")
	second.want("run_checks", runLint, checkStarted)
	if got := second.result(); got != lint {
		t.Errorf("got %q, want %q", got, lint)
	}
	first.want("get_result", `{}`, taken341)

	second.want("run_checks", runBuild, checkStarted)
	pids := processes(t, home)
	first.fails("run_checks", runLint, otherWorkRuns)
	second.fails("run_checks", runLint, "Call get_result until it ends, then try again: other work still runs.")

	// The agent cannot hand back, and the call does not end its check.
	if text, failed := second.call("hand_back", `{}`); !failed {
		t.Errorf("the second server handed back: %q", text)
	}
	if testenv.Ended(pids[0]) {
		t.Error("the check ended")
	}
	s.Reply(http.MethodPost, handBackPath, membertest.Reply{Status: http.StatusNoContent})
	first.want("hand_back", `{}`, "Work item 341 is handed back.")
	wantEnded(t, pids)
	second.fails("get_result", `{}`, workEnded)
	second.fails("run_checks", runLint, workEnded)

	// Another run in the same checkout.
	s.Reply(http.MethodPost, takePath, answer(t, "run", takenRun, otherRun))
	first.want("take", take341, taken341)
	second.fails("get_result", `{}`, "Start it first: nothing is running, and there is no result.")
	if err := os.Remove(filepath.Join(home, "pids")); err != nil {
		t.Fatal(err)
	}
	first.want("run_checks", runBuild, checkStarted)
	pids = processes(t, home)
	second.fails("run_checks", runLint, otherWorkRuns)
	first.want("hand_back", `{}`, "Work item 341 is handed back.")
	wantEnded(t, pids)
}

// TestCheckOfAnAgentWhoseServerDied kills the second server in a check: the next check of
// the run, or the next take or hand back of it, ends the commands. The two last also remove
// the copy that the first server left.
func TestCheckOfAnAgentWhoseServerDied(t *testing.T) {
	// killed kills the first server, and has a third one do last, after which nothing is left.
	killed := func(t *testing.T, s *membertest.Server, first serverProcess, home string, last func(third serverProcess)) {
		root, err := os.Getwd()
		if err != nil {
			t.Fatal(err)
		}
		run, _, err := membersession.LiveRun(root)
		if err != nil || run == "" {
			t.Fatalf("the run is in %q: %v", run, err)
		}
		// The copy of a commit that the first server made, and a Docker that has nothing of it.
		left := run.Path("qory-job-left")
		if err := os.MkdirAll(filepath.Join(left, "clone"), 0o700); err != nil {
			t.Fatal(err)
		}
		bin := t.TempDir()
		writeFile(t, filepath.Join(bin, "docker"), "#!/bin/sh\n")
		if err := os.Chmod(filepath.Join(bin, "docker"), 0o755); err != nil {
			t.Fatal(err)
		}
		t.Setenv("PATH", bin+string(filepath.ListSeparator)+os.Getenv("PATH"))
		if err := errors.Join(first.server.Process.Kill(), first.server.Wait()); err == nil {
			t.Error("the first server ended by itself")
		}
		// Without a program that has the run, an agent's server starts nothing.
		third := startServer(t, s, "codex-mcp-client", home)
		third.fails("run_checks", runLint, workEnded)
		last(third)
		if _, err := os.Stat(left); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("the copy is still there: %v", err)
		}
	}
	for name, next := range map[string]func(t *testing.T, s *membertest.Server, first serverProcess, home string){
		"next check": func(_ *testing.T, _ *membertest.Server, first serverProcess, _ string) {
			first.want("run_checks", runLint, checkStarted)
		},
		"next take": func(t *testing.T, s *membertest.Server, first serverProcess, home string) {
			killed(t, s, first, home, func(third serverProcess) { third.want("take", take341, taken341) })
		},
		"hand back": func(t *testing.T, s *membertest.Server, first serverProcess, home string) {
			s.Reply(http.MethodPost, handBackPath, membertest.Reply{Status: http.StatusNoContent})
			killed(t, s, first, home, func(third serverProcess) { third.want("hand_back", `{}`, "Work item 341 is handed back.") })
		},
	} {
		t.Run(name, func(t *testing.T) {
			home := newHome(t)
			s, first, second := twoServers(t, home)
			second.want("run_checks", runBuild, checkStarted)
			pids := processes(t, home)
			_ = second.server.Process.Kill()
			_ = second.server.Wait()
			if testenv.Ended(pids[0]) {
				t.Fatal("the check ended with its server")
			}
			next(t, s, first, home)
			wantEnded(t, pids)
		})
	}
}

// TestCheckOfAnAgentWithoutAHome has a take that gives no composed home.
func TestCheckOfAnAgentWithoutAHome(t *testing.T) {
	_, _, second := twoServers(t, "")
	second.fails("run_checks", runLint, "Take the work item again, then run this again.")
}

// TestCheckMasksTheKeysOfTheCheckout has a check that prints the .env that worktree.copy names,
// in the server that took the work item and in that of an agent.
func TestCheckMasksTheKeysOfTheCheckout(t *testing.T) {
	home := newHome(t)
	_, first, second := twoServers(t, home)
	writeFile(t, "qory.yaml", "worktree:\n  copy: [.env]\n")
	writeFile(t, ".env", "MAIL_API_KEY=plain-words-of-checkout\nTHEME=dark\n")
	for _, server := range []serverProcess{first, second} {
		server.want("run_checks", `{"args":["run","env"]}`, checkStarted)
		if got, want := server.result(), "run env --inputs "+home+"/inputs.json\nMAIL_API_KEY=***\nTHEME=dark\nExit status: 1"; got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	}
}

// TestHandBackClearsTheRun: the results of the steps before the session go with a hand back, and
// a state file of the run that cannot be read does not stop one.
func TestHandBackClearsTheRun(t *testing.T) {
	for name, damaged := range map[string]bool{"after the take": false, "with a damaged state": true} {
		t.Run(name, func(t *testing.T) {
			home := newHome(t)
			s, first, _ := twoServers(t, home)
			root, err := os.Getwd()
			if err != nil {
				t.Fatal(err)
			}
			run, _, err := membersession.LiveRun(root)
			if err != nil || run == "" {
				t.Fatalf("the run is in %q: %v", run, err)
			}
			steps := run.Path("steps")
			writeFile(t, filepath.Join(steps, "results", "result.json"), "{}")
			server := first
			if damaged {
				_ = first.server.Process.Kill()
				_ = first.server.Wait()
				writeFile(t, run.Path("state.json"), "{")
				server = startServer(t, s, "codex-mcp-client", home)
			}
			s.Reply(http.MethodPost, handBackPath, membertest.Reply{Status: http.StatusNoContent})
			server.want("hand_back", `{}`, "Work item 341 is handed back.")
			if _, err := os.Stat(steps); !damaged && !errors.Is(err, fs.ErrNotExist) {
				t.Errorf("the results of the steps are still there: %v", err)
			}
			server.want("hand_back", `{}`, "Nothing to hand back: this folder has no work item.")
		})
	}
}

// TestCheckHasTheToolsOfTheCheckout has the tools of a Python environment in the checkout, on
// the PATH of the program: the check finds them, and qory runs none of them. What they print of
// the keys of the program is masked.
func TestCheckHasTheToolsOfTheCheckout(t *testing.T) {
	root := newCheckout(t)
	bin := filepath.Join(root, ".venv", "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	for name, script := range map[string]string{"acme-test": "echo 3 passed $SHOP_API_KEY", "git": "touch " + filepath.Join(root, ".venv", "ran")} {
		if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\n"+script+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	writeFile(t, filepath.Join(root, ".git", "info", "exclude"), ".venv\n.qory\n")
	t.Setenv("PATH", bin+string(filepath.ListSeparator)+os.Getenv("PATH"))
	t.Setenv("SHOP_API_KEY", "plain-words-of-shell")
	home := newHome(t)
	s, _ := memberServer(t)
	t.Cleanup(cmd.SetMemberHome(home, time.Minute))
	s.Reply(http.MethodPost, takePath, answer(t, "run"))
	p := openProgram(t, s, "claude-code", "")
	p.want("take", take341, taken341)
	p.want("run_checks", `{"args":["run","tools"]}`, checkStarted)
	p.want("get_result", `{}`, "run tools --inputs "+home+"/inputs.json\n3 passed ***\nExit status: 0")
	if _, err := os.Stat(filepath.Join(root, ".venv", "ran")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("qory ran the git of the checkout: %v", err)
	}
}
