package render_test

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/qoryai/qory/internal/compose"
	"github.com/qoryai/qory/internal/render"
)

// shipFile adds a files entry to the result the way the compose will: named
// <runtime>/<path>, from the nextjs module, pointing at a file written under a module
// directory of the test's own. It returns the file's absolute path.
func shipFile(t *testing.T, res *compose.Result, name, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "files", filepath.FromSlash(name))
	write(t, path, body)
	res.Entries = append(res.Entries, compose.Entry{Kind: "files", Name: name, Module: "nextjs", Path: path})
	return path
}

// dropFiles removes every files entry from the result, the compose after a module stopped
// shipping them.
func dropFiles(res *compose.Result) {
	kept := res.Entries[:0]
	for _, e := range res.Entries {
		if e.Kind != "files" {
			kept = append(kept, e)
		}
	}
	res.Entries = kept
}

// TestFileReachesClaudeThroughTheDirectoryLink is a module shipping
// files/claude/rules/nextjs-15.md: the home holds it under claude/rules, the checkout's
// .claude/rules is a real directory with one link per rule, the file's beside
// qory-harness.md, and Claude Code reads the file through it. A remove takes the links
// and the directory with the rest of .claude.
func TestFileReachesClaudeThroughTheDirectoryLink(t *testing.T) {
	res, root, home := composeFixture(t, "claude")
	claude := lookup(t, "claude")
	shipFile(t, res, "claude/rules/nextjs-15.md", "# Next.js 15\n")
	if err := render.CheckFiles(res); err != nil {
		t.Fatal(err)
	}
	if err := render.Build(res, home, claude); err != nil {
		t.Fatal(err)
	}
	if !isLink(t, filepath.Join(home, "claude", "rules", "nextjs-15.md")) {
		t.Error("claude/rules/nextjs-15.md in the home is not a link to the module's file")
	}
	linked, err := render.LinkInto(claude, res, root, home, false)
	if err != nil || len(linked.Skipped) != 0 {
		t.Fatalf("linked=%+v err=%v", linked, err)
	}
	if info, err := os.Lstat(filepath.Join(root, ".claude", "rules")); err != nil || !info.IsDir() {
		t.Errorf(".claude/rules is not a real directory: %v", err)
	}
	for _, name := range []string{"nextjs-15.md", "qory-harness.md"} {
		if !isLink(t, filepath.Join(root, ".claude", "rules", name)) {
			t.Errorf(".claude/rules/%s is not a link", name)
		}
	}
	data, err := os.ReadFile(filepath.Join(root, ".claude", "rules", "nextjs-15.md"))
	if err != nil || string(data) != "# Next.js 15\n" {
		t.Errorf(".claude/rules/nextjs-15.md = %q, %v", data, err)
	}
	if _, err := render.Unlink(claude, root); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Join(root, ".claude", "rules")); err == nil {
		t.Error(".claude/rules survived the remove")
	}
}

// TestFileWithANestedPath is a files entry three directories deep: every directory
// between is created in the home, and the checkout reads the file through the link
// at .claude/rules/web.
func TestFileWithANestedPath(t *testing.T) {
	res, root, home := composeFixture(t, "claude")
	claude := lookup(t, "claude")
	shipFile(t, res, "claude/rules/web/react/hooks.md", "# Hooks\n")
	if err := render.Build(res, home, claude); err != nil {
		t.Fatal(err)
	}
	if _, err := render.LinkInto(claude, res, root, home, false); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(root, ".claude", "rules", "web", "react", "hooks.md"))
	if err != nil || string(data) != "# Hooks\n" {
		t.Errorf(".claude/rules/web/react/hooks.md = %q, %v", data, err)
	}
	if info, err := os.Lstat(filepath.Join(home, "claude", "rules", "web")); err != nil || !info.IsDir() {
		t.Errorf("claude/rules/web in the home is not a real directory: %v", err)
	}
}

// TestCopilotLinksEachFileSoftlyAndTakesItBack is a module shipping
// files/copilot/instructions/web.instructions.md: the checkout gets a relative soft link
// at .github/instructions/web.instructions.md with its exclude line, and a later compose
// without the entry takes the link and its line back while the repository's own
// .github/CODEOWNERS and .github/instructions/own.instructions.md stay.
func TestCopilotLinksEachFileSoftlyAndTakesItBack(t *testing.T) {
	res, root, home := composeFixture(t, "copilot")
	copilot := lookup(t, "copilot")
	shipFile(t, res, "copilot/instructions/web.instructions.md", "web\n")
	write(t, filepath.Join(root, ".github", "CODEOWNERS"), "* @acme\n")
	write(t, filepath.Join(root, ".github", "instructions", "own.instructions.md"), "ours\n")
	if err := render.Build(res, home, copilot); err != nil {
		t.Fatal(err)
	}
	linked, err := render.LinkInto(copilot, res, root, home, false)
	if err != nil || len(linked.Skipped) != 0 {
		t.Fatalf("linked=%+v err=%v", linked, err)
	}
	link := filepath.Join(root, ".github", "instructions", "web.instructions.md")
	checkLink(t, root, home, ".github/instructions/web.instructions.md", "copilot/instructions/web.instructions.md", readExclude(t, root))
	if data, _ := os.ReadFile(link); string(data) != "web\n" {
		t.Errorf("the file read through the link = %q", data)
	}
	// The same compose again changes nothing.
	if _, err := render.LinkInto(copilot, res, root, home, false); err != nil {
		t.Fatal(err)
	}
	if !isLink(t, link) {
		t.Fatal("the link went in the second compose")
	}
	// The module stops shipping the file.
	dropFiles(res)
	if err := render.Build(res, home, copilot); err != nil {
		t.Fatal(err)
	}
	if _, err := render.LinkInto(copilot, res, root, home, false); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(link); err == nil {
		t.Error(".github/instructions/web.instructions.md is still there after the module dropped it")
	}
	if strings.Contains(readExclude(t, root), "/.github/instructions/web.instructions.md\n") {
		t.Errorf("exclude file still holds the link's line:\n%s", readExclude(t, root))
	}
	for _, name := range []string{"CODEOWNERS", "instructions/own.instructions.md"} {
		if _, err := os.Stat(filepath.Join(root, ".github", name)); err != nil {
			t.Errorf("the repository's own .github/%s went: %v", name, err)
		}
	}
	if !isLink(t, filepath.Join(root, ".github", "agents", "reviewer.agent.md")) {
		t.Error(".github/agents/reviewer.agent.md went with the file")
	}
}

// TestCopilotFileLinkYieldsToTheRepositorysOwn is a repository that already has
// .github/copilot-instructions.md: the soft link is passed over and reported, and the
// file stays.
func TestCopilotFileLinkYieldsToTheRepositorysOwn(t *testing.T) {
	res, root, home := composeFixture(t, "copilot")
	copilot := lookup(t, "copilot")
	shipFile(t, res, "copilot/copilot-instructions.md", "theirs\n")
	own := filepath.Join(root, ".github", "copilot-instructions.md")
	write(t, own, "ours\n")
	if err := render.Build(res, home, copilot); err != nil {
		t.Fatal(err)
	}
	linked, err := render.LinkInto(copilot, res, root, home, false)
	if err != nil || len(linked.Skipped) != 1 || linked.Skipped[0] != ".github/copilot-instructions.md" {
		t.Fatalf("linked=%+v err=%v", linked, err)
	}
	if data, _ := os.ReadFile(own); string(data) != "ours\n" {
		t.Errorf(".github/copilot-instructions.md = %q", data)
	}
}

// TestUnlinkTakesCopilotFileLinks is qory harness remove after a compose with a copilot
// files entry: the per-file link, which Links with a nil result cannot name, goes with
// its exclude line and the directory it left empty, and the remove names it.
func TestUnlinkTakesCopilotFileLinks(t *testing.T) {
	res, root, home := composeFixture(t, "copilot")
	copilot := lookup(t, "copilot")
	shipFile(t, res, "copilot/instructions/web.instructions.md", "web\n")
	if err := render.Build(res, home, copilot); err != nil {
		t.Fatal(err)
	}
	if _, err := render.LinkInto(copilot, res, root, home, false); err != nil {
		t.Fatal(err)
	}
	removed, err := render.Unlink(copilot, root)
	if err != nil {
		t.Fatal(err)
	}
	if !contains(removed, ".github/instructions/web.instructions.md") {
		t.Errorf("removed = %v, want the file link among them", removed)
	}
	if _, err := os.Lstat(filepath.Join(root, ".github", "instructions")); err == nil {
		t.Error(".github/instructions is left behind empty")
	}
	if _, err := os.Lstat(filepath.Join(root, ".github")); err == nil {
		t.Error(".github is left behind empty")
	}
	if strings.Contains(readExclude(t, root), "/.github/instructions/web.instructions.md\n") {
		t.Errorf("exclude file still holds the link's line:\n%s", readExclude(t, root))
	}
}

// contains reports whether list holds s.
func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// TestGooseSkipsFiles is a files entry for goose, which has no directory in the checkout:
// the compose lists it as skipped, as it sits in the module, and the build links nothing.
func TestGooseSkipsFiles(t *testing.T) {
	res, _, home := composeFixture(t, "goose")
	goose := lookup(t, "goose")
	shipFile(t, res, "goose/config/x.yaml", "x\n")
	if skipped := render.Skipped(goose, res); !contains(skipped, "files/goose/config/x.yaml") {
		t.Errorf("skipped = %v, want files/goose/config/x.yaml among them", skipped)
	}
	if err := render.Build(res, home, goose); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Join(home, "goose", "config")); err == nil {
		t.Error("the build linked a file goose has no place for")
	}
}

// TestAnotherRuntimesFileIsNeitherRenderedNorSkipped is a cursor files entry in a compose
// for claude and goose: claude renders nothing for it, and neither claude nor goose, which
// skips its own files, lists it as skipped. The fixture's other entries goose skips are
// not the point here.
func TestAnotherRuntimesFileIsNeitherRenderedNorSkipped(t *testing.T) {
	res, _, home := composeFixture(t, "claude", "goose")
	claude, goose := lookup(t, "claude"), lookup(t, "goose")
	shipFile(t, res, "cursor/rules/nextjs-15.mdc", "rule\n")
	if err := render.Build(res, home, claude, goose); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Join(home, "claude", "rules", "nextjs-15.mdc")); err == nil {
		t.Error("claude rendered a file shipped for cursor")
	}
	for _, p := range []render.Runtime{claude, goose} {
		for _, s := range render.Skipped(p, res) {
			if strings.HasPrefix(s, "files/") {
				t.Errorf("%s skipped %s, want no files entry", p.Name(), s)
			}
		}
	}
}

// TestCheckFilesRefusesReservedPaths is a module shipping a file where a runtime writes,
// where the program reads its settings, in a kind directory, and in copilot's workflows:
// each refusal names the module, the entry as it sits in the module, and why.
func TestCheckFilesRefusesReservedPaths(t *testing.T) {
	for _, c := range []struct{ name, want string }{
		{"claude/settings.json", "module nextjs ships files/claude/settings.json, and qory writes it"},
		{"claude/CLAUDE.md", "module nextjs ships files/claude/CLAUDE.md, and qory adds no CLAUDE.md to a checkout; ship the instructions as AGENTS.md at the module root"},
		{"claude/AGENTS.md", "module nextjs ships files/claude/AGENTS.md, and qory adds no AGENTS.md under .claude; ship the instructions as AGENTS.md at the module root"},
		{"claude/rules/qory-harness.md", "module nextjs ships files/claude/rules/qory-harness.md, and qory links the instructions there"},
		{"claude/rules", "module nextjs ships files/claude/rules, and rules is a directory qory links one file at a time; ship each rule as files/claude/rules/<name>"},
		{"claude/settings.local.json", "module nextjs ships files/claude/settings.local.json, and Claude Code reads it as settings; a module sets those through settings/claude/settings.json"},
		{"claude/skills/review/SKILL.md", "module nextjs ships files/claude/skills/review/SKILL.md, and skills are linked there; ship it as skills/<name>"},
		{"copilot/workflows/ci.yml", "module nextjs ships files/copilot/workflows/ci.yml, and GitHub runs it on every push"},
		{"codex/skills/review/SKILL.md", "module nextjs ships files/codex/skills/review/SKILL.md, and qory copies them there for a launch; ship it as skills/<name>"},
		{"codex/auth.json", "Remove `files/codex/auth.json` from module nextjs.\n  A Codex run takes its model key from the run, not from a file."},
		{"codex/hooks.json", "Remove `files/codex/hooks.json` from module nextjs.\n  qory writes it for every walled Codex run."},
		{"codex/.env", "Remove `files/codex/.env` from module nextjs.\n  qory writes it for every walled Codex run."},
		{"codex/environments.toml", "Remove `files/codex/environments.toml` from module nextjs.\n  qory writes it for every walled Codex run."},
		{"codex/AGENTS.override.md", "Remove `files/codex/AGENTS.override.md` from module nextjs.\n  qory writes it for every walled Codex run."},
		{"codex/rules/read-access.rules", "Remove `files/codex/rules/read-access.rules` from module nextjs.\n  qory writes it for a walled Codex run that only reads, from the harness's `settings/codex/read-access.rules`."},
		{"copilot/mcp.json", "Remove `files/copilot/mcp.json` from module nextjs.\n  qory starts Copilot with a file of that name that has the MCP servers of the modules; ship a server as `mcp/<name>.json`."},
		{"copilot/Workspace/.github/skills/x/SKILL.md", "Remove `files/copilot/Workspace` from module nextjs.\n  qory puts the skills and agents of the modules there for Copilot; ship a skill as `skills/<name>` and an agent as `agents/<name>.md`."},
		{"claude/Settings.local.json", "module nextjs ships files/claude/Settings.local.json, and Claude Code reads it as settings; a module sets those through settings/claude/settings.json"},
		{"claude/SKILLS/review/SKILL.md", "module nextjs ships files/claude/SKILLS/review/SKILL.md, and skills are linked there; ship it as skills/<name>"},
		{"codex/Hooks.JSON", "Remove `files/codex/Hooks.JSON` from module nextjs.\n  qory writes it for every walled Codex run."},
		{"codex/Auth.json", "Remove `files/codex/Auth.json` from module nextjs.\n  A Codex run takes its model key from the run, not from a file."},
		{"codex/Rules/Read-Access.rules", "Remove `files/codex/Rules/Read-Access.rules` from module nextjs.\n  qory writes it for a walled Codex run that only reads, from the harness's `settings/codex/read-access.rules`."},
	} {
		t.Run(c.name, func(t *testing.T) {
			res, _, _ := composeFixture(t, "claude")
			shipFile(t, res, c.name, "x\n")
			err := render.CheckFiles(res)
			if err == nil || err.Error() != c.want {
				t.Fatalf("err = %v\nwant %s", err, c.want)
			}
		})
	}
}

// TestCheckFilesRefusesTheHarnessHomeInEveryRuntime is a module shipping, for each
// runtime qory renders, a path the harness reads when it looks for its home:
// qory-harness-home at any depth, the folder modules at the top, and
// modules/core/qory-module.yaml at any depth, in any case, as a disk that ignores case
// finds them. Each is refused with the shipped path up to that segment, as the module
// spells it, and why. A name that only starts like one of them, and a modules folder
// deeper down without core/qory-module.yaml, pass.
func TestCheckFilesRefusesTheHarnessHomeInEveryRuntime(t *testing.T) {
	const (
		homeFile = "` from module nextjs.\n  The harness takes the path of its home from a file of that name, so a module cannot ship one."
		modules  = "` from module nextjs.\n  The harness takes a folder that has `modules/core/qory-module.yaml` as its home."
	)
	for _, rt := range render.Names() {
		for _, c := range []struct{ name, want string }{
			{rt + "/qory-harness-home", "Remove `files/" + rt + "/qory-harness-home" + homeFile},
			{rt + "/QORY-HARNESS-HOME", "Remove `files/" + rt + "/QORY-HARNESS-HOME" + homeFile},
			{rt + "/qory-harness-home/x.md", "Remove `files/" + rt + "/qory-harness-home" + homeFile},
			{rt + "/x/qory-harness-home", "Remove `files/" + rt + "/x/qory-harness-home" + homeFile},
			{rt + "/modules", "Remove `files/" + rt + "/modules" + modules},
			{rt + "/modules/a.md", "Remove `files/" + rt + "/modules" + modules},
			{rt + "/modules/core/qory-module.yaml", "Remove `files/" + rt + "/modules" + modules},
			{rt + "/Modules/core/qory-module.yaml", "Remove `files/" + rt + "/Modules" + modules},
			{rt + "/module\u017f/core/qory-module.yaml", "Remove `files/" + rt + "/module\u017f" + modules},
			{rt + "/workspace/modules/core/qory-module.yaml", "Remove `files/" + rt + "/workspace/modules" + modules},
			{rt + "/workspace/MODULES/Core/QORY-MODULE.yaml", "Remove `files/" + rt + "/workspace/MODULES" + modules},
			{rt + "/modules.md", ""},
			{rt + "/modules-x/a.md", ""},
			{rt + "/qory-harness-home.txt", ""},
			{rt + "/docs/modules/a.md", ""},
			{rt + "/docs/modules/core/other.yaml", ""},
		} {
			t.Run(c.name, func(t *testing.T) {
				res, _, _ := composeFixture(t, "claude")
				shipFile(t, res, c.name, "x\n")
				err := render.CheckFiles(res)
				if c.want == "" {
					if err != nil {
						t.Fatalf("err = %v, want none", err)
					}
					return
				}
				if err == nil || err.Error() != c.want {
					t.Fatalf("err = %v\nwant %s", err, c.want)
				}
			})
		}
	}
}

// TestBuildRefusesAFileAtAFragmentsPath is a module that ships files/claude/extra.json,
// or files/claude/extra.json/x.md below it, beside a settings fragment
// settings/claude/extra.json, which Render writes as claude/extra.json. CheckFiles cannot
// know the fragment's name, so the build refuses the entry with a WrittenPathError: the
// entry up to the file Render wrote, and why, with no path of the staging folder. Each
// case runs for an entry the home links and for one it copies.
func TestBuildRefusesAFileAtAFragmentsPath(t *testing.T) {
	want := "Remove `files/claude/extra.json` from module app.\n  qory writes a file at that path for this runtime, such as a settings fragment of a module."
	for _, name := range []string{"claude/extra.json", "claude/extra.json/x.md", "claude/extra.json/a/x.md"} {
		for _, copied := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s copied=%v", name, copied), func(t *testing.T) {
				res, _, home := composeFixture(t, "claude")
				res.Settings["claude"]["extra.json"] = map[string]any{"x": 1}
				m := appModule(t)
				m.Copy = copied
				file := filepath.Join(m.Dir, "files", filepath.FromSlash(name))
				write(t, file, "{}\n")
				res.Modules = append(res.Modules, m)
				res.Entries = append(res.Entries, compose.Entry{Kind: "files", Name: name, Module: "app", Path: file})
				err := render.Build(res, home, lookup(t, "claude"))
				var written *render.WrittenPathError
				if err == nil || err.Error() != want || !errors.As(err, &written) {
					t.Fatalf("err = %v\nwant %s", err, want)
				}
			})
		}
	}
}

// TestCheckFilesRefusesAnUnknownRuntime is a module shipping files/vscode/settings.json:
// the refusal names the runtimes qory renders.
func TestCheckFilesRefusesAnUnknownRuntime(t *testing.T) {
	res, _, _ := composeFixture(t, "claude")
	shipFile(t, res, "vscode/settings.json", "{}\n")
	want := "module nextjs ships files/vscode/settings.json, and vscode is not a runtime qory renders; runtimes: " + strings.Join(render.Names(), ", ")
	err := render.CheckFiles(res)
	if err == nil || err.Error() != want {
		t.Fatalf("err = %v\nwant %s", err, want)
	}
}

// TestCheckFilesMatchesByPathSegment is a reserved directory name as a prefix of another:
// skills covers skills/x and skills itself, and not skills-private/x.
func TestCheckFilesMatchesByPathSegment(t *testing.T) {
	for _, c := range []struct {
		name    string
		refused bool
	}{
		{"claude/skills-private/x.md", false},
		{"claude/rules/x.md", false},
		{"claude/rules/web/x.md", false},
		{"claude/rules-x", false},
		{"claude/rulesx", false},
		{"claude/skills/x.md", true},
		{"claude/skills", true},
		{"codex/rules/other.rules", false},
		{"codex/rules/read-access.rules", true},
		{"claude/Rules", true},
		{"claude/RULES/x.md", false},
		{"claude/Skills-private/x.md", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			res, _, _ := composeFixture(t, "claude")
			shipFile(t, res, c.name, "x\n")
			err := render.CheckFiles(res)
			if (err != nil) != c.refused {
				t.Fatalf("err = %v, want refused=%v", err, c.refused)
			}
		})
	}
}

// TestCheckFilesChecksEveryRuntimesEntries is a cursor files entry at a reserved path in a
// compose for claude: the module is wrong wherever it composes, so the check refuses it.
func TestCheckFilesChecksEveryRuntimesEntries(t *testing.T) {
	res, _, _ := composeFixture(t, "claude")
	shipFile(t, res, "cursor/mcp.json", "{}\n")
	want := "module nextjs ships files/cursor/mcp.json, and Cursor reads it as settings; a module sets those through settings/cursor/mcp.json"
	err := render.CheckFiles(res)
	if err == nil || err.Error() != want {
		t.Fatalf("err = %v\nwant %s", err, want)
	}
}

// TestBuildRefusesAFileWhereRenderWrote is a files entry at a path Render wrote, here
// rules/qory-harness.md with CheckFiles not run: the build fails with the refusal of
// TestBuildRefusesAFileAtAFragmentsPath rather than replacing what Render wrote.
func TestBuildRefusesAFileWhereRenderWrote(t *testing.T) {
	res, _, home := composeFixture(t, "claude")
	shipFile(t, res, "claude/rules/qory-harness.md", "theirs\n")
	err := render.Build(res, home, lookup(t, "claude"))
	if err == nil || !strings.HasPrefix(err.Error(), "Remove `files/claude/rules/qory-harness.md` from module nextjs.\n") {
		t.Fatalf("err = %v, want a refusal naming the entry", err)
	}
	if _, err := os.Lstat(home + ".tmp"); err == nil {
		t.Error("the staging directory is left behind")
	}
}
