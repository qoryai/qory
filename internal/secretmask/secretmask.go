// Package secretmask replaces the secret values of a run with *** in what qory prints, as
// GitHub Actions masks a workflow's secrets.
//
// A [Set] is the list of a run's known values. [Set.Add] adds a value, also each line of a
// value that has several, [Set.AddVariable] adds a variable's value the same way, and
// [Set.AddQuery] adds the query values of a URL. Forager's mask package does the
// matching, with one [mask.Masker] per Set: each value is replaced as it is,
// percent-encoded and JSON-escaped, with ***, and so is each key shape of
// [mask.Shapes], and each key shape that [Set.UseShapes] adds. A value shorter than
// [MinLength] is left out, since it would also replace ordinary text. [Set.Masker] is
// that masker, which qory run gives Forager's session of the run, so the run's record
// and events are masked with the same values and key shapes.
//
// A Set also replaces the value of each URL query parameter whose name is one of
// [QueryNames], its ASCII letters in any case, since a signed URL, such as a registry's signed blob
// URL, is not one of the run's values.
//
// [Set.Writer] masks a stream, a value split across two writes included; [Set.Replace]
// masks a whole text, such as a line or an error. [Default] is the Set of this process:
// qory run adds its values to it at the start, and the main package masks the last error
// line with it.
package secretmask

import (
	"bytes"
	"errors"
	"io"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/qoryai/forager/mask"
)

// Placeholder is what replaces a value.
const Placeholder = "***"

// MinLength is the length, in bytes, under which a value is not masked.
const MinLength = 8

// Limits of the list: the most values, and the longest value, that qory adds with
// [Set.Add] and [Set.AddVariable]. Such a value past them is not added and not masked: a
// value longer than MaxValueLength, and every value once the list has MaxValues. The
// values Forager adds to the same masker, the server's variables and session secrets, are
// masked up to 16384 bytes.
const (
	// MaxValues is the most values the list contains.
	MaxValues = 1024
	// MaxValueLength is the longest value, in bytes, that the list contains.
	MaxValueLength = 4096
)

// QueryNames are the names of the URL query parameters whose values a Set replaces in
// any text, their ASCII letters in any case.
var QueryNames = []string{"X-Amz-Signature", "X-Amz-Security-Token", "Signature", "sig", "token", "access_token"}

// Set is a run's list of known secret values. The zero Set is not usable; [New] makes
// one. A nil Set masks only the query parameters of [QueryNames]. A Set is safe for
// concurrent use, Add included.
type Set struct {
	// mu guards m, shapes, added, values and handed, and orders an Add after a scan that
	// started before it.
	mu sync.RWMutex
	m  *mask.Masker
	// shapes are the key shapes of m, as [Set.Ranges] looks for them, and added the
	// list of [Set.UseShapes] that made m, nil for the default shapes alone.
	shapes []shapeFind
	added  []mask.Shape
	values []value
	// handed is set once [Set.Masker] returned m: [Set.UseShapes] would leave out the
	// values that the masker's user adds to it.
	handed bool
}

// value is a value of the list. names are the variables that had it, and nil once the value
// was added as a secret.
type value struct {
	text  []byte
	names []string
}

// addTo adds v to m, as a secret or as the value of each of its variables.
func (v value) addTo(m *mask.Masker) error {
	if v.names == nil {
		return m.AddSecret(v.text)
	}
	for _, name := range v.names {
		if err := m.AddVariable(name, v.text); err != nil {
			return err
		}
	}
	return nil
}

// New returns an empty Set.
func New() *Set { return &Set{m: mask.New(), shapes: shapeFinds} }

// process is the Set that [Default] returns.
var process atomic.Pointer[Set]

func init() { process.Store(New()) }

// Default returns the Set of this process. qory runs one command per process, so the
// values that qory run adds are the run's, and the main package reaches them for the
// last error line.
func Default() *Set { return process.Load() }

// SetDefault makes s the Set that [Default] returns and returns the Set it replaces. A
// test uses it to start from an empty Set and to put the old one back.
func SetDefault(s *Set) *Set { return process.Swap(s) }

// Add adds value to the list, and each line of value, without the spaces around it,
// since a program often prints a key file or a certificate line by line. A value or a
// line shorter than [MinLength] bytes is left out.
func (s *Set) Add(value string) { s.addLines(value, nil) }

// AddVariable adds the value of the variable name as [Set.Add] adds a value, and masks it
// alike. [Set.KeyKind] finds it only when the name tells of a key, see
// [mask.Masker.AddVariable], or when the list has the value as a secret too.
func (s *Set) AddVariable(name, value string) { s.addLines(value, []string{name}) }

// addLines adds text and each of its lines, with the variables names, nil for a secret.
func (s *Set) addLines(text string, names []string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.add(text, names)
	if strings.ContainsAny(text, "\r\n") {
		for _, line := range strings.FieldsFunc(text, func(r rune) bool { return r == '\n' || r == '\r' }) {
			s.add(strings.TrimSpace(line), names)
		}
	}
}

// add adds text in each form, with the variables names, nil for a secret, unless it is
// shorter than [MinLength] or longer than [MaxValueLength], or the list has [MaxValues]
// other values. A text that the list has already stays or becomes a secret when either is
// one. The caller has taken the write lock.
func (s *Set) add(text string, names []string) {
	if len(text) < MinLength || len(text) > MaxValueLength {
		return
	}
	i := slices.IndexFunc(s.values, func(v value) bool { return string(v.text) == text })
	switch {
	case i >= 0 && (names == nil || s.values[i].names == nil):
		s.values[i].names = nil
	case i >= 0:
		s.values[i].names = slices.Concat(s.values[i].names, names)
	case len(s.values) == MaxValues:
		return
	default:
		i = len(s.values)
		s.values = append(s.values, value{text: []byte(text), names: names})
	}
	s.values[i].addTo(s.m)
}

// Masker returns the Set's masker, for OpenSpec.Masker of Forager's session. Forager adds
// the server's variables and the passwords of the run's forwarders to it, so qory's
// writers mask those too. A nil Set has none.
func (s *Set) Masker() *mask.Masker {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.handed = true
	return s.m
}

// UseShapes makes s replace each match of added, the key shapes that a deployment adds
// to the default ones, besides the default ones: s gets a masker from [mask.NewWith]
// with the list [mask.Merge] returns, with every value s has. A [Writer] made before
// masks with that masker from its next write or Flush on, the bytes it kept back
// included. Empty added, or the list of the call before, changes nothing; another list
// replaces the shapes of the call before. UseShapes returns Merge's error, and an error
// when the list changes once [Set.Masker] returned the masker, since a value added to
// that masker directly would not be in the new one: call UseShapes first.
func (s *Set) UseShapes(added []mask.Shape) error {
	if len(added) == 0 {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if slices.Equal(added, s.added) {
		return nil
	}
	if s.handed {
		return errors.New("add the key shapes to the mask list before its masker is handed out")
	}
	shapes, err := mask.Merge(added)
	if err != nil {
		return err
	}
	m := mask.NewWith(shapes)
	for _, v := range s.values {
		if err := v.addTo(m); err != nil {
			return err
		}
	}
	s.m, s.shapes, s.added = m, findsOf(shapes), slices.Clone(added)
	return nil
}

// AddQuery adds the value of each query parameter of rawURL, as [Set.Add] adds a value,
// both as the URL contains it and decoded. A URL that does not parse adds nothing.
func (s *Set) AddQuery(rawURL string) {
	u, err := url.Parse(rawURL)
	if err != nil || u.RawQuery == "" {
		return
	}
	for _, pair := range strings.Split(u.RawQuery, "&") {
		_, raw, ok := strings.Cut(pair, "=")
		if !ok {
			continue
		}
		s.Add(raw)
		if decoded, err := url.QueryUnescape(raw); err == nil && decoded != raw {
			s.Add(decoded)
		}
	}
}

// AddURLPassword adds the password of rawURL, such as a proxy URL
// http://qory:<password>@127.0.0.1:3128, as [Set.Add] adds a value. A URL that does not
// parse, or has no password, adds nothing.
func (s *Set) AddURLPassword(rawURL string) {
	u, err := url.Parse(rawURL)
	if err != nil || u.User == nil {
		return
	}
	if password, ok := u.User.Password(); ok {
		s.Add(password)
	}
}

// Values returns the list: the values in the order they were added, within the limits
// [MaxValues] and [MaxValueLength].
func (s *Set) Values() []string {
	if s == nil {
		return nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]string, 0, len(s.values))
	for _, v := range s.values {
		out = append(out, string(v.text))
	}
	return out
}

// Replace returns text with each known value, and the value of each query parameter of
// [QueryNames], replaced with [Placeholder]. A nil Set replaces only the query values.
func (s *Set) Replace(text string) string {
	if s != nil {
		s.mu.RLock()
		text = s.m.Replace(text)
		s.mu.RUnlock()
	}
	out, _, _ := maskQuery(nil, []byte(text), true)
	return string(out)
}

// Writer returns a writer that writes to w what is written to it, masked as
// [Set.Replace] masks it. A value added to s after the writer is made is masked from the
// next write on, and so are key shapes that [Set.UseShapes] adds. Call [Writer.Flush]
// when the stream ends.
func (s *Set) Writer(w io.Writer) *Writer {
	m := s
	if m == nil {
		m = New()
	}
	mw := &Writer{set: m, w: w}
	mw.query.w = &mw.out
	return mw
}

// Writer masks a stream for a [Set]. It keeps back the end of each write that a value or
// the start of a query parameter could begin in, and writes it with the next write or on
// Flush. It masks each write into a buffer under the Set's read lock and writes the
// buffer to w after it releases that lock, so a slow w delays no [Set.Add], and w may
// call the Set. It is safe for concurrent writes, which reach w in the order they were
// masked.
//
// It scans with [mask.Masker.Scan] of the Set's masker at each write, and keeps the
// bytes it keeps back as they were written. So when [Set.UseShapes] gives the Set
// another masker, which has every value of the one before, a value or a key that those
// bytes start is masked whole. Unlike a [mask.Writer], it keeps those bytes after
// [mask.Masker.Clear]: qory clears no Set's masker.
type Writer struct {
	set *Set
	w   io.Writer
	// mu orders the writes: a write is masked and written to w before the next starts.
	mu sync.Mutex
	// tail is the end of the stream kept back, as it was written, and covered how many
	// of its first bytes a put written before stands for, as [mask.Masker.Scan] has them.
	tail    []byte
	covered int
	// before and nbefore are the last bytes of the stream right before tail, at most
	// [maxBefore], none at its start and after a Flush: a key shape with WordStart reads
	// them.
	before  [maxBefore]byte
	nbefore int
	query   queryWriter
	// out is what the masking of one write produced, for w.
	out bytes.Buffer
}

// Write writes b, masked, keeping back the end in which a value could start.
func (w *Writer) Write(b []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.set.mu.RLock()
	err := w.scan(b, false)
	w.set.mu.RUnlock()
	if err == nil {
		err = w.drain()
	}
	if err != nil {
		return 0, err
	}
	return len(b), nil
}

// Flush writes the bytes kept back: the stream is over.
func (w *Writer) Flush() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	var err error
	if len(w.tail) > 0 {
		w.set.mu.RLock()
		err = w.scan(nil, true)
		w.set.mu.RUnlock()
	}
	clear(w.before[:])
	w.nbefore = 0
	w.query.flush()
	if derr := w.drain(); err == nil {
		err = derr
	}
	return err
}

// scan writes the bytes kept back and b, masked with the Set's masker, to query, and
// keeps back again the end a value or a key shape could start in, unless final. The
// caller holds mu and the Set's read lock.
func (w *Writer) scan(b []byte, final bool) error {
	tail := w.tail
	buf := append(tail, b...)
	out, rest, kept := w.set.m.Scan(nil, buf, w.covered, w.before[:w.nbefore], final)
	w.before, w.nbefore = lastBytes(w.before[:w.nbefore], buf[:rest])
	w.tail, w.covered = nil, kept
	if rest < len(buf) {
		w.tail = append([]byte(nil), buf[rest:]...)
	}
	// When the append took a new array, the bytes kept back are still in the old one,
	// which Forager's mask package clears too.
	clear(buf)
	clear(tail)
	defer clear(out)
	if len(out) == 0 {
		return nil
	}
	_, err := w.query.Write(out)
	return err
}

// lastBytes is the last bytes, at most [maxBefore], of before and then b, and how many,
// as Forager's mask package keeps them.
func lastBytes(before, b []byte) (out [maxBefore]byte, n int) {
	if len(b) >= maxBefore {
		return out, copy(out[:], b[len(b)-maxBefore:])
	}
	keep := min(len(before), maxBefore-len(b))
	n = copy(out[:], before[len(before)-keep:])
	return out, n + copy(out[n:], b)
}

// Terminal is w's terminal, so qory's ui on the writer colours its text as it would on
// w: the masking leaves a colour's escape sequence as it is.
func (w *Writer) Terminal() io.Writer {
	if term, ok := w.w.(interface{ Terminal() io.Writer }); ok {
		return term.Terminal()
	}
	return w.w
}

// drain writes the masked bytes in out to w. The caller holds mu.
func (w *Writer) drain() error {
	if w.out.Len() == 0 {
		return nil
	}
	_, err := w.w.Write(w.out.Bytes())
	w.out.Reset()
	return err
}

// queryOpen matches the start of a query parameter whose value is masked, up to its =,
// in a text in lower case: a ?, a &, or a & as JSON escapes it, then one of [QueryNames].
var queryOpen = regexp.MustCompile(`(?:\?|&|\\u0026)(?:x-amz-signature|x-amz-security-token|signature|sig|token|access_token)=`)

// jsonAmp is a & as JSON escapes it.
const jsonAmp = "\\u0026"

// queryOpeners are the texts queryOpen matches, for the end of a write that could be the
// start of one.
var queryOpeners = func() []string {
	var out []string
	for _, sep := range []string{"?", "&", jsonAmp} {
		for _, name := range QueryNames {
			out = append(out, sep+strings.ToLower(name)+"=")
		}
	}
	return out
}()

// longestOpener is the length of the longest of queryOpeners.
var longestOpener = func() int {
	n := 0
	for _, o := range queryOpeners {
		n = max(n, len(o))
	}
	return n
}()

// valueByte reports whether c can be part of a query value: any byte but a space, a
// control character, and the characters that end a value in a URL, in JSON, in HTML or
// in a shell line.
func valueByte(c byte) bool {
	if c <= ' ' || c == 0x7f {
		return false
	}
	return !strings.ContainsRune("&#\"'<>\\`,;()[]{}", rune(c))
}

// lowerASCII is b with the ASCII letters in lower case and every other byte as it is,
// so each byte stays at its place, as in Forager's mask package. Only ASCII letters
// fold: a parameter name with another letter that folds to one of them, such as the
// Kelvin sign, is not matched, in a whole text and across writes alike.
func lowerASCII(b []byte) []byte {
	out := make([]byte, len(b))
	for i, c := range b {
		if 'A' <= c && c <= 'Z' {
			c += 'a' - 'A'
		}
		out[i] = c
	}
	return out
}

// maskQuery appends b to dst with the value of each query parameter of [QueryNames]
// replaced with [Placeholder]. Unless final, it keeps back the end of b that could be the
// start of such a parameter, before its =; hold is where those bytes start in b. open
// reports that b ends inside a value: the value's next bytes, at the start of the next
// write, are not written.
func maskQuery(dst, b []byte, final bool) (out []byte, hold int, open bool) {
	i := 0
	for _, r := range queryRanges(b) {
		dst = append(append(dst, b[i:r[0]]...), Placeholder...)
		i = r[1]
		if i == len(b) {
			return dst, len(b), !final
		}
	}
	hold = len(b)
	if !final {
		lower := lowerASCII(b)
		for s := max(i, len(b)-longestOpener+1); s < len(b); s++ {
			if startsOpener(lower[s:]) {
				hold = s
				break
			}
		}
	}
	return append(dst, b[i:hold]...), hold, false
}

// queryRanges is where the value of each query parameter of [QueryNames] is in b, from the
// byte after its = to the end of the value, in order.
func queryRanges(b []byte) [][2]int {
	var out [][2]int
	i := 0
	for _, loc := range queryOpen.FindAllIndex(lowerASCII(b), -1) {
		if loc[0] < i {
			continue
		}
		i = loc[1]
		for i < len(b) && valueByte(b[i]) {
			i++
		}
		out = append(out, [2]int{loc[1], i})
	}
	return out
}

// startsOpener reports whether one of queryOpeners starts with b, b in lower case.
func startsOpener(b []byte) bool {
	for _, o := range queryOpeners {
		if strings.HasPrefix(o, string(b)) {
			return true
		}
	}
	return false
}

// queryWriter writes to w with the value of each query parameter of [QueryNames]
// replaced, across writes. Its [Writer] orders the calls.
type queryWriter struct {
	w io.Writer
	// tail is the end of the last write that could start a parameter.
	tail []byte
	// open is set when the last write ended inside a value: the next write's first
	// value bytes are the rest of it.
	open bool
}

// Write writes b with each value replaced, keeping back the end that could start a
// parameter.
func (q *queryWriter) Write(b []byte) (int, error) {
	buf := append(q.tail, b...)
	if q.open {
		i := 0
		for i < len(buf) && valueByte(buf[i]) {
			i++
		}
		if i == len(buf) {
			// The whole write is more of the value.
			q.tail = nil
			return len(b), nil
		}
		buf = buf[i:]
		q.open = false
	}
	out, hold, open := maskQuery(nil, buf, false)
	q.tail = append([]byte(nil), buf[hold:]...)
	q.open = open
	if len(out) == 0 {
		return len(b), nil
	}
	if _, err := q.w.Write(out); err != nil {
		return 0, err
	}
	return len(b), nil
}

// flush writes the bytes kept back, which start no parameter, to w, a buffer: the
// stream is over.
func (q *queryWriter) flush() {
	q.open = false
	if len(q.tail) > 0 {
		q.w.Write(q.tail)
		q.tail = nil
	}
}

// The kinds of key that [Set.KeyKind] returns besides the names of the key shapes.
const (
	// KindPrivateKey is a PEM private key, by its first line.
	KindPrivateKey = "private key"
	// KindRunSecret is one of the Set's values, but for those of variables whose names do
	// not tell of a key.
	KindRunSecret = "secret of this run"
)

// privateKey is the first line of a PEM private key, as the harness's scan has it.
var privateKey = regexp.MustCompile(`-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----`)

// shapeMasker is a masker of one shape of [mask.Shapes], with the shape's kind of key.
type shapeMasker struct {
	name string
	m    *mask.Masker
}

// shapeKinds is the kind of key of each shape of [mask.Shapes] by its name, in words a person
// knows. A shape that is not here has its name as its kind.
var shapeKinds = map[string]string{
	"anthropic-key":                             "Anthropic key",
	"github-personal-access-token":              "GitHub token",
	"github-app-installation-token":             "GitHub token",
	"github-oauth-token":                        "GitHub token",
	"github-user-to-server-token":               "GitHub token",
	"github-refresh-token":                      "GitHub token",
	"github-fine-grained-personal-access-token": "GitHub token",
	"aws-access-key-id":                         "AWS access key id",
	"aws-temporary-access-key-id":               "AWS access key id",
	"http-bearer-token":                         "bearer token",
	"openai-project-key":                        "OpenAI key",
	"openai-service-account-key":                "OpenAI key",
	"openai-admin-key":                          "OpenAI key",
	"google-api-key":                            "Google API key",
	"gitlab-personal-access-token":              "GitLab token",
	"slack-xoxa-token":                          "Slack token",
	"slack-xoxb-token":                          "Slack token",
	"slack-xoxp-token":                          "Slack token",
	"slack-xoxr-token":                          "Slack token",
	"slack-xoxs-token":                          "Slack token",
	"sk-api-key":                                "API key",
}

// shapeMaskers is a masker for each shape of [mask.Shapes], in their order, with the shape's
// kind of key.
var shapeMaskers = sync.OnceValue(func() []shapeMasker {
	var out []shapeMasker
	for _, s := range mask.Shapes() {
		kind, ok := shapeKinds[s.Name]
		if !ok {
			kind = s.Name
		}
		out = append(out, shapeMasker{kind, mask.NewWith([]mask.Shape{s})})
	}
	return out
})

// KeyKind is the kind of a key that text has, "" for none: the kind of the first shape of
// [mask.Shapes] that text has, such as Anthropic key, the name of the first shape that
// [Set.UseShapes] added that text has, [KindPrivateKey], or [KindRunSecret] for a text with
// a secret of the Set's masker, a value in any form that the masker looks for, see
// [mask.Masker.HasSecret]. The value of a variable whose name does not tell of a key is
// masked in what qory prints and has no kind. A nil Set has no value.
func (s *Set) KeyKind(text string) string {
	for _, shape := range shapeMaskers() {
		if shape.m.Replace(text) != text {
			return shape.name
		}
	}
	if s != nil {
		s.mu.RLock()
		added := s.shapes[len(shapeFinds):]
		s.mu.RUnlock()
		for i := range added {
			if start, _ := added[i].next([]byte(text), 0); start >= 0 {
				return added[i].Name
			}
		}
	}
	if privateKey.MatchString(text) {
		return KindPrivateKey
	}
	if s != nil && s.Masker().HasSecret(text) {
		return KindRunSecret
	}
	return ""
}
