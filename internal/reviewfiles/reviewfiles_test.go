package reviewfiles

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// copyRoot is a reviewer's copy with a file, a folder with Go files, a binary file, a link
// inside the copy, and links to a file and a folder outside it, which has a secret.
func copyRoot(t *testing.T) string {
	t.Helper()
	base := t.TempDir()
	outside := filepath.Join(base, "outside")
	root := filepath.Join(base, "copy")
	for path, text := range map[string]string{
		"outside/secret.txt":     "needle in the secret\n",
		"copy/README.md":         "line one\nline two\nline three\n",
		"copy/src/main.go":       "package main\n\nfunc main() { needle() }\n",
		"copy/src/lib/needle.go": "package lib\n\n// needle is a needle.\nfunc needle() {}\n",
		"copy/src/notes.txt":     "a needle in a text file\na(b literal\n",
		"copy/image.bin":         "needle\x00\x01\x02",
	} {
		full := filepath.Join(base, path)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for link, target := range map[string]string{
		"copy/inside-link":    "README.md",
		"copy/secret-link":    filepath.Join(outside, "secret.txt"),
		"copy/up-link":        "../outside/secret.txt",
		"copy/src/folder-out": outside,
	} {
		if err := os.Symlink(target, filepath.Join(base, link)); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

// received is one response of the server.
type received struct {
	ID     json.RawMessage `json:"id"`
	Result json.RawMessage `json:"result"`
	Error  *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

// serve sends messages to a server on root and returns its responses, one per line.
func serve(t *testing.T, root string, messages ...string) ([]received, error) {
	t.Helper()
	var out bytes.Buffer
	err := Serve([]string{root}, []string{".env*"}, strings.NewReader(strings.Join(messages, "\n")+"\n"), &out)
	var responses []received
	for line := range strings.Lines(out.String()) {
		var r received
		if err := json.Unmarshal([]byte(line), &r); err != nil {
			t.Fatalf("a response is no JSON line: %q", line)
		}
		responses = append(responses, r)
	}
	return responses, err
}

// call is the text and the isError of tools/call of name with args on root. A path of args
// is one below root, as it is after a slash.
func call(t *testing.T, root, name string, args map[string]any) (string, bool) {
	t.Helper()
	if p, ok := args["path"].(string); ok && !strings.HasPrefix(p, "/") {
		args = maps.Clone(args)
		args["path"] = root + "/" + p
	}
	data, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 7, "method": "tools/call",
		"params": map[string]any{"name": name, "arguments": args}})
	if err != nil {
		t.Fatal(err)
	}
	responses, err := serve(t, root, string(data))
	if err != nil || len(responses) != 1 {
		t.Fatalf("serve: %v, %d responses", err, len(responses))
	}
	if responses[0].Error != nil {
		t.Fatalf("tools/call %s: error %d %s", name, responses[0].Error.Code, responses[0].Error.Message)
	}
	var result struct {
		Content []struct{ Type, Text string } `json:"content"`
		IsError bool                          `json:"isError"`
	}
	if err := json.Unmarshal(responses[0].Result, &result); err != nil || len(result.Content) != 1 || result.Content[0].Type != "text" {
		t.Fatalf("the result is %s", responses[0].Result)
	}
	if result.IsError {
		if first, _, _ := strings.Cut(result.Content[0].Text, "\n"); len(first) > 100 {
			t.Errorf("the error's line 1 has %d characters: %q", len(first), first)
		}
	}
	return result.Content[0].Text, result.IsError
}

func TestInitializeAndListTheTools(t *testing.T) {
	root := copyRoot(t)
	responses, err := serve(t, root,
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"client","version":"1"}}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":"two","method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":3,"method":"ping"}`,
		`{"jsonrpc":"2.0","id":4,"method":"resources/list"}`,
		`{"jsonrpc":"2.0","id":5,"method":"initialize","params":{"protocolVersion":"1999-01-01"}}`,
	)
	if err != nil {
		t.Fatal(err)
	}
	if len(responses) != 5 {
		t.Fatalf("%d responses: a response for the notification, or none for a request", len(responses))
	}
	var init struct {
		ProtocolVersion string                `json:"protocolVersion"`
		ServerInfo      struct{ Name string } `json:"serverInfo"`
		Capabilities    map[string]any        `json:"capabilities"`
	}
	if err := json.Unmarshal(responses[0].Result, &init); err != nil {
		t.Fatal(err)
	}
	if init.ProtocolVersion != "2025-06-18" || init.ServerInfo.Name != "qory_review" || init.Capabilities["tools"] == nil {
		t.Errorf("initialize is %s", responses[0].Result)
	}
	var list struct {
		Tools []struct {
			Name        string
			InputSchema struct {
				Required   []string
				Properties map[string]any
			} `json:"inputSchema"`
			Annotations map[string]any
		}
	}
	if string(responses[1].ID) != `"two"` {
		t.Errorf("the id is %s", responses[1].ID)
	}
	if err := json.Unmarshal(responses[1].Result, &list); err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, tool := range list.Tools {
		names = append(names, tool.Name)
		if tool.Annotations["readOnlyHint"] != true {
			t.Errorf("%s has the annotations %v", tool.Name, tool.Annotations)
		}
	}
	if !slices.Equal(names, []string{"read_file", "list_directory", "search_in_files"}) {
		t.Errorf("the tools are %v", names)
	}
	props := func(i int) []string {
		var keys []string
		for k := range list.Tools[i].InputSchema.Properties {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		return keys
	}
	if !slices.Equal(props(0), []string{"end_line", "path", "start_character", "start_line"}) || !slices.Equal(props(1), []string{"path"}) ||
		!slices.Equal(props(2), []string{"glob", "path", "pattern"}) {
		t.Errorf("the arguments are %v, %v, %v", props(0), props(1), props(2))
	}
	if string(responses[2].Result) != "{}" {
		t.Errorf("ping is %s", responses[2].Result)
	}
	if responses[3].Error == nil || responses[3].Error.Code != -32601 {
		t.Errorf("an unknown method: %+v", responses[3])
	}
	if !strings.Contains(string(responses[4].Result), `"protocolVersion":"2025-11-25"`) {
		t.Errorf("an unknown version: %s", responses[4].Result)
	}
}

func TestReadFile(t *testing.T) {
	root := copyRoot(t)
	if text, bad := call(t, root, "read_file", map[string]any{"path": "README.md"}); bad || text != "1\tline one\n2\tline two\n3\tline three\n" {
		t.Errorf("the whole file: %q", text)
	}
	if text, _ := call(t, root, "read_file", map[string]any{"path": "./README.md", "start_line": 2, "end_line": 2}); text != "2\tline two\n" {
		t.Errorf("line 2: %q", text)
	}
	if text, _ := call(t, root, "read_file", map[string]any{"path": "README.md", "start_line": 3, "end_line": 9}); text != "3\tline three\n" {
		t.Errorf("lines 3 to 9: %q", text)
	}
	if text, _ := call(t, root, "read_file", map[string]any{"path": "README.md", "start_line": 9}); text != "["+root+"/README.md has 3 lines]" {
		t.Errorf("line 9: %q", text)
	}
	// A link that stays inside the copy is read.
	if text, bad := call(t, root, "read_file", map[string]any{"path": "inside-link", "end_line": 1}); bad || text != "1\tline one\n" {
		t.Errorf("a link inside the copy: %q", text)
	}
	for name, c := range map[string]struct {
		args map[string]any
		want string
	}{
		"start 0":   {map[string]any{"path": "README.md", "start_line": 0}, "Give start_line from 1"},
		"end first": {map[string]any{"path": "README.md", "start_line": 3, "end_line": 2}, "Give start_line from 1"},
		"no path":   {map[string]any{}, "Give read_file a path"},
		"a folder":  {map[string]any{"path": "src"}, "is a folder"},
		"binary":    {map[string]any{"path": "image.bin"}, "has a NUL byte"},
		"missing":   {map[string]any{"path": "none.md"}, "is missing"},
	} {
		if text, bad := call(t, root, "read_file", c.args); !bad || !strings.Contains(text, c.want) {
			t.Errorf("%s: %v %q", name, bad, text)
		}
	}
}

func TestReadFileKeepsToItsLimits(t *testing.T) {
	root := t.TempDir()
	big := bytes.Repeat([]byte("x"), MaxFileBytes+1)
	if err := os.WriteFile(filepath.Join(root, "big.txt"), big, 0o644); err != nil {
		t.Fatal(err)
	}
	if text, bad := call(t, root, "read_file", map[string]any{"path": "big.txt"}); !bad || !strings.Contains(text, fmt.Sprintf("has %d bytes", MaxFileBytes+1)) {
		t.Errorf("an oversize file: %q", text)
	}
	var lines strings.Builder
	for n := range 40000 {
		fmt.Fprintf(&lines, "line %d with some words\n", n+1)
	}
	if err := os.WriteFile(filepath.Join(root, "long.txt"), []byte(lines.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	text, bad := call(t, root, "read_file", map[string]any{"path": "long.txt"})
	if bad || len(text) > MaxTextBytes {
		t.Fatalf("a long file: %v, %d bytes", bad, len(text))
	}
	last := text[strings.LastIndex(strings.TrimSuffix(text, "\n"), "\n")+1:]
	if !strings.HasPrefix(last, fmt.Sprintf("[cut at %d bytes: read on with start_line ", MaxTextBytes)) {
		t.Errorf("the last line is %q", last)
	}
}

// TestReadFileReturnsAtMostTheLimit is the edge of read_file's limit: a line of exactly
// MaxTextBytes with its number is returned whole, and one byte more is cut to at most
// MaxTextBytes with the note that this line is cut.
func TestReadFileReturnsAtMostTheLimit(t *testing.T) {
	root := copyRoot(t)
	line := strings.Repeat("x", MaxTextBytes-len("1\t\n"))
	for name, text := range map[string]string{"edge.txt": line + "\n", "over.txt": line + "x\n"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	text, bad := call(t, root, "read_file", map[string]any{"path": "edge.txt"})
	if bad || text != "1\t"+line+"\n" {
		t.Errorf("a read of %d bytes: %v, %d bytes", MaxTextBytes, bad, len(text))
	}
	text, bad = call(t, root, "read_file", map[string]any{"path": "over.txt"})
	note := fmt.Sprintf("[line 1 is cut at %d bytes: read on with start_line 1 and start_character %d]\n", MaxTextBytes, strings.Count(text, "x")+1)
	if bad || len(text) > MaxTextBytes || !strings.HasSuffix(text, note) || !strings.HasPrefix(text, "1\txxx") {
		t.Errorf("a read of %d bytes: %v, %d bytes, ending %q", MaxTextBytes+1, bad, len(text), text[max(0, len(text)-80):])
	}
}

// TestALongLineIsReadToItsEnd: a file with lines longer than one read, of characters of one to
// four bytes, comes back as it is when each read follows the note of the one before.
func TestALongLineIsReadToItsEnd(t *testing.T) {
	root := t.TempDir()
	want := "first\n" + strings.Repeat("aé€𝄞", MaxTextBytes/4) + "\n\n" + strings.Repeat("€", MaxTextBytes) + "\nlast\n"
	if err := os.WriteFile(filepath.Join(root, "long.json"), []byte(want), 0o644); err != nil {
		t.Fatal(err)
	}
	note := regexp.MustCompile(`(?m)^\[(?:cut|line \d+ is cut) at \d+ bytes: read on with start_line (\d+)(?: and start_character (\d+))?\]\n\z`)
	args, got, reads := map[string]any{"path": "long.json"}, "", 0
	for args != nil {
		text, bad := call(t, root, "read_file", args)
		if reads++; bad || len(text) > MaxTextBytes || reads > 20 {
			t.Fatalf("read %d with %v: %v, %d bytes", reads, args, bad, len(text))
		}
		next, inLine := map[string]any(nil), false
		if m := note.FindStringSubmatch(text); m != nil {
			text = strings.TrimSuffix(text, m[0])
			line, _ := strconv.Atoi(m[1])
			next = map[string]any{"path": "long.json", "start_line": line}
			if m[2] != "" {
				inLine = true
				next["start_character"], _ = strconv.Atoi(m[2])
			}
		}
		for row := range strings.Lines(text) {
			_, row, _ = strings.Cut(row, "\t")
			got += row
		}
		if inLine {
			got = strings.TrimSuffix(got, "\n")
		}
		args = next
	}
	if got != want {
		t.Errorf("%d reads give %d bytes, want the %d bytes of the file", reads, len(got), len(want))
	}
	for name, c := range map[string]struct {
		line, character int
		want            string
		bad             bool
	}{
		"inside a line":    {1, 3, "1\trst\n", false},
		"after its end":    {1, 6, "[line 1 of " + root + "/long.json has 5 characters]", false},
		"after an empty":   {3, 2, "[line 3 of " + root + "/long.json has 0 characters]", false},
		"before its start": {1, 0, "Give start_character from 1.\nstart_character is 0.", true},
	} {
		text, bad := call(t, root, "read_file", map[string]any{"path": "long.json", "start_line": c.line, "start_character": c.character, "end_line": c.line})
		if bad != c.bad || text != c.want {
			t.Errorf("%s: %v %q, want %q", name, bad, text, c.want)
		}
	}
}

// TestAResultFullOfQuotesFitsAsJSON: a read and a search of a file with a
// quote in every second character stay below the output that Codex cuts, also as JSON.
func TestAResultFullOfQuotesFitsAsJSON(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "a.json"), []byte(strings.Repeat(strings.Repeat(`"a":"b",`, 10)+"\n", 2000)), 0o644); err != nil {
		t.Fatal(err)
	}
	for tool, args := range map[string]map[string]any{"read_file": {"path": "a.json"}, "search_in_files": {"pattern": "a"}} {
		text, bad := call(t, root, tool, args)
		data, err := json.Marshal(map[string]any{"content": []any{map[string]any{"type": "text", "text": text}}})
		if err != nil || bad || !strings.Contains(text, "[cut at ") || len(data) >= 40000 {
			t.Errorf("%s: %v, %v, %d bytes of text, %d as JSON, want under 40000", tool, bad, err, len(text), len(data))
		}
	}
}

func TestListDirectory(t *testing.T) {
	root := copyRoot(t)
	text, bad := call(t, root, "list_directory", map[string]any{"path": "."})
	want := "[file] README.md\n[file] image.bin\n[link] inside-link\n[link] secret-link\n[directory] src\n[link] up-link\n"
	if bad || text != want {
		t.Errorf("the root: %q", text)
	}
	if text, _ := call(t, root, "list_directory", map[string]any{"path": "src/lib"}); text != "[file] needle.go\n" {
		t.Errorf("src/lib: %q", text)
	}
	if text, bad := call(t, root, "list_directory", map[string]any{"path": "README.md"}); !bad || !strings.Contains(text, "is no folder") {
		t.Errorf("a file: %q", text)
	}
}

// below is lines with each path put below root.
func below(root, lines string) string {
	return root + "/" + strings.ReplaceAll(strings.TrimSuffix(lines, "\n"), "\n", "\n"+root+"/") + "\n"
}

func TestSearchInFiles(t *testing.T) {
	root := copyRoot(t)
	// The link to a folder outside the copy is not followed, and the binary file is skipped.
	text, bad := call(t, root, "search_in_files", map[string]any{"pattern": "needle"})
	want := below(root, "src/lib/needle.go:3:// needle is a needle.\nsrc/lib/needle.go:4:func needle() {}\nsrc/main.go:3:func main() { needle() }\nsrc/notes.txt:1:a needle in a text file\n")
	if bad || text != want {
		t.Errorf("needle: %q", text)
	}
	if text, _ := call(t, root, "search_in_files", map[string]any{"pattern": `^func \w+\(\)`, "path": "src", "glob": "*.go"}); text != below(root, "src/lib/needle.go:4:func needle() {}\nsrc/main.go:3:func main() { needle() }\n") {
		t.Errorf("a regular expression with a glob: %q", text)
	}
	if text, _ := call(t, root, "search_in_files", map[string]any{"pattern": "needle", "glob": "src/lib/*"}); text != below(root, "src/lib/needle.go:3:// needle is a needle.\nsrc/lib/needle.go:4:func needle() {}\n") {
		t.Errorf("a glob with a path: %q", text)
	}
	// An invalid expression is searched as literal text.
	if text, _ := call(t, root, "search_in_files", map[string]any{"pattern": "a(b"}); text != below(root, "src/notes.txt:2:a(b literal\n") {
		t.Errorf("a literal: %q", text)
	}
	if text, _ := call(t, root, "search_in_files", map[string]any{"pattern": "absent words"}); text != "[no line matches]" {
		t.Errorf("no match: %q", text)
	}
	for name, args := range map[string]map[string]any{
		"no pattern": {"pattern": ""},
		"a bad glob": {"pattern": "x", "glob": "[a"},
	} {
		if text, bad := call(t, root, "search_in_files", args); !bad || !strings.HasPrefix(text, "Give ") {
			t.Errorf("%s: %q", name, text)
		}
	}
}

// TestAGlobTakesTheFilesThatRipgrepTakes: the files that rg 15 --files --hidden --glob lists,
// for each glob, and an error for one that it cannot read.
func TestAGlobTakesTheFilesThatRipgrepTakes(t *testing.T) {
	files := []string{".env.local", "a.js", "a.ts", "docs/a.md", "lib/src/c.ts", "src/.env", "src/a.ts", "src/b/c.js", "src/b/c.ts", "src/b/d/e.ts", "x-y/[z].ts"}
	for glob, want := range map[string]string{
		"":                  strings.Join(files, " "),
		"*.ts":              "a.ts lib/src/c.ts src/a.ts src/b/c.ts src/b/d/e.ts x-y/[z].ts",
		"!.env*":            "a.js a.ts docs/a.md lib/src/c.ts src/a.ts src/b/c.js src/b/c.ts src/b/d/e.ts x-y/[z].ts",
		"*.{js,md}":         "a.js docs/a.md src/b/c.js",
		"{a,c}.{ts,{js,x}}": "a.js a.ts lib/src/c.ts src/a.ts src/b/c.js src/b/c.ts",
		"src/**/*.ts":       "src/a.ts src/b/c.ts src/b/d/e.ts",
		"**/src/*.ts":       "lib/src/c.ts src/a.ts",
		"src/**":            "src/.env src/a.ts src/b/c.js src/b/c.ts src/b/d/e.ts",
		"src/*":             "src/.env src/a.ts",
		"/a.ts":             "a.ts",
		"./src/*.ts":        "",
		"{docs,src/b}/*":    "docs/a.md src/b/c.js src/b/c.ts",
		"!src":              ".env.local a.js a.ts docs/a.md x-y/[z].ts",
		"!src/":             ".env.local a.js a.ts docs/a.md x-y/[z].ts",
		"!/src":             ".env.local a.js a.ts docs/a.md lib/src/c.ts x-y/[z].ts",
		"!src/**/*.ts":      ".env.local a.js a.ts docs/a.md lib/src/c.ts src/.env src/b/c.js x-y/[z].ts",
		"[a-b].ts":          "a.ts src/a.ts",
		"[!a].ts":           "lib/src/c.ts src/b/c.ts src/b/d/e.ts",
		"?.ts":              "a.ts lib/src/c.ts src/a.ts src/b/c.ts src/b/d/e.ts",
		`\[z\].ts`:          "x-y/[z].ts",
		"x[-]y/*":           "x-y/[z].ts",
		"a**.ts":            "a.ts src/a.ts",
		"src":               "",
		"[a":                "error",
		"{a,b":              "error",
		"a}":                "error",
		`a\`:                "error",
		"[b-a]":             "error",
	} {
		takes, err := globMatcher(glob)
		got := "error"
		if err == nil {
			got = strings.Join(slices.DeleteFunc(slices.Clone(files), func(p string) bool { return !takes(p) }), " ")
		}
		if got != want {
			t.Errorf("%s: %q, want %q", glob, got, want)
		}
	}
}

// TestSearchNamesTheFilesThatItDoesNotSearch: a large text file and one that cannot be read
// are named, after the matches and with none, but not a large file that is no text. The git
// folder is passed over, unless the search is in it.
func TestSearchNamesTheFilesThatItDoesNotSearch(t *testing.T) {
	root := t.TempDir()
	for name, text := range map[string]string{
		"a.txt": "needle\n", "big.txt": strings.Repeat("needle\n", MaxFileBytes/7+1), "big.bin": "\x00" + strings.Repeat("x", MaxFileBytes),
		".git/config": "needle\n", "sub/.git/config": "needle\n", "closed.txt": "needle\n",
	} {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(root, name)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Chmod(filepath.Join(root, "closed.txt"), 0); err != nil {
		t.Fatal(err)
	}
	note := fmt.Sprintf("[not searched: %q has over %d bytes]\n", root+"/big.txt", MaxFileBytes)
	if os.Getuid() != 0 {
		note += fmt.Sprintf("[not searched: %q cannot be read]\n", root+"/closed.txt")
	}
	for name, c := range map[string]struct {
		args map[string]any
		want string
	}{
		"matches":       {map[string]any{"pattern": "needle", "glob": "!closed.txt"}, root + "/a.txt:1:needle\n" + strings.SplitAfter(note, "\n")[0]},
		"no match":      {map[string]any{"pattern": "absent"}, "[no line matches]\n" + note},
		"in git's":      {map[string]any{"pattern": "needle", "path": ".git"}, root + "/.git/config:1:needle\n"},
		"a file of git": {map[string]any{"pattern": "needle", "path": "sub/.git/config"}, root + "/sub/.git/config:1:needle\n"},
	} {
		if text, bad := call(t, root, "search_in_files", c.args); bad || text != c.want {
			t.Errorf("%s: %q, want %q", name, text, c.want)
		}
	}
	if text, bad := call(t, root, "read_file", map[string]any{"path": "big.txt"}); !bad || strings.Contains(text, "search") {
		t.Errorf("a read of the large file: %q", text)
	}
}

func TestSearchInFilesKeepsToItsLimit(t *testing.T) {
	// A short path, so that the limit of lines comes before that of bytes.
	root, err := os.MkdirTemp("/tmp", "qory")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(root)
	long := strings.Repeat("y", MaxMatchText+10)
	if err := os.WriteFile(filepath.Join(root, "many.txt"), []byte("hit "+long+"\n"+strings.Repeat("hit\n", MaxMatches+5)), 0o644); err != nil {
		t.Fatal(err)
	}
	text, _ := call(t, root, "search_in_files", map[string]any{"pattern": "hit"})
	lines := strings.Split(strings.TrimSuffix(text, "\n"), "\n")
	if len(lines) != MaxMatches+1 || lines[MaxMatches] != fmt.Sprintf("[cut at %d lines: give a narrower pattern, path or glob]", MaxMatches) {
		t.Fatalf("%d lines, the last %q", len(lines), lines[len(lines)-1])
	}
	if want := root + "/many.txt:1:" + string([]rune("hit " + long)[:MaxMatchText]) + "…"; lines[0] != want {
		t.Errorf("the first line has %d characters", len(lines[0]))
	}
}

// TestAListAndASearchKeepToTheLimitOfText: a text of few long lines is cut too, before a
// runtime cuts it, and its last line says so.
func TestAListAndASearchKeepToTheLimitOfText(t *testing.T) {
	root := t.TempDir()
	for n := range 400 {
		if err := os.WriteFile(filepath.Join(root, fmt.Sprintf("%d-%s", n, strings.Repeat("x", 200))), []byte("hit "+strings.Repeat("y", MaxMatchText)), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for tool, args := range map[string]map[string]any{"list_directory": {"path": "."}, "search_in_files": {"pattern": "hit"}} {
		text, bad := call(t, root, tool, args)
		lines := strings.Split(strings.TrimSuffix(text, "\n"), "\n")
		if bad || len(text) > MaxTextBytes || len(text) < MaxTextBytes/2 || !strings.HasPrefix(lines[len(lines)-1], fmt.Sprintf("[cut at %d ", len(lines)-1)) {
			t.Errorf("%s: %d bytes in %d lines, the last %q", tool, len(text), len(lines), lines[len(lines)-1])
		}
	}
}

func TestEveryToolReturnsAnErrorForAPathOutsideTheFolders(t *testing.T) {
	root := copyRoot(t)
	for _, c := range []struct{ path, want string }{
		{"/etc/passwd", "is outside"},
		{"../outside/secret.txt", "is outside"},
		{"src/../../outside", "is outside"},
		{"..", "is outside"},
		{"secret-link", "goes through a link that points out of its folder"},
		{"up-link", "goes through a link that points out of its folder"},
		{"src/folder-out", "goes through a link that points out of its folder"},
		{"src/folder-out/secret.txt", "goes through a link that points out of its folder"},
		{"src/\x00x", "has a NUL"},
	} {
		for _, tool := range ToolNames {
			args := map[string]any{"path": c.path}
			if tool == SearchInFiles {
				args["pattern"] = "needle"
			}
			text, bad := call(t, root, tool, args)
			if !bad || !strings.HasPrefix(text, "Give a") || !strings.Contains(text, c.want) {
				t.Errorf("%s %q: %v %q", tool, c.path, bad, text)
			}
			if strings.Contains(text, "needle in") {
				t.Errorf("%s %q returned the secret: %q", tool, c.path, text)
			}
		}
	}
}

// TestSeveralFolders: the server reads each folder that it is given, one that is made after
// its start too, and nothing beside them. A folder in another one is searched once.
func TestSeveralFolders(t *testing.T) {
	root := copyRoot(t)
	base := filepath.Dir(root)
	folders := []string{root, filepath.Join(root, "src"), filepath.Join(base, "later"), root}
	ask := func(name, args string) string {
		var out bytes.Buffer
		message := fmt.Sprintf(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":%q,"arguments":%s}}`, name, args)
		if err := Serve(folders, nil, strings.NewReader(message+"\n"), &out); err != nil {
			t.Fatal(err)
		}
		return out.String()
	}
	later := fmt.Sprintf(`{"path":%q}`, base+"/later/a.md")
	if text := ask("read_file", later); !strings.Contains(text, "is missing") {
		t.Errorf("a folder that is not there: %s", text)
	}
	if text := ask("search_in_files", `{"pattern":"func main"}`); strings.Count(text, "main.go") != 1 {
		t.Errorf("a search with a folder that is not there: %s", text)
	}
	if err := os.Mkdir(filepath.Join(base, "later"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(base, "later", "a.md"), []byte("func main later\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if text := ask("read_file", later); !strings.Contains(text, "func main later") {
		t.Errorf("a folder made after the start: %s", text)
	}
	if text := ask("search_in_files", `{"pattern":"func main"}`); !strings.Contains(text, "main.go") || !strings.Contains(text, "later/a.md") {
		t.Errorf("a search of every folder: %s", text)
	}
	if text := ask("read_file", `{"path":"README.md"}`); !strings.Contains(text, "is relative") {
		t.Errorf("a relative path: %s", text)
	}
}

// TestAFileServedAlone: a file that is a folder of the server is read and searched, and no
// other file of its folder is; a link put at its path after the start is not followed.
func TestAFileServedAlone(t *testing.T) {
	root := copyRoot(t)
	alone := filepath.Join(root, "src", "main.go")
	s := &server{}
	ask := func(name string, args map[string]any) (string, bool) {
		t.Helper()
		var out bytes.Buffer
		data, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": map[string]any{"name": name, "arguments": args}})
		if err := Serve([]string{alone}, nil, strings.NewReader(string(data)+"\n"), &out); err != nil {
			t.Fatal(err)
		}
		return out.String(), strings.Contains(out.String(), `"isError":true`)
	}
	if text, bad := ask("read_file", map[string]any{"path": alone}); bad || !strings.Contains(text, "func main") {
		t.Errorf("the file: %s", text)
	}
	if text, bad := ask("search_in_files", map[string]any{"pattern": "needle"}); bad || !strings.Contains(text, "main.go") || strings.Contains(text, "notes.txt") {
		t.Errorf("a search: %s", text)
	}
	for _, p := range []string{root + "/src/notes.txt", alone + "/../notes.txt", root + "/src", root, alone + "/x"} {
		for _, name := range []string{"read_file", "list_directory"} {
			if text, bad := ask(name, map[string]any{"path": p}); !bad || strings.Contains(text, "needle in") {
				t.Errorf("%s of %s: %s", name, p, text)
			}
		}
	}
	if text, bad := ask("list_directory", map[string]any{"path": alone}); !bad || strings.Contains(text, "notes.txt") {
		t.Errorf("a list of the file: %s", text)
	}

	s.folders, s.alone = []string{alone}, []string{alone}
	if err := os.Remove(alone); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("notes.txt", alone); err != nil {
		t.Fatal(err)
	}
	f, err := s.resolve(alone)
	if err != nil {
		t.Fatal(err)
	}
	defer f.root.Close()
	if r, err := f.open(f.rel); err == nil {
		r.Close()
		t.Error("the link at the path of the file is followed")
	}
}

// TestFilesOfSecretsAreLeftOut: a read, a read through a link and a search pass over a file
// whose name is left out.
func TestFilesOfSecretsAreLeftOut(t *testing.T) {
	root := copyRoot(t)
	if err := os.WriteFile(filepath.Join(root, "src", ".env.local"), []byte("KEY=needle-secret\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "src", ".ENV.prod"), []byte("KEY=needle-secret\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(".env.local", filepath.Join(root, "src", "settings.txt")); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"src/.env.local", "src/settings.txt", "src/lib/../.env.local", "src/.ENV.prod"} {
		if text, bad := call(t, root, "read_file", map[string]any{"path": p}); !bad || !strings.HasPrefix(text, "Leave this file out") {
			t.Errorf("read %s: %q", p, text)
		}
		if text, _ := call(t, root, "search_in_files", map[string]any{"pattern": "KEY", "path": p}); strings.Contains(text, "needle-secret") {
			t.Errorf("search %s: %q", p, text)
		}
	}
	if text, _ := call(t, root, "search_in_files", map[string]any{"pattern": "needle-secret"}); text != "[no line matches]" {
		t.Errorf("a search: %q", text)
	}
}

func TestTheToolsWriteNothing(t *testing.T) {
	root := copyRoot(t)
	before := tree(t, root)
	call(t, root, "read_file", map[string]any{"path": "README.md"})
	call(t, root, "list_directory", map[string]any{"path": "src"})
	call(t, root, "search_in_files", map[string]any{"pattern": "needle"})
	if after := tree(t, root); after != before {
		t.Errorf("the copy changed:\n%s\n%s", before, after)
	}
}

// tree is each entry below root with its mode, size and change time.
func tree(t *testing.T, root string) string {
	t.Helper()
	var b strings.Builder
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := os.Lstat(p)
		if err != nil {
			return err
		}
		fmt.Fprintf(&b, "%s %v %d %v\n", p, info.Mode(), info.Size(), info.ModTime())
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return b.String()
}

func TestRequestsOfTheWrongForm(t *testing.T) {
	root := copyRoot(t)
	responses, err := serve(t, root,
		`[{"jsonrpc":"2.0","id":4,"method":"ping"}]`,
		`{"jsonrpc":"1.0","id":5,"method":"ping"}`,
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"write_file","arguments":{"path":"x"}}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"read_file","arguments":{"path":"README.md","mode":"w"}}}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"read_file","arguments":{"path":7}}}`,
	)
	if err != nil {
		t.Fatal(err)
	}
	codes := []int{}
	for _, r := range responses {
		if r.Error == nil {
			t.Fatalf("no error: %s", r.Result)
		}
		codes = append(codes, r.Error.Code)
	}
	if !slices.Equal(codes, []int{-32600, -32600, -32602, -32602, -32602}) {
		t.Errorf("the codes are %v", codes)
	}
	responses, err = serve(t, root, `{"jsonrpc":"2.0","id":1,`)
	if err == nil || len(responses) != 1 || responses[0].Error == nil || responses[0].Error.Code != -32700 {
		t.Errorf("a message that is no JSON: %v, %+v", err, responses)
	}
	if _, err := serve(t, "copy"); err == nil || !strings.HasPrefix(err.Error(), "Give qory review-files absolute folders.\n") {
		t.Errorf("a relative folder: %v", err)
	}
}
