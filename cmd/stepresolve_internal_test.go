package cmd

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/qoryai/forager/session"
	"github.com/qoryai/forager/wall"

	"github.com/qoryai/qory/internal/stepmanifest"
)

// resolveCase is a resolve step of the first pass: a step case whose manifest has start with
// a resolver, the app copy, the harness home, and the pass's folder of the step results.
type resolveCase struct {
	*stepCase
	copyDir, harnessHome, out string
}

// newResolveCase is a resolve case whose resolver writes files, by name, to its folder,
// and ends with res.
func newResolveCase(t *testing.T, files map[string]string, res *session.StepResult) *resolveCase {
	t.Helper()
	m := oneStep()
	m.Start = &stepmanifest.Start{Command: "sh start.sh", Port: 8080, Minutes: 4, Resolve: "sh resolve.sh"}
	c := &resolveCase{stepCase: newStepCase(t, m), copyDir: t.TempDir(), harnessHome: t.TempDir(), out: t.TempDir()}
	c.run.do = func(_ context.Context, spec session.StepSpec) (*session.StepResult, error) {
		folder := resolveFolder(t, spec)
		for name, text := range files {
			if err := os.WriteFile(filepath.Join(folder, name), []byte(text), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		return res, nil
	}
	return c
}

// resolve runs the resolve step of c.
func (c *resolveCase) resolve(ctx context.Context) (appImages, error) {
	return c.s.resolveAppImages(ctx, passFirst, c.copyDir, c.harnessHome, c.s.clonesDir, c.out)
}

// resolveFolder is the folder of this machine that spec binds at [resolveOutput].
func resolveFolder(t *testing.T, spec session.StepSpec) string {
	t.Helper()
	for _, m := range spec.Mounts {
		if m.Target == resolveOutput {
			return m.Path
		}
	}
	t.Fatalf("the step binds nothing at %s: %+v", resolveOutput, spec.Mounts)
	return ""
}

func TestResolveRunsNoStepWithoutAResolver(t *testing.T) {
	for _, start := range []*stepmanifest.Start{nil, {Command: "sh start.sh", Port: 8080, Minutes: 4}} {
		c := newResolveCase(t, nil, exited(0, ""))
		c.s.manifest.Start = start
		got, err := c.resolve(context.Background())
		if err != nil || len(c.run.specs) != 0 || !reflect.DeepEqual(got, appImages{pull: []string{}, skipped: []skippedName{}}) {
			t.Errorf("start %+v: %+v, %v, %d steps; want no image, no cause and no step", start, got, err, len(c.run.specs))
		}
	}
}

// TestResolveRunsTheResolverOnTheAppCopy runs the resolver in the run's image with the app
// copy as its working folder, the harness home read-only, a new empty folder writable, and
// a step home, for start.minutes, then removes both folders. It returns the images in the
// order of images.json and the skipped names, and writes the output to resolve.log.
func TestResolveRunsTheResolverOnTheAppCopy(t *testing.T) {
	images := `["postgres:16", "registry.example/org/web@sha256:` + strings.Repeat("a", 64) + `"]`
	skipped := `[{"kind": "variable", "name": "WEB_IMAGE", "file": "compose.yaml", "line": 4},
	             {"kind": "include", "name": "https://example.com/c.yaml", "file": "sub/compose.yaml", "line": null}]`
	c := newResolveCase(t, map[string]string{"images.json": images, "skipped.json": skipped},
		exited(0, "skipped WEB_IMAGE at compose.yaml line 4\n"))
	inner := c.run.do
	var mode fs.FileMode
	var entries int
	c.run.do = func(ctx context.Context, spec session.StepSpec) (*session.StepResult, error) {
		folder := resolveFolder(t, spec)
		if fi, err := os.Stat(folder); err == nil {
			mode = fi.Mode().Perm()
		}
		list, _ := os.ReadDir(folder)
		entries = len(list)
		return inner(ctx, spec)
	}
	got, err := c.resolve(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	four := 4
	want := appImages{pull: []string{"postgres:16", "registry.example/org/web@sha256:" + strings.Repeat("a", 64)},
		skipped: []skippedName{{Kind: "variable", Name: "WEB_IMAGE", File: "compose.yaml", Line: &four},
			{Kind: "include", Name: "https://example.com/c.yaml", File: "sub/compose.yaml"}}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v\nwant %+v", got, want)
	}
	if len(c.run.specs) != 1 {
		t.Fatalf("%d steps ran; want 1", len(c.run.specs))
	}
	spec := c.run.specs[0]
	folder := filepath.Join(c.s.clonesDir, "first.resolve")
	wantMounts := []wall.Mount{
		{Path: folder + stepHomeSuffix, Target: stepHome},
		{Path: c.harnessHome, Target: resolveHarnessHome, ReadOnly: true},
		{Path: folder, Target: resolveOutput},
	}
	wantCommand := []string{"/bin/sh", "-c", resolveInFolder, "sh", stepHome, resolveOutput, "sh resolve.sh"}
	if spec.Image != "" || spec.Dir != c.copyDir || spec.Timeout != 4*time.Minute || !slices.Equal(spec.Command, wantCommand) ||
		!slices.Equal(spec.Mounts, wantMounts) {
		t.Errorf("spec %+v\nwant the run's image, Dir %s, 4 minutes, command %q and mounts %+v",
			spec, c.copyDir, wantCommand, wantMounts)
	}
	if mode != 0o700 || entries != 0 {
		t.Errorf("the resolver's folder had mode %v and %d entries; want an empty folder of mode 0700", mode, entries)
	}
	for _, p := range []string{folder, folder + stepHomeSuffix} {
		if _, err := os.Lstat(p); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("%s is left: %v", p, err)
		}
	}
	if log, err := os.ReadFile(filepath.Join(c.out, "resolve.log")); err != nil || string(log) != "skipped WEB_IMAGE at compose.yaml line 4\n" {
		t.Errorf("resolve.log is %q, %v", log, err)
	}
}

// TestResolveShellSetsTheOutputFolder runs the shell text of the resolve step on this
// machine: the resolver's command gets HOME and QORY_RESOLVE_OUTPUT.
func TestResolveShellSetsTheOutputFolder(t *testing.T) {
	out, err := exec.Command("/bin/sh", "-c", resolveInFolder, "sh", "/home/example", "/run/example",
		`printf '%s %s' "$HOME" "$`+envResolveOutput+`"`).Output()
	if err != nil || string(out) != "/home/example /run/example" {
		t.Errorf("the resolver printed %q, %v; want its HOME and output folder", out, err)
	}
}

// TestResolveStopLines gives each failure of the resolver its cause, and no image.
func TestResolveStopLines(t *testing.T) {
	valid := map[string]string{"images.json": `["postgres:16"]`, "skipped.json": `[]`}
	with := func(name, text string) map[string]string {
		files := map[string]string{}
		for k, v := range valid {
			files[k] = v
		}
		if text == "" {
			delete(files, name)
		} else {
			files[name] = text
		}
		return files
	}
	entry := func(members string) map[string]string { return with("skipped.json", "["+members+"]") }
	names := func(n int) string { return `["` + strings.Repeat(`postgres:16", "`, n-1) + `postgres:16"]` }
	long := strings.Repeat("a", 256)
	timedOut := exited(143, "")
	timedOut.TimedOut, timedOut.Signal = true, 15
	for _, c := range []struct {
		name     string
		files    map[string]string
		res      *session.StepResult
		cause    string
		timedOut bool
	}{
		{"no images.json", with("images.json", ""), exited(0, ""), textResolveImages, false},
		{"images.json is no array", with("images.json", `{"image": "postgres:16"}`), exited(0, ""), textResolveImages, false},
		{"images.json is null", with("images.json", `null`), exited(0, ""), textResolveImages, false},
		{"an image that is no string", with("images.json", `[16]`), exited(0, ""), textResolveImages, false},
		{"an empty image name", with("images.json", `["postgres:16", ""]`), exited(0, ""), textResolveImages, false},
		{"a null image name", with("images.json", `[null]`), exited(0, ""), textResolveImages, false},
		{"21 images", with("images.json", names(21)), exited(0, ""),
			"Start the app with at most 20 images: the project names 21.", false},
		{"an image name that the wall does not take", with("images.json", `["-x"]`), exited(0, ""),
			"Fix the image name -x: it is not a valid image name.", false},
		{"an image name of 256 bytes", with("images.json", `["`+long+`"]`), exited(0, ""),
			"Fix the image name " + strings.Repeat("a", 30) + "…: it is not a valid image name.", false},
		{"no skipped.json", with("skipped.json", ""), exited(0, ""), textResolveSkipped, false},
		{"skipped.json is null", with("skipped.json", "null"), exited(0, ""), textResolveSkipped, false},
		{"21 skipped names", entry(strings.TrimSuffix(strings.Repeat(`{"kind": "arg", "name": "A", "file": "Dockerfile", "line": 1}, `, 21), ", ")),
			exited(0, ""), textResolveSkipped, false},
		{"an unknown kind", entry(`{"kind": "env", "name": "A", "file": "Dockerfile", "line": 1}`), exited(0, ""), textResolveSkipped, false},
		{"a missing member", entry(`{"kind": "arg", "name": "A", "file": "Dockerfile"}`), exited(0, ""), textResolveSkipped, false},
		{"a further member", entry(`{"kind": "arg", "name": "A", "file": "Dockerfile", "line": 1, "x": 1}`), exited(0, ""), textResolveSkipped, false},
		{"an empty name", entry(`{"kind": "arg", "name": "", "file": "Dockerfile", "line": 1}`), exited(0, ""), textResolveSkipped, false},
		{"a null name", entry(`{"kind": "arg", "name": null, "file": "Dockerfile", "line": 1}`), exited(0, ""), textResolveSkipped, false},
		{"a null kind", entry(`{"kind": null, "name": "A", "file": "Dockerfile", "line": 1}`), exited(0, ""), textResolveSkipped, false},
		{"a null file", entry(`{"kind": "arg", "name": "A", "file": null, "line": 1}`), exited(0, ""), textResolveSkipped, false},
		{"a null entry", entry(`null`), exited(0, ""), textResolveSkipped, false},
		{"line 0", entry(`{"kind": "arg", "name": "A", "file": "Dockerfile", "line": 0}`), exited(0, ""), textResolveSkipped, false},
		{"a file outside the copy", entry(`{"kind": "arg", "name": "A", "file": "../Dockerfile", "line": 1}`), exited(0, ""), textResolveSkipped, false},
		{"an absolute file", entry(`{"kind": "arg", "name": "A", "file": "/Dockerfile", "line": 1}`), exited(0, ""), textResolveSkipped, false},
		{"a name of two lines", entry(`{"kind": "arg", "name": "A\nB", "file": "Dockerfile", "line": 1}`), exited(0, ""), textResolveSkipped, false},
		{"a name of 256 bytes", entry(`{"kind": "arg", "name": "` + long + `", "file": "Dockerfile", "line": 1}`), exited(0, ""), textResolveSkipped, false},
		{"an exit with output", valid, exited(3, "\nAdd the docker compose plugin to the run's image.\nmore\n"), "Add the docker compose plugin to the run's image.", false},
		{"an exit with a hidden character and a long line", valid, exited(1, "Fix\u202e "+strings.Repeat("b", 200)),
			"Fix<U+202E> " + strings.Repeat("b", 87) + "…", false},
		{"an exit with a hidden character at the cut", valid, exited(1, strings.Repeat("b", 95)+"\u202e"+strings.Repeat("c", 10)),
			strings.Repeat("b", 95) + "…", false},
		{"an exit with a short line and a hidden character", valid, exited(1, "Fix it\u202e"), "Fix it<U+202E>", false},
		{"an exit with no output", valid, exited(3, ""), "Fix the image resolver: it exited with 3.", false},
		{"past start.minutes", valid, timedOut, "Fix the image resolver: it exited with 143.", true},
	} {
		t.Run(c.name, func(t *testing.T) {
			rc := newResolveCase(t, c.files, c.res)
			got, err := rc.resolve(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			if got.cause != c.cause || got.timedOut != c.timedOut || len(got.pull) != 0 || len(got.skipped) != 0 {
				t.Errorf("got %+v; want the cause %q, timed out %v and no image", got, c.cause, c.timedOut)
			}
			if n := len([]rune(got.cause)); n > maxResolveCause {
				t.Errorf("the cause has %d characters", n)
			}
		})
	}
}

// TestResolveReadsNoLinkedFile refuses an images.json that is a link, also to a valid file.
func TestResolveReadsNoLinkedFile(t *testing.T) {
	c := newResolveCase(t, nil, exited(0, ""))
	target := filepath.Join(t.TempDir(), "images.json")
	if err := os.WriteFile(target, []byte(`["postgres:16"]`), 0o600); err != nil {
		t.Fatal(err)
	}
	inner := c.run.do
	c.run.do = func(ctx context.Context, spec session.StepSpec) (*session.StepResult, error) {
		folder := resolveFolder(t, spec)
		if err := os.Symlink(target, filepath.Join(folder, "images.json")); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(folder, "skipped.json"), []byte(`[]`), 0o600); err != nil {
			t.Fatal(err)
		}
		return inner(ctx, spec)
	}
	if got, err := c.resolve(context.Background()); err != nil || got.cause != textResolveImages {
		t.Errorf("got %+v, %v; want %q", got, err, textResolveImages)
	}
}

// TestResolveTakesAnEmptyList returns no image and no skipped name for [] in both files.
func TestResolveTakesAnEmptyList(t *testing.T) {
	c := newResolveCase(t, map[string]string{"images.json": "[]", "skipped.json": "[]"}, exited(0, ""))
	got, err := c.resolve(context.Background())
	if err != nil || !reflect.DeepEqual(got, appImages{pull: []string{}, skipped: []skippedName{}}) {
		t.Errorf("got %+v, %v; want no image and no cause", got, err)
	}
}

// TestResolveStopsAtTheRunsTimeLimit gives the resolver the time stop once the run's time
// limit has passed, and returns a cancel as the error.
func TestResolveStopsAtTheRunsTimeLimit(t *testing.T) {
	c := newResolveCase(t, nil, nil)
	ctx := newLimitCtx()
	c.run.do = func(context.Context, session.StepSpec) (*session.StepResult, error) {
		ctx.end()
		return nil, context.DeadlineExceeded
	}
	if got, err := c.resolve(ctx); err != nil || got.cause != textStepTimeBefore {
		t.Errorf("got %+v, %v; want %q", got, err, textStepTimeBefore)
	}
	c = newResolveCase(t, nil, nil)
	cctx, cancel := context.WithCancel(context.Background())
	c.run.do = func(context.Context, session.StepSpec) (*session.StepResult, error) {
		cancel()
		return exited(-1, ""), context.Canceled
	}
	if _, err := c.resolve(cctx); !errors.Is(err, context.Canceled) {
		t.Errorf("a cancel gives %v; want the cancel", err)
	}
}
