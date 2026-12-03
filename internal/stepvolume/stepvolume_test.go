package stepvolume

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeHdiutil is an hdiutil that records the verb of each call. create makes the image's
// file after wait, unless createErr is set; compact fails, as on an attached image; attach
// lists mount as the mount point.
type fakeHdiutil struct {
	mu        sync.Mutex
	calls     []string
	args      [][]string
	mount     string
	wait      time.Duration
	createErr error
}

func (f *fakeHdiutil) run(_ context.Context, args ...string) ([]byte, error) {
	f.mu.Lock()
	f.calls = append(f.calls, args[0])
	f.args = append(f.args, args)
	f.mu.Unlock()
	switch args[0] {
	case "create":
		if f.createErr != nil {
			return nil, f.createErr
		}
		time.Sleep(f.wait)
		return nil, os.Mkdir(args[len(args)-1], 0o755)
	case "compact":
		return nil, errors.New("hdiutil: compact failed - Resource temporarily unavailable")
	case "attach":
		return []byte(plistWith(f.mount)), nil
	}
	return nil, errors.New("hdiutil: unknown verb " + args[0])
}

// plistWith is the plist of hdiutil attach for an image whose volume is mounted at mount,
// in the shape that macOS 26 writes.
func plistWith(mount string) string {
	return `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>system-entities</key>
	<array>
		<dict>
			<key>content-hint</key>
			<string>EFI</string>
			<key>dev-entry</key>
			<string>/dev/disk4s1</string>
			<key>potentially-mountable</key>
			<true/>
			<key>volume-kind</key>
			<string>msdos</string>
		</dict>
		<dict>
			<key>dev-entry</key>
			<string>/dev/disk5s1</string>
			<key>mount-point</key>
			<string>` + mount + `</string>
			<key>volume-kind</key>
			<string>apfs</string>
		</dict>
	</array>
</dict>
</plist>
`
}

// withFake sets the runner of hdiutil to a fake whose attach lists mount, and the cache
// folder to a new folder, for the test t.
func withFake(t *testing.T, mount string) (*fakeHdiutil, string) {
	f := &fakeHdiutil{mount: mount}
	cache := filepath.Join(t.TempDir(), "qory")
	saved, savedCache := hdiutil, cacheDir
	hdiutil = f.run
	cacheDir = func() (string, error) { return cache, nil }
	t.Cleanup(func() { hdiutil, cacheDir = saved, savedCache })
	return f, cache
}

// withVolume sets the check of a folder's volume to folds, err, and the disk image's
// folder to [attach] on every system, for the test t.
func withVolume(t *testing.T, folds bool, err error) {
	savedFolds, savedImage := foldsCase, imageDir
	foldsCase = func(string) (bool, error) { return folds, err }
	imageDir = attach
	t.Cleanup(func() { foldsCase, imageDir = savedFolds, savedImage })
}

// TestAttachCreatesTheImageOnce is the first attach, which creates the image and attaches
// it, and the next, which compacts it and attaches it.
func TestAttachCreatesTheImageOnce(t *testing.T) {
	mount := t.TempDir()
	f, cache := withFake(t, mount)
	got, err := attach(t.Context(), cache)
	if err != nil || got != mount {
		t.Fatalf("first attach: %q, %v; want %q", got, err, mount)
	}
	file := filepath.Join(cache, imageName)
	wantCreate := []string{"create", "-type", "SPARSEBUNDLE", "-fs", "Case-sensitive APFS", "-size", "64g",
		"-volname", "qory-steps-" + strconv.Itoa(os.Getuid()), file}
	wantAttach := []string{"attach", "-nobrowse", "-owners", "on", "-plist", file}
	if len(f.args) != 2 || !slices.Equal(f.args[0], wantCreate) || !slices.Equal(f.args[1], wantAttach) {
		t.Errorf("first attach ran %q; want %q and %q", f.args, wantCreate, wantAttach)
	}
	f.calls, f.args = nil, nil
	if got, err := attach(t.Context(), cache); err != nil || got != mount {
		t.Fatalf("second attach: %q, %v; want %q", got, err, mount)
	}
	if !slices.Equal(f.args[0], []string{"compact", file}) || !slices.Equal(f.calls, []string{"compact", "attach"}) {
		t.Errorf("second attach ran %q; want compact %s, then attach", f.args, file)
	}
}

// TestTwoRunsCreateTheImageOnce is four attaches at once: the lock lets one create the
// image, and the others find it and attach it.
func TestTwoRunsCreateTheImageOnce(t *testing.T) {
	f, cache := withFake(t, t.TempDir())
	f.wait = 200 * time.Millisecond
	var wg sync.WaitGroup
	errs := make([]error, 4)
	for i := range errs {
		wg.Go(func() { _, errs[i] = attach(t.Context(), cache) })
	}
	wg.Wait()
	if err := errors.Join(errs...); err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(strings.Join(f.calls, " "), "create"); n != 1 {
		t.Errorf("the attaches ran %q: %d creates, want 1", f.calls, n)
	}
}

// TestClonesDirKeepsAFolderThatComparesCase is a default folder on a volume that compares
// case, and a check of the volume that fails: the clones stay there, with no hdiutil call
// and no probe folder left.
func TestClonesDirKeepsAFolderThatComparesCase(t *testing.T) {
	for _, c := range []struct {
		name string
		err  error
	}{{"compares case", nil}, {"check fails", errors.New("lstat failed")}} {
		f, _ := withFake(t, t.TempDir())
		withVolume(t, false, c.err)
		dir := t.TempDir()
		var cause fakeCause
		got, done := ClonesDir(t.Context(), dir, &cause)
		if got != dir || cause != "" || len(f.calls) != 0 {
			t.Errorf("%s: %q, cause %q, hdiutil %q; want %q, no cause and no call", c.name, got, cause, f.calls, dir)
		}
		if err := done(); err != nil {
			t.Errorf("%s: done: %v", c.name, err)
		}
		if _, err := os.Lstat(dir); err != nil {
			t.Errorf("%s: done removed the default folder: %v", c.name, err)
		}
		if names, _ := os.ReadDir(dir); len(names) != 0 {
			t.Errorf("%s: the folder has %v left", c.name, names)
		}
	}
}

// fakeCause is the line that ClonesDir sets.
type fakeCause string

func (f *fakeCause) SetCaseCause(line string) { *f = fakeCause(line) }

// TestClonesDirUsesTheImage is a default folder on a volume that ignores case: the clones
// go in a new folder in runs/ on the disk image, and done removes it. A runs/ that exists
// with mode 0755 is set to 0700.
func TestClonesDirUsesTheImage(t *testing.T) {
	mount := t.TempDir()
	if err := os.Mkdir(filepath.Join(mount, "runs"), 0o755); err != nil {
		t.Fatal(err)
	}
	withFake(t, mount)
	withVolume(t, true, nil)
	dir := t.TempDir()
	var cause fakeCause
	got, done := ClonesDir(t.Context(), dir, &cause)
	if cause != "" || filepath.Dir(got) != filepath.Join(mount, "runs") {
		t.Fatalf("ClonesDir: %q, cause %q; want a folder in %s", got, cause, filepath.Join(mount, "runs"))
	}
	if fi, err := os.Lstat(filepath.Join(mount, "runs")); err != nil || fi.Mode().Perm() != 0o700 {
		t.Errorf("runs/: %v, %v; want mode 0700", fi, err)
	}
	if fi, err := os.Lstat(got); err != nil || !fi.IsDir() {
		t.Errorf("the clones' folder: %v", err)
	}
	if again, _ := ClonesDir(t.Context(), dir, &cause); again == got {
		t.Errorf("a second run got the same folder %s", got)
	}
	if err := os.WriteFile(filepath.Join(got, "left"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := done(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(got); !os.IsNotExist(err) {
		t.Errorf("done left the clones' folder: %v", err)
	}
}

// TestClonesDirWhenTheImageFails is a create that fails: the clones stay in the default
// folder, and the stops get the line with hdiutil's line.
func TestClonesDirWhenTheImageFails(t *testing.T) {
	f, cache := withFake(t, t.TempDir())
	f.createErr = errors.New("hdiutil: create failed - Operation not permitted")
	withVolume(t, true, nil)
	dir := t.TempDir()
	var cause fakeCause
	got, _ := ClonesDir(t.Context(), dir, &cause)
	const want = "qory could not make a case-sensitive disk image for the step copies: " +
		"hdiutil: create failed - Operation not permitted."
	if got != dir || cause != want {
		t.Errorf("ClonesDir: %q, cause %q; want %q, %q", got, cause, dir, want)
	}
	if _, err := os.Lstat(filepath.Join(cache, imageName)); !os.IsNotExist(err) {
		t.Errorf("the image's file: %v; want none", err)
	}
}

// TestClonesDirOffMac is a volume that ignores case on a system other than macOS: the
// clones stay in the default folder and the steps stop as before.
func TestClonesDirOffMac(t *testing.T) {
	if runtime.GOOS == "darwin" {
		t.Skip("macOS has the disk image")
	}
	f, _ := withFake(t, t.TempDir())
	saved := foldsCase
	foldsCase = func(string) (bool, error) { return true, nil }
	t.Cleanup(func() { foldsCase = saved })
	dir := t.TempDir()
	var cause fakeCause
	if got, _ := ClonesDir(t.Context(), dir, &cause); got != dir || cause != "" || len(f.calls) != 0 {
		t.Errorf("ClonesDir: %q, cause %q, hdiutil %q; want %q, no cause and no call", got, cause, f.calls, dir)
	}
}

// TestMountPoint reads the mount point of hdiutil's plist, and fails on a plist with none
// and on text that is no XML.
func TestMountPoint(t *testing.T) {
	if got, err := mountPoint([]byte(plistWith("/Volumes/qory-steps-501 1"))); err != nil ||
		got != "/Volumes/qory-steps-501 1" {
		t.Errorf("mountPoint: %q, %v", got, err)
	}
	for _, text := range []string{
		strings.Replace(plistWith("/Volumes/x"), "mount-point", "dev-entry", 1),
		plistWith("relative/x"),
		"<plist><dict><key>mount-point</key>",
	} {
		if got, err := mountPoint([]byte(text)); err == nil {
			t.Errorf("mountPoint of %q: %q, no error", text, got)
		}
	}
}
