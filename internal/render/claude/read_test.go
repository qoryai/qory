package claude_test

import (
	"encoding/json"
	"slices"
	"testing"

	"github.com/qoryai/qory/internal/render"
)

// readPermissions is the permissions of the settings that Claude Code's ReadSettings
// makes of empty settings for p.
func readPermissions(t *testing.T, p render.ReadPlaces) (deny, allow, dirs []string) {
	t.Helper()
	rt, err := render.Lookup("claude")
	if err != nil {
		t.Fatal(err)
	}
	data, err := rt.(render.ReadGuard).ReadSettings(map[string]any{}, "", p)
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		Permissions struct {
			Deny, Allow []string
			Dirs        []string `json:"additionalDirectories"`
		}
	}
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatal(err)
	}
	return got.Permissions.Deny, got.Permissions.Allow, got.Permissions.Dirs
}

// TestReadSettingsEscapeTheCheckoutsPath is a checkout whose path contains the characters
// of a gitignore pattern. The rule matches that path, as Claude Code 2.1.316 reads it: a
// [, ] and * escaped, a backslash written as four, and a ? left as a pattern, which also
// matches any other character there. A folder named twice has one rule.
func TestReadSettingsEscapeTheCheckoutsPath(t *testing.T) {
	deny, _, _ := readPermissions(t, render.ReadPlaces{NoEdit: []string{`/a[1]/b*c?d\e`, "/workspace"}})
	if want := []string{"NotebookEdit", `Edit(//a\[1\]/b\*c?d\\\\e/**)`, "Edit(//workspace/**)"}; !slices.Equal(deny, want) {
		t.Errorf("got %q, want %q", deny, want)
	}
	deny, _, _ = readPermissions(t, render.ReadPlaces{NoEdit: []string{"/workspace", "/workspace"}})
	if want := []string{"NotebookEdit", "Edit(//workspace/**)"}; !slices.Equal(deny, want) {
		t.Errorf("got %q, want %q", deny, want)
	}
}

// TestReadSettingsAllowTheCommandsAndFolders is the allow rules of a read run: a Bash
// rule for each command, then a Read rule for each folder, with an Edit rule after it
// for a folder the session edits, and every folder in additionalDirectories.
func TestReadSettingsAllowTheCommandsAndFolders(t *testing.T) {
	_, allow, dirs := readPermissions(t, render.ReadPlaces{
		Commands: [][]string{{"/bin/q", "list"}, {"/bin/q", "show"}},
		Read:     []string{"/read", "/edit", "/more"},
		Edit:     []string{"/edit"},
	})
	want := []string{"Bash(/bin/q list *)", "Bash(/bin/q show *)", "Read(//read/**)", "Read(//edit/**)", "Edit(//edit/**)", "Read(//more/**)"}
	if !slices.Equal(allow, want) {
		t.Errorf("allow %q, want %q", allow, want)
	}
	if want := []string{"/read", "/edit", "/more"}; !slices.Equal(dirs, want) {
		t.Errorf("additionalDirectories %q, want %q", dirs, want)
	}
}

// TestReadSettingsDenyTheDeniedCommands is the deny rules of a read run with denied
// commands: two Bash rules for each, with and without arguments, after the Edit rules,
// each once.
func TestReadSettingsDenyTheDeniedCommands(t *testing.T) {
	deny, _, _ := readPermissions(t, render.ReadPlaces{NoEdit: []string{"/co"}, Denied: [][]string{{"rm"}, {"git", "push"}, {"rm"}}})
	want := []string{"NotebookEdit", "Edit(//co/**)", "Bash(rm *)", "Bash(rm)", "Bash(git push *)", "Bash(git push)"}
	if !slices.Equal(deny, want) {
		t.Errorf("deny %q, want %q", deny, want)
	}
}
