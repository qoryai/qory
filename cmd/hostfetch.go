package cmd

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/qoryai/integrations/contracts"

	"github.com/qoryai/qory/internal/exports"
	"github.com/qoryai/qory/internal/integration"
	"github.com/qoryai/qory/internal/preparation"
	"github.com/qoryai/qory/internal/proxygit"
	"github.com/qoryai/qory/internal/secretmask"
	"github.com/qoryai/qory/internal/source"
	"github.com/qoryai/qory/internal/stack"
)

// runSources is the folder of the run directory that the compose of a run from
// Qory Apiary fetches its git sources into: the run's cache, which starts empty, so
// every source is fetched through this run's stack proxy.
const runSources = "sources"

// runHarness is the harness of a run given a run key, as a text shows it.
const runHarness = "the run's harness"

// runLineError is an error qory run prints as one line, "qory run: <text>", with no
// title and no mark before it. Its text has no prefix, and each value of the run's mask
// list, [secretmask.Default], is replaced with ***; it unwraps to the error under it,
// so [ExitCode] reads that error's status.
type runLineError struct{ err error }

func (e *runLineError) Error() string {
	return secretmask.Default().Replace(strings.TrimPrefix(e.err.Error(), "qory run: "))
}

func (e *runLineError) Unwrap() error { return e.err }

// reasonError is an error that stops a run before its session joins and sets the
// reason the run closes with, failed, in place of no_session: Forager's refusal of a
// walled run's image at its fetch, image_missing, image_user_root, image_access_denied,
// image_rate_limited or image_registry_unreachable, and a run code's workflow that the
// composed harness has no skill or command for, under either name of
// [stack.WorkflowEntries], [reasonWorkflowNotInHarness]. Its text is the line qory run
// prints.
type reasonError struct{ code, text string }

func (e *reasonError) Error() string { return e.text }

// textNoHostProxy is the line of a dispatched run whose host proxy did not open, with
// Forager's error after it; textNoHostProxyPerson is the one of a person's run through via.
const (
	textNoHostProxy       = "The run's host proxy, through which qory fetches the run's repositories, did not open: %s"
	textNoHostProxyPerson = "run again: the run's host proxy, through which qory fetches the run's code, did not open: %s"
)

// noHostProxy is [textNoHostProxy] for err, HostProxy's error, made printable with every
// URL's password and every secret hidden, with the end [codeUsed] for a run from a run
// code, fromCode; [textNoHostProxyPerson] for a run that is not dispatched.
func noHostProxy(err error, dispatched, fromCode bool) error {
	text := textNoHostProxy
	switch {
	case !dispatched:
		text = textNoHostProxyPerson
	case fromCode:
		text += codeUsed
	}
	return fmt.Errorf(text, integration.Printable(exports.HideURLError(err).Error()))
}

// textNoStackProxy is the line of a dispatched run whose stack proxy did not open, with the
// harness and Forager's error after it; textNoStackProxyPerson is the one of a person's run
// through via.
const (
	textNoStackProxy       = "The run's stack proxy, through which qory fetches %s, did not open: %s"
	textNoStackProxyPerson = "run again: the run's stack proxy, through which qory fetches %s, did not open: %s"
)

// noStackProxy is [textNoStackProxy] for harness, the harness as a text shows it, and
// err, StackProxy's error, made printable with every URL's password and every secret
// hidden, with the end [codeUsed] for a run from a run code, fromCode;
// [textNoStackProxyPerson] for a run that is not dispatched.
func noStackProxy(harness string, err error, dispatched, fromCode bool) error {
	text := textNoStackProxy
	switch {
	case !dispatched:
		text = textNoStackProxyPerson
	case fromCode:
		text += codeUsed
	}
	return fmt.Errorf(text, harness, integration.Printable(exports.HideURLError(err).Error()))
}

// runValues is getenv for [preparation.RunAt]: the server's values of the run's system and
// repositories, as the run answer gave them, and "" for any other name.
func runValues(run openedRun) func(string) string {
	return func(name string) string {
		switch name {
		case preparation.EnvSystem:
			return run.System()
		case preparation.EnvRepositories:
			return run.Repositories()
		}
		return ""
	}
}

// proxyGit is how the compose of a run from Qory Apiary fetches its git sources:
// through the run's stack proxy h, with a line on stderr for each URL and ref it
// fetched, its commit and how long the fetch took. The query values of each source's
// URL join the run's mask list before the fetch, so neither that line nor an error of
// the fetch prints them.
func proxyGit(h hostProxy, stderr io.Writer) *source.Git {
	h.proxy.Notice = proxygit.NewNotice(stderr)
	return &source.Git{Proxy: h.proxy, Fetching: maskQuery, Fetched: func(src, ref, _, commit string, took time.Duration) {
		if len(commit) > 12 {
			commit = commit[:12]
		}
		fetchedLine(stderr, fmt.Sprintf("qory run: fetched %s#%s at %s in %.1fs", exports.URL(src), exports.Value(ref, false), commit, took.Seconds()))
	}}
}

// maskQuery adds the query values of src, a git source's URL, to the run's mask list.
func maskQuery(src string) { secretmask.Default().AddQuery(src) }

// fetchedLine prints line, a fetch line of qory run, on stderr, masked: the compose's
// step, whose lines stderr writes, also writes it to the status descriptor.
func fetchedLine(stderr io.Writer, line string) {
	fmt.Fprintln(stderr, secretmask.Default().Replace(line))
}

// namedGit is how the compose of a harness whose addresses no text shows, n, fetches its
// git sources: through the run's stack proxy h, into folders named by a hash, with a
// line on stderr for each source it fetched, by the source's name, its commit and how
// long the fetch took; see [source.Named].
func namedGit(h hostProxy, stderr io.Writer, n *source.Named) *source.Git {
	h.proxy.Notice = proxygit.NewNotice(stderr)
	return &source.Git{Proxy: h.proxy, Named: n, Fetching: maskQuery, Fetched: func(_, _, name, commit string, took time.Duration) {
		if len(commit) > 12 {
			commit = commit[:12]
		}
		fetchedLine(stderr, fmt.Sprintf("qory run: fetched %s at %s in %.1fs", name, commit, took.Seconds()))
	}}
}

// composeStop is the line of a stop of a compose in a run from Qory Apiary: text, the
// cause alone in a dispatched run, since each member reads it on the run page. It unwraps
// to the compose's error, so [ExitCode] reads its status. code is the end code the run
// closes with, "" for none.
type composeStop struct {
	text string
	code contracts.EndCode
	err  error
}

func (e *composeStop) Error() string { return e.text }
func (e *composeStop) Unwrap() error { return e.err }

// EndCode is code.
func (e *composeStop) EndCode() contracts.EndCode { return e.code }

// stopCompose is the [composeStop] of err with text. Its code is the one err has, that of a
// [*reasonError] or the one [endCodeOf] reads, or else harness_invalid for a mistake in the
// harness: an input error, a collision, and a fetch that got an answer, see
// [proxygit.Answered]. A remote that did not answer, a 407 of the run's stack proxy and an
// error of the machine have no code. When err has a [*runLineError] in it, the stop is one
// too, so stderr prints text as the step's log does.
func stopCompose(text string, err error) error {
	code := endCodeOf(err)
	var reason *reasonError
	if errors.As(err, &reason) {
		code = contracts.EndCode(reason.code)
	}
	if code == "" {
		var fetch *source.FetchError
		status := ExitCode(err)
		if errors.As(err, &fetch) && proxygit.Answered(fetch.Output) && !passwordRefused.MatchString(fetch.Output) ||
			status == ExitInput || status == ExitCollision {
			code = contracts.EndCodeHarnessInvalid
		}
	}
	stop := &composeStop{text, code, err}
	if errors.As(err, new(*runLineError)) {
		return &runLineError{stop}
	}
	return stop
}

// composeCause is the text of err, a compose's error, without the actions in it: a refusal
// is a fix line and the cause on the indented lines after it, see [exports.Refusal], and
// the text of an error may contain the one of an error under it. shown is an error's text as
// the run shows it. An error with no indented line is its cause as it is.
func composeCause(err error, shown func(error) string) string {
	text := shown(err)
	var under []error
	switch u := err.(type) {
	case interface{ Unwrap() error }:
		under = []error{u.Unwrap()}
	case interface{ Unwrap() []error }:
		under = u.Unwrap()
	}
	fix, _, _ := strings.Cut(text, "\n")
	hasFix := true
	for _, e := range under {
		if e == nil {
			continue
		}
		part := shown(e)
		at := strings.Index(text, part)
		if at < 0 || part == "" {
			continue
		}
		// The line of an error that starts with the one under it, or has it after a prefix, is
		// no fix.
		if at < len(fix) {
			hasFix = false
		}
		text = text[:at] + composeCause(e, shown) + text[at+len(part):]
	}
	if !hasFix {
		return text
	}
	return withoutFixes(text)
}

// withoutFixes is text, one refusal or several, without each fix line, an unindented line
// with an indented one after it, and without the indented lines that belong to the fix. The
// first cause line of each refusal loses its indent.
func withoutFixes(text string) string {
	lines := strings.Split(text, "\n")
	var out []string
	first, edits := false, false
	for i, l := range lines {
		indented := strings.HasPrefix(l, "  ")
		// The rows of a module's edits are fixes too, see [compose.Refused].
		edits = edits && strings.HasPrefix(l, "    ")
		switch {
		case edits:
		case strings.HasPrefix(l, "  Or, if you maintain the module, edit them:"):
			edits = true
		case !indented && i+1 < len(lines) && strings.HasPrefix(lines[i+1], "  "):
			first = true
		case indented && fixDetail.MatchString(l):
		case indented && first:
			out, first = append(out, strings.TrimLeft(l, " ")), false
		default:
			out = append(out, l)
		}
	}
	if len(out) == 0 {
		return text
	}
	return strings.Join(out, "\n")
}

// fixDetail matches an indented line of a refusal that belongs to its fix line: another
// fix, or the name that [exports.Fit] shortened in the fix line.
var fixDetail = regexp.MustCompile(`^  (You can also |The full name of \S+ is |The hidden (name|value) is |Use the xn-- form |` +
	`For a worktree, use another folder name: |If the module is in a folder inside the repository, set path)`)

// namedComposeError is err, a compose's error in a run whose harness addresses no text
// shows, n, as the line qory run prints, a [composeStop]. Only a run from a run code has
// such a harness, so each line ends with [codeUsed]: a git source that is not https and a
// ref a repository does not have, each an input error; a git source that could not be
// fetched, a failure of the fetch, with its cause and no output of git; an export whose
// folder its repository does not have and a source.path that is not inside its repository;
// anything else as [hiddenComposeError] prints it. Every address and every path of a
// source's folder is replaced by the source's name, as [source.Named.Hide] replaces them.
// The compose fetched through the run's stack proxy.
func namedComposeError(err error, n *source.Named) error {
	used := func(text string) string { return strings.TrimSuffix(n.Hide(text), ".") + codeUsed }
	var scheme *source.SchemeError
	var gone *source.GoneError
	var fetch *source.FetchError
	var export *source.ExportGoneError
	var path *stack.SourcePathError
	switch {
	case errors.As(err, &scheme):
		name := scheme.Name
		if name == "" {
			// A source the checks of a run given a run key stopped before its resolve, by
			// its name: the file the error has can show the base by its address.
			var ok bool
			if name, ok = n.Of(scheme.URL); !ok {
				name = "a source of " + n.Phrase()
			}
		}
		return &runLineError{stopCompose(used(fmt.Sprintf(textNotHTTPS, "The URL of "+name)), input(err))}
	case errors.As(err, &gone):
		return &runLineError{stopCompose(used(upperFirst(gone.Error())), input(err))}
	case errors.As(err, &fetch):
		if passwordRefused.MatchString(fetch.Output) {
			return &runLineError{stopCompose(used(fmt.Sprintf("The run's stack proxy returned 407 Proxy Authentication Required to the password Forager set for the run, so the fetch of %s failed", fetch.Name)), err)}
		}
		return &runLineError{stopCompose(used(fmt.Sprintf(textFetchFailed, fetch.Name, namedFetchCause(fetch))), err)}
	case errors.As(err, &export):
		return stopCompose(used(upperFirst(export.Error())), err)
	case errors.As(err, &path):
		what := "the base of " + n.Phrase()
		if path.Module != "" {
			what = "the module " + path.Module
		}
		return stopCompose(used(fmt.Sprintf("The path of %s is absolute, the repository's root, or leads out of the repository", what)), err)
	}
	return hiddenComposeError(err, n)
}

// The causes of a compose's stop at a git source of the harness: one that is not https, and
// one whose fetch failed.
const (
	textNotHTTPS    = "%s is not an https URL; qory fetches git sources only over https"
	textFetchFailed = "The fetch of %s through the run's stack proxy failed: %s"
)

// hiddenComposeError is err, a compose's error in a run from a run code whose harness
// addresses no text shows, n: its cause, see [composeCause], after the harness for exit 2,
// and the end of a used code. A cause that has the end already stays as it is, and so does a
// collision that [printCollision] printed. The exit status does not change.
func hiddenComposeError(err error, n *source.Named) error {
	if errors.Is(err, ErrReported) {
		return stopCompose(n.HideError(err).Error(), err)
	}
	cause := composeCause(err, func(e error) string { return n.HideError(e).Error() })
	if strings.HasSuffix(cause, codeUsed) {
		return stopCompose(cause, err)
	}
	if ExitCode(err) == ExitInput {
		return harnessStop(n.Phrase(), cause, err)
	}
	return stopCompose(strings.TrimSuffix(cause, ".")+codeUsed, err)
}

// harnessStop is the [composeStop] of err, an input error in a run from a run code, with
// cause, for harness, the harness as a text shows it.
func harnessStop(harness, cause string, err error) error {
	return stopCompose(harness+": "+strings.TrimSuffix(cause, ".")+codeUsed, err)
}

// passwordRefused matches the lines of two versions of curl, in git's output, for a proxy
// that returned 407 to the tunnel's CONNECT.
var passwordRefused = regexp.MustCompile(`(CONNECT tunnel failed, response|Received HTTP code) 407\b`)

// connectStatus and httpStatus match the status curl writes, in git's output, for a
// response of the proxy to the tunnel's CONNECT, and for a response of the host;
// gitExit matches the error of a git that exited otherwise than 0.
var (
	connectStatus = regexp.MustCompile(`CONNECT tunnel failed, response (\d{3})`)
	httpStatus    = regexp.MustCompile(`returned error: (\d{3})`)
	gitExit       = regexp.MustCompile(`^exit status (\d+)$`)
)

// namedFetchCause is the cause of fetch, a failed fetch of a source whose address no
// text shows, in words that contain no part of git's output, which can contain the URL:
// the status the run's stack proxy or the host returned, the time a git ran past, or
// git's exit status.
func namedFetchCause(fetch *source.FetchError) string {
	text := ""
	if fetch.Err != nil {
		text = fetch.Err.Error()
	}
	if m := connectStatus.FindStringSubmatch(fetch.Output); m != nil {
		if m[1] == "403" {
			return "the stack proxy returned 403, as it does for a host that neither list of stack hosts contains, and for a host of the run configuration's stack_hosts that the gateway's policy denies or has path rules for"
		}
		return "the stack proxy returned " + m[1]
	}
	if m := httpStatus.FindStringSubmatch(fetch.Output); m != nil {
		return "the repository's host returned " + m[1]
	}
	if strings.HasPrefix(text, "git ") && strings.HasSuffix(text, " and was stopped") {
		// The text qory writes, with git's command and the time limit.
		return text
	}
	if m := gitExit.FindStringSubmatch(text); m != nil {
		return "git exited with status " + m[1] + "; qory prints none of git's output, which can contain the address"
	}
	return "qory prints none of git's output, which can contain the address"
}

// namedLines is the writer of the compose step of a harness whose addresses no text
// shows: it writes each whole line to w as [source.Named.Hide] prints it, so no line
// shows an address or a path of a source's folder. flush writes a last line without a
// line break.
type namedLines struct {
	w   io.Writer
	n   *source.Named
	buf []byte
}

// Write keeps p, and writes each line p ends to w, hidden.
func (l *namedLines) Write(p []byte) (int, error) {
	l.buf = append(l.buf, p...)
	for {
		i := bytes.IndexByte(l.buf, '\n')
		if i < 0 {
			return len(p), nil
		}
		line := l.n.Hide(string(l.buf[:i+1]))
		l.buf = l.buf[i+1:]
		if _, err := io.WriteString(l.w, line); err != nil {
			return len(p), err
		}
	}
}

// Terminal is w's terminal, so a [ui.UI] on l colours its text as it would on w.
func (l *namedLines) Terminal() io.Writer {
	if t, ok := l.w.(interface{ Terminal() io.Writer }); ok {
		return t.Terminal()
	}
	return l.w
}

// flush writes a last line without a line break to w, hidden.
func (l *namedLines) flush() {
	if len(l.buf) > 0 {
		io.WriteString(l.w, l.n.Hide(string(l.buf)))
		l.buf = nil
	}
}

// proxyComposeError is err, a compose's error in a run from Qory Apiary, as the line
// qory run prints, a [composeStop]: a git source that is not https and a ref the remote does
// not have, each an input error; a git source that could not be fetched, a failure of the
// fetch; anything else as its cause, see [composeCause]. p is the run's stack proxy, whose
// password no line contains. A run that is not dispatched, a person's through via, has the
// fix in each line too, see [personsComposeError].
func proxyComposeError(err error, p proxygit.Proxy, dispatched bool) error {
	if !dispatched {
		return personsComposeError(err, p)
	}
	var scheme *source.SchemeError
	var gone *source.GoneError
	var fetch *source.FetchError
	switch {
	case errors.As(err, &scheme):
		at := exports.URL(scheme.URL)
		if scheme.File != "" {
			at += " in " + scheme.File
		}
		return &runLineError{stopCompose(fmt.Sprintf(textNotHTTPS, at), input(err))}
	case errors.As(err, &gone):
		return &runLineError{stopCompose(fmt.Sprintf("%s has no branch or tag %s", exports.URL(gone.URL), exports.Value(gone.Ref, false)), input(err))}
	case errors.As(err, &fetch):
		at := exports.URL(fetch.URL) + " at " + exports.Value(fetch.Ref, false)
		cause := exports.HideURLError(fetchLine(fetch, p)).Error()
		return &runLineError{stopCompose(fmt.Sprintf(textFetchFailed, at, integration.Printable(cause)), err)}
	case errors.Is(err, ErrReported):
		return stopCompose(err.Error(), err)
	}
	return stopCompose(composeCause(err, error.Error), err)
}

// personsComposeError is [proxyComposeError] for the person who started the run: each line
// has the fix and the cause, and the end code is the same.
func personsComposeError(err error, p proxygit.Proxy) error {
	var scheme *source.SchemeError
	var gone *source.GoneError
	var fetch *source.FetchError
	switch {
	case errors.As(err, &scheme):
		return &runLineError{stopCompose(scheme.Error(), input(err))}
	case errors.As(err, &gone):
		cause := fmt.Errorf("%s has no branch or tag %s", exports.URL(gone.URL), exports.Value(gone.Ref, false))
		return &runLineError{stopCompose(checkSource(gone.URL, gone.Ref, cause), input(err))}
	case errors.As(err, &fetch):
		return &runLineError{stopCompose(checkSource(fetch.URL, fetch.Ref, fetchLine(fetch, p)), err)}
	}
	return stopCompose(err.Error(), err)
}

// checkSource is the line for a git source, src at ref, that the fetch through the run's
// stack proxy could not fetch, with cause, git's line or what the remote lacks, made
// printable with every URL's password and every secret hidden.
func checkSource(src, ref string, cause error) string {
	host := "its host"
	if u, err := url.Parse(src); err == nil && u.Hostname() != "" {
		host = integration.Printable(exports.Value(u.Hostname(), false))
	}
	return fmt.Sprintf("check that %s has the branch, tag or commit %s and that gateway.stack_hosts in the gateway's forager.yaml or the run configuration's stack_hosts lists %s, and, for a private repository, that the run configuration has a harness credential whose hosts and paths include the repository. The fetch through the run's stack proxy failed: %s",
		exports.URL(src), exports.Value(ref, false), host, integration.Printable(exports.HideURLError(cause).Error()))
}

// fetchLine is the first line of git's output of fetch, or its error when git wrote none,
// with the password of p, the run's stack proxy, hidden.
func fetchLine(fetch *source.FetchError, p proxygit.Proxy) error {
	line := firstGitLine(fetch.Output)
	if line == "" && fetch.Err != nil {
		line = fetch.Err.Error()
	}
	return errors.New(proxygit.Hide(line, &p))
}

// firstGitLine is the first line of git's output with text in it, trimmed.
func firstGitLine(out string) string {
	for _, line := range strings.Split(out, "\n") {
		if line = strings.TrimSpace(line); line != "" {
			return line
		}
	}
	return ""
}
