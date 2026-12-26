package prebuild

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/qoryai/forager/accesskey"
	"github.com/qoryai/forager/wall"
	"github.com/qoryai/qory/internal/exports"
	"github.com/qoryai/qory/internal/integration"
)

// How each RUN step of a build behind a wall gets the run's bundle of authorities: a
// secret mount at certsTarget, never in a layer, and, for that step only, the variables
// of [caNames] set to that path. Behind the wall the run's proxy ends TLS for the hosts it
// holds a credential for, so a step that fetches from one of them over HTTPS trusts the
// proxy's certificate only with the bundle.
const (
	// certsTarget is where a step has the bundle.
	certsTarget = "/run/qory/ca.pem"
	// certsID is the secret of the bundle, and certsPathID the start of the secrets
	// whose content is certsTarget, one for each of [caNames], numbered from 1.
	certsID     = "qory_ca"
	certsPathID = "qory_ca_path_"
)

// caNames are the variables a step gets set to [certsTarget], those that programs read
// for the authorities they trust: Forager's [wall.DefaultCAEnv], then each other variable
// of env, the build's environment, whose value is bundle, the path of the run's bundle.
// The wall sets those the deployment adds, wall.ca_env's and wall.ca_trust's, to that
// path. bundle is "" for a run with none.
func caNames(env []string, bundle string) []string {
	names := slices.Clone(wall.DefaultCAEnv)
	for _, kv := range env {
		if name, value, _ := strings.Cut(kv, "="); bundle != "" && value == bundle && !slices.Contains(names, name) {
			names = append(names, name)
		}
	}
	return names
}

// certsForm is how a Dockerfile's steps get the bundle, which depends on the Dockerfile
// frontend that builds it.
type certsForm int

const (
	// formNone is a frontend with no secret mount: the steps cannot get the bundle.
	formNone certsForm = iota
	// formArg is a frontend with secret mounts and no env= on them: each step mounts the
	// bundle, and an ARG after each FROM, which a --build-arg sets, gives the variables.
	// docker history shows the path, never the bundle.
	formArg
	// formEnv is a frontend with env= on a secret mount: each step mounts the bundle and
	// gets each variable from a secret whose content is the path.
	formEnv
)

// The versions of docker/dockerfile that the forms need: secret mounts came to the
// frontend's stable channel in 1.2.0, and to its experimental channel in
// 1.0.0-experimental; env= on a secret mount came in 1.10.0.
//
// shortcut: both versions are from the frontend's release notes as recalled, not from a
// source in this repository or its modules; check them against BuildKit's notes when a
// build with a pinned frontend fails on a mount.
const (
	secretMinor = 2
	envMinor    = 10
)

// frontendTag is a tag of docker/dockerfile with a version: a major, a minor and a
// patch, and a channel after a -, such as labs or experimental.
var frontendTag = regexp.MustCompile(`^([0-9]+)(?:\.([0-9]+))?(?:\.[0-9]+)?(?:-([A-Za-z0-9_.-]+))?$`)

// frontendForm is the form the frontend ref gives, a reference [officialFrontend]
// matches. No tag, latest, labs, a major of 1 alone and a version of 1.10 or later give
// [formEnv]. A version from 1.2 to 1.9, an experimental tag, and any tag or digest whose
// version is not known here give [formArg], which needs secret mounts alone. A version
// before 1.2 that is not experimental gives [formNone].
func frontendForm(ref string) certsForm {
	ref = strings.TrimPrefix(ref, "docker.io/")
	ref = strings.TrimPrefix(ref, "docker/dockerfile")
	ref, digest, _ := strings.Cut(ref, "@")
	tag := strings.TrimPrefix(ref, ":")
	switch {
	case tag == "" && digest == "", tag == "latest", tag == "labs":
		return formEnv
	case tag == "":
		return formArg
	}
	m := frontendTag.FindStringSubmatch(tag)
	if m == nil {
		return formArg
	}
	major, _ := strconv.Atoi(m[1])
	experimental := strings.Contains(m[3], "experimental")
	switch {
	case major > 1:
		return formEnv
	case major < 1:
		return formNone
	case experimental:
		return formArg
	case m[2] == "":
		return formEnv
	}
	minor, _ := strconv.Atoi(m[2])
	switch {
	case minor >= envMinor:
		return formEnv
	case minor >= secretMinor:
		return formArg
	}
	return formNone
}

// weakestForm is the form of the frontend of refs that gives the steps the least, and
// the reference that gives it; [formEnv] and "" for none.
func weakestForm(refs []string) (certsForm, string) {
	form, at := formEnv, ""
	for _, ref := range refs {
		if f := frontendForm(ref); f < form {
			form, at = f, ref
		}
	}
	return form, at
}

// certsMounts are the flags each RUN instruction gets in form, for names, the variables
// of [caNames].
func certsMounts(form certsForm, names []string) []string {
	out := []string{"--mount=type=secret,id=" + certsID + ",target=" + certsTarget + ",mode=0444"}
	if form == formEnv {
		for i, name := range names {
			out = append(out, "--mount=type=secret,id="+certsPathID+strconv.Itoa(i+1)+",env="+name)
		}
	}
	return out
}

// certsArgs are the arguments of docker build that the steps of form take the bundle
// from, for names as in [certsMounts]: the bundle's file, and, for [formEnv], a file
// holding [certsTarget] with no line break, or, for [formArg], the build arguments that
// set the variables.
func certsArgs(form certsForm, names []string, bundle, path string) []string {
	out := []string{"--secret", "id=" + certsID + ",src=" + bundle}
	for i, name := range names {
		if form == formEnv {
			out = append(out, "--secret", "id="+certsPathID+strconv.Itoa(i+1)+",src="+path)
		} else {
			out = append(out, "--build-arg", name+"="+certsTarget)
		}
	}
	return out
}

// errUnmounted is a build whose RUN steps cannot all get the mounts.
var errUnmounted = errors.New(textUnmounted)

// addMounts is data, a Dockerfile, with the flags of [certsMounts] after the keyword of
// each RUN instruction, ONBUILD RUN included, in every stage and in any case, and, for
// [formArg], an ARG of each of names after each FROM. Only the line of each keyword
// changes; exec form, here-documents and continued lines read as before. It returns
// [errUnmounted] for data with a here-document whose end the scan cannot find. It then
// reads the result again, and returns [errUnmounted] unless each RUN instruction starts
// with the flags, each FROM has the ARGs after it, and the result has as many RUN
// instructions as data.
func addMounts(data []byte, form certsForm, names []string) ([]byte, error) {
	flags := " " + strings.Join(certsMounts(form, names), " ")
	type insert struct {
		at   int
		text string
	}
	var inserts []insert
	runs := 0
	for _, in := range scanDockerfile(data) {
		if in.unread {
			return nil, errUnmounted
		}
		if i := runKeyword(in.words); i >= 0 {
			runs++
			if at := in.wordEnd(i); at >= 0 {
				inserts = append(inserts, insert{at, flags})
			}
		}
		if form == formArg && strings.EqualFold(in.words[0], "FROM") {
			text := ""
			if in.end == len(data) && (len(data) == 0 || data[len(data)-1] != '\n') {
				text = "\n"
			}
			for _, name := range names {
				text += "ARG " + name + "\n"
			}
			inserts = append(inserts, insert{in.end, text})
		}
	}
	var out []byte
	last := 0
	for _, ins := range inserts {
		out = append(out, data[last:ins.at]...)
		out = append(out, ins.text...)
		last = ins.at
	}
	out = append(out, data[last:]...)
	if !mounted(out, form, names, runs) {
		return nil, errUnmounted
	}
	return out, nil
}

// runKeyword is the index of the RUN keyword of an instruction's words: 0 for RUN, 1 for
// ONBUILD RUN, in any case; -1 for any other instruction.
func runKeyword(words []string) int {
	switch {
	case strings.EqualFold(words[0], "RUN"):
		return 0
	case strings.EqualFold(words[0], "ONBUILD") && len(words) > 1 && strings.EqualFold(words[1], "RUN"):
		return 1
	}
	return -1
}

// mounted reports whether data, a Dockerfile, has runs RUN instructions, each with the
// flags of form right after its keyword, and, for [formArg], the ARGs of names right
// after each FROM.
func mounted(data []byte, form certsForm, names []string, runs int) bool {
	flags := certsMounts(form, names)
	ins := scanDockerfile(data)
	n := 0
	for k, in := range ins {
		if i := runKeyword(in.words); i >= 0 {
			n++
			if len(in.words) < i+1+len(flags) || !slices.Equal(in.words[i+1:i+1+len(flags)], flags) {
				return false
			}
		}
		if form == formArg && strings.EqualFold(in.words[0], "FROM") {
			for j, name := range names {
				if k+1+j >= len(ins) || !slices.Equal(ins[k+1+j].words, []string{"ARG", name}) {
					return false
				}
			}
		}
	}
	return n == runs
}

// The words of the certificates' failures. Each is one format string.
const (
	// textOldFrontend is a frontend with no secret mount: where the build reads it, and
	// the frontend.
	textOldFrontend = "raise %s to docker/dockerfile:1 or later: the build gives each RUN step the run's certificates through a secret mount, which %s does not have"
	// textCertsEnv is an image whose environment keeps a path the mounts gave a step:
	// the names.
	textCertsEnv = "remove the ENV lines that set %s to a path under /run/qory/: that folder exists only during a RUN step; the image is removed"
	// textBaseNotRead is a base image whose authorities the build could not read, so the
	// steps trust the run's bundle: the base image, and why. It goes to the build's log.
	textBaseNotRead = prefix + "RUN steps trust the run's bundle, not the authorities of %s, which qory could not read: %s"
	// textUnmounted is a build whose RUN steps cannot all get the mounts.
	textUnmounted = "keep RUN keywords on one line and heredocs as <<NAME: qory could not mount the run's certificates"
)

// oldFrontend is the refusal of the frontend ref, which where reads it from.
func oldFrontend(where, ref string) error {
	return fmt.Errorf(textOldFrontend, where, ref)
}

// certsLeftInEnv are the variables of env, an image's environment, that keep a path
// the mounts gave a step: those of names, the variables of [caNames], whose value is
// under the folder of [certsTarget]. Any other value, such as the path of the system's
// bundle, is kept.
//
// Only [formArg] can leave one: its ARGs set the variables during the build, and an ENV
// line that reads them, such as ENV SSL_CERT_FILE=$SSL_CERT_FILE, writes the path into
// the image. [formEnv] gives the variables to the RUN step's process alone, where no
// ENV line reads them, and no form adds an ENV line.
func certsLeftInEnv(env, names []string) []string {
	var left []string
	for _, kv := range env {
		name, value, _ := strings.Cut(kv, "=")
		if slices.Contains(names, name) && !slices.Contains(left, name) && strings.HasPrefix(path.Clean(value)+"/", path.Dir(certsTarget)+"/") {
			left = append(left, name)
		}
	}
	return left
}

// bundleLimit is the most bytes of a base image's bundle the build reads, as the wall
// reads an image's.
const bundleLimit = 16 << 20

// localBundles are the files where the system the build runs on keeps its authorities,
// in order: [wall.BundleFiles]. A test replaces it.
var localBundles = wall.BundleFiles

// trustBase writes the bundle each step trusts, the shim's [shimBundle], for a build
// whose steps start from ref, an image, for platform, "" for the engine's: the
// authorities of ref's system, the first of [wall.BundleFiles] in it that holds one,
// then the run's, as the wall gives the agent's container its image's authorities and
// the run's. A step then trusts what the base image trusts, as it does without a wall.
// The run's are those of the run's bundle that the system the build runs on does not
// hold, the run's bundle being that system's authorities and the run's. It reads ref's
// file out of a container of ref that never starts, with one docker create, and docker
// cp until a file has an authority, and removes the container. A ref the engine does not
// have, such as a base pinned by digest, which the build pulls anyway, it first pulls as
// the build pulls a base, and the container never pulls. When ref is "" or its
// container gives no authority, the bundle stays the run's bundle; when the pull or the
// container fails, it does too, and the build's log says why.
func (b *build) trustBase(ctx context.Context, ref, platform string) error {
	if b.certs == "" || ref == "" {
		return nil
	}
	shown := integration.Printable(exports.Value(ref, false))
	unread := func(err error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if b.o.Log != nil {
			fmt.Fprintf(b.o.Log, textBaseNotRead+"\n", shown, commandLine(err))
		}
		return nil
	}
	if err := b.e.run(ctx, nil, io.Discard, "docker", "image", "inspect", "--format", "{{.Id}}", ref); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		start := time.Now()
		if err := b.pullImage(ctx, ref, platform); err != nil {
			return unread(err)
		}
		b.line(textPulledBase, shown, seconds(time.Since(start)))
	}
	name := b.name + "-ca"
	args := []string{"create", "--name", name}
	if platform != "" {
		args = append(args, "--platform", platform)
	}
	args = append(args, "--pull", "never", "--entrypoint", "sh", ref)
	err := b.e.run(ctx, nil, io.Discard, "docker", args...)
	defer b.e.clean(ctx, "rm", "--force", "--volumes", name)
	if err != nil {
		return unread(err)
	}
	var base []byte
	for _, p := range wall.BundleFiles() {
		out := &capped{max: bundleLimit}
		if err := b.e.run(ctx, nil, out, "docker", "cp", "--follow-link", name+":"+p, "-"); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			continue
		}
		if data, ok := firstFile(out.Bytes()); ok && bytes.Contains(data, []byte(pemCertificate)) {
			base = data
			break
		}
	}
	if base == nil {
		return nil
	}
	given, err := os.ReadFile(b.o.CABundle)
	if err != nil {
		return fmt.Errorf(textNoBundle, integration.Printable(reason(err)))
	}
	trusted := trustedBundle(given, localBundle(), base)
	if len(trusted) > secretLimit {
		return unread(errTooLarge)
	}
	return os.WriteFile(filepath.Join(b.certs, shimBundle), trusted, 0o600)
}

// secretLimit is the most bytes BuildKit takes in a secret: a step whose secret is
// larger fails.
//
// shortcut: BuildKit's source is not in this module's dependencies, so 500 KiB is
// MaxSecretSize of BuildKit's session/secrets as known, not as read; the Docker API's
// documentation in the module cache gives the same limit for a Swarm secret.
const secretLimit = 500 << 10

// errTooLarge is a base image's authorities, with the run's, over [secretLimit].
var errTooLarge = errors.New("its authorities and the run's are larger than 500 KiB, the most a build secret can be")

// commandLine is the reason a docker command failed: its last line, as [failed] keeps
// it, cut to printable text and with values and URLs hidden; the error's text when it
// has none.
func commandLine(err error) string {
	why := err.Error()
	if f, ok := errors.AsType[*failed](err); ok && f.last != "" {
		why = f.last
	}
	return integration.Printable(exports.HideValues(exports.HideURLs(exports.HideError(errors.New(why)).Error())))
}

// pemCertificate starts each authority of a bundle.
const pemCertificate = "-----BEGIN CERTIFICATE-----"

// capped is a buffer that takes at most max bytes, and fails a write past them.
type capped struct {
	bytes.Buffer
	max int
}

// Write adds p, or fails when p takes the buffer past max.
func (c *capped) Write(p []byte) (int, error) {
	if c.Len()+len(p) > c.max {
		return 0, errors.New("the file is larger than the build reads")
	}
	return c.Buffer.Write(p)
}

// firstFile is the content of the first regular file of stream, a tar stream as docker
// cp writes one. ok is false when it has none.
func firstFile(stream []byte) ([]byte, bool) {
	r := tar.NewReader(bytes.NewReader(stream))
	for {
		h, err := r.Next()
		if err != nil {
			return nil, false
		}
		if h.Typeflag == tar.TypeReg {
			data, err := io.ReadAll(r)
			return data, err == nil
		}
	}
}

// localBundle is the first of [localBundles] on the system the build runs on that
// holds an authority, nil for none.
func localBundle() []byte {
	for _, p := range localBundles() {
		if data, err := os.ReadFile(p); err == nil && bytes.Contains(data, []byte(pemCertificate)) {
			return data
		}
	}
	return nil
}

// trustedBundle is base, a base image's authorities, followed by the run's authorities:
// the certificates of given, the run's bundle, that local, the authorities of the
// system the build runs on, does not hold, and always its last block, the run's
// authority, which local may also hold. It is given unchanged when base holds no
// authority.
func trustedBundle(given, local, base []byte) []byte {
	if !bytes.Contains(base, []byte(pemCertificate)) {
		return given
	}
	held := map[string]bool{}
	for _, c := range certificates(local) {
		held[string(c.Bytes)] = true
	}
	out := slices.Clone(base)
	if !bytes.HasSuffix(out, []byte("\n")) {
		out = append(out, '\n')
	}
	run := certificates(given)
	if len(run) > 0 {
		delete(held, string(run[len(run)-1].Bytes))
	}
	for _, c := range run {
		if !held[string(c.Bytes)] {
			out = append(out, pem.EncodeToMemory(c)...)
		}
	}
	return out
}

// certificates are the PEM blocks of data whose type is CERTIFICATE.
func certificates(data []byte) []*pem.Block {
	var out []*pem.Block
	for {
		block, rest := pem.Decode(data)
		if block == nil {
			return out
		}
		if block.Type == "CERTIFICATE" {
			out = append(out, block)
		}
		data = rest
	}
}

// shimProgram is the program the docker shim's link names: the qory program that runs
// the build, which [Shim] runs when its name is docker. A test replaces it.
var shimProgram = os.Executable

// writeShim writes, in the new folder certs of the temporary folder, mode 0700, what
// each RUN step of the build takes the run's bundle from: a copy of [Options.CABundle],
// the file that holds [certsTarget], the link named docker to [shimProgram], and
// [shimSettings] with the docker program the build runs. Each file is mode 0600:
// docker reads a secret's file as the build's user.
func (b *build) writeShim() error {
	bundle, err := os.ReadFile(b.o.CABundle)
	if err != nil {
		return fmt.Errorf(textNoBundle, integration.Printable(reason(err)))
	}
	docker, ok := engine{env: b.buildEnv}.lookPath("docker")
	if !ok {
		return errNoCommand("docker")
	}
	program, err := shimProgram()
	if err != nil {
		return err
	}
	dir := filepath.Join(b.tmp, "certs")
	if err := os.Mkdir(dir, 0o700); err != nil {
		return err
	}
	s := shimFile{Docker: docker, Bundle: filepath.Join(dir, shimBundle), Path: filepath.Join(dir, shimPath), Names: b.caNames}
	settings, err := json.Marshal(s)
	if err != nil {
		return err
	}
	for _, f := range []struct {
		name string
		data []byte
	}{{shimBundle, bundle}, {shimPath, []byte(certsTarget)}, {shimSettings, settings}} {
		if err := os.WriteFile(filepath.Join(dir, f.name), f.data, 0o600); err != nil {
			return err
		}
	}
	if err := os.Symlink(program, filepath.Join(dir, shimName)); err != nil {
		return err
	}
	b.certs = dir
	return nil
}

// shimFailure is the line the shim wrote when it stopped the build, "" for none, and its
// cause: [CauseConfigRefused] when the shim wrote it to [shimCause], else
// [CausePlatformFailed].
func (b *build) shimFailure() (string, Cause) {
	if b.certs == "" {
		return "", CausePlatformFailed
	}
	data, err := os.ReadFile(filepath.Join(b.certs, shimFailed))
	if err != nil {
		return "", CausePlatformFailed
	}
	cause := CausePlatformFailed
	if c, err := os.ReadFile(filepath.Join(b.certs, shimCause)); err == nil && Cause(c) == CauseConfigRefused {
		cause = CauseConfigRefused
	}
	return integration.Printable(strings.TrimSpace(string(data))), cause
}

// removeWritten removes the Dockerfiles the shim wrote for devcontainer build: the
// files of the shim's folder whose name ends with [shimSuffix].
func (b *build) removeWritten() {
	if b.certs == "" {
		return
	}
	entries, _ := os.ReadDir(b.certs)
	for _, e := range entries {
		if e.Type().IsRegular() && strings.HasSuffix(e.Name(), shimSuffix) {
			_ = os.Remove(filepath.Join(b.certs, e.Name()))
		}
	}
}

// unshimmed is a line devcontainer build wrote with the shim's path as docker, as it
// writes it without the shim.
func (b *build) unshimmed(line string) string {
	if b.certs == "" {
		return line
	}
	return strings.ReplaceAll(line, filepath.Join(b.certs, shimName), shimName)
}

// checkFrontends refuses, in a build that gives its steps the run's bundle, a Dockerfile
// frontend with no secret mount, [formNone]: one that build.args.BUILDKIT_SYNTAX names,
// in any case, or a syntax line of the Dockerfile, as [checkFrontend] reads them.
func (b *build) checkFrontends() error {
	if b.certs == "" {
		return nil
	}
	c := b.cfg
	if c.Build != nil {
		for _, name := range slices.Sorted(mapKeys(c.Build.Args)) {
			key, v, _ := strings.Cut(name+"="+c.Build.Args[name], "=")
			if ref := firstWord(strings.TrimSpace(v)); strings.EqualFold(key, syntaxArg) && frontendForm(ref) == formNone {
				where := "build.args." + integration.Printable(accesskey.ShownName(name, false)) + " in " + c.Path
				return configRefused(oldFrontend(where, integration.Printable(ref)))
			}
		}
	}
	if b.dockerfile == "" {
		return nil
	}
	data, err := readDockerfile(b.repo, b.dockerfile)
	if err != nil {
		return configRefused(fmt.Errorf(textDockerfileUnread, c.Path, integration.Printable(exports.Value(b.dockerfile, false)), integration.Printable(exports.HideError(err).Error())))
	}
	if form, ref := weakestForm(syntaxes(data)); form == formNone {
		where := "the syntax line of " + integration.Printable(exports.Value(b.dockerfile, false))
		return configRefused(oldFrontend(where, integration.Printable(ref)))
	}
	return nil
}
