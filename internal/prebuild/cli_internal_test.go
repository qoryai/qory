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
// first line, and not node's warning, the last line on standard error.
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
		// Had the build failed, the event of level error would be its line, though
		// debug events come after it.
		if got := c.String(); got != "Failed to fetch control manifest: getaddrinfo EAI_AGAIN features.example.com" {
			t.Errorf("the failure line is %q", got)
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
