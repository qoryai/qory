package prebuild

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
)

// The lines of BuildKit and docker below are in the wording of BuildKit 0.2x, buildx
// 0.2x and Docker Engine 27 to 29, with the registry's host replaced by
// registry.example; none of them was captured from a run.
const (
	lineStepExited    = `ERROR: failed to solve: process "/bin/sh -c make deps" did not complete successfully: exit code: 2`
	lineStepExitedNew = `ERROR: failed to build: failed to solve: process "/bin/sh -c make deps" did not complete successfully: exit code: 2`
	lineNotFound      = `ERROR: failed to solve: registry.example/acme/base:9: failed to resolve source metadata for registry.example/acme/base:9: registry.example/acme/base:9: not found`
	lineCopyNotFound  = `ERROR: failed to solve: failed to compute cache key: failed to calculate checksum of ref 4b1c::x1: "/setup.sh": not found`
	lineDenied        = `ERROR: failed to solve: registry.example/acme/private:1: failed to resolve source metadata for registry.example/acme/private:1: pull access denied, repository does not exist or may require authorization: server message: insufficient_scope: authorization failed`
	lineUnauthorized  = `ERROR: failed to solve: registry.example/acme/private:1: failed to resolve source metadata for registry.example/acme/private:1: failed to authorize: failed to fetch oauth token: unexpected status from GET request to https://registry.example/token: 401 Unauthorized`
	lineUnreachable   = `ERROR: failed to solve: registry.example/acme/base:1: failed to resolve source metadata for registry.example/acme/base:1: failed to do request: Head "https://registry.example/v2/acme/base/manifests/1": dial tcp: lookup registry.example on 127.0.0.11:53: no such host`
	lineTLS           = `ERROR: failed to solve: registry.example/acme/base:1: failed to resolve source metadata for registry.example/acme/base:1: failed to do request: Head "https://registry.example/v2/acme/base/manifests/1": tls: failed to verify certificate: x509: certificate signed by unknown authority`
	lineRateLimited   = `ERROR: failed to solve: debian:12: failed to resolve source metadata for docker.io/library/debian:12: failed to copy: httpReadSeeker: failed open: unexpected status code https://registry-1.docker.io/v2/library/debian/manifests/12: 429 Too Many Requests - Server message: toomanyrequests: You have reached your pull rate limit.`
	lineEngine        = `ERROR: failed to solve: failed to read dockerfile: open /var/lib/docker/tmp/buildkit-mount1/Dockerfile: no space left on device`
	linePullDenied    = `Error response from daemon: pull access denied for registry.example/acme/private, repository does not exist or may require 'docker login': denied: requested access to the resource is denied`
	linePullMissing   = `Error response from daemon: manifest for registry.example/acme/base:9 not found: manifest unknown: manifest unknown`
	linePullTimeout   = `Error response from daemon: Get "https://registry.example/v2/": net/http: request canceled while waiting for connection (Client.Timeout exceeded while awaiting headers)`
)

// TestFailureCause reads the cause of each line: a RUN step that exited, and an image
// or a file its registry or the context does not have or denies, are the
// configuration's; an unreachable registry, TLS, a rate limit, the engine and no line
// are qory's side.
func TestFailureCause(t *testing.T) {
	for line, want := range map[string]Cause{
		lineStepExited:    CauseCommandsFailed,
		lineStepExitedNew: CauseCommandsFailed,
		lineNotFound:      CauseCommandsFailed,
		lineCopyNotFound:  CauseCommandsFailed,
		lineDenied:        CauseCommandsFailed,
		lineUnauthorized:  CauseCommandsFailed,
		linePullDenied:    CauseCommandsFailed,
		linePullMissing:   CauseCommandsFailed,
		lineUnreachable:   CausePlatformFailed,
		lineTLS:           CausePlatformFailed,
		lineRateLimited:   CausePlatformFailed,
		lineEngine:        CausePlatformFailed,
		linePullTimeout:   CausePlatformFailed,
		"":                CausePlatformFailed,
		// The engine's store, which finds nothing it keeps: never the repository's.
		`ERROR: failed to solve: failed to prepare extraction snapshot "extract-1": parent snapshot sha256:0a1b does not exist: not found`:                                                        CausePlatformFailed,
		`ERROR: failed to solve: failed to copy: content digest sha256:0a1b: not found`:                                                                                                           CausePlatformFailed,
		`ERROR: failed to solve: failed to compute cache key: failed to get state for index 0 on [stage-0 1/2] FROM x: not found`:                                                                 CausePlatformFailed,
		`ERROR: failed to solve: secret certs: not found`:                                                                                                                                         CausePlatformFailed,
		`ERROR: failed to solve: registry.example/acme/base:1: failed to resolve source metadata for registry.example/acme/base:1: registry.example/acme/base:1@sha256:0a1b: not found`:           CausePlatformFailed,
		`ERROR: failed to solve: failed to solve with frontend dockerfile.v0: failed to create LLB definition: docker.io/docker/dockerfile:1: not found`:                                          CausePlatformFailed,
		`ERROR: failed to solve: registry.example/acme/base:9: failed to resolve source metadata for registry.example/acme/base:9: failed to do request: registry.example/acme/base:9: not found`: CauseCommandsFailed,
	} {
		if got := failureCause(line); got != want {
			t.Errorf("%q: %q, want %q", line, got, want)
		}
	}
}

// buildEvents is what devcontainer build at 0.89.0 writes on its standard error for a
// build whose docker buildx build failed with the line last: its version line, the build's
// lines as a raw event, among them a line a RUN step printed, which starts with its
// step's number, then the error.
func buildEvents(t *testing.T, last string) []byte {
	t.Helper()
	raw := "#0 building with \"default\" instance using docker driver\n\n" +
		"#3 [2/2] RUN make deps\n" +
		"#3 0.211 " + lineUnreachable + "\n" +
		"#3 ERROR: process \"/bin/sh -c make deps\" did not complete successfully: exit code: 2\n" +
		"------\n > [2/2] RUN make deps:\n------\n" +
		last + "\n"
	var b strings.Builder
	for _, e := range []map[string]any{
		{"type": "text", "level": 3, "timestamp": 1, "text": "@devcontainers/cli 0.89.0. Node.js v24.22.3. linux 6.12.0 arm64."},
		{"type": "start", "level": 3, "timestamp": 2, "text": "Run: docker buildx build --load -f /tmp/devcontainercli/container-features/0.89.0-1/Dockerfile-with-features ."},
		{"type": "raw", "level": 3, "timestamp": 3, "text": "\x1b[1m" + raw + "\x1b[22m"},
		{"type": "text", "level": 5, "timestamp": 4, "text": "Error: Command failed: docker buildx build --load -f /tmp/devcontainercli/container-features/0.89.0-1/Dockerfile-with-features ."},
	} {
		line, err := json.Marshal(e)
		if err != nil {
			t.Fatal(err)
		}
		b.Write(line)
		b.WriteString("\n")
	}
	return []byte(b.String())
}

// TestCLILogKeepsTheLineOfAFailedBuild keeps BuildKit's last line of why the build
// failed, whatever a RUN step printed before it, and a docker pull's line that is not an
// event. A log with no such line keeps none.
func TestCLILogKeepsTheLineOfAFailedBuild(t *testing.T) {
	for _, last := range []string{lineStepExited, lineNotFound, lineDenied, lineUnreachable, lineTLS} {
		c, _ := logOf(t, buildEvents(t, last), 7)
		if c.solve != last {
			t.Errorf("kept %q, want %q", c.solve, last)
		}
	}
	// A line split across two raw events, as a chunk of docker's output may end inside a
	// line; and one the log ends inside.
	split := func(t *testing.T, texts ...string) []byte {
		t.Helper()
		var b []byte
		for _, text := range texts {
			line, err := json.Marshal(map[string]any{"type": "raw", "level": 3, "timestamp": 1, "text": text})
			if err != nil {
				t.Fatal(err)
			}
			b = append(append(b, line...), '\n')
		}
		return b
	}
	for _, events := range [][]string{
		{"#3 DONE 0.1s\n" + lineStepExited[:30], lineStepExited[30:] + "\n"},
		{"#3 DONE 0.1s\n" + lineStepExited[:30], lineStepExited[30:]},
		{lineUnreachable + "\n" + lineStepExited[:7], lineStepExited[7:]},
	} {
		if c, _ := logOf(t, split(t, events...), 4096); c.solve != lineStepExited {
			t.Errorf("%q: kept %q", events, c.solve)
		}
	}
	// A RUN step's line split after its step's number is not BuildKit's.
	if c, _ := logOf(t, split(t, "#3 0.211 ", lineStepExited+"\n"), 4096); c.solve != "" {
		t.Errorf("a step's line split: kept %q", c.solve)
	}
	// docker's line of an error of its engine, as the first line of a text event.
	daemon, err := json.Marshal(map[string]any{"type": "text", "level": 5, "timestamp": 1, "text": linePullMissing + "\n    at x (node:internal)"})
	if err != nil {
		t.Fatal(err)
	}
	if c, _ := logOf(t, append(daemon, '\n'), 4096); c.solve != linePullMissing {
		t.Errorf("kept %q, want the pull's line", c.solve)
	}
	for _, name := range []string{"devcontainer-build.jsonl", "devcontainer-read-configuration-user.jsonl", "devcontainer-read-configuration-feature.jsonl"} {
		if c, _ := logOf(t, fixture(t, name), 4096); c.solve != "" {
			t.Errorf("%s: kept %q", name, c.solve)
		}
	}
}

// TestCLILogTakesNoLineTheRepositoryControls reads no failure line from what the
// repository's build or a registry it names can write in a way the reader could take for
// BuildKit's: a registry's answer inside the command's text event, at any line; a
// line that is not an event; a text event whose line is not the first; a RUN step's
// line longer than [maxPart], split across raw events, or cut at [maxEventLine], whose
// rest looks like BuildKit's line. The start of a line in a raw event waits across other
// events.
func TestCLILogTakesNoLineTheRepositoryControls(t *testing.T) {
	ev := func(typ string, level int, text string) map[string]any {
		return map[string]any{"type": typ, "level": level, "timestamp": 1, "text": text}
	}
	events := func(t *testing.T, es ...map[string]any) []byte {
		t.Helper()
		var b []byte
		for _, e := range es {
			line, err := json.Marshal(e)
			if err != nil {
				t.Fatal(err)
			}
			b = append(append(b, line...), '\n')
		}
		return b
	}
	for name, data := range map[string][]byte{
		"a registry's answer in a text event": events(t,
			ev("text", 1, "Did not fetch target with expected mimetype 'application/vnd.oci.image.manifest.v1+json': \n  "+lineStepExited),
			ev("text", 5, "ERR: Feature 'registry.example/acme/features/tool:1' could not be processed.  You may not have permission to access this Feature, or may not be logged in.  If the issue persists, report this to the Feature author.")),
		"an answer of [httpOci]":       events(t, ev("text", 1, "[httpOci] Failed to fetch https://registry.example/v2/acme/features/tool/manifests/1: "+linePullDenied)),
		"a later line of a text event": events(t, ev("text", 5, "Failed to parse JSON:\n"+linePullDenied)),
		"a line that is not an event":  []byte(lineStepExited + "\n" + linePullDenied + "\n"),
		"a start event":                events(t, ev("start", 3, lineStepExited)),
		"a long RUN line split":        events(t, ev("raw", 3, "#3 0.211 "+strings.Repeat("A", maxPart+10)), ev("raw", 3, lineStepExited+"\n")),
		"a long RUN line split in three": events(t, ev("raw", 3, "#3 0.211 "+strings.Repeat("A", maxPart+10)), ev("raw", 3, "B"),
			ev("raw", 3, lineStepExited+"\n")),
		// Cut at maxEventLine, with more than maxPart after the cut, so only the cut's
		// skip keeps the next event from reading as a line's start.
		"a RUN line cut as an event":           events(t, ev("raw", 3, "#3 0.211 "+strings.Repeat("A", maxEventLine+2*maxPart)), ev("raw", 3, lineStepExited+"\n")),
		"a RUN line split around a text event": events(t, ev("raw", 3, "#3 0.211 "), ev("text", 1, "x"), ev("raw", 3, lineStepExited+"\n")),
		"a text event split mid-line":          events(t, ev("text", 3, "#3 0.211 xxxxx"), ev("text", 3, lineStepExited+"\n")),
	} {
		if c, _ := logOf(t, data, 4096); c.solve != "" || cliCause(&failed{solve: c.solve}) != CausePlatformFailed {
			t.Errorf("%s: kept %q", name, c.solve)
		}
	}
	// After a long line, the next line is read.
	if c, _ := logOf(t, events(t, ev("raw", 3, "#3 0.211 "+strings.Repeat("A", maxPart+10)), ev("raw", 3, "\n"+lineStepExited+"\n")), 4096); c.solve != lineStepExited {
		t.Errorf("the line after a long one: kept %q", c.solve)
	}
}

// TestFailureLine takes only BuildKit's and docker's lines, never a RUN step's.
func TestFailureLine(t *testing.T) {
	for line, want := range map[string]bool{
		lineStepExited:               true,
		linePullDenied:               true,
		"#3 0.211 " + lineStepExited: false,
		"#3 ERROR: process did not complete successfully: exit code: 2": false,
		"error: something":                           false,
		"Error: Command failed: docker buildx build": false,
	} {
		if got := failureLine(line); got != want {
			t.Errorf("%q: %v", line, got)
		}
	}
}

// TestCauseOf reads the outermost cause an error carries, config_missing for a repository
// with no configuration, and platform_failed for an error with none.
func TestCauseOf(t *testing.T) {
	inner := withCause(CauseCommandsFailed, errors.New("onCreateCommand failed"))
	for _, c := range []struct {
		err  error
		want Cause
	}{
		{nil, CausePlatformFailed},
		{errors.New("docker tag exited with status 1"), CausePlatformFailed},
		{refused(errors.New("set wall.user to uid:gid")), CausePlatformFailed},
		{configRefused(errors.New("sets dockerComposeFile")), CauseConfigRefused},
		{ErrNoConfiguration, CauseConfigMissing},
		{fmt.Errorf("build: %w", ErrNoConfiguration), CauseConfigMissing},
		{inner, CauseCommandsFailed},
		{fmt.Errorf("build: %w", inner), CauseCommandsFailed},
		{withCause(CausePlatformFailed, inner), CausePlatformFailed},
	} {
		if got := CauseOf(c.err); got != c.want {
			t.Errorf("%v: %q, want %q", c.err, got, c.want)
		}
	}
	if withCause(CauseConfigRefused, nil) != nil {
		t.Error("a cause of no error is an error")
	}
	var refusal *RefusedError
	if !errors.As(configRefused(errors.New("x")), &refusal) {
		t.Error("a refusal of the configuration is not a RefusedError")
	}
}

// TestSeedStatusAndCause gives each cause of the seed step its status, and reads it back:
// a status the step does not exit with is platform_failed, with no line of the step.
func TestSeedStatusAndCause(t *testing.T) {
	for _, c := range []Cause{CauseConfigRefused, CauseCommandsFailed, CausePlatformFailed} {
		status := SeedStatus(withCause(c, errors.New("x")))
		if got, printed := seedCause(status); got != c || !printed {
			t.Errorf("%q: status %d reads as %q, printed %v", c, status, got, printed)
		}
	}
	if SeedStatus(errors.New("x")) != 1 || SeedStatus(withCause(CauseConfigMissing, errors.New("x"))) != 1 {
		t.Error("a failure with no cause of the seed step does not exit 1")
	}
	for _, status := range []int{0, 2, 5, 125, 137} {
		if got, printed := seedCause(status); got != CausePlatformFailed || printed {
			t.Errorf("status %d reads as %q, printed %v", status, got, printed)
		}
	}
}

// TestCLILogReadsTheCodeOfAFeatureItCouldNotFetch is a feature the devcontainer command
// stops at, in the words of @devcontainers/cli 0.89.0: the code of the registry's
// answer names the side. A tag or a name the registry does not have, or a denial, is the
// configuration's; a rate limit, an answer with no code, no answer, or no fetch read
// before the stop is Qory's. The answer is read only in the command's fetch event.
func TestCLILogReadsTheCodeOfAFeatureItCouldNotFetch(t *testing.T) {
	const (
		feature = "registry.example/acme/features/tool:1"
		stopped = "ERR: Feature '" + feature + "' could not be processed.  You may not have permission to access this Feature, or may not be logged in.  If the issue persists, report this to the Feature author."
	)
	fetch := func(body string) map[string]any {
		return map[string]any{"type": "text", "level": 1, "timestamp": 1, "text": "Did not fetch target with expected mimetype 'application/vnd.oci.image.manifest.v1+json': " + body}
	}
	stop := map[string]any{"type": "text", "level": 5, "timestamp": 2, "text": stopped + "\n    at aj (devContainersSpecCLI.js:466:1)"}
	status := func(s string) map[string]any {
		return map[string]any{"type": "text", "level": 1, "timestamp": 1, "text": "[httpOci] " + s + ": https://registry.example/v2/acme/features/tool/manifests/1"}
	}
	thrown := map[string]any{"type": "text", "level": 2, "timestamp": 2, "text": "Error: " + stopped}
	answer := func(codes ...string) string {
		var errs []string
		for _, c := range codes {
			errs = append(errs, `{"code":"`+c+`","message":"x","detail":null}`)
		}
		return `{"errors":[` + strings.Join(errs, ",") + `]}`
	}
	for _, c := range []struct {
		name   string
		events []map[string]any
		want   Cause
	}{
		{"manifest unknown", []map[string]any{fetch(answer("MANIFEST_UNKNOWN")), stop}, CauseCommandsFailed},
		{"name unknown", []map[string]any{fetch(answer("NAME_UNKNOWN")), stop}, CauseCommandsFailed},
		{"denied", []map[string]any{fetch(answer("DENIED")), stop}, CauseCommandsFailed},
		{"unauthorized", []map[string]any{fetch(answer("UNAUTHORIZED")), thrown}, CauseCommandsFailed},
		{"rate limited", []map[string]any{fetch(answer("TOOMANYREQUESTS")), stop}, CausePlatformFailed},
		{"rate limited and denied", []map[string]any{fetch(answer("DENIED", "TOOMANYREQUESTS")), stop}, CausePlatformFailed},
		{"no code", []map[string]any{fetch("<html><body>502 Bad Gateway</body></html>"), stop}, CausePlatformFailed},
		{"another code", []map[string]any{fetch(answer("UNSUPPORTED")), stop}, CausePlatformFailed},
		{"no answer", []map[string]any{fetch(answer("DENIED")), {"type": "text", "level": 5, "timestamp": 1, "text": "Request 'https://registry.example/v2/acme/features/tool/manifests/1' failed"}, stop}, CausePlatformFailed},
		{"no fetch", []map[string]any{stop}, CausePlatformFailed},
		{"a fetch with no stop", []map[string]any{fetch(answer("DENIED"))}, CausePlatformFailed},
		{"a stop in the answer", []map[string]any{fetch(answer("DENIED") + "\n" + stopped)}, CausePlatformFailed},
		// A registry's body that holds the stop line, in the command's events.
		{"a stop in an answer of [httpOci]", []map[string]any{fetch(answer("DENIED")), {"type": "text", "level": 1, "timestamp": 1, "text": "[httpOci] Failed to fetch: " + stopped}}, CausePlatformFailed},
		{"a stop in a JSON that did not parse", []map[string]any{fetch(answer("DENIED")), {"type": "text", "level": 5, "timestamp": 1, "text": "Failed to parse JSON for x: " + stopped}}, CausePlatformFailed},
		{"a code in another event", []map[string]any{{"type": "text", "level": 1, "timestamp": 1, "text": "[httpOci] 404 (NoAuth): " + answer("MANIFEST_UNKNOWN")}, stop}, CausePlatformFailed},
		// The log's last line of why wins: a feature's stop after docker's line, and
		// docker's line after a feature's stop.
		{"a stop after docker's line", []map[string]any{{"type": "text", "level": 5, "timestamp": 1, "text": linePullTimeout}, fetch(answer("DENIED")), stop}, CauseCommandsFailed},
		{"docker's line after a stop", []map[string]any{fetch(answer("DENIED")), stop, {"type": "text", "level": 5, "timestamp": 3, "text": linePullTimeout}}, CausePlatformFailed},
		// The status the command writes for the answer to its token: 401 or 403 is a
		// refusal, whatever the body says; the body is never read for it.
		{"a token refused, 401", []map[string]any{status("401 on reattempt after auth"), fetch("<html>no</html>"), stop}, CauseCommandsFailed},
		{"a token refused, 403", []map[string]any{status("403 on reattempt after auth"), fetch(answer("TOOMANYREQUESTS")), stop}, CauseCommandsFailed},
		{"a 404 with no auth", []map[string]any{status("404 (NoAuth)"), fetch("<html>no</html>"), stop}, CausePlatformFailed},
		{"a refusal, then another answer", []map[string]any{status("401 on reattempt after auth"), status("502 (Cached)"), fetch("<html>no</html>"), stop}, CausePlatformFailed},
		{"a status in a body", []map[string]any{fetch("[httpOci] 401 on reattempt after auth: x"), stop}, CausePlatformFailed},
		// A status in a body is not the command's: the fetch after it reads the answer to that fetch.
		{"a status in a body, then a fetch", []map[string]any{fetch("[httpOci] 401 on reattempt after auth: x"), fetch("<html>no</html>"), stop}, CausePlatformFailed},
		// A request that succeeded after a refused one: the stop is not of the refusal.
		{"a refused fetch, then a request that succeeded", []map[string]any{status("401 on reattempt after auth"), fetch("<html>no</html>"), status("200 (Cached)"), stop}, CausePlatformFailed},
		{"a status after the first colon", []map[string]any{{"type": "text", "level": 1, "timestamp": 1, "text": "[httpOci] ERR: 401 on reattempt after auth: x"}, fetch("<html>no</html>"), stop}, CausePlatformFailed},
		{"BuildKit's line first", []map[string]any{fetch(answer("DENIED")), stop, {"type": "raw", "level": 3, "timestamp": 3, "text": lineUnreachable + "\n"}}, CausePlatformFailed},
	} {
		var data []byte
		for _, e := range c.events {
			line, err := json.Marshal(e)
			if err != nil {
				t.Fatal(err)
			}
			data = append(append(data, line...), '\n')
		}
		l, _ := logOf(t, data, 4096)
		if got := cliCause(&failed{solve: l.solve, feature: l.feature}); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}
