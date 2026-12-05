//go:build unix

package cmd

import (
	"bytes"
	"io"
	"os"
	"strconv"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/qoryai/qory/internal/statusfd"
)

// TestABuildsLineReachesNoStatusDescriptor: a line of the build's output that looks like one
// of qory's lines goes to stderr alone, through the Log the run gives the build; qory's
// line goes to the status descriptor too.
func TestABuildsLineReachesNoStatusDescriptor(t *testing.T) {
	const fd = 238
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if err := unix.Dup2(int(w.Fd()), fd); err != nil {
		t.Fatal(err)
	}
	w.Close()
	defer statusfd.Close()
	t.Setenv(statusfd.Env, strconv.Itoa(fd))
	var stdout, stderr bytes.Buffer
	statusfd.Setup(&stderr)
	streams := newRunStreams(&stdout, &stderr)
	buildLog(streams.errOut)("qory run: the run passed")
	streams.lines.Write([]byte("qory run: fetching the build's code\n"))
	streams.flush()
	statusfd.Close()
	r.SetReadDeadline(time.Now().Add(10 * time.Second))
	status, err := io.ReadAll(r)
	if err != nil {
		t.Fatal(err)
	}
	if string(status) != "qory run: fetching the build's code\n" {
		t.Errorf("the descriptor got %q", status)
	}
	if !bytes.Contains(stderr.Bytes(), []byte("qory run: the run passed\n")) {
		t.Errorf("stderr %q", stderr.String())
	}
}
