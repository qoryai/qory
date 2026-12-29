// Package member is the client of the calls that qory makes for a member who works on a
// work item in a program on this computer: take a work item, decide on it, hand it back, and
// the calls of the run that the member then has. The contracts are contracts/member/v1 and
// contracts/run/v1 of qoryai/integrations. Each call is signed with the member key of the
// log-in, see [signedcall], and each answer is checked: its signature, its size and, for a
// document that this package reads, its schema.
//
// A call whose answer got lost is sent again, with a new time and so a new signature, for
// [again.Limit]. The contracts allow it for every GET, for take, decide, hand back and the end,
// and for the next-session and the pushed-commits request. A call of a run that may be sent
// again is also sent again after a status of 500 or above. POST artifacts, verdict and
// findings are sent once: Qory Apiary can have stored the first, so the caller reads what is
// stored before it sends another.
package member

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"sync"
	"time"

	"github.com/qoryai/forager/server"
	"github.com/qoryai/integrations/contracts"
	"github.com/santhosh-tekuri/jsonschema/v6"

	"github.com/qoryai/qory/internal/again"
	"github.com/qoryai/qory/internal/provisioner"
	"github.com/qoryai/qory/internal/signedcall"
)

// contractVersion is the version of the documents of member/v1.
const contractVersion = 1

// The codes of a [Refusal] that the member contract shares with other contracts. Its other
// codes are the Member constants of [contracts].
const (
	CodeUnauthorized = "unauthorized"
	CodeForbidden    = "forbidden"
	CodeNotFound     = "not_found"
	CodeRateLimited  = "rate_limited"
	CodeUnavailable  = "unavailable"
)

// Refusal is a refusal of take, decide, hand back or the read of a file: its status and its document, whose Error is
// the contract's code.
type Refusal struct {
	Status int
	Body   contracts.MemberRefusal
	// RetryAfter is the Retry-After header, "" for none.
	RetryAfter string
	// ClockOff is set for a 401 when this computer's clock is why.
	ClockOff bool
}

func (e *Refusal) Error() string {
	return fmt.Sprintf("Qory Apiary refused the request: %s (%d)", e.Body.Error, e.Status)
}

// UnreadError is an answer that is signed and is not one of the contract.
type UnreadError struct {
	Status int
	Err    error
}

func (e *UnreadError) Error() string {
	return fmt.Sprintf("the answer (%d) is not one of the contract: %v", e.Status, e.Err)
}

// Unwrap returns the cause.
func (e *UnreadError) Unwrap() error { return e.Err }

// Client sends the calls of one member to one Qory Apiary.
type Client struct {
	caller *signedcall.Caller
	// Now is the clock, and Sleep waits between two sends, see [again.Loop]. A test
	// replaces them.
	Now   func() time.Time
	Sleep func(ctx context.Context, d time.Duration) error

	mu sync.Mutex
	// sent is the time of the last request by its method and path.
	sent map[string]int64
}

// New is a client that sends with caller, whose key is a member key.
func New(caller *signedcall.Caller) *Client {
	return &Client{caller: caller, Now: time.Now, Sleep: again.Sleep, sent: map[string]int64{}}
}

// stamp is the time that a request of method to path is sent at, in whole seconds: now, or
// one second after the last one's. Qory Apiary refuses a signature that it has seen, and
// two equal requests of one second have the same.
func (c *Client) stamp(method, path string) time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	key := method + " " + path
	at := max(c.Now().Unix(), c.sent[key]+1)
	c.sent[key] = at
	return time.Unix(at, 0).UTC()
}

// reply is an answer that was read: verified, or a 401, whose body stays unread because it
// is never signed.
type reply struct {
	status   int
	header   http.Header
	body     []byte
	clockOff bool
}

// send sends one request that has [server.HostCallTime] and reads its answer, at most limit
// bytes of a 200 and [server.MaxRefusal] of any other. An answer that is
// [signedcall.Answer.Away] is a [*signedcall.NoAnswer].
func (c *Client) send(ctx context.Context, method, target string, body []byte, at time.Time, limit int64) (*reply, error) {
	ctx, cancel := context.WithTimeout(ctx, server.HostCallTime)
	defer cancel()
	answer, err := c.caller.Send(ctx, method, target, body, at)
	if err != nil {
		return nil, err
	}
	defer answer.Close()
	return c.read(answer, limit)
}

// read is the answer of [Client.send], read.
func (c *Client) read(answer *signedcall.Answer, limit int64) (*reply, error) {
	r := &reply{status: answer.Status, header: answer.Header}
	if r.status == http.StatusUnauthorized {
		r.clockOff = answer.ClockOff(c.Now())
		return r, nil
	}
	if r.status != http.StatusOK {
		limit = server.MaxRefusal
	}
	var err error
	r.body, err = answer.Read(limit)
	if errors.Is(err, signedcall.ErrUnverified) {
		if away := answer.Away(); away != nil {
			return nil, away
		}
	}
	return r, err
}

// unavailable is an answer with a status of 500 or above that [Client.repeat] sends the call
// again for. repeat returns err when the time for another send is over.
type unavailable struct{ err error }

func (e *unavailable) Error() string { return e.err.Error() }

// repeat calls send until it returns no lost answer, for [again.Limit]: a
// [*signedcall.NoAnswer] or an [*unavailable], whose err repeat returns.
func (c *Client) repeat(ctx context.Context, send func() error) error {
	err := again.Loop{Limit: again.Limit, First: again.FirstWait, Max: again.MaxWait, Sleep: c.Sleep, Again: func(err error) bool {
		var none *signedcall.NoAnswer
		var away *unavailable
		return errors.As(err, &none) || errors.As(err, &away)
	}}.Do(ctx, send)
	var away *unavailable
	if errors.As(err, &away) {
		return away.err
	}
	return err
}

// Take sends t, whose Version and Time it sets, and returns the answer: the work item that
// the member then has, and its run when it can start. After a lost answer it sends t again.
// An error is a [*Refusal], a [*signedcall.NoAnswer], [signedcall.ErrUnverified] or an
// [*UnreadError].
func (c *Client) Take(ctx context.Context, t contracts.MemberTake) (*contracts.MemberTakeAnswer, error) {
	t.Version = contractVersion
	var got *contracts.MemberTakeAnswer
	err := c.post(ctx, "/v1/work-items/take", http.StatusOK, func(at string) any { t.Time = at; return t }, func(b []byte) (err error) {
		got, err = readTakeAnswer(b)
		return err
	})
	if err != nil {
		return nil, err
	}
	return got, nil
}

// HandBack gives the work item with the public id workItem back. After a lost answer it
// sends the request again. It succeeds also when nobody has the work item. An error is one
// of [Client.Take]'s.
func (c *Client) HandBack(ctx context.Context, workItem string) error {
	return c.post(ctx, "/v1/work-items/"+workItem+"/hand-back", http.StatusNoContent, func(at string) any {
		return contracts.MemberHandBack{Version: contractVersion, Time: at}
	}, func([]byte) error { return nil })
}

// Decide sends d, whose Version and Time it sets: what the member decided on the work item
// with the public id workItem. After a lost answer it sends d again. repeated is whether it
// did: a refusal can then be one of the repeat, where the first request worked. An error is one
// of [Client.Take]'s.
func (c *Client) Decide(ctx context.Context, workItem string, d contracts.MemberDecide) (repeated bool, err error) {
	d.Version = contractVersion
	sent := 0
	err = c.post(ctx, "/v1/work-items/"+workItem+"/decide", http.StatusNoContent, func(at string) any {
		sent++
		d.Time = at
		return d
	}, func([]byte) error { return nil })
	return sent > 1, err
}

// OutputFile writes the file of the version versionID of an output of the work item with the
// public id workItem to the new file path, as it streams. Only ctx limits its time, since a file
// can take minutes. After a lost answer it sends the request again. An error is one of
// [Client.Take]'s, or one of path, and leaves no file. One that was at path before stays as it is.
func (c *Client) OutputFile(ctx context.Context, workItem, versionID string, file contracts.MemberOutputFile, path string) error {
	target := "/v1/work-items/" + workItem + "/artifacts/" + url.PathEscape(versionID) + "/files/" + url.PathEscape(file.Filename)
	return c.repeat(ctx, func() error {
		answer, err := c.caller.Send(ctx, http.MethodGet, target, nil, c.stamp(http.MethodGet, target))
		if err != nil {
			return err
		}
		defer answer.Close()
		if answer.Status != http.StatusOK {
			r, err := c.read(answer, server.MaxRefusal)
			if err != nil {
				return err
			}
			return refusal(r)
		}
		return writeFile(path, answer.File(), file.Size)
	})
}

// writeFile writes body, a file of size bytes, to the new file path. An error leaves no file.
func writeFile(path string, body io.Reader, size int64) error {
	to, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	from := &readRecorder{r: body}
	n, err := io.Copy(to, io.LimitReader(from, size+1))
	switch {
	case errors.Is(from.err, signedcall.ErrUnverified):
		err = from.err
	case from.err != nil:
		err = &signedcall.NoAnswer{Err: from.err}
	case err == nil && n != size:
		err = &UnreadError{http.StatusOK, fmt.Errorf("the file has another size than the %d bytes of the decision", size)}
	}
	if err = errors.Join(err, to.Close()); err != nil {
		return errors.Join(err, os.Remove(path))
	}
	return nil
}

// readRecorder is r, and err is the error of its reads, nil at the end.
type readRecorder struct {
	r   io.Reader
	err error
}

func (r *readRecorder) Read(p []byte) (int, error) {
	n, err := r.r.Read(p)
	if err != nil && !errors.Is(err, io.EOF) {
		r.err = err
	}
	return n, err
}

// post sends the document that body returns for a time to path until an answer comes, and
// has read read the body of an answer with the status want.
func (c *Client) post(ctx context.Context, path string, want int, body func(at string) any, read func([]byte) error) error {
	return c.repeat(ctx, func() error {
		at := c.stamp(http.MethodPost, path)
		b, err := json.Marshal(body(at.Format(time.RFC3339)))
		if err != nil {
			return err
		}
		r, err := c.send(ctx, http.MethodPost, path, b, at, server.MaxRunAPIAnswer)
		if err != nil {
			return err
		}
		if r.status != want {
			return refusal(r)
		}
		if err := read(r.body); err != nil {
			return &UnreadError{r.status, err}
		}
		return nil
	})
}

// refusal is the error of r, an answer that is no success.
func refusal(r *reply) error {
	e := &Refusal{Status: r.status, RetryAfter: r.header.Get("Retry-After"), ClockOff: r.clockOff}
	if r.status == http.StatusUnauthorized {
		e.Body.Error = CodeUnauthorized
		return e
	}
	if err := readMember(refusalSchema, "refusal.schema.json", r.body, &e.Body); err != nil {
		return &UnreadError{r.status, err}
	}
	return e
}

// The schemas of member/v1 that qory reads an answer with, each compiled once.
var (
	takeAnswerSchema = schema("take-answer.schema.json")
	refusalSchema    = schema("refusal.schema.json")
)

func schema(name string) func() (*jsonschema.Schema, error) {
	return sync.OnceValues(func() (*jsonschema.Schema, error) { return contracts.CompileMember(name) })
}

// readMember reads body, a document of the schema name of member/v1, into out.
func readMember(compiled func() (*jsonschema.Schema, error), name string, body []byte, out any) error {
	s, err := compiled()
	if err != nil {
		return err
	}
	return provisioner.ReadChecked(s, name, body, out)
}

// readTakeAnswer reads body, the 200 answer to a take. The documents of its run and the
// newest next-session answer are read as qory run reads them.
func readTakeAnswer(body []byte) (*contracts.MemberTakeAnswer, error) {
	var a contracts.MemberTakeAnswer
	if err := readMember(takeAnswerSchema, "take-answer.schema.json", body, &a); err != nil {
		return nil, err
	}
	if a.Run == nil {
		return &a, nil
	}
	var raw struct {
		Run struct {
			Documents   json.RawMessage `json:"documents,case:strict"`
			NextSession json.RawMessage `json:"next_session,case:strict"`
		} `json:"run,case:strict"`
	}
	if err := json.NewDecoder(bytes.NewReader(body)).Decode(&raw); err != nil {
		return nil, err
	}
	doc, err := provisioner.ReadDocuments(raw.Run.Documents)
	if err != nil {
		return nil, fmt.Errorf("the documents of the run: %w", err)
	}
	a.Run.Documents = doc
	if raw.Run.NextSession != nil {
		next, err := provisioner.ReadNextSessionAnswer(raw.Run.NextSession)
		if err != nil {
			return nil, fmt.Errorf("the next-session answer of the run: %w", err)
		}
		a.Run.NextSession = &next
	}
	return &a, nil
}
