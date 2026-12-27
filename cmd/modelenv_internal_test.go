package cmd

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/qoryai/qory/internal/compose"
	"github.com/qoryai/qory/internal/config"
	"github.com/qoryai/qory/internal/render"
	"github.com/qoryai/qory/internal/ui"
)

// TestModelCheckWithoutRuntimeData checks a runtime whose descriptor has model.overrides
// and whose renderer has no data of its own: claude's runtime with its EnvAt and without
// its ModelCheck. The four places every runtime shares are checked, the checkout's
// settings file is not read, and the refusal has no closing line.
func TestModelCheckWithoutRuntimeData(t *testing.T) {
	rt, err := render.Lookup("claude")
	if err != nil {
		t.Fatal(err)
	}
	plain := struct {
		render.Runtime
		render.EnvSetter
	}{rt, rt.(render.EnvSetter)}
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, ".claude"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".claude", "settings.json"), []byte(`{"env": {"ANTHROPIC_DEFAULT_OPUS_MODEL": "o"}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	res := &compose.Result{
		Settings: map[string]map[string]map[string]any{"claude": {"settings.json": {"env": map[string]any{"ANTHROPIC_DEFAULT_HAIKU_MODEL": "h"}}}},
		Exported: map[string]string{"ANTHROPIC_MODEL": "core"},
	}
	conf := config.Config{
		Env:    map[string]string{"CLAUDE_CODE_EFFORT_LEVEL": "high"},
		Launch: map[string]config.Launch{"claude": {Env: map[string]string{"ANTHROPIC_DEFAULT_SONNET_MODEL": "s"}}},
	}
	at := places{root: root, dir: filepath.Join(root, ".qory"), home: filepath.Join(root, ".qory", "harness")}
	rows, err := checkModelVariables(res, conf, []render.Runtime{plain}, at, true)
	// The fragment's module is the one SetBy records, none here.
	want := "Remove env.ANTHROPIC_DEFAULT_HAIKU_MODEL from settings/claude/settings.json in module .\n" +
		"  settings/claude/settings.json in module  sets env.ANTHROPIC_DEFAULT_HAIKU_MODEL, a model variable.\n" +
		"Remove env.ANTHROPIC_MODEL from qory-module.yaml in module core.\n" +
		"  qory-module.yaml in module core sets env.ANTHROPIC_MODEL, a model variable.\n" +
		"Remove CLAUDE_CODE_EFFORT_LEVEL from env in " + ui.Short(config.Default, root) + ".\n" +
		"  env in " + ui.Short(config.Default, root) + " sets CLAUDE_CODE_EFFORT_LEVEL, a model variable.\n" +
		"Remove env.ANTHROPIC_DEFAULT_SONNET_MODEL from harness.launch.claude.env in " + ui.Short(config.Default, root) + ".\n" +
		"  harness.launch.claude.env in " + ui.Short(config.Default, root) + " sets env.ANTHROPIC_DEFAULT_SONNET_MODEL, a model variable."
	if err == nil || err.Error() != want || rows != nil {
		t.Errorf("rows %v, err:\n%v\nwant:\n%s", rows, err, want)
	}
}
