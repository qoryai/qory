package cmd

import (
	_ "embed"
	"fmt"
	"os"
	"path/filepath"
	"slices"

	"github.com/spf13/cobra"

	"github.com/qoryai/qory/internal/render"
	"github.com/qoryai/qory/internal/ui"
)

// apiarySkillName is the name of the skill qory setup skill writes, and the name of its
// folder in each skill folder.
const apiarySkillName = "qory-apiary"

// apiarySkill is the skill's SKILL.md, carried in the binary.
//
//go:embed skills/qory-apiary/SKILL.md
var apiarySkill []byte

// newSetupSkill builds the setup skill verb, which writes the Qory Apiary skill into
// each runtime's skill folder in the home folder.
func newSetupSkill() *cobra.Command {
	return &cobra.Command{
		Use:   "skill",
		Short: "Give your agents the skill to read runs on Qory Apiary and set variables",
		Long: `Write the Qory Apiary skill into each runtime's skill folder in your home folder, such
as ~/.claude/skills and ~/.agents/skills. With the skill, an agent reads runs on Qory
Apiary and sets the variables and secrets that a run waits for.

The skill is qory-apiary/SKILL.md in each folder. Each run of qory setup skill writes it
again from this qory, and leaves every other skill as it is.

More: ` + apiaryDocs,
		Args: noArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			home, err := os.UserHomeDir()
			if err != nil {
				return err
			}
			u := ui.New(cmd.OutOrStdout())
			for _, folder := range skillFolders() {
				dir := filepath.Join(home, filepath.FromSlash(folder), apiarySkillName)
				if err := os.MkdirAll(dir, 0o755); err != nil {
					return fmt.Errorf("Check that %s can be written: %w", dir, err)
				}
				file := filepath.Join(dir, "SKILL.md")
				if err := os.WriteFile(file, apiarySkill, 0o644); err != nil {
					return fmt.Errorf("Check that %s can be written: %w", file, err)
				}
				u.Success("wrote %s", ui.Short(file, ""))
			}
			return nil
		},
	}
}

// skillFolders are the skill folders of every runtime qory renders, each once, in the
// order of the runtimes' names.
func skillFolders() []string {
	var folders []string
	for _, name := range render.Names() {
		rt, _ := render.Lookup(name)
		for _, f := range render.SkillFolders(rt) {
			if !slices.Contains(folders, f) {
				folders = append(folders, f)
			}
		}
	}
	return folders
}
