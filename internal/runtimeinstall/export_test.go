package runtimeinstall

import (
	"context"
	"sync"
	"time"

	"github.com/qoryai/qory/internal/runtimelist"
)

// SetLimits sets the most bytes of a tarball, of its program and of all it unpacks to,
// until the returned restore runs.
func SetLimits(tarball, program, unpacked int64) (restore func()) {
	t, p, u := maxTarball, maxProgram, maxUnpacked
	maxTarball, maxProgram, maxUnpacked = tarball, program, unpacked
	return func() { maxTarball, maxProgram, maxUnpacked = t, p, u }
}

// SetRetryClock replaces the wait between two tries of the registry fetch with one that
// moves a fake clock on by its length and returns at once, with the context's error, and
// calls onWait with the wait's length, until the returned restore runs.
func SetRetryClock(onWait func(time.Duration)) (restore func()) {
	s, n := sleep, now
	var mu sync.Mutex
	clock := time.Now()
	now = func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		return clock
	}
	sleep = func(ctx context.Context, d time.Duration) error {
		mu.Lock()
		clock = clock.Add(d)
		mu.Unlock()
		onWait(d)
		return ctx.Err()
	}
	return func() { sleep, now = s, n }
}

// CompareVersions is compareVersions.
var CompareVersions = compareVersions

// SetStallLimit sets the most time that a read of a response body waits for its next
// byte, until the returned restore runs.
func SetStallLimit(limit time.Duration) (restore func()) {
	old := stallLimit
	stallLimit = limit
	return func() { stallLimit = old }
}

// SetCurrentUID makes the install take uid for the user of this process, until the
// returned restore runs.
func SetCurrentUID(uid int) (restore func()) {
	before := currentUID
	currentUID = func() int { return uid }
	return func() { currentUID = before }
}

// NoteForTest makes the registry of host tell its progress once, as a retry of the
// version with the last answer does, to report, with title as [Options.Title].
func NoteForTest(host, runtime, title, version, answer string, report func(string)) {
	r := &registry{host: host, runtime: runtime}
	r.note(context.WithValue(context.Background(), progressKey{}, progress{report: report, title: title}), version, answer)
}

// Verify is verify, the signature check of Install.
var Verify = verify

// SignedName is signedName.
var SignedName = signedName

// SetInstalls makes the install blocks those of doc, a runtimes.json, in place of
// Forager's, until the returned restore runs.
func SetInstalls(doc []byte) (restore func(), err error) {
	list, err := runtimelist.Read(doc)
	if err != nil {
		return nil, err
	}
	old := installs
	installs = func() (map[string]installBlock, error) { return installsOf(list), nil }
	return func() { installs = old }, nil
}

// PlatformsOf is the platforms of runtime's install block, <os>/<arch> in the order
// written.
func PlatformsOf(runtime string) []string {
	in, _, _ := blockOf(runtime)
	var out []string
	for _, p := range in.Platforms {
		out = append(out, p.OS+"/"+p.Arch)
	}
	return out
}

// LayoutOf is layout of runtime's install block for linux/arch.
func LayoutOf(runtime, arch string) (program, folder string, files []string) {
	in, _, _ := blockOf(runtime)
	return layout(in, arch)
}
