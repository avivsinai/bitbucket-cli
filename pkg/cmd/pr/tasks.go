package pr

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/avivsinai/bitbucket-cli/pkg/bbcloud"
	"github.com/avivsinai/bitbucket-cli/pkg/bbdc"
	"github.com/avivsinai/bitbucket-cli/pkg/cmdutil"
)

const taskRequestTimeout = 10 * time.Second

type taskOptions struct {
	commentAnchorOptions
	Project   string
	Repo      string
	Workspace string
	ID        int
	TaskID    int
	Text      string
}

// taskView is the normalized, host-agnostic shape the CLI prints. Data Center
// states are OPEN/RESOLVED; Cloud's UNRESOLVED is normalized to OPEN.
type taskView struct {
	ID    int    `json:"id"`
	State string `json:"state"`
	Text  string `json:"text"`
}

func dcTaskView(t bbdc.PullRequestTask) taskView {
	return taskView{ID: t.ID, State: t.State, Text: t.Text}
}

func cloudTaskView(t bbcloud.PullRequestTask) taskView {
	state := t.State
	if state == bbcloud.TaskStateUnresolved {
		state = "OPEN"
	}
	return taskView{ID: t.ID, State: state, Text: t.Content.Raw}
}

func dcTaskViews(tasks []bbdc.PullRequestTask) []taskView {
	views := make([]taskView, 0, len(tasks))
	for _, t := range tasks {
		views = append(views, dcTaskView(t))
	}
	return views
}

func cloudTaskViews(tasks []bbcloud.PullRequestTask) []taskView {
	views := make([]taskView, 0, len(tasks))
	for _, t := range tasks {
		views = append(views, cloudTaskView(t))
	}
	return views
}

func newTaskCmd(f *cmdutil.Factory) *cobra.Command {
	opts := &taskOptions{}
	cmd := &cobra.Command{
		Use:   "task",
		Short: "Manage pull request tasks (DC and Cloud)",
		Long: `List, create, complete, or reopen tasks on a pull request.

On Bitbucket Data Center, pull request tasks are implemented as blocker comments
(Data Center 7.2+). "bkt pr comments --details" surfaces them in review context,
while "bkt pr task" is the focused task workflow; the two overlap by design. On
Bitbucket Cloud, tasks are a separate first-class pull request resource.`,
		Example: `  # List tasks on a pull request
  bkt pr task list 42

  # Create a task
  bkt pr task create 42 --text "Update the changelog"

  # Complete / reopen a task
  bkt pr task complete 42 99
  bkt pr task reopen 42 99`,
	}

	cmd.AddCommand(newTaskListCmd(f, opts))
	cmd.AddCommand(newTaskCreateCmd(f, opts))
	cmd.AddCommand(newTaskCompleteCmd(f, opts))
	cmd.AddCommand(newTaskReopenCmd(f, opts))

	return cmd
}

func registerTaskTargetFlags(cmd *cobra.Command, opts *taskOptions) {
	cmd.Flags().StringVar(&opts.Project, "project", "", "Bitbucket project key override (DC)")
	cmd.Flags().StringVar(&opts.Repo, "repo", "", "Repository slug override")
	cmd.Flags().StringVar(&opts.Workspace, "workspace", "", "Bitbucket Cloud workspace override")
}

func newTaskListCmd(f *cmdutil.Factory, opts *taskOptions) *cobra.Command {
	cmd := &cobra.Command{
		Use:     "list <id>",
		Short:   "List tasks for a pull request",
		Example: "  bkt pr task list 42",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			id, err := parsePRID(args[0])
			if err != nil {
				return err
			}
			opts.ID = id
			return runTaskList(cmd, f, opts)
		},
	}
	registerTaskTargetFlags(cmd, opts)
	return cmd
}

func newTaskCreateCmd(f *cmdutil.Factory, opts *taskOptions) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "create <id>",
		Short: "Create a task on a pull request",
		Long: `Create a task on a pull request. To anchor it to a line in the diff, use
--file with exactly one of --from-line (source side) or --to-line (destination side).
Add --start-line to anchor it to a range of lines on the same side; the
line flag is then the last line of the range (Data Center 9.2 or later).

Data Center creates an anchored blocker comment in one request. Cloud creates
an inline comment with the task text, then attaches the task to it. If the
task request fails, bkt reports the inline comment ID so you can inspect it
on the pull request.

For anchored writes, bkt skips its automatic request retries. On Cloud, it
refreshes expiring saved OAuth credentials before the first write.`,
		Example: `  bkt pr task create 42 --text "Add unit tests"

  bkt pr task create 42 --text "Add a nil check here" --file src/main.go --to-line 55

  bkt pr task create 42 --text "Split this function" --file src/main.go --start-line 50 --to-line 55`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			id, err := parsePRID(args[0])
			if err != nil {
				return err
			}
			opts.ID = id
			if err := opts.validate(cmd); err != nil {
				return err
			}
			return runTaskCreate(cmd, f, opts)
		},
	}
	registerTaskTargetFlags(cmd, opts)
	cmd.Flags().StringVar(&opts.Text, "text", "", "Task text")
	opts.registerFlags(cmd)
	_ = cmd.MarkFlagRequired("text")
	return cmd
}

func newTaskCompleteCmd(f *cmdutil.Factory, opts *taskOptions) *cobra.Command {
	cmd := &cobra.Command{
		Use:     "complete <id> <task-id>",
		Short:   "Complete (resolve) a pull request task",
		Example: "  bkt pr task complete 42 99",
		Args:    cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runTaskToggle(cmd, f, opts, args, true)
		},
	}
	registerTaskTargetFlags(cmd, opts)
	return cmd
}

func newTaskReopenCmd(f *cmdutil.Factory, opts *taskOptions) *cobra.Command {
	cmd := &cobra.Command{
		Use:     "reopen <id> <task-id>",
		Short:   "Reopen a resolved pull request task",
		Example: "  bkt pr task reopen 42 99",
		Args:    cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runTaskToggle(cmd, f, opts, args, false)
		},
	}
	registerTaskTargetFlags(cmd, opts)
	return cmd
}

func parsePRID(arg string) (int, error) {
	id, err := strconv.Atoi(arg)
	if err != nil || id <= 0 {
		return 0, fmt.Errorf("invalid pull request id %q", arg)
	}
	return id, nil
}

func runTaskToggle(cmd *cobra.Command, f *cmdutil.Factory, opts *taskOptions, args []string, resolve bool) error {
	prID, err := parsePRID(args[0])
	if err != nil {
		return err
	}
	taskID, err := strconv.Atoi(args[1])
	if err != nil || taskID <= 0 {
		return fmt.Errorf("invalid task id %q", args[1])
	}
	opts.ID = prID
	opts.TaskID = taskID
	return runTaskSetState(cmd, f, opts, resolve)
}

// dcContext resolves the project/repo for a Data Center task command.
func dcContext(opts *taskOptions, ctxProject, ctxRepo string) (projectKey, repoSlug string, err error) {
	projectKey = cmdutil.FirstNonEmpty(opts.Project, ctxProject)
	repoSlug = cmdutil.FirstNonEmpty(opts.Repo, ctxRepo)
	if projectKey == "" || repoSlug == "" {
		return "", "", fmt.Errorf("context must supply project and repo; use --project/--repo if needed")
	}
	return projectKey, repoSlug, nil
}

// cloudContext resolves the workspace/repo for a Cloud task command.
func cloudContext(opts *taskOptions, ctxWorkspace, ctxRepo string) (workspace, repoSlug string, err error) {
	workspace = cmdutil.FirstNonEmpty(opts.Workspace, ctxWorkspace)
	repoSlug = cmdutil.FirstNonEmpty(opts.Repo, ctxRepo)
	if workspace == "" || repoSlug == "" {
		return "", "", fmt.Errorf("context must supply workspace and repo; use --workspace/--repo if needed")
	}
	return workspace, repoSlug, nil
}

func runTaskList(cmd *cobra.Command, f *cmdutil.Factory, opts *taskOptions) error {
	ios, err := f.Streams()
	if err != nil {
		return err
	}
	_, ctxCfg, host, err := cmdutil.ResolveContext(f, cmd, cmdutil.FlagValue(cmd, "context"))
	if err != nil {
		return err
	}

	ctx, cancel := context.WithTimeout(cmd.Context(), taskRequestTimeout)
	defer cancel()

	var tasks []taskView
	payload := map[string]any{}

	switch host.Kind {
	case "dc":
		projectKey, repoSlug, err := dcContext(opts, ctxCfg.ProjectKey, ctxCfg.DefaultRepo)
		if err != nil {
			return err
		}
		client, err := cmdutil.NewDCClient(host)
		if err != nil {
			return err
		}
		dcTasks, err := client.ListPullRequestTasks(ctx, projectKey, repoSlug, opts.ID)
		if err != nil {
			return err
		}
		tasks = dcTaskViews(dcTasks)
		payload["project"] = projectKey
		payload["repo"] = repoSlug
	case "cloud":
		workspace, repoSlug, err := cloudContext(opts, ctxCfg.Workspace, ctxCfg.DefaultRepo)
		if err != nil {
			return err
		}
		client, err := cmdutil.NewCloudClient(host)
		if err != nil {
			return err
		}
		cloudTasks, err := client.ListPullRequestTasks(ctx, workspace, repoSlug, opts.ID, 0)
		if err != nil {
			return err
		}
		tasks = cloudTaskViews(cloudTasks)
		payload["workspace"] = workspace
		payload["repo"] = repoSlug
	default:
		return fmt.Errorf("unsupported host kind %q", host.Kind)
	}

	payload["tasks"] = tasks

	return cmdutil.WriteOutput(cmd, ios.Out, payload, func() error {
		if len(tasks) == 0 {
			_, err := fmt.Fprintf(ios.Out, "No tasks on pull request #%d\n", opts.ID)
			return err
		}
		for _, task := range tasks {
			if _, err := fmt.Fprintf(ios.Out, "[%s] %d %s\n", strings.ToUpper(task.State), task.ID, task.Text); err != nil {
				return err
			}
		}
		return nil
	})
}

func runTaskCreate(cmd *cobra.Command, f *cmdutil.Factory, opts *taskOptions) error {
	ios, err := f.Streams()
	if err != nil {
		return err
	}
	if strings.TrimSpace(opts.Text) == "" {
		return fmt.Errorf("task text is required")
	}
	_, ctxCfg, host, err := cmdutil.ResolveContext(f, cmd, cmdutil.FlagValue(cmd, "context"))
	if err != nil {
		return err
	}

	ctx, cancel := context.WithTimeout(cmd.Context(), taskRequestTimeout)
	defer cancel()

	var (
		view    taskView
		payload = map[string]any{}
	)

	switch host.Kind {
	case "dc":
		projectKey, repoSlug, err := dcContext(opts, ctxCfg.ProjectKey, ctxCfg.DefaultRepo)
		if err != nil {
			return err
		}
		client, err := cmdutil.NewDCClient(host)
		if err != nil {
			return err
		}
		var task *bbdc.PullRequestTask
		if opts.File == "" {
			task, err = client.CreatePullRequestTask(ctx, projectKey, repoSlug, opts.ID, opts.Text)
		} else {
			task, err = client.CreateInlinePullRequestTask(ctx, projectKey, repoSlug, opts.ID, bbdc.CommentOptions{
				Text: opts.Text, File: opts.File, FromLine: opts.FromLine, ToLine: opts.ToLine, StartLine: opts.StartLine,
			})
		}
		if err != nil {
			return err
		}
		view = dcTaskView(*task)
		payload["project"] = projectKey
		payload["repo"] = repoSlug
	case "cloud":
		workspace, repoSlug, err := cloudContext(opts, ctxCfg.Workspace, ctxCfg.DefaultRepo)
		if err != nil {
			return err
		}
		if opts.File != "" {
			if err := cmdutil.RefreshExpiredCloudOAuth(ctx, host); err != nil {
				return fmt.Errorf("refresh OAuth token before creating inline task: %w", err)
			}
		}
		client, err := cmdutil.NewCloudClient(host)
		if err != nil {
			return err
		}
		var task *bbcloud.PullRequestTask
		var commentID int
		if opts.File == "" {
			task, err = client.CreatePullRequestTask(ctx, workspace, repoSlug, opts.ID, opts.Text)
		} else {
			task, commentID, err = client.CreateInlinePullRequestTask(ctx, workspace, repoSlug, opts.ID, bbcloud.CommentOptions{
				Text: opts.Text, File: opts.File, FromLine: opts.FromLine, ToLine: opts.ToLine, StartLine: opts.StartLine,
			})
		}
		if err != nil {
			if commentID > 0 {
				// Report the completed write even when CLI shutdown suppresses errors.
				if _, writeErr := fmt.Fprintf(ios.ErrOut, "Error: %v\n", err); writeErr == nil {
					return cmdutil.ErrSilent
				}
			}
			return err
		}
		view = cloudTaskView(*task)
		payload["workspace"] = workspace
		payload["repo"] = repoSlug
	default:
		return fmt.Errorf("unsupported host kind %q", host.Kind)
	}

	payload["task"] = view
	return cmdutil.WriteOutput(cmd, ios.Out, payload, func() error {
		_, err := fmt.Fprintf(ios.Out, "✓ Created task %d\n", view.ID)
		return err
	})
}

func runTaskSetState(cmd *cobra.Command, f *cmdutil.Factory, opts *taskOptions, resolve bool) error {
	ios, err := f.Streams()
	if err != nil {
		return err
	}
	_, ctxCfg, host, err := cmdutil.ResolveContext(f, cmd, cmdutil.FlagValue(cmd, "context"))
	if err != nil {
		return err
	}

	ctx, cancel := context.WithTimeout(cmd.Context(), taskRequestTimeout)
	defer cancel()

	var (
		view    taskView
		payload = map[string]any{}
	)

	switch host.Kind {
	case "dc":
		projectKey, repoSlug, err := dcContext(opts, ctxCfg.ProjectKey, ctxCfg.DefaultRepo)
		if err != nil {
			return err
		}
		client, err := cmdutil.NewDCClient(host)
		if err != nil {
			return err
		}
		task, err := client.SetPullRequestTaskState(ctx, projectKey, repoSlug, opts.ID, opts.TaskID, resolve)
		if err != nil {
			return err
		}
		view = dcTaskView(*task)
		payload["project"] = projectKey
		payload["repo"] = repoSlug
	case "cloud":
		workspace, repoSlug, err := cloudContext(opts, ctxCfg.Workspace, ctxCfg.DefaultRepo)
		if err != nil {
			return err
		}
		client, err := cmdutil.NewCloudClient(host)
		if err != nil {
			return err
		}
		task, err := client.SetPullRequestTaskState(ctx, workspace, repoSlug, opts.ID, opts.TaskID, resolve)
		if err != nil {
			return err
		}
		view = cloudTaskView(*task)
		payload["workspace"] = workspace
		payload["repo"] = repoSlug
	default:
		return fmt.Errorf("unsupported host kind %q", host.Kind)
	}

	verb := "Reopened"
	if resolve {
		verb = "Completed"
	}
	payload["task"] = view
	return cmdutil.WriteOutput(cmd, ios.Out, payload, func() error {
		_, err := fmt.Fprintf(ios.Out, "✓ %s task %d\n", verb, view.ID)
		return err
	})
}
