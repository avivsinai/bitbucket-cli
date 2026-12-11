package pr

import (
	"context"
	"fmt"
	"strconv"
	"time"

	"github.com/spf13/cobra"

	"github.com/avivsinai/bitbucket-cli/pkg/bbdc"
	"github.com/avivsinai/bitbucket-cli/pkg/cmdutil"
)

type autoMergeOptions struct {
	Project     string
	Repo        string
	ID          int
	Strategy    string
	Message     string
	CloseSource bool
}

func newAutoMergeCmd(f *cmdutil.Factory) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "auto-merge",
		Short: "Manage pull request auto-merge (DC only)",
		Long: `Enable, disable, or check the status of auto-merge for a pull request.
When auto-merge is enabled, the pull request is merged automatically once
all required conditions (approvals, build checks) are met.

Data Center only. Not yet supported on Cloud.`,
		Example: `  # Enable auto-merge for a pull request
  bkt pr auto-merge enable 42

  # Check auto-merge status
  bkt pr auto-merge status 42

  # Disable auto-merge
  bkt pr auto-merge disable 42`,
	}

	cmd.AddCommand(newAutoMergeEnableCmd(f))
	cmd.AddCommand(newAutoMergeDisableCmd(f))
	cmd.AddCommand(newAutoMergeStatusCmd(f))

	return cmd
}

func newAutoMergeEnableCmd(f *cmdutil.Factory) *cobra.Command {
	opts := &autoMergeOptions{CloseSource: true}
	cmd := &cobra.Command{
		Use:   "enable <id>",
		Short: "Enable auto-merge for a pull request (DC only)",
		Long: `Enable auto-merge for a pull request on Data Center. The pull request will be
merged automatically when all preconditions are satisfied. You can optionally
specify a merge strategy and a custom merge commit message.

If every merge check already passes, Data Center merges the pull request at
once instead of waiting. If auto-merge is already requested, Data Center keeps
the existing request and its message.`,
		Example: `  # Enable auto-merge with defaults
  bkt pr auto-merge enable 42

  # Enable with a specific merge strategy and message
  bkt pr auto-merge enable 42 --strategy squash --message "Squash merge feature X"`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			id, err := strconv.Atoi(args[0])
			if err != nil {
				return fmt.Errorf("invalid pull request id %q", args[0])
			}
			opts.ID = id
			return runAutoMergeEnable(cmd, f, opts)
		},
	}

	cmd.Flags().StringVar(&opts.Project, "project", "", "Bitbucket project key override")
	cmd.Flags().StringVar(&opts.Repo, "repo", "", "Repository slug override")
	cmd.Flags().StringVar(&opts.Strategy, "strategy", "", "Merge strategy ID (leave empty for default)")
	cmd.Flags().StringVar(&opts.Message, "message", "", "Custom merge commit message")
	cmd.Flags().BoolVar(&opts.CloseSource, "close-source", opts.CloseSource, "Close source branch when auto-merge completes")
	_ = cmd.Flags().MarkDeprecated("close-source", "Data Center has no such auto-merge option; it is ignored")

	return cmd
}

func newAutoMergeDisableCmd(f *cmdutil.Factory) *cobra.Command {
	opts := &autoMergeOptions{}
	cmd := &cobra.Command{
		Use:   "disable <id>",
		Short: "Disable auto-merge (DC only)",
		Long:  `Disable auto-merge for a pull request on Data Center. The pull request will no longer merge automatically.`,
		Example: `  # Disable auto-merge
  bkt pr auto-merge disable 42`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			id, err := strconv.Atoi(args[0])
			if err != nil {
				return fmt.Errorf("invalid pull request id %q", args[0])
			}
			opts.ID = id
			return runAutoMergeDisable(cmd, f, opts)
		},
	}
	cmd.Flags().StringVar(&opts.Project, "project", "", "Bitbucket project key override")
	cmd.Flags().StringVar(&opts.Repo, "repo", "", "Repository slug override")
	return cmd
}

func newAutoMergeStatusCmd(f *cmdutil.Factory) *cobra.Command {
	opts := &autoMergeOptions{}
	cmd := &cobra.Command{
		Use:   "status <id>",
		Short: "Show auto-merge configuration (DC only)",
		Long:  `Show the current auto-merge configuration for a pull request on Data Center, including whether it is enabled, the merge strategy, and commit message.`,
		Example: `  # Check auto-merge status
  bkt pr auto-merge status 42`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			id, err := strconv.Atoi(args[0])
			if err != nil {
				return fmt.Errorf("invalid pull request id %q", args[0])
			}
			opts.ID = id
			return runAutoMergeStatus(cmd, f, opts)
		},
	}

	cmd.Flags().StringVar(&opts.Project, "project", "", "Bitbucket project key override")
	cmd.Flags().StringVar(&opts.Repo, "repo", "", "Repository slug override")
	return cmd
}

func runAutoMergeEnable(cmd *cobra.Command, f *cmdutil.Factory, opts *autoMergeOptions) error {
	ios, err := f.Streams()
	if err != nil {
		return err
	}

	_, ctxCfg, host, err := cmdutil.ResolveContext(f, cmd, cmdutil.FlagValue(cmd, "context"))
	if err != nil {
		return err
	}
	if host.Kind != "dc" {
		return fmt.Errorf("auto-merge enable currently supports Data Center contexts only")
	}

	projectKey := cmdutil.FirstNonEmpty(opts.Project, ctxCfg.ProjectKey)
	repoSlug := cmdutil.FirstNonEmpty(opts.Repo, ctxCfg.DefaultRepo)
	if projectKey == "" || repoSlug == "" {
		return fmt.Errorf("context must supply project and repo; use --project/--repo if needed")
	}

	client, err := cmdutil.NewDCClient(host)
	if err != nil {
		return err
	}

	ctx, cancel := context.WithTimeout(cmd.Context(), 10*time.Second)
	defer cancel()

	settings := bbdc.AutoMergeSettings{
		StrategyID:    opts.Strategy,
		CommitMessage: opts.Message,
		CloseSource:   opts.CloseSource,
	}

	pr, err := client.RequestAutoMerge(ctx, projectKey, repoSlug, opts.ID, settings)
	if err != nil {
		return err
	}

	msg := "✓ Auto-merge enabled for pull request #%d\n"
	if pr.State == "MERGED" {
		msg = "✓ Pull request #%d merged at once: its checks already pass\n"
	}
	_, err = fmt.Fprintf(ios.Out, msg, opts.ID)
	return err
}

func runAutoMergeDisable(cmd *cobra.Command, f *cmdutil.Factory, opts *autoMergeOptions) error {
	ios, err := f.Streams()
	if err != nil {
		return err
	}

	_, ctxCfg, host, err := cmdutil.ResolveContext(f, cmd, cmdutil.FlagValue(cmd, "context"))
	if err != nil {
		return err
	}
	if host.Kind != "dc" {
		return fmt.Errorf("auto-merge disable currently supports Data Center contexts only")
	}

	projectKey := cmdutil.FirstNonEmpty(opts.Project, ctxCfg.ProjectKey)
	repoSlug := cmdutil.FirstNonEmpty(opts.Repo, ctxCfg.DefaultRepo)
	if projectKey == "" || repoSlug == "" {
		return fmt.Errorf("context must supply project and repo; use --project/--repo if needed")
	}

	client, err := cmdutil.NewDCClient(host)
	if err != nil {
		return err
	}

	ctx, cancel := context.WithTimeout(cmd.Context(), 10*time.Second)
	defer cancel()

	if err := client.DisableAutoMerge(ctx, projectKey, repoSlug, opts.ID); err != nil {
		return err
	}

	if _, err := fmt.Fprintf(ios.Out, "✓ Auto-merge disabled for pull request #%d\n", opts.ID); err != nil {
		return err
	}
	return nil
}

func runAutoMergeStatus(cmd *cobra.Command, f *cmdutil.Factory, opts *autoMergeOptions) error {
	ios, err := f.Streams()
	if err != nil {
		return err
	}

	_, ctxCfg, host, err := cmdutil.ResolveContext(f, cmd, cmdutil.FlagValue(cmd, "context"))
	if err != nil {
		return err
	}
	if host.Kind != "dc" {
		return fmt.Errorf("auto-merge status currently supports Data Center contexts only")
	}

	projectKey := cmdutil.FirstNonEmpty(opts.Project, ctxCfg.ProjectKey)
	repoSlug := cmdutil.FirstNonEmpty(opts.Repo, ctxCfg.DefaultRepo)
	if projectKey == "" || repoSlug == "" {
		return fmt.Errorf("context must supply project and repo; use --project/--repo if needed")
	}

	client, err := cmdutil.NewDCClient(host)
	if err != nil {
		return err
	}

	ctx, cancel := context.WithTimeout(cmd.Context(), 10*time.Second)
	defer cancel()

	settings, err := client.GetAutoMerge(ctx, projectKey, repoSlug, opts.ID)
	if err != nil {
		return err
	}

	payload := map[string]any{
		"project":      projectKey,
		"repo":         repoSlug,
		"pull_request": opts.ID,
		"auto_merge":   settings,
	}

	return cmdutil.WriteOutput(cmd, ios.Out, payload, func() error {
		if settings == nil || !settings.Enabled {
			_, err := fmt.Fprintf(ios.Out, "Auto-merge disabled for pull request #%d\n", opts.ID)
			return err
		}
		line := "Auto-merge enabled\n"
		if settings.StrategyID != "" {
			line = fmt.Sprintf("Auto-merge enabled using strategy %s\n", settings.StrategyID)
		}
		if _, err := fmt.Fprint(ios.Out, line); err != nil {
			return err
		}
		if settings.CommitMessage != "" {
			if _, err := fmt.Fprintf(ios.Out, "Message: %s\n", settings.CommitMessage); err != nil {
				return err
			}
		}
		return nil
	})
}
