package claude_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/qoryai/qory/internal/render"
	_ "github.com/qoryai/qory/internal/render/claude"
)

// TestSavedResultsAreThoseOfTheSession is the launch of a session in /workspace/api.v2: a
// new conversation gets the id and its folder, a launch that names its conversation has
// that one's folder and no second id, which Claude Code refuses beside --resume, and a
// launch whose conversation only Claude Code knows stays as given.
func TestSavedResultsAreThoseOfTheSession(t *testing.T) {
	const (
		id    = "019b5f00-0000-7000-8000-000000000001"
		other = "11111111-2222-4333-8444-555555555555"
	)
	renderer, err := render.Lookup("claude")
	if err != nil {
		t.Fatal(err)
	}
	linker := renderer.(render.TranscriptLinker)
	folder := func(id string) string { return "-workspace-api-v2/" + id + "/tool-results" }
	for name, c := range map[string]struct {
		args   []string
		id     string
		sets   bool
		folder string
	}{
		"a new conversation":         {[]string{"--settings", "{}", "-p", "go"}, id, true, folder(id)},
		"a prompt first":             {[]string{"go", "-p"}, id, true, folder(id)},
		"a value like a flag":        {[]string{"--append-system-prompt", "--resume", "-p", "go"}, id, true, folder(id)},
		"a continued conversation":   {[]string{"--settings", "{}", "-p", "go", "--resume", other}, other, false, folder(other)},
		"the id in the word":         {[]string{"--resume=" + other}, other, false, folder(other)},
		"the short flag":             {[]string{"-r", other}, other, false, folder(other)},
		"a given id":                 {[]string{"--session-id", other, "-p", "go"}, other, false, folder(other)},
		"a conversation by name":     {[]string{"--resume", "release notes"}, "", false, ""},
		"a conversation to pick":     {[]string{"--resume"}, "", false, ""},
		"the last conversation":      {[]string{"--continue", "-p", "go"}, "", false, ""},
		"a copy of a conversation":   {[]string{"--resume", other, "--fork-session"}, "", false, ""},
		"an id that leads elsewhere": {[]string{"--session-id", "../../x"}, "", false, ""},
	} {
		t.Run(name, func(t *testing.T) {
			launch, got := linker.SavedResults(c.args, "/home", "/workspace/api.v2", id)
			var want []string
			if c.sets {
				want = append(want, "--session-id="+c.id)
			}
			if c.folder != "" {
				want = append(want, "--add-dir=/home/projects/"+c.folder)
			}
			if want = append(want, c.args...); got != c.folder || !slices.Equal(launch, want) {
				t.Errorf("got %q and %q\nwant %q and %q", launch, got, want, c.folder)
			}
		})
	}
	args := []string{"-p", "go"}
	if launch, got := linker.SavedResults(args, "/home", "/"+strings.Repeat("a", 200), id); got != "" || !slices.Equal(launch, args) {
		t.Errorf("a working folder whose slug has 201 characters gets %q and %q", launch, got)
	}
}
