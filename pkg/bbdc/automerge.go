package bbdc

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"

	"github.com/avivsinai/bitbucket-cli/pkg/httpx"
)

// AutoMergeSettings controls automatic merge behaviour when all checks pass.
type AutoMergeSettings struct {
	Enabled       bool   `json:"enabled"`
	StrategyID    string `json:"strategyId,omitempty"`
	CommitMessage string `json:"commitMessage,omitempty"`
	// Deprecated: Data Center auto-merge has no close-source option; ignored.
	CloseSource bool `json:"-"`
}

// GetAutoMerge retrieves auto-merge settings for a pull request.
func (c *Client) GetAutoMerge(ctx context.Context, projectKey, repoSlug string, prID int) (*AutoMergeSettings, error) {
	if projectKey == "" || repoSlug == "" {
		return nil, fmt.Errorf("project key and repository slug are required")
	}

	req, err := c.http.NewRequest(ctx, "GET", fmt.Sprintf("/rest/api/1.0/projects/%s/repos/%s/pull-requests/%d/auto-merge",
		url.PathEscape(projectKey),
		url.PathEscape(repoSlug),
		prID,
	), nil)
	if err != nil {
		return nil, err
	}

	// DC answers 200 with the request when one exists, 404 otherwise.
	var body struct {
		StrategyID string `json:"strategyId"`
		Message    string `json:"message"`
	}
	err = c.http.Do(req, &body)
	var httpErr *httpx.HTTPError
	if errors.As(err, &httpErr) && httpErr.StatusCode == http.StatusNotFound {
		if _, prErr := c.GetPullRequest(ctx, projectKey, repoSlug, prID); prErr != nil {
			return nil, err
		}
		return &AutoMergeSettings{}, nil
	}
	if err != nil {
		return nil, err
	}

	return &AutoMergeSettings{Enabled: true, StrategyID: body.StrategyID, CommitMessage: body.Message}, nil
}

// EnableAutoMerge requests auto-merge for the pull request. See RequestAutoMerge.
func (c *Client) EnableAutoMerge(ctx context.Context, projectKey, repoSlug string, prID int, settings AutoMergeSettings) error {
	_, err := c.RequestAutoMerge(ctx, projectKey, repoSlug, prID, settings)
	return err
}

// RequestAutoMerge requests auto-merge and returns the pull request. DC merges
// at once when every check already passes, so the state may be MERGED.
func (c *Client) RequestAutoMerge(ctx context.Context, projectKey, repoSlug string, prID int, settings AutoMergeSettings) (*PullRequest, error) {
	if projectKey == "" || repoSlug == "" {
		return nil, fmt.Errorf("project key and repository slug are required")
	}

	pr, err := c.GetPullRequest(ctx, projectKey, repoSlug, prID)
	if err != nil {
		return nil, err
	}

	body := map[string]any{"autoMerge": true, "version": pr.Version}
	if settings.StrategyID != "" {
		body["strategyId"] = settings.StrategyID
	}
	if settings.CommitMessage != "" {
		body["message"] = settings.CommitMessage
	}

	req, err := c.http.NewRequest(ctx, "POST", fmt.Sprintf("/rest/api/1.0/projects/%s/repos/%s/pull-requests/%d/merge",
		url.PathEscape(projectKey),
		url.PathEscape(repoSlug),
		prID,
	), body)
	if err != nil {
		return nil, err
	}

	var result PullRequest
	if err := c.http.Do(req, &result); err != nil {
		return nil, err
	}
	return &result, nil
}

// DisableAutoMerge removes any automatic merge configuration for the pull request.
func (c *Client) DisableAutoMerge(ctx context.Context, projectKey, repoSlug string, prID int) error {
	if projectKey == "" || repoSlug == "" {
		return fmt.Errorf("project key and repository slug are required")
	}

	req, err := c.http.NewRequest(ctx, "DELETE", fmt.Sprintf("/rest/api/1.0/projects/%s/repos/%s/pull-requests/%d/auto-merge",
		url.PathEscape(projectKey),
		url.PathEscape(repoSlug),
		prID,
	), nil)
	if err != nil {
		return err
	}

	return c.http.Do(req, nil)
}
