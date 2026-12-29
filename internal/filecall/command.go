package filecall

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/qoryai/qory/internal/checkout"
	"github.com/qoryai/qory/internal/foragerdir"
)

// Place is the live run of a folder, for a command in it.
type Place struct {
	// Root is the folder that the member works in, and Run the id of the run.
	Root, Run string
}

// Find returns the live run of the folder dir, or of the nearest folder above it that has
// one, no higher than the root of dir's checkout. A linked worktree or a submodule, whose
// .git is a file, can lie in the checkout of the run, so the search goes on above it. It
// returns nil when there is none.
//
// It passes over a folder of another user, who could make one in /tmp to get the requests.
func Find(dir string) *Place {
	for {
		runs := filepath.Join(checkout.QoryDir(dir), runsDir)
		var entries []fs.DirEntry
		if info, err := os.Lstat(checkout.QoryDir(dir)); err == nil && mine(info) {
			entries, _ = os.ReadDir(runs)
		}
		for _, e := range entries {
			if info, err := os.Lstat(filepath.Join(runs, e.Name(), liveFile)); err == nil && info.Mode().IsRegular() {
				return &Place{Root: dir, Run: e.Name()}
			}
		}
		if info, err := os.Lstat(filepath.Join(dir, ".git")); err == nil && !info.Mode().IsRegular() || filepath.Dir(dir) == dir {
			return nil
		}
		dir = filepath.Dir(dir)
	}
}

// mine is [foragerdir.OwnedByMe]; a test replaces it, since only root can give a folder to
// another user.
var mine = foragerdir.OwnedByMe

// Serving reports whether the server of the run runs.
func (p *Place) Serving() bool {
	return foragerdir.Locked(filepath.Join(runPath(p.Root, p.Run), liveFile))
}

// ErrStopped is the error of a request whose server stopped before the answer.
var ErrStopped = errors.New("the server stopped before the answer")

// RoundTrip sends req through a folder of its own and returns the answer. The host of req's
// URL and its headers go nowhere. It removes the folder at the end.
func (p *Place) RoundTrip(req *http.Request) (*http.Response, error) {
	id := newID()
	dir := filepath.Join(callsPath(p.Root, p.Run), id)
	defer os.RemoveAll(dir)
	if err := p.write(req, dir); err != nil {
		return nil, err
	}
	for {
		// The server can answer and stop between two looks.
		serving := p.Serving()
		resp, err := readAnswer(req, dir)
		if !errors.Is(err, fs.ErrNotExist) {
			return resp, err
		}
		// The next server of the run removes the calls of this one.
		if _, err := os.Lstat(dir); !serving || errors.Is(err, fs.ErrNotExist) {
			return nil, ErrStopped
		}
		select {
		case <-req.Context().Done():
			return nil, req.Context().Err()
		case <-time.After(pause):
		}
	}
}

// write writes the request as dir, whole in one rename.
func (p *Place) write(req *http.Request, dir string) error {
	temp := dir + ".new"
	err := os.Mkdir(temp, 0o700)
	// The server makes a missing folder again, such as after git clean.
	for ; errors.Is(err, fs.ErrNotExist) && p.Serving() && req.Context().Err() == nil; err = os.Mkdir(temp, 0o700) {
		time.Sleep(pause)
	}
	if errors.Is(err, fs.ErrNotExist) {
		return ErrStopped
	}
	if err != nil {
		return err
	}
	defer os.RemoveAll(temp)
	if req.Body != nil {
		defer req.Body.Close()
		f, err := os.OpenFile(filepath.Join(temp, bodyFile), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err != nil {
			return err
		}
		_, err = io.Copy(f, req.Body)
		if closed := f.Close(); err == nil {
			err = closed
		}
		if err != nil {
			return err
		}
	}
	b, err := json.Marshal(request{Method: req.Method, Path: req.URL.EscapedPath()})
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(temp, requestFile), b, 0o600); err != nil {
		return err
	}
	return os.Rename(temp, dir)
}

// readAnswer is the answer in dir, [fs.ErrNotExist] while there is none. Its body is the open
// file, which stays readable when dir is removed.
func readAnswer(req *http.Request, dir string) (*http.Response, error) {
	b, err := os.ReadFile(filepath.Join(dir, answerFile))
	if err != nil {
		return nil, err
	}
	var a answer
	if err := json.Unmarshal(b, &a); err != nil {
		return nil, err
	}
	body, err := os.Open(filepath.Join(dir, answerBody))
	if err != nil {
		return nil, errors.New("the answer has no body")
	}
	resp := &http.Response{
		Status: http.StatusText(a.Status), StatusCode: a.Status, Proto: "HTTP/1.1", ProtoMajor: 1, ProtoMinor: 1,
		Header: http.Header{}, Body: body, ContentLength: -1, Request: req,
	}
	if a.RetryAfter != "" {
		resp.Header.Set("Retry-After", a.RetryAfter)
	}
	return resp, nil
}

// newID is a new name for a call.
func newID() string {
	var b [16]byte
	rand.Read(b[:])
	return hex.EncodeToString(b[:])
}
