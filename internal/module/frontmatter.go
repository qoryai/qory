package module

import (
	"bytes"
	"fmt"
	"os"
	"slices"
	"strings"
	"unicode/utf8"

	"gopkg.in/yaml.v3"

	"github.com/qoryai/qory/internal/exports"
)

// Document is a Markdown entry read apart: the frontmatter keys and the body. An agent, a
// command and an output style are all written this way, and a renderer takes the keys a
// runtime reads and the body as the prompt.
type Document struct {
	// Front contains the frontmatter keys as YAML decoded them; nil when the file has
	// none.
	Front map[string]any
	// Body is the Markdown after the frontmatter, with leading blank lines removed.
	Body string
}

// ReadDocument reads the file at path and parses it with [ParseDocument], which reports
// the path in its errors. An error of the file system prints the path as
// [exports.HideError] prints it.
func ReadDocument(path string) (Document, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return Document{}, exports.HideError(err)
	}
	return ParseDocument(data, path)
}

// ParseDocument splits data into frontmatter and body. The name appears in the errors, as
// [exports.HidePath] prints it, and a value the decoder quotes as [exports.Value] prints
// it.
//
// Frontmatter runs from a "---" line at the very start of the file to the next "---"
// line, which may be the very next line or the last line of the file; a fence may have
// trailing spaces. A byte order mark before the first fence is dropped, and CRLF line
// endings read as LF throughout, so a file saved on Windows parses the same. Data that
// does not start with "---" is all body, and [Document.Front] stays nil. An opening fence
// that is never closed is an error, and so is frontmatter YAML that does not decode into
// a mapping. A key of [rawKeys] reads as the text on its line, as [rawLines] describes.
func ParseDocument(data []byte, name string) (Document, error) {
	const fence = "---"
	data = bytes.TrimPrefix(data, []byte("\ufeff"))
	data = bytes.ReplaceAll(data, []byte("\r\n"), []byte("\n"))
	lines := strings.Split(string(data), "\n")
	if lines[0] != fence {
		return Document{Body: string(data)}, nil
	}
	end := -1
	for i := 1; i < len(lines); i++ {
		if strings.TrimRight(lines[i], " \t") == fence {
			end = i
			break
		}
	}
	if end < 0 {
		return Document{}, fmt.Errorf("%s: frontmatter is not closed", exports.HidePath(name))
	}
	front := map[string]any{}
	if err := yaml.Unmarshal([]byte(strings.Join(rawLines(lines[1:end]), "\n")), &front); err != nil {
		return Document{}, fmt.Errorf("%s: frontmatter: %w", exports.HidePath(name), exports.HideValueError(err, ""))
	}
	body := strings.TrimLeft(strings.Join(lines[end+1:], "\n"), "\n")
	return Document{Front: front, Body: body}, nil
}

// rawKeys are the top-level frontmatter keys whose value is text, not YAML. Claude Code
// documents argument-hint values such as [filename] [format], which YAML reads as a list
// or refuses.
var rawKeys = []string{"argument-hint"}

// rawLines returns front, the lines of a frontmatter, with the line of each key of
// [rawKeys] at the start of a line rewritten as one quoted YAML string: the text after
// the colon, without the spaces and tabs around it. The line stays as written when that
// text is empty, is in quotes that YAML reads as a string, has a character that YAML
// reads as a line break or a byte that is not UTF-8, or when the value goes on in
// indented lines after it.
//
// All of front stays as written unless YAML reads the rewritten lines with each rewritten
// line as a top-level key, and with the same top-level keys on the same lines as front:
// as YAML reads front, or as [lineKeys] reads it when YAML refuses front.
func rawLines(front []string) []string {
	out := slices.Clone(front)
	var rewritten []topKey
	for i, line := range front {
		key, rest, ok := strings.Cut(line, ":")
		if !ok || !slices.Contains(rawKeys, key) || rest != "" && rest[0] != ' ' && rest[0] != '\t' {
			continue
		}
		text := strings.Trim(rest, " \t")
		if text == "" || quoted(text) || strings.ContainsAny(text, "\r\u0085\u2028\u2029") || !utf8.ValidString(text) || continues(front[i+1:]) {
			continue
		}
		v, err := yaml.Marshal(map[string]string{key: text})
		if err != nil {
			continue
		}
		out[i] = strings.TrimSuffix(string(v), "\n")
		rewritten = append(rewritten, topKey{key, i + 1})
	}
	if len(rewritten) == 0 {
		return front
	}
	// A rewritten line inside another key's quoted value would change that value, or
	// end it early and hide the keys after it.
	keys, ok := yamlKeys(out)
	if !ok {
		return front
	}
	for _, k := range rewritten {
		if !slices.Contains(keys, k) {
			return front
		}
	}
	was, ok := yamlKeys(front)
	if !ok {
		was = lineKeys(front)
	}
	if !slices.Equal(keys, was) {
		return front
	}
	return out
}

// topKey is a top-level key of a frontmatter and the number of its line, from 1.
type topKey struct {
	name string
	line int
}

// yamlKeys returns the top-level keys of front, the lines of a frontmatter, as YAML
// reads them, in order; false when YAML refuses front or reads no mapping in it.
func yamlKeys(front []string) ([]topKey, bool) {
	var doc yaml.Node
	if err := yaml.Unmarshal([]byte(strings.Join(front, "\n")), &doc); err != nil {
		return nil, false
	}
	if len(doc.Content) == 0 {
		return nil, true
	}
	m := doc.Content[0]
	if m.Kind != yaml.MappingNode {
		return nil, false
	}
	keys := make([]topKey, 0, len(m.Content)/2)
	for i := 0; i+1 < len(m.Content); i += 2 {
		keys = append(keys, topKey{m.Content[i].Value, m.Content[i].Line})
	}
	return keys, true
}

// lineKeys returns the keys of front, the lines of a frontmatter, that start a line, in
// order: the text before the first colon of a line that starts with none of a space, a
// tab, #, - and ?, when a space, a tab or the line end follows that colon.
func lineKeys(front []string) []topKey {
	var keys []topKey
	for i, line := range front {
		key, rest, ok := strings.Cut(line, ":")
		if ok && key != "" && !strings.ContainsRune(" \t#-?", rune(key[0])) &&
			(rest == "" || rest[0] == ' ' || rest[0] == '\t') {
			keys = append(keys, topKey{key, i + 1})
		}
	}
	return keys
}

// quoted reports whether text is in single or double quotes and YAML reads it as a
// string, the text between the quotes.
func quoted(text string) bool {
	var s string
	return (text[0] == '"' || text[0] == '\'') && yaml.Unmarshal([]byte(text), &s) == nil
}

// continues reports whether the first line of rest that is not blank starts with a space
// or a tab, which YAML reads as part of the value of the key before rest.
func continues(rest []string) bool {
	for _, line := range rest {
		if strings.Trim(line, " \t") != "" {
			return line[0] == ' ' || line[0] == '\t'
		}
	}
	return false
}

// String returns the frontmatter key as a string. A key that is absent, or contains
// anything other than a string, reads as "".
func (d Document) String(key string) string {
	s, _ := d.Front[key].(string)
	return s
}

// SetFront returns data with the top-level frontmatter key set to value, written as a YAML
// scalar: the key's line and every line of its value replaced, or a line added at the
// end of the frontmatter when there is none; data without frontmatter gets one. An empty
// value removes the key and its value instead. A byte order mark is dropped and CRLF line
// endings become LF, as [ParseDocument] reads them. Every other line is kept as written.
//
// The value's lines are the ones from the key's line up to the next top-level key, as
// YAML reads the frontmatter, so a block list written at the key's indentation goes with
// the key; blank and comment lines just before the next key stay. Frontmatter that does
// not parse as a mapping in block style loses the key's line and the indented lines
// that continue it.
func SetFront(data []byte, key, value string) []byte {
	const fence = "---"
	data = bytes.TrimPrefix(data, []byte("\ufeff"))
	data = bytes.ReplaceAll(data, []byte("\r\n"), []byte("\n"))
	var line []string
	if value != "" {
		v, err := yaml.Marshal(value)
		if err != nil {
			return data
		}
		line = []string{key + ": " + strings.TrimSuffix(string(v), "\n")}
	}
	lines := strings.Split(string(data), "\n")
	if lines[0] != fence {
		if line == nil {
			return data
		}
		return []byte(fence + "\n" + line[0] + "\n" + fence + "\n" + string(data))
	}
	end := -1
	for i := 1; i < len(lines); i++ {
		if strings.TrimRight(lines[i], " \t") == fence {
			end = i
			break
		}
	}
	if end < 0 {
		return data
	}
	at, until, ok := keyLines(lines[1:end], key)
	if ok {
		at, until = at+1, until+1
	} else {
		at, until = end, end
		for i := 1; i < end; i++ {
			rest, ok := strings.CutPrefix(lines[i], key+":")
			if !ok || (rest != "" && rest[0] != ' ' && rest[0] != '\t') {
				continue
			}
			at, until = i, i+1
			for until < end && (strings.HasPrefix(lines[until], " ") || strings.HasPrefix(lines[until], "\t")) {
				until++
			}
			break
		}
	}
	out := append(append(append([]string{}, lines[:at]...), line...), lines[until:]...)
	return []byte(strings.Join(out, "\n"))
}

// MaxAgentFront is the largest frontmatter of an agent file or a SKILL.md that qory
// parses: 64 KiB. The time that [ParseDocument] takes grows with the square of the number
// of keys.
const MaxAgentFront = 64 << 10

// frontCap is the refusal of data, the agent file or the SKILL.md of the kind kind, agent
// or skill, whose frontmatter has more than [MaxAgentFront] bytes, nil for one within it,
// with [exports.FilePlace] and [exports.ModulePlace] for the caller to fill in.
func frontCap(data []byte, kind string) error {
	n := len(FrontText(data))
	if n <= MaxAgentFront {
		return nil
	}
	return exports.Refuse("Shorten the frontmatter of the "+kind+" "+exports.FilePlace+" to 64 KiB or less, then run again",
		fmt.Sprintf("The frontmatter of the %s %s has %d bytes.", kind, exports.FilePlace, n), "The "+kind+" is in "+exports.ModulePlace+".")
}

// FrontText is the frontmatter of data as written, without its fences, "" when data has
// none or its frontmatter is not closed. It splits data the way [ParseDocument] does, so
// its length is the number of bytes that ParseDocument decodes, which [MaxAgentFront]
// limits.
func FrontText(data []byte) string {
	const fence = "---"
	data = bytes.TrimPrefix(data, []byte("\ufeff"))
	data = bytes.ReplaceAll(data, []byte("\r\n"), []byte("\n"))
	lines := strings.Split(string(data), "\n")
	if lines[0] != fence {
		return ""
	}
	for i := 1; i < len(lines); i++ {
		if strings.TrimRight(lines[i], " \t") == fence {
			return strings.Join(lines[1:i], "\n")
		}
	}
	return ""
}

// keyLines finds the top-level key in front, the frontmatter's lines, as YAML reads them:
// the index of the key's line and the index after the last line of its value, which ends
// before the next top-level key, or at the end, with the blank and comment lines before
// that left out. With no such key, both are len(front). It reports false for frontmatter
// that does not parse as a block mapping, or whose key shares a line with the next.
func keyLines(front []string, key string) (int, int, bool) {
	var doc yaml.Node
	if err := yaml.Unmarshal([]byte(strings.Join(front, "\n")), &doc); err != nil {
		return 0, 0, false
	}
	if len(doc.Content) == 0 {
		return len(front), len(front), true
	}
	m := doc.Content[0]
	if m.Kind != yaml.MappingNode || m.Style&yaml.FlowStyle != 0 {
		return 0, 0, false
	}
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value != key {
			continue
		}
		at, until := m.Content[i].Line-1, len(front)
		if i+2 < len(m.Content) {
			until = m.Content[i+2].Line - 1
		}
		if until <= at {
			return 0, 0, false
		}
		for until > at+1 {
			if t := strings.TrimSpace(front[until-1]); t != "" && !strings.HasPrefix(t, "#") {
				break
			}
			until--
		}
		return at, until, true
	}
	return len(front), len(front), true
}
