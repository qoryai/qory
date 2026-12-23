package image_test

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// TestTheAgentImageCopiesEachGrammar reads images/agent/parsers/grammars.json: each
// language has its file <language>.wasm, at least one extension that starts with a dot
// and at least one comment type, and no other member. The parsers stage of the agent
// image's Dockerfile copies exactly these files into grammars/, and the LICENSE of the
// package of each, and of web-tree-sitter, to grammars/licenses/<package>.txt; its check
// loads each grammar in the image.
func TestTheAgentImageCopiesEachGrammar(t *testing.T) {
	for _, name := range []string{"HOME", "XDG_CONFIG_HOME", "XDG_STATE_HOME", "XDG_CACHE_HOME", "XDG_DATA_HOME"} {
		t.Setenv(name, t.TempDir())
	}
	agent := filepath.Join("..", "..", "images", "agent")
	data, err := os.ReadFile(filepath.Join(agent, "parsers", "grammars.json"))
	if err != nil {
		t.Fatal(err)
	}
	var grammars map[string]struct {
		File         string   `json:"file"`
		Extensions   []string `json:"extensions"`
		CommentTypes []string `json:"comment_types"`
	}
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	if err := d.Decode(&grammars); err != nil {
		t.Fatalf("Fix parsers/grammars.json: %v", err)
	}
	var want []string
	for lang, g := range grammars {
		if g.File != lang+".wasm" {
			t.Errorf("Set file of %s to %s.wasm in parsers/grammars.json. It is %q.", lang, lang, g.File)
		}
		if len(g.Extensions) == 0 || slices.ContainsFunc(g.Extensions, func(e string) bool { return len(e) < 2 || e[0] != '.' }) {
			t.Errorf("Give %s extensions that start with a dot, such as .go, in parsers/grammars.json. It has %q.", lang, g.Extensions)
		}
		if len(g.CommentTypes) == 0 || slices.Contains(g.CommentTypes, "") {
			t.Errorf("Give %s its comment node types in parsers/grammars.json. It has %q.", lang, g.CommentTypes)
		}
		want = append(want, g.File)
	}
	dockerfile, err := os.ReadFile(filepath.Join(agent, "Dockerfile"))
	if err != nil {
		t.Fatal(err)
	}
	// A .wasm comes from an npm package in node_modules, or from a stage's /out folder
	// named after the project; the package is the name of the folder that holds it.
	var got []string
	packages := []string{"web-tree-sitter"}
	for _, m := range regexp.MustCompile(`(?m)^(?: && cp node_modules|COPY --from=\S+ /out)/(?:@[^/\s]+/)?([^/\s]+)/[^/\s]+\.wasm (?:/opt/qory/parsers/)?grammars/(\S+?)(?: \\)?$`).FindAllSubmatch(dockerfile, -1) {
		packages = append(packages, string(m[1]))
		got = append(got, string(m[2]))
	}
	for _, pkg := range packages {
		license := "grammars/licenses/" + pkg + ".txt"
		if !regexp.MustCompile(`(?m)/LICENSE \S*` + regexp.QuoteMeta(license) + `( \\)?$|^COPY \S+ /opt/qory/parsers/` + regexp.QuoteMeta(license) + `$`).Match(dockerfile) {
			t.Errorf("Copy the LICENSE of %s to /opt/qory/parsers/%s in images/agent/Dockerfile.", pkg, license)
		}
	}
	for _, m := range regexp.MustCompile(`(?m)^COPY (parsers/licenses/\S+) `).FindAllSubmatch(dockerfile, -1) {
		if _, err := os.Stat(filepath.Join(agent, string(m[1]))); err != nil {
			t.Errorf("Add images/agent/%s, which the Dockerfile copies: %v", m[1], err)
		}
	}
	slices.Sort(want)
	slices.Sort(got)
	if !slices.Equal(got, want) {
		t.Errorf("Copy the file of each grammar of parsers/grammars.json into grammars/ in images/agent/Dockerfile, and no other.\nIt copies %s, grammars.json names %s.", strings.Join(got, " "), strings.Join(want, " "))
	}
}
