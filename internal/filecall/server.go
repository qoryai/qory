package filecall

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/qoryai/qory/internal/foragerdir"
)

const (
	// maxRequest is the largest request.json.
	maxRequest = 16 << 10
	// atOnce is the most calls that the server works on at the same time.
	atOnce = 8
)

// keepAnswer is how long an answer waits for its command, which removes it. A test shortens
// it.
var keepAnswer = time.Minute

// Request is one request of a command. The agent can have written it: nothing in it is
// checked but the size of Body.
type Request struct {
	Method, Path string
	Body         []byte
	// TooLarge is set for a body over the server's limit, which Body then lacks.
	TooLarge bool
}

// Answer is the answer to a request. The server closes Body.
type Answer struct {
	Status     int
	RetryAfter string
	Body       io.ReadCloser
}

// JSON is an answer whose body is v.
func JSON(status int, v any) Answer {
	b, err := json.Marshal(v)
	if err != nil {
		status, b = http.StatusInternalServerError, []byte("{}")
	}
	return Answer{Status: status, Body: io.NopCloser(bytes.NewReader(b))}
}

// Server takes the requests of one run.
type Server struct {
	root, id string
	maxBody  int64
	handle   func(context.Context, Request) Answer

	cancel context.CancelFunc
	done   chan struct{}

	// calls is the open folder of the calls, nil while it cannot be made, and live the lock
	// on the mark. Only the loop uses them once Serve returned.
	calls               *os.Root
	live                *foragerdir.Lock
	callsInfo, liveInfo fs.FileInfo
}

// Serve starts the server of the run id in the folder root. handle answers each request,
// several at once; its context ends with [Server.Close]. A body over maxBody bytes is not
// read. Requests that are there already are of an earlier server, and are removed.
func Serve(root, id string, maxBody int64, handle func(context.Context, Request) Answer) (*Server, error) {
	ctx, cancel := context.WithCancel(context.Background())
	s := &Server{root: root, id: id, maxBody: maxBody, handle: handle, cancel: cancel, done: make(chan struct{})}
	if err := s.stand(); err != nil {
		cancel()
		s.fall()
		return nil, err
	}
	go s.loop(ctx)
	return s, nil
}

// Close stops the server and waits for its calls to end. The mark of the run stays, so a
// command knows that the run has no server; see [Forget].
func (s *Server) Close() {
	s.cancel()
	<-s.done
	s.fall()
}

// Forget removes the marks of the runs in the folder root: its commands are then those of a
// folder with no run.
func Forget(root string) error { return forget(root, "") }

// forget is [Forget] for every run but keep.
func forget(root, keep string) error {
	entries, err := os.ReadDir(filepath.Dir(runPath(root, "-")))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	for _, e := range entries {
		if e.Name() == keep || !e.IsDir() {
			continue
		}
		run, err := openRun(root, e.Name(), false)
		if err != nil {
			return err
		}
		err = run.Remove(liveFile)
		run.Close()
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	return nil
}

// stand makes the folder of the calls and the mark of the run, and removes the marks of
// other runs.
func (s *Server) stand() error {
	run, err := openRun(s.root, s.id, true)
	if err != nil {
		return err
	}
	defer run.Close()
	if err := forget(s.root, s.id); err != nil {
		return err
	}
	if err := Put(run, ".gitignore", func(w io.Writer) error { _, err := io.WriteString(w, "*\n"); return err }); err != nil {
		return err
	}
	if err := run.RemoveAll(callsDir); err != nil {
		return err
	}
	if s.calls, err = OpenDir(run, callsDir, true); err != nil {
		return err
	}
	if s.callsInfo, err = s.calls.Stat("."); err != nil {
		return err
	}
	// The file has its lock before it has its name, so no command holds the lock first.
	temp := newID()
	f, err := run.OpenFile(temp, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	if s.live, err = foragerdir.LockOpen(f); err != nil {
		f.Close()
		return err
	}
	if s.liveInfo, err = f.Stat(); err != nil {
		return err
	}
	return run.Rename(temp, liveFile)
}

// standing reports whether the folder of the calls and the mark are still the ones of
// [Server.stand]: git clean removes them, as can the agent.
func (s *Server) standing() bool {
	same := func(path string, want fs.FileInfo) bool {
		info, err := os.Lstat(path)
		return err == nil && want != nil && os.SameFile(info, want)
	}
	return same(callsPath(s.root, s.id), s.callsInfo) && same(filepath.Join(runPath(s.root, s.id), liveFile), s.liveInfo)
}

// fall closes what [Server.stand] opened.
func (s *Server) fall() {
	if s.calls != nil {
		s.calls.Close()
	}
	_ = s.live.Release()
	s.calls, s.live, s.callsInfo, s.liveInfo = nil, nil, nil, nil
}

// loop starts each request once and removes the answers that no command took.
func (s *Server) loop(ctx context.Context) {
	defer close(s.done)
	var working sync.WaitGroup
	defer working.Wait()
	slots := make(chan struct{}, atOnce)
	// seen has each call that is there, with the time of its answer, zero before it.
	var mu sync.Mutex
	seen := map[string]time.Time{}
	tick := time.NewTicker(pause)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		if !s.standing() {
			s.fall()
			if s.stand() != nil {
				s.fall()
				continue
			}
		}
		there := names(s.calls)
		mu.Lock()
		for _, name := range there {
			at, known := seen[name]
			if known && !at.IsZero() && time.Since(at) > keepAnswer {
				_ = s.calls.RemoveAll(name)
			}
			if known || !callID.MatchString(name) || len(slots) == atOnce {
				continue
			}
			slots <- struct{}{}
			seen[name] = time.Time{}
			calls := s.calls
			working.Go(func() {
				s.call(ctx, calls, name)
				mu.Lock()
				seen[name] = time.Now()
				mu.Unlock()
				<-slots
			})
		}
		for name, at := range seen {
			if !at.IsZero() && !slices.Contains(there, name) {
				delete(seen, name)
			}
		}
		mu.Unlock()
	}
}

// names are the names in dir.
func names(dir *os.Root) []string {
	f, err := dir.Open(".")
	if err != nil {
		return nil
	}
	defer f.Close()
	all, _ := f.Readdirnames(-1)
	return all
}

// call answers the request name in calls. One that is no plain folder is removed.
func (s *Server) call(ctx context.Context, calls *os.Root, name string) {
	dir, err := OpenDir(calls, name, false)
	if err != nil {
		_ = calls.RemoveAll(name)
		return
	}
	defer dir.Close()
	a := s.answer(ctx, dir)
	err = Put(dir, answerBody, func(w io.Writer) error {
		defer a.Body.Close()
		_, err := io.Copy(w, a.Body)
		return err
	})
	if ctx.Err() != nil {
		// The command sees that the server stopped.
		return
	}
	if err != nil {
		a = JSON(http.StatusBadGateway, map[string]string{"error": "answer_incomplete", "message": textIncomplete})
		if Put(dir, answerBody, func(w io.Writer) error { _, err := io.Copy(w, a.Body); return err }) != nil {
			return
		}
	}
	_ = Put(dir, answerFile, func(w io.Writer) error {
		return json.NewEncoder(w).Encode(answer{Status: a.Status, RetryAfter: a.RetryAfter})
	})
}

// The messages of the answers that the server gives itself.
const (
	textIncomplete = "Run the command again: the answer did not arrive whole."
	textUnread     = "Run the command again: qory could not read its request."
)

// answer is the answer to the request in dir.
func (s *Server) answer(ctx context.Context, dir *os.Root) Answer {
	unread := func() Answer {
		return JSON(http.StatusBadRequest, map[string]string{"error": "bad_request", "message": textUnread})
	}
	b, err := readPlain(dir, requestFile, maxRequest)
	if err != nil {
		return unread()
	}
	var r request
	if json.Unmarshal(b, &r) != nil {
		return unread()
	}
	req := Request{Method: r.Method, Path: r.Path}
	req.Body, err = readPlain(dir, bodyFile, s.maxBody)
	switch {
	case errors.Is(err, errTooLarge):
		req.Body, req.TooLarge = nil, true
	case err != nil && !errors.Is(err, fs.ErrNotExist):
		return unread()
	}
	return s.handle(ctx, req)
}
