package bbdc_test

import (
	"context"
	"encoding/json"
	"net/http"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/avivsinai/bitbucket-cli/pkg/bbdc"
)

func TestCreatePullRequestRangeUsesDataCenterSpan(t *testing.T) {
	const prPath = "/rest/api/1.0/projects/PROJ/repos/repo/pull-requests/42"
	const propertiesPath = "/rest/api/1.0/application-properties"
	for _, operation := range []struct {
		path   string
		create func(context.Context, *bbdc.Client, bbdc.CommentOptions) error
	}{
		{"/comments", func(ctx context.Context, c *bbdc.Client, opts bbdc.CommentOptions) error {
			return c.CommentPullRequest(ctx, "PROJ", "repo", 42, opts)
		}},
		{"/blocker-comments", func(ctx context.Context, c *bbdc.Client, opts bbdc.CommentOptions) error {
			_, err := c.CreateInlinePullRequestTask(ctx, "PROJ", "repo", 42, opts)
			return err
		}},
	} {
		for _, tc := range []struct {
			name       string
			version    string
			start, end int
			source     bool
			anchor     string
			posts      int
			wantError  string
		}{
			{
				name: "destination", version: "10.2.2", start: 3, end: 5, posts: 1,
				anchor: `{"path":"main.go","line":5,"lineType":"ADDED","fileType":"TO","multilineMarker":{"startLine":3,"startLineType":"ADDED"},"multilineSpan":{"dstSpanStart":3,"dstSpanEnd":5}}`,
			},
			{
				name: "source", version: "10.2.2", start: 3, end: 5, source: true, posts: 1,
				anchor: `{"path":"main.go","line":5,"lineType":"REMOVED","fileType":"FROM","multilineMarker":{"startLine":3,"startLineType":"REMOVED"},"multilineSpan":{"srcSpanStart":3,"srcSpanEnd":5}}`,
			},
			{
				name: "ten-series-boundary", version: "10.0.0", start: 2, end: 8, posts: 1,
				anchor: `{"path":"main.go","line":8,"lineType":"ADDED","fileType":"TO","multilineMarker":{"startLine":2,"startLineType":"ADDED"},"multilineSpan":{"dstSpanStart":2,"dstSpanEnd":8}}`,
			},
			{
				name: "older-marker-only", version: "9.2.0", start: 3, end: 5, posts: 1,
				anchor: `{"path":"main.go","line":5,"lineType":"ADDED","fileType":"TO","multilineMarker":{"startLine":3,"startLineType":"ADDED"}}`,
			},
			{
				name: "legacy-span-read-only", version: "9.6.1", start: 3, end: 5, source: true, posts: 1,
				anchor: `{"path":"main.go","line":5,"lineType":"REMOVED","fileType":"FROM","multilineMarker":{"startLine":3,"startLineType":"REMOVED"}}`,
			},
			{
				name: "single-line", version: "10.2.2", end: 5, posts: 1,
				anchor: `{"path":"main.go","line":5,"lineType":"ADDED","fileType":"TO"}`,
			},
			{
				name: "unsupported-version", version: "8.19.18", start: 3, end: 5,
				wantError: "need Bitbucket Data Center 9.2 or later",
			},
		} {
			t.Run(strings.TrimPrefix(operation.path, "/")+"/"+tc.name, func(t *testing.T) {
				var probes, posts atomic.Int32
				var want map[string]any
				if tc.anchor != "" {
					if err := json.Unmarshal([]byte(tc.anchor), &want); err != nil {
						t.Fatalf("bad test fixture: %v", err)
					}
				}
				client := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					w.Header().Set("Content-Type", "application/json")
					switch {
					case r.Method == http.MethodGet && r.URL.Path == propertiesPath:
						probes.Add(1)
						_ = json.NewEncoder(w).Encode(map[string]string{"version": tc.version})
					case r.Method == http.MethodPost && r.URL.Path == prPath+operation.path:
						posts.Add(1)
						var got struct {
							Text   string         `json:"text"`
							Anchor map[string]any `json:"anchor"`
						}
						if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
							t.Errorf("decode request: %v", err)
							w.WriteHeader(http.StatusBadRequest)
							return
						}
						// Exact equality rejects incomplete spans and even zero
						// fields on the inactive side, as DC 10.2.2 does.
						if got.Text != "check this change" || !reflect.DeepEqual(got.Anchor, want) {
							t.Errorf("write body = %+v, want text and anchor %s", got, tc.anchor)
							w.WriteHeader(http.StatusBadRequest)
							_, _ = w.Write([]byte(`{"errors":[{"message":"A multiline comment requires a valid multilineSpan"}]}`))
							return
						}
						w.WriteHeader(http.StatusCreated)
						_ = json.NewEncoder(w).Encode(map[string]any{
							"id": 31, "state": "OPEN", "anchor": want,
						})
					default:
						t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
						w.WriteHeader(http.StatusNotFound)
					}
				}))

				opts := bbdc.CommentOptions{Text: "check this change", File: "main.go", StartLine: tc.start}
				if tc.source {
					opts.FromLine = tc.end
				} else {
					opts.ToLine = tc.end
				}
				err := operation.create(context.Background(), client, opts)
				if tc.wantError == "" && err != nil {
					t.Errorf("create = %v", err)
				}
				if tc.wantError != "" && (err == nil || !strings.Contains(err.Error(), tc.wantError)) {
					t.Errorf("create = %v, want %q", err, tc.wantError)
				}
				var wantProbes int32
				if tc.start > 0 {
					wantProbes = 1
				}
				if probes.Load() != wantProbes || int(posts.Load()) != tc.posts {
					t.Errorf("requests = %d probes, %d posts; want %d probes, %d posts",
						probes.Load(), posts.Load(), wantProbes, tc.posts)
				}
			})
		}
	}
}

func TestCreatePullRequestRangeRejectsInvalidStartBeforeHTTP(t *testing.T) {
	const rangeError = "start line must be positive and before the end line"
	for _, tc := range []struct {
		name            string
		start, from, to int
		taskError       string
	}{
		{name: "descending destination", start: 10, to: 5, taskError: rangeError},
		{name: "descending source", start: 10, from: 5, taskError: rangeError},
		{name: "equal destination", start: 5, to: 5, taskError: rangeError},
		{name: "equal source", start: 5, from: 5, taskError: rangeError},
		{name: "negative start", start: -1, to: 5, taskError: rangeError},
		{
			name: "source takes precedence", start: 10, from: 5, to: 15,
			taskError: "inline task requires a file and exactly one positive diff line",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var requests atomic.Int32
			client := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests.Add(1)
				t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
				w.WriteHeader(http.StatusBadRequest)
			}))
			ctx := context.Background()
			opts := bbdc.CommentOptions{
				Text: "check this change", File: "main.go",
				StartLine: tc.start, FromLine: tc.from, ToLine: tc.to,
			}
			if err := client.CommentPullRequest(ctx, "PROJ", "repo", 42, opts); err == nil || !strings.Contains(err.Error(), rangeError) {
				t.Errorf("create comment = %v, want %q", err, rangeError)
			}
			if _, err := client.CreateInlinePullRequestTask(ctx, "PROJ", "repo", 42, opts); err == nil || !strings.Contains(err.Error(), tc.taskError) {
				t.Errorf("create task = %v, want %q", err, tc.taskError)
			}
			if got := requests.Load(); got != 0 {
				t.Errorf("HTTP requests = %d, want 0", got)
			}
		})
	}
}
