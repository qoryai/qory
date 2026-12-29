package member_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/qoryai/forager/accesskey"
	"github.com/qoryai/integrations/contracts"

	"github.com/qoryai/qory/internal/member"
	"github.com/qoryai/qory/internal/member/membertest"
	"github.com/qoryai/qory/internal/runapi"
	"github.com/qoryai/qory/internal/signedcall"
)

const (
	runID   = "0191f2a4-3c5e-7b8d-9e0f-1a2b3c4d5e6f"
	runPath = "/v1/runs/" + runID
)

// runCall is one call of a run with its success.
type runCall struct {
	method, name string
	send         func(context.Context, *member.Run) ([]byte, error)
	body         string
	answer       membertest.Reply
	// again is set for a call that is sent again after a lost answer.
	again bool
}

func runCalls(t *testing.T) []runCall {
	posts := func(f func(*member.Run) func(context.Context, []byte) ([]byte, error), body string) func(context.Context, *member.Run) ([]byte, error) {
		return func(ctx context.Context, r *member.Run) ([]byte, error) { return f(r)(ctx, []byte(body)) }
	}
	next := membertest.RunFixture(t, 0, "next-session-request/succeeded.json").Body
	findings := membertest.RunFixture(t, 0, "findings-post/raise.json").Body
	pushed := `{"version":1,"commits":[]}`
	none := membertest.Reply{Status: http.StatusNoContent}
	return []runCall{
		{http.MethodGet, "/findings", func(ctx context.Context, r *member.Run) ([]byte, error) { return r.Findings(ctx) }, "",
			membertest.RunFixture(t, http.StatusOK, "findings/empty.json"), true},
		{http.MethodPost, "/findings", posts(func(r *member.Run) func(context.Context, []byte) ([]byte, error) { return r.PostFindings }, findings), findings,
			membertest.RunFixture(t, http.StatusOK, "findings-post-answer/created.json"), false},
		{http.MethodPost, "/next-session", posts(func(r *member.Run) func(context.Context, []byte) ([]byte, error) { return r.NextSession }, next), next,
			membertest.RunFixture(t, http.StatusOK, "next-session-answer/session-member-run.json"), true},
		{http.MethodPost, "/pushed-commits", posts(func(r *member.Run) func(context.Context, []byte) ([]byte, error) { return r.PushedCommits }, pushed), pushed, none, true},
		{http.MethodPost, "/end", func(ctx context.Context, r *member.Run) ([]byte, error) {
			return nil, r.End(ctx, contracts.RunOutcome{State: "succeeded"})
		}, `{"state":"succeeded"}`, none, true},
	}
}

func TestRunCalls(t *testing.T) {
	for _, call := range runCalls(t) {
		t.Run(call.method+call.name, func(t *testing.T) {
			s := membertest.New(t)
			s.Reply(call.method, runPath+call.name, call.answer)
			c, _ := client(t, s)
			r := c.Run(runID)
			for _, session := range []string{"0", "3"} {
				if session == "3" {
					r.SetSession(3)
				}
				got, err := call.send(t.Context(), r)
				if err != nil || string(got) != call.answer.Body {
					t.Fatalf("got %q, %v", got, err)
				}
				sent := s.Requests(call.method, runPath+call.name)
				last := sent[len(sent)-1]
				if last.Query.Get("session") != session || string(last.Body) != call.body {
					t.Errorf("sent session %q and body %s", last.Query.Get("session"), last.Body)
				}
			}
		})
	}
}

func TestRunCallsAfterALostAnswer(t *testing.T) {
	away := membertest.Reply{Status: http.StatusServiceUnavailable, Body: `{"error":"unavailable"}`}
	for _, call := range runCalls(t) {
		t.Run(call.method+call.name, func(t *testing.T) {
			s := membertest.New(t)
			s.Reply(call.method, runPath+call.name, append(slices.Clone(lost), away, call.answer)...)
			c, _ := client(t, s)
			_, err := call.send(t.Context(), c.Run(runID))
			sent := s.Requests(call.method, runPath+call.name)
			if call.again && (err != nil || len(sent) != 5) || !call.again && (err == nil || len(sent) != 1) {
				t.Fatalf("got %v after %d requests", err, len(sent))
			}
		})
	}
}

func TestRunCallsStayAway(t *testing.T) {
	s := membertest.New(t)
	s.Reply(http.MethodGet, runPath+"/findings", membertest.Reply{Status: http.StatusServiceUnavailable, Body: `{"error":"unavailable"}`})
	c, _ := client(t, s)
	_, err := c.Run(runID).Findings(t.Context())
	var refusal *accesskey.Refusal
	if !errors.As(err, &refusal) || refusal.Code != "unavailable" {
		t.Errorf("got %v", err)
	}
}

func TestRunRefusals(t *testing.T) {
	for _, reply := range []membertest.Reply{
		membertest.RunFixture(t, 409, "next-session-refusal/member-run-run-ended.json"),
		membertest.RunFixture(t, 404, "findings-refusal/member-run-not-found.json"),
		{Status: 401, Body: `{"error":"unauthorized"}`},
		{Status: 400, Body: `{"error":"invalid_request","names":["a"]}`},
		{Status: 429, Body: `{"error":"rate_limited"}`},
	} {
		for _, call := range runCalls(t) {
			t.Run(fmt.Sprint(reply.Status, call.method, call.name), func(t *testing.T) {
				s := membertest.New(t)
				s.Reply(call.method, runPath+call.name, reply)
				c, _ := client(t, s)
				_, err := call.send(t.Context(), c.Run(runID))
				var refusal *accesskey.Refusal
				if !errors.As(err, &refusal) || refusal.Status != reply.Status || refusal.From != accesskey.FromApiary || !strings.Contains(reply.Body, `"`+refusal.Code+`"`) {
					t.Errorf("got %#v", err)
				}
			})
		}
	}
}

// TestLive asks whether the run goes on: Qory Apiary refuses the report without a commit in a run that
// does, and names the end of one that does not.
func TestLive(t *testing.T) {
	refused := func(status int, code string) membertest.Reply {
		return membertest.Reply{Status: status, Body: `{"error":"` + code + `"}`}
	}
	for _, tt := range []struct {
		reply membertest.Reply
		code  string
	}{
		{refused(400, "invalid_request"), ""},
		{refused(409, "not_writable"), ""},
		{refused(409, "run_ended"), "run_ended"},
		{refused(404, "not_found"), "not_found"},
	} {
		s := membertest.New(t)
		s.Reply(http.MethodPost, runPath+"/pushed-commits", append(slices.Clone(lost), tt.reply)...)
		c, _ := client(t, s)
		err := c.Run(runID).Live(t.Context())
		var refusal *accesskey.Refusal
		if errors.As(err, &refusal); tt.code == "" && err != nil || tt.code != "" && (refusal == nil || refusal.Code != tt.code) {
			t.Errorf("got %v after %s", err, tt.reply.Body)
		}
	}
	s := membertest.New(t)
	s.Reply(http.MethodPost, runPath+"/pushed-commits", membertest.Reply{Lost: true})
	c, _ := client(t, s)
	var none *signedcall.NoAnswer
	if err := c.Run(runID).Live(t.Context()); !errors.As(err, &none) {
		t.Errorf("got %v without an answer", err)
	}
}

func TestEndKeepsToTheContract(t *testing.T) {
	s := membertest.New(t)
	s.Reply(http.MethodPost, runPath+"/end", membertest.Reply{Status: http.StatusNoContent})
	c, _ := client(t, s)
	r, code := c.Run(runID), 1
	if err := r.End(t.Context(), contracts.RunOutcome{State: "failed", Reason: "outputs_invalid", ExitCode: &code}); err != nil {
		t.Fatal(err)
	}
	if err := r.End(t.Context(), contracts.RunOutcome{State: "failed", Reason: reservedReason}); err == nil {
		t.Error("a reason of Forager's was sent")
	}
	sent := s.Requests(http.MethodPost, runPath+"/end")
	if len(sent) != 1 || strings.Contains(string(sent[0].Body), "exit_code") {
		t.Errorf("sent %+v", sent)
	}
}

// reservedReason is a reason that only Forager sets.
const reservedReason = "gateway_lost"

func TestRunAPI(t *testing.T) {
	content := []byte("one page\n")
	sum := sha256.Sum256(content)
	index := fmt.Sprintf(`{"version":1,"artifacts":[{"version_id":"av_1","type":"proposal","version":1,"files":[{"filename":"a b.md","content_type":"text/markdown","size":%d,"sha256":"%s"}]}]}`, len(content), hex.EncodeToString(sum[:]))
	s := membertest.New(t)
	c, _ := client(t, s)
	r := c.Run(runID)
	r.SetSession(2)
	hc, base, err := r.RunAPI()
	if err != nil {
		t.Fatal(err)
	}
	api, err := runapi.New(base, hc)
	if err != nil {
		t.Fatal(err)
	}
	s.Reply(http.MethodGet, runPath+"/artifacts", append(slices.Clone(lost), membertest.Reply{Status: http.StatusOK, Body: index})...)
	if _, err := api.Artifacts(t.Context()); err != nil {
		t.Fatal(err)
	}
	const file = runPath + "/artifacts/av_1/files/a%20b.md"
	s.Reply(http.MethodGet, file, membertest.Reply{Status: http.StatusOK, Body: string(content)})
	var got bytes.Buffer
	want := runapi.File{Filename: "a b.md", Size: int64(len(content)), SHA256: hex.EncodeToString(sum[:])}
	if err := api.Download(t.Context(), "av_1", want, &got); err != nil || got.String() != string(content) {
		t.Errorf("got %q, %v", got.String(), err)
	}
	s.Reply(http.MethodGet, file, membertest.Reply{Status: http.StatusOK, Body: string(content), Unsigned: true})
	if err := api.Download(t.Context(), "av_1", want, &got); err == nil {
		t.Error("an unsigned file was taken")
	}
	if n := len(s.Requests(http.MethodGet, runPath+"/artifacts")); n != 4 {
		t.Errorf("%d reads of the artifacts, want 4", n)
	}
	if q := s.Requests(http.MethodGet, file)[0].Query; q.Get("session") != "2" {
		t.Errorf("the file was read with %v", q)
	}

	s.Reply(http.MethodPost, runPath+"/verdict", membertest.Reply{Lost: true}, membertest.Reply{Status: 409, Body: `{"error":"run_ended","message":"The run ended."}`}, membertest.Reply{Status: 401, Body: `{"error":"unauthorized"}`})
	push := func() error {
		_, err := api.PushVerdict(t.Context(), "passed", nil, nil, nil)
		return err
	}
	if err := push(); err == nil || len(s.Requests(http.MethodPost, runPath+"/verdict")) != 1 {
		t.Errorf("a verdict whose answer is lost: %v, sent %d times", err, len(s.Requests(http.MethodPost, runPath+"/verdict")))
	}
	for _, code := range []string{runapi.CodeRunEnded, runapi.CodeUnauthorized} {
		var refusal *runapi.Error
		if err := push(); !errors.As(err, &refusal) || refusal.Code != code {
			t.Errorf("got %v, want %s", err, code)
		}
	}
}
