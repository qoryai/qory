package cmd

import (
	"github.com/spf13/cobra"

	"github.com/qoryai/qory/internal/reviewfiles"
)

// newReviewFiles builds the hidden review-files verb: the MCP server qory_review that the
// Codex of a review session, or of the session that writes the locked checks, starts in the
// session's container, which serves read-only file tools on the folders of its arguments,
// since Codex has no file tool. --exclude is a name of the files that it leaves out, as
// grep's is. It reads JSON-RPC messages on standard input and writes its responses, and
// nothing else, on standard output. Its annotation [inWall] turns off the check for a newer
// qory release, [StartUpdateCheck], inside the container.
func newReviewFiles() *cobra.Command {
	var exclude []string
	cmd := &cobra.Command{
		Use:         "review-files folder...",
		Short:       "Serve read-only file tools over MCP on a session's folders",
		Hidden:      true,
		Annotations: map[string]string{inWall: "review-files"},
		Args: func(cmd *cobra.Command, args []string) error {
			return input(cobra.MinimumNArgs(1)(cmd, args))
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			return reviewfiles.Serve(args, exclude, cmd.InOrStdin(), cmd.OutOrStdout())
		},
	}
	cmd.Flags().StringArrayVar(&exclude, "exclude", nil, "Leave out the files whose name matches this pattern")
	return cmd
}
