package cmd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/signal"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/qoryai/forager/accesskey"
	"github.com/spf13/cobra"

	"github.com/qoryai/qory/internal/apiarydir"
	"github.com/qoryai/qory/internal/foragerdir"
	"github.com/qoryai/qory/internal/ui"
)

// The calls of a log-in, and the version of their documents, whose readers ignore a member
// that they do not know. The first two are JSON and unsigned, since
// qory does not know the server's key yet; the third is signed with the member key.
const (
	loginCodePath = "/v1/login/code"
	loginPath     = "/v1/login"
	memberPath    = "/v1/member"
	loginVersion  = 1
)

// codeNoMail is the refusal of a code by email by a Qory Apiary with no mail set.
const codeNoMail = "no_mail"

// loginTries is how often qory sends a request whose answer got lost, and how many wrong
// passwords, and wrong codes, a person may type. loginPause is the time between two
// sends; a test shortens it.
const loginTries = 3

var loginPause = time.Second

// The texts of a refusal: qory asks again after the first three.
const (
	wrongPassword = "Wrong email or password. To get a code by email, press Enter at Password."
	wrongCode     = "That code doesn't work. To get a new one, press Enter."
	noMail        = "This Qory Apiary sends no email. Set a password on your account page first."
	wrongClock    = "Check this computer's clock, then run this again: the log-in was not accepted."
)

var (
	// errStopped ends a log-in that the person stopped, which prints nothing more.
	errStopped = errors.New("stopped")
	// errWrong is the 401 to a log-in, or the 400 to what a person typed too long, and
	// errNoMail the 409 no_mail to asking for a code.
	errWrong  = errors.New("wrong email, password or code")
	errNoMail = errors.New("no mail")
	// errKeyRefused is the 401 to a request signed with the member key.
	errKeyRefused = errors.New("member key not accepted")
)

// lostAnswer is the error of a request that got no answer, or a 5xx: sending it again can
// help.
type lostAnswer struct{ error }

// loginRequest is the body of POST /v1/login: Password, or Attempt and Code.
type loginRequest struct {
	Version  int    `json:"version"`
	Email    string `json:"email"`
	Computer string `json:"computer"`
	Password string `json:"password,omitempty"`
	Attempt  string `json:"attempt,omitempty"`
	Code     string `json:"code,omitempty"`
}

// loginAnswer is the 201 to a [loginRequest].
type loginAnswer struct {
	Version       int    `json:"version"`
	EnrolmentCode string `json:"enrolment_code"`
	Member        string `json:"member"`
}

// loginCodeRequest is the body of POST /v1/login/code, and loginCodeAnswer its 200.
// Attempt goes back with the code from the email.
type (
	loginCodeRequest struct {
		Version int    `json:"version"`
		Email   string `json:"email"`
	}
	loginCodeAnswer struct {
		Version int    `json:"version"`
		Attempt string `json:"attempt"`
	}
)

// memberAnswer is the signed 200 to GET /v1/member.
type memberAnswer struct {
	Version  int    `json:"version"`
	Member   string `json:"member"`
	Computer string `json:"computer"`
}

// newApiaryLogin builds qory apiary login.
func newApiaryLogin() *cobra.Command {
	return &cobra.Command{
		Use:   "login <address>",
		Short: "Log in to Qory Apiary",
		Long: `Log in to the Qory Apiary at <address> to take on its work items in Claude Code or Codex.

qory asks for your email and password. To get a code by email, press Enter at Password.
Then start Claude Code or Codex again.

If you install one of them later, run this again.

To log out, open Computers on your account page.

--verbose adds nothing here.

More: ` + workItemDocs,
		Example: `  qory apiary login https://apiary.example`,
		Args:    oneAddress("qory apiary login"),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP, syscall.SIGQUIT)
			defer stop()
			err := apiaryLogin(ctx, cmd.InOrStdin(), cmd.OutOrStdout(), cmd.ErrOrStderr(), args[0])
			if err != nil && (ctx.Err() != nil || errors.Is(err, errStopped)) {
				return reported(errStopped)
			}
			return err
		},
	}
}

// oneAddress is the Args of command: one argument, the address of a Qory Apiary.
func oneAddress(command string) cobra.PositionalArgs {
	return func(cmd *cobra.Command, args []string) error {
		if len(args) != 1 {
			return input(fmt.Errorf("Pass the address of Qory Apiary, such as %s https://apiary.example.", command))
		}
		return nil
	}
}

// login is one log-in: the server's URL, the name of its directory, this computer's name,
// the directory of the member key and the person at the terminal.
type login struct {
	server, host, computer, root string
	dir                          foragerdir.Dir
	person                       *prompter
}

// computerName is this computer's host name as Qory Apiary shows its member key, see
// [fittingName].
func computerName() string {
	host, _ := os.Hostname()
	return fittingName(host)
}

// notInName is what a key's name does not take, see [accesskey.CheckName].
var notInName = regexp.MustCompile(`[^A-Za-z0-9._-]+`)

// fittingName is the host name host as a key's name: the part before the first dot, since
// the rest is the network's, or the whole when that part is empty or only digits. It is as
// [accesskey.DefaultName] returns it, else with a dash for each part that a name does not
// take, cut to a name's 64 characters, and "computer" when nothing is left.
func fittingName(host string) string {
	if first, _, _ := strings.Cut(host, "."); strings.Trim(first, "0123456789") != "" {
		host = first
	}
	if name := accesskey.DefaultName(host); name != "" {
		return name
	}
	name := strings.TrimLeft(notInName.ReplaceAllString(host, "-"), "._-")
	name = strings.TrimRight(name[:min(len(name), 64)], "._-")
	if accesskey.CheckName(name) != nil {
		return "computer"
	}
	return name
}

// apiaryLogin is qory apiary login. It logs the person at the terminal in to the server at
// rawServer, stores the member key that the enrolment of [apiaryEnrol] makes, and adds
// qory to Claude Code and Codex. A member key that the server accepts stays. One that it
// refuses is moved aside only once the person logged in, so a stop before that changes
// nothing. No error, line or file contains the password or a code.
func apiaryLogin(ctx context.Context, in io.Reader, out, errOut io.Writer, rawServer string) error {
	if !isTerminal(in) || !isTerminal(errOut) {
		return input(errors.New("Run this in your own terminal."))
	}
	server := strings.TrimSuffix(rawServer, "/")
	host, err := apiarydir.HostName(server)
	if err != nil {
		return input(err)
	}
	root, err := apiarydir.Root()
	if err != nil {
		return input(err)
	}
	l := &login{
		server: server, host: host, computer: computerName(), root: root,
		dir:    apiarydir.KeyDir(root, host, kindMember),
		person: &prompter{in: in.(*os.File), out: errOut},
	}
	l.finishKept(ctx)
	who, err := l.member(ctx)
	if errors.Is(err, apiarydir.ErrNoKey) {
		if err = l.available(ctx); err == nil {
			who, err = l.newKey(ctx)
		}
	} else if errors.Is(err, errKeyRefused) {
		who, err = l.newKey(ctx)
	}
	if err != nil {
		return err
	}
	ui.New(out).Success("Logged in as %s on %s", shortText(who.Member), shortText(who.Computer))
	return connectPrograms(ctx, out, server)
}

// newKey logs the person in and enrols a member key with the code that the log-in
// returns. It returns the member and the computer as the server names them.
func (l *login) newKey(ctx context.Context) (*memberAnswer, error) {
	code, err := l.logIn(ctx)
	if err != nil {
		return nil, err
	}
	if err := l.clearKey(); err != nil {
		return nil, fmt.Errorf("Check that %s can be written, then run this again: %w.", l.dir, err)
	}
	if err := l.enrol(ctx, code); err != nil {
		return nil, err
	}
	who, err := l.member(ctx)
	if errors.Is(err, errKeyRefused) {
		return nil, errors.New(wrongClock)
	}
	return who, err
}

// finishKept finishes an enrolment that stopped after Qory Apiary's answer, which
// enrolment-answer keeps with its code, without a request. Its error changes nothing: the
// log-in then goes on as without the file, and [login.clearKey] removes it.
func (l *login) finishKept(ctx context.Context) {
	b, err := l.dir.ReadAnswer()
	if err != nil {
		return
	}
	var kept storedAnswer
	if json.Unmarshal(b, &kept) == nil {
		_ = apiaryEnrol(ctx, io.Discard, io.Discard, kindMember, l.server, kept.Request.Code, l.computer)
	}
}

// clearKey makes way for a new member key: it moves the secret of the old one aside, as
// the enrolment moves one that Qory Apiary refused, and removes apiary.json and what an
// enrolment that stopped left. The enrolment moves a staged secret aside itself.
func (l *login) clearKey() error {
	dir, _, lock, err := apiarydir.Prepare(l.root, l.server, kindMember)
	if err != nil {
		return err
	}
	defer lock.Release()
	if _, err := dir.MoveSecretAside(keyClock()); err != nil {
		return err
	}
	if err := os.Remove(dir.Path(apiarydir.SettingsFile)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return dir.RemoveAnswer()
}

// member asks the server whose key the stored member key is. No key is
// [apiarydir.ErrNoKey], and a 401 is [errKeyRefused], unless the clock is why.
func (l *login) member(ctx context.Context) (*memberAnswer, error) {
	key, err := apiarydir.Read(l.root, l.host, kindMember)
	if errors.Is(err, apiarydir.ErrNoKey) {
		return nil, err
	}
	if err != nil {
		return nil, input(err)
	}
	instance, _, err := key.Dir.InstanceID(foragerdir.MachineID())
	if err != nil {
		return nil, fmt.Errorf("Check that %s can be written, then run this again: %w.", key.Dir, err)
	}
	var who memberAnswer
	err = l.again(ctx, func() error {
		status, b, err := signedRequest(ctx, key, instance, http.MethodGet, memberPath, nil)
		switch {
		case status == http.StatusUnauthorized:
			var refused *keyRefusedError
			if errors.As(err, &refused) && refused.clockOff {
				return errors.New(wrongClock)
			}
			return errKeyRefused
		case status == 0:
			if cause := errors.Unwrap(err); cause != nil {
				err = cause
			}
			return l.noAnswer(err)
		case status != http.StatusOK || err != nil:
			return l.refused(status, nil, b)
		case json.Unmarshal(b, &who) != nil || who.Version != loginVersion || who.Member == "" || who.Computer == "":
			return l.unexpected(status)
		}
		return nil
	})
	return &who, err
}

// available asks the server, before the person types anything, whether it has a log-in
// from the terminal: an unsigned request then gets a 401, else a 404.
func (l *login) available(ctx context.Context) error {
	return l.again(ctx, func() error {
		status, h, b, err := l.call(ctx, http.MethodGet, memberPath, nil)
		if err != nil || status == http.StatusUnauthorized {
			return err
		}
		return l.refused(status, h, b)
	})
}

// logIn asks for the email and the password, or a code from an email, and returns the
// enrolment code that the server answers with.
func (l *login) logIn(ctx context.Context) (string, error) {
	var email string
	for strings.TrimSpace(email) == "" {
		var err error
		if email, err = l.person.ask(ctx, "Email: ", false); err != nil {
			return "", err
		}
	}
	for wrong := 0; ; {
		password, err := l.person.ask(ctx, "Password: ", true)
		if err != nil {
			return "", err
		}
		if password == "" {
			code, err := l.byEmail(ctx, email)
			if errors.Is(err, errNoMail) {
				l.person.say(noMail)
				continue
			}
			if !errors.Is(err, errWrong) {
				return code, err
			}
		} else {
			var code string
			err = l.again(ctx, func() (err error) {
				code, err = l.send(ctx, loginRequest{Email: email, Password: password})
				return err
			})
			if !errors.Is(err, errWrong) {
				return code, err
			}
		}
		if wrong++; wrong == loginTries {
			return "", errors.New("Check your email and password, then run this again.")
		}
		l.person.say(wrongPassword)
	}
}

// byEmail has the server send a code to email, asks for it and logs in with it. Enter
// alone gets a new code. A code whose answer got lost counts as used, so qory does not
// send it again and says what it says after a wrong one. An email that the server does not
// take is [errWrong].
func (l *login) byEmail(ctx context.Context, email string) (string, error) {
	attempt, err := l.mailCode(ctx, email)
	if err != nil {
		return "", err
	}
	for wrong := 0; ; {
		typed, err := l.person.ask(ctx, "Code from the email: ", false)
		if err != nil {
			return "", err
		}
		if strings.TrimSpace(typed) == "" {
			if attempt, err = l.mailCode(ctx, email); err != nil {
				return "", err
			}
			continue
		}
		code, err := l.send(ctx, loginRequest{Email: email, Attempt: attempt, Code: typed})
		var gone lostAnswer
		lost := errors.As(err, &gone)
		if !lost && !errors.Is(err, errWrong) {
			return code, err
		}
		if wrong++; wrong == loginTries {
			if lost {
				return "", err
			}
			return "", errors.New("Run this again to get a new code.")
		}
		l.person.say(wrongCode)
	}
}

// mailCode has the server send a code to email, and returns the attempt that the code
// belongs to.
func (l *login) mailCode(ctx context.Context, email string) (string, error) {
	var ans loginCodeAnswer
	err := l.again(ctx, func() error {
		if err := l.post(ctx, loginCodePath, http.StatusOK, loginCodeRequest{Version: loginVersion, Email: email}, &ans); err != nil {
			return err
		}
		if ans.Version != loginVersion || ans.Attempt == "" {
			return l.unexpected(http.StatusOK)
		}
		return nil
	})
	return ans.Attempt, err
}

// send sends one log-in and returns the code for the enrolment of a member key.
func (l *login) send(ctx context.Context, req loginRequest) (string, error) {
	req.Version, req.Computer = loginVersion, l.computer
	var ans loginAnswer
	if err := l.post(ctx, loginPath, http.StatusCreated, req, &ans); err != nil {
		return "", err
	}
	code, err := accesskey.NormaliseCode(ans.EnrolmentCode)
	if err != nil || ans.Version != loginVersion {
		return "", l.unexpected(http.StatusCreated)
	}
	if kind, _ := accesskey.CodeKind(code); kind != kindMember {
		return "", l.unexpected(http.StatusCreated)
	}
	return code, nil
}

// enrol makes the member key and enrols it with code, as qory apiary enrol does for a
// diagnostics key. After a
// lost answer it enrols the same key again, which the server answers again.
func (l *login) enrol(ctx context.Context, code string) error {
	return l.again(ctx, func() error {
		err := apiaryEnrol(ctx, io.Discard, io.Discard, kindMember, l.server, code, l.computer)
		var failed *apiaryEnrolError
		if !errors.As(err, &failed) {
			return err
		}
		var ref *accesskey.Refusal
		if !errors.As(failed.cause, &ref) {
			return l.noAnswer(failed.cause)
		}
		switch ref.Code {
		case accesskey.CodeKeyLimit:
			return errors.New("Log out a computer on your account page, then run this again: you are logged in on too many.")
		case accesskey.CodeUnauthorized:
			return errors.New(wrongClock)
		}
		return l.refused(ref.Status, nil, nil)
	})
}

// again calls f until it returns no [lostAnswer], at most [loginTries] times.
func (l *login) again(ctx context.Context, f func() error) error {
	for try := 1; ; try++ {
		err := f()
		var gone lostAnswer
		if try == loginTries || !errors.As(err, &gone) {
			return err
		}
		select {
		case <-ctx.Done():
			return errStopped
		case <-time.After(loginPause):
		}
	}
}

// post sends the JSON body to path once and reads the answer of status want into answer.
func (l *login) post(ctx context.Context, path string, want int, body, answer any) error {
	b, err := json.Marshal(body)
	if err != nil {
		return err
	}
	status, h, b, err := l.call(ctx, http.MethodPost, path, b)
	if err != nil {
		return err
	}
	switch status {
	case want:
	case http.StatusUnauthorized, http.StatusBadRequest:
		return errWrong
	default:
		return l.refused(status, h, b)
	}
	if json.Unmarshal(b, answer) != nil {
		return l.unexpected(status)
	}
	return nil
}

// call sends one unsigned request, with the JSON body for a POST, and returns the status,
// the header and the body of its answer. It follows no redirect, so the password goes to
// no other server.
func (l *login) call(ctx context.Context, method, path string, body []byte) (int, http.Header, []byte, error) {
	req, err := http.NewRequestWithContext(ctx, method, l.server+path, bytes.NewReader(body))
	if err != nil {
		return 0, nil, nil, err
	}
	if method == http.MethodPost {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("User-Agent", userAgent())
	hc := &http.Client{
		Timeout:       diagnosticsTimeout,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	resp, err := hc.Do(req)
	if err != nil {
		return 0, nil, nil, l.noAnswer(unwrapURLError(err))
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, accesskey.MaxAnswer))
	if err != nil {
		return 0, nil, nil, l.noAnswer(err)
	}
	return resp.StatusCode, resp.Header, b, nil
}

// refused is the error of an answer with the status status, which is no success, the
// header h and the body b.
func (l *login) refused(status int, h http.Header, b []byte) error {
	ref := accesskey.ReadRefusal(status, b)
	switch {
	case status == http.StatusConflict && ref != nil && ref.Code == codeNoMail:
		return errNoMail
	case status == http.StatusNotFound:
		return fmt.Errorf("Logging in from the terminal isn't available on %s.", l.server)
	case status == http.StatusTooManyRequests:
		return fmt.Errorf("Wait %s, then run this again: too many tries.", waitFor(h.Get("Retry-After")))
	case status >= http.StatusInternalServerError:
		return lostAnswer{l.unexpected(status)}
	}
	return l.unexpected(status)
}

// waitFor is the time in a Retry-After header, in seconds, as a person reads it: seconds
// up to a minute, and minutes, rounded up, from there.
func waitFor(header string) string {
	seconds, err := strconv.Atoi(header)
	switch {
	case err != nil || seconds < 1:
		return "a few minutes"
	case seconds == 1:
		return "1 second"
	case seconds < 60:
		return fmt.Sprintf("%d seconds", seconds)
	case seconds == 60:
		return "1 minute"
	}
	return fmt.Sprintf("%d minutes", (seconds+59)/60)
}

// noAnswer is the error of a request that got no answer, for cause.
func (l *login) noAnswer(cause error) error {
	return lostAnswer{fmt.Errorf("Check the address and your connection, then run this again: no answer from %s.\n%w.", l.server, cleanCause(cause))}
}

// unexpected is the error of an answer that is not one of the contract.
func (l *login) unexpected(status int) error {
	return fmt.Errorf("Try again in a few minutes, or update qory: %s gave an answer that qory can't read (%d).", l.server, status)
}
