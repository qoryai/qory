package pushcheck

import "github.com/qoryai/forager/session"

// The refusal of a POST that a program behind the wall sends before qory hands the
// session's inputs to the checks: the fix, then the cause.
const (
	textBeforeInputsFix   = "Run this from the session, not from a setup command or a hook at its start"
	textBeforeInputsCause = "qory checks what a run stores once the session's inputs.json exists, and it does not yet."
)

// BeforeInputs is the refusal of a POST to the run API, whatever its path and body, that
// a program behind the wall sends before qory hands the session's inputs to the checks:
// the 422 of [Failure.Refusal]. A check that reads the inputs could not check it, so
// nothing of it is stored.
func BeforeInputs() *session.RunAPIRefusal {
	return failureThen(textBeforeInputsFix, ".", textBeforeInputsCause).Refusal()
}
