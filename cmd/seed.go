package cmd

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/spf13/cobra"

	"github.com/qoryai/qory/internal/prebuild"
)

// textSeedFailed is the line of a seed step that failed, which the build reads as its
// last line.
const textSeedFailed = prebuild.Prefix + "%s"

// seedContext is ctx, done at the first signal the seed verb gets that would end or stop
// it: the engine's SIGTERM, or any signal a command sends it, such as kill -HUP 1, as the
// verb is the container's first process. The signals whose default is to stop a process,
// SIGTSTP, SIGTTIN and SIGTTOU, also end it. The verb then stops the commands and ends
// with their failure, never killed or stopped by the signal. SIGCHLD, SIGURG, SIGWINCH
// and SIGCONT, whose default is to do neither, do not end it.
func seedContext(ctx context.Context) (context.Context, func()) {
	ctx, cancel := context.WithCancel(ctx)
	got := make(chan os.Signal, 8)
	signal.Notify(got)
	go func() {
		for {
			select {
			case s := <-got:
				switch s {
				case syscall.SIGCHLD, syscall.SIGURG, syscall.SIGWINCH, syscall.SIGCONT:
					continue
				}
				cancel()
				return
			case <-ctx.Done():
				return
			}
		}
	}()
	return ctx, func() {
		signal.Stop(got)
		cancel()
	}
}

// seedPaths are the seed verb's paths: the container's, which tests change.
var seedPaths = prebuild.ContainerPaths

// newSeed builds the hidden seed verb, what a run's build runs from the qory helper
// as the entry point of a container of the image, as the wall user: it runs the
// configuration's onCreateCommand and updateContentCommand in /workspace and moves the
// tree to /qory/seed, as [prebuild.Seed] has it. Its lines and its failure go to
// standard output, where the build passes them on, and the commands' output to standard
// error. A failure exits with the status of its cause, as [prebuild.SeedStatus] has it.
func newSeed() *cobra.Command {
	return &cobra.Command{
		Use:         "seed",
		Short:       "Run the image's creation commands and store the tree",
		Hidden:      true,
		Annotations: map[string]string{inWall: "seed"},
		Args:        noArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx, stop := seedContext(cmd.Context())
			defer stop()
			err := prebuild.Seed(ctx, seedPaths, os.Environ(), cmd.OutOrStdout(), cmd.ErrOrStderr())
			if err != nil {
				fmt.Fprintf(cmd.OutOrStdout(), textSeedFailed+"\n", err)
				// The status tells the build the failure's cause, [prebuild.SeedStatus].
				return reported(&exitError{code: prebuild.SeedStatus(err)})
			}
			return nil
		},
	}
}
