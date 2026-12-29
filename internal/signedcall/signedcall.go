// Package signedcall sends a request that is signed with a key of [apiarydir] to its Qory
// Apiary server, and checks the signature of the answer.
package signedcall

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"hash"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/qoryai/forager/accesskey"
	"github.com/qoryai/forager/server"

	"github.com/qoryai/qory/internal/apiarydir"
)

// contractVersion is X-Qory-Contract-Version of each request. Qory Apiary refuses the
// request with a 400 unsupported_contract_version for any other value.
const contractVersion = "1"

// ErrUnverified is the error of an answer that is not signed with the server key pinned
// for the key, for this request, or that is over the limit of its size. A 401 is never
// signed.
var ErrUnverified = errors.New("the answer is not signed with the pinned server key")

// NoAnswer is the error of a request that got no answer, or not all of it.
type NoAnswer struct{ Err error }

func (e *NoAnswer) Error() string { return e.Err.Error() }

// Unwrap returns the cause, without the method and the URL that http.Client adds.
func (e *NoAnswer) Unwrap() error { return e.Err }

// noAnswer is the [NoAnswer] for err.
func noAnswer(err error) error {
	var ue *url.Error
	if errors.As(err, &ue) && ue.Err != nil {
		err = ue.Err
	}
	return &NoAnswer{err}
}

// Caller sends requests signed with Key.
type Caller struct {
	Key *apiarydir.Key
	// Instance and InstanceName are this computer's instance id for the server and its
	// name.
	Instance, InstanceName string
	UserAgent              string
	// Timeout is the most time from the start of a request to the last byte of its answer;
	// 0 leaves it to the request's context.
	Timeout time.Duration
}

// Server is the server's URL, without a slash at its end.
func (c *Caller) Server() string { return strings.TrimSuffix(c.Key.Server, "/") }

// Send sends method, GET or POST, to target, a path and query of the server's API as
// typed, as Forager's server client signs a request: for a GET the timestamp at, and for a
// POST the body, a JSON document, in place of a body. It follows no redirect and keeps no
// cookie, since Go copies a request's headers to wherever a redirect points, and it sends
// each request once. The caller closes the answer. A request with no answer is a [*NoAnswer]. No
// error contains the secret, the signature, the body or a header of the request.
func (c *Caller) Send(ctx context.Context, method, target string, body []byte, at time.Time) (*Answer, error) {
	hc := &http.Client{
		Timeout:       c.Timeout,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	// Go sends a GET again by itself when its connection breaks, with the same signature,
	// which Qory Apiary refuses. It does not when the GET has a reader for a body; an empty
	// one is sent as no body.
	var reader io.Reader = io.NopCloser(strings.NewReader(""))
	if method == http.MethodPost {
		reader = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.Server()+target, reader)
	if err != nil {
		return nil, accesskey.ShownError(err)
	}
	signed := accesskey.Request{
		AccessKeyID: c.Key.AccessKeyID,
		InstanceID:  c.Instance,
		Method:      method,
		Target:      req.URL.RequestURI(),
	}
	if method == http.MethodPost {
		signed.Body = body
		req.Header.Set("Content-Type", "application/json")
	} else {
		signed.Timestamp = accesskey.Timestamp(at)
		req.Header.Set(server.HeaderTimestamp, signed.Timestamp)
	}
	sig, err := c.Key.Secret.SignRequest(signed)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", c.UserAgent)
	req.Header.Set(server.HeaderAccessKeyID, c.Key.AccessKeyID)
	req.Header.Set(server.HeaderInstanceID, c.Instance)
	req.Header.Set(server.HeaderInstanceName, c.InstanceName)
	req.Header.Set(server.HeaderContractVersion, contractVersion)
	req.Header.Set(server.HeaderSignature, sig)
	resp, err := hc.Do(req)
	if err != nil {
		return nil, noAnswer(err)
	}
	return &Answer{Status: resp.StatusCode, Header: resp.Header, body: resp.Body, pin: c.Key.Pin, sig: sig}, nil
}

// Answer is the answer to a request. Status and Header are not verified before [Answer.Read]
// or the end of [Answer.File].
type Answer struct {
	Status int
	Header http.Header

	body io.ReadCloser
	pin  accesskey.Pin
	// sig is the signature of the request, which the signature of the answer covers.
	sig string
}

// Close closes the body.
func (a *Answer) Close() error { return a.body.Close() }

// Read reads the body, at most limit bytes, and returns it once its signature verifies, else
// [ErrUnverified].
func (a *Answer) Read(limit int64) ([]byte, error) {
	b, err := io.ReadAll(io.LimitReader(a.body, limit+1))
	if err != nil {
		return nil, noAnswer(err)
	}
	if int64(len(b)) > limit || !a.verified(accesskey.Answer{Body: b}) {
		return nil, ErrUnverified
	}
	return b, nil
}

// File is the body as it streams, for a file of any size. Its Read returns [io.EOF] only
// once the signature verifies, and [ErrUnverified] in its place otherwise.
func (a *Answer) File() io.ReadCloser { return &file{answer: a, sum: sha256.New()} }

// file is the body of [Answer.File].
type file struct {
	answer *Answer
	sum    hash.Hash
}

// Read reads the body, and checks the signature at its end.
func (f *file) Read(p []byte) (int, error) {
	n, err := f.answer.body.Read(p)
	f.sum.Write(p[:n])
	if errors.Is(err, io.EOF) && !f.answer.verified(accesskey.Answer{Digest: hex.EncodeToString(f.sum.Sum(nil))}) {
		err = ErrUnverified
	}
	return n, err
}

// Close closes the body.
func (f *file) Close() error { return f.answer.Close() }

// Away is the [*NoAnswer] of an answer with the status 502, 503 or 504 and no signature,
// which a proxy before Qory Apiary sends while it restarts, and nil for any other answer.
func (a *Answer) Away() error {
	if len(a.Header.Values(server.HeaderSignature)) > 0 {
		return nil
	}
	switch a.Status {
	case http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
		return &NoAnswer{errors.New(strconv.Itoa(a.Status) + " " + http.StatusText(a.Status))}
	}
	return nil
}

// ClockOff reports whether the Date of the answer shows that this computer's clock, which
// shows now, is off by more than the 300 seconds at which Qory Apiary refuses a signed
// request.
func (a *Answer) ClockOff(now time.Time) bool {
	at, err := http.ParseTime(a.Header.Get("Date"))
	return err == nil && now.Sub(at).Abs() > 5*time.Minute
}

// verified reports whether the answer verifies under the pin with content, its body or the
// digest of it: X-Qory-Signature-Ed25519 over the status, the request's signature, the
// content and the two digest headers, each header given at most once.
func (a *Answer) verified(content accesskey.Answer) bool {
	one := func(name string) (string, bool) {
		v := a.Header.Values(name)
		return strings.Join(v, ""), len(v) <= 1
	}
	signature, ok1 := one(server.HeaderSignature)
	conf, ok2 := one(server.HeaderConfiguration)
	run, ok3 := one(server.HeaderRunConfiguration)
	content.Status, content.RequestSignature, content.Configuration, content.RunConfiguration = a.Status, a.sig, conf, run
	return ok1 && ok2 && ok3 && signature != "" && a.pin.VerifyAnswer(content, signature)
}
