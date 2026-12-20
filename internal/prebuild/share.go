package prebuild

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/qoryai/qory/internal/devcontainer"
	"github.com/qoryai/qory/internal/exports"
	"github.com/qoryai/qory/internal/image"
	"github.com/qoryai/qory/internal/integration"
)

// The words of the two steps. Each is one format string.
const (
	textPulledBase  = prefix + "pulled the base image %s in %s"
	textNoBase      = prefix + "no base image to report: the Dockerfile starts FROM scratch, or from an image whose name or platform is known only during the build"
	textStandard    = prefix + "pulled the standard image %s in %s; the environment step adds nothing to it"
	textFromEnv     = prefix + "pulled the environment image %s in %s; the environment step is skipped"
	textKept        = prefix + "kept the environment image as %s"
	textNotKept     = prefix + "kept no separate environment image, since %s; the target image contains the whole build"
	textNotRegistry = "give the build the registry's address as a host name, with a port or none: %q is not one"
	textNotEnvImage = "give the environment image as name@sha256:<64 hexadecimal digits>: %q is not in that form"
	textNotEnvTag   = "give the build a name for the environment image with no digest: %q is not one"
	textNotPulled   = "check that the Docker engine reaches the registry of %s: docker pull exited with an error: %s"
	textNoManifest  = "check that %s is in its registry: docker pull found no manifest for it: %s"
	textNoDigest    = "check that %s is in a registry: docker image inspect printed no registry digest for it"
	textPulledAsks  = "build from an image whose devcontainer.metadata label sets no access to the host: %s sets %s"
	textPulledLabel = "build from an image whose devcontainer.metadata label is valid JSON: the label of %s is not"
	textPulledEnv   = "build from an image whose environment does not set %s, since these variables change what the agent does: %s sets them"
)

// The reasons in [textNotKept].
const (
	reasonVariable   = "a build member uses ${localEnv:…}, ${env:…}, ${localWorkspaceFolder…} or ${devcontainerId}"
	reasonFeature    = "a local feature is outside .devcontainer/"
	reasonDockerfile = "the Dockerfile is outside .devcontainer/"
	reasonContext    = "the build context is outside .devcontainer/"
)

// hostVariables start the variables of the host, which the devcontainer command gives
// values from the machine it runs on or from the target's folder there: ${localEnv:…}
// and ${env:…}, its earlier name, ${localWorkspaceFolder…}, and ${devcontainerId}, which
// it derives from the folder.
var hostVariables = []string{"${localEnv:", "${env:", "${localWorkspaceFolder", "${devcontainerId}"}

// definitionFolder is the folder whose content is a definition another target can share.
const definitionFolder = ".devcontainer"

var (
	// registryAddress is the registry's address: a host name, and a port or none.
	registryAddress = regexp.MustCompile(`^[a-z0-9]+(?:[.-][a-z0-9]+)*(?::[0-9]{1,5})?$`)
	// platformShape is a FROM's --platform written out: os/architecture, and a variant
	// or none.
	platformShape = regexp.MustCompile(`^[a-z0-9]+/[a-z0-9_]+(?:/[a-z0-9]+)?$`)
	// digestPart is the digest of a reference by digest, @ before it.
	digestPart = regexp.MustCompile(`^@sha256:[0-9a-f]{64}$`)
)

// source is what the target step starts from.
type source int

const (
	// fromBuild is the image the environment step builds from the definition.
	fromBuild source = iota
	// fromStandard is a standard image, shared/<name>, that is the definition's image,
	// with nothing to build on it.
	fromStandard
	// fromEnvironment is [Options.EnvironmentImage].
	fromEnvironment
)

// checkSteps refuses the options of the two steps no image is built from.
func (b *build) checkSteps() error {
	o := b.o
	if o.Registry != "" && !registryAddress.MatchString(o.Registry) {
		return refused(fmt.Errorf(textNotRegistry, shownValue(o.Registry)))
	}
	if o.EnvironmentImage != "" && !digestRef.MatchString(o.EnvironmentImage) {
		return refused(fmt.Errorf(textNotEnvImage, shownValue(o.EnvironmentImage)))
	}
	if t := o.EnvironmentTag; t != "" && (image.CheckRef(t) != nil || strings.Contains(t, "@")) {
		return refused(fmt.Errorf(textNotEnvTag, shownValue(t)))
	}
	return nil
}

// shownValue is v as an error prints it, printable, and with a secret in it hidden.
func shownValue(v string) string {
	return integration.Printable(exports.Value(v, false))
}

// chooseSource sets what the target step starts from and, for an image the environment
// step builds, whether the build keeps it apart, by the sharing rule: a definition of
// the image form, or one whose Dockerfile and build context are in .devcontainer/,
// with no local feature outside .devcontainer/, and none of [hostVariables] in image,
// build or features. The environment image then
// depends on its bytes alone, so other targets with the same definition can start from
// it.
func (b *build) chooseSource() {
	c := b.cfg
	imageForm := c.Build == nil || c.Build.Dockerfile == ""
	switch {
	case b.o.EnvironmentImage != "":
		b.source = fromEnvironment
		return
	case imageForm && len(c.Features) == 0 && b.standard(c.Image):
		b.source = fromStandard
		return
	}
	b.share, b.notShared = true, ""
	strs := []string{c.Image}
	for _, m := range b.set {
		if m.Name == "build" || m.Name == "features" {
			strs = append(strs, jsonStrings(m.Value)...)
		}
	}
	for _, s := range strs {
		if slices.ContainsFunc(hostVariables, func(v string) bool { return strings.Contains(s, v) }) {
			b.share, b.notShared = false, reasonVariable
			return
		}
	}
	if reason := outsideDefinition(b.repo, c, b.dockerfile); reason != "" {
		b.share, b.notShared = false, reason
	}
}

// outsideDefinition is why the environment image of c, whose Dockerfile [confine]
// resolved to dockerfile, reads a file of repo outside [definitionFolder]: a local
// feature, the Dockerfile or the build context outside it, as [textNotKept] says it; ""
// when it reads none. The configuration's own path is not checked.
func outsideDefinition(repo string, c *devcontainer.Config, dockerfile string) string {
	folder := path.Dir(c.Path)
	if localFeature(c, func(rel string) bool { return !inDefinition(repo, rel) }) {
		return reasonFeature
	}
	if c.Build == nil || c.Build.Dockerfile == "" {
		return ""
	}
	context := path.Dir(dockerfile)
	if c.Build.Context != "" {
		context = path.Join(folder, c.Build.Context)
	}
	switch {
	case !inDefinition(repo, dockerfile):
		return reasonDockerfile
	case !inDefinition(repo, context):
		return reasonContext
	}
	return ""
}

// localFeature reports whether c has a local feature, ./ or ../ and a path from the
// configuration's folder, whose path relative to the repository, with slashes, outside
// reports true for.
func localFeature(c *devcontainer.Config, outside func(rel string) bool) bool {
	folder := path.Dir(c.Path)
	for _, id := range c.Features {
		if (strings.HasPrefix(id, "./") || strings.HasPrefix(id, "../")) && outside(path.Join(folder, id)) {
			return true
		}
	}
	return false
}

// inDefinition reports whether rel, a path relative to repo with slashes, is
// [definitionFolder] or in it, as written and with its links followed, as [inside] has
// it.
func inDefinition(repo, rel string) bool {
	rel = path.Clean(rel)
	sub := "."
	if rel != definitionFolder {
		var ok bool
		if sub, ok = strings.CutPrefix(rel, definitionFolder+"/"); !ok {
			return false
		}
	}
	in, err := inside(filepath.Join(repo, definitionFolder), sub)
	return err == nil && in
}

// definitionFile is the configuration at the repository's root, the other object an
// environment_ref can be the id of.
const definitionFile = ".devcontainer.json"

// The errors of [BuiltWithin].
var (
	// ErrNotOnDisk is an object whose files on disk are not what the ref is the id of.
	ErrNotOnDisk = errors.New("the files on disk are not the object the environment_ref is the id of")
	// ErrOutside is an environment image built from a file outside the object.
	ErrOutside = errors.New("the environment image is built from a file outside the object the environment_ref is the id of")
)

// BuiltWithin returns nil when every file of repo that the environment image of its
// configuration is built from is in object, the repository's entry whose git object id
// is ref, the environment_ref: the folder .devcontainer, or the file .devcontainer.json.
// Only then does ref stand for the environment image, so a build may start from an image
// of that ref, or push one for it. It returns [ErrNotOnDisk] when object is not on disk
// what ref is the id of, by [onDisk]. It returns [ErrOutside] when the image reads
// another file: in the folder, the configuration, its Dockerfile, build context and
// local features must all be in .devcontainer/, links followed; as the file, the
// configuration is .devcontainer.json, with no Dockerfile and no local feature, since
// each is another file. Past the check on disk, it returns nil when repo has no
// configuration [Build] takes, since the build then stops before it starts from or keeps
// an environment image.
func BuiltWithin(repo, object, ref string) error {
	if !onDisk(repo, object, ref) {
		return ErrNotOnDisk
	}
	c, _, err := devcontainer.LoadMembers(repo, buildMembers)
	if err != nil || c == nil {
		return nil
	}
	dockerfile, err := confine(repo, c)
	if err != nil {
		return nil
	}
	within := false
	switch object {
	case definitionFolder:
		within = inDefinition(repo, c.Path) && outsideDefinition(repo, c, dockerfile) == ""
	case definitionFile:
		within = c.Path == definitionFile && dockerfile == "" && !localFeature(c, func(string) bool { return true })
	}
	if !within {
		return ErrOutside
	}
	return nil
}

// jsonStrings are the strings of raw, a JSON value: each member's name and each string,
// at any depth.
func jsonStrings(raw json.RawMessage) []string {
	var v any
	if json.Unmarshal(raw, &v) != nil {
		return nil
	}
	var out []string
	var walk func(any)
	walk = func(v any) {
		switch v := v.(type) {
		case string:
			out = append(out, v)
		case []any:
			for _, e := range v {
				walk(e)
			}
		case map[string]any:
			for k, e := range v {
				out = append(out, k)
				walk(e)
			}
		}
	}
	walk(v)
	return out
}

// baseRef is the image the definition's build starts from: image, or the image the
// Dockerfile's last stage, or build.target, starts from, as [dockerfileBase] has it, and
// the --platform of that image's FROM, "" for none. ok is false when there is none the
// build can read.
func (b *build) baseRef() (ref, platform string, ok bool) {
	ref = b.cfg.Image
	if b.dockerfile != "" {
		data, err := readDockerfile(b.repo, b.dockerfile)
		if err != nil {
			return "", "", false
		}
		if ref, platform, ok = dockerfileBase(data, b.cfg.Build.Target, b.cfg.Build.Args, b.engine); !ok {
			return "", "", false
		}
	}
	if _, ok := parseRef(ref); !ok || image.CheckRef(ref) != nil || strings.Contains(ref, "${") {
		return "", "", false
	}
	if platform != "" && !platformShape.MatchString(platform) {
		return "", "", false
	}
	return ref, platform, true
}

// resolveBase sets the result's base to the definition's base image by digest: pinned
// in the definition, or pulled, which prints a line. It prints a line when there is no
// base image to report. A pulled image stays on the engine, as BuildKit's cache keeps
// the images a build pulls.
func (b *build) resolveBase(ctx context.Context) error {
	ref, platform, ok := b.baseRef()
	if !ok {
		b.line(textNoBase)
		return nil
	}
	if pinned, ok := pinnedRef(ref); ok {
		b.res.Base = pinned
		return nil
	}
	start := time.Now()
	digest, err := b.pull(ctx, ref, platform)
	if err != nil {
		return err
	}
	b.res.Base = digest
	b.line(textPulledBase, integration.Printable(exports.Value(digest, false)), seconds(time.Since(start)))
	return nil
}

// standard reports whether ref is a standard image, under shared/ in [Options.Registry].
func (b *build) standard(ref string) bool {
	return b.o.Registry != "" && strings.HasPrefix(ref, b.o.Registry+"/shared/")
}

// The places where BuildKit and docker write the reference of an image they pulled, at
// the start of their line of why the pull failed: the rest of the line may hold what the
// image's registry answered, which [build.namesStandard] never reads.
var (
	// solveRefs is BuildKit's pull of a stage's base: `ERROR: failed to solve: <ref>:
	// failed to resolve source metadata for <ref>: `, "failed to build: " at most before
	// "failed to solve: ".
	solveRefs = regexp.MustCompile(`^ERROR: (?:failed to build: )?failed to solve: (\S+): failed to resolve source metadata for (\S+): `)
	// cacheKeyRef is BuildKit's pull of a COPY --from image: `ERROR: failed to solve:
	// failed to load cache key: <ref>: `.
	cacheKeyRef = regexp.MustCompile(`^ERROR: (?:failed to build: )?failed to solve: failed to load cache key: (\S+): `)
	// daemonRef is docker's pull: `Error response from daemon: pull access denied for
	// <name>, `.
	daemonRef = regexp.MustCompile(`^Error response from daemon: pull access denied for ([^,\s]+), `)
)

// namesStandard reports whether line, BuildKit's or docker's line of why a pull failed,
// is of a standard image, [build.standard]: the reference at the place they write it,
// [solveRefs], [cacheKeyRef] or [daemonRef], and nowhere else in the line.
func (b *build) namesStandard(line string) bool {
	if m := solveRefs.FindStringSubmatch(line); m != nil {
		return b.standard(m[1]) && b.standard(m[2])
	}
	for _, re := range []*regexp.Regexp{cacheKeyRef, daemonRef} {
		if m := re.FindStringSubmatch(line); m != nil {
			return b.standard(m[1])
		}
	}
	return false
}

// cliCause is [cliCause] of err for this build: a denial of a pull that BuildKit or docker
// made of a standard image, [build.namesStandard], is [CausePlatformFailed], as a denied
// pull of one by the build is, since Qory runs that registry. A standard image that its
// registry does not have stays [CauseCommandsFailed].
func (b *build) cliCause(err error) Cause {
	f, ok := errors.AsType[*failed](err)
	if ok && f.solve != "" && failureCause(f.solve) == CauseCommandsFailed && !stepExited.MatchString(f.solve) &&
		!foundNothing(f.solve) && imageDenied.MatchString(f.solve) && b.namesStandard(f.solve) {
		return CausePlatformFailed
	}
	return cliCause(err)
}

// pinnedRef is ref as name@sha256:digest when ref is by digest.
func pinnedRef(ref string) (string, bool) {
	r, ok := parseRef(ref)
	if !ok || !digestPart.MatchString(r.digest()) {
		return "", false
	}
	name, _, _ := cutName(ref)
	return name + r.digest(), true
}

// pullImage runs docker pull of ref, for platform when it is not "", its output to the
// log, and returns the command's error as it is.
func (b *build) pullImage(ctx context.Context, ref, platform string) error {
	args := []string{"pull"}
	if platform != "" {
		args = append(args, "--platform", platform)
	}
	return b.e.run(ctx, nil, b.o.Log, "docker", append(args, ref)...)
}

// pull pulls ref with [build.pullImage] and returns it by digest: pinned, or as docker
// image inspect's RepoDigests has it for ref's name.
func (b *build) pull(ctx context.Context, ref, platform string) (string, error) {
	shown := integration.Printable(exports.Value(ref, false))
	if err := b.pullImage(ctx, ref, platform); err != nil {
		if ctx.Err() != nil {
			return "", err
		}
		why, raw, missing := err.Error(), "", false
		if f, ok := errors.AsType[*failed](err); ok {
			if f.last != "" {
				why = f.last
			}
			raw, missing = f.raw, imageMissing(f.raw)
		}
		// An image the configuration names that its registry does not have or denies is the
		// configuration's; the caller of an environment image's pull sets the cause for it.
		if missing {
			return "", withCause(CauseCommandsFailed, &notFoundError{err: fmt.Errorf(textNoManifest, shown, integration.Printable(why))})
		}
		cause := failureCause(raw)
		// A standard image is in the instance's registry, which Qory runs: only a name it
		// does not have is the configuration's.
		if b.standard(ref) && !foundNothing(raw) {
			cause = CausePlatformFailed
		}
		return "", withCause(cause, fmt.Errorf(textNotPulled, shown, integration.Printable(why)))
	}
	if pinned, ok := pinnedRef(ref); ok {
		return pinned, nil
	}
	out, err := b.e.output(ctx, "docker", "image", "inspect", "--format", "{{json .RepoDigests}}", ref)
	if err != nil {
		return "", err
	}
	want, _ := parseRef(ref)
	var digests []string
	_ = json.Unmarshal(bytes.TrimSpace(out), &digests)
	for _, d := range digests {
		name, digest, _ := strings.Cut(d, "@")
		if r, ok := parseRef(name); ok && r.name() == want.name() && digestPart.MatchString("@"+digest) {
			return d, nil
		}
	}
	return "", fmt.Errorf(textNoDigest, shown)
}

// Docker's lines for an image its registry does not have, from Docker 26 to 29: the
// registry has no manifest for the tag or the digest, or no repository of the name;
// with the containerd image store, the reference resolves to nothing. A denied pull,
// an unreachable registry and a timeout match none of them.
var (
	manifestUnknown = regexp.MustCompile(`manifest for \S+ not found: manifest unknown: `)
	nameUnknown     = regexp.MustCompile(`repository \S+ not found: name unknown: `)
	notResolved     = regexp.MustCompile(`(?m)failed to resolve reference "([^"\s]+)": (\S+): not found$`)
)

// imageMissing reports whether out, the last line docker pull wrote on its standard
// error, is a pull of an image its registry does not have. The containerd line counts only with
// the same reference twice: another reference is a part of the image, not the image.
func imageMissing(out string) bool {
	if manifestUnknown.MatchString(out) || nameUnknown.MatchString(out) {
		return true
	}
	for _, m := range notResolved.FindAllStringSubmatch(out, -1) {
		if m[1] == m[2] {
			return true
		}
	}
	return false
}

// notFoundError is a pull of an image its registry does not have. It is
// [ErrImageMissing] once env is set, for the environment image alone.
type notFoundError struct {
	err error
	env bool
}

// Error is the pull's text.
func (e *notFoundError) Error() string { return e.err.Error() }

// Unwrap is the pull's error.
func (e *notFoundError) Unwrap() error { return e.err }

// Is reports whether target is [ErrImageMissing], for the environment image.
func (e *notFoundError) Is(target error) bool { return e.env && target == ErrImageMissing }

// takePulled pulls ref, the image the target step starts from, checks it as
// [build.checkLabel] checks a built image, prints the line format, with the image by
// digest and how long it took, and returns the image by digest.
func (b *build) takePulled(ctx context.Context, ref, format string) (string, error) {
	start := time.Now()
	digest, err := b.pull(ctx, ref, "")
	if err != nil {
		return "", err
	}
	if err := b.checkPulled(ctx, digest); err != nil {
		return "", err
	}
	b.line(format, integration.Printable(exports.Value(digest, false)), seconds(time.Since(start)))
	return digest, nil
}

// checkPulled refuses a pulled image as [build.checkLabel] refuses a built one, with
// texts that contain the image's reference. It removes nothing: the engine keeps what
// it pulled.
func (b *build) checkPulled(ctx context.Context, ref string) error {
	shown := integration.Printable(exports.Value(ref, false))
	c, err := b.inspectConfig(ctx, ref)
	if err != nil {
		return err
	}
	if widening := envWidening(c, b.o.Runtimes); len(widening) > 0 {
		return refused(fmt.Errorf(textPulledEnv, printables(widening), shown))
	}
	b.homeSet = homeSet(c.Env)
	asked, ok := b.labelAsks(c)
	switch {
	case !ok:
		return refused(fmt.Errorf(textPulledLabel, shown))
	case len(asked) > 0:
		return refused(fmt.Errorf(textPulledAsks, shown, list(asked)))
	}
	return nil
}

// keepEnvironment tags base, the environment step's image, as the environment image
// the build keeps, when the sharing rule allows, and prints a line either way. With
// [Options.NoEnvironment] it does neither.
func (b *build) keepEnvironment(ctx context.Context, base string) error {
	if b.o.NoEnvironment {
		return nil
	}
	if !b.share {
		b.line(textNotKept, b.notShared)
		return nil
	}
	tag := b.o.EnvironmentTag
	if tag == "" {
		tag = b.name + ":environment"
	}
	b.environment = tag
	if err := b.e.run(ctx, nil, b.o.Log, "docker", "tag", base, tag); err != nil {
		return err
	}
	b.line(textKept, integration.Printable(exports.Value(tag, false)))
	return nil
}
