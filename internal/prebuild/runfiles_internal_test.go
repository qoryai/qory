//go:build unix

package prebuild

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestRunFilesAreCopiesInTheWorkingFolder writes the helper's copy and the proxy's
// folder into a new folder of the working folder, with the modes the seed step's
// container reads them by and the contents it needs.
func TestRunFilesAreCopiesInTheWorkingFolder(t *testing.T) {
	repo := t.TempDir()
	helper := filepath.Join(t.TempDir(), "qory-linux")
	if err := os.WriteFile(helper, []byte("helper"), 0o700); err != nil {
		t.Fatal(err)
	}
	b := &build{o: Options{Helper: helper}, repo: repo, proxyEnv: []byte("HTTPS_PROXY=http://172.30.0.1:3128\n"), proxyCA: []byte("-----BEGIN CERTIFICATE-----\n")}
	if err := b.writeRunFiles(); err != nil {
		t.Fatal(err)
	}
	if filepath.Dir(b.runFiles) != repo || !strings.HasPrefix(filepath.Base(b.runFiles), runFilesPrefix) {
		t.Fatalf("the folder is %s", b.runFiles)
	}
	proxy := filepath.Join(b.runFiles, runProxy)
	for _, c := range []struct {
		path, data string
		mode       os.FileMode
	}{
		{b.runFiles, "", os.ModeDir | 0o755},
		{filepath.Join(b.runFiles, runHelper), "helper", 0o755},
		{proxy, "", os.ModeDir | 0o755},
		{filepath.Join(proxy, ProxyFile), "HTTPS_PROXY=http://172.30.0.1:3128\n", 0o644},
		{filepath.Join(proxy, proxyBundle), "-----BEGIN CERTIFICATE-----\n", 0o644},
	} {
		fi, err := os.Lstat(c.path)
		if err != nil || fi.Mode() != c.mode {
			t.Errorf("%s: %v, %v, want mode %v", c.path, fi, err, c.mode)
			continue
		}
		if data, _ := os.ReadFile(c.path); !fi.IsDir() && string(data) != c.data {
			t.Errorf("%s holds %q, want %q", c.path, data, c.data)
		}
	}
}
