package cmd

import (
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/qoryai/forager/session/runtimes/catalog"
)

// head is the fresh copy's pushed head in these tests.
const head = "0123456789abcdef0123456789abcdef01234567"

func TestNewReviewSessionInputsJSON(t *testing.T) {
	in, err := newReviewSessionInputs(head, "/r/commit", "/r/change.diff", "/r/reports", "/r/suite_result.json", "", "", []string{".claude"})
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	const want = `{"review_session":{"commit":"0123456789abcdef0123456789abcdef01234567","commit_folder":"/r/commit","diff":"/r/change.diff","reports":"/r/reports","suite_result":"/r/suite_result.json"}}`
	if string(data) != want {
		t.Errorf("json = %s, want %s", data, want)
	}
	later, err := newReviewSessionInputs(head, "/r/commit", "/r/change.diff", "/r/reports", "/r/suite_result.json", "/r/open-findings.json", "/r/build-report.md", []string{".claude"})
	if err != nil {
		t.Fatal(err)
	}
	if later.ReviewSession.PreviousFindings != "/r/open-findings.json" || later.ReviewSession.BuildReport != "/r/build-report.md" {
		t.Errorf("later round: %+v", later.ReviewSession)
	}
	verify, err := newReviewSessionInputs(head, "/r/commit", "/r/change.diff", "/r/reports", "", "", "", []string{".claude"})
	if err != nil {
		t.Fatal(err)
	}
	data, err = json.Marshal(verify)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "suite_result") || strings.Contains(string(data), "verification") {
		t.Errorf("write-no-push session json = %s, want no suite_result and no verification", data)
	}
	verify.ReviewSession.Verification = "/r/verification/verification.json"
	if data, err = json.Marshal(verify); err != nil || !strings.Contains(string(data), `"verification":"/r/verification/verification.json"`) {
		t.Errorf("json = %s (%v), want the member verification", data, err)
	}
	if in.ReviewSession.Commit != head {
		t.Errorf("commit = %q, want the fresh copy's head %q", in.ReviewSession.Commit, head)
	}
}

// The members follow the naming of qoryInputs, which withQoryMember writes, and none
// repeats one of its members.
func TestReviewSessionInputsNamingMatchesQoryInputs(t *testing.T) {
	keys := func(v any) []string {
		data, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		var m map[string]json.RawMessage
		if err := json.Unmarshal(data, &m); err != nil {
			t.Fatal(err)
		}
		return slices.Collect(maps.Keys(m))
	}
	form := regexp.MustCompile(`^[a-z]+(_[a-z]+)*$`)
	have := keys(qoryInputs{})
	for _, k := range keys(reviewSessionInputs{}) {
		if !form.MatchString(k) || slices.Contains(have, k) {
			t.Errorf("member %q is not a new snake_case name beside %q", k, have)
		}
	}
}

func TestNewReviewSessionInputsRefuses(t *testing.T) {
	const ok = "/r/reports"
	for _, c := range []struct {
		name   string
		commit string
		folder string
		diff   string
		report string
		suite  string
		want   string
		// previous is the path of the round before's open findings, "" for none.
		previous string
	}{
		{"short commit", head[:7], "/r/commit", "/d", ok, "/s", "qory.review_session.commit", ""},
		{"upper-case commit", strings.ToUpper(head), "/r/commit", "/d", ok, "/s", "qory.review_session.commit", ""},
		{"relative copy folder", head, "commit", "/d", ok, "/s", "qory.review_session.commit_folder", ""},
		{"copy folder with ..", head, "/r/../commit", "/d", ok, "/s", "qory.review_session.commit_folder", ""},
		{"relative diff", head, "/r/commit", "change.diff", ok, "/s", "qory.review_session.diff", ""},
		{"relative reports", head, "/r/commit", "/d", "reports", "/s", "qory.review_session.reports", ""},
		{"suite result with ..", head, "/r/commit", "/d", ok, "/s/../x", "qory.review_session.suite_result", ""},
		{"suite result below .git is fine to read", head, "/r/commit", "/d", ok, "/w/.git/s", "", ""},
		{"reports in .claude", head, "/r/commit", "/d", "/w/.claude/reports", "/s", "qory.review_session.reports", ""},
		{"relative previous findings", head, "/r/commit", "/d", ok, "/s", "qory.review_session.previous_findings", "open-findings.json"},
		{"previous findings of a later round", head, "/r/commit", "/d", ok, "/s", "", "/r/open-findings.json"},
		{"no suite result for a write-no-push session", head, "/r/commit", "/d", ok, "", "", ""},
	} {
		_, err := newReviewSessionInputs(c.commit, c.folder, c.diff, c.report, c.suite, c.previous, "", []string{".claude"})
		if c.want == "" {
			if err != nil {
				t.Errorf("%s: error %v", c.name, err)
			}
			continue
		}
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: error %v, want %q", c.name, err, c.want)
			continue
		}
		if first, _, _ := strings.Cut(err.Error(), "\n"); len(first) > 100 {
			t.Errorf("%s: first line has %d characters", c.name, len(first))
		}
	}
}

// TestReviewPathProblem is each path the harness's tool guard refuses to write, with a
// .git part or a part that is a protected folder of the review session's runtime, and
// the paths it accepts. The protected folders come from the runtime's descriptor: Claude
// Code's .claude, Codex's .codex, and the .gemini of a runtime that only a machine's
// descriptor describes; a folder of another runtime is no refusal.
func TestReviewPathProblem(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "gemini.yaml"), []byte("version: 1\nruntime: gemini\nsources:\n  output:\n    format: jsonl\nprotected_folders: [.gemini]\nrules:\n  - source: output\n    match: {type: result}\n    type: dev.qory.runtime.result\n    data:\n      session_id: session_id\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	protected := map[string][]string{}
	for _, name := range []string{"claude", "codex", "gemini"} {
		rt, err := catalog.Lookup(name, dir)
		if err != nil {
			t.Fatal(err)
		}
		protected[name] = protectedFolders(rt)
	}
	refused := func(part string) string {
		return "has a " + part + " part, where the harness's tool guard denies a write"
	}
	for _, c := range []struct{ runtime, path, want string }{
		{"claude", "/r/report.json", ""},
		{"claude", "r/report.json", "is not absolute"},
		{"claude", "/r/./report.json", "has a . part"},
		{"claude", "/r/../report.json", "has a .. part"},
		{"claude", "/r//report.json", "has a double or trailing slash"},
		{"claude", "/r/report.json/", "has a double or trailing slash"},
		{"claude", "/r/a\x00b", "has a NUL"},
		{"claude", "/r/.git/rep.json", refused(".git")},
		{"claude", "/r/.claude/rep.json", refused(".claude")},
		{"claude", "/r/.codex/rep.json", ""},
		{"claude", "/r/.gitignore/x", ""},
		{"codex", "/r/.codex/rep.json", refused(".codex")},
		{"codex", "/r/.git/rep.json", refused(".git")},
		{"codex", "/r/.claude/rep.json", ""},
		{"gemini", "/r/.gemini/rep.json", refused(".gemini")},
		{"gemini", "/r/.claude/rep.json", ""},
	} {
		if got := reviewPathProblem(c.path, protected[c.runtime]); got != c.want {
			t.Errorf("%s: reviewPathProblem(%q) = %q, want %q", c.runtime, c.path, got, c.want)
		}
	}
}
