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
	"time"

	"github.com/qoryai/qory/internal/prebuild"
	"github.com/qoryai/qory/internal/runtimelist"
)

// testRegistry is the instance's registry of the tests.
const testRegistry = "registry.example.com"

// pinnedDigest is a digest of no image.
const pinnedDigest = "sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

// TestBuildKeepsTheEnvironmentImageByTheSharingRule is each case of the sharing rule:
// the image form and a build in .devcontainer/ keep the environment image apart, tagged
// and left for the caller; a Dockerfile, a build context or a local feature outside
// .devcontainer/, and a variable of the host, keep none, with a line with the
// reason.
func TestBuildKeepsTheEnvironmentImageByTheSharingRule(t *testing.T) {
	const dockerfile = "FROM alpine:3.20\n"
	cases := []struct {
		name   string
		files  map[string]string
		link   [2]string
		reason string
	}{
		{name: "image form", files: map[string]string{".devcontainer/devcontainer.json": `{"image": "alpine:3.20"}`}},
		{name: "image form in .devcontainer.json", files: map[string]string{".devcontainer.json": `{"image": "alpine:3.20"}`}},
		{name: "build in .devcontainer", files: map[string]string{
			".devcontainer/devcontainer.json": `{"build": {"dockerfile": "Dockerfile"}}`, ".devcontainer/Dockerfile": dockerfile}},
		{name: "build with a context in .devcontainer", files: map[string]string{
			".devcontainer/devcontainer.json": `{"build": {"dockerfile": "docker/Dockerfile", "context": "."}}`, ".devcontainer/docker/Dockerfile": dockerfile}},
		{name: "local feature in .devcontainer", files: map[string]string{
			".devcontainer/devcontainer.json": `{"image": "alpine:3.20", "features": {"./feature": {}}}`, ".devcontainer/feature/install.sh": "true\n"}},
		{name: "context at the root", files: map[string]string{
			".devcontainer/devcontainer.json": `{"build": {"dockerfile": "Dockerfile", "context": ".."}}`, ".devcontainer/Dockerfile": dockerfile},
			reason: "the build context is outside .devcontainer/"},
		{name: "context through a link to the root", files: map[string]string{
			".devcontainer/devcontainer.json": `{"build": {"dockerfile": "Dockerfile", "context": "root"}}`, ".devcontainer/Dockerfile": dockerfile},
			link: [2]string{"..", ".devcontainer/root"}, reason: "the build context is outside .devcontainer/"},
		{name: "build in .devcontainer.json", files: map[string]string{
			".devcontainer.json": `{"build": {"dockerfile": ".devcontainer/Dockerfile", "context": ".devcontainer"}}`, ".devcontainer/Dockerfile": dockerfile}},
		{name: "build in .devcontainer.json from the root", files: map[string]string{
			".devcontainer.json": `{"build": {"dockerfile": "Dockerfile"}}`, "Dockerfile": dockerfile},
			reason: "the Dockerfile is outside .devcontainer/"},
		{name: "Dockerfile at the root", files: map[string]string{
			".devcontainer/devcontainer.json": `{"build": {"dockerfile": "../Dockerfile", "context": "."}}`, "Dockerfile": dockerfile},
			reason: "the Dockerfile is outside .devcontainer/"},
		{name: "local feature at the root", files: map[string]string{
			".devcontainer/devcontainer.json": `{"image": "alpine:3.20", "features": {"../feature": {}}}`, "feature/install.sh": "true\n"},
			reason: "a local feature is outside .devcontainer/"},
		{name: "local feature of .devcontainer.json", files: map[string]string{
			".devcontainer.json": `{"image": "alpine:3.20", "features": {"./feature": {}}}`, "feature/install.sh": "true\n"},
			reason: "a local feature is outside .devcontainer/"},
		{name: "a variable of the host in a feature's option", files: map[string]string{
			".devcontainer/devcontainer.json": `{"image": "alpine:3.20", "features": {"ghcr.io/devcontainers/features/node:1": {"version": "${localEnv:NODE}"}}}`},
			reason: "a build member uses ${localEnv:…}, ${env:…}, ${localWorkspaceFolder…} or ${devcontainerId}"},
		{name: "a variable of the host by its earlier name in a feature's option", files: map[string]string{
			".devcontainer/devcontainer.json": `{"image": "alpine:3.20", "features": {"ghcr.io/devcontainers/features/node:1": {"version": "${env:NODE}"}}}`},
			reason: "a build member uses ${localEnv:…}, ${env:…}, ${localWorkspaceFolder…} or ${devcontainerId}"},
		{name: "the container's id in a feature's option", files: map[string]string{
			".devcontainer/devcontainer.json": `{"image": "alpine:3.20", "features": {"ghcr.io/devcontainers/features/node:1": {"name": "${devcontainerId}"}}}`},
			reason: "a build member uses ${localEnv:…}, ${env:…}, ${localWorkspaceFolder…} or ${devcontainerId}"},
		{name: "the workspace folder in a feature's option", files: map[string]string{
			".devcontainer/devcontainer.json": `{"image": "alpine:3.20", "features": {"ghcr.io/devcontainers/features/node:1": {"path": "${localWorkspaceFolderBasename}"}}}`},
			reason: "a build member uses ${localEnv:…}, ${env:…}, ${localWorkspaceFolder…} or ${devcontainerId}"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newFakes(t)
			repo := t.TempDir()
			writeFiles(t, repo, c.files)
			if c.link[0] != "" {
				if err := os.Symlink(c.link[0], filepath.Join(repo, filepath.FromSlash(c.link[1]))); err != nil {
					t.Fatal(err)
				}
			}
			var out bytes.Buffer
			res, err := prebuild.Build(t.Context(), options(t, repo, &out, io.Discard))
			if err != nil {
				t.Fatalf("Build: %v\n%s", err, out.String())
			}
			removed := f.calls("docker")[len(f.calls("docker"))-1]
			if c.reason == "" {
				if res.Environment != testName+":environment" || !f.called("docker", "tag "+testName+":base "+testName+":environment") {
					t.Errorf("kept %q; docker ran\n%s", res.Environment, f.read("docker.log"))
				}
				if !strings.Contains(out.String(), "build: kept the environment image as "+testName+":environment\n") {
					t.Errorf("printed\n%s", out.String())
				}
				if strings.Contains(removed, ":environment") {
					t.Errorf("the environment image is removed: %s", removed)
				}
				return
			}
			if res.Environment != "" || f.called("docker", "tag") {
				t.Errorf("kept %q; docker ran\n%s", res.Environment, f.read("docker.log"))
			}
			want := "build: kept no separate environment image, since " + c.reason + "; the target image contains the whole build\n"
			if !strings.Contains(out.String(), want) {
				t.Errorf("printed\n%s\nwant\n%s", out.String(), want)
			}
		})
	}
}

// TestBuildWithNoEnvironmentKeepsNone is a build with NoEnvironment, of a definition the
// sharing rule keeps and of one it does not: it tags no environment image and prints no
// line about one.
func TestBuildWithNoEnvironmentKeepsNone(t *testing.T) {
	for name, files := range map[string]map[string]string{
		"kept by the rule": {".devcontainer/devcontainer.json": `{"image": "alpine:3.20"}`},
		"not kept by the rule": {
			".devcontainer/devcontainer.json": `{"build": {"dockerfile": "Dockerfile", "context": ".."}}`, ".devcontainer/Dockerfile": "FROM alpine:3.20\n"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFakes(t)
			repo := t.TempDir()
			writeFiles(t, repo, files)
			var out bytes.Buffer
			o := options(t, repo, &out, io.Discard)
			o.NoEnvironment = true
			res, err := prebuild.Build(t.Context(), o)
			if err != nil {
				t.Fatalf("Build: %v\n%s", err, out.String())
			}
			if res.Environment != "" || res.Target == "" || f.called("docker", "tag") {
				t.Errorf("result %+v; docker ran\n%s", res, f.read("docker.log"))
			}
			if strings.Contains(out.String(), "environment image") {
				t.Errorf("printed\n%s", out.String())
			}
		})
	}
}

// committedRef commits every file of repo, a new git repository, and returns the git
// object id of object in that commit, "" when it has none.
func committedRef(t *testing.T, repo, object string, initArgs ...string) string {
	t.Helper()
	git := func(args ...string) (string, error) {
		c := exec.Command("git", append([]string{"-C", repo}, args...)...)
		c.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + repo, "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=" + os.DevNull,
			"GIT_AUTHOR_NAME=Test", "GIT_AUTHOR_EMAIL=test@example.com", "GIT_COMMITTER_NAME=Test", "GIT_COMMITTER_EMAIL=test@example.com"}
		out, err := c.CombinedOutput()
		return strings.TrimSpace(string(out)), err
	}
	for _, args := range [][]string{append([]string{"init", "--quiet"}, initArgs...), {"add", "--all"}, {"commit", "--quiet", "-m", "first"}} {
		if out, err := git(args...); err != nil {
			t.Fatalf("git %q: %v\n%s", args, err, out)
		}
	}
	ref, err := git("rev-parse", "--verify", "--quiet", "HEAD:"+object)
	if err != nil {
		return ""
	}
	return ref
}

// TestBuiltWithin is whether the files an environment image is built from are all in the
// object an environment_ref is the id of, and that object is on disk what the ref is the
// id of: the folder .devcontainer, where the configuration, Dockerfile, context and
// local features must be, with no link out of it; or the file .devcontainer.json, which
// must be the configuration and read no other file. A repository with no configuration
// the build takes passes, since its build stops first. Each ref is the one git commits,
// so an executable file and a link inside the folder hash as git hashes them.
func TestBuiltWithin(t *testing.T) {
	const dockerfile = "FROM alpine:3.20\n"
	image := `{"image": "alpine:3.20", "features": {"ghcr.io/devcontainers/features/node:1": {}}}`
	for _, c := range []struct {
		name, object string
		files        map[string]string
		link         [2]string
		want         error
	}{
		{"folder: image form", ".devcontainer", map[string]string{".devcontainer/devcontainer.json": image}, [2]string{}, nil},
		{"folder: a script, a nested folder and a link inside", ".devcontainer", map[string]string{
			".devcontainer/devcontainer.json": image, ".devcontainer/x/y/z.sh": "true\n", ".devcontainer/x.json": "{}"},
			[2]string{"x/y/z.sh", ".devcontainer/link.sh"}, nil},
		{"folder: a link out of it", ".devcontainer", map[string]string{
			".devcontainer/devcontainer.json": image, "ignore": "*\n"}, [2]string{"../ignore", ".devcontainer/.dockerignore"}, prebuild.ErrNotOnDisk},
		{"folder: build and local feature in it", ".devcontainer", map[string]string{
			".devcontainer/devcontainer.json": `{"build": {"dockerfile": "Dockerfile"}, "features": {"./feature": {}}}`,
			".devcontainer/Dockerfile":        dockerfile, ".devcontainer/feature/install.sh": "true\n"}, [2]string{}, nil},
		{"folder: no configuration in it, one at the root", ".devcontainer", map[string]string{
			".devcontainer/README.md": "notes\n", ".devcontainer.json": image}, [2]string{}, prebuild.ErrOutside},
		{"folder: context at the root", ".devcontainer", map[string]string{
			".devcontainer/devcontainer.json": `{"build": {"dockerfile": "Dockerfile", "context": ".."}}`, ".devcontainer/Dockerfile": dockerfile}, [2]string{}, prebuild.ErrOutside},
		{"folder: Dockerfile at the root", ".devcontainer", map[string]string{
			".devcontainer/devcontainer.json": `{"build": {"dockerfile": "../Dockerfile", "context": "."}}`, "Dockerfile": dockerfile}, [2]string{}, prebuild.ErrOutside},
		{"folder: Dockerfile through a link to the root", ".devcontainer", map[string]string{
			".devcontainer/devcontainer.json": `{"build": {"dockerfile": "Dockerfile"}}`, "Dockerfile": dockerfile}, [2]string{"../Dockerfile", ".devcontainer/Dockerfile"}, prebuild.ErrNotOnDisk},
		{"folder: local feature at the root", ".devcontainer", map[string]string{
			".devcontainer/devcontainer.json": `{"image": "alpine:3.20", "features": {"../feature": {}}}`, "feature/install.sh": "true\n"}, [2]string{}, prebuild.ErrOutside},
		{"file: image form", ".devcontainer.json", map[string]string{".devcontainer.json": image}, [2]string{}, nil},
		{"file: a Dockerfile", ".devcontainer.json", map[string]string{
			".devcontainer.json": `{"build": {"dockerfile": "Dockerfile"}}`, "Dockerfile": dockerfile}, [2]string{}, prebuild.ErrOutside},
		{"file: a Dockerfile in .devcontainer", ".devcontainer.json", map[string]string{
			".devcontainer.json": `{"build": {"dockerfile": ".devcontainer/Dockerfile", "context": ".devcontainer"}}`, ".devcontainer/Dockerfile": dockerfile}, [2]string{}, prebuild.ErrOutside},
		{"file: a local feature", ".devcontainer.json", map[string]string{
			".devcontainer.json": `{"image": "alpine:3.20", "features": {"./feature": {}}}`, "feature/install.sh": "true\n"}, [2]string{}, prebuild.ErrOutside},
		{"file: the configuration in the folder", ".devcontainer.json", map[string]string{".devcontainer/devcontainer.json": image}, [2]string{}, prebuild.ErrNotOnDisk},
		{"no object", "", map[string]string{".devcontainer/devcontainer.json": image}, [2]string{}, prebuild.ErrNotOnDisk},
		{"no configuration", ".devcontainer", map[string]string{".devcontainer/README.md": "notes\n"}, [2]string{}, nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			repo := t.TempDir()
			writeFiles(t, repo, c.files)
			if c.link[0] != "" {
				if err := os.Symlink(c.link[0], filepath.Join(repo, filepath.FromSlash(c.link[1]))); err != nil {
					t.Fatal(err)
				}
			}
			if c.name == "folder: a script, a nested folder and a link inside" {
				if err := os.Chmod(filepath.Join(repo, ".devcontainer/x/y/z.sh"), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			ref := committedRef(t, repo, c.object)
			if got := prebuild.BuiltWithin(repo, c.object, ref); !errors.Is(got, c.want) {
				t.Errorf("%v, want %v (ref %q)", got, c.want, ref)
			}
			if c.want == nil {
				changed := map[string]string{".devcontainer/extra.txt": "x\n"}
				if c.object == ".devcontainer.json" {
					changed = map[string]string{".devcontainer.json": image + " "}
				}
				writeFiles(t, repo, changed)
				if err := prebuild.BuiltWithin(repo, c.object, ref); !errors.Is(err, prebuild.ErrNotOnDisk) {
					t.Errorf("a changed file on disk: %v, want %v", err, prebuild.ErrNotOnDisk)
				}
			}
		})
	}
}

// TestBuiltWithinOnDisk is a folder .devcontainer checked against the ref git commits for
// it: in a repository of SHA-256 ids it is taken, and hashed as SHA-1 it would not be; an
// empty folder in it, and a link whose text leads out of it and back in through a link
// at the root, are each another object on disk, as are links in a loop. Links that go
// up and stay in it are taken.
func TestBuiltWithinOnDisk(t *testing.T) {
	const config = `{"image": "alpine:3.20"}`
	t.Run("a repository of SHA-256 ids", func(t *testing.T) {
		repo := t.TempDir()
		writeFiles(t, repo, map[string]string{".devcontainer/devcontainer.json": config, ".devcontainer/x/y.sh": "true\n"})
		ref := committedRef(t, repo, ".devcontainer", "--object-format=sha256")
		if len(ref) != 64 {
			t.Fatalf("ref %q is not a SHA-256 id", ref)
		}
		if err := prebuild.BuiltWithin(repo, ".devcontainer", ref); err != nil {
			t.Errorf("%v, want nil (ref %q)", err, ref)
		}
		writeFiles(t, repo, map[string]string{".devcontainer/x/y.sh": "false\n"})
		if err := prebuild.BuiltWithin(repo, ".devcontainer", ref); !errors.Is(err, prebuild.ErrNotOnDisk) {
			t.Errorf("a changed file on disk: %v, want %v", err, prebuild.ErrNotOnDisk)
		}
	})
	t.Run("an empty folder in it", func(t *testing.T) {
		repo := t.TempDir()
		writeFiles(t, repo, map[string]string{".devcontainer/devcontainer.json": config})
		ref := committedRef(t, repo, ".devcontainer")
		// git commits no empty folder, and checks one out only as the place of a
		// submodule, here one the ref does not name.
		if err := os.MkdirAll(filepath.Join(repo, ".devcontainer", "empty", "inner"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := prebuild.BuiltWithin(repo, ".devcontainer", ref); !errors.Is(err, prebuild.ErrNotOnDisk) {
			t.Errorf("%v, want %v", err, prebuild.ErrNotOnDisk)
		}
	})
	t.Run("links that go up and stay in it", func(t *testing.T) {
		repo := t.TempDir()
		writeFiles(t, repo, map[string]string{".devcontainer/devcontainer.json": config, ".devcontainer/f.json": "{}"})
		if err := os.MkdirAll(filepath.Join(repo, ".devcontainer", "a"), 0o755); err != nil {
			t.Fatal(err)
		}
		for _, l := range [][2]string{{"..", ".devcontainer/a/x"}, {"x/f.json", ".devcontainer/a/l.json"},
			{"../.devcontainer/f.json", ".devcontainer/up.json"}} {
			if err := os.Symlink(l[0], filepath.Join(repo, filepath.FromSlash(l[1]))); err != nil {
				t.Fatal(err)
			}
		}
		ref := committedRef(t, repo, ".devcontainer")
		if err := prebuild.BuiltWithin(repo, ".devcontainer", ref); err != nil {
			t.Errorf("%v, want nil (ref %q)", err, ref)
		}
	})
	for name, links := range map[string][][2]string{
		"a link to itself":        {{"m", ".devcontainer/m"}},
		"two links to each other": {{"n", ".devcontainer/m"}, {"m", ".devcontainer/n"}},
	} {
		t.Run(name, func(t *testing.T) {
			repo := t.TempDir()
			writeFiles(t, repo, map[string]string{".devcontainer/devcontainer.json": config})
			for _, l := range links {
				if err := os.Symlink(l[0], filepath.Join(repo, filepath.FromSlash(l[1]))); err != nil {
					t.Fatal(err)
				}
			}
			ref := committedRef(t, repo, ".devcontainer")
			// The walk stops after its limit of links; without one it would never end,
			// so the test fails after a while instead of waiting for it.
			done := make(chan error, 1)
			go func() { done <- prebuild.BuiltWithin(repo, ".devcontainer", ref) }()
			select {
			case err := <-done:
				if !errors.Is(err, prebuild.ErrNotOnDisk) {
					t.Errorf("%v, want %v", err, prebuild.ErrNotOnDisk)
				}
			case <-time.After(30 * time.Second):
				t.Fatal("the walk of a link loop did not end")
			}
		})
	}
	t.Run("a link out and back in through a link at the root", func(t *testing.T) {
		repo := t.TempDir()
		writeFiles(t, repo, map[string]string{".devcontainer/devcontainer.json": config, ".devcontainer/x.json": "{}"})
		for _, l := range [][2]string{{".devcontainer", "o"}, {"../o/x.json", ".devcontainer/link.json"}} {
			if err := os.Symlink(l[0], filepath.Join(repo, filepath.FromSlash(l[1]))); err != nil {
				t.Fatal(err)
			}
		}
		ref := committedRef(t, repo, ".devcontainer")
		if err := prebuild.BuiltWithin(repo, ".devcontainer", ref); !errors.Is(err, prebuild.ErrNotOnDisk) {
			t.Errorf("%v, want %v", err, prebuild.ErrNotOnDisk)
		}
	})
}

// TestBuildRemovesTheEnvironmentImageOnFailure is a build that kept the environment
// image apart and then failed: the image is removed with the others.
func TestBuildRemovesTheEnvironmentImageOnFailure(t *testing.T) {
	f := newFakes(t)
	f.set(t, "start.sh", "exit 137\n")
	o := options(t, repository(t, shopConfig), io.Discard, io.Discard)
	o.EnvironmentTag = "acme/shop-environment:1"
	res, err := prebuild.Build(t.Context(), o)
	if err == nil || res != (prebuild.Result{}) {
		t.Fatalf("Build: %+v, %v", res, err)
	}
	if !f.called("docker", "tag "+testName+":base acme/shop-environment:1") ||
		!f.called("docker", "image rm --force "+testName+":base "+testName+":tools "+testName+":top acme/shop-environment:1") {
		t.Errorf("docker ran\n%s", f.read("docker.log"))
	}
}

// TestBuildNamesTheSideOfAStandardImage is a standard image, shared/<name> in the
// instance's registry, that the build cannot start from: one its registry does not have
// is the configuration's, commands_failed; a denied or failed pull, and a refusal of the
// pulled image, are Qory's side, platform_failed, since Qory runs that registry.
func TestBuildNamesTheSideOfAStandardImage(t *testing.T) {
	const standard = testRegistry + "/shared/factory"
	for why, cause := range map[string]prebuild.Cause{
		"Error response from daemon: manifest for " + standard + ":1 not found: manifest unknown: manifest unknown":                                                                        prebuild.CauseCommandsFailed,
		"Error response from daemon: pull access denied for " + standard + ", repository does not exist or may require 'docker login': denied: requested access to the resource is denied": prebuild.CausePlatformFailed,
		"Error response from daemon: unauthorized: authentication required":                                                                                                                prebuild.CausePlatformFailed,
		`Error response from daemon: Get "https://` + testRegistry + `/v2/": dial tcp: lookup ` + testRegistry + `: no such host`:                                                          prebuild.CausePlatformFailed,
	} {
		f := newFakes(t)
		f.set(t, "pull.sh", "printf '%s\\n' '"+strings.ReplaceAll(why, "'", `'\''`)+"' >&2; exit 1\n")
		o := options(t, repository(t, `{"image": "`+standard+`:1", "onCreateCommand": "make"}`), io.Discard, io.Discard)
		o.Registry = testRegistry
		_, err := prebuild.Build(t.Context(), o)
		if got := prebuild.CauseOf(err); err == nil || got != cause {
			t.Errorf("%s: %v, cause %q, want %q", why, err, got, cause)
		}
	}
	f := newFakes(t)
	f.set(t, "config-"+strings.NewReplacer(":", "_", "/", "_").Replace(standard+"@sha256:"+baseDigest), `{"Env":["LD_PRELOAD=/x.so"]}`)
	o := options(t, repository(t, `{"image": "`+standard+`:1", "onCreateCommand": "make"}`), io.Discard, io.Discard)
	o.Registry = testRegistry
	_, err := prebuild.Build(t.Context(), o)
	var refusal *prebuild.RefusedError
	if !errors.As(err, &refusal) || prebuild.CauseOf(err) != prebuild.CausePlatformFailed {
		t.Errorf("a refused standard image: %v, cause %q", err, prebuild.CauseOf(err))
	}
	// The same denial of an image outside shared/ is the configuration's.
	f = newFakes(t)
	f.set(t, "pull.sh", "echo 'Error response from daemon: unauthorized: authentication required' >&2; exit 1\n")
	o = options(t, repository(t, `{"image": "`+testRegistry+`/acme/shop-dev:1", "onCreateCommand": "make"}`), io.Discard, io.Discard)
	o.Registry = testRegistry
	if _, err := prebuild.Build(t.Context(), o); prebuild.CauseOf(err) != prebuild.CauseCommandsFailed {
		t.Errorf("a denied image outside shared/: %v, cause %q", err, prebuild.CauseOf(err))
	}
}

// TestBuildStartsFromAStandardImage is the image form of a standard image, shared/<name>,
// with no feature and no Dockerfile: no environment step, the target step from the
// image by digest with the agent added there, and the image as the base. With a feature,
// or from a Dockerfile, the environment step builds, and the base is the standard image
// still.
func TestBuildStartsFromAStandardImage(t *testing.T) {
	const standard = testRegistry + "/shared/factory"
	t.Run("alone", func(t *testing.T) {
		f := newFakes(t)
		var out bytes.Buffer
		o := options(t, repository(t, `{"image": "`+standard+`:1", "onCreateCommand": "make"}`), &out, io.Discard)
		o.Registry = testRegistry
		res, err := prebuild.Build(t.Context(), o)
		if err != nil {
			t.Fatalf("Build: %v\n%s", err, out.String())
		}
		base := standard + "@sha256:" + baseDigest
		if res != (prebuild.Result{Target: "acme/shop:prebuild", Base: base}) {
			t.Errorf("the result is %+v", res)
		}
		if got := f.calls("devcontainer"); !slices.Equal(got, []string{"--version"}) {
			t.Errorf("devcontainer ran %q", got)
		}
		if !f.called("docker", "pull "+standard+":1") || f.called("docker", "tag") {
			t.Errorf("docker ran\n%s", f.read("docker.log"))
		}
		if !strings.HasPrefix(f.read("dockerfiles"), prebuild.ToolsDockerfile(base, "debian", "1234:2345", false)+"FROM "+testName+":tools\nUSER 1234:2345\n") {
			t.Errorf("the Dockerfiles are\n%s", f.read("dockerfiles"))
		}
		if !strings.Contains(out.String(), "build: pulled the standard image "+base+" in ") ||
			!strings.Contains(out.String(), "; the environment step adds nothing to it\n") ||
			strings.Contains(out.String(), "development container image") {
			t.Errorf("printed\n%s", out.String())
		}
	})
	for name, files := range map[string]map[string]string{
		"with a feature": {".devcontainer/devcontainer.json": `{"image": "` + standard + `:1", "features": {"ghcr.io/devcontainers/features/node:1": {}}}`},
		"from a Dockerfile": {".devcontainer/devcontainer.json": `{"build": {"dockerfile": "Dockerfile"}}`,
			".devcontainer/Dockerfile": "FROM " + standard + ":1\nRUN true\n"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFakes(t)
			repo := t.TempDir()
			writeFiles(t, repo, files)
			o := options(t, repo, io.Discard, io.Discard)
			o.Registry = testRegistry
			res, err := prebuild.Build(t.Context(), o)
			if err != nil {
				t.Fatalf("Build: %v", err)
			}
			if res != (prebuild.Result{Environment: testName + ":environment", Target: "acme/shop:prebuild", Base: standard + "@sha256:" + baseDigest}) {
				t.Errorf("the result is %+v", res)
			}
			if !f.called("devcontainer", "build") || !f.called("docker", "pull "+standard+":1") {
				t.Errorf("ran\n%s\n%s", f.read("devcontainer.log"), f.read("docker.log"))
			}
		})
	}
}

// TestBuildStartsFromAnEnvironmentImage is a build given an environment image: no
// environment step, the target step from that image with the wall user set there, no
// environment image kept and no base.
func TestBuildStartsFromAnEnvironmentImage(t *testing.T) {
	f := newFakes(t)
	env := testRegistry + "/acme/environments/0123456789abcdef@" + pinnedDigest
	var out bytes.Buffer
	o := options(t, repository(t, `{"image": "debian:12", "features": {"ghcr.io/devcontainers/features/node:1": {}}}`), &out, io.Discard)
	o.Registry, o.EnvironmentImage = testRegistry, env
	res, err := prebuild.Build(t.Context(), o)
	if err != nil {
		t.Fatalf("Build: %v\n%s", err, out.String())
	}
	if res != (prebuild.Result{Target: "acme/shop:prebuild"}) {
		t.Errorf("the result is %+v", res)
	}
	if got := f.calls("devcontainer"); !slices.Equal(got, []string{"--version"}) {
		t.Errorf("devcontainer ran %q", got)
	}
	if !f.called("docker", "pull "+env) || f.called("docker", "image inspect --format {{json .RepoDigests}}") || !f.called("docker", "image inspect --format {{json .Config}} "+env) {
		t.Errorf("docker ran\n%s", f.read("docker.log"))
	}
	if !strings.HasPrefix(f.read("dockerfiles"), prebuild.ToolsDockerfile(env, "debian", "1234:2345", false)+"FROM "+testName+":tools\nUSER 1234:2345\n") {
		t.Errorf("the Dockerfiles are\n%s", f.read("dockerfiles"))
	}
	if want := "build: pulled the environment image " + env + " in "; !strings.Contains(out.String(), want) {
		t.Errorf("printed\n%s\nwant %q", out.String(), want)
	}
}

// TestBuildRefusesAPulledImage is an environment image whose devcontainer.metadata asks
// for access to the host, or whose environment changes what the agent does: refused,
// named, before the target step.
func TestBuildRefusesAPulledImage(t *testing.T) {
	env := testRegistry + "/acme/environments/0123456789abcdef@" + pinnedDigest
	for config, want := range map[string]string{
		`{"Labels":{"devcontainer.metadata":"[{\"privileged\":true}]"}}`: "build from an image whose devcontainer.metadata label sets no access to the host: " + env + " sets privileged",
		`{"Labels":{"devcontainer.metadata":"[{"}}`:                      "build from an image whose devcontainer.metadata label is valid JSON: the label of " + env + " is not",
		`{"Env":["LD_PRELOAD=/x.so"]}`:                                   "build from an image whose environment does not set LD_PRELOAD, since these variables change what the agent does: " + env + " sets them",
	} {
		t.Run(want[:40], func(t *testing.T) {
			f := newFakes(t)
			f.set(t, "config-"+strings.NewReplacer(":", "_", "/", "_").Replace(env), config)
			o := options(t, repository(t, shopConfig), io.Discard, io.Discard)
			o.EnvironmentImage = env
			_, err := prebuild.Build(t.Context(), o)
			var refusal *prebuild.RefusedError
			if !errors.As(err, &refusal) || err.Error() != want || prebuild.CauseOf(err) != prebuild.CausePlatformFailed {
				t.Fatalf("Build: %v, cause %q\nwant %s", err, prebuild.CauseOf(err), want)
			}
			if f.called("docker", "build") || f.called("docker", "create") {
				t.Errorf("docker ran\n%s", f.read("docker.log"))
			}
		})
	}
}

// TestAReusedEnvironmentImageIsCheckedForTheRunsRuntimes is an environment image that
// sets CODEX_HOME, which a later run reuses: a run of Claude Code alone starts from it,
// and a run of Codex is refused, before the target step.
func TestAReusedEnvironmentImageIsCheckedForTheRunsRuntimes(t *testing.T) {
	env := testRegistry + "/acme/environments/0123456789abcdef@" + pinnedDigest
	claude := runtimelist.Runtime{Name: "claude", Title: "Claude Code", SystemConfig: []string{"/etc/claude-code"}, EnvPrefixes: []string{"CLAUDE_", "ANTHROPIC_"}, Denies: []string{"BUN_OPTIONS"}}
	codex := runtimelist.Runtime{Name: "codex", Title: "Codex", SystemConfig: []string{"/etc/codex"}, EnvPrefixes: []string{"CODEX_"}, Denies: []string{"OPENAI_BASE_URL"}}
	for _, c := range []struct {
		name string
		with []runtimelist.Runtime
		want string
	}{
		{"claude", []runtimelist.Runtime{claude}, ""},
		{"codex", []runtimelist.Runtime{codex}, "build from an image whose environment does not set CODEX_HOME, since these variables change what the agent does: " + env + " sets them"},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newFakes(t)
			f.set(t, "config-"+strings.NewReplacer(":", "_", "/", "_").Replace(env), `{"Env":["CODEX_HOME=/x"]}`)
			o := options(t, repository(t, shopConfig), io.Discard, io.Discard)
			o.EnvironmentImage = env
			o.Runtimes = c.with
			_, err := prebuild.Build(t.Context(), o)
			switch {
			case c.want == "" && err != nil:
				t.Fatalf("Build: %v", err)
			case c.want != "" && (err == nil || err.Error() != c.want):
				t.Fatalf("Build: %v\nwant %s", err, c.want)
			case c.want != "" && f.called("docker", "build"):
				t.Errorf("docker ran\n%s", f.read("docker.log"))
			}
		})
	}
}

// TestBuildRefusesTheOptionsOfTheSteps is each option of the two steps no image is
// built from: refused before any program runs.
func TestBuildRefusesTheOptionsOfTheSteps(t *testing.T) {
	for want, set := range map[string]func(o *prebuild.Options){
		`give the build the registry's address as a host name, with a port or none: "https://registry.example.com" is not one`: func(o *prebuild.Options) { o.Registry = "https://registry.example.com" },
		`give the environment image as name@sha256:<64 hexadecimal digits>: "` + testRegistry + `/acme/environments/0123456789abcdef:1" is not in that form`: func(o *prebuild.Options) {
			o.EnvironmentImage = testRegistry + "/acme/environments/0123456789abcdef:1"
		},
		`give the build a name for the environment image with no digest: "--privileged" is not one`: func(o *prebuild.Options) { o.EnvironmentTag = "--privileged" },
	} {
		t.Run(want[:30], func(t *testing.T) {
			f := newFakes(t)
			o := options(t, repository(t, shopConfig), io.Discard, io.Discard)
			set(&o)
			_, err := prebuild.Build(t.Context(), o)
			var refusal *prebuild.RefusedError
			if !errors.As(err, &refusal) || err.Error() != want || prebuild.CauseOf(err) != prebuild.CausePlatformFailed {
				t.Fatalf("Build: %v, cause %q\nwant %s", err, prebuild.CauseOf(err), want)
			}
			if f.read("docker.log") != "" || f.read("devcontainer.log") != "" {
				t.Error("a program ran")
			}
		})
	}
}

// TestBuildReadsImagesAsWritten is a definition with an image, or a Dockerfile, and
// features, with the instance's registry set: the devcontainer command reads the
// repository's configuration as written, and the base is pulled from its registry. A
// base by digest is not pulled.
func TestBuildReadsImagesAsWritten(t *testing.T) {
	t.Run("image", func(t *testing.T) {
		f := newFakes(t)
		config := `{"image": "debian:12", "features": {"ghcr.io/devcontainers/features/git:1": {}}}`
		var out bytes.Buffer
		o := options(t, repository(t, config), &out, io.Discard)
		o.Registry = testRegistry
		res, err := prebuild.Build(t.Context(), o)
		if err != nil {
			t.Fatalf("Build: %v\n%s", err, out.String())
		}
		if got := f.read("build.config"); got != config {
			t.Errorf("the devcontainer command read %s", got)
		}
		if !f.called("docker", "pull debian:12") || res.Base != "debian@sha256:"+baseDigest {
			t.Errorf("the base is %q; docker ran\n%s", res.Base, f.read("docker.log"))
		}
	})
	t.Run("pinned image", func(t *testing.T) {
		f := newFakes(t)
		o := options(t, repository(t, `{"image": "alpine:3.20@`+pinnedDigest+`"}`), io.Discard, io.Discard)
		o.Registry = testRegistry
		res, err := prebuild.Build(t.Context(), o)
		if err != nil {
			t.Fatalf("Build: %v", err)
		}
		if res.Base != "alpine@"+pinnedDigest || f.called("docker", "pull") {
			t.Errorf("the base is %q; docker ran\n%s", res.Base, f.read("docker.log"))
		}
	})
	t.Run("Dockerfile", func(t *testing.T) {
		f := newFakes(t)
		dockerfile := "ARG V=11\nFROM mcr.microsoft.com/devcontainers/base:${V} AS base\nFROM base\n"
		config := `{"build": {"dockerfile": "Dockerfile", "args": {"V": "12"}}, "features": {"ghcr.io/devcontainers/features/node:1": {}}}`
		repo := repository(t, config)
		writeFiles(t, repo, map[string]string{".devcontainer/Dockerfile": dockerfile})
		var out bytes.Buffer
		o := options(t, repo, &out, io.Discard)
		o.Registry = testRegistry
		res, err := prebuild.Build(t.Context(), o)
		if err != nil {
			t.Fatalf("Build: %v\n%s", err, out.String())
		}
		if got := f.read("build.config"); got != config {
			t.Errorf("the devcontainer command read %s", got)
		}
		if !f.called("docker", "pull mcr.microsoft.com/devcontainers/base:12") || res.Base != "mcr.microsoft.com/devcontainers/base@sha256:"+baseDigest {
			t.Errorf("the base is %q; docker ran\n%s", res.Base, f.read("docker.log"))
		}
	})
}

// TestBuildFailsWhenTheBasePullFails is a base image the engine cannot pull: the build
// fails before the environment step, with the image and docker's last line. A base that
// its registry does not have or denies is the configuration's, commands_failed; a
// registry the engine does not reach, a time-out, TLS or a rate limit is
// platform_failed.
func TestBuildFailsWhenTheBasePullFails(t *testing.T) {
	f := newFakes(t)
	f.set(t, "pull.sh", "echo 'Error response from daemon: manifest unknown' >&2; exit 1\n")
	_, err := prebuild.Build(t.Context(), options(t, repository(t, shopConfig), io.Discard, io.Discard))
	want := "check that the Docker engine reaches the registry of example.com/acme/shop-dev:1: docker pull exited with an error: Error response from daemon: manifest unknown"
	if err == nil || err.Error() != want {
		t.Fatalf("Build: %v\nwant %s", err, want)
	}
	if f.called("devcontainer", "build") {
		t.Error("the environment step ran")
	}
	const base = "example.com/acme/shop-dev"
	for why, cause := range map[string]prebuild.Cause{
		"Error response from daemon: manifest unknown":                                                          prebuild.CauseCommandsFailed,
		"Error response from daemon: manifest for " + base + ":1 not found: manifest unknown: manifest unknown": prebuild.CauseCommandsFailed,
		"Error response from daemon: pull access denied for " + base + ", repository does not exist or may require 'docker login': denied: requested access to the resource is denied":               prebuild.CauseCommandsFailed,
		"Error response from daemon: error from registry: requested access to the resource is denied":                                                                                                prebuild.CauseCommandsFailed,
		"Error response from daemon: unauthorized: authentication required":                                                                                                                          prebuild.CauseCommandsFailed,
		`Error response from daemon: Get "https://example.com/v2/": dial tcp: lookup example.com: no such host`:                                                                                      prebuild.CausePlatformFailed,
		`Error response from daemon: Get "https://example.com/v2/": net/http: request canceled while waiting for connection (Client.Timeout exceeded while awaiting headers)`:                        prebuild.CausePlatformFailed,
		`Error response from daemon: Get "https://example.com/v2/": tls: failed to verify certificate: x509: certificate signed by unknown authority`:                                                prebuild.CausePlatformFailed,
		"Error response from daemon: toomanyrequests: You have reached your pull rate limit. You may increase the limit by authenticating and upgrading: https://www.docker.com/increase-rate-limit": prebuild.CausePlatformFailed,
	} {
		f := newFakes(t)
		f.set(t, "pull.sh", "printf '%s\\n' '"+strings.ReplaceAll(why, "'", `'\''`)+"' >&2; exit 1\n")
		_, err := prebuild.Build(t.Context(), options(t, repository(t, shopConfig), io.Discard, io.Discard))
		if got := prebuild.CauseOf(err); err == nil || got != cause {
			t.Errorf("%s: %v, cause %q, want %q", why, err, got, cause)
		}
	}
}

// TestBuildPullsTheBaseForTheBuildsPlatform is a Dockerfile whose last stage starts
// FROM --platform=$BUILDPLATFORM: the base is pulled for the engine's platform, and a
// --platform whose variable has no value prints the line of no base.
func TestBuildPullsTheBaseForTheBuildsPlatform(t *testing.T) {
	f := newFakes(t)
	repo := repository(t, `{"build": {"dockerfile": "Dockerfile"}}`)
	writeFiles(t, repo, map[string]string{".devcontainer/Dockerfile": "FROM --platform=$BUILDPLATFORM ubuntu:22.04\n"})
	var out bytes.Buffer
	res, err := prebuild.Build(t.Context(), options(t, repo, &out, io.Discard))
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	if res.Base != "ubuntu@sha256:"+baseDigest || !f.called("docker", "pull --platform linux/amd64 ubuntu:22.04") || strings.Contains(out.String(), "no base image") {
		t.Errorf("the base is %q; docker ran\n%s", res.Base, f.read("docker.log"))
	}
	f = newFakes(t)
	repo = repository(t, `{"build": {"dockerfile": "Dockerfile"}}`)
	writeFiles(t, repo, map[string]string{".devcontainer/Dockerfile": "FROM --platform=$P ubuntu:22.04\n"})
	out.Reset()
	if res, err = prebuild.Build(t.Context(), options(t, repo, &out, io.Discard)); err != nil || res.Base != "" || f.called("docker", "pull") {
		t.Fatalf("Build: %v, base %q", err, res.Base)
	}
	if want := "build: no base image to report: the Dockerfile starts FROM scratch, or from an image whose name or platform is known only during the build\n"; !strings.Contains(out.String(), want) {
		t.Errorf("printed\n%s\nwant %q", out.String(), want)
	}
}

// TestBuildPullsTheBaseForItsPlatform is a Dockerfile whose last stage sets --platform:
// the base is pulled for that platform and reported.
func TestBuildPullsTheBaseForItsPlatform(t *testing.T) {
	f := newFakes(t)
	repo := repository(t, `{"build": {"dockerfile": "Dockerfile"}}`)
	writeFiles(t, repo, map[string]string{".devcontainer/Dockerfile": "FROM --platform=linux/amd64 ubuntu:22.04\n"})
	res, err := prebuild.Build(t.Context(), options(t, repo, io.Discard, io.Discard))
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	if res.Base != "ubuntu@sha256:"+baseDigest || !f.called("docker", "pull --platform linux/amd64 ubuntu:22.04") {
		t.Errorf("the base is %q; docker ran\n%s", res.Base, f.read("docker.log"))
	}
}

// TestBuildFindsTheEnvironmentImageMissing is a pull of the environment image that
// fails: ErrImageMissing only when Docker found no manifest, no repository, or no image
// by the reference; a denied pull, an unreachable registry and a timeout are ordinary
// failures, as is a missing base image. The text is the pull's either way.
func TestBuildFindsTheEnvironmentImageMissing(t *testing.T) {
	env := testRegistry + "/acme/environments/0123456789abcdef@" + pinnedDigest
	for why, missing := range map[string]bool{
		"Error response from daemon: manifest for " + env + " not found: manifest unknown: manifest unknown":                                                                                                                      true,
		"Error response from daemon: repository " + testRegistry + "/acme/environments/0123456789abcdef not found: name unknown: ":                                                                                                true,
		`Error response from daemon: failed to resolve reference "` + env + `": ` + env + `: not found`:                                                                                                                           true,
		`Error response from daemon: failed to resolve reference "` + env + `": ` + testRegistry + `/acme/base:1: not found`:                                                                                                      false,
		"Error response from daemon: pull access denied for " + testRegistry + "/acme/environments/0123456789abcdef, repository does not exist or may require 'docker login': denied: requested access to the resource is denied": false,
		`Error response from daemon: Get "https://` + testRegistry + `/v2/": dial tcp: lookup ` + testRegistry + `: no such host`:                                                                                                 false,
		`Error response from daemon: Get "https://` + testRegistry + `/v2/": net/http: request canceled while waiting for connection (Client.Timeout exceeded while awaiting headers)`:                                            false,
	} {
		t.Run(why[28:60], func(t *testing.T) {
			f := newFakes(t)
			f.set(t, "pull.sh", "echo 'Pulling' >&2; printf '%s\\n' '"+strings.ReplaceAll(why, "'", `'\''`)+"' >&2; exit 1\n")
			o := options(t, repository(t, shopConfig), io.Discard, io.Discard)
			o.Registry, o.EnvironmentImage = testRegistry, env
			_, err := prebuild.Build(t.Context(), o)
			// The line is cut to one printable line; what is matched is the whole line.
			want := "check that the Docker engine reaches the registry of " + env + ": docker pull exited with an error: Error response from daemon: "
			if missing {
				want = "check that " + env + " is in its registry: docker pull found no manifest for it: Error response from daemon: "
			}
			if err == nil || !strings.HasPrefix(err.Error(), want) {
				t.Fatalf("Build: %v\nwant %s", err, want)
			}
			if got := errors.Is(err, prebuild.ErrImageMissing); got != missing {
				t.Errorf("errors.Is(err, ErrImageMissing) is %v, want %v", got, missing)
			}
			// The environment image comes from Qory Apiary's documents: whatever the pull's
			// line, the cause is Qory's side.
			if got := prebuild.CauseOf(err); got != prebuild.CausePlatformFailed {
				t.Errorf("the cause is %q", got)
			}
		})
	}
	// The base image of a build, missing, is the configuration's failure, not a missing
	// environment image.
	f := newFakes(t)
	f.set(t, "pull.sh", "echo 'Error response from daemon: manifest for example.com/acme/shop-dev:1 not found: manifest unknown: manifest unknown' >&2; exit 1\n")
	_, err := prebuild.Build(t.Context(), options(t, repository(t, shopConfig), io.Discard, io.Discard))
	if err == nil || errors.Is(err, prebuild.ErrImageMissing) || prebuild.CauseOf(err) != prebuild.CauseCommandsFailed {
		t.Errorf("Build of a missing base: %v, ErrImageMissing %v, cause %q", err, errors.Is(err, prebuild.ErrImageMissing), prebuild.CauseOf(err))
	}
}
