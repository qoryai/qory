package cmd

import (
	"fmt"
	"os"

	"github.com/spf13/cobra"

	"github.com/qoryai/qory/internal/config"
	"github.com/qoryai/qory/internal/exports"
	"github.com/qoryai/qory/internal/statusfd"
	"github.com/qoryai/qory/internal/ui"
)

// Version is the release version, set at build time with
//
//	go build -ldflags "-X github.com/qoryai/qory/cmd.Version=v1.2.3"
//
// A build without that flag leaves it "dev", and qory version then reports what Go
// recorded about the build instead: the module version for an install from a tag, else the
// commit of the checkout it was built from.
var Version = "dev"

// Commit is the commit a release was built from, set at build time beside [Version] with
//
//	go build -ldflags "-X github.com/qoryai/qory/cmd.Commit=a1b2c3d"
//
// It is read only when Go recorded no vcs.revision for the build; a build from a git
// checkout has one, and a release does too, so the flag is the fallback for a build
// from an exported tree.
var Commit = ""

// Root builds the command tree and returns its root command. Every caller builds its own
// tree: [Execute] to run one, and the gendocs generator to write the command reference
// under docs/commands. The tree keeps no state between calls, so a test may build it,
// point its output at a buffer, and run it with SetArgs.
//
// Usage and errors are silenced on the root, because this tool prints both itself: a
// command reports its own failure through the ui package, and the main package prints
// whatever reaches it. A flag cobra cannot parse and an argument a command does not take
// come back as input errors, for which [ExitCode] returns [ExitInput].
func Root() *cobra.Command {
	root := &cobra.Command{
		Use:   "qory",
		Short: "Get your coding agent ready to work, and keep it in check",
		Long: `qory gets your coding agent ready to work, and keeps it in check.

  harness     build the agent's harness from modules, once for every agent you use
  worktree    give each branch a separate worktree, ready to work
  run         run the agent behind a proxy: recorded; behind a wall, fenced, no tokens inside
  access-key  make the key this machine signs its runs to the server with
  apiary      debug runs on a Qory Apiary server
  work-item   read the work item of this run
  artifact    pull and push the artifacts of a work item

It serves Claude Code, Codex, Gemini CLI, OpenCode, Cursor, Copilot CLI, Amp, Goose, and
any tool that reads AGENTS.md.

Start with qory setup repo in a repository, or qory setup example to try it.

Shortcuts:
  hc  harness compose
  hi  harness inspect
  hr  harness remove
  hl  harness launch
  wa  worktree add
  wr  worktree remove
  wl  worktree list

More: https://github.com/qoryai/qory`,
		SilenceUsage:  true,
		SilenceErrors: true,
		// The server's variables are read into memory and removed from the environment
		// before any command starts anything, so nothing qory starts inherits them. qory
		// run alone starts writing to the status descriptor that main claimed, when main
		// has not started it already. No
		// command of the tree sets a PersistentPreRun of its own, which would replace
		// this one.
		PersistentPreRun: func(c *cobra.Command, _ []string) {
			config.TakeServerVariables()
			if c.CommandPath() == "qory run" {
				statusfd.Setup(c.ErrOrStderr())
			}
		},
	}
	// The completion script is qory setup completion, and setup shell loads it.
	root.CompletionOptions.DisableDefaultCmd = true
	root.AddCommand(newVersion(), newUpdate(), newSetup(), newHarness(), newWorktree(), newConfig(), newRun(), newGateway(), newImage(), newAccessKeyCommand(), newApiary(), newWorkItem(), newArtifact(), newDestination(), newReviewFiles(), newSessionGuard(), newLimitedSession(), newPoolChecks())
	root.AddCommand(shortcuts()...)
	root.AddCommand(worktreeShortcuts()...)
	root.PersistentFlags().BoolP("verbose", "v", false, "print more of what the command does; each command's help lists what")
	// An error of pflag's prints the flag or the value as written, and each word of it
	// that contains a key or a code, such as qrk_, prints as a phrase.
	root.SetFlagErrorFunc(func(_ *cobra.Command, err error) error { return input(exports.HideValueError(err, "")) })
	usage := root.UsageFunc()
	root.SetUsageFunc(func(c *cobra.Command) error {
		PlainFlags(c)
		return usage(c)
	})
	maskHelpTopics(root)
	return root
}

// maskHelpTopics makes cobra's help command print each topic it does not find, a value
// that contains a key or a code, such as qrk_, as [exports.Value] prints it. The help
// command prints that line itself, to standard error, and returns no error.
//
// shortcut: it wraps the Run of cobra's default help command, found by the name help;
// replace it with a help command of qory's when cobra's command changes or qory needs one.
func maskHelpTopics(root *cobra.Command) {
	root.InitDefaultHelpCmd()
	for _, c := range root.Commands() {
		if c.Name() != "help" || c.Run == nil {
			continue
		}
		run := c.Run
		c.Run = func(c *cobra.Command, args []string) { run(c, exports.Values(args)) }
	}
}

// verbose reports whether the root's --verbose was given, for any command of the tree.
func verbose(cmd *cobra.Command) bool {
	v, _ := cmd.Root().PersistentFlags().GetBool("verbose")
	return v
}

// buzzing starts a [ui.Swarm] under what cmd prints to the terminal, and returns what
// stops it. The swarm goes under the output when that is the terminal, with the errors
// printing through it too when they go there as well, and under the errors when only
// they do, which is where a verb run with --path by the shell function prints its rows.
// A command calls it first thing, deferring the stop, when it works for a while between
// lines and never hands the terminal to another program.
func buzzing(cmd *cobra.Command) (stop func()) {
	out, errOut := cmd.OutOrStdout(), cmd.ErrOrStderr()
	if s := ui.Buzz(out); s != nil {
		cmd.SetOut(s)
		cmd.SetErr(s.Beside(errOut))
		return s.Stop
	}
	if s := ui.Buzz(errOut); s != nil {
		cmd.SetErr(s)
		return s.Stop
	}
	return func() {}
}

// noArgs is [cobra.NoArgs] returning an input error, so a stray argument exits with
// [ExitInput], and printing the argument as [exports.Value] prints it.
func noArgs(cmd *cobra.Command, args []string) error {
	if len(args) > 0 {
		return input(fmt.Errorf("unknown command %s for %q", exports.Value(args[0], true), cmd.CommandPath()))
	}
	return nil
}

// Execute builds the command tree, runs the command the arguments select, and returns its
// error. The caller decides what to print and which status to exit with: [ErrReported]
// reports whether the command printed the failure itself, [ExitCode] which status it gets.
func Execute() error {
	err := Root().Execute()
	// An error of cobra's, such as that of a command qory does not have, prints an
	// argument as written before any check of qory's runs. When an argument contains a
	// key or a code, such as qrk_, each word of the error that contains one, quoted or
	// not, prints as a phrase.
	for _, arg := range os.Args[1:] {
		if exports.Value(arg, false) != arg {
			return exports.HideValueError(err, "")
		}
	}
	return err
}

// RunsQoryRun reports whether args, the arguments after the program's name, start qory
// run itself, and not one of its subcommands, before cobra parses a flag: the main package
// starts the writes to the status descriptor then, so an error of the flags reaches it.
func RunsQoryRun(args []string) bool {
	c, _, err := Root().Find(args)
	return err == nil && c.CommandPath() == "qory run"
}
