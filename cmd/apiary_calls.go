package cmd

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/qoryai/forager/link"
	"github.com/qoryai/forager/session"
	"github.com/qoryai/integrations/contracts"
	"github.com/spf13/cobra"

	"github.com/qoryai/qory/internal/commitcopy"
	"github.com/qoryai/qory/internal/exports"
	"github.com/qoryai/qory/internal/filecall"
	"github.com/qoryai/qory/internal/foragerdir"
	"github.com/qoryai/qory/internal/hostgit"
	"github.com/qoryai/qory/internal/integration"
	"github.com/qoryai/qory/internal/job"
	"github.com/qoryai/qory/internal/member"
	"github.com/qoryai/qory/internal/membersession"
	"github.com/qoryai/qory/internal/preparation"
	"github.com/qoryai/qory/internal/runapi"
	"github.com/qoryai/qory/internal/signedcall"
)

// In a member's session, the commands of a run reach Qory Apiary through qory apiary mcp,
// with the files of package filecall: their shell can have no network, and never has the
// member's key.

// The texts of the commands in a member's session.
const (
	textNotServed   = "Take the work item again, then run this again."
	textRunOver     = "Take the work item again: your work on it here has ended."
	textRunNotFound = "Check your access to the workspace of the work item: Qory Apiary does not find the run."
	textNotHereCall = "Leave this out: it does not work on your computer."
	textCheckAgain  = "Run this again: the check did not finish."
	textNoClone     = "Check that your git can read this repository, then clone it again:\n  https://%s/%s"
	textSlowClone   = "Check your git's sign-in for this repository, then clone it again: git took too long.\n  https://%s/%s"
	textUnanswered  = "it did not answer"
)

// memberBase is the base URL of a run in a member's session. Its host is never called.
const memberBase = "http://run-api.qory.invalid"

// The path and the messages of the clone of destinations.
const clonePath = "/destinations"

type (
	cloneRequest struct {
		IDs []string `json:"ids"`
	}
	cloneAnswer struct {
		Lines string `json:"lines"`
	}
	// callRefusal is the body of a refusal, in the form that the run API has.
	callRefusal struct {
		Error    string   `json:"error"`
		Message  string   `json:"message,omitempty"`
		Findings []string `json:"findings,omitempty"`
	}
)

// memberPlace is the live run of the member's session that the command runs in, nil outside
// one.
func memberPlace() *filecall.Place {
	dir, err := os.Getwd()
	if err != nil {
		return nil
	}
	// A clone of a destination is outside the folder of the run.
	return filecall.Find(cmp.Or(membersession.WorksIn(dir), dir))
}

// servedPlace is [memberPlace] with a server. A run without one is an error: its command
// would store an output on this computer alone.
func servedPlace() (*filecall.Place, error) {
	place := memberPlace()
	if place != nil && !place.Serving() {
		return nil, errors.New(textNotServed)
	}
	return place, nil
}

// memberTransport sends the requests of a command to the server of place.
type memberTransport struct{ place *filecall.Place }

// RoundTrip is [filecall.Place.RoundTrip]. A server that stopped before its answer is an
// answer too, so the command has one text for it: a POST can have reached Qory Apiary.
func (t memberTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	resp, err := t.place.RoundTrip(req)
	if !errors.Is(err, filecall.ErrStopped) {
		return resp, err
	}
	a := refusedAnswer(http.StatusServiceUnavailable, "not_served", textNotServed)
	if req.Method == http.MethodPost {
		a = refusedAnswer(http.StatusServiceUnavailable, runapi.CodeUnavailable, "")
	}
	return &http.Response{StatusCode: a.Status, Header: http.Header{}, Body: a.Body, Request: req}, nil
}

// cloneForMember is qory destination clone in a member's session.
func cloneForMember(c *cobra.Command, place *filecall.Place, ids []string) error {
	body, err := json.Marshal(cloneRequest{ids})
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(c.Context(), runAPITimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, memberBase+clonePath, bytes.NewReader(body))
	if err != nil {
		return err
	}
	resp, err := place.RoundTrip(req)
	if errors.Is(err, filecall.ErrStopped) {
		return errors.New(textNotServed)
	}
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	var answer struct {
		cloneAnswer
		callRefusal
	}
	if err := json.NewDecoder(resp.Body).Decode(&answer); err != nil {
		return err
	}
	switch resp.StatusCode {
	case http.StatusOK:
		_, err := io.WriteString(c.OutOrStdout(), answer.Lines)
		return err
	case http.StatusBadRequest:
		return input(errors.New(answer.Message))
	}
	return errors.New(answer.Message)
}

// runAPICheck is the rules for a POST of a command, such as [runPushChecks.runAPICheck].
type runAPICheck func(context.Context, session.RunAPIRequest) (*session.RunAPIRefusal, error)

// memberCalls answers the commands of one run of the member.
type memberCalls struct {
	id     string
	server *filecall.Server
	// jobs runs the long work of the run.
	jobs *job.Engine
	// clientOf is [memberServer.clientOf].
	clientOf func(address string) (*member.Client, string, error)
	// now is the newest take of the run.
	now atomic.Pointer[takenRun]
	// cloning is held by one clone at a time.
	cloning sync.Mutex
	// suite has the last full suites of the run, nil for none, and steps the results of the steps
	// before the session, nil for none. review is the prepared review, nil for none. hookCopy is
	// the copy that the hooks of the session run in while one of them waits for its agent, nil for
	// none. The jobs use them, one at a time.
	suite    *suiteRecord
	steps    *memberStepsRan
	review   *memberReviewPlan
	hookCopy *hookCopy
}

// takenRun is a run as a take gave it.
type takenRun struct {
	client  *member.Client
	run     *member.Run
	session int
	server  string
	inputs  []byte
	clones  string
	// check has the rules for what the session sends, home is the composed home, with the
	// session's inputs.json, text is what the take says, and work is the session for the work
	// after it. [memberCalls.ready] sets them once the session is prepared: until then each POST
	// is refused.
	check      runAPICheck
	home, text string
	work       *memberWork
}

// serveCalls answers the commands of the run that a take gave, and opens its jobs. m.calls are
// those of this run or nil. The session is not prepared yet, see [memberServer.startSession].
func (m *memberServer) serveCalls(client *member.Client, server string, run *contracts.MemberRun) error {
	now := &takenRun{
		client: client, run: client.Run(run.RunID), session: run.Session, server: server, inputs: run.Documents.Inputs,
		clones: m.folder.Clones(run.RunID),
	}
	now.run.SetSession(run.Session)
	calls := m.calls
	if calls == nil {
		calls = &memberCalls{id: run.RunID, clientOf: m.clientOf}
	}
	calls.now.Store(now)
	if calls.server != nil {
		return m.folder.RecordHome("")
	}
	var err error
	if calls.jobs, err = job.Open(m.folder.RunDir(run.RunID)); err != nil {
		return err
	}
	removeLeft(m.folder.RunDir(run.RunID))
	if calls.server, err = filecall.Serve(m.folder.Root(), run.RunID, runapi.MaxBody, calls.answer); err != nil {
		return err
	}
	m.calls = calls
	return m.folder.RecordHome("")
}

// removeLeft removes what the jobs of a server that was killed left of run, once their
// commands have ended, with the results of the steps before the session and the copies of a
// review. What it cannot remove, as with a stopped Docker, stays for the next server of the run.
func removeLeft(run foragerdir.Dir) {
	_ = commitcopy.RemoveLeft(run)
	_ = removeMemberSteps(run)
	_ = removeReviewCopies(run)
}

// clearJobs ends the commands of a server that was killed in the directory run, and is
// [removeLeft] then: no server of the run follows in this folder.
func clearJobs(run foragerdir.Dir) {
	jobs, err := job.Open(run)
	if err != nil {
		return
	}
	jobs.Close()
	removeLeft(run)
}

// closeCalls ends the run for the servers of other agents, then the running job in any server,
// then the answers to the commands. The lock of the run is released after it.
func (m *memberServer) closeCalls() {
	if m.calls != nil {
		_ = m.folder.ForgetHome()
		m.calls.jobs.Close()
		m.calls.dropHookCopy()
		m.calls.server.Close()
		m.calls = nil
	}
}

func refusedAnswer(status int, code, message string) filecall.Answer {
	return filecall.JSON(status, callRefusal{Error: code, Message: message})
}

// answer answers one request. The agent can have written it by hand: it takes the calls of
// the commands and no other. Each git for it starts in the root folder, see [hostgit.FromRoot].
func (c *memberCalls) answer(ctx context.Context, req filecall.Request) filecall.Answer {
	ctx = hostgit.FromRoot(ctx)
	now := c.now.Load()
	post := req.Method == http.MethodPost && (req.Path == "/artifacts" || req.Path == "/verdict")
	switch {
	case req.TooLarge:
		return refusedAnswer(http.StatusRequestEntityTooLarge, runapi.CodePayloadTooLarge, "")
	case req.Method == http.MethodPost && req.Path == clonePath:
		return c.clone(ctx, now, req.Body)
	case post:
		if refused := c.refused(ctx, now, req); refused != nil {
			return *refused
		}
	case req.Method != http.MethodGet || !readable(req.Path):
		return refusedAnswer(http.StatusForbidden, "not_here", textNotHereCall)
	}
	return c.send(ctx, now, req)
}

// send is [sendCall] with the key that this computer has now.
func (c *memberCalls) send(ctx context.Context, now *takenRun, req filecall.Request) filecall.Answer {
	now, err := c.withKey(now)
	if err != nil {
		return refusedAnswer(http.StatusBadGateway, "not_sent", err.Error())
	}
	return sendCall(ctx, now, req)
}

// withKey is now with the key that this computer has: the member can have logged in again since
// the take.
func (c *memberCalls) withKey(now *takenRun) (*takenRun, error) {
	client, _, err := c.clientOf(now.server)
	if err != nil || client == now.client {
		return now, err
	}
	again := *now
	again.client, again.run = client, client.Run(c.id)
	again.run.SetSession(now.session)
	c.now.CompareAndSwap(now, &again)
	return &again, nil
}

// runAPI is the run API of now for the checks.
func (c *memberCalls) runAPI(now *takenRun) (*runapi.Client, error) {
	_, base, err := now.run.RunAPI()
	if err != nil {
		return nil, err
	}
	return runapi.New(base, &http.Client{Transport: checkTransport{c, base}})
}

// checkTransport sends the calls of qory itself as [memberCalls.answer] sends those of a command,
// with no check: base is the base URL of the run.
type checkTransport struct {
	calls *memberCalls
	base  string
}

// RoundTrip is [memberCalls.send] of req.
func (t checkTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	var body []byte
	if req.Body != nil {
		defer req.Body.Close()
		var err error
		if body, err = io.ReadAll(req.Body); err != nil {
			return nil, err
		}
	}
	a := t.calls.send(req.Context(), t.calls.now.Load(), filecall.Request{Method: req.Method, Path: strings.TrimPrefix(req.URL.String(), t.base), Body: body})
	header := http.Header{}
	if a.RetryAfter != "" {
		header.Set("Retry-After", a.RetryAfter)
	}
	return &http.Response{StatusCode: a.Status, Header: header, Body: a.Body, Request: req}, nil
}

// readable reports whether path is one that a command reads: the work item, the artifacts
// and the findings of the run, and a file of an artifact.
func readable(path string) bool {
	switch path {
	case "/work-item", "/artifacts", "/findings":
		return true
	}
	parts := strings.Split(path, "/")
	return len(parts) == 5 && parts[0] == "" && parts[1] == "artifacts" && isName(parts[2]) && parts[3] == "files" && isName(parts[4])
}

// isName reports whether part, of the path of a URL, is one name in its only escaped form.
func isName(part string) bool {
	s, err := url.PathUnescape(part)
	return err == nil && s != "" && s != "." && s != ".." && !strings.ContainsAny(s, `/\`) && url.PathEscape(s) == part
}

// refused is the answer to a POST that the rules of the run refuse, nil for one that passes.
func (c *memberCalls) refused(ctx context.Context, now *takenRun, req filecall.Request) *filecall.Answer {
	if now.check == nil {
		a := refusedAnswer(http.StatusServiceUnavailable, "push_check_unavailable", textNotServed)
		return &a
	}
	header := http.Header{}
	header.Set(link.QorySessionHeader, strconv.Itoa(now.session))
	refusal, err := now.check(ctx, session.RunAPIRequest{Path: req.Path, Header: header, Body: bytes.Clone(req.Body)})
	var unread *runapi.Error
	switch {
	case errors.As(err, &unread) && unread.Message != "":
		// Such as the end of the run, which another try does not change.
		a := refusedAnswer(unread.Status, unread.Code, unread.Message)
		return &a
	case err != nil:
		a := refusedAnswer(http.StatusServiceUnavailable, "push_check_unavailable", textCheckAgain)
		return &a
	case refusal != nil:
		a := filecall.JSON(refusal.Status, callRefusal{refusal.Code, refusal.Message, refusal.Findings})
		return &a
	}
	return nil
}

// readTime is the most time of a GET. It ends before [runapi.ReadDeadline], so that the
// command gets the answer to it.
const readTime = 2 * time.Minute

// sendCall sends req, signed, and returns the answer of Qory Apiary. A refusal without a message
// whose text would name a gateway gets the one for a member.
func sendCall(ctx context.Context, now *takenRun, req filecall.Request) filecall.Answer {
	client, base, err := now.run.RunAPI()
	if err != nil {
		return refusedAnswer(http.StatusBadGateway, "not_sent", err.Error())
	}
	cancel := context.CancelFunc(func() {})
	var body io.Reader
	if req.Method == http.MethodGet {
		ctx, cancel = context.WithTimeout(ctx, readTime)
	} else {
		body = bytes.NewReader(req.Body)
	}
	out, err := http.NewRequestWithContext(ctx, req.Method, base+req.Path, body)
	if err != nil {
		cancel()
		return refusedAnswer(http.StatusBadRequest, "bad_request", textNotHereCall)
	}
	resp, err := client.Do(out)
	if err != nil {
		cancel()
		return failedAnswer(err, now.server, req.Method)
	}
	a := filecall.Answer{Status: resp.StatusCode, RetryAfter: resp.Header.Get("Retry-After"), Body: endingBody{resp.Body, cancel}}
	if resp.StatusCode < http.StatusBadRequest {
		return a
	}
	defer a.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		return failedAnswer(err, now.server, req.Method)
	}
	a.Body = io.NopCloser(bytes.NewReader(b))
	var refusal callRefusal
	if json.Unmarshal(b, &refusal) != nil || refusal.Message != "" {
		return a
	}
	file := strings.Contains(req.Path, "/files/")
	message := ""
	switch {
	case refusal.Error == member.CodeUnauthorized:
		message = fmt.Sprintf(textLogInAgain, now.server)
	// Qory Apiary answers 404 to the findings of a run that ended.
	case refusal.Error == runapi.CodeRunEnded, refusal.Error == member.CodeNotFound && req.Method == http.MethodPost && req.Path == "/findings":
		message = textRunOver
	case refusal.Error == member.CodeNotFound && !file:
		message = textRunNotFound
	case refusal.Error == member.CodeRateLimited:
		message = fmt.Sprintf(textTooMany, waitFor(a.RetryAfter))
	default:
		return a
	}
	a.Body = refusedAnswer(a.Status, refusal.Error, message).Body
	return a
}

// failedAnswer is the answer to a request that got none, or none that qory accepts. A POST
// with no answer can have reached Qory Apiary, which the command says for this code.
func failedAnswer(err error, server, method string) filecall.Answer {
	if errors.Is(err, context.DeadlineExceeded) {
		err = &signedcall.NoAnswer{Err: errors.New(textUnanswered)}
	}
	var none *signedcall.NoAnswer
	if method == http.MethodPost && errors.As(err, &none) {
		return refusedAnswer(http.StatusServiceUnavailable, runapi.CodeUnavailable, "")
	}
	return refusedAnswer(http.StatusBadGateway, "no_answer", refusedCall(err, server).Error())
}

// endingBody is a body whose Close ends its request too.
type endingBody struct {
	io.ReadCloser
	end context.CancelFunc
}

// Close closes the body, then ends the request.
func (c endingBody) Close() error {
	defer c.end()
	return c.ReadCloser.Close()
}

// clone clones the destinations that body names, with the member's git, into the cache. The
// agent chooses among the destinations of the run by their ids, and never an address.
func (c *memberCalls) clone(ctx context.Context, now *takenRun, body []byte) filecall.Answer {
	c.cloning.Lock()
	defer c.cloning.Unlock()
	var req cloneRequest
	var lines bytes.Buffer
	err := json.Unmarshal(body, &req)
	if err != nil || len(req.IDs) == 0 {
		return refusedAnswer(http.StatusBadRequest, "bad_request", textNoDestinations)
	}
	list, err := parseDestinations(now.inputs)
	switch {
	case errors.Is(err, errNoDestinations):
		err = input(err)
	case err != nil:
		err = fmt.Errorf(textBadDestinations, integration.Printable(exports.HideURLError(err).Error()))
	default:
		err = cloneDestinations(ctx, &lines, list, now.clones, req.IDs, byMember)
	}
	switch {
	case err == nil:
		return filecall.JSON(http.StatusOK, cloneAnswer{lines.String()})
	case ExitCode(err) == ExitCode(input(err)):
		return refusedAnswer(http.StatusBadRequest, "bad_request", err.Error())
	}
	return refusedAnswer(http.StatusBadGateway, "clone_failed", err.Error())
}

// byMember is the [cloner] with the member's git and its sign-in.
var byMember = cloner{preparation.CloneAsMember, func(d clone, err error) error {
	if errors.Is(err, preparation.ErrCloneTime) {
		return fmt.Errorf(textSlowClone, d.system, d.path)
	}
	return fmt.Errorf(textNoClone, d.system, d.path)
}}
