package prebuild

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/qoryai/forager/wall"

	"github.com/qoryai/qory/internal/exports"
	"github.com/qoryai/qory/internal/integration"
	"github.com/qoryai/qory/internal/procgroup"
)

// AllowedEnv are the variables of this process's environment that reach the programs
// the build runs, the devcontainer command and docker, and through them any build: the
// PATH they are found on, the folders they keep their files in, how docker reaches its
// engine, and the machine's proxies and certificate authorities, [ProxyEnv] and
// [CAEnv]. DOCKER_CONFIG names the original docker configuration, which the build
// reads, and a program gets the build's in its place, [dockerConfig]. No other
// variable reaches them, so no token or secret of the job does: the devcontainer
// command reads GITHUB_TOKEN and DEVCONTAINERS_OCI_AUTH, and a configuration's
// ${localEnv:...} reads any. BUILDX_BUILDER and BUILDX_CONFIG are left out, and the
// build's docker configuration holds no buildx folder, so docker build uses the
// default builder, which keeps the image it builds on the engine. DOCKER_BUILDKIT is
// left out too: the build sets it to 1, [BuildKit], whatever the job's value.
var AllowedEnv = append([]string{
	"PATH", "HOME", "TMPDIR",
	"DOCKER_HOST", "DOCKER_CONFIG", "DOCKER_CONTEXT", "DOCKER_TLS_VERIFY", "DOCKER_CERT_PATH",
}, append(append([]string{}, ProxyEnv...), CAEnv...)...)

// BuildKit is DOCKER_BUILDKIT as every program of the build gets it: docker build
// builds with BuildKit, whose Dockerfile frontend the build checks, whatever the job
// sets.
const BuildKit = "DOCKER_BUILDKIT=1"

// ProxyEnv are the proxy variables, in both cases, as programs read either. Neither
// the devcontainer command nor docker turns one of these variables into a build
// argument or the image's environment, and the lifecycle commands' container gets
// none. docker does turn the proxies of its configuration into both, so the build's
// docker configuration has none: [dockerConfig].
var ProxyEnv = []string{
	"HTTP_PROXY", "HTTPS_PROXY", "NO_PROXY", "ALL_PROXY",
	"http_proxy", "https_proxy", "no_proxy", "all_proxy",
}

// CAEnv are the variables that name the certificate authorities a program trusts:
// Forager's [wall.DefaultCAEnv], and SSL_CERT_DIR, which names a folder and so is not
// among them.
var CAEnv = append([]string{"SSL_CERT_DIR"}, wall.DefaultCAEnv...)

// allowed is the entries of env [AllowedEnv] or ca, the names of [caNames], has, in the
// order of env; a variable env sets twice keeps its last value, as a process reads it.
// Behind a wall, a proxy variable's value is as [ProxyValue] has it, so no program gets a
// proxy's user name or password. Elsewhere a proxy variable whose value may carry user
// information, as [carriesUser] has it, holds a secret of the machine's proxy, which the
// build does not pass on. A value left out is left out, and its name is in withheld, once.
func allowed(env []string, walled bool, ca []string) (out, withheld []string) {
	for _, kv := range env {
		name, value, ok := strings.Cut(kv, "=")
		if !ok || !slices.Contains(AllowedEnv, name) && !slices.Contains(ca, name) {
			continue
		}
		if slices.Contains(ProxyEnv, name) {
			v, ok := ProxyValue(name, value)
			if !ok || !walled && carriesUser(value) {
				if !slices.Contains(withheld, name) {
					withheld = append(withheld, name)
				}
				continue
			}
			kv = name + "=" + v
		}
		out = append(out, kv)
	}
	return out, withheld
}

// ProxyValue is the value of the proxy variable name as a program behind a wall gets
// it: the value without its user information, as [withoutUser] has it. ok is false
// when the program gets none: for a value withoutUser leaves out, and for a NO_PROXY,
// in either case, with an @, which a list of host names does not have.
func ProxyValue(name, value string) (string, bool) {
	if strings.EqualFold(name, "NO_PROXY") && carriesUser(value) {
		return "", false
	}
	return withoutUser(value)
}

// withoutUser is a proxy value without its user information, user@ or user:password@:
// a value with no @ as it is, and one with an @ as the URL it reads as, with no user.
// ok is false when the value with an @ does not read as a URL with a user, or still
// has an @ without it, as a path or a password holding a / that is not encoded leaves
// one: a program may still read the user information there.
func withoutUser(value string) (string, bool) {
	if !carriesUser(value) {
		return value, true
	}
	u, err := url.Parse(value)
	if err != nil || u.User == nil || u.Host == "" {
		return "", false
	}
	u.User = nil
	if out := u.String(); !carriesUser(out) {
		return out, true
	}
	return "", false
}

// carriesUser reports whether a proxy value may carry user information, user@ or
// user:password@: whether it holds an @ anywhere. Reading the URL's authority would
// miss what a program still reads as one, such as http:/user:pw@proxy:3128, or a
// password holding a / that is not encoded.
func carriesUser(value string) bool {
	return strings.Contains(value, "@")
}

// grace is how long a program stopped by its context has between SIGTERM and SIGKILL;
// a test shortens it.
var grace = 10 * time.Second

// cleanWait bounds each docker command that removes what the build made, which runs
// after the build's context ended too.
var cleanWait = 2 * time.Minute

// engine runs the programs of a build: each with the environment env alone, in a new
// process group that the context's end stops, and what each writes on its standard
// error to log.
type engine struct {
	env []string
	log io.Writer
}

// errNoCommand is the error of a command, name, that the engine's PATH does not have.
func errNoCommand(name string) error {
	return fmt.Errorf("no %s command on the PATH", name)
}

// lookPath is the program name as run starts it: name when it contains a path
// separator, else the first executable regular file of that name in an absolute entry
// of the PATH of env, the programs' environment, not of this process's. ok is false
// when no entry contains one.
func (e engine) lookPath(name string) (string, bool) {
	if strings.ContainsRune(name, os.PathSeparator) {
		return name, true
	}
	path := ""
	for _, kv := range e.env {
		if v, ok := strings.CutPrefix(kv, "PATH="); ok {
			path = v
		}
	}
	for _, dir := range filepath.SplitList(path) {
		if !filepath.IsAbs(dir) {
			continue
		}
		p := filepath.Join(dir, name)
		if info, err := os.Stat(p); err == nil && info.Mode().IsRegular() && info.Mode().Perm()&0o111 != 0 {
			return p, true
		}
	}
	return "", false
}

// failed is a program that did not succeed: its name and first argument, then the
// status it exited with and the last line it wrote on its standard error, cut to one
// printable line in last, and as written in raw. For the devcontainer command, solve is
// the last line of BuildKit or docker in its log that says why the build or a pull
// failed, as [failureLine] has it, "" for none, and feature the cause of a feature the
// command could not fetch, as [cliLog] reads it, "" for none.
type failed struct {
	what    string
	code    int
	last    string
	raw     string
	solve   string
	feature Cause
}

// Error names the program, its status and its last line.
func (f *failed) Error() string {
	if f.last == "" {
		return fmt.Sprintf("%s exited with status %d", f.what, f.code)
	}
	return fmt.Sprintf("%s exited with status %d: %s", f.what, f.code, f.last)
}

// run runs name with args, stdin as its standard input and stdout as its standard
// output. Its standard error goes to the engine's log, the devcontainer command's as
// [cliLog] writes it. When ctx ends, the program's group gets SIGTERM, and SIGKILL
// [grace] later; run then returns ctx's error.
func (e engine) run(ctx context.Context, stdin io.Reader, stdout io.Writer, name string, args ...string) error {
	path, ok := e.lookPath(name)
	if !ok {
		return errNoCommand(name)
	}
	c := exec.CommandContext(ctx, path, args...)
	c.Env = append([]string{}, e.env...)
	c.Stdin = stdin
	c.Stdout = stdout
	var tail stderrTail = &lastLine{}
	switch {
	case name == "devcontainer":
		tail = &cliLog{log: e.log}
		c.Stderr = tail
	case e.log != nil:
		c.Stderr = io.MultiWriter(e.log, tail)
	default:
		c.Stderr = tail
	}
	c.WaitDelay = grace
	procgroup.Set(c)
	err := c.Run()
	if l, ok := tail.(*cliLog); ok {
		if ferr := l.flush(); err == nil {
			err = ferr
		}
	}
	if ctx.Err() != nil {
		procgroup.End(c, time.Now().Add(grace))
		return ctx.Err()
	}
	if err == nil {
		return nil
	}
	what := name
	if len(args) > 0 {
		what += " " + args[0]
	}
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		f := &failed{what: what, code: ee.ExitCode(), last: tail.String(), raw: tail.rawLine()}
		if l, ok := tail.(*cliLog); ok {
			f.solve, f.feature = l.solve, l.feature
		}
		return f
	}
	if errors.Is(err, exec.ErrNotFound) {
		return fmt.Errorf("no %s command on the PATH", name)
	}
	return fmt.Errorf("%s could not start: %s", what, integration.Printable(exports.HideError(err).Error()))
}

// output runs a program as [engine.run] does and returns its standard output.
func (e engine) output(ctx context.Context, name string, args ...string) ([]byte, error) {
	var out bytes.Buffer
	err := e.run(ctx, nil, &out, name, args...)
	return out.Bytes(), err
}

// clean runs a docker command that removes what the build made, within [cleanWait],
// whether or not ctx has ended. Its failure is left out: there is nothing left to do.
func (e engine) clean(ctx context.Context, args ...string) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), cleanWait)
	defer cancel()
	e.log = nil
	_ = e.run(ctx, nil, nil, "docker", args...)
}

// stderrTail is what run keeps of a program's standard error for its failure:
// [lastLine], or [cliLog] for the devcontainer command.
type stderrTail interface {
	io.Writer
	// String is the failure line, cut to one printable line.
	String() string
	// rawLine is the failure line as the program wrote it.
	rawLine() string
}

// maxEventLine is the most bytes of a line without a line break that [cliLog] holds;
// it writes a longer one to its log unchanged.
const maxEventLine = 1 << 20

// levelInfo and levelError are the devcontainer command's log levels info and error.
const (
	levelInfo  = 3
	levelError = 5
)

// escapes are the terminal control sequences the devcontainer command removes from
// its text log: spec-utils/log.ts, terminalEscapeSequences.
var escapes = regexp.MustCompile("(\u009b|\x1b\\[)[0-?]*[ -/]*[@-~]")

// cliLog is the standard error of the devcontainer command run with --log-format json:
// one event per line, as @devcontainers/cli 0.89.0 writes them (spec-utils/log.ts). It
// writes to log what --log-format text writes at the default level, info: each text,
// raw and start event of level info or higher, as "[<UTC time>] <text>", "Start: "
// before a start event's text. It writes no stop or progress event, and no event below
// info. A line that is not one of these events goes to log unchanged.
//
// It keeps in solve BuildKit's or docker's last line of why the build or a pull failed:
// a line of a raw event, the output of a program the command runs, that [failureLine]
// reports, or the first line of a text event that starts "Error response from daemon: ".
// It takes none from another event, whose text may hold what a registry answered, nor
// from a line that is not an event. A raw event is a chunk of the program's output,
// which may end inside a line: the rest of that line comes in the next raw event, also
// after other events. A line longer than [maxPart], or the rest of a line it cut at
// [maxEventLine], is read from its next line break, so no line is read without its
// start.
//
// For the failure line it keeps the text of the last event of level error or higher
// after which the command wrote no text, raw or start event of level info or higher,
// else the newer of the last text event of a lower level and the last line that is not
// an event, as [lastLine] keeps it. build writes a failed fetch of its control manifest
// at level error and goes on, so the events after it leave that error out. A command
// such as read-configuration writes the error it stops with as a text event of level
// debug, which the text log at info leaves out. node writes a crash, such as "FATAL
// ERROR: ... heap limit", or an uncaught exception's stack, as lines that are not
// events, after the text events, the version line among them. node's warnings, lines
// that start "(node:" or "(Use `node --trace-", are never the failure line.
type cliLog struct {
	log  io.Writer
	buf  []byte
	err  string
	text string
	// plain says the last line that is not an event, in rest, came after the kept text.
	plain bool
	rest  lastLine
	// solve is the last line [failureLine] reports, and part the start of a line that a
	// raw event ended inside. skip says the raw events are inside a line whose start is
	// lost: they are read from the next line break.
	solve, part string
	skip        bool
	// fetched is the cause of the last feature the command could not fetch, and feature
	// that cause once the command stopped at a feature it could not process, as
	// [cliLog.keepFeature] reads them. Of solve and feature, the one the log has last is
	// set, and the other is "": the command stopped at that one.
	fetched, feature Cause
	// refused says the command's last status of a registry's answer was 401 or 403.
	refused bool
}

// maxPart is the most bytes of a line that [cliLog] keeps across raw events.
const maxPart = 64 << 10

// keepRaw keeps in solve each line of text, a raw event's, that [failureLine] reports,
// without its terminal control sequences and the spaces around it. text goes on from
// part, and its last line, when it has no line break, waits in part for the next raw
// event; one longer than [maxPart] sets skip.
func (c *cliLog) keepRaw(text string) {
	text = escapes.ReplaceAllString(text, "")
	if c.skip {
		i := strings.IndexByte(text, '\n')
		if i < 0 {
			return
		}
		text, c.skip = text[i+1:], false
	}
	text, c.part = c.part+text, ""
	if i := strings.LastIndexByte(text, '\n'); i < len(text)-1 {
		if part := text[i+1:]; len(part) <= maxPart {
			c.part = part
		} else {
			c.skip = true
		}
		text = text[:i+1]
	}
	for l := range strings.Lines(text) {
		if l = strings.TrimSpace(l); failureLine(l) {
			c.solve, c.feature = l, ""
		}
	}
}

// The devcontainer command's text events of a feature it could not fetch or process,
// in @devcontainers/cli 0.89.0: the registry's answer to a request for the feature's
// manifest or blob that did not succeed, after the line; a request with no answer; and
// the error it stops with, also for a feature another one depends on.
var (
	featureNotFetched = regexp.MustCompile(`^Did not fetch target with expected mimetype '[^'\n]*': `)
	featureNoAnswer   = regexp.MustCompile(`^Request '[^'\n]*' failed$`)
	featureStopped    = regexp.MustCompile(`^(?:Error: )?ERR: Feature '[^'\n]*' could not be processed\.`)
	// featureStatus is the status of the registry's answer, as the command writes it
	// before the first ": ": `[httpOci] 404 (NoAuth): <url>`, or `[httpOci] 401 on
	// reattempt after auth: <url>` for an answer to the token it got.
	featureStatus = regexp.MustCompile(`^\[httpOci\] ([0-9]{3})(?: \((?:Cached|NoAuth)\)| on reattempt after auth): `)
)

// featureCodes are the codes of a registry's answer, as the OCI distribution
// specification has them, for a feature the configuration names that its registry does
// not have or denies.
var featureCodes = []string{"MANIFEST_UNKNOWN", "NAME_UNKNOWN", "DENIED", "UNAUTHORIZED"}

// keepFeature reads text, a text event's, for a feature the command could not fetch:
// the registry's answer after [featureNotFetched] is [CauseCommandsFailed] when its
// errors have one of [featureCodes] and none is TOOMANYREQUESTS, and
// [CausePlatformFailed] otherwise, as is a request with no answer. The cause of the last
// one goes to feature when the command stops at a feature it could not process,
// [featureStopped]; with none read, the cause is [CausePlatformFailed]. Only the
// command's words start these events, so the answer, which the registry writes, is
// read only for its codes. A status of 401 or 403 that the command writes for the answer,
// [featureStatus], is a registry that refused the configuration's feature or the token
// for it: [CauseCommandsFailed], whatever the answer's body says. Each such status
// starts a new request, so it clears the cause of the fetch before it.
func (c *cliLog) keepFeature(text string) {
	first, _, _ := strings.Cut(text, "\n")
	switch {
	case featureStatus.MatchString(first):
		status := featureStatus.FindStringSubmatch(first)[1]
		c.refused, c.fetched = status == "401" || status == "403", ""
	case featureNotFetched.MatchString(text):
		c.fetched = registryCause(text[len(featureNotFetched.FindString(text)):])
		if c.refused {
			c.fetched = CauseCommandsFailed
		}
	case featureNoAnswer.MatchString(strings.TrimSpace(first)):
		c.fetched = CausePlatformFailed
	case featureStopped.MatchString(first):
		c.feature, c.solve = c.fetched, ""
		if c.feature == "" {
			c.feature = CausePlatformFailed
		}
	}
}

// registryCause is the cause of body, a registry's answer that did not succeed: see
// [cliLog.keepFeature].
func registryCause(body string) Cause {
	var answer struct {
		Errors []struct {
			Code string `json:"code"`
		} `json:"errors"`
	}
	if json.Unmarshal([]byte(strings.TrimSpace(body)), &answer) != nil {
		return CausePlatformFailed
	}
	cause := CausePlatformFailed
	for _, e := range answer.Errors {
		switch {
		case e.Code == "TOOMANYREQUESTS":
			return CausePlatformFailed
		case slices.Contains(featureCodes, e.Code):
			cause = CauseCommandsFailed
		}
	}
	return cause
}

// daemonPrefix starts docker's line of an error of its engine.
const daemonPrefix = "Error response from daemon: "

// keepDaemon keeps in solve the first line of text, a text event's, when it is docker's
// line of an error of its engine, [daemonPrefix].
func (c *cliLog) keepDaemon(text string) {
	first, _, _ := strings.Cut(escapes.ReplaceAllString(text, ""), "\n")
	if first = strings.TrimRight(first, " \t\r"); strings.HasPrefix(first, daemonPrefix) {
		c.solve, c.feature = first, ""
	}
}

// nodeWarning reports whether l is a line of a warning node writes to standard error:
// "(node:<pid>) ..." and the hint after it, "(Use `node --trace-...".
func nodeWarning(l []byte) bool {
	t := bytes.TrimSpace(l)
	return bytes.HasPrefix(t, []byte("(node:")) || bytes.HasPrefix(t, []byte("(Use `node --trace-"))
}

// event is a line of the devcontainer command's JSON log.
type event struct {
	Type      string  `json:"type"`
	Level     *int    `json:"level"`
	Timestamp *int64  `json:"timestamp"`
	Text      *string `json:"text"`
}

// Write handles each complete line of p, and keeps the rest for the next write.
func (c *cliLog) Write(p []byte) (int, error) {
	c.buf = append(c.buf, p...)
	for {
		i := bytes.IndexByte(c.buf, '\n')
		if i < 0 {
			break
		}
		if err := c.line(c.buf[:i+1]); err != nil {
			return len(p), err
		}
		c.buf = c.buf[i+1:]
	}
	if len(c.buf) > maxEventLine {
		// The event is cut: a raw event's rest is read from its next line break.
		c.part, c.skip = "", true
		if err := c.line(c.buf); err != nil {
			return len(p), err
		}
		c.buf = nil
	}
	return len(p), nil
}

// flush handles the rest after the last line break.
func (c *cliLog) flush() error {
	var err error
	if len(c.buf) > 0 {
		err = c.line(c.buf)
		c.buf = nil
	}
	if c.part != "" {
		c.keepRaw("\n")
	}
	return err
}

// line writes one line, with its line break if it has one, to log, and keeps the
// failure line's text.
func (c *cliLog) line(l []byte) error {
	var e event
	if json.Unmarshal(bytes.TrimRight(l, "\r\n"), &e) != nil || !e.known() {
		// node's warnings, such as a deprecation, are never the failure line.
		if nodeWarning(l) {
			return c.write(l)
		}
		_, _ = c.rest.Write(l)
		if len(bytes.TrimSpace(l)) > 0 {
			c.plain = true
		}
		return c.write(l)
	}
	if e.Type == "progress" {
		return nil
	}
	text := escapes.ReplaceAllString(*e.Text, "")
	switch e.Type {
	case "raw":
		c.keepRaw(text)
	case "text":
		c.keepDaemon(text)
		c.keepFeature(text)
	}
	if strings.TrimSpace(text) != "" {
		if *e.Level >= levelError {
			c.err, c.plain = text, false
		} else {
			if *e.Level >= levelInfo && e.Type != "stop" {
				c.err = ""
			}
			if e.Type == "text" {
				c.text, c.plain = text, false
			}
		}
	}
	if *e.Level < levelInfo || e.Type == "stop" {
		return nil
	}
	prefix := ""
	if e.Type == "start" {
		prefix = "Start: "
	}
	if t, ok := strings.CutSuffix(text, "\n"); ok {
		text = strings.TrimSuffix(t, "\r")
	}
	stamp := time.UnixMilli(*e.Timestamp).UTC().Format("2006-01-02T15:04:05.000Z")
	return c.write([]byte("[" + stamp + "] " + prefix + text + "\n"))
}

// known reports whether e is an event the devcontainer command writes: progress, or
// text, raw, start or stop with a level, a time and a text.
func (e event) known() bool {
	switch e.Type {
	case "progress":
		return true
	case "text", "raw", "start", "stop":
		return e.Level != nil && e.Timestamp != nil && e.Text != nil
	}
	return false
}

// write writes p to log, when there is one.
func (c *cliLog) write(p []byte) error {
	if c.log == nil {
		return nil
	}
	_, err := c.log.Write(p)
	return err
}

// kept is the first line of the kept text that holds more than spaces, without the
// spaces around it; "" when there is none, or when a line that is not an event came
// after the kept text of a lower level than error.
func (c *cliLog) kept() string {
	text := c.err
	if text == "" && !c.plain {
		text = c.text
	}
	for l := range strings.Lines(text) {
		if l = strings.TrimSpace(l); l != "" {
			return l
		}
	}
	return ""
}

// String is the failure line, cut to one printable line, with its secrets hidden as
// [lastLine.String] hides them.
func (c *cliLog) String() string {
	if l := c.kept(); l != "" {
		return integration.Printable(hidden(l))
	}
	return c.rest.String()
}

// rawLine is the failure line before it is cut.
func (c *cliLog) rawLine() string {
	if l := c.kept(); l != "" {
		return l
	}
	return c.rest.rawLine()
}

// lastLine keeps the last line written to it that holds more than spaces, cut to one
// printable line.
type lastLine struct {
	buf       []byte
	last, raw string
}

// Write keeps p's last complete line, and the rest for the next write.
func (l *lastLine) Write(p []byte) (int, error) {
	l.buf = append(l.buf, p...)
	for {
		i := bytes.IndexByte(l.buf, '\n')
		if i < 0 {
			break
		}
		if line := strings.TrimSpace(string(l.buf[:i])); line != "" {
			l.last, l.raw = line, strings.TrimSuffix(string(l.buf[:i]), "\r")
		}
		l.buf = l.buf[i+1:]
	}
	if len(l.buf) > 64<<10 {
		l.buf = l.buf[len(l.buf)-64<<10:]
	}
	return len(p), nil
}

// String is the last line, the rest after the last newline when it holds more than
// spaces.
func (l *lastLine) String() string {
	if line := strings.TrimSpace(string(l.buf)); line != "" {
		return integration.Printable(hidden(line))
	}
	return integration.Printable(hidden(l.last))
}

// rawLine is the last line as the program wrote it, of at most 64 KiB, with no cut:
// what a program's error is matched against.
func (l *lastLine) rawLine() string {
	if strings.TrimSpace(string(l.buf)) != "" {
		return string(l.buf)
	}
	return l.raw
}

// hidden is a line a program wrote with a URL's password as (hidden) and each word with
// an access key secret or a run key as Forager's value phrase, as [exports.HideURLs] and
// [exports.HideValues] print them.
func hidden(line string) string {
	return exports.HideValues(exports.HideURLs(line))
}
