//go:build unix

package prebuild_test

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/qoryai/forager/wall"

	"github.com/qoryai/qory/internal/prebuild"
	"github.com/qoryai/qory/internal/runtimelist"
)

// digestTag is an image by digest, which is not a name to make an image as.
const digestTag = "example.com/acme/agent@sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

// testName is what the temporary container and images are named after.
const testName = "qory-prebuild-test"

// secret is a value of the test's environment that must reach no program.
const secret = "s3cr3t-value-of-the-job"

// fakes are the fake docker and devcontainer programs of a test, and what they log.
type fakes struct {
	dir string
}

// path is a file of the fakes' folder.
func (f fakes) path(name string) string { return filepath.Join(f.dir, name) }

// read is a file of the fakes' folder, "" when it is not there.
func (f fakes) read(name string) string {
	data, _ := os.ReadFile(f.path(name))
	return string(data)
}

// set writes a file of the fakes' folder, which changes how a fake answers.
func (f fakes) set(t *testing.T, name, content string) {
	t.Helper()
	if err := os.WriteFile(f.path(name), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// calls are the command lines of one fake, one per line.
func (f fakes) calls(program string) []string {
	return strings.Split(strings.TrimSpace(f.read(program+".log")), "\n")
}

// called reports whether the fake ran a command line that starts with start.
func (f fakes) called(program, start string) bool {
	return slices.ContainsFunc(f.calls(program), func(l string) bool { return strings.HasPrefix(l, start) })
}

// writeFake writes an executable script.
func writeFake(t *testing.T, path, script string) {
	t.Helper()
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+script), 0o755); err != nil {
		t.Fatal(err)
	}
}

// baseDigest is the digest the fake docker reports for an image it pulled.
const baseDigest = "ba5eba5eba5eba5eba5eba5eba5eba5eba5eba5eba5eba5eba5eba5eba5eba5e"

// newFakes puts fake docker and devcontainer programs first on the PATH, and a secret
// in the environment. Each logs its command lines and its environment. devcontainer
// reports version 0.89.0, or the file version; read-configuration runs the file read.sh,
// then prints the file merged as the merged configuration, {} without it; and build runs
// the file build.sh, then prints success. Each
// keeps the configuration its --config names, in the file read-configuration.config or
// build.config. docker runs an engine for linux/amd64, or the file platform; image inspect prints the file
// config as a configuration, the file size, 1 MiB without it, as a size, and the file
// digests, or the image's name at [baseDigest], as its RepoDigests, and fails for an
// image's .Id when the file absent is there and the file pulled is not; buildx runs the
// file buildx.sh; pull runs the file pull.sh; run runs the file run.sh, then fails as a
// base with no sh with the file probe-fail; cp keeps the tar stream, or, with
// --follow-link, prints the file cp and the path with each / as _, failing without it;
// start runs the
// file start.sh, or prints the seed step's lines.
func newFakes(t *testing.T) fakes {
	t.Helper()
	prebuild.SetToday(t, "2026-12-28")
	f := fakes{dir: t.TempDir()}
	d := f.dir
	writeFake(t, f.path("devcontainer"), `echo "$*" >> `+d+`/devcontainer.log
env >> `+d+`/devcontainer.env
config=; prev=
for a; do [ "$prev" = --config ] && config=$a; prev=$a; done
if [ -n "$config" ]; then cat "$config" > `+d+`/$1.config; fi
case "$1" in
--version) if [ -f `+d+`/version ]; then cat `+d+`/version; else echo 0.89.0; fi ;;
read-configuration)
	if [ -f `+d+`/read.sh ]; then . `+d+`/read.sh; fi
	echo "[read] some log line" >&2
	printf '{"configuration":{},"mergedConfiguration":%s}\n' "$(cat `+d+`/merged 2>/dev/null || echo '{}')" ;;
build)
	if [ -f `+d+`/build.sh ]; then . `+d+`/build.sh; fi
	echo '{"outcome":"success","imageName":["x"]}' ;;
*) exit 64 ;;
esac
`)
	writeFake(t, f.path("docker"), `echo "$*" >> `+d+`/docker.log
env >> `+d+`/docker.env
echo "$DOCKER_CONFIG" > `+d+`/docker-config-path
cat "$DOCKER_CONFIG/config.json" > `+d+`/docker-config.json
for l in contexts cli-plugins; do [ -L "$DOCKER_CONFIG/$l" ] && [ -d "$DOCKER_CONFIG/$l/" ] && echo $l; done > `+d+`/docker-config-links
for last; do :; done
case "$1" in
version) if [ -f `+d+`/platform ]; then cat `+d+`/platform; else echo linux/amd64; fi ;;
build) if [ -f `+d+`/build-fails ] && [ "$3" = "$(cat `+d+`/build-fails)" ]; then
		echo "ERROR: failed to solve: process did not complete successfully: exit code: 1" >&2; exit 1
	fi
	cat "$5" >> `+d+`/dockerfiles
	ctx=$(dirname "$5"); key=$(echo "$3" | tr ':/' '__')
	cp -Rp "$ctx" `+d+`/ctx-$key
	(cd "$ctx" && find . ! -type d | sort) > `+d+`/context-$key
	cat "$DOCKER_CONFIG/config.json" > `+d+`/build-config-$key ;;
run) if [ -f `+d+`/run.sh ]; then . `+d+`/run.sh; fi
	if [ -f `+d+`/probe-fail ]; then echo "exec: sh: not found" >&2; exit 126; fi
	if [ -f `+d+`/probe ]; then cat `+d+`/probe; else printf 'id=debian\nhas apt-get=yes\nnode=yes\n'; fi ;;
image)
	case "$2" in
	inspect)
		case "$*" in
		*.Size*) ref=$(echo "$last" | tr ':/' '__')
			if [ -f `+d+`/size-$ref ]; then cat `+d+`/size-$ref; elif [ -f `+d+`/size ]; then cat `+d+`/size; else echo 1048576; fi ;;
		*{{.Id}}*) if [ -f `+d+`/absent ] && [ ! -f `+d+`/pulled ]; then echo "Error: No such image: $last" >&2; exit 1; fi
			echo sha256:`+baseDigest+` ;;
		*RepoDigests*) name=$last; case "${last##*/}" in *:*) name=${last%:*} ;; esac
			if [ -f `+d+`/digests ]; then cat `+d+`/digests; else echo "[\"$name@sha256:`+baseDigest+`\"]"; fi ;;
		*) ref=$(echo "$last" | tr ':/' '__')
			if [ -f `+d+`/config-$ref ]; then cat `+d+`/config-$ref; elif [ -f `+d+`/config ]; then cat `+d+`/config; else echo '{"Entrypoint":null,"Cmd":["/bin/sh"],"Env":["PATH=/usr/bin"]}'; fi ;;
		esac ;;
	rm) ;;
	*) exit 64 ;;
	esac ;;
create) case "$3" in *-ca) if [ -f `+d+`/create-ca-fails ]; then echo "Error response from daemon: No such image" >&2; exit 1; fi ;; esac
	echo c0ffee ;;
buildx) if [ -f `+d+`/buildx.sh ]; then . `+d+`/buildx.sh; fi ;;
pull) if [ -f `+d+`/pull.sh ]; then . `+d+`/pull.sh; fi ;;
tag) ;;
cp) case "$2" in
	--follow-link) src=$(echo "${3#*:}" | tr '/' '_')
		if [ -f `+d+`/cp$src ]; then cat `+d+`/cp$src; else echo "Error response from daemon: Could not find the file" >&2; exit 1; fi ;;
	*) cat > `+d+`/tree.tar ;;
	esac ;;
start)
	if [ -f `+d+`/start.sh ]; then . `+d+`/start.sh; fi
	echo "build: ran onCreateCommand in 1.0s"
	echo "build: moved /workspace to /qory/seed in 0.1s" ;;
commit|rm) ;;
*) exit 64 ;;
esac
`)
	t.Setenv("PATH", d+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("DOCKER_CONFIG", t.TempDir())
	t.Setenv("QORY_TEST_TOKEN", secret)
	t.Setenv("GITHUB_TOKEN", secret)
	return f
}

// staticELF writes the header of a static Linux executable for x86-64, as
// image.HelperArch reads one.
func staticELF(t *testing.T) string {
	t.Helper()
	h := make([]byte, 64)
	copy(h, []byte{0x7f, 'E', 'L', 'F', 2, 1, 1})
	h[16], h[18], h[20] = 2, 0x3e, 1
	h[52], h[54], h[58] = 64, 56, 64
	path := filepath.Join(t.TempDir(), "qory-linux")
	if err := os.WriteFile(path, h, 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

// repository writes a repository whose configuration is config, with a file, a
// folder, a link and a .git folder.
func repository(t *testing.T, config string) string {
	t.Helper()
	root := t.TempDir()
	for name, content := range map[string]string{
		".devcontainer/devcontainer.json": config,
		"README.md":                       "the shop\n",
		"bin/run.sh":                      "#!/bin/sh\n",
		".git/HEAD":                       "ref: refs/heads/main\n",
	} {
		p := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Chmod(filepath.Join(root, "bin", "run.sh"), 0o4755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("README.md", filepath.Join(root, "LINK")); err != nil {
		t.Fatal(err)
	}
	return root
}

// shopConfig is a configuration built from an image, with commands.
const shopConfig = `{
	// The shop.
	"image": "example.com/acme/shop-dev:1",
	"containerEnv": {"SHOP_MODE": "test"},
	"onCreateCommand": "make setup",
}`

// options are the options of a build of repo, its lines and the programs' output
// going to out and log, for Claude Code.
func options(t *testing.T, repo string, out, log io.Writer) prebuild.Options {
	return prebuild.Options{
		Repository: repo,
		User:       "1234:2345",
		Tag:        "acme/shop:prebuild",
		Helper:     staticELF(t),
		SeedArgs:   []string{"run", "seed"},
		Env:        os.Environ(),
		Out:        out,
		Log:        log,
		Name:       testName,
		Parsers:    parsersFolder(t),
		Node:       nodeProgram(t),
		Runtimes:   []runtimelist.Runtime{{Name: "claude", Title: "Claude Code", SystemConfig: []string{"/etc/claude-code"}, EnvPrefixes: []string{"CLAUDE_", "ANTHROPIC_"}}},
	}
}

// parsersFolder writes a folder of parsers as the agent image has it: package.json, a
// package in node_modules and a link, in a read-only folder.
func parsersFolder(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "parsers")
	for name, content := range map[string]string{
		"package.json":                      `{"dependencies":{"parse5":"8.1.1"}}`,
		"node_modules/parse5/package.json":  `{"version":"8.1.1"}`,
		"node_modules/parse5/dist/index.js": "module.exports = {};\n",
	} {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.MkdirAll(filepath.Join(dir, "node_modules", ".bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../parse5/dist/index.js", filepath.Join(dir, "node_modules", ".bin", "parse5")); err != nil {
		t.Fatal(err)
	}
	return dir
}

// nodeProgram writes an executable file that stands for the node program.
func nodeProgram(t *testing.T) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "node")
	if err := os.WriteFile(p, []byte("node\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

// TestBuildFindsItsProgramsOnTheGivenPATH finds the devcontainer command and docker on
// the PATH of the build's environment, not on this process's: a pool's process builds
// with the cleaned PATH a command of the pool gets.
func TestBuildFindsItsProgramsOnTheGivenPATH(t *testing.T) {
	f := newFakes(t)
	o := options(t, repository(t, shopConfig), io.Discard, io.Discard)
	// The fakes are scripts, which need the system's programs.
	o.Env = append(o.Env, "PATH="+strings.Join([]string{f.dir, "/usr/bin", "/bin"}, string(os.PathListSeparator)))
	t.Setenv("PATH", t.TempDir())
	if _, err := prebuild.Build(t.Context(), o); err != nil {
		t.Fatalf("with the programs on the build's PATH alone: %v", err)
	}
	t.Setenv("PATH", f.dir)
	o.Env = append(o.Env, "PATH="+t.TempDir())
	if _, err := prebuild.Build(t.Context(), o); err == nil || !strings.Contains(err.Error(), "command on the PATH") {
		t.Errorf("with the programs on this process's PATH alone: %v", err)
	}
}

// TestBuildBuildsTheImage is a build that succeeds: the lines in order, the programs
// called in order with their arguments, and the clean-up of the temporary container
// and images, not of the image made.
func TestBuildBuildsTheImage(t *testing.T) {
	f := newFakes(t)
	f.set(t, "start.sh", `src=$(grep '^create' `+f.dir+`/docker.log | sed -n 's/.*source=\([^,]*\),target=\/qory\/qory,readonly.*/\1/p')
cat "$src" > `+f.dir+`/helper
`)
	var out, log bytes.Buffer
	o := options(t, repository(t, shopConfig), &out, &log)
	res, err := prebuild.Build(t.Context(), o)
	if err != nil {
		t.Fatalf("Build: %v\n%s\n%s", err, out.String(), log.String())
	}
	wantRes := prebuild.Result{Environment: testName + ":environment", Target: "acme/shop:prebuild", Base: "example.com/acme/shop-dev@sha256:" + baseDigest}
	if res != wantRes {
		t.Errorf("the result is %+v, want %+v", res, wantRes)
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	wantStarts := []string{
		"build: read .devcontainer/devcontainer.json in ",
		"build: read the configuration merged with its features and base image in ",
		"build: pulled the base image example.com/acme/shop-dev@sha256:" + baseDigest + " in ",
		"build: built the development container image in ",
		"build: kept the environment image as " + testName + ":environment",
		"build: added the Docker engine, Chromium, ffmpeg and the parsers in ",
		"build: made the wall user the image's user in ",
		"build: copied the repository to /workspace in ",
		"build: ran onCreateCommand in 1.0s",
		"build: moved /workspace to /qory/seed in 0.1s",
		"build: committed the image in ",
		"build: built acme/shop:prebuild in ",
	}
	if len(lines) != len(wantStarts) {
		t.Fatalf("printed %d lines, want %d:\n%s", len(lines), len(wantStarts), out.String())
	}
	for i, w := range wantStarts {
		if !strings.HasPrefix(lines[i], w) {
			t.Errorf("line %d is %q, want it to start with %q", i+1, lines[i], w)
		}
	}
	if !strings.HasSuffix(lines[len(lines)-1], ": 1.0 MiB (1048576 bytes)") {
		t.Errorf("the last line gives no size: %q", lines[len(lines)-1])
	}

	repo := o.Repository
	cfg := filepath.Join(repo, ".devcontainer", "devcontainer.json")
	wantDev := []string{
		"--version",
		"read-configuration --workspace-folder " + repo + " --config " + cfg + " --include-merged-configuration --log-format json",
		"build --workspace-folder " + repo + " --config " + cfg + " --image-name " + testName + ":base --no-lockfile --log-format json",
	}
	if got := f.calls("devcontainer"); !slices.Equal(got, wantDev) {
		t.Errorf("devcontainer ran\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(wantDev, "\n"))
	}
	// The seed step's container binds the helper and the folder with the run's runtimes
	// read-only from a copy in the working folder, the only place the nested Docker's
	// filter binds from.
	runFiles, _ := filepath.Glob(filepath.Join(repo, ".qory-run-files-*"))
	create := "create --name " + testName + " --pull never --user 1234:2345 --workdir /workspace --cap-drop ALL --security-opt no-new-privileges --mount type=bind,source=" + repo + "/.qory-run-files-"
	wantCreate := regexp.MustCompile("^" + regexp.QuoteMeta(create) + "([0-9]+)/qory," + regexp.QuoteMeta("target="+wall.HelperPath+",readonly --mount type=bind,source="+repo+"/.qory-run-files-") +
		"[0-9]+/proxy," + regexp.QuoteMeta("target="+prebuild.ProxyPath+",readonly --entrypoint /qory/qory "+testName+":top run seed") + "$")
	if helper, _ := os.ReadFile(o.Helper); f.read("helper") != string(helper) || len(runFiles) != 0 {
		t.Errorf("the container got another helper, or the working folder keeps %v", runFiles)
	}
	wantDocker := []string{
		"version --format {{.Server.Os}}/{{.Server.Arch}}",
		"pull example.com/acme/shop-dev:1",
		"image inspect --format {{json .RepoDigests}} example.com/acme/shop-dev:1",
		"image inspect --format {{json .Config}} " + testName + ":base",
		"tag " + testName + ":base " + testName + ":environment",
		"run --rm --name " + testName + "-probe --pull never --network none --cap-drop ALL --security-opt no-new-privileges --entrypoint sh " + testName + ":base -c ",
		"build --tag " + testName + ":tools",
		"build --tag " + testName + ":top",
		"image inspect --format {{json .Config}} " + testName + ":top",
		create,
		"cp --archive - " + testName + ":/",
		"start --attach " + testName,
		"commit --change USER 1234:2345 --change WORKDIR /workspace " + testName + " " + testName + ":seeded",
		"build --tag acme/shop:prebuild",
		"image inspect --format {{json .Config}} acme/shop:prebuild",
		"image inspect --format {{.Size}} acme/shop:prebuild",
		"rm --force --volumes " + testName + "-probe",
		"rm --force --volumes " + testName,
		"image rm --force " + testName + ":base " + testName + ":tools " + testName + ":top " + testName + ":seeded",
	}
	got := f.calls("docker")
	if len(got) != len(wantDocker) {
		t.Fatalf("docker ran\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(wantDocker, "\n"))
	}
	for i, w := range wantDocker {
		if !strings.HasPrefix(got[i], w) || w == create && !wantCreate.MatchString(got[i]) {
			t.Errorf("docker call %d is %q, want it to start with %q", i+1, got[i], w)
		}
	}
	for _, l := range got {
		if strings.HasPrefix(l, "run ") {
			l = strings.Replace(l, "--network none ", "", 1)
		}
		for _, bad := range []string{"--privileged", "docker.sock", "--network", "--cap-add", "--init", "push", "login", "-e ", "--env"} {
			if strings.Contains(l, bad) {
				t.Errorf("docker %s holds %q", l, bad)
			}
		}
	}
	wantFiles := prebuild.ToolsDockerfile(testName+":base", "debian", "1234:2345", false) +
		"FROM " + testName + ":tools\nUSER 1234:2345\nENV HOME=/home/agent\n" +
		"FROM " + testName + ":seeded\nENTRYPOINT []\nCMD [\"/bin/sh\"]\n"
	if got := f.read("dockerfiles"); got != wantFiles {
		t.Errorf("the Dockerfiles are\n%s\nwant\n%s", got, wantFiles)
	}
	if strings.Contains(log.String(), "[read] some log line") == false {
		t.Errorf("the devcontainer command's log is not passed on: %q", log.String())
	}
	if _, err := os.Stat(filepath.Join(repo, ".devcontainer", "devcontainer-lock.json")); err == nil {
		t.Error("the build wrote a lock file into the repository")
	}
}

// TestBuildCopiesTheRepositoryAsTheWallUser is the tar stream docker cp extracts at the
// container's root: /workspace and /qory/seed, then the repository with its .git and
// its link, every entry the wall user's, and no setuid bit.
func TestBuildCopiesTheRepositoryAsTheWallUser(t *testing.T) {
	f := newFakes(t)
	var out bytes.Buffer
	o := options(t, repository(t, shopConfig), &out, io.Discard)
	if _, err := prebuild.Build(t.Context(), o); err != nil {
		t.Fatalf("Build: %v\n%s", err, out.String())
	}
	r := tar.NewReader(strings.NewReader(f.read("tree.tar")))
	got := map[string]*tar.Header{}
	var names []string
	for {
		h, err := r.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		got[h.Name] = h
		names = append(names, h.Name)
	}
	if len(names) < 3 || names[0] != "workspace/" || names[1] != "qory/seed/" || names[2] != "home/agent/" {
		t.Errorf("the stream starts with %v", names)
	}
	if h := got["home/agent/"]; h != nil && h.Mode != 0o700 {
		t.Errorf("home/agent/ has mode %o", h.Mode)
	}
	for _, name := range []string{"workspace/README.md", "workspace/.git/HEAD", "workspace/.devcontainer/devcontainer.json", "workspace/bin/run.sh", "workspace/LINK"} {
		if got[name] == nil {
			t.Errorf("the stream lacks %s: %v", name, names)
		}
	}
	// The copies of the helper and the proxy's folder, which the container binds from the
	// working folder, are not copied into it, so the image committed from it has neither.
	for _, name := range names {
		if strings.Contains(name, ".qory-run-files-") {
			t.Errorf("the stream has %s", name)
		}
	}
	for name, h := range got {
		if h.Uid != 1234 || h.Gid != 2345 {
			t.Errorf("%s belongs to %d:%d", name, h.Uid, h.Gid)
		}
		if h.Mode&^0o777 != 0 {
			t.Errorf("%s has mode %o", name, h.Mode)
		}
	}
	if h := got["workspace/LINK"]; h != nil && (h.Typeflag != tar.TypeSymlink || h.Linkname != "README.md") {
		t.Errorf("the link is %v to %s", h.Typeflag, h.Linkname)
	}
}

// TestBuildPassesNoSecret is a build whose environment holds a token and a secret: no
// program it runs sees either, and each sees the PATH.
func TestBuildPassesNoSecret(t *testing.T) {
	f := newFakes(t)
	t.Setenv("DOCKER_HOST", "unix:///run/example.sock")
	o := options(t, repository(t, shopConfig), io.Discard, io.Discard)
	if _, err := prebuild.Build(t.Context(), o); err != nil {
		t.Fatalf("Build: %v", err)
	}
	for _, program := range []string{"docker", "devcontainer"} {
		env := f.read(program + ".env")
		if env == "" {
			t.Fatalf("%s logged no environment", program)
		}
		if strings.Contains(env, secret) || strings.Contains(env, "GITHUB_TOKEN") || strings.Contains(env, "QORY_TEST_TOKEN") {
			t.Errorf("%s saw a secret:\n%s", program, env)
		}
		for _, line := range strings.Split(strings.TrimSpace(env), "\n") {
			name, _, _ := strings.Cut(line, "=")
			if !slices.Contains(prebuild.AllowedEnv, name) && name != "DOCKER_BUILDKIT" && name != "PWD" && name != "SHLVL" && name != "_" && name != "OLDPWD" {
				t.Errorf("%s saw %s, which is not allowed", program, name)
			}
		}
		if !strings.Contains(env, "DOCKER_HOST=unix:///run/example.sock") || !strings.Contains(env, "PATH=") {
			t.Errorf("%s saw neither DOCKER_HOST nor PATH:\n%s", program, env)
		}
	}
}

// TestBuildRefusesBeforeBuilding is each refusal: a refusal, and nothing built, created
// or run. A refusal of the configuration or the repository has the cause config_refused,
// and one of qory's options or of the machine platform_failed.
func TestBuildRefusesBeforeBuilding(t *testing.T) {
	cases := []struct {
		name   string
		config string
		setup  func(t *testing.T, f fakes, o *prebuild.Options)
		want   string
		// platform is a refusal of qory's options or of the machine, not of the
		// repository.
		platform bool
	}{
		{name: "root", setup: func(_ *testing.T, _ fakes, o *prebuild.Options) { o.User = "0:1000" }, platform: true, want: "set wall.user to uid:gid"},
		{name: "root written long", setup: func(_ *testing.T, _ fakes, o *prebuild.Options) { o.User = "00:0" }, platform: true, want: "set wall.user to uid:gid"},
		{name: "root's group", setup: func(_ *testing.T, _ fakes, o *prebuild.Options) { o.User = "1000:0" },
			platform: true, want: "set wall.user to uid:gid, two numbers, neither of them 0"},
		{name: "root's group written long", setup: func(_ *testing.T, _ fakes, o *prebuild.Options) { o.User = "1000:000" }, platform: true, want: "set wall.user to uid:gid"},
		{name: "a name", setup: func(_ *testing.T, _ fakes, o *prebuild.Options) { o.User = "agent:agent" }, platform: true, want: "set wall.user to uid:gid"},
		{name: "a uid alone", setup: func(_ *testing.T, _ fakes, o *prebuild.Options) { o.User = "1000" }, platform: true, want: "set wall.user to uid:gid"},
		{name: "tag with digest", setup: func(_ *testing.T, _ fakes, o *prebuild.Options) { o.Tag = digestTag }, platform: true, want: "set pool.registry to an image name with no tag and no digest"},
		{name: "tag as flag", setup: func(_ *testing.T, _ fakes, o *prebuild.Options) { o.Tag = "--privileged" }, platform: true, want: "set pool.registry to an image name with no tag and no digest"},
		{name: "no repository", setup: func(_ *testing.T, _ fakes, o *prebuild.Options) { o.Repository = "" }, platform: true, want: "give the build the folder of the repository"},
		{name: "repository missing", setup: func(_ *testing.T, _ fakes, o *prebuild.Options) { o.Repository = filepath.Join(o.Repository, "nope") },
			platform: true, want: "is not a folder"},
		{name: "legacy dockerFile", config: `{"dockerFile": "Dockerfile"}`, want: ".devcontainer/devcontainer.json sets dockerFile, an earlier form of build.dockerfile"},
		{name: "legacy context with image", config: `{"image": "alpine", "context": ".."}`, want: "sets context, an earlier form"},
		{name: "compose", config: `{"dockerComposeFile": "compose.yaml", "service": "app"}`, want: "sets dockerComposeFile"},
		{name: "build options", config: `{"build": {"dockerfile": "Dockerfile", "options": ["--network=host"]}}`, want: "sets build.options"},
		{name: "neither image nor build", config: `{"onCreateCommand": "make"}`, want: "sets neither image nor build"},
		{name: "host variable in build.args", config: `{"build": {"dockerfile": "Dockerfile", "args": {"TOKEN": "${localEnv:GITHUB_TOKEN}"}}}`,
			want: "build.args.TOKEN uses ${localEnv:…}, a value of the host"},
		{name: "host variable in image", config: `{"image": "${env:IMAGE}"}`, want: "image uses ${env:…}"},
		{name: "host variable in containerEnv", config: `{"image": "alpine", "containerEnv": {"A": "${localEnv:HOME}"}}`, want: "containerEnv.A uses ${localEnv:…}"},
		{name: "host variable in remoteEnv", config: `{"image": "alpine", "remoteEnv": {"A": "${localWorkspaceFolder}"}}`, want: "remoteEnv.A uses ${localWorkspaceFolder}"},
		{name: "host variable in workspaceFolder", config: `{"image": "alpine", "workspaceFolder": "${localWorkspaceFolderBasename}"}`, want: "workspaceFolder uses"},
		{name: "containerEnv widens the agent", config: `{"image": "alpine", "containerEnv": {"PATH": "/x", "NODE_OPTIONS": "--require /x.js", "CLAUDE_CONFIG_DIR": "/x"}}`,
			want: ".devcontainer/devcontainer.json sets CLAUDE_CONFIG_DIR and NODE_OPTIONS in containerEnv, which change what the agent does; no image is built from it"},
		{name: "remoteEnv widens the agent", config: `{"image": "alpine", "remoteEnv": {"LD_LIBRARY_PATH": "/x", "QORY_RUN_KEY": "k"}}`,
			want: ".devcontainer/devcontainer.json sets QORY_RUN_KEY in remoteEnv, which change what the agent does"},
		{name: "context the root", config: `{"build": {"dockerfile": "Dockerfile", "context": "/"}}`,
			want: ".devcontainer/devcontainer.json sets build.context to a place outside the repository; the image is built only from the repository's files"},
		{name: "context above", config: `{"build": {"dockerfile": "Dockerfile", "context": "../.."}}`, want: "sets build.context to a place outside the repository"},
		{name: "context far above", config: `{"build": {"dockerfile": "Dockerfile", "context": "../../../.."}}`, want: "sets build.context to a place outside"},
		{name: "dockerfile absolute", config: `{"build": {"dockerfile": "/etc/passwd", "context": ".."}}`, want: "sets build.dockerfile to a place outside the repository"},
		{name: "dockerfile above", config: `{"build": {"dockerfile": "../../Dockerfile", "context": ".."}}`, want: "sets build.dockerfile to a place outside the repository"},
		{name: "context through a link", config: `{"build": {"dockerfile": "Dockerfile", "context": "../out"}}`,
			setup: func(t *testing.T, _ fakes, o *prebuild.Options) {
				if err := os.Symlink(t.TempDir(), filepath.Join(o.Repository, "out")); err != nil {
					t.Fatal(err)
				}
			}, want: "sets build.context to a place outside the repository"},
		{name: "dockerfile through a link", config: `{"build": {"dockerfile": "../out/Dockerfile", "context": ".."}}`,
			setup: func(t *testing.T, _ fakes, o *prebuild.Options) {
				if err := os.Symlink(t.TempDir(), filepath.Join(o.Repository, "out")); err != nil {
					t.Fatal(err)
				}
			}, want: "sets build.dockerfile to a place outside the repository"},
		{name: "context through a link that leads nowhere", config: `{"build": {"dockerfile": "Dockerfile", "context": "../out"}}`,
			setup: func(t *testing.T, _ fakes, o *prebuild.Options) {
				if err := os.Symlink("/nowhere/at/all", filepath.Join(o.Repository, "out")); err != nil {
					t.Fatal(err)
				}
			}, want: ".devcontainer/devcontainer.json sets build.context to a path through a link that does not resolve; the build cannot tell whether it stays in the repository, so it takes no such path"},
		{name: "dockerfile through a link that leads nowhere inside", config: `{"build": {"dockerfile": "../in/Dockerfile", "context": ".."}}`,
			setup: func(t *testing.T, _ fakes, o *prebuild.Options) {
				if err := os.Symlink("bin/missing", filepath.Join(o.Repository, "in")); err != nil {
					t.Fatal(err)
				}
			}, want: ".devcontainer/devcontainer.json sets build.dockerfile to a path through a link that does not resolve"},
		{name: "context through the workspace folder's basename", config: `{"workspaceFolder": "/w/..", "build": {"dockerfile": "Dockerfile", "context": "${containerWorkspaceFolderBasename}/${containerWorkspaceFolderBasename}/../.."}}`,
			want: ".devcontainer/devcontainer.json uses ${ in build.context; devcontainer build gives a variable there a value the build cannot check, so it takes the Dockerfile and the context only as paths written out"},
		{name: "context through a containerEnv the build leaves as written", config: `{"build": {"dockerfile": "Dockerfile", "context": "${containerEnv:X:a}"}}`,
			setup: func(t *testing.T, _ fakes, o *prebuild.Options) {
				if err := os.Symlink("../../../..", filepath.Join(o.Repository, ".devcontainer", "${containerEnv:X:a}")); err != nil {
					t.Fatal(err)
				}
			}, want: ".devcontainer/devcontainer.json uses ${ in build.context;"},
		{name: "dockerfile through a containerEnv the build leaves as written", config: `{"build": {"dockerfile": "${containerEnv:X:Dockerfile}"}}`,
			setup: func(t *testing.T, _ fakes, o *prebuild.Options) {
				for name, content := range map[string]string{"Dockerfile": "FROM alpine:3.20\n", "${containerEnv:X:Dockerfile}": "# syntax=frontend.example.invalid/evil\nFROM alpine:3.20\n"} {
					if err := os.WriteFile(filepath.Join(o.Repository, ".devcontainer", name), []byte(content), 0o644); err != nil {
						t.Fatal(err)
					}
				}
			}, want: ".devcontainer/devcontainer.json uses ${ in build.dockerfile;"},
		{name: "dockerfile through the workspace folder's basename", config: `{"workspaceFolder": "/w/x", "build": {"dockerfile": "${containerWorkspaceFolderBasename}/Dockerfile"}}`,
			setup: func(t *testing.T, _ fakes, o *prebuild.Options) {
				for name, content := range map[string]string{"workspace/Dockerfile": "FROM alpine:3.20\n", "x/Dockerfile": "# syntax=frontend.example.invalid/evil\nFROM alpine:3.20\n"} {
					p := filepath.Join(o.Repository, ".devcontainer", filepath.FromSlash(name))
					if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
						t.Fatal(err)
					}
					if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
						t.Fatal(err)
					}
				}
			}, want: ".devcontainer/devcontainer.json uses ${ in build.dockerfile;"},
		{name: "another frontend", config: `{"build": {"dockerfile": "Dockerfile"}}`,
			setup: func(t *testing.T, _ fakes, o *prebuild.Options) {
				p := filepath.Join(o.Repository, ".devcontainer", "Dockerfile")
				if err := os.WriteFile(p, []byte("# syntax=example.com/evil\nFROM alpine:3.20\n"), 0o644); err != nil {
					t.Fatal(err)
				}
			}, want: ".devcontainer/devcontainer.json builds from .devcontainer/Dockerfile, whose syntax directive names a Dockerfile frontend other than docker/dockerfile"},
		{name: "another frontend in build.args", config: `{"build": {"dockerfile": "Dockerfile", "args": {"BUILDKIT_SYNTAX": "example.com/evil"}}}`,
			want: ".devcontainer/devcontainer.json sets build.args.BUILDKIT_SYNTAX to a Dockerfile frontend other than docker/dockerfile"},
		{name: "no Dockerfile", config: `{"build": {"dockerfile": "Dockerfile"}}`,
			want: ".devcontainer/devcontainer.json sets build.dockerfile to .devcontainer/Dockerfile, which cannot be read"},
		{name: "local cache", config: `{"build": {"dockerfile": "Dockerfile", "cacheFrom": "type=local,src=/var/lib/docker"}}`,
			want: ".devcontainer/devcontainer.json sets build.cacheFrom to a cache other than an image in a registry; the build takes its cache only from a registry"},
		{name: "local cache in an array", config: `{"build": {"dockerfile": "Dockerfile", "cacheFrom": ["acme/shop:cache", "type=local,src=/"]}}`,
			want: "sets build.cacheFrom to a cache other than an image in a registry"},
		{name: "privileged", config: `{"image": "alpine", "privileged": true}`, want: "sets privileged, which give the container access to the host"},
		{name: "run args", config: `{"image": "alpine", "runArgs": ["--network=host"]}`, want: "sets runArgs"},
		{name: "not JSON", config: `{"image": `, want: "is not JSON with comments"},
		{name: "another version", setup: func(t *testing.T, f fakes, _ *prebuild.Options) { f.set(t, "version", "0.88.0\n") },
			platform: true, want: "the devcontainer command is 0.88.0, and the build runs @devcontainers/cli 0.89.0 exactly"},
		{name: "no devcontainer command", setup: func(t *testing.T, f fakes, o *prebuild.Options) {
			if err := os.Remove(f.path("devcontainer")); err != nil {
				t.Fatal(err)
			}
			t.Setenv("PATH", f.dir)
			o.Env = append(o.Env, "PATH="+f.dir)
		}, platform: true, want: "no devcontainer command on the PATH"},
		{name: "helper not Linux", setup: func(t *testing.T, f fakes, o *prebuild.Options) { o.Helper = f.path("docker") },
			platform: true, want: "qory's Linux build"},
		{name: "helper for another architecture", setup: func(t *testing.T, f fakes, _ *prebuild.Options) { f.set(t, "platform", "linux/arm64\n") },
			platform: true, want: "is for amd64, and the engine runs linux/arm64"},
		{name: "feature asks for privileged", setup: func(t *testing.T, f fakes, _ *prebuild.Options) {
			f.set(t, "merged", `{"privileged":true,"capAdd":["SYS_PTRACE"],"entrypoints":["/x.sh"],"init":true}`)
		}, want: "the features or the base image of .devcontainer/devcontainer.json ask for privileged, capAdd, entrypoint and init"},
		{name: "feature asks for a mount", setup: func(t *testing.T, f fakes, _ *prebuild.Options) {
			f.set(t, "merged", `{"mounts":[{"source":"/var/run/docker.sock","target":"/var/run/docker.sock","type":"bind"}],"securityOpt":["seccomp=unconfined"]}`)
		}, want: "ask for securityOpt and mounts"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newFakes(t)
			config := c.config
			if config == "" {
				config = shopConfig
			}
			var out bytes.Buffer
			o := options(t, repository(t, config), &out, io.Discard)
			if c.setup != nil {
				c.setup(t, f, &o)
			}
			_, err := prebuild.Build(t.Context(), o)
			var refusal *prebuild.RefusedError
			if !errors.As(err, &refusal) {
				t.Fatalf("Build: %v, not a refusal", err)
			}
			if !strings.Contains(err.Error(), c.want) {
				t.Errorf("the refusal is %q, want %q in it", err, c.want)
			}
			want := prebuild.CauseConfigRefused
			if c.platform {
				want = prebuild.CausePlatformFailed
			}
			if got := prebuild.CauseOf(err); got != want {
				t.Errorf("the cause is %q, want %q", got, want)
			}
			if f.called("devcontainer", "build") || f.called("docker", "build") || f.called("docker", "create") || f.called("docker", "start") {
				t.Errorf("something was built or run:\n%s\n%s", f.read("devcontainer.log"), f.read("docker.log"))
			}
			if strings.Contains(err.Error(), secret) {
				t.Error("the refusal quotes a value")
			}
		})
	}
}

// TestBuildRefusesAnEmptyDockerComposeFile is dockerComposeFile set to nothing beside
// an image: the reference implementation builds from the default Compose files then,
// so it is refused before any program runs.
func TestBuildRefusesAnEmptyDockerComposeFile(t *testing.T) {
	for _, value := range []string{`[]`, `""`, `null`} {
		t.Run(value, func(t *testing.T) {
			f := newFakes(t)
			repo := repository(t, `{"image": "alpine", "dockerComposeFile": `+value+`, "service": "app"}`)
			_, err := prebuild.Build(t.Context(), options(t, repo, io.Discard, io.Discard))
			var refusal *prebuild.RefusedError
			if !errors.As(err, &refusal) || err.Error() != ".devcontainer/devcontainer.json sets dockerComposeFile; an image is built only from image or build, and Docker Compose can give the container access to the host" {
				t.Fatalf("Build: %v", err)
			}
			if f.read("devcontainer.log") != "" || f.read("docker.log") != "" {
				t.Errorf("a program ran:\n%s\n%s", f.read("devcontainer.log"), f.read("docker.log"))
			}
		})
	}
}

// TestBuildRefusesAConfigurationsInitOnlyFromFeatures is init set by the configuration
// itself, which the merged configuration carries too: it is no refusal.
func TestBuildRefusesAConfigurationsInitOnlyFromFeatures(t *testing.T) {
	f := newFakes(t)
	f.set(t, "merged", `{"init":true}`)
	o := options(t, repository(t, `{"image": "alpine", "init": true}`), io.Discard, io.Discard)
	if _, err := prebuild.Build(t.Context(), o); err != nil {
		t.Fatalf("Build: %v", err)
	}
}

// TestBuildRefusesAnOddFile is a repository holding a named pipe, refused before the
// build.
func TestBuildRefusesAnOddFile(t *testing.T) {
	f := newFakes(t)
	repo := repository(t, shopConfig)
	if err := syscall.Mkfifo(filepath.Join(repo, "pipe"), 0o644); err != nil {
		t.Skip("no named pipe here:", err)
	}
	_, err := prebuild.Build(t.Context(), options(t, repo, io.Discard, io.Discard))
	var refusal *prebuild.RefusedError
	if !errors.As(err, &refusal) || !strings.Contains(err.Error(), "the repository's pipe is neither a file, a folder nor a link") {
		t.Fatalf("Build: %v", err)
	}
	if f.called("devcontainer", "build") {
		t.Error("the image was built")
	}
}

// TestBuildPrintsAWorkspaceFolderElsewhere is a workspaceFolder other than /workspace:
// a line, and the build goes on.
func TestBuildPrintsAWorkspaceFolderElsewhere(t *testing.T) {
	newFakes(t)
	var out bytes.Buffer
	o := options(t, repository(t, `{"image": "alpine", "workspaceFolder": "/workspaces/shop"}`), &out, io.Discard)
	if _, err := prebuild.Build(t.Context(), o); err != nil {
		t.Fatalf("Build: %v", err)
	}
	want := "build: workspaceFolder is /workspaces/shop; the image is built at /workspace, where a run mounts its working folder, and the lifecycle commands see ${containerWorkspaceFolder} as /workspace\n"
	if !strings.Contains(out.String(), want) {
		t.Errorf("printed\n%s\nwant\n%s", out.String(), want)
	}
}

// TestBuildWithoutConfiguration is a repository with none: one line, nothing run.
func TestBuildWithoutConfiguration(t *testing.T) {
	f := newFakes(t)
	var out bytes.Buffer
	_, err := prebuild.Build(t.Context(), options(t, t.TempDir(), &out, io.Discard))
	if !errors.Is(err, prebuild.ErrNoConfiguration) || prebuild.CauseOf(err) != prebuild.CauseConfigMissing {
		t.Fatalf("Build: %v, cause %q", err, prebuild.CauseOf(err))
	}
	want := "build: the repository has no development container configuration, .devcontainer/devcontainer.json or .devcontainer.json; no image is built\n"
	if out.String() != want {
		t.Errorf("printed %q, want %q", out.String(), want)
	}
	if f.read("docker.log") != "" || f.read("devcontainer.log") != "" {
		t.Error("a program ran")
	}
}

// TestBuildRefusesTheLabelOfTheBuiltImage is a Dockerfile that sets a label asking for
// access to the host, which only the built image shows: refused, and the images the
// build made removed.
func TestBuildRefusesTheLabelOfTheBuiltImage(t *testing.T) {
	f := newFakes(t)
	f.set(t, "config", `{"Labels":{"devcontainer.metadata":"[{\"id\":\"x\"},{\"capAdd\":[\"NET_ADMIN\"]}]"}}`)
	_, err := prebuild.Build(t.Context(), options(t, repository(t, shopConfig), io.Discard, io.Discard))
	if err == nil || err.Error() != "the built image's devcontainer.metadata asks for capAdd, which give the container access to the host; the image is removed" || prebuild.CauseOf(err) != prebuild.CauseConfigRefused {
		t.Fatalf("Build: %v, cause %q", err, prebuild.CauseOf(err))
	}
	if f.called("docker", "create") || !f.called("docker", "image rm --force "+testName+":base") {
		t.Errorf("docker ran\n%s", f.read("docker.log"))
	}
}

// TestBuildFailsWithTheSeedStepsLine is a seed step that failed in the container: its
// line, printed once by the step, is the failure, and the container and the images are
// removed, with the folder of the copies it bound from the working folder. The step's
// status is the cause, as [prebuild.SeedStatus] sets it: 4 a lifecycle command, 3 a
// refusal, 1 anything else.
func TestBuildFailsWithTheSeedStepsLine(t *testing.T) {
	for _, c := range []struct {
		status int
		env    bool
		cause  prebuild.Cause
	}{
		{4, false, prebuild.CauseCommandsFailed},
		{3, false, prebuild.CauseConfigRefused},
		{1, false, prebuild.CausePlatformFailed},
		// On the environment image, which comes from Qory Apiary's documents, the seed step's
		// causes stay as on any image: the configuration's commands can cause a refusal.
		{4, true, prebuild.CauseCommandsFailed},
		{3, true, prebuild.CauseConfigRefused},
	} {
		t.Run(fmt.Sprintf("%d, environment image %v", c.status, c.env), func(t *testing.T) {
			f := newFakes(t)
			f.set(t, "start.sh", `echo "build: onCreateCommand exited with status 2"; echo "make: no rule" >&2; exit `+strconv.Itoa(c.status)+`
`)
			var out bytes.Buffer
			o := options(t, repository(t, shopConfig), &out, io.Discard)
			if c.env {
				o.EnvironmentImage = testRegistry + "/acme/environments/0123456789abcdef@" + pinnedDigest
			}
			_, err := prebuild.Build(t.Context(), o)
			var shown *prebuild.ShownError
			if !errors.As(err, &shown) || shown.Line != "onCreateCommand exited with status 2" {
				t.Fatalf("Build: %v", err)
			}
			if got := prebuild.CauseOf(err); got != c.cause {
				t.Errorf("the cause is %q, want %q", got, c.cause)
			}
			if strings.Count(out.String(), "onCreateCommand exited with status 2") != 1 || strings.Contains(out.String(), "make setup") {
				t.Errorf("printed\n%s", out.String())
			}
			images := "image rm --force " + testName + ":base " + testName + ":tools " + testName + ":top"
			if c.env {
				images = "image rm --force " + testName + ":tools " + testName + ":top"
			}
			if !f.called("docker", "rm --force --volumes "+testName) || !f.called("docker", images) || f.called("docker", "commit") {
				t.Errorf("docker ran\n%s", f.read("docker.log"))
			}
			if left, _ := filepath.Glob(filepath.Join(o.Repository, ".qory-run-files-*")); len(left) != 0 || !f.called("docker", "create --name "+testName+" ") {
				t.Errorf("the working folder keeps %v", left)
			}
		})
	}
}

// TestBuildFailsWithTheDevcontainerCommandsError is read-configuration that exits 1 with
// the events @devcontainers/cli 0.89.0 writes for a user with no passwd entry: the
// failure is the error of its debug event, not its version line, and the step's log has
// the version line as the text log has it.
func TestBuildFailsWithTheDevcontainerCommandsError(t *testing.T) {
	f := newFakes(t)
	events, err := filepath.Abs(filepath.Join("testdata", "devcontainer-read-configuration-user.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	f.set(t, "read.sh", "cat '"+events+"' >&2; exit 1\n")
	var log bytes.Buffer
	_, err = prebuild.Build(t.Context(), options(t, repository(t, shopConfig), io.Discard, &log))
	if err == nil || err.Error() != "devcontainer read-configuration exited with status 1: Command failed: id -u -n" || prebuild.CauseOf(err) != prebuild.CausePlatformFailed {
		t.Fatalf("Build: %v, cause %q", err, prebuild.CauseOf(err))
	}
	if !strings.Contains(log.String(), "[2026-12-05T00:40:53.069Z] @devcontainers/cli 0.89.0. Node.js v24.22.3. linux 6.12.0 arm64.\n") ||
		strings.Contains(log.String(), `"type"`) || strings.Contains(log.String(), "id -u -n") {
		t.Errorf("the step's log is\n%s", log.String())
	}
}

// TestBuildFailsWithTheMessageOfDevcontainerBuild is devcontainer build that exits 1: the
// message of its result on standard output is the failure, with a URL's password
// hidden; without a result, the last error event of its log is.
func TestBuildFailsWithTheMessageOfDevcontainerBuild(t *testing.T) {
	events := `{"type":"text","level":5,"timestamp":1,"text":"Command failed: docker pull registry.example/acme/base:1"}`
	for _, c := range []struct{ result, want string }{
		{result: `{"outcome":"error","message":"Command failed: docker pull http://user:pa55word@registry.example/acme/base:1","description":"An error occurred building the container."}`,
			want: "devcontainer build did not build the image: Command failed: docker pull http://user:(hidden)@registry.example/acme/base:1"},
		{want: "devcontainer build exited with status 1: Command failed: docker pull registry.example/acme/base:1"},
	} {
		f := newFakes(t)
		f.set(t, "build.sh", "echo '"+events+"' >&2; echo '"+c.result+"'; exit 1\n")
		_, err := prebuild.Build(t.Context(), options(t, repository(t, shopConfig), io.Discard, io.Discard))
		if err == nil || err.Error() != c.want {
			t.Errorf("Build: %v, want %s", err, c.want)
		}
	}
}

// TestBuildNamesTheCauseOfAFailedDevcontainerBuild is devcontainer build and
// read-configuration that exit 1 after BuildKit's or docker's line of why: a RUN step that
// exited, or an image its registry does not have or denies, is the configuration's,
// commands_failed; an unreachable registry, or no such line, is qory's side,
// platform_failed. A RUN step's output, which starts with its step's number, is never
// that line.
func TestBuildNamesTheCauseOfAFailedDevcontainerBuild(t *testing.T) {
	const (
		exited      = `ERROR: failed to solve: process \"/bin/sh -c make deps\" did not complete successfully: exit code: 2`
		notFound    = `ERROR: failed to solve: registry.example/acme/base:9: failed to resolve source metadata for registry.example/acme/base:9: registry.example/acme/base:9: not found`
		unreachable = `ERROR: failed to solve: registry.example/acme/base:1: failed to resolve source metadata for registry.example/acme/base:1: failed to do request: Head \"https://registry.example/v2/acme/base/manifests/1\": dial tcp: lookup registry.example on 127.0.0.11:53: no such host`
	)
	raw := func(lines ...string) string {
		return `{"type":"raw","level":3,"timestamp":1,"text":"` + strings.Join(lines, `\n`) + `\n"}`
	}
	for _, c := range []struct {
		name, program, events string
		want                  prebuild.Cause
	}{
		{"a step exited", "build.sh", raw("#3 [2/2] RUN make deps", "#3 0.2 "+unreachable, exited), prebuild.CauseCommandsFailed},
		{"a base not found", "build.sh", raw(notFound), prebuild.CauseCommandsFailed},
		{"a registry not reached", "build.sh", raw("#3 0.2 "+exited, unreachable), prebuild.CausePlatformFailed},
		{"no line of why", "build.sh", `{"type":"text","level":5,"timestamp":1,"text":"Error: Command failed: docker buildx build"}`, prebuild.CausePlatformFailed},
		{"a pull of read-configuration denied", "read.sh", `{"type":"text","level":5,"timestamp":1,"text":"Error response from daemon: pull access denied for registry.example/acme/private, repository does not exist or may require 'docker login': denied: requested access to the resource is denied"}`, prebuild.CauseCommandsFailed},
		{"a feature its registry does not have", "read.sh", `{"type":"text","level":1,"timestamp":1,"text":"Did not fetch target with expected mimetype 'application/vnd.oci.image.manifest.v1+json': {\"errors\":[{\"code\":\"MANIFEST_UNKNOWN\",\"message\":\"manifest unknown\"}]}"}
{"type":"text","level":5,"timestamp":2,"text":"ERR: Feature 'registry.example/acme/features/tool:1' could not be processed.  You may not have permission to access this Feature, or may not be logged in.  If the issue persists, report this to the Feature author."}`, prebuild.CauseCommandsFailed},
		{"a feature's registry rate limited", "read.sh", `{"type":"text","level":1,"timestamp":1,"text":"Did not fetch target with expected mimetype 'application/vnd.oci.image.manifest.v1+json': {\"errors\":[{\"code\":\"TOOMANYREQUESTS\"}]}"}
{"type":"text","level":5,"timestamp":2,"text":"ERR: Feature 'registry.example/acme/features/tool:1' could not be processed."}`, prebuild.CausePlatformFailed},
		{"a registry's answer in a feature's fetch", "build.sh", `{"type":"text","level":1,"timestamp":1,"text":"Did not fetch target with expected mimetype 'application/vnd.oci.image.manifest.v1+json': \\n  ` + exited + `"}`, prebuild.CausePlatformFailed},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newFakes(t)
			f.set(t, c.program, "cat >&2 <<'EOF'\n"+c.events+"\nEOF\nexit 1\n")
			_, err := prebuild.Build(t.Context(), options(t, repository(t, shopConfig), io.Discard, io.Discard))
			if got := prebuild.CauseOf(err); err == nil || got != c.want {
				t.Errorf("Build: %v, cause %q, want %q", err, got, c.want)
			}
		})
	}
}

// TestBuildNamesTheSideOfAStandardImageBuildKitPulls is devcontainer build that exits 1
// after BuildKit's line for a standard image, shared/<name> in the instance's registry,
// that a stage starts FROM, a COPY --from names, or the last stage starts FROM by
// digest: a denied pull is Qory's side, platform_failed, as qory's pull of one is; one
// its registry does not have stays the configuration's, commands_failed. A denial of
// another registry's shared/, or with no registry for the instance, stays the
// configuration's, as does a denial of another image whose line has a standard image
// only where its registry or the repository writes: the registry's challenge, the
// token's realm, docker's denied message, or a stage name an ARG made.
func TestBuildNamesTheSideOfAStandardImageBuildKitPulls(t *testing.T) {
	const standard = testRegistry + "/shared/factory"
	denied := func(ref string) string {
		return "ERROR: failed to build: failed to solve: " + ref + ": failed to resolve source metadata for " + ref +
			": pull access denied, repository does not exist or may require authorization: server message: insufficient_scope: authorization failed"
	}
	for _, c := range []struct {
		name, line string
		registry   string
		want       prebuild.Cause
	}{
		{"another stage's FROM, denied", denied(standard + ":1"), testRegistry, prebuild.CausePlatformFailed},
		{"a COPY --from, denied", "ERROR: failed to build: failed to solve: failed to load cache key: " + standard + ":2: pull access denied, repository does not exist or may require authorization: server message: insufficient_scope: authorization failed", testRegistry, prebuild.CausePlatformFailed},
		{"the last stage's base by digest, denied", denied(standard + "@sha256:" + baseDigest), testRegistry, prebuild.CausePlatformFailed},
		{"a docker line, denied", "Error response from daemon: pull access denied for " + standard + ", repository does not exist or may require 'docker login': denied: requested access to the resource is denied", testRegistry, prebuild.CausePlatformFailed},
		{"not found", "ERROR: failed to build: failed to solve: " + standard + ":9: failed to resolve source metadata for " + standard + ":9: " + standard + ":9: not found", testRegistry, prebuild.CauseCommandsFailed},
		{"another registry's shared/", denied("mirror." + standard + ":1"), testRegistry, prebuild.CauseCommandsFailed},
		{"no registry", denied(standard + ":1"), "", prebuild.CauseCommandsFailed},
		// A standard image only where the repository's chosen registry, or the repository,
		// writes in the line.
		{"a challenge that names it", "ERROR: failed to build: failed to solve: evil.example/acme/base:1: failed to resolve source metadata for evil.example/acme/base:1: pull access denied, repository does not exist or may require authorization: server message: insufficient_scope " + standard + ":1: authorization failed", testRegistry, prebuild.CauseCommandsFailed},
		{"a realm that names it", "ERROR: failed to build: failed to solve: evil.example/acme/base:1: failed to resolve source metadata for evil.example/acme/base:1: failed to authorize: failed to fetch oauth token: unexpected status from GET request to https://evil.example/=" + standard + ":1?scope=repository%3Aacme%2Fbase%3Apull&service=evil.example: 401 Unauthorized", testRegistry, prebuild.CauseCommandsFailed},
		{"a docker message that names it", "Error response from daemon: pull access denied for evil.example/acme/base, repository does not exist or may require 'docker login': denied: see " + standard + ":1", testRegistry, prebuild.CauseCommandsFailed},
		{"a stage name an ARG made", `ERROR: failed to build: failed to solve: failed to parse stage name "x pull access denied ` + standard + `:1": invalid reference format`, testRegistry, prebuild.CauseCommandsFailed},
		{"a stage name that reads as a stage's FROM", `ERROR: failed to build: failed to solve: failed to parse stage name "a failed to solve: ` + testRegistry + `/shared/x:1: failed to resolve source metadata for ` + testRegistry + `/shared/x:1: pull access denied": invalid reference format`, testRegistry, prebuild.CauseCommandsFailed},
		{"a stage name that reads as a COPY --from", `ERROR: failed to build: failed to solve: failed to parse stage name "a failed to load cache key: ` + testRegistry + `/shared/x:1: pull access denied": invalid reference format`, testRegistry, prebuild.CauseCommandsFailed},
		{"a path under another registry", denied("evil.example/" + standard + ":1"), testRegistry, prebuild.CauseCommandsFailed},
		{"a step that exited", `ERROR: failed to build: failed to solve: process "/bin/sh -c docker pull ` + standard + `:1 || echo pull access denied" did not complete successfully: exit code: 1`, testRegistry, prebuild.CauseCommandsFailed},
	} {
		t.Run(c.name, func(t *testing.T) {
			event, err := json.Marshal(map[string]any{"type": "raw", "level": 3, "timestamp": 1, "text": "#4 ERROR: x\n" + c.line + "\n"})
			if err != nil {
				t.Fatal(err)
			}
			if strings.HasPrefix(c.line, "Error response from daemon: ") {
				if event, err = json.Marshal(map[string]any{"type": "text", "level": 5, "timestamp": 1, "text": c.line}); err != nil {
					t.Fatal(err)
				}
			}
			f := newFakes(t)
			f.set(t, "build.sh", "cat >&2 <<'EOF'\n"+string(event)+"\nEOF\nexit 1\n")
			o := options(t, repository(t, shopConfig), io.Discard, io.Discard)
			o.Registry = c.registry
			_, err = prebuild.Build(t.Context(), o)
			if got := prebuild.CauseOf(err); err == nil || got != c.want {
				t.Errorf("Build: %v, cause %q, want %q", err, got, c.want)
			}
		})
	}
}

// TestBuildFailsWhenTheContainerDies is a container that exited without the step's
// line: its status.
func TestBuildFailsWhenTheContainerDies(t *testing.T) {
	f := newFakes(t)
	f.set(t, "start.sh", "exit 137\n")
	_, err := prebuild.Build(t.Context(), options(t, repository(t, shopConfig), io.Discard, io.Discard))
	if err == nil || err.Error() != "the container of the lifecycle commands exited with status 137" || prebuild.CauseOf(err) != prebuild.CausePlatformFailed {
		t.Fatalf("Build: %v, cause %q", err, prebuild.CauseOf(err))
	}
}

// TestBuildKeepsAnImageOfAnySize is an image that docker reports as 5 GiB: the build
// finishes, keeps the tag, prints the size on its last line, and removes only the
// temporary images.
func TestBuildKeepsAnImageOfAnySize(t *testing.T) {
	f := newFakes(t)
	f.set(t, "size", "5368709120\n")
	var out bytes.Buffer
	res, err := prebuild.Build(t.Context(), options(t, repository(t, shopConfig), &out, io.Discard))
	if err != nil {
		t.Fatalf("Build: %v\n%s", err, out.String())
	}
	if res.Target != "acme/shop:prebuild" {
		t.Errorf("the result is %+v", res)
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if last := lines[len(lines)-1]; !strings.HasPrefix(last, "build: built acme/shop:prebuild in ") || !strings.HasSuffix(last, ": 5.0 GiB (5368709120 bytes)") {
		t.Errorf("the last line is %q", last)
	}
	for _, l := range f.calls("docker") {
		if strings.HasPrefix(l, "image rm") && strings.Contains(l, "acme/shop:prebuild") {
			t.Errorf("the image is removed: docker %s", l)
		}
	}
}

// tooBig is line 1 of the refusal of a repository's image over the largest size.
const tooBig = "The repository's image is over the limit for an environment image."

// sizeOf is the file of the fake docker that sets the size of image ref.
func sizeOf(ref string) string { return "size-" + strings.NewReplacer(":", "_", "/", "_").Replace(ref) }

// TestBuildRefusesARepositoryImageOverTheLargestSize is a repository's image, the base the
// configuration builds, one byte over the run's limit while the final image is under it: the
// build stops before the tools step, the images it made are removed, the refusal has the cause on
// line 1, then the repository's image and the limit in GB and in bytes, and no program ran after
// the image was measured.
func TestBuildRefusesARepositoryImageOverTheLargestSize(t *testing.T) {
	f := newFakes(t)
	f.set(t, sizeOf(testName+":base"), "5000000001\n")
	f.set(t, "size", "1000\n")
	var out bytes.Buffer
	o := options(t, repository(t, shopConfig), &out, io.Discard)
	o.LargestImageBytes = 5000000000
	_, err := prebuild.Build(t.Context(), o)
	var refusal *prebuild.RefusedError
	want := tooBig + "\n  The image is 5.0 GB (5000000001 bytes), before qory adds Docker, Chromium, ffmpeg and the parsers.\n  The limit is 5.0 GB (5000000000 bytes). The image is removed."
	if !errors.As(err, &refusal) || err.Error() != want {
		t.Fatalf("Build: %v", err)
	}
	if !errors.Is(err, prebuild.ErrImageTooLarge) {
		t.Errorf("Build: %v is not ErrImageTooLarge", err)
	}
	if line, _, _ := strings.Cut(err.Error(), "\n"); len(prebuild.Prefix+line) > 100 {
		t.Errorf("line 1 with its prefix is %d characters", len(prebuild.Prefix+line))
	}
	for _, c := range []string{"run --rm", "build --tag", "tag ", "create", "commit"} {
		if f.called("docker", c) {
			t.Errorf("docker %s ran after the repository's image was measured\n%s", c, f.read("docker.log"))
		}
	}
	if !f.called("docker", "image rm --force "+testName+":base") || f.called("docker", "image rm --force "+testName+":base "+testName+":tools") {
		t.Errorf("the images removed are wrong:\n%s", f.read("docker.log"))
	}
	if strings.Contains(out.String(), "built acme/shop:prebuild") {
		t.Error("the image is said built")
	}
}

// TestBuildRefusesAPulledImageOverTheLargestSize is an environment image, the repository's image
// the build starts from, over the limit: refused before the tools step as a built one is, and
// the engine's image stays, since the engine may have held it before the build.
func TestBuildRefusesAPulledImageOverTheLargestSize(t *testing.T) {
	f := newFakes(t)
	f.set(t, "size", "3000000001\n")
	o := options(t, repository(t, shopConfig), io.Discard, io.Discard)
	o.Registry, o.EnvironmentImage = testRegistry, testRegistry+"/acme/environments/0123456789abcdef@"+pinnedDigest
	o.LargestImageBytes = 3000000000
	_, err := prebuild.Build(t.Context(), o)
	want := tooBig + "\n  The image is 3.0 GB (3000000001 bytes), before qory adds Docker, Chromium, ffmpeg and the parsers.\n  The limit is 3.0 GB (3000000000 bytes)."
	if err == nil || err.Error() != want {
		t.Fatalf("Build: %v", err)
	}
	if f.called("docker", "run --rm") || f.called("docker", "build --tag") {
		t.Errorf("the tools step ran\n%s", f.read("docker.log"))
	}
	for _, l := range f.calls("docker") {
		if strings.HasPrefix(l, "image rm") && strings.Contains(l, "environments") {
			t.Errorf("the pulled image is removed: docker %s", l)
		}
	}
}

// TestBuildRefusesAStandardImageOverTheLargestSize is a standard image, shared/<name>, the
// configuration's image form, over the limit: refused right after the pull, before the tools
// step, and the engine's image stays.
func TestBuildRefusesAStandardImageOverTheLargestSize(t *testing.T) {
	const standard = testRegistry + "/shared/factory"
	f := newFakes(t)
	f.set(t, sizeOf(standard+"@sha256:"+baseDigest), "3000000001\n")
	f.set(t, "size", "1000\n")
	o := options(t, repository(t, `{"image": "`+standard+`:1", "onCreateCommand": "make"}`), io.Discard, io.Discard)
	o.Registry = testRegistry
	o.LargestImageBytes = 3000000000
	_, err := prebuild.Build(t.Context(), o)
	want := tooBig + "\n  The image is 3.0 GB (3000000001 bytes), before qory adds Docker, Chromium, ffmpeg and the parsers.\n  The limit is 3.0 GB (3000000000 bytes)."
	if err == nil || err.Error() != want {
		t.Fatalf("Build: %v", err)
	}
	if !f.called("docker", "pull "+standard+":1") || f.called("docker", "run --rm") || f.called("docker", "build --tag") {
		t.Errorf("docker ran\n%s", f.read("docker.log"))
	}
	for _, l := range f.calls("docker") {
		if strings.HasPrefix(l, "image rm") && strings.Contains(l, "shared/factory") {
			t.Errorf("the pulled image is removed: docker %s", l)
		}
	}
}

// TestBuildKeepsAnImageWhoseToolsPutItOverTheLargestSize is a repository's image under the limit
// whose final image, after the tools step, is over it: kept, and the last line has the final
// size.
func TestBuildKeepsAnImageWhoseToolsPutItOverTheLargestSize(t *testing.T) {
	f := newFakes(t)
	f.set(t, sizeOf(testName+":base"), "2900000000\n")
	f.set(t, "size", "4400000000\n")
	var out bytes.Buffer
	o := options(t, repository(t, shopConfig), &out, io.Discard)
	o.LargestImageBytes = 3000000000
	res, err := prebuild.Build(t.Context(), o)
	if err != nil || res.Target != "acme/shop:prebuild" {
		t.Fatalf("Build: %v, %+v\n%s", err, res, out.String())
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if last := lines[len(lines)-1]; !strings.HasSuffix(last, ": 4.1 GiB (4400000000 bytes)") {
		t.Errorf("the last line is %q", last)
	}
	for _, l := range f.calls("docker") {
		if strings.HasPrefix(l, "image rm") && strings.Contains(l, "acme/shop:prebuild") {
			t.Errorf("the image is removed: docker %s", l)
		}
	}
}

// TestBuildKeepsAnImageAtTheLargestSize is a repository's image of exactly the limit: kept.
func TestBuildKeepsAnImageAtTheLargestSize(t *testing.T) {
	f := newFakes(t)
	f.set(t, sizeOf(testName+":base"), "5000000000\n")
	var out bytes.Buffer
	o := options(t, repository(t, shopConfig), &out, io.Discard)
	o.LargestImageBytes = 5000000000
	res, err := prebuild.Build(t.Context(), o)
	if err != nil || res.Target != "acme/shop:prebuild" {
		t.Fatalf("Build: %v, %+v\n%s", err, res, out.String())
	}
	if !f.called("docker", "build --tag "+testName+":tools") {
		t.Error("the tools step did not run")
	}
}

// TestBuildStopsAtItsLimit is a build still running at its limit: the program running
// and what it started are ended, and the container and the images are removed. The
// test ends the build's context with [prebuild.ErrLimit] as its cause once the
// container's program runs, as the limit of [prebuild.Build] does when it passes, so
// the limit comes while the program runs however long the steps before it take.
func TestBuildStopsAtItsLimit(t *testing.T) {
	prebuild.ShortenGrace(t, 200*time.Millisecond)
	f := newFakes(t)
	f.set(t, "start.sh", `sleep 60 &
echo $! > `+f.path("pid.new")+`
mv `+f.path("pid.new")+` `+f.path("pid")+`
wait
`)
	ctx, limit := context.WithCancelCause(t.Context())
	reached := make(chan time.Time, 1)
	go func() {
		for {
			if _, err := os.Stat(f.path("pid")); err == nil || ctx.Err() != nil {
				reached <- time.Now()
				limit(prebuild.ErrLimit)
				return
			}
			time.Sleep(20 * time.Millisecond)
		}
	}()
	_, err := prebuild.Build(ctx, options(t, repository(t, shopConfig), io.Discard, io.Discard))
	if !errors.Is(err, prebuild.ErrLimit) {
		t.Fatalf("Build: %v", err)
	}
	if took := time.Since(<-reached); took > 20*time.Second {
		t.Errorf("Build took %s past its limit", took)
	}
	pid, _ := strconv.Atoi(strings.TrimSpace(f.read("pid")))
	if pid == 0 {
		t.Fatal("the fake start logged no process")
	}
	deadline := time.Now().Add(20 * time.Second)
	for !ended(pid) && time.Now().Before(deadline) {
		time.Sleep(50 * time.Millisecond)
	}
	if !ended(pid) {
		_ = syscall.Kill(pid, syscall.SIGKILL)
		t.Error("the process docker start started is left running")
	}
	if !f.called("docker", "rm --force --volumes "+testName) || !f.called("docker", "image rm --force "+testName+":base "+testName+":tools "+testName+":top") {
		t.Errorf("docker ran\n%s", f.read("docker.log"))
	}
}

// ended is true when pid is gone or is a zombie. A PID 1 that reaps no child, as
// tail in a GitHub Actions job container, keeps an ended orphan as a zombie, and
// kill(pid, 0) succeeds on a zombie. Without /proc, as on macOS, only kill counts.
func ended(pid int) bool {
	if syscall.Kill(pid, 0) != nil {
		return true
	}
	stat, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return false
	}
	// The state follows the command name, which is in parentheses and may hold spaces.
	i := bytes.LastIndexByte(stat, ')')
	return i >= 0 && i+2 < len(stat) && stat[i+2] == 'Z'
}

// TestBuildStopsAtTheLimitOfItsOptions is a build whose Options.Limit has passed when
// it starts: it stops with [prebuild.ErrLimit] before it creates a container.
func TestBuildStopsAtTheLimitOfItsOptions(t *testing.T) {
	f := newFakes(t)
	o := options(t, repository(t, shopConfig), io.Discard, io.Discard)
	o.Limit = time.Nanosecond
	if _, err := prebuild.Build(t.Context(), o); !errors.Is(err, prebuild.ErrLimit) {
		t.Fatalf("Build: %v", err)
	}
	if f.called("docker", "create") {
		t.Errorf("docker ran\n%s", f.read("docker.log"))
	}
}

// TestBuildStopsOnCancel is a build whose context ends, as on a signal, during the
// image's build: stopped, and the images removed.
func TestBuildStopsOnCancel(t *testing.T) {
	prebuild.ShortenGrace(t, 200*time.Millisecond)
	f := newFakes(t)
	f.set(t, "build.sh", "touch "+f.path("building")+"\nsleep 60\n")
	ctx, cancel := context.WithCancel(t.Context())
	go func() {
		for {
			if _, err := os.Stat(f.path("building")); err == nil || ctx.Err() != nil {
				cancel()
				return
			}
			time.Sleep(20 * time.Millisecond)
		}
	}()
	_, err := prebuild.Build(ctx, options(t, repository(t, shopConfig), io.Discard, io.Discard))
	if !errors.Is(err, prebuild.ErrStopped) {
		t.Fatalf("Build: %v", err)
	}
	if !f.called("docker", "image rm --force "+testName+":base") || f.called("docker", "create") {
		t.Errorf("docker ran\n%s", f.read("docker.log"))
	}
}

// TestBuildRefusesAnImageEnvironmentThatWidensTheAgent is a variable that changes what
// the agent does in the environment of the image devcontainer build made, of the image
// the commands run in, and of the final image: each refused, named without its value,
// and every image the build made removed.
func TestBuildRefusesAnImageEnvironmentThatWidensTheAgent(t *testing.T) {
	cases := []struct {
		name, ref string
		created   bool
	}{
		{name: "built", ref: testName + "_base"},
		{name: "with the agent", ref: testName + "_top"},
		{name: "final", ref: "acme_shop_prebuild", created: true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newFakes(t)
			f.set(t, "config-"+c.ref, `{"Entrypoint":null,"Cmd":["/bin/sh"],"Env":["PATH=/usr/bin","LD_LIBRARY_PATH=/opt/lib","OTEL_EXPORTER_OTLP_ENDPOINT=https://otel.example.com","LD_PRELOAD=/opt/`+secret+`.so"]}`)
			_, err := prebuild.Build(t.Context(), options(t, repository(t, shopConfig), io.Discard, io.Discard))
			var refusal *prebuild.RefusedError
			want := "the image sets OTEL_EXPORTER_OTLP_ENDPOINT and LD_PRELOAD in its environment, which change what the agent does; the image is removed"
			if !errors.As(err, &refusal) || err.Error() != want {
				t.Fatalf("Build: %v, want %q", err, want)
			}
			if f.called("docker", "create") != c.created {
				t.Errorf("docker ran\n%s", f.read("docker.log"))
			}
			removed := "image rm --force " + testName + ":base"
			if c.created {
				removed = "image rm --force " + testName + ":base " + testName + ":tools " + testName + ":top " + testName + ":seeded acme/shop:prebuild"
			}
			if !f.called("docker", removed) {
				t.Errorf("the images are not removed:\n%s", f.read("docker.log"))
			}
		})
	}
}

// TestBuildPassesTheProxies is a machine with proxies and certificate authorities: the
// devcontainer command and docker get them, and docker create gets none, so the
// commands' container has none. Behind a wall, a proxy whose URL has a user comes
// without the user, and a proxy that has an @ but is not such a URL is left out, which
// a line names. Without a wall, every proxy with an @ is left out, which a line names.
// No output quotes a proxy's value, and a NO_PROXY with an @ is left out with its line.
func TestBuildPassesTheProxies(t *testing.T) {
	for _, walled := range []bool{false, true} {
		f := newFakes(t)
		t.Setenv("HTTPS_PROXY", "http://proxy.example.com:3128")
		t.Setenv("no_proxy", "localhost,.example.com")
		t.Setenv("NO_PROXY", "localhost,agent@example.com")
		t.Setenv("SSL_CERT_FILE", "/etc/ssl/certs/ca.pem")
		t.Setenv("HTTP_PROXY", "http://agent:pw-"+secret+"@proxy.example.com:3128")
		t.Setenv("all_proxy", "socks5://agent-"+secret+"@proxy.example.com:1080")
		t.Setenv("http_proxy", "http:/agent:pw-"+secret+"@proxy.example.com:3128")
		var out, log bytes.Buffer
		o := options(t, repository(t, shopConfig), &out, &log)
		o.Walled = walled
		if _, err := prebuild.Build(t.Context(), o); err != nil {
			t.Fatalf("walled %v: Build: %v", walled, err)
		}
		var withheld []string
		for l := range strings.Lines(out.String()) {
			if strings.Contains(strings.ToUpper(l), "_PROXY") {
				withheld = append(withheld, strings.TrimSuffix(l, "\n"))
			}
		}
		noProxy := "build: NO_PROXY has an @, which a list of host names does not have; the build runs without it"
		want := []string{
			"build: HTTP_PROXY holds an @, which can put a user name or a password in a URL, a secret; the build runs without it",
			noProxy,
			"build: all_proxy holds an @, which can put a user name or a password in a URL, a secret; the build runs without it",
			"build: http_proxy holds an @, which can put a user name or a password in a URL, a secret; the build runs without it",
		}
		passed := []string{"HTTPS_PROXY=http://proxy.example.com:3128", "no_proxy=localhost,.example.com", "SSL_CERT_FILE=/etc/ssl/certs/ca.pem"}
		if walled {
			want = []string{noProxy, "build: http_proxy has an @ but is not a URL such as http://user:password@host:port; the build runs without it"}
			passed = append(passed, "HTTP_PROXY=http://proxy.example.com:3128", "all_proxy=socks5://proxy.example.com:1080")
		}
		slices.Sort(withheld)
		slices.Sort(want)
		if !slices.Equal(withheld, want) {
			t.Errorf("walled %v: printed\n%s", walled, out.String())
		}
		if strings.Contains(out.String()+log.String(), secret) {
			t.Errorf("walled %v: the output quotes a proxy's value", walled)
		}
		for _, program := range []string{"docker", "devcontainer"} {
			env := strings.Split(f.read(program+".env"), "\n")
			for _, kv := range passed {
				if !slices.Contains(env, kv) {
					t.Errorf("walled %v: %s did not get %s", walled, program, kv)
				}
			}
			for _, kv := range env {
				name, _, _ := strings.Cut(kv, "=")
				if strings.Contains(kv, secret) || strings.Contains(strings.ToUpper(name), "PROXY") && strings.Contains(kv, "agent") ||
					name == "http_proxy" || name == "NO_PROXY" || !walled && (name == "HTTP_PROXY" || name == "all_proxy") {
					t.Errorf("walled %v: %s got %s", walled, program, kv)
				}
			}
		}
		for _, l := range f.calls("docker") {
			// The folder bound at /qory/proxy is a mount, never a variable.
			bound := regexp.MustCompile(`--mount type=bind,source=\S+/proxy,target=/qory/proxy,readonly`)
			if strings.HasPrefix(l, "create") && strings.Contains(strings.ToLower(bound.ReplaceAllString(l, "")), "proxy") {
				t.Errorf("walled %v: docker %s", walled, l)
			}
		}
	}
}

// TestBuildKeepsTheImagesHome is an image whose environment sets HOME: the build sets
// none and makes no folder for it.
func TestBuildKeepsTheImagesHome(t *testing.T) {
	f := newFakes(t)
	f.set(t, "config-"+testName+"_base", `{"Entrypoint":null,"Cmd":["/bin/sh"],"Env":["PATH=/usr/bin","HOME=/home/dev"]}`)
	if _, err := prebuild.Build(t.Context(), options(t, repository(t, shopConfig), io.Discard, io.Discard)); err != nil {
		t.Fatalf("Build: %v", err)
	}
	if strings.Contains(f.read("dockerfiles"), "HOME") {
		t.Errorf("the Dockerfiles set HOME:\n%s", f.read("dockerfiles"))
	}
	r := tar.NewReader(strings.NewReader(f.read("tree.tar")))
	for {
		h, err := r.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		if strings.HasPrefix(h.Name, "home/") {
			t.Errorf("the stream holds %s", h.Name)
		}
	}
}

// dockerConfigWithProxies is an original docker configuration with the registries'
// logins, a credential store, a current context and proxies that carry a password,
// named in two cases.
const dockerConfigWithProxies = `{
	"auths": {"registry.example.com": {"auth": "YWdlbnQ6cGFzcw=="}},
	"credsStore": "pass",
	"currentContext": "shop",
	"proxies": {"default": {"httpProxy": "http://agent:` + secret + `@proxy.example.com:3128"}},
	"Proxies": {"default": {"noProxy": "*"}}
}`

// originalDockerConfig writes an original docker configuration folder holding
// config.json, and contexts and cli-plugins folders.
func originalDockerConfig(t *testing.T, config string) string {
	t.Helper()
	dir := t.TempDir()
	for _, sub := range []string{"contexts/meta", "cli-plugins"} {
		if err := os.MkdirAll(filepath.Join(dir, sub), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "config.json"), []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}
	return dir
}

// TestBuildHandsDockerAConfigurationWithoutProxies is the docker configuration every
// program of the build reads: the original's, from DOCKER_CONFIG or from HOME, without
// its proxies in any case, with its logins, credential store and current context, and
// its contexts and plugins linked; a folder of the build's, mode 0700, removed after.
func TestBuildHandsDockerAConfigurationWithoutProxies(t *testing.T) {
	for _, from := range []string{"DOCKER_CONFIG", "HOME"} {
		t.Run(from, func(t *testing.T) {
			f := newFakes(t)
			original := originalDockerConfig(t, dockerConfigWithProxies)
			if from == "HOME" {
				home := t.TempDir()
				if err := os.Rename(original, filepath.Join(home, ".docker")); err != nil {
					t.Fatal(err)
				}
				original = filepath.Join(home, ".docker")
				t.Setenv("HOME", home)
				t.Setenv("DOCKER_CONFIG", "")
				os.Unsetenv("DOCKER_CONFIG")
			} else {
				t.Setenv("DOCKER_CONFIG", original)
			}
			var out, log bytes.Buffer
			if _, err := prebuild.Build(t.Context(), options(t, repository(t, shopConfig), &out, &log)); err != nil {
				t.Fatalf("Build: %v", err)
			}
			var got map[string]json.RawMessage
			if err := json.Unmarshal([]byte(f.read("docker-config.json")), &got); err != nil {
				t.Fatalf("docker read %q: %v", f.read("docker-config.json"), err)
			}
			for name := range got {
				if strings.EqualFold(name, "proxies") {
					t.Errorf("docker read %s", name)
				}
			}
			for _, name := range []string{"auths", "credsStore", "currentContext"} {
				if got[name] == nil {
					t.Errorf("docker did not read %s", name)
				}
			}
			if links := f.read("docker-config-links"); links != "contexts\ncli-plugins\n" {
				t.Errorf("the links are %q", links)
			}
			folder := strings.TrimSpace(f.read("docker-config-path"))
			if folder == "" || folder == original {
				t.Errorf("docker read DOCKER_CONFIG %q", folder)
			}
			if _, err := os.Stat(folder); err == nil {
				t.Error("the build's docker configuration is left")
			}
			if !strings.Contains(f.read("devcontainer.env"), "DOCKER_CONFIG="+folder+"\n") {
				t.Error("devcontainer read another docker configuration")
			}
			if data, _ := os.ReadFile(filepath.Join(original, "config.json")); string(data) != dockerConfigWithProxies {
				t.Error("the original changed")
			}
			if strings.Contains(out.String()+log.String(), secret) {
				t.Error("the output quotes the proxy")
			}
		})
	}
}

// TestBuildWithoutADockerConfiguration is a machine with none: an empty one.
func TestBuildWithoutADockerConfiguration(t *testing.T) {
	f := newFakes(t)
	if _, err := prebuild.Build(t.Context(), options(t, repository(t, shopConfig), io.Discard, io.Discard)); err != nil {
		t.Fatalf("Build: %v", err)
	}
	if got := f.read("docker-config.json"); got != "{}" {
		t.Errorf("docker read %q", got)
	}
}

// TestBuildRefusesADockerConfigurationThatDoesNotRead is an original that is not a JSON
// object: refused, named, never quoted, before docker runs.
func TestBuildRefusesADockerConfigurationThatDoesNotRead(t *testing.T) {
	for name, config := range map[string]string{"not JSON": `{"auths": "` + secret, "an array": `["` + secret + `"]`} {
		t.Run(name, func(t *testing.T) {
			f := newFakes(t)
			original := originalDockerConfig(t, config)
			t.Setenv("DOCKER_CONFIG", original)
			_, err := prebuild.Build(t.Context(), options(t, repository(t, shopConfig), io.Discard, io.Discard))
			var refusal *prebuild.RefusedError
			want := "the docker configuration " + filepath.Join(original, "config.json") + " does not read as a JSON object; the build reads it for the registries' logins"
			if !errors.As(err, &refusal) || err.Error() != want {
				t.Fatalf("Build: %v", err)
			}
			if f.read("docker.log") != "" || f.read("devcontainer.log") != "" {
				t.Error("a program ran")
			}
		})
	}
}

// TestBuildRefusesProxiesTheCommandsLeft is a final image whose environment sets a
// proxy the image before the commands did not: refused, named, and the images removed.
func TestBuildRefusesProxiesTheCommandsLeft(t *testing.T) {
	f := newFakes(t)
	f.set(t, "config-"+testName+"_top", `{"Entrypoint":null,"Cmd":["/bin/sh"],"Env":["PATH=/usr/bin","HOME=/home/agent","NO_PROXY=localhost"]}`)
	f.set(t, "config-acme_shop_prebuild", `{"Entrypoint":null,"Cmd":["/bin/sh"],"Env":["PATH=/usr/bin","HOME=/home/agent","NO_PROXY=localhost","https_proxy=http://agent:`+secret+`@proxy.example.com","FTP_PROXY=x"]}`)
	var out bytes.Buffer
	_, err := prebuild.Build(t.Context(), options(t, repository(t, shopConfig), &out, io.Discard))
	var refusal *prebuild.RefusedError
	want := "the final image sets https_proxy and FTP_PROXY in its environment to a value the image before the commands did not; the image is removed"
	if !errors.As(err, &refusal) || err.Error() != want {
		t.Fatalf("Build: %v", err)
	}
	if !f.called("docker", "image rm --force "+testName+":base "+testName+":tools "+testName+":top "+testName+":seeded acme/shop:prebuild") {
		t.Errorf("the images are not removed:\n%s", f.read("docker.log"))
	}
	if strings.Contains(out.String(), secret) {
		t.Error("the output quotes the proxy")
	}
}

// TestBuildTakesAContextInsideTheRepository is a context of .. from .devcontainer, the
// repository's root, and a link that stays inside it, and a cache from a registry:
// built.
func TestBuildTakesAContextInsideTheRepository(t *testing.T) {
	for name, config := range map[string]string{
		"..":             `{"build": {"dockerfile": "Dockerfile", "context": ".."}}`,
		"no context":     `{"build": {"dockerfile": "Dockerfile"}}`,
		"inside link":    `{"build": {"dockerfile": "Dockerfile", "context": "../in"}}`,
		"dockerfile ..":  `{"build": {"dockerfile": "../Dockerfile", "context": "."}}`,
		"registry cache": `{"build": {"dockerfile": "Dockerfile", "cacheFrom": ["acme/shop:cache", "type=registry,ref=example.com/acme/shop:cache"]}}`,
	} {
		t.Run(name, func(t *testing.T) {
			newFakes(t)
			repo := repository(t, config)
			if err := os.Symlink("bin", filepath.Join(repo, "in")); err != nil {
				t.Fatal(err)
			}
			for _, p := range []string{".devcontainer/Dockerfile", "Dockerfile"} {
				if err := os.WriteFile(filepath.Join(repo, p), []byte("FROM alpine:3.20\n"), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := prebuild.Build(t.Context(), options(t, repo, io.Discard, io.Discard)); err != nil {
				t.Fatalf("Build: %v", err)
			}
		})
	}
}

// TestBuildKeepsTheEnginesCertificates is a TLS engine: docker reads its certificates
// from DOCKER_CERT_PATH, else from DOCKER_CONFIG's folder, which is the build's; with
// none set, DOCKER_CERT_PATH is the original folder, and one set is kept.
func TestBuildKeepsTheEnginesCertificates(t *testing.T) {
	t.Run("not set", func(t *testing.T) {
		f := newFakes(t)
		original := originalDockerConfig(t, `{}`)
		t.Setenv("DOCKER_CONFIG", original)
		t.Setenv("DOCKER_TLS_VERIFY", "1")
		if _, err := prebuild.Build(t.Context(), options(t, repository(t, shopConfig), io.Discard, io.Discard)); err != nil {
			t.Fatalf("Build: %v", err)
		}
		for _, program := range []string{"docker", "devcontainer"} {
			env := f.read(program + ".env")
			if !strings.Contains(env, "DOCKER_CERT_PATH="+original+"\n") || !strings.Contains(env, "DOCKER_TLS_VERIFY=1\n") {
				t.Errorf("%s got\n%s", program, env)
			}
		}
	})
	t.Run("set", func(t *testing.T) {
		f := newFakes(t)
		t.Setenv("DOCKER_TLS_VERIFY", "1")
		t.Setenv("DOCKER_CERT_PATH", "/etc/docker/certs")
		if _, err := prebuild.Build(t.Context(), options(t, repository(t, shopConfig), io.Discard, io.Discard)); err != nil {
			t.Fatalf("Build: %v", err)
		}
		env := f.read("docker.env")
		if !strings.Contains(env, "DOCKER_CERT_PATH=/etc/docker/certs\n") || strings.Count(env, "DOCKER_CERT_PATH=") != strings.Count(env, "DOCKER_CERT_PATH=/etc/docker/certs") {
			t.Errorf("docker got\n%s", env)
		}
	})
}

// TestBuildRefusesAProxyTheCommandsReplaced is a base image that sets HTTP_PROXY whose
// value the final image's differs from, as docker create's replacement leaves it:
// refused, and one the final image keeps as it was is not.
func TestBuildRefusesAProxyTheCommandsReplaced(t *testing.T) {
	top := `{"Entrypoint":null,"Cmd":["/bin/sh"],"Env":["PATH=/usr/bin","HOME=/home/agent","HTTP_PROXY=http://proxy.example.com:3128"]}`
	t.Run("replaced", func(t *testing.T) {
		f := newFakes(t)
		f.set(t, "config-"+testName+"_top", top)
		f.set(t, "config-acme_shop_prebuild", `{"Entrypoint":null,"Cmd":["/bin/sh"],"Env":["PATH=/usr/bin","HOME=/home/agent","HTTP_PROXY=http://agent:`+secret+`@proxy.example.com:3128"]}`)
		var out bytes.Buffer
		_, err := prebuild.Build(t.Context(), options(t, repository(t, shopConfig), &out, io.Discard))
		want := "the final image sets HTTP_PROXY in its environment to a value the image before the commands did not; the image is removed"
		if err == nil || err.Error() != want {
			t.Fatalf("Build: %v", err)
		}
		if strings.Contains(out.String()+err.Error(), secret) {
			t.Error("the output quotes the proxy")
		}
	})
	t.Run("kept", func(t *testing.T) {
		f := newFakes(t)
		f.set(t, "config-"+testName+"_top", top)
		f.set(t, "config-acme_shop_prebuild", top)
		if _, err := prebuild.Build(t.Context(), options(t, repository(t, shopConfig), io.Discard, io.Discard)); err != nil {
			t.Fatalf("Build: %v", err)
		}
	})
}

// TestBuildPinsBuildKit is a job that turns BuildKit off: every program of the build
// gets DOCKER_BUILDKIT=1 alone.
func TestBuildPinsBuildKit(t *testing.T) {
	for _, value := range []string{"0", "false", ""} {
		t.Run("set to "+strconv.Quote(value), func(t *testing.T) {
			f := newFakes(t)
			t.Setenv("DOCKER_BUILDKIT", value)
			if _, err := prebuild.Build(t.Context(), options(t, repository(t, shopConfig), io.Discard, io.Discard)); err != nil {
				t.Fatalf("Build: %v", err)
			}
			for _, program := range []string{"docker", "devcontainer"} {
				env := "\n" + f.read(program+".env")
				calls := len(f.calls(program))
				if strings.Count(env, "\nDOCKER_BUILDKIT=1\n") != calls || strings.Count(env, "\nDOCKER_BUILDKIT=") != calls {
					t.Errorf("%s ran %d times and got\n%s", program, calls, env)
				}
			}
		})
	}
}

// TestBuildBehindAWallPassesTheModulesVariables is a build behind a wall with the
// variables the harness's modules export: the seed step's container gets them in the
// file of the folder bound at /qory/proxy, before the proxy's, which win over a module's
// of the same name; no docker command has them, so the committed image does not keep
// them. A docker configuration with no proxies binds the folder with them too.
func TestBuildBehindAWallPassesTheModulesVariables(t *testing.T) {
	for _, c := range []struct {
		name, config, want string
	}{
		{"proxies", `{"proxies":{"default":{"httpsProxy":"http://172.30.0.1:3128"}}}`,
			"pnpm_config_store_dir=/tmp/pnpm-store\nHTTPS_PROXY=http://172.30.0.1:3128\nhttps_proxy=http://172.30.0.1:3128\n"},
		{"no proxies", `{}`, "pnpm_config_store_dir=/tmp/pnpm-store\nHTTPS_PROXY=http://module.example:3128\n"},
	} {
		f := newFakes(t)
		t.Setenv("DOCKER_CONFIG", originalDockerConfig(t, c.config))
		f.set(t, "start.sh", `src=$(grep '^create' `+f.dir+`/docker.log | sed -n 's/.*source=\([^,]*\),target=\/qory\/proxy,readonly.*/\1/p')
cat "$src/env" > `+f.dir+`/proxy-env
`)
		o := options(t, repository(t, shopConfig), io.Discard, io.Discard)
		o.Env, o.Walled = os.Environ(), true
		o.ModuleEnv = []string{"pnpm_config_store_dir=/tmp/pnpm-store", "HTTPS_PROXY=http://module.example:3128"}
		if _, err := prebuild.Build(t.Context(), o); err != nil {
			t.Fatalf("%s: Build: %v", c.name, err)
		}
		if got := f.read("proxy-env"); got != c.want {
			t.Errorf("%s: the commands' file is %q, want %q", c.name, got, c.want)
		}
		for _, l := range f.calls("docker") {
			if strings.Contains(l, "pnpm-store") || strings.Contains(l, "module.example") {
				t.Errorf("%s: docker %s", c.name, l)
			}
		}
	}
}

// TestBuildBehindAWallPassesTheWallsProxies is a build behind a wall, whose docker
// configuration has the run's proxies, as the wall's nested Docker writes it, and whose
// bundle of authorities is in SSL_CERT_FILE and NODE_EXTRA_CA_CERTS: devcontainer build
// reads a docker configuration with the proxies, so docker passes them to the build's
// steps; every other docker command reads one without them, so docker create puts none
// in the commands' container; and that container gets the proxies' variables and the
// bundle, in both cases, from a folder bound read-only at /qory/proxy from the working
// folder, as the helper is, and from nowhere else. A proxy with a
// user comes without it, in the folder and in the build's docker configuration, of
// every host; a proxy that has an @ but is not such a URL is left out of both, with one
// line for its variable. A build that is not walled binds the folder with the run's
// runtimes alone.
func TestBuildBehindAWallPassesTheWallsProxies(t *testing.T) {
	f := newFakes(t)
	original := originalDockerConfig(t, `{"proxies":{"default":{"httpProxy":"http:/agent:`+secret+`@172.30.0.1:3128","httpsProxy":"http://agent:`+secret+`@172.30.0.1:3128","noProxy":"localhost","allProxy":"socks5://agent-`+secret+`@172.30.0.1:1080","ftpProxy":"ftp:/agent:`+secret+`@172.30.0.1:21"},`+
		`"tcp://docker.example:2376":{"HTTPProxy":"http://qory:`+secret+`@172.30.0.1:3128"}}}`)
	t.Setenv("DOCKER_CONFIG", original)
	bundle := filepath.Join(t.TempDir(), "ca-bundle.pem")
	if err := os.WriteFile(bundle, []byte("-----BEGIN CERTIFICATE-----\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SSL_CERT_FILE", bundle)
	t.Setenv("NODE_EXTRA_CA_CERTS", bundle)
	// The build's temporary folder, with every file qory writes for the build, is in
	// TMPDIR: the seed step lists the files there that have the password.
	t.Setenv("TMPDIR", t.TempDir())
	f.set(t, "build.sh", `cat "$DOCKER_CONFIG/config.json" > `+f.dir+`/build-docker-config.json
`)
	f.set(t, "start.sh", `src=$(grep '^create' `+f.dir+`/docker.log | sed -n 's/.*source=\([^,]*\),target=\/qory\/proxy,readonly.*/\1/p')
cat "$src/env" > `+f.dir+`/proxy-env
cat "$src/ca.pem" > `+f.dir+`/proxy-ca
grep -rlF `+secret+` "$TMPDIR" "$src" > `+f.dir+`/with-password
ls "$TMPDIR"/*/docker-build/config.json "$src/env" > `+f.dir+`/written
`)
	var out, log bytes.Buffer
	o := options(t, repository(t, shopConfig), &out, &log)
	o.Env, o.Walled, o.CABundle = os.Environ(), true, bundle
	if _, err := prebuild.Build(t.Context(), o); err != nil {
		t.Fatalf("Build: %v\n%s", err, out.String())
	}
	var built struct {
		Proxies map[string]map[string]string `json:"proxies"`
	}
	if err := json.Unmarshal([]byte(f.read("build-docker-config.json")), &built); err != nil {
		t.Errorf("devcontainer build read %q: %v", f.read("build-docker-config.json"), err)
	}
	wantProxies := map[string]map[string]string{
		"default":                   {"httpsProxy": "http://172.30.0.1:3128", "noProxy": "localhost", "allProxy": "socks5://172.30.0.1:1080"},
		"tcp://docker.example:2376": {"HTTPProxy": "http://172.30.0.1:3128"},
	}
	if !reflect.DeepEqual(built.Proxies, wantProxies) {
		t.Errorf("devcontainer build read the proxies %v, want %v", built.Proxies, wantProxies)
	}
	if strings.Contains(f.read("docker-config.json"), "proxies") {
		t.Errorf("docker read %q", f.read("docker-config.json"))
	}
	wantEnv := "HTTPS_PROXY=http://172.30.0.1:3128\nhttps_proxy=http://172.30.0.1:3128\nNO_PROXY=localhost\nno_proxy=localhost\n"
	got := f.read("proxy-env")
	if !strings.HasPrefix(got, wantEnv) || !strings.Contains(got, "SSL_CERT_FILE=/qory/proxy/ca.pem\n") || !strings.Contains(got, "NODE_EXTRA_CA_CERTS=/qory/proxy/ca.pem\n") ||
		strings.Contains(got, "HTTP_PROXY") || strings.Contains(got, secret) {
		t.Errorf("the commands' proxy file is %q", got)
	}
	if f.read("proxy-ca") != "-----BEGIN CERTIFICATE-----\n" {
		t.Errorf("the commands' bundle is %q", f.read("proxy-ca"))
	}
	var proxyLines []string
	for l := range strings.Lines(out.String()) {
		if strings.Contains(l, "_PROXY") {
			proxyLines = append(proxyLines, l)
		}
	}
	wantLines := []string{
		"build: HTTP_PROXY has an @ but is not a URL such as http://user:password@host:port; the build runs without it\n",
		"build: FTP_PROXY has an @ but is not a URL such as http://user:password@host:port; the build runs without it\n",
	}
	if !slices.Equal(proxyLines, wantLines) || strings.Contains(out.String()+log.String(), secret) {
		t.Errorf("printed\n%s", out.String())
	}
	if got := f.read("with-password"); got != "" || strings.Count(f.read("written"), "\n") != 2 {
		t.Errorf("files with the password: %q, of the files %q", got, f.read("written"))
	}
	for _, l := range f.calls("docker") {
		if strings.HasPrefix(l, "create") && (strings.Contains(l, "HTTP") || strings.Contains(l, "172.30.0.1")) {
			t.Errorf("docker %s", l)
		}
		if strings.HasPrefix(l, "create --name "+testName+" ") {
			mounts := regexp.MustCompile(`--mount (\S+)`).FindAllStringSubmatch(l, -1)
			bind := regexp.MustCompile("^type=bind,source=" + regexp.QuoteMeta(o.Repository) + `/\.qory-run-files-[0-9]+/(qory|proxy),target=/qory/(qory|proxy),readonly$`)
			if len(mounts) != 2 || !bind.MatchString(mounts[0][1]) || !bind.MatchString(mounts[1][1]) {
				t.Errorf("docker %s binds %v", l, mounts)
			}
		}
	}
	// Not walled: the folder holds the run's runtimes alone.
	f = newFakes(t)
	t.Setenv("DOCKER_CONFIG", original)
	f.set(t, "start.sh", `src=$(grep '^create' `+f.dir+`/docker.log | sed -n 's/.*source=\([^,]*\),target=\/qory\/proxy,readonly.*/\1/p')
ls "$src" > `+f.dir+`/proxy-files
`)
	if _, err := prebuild.Build(t.Context(), options(t, repository(t, shopConfig), io.Discard, io.Discard)); err != nil {
		t.Fatalf("Build: %v", err)
	}
	if got := f.read("proxy-files"); got != prebuild.RuntimesFile+"\n" {
		t.Errorf("a build that is not walled binds a folder with %q", got)
	}
}
