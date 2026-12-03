package stepvolume

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/qoryai/qory/internal/stepclone"
)

// TestAttachMakesACaseSensitiveImage creates a real disk image in a temporary home,
// attaches it twice, and checks that a folder on it compares case. The test detaches the
// image at its end; the image's file goes with the temporary folder.
func TestAttachMakesACaseSensitiveImage(t *testing.T) {
	home := t.TempDir()
	for _, name := range []string{"HOME", "XDG_CONFIG_HOME", "XDG_CACHE_HOME", "XDG_DATA_HOME", "XDG_STATE_HOME"} {
		t.Setenv(name, home)
	}
	cache := filepath.Join(home, "Library", "Caches", "qory")
	mount, err := attach(t.Context(), cache)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if out, err := exec.Command("/usr/bin/hdiutil", "detach", mount).CombinedOutput(); err != nil {
			t.Errorf("detach %s: %v\n%s", mount, err, out)
		}
	})
	if again, err := attach(t.Context(), cache); err != nil || again != mount {
		t.Errorf("second attach: %q, %v; want %q", again, err, mount)
	}
	probe, err := os.MkdirTemp(mount, "probe-")
	if err != nil {
		t.Fatal(err)
	}
	if folds, err := stepclone.FoldsCase(probe); folds || err != nil {
		t.Errorf("FoldsCase on the image: %v, %v; want false, nil", folds, err)
	}
	if err := os.Remove(probe); err != nil {
		t.Error(err)
	}
}

// TestRunHdiutilErrorIsItsLastLine is an attach of a file that does not exist: the error
// is the line that hdiutil wrote on stderr.
func TestRunHdiutilErrorIsItsLastLine(t *testing.T) {
	_, err := runHdiutil(t.Context(), "attach", "-plist", filepath.Join(t.TempDir(), "none.sparsebundle"))
	if err == nil || err.Error() != "hdiutil: attach failed - No such file or directory" {
		t.Errorf("runHdiutil: %v", err)
	}
}
