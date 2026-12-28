package cmd

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/qoryai/forager/accesskey"
	"github.com/qoryai/forager/server"
	"github.com/spf13/cobra"

	"github.com/qoryai/qory/internal/apiarydir"
	"github.com/qoryai/qory/internal/config"
	"github.com/qoryai/qory/internal/exports"
	"github.com/qoryai/qory/internal/foragerdir"
)

// apiaryDocs is the page that describes the qory apiary commands.
const apiaryDocs = "https://github.com/qoryai/qory/blob/main/docs/apiary.md"

// diagnosticsContractVersion is X-Qory-Contract-Version of a request for a run's
// diagnostics. Qory Apiary refuses the request with a 400 unsupported_contract_version
// for any other value.
const diagnosticsContractVersion = "1"

// maxDiagnostics is the largest diagnostics document qory prints, and maxDiagnosticsRead
// the most of a response body it reads: the document and 64 KiB more, the most of a refusal.
const (
	maxDiagnostics     = 8 << 20
	maxDiagnosticsRead = maxDiagnostics + accesskey.MaxAnswer
)

// serverUsage is the help of --server of the commands that read a diagnostics key.
const serverUsage = "the Qory Apiary server, by its URL; needed when diagnostics keys for several servers are on this computer"

// diagnosticsTimeout is how long the request for a run's diagnostics may take, from its
// start to the last byte of the body.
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

// newApiary builds the apiary group: work with a Qory Apiary server as a person who
// debugs its runs.
func newApiary() *cobra.Command {
	c := &cobra.Command{
		Use:   "apiary",
		Short: "Debug runs and set variables on a Qory Apiary server",
		Long: `Work with a Qory Apiary server as a person who debugs its runs and sets their
variables and secrets.

  enrol              make a diagnostics or member key and enrol it with a code from
                     Qory Apiary
  run list           list the runs, the last created first
  run diagnose       print a run's diagnostics document
  variable list      list the variables and secrets of a scope
  variable set       set a variable or a secret, with the value from standard input
  variable unset     remove a variable or a secret that a scope sets

The commands sign their requests with an access key made on this computer, whose secret
stays in ~/.config/qory/apiary/<host>. Qory Apiary keeps its public half.

  diagnostics key   lists runs, reads their diagnostics and lists variables and
                    secrets; an instance admin makes its code
  member key        sets and unsets variables and secrets as you, in
                    ~/.config/qory/apiary/<host>/member; you make its code on your
                    account page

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
// sends the signed GET and writes the body of a verified 200 as it came, with a line
// ending after it when it has none. Nothing else goes to out. A response that does not
// verify under the pinned key prints nothing.
func diagnose(ctx context.Context, out, report io.Writer, runID, serverURL string, serverGiven bool) error {
	if !runIDShape.MatchString(runID) {
		return input(fmt.Errorf("Use the run's id, rn_ and 16 characters: this command takes only that id.\nYou passed %s.", exports.Value(runID, true)))
	}
	key, instance, err := apiaryKey(report, "qory apiary run diagnose", kindDiagnostics, serverURL, serverGiven)
	if err != nil {
		return err
	}
	resp, err := fetchDiagnostics(ctx, key, instance, runID)
	if err != nil {
		return err
	}
	return writeLine(out, resp.body)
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

// noMemberKey is the error of qory apiary variable set and unset without a member key.
const noMemberKey = "Enrol a member key first: make a code on your account page."

// noApiaryKey is the error of a command that finds no key of kind in dir, for the server
// at serverURL, or for any server when it is empty.
func noApiaryKey(kind, serverURL, dir string) error {
	if kind == kindMember {
		return errors.New(noMemberKey)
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

// fetchDiagnostics sends the GET for the diagnostics of runID as typed, signed with key
// as the instance instance, see [signedRequest]. It returns the body of a verified 200; every
// other result is an error whose first line is the fix.
func fetchDiagnostics(ctx context.Context, key *apiarydir.Key, instance, runID string) (*diagnosticsResponse, error) {
	status, b, err := signedRequest(ctx, key, instance, http.MethodGet, "/v1/runs/"+runID+"/diagnostics", nil)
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

// signedRequest sends method, GET or POST, to target, a path and query of the server's
// API as typed, signed with key as the instance instance, as Forager's server client
// signs a request: for a GET the timestamp, and for a POST the body, a JSON document, in
// place of a body. It follows no redirect and keeps no cookie, since Go copies a
// request's headers to wherever a redirect points, and it sends a POST once. It returns
// the status and the body of a response whose signature verifies under the pinned key,
// bound to this request's signature. A 401, a response that does not verify and a
// request that fails are errors whose first line is the fix, returned with the status of
// the response, 0 when none came. No error contains the secret, the signature, the body or
// a header of the request.
func signedRequest(ctx context.Context, key *apiarydir.Key, instance, method, target string, body []byte) (int, []byte, error) {
	serverURL := strings.TrimSuffix(key.Server, "/")
	hc := &http.Client{
		Timeout:       diagnosticsTimeout,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	var reader io.Reader
	if method == http.MethodPost {
		reader = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, serverURL+target, reader)
	if err != nil {
		return 0, nil, accesskey.ShownError(err)
	}
	signed := accesskey.Request{
		AccessKeyID: key.AccessKeyID,
		InstanceID:  instance,
		Method:      method,
		Target:      req.URL.RequestURI(),
	}
	if method == http.MethodPost {
		signed.Body = body
		req.Header.Set("Content-Type", "application/json")
	} else {
		signed.Timestamp = accesskey.Timestamp(diagnosticsClock())
		req.Header.Set(server.HeaderTimestamp, signed.Timestamp)
	}
	sig, err := key.Secret.SignRequest(signed)
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("User-Agent", userAgent())
	req.Header.Set(server.HeaderAccessKeyID, key.AccessKeyID)
	req.Header.Set(server.HeaderInstanceID, instance)
	req.Header.Set(server.HeaderInstanceName, config.DefaultInstanceName())
	req.Header.Set(server.HeaderContractVersion, diagnosticsContractVersion)
	req.Header.Set(server.HeaderSignature, sig)
	resp, err := hc.Do(req)
	if err != nil {
		return 0, nil, fmt.Errorf("Check that %s is reachable: %w.", serverURL, cleanCause(unwrapURLError(err)))
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, maxDiagnosticsRead+1))
	if err != nil {
		return 0, nil, fmt.Errorf("Check that %s is reachable: reading the response: %w.", serverURL, cleanCause(unwrapURLError(err)))
	}
	status := resp.StatusCode
	if status == http.StatusUnauthorized {
		msg := fmt.Sprintf("%s: %s did not accept the %s key %s (401).", apiarydir.EnrolAgain(key.Dir, key.Server), key.Host, key.Kind, key.AccessKeyID)
		if key.Kind == kindMember {
			msg += "\nIf the key is still on your account page, set this computer's clock: Qory Apiary refuses a request more than 300 seconds from its clock."
		}
		return status, nil, &keyRefusedError{text: msg, clockOff: clockOff(resp.Header)}
	}
	if len(b) > maxDiagnosticsRead || (status != http.StatusOK && len(b) > server.MaxRefusal) || !verified(key.Pin, resp.Header, status, sig, b) {
		result := "qory printed nothing"
		if method == http.MethodPost {
			result = "qory cannot tell whether Qory Apiary saved the change"
		}
		return status, nil, fmt.Errorf("Check that %s is the server the %s key in %s was enrolled with: its response (%d) is not signed with the pinned server key, so %s.", serverURL, key.Kind, key.Dir, status, result)
	}
	return status, b, nil
}

// keyRefusedError is the error of a 401 to a signed request. clockOff is [clockOff] of the
// response.
type keyRefusedError struct {
	text     string
	clockOff bool
}

func (e *keyRefusedError) Error() string { return e.text }

// clockOff reports whether the Date of a response shows that this computer's clock is off
// by more than the 300 seconds at which Qory Apiary refuses a signed request.
func clockOff(h http.Header) bool {
	at, err := http.ParseTime(h.Get("Date"))
	return err == nil && diagnosticsClock().Sub(at).Abs() > 5*time.Minute
}

// verified reports whether a response verifies under pin, bound to the request's
// signature sig: X-Qory-Signature-Ed25519 over its status, its body and its two digest
// headers, each header given at most once.
func verified(pin accesskey.Pin, h http.Header, status int, sig string, body []byte) bool {
	one := func(name string) (string, bool) {
		v := h.Values(name)
		return strings.Join(v, ""), len(v) <= 1
	}
	signature, ok1 := one(server.HeaderSignature)
	conf, ok2 := one(server.HeaderConfiguration)
	run, ok3 := one(server.HeaderRunConfiguration)
	return ok1 && ok2 && ok3 && signature != "" && pin.VerifyAnswer(accesskey.Answer{Status: status, RequestSignature: sig, Body: body, Configuration: conf, RunConfiguration: run}, signature)
}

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
