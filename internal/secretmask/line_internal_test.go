package secretmask

import (
	"bytes"
	"math/rand"
	"regexp"
	"testing"
)

// sequences matches the escape sequences that [unescaped] removes: a control sequence, and a
// string sequence up to BEL or ESC \.
var sequences = regexp.MustCompile("\x1b\\[[0-?]*[ -/]*[@-~]|\x1b[\\]PX^_][^\x07\x1b]*(?:\x07|\x1b\\\\)")

// stripRounds is b with the matches of pattern removed one round at a time until none is left,
// which [unescaped] does in one pass.
func stripRounds(pattern *regexp.Regexp, b []byte) []byte {
	for {
		next := pattern.ReplaceAll(b, nil)
		if bytes.Equal(next, b) {
			return b
		}
		b = next
	}
}

// TestAStripInOnePassEqualsStrippingUntilNoneIsLeft: on random text of escape bytes, sequence
// bytes and other bytes, the strip in one pass and the strip round by round have the same
// result, and kept is the offset of each byte that stays.
func TestAStripInOnePassEqualsStrippingUntilNoneIsLeft(t *testing.T) {
	const chars = "\x1b\x1b\x1b\x1b[[[0;:?m1 /@~a\x07\\\\]]PX^_\x7f\x01"
	r := rand.New(rand.NewSource(3))
	for range 20000 {
		b := make([]byte, r.Intn(40))
		for i := range b {
			b[i] = chars[r.Intn(len(chars))]
		}
		want := stripRounds(sequences, b)
		got, kept, open, dead := unescaped(b, true)
		if !bytes.Equal(got, want) {
			t.Fatalf("%q: one pass %q, round by round %q", b, got, want)
		}
		if open != len(b) && (open > len(b) || b[open] != 0x1b) || dead != len(b) && (dead > len(b) || b[dead] != 0x1b) {
			t.Fatalf("%q: open at %d, dead at %d", b, open, dead)
		}
		for i, at := range kept {
			if len(kept) != len(got) || b[at] != got[i] || i > 0 && at <= kept[i-1] {
				t.Fatalf("%q: kept %v for %q", b, kept, got)
			}
		}
	}
}
