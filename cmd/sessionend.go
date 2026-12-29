package cmd

import (
	"context"
	"errors"
	"io"

	"github.com/qoryai/forager/event"
	"github.com/qoryai/forager/session"
	"github.com/qoryai/integrations/contracts"

	"github.com/qoryai/qory/internal/provisioner"
	"github.com/qoryai/qory/internal/report"
)

// sessionEnd is a session that ended, for [finishSession].
type sessionEnd struct {
	// session is the session's number, as the next-session request has it, and outcome how it
	// ended.
	session int
	outcome session.Outcome
	// findings is the run's findings, nil for none. review is the plan of a review join, nil
	// for any other session, and report the report of the session's compose, which has the
	// modules of its reviewers.
	findings *findingsRun
	review   *reviewJoinPlan
	report   report.Report
	// posts is whether the replies of the session's build ledger are posted: the session wrote,
	// and its work and its outputs are stored.
	posts bool
	// before runs once the findings are posted, right before the request, nil for nothing: it
	// merges the base and stops what is left of the session. ended is the line of a run that is
	// over, "" for one that goes on.
	before func() (ended string, err error)
	// send sends the next-session request, nil for a session that the run goes on after
	// without one, and facts has the draft's facts for it, read after before.
	send  nextSender
	facts func() provisioner.DraftFacts
	// byMember is a session on a member's computer, whose next session has no time limit.
	byMember bool
	// w gets the lines about replies that qory did not post.
	w io.Writer
}

// sessionNext is what follows a session, as [finishSession] returns it: answer is Qory
// Apiary's answer, empty when it sent no request. ended is the line of a run that is over at
// Qory Apiary or at the gateway, and fault the [*harnessFault] of a review with a reviewer
// that left no valid report, which ends the run: with either, qory got no answer.
type sessionNext struct {
	answer contracts.NextSessionAnswer
	ended  string
	fault  error
}

// finishSession finishes a session that ended, once its outputs are stored, see
// [runOutputs.store]. It posts the findings and the verdict of a review, or the replies of a
// session that wrote, which Qory Apiary reads to choose the next session. Then it sends the
// next-session request, see [askNextSession]. An error is a line of the run, and no session
// follows it.
func finishSession(ctx context.Context, s sessionEnd) (sessionNext, error) {
	var err error
	switch {
	case s.review != nil && s.outcome.State == event.StateSucceeded:
		err = s.findings.finishReview(ctx, s.review, s.report)
		// A stop that landed by now ends the run as any stop between two sessions.
		if errors.As(err, new(*harnessFault)) && ctx.Err() == nil {
			return sessionNext{fault: err}, nil
		}
	case s.posts && s.findings.active() && s.outcome.State == event.StateSucceeded:
		err = s.findings.postReplies(ctx, s.w)
	}
	if err != nil {
		return sessionNext{}, &runLineError{err}
	}
	if s.before != nil {
		if ended, err := s.before(); err != nil || ended != "" {
			return sessionNext{ended: ended}, err
		}
	}
	if s.send == nil {
		return sessionNext{}, nil
	}
	ask := askNextSession
	if s.byMember {
		ask = askAnyNextSession
	}
	answer, ended, err := ask(ctx, s.send, s.session, s.outcome, s.facts())
	if err != nil {
		return sessionNext{}, &runLineError{err}
	}
	return sessionNext{answer: answer, ended: ended}, nil
}
