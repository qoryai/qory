package prebuild

import (
	"errors"
	"regexp"
	"strings"
)

// Cause is the side of a failed build: what the build step writes to its result, and
// what the end code of the run says. A failure the build cannot place is
// [CausePlatformFailed].
type Cause string

// The causes of a failed build.
const (
	// CauseConfigMissing is a repository with no development container configuration,
	// [ErrNoConfiguration].
	CauseConfigMissing Cause = "config_missing"
	// CauseConfigRefused is a configuration, or a repository tree or image it builds,
	// that asks for what the build does not take.
	CauseConfigRefused Cause = "config_refused"
	// CauseCommandsFailed is a failure of what the configuration runs: a RUN step of its
	// Dockerfile or features, a lifecycle command, or a pull of an image it names that its
	// registry does not have or denies.
	CauseCommandsFailed Cause = "commands_failed"
	// CausePlatformFailed is a failure of qory's side of the build, and any failure the
	// build cannot place.
	CausePlatformFailed Cause = "platform_failed"
)

// CauseError is Err, a failure of the build, with its Cause, which [CauseOf] reads.
type CauseError struct {
	Cause Cause
	Err   error
}

// Error is the failure's text.
func (e *CauseError) Error() string { return e.Err.Error() }

// Unwrap returns the failure.
func (e *CauseError) Unwrap() error { return e.Err }

// withCause is err with the cause c, nil for nil. An outer cause wins over an inner one.
func withCause(c Cause, err error) error {
	if err == nil {
		return nil
	}
	return &CauseError{Cause: c, Err: err}
}

// configRefused is err as a [RefusedError] with [CauseConfigRefused]: a refusal of the
// repository's configuration, tree or built image. A refusal of qory's options or of the
// machine stays [refused], whose cause is [CausePlatformFailed].
func configRefused(err error) error {
	return withCause(CauseConfigRefused, refused(err))
}

// CauseOf is the cause of err, a failure of [Build] or [Seed]: [CauseConfigMissing] for
// [ErrNoConfiguration], the outermost cause err carries, else [CausePlatformFailed].
func CauseOf(err error) Cause {
	if errors.Is(err, ErrNoConfiguration) {
		return CauseConfigMissing
	}
	if c, ok := errors.AsType[*CauseError](err); ok {
		return c.Cause
	}
	return CausePlatformFailed
}

// The exit statuses of the seed step, qory run seed, which tell the build its cause:
// [SeedStatus]. Any other status is [CausePlatformFailed].
const (
	seedRefused  = 3
	seedCommands = 4
)

// SeedStatus is the status qory run seed exits with for err, a failure of [Seed]: 3 for
// [CauseConfigRefused], 4 for [CauseCommandsFailed], and 1 for any other.
func SeedStatus(err error) int {
	switch CauseOf(err) {
	case CauseConfigRefused:
		return seedRefused
	case CauseCommandsFailed:
		return seedCommands
	}
	return 1
}

// seedCause is the cause of the seed step's exit status code, as [SeedStatus] sets it,
// and whether the step printed its failure line: 1, 3 and 4 do.
func seedCause(code int) (Cause, bool) {
	switch code {
	case seedRefused:
		return CauseConfigRefused, true
	case seedCommands:
		return CauseCommandsFailed, true
	case 1:
		return CausePlatformFailed, true
	}
	return CausePlatformFailed, false
}

// The lines of BuildKit and docker that name the cause of a failed build or pull, as
// [failureCause] reads them.
var (
	// stepExited is a RUN step of the build that exited with a status other than 0:
	// `process "/bin/sh -c ..." did not complete successfully: exit code: 1`.
	stepExited = regexp.MustCompile(`did not complete successfully: exit code:? [0-9]+`)
	// imageDenied is a pull its registry denied: `pull access denied`, `requested access
	// to the resource is denied`, `insufficient_scope`, `unauthorized: authentication
	// required` or `401 Unauthorized`.
	imageDenied = regexp.MustCompile(`pull access denied|requested access to the resource is denied|insufficient_scope|unauthorized: authentication required|401 Unauthorized`)
	// sourceNotFound is BuildKit's line for an image a stage starts FROM that its registry
	// does not have: `failed to resolve source metadata for <ref>: <ref>: not found`,
	// with the same reference twice, as [sameRef] checks.
	sourceNotFound = regexp.MustCompile(`failed to resolve source metadata for (\S+): (?:.*: )?(\S+): not found$`)
	// copyNotFound is BuildKit's line for a COPY or ADD source the build context does not
	// have: `failed to calculate checksum of ref <id>: "<path>": not found`.
	copyNotFound = regexp.MustCompile(`failed to calculate checksum of ref \S+: "[^"]*": not found$`)
	// registryNotFound is a registry's code for a tag or a name it does not have.
	registryNotFound = regexp.MustCompile(`manifest unknown|name unknown`)
)

// failureCause is the cause in line, the last line of BuildKit or docker that names why a
// build or a pull failed: a RUN step that exited, [stepExited], a file the build context
// does not have, [copyNotFound], or an image its registry does not have or denies,
// [imageMissing], [sourceNotFound], [registryNotFound] or [imageDenied], is
// [CauseCommandsFailed]. Any other line, such as an unreachable registry, a rate limit,
// TLS, or the engine's store that finds nothing, is [CausePlatformFailed].
func failureCause(line string) Cause {
	line = strings.TrimSpace(line)
	switch {
	case line == "":
		return CausePlatformFailed
	case stepExited.MatchString(line), imageMissing(line), sameRef(sourceNotFound, line), copyNotFound.MatchString(line),
		registryNotFound.MatchString(line), imageDenied.MatchString(line):
		return CauseCommandsFailed
	}
	return CausePlatformFailed
}

// foundNothing reports whether line, docker's or BuildKit's, is of an image its registry
// does not have: [imageMissing], [sourceNotFound] or [registryNotFound].
func foundNothing(line string) bool {
	return imageMissing(line) || sameRef(sourceNotFound, line) || registryNotFound.MatchString(line)
}

// sameRef reports whether re, with two groups, matches line with the same text in both: a
// reference the line names twice.
func sameRef(re *regexp.Regexp, line string) bool {
	m := re.FindStringSubmatch(line)
	return m != nil && m[1] == m[2]
}

// failureLine reports whether line, a line of a raw event of the devcontainer command's
// log, is a line of BuildKit or docker that says why the build or a pull failed: one
// that starts with "ERROR: " or "Error response from daemon: ". The output of a RUN step
// starts with its step's number, "#5 0.211 ", so a step cannot print one. [cliLog] reads
// no other event with it: their text may hold what a registry answered.
func failureLine(line string) bool {
	return strings.HasPrefix(line, "ERROR: ") || strings.HasPrefix(line, "Error response from daemon: ")
}

// cliCause is the cause of err, a failure of the devcontainer command: the cause of the
// last line of BuildKit or docker in its log that says why, as [failureCause] reads it,
// or of a feature it stopped at, as [cliLog] reads it, whichever the log has last; and
// [CausePlatformFailed] when it wrote neither.
func cliCause(err error) Cause {
	f, ok := errors.AsType[*failed](err)
	switch {
	case !ok:
		return CausePlatformFailed
	case f.solve != "":
		return failureCause(f.solve)
	case f.feature != "":
		return f.feature
	}
	return CausePlatformFailed
}
