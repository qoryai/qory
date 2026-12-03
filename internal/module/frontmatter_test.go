package module

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// TestParseDocument reads frontmatter and body, and a file without frontmatter as body only.
func TestParseDocument(t *testing.T) {
	d, err := ParseDocument([]byte("---\nname: reviewer\ndescription: Reviews.\n---\n\n# Body\n"), "a.md")
	if err != nil {
		t.Fatal(err)
	}
	if d.String("name") != "reviewer" || d.String("description") != "Reviews." || d.Body != "# Body\n" {
		t.Fatalf("got %+v", d)
	}
	d, err = ParseDocument([]byte("plain\n"), "b.md")
	if err != nil || d.Front != nil || d.Body != "plain\n" {
		t.Fatalf("got %+v, %v", d, err)
	}
	if _, err := ParseDocument([]byte("---\nname: x\n"), "c.md"); err == nil {
		t.Fatal("unclosed frontmatter accepted")
	}
}

// TestParseDocumentEdgeCases covers a closing fence at the end of the file, an empty
// frontmatter block, a key that is not a string, and frontmatter that is not a mapping.
func TestParseDocumentEdgeCases(t *testing.T) {
	d, err := ParseDocument([]byte("---\nname: reviewer\ncount: 3\n---"), "a.md")
	if err != nil {
		t.Fatal(err)
	}
	if d.String("name") != "reviewer" || d.Body != "" {
		t.Fatalf("got %+v", d)
	}
	if d.String("count") != "" {
		t.Fatalf("count is %q, want the empty string for a key that is not a string", d.String("count"))
	}
	if d.String("missing") != "" {
		t.Fatalf("missing is %q", d.String("missing"))
	}
	d, err = ParseDocument([]byte("---\n\n---\nbody\n"), "c.md")
	if err != nil {
		t.Fatal(err)
	}
	if d.Front == nil || len(d.Front) != 0 || d.Body != "body\n" {
		t.Fatalf("got %+v", d)
	}
	if _, err := ParseDocument([]byte("---\n- one\n- two\n---\n"), "d.md"); err == nil {
		t.Fatal("a frontmatter list was accepted as a mapping")
	}
	if _, err := ParseDocument([]byte("---\nname: [\n---\n"), "e.md"); err == nil {
		t.Fatal("broken frontmatter yaml was accepted")
	}
}

// TestParseDocumentReadsArgumentHintAsText: a top-level argument-hint line is the text
// after its colon, trimmed, which YAML refuses or reads as a list or a map. A value in
// quotes is the text in them, an argument-hint under another key is YAML, and so is
// every other key.
func TestParseDocumentReadsArgumentHintAsText(t *testing.T) {
	long := "[" + strings.Repeat("b", 100) + "] [c]"
	for _, c := range []struct{ front, want string }{
		{"argument-hint: [file] [--verbose]", "[file] [--verbose]"},
		{"argument-hint:\t <name>: x \t", "<name>: x"},
		{"argument-hint: [message]", "[message]"},
		{"argument-hint: {a: b}", "{a: b}"},
		{`argument-hint: [say "hi"] 'x' [path\to] # not a comment`, `[say "hi"] 'x' [path\to] # not a comment`},
		{"argument-hint: " + long, long},
		{`argument-hint: "[file] [--verbose]"`, "[file] [--verbose]"},
		{"argument-hint: 'it''s [x]'", "it's [x]"},
	} {
		d, err := ParseDocument([]byte("---\nname: n\n"+c.front+"\n---\n"), "a.md")
		if err != nil || d.Front["argument-hint"] != c.want || d.String("name") != "n" {
			t.Errorf("%q: got %#v, %v, want %q", c.front, d.Front, err, c.want)
		}
	}
	front := "name: probe\nmeta:\n  argument-hint: [a]\nargument-hint: [file] [--verbose]\n" +
		"paths: [\"*.go\"]\ndescription: >\n  two\n  lines\n"
	d, err := ParseDocument([]byte("---\n"+front+"---\n"), "b.md")
	want := map[string]any{
		"name":          "probe",
		"meta":          map[string]any{"argument-hint": []any{"a"}},
		"argument-hint": "[file] [--verbose]",
		"paths":         []any{"*.go"},
		"description":   "two lines",
	}
	if err != nil || !reflect.DeepEqual(d.Front, want) {
		t.Errorf("got %#v, %v, want %#v", d.Front, err, want)
	}
}

// TestParseDocumentLeavesAnArgumentHintOnLaterLinesToYAML: an argument-hint whose value
// is on the lines after it is YAML, as a list or a block of text, and an empty one is
// null. A key written twice is still an error, and so is an argument-hint whose line has
// a character that YAML reads as a line break, with a key after it, or a byte that is not
// UTF-8.
func TestParseDocumentLeavesAnArgumentHintOnLaterLinesToYAML(t *testing.T) {
	for _, c := range []struct {
		front string
		want  any
	}{
		{"argument-hint:\n  - file\n\n  - format\n", []any{"file", "format"}},
		{"argument-hint: |\n  [file]\n", "[file]"},
		{"argument-hint:\n", nil},
	} {
		d, err := ParseDocument([]byte("---\n"+c.front+"---\n"), "a.md")
		if err != nil || !reflect.DeepEqual(d.Front["argument-hint"], c.want) {
			t.Errorf("%q: got %#v, %v, want %#v", c.front, d.Front, err, c.want)
		}
	}
	if _, err := ParseDocument([]byte("---\nargument-hint: [a] [b]\nargument-hint: c\n---\n"), "b.md"); err == nil {
		t.Error("a key written twice was accepted")
	}
	for _, br := range []string{"\r", "\u0085", "\u2028", "\u2029"} {
		front := "argument-hint: [a] [b]" + br + "model: x\n"
		if d, err := ParseDocument([]byte("---\n"+front+"---\n"), "c.md"); err == nil {
			t.Errorf("%q: got %#v, want the YAML error", front, d.Front)
		}
	}
	if d, err := ParseDocument([]byte("---\nargument-hint: [a] [b] \xff\n---\n"), "d.md"); err == nil {
		t.Errorf("a byte that is not UTF-8: got %#v, want the YAML error", d.Front)
	}
}

// TestParseDocumentLeavesAnArgumentHintInAQuotedValue: a line that starts with
// argument-hint: inside another key's quoted value over several lines stays as written,
// so that value and the keys after it read as YAML reads them. So does an argument-hint
// whose value YAML reads on to the next key's line.
func TestParseDocumentLeavesAnArgumentHintInAQuotedValue(t *testing.T) {
	for _, c := range []struct {
		front string
		want  map[string]any
	}{
		{"name: probe\ndescription: 'x\nargument-hint: '\ndisable-model-invocation: false\nnote: a'\n",
			map[string]any{"name": "probe", "description": "x argument-hint: ", "disable-model-invocation": false, "note": "a'"}},
		{"name: probe\ndescription: \"x\nargument-hint: [a] allowed-tools: Bash\ny\"\n",
			map[string]any{"name": "probe", "description": "x argument-hint: [a] allowed-tools: Bash y"}},
		{"argument-hint: \"a\nmodel: x\"\n", map[string]any{"argument-hint": "a model: x"}},
	} {
		d, err := ParseDocument([]byte("---\n"+c.front+"---\n"), "a.md")
		if err != nil || !reflect.DeepEqual(d.Front, c.want) {
			t.Errorf("%q: got %#v, %v, want %#v", c.front, d.Front, err, c.want)
		}
	}
}

// TestReadDocument reads a file from disk and reports a file that is not there.
func TestReadDocument(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "reviewer.md")
	if err := os.WriteFile(path, []byte("---\nname: reviewer\n---\n\nReview.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	d, err := ReadDocument(path)
	if err != nil {
		t.Fatal(err)
	}
	if d.String("name") != "reviewer" || d.Body != "Review.\n" {
		t.Fatalf("got %+v", d)
	}
	if _, err := ReadDocument(filepath.Join(dir, "gone.md")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("error %v, want one matching os.ErrNotExist", err)
	}
}
