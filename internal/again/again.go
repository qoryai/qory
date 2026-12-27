// Package again tries a call of a run's start again while Qory Apiary or the run's
// gateway is away for a moment, as in an update or a restart.
package again

import (
	"context"
	"time"
)

// Limit is how long a fetch, a download, a read through the run's gateway or the report of
// a push is tried again after its first failure. Forager holds a session's connections as
// long for a gateway that restarts. A test of a remote that stays away shortens it.
var Limit = 2 * time.Minute

// Line says that a download is tried again, for [Limit].
const Line = "a download failed; trying again for up to 2 minutes"

// FirstWait and MaxWait are the waits of a call that [Limit] bounds: the first one, and
// the longest that doubling it reaches.
const (
	FirstWait = time.Second
	MaxWait   = 8 * time.Second
)

// Loop is how a call is tried again.
type Loop struct {
	// Limit bounds the waits and the tries after the first failure.
	Limit time.Duration
	// First is the first wait. Each one after it is twice as long, up to Max.
	First, Max time.Duration
	// Again reports whether a call that failed with err is tried again.
	Again func(err error) bool
	// After, when set, is the wait that the answer in err asks for. A longer one than the
	// loop's replaces it.
	After func(err error) time.Duration
	// Waiting, when set, is called once, before the first wait, with the call's error.
	Waiting func(err error)
	// Sleep waits for d or until ctx ends; nil is [Sleep].
	Sleep func(ctx context.Context, d time.Duration) error
}

// Do calls f until it returns nil, an error that Again is false for, or an error once
// Limit has passed, and returns f's last error. When ctx ends in a wait, the wait ends at
// once and Do returns the cause; it calls f no more once ctx ended.
func (l Loop) Do(ctx context.Context, f func() error) error {
	sleep := l.Sleep
	if sleep == nil {
		sleep = Sleep
	}
	err := f()
	next, spent := l.First, time.Duration(0)
	for first := true; err != nil && ctx.Err() == nil && l.Again(err) && spent < l.Limit; first = false {
		if first && l.Waiting != nil {
			l.Waiting(err)
		}
		wait := next
		next = min(2*next, l.Max)
		if l.After != nil {
			wait = max(wait, l.After(err))
		}
		wait = min(wait, l.Limit-spent)
		if sleep(ctx, wait) != nil || ctx.Err() != nil {
			return context.Cause(ctx)
		}
		start := time.Now()
		err = f()
		spent += wait + time.Since(start)
	}
	return err
}

// Sleep waits for d, or until ctx ends, whose error it then returns.
func Sleep(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
