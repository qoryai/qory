package hostrun

import (
	"io"

	"github.com/qoryai/qory/internal/secretmask"
	"github.com/qoryai/qory/internal/suite"
)

// The bytes of an output that a [Log] keeps: the first ones, as many as the log of a step
// has, and the last ones, as many as [suite.NewResult] reads and the byte before them.
const (
	maxFirst = 1 << 20
	maxLast  = suite.MaxOutputBytes + 1
)

// textLogCut is the line of a log in place of the output that it leaves out.
const textLogCut = "\n[qory] The output is longer than this log: only its first 1 MiB and its last 256 KiB are here.\n"

// Log writes the output of commands with the secrets of [secretmask.Default] masked: the
// first 1 MiB as it comes, and the last 256 KiB of the rest at [Log.Close].
type Log struct {
	masked *secretmask.Writer
	ends   ends
}

// NewLog is a Log that writes to out.
func NewLog(out io.Writer) *Log {
	l := &Log{ends: ends{out: out}}
	l.masked = secretmask.Default().Writer(&l.ends)
	return l
}

// Write never fails, so a full disk does not stop a command: [Log.Close] returns the error.
func (l *Log) Write(p []byte) (int, error) { return l.masked.Write(p) }

// Close writes the end of the output, once the commands ended, and returns the first error
// of out. It does not close out.
func (l *Log) Close() error {
	_ = l.masked.Flush()
	if l.ends.cut() {
		l.ends.put([]byte(textLogCut))
	}
	l.ends.put(l.ends.last)
	return l.ends.err
}

// ends passes the first [maxFirst] bytes to out and keeps the last [maxLast] of the rest.
type ends struct {
	out   io.Writer
	first int
	last  []byte
	left  bool
	err   error
}

func (e *ends) Write(p []byte) (int, error) {
	room := min(maxFirst-e.first, len(p))
	e.put(p[:room])
	e.first += room
	e.last = append(e.last, p[room:]...)
	// Cut at twice the size, so a long output costs one copy for each maxLast of it.
	if len(e.last) > 2*maxLast {
		e.cut()
	}
	return len(p), nil
}

// cut cuts last to its size and reports whether a byte of the output was ever left out.
func (e *ends) cut() bool {
	if over := len(e.last) - maxLast; over > 0 {
		e.last, e.left = append(e.last[:0], e.last[over:]...), true
	}
	return e.left
}

func (e *ends) put(p []byte) {
	if e.err == nil && len(p) > 0 {
		_, e.err = e.out.Write(p)
	}
}
