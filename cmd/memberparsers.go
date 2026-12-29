package cmd

import (
	"context"
	"errors"
	"fmt"

	"github.com/qoryai/qory/internal/job"
	"github.com/qoryai/qory/internal/parserfetch"
	"github.com/qoryai/qory/internal/stack"
)

// The texts of the parsers. The first two are for the session's text, which the agent reads.
const (
	textNoNpm     = "Show the user: Install npm before the next workflow. Otherwise a small change may need the standard track."
	textNoParsers = "Show the user: Check the network and npm's settings before the next workflow: %s. Otherwise a small change may need the standard track."

	stepParsers = "getting the parsers"
)

// fetchParsers gets the parsers. A test replaces it.
var fetchParsers = parserfetch.Fetch

// addParsers sets the folders of the parsers in q, those of this computer in place of the agent
// image's. The harness reads them to prove a change of the fast track and to compare two versions
// of an acceptance check, both only for a session that writes to a checkout: any other gets none.
// A session goes on without them too, with the two empty and the line note for the member.
func (s *memberStart) addParsers(ctx context.Context, level string, q *qoryInputs) (note string, err error) {
	q.ParsersPath, q.CodeGrammars = "", ""
	if !s.changesCheckout() || level != stack.AccessWrite && level != stack.AccessWriteNoPush {
		return "", nil
	}
	job.Step(ctx, stepParsers)
	f, err := fetchParsers(ctx, s.log)
	switch {
	case ctx.Err() != nil:
		return "", ctx.Err()
	case errors.Is(err, parserfetch.ErrNoNpm):
		return textNoNpm, nil
	case err != nil:
		return fmt.Sprintf(textNoParsers, shortText(err.Error())), nil
	}
	q.ParsersPath, q.CodeGrammars = f.Packages, f.Grammars
	return "", nil
}
