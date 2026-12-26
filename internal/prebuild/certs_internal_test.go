package prebuild

import (
	"encoding/pem"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/qoryai/forager/wall"
)

// envMounts and argMounts are the flags each RUN gets in each form, as one text.
var (
	envMounts = "--mount=type=secret,id=qory_ca,target=/run/qory/ca.pem,mode=0444" +
		" --mount=type=secret,id=qory_ca_path_1,env=SSL_CERT_FILE" +
		" --mount=type=secret,id=qory_ca_path_2,env=GIT_SSL_CAINFO" +
		" --mount=type=secret,id=qory_ca_path_3,env=NODE_EXTRA_CA_CERTS" +
		" --mount=type=secret,id=qory_ca_path_4,env=REQUESTS_CA_BUNDLE" +
		" --mount=type=secret,id=qory_ca_path_5,env=CURL_CA_BUNDLE" +
		" --mount=type=secret,id=qory_ca_path_6,env=AWS_CA_BUNDLE"
	argMounts = "--mount=type=secret,id=qory_ca,target=/run/qory/ca.pem,mode=0444"
	argLines  = "ARG SSL_CERT_FILE\nARG GIT_SSL_CAINFO\nARG NODE_EXTRA_CA_CERTS\nARG REQUESTS_CA_BUNDLE\nARG CURL_CA_BUNDLE\nARG AWS_CA_BUNDLE\n"
)

// unmounted is a Dockerfile without the flags addMounts adds.
func unmounted(text string) string {
	text = strings.ReplaceAll(text, " "+envMounts, "")
	text = strings.ReplaceAll(text, " "+argMounts, "")
	return strings.ReplaceAll(text, argLines, "")
}

// TestAddMountsToTheCLIsDockerfiles is the Dockerfiles devcontainer build 0.89.0 wrote in a
// real build: Dockerfile-with-features, of a build.dockerfile configuration with a local
// feature, whose Dockerfile has two stages, exec form, a here-document, a lower-case run
// with a continued line, ONBUILD RUN and an escape directive the command turned into a
// comment; and Dockerfile.extended, of an image configuration. The first is mounted as
// its .mounted file, and in each every RUN gets the flags and nothing else changes.
func TestAddMountsToTheCLIsDockerfiles(t *testing.T) {
	for name, runs := range map[string]int{"cli-Dockerfile-with-features": 9, "cli-Dockerfile.extended": 4} {
		data, err := os.ReadFile(filepath.Join("testdata", name))
		if err != nil {
			t.Fatal(err)
		}
		got, err := addMounts(data, formEnv, wall.DefaultCAEnv)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if n := strings.Count(string(got), envMounts); n != runs {
			t.Errorf("%s: %d RUN got the flags, want %d:\n%s", name, n, runs, got)
		}
		if unmounted(string(got)) != string(data) {
			t.Errorf("%s: more than the flags changed:\n%s", name, got)
		}
		if want, err := os.ReadFile(filepath.Join("testdata", name+".mounted")); err == nil && string(got) != string(want) {
			t.Errorf("%s is\n%s\nwant\n%s", name, got, want)
		}
	}
}

// TestAddMountsToEachForm is each form of a RUN instruction in hand-written Dockerfiles:
// each gets the flags after its keyword, on the keyword's line, and the rest is as
// written.
func TestAddMountsToEachForm(t *testing.T) {
	m := envMounts
	for _, c := range []struct{ name, in, want string }{
		{"shell", "FROM a\nRUN echo hi\n", "FROM a\nRUN " + m + " echo hi\n"},
		{"exec", "FROM a\nRUN [\"/bin/sh\", \"-c\", \"echo hi\"]\n", "FROM a\nRUN " + m + " [\"/bin/sh\", \"-c\", \"echo hi\"]\n"},
		{"lower case", "from a\nrun echo hi\n", "from a\nrun " + m + " echo hi\n"},
		{"indented", "FROM a\n  \tRUN echo hi\n", "FROM a\n  \tRUN " + m + " echo hi\n"},
		{"heredoc", "FROM a\nRUN <<EOF\nRUN not an instruction\nEOF\nRUN echo b\n",
			"FROM a\nRUN " + m + " <<EOF\nRUN not an instruction\nEOF\nRUN " + m + " echo b\n"},
		{"heredoc with tabs and quotes", "FROM a\nRUN <<-\"END\" sh\n\tRUN x\n\tEND\nRUN y\n",
			"FROM a\nRUN " + m + " <<-\"END\" sh\n\tRUN x\n\tEND\nRUN " + m + " y\n"},
		{"two heredocs", "FROM a\nRUN 3<<A cat /dev/fd/3 - <<B\nRUN 1\nA\nRUN 2\nB\nRUN z\n",
			"FROM a\nRUN " + m + " 3<<A cat /dev/fd/3 - <<B\nRUN 1\nA\nRUN 2\nB\nRUN " + m + " z\n"},
		{"continued", "FROM a\nRUN \\\n  echo a \\\n  # a comment\n  && echo b\n",
			"FROM a\nRUN " + m + " \\\n  echo a \\\n  # a comment\n  && echo b\n"},
		{"flags already", "FROM a\nRUN --network=none --mount=type=cache,target=/c echo\n",
			"FROM a\nRUN " + m + " --network=none --mount=type=cache,target=/c echo\n"},
		{"onbuild", "FROM a\nONBUILD RUN echo x\nonbuild  run echo y\n",
			"FROM a\nONBUILD RUN " + m + " echo x\nonbuild  run " + m + " echo y\n"},
		{"onbuild continued", "FROM a\nONBUILD \\\n RUN echo x\n", "FROM a\nONBUILD \\\n RUN " + m + " echo x\n"},
		{"onbuild other", "FROM a\nONBUILD COPY a b\n", "FROM a\nONBUILD COPY a b\n"},
		{"onbuild heredoc", "FROM a\nONBUILD RUN <<EOF\nRUN not an instruction\nEOF\nRUN b\n",
			"FROM a\nONBUILD RUN " + m + " <<EOF\nRUN not an instruction\nEOF\nRUN " + m + " b\n"},
		{"onbuild copy heredoc", "FROM a\nonbuild COPY <<EOF /f\nRUN not an instruction\nEOF\nRUN b\n",
			"FROM a\nonbuild COPY <<EOF /f\nRUN not an instruction\nEOF\nRUN " + m + " b\n"},
		{"quoted <<", "FROM a\nRUN echo \"see <<EOF here\" '<<END'\nRUN b\nEOF\n",
			"FROM a\nRUN " + m + " echo \"see <<EOF here\" '<<END'\nRUN " + m + " b\nEOF\n"},
		{"escaped quote before <<", "FROM a\nRUN echo \\\" <<EOF\nRUN x\nEOF\nRUN b\n",
			"FROM a\nRUN " + m + " echo \\\" <<EOF\nRUN x\nEOF\nRUN " + m + " b\n"},
		{"here-string", "FROM a\nRUN cat <<<x\nRUN b\n", "FROM a\nRUN " + m + " cat <<<x\nRUN " + m + " b\n"},
		{"stages", "FROM a AS one\nRUN one\nFROM b\nCOPY --from=one / /\nRUN two\n",
			"FROM a AS one\nRUN " + m + " one\nFROM b\nCOPY --from=one / /\nRUN " + m + " two\n"},
		{"escape comment", "ARG X=1\n# escape=`\nFROM a\nRUN echo a \\\n b\n", "ARG X=1\n# escape=`\nFROM a\nRUN " + m + " echo a \\\n b\n"},
		{"escape directive", "# escape=`\nFROM a\nRUN echo a `\n b\nRUN c:\\\n", "# escape=`\nFROM a\nRUN " + m + " echo a `\n b\nRUN " + m + " c:\\\n"},
		{"crlf", "FROM a\r\nRUN echo hi\r\n", "FROM a\r\nRUN " + m + " echo hi\r\n"},
		{"no line break at the end", "FROM a\nRUN echo hi", "FROM a\nRUN " + m + " echo hi"},
		{"no RUN", "FROM a\nCOPY x /x\n", "FROM a\nCOPY x /x\n"},
	} {
		got, err := addMounts([]byte(c.in), formEnv, wall.DefaultCAEnv)
		if err != nil || string(got) != c.want {
			t.Errorf("%s: %v\n%s\nwant\n%s", c.name, err, got, c.want)
		}
	}
}

// TestAddMountsForAFrontendWithoutEnv is the ARG form: each RUN gets the bundle's mount
// alone, and each FROM the ARGs, after its last line.
func TestAddMountsForAFrontendWithoutEnv(t *testing.T) {
	for _, c := range []struct{ name, in, want string }{
		{"stages", "# syntax=docker/dockerfile:1.4\nFROM a AS one\nRUN one\nfrom \\\n b\nRUN two\n",
			"# syntax=docker/dockerfile:1.4\nFROM a AS one\n" + argLines + "RUN " + argMounts + " one\nfrom \\\n b\n" + argLines + "RUN " + argMounts + " two\n"},
		{"FROM last, with no line break", "FROM a", "FROM a\n" + argLines},
	} {
		got, err := addMounts([]byte(c.in), formArg, wall.DefaultCAEnv)
		if err != nil || string(got) != c.want {
			t.Errorf("%s: %v\n%s\nwant\n%s", c.name, err, got, c.want)
		}
	}
}

// TestAddMountsStopsWhenARunIsLeftWithout is a RUN keyword the flags cannot follow on its
// line, split by a continued line: the result is checked, and the Dockerfile is refused.
func TestAddMountsStopsWhenARunIsLeftWithout(t *testing.T) {
	for _, in := range []string{
		"FROM a\nRU\\\nN echo hi\n", "FROM a\nONBUILD R\\\nUN echo hi\n",
		// Here-documents whose end BuildKit finds and the scan does not.
		"FROM a\nRUN cat <<EOF;\nRUN x\nEOF;\n", "FROM a\nRUN cat <<\"EOF'\nx\n",
		"FROM a\nRUN cat <<E\"O\"F\nx\nEOF\n", "FROM a\nCOPY <<$NAME /f\nx\n",
		"FROM a\nONBUILD ADD <<EOF; /f\nx\n", "FROM a\nRUN cat <<- EOF\nRUN x\n-\nEOF\n",
	} {
		if got, err := addMounts([]byte(in), formEnv, wall.DefaultCAEnv); !errors.Is(err, errUnmounted) {
			t.Errorf("%q: %v\n%s", in, err, got)
		}
	}
	if !mounted([]byte("FROM a\nRUN "+envMounts+" x\n"), formEnv, wall.DefaultCAEnv, 1) || mounted([]byte("FROM a\nRUN "+envMounts+" x\nRUN y\n"), formEnv, wall.DefaultCAEnv, 2) ||
		mounted([]byte("FROM a\nRUN "+envMounts+" x\n"), formEnv, wall.DefaultCAEnv, 2) || mounted([]byte("FROM a\nRUN "+argMounts+" x\n"), formArg, wall.DefaultCAEnv, 1) {
		t.Error("mounted does not check each RUN, the count and the ARGs")
	}
	if errUnmounted.Error() != "keep RUN keywords on one line and heredocs as <<NAME: qory could not mount the run's certificates" {
		t.Errorf("the line is %q", errUnmounted)
	}
}

// TestFrontendForm is the form of each pin of docker/dockerfile.
func TestFrontendForm(t *testing.T) {
	for ref, want := range map[string]certsForm{
		"docker/dockerfile":                         formEnv,
		"docker.io/docker/dockerfile:latest":        formEnv,
		"docker/dockerfile:labs":                    formEnv,
		"docker/dockerfile:1":                       formEnv,
		"docker/dockerfile:1-labs":                  formEnv,
		"docker/dockerfile:1.10":                    formEnv,
		"docker/dockerfile:1.10.0-rc1":              formEnv,
		"docker/dockerfile:1.17.1-labs":             formEnv,
		"docker/dockerfile:1.10@sha256:" + hex64():  formEnv,
		"docker/dockerfile:2":                       formEnv,
		"docker/dockerfile:1.9":                     formArg,
		"docker/dockerfile:1.2":                     formArg,
		"docker/dockerfile:1.4.3-labs":              formArg,
		"docker/dockerfile:1.1-experimental":        formArg,
		"docker/dockerfile:1.0.0-experimental":      formArg,
		"docker/dockerfile:1-experimental":          formArg,
		"docker/dockerfile:experimental":            formArg,
		"docker/dockerfile:master":                  formArg,
		"docker/dockerfile@sha256:" + hex64():       formArg,
		"docker/dockerfile:1.1":                     formNone,
		"docker/dockerfile:1.0.2":                   formNone,
		"docker.io/docker/dockerfile:1.1@sha256:00": formNone,
		"docker/dockerfile:0.1":                     formNone,
	} {
		if got := frontendForm(ref); got != want {
			t.Errorf("%s: %d, want %d", ref, got, want)
		}
	}
	if form, ref := weakestForm([]string{"docker/dockerfile:1", "docker/dockerfile:1.4", "docker/dockerfile:1.1", "docker/dockerfile:1.3"}); form != formNone || ref != "docker/dockerfile:1.1" {
		t.Errorf("weakestForm: %d %s", form, ref)
	}
	if form, ref := weakestForm(nil); form != formEnv || ref != "" {
		t.Errorf("weakestForm of none: %d %s", form, ref)
	}
}

// hex64 is a digest's 64 hexadecimal digits.
func hex64() string { return strings.Repeat("0a", 32) }

// cliFile writes text as a Dockerfile where devcontainer build writes one under tmp, in
// its folder name, and returns the file's path.
func cliFile(t *testing.T, tmp, name, text string) string {
	t.Helper()
	dir := filepath.Join(tmp, "devcontainercli", "container-features", "0.89.0-1")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

// TestShimArgsPassOtherCommandsOn is every docker command devcontainer build runs that is
// not a build: the shim passes each on unchanged, buildx version included.
func TestShimArgsPassOtherCommandsOn(t *testing.T) {
	for _, args := range [][]string{
		{"buildx", "version"}, {"-v"}, {"version", "--format", "{{.Server.Version}}"},
		{"inspect", "--type", "image", "example.com/acme/base:1"}, {"pull", "example.com/acme/base:1"}, {},
		{"--config", "build", "inspect", "x"}, {"image", "inspect", "build"}, {"buildx", "ls"},
	} {
		got, err := shimArgs(args, shimFile{Docker: "/usr/bin/docker"}, t.TempDir(), t.TempDir())
		if err != nil || !slices.Equal(got, args) {
			t.Errorf("%q: %q, %v", args, got, err)
		}
	}
}

// TestShimArgsMountABuildxBuild is docker buildx build with -f, --file and --file=, of
// each Dockerfile devcontainer build writes, and with a --cache-from and a --build-arg
// before it: the rewritten Dockerfile is a new file in the shim's folder, the original
// kept, and the command gets the secrets, then its arguments with the rewritten
// Dockerfile in place. A frontend pin of the Dockerfile or of BUILDKIT_SYNTAX before 1.10
// gets the ARG form.
func TestShimArgsMountABuildxBuild(t *testing.T) {
	tmp, dir := t.TempDir(), t.TempDir()
	s := shimFile{Docker: "/usr/bin/docker", Bundle: "/b/ca.pem", Path: "/b/ca-path", Names: wall.DefaultCAEnv}
	original := "FROM a\nRUN echo hi\n"
	file := cliFile(t, tmp, "Dockerfile-with-features", original)
	extended := cliFile(t, tmp, "Dockerfile.extended", original)
	envSecrets := "--secret id=qory_ca,src=/b/ca.pem --secret id=qory_ca_path_1,src=/b/ca-path --secret id=qory_ca_path_2,src=/b/ca-path " +
		"--secret id=qory_ca_path_3,src=/b/ca-path --secret id=qory_ca_path_4,src=/b/ca-path --secret id=qory_ca_path_5,src=/b/ca-path --secret id=qory_ca_path_6,src=/b/ca-path"
	written := regexp.MustCompile(regexp.QuoteMeta(dir) + `/Dockerfile-[0-9a-f]{16}\.qory`)
	for _, c := range []struct{ args, want string }{
		{"buildx build --load -f " + file + " -t x ctx", "buildx build " + envSecrets + " --load -f W -t x ctx"},
		{"buildx build --file " + extended + " ctx", "buildx build " + envSecrets + " --file W ctx"},
		{"buildx build --file=" + file + " ctx", "buildx build " + envSecrets + " --file=W ctx"},
		{"buildx build --cache-from -f --build-arg X=--file -f " + file + " ctx", "buildx build " + envSecrets + " --cache-from -f --build-arg X=--file -f W ctx"},
		{"buildx build -f " + file + " --cache-from --file=w,type=registry,ref=y ctx", "buildx build " + envSecrets + " -f W --cache-from --file=w,type=registry,ref=y ctx"},
	} {
		got, err := shimArgs(strings.Fields(c.args), s, dir, tmp)
		line := strings.Join(got, " ")
		out := written.FindString(line)
		if err != nil || out == "" || strings.Replace(line, out, "W", 1) != c.want {
			t.Errorf("%s:\n%q, %v\nwant %s", c.args, got, err, c.want)
			continue
		}
		if data, _ := os.ReadFile(out); string(data) != "FROM a\nRUN "+envMounts+" echo hi\n" {
			t.Errorf("the rewritten Dockerfile is %q", data)
		}
		if info, err := os.Lstat(out); err != nil || info.Mode().Perm() != 0o600 {
			t.Errorf("the rewritten Dockerfile: %v", err)
		}
	}
	if data, _ := os.ReadFile(file); string(data) != original {
		t.Errorf("the original changed: %q", data)
	}
	argSecrets := "--secret id=qory_ca,src=/b/ca.pem --build-arg SSL_CERT_FILE=/run/qory/ca.pem --build-arg GIT_SSL_CAINFO=/run/qory/ca.pem " +
		"--build-arg NODE_EXTRA_CA_CERTS=/run/qory/ca.pem --build-arg REQUESTS_CA_BUNDLE=/run/qory/ca.pem --build-arg CURL_CA_BUNDLE=/run/qory/ca.pem --build-arg AWS_CA_BUNDLE=/run/qory/ca.pem"
	got, err := shimArgs(strings.Fields("buildx build --build-arg buildkit_syntax=docker/dockerfile:1.4 -f "+file+" ctx"), s, dir, tmp)
	if err != nil || !strings.HasPrefix(strings.Join(got, " "), "buildx build "+argSecrets+" --build-arg buildkit_syntax=docker/dockerfile:1.4 -f ") {
		t.Errorf("%q, %v", got, err)
	}
	if data, _ := os.ReadFile(got[len(got)-2]); string(data) != "FROM a\n"+argLines+"RUN "+argMounts+" echo hi\n" {
		t.Errorf("the rewritten Dockerfile is %q", data)
	}
	pinned := cliFile(t, tmp, "Dockerfile-with-features", "# syntax=docker/dockerfile:1.4\n"+original)
	if got, err := shimArgs(strings.Fields("buildx build -f "+pinned+" ctx"), s, dir, tmp); err != nil || !slices.Contains(got, "--build-arg") {
		t.Errorf("a pin of 1.4: %q, %v", got, err)
	}
}

// TestShimArgsStopABuildTheyCannotMount is each docker build the shim does not run, with
// the line for its cause: a build in another form; no -f, two, a value of another
// option read as one, or one that names a file other than devcontainer build's
// Dockerfile, as a hostile build.cacheFrom or a link would; a frontend with no secret
// mount; a RUN left without the flags; and a rewritten file that cannot be created. A
// frontend with no secret mount and a RUN left without the flags are the repository's,
// config_refused; the others are qory's side, platform_failed.
func TestShimArgsStopABuildTheyCannotMount(t *testing.T) {
	tmp, dir := t.TempDir(), t.TempDir()
	good := cliFile(t, tmp, "Dockerfile-with-features", "FROM a\nRUN x\n")
	repo := filepath.Join(t.TempDir(), "Dockerfile-with-features")
	if err := os.WriteFile(repo, []byte("FROM a\nRUN x\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	other := "install Docker's buildx plugin in the prebuild image: qory gives certificates only to buildx builds"
	file := "check that qory and devcontainer build share TMPDIR: buildx did not get one Dockerfile under it"
	for args, want := range map[string]string{
		"build -f x .":                                   other,
		"builder build -f x .":                           other,
		"image build -f x .":                             other,
		"--config x build .":                             other,
		"-D --context=x builder build .":                 other,
		"--config x buildx build -f x .":                 other,
		"buildx --builder x build -f x .":                other,
		"buildx b -f x .":                                other,
		"-D buildx b .":                                  other,
		"buildx build .":                                 file,
		"buildx build -f":                                file,
		"buildx build -f - .":                            file,
		"buildx build -f " + good + " -f " + good + " .": file,
		"buildx build -f " + repo + " .":                 file,
		"buildx build --file=w,type=registry,ref=y -f " + good + " .":                                                              file,
		"buildx build -f " + tmp + "/devcontainercli/container-features/../container-features/0.89.0-1/Dockerfile-with-features .": file,
		"buildx build -f " + good + " --build-arg BUILDKIT_SYNTAX=docker/dockerfile:1.0 .":                                         "raise the build argument BUILDKIT_SYNTAX to docker/dockerfile:1 or later: the build gives each RUN step the run's certificates through a secret mount, which docker/dockerfile:1.0 does not have",
		"buildx build -f " + cliFile(t, tmp, "Dockerfile.extended", "# syntax=docker/dockerfile:1.1\nFROM a\nRUN x\n") + " .":      "raise the Dockerfile's syntax line to docker/dockerfile:1 or later: the build gives each RUN step the run's certificates through a secret mount, which docker/dockerfile:1.1 does not have",
	} {
		_, err := shimArgs(strings.Fields(args), shimFile{Docker: "/usr/bin/docker"}, dir, tmp)
		if err == nil || err.Error() != want {
			t.Errorf("%s: %v", args, err)
		}
		cause := CausePlatformFailed
		if strings.HasPrefix(want, "raise ") {
			cause = CauseConfigRefused
		}
		if got := CauseOf(err); got != cause {
			t.Errorf("%s: the cause is %q, want %q", args, got, cause)
		}
	}
	link := filepath.Join(tmp, "devcontainercli", "container-features", "0.89.0-2", "Dockerfile.extended")
	if err := os.MkdirAll(filepath.Dir(link), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(repo, link); err != nil {
		t.Fatal(err)
	}
	if _, err := shimArgs(strings.Fields("buildx build -f "+link+" ."), shimFile{}, dir, tmp); err == nil || !strings.HasPrefix(err.Error(), "check the folder TMPDIR is set to: qory could not read the Dockerfile devcontainer build wrote: ") || CauseOf(err) != CausePlatformFailed {
		t.Errorf("a link: %v", err)
	}
	split := cliFile(t, tmp, "Dockerfile-with-features", "FROM a\nRU\\\nN x\n")
	if _, err := shimArgs(strings.Fields("buildx build -f "+split+" ."), shimFile{}, dir, tmp); !errors.Is(err, errUnmounted) || CauseOf(err) != CauseConfigRefused {
		t.Errorf("a split RUN: %v", err)
	}
	cliFile(t, tmp, "Dockerfile-with-features", "FROM a\nRUN x\n")
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
	if os.Getuid() != 0 {
		if _, err := shimArgs(strings.Fields("buildx build -f "+good+" ."), shimFile{}, dir, tmp); err == nil || !strings.HasPrefix(err.Error(), "check the build's temporary folder: qory could not write the Dockerfile with the run's certificates: ") || CauseOf(err) != CausePlatformFailed {
			t.Errorf("a folder it cannot write: %v", err)
		}
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 0 {
		t.Errorf("the shim left %d files", len(entries))
	}
}

// TestWriteNewNeverWritesThroughALink is a link where the rewritten Dockerfile would go:
// the file is created only where nothing is, so the link's target is never written.
func TestWriteNewNeverWritesThroughALink(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(t.TempDir(), "target")
	if err := os.WriteFile(target, []byte("kept"), 0o600); err != nil {
		t.Fatal(err)
	}
	p, err := writeNew(dir, []byte("FROM a\n"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(p); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, p); err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_EXCL|noFollow, 0o600)
	if err == nil {
		f.Close()
		t.Error("a file was created through the link")
	}
	if data, _ := os.ReadFile(target); string(data) != "kept" {
		t.Errorf("the link's target holds %q", data)
	}
}

// TestShimRunsOnlyAsALinkInTheBuildsFolder is a program that Shim does not run as the
// shim: one not named docker, one named by a relative path, and one whose folder has no
// settings.
func TestShimRunsOnlyAsALinkInTheBuildsFolder(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, shimSettings), []byte(`{"docker":"/usr/bin/false"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, argv0 := range []string{filepath.Join(dir, "qory"), "docker", filepath.Join(t.TempDir(), "docker")} {
		if code, ok := Shim([]string{argv0, "buildx", "version"}); ok {
			t.Errorf("%s ran as the shim, status %d", argv0, code)
		}
	}
}

// TestCertsArgsMatchTheMounts is each secret id of the mounts, given once by certsArgs.
func TestCertsArgsMatchTheMounts(t *testing.T) {
	id := regexp.MustCompile(`id=([a-z0-9_]+)`)
	for _, form := range []certsForm{formEnv, formArg} {
		var mounts, secrets []string
		for _, m := range certsMounts(form, wall.DefaultCAEnv) {
			mounts = append(mounts, id.FindStringSubmatch(m)[1])
		}
		args := certsArgs(form, wall.DefaultCAEnv, "/b", "/p")
		for i := 0; i < len(args); i += 2 {
			if args[i] == "--secret" {
				secrets = append(secrets, id.FindStringSubmatch(args[i+1])[1])
			}
		}
		if !slices.Equal(mounts, secrets) {
			t.Errorf("form %d mounts %q and gives %q", form, mounts, secrets)
		}
	}
}

// TestTrustedBundle is the bundle a step trusts: the base image's authorities, a line
// break added when they end without one, then those of the run's bundle that the system
// the build runs on does not hold, and always the run bundle's last block, the run's
// authority; the run's bundle alone when the base has none.
func TestTrustedBundle(t *testing.T) {
	block := func(s string) string {
		return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: []byte(s)}))
	}
	local, run, other := block("system"), block("run"), block("other")
	base := strings.TrimSuffix(block("base"), "\n")
	for _, c := range []struct{ name, given, local, base, want string }{
		{"base and run", local + run, local, base, base + "\n" + run},
		{"no local", run, "", base, base + "\n" + run},
		{"two of the run's", local + run + other, local, base + "\n", base + "\n" + run + other},
		{"local ends with the run's authority", local + run, local + run, base, base + "\n" + run},
		{"no base", local + run, local, "", local + run},
		{"a base without an authority", local + run, local, "# empty\n", local + run},
	} {
		if got := string(trustedBundle([]byte(c.given), []byte(c.local), []byte(c.base))); got != c.want {
			t.Errorf("%s:\n%s\nwant\n%s", c.name, got, c.want)
		}
	}
}

// TestReadNoLinkStopsAtTheLimit is a Dockerfile larger than the limit: the read fails,
// so the build stops, rather than mounting a part of it; one at the limit is read whole.
func TestReadNoLinkStopsAtTheLimit(t *testing.T) {
	p := filepath.Join(t.TempDir(), "Dockerfile-with-features")
	if err := os.WriteFile(p, []byte(strings.Repeat("#", 2<<20)), 0o600); err != nil {
		t.Fatal(err)
	}
	if data, err := readNoLink(p, 2<<20); err != nil || len(data) != 2<<20 {
		t.Errorf("at the limit: %d bytes, %v", len(data), err)
	}
	if _, err := readNoLink(p, 1<<20); err == nil || err.Error() != "it is larger than 1 MiB" {
		t.Errorf("over the limit: %v", err)
	}
}
