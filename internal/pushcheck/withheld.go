package pushcheck

import (
	"slices"

	"github.com/qoryai/forager/session"
)

// Withheld is an artifact type that a session may not push, from a rule of the composed
// stack or the documents' deliver: Type, the type; Fix, the first line of the refusal, the
// fix, with no full stop; and Cause, the line under it.
type Withheld struct {
	Type, Fix, Cause string
}

// Failure is the refusal of a push of w's type: the fix and a full stop, and the cause on
// the next line. Pushing again does not help, so the refusal does not ask for it.
func (w Withheld) Failure() *Failure {
	return failureThen(w.Fix, ".", w.Cause)
}

// WithheldPush is the check of a POST to the run API against withheld, the types that the
// session may not push: a push of such a type, a withdrawal too, is the refusal of its
// [Withheld.Failure], the 422 of [Failure.Refusal]. With withheld empty, every POST
// passes. Otherwise a POST that [readRunAPIPost] cannot read in one way is the refusal of
// [unreadPush], so no push of a withheld type passes unread. A POST of another path, and
// a push of another type, pass. The check never changes the body.
func WithheldPush(withheld []Withheld, req session.RunAPIRequest) *session.RunAPIRefusal {
	if len(withheld) == 0 {
		return nil
	}
	post, err := readRunAPIPost(req)
	switch {
	case post.kind != postPush:
		return nil
	case err != nil:
		return unreadPush(err).Refusal()
	}
	return WithheldType(withheld, post.artifactType).Refusal()
}

// WithheldType is the failure of a push of artifactType when withheld has it, nil
// otherwise.
func WithheldType(withheld []Withheld, artifactType string) *Failure {
	if i := slices.IndexFunc(withheld, func(w Withheld) bool { return w.Type == artifactType }); i >= 0 {
		return withheld[i].Failure()
	}
	return nil
}
