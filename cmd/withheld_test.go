package cmd_test

import (
	"context"
	"net/http"
	"slices"
	"testing"

	"github.com/qoryai/forager/event"
	"github.com/qoryai/forager/session"
)

// deliveredLine is the refusal of a push of pull-request, which the run delivers, from a
// session below write.
const deliveredLine = "Leave pull-request to a session that may change the target.\n" +
	"  This session may not change the target, and the run delivers pull-request to it."

// TestASessionBelowWritePushesNoDeliveredType is a run whose documents have access write and
// deliver pull-request. A session below write is refused a push of pull-request and a
// withdrawal of it, and may push build-plan, a type that the run does not deliver: a reading
// session by the harness, one by session_access, a review join, session 1 as a reading session,
// a session 1 at read whose workflow has a review_group, which makes the run a read run, and a
// session at write-no-push, by the harness and by session_access. A session at write gets no
// such refusal, and its outbox is stored, also after the session that only reads.
func TestASessionBelowWritePushesNoDeliveredType(t *testing.T) {
	for name, c := range map[string]struct {
		answers []string
		writes  []int
		refused int
		stored  int
		// first is session 1's workflow, "" for hello, limit its session_access, and access the
		// access of hello in the harness, "" for write.
		first, limit, access string
	}{
		"by the harness":                  {answers: []string{answerFor(2, "plain-read"), answerFor(3, "hello")}, writes: []int{1, 3}, refused: 2, stored: 2},
		"by session_access":               {answers: []string{atMost(t, "read", answerFor(2, "hello")), answerFor(3, "hello")}, writes: []int{1, 3}, refused: 2, stored: 2},
		"a review join":                   {answers: []string{answerFor(2, "review-changes"), answerFor(3, "hello")}, writes: []int{1, 3}, refused: 2, stored: 2},
		"session 1":                       {answers: []string{answerFor(2, "hello")}, writes: []int{2}, refused: 1, stored: 1, first: "plain-read"},
		"a read run":                      {writes: []int{}, refused: 1, first: "review-changes"},
		"write-no-push by the harness":    {writes: []int{}, refused: 1, first: "hello", access: "write-no-push"},
		"write-no-push by session_access": {writes: []int{}, refused: 1, first: "hello", limit: "write-no-push"},
	} {
		t.Run(name, func(t *testing.T) {
			var check runAPICheck
			post := func(typ, rest string) *session.RunAPIRefusal {
				refusal, err := check(context.Background(), session.RunAPIRequest{Path: "/artifacts", Body: []byte(`{"type":"` + typ + `","name":"main",` + rest + `}`)})
				if err != nil {
					t.Errorf("the push of %s: %v", typ, err)
				}
				return refusal
			}
			const files, withdraw = `"files":[{"filename":"a.json","content_base64":"e30="}]`, `"withdraw":true`
			var refused []int
			r, joins, p := reviewRunWith(t, reviewCfg{
				writes: c.writes,
				files:  map[string]string{"modules/hello/process.yaml": pullRequestProcess},
				onSetCheck: func(set func(context.Context, session.RunAPIRequest) (*session.RunAPIRefusal, error)) error {
					check = set
					return nil
				},
				setup: func(p *pushRepo) {
					change := p.change
					p.change = func(d map[string]any) {
						change(d)
						d["deliver"] = []any{map[string]any{"type": "pull-request", "send": "after_gate"}}
						if c.first != "" {
							d["workflow"] = c.first
						}
						if c.access != "" {
							d["harness"].(map[string]any)["harness"].(map[string]any)["workflows"].(map[string]any)["hello"] = map[string]any{"access": c.access}
						}
						if c.limit != "" {
							d["session_access"], d["must_understand"] = c.limit, []string{"/session_access"}
						}
					}
					if c.first != "" {
						p.sessionZero = func(context.Context, []byte) ([]byte, error) {
							if c.limit != "" {
								return []byte(atMost(t, c.limit, firstAnswer(c.first))), nil
							}
							return []byte(firstAnswer(c.first)), nil
						}
					}
				},
				next: func(_ *pushRepo, n int) {
					for _, body := range []string{files, withdraw} {
						if got := post("pull-request", body); got != nil && got.Message == deliveredLine {
							refused = append(refused, n)
							if got.Status != http.StatusUnprocessableEntity || got.Code != "push_check_failed" {
								t.Errorf("the refusal is %d %s", got.Status, got.Code)
							}
						}
					}
					if got := post("build-plan", files); got != nil {
						t.Errorf("session %d's push of build-plan got %+v", n, got)
					}
				},
			}, c.answers...)
			r.wantsClose(t, event.StateSucceeded, 0)
			if len(joins) != len(c.answers)+1 {
				t.Fatalf("%d joins, want %d\n%s", len(joins), len(c.answers)+1, r.out)
			}
			if want := []int{c.refused, c.refused}; !slices.Equal(refused, want) {
				t.Errorf("the pushes of pull-request refused are of the sessions %v, want %v", refused, want)
			}
			if got := stateOf(t, p); got.stored != c.stored {
				t.Errorf("%d versions are stored, want the outputs of the sessions that write, %d", got.stored, c.stored)
			}
		})
	}
}
