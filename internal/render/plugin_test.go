package render_test

import (
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/qoryai/qory/internal/compose"
	"github.com/qoryai/qory/internal/render"
)

// notesPlugin is a stack of one plugin, each of whose documents contains the plugin's
// folder: a skill with it in a file beside SKILL.md, an agent and a command.
var notesPlugin = map[string]string{
	"qory.yaml": "apiVersion: qory.dev/v1alpha1\nharness:\n  target: {runtime: claude}\n  modules:\n    - name: acme-notes\n      source: {path: modules/acme-notes}\n      exclude: {mcp: [notes]}\n",
	"modules/acme-notes/.claude-plugin/plugin.json":        `{"name": "acme-notes"}`,
	"modules/acme-notes/.mcp.json":                         `{"notes": {"command": "notes"}}`,
	"modules/acme-notes/skills/draft/SKILL.md":             "---\nname: draft\ndescription: Drafts a note.\n---\n\nRead steps.md.\n",
	"modules/acme-notes/skills/draft/steps.md":             "Run ${CLAUDE_PLUGIN_ROOT}/draft.sh.\n",
	"modules/acme-notes/agents/writer.md":                  "---\nname: writer\ndescription: Writes a note.\n---\n\nRun ${CLAUDE_PLUGIN_ROOT}/draft.sh.\n",
	"modules/acme-notes/commands/note.md":                  "---\ndescription: Writes a note.\n---\n\nRun ${CLAUDE_PLUGIN_ROOT}/draft.sh.\n",
	"modules/acme-notes/draft.sh":                          "exit 0\n",
	"modules/acme-notes/nested/.claude-plugin/plugin.json": `{"name": "nested"}`,
}

// TestAPluginsFolderIsItsModuleInTheHome builds a plugin for three runtimes, with links
// to its files and with copies of them: every document that a runtime reads has the path
// of modules/acme-notes in the home in place of ${CLAUDE_PLUGIN_ROOT}. The copy of the
// module has .claude-plugin, and has neither the plugin nested in it nor, in a walled
// run, the .mcp.json whose server the exclude leaves out.
func TestAPluginsFolderIsItsModuleInTheHome(t *testing.T) {
	for _, copied := range []bool{false, true} {
		opts := compose.Options{Walled: copied}
		if copied {
			opts.Copies = func(string) bool { return true }
		}
		res, home, err := composeLinked(t, notesPlugin, nil, opts)
		if err != nil {
			t.Fatal(err)
		}
		if err := render.Build(res, home, lookup(t, "claude"), lookup(t, "codex"), lookup(t, "gemini")); err != nil {
			t.Fatal(err)
		}
		want := "Run " + home + "/modules/acme-notes/draft.sh."
		for _, name := range []string{
			"skills/draft/steps.md",
			"claude/skills/draft/steps.md", "claude/agents/writer.md", "claude/commands/note.md",
			"claude/plugin/skills/draft/steps.md", "claude/plugin/agents/writer.md", "claude/plugin/commands/note.md",
			"codex/skills/draft/steps.md", "codex/agents/writer.toml",
			"gemini/agents/writer.md", "gemini/commands/note.toml",
		} {
			if data, err := os.ReadFile(filepath.Join(home, name)); err != nil || !strings.Contains(string(data), want) {
				t.Errorf("copied %v: %s is %q (%v), want %q in it", copied, name, data, err, want)
			}
		}
		if _, err := os.Stat(filepath.Join(home, "modules", "acme-notes", ".claude-plugin", "plugin.json")); err != nil {
			t.Errorf("copied %v: %v", copied, err)
		}
		if !copied {
			continue
		}
		for _, name := range []string{"nested", ".mcp.json"} {
			if _, err := os.Lstat(filepath.Join(home, "modules", "acme-notes", name)); !os.IsNotExist(err) {
				t.Errorf("the copy has %s: %v", name, err)
			}
		}
	}
}

// TestAReviewStackRefusesEveryPartOfAModuleAtOnce adds a module to a stack with a review
// session, once as a plugin and once with a qory-module.yaml. Two of its skills, its
// command and two of its agents have a frontmatter that the review stack does not take:
// each writer stops with one refusal, the same for both, with the exclude of all five and
// the edit of each. With that exclude the module composes, with its other skill.
func TestAReviewStackRefusesEveryPartOfAModuleAtOnce(t *testing.T) {
	files := map[string]string{}
	src := os.DirFS("../../contracts/harness/v1/fixtures/workflow-review-group")
	if err := fs.WalkDir(src, ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := fs.ReadFile(src, name)
		files[name] = string(data)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	const (
		stackFile = "stack/qory-stack.yaml"
		dir       = "modules/acme-notes/"
		parts     = "{agents: [draft, writer], commands: [note], skills: [audit, draft]}"
		want      = `Add these parts to the exclude of module acme-notes in qory.yaml.
  Module acme-notes has the parts ` + parts + `.
  The stack has a review session, and their frontmatter does not pass its checks.
    agents/draft: The frontmatter does not parse: yaml: line 2: mapping values are not allowed in this context.
    agents/writer: permissionMode is not default, dontAsk or plan, the only modes of an agent that a review session can start.
    commands/note: allowed-tools is not a list of Read, Grep and Glob, the only tools that a command may allow beside a review session.
    skills/audit: The frontmatter has the key tools, and beside a review session a skill may set only the keys name, description, argument-hint, paths, notes_for, license, version, compatibility and allowed-tools.
    skills/draft: The frontmatter has the key user-invocable, and beside a review session a skill may set only the keys name, description, argument-hint, paths, notes_for, license, version, compatibility and allowed-tools.
  Or, if you maintain the module, edit them:
    agents/draft: Fix the frontmatter.
    agents/writer: Set permissionMode to default, dontAsk or plan, or remove it.
    commands/note: Set allowed-tools to Read, Grep or Glob, or remove it.
    skills/audit: Remove the key tools.
    skills/draft: Remove the key user-invocable.`
	)
	files[stackFile] = strings.Replace(files[stackFile], "extending: {}", "extending: {kinds: [skills, agents, commands]}", 1)
	files["qory.yaml"] += "  modules:\n    - name: acme-notes\n"
	files[dir+"agents/draft.md"] = "---\nname: draft\ndescription: Use it so: draft a note\n---\nDraft it.\n"
	files[dir+"agents/writer.md"] = "---\nname: writer\ndescription: Writes a note.\npermissionMode: bypassPermissions\n---\nWrite it.\n"
	files[dir+"commands/note.md"] = "---\ndescription: Writes a note.\nallowed-tools: Write\n---\nWrite it.\n"
	files[dir+"skills/audit/SKILL.md"] = "---\nname: audit\ndescription: Checks a note.\ntools: Read\n---\nCheck it.\n"
	files[dir+"skills/draft/SKILL.md"] = "---\nname: draft\ndescription: Drafts a note.\nuser-invocable: true\n---\nDraft it.\n"
	files[dir+"skills/plain/SKILL.md"] = "---\nname: plain\ndescription: Writes a note.\nlicense: MIT\n---\nWrite it.\n"
	for manifest, text := range map[string]string{
		".claude-plugin/plugin.json": `{"name": "acme-notes"}`,
		"qory-module.yaml":           "apiVersion: qory.dev/v1alpha1\nname: acme-notes\n",
	} {
		module := maps.Clone(files)
		module[dir+manifest] = text
		res, _ := composeExtended(t, module, "claude")
		for _, w := range agentWrites(t) {
			if err := w.run(res, t.TempDir()); err == nil || err.Error() != want {
				t.Errorf("%s, %s: %v\nwant %s", manifest, w.name, err, want)
			}
		}
		module["qory.yaml"] += "      exclude: " + parts + "\n"
		res, _ = composeExtended(t, module, "claude")
		home := filepath.Join(t.TempDir(), "home")
		if err := render.Build(res, home, lookup(t, "claude")); err != nil {
			t.Errorf("%s, with the exclude: %v", manifest, err)
		} else if _, err := os.Stat(filepath.Join(home, "claude", "skills", "plain", "SKILL.md")); err != nil {
			t.Errorf("%s, with the exclude: %v", manifest, err)
		}
	}
}

// TestTheChecksReadAPluginsFolderAsWritten is a plugin whose skill and command have
// ${CLAUDE_PLUGIN_ROOT} in their frontmatter, in a stack with a review session, with names
// that end the frontmatter or add a key to it: the check reads the file with the name in
// it, so both are refused. The reader refuses the second name before.
func TestTheChecksReadAPluginsFolderAsWritten(t *testing.T) {
	for name, edit := range map[string]string{
		"notes --- x":                "Remove the --- from the frontmatter.",
		"notes\nallowed-tools: Bash": "Set allowed-tools to Read, Grep or Glob, or remove it.",
	} {
		res := reviewStackWith(t, map[string]string{
			"skills/probe/SKILL.md": "---\nname: probe\ndescription: Notes in ${CLAUDE_PLUGIN_ROOT}\n---\nBody.\n",
			"commands/probe.md":     "---\ndescription: Notes in ${CLAUDE_PLUGIN_ROOT}\n---\nBody.\n",
		})
		for i, m := range res.Modules {
			if m.Name == "core" {
				res.Modules[i].Name = name
			}
		}
		for i, e := range res.Entries {
			if e.Module == "core" {
				res.Entries[i].Module = name
				res.Entries[i].PluginRoot = true
			}
		}
		err := render.PlaceEntries(lookup(t, "claude"), res, t.TempDir(), render.PluginAddress, "skills", "commands")
		for _, key := range []string{"commands/probe", "skills/probe"} {
			if err == nil || !strings.Contains(err.Error(), "\n    "+key+": "+edit) {
				t.Errorf("%q, %s: %v, want %q", name, key, err, edit)
			}
		}
	}
}

// TestAHookKeepsAHomeWithShellCharactersOut builds a harness for homes whose folder has a
// command of a shell in its name: a plugin's hook and a hook with $QORY_HARNESS_HOME each
// fail the build before a write, with the folder and the way out, and a harness without
// hooks builds. A backslash does not fail it, since it runs nothing.
func TestAHookKeepsAHomeWithShellCharactersOut(t *testing.T) {
	without := map[string]string{
		"qory.yaml":                     "apiVersion: qory.dev/v1alpha1\nharness:\n  target: {runtime: claude}\n  modules:\n    - source: {path: modules/core}\n",
		"modules/core/qory-module.yaml": "apiVersion: qory.dev/v1alpha1\nname: core\n",
		"modules/core/AGENTS.md":        "# Core\n",
	}
	older := maps.Clone(without)
	older["modules/core/settings/claude/settings.json"] = `{"hooks": {"Stop": [{"hooks": [{"type": "command", "command": "sh \"$QORY_HARNESS_HOME/modules/core/stop.sh\""}]}]}}`
	plugin := maps.Clone(notesPlugin)
	plugin["modules/acme-notes/hooks/hooks.json"] = `{"hooks": {"Stop": [{"hooks": [{"type": "command", "command": "sh \"${CLAUDE_PLUGIN_ROOT}/stop.sh\""}]}]}}`
	for _, c := range []struct {
		name    string
		files   map[string]string
		folder  string
		refused bool
	}{
		{"a plugin's hook", plugin, "feat$(id)", true},
		{"a plugin's hook, a quote", plugin, `feat"id`, true},
		{"a hook with the home", older, "feat$(id)", true},
		{"a hook with the home, a backtick", older, "feat`id`", true},
		{"a hook with the home, a backslash", older, `feat\id`, false},
		{"no hook", without, "feat$(id)", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			res, _, err := composeLinked(t, c.files, nil, compose.Options{})
			if err != nil {
				t.Fatal(err)
			}
			folder := filepath.Join(t.TempDir(), c.folder)
			home := filepath.Join(folder, ".qory", "harness")
			err = render.Build(res, home, lookup(t, "claude"))
			if !c.refused {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			want := "Move or rename the folder, so its path has no \", $ or `.\n" +
				"  The folder is " + folder + ".\n" +
				"  The harness has hooks, and a shell would run a part of this path as a command.\n" +
				"  For a worktree, use another folder name: git worktree move <folder> <new folder>."
			if err == nil || err.Error() != want {
				t.Errorf("%v\nwant %s", err, want)
			}
			if _, err := os.Stat(folder); !os.IsNotExist(err) {
				t.Errorf("the build wrote %s (%v)", folder, err)
			}
		})
	}
}
