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
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/qoryai/forager/accesskey"
	"github.com/qoryai/forager/event"
	"github.com/qoryai/forager/server"
	"github.com/qoryai/integrations/contracts"

	"github.com/qoryai/qory/internal/runapi"
)

// Run is the calls of a run that the member has, for the same senders and readers as the
// calls of a run on a machine: its methods, but [Run.SetSession], [Run.EndAsAsked] and [Run.End],
// have the signatures of those of Forager's run. A refusal of a method that returns a body is an
// [*accesskey.Refusal] with From set to [accesskey.FromApiary], since no gateway is between
// qory and Qory Apiary.
type Run struct {
	c  *Client
	id string
	// session is the number of the session that the calls belong to, 0 before the first.
	session atomic.Int64
}

// Run is the run with the id id. Its calls have the session number 0 until [Run.SetSession].
func (c *Client) Run(id string) *Run { return &Run{c: c, id: id} }

// SetSession sets the number of the session that each later call belongs to.
func (r *Run) SetSession(n int) { r.session.Store(int64(n)) }

// path is the path of the run's call name, such as /findings.
func (r *Run) path(name string) string { return "/v1/runs/" + r.id + name }

// target is path with the query of a call of method sent at at. A POST has the time, since
// its body has none.
func (r *Run) target(method, path string, at time.Time) string {
	target := path + "?session=" + strconv.FormatInt(r.session.Load(), 10)
	if method == http.MethodPost {
		target += "&time=" + strconv.FormatInt(at.Unix(), 10)
	}
	return target
}

// Findings returns the body of the answer to GET findings.
func (r *Run) Findings(ctx context.Context) ([]byte, error) {
	return r.repeat(ctx, http.MethodGet, "/findings", nil, http.StatusOK, server.MaxFindingsAnswer)
}

// PostFindings sends body, a findings-post.schema.json document, once, and returns the body
// of the answer.
func (r *Run) PostFindings(ctx context.Context, body []byte) ([]byte, error) {
	return r.call(ctx, http.MethodPost, "/findings", body, http.StatusOK, server.MaxPostFindingsAnswer)
}

// NextSession sends body, a next-session-request.schema.json document, and returns the body
// of the answer. Qory Apiary answers a second request for the same session as the first.
func (r *Run) NextSession(ctx context.Context, body []byte) ([]byte, error) {
	return r.repeat(ctx, http.MethodPost, "/next-session", body, http.StatusOK, server.MaxNextSessionAnswer)
}

// PushedCommits sends body, the report of the commits that a push moved, and returns the
// body of the answer, empty for a 204. A second report of a commit adds nothing.
func (r *Run) PushedCommits(ctx context.Context, body []byte) ([]byte, error) {
	return r.repeat(ctx, http.MethodPost, "/pushed-commits", body, http.StatusNoContent, server.MaxPushedCommitsAnswer)
}

// codeNotWritable is the refusal of a report of pushed commits by a run that may not push.
const codeNotWritable = "not_writable"

// Live is nil while the run goes on, else why it does not: a [*accesskey.Refusal] with the code
// run_ended for one that ended, also when somebody freed its work item. It sends a report of no
// pushed commit. Qory Apiary refuses that one for its body, after it looked whether the run ended, so
// it changes nothing.
func (r *Run) Live(ctx context.Context) error {
	_, err := r.PushedCommits(ctx, []byte(`{"repositories":[]}`))
	var refusal *accesskey.Refusal
	if errors.As(err, &refusal) && (refusal.Code == runapi.CodeInvalidRequest || refusal.Code == codeNotWritable) {
		return nil
	}
	return err
}

// EndAsAsked ends the run after a next-session answer that said to, on a computer without the
// state of the run: Qory Apiary uses the state and the reason of that request.
func (r *Run) EndAsAsked(ctx context.Context) error {
	_, err := r.repeat(ctx, http.MethodPost, "/end", []byte("{}"), http.StatusNoContent, server.MaxRefusal)
	return err
}

// End ends the run as out has it. The same end again changes nothing. It sends no
// exit_code, since qory did not start the program, and refuses a reason that is Forager's.
func (r *Run) End(ctx context.Context, out contracts.RunOutcome) error {
	if out.Reason != "" && !event.StarterReason(out.Reason) {
		return fmt.Errorf("the reason %q is not one that qory sets", out.Reason)
	}
	out.ExitCode = nil
	body, err := json.Marshal(out)
	if err != nil {
		return err
	}
	_, err = r.repeat(ctx, http.MethodPost, "/end", body, http.StatusNoContent, server.MaxRefusal)
	return err
}

// repeat is [Run.call] that is sent again after a lost answer.
func (r *Run) repeat(ctx context.Context, method, name string, body []byte, want int, limit int64) (b []byte, err error) {
	err = r.c.repeat(ctx, func() error {
		b, err = r.call(ctx, method, name, body, want, limit)
		var ref *accesskey.Refusal
		if errors.As(err, &ref) && ref.Status >= http.StatusInternalServerError {
			return &unavailable{err}
		}
		return err
	})
	return b, err
}

// call sends one call of the run, and returns the body of an answer with the status want.
func (r *Run) call(ctx context.Context, method, name string, body []byte, want int, limit int64) ([]byte, error) {
	path := r.path(name)
	at := r.c.stamp(method, path)
	got, err := r.c.send(ctx, method, r.target(method, path, at), body, at, limit)
	if err != nil {
		return nil, err
	}
	if got.status == want {
		return got.body, nil
	}
	return nil, runRefusal(got)
}

// runRefusal is the error of r, an answer of a run's call that is no success.
func runRefusal(r *reply) error {
	if r.status == http.StatusUnauthorized {
		return &accesskey.Refusal{Status: r.status, Code: CodeUnauthorized, From: accesskey.FromApiary}
	}
	ref := accesskey.ReadRefusal(r.status, r.body)
	if ref == nil {
		return &UnreadError{r.status, errors.New("it has no refusal code")}
	}
	var doc struct {
		Message string `json:"message,case:strict"`
	}
	if json.Unmarshal(r.body, &doc) == nil {
		ref.Text = doc.Message
	}
	if seconds, err := strconv.Atoi(r.header.Get("Retry-After")); err == nil && seconds > 0 {
		ref.RetryAfter = time.Duration(seconds) * time.Second
	}
	return ref
}

// RunAPI returns the client and the base URL with which [runapi] reads the work item and
// its artifacts and pushes artifacts and the verdict. The client signs each request. A GET
// whose answer got lost is sent again, a POST never.
func (r *Run) RunAPI() (*http.Client, string, error) {
	return &http.Client{Transport: runAPI{r}}, r.c.caller.Server() + r.path(""), nil
}

// runAPI is the transport of [Run.RunAPI].
type runAPI struct{ r *Run }

// RoundTrip sends req, whose URL is one under the run's base URL, as a call of the run. An
// answer is returned verified, but for a 401, which is never signed: that one has the
// contract's body. The body of a file verifies at its end.
func (t runAPI) RoundTrip(req *http.Request) (*http.Response, error) {
	var body []byte
	if req.Body != nil {
		var err error
		body, err = io.ReadAll(req.Body)
		req.Body.Close()
		if err != nil {
			return nil, err
		}
	}
	if req.Method != http.MethodGet {
		return t.once(req, body)
	}
	var resp *http.Response
	err := t.r.c.repeat(req.Context(), func() (err error) {
		if resp, err = t.once(req, nil); err == nil && resp.StatusCode >= http.StatusInternalServerError {
			// When the time for another send is over, repeat returns nil, and resp is the
			// answer.
			return &unavailable{}
		}
		return err
	})
	if err != nil {
		return nil, err
	}
	return resp, nil
}

// once is one send of [runAPI.RoundTrip]. Its time is that of req's context, since a file
// can take minutes.
func (t runAPI) once(req *http.Request, body []byte) (*http.Response, error) {
	c, path := t.r.c, req.URL.EscapedPath()
	at := c.stamp(req.Method, path)
	answer, err := c.caller.Send(req.Context(), req.Method, t.r.target(req.Method, path, at), body, at)
	if err != nil {
		return nil, err
	}
	resp := &http.Response{
		Status: strconv.Itoa(answer.Status) + " " + http.StatusText(answer.Status), StatusCode: answer.Status,
		Proto: "HTTP/1.1", ProtoMajor: 1, ProtoMinor: 1, Header: answer.Header, ContentLength: -1, Request: req,
	}
	if answer.Status == http.StatusOK && isFile(req.URL) {
		resp.Body = answer.File()
		return resp, nil
	}
	defer answer.Close()
	got, err := c.read(answer, server.MaxRunAPIAnswer)
	if err != nil {
		return nil, err
	}
	if got.status == http.StatusUnauthorized {
		got.body = []byte(`{"error":"` + CodeUnauthorized + `"}`)
	}
	resp.Body = io.NopCloser(bytes.NewReader(got.body))
	return resp, nil
}

// isFile reports whether u is the address of a file of an artifact.
func isFile(u *url.URL) bool { return strings.Contains(u.Path, "/files/") }
