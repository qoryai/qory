package secretmask

import (
	"bytes"
	"slices"
	"strings"
)

// KeptLine is what a log keeps of buf, a line that went on when more: [Set.Line] of buf, up to
// the cut at keep bytes of buf, with *** for a mask across the cut, then cut at keep bytes. ahead
// is how many bytes past the cut buf has, when more. lost reports that the line lost bytes.
func (s *Set) KeptLine(buf []byte, more bool, keep, ahead int) (out []byte, lost bool) {
	if len(buf) <= keep {
		out = s.Line(buf)
	} else {
		at := keep
		if more {
			// A mask that starts before the cut ends inside buf only when ahead bytes of text
			// follow the cut, in buf masked once, as line strips it: *** is 3 intermediate
			// bytes. No byte counts from the start of a sequence that may end past buf.
			m, src := s.firstMask(buf, true)
			_, kept, open, _ := unescaped(m, true)
			// The masks of the last ahead bytes of buf can change with the bytes after it, and
			// with them the end of a sequence open where they start, or of one that starts in them
			// and that a byte with no match stops.
			b := 0
			for b < len(m) && src[b].lo < len(buf)-ahead {
				b++
			}
			if _, _, o, _ := unescaped(m[:b], false); o < b {
				open = min(open, o)
			} else if _, _, _, d := unescaped(m[b:], false); b+d < open {
				open = b + d
			}
			// left is the offsets in buf of the bytes that the kept text stands for, a put's once.
			// shortcut: a secret with a run of * can match across puts longer in buf than ahead and
			// show its start; count puts by text length when that costs no 64 KiB lines of tokens.
			var left []int
			next := 0
			for _, k := range kept {
				if k < open && m[k] != 0x1b {
					for at := max(src[k].lo, next); at < src[k].hi; at++ {
						left = append(left, at)
					}
				}
				next = max(next, src[k].hi)
			}
			if i, _ := slices.BinarySearch(left, at); len(left)-i < ahead {
				at = 0
				if len(left) >= ahead {
					at = left[len(left)-ahead]
				}
			}
		}
		text, src := s.line(buf, true)
		n := 0
		for n < len(text) && src[n].hi <= at {
			n++
		}
		out, lost = text[:n], true
		if n < len(text) && src[n].lo < at {
			// A * before the *** of the mask would make the line end with more than 3 of them.
			out = append(bytes.TrimRight(out, "*"), Placeholder...)
		}
	}
	if len(out) > keep {
		out, lost = out[:keep], true
	}
	return out, lost
}

// The states of an escape sequence that [unescaped] has seen the start of.
const (
	seqESC    = iota // the ESC byte
	seqCSI           // ESC [ and parameter bytes
	seqInter         // ESC [, parameter bytes and intermediate bytes
	seqString        // ESC and one of ] P X ^ _, and the bytes of the string
)

// unescaped is b without the control sequences of ECMA-48, ESC [ with parameter bytes 0x30-0x3F,
// intermediate bytes 0x20-0x2F and a final byte 0x40-0x7E, and without the string sequences
// ESC ] P X ^ _ to BEL or ESC \, in one pass, as stripping them until none is left. With track,
// kept is the offset in b of each text byte. open is the start of the first open sequence, dead
// of the first a byte stops; else len(b).
func unescaped(b []byte, track bool) (text []byte, kept []int, open, dead int) {
	dead = len(b)
	type seq struct{ at, from, state int }
	// stack has the sequences that started and did not end, inner last; at is where each
	// one's ESC is in text, and from in b.
	var stack []seq
	text = make([]byte, 0, len(b))
	for i, c := range b {
		end := false
		if c == 0x1b {
			stack = append(stack, seq{len(text), i, seqESC})
		} else if n := len(stack); n > 0 {
			top := &stack[n-1]
			switch {
			case top.state == seqString:
				end = c == 0x07
			case top.state == seqESC && c == '\\' && n > 1 && stack[n-2].state == seqString:
				// ESC \ ends the string sequence around it.
				stack, end = stack[:n-1], true
			case top.state == seqESC && c == '[':
				top.state = seqCSI
			case top.state == seqESC && strings.IndexByte("]PX^_", c) >= 0:
				top.state = seqString
			case top.state == seqCSI && 0x30 <= c && c <= 0x3f:
			case top.state != seqESC && 0x20 <= c && c <= 0x2f:
				top.state = seqInter
			case top.state != seqESC && 0x40 <= c && c <= 0x7e:
				end = true
			default:
				// A byte no sequence has there: this sequence and those around it stay.
				if dead == len(b) {
					dead = stack[0].from
				}
				stack = stack[:0]
			}
		}
		if !end {
			text = append(text, c)
			if track {
				kept = append(kept, i)
			}
			continue
		}
		at := stack[len(stack)-1].at
		stack = stack[:len(stack)-1]
		text = text[:at]
		if track {
			kept = kept[:at]
		}
	}
	if len(stack) > 0 {
		return text, kept, stack[0].from, dead
	}
	return text, kept, len(b), dead
}

// span is the bytes of a line, from lo to hi, that a byte of the line's masked text stands for:
// the byte itself, or the bytes that a mask replaced with the put the byte is part of.
type span struct{ lo, hi int }

// Line is b as qory writes it into a step's log or to the status descriptor: masked with s,
// then without escape sequences and masked again, then without the ESC bytes of sequences that
// did not end and masked again. So a value with an escape sequence inside it, which a terminal
// does not show, is masked too.
func (s *Set) Line(b []byte) []byte {
	text, _ := s.line(b, false)
	return text
}

// line is [Set.Line] of b and, with track, the span of b each byte of the text stands for.
func (s *Set) line(b []byte, track bool) ([]byte, []span) {
	text, src := s.firstMask(b, track)
	if next, kept, _, _ := unescaped(text, track); len(next) < len(text) {
		text, src = masks(s, next, picked(src, kept), track)
	}
	if bytes.IndexByte(text, 0x1b) >= 0 {
		var next []byte
		var kept []int
		for i, c := range text {
			if c != 0x1b {
				next, kept = append(next, c), append(kept, i)
			}
		}
		text, src = masks(s, next, picked(src, kept), track)
	}
	return text, src
}

// firstMask is b masked with s, the first step of [Set.line], and with track the spans of the
// masked text.
func (s *Set) firstMask(b []byte, track bool) ([]byte, []span) {
	var src []span
	if track {
		src = make([]span, len(b))
		for i := range src {
			src[i] = span{i, i + 1}
		}
	}
	return masks(s, b, src, track)
}

// picked is the spans of src at the offsets kept, nil when src is.
func picked(src []span, kept []int) []span {
	if src == nil {
		return nil
	}
	out := make([]span, len(kept))
	for i, at := range kept {
		out[i] = src[at]
	}
	return out
}

// masks is text masked with set, as [Set.Replace] masks it, and with track, the
// spans of the masked text, where src has the spans of text: each byte of a put stands for
// what the bytes it replaced stood for.
func masks(set *Set, text []byte, src []span, track bool) ([]byte, []span) {
	if !track {
		return []byte(set.Replace(string(text))), nil
	}
	known, query := set.Ranges(text)
	text, src = replacedSpans(text, src, known)
	return replacedSpans(text, src, query)
}

// replacedSpans is text with each of rs replaced by its put, and the spans of the result.
func replacedSpans(text []byte, src []span, rs []Range) ([]byte, []span) {
	if len(rs) == 0 {
		return text, src
	}
	var out []byte
	var to []span
	from := 0
	for _, r := range rs {
		out, to = append(out, text[from:r.Start]...), append(to, src[from:r.Start]...)
		// An empty range, such as a query value with no byte, stands for none of the line.
		sp := span{0, 0}
		switch {
		case r.End > r.Start:
			sp = span{src[r.Start].lo, src[r.End-1].hi}
		case r.Start < len(src):
			sp = span{src[r.Start].lo, src[r.Start].lo}
		case len(src) > 0:
			sp = span{src[len(src)-1].hi, src[len(src)-1].hi}
		}
		for range r.Put {
			to = append(to, sp)
		}
		out, from = append(out, r.Put...), r.End
	}
	return append(out, text[from:]...), append(to, src[from:]...)
}
