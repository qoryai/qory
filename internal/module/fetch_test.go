package module

import (
	"reflect"
	"strings"
	"testing"
)

// TestReadManifestReadsFetch reads the fetch key's commands in the order of the file, and
// no key as nil.
func TestReadManifestReadsFetch(t *testing.T) {
	dir := tree(t, map[string]string{ManifestName: "apiVersion: qory.dev/v1alpha1\nname: browser\n" +
		"fetch:\n  - pnpm exec playwright install chromium\n  - echo done\n"})
	m, err := ReadManifest(dir)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"pnpm exec playwright install chromium", "echo done"}
	if !reflect.DeepEqual(m.Fetch, want) {
		t.Errorf("fetch %q, want %q", m.Fetch, want)
	}
	dir = tree(t, map[string]string{ManifestName: "apiVersion: qory.dev/v1alpha1\nname: browser\n"})
	if m, err = ReadManifest(dir); err != nil || m.Fetch != nil {
		t.Errorf("no fetch read as %q, %v", m.Fetch, err)
	}
}

// TestReadManifestFailsOnFetch fails on an item that is not a string or is empty, and on a
// fetch that is not a list.
func TestReadManifestFailsOnFetch(t *testing.T) {
	head := "apiVersion: qory.dev/v1alpha1\nname: browser\nfetch:\n"
	for _, c := range []struct{ name, item, want string }{
		{"a number", "  - make\n  - 3\n", "Set fetch[1] to a command line, quoted when it reads as a number or a boolean.\n  The item is not a string, or it is empty."},
		{"an empty item", "  - \"\"\n", "Set fetch[0] to a command line"},
		{"a list item", "  - [make, all]\n", "Set fetch[0] to a command line"},
		{"a string", "  make\n", "cannot unmarshal"},
	} {
		dir := tree(t, map[string]string{ManifestName: head + c.item})
		_, err := ReadManifest(dir)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: error %v, want it to contain %q", c.name, err, c.want)
		}
	}
}
