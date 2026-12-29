package render

import (
	"context"
	"slices"
	"time"

	"github.com/qoryai/qory/internal/sessionguard"
)

// Guard is how a runtime limits the calls of a session: with settings that it reads as
// JSON, which Review or CheckWriter writes, or, with Home, through its walled home, whose
// hook asks qory for each call. One of the three is set.
type Guard struct {
	Review      CommandGuard
	CheckWriter CheckWriterGuard
	Home        HomeGuard
}

// HomeGuard is a [WalledPreparer] that limits a session through its walled home: a session
// whose [WalledRun.Guard] is set starts on a home with a hook that asks [HomeGuard.Call] for
// each call. It fails closed: the hook refuses a call that it cannot read or decide, and
// the session does not start on a program that did not keep the limits in a test run, see
// [HomeGuard.Prove]. A runtime adds its guard by implementing these methods in its
// package, with no change to shared code.
type HomeGuard interface {
	WalledPreparer
	// SkillsInWall is the folder in the wall of the harness's skills.
	SkillsInWall() string
	// GuardArgs are args, a session's arguments, with those that a limited session needs.
	GuardArgs(args []string) []string
	// GuardVariables are the fixed variables of a limited session, each NAME=value.
	GuardVariables() []string
	// Call returns the refusal of call, the hook's input as the runtime writes it, nil when
	// rules let it run.
	Call(rules sessionguard.Rules, call []byte) error
	// Deadline is how long qory may take for a call, before the runtime ends the hook. qory
	// refuses the call after it.
	Deadline() time.Duration
	// Prove runs program, the runtime's program in the session's container with the session's
	// arguments args, and returns an error, with the fix first, unless it asked qory about
	// each kind of call that the limits are about and refused what qory refused. It knows no
	// list of versions.
	Prove(ctx context.Context, program string, args []string) error
}

// Args are args, a session's arguments, with those that g adds.
func (g Guard) Args(args []string) []string {
	switch {
	case g.Home != nil:
		return g.Home.GuardArgs(args)
	case g.Review != nil:
		return append(slices.Clone(args), g.Review.ReviewArgs()...)
	}
	return args
}

// ReviewGuard returns the [Guard] of a review session on rt, or false when rt has none: rt
// is neither a [HomeGuard] nor a [CommandGuard] that is a [SettingsInliner] too, with whose
// flag a run passes the settings of [CommandGuard.ReviewSettings].
func ReviewGuard(rt Runtime) (Guard, bool) {
	if guard, ok := rt.(CommandGuard); ok && inlines(rt) {
		return Guard{Review: guard}, true
	}
	return homeGuard(rt)
}

// CheckWriterGuardOf returns the [Guard] of the session that writes the locked checks on
// rt, or false when rt has none, as [ReviewGuard] does.
func CheckWriterGuardOf(rt Runtime) (Guard, bool) {
	if guard, ok := rt.(CheckWriterGuard); ok && inlines(rt) {
		return Guard{CheckWriter: guard}, true
	}
	return homeGuard(rt)
}

func inlines(rt Runtime) bool {
	_, ok := rt.(SettingsInliner)
	return ok
}

func homeGuard(rt Runtime) (Guard, bool) {
	guard, ok := rt.(HomeGuard)
	return Guard{Home: guard}, ok
}

// Guarded are the registered runtimes that guard, [ReviewGuard] or [CheckWriterGuardOf],
// has a guard for, by name.
func Guarded(guard func(Runtime) (Guard, bool)) []Runtime {
	var out []Runtime
	for _, name := range Names() {
		if _, ok := guard(runtimes[name]); ok {
			out = append(out, runtimes[name])
		}
	}
	return out
}
