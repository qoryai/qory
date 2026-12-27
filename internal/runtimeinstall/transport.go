package runtimeinstall

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync/atomic"
	"time"
)

// The time limits of one request of the install. The context of the install, which in
// qory run ends with the run's setup, applies on top; within it, these keep a registry
// that stops sending from holding the install until the setup's end.
const (
	// dialTimeout is the most time to open a connection.
	dialTimeout = 30 * time.Second
	// tlsHandshakeTimeout is the most time for a TLS handshake.
	tlsHandshakeTimeout = 30 * time.Second
	// responseHeaderTimeout is the most time from the request to the response's headers.
	// It is longer than the 30 seconds that a registry waits for its cache before it
	// returns 503.
	responseHeaderTimeout = 60 * time.Second
)

// stallLimit is the most time that a read of a response body waits for its next byte;
// a test shortens it.
var stallLimit = 60 * time.Second

// limitTransport sets the time limits of t, a transport that the install uses.
func limitTransport(t *http.Transport) {
	t.DialContext = (&net.Dialer{Timeout: dialTimeout, KeepAlive: 30 * time.Second}).DialContext
	t.TLSHandshakeTimeout = tlsHandshakeTimeout
	t.ResponseHeaderTimeout = responseHeaderTimeout
}

// DirectClient is the client of a run that sends its requests directly, with no host
// proxy: the transport of net/http, which follows the machine's proxy variables, with
// the time limits of the install. It follows no redirect, as [ProxyClient]'s client does,
// so a request's Authorization never leaves the host that the request names.
func DirectClient() *http.Client {
	t := http.DefaultTransport.(*http.Transport).Clone()
	limitTransport(t)
	return &http.Client{Transport: t, CheckRedirect: noRedirect}
}

// noRedirect is a redirect policy that follows no redirect: the client returns the
// redirect's response.
func noRedirect(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }

// send sends req through client, and returns a response whose body fails with a
// [stalledError] when a read waits more than [stallLimit] for a byte. The request ends
// when the caller closes the body.
func send(client *http.Client, req *http.Request) (*http.Response, error) {
	ctx, cancel := context.WithCancel(req.Context())
	resp, err := client.Do(req.WithContext(ctx))
	if err != nil {
		cancel()
		return nil, err
	}
	resp.Body = &stallBody{body: resp.Body, cancel: cancel, idle: stallLimit}
	return resp, nil
}

// Cut reports whether err, an error of [Install], is of a connection that broke or got no
// response, as when the run's gateway restarts: the same install may succeed a moment later.
// A proxy that refused the host, a certificate that does not verify and a redirect to
// another host stay the same.
func Cut(err error) bool {
	var cert *tls.CertificateVerificationError
	if refusedConnect(err) || errors.As(err, &cert) || errors.Is(err, errOtherHost) {
		return false
	}
	var request *url.Error
	var connection *net.OpError
	var stalled *stalledError
	return errors.Is(err, io.ErrUnexpectedEOF) || errors.As(err, &request) || errors.As(err, &connection) || errors.As(err, &stalled)
}

// GatewayPrefix starts each line that the run's gateway writes in the body of a request
// it refuses. The error of an install whose request the gateway refused ends with those
// lines, see [gatewayLines].
const GatewayPrefix = "qory: "

// maxGatewayText is the most bytes of a refused response's body that [gatewayLines]
// reads.
const maxGatewayText = 2 << 10

// gatewayLines is the lines of a refused response's body that start with [GatewayPrefix],
// one per line, "" for none: the lines that the run's gateway writes when it refuses a
// request. It reads at most [maxGatewayText] bytes of a text/plain body, and drops a line
// that the limit or a failed read cut. Any other text of the body, such as a registry's, is
// dropped.
func gatewayLines(header http.Header, body io.Reader) string {
	media, _, err := mime.ParseMediaType(header.Get("Content-Type"))
	if err != nil || media != "text/plain" {
		return ""
	}
	text, err := io.ReadAll(io.LimitReader(body, maxGatewayText+1))
	switch {
	case len(text) > maxGatewayText:
		text = text[:bytes.LastIndexByte(text[:maxGatewayText], '\n')+1]
	case err != nil:
		text = text[:bytes.LastIndexByte(text, '\n')+1]
	}
	var lines []string
	for line := range strings.Lines(string(text)) {
		if line = strings.TrimRight(line, "\r\n"); strings.HasPrefix(line, GatewayPrefix) {
			lines = append(lines, line)
		}
	}
	return strings.Join(lines, "\n")
}

// refusedBody is [gatewayLines] of resp, a response with a status other than 200, whose
// body it then drains and closes.
func refusedBody(resp *http.Response) string {
	defer drain(resp)
	return gatewayLines(resp.Header, resp.Body)
}

// withGateway is err with lines, the gateway's lines of [gatewayLines], on the lines after
// it; err when lines is "".
func withGateway(err error, lines string) error {
	if lines == "" {
		return err
	}
	return fmt.Errorf("%w\n%s", err, lines)
}

// stalledError is the error of a read of a response body that got no byte for idle.
type stalledError struct{ idle time.Duration }

func (e *stalledError) Error() string {
	return fmt.Sprintf("the response sent no byte for %s", e.idle)
}

// stallBody is a response body whose reads end with a [stalledError] after idle with no
// byte.
type stallBody struct {
	body    io.ReadCloser
	cancel  context.CancelFunc
	idle    time.Duration
	stalled atomic.Bool
}

// Read reads from the body, and ends the request when the read waits more than idle.
func (b *stallBody) Read(p []byte) (int, error) {
	timer := time.AfterFunc(b.idle, func() {
		b.stalled.Store(true)
		b.cancel()
	})
	n, err := b.body.Read(p)
	timer.Stop()
	if err != nil && err != io.EOF && b.stalled.Load() {
		err = &stalledError{idle: b.idle}
	}
	return n, err
}

// Close closes the body and ends the request.
func (b *stallBody) Close() error {
	err := b.body.Close()
	b.cancel()
	return err
}
