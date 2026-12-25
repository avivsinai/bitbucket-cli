package variable

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/avivsinai/bitbucket-cli/internal/config"
	"github.com/avivsinai/bitbucket-cli/pkg/bbcloud"
	"github.com/avivsinai/bitbucket-cli/pkg/cmdutil"
)

// NewCommand creates the variable command.
func NewCommand(f *cmdutil.Factory) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "variable",
		Short: "Manage pipeline variables (Cloud only)",
		Long: `Create and manage pipeline variables in Bitbucket Cloud repositories.

Pipeline variables are available during pipeline execution. Variables can be
defined at three scopes:
  - Repository: Available to all pipelines in the repository
  - Workspace: Available to all pipelines in the workspace
  - Deployment: Available only during deployment to a specific environment

Note: Pipeline variables are only available for Bitbucket Cloud.`,
	}

	cmd.AddCommand(newListCmd(f))
	cmd.AddCommand(newGetCmd(f))
	cmd.AddCommand(newDeleteCmd(f))
	cmd.AddCommand(newSetCmd(f))

	return cmd
}

// Valid scope values
const (
	scopeRepository = "repository"
	scopeWorkspace  = "workspace"
	scopeDeployment = "deployment"
)

// scopeOptions holds the flags that say where variables live.
type scopeOptions struct {
	Workspace  string
	Repo       string
	Scope      string
	Deployment string
}

func (o *scopeOptions) addFlags(cmd *cobra.Command) {
	cmd.Flags().StringVar(&o.Workspace, "workspace", "", "Bitbucket workspace")
	cmd.Flags().StringVarP(&o.Repo, "repo", "R", "", "Repository slug")
	cmd.Flags().StringVar(&o.Scope, "scope", scopeRepository, "Variable scope: repository, workspace, or deployment")
	cmd.Flags().StringVarP(&o.Deployment, "deployment", "e", "", "Deployment environment name (implies --scope deployment)")
}

// variableScope is the place that the scope flags and the context select.
type variableScope struct {
	host       *config.Host
	name       string
	workspace  string
	repo       string // empty for the workspace scope
	deployment string
	location   string // for messages
}

func (o *scopeOptions) resolve(cmd *cobra.Command, f *cmdutil.Factory) (*variableScope, error) {
	override := cmdutil.FlagValue(cmd, "context")
	_, ctxCfg, host, err := cmdutil.ResolveContext(f, cmd, override)
	if err != nil {
		return nil, err
	}

	if host.Kind != "cloud" {
		return nil, fmt.Errorf("pipeline variables are only available for Bitbucket Cloud; current context uses %s", host.Kind)
	}

	scope := &variableScope{
		host:       host,
		name:       strings.ToLower(strings.TrimSpace(o.Scope)),
		workspace:  strings.TrimSpace(o.Workspace),
		deployment: o.Deployment,
	}
	if o.Deployment != "" {
		scope.name = scopeDeployment
	}
	if scope.name != scopeRepository && scope.name != scopeWorkspace && scope.name != scopeDeployment {
		return nil, fmt.Errorf("invalid scope %q; must be 'repository', 'workspace', or 'deployment'", o.Scope)
	}

	if scope.workspace == "" {
		scope.workspace = ctxCfg.Workspace
	}
	if scope.workspace == "" {
		return nil, fmt.Errorf("workspace required; set with --workspace or configure the context default")
	}
	scope.location = scope.workspace
	if scope.name == scopeWorkspace {
		return scope, nil
	}

	scope.repo = strings.TrimSpace(o.Repo)
	if scope.repo == "" {
		scope.repo = ctxCfg.DefaultRepo
	}
	if scope.repo == "" {
		return nil, fmt.Errorf("repository slug required; set with --repo or configure the context default")
	}
	scope.location += "/" + scope.repo
	if scope.name == scopeDeployment {
		scope.location += " (deployment: " + o.Deployment + ")"
	}
	return scope, nil
}

// findVariable returns the variable with exactly this key, or nil.
func findVariable(ctx context.Context, client *bbcloud.Client, scope bbcloud.VariableScope, key string) (*bbcloud.PipelineVariable, error) {
	variables, err := client.ListVariables(ctx, scope, bbcloud.VariableListOptions{})
	if err != nil {
		return nil, err
	}
	for i := range variables {
		if variables[i].Key == key {
			return &variables[i], nil
		}
	}
	return nil, nil
}

// connect returns a client and the API scope. The deployment scope needs a
// request to find the environment.
func (s *variableScope) connect(ctx context.Context) (*bbcloud.Client, bbcloud.VariableScope, error) {
	var scope bbcloud.VariableScope
	client, err := cmdutil.NewCloudClient(s.host)
	if err != nil {
		return nil, scope, err
	}

	switch s.name {
	case scopeWorkspace:
		scope, err = bbcloud.WorkspaceVariables(s.workspace)
	case scopeDeployment:
		if s.deployment == "" {
			return nil, scope, fmt.Errorf("deployment environment name is required; use --deployment")
		}
		var envUUID string
		envUUID, err = resolveDeploymentEnvironment(ctx, client, s.workspace, s.repo, s.deployment)
		if err != nil {
			return nil, scope, err
		}
		scope, err = bbcloud.DeploymentVariables(s.workspace, s.repo, envUUID)
	default:
		scope, err = bbcloud.RepositoryVariables(s.workspace, s.repo)
	}
	return client, scope, err
}

// resolveDeploymentEnvironment finds a deployment environment by name and returns its UUID.
func resolveDeploymentEnvironment(ctx context.Context, client *bbcloud.Client, workspace, repoSlug, envName string) (string, error) {
	environments, err := client.ListDeploymentEnvironments(ctx, workspace, repoSlug)
	if err != nil {
		return "", fmt.Errorf("failed to list deployment environments: %w", err)
	}

	for _, env := range environments {
		if strings.EqualFold(env.Name, envName) || strings.EqualFold(env.Slug, envName) {
			return env.UUID, nil
		}
	}

	var names []string
	for _, env := range environments {
		names = append(names, env.Name)
	}
	if len(names) == 0 {
		return "", fmt.Errorf("deployment environment %q not found; no environments configured", envName)
	}
	return "", fmt.Errorf("deployment environment %q not found; available: %s", envName, strings.Join(names, ", "))
}

// --- List Command ---

type listOptions struct {
	scopeOptions
	Limit int
}

func newListCmd(f *cmdutil.Factory) *cobra.Command {
	opts := &listOptions{Limit: 30}
	cmd := &cobra.Command{
		Use:     "list",
		Aliases: []string{"ls"},
		Short:   "List pipeline variables (Cloud only)",
		Long: `List pipeline variables for a Bitbucket Cloud repository, workspace, or
deployment environment. By default, repository-scoped variables are shown.
Use --scope to switch to workspace variables, or --deployment to list
variables tied to a specific deployment environment.

Secured variable values are masked in the output. This command is only
available for Bitbucket Cloud contexts.`,
		Example: `  # List repository variables (default)
  bkt variable list

  # List workspace variables
  bkt variable list --scope workspace

  # List deployment environment variables
  bkt variable list --deployment production

  # List variables in JSON format
  bkt variable list --json

  # List variables for a specific repository
  bkt variable list --repo my-repo`,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runList(cmd, f, opts)
		},
	}

	opts.addFlags(cmd)
	cmd.Flags().IntVarP(&opts.Limit, "limit", "L", opts.Limit, "Maximum variables to display")

	return cmd
}

func runList(cmd *cobra.Command, f *cmdutil.Factory, opts *listOptions) error {
	ios, err := f.Streams()
	if err != nil {
		return err
	}

	scope, err := opts.resolve(cmd, f)
	if err != nil {
		return err
	}

	ctx, cancel := context.WithTimeout(cmd.Context(), 30*time.Second)
	defer cancel()

	client, apiScope, err := scope.connect(ctx)
	if err != nil {
		return err
	}

	variables, err := client.ListVariables(ctx, apiScope, bbcloud.VariableListOptions{Limit: opts.Limit})
	if err != nil {
		return err
	}

	type variableSummary struct {
		UUID    string `json:"uuid"`
		Key     string `json:"key"`
		Value   string `json:"value,omitempty"`
		Secured bool   `json:"secured"`
	}

	summaries := []variableSummary{}
	for _, v := range variables {
		if v.Secured {
			v.Value = "********"
		}
		summaries = append(summaries, variableSummary{
			UUID:    v.UUID,
			Key:     v.Key,
			Value:   v.Value,
			Secured: v.Secured,
		})
	}

	payload := struct {
		Workspace  string            `json:"workspace"`
		Repository string            `json:"repository,omitempty"`
		Deployment string            `json:"deployment,omitempty"`
		Scope      string            `json:"scope"`
		Variables  []variableSummary `json:"variables"`
	}{
		Workspace:  scope.workspace,
		Repository: scope.repo,
		Deployment: scope.deployment,
		Scope:      scope.name,
		Variables:  summaries,
	}

	return cmdutil.WriteOutput(cmd, ios.Out, payload, func() error {
		if len(summaries) == 0 {
			_, err := fmt.Fprintf(ios.Out, "No %s variables found in %s.\n", scope.name, scope.location)
			return err
		}

		for _, v := range summaries {
			if _, err := fmt.Fprintf(ios.Out, "%s\t%s\t(secured=%v)\n", v.Key, v.Value, v.Secured); err != nil {
				return err
			}
		}
		return nil
	})
}

// --- Get Command ---

func newGetCmd(f *cmdutil.Factory) *cobra.Command {
	opts := &scopeOptions{}
	cmd := &cobra.Command{
		Use:   "get <variable-name>",
		Short: "Get a pipeline variable (Cloud only)",
		Long: `Retrieve a single pipeline variable by name from a Bitbucket Cloud repository,
workspace, or deployment environment. The variable key is matched exactly
(case-sensitive). Secured variables are flagged in the output and their values
cannot be retrieved from the API.

This command is only available for Bitbucket Cloud contexts.`,
		Example: `  # Get a repository variable by name
  bkt variable get MY_VAR

  # Get a workspace variable
  bkt variable get MY_VAR --scope workspace

  # Get a deployment environment variable
  bkt variable get MY_VAR --deployment production

  # Get a variable in JSON format
  bkt variable get MY_VAR --json`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runGet(cmd, f, opts, args[0])
		},
	}

	opts.addFlags(cmd)

	return cmd
}

func runGet(cmd *cobra.Command, f *cmdutil.Factory, opts *scopeOptions, variableName string) error {
	ios, err := f.Streams()
	if err != nil {
		return err
	}

	scope, err := opts.resolve(cmd, f)
	if err != nil {
		return err
	}

	ctx, cancel := context.WithTimeout(cmd.Context(), 30*time.Second)
	defer cancel()

	client, apiScope, err := scope.connect(ctx)
	if err != nil {
		return err
	}

	found, err := findVariable(ctx, client, apiScope, variableName)
	if err != nil {
		return err
	}
	if found == nil {
		return fmt.Errorf("variable %q not found in %s", variableName, scope.location)
	}

	value := found.Value
	if found.Secured {
		value = "********"
	}

	payload := struct {
		UUID       string `json:"uuid"`
		Key        string `json:"key"`
		Value      string `json:"value,omitempty"`
		Secured    bool   `json:"secured"`
		Workspace  string `json:"workspace"`
		Repo       string `json:"repository,omitempty"`
		Deployment string `json:"deployment,omitempty"`
		Scope      string `json:"scope"`
	}{
		UUID:       found.UUID,
		Key:        found.Key,
		Value:      value,
		Secured:    found.Secured,
		Workspace:  scope.workspace,
		Repo:       scope.repo,
		Deployment: scope.deployment,
		Scope:      scope.name,
	}

	return cmdutil.WriteOutput(cmd, ios.Out, payload, func() error {
		if found.Secured {
			_, _ = fmt.Fprintf(ios.ErrOut, "Note: Variable %q is secured; value is not retrievable.\n", found.Key)
		}
		_, err := fmt.Fprintf(ios.Out, "%s=%s\n", found.Key, payload.Value)
		return err
	})
}

// --- Delete Command ---

type deleteOptions struct {
	scopeOptions
	Yes bool
}

func newDeleteCmd(f *cmdutil.Factory) *cobra.Command {
	opts := &deleteOptions{}
	cmd := &cobra.Command{
		Use:     "delete <variable-name>",
		Aliases: []string{"rm"},
		Short:   "Delete a pipeline variable (Cloud only)",
		Long: `Delete a pipeline variable by name from a Bitbucket Cloud repository,
workspace, or deployment environment. By default, the command prompts for
confirmation before deleting. Use --yes to skip the prompt in scripts or
CI pipelines.

This command is only available for Bitbucket Cloud contexts.`,
		Example: `  # Delete a repository variable (will prompt for confirmation)
  bkt variable delete MY_VAR

  # Delete a workspace variable
  bkt variable delete MY_VAR --scope workspace

  # Delete a deployment environment variable
  bkt variable delete MY_VAR --deployment production

  # Delete without confirmation
  bkt variable delete MY_VAR --yes`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runDelete(cmd, f, opts, args[0])
		},
	}

	opts.addFlags(cmd)
	cmd.Flags().BoolVarP(&opts.Yes, "yes", "y", false, "Skip confirmation prompt")

	return cmd
}

func runDelete(cmd *cobra.Command, f *cmdutil.Factory, opts *deleteOptions, variableName string) error {
	ios, err := f.Streams()
	if err != nil {
		return err
	}

	scope, err := opts.resolve(cmd, f)
	if err != nil {
		return err
	}

	ctx, cancel := context.WithTimeout(cmd.Context(), 30*time.Second)
	defer cancel()

	client, apiScope, err := scope.connect(ctx)
	if err != nil {
		return err
	}

	found, err := findVariable(ctx, client, apiScope, variableName)
	if err != nil {
		return err
	}
	if found == nil {
		return fmt.Errorf("variable %q not found in %s", variableName, scope.location)
	}

	if !opts.Yes {
		prompter := f.Prompt()
		confirmed, err := prompter.Confirm(fmt.Sprintf("Delete variable %q from %s?", found.Key, scope.location), false)
		if err != nil {
			return err
		}
		if !confirmed {
			_, _ = fmt.Fprintln(ios.Out, "Aborted.")
			return nil
		}
	}

	if err := client.DeleteVariable(ctx, apiScope, found.UUID); err != nil {
		return err
	}

	payload := struct {
		Key        string `json:"key"`
		Deleted    bool   `json:"deleted"`
		Workspace  string `json:"workspace"`
		Repo       string `json:"repository,omitempty"`
		Deployment string `json:"deployment,omitempty"`
		Scope      string `json:"scope"`
	}{
		Key:        found.Key,
		Deleted:    true,
		Workspace:  scope.workspace,
		Repo:       scope.repo,
		Deployment: scope.deployment,
		Scope:      scope.name,
	}

	return cmdutil.WriteOutput(cmd, ios.Out, payload, func() error {
		_, err := fmt.Fprintf(ios.Out, "Deleted variable %q from %s.\n", found.Key, scope.location)
		return err
	})
}

// --- Set Command ---

type setOptions struct {
	scopeOptions
	Body    string
	Secured bool
	EnvFile string
}

func newSetCmd(f *cmdutil.Factory) *cobra.Command {
	opts := &setOptions{}
	cmd := &cobra.Command{
		Use:   "set [<variable-name>]",
		Short: "Create or update a pipeline variable (Cloud only)",
		Long: `Create or update a pipeline variable.

If the variable already exists, it will be updated. Otherwise, a new variable
will be created.

The value can be provided via:
  - The --body flag
  - Standard input (if --body is not specified)
  - Interactive prompt (if running in a TTY)

You can also import multiple variables at once from an env file using the
--env-file flag. The file should contain KEY=VALUE pairs, one per line.
Lines starting with # are treated as comments.`,
		Example: `  # Set a repository variable with a value
  bkt variable set MY_VAR --body "my-value"

  # Set a workspace variable
  bkt variable set MY_VAR --body "my-value" --scope workspace

  # Set a deployment environment variable
  bkt variable set MY_VAR --body "my-value" --deployment production

  # Set a secured/secret variable
  bkt variable set MY_SECRET --body "secret-value" --secured

  # Set a variable from stdin
  echo "my-value" | bkt variable set MY_VAR

  # Import variables from an env file
  bkt variable set --env-file .env`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if opts.Body != "" && opts.EnvFile != "" {
				return fmt.Errorf("cannot specify both --body and --env-file")
			}
			if opts.EnvFile != "" {
				if len(args) > 0 {
					return fmt.Errorf("cannot specify both variable name and --env-file")
				}
				return runSetFromEnvFile(cmd, f, opts)
			}
			if len(args) == 0 {
				return fmt.Errorf("variable name is required; use --env-file to import from a file")
			}
			return runSet(cmd, f, opts, args[0])
		},
	}

	opts.addFlags(cmd)
	cmd.Flags().StringVarP(&opts.Body, "body", "b", "", "Variable value")
	cmd.Flags().BoolVarP(&opts.Secured, "secured", "s", false, "Mark variable as secured (secret)")
	cmd.Flags().StringVarP(&opts.EnvFile, "env-file", "f", "", "Path to env file containing KEY=VALUE pairs")

	return cmd
}

// stdinValue drops the one line ending that echo or a shell pipe appends,
// LF or CRLF, and keeps the rest of the value as given.
func stdinValue(data []byte) string {
	value := string(data)
	if line, ok := strings.CutSuffix(value, "\n"); ok {
		return strings.TrimSuffix(line, "\r")
	}
	return value
}

func runSet(cmd *cobra.Command, f *cmdutil.Factory, opts *setOptions, variableName string) error {
	ios, err := f.Streams()
	if err != nil {
		return err
	}

	scope, err := opts.resolve(cmd, f)
	if err != nil {
		return err
	}

	// Validate variable name
	if err := validateVariableKey(variableName); err != nil {
		return err
	}

	// Get value from --body flag, stdin, or interactive prompt
	value := opts.Body
	if value == "" {
		// Try to read from stdin if not a TTY
		if !ios.CanPrompt() {
			data, err := io.ReadAll(ios.In)
			if err != nil {
				return fmt.Errorf("failed to read from stdin: %w", err)
			}
			value = stdinValue(data)
		} else {
			// Interactive prompt
			prompter := f.Prompt()
			promptStr := fmt.Sprintf("Value for %s", variableName)
			var err error
			if opts.Secured {
				// Use password prompt to avoid exposing secret in terminal
				value, err = prompter.Password(promptStr)
			} else {
				value, err = prompter.Input(promptStr, "")
			}
			if err != nil {
				return err
			}
		}
	}

	if value == "" {
		return fmt.Errorf("variable value is required; use --body to specify the value")
	}

	ctx, cancel := context.WithTimeout(cmd.Context(), 30*time.Second)
	defer cancel()

	client, apiScope, err := scope.connect(ctx)
	if err != nil {
		return err
	}

	existing, err := findVariable(ctx, client, apiScope, variableName)
	if err != nil {
		return err
	}

	var result *bbcloud.PipelineVariable
	var action string

	if existing != nil {
		// Update existing variable
		// Preserve existing secured state unless --secured was explicitly set
		secured := existing.Secured
		if cmd.Flags().Changed("secured") {
			secured = opts.Secured
		}
		result, err = client.UpdateVariable(ctx, apiScope, existing.UUID, bbcloud.VariableInput{
			Key:     variableName,
			Value:   value,
			Secured: secured,
		})
		if err != nil {
			return err
		}
		action = "Updated"
	} else {
		// Create new variable
		result, err = client.CreateVariable(ctx, apiScope, bbcloud.VariableInput{
			Key:     variableName,
			Value:   value,
			Secured: opts.Secured,
		})
		if err != nil {
			return err
		}
		action = "Created"
	}

	payload := struct {
		UUID       string `json:"uuid"`
		Key        string `json:"key"`
		Secured    bool   `json:"secured"`
		Action     string `json:"action"`
		Workspace  string `json:"workspace"`
		Repo       string `json:"repository,omitempty"`
		Deployment string `json:"deployment,omitempty"`
		Scope      string `json:"scope"`
	}{
		UUID:       result.UUID,
		Key:        result.Key,
		Secured:    result.Secured,
		Action:     strings.ToLower(action),
		Workspace:  scope.workspace,
		Repo:       scope.repo,
		Deployment: scope.deployment,
		Scope:      scope.name,
	}

	return cmdutil.WriteOutput(cmd, ios.Out, payload, func() error {
		_, err := fmt.Fprintf(ios.Out, "%s variable %q in %s.\n", action, result.Key, scope.location)
		return err
	})
}

// validateVariableKey checks if a variable key is valid.
// Variable keys must start with a letter and contain only letters, numbers, and underscores.
func validateVariableKey(key string) error {
	if key == "" {
		return fmt.Errorf("variable key cannot be empty")
	}

	// Must start with a letter
	if (key[0] < 'a' || key[0] > 'z') && (key[0] < 'A' || key[0] > 'Z') {
		return fmt.Errorf("variable key must start with a letter: %q", key)
	}

	// Must contain only letters, numbers, and underscores
	for i, c := range key {
		isLetter := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
		isDigit := c >= '0' && c <= '9'
		if !isLetter && !isDigit && c != '_' {
			return fmt.Errorf("variable key contains invalid character at position %d: %q", i, key)
		}
	}

	return nil
}

// runSetFromEnvFile imports variables from an env file.
func runSetFromEnvFile(cmd *cobra.Command, f *cmdutil.Factory, opts *setOptions) error {
	ios, err := f.Streams()
	if err != nil {
		return err
	}

	scope, err := opts.resolve(cmd, f)
	if err != nil {
		return err
	}

	// Parse env file
	envVars, err := parseEnvFile(opts.EnvFile)
	if err != nil {
		return err
	}

	if len(envVars) == 0 {
		return fmt.Errorf("no variables found in %s", opts.EnvFile)
	}

	// Validate all keys first
	for _, e := range envVars {
		if err := validateVariableKey(e.Key); err != nil {
			return fmt.Errorf("invalid variable in env file: %w", err)
		}
	}

	ctx, cancel := context.WithTimeout(cmd.Context(), 60*time.Second)
	defer cancel()

	client, apiScope, err := scope.connect(ctx)
	if err != nil {
		return err
	}

	// Get existing variables
	existingVars, err := client.ListVariables(ctx, apiScope, bbcloud.VariableListOptions{})
	if err != nil {
		return err
	}

	existingByKey := make(map[string]*bbcloud.PipelineVariable)
	for i := range existingVars {
		existingByKey[existingVars[i].Key] = &existingVars[i]
	}

	// Process each variable
	type varResult struct {
		Key     string `json:"key"`
		Action  string `json:"action"`
		Secured bool   `json:"secured"`
	}

	// Determine if --secured was explicitly set
	securedFlagChanged := cmd.Flags().Changed("secured")

	var results []varResult
	// wrapFailure names the variables already written, so a failure says what
	// state the scope was left in.
	wrapFailure := func(err error) error {
		if len(results) == 0 {
			return err
		}
		names := make([]string, len(results))
		for i, res := range results {
			names[i] = res.Key
		}
		return fmt.Errorf("%w (already applied: %s)", err, strings.Join(names, ", "))
	}
	for _, entry := range envVars {
		key, value := entry.Key, entry.Value
		existing := existingByKey[key]
		var action string
		var secured bool

		if existing != nil {
			// Update existing variable
			// Preserve existing secured state unless --secured was explicitly set
			secured = existing.Secured
			if securedFlagChanged {
				secured = opts.Secured
			}
			_, err = client.UpdateVariable(ctx, apiScope, existing.UUID, bbcloud.VariableInput{
				Key:     key,
				Value:   value,
				Secured: secured,
			})
			if err != nil {
				return wrapFailure(fmt.Errorf("failed to update variable %q: %w", key, err))
			}
			action = "updated"
		} else {
			// Create new variable - use opts.Secured for new variables
			secured = opts.Secured
			_, err = client.CreateVariable(ctx, apiScope, bbcloud.VariableInput{
				Key:     key,
				Value:   value,
				Secured: secured,
			})
			if err != nil {
				return wrapFailure(fmt.Errorf("failed to create variable %q: %w", key, err))
			}
			action = "created"
		}

		results = append(results, varResult{
			Key:     key,
			Action:  action,
			Secured: secured,
		})
	}

	payload := struct {
		Workspace  string      `json:"workspace"`
		Repository string      `json:"repository,omitempty"`
		Deployment string      `json:"deployment,omitempty"`
		Scope      string      `json:"scope"`
		Variables  []varResult `json:"variables"`
	}{
		Workspace:  scope.workspace,
		Repository: scope.repo,
		Deployment: scope.deployment,
		Scope:      scope.name,
		Variables:  results,
	}

	return cmdutil.WriteOutput(cmd, ios.Out, payload, func() error {
		created := 0
		updated := 0
		for _, r := range results {
			if r.Action == "created" {
				created++
			} else {
				updated++
			}
		}

		switch {
		case created > 0 && updated > 0:
			_, err := fmt.Fprintf(ios.Out, "Created %d and updated %d variables in %s.\n", created, updated, scope.location)
			return err
		case created > 0:
			_, err := fmt.Fprintf(ios.Out, "Created %d variable(s) in %s.\n", created, scope.location)
			return err
		default:
			_, err := fmt.Fprintf(ios.Out, "Updated %d variable(s) in %s.\n", updated, scope.location)
			return err
		}
	})
}

// envEntry is one KEY=VALUE pair from an env file.
type envEntry struct {
	Key   string
	Value string
}

// parseEnvFile reads a file and extracts KEY=VALUE pairs in file order.
// Lines starting with # are treated as comments.
// Empty lines are skipped. A repeated key keeps its first position and its last value.
func parseEnvFile(path string) ([]envEntry, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("failed to open env file: %w", err)
	}
	defer func() { _ = file.Close() }()

	var result []envEntry
	index := make(map[string]int)
	scanner := bufio.NewScanner(file)
	lineNum := 0

	for scanner.Scan() {
		lineNum++
		line := strings.TrimSpace(scanner.Text())

		// Skip empty lines and comments
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}

		// Parse KEY=VALUE
		idx := strings.Index(line, "=")
		if idx == -1 {
			return nil, fmt.Errorf("line %d: invalid format, expected KEY=VALUE", lineNum)
		}

		key := strings.TrimSpace(line[:idx])
		value := line[idx+1:]

		// Remove surrounding quotes if present
		if len(value) >= 2 {
			if (value[0] == '"' && value[len(value)-1] == '"') ||
				(value[0] == '\'' && value[len(value)-1] == '\'') {
				value = value[1 : len(value)-1]
			}
		}

		if key == "" {
			return nil, fmt.Errorf("line %d: empty key", lineNum)
		}

		if i, ok := index[key]; ok {
			result[i].Value = value
		} else {
			index[key] = len(result)
			result = append(result, envEntry{Key: key, Value: value})
		}
	}

	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("failed to read env file: %w", err)
	}

	return result, nil
}
