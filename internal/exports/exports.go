// Package exports reads the exports section of a repository's qory.yaml: the stacks and
// the modules the repository publishes for other repositories, each by name, and the
// directories they live in.
//
//	exports:
//	  dir: ./harness            # optional; where stacks/ and modules/ are
//	  stacks: [nextjs]          # each at <dir>/stacks/<name>/qory-stack.yaml
//	  modules:
//	    - core                  # at <dir>/modules/core/qory-module.yaml
//	    - {name: nextjs, path: plugins/nextjs}   # at <dir>/modules/plugins/nextjs
//
// A consumer selects an export by name instead of a directory, {git: <url>, ref: <ref>,
// stack: nextjs}, so the publisher may move its directories and only the section
// changes. A consumer selects only a listed name this way; the path of a git source
// selects any folder of the repository, listed or not.
//
// dir is where the exports are read from, relative to the repository root. Absent, the
// stacks are under stacks/ and the modules under modules/ at the root. As one string it
// is the directory that contains both, <dir>/stacks and <dir>/modules. As a map it sets
// each directory on its own, {stacks: ./stacks, modules: ./lib/modules}, and the names
// are read directly under them. [Read] reads the section of the qory.yaml in a directory,
// [Exports.Stack] and [Exports.Module] find one export, and [Exports.Verify] checks that
// every export is there, which is how the publisher's own compose keeps the section true.
package exports

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/qoryai/forager/accesskey"
	"gopkg.in/yaml.v3"
)

// FileName is the configuration's file name, the qory.yaml the section is read from.
const FileName = "qory.yaml"

// AltFileName is the configuration's second name, read exactly as [FileName]; a
// directory contains one of the two.
const AltFileName = "harness.yaml"

// File returns the configuration file dir contains under either name, "" for none, and
// an error for a directory that contains both.
func File(dir string) (string, error) {
	var found string
	for _, name := range []string{FileName, AltFileName} {
		path := filepath.Join(dir, name)
		if !isFile(path) {
			continue
		}
		if found != "" {
			return "", BothFiles(dir)
		}
		found = path
	}
	return found, nil
}

// BothFiles is the refusal of the directory dir, as a text shows it, that contains the
// file under both names.
func BothFiles(dir string) error {
	return Refuse(fmt.Sprintf("Remove %s or %s.", FileName, AltFileName), HidePath(dir)+" contains both, and a directory contains one of the two.")
}

// APIVersion is the format version this qory writes and the newest it reads, the same one
// every document declares.
const APIVersion = "qory.dev/v1alpha1"

// RetiredAPIVersions maps each retired spelling of a version of the format qory reads to
// the version a document that declares it is read as. Every reader keeps the declared
// version beside the result, so a compose can report that the document wants its line
// rewritten.
var RetiredAPIVersions = map[string]string{"qory.ai/v1alpha1": APIVersion}

// ResolveAPIVersion returns the version a document declaring version is read as:
// [APIVersion] for itself and for a retired spelling of it, and for any other version an
// error that contains it and the ones read. A reader stores the result in the document's
// place and, when it differs from what the document declared, keeps the declared spelling
// beside it, so the compose can report which files want rewriting. A reader prefixes the
// error's [FilePlace] with the file, see [AtPath].
func ResolveAPIVersion(version string) (string, error) {
	if version == APIVersion {
		return version, nil
	}
	if current, ok := RetiredAPIVersions[version]; ok {
		return current, nil
	}
	return "", Refuse("Set apiVersion to "+APIVersion+".",
		fmt.Sprintf("This qory reads %s, and apiVersion is %s.", APIVersion, Value(version, true)),
		"apiVersion is in "+FilePlace+".")
}

// StackFileName and ModuleFileName are what an exported directory contains: a stack its
// qory-stack.yaml, a module its qory-module.yaml. PluginFileName is the manifest of a
// Claude Code plugin, relative to the plugin's folder.
const (
	StackFileName  = "qory-stack.yaml"
	ModuleFileName = "qory-module.yaml"
	PluginFileName = ".claude-plugin/plugin.json"
)

// IsModule reports whether a folder is a module: it has a qory-module.yaml, a
// .claude-plugin/plugin.json, or both. has reports whether the folder has the file at a
// path relative to it.
func IsModule(has func(name string) bool) bool {
	return has(ModuleFileName) || has(PluginFileName)
}

// DefaultStacksDir and DefaultModulesDir are where the exports are read from when dir
// is absent, relative to the repository root.
const (
	DefaultStacksDir  = "stacks"
	DefaultModulesDir = "modules"
)

// Dirs is the dir key: where the stacks and where the modules are, each relative to the
// repository root. In the file it is one string, the directory that contains stacks/ and
// modules/, or a map that sets each directory on its own.
type Dirs struct {
	// Stacks is the directory the exported stacks are under, one directory per stack.
	Stacks string `yaml:"stacks,omitempty"`
	// Modules is the directory the exported modules are under, one directory per module.
	Modules string `yaml:"modules,omitempty"`
}

// UnmarshalYAML accepts the string form, which appends stacks and modules to the one
// directory, and the map form, which sets each directory as it is.
func (d *Dirs) UnmarshalYAML(n *yaml.Node) error {
	if n.Kind == yaml.ScalarNode {
		var one string
		if err := n.Decode(&one); err != nil {
			return err
		}
		if one == "" {
			return Refuse("Set exports.dir to a directory relative to the repository root.", "exports.dir is empty.", "exports.dir is in "+FilePlace+".")
		}
		*d = Dirs{Stacks: filepath.Join(one, DefaultStacksDir), Modules: filepath.Join(one, DefaultModulesDir)}
		return nil
	}
	if n.Kind != yaml.MappingNode {
		return Refuse("Set exports.dir to one directory, or to a map of the stacks and modules directories.", "A directory contains stacks/ and modules/, and a map sets each directory.", "exports.dir is in "+FilePlace+".")
	}
	type plain Dirs
	var m plain
	if err := n.Decode(&m); err != nil {
		return err
	}
	for i := 0; i+1 < len(n.Content); i += 2 {
		if k := n.Content[i].Value; k != "stacks" && k != "modules" {
			return Refuse("Remove the key "+accesskey.ShownName(k, true)+" from exports.dir.", "A dir map has the keys stacks and modules.", "exports.dir is in "+FilePlace+".")
		}
	}
	*d = Dirs(m)
	return nil
}

// DirError is a directory of exports.dir, Dir, for the exports Key, stacks or modules,
// that is absolute or outside the repository.
type DirError struct {
	Key, Dir string
	file     string
}

// In is the error with file as the path of the document it is about, see [InFile].
func (e *DirError) In(file string) error {
	c := *e
	c.file = file
	return &c
}

func (e *DirError) Error() string { return e.text(true) }

// Hidden is the error's text without the directory, for a harness whose folders no text
// shows.
func (e *DirError) Hidden() string { return e.text(false) }

// text is the refusal: the fix, and the cause with the directory and the file when dir is
// set. The hidden form has neither, as [DirError.Hidden] says.
func (e *DirError) text(dir bool) string {
	cause := "exports.dir " + e.Key + " is not a directory inside the repository."
	if dir {
		cause = "exports.dir " + e.Key + " is " + Value(e.Dir, true) + ", which is not a directory inside the repository."
	}
	lines := []string{cause}
	if dir && e.file != "" {
		lines = append(lines, "exports.dir is in "+e.file+".")
	}
	return Refuse("Set the "+e.Key+" directory of exports.dir to a path inside the repository.", lines...).Error()
}

// Section is the exports key as written. A configuration reader embeds it, so a
// misspelled key inside it is refused with the rest of the file; [Section.Validate]
// checks what the decoder cannot.
type Section struct {
	// Dir is where the exports are, nil for the defaults.
	Dir *Dirs `yaml:"dir,omitempty"`
	// Stacks are the names of the exported stacks.
	Stacks []string `yaml:"stacks,omitempty"`
	// Modules are the exported modules, each a name, or a name and a path.
	Modules []ModuleEntry `yaml:"modules,omitempty"`
}

// ModuleEntry is one item of exports.modules: a name, which is read from the folder of
// that name under the modules directory, or a map {name: nextjs, path:
// plugins/nextjs}, which is read from the folder at path under the modules
// directory. A consumer selects either one by the name.
type ModuleEntry struct {
	// Name is the module's export name, one path segment.
	Name string `yaml:"name"`
	// Path is the module's folder relative to the modules directory, with forward
	// slashes, as written; "" for an entry written as a name.
	Path string `yaml:"path"`
	// mapped is set for an entry written as a map, which has to set Path.
	mapped bool
}

// UnmarshalYAML accepts the name form and the map form with the keys name and path.
func (m *ModuleEntry) UnmarshalYAML(n *yaml.Node) error {
	if n.Kind == yaml.ScalarNode {
		*m = ModuleEntry{}
		return n.Decode(&m.Name)
	}
	if n.Kind != yaml.MappingNode {
		return Refuse("Set each entry of exports.modules to a module name, or to a map with the keys name and path.", "A name is read from the folder of that name in the modules directory, and path sets another folder there.", "exports.modules is in "+FilePlace+".")
	}
	for i := 0; i+1 < len(n.Content); i += 2 {
		if k := n.Content[i].Value; k != "name" && k != "path" {
			return Refuse("Remove the key "+accesskey.ShownName(k, true)+" from exports.modules.", "A map in exports.modules has the keys name and path.", "exports.modules is in "+FilePlace+".")
		}
	}
	type plain ModuleEntry
	var p plain
	if err := n.Decode(&p); err != nil {
		return err
	}
	*m = ModuleEntry(p)
	m.mapped = true
	return nil
}

// validPath reports whether path is a folder below the modules directory as an entry
// writes it: relative, with one forward slash between folders, no slash at the end, and
// no "." or ".." folder.
func validPath(path string) bool {
	if path == "" || strings.HasPrefix(path, "/") || strings.Contains(path, `\`) || filepath.IsAbs(path) {
		return false
	}
	for _, part := range strings.Split(path, "/") {
		if part == "" || part == "." || part == ".." {
			return false
		}
	}
	return true
}

// Validate refuses a section that lists nothing and sets no directory, a module map
// without a name, a name that is not one path segment, a name listed twice, a module path
// that is not a folder below the modules directory, and a directory that is absolute,
// empty or outside the repository.
func (s *Section) Validate() error {
	if s.Dir == nil && len(s.Stacks) == 0 && len(s.Modules) == 0 {
		return Refuse("List stacks or modules under exports, or set exports.dir.", "exports lists no stacks and no modules.", "exports is in "+FilePlace+".")
	}
	if s.Dir != nil {
		for _, d := range []struct{ key, dir string }{{"stacks", s.Dir.Stacks}, {"modules", s.Dir.Modules}} {
			if d.dir == "" {
				return Refuse("Set the "+d.key+" directory of exports.dir.", "exports.dir sets no "+d.key+" directory, and the map form sets both.", "exports.dir is in "+FilePlace+".")
			}
			clean := filepath.Clean(d.dir)
			if filepath.IsAbs(d.dir) || clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
				return &DirError{Key: d.key, Dir: d.dir}
			}
		}
	}
	for _, m := range s.Modules {
		if m.mapped && m.Name == "" {
			return Refuse("Add a name to each map in exports.modules.", "A map in exports.modules has the keys name and path.", "exports.modules is in "+FilePlace+".")
		}
	}
	for _, list := range []struct {
		key   string
		names []string
	}{{"stacks", s.Stacks}, {"modules", s.moduleNames()}} {
		seen := map[string]bool{}
		for _, name := range list.names {
			if !Segment(name) {
				return Refuse("Set each name in exports."+list.key+" to one path segment.", "exports."+list.key+" lists "+accesskey.ShownName(name, true)+". A name contains no slash, backslash, @, or leading dot.", "exports."+list.key+" is in "+FilePlace+".")
			}
			if seen[name] {
				return Refuse("List "+accesskey.ShownName(name, false)+" once in exports."+list.key+".", "exports."+list.key+" lists it twice.", "exports."+list.key+" is in "+FilePlace+".")
			}
			seen[name] = true
		}
	}
	for _, m := range s.Modules {
		name := accesskey.ShownName(m.Name, false)
		if m.mapped && m.Path == "" {
			return Refuse("Set the path of "+name+" in exports.modules to a folder in the modules directory.", "A map in exports.modules needs a path.", "exports.modules is in "+FilePlace+".")
		}
		if m.mapped && !validPath(m.Path) {
			return Refuse("Set the path of "+name+" in exports.modules to a folder in the modules directory.",
				"exports.modules sets the path of "+name+" to "+Value(m.Path, true)+`. A path is relative to the modules directory, separates its folders with one /, does not end with /, and has no "." or ".." folder.`,
				"exports.modules is in "+FilePlace+".")
		}
	}
	return nil
}

// moduleNames are the names of the exported modules, in the order the section lists
// them.
func (s *Section) moduleNames() []string {
	if s.Modules == nil {
		return nil
	}
	names := make([]string, len(s.Modules))
	for i, m := range s.Modules {
		names[i] = m.Name
	}
	return names
}

// At returns the section resolved for the repository rooted at root, whose qory.yaml is
// file: the directories defaulted, each relative to root.
func (s *Section) At(root, file string) *Exports {
	e := &Exports{Root: root, File: file, Stacks: s.Stacks, Modules: s.moduleNames(), Dir: Dirs{Stacks: DefaultStacksDir, Modules: DefaultModulesDir}}
	for _, m := range s.Modules {
		if m.Path != "" {
			if e.Paths == nil {
				e.Paths = map[string]string{}
			}
			e.Paths[m.Name] = m.Path
		}
	}
	if s.Dir != nil {
		e.Dir = Dirs{Stacks: filepath.Clean(s.Dir.Stacks), Modules: filepath.Clean(s.Dir.Modules)}
	}
	return e
}

// Exports is what one repository publishes, read from its qory.yaml and resolved.
type Exports struct {
	// Root is the repository root the directories are relative to.
	Root string
	// File is the qory.yaml the section was read from.
	File string
	// Stacks and Modules are the exported names, in the order the file lists them.
	Stacks  []string
	Modules []string
	// Paths are the folders of the modules listed with a path, by name, each relative to
	// Dir.Modules with forward slashes, as written. A module without one is the folder of
	// its name.
	Paths map[string]string
	// Dir is where the exports are, relative to Root, defaulted when the file sets none.
	Dir Dirs
}

// Stack returns the directory of the exported stack, relative to [Exports.Root], and an
// error that lists the stacks the repository exports when name is not one of them.
func (e *Exports) Stack(name string) (string, error) {
	if !contains(e.Stacks, name) {
		return "", fmt.Errorf("exports no stack named %s; %s", accesskey.ShownName(name, false), listText("stacks", e.Stacks))
	}
	return filepath.Join(e.Dir.Stacks, name), nil
}

// Module returns the directory of the exported module, relative to [Exports.Root], and an
// error that lists the modules the repository exports when name is not one of them.
func (e *Exports) Module(name string) (string, error) {
	if !contains(e.Modules, name) {
		return "", fmt.Errorf("exports no module named %s; %s", accesskey.ShownName(name, false), listText("modules", e.Modules))
	}
	return e.ModuleDir(name), nil
}

// ModuleDir is the folder of the module name, relative to [Exports.Root], whether or not
// the section lists it: the folder at its path under Dir.Modules for a module listed with
// a path, else the folder of the name. A stack reads a module it lists without a source
// from there.
func (e *Exports) ModuleDir(name string) string {
	if path, ok := e.Paths[name]; ok {
		return filepath.Join(e.Dir.Modules, filepath.FromSlash(path))
	}
	return filepath.Join(e.Dir.Modules, name)
}

// Verify checks that every export is there: a qory-stack.yaml in each stack's directory,
// a file that makes it a module in each module's, see [IsModule]. The error contains the
// file that is missing and the export that wants it. A module whose folder has a
// process.yaml at its root, a factory, has that file checked too, as
// [Exports.checkProcess] describes.
func (e *Exports) Verify() error {
	for _, name := range e.Stacks {
		dir, _ := e.Stack(name)
		if !isFile(filepath.Join(e.Root, dir, StackFileName)) {
			return Refuse(fmt.Sprintf("Add %s to the directory of an export, or remove the export from exports.stacks.", StackFileName),
				fmt.Sprintf("exports.stacks lists %s, and %s contains no %s.", accesskey.ShownName(name, false), HidePath(dir), StackFileName),
				"exports.stacks is in "+HidePath(e.File)+".")
		}
	}
	for _, name := range e.Modules {
		dir, _ := e.Module(name)
		if !IsModule(func(name string) bool { return isFile(filepath.Join(e.Root, dir, filepath.FromSlash(name))) }) {
			return Refuse(fmt.Sprintf("Add %s or %s to the module, or remove its export.", ModuleFileName, PluginFileName),
				fmt.Sprintf("exports.modules lists %s, and %s contains neither %s nor %s.", accesskey.ShownName(name, false), HidePath(dir), ModuleFileName, PluginFileName),
				"exports.modules is in "+HidePath(e.File)+".")
		}
		if err := e.VerifyProcess(dir); err != nil {
			return err
		}
	}
	return nil
}

// VerifyProcess checks the process.yaml at the root of the module folder dir, relative to
// [Exports.Root], as [Exports.Verify] checks that of each exported module: nil for a
// folder with no such file.
func (e *Exports) VerifyProcess(dir string) error {
	data, file, err := e.readProcess(dir)
	if err != nil || data == nil {
		return err
	}
	return e.checkProcess(file, data)
}

// document is what [Read] decodes: the apiVersion and the exports section, with every
// other key of the file collected and left unread, so the section is checked strictly
// and the rest of the file is the configuration reader's to check.
type document struct {
	APIVersion string         `yaml:"apiVersion"`
	Qory       string         `yaml:"qory,omitempty"`
	Exports    *Section       `yaml:"exports,omitempty"`
	Rest       map[string]any `yaml:",inline"`
}

// Read reads the exports section of the qory.yaml in root, under either of its names,
// and returns it resolved, or nil when root contains no such file or the file has no
// exports section. A file that cannot be decoded, one with another apiVersion, and a
// section that does not validate are errors that contain the file; a file that declares
// no apiVersion is read as [APIVersion], the newest format, as the configuration reads
// it.
func Read(root string) (*Exports, error) {
	doc, file, err := read(root)
	if err != nil || doc == nil || doc.Exports == nil {
		return nil, err
	}
	if err := doc.Exports.Validate(); err != nil {
		return nil, AtPath(file, err)
	}
	return doc.Exports.At(root, file), nil
}

// Range returns the qory key of the qory.yaml in root as the file writes it, "" when
// root contains no such file or the file sets no range. It is the range every stack the
// repository delivers must satisfy, joined with the stack's own by the stack reader, so
// the repository states its floor once. Range does not parse the value; the stack reader
// parses it and reports the file.
func Range(root string) (value, file string, err error) {
	doc, file, err := read(root)
	if err != nil || doc == nil {
		return "", "", err
	}
	return doc.Qory, file, nil
}

// read decodes the qory.yaml in root, under either of its names, and returns it with
// its path, or nil for a root without one. The apiVersion is resolved as the
// configuration resolves it.
func read(root string) (*document, string, error) {
	file, err := File(root)
	if err != nil || file == "" {
		return nil, "", err
	}
	data, err := os.ReadFile(file)
	if err != nil {
		return nil, "", ReadError(file, err)
	}
	if err := RefuseAliases(file, data); err != nil {
		return nil, "", err
	}
	var doc document
	dec := yaml.NewDecoder(strings.NewReader(string(data)))
	dec.KnownFields(true)
	if err := dec.Decode(&doc); err != nil && !errors.Is(err, io.EOF) {
		return nil, "", DecodeError(file, err)
	}
	if doc.APIVersion == "" {
		doc.APIVersion = APIVersion
	}
	if doc.APIVersion, err = ResolveAPIVersion(doc.APIVersion); err != nil {
		return nil, "", AtPath(file, err)
	}
	return &doc, file, nil
}

// UnknownKey is the decoder's report of a key a document has no field for: the line,
// when the decoder gives one, and the key's name, which may contain a space. The report
// contains the Go type, which the message a person reads leaves out.
var UnknownKey = regexp.MustCompile(`(line \d+: )?field (.+) not found in type \S+`)

// definedTwice is the decoder's report of a mapping key written twice, which quotes the
// key as a Go string, and the line it was first written at.
var definedTwice = regexp.MustCompile(`mapping key "(?:[^"\\]|\\.)*" already defined at line (\d+)`)

// entryLine is the line at the start of one of the decoder's refusals of a value, and
// unknownKeyAt the same of its refusal of an unknown key; syntaxLine is the line of the
// decoder's refusal of the file's syntax.
var (
	entryLine    = regexp.MustCompile(`^line (\d+): `)
	unknownKeyAt = regexp.MustCompile(`^line (\d+): field `)
	syntaxLine   = regexp.MustCompile(`^yaml: line (\d+):`)
)

// InFile is an error whose text contains the path of the file it is about. In returns
// the error with that path set; [DecodeError] returns it so, without the path in front.
type InFile interface {
	error
	In(file string) error
}

// DecodeError prefixes a decode error with path, except an [InFile], which it returns
// with path inside its text. An unknown key is reported by
// [KeyNotRead] as one the file at path does not read, with the decoder's line number
// when it gives one. A key written twice whose name contains an access key secret or a
// run key is reported in the decoder's words without the name. Any other error is
// returned as the decoder wrote it, unless its text still contains an access key secret
// or a run key, as a key whose name has a newline in it does: then [withoutSecrets]
// says it.
func DecodeError(path string, err error) error {
	path = HidePath(path)
	var in InFile
	if errors.As(err, &in) {
		return in.In(path)
	}
	text := err.Error()
	rest := " " + filepath.Base(path) + " reads"
	if m := UnknownKey.FindStringSubmatch(text); m != nil {
		return unknownKeyRefusal(path, m[1], KeyNotRead(m[2], rest))
	}
	hidden := hideDefinedTwice(text)
	if accesskey.ContainsSecret(hidden) {
		return withoutSecrets(path, rest, err)
	}
	r := decoderRefusal(path, hidden, err)
	if hidden != text {
		return r
	}
	// The text has the decoder's words as they are, so the error may unwrap to the decoder's.
	return &decodeRefusal{r, err}
}

// fixes of a refusal of a decode error: the key the file does not read, a key written
// twice, the syntax of the file, a value of the wrong type, and any other.
const (
	fixTwice  = "Remove the key that is written twice."
	fixSyntax = "Correct the YAML syntax of the file."
	fixType   = "Set each value in the file to the type its key takes."
)

// fixOther is the fix of the refusal of an error that no other fix fits: correct the file,
// by its name without the folders.
func fixOther(path string) string { return "Correct " + filepath.Base(path) + "." }

// fixKey is the fix of the refusal of a key that the file at path does not read.
func fixKey(path string) string {
	return "Remove the key, or rename it to one " + filepath.Base(path) + " reads."
}

// unknownKeyRefusal is the refusal of a key the file at path does not read, with text,
// [KeyNotRead]'s words, as its cause, and the decoder's "line N: " prefix as its place.
func unknownKeyRefusal(path, linePrefix, text string) error {
	where := "The file is " + path + "."
	if m := entryLine.FindStringSubmatch(linePrefix); m != nil {
		where = "It is at line " + m[1] + " of " + path + "."
	}
	return Refuse(fixKey(path), sentenceOf(text), where)
}

// decoderRefusal is the refusal of the decoder's error err, whose text with a secret
// left out is text, for the file at path: the fix by the kind of the error, the
// decoder's entries as the cause, and the file.
func decoderRefusal(path, text string, err error) *Refusal {
	var te *yaml.TypeError
	typed := errors.As(err, &te)
	var lines []string
	for _, l := range strings.Split(text, "\n") {
		if l = strings.TrimSpace(strings.TrimPrefix(l, "yaml: ")); l != "" && l != "unmarshal errors:" {
			lines = append(lines, sentenceOf(l))
		}
	}
	fix := fixOther(path)
	switch {
	case strings.Contains(text, "already defined at line"):
		fix = fixTwice
	case typed:
		fix = fixType
	case syntaxLine.MatchString(text):
		fix = fixSyntax
	}
	return Refuse(fix, append(lines, "The file is "+path+".")...)
}

// sentenceOf is s as a sentence: its first letter in upper case, and a full stop at its
// end when it has none.
func sentenceOf(s string) string {
	if s == "" {
		return s
	}
	s = strings.ToUpper(s[:1]) + s[1:]
	if strings.HasSuffix(s, ".") {
		return s
	}
	return s + "."
}

// hideDefinedTwice is text with each of the decoder's reports of a key written twice
// whose name contains an access key secret or a run key said without the name.
func hideDefinedTwice(text string) string {
	return definedTwice.ReplaceAllStringFunc(text, func(m string) string {
		if !accesskey.ContainsSecret(m) {
			return m
		}
		return definedTwice.ReplaceAllString(m, "mapping key already defined at line $1")
	})
}

// cannotRead is what a refusal says in place of the decoder's message when that message
// contains an access key secret, a run key, a run code or an enrolment code.
const cannotRead = "qory cannot read the value here. The YAML decoder's message contains an access key secret, a run key, a run code, or an enrolment code, so qory does not print it."

// withoutSecrets is err, a decode error of the file at path whose text contains an
// access key secret or a run key, said without them. Each of the decoder's refusals of
// a value that contains one is its line and [cannotRead], or, for an unknown key, its
// line and [KeyNotRead]'s words with rest; each that contains none keeps the decoder's
// words. When any keeps them, the error is the decoder's list of refusals with those
// entries; when none does, it is the first unknown key, or else the one entry, or else
// the decoder's list of the entries. A refusal of the file's syntax is its line and
// [cannotRead], and any other error the path and cannotRead. When err wraps the
// decoder's message in words of qory's own, as a list of runtimes does, the refusal keeps
// those words in front, unless they contain an access key secret or a run key too.
func withoutSecrets(path, rest string, err error) error {
	var words []string
	if inner := errors.Unwrap(err); inner != nil {
		if w, ok := strings.CutSuffix(err.Error(), inner.Error()); ok && w != "" && !accesskey.ContainsSecret(w) {
			words = []string{sentenceOf(strings.TrimSuffix(w, ": "))}
		}
	}
	refuse := func(fix string, lines ...string) error {
		return Refuse(fix, append(append(words, lines...), "The file is "+path+".")...)
	}
	var te *yaml.TypeError
	if !errors.As(err, &te) {
		if m := syntaxLine.FindStringSubmatch(err.Error()); m != nil {
			return refuse(fixSyntax, "Line "+m[1]+": "+cannotRead)
		}
		return refuse(fixOther(path), cannotRead)
	}
	var entries, lines []string
	unknown, kept := "", false
	for _, e := range te.Errors {
		e = hideDefinedTwice(e)
		if !accesskey.ContainsSecret(e) {
			entries, kept = append(entries, sentenceOf(e)), true
			continue
		}
		if m := unknownKeyAt.FindStringSubmatch(e); m != nil {
			// The entry contains a secret, so KeyNotRead leaves it out.
			e = "line " + m[1] + ": " + KeyNotRead(e, rest)
			if unknown == "" {
				unknown = e
			}
		} else if m := entryLine.FindStringSubmatch(e); m != nil {
			e = "line " + m[1] + ": " + cannotRead
			lines = append(lines, e)
		} else {
			continue
		}
		entries = append(entries, sentenceOf(e))
	}
	lines = slices.Compact(lines)
	switch {
	case kept:
		fix := fixType
		if slices.ContainsFunc(entries, func(e string) bool { return strings.Contains(e, "already defined at line") }) {
			fix = fixTwice
		}
		return refuse(fix, entries...)
	case unknown != "":
		return refuse(fixKey(path), sentenceOf(unknown))
	case len(lines) == 1:
		return refuse(fixType, sentenceOf(lines[0]))
	case len(lines) > 1:
		out := make([]string, len(lines))
		for i, l := range lines {
			out[i] = sentenceOf(l)
		}
		return refuse(fixType, out...)
	}
	return refuse(fixOther(path), cannotRead)
}

// KeyNotRead is the refusal of the key name where no key of that name is read: "key",
// the name quoted, "is not one" and rest, as in key "x" is not one qory.yaml reads.
// When the name contains an access key secret or a run key, as
// [accesskey.ContainsSecret] reports one, the refusal leaves the name out, so it does
// not contain the secret.
func KeyNotRead(name, rest string) string {
	if accesskey.ContainsSecret(name) {
		return "key is not one" + rest
	}
	return fmt.Sprintf("key %q is not one%s", name, rest)
}

// word is one word of a message for [HideName]: a string quoted as Go's %q quotes one,
// with its quotes, or what stands between spaces and quotes.
var word = regexp.MustCompile(`"(?:[^"\\]|\\.)*"|[^\s"]+`)

// HideName is text with each word that contains name, or that contains an access key
// secret or a run key in any letter case, printed as [accesskey.ShownName] prints it
// unquoted, when name contains an access key secret or a run key; text as it is when
// name contains neither. A word is a program's name or path, a name another program's
// message quotes, or such a name cut short, and the colons, semicolons and commas at its
// end stay after the phrase.
func HideName(text, name string) string {
	if !accesskey.ContainsSecret(name) {
		return text
	}
	return word.ReplaceAllStringFunc(text, func(w string) string {
		if !strings.Contains(w, name) && !accesskey.ContainsSecret(w) {
			return w
		}
		end := strings.TrimRight(w, ":;,")
		return accesskey.ShownName(end, false) + w[len(end):]
	})
}

// HideError is err with its text printed as [HidePath] prints it, when the text contains
// an access key secret or a run key. The result unwraps to err, so a caller still matches
// a [*fs.PathError] or another error under it. An error with no secret, and nil, are
// returned as they are.
func HideError(err error) error {
	if err == nil || !accesskey.ContainsSecret(err.Error()) {
		return err
	}
	return hiddenError{HidePath(err.Error()), err}
}

// hiddenError is an error whose text contains a secret, with the text [HideError]
// prints.
type hiddenError struct {
	text string
	err  error
}

// Error is the text with the secret left out.
func (e hiddenError) Error() string { return e.text }

// Unwrap returns the error whose text contains the secret.
func (e hiddenError) Unwrap() error { return e.err }

// HidePath is text with each segment of a path, between slashes, that contains an access
// key secret or a run key printed as [accesskey.ShownName] prints it unquoted, as in
// /root/modules/(a name that contains an access key secret)/qory-module.yaml. A word
// without a slash is one segment. The quotes around a segment, and the colons,
// semicolons and commas after it, stay around the phrase.
func HidePath(text string) string {
	return word.ReplaceAllStringFunc(text, func(w string) string {
		if !accesskey.ContainsSecret(w) {
			return w
		}
		segments := strings.Split(w, "/")
		for i, s := range segments {
			if accesskey.ContainsSecret(s) {
				name := strings.TrimLeft(strings.TrimRight(s, `:;,"'`), `"'`)
				start := strings.Index(s, name)
				segments[i] = s[:start] + accesskey.ShownName(name, false) + s[start+len(name):]
			}
		}
		return strings.Join(segments, "/")
	})
}

// RefuseAliases fails on the first YAML alias in the file at path, a *name or a <<: *name
// merge; an anchor alone copies nothing and stands. The file's readers other than qory
// refuse an alias, since a few hundred bytes of them chained can expand to gigabytes, and
// read such a file as unreadable without a word to its author. qory refuses the alias
// too, so the file fails where it is written. When the anchor's name contains an access
// key secret or a run key, the refusal says "the value" in place of the alias, and its
// line places the alias. A file that does not parse is left to the decoder, which
// reports why.
func RefuseAliases(path string, data []byte) error {
	var doc yaml.Node
	if yaml.Unmarshal(data, &doc) != nil {
		return nil
	}
	if a := firstAlias(&doc); a != nil {
		alias := "*" + a.Value
		if accesskey.ContainsSecret(a.Value) {
			// The line places the alias, and the anchor's name is left out.
			alias = "The value"
		}
		return Refuse("Write the value out in full in place of the YAML alias.", fmt.Sprintf("%s at line %d is a YAML alias, which %s may not contain.", alias, a.Line, filepath.Base(path)), "The file is "+HidePath(path)+".")
	}
	return nil
}

// firstAlias returns the first alias node under n in document order, nil for none. The
// node tree holds an alias as one node, so the walk is as long as the file however far
// the aliases would expand.
func firstAlias(n *yaml.Node) *yaml.Node {
	if n.Kind == yaml.AliasNode {
		return n
	}
	for _, c := range n.Content {
		if a := firstAlias(c); a != nil {
			return a
		}
	}
	return nil
}

// Segment reports whether name is one plain path segment: no separator of either kind, no
// leading dot, and no "@", the rule a module name follows.
func Segment(name string) bool {
	return name != "" && !strings.ContainsAny(name, `/\@`) && !strings.HasPrefix(name, ".")
}

func contains(names []string, name string) bool {
	for _, n := range names {
		if n == name {
			return true
		}
	}
	return false
}

// listText lists the exports of one kind for a message, "exports no stacks" for none.
func listText(kind string, names []string) string {
	if len(names) == 0 {
		return "it exports no " + kind
	}
	return kind + ": " + strings.Join(accesskey.ShownNames(names), ", ")
}

// isFile reports whether a regular file, or a link to one, is at path.
func isFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}
