package cmd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"slices"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"github.com/qoryai/forager/session"
	"github.com/qoryai/forager/session/runtimes"
	"github.com/qoryai/forager/wall"

	"github.com/qoryai/qory/internal/render"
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
// error for any other, for one that it cannot read, and after [render.HomeGuard.Deadline].
// After the refusal it calls [reportRefusal], which changes neither.
func newSessionGuard() *cobra.Command {
	return &cobra.Command{
		Use:         "session-guard runtime rules",
		Short:       "Check one call of a limited session, for its hook",
		Hidden:      true,
		Annotations: map[string]string{inWall: "session-guard"},
		Args:        exactArgs(2, "a runtime and the file of the session's rules"),
		RunE: func(cmd *cobra.Command, args []string) error {
			var call []byte
			guard, err := homeGuardOf(args[0])
			if err == nil {
				call, err = checkInTime(guard, args[1], cmd.InOrStdin())
			}
			if err != nil {
				fmt.Fprintln(cmd.ErrOrStderr(), err)
				reportRefusal(call, err.Error())
				return reported(&exitError{code: exitRefused})
			}
			return nil
		},
	}
}

// checkInTime is the call that in has, nil when it did not come to its end in time, and
// [checkCall] for it, or the refusal textGuardLate after [render.HomeGuard.Deadline].
func checkInTime(guard render.HomeGuard, path string, in io.Reader) (call []byte, err error) {
	late := time.After(guard.Deadline())
	read, done := make(chan []byte, 1), make(chan error, 1)
	go func() {
		call, err := io.ReadAll(in)
		read <- call
		if err == nil {
			err = checkCall(guard, path, call)
		}
		done <- err
	}()
	select {
	case call = <-read:
	case <-late:
		return nil, errors.New(textGuardLate)
	}
	select {
	case err = <-done:
		return call, err
	case <-late:
		return call, errors.New(textGuardLate)
	}
}

// reportTime is the most that a refusal waits for its report.
const reportTime = 250 * time.Millisecond

// reportRefusal sends the refusal of call, with its reason, to the run's record as the hook
// record ToolDenied, since Codex runs no hook after a refusal. It returns after reportTime at
// the latest, and a report that fails or panics is lost.
func reportRefusal(call []byte, reason string) {
	ctx, cancel := context.WithTimeout(context.Background(), reportTime)
	defer cancel()
	go func() {
		defer cancel()
		defer func() { _ = recover() }()
		var input map[string]any
		if json.Unmarshal(call, &input) != nil {
			return
		}
		record := map[string]any{"hook_event_name": "ToolDenied", "reason": reason}
		for _, key := range []string{"session_id", "tool_name", "tool_use_id", "agent_id", "agent_type"} {
			if value, ok := input[key]; ok {
				record[key] = value
			}
		}
		data, err := json.Marshal(record)
		if err != nil {
			return
		}
		_ = session.Forward(ctx, bytes.NewReader(data))
	}()
	<-ctx.Done()
}

// checkCall is the refusal by guard of call, with the rules in the file at path; nil when it
// may run.
func checkCall(guard render.HomeGuard, path string, call []byte) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var rules sessionguard.Rules
	if err := json.Unmarshal(data, &rules); err != nil {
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

// proofTime is the time limit of the test run of [newLimitedSession].
const proofTime = 60 * time.Second

// newLimitedSession builds the hidden limited-session verb, through which qory run starts
// the program of a limited session in the session's container, see [throughProof]: it starts
// it only once the program has passed [render.HomeGuard.Prove]. args are the settings that
// Forager puts before a launch's arguments, the runtime, --, the program and its arguments.
func newLimitedSession() *cobra.Command {
	return &cobra.Command{
		Use:                "limited-session runtime -- program [argument...]",
		Short:              "Start a session's program once a test run shows that qory can limit it",
		Hidden:             true,
		Annotations:        map[string]string{inWall: "limited-session"},
		DisableFlagParsing: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			err := limitedSession(cmd.Context(), args, homeGuardOf, syscall.Exec)
			fmt.Fprintln(cmd.ErrOrStderr(), err)
			return reported(err)
		},
	}
}

// limitedSession is [newLimitedSession] for args, with guardOf for the guard of a runtime and
// start to become the program. The test run and the session get the same program, arguments,
// variables and working folder. It returns only with an error.
func limitedSession(ctx context.Context, args []string, guardOf func(string) (render.HomeGuard, error), start func(string, []string, []string) error) error {
	i := slices.Index(args, "--")
	if i < 1 || i+1 == len(args) {
		return errors.New("Name a runtime, then -- and its program.")
	}
	guard, err := guardOf(args[i-1])
	if err != nil {
		return err
	}
	program, err := exec.LookPath(args[i+1])
	if err != nil {
		return err
	}
	tested, err := os.Stat(program)
	if err != nil {
		return err
	}
	launch := slices.Concat(args[:i-1], args[i+2:])
	ctx, cancel := context.WithTimeout(ctx, proofTime)
	defer cancel()
	if err := guard.Prove(ctx, program, launch); err != nil {
		return err
	}
	if now, err := os.Stat(program); err != nil || !os.SameFile(tested, now) || !now.ModTime().Equal(tested.ModTime()) {
		return fmt.Errorf("Start the run again: %s changed while qory tested it.", program)
	}
	return start(program, append([]string{args[i+1]}, launch...), os.Environ())
}

// throughProof is spec, the spec of a limited session on the runtime name, that starts its
// program through [newLimitedSession]. Forager checks the arguments up to a --, so this
// checks them first.
func throughProof(spec session.SessionSpec, name string) (session.SessionSpec, error) {
	if c, ok := spec.Runtime.(runtimes.ArgsChecker); ok {
		if err := c.CheckArgs(spec.Args); err != nil {
			return spec, err
		}
	}
	spec.Args = slices.Concat([]string{"limited-session", name, "--", spec.Command}, spec.Args)
	spec.Command = wall.HelperPath
	return spec, nil
}
