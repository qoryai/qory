package suite

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"os"
	"strconv"
	"strings"
	"time"
)

// eventLog is the event type of one chunk of output, with the number of its step as step.
const eventLog = "dev.qory.run.log"

// logData is the members of the data of a [eventLog] event that [ReadOutput] and
// [ReadHead] read.
type logData struct {
	Step   int    `json:"step"`
	Stream string `json:"stream"`
	Bytes  string `json:"bytes"`
}

// ReadOutput reads the output of the after step number step from the events file,
// events.jsonl of the run's folder: the bytes of its dev.qory.run.log events in the order
// of the file, the last [MaxOutputBytes] of them. When that cap cuts inside a line, the
// result starts after the line break, so no masked value is cut in two, and it is the
// bytes of [NoTextLine] when no line with text starts in the last [MaxOutputBytes] bytes.
// Forager has masked the run's secrets in these bytes. A missing or unreadable file, a
// step below 1 and a step with no output return nil, as does a run whose events go
// elsewhere, such as one that a separate gateway records. A line that is not JSON ends
// the read: what came before it counts.
func ReadOutput(eventsFile string, step int) []byte {
	var kept []byte
	eachChunk(eventsFile, step, func(_ string, chunk []byte) bool {
		kept = append(kept, chunk...)
		// Cut at twice the cap, so a long output costs a copy for every cap's worth of it.
		// The byte before the last cap's worth stays, so that lastBytes sees whether a line
		// starts there.
		if len(kept) > 2*MaxOutputBytes {
			kept = append(kept[:0], kept[len(kept)-MaxOutputBytes-1:]...)
		}
		return true
	})
	return lastOutput(kept)
}

// maxHeadScan is the most bytes that the first line of the step's standard output may have
// for [ReadHead] to read it as the marker line. The line is [HeadMarker] and a commit id,
// at most 80 bytes.
const maxHeadScan = 16 << 10

// streamStdout is the stream of the [eventLog] events that carry the step's standard
// output. Its other streams, such as stderr, carry what the script's git and the suite's
// code write to standard error, which the suite's code and the files of the commit can
// fill.
const streamStdout = "stdout"

// ReadHead is the commit of the marker line of the after step number step: the first line
// of the step's standard output, the events with the stream stdout, when it is
// [HeadMarker] and a full commit id. It is "" for no such line: a first line that is
// anything else, a marker on a later line or on stderr, a marker whose commit is not a
// full commit id, and a first line that has no line end within [maxHeadScan] bytes. The
// script prints the marker before anything else to standard output, so the line is the
// script's, see [Command]. The missing, unreadable and empty cases are those of
// [ReadOutput].
func ReadHead(eventsFile string, step int) string {
	var first []byte
	ended := false
	eachChunk(eventsFile, step, func(stream string, chunk []byte) bool {
		if stream != streamStdout {
			return true
		}
		first = append(first, chunk...)
		if i := bytes.IndexByte(first, '\n'); i >= 0 {
			first, ended = first[:i], true
			return false
		}
		return len(first) < maxHeadScan
	})
	if !ended || len(first) >= maxHeadScan {
		return ""
	}
	if id, ok := strings.CutPrefix(strings.TrimSuffix(string(first), "\r"), HeadMarker); ok && commitID.MatchString(id) {
		return id
	}
	return ""
}

// Head is the marker line of one suite of an after step that runs folders, see [ReadHeads]:
// the zero Head for no line.
type Head struct {
	// Commit is the commit the suite runs on, "" for none.
	Commit string
	// Skipped is a suite whose HEAD the script found at its tested commit, or with no commit:
	// it runs no command.
	Skipped bool
}

// skippedWord is the word of a marker line in place of the commit of a skipped suite.
const skippedWord = "skipped"

// ReadHeads is the marker lines of the after step number step of a script with folders, see
// [Command]: one Head for the working folder, then one for each of names, the names of the
// folders in the script's order. The script prints these lines, in that order, as the first
// lines of its standard output, before any suite's command runs: the working folder's
// "qory-suite-head <commit>", and a folder's "qory-suite-head <commit> <name>", with
// "skipped" for the commit of a suite that runs no command. ReadHeads reads exactly that many
// lines, and stops at the first line that is not the one it expects there: that suite and
// the ones after it have the zero Head. So a marker line that a suite's command prints, which
// can only follow them, never counts. The missing, unreadable and empty cases are those of
// [ReadOutput].
func ReadHeads(eventsFile string, step int, names []string) []Head {
	heads := make([]Head, 1+len(names))
	var buf []byte
	read, scanned := 0, 0
	eachChunk(eventsFile, step, func(stream string, chunk []byte) bool {
		if stream != streamStdout {
			return true
		}
		buf = append(buf, chunk...)
		scanned += len(chunk)
		for read < len(heads) {
			i := bytes.IndexByte(buf, '\n')
			if i < 0 {
				break
			}
			name := ""
			if read > 0 {
				name = names[read-1]
			}
			h, ok := headOf(strings.TrimSuffix(string(buf[:i]), "\r"), name)
			if !ok {
				return false
			}
			heads[read], buf = h, buf[i+1:]
			read++
		}
		return read < len(heads) && scanned < maxHeadScan
	})
	return heads
}

// headOf is the Head of line, the marker line of the suite name ("" for the working
// folder), and false for a line that is not one.
func headOf(line, name string) (Head, bool) {
	rest, ok := strings.CutPrefix(line, HeadMarker)
	if name != "" {
		rest, ok = strings.CutSuffix(rest, " "+name)
		ok = ok && strings.HasPrefix(line, HeadMarker)
	}
	switch {
	case !ok:
		return Head{}, false
	case rest == skippedWord:
		return Head{Skipped: true}, true
	case commitID.MatchString(rest):
		return Head{Commit: rest}, true
	}
	return Head{}, false
}

// maxMarkerLine is the most bytes of a line that [ReadOutputs] reads as a marker line: the
// marker, a commit id of 64 digits, and a name.
const maxMarkerLine = 1 << 10

// ReadOutputs is [ReadOutput] for an after step that runs folders, see [Command]: the output
// of each suite, by its name, "." for the working folder's. The script prints a suite's
// marker line again right before the suite's command, so the output of a suite runs from that
// line to the next marker line of a suite, and what comes before the first one is the working
// folder's. Standard error counts for the suite whose output it follows. A suite's code can
// print a marker line too, so how the output is split is as untrusted as the output itself.
// Each suite's output is cut as ReadOutput cuts it; a suite with no output has none.
func ReadOutputs(eventsFile string, step int, names []string) map[string][]byte {
	kept := map[string][]byte{}
	current := "."
	add := func(b []byte) {
		k := append(kept[current], b...)
		// Cut as ReadOutput cuts.
		if len(k) > 2*MaxOutputBytes {
			k = append(k[:0], k[len(k)-MaxOutputBytes-1:]...)
		}
		kept[current] = k
	}
	// line is the start of a line of standard output while it may be a marker line, and
	// long is whether the line is longer than one.
	var line []byte
	long := false
	eachChunk(eventsFile, step, func(stream string, chunk []byte) bool {
		if stream != streamStdout {
			add(chunk)
			return true
		}
		for len(chunk) > 0 {
			part := chunk
			end := bytes.IndexByte(chunk, '\n')
			if end >= 0 {
				part = chunk[:end+1]
			}
			chunk = chunk[len(part):]
			if long {
				add(part)
			} else {
				line = append(line, part...)
				if len(line) > maxMarkerLine {
					add(line)
					line, long = nil, true
				}
			}
			if end < 0 {
				continue
			}
			if !long {
				if name, ok := markerOf(line, names); ok {
					current = name
				}
				add(line)
			}
			line, long = nil, false
		}
		return true
	})
	add(line)
	out := map[string][]byte{}
	for name, b := range kept {
		if b = lastOutput(b); len(b) > 0 {
			out[name] = b
		}
	}
	return out
}

// markerOf is the name of the suite of line, a line of standard output with its line end,
// when it is a marker line of the working folder (".") or of one of names.
func markerOf(line []byte, names []string) (string, bool) {
	text := strings.TrimSuffix(strings.TrimSuffix(string(line), "\n"), "\r")
	if _, ok := headOf(text, ""); ok {
		return ".", true
	}
	for _, name := range names {
		if _, ok := headOf(text, name); ok {
			return name, true
		}
	}
	return "", false
}

// HeadTime is when Forager recorded the marker line of the after step number step, see
// [ReadHead]: the time of the step's first event of standard output, when its bytes start
// with [HeadMarker], a full commit id and a line end. The script prints the line right
// before it starts the suite's command, and Forager writes the events file outside the
// wall, so the suite's code cannot move this time. It is the zero time for no such line,
// for an event with no time, and in the cases where [ReadOutput] returns nil.
func HeadTime(eventsFile string, step int) time.Time {
	var at time.Time
	eachEvent(eventsFile, step, func(when, stream string, chunk []byte) bool {
		if stream != streamStdout {
			return true
		}
		line, _, ended := bytes.Cut(chunk, []byte("\n"))
		id, marked := strings.CutPrefix(strings.TrimSuffix(string(line), "\r"), HeadMarker)
		if ended && marked && commitID.MatchString(id) {
			at, _ = time.Parse(time.RFC3339Nano, when)
		}
		return false
	})
	return at
}

// Start is where the command of one suite of an after step that runs folders started in the
// run's events, see [ReadStarts]: the sequence and the time of the event that ends the
// suite's marker line printed right before the command. The zero Start is none.
type Start struct {
	Seq  uint64
	Time time.Time
}

// ReadStarts is the Start of each suite of the after step number step of a script with
// folders, see [Command]: the working folder's, then one for each of names, in the script's
// order. After the 1+len(names) marker lines that come before any command, the script prints
// a suite's marker line again right before its command: the first such line of a suite is
// its start. A suite's code can print a marker line too, so a start is as untrusted as the
// output, a measure for a person: a suite that ran no command has the zero Start, as do all
// in the cases where [ReadOutput] returns nil.
func ReadStarts(eventsFile string, step int, names []string) []Start {
	starts := make([]Start, 1+len(names))
	index := map[string]int{".": 0}
	for i, name := range names {
		index[name] = i + 1
	}
	var line []byte
	lines := 0
	eachLog(eventsFile, step, func(e eventLine, stream string, chunk []byte) bool {
		if stream != streamStdout {
			return true
		}
		for len(chunk) > 0 {
			end := bytes.IndexByte(chunk, '\n')
			if end < 0 {
				if len(line) <= maxMarkerLine {
					line = append(line, chunk...)
				}
				return true
			}
			if len(line) <= maxMarkerLine {
				line = append(line, chunk[:end+1]...)
			}
			chunk = chunk[end+1:]
			lines++
			if name, ok := markerOf(line, names); ok && lines > len(starts) && len(line) <= maxMarkerLine {
				if k := index[name]; starts[k] == (Start{}) {
					seq, _ := strconv.ParseUint(e.Sequence, 10, 64)
					at, _ := time.Parse(time.RFC3339Nano, e.Time)
					starts[k] = Start{Seq: seq, Time: at}
				}
			}
			line = line[:0]
		}
		return true
	})
	return starts
}

// eachChunk is [eachEvent] without the time of the event.
func eachChunk(eventsFile string, step int, each func(stream string, chunk []byte) bool) {
	eachEvent(eventsFile, step, func(_, stream string, chunk []byte) bool { return each(stream, chunk) })
}

// eachEvent calls each with the time, the stream and the decoded bytes of each dev.qory.run.log
// event of the step in the events file, in the order of the file, until each returns
// false.
func eachEvent(eventsFile string, step int, each func(when, stream string, chunk []byte) bool) {
	eachLog(eventsFile, step, func(e eventLine, stream string, chunk []byte) bool { return each(e.Time, stream, chunk) })
}

// eachLog is [eachEvent] with the whole line of the event.
func eachLog(eventsFile string, step int, each func(e eventLine, stream string, chunk []byte) bool) {
	if step < 1 {
		return
	}
	f, err := os.Open(eventsFile)
	if err != nil {
		return
	}
	defer f.Close()
	dec := json.NewDecoder(f)
	for {
		var e eventLine
		if err := dec.Decode(&e); err != nil {
			return
		}
		if e.Type != eventLog {
			continue
		}
		var d logData
		if json.Unmarshal(e.Data, &d) != nil || d.Step != step {
			continue
		}
		chunk, err := base64.StdEncoding.DecodeString(d.Bytes)
		if err != nil {
			continue
		}
		if !each(e, d.Stream, chunk) {
			return
		}
	}
}
