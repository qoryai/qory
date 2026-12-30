package filecall

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/qoryai/qory/internal/foragerdir"
)

const run = "0191f2a4-3c5e-7b8d-9e0f-1a2b3c4d5e6f"

// echo answers a request with its method, path and body.
func echo(_ context.Context, r Request) Answer {
	return JSON(http.StatusOK, fmt.Sprintf("%s %s %s %v", r.Method, r.Path, r.Body, r.TooLarge))
}

func serve(t *testing.T, root string, handle func(context.Context, Request) Answer) *Server {
	t.Helper()
	s, err := Serve(root, run, 1<<20, handle)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if s.live != nil {
			s.Close()
		}
	})
	return s
}

func send(p *Place, method, path, body string) (string, error) {
	var in io.Reader
	if body != "" {
		in = strings.NewReader(body)
	}
	req, err := http.NewRequest(method, "http://qory.invalid"+path, in)
	if err != nil {
		return "", err
	}
	resp, err := p.RoundTrip(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	return fmt.Sprintf("%d %s", resp.StatusCode, b), err
}

// want sends the request and compares the answer.
func want(t *testing.T, p *Place, method, path, body, answer string) {
	t.Helper()
	if got, err := send(p, method, path, body); err != nil || got != answer {
		t.Errorf("%s %s: got %q, %v, want %q", method, path, got, err, answer)
	}
}

func TestACall(t *testing.T) {
	root := t.TempDir()
	if Find(root) != nil {
		t.Error("a folder with no run has one")
	}
	s := serve(t, root, echo)
	p := Find(root)
	if p == nil || p.Root != root || p.Run != run || !p.Serving() {
		t.Fatalf("found %+v", p)
	}
	want(t, p, "GET", "/work-item", "", `200 "GET /work-item  false"`)
	want(t, p, "GET", "/a%20b/%2e", "", `200 "GET /a%20b/%2e  false"`)
	want(t, p, "POST", "/artifacts", "text", `200 "POST /artifacts text false"`)
	want(t, p, "POST", "/artifacts", strings.Repeat("x", 1<<20+1), `200 "POST /artifacts  true"`)
	if left := names(s.calls); len(left) != 0 {
		t.Errorf("the calls %v stay", left)
	}
	s.Close()
	if p = Find(root); p == nil || p.Serving() {
		t.Errorf("after the end of the server, found %+v", p)
	}
	if _, err := send(p, "GET", "/work-item", ""); !errors.Is(err, ErrStopped) {
		t.Errorf("without a server: %v", err)
	}
	if err := Forget(root); err != nil || Find(root) != nil {
		t.Errorf("the run is still there: %v", err)
	}
	if err := Forget(t.TempDir()); err != nil {
		t.Error(err)
	}
}

func TestFind(t *testing.T) {
	root := t.TempDir()
	serve(t, root, echo)
	sub := filepath.Join(root, "a", "b")
	other := filepath.Join(root, "other")
	for _, dir := range []string{sub, filepath.Join(other, ".git"), filepath.Join(other, "c")} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if p := Find(sub); p == nil || p.Root != root {
		t.Errorf("from a folder below: %+v", p)
	}
	if p := Find(filepath.Join(other, "c")); p != nil {
		t.Errorf("from another checkout below: %+v", p)
	}
}

// TestFindPassesOverAnotherUsersFolder has a mark above the folder that another user made, as
// one can in /tmp.
func TestFindPassesOverAnotherUsersFolder(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "shared", "work")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	serve(t, root, echo)
	serve(t, filepath.Dir(dir), echo)
	theirs, err := os.Lstat(filepath.Join(filepath.Dir(dir), ".qory"))
	if err != nil {
		t.Fatal(err)
	}
	mine = func(info os.FileInfo) bool { return !os.SameFile(info, theirs) }
	t.Cleanup(func() { mine = foragerdir.OwnedByMe })
	if p := Find(dir); p == nil || p.Root != root {
		t.Errorf("got %+v, want the run of %s", p, root)
	}
}

func TestTheRunOfAnotherServer(t *testing.T) {
	root := t.TempDir()
	serve(t, root, echo).Close()
	s, err := Serve(root, "another", 1, echo)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if p := Find(root); p == nil || p.Run != "another" {
		t.Errorf("found %+v", p)
	}
}

// TestCallsAtOnce has a call that waits for another: both run at the same time.
func TestCallsAtOnce(t *testing.T) {
	root := t.TempDir()
	second := make(chan struct{})
	serve(t, root, func(ctx context.Context, r Request) Answer {
		if r.Path == "/second" {
			close(second)
		}
		<-second
		return echo(ctx, r)
	})
	p := Find(root)
	var both sync.WaitGroup
	for _, path := range []string{"/first", "/second"} {
		both.Go(func() { want(t, p, "GET", path, "", `200 "GET `+path+`  false"`) })
	}
	both.Wait()
}

func TestTheServerStopsInACall(t *testing.T) {
	root := t.TempDir()
	begun := make(chan struct{})
	s := serve(t, root, func(ctx context.Context, r Request) Answer {
		close(begun)
		<-ctx.Done()
		return echo(ctx, r)
	})
	closed := make(chan struct{})
	go func() {
		defer close(closed)
		<-begun
		s.Close()
	}()
	if got, err := send(Find(root), "GET", "/work-item", ""); !errors.Is(err, ErrStopped) {
		t.Errorf("got %q, %v", got, err)
	}
	<-closed
}

// TestAnotherServerInACall ends the server and starts the next one of the run between two
// looks of a command, which stops: the next server does not know its call.
func TestAnotherServerInACall(t *testing.T) {
	root := t.TempDir()
	begun, next := make(chan struct{}), make(chan struct{})
	first := serve(t, root, func(ctx context.Context, _ Request) Answer {
		close(begun)
		<-ctx.Done()
		return JSON(200, nil)
	})
	go func() {
		defer close(next)
		<-begun
		first.Close()
		serve(t, root, echo)
	}()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://qory.invalid/work-item", nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Find(root).RoundTrip(req); !errors.Is(err, ErrStopped) {
		t.Errorf("got %v", err)
	}
	<-next
}

func TestACommandThatGivesUp(t *testing.T) {
	root := t.TempDir()
	ctx, cancel := context.WithCancel(t.Context())
	s := serve(t, root, func(serving context.Context, _ Request) Answer {
		cancel()
		<-serving.Done()
		return JSON(200, nil)
	})
	req, _ := http.NewRequestWithContext(ctx, "GET", "http://qory.invalid/work-item", nil)
	if _, err := Find(root).RoundTrip(req); !errors.Is(err, context.Canceled) {
		t.Errorf("got %v", err)
	}
	if left := names(s.calls); len(left) != 0 {
		t.Errorf("the calls %v stay", left)
	}
}

// TestABodyThatBreaks has an answer whose body ends in an error: no part of it reaches the
// command.
func TestABodyThatBreaks(t *testing.T) {
	root := t.TempDir()
	serve(t, root, func(context.Context, Request) Answer {
		return Answer{Status: 200, RetryAfter: "7", Body: io.NopCloser(io.MultiReader(strings.NewReader("part"), broken{}))}
	})
	want(t, Find(root), "GET", "/artifacts/a/files/b", "", `502 {"error":"answer_incomplete","message":"Run the command again: the answer did not arrive whole."}`)
}

type broken struct{}

func (broken) Read([]byte) (int, error) { return 0, errors.New("not signed") }

// hostile writes a call by hand, as an agent can, and returns its folder.
func hostile(t *testing.T, root, id string, files map[string]string) string {
	t.Helper()
	dir := filepath.Join(callsPath(root, run), id)
	temp := dir + ".new"
	if err := os.Mkdir(temp, 0o755); err != nil {
		t.Fatal(err)
	}
	for name, text := range files {
		if err := os.WriteFile(filepath.Join(temp, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Rename(temp, dir); err != nil {
		t.Fatal(err)
	}
	return dir
}

// eventually waits until ok is true.
func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for range 100 {
		if ok() {
			return
		}
		time.Sleep(pause / 2)
	}
	t.Error(what)
}

const good = `{"method":"GET","path":"/work-item"}`

func TestHostileRequests(t *testing.T) {
	root, outside := t.TempDir(), t.TempDir()
	secret := filepath.Join(outside, "secret")
	if err := os.WriteFile(secret, []byte(good), 0o600); err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var got []string
	serve(t, root, func(ctx context.Context, r Request) Answer {
		mu.Lock()
		defer mu.Unlock()
		got = append(got, r.Path+string(r.Body))
		return echo(ctx, r)
	})
	calls := callsPath(root, run)
	id := func(n int) string { return fmt.Sprintf("%032x", n) }
	refused := func(name, dir string) {
		t.Helper()
		eventually(t, name+" got no refusal", func() bool {
			b, _ := os.ReadFile(filepath.Join(dir, answerFile))
			return strings.Contains(string(b), `"status":400`)
		})
	}
	refused("no request", hostile(t, root, id(1), nil))
	refused("half a request", hostile(t, root, id(2), map[string]string{requestFile: good[:9]}))
	refused("a large request", hostile(t, root, id(3), map[string]string{requestFile: good + strings.Repeat(" ", maxRequest)}))
	for n, link := range map[int]func(string) error{
		4: func(at string) error { return os.Symlink(secret, at) },
		5: func(at string) error { return os.Link(secret, at) },
		6: func(at string) error { return syscall.Mkfifo(at, 0o600) },
		7: func(at string) error { return os.Mkdir(at, 0o755) },
	} {
		for _, file := range []string{requestFile, bodyFile} {
			files := map[string]string{requestFile: good}
			delete(files, file)
			temp := filepath.Join(calls, "made")
			if err := os.Mkdir(temp, 0o755); err != nil {
				t.Fatal(err)
			}
			for name, text := range files {
				if err := os.WriteFile(filepath.Join(temp, name), []byte(text), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			if err := link(filepath.Join(temp, file)); err != nil {
				t.Fatal(err)
			}
			dir := filepath.Join(calls, id(n*10+len(file)))
			if err := os.Rename(temp, dir); err != nil {
				t.Fatal(err)
			}
			refused(fmt.Sprintf("%s of the kind %d", file, n), dir)
		}
	}
	// A call that is a link to a folder with a good request is no call.
	elsewhere := filepath.Join(outside, "call")
	if err := os.Mkdir(elsewhere, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(elsewhere, requestFile), []byte(good), 0o644); err != nil {
		t.Fatal(err)
	}
	for n, target := range []string{elsewhere, "../../../../inside"} {
		if err := os.MkdirAll(filepath.Join(root, "inside"), 0o755); err != nil {
			t.Fatal(err)
		}
		link := filepath.Join(calls, id(100+n))
		if err := os.Symlink(target, link); err != nil {
			t.Fatal(err)
		}
		eventually(t, "a link stays a call", func() bool { _, err := os.Lstat(link); return err != nil })
	}
	// A name that no command makes is no call.
	hostile(t, root, "..x", map[string]string{requestFile: good})
	want(t, Find(root), "GET", "/after", "", `200 "GET /after  false"`)
	mu.Lock()
	defer mu.Unlock()
	if len(got) != 1 || got[0] != "/after" {
		t.Errorf("the server took %q", got)
	}
	for _, dir := range []string{elsewhere, filepath.Join(root, "inside")} {
		if entries, _ := os.ReadDir(dir); len(entries) > 1 {
			t.Errorf("%s has %v", dir, entries)
		}
	}
}

// TestLinksAtTheAnswer has links where the server writes: they are replaced, and their
// targets stay as they are.
func TestLinksAtTheAnswer(t *testing.T) {
	root, target := t.TempDir(), filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(target, []byte("kept"), 0o644); err != nil {
		t.Fatal(err)
	}
	serve(t, root, func(ctx context.Context, r Request) Answer {
		dir := filepath.Join(callsPath(root, run), r.Path)
		for _, name := range []string{answerFile, answerBody} {
			if err := os.Symlink(target, filepath.Join(dir, name)); err != nil {
				t.Error(err)
			}
		}
		return echo(ctx, r)
	})
	id := strings.Repeat("a", 32)
	dir := hostile(t, root, id, map[string]string{requestFile: `{"method":"GET","path":"` + id + `"}`})
	eventually(t, "no answer", func() bool {
		info, err := os.Lstat(filepath.Join(dir, answerFile))
		return err == nil && info.Mode().IsRegular()
	})
	if b, _ := os.ReadFile(target); string(b) != "kept" {
		t.Errorf("the target of the link has %q", b)
	}
}

func TestLinksAboveTheCalls(t *testing.T) {
	for _, name := range []string{".qory", ".qory/runs", ".qory/runs/" + run} {
		root, outside := t.TempDir(), t.TempDir()
		at := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(at), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(outside, at); err != nil {
			t.Fatal(err)
		}
		if s, err := Serve(root, run, 1, echo); err == nil {
			s.Close()
			t.Errorf("a server stands with %s as a link", name)
		}
		if entries, _ := os.ReadDir(outside); len(entries) != 0 {
			t.Errorf("%s: the folder outside has %v", name, entries)
		}
	}
}

// TestTheFolderGoes removes .qory as git clean does: the server makes its folder again.
func TestTheFolderGoes(t *testing.T) {
	root := t.TempDir()
	serve(t, root, echo)
	if err := os.RemoveAll(filepath.Join(root, ".qory")); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the run does not come back", func() bool { p := Find(root); return p != nil && p.Serving() })
	want(t, Find(root), "GET", "/work-item", "", `200 "GET /work-item  false"`)
}

func TestAnAnswerThatNobodyTakes(t *testing.T) {
	old := keepAnswer
	keepAnswer = 0
	defer func() { keepAnswer = old }()
	root := t.TempDir()
	s, err := Serve(root, run, 1, echo)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	dir := hostile(t, root, strings.Repeat("b", 32), map[string]string{requestFile: good})
	eventually(t, "the answer stays", func() bool { _, err := os.Lstat(dir); return err != nil })
}
