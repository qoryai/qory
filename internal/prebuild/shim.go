package prebuild

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/qoryai/qory/internal/exports"
	"github.com/qoryai/qory/internal/integration"
)

// The docker shim. devcontainer build runs every docker command through the program
// --docker-path names. Behind a wall with a bundle of authorities, the build makes that
// program a link named docker, in a folder of its temporary folder, to the qory program
// that runs the build, and [Shim] runs it. Every docker command passes through unchanged
// but docker buildx build, whose Dockerfile, the one devcontainer build wrote, [addMounts]
// rewrites into the link's folder, and which gets the secrets of the bundle.
const (
	// shimName is the link's name, which [Shim] knows the program by.
	shimName = "docker"
	// shimSettings is the file next to the link, mode 0600, that the build writes for
	// the shim: [shimFile]. The folder is the build's alone, mode 0700, so nothing else
	// can change where the shim sends the commands.
	shimSettings = "shim.json"
	// shimFailed is the file next to the link where the shim writes why it stopped a
	// build, one line; the build prints it. shimCause is the file where it writes the
	// cause of a stop the repository's Dockerfile caused, [CauseConfigRefused]; the build
	// takes any other stop as [CausePlatformFailed].
	shimFailed = "failed"
	shimCause  = "cause"
	// shimSuffix ends the name of each Dockerfile the shim writes next to the link; the
	// build removes them once devcontainer build ends.
	shimSuffix = ".qory"
	// shimBundle is the bundle's copy next to the link, and shimPath the file that holds
	// [certsTarget] with no line break.
	shimBundle = "ca.pem"
	shimPath   = "ca-path"
)

// The shim's lines, each for one cause of a build it stops, which the build prints
// alone. Each is one format string.
const (
	// textShimOther is a build in a form other than the one the shim rewrites.
	textShimOther = "install Docker's buildx plugin in the prebuild image: qory gives certificates only to buildx builds"
	// textShimFile is a docker buildx build with no -f, more than one, or one that is
	// not the Dockerfile devcontainer build writes under TMPDIR. qory refuses
	// build.options, a build.cacheFrom entry read as an option, and another version of
	// devcontainer build before the build, so what is left is a TMPDIR that differs
	// between the shim and devcontainer build. [AllowedEnv] passes TMPDIR and no TMP or
	// TEMP, so both read the folder as [os.TempDir] does.
	textShimFile = "check that qory and devcontainer build share TMPDIR: buildx did not get one Dockerfile under it"
	// textShimRead is a Dockerfile of devcontainer build that the shim cannot read: why.
	textShimRead = "check the folder TMPDIR is set to: qory could not read the Dockerfile devcontainer build wrote: %s"
	// textShimWrite is a rewritten Dockerfile the shim cannot write: why.
	textShimWrite = "check the build's temporary folder: qory could not write the Dockerfile with the run's certificates: %s"
	// textShimSyntax and textShimSyntaxArg are where the shim read a frontend.
	textShimSyntax    = "the Dockerfile's syntax line"
	textShimSyntaxArg = "the build argument " + syntaxArg
)

// cliDockerfiles are the names of the Dockerfile devcontainer build writes, in a new
// folder of its folder container-features: with features, and for an image with
// features.
var cliDockerfiles = []string{"Dockerfile-with-features", "Dockerfile.extended"}

// shimFile is what [shimSettings] holds: the docker program the shim runs, the path the
// build would have run, and the files and the variables of [certsArgs].
type shimFile struct {
	Docker string   `json:"docker"`
	Bundle string   `json:"bundle"`
	Path   string   `json:"path"`
	Names  []string `json:"names"`
}

// Shim runs the docker shim when argv, a process's arguments, starts a program by an
// absolute path whose name is docker and whose folder has [shimSettings]: it then
// returns the status the process exits with, and true. A command it passes on replaces
// the process and does not return. Otherwise it returns false and does nothing. The
// qory program calls it right after it hardens its process, before it reads anything
// else.
func Shim(argv []string) (int, bool) {
	if len(argv) == 0 || !filepath.IsAbs(argv[0]) || filepath.Base(argv[0]) != shimName {
		return 0, false
	}
	dir := filepath.Dir(argv[0])
	data, err := os.ReadFile(filepath.Join(dir, shimSettings))
	if err != nil {
		return 0, false
	}
	var s shimFile
	if err := json.Unmarshal(data, &s); err != nil || s.Docker == "" {
		return 0, false
	}
	args, err := shimArgs(argv[1:], s, dir, os.TempDir())
	if err != nil {
		line := integration.Printable(err.Error())
		if CauseOf(err) == CauseConfigRefused {
			_ = os.WriteFile(filepath.Join(dir, shimCause), []byte(CauseConfigRefused), 0o600)
		}
		_ = os.WriteFile(filepath.Join(dir, shimFailed), []byte(line), 0o600)
		fmt.Fprintln(os.Stderr, line)
		return 1, true
	}
	if err := execProgram(s.Docker, args); err != nil {
		fmt.Fprintln(os.Stderr, integration.Printable(exports.HideError(err).Error()))
		return 127, true
	}
	return 0, true
}

// dockerValueFlags are the options of the docker command, before its command, that take
// a value in the next word.
var dockerValueFlags = []string{"--config", "-c", "--context", "-H", "--host", "-l", "--log-level", "--tlscacert", "--tlscert", "--tlskey"}

// buildxValueFlags are the options of docker buildx build that take a value, in the next
// word or after =. Every other option takes none.
var buildxValueFlags = []string{
	"--add-host", "--allow", "--annotation", "--attest", "--build-arg", "--build-context", "--builder",
	"--cache-from", "--cache-to", "--call", "--cgroup-parent", "-f", "--file", "--iidfile", "--label",
	"--metadata-file", "--network", "--no-cache-filter", "-o", "--output", "--platform", "--progress",
	"--provenance", "--sbom", "--secret", "--shm-size", "--ssh", "-t", "--tag", "--target", "--ulimit",
}

// shimArgs are the arguments the shim runs docker with, for args, the arguments it got:
// args unchanged but for docker buildx build. That gets [certsArgs] after build, and in
// place of its one -f or --file, which must name a Dockerfile devcontainer build wrote
// under tmp, the temporary folder, the Dockerfile [addMounts] wrote from it into dir, the
// link's folder, named to end with [shimSuffix]. A build it cannot give the mounts fails
// with the line for its cause: docker buildx build in any other form, such as with
// options before buildx or between buildx and build, or as buildx b, and docker build,
// docker builder build or docker image build ([textShimOther]); no -f, more than one,
// one that names another file, or an option without its value ([textShimFile]); a
// Dockerfile it cannot read ([textShimRead]); a frontend with no secret mount,
// [formNone], which the build refused before it ran when the repository pins it; a RUN
// it cannot mount ([errUnmounted]); and a file it cannot write ([textShimWrite]).
func shimArgs(args []string, s shimFile, dir, tmp string) ([]string, error) {
	if len(args) < 2 || args[0] != "buildx" || args[1] != "build" {
		if otherBuild(args) {
			return nil, errors.New(textShimOther)
		}
		return args, nil
	}
	rest := append([]string{}, args[2:]...)
	at, prefix, files, refs := -1, "", 0, []string(nil)
	for i := 0; i < len(rest); i++ {
		a := rest[i]
		if !strings.HasPrefix(a, "-") || a == "-" {
			continue
		}
		name, value, inline := strings.Cut(a, "=")
		if !slices.Contains(buildxValueFlags, name) {
			continue
		}
		p := name + "="
		if !inline {
			if i+1 >= len(rest) {
				return nil, errors.New(textShimFile)
			}
			i++
			value, p = rest[i], ""
		}
		switch name {
		case "-f", "--file":
			files++
			at, prefix = i, p
		case "--build-arg":
			if key, v, _ := strings.Cut(value, "="); strings.EqualFold(key, syntaxArg) {
				refs = append(refs, firstWord(strings.TrimSpace(v)))
			}
		}
	}
	if files != 1 {
		return nil, errors.New(textShimFile)
	}
	file := strings.TrimPrefix(rest[at], prefix)
	if !cliDockerfile(file, tmp) {
		return nil, errors.New(textShimFile)
	}
	data, err := readNoLink(file, bundleLimit)
	if err != nil {
		return nil, fmt.Errorf(textShimRead, integration.Printable(reason(err)))
	}
	form, ref := weakestForm(refs)
	where := textShimSyntaxArg
	if f, r := weakestForm(syntaxes(data)); f < form {
		form, ref, where = f, r, textShimSyntax
	}
	if form == formNone {
		return nil, configRefused(oldFrontend(where, integration.Printable(ref)))
	}
	rewritten, err := addMounts(data, form, s.Names)
	if errors.Is(err, errUnmounted) {
		return nil, configRefused(err)
	}
	if err != nil {
		return nil, err
	}
	out, err := writeNew(dir, rewritten)
	if err != nil {
		return nil, fmt.Errorf(textShimWrite, integration.Printable(reason(err)))
	}
	rest[at] = prefix + out
	next := append([]string{"buildx", "build"}, certsArgs(form, s.Names, s.Bundle, s.Path)...)
	return append(next, rest...), nil
}

// cliDockerfile reports whether file is a Dockerfile devcontainer build writes under tmp,
// the temporary folder: <tmp>/devcontainercli/container-features/<folder>/<name>, with
// devcontainercli-<user> on Linux, and a name of [cliDockerfiles], as an absolute path
// with nothing to clean.
func cliDockerfile(file, tmp string) bool {
	if !filepath.IsAbs(file) || filepath.Clean(file) != file || !slices.Contains(cliDockerfiles, filepath.Base(file)) {
		return false
	}
	features := filepath.Dir(filepath.Dir(file))
	cli := filepath.Dir(features)
	base := filepath.Base(cli)
	return filepath.Base(features) == "container-features" && filepath.Dir(cli) == filepath.Clean(tmp) &&
		(base == "devcontainercli" || strings.HasPrefix(base, "devcontainercli-"))
}

// readNoLink reads the regular file at path, never through a link at its last part, and
// fails on one larger than limit bytes.
func readNoLink(path string, limit int64) ([]byte, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|noFollow, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if info, err := f.Stat(); err != nil || !info.Mode().IsRegular() {
		return nil, errors.New("it is not a regular file")
	}
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("it is larger than %d MiB", limit>>20)
	}
	return data, nil
}

// writeNew writes data to a new file in dir, mode 0600, named Dockerfile-<random> with
// [shimSuffix], which it creates and never opens through a link, and returns its path.
func writeNew(dir string, data []byte) (string, error) {
	var r [8]byte
	if _, err := rand.Read(r[:]); err != nil {
		return "", err
	}
	path := filepath.Join(dir, "Dockerfile-"+hex.EncodeToString(r[:])+shimSuffix)
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL|noFollow, 0o600)
	if err != nil {
		return "", err
	}
	_, err = f.Write(data)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		_ = os.Remove(path)
		return "", err
	}
	return path, nil
}

// otherBuild reports whether args, the arguments of docker, build an image in a form
// [shimArgs] does not rewrite: buildx anywhere followed, anywhere after it, by build or
// its short name b; or a command, the first word after docker's options and their
// values, of build, or builder or image whose next word is build.
func otherBuild(args []string) bool {
	if i := slices.Index(args, "buildx"); i >= 0 && slices.ContainsFunc(args[i+1:], func(a string) bool { return a == "build" || a == "b" }) {
		return true
	}
	i := 0
	for i < len(args) && strings.HasPrefix(args[i], "-") {
		if slices.Contains(dockerValueFlags, args[i]) {
			i++
		}
		i++
	}
	if i >= len(args) {
		return false
	}
	switch args[i] {
	case "build":
		return true
	case "builder", "image":
		return i+1 < len(args) && args[i+1] == "build"
	}
	return false
}
