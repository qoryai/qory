package module

import (
	"encoding/json"
	"os"
	"reflect"
	"strings"
	"testing"
)

// TestTheSchemaHasTheFolderNameRule: module.schema.json checks a generated_folders item with the
// rule the compose applies.
func TestTheSchemaHasTheFolderNameRule(t *testing.T) {
	data, err := os.ReadFile("../../contracts/harness/v1/module.schema.json")
	if err != nil {
		t.Fatal(err)
	}
	var schema struct {
		Properties struct {
			GeneratedFolders struct {
				Items struct {
					Pattern string `json:"pattern"`
				} `json:"items"`
			} `json:"generated_folders"`
		} `json:"properties"`
	}
	if err := json.Unmarshal(data, &schema); err != nil {
		t.Fatal(err)
	}
	if got := schema.Properties.GeneratedFolders.Items.Pattern; got != folderName.String() {
		t.Errorf("module.schema.json generated_folders pattern\n%s\nfolderName\n%s", got, folderName.String())
	}
}

// TestReadManifestReadsGeneratedFolders reads the generated_folders key's names in the order of
// the file, and no key as nil.
func TestReadManifestReadsGeneratedFolders(t *testing.T) {
	dir := tree(t, map[string]string{ManifestName: "apiVersion: qory.dev/v1alpha1\nname: dotnet\n" +
		"generated_folders: [bin, obj, .vs]\n"})
	m, err := ReadManifest(dir)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"bin", "obj", ".vs"}; !reflect.DeepEqual(m.GeneratedFolders, want) {
		t.Errorf("generated_folders %q, want %q", m.GeneratedFolders, want)
	}
	dir = tree(t, map[string]string{ManifestName: "apiVersion: qory.dev/v1alpha1\nname: dotnet\n"})
	if m, err = ReadManifest(dir); err != nil || m.GeneratedFolders != nil {
		t.Errorf("no generated_folders read as %q, %v", m.GeneratedFolders, err)
	}
}

// TestReadManifestFailsOnGeneratedFolders fails on an item that is no folder name: one the git
// session's find would read as a pattern or split, a path, only dots, or no string.
func TestReadManifestFailsOnGeneratedFolders(t *testing.T) {
	head := "apiVersion: qory.dev/v1alpha1\nname: dotnet\ngenerated_folders:\n"
	const fix = "Set generated_folders[%d] to a folder name of letters, digits, ., _ and -, quoted when it reads as a number or a boolean.\n  generated_folders[1] is not a string, has a character other than a letter, a digit, ., _ and -, or has only dots."
	for _, c := range []struct{ name, item, want string }{
		{"a pattern", "  - bin\n  - \"*\"\n", strings.Replace(fix, "%d", "1", 1)},
		{"a space", "  - \"my bin\"\n", "Set generated_folders[0] to a folder name"},
		{"a path", "  - out/bin\n", "Set generated_folders[0] to a folder name"},
		{"dots", "  - ..\n", "Set generated_folders[0] to a folder name"},
		{"empty", "  - \"\"\n", "Set generated_folders[0] to a folder name"},
		{"a number", "  - 2024\n", "Set generated_folders[0] to a folder name"},
		{"a string", "  bin\n", "cannot unmarshal"},
	} {
		dir := tree(t, map[string]string{ManifestName: head + c.item})
		_, err := ReadManifest(dir)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: error %v, want it to contain %q", c.name, err, c.want)
		}
	}
}
