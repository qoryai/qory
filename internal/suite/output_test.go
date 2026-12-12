package suite

import (
	"encoding/base64"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// logLine is a dev.qory.run.log line of the step step with text as its output.
func logLine(step int, text string) string { return streamLine(step, "stdout", text) }

// streamLine is a dev.qory.run.log line of the step step on the stream stream.
func streamLine(step int, stream, text string) string {
	return fmt.Sprintf(`{"type":"dev.qory.run.log","sequence":"1","data":{"stream":%q,"bytes":%q,"step":%d}}`,
		stream, base64.StdEncoding.EncodeToString([]byte(text)), step)
}

func writeEventsFile(t *testing.T, lines ...string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "events.jsonl")
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestReadOutputJoinsTheChunksOfTheStep(t *testing.T) {
	path := writeEventsFile(t,
		logLine(1, "other step\n"),
		`{"type":"dev.qory.run.log","sequence":"2","data":{"stream":"stdout","bytes":"c2Vzc2lvbgo="}}`,
		logLine(2, "first\nsec"),
		`{"type":"dev.qory.run.egress","sequence":"3","data":{"step":2}}`,
		logLine(2, "ond\n"),
		`{"type":"dev.qory.run.log","sequence":"4","data":{"step":2,"bytes":"!not base64"}}`,
	)
	if got := string(ReadOutput(path, 2)); got != "first\nsecond\n" {
		t.Errorf("ReadOutput = %q, want the two chunks of step 2", got)
	}
}

func TestReadOutputKeepsTheLastBytesOfALongOutput(t *testing.T) {
	var lines []string
	for i := 0; i < 5; i++ {
		lines = append(lines, logLine(2, strings.Repeat(string(rune('a'+i)), MaxOutputBytes-1)+"\n"))
	}
	got := ReadOutput(writeEventsFile(t, lines...), 2)
	if len(got) != MaxOutputBytes || got[0] != 'e' || got[len(got)-1] != '\n' {
		t.Errorf("ReadOutput has %d bytes, want the %d bytes of the last chunk", len(got), MaxOutputBytes)
	}
}

func TestReadOutputStartsAtALineWhenTheCapCutsALine(t *testing.T) {
	// The cap cuts inside the line of c, in the middle of the read and at its end.
	var lines []string
	for _, text := range []string{"a\n", strings.Repeat("b", MaxOutputBytes) + "\n", strings.Repeat("c", MaxOutputBytes) + "\n", "d\n", "e\n"} {
		lines = append(lines, logLine(2, text))
	}
	if got := string(ReadOutput(writeEventsFile(t, lines...), 2)); got != "d\ne\n" {
		t.Errorf("ReadOutput = %q, want the lines after the cut line", got[max(0, len(got)-10):])
	}
	// A line that is cut in the middle of the read goes on in the next chunk.
	long := logLine(2, strings.Repeat("x", 3*MaxOutputBytes))
	if got := string(ReadOutput(writeEventsFile(t, long, logLine(2, "end of the line\nlast\n")), 2)); got != "last\n" {
		t.Errorf("ReadOutput = %q, want the line after the one that the cap cut", got)
	}
	// One line of more than the cap has no line break to start at.
	if got := string(ReadOutput(writeEventsFile(t, logLine(2, strings.Repeat("x", 3*MaxOutputBytes))), 2)); got != NoTextLine {
		t.Errorf("ReadOutput of one long line = %q, want %q", got, NoTextLine)
	}
}

func TestReadOutputOfNothingIsNil(t *testing.T) {
	path := writeEventsFile(t, logLine(3, "x"))
	for name, got := range map[string][]byte{
		"a step with no output": ReadOutput(path, 2),
		"step 0":                ReadOutput(path, 0),
		"a missing file":        ReadOutput(filepath.Join(t.TempDir(), "none"), 2),
	} {
		if got != nil {
			t.Errorf("%s: ReadOutput = %q, want nil", name, got)
		}
	}
}

// TestReadHeadIsTheFirstLineOfTheStepsStandardOutput is a marker that is split over two
// chunks and has a CR LF line end, with a forged marker later in the output, on standard
// error before it, and in another step: the first line of stdout of the step counts.
func TestReadHeadIsTheFirstLineOfTheStepsStandardOutput(t *testing.T) {
	const real = "0123456789abcdef0123456789abcdef01234567"
	const forged = "89abcdef0123456789abcdef0123456789abcdef"
	path := writeEventsFile(t,
		logLine(1, HeadMarker+forged+"\n"),
		streamLine(2, "stderr", HeadMarker+forged+"\n"),
		logLine(2, HeadMarker+real[:10]),
		streamLine(2, "stderr", HeadMarker+forged+"\n"),
		logLine(2, real[10:]+"\r\nmake test\n"+HeadMarker+forged+"\n"),
	)
	if got := ReadHead(path, 2); got != real {
		t.Errorf("ReadHead = %q, want the marker on the first line of stdout of step 2, %q", got, real)
	}
}

// TestReadHeadOfNoMarkerLineIsEmpty is each output with no marker as its first line of
// standard output: a marker on standard error only, after another line of stdout, after an
// empty line, with a short commit, with no line end, past the longest first line, and in
// another step or a missing file.
func TestReadHeadOfNoMarkerLineIsEmpty(t *testing.T) {
	const commit = "0123456789abcdef0123456789abcdef01234567"
	marker := HeadMarker + commit + "\n"
	for name, path := range map[string]string{
		"no output":                writeEventsFile(t, logLine(3, marker)),
		"a marker on stderr":       writeEventsFile(t, streamLine(2, "stderr", marker)),
		"a marker on a terminal":   writeEventsFile(t, streamLine(2, "terminal", marker)),
		"a marker on stderr first": writeEventsFile(t, streamLine(2, "stderr", marker), logLine(2, "make test\n"+marker)),
		"a marker on line 2":       writeEventsFile(t, logLine(2, "warning\n"+marker)),
		"a marker on line 2 of 2":  writeEventsFile(t, logLine(2, "warning\n"), logLine(2, marker)),
		"an empty first line":      writeEventsFile(t, logLine(2, "\n"+marker)),
		"a marker after a space":   writeEventsFile(t, logLine(2, " "+marker)),
		"a short commit":           writeEventsFile(t, logLine(2, HeadMarker+commit[:39]+"\n"+marker)),
		"no line break":            writeEventsFile(t, logLine(2, HeadMarker+commit)),
		"a first line past 16K":    writeEventsFile(t, logLine(2, strings.Repeat("x", maxHeadScan)+"\n"), logLine(2, marker)),
		"a missing file":           filepath.Join(t.TempDir(), "none"),
	} {
		if got := ReadHead(path, 2); got != "" {
			t.Errorf("%s: ReadHead = %q, want none", name, got)
		}
	}
	if got := ReadHead(writeEventsFile(t, logLine(2, marker)), 0); got != "" {
		t.Errorf("step 0: ReadHead = %q, want none", got)
	}
}

// TestHeadTimeIsWhenTheMarkerLineWasRecorded reads the time of the marker line: the first
// event of the step's standard output, when it is the marker with a full commit id. It is
// the zero time when the first line of standard output is something else, when the marker
// is on stderr alone, when the event has no time, and for a step with no output.
func TestHeadTimeIsWhenTheMarkerLineWasRecorded(t *testing.T) {
	const id = "1212121212121212121212121212121212121212"
	log := func(step int, when, stream, text string) string {
		at := ""
		if when != "" {
			at = `"time":"` + when + `",`
		}
		return fmt.Sprintf(`{"type":"dev.qory.run.log",%s"data":{"stream":%q,"bytes":%q,"step":%d}}`, at, stream, base64.StdEncoding.EncodeToString([]byte(text)), step)
	}
	marker := HeadMarker + id + "\n"
	file := writeEventsFile(t,
		log(2, "2026-01-02T03:04:00Z", "stderr", "Cloning\n"),
		log(2, "2026-01-02T03:04:05.250Z", "stdout", marker+"output\n"),
		log(2, "2026-01-02T03:09:00Z", "stdout", marker),
		log(3, "2026-01-02T03:04:05Z", "stdout", "hello\n"),
		log(3, "2026-01-02T03:04:06Z", "stdout", marker),
		log(4, "2026-01-02T03:04:05Z", "stderr", marker),
		log(5, "", "stdout", marker),
		log(6, "2026-01-02T03:04:05Z", "stdout", HeadMarker+"main\n"),
	)
	want := time.Date(2026, 1, 2, 3, 4, 5, 250_000_000, time.UTC)
	if got := HeadTime(file, 2); !got.Equal(want) {
		t.Errorf("step 2: the marker was recorded at %v, want %v", got, want)
	}
	for _, step := range []int{3, 4, 5, 6, 7} {
		if got := HeadTime(file, step); !got.IsZero() {
			t.Errorf("step %d: the marker was recorded at %v, want no time", step, got)
		}
	}
	if got := HeadTime(file+".none", 2); !got.IsZero() {
		t.Errorf("a missing file: %v, want no time", got)
	}
}

// TestReadHeadsStopsAtTheFirstLineThatIsNotTheExpectedMarker: a line that is not the marker
// of the suite at its place ends the read, so a later marker line, which a suite's command can
// print, gives no Head; a marker of another name at a folder's place is no marker either.
func TestReadHeadsStopsAtTheFirstLineThatIsNotTheExpectedMarker(t *testing.T) {
	const dot, web = "0123456789abcdef0123456789abcdef01234567", "89abcdef0123456789abcdef0123456789abcdef"
	names := []string{"web-1", "api-2"}
	for _, c := range []struct {
		name, out string
		want      []Head
	}{
		{"all lines", HeadMarker + dot + "\n" + HeadMarker + web + " web-1\n" + HeadMarker + "skipped api-2\nout\n",
			[]Head{{Commit: dot}, {Commit: web}, {Skipped: true}}},
		{"a line between", HeadMarker + dot + "\nnoise\n" + HeadMarker + web + " web-1\n" + HeadMarker + web + " api-2\n",
			[]Head{{Commit: dot}, {}, {}}},
		{"names out of order", HeadMarker + dot + "\n" + HeadMarker + web + " api-2\n" + HeadMarker + web + " web-1\n",
			[]Head{{Commit: dot}, {}, {}}},
		{"a folder's line first", HeadMarker + web + " web-1\n", []Head{{}, {}, {}}},
		{"no line end", HeadMarker + dot + "\n" + HeadMarker + web + " web-1", []Head{{Commit: dot}, {}, {}}},
	} {
		t.Run(c.name, func(t *testing.T) {
			got := ReadHeads(writeEventsFile(t, logLine(2, c.out)), 2, names)
			if len(got) != len(c.want) {
				t.Fatalf("ReadHeads = %+v", got)
			}
			for i := range got {
				if got[i] != c.want[i] {
					t.Errorf("ReadHeads = %+v, want %+v", got, c.want)
					break
				}
			}
		})
	}
}

// TestReadOutputsSplitsTheOutputAtEachSuitesMarkerLine: each suite's output runs from its
// marker line to the next one; standard error goes with the suite it follows, and a long line
// is no marker.
func TestReadOutputsSplitsTheOutputAtEachSuitesMarkerLine(t *testing.T) {
	const dot, web = "0123456789abcdef0123456789abcdef01234567", "89abcdef0123456789abcdef0123456789abcdef"
	long := strings.Repeat("x", 2000) + " " + HeadMarker + web + " web-1"
	events := writeEventsFile(t,
		logLine(2, HeadMarker+dot+"\n"+HeadMarker+web+" web-1\n"+HeadMarker+dot+"\ndot out\n"),
		streamLine(2, "stderr", "dot err\n"),
		logLine(2, long+"\n"+HeadMarker+web+" web"),
		logLine(2, "-1\nweb out\n"),
		streamLine(2, "stderr", "web err\n"),
		logLine(2, "qory-suite-head "+web+" other\n"))
	got := ReadOutputs(events, 2, []string{"web-1"})
	if d := string(got["."]); !strings.HasSuffix(d, HeadMarker+dot+"\ndot out\ndot err\n"+long+"\n") {
		t.Errorf("the working folder's output = %q", d)
	}
	// The folder's line among the first lines goes with the folder too.
	if w := string(got["web-1"]); w != HeadMarker+web+" web-1\n"+HeadMarker+web+" web-1\nweb out\nweb err\nqory-suite-head "+web+" other\n" {
		t.Errorf("the folder's output = %q", w)
	}
}
