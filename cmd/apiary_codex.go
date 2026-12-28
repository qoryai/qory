package cmd

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"

	"github.com/BurntSushi/toml"

	"github.com/qoryai/qory/internal/render/codex"
	"github.com/qoryai/qory/internal/ui"
)

// Codex gives a local MCP server none of the variables of its environment but a few, and
// SSH_AUTH_SOCK, which git needs for an SSH key in the agent, is not one of them. Its
// setting for that has no option in codex mcp add, which also drops it from an entry that
// it replaces. So qory adds the line codexAgentLine under codexEntry itself.
const (
	codexEntry     = "[mcp_servers." + serverEntry + "]"
	codexAgentLine = `env_vars = ["SSH_AUTH_SOCK"]`
)

// errCodexEntry is the error of a config.toml whose entry is not as codex mcp add writes it.
var errCodexEntry = errors.New("the entry is not as codex mcp add writes it")

// letCodexPassTheSSHAgent adds the line with [passSSHAgent] and prints that it did, or the
// line that the person adds instead.
func letCodexPassTheSSHAgent(u *ui.UI, command string, args []string) {
	path, err := codexConfig()
	if err == nil {
		err = passSSHAgent(path, command, args)
	}
	if err != nil {
		u.Warn("Add %s under %s in Codex's config.toml. Without it, git can't use your SSH agent there.", codexAgentLine, codexEntry)
		return
	}
	u.Success("Codex now passes your SSH agent to qory")
}

// codexConfig is the path of Codex's config.toml.
func codexConfig() (string, error) {
	home := os.Getenv(codex.HomeVariable)
	if home == "" {
		user, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		home = filepath.Join(user, ".codex")
	}
	return filepath.Join(home, "config.toml"), nil
}

// passSSHAgent adds [codexAgentLine] to the entry that codex mcp add just wrote for the
// command command with args into the file at path. Every other byte, the file's rights and
// a link at path stay. Any error leaves the file as it is.
func passSSHAgent(path, command string, args []string) error {
	file, err := filepath.EvalSymlinks(path)
	if err != nil {
		return err
	}
	info, err := os.Stat(file)
	if err != nil {
		return err
	}
	before, err := os.ReadFile(file)
	if err != nil {
		return err
	}
	after, err := withSSHAgent(before, command, args)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(file), ".config.toml.*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.Write(after)
	if err == nil {
		err = tmp.Chmod(info.Mode().Perm())
	}
	if err == nil {
		err = tmp.Sync()
	}
	if closed := tmp.Close(); err == nil {
		err = closed
	}
	if err != nil {
		return err
	}
	return os.Rename(tmp.Name(), file)
}

// withSSHAgent is config, Codex's config.toml, with [codexAgentLine] after the args of
// [codexEntry]. It is [errCodexEntry] unless the entry has command and args alone, each on
// one line after the header, and unless the line changes that entry and nothing else.
func withSSHAgent(config []byte, command string, args []string) ([]byte, error) {
	lines := bytes.SplitAfter(config, []byte("\n"))
	at, end := -1, 0
	for i, line := range lines {
		end += len(line)
		if i < 2 || string(bytes.TrimSpace(lines[i-2])) != codexEntry {
			continue
		}
		if at >= 0 || !bytes.HasPrefix(lines[i-1], []byte("command = ")) || !bytes.HasPrefix(line, []byte("args = ")) {
			return nil, errCodexEntry
		}
		at = end - len(line) + len(bytes.TrimRight(line, "\r\n"))
	}
	if at < 0 {
		return nil, errCodexEntry
	}
	after := strings.Join([]string{string(config[:at]), string(config[at:])}, "\n"+codexAgentLine)

	entry := map[string]any{"command": command, "args": anyList(args)}
	was, rest, ok := codexServer(string(config))
	if !ok || !reflect.DeepEqual(was, entry) {
		return nil, errCodexEntry
	}
	entry["env_vars"] = anyList([]string{"SSH_AUTH_SOCK"})
	is, restAfter, ok := codexServer(after)
	if !ok || !reflect.DeepEqual(is, entry) || !reflect.DeepEqual(rest, restAfter) {
		return nil, errCodexEntry
	}
	return []byte(after), nil
}

// codexServer reads config as TOML and returns qory's entry of mcp_servers, and the
// document without it. ok is false when config does not read or has no such entry.
func codexServer(config string) (entry, rest map[string]any, ok bool) {
	if _, err := toml.Decode(config, &rest); err != nil {
		return nil, nil, false
	}
	servers, _ := rest["mcp_servers"].(map[string]any)
	entry, ok = servers[serverEntry].(map[string]any)
	delete(servers, serverEntry)
	return entry, rest, ok
}

// anyList is list as the TOML reader returns one.
func anyList(list []string) []any {
	out := make([]any, len(list))
	for i, v := range list {
		out[i] = v
	}
	return out
}
