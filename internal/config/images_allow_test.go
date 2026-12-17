package config_test

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/qoryai/forager/session"
	"github.com/santhosh-tekuri/jsonschema/v6"
	"gopkg.in/yaml.v3"

	"github.com/qoryai/qory/internal/config"
)

// TestForagerFileReadsTheImagesAllow reads wall.images_allow in the file's order, as
// written, a prefix written twice included, as Forager takes it, and lists it in one
// row; absent, null or empty, it allows nothing and has no row.
func TestForagerFileReadsTheImagesAllow(t *testing.T) {
	hermetic(t)
	want := []string{"registry.example/agents/", "registry.example/tools/go@", "ghcr.io/acme", "registry.example:5000", "ghcr.io/acme"}
	path := foragerFile(t, "wall:\n  adapter: docker\n  image: example.com/agent:1\n  images_allow:\n    - "+strings.Join(want, "\n    - ")+"\n")
	c, err := config.Load(t.TempDir(), true)
	if err != nil {
		t.Fatal(err)
	}
	if got := c.Forager.Wall.ImagesAllow; !slices.Equal(got, want) {
		t.Errorf("wall.images_allow read as %q, want %q", got, want)
	}
	var found bool
	for _, row := range c.Rows() {
		if row.Key == "wall.images_allow" {
			found = true
			if row.Value != strings.Join(want, ", ") || row.Origin != path {
				t.Errorf("the row is %+v", row)
			}
		}
	}
	if !found {
		t.Error("no row of wall.images_allow")
	}
	for _, body := range []string{"", "\n  images_allow:\n", "\n  images_allow: []\n"} {
		foragerFile(t, "wall:\n  adapter: docker\n  image: example.com/agent:1"+body+"\n")
		c, err := config.Load(t.TempDir(), true)
		if err != nil {
			t.Fatalf("%q: %v", body, err)
		}
		if len(c.Forager.Wall.ImagesAllow) != 0 {
			t.Errorf("%q: wall.images_allow read as %q", body, c.Forager.Wall.ImagesAllow)
		}
		for _, row := range c.Rows() {
			if row.Key == "wall.images_allow" {
				t.Errorf("%q: a row %+v", body, row)
			}
		}
	}
}

// TestForagerFileRefusesAnImagesAllowEntry is every refusal of wall.images_allow, each
// naming the file, the key and the entry's index and never the entry: what Forager
// refuses, an empty entry, *, and one that is not the start of a reference pinned by
// digest in lower case up to a whole part of it, an entry that is neither a string nor a
// mapping, and what is not a list.
func TestForagerFileRefusesAnImagesAllowEntry(t *testing.T) {
	hermetic(t)
	const notPrefix = "to the start of an image reference pinned by digest, in lower case.\n  The start is a whole part of it: a registry, a name, or a path ending in a slash, or a name and its @. The entry is not one.\n  wall.images_allow is in {path}."
	wall := "wall:\n  adapter: docker\n  image: example.com/agent:1\n  images_allow: "
	for _, c := range []struct{ body, want string }{
		{wall + "[registry.example/, \"\"]\n", "Set wall.images_allow[1] " + notPrefix},
		{wall + "[\"*\"]\n", "Set wall.images_allow[0] " + notPrefix},
		{wall + "[Registry.Example/" + marker + "]\n", "Set wall.images_allow[0] " + notPrefix},
		{wall + "[\"registry.example/" + strings.ToLower(marker) + ":1\"]\n", "Set wall.images_allow[0] " + notPrefix},
		{wall + "[\"registry.example/" + strings.ToLower(marker) + "@sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef\"]\n", "Set wall.images_allow[0] " + notPrefix},
		{wall + "[\"https://registry.example/" + strings.ToLower(marker) + "/\"]\n", "Set wall.images_allow[0] " + notPrefix},
		{wall + "[\"registry.example/" + strings.ToLower(marker) + "-\"]\n", "Set wall.images_allow[0] " + notPrefix},
		{wall + "[registry.example/, [" + marker + "]]\n", "Set wall.images_allow[1] " + notPrefix},
		{wall + "registry.example/" + marker + "\n", "Set wall.images_allow to a list.\n  wall.images_allow is not a list.\n  It is at line 4 of {path}."},
	} {
		path := foragerFile(t, c.body)
		_, err := config.Load(t.TempDir(), true)
		if err == nil || err.Error() != strings.ReplaceAll(c.want, "{path}", path) {
			t.Errorf("%q: %v, want %q", c.body, err, strings.ReplaceAll(c.want, "{path}", path))
		}
		if err != nil && strings.Contains(strings.ToLower(err.Error()), strings.ToLower(marker)) {
			t.Errorf("%q: the refusal holds the value: %v", c.body, err)
		}
	}
}

// TestTheForagerSchemaTakesTheImagesAllow holds forager.schema.json to what the reader
// takes of wall.images_allow: a list of prefixes passes it, a prefix written twice
// among them, as Forager takes one, and mapping entries with a prefix, a runtime and
// docker; what is not a list, a list in a list, an empty entry, *, one in upper case, a
// mapping with docker and no runtime, with an unknown key or with no prefix fail it.
func TestTheForagerSchemaTakesTheImagesAllow(t *testing.T) {
	schema, err := jsonschema.NewCompiler().Compile(filepath.Join("..", "..", "contracts", "harness", "v1", "forager.schema.json"))
	if err != nil {
		t.Fatal(err)
	}
	wall := "wall:\n  adapter: docker\n  image: example.com/agent:1\n  images_allow: "
	for _, c := range []struct {
		body  string
		valid bool
	}{
		{wall + "[registry.example/agents/, registry.example/tools/go@, ghcr.io/acme, \"registry.example:5000\"]\n", true},
		{wall + "[]\n", true},
		{wall + "registry.example/\n", false},
		{wall + "[\"\"]\n", false},
		{wall + "[\"*\"]\n", false},
		{wall + "[Registry.Example/]\n", false},
		{wall + "[[registry.example/]]\n", false},
		{wall + "[registry.example/, registry.example/]\n", true},
		{wall + "[registry.example/tools/, {prefix: registry.example/org/, runtime: sysbox-runc, docker: true}, {prefix: ghcr.io/acme/}]\n", true},
		{wall + "[{prefix: registry.example/org/, docker: true}]\n", false},
		{wall + "[{prefix: registry.example/org/, image: x}]\n", false},
		{wall + "[{runtime: sysbox-runc}]\n", false},
		{wall + "[{prefix: Registry.Example/}]\n", false},
	} {
		var doc any
		if err := yaml.Unmarshal([]byte(c.body), &doc); err != nil {
			t.Fatal(err)
		}
		if err := schema.Validate(doc); (err == nil) != c.valid {
			t.Errorf("%q: %v, want valid %v", c.body, err, c.valid)
		}
	}
}

// TestForagerFileReadsImagesAllowEntriesWithARuntime reads a list of both forms: the
// strings go to ImagesAllow and the mappings to ImagePrefixes, each in the file's order,
// and the row shows the strings, then each mapping with its runtime and docker.
func TestForagerFileReadsImagesAllowEntriesWithARuntime(t *testing.T) {
	hermetic(t)
	path := foragerFile(t, "wall:\n  adapter: docker\n  image: example.com/agent:1\n  images_allow:\n"+
		"    - registry.example/tools/\n"+
		"    - prefix: registry.example/org/\n      runtime: sysbox-runc\n      docker: true\n"+
		"    - ghcr.io/acme\n"+
		"    - {prefix: ghcr.io/other/, runtime: runsc}\n"+
		"    - {prefix: ghcr.io/plain/, docker: false}\n")
	c, err := config.Load(t.TempDir(), true)
	if err != nil {
		t.Fatal(err)
	}
	w := c.Forager.Wall
	if want := []string{"registry.example/tools/", "ghcr.io/acme"}; !slices.Equal(w.ImagesAllow, want) {
		t.Errorf("ImagesAllow is %q, want %q", w.ImagesAllow, want)
	}
	wantPrefixes := []session.ImagePrefix{
		{Prefix: "registry.example/org/", Runtime: "sysbox-runc", Docker: true},
		{Prefix: "ghcr.io/other/", Runtime: "runsc"},
		{Prefix: "ghcr.io/plain/"},
	}
	if !slices.Equal(w.ImagePrefixes, wantPrefixes) {
		t.Errorf("ImagePrefixes is %+v, want %+v", w.ImagePrefixes, wantPrefixes)
	}
	if want := []string{"registry.example/tools/", "ghcr.io/acme", "registry.example/org/", "ghcr.io/other/", "ghcr.io/plain/"}; !slices.Equal(w.AllowedPrefixes(), want) {
		t.Errorf("AllowedPrefixes is %q, want %q", w.AllowedPrefixes(), want)
	}
	want := "registry.example/tools/, ghcr.io/acme, registry.example/org/ (runtime sysbox-runc, docker), ghcr.io/other/ (runtime runsc), ghcr.io/plain/"
	var found bool
	for _, row := range c.Rows() {
		if row.Key == "wall.images_allow" {
			found = true
			if row.Value != want || row.Origin != path {
				t.Errorf("the row is %+v, want the value %q", row, want)
			}
		}
	}
	if !found {
		t.Error("no row of wall.images_allow")
	}
}

// TestForagerFileRefusesAnImagesAllowEntryWithARuntime is each refusal of a mapping entry
// of wall.images_allow, by the entry's index in the whole list and never with a value: no
// prefix, a bad prefix, runtime or docker, docker without a runtime, an unknown key or a
// key written twice, and a prefix that a string entry or another mapping entry has.
func TestForagerFileRefusesAnImagesAllowEntryWithARuntime(t *testing.T) {
	hermetic(t)
	const where = "\n  wall.images_allow is in {path}."
	wall := "wall:\n  adapter: docker\n  image: example.com/agent:1\n  images_allow: "
	lower := strings.ToLower(marker)
	for _, c := range []struct{ body, want string }{
		{wall + "[registry.example/, {runtime: sysbox-runc}]\n",
			"Set wall.images_allow[1].prefix to the start of an image reference pinned by digest.\n  wall.images_allow[1].prefix is required." + where},
		{wall + "[{prefix: Registry.Example/" + marker + "}]\n",
			"Set wall.images_allow[0].prefix to the start of an image reference pinned by digest, in lower case.\n  The start is a whole part of it: a registry, a name, or a path ending in a slash, or a name and its @. The entry is not one." + where},
		{wall + "[{prefix: [registry.example/" + lower + "/]}]\n",
			"Set wall.images_allow[0].prefix to the start of an image reference pinned by digest, in lower case.\n  The start is a whole part of it: a registry, a name, or a path ending in a slash, or a name and its @. The entry is not one." + where},
		{wall + "[{prefix: registry.example/, runtime: \"-" + lower + "\"}]\n",
			"Set wall.images_allow[0].runtime to a container runtime's name, such as sysbox-runc.\n  The value is not one." + where},
		{wall + "[{prefix: registry.example/, runtime: sysbox-runc, docker: \"" + lower + "\"}]\n",
			"Set wall.images_allow[0].docker to true or false.\n  The value is neither." + where},
		{wall + "[{prefix: registry.example/" + lower + "/, docker: true}]\n",
			"Set a runtime, such as sysbox-runc, on wall.images_allow[0].\n  docker: true needs a runtime that runs a daemon without privileges." + where},
		{wall + "[{prefix: registry.example/" + lower + "/, prefix: registry.example/}]\n",
			"Write wall.images_allow[0].prefix once.\n  wall.images_allow[0].prefix appears twice." + where},
		{wall + "[registry.example/" + lower + "/, other/, {prefix: registry.example/" + lower + "/, runtime: sysbox-runc}]\n",
			"Remove wall.images_allow[2], or give it another prefix.\n  wall.images_allow[0] has the same prefix." + where},
		{wall + "[{prefix: registry.example/" + lower + "/}, other/, {prefix: registry.example/" + lower + "/, runtime: sysbox-runc}]\n",
			"Remove wall.images_allow[2], or give it another prefix.\n  wall.images_allow[0] has the same prefix." + where},
		{wall + "[{prefix: registry.example/" + lower + "/, runtime: sysbox-runc}, registry.example/" + lower + "/]\n",
			"Remove wall.images_allow[0], or give it another prefix.\n  wall.images_allow[1] has the same prefix." + where},
	} {
		path := foragerFile(t, c.body)
		_, err := config.Load(t.TempDir(), true)
		if want := strings.ReplaceAll(c.want, "{path}", path); err == nil || err.Error() != want {
			t.Errorf("%q: %v, want %q", c.body, err, want)
		}
		if err != nil && strings.Contains(strings.ToLower(err.Error()), lower) {
			t.Errorf("%q: the refusal holds the value: %v", c.body, err)
		}
	}
	// An unknown key is refused as an unknown key of wall.images is.
	foragerFile(t, wall+"[{prefix: registry.example/, image: x}]\n")
	_, err := config.Load(t.TempDir(), true)
	if err == nil || !strings.Contains(err.Error(), "wall.images_allow[0]: ") || !strings.Contains(err.Error(), ". An entry has prefix, runtime, docker") {
		t.Errorf("an unknown key: %v", err)
	}
}
