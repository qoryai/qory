package secretmask

import (
	"bytes"
	"math/rand"
	"net/url"
	"strings"
	"testing"

	"github.com/qoryai/forager/mask"
)

// replaced is text with each range replaced by its put.
func replaced(text []byte, rs []Range) []byte {
	var out []byte
	from := 0
	for _, r := range rs {
		out = append(append(out, text[from:r.Start]...), r.Put...)
		from = r.End
	}
	return append(out, text[from:]...)
}

// randomPiece is a piece of text for the ranges test: a value of secrets in one of its forms or
// a part of one, a key shape, a query parameter's start, or a few other bytes.
func randomPiece(r *rand.Rand, secrets []string) string {
	pieces := []string{"Bearer  ", "bearer\t", "ghp_", "AKIA", "?token=", "&sig=", "\\u0026token=", "&", "?", "***", "\x1b[0m"}
	switch r.Intn(6) {
	case 0, 1:
		s := secrets[r.Intn(len(secrets))]
		forms := []string{s, url.PathEscape(s), strings.ReplaceAll(s, `"`, `\"`), strings.ReplaceAll(s, "/", `\/`), strings.NewReplacer("<", `\u003c`, ">", `\u003e`, "&", `\u0026`).Replace(s)}
		f := forms[r.Intn(len(forms))]
		if r.Intn(3) == 0 {
			a := r.Intn(len(f))
			f = f[a : a+1+r.Intn(len(f)-a)]
		}
		return f
	case 2:
		return pieces[r.Intn(len(pieces))]
	case 3:
		const token = "ABCDEFGHIJKLMNOPQRSTUVWXYZabc0123456789"
		var b strings.Builder
		for range 10 + r.Intn(50) {
			b.WriteByte(token[r.Intn(len(token))])
		}
		return b.String()
	default:
		const other = "ab/\"<&%\\x .=*"
		var b strings.Builder
		for range 1 + r.Intn(4) {
			b.WriteByte(other[r.Intn(len(other))])
		}
		return b.String()
	}
}

// TestTheRangesAreWhatReplaceReplaces: on random text with values of the list in each form,
// key shapes, query values and proxy passwords, the text with the ranges of each step replaced
// equals the masker's Replace and the Set's, and the ranges are the scan's, not the fallback.
func TestTheRangesAreWhatReplaceReplaces(t *testing.T) {
	r := rand.New(rand.NewSource(7))
	for iter := range 3000 {
		set := New()
		var secrets []string
		for range 1 + r.Intn(3) {
			const chars = "abAB/\"<&%\\x"
			var b strings.Builder
			for range 8 + r.Intn(10) {
				b.WriteByte(chars[r.Intn(len(chars))])
			}
			if len(secrets) > 0 && r.Intn(3) == 0 {
				o := secrets[r.Intn(len(secrets))]
				b.WriteString(o[len(o)-4:])
			}
			secrets = append(secrets, b.String())
			set.Add(b.String())
		}
		if iter%10 == 0 {
			set.Masker().AddProxy("user", "proxy-pass-word")
			secrets = append(secrets, "proxy-pass-word")
		}
		var b strings.Builder
		for b.Len() < 200 {
			b.WriteString(randomPiece(r, secrets))
		}
		text := []byte(b.String())
		known, query := set.Ranges(text)
		out := []byte(set.Masker().Replace(string(text)))
		if got := replaced(text, known); !bytes.Equal(got, out) {
			t.Fatalf("%q: with the known ranges replaced %q, the masker's Replace %q", text, got, out)
		}
		if got, want := replaced(out, query), set.Replace(string(text)); string(got) != want {
			t.Fatalf("%q: with the ranges replaced %q, Replace %q", text, got, want)
		}
		if _, ok := withPuts(text, out, scanRanges(set.Masker().Finds(), shapeFinds, text)); !ok && !bytes.Equal(text, out) {
			t.Fatalf("%q: with the scan's ranges replaced the text differs from the masker's %q", text, out)
		}
	}
}

// TestTheScanFindsTheShapesTheMaskerFinds is texts with a key shape whose alphabet has
// ranges, and with a shape that counts only at a word start, sk-: in each, the scan's ranges
// replaced give the masker's Replace, so the ranges are the scan's, not the fallback. sk- in
// task-runner is no find: the masker leaves that text as it is and the scan finds no range.
// sk- after a space, \n, %3D or \042 is a find.
func TestTheScanFindsTheShapesTheMaskerFinds(t *testing.T) {
	const token = "Ab0_Cd1-Ef2_Gh3-Ij4_Kl5"
	for _, c := range []struct {
		text string
		find bool
	}{
		{"x Bearer  7B2JBY4U05SJZbCOQF1IQCXX91Y3OGW0NLE52HRbBax y", true},
		{"key AKIAABCDEFGHIJKLMNOP end", true},
		{"run task-runner" + token + " now", false},
		{"run sk-" + token + " now", true},
		{`line\nsk-` + token, true},
		{"a=%3Dsk-" + token, true},
		{`say \042sk-` + token, true},
		{"ask-" + token + " sk-" + token, true},
	} {
		m := New().Masker()
		text := []byte(c.text)
		out := []byte(m.Replace(c.text))
		ranges := scanRanges(m.Finds(), shapeFinds, text)
		if !c.find {
			if !bytes.Equal(text, out) || len(ranges) != 0 {
				t.Errorf("%q: the masker made %q and the scan found %v, want the text as it is and no range", text, out, ranges)
			}
			continue
		}
		if bytes.Equal(text, out) {
			t.Errorf("%q: the masker replaces nothing", text)
		}
		if _, ok := withPuts(text, out, ranges); !ok {
			t.Errorf("%q: with the scan's ranges replaced the text differs from the masker's %q", text, out)
		}
	}
}

// TestTheRangesHaveTheAddedShapes is a Set with a key shape that UseShapes adds: Ranges
// gives the key's place in the text, from the scan, not one range from the key to the
// end of the text.
func TestTheRangesHaveTheAddedShapes(t *testing.T) {
	set := New()
	if err := set.UseShapes([]mask.Shape{{Name: "cloud-token", Prefix: "ck_", WordStart: true, Alphabet: "A-Za-z0-9", Min: 20, Max: 64}}); err != nil {
		t.Fatal(err)
	}
	const key = "ck_A1b2C3d4E5f6G7h8I9j0K1l2"
	text := []byte("a " + key + " b")
	known, _ := set.Ranges(text)
	if len(known) != 1 || known[0].Start != 2 || known[0].End != 2+len(key) || string(known[0].Put) != mask.Secret {
		t.Errorf("Ranges = %+v, want the key from 2 to %d", known, 2+len(key))
	}
}
