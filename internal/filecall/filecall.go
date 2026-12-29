// Package filecall has a command in a member's session reach the qory that serves the
// session, through files in the folder of the run, .qory/runs/<run id>. The command's shell
// can have no network, and it never has the member's key.
//
// The server marks the run with the file live, which it holds a lock on while it runs. A
// command writes its request into a folder of its own name, calls/<id>, which appears there
// in one rename, and waits for the answer in the same folder:
//
//	request.json  the method and the path
//	body          the body of a POST
//	answer.body   the body of the answer
//	answer.json   the status, written last
//
// The agent can write everything in .qory. So the server opens each folder and file itself,
// follows no link, reads a bounded number of bytes, and takes nothing from there but the
// requests.
package filecall

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"time"

	"github.com/qoryai/qory/internal/checkout"
)

// The names in the folder of a run and of a call.
const (
	runsDir     = "runs"
	liveFile    = "live"
	callsDir    = "calls"
	requestFile = "request.json"
	bodyFile    = "body"
	answerFile  = "answer.json"
	answerBody  = "answer.body"
)

// pause is the time between two looks, of the server for requests and of a command for its
// answer.
const pause = 100 * time.Millisecond

// callID is the form of the name of a call's folder.
var callID = regexp.MustCompile(`^[0-9a-f]{32}$`)

// request is request.json.
type request struct {
	Method string `json:"method"`
	Path   string `json:"path"`
}

// answer is answer.json.
type answer struct {
	Status     int    `json:"status"`
	RetryAfter string `json:"retry_after,omitempty"`
}

// errNotPlain is the error of a folder that is no folder, or a file that is no plain file
// of one name.
var errNotPlain = errors.New("not a plain file or folder")

// OpenDir opens the folder name of parent, and never through a link. With mk it makes a
// missing one.
func OpenDir(parent *os.Root, name string, mk bool) (*os.Root, error) {
	if mk {
		if err := parent.Mkdir(name, 0o755); err != nil && !errors.Is(err, fs.ErrExist) {
			return nil, err
		}
	}
	dir, err := parent.OpenRoot(name)
	if err != nil {
		return nil, err
	}
	// The open follows a link inside parent; what is open must be what has the name.
	named, err1 := parent.Lstat(name)
	opened, err2 := dir.Stat(".")
	if err1 != nil || err2 != nil || !named.IsDir() || !os.SameFile(named, opened) {
		dir.Close()
		return nil, &fs.PathError{Op: "open", Path: name, Err: errNotPlain}
	}
	return dir, nil
}

// openRun opens the folder of the run id in the folder root.
func openRun(root, id string, mk bool) (*os.Root, error) {
	dir, err := os.OpenRoot(root)
	if err != nil {
		return nil, err
	}
	for _, name := range []string{checkout.Dir, runsDir, id} {
		next, err := OpenDir(dir, name, mk)
		dir.Close()
		if err != nil {
			return nil, err
		}
		dir = next
	}
	return dir, nil
}

// readPlain reads the file name of dir, a regular file with one name, at most limit bytes.
// A larger one is [errTooLarge].
func readPlain(dir *os.Root, name string, limit int64) ([]byte, error) {
	named, err := dir.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !named.Mode().IsRegular() || !oneName(named) {
		return nil, &fs.PathError{Op: "open", Path: name, Err: errNotPlain}
	}
	// A pipe that took the name since does not hold the open.
	f, err := dir.OpenFile(name, os.O_RDONLY|nonBlock, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if opened, err := f.Stat(); err != nil || !os.SameFile(named, opened) {
		return nil, &fs.PathError{Op: "open", Path: name, Err: errNotPlain}
	}
	b, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err == nil && int64(len(b)) > limit {
		err = errTooLarge
	}
	return b, err
}

// errTooLarge is the error of a file over its limit.
var errTooLarge = errors.New("too large")

// Put writes the file name of dir: a new file of a name that nobody knows, which then takes
// the place of name, so a link there is replaced and never followed.
func Put(dir *os.Root, name string, fill func(io.Writer) error) error {
	temp := newID()
	f, err := dir.OpenFile(temp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	err = fill(f)
	if closed := f.Close(); err == nil {
		err = closed
	}
	if err == nil {
		err = dir.Rename(temp, name)
	}
	if err != nil {
		dir.Remove(temp)
	}
	return err
}

// callsPath is the path of the calls of the run id in the folder root.
func callsPath(root, id string) string { return filepath.Join(runPath(root, id), callsDir) }

func runPath(root, id string) string { return filepath.Join(checkout.QoryDir(root), runsDir, id) }
