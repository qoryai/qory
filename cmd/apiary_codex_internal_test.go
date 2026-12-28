package cmd

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/qoryai/qory/internal/ui"
)

// codexArgs are the args of qory's entry in these tests, and codexWritten the entry as
// codex mcp add writes it.
var codexArgs = []string{"apiary", "mcp", "https://apiary.example"}

const codexWritten = "[mcp_servers.qory]\ncommand = \"/bin/qory\"\nargs = [\"apiary\", \"mcp\", \"https://apiary.example\"]"

// TestWithSSHAgent adds the line to the entry with every other byte kept, and to no entry
// of another form.
func TestWithSSHAgent(t *testing.T) {
	const line = "\nenv_vars = [\"SSH_AUTH_SOCK\"]"
	for _, around := range [][2]string{
		{"", ""},
		{"", "\n"},
		{"# mine\nmodel = \"x\" # keep\r\n\n[mcp_servers.other]\ncommand='o'\n\n", "\n\n# about tui\n[tui]\nx = 1\n"},
	} {
		got, err := withSSHAgent([]byte(around[0]+codexWritten+around[1]), "/bin/qory", codexArgs)
		if want := around[0] + codexWritten + line + around[1]; err != nil || string(got) != want {
			t.Errorf("%v: the file is\n%s\nwant\n%s", err, got, want)
		}
	}
	for name, config := range map[string]string{
		"no entry":        "[mcp_servers.other]\ncommand = \"o\"\n",
		"another command": "[mcp_servers.qory]\ncommand = \"/other\"\nargs = [\"apiary\", \"mcp\", \"https://apiary.example\"]\n",
		"one more key":    codexWritten + "\ncwd = \"/x\"\n",
		"more lines":      "[mcp_servers.qory]\ncommand = \"/bin/qory\"\nargs = [\n\"apiary\", \"mcp\", \"https://apiary.example\"]\n",
		"one line":        "mcp_servers.qory = { command = \"/bin/qory\", args = [\"apiary\", \"mcp\", \"https://apiary.example\"] }\n",
		"in a text":       "x = '''\n" + codexWritten + "\n'''\n",
		"no TOML":         codexWritten + "\n[tui\n",
	} {
		if got, err := withSSHAgent([]byte(config), "/bin/qory", codexArgs); !errors.Is(err, errCodexEntry) {
			t.Errorf("%s: %v\n%s", name, err, got)
		}
	}
}

// TestLetCodexPassTheSSHAgent changes a config.toml behind a link: the link and the file's
// rights stay, and nothing else is left in the folder. A file of another form stays, and
// the person gets the line to add.
func TestLetCodexPassTheSSHAgent(t *testing.T) {
	home, dotfiles := t.TempDir(), t.TempDir()
	t.Setenv("CODEX_HOME", home)
	t.Setenv("NO_COLOR", "1")
	file, link := filepath.Join(dotfiles, "codex.toml"), filepath.Join(home, "config.toml")
	if err := os.WriteFile(file, []byte(codexWritten+"\n"), 0o640); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(file, link); err != nil {
		t.Fatal(err)
	}
	const byHand = "⚠ Add env_vars = [\"SSH_AUTH_SOCK\"] under [mcp_servers.qory] in Codex's config.toml. Without it, git can't use your SSH agent there.\n"
	for _, want := range []string{"✓ Codex now passes your SSH agent to qory\n", byHand} {
		out, err := os.Create(filepath.Join(t.TempDir(), "out"))
		if err != nil {
			t.Fatal(err)
		}
		letCodexPassTheSSHAgent(ui.New(out), "/bin/qory", codexArgs)
		out.Close()
		if b, _ := os.ReadFile(out.Name()); string(b) != want {
			t.Errorf("the line is %q, want %q", b, want)
		}
		if b, _ := os.ReadFile(file); string(b) != codexWritten+"\n"+codexAgentLine+"\n" {
			t.Errorf("the file is\n%s", b)
		}
	}
	if to, err := os.Readlink(link); err != nil || to != file {
		t.Errorf("the link is gone: %v", err)
	}
	if info, err := os.Stat(file); err != nil || info.Mode().Perm() != 0o640 {
		t.Errorf("the file's rights are %v, %v", info.Mode(), err)
	}
	if left, _ := os.ReadDir(dotfiles); len(left) != 1 {
		t.Errorf("%d files are in the folder, want 1", len(left))
	}
}
