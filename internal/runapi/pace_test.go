package runapi_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/qoryai/qory/internal/runapi"
)

// transport is an [http.RoundTripper] with no network, so that a test runs on the clock of
// [synctest]. It sends no request whose context ended, as [http.Transport].
type transport func(*http.Request) (*http.Response, error)

func (f transport) RoundTrip(r *http.Request) (*http.Response, error) {
	if err := r.Context().Err(); err != nil {
		return nil, err
	}

	return f(r)
}

// timed returns a client with the pace of a command, which gets the example index after
// took, and the times of its requests since now.
func timed(t *testing.T, took time.Duration) (*runapi.Client, *[]time.Duration) {
	t.Helper()

	runapi.PaceInterval = 100 * time.Millisecond

	t.Cleanup(func() { runapi.PaceInterval = 0 })

	start := time.Now()
	sent := new([]time.Duration)

	client, err := runapi.New("http://run-api.qory.invalid/v1/runs/run-1",
		&http.Client{Transport: transport(func(*http.Request) (*http.Response, error) {
			*sent = append(*sent, time.Since(start))
			time.Sleep(took)

			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(indexExample))}, nil
		})})
	if err != nil {
		t.Fatal(err)
	}

	return client, sent
}

// TestAClientSendsFiveRequestsAtOnceAndThenTenASecond is a client with 7 requests, and one
// more after a second with none: the first 5 and the last wait not at all.
func TestAClientSendsFiveRequestsAtOnceAndThenTenASecond(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		client, sent := timed(t, 0)

		for n := range 8 {
			if n == 7 {
				time.Sleep(time.Second)
			}

			if _, err := client.Artifacts(t.Context()); err != nil {
				t.Fatal(err)
			}
		}

		want := []time.Duration{0, 0, 0, 0, 0, 100 * time.Millisecond, 200 * time.Millisecond, 1200 * time.Millisecond}
		if !slices.Equal(*sent, want) {
			t.Errorf("sent at %v, want %v", *sent, want)
		}
	})
}

// TestAClientWhoseAnswersAreSlowWaitsNotAtAll is a client whose answers take 100 ms each.
func TestAClientWhoseAnswersAreSlowWaitsNotAtAll(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		client, sent := timed(t, 100*time.Millisecond)

		for range 20 {
			if _, err := client.Artifacts(t.Context()); err != nil {
				t.Fatal(err)
			}
		}

		if last := (*sent)[19]; last != 1900*time.Millisecond {
			t.Errorf("the last request was sent after %s, want 1.9s", last)
		}
	})
}

// TestTheWaitOfAClientEndsWithTheCommand is a command that stops while its 6th request
// waits: the request is not sent, and its error says that it stopped.
func TestTheWaitOfAClientEndsWithTheCommand(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		client, sent := timed(t, 0)
		start := time.Now()

		ctx, cancel := context.WithTimeout(t.Context(), 30*time.Millisecond)
		defer cancel()

		var err error
		for range 6 {
			_, err = client.Artifacts(ctx)
		}

		var call *runapi.CallError
		if !errors.As(err, &call) || !errors.Is(err, context.DeadlineExceeded) || !strings.HasPrefix(err.Error(), "Run the command again. ") {
			t.Errorf("error = %v", err)
		}

		if took := time.Since(start); took != 30*time.Millisecond || len(*sent) != 5 {
			t.Errorf("the command stopped after %s with %d requests, want 30ms and 5", took, len(*sent))
		}
	})
}

// TestTheWaitOfAClientIsNoPartOfTheReadDeadline is a read whose wait is longer than
// [runapi.ReadDeadline].
func TestTheWaitOfAClientIsNoPartOfTheReadDeadline(t *testing.T) {
	readDeadline(t, 50*time.Millisecond)

	synctest.Test(t, func(t *testing.T) {
		client, _ := timed(t, 0)

		for range 6 {
			if _, err := client.Artifacts(t.Context()); err != nil {
				t.Fatal(err)
			}
		}
	})
}
