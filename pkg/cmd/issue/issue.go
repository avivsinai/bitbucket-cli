package issue

import (
	"errors"
	"slices"

	"github.com/spf13/cobra"

	"github.com/avivsinai/bitbucket-cli/pkg/cmdutil"
)

var errIssuesRemoved = errors.New("issue tracking is gone: Atlassian removed Bitbucket Cloud Issues on 20 August 2026 (the API returns 410 Gone); track issues in Jira")

// NewCmdIssue returns a hidden command that explains the removal, so existing
// scripts do not get "unknown command".
func NewCmdIssue(_ *cmdutil.Factory) *cobra.Command {
	return &cobra.Command{
		Use:   "issue",
		Short: "Bitbucket Cloud issues (removed by Atlassian)",
		Long: `Atlassian removed the Bitbucket Cloud issue tracker on 20 August 2026, and its
API now answers 410 Gone. Bitbucket Data Center never had one. Track issues in
Jira instead.`,
		Hidden: true,
		// The old subcommands and their flags arrive here as plain arguments.
		DisableFlagParsing: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) == 0 || slices.Contains(args, "--help") || slices.Contains(args, "-h") {
				return cmd.Help()
			}
			return errIssuesRemoved
		},
	}
}
