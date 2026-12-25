package bbdc

import (
	"context"
	"fmt"
)

// ListProjects enumerates projects visible to the authenticated user.
func (c *Client) ListProjects(ctx context.Context, limit int) ([]Project, error) {
	return collect(limit, 0, func(size, start int) (*paged[Project], error) {
		return getPage[Project](ctx, c, fmt.Sprintf("/rest/api/1.0/projects?limit=%d&start=%d", size, start))
	})
}
