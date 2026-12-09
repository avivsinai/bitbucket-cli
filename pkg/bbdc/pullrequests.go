package bbdc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"slices"
	"strings"
)

// ErrPullRequestCommentNotTopLevel is returned when a thread-level operation is
// attempted on a reply instead of the thread's top-level comment.
var ErrPullRequestCommentNotTopLevel = errors.New("only top-level pull request comment threads can be changed")

// PullRequestReviewer represents a reviewer assignment.
type PullRequestReviewer struct {
	User     User   `json:"user"`
	Role     string `json:"role,omitempty"`
	Status   string `json:"status,omitempty"`
	Approved *bool  `json:"approved,omitempty"`
}

// PullRequestParticipant wraps a reviewer/participant entry.
type PullRequestParticipant struct {
	User     User   `json:"user"`
	Role     string `json:"role"`
	Status   string `json:"status"`
	Approved bool   `json:"approved"`
}

// PullRequestComment represents a PR comment.
type PullRequestComment struct {
	ID             int            `json:"id"`
	Version        int            `json:"version"`
	Text           string         `json:"text"`
	CreatedDate    *int64         `json:"createdDate,omitempty"`
	Severity       string         `json:"severity"` // "NORMAL" or "BLOCKER" (task)
	State          string         `json:"state"`    // "OPEN" or "RESOLVED"
	Properties     map[string]any `json:"properties,omitempty"`
	Author         User           `json:"author"`
	ThreadResolved bool           `json:"threadResolved"`
	Parent         *struct {
		ID int `json:"id"`
	} `json:"parent,omitempty"`
	Anchor   *PullRequestCommentAnchor `json:"anchor,omitempty"`
	Comments []PullRequestComment      `json:"comments,omitempty"`
	Depth    int                       `json:"-"` // nesting depth, set during flattening
	raw      map[string]any
}

type PullRequestCommentAnchor struct {
	Path     string `json:"path"`
	Line     int    `json:"line"`
	LineType string `json:"lineType"`
	FileType string `json:"fileType"`
	Orphaned bool   `json:"orphaned"`
	// MultilineMarker and MultilineSpan are set only on multi-line comments
	// (Data Center 9.2+). Line is then the last line of the range.
	MultilineMarker *CommentMultilineMarker `json:"multilineMarker,omitempty"`
	MultilineSpan   *CommentMultilineSpan   `json:"multilineSpan,omitempty"`
}

// CommentMultilineMarker is the first line of a multi-line comment.
type CommentMultilineMarker struct {
	StartLine     int    `json:"startLine"`
	StartLineType string `json:"startLineType"`
}

// CommentMultilineSpan is the server-computed extent of a multi-line comment
// on each side of the diff.
type CommentMultilineSpan struct {
	SrcSpanStart int `json:"srcSpanStart"`
	SrcSpanEnd   int `json:"srcSpanEnd"`
	DstSpanStart int `json:"dstSpanStart"`
	DstSpanEnd   int `json:"dstSpanEnd"`
}

func (a *PullRequestCommentAnchor) UnmarshalJSON(data []byte) error {
	var raw map[string]any
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	if value, ok := raw["path"]; ok {
		a.Path = commentAnchorPath(value)
	}
	if value, ok := raw["line"].(float64); ok {
		a.Line = int(value)
	}
	if value, ok := raw["lineType"].(string); ok {
		a.LineType = value
	}
	if value, ok := raw["fileType"].(string); ok {
		a.FileType = value
	}
	if value, ok := raw["orphaned"].(bool); ok {
		a.Orphaned = value
	}
	if value, ok := raw["multilineMarker"].(map[string]any); ok {
		marker := &CommentMultilineMarker{}
		if n, ok := value["startLine"].(float64); ok {
			marker.StartLine = int(n)
		}
		if t, ok := value["startLineType"].(string); ok {
			marker.StartLineType = t
		}
		a.MultilineMarker = marker
	}
	if value, ok := raw["multilineSpan"].(map[string]any); ok {
		span := &CommentMultilineSpan{}
		for key, dst := range map[string]*int{
			"srcSpanStart": &span.SrcSpanStart,
			"srcSpanEnd":   &span.SrcSpanEnd,
			"dstSpanStart": &span.DstSpanStart,
			"dstSpanEnd":   &span.DstSpanEnd,
		} {
			if n, ok := value[key].(float64); ok {
				*dst = int(n)
			}
		}
		a.MultilineSpan = span
	}
	return nil
}

func commentAnchorPath(value any) string {
	switch path := value.(type) {
	case string:
		return path
	case map[string]any:
		if parent, _ := path["parent"].(string); parent != "" {
			if name, _ := path["name"].(string); name != "" {
				return strings.TrimSuffix(parent, "/") + "/" + name
			}
			return parent
		}
		if components, ok := path["components"].([]any); ok {
			parts := make([]string, 0, len(components))
			for _, component := range components {
				if s, ok := component.(string); ok && s != "" {
					parts = append(parts, s)
				}
			}
			if len(parts) > 0 {
				return strings.Join(parts, "/")
			}
		}
		if name, _ := path["name"].(string); name != "" {
			return name
		}
	}
	return ""
}

// UnmarshalJSON keeps the typed fields used by callers while preserving the
// mutable comment fields needed by Bitbucket's update-comment endpoint.
func (c *PullRequestComment) UnmarshalJSON(data []byte) error {
	type alias PullRequestComment
	var parsed alias
	if err := json.Unmarshal(data, &parsed); err != nil {
		return err
	}
	var raw map[string]any
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	*c = PullRequestComment(parsed)
	c.raw = raw
	return nil
}

// pullRequestActivity represents a single entry from the PR activities endpoint.
type pullRequestActivity struct {
	Action        string                    `json:"action"`
	Comment       *PullRequestComment       `json:"comment,omitempty"`
	CommentAnchor *PullRequestCommentAnchor `json:"commentAnchor,omitempty"`
	Diff          *PullRequestCommentDiff   `json:"diff,omitempty"`
}

// PullRequestCommentDiff is the diff Data Center attaches to an inline
// comment activity. The anchored line lists the root comment in CommentIDs.
type PullRequestCommentDiff struct {
	Hunks []struct {
		Segments []struct {
			Type  string `json:"type"` // ADDED, REMOVED, or CONTEXT
			Lines []struct {
				Source      int    `json:"source"`
				Destination int    `json:"destination"`
				Line        string `json:"line"`
				CommentIDs  []int  `json:"commentIds,omitempty"`
			} `json:"lines"`
		} `json:"segments"`
	} `json:"hunks"`
}

// PullRequestDiffLine is one diff line shown around an inline comment.
type PullRequestDiffLine struct {
	Type        string `json:"type"`
	Source      int    `json:"source,omitempty"`
	Destination int    `json:"destination,omitempty"`
	Line        string `json:"line"`
	Anchored    bool   `json:"anchored,omitempty"`
}

// root returns the activity's root comment with Data Center's sibling
// commentAnchor attached, unless the comment carries its own anchor.
func (a pullRequestActivity) root() *PullRequestComment {
	if a.Action != "COMMENTED" || a.Comment == nil {
		return nil
	}
	root := *a.Comment
	if root.Anchor == nil {
		root.Anchor = a.CommentAnchor
	}
	return &root
}

// comments returns the activity's comment thread flattened in display order.
func (a pullRequestActivity) comments() []PullRequestComment {
	root := a.root()
	if root == nil {
		return nil
	}
	return flattenComments(*root, 0)
}

// diffContext returns up to radius lines on each side of the line the root
// comment is anchored to, within that line's hunk. It matches the line by the
// commentIds tag and falls back to the anchor's line number.
func (a pullRequestActivity) diffContext(root PullRequestComment, radius int) []PullRequestDiffLine {
	if a.Diff == nil {
		return nil
	}
	for _, hunk := range a.Diff.Hunks {
		var lines []PullRequestDiffLine
		tagged, byLine := -1, -1
		for _, seg := range hunk.Segments {
			for _, l := range seg.Lines {
				if slices.Contains(l.CommentIDs, root.ID) && tagged < 0 {
					tagged = len(lines)
				}
				if root.Anchor != nil && root.Anchor.Line > 0 && byLine < 0 {
					// Data Center numbers both sides on every line; only
					// match lines that exist on the anchored side.
					n, otherSide := l.Destination, "REMOVED"
					if root.Anchor.FileType == "FROM" {
						n, otherSide = l.Source, "ADDED"
					}
					if n == root.Anchor.Line && seg.Type != otherSide {
						byLine = len(lines)
					}
				}
				lines = append(lines, PullRequestDiffLine{Type: seg.Type, Source: l.Source, Destination: l.Destination, Line: l.Line})
			}
		}
		at := tagged
		if at < 0 {
			at = byLine
		}
		if at < 0 {
			continue
		}
		lines[at].Anchored = true
		return lines[max(0, at-radius):min(len(lines), at+radius+1)]
	}
	return nil
}

// PullRequestCommentThread is the comment thread that contains a comment.
// Root keeps its replies nested in Comments; Root.Anchor is the thread's
// inline anchor, and DiffContext holds the lines around it when Data Center
// returns them.
type PullRequestCommentThread struct {
	Root        PullRequestComment
	DiffContext []PullRequestDiffLine
}

// Comments returns the thread flattened in display order with reply depths.
func (t PullRequestCommentThread) Comments() []PullRequestComment {
	return flattenComments(t.Root, 0)
}

func containsComment(c PullRequestComment, commentID int) bool {
	if c.ID == commentID {
		return true
	}
	for _, child := range c.Comments {
		if containsComment(child, commentID) {
			return true
		}
	}
	return false
}

// GetPullRequestCommentThread finds the thread that contains commentID, which
// may be the root comment or any reply, via the activities endpoint.
func (c *Client) GetPullRequestCommentThread(ctx context.Context, projectKey, repoSlug string, prID, commentID int) (*PullRequestCommentThread, error) {
	if projectKey == "" || repoSlug == "" {
		return nil, fmt.Errorf("project key and repository slug are required")
	}
	if prID <= 0 {
		return nil, fmt.Errorf("pull request id must be positive")
	}
	if commentID <= 0 {
		return nil, fmt.Errorf("comment id must be positive")
	}

	const contextRadius = 3
	start := 0
	for {
		resp, err := c.pullRequestActivitiesPage(ctx, projectKey, repoSlug, prID, 100, start)
		if err != nil {
			return nil, err
		}
		for _, a := range resp.Values {
			root := a.root()
			if root == nil || !containsComment(*root, commentID) {
				continue
			}
			return &PullRequestCommentThread{
				Root:        *root,
				DiffContext: a.diffContext(*root, contextRadius),
			}, nil
		}
		if resp.IsLastPage || len(resp.Values) == 0 {
			break
		}
		start = resp.NextPageStart
	}
	return nil, fmt.Errorf("comment %d not found on pull request #%d", commentID, prID)
}

func (c *Client) pullRequestActivitiesPage(ctx context.Context, projectKey, repoSlug string, prID, limit, start int) (*paged[pullRequestActivity], error) {
	u := fmt.Sprintf("/rest/api/1.0/projects/%s/repos/%s/pull-requests/%d/activities?limit=%d&start=%d",
		url.PathEscape(projectKey),
		url.PathEscape(repoSlug),
		prID,
		limit,
		start,
	)
	req, err := c.http.NewRequest(ctx, "GET", u, nil)
	if err != nil {
		return nil, err
	}
	var resp paged[pullRequestActivity]
	if err := c.http.Do(req, &resp); err != nil {
		return nil, err
	}
	return &resp, nil
}

// PullRequestCommentsPage is one page of comments extracted from the Data
// Center pull request activities endpoint. Pagination metadata refers to the
// upstream activity page, which may also contain non-comment activities.
type PullRequestCommentsPage struct {
	Values    []PullRequestComment
	IsLast    bool
	NextStart int
}

// ListPullRequestCommentsPage fetches one upstream activity page and extracts
// its comments without following pagination.
func (c *Client) ListPullRequestCommentsPage(ctx context.Context, projectKey, repoSlug string, prID, limit, start int) (*PullRequestCommentsPage, error) {
	if projectKey == "" || repoSlug == "" {
		return nil, fmt.Errorf("project key and repository slug are required")
	}
	if prID <= 0 {
		return nil, fmt.Errorf("pull request id must be positive")
	}
	if limit <= 0 || limit > 100 {
		limit = 100
	}
	if start < 0 {
		return nil, fmt.Errorf("page start must not be negative")
	}

	resp, err := c.pullRequestActivitiesPage(ctx, projectKey, repoSlug, prID, limit, start)
	if err != nil {
		return nil, err
	}

	comments := make([]PullRequestComment, 0, len(resp.Values))
	for _, activity := range resp.Values {
		comments = append(comments, activity.comments()...)
	}
	return &PullRequestCommentsPage{
		Values:    comments,
		IsLast:    resp.IsLastPage,
		NextStart: resp.NextPageStart,
	}, nil
}

// ListPullRequestComments lists comments on a pull request via the activities endpoint.
func (c *Client) ListPullRequestComments(ctx context.Context, projectKey, repoSlug string, prID int) ([]PullRequestComment, error) {
	if projectKey == "" || repoSlug == "" {
		return nil, fmt.Errorf("project key and repository slug are required")
	}

	const defaultPageSize = 100

	var (
		start = 0
		all   []PullRequestComment
	)

	for {
		resp, err := c.pullRequestActivitiesPage(ctx, projectKey, repoSlug, prID, defaultPageSize, start)
		if err != nil {
			return nil, err
		}

		for _, a := range resp.Values {
			all = append(all, a.comments()...)
		}

		if resp.IsLastPage || len(resp.Values) == 0 {
			break
		}
		start = resp.NextPageStart
	}

	return all, nil
}

// SetPullRequestCommentThreadResolved resolves or reopens a top-level pull
// request comment thread.
func (c *Client) SetPullRequestCommentThreadResolved(ctx context.Context, projectKey, repoSlug string, prID, commentID int, resolved bool) (*PullRequestComment, error) {
	if projectKey == "" || repoSlug == "" {
		return nil, fmt.Errorf("project key and repository slug are required")
	}
	if prID <= 0 {
		return nil, fmt.Errorf("pull request id must be positive")
	}
	if commentID <= 0 {
		return nil, fmt.Errorf("comment id must be positive")
	}

	comments, err := c.ListPullRequestComments(ctx, projectKey, repoSlug, prID)
	if err != nil {
		return nil, err
	}

	current, err := findPullRequestComment(comments, commentID)
	if err != nil {
		return nil, err
	}
	if current.Depth > 0 {
		return nil, ErrPullRequestCommentNotTopLevel
	}
	if current.ThreadResolved == resolved {
		return current, nil
	}

	body := current.updatePayload(resolved)
	path := fmt.Sprintf("/rest/api/1.0/projects/%s/repos/%s/pull-requests/%d/comments/%d",
		url.PathEscape(projectKey),
		url.PathEscape(repoSlug),
		prID,
		commentID,
	)
	req, err := c.http.NewRequest(ctx, "PUT", path, body)
	if err != nil {
		return nil, err
	}

	var updated PullRequestComment
	if err := c.http.Do(req, &updated); err != nil {
		return nil, err
	}
	if updated.ID == 0 {
		updated = *current
		updated.ThreadResolved = resolved
	}
	return &updated, nil
}

func (c PullRequestComment) updatePayload(resolved bool) map[string]any {
	body := map[string]any{}
	for _, key := range []string{"anchor", "comments", "id", "properties", "severity", "state", "text", "version"} {
		if value, ok := c.raw[key]; ok {
			body[key] = value
		}
	}
	if _, ok := body["id"]; !ok {
		body["id"] = c.ID
	}
	if _, ok := body["version"]; !ok {
		body["version"] = c.Version
	}
	if _, ok := body["text"]; !ok {
		body["text"] = c.Text
	}
	if _, ok := body["severity"]; !ok {
		body["severity"] = c.Severity
	}
	if _, ok := body["state"]; !ok {
		body["state"] = c.State
	}
	if _, ok := body["properties"]; !ok {
		if c.Properties != nil {
			body["properties"] = c.Properties
		} else {
			body["properties"] = map[string]any{}
		}
	}
	body["threadResolved"] = resolved
	return body
}

func findPullRequestComment(comments []PullRequestComment, commentID int) (*PullRequestComment, error) {
	for i := range comments {
		if comments[i].ID == commentID {
			return &comments[i], nil
		}
	}
	return nil, fmt.Errorf("pull request comment %d not found", commentID)
}

// DeletePullRequestComment deletes a pull request comment.
func (c *Client) DeletePullRequestComment(ctx context.Context, projectKey, repoSlug string, prID, commentID int) error {
	if projectKey == "" || repoSlug == "" {
		return fmt.Errorf("project key and repository slug are required")
	}
	if prID <= 0 {
		return fmt.Errorf("pull request id must be positive")
	}
	if commentID <= 0 {
		return fmt.Errorf("comment id must be positive")
	}

	comments, err := c.ListPullRequestComments(ctx, projectKey, repoSlug, prID)
	if err != nil {
		return err
	}
	current, err := findPullRequestComment(comments, commentID)
	if err != nil {
		return err
	}

	query := url.Values{}
	query.Set("version", fmt.Sprint(current.Version))
	path := fmt.Sprintf("/rest/api/1.0/projects/%s/repos/%s/pull-requests/%d/comments/%d?%s",
		url.PathEscape(projectKey),
		url.PathEscape(repoSlug),
		prID,
		commentID,
		query.Encode(),
	)
	req, err := c.http.NewRequest(ctx, "DELETE", path, nil)
	if err != nil {
		return err
	}
	return c.http.Do(req, nil)
}

// flattenComments walks a comment tree depth-first, returning a flat slice
// with Depth set on each node.
func flattenComments(c PullRequestComment, depth int) []PullRequestComment {
	children := c.Comments
	c.Comments = nil
	c.Depth = depth
	out := []PullRequestComment{c}
	for _, child := range children {
		out = append(out, flattenComments(child, depth+1)...)
	}
	return out
}

// CreatePROptions configures pull request creation.
type CreatePROptions struct {
	Title            string
	Description      string
	SourceBranch     string
	TargetBranch     string
	SourceProjectKey string
	SourceRepoSlug   string
	Reviewers        []string
	CloseSource      bool
	Draft            bool
}

// CreatePullRequest creates a pull request between branches.
func (c *Client) CreatePullRequest(ctx context.Context, projectKey, repoSlug string, opts CreatePROptions) (*PullRequest, error) {
	if projectKey == "" || repoSlug == "" {
		return nil, fmt.Errorf("project key and repository slug are required")
	}
	if opts.SourceBranch == "" || opts.TargetBranch == "" {
		return nil, fmt.Errorf("source and target branches are required")
	}
	if opts.Title == "" {
		return nil, fmt.Errorf("title is required")
	}

	sourceProjectKey := projectKey
	if opts.SourceProjectKey != "" {
		sourceProjectKey = opts.SourceProjectKey
	}
	sourceRepoSlug := repoSlug
	if opts.SourceRepoSlug != "" {
		sourceRepoSlug = opts.SourceRepoSlug
	}

	body := map[string]any{
		"title":       opts.Title,
		"description": opts.Description,
		"fromRef": map[string]any{
			"id": ensureRef(opts.SourceBranch),
			"repository": map[string]any{
				"slug":    sourceRepoSlug,
				"project": map[string]any{"key": strings.ToUpper(sourceProjectKey)},
			},
		},
		"toRef": map[string]any{
			"id": ensureRef(opts.TargetBranch),
			"repository": map[string]any{
				"slug":    repoSlug,
				"project": map[string]any{"key": strings.ToUpper(projectKey)},
			},
		},
		"closeSourceBranch": opts.CloseSource,
		"draft":             opts.Draft,
	}

	if len(opts.Reviewers) > 0 {
		reviewers := make([]map[string]any, 0, len(opts.Reviewers))
		for _, reviewer := range opts.Reviewers {
			reviewers = append(reviewers, map[string]any{
				"user": map[string]string{"name": reviewer},
			})
		}
		body["reviewers"] = reviewers
	}

	req, err := c.http.NewRequest(ctx, "POST", fmt.Sprintf("/rest/api/1.0/projects/%s/repos/%s/pull-requests",
		url.PathEscape(projectKey),
		url.PathEscape(repoSlug),
	), body)
	if err != nil {
		return nil, err
	}

	var pr PullRequest
	if err := c.http.Do(req, &pr); err != nil {
		return nil, err
	}
	return &pr, nil
}

// MergePROptions controls pull request merges.
type MergePROptions struct {
	Message           string
	Strategy          string
	CloseSourceBranch bool
}

// MergePullRequest merges the pull request.
func (c *Client) MergePullRequest(ctx context.Context, projectKey, repoSlug string, prID int, version int, opts MergePROptions) error {
	if projectKey == "" || repoSlug == "" {
		return fmt.Errorf("project key and repository slug are required")
	}

	body := map[string]any{
		"version":           version,
		"message":           opts.Message,
		"closeSourceBranch": opts.CloseSourceBranch,
	}
	if opts.Strategy != "" {
		body["mergeStrategyId"] = opts.Strategy
	}

	req, err := c.http.NewRequest(ctx, "POST", fmt.Sprintf("/rest/api/1.0/projects/%s/repos/%s/pull-requests/%d/merge",
		url.PathEscape(projectKey),
		url.PathEscape(repoSlug),
		prID,
	), body)
	if err != nil {
		return err
	}

	return c.http.Do(req, nil)
}

// ApprovePullRequest records an approval for the current token.
func (c *Client) ApprovePullRequest(ctx context.Context, projectKey, repoSlug string, prID int) error {
	req, err := c.http.NewRequest(ctx, "POST", fmt.Sprintf("/rest/api/1.0/projects/%s/repos/%s/pull-requests/%d/approve",
		url.PathEscape(projectKey),
		url.PathEscape(repoSlug),
		prID,
	), nil)
	if err != nil {
		return err
	}
	return c.http.Do(req, nil)
}

// CommentOptions configures a pull request comment.
type CommentOptions struct {
	Text     string
	ParentID int
	File     string
	FromLine int
	ToLine   int
	// StartLine, when positive, starts a range ending at FromLine or ToLine
	// on the same side of the diff (Data Center 9.2+). It must precede the
	// end line. Zero leaves the range unset.
	StartLine int
	Pending   bool
}

// CommentPullRequest adds a comment to the pull request.
// When ParentID > 0, the comment is a threaded reply.
// When File is set with FromLine or ToLine, the comment targets a specific diff line,
// or a range of lines when StartLine is also set.
func (c *Client) CommentPullRequest(ctx context.Context, projectKey, repoSlug string, prID int, opts CommentOptions) error {
	if strings.TrimSpace(opts.Text) == "" {
		return fmt.Errorf("comment text is required")
	}
	if !validCommentStartLine(opts) {
		return fmt.Errorf("inline comment start line must be positive and before the end line")
	}
	includeSpan, err := c.multilineCommentNeedsSpan(ctx, opts)
	if err != nil {
		return err
	}

	body := map[string]any{"text": opts.Text}
	if opts.Pending {
		body["state"] = "PENDING"
	}
	if opts.ParentID > 0 {
		body["parent"] = map[string]int{"id": opts.ParentID}
	}
	if opts.File != "" {
		body["anchor"] = commentDiffAnchor(opts, includeSpan)
	}

	req, err := c.http.NewRequest(ctx, "POST", fmt.Sprintf("/rest/api/1.0/projects/%s/repos/%s/pull-requests/%d/comments",
		url.PathEscape(projectKey),
		url.PathEscape(repoSlug),
		prID,
	), body)
	if err != nil {
		return err
	}
	if opts.StartLine <= 0 {
		return c.http.Do(req, nil)
	}
	var created PullRequestComment
	if err := c.http.Do(req, &created); err != nil {
		return err
	}
	return verifyMultilineAnchor(created.ID, created.Anchor, opts.StartLine)
}

func validCommentStartLine(opts CommentOptions) bool {
	// Match commentDiffAnchor's source precedence if both lines are set.
	endLine := opts.ToLine
	if opts.FromLine > 0 {
		endLine = opts.FromLine
	}
	return opts.StartLine == 0 || (opts.StartLine > 0 && opts.StartLine < endLine)
}

func commentDiffAnchor(opts CommentOptions, includeSpan bool) map[string]any {
	anchor := map[string]any{"path": opts.File}
	if opts.ToLine > 0 {
		anchor["line"] = opts.ToLine
		anchor["lineType"] = "ADDED"
		anchor["fileType"] = "TO"
	}
	if opts.FromLine > 0 {
		anchor["line"] = opts.FromLine
		anchor["lineType"] = "REMOVED"
		anchor["fileType"] = "FROM"
	}
	if opts.StartLine > 0 {
		anchor["multilineMarker"] = map[string]any{
			"startLine":     opts.StartLine,
			"startLineType": anchor["lineType"],
		}
		// DC 10.x validates the span on creation even though the OpenAPI
		// schema marks it read-only. Send both bounds on the active side
		// only; sending zero bounds for the other side is rejected.
		if includeSpan {
			switch {
			case opts.FromLine > 0:
				anchor["multilineSpan"] = map[string]int{
					"srcSpanStart": opts.StartLine,
					"srcSpanEnd":   opts.FromLine,
				}
			case opts.ToLine > 0:
				anchor["multilineSpan"] = map[string]int{
					"dstSpanStart": opts.StartLine,
					"dstSpanEnd":   opts.ToLine,
				}
			}
		}
	}
	return anchor
}

// multilineCommentNeedsSpan checks the server version before writing a range.
// Before Data Center 9.2 the server can silently create a single-line comment.
// Data Center 10 adds required span bounds to the schema; 10.2.2 validates
// that span on write. Keep the existing marker-only wire shape on 9.x.
func (c *Client) multilineCommentNeedsSpan(ctx context.Context, opts CommentOptions) (bool, error) {
	if opts.StartLine <= 0 {
		return false, nil
	}
	version, err := c.ServerVersion(ctx)
	if err != nil {
		return false, fmt.Errorf("check server version for multi-line comment: %w", err)
	}
	if !versionAtLeast(version, 9, 2) {
		return false, fmt.Errorf("multi-line comments (--start-line) need Bitbucket Data Center 9.2 or later; this server runs %s", version)
	}
	return versionAtLeast(version, 10, 0), nil
}

// verifyMultilineAnchor reports a created comment whose anchor came back
// without the requested range. A response without an anchor is not checked.
func verifyMultilineAnchor(commentID int, anchor *PullRequestCommentAnchor, startLine int) error {
	if startLine <= 0 || anchor == nil {
		return nil
	}
	if anchor.MultilineMarker == nil || anchor.MultilineMarker.StartLine != startLine {
		return fmt.Errorf("comment %d was created, but Bitbucket did not keep the line range starting at line %d", commentID, startLine)
	}
	return nil
}

// UpdatePROptions configures pull request updates.
type UpdatePROptions struct {
	Title       string
	Description string
	// Draft toggles draft status. Nil means do not change.
	Draft *bool
	// Reviewers to preserve (from GET response). If nil, reviewers may be cleared.
	Reviewers []PullRequestReviewer
	// FromRef to preserve (from GET response). Required by DC API.
	FromRef *Ref
	// ToRef to preserve (from GET response). Required by DC API.
	ToRef *Ref
}

// UpdatePullRequest updates an existing pull request's title and/or description.
// Requires the current PR version for optimistic locking.
// Note: DC's PUT endpoint replaces the entire PR; include Reviewers/FromRef/ToRef
// from the GET response to prevent them from being cleared.
func (c *Client) UpdatePullRequest(ctx context.Context, projectKey, repoSlug string, prID int, version int, opts UpdatePROptions) (*PullRequest, error) {
	if projectKey == "" || repoSlug == "" {
		return nil, fmt.Errorf("project key and repository slug are required")
	}

	body := map[string]any{
		"version":     version,
		"title":       opts.Title,
		"description": opts.Description,
	}

	if opts.Draft != nil {
		body["draft"] = *opts.Draft
	}

	// Include reviewers to prevent them from being cleared
	if opts.Reviewers != nil {
		body["reviewers"] = opts.Reviewers
	}

	// Include refs to prevent API errors (DC may require these)
	if opts.FromRef != nil {
		fromRefBody := map[string]any{
			"id": opts.FromRef.ID,
			"repository": map[string]any{
				"slug": opts.FromRef.Repository.Slug,
			},
		}
		if opts.FromRef.Repository.Project != nil {
			fromRefBody["repository"].(map[string]any)["project"] = map[string]any{"key": opts.FromRef.Repository.Project.Key}
		}
		body["fromRef"] = fromRefBody
	}
	if opts.ToRef != nil {
		toRefBody := map[string]any{
			"id": opts.ToRef.ID,
			"repository": map[string]any{
				"slug": opts.ToRef.Repository.Slug,
			},
		}
		if opts.ToRef.Repository.Project != nil {
			toRefBody["repository"].(map[string]any)["project"] = map[string]any{"key": opts.ToRef.Repository.Project.Key}
		}
		body["toRef"] = toRefBody
	}

	req, err := c.http.NewRequest(ctx, "PUT", fmt.Sprintf("/rest/api/1.0/projects/%s/repos/%s/pull-requests/%d",
		url.PathEscape(projectKey),
		url.PathEscape(repoSlug),
		prID,
	), body)
	if err != nil {
		return nil, err
	}

	var pr PullRequest
	if err := c.http.Do(req, &pr); err != nil {
		return nil, err
	}
	return &pr, nil
}

// DeclinePullRequest declines (rejects) a pull request.
// An optional comment text may be provided; leave empty to omit it.
func (c *Client) DeclinePullRequest(ctx context.Context, projectKey, repoSlug string, prID int, version int, comment string) error {
	if projectKey == "" || repoSlug == "" {
		return fmt.Errorf("project key and repository slug are required")
	}

	body := map[string]any{
		"version": version,
	}
	if comment != "" {
		body["comment"] = comment
	}

	req, err := c.http.NewRequest(ctx, "POST", fmt.Sprintf("/rest/api/1.0/projects/%s/repos/%s/pull-requests/%d/decline",
		url.PathEscape(projectKey),
		url.PathEscape(repoSlug),
		prID,
	), body)
	if err != nil {
		return err
	}

	return c.http.Do(req, nil)
}

// ReopenPullRequest reopens a previously declined pull request.
func (c *Client) ReopenPullRequest(ctx context.Context, projectKey, repoSlug string, prID int, version int) error {
	if projectKey == "" || repoSlug == "" {
		return fmt.Errorf("project key and repository slug are required")
	}

	body := map[string]any{
		"version": version,
	}

	req, err := c.http.NewRequest(ctx, "POST", fmt.Sprintf("/rest/api/1.0/projects/%s/repos/%s/pull-requests/%d/reopen",
		url.PathEscape(projectKey),
		url.PathEscape(repoSlug),
		prID,
	), body)
	if err != nil {
		return err
	}

	return c.http.Do(req, nil)
}

// PullRequestDiff streams the diff for the given pull request into w.
func (c *Client) PullRequestDiff(ctx context.Context, projectKey, repoSlug string, id int, w io.Writer) error {
	if projectKey == "" || repoSlug == "" {
		return fmt.Errorf("project key and repository slug are required")
	}
	if w == nil {
		return fmt.Errorf("writer is required")
	}

	req, err := c.http.NewRequest(ctx, "GET", fmt.Sprintf("/rest/api/1.0/projects/%s/repos/%s/pull-requests/%d/diff",
		url.PathEscape(projectKey),
		url.PathEscape(repoSlug),
		id,
	), nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "text/plain")

	return c.http.Do(req, w)
}
