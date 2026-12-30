package cmd

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/qoryai/forager/accesskey"
	"github.com/qoryai/forager/session"
	"github.com/qoryai/integrations/contracts"

	"github.com/qoryai/qory/internal/provisioner"
)

// The lines of the next-session request, which qory sends after each session of a run whose
// documents set shared_run, see [askNextSession]. Each starts with its fix, except
// [textNextNoAnswer] and [textNextRefused], which have the cause alone; qory run prints it
// after "qory run: ". Each has the request as [requestName] writes it.
const (
	textNextNoAnswer = "%s had no successful response within %s.\n  %s"
	textNextRefused  = "%s failed.\n  %s"
	textNextUnread   = "Update qory.\n  The answer to %s does not pass qory's checks.\n  %s."
	textNextNoBody   = "Update qory: qory could not write %s.\n  %s"
)

// The request in the lines of the next-session request: after a session, with its number, and
// before the first session, session 0.
const (
	textRequestAfter  = "the next-session request after session %d"
	textRequestBefore = "the request before the first session"
)

// requestName is the request after session, in the words of [textRequestAfter] or
// [textRequestBefore], with a capital first letter when first.
func requestName(session int, first bool) string {
	name := textRequestBefore
	if session > 0 {
		name = fmt.Sprintf(textRequestAfter, session)
	}
	if first {
		return strings.ToUpper(name[:1]) + name[1:]
	}
	return name
}

// The retries of the next-session request: after a failure that leaves open whether Qory
// Apiary has the request, qory waits the refusal's Retry-After, or without one nextFirstWait,
// doubled after each such wait up to nextMaxWait, and sends the request again, for
// nextSessionLimit in all. Qory Apiary returns the same body for a repeat for the same
// session. A test sets a shorter limit.
const (
	nextFirstWait = time.Second
	nextMaxWait   = time.Minute
)

var nextSessionLimit = 10 * time.Minute

// nextSender sends the body of one next-session request over the link of the run's gateway
// and returns the answer's body: [session.Run.NextSession].
type nextSender func(ctx context.Context, body []byte) ([]byte, error)

// askNextSession sends the next-session request after the session that Forager numbered
// session, which ended as out has it, with the facts d about the draft, and reads the
// answer. Session 0 is the request before the first session, with out empty. It returns:
//
//   - the answer, a next session or the end of the run, with ended "" and a nil error;
//   - ended, the line of [runEndedLine], when the run is over at Qory Apiary or at the
//     gateway: one send, no retry, and the run closes as it was;
//   - an error, when the run cannot go on: a refusal of Qory Apiary's, an answer outside its
//     schema, or no answer after nextSessionLimit. The run then closes failed, with the end
//     code next_session_failed after a refusal or no answer, see [nextSessionFailed].
//
// A request with no response, a refusal of the gateway's, and a refusal of Qory Apiary's
// with a status of 500 or above or the code rate_limited are sent again, see [retryNext].
//
// The run is one on a machine: the schema cannot check that Qory Apiary sends such a run the
// time limit of each session, so an answer without it is one outside its schema here.
func askNextSession(ctx context.Context, send nextSender, session int, out session.Outcome, d provisioner.DraftFacts) (contracts.NextSessionAnswer, string, error) {
	a, ended, err := askAnyNextSession(ctx, send, session, out, d)
	if err == nil && a.Next == contracts.NextSessionKindSession && a.TimeLimitMinutes == 0 {
		return contracts.NextSessionAnswer{}, "", nextUnread(session, errors.New("it breaks next-session-answer.schema.json"))
	}
	return a, ended, err
}

// askAnyNextSession is [askNextSession] for a run on a machine or on a member's computer,
// whose sessions have no time limit.
func askAnyNextSession(ctx context.Context, send nextSender, session int, out session.Outcome, d provisioner.DraftFacts) (contracts.NextSessionAnswer, string, error) {
	body, err := provisioner.NextSessionBody(session, out.State, out.Reason, d)
	if err != nil {
		return contracts.NextSessionAnswer{}, "", fmt.Errorf(textNextNoBody, requestName(session, false), shownError(err))
	}
	ctx, cancel := context.WithTimeout(ctx, nextSessionLimit)
	defer cancel()
	wait := nextFirstWait
	var answer []byte
	for {
		answer, err = send(ctx, body)
		if err == nil {
			break
		}
		if line, over := runEndedLine(err); over {
			return contracts.NextSessionAnswer{}, line, nil
		}
		if !retryNext(err) {
			return contracts.NextSessionAnswer{}, "", nextRefused(session, err)
		}
		d := wait
		var refusal *accesskey.Refusal
		if errors.As(err, &refusal) && refusal.RetryAfter > 0 {
			d = refusal.RetryAfter
		} else {
			wait = min(2*wait, nextMaxWait)
		}
		if ctx.Err() != nil || submissionWait(ctx, d) != nil {
			return contracts.NextSessionAnswer{}, "", &nextSessionFailed{fmt.Errorf(textNextNoAnswer, requestName(session, true), limitText(nextSessionLimit), nextDetail(err))}
		}
	}
	a, err := provisioner.ReadNextSessionAnswer(answer)
	if err != nil {
		return contracts.NextSessionAnswer{}, "", nextUnread(session, err)
	}
	return a, "", nil
}

// nextUnread is the error of an answer to the request after session that err shows unread.
func nextUnread(session int, err error) error {
	return fmt.Errorf(textNextUnread, requestName(session, false), unreadAnswer(err))
}

// unreadAnswer is the line of an answer that err, an error of
// [provisioner.ReadNextSessionAnswer], shows unread.
func unreadAnswer(err error) string {
	if strings.HasPrefix(err.Error(), "it breaks ") {
		return "The answer does not match " + strings.TrimPrefix(err.Error(), "it breaks ")
	}
	return "The answer does not pass them: " + err.Error()
}

// nextRetried are the codes of Qory Apiary's refusals of the next-session request that
// qory sends again at any status: rate_limited, a 429, and unavailable, a 503 for a step Qory
// Apiary did not store. A refusal below 500 with any other code ends the run, see
// [nextRefused]. The codes are those of run/v1 next-session-refusal.schema.json, which a
// test reads.
var nextRetried = []string{"rate_limited", "unavailable"}

// retryNext reports whether the next-session request is sent again after err, the one place
// that reads a refusal's code: a refusal of Qory Apiary's with a status of 500 or above,
// whatever its code, or with a code of [nextRetried]; and, as a transport error, every
// refusal of the gateway's and a request with no response. A status with no coded refusal,
// a [*server.StatusError], is sent again as [retryPushed] has it: a status of 500 or above,
// such as the gateway's 503 while it reopens the run, and 429. Any other such status ends
// the run. An error that wraps [session.ErrRunClosed] is not sent again: the run sent
// nothing and is closed, which [runEndedLine] reads first.
func retryNext(err error) bool {
	var refusal *accesskey.Refusal
	if errors.As(err, &refusal) && refusal.Status != 0 {
		if refusal.From == accesskey.FromApiary {
			return refusal.Status >= http.StatusInternalServerError || slices.Contains(nextRetried, refusal.Code)
		}
		return true
	}
	return retryPushed(err)
}

// nextRefused is the error of a response that ends the run and is not sent again, see
// [retryNext]: the cause alone, then the status and the text of Qory Apiary or the gateway.
func nextRefused(session int, err error) error {
	return &nextSessionFailed{fmt.Errorf(textNextRefused, requestName(session, true), nextDetail(err))}
}

// nextSessionFailed is the error of a next-session request that was refused or had no
// answer: its line, and the end code next_session_failed. An answer that qory cannot read,
// and a request that qory could not write, have no end code: the request was sent and
// answered, or not sent.
type nextSessionFailed struct{ err error }

func (e *nextSessionFailed) Error() string { return e.err.Error() }

func (e *nextSessionFailed) Unwrap() error { return e.err }

// EndCode is next_session_failed.
func (e *nextSessionFailed) EndCode() contracts.EndCode {
	return contracts.EndCodeNextSessionFailed
}

// nextDetail is the status and the text of err as a line of the next-session request shows
// them: who returned it, or the cause of a request with no response.
func nextDetail(err error) string {
	status, text, from, responded := linkResponse(err)
	switch {
	case responded && from == accesskey.FromApiary:
		return fmt.Sprintf(textRecordApiary, status, shownError(errors.New(cmp.Or(text, http.StatusText(status)))))
	case responded:
		return fmt.Sprintf(textRecordGateway, status, shownError(errors.New(cmp.Or(text, http.StatusText(status)))))
	case errors.Is(err, context.Canceled):
		return fmt.Sprintf(textRecordNoReply, context.Canceled)
	case errors.Is(err, context.DeadlineExceeded):
		return fmt.Sprintf(textRecordNoReply, context.DeadlineExceeded)
	}
	return fmt.Sprintf(textRecordNoReply, shownError(err))
}
