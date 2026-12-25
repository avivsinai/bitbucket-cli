package bbcloud

import (
	"context"
	"fmt"
	"net/url"
	"strings"
)

// Branch represents a Bitbucket Cloud branch.
type Branch struct {
	Name   string `json:"name"`
	Target struct {
		Hash string `json:"hash"`
		Type string `json:"type"`
	} `json:"target"`
	IsDefault bool `json:"default"`
	Links     struct {
		HTML struct {
			Href string `json:"href"`
		} `json:"html"`
	} `json:"links"`
}

// BranchListOptions configure branch listings.
type BranchListOptions struct {
	Filter string
	Limit  int
}

// ListBranches lists repository branches.
func (c *Client) ListBranches(ctx context.Context, workspace, repoSlug string, opts BranchListOptions) ([]Branch, error) {
	if workspace == "" || repoSlug == "" {
		return nil, fmt.Errorf("workspace and repository slug are required")
	}

	pageLen := pageLenFor(opts.Limit, maxPageLen)

	var params []string
	params = append(params, fmt.Sprintf("pagelen=%d", pageLen))
	if filter := strings.TrimSpace(opts.Filter); filter != "" {
		params = append(params, "q="+url.QueryEscape(bbqlContains("name", filter)))
	}

	path := fmt.Sprintf("/repositories/%s/%s/refs/branches?%s",
		url.PathEscape(workspace),
		url.PathEscape(repoSlug),
		strings.Join(params, "&"),
	)

	return collect[Branch](ctx, c, path, opts.Limit)
}
