package image_test

import (
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"testing"
)

// debianSnapshot is the default of DEBIAN_SNAPSHOT in a Dockerfile.
var debianSnapshot = regexp.MustCompile(`(?m)^ARG DEBIAN_SNAPSHOT=(\S+)$`)

// TestDebianSnapshotIsOneDate reads the two Dockerfiles that install Debian's packages
// from a snapshot: an image FROM the agent image installs from the agent image's date.
func TestDebianSnapshotIsOneDate(t *testing.T) {
	for _, name := range []string{"HOME", "XDG_CONFIG_HOME", "XDG_STATE_HOME", "XDG_CACHE_HOME", "XDG_DATA_HOME"} {
		t.Setenv(name, t.TempDir())
	}

	const first = "agent"
	var want string
	for _, image := range []string{first, "agent-docker"} {
		path := filepath.Join("..", "..", "images", image, "Dockerfile")
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		found := debianSnapshot.FindAllSubmatch(data, -1)
		if len(found) != 1 {
			t.Fatalf("Set one default of DEBIAN_SNAPSHOT in %s. It has %d.", path, len(found))
		}
		date := string(found[0][1])
		if image == first {
			want = date
			continue
		}
		if date != want {
			t.Errorf("Set DEBIAN_SNAPSHOT in %s to %s, the date in images/%s/Dockerfile. It is %s.", path, want, first, date)
		}
	}
}

// gitVersion is the default of GIT_VERSION in a Dockerfile: a Debian version of git, with
// the epoch, and git's major and minor version.
var gitVersion = regexp.MustCompile(`(?m)^ARG GIT_VERSION=[0-9]+:([0-9]+)\.([0-9]+)\.[0-9]+-\S+$`)

// TestTheAgentImagePinsGit reads the agent image's Dockerfile: it installs Debian's git
// package at the version of GIT_VERSION, and that version is 2.32 or later, the floor of
// qory image check.
func TestTheAgentImagePinsGit(t *testing.T) {
	for _, name := range []string{"HOME", "XDG_CONFIG_HOME", "XDG_STATE_HOME", "XDG_CACHE_HOME", "XDG_DATA_HOME"} {
		t.Setenv(name, t.TempDir())
	}
	path := filepath.Join("..", "..", "images", "agent", "Dockerfile")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	found := gitVersion.FindAllSubmatch(data, -1)
	if len(found) != 1 {
		t.Fatalf("Set one default of GIT_VERSION in %s, such as 1:2.47.3-0+deb13u1. It has %d.", path, len(found))
	}
	major, _ := strconv.Atoi(string(found[0][1]))
	minor, _ := strconv.Atoi(string(found[0][2]))
	if major < 2 || major == 2 && minor < 32 {
		t.Errorf("Set GIT_VERSION in %s to git 2.32 or later. It is %d.%d.", path, major, minor)
	}
	if !regexp.MustCompile(`(?m)^ARG GIT_VERSION$`).Match(data) || !regexp.MustCompile(`(?m)^\s+"git=\$\{GIT_VERSION\}" \\$`).Match(data) {
		t.Errorf("Install git in %s as \"git=${GIT_VERSION}\", with ARG GIT_VERSION in its stage.", path)
	}
	if regexp.MustCompile(`(?m)^\s+git \\$`).Match(data) {
		t.Errorf("Remove the git line with no version from %s.", path)
	}
}
