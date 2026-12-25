package bbdc

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/avivsinai/bitbucket-cli/pkg/httpx"
	"github.com/avivsinai/bitbucket-cli/pkg/types"
)

// Options configure the Bitbucket Data Center client.
type Options struct {
	BaseURL      string
	Username     string
	Token        string
	AuthMethod   string // "basic" (default) or "bearer"
	EnableCache  bool
	Retry        httpx.RetryPolicy
	ExtraHeaders http.Header
}

// Client wraps Bitbucket Data Center REST endpoints.
type Client struct {
	http *httpx.Client
}

const atlassianTokenNoCheck = "no-check"

// HTTP exposes the underlying HTTP client for advanced scenarios.
func (c *Client) HTTP() *httpx.Client {
	return c.http
}

// New constructs a Bitbucket Data Center client.
func New(opts Options) (*Client, error) {
	if opts.BaseURL == "" {
		return nil, fmt.Errorf("base URL is required")
	}

	httpClient, err := httpx.New(httpx.Options{
		BaseURL:      opts.BaseURL,
		Username:     opts.Username,
		Password:     opts.Token,
		AuthMethod:   opts.AuthMethod,
		UserAgent:    "bkt-cli",
		EnableCache:  opts.EnableCache,
		Retry:        opts.Retry,
		RequestHook:  addNoCheckHeader,
		ExtraHeaders: opts.ExtraHeaders,
	})
	if err != nil {
		return nil, err
	}

	return &Client{http: httpClient}, nil
}

func addNoCheckHeader(req *http.Request) {
	if req == nil || !requiresNoCheck(req.Method) {
		return
	}
	req.Header.Set("X-Atlassian-Token", atlassianTokenNoCheck)
}

func requiresNoCheck(method string) bool {
	switch strings.ToUpper(method) {
	case http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
		return true
	default:
		return false
	}
}

// User represents a Bitbucket user.
type User struct {
	Name     string `json:"name"`
	Slug     string `json:"slug"`
	ID       int    `json:"id"`
	Email    string `json:"emailAddress"`
	Active   bool   `json:"active"`
	FullName string `json:"displayName"`
	Type     string `json:"type"`
}

// Repository represents a Bitbucket repository.
type Repository struct {
	Slug          string   `json:"slug"`
	Name          string   `json:"name"`
	ID            int      `json:"id"`
	Archived      bool     `json:"archived"`
	Project       *Project `json:"project"`
	DefaultBranch string   `json:"defaultBranch,omitempty"`
	Links         struct {
		Self []struct {
			Href string `json:"href"`
		} `json:"self"`
		Web []struct {
			Href string `json:"href"`
		} `json:"web"`
		Clone []struct {
			Href string `json:"href"`
			Name string `json:"name"`
		} `json:"clone"`
	} `json:"links"`
}

// Project represents a Bitbucket project.
type Project struct {
	Key         string `json:"key"`
	ID          int    `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Type        string `json:"type"`
	Public      bool   `json:"public"`
}

// PullRequest models a Bitbucket pull request.
type PullRequest struct {
	ID          int    `json:"id"`
	Title       string `json:"title"`
	Description string `json:"description"`
	State       string `json:"state"`
	Version     int    `json:"version"`
	Draft       bool   `json:"draft"`
	CreatedDate int64  `json:"createdDate"`
	UpdatedDate int64  `json:"updatedDate"`
	Author      struct {
		User User `json:"user"`
	} `json:"author"`
	FromRef      Ref                      `json:"fromRef"`
	ToRef        Ref                      `json:"toRef"`
	Reviewers    []PullRequestReviewer    `json:"reviewers"`
	Participants []PullRequestParticipant `json:"participants"`
	Links        struct {
		Self []struct {
			Href string `json:"href"`
		} `json:"self"`
	} `json:"links"`
}

// Ref describes a SCM ref.
type Ref struct {
	ID           string     `json:"id"`
	DisplayID    string     `json:"displayId"`
	LatestCommit string     `json:"latestCommit"`
	Repository   Repository `json:"repository"`
}

// CommitStatus describes build status for a commit.
// Type alias to shared types.CommitStatus for backward compatibility.
type CommitStatus = types.CommitStatus

// maxPageSize is the page size for lists without a smaller limit. A server that
// caps pages lower stays correct because the lists follow nextPageStart.
const maxPageSize = 100

// pageSizeFor returns the page size for a list of at most limit items, where
// limit <= 0 means all items.
func pageSizeFor(limit int) int {
	if limit <= 0 || limit > maxPageSize {
		return maxPageSize
	}
	return limit
}

type paged[T any] struct {
	Size          int  `json:"size"`
	Limit         int  `json:"limit"`
	IsLastPage    bool `json:"isLastPage"`
	Start         int  `json:"start"`
	NextPageStart int  `json:"nextPageStart"`
	Values        []T  `json:"values"`
}

func getPage[T any](ctx context.Context, c *Client, path string) (*paged[T], error) {
	req, err := c.http.NewRequest(ctx, "GET", path, nil)
	if err != nil {
		return nil, err
	}

	var page paged[T]
	if err := c.http.Do(req, &page); err != nil {
		return nil, err
	}
	return &page, nil
}

// collect fetches pages from start on and returns at most limit items, where
// limit <= 0 means all items. It passes fetch the number of items that are
// still missing, at most maxPageSize; fetch can use its own page size instead.
func collect[T any](limit, start int, fetch func(size, start int) (*paged[T], error)) ([]T, error) {
	var items []T
	for {
		page, err := fetch(pageSizeFor(limit-len(items)), start)
		if err != nil {
			return nil, err
		}
		items = append(items, page.Values...)

		if limit > 0 && len(items) >= limit {
			return items[:limit], nil
		}
		if page.IsLastPage || len(page.Values) == 0 {
			return items, nil
		}
		if page.NextPageStart <= start {
			return nil, fmt.Errorf("invalid pagination response: nextPageStart %d did not advance from %d", page.NextPageStart, start)
		}
		start = page.NextPageStart
	}
}

// RepositoriesPage is one bounded page of repositories.
type RepositoriesPage struct {
	Values    []Repository
	IsLast    bool
	NextStart int
}

// CurrentUser fetches the user identified by slug.
func (c *Client) CurrentUser(ctx context.Context, userSlug string) (*User, error) {
	req, err := c.http.NewRequest(ctx, "GET", fmt.Sprintf("/rest/api/1.0/users/%s", url.PathEscape(userSlug)), nil)
	if err != nil {
		return nil, err
	}
	var user User
	if err := c.http.Do(req, &user); err != nil {
		return nil, err
	}
	return &user, nil
}

// ResolveUser finds the user matching identifier, which may be the user's
// slug, login name, or email address. REST paths address users by slug, but
// the login name (used for basic auth and the username.N participant filter)
// differs from the slug whenever it contains characters such as "@"
// ("jane@corp.example" has slug "jane_corp.example"). Unless the direct hit
// also matches the login name, search all pages and reject identifiers that
// match the login name and slug of different users. An email address is used
// only when no login or slug matches and it identifies a single user.
func (c *Client) ResolveUser(ctx context.Context, identifier string) (*User, error) {
	identifier = strings.TrimSpace(identifier)
	if identifier == "" {
		return nil, fmt.Errorf("user identifier is required")
	}

	user, err := c.CurrentUser(ctx, identifier)
	if err == nil && strings.EqualFold(user.Name, identifier) {
		return user, nil
	}
	var httpErr *httpx.HTTPError
	if err != nil && (!errors.As(err, &httpErr) || httpErr.StatusCode != http.StatusNotFound) {
		return nil, err
	}

	var loginMatch *User
	slugMatch := user
	var emailMatch *User
	ambiguousEmail := false
	for start := 0; ; {
		path := fmt.Sprintf("/rest/api/1.0/users?limit=100&start=%d&filter=%s", start, url.QueryEscape(identifier))
		req, reqErr := c.http.NewRequest(ctx, "GET", path, nil)
		if reqErr != nil {
			return nil, reqErr
		}
		var resp paged[User]
		if doErr := c.http.Do(req, &resp); doErr != nil {
			return nil, doErr
		}
		for i := range resp.Values {
			candidate := &resp.Values[i]
			if strings.EqualFold(candidate.Name, identifier) {
				loginMatch = candidate
			}
			if strings.EqualFold(candidate.Slug, identifier) {
				slugMatch = candidate
			}
			if candidate.Matches(identifier) {
				if emailMatch != nil && emailMatch.ID != candidate.ID {
					ambiguousEmail = true
				}
				emailMatch = candidate
			}
		}
		if resp.IsLastPage {
			break
		}
		if resp.NextPageStart <= start {
			return nil, fmt.Errorf("user search returned a non-advancing nextPageStart %d", resp.NextPageStart)
		}
		start = resp.NextPageStart
	}
	if loginMatch != nil {
		if slugMatch != nil && loginMatch.ID != slugMatch.ID {
			return nil, fmt.Errorf("user identifier %q is ambiguous: matches the login name and slug of different users", identifier)
		}
		return loginMatch, nil
	}
	if slugMatch != nil {
		return slugMatch, nil
	}
	if ambiguousEmail {
		return nil, fmt.Errorf("multiple users match email address %q; use a login name or user slug", identifier)
	}
	if emailMatch != nil {
		return emailMatch, nil
	}
	return nil, err
}

// Matches reports whether identifier is this user's login name, slug, or
// email address, ignoring case.
func (u User) Matches(identifier string) bool {
	identifier = strings.TrimSpace(identifier)
	if identifier == "" {
		return false
	}
	for _, candidate := range []string{u.Name, u.Slug, u.Email} {
		if candidate != "" && strings.EqualFold(candidate, identifier) {
			return true
		}
	}
	return false
}

// ListRepositories enumerates repositories for a project, handling pagination.
func (c *Client) ListRepositories(ctx context.Context, projectKey string, limit int) ([]Repository, error) {
	return collect(limit, 0, func(size, start int) (*paged[Repository], error) {
		page, err := c.ListRepositoriesPage(ctx, projectKey, size, start)
		if err != nil {
			return nil, err
		}
		return &paged[Repository]{Values: page.Values, IsLastPage: page.IsLast, NextPageStart: page.NextStart}, nil
	})
}

// ListRepositoriesPage fetches one repository page and preserves upstream
// continuation metadata for bounded consumers.
func (c *Client) ListRepositoriesPage(ctx context.Context, projectKey string, limit, start int) (*RepositoriesPage, error) {
	if projectKey == "" {
		return nil, fmt.Errorf("project key is required")
	}
	limit = pageSizeFor(limit)

	u := fmt.Sprintf("/rest/api/1.0/projects/%s/repos?limit=%d&start=%d", url.PathEscape(projectKey), limit, start)
	req, err := c.http.NewRequest(ctx, "GET", u, nil)
	if err != nil {
		return nil, err
	}

	var resp paged[Repository]
	if err := c.http.Do(req, &resp); err != nil {
		return nil, err
	}
	return &RepositoriesPage{
		Values:    resp.Values,
		IsLast:    resp.IsLastPage,
		NextStart: resp.NextPageStart,
	}, nil
}

// GetRepository fetches details for a repository.
func (c *Client) GetRepository(ctx context.Context, projectKey, repoSlug string) (*Repository, error) {
	if projectKey == "" || repoSlug == "" {
		return nil, fmt.Errorf("project key and repository slug are required")
	}

	req, err := c.http.NewRequest(ctx, "GET", fmt.Sprintf("/rest/api/1.0/projects/%s/repos/%s", url.PathEscape(projectKey), url.PathEscape(repoSlug)), nil)
	if err != nil {
		return nil, err
	}

	var repo Repository
	if err := c.http.Do(req, &repo); err != nil {
		return nil, err
	}

	return &repo, nil
}

// GetPullRequest fetches a pull request by id.
func (c *Client) GetPullRequest(ctx context.Context, projectKey, repoSlug string, id int) (*PullRequest, error) {
	if projectKey == "" || repoSlug == "" {
		return nil, fmt.Errorf("project key and repository slug are required")
	}

	req, err := c.http.NewRequest(ctx, "GET", fmt.Sprintf("/rest/api/1.0/projects/%s/repos/%s/pull-requests/%d", url.PathEscape(projectKey), url.PathEscape(repoSlug), id), nil)
	if err != nil {
		return nil, err
	}

	var pr PullRequest
	if err := c.http.Do(req, &pr); err != nil {
		return nil, err
	}
	return &pr, nil
}

// RepoPullRequestsOptions configures repository-scoped pull request pages.
// Role filtering happens upstream via the REST participant filter params
// (role.1/username.1); Role requires Username.
type RepoPullRequestsOptions struct {
	State    string
	Role     string // AUTHOR or REVIEWER
	Username string
	Limit    int // page size; <=0 or >100 uses the maximum, 100
	Start    int // page offset as returned in NextStart
}

// PullRequestsPage is one bounded page of pull requests.
type PullRequestsPage struct {
	Values    []PullRequest
	IsLast    bool
	NextStart int
}

// ListRepoPullRequestsPage fetches a single page of repository pull
// requests with all filters encoded in the upstream query.
func (c *Client) ListRepoPullRequestsPage(ctx context.Context, projectKey, repoSlug string, opts RepoPullRequestsOptions) (*PullRequestsPage, error) {
	if projectKey == "" || repoSlug == "" {
		return nil, fmt.Errorf("project key and repository slug are required")
	}

	params, err := repoPullRequestParams(opts)
	if err != nil {
		return nil, err
	}

	u := fmt.Sprintf("/rest/api/1.0/projects/%s/repos/%s/pull-requests?%s",
		url.PathEscape(projectKey),
		url.PathEscape(repoSlug),
		strings.Join(params, "&"),
	)
	req, err := c.http.NewRequest(ctx, "GET", u, nil)
	if err != nil {
		return nil, err
	}

	var resp paged[PullRequest]
	if err := c.http.Do(req, &resp); err != nil {
		return nil, err
	}

	return &PullRequestsPage{
		Values:    resp.Values,
		IsLast:    resp.IsLastPage,
		NextStart: resp.NextPageStart,
	}, nil
}

func repoPullRequestParams(opts RepoPullRequestsOptions) ([]string, error) {
	pageSize := pageSizeFor(opts.Limit)

	params := []string{fmt.Sprintf("limit=%d", pageSize)}
	if opts.State != "" {
		params = append(params, "state="+url.QueryEscape(strings.ToUpper(opts.State)))
	}
	if opts.Role != "" {
		role := strings.ToUpper(strings.TrimSpace(opts.Role))
		if role != "AUTHOR" && role != "REVIEWER" {
			return nil, fmt.Errorf("unsupported participant role %q; use AUTHOR or REVIEWER", opts.Role)
		}
		if strings.TrimSpace(opts.Username) == "" {
			return nil, fmt.Errorf("participant role filtering requires a username")
		}
		params = append(params,
			"username.1="+url.QueryEscape(opts.Username),
			"role.1="+role,
		)
	}
	params = append(params, fmt.Sprintf("start=%d", opts.Start))
	return params, nil
}

// ListPullRequests lists pull requests for a repository, flattening pages up
// to limit.
func (c *Client) ListPullRequests(ctx context.Context, projectKey, repoSlug, state string, limit int) ([]PullRequest, error) {
	return c.ListPullRequestsWithOptions(ctx, projectKey, repoSlug, RepoPullRequestsOptions{State: state, Limit: limit})
}

// ListPullRequestsWithOptions flattens repository pull requests up to
// opts.Limit, applying the state, participant role, and username filters
// upstream on every page so they are honored before the limit. Here opts.Limit
// is the total result cap (not a per-page size); paging is managed internally
// and terminates on the last or an empty page. opts.Start is the initial page
// offset.
func (c *Client) ListPullRequestsWithOptions(ctx context.Context, projectKey, repoSlug string, opts RepoPullRequestsOptions) ([]PullRequest, error) {
	return collect(opts.Limit, opts.Start, func(size, start int) (*paged[PullRequest], error) {
		pageOpts := opts
		pageOpts.Limit, pageOpts.Start = size, start
		page, err := c.ListRepoPullRequestsPage(ctx, projectKey, repoSlug, pageOpts)
		if err != nil {
			return nil, err
		}
		return &paged[PullRequest]{Values: page.Values, IsLastPage: page.IsLast, NextPageStart: page.NextStart}, nil
	})
}

// CommitStatuses returns build statuses for a commit.
func (c *Client) CommitStatuses(ctx context.Context, sha string) ([]CommitStatus, error) {
	statuses := []CommitStatus{}
	start := 0
	for {
		page, err := c.CommitStatusesPage(ctx, sha, maxPageSize, start)
		if err != nil {
			return nil, err
		}
		statuses = append(statuses, page.Values...)
		// A response without paging fields has no next start and is complete.
		if page.IsLast || page.NextStart <= start {
			return statuses, nil
		}
		start = page.NextStart
	}
}

// CommitStatusesPage is one bounded page from the legacy Data Center build
// status endpoint. The endpoint exposes at most the 100 most recent statuses.
type CommitStatusesPage struct {
	Values    []CommitStatus
	IsLast    bool
	NextStart int
}

// CommitStatusesPage fetches one build-status page without flattening it.
func (c *Client) CommitStatusesPage(ctx context.Context, sha string, limit, start int) (*CommitStatusesPage, error) {
	if sha == "" {
		return nil, fmt.Errorf("commit SHA is required")
	}
	limit = pageSizeFor(limit)
	if start < 0 {
		return nil, fmt.Errorf("page start must not be negative")
	}

	path := fmt.Sprintf("/rest/build-status/1.0/commits/%s?limit=%d&start=%d",
		url.PathEscape(sha), limit, start)
	req, err := c.http.NewRequest(ctx, "GET", path, nil)
	if err != nil {
		return nil, err
	}

	var resp paged[CommitStatus]
	if err := c.http.Do(req, &resp); err != nil {
		return nil, err
	}
	return &CommitStatusesPage{
		Values:    resp.Values,
		IsLast:    resp.IsLastPage,
		NextStart: resp.NextPageStart,
	}, nil
}

// DashboardPullRequestsOptions configures dashboard PR listings.
type DashboardPullRequestsOptions struct {
	State string
	Role  string // AUTHOR, REVIEWER, or PARTICIPANT
	Limit int
}

// ListDashboardPullRequestsPage fetches one page of the authenticated
// user's dashboard pull requests; the role filter (AUTHOR, REVIEWER,
// PARTICIPANT) is encoded upstream.
func (c *Client) ListDashboardPullRequestsPage(ctx context.Context, opts DashboardPullRequestsOptions, start int) (*PullRequestsPage, error) {
	pageSize := pageSizeFor(opts.Limit)

	params := []string{fmt.Sprintf("limit=%d", pageSize)}
	if opts.State != "" {
		params = append(params, "state="+url.QueryEscape(strings.ToUpper(opts.State)))
	}
	if opts.Role != "" {
		params = append(params, "role="+url.QueryEscape(strings.ToUpper(opts.Role)))
	}

	u := fmt.Sprintf("/rest/api/1.0/dashboard/pull-requests?%s&start=%d",
		strings.Join(params, "&"),
		start,
	)
	req, err := c.http.NewRequest(ctx, "GET", u, nil)
	if err != nil {
		return nil, err
	}

	var resp paged[PullRequest]
	if err := c.http.Do(req, &resp); err != nil {
		return nil, err
	}

	return &PullRequestsPage{
		Values:    resp.Values,
		IsLast:    resp.IsLastPage,
		NextStart: resp.NextPageStart,
	}, nil
}

// ListDashboardPullRequests lists pull requests for the authenticated user across all repositories.
func (c *Client) ListDashboardPullRequests(ctx context.Context, opts DashboardPullRequestsOptions) ([]PullRequest, error) {
	return collect(opts.Limit, 0, func(size, start int) (*paged[PullRequest], error) {
		pageOpts := opts
		pageOpts.Limit = size
		page, err := c.ListDashboardPullRequestsPage(ctx, pageOpts, start)
		if err != nil {
			return nil, err
		}
		return &paged[PullRequest]{Values: page.Values, IsLastPage: page.IsLast, NextPageStart: page.NextStart}, nil
	})
}
