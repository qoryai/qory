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

	"github.com/qoryai/qory/internal/exports"
	"github.com/qoryai/qory/internal/integration"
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

// CAEnv are the variables that name the certificate authorities a program trusts.
var CAEnv = []string{"SSL_CERT_FILE", "SSL_CERT_DIR", "NODE_EXTRA_CA_CERTS", "REQUESTS_CA_BUNDLE", "CURL_CA_BUNDLE"}

// allowed is the entries of env [AllowedEnv] names, in the order of env; a variable env
// sets twice keeps its last value, as a process reads it. Behind a wall, a proxy
// variable's value is as [ProxyValue] has it, so no program gets a proxy's user name or
// password. Elsewhere a proxy variable whose value may carry user information, as
// [carriesUser] has it, holds a secret of the machine's proxy, which the build does not
// pass on. A value left out is left out, and its name is in withheld, once.
func allowed(env []string, walled bool) (out, withheld []string) {
	for _, kv := range env {
		name, value, ok := strings.Cut(kv, "=")
		if !ok || !slices.Contains(AllowedEnv, name) {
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
// printable line in last, and as written in raw.
type failed struct {
	what string
	code int
	last string
	raw  string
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
	group(c)
	err := c.Run()
	if l, ok := tail.(*cliLog); ok {
		if ferr := l.flush(); err == nil {
			err = ferr
		}
	}
	if ctx.Err() != nil {
		endGroup(c, time.Now().Add(grace))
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
		return &failed{what: what, code: ee.ExitCode(), last: tail.String(), raw: tail.rawLine()}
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
		if err := c.line(c.buf); err != nil {
			return len(p), err
		}
		c.buf = nil
	}
	return len(p), nil
}

// flush handles the rest after the last line break.
func (c *cliLog) flush() error {
	if len(c.buf) == 0 {
		return nil
	}
	err := c.line(c.buf)
	c.buf = nil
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
