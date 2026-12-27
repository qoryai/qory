package cmd_test

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/qoryai/forager/event"

	"github.com/qoryai/qory/cmd"
	rt "github.com/qoryai/qory/internal/runtimeinstall/runtimeinstalltest"
)

// composeStepEnds fails the test unless steps, as [stepRecord.shown] has them, end with a
// compose step whose last line is line, failed with 1, and then the run's close, failed
// with -1: the step's log has the failure before the run closes.
func composeStepEnds(t *testing.T, steps []string, line string) {
	t.Helper()
	composes := 0
	for _, s := range steps {
		if strings.Contains(s, " started compose: ") {
			composes++
		}
	}
	n := len(steps)
	if composes == 0 || n < 4 {
		t.Fatalf("the steps:\n%s\nwant a compose step", strings.Join(steps, "\n"))
	}
	k, _, _ := strings.Cut(steps[n-2], " ")
	want := []string{k + " log: " + line, k + " exited failed 1", "closed failed runtime_install_failed -1"}
	if got := steps[n-3:]; strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("the steps end:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	started := -1
	for i, s := range steps {
		if strings.HasPrefix(s, k+" started ") {
			started = i
		}
	}
	if started < 0 || !strings.HasPrefix(steps[started], k+" started compose: compose the harness") {
		t.Fatalf("step %s is not the compose:\n%s", k, strings.Join(steps, "\n"))
	}
}

// onceIn fails the test unless out has want exactly once.
func onceIn(t *testing.T, out, want string) {
	t.Helper()
	if n := strings.Count(out, want); n != 1 {
		t.Fatalf("the output has %q %d times, want once:\n%s", want, n, out)
	}
}

// TestARefusedInstallEndsTheComposeStepWithTheGatewaysLine runs claude, from a run key
// and from a run code, through a host proxy that refuses every request with the
// gateway's 403 and its line, as the run's gateway does for a registry on a private
// address that the node's policy does not list. The compose step's last line is the
// install's cause and then the gateway's line, whole, the step ends failed with 1, and
// only then the run closes, failed with runtime_install_failed and -1. qory run prints the
// same lines once, and starts no session.
func TestARefusedInstallEndsTheComposeStepWithTheGatewaysLine(t *testing.T) {
	t.Run("from a run key", func(t *testing.T) {
		reg, proxy := rt.StartRegistry(t), rt.StartProxy(t)
		reg.PublishPlain("2.1.320")
		proxy.Refuse(rt.GatewayRefusal)
		r := runInstalling(t, installSetup{reg: reg, proxy: proxy, walled: true})
		if len(r.joins) != 0 || cmd.ExitCode(r.err) != 1 {
			t.Fatalf("%d joins, %v (exit %d)\n%s", len(r.joins), r.err, cmd.ExitCode(r.err), r.out)
		}
		line := "qory run: shared/runtimes/claude:newest returned 403\n" + rt.GatewayRefusal
		composeStepEnds(t, r.steps, line)
		onceIn(t, r.out, line)
		onceIn(t, r.out, rt.GatewayRefusal)
	})
	t.Run("from a run code", func(t *testing.T) {
		reg, proxy := rt.StartRegistry(t), rt.StartProxy(t)
		reg.PublishPlain("2.1.320")
		proxy.Refuse(rt.GatewayRefusal)
		var record stepRecord
		lines := "registry " + reg.Host() + "\napiary " + reg.Instance() + "\nruntimes " + filepath.Join(t.TempDir(), "runtimes") + "\n"
		out, err := runCodeInstallingTo(t, lines, proxy, "", &record)
		if cmd.ExitCode(err) != 1 {
			t.Fatalf("%v (exit %d)\n%s", err, cmd.ExitCode(err), out)
		}
		line := "qory run: shared/runtimes/claude:newest returned 403; the code is used\n" + rt.GatewayRefusal
		composeStepEnds(t, record.shown(), strings.Replace(line, "; the code is used", "", 1))
		onceIn(t, out, line)
		onceIn(t, out, rt.GatewayRefusal)
	})
}

// TestTheInstalledLineIsInTheComposeStep runs claude from a run key, which installs
// claude 2.1.320 from the registry: the compose step's log has "qory run: installed
// claude 2.1.320" once, the step succeeds, and qory run prints the line once.
func TestTheInstalledLineIsInTheComposeStep(t *testing.T) {
	reg, proxy := rt.StartRegistry(t), rt.StartProxy(t)
	reg.PublishPlain("2.1.320")
	r := runInstalling(t, installSetup{reg: reg, proxy: proxy, walled: true})
	r.joined(t)
	k, installed := "", 0
	for _, s := range r.steps {
		if n, rest, _ := strings.Cut(s, " "); strings.HasPrefix(rest, "started compose: ") {
			k = n
		}
		if strings.HasSuffix(s, " log: qory run: installed claude 2.1.320\n") {
			installed++
			if !strings.HasPrefix(s, k+" log: ") || k == "" {
				t.Errorf("the line %q is not in the compose step", s)
			}
		}
	}
	if installed != 1 || !slices.Contains(r.steps, k+" exited succeeded 0") {
		t.Fatalf("the steps:\n%s\nwant the installed line once in a compose step that succeeds", strings.Join(r.steps, "\n"))
	}
}

// claudeNpmRefusingCodex is an npm stub of Claude Code, as [bothNpm] has it, whose every
// request for Codex's package gets the gateway's 403 and its line, as the run's gateway
// refuses a host.
func claudeNpmRefusingCodex(t *testing.T, claude *rt.Npm) string {
	t.Helper()
	u, err := url.Parse(claude.URL())
	if err != nil {
		t.Fatal(err)
	}
	claudeNpm := httputil.NewSingleHostReverseProxy(u)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if strings.Contains(req.URL.Path, "@openai") || strings.Contains(req.URL.EscapedPath(), "%40openai") {
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			w.WriteHeader(http.StatusForbidden)
			_, _ = io.WriteString(w, rt.GatewayRefusal)
			return
		}
		claudeNpm.ServeHTTP(w, req)
	}))
	t.Cleanup(srv.Close)
	for cpu, arch := range map[string]string{"x64": "amd64", "arm64": "arm64"} {
		b := rt.PlainTarball(t, "2.1.320 "+arch)
		claude.PublishWith(cpu, "2.1.320", b, rt.Integrity(b), srv.URL+"/@anthropic-ai/claude-code-linux-"+cpu+"/-/claude-code-linux-"+cpu+"-2.1.320.tgz")
	}
	claude.SetLatest("2.1.320")
	return srv.URL
}

// TestARefusedInstallBeforeSession2EndsItsComposeStep runs claude from a run code, whose
// answer starts session 2 on codex, on an npm whose every request for codex gets the
// gateway's 403 and its line: session 1 joins, and session 2's compose step ends with the
// install's cause and the gateway's line, failed with 1, before the run closes.
func TestARefusedInstallBeforeSession2EndsItsComposeStep(t *testing.T) {
	defer cmd.SetInstallRuntimes(true)()
	defer cmd.SetRuntimeKeys(rt.Keys())()
	proxy := rt.StartProxy(t)
	defer cmd.SetNpmRegistry(claudeNpmRefusingCodex(t, rt.StartNpm(t)))()
	var record stepRecord
	r := runLoop(t, loopSetup{
		answers: []string{laterAnswer(2, "codex", "example-provider-2", 30)},
		nowhere: func(n *cmd.Nowhere) {
			n.Proxy = proxy.URL()
			n.PushProxy = "http://qory:nowhere@127.0.0.1:9"
			record.watch(n)
		},
	})
	if len(r.joins) != 1 || cmd.ExitCode(r.err) != 1 {
		t.Fatalf("%d joins, %v (exit %d)\n%s", len(r.joins), r.err, cmd.ExitCode(r.err), r.out)
	}
	line := "qory run: the dist-tags of @openai/codex returned 403; the code is used\n" + rt.GatewayRefusal
	steps := record.shown()
	composeStepEnds(t, steps, strings.Replace(line, "; the code is used", "", 1))
	composes := 0
	for _, s := range steps {
		if strings.Contains(s, " started compose: ") {
			composes++
		}
	}
	if composes != 2 {
		t.Errorf("%d compose steps, want 2:\n%s", composes, strings.Join(steps, "\n"))
	}
	onceIn(t, r.out, line)
}

// TestAPersonsRefusedInstallEndsTheComposeStep runs claude in a checkout on a person's
// machine, with no run key, on an npm that returns the gateway's 403 and its line: the
// run's record has the compose step, whose last line is the fix, the cause and the
// gateway's line, failed with 1, and the step ends before the run exits.
func TestAPersonsRefusedInstallEndsTheComposeStep(t *testing.T) {
	defer cmd.SetInstallRuntimes(true)()
	defer cmd.SetRuntimeKeys(rt.Keys())()
	npm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.WriteHeader(http.StatusForbidden)
		_, _ = io.WriteString(w, rt.GatewayRefusal)
	}))
	t.Cleanup(npm.Close)
	defer cmd.SetNpmRegistry(npm.URL)()
	root := runKeyCheckout(t)
	t.Setenv("QORY_RUN_KEY", "")
	out, err := run(t, "run", "claude", "--", "-p", "hi")
	if cmd.ExitCode(err) != 1 {
		t.Fatalf("%v (exit %d), want 1\n%s", err, cmd.ExitCode(err), out)
	}
	// Forager records each line of the step's log as one event.
	got := recordedSteps(t, root)
	want := []string{
		"1 log: qory run: Check that this machine reaches " + strings.TrimPrefix(npm.URL, "http://") + "\n",
		"1 log: the dist-tags of @anthropic-ai/claude-code returned 403\n",
		"1 log: " + rt.GatewayRefusal,
		"1 exited failed 1",
	}
	if len(got) < 5 || got[0] != "1 started compose: compose the harness and install Claude Code" || strings.Join(got[len(got)-4:], "\n") != strings.Join(want, "\n") {
		t.Fatalf("the steps:\n%s\nwant the compose step to end:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	onceIn(t, out, rt.GatewayRefusal)
	if ends := endsOf(t, root); !slices.Equal(ends, []string{"failed/runtime_install_failed/-1"}) {
		t.Errorf("the run ended %q, want failed with runtime_install_failed and -1", ends)
	}
	// The step ends before the run exits.
	dir, _ := events(t, root)
	data, readErr := os.ReadFile(filepath.Join(dir, "events.jsonl"))
	if readErr != nil {
		t.Fatal(readErr)
	}
	stepExited, runExited := -1, -1
	for i, l := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		var ev struct {
			Type string `json:"type"`
		}
		if json.Unmarshal([]byte(l), &ev) != nil {
			t.Fatalf("%s is not an event", l)
		}
		switch ev.Type {
		case event.StepExited:
			stepExited = i
		case event.RunExited:
			runExited = i
		}
	}
	if stepExited < 0 || runExited < stepExited {
		t.Errorf("the compose step exited at event %d and the run at %d, want the step first", stepExited, runExited)
	}
}
