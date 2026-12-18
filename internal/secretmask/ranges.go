package secretmask

import (
	"bytes"

	"github.com/qoryai/forager/mask"
)

// Range is a piece of a text that [Set.Replace] replaces: the bytes from Start to End become
// Put.
type Range struct {
	Start, End int
	Put        []byte
}

// Ranges is what [Set.Replace] replaces in text, in order, in its two steps: known, the values
// and the key shapes of Forager's masker, in text; and query, the query values, in text with
// known replaced. Text with known replaced is the masker's Replace of text, byte for byte.
func (s *Set) Ranges(text []byte) (known, query []Range) {
	out := text
	if s != nil {
		s.mu.RLock()
		out = []byte(s.m.Replace(string(text)))
		known = knownRanges(s.m, s.shapes, text, out)
		s.mu.RUnlock()
	}
	for _, r := range queryRanges(out) {
		query = append(query, Range{r[0], r[1], []byte(Placeholder)})
	}
	return known, query
}

// knownRanges is the ranges that m, whose key shapes are shapes, replaces in text, from its scan
// done again, with the puts of out, m's Replace of text. If the two differ, as when m changed
// between the scans, one range covers text from the first byte that out changes.
func knownRanges(m *mask.Masker, shapes []shapeFind, text, out []byte) []Range {
	if bytes.Equal(text, out) {
		return nil
	}
	if rs, ok := withPuts(text, out, scanRanges(m.Finds(), shapes, text)); ok {
		return rs
	}
	n := 0
	for n < len(text) && n < len(out) && text[n] == out[n] {
		n++
	}
	return []Range{{n, len(text), out[n:]}}
}

// withPuts is spans, the ranges of text that out replaces, with the put of each from out; ok is
// false when text with those ranges replaced is not out. A put is [mask.Secret] or
// [mask.ProxyPassword], or any text for the last range.
func withPuts(text, out []byte, spans [][2]int) (rs []Range, ok bool) {
	at, from := 0, 0
	for k, sp := range spans {
		if !bytes.HasPrefix(out[at:], text[from:sp[0]]) {
			return nil, false
		}
		at += sp[0] - from
		put := -1
		if k == len(spans)-1 {
			if rest := text[sp[1]:]; len(out)-at >= len(rest) && bytes.HasSuffix(out, rest) {
				put = len(out) - at - len(rest)
			}
		} else {
			next := text[sp[1]:spans[k+1][0]]
			for _, p := range []string{mask.Secret, mask.ProxyPassword} {
				if bytes.HasPrefix(out[at:], []byte(p)) && bytes.HasPrefix(out[at+len(p):], next) {
					put = len(p)
					break
				}
			}
		}
		if put < 0 {
			return nil, false
		}
		rs = append(rs, Range{sp[0], sp[1], out[at : at+put]})
		at, from = at+put, sp[1]
	}
	return rs, len(spans) > 0
}

// shapeFind is a [mask.Shape] as scanRanges looks for it.
type shapeFind struct {
	mask.Shape
	alpha [256]bool
}

// shapeFinds is [mask.Shapes], the shapes of each masker that [mask.New] makes.
var shapeFinds = findsOf(mask.Shapes())

// findsOf is shapes as scanRanges looks for them.
func findsOf(shapes []mask.Shape) []shapeFind {
	var out []shapeFind
	for _, s := range shapes {
		out = append(out, shapeFind{Shape: s, alpha: alphabet(s.Alphabet)})
	}
	return out
}

// alphabet is the characters of a shape's Alphabet, as Forager's masker reads it: a - between
// two characters is the range from the first up to the second, and any other character is
// itself. Forager checked the shapes of [mask.Shapes], and mask.Merge the shapes that
// [Set.UseShapes] adds, so a is never malformed.
func alphabet(a string) (set [256]bool) {
	for i := 0; i < len(a); {
		if i+2 < len(a) && a[i+1] == '-' {
			for b := int(a[i]); b <= int(a[i+2]); b++ {
				set[b] = true
			}
			i += 3
			continue
		}
		set[a[i]] = true
		i++
	}
	return set
}

// maxBefore is how many bytes before a prefix [wordStart] reads: the longest escape, \u and
// four hex digits.
const maxBefore = 6

// wordStart reports whether a prefix after p, the last bytes of the text before it, starts a
// word, as a shape with WordStart requires: p is empty, its last byte is no ASCII letter,
// digit or _, or p ends in an escape: \ and one letter, \ and one to four octal digits, \u and
// four hex digits, \x and two hex digits, or % and two hex digits. Forager's masker reads it
// so.
func wordStart(p []byte) bool {
	n := len(p)
	if n == 0 {
		return true
	}
	c := p[n-1]
	switch {
	case !wordByte(c):
		return true
	case n >= 2 && p[n-2] == '\\' && letterByte(c):
		return true
	case octalEscape(p):
		return true
	case n >= 3 && p[n-3] == '%' && hexDigits(p[n-2:]):
		return true
	case n >= 4 && p[n-4] == '\\' && p[n-3] == 'x' && hexDigits(p[n-2:]):
		return true
	case n >= 6 && p[n-6] == '\\' && p[n-5] == 'u' && hexDigits(p[n-4:]):
		return true
	}
	return false
}

// hexDigits reports whether every byte of b is a hex digit.
func hexDigits(b []byte) bool {
	for _, c := range b {
		if !('0' <= c && c <= '9' || 'a' <= c && c <= 'f' || 'A' <= c && c <= 'F') {
			return false
		}
	}
	return true
}

// octalEscape reports whether p ends in \ and one to four octal digits.
func octalEscape(p []byte) bool {
	n := len(p)
	for k := 1; k <= 4 && k < n; k++ {
		if c := p[n-k]; c < '0' || c > '7' {
			return false
		}
		if p[n-k-1] == '\\' {
			return true
		}
	}
	return false
}

// letterByte reports whether c is an ASCII letter.
func letterByte(c byte) bool { return 'a' <= c && c <= 'z' || 'A' <= c && c <= 'Z' }

// wordByte reports whether c is an ASCII letter, a digit or _.
func wordByte(c byte) bool { return letterByte(c) || '0' <= c && c <= '9' || c == '_' }

// index is the first place in in where the shape's prefix starts, -1 for none.
func (f *shapeFind) index(in []byte) int {
	if !f.AnyCase {
		return bytes.Index(in, []byte(f.Prefix))
	}
	for i := 0; i+len(f.Prefix) <= len(in); i++ {
		if bytes.EqualFold(in[i:i+len(f.Prefix)], []byte(f.Prefix)) {
			return i
		}
	}
	return -1
}

// at is the length of the shape's find at the start of in, 0 for none.
func (f *shapeFind) at(in []byte) int {
	p := len(f.Prefix)
	if len(in) < p || f.AnyCase && !bytes.EqualFold(in[:p], []byte(f.Prefix)) || !f.AnyCase && string(in[:p]) != f.Prefix {
		return 0
	}
	if f.Blank {
		g := 0
		for g < mask.MaxBlank && p+g < len(in) && (in[p+g] == ' ' || in[p+g] == '\t') {
			g++
		}
		if g == 0 || p+g == len(in) {
			return 0
		}
		p += g
	}
	t := 0
	for t < f.Max && p+t < len(in) && f.alpha[in[p+t]] {
		t++
	}
	if t < f.Min {
		return 0
	}
	return p + t
}

// startsAt reports whether a find of the shape may start at j of in: with WordStart, only at
// a [wordStart].
func (f *shapeFind) startsAt(in []byte, j int) bool {
	return !f.WordStart || wordStart(in[max(j-maxBefore, 0):j])
}

// next is the start and the length of the shape's first find at or after from, start -1 for
// none.
func (f *shapeFind) next(in []byte, from int) (start, n int) {
	for from < len(in) {
		j := f.index(in[from:])
		if j < 0 {
			break
		}
		j += from
		if n := f.at(in[j:]); n > 0 && f.startsAt(in, j) {
			return j, n
		}
		from = j + 1
	}
	return -1, 0
}

// indexFrom is the index in b of f at or after from, or -1 when there is none.
func indexFrom(b []byte, from int, f []byte) int {
	if j := bytes.Index(b[from:], f); j >= 0 {
		return from + j
	}
	return -1
}

// scanRanges is the ranges that a masker with the finds and the key shapes shapes replaces in
// in, as its scan with final set finds them: the first find, the longest of those at one place,
// widened over every find that starts inside it.
func scanRanges(finds [][]byte, shapes []shapeFind, in []byte) [][2]int {
	var out [][2]int
	at := make([]int, len(finds))
	for k := range finds {
		at[k] = indexFrom(in, 0, finds[k])
	}
	sat, slen := make([]int, len(shapes)), make([]int, len(shapes))
	for k := range shapes {
		sat[k], slen[k] = shapes[k].next(in, 0)
	}
	for i := 0; ; {
		start, n := -1, 0
		for k := range finds {
			if at[k] >= 0 && at[k] < i {
				at[k] = indexFrom(in, i, finds[k])
			}
			if at[k] >= 0 && (start < 0 || at[k] < start || at[k] == start && len(finds[k]) > n) {
				start, n = at[k], len(finds[k])
			}
		}
		for k := range shapes {
			if sat[k] >= 0 && sat[k] < i {
				sat[k], slen[k] = shapes[k].next(in, i)
			}
			if sat[k] >= 0 && (start < 0 || sat[k] < start || sat[k] == start && slen[k] > n) {
				start, n = sat[k], slen[k]
			}
		}
		if start < 0 {
			return out
		}
		i = widen(finds, shapes, in, start, start+n)
		out = append(out, [2]int{start, i})
	}
}

// widen is the end of the range from start to end once every find that starts inside it, at
// start or after it, extends it to its end, until none does.
func widen(finds [][]byte, shapes []shapeFind, in []byte, start, end int) int {
	next := make([]int, len(finds))
	snext := make([]int, len(shapes))
	for k := range next {
		next[k] = start
	}
	for k := range snext {
		snext[k] = start
	}
	for grown := true; grown; {
		grown = false
		for k, f := range finds {
			n := len(f)
			for {
				limit := min(len(in), end+n-1)
				if next[k]+n > limit {
					break
				}
				j := bytes.Index(in[next[k]:limit], f)
				if j < 0 {
					next[k] = limit - n + 1
					break
				}
				j += next[k]
				next[k] = j + 1
				if j+n > end {
					end, grown = j+n, true
				}
			}
		}
		for k := range shapes {
			sh := &shapes[k]
			n := len(sh.Prefix)
			for {
				limit := min(len(in), end+n-1)
				if snext[k]+n > limit {
					break
				}
				j := sh.index(in[snext[k]:limit])
				if j < 0 {
					snext[k] = limit - n + 1
					break
				}
				j += snext[k]
				snext[k] = j + 1
				if !sh.startsAt(in, j) {
					continue
				}
				if f := sh.at(in[j:]); f > 0 && j+f > end {
					end, grown = j+f, true
				}
			}
		}
	}
	return end
}
