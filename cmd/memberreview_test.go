//go:build unix

package cmd_test

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/qoryai/integrations/contracts"

	"github.com/qoryai/qory/cmd"
	"github.com/qoryai/qory/internal/member/membertest"
	"github.com/qoryai/qory/internal/membersession"
	"github.com/qoryai/qory/internal/proxygit/proxygittest"
)

const memberStage = "st_8w3k0q9t2v"

// reviewProject is a [doneProject] whose workflow review starts two reviewers: checker reads each
// change, and tester one of a .txt file. Its Qory Apiary keeps the findings and the verdicts.
type reviewProject struct {
	*doneProject
	ledger   contracts.Findings
	verdicts []string
	// review is qory.review_session of the last review.
	review map[string]any
}

func newReviewProject(t *testing.T) *reviewProject {
	t.Helper()
	needsNode(t)
	p := &reviewProject{doneProject: newDoneProject(t)}
	t.Cleanup(func() {
		// The copies are read-only.
		_ = filepath.WalkDir(p.cache(), func(path string, e fs.DirEntry, _ error) error {
			if e != nil && e.IsDir() {
				return os.Chmod(path, 0o700)
			}
			return nil
		})
	})
	p.pushesForReal()
	work := filepath.Join(tempDir(t), "work")
	runGit(t, tempDir(t), "clone", "--quiet", p.bare(p.harness), work)
	writeFile(t, filepath.Join(work, "qory-module.yaml"), "apiVersion: qory.dev/v1alpha1\nname: flow\nroles:\n  agents:\n    reviewers: many\nprovides:\n  agents:\n    reviewers: [checker, tester]\n")
	writeFile(t, filepath.Join(work, "agents", "tester.md"), "---\nname: tester\ndescription: Test.\npaths: [\"*.txt\"]\n---\n\nTest.\n")
	writeFile(t, filepath.Join(work, "agents", "licences.md"), "---\nname: licences\ndescription: Read the licences.\n---\n\nRead the licences.\n")
	runGit(t, work, "add", "-A")
	runGit(t, work, "-c", "user.name=Example", "-c", "user.email=example@example.com", "commit", "--quiet", "-m", "two reviewers")
	runGit(t, work, "push", "--quiet", "origin", "HEAD")

	p.Reply(http.MethodGet, runPath+"/findings", membertest.Reply{Of: func(membertest.Request) membertest.Reply { return ok(200, p.json(p.ledger)) }})
	p.serve("findings", p.post)
	p.serve("verdict", func(r membertest.Request) (string, membertest.Reply) {
		var body struct{ Verdict string }
		_ = json.Unmarshal(r.Body, &body)
		p.verdicts = append(p.verdicts, body.Verdict)
		id := fmt.Sprintf("vd_%d", len(p.verdicts))
		return body.Verdict, ok(201, fmt.Sprintf(`{"version":1,"artifact":{"type":"verdict","name":"main","version":{"id":%q,"number":%d}}}`, id, len(p.verdicts)))
	})
	for i := range 4 {
		p.Reply(http.MethodGet, fmt.Sprintf("%s/artifacts/vd_%d/files/verdict.json", runPath, i+1), membertest.Reply{Of: func(membertest.Request) membertest.Reply { return ok(200, verdictFile(p.verdicts[i])) }})
	}
	p.Reply(http.MethodGet, runPath+"/artifacts", membertest.Reply{Of: func(r membertest.Request) membertest.Reply {
		others := p.others
		defer func() { p.others = others }()
		versions := []any{}
		for i, v := range p.verdicts {
			sum := sha256.Sum256([]byte(verdictFile(v)))
			versions = append(versions, map[string]any{"id": fmt.Sprintf("vd_%d", i+1), "number": i + 1, "stage_id": memberStage, "at": "2026-11-02T09:00:00Z",
				"writer": map[string]any{"kind": "run", "run_id": takenRun}, "approvals": []any{},
				"files": []any{map[string]any{"filename": "verdict.json", "content_type": "application/json", "size": len(verdictFile(v)), "sha256": hex.EncodeToString(sum[:])}}})
		}
		if len(versions) > 0 {
			p.others = append(slices.Clone(others), map[string]any{"type": "verdict", "name": "main", "newest_version": len(versions), "versions": versions})
		}
		return p.index(r)
	}})
	return p
}

func verdictFile(verdict string) string { return fmt.Sprintf(`{"verdict":%q}`, verdict) }

func (p *reviewProject) json(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		p.t.Error(err)
	}
	return string(b)
}

// post keeps the events of a post as Qory Apiary does.
func (p *reviewProject) post(r membertest.Request) (string, membertest.Reply) {
	var post contracts.FindingsPost
	if err := json.Unmarshal(r.Body, &post); err != nil {
		p.t.Errorf("the findings: %v\n%s", err, r.Body)
		return "", ok(400, `{"error":"invalid"}`)
	}
	if text := string(r.Body); strings.Contains(text, p.root) || strings.Contains(text, "test@example.com") {
		p.t.Errorf("the findings have what is only on this computer: %s", text)
	}
	if p.refused["findings"] {
		return "", membertest.Reply{}
	}
	if len(post.Bases) > 0 {
		// The target has one base, the last.
		p.ledger.Bases = post.Bases
	}
	var kinds []string
	var answer contracts.FindingsPostAnswer
	for _, e := range post.Events {
		kinds = append(kinds, e.Kind+" "+e.By)
		event := contracts.FindingEvent{Round: 1, Stage: memberStage, Actor: contracts.FindingActor{Kind: "qory", Name: e.By}, Version: e.Version, Reason: e.Reason}
		if e.Kind == "raise" {
			event.Kind = "raised"
			id := fmt.Sprintf("f%d", len(p.ledger.Findings)+1)
			answer.Created = append(answer.Created, contracts.FindingCreated{Ref: e.Ref, ID: id})
			p.ledger.Findings = append(p.ledger.Findings, contracts.Finding{ID: id, Target: *e.Target, Stage: e.Stage, Source: *e.Source, Severity: e.Severity,
				Place: *e.Place, Point: e.Point, Problem: e.Problem, Fix: e.Fix, Proof: e.Proof, State: "open", Events: []contracts.FindingEvent{event}})
			continue
		}
		event.Kind = map[string]string{"repeat": "repeated", "close_fixed": "closed_fixed", "close_dismissed": "closed_dismissed"}[e.Kind]
		for i := range p.ledger.Findings {
			if f := &p.ledger.Findings[i]; f.ID == e.ID {
				f.Events = append(f.Events, event)
				if e.Kind == "close_fixed" {
					f.State = "fixed"
				}
			}
		}
	}
	open := 0
	for _, f := range p.ledger.Findings {
		if f.State == "open" && f.Severity == "blocking" {
			open++
		}
	}
	if open > 0 {
		answer.OpenBlocking = []contracts.FindingsOpenBlocking{{Stage: memberStage, Count: open}}
	}
	if len(kinds) == 0 {
		kinds = []string{"bases"}
	}
	return strings.Join(kinds, ", "), ok(200, p.json(answer))
}

// builds is a session of build whose change is files, a name and a content by turns, and the next
// session is the review.
func (p *reviewProject) builds(number int, files ...string) {
	p.t.Helper()
	p.takes(number, "build", "report")
	if p.p == nil {
		p.open("claude-code")
	}
	p.ready("build", "\nOutputs: report", onBranch)
	for i := 0; i < len(files); i += 2 {
		writeFile(p.t, filepath.Join(p.root, files[i]), files[i+1])
	}
	runGit(p.t, p.root, "add", "-A")
	runGit(p.t, p.root, "commit", "--quiet", "-m", "work")
	p.reports("Done.")
	p.next = nextSession(number+1, "review")
	p.ends("Pushed to " + memberBranch + ".\nStored: report.\n" + thenTake)
	p.sent = nil
	p.next = `{"next":"end"}`
	p.takes(number+1, "review")
}

// reviews takes the review.
func (p *reviewProject) reviews() {
	p.t.Helper()
	p.review, _ = p.ready("review", "", onBranch)["review_session"].(map[string]any)
	if p.review == nil {
		p.t.Fatal("no qory.review_session")
	}
}

// path is the path name of qory.review_session.
func (p *reviewProject) path(name string) string {
	path, _ := p.review[name].(string)
	return path
}

// leaves writes the report of reviewer.
func (p *reviewProject) leaves(reviewer, findings, closes string) {
	p.t.Helper()
	writeFile(p.t, filepath.Join(p.path("reports"), reviewer+".json"), fmt.Sprintf(`{"reviewer":%q,"findings":[%s],"closes":[%s]}`, reviewer, findings, closes))
}

const (
	aFinding  = `{"severity":"blocking","quote":"work","problem":"It is not done.","fix":"Finish it.","proof":"broken rule: the file says so.","point":"The work is not finished.","file":"app.txt","line":1}`
	noReport  = "Start each reviewer named here, then call done again:\n  Reviewer %s wrote no report."
	runFailed = "Show the user this, then call take. The run has failed:\n  "
)

// TestAMembersReviews is a round with a finding, the fix, and a round that closes it.
func TestAMembersReviews(t *testing.T) {
	p := newReviewProject(t)
	p.builds(1, "app.txt", "work\n")
	p.reviews()
	commit := p.pushed[0]
	if p.review["commit"] != commit || p.path("reports") != filepath.Join(p.root, ".qory", "review-reports") {
		t.Errorf("qory.review_session is %v", p.review)
	}
	wantFile(t, filepath.Join(p.path("commit_folder"), "app.txt"), "work\n")
	if diff, err := os.ReadFile(p.path("diff")); err != nil || !strings.Contains(string(diff), "-one\n+work\n") {
		t.Errorf("the diff is %s, %v", diff, err)
	}
	p.leaves("checker", aFinding, "")
	p.leaves("tester", "", "")
	p.next = nextSession(3, "build")
	p.ends(thenTake)
	p.has("findings raise checker", "verdict changes-requested", "next-session")
	has(t, p.asked, map[string]any{"session": 2, "state": "succeeded", "draft_version": commit})
	p.at(memberBranch, commit)
	if status := gitIn(t, p.root, "status", "--porcelain"); status != "" {
		t.Errorf("the checkout has %s", status)
	}

	p.builds(3, "app.txt", "all of it\n")
	p.reviews()
	if b, err := os.ReadFile(p.path("previous_findings")); err != nil || !strings.Contains(string(b), "The work is not finished.") {
		t.Errorf("the findings of the round before are %s, %v", b, err)
	}
	if entries, err := os.ReadDir(p.path("reports")); err != nil || len(entries) != 1 {
		t.Errorf("the reports folder has %v, %v", entries, err)
	}
	p.leaves("checker", "", `{"id":"f1","state":"fixed","reason":"It is done now."}`)
	p.leaves("tester", "", "")
	copied := p.path("commit_folder")
	p.ends(thenTake)
	if _, err := os.Stat(copied); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the copy is still there after the end: %v", err)
	}
	p.has("findings close_fixed checker", "verdict passed", "next-session", `end {"state":"succeeded"}`)
	p.ends(thenTake)
	p.has("findings close_fixed checker", "verdict passed", "next-session", `end {"state":"succeeded"}`)
}

// TestTheReviewInTheRunThatBuilt is one of a change request of the run itself: it pushed the commit
// that the change request has.
func TestTheReviewInTheRunThatBuilt(t *testing.T) {
	p := newReviewProject(t)
	work := filepath.Join(tempDir(t), "work")
	runGit(t, tempDir(t), "clone", "--quiet", p.bare(p.harness), work)
	writeFile(t, filepath.Join(work, "process.yaml"), pullRequestProcess)
	runGit(t, work, "commit", "--quiet", "-a", "-m", "deliver pull-request")
	runGit(t, work, "push", "--quiet", "origin", "HEAD")
	change := p.change
	p.change = func(run, documents map[string]any) {
		change(run, documents)
		withDeliver("pull-request", "after_gate")(documents)
	}
	p.Reply(http.MethodGet, runPath+"/artifacts/av_1/files/pull-request.json", membertest.Reply{Of: func(membertest.Request) membertest.Reply { return ok(200, p.stored[0].content) }})
	p.takes(1, "build", "pull-request")
	p.open("claude-code")
	p.ready("build", "\nOutputs: pull-request", onBranch)
	commit := p.commits("work\n")
	writeFile(t, filepath.Join(p.root, ".qory", "outbox", "pull-request", "pull-request.json"), `{"title":"Add a page"}`)
	p.next = nextSession(2, "review")
	p.ends("Pushed to " + memberBranch + ".\nStored: pull-request.\n" + thenTake)
	p.takes(2, "review")
	p.reviews()
	if p.review["commit"] != commit {
		t.Errorf("the review is of %v, want %s", p.review["commit"], commit)
	}
}

// TestAMembersReviewWithoutAReport returns the reviewer without one, and goes on once it is there.
func TestAMembersReviewWithoutAReport(t *testing.T) {
	p := newReviewProject(t)
	p.builds(1, "app.txt", "work\n")
	p.reviews()
	p.leaves("checker", "", "")
	p.returns(fmt.Sprintf(noReport, "tester"))
	p.has()
	p.leaves("tester", "", "")
	p.ends(thenTake)
	p.has("verdict passed", "next-session", `end {"state":"succeeded"}`)
}

// TestAReportIsNotValidToTheLastTry posts what the other reviewer found, and ends the run.
func TestAReportIsNotValidToTheLastTry(t *testing.T) {
	p := newReviewProject(t)
	p.builds(1, "app.txt", "work\n")
	p.reviews()
	p.leaves("checker", aFinding, "")
	writeFile(t, filepath.Join(p.path("reports"), "tester.json"), "{")
	const cause = "Reviewer tester wrote a report that is not one JSON object: "
	for range 2 {
		if text, failed := p.done(); !failed || !strings.HasPrefix(text, "Start each reviewer named here, then call done again:\n  "+cause) {
			t.Fatalf("failed is %v: %s", failed, text)
		}
	}
	p.has()
	if text, failed := p.done(); failed || !strings.HasPrefix(text, runFailed+cause) {
		t.Errorf("failed is %v: %s", failed, text)
	}
	p.has("findings raise checker", `end {"state":"failed","reason":"harness_invalid","fault":{"module":"flow","from":"workspace"}}`)
}

// TestTheReviewIsOfWhatIsPushed has the agent change the copy, the checkout and its commits in the
// review: the round is one of the pushed commit, and the next session has the changes.
func TestTheReviewIsOfWhatIsPushed(t *testing.T) {
	p := newReviewProject(t)
	p.builds(1, "app.txt", "work\n")
	writeFile(t, filepath.Join(p.root, "sub", "a.txt"), "of the member\n")
	p.reviews()
	commit := p.pushed[0]
	wantFile(t, filepath.Join(p.path("commit_folder"), "sub", "a.txt"), "a\n")
	copied := p.path("commit_folder")
	if err := errors.Join(os.Chmod(copied, 0o700), os.Chmod(filepath.Join(copied, "app.txt"), 0o600), os.WriteFile(filepath.Join(copied, "app.txt"), []byte("other\n"), 0o600)); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(p.root, "app.txt"), "of the agent\n")
	runGit(t, p.root, "commit", "--quiet", "-m", "in the review", "app.txt")
	p.leaves("checker", aFinding, "")
	p.leaves("tester", "", "")
	p.next = nextSession(3, "build")
	p.ends(thenTake)
	p.has("findings raise checker", "verdict changes-requested", "next-session")
	has(t, p.asked, map[string]any{"draft_version": commit})
	if version := p.ledger.Findings[0].Events[0].Version; version != "" && version != commit {
		t.Errorf("the finding is of %s", version)
	}
	if at := strings.TrimSpace(gitIn(t, p.bare("acme/app"), "rev-parse", memberBranch)); at != commit {
		t.Errorf("the server has %s", at)
	}
	wantFile(t, filepath.Join(p.root, "sub", "a.txt"), "of the member\n")

	p.takes(3, "build", "report")
	p.ready("build", "\nOutputs: report", onBranch)
	p.reports("Done.")
	p.next = `{"next":"end"}`
	p.ends("Pushed to " + memberBranch + ".\nStored: report.\n" + thenTake)
	if got := gitIn(t, p.bare("acme/app"), "log", "--format=%s", commit+".."+memberBranch); got != "Changes left by run 57\nin the review\n" {
		t.Errorf("the next session pushes\n%s", got)
	}
}

// TestTheAgentSendsAVerdictInAReview may not say passed: that is the round's.
func TestTheAgentSendsAVerdictInAReview(t *testing.T) {
	p := newReviewProject(t)
	p.builds(1, "app.txt", "work\n")
	p.reviews()
	if out, err := run(t, "run", "verdict", "passed"); err == nil {
		t.Errorf("the verdict is sent: %s", out)
	} else {
		t.Log(err)
	}
	p.has()
	p.leaves("checker", "", "")
	p.leaves("tester", "", "")
	p.ends(thenTake)
	p.has("verdict passed", "next-session", `end {"state":"succeeded"}`)
}

// TestTheReviewersOfAChange expects only checker for a change that tester does not read.
func TestTheReviewersOfAChange(t *testing.T) {
	p := newReviewProject(t)
	p.builds(1, "guide.md", "work\n")
	p.reviews()
	p.leaves("checker", "", "")
	p.ends(thenTake)
	p.has("verdict passed", "next-session", `end {"state":"succeeded"}`)
}

// TestAReviewGoesOnAfterAStop stops the preparation and the end of a review after each step, in
// the program or with it: nothing is posted twice.
func TestAReviewGoesOnAfterAStop(t *testing.T) {
	stop := errors.New("closed")
	for _, step := range []membersession.Step{membersession.StepReady, membersession.StepChecked, membersession.StepPushed, membersession.StepRound, membersession.StepAsked, membersession.StepEnded} {
		for _, reopen := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/%v", step, reopen), func(t *testing.T) {
				p := newReviewProject(t)
				p.builds(1, "app.txt", "work\n")
				stopped := false
				t.Cleanup(cmd.SetMemberStop(func(s membersession.Step) error {
					if s == step && !stopped {
						stopped = true
						return stop
					}
					return nil
				}))
				if step == membersession.StepReady {
					if text, failed := p.take(); !failed || !strings.HasSuffix(text, "closed") {
						t.Fatalf("failed is %v: %s", failed, text)
					}
					if reopen {
						p.open("claude-code")
					}
				}
				p.reviews()
				p.leaves("checker", aFinding, "")
				p.leaves("tester", "", "")
				if step != membersession.StepReady {
					if text, failed := p.done(); !failed || text != "Call done again. If it fails again, show the user the cause:\n  closed" {
						t.Fatalf("failed is %v: %s", failed, text)
					}
					if reopen {
						p.open("claude-code")
						if text, failed := p.take(); failed {
							t.Fatal(text)
						}
					}
				}
				p.ends(thenTake)
				p.has("findings raise checker", "verdict changes-requested", "next-session", `end {"state":"succeeded"}`)
			})
		}
	}
}

// TestALostAnswerInAReview loses the answer of a post whose request got through.
func TestALostAnswerInAReview(t *testing.T) {
	for _, name := range []string{"findings", "verdict"} {
		t.Run(name, func(t *testing.T) {
			p := newReviewProject(t)
			p.builds(1, "app.txt", "work\n")
			p.reviews()
			p.leaves("checker", aFinding, "")
			p.leaves("tester", "", "")
			p.lost[name] = true
			text, failed := p.done()
			t.Logf("failed is %v: %s\n%s", failed, text, strings.Join(p.sent, "\n"))
			if failed {
				p.ends(thenTake)
			}
			if n := strings.Count(strings.Join(p.sent, "\n"), "raise checker"); n != 1 {
				t.Errorf("the finding is raised %d times", n)
			}
		})
	}
}

// TestTheCopyOfAReviewGoes with the work item, in the program that made it and in another one.
func TestTheCopyOfAReviewGoes(t *testing.T) {
	for _, reopen := range []bool{false, true} {
		t.Run(fmt.Sprintf("closed is %v", reopen), func(t *testing.T) {
			p := newReviewProject(t)
			p.builds(1, "app.txt", "work\n")
			p.reviews()
			copied := p.path("commit_folder")
			if _, err := os.Stat(copied); err != nil {
				t.Fatal(err)
			}
			if reopen {
				p.open("claude-code")
			}
			if text, failed := p.p.call("hand_back", `{}`); failed {
				t.Fatal(text)
			}
			if _, err := os.Stat(copied); !errors.Is(err, fs.ErrNotExist) {
				t.Errorf("the copy is still there: %v", err)
			}
		})
	}
}

// TestTheSuiteOfAReview gives the review the result of the suite of what is pushed, also in a
// program that is opened after it ran.
func TestTheSuiteOfAReview(t *testing.T) {
	p := newReviewProject(t)
	p.hasSuite("true")
	p.builds(1, "app.txt", "work\n")
	for range 2 {
		p.reviews()
		if b, err := os.ReadFile(p.path("suite_result")); err != nil || !strings.Contains(string(b), `"exit":0`) {
			t.Errorf("the result is %s, %v", b, err)
		}
		p.open("claude-code")
	}
}

// TestTheReviewOfACommitOfAColleague: the agent commits nothing, and done brings in what a
// colleague pushed meanwhile. The session ended at that commit, so the review is of it.
func TestTheReviewOfACommitOfAColleague(t *testing.T) {
	p := newReviewProject(t)
	p.builds(1, "app.txt", "work\n")
	p.reviews()
	p.leaves("checker", aFinding, "")
	p.leaves("tester", "", "")
	p.next = nextSession(3, "build")
	p.ends(thenTake)

	p.takes(3, "build", "report")
	p.ready("build", "\nOutputs: report", onBranch)
	theirs := p.colleague(memberBranch, "app.txt", "of a colleague\n")
	p.reports("Done.")
	p.next = nextSession(4, "review")
	p.ends("Stored: report.\n" + thenTake)
	has(t, p.asked, map[string]any{"draft_version": theirs})
	p.takes(4, "review")
	p.reviews()
	if p.review["commit"] != theirs {
		t.Errorf("the review is of %v, want %s", p.review["commit"], theirs)
	}
	wantFile(t, filepath.Join(p.path("commit_folder"), "app.txt"), "of a colleague\n")
}

// TestTheReviewOfAMergeOfTheBase is one of the merge with a base that moved, whose suite the review
// has. The next session with no commit runs none.
func TestTheReviewOfAMergeOfTheBase(t *testing.T) {
	p := newReviewProject(t)
	ran := p.hasSuite("true")
	p.onceAt(membersession.StepChecked, func() { p.colleague("main", "base.txt", "1\n") })
	p.builds(1, "app.txt", "work\n")
	p.reviews()
	merge := p.commit("HEAD")
	if p.commit("HEAD^2") == "" || p.review["commit"] != merge || p.path("suite_result") == "" {
		t.Errorf("qory.review_session is %v, want the merge %s and its suite", p.review, merge)
	}
	p.leaves("checker", aFinding, "")
	p.leaves("tester", "", "")
	p.next = nextSession(3, "build")
	p.ends(thenTake)
	wantFile(t, ran, "work\n")

	p.takes(3, "build", "report")
	p.ready("build", "\nOutputs: report", onBranch)
	p.reports("Done.")
	p.next = `{"next":"end"}`
	p.ends("Stored: report.\n" + thenTake)
	wantFile(t, ran, "work\n")
}

// hooksAfter has the target version name the harness, with hooks at the end of build or of the review.
func (p *reviewProject) hooksAfter(hooks string, files ...string) {
	p.t.Helper()
	p.git.Repository(p.t, "example-org/base", "main", map[string]string{"software/qory-stack.yaml": fmt.Sprintf(`apiVersion: qory.dev/v1alpha1
name: software
modules:
  - name: core
    source: {git: %s, ref: main}
  - name: flow
    source: {git: %s, ref: main}
workflows:
  build:
    name: Build
    access: write
    plan: change-plan
    hook_points:
      after-build: {at: end, kinds: [check, review]}
  review:
    name: Review
    access: read
    review_group: reviewers
    hook_points:
      after-review: {at: end, kinds: [check, review]}
extending:
  hooks: {per_point: 5, per_workflow: 10, timeout: 10m}
`, p.git.URL("example-org/core"), p.git.URL(p.harness))})
	p.ofProject = true
	p.head = p.colleague("main", append(slices.Clone(files), "qory.yaml", "apiVersion: qory.dev/v1alpha1\nharness:\n  extends: {git: "+p.git.URL("example-org/base")+
		", ref: main, path: software}\n  target:\n    runtime: claude\n  hooks:\n"+hooks)...)
}

// TestTheHooksOfAReview run once, on the commit under review, before the round: it has the finding
// of a red one and sends the only verdict. They do not find the reports of the reviewers.
func TestTheHooksOfAReview(t *testing.T) {
	p := newReviewProject(t)
	runs := filepath.Join(tempDir(t), "runs")
	p.hooksAfter("    - {at: after-review, kind: check, run: scripts/check.sh}\n    - {at: after-review, kind: review, agent: licences}\n",
		"scripts/check.sh", "#!/bin/sh\n(cat app.txt; ls .qory) >> '"+runs+"'\nexit 3\n")
	p.builds(1, "app.txt", "work\n")
	p.reviews()
	writeFile(t, filepath.Join(p.root, "app.txt"), "later\n")
	runGit(t, p.root, "commit", "--quiet", "-m", "in the review", "app.txt")
	p.leaves("checker", "", "")
	report := filepath.Join(p.root, ".qory", "runs", takenRun, "hooks", "2-1", "licences.json")
	text, failed := p.done()
	if failed || !strings.Contains(text, "\n  Review the work in "+p.path("commit_folder")+" and write your report to "+report+".\n") {
		t.Fatalf("failed is %v: %s", failed, text)
	}
	p.has()
	writeFile(t, report, `{"reviewer":"licences","findings":[]}`)
	p.returns(fmt.Sprintf(noReport, "tester"))
	p.has("findings raise hook-0")
	p.leaves("tester", "", "")
	p.ends(checkFailed + thenTake)
	p.has("findings raise hook-0", "verdict changes-requested", "next-session", `end {"state":"succeeded"}`)
	wantFile(t, runs, "work\nartifacts\noutbox\nrepositories\n")
}

// TestTheReviewOfASecondRepository is build with a change request in a second repository, and its
// review, with hooks at the end of both. Those of build have the last commit of each repository before
// one of them is pushed, and run again after a commit in the second alone. The review and its hook have
// the pushed heads, with the suite of each, also in a program that is opened after the push and when
// the folder has a later commit.
func TestTheReviewOfASecondRepository(t *testing.T) {
	p := newReviewProject(t)
	f := withFolder(p.doneProject)
	t.Cleanup(cmd.SetFullSuite(true))
	f.webHead = f.toWeb("fix-web", "qory.yaml", "commands:\n  test: 'true'\n")
	runs := filepath.Join(tempDir(t), "runs")
	p.hooksAfter("    - {at: after-build, kind: check, run: scripts/see.sh build}\n    - {at: after-build, kind: review, agent: licences}\n"+
		"    - {at: after-review, kind: check, run: scripts/see.sh review}\ncommands:\n  test: 'true'\n",
		"scripts/see.sh", "#!/bin/sh\ncd "+webFolder+"\necho $1 $(cat ../../../app.txt web.txt) $(git rev-parse HEAD) $(git status --porcelain) $(git --git-dir='"+
			f.bare("acme/web")+"' rev-parse fix-web) >> '"+runs+"'\n")
	f.takes(1, "build")
	f.open("claude-code")
	f.ready("build", "", onBranch+webBranch)
	app, first := f.commits("work\n"), f.commitsInWeb("two\n")
	asks := func() {
		t.Helper()
		if text, failed := f.done(); failed || !strings.HasPrefix(text, "Start a new agent for the hook licences") {
			t.Fatalf("failed is %v: %s", failed, text)
		}
	}
	asks()
	left := filepath.Join(f.web, "left.txt")
	writeFile(t, left, "of the agent\n")
	f.returns(inWeb + "Remove or commit left.txt, then call done again.")
	if err := os.Remove(left); err != nil {
		t.Fatal(err)
	}
	web := f.commitsInWeb("three\n")
	asks()
	writeFile(t, filepath.Join(f.root, ".qory", "runs", takenRun, "hooks", "1-1", "licences.json"), `{"reviewer":"licences","findings":[]}`)
	f.next = nextSession(2, "review")
	f.ends(pushedApp + "\n" + pushedWeb + "\n" + thenTake)
	f.hasReported("acme/web R_2002 fix-web "+web, "acme/app R_1001 "+memberBranch+" "+app)

	f.commitsInWeb("later\n")
	f.takes(2, "review")
	for range 2 {
		f.open("claude-code")
		p.review, _ = f.ready("review", "", onBranch+webBranch)["review_session"].(map[string]any)
		repositories, _ := p.review["repositories"].([]any)
		if p.review["commit"] != app || len(repositories) != 1 {
			t.Fatalf("qory.review_session is %v", p.review)
		}
		of := repositories[0].(map[string]any)
		has(t, of, map[string]any{"name": filepath.Base(webFolder), "folder": webFolder, "base": f.onWeb("main"), "commit": web})
		wantFile(t, filepath.Join(of["commit_folder"].(string), "web.txt"), "three\n")
		if diff, err := os.ReadFile(of["diff"].(string)); err != nil || !strings.Contains(string(diff), "-one\n+three\n") {
			t.Errorf("the diff is %s, %v", diff, err)
		}
		for _, r := range []map[string]any{p.review, of} {
			result, _ := r["suite_result"].(string)
			if b, err := os.ReadFile(result); err != nil || !strings.Contains(string(b), `"exit":0`) {
				t.Errorf("the suite is %s, %v", b, err)
			}
		}
	}
	p.leaves("checker", "", "")
	p.leaves("tester", "", "")
	f.sent, f.next = nil, `{"next":"end"}`
	f.ends(thenTake)
	f.has("verdict passed", "next-session", `end {"state":"succeeded"}`)
	has(t, f.asked, map[string]any{"draft_version": app})
	f.asksOfWeb(map[string]any{"draft_version": web})
	wantFile(t, runs, fmt.Sprintf("build work two %s %s\nbuild work three %s %s\nreview work three %[3]s %[3]s\n", first, f.webHead, web, f.webHead))
}

// TestTheHooksOfASecondRepository run when the project has a .gitignore in .qory that does not have
// the change requests.
func TestTheHooksOfASecondRepository(t *testing.T) {
	p := newReviewProject(t)
	f := withFolder(p.doneProject)
	runs := filepath.Join(tempDir(t), "runs")
	p.hooksAfter("    - {at: after-build, kind: check, run: scripts/see.sh}\n", ".qory/.gitignore", "harness/\nartifacts/\n",
		"scripts/see.sh", "#!/bin/sh\ncat app.txt "+webFolder+"/web.txt >> '"+runs+"'\n")
	f.takes(1, "build")
	f.open("claude-code")
	f.ready("build", "", onBranch+webBranch)
	f.commits("work\n")
	f.commitsInWeb("two\n")
	f.ends(pushedApp + "\n" + pushedWeb + "\n" + thenTake)
	wantFile(t, runs, "work\ntwo\n")
}

// verifies gives the work item a verified commit, commit, with a locked check that fails and writes
// what the shell makes of says to the file ran.
func (p *reviewProject) verifies(says string) (commit, ran string) {
	t := p.t
	t.Helper()
	t.Cleanup(cmd.SetPlainStepClones())
	change := p.change
	p.change = func(run, documents map[string]any) {
		change(run, documents)
		workflows := documents["harness"].(map[string]any)["harness"].(map[string]any)["workflows"].(map[string]any)
		workflows["verify"].(map[string]any)["access"] = "write-no-push"
	}
	commit = p.colleague(memberBranch, "app.txt", "work\n", "tests/a.txt", "changed\n")
	p.pushed = []string{commit}
	p.ledger.Bases = []contracts.FindingBase{{Target: contracts.Target{Collection: "R_1001", Address: &contracts.TargetAddress{System: proxygittest.Host, Path: "acme/app"}}, Base: p.head}}
	ran = filepath.Join(tempDir(t), "ran")
	file := func(id, name, content string) any {
		p.Reply(http.MethodGet, runPath+"/artifacts/"+id+"/files/"+name, ok(200, content))
		sum := sha256.Sum256([]byte(content))
		return map[string]any{"filename": name, "content_type": "application/json", "size": len(content), "sha256": hex.EncodeToString(sum[:])}
	}
	version := func(typ, id, workflow, content string) any {
		return map[string]any{"type": typ, "name": "main", "stage_id": nil, "approved_version": id, "newest_version": 1, "changed_after_approval": false,
			"versions": []any{map[string]any{"id": id, "number": 1, "stage_id": memberStage, "at": "2026-11-02T09:00:00Z", "cancelled": false, "withdrawn": false, "note": nil,
				"writer": map[string]any{"kind": "run", "run_id": "r1", "workflow": workflow}, "files": []any{file(id, typ+".json", content)}, "approvals": []any{}}}}
	}
	p.others = []any{
		version("check-criteria", "av_cr", "write-criteria", `{"summary":"It works.","criteria":[{"id":"ac-1","text":"It works.","check":"Tests"}]}`),
		version("check-lock", "av_lk", "write-checks", fmt.Sprintf(`{"criteria": {"version": 1}, "step_manifest": {"steps": [{"id": "ac-1-1", "command": "echo %s >> '%s'; exit 1", "result_file": "out/a.json", "minutes": 5, "read_only": []}], `+
			`"put_back": {"base": [{"commit": %q}], "folders": [{"path": "tests"}], "keep": [], "steps": ["ac-1-1"]}}}`, says, ran, p.head)),
		version("verification", "av_ve", "verify", string(verificationOn(commit, 1, metRow, ""))),
	}
	return commit, ran
}

// TestTheReviewAfterVerify reads the results of the checks and the check files that changed, and
// the checks that failed are findings of the round. The checks run again when the program was
// closed since.
func TestTheReviewAfterVerify(t *testing.T) {
	for _, reopen := range []bool{false, true} {
		t.Run(fmt.Sprintf("closed is %v", reopen), func(t *testing.T) {
			p := newReviewProject(t)
			commit, ran := p.verifies("ran")
			p.takes(1, "verify")
			p.open("claude-code")
			if text, failed := p.take(); failed {
				t.Fatal(text)
			}
			p.next = nextSession(2, "review")
			p.ends(thenTake)
			p.sent, p.next = nil, `{"next":"end"}`
			if reopen {
				p.open("claude-code")
			}
			p.takes(2, "review")
			p.reviews()
			if p.review["commit"] != commit || p.path("verification") == "" || p.path("suite_result") != "" {
				t.Errorf("qory.review_session is %v", p.review)
			}
			results, _ := p.inputs()["step_results"].(string)
			if b, err := os.ReadFile(filepath.Join(results, "second", "put-back.json")); err != nil || !strings.Contains(string(b), "tests/a.txt") {
				t.Errorf("the changed check files are %s, %v", b, err)
			}
			p.leaves("checker", "", "")
			p.leaves("tester", "", "")
			p.ends(thenTake)
			if got := strings.Join(p.sent, "\n"); !strings.HasPrefix(got, "findings raise locked-checks") || !strings.HasSuffix(got, "\nverdict changes-requested\nnext-session\n"+`end {"state":"succeeded"}`) {
				t.Errorf("the run sent\n%s", got)
			}
			// Once for the change and once for the check files of before.
			if b, _ := os.ReadFile(ran); strings.Count(string(b), "ran\n") != map[bool]int{false: 2, true: 4}[reopen] {
				t.Errorf("the checks ran\n%s", b)
			}
		})
	}
}

// TestTheReviewAfterVerifyOfASecondRepository has the results of checks that ran on the pushed head of
// both repositories, whatever the folder has since. They run again when the program was closed since.
func TestTheReviewAfterVerifyOfASecondRepository(t *testing.T) {
	for _, reopen := range []bool{false, true} {
		t.Run(fmt.Sprintf("closed is %v", reopen), func(t *testing.T) {
			p := newReviewProject(t)
			f := withFolder(p.doneProject)
			commit, ran := p.verifies("$(cat " + webFolder + "/web.txt)")
			p.takes(1, "verify")
			p.open("claude-code")
			if text, failed := p.take(); failed {
				t.Fatal(text)
			}
			p.next = nextSession(2, "review")
			p.ends(thenTake)
			p.sent, p.next = nil, `{"next":"end"}`
			f.commitsInWeb("later\n")
			if reopen {
				p.open("claude-code")
			}
			p.takes(2, "review")
			p.review, _ = p.ready("review", "", onBranch+webBranch)["review_session"].(map[string]any)
			repositories, _ := p.review["repositories"].([]any)
			if p.review["commit"] != commit || len(repositories) != 1 {
				t.Fatalf("qory.review_session is %v", p.review)
			}
			of := repositories[0].(map[string]any)
			has(t, of, map[string]any{"folder": webFolder, "base": f.onWeb("main"), "commit": f.webHead})
			wantFile(t, filepath.Join(of["commit_folder"].(string), "web.txt"), "one\n")
			p.leaves("checker", "", "")
			p.leaves("tester", "", "")
			p.ends(thenTake)
			if got := strings.Join(p.sent, "\n"); !strings.HasPrefix(got, "findings raise locked-checks") || !strings.Contains(got, "\nverdict changes-requested\n") {
				t.Errorf("the run sent\n%s", got)
			}
			has(t, p.asked, map[string]any{"draft_version": commit})
			f.asksOfWeb(map[string]any{"draft_version": f.webHead})
			// Once for the change and once for the check files of before.
			wantFile(t, ran, strings.Repeat("one\n", map[bool]int{false: 2, true: 4}[reopen]))
		})
	}
}

// TestTheRealReview is a review of the harness checkout at QORY_TEST_HARNESS without a report: its
// end check runs, then done names each reviewer that the change needs, and then takes the reports.
func TestTheRealReview(t *testing.T) {
	needsRealHarness(t)
	p := newReviewProject(t)
	p.realHarness()
	p.pushed = []string{p.colleague(memberBranch, "app.txt", "work\n")}
	p.ledger.Bases = []contracts.FindingBase{{Target: contracts.Target{Collection: "R_1001", Address: &contracts.TargetAddress{System: proxygittest.Host, Path: "acme/app"}}, Base: p.head}}
	p.takes(1, "review-implementation")
	p.open("claude-code")
	text, failed := p.take()
	t.Log(text)
	if failed {
		t.Fatal("no review")
	}
	p.review, _ = p.inputs()["review_session"].(map[string]any)
	text, failed = p.done()
	t.Log(text)
	reviewers := regexp.MustCompile(`Reviewer (\S+) wrote no report\.`).FindAllStringSubmatch(text, -1)
	if !failed || len(reviewers) == 0 {
		t.Fatal("no reviewer is named")
	}
	for _, r := range reviewers {
		p.leaves(r[1], "", "")
	}
	p.ends(thenTake)
	p.has("verdict passed", "next-session", `end {"state":"succeeded"}`)
}
