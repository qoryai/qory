package prebuild

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The files in testdata are what @devcontainers/cli 0.89.0 wrote on its standard
// error, run with node behind a container with no network, with the kernel's release
// replaced by "linux 6.12.0 arm64." and the host of a failed fetch by
// features.example.com:
//
//   - devcontainer-read-configuration-user.jsonl: read-configuration as a user with no
//     passwd entry, which exits 1;
//   - devcontainer-read-configuration-feature.jsonl: read-configuration of an image with
//     a feature at a registry it cannot reach, which exits 1;
//   - devcontainer-build.jsonl: a build of a Dockerfile, which succeeds, with a docker
//     that prints a build's lines; devcontainer-build.txt is the same build's log with
//     --log-format text, with the times and the folder of the JSON run.
//
// These were written by @devcontainers/cli 0.89.0 build, run as qory runs it, with
// Docker Engine 29.8.2 and buildx 0.37.2 on the docker driver, from a base image the
// engine had, so nothing was pulled. buildx's output was not a terminal, so it wrote its
// progress as plain lines. The folders, the image names, the node version and the
// kernel are replaced:
//
//   - devcontainer-build-run-failed.jsonl: a Dockerfile whose RUN step exits 1;
//   - devcontainer-build-copy-missing.jsonl: a Dockerfile that copies a file the
//     context does not have.

// fixture is the file name in testdata.
func fixture(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// logOf writes data to a [cliLog] in writes of size bytes, and returns it and what it
// wrote to its log.
func logOf(t *testing.T, data []byte, size int) (*cliLog, string) {
	t.Helper()
	var out bytes.Buffer
	c := &cliLog{log: &out}
	for len(data) > 0 {
		n := min(size, len(data))
		if _, err := c.Write(data[:n]); err != nil {
			t.Fatal(err)
		}
		data = data[n:]
	}
	if err := c.flush(); err != nil {
		t.Fatal(err)
	}
	return c, out.String()
}

// TestCLILogKeepsTheErrorReadConfigurationStopsWith is the failure line of
// read-configuration that stops at the user name: the debug event with the error, not
// the version line, which is all the text log at info has.
func TestCLILogKeepsTheErrorReadConfigurationStopsWith(t *testing.T) {
	c, log := logOf(t, fixture(t, "devcontainer-read-configuration-user.jsonl"), 4096)
	if got := c.String(); got != "Command failed: id -u -n" {
		t.Errorf("the failure line is %q", got)
	}
	want := "[2026-12-05T00:40:53.069Z] @devcontainers/cli 0.89.0. Node.js v24.22.3. linux 6.12.0 arm64.\n"
	if log != want {
		t.Errorf("the log is %q, want %q", log, want)
	}
	f := &failed{what: "devcontainer read-configuration", code: 1, last: c.String()}
	if f.Error() != "devcontainer read-configuration exited with status 1: Command failed: id -u -n" {
		t.Errorf("the error is %q", f.Error())
	}
}

// TestCLILogKeepsTheFirstLineOfAnError is the failure line of an error with a stack: its
// first line, and not node's warning, which comes before it on standard error and is the
// last line written to the log, as the error is a text event of level debug.
func TestCLILogKeepsTheFirstLineOfAnError(t *testing.T) {
	data := fixture(t, "devcontainer-read-configuration-feature.jsonl")
	c, log := logOf(t, data, 1)
	if got := c.String(); got != "Error: getaddrinfo EAI_AGAIN registry.example" {
		t.Errorf("the failure line is %q", got)
	}
	if !strings.HasSuffix(log, "(Use `node --trace-deprecation ...` to show where the warning was created)\n") ||
		!strings.Contains(log, "] Resolving Feature dependencies for 'registry.example/acme/features/tool:1'...\n") ||
		strings.Contains(log, "manifest url") || strings.Contains(log, "EAI_AGAIN") {
		t.Errorf("the log is\n%s", log)
	}
}

// TestCLILogSkipsNodesWarnings is a log whose last lines are node's deprecation warning,
// after a text event and a plain line: the failure line is the plain line, and the log
// has the warning.
func TestCLILogSkipsNodesWarnings(t *testing.T) {
	const warning = "(node:42) [DEP0040] DeprecationWarning: The `punycode` module is deprecated.\n(Use `node --trace-deprecation ...` to show where the warning was created)\n"
	data := `{"type":"text","level":3,"timestamp":1764895253069,"text":"Resolving features"}` + "\nError: the build stopped\n" + warning
	c, log := logOf(t, []byte(data), 5)
	if got := c.String(); got != "Error: the build stopped" {
		t.Errorf("the failure line is %q", got)
	}
	if !strings.HasSuffix(log, warning) {
		t.Errorf("the log is\n%s", log)
	}
	c, _ = logOf(t, []byte(`{"type":"text","level":3,"timestamp":1764895253069,"text":"Resolving features"}`+"\n"+warning), 5)
	if got := c.String(); got != "Resolving features" {
		t.Errorf("with a warning alone after the text, the failure line is %q", got)
	}
}

// TestCLILogWritesTheTextLog is the log of a successful build: the lines --log-format
// text writes. The two differ only where docker's output is: the text log ends each of
// its lines with \r\n and adds a blank line after them, and the JSON log has the lines
// as docker wrote them.
func TestCLILogWritesTheTextLog(t *testing.T) {
	data := fixture(t, "devcontainer-build.jsonl")
	text := string(fixture(t, "devcontainer-build.txt"))
	for _, size := range []int{1, 7, 1 << 20} {
		c, log := logOf(t, data, size)
		if got, want := strings.TrimRight(log, "\n"), strings.TrimRight(strings.ReplaceAll(text, "\r", ""), "\n"); got != want {
			t.Errorf("in writes of %d bytes the log is\n%s\nwant\n%s", size, got, want)
		}
		// Had the build failed, its line would be the last text event: the build went
		// on after the event of level error.
		if got := c.String(); got != "No user features to update" {
			t.Errorf("the failure line is %q", got)
		}
	}
}

// TestCLILogLeavesOutAnErrorTheBuildWentOnFrom is the failed fetch of the control
// manifest, as the build of devcontainer-build.jsonl writes it at level error: the
// failure line while no event of level info or higher comes after it, with stop and
// debug events after it; not once a start, raw or text event of level info comes after
// it, when the line is the last text event before the error's; and not when a later
// event of level error comes after it.
func TestCLILogLeavesOutAnErrorTheBuildWentOnFrom(t *testing.T) {
	const manifest = "Failed to fetch control manifest: getaddrinfo EAI_AGAIN features.example.com"
	var head []string
	for l := range strings.Lines(string(fixture(t, "devcontainer-build.jsonl"))) {
		head = append(head, l)
		if strings.Contains(l, manifest) {
			break
		}
	}
	data := strings.Join(head, "")
	if !strings.Contains(data, `"level":5`) {
		t.Fatal("the fixture has no event of level error")
	}
	debug := `{"type":"text","level":1,"timestamp":2,"text":"workspace root: /ws"}` + "\n" +
		`{"type":"stop","level":3,"timestamp":2,"text":"Run: docker inspect"}` + "\n"
	for _, c := range []struct {
		name, after, want string
	}{
		{"nothing after it", "", manifest},
		{"debug and stop events after it", debug, manifest},
		{"a start event", debug + `{"type":"start","level":3,"timestamp":3,"text":"Run: docker build"}` + "\n", "workspace root: /ws"},
		{"a raw event", `{"type":"raw","level":3,"timestamp":3,"text":"#1 building\n"}` + "\n", "29.0.0"},
		{"a text event", `{"type":"text","level":3,"timestamp":3,"text":"Resolving"}` + "\n", "Resolving"},
		{"a later error", `{"type":"text","level":3,"timestamp":3,"text":"Resolving"}` + "\n" + `{"type":"text","level":5,"timestamp":4,"text":"Error: no space left on device"}` + "\n", "Error: no space left on device"},
	} {
		got, _ := logOf(t, []byte(data+c.after), 4096)
		if got.String() != c.want {
			t.Errorf("%s: the failure line is %q, want %q", c.name, got.String(), c.want)
		}
	}
}

// TestCLILogKeepsALaterLineThatIsNotAnEvent is node's crash after the version line, as
// lines that are not events: the failure line is the last of them. After an event of
// level error, the error stays the failure line until an event of level info or higher
// comes after it; then the crash's last line is.
func TestCLILogKeepsALaterLineThatIsNotAnEvent(t *testing.T) {
	const (
		version  = `{"type":"text","level":3,"timestamp":1,"text":"@devcontainers/cli 0.89.0. Node.js v24.22.3. linux 6.12.0 arm64."}` + "\n"
		crash    = "\n<--- Last few GCs --->\n\nFATAL ERROR: Reached heap limit Allocation failed - JavaScript heap out of memory\n"
		fatal    = "FATAL ERROR: Reached heap limit Allocation failed - JavaScript heap out of memory"
		manifest = `{"type":"text","level":5,"timestamp":2,"text":"Failed to fetch control manifest: getaddrinfo EAI_AGAIN features.example.com"}` + "\n"
		start    = `{"type":"start","level":3,"timestamp":3,"text":"Run: docker build"}` + "\n"
	)
	c, _ := logOf(t, []byte(version+crash), 4096)
	f := &failed{what: "devcontainer build", code: 1, last: c.String(), raw: c.rawLine()}
	if want := "devcontainer build exited with status 1: " + fatal; f.Error() != want {
		t.Errorf("the error is %q, want %q", f.Error(), want)
	}
	if f.raw != fatal {
		t.Errorf("the raw line is %q, want %q", f.raw, fatal)
	}
	for _, c := range []struct{ name, data, want string }{
		{"an error, then the crash", version + manifest + crash, "Failed to fetch control manifest: getaddrinfo EAI_AGAIN features.example.com"},
		{"an error, the crash, then a start event", version + manifest + crash + start, fatal},
		{"the crash, then a text event", version + crash + `{"type":"text","level":2,"timestamp":4,"text":"Exit code 1"}` + "\n", "Exit code 1"},
	} {
		got, _ := logOf(t, []byte(c.data), 3)
		if got.String() != c.want {
			t.Errorf("%s: the failure line is %q, want %q", c.name, got.String(), c.want)
		}
	}
}

// TestCLILogPassesOtherLinesOn is a line that is not JSON, JSON that is not an event,
// and an event of a type or shape the command does not write: each goes to the log as
// written, and the last of them is the failure line when no event has a text. A
// progress event and a text event below info go nowhere.
func TestCLILogPassesOtherLinesOn(t *testing.T) {
	other := "plain line\n" +
		`{"outcome":"error","message":"x"}` + "\n" +
		`{"type":"text","level":3}` + "\n" +
		`{"type":"later","level":3,"timestamp":1,"text":"x"}` + "\r\n" +
		"[1,2]\nnull\n\n" +
		`{"type":"text","level":"3","timestamp":1,"text":"x"}` + "\n"
	data := other +
		`{"type":"progress","name":"Running","status":"running"}` + "\n" +
		`{"type":"text","level":2,"timestamp":1,"text":"   "}` + "\n" +
		"last line with no line break"
	c, log := logOf(t, []byte(data), 5)
	if want := other + "last line with no line break"; log != want {
		t.Errorf("the log is %q, want %q", log, want)
	}
	if got := c.String(); got != "last line with no line break" {
		t.Errorf("the failure line is %q", got)
	}
}

// TestCLILogPassesALongLineOn is a line longer than [maxEventLine]: it goes to the log
// whole.
func TestCLILogPassesALongLineOn(t *testing.T) {
	long := strings.Repeat("a", maxEventLine+10) + "\n"
	_, log := logOf(t, []byte(long), 64<<10)
	if log != long {
		t.Errorf("the log has %d bytes, want %d", len(log), len(long))
	}
}

// TestCLILogHidesAProxyPassword is a kept line with a proxy URL with a user and a
// password, and with terminal colours: the failure line has no password and no colour.
func TestCLILogHidesAProxyPassword(t *testing.T) {
	data := `{"type":"text","level":2,"timestamp":1,"text":"\u001b[1m\u001b[31mError: tunneling socket could not be established through http://qory:pr0xy-pa55word@proxy.example.com:3128\u001b[39m\u001b[22m\r\n    at x (node:internal)"}` + "\n"
	c, _ := logOf(t, []byte(data), 4096)
	f := &failed{what: "devcontainer build", code: 1, last: c.String()}
	want := "devcontainer build exited with status 1: Error: tunneling socket could not be established through http://qory:(hidden)@proxy.example.com:3128"
	if f.Error() != want {
		t.Errorf("the error is %q, want %q", f.Error(), want)
	}
}

// TestCLILogReadsTheCauseOfARealFailedBuild reads the logs of two builds that failed in
// the repository's Dockerfile: a RUN step that exited 1, and a COPY of a file the context
// does not have. Each keeps BuildKit's last line, with the cause commands_failed. The
// RUN step's output, which the summary repeats after its time, is never that line.
func TestCLILogReadsTheCauseOfARealFailedBuild(t *testing.T) {
	for name, want := range map[string]string{
		"devcontainer-build-run-failed.jsonl":   `ERROR: failed to build: failed to solve: process "/bin/sh -c echo preparing the shop && exit 1" did not complete successfully: exit code: 1`,
		"devcontainer-build-copy-missing.jsonl": `ERROR: failed to build: failed to solve: failed to compute cache key: failed to calculate checksum of ref zwez0n1ukx90y9207xrdvzj22::pfc0boit5omm4a49sog0idgxe: "/setup.sh": not found`,
	} {
		for _, size := range []int{1, 7, 4096} {
			c, _ := logOf(t, fixture(t, name), size)
			if c.solve != want {
				t.Errorf("%s in writes of %d: kept %q", name, size, c.solve)
			}
			if got := cliCause(&failed{solve: c.solve, feature: c.feature}); got != CauseCommandsFailed {
				t.Errorf("%s: the cause is %q", name, got)
			}
		}
	}
}
