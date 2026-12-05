package prebuild

import "time"

// SetManifestTimeout puts d in place of the time limit of each read of a manifest
// until the returned func runs.
func SetManifestTimeout(d time.Duration) (restore func()) {
	was := manifestTimeout
	manifestTimeout = d
	return func() { manifestTimeout = was }
}

// PolicySource is policySource: the source of the run's policy in its record.
func PolicySource(record string) string { return policySource(record) }

// ReadResult is readResult: the step's result in out, as ReadBuild reads it.
func ReadResult(out string) error { _, err := readResult(out); return err }

// ShownError is shownError.
func ShownError(text string) string { return shownError(text) }
