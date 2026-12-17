package pushcheck

import "github.com/qoryai/forager/session"

// textHookSessionPost is the refusal of a POST from a hook session, which only agents read.
const textHookSessionPost = "Write your findings to the report file: a hook session records no verdict and pushes no artifact"

// HookSessionPost is the refusal of a POST to the run API, whatever its path and body,
// that a hook session sends: the 422 of [Failure.Refusal]. A hook session writes its
// findings to a report file, so it records no verdict, pushes no artifact and withdraws
// none.
func HookSessionPost() *session.RunAPIRefusal {
	return failureThen(textHookSessionPost, ".", "").Refusal()
}
