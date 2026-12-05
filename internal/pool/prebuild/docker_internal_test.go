package prebuild

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestDockerIsFoundOnTheStepsPATH finds docker for the push on the PATH of the step's
// environment, the session's, not on this process's: an entry with no docker, or one
// that is not executable, is passed over. A name that no entry has stays a name.
func TestDockerIsFoundOnTheStepsPATH(t *testing.T) {
	root := t.TempDir()
	empty, notExec, kept := filepath.Join(root, "empty"), filepath.Join(root, "noexec"), filepath.Join(root, "bin")
	for _, d := range []string{empty, notExec, kept} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(notExec, "docker"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(kept, "docker"), nil, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", filepath.Join(root, "elsewhere"))
	env := []string{"HOME=/home/x", "PATH=" + strings.Join([]string{empty, notExec, kept}, string(os.PathListSeparator))}
	if got := lookIn("docker", env); got != filepath.Join(kept, "docker") {
		t.Errorf("docker is %q, want %q", got, filepath.Join(kept, "docker"))
	}
	if got := lookIn("podman", env); got != "podman" {
		t.Errorf("podman is %q, want the name", got)
	}
}

// TestDockerNotStartedForTheDigestOrTheManifest is a pusher whose docker does not exist:
// the read of the pushed image's digest and the read of its manifest each fail with the
// fix first, the image of wall.prebuild_image.
func TestDockerNotStartedForTheDigestOrTheManifest(t *testing.T) {
	p := pusher{docker: filepath.Join(t.TempDir(), "docker"), dir: t.TempDir()}
	const digest = "sha256:0000000000000000000000000000000000000000000000000000000000000000"
	_, _, err := p.digest(t.Context(), "localhost:5001/acme/shop:1", "localhost:5001/acme/shop")
	if want := "check that the image of wall.prebuild_image has docker on its PATH: docker image inspect could not be started: "; err == nil || !strings.HasPrefix(err.Error(), want) {
		t.Errorf("digest: %v, want it to start with %q", err, want)
	}
	_, err = p.readManifest(t.Context(), "localhost:5001/acme/shop", digest)
	if want := "check that the image of wall.prebuild_image has docker on its PATH: docker buildx imagetools inspect could not be started: "; err == nil || !strings.HasPrefix(err.Error(), want) {
		t.Errorf("readManifest: %v, want it to start with %q", err, want)
	}
}
