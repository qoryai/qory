//go:build unix

package cmd

import (
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

// TestCodexFixedHasModesUnderAnyUmask is the Codex home of a walled run written under
// umask 077, from a harness with rules, a skill with a script its owner may run, and an
// agent: every folder of codex-fixed is 0755, the script 0755, and every other file 0644,
// so the wall's user reads them whatever qory's umask was. codex-home keeps 0700.
func TestCodexFixedHasModesUnderAnyUmask(t *testing.T) {
	base := t.TempDir()
	codexDir := filepath.Join(base, "home", "codex")
	files := map[string]fs.FileMode{
		"config.toml":                 0o644,
		"rules/default.rules":         0o644,
		"skills/check/SKILL.md":       0o644,
		"skills/check/scripts/run.sh": 0o755,
		"agents/reviewer.toml":        0o644,
	}
	content := map[string]string{
		"config.toml":                 "model = \"a-model\"\n",
		"rules/default.rules":         "prefix_rule(pattern = [\"ls\"], decision = \"allow\")\n",
		"skills/check/SKILL.md":       "---\nname: check\ndescription: Check the work.\n---\n\nRun scripts/run.sh.\n",
		"skills/check/scripts/run.sh": "#!/bin/sh\nexit 0\n",
		"agents/reviewer.toml":        "name = \"reviewer\"\n",
	}
	for name, mode := range files {
		p := filepath.Join(codexDir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content[name]), mode); err != nil {
			t.Fatal(err)
		}
	}
	checkout := filepath.Join(base, "co")
	root := filepath.Join(base, "run")
	for _, dir := range []string{checkout, root} {
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	old := syscall.Umask(0o077)
	t.Cleanup(func() { syscall.Umask(old) })
	if _, err := walledHome(codexPreparer(t), root, filepath.Join(base, "home"), checkout, checkout, nil, false, walledParts{}, []string{"/etc/codex"}); err != nil {
		t.Fatal(err)
	}
	fixed := filepath.Join(root, "codex-fixed")
	seen := 0
	err := filepath.WalkDir(fixed, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := os.Lstat(path)
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(fixed, path)
		want := fs.FileMode(0o644)
		switch {
		case info.IsDir():
			want = 0o755 | fs.ModeDir
		case files[filepath.ToSlash(rel)] == 0o755:
			want = 0o755
		}
		if info.Mode() != want {
			t.Errorf("%s has mode %v, want %v", rel, info.Mode(), want)
		}
		seen++
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(fixed, "skills", "check", "scripts", "run.sh")); err != nil || seen < len(files) {
		t.Fatalf("codex-fixed has %d entries and no copied script: %v", seen, err)
	}
	info, err := os.Lstat(filepath.Join(root, "codex-home"))
	if err != nil || info.Mode() != 0o700|fs.ModeDir {
		t.Errorf("codex-home has mode %v, %v, want %v", info.Mode(), err, 0o700|fs.ModeDir)
	}
}
