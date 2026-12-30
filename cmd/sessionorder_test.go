package cmd_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"maps"
	"net/http"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/qoryai/forager/event"
	"github.com/qoryai/forager/session"
	"github.com/qoryai/integrations/contracts"
)

// callOrder is what a run did, in order: the calls of [cmd.Nowhere], the POSTs of the run
// API and of the findings, and the next-session requests.
type callOrder struct {
	mu    sync.Mutex
	calls []string
}

func (o *callOrder) note(call string) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.calls = append(o.calls, call)
}

// watch has o note the calls of the run of p whose findings go to l.
func (o *callOrder) watch(p *pushRepo, l *ledger) {
	p.onCall = o.note
	served := p.api.server.Config.Handler
	p.api.server.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			o.note("POST " + path.Base(r.URL.Path))
		}
		served.ServeHTTP(w, r)
	})
	p.postFindings = func(ctx context.Context, body []byte) ([]byte, error) {
		var post contracts.FindingsPost
		_ = json.Unmarshal(body, &post)
		o.note("POST findings " + strings.Join(kindsOf(post.Events), ", "))
		return l.post(ctx, body)
	}
}

// roundOf is a run of [reviewRunWith] with the open finding f1, whose session 1 leaves a reply
// to it, and whose review session leaves a report with a blocking finding.
func roundOf(t *testing.T, l *ledger) reviewCfg {
	l.got = contracts.Findings{Findings: []contracts.Finding{reviewerFinding("f1")}}
	return reviewCfg{findings: l.get, postFindings: l.post, green: true, next: writesLedger(replyOfF1),
		review: func(_ *pushRepo, seen *reviewSeen) { writeReport(t, seen, "code-reviewer", reportOf) }}
}

// TestTheWorkOfEachSessionGoesOutBeforeTheRequestAfterIt is a run of a write session, a review
// and a write session. After a write session, qory removes the setup container, reads the base,
// runs the suite when the session has one, pushes, records the commits, stores the output and
// posts the replies, then sends the next-session request.
// After the review, it posts the findings of the report, then the verdict, and merges the base,
// before the request.
func TestTheWorkOfEachSessionGoesOutBeforeTheRequestAfterIt(t *testing.T) {
	l, o := &ledger{}, &callOrder{}
	cfg := roundOf(t, l)
	cfg.between = func(n int) { o.note(fmt.Sprintf("request %d", n)) }
	cfg.joined = func(session.SessionSpec) { o.note("join") }
	cfg.beforeRun = func(p *pushRepo) { o.watch(p, l) }
	r, _, _ := reviewRunWith(t, cfg, answerFor(2, "review-changes"), answerFor(3, "hello"))
	r.wantsClose(t, event.StateSucceeded, 0)
	suite := []string{"remove setup", "push proxy", "host proxy", "host proxy closed", "push proxy closed", "remove setup", "after", "POST findings "}
	push := []string{"push proxy", "host proxy", "push proxy closed", "POST pushed-commits", "host proxy closed", "POST artifacts"}
	want := slices.Concat(
		[]string{"join"}, suite, push, []string{"POST findings reply_fixed hello", "request 1", "remove setup"},
		[]string{"join", "POST findings raise code-reviewer", "POST verdict", "host proxy", "host proxy closed", "remove setup", "request 2"},
		[]string{"join", "remove setup"}, push, []string{"request 3"},
	)
	got := o.calls[max(slices.Index(o.calls, "join"), 0):]
	if !slices.Equal(got, want) {
		t.Errorf("from session 1's join the calls are\n%s\nwant\n%s\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"), r.out)
	}
}

// modesUnder is each file and folder under dir, with its permissions.
func modesUnder(dir string) []string {
	var out []string
	_ = filepath.WalkDir(dir, func(at string, d fs.DirEntry, err error) error {
		if err != nil || at == dir {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(dir, at)
		out = append(out, fmt.Sprintf("%s %04o", rel, info.Mode().Perm()))
		return nil
	})
	return out
}

// sessionFiles is what a session joined with: the files of its inputs folder and the ones that
// qory adds to its home, with their permissions, and the members of qory in its inputs.json.
type sessionFiles struct {
	folder            string
	in, home, members []string
}

// filesAt is the [sessionFiles] of the session of spec.
func filesAt(spec session.SessionSpec) sessionFiles {
	f := sessionFiles{members: slices.Sorted(maps.Keys(inputsOf(spec)))}
	for _, m := range spec.Mounts {
		if m.ReadOnly && filepath.Base(m.Path) == "in" {
			f.folder, f.in = m.Path, modesUnder(m.Path)
		}
	}
	for _, at := range modesUnder(spec.HarnessHome) {
		if name, _, _ := strings.Cut(at, " "); slices.Contains([]string{"inputs.json", "outputs.json", "key-shapes.json"}, name) {
			f.home = append(f.home, at)
		}
	}
	return f
}

// homeFilesLeft are the files of a run in the homes under home.
func homeFilesLeft(home string) []string {
	var left []string
	for _, name := range []string{"inputs.json", "outputs.json", "key-shapes.json", "hook-notes", "start-hooks"} {
		found, _ := filepath.Glob(filepath.Join(home, "*", name))
		left = append(left, found...)
	}
	return left
}

// TestEachSessionsFilesReplaceTheOnesBefore is a run of a write session, a review and a write
// session with --home, on a machine that adds a key shape. Each session has the files of its
// kind alone, with the same permissions: the open findings for a session that writes, and the
// folder review-session for the review. The run leaves none of them.
func TestEachSessionsFilesReplaceTheOnesBefore(t *testing.T) {
	var sessions []sessionFiles
	home := ""
	cfg := roundOf(t, &ledger{})
	cfg.beforeRun = func(p *pushRepo) { machineAdds(t, addedShapesYAML); home = p.flags[1] }
	cfg.joined = func(spec session.SessionSpec) { sessions = append(sessions, filesAt(spec)) }
	r, _, _ := reviewRunWith(t, cfg, answerFor(2, "review-changes"), answerFor(3, "hello"))
	r.wantsClose(t, event.StateSucceeded, 0)
	if len(sessions) != 3 {
		t.Fatalf("%d joins, want 3\n%s", len(sessions), r.out)
	}
	snapshot := []string{"start-artifacts 0755", "start-artifacts/build-plan 0755", "start-artifacts/build-plan/main 0755",
		"start-artifacts/build-plan/main/v1 0755", "start-artifacts/build-plan/main/v1/build-plan.md 0644", "start-artifacts/index.json 0644"}
	writes := slices.Concat([]string{"inputs.json 0600", "open-findings.json 0444", "outputs.json 0600"}, snapshot)
	review := slices.Concat([]string{"inputs.json 0600", "outputs.json 0600", "review-session 0755", "review-session/commit.diff 0444",
		"review-session/open-findings.json 0444", "review-session/suite-result.json 0444"}, snapshot)
	members := []string{"agent_models", "agent_variables", "branch_base", "code_grammars", "commands", "credential_variables", "fetch",
		"harness_extensions", "install", "key_shapes", "parsers_path", "run_id", "runtime", "runtime_limits", "session_env",
		"start_artifacts", "start_commits", "workflow"}
	for i, want := range []sessionFiles{
		{in: writes, members: append(slices.Clone(members), "outbox")},
		{in: review, members: append(slices.Clone(members), "previous_session", "review_session")},
		{in: writes, members: append(slices.Clone(members), "outbox", "previous_session")},
	} {
		slices.Sort(want.members)
		got := sessions[i]
		if !slices.Equal(got.in, want.in) {
			t.Errorf("session %d: the inputs folder has %q, want %q", i+1, got.in, want.in)
		}
		if at := []string{"inputs.json 0644", "key-shapes.json 0444", "outputs.json 0644"}; !slices.Equal(got.home, at) {
			t.Errorf("session %d: the home has %q, want %q", i+1, got.home, at)
		}
		if !slices.Equal(got.members, want.members) {
			t.Errorf("session %d: qory has the members %q, want %q", i+1, got.members, want.members)
		}
	}
	if left := homeFilesLeft(home); len(left) != 0 || exists(filepath.Dir(sessions[2].folder)) {
		t.Errorf("after the run the home has %q, and the inputs folder is there: %v", left, exists(filepath.Dir(sessions[2].folder)))
	}
}

// TestARefusedLaterSessionLeavesNoFiles is a run with --home whose session 2 needs another
// access than the run's: the run stops after it wrote the inputs of session 2, and leaves
// nothing of them, nor of session 1's. It sent one request.
func TestARefusedLaterSessionLeavesNoFiles(t *testing.T) {
	folder, home, requests := "", "", 0
	cfg := roundOf(t, &ledger{})
	cfg.between = func(int) { requests++ }
	cfg.beforeRun = func(p *pushRepo) { machineAdds(t, addedShapesYAML); home = p.flags[1] }
	cfg.joined = func(spec session.SessionSpec) { folder = filesAt(spec).folder }
	r, joins, _ := reviewRunWith(t, cfg, atMost(t, "write-no-push", answerFor(2, "hello")))
	r.wantsReason(t, string(contracts.EndCodeRunDocumentsInvalid))
	if len(joins) != 1 || requests != 1 {
		t.Errorf("%d joins and %d requests, want 1 and 1\n%s", len(joins), requests, r.out)
	}
	if left := homeFilesLeft(home); len(left) != 0 || folder == "" || exists(filepath.Dir(folder)) {
		t.Errorf("after the run the home has %q, and the inputs folder %q is there: %v", left, folder, exists(filepath.Dir(folder)))
	}
}
