package cmd_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/qoryai/forager/accesskey"
	"github.com/qoryai/forager/event"
	"github.com/qoryai/forager/link"
	"github.com/qoryai/forager/receiver"
	"github.com/qoryai/forager/session"

	"github.com/qoryai/qory/cmd"
	"github.com/qoryai/qory/internal/config"
	"github.com/qoryai/qory/internal/foragerdir"
	"github.com/qoryai/qory/internal/report"
	rt "github.com/qoryai/qory/internal/runtimeinstall/runtimeinstalltest"
)

// laterAnswer is a next-session answer that starts the workflow hello on runtime with the
// model key credential, for minutes, with no model and no full suite, and inputs for the
// work item [workItem], the subject of [codeDocuments].
func laterAnswer(n int, runtime, credential string, minutes int) string {
	b, _ := json.Marshal(map[string]any{
		"next": "session", "session": n, "workflow": "hello",
		"model_choice": map[string]any{"runtime": runtime}, "model_provider_credential_name": credential,
		"time_limit_minutes": minutes, "type_settings": map[string]any{"full_suite": false}, "inputs": map[string]any{"version": 1, "work_item": map[string]any{"id": workItem}},
	})
	return string(b)
}

// loopJoin is one join of a [loopRun]: the session's spec, the route's status for a
// request of the session's number and of the number before it, during the join, and the
// harness report and inputs.json of the run's home then, and outputs.json of the home and of
// the inputs folder in/ that the session mounts.
type loopJoin struct {
	spec              session.SessionSpec
	served, servedOld int
	report            report.Report
	inputs            string
	outputs, inOutput string
}

// loopRun is what a run of several sessions came to.
type loopRun struct {
	harnessRun
	joins  []loopJoin
	bodies []string
	home   string
}

// homeReport is the harness report of the run's home, which a run from a run code has in
// the folder given with --home, the zero report when there is none.
func homeReport(home string) report.Report {
	found, _ := filepath.Glob(filepath.Join(home, "*-report.json"))
	if len(found) != 1 {
		return report.Report{}
	}
	rep, _ := report.Read(found[0])
	return rep
}

// loopSetup is the run of [runLoop]. The next-session request after session n gets
// answers[n-1], or the end once answers run out. result, when set, is the result of the
// join of session n; a nil result and error is a session that succeeded. change, when set,
// changes the documents, and nowhere the run's [cmd.Nowhere]. joined, when set, gets the
// spec of session n as it joins. extends, when true, makes the harness document extend the
// stack of the folder examples/hello in place of defining one. files are more files of the
// checkout, by path, beside the module hello's. stack, when set, changes the base's
// qory-stack.yaml of a harness document that extends it. perRun, when true, starts the run
// with no --home, so it composes into a home that it makes for itself, and the joins'
// reports are empty. forager, when set, is lines added to the machine's forager.yaml.
type loopSetup struct {
	forager string
	extends bool
	perRun  bool
	stack   func(string) string
	files   map[string]string
	answers []string
	joined  func(n int, spec session.SessionSpec)
	result  func(n int) (*session.Result, error)
	change  func(map[string]any)
	nowhere func(*cmd.Nowhere)
	// first, when set, is the answer to the request before the first session, of the run's
	// documents; else [answerOfDocuments].
	first func(documents json.RawMessage) []byte
}

// runLoop runs qory run from a run code whose documents set shared_run, on claude with a
// read access and 30 minutes, with a harness document that defines a stack of the module
// hello and its workflows hello and edit, read, behind the fake docker's wall. Each join succeeds,
// with the gateway's number from 1, unless s.result returns another result.
func runLoop(t *testing.T, s loopSetup) loopRun {
	t.Helper()
	var r loopRun
	var mu sync.Mutex
	var route http.Handler
	t.Cleanup(cmd.SetJoinResult(func(spec session.SessionSpec) (*session.Result, error) {
		mu.Lock()
		n := len(r.joins) + 1
		j := loopJoin{spec: spec, served: routeStatus(route, n), servedOld: routeStatus(route, n-1), report: homeReport(r.home)}
		if found, _ := filepath.Glob(filepath.Join(r.home, "*", "inputs.json")); len(found) == 1 {
			b, _ := os.ReadFile(found[0])
			j.inputs = string(b)
			b, _ = os.ReadFile(filepath.Join(filepath.Dir(found[0]), "outputs.json"))
			j.outputs = string(b)
		}
		for _, m := range spec.Mounts {
			if filepath.Base(m.Path) == "in" && m.ReadOnly {
				b, _ := os.ReadFile(filepath.Join(m.Path, "outputs.json"))
				j.inOutput = string(b)
			}
		}
		r.joins = append(r.joins, j)
		mu.Unlock()
		if spec.OnVariables != nil {
			spec.OnVariables(session.Applied{})
		}
		if s.joined != nil {
			s.joined(n, spec)
		}
		if s.result != nil {
			if res, err := s.result(n); res != nil || err != nil {
				return res, err
			}
		}
		return &session.Result{State: event.StateSucceeded, Session: n}, nil
	}))
	r.home = filepath.Join(tempDir(t), "home")
	// documents is the run's documents, as whose session 1 the request before the first
	// session is answered.
	var documents json.RawMessage
	defines := map[string]any{"hello": map[string]any{"access": "read"}, "edit": map[string]any{"access": "read"}}
	if s.extends {
		defines = nil
	}
	files := map[string]string{
		"examples/hello/modules/hello/skills/workflow-hello/SKILL.md": "---\nname: workflow-hello\ndescription: Say hello.\n---\n\nSay hello.\n",
		"examples/hello/modules/hello/skills/workflow-edit/SKILL.md":  "---\nname: workflow-edit\ndescription: Edit.\n---\n\nEdit.\n",
	}
	maps.Copy(files, s.files)
	r.harnessRun = codeHarness{
		defines: defines,
		stack:   s.stack,
		// Codex starts a workflow by its skill, and the module hello ships a command. The
		// skill workflow-edit is there for a workflow edit that a test adds.
		files: files,
		change: func(d map[string]any) {
			d["shared_run"] = true
			d["access"] = "read"
			d["time_limit_minutes"] = 30
			if s.change != nil {
				s.change(d)
			}
			documents, _ = json.Marshal(d)
		},
		perRunHome: s.perRun,
		before: func() []string {
			if s.forager != "" {
				file := filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "qory", "forager.yaml")
				data, err := os.ReadFile(file)
				if err != nil {
					t.Fatal(err)
				}
				writeFile(t, file, string(data)+s.forager)
			}
			if s.perRun {
				return nil
			}
			return []string{"--home", r.home}
		},
		nowhere: func(n *cmd.Nowhere) {
			open := n.OnOpen
			n.OnOpen = func(o session.OpenSpec) {
				route = o.QoryRoute
				open(o)
			}
			n.NextSession = func(_ context.Context, body []byte) ([]byte, error) {
				mu.Lock()
				defer mu.Unlock()
				r.bodies = append(r.bodies, string(body))
				if i := len(r.bodies) - 1; i < len(s.answers) {
					return []byte(s.answers[i]), nil
				}
				return []byte(`{"next":"end"}`), nil
			}
			if s.nowhere != nil {
				s.nowhere(n)
			}
			n.NextSession = answersFirst(n.NextSession, func() []byte {
				if s.first != nil {
					return s.first(documents)
				}
				return answerOfDocuments(documents)
			})
		},
	}.run(t)
	return r
}

// answersFirst is next, the next-session request of a run, with the request before the first
// session answered with what first returns; nil when next is.
func answersFirst(next func(context.Context, []byte) ([]byte, error), first func() []byte) func(context.Context, []byte) ([]byte, error) {
	if next == nil {
		return nil
	}
	return func(ctx context.Context, body []byte) ([]byte, error) {
		var req struct {
			Session int `json:"session"`
		}
		if err := json.Unmarshal(body, &req); err != nil || req.Session != 0 {
			return next(ctx, body)
		}
		return first(), nil
	}
}

// routeStatus is the status of the route's answer to a request of session n, 0 with no
// route or no session.
func routeStatus(route http.Handler, n int) int {
	if route == nil || n < 1 {
		return 0
	}
	req := httptest.NewRequest(http.MethodGet, "http://qory/", nil)
	req.Header.Set(link.QorySessionHeader, strconv.Itoa(n))
	w := httptest.NewRecorder()
	route.ServeHTTP(w, req)
	return w.Code
}

// TestARunOfSeveralSessionsJoinsOncePerSession is a run whose documents set shared_run,
// on claude, whose next-session answers start session 2 on codex with the workflow edit,
// the model key example-provider-2, 60 minutes and the inputs of attempt 2, and session 3
// on claude with example-provider-3, then end the run. qory joins three times, each join
// with its runtime, workflow, inputs, key and time limit; session 3 has no Codex home; the
// route serves only the session that runs; each request sends the session's number and how
// it ended; the harness is composed for each session's runtime from the run's cache, with
// no second fetch; the report lists each session's runtime; and the run closes succeeded,
// exit 0.
func TestARunOfSeveralSessionsJoinsOncePerSession(t *testing.T) {
	second := strings.Replace(laterAnswer(2, "codex", "example-provider-2", 60), `"workflow":"hello"`, `"workflow":"edit"`, 1)
	second = strings.Replace(second, `"inputs":{"version":1,`, `"inputs":{"run":{"attempt":2},"version":1,`, 1)
	r := runLoop(t, loopSetup{answers: []string{second, laterAnswer(3, "claude", "example-provider-3", 30)}})
	if r.err != nil || len(r.joins) != 3 {
		t.Fatalf("%d joins, %v (exit %d)\n%s", len(r.joins), r.err, cmd.ExitCode(r.err), r.out)
	}
	for i, want := range []struct {
		runtime, key string
		minutes      int
	}{{"claude", "", 30}, {"codex", "example-provider-2", 60}, {"claude", "example-provider-3", 30}} {
		j := r.joins[i]
		program := j.spec.Command + " " + strings.Join(j.spec.Args, " ")
		if !strings.Contains(program, "/"+want.runtime+" ") && !strings.HasPrefix(program, want.runtime+" ") {
			t.Errorf("session %d starts %q, want %s", i+1, program, want.runtime)
		}
		if j.spec.ModelProviderCredentialName != want.key {
			t.Errorf("session %d joins with the key %q, want %q", i+1, j.spec.ModelProviderCredentialName, want.key)
		}
		if limit := j.spec.Timeout.Minutes(); limit <= float64(want.minutes-1) || limit > float64(want.minutes) {
			t.Errorf("session %d has %v, want %d minutes", i+1, j.spec.Timeout, want.minutes)
		}
		if j.served != http.StatusNotFound || i > 0 && j.servedOld != http.StatusServiceUnavailable {
			t.Errorf("session %d: the route answers the session %d and the session before %d", i+1, j.served, j.servedOld)
		}
	}
	for i, want := range []string{"hello", "edit", "hello"} {
		args := strings.Join(r.joins[i].spec.Args, " ")
		other := map[string]string{"hello": "edit", "edit": "hello"}[want]
		if !strings.Contains(args, want) || strings.Contains(args, other) {
			t.Errorf("session %d starts with the arguments %q, want the workflow %s", i+1, args, want)
		}
	}
	if !strings.Contains(r.joins[1].inputs, `"attempt": 2`) && !strings.Contains(r.joins[1].inputs, `"attempt":2`) || strings.Contains(r.joins[2].inputs, "attempt") {
		t.Errorf("the inputs of session 2 are %q, of session 3 %q", r.joins[1].inputs, r.joins[2].inputs)
	}
	for _, m := range r.joins[2].spec.Mounts {
		if m.Target == "/var/lib/qory-codex-home" {
			t.Errorf("session 3 on claude has the Codex home %s", m.Path)
		}
	}
	if strings.Contains(strings.Join(r.joins[2].spec.LaunchFixed, " "), "CODEX_HOME") {
		t.Errorf("session 3 on claude has %q", r.joins[2].spec.LaunchFixed)
	}
	for i, body := range r.bodies {
		if want := `{"session":` + strconv.Itoa(i+1) + `,"state":"succeeded","reason":null}`; body != want {
			t.Errorf("request %d is %s, want %s", i+1, body, want)
		}
	}
	if len(r.bodies) != 3 {
		t.Errorf("%d next-session requests, want 3", len(r.bodies))
	}
	if n := strings.Count(r.out, "qory run: fetched the module hello at "); n != 1 {
		t.Errorf("the run fetched the module hello %d times, want once:\n%s", n, r.out)
	}
	if n := strings.Count(strings.Join(r.calls, ","), "stack proxy,"); n != 1 {
		t.Errorf("the calls %q open the stack proxy %d times, want once", r.calls, n)
	}
	if n := strings.Count(r.out, "qory run: composed "); n != 3 {
		t.Errorf("the run composed %d times, want 3:\n%s", n, r.out)
	}
	wants(t, r.out, "qory run: session 2 starts the workflow edit on codex\n", "qory run: session 3 starts the workflow hello on claude\n", "Qory Apiary starts no session after session 3, so the run ends\n")
	rep := r.joins[2].report
	if len(rep.Sessions) != 3 || rep.Sessions[0].Runtime != "claude" || rep.Sessions[1].Runtime != "codex" || rep.Sessions[2].Runtime != "claude" || rep.Sessions[2].Session != 3 {
		t.Errorf("the report's sessions are %+v", rep.Sessions)
	}
	for i := 2; i <= 3; i++ {
		if _, err := os.Stat(filepath.Join(r.runDir, "harness-"+strconv.Itoa(i), "harness.yaml")); err != nil {
			t.Errorf("session %d's harness.yaml: %v", i, err)
		}
	}
	r.noAddress(t)
}

// TestARunThatAnApplicationStarted is a run with one session that reads, of a work item that
// an application started: the documents have no target, and the inputs an application in
// place of the ticket, an instruction of no person and no destination. The run ends
// succeeded, and its session reads the inputs as they are.
func TestARunThatAnApplicationStarted(t *testing.T) {
	r := runLoop(t, loopSetup{change: func(d map[string]any) { applicationRun(t, d) }})
	if r.err != nil || len(r.joins) != 1 {
		t.Fatalf("%d joins, %v (exit %d)\n%s", len(r.joins), r.err, cmd.ExitCode(r.err), r.out)
	}
	wants(t, r.out, ", trigger application", "Qory Apiary starts no session after session 1, so the run ends\n")
	var inputs map[string]any
	if err := json.Unmarshal([]byte(r.joins[0].inputs), &inputs); err != nil {
		t.Fatal(err)
	}
	has(t, inputs, map[string]any{
		"application": map[string]any{"name": "Example shop", "reference": "blue-mug-text-1"}, "ticket": nil,
		"destinations": []any{}, "domain": "qory.marketing",
	})
	has(t, inputs["qory"].(map[string]any), map[string]any{"trigger": "application"})
	if len(r.closes) != 1 || r.closes[0].State != event.StateSucceeded {
		t.Errorf("the run closed %+v, want succeeded once", r.closes)
	}
}

// bothNpm is an npm stub of Claude Code and of Codex at one address, as npm serves both:
// a request for Codex's package goes to codex, every other request to claude. It
// publishes claude 2.1.320 and each of codexVersions for x64 and arm64, with their
// tarballs at that address, and makes the last of codexVersions latest; with none it
// publishes no codex.
func bothNpm(t *testing.T, claude, codex *rt.Npm, codexVersions ...string) string {
	t.Helper()
	to := func(raw string) *httputil.ReverseProxy {
		u, err := url.Parse(raw)
		if err != nil {
			t.Fatal(err)
		}
		return httputil.NewSingleHostReverseProxy(u)
	}
	claudeNpm, codexNpm := to(claude.URL()), to(codex.URL())
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if strings.Contains(req.URL.Path, "@openai") || strings.Contains(req.URL.EscapedPath(), "%40openai") {
			codexNpm.ServeHTTP(w, req)
			return
		}
		claudeNpm.ServeHTTP(w, req)
	}))
	t.Cleanup(srv.Close)
	for cpu, arch := range map[string]string{"x64": "amd64", "arm64": "arm64"} {
		b := rt.PlainTarball(t, "2.1.320 "+arch)
		claude.PublishWith(cpu, "2.1.320", b, rt.Integrity(b), srv.URL+"/@anthropic-ai/claude-code-linux-"+cpu+"/-/claude-code-linux-"+cpu+"-2.1.320.tgz")
		for _, v := range codexVersions {
			b = rt.CodexTarball(t, v, arch)
			codex.PublishWith(cpu, v, b, rt.Integrity(b), srv.URL+"/@openai/codex/-/codex-"+v+"-linux-"+cpu+".tgz")
		}
	}
	claude.SetLatest("2.1.320")
	if len(codexVersions) > 0 {
		codex.SetLatest(codexVersions[len(codexVersions)-1])
	}
	return srv.URL
}

// TestTheNextSessionRequestHasSessionStateAndReasonAlone decodes each next-session
// request as the fake gateway receives it, after session 1 and after session 2: its
// members are session, state and reason, and no other. A member added to the request
// fails here.
func TestTheNextSessionRequestHasSessionStateAndReasonAlone(t *testing.T) {
	r := runLoop(t, loopSetup{answers: []string{laterAnswer(2, "claude", "example-provider-2", 30)}})
	if len(r.bodies) != 2 {
		t.Fatalf("%d next-session requests, want 2: %v\n%s", len(r.bodies), r.err, r.out)
	}
	for i, body := range r.bodies {
		var members map[string]json.RawMessage
		if err := json.Unmarshal([]byte(body), &members); err != nil {
			t.Fatalf("request %d is no JSON object: %v", i+1, err)
		}
		if keys, want := slices.Sorted(maps.Keys(members)), []string{"reason", "session", "state"}; !slices.Equal(keys, want) {
			t.Errorf("request %d has the members %q, want %q", i+1, keys, want)
		}
	}
}

// TestARunOfClaudeCodexAndClaudeInstallsEachRuntimeOnce is a walled run of three sessions
// on claude, codex and claude, which installs its runtimes from npm through the run's host
// proxy: qory installs claude before session 1 and codex before session 2, once each, and
// session 3 starts the claude of session 1. The name of the compose step has the runtime only
// for sessions 1 and 2, which install one. Each session's harness is composed for its
// runtime, and the report lists each session's runtime.
func TestARunOfClaudeCodexAndClaudeInstallsEachRuntimeOnce(t *testing.T) {
	defer cmd.SetInstallRuntimes(true)()
	defer cmd.SetRuntimeKeys(rt.Keys())()
	claude, codex, proxy := rt.StartNpm(t), rt.StartCodexNpm(t), rt.StartProxy(t)
	defer cmd.SetNpmRegistry(bothNpm(t, claude, codex, "0.170.0"))()
	var record stepRecord
	r := runLoop(t, loopSetup{
		answers: []string{laterAnswer(2, "codex", "example-provider-2", 30), laterAnswer(3, "claude", "example-provider-3", 30)},
		nowhere: func(n *cmd.Nowhere) {
			n.Proxy = proxy.URL()
			n.PushProxy = "http://qory:nowhere@127.0.0.1:9"
			record.watch(n)
		},
	})
	if r.err != nil || len(r.joins) != 3 {
		t.Fatalf("%d joins, %v (exit %d)\n%s", len(r.joins), r.err, cmd.ExitCode(r.err), r.out)
	}
	for line, want := range map[string]int{"qory run: installed claude 2.1.320\n": 1, "qory run: installed codex 0.170.0\n": 1} {
		if n := strings.Count(r.out, line); n != want {
			t.Errorf("the run prints %q %d times:\n%s", line, n, r.out)
		}
	}
	if claude.TarballGets() != 1 || codex.TarballGets() != 1 {
		t.Errorf("npm served %d tarballs of claude and %d of codex, want 1 each", claude.TarballGets(), codex.TarballGets())
	}
	var composes []string
	for _, s := range record.shown() {
		if _, name, ok := strings.Cut(s, " started compose: "); ok {
			composes = append(composes, name)
		}
	}
	equalLines(t, composes, []string{
		"compose the harness and install Claude Code", "compose the harness and install Codex", "compose the harness",
	})
	state := filepath.Join(os.Getenv("XDG_STATE_HOME"), "qory", "runtimes")
	for i, want := range []string{
		filepath.Join(state, "claude", "2.1.320", "bin", "claude"),
		filepath.Join(state, "codex", "0.170.0", "bin", "codex"),
		filepath.Join(state, "claude", "2.1.320", "bin", "claude"),
	} {
		if got := startedProgram(r.joins[i].spec); got != want {
			t.Errorf("session %d starts %q, want %q", i+1, got, want)
		}
	}
	if s := r.joins[2].report.Sessions; len(s) != 3 || s[0].Runtime != "claude" || s[1].Runtime != "codex" || s[2].Runtime != "claude" {
		t.Errorf("the report's sessions are %+v", s)
	}
	lacks(t, r.out, rt.ProxyPassword)
}

// TestARunOfSeveralSessionsEndsAsItsAnswersAndSessionsSay is a run whose documents set
// shared_run, in each way it ends after session 1:
//   - an answer of end: one join, one request, the run closes succeeded, exit 0;
//   - a session stopped at the inactivity limit, then an answer of end: one join, one
//     request, the run closes failed, exit 1, with the inactivity line;
//   - a session that paused: one join, no request, exit 1 as for one session;
//   - a session the gateway numbered 2: one join, no request, the run closes failed,
//     exit 1, with the fix first;
//   - Qory Apiary's refusal not_found: one join, one request, failed, exit 1, with its
//     line;
//   - Qory Apiary's refusal run_ended: one request, the run closes succeeded with the
//     end line;
//   - an answer of a runtime qory does not run: failed, exit 1, no second join;
//   - documents of write access whose answer starts the workflow edit of write access
//     after hello of read access: hello is a reading session, so edit joins;
//   - the same after hello of write-no-push access: failed, exit 1, no second join.
func TestARunOfSeveralSessionsEndsAsItsAnswersAndSessionsSay(t *testing.T) {
	refused := func(status int, code string) func(*cmd.Nowhere) {
		return func(n *cmd.Nowhere) {
			n.NextSession = func(context.Context, []byte) ([]byte, error) {
				return nil, &accesskey.Refusal{Status: status, Code: code, From: accesskey.FromApiary, Text: "Example text."}
			}
		}
	}
	startsEdit := strings.Replace(laterAnswer(2, "claude", "example-provider-2", 30), `"hello"`, `"edit"`, 1)
	// accesses gives the documents access write, hello the access first, and edit write.
	accesses := func(first string) func(map[string]any) {
		return func(d map[string]any) {
			d["access"] = "write"
			workflows := d["harness"].(map[string]any)["harness"].(map[string]any)["workflows"].(map[string]any)
			workflows["hello"], workflows["edit"] = map[string]any{"access": first}, map[string]any{"access": "write"}
		}
	}
	for name, c := range map[string]struct {
		s        loopSetup
		joins    int
		requests int
		state    string
		exit     int
		line     string
	}{
		"end": {s: loopSetup{answers: []string{`{"next":"end"}`}}, joins: 1, requests: 1, state: event.StateSucceeded, line: "qory run: Qory Apiary starts no session after session 1, so the run ends\n"},
		"inactive, then end": {s: loopSetup{forager: "session:\n  run:\n    inactivity: 90m\n", answers: []string{`{"next":"end"}`}, result: func(n int) (*session.Result, error) {
			return &session.Result{Inactive: true, State: event.StateFailed, ExitCode: -1, Signal: "SIGTERM", Session: n}, nil
		}}, joins: 1, requests: 1, state: event.StateFailed, exit: 1,
			line: "qory run: Qory Apiary starts no session after session 1, so the run ends\n✗ Find what the agent waited for in output.log of the run's record, or raise session.run.inactivity in forager.yaml. qory stopped the session because no agent made progress for 90 minutes.\n"},
		"paused": {s: loopSetup{result: func(n int) (*session.Result, error) {
			return &session.Result{State: event.StatePaused, Session: n}, nil
		}}, joins: 1, state: event.StatePaused, exit: 1},
		"numbered otherwise": {s: loopSetup{result: func(int) (*session.Result, error) {
			return &session.Result{State: event.StateSucceeded, Session: 2}, nil
		}}, joins: 1, state: event.StateFailed, exit: 1, line: "qory run: Update qory or Forager.\n  The gateway numbered the session 2, and qory served session 1 on its route; the code is used\n"},
		"not_found": {s: loopSetup{nowhere: refused(http.StatusNotFound, "not_found")}, joins: 1, state: event.StateFailed, exit: 1,
			line: "qory run: The next-session request after session 1 failed.\n  Qory Apiary returned 404: Example text.\n"},
		"run_ended": {s: loopSetup{nowhere: refused(http.StatusConflict, "run_ended")}, joins: 1, state: event.StateSucceeded,
			line: "qory run: Qory Apiary ended this run, so qory pushes nothing more and no later session starts.\n"},
		"another runtime": {s: loopSetup{answers: []string{laterAnswer(2, "example-runtime", "example-provider-2", 30)}}, joins: 1, requests: 1, state: event.StateFailed, exit: 1,
			line: "example-runtime"},
		"write after read": {s: loopSetup{answers: []string{startsEdit}, change: accesses("read")}, joins: 2, requests: 2, state: event.StateSucceeded,
			line: "qory run: session 2 starts the workflow edit on claude\n"},
		"another access": {s: loopSetup{answers: []string{startsEdit}, change: accesses("write-no-push")}, joins: 1, requests: 1, state: event.StateFailed, exit: 1,
			line: "qory run: Workflow edit needs write access; the run has write-no-push; the code is used\n"},
	} {
		t.Run(name, func(t *testing.T) {
			r := runLoop(t, c.s)
			if len(r.joins) != c.joins {
				t.Fatalf("%d joins, %v (exit %d)\n%s", len(r.joins), r.err, cmd.ExitCode(r.err), r.out)
			}
			if c.requests != 0 && len(r.bodies) != c.requests || c.s.nowhere == nil && c.requests == 0 && len(r.bodies) != 0 {
				t.Errorf("%d next-session requests, want %d", len(r.bodies), c.requests)
			}
			if len(r.closes) != 1 || r.closes[0].State != c.state {
				t.Errorf("the run closed with %+v, want %s", r.closes, c.state)
			}
			if got := cmd.ExitCode(r.err); got != c.exit {
				t.Errorf("exit %d (%v), want %d\n%s", got, r.err, c.exit, r.out)
			}
			if c.line != "" {
				wants(t, r.out, c.line)
			}
		})
	}
}

// TestAFailedNextSessionRequestClosesWithItsEndCode is a run whose next-session request
// after session 1 fails. Each case is one join, and the run closes failed, exit 1, with the
// line it printed before the end code:
//   - Qory Apiary's refusal not_found: the end code next_session_failed;
//   - no answer within the request's limit, here 300 ms: next_session_failed;
//   - an answer outside next-session-answer.schema.json: no end code, since Qory Apiary
//     answered;
//   - an answer with inputs for another work item than the run's: no end code either.
func TestAFailedNextSessionRequestClosesWithItsEndCode(t *testing.T) {
	for name, c := range map[string]struct {
		send   func(context.Context, []byte) ([]byte, error)
		reason string
		line   string
	}{
		"refused": {send: func(context.Context, []byte) ([]byte, error) {
			return nil, &accesskey.Refusal{Status: http.StatusNotFound, Code: "not_found", From: accesskey.FromApiary, Text: "Example text."}
		}, reason: "next_session_failed", line: "qory run: The next-session request after session 1 failed.\n  Qory Apiary returned 404: Example text.\n"},
		"no answer": {send: func(context.Context, []byte) ([]byte, error) {
			return nil, errors.New("dial tcp: connection refused")
		}, reason: "next_session_failed", line: "qory run: The next-session request after session 1 had no successful response within 300ms.\n"},
		"unread answer": {send: func(context.Context, []byte) ([]byte, error) {
			return []byte(`{"next":"example"}`), nil
		}, line: "qory run: Update qory.\n  The answer to the next-session request after session 1 does not pass qory's checks.\n"},
		"another work item": {send: func(context.Context, []byte) ([]byte, error) {
			return []byte(strings.Replace(laterAnswer(2, "claude", "example-provider-2", 30), workItem, "wi_other", 1)), nil
		}, line: "qory run: Report this run to your Qory Apiary admin: its next step belongs to a different work item.\n" +
			"  The answer to the next-session request has the work item wi_other in inputs.work_item.id, and the run is for the work item " + workItem + "; the code is used\n"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Cleanup(cmd.SetNextSessionLimit(300 * time.Millisecond))
			r := runLoop(t, loopSetup{nowhere: func(n *cmd.Nowhere) { n.NextSession = c.send }})
			if len(r.joins) != 1 || cmd.ExitCode(r.err) != 1 {
				t.Fatalf("%d joins, %v (exit %d)\n%s", len(r.joins), r.err, cmd.ExitCode(r.err), r.out)
			}
			if len(r.closes) != 1 || r.closes[0].State != event.StateFailed || r.closes[0].Reason != c.reason {
				t.Errorf("the run closed with %+v, want failed with the reason %q", r.closes, c.reason)
			}
			wants(t, r.out, c.line)
		})
	}
}

// TestEachCodexSessionOfARunGetsANewHome is a walled run of two Codex sessions: each joins
// with a Codex home in the wall, and the file that session 1 wrote in its home is gone when
// session 2 joins. Each session's home has qory-harness-home, bound read-only, with the
// session's path of the harness home and one line break.
func TestEachCodexSessionOfARunGetsANewHome(t *testing.T) {
	var homes []string
	left := true
	r := runLoop(t, loopSetup{
		answers: []string{laterAnswer(2, "codex", "example-provider-2", 30)},
		change:  func(d map[string]any) { d["run_settings"] = map[string]any{"runtime": "codex"} },
		joined: func(n int, spec session.SessionSpec) {
			// sawHome checks the mount and the mode of the file, which qory writes again
			// for each session.
			if got := sawHome(t, spec).homeFile; got == "" || got != spec.HarnessHome+"\n" {
				t.Errorf("session %d joined with qory-harness-home %q, want the home %q and one line break", n, got, spec.HarnessHome)
			}
			for _, m := range spec.Mounts {
				if m.Target == "/var/lib/qory-codex-home" {
					homes = append(homes, m.Path)
				}
			}
			if len(homes) != n {
				return
			}
			rollout := filepath.Join(homes[0], "sessions", "rollout.jsonl")
			if n == 1 {
				writeFile(t, rollout, "{}\n")
				return
			}
			_, err := os.Stat(rollout)
			left = err == nil
		},
	})
	if r.err != nil || len(r.joins) != 2 || len(homes) != 2 {
		t.Fatalf("%d joins with the Codex homes %q, %v\n%s", len(r.joins), homes, r.err, r.out)
	}
	if left {
		t.Error("session 2 joined with the file of session 1 in its Codex home")
	}
	if info, err := os.Stat(homes[1]); err == nil && info.IsDir() {
		t.Errorf("the Codex home %s is left after the run", homes[1])
	}
}

// TestACodexInstallThatFailsBeforeSession2EndsTheRun is a walled run of claude whose answer
// starts session 2 on codex, which npm does not have: claude is installed, session 1 joins,
// and the install of codex fails, so the run closes failed with runtime_install_failed,
// exit 1, with the install's cause, as a run from a run code shows a failed install of
// session 1, and session 2 does not join.
func TestACodexInstallThatFailsBeforeSession2EndsTheRun(t *testing.T) {
	defer cmd.SetInstallRuntimes(true)()
	defer cmd.SetRuntimeKeys(rt.Keys())()
	claude, codex, proxy := rt.StartNpm(t), rt.StartCodexNpm(t), rt.StartProxy(t)
	defer cmd.SetNpmRegistry(bothNpm(t, claude, codex))()
	r := runLoop(t, loopSetup{
		answers: []string{laterAnswer(2, "codex", "example-provider-2", 30)},
		nowhere: func(n *cmd.Nowhere) {
			n.Proxy = proxy.URL()
			n.PushProxy = "http://qory:nowhere@127.0.0.1:9"
		},
	})
	if len(r.joins) != 1 || len(r.bodies) != 1 {
		t.Fatalf("%d joins and %d requests, %v\n%s", len(r.joins), len(r.bodies), r.err, r.out)
	}
	if len(r.closes) != 1 || r.closes[0].State != event.StateFailed || r.closes[0].Reason != "runtime_install_failed" || cmd.ExitCode(r.err) != 1 {
		t.Errorf("the run closed with %+v, exit %d (%v)\n%s", r.closes, cmd.ExitCode(r.err), r.err, r.out)
	}
	wants(t, r.out, "qory run: installed claude 2.1.320\n", "qory run: session 2 starts the workflow hello on codex\n",
		"qory run: the dist-tags of @openai/codex returned 404: npm has no such codex release; the code is used\n")
	lacks(t, r.out, "installed codex")
	lacks(t, r.out, rt.ProxyPassword)
}

// TestALaterSessionInstallsThePinnedVersionOfItsRuntime is a walled run of claude whose
// harness document extends a base stack that pins codex to 0.167.2, on an npm that has
// codex 0.167.2 and 0.170.0, the latest: the answer starts session 2 on codex, and qory
// installs codex 0.167.2, which session 2 starts.
func TestALaterSessionInstallsThePinnedVersionOfItsRuntime(t *testing.T) {
	defer cmd.SetInstallRuntimes(true)()
	defer cmd.SetRuntimeKeys(rt.Keys())()
	claude, codex, proxy := rt.StartNpm(t), rt.StartCodexNpm(t), rt.StartProxy(t)
	defer cmd.SetNpmRegistry(bothNpm(t, claude, codex, "0.167.2", "0.170.0"))()
	r := runLoop(t, loopSetup{
		extends: true,
		stack:   func(s string) string { return s + pinOf("codex", "0.167.2") },
		answers: []string{laterAnswer(2, "codex", "example-provider-2", 30)},
		nowhere: func(n *cmd.Nowhere) {
			n.Proxy = proxy.URL()
			n.PushProxy = "http://qory:nowhere@127.0.0.1:9"
		},
	})
	if r.err != nil || len(r.joins) != 2 {
		t.Fatalf("%d joins, %v (exit %d)\n%s", len(r.joins), r.err, cmd.ExitCode(r.err), r.out)
	}
	wants(t, r.out, "qory run: installed codex 0.167.2\n")
	lacks(t, r.out, "installed codex 0.170.0")
	want := filepath.Join(os.Getenv("XDG_STATE_HOME"), "qory", "runtimes", "codex", "0.167.2", "bin", "codex")
	if got := startedProgram(r.joins[1].spec); got != want {
		t.Errorf("session 2 starts %q, want %q", got, want)
	}
}

// TestACodexSignatureThatFailsBeforeSession2EndsTheRun is a walled run of claude whose
// answer starts session 2 on codex, on an npm that has no signature of codex 0.170.0:
// session 1 joins, the install of codex stops on the missing signature, as session 1's
// install would, so the run closes failed, exit 1, with the cause, and session 2 does not
// join.
func TestACodexSignatureThatFailsBeforeSession2EndsTheRun(t *testing.T) {
	defer cmd.SetInstallRuntimes(true)()
	defer cmd.SetRuntimeKeys(rt.Keys())()
	claude, codex, proxy := rt.StartNpm(t), rt.StartCodexNpm(t), rt.StartProxy(t)
	defer cmd.SetNpmRegistry(bothNpm(t, claude, codex, "0.170.0"))()
	codex.SignWith(func(string, string) any { return nil })
	r := runLoop(t, loopSetup{
		answers: []string{laterAnswer(2, "codex", "example-provider-2", 30)},
		nowhere: func(n *cmd.Nowhere) {
			n.Proxy = proxy.URL()
			n.PushProxy = "http://qory:nowhere@127.0.0.1:9"
		},
	})
	if len(r.joins) != 1 || len(r.bodies) != 1 {
		t.Fatalf("%d joins and %d requests, %v\n%s", len(r.joins), len(r.bodies), r.err, r.out)
	}
	if len(r.closes) != 1 || r.closes[0].State != event.StateFailed || cmd.ExitCode(r.err) != 1 {
		t.Errorf("the run closed with %+v, exit %d (%v)\n%s", r.closes, cmd.ExitCode(r.err), r.err, r.out)
	}
	wants(t, r.out, "qory run: installed claude 2.1.320\n", "qory run: session 2 starts the workflow hello on codex\n",
		"qory run: npm has no signature of codex 0.170.0")
	lacks(t, r.out, "installed codex")
	state := filepath.Join(os.Getenv("XDG_STATE_HOME"), "qory", "runtimes", "codex")
	if entries, _ := os.ReadDir(state); len(entries) != 0 {
		t.Errorf("the runtimes folder of codex has %d entries, want none", len(entries))
	}
}

// TestASignalWhileTheNextSessionRequestWaitsStopsTheRun is a run whose first next-session
// request gets no response, and which gets SIGTERM during the wait before the second send:
// the run closes cancelled with the reason interrupted, exit 1, with the line of a run
// cancelled before session 2 started, and no second session joins.
func TestASignalWhileTheNextSessionRequestWaitsStopsTheRun(t *testing.T) {
	r := runLoop(t, loopSetup{nowhere: func(n *cmd.Nowhere) {
		n.NextSession = func(context.Context, []byte) ([]byte, error) {
			syscall.Kill(os.Getpid(), syscall.SIGTERM)
			return nil, errors.New("dial tcp: connection refused")
		}
	}})
	if len(r.joins) != 1 || cmd.ExitCode(r.err) != 1 {
		t.Fatalf("%d joins, %v (exit %d)\n%s", len(r.joins), r.err, cmd.ExitCode(r.err), r.out)
	}
	if len(r.closes) != 1 || r.closes[0].State != event.StateCancelled || r.closes[0].Reason != event.ReasonInterrupted {
		t.Errorf("the run closed with %+v, want cancelled with interrupted", r.closes)
	}
	wants(t, r.out, "the run was cancelled: qory run got SIGTERM before session 2 started")
	lacks(t, r.out, "Check the gateway's connection")
	lacks(t, r.out, "before claude started")
}

// TestASignalDuringTheStepsBeforeALaterSessionStopsTheRun is a run that gets SIGTERM once
// the steps before session 2 passed, before its join: the run closes cancelled with the
// reason interrupted, exit 1, with the line of a run cancelled before session 2 started,
// and session 2 does not join.
func TestASignalDuringTheStepsBeforeALaterSessionStopsTheRun(t *testing.T) {
	calls := 0
	defer cmd.SetBeforeJoin(func() {
		if calls++; calls == 2 {
			syscall.Kill(os.Getpid(), syscall.SIGTERM)
			time.Sleep(300 * time.Millisecond)
		}
	})()
	r := runLoop(t, loopSetup{answers: []string{laterAnswer(2, "claude", "example-provider-2", 30)}})
	if len(r.joins) != 1 || len(r.bodies) != 1 || cmd.ExitCode(r.err) != 1 {
		t.Fatalf("%d joins and %d requests, %v (exit %d)\n%s", len(r.joins), len(r.bodies), r.err, cmd.ExitCode(r.err), r.out)
	}
	if len(r.closes) != 1 || r.closes[0].State != event.StateCancelled || r.closes[0].Reason != event.ReasonInterrupted {
		t.Errorf("the run closed with %+v, want cancelled with interrupted", r.closes)
	}
	wants(t, r.out, "the run was cancelled: qory run got SIGTERM before session 2 started")
}

// TestTheStepsBeforeALaterSessionPastTheSetupLimitCloseTheRun is a run with a setup limit
// of 5s whose steps before session 2 take longer: the run closes cancelled with the reason
// timeout, exit 124, as a setup of session 1 past its limit does, and session 2 does not
// join.
func TestTheStepsBeforeALaterSessionPastTheSetupLimitCloseTheRun(t *testing.T) {
	defer cmd.SetSetupLimit(5 * time.Second)()
	calls := 0
	defer cmd.SetBeforeJoin(func() {
		if calls++; calls == 2 {
			time.Sleep(5200 * time.Millisecond)
		}
	})()
	r := runLoop(t, loopSetup{answers: []string{laterAnswer(2, "claude", "example-provider-2", 30)}})
	if len(r.joins) != 1 || cmd.ExitCode(r.err) != 124 {
		t.Fatalf("%d joins, %v (exit %d)\n%s", len(r.joins), r.err, cmd.ExitCode(r.err), r.out)
	}
	if len(r.closes) != 1 || r.closes[0].State != event.StateCancelled || r.closes[0].Reason != event.ReasonTimeout {
		t.Errorf("the run closed with %+v, want cancelled with timeout", r.closes)
	}
	wants(t, r.out, "the steps before claude starts may take at most 5s")
}

// TestALaterSessionNeedsProofThatTheSessionBeforeStopped is a read run, with no push step,
// whose container of session 1 may still run: the run closes failed, exit 1, before the
// next-session request, with the line that starts with its fix, and session 2 does not join.
func TestALaterSessionNeedsProofThatTheSessionBeforeStopped(t *testing.T) {
	r := runLoop(t, loopSetup{answers: []string{laterAnswer(2, "claude", "example-provider-2", 30)}, nowhere: func(n *cmd.Nowhere) { n.ContainerKept = true }})
	if len(r.joins) != 1 || len(r.bodies) != 0 || cmd.ExitCode(r.err) != 1 {
		t.Fatalf("%d joins and %d requests, %v (exit %d)\n%s", len(r.joins), len(r.bodies), r.err, cmd.ExitCode(r.err), r.out)
	}
	if len(r.closes) != 1 || r.closes[0].State != event.StateFailed {
		t.Errorf("the run closed with %+v, want failed", r.closes)
	}
	wants(t, r.out, "qory run: A container of the session may still run and write the working folder.\n  Because of that container, session 2 does not start; the code is used\n")
}

// TestACodexHomeThatStaysEndsTheRunBeforeTheNextSession is a run of two Codex sessions
// whose Codex home of session 1 cannot be removed: the run closes failed, exit 1, with the
// line that starts with the removal by hand and then has the cause, and session 2 does not
// join. It skips under root, which removes a folder from a folder of mode 0500.
func TestACodexHomeThatStaysEndsTheRunBeforeTheNextSession(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root removes a folder from a folder of mode 0500")
	}
	r := runLoop(t, loopSetup{
		answers: []string{laterAnswer(2, "codex", "example-provider-2", 30)},
		change:  func(d map[string]any) { d["run_settings"] = map[string]any{"runtime": "codex"} },
		joined: func(n int, spec session.SessionSpec) {
			for _, m := range spec.Mounts {
				if m.Target != "/var/lib/qory-codex-home" || n != 1 {
					continue
				}
				root := filepath.Dir(m.Path)
				if err := os.Chmod(root, 0o500); err != nil {
					t.Error(err)
				}
				t.Cleanup(func() { os.Chmod(root, 0o700) })
			}
		},
	})
	if len(r.joins) != 1 || cmd.ExitCode(r.err) != 1 {
		t.Fatalf("%d joins, %v (exit %d)\n%s", len(r.joins), r.err, cmd.ExitCode(r.err), r.out)
	}
	if len(r.closes) != 1 || r.closes[0].State != event.StateFailed {
		t.Errorf("the run closed with %+v, want failed", r.closes)
	}
	wants(t, r.out, "qory run: qory could not remove the Codex home of session 1 before session 2.\n  The removal of ", " failed: ", "; the code is used\n")
}

// TestALaterSessionComposesTheBaseOfTheHarnessFromTheRunsCache is a run whose harness
// document extends a stack, with session 2 on codex: the base is fetched once, for session
// 1, and session 2's compose for codex reads it from the run's cache.
func TestALaterSessionComposesTheBaseOfTheHarnessFromTheRunsCache(t *testing.T) {
	r := runLoop(t, loopSetup{extends: true, answers: []string{laterAnswer(2, "codex", "example-provider-2", 30)}})
	if r.err != nil || len(r.joins) != 2 {
		t.Fatalf("%d joins, %v (exit %d)\n%s", len(r.joins), r.err, cmd.ExitCode(r.err), r.out)
	}
	if n := strings.Count(r.out, "qory run: fetched "+workspaceBase+" at "); n != 1 {
		t.Errorf("the run fetched the base %d times, want once:\n%s", n, r.out)
	}
	wants(t, r.out, "for codex\n")
	if s := r.joins[1].report.Sessions; len(s) != 2 || s[1].Runtime != "codex" {
		t.Errorf("the report's sessions are %+v", s)
	}
}

// TestALaterSessionComposesWithTheTiersOfItsAnswer is a run whose run settings map the tier
// balanced to example-small, and whose answer starts session 2 with a model choice that maps
// it to example-other, with a module agent whose model is ${qory:balanced}: session 2's agent
// is written with example-other, and the report has each session's tier map, with the one
// tier that an agent sets.
func TestALaterSessionComposesWithTheTiersOfItsAnswer(t *testing.T) {
	models := []any{map[string]any{"id": "example-large"}, map[string]any{"id": "example-small"}, map[string]any{"id": "example-other"}}
	choice := func(balanced string) map[string]any {
		return map[string]any{
			"runtime": "claude", "model": "example-large", "provider_models": models,
			"tiers": map[string]any{"light": "example-large", "balanced": balanced, "thinking": "example-large"},
		}
	}
	var second map[string]any
	if err := json.Unmarshal([]byte(laterAnswer(2, "claude", "example-provider-2", 30)), &second); err != nil {
		t.Fatal(err)
	}
	second["model_choice"] = choice("example-other")
	answer, _ := json.Marshal(second)
	var agents []string
	r := runLoop(t, loopSetup{
		answers: []string{string(answer)},
		files: map[string]string{
			"examples/hello/modules/hello/agents/mid.md": "---\nname: mid\ndescription: Works in the middle tier.\nmodel: ${qory:balanced}\n---\n\nWorks.\n",
		},
		change: func(d map[string]any) { d["run_settings"] = choice("example-small") },
		joined: func(_ int, spec session.SessionSpec) {
			data, _ := os.ReadFile(filepath.Join(spec.HarnessHome, "claude", "agents", "mid.md"))
			agents = append(agents, string(data))
		},
	})
	if r.err != nil || len(r.joins) != 2 || len(agents) != 2 {
		t.Fatalf("%d joins, %v (exit %d)\n%s", len(r.joins), r.err, cmd.ExitCode(r.err), r.out)
	}
	for i, want := range []string{"example-small", "example-other"} {
		if !strings.Contains(agents[i], "model: "+want+"\n") {
			t.Errorf("session %d's agent mid is %q, want the model %s", i+1, agents[i], want)
		}
		if s := r.joins[1].report.Sessions; len(s) != 2 || len(s[i].Tiers) != 1 || s[i].Tiers["balanced"].Model != want {
			t.Errorf("the report's sessions are %+v, want session %d's balanced on %s", s, i+1, want)
		}
	}
}

// TestALaterCodexSessionAfterClaudeGetsItsTiers is a run of claude, in a home that the run
// makes for itself, whose answer starts session 2 on codex with the tier balanced mapped to
// example-other at the effort high, with a module agent whose model is ${qory:balanced}:
// session 2's home is composed for codex alone, so its Codex agent mid has the tier's model
// and effort, claude's tree is gone from the home, and no row says that the tier was
// skipped.
func TestALaterCodexSessionAfterClaudeGetsItsTiers(t *testing.T) {
	models := []any{map[string]any{"id": "example-large"}, map[string]any{"id": "example-other", "effort": []any{"high"}}}
	var second map[string]any
	if err := json.Unmarshal([]byte(laterAnswer(2, "codex", "example-provider-2", 30)), &second); err != nil {
		t.Fatal(err)
	}
	second["model_choice"] = map[string]any{
		"runtime": "codex", "model": "example-large", "provider_models": models,
		"tiers": map[string]any{"light": "example-large", "balanced": map[string]any{"model": "example-other", "effort": "high"}, "thinking": "example-large"},
	}
	answer, _ := json.Marshal(second)
	var agent, home string
	r := runLoop(t, loopSetup{
		perRun:  true,
		answers: []string{string(answer)},
		files: map[string]string{
			"examples/hello/modules/hello/agents/mid.md": "---\nname: mid\ndescription: Works in the middle tier.\nmodel: ${qory:balanced}\n---\n\nWorks.\n",
		},
		change: func(d map[string]any) {
			d["run_settings"] = map[string]any{
				"runtime": "claude", "model": "example-large", "provider_models": models,
				"tiers": map[string]any{"light": "example-large", "balanced": "example-large", "thinking": "example-large"},
			}
		},
		joined: func(n int, spec session.SessionSpec) {
			if n == 2 {
				data, _ := os.ReadFile(filepath.Join(spec.HarnessHome, "codex", "agents", "mid.toml"))
				agent, home = string(data), spec.HarnessHome
			}
		},
	})
	if r.err != nil || len(r.joins) != 2 {
		t.Fatalf("%d joins, %v (exit %d)\n%s", len(r.joins), r.err, cmd.ExitCode(r.err), r.out)
	}
	if !strings.Contains(agent, "model = \"example-other\"\n") || !strings.Contains(agent, "model_reasoning_effort = \"high\"\n") {
		t.Errorf("session 2's Codex agent mid is %q, want the model example-other at the effort high", agent)
	}
	if home == "" || strings.HasPrefix(home, r.home) {
		t.Errorf("session 2 joined with the home %q, want one the run made, outside %s", home, r.home)
	}
	if _, err := os.Stat(filepath.Join(home, "claude")); err == nil {
		t.Errorf("claude's tree is in session 2's home %s", home)
	}
	lacks(t, r.out, "skipped", "only in a home composed for codex alone")
}

// TestALaterSessionKeepsEveryRuntimeOfAHomeFromTheHomeFlag is a run of claude with --home,
// whose answer starts session 2 on codex with a tier map: the home keeps claude's tree
// beside codex's when session 2 joins, so the checkout's links into it still resolve, and
// session 2's Codex agent mid has no model, as in any home of several runtimes.
func TestALaterSessionKeepsEveryRuntimeOfAHomeFromTheHomeFlag(t *testing.T) {
	models := []any{map[string]any{"id": "example-large"}}
	tiers := map[string]any{"light": "example-large", "balanced": "example-large", "thinking": "example-large"}
	var second map[string]any
	if err := json.Unmarshal([]byte(laterAnswer(2, "codex", "example-provider-2", 30)), &second); err != nil {
		t.Fatal(err)
	}
	second["model_choice"] = map[string]any{"runtime": "codex", "model": "example-large", "provider_models": models, "tiers": tiers}
	answer, _ := json.Marshal(second)
	var home, agent string
	trees := map[string]bool{}
	r := runLoop(t, loopSetup{
		answers: []string{string(answer)},
		files: map[string]string{
			"examples/hello/modules/hello/agents/mid.md": "---\nname: mid\ndescription: Works in the middle tier.\nmodel: ${qory:balanced}\n---\n\nWorks.\n",
		},
		change: func(d map[string]any) {
			d["run_settings"] = map[string]any{"runtime": "claude", "model": "example-large", "provider_models": models, "tiers": tiers}
		},
		joined: func(n int, spec session.SessionSpec) {
			if n != 2 {
				return
			}
			home = spec.HarnessHome
			data, _ := os.ReadFile(filepath.Join(home, "codex", "agents", "mid.toml"))
			agent = string(data)
			for _, runtime := range []string{"claude", "codex"} {
				info, err := os.Stat(filepath.Join(home, runtime))
				trees[runtime] = err == nil && info.IsDir()
			}
		},
	})
	if r.err != nil || len(r.joins) != 2 {
		t.Fatalf("%d joins, %v (exit %d)\n%s", len(r.joins), r.err, cmd.ExitCode(r.err), r.out)
	}
	if !strings.HasPrefix(home, r.home+string(filepath.Separator)) {
		t.Fatalf("session 2 joined with the home %q, want one in %s", home, r.home)
	}
	for _, runtime := range []string{"claude", "codex"} {
		if !trees[runtime] {
			t.Errorf("session 2's home %s has no tree of %s", home, runtime)
		}
	}
	if !strings.Contains(agent, "name = \"mid\"") || strings.Contains(agent, "model") {
		t.Errorf("session 2's Codex agent mid is %q, want one with no model", agent)
	}
}

// TestASessionWithoutAKeyAfterOneWithAKeyJoinsWithNone is a run whose answers start session
// 2 with the model key example-provider-2 and session 3 with no
// model_provider_credential_name: session 3 joins with no key, and not with session 2's.
func TestASessionWithoutAKeyAfterOneWithAKeyJoinsWithNone(t *testing.T) {
	third := strings.Replace(laterAnswer(3, "claude", "", 30), `"model_provider_credential_name":"",`, "", 1)
	if strings.Contains(third, "model_provider_credential_name") {
		t.Fatalf("the answer of session 3 is %s", third)
	}
	r := runLoop(t, loopSetup{answers: []string{laterAnswer(2, "claude", "example-provider-2", 30), third}})
	if r.err != nil || len(r.joins) != 3 {
		t.Fatalf("%d joins, %v (exit %d)\n%s", len(r.joins), r.err, cmd.ExitCode(r.err), r.out)
	}
	for i, want := range []string{"", "example-provider-2", ""} {
		if got := r.joins[i].spec.ModelProviderCredentialName; got != want {
			t.Errorf("session %d joins with the key %q, want %q", i+1, got, want)
		}
	}
}

// TestEachSessionOfAWalledRunKeepsItsNumberThroughAgentEnv is a walled run of two sessions
// whose agent starts through the agent-env verb. The file of kept names of each session lists
// QORY_SESSION, so the agent's environment after the verb has the number that Forager sets at
// the join: 1, then 2. The fake join sets no variable, so the value given to the verb stands
// in for Forager's.
func TestEachSessionOfAWalledRunKeepsItsNumberThroughAgentEnv(t *testing.T) {
	defer cmd.StartThroughAgentEnv()()
	var mu sync.Mutex
	kept := map[int][]byte{}
	r := runLoop(t, loopSetup{
		answers: []string{laterAnswer(2, "claude", "example-provider-2", 30)},
		joined: func(n int, spec session.SessionSpec) {
			for i, a := range spec.Args {
				if a == "agent-env" && i+1 < len(spec.Args) {
					data, err := os.ReadFile(spec.Args[i+1])
					if err != nil {
						t.Error(err)
					}
					mu.Lock()
					kept[n] = data
					mu.Unlock()
				}
			}
		},
	})
	if r.err != nil || len(r.joins) != 2 {
		t.Fatalf("%d joins, %v (exit %d)\n%s", len(r.joins), r.err, cmd.ExitCode(r.err), r.out)
	}
	for n := 1; n <= 2; n++ {
		if kept[n] == nil {
			t.Fatalf("session %d's launch does not start through the agent-env verb", n)
		}
		number := strconv.Itoa(n)
		wants(t, agentEnvSees(t, kept[n], session.EnvSession+"="+number), "\n"+session.EnvSession+"="+number+"\n")
	}
}

// qoryMembers is the members of the member qory of the inputs.json text, nil when it has none.
func qoryMembers(t *testing.T, inputs string) map[string]json.RawMessage {
	t.Helper()
	var doc struct {
		Qory map[string]json.RawMessage `json:"qory"`
	}
	if err := json.Unmarshal([]byte(inputs), &doc); err != nil {
		t.Fatalf("inputs.json %q: %v", inputs, err)
	}
	return doc.Qory
}

// TestEachSessionGetsOutputsJSONBesideItsInputs is a run of two sessions with no run API:
// each session finds outputs.json with [] beside inputs.json in its home and in its inputs
// folder. Session 2 gets the files again, since qory removed session 1's before it wrote
// them.
func TestEachSessionGetsOutputsJSONBesideItsInputs(t *testing.T) {
	r := runLoop(t, loopSetup{answers: []string{laterAnswer(2, "claude", "example-provider-2", 30)}})
	if r.err != nil || len(r.joins) != 2 {
		t.Fatalf("%d joins, %v (exit %d)\n%s", len(r.joins), r.err, cmd.ExitCode(r.err), r.out)
	}
	for i, j := range r.joins {
		if j.outputs != "[]\n" || j.inOutput != "[]\n" {
			t.Errorf("session %d: outputs.json is %q in the home and %q in the inputs folder, want [] in both", i+1, j.outputs, j.inOutput)
		}
		if _, ok := qoryMembers(t, j.inputs)["outputs"]; ok {
			t.Errorf("session %d: inputs.json has qory.outputs: %s", i+1, j.inputs)
		}
	}
}

// TestASessionStoppedForNoProgressIsInTheNextSessionsInputs is a run of two sessions on a
// machine whose forager.yaml sets session.run.inactivity to 90m, whose session 1 the limit
// stops. Each session joins with the limit and has qory.runtime_limits in its inputs.json;
// session 1 has no qory.previous_session, and session 2 has how session 1 ended, with
// limit inactivity. The next-session request says failed, and the line of the limit comes
// before session 2 starts.
func TestASessionStoppedForNoProgressIsInTheNextSessionsInputs(t *testing.T) {
	r := runLoop(t, loopSetup{
		forager: "session:\n  run:\n    inactivity: 90m\n",
		answers: []string{laterAnswer(2, "claude", "example-provider-2", 30)},
		result: func(n int) (*session.Result, error) {
			if n == 1 {
				return &session.Result{Inactive: true, State: event.StateFailed, ExitCode: -1, Signal: "SIGTERM", Session: 1, Duration: 1834 * time.Second}, nil
			}
			return nil, nil
		},
	})
	if r.err != nil || len(r.joins) != 2 {
		t.Fatalf("%d joins, %v (exit %d)\n%s", len(r.joins), r.err, cmd.ExitCode(r.err), r.out)
	}
	for i, j := range r.joins {
		if j.spec.Inactivity != 90*time.Minute {
			t.Errorf("session %d joins with the inactivity limit %v, want 1h30m", i+1, j.spec.Inactivity)
		}
		if got := string(qoryMembers(t, j.inputs)["runtime_limits"]); got != `{"inactivity_ms":5400000,"shell_call_max_ms":3600000,"background_calls":true}` {
			t.Errorf("session %d: qory.runtime_limits is %s, want 5400000 ms and Claude Code's limits", i+1, got)
		}
	}
	if got, ok := qoryMembers(t, r.joins[0].inputs)["previous_session"]; ok {
		t.Errorf("session 1 has qory.previous_session %s", got)
	}
	want := `{"number":1,"workflow":"hello","state":"ran","stop":null,"exit":null,"signal":15,"timed_out":true,"limit":"inactivity","ms":1834000}`
	if got := string(qoryMembers(t, r.joins[1].inputs)["previous_session"]); got != want {
		t.Errorf("session 2: qory.previous_session is %s, want %s", got, want)
	}
	if len(r.bodies) == 0 || r.bodies[0] != `{"session":1,"state":"failed","reason":null}` {
		t.Errorf("the next-session requests are %q, want session 1 failed", r.bodies)
	}
	wants(t, r.out, "qory run: Find what the agent waited for in output.log of the run's record, or raise session.run.inactivity in forager.yaml. qory stopped the session because no agent made progress for 90 minutes.\nqory run: session 2 starts the workflow hello on claude\n")
}

// TestTheNextSessionsInputsSayHowTheSessionBeforeEnded is qory.previous_session of session 2
// after a session 1 that exits 0 by itself, with no limit, and after one that the time
// limit stopped, with limit run.
func TestTheNextSessionsInputsSayHowTheSessionBeforeEnded(t *testing.T) {
	for name, c := range map[string]struct {
		res  *session.Result
		want string
	}{
		"exit 0": {&session.Result{State: event.StateSucceeded, ExitCode: 0, Session: 1, Duration: 2500 * time.Millisecond},
			`{"number":1,"workflow":"hello","state":"ran","stop":null,"exit":0,"signal":null,"timed_out":false,"limit":null,"ms":2500}`},
		"time limit": {&session.Result{TimedOut: true, State: event.StateFailed, ExitCode: -1, Signal: "SIGTERM", Session: 1, Duration: 30 * time.Minute},
			`{"number":1,"workflow":"hello","state":"ran","stop":null,"exit":null,"signal":15,"timed_out":true,"limit":"run","ms":1800000}`},
	} {
		t.Run(name, func(t *testing.T) {
			r := runLoop(t, loopSetup{
				answers: []string{laterAnswer(2, "claude", "example-provider-2", 30)},
				result: func(n int) (*session.Result, error) {
					if n == 1 {
						return c.res, nil
					}
					return nil, nil
				},
			})
			if r.err != nil || len(r.joins) != 2 {
				t.Fatalf("%d joins, %v (exit %d)\n%s", len(r.joins), r.err, cmd.ExitCode(r.err), r.out)
			}
			if got := string(qoryMembers(t, r.joins[1].inputs)["previous_session"]); got != c.want {
				t.Errorf("session 2: qory.previous_session is %s, want %s", got, c.want)
			}
		})
	}
}

// TestSession1TakesTheAnswerBeforeItWithTheSameWorkflow is a run on claude whose answer before
// the first session keeps the documents' workflow and gives another runtime, model key,
// inputs and time limit: session 1 composes again for codex, and joins with the answer's
// model key, inputs and time limit.
func TestSession1TakesTheAnswerBeforeItWithTheSameWorkflow(t *testing.T) {
	r := runLoop(t, loopSetup{first: func(documents json.RawMessage) []byte {
		var a map[string]any
		if err := json.Unmarshal(answerOfDocuments(documents), &a); err != nil {
			t.Fatal(err)
		}
		a["model_choice"] = map[string]any{"runtime": "codex"}
		a["model_provider_credential_name"] = "example-provider-2"
		a["time_limit_minutes"] = 20
		a["inputs"].(map[string]any)["instruction"].(map[string]any)["text"] = "Look at the checkout page."
		b, err := json.Marshal(a)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}})
	if r.err != nil || len(r.joins) != 1 {
		t.Fatalf("%d joins, %v (exit %d)\n%s", len(r.joins), r.err, cmd.ExitCode(r.err), r.out)
	}
	j := r.joins[0]
	if j.spec.ModelProviderCredentialName != "example-provider-2" {
		t.Errorf("session 1 joined with the model key %q, want example-provider-2", j.spec.ModelProviderCredentialName)
	}
	if j.spec.Timeout != 20*time.Minute {
		t.Errorf("session 1 joined with the limit %v, want 20m", j.spec.Timeout)
	}
	if !strings.Contains(j.inputs, "Look at the checkout page.") {
		t.Errorf("session 1's inputs.json is %s, want the answer's instruction", j.inputs)
	}
	if len(j.report.Sessions) == 0 || j.report.Sessions[0].Runtime != "codex" {
		t.Errorf("the report's sessions are %+v, want session 1 on codex", j.report.Sessions)
	}
	wants(t, r.out, "qory run: session 1 starts the workflow hello on codex\n")
}

// writeSessionKey appends to the record of the run that open opened what Forager writes as
// session n joins with the model key key: its dev.qory.session.started, and its
// dev.qory.run.policy_applied whose credential_variables has a forge token's entry before
// the model key's entry of variable.
func writeSessionKey(t *testing.T, open session.OpenSpec, n int, key, variable string) {
	t.Helper()
	record := filepath.Join(open.RunsDir, open.RunID)
	if err := os.MkdirAll(record, 0o700); err != nil {
		t.Fatal(err)
	}
	var lines []byte
	for _, e := range []map[string]any{
		{"type": event.SessionStarted, "data": map[string]any{"session": n}},
		{"type": event.PolicyApplied, "data": map[string]any{"credential_variables": []map[string]string{
			{"credential": "example-forge", "name": "GH_TOKEN"}, {"credential": key, "name": variable},
		}}},
	} {
		b, _ := json.Marshal(e)
		lines = append(append(lines, b...), '\n')
	}
	f, err := os.OpenFile(filepath.Join(record, "session.jsonl"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.Write(lines); err != nil {
		t.Fatal(err)
	}
}

// TestACodexSessionThatPausesForItsKeyGoesOnWithAnotherKey is a walled run on codex whose
// sessions join on the model keys of keys, and pause as paused has it:
//   - "session 1": session 1 pauses on example-key-a at its limit, and session 2 joins on
//     example-key-b with no next-session request before it, the inputs of session 1 and no
//     previous_session, a new Codex home, and what is left of session 1's time limit. The
//     run ends as session 2 ended: the request after it ends the run, succeeded, exit 0;
//   - "after an answer": session 1 succeeds, its answer starts session 2, which pauses on
//     example-key-a after the model provider rejected it, and session 3 joins on
//     example-key-b with the inputs and the previous_session of session 2, and no request
//     before it;
//   - "one key": sessions 1 and 2 join on example-key-a and pause at its limit: session 2
//     follows session 1, and the run closes paused, exit 1, with no request;
//   - "the same key": session 2 pauses on example-key-a, and session 3 pauses on it again:
//     the run closes paused, exit 1, with no request after session 2;
//   - "claude": the same run on claude, whose session 2 pauses on example-key-b: no session
//     follows, and the run closes paused, exit 1;
//   - "without shared_run": documents with shared_run false: session 1 pauses on
//     example-key-a, session 2 joins on example-key-b, the report lists both sessions, and
//     the run closes succeeded, exit 0, with no next-session request.
//
// Each session that follows a pause has the report of both sessions.
func TestACodexSessionThatPausesForItsKeyGoesOnWithAnotherKey(t *testing.T) {
	for name, c := range map[string]struct {
		runtime, variable string
		keys              []string
		paused            map[int]string
		// after is the session that paused and that a session follows, 0 for none.
		after    int
		joins    int
		requests []int
		state    string
		exit     int
		// notShared sets shared_run to false.
		notShared bool
	}{
		"session 1": {runtime: "codex", variable: "OPENAI_API_KEY", keys: []string{"example-key-a", "example-key-b"}, paused: map[int]string{1: event.ReasonModelKeyLimit},
			after: 1, joins: 2, requests: []int{2}, state: event.StateSucceeded},
		"after an answer": {runtime: "codex", variable: "OPENAI_API_KEY", keys: []string{"example-key-a", "example-key-a", "example-key-b"}, paused: map[int]string{2: event.ReasonModelKeySwitch},
			after: 2, joins: 3, requests: []int{1, 3}, state: event.StateSucceeded},
		"one key": {runtime: "codex", variable: "OPENAI_API_KEY", keys: []string{"example-key-a", "example-key-a"}, paused: map[int]string{1: event.ReasonModelKeyLimit, 2: event.ReasonModelKeyLimit},
			after: 1, joins: 2, state: event.StatePaused, exit: 1},
		"the same key": {runtime: "codex", variable: "OPENAI_API_KEY", keys: []string{"example-key-b", "example-key-a", "example-key-a"}, paused: map[int]string{2: event.ReasonModelKeyLimit, 3: event.ReasonModelKeySwitch},
			after: 2, joins: 3, requests: []int{1}, state: event.StatePaused, exit: 1},
		"claude": {runtime: "claude", variable: "ANTHROPIC_API_KEY", keys: []string{"example-key-a", "example-key-b"}, paused: map[int]string{2: event.ReasonModelKeyLimit},
			joins: 2, requests: []int{1}, state: event.StatePaused, exit: 1},
		"without shared_run": {runtime: "codex", variable: "OPENAI_API_KEY", keys: []string{"example-key-a", "example-key-b"}, paused: map[int]string{1: event.ReasonModelKeyLimit},
			after: 1, joins: 2, state: event.StateSucceeded, notShared: true},
	} {
		t.Run(name, func(t *testing.T) {
			var open session.OpenSpec
			var homes []string
			left := true
			var answers []string
			if c.paused[1] == "" {
				answers = []string{laterAnswer(2, c.runtime, "example-provider", 30)}
			}
			r := runLoop(t, loopSetup{
				answers: answers,
				change: func(d map[string]any) {
					d["run_settings"] = map[string]any{"runtime": c.runtime}
					if c.notShared {
						d["shared_run"] = false
					}
				},
				nowhere: func(n *cmd.Nowhere) {
					before := n.OnOpen
					n.OnOpen = func(o session.OpenSpec) {
						open = o
						before(o)
					}
				},
				joined: func(n int, spec session.SessionSpec) {
					writeSessionKey(t, open, n, c.keys[n-1], c.variable)
					for _, m := range spec.Mounts {
						if m.Target == "/var/lib/qory-codex-home" {
							homes = append(homes, m.Path)
						}
					}
					switch {
					case c.after == 0 || len(homes) != n:
					case n == c.after:
						writeFile(t, filepath.Join(homes[n-1], "sessions", "rollout.jsonl"), "{}\n")
					case n == c.after+1:
						_, err := os.Stat(filepath.Join(homes[c.after-1], "sessions", "rollout.jsonl"))
						left = err == nil
					}
				},
				result: func(n int) (*session.Result, error) {
					if reason, ok := c.paused[n]; ok {
						return &session.Result{State: event.StatePaused, Reason: reason, Session: n}, nil
					}
					return nil, nil
				},
			})
			if len(r.joins) != c.joins {
				t.Fatalf("%d joins, %v (exit %d)\n%s", len(r.joins), r.err, cmd.ExitCode(r.err), r.out)
			}
			if got := cmd.ExitCode(r.err); got != c.exit {
				t.Errorf("exit %d (%v), want %d\n%s", got, r.err, c.exit, r.out)
			}
			if len(r.closes) != 1 || r.closes[0].State != c.state {
				t.Errorf("the run closed with %+v, want %s", r.closes, c.state)
			}
			var want []string
			for _, n := range c.requests {
				want = append(want, `{"session":`+strconv.Itoa(n)+`,"state":"succeeded","reason":null}`)
			}
			if !slices.Equal(r.bodies, want) {
				t.Errorf("the next-session requests are %q, want %q", r.bodies, want)
			}
			if c.after == 0 {
				if strings.Contains(r.out, ", so session") {
					t.Errorf("a session follows on %s:\n%s", c.runtime, r.out)
				}
				return
			}
			shown := "usage limit"
			if c.paused[c.after] == event.ReasonModelKeySwitch {
				shown = "access refused"
			}
			wants(t, r.out, fmt.Sprintf("qory run: session %d stopped: %s, so session %d starts\n", c.after, shown, c.after+1))
			paused, next := r.joins[c.after-1], r.joins[c.after]
			if paused.inputs == "" || next.inputs != paused.inputs {
				t.Errorf("session %d's inputs.json is %q, want session %d's %q", c.after+1, next.inputs, c.after, paused.inputs)
			}
			got, ok := qoryMembers(t, next.inputs)["previous_session"]
			if c.after == 1 && ok || c.after == 2 && !strings.HasPrefix(string(got), `{"number":1,`) {
				t.Errorf("session %d: qory.previous_session is %s", c.after+1, got)
			}
			if next.spec.Timeout <= 0 || next.spec.Timeout >= paused.spec.Timeout {
				t.Errorf("session %d has the time limit %v, want less than session %d's %v", c.after+1, next.spec.Timeout, c.after, paused.spec.Timeout)
			}
			if sessions := next.report.Sessions; len(sessions) != c.after+1 || sessions[c.after].Session != c.after+1 || sessions[c.after].Runtime != "codex" {
				t.Errorf("session %d's report has the sessions %+v", c.after+1, sessions)
			}
			if len(homes) != c.joins || left {
				t.Errorf("session %d joined with the Codex homes %q, and the file of session %d left: %v", c.after+1, homes, c.after, left)
			}
		})
	}
}

// keyedRun is a walled write run of Codex with no run code, see [keyedCodexRun]. kind is
// one of:
//   - "a run key": a run given a run key, through the gateway that the key points to;
//   - "via": a person's run on a machine whose forager.yaml sets gateway.server.via, which
//     registers the run through via;
//   - "an access key": a person's run on a machine with an access key and the run's gateway;
//   - "no access key": a person's run with neither, which has no run configuration.
//
// The run opens as [cmd.OpenNowhereWith] opens it with values, and closes gets the outcomes
// it closes with when it is not nil. program adds a module with a submit program to the
// harness, and forager adds its lines to forager.yaml. Session n joins on the model key
// keys[n-1], or on the last key, runs agent, and, unless agent returns an error, writes n.txt
// in its folder. It ends as agent returns, nil and nil for a session that succeeds.
type keyedRun struct {
	kind    string
	values  cmd.Nowhere
	program bool
	forager string
	closes  *[]session.Outcome
	keys    []string
	agent   func(n int, spec session.SessionSpec) (*session.Result, error)
}

// keyedCodexRun runs r in a git checkout whose committed qory.yaml composes the module core
// for codex. It returns the run's output and error, the checkout, the specs of the joins, the
// inputs.json of each join, and the number of git sessions.
func keyedCodexRun(t *testing.T, r keyedRun) (string, error, string, []session.SessionSpec, []string, int) {
	t.Helper()
	root, _ := exportingCheckout(t, fakeRuntime(t))
	if r.program {
		for name, content := range programModule() {
			writeFile(t, filepath.Join(root, name), content)
		}
		stack := filepath.Join(root, "qory.yaml")
		writeFile(t, stack, strings.Replace(readText(t, stack), "    - name: core\n", "    - name: forge\n      source: {path: modules/forge}\n    - name: core\n", 1))
	}
	runGit(t, root, "add", "qory.yaml", "modules")
	runGit(t, root, "commit", "--quiet", "-m", "harness")
	t.Setenv("QORY_RUN_KEY", "")
	docker, _ := fakeDocker(t)
	wallFile := "wall:\n  adapter: docker\n  image: example.com/agent:1\n  command: " + docker + "\n  helper: " + staticELF(t) + "\n  user: \"1000:1000\"\n" + r.forager
	args := []string{"run", "codex", "--", "hi"}
	switch r.kind {
	case "a run key":
		writeFile(t, filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "qory", "forager.yaml"), wallFile)
		t.Setenv("QORY_RUN_KEY", mintRunKey(t, keyRunID, newKeyedGateway(t).url()))
		args = []string{"run", "--home", filepath.Join(tempDir(t), "home")}
	case "via":
		const id = "0192f0c1-7d4e-7a2b-8c3d-888888888888"
		t.Cleanup(func() { config.SetServerVariables(config.ServerVariables{}) })
		kept := filepath.Join(string(configDir()), foragerdir.RunKeysDir, id)
		g := newKeptKeyGateway(t, func() string { return kept })
		srv := newFakeServer(t, "")
		srv.choose(receiver.Default, g.url(), newKey(t))
		serverFile(t, srv, newViaGateway(t, srv.URL).via()+wallFile)
		args = []string{"run", "codex", "--run-id", id, "--", "hi"}
	case "an access key":
		serverFile(t, newFakeServer(t, `{"version":1,"egress":{"mode":"observe"}}`), wallFile)
	default:
		writeFile(t, filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "qory", "forager.yaml"), wallFile)
	}
	var open session.OpenSpec
	values := r.values
	values.Proxy, values.OnOpen = "http://qory:nowhere@127.0.0.1:9", func(o session.OpenSpec) { open = o }
	outcomes, _, restore := cmd.OpenNowhereWith(values)
	defer restore()
	var specs []session.SessionSpec
	var inputs []string
	t.Cleanup(cmd.SetJoinResult(func(spec session.SessionSpec) (*session.Result, error) {
		n := len(specs) + 1
		specs = append(specs, spec)
		data, _ := os.ReadFile(filepath.Join(spec.HarnessHome, "inputs.json"))
		inputs = append(inputs, string(data))
		res, err := r.agent(n, spec)
		if err != nil {
			return nil, err
		}
		if spec.OnVariables != nil {
			spec.OnVariables(session.Applied{})
		}
		writeSessionKey(t, open, n, r.keys[min(n, len(r.keys))-1], "OPENAI_API_KEY")
		writeFile(t, filepath.Join(spec.Dir, strconv.Itoa(n)+".txt"), "session\n")
		if res != nil {
			return res, nil
		}
		return &session.Result{State: event.StateSucceeded, Session: n}, nil
	}))
	gits := 0
	t.Cleanup(cmd.SetGitSession(func(ctx context.Context, s session.SessionSpec) (*session.Result, error) {
		gits++
		return cmd.GitSessionOnHost(ctx, s)
	}))
	out, err := run(t, args...)
	if r.closes != nil {
		*r.closes = outcomes()
	}
	return out, err, root, specs, inputs, gits
}

// pausedAt is the result of session n that the gateway stopped at its model key's limit.
func pausedAt(n int) *session.Result {
	return &session.Result{State: event.StatePaused, Reason: event.ReasonModelKeyLimit, Session: n}
}

// TestAKeyedCodexRunWithNoRunCodeGoesOnWithTheNextKey is a walled Codex run with no run code
// of each kind of [keyedRun] that has Qory Apiary's run configuration: session 1 pauses at
// the limit of example-key-a, and session 2 joins on example-key-b in the same copy, with a
// new Codex home, the same inputs.json and the home session 1 composed, and succeeds. The
// run has one compose step, the git session runs once, after session 2, and the files of
// both sessions come back on the run's branch: exit 0. The machine of the run with an access
// key adds a key shape in forager.yaml, so the home of each session has key-shapes.json,
// which qory writes again before session 2.
func TestAKeyedCodexRunWithNoRunCodeGoesOnWithTheNextKey(t *testing.T) {
	for _, kind := range []string{"a run key", "via", "an access key"} {
		t.Run(kind, func(t *testing.T) {
			left := true
			composes := 0
			shapes := 0
			r := keyedRun{kind: kind, keys: []string{"example-key-a", "example-key-b"}}
			r.values.OnStep = func(e cmd.StepEvent) {
				if e.Type == "step_started" && e.Kind == event.StepCompose {
					composes++
				}
			}
			if kind == "an access key" {
				r.forager = maskShapes
			}
			r.agent = func(n int, spec session.SessionSpec) (*session.Result, error) {
				if r.forager != "" {
					if _, err := os.Stat(filepath.Join(spec.HarnessHome, "key-shapes.json")); err == nil {
						shapes++
					}
				}
				rollout := filepath.Join(homeMounts(spec)[0].Path, "sessions", "rollout.jsonl")
				if n == 1 {
					writeFile(t, rollout, "{}\n")
					return pausedAt(1), nil
				}
				_, err := os.Stat(rollout)
				left = err == nil
				return nil, nil
			}
			out, err, root, specs, inputs, gits := keyedCodexRun(t, r)
			if err != nil || len(specs) != 2 {
				t.Fatalf("%v (exit %d), %d joins, want 2\n%s", err, cmd.ExitCode(err), len(specs), out)
			}
			wants(t, out, "qory run: session 1 stopped: usage limit, so session 2 starts\n")
			if composes != 1 {
				t.Errorf("%d compose steps, want 1", composes)
			}
			if r.forager != "" && shapes != 2 {
				t.Errorf("%d of 2 sessions' homes have key-shapes.json", shapes)
			}
			if gits != 1 {
				t.Errorf("%d git sessions, want 1", gits)
			}
			branch := runBranchOf(t, out)
			for _, name := range []string{"1.txt", "2.txt"} {
				gitOutput(t, root, "cat-file", "-e", branch+":"+name)
			}
			if specs[1].Dir != specs[0].Dir || specs[1].HarnessHome != specs[0].HarnessHome {
				t.Errorf("session 2 runs in %s on %s, session 1 in %s on %s", specs[1].Dir, specs[1].HarnessHome, specs[0].Dir, specs[0].HarnessHome)
			}
			if inputs[0] == "" || inputs[1] != inputs[0] {
				t.Errorf("session 2's inputs.json is %q, want session 1's %q", inputs[1], inputs[0])
			}
			for _, spec := range specs {
				checkHomeMounts(t, spec)
			}
			if left {
				t.Error("session 2's Codex home has the file of session 1")
			}
		})
	}
}

// TestAKeyedCodexRunEndsOnAKeyItTried is a walled Codex run with no run code whose sessions
// pause at the limit of their model key, and that ends paused, exit 1, with one git session
// after its last session, which brings the files of each session back on the run's branch:
//   - "the same key": a person's run with an access key, whose sessions 1 and 2 join on
//     example-key-a: session 2 follows session 1, and the run ends after session 2;
//   - "no run configuration": a person's run with no access key, as before: no session follows
//     session 1.
func TestAKeyedCodexRunEndsOnAKeyItTried(t *testing.T) {
	for name, c := range map[string]struct {
		kind  string
		keys  []string
		joins int
	}{
		"the same key":         {"an access key", []string{"example-key-a"}, 2},
		"no run configuration": {"no access key", []string{"example-key-a", "example-key-b"}, 1},
	} {
		t.Run(name, func(t *testing.T) {
			out, err, root, specs, _, gits := keyedCodexRun(t, keyedRun{kind: c.kind, keys: c.keys,
				agent: func(n int, _ session.SessionSpec) (*session.Result, error) { return pausedAt(n), nil }})
			if cmd.ExitCode(err) != 1 || len(specs) != c.joins {
				t.Fatalf("%v (exit %d), %d joins, want exit 1 and %d\n%s", err, cmd.ExitCode(err), len(specs), c.joins, out)
			}
			wants(t, out, "✗ the run stopped: usage limit\n")
			if c.joins == 2 {
				wants(t, out, "qory run: session 1 stopped: usage limit, so session 2 starts\n")
			} else {
				lacks(t, out, ", so session")
			}
			if gits != 1 {
				t.Errorf("%d git sessions, want 1", gits)
			}
			branch := runBranchOf(t, out)
			for n := range c.joins {
				gitOutput(t, root, "cat-file", "-e", branch+":"+strconv.Itoa(n+1)+".txt")
			}
		})
	}
}

// TestAKeyedCodexRunKeepsItsCopyWhenTheNextSessionCannotStart is a walled Codex run given a
// run key whose session 1 pauses at the limit of example-key-a, and whose setup container's
// removal before session 2 fails: qory prints the removal's error, closes the run failed, exit
// 1, no session follows, no git session runs, and the copy stays with session 1's file, at
// the path of the line that says so.
func TestAKeyedCodexRunKeepsItsCopyWhenTheNextSessionCannotStart(t *testing.T) {
	var closes []session.Outcome
	out, err, _, specs, _, gits := keyedCodexRun(t, keyedRun{
		kind: "a run key", keys: []string{"example-key-a", "example-key-b"}, closes: &closes,
		values: cmd.Nowhere{RemoveSetup: func(context.Context) error { return errors.New("the engine is gone") }},
		agent:  func(int, session.SessionSpec) (*session.Result, error) { return pausedAt(1), nil },
	})
	if cmd.ExitCode(err) != 1 || len(specs) != 1 || gits != 0 {
		t.Fatalf("%v (exit %d), %d joins and %d git sessions, want exit 1, 1 join and none\n%s", err, cmd.ExitCode(err), len(specs), gits, out)
	}
	wants(t, out, "qory run: the engine is gone\n", "qory run: read the run's files in "+specs[0].Dir+", run no git there")
	lacks(t, out, "could not start")
	if len(closes) != 1 || closes[0].State != event.StateFailed {
		t.Errorf("the run closed with %+v, want failed", closes)
	}
	if _, err := os.Stat(filepath.Join(specs[0].Dir, "1.txt")); err != nil {
		t.Errorf("the copy has no file of session 1: %v", err)
	}
}

// TestAKeyedCodexRunBringsBackTheWorkOfASessionBeforeAFailedJoin is a walled Codex run given a
// run key whose session 1 pauses at the limit of example-key-a, and whose join of session 2
// returns an error before its agent starts: the run fails, and the git session after the close
// brings session 1's file back on the run's branch.
func TestAKeyedCodexRunBringsBackTheWorkOfASessionBeforeAFailedJoin(t *testing.T) {
	out, err, root, specs, _, gits := keyedCodexRun(t, keyedRun{kind: "a run key", keys: []string{"example-key-a", "example-key-b"},
		agent: func(n int, _ session.SessionSpec) (*session.Result, error) {
			if n == 2 {
				return nil, errors.New("the link to the gateway was lost")
			}
			return pausedAt(1), nil
		}})
	if err == nil || len(specs) != 2 || gits != 1 {
		t.Fatalf("%v (exit %d), %d joins and %d git sessions, want an error, 2 joins and 1\n%s", err, cmd.ExitCode(err), len(specs), gits, out)
	}
	gitOutput(t, root, "cat-file", "-e", runBranchOf(t, out)+":1.txt")
}

// TestAKeyedCodexRunCountsTheFaultFileOfItsLastSession is a person's walled Codex run with an
// access key and a harness with a submit program: session 1 leaves a fault file in the copy's
// outbox and pauses at the limit of example-key-a, and session 2 starts with no fault file
// there and succeeds. The run ends as session 2 ended, exit 0, with no line of a fault.
func TestAKeyedCodexRunCountsTheFaultFileOfItsLastSession(t *testing.T) {
	left := true
	out, err, _, specs, _, _ := keyedCodexRun(t, keyedRun{kind: "an access key", program: true, keys: []string{"example-key-a", "example-key-b"},
		agent: func(n int, spec session.SessionSpec) (*session.Result, error) {
			fault := filepath.Join(spec.Dir, ".qory", "outbox", "fault.json")
			if n == 1 {
				writeFile(t, fault, faultFile(faultReason))
				return pausedAt(1), nil
			}
			_, err := os.Stat(fault)
			left = err == nil
			return nil, nil
		}})
	if err != nil || len(specs) != 2 {
		t.Fatalf("%v (exit %d), %d joins, want exit 0 and 2\n%s", err, cmd.ExitCode(err), len(specs), out)
	}
	if left {
		t.Error("session 2 started with the fault file of session 1")
	}
	lacks(t, out, faultReason)
}
