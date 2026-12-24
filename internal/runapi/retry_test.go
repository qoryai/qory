package runapi_test

import (
	"bytes"
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/qoryai/qory/internal/runapi"
)

// answers returns a client whose server answers its nth request, from 0, with answer(n),
// and the count of the requests.
func answers(t *testing.T, answer func(n int, w http.ResponseWriter, r *http.Request)) (*runapi.Client, func() int) {
	t.Helper()

	var mu sync.Mutex

	requests := 0
	client := serve(t, func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		n := requests
		requests++
		mu.Unlock()
		answer(n, w, r)
	})

	return client, func() int {
		mu.Lock()
		defer mu.Unlock()

		return requests
	}
}

// refusing returns a client whose first refused dials fail as a refused connection, and
// whose later dials reach a server that answers body; and the count of the dials.
func refusing(t *testing.T, refused int, body string) (*runapi.Client, func() int) {
	t.Helper()

	server := httptest.NewServer(respond(http.StatusOK, body))
	t.Cleanup(server.Close)

	var mu sync.Mutex

	dials := 0
	transport := &http.Transport{DisableKeepAlives: true,
		DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
			mu.Lock()
			dials++
			n := dials
			mu.Unlock()

			if n <= refused {
				return nil, &net.OpError{Op: "dial", Net: network, Err: os.NewSyscallError("connect", syscall.ECONNREFUSED)}
			}

			return (&net.Dialer{}).DialContext(ctx, network, server.Listener.Addr().String())
		}}
	t.Cleanup(transport.CloseIdleConnections)

	client, err := runapi.New("http://run-api.qory.invalid/v1/runs/run-1", &http.Client{Transport: transport})
	if err != nil {
		t.Fatal(err)
	}

	return client, func() int {
		mu.Lock()
		defer mu.Unlock()

		return dials
	}
}

// retrying sets the wait and the bound of the retries for one test.
func retrying(t *testing.T, interval, bound time.Duration) {
	t.Helper()

	runapi.RetryInterval, runapi.RetryBound = interval, bound

	t.Cleanup(func() { runapi.RetryInterval, runapi.RetryBound = 0, 0 })
}

// readDeadline sets the deadline of a read for one test.
func readDeadline(t *testing.T, d time.Duration) {
	t.Helper()

	before := runapi.ReadDeadline
	runapi.ReadDeadline = d

	t.Cleanup(func() { runapi.ReadDeadline = before })
}

// answerOnce answers the first request with status and errorBody, and the rest with body.
func answerOnce(status int, errorBody, body string) func(int, http.ResponseWriter, *http.Request) {
	return func(n int, w http.ResponseWriter, r *http.Request) {
		if n == 0 {
			respond(status, errorBody)(w, r)

			return
		}

		respond(http.StatusOK, body)(w, r)
	}
}

const unavailableBody = `{"error":"unavailable","message":"Try again: Qory Apiary did not answer."}`

func TestAReadThatReachesTheGatewayWithinTheBoundSucceeds(t *testing.T) {
	retrying(t, 0, time.Minute)
	client, dials := refusing(t, 3, snapshotExample)

	if _, err := client.WorkItem(context.Background()); err != nil {
		t.Fatal(err)
	}

	if n := dials(); n != 4 {
		t.Errorf("dials = %d, want 4", n)
	}
}

// TestAReadWhoseConnectionIsResetIsSentAgain is a gateway that resets the first
// connection: without the bound the read fails with the reset, and within it the read is
// sent again and succeeds.
func TestAReadWhoseConnectionIsResetIsSentAgain(t *testing.T) {
	reset := func(n int, w http.ResponseWriter, r *http.Request) {
		if n > 0 {
			respond(http.StatusOK, snapshotExample)(w, r)

			return
		}

		conn, _, err := http.NewResponseController(w).Hijack()
		if err != nil {
			t.Error(err)

			return
		}

		_ = conn.(*net.TCPConn).SetLinger(0)
		_ = conn.Close()
	}

	client, _ := answers(t, reset)
	if _, err := client.WorkItem(context.Background()); !errors.Is(err, syscall.ECONNRESET) {
		t.Fatalf("with no bound: err = %v, want a reset", err)
	}

	retrying(t, 0, time.Minute)
	client, counts := answers(t, reset)

	if _, err := client.WorkItem(context.Background()); err != nil {
		t.Fatal(err)
	}

	if requests := counts(); requests != 2 {
		t.Errorf("requests = %d, want 2", requests)
	}
}

// TestADownloadThatReachesTheGatewayWithinTheBoundSucceeds is a file read whose first dial
// is refused: the file is written once, from the second dial.
func TestADownloadThatReachesTheGatewayWithinTheBoundSucceeds(t *testing.T) {
	retrying(t, 0, time.Minute)

	content := "the bytes"
	client, dials := refusing(t, 1, content)

	var out bytes.Buffer
	if err := client.Download(context.Background(), "av_1", file("a", []byte(content)), &out); err != nil {
		t.Fatal(err)
	}

	if out.String() != content {
		t.Errorf("wrote %q, want %q", out.String(), content)
	}

	if n := dials(); n != 2 {
		t.Errorf("dials = %d, want 2", n)
	}
}

// TestAReadWhoseWaitEndsAfterARefusalGivesTheRefusal is a context that ends during the
// wait after a refused connection: the read is not sent again, and the error is the
// refusal.
func TestAReadWhoseWaitEndsAfterARefusalGivesTheRefusal(t *testing.T) {
	retrying(t, time.Hour, 2*time.Hour)
	readDeadline(t, 3*time.Hour)
	client, dials := refusing(t, 1000, snapshotExample)

	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()

	_, err := client.WorkItem(ctx)

	want := "Check that the run's gateway is reachable at http://run-api.qory.invalid/v1/runs/run-1. GET /work-item failed: "
	if err == nil || !strings.HasPrefix(err.Error(), want) {
		t.Errorf("err = %v", err)
	}

	if n := dials(); n != 1 {
		t.Errorf("dials = %d, want 1", n)
	}
}

func TestAReadWhoseConnectionIsLostIsSentAgain(t *testing.T) {
	retrying(t, 0, time.Minute)
	client, counts := answers(t, func(n int, w http.ResponseWriter, r *http.Request) {
		if n == 0 {
			conn, _, err := http.NewResponseController(w).Hijack()
			if err != nil {
				t.Error(err)

				return
			}

			_ = conn.Close()

			return
		}

		respond(http.StatusOK, `{"version":1,"artifacts":[]}`)(w, r)
	})

	if _, err := client.Artifacts(context.Background()); err != nil {
		t.Fatal(err)
	}

	if requests := counts(); requests != 2 {
		t.Errorf("requests = %d, want 2", requests)
	}
}

// TestAReadThatCannotReachTheGatewayPastTheBoundFails is a gateway that refuses for longer
// than the bound: the read stops after the sends the bound allows, with today's error.
func TestAReadThatCannotReachTheGatewayPastTheBoundFails(t *testing.T) {
	retrying(t, 20*time.Millisecond, 70*time.Millisecond)
	client, dials := refusing(t, 1000, snapshotExample)

	_, err := client.WorkItem(context.Background())

	want := "Check that the run's gateway is reachable at http://run-api.qory.invalid/v1/runs/run-1. GET /work-item failed: "
	if err == nil || !strings.HasPrefix(err.Error(), want) {
		t.Errorf("err = %v", err)
	}

	if n := dials(); n < 2 || n > 4 {
		t.Errorf("dials = %d, want 2 to 4: the first send and one every 20ms within 70ms", n)
	}
}

func TestAReadThatGets503UnavailableThenSucceedsIsSentAgain(t *testing.T) {
	client, counts := answers(t, answerOnce(http.StatusServiceUnavailable, unavailableBody, snapshotExample))

	if _, err := client.WorkItem(context.Background()); err != nil {
		t.Fatal(err)
	}

	if requests := counts(); requests != 2 {
		t.Errorf("requests = %d, want 2", requests)
	}
}

func TestAReadThatGets503UnavailableTwiceGivesTheSecondError(t *testing.T) {
	client, counts := answers(t, func(_ int, w http.ResponseWriter, r *http.Request) {
		respond(http.StatusServiceUnavailable, unavailableBody)(w, r)
	})

	_, err := client.WorkItem(context.Background())

	if want := "Try again: Qory Apiary did not answer."; err == nil || err.Error() != want {
		t.Errorf("err = %v\nwant  %s", err, want)
	}

	if requests := counts(); requests != 2 {
		t.Errorf("requests = %d, want 2", requests)
	}
}

// TestAReadWhoseWaitEndsGivesTheFirstError is a context that ends during the wait: the
// read is not sent again, and the error is that of the first answer, with its body.
func TestAReadWhoseWaitEndsGivesTheFirstError(t *testing.T) {
	retrying(t, time.Hour, time.Hour)
	readDeadline(t, 3*time.Hour)
	client, counts := answers(t, answerOnce(http.StatusServiceUnavailable, unavailableBody, snapshotExample))

	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()

	_, err := client.WorkItem(ctx)

	if want := "Try again: Qory Apiary did not answer."; err == nil || err.Error() != want {
		t.Errorf("err = %v\nwant  %s", err, want)
	}

	if requests := counts(); requests != 1 {
		t.Errorf("requests = %d, want 1", requests)
	}
}

// TestAReadWithAnyOtherAnswerIsSentOnce is a 503 with another code or none, the gateway's
// 502 answer_unverified, a 504, and a 4xx: each read is sent once.
func TestAReadWithAnyOtherAnswerIsSentOnce(t *testing.T) {
	retrying(t, 0, time.Minute)

	for _, c := range []struct {
		status int
		body   string
	}{
		{http.StatusServiceUnavailable, `{"error":"push_check_unavailable"}`},
		{http.StatusServiceUnavailable, `Service Unavailable`},
		{http.StatusBadGateway, `{"error":"answer_unverified"}`},
		{http.StatusGatewayTimeout, `{"error":"unavailable"}`},
		{http.StatusNotFound, `{"error":"not_found"}`},
	} {
		client, counts := answers(t, answerOnce(c.status, c.body, snapshotExample))

		if _, err := client.WorkItem(context.Background()); err == nil {
			t.Errorf("%d %s: no error", c.status, c.body)
		}

		if requests := counts(); requests != 1 {
			t.Errorf("%d %s: requests = %d, want 1", c.status, c.body, requests)
		}
	}
}

const rateLimitedBody = `{"error":"rate_limited","message":"Try again: over the rate limit."}`

// rateLimited answers with a 429 whose Retry-After is header, none for "".
func rateLimited(w http.ResponseWriter, r *http.Request, header string) {
	if header != "" {
		w.Header().Set("Retry-After", header)
	}

	respond(http.StatusTooManyRequests, rateLimitedBody)(w, r)
}

// TestAReadThatGets429WaitsAndIsSentAgain is a 429 with a Retry-After of 2 seconds, and two
// with none: the read waits the 2 seconds, or 1 second for each of the two, and succeeds.
// The test's [runapi.RetryBound] of 0 does not limit it.
func TestAReadThatGets429WaitsAndIsSentAgain(t *testing.T) {
	for _, c := range []struct {
		name, header string
		limited      int
	}{
		{"with Retry-After", "2", 1},
		{"with no Retry-After", "", 2},
	} {
		t.Run(c.name, func(t *testing.T) {
			client, counts := answers(t, func(n int, w http.ResponseWriter, r *http.Request) {
				if n < c.limited {
					rateLimited(w, r, c.header)

					return
				}

				respond(http.StatusOK, snapshotExample)(w, r)
			})

			began := time.Now()
			if _, err := client.WorkItem(context.Background()); err != nil {
				t.Fatal(err)
			}

			if took := time.Since(began); took < 2*time.Second {
				t.Errorf("the read took %v, want at least 2s", took)
			}

			if requests := counts(); requests != c.limited+1 {
				t.Errorf("requests = %d, want %d", requests, c.limited+1)
			}
		})
	}
}

// TestAReadThatStaysRateLimitedGivesThe429 is a 429 that no wait inside the deadline ends:
// a Retry-After longer than the deadline fails the read at once, a 429 to every send fails
// it before the deadline, and a send that the gateway holds after a 429 ends at the
// deadline. Each error is the 429, with its body.
func TestAReadThatStaysRateLimitedGivesThe429(t *testing.T) {
	always := func(header string) func(int, http.ResponseWriter, *http.Request) {
		return func(_ int, w http.ResponseWriter, r *http.Request) { rateLimited(w, r, header) }
	}

	for _, c := range []struct {
		name     string
		deadline time.Duration
		answer   func(int, http.ResponseWriter, *http.Request)
		requests int
		within   time.Duration
	}{
		{"a wait past the deadline", time.Minute, always("61"), 1, 10 * time.Second},
		{"a 429 to every send", 1900 * time.Millisecond, always(""), 2, 1900 * time.Millisecond},
		{"a send held after a 429", 1900 * time.Millisecond, func(n int, w http.ResponseWriter, r *http.Request) {
			if n == 0 {
				rateLimited(w, r, "1")

				return
			}

			holding(n, w, r)
		}, 2, 10 * time.Second},
	} {
		t.Run(c.name, func(t *testing.T) {
			readDeadline(t, c.deadline)
			client, counts := answers(t, c.answer)

			began := time.Now()
			_, err := client.WorkItem(context.Background())

			if took := time.Since(began); took > c.within {
				t.Errorf("the read took %v, want at most %v", took, c.within)
			}

			if want := "Try again: over the rate limit."; err == nil || err.Error() != want {
				t.Errorf("err = %v\nwant  %s", err, want)
			}

			if requests := counts(); requests != c.requests {
				t.Errorf("requests = %d, want %d", requests, c.requests)
			}
		})
	}
}

func TestAPostIsNeverSentAgain(t *testing.T) {
	retrying(t, 0, time.Minute)
	client, counts := answers(t, answerOnce(http.StatusServiceUnavailable, `{"error":"unavailable"}`,
		`{"version":1,"artifact":{}}`))

	_, err := client.PushVerdict(context.Background(), runapi.VerdictPassed, nil, nil, nil)

	want := "Read the artifact index, and try again if the version is not there. " +
		"POST /verdict may have stored it (503 unavailable)."
	if err == nil || err.Error() != want {
		t.Errorf("err = %v\nwant  %s", err, want)
	}

	if requests := counts(); requests != 1 {
		t.Errorf("requests = %d, want 1", requests)
	}

	refused, dials := refusing(t, 1, `{"version":1,"artifact":{}}`)
	if _, err := refused.PushVerdict(context.Background(), runapi.VerdictPassed, nil, nil, nil); err == nil {
		t.Error("a refused POST returned no error")
	}

	if n := dials(); n != 1 {
		t.Errorf("dials of a refused POST = %d, want 1", n)
	}
}

// holding answers each request with nothing until the request ends.
func holding(_ int, _ http.ResponseWriter, r *http.Request) { <-r.Context().Done() }

// TestAReadThatTheGatewayHoldsEndsAtTheDeadline is a gateway that holds every send: the
// read ends at the deadline as a gateway that cannot be reached. After a 503
// `unavailable`, the read ends with the 503.
func TestAReadThatTheGatewayHoldsEndsAtTheDeadline(t *testing.T) {
	retrying(t, 0, time.Minute)
	readDeadline(t, 200*time.Millisecond)

	client, counts := answers(t, holding)
	began := time.Now()
	_, err := client.WorkItem(context.Background())

	if took := time.Since(began); took < 200*time.Millisecond || took > 5*time.Second {
		t.Errorf("the read took %v, want about 200ms", took)
	}

	if want := "Check that the run's gateway is reachable at "; err == nil || !strings.HasPrefix(err.Error(), want) ||
		!strings.HasSuffix(err.Error(), "GET /work-item failed: context deadline exceeded") {
		t.Errorf("err = %v", err)
	}

	if requests := counts(); requests != 1 {
		t.Errorf("requests = %d, want 1", requests)
	}

	client, counts = answers(t, func(n int, w http.ResponseWriter, r *http.Request) {
		if n == 0 {
			respond(http.StatusServiceUnavailable, unavailableBody)(w, r)

			return
		}

		holding(n, w, r)
	})

	_, err = client.WorkItem(context.Background())
	if want := "Try again: Qory Apiary did not answer."; err == nil || err.Error() != want {
		t.Errorf("after a 503: err = %v\nwant  %s", err, want)
	}

	if requests := counts(); requests != 2 {
		t.Errorf("after a 503: requests = %d, want 2", requests)
	}
}

// TestADownloadReadsTheFilePastTheDeadline is a file whose head arrives before the
// deadline and whose bytes end after it: the download succeeds.
func TestADownloadReadsTheFilePastTheDeadline(t *testing.T) {
	readDeadline(t, 100*time.Millisecond)

	content := []byte("the bytes")
	client, _ := answers(t, func(_ int, w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(content[:4])
		w.(http.Flusher).Flush()
		time.Sleep(300 * time.Millisecond)
		_, _ = w.Write(content[4:])
	})

	var out bytes.Buffer
	if err := client.Download(context.Background(), "av_1", file("a", content), &out); err != nil {
		t.Fatal(err)
	}

	if out.String() != string(content) {
		t.Errorf("wrote %q", out.String())
	}
}
