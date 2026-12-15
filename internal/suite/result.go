package suite

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"strconv"

	"github.com/qoryai/qory/internal/sourcetext"
)

// MaxTailLines is the most lines of the full suite's output that [Result] keeps.
const MaxTailLines = 200

// MaxOutputBytes is the most bytes of the full suite's output that qory reads and that
// [NewResult] looks at: the last 256 KiB, so one very long line cannot make a large file.
const MaxOutputBytes = 256 << 10

// Result is the suite result file that the reviewers of a round read as
// qory.review_session.suite_result: the exit status of the full suite and the last lines of
// its output. A reviewer cites OutputTail as the proof of a failing check.
type Result struct {
	// Exit is the exit status of the suite's command, or of the after step when the command
	// did not end, as [Outcome.ExitCode] has it.
	Exit int `json:"exit"`
	// OutputTail is the last [MaxTailLines] lines of the suite's output, "" for none.
	OutputTail string `json:"output_tail"`
}

// NewResult is the [Result] of exit and output, the full suite's output as it ended, see
// [OutputTail].
func NewResult(exit int, output []byte) Result {
	return Result{Exit: exit, OutputTail: OutputTail(output)}
}

// OutputTail is the tail of output that a reviewer reads: at most the last [MaxTailLines]
// lines of the last [MaxOutputBytes] bytes of output, with each hidden character written as
// <U+XXXX> (see sourcetext.Escape). When the cap cuts the output inside a line, the tail
// starts after that line's break, and it is [NoTextLine] when no line with text starts in
// the last [MaxOutputBytes] bytes.
func OutputTail(output []byte) string {
	return sourcetext.Escape(Tail(lastOutput(output), MaxTailLines))
}

// NoTextLine is the tail of output in whose last [MaxOutputBytes] bytes no line with text
// starts: they are part of one long line, line breaks, or both. qory shows none of those
// bytes, and the line says so. The text contains 256 KiB, the value of [MaxOutputBytes].
const NoTextLine = "No line with text starts in the last 256 KiB of the suite's output, so qory shows none of those bytes."

// lastOutput is [lastBytes] of the last [MaxOutputBytes] bytes of b, and the bytes of
// [NoTextLine] when b is longer and what lastBytes keeps is empty or only line breaks:
// one long line, with or without line breaks at its end, and line breaks alone have no
// line to show.
func lastOutput(b []byte) []byte {
	last := lastBytes(b, MaxOutputBytes)
	if len(b) > MaxOutputBytes && len(bytes.Trim(last, "\r\n")) == 0 {
		return []byte(NoTextLine)
	}
	return last
}

// lastBytes is the last n bytes of b, all of b when it is shorter. A cut that falls inside
// a line drops that line's part in the result, up to and including its line break, so the
// result starts at the start of a line and a masked value is never cut in two. A cut right
// after a line break keeps that line. The result is nil when the last n bytes have no
// line break, and only line breaks when the last n bytes are one line and its breaks.
func lastBytes(b []byte, n int) []byte {
	if len(b) <= n {
		return b
	}
	atLineStart := b[len(b)-n-1] == '\n'
	b = b[len(b)-n:]
	if atLineStart {
		return b
	}
	i := bytes.IndexByte(b, '\n')
	if i < 0 {
		return nil
	}
	return b[i+1:]
}

// Tail is the last n lines of output as text, with the line break at the end of the
// last line left out. A line break at the end of output does not start a line.
func Tail(output []byte, n int) string {
	output = bytes.TrimSuffix(output, []byte("\n"))
	if n < 1 || len(output) == 0 {
		return ""
	}
	lines := bytes.Split(output, []byte("\n"))
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return string(bytes.Join(lines, []byte("\n")))
}

// WriteResult writes r as JSON to path, a new file of mode 0644, so the run's user can
// read it as a reviewer does. It returns an error that starts with the fix when the file
// exists or cannot be written.
func WriteResult(path string, r Result) error {
	data, err := json.Marshal(r)
	if err != nil {
		return fmt.Errorf("The suite result could not be written as JSON: %w", err)
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return fmt.Errorf("The suite result file %s exists or could not be made: %w", strconv.Quote(path), err)
	}
	err = f.Chmod(0o644)
	if err == nil {
		_, err = f.Write(append(data, '\n'))
	}
	if err != nil {
		f.Close()
		return fmt.Errorf("Writing the suite result file %s failed: %w", strconv.Quote(path), err)
	}
	return f.Close()
}
