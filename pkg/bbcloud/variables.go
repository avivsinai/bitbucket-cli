package bbcloud

import (
	"context"
	"fmt"
	"net/url"
)

// PipelineVariable represents a Bitbucket Cloud pipeline variable.
type PipelineVariable struct {
	UUID    string `json:"uuid"`
	Key     string `json:"key"`
	Value   string `json:"value,omitempty"`
	Secured bool   `json:"secured"`
}

// VariableListOptions configures variable list requests.
type VariableListOptions struct {
	Limit int
}

// VariableScope is the place that holds a set of pipeline variables: a
// repository, a workspace or a deployment environment. Build it with
// RepositoryVariables, WorkspaceVariables or DeploymentVariables.
type VariableScope struct {
	path string // collection path
}

// RepositoryVariables is the scope of all pipelines in a repository.
func RepositoryVariables(workspace, repoSlug string) (VariableScope, error) {
	if workspace == "" || repoSlug == "" {
		return VariableScope{}, fmt.Errorf("workspace and repository slug are required")
	}
	return VariableScope{path: fmt.Sprintf("/repositories/%s/%s/pipelines_config/variables",
		url.PathEscape(workspace),
		url.PathEscape(repoSlug),
	)}, nil
}

// WorkspaceVariables is the scope of all pipelines in a workspace.
func WorkspaceVariables(workspace string) (VariableScope, error) {
	if workspace == "" {
		return VariableScope{}, fmt.Errorf("workspace is required")
	}
	return VariableScope{path: fmt.Sprintf("/workspaces/%s/pipelines-config/variables",
		url.PathEscape(workspace),
	)}, nil
}

// DeploymentVariables is the scope of one deployment environment.
func DeploymentVariables(workspace, repoSlug, environmentUUID string) (VariableScope, error) {
	if workspace == "" || repoSlug == "" {
		return VariableScope{}, fmt.Errorf("workspace and repository slug are required")
	}
	if environmentUUID == "" {
		return VariableScope{}, fmt.Errorf("environment UUID is required")
	}
	normalizedEnvironmentUUID, err := normalizeUUIDArg("environment UUID", environmentUUID)
	if err != nil {
		return VariableScope{}, err
	}
	return VariableScope{path: fmt.Sprintf("/repositories/%s/%s/deployments_config/environments/%s/variables",
		url.PathEscape(workspace),
		url.PathEscape(repoSlug),
		url.PathEscape(normalizedEnvironmentUUID),
	)}, nil
}

func (s VariableScope) variablePath(variableUUID string) (string, error) {
	if variableUUID == "" {
		return "", fmt.Errorf("variable UUID is required")
	}
	normalizedVariableUUID, err := normalizeUUIDArg("variable UUID", variableUUID)
	if err != nil {
		return "", err
	}
	return s.path + "/" + url.PathEscape(normalizedVariableUUID), nil
}

// ListVariables lists the pipeline variables in a scope.
func (c *Client) ListVariables(ctx context.Context, scope VariableScope, opts VariableListOptions) ([]PipelineVariable, error) {
	path := fmt.Sprintf("%s?pagelen=%d", scope.path, pageLenFor(opts.Limit, maxPageLen))
	return collect[PipelineVariable](ctx, c, path, opts.Limit)
}

// VariableInput holds the values of a variable to create or update.
type VariableInput struct {
	Key     string
	Value   string
	Secured bool
}

// CreateVariable creates a pipeline variable in a scope.
func (c *Client) CreateVariable(ctx context.Context, scope VariableScope, input VariableInput) (*PipelineVariable, error) {
	if input.Key == "" {
		return nil, fmt.Errorf("variable key is required")
	}
	return c.writeVariable(ctx, "POST", scope.path, input)
}

// UpdateVariable replaces the pipeline variable that variableUUID identifies.
func (c *Client) UpdateVariable(ctx context.Context, scope VariableScope, variableUUID string, input VariableInput) (*PipelineVariable, error) {
	if input.Key == "" {
		return nil, fmt.Errorf("variable key is required")
	}
	path, err := scope.variablePath(variableUUID)
	if err != nil {
		return nil, err
	}
	return c.writeVariable(ctx, "PUT", path, input)
}

func (c *Client) writeVariable(ctx context.Context, method, path string, input VariableInput) (*PipelineVariable, error) {
	req, err := c.http.NewRequest(ctx, method, path, map[string]any{
		"key":     input.Key,
		"value":   input.Value,
		"secured": input.Secured,
	})
	if err != nil {
		return nil, err
	}

	var variable PipelineVariable
	if err := c.http.Do(req, &variable); err != nil {
		return nil, err
	}
	return &variable, nil
}

// DeleteVariable deletes a pipeline variable from a scope.
func (c *Client) DeleteVariable(ctx context.Context, scope VariableScope, variableUUID string) error {
	path, err := scope.variablePath(variableUUID)
	if err != nil {
		return err
	}
	req, err := c.http.NewRequest(ctx, "DELETE", path, nil)
	if err != nil {
		return err
	}
	return c.http.Do(req, nil)
}

// DeploymentEnvironment represents a deployment environment in Bitbucket Cloud.
type DeploymentEnvironment struct {
	UUID            string `json:"uuid"`
	Name            string `json:"name"`
	Slug            string `json:"slug"`
	EnvironmentType struct {
		Name string `json:"name"`
	} `json:"environment_type"`
}

// ListDeploymentEnvironments lists deployment environments for a repository.
func (c *Client) ListDeploymentEnvironments(ctx context.Context, workspace, repoSlug string) ([]DeploymentEnvironment, error) {
	if workspace == "" || repoSlug == "" {
		return nil, fmt.Errorf("workspace and repository slug are required")
	}

	path := fmt.Sprintf("/repositories/%s/%s/environments?pagelen=100",
		url.PathEscape(workspace),
		url.PathEscape(repoSlug),
	)

	return collect[DeploymentEnvironment](ctx, c, path, 0)
}
