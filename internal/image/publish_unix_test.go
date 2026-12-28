//go:build unix

package image_test

import (
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// script runs a script of scripts/ in a folder, with programs of these bodies in front of
// the PATH, and returns what it writes to standard output and to standard error.
func script(t *testing.T, dir string, programs map[string]string, env []string, name string, args ...string) (stdout, stderr string, err error) {
	t.Helper()
	path, err := filepath.Abs(filepath.Join("..", "..", "scripts", name))
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	for program, body := range programs {
		if err := os.WriteFile(filepath.Join(bin, program), []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	cmd := exec.Command(path, args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), append(env, "PATH="+bin+":"+os.Getenv("PATH"))...)
	var out, errs strings.Builder
	cmd.Stdout, cmd.Stderr = &out, &errs
	err = cmd.Run()
	return strings.TrimSuffix(out.String(), "\n"), errs.String(), err
}

// The snapshot is the one of the week's Monday, by this system's date command, at a clock
// that the test sets.
func TestDebianSnapshotIsTheWeeksMonday(t *testing.T) {
	system, err := exec.LookPath("date")
	if err != nil {
		t.Fatal(err)
	}
	clock := `if [ "$*" = "-u +%s" ]; then echo "$FAKE_NOW"; else exec ` + system + ` "$@"; fi`
	for now, want := range map[string]string{
		"2026-12-27T23:59:59Z": "20261221T000000Z",
		"2026-12-28T00:00:00Z": "20261228T000000Z",
		"2026-12-30T12:00:00Z": "20261228T000000Z",
		"2027-01-03T23:59:59Z": "20261228T000000Z",
		"2027-01-04T00:00:00Z": "20270104T000000Z",
		"2028-03-01T08:00:00Z": "20280228T000000Z",
	} {
		at, err := time.Parse(time.RFC3339, now)
		if err != nil {
			t.Fatal(err)
		}
		out, stderr, err := script(t, ".", map[string]string{"date": clock}, []string{"FAKE_NOW=" + strconv.FormatInt(at.Unix(), 10)}, "debian-snapshot.sh")
		if err != nil || out != want {
			t.Errorf("at %s the script prints %q, not %q, with the error %v\n%s", now, out, want, err, stderr)
		}
	}
}

func TestImageInputsChangeWithWhatGoesIntoTheImages(t *testing.T) {
	repo := t.TempDir()
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@example.com", "-c", "commit.gpgsign=false"}, args...)...)
		cmd.Dir = repo
		cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %s: %v\n%s", args[0], err, out)
		}
	}
	commit := func(name, content string) {
		t.Helper()
		path := filepath.Join(repo, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		git("add", "-A")
		git("commit", "-q", "-m", name)
	}
	tag := func(day, node string) string {
		t.Helper()
		out, stderr, err := script(t, repo, nil,
			[]string{"DEBIAN_SNAPSHOT=" + day + "T000000Z", "FETCH_IMAGE=debian", "NODE_IMAGE=" + node}, "image-inputs.sh", "HEAD")
		if err != nil {
			t.Fatalf("%v\n%s", err, stderr)
		}
		return out
	}

	git("init", "-q")
	for _, name := range []string{"images/agent/Dockerfile", "images/agent-docker/Dockerfile", "images/prebuild/Dockerfile",
		"internal/devcontainer/find.go", "internal/prebuild/tools.go", "internal/pool/prebuild/step.go"} {
		commit(name, "1")
	}
	first := tag("20261228", "node")
	if !strings.HasPrefix(first, "inputs-") || !strings.HasSuffix(first, "-20261228") {
		t.Errorf("the tag is %q, not inputs-<id>-20261228", first)
	}
	if got, want := tag("20270104", "node"), strings.TrimSuffix(first, "20261228")+"20270104"; got != want {
		t.Errorf("in the next week the tag is %q, not %q", got, want)
	}
	if tag("20261228", "node2") == first {
		t.Error("another NODE_IMAGE has the same tag")
	}
	for _, name := range []string{"cmd/run.go", "internal/pool/prebuild/other.go", "internal/prebuild/tools_test.go", "internal/prebuild/testdata/log"} {
		commit(name, "2")
		if got := tag("20261228", "node"); got != first {
			t.Errorf("a change of %s gives the tag %q, not %q", name, got, first)
		}
	}
	seen := first
	for _, name := range []string{"images/agent/parsers/new.js", "internal/prebuild/tools.go", "internal/pool/prebuild/step.go"} {
		commit(name, "3")
		got := tag("20261228", "node")
		if got == seen {
			t.Errorf("a change of %s gives the same tag", name)
		}
		seen = got
	}

	git("mv", "internal/devcontainer", "internal/container")
	git("commit", "-q", "-m", "move")
	out, stderr, err := script(t, repo, nil, []string{"DEBIAN_SNAPSHOT=20261228T000000Z", "FETCH_IMAGE=debian", "NODE_IMAGE=node"}, "image-inputs.sh", "HEAD")
	if err == nil || out != "" || !strings.Contains(stderr, "HEAD has no internal/devcontainer") {
		t.Errorf("without a listed path the script prints %q and %q, with the error %v", out, stderr, err)
	}
}

// A package of the list that moves fails here, before it fails a publish.
func TestImageInputsFindsEachPathInThisRepository(t *testing.T) {
	if _, stderr, err := script(t, filepath.Join("..", ".."), nil, []string{"DEBIAN_SNAPSHOT=20261228T000000Z", "FETCH_IMAGE=debian", "NODE_IMAGE=node"}, "image-inputs.sh", "HEAD"); err != nil {
		t.Errorf("%v\n%s", err, stderr)
	}
}

func TestFindImages(t *testing.T) {
	if _, err := exec.LookPath("jq"); err != nil {
		t.Skip("Install jq to test scripts/find-images.sh.")
	}
	// The registry has an image's tag when FAKE_HAS has its name, and is down for the
	// name in FAKE_DOWN.
	docker := `for ref; do :; done
name=${ref#example/}; name=${name%%[:@]*}
case "$FAKE_DOWN" in *" $name "*) echo "ERROR: failed to do request: Head \"https://example/v2/$name\": dial tcp: i/o timeout" >&2; exit 1 ;; esac
case "$FAKE_HAS" in *" $name "*) ;; *) echo "ERROR: $ref: not found" >&2; exit 1 ;; esac
case "$*" in
"buildx imagetools inspect example/$name:inputs-1") printf 'Name:      %s\nMediaType: index\nDigest:    sha256:%s\n' "$ref" "$name" ;;
"buildx imagetools inspect --raw example/$name@sha256:$name") echo '{"manifests":[{"digest":"sha256:'$name'-1","platform":{"architecture":"amd64"}},{"digest":"sha256:'$name'-2","platform":{"architecture":"arm64"}}]}' ;;
"buildx imagetools inspect --format {{json .Image}} example/$name@sha256:$name") echo '{"linux/amd64":{"config":{"Labels":{"org.opencontainers.image.revision":"abc"}}}}' ;;
*) echo "no such call: $*" >&2; exit 1 ;;
esac`
	all := `{"agent":{"index":"sha256:a","amd64":"sha256:a-1","arm64":"sha256:a-2"},"prebuild":{"index":"sha256:p","amd64":"sha256:p-1","arm64":"sha256:p-2"},"revision":"abc"}`
	tests := map[string]struct {
		has, down string
		want      string
		fails     bool
	}{
		"both have the tag":          {has: " a p ", want: all},
		"none has it":                {want: "{}"},
		"only the first has it":      {has: " a ", want: "{}"},
		"the registry is down":       {has: " a p ", down: " a ", fails: true},
		"it is down for the last":    {has: " a p ", down: " p ", fails: true},
		"it is down, and has no tag": {down: " a ", fails: true},
	}
	for _, name := range slices.Sorted(maps.Keys(tests)) {
		test := tests[name]
		t.Run(name, func(t *testing.T) {
			out, stderr, err := script(t, ".", map[string]string{"docker": docker}, []string{"FAKE_HAS=" + test.has, "FAKE_DOWN=" + test.down},
				"find-images.sh", "inputs-1", "agent=example/a", "prebuild=example/p")
			if out != test.want || (err != nil) != test.fails {
				t.Errorf("the script prints %q, not %q, with the error %v and\n%s", out, test.want, err, stderr)
			}
			if test.fails && !strings.Contains(stderr, "run this job again") {
				t.Errorf("the error is %q", stderr)
			}
		})
	}
}
