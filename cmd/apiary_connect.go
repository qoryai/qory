package cmd

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/qoryai/qory/internal/apiarydir"
	"github.com/qoryai/qory/internal/exports"
	"github.com/qoryai/qory/internal/mcpserver"
	"github.com/qoryai/qory/internal/sourcetext"
	"github.com/qoryai/qory/internal/ui"
)

// serverEntry is the name of qory's MCP server in the settings of Claude Code and Codex.
const serverEntry = "qory"

// connectTimeout is how long one command of Claude Code or Codex may take; a test shortens
// it.
var connectTimeout = 30 * time.Second

// agentProgram is a program that a log-in adds qory to: its name for a person, its command
// and the arguments that add an MCP server for the user, before the server's command.
type agentProgram struct {
	name, command string
	// remove are the arguments that remove the server first, for a program whose add
	// fails when the entry is there.
	remove []string
	add    []string
	// finish, when set, does what add cannot, after it added the server's command with
	// its args.
	finish func(u *ui.UI, command string, args []string)
}

// agentPrograms are the programs, in the order a line lists them. codex mcp add replaces an
// entry, and claude mcp add does not.
var agentPrograms = []agentProgram{
	{
		name: "Claude Code", command: "claude",
		remove: []string{"mcp", "remove", "--scope", "user", serverEntry},
		add:    []string{"mcp", "add", "--scope", "user", serverEntry, "--"},
	},
	{
		name: "Codex", command: "codex",
		add:    []string{"mcp", "add", serverEntry, "--"},
		finish: letCodexPassTheSSHAgent,
	},
}

// connectPrograms adds qory apiary mcp for the server at server to each of
// [agentPrograms] on the PATH, with the program's command for it, and prints one line for
// the ones it was added to. Each program that fails has a line in the error. ctx's end
// stops it before the next program: the one it is at gets its whole entry, since Claude
// Code has none between the remove and the add.
func connectPrograms(ctx context.Context, out io.Writer, server string) error {
	self, err := lastingPath()
	if err != nil {
		return err
	}
	args := []string{"apiary", "mcp", server}
	var added, failed []string
	var finish []func(*ui.UI, string, []string)
	var stopped bool
	for _, p := range agentPrograms {
		if stopped = ctx.Err() != nil; stopped {
			break
		}
		path, err := exec.LookPath(p.command)
		if err != nil {
			continue
		}
		if p.remove != nil {
			// With no entry there the program fails, and nothing is to remove.
			_ = runAgentProgram(path, p.remove)
		}
		if err := runAgentProgram(path, slices.Concat(p.add, []string{self}, args)); err != nil {
			failed = append(failed, fmt.Sprintf("Fix this in %s, then run this again: %s", p.name, err))
			continue
		}
		added = append(added, p.name)
		if p.finish != nil {
			finish = append(finish, p.finish)
		}
	}
	if len(added) > 0 {
		u := ui.New(out)
		u.Success("Added to %s", strings.Join(added, " and "))
		for _, f := range finish {
			f(u, self, args)
		}
	}
	switch {
	case stopped:
		return errStopped
	case len(failed) > 0:
		return errors.New(strings.Join(failed, "\n"))
	case len(added) == 0:
		return errors.New("Claude Code or Codex not found. Install one, then run this again.")
	}
	return nil
}

// runAgentProgram runs the program at path with args and no input, up to [connectTimeout].
// It runs apart from the terminal, so Ctrl-C reaches qory alone. The error of a failure is
// what the program printed, shortened.
func runAgentProgram(path string, args []string) error {
	ctx, cancel := context.WithTimeout(context.Background(), connectTimeout)
	defer cancel()
	c := exec.CommandContext(ctx, path, args...)
	inOwnGroup(c)
	// The program may be writing its settings: it gets a signal to end, not a kill.
	c.Cancel = func() error { return interruptGroup(c) }
	c.WaitDelay = 5 * time.Second
	b, err := c.CombinedOutput()
	killGroup(c)
	if err == nil {
		return nil
	}
	if text := shortText(string(b)); text != "" {
		return errors.New(text)
	}
	return err
}

// lastingPath is the path of this qory that stays right after an update: the qory on the
// PATH when it is this program, such as Homebrew's link, which os.Executable can return as
// the folder of one version.
func lastingPath() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	onPath, err := exec.LookPath("qory")
	if err != nil {
		return exe, nil
	}
	a, errA := os.Stat(exe)
	b, errB := os.Stat(onPath)
	if errA != nil || errB != nil || !os.SameFile(a, b) {
		return exe, nil
	}
	return filepath.Abs(onPath)
}

// maxShortText is the most characters of [shortText].
const maxShortText = 200

// shortText is text from a server or a program as [cleanLine] cleans it, cut at
// [maxShortText] characters.
func shortText(s string) string { return cleanLine(s, maxShortText) }

// cleanLine is text that qory did not write as one line prints it: each hidden character
// written out, a value that contains a secret of Qory left out, on one line and cut at
// limit characters.
func cleanLine(s string, limit int) string {
	s = exports.Value(strings.Join(strings.Fields(sourcetext.Escape(s)), " "), false)
	if r := []rune(s); len(r) > limit {
		return string(r[:limit]) + "…"
	}
	return s
}

// newApiaryMCP builds the hidden qory apiary mcp: the MCP server that Claude Code and
// Codex start after a log-in, for the Qory Apiary at its address. It has no tools yet.
func newApiaryMCP() *cobra.Command {
	return &cobra.Command{
		Use:    "mcp <address>",
		Short:  "Serve Qory Apiary to Claude Code and Codex over MCP",
		Hidden: true,
		Args:   oneAddress("qory apiary mcp"),
		RunE: func(cmd *cobra.Command, args []string) error {
			if _, err := apiarydir.HostName(args[0]); err != nil {
				return input(err)
			}
			s := &mcpserver.Server{Command: "qory apiary mcp", Name: serverEntry, Version: build().title()}
			return s.Serve(cmd.InOrStdin(), cmd.OutOrStdout())
		},
	}
}
