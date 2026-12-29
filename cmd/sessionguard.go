package cmd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"time"

	"github.com/spf13/cobra"

	"github.com/qoryai/qory/internal/render"
	"github.com/qoryai/qory/internal/render/codex"
	"github.com/qoryai/qory/internal/sessionguard"
)

// exitRefused is the exit status with which a hook refuses a call on Claude Code and Codex.
const exitRefused = 2

// textGuardLate is the refusal of a call that qory did not decide in time.
const textGuardLate = "Try the call again: qory did not check it in time, so it is refused."

// newSessionGuard builds the hidden session-guard verb, which the hook of a limited session
// runs in the session's container for each call: it reads the call from standard input, asks
// the [render.HomeGuard] of the runtime with the [sessionguard.Rules] of the file, prints
// nothing for a call that may run, and ends with [exitRefused] and the refusal on standard
// error for any other, for one that it cannot read, and after [codex.GuardDeadline].
func newSessionGuard() *cobra.Command {
	return &cobra.Command{
		Use:         "session-guard runtime rules",
		Short:       "Check one call of a limited session, for its hook",
		Hidden:      true,
		Annotations: map[string]string{inWall: "session-guard"},
		Args:        exactArgs(2, "a runtime and the file of the session's rules"),
		RunE: func(cmd *cobra.Command, args []string) error {
			errOut := cmd.ErrOrStderr()
			timer := time.AfterFunc(codex.GuardDeadline, func() {
				fmt.Fprintln(errOut, textGuardLate)
				os.Exit(exitRefused)
			})
			defer timer.Stop()
			if err := checkCall(args[0], args[1], cmd.InOrStdin()); err != nil {
				fmt.Fprintln(errOut, err)
				return reported(&exitError{code: exitRefused})
			}
			return nil
		},
	}
}

// checkCall is the refusal of the call that in has, on the runtime name, with the rules in
// the file at path; nil when it may run.
func checkCall(name, path string, in io.Reader) error {
	guard, err := homeGuardOf(name)
	if err != nil {
		return err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var rules sessionguard.Rules
	if err := json.Unmarshal(data, &rules); err != nil {
		return err
	}
	call, err := io.ReadAll(in)
	if err != nil {
		return err
	}
	return guard.Call(rules, call)
}

// homeGuardOf is the [render.HomeGuard] of the runtime name.
func homeGuardOf(name string) (render.HomeGuard, error) {
	rt, err := render.Lookup(name)
	if err != nil {
		return nil, err
	}
	guard, ok := rt.(render.HomeGuard)
	if !ok {
		return nil, fmt.Errorf("Name a runtime that asks qory for each call.\n%s does not.", name)
	}
	return guard, nil
}

// checkParent is [render.HomeGuard.CheckProgram] of the runtime name for the program that
// started this process, which is the runtime itself: Linux names a process's program at
// /proc/<pid>/exe.
func checkParent(ctx context.Context, name string) error {
	guard, err := homeGuardOf(name)
	if err != nil {
		return err
	}
	program := parentFile("exe")
	if _, err := os.Stat(program); err != nil {
		return errors.New("Start this session in a wall: qory cannot see the program that runs it.")
	}
	return guard.CheckProgram(ctx, program)
}

// parentFile is the file name of the process that started this one, below /proc on Linux.
func parentFile(name string) string { return "/proc/" + strconv.Itoa(os.Getppid()) + "/" + name }

// tellParent prints text on the standard error of the program that started this one, where a
// person reads why the session did not start: Codex 0.180.0 leaves the text of a server's
// refusal out of its own error. A failure is passed over, since the refusal stands without.
func tellParent(text string) {
	out, err := os.OpenFile(parentFile("fd/2"), os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		return
	}
	defer out.Close()
	_, _ = fmt.Fprintln(out, text)
}
