package cmd_test

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/qoryai/qory/cmd"
	"github.com/qoryai/qory/internal/module"
)

// apiarySkillFile is the skill qory setup skill writes, as the repository holds it.
const apiarySkillFile = "skills/qory-apiary/SKILL.md"

// readApiarySkill returns the skill's text, read before a test changes the working
// directory.
func readApiarySkill(t *testing.T) string {
	t.Helper()
	data, err := os.ReadFile(apiarySkillFile)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// TestApiarySkillIsASkill reads the skill as a runtime does: frontmatter with a name and
// a description, and the name is the name of its folder.
func TestApiarySkillIsASkill(t *testing.T) {
	doc, err := module.ParseDocument([]byte(readApiarySkill(t)), apiarySkillFile)
	if err != nil {
		t.Fatal(err)
	}
	if name, _ := doc.Front["name"].(string); name != filepath.Base(filepath.Dir(apiarySkillFile)) {
		t.Errorf("name %q, want the folder's name %q", name, filepath.Base(filepath.Dir(apiarySkillFile)))
	}
	if description, _ := doc.Front["description"].(string); strings.TrimSpace(description) == "" {
		t.Error("the skill has no description")
	}
	if strings.TrimSpace(doc.Body) == "" {
		t.Error("the skill has no body")
	}
}

// TestApiarySkillNamesCommandsThatExist checks each qory command in the skill's code:
// the command and each of its flags exist, and the skill names every command of qory
// apiary.
func TestApiarySkillNamesCommandsThatExist(t *testing.T) {
	text := readApiarySkill(t)
	var code []string
	for _, m := range regexp.MustCompile("`([^`\n]+)`").FindAllStringSubmatch(text, -1) {
		code = append(code, m[1])
	}
	for i, block := range strings.Split(text, "```") {
		if i%2 == 1 {
			code = append(code, strings.Split(block, "\n")...)
		}
	}
	word := regexp.MustCompile(`^[a-z][a-z-]*$`)
	named := map[string]bool{}
	for _, line := range code {
		i := strings.Index(line, "qory ")
		if i < 0 || i > 0 && line[i-1] != ' ' {
			continue
		}
		words := strings.Fields(strings.NewReplacer("[", " ", "]", " ").Replace(line[i:]))
		n := 1
		for n < len(words) && word.MatchString(words[n]) {
			n++
		}
		path := strings.Join(words[:n], " ")
		var flags []string
		for _, w := range words[n:] {
			if strings.HasPrefix(w, "--") {
				flags = append(flags, w)
			}
		}
		named[path] = true
		c, _, err := cmd.Root().Find(words[1:n])
		if err != nil || c.CommandPath() != path {
			t.Errorf("%q: no command %s", line, path)
			continue
		}
		for _, f := range flags {
			if c.Flag(strings.TrimPrefix(f, "--")) == nil {
				t.Errorf("%q: %s has no flag %s", line, path, f)
			}
		}
	}
	apiary, _, err := cmd.Root().Find([]string{"apiary"})
	if err != nil {
		t.Fatal(err)
	}
	var leaves func(c *cobra.Command)
	leaves = func(c *cobra.Command) {
		if c.Hidden || c.Name() == "help" {
			return
		}
		if !c.HasSubCommands() {
			if !named[c.CommandPath()] {
				t.Errorf("the skill does not name %s", c.CommandPath())
			}
			return
		}
		for _, sub := range c.Commands() {
			leaves(sub)
		}
	}
	leaves(apiary)
}

// TestSetupSkill writes the skill into each runtime's skill folder in the home folder,
// twice, with the same lines and files each time: the copy an earlier qory wrote is
// replaced, and every other skill stays as it is.
func TestSetupSkill(t *testing.T) {
	skill := readApiarySkill(t)
	emptyDir(t)
	home := os.Getenv("HOME")
	others := map[string]string{
		".agents/skills/other/SKILL.md":       "---\nname: other\ndescription: another skill\n---\n",
		".claude/skills/other/SKILL.md":       "---\nname: other\ndescription: another skill\n---\n",
		".claude/skills/qory-apiary/notes.md": "the person's notes\n",
	}
	for path, text := range others {
		writeFile(t, filepath.Join(home, path), text)
	}
	writeFile(t, filepath.Join(home, ".claude/skills/qory-apiary/SKILL.md"), "an earlier copy\n")
	want := "✓ wrote ~/.agents/skills/qory-apiary/SKILL.md\n" +
		"✓ wrote ~/.claude/skills/qory-apiary/SKILL.md\n" +
		"✓ wrote ~/.gemini/skills/qory-apiary/SKILL.md\n"
	for range 2 {
		out, err := run(t, "setup", "skill")
		if err != nil {
			t.Fatal(err)
		}
		if out != want {
			t.Errorf("output:\n%s\nwant:\n%s", out, want)
		}
		for _, folder := range []string{".agents/skills", ".claude/skills", ".gemini/skills"} {
			data, err := os.ReadFile(filepath.Join(home, folder, "qory-apiary", "SKILL.md"))
			if err != nil {
				t.Fatal(err)
			}
			if string(data) != skill {
				t.Errorf("%s/qory-apiary/SKILL.md is not the skill:\n%s", folder, data)
			}
		}
		for path, text := range others {
			if data, err := os.ReadFile(filepath.Join(home, path)); err != nil || string(data) != text {
				t.Errorf("%s changed: %q, %v", path, data, err)
			}
		}
	}
}
