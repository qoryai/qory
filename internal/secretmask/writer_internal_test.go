package secretmask

import (
	"bytes"
	"io"
	"strings"
	"testing"
)

// TestAWriterClearsTheBytesItKeptBack is a writer that keeps back the start of a key, then
// takes a write too long for the array of the bytes kept back: the write needs a new
// array, and the old one holds only zeros after it, so no part of the key stays in
// memory that nothing reads.
func TestAWriterClearsTheBytesItKeptBack(t *testing.T) {
	w := New().Writer(io.Discard)
	if _, err := w.Write([]byte("sent ghp_0123456789")); err != nil {
		t.Fatal(err)
	}
	if len(w.tail) == 0 {
		t.Fatal("the writer kept back nothing of the key's start")
	}
	old := w.tail[:cap(w.tail)]
	// The write is longer than the array, so the bytes kept back and it need a new one.
	if _, err := w.Write([]byte(strings.Repeat(" plain text", cap(old)))); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(old, make([]byte, len(old))) {
		t.Errorf("the array of the bytes kept back still holds %q", old)
	}
}
