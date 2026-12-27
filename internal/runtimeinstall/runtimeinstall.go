// Package runtimeinstall installs an agent runtime's program for qory run, before the
// run's first session, from the publisher's npm tarball: from the runtime cache of the
// instance's registry, [RegistryFetch], or from npm, [NpmFetch].
//
// [Install] calls [Fetch] for a release of the runtime, the version that
// [Options.Version] pins, or else the newest: the version, npm's sha512 checksum of the
// tarball, and a way to open the tarball. It takes the run's hold of the version, which
// keeps the version's folder until the run ends, and removes the older versions' folders
// that an install made, and the temporary entries, that no run holds. It uses the folder
// <Folder>/<runtime>/<version> when an earlier install of a tarball with the same
// checksum made it, and opens no tarball then. Otherwise it takes the version's install
// lock, so that a second run that needs the same version waits and then uses the folder,
// reads the tarball into a temporary file, checks its checksum, and extracts into a
// temporary folder either the program's entry, [Release.Program], to bin/<runtime>, or
// the release's folder, [Release.Folder], whole. It then renames that folder to the
// version's folder: a folder at that path is always a complete install.
package runtimeinstall

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// The limits of what Install reads and writes; a test lowers them.
var (
	// maxTarball is the most bytes of a runtime's npm tarball: 1 GiB.
	maxTarball int64 = 1 << 30
	// maxProgram is the most bytes of the program extracted from the tarball: 1 GiB.
	maxProgram int64 = 1 << 30
	// maxUnpacked is the most bytes the tarball may unpack to, all entries counted: 4 GiB.
	maxUnpacked int64 = 4 << 30
)

// checksumFile is the file in a version's folder that contains npm's checksum of the
// tarball the folder was extracted from.
const checksumFile = "integrity"

var (
	// versionShape is a version Install takes: 1 to 64 letters, digits, ., + or -, the
	// first a letter or a digit, so the version is one folder name and never . or ..;
	// Forager takes 1 to 64 of the same characters.
	versionShape = regexp.MustCompile(`^[0-9A-Za-z][0-9A-Za-z.+-]{0,63}$`)
	// pinShape is a version a stack may pin: a digit, then up to 31 letters, digits, . or
	// -, 32 characters at most, so that the line of a run from a run code for a pin the
	// registry does not have, "; the code is used" included, fits in 100 characters. It
	// has no +, which an OCI tag, the registry's tag <version>, does not allow.
	pinShape = regexp.MustCompile(`^[0-9][0-9A-Za-z.-]{0,31}$`)
	// runtimeShape is a runtime's name, as Forager's descriptor schema has it.
	runtimeShape = regexp.MustCompile(`^[a-z][a-z0-9-]{0,63}$`)
	// digestShape is a sha256 digest.
	digestShape = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)
)

// ValidVersion reports whether v is a version a stack may pin, [pinShape]: a digit
// first, so that a dist-tag such as latest is not one, and no +.
func ValidVersion(v string) bool {
	return pinShape.MatchString(v)
}

// NotPublishedError is the error of a [Fetch] whose source has no release of Runtime at
// the pinned Version: npm returned 404 for the version's document, or the registry's
// runtime cache returned 404 for the version's tag. Its text is the cause alone: the
// caller adds the fix, with the file that pins the version.
type NotPublishedError struct{ Runtime, Version string }

func (e *NotPublishedError) Error() string {
	return fmt.Sprintf("the registry has no %s %s", e.Runtime, e.Version)
}

// checkError is an error of a release's tarball reader whose text starts with its fix,
// such as bytes that do not match the layer's digest: Install returns it as it is.
type checkError struct{ err error }

func (e *checkError) Error() string { return e.err.Error() }

func (e *checkError) Unwrap() error { return e.err }

// Release is a runtime's release, as a [Fetch] returns it.
type Release struct {
	// Version is the publisher's version, such as 2.1.320.
	Version string
	// Platform is the platform of the build, <os>/<arch>, see [versionsFolder].
	Platform string
	// Integrity is npm's checksum of the tarball: sha512- and the 64 bytes of its sha512
	// digest in base64.
	Integrity string
	// Open opens the tarball, npm's gzip tar archive of the package for
	// Platform, whose program is the entry Program. Install calls it at most once, and
	// only when the version's folder is not complete.
	Open func(ctx context.Context) (io.ReadCloser, error)
	// Program is the entry of the program in the tarball, see [layout]; "" stands for
	// package/<runtime>. Install extracts only this entry, to bin/<runtime>. When Folder
	// is set, Program is the program's path in that folder.
	Program string
	// Signed is the package and version that npm signs, <package>@<version>, such as
	// @openai/codex@0.170.0-linux-x64, and Signatures are npm's signatures of
	// <Signed>:<Integrity>. Install checks them before it uses the release.
	Signed     string
	Signatures []Signature
	// Folder, when it is set, is a folder of the tarball, ending in /, see [layout].
	// Install extracts it whole, in its layout, as the version's folder, and Program in
	// it is the program.
	Folder string
	// Files are the files beside Program that Folder must contain, by their paths in it:
	// the program runs them, so an install without one would fail later, in the session.
	Files []string
}

// Fetch returns the release of the runtime at version, or the newest release when
// version is "". A version the source does not have is a [*NotPublishedError]. Every
// other error's text starts with what to fix: Install returns it as it is.
type Fetch func(ctx context.Context, runtime, version string) (Release, error)

// Options are what [Install] installs, and where from.
type Options struct {
	// Fetch returns the runtime's release.
	Fetch Fetch
	// Runtime is the runtime's name, Forager's descriptor name, such as claude.
	Runtime string
	// Version is the version a stack pins, see [ValidVersion]; "" installs the newest.
	Version string
	// Folder is where the versions are kept: <Folder>/<Runtime>/<version>, see
	// [versionsFolder].
	Folder string
	// Mounted, when set, returns the host folders that running containers mount. The
	// cleanup keeps a version's folder that one of them is, contains or lies in: a run
	// that ended while its container went on has no hold, but its container still runs
	// the program. When Mounted returns an error, the cleanup removes no version's folder.
	Mounted func(ctx context.Context) ([]string, error)
	// Progress, when set, gets a line, with no prefix, when a registry fetch waits for
	// the registry: at the first retry, and every five minutes after that.
	Progress func(line string)
	// Title is the runtime's name as a person reads it in those lines, such as Claude
	// Code for claude; empty stands for Runtime.
	Title string
	// Keys are the keys that npm signs with; nil stands for [NpmKeys], the keys built
	// into qory.
	Keys []SigningKey
}

// Installed is a runtime that [Install] installed, or found installed.
type Installed struct {
	// Runtime is the runtime's name, Version the publisher's version.
	Runtime, Version string
	// Dir is the version's folder, which contains bin/<Runtime>.
	Dir string
	// Downloaded is whether Install read the tarball, false for a folder an earlier
	// install made.
	Downloaded bool
	// program is the program's path in Dir, [Release.Program] of a release with a
	// Folder; "" stands for bin/<Runtime>.
	program string
	// hold is the open hold file of the version, see [Installed.Release].
	hold *os.File
}

// Release ends the run's hold of the version's folder: once no run holds it, an install
// of a newer version removes it. A run calls it when it ends; the hold also ends when
// the process exits, and when the Installed is garbage collected, so a run keeps it
// until it ends. It is safe to call more than once.
func (i *Installed) Release() {
	if i.hold != nil {
		i.hold.Close()
		i.hold = nil
	}
}

// Program is the path of the runtime's program: <Dir>/bin/<Runtime>, or the
// [Release.Program] in Dir of a release with a Folder.
func (i Installed) Program() string {
	if i.program != "" {
		return filepath.Join(i.Dir, filepath.FromSlash(i.program))
	}
	return filepath.Join(i.Dir, "bin", i.Runtime)
}

// textRelease is the first line of each refusal of what the fetch of runtime returned:
// the fix. The cause follows on lines indented two spaces, each sentence with a full stop.
func textRelease(runtime string) string {
	return "Check the source of " + runtime + "'s releases."
}

// Install installs the runtime o names, as the package's documentation says, and
// returns it. It takes as long as ctx allows. Every error's text starts with what to
// fix.
func Install(ctx context.Context, o Options) (Installed, error) {
	if !runtimeShape.MatchString(o.Runtime) {
		return Installed{}, fmt.Errorf("Name the runtime with a lowercase letter, then lowercase letters, digits or -\n"+
			"%q is not a runtime's name, which has 1 to 64 characters.", o.Runtime)
	}
	if !filepath.IsAbs(o.Folder) {
		return Installed{}, fmt.Errorf("Keep runtimes in an absolute folder\nThe folder for runtimes is not an absolute path:\n  %q", o.Folder)
	}
	if o.Version != "" && !ValidVersion(o.Version) {
		return Installed{}, fmt.Errorf("Pin an exact version of %s, such as 2.1.320\n"+
			"The pinned version is %q, and an exact version starts with a digit, followed by up to 31 letters, digits, . or -.", o.Runtime, o.Version)
	}
	if o.Progress != nil {
		ctx = context.WithValue(ctx, progressKey{}, progress{report: o.Progress, title: o.Title})
	}
	rel, err := o.Fetch(ctx, o.Runtime, o.Version)
	if err != nil {
		return Installed{}, err
	}
	// A pinned install checks the pin first: a release of the pin has the pin's shape, so
	// only an install of the newest gets the text of the newest's version.
	if o.Version != "" && rel.Version != o.Version {
		got := rel.Version
		if !versionShape.MatchString(got) {
			got = strconv.Quote(got)
		}
		return Installed{}, fmt.Errorf(textRelease(o.Runtime)+"\n  The source returned %s %s, and the pinned version is %s.", o.Runtime, got, o.Version)
	}
	if !versionShape.MatchString(rel.Version) {
		return Installed{}, fmt.Errorf(textRelease(o.Runtime)+"\n  The newest %s has the version %q, and a version is 1 to 64 letters, digits, ., + or -, the first a letter or a digit.", o.Runtime, rel.Version)
	}
	sum, err := sha512Of(rel.Integrity)
	if err != nil {
		return Installed{}, fmt.Errorf(textRelease(o.Runtime)+"\n  The checksum of %s %s is not sha512- and 64 bytes in base64.", o.Runtime, rel.Version)
	}
	keys := o.Keys
	if keys == nil {
		if keys, err = NpmKeys(); err != nil {
			return Installed{}, fmt.Errorf("Update qory.\n%w", err)
		}
	}
	if err := verify(rel, keys, time.Now(), o.Runtime, o.Version != ""); err != nil {
		return Installed{}, err
	}
	f := folder{base: filepath.Join(o.Folder, versionsFolder(o.Runtime, rel.Platform)), runtime: o.Runtime, program: "bin/" + o.Runtime}
	if rel.Folder != "" {
		f.program, f.files = rel.Program, rel.Files
	}
	if o.Mounted != nil {
		f.mounted = func() ([]string, error) { return o.Mounted(ctx) }
	}
	hold, err := f.hold(rel.Version)
	if err != nil {
		return Installed{}, err
	}
	in := Installed{Runtime: o.Runtime, Version: rel.Version, Dir: filepath.Join(f.base, rel.Version), hold: hold}
	if rel.Folder != "" {
		in.program = rel.Program
	}
	done, err := f.complete(rel.Version, rel.Integrity)
	switch {
	case err != nil:
		in.Release()
		return Installed{}, err
	case done:
		return in, nil
	case rel.Open == nil:
		in.Release()
		return Installed{}, fmt.Errorf(textRelease(o.Runtime)+"\n  The source of the runtime's releases returned no tarball\n  of %s %s.", o.Runtime, rel.Version)
	}
	// A second run that needs the version waits here for the run that reads its tarball,
	// and then finds the folder.
	lock, err := f.lockInstall(ctx, rel.Version)
	if err != nil {
		in.Release()
		return Installed{}, err
	}
	defer lock.Close()
	switch done, err := f.complete(rel.Version, rel.Integrity); {
	case err != nil:
		in.Release()
		return Installed{}, err
	case done:
		return in, nil
	}
	if err := f.install(ctx, rel, sum); err != nil {
		in.Release()
		return Installed{}, err
	}
	in.Downloaded = true
	return in, nil
}

// versionsFolder is the name of the folder that has runtime's versions for platform:
// <runtime> for a Linux build, as in every container, and <runtime>_<os>_<arch> for any
// other, such as claude_darwin_arm64, so that two builds of one version never share a
// folder on a machine that runs both. No runtime's name has a _, see [runtimeShape].
func versionsFolder(runtime, platform string) string {
	if platform == "" || strings.HasPrefix(platform, "linux/") {
		return runtime
	}
	return runtime + "_" + strings.ReplaceAll(platform, "/", "_")
}

// sha512Of is the digest of an npm checksum, sha512-<base64>.
func sha512Of(integrity string) ([]byte, error) {
	b64, ok := strings.CutPrefix(integrity, "sha512-")
	sum, err := base64.StdEncoding.DecodeString(b64)
	if !ok || err != nil || len(sum) != 64 {
		return nil, errors.New("not a sha512 checksum")
	}
	return sum, nil
}

// upper is s with its first letter in upper case: the start of a second line of an
// error.
func upper(s string) string {
	if s == "" {
		return s
	}
	r, n := utf8.DecodeRuneInString(s)
	return string(unicode.ToUpper(r)) + s[n:]
}
