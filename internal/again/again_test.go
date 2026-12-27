package again_test

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/qoryai/qory/internal/again"
)

var errAway = errors.New("away")

// TestDoWaitsLongerEachTimeUntilTheLimit is a call that never succeeds: the waits double
// up to the longest and add up to the limit, one line says that it waits, and the error is
// the call's.
func TestDoWaitsLongerEachTimeUntilTheLimit(t *testing.T) {
	var waits []time.Duration
	lines, calls := 0, 0
	l := again.Loop{Limit: again.Limit, First: again.FirstWait, Max: again.MaxWait,
		Again:   func(error) bool { return true },
		Waiting: func(error) { lines++ },
		Sleep:   func(_ context.Context, d time.Duration) error { waits = append(waits, d); return nil }}
	err := l.Do(t.Context(), func() error { calls++; return errAway })
	if err != errAway || lines != 1 || calls != len(waits)+1 {
		t.Errorf("error %v, %d lines, %d calls after %d waits", err, lines, calls, len(waits))
	}
	if want := []time.Duration{time.Second, 2 * time.Second, 4 * time.Second, 8 * time.Second, 8 * time.Second}; !slices.Equal(waits[:5], want) {
		t.Errorf("the waits start %v, want %v", waits[:5], want)
	}
	var sum time.Duration
	for _, d := range waits {
		sum += d
	}
	if sum > again.Limit || sum < again.Limit-time.Second {
		t.Errorf("the waits add up to %s, want %s", sum, again.Limit)
	}
}

// TestDoStopsOnAnAnswer is a call whose error is not one to try again: one call, no wait
// and no line.
func TestDoStopsOnAnAnswer(t *testing.T) {
	calls := 0
	l := again.Loop{Limit: again.Limit, First: again.FirstWait, Max: again.MaxWait,
		Again:   func(error) bool { return false },
		Waiting: func(error) { t.Error("a line says that it waits") },
		Sleep:   func(context.Context, time.Duration) error { t.Error("it waits"); return nil }}
	if err := l.Do(t.Context(), func() error { calls++; return errAway }); err != errAway || calls != 1 {
		t.Errorf("%v after %d calls", err, calls)
	}
}

// TestDoEndsItsWaitWithTheContext is a context that ends in a wait: the wait ends at once,
// and the error is the context's cause.
func TestDoEndsItsWaitWithTheContext(t *testing.T) {
	stopped := errors.New("the run was stopped")
	ctx, stop := context.WithCancelCause(t.Context())
	calls := 0
	l := again.Loop{Limit: time.Hour, First: time.Hour, Max: time.Hour,
		Again:   func(error) bool { return true },
		Waiting: func(error) { time.AfterFunc(10*time.Millisecond, func() { stop(stopped) }) }}
	start := time.Now()
	if err := l.Do(ctx, func() error { calls++; return errAway }); err != stopped || calls != 1 {
		t.Errorf("%v after %d calls, want %v after 1", err, calls, stopped)
	}
	if took := time.Since(start); took > 10*time.Second {
		t.Errorf("the wait ended after %s", took)
	}
}
