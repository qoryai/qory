package cmd

import (
	"context"
	"fmt"
	"net"

	"github.com/spf13/cobra"

	"github.com/qoryai/qory/internal/pool"
)

// newPoolChecks builds the hidden pool noun, whose verbs qory run pool starts inside a
// container of the agent's image, from qory's Linux build mounted there.
func newPoolChecks() *cobra.Command {
	c := &cobra.Command{
		Use:    "pool",
		Short:  "Checks that qory run pool starts in a container of the agent's image",
		Hidden: true,
	}
	c.AddCommand(newPoolMetadataCheck())
	return c
}

// metadataDial is how qory pool metadata-check connects, as [pool.Reached] takes it;
// nil is a [net.Dialer]'s. A test replaces it.
var metadataDial func(ctx context.Context, network, address string) (net.Conn, error)

// newPoolMetadataCheck builds the hidden metadata-check verb, [pool.ProbeArgs], what qory
// run pool runs as the entry point of a container of the agent's image before its first
// claim: it tries port 80 of each address of the cloud metadata service, as
// [pool.Reached] does, and prints each address that connected on its line. It exits 0
// either way, and takes no argument, flag or input.
func newPoolMetadataCheck() *cobra.Command {
	return &cobra.Command{
		Use:    "metadata-check",
		Short:  "Try the cloud metadata service from this container, and print each address that connected",
		Hidden: true,
		Args:   noArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			reached := pool.Reached(cmd.Context(), metadataDial)
			for _, address := range reached {
				if _, err := fmt.Fprintln(cmd.OutOrStdout(), address); err != nil {
					return err
				}
			}
			return nil
		},
	}
}
