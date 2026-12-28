//go:build unix

package prebuild_test

import (
	"bytes"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/qoryai/qory/internal/prebuild"
)

// toolsTag is the image the tools step builds.
const toolsTag = testName + ":tools"

// contextOf is the files of the build context of the image tag, as the fake docker
// listed them, one per line.
func contextOf(f fakes, tag string) []string {
	return strings.Fields(f.read("context-" + strings.NewReplacer(":", "_", "/", "_").Replace(tag)))
}

// TestBuildAddsTheToolsToTheImage is a Debian base that has node: the tools step builds
// FROM the base as root, with the parsers in its context and no node, then the wall
// user's step builds FROM the tools.
func TestBuildAddsTheToolsToTheImage(t *testing.T) {
	f := newFakes(t)
	var out bytes.Buffer
	o := options(t, repository(t, shopConfig), &out, io.Discard)
	if _, err := prebuild.Build(t.Context(), o); err != nil {
		t.Fatalf("Build: %v\n%s", err, out.String())
	}
	got := contextOf(f, toolsTag)
	want := []string{"./Dockerfile", "./parsers/node_modules/.bin/parse5", "./parsers/node_modules/parse5/dist/index.js",
		"./parsers/node_modules/parse5/package.json", "./parsers/package.json"}
	if strings.Join(got, " ") != strings.Join(want, " ") {
		t.Errorf("the tools step's context is %v, want %v", got, want)
	}
	dockerfile := prebuild.ToolsDockerfile(testName+":base", "debian", "1234:2345", false)
	if !strings.HasPrefix(f.read("dockerfiles"), dockerfile) {
		t.Errorf("the Dockerfiles are\n%s", f.read("dockerfiles"))
	}
	root, install, user := strings.Index(dockerfile, "\nUSER 0:0\n"), strings.Index(dockerfile, "apt-get install"), strings.Index(dockerfile, "\nUSER 1234:2345\n")
	if root < 0 || install < root || user < install {
		t.Errorf("the install does not run between USER 0:0 and the wall user:\n%s", dockerfile)
	}
	for _, pkg := range []string{"chromium", "ffmpeg", "fonts-noto-core", "fonts-noto-cjk", "fonts-noto-color-emoji"} {
		if !strings.Contains(dockerfile[install:user], " "+pkg) {
			t.Errorf("the install lacks %s", pkg)
		}
	}
	if strings.Contains(dockerfile, "COPY --chown=0:0 --chmod=0755 node") {
		t.Error("the step copies node into an image that has it")
	}
	if !strings.Contains(out.String(), "build: added the Docker engine, Chromium, ffmpeg and the parsers in ") {
		t.Errorf("printed\n%s", out.String())
	}
}

// TestBuildCopiesTheParsersAsTheyAre is a folder of parsers whose files have mode 0600
// and whose .bin has a link: the context has the link as a link and every file mode
// 0644, which the Dockerfile's chown and chmod then make root's.
func TestBuildCopiesTheParsersAsTheyAre(t *testing.T) {
	f := newFakes(t)
	if _, err := prebuild.Build(t.Context(), options(t, repository(t, shopConfig), io.Discard, io.Discard)); err != nil {
		t.Fatalf("Build: %v", err)
	}
	root := f.path("ctx-" + strings.NewReplacer(":", "_", "/", "_").Replace(toolsTag))
	link := filepath.Join(root, "parsers", "node_modules", ".bin", "parse5")
	if target, err := os.Readlink(link); err != nil || target != "../parse5/dist/index.js" {
		t.Errorf("the link is %q: %v", target, err)
	}
	for _, name := range []string{"package.json", "node_modules/parse5/package.json", "node_modules/parse5/dist/index.js"} {
		fi, err := os.Stat(filepath.Join(root, "parsers", filepath.FromSlash(name)))
		if err != nil || fi.Mode().Perm() != 0o644 {
			t.Errorf("%s: %v, %v", name, fi, err)
		}
	}
}

// TestBuildCopiesNodeIntoAnImageWithoutIt is a base with no node: the context has the
// node program, and the Dockerfile copies it to /usr/local/bin/node as root, mode 0755,
// before the parsers.
func TestBuildCopiesNodeIntoAnImageWithoutIt(t *testing.T) {
	f := newFakes(t)
	f.set(t, "probe", "id=debian\nhas apt-get=yes\nnode=no\n")
	o := options(t, repository(t, shopConfig), io.Discard, io.Discard)
	if _, err := prebuild.Build(t.Context(), o); err != nil {
		t.Fatalf("Build: %v", err)
	}
	if got := contextOf(f, toolsTag); !strings.Contains(strings.Join(got, " "), "./node ") {
		t.Errorf("the context is %v", got)
	}
	if !strings.HasPrefix(f.read("dockerfiles"), prebuild.ToolsDockerfile(testName+":base", "debian", "1234:2345", true)) {
		t.Errorf("the Dockerfiles are\n%s", f.read("dockerfiles"))
	}
	if !strings.Contains(prebuild.ToolsDockerfile("base", "debian", "1234:2345", true), "\nCOPY --chown=0:0 --chmod=0755 node /usr/local/bin/node\n") {
		t.Error("the Dockerfile does not copy node")
	}
}

// TestBuildLinksTheImagesNode is a base with node at /usr/bin/node: the Dockerfile links
// /usr/local/bin/node to it as root, before the wall user's check, and a base with no node
// gets the copy and no link. The link's line, run with node at <dir>/usr/bin/node on the
// PATH, links <dir>/usr/local/bin/node to it, and leaves a node that is there already.
func TestBuildLinksTheImagesNode(t *testing.T) {
	link := "\nRUN " + prebuild.NodeLink(prebuild.NodePath) + "\n"
	withNode := prebuild.ToolsDockerfile("base", "debian", "1234:2345", false)
	if at, user := strings.Index(withNode, link), strings.Index(withNode, "\nUSER 1234:2345\n"); at < 0 || at > user {
		t.Errorf("the Dockerfile does not link node before the wall user:\n%s", withNode)
	}
	if strings.Contains(prebuild.ToolsDockerfile("base", "debian", "1234:2345", true), link) {
		t.Error("the Dockerfile links node in an image that gets the copy")
	}
	dir := t.TempDir()
	bin, local := filepath.Join(dir, "usr", "bin"), filepath.Join(dir, "usr", "local", "bin")
	for _, d := range []string{bin, local} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	node := filepath.Join(bin, "node")
	if err := os.WriteFile(node, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	at := filepath.Join(local, "node")
	for range 2 {
		sh := exec.Command("/bin/sh", "-c", prebuild.NodeLink(at))
		sh.Env = []string{"PATH=" + bin + ":/bin:/usr/bin"}
		if out, err := sh.CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
		if target, err := os.Readlink(at); err != nil || target != node {
			t.Errorf("%s leads to %q (%v), want %s", at, target, err, node)
		}
	}
}

// TestBuildRefusesABaseItCannotAddTheToolsTo is a base that no entry of bases.json
// serves, or that has not its entry's package manager, or whose system the probe cannot
// read, a folder of parsers that is none, or a base with no node while the build has
// none to copy: each refused with its fix first, in a line of at most 100 characters
// before the first newline, which names the entries for an unknown base, and the tools
// step builds nothing.
func TestBuildRefusesABaseItCannotAddTheToolsTo(t *testing.T) {
	deep := func(t *testing.T) string {
		p := filepath.Join(t.TempDir(), strings.Repeat("deep-folder-", 12))
		if err := os.Mkdir(p, 0o755); err != nil {
			t.Fatal(err)
		}
		return p
	}
	longValue := strings.Repeat("x", 80)
	const (
		notServed = "use Debian, Ubuntu 22.04, Ubuntu 24.04 or Alpine: the build adds Chromium only to these"
		noApt     = "use Debian with apt-get: the build installs ffmpeg and fonts with it"
	)
	for name, tc := range map[string]struct {
		probe, first, second string
		noShell              bool
		early                bool
		prepare              func(o *prebuild.Options)
	}{
		"ubuntu 20.04":     {probe: "id=ubuntu\nversion=20.04\narch dpkg --print-architecture=amd64\nhas apt-get=yes\nnode=yes\n", first: notServed, second: `this image's VERSION_ID is "20.04"`},
		"ubuntu long":      {probe: "id=ubuntu\nversion=" + longValue + "\narch dpkg --print-architecture=amd64\nhas apt-get=yes\nnode=yes\n", first: notServed, second: `this image's VERSION_ID is "` + longValue[:32] + `"`},
		"ubuntu arch":      {probe: "id=ubuntu\nversion=24.04\narch dpkg --print-architecture=s390x\nhas apt-get=yes\nnode=yes\n", first: "use Ubuntu 24.04 for amd64 or arm64: the build adds Chromium only for these", second: `this image's architecture is "s390x"`},
		"ubuntu long arch": {probe: "id=ubuntu\nversion=24.04\narch dpkg --print-architecture=" + longValue + "\nhas apt-get=yes\nnode=yes\n", first: "use Ubuntu 24.04 for amd64 or arm64: the build adds Chromium only for these", second: `this image's architecture is "` + longValue[:32] + `"`},
		"ubuntu no apt":    {probe: "id=ubuntu\nversion=24.04\narch dpkg --print-architecture=amd64\nhas apt-get=no\nnode=yes\n", first: "use Ubuntu 24.04 with apt-get: the build installs ffmpeg and fonts with it"},
		"alpine no apk":    {probe: "id=alpine\nversion=3.22.1\narch apk --print-arch=x86_64\nhas apk=no\nnode=no\n", first: "use Alpine with apk: the build installs ffmpeg and fonts with it"},
		"fedora":           {probe: "id=fedora\nhas apt-get=no\nnode=no\n", first: notServed, second: `this image's ID is "fedora"`},
		"long id":          {probe: "id=" + longValue + "\nhas apt-get=yes\nnode=yes\n", first: notServed, second: `this image's ID is "` + longValue[:32] + `"`},
		"no id":            {probe: "id=\nhas apt-get=yes\nnode=yes\n", first: notServed, second: "this image's ID is empty"},
		"no apt":           {probe: "id=debian\nhas apt-get=no\nnode=yes\n", first: noApt},
		"odd id":           {probe: "id=\x1b[31mred\nhas apt-get=yes\nnode=yes\n", first: notServed, second: `this image's ID is "`},
		"no shell":         {noShell: true, first: "use a base image with sh and /etc/os-release: the build could not read its system", second: "exec: sh: not found"},
		"no parsers": {early: true, first: "build the image of wall.prebuild_image FROM Qory's agent image, which has the parsers", second: "the folder ", prepare: func(o *prebuild.Options) {
			o.Parsers = deep(t)
		}},
		"no node": {probe: "id=debian\nhas apt-get=yes\nnode=no\n", first: "use a base image with node, or build the image of wall.prebuild_image FROM Qory's agent image", second: "there is no node program at ", prepare: func(o *prebuild.Options) {
			o.Node = filepath.Join(deep(t), "node")
		}},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFakes(t)
			if tc.probe != "" {
				f.set(t, "probe", tc.probe)
			}
			if tc.noShell {
				f.set(t, "probe-fail", "1")
			}
			o := options(t, repository(t, shopConfig), io.Discard, io.Discard)
			if tc.prepare != nil {
				tc.prepare(&o)
			}
			_, err := prebuild.Build(t.Context(), o)
			var refusal *prebuild.RefusedError
			if !errors.As(err, &refusal) || err == nil {
				t.Fatalf("Build: %v", err)
			}
			first, rest, _ := strings.Cut(err.Error(), "\n")
			if first != tc.first || !strings.HasPrefix(rest, tc.second) || len(first) > 100 {
				t.Errorf("the refusal is %q (%d characters in line 1), want line 1 %q and line 2 starting %q", err.Error(), len(first), tc.first, tc.second)
			}
			if strings.ContainsRune(err.Error(), 0x1b) {
				t.Errorf("the refusal has an escape: %q", err.Error())
			}
			// The base is the configuration's; the parsers and node are the prebuild image's.
			cause := prebuild.CauseConfigRefused
			if name == "no parsers" || name == "no node" {
				cause = prebuild.CausePlatformFailed
			}
			if got := prebuild.CauseOf(err); got != cause {
				t.Errorf("the cause is %q, want %q", got, cause)
			}
			if f.called("docker", "build --tag "+toolsTag) || f.called("docker", "create") {
				t.Errorf("docker ran\n%s", f.read("docker.log"))
			}
			if tc.early {
				if f.read("docker.log") != "" {
					t.Errorf("docker ran\n%s", f.read("docker.log"))
				}
				return
			}
			if !f.called("docker", "image rm --force "+testName+":base") {
				t.Errorf("the images are not removed:\n%s", f.read("docker.log"))
			}
		})
	}
}

// TestBuildRefusesAnEnvironmentImageItCannotAddTheToolsTo is an environment image that
// the tools step refuses, a Fedora one, or that docker cannot start sh in: the image
// comes from Qory Apiary's documents, so the cause is platform_failed. docker run's
// status 125, the engine's, is platform_failed for any base.
func TestBuildRefusesAnEnvironmentImageItCannotAddTheToolsTo(t *testing.T) {
	env := testRegistry + "/acme/environments/0123456789abcdef@" + pinnedDigest
	for _, probe := range []string{"id=fedora\nhas apt-get=no\nnode=no\n", ""} {
		f := newFakes(t)
		if probe != "" {
			f.set(t, "probe", probe)
		} else {
			f.set(t, "probe-fail", "1")
		}
		o := options(t, repository(t, shopConfig), io.Discard, io.Discard)
		o.EnvironmentImage = env
		_, err := prebuild.Build(t.Context(), o)
		if got := prebuild.CauseOf(err); err == nil || got != prebuild.CausePlatformFailed {
			t.Errorf("%q: %v, cause %q", probe, err, got)
		}
	}
	f := newFakes(t)
	f.set(t, "probe-fail", "1")
	f.set(t, "run.sh", "echo 'docker: Error response from daemon: failed to create task' >&2; exit 125\n")
	_, err := prebuild.Build(t.Context(), options(t, repository(t, shopConfig), io.Discard, io.Discard))
	if got := prebuild.CauseOf(err); err == nil || got != prebuild.CausePlatformFailed {
		t.Errorf("status 125: %v, cause %q", err, got)
	}
}

// TestBuildAddsChromiumToUbuntuFromTheDownload is an Ubuntu 22.04 and a 24.04 base, on
// either architecture: Chromium is not installed with apt, which has a snap for it, but
// downloaded, checked against the sum committed in the code before it is extracted, and
// linked at /usr/bin/chromium, with the release's libraries and no chromium package.
func TestBuildAddsChromiumToUbuntuFromTheDownload(t *testing.T) {
	for release, lib := range map[string]string{"22.04": " libasound2 ", "24.04": " libasound2t64 "} {
		t.Run(release, func(t *testing.T) {
			f := newFakes(t)
			f.set(t, "probe", "id=ubuntu\nversion="+release+"\narch dpkg --print-architecture=arm64\nhas apt-get=yes\nnode=yes\n")
			if _, err := prebuild.Build(t.Context(), options(t, repository(t, shopConfig), io.Discard, io.Discard)); err != nil {
				t.Fatalf("Build: %v", err)
			}
			got := f.read("dockerfiles")
			if !strings.HasPrefix(got, prebuild.ToolsDockerfile(testName+":base", "ubuntu"+release, "1234:2345", false)) {
				t.Fatalf("the Dockerfiles are\n%s", got)
			}
			for _, want := range []string{lib, " ffmpeg ", " fonts-noto-cjk ", " unzip ", "--no-install-recommends",
				"amd64) archive=linux64/chrome-linux64.zip; sum=bab3d35844e4db61a3393fef2347fb6c8f41d2e8a5eaafb2aa87e4696684d859 ;;",
				"arm64) archive=linux-arm64/chrome-linux-arm64.zip; sum=bf01cb7c4e50570e919d53017cd5f546c65879fe7c68ff84698ef836b2944174 ;;",
				"https://storage.googleapis.com/chrome-for-testing-public/161.0.8219.4/$archive", "sha256sum -c -",
				"--proto '=https' --proto-redir '=https' --max-redirs 0", "--write-out '%{http_code}'", `test "$status" = 200`, "ln -s /opt/qory/chromium/chrome /usr/bin/chromium",
				"apt-get clean", "rm -rf /var/lib/apt/lists/*"} {
				if !strings.Contains(got, want) {
					t.Errorf("the Dockerfile lacks %q:\n%s", want, got)
				}
			}
			// The sum is checked before the archive is extracted.
			if strings.Index(got, `test "$status" = 200`) > strings.Index(got, "sha256sum -c -") || strings.Contains(got, "--fail") {
				t.Error("the status is not checked before the sum, or --fail hides a redirect")
			}
			if release == "24.04" {
				checkDownloadErrors(t, got)
			}
			// Chromium's download follows no redirect; the Compose download does, see
			// [TestToolsDockerfileAddsTheDockerEngine].
			chromiumCurl := lineWith(got, "--output /tmp/chromium.zip")
			if !strings.Contains(chromiumCurl, "--max-redirs 0") || strings.Contains(chromiumCurl, "--location") || strings.Contains(chromiumCurl, "curl -L") || strings.Contains(got, "cdn.playwright.dev") {
				t.Error("the download follows a redirect or uses Playwright's site")
			}
			if strings.Index(got, "sha256sum -c -") > strings.Index(got, "unzip -q") {
				t.Error("the archive is extracted before its sum is checked")
			}
			if i := strings.Index(got, "apt-get install"); strings.Contains(got[i:i+strings.Index(got[i:], "apt-get clean")], "chromium") {
				t.Errorf("the Dockerfile installs a chromium package:\n%s", got)
			}
		})
	}
}

// TestToolsDockerfileOfEachSystem is the Dockerfile of each entry of bases.json for a base
// with no node, as testdata/tools-<name>.dockerfile has it.
func TestToolsDockerfileOfEachSystem(t *testing.T) {
	prebuild.SetToday(t, "2026-12-28")
	for _, kind := range []string{"debian", "ubuntu22.04", "ubuntu24.04", "alpine"} {
		want, err := os.ReadFile(filepath.Join("testdata", "tools-"+kind+".dockerfile"))
		if err != nil {
			t.Fatal(err)
		}
		if got := prebuild.ToolsDockerfile(testName+":base", kind, "1234:2345", true); got != string(want) {
			t.Errorf("%s: the Dockerfile is\n%s", kind, got)
		}
	}
}

// TestBuildAddsTheToolsToAnAlpineBase is an Alpine base with no node, while the build
// has no node to copy: the step installs Alpine's nodejs package with the tools, checks
// that it is node 20.19 or later, links it at /usr/local/bin/node, and gives the
// Dockerfile of testdata/tools-alpine.dockerfile, with no node in its context. The
// check stops the build with its fix for node 20.15 and passes node 20.19 and 22.
func TestBuildAddsTheToolsToAnAlpineBase(t *testing.T) {
	f := newFakes(t)
	f.set(t, "probe", "id=alpine\nversion=3.22.1\narch apk --print-arch=aarch64\nhas apk=yes\nnode=no\n")
	o := options(t, repository(t, shopConfig), io.Discard, io.Discard)
	o.Node = filepath.Join(t.TempDir(), "node")
	if _, err := prebuild.Build(t.Context(), o); err != nil {
		t.Fatalf("Build: %v", err)
	}
	want, err := os.ReadFile(filepath.Join("testdata", "tools-alpine.dockerfile"))
	if err != nil {
		t.Fatal(err)
	}
	got := f.read("dockerfiles")
	if !strings.HasPrefix(got, string(want)) || string(want) != prebuild.ToolsDockerfile(testName+":base", "alpine", "1234:2345", true) {
		t.Fatalf("the Dockerfiles are\n%s", got)
	}
	if ctx := contextOf(f, toolsTag); slices.Contains(ctx, "./node") {
		t.Errorf("the context has node: %v", ctx)
	}
	start := strings.Index(got, "RUN set -eu \\\n && v=\"$(node --version)\"")
	if start < 0 {
		t.Fatalf("the Dockerfile has no node check:\n%s", got)
	}
	end := strings.Index(got[start:], "\nRUN ")
	if end < 0 {
		t.Fatalf("the Dockerfile has no step after the node check:\n%s", got)
	}
	check := strings.TrimPrefix(got[start:start+end], "RUN ")
	for version, fails := range map[string]bool{"v20.15.1": true, "v20.19.0": false, "v22.16.0": false} {
		dir := t.TempDir()
		writeFake(t, filepath.Join(dir, "node"), "echo "+version+"\n")
		c := exec.Command("sh", "-c", check)
		c.Env = []string{"PATH=" + dir + ":/usr/bin:/bin"}
		var stderr bytes.Buffer
		c.Stderr = &stderr
		err := c.Run()
		if fails != (err != nil) {
			t.Errorf("%s: the check returned %v", version, err)
		}
		want := "use a base image whose nodejs package is node 20.19 or later: it installs node " + version + "\n"
		if fails && stderr.String() != want {
			t.Errorf("%s: stderr is %q, want %q", version, stderr.String(), want)
		}
	}
}

// TestBuildReadsTheBaseWithoutNetworkOrCapability is the container that reads the base's
// system: no network, no capability, no new privilege, the name the clean-up removes,
// and no image pulled.
func TestBuildReadsTheBaseWithoutNetworkOrCapability(t *testing.T) {
	f := newFakes(t)
	if _, err := prebuild.Build(t.Context(), options(t, repository(t, shopConfig), io.Discard, io.Discard)); err != nil {
		t.Fatalf("Build: %v", err)
	}
	want := "run --rm --name " + testName + "-probe --pull never --network none --cap-drop ALL --security-opt no-new-privileges --entrypoint sh " + testName + ":base -c "
	if !f.called("docker", want) {
		t.Errorf("docker ran\n%s", f.read("docker.log"))
	}
	if !f.called("docker", "rm --force --volumes "+testName+"-probe") {
		t.Errorf("the probe's container is not removed:\n%s", f.read("docker.log"))
	}
}

// TestBuildFailsInTheToolsStepWithItsFix is an apt-get or a check that failed in the
// tools step: the error starts with where to read, and the images are removed.
func TestBuildFailsInTheToolsStepWithItsFix(t *testing.T) {
	f := newFakes(t)
	f.set(t, "build-fails", toolsTag)
	var out bytes.Buffer
	_, err := prebuild.Build(t.Context(), options(t, repository(t, shopConfig), &out, io.Discard))
	if err == nil || !strings.HasPrefix(err.Error(), "read the build log for the failed step, adding Docker, Chromium, ffmpeg and the parsers\nERROR: failed to solve") || prebuild.CauseOf(err) != prebuild.CausePlatformFailed {
		t.Fatalf("Build: %v, cause %q", err, prebuild.CauseOf(err))
	}
	if first, _, _ := strings.Cut(err.Error(), "\n"); len(prebuild.Prefix+first) > 100 {
		t.Errorf("line 1 has %d characters with its prefix", len(prebuild.Prefix+first))
	}
	if strings.Contains(out.String(), "added the Docker engine") || f.called("docker", "create") {
		t.Errorf("printed\n%s\ndocker ran\n%s", out.String(), f.read("docker.log"))
	}
	if !f.called("docker", "image rm --force "+testName+":base "+toolsTag) {
		t.Errorf("the images are not removed:\n%s", f.read("docker.log"))
	}
}

// TestBuildAddsTheToolsThroughTheWallsProxy is a build behind a wall: the tools step
// builds with the docker configuration that has the proxies, which apt reaches the
// base's sources through, and the step that sets the user builds without them.
func TestBuildAddsTheToolsThroughTheWallsProxy(t *testing.T) {
	f := newFakes(t)
	original := originalDockerConfig(t, `{"proxies":{"default":{"httpProxy":"http://172.30.0.1:3128","noProxy":"localhost"}}}`)
	t.Setenv("DOCKER_CONFIG", original)
	o := options(t, repository(t, shopConfig), io.Discard, io.Discard)
	o.Env, o.Walled = os.Environ(), true
	if _, err := prebuild.Build(t.Context(), o); err != nil {
		t.Fatalf("Build: %v", err)
	}
	if got := f.read("build-config-" + strings.NewReplacer(":", "_", "/", "_").Replace(toolsTag)); !strings.Contains(got, "172.30.0.1:3128") {
		t.Errorf("the tools step read the docker configuration %q", got)
	}
	if got := f.read("build-config-" + testName + "_top"); strings.Contains(got, "proxies") {
		t.Errorf("the user step read the docker configuration %q", got)
	}
	if strings.Contains(f.read("dockerfiles"), "172.30.0.1") {
		t.Errorf("a Dockerfile has the proxy:\n%s", f.read("dockerfiles"))
	}
}

// checkDownloadErrors runs the download's status check of the Ubuntu Dockerfile under sh,
// in a temporary folder with a fake curl that prints a status, for a redirect and for a
// missing archive, with no network. Line 1 of stderr is the fix alone, at most 100
// characters; line 2 has the URL and the status.
func checkDownloadErrors(t *testing.T, dockerfile string) {
	t.Helper()
	start := strings.Index(dockerfile, `status="$(curl`)
	end := strings.Index(dockerfile, "\n && { echo \"$sum")
	if start < 0 || end < start {
		t.Fatalf("the Dockerfile has no status check:\n%s", dockerfile)
	}
	fragment := strings.TrimSuffix(strings.TrimSpace(dockerfile[start:end]), `\`)
	for _, status := range []string{"307", "404"} {
		dir := t.TempDir()
		writeFake(t, filepath.Join(dir, "curl"), "printf %s "+status+"\n")
		script := "set -eu\narchive=linux64/chrome-linux64.zip\n" + fragment + "\n"
		c := exec.Command("sh", "-c", script)
		c.Env = []string{"PATH=" + dir + ":/usr/bin:/bin"}
		var stdout, stderr bytes.Buffer
		c.Stdout, c.Stderr = &stdout, &stderr
		err := c.Run()
		if ee, ok := err.(*exec.ExitError); !ok || ee.ExitCode() != 1 {
			t.Fatalf("status %s: the check exited with %v, want status 1\nstderr: %s", status, err, stderr.String())
		}
		first, rest, _ := strings.Cut(strings.TrimSuffix(stderr.String(), "\n"), "\n")
		if first != "Check that the build can reach storage.googleapis.com." || len(first) > 100 {
			t.Errorf("status %s: line 1 of stderr is %q (%d characters)", status, first, len(first))
		}
		want := "the download of https://storage.googleapis.com/chrome-for-testing-public/161.0.8219.4/linux64/chrome-linux64.zip returned status " + status + ", not 200"
		if rest != want {
			t.Errorf("status %s: line 2 of stderr is %q, want %q", status, rest, want)
		}
	}
}

// TestToolsDockerfileAddsTheDockerEngine is the Dockerfile for Debian and for Ubuntu 22.04
// and 24.04: it downloads Docker's static archive and the Compose plugin, checks each sum
// before it uses the file, puts the binaries in /usr/local/bin and the plugin in the
// system's cli-plugins folder, installs iptables with apt, and prints the versions.
func TestToolsDockerfileAddsTheDockerEngine(t *testing.T) {
	pins := prebuild.DockerPins
	for _, kind := range []string{"debian", "ubuntu22.04", "ubuntu24.04"} {
		t.Run(kind, func(t *testing.T) {
			got := prebuild.ToolsDockerfile("base", kind, "1234:2345", false)
			install := got[strings.Index(got, "apt-get install"):]
			install = install[:strings.Index(install, "apt-get clean")]
			for _, pkg := range []string{" iptables", " curl", " ca-certificates"} {
				if !strings.Contains(install, pkg) {
					t.Errorf("the apt install lacks%s:\n%s", pkg, install)
				}
			}
			for _, want := range []string{
				"amd64) docker_dir=x86_64; docker_sum=" + pins["DOCKER_SHA256_AMD64"] + "; compose_arch=x86_64; compose_sum=" + pins["COMPOSE_SHA256_AMD64"] + " ;;",
				"arm64) docker_dir=aarch64; docker_sum=" + pins["DOCKER_SHA256_ARM64"] + "; compose_arch=aarch64; compose_sum=" + pins["COMPOSE_SHA256_ARM64"] + " ;;",
				"https://download.docker.com/linux/static/stable/$docker_dir/docker-" + pins["DOCKER_VERSION"] + ".tgz",
				"https://github.com/docker/compose/releases/download/v" + pins["COMPOSE_VERSION"] + "/docker-compose-linux-$compose_arch",
				`echo "$docker_sum  /tmp/docker.tgz" | sha256sum -c -`,
				`echo "$compose_sum  /tmp/docker-compose" | sha256sum -c -`,
				"tar -xzf /tmp/docker.tgz -C /usr/local/bin --strip-components=1 --no-same-owner",
				"docker/dockerd docker/containerd docker/containerd-shim-runc-v2 docker/runc",
				"docker/docker-init docker/docker-proxy docker/docker",
				"install -D -m 0755 -o 0 -g 0 /tmp/docker-compose /usr/local/lib/docker/cli-plugins/docker-compose",
				`echo "dockerd: $(dockerd --version)"`,
				`echo "docker: $(docker --version)"`,
				"env -u DOCKER_CONFIG docker compose version",
			} {
				if !strings.Contains(got, want) {
					t.Errorf("the Dockerfile lacks %q:\n%s", want, got)
				}
			}
			// Each sum is checked before the file is used, and the install runs as root.
			tgz, tar := strings.Index(got, "sha256sum -c - \\\n      || { echo \"Update the sums in internal/prebuild/tools.go: the download of docker-"), strings.Index(got, "tar -xzf")
			plugin := strings.Index(got, "sha256sum -c - \\\n      || { echo \"Update the sums in internal/prebuild/tools.go: the download of docker-compose")
			if tgz < 0 || tgz > tar || plugin < tar || plugin > strings.Index(got, "install -D") {
				t.Errorf("a sum is not checked before its file is used:\n%s", got)
			}
			if i, u := strings.Index(got, "tar -xzf"), strings.Index(got, "\nUSER 1234:2345\n"); i < strings.Index(got, "\nUSER 0:0\n") || i > u {
				t.Error("the install does not run as root")
			}
			// Docker's site does not redirect, so its download follows none. GitHub serves
			// the Compose release from a redirect, which the download follows on https alone.
			if c := lineWith(got, "--output /tmp/docker.tgz"); !strings.Contains(c, "--max-redirs 0") || strings.Contains(c, "--location") {
				t.Errorf("the Docker download follows a redirect: %s", c)
			}
			if c := lineWith(got, "--output /tmp/docker-compose"); !strings.Contains(c, "--location") || !strings.Contains(c, "--proto-redir '=https'") || !strings.Contains(c, "--max-redirs 5") {
				t.Errorf("the Compose download does not follow its redirect on https: %s", c)
			}
			if strings.Contains(got, "daemon.json") || strings.Contains(got, "groupadd") {
				t.Error("the Dockerfile adds a daemon configuration or a docker group")
			}
		})
	}
}

// TestToolsDockerVersionsEqualTheAgentDockerImage is the ARGs of images/agent-docker/Dockerfile
// for Docker and Compose: each has the value the tools step has, so there is one version
// to change.
func TestToolsDockerVersionsEqualTheAgentDockerImage(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("..", "..", "images", "agent-docker", "Dockerfile"))
	if err != nil {
		t.Fatal(err)
	}
	args := map[string]string{}
	for _, line := range strings.Split(string(b), "\n") {
		if name, value, ok := strings.Cut(strings.TrimPrefix(line, "ARG "), "="); ok && strings.HasPrefix(line, "ARG ") {
			args[name] = value
		}
	}
	for name, want := range prebuild.DockerPins {
		if got, ok := args[name]; !ok {
			t.Errorf("images/agent-docker/Dockerfile has no ARG %s", name)
		} else if got != want {
			t.Errorf("images/agent-docker/Dockerfile has %s=%s, internal/prebuild/tools.go has %s", name, got, want)
		}
	}
}

// lineWith is the whole line of text that contains s, "" when none does.
func lineWith(text, s string) string {
	for _, line := range strings.Split(text, "\n") {
		if strings.Contains(line, s) {
			return line
		}
	}
	return ""
}
