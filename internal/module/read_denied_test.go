package module

import (
	"reflect"
	"strings"
	"testing"
)

// TestReadManifestReadsReadDeniedCommands reads each command of read_denied_commands as its
// words, in the order of the file, and no key as nil.
func TestReadManifestReadsReadDeniedCommands(t *testing.T) {
	dir := tree(t, map[string]string{ManifestName: "apiVersion: qory.dev/v1alpha1\nname: core\n" +
		"read_denied_commands:\n  - [rm]\n  - [git, push]\n  - [git, \"-C\"]\n"})
	m, err := ReadManifest(dir)
	if err != nil {
		t.Fatal(err)
	}
	want := [][]string{{"rm"}, {"git", "push"}, {"git", "-C"}}
	if !reflect.DeepEqual(m.ReadDeniedCommands, want) {
		t.Errorf("read_denied_commands %q, want %q", m.ReadDeniedCommands, want)
	}
	dir = tree(t, map[string]string{ManifestName: "apiVersion: qory.dev/v1alpha1\nname: core\n"})
	if m, err = ReadManifest(dir); err != nil || m.ReadDeniedCommands != nil {
		t.Errorf("no read_denied_commands read as %q, %v", m.ReadDeniedCommands, err)
	}
}

// TestReadManifestFailsOnReadDeniedCommands fails on an item that is not a list of
// non-empty strings, and on a read_denied_commands that is not a list.
func TestReadManifestFailsOnReadDeniedCommands(t *testing.T) {
	head := "apiVersion: qory.dev/v1alpha1\nname: core\nread_denied_commands:\n"
	for _, c := range []struct{ name, item, want string }{
		{"a number", "  - [rm]\n  - [kill, 9]\n", "Set read_denied_commands[1] to a list of words, such as [git, push].\n  read_denied_commands[1] is not a list of words, or a word is empty or not a string."},
		{"an empty word", "  - [git, \"\"]\n", "Set read_denied_commands[0] to a list of words"},
		{"an empty list", "  - []\n", "Set read_denied_commands[0] to a list of words"},
		{"a string item", "  - git push\n", "Set read_denied_commands[0] to a list of words"},
		{"a nested list", "  - [[git]]\n", "Set read_denied_commands[0] to a list of words"},
		{"a string", "  rm\n", "cannot unmarshal"},
	} {
		dir := tree(t, map[string]string{ManifestName: head + c.item})
		_, err := ReadManifest(dir)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: error %v, want it to contain %q", c.name, err, c.want)
		}
	}
}
