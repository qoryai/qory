// Package reviewfiles serves read-only file tools over MCP on the folders of a session, for
// a runtime that has no file tool of its kind, such as Codex. The server, qory_review,
// speaks JSON-RPC 2.0 on standard input and output, one message per line, and has three
// tools: read_file, list_directory and search_in_files. Every path is absolute, inside one
// of the folders: a relative path, a path outside them, a .. that leaves its folder and a
// link that points out of it each return a tool error, and so does a file whose name the
// server leaves out. A file can be served alone, without the folder that it is in. No tool
// writes, and each sets readOnlyHint, so a runtime that approves no call still runs it.
package reviewfiles

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/qoryai/qory/internal/mcpserver"
	"github.com/qoryai/qory/internal/sessionguard"
)

// ServerID is the server's id: the name of its table under mcp_servers in Codex's
// configuration, and the middle of each tool's name, mcp__qory_review__read_file.
const ServerID = "qory_review"

// The tools' names, as enabled_tools lists them.
const (
	ReadFile      = "read_file"
	ListDirectory = "list_directory"
	SearchInFiles = "search_in_files"
)

// ToolNames is the name of each tool, in the order tools/list lists them.
var ToolNames = []string{ReadFile, ListDirectory, SearchInFiles}

// The limits of the tools.
const (
	// MaxFileBytes is the largest file that read_file reads and search_in_files searches.
	MaxFileBytes = 8 << 20
	// MaxTextBytes is the most bytes of text that one call returns: Codex cuts the middle out
	// of a longer output, at about 40 KB, with the line that says how to read on. A cell of
	// code mode can print the result as JSON, which has one more byte for each quote.
	MaxTextBytes = 24 << 10
	// MaxEntries is the most entries that one list_directory returns.
	MaxEntries = 2000
	// MaxMatches is the most lines that one search_in_files returns.
	MaxMatches = 200
	// MaxMatchText is the most characters of a matching line that search_in_files returns.
	MaxMatchText = 500
	// maxSkipped is the most files that a search names as not searched.
	maxSkipped = 10
	// noteBytes is the room that a list or a search leaves for its notes.
	noteBytes = 4 << 10
	// binaryProbe is how many bytes from a file's start a NUL marks it as no text.
	binaryProbe = 8000
)

// Serve serves the tools on folders until in ends, reading requests from in and writing
// responses to out. A folder that is not there yet, such as the one that artifact pull
// makes, is one with no file until it is. One of folders that is a regular file when Serve
// starts is served alone: no other file of its folder is, and no link at its path is
// followed. exclude are the names of the files that no tool reads, each a pattern of
// [path.Match]. It returns nil at the end of in, and an error when a folder is no absolute
// path, when a message is not JSON, or when a write to out fails.
func Serve(folders, exclude []string, in io.Reader, out io.Writer) error {
	s := &server{exclude: exclude}
	for _, dir := range folders {
		if !filepath.IsAbs(dir) {
			return fmt.Errorf("Give qory review-files absolute folders.\n%s is relative.", strconv.Quote(dir))
		}
		dir = filepath.Clean(dir)
		s.folders = append(s.folders, dir)
		if info, err := os.Lstat(dir); err == nil && info.Mode().IsRegular() {
			s.alone = append(s.alone, dir)
		}
	}
	// A folder inside another one is served by that one, so a search reads no file twice.
	all := s.folders
	s.folders = nil
	for i, dir := range all {
		if !slices.Contains(all[:i], dir) && !slices.ContainsFunc(all, func(o string) bool { return o != dir && sessionguard.Within(o, dir) }) {
			s.folders = append(s.folders, dir)
		}
	}
	return (&mcpserver.Server{
		Command:      "qory review-files",
		Name:         ServerID,
		Version:      "1",
		Instructions: "Read-only file tools. Give absolute paths, inside " + strings.Join(s.folders, ", ") + ".",
		Tools:        tools(),
		Call:         s.call,
	}).Serve(in, out)
}

// server is the state of one connection: the folders it serves, clean, none inside another,
// those of them that are files served alone, and the names it leaves out.
type server struct{ folders, alone, exclude []string }

// tools is the server's tools, each with readOnlyHint.
func tools() []mcpserver.Tool {
	text := func(description string) map[string]any {
		return map[string]any{"type": "string", "description": description}
	}
	line := func(description string) map[string]any {
		return map[string]any{"type": "integer", "minimum": 1, "description": description}
	}
	readOnly := map[string]any{"readOnlyHint": true}
	return []mcpserver.Tool{
		{
			Name: ReadFile,
			Description: fmt.Sprintf("Read a text file, each line with its number and a tab before it. "+
				"start_line and end_line select lines, from 1, and start_character is where the read starts in start_line. "+
				"A file over %d bytes is not read, and one read returns at most %d bytes. The last line of a read that is cut has the arguments that read on.",
				MaxFileBytes, MaxTextBytes),
			InputSchema: map[string]any{
				"type":                 "object",
				"required":             []string{"path"},
				"additionalProperties": false,
				"properties": map[string]any{
					"path":            text("The file's absolute path."),
					"start_line":      line("The first line to read, from 1."),
					"start_character": line("The first character to read of start_line, from 1; the lines after it are read whole."),
					"end_line":        line("The last line to read."),
				},
			},
			Annotations: readOnly,
		},
		{
			Name:        ListDirectory,
			Description: fmt.Sprintf("List a folder: one entry per line, marked [file] or [directory], at most %d entries and %d bytes.", MaxEntries, MaxTextBytes),
			InputSchema: map[string]any{
				"type":                 "object",
				"required":             []string{"path"},
				"additionalProperties": false,
				"properties": map[string]any{
					"path": text("The folder's absolute path."),
				},
			},
			Annotations: readOnly,
		},
		{
			Name: SearchInFiles,
			Description: fmt.Sprintf("Search text files for a pattern, an RE2 regular expression; a pattern "+
				"that is no valid expression is searched as literal text. Returns path:line:text, at most %d lines and %d bytes. "+
				"A text that ends with … is cut at %d characters: read_file reads the whole line.", MaxMatches, MaxTextBytes, MaxMatchText),
			InputSchema: map[string]any{
				"type":                 "object",
				"required":             []string{"pattern"},
				"additionalProperties": false,
				"properties": map[string]any{
					"pattern": text("The RE2 regular expression or the literal text to search for."),
					"path":    text("The absolute path of the folder or file to search; every folder of the session when absent."),
					"glob":    text("Search only files whose name matches this glob, such as *.go or *.{ts,js}, or with a ! first only others, such as !*.md. A glob with / matches the path below the session's folder, such as src/**/*.ts."),
				},
			},
			Annotations: readOnly,
		},
	}
}

// toolResult is the result of tools/call: one text, and whether it is a tool's error.
type toolResult struct {
	Content []map[string]string `json:"content"`
	IsError bool                `json:"isError"`
}

// call runs the tool whose name is in params. A tool's failure is a result with isError;
// an unknown tool or arguments of the wrong form are an error of the request.
func (s *server) call(_ context.Context, _ *mcpserver.Client, params json.RawMessage) (any, *mcpserver.Error) {
	var p struct {
		Name      string          `json:"name"`
		Arguments json.RawMessage `json:"arguments"`
	}
	if err := json.Unmarshal(params, &p); err != nil {
		return nil, mcpserver.InvalidParams("Give tools/call a name and arguments.")
	}
	if len(p.Arguments) == 0 || string(p.Arguments) == "null" {
		p.Arguments = json.RawMessage("{}")
	}
	args := func(v any) *mcpserver.Error {
		decoder := json.NewDecoder(bytes.NewReader(p.Arguments))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(v); err != nil {
			return mcpserver.InvalidParams("Give " + p.Name + " the arguments that its input schema lists: " + err.Error())
		}
		return nil
	}
	var text string
	var err error
	switch p.Name {
	case ReadFile:
		var a struct {
			Path           string `json:"path"`
			StartLine      *int   `json:"start_line"`
			StartCharacter *int   `json:"start_character"`
			EndLine        *int   `json:"end_line"`
		}
		if e := args(&a); e != nil {
			return nil, e
		}
		text, err = s.readFile(a.Path, a.StartLine, a.StartCharacter, a.EndLine)
	case ListDirectory:
		var a struct {
			Path string `json:"path"`
		}
		if e := args(&a); e != nil {
			return nil, e
		}
		text, err = s.listDirectory(a.Path)
	case SearchInFiles:
		var a struct {
			Pattern string `json:"pattern"`
			Path    string `json:"path"`
			Glob    string `json:"glob"`
		}
		if e := args(&a); e != nil {
			return nil, e
		}
		text, err = s.searchInFiles(a.Pattern, a.Path, a.Glob)
	default:
		return nil, mcpserver.InvalidParams("Call read_file, list_directory or search_in_files: the server has no tool " + strconv.Quote(p.Name) + ".")
	}
	if err != nil {
		return toolResult{Content: []map[string]string{{"type": "text", "text": err.Error()}}, IsError: true}, nil
	}
	return toolResult{Content: []map[string]string{{"type": "text", "text": text}}}, nil
}

// pathError is the error of a tool for the path rel: the fix on line 1, then the path and
// what is wrong with it.
func pathError(fix, rel, what string) error {
	return fmt.Errorf("%s\n%s %s.", fix, sessionguard.Shown(rel), what)
}

// file is a path that a call names: root, the opened folder that it is in, which the caller
// closes; dir, that folder's path; and rel, the path below it, "." for the folder itself. For
// a file that is served alone, root is the folder that it is in, and alone is true.
type file struct {
	root     *os.Root
	dir, rel string
	alone    bool
}

// open opens the file at rel below f.root. For a file that is served alone, it returns an
// error when a link was at the path: the check follows the open, so the file that it passes
// is the one that is read.
func (f file) open(rel string) (*os.File, error) {
	r, err := f.root.Open(rel)
	if err != nil || !f.alone {
		return r, err
	}
	opened, err := r.Stat()
	if err == nil {
		var at fs.FileInfo
		if at, err = f.root.Lstat(rel); err == nil && !os.SameFile(opened, at) {
			err = errors.New("a link is at the path")
		}
	}
	if err != nil {
		r.Close()
		return nil, err
	}
	return r, nil
}

// resolve is the file of the path p. It returns an error for a relative path, a path outside
// the folders, a NUL, a folder that is not there and a file that the server leaves out.
// os.Root stops a link that points out of the folder at the open, and [openError] states it.
func (s *server) resolve(p string) (file, error) {
	const fix = "Give an absolute path inside a folder of the session."
	outside := "is outside " + strings.Join(s.folders, ", ")
	switch {
	case strings.ContainsRune(p, 0):
		return file{}, pathError(fix, p, "has a NUL")
	case !filepath.IsAbs(p):
		return file{}, pathError(fix, p, "is relative")
	}
	clean := filepath.Clean(p)
	i := slices.IndexFunc(s.folders, func(dir string) bool {
		return clean == dir || !slices.Contains(s.alone, dir) && sessionguard.Within(dir, clean)
	})
	if i < 0 {
		return file{}, pathError(fix, p, outside)
	}
	f := file{dir: s.folders[i], alone: slices.Contains(s.alone, s.folders[i])}
	if f.alone {
		f.dir = filepath.Dir(f.dir)
	}
	rel, err := filepath.Rel(f.dir, clean)
	if err != nil {
		return file{}, pathError(fix, p, outside)
	}
	f.rel = filepath.ToSlash(rel)
	if s.leavesOut(f) {
		return file{}, pathError("Leave this file out: it can hold secrets.", p, "is not read")
	}
	if f.root, err = os.OpenRoot(f.dir); err != nil {
		return file{}, openError(p, err)
	}
	return f, nil
}

// leavesOut reports whether the server leaves f out: a pattern matches its name, or the name
// of the file that a link leads to.
func (s *server) leavesOut(f file) bool {
	p := filepath.Join(f.dir, f.rel)
	if sessionguard.Excludes(s.exclude, p) {
		return true
	}
	real, err := filepath.EvalSymlinks(p)
	return err == nil && sessionguard.Excludes(s.exclude, real)
}

// openError is the error of an open or a stat of the path p.
func openError(p string, err error) error {
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return pathError("Give a path that is there: list_directory lists a folder's entries.", p, "is missing")
	case strings.Contains(err.Error(), "escapes from parent"):
		return pathError("Give a path inside the session's folders.", p, "goes through a link that points out of its folder")
	}
	return pathError("Give a path that can be read.", p, "cannot be read: "+firstLine(err.Error()))
}

// readText reads f, the regular file at the path p, of at most [MaxFileBytes], and
// returns its text, or an error for a folder, a special file, an oversize file and a file
// with a NUL in its first [binaryProbe] bytes.
func readText(p string, f file) ([]byte, error) {
	info, err := f.root.Stat(f.rel)
	if err != nil {
		return nil, openError(p, err)
	}
	if info.IsDir() {
		return nil, pathError("Read a file: list_directory lists a folder.", p, "is a folder")
	}
	if !info.Mode().IsRegular() {
		return nil, pathError("Read a regular file.", p, "is no regular file")
	}
	if info.Size() > MaxFileBytes {
		return nil, pathError(fmt.Sprintf("Read a file of at most %d bytes.", MaxFileBytes), p,
			fmt.Sprintf("has %d bytes", info.Size()))
	}
	r, err := f.open(f.rel)
	if err != nil {
		return nil, openError(p, err)
	}
	defer r.Close()
	data, err := io.ReadAll(io.LimitReader(r, MaxFileBytes+1))
	if err != nil {
		return nil, openError(p, err)
	}
	if len(data) > MaxFileBytes {
		return nil, pathError(fmt.Sprintf("Read a file of at most %d bytes.", MaxFileBytes), p, "grew past the limit")
	}
	if bytes.IndexByte(data[:min(len(data), binaryProbe)], 0) >= 0 {
		return nil, pathError("Read a text file.", p, "has a NUL byte, so it is no text")
	}
	return data, nil
}

// readFile is read_file: the lines from start to end, each with its number and a tab, the
// first one from its character from on.
func (s *server) readFile(p string, start, from, end *int) (string, error) {
	if p == "" {
		return "", errors.New("Give read_file a path.")
	}
	first, last := 1, 0
	if start != nil {
		first = *start
	}
	if end != nil {
		last = *end
	}
	if first < 1 || (end != nil && last < first) {
		return "", fmt.Errorf("Give start_line from 1, and end_line from start_line on.\nstart_line is %d and end_line is %d.", first, last)
	}
	character := 1
	if from != nil {
		character = *from
	}
	if character < 1 {
		return "", fmt.Errorf("Give start_character from 1.\nstart_character is %d.", character)
	}
	f, err := s.resolve(p)
	if err != nil {
		return "", err
	}
	defer f.root.Close()
	data, err := readText(p, f)
	if err != nil {
		return "", err
	}
	lines := strings.SplitAfter(strings.ToValidUTF8(string(data), "�"), "\n")
	if lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	if first > len(lines) {
		return fmt.Sprintf("[%s has %d lines]", p, len(lines)), nil
	}
	if end == nil || last > len(lines) {
		last = len(lines)
	}
	if character > 1 {
		line := strings.TrimSuffix(lines[first-1], "\n")
		at := characterAt(line, character)
		if at == len(line) {
			return fmt.Sprintf("[line %d of %s has %d characters]", first, p, utf8.RuneCountInString(line)), nil
		}
		lines[first-1] = lines[first-1][at:]
	}
	rows := make([]string, 0, last-first+1)
	size := 0
	for n := first; n <= last; n++ {
		row := strconv.Itoa(n) + "\t" + strings.TrimSuffix(lines[n-1], "\n") + "\n"
		rows = append(rows, row)
		size += len(row)
	}
	if size <= MaxTextBytes {
		return strings.Join(rows, ""), nil
	}
	// The rows and the note of the cut make at most MaxTextBytes: the room for the rows
	// leaves space for a note with the largest line number.
	note := func(n int) string {
		return fmt.Sprintf("[cut at %d bytes: read on with start_line %d]\n", MaxTextBytes, n)
	}
	// One line can be longer than the room: the next read starts inside it.
	cutLine := func(n, character int) string {
		return fmt.Sprintf("[line %d is cut at %d bytes: read on with start_line %d and start_character %d]\n", n, MaxTextBytes, n, character)
	}
	room := MaxTextBytes - len(cutLine(math.MaxInt64, MaxFileBytes))
	var b strings.Builder
	for i, row := range rows {
		n := first + i
		if b.Len()+len(row) > room {
			if b.Len() == 0 {
				// The number of the line and its tab are characters of the row alone.
				part := cutBytes(row, room-1)
				read := utf8.RuneCountInString(part) - len(strconv.Itoa(n)+"\t")
				b.WriteString(part + "\n" + cutLine(n, character+read))
				break
			}
			b.WriteString(note(n))
			break
		}
		b.WriteString(row)
	}
	return b.String(), nil
}

// listDirectory is list_directory: one entry per line, [file] or [directory] and its name,
// in name order; a link is [link], and any other entry [other].
func (s *server) listDirectory(p string) (string, error) {
	if p == "" {
		return "", errors.New("Give list_directory a path.")
	}
	f, err := s.resolve(p)
	if err != nil {
		return "", err
	}
	defer f.root.Close()
	info, err := f.root.Stat(f.rel)
	if err != nil {
		return "", openError(p, err)
	}
	if f.alone || !info.IsDir() {
		return "", pathError("List a folder: read_file reads a file.", p, "is no folder")
	}
	entries, err := fs.ReadDir(f.root.FS(), f.rel)
	if err != nil {
		return "", openError(p, err)
	}
	var b strings.Builder
	for i, e := range entries {
		mark := "[other]"
		switch {
		case e.Type()&fs.ModeSymlink != 0:
			mark = "[link]"
		case e.IsDir():
			mark = "[directory]"
		case e.Type().IsRegular():
			mark = "[file]"
		}
		name := e.Name()
		if strings.ContainsFunc(name, func(r rune) bool { return r < 0x20 || r == 0x7f }) {
			name = strconv.Quote(name)
		}
		if i == MaxEntries || b.Len()+len(mark+name) > MaxTextBytes-noteBytes {
			fmt.Fprintf(&b, "[cut at %d entries: the folder has %d]\n", i, len(entries))
			break
		}
		b.WriteString(mark + " " + name + "\n")
	}
	if len(entries) == 0 {
		b.WriteString("[the folder is empty]\n")
	}
	return b.String(), nil
}

// searchInFiles is search_in_files: each line of a text file below at that matches pattern,
// as path:line:text, at most [MaxMatches]; with no at, in every folder that is there. It
// follows no link, reads no git folder but one that at is in, and passes over a file that the
// server leaves out and one that is no text. Its last lines name each other file that it did
// not search, one over [MaxFileBytes] or one that it cannot read.
func (s *server) searchInFiles(pattern, at, glob string) (string, error) {
	if pattern == "" {
		return "", errors.New("Give search_in_files a pattern: an RE2 regular expression or literal text.")
	}
	re, err := regexp.Compile(pattern)
	if err != nil {
		re = regexp.MustCompile(regexp.QuoteMeta(pattern))
	}
	takes, err := globMatcher(glob)
	if err != nil {
		return "", fmt.Errorf("Give a glob such as *.go, *.{ts,js}, src/**/*.ts or !*.md.\n%s is no glob: it has %v.", sessionguard.Shown(glob), err)
	}
	places := []string{at}
	if at == "" {
		places = s.folders
	}
	var b strings.Builder
	var skipped []string
	matches := 0
	for _, place := range places {
		f, err := s.resolve(place)
		if err == nil {
			_, err = f.root.Stat(f.rel)
			if err != nil {
				f.root.Close()
				err = openError(place, err)
			}
		}
		if err != nil && at == "" {
			continue
		}
		if err != nil {
			return "", err
		}
		cut, err := s.search(&b, &matches, &skipped, f, re, takes)
		f.root.Close()
		if err != nil {
			return "", openError(place, err)
		}
		if cut {
			break
		}
	}
	if matches == 0 {
		b.WriteString("[no line matches]")
		if len(skipped) > 0 {
			b.WriteString("\n")
		}
	}
	for i, file := range skipped {
		if i == maxSkipped {
			fmt.Fprintf(&b, "[not searched: %d more files]\n", len(skipped)-i)
			break
		}
		b.WriteString("[not searched: " + file + "]\n")
	}
	return b.String(), nil
}

// search writes the lines below f that match re to b, and adds their count to matches and
// the files that it did not search, each with the cause, to skipped. It
// reports whether it stopped at [MaxMatches] or [MaxTextBytes].
func (s *server) search(b *strings.Builder, matches *int, skipped *[]string, f file, re *regexp.Regexp, takes func(string) bool) (cut bool, err error) {
	files := f.root.FS()
	err = fs.WalkDir(files, f.rel, func(p string, d fs.DirEntry, err error) error {
		skip := func(why string) error {
			*skipped = append(*skipped, sessionguard.Shown(filepath.Join(f.dir, p))+" "+why)
			return nil
		}
		if err != nil {
			return skip("cannot be read")
		}
		if p != f.rel && d.IsDir() && strings.EqualFold(d.Name(), ".git") {
			return fs.SkipDir
		}
		if !d.Type().IsRegular() || !takes(p) || sessionguard.Excludes(s.exclude, p) {
			return nil
		}
		r, err := f.open(filepath.FromSlash(p))
		if err != nil {
			return skip("cannot be read")
		}
		defer r.Close()
		data, err := io.ReadAll(io.LimitReader(r, MaxFileBytes+1))
		switch {
		case err != nil:
			return skip("cannot be read")
		case bytes.IndexByte(data[:min(len(data), binaryProbe)], 0) >= 0:
			return nil
		case len(data) > MaxFileBytes:
			return skip(fmt.Sprintf("has over %d bytes", MaxFileBytes))
		}
		for n, line := range strings.Split(strings.ToValidUTF8(string(data), "�"), "\n") {
			if !re.MatchString(line) {
				continue
			}
			line = strings.TrimSuffix(line, "\r")
			if utf8.RuneCountInString(line) > MaxMatchText {
				line = string([]rune(line)[:MaxMatchText]) + "…"
			}
			line = fmt.Sprintf("%s:%d:%s\n", filepath.Join(f.dir, p), n+1, line)
			if *matches == MaxMatches || b.Len()+len(line) > MaxTextBytes-noteBytes {
				fmt.Fprintf(b, "[cut at %d lines: give a narrower pattern, path or glob]\n", *matches)
				cut = true
				return fs.SkipAll
			}
			*matches++
			b.WriteString(line)
		}
		return nil
	})
	return cut, err
}

// cutBytes is text cut to at most limit bytes, at a character's start.
func cutBytes(text string, limit int) string {
	if len(text) <= limit {
		return text
	}
	for limit > 0 && !utf8.RuneStart(text[limit]) {
		limit--
	}
	return text[:limit]
}

// characterAt is where the character n of line starts, from 1, or the length of line when it
// has fewer characters.
func characterAt(line string, n int) int {
	for i := range line {
		if n--; n == 0 {
			return i
		}
	}
	return len(line)
}

// firstLine is text up to its first line break.
func firstLine(text string) string {
	line, _, _ := strings.Cut(text, "\n")
	return line
}
