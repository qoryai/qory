//go:build unix

package prebuild_test

import (
	"archive/tar"
	"bytes"
	"encoding/pem"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/qoryai/qory/internal/prebuild"
)

// mountFlags are the flags each RUN gets with env= on a secret mount, as one text.
const mountFlags = "--mount=type=secret,id=qory_ca,target=/run/qory/ca.pem,mode=0444" +
	" --mount=type=secret,id=qory_ca_path_1,env=SSL_CERT_FILE" +
	" --mount=type=secret,id=qory_ca_path_2,env=GIT_SSL_CAINFO" +
	" --mount=type=secret,id=qory_ca_path_3,env=NODE_EXTRA_CA_CERTS" +
	" --mount=type=secret,id=qory_ca_path_4,env=REQUESTS_CA_BUNDLE" +
	" --mount=type=secret,id=qory_ca_path_5,env=CURL_CA_BUNDLE" +
	" --mount=type=secret,id=qory_ca_path_6,env=AWS_CA_BUNDLE"

// shimBuild is the build.sh of the fake devcontainer: as devcontainer build 0.89.0 does,
// it runs each docker command through --docker-path, docker when it has none, and writes
// the Dockerfile that the file dockerfile-src names to a new folder of
// $TMPDIR/devcontainercli/container-features for buildx build. A failed build
// prints the result the command prints, with the command line in its message, and exits
// 1.
const shimBuild = `dp=docker; prev=
for a; do [ "$prev" = --docker-path ] && dp=$a; prev=$a; done
"$dp" buildx version > /dev/null || exit 1
"$dp" -v > /dev/null 2>&1 || true
cli="${TMPDIR%/}/devcontainercli/container-features/0.89.0-$$"; mkdir -p "$cli"
cp "$(cat ` + "`dirname $0`" + `/dockerfile-src)" "$cli/Dockerfile-with-features"
if ! "$dp" buildx build --load --build-arg BUILDKIT_INLINE_CACHE=1 -f "$cli/Dockerfile-with-features" -t x --target dev_containers_target_stage "$cli"; then
	printf '{"outcome":"error","message":"Command failed: %s buildx build --load -f %s"}\n' "$dp" "$cli/Dockerfile-with-features"
	exit 1
fi
`

// shimBuildx is the fake docker's buildx.sh: buildx version prints a version, and
// buildx build keeps its Dockerfile and the content of each secret, and runs the file
// buildx-build.sh.
func shimBuildx(f fakes) string {
	return `case "$2" in
version) echo "github.com/docker/buildx v0.38.0 0" ;;
build)
	prev=
	for a; do
		case "$prev" in
		-f) cp "$a" ` + f.dir + `/buildx-dockerfile ;;
		--secret) id=${a#id=}; id=${id%%,*}; cat "${a##*src=}" > ` + f.dir + `/secret-$id ;;
		esac
		prev=$a
	done
	if [ -f ` + f.dir + `/buildx-build.sh ]; then . ` + f.dir + `/buildx-build.sh; fi ;;
esac
`
}

// certsBuild sets up a build behind a wall with a bundle of authorities: the fakes run
// docker through the shim, the original docker configuration has the run's proxy, and
// the configuration builds the Dockerfile text, with a syntax line or not. It returns
// the options, the bundle's content and the folder the fakes log to.
func certsBuild(t *testing.T, config, dockerfile string, out io.Writer) (prebuild.Options, string, fakes) {
	t.Helper()
	f := newFakes(t)
	t.Setenv("DOCKER_CONFIG", originalDockerConfig(t, `{"proxies":{"default":{"httpsProxy":"http://172.30.0.1:3128","noProxy":"localhost"}}}`))
	t.Setenv("TMPDIR", t.TempDir())
	pem := "-----BEGIN CERTIFICATE-----\nthe run's authority\n-----END CERTIFICATE-----\n"
	bundle := filepath.Join(t.TempDir(), "ca-bundle.pem")
	if err := os.WriteFile(bundle, []byte(pem), 0o600); err != nil {
		t.Fatal(err)
	}
	repo := repository(t, config)
	if err := os.WriteFile(filepath.Join(repo, ".devcontainer", "Dockerfile"), []byte(dockerfile), 0o644); err != nil {
		t.Fatal(err)
	}
	f.set(t, "dockerfile-src", filepath.Join(repo, ".devcontainer", "Dockerfile"))
	f.set(t, "build.sh", shimBuild)
	f.set(t, "buildx.sh", shimBuildx(f))
	o := options(t, repo, out, io.Discard)
	o.Env, o.Walled, o.CABundle = os.Environ(), true, bundle
	return o, pem, f
}

// dockerfileConfig builds .devcontainer/Dockerfile.
const dockerfileConfig = `{"build": {"dockerfile": "Dockerfile"}, "onCreateCommand": "true"}`

// TestBuildBehindAWallGivesEachStepTheBundle is a build behind a wall with a bundle:
// devcontainer build runs docker through the shim, a link in the build's folder, which
// passes buildx version and docker -v on unchanged and gives buildx build a Dockerfile
// whose every RUN mounts the bundle and its path, with the secrets of both. The tools
// step's Dockerfile and docker build get the same. The folder and its files are the
// build's user's alone, and go with the build. The same build without a bundle runs
// docker as before.
func TestBuildBehindAWallGivesEachStepTheBundle(t *testing.T) {
	o, pem, f := certsBuild(t, dockerfileConfig, "FROM example.com/acme/base:1 AS one\nRUN echo one\nFROM example.com/acme/base:1\nrun [\"sh\", \"-c\", \"echo two\"]\n", io.Discard)
	f.set(t, "start.sh", `certs=$(sed -n 's/.*--docker-path \([^ ]*\)\/docker$/\1/p' `+f.dir+`/devcontainer.log)
{ stat -c '%a %n' "$certs" "$certs"/* 2>/dev/null || stat -f '%Lp %N' "$certs" "$certs"/*; } > `+f.dir+`/modes
readlink "$certs/docker" > `+f.dir+`/link
`)
	if _, err := prebuild.Build(t.Context(), o); err != nil {
		t.Fatalf("Build: %v", err)
	}
	build := f.calls("devcontainer")[len(f.calls("devcontainer"))-1]
	certs, ok := strings.CutSuffix(build[strings.LastIndex(build, " ")+1:], "/docker")
	if !strings.HasPrefix(build, "build ") || !strings.Contains(build, " --docker-path "+certs+"/docker") || !ok {
		t.Fatalf("devcontainer %s", build)
	}
	var buildx []string
	for _, l := range f.calls("docker") {
		if strings.HasPrefix(l, "buildx") || l == "-v" {
			buildx = append(buildx, l)
		}
	}
	secrets := "--secret id=qory_ca,src=" + certs + "/ca.pem"
	for i := 1; i <= 6; i++ {
		secrets += " --secret id=qory_ca_path_" + string(rune('0'+i)) + ",src=" + certs + "/ca-path"
	}
	if len(buildx) != 3 || buildx[0] != "buildx version" || buildx[1] != "-v" ||
		!strings.HasPrefix(buildx[2], "buildx build "+secrets+" --load --build-arg BUILDKIT_INLINE_CACHE=1 -f "+certs+"/Dockerfile-") || !strings.Contains(buildx[2], ".qory -t x ") {
		t.Errorf("docker ran\n%s", strings.Join(buildx, "\n"))
	}
	want := "FROM example.com/acme/base:1 AS one\nRUN " + mountFlags + " echo one\nFROM example.com/acme/base:1\nrun " + mountFlags + " [\"sh\", \"-c\", \"echo two\"]\n"
	if got := f.read("buildx-dockerfile"); got != want {
		t.Errorf("buildx build read\n%s\nwant\n%s", got, want)
	}
	if f.read("secret-qory_ca") != pem || f.read("secret-qory_ca_path_1") != "/run/qory/ca.pem" || f.read("secret-qory_ca_path_6") != "/run/qory/ca.pem" {
		t.Errorf("the secrets are %q and %q", f.read("secret-qory_ca"), f.read("secret-qory_ca_path_1"))
	}
	tools := ""
	for _, l := range f.calls("docker") {
		if strings.HasPrefix(l, "build --tag "+testName+":tools") {
			tools = l
		}
	}
	if !strings.Contains(tools, "/Dockerfile "+secrets+" ") {
		t.Errorf("the tools step ran docker %s", tools)
	}
	toolsFile := f.read("ctx-" + testName + "_tools/Dockerfile")
	// The link to the base's node, the install, the Docker engine and the check.
	if strings.Count(toolsFile, "RUN "+mountFlags+" ") != 4 || strings.Count(toolsFile, "RUN ") != 4 {
		t.Errorf("the tools step's Dockerfile is\n%s", toolsFile)
	}
	exe, _ := os.Executable()
	if link := strings.TrimSpace(f.read("link")); link != exe {
		t.Errorf("the link names %q, not the program that runs the build, %q", link, exe)
	}
	if modes := f.read("modes"); !strings.HasPrefix(modes, "700 ") || strings.Count(modes, "\n600 ") != 3 {
		t.Errorf("the folder's modes are\n%s", modes)
	}
	rewritten := buildx[2][strings.Index(buildx[2], " -f ")+4:]
	rewritten = rewritten[:strings.IndexByte(rewritten, ' ')]
	if _, err := os.Stat(rewritten); !strings.HasSuffix(rewritten, ".qory") || !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the rewritten Dockerfile %s is left: %v", rewritten, err)
	}
	if _, err := os.Stat(certs); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the folder %s is left: %v", certs, err)
	}

	// Without a bundle: no shim, no mount.
	o, _, f = certsBuild(t, dockerfileConfig, "FROM example.com/acme/base:1\nRUN echo one\n", io.Discard)
	o.CABundle = ""
	if _, err := prebuild.Build(t.Context(), o); err != nil {
		t.Fatalf("Build without a bundle: %v", err)
	}
	if calls := strings.Join(f.calls("devcontainer"), "\n") + strings.Join(f.calls("docker"), "\n"); strings.Contains(calls, "--docker-path") || strings.Contains(calls, "--secret") ||
		strings.Contains(f.read("dockerfiles"), "--mount=type=secret") {
		t.Errorf("a build without a bundle ran\n%s", calls)
	}
	if got := f.read("buildx-dockerfile"); got != "FROM example.com/acme/base:1\nRUN echo one\n" {
		t.Errorf("buildx build read %q", got)
	}
}

// TestBuildStopsWhenTheShimStops is a Dockerfile in which a RUN keyword runs on past its
// line, so the flags cannot follow it: the shim stops buildx build, and the build fails
// with the shim's line, not the command line devcontainer build prints. A buildx build
// that fails after the shim passed it on fails with devcontainer build's message, with
// docker, not the shim's path, as the program.
func TestBuildStopsWhenTheShimStops(t *testing.T) {
	o, _, f := certsBuild(t, dockerfileConfig, "FROM example.com/acme/base:1\nRU\\\nN echo one\n", io.Discard)
	_, err := prebuild.Build(t.Context(), o)
	want := "keep RUN keywords on one line and heredocs as <<NAME: qory could not mount the run's certificates"
	if err == nil || err.Error() != want || prebuild.CauseOf(err) != prebuild.CauseConfigRefused {
		t.Errorf("Build: %v, cause %q", err, prebuild.CauseOf(err))
	}
	if slices.ContainsFunc(f.calls("docker"), func(l string) bool { return strings.HasPrefix(l, "buildx build") }) {
		t.Error("docker buildx build ran")
	}

	o, _, f = certsBuild(t, dockerfileConfig, "FROM example.com/acme/base:1\nRUN echo one\n", io.Discard)
	f.set(t, "buildx-build.sh", "exit 1\n")
	_, err = prebuild.Build(t.Context(), o)
	if err == nil || !strings.HasPrefix(err.Error(), "devcontainer build did not build the image: Command failed: docker buildx build --load -f ") || prebuild.CauseOf(err) != prebuild.CausePlatformFailed {
		t.Errorf("Build: %v, cause %q", err, prebuild.CauseOf(err))
	}
}

// TestBuildRefusesAFrontendWithoutSecretMounts is a Dockerfile whose syntax line, or a
// build.args.BUILDKIT_SYNTAX, names a docker/dockerfile before 1.2: the build stops
// before it builds, with the line that says what to raise. Without a bundle, the same
// configurations build as before.
func TestBuildRefusesAFrontendWithoutSecretMounts(t *testing.T) {
	for _, c := range []struct{ config, dockerfile, want string }{
		{dockerfileConfig, "# syntax=docker/dockerfile:1.1\nFROM example.com/acme/base:1\nRUN echo one\n",
			"raise the syntax line of .devcontainer/Dockerfile to docker/dockerfile:1 or later: the build gives each RUN step the run's certificates through a secret mount, which docker/dockerfile:1.1 does not have"},
		{`{"build": {"dockerfile": "Dockerfile", "args": {"BUILDKIT_SYNTAX": "docker/dockerfile:1.0.1"}}}`, "FROM example.com/acme/base:1\nRUN echo one\n",
			"raise build.args.BUILDKIT_SYNTAX in .devcontainer/devcontainer.json to docker/dockerfile:1 or later: the build gives each RUN step the run's certificates through a secret mount, which docker/dockerfile:1.0.1 does not have"},
	} {
		o, _, f := certsBuild(t, c.config, c.dockerfile, io.Discard)
		_, err := prebuild.Build(t.Context(), o)
		var refused *prebuild.RefusedError
		if !errors.As(err, &refused) || err.Error() != c.want || prebuild.CauseOf(err) != prebuild.CauseConfigRefused {
			t.Errorf("Build: %v, cause %q\nwant %s", err, prebuild.CauseOf(err), c.want)
		}
		if len(f.read("devcontainer.log")) > 0 && strings.Contains(f.read("devcontainer.log"), "read-configuration") {
			t.Error("the build ran devcontainer read-configuration")
		}
		o, _, _ = certsBuild(t, c.config, c.dockerfile, io.Discard)
		o.CABundle = ""
		if _, err := prebuild.Build(t.Context(), o); err != nil {
			t.Errorf("Build without a bundle: %v", err)
		}
	}
	// A pin with secret mounts and no env= builds, with the ARG form.
	o, _, f := certsBuild(t, dockerfileConfig, "# syntax=docker/dockerfile:1.4\nFROM example.com/acme/base:1\nRUN echo one\n", io.Discard)
	if _, err := prebuild.Build(t.Context(), o); err != nil {
		t.Fatalf("Build: %v", err)
	}
	if got := f.read("buildx-dockerfile"); !strings.Contains(got, "\nARG SSL_CERT_FILE\n") || !strings.Contains(got, "RUN --mount=type=secret,id=qory_ca,target=/run/qory/ca.pem,mode=0444 echo one") {
		t.Errorf("buildx build read\n%s", got)
	}
}

// TestBuildSetsAnAddedCertificateVariable is a deployment's variable that the wall set to
// the run's bundle: each RUN step gets it beside Forager's, and an image that keeps the
// mount's path in it is refused. A variable set to another path is none of them.
func TestBuildSetsAnAddedCertificateVariable(t *testing.T) {
	o, _, f := certsBuild(t, dockerfileConfig, "FROM example.com/acme/base:1\nRUN echo one\n", io.Discard)
	o.Env = append(o.Env, "MY_TOOLS_CA="+o.CABundle, "OTHER_TOOLS_CA=/etc/other.pem")
	if _, err := prebuild.Build(t.Context(), o); err != nil {
		t.Fatalf("Build: %v", err)
	}
	want := "RUN " + mountFlags + " --mount=type=secret,id=qory_ca_path_7,env=MY_TOOLS_CA echo one\n"
	if got := f.read("buildx-dockerfile"); !strings.Contains(got, want) {
		t.Errorf("buildx build read\n%s\nwant\n%s", got, want)
	}
	f.set(t, "config", `{"Entrypoint":null,"Cmd":["/bin/sh"],"Env":["PATH=/usr/bin","MY_TOOLS_CA=/run/qory/ca.pem"]}`)
	if _, err := prebuild.Build(t.Context(), o); err == nil || !strings.HasPrefix(err.Error(), "remove the ENV lines that set MY_TOOLS_CA to a path under /run/qory/") {
		t.Errorf("Build of an image that keeps the path: %v", err)
	}
}

// TestBuildRefusesAnImageThatKeepsTheBundlesPath is an image whose environment sets
// two of the variables each step gets the bundle's path in to a path under /run/qory/,
// and two to other paths in the image: a build with a bundle refuses it and names the
// two, one without a bundle keeps it, and one with only the other paths
// keeps it.
func TestBuildRefusesAnImageThatKeepsTheBundlesPath(t *testing.T) {
	var out bytes.Buffer
	o, _, f := certsBuild(t, dockerfileConfig, "FROM example.com/acme/base:1\n", &out)
	imagePaths := `"REQUESTS_CA_BUNDLE=/etc/ssl/certs/ca-certificates.crt","NODE_EXTRA_CA_CERTS=/usr/local/share/extra.pem","SSL_CERT_DIR=/etc/ssl/certs"`
	f.set(t, "config", `{"Entrypoint":null,"Cmd":["/bin/sh"],"Env":["PATH=/usr/bin","GIT_SSL_CAINFO=/run/qory/ca.pem","SSL_CERT_FILE=/run/qory/../qory/x",`+imagePaths+`]}`)
	_, err := prebuild.Build(t.Context(), o)
	want := "remove the ENV lines that set GIT_SSL_CAINFO and SSL_CERT_FILE to a path under /run/qory/: that folder exists only during a RUN step; the image is removed"
	var refused *prebuild.RefusedError
	if !errors.As(err, &refused) || err.Error() != want || prebuild.CauseOf(err) != prebuild.CauseConfigRefused {
		t.Errorf("Build: %v, cause %q", err, prebuild.CauseOf(err))
	}
	o.CABundle = ""
	if _, err := prebuild.Build(t.Context(), o); err != nil {
		t.Errorf("Build without a bundle: %v", err)
	}
	o, _, f = certsBuild(t, dockerfileConfig, "FROM example.com/acme/base:1\n", &out)
	f.set(t, "config", `{"Entrypoint":null,"Cmd":["/bin/sh"],"Env":["PATH=/usr/bin",`+imagePaths+`]}`)
	if _, err := prebuild.Build(t.Context(), o); err != nil {
		t.Errorf("Build of an image whose variables point at its files: %v", err)
	}
}

// pemBlock is a PEM block of type CERTIFICATE that holds text.
func pemBlock(text string) string {
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: []byte(text)}))
}

// tarOf is a tar stream, as docker cp writes one, of a file named name that holds data.
func tarOf(t *testing.T, name, data string) string {
	t.Helper()
	var buf bytes.Buffer
	w := tar.NewWriter(&buf)
	if err := w.WriteHeader(&tar.Header{Name: name, Mode: 0o644, Size: int64(len(data)), Typeflag: tar.TypeReg}); err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write([]byte(data)); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.String()
}

// TestBuildTrustsTheBaseImagesAuthorities is a base image that keeps its authorities in
// the second file the wall reads, with an authority the system does not hold: each step gets the base image's
// authorities, then the run's, those of the run's bundle that the system the build runs
// on does not hold. The build reads them out of one container of the pulled base, which
// it removes, and the tools step gets the same file.
func TestBuildTrustsTheBaseImagesAuthorities(t *testing.T) {
	o, _, f := certsBuild(t, dockerfileConfig, "FROM example.com/acme/base:1\nRUN echo one\n", io.Discard)
	local := pemBlock("the system's authority")
	run := pemBlock("the run's authority")
	base := pemBlock("the system's authority") + pemBlock("the base image's added authority")
	if err := os.WriteFile(o.CABundle, []byte(local+run), 0o600); err != nil {
		t.Fatal(err)
	}
	system := filepath.Join(t.TempDir(), "cert.pem")
	if err := os.WriteFile(system, []byte(local), 0o644); err != nil {
		t.Fatal(err)
	}
	prebuild.SetLocalBundles(t, filepath.Join(t.TempDir(), "none.pem"), system)
	f.set(t, "cp_etc_pki_tls_certs_ca-bundle.crt", tarOf(t, "ca-bundle.crt", base))
	f.set(t, "cp_etc_ssl_ca-bundle.pem", tarOf(t, "ca-bundle.pem", pemBlock("not read")))
	if _, err := prebuild.Build(t.Context(), o); err != nil {
		t.Fatalf("Build: %v", err)
	}
	if got := f.read("secret-qory_ca"); got != base+run {
		t.Errorf("a step trusts\n%s\nwant\n%s", got, base+run)
	}
	var create, cp []string
	for _, l := range f.calls("docker") {
		if strings.HasPrefix(l, "create --name "+testName+"-ca ") {
			create = append(create, l)
		}
		if strings.HasPrefix(l, "cp --follow-link ") {
			cp = append(cp, l)
		}
	}
	want := "create --name " + testName + "-ca --pull never --entrypoint sh example.com/acme/base@sha256:" + baseDigest
	if len(create) != 1 || create[0] != want {
		t.Errorf("docker ran %q, want %q", create, want)
	}
	if len(cp) != 2 || cp[1] != "cp --follow-link "+testName+"-ca:/etc/pki/tls/certs/ca-bundle.crt -" {
		t.Errorf("docker ran %q", cp)
	}
	if !f.called("docker", "rm --force --volumes "+testName+"-ca") {
		t.Error("the container of the base is left")
	}
}

// TestBuildRefusesACacheFromReadAsAnOption is a build.cacheFrom entry, in each form, that
// buildx or the shim could read as -f: the build stops before it runs any docker build,
// with or without a bundle.
func TestBuildRefusesACacheFromReadAsAnOption(t *testing.T) {
	for _, cacheFrom := range []string{`"--file=w,type=registry,ref=acme/shop:cache"`, `["acme/shop:cache", "-f"]`} {
		config := `{"build": {"dockerfile": "Dockerfile", "cacheFrom": ` + cacheFrom + `}, "onCreateCommand": "true"}`
		for _, bundle := range []bool{true, false} {
			o, _, f := certsBuild(t, config, "FROM example.com/acme/base:1\nRUN echo one\n", io.Discard)
			if !bundle {
				o.CABundle = ""
			}
			_, err := prebuild.Build(t.Context(), o)
			want := "start each build.cacheFrom entry with an image or type=registry, not with -, in .devcontainer/devcontainer.json"
			var refused *prebuild.RefusedError
			if !errors.As(err, &refused) || err.Error() != want || prebuild.CauseOf(err) != prebuild.CauseConfigRefused {
				t.Errorf("%s, bundle %v: %v, cause %q", cacheFrom, bundle, err, prebuild.CauseOf(err))
			}
			if f.called("devcontainer", "build ") {
				t.Errorf("%s: devcontainer build ran", cacheFrom)
			}
		}
	}
}

// TestBuildWithoutDockerKeepsTheEnginesLine is a build behind a wall with a bundle on a
// machine whose PATH has no docker: it stops with the line a build without a bundle
// stops with, before it writes the shim's folder.
func TestBuildWithoutDockerKeepsTheEnginesLine(t *testing.T) {
	o, _, f := certsBuild(t, dockerfileConfig, "FROM example.com/acme/base:1\nRUN echo one\n", io.Discard)
	if err := os.Remove(f.path("docker")); err != nil {
		t.Fatal(err)
	}
	env := []string{}
	for _, kv := range o.Env {
		if !strings.HasPrefix(kv, "PATH=") {
			env = append(env, kv)
		}
	}
	o.Env = append(env, "PATH="+f.dir)
	_, withBundle := prebuild.Build(t.Context(), o)
	o.CABundle = ""
	_, without := prebuild.Build(t.Context(), o)
	if withBundle == nil || without == nil || withBundle.Error() != without.Error() || !strings.Contains(withBundle.Error(), "no docker command on the PATH") {
		t.Errorf("with a bundle: %v\nwithout: %v", withBundle, without)
	}
}

// TestBuildTrustsTheBaseItPulls is a base pinned by digest that the engine does not have
// before the build: the build pulls it as it pulls a base, creates its container without
// a pull, and each step trusts its authorities and the run's.
func TestBuildTrustsTheBaseItPulls(t *testing.T) {
	pinned := "example.com/acme/base@sha256:" + baseDigest
	var out bytes.Buffer
	o, _, f := certsBuild(t, dockerfileConfig, "FROM "+pinned+"\nRUN echo one\n", &out)
	run := pemBlock("the run's authority")
	if err := os.WriteFile(o.CABundle, []byte(run), 0o600); err != nil {
		t.Fatal(err)
	}
	prebuild.SetLocalBundles(t)
	base := pemBlock("the base image's added authority")
	f.set(t, "absent", "")
	f.set(t, "pull.sh", "touch "+f.dir+"/pulled\n")
	f.set(t, "cp_etc_ssl_certs_ca-certificates.crt", tarOf(t, "ca-certificates.crt", base))
	if _, err := prebuild.Build(t.Context(), o); err != nil {
		t.Fatalf("Build: %v", err)
	}
	if got := f.read("secret-qory_ca"); got != base+run {
		t.Errorf("a step trusts\n%s\nwant\n%s", got, base+run)
	}
	calls := strings.Join(f.calls("docker"), "\n")
	pull := strings.Index(calls, "pull "+pinned)
	create := strings.Index(calls, "create --name "+testName+"-ca --pull never --entrypoint sh "+pinned)
	if pull < 0 || create < pull {
		t.Errorf("docker ran\n%s", calls)
	}
	if !strings.Contains(out.String(), "build: pulled the base image "+pinned+" in ") {
		t.Errorf("the build printed\n%s", out.String())
	}
}

// TestBuildTrustsTheRunsBundleWithoutTheBase is a base image whose authorities the build
// cannot read: its pull fails, or its container is not created. Each step trusts the
// run's bundle, and the build's log says which image and why.
func TestBuildTrustsTheRunsBundleWithoutTheBase(t *testing.T) {
	pinned := "example.com/acme/base@sha256:" + baseDigest
	for _, c := range []struct{ name, file, why, reason string }{
		{"absent", "pull.sh", "echo 'Error response from daemon: manifest unknown' >&2; exit 1\n", "Error response from daemon: manifest unknown"},
		{"create-ca-fails", "", "", "Error response from daemon: No such image"},
	} {
		var log bytes.Buffer
		o, pem, f := certsBuild(t, dockerfileConfig, "FROM "+pinned+"\nRUN echo one\n", io.Discard)
		o.Log = &log
		f.set(t, c.name, "")
		if c.file != "" {
			f.set(t, c.file, c.why)
		}
		f.set(t, "cp_etc_ssl_certs_ca-certificates.crt", tarOf(t, "ca-certificates.crt", pemBlock("not read")))
		if _, err := prebuild.Build(t.Context(), o); err != nil {
			t.Fatalf("%s: Build: %v", c.name, err)
		}
		if got := f.read("secret-qory_ca"); got != pem {
			t.Errorf("%s: a step trusts %q", c.name, got)
		}
		if f.called("docker", "cp --follow-link") {
			t.Errorf("%s: docker cp ran", c.name)
		}
		want := "build: RUN steps trust the run's bundle, not the authorities of " + pinned + ", which qory could not read: " + c.reason + "\n"
		if !strings.Contains(log.String(), want) {
			t.Errorf("%s: the log is\n%s", c.name, log.String())
		}
	}
}

// TestBuildTrustsTheRunsBundleOverTheSecretLimit is a base image whose authorities, with
// the run's, are larger than a build secret can be: each step trusts the run's bundle,
// and the build's log says why.
func TestBuildTrustsTheRunsBundleOverTheSecretLimit(t *testing.T) {
	var log bytes.Buffer
	o, pem, f := certsBuild(t, dockerfileConfig, "FROM example.com/acme/base:1\nRUN echo one\n", io.Discard)
	o.Log = &log
	f.set(t, "cp_etc_ssl_certs_ca-certificates.crt", tarOf(t, "ca-certificates.crt", pemBlock(strings.Repeat("x", 400<<10))))
	if _, err := prebuild.Build(t.Context(), o); err != nil {
		t.Fatalf("Build: %v", err)
	}
	if got := f.read("secret-qory_ca"); got != pem {
		t.Errorf("a step trusts %d bytes", len(got))
	}
	want := "build: RUN steps trust the run's bundle, not the authorities of example.com/acme/base@sha256:" + baseDigest +
		", which qory could not read: its authorities and the run's are larger than 500 KiB, the most a build secret can be\n"
	if !strings.Contains(log.String(), want) {
		t.Errorf("the log is\n%s", log.String())
	}
}
