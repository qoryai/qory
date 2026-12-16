package cmd

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/qoryai/integrations/contracts"

	"github.com/qoryai/qory/internal/reviewround"
	"github.com/qoryai/qory/internal/secretmask"
)

// rlo is U+202E, the bidirectional control that shows the text after it right to left.
var rlo = string(rune(0x202e))

// sha256Hex is the SHA-256 of text in lower-case hex.
func sha256Hex(text string) string {
	sum := sha256.Sum256([]byte(text))
	return hex.EncodeToString(sum[:])
}

// TestAnAgentFileKeyHasThePathAndTheContent: a key is agent-file:<path>:<mark>, with the
// path as it is when it is plain, Go-quoted when it has a character that is not printable,
// is not UTF-8 or starts with ", and as the SHA-256 of the path when that form is longer
// than 3,000 bytes. No two paths or marks of these give one key.
func TestAnAgentFileKeyHasThePathAndTheContent(t *testing.T) {
	sum := sha256Hex("{}\n")
	long := ".claude/" + strings.Repeat("a", 3000)
	for _, c := range []struct{ path, mark, want string }{
		{".claude/settings.json", sum, "agent-file:.claude/settings.json:" + sum},
		{".claude/settings.json", markRemoved, "agent-file:.claude/settings.json:deleted"},
		{".claude/skills/x", markLink + "abc", "agent-file:.claude/skills/x:link-abc"},
		{"sub/.claude/a b:c.md", sum, "agent-file:sub/.claude/a b:c.md:" + sum},
		{".claude/\x1b[31m.md", sum, `agent-file:".claude/\x1b[31m.md":` + sum},
		{".claude/" + rlo + "evil.md", sum, `agent-file:".claude/\` + "u202eevil.md\":" + sum},
		{".claude/\xff.md", sum, `agent-file:".claude/\xff.md":` + sum},
		{`"CLAUDE.md`, sum, `agent-file:"\"CLAUDE.md":` + sum},
		{long, sum, "agent-file:sha256-path-" + sha256Hex(long) + ":" + sum},
	} {
		if got := agentFileKey(c.path, c.mark); got != c.want {
			t.Errorf("the key of %q and %q is %q, want %q", c.path, c.mark, got, c.want)
		}
	}
	keys := map[string]string{}
	for _, path := range []string{"CLAUDE.md", `"CLAUDE.md"`, "CLAUDE.md:deleted", "CLAUDE.md\x00", "CLAUDE.md\x01"} {
		for _, mark := range []string{sum, markRemoved, markLink + sum[:40], markSubmodule + sum[:40]} {
			key := agentFileKey(path, mark)
			if was, ok := keys[key]; ok {
				t.Errorf("%q and %q have the key %q", was, path+" "+mark, key)
			}
			keys[key] = path + " " + mark
		}
	}
}

// agentFiles are an added settings file, a removed CLAUDE.md and a link.
var agentFiles = []agentFile{
	{path: ".claude/settings.json", key: agentFileKey(".claude/settings.json", sha256Hex("{}\n"))},
	{path: "CLAUDE.md", removed: true, key: agentFileKey("CLAUDE.md", markRemoved)},
	{path: ".claude/skills", key: agentFileKey(".claude/skills", markLink+"0123456789abcdef0123456789abcdef01234567")},
}

// agentFinding is the stored finding of the agent file in the state, on target.
func agentFinding(id string, file agentFile, state string, target contracts.Target) contracts.Finding {
	by := contracts.FindingActor{Kind: "qory", Name: agentFilesCheck}
	events := []contracts.FindingEvent{{Kind: storedRaised, Round: 1, Stage: buildStage, Actor: by}}
	if state == "accepted" {
		events = append(events, contracts.FindingEvent{Kind: "accepted", Round: 1, Stage: buildStage, Actor: contracts.FindingActor{Kind: "person"}})
	}
	return contracts.Finding{ID: id, Target: target, Stage: buildStage,
		Source: contracts.FindingSource{Kind: sourceCheck, Name: agentFilesCheck}, Severity: severityNeedsApproval,
		Place: contracts.FindingPlace{Quote: "q", File: file.path}, Point: "p", Problem: "p", Fix: "f", Proof: file.key,
		State: state, Events: events}
}

// TestEachAgentFileRaisesOneFindingForEachContent: each agent file of a change raises a
// needs-approval finding of the check agent-files, with its key as the proof and its path
// as the place, which passes the run contract's schema. A finding with the key on the
// target, open, or accepted by a person in another stage, raises none again; a finding of
// another content, another target or another source does not count.
func TestEachAgentFileRaisesOneFindingForEachContent(t *testing.T) {
	events, err := ledgerWhere.agentFileEvents(&refs{}, contracts.Findings{}, agentFiles, true)
	if err != nil || len(events) != 3 {
		t.Fatalf("the events are %+v, %v, want three raises", events, err)
	}
	for i, e := range events {
		f := agentFiles[i]
		if e.Kind != eventRaise || e.By != agentFilesCheck || e.Ref != "r"+strconv.Itoa(i+1) || e.Severity != "needs-approval" ||
			*e.Source != (contracts.FindingSource{Kind: "check", Name: "agent-files"}) || e.Stage != buildStage ||
			e.Proof != f.key || e.Place.File != f.path || e.Place.Quote != e.Point || e.Target.Collection != ledgerTarget.Collection {
			t.Errorf("raise %d is %+v, want the agent file %+v", i, e, f)
		}
	}
	validateEvents(t, nil, events)

	other := ledgerTarget
	other.Collection = "R_2002"
	changed := agentFile{path: ".claude/settings.json", key: agentFileKey(".claude/settings.json", sha256Hex("{\"a\":1}\n"))}
	found := contracts.Findings{Findings: []contracts.Finding{
		agentFinding("f1", agentFiles[0], "open", ledgerTarget),
		agentFinding("f2", agentFiles[1], "accepted", ledgerTarget),
		agentFinding("f3", agentFiles[2], "open", other),
	}}
	found.Findings[1].Stage = verifyStage
	notAgent := agentFinding("f4", changed, "open", ledgerTarget)
	notAgent.Source.Name = "suite"
	found.Findings = append(found.Findings, notAgent)
	events, err = ledgerWhere.agentFileEvents(&refs{}, found, append(slices.Clone(agentFiles), changed), true)
	if err != nil || len(events) != 2 || events[0].Proof != agentFiles[2].key || events[1].Proof != changed.key {
		t.Errorf("the events are %+v, %v, want raises of the link on this target and of the changed settings", events, err)
	}
	if _, err := ledgerWhere.agentFileEvents(&refs{}, contracts.Findings{Findings: []contracts.Finding{found.Findings[0], found.Findings[0]}}, agentFiles, true); err == nil {
		t.Error("a GET that lists a finding twice gave events")
	}
}

// TestAnAgentFileWhoseKeyTheMaskChangesIsRaisedInEachRound: a key with a value that qory
// masks is stored masked, so it never matches, and the file is raised again: a second
// finding, never a missing one.
func TestAnAgentFileWhoseKeyTheMaskChangesIsRaisedInEachRound(t *testing.T) {
	const secret = "s3cr3t-value-of-the-run"
	set := secretmask.New()
	set.Add(secret)
	old := secretmask.SetDefault(set)
	t.Cleanup(func() { secretmask.SetDefault(old) })
	file := agentFile{path: ".claude/" + secret + ".md", key: agentFileKey(".claude/"+secret+".md", sha256Hex("x"))}
	stored := agentFinding("f1", file, "open", ledgerTarget)
	stored.Proof = maskText(file.key)
	events, err := ledgerWhere.agentFileEvents(&refs{}, contracts.Findings{Findings: []contracts.Finding{stored}}, []agentFile{file}, true)
	if err != nil || len(events) != 1 {
		t.Errorf("the events are %+v, %v, want one raise", events, err)
	}
	if masked := maskedEvents(events); len(masked) != 1 || strings.Contains(masked[0].Proof+masked[0].Point+masked[0].Place.File, secret) {
		t.Errorf("the posted raise is %+v, with the secret", masked)
	}
}

// TestTheTextsOfAnAgentFileFinding: the point, the problem and the fix of a changed, a
// removed and an unread-base file, for the member who approves; the path is quoted and
// cut at 200 characters, with each character that is not printable as ?, and place.file
// has at most 300.
func TestTheTextsOfAnAgentFileFinding(t *testing.T) {
	point := `Check the change to ".claude/settings.json" before you approve: a file at this path sets what an agent may do in the repository, and the review did not judge it.`
	rest := ` A file at this path sets the settings, hooks, tools or instructions of an agent that works in the repository. The reviewers do not judge such a file, so a member approves each change to it.`
	fix := `Read the change to ".claude/settings.json" and check what it lets an agent run, read or send. If you agree with it, approve the stage, which accepts this finding. If you do not, request changes.`
	for _, c := range []struct {
		removed, baseRead bool
		problem           string
	}{
		{false, true, `The change adds or changes ".claude/settings.json".` + rest},
		{true, true, `The change removes ".claude/settings.json".` + rest},
		{true, false, `qory could not read the base of the change, so it counts ".claude/settings.json" in the commit as changed.` + rest},
	} {
		got := agentFileText(agentFile{path: ".claude/settings.json", removed: c.removed}, c.baseRead)
		if got.point != point || got.problem != c.problem || got.fix != fix {
			t.Errorf("removed %v, base read %v: the texts are\n%q\n%q\n%q", c.removed, c.baseRead, got.point, got.problem, got.fix)
		}
	}
	long := ".claude/" + strings.Repeat("a", 300) + "\x1b"
	got := agentFileText(agentFile{path: long}, true)
	if want := strconv.Quote(long[:200] + "..."); !strings.Contains(got.point, want) || len(got.point) > maxPoint {
		t.Errorf("the point of a path of 309 characters is %q, want %s in at most %d characters", got.point, want, maxPoint)
	}
	if file := placeFile(long); len([]rune(file)) != maxPlaceFile || !strings.HasPrefix(file, `".claude/aaa`) || !strings.HasSuffix(file, "…") {
		t.Errorf("place.file of a path of 309 characters is %q", file)
	}
	if file := placeFile(".claude/" + rlo + "evil.md"); file != `".claude/\`+"u202eevil.md\"" {
		t.Errorf("place.file of a path with a format character is %q", file)
	}
	events, err := ledgerWhere.agentFileEvents(&refs{}, contracts.Findings{}, []agentFile{{path: long, key: agentFileKey(long, markRemoved)}}, true)
	if err != nil {
		t.Fatal(err)
	}
	validateEvents(t, nil, events)
}

// TestTheBuilderGetsNoFindingThatAMemberApproves: open-findings.json of the session that
// writes leaves out each finding of the check agent-files and each needs-approval finding,
// and keeps the other open findings.
func TestTheBuilderGetsNoFindingThatAMemberApproves(t *testing.T) {
	approve := apiaryFinding("f3", "reviewer", "code-reviewer", "open")
	approve.Severity = severityNeedsApproval
	data, err := builderFindings(2, listing(
		apiaryFinding("f1", "reviewer", "code-reviewer", "open"),
		agentFinding("f2", agentFiles[0], "open", ledgerTarget),
		approve,
		apiaryFinding("f4", "check", "suite", "open"),
	))
	if err != nil {
		t.Fatal(err)
	}
	if _, findings := decodedFile(t, data); !slices.Equal(ids(findings), []string{"f1", "f4"}) {
		t.Errorf("the builder gets %v, want f1 and f4", ids(findings))
	}
}

// TestABuilderReplyToAnAgentFileFindingIsNotPosted: a ledger row with a reply to a finding
// of the check agent-files posts no reply, and is not counted as hidden; the reply to the
// other finding is posted.
func TestABuilderReplyToAnAgentFileFindingIsNotPosted(t *testing.T) {
	found := listing(apiaryFinding("f1", "reviewer", "code-reviewer", "open"), agentFinding("f2", agentFiles[0], "open", ledgerTarget))
	ledger := `{"steps":[
	  {"id":"fix:f1","state":"done","pass":2,"reply":{"kind":"fixed","reason":"Fixed."}},
	  {"id":"fix:f2","state":"done","pass":2,"reply":{"kind":"disputed","reason":"The security team approved this file."}}
	]}`
	got, hidden, err := replyEvents([]byte(ledger), "implement-changes", found, nil)
	want := []contracts.FindingsPostEvent{{Kind: eventReplyFixed, By: "implement-changes", ID: "f1", Reason: "Fixed."}}
	if err != nil || hidden != 0 || fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("the replies are %+v, %d hidden, %v, want the reply to f1 alone", got, hidden, err)
	}
	if _, hidden, err := replyEvents([]byte(ledger), "implement-changes", found, map[string]int{"f1": 5, "f2": 5}); err != nil || hidden != 1 {
		t.Errorf("a since above each pass hides %d replies, %v, want 1: the one to f1", hidden, err)
	}
}

// TestAReviewerCloseOfAnAgentFileFindingIsNotPosted: a report that closes a finding of the
// check agent-files posts every other event of the report, and not that close, which Qory
// Apiary would refuse with the whole batch.
func TestAReviewerCloseOfAnAgentFileFindingIsNotPosted(t *testing.T) {
	found := listing(
		apiaryFinding("f1", "reviewer", "code-reviewer", "open"),
		apiaryFinding("f2", "reviewer", "code-reviewer", "open"),
		agentFinding("f3", agentFiles[0], "open", ledgerTarget),
	)
	report := reviewround.Report{Reviewer: "code-reviewer",
		Findings: []reviewround.Finding{
			{ID: "f1", Severity: "blocking", Quote: "q", Problem: "p", Fix: "f", Proof: "x", Point: "p"},
			{Severity: "blocking", Quote: "q", Problem: "p", Fix: "f", Proof: "x", Point: "new"},
		},
		Closes: []reviewround.Close{
			{ID: "f3", State: reviewround.Fixed, Reason: "The file is fine."},
			{ID: "f2", State: reviewround.Dismissed, Reason: "Not a problem."},
		},
	}
	events := ledgerWhere.reportEvents(&refs{}, roleReport{Role: "code-reviewer", Report: &report}, found)
	var kinds []string
	for _, e := range events {
		kinds = append(kinds, e.Kind+" "+e.ID)
		if e.ID == "f3" {
			t.Errorf("the report posts %+v on the agent-files finding", e)
		}
	}
	if want := []string{eventRepeat + " f1", eventRaise + " ", eventCloseDismiss + " f2"}; !slices.Equal(kinds, want) {
		t.Errorf("the events are %v, want %v", kinds, want)
	}
	validateEvents(t, nil, events)
}

// agentLedger is the findings of a work item behind the run's findings calls: a raise is
// stored as an open finding, so the next GET lists it.
type agentLedger struct {
	mu    sync.Mutex
	got   contracts.Findings
	posts []contracts.FindingsPost
}

func (l *agentLedger) Findings(context.Context) ([]byte, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return json.Marshal(l.got)
}

func (l *agentLedger) PostFindings(_ context.Context, body []byte) ([]byte, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	var post contracts.FindingsPost
	if err := json.Unmarshal(body, &post); err != nil {
		return nil, err
	}
	l.posts = append(l.posts, post)
	var answer contracts.FindingsPostAnswer
	for _, e := range post.Events {
		if e.Kind != eventRaise {
			continue
		}
		id := fmt.Sprintf("f%d", len(l.got.Findings)+1)
		l.got.Findings = append(l.got.Findings, contracts.Finding{ID: id, Target: *e.Target, Stage: e.Stage, Source: *e.Source,
			Severity: e.Severity, Place: *e.Place, Point: e.Point, Problem: e.Problem, Fix: e.Fix, Proof: e.Proof, State: stateOpen,
			Events: []contracts.FindingEvent{{Kind: storedRaised, Round: 1, Stage: e.Stage, Actor: contracts.FindingActor{Kind: "qory", Name: e.By}}}})
		answer.Created = append(answer.Created, contracts.FindingCreated{Ref: e.Ref, ID: id})
	}
	return json.Marshal(answer)
}

// raises are the raises of every post of l, in order.
func (l *agentLedger) raises() []contracts.FindingsPostEvent {
	l.mu.Lock()
	defer l.mu.Unlock()
	var out []contracts.FindingsPostEvent
	for _, p := range l.posts {
		for _, e := range p.Events {
			if e.Kind == eventRaise {
				out = append(out, e)
			}
		}
	}
	return out
}

// TestAReviewWithNoFindingsStopsOnAgentFiles: a review join whose run posts no findings
// stops before the session on a change to agent files, with the fix on line 1 and at most
// five paths on line 2, since no member could approve them; with no agent file it goes on.
func TestAReviewWithNoFindingsStopsOnAgentFiles(t *testing.T) {
	p := &reviewJoinPlan{}
	if err := p.postAgentFiles(t.Context(), nil); err != nil {
		t.Errorf("no agent file returned %v", err)
	}
	var files []agentFile
	for _, name := range []string{"a", "b", "c", "d", "e", "f", "g"} {
		files = append(files, agentFile{path: ".claude/" + name})
	}
	want := "Move the change to agent files out of the reviewed change in the Build session\n" +
		`  The review did not start: a member approves the change to ".claude/a", ".claude/b", ".claude/c", ".claude/d", ".claude/e" and 2 more` +
		" through a finding, and this run posts no findings. The run code is used: start the stage again from the work item in Qory Apiary."
	if err := p.postAgentFiles(t.Context(), files); err == nil || err.Error() != want {
		t.Errorf("the review returned %v\nwant %q", err, want)
	}
}
