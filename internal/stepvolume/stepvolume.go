// Package stepvolume chooses the folder for the step clones of a run. Where the run's
// folder is on a volume that ignores case, as on a Mac's default volume, the clones go on
// a case-sensitive disk image in qory's cache folder instead.
package stepvolume

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/qoryai/qory/internal/foragerdir"
	"github.com/qoryai/qory/internal/integration"
	"github.com/qoryai/qory/internal/runcopy"
	"github.com/qoryai/qory/internal/stepclone"
)

// textNoImage is the line of a disk image that could not be made, with its cause.
const textNoImage = "qory could not make a case-sensitive disk image for the step copies: %s."

// imageName is the disk image in qory's cache folder: one for each user, which every run
// reuses.
const imageName = "step-volume.sparsebundle"

// Tests replace these: the check of a folder's volume, the disk image's folder, qory's
// cache folder, and the runner of hdiutil.
var (
	foldsCase = stepclone.FoldsCase
	imageDir  = volumeDir
	cacheDir  = func() (string, error) {
		base, err := os.UserCacheDir()
		return filepath.Join(base, "qory"), err
	}
	hdiutil = runHdiutil
)

// causeSetter is what [ClonesDir] needs of a [*stepclone.Clones]; tests pass a fake.
type causeSetter interface{ SetCaseCause(line string) }

var _ causeSetter = (*stepclone.Clones)(nil)

// ClonesDir is the folder for the clones that c, a [*stepclone.Clones], makes, for a run whose default folder is
// dir, which exists, and done, which the caller runs after the steps. The folder is dir
// where dir's volume compares case, where the check fails, and on a system other than
// macOS; done then does nothing. Elsewhere the folder is a new folder on the disk image,
// and done removes it. When the disk image cannot be made, the folder is dir, and the
// image's error is the last line of each stop of c on a volume that ignores case.
func ClonesDir(ctx context.Context, dir string, c causeSetter) (folder string, done func() error) {
	none := func() error { return nil }
	probe, err := os.MkdirTemp(dir, ".case-")
	if err != nil {
		return dir, none
	}
	folds, err := foldsCase(probe)
	os.Remove(probe)
	if err != nil || !folds {
		return dir, none
	}
	clones, err := imageClones(ctx)
	if err != nil {
		msg := strings.TrimSuffix(strings.TrimSpace(err.Error()), ".")
		c.SetCaseCause(fmt.Sprintf(textNoImage, integration.Printable(msg)))
		return dir, none
	}
	if clones == "" {
		return dir, none
	}
	return clones, func() error { return runcopy.RemoveFolder(clones) }
}

// imageClones is a new folder in runs/ on the disk image, "" on a system with no disk
// image.
func imageClones(ctx context.Context) (string, error) {
	cache, err := cacheDir()
	if err != nil {
		return "", err
	}
	mount, err := imageDir(ctx, cache)
	if mount == "" || err != nil {
		return "", err
	}
	runs := filepath.Join(mount, "runs")
	if err := os.MkdirAll(runs, 0o700); err != nil {
		return "", err
	}
	if err := os.Chmod(runs, 0o700); err != nil {
		return "", err
	}
	return os.MkdirTemp(runs, "run-")
}

// attach attaches the disk image in cache and returns the folder where it is mounted. It
// creates the image first when the file does not exist. Two runs at once take turns on a
// lock beside the file, so they do not create or attach it twice. The image stays
// attached for the next run; macOS detaches it at a restart.
func attach(ctx context.Context, cache string) (string, error) {
	if err := os.MkdirAll(cache, 0o755); err != nil {
		return "", err
	}
	file := filepath.Join(cache, imageName)
	// shortcut: a cancel of ctx does not end the wait for the lock; the holder's hdiutil
	// call ends it, in seconds. Replace with a wait that ends on ctx if a call can hang.
	lock, err := foragerdir.LockFileWait(file + ".lock")
	if err != nil {
		return "", err
	}
	defer lock.Release()
	_, err = os.Lstat(file)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		// A sparse bundle starts small and grows with what is written, up to 64g.
		// shortcut: a create that stops part way leaves a file that every later attach fails
		// on, with the cause in each stop, until the person deletes it; the docs say so.
		if _, err := hdiutil(ctx, "create", "-type", "SPARSEBUNDLE", "-fs", "Case-sensitive APFS",
			"-size", "64g", "-volname", "qory-steps-"+strconv.Itoa(os.Getuid()), file); err != nil {
			return "", err
		}
	case err != nil:
		return "", err
	default:
		// The compact fails while the image is attached, and then the attach below finds the
		// image's folder. Measured on macOS 26.7.1, it gives back almost none of the space of
		// removed clones: the image keeps every block written, up to 64g, until it is deleted.
		_, _ = hdiutil(ctx, "compact", file)
	}
	out, err := hdiutil(ctx, "attach", "-nobrowse", "-owners", "on", "-plist", file)
	if err != nil {
		return "", err
	}
	return mountPoint(out)
}

// mountPoint is the first mount-point of the plist that hdiutil attach -plist wrote. A
// name that another volume has gets a number added, so the mount point is read, never
// made from the volume's name.
func mountPoint(plist []byte) (string, error) {
	d := xml.NewDecoder(bytes.NewReader(plist))
	var key, text string
	for {
		tok, err := d.Token()
		if errors.Is(err, io.EOF) {
			return "", errors.New("hdiutil attach listed no mount point")
		}
		if err != nil {
			return "", fmt.Errorf("hdiutil attach wrote no plist: %w", err)
		}
		switch tok := tok.(type) {
		case xml.StartElement:
			text = ""
		case xml.CharData:
			text += string(tok)
		case xml.EndElement:
			switch {
			case tok.Name.Local == "key":
				key = text
			case tok.Name.Local == "string" && key == "mount-point" && filepath.IsAbs(text):
				return filepath.Clean(text), nil
			default:
				key = ""
			}
		}
	}
}

// runHdiutil runs /usr/bin/hdiutil with args and returns what it wrote on stdout. Its
// error is the last line that hdiutil wrote on stderr. A cancel of ctx sends hdiutil
// SIGTERM, so that it ends a create or a compact before it exits.
func runHdiutil(ctx context.Context, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "/usr/bin/hdiutil", args...)
	cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGTERM) }
	cmd.WaitDelay = time.Minute
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		lines := strings.Split(strings.TrimSpace(stderr.String()), "\n")
		if last := strings.TrimSpace(lines[len(lines)-1]); last != "" {
			return nil, errors.New(last)
		}
		return nil, fmt.Errorf("hdiutil %s: %w", args[0], err)
	}
	return out, nil
}
