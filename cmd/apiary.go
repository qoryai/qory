package cmd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/qoryai/forager/accesskey"
	"github.com/qoryai/forager/server"
	"github.com/qoryai/integrations/contracts"
	"github.com/spf13/cobra"

	"github.com/qoryai/qory/internal/apiarydir"
	"github.com/qoryai/qory/internal/config"
	"github.com/qoryai/qory/internal/exports"
	"github.com/qoryai/qory/internal/foragerdir"
	"github.com/qoryai/qory/internal/signedcall"
)

// apiaryDocs is the page that describes the qory apiary commands.
const apiaryDocs = "https://github.com/qoryai/qory/blob/main/docs/apiary.md"

// workItemDocs is the page that describes work on a work item on a member's computer.
const workItemDocs = "https://github.com/qoryai/qory/blob/main/docs/work-item.md"

// maxDiagnostics is the largest answer with diagnostics qory takes, and maxDiagnosticsRead
// the most of a response body it reads: the answer and 64 KiB more, the most of a refusal.
// Both are for one answer: a document that [wholeDiagnostics] joins can be larger.
const (
	maxDiagnostics     = 8 << 20
	maxDiagnosticsRead = maxDiagnostics + accesskey.MaxAnswer
)

// serverUsage is the help of --server of the commands that read a diagnostics key.
const serverUsage = "the Qory Apiary server, by its URL; needed when diagnostics keys for several servers are on this computer"

// diagnosticsTimeout is how long one request for a run's diagnostics may take, from its
// start to the last byte of the body. Each page of events is a request.
const diagnosticsTimeout = 10 * time.Second

// diagnosticsClock is the time a request for diagnostics is signed at; a test replaces
// it.
var diagnosticsClock = time.Now

// runIDShape is a run id as the Qory Apiary API returns it.
var runIDShape = regexp.MustCompile(`^rn_[0-9a-hjkmnp-tv-z]{16}$`)

// codeNotFound is Qory Apiary's signed 404 to a request for the diagnostics of a run it
// does not have.
const codeNotFound = accesskey.CodeNotFound

// codeUnsupportedContractVersion is the code of a refusal of the contract version the
// request sends.
const codeUnsupportedContractVersion = "unsupported_contract_version"

// newApiary builds the apiary group: work with a Qory Apiary server as a person who takes
// on its work items or debugs its runs.
func newApiary() *cobra.Command {
	c := &cobra.Command{
		Use:   "apiary",
		Short: "Log in to Qory Apiary, debug its runs and set variables",
		Long: `Log in to a Qory Apiary server to take on its work items in Claude Code or Codex. Debug
its runs, and set their variables and secrets.

  login              log in to Qory Apiary
  enrol              make a diagnostics key and enrol it with a code from Qory Apiary
  run list           list the runs, the last created first
  run diagnose       print a run's diagnostics document
  variable list      list the variables and secrets of a scope
  variable set       set a variable or a secret, with the value from standard input
  variable unset     remove a variable or a secret that a scope sets

The commands sign their requests with an access key made on this computer, whose secret
stays in ~/.config/qory/apiary/<host>. Qory Apiary keeps its public half.

  diagnostics key   lists runs, reads their diagnostics and lists variables and
                    secrets; an instance admin makes its code
  member key        takes on work items, and sets and unsets variables and secrets, as
                    you; qory apiary login makes it, in
                    ~/.config/qory/apiary/<host>/member

More: ` + apiaryDocs,
	}
	c.AddCommand(newApiaryEnrol(), newApiaryRun(), newApiaryVariable(), newApiaryLogin(), newApiaryMCP())
	return c
}

// newApiaryRun builds the run group of qory apiary.
func newApiaryRun() *cobra.Command {
	c := &cobra.Command{
		Use:   "run",
		Short: "List runs and read what Qory Apiary recorded about one",
		Long: `List the runs on Qory Apiary, and read what it recorded about a run, by the run's rn_
id.

  list       list the runs, the last created first
  diagnose   print a run's diagnostics document

More: ` + apiaryDocs,
	}
	c.AddCommand(newApiaryRunList(), newApiaryRunDiagnose())
	return c
}

// newApiaryRunDiagnose builds qory apiary run diagnose.
func newApiaryRunDiagnose() *cobra.Command {
	var serverURL string
	c := &cobra.Command{
		Use:   "diagnose <run id>",
		Short: "Print a run's diagnostics document from Qory Apiary",
		Long: `Print a run's diagnostics document: the run, its queue entry, each dispatch, the
preparation of its machine, its last events, the end of its log, and each output it
stored with its delivery, as one JSON document.

Copy Run id from Details on the run's page, and pass it. The id is rn_ and 16
characters, and the Qory Apiary API also returns it. A run number is per workspace, so it
does not identify a run.

qory signs the request with the diagnostics key in ~/.config/qory/apiary/<host>, and
prints the document only after its signature verifies under the server key pinned
there. The document goes to stdout as Qory Apiary sent it, so a pipe or a file receives
JSON alone; errors go to stderr.

--server selects the server by its URL. Without it, qory takes the one server it has a
diagnostics key for.

--verbose adds nothing here.

More: ` + apiaryDocs,
		Example: `  qory apiary run diagnose rn_0123456789abcdef
  qory apiary run diagnose rn_0123456789abcdef --server https://apiary.example
  qory apiary run diagnose rn_0123456789abcdef > diagnostics.json`,
		Args: func(cmd *cobra.Command, args []string) error {
			if len(args) != 1 {
				return input(errors.New("Pass one run id, such as rn_0123456789abcdef: qory apiary run diagnose takes one run."))
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			return diagnose(cmd.Context(), cmd.OutOrStdout(), cmd.ErrOrStderr(), args[0], serverURL, cmd.Flags().Changed("server"))
		},
	}
	c.Flags().StringVar(&serverURL, "server", "", serverUsage)
	return c
}

// diagnose prints the diagnostics document of the run with the id runID to out: it reads
// the diagnostics key of the server --server selects, or of the one server with a key,
// and writes the document of [wholeDiagnostics], with a line ending after it when it has
// none. Nothing else goes to out. When any request fails, or any response does not verify
// under the pinned key, it prints nothing.
func diagnose(ctx context.Context, out, report io.Writer, runID, serverURL string, serverGiven bool) error {
	if !runIDShape.MatchString(runID) {
		return input(fmt.Errorf("Use the run's id, rn_ and 16 characters: this command takes only that id.\nYou passed %s.", exports.Value(runID, true)))
	}
	key, instance, err := apiaryKey(report, "qory apiary run diagnose", kindDiagnostics, serverURL, serverGiven)
	if err != nil {
		return err
	}
	doc, err := wholeDiagnostics(ctx, key, instance, runID)
	if err != nil {
		return err
	}
	return writeLine(out, doc)
}

// wholeDiagnostics returns the diagnostics document of runID with every event Qory Apiary
// returns. While an answer leaves earlier events out, it requests the page before the
// oldest event it has. It puts the events of the pages in front of those of the first
// answer and sets events_omitted to the count of the last page. Every other byte of the
// first answer, and every byte of an event, stays as it came.
//
// It stops at a page with no earlier event, which an Apiary without the parameter
// returns, and leaves the count as it was. A first answer without earlier events to
// request is returned as it came.
func wholeDiagnostics(ctx context.Context, key *apiarydir.Key, instance, runID string) ([]byte, error) {
	resp, err := fetchDiagnostics(ctx, key, instance, runID, 0)
	if err != nil {
		return nil, err
	}
	doc := resp.body
	first, ok := readEventsPage(doc)
	if !ok || len(first.events) == 0 {
		return doc, nil
	}
	var pages [][]diagnosticsEvent
	omitted, before := first.omitted, first.events[0].sequence
	for omitted > 0 {
		resp, err := fetchDiagnostics(ctx, key, instance, runID, before)
		if err != nil {
			return nil, err
		}
		page, ok := readEventsPage(resp.body)
		if !ok {
			return nil, fmt.Errorf("Check the run with the instance admin of %s: the response does not follow events.schema.json, so qory printed nothing.", key.Host)
		}
		earlier := slices.DeleteFunc(page.events, func(e diagnosticsEvent) bool { return e.sequence >= before })
		if len(earlier) == 0 {
			break
		}
		pages = append(pages, earlier)
		omitted, before = page.omitted, earlier[0].sequence
	}
	if len(pages) == 0 {
		return doc, nil
	}
	var events []byte
	for _, page := range slices.Backward(pages) {
		for _, e := range page {
			events = append(append(events, e.raw...), ',')
		}
	}
	count := strconv.AppendInt(nil, omitted, 10)
	if first.eventsAt < first.omittedAt {
		return slices.Concat(doc[:first.eventsAt], events, doc[first.eventsAt:first.omittedAt], count, doc[first.omittedEnd:]), nil
	}
	return slices.Concat(doc[:first.omittedAt], count, doc[first.omittedEnd:first.eventsAt], events, doc[first.eventsAt:]), nil
}

// diagnosticsEvent is one event of an answer with diagnostics: its sequence, and its bytes
// as they came.
type diagnosticsEvent struct {
	sequence int64
	raw      json.RawMessage
}

// eventsPage is the events of an answer with diagnostics and its events_omitted, with
// their places in the body: eventsAt is the offset after the [ of events, and omittedAt
// and omittedEnd are the offsets of the count.
type eventsPage struct {
	events                []diagnosticsEvent
	omitted               int64
	eventsAt              int
	omittedAt, omittedEnd int
}

// readEventsPage reads the events of b, a diagnostics document or a page of its events. It
// returns false when b has no events or events_omitted, or an event has no sequence
// above 0.
func readEventsPage(b []byte) (eventsPage, bool) {
	var p eventsPage
	dec := json.NewDecoder(bytes.NewReader(b))
	if t, err := dec.Token(); err != nil || t != json.Delim('{') {
		return p, false
	}
	for dec.More() {
		member, err := dec.Token()
		if err != nil {
			return p, false
		}
		var value json.RawMessage
		if err := dec.Decode(&value); err != nil {
			return p, false
		}
		end := int(dec.InputOffset())
		switch member {
		case "events":
			var events []json.RawMessage
			if err := json.Unmarshal(value, &events); err != nil {
				return p, false
			}
			for _, raw := range events {
				var e struct {
					Sequence int64 `json:"sequence,case:strict"`
				}
				if err := json.Unmarshal(raw, &e); err != nil || e.Sequence < 1 {
					return p, false
				}
				p.events = append(p.events, diagnosticsEvent{sequence: e.Sequence, raw: raw})
			}
			p.eventsAt = end - len(value) + 1
		case "events_omitted":
			if err := json.Unmarshal(value, &p.omitted); err != nil {
				return p, false
			}
			p.omittedAt, p.omittedEnd = end-len(value), end
		}
	}
	return p, p.eventsAt > 0 && p.omittedEnd > 0
}

// writeLine writes body to out, with a line ending after it when it has none.
func writeLine(out io.Writer, body []byte) error {
	if len(body) == 0 || body[len(body)-1] != '\n' {
		body = append(body[:len(body):len(body)], '\n')
	}
	_, err := out.Write(body)
	return err
}

// apiaryKey reads the key of kind, diagnostics or member, of the server serverURL
// selects when serverGiven, else of the one server with a key of kind, and this
// computer's instance id in the key's directory. When the instance id cannot be written,
// the instance id is one for this process alone, and a line on report that starts with
// command states that.
func apiaryKey(report io.Writer, command, kind, serverURL string, serverGiven bool) (*apiarydir.Key, string, error) {
	root, err := apiarydir.Root()
	if err != nil {
		return nil, "", input(err)
	}
	host, err := apiaryHost(root, kind, serverURL, serverGiven)
	if err != nil {
		return nil, "", err
	}
	key, err := apiarydir.Read(root, host, kind)
	if errors.Is(err, apiarydir.ErrNoKey) {
		return nil, "", input(noApiaryKey(kind, serverURL, string(apiarydir.KeyDir(root, host, kind))))
	}
	if err != nil {
		return nil, "", input(err)
	}
	instance, kept, err := key.Dir.InstanceID(foragerdir.MachineID())
	if err != nil {
		return nil, "", fmt.Errorf("Check that %s can be written: the instance id: %w", key.Dir, err)
	}
	if !kept {
		fmt.Fprintf(report, "%s: instance %s, this process's alone: %s cannot be written\n", command, instance, key.Dir.Path(foragerdir.InstanceFile))
	}
	return key, instance, nil
}

// apiaryHost returns the name of the server directory under root to read the key of kind
// from: the one serverURL selects when serverGiven, else the one directory with a key of
// kind. No directory, and several, are input errors whose first line is the fix.
func apiaryHost(root, kind, serverURL string, serverGiven bool) (string, error) {
	if serverGiven {
		host, err := apiarydir.HostName(serverURL)
		if err != nil {
			return "", input(err)
		}
		return host, nil
	}
	hosts, err := apiarydir.Hosts(root, kind)
	if err != nil {
		return "", fmt.Errorf("Check that %s can be read: %w", root, err)
	}
	switch len(hosts) {
	case 0:
		return "", input(noApiaryKey(kind, "", root))
	case 1:
		return hosts[0], nil
	}
	return "", input(fmt.Errorf("Pass --server <url>: %s keys for several servers are in %s: %s.", kind, root, strings.Join(hosts, ", ")))
}

// noApiaryKey is the error of a command that finds no key of kind in dir, for the server
// at serverURL, or for any server when it is empty.
func noApiaryKey(kind, serverURL, dir string) error {
	if kind == kindMember {
		if serverURL == "" {
			serverURL = "<address>"
		}
		return fmt.Errorf(textLogIn, serverURL)
	}
	if serverURL == "" {
		serverURL = "<server>"
	}
	return fmt.Errorf("Run `qory apiary enrol %s <code>` first: no diagnostics key in %s.", serverURL, dir)
}

// diagnosticsResponse is a verified 200 to a request for diagnostics: its body as it
// came.
type diagnosticsResponse struct {
	body []byte
}

// fetchDiagnostics sends the GET for the diagnostics of runID as typed, or for its events
// below the sequence eventsBefore when that is above 0, signed with key as the instance
// instance, see [signedRequest]. It returns the body of a verified 200; every other result
// is an error whose first line is the fix.
func fetchDiagnostics(ctx context.Context, key *apiarydir.Key, instance, runID string, eventsBefore int64) (*diagnosticsResponse, error) {
	target := "/v1/runs/" + runID + "/diagnostics"
	if eventsBefore > 0 {
		target += "?" + contracts.DiagnosticsQueryEventsBefore + "=" + strconv.FormatInt(eventsBefore, 10)
	}
	status, b, err := signedRequest(ctx, key, instance, http.MethodGet, target, nil)
	if err != nil {
		return nil, err
	}
	if status == http.StatusOK {
		if len(b) > maxDiagnostics {
			return nil, fmt.Errorf("Ask the instance admin of %s to check the run %s: its diagnostics document is larger than 8 MiB, the most qory prints.", key.Host, runID)
		}
		return &diagnosticsResponse{body: b}, nil
	}
	ref := accesskey.ReadRefusal(status, b)
	if ref != nil && ref.Code == codeNotFound && status == http.StatusNotFound {
		return nil, fmt.Errorf("Check the run id: %s has no run %s (%s).", key.Host, runID, codeNotFound)
	}
	return nil, notAccepted(key.Host, "the run", ref, status)
}

// notAccepted is the error of a verified refusal ref, nil for a body with no refusal code,
// with the status status, from the server host, of a request about what, such as "the
// run".
func notAccepted(host, what string, ref *accesskey.Refusal, status int) error {
	switch {
	case ref == nil:
		return fmt.Errorf("Check %s with the instance admin of %s: the request was not accepted (%d).", what, host, status)
	case ref.Code == codeUnsupportedContractVersion:
		return fmt.Errorf("Update qory to a release that works with %s: the request was not accepted: %s (%d).", host, ref.Code, status)
	case len(ref.Names) > 0:
		return fmt.Errorf("Check %s with the instance admin of %s: the request was not accepted: %s (%d): %s.", what, host, ref.Code, status, strings.Join(accesskey.ShownNames(ref.Names), ", "))
	}
	return fmt.Errorf("Check %s with the instance admin of %s: the request was not accepted: %s (%d).", what, host, ref.Code, status)
}

// textMaybeSaved is what a set or an unset without a verified answer leaves open.
const textMaybeSaved = "qory cannot tell whether Qory Apiary saved the change"

// signedRequest sends method, GET or POST, to target, a path and query of the server's
// API as typed, signed with key as the instance instance, as [signedcall.Caller.Send] sends
// it. It returns the status and the body of a response whose signature verifies under the
// pinned key, bound to this request's signature. A 401, a response that does not verify and
// a request that fails are errors whose first line is the fix, returned with the status of
// the response, 0 when none came. When a POST left this computer and its result is unknown,
// the second line of the error is [textMaybeSaved]. No error contains the secret, the
// signature, the body or a header of the request.
func signedRequest(ctx context.Context, key *apiarydir.Key, instance, method, target string, body []byte) (int, []byte, error) {
	caller := &signedcall.Caller{Key: key, Instance: instance, InstanceName: config.DefaultInstanceName(), UserAgent: userAgent(), Timeout: diagnosticsTimeout}
	var left atomic.Bool
	traced := httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{WroteHeaders: func() { left.Store(true) }})
	answer, err := caller.Send(traced, method, target, body, diagnosticsClock())
	// maybeSaved is the second line of an error for a request that left.
	maybeSaved := func() string {
		if method == http.MethodPost && left.Load() {
			return "\n" + textMaybeSaved + "."
		}
		return ""
	}
	var none *signedcall.NoAnswer
	if errors.As(err, &none) {
		return 0, nil, fmt.Errorf("Check that %s is reachable: %w.%s", caller.Server(), cleanCause(none.Err), maybeSaved())
	}
	if err != nil {
		return 0, nil, err
	}
	defer answer.Close()
	status, limit := answer.Status, int64(maxDiagnosticsRead)
	if status != http.StatusOK {
		limit = server.MaxRefusal
	}
	b, err := answer.Read(limit)
	if errors.As(err, &none) {
		return 0, nil, fmt.Errorf("Check that %s is reachable: reading the response: %w.%s", caller.Server(), cleanCause(none.Err), maybeSaved())
	}
	if status == http.StatusUnauthorized {
		clockOff := answer.ClockOff(diagnosticsClock())
		msg := fmt.Sprintf("%s: %s did not accept the %s key %s (401).", apiarydir.EnrolAgain(key.Dir, key.Kind, key.Server), key.Host, key.Kind, key.AccessKeyID)
		if key.Kind == kindMember {
			msg = fmt.Sprintf(textLogInAgain, key.Server)
			if clockOff {
				msg = textClock
			}
		}
		return status, nil, &keyRefusedError{text: msg, clockOff: clockOff}
	}
	if err != nil {
		result := "qory printed nothing"
		if method == http.MethodPost {
			result = textMaybeSaved
		}
		if key.Kind == kindMember {
			if away := answer.Away(); away != nil {
				return status, nil, fmt.Errorf(textNoAnswer+"%s", key.Server, away, maybeSaved())
			}
			return status, nil, fmt.Errorf(textOtherServer+"\nThe response (%d) is not signed with the server key of the log-in, so %s.", key.Server, status, result)
		}
		return status, nil, fmt.Errorf("Check that %s is the server the %s key in %s was enrolled with: its response (%d) is not signed with the pinned server key, so %s.", caller.Server(), key.Kind, key.Dir, status, result)
	}
	return status, b, nil
}

// keyRefusedError is the error of a 401 to a signed request. clockOff is
// [signedcall.Answer.ClockOff] of the response.
type keyRefusedError struct {
	text     string
	clockOff bool
}

func (e *keyRefusedError) Error() string { return e.text }

// maxCause is the most characters of [cleanCause]: more than an error with the address of
// Qory Apiary twice and its cause has.
const maxCause = 500

// cleanCause is err, the cause of a request that got no answer, as a message prints it:
// cleaned as [cleanLine] cleans it, since the error of a certificate lists the names in it
// as they are. It wraps err.
func cleanCause(err error) error {
	return &cleanedError{text: cleanLine(err.Error(), maxCause), err: err}
}

// cleanedError is err with its text cleaned.
type cleanedError struct {
	text string
	err  error
}

func (e *cleanedError) Error() string { return e.text }
func (e *cleanedError) Unwrap() error { return e.err }

// unwrapURLError is the cause of an error of http.Client, without the method and URL
// it adds, which the message before it already contains.
func unwrapURLError(err error) error {
	var ue *url.Error
	if errors.As(err, &ue) && ue.Err != nil {
		return ue.Err
	}
	return err
}
