package member_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/qoryai/forager/accesskey"
	"github.com/qoryai/integrations/contracts"

	"github.com/qoryai/qory/internal/again"
	"github.com/qoryai/qory/internal/apiarydir"
	"github.com/qoryai/qory/internal/member"
	"github.com/qoryai/qory/internal/member/membertest"
	"github.com/qoryai/qory/internal/signedcall"
)

const (
	takePath     = "/v1/work-items/take"
	workItem     = "wi_8Kx2mQ4vT9"
	handBackPath = "/v1/work-items/" + workItem + "/hand-back"
	decidePath   = "/v1/work-items/" + workItem + "/decide"
)

// client is a client of s that never waits; waited is the time that it would have.
func client(t *testing.T, s *membertest.Server) (c *member.Client, waited *time.Duration) {
	t.Helper()
	pin, err := accesskey.ParsePin(s.Pin())
	if err != nil {
		t.Fatal(err)
	}
	instance, err := accesskey.NewInstanceID()
	if err != nil {
		t.Fatal(err)
	}
	c = member.New(&signedcall.Caller{
		Key:      &apiarydir.Key{Kind: apiarydir.KindMember, Server: s.URL, AccessKeyID: membertest.KeyID, Pin: pin, Secret: s.Client},
		Instance: instance, InstanceName: "laptop", UserAgent: "qory/test",
	})
	waited = new(time.Duration)
	c.Sleep = func(_ context.Context, d time.Duration) error { *waited += d; return nil }
	return c, waited
}

func takeOf(number int64) contracts.MemberTake {
	return contracts.MemberTake{WorkItemNumber: number, Runtime: "claude"}
}

// The answers of a call that is lost: no answer, and a proxy that has no Qory Apiary behind
// it.
var lost = []membertest.Reply{{Lost: true}, {Status: http.StatusBadGateway, Unsigned: true}, {Status: http.StatusServiceUnavailable, Unsigned: true}}

func TestTake(t *testing.T) {
	for _, tt := range []struct {
		fixture, waitsFor string
		run               bool
		session           int
		next              string
	}{
		{fixture: "run", run: true, session: 1},
		{fixture: "run-opened-again", run: true, session: 2, next: "session"},
		{fixture: "run-to-end", run: true, session: 3, next: "end"},
		{fixture: "waits-for-run", waitsFor: contracts.MemberWaitsForRun},
		{fixture: "nothing-due"},
		{fixture: "decision-answers"},
		{fixture: "decision-approval"},
		{fixture: "decision-stopped"},
		{fixture: "decision-kind-not-listed"},
		{fixture: "no-stage"},
	} {
		t.Run(tt.fixture, func(t *testing.T) {
			s := membertest.New(t)
			s.Reply(http.MethodPost, takePath, membertest.Fixture(t, http.StatusOK, "take-answer/"+tt.fixture+".json"))
			c, _ := client(t, s)
			got, err := c.Take(t.Context(), takeOf(341))
			if err != nil {
				t.Fatal(err)
			}
			if got.WorkItem.ID != workItem || got.WaitsFor != tt.waitsFor || (got.Run != nil) != tt.run {
				t.Fatalf("got %+v", got)
			}
			if !tt.run {
				return
			}
			next := ""
			if got.Run.NextSession != nil {
				next = got.Run.NextSession.Next
			}
			if got.Run.Session != tt.session || next != tt.next || got.Run.Documents.Workflow == "" {
				t.Errorf("got session %d, next %q and workflow %q", got.Run.Session, next, got.Run.Documents.Workflow)
			}
		})
	}
}

// refusals are the refusals of take and hand back: each code with its status and body.
func refusals(t *testing.T) map[string]membertest.Reply {
	coded := func(status int, code string) membertest.Reply {
		return membertest.Reply{Status: status, Body: `{"error":"` + code + `"}`}
	}
	all := map[string]membertest.Reply{
		"not_found":                    coded(404, "not_found"),
		"forbidden":                    coded(403, "forbidden"),
		"unavailable":                  coded(503, "unavailable"),
		"invalid_request":              coded(400, "invalid_request"),
		"unsupported_contract_version": coded(400, "unsupported_contract_version"),
	}
	for name, status := range map[string]int{
		"several-workspaces": 409, "several-tickets": 409, "cannot-take-in": 409, "work-item-closed": 409, "enforced-workspace": 409,
		"enforced-target": 409, "work-item-taken": 409, "run-active": 409, "rate-limited": 429, "unauthorized": 401,
	} {
		all[name] = membertest.Fixture(t, status, "refusal/"+name+".json")
	}
	return all
}

func TestRefusals(t *testing.T) {
	for name, reply := range refusals(t) {
		t.Run(name, func(t *testing.T) {
			reply.Header = http.Header{"Retry-After": {"12"}}
			s := membertest.New(t)
			s.Reply(http.MethodPost, takePath, reply)
			s.Reply(http.MethodPost, handBackPath, reply)
			c, _ := client(t, s)
			_, takeErr := c.Take(t.Context(), takeOf(341))
			for call, err := range map[string]error{"take": takeErr, "hand back": c.HandBack(t.Context(), workItem)} {
				var refusal *member.Refusal
				if !errors.As(err, &refusal) || refusal.Status != reply.Status || refusal.RetryAfter != "12" || refusal.Body.Error == "" || !strings.Contains(reply.Body, `"`+refusal.Body.Error+`"`) {
					t.Errorf("%s: got %v", call, err)
				}
			}
			if n := len(s.Requests(http.MethodPost, takePath)); n != 1 {
				t.Errorf("the take was sent %d times, want once", n)
			}
		})
	}
}

func TestRefusalMembers(t *testing.T) {
	s := membertest.New(t)
	c, _ := client(t, s)
	for name, want := range map[string]contracts.MemberRefusal{
		"several-workspaces": {Error: "several_workspaces", Workspaces: []string{"example-org/example", "example-org/shop"}},
		"several-tickets":    {Error: "several_tickets", Tickets: []string{"https://tracker.example.com/items/1231", "https://tracker.example.com/other/1231"}},
		"cannot-take-in":     {Error: "cannot_take_in", Reason: "ticket_closed"},
		"enforced-target":    {Error: "enforced", Scope: "target", Target: "Shop"},
		"work-item-taken":    {Error: "work_item_taken", Member: "dana", Since: "2026-12-01T10:00:00Z"},
		"run-active":         {Error: "run_active", RunID: "0191f2a4-3c5e-7b8d-9e0f-1a2b3c4d5e6f", Workspace: "example-org/example"},
	} {
		s.Reply(http.MethodPost, takePath, membertest.Fixture(t, http.StatusConflict, "refusal/"+name+".json"))
		_, err := c.Take(t.Context(), takeOf(341))
		var refusal *member.Refusal
		if !errors.As(err, &refusal) || !reflect.DeepEqual(refusal.Body, want) {
			t.Errorf("%s: got %+v", name, err)
		}
	}
}

// decision is a decision on the fixture name of decide, without its version and time.
func decision(t *testing.T, name string) contracts.MemberDecide {
	t.Helper()
	var d contracts.MemberDecide
	if err := json.Unmarshal([]byte(membertest.Fixture(t, 0, "decide/"+name+".json").Body), &d); err != nil {
		t.Fatal(err)
	}
	d.Version, d.Time = 0, ""
	return d
}

func TestDecide(t *testing.T) {
	for _, name := range []string{"act", "answers", "comment"} {
		s := membertest.New(t)
		s.Reply(http.MethodPost, decidePath, membertest.Reply{Status: http.StatusNoContent})
		c, _ := client(t, s)
		want := decision(t, name)
		if repeated, err := c.Decide(t.Context(), workItem, want); err != nil || repeated {
			t.Errorf("%s: %v, repeated is %v", name, err, repeated)
		}
		var got contracts.MemberDecide
		if err := json.Unmarshal(s.Requests(http.MethodPost, decidePath)[0].Body, &got); err != nil {
			t.Fatal(err)
		}
		got.Version, got.Time = 0, ""
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s: sent %+v, want %+v", name, got, want)
		}
	}
}

// TestARepeatedDecide has a decide whose answer is lost and that worked: the repeat has a later
// time and is refused.
func TestARepeatedDecide(t *testing.T) {
	s := membertest.New(t)
	s.Reply(http.MethodPost, decidePath, membertest.Reply{Lost: true}, membertest.Fixture(t, http.StatusConflict, "refusal/changed.json"))
	c, _ := client(t, s)
	repeated, err := c.Decide(t.Context(), workItem, decision(t, "act"))
	var refusal *member.Refusal
	if !repeated || !errors.As(err, &refusal) || refusal.Body.Error != contracts.MemberChanged {
		t.Errorf("got %v, repeated is %v", err, repeated)
	}
	if got := s.Requests(http.MethodPost, decidePath); len(got) != 2 || got[1].Time <= got[0].Time {
		t.Errorf("got the requests %+v", got)
	}
	// Qory Apiary did not do the act: nothing sends it again but the member.
	s.Reply(http.MethodPost, decidePath, membertest.Reply{Status: http.StatusServiceUnavailable, Body: `{"error":"unavailable"}`})
	if repeated, err := c.Decide(t.Context(), workItem, decision(t, "act")); repeated || !errors.As(err, &refusal) || refusal.Body.Error != member.CodeUnavailable {
		t.Errorf("got %v, repeated is %v", err, repeated)
	}
}

func TestOutputFile(t *testing.T) {
	const path = "/v1/work-items/" + workItem + "/artifacts/av_7k2m9q4v1x8z3c5d/files/a%20b%3F.md"
	s := membertest.New(t)
	c, _ := client(t, s)
	to := filepath.Join(t.TempDir(), "file")
	read := func(size int64) (string, error) {
		err := c.OutputFile(t.Context(), workItem, "av_7k2m9q4v1x8z3c5d", contracts.MemberOutputFile{Filename: "a b?.md", Size: size}, to)
		b, readErr := os.ReadFile(to)
		if (err == nil) != (readErr == nil) {
			t.Errorf("the read gave %v, and the file %v", err, readErr)
		}
		if err == nil && os.Remove(to) != nil {
			t.Error("the file stays")
		}
		return string(b), err
	}
	s.Reply(http.MethodGet, path, append(slices.Clone(lost), membertest.Reply{Status: http.StatusOK, Body: "one page"})...)
	if got, err := read(8); err != nil || got != "one page" {
		t.Errorf("got %q, %v", got, err)
	}
	for _, size := range []int64{7, 9} {
		if got, err := read(size); err == nil {
			t.Errorf("a file of another size than %d was taken: %q", size, got)
		}
	}
	s.Reply(http.MethodGet, path, membertest.Reply{Status: http.StatusOK, Body: "one page", Unsigned: true})
	if _, err := read(8); !errors.Is(err, signedcall.ErrUnverified) {
		t.Errorf("an unsigned file: %v", err)
	}
	s.Reply(http.MethodGet, path, membertest.Reply{Status: http.StatusNotFound, Body: `{"error":"not_found"}`})
	var refusal *member.Refusal
	if _, err := read(8); !errors.As(err, &refusal) || refusal.Body.Error != member.CodeNotFound {
		t.Errorf("a file that is not there: %v", err)
	}

	s.Reply(http.MethodGet, path, membertest.Reply{Status: http.StatusOK, Body: "one page"})
	if err := os.WriteFile(to, []byte("another file"), 0o600); err != nil {
		t.Fatal(err)
	}
	err := c.OutputFile(t.Context(), workItem, "av_7k2m9q4v1x8z3c5d", contracts.MemberOutputFile{Filename: "a b?.md", Size: 8}, to)
	if b, _ := os.ReadFile(to); !errors.Is(err, os.ErrExist) || string(b) != "another file" {
		t.Errorf("a file that was there is %q now: %v", b, err)
	}
}

// TestALostAnswer has each lost answer before the right one: the request goes again with a
// later time, since the server refuses one that it saw.
func TestALostAnswer(t *testing.T) {
	s := membertest.New(t)
	s.Reply(http.MethodPost, takePath, append(slices.Clone(lost), membertest.Fixture(t, http.StatusOK, "take-answer/run.json"))...)
	s.Reply(http.MethodPost, handBackPath, append(slices.Clone(lost), membertest.Reply{Status: http.StatusNoContent})...)
	c, waited := client(t, s)
	if _, err := c.Take(t.Context(), takeOf(341)); err != nil {
		t.Fatal(err)
	}
	if err := c.HandBack(t.Context(), workItem); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{takePath, handBackPath} {
		got := s.Requests(http.MethodPost, p)
		if len(got) != 4 {
			t.Fatalf("%s got %d requests, want 4", p, len(got))
		}
		for i := range got[1:] {
			if got[i+1].Time <= got[i].Time {
				t.Errorf("%s was sent at %d and again at %d", p, got[i].Time, got[i+1].Time)
			}
		}
	}
	if want := 2 * (1 + 2 + 4) * time.Second; *waited != want {
		t.Errorf("waited %v, want %v", *waited, want)
	}
}

func TestALostAnswerForTooLong(t *testing.T) {
	s := membertest.New(t)
	s.Reply(http.MethodPost, takePath, membertest.Reply{Lost: true})
	c, waited := client(t, s)
	_, err := c.Take(t.Context(), takeOf(341))
	var none *signedcall.NoAnswer
	if !errors.As(err, &none) || *waited > again.Limit || *waited < again.Limit-again.MaxWait {
		t.Errorf("got %v after %v", err, *waited)
	}
}

func TestAnswersOutsideTheContract(t *testing.T) {
	run := membertest.Fixture(t, http.StatusOK, "take-answer/run.json").Body
	for name, tt := range map[string]struct {
		reply membertest.Reply
		want  string
	}{
		"unsigned":           {membertest.Reply{Status: 200, Body: run, Unsigned: true}, "not signed"},
		"unsigned refusal":   {membertest.Reply{Status: 404, Body: `{"error":"not_found"}`, Unsigned: true}, "not signed"},
		"too large":          {membertest.Reply{Status: 409, Body: `{"error":"x"}` + strings.Repeat(" ", 64<<10)}, "not signed"},
		"breaks the schema":  {membertest.Fixture(t, 200, "invalid/take-answer-run-with-waits-for.json"), "take-answer.schema.json"},
		"documents":          {membertest.Fixture(t, 200, "invalid/take-answer-documents-with-model.json"), "take-answer.schema.json"},
		"refusal":            {membertest.Fixture(t, 409, "invalid/refusal-several-workspaces-one.json"), "refusal.schema.json"},
		"another status":     {membertest.Reply{Status: 201, Body: run}, "refusal.schema.json"},
		"two of one member":  {membertest.Reply{Status: 409, Body: `{"error":"a","error":"b"}`}, "one JSON document"},
		"redirect elsewhere": {membertest.Reply{Status: 302, Header: http.Header{"Location": {"https://other.example"}}, Unsigned: true}, "not signed"},
	} {
		t.Run(name, func(t *testing.T) {
			s := membertest.New(t)
			s.Reply(http.MethodPost, takePath, tt.reply)
			c, waited := client(t, s)
			_, err := c.Take(t.Context(), takeOf(341))
			if err == nil || !strings.Contains(err.Error(), tt.want) || *waited != 0 {
				t.Errorf("got %v after %v, want %q", err, *waited, tt.want)
			}
		})
	}
}

func TestAnAnswerOfAnotherServerKey(t *testing.T) {
	s, other := membertest.New(t), membertest.New(t)
	s.Reply(http.MethodPost, takePath, membertest.Fixture(t, http.StatusOK, "take-answer/run.json"))
	c, _ := client(t, s)
	s.Signer = other.Signer
	if _, err := c.Take(t.Context(), takeOf(341)); !errors.Is(err, signedcall.ErrUnverified) {
		t.Errorf("got %v", err)
	}
}

func TestAWrongClock(t *testing.T) {
	s := membertest.New(t)
	c, _ := client(t, s)
	c.Now = func() time.Time { return time.Now().Add(time.Hour) }
	_, err := c.Take(t.Context(), takeOf(341))
	var refusal *member.Refusal
	if !errors.As(err, &refusal) || refusal.Body.Error != member.CodeUnauthorized || !refusal.ClockOff {
		t.Errorf("got %+v", err)
	}
}

// TestTheFormsOfATake sends each form of a take: the server checks the body against the
// schema.
func TestTheFormsOfATake(t *testing.T) {
	s := membertest.New(t)
	s.Reply(http.MethodPost, takePath, membertest.Fixture(t, http.StatusOK, "take-answer/run.json"))
	c, _ := client(t, s)
	for _, take := range []contracts.MemberTake{
		takeOf(341),
		{Ticket: "PROJ-12", Runtime: "codex", Workspace: "example-org/example"},
		{Ticket: "https://tracker.example.com/items/1231", Runtime: "codex", Address: &contracts.TargetAddress{System: "forge.example.com", Path: "example-org/shop"}},
		{WorkItemNumber: 341, Runtime: "claude", CancelRun: "0191f2a4-3c5e-7b8d-9e0f-1a2b3c4d5e6f"},
	} {
		if _, err := c.Take(t.Context(), take); err != nil {
			t.Error(err)
		}
	}
	if n := len(s.Requests(http.MethodPost, takePath)); n != 4 {
		t.Errorf("%d takes arrived, want 4", n)
	}
}
