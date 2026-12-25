package bbcloud

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/avivsinai/bitbucket-cli/pkg/httpx"
)

func TestPipelineStepJSONNestedStateResult(t *testing.T) {
	const payload = `{
		"uuid": "{123e4567-e89b-12d3-a456-426614174000}",
		"name": "lint",
		"state": {
			"name": "COMPLETED",
			"result": {
				"name": "FAILED"
			}
		}
	}`
	var step PipelineStep
	if err := json.Unmarshal([]byte(payload), &step); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if step.State.Name != "COMPLETED" || step.State.Result.Name != "FAILED" {
		t.Fatalf("state not parsed: %+v", step.State)
	}
	if step.Result.Name != "FAILED" {
		t.Fatalf("compatibility Result.Name = %q, want FAILED", step.Result.Name)
	}
	if got := step.Status(); got != "COMPLETED FAILED" {
		t.Fatalf("Status() = %q, want COMPLETED FAILED", got)
	}
	out, err := json.Marshal(step)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(out, &obj); err != nil {
		t.Fatalf("round-trip: %v", err)
	}
	rawResult, ok := obj["result"]
	if !ok {
		t.Fatalf("marshaled step JSON missing top-level result: %s", out)
	}
	var resultObj struct {
		Name string `json:"name"`
	}
	if err := json.Unmarshal(rawResult, &resultObj); err != nil {
		t.Fatalf("result object: %v", err)
	}
	if resultObj.Name != "FAILED" {
		t.Fatalf("result.name = %q, want FAILED", resultObj.Name)
	}
}

func TestPipelineStepJSONLegacyTopLevelResult(t *testing.T) {
	// Some payloads may carry the outcome only at the top-level result field.
	const payload = `{
		"uuid": "{123e4567-e89b-12d3-a456-426614174000}",
		"name": "lint",
		"state": {"name": "COMPLETED"},
		"result": {"name": "SUCCESSFUL"}
	}`
	var step PipelineStep
	if err := json.Unmarshal([]byte(payload), &step); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if step.State.Result.Name != "SUCCESSFUL" || step.Result.Name != "SUCCESSFUL" {
		t.Fatalf("expected state and alias result: state=%+v result=%+v", step.State.Result, step.Result)
	}
	if got := step.Status(); got != "COMPLETED SUCCESSFUL" {
		t.Fatalf("Status() = %q, want COMPLETED SUCCESSFUL", got)
	}
}

func TestPipelineStepMarshalJSONTopLevelResultFromStateOnly(t *testing.T) {
	step := PipelineStep{
		UUID: "{123e4567-e89b-12d3-a456-426614174000}",
		Name: "lint",
	}
	step.State.Name = "COMPLETED"
	step.State.Result.Name = "SUCCESSFUL"
	out, err := json.Marshal(step)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(out, &obj); err != nil {
		t.Fatalf("parse: %v", err)
	}
	rawResult, ok := obj["result"]
	if !ok {
		t.Fatalf("expected top-level result in JSON: %s", out)
	}
	var got struct {
		Name string `json:"name"`
	}
	if err := json.Unmarshal(rawResult, &got); err != nil {
		t.Fatalf("result: %v", err)
	}
	if got.Name != "SUCCESSFUL" {
		t.Fatalf("result.name = %q", got.Name)
	}
}

func TestPipelineStepMarshalJSONKeepsEmptyTopLevelResultName(t *testing.T) {
	step := PipelineStep{
		UUID: "{123e4567-e89b-12d3-a456-426614174000}",
		Name: "lint",
	}
	step.State.Name = "PENDING"

	out, err := json.Marshal(step)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(out, &obj); err != nil {
		t.Fatalf("parse: %v", err)
	}
	rawResult, ok := obj["result"]
	if !ok {
		t.Fatalf("expected top-level result in JSON: %s", out)
	}
	var got map[string]string
	if err := json.Unmarshal(rawResult, &got); err != nil {
		t.Fatalf("result: %v", err)
	}
	name, ok := got["name"]
	if !ok {
		t.Fatalf("result.name missing from JSON: %s", out)
	}
	if name != "" {
		t.Fatalf("result.name = %q, want empty string", name)
	}
}

func TestPipelineStepStatus(t *testing.T) {
	tests := []struct {
		name   string
		state  string
		result string
		want   string
	}{
		{"pending", "PENDING", "", "PENDING"},
		{"running", "RUNNING", "", "RUNNING"},
		{"completed successful", "COMPLETED", "SUCCESSFUL", "COMPLETED SUCCESSFUL"},
		{"completed failed", "COMPLETED", "FAILED", "COMPLETED FAILED"},
		{"completed error", "COMPLETED", "ERROR", "COMPLETED ERROR"},
		{"completed stopped", "COMPLETED", "STOPPED", "COMPLETED STOPPED"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			step := PipelineStep{
				Name: "lint",
			}
			step.State.Name = tt.state
			step.State.Result.Name = tt.result
			if got := step.Status(); got != tt.want {
				t.Errorf("Status() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestListPipelinesPaginates(t *testing.T) {
	var hits int32
	var serverURL string

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		count := atomic.AddInt32(&hits, 1)
		w.Header().Set("Content-Type", "application/json")

		switch count {
		case 1:
			if r.URL.Query().Get("pagelen") == "" {
				t.Fatalf("expected pagelen query in first request")
			}
			if r.URL.Query().Get("sort") != "-created_on" {
				t.Fatalf("expected sort=-created_on query in first request")
			}
			payload := PipelinePage{
				Values: []Pipeline{{UUID: "1"}, {UUID: "2"}},
				Next:   serverURL + "/repositories/work/repo/pipelines/?pagelen=20&page=2",
			}
			_ = json.NewEncoder(w).Encode(payload)
		case 2:
			payload := PipelinePage{
				Values: []Pipeline{{UUID: "3"}},
			}
			_ = json.NewEncoder(w).Encode(payload)
		default:
			t.Fatalf("unexpected extra request %d", count)
		}
	}))
	serverURL = server.URL
	t.Cleanup(server.Close)

	client, err := New(Options{BaseURL: server.URL})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	ctx := context.Background()
	pipelines, err := client.ListPipelines(ctx, "work", "repo", 0)
	if err != nil {
		t.Fatalf("ListPipelines: %v", err)
	}

	if len(pipelines) != 3 {
		t.Fatalf("expected 3 pipelines, got %d", len(pipelines))
	}
	if hits != 2 {
		t.Fatalf("expected 2 requests, got %d", hits)
	}
}

func TestListPipelinesRespectsLimit(t *testing.T) {
	var hits int32
	var serverURL string

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		count := atomic.AddInt32(&hits, 1)
		w.Header().Set("Content-Type", "application/json")

		if count == 1 {
			if r.URL.Query().Get("sort") != "-created_on" {
				t.Fatalf("expected sort=-created_on query in first request")
			}
			payload := PipelinePage{
				Values: []Pipeline{{UUID: "1"}, {UUID: "2"}},
				Next:   serverURL + "/repositories/work/repo/pipelines/?pagelen=20&page=2",
			}
			_ = json.NewEncoder(w).Encode(payload)
			return
		}

		t.Fatalf("unexpected second request when limit satisfied")
	}))
	serverURL = server.URL
	t.Cleanup(server.Close)

	client, err := New(Options{BaseURL: server.URL})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	ctx := context.Background()
	pipelines, err := client.ListPipelines(ctx, "work", "repo", 1)
	if err != nil {
		t.Fatalf("ListPipelines: %v", err)
	}

	if len(pipelines) != 1 {
		t.Fatalf("expected 1 pipeline, got %d", len(pipelines))
	}
	if hits != 1 {
		t.Fatalf("expected 1 request, got %d", hits)
	}
}

func TestGetPipelineByBuildNumberUsesDirectEndpoint(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/repositories/work/repo/pipelines/42" {
			t.Fatalf("unexpected path: %s", r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(Pipeline{UUID: "{22222222-2222-4222-8222-222222222222}", BuildNumber: 42})
	}))
	t.Cleanup(server.Close)

	client, err := New(Options{BaseURL: server.URL})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	pipeline, err := client.GetPipelineByBuildNumber(context.Background(), "work", "repo", 42)
	if err != nil {
		t.Fatalf("GetPipelineByBuildNumber: %v", err)
	}
	if pipeline.UUID != "{22222222-2222-4222-8222-222222222222}" {
		t.Fatalf("UUID = %q, want {22222222-2222-4222-8222-222222222222}", pipeline.UUID)
	}
}

func TestGetPipelineByBuildNumberReturnsDirectEndpointError(t *testing.T) {
	var hits int32

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&hits, 1)
		if r.URL.Path != "/repositories/work/repo/pipelines/42" {
			t.Fatalf("unexpected path: %s", r.URL.Path)
		}
		http.Error(w, `{"error":{"message":"Not found"}}`, http.StatusNotFound)
	}))
	t.Cleanup(server.Close)

	client, err := New(Options{BaseURL: server.URL})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	_, err = client.GetPipelineByBuildNumber(context.Background(), "work", "repo", 42)
	if err == nil {
		t.Fatal("expected direct endpoint error")
	}
	if hits != 1 {
		t.Fatalf("expected 1 request, got %d", hits)
	}
}

func TestCommitStatuses(t *testing.T) {
	tests := []struct {
		name          string
		workspace     string
		repoSlug      string
		commit        string
		expectError   bool
		errorContains string
		mockResponses []struct {
			values []CommitStatus
			next   string
		}
		expectedCount int
	}{
		{
			name:      "single page of statuses",
			workspace: "myworkspace",
			repoSlug:  "myrepo",
			commit:    "abc123",
			mockResponses: []struct {
				values []CommitStatus
				next   string
			}{
				{
					values: []CommitStatus{
						{
							State: "SUCCESSFUL",
							Key:   "build-1",
							Name:  "Build 1",
							URL:   "https://example.com/build/1",
						},
						{
							State: "FAILED",
							Key:   "test-1",
							Name:  "Test 1",
							URL:   "https://example.com/test/1",
						},
					},
					next: "",
				},
			},
			expectedCount: 2,
		},
		{
			name:      "multiple pages of statuses",
			workspace: "myworkspace",
			repoSlug:  "myrepo",
			commit:    "def456",
			mockResponses: []struct {
				values []CommitStatus
				next   string
			}{
				{
					values: []CommitStatus{
						{State: "SUCCESSFUL", Key: "build-1"},
						{State: "INPROGRESS", Key: "build-2"},
					},
					next: "/page2",
				},
				{
					values: []CommitStatus{
						{State: "FAILED", Key: "build-3"},
					},
					next: "",
				},
			},
			expectedCount: 3,
		},
		{
			name:      "empty results",
			workspace: "myworkspace",
			repoSlug:  "myrepo",
			commit:    "nobuilds",
			mockResponses: []struct {
				values []CommitStatus
				next   string
			}{
				{
					values: []CommitStatus{},
					next:   "",
				},
			},
			expectedCount: 0,
		},
		{
			name:          "missing workspace",
			workspace:     "",
			repoSlug:      "myrepo",
			commit:        "abc123",
			expectError:   true,
			errorContains: "workspace and repository slug are required",
		},
		{
			name:          "missing repo slug",
			workspace:     "myworkspace",
			repoSlug:      "",
			commit:        "abc123",
			expectError:   true,
			errorContains: "workspace and repository slug are required",
		},
		{
			name:          "missing commit sha",
			workspace:     "myworkspace",
			repoSlug:      "myrepo",
			commit:        "",
			expectError:   true,
			errorContains: "commit SHA is required",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.expectError {
				client, err := New(Options{BaseURL: "https://api.bitbucket.org/2.0"})
				if err != nil {
					t.Fatalf("New: %v", err)
				}

				ctx := context.Background()
				_, err = client.CommitStatuses(ctx, tt.workspace, tt.repoSlug, tt.commit)
				if err == nil {
					t.Fatalf("expected error containing %q, got nil", tt.errorContains)
				}
				if !strings.Contains(err.Error(), tt.errorContains) {
					t.Fatalf("expected error containing %q, got %q", tt.errorContains, err.Error())
				}
				return
			}

			var hits int32
			var serverURL string

			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				count := atomic.AddInt32(&hits, 1)
				w.Header().Set("Content-Type", "application/json")

				if count > int32(len(tt.mockResponses)) {
					t.Fatalf("unexpected request %d, only %d responses configured", count, len(tt.mockResponses))
				}

				response := tt.mockResponses[count-1]
				nextURL := ""
				if response.next != "" {
					nextURL = serverURL + response.next
				}

				resp := struct {
					Values []CommitStatus `json:"values"`
					Next   string         `json:"next"`
				}{
					Values: response.values,
					Next:   nextURL,
				}
				_ = json.NewEncoder(w).Encode(resp)
			}))
			serverURL = server.URL
			t.Cleanup(server.Close)

			client, err := New(Options{BaseURL: server.URL})
			if err != nil {
				t.Fatalf("New: %v", err)
			}

			ctx := context.Background()
			statuses, err := client.CommitStatuses(ctx, tt.workspace, tt.repoSlug, tt.commit)
			if err != nil {
				t.Fatalf("CommitStatuses: %v", err)
			}

			if len(statuses) != tt.expectedCount {
				t.Fatalf("expected %d statuses, got %d", tt.expectedCount, len(statuses))
			}

			if hits != int32(len(tt.mockResponses)) {
				t.Fatalf("expected %d requests, got %d", len(tt.mockResponses), hits)
			}
		})
	}
}

func TestCommitStatusesPathEncoding(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")

		expectedPath := "/repositories/my-workspace/my-repo/commit/abc123def456/statuses"
		if r.URL.Path != expectedPath {
			t.Errorf("expected path %q, got %q", expectedPath, r.URL.Path)
		}

		resp := struct {
			Values []CommitStatus `json:"values"`
			Next   string         `json:"next"`
		}{
			Values: []CommitStatus{
				{State: "SUCCESSFUL", Key: "test"},
			},
		}
		_ = json.NewEncoder(w).Encode(resp)
	}))
	t.Cleanup(server.Close)

	client, err := New(Options{BaseURL: server.URL})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	ctx := context.Background()
	_, err = client.CommitStatuses(ctx, "my-workspace", "my-repo", "abc123def456")
	if err != nil {
		t.Fatalf("CommitStatuses: %v", err)
	}
}

func TestCommitStatusesPagePreservesAndNormalizesNext(t *testing.T) {
	var requests []string
	var server *httptest.Server
	server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests = append(requests, r.URL.RequestURI())
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"values": []CommitStatus{{State: "SUCCESSFUL", Key: "ci"}},
			"next":   server.URL + "/repositories/team/repo/commit/abc/statuses?pagelen=100&page=2",
		})
	}))
	t.Cleanup(server.Close)
	client, err := New(Options{BaseURL: server.URL})
	if err != nil {
		t.Fatal(err)
	}

	page, err := client.CommitStatusesPage(context.Background(), "team", "repo", "abc", 100, "")
	if err != nil {
		t.Fatalf("first page: %v", err)
	}
	if len(page.Values) != 1 || page.Next != "/repositories/team/repo/commit/abc/statuses?pagelen=100&page=2" {
		t.Fatalf("first page = %+v", page)
	}
	if _, err := client.CommitStatusesPage(context.Background(), "team", "repo", "abc", 100, page.Next); err != nil {
		t.Fatalf("next page: %v", err)
	}
	if len(requests) != 2 || requests[0] != "/repositories/team/repo/commit/abc/statuses?pagelen=100" || requests[1] != "/repositories/team/repo/commit/abc/statuses?pagelen=100&page=2" {
		t.Fatalf("requests = %v", requests)
	}
}

func TestCommitStatusesPageRejectsForeignNext(t *testing.T) {
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		requests.Add(1)
	}))
	t.Cleanup(server.Close)
	client, err := New(Options{BaseURL: server.URL})
	if err != nil {
		t.Fatal(err)
	}
	_, err = client.CommitStatusesPage(context.Background(), "team", "repo", "abc", 100, "https://evil.example/steal")
	if err == nil || requests.Load() != 0 {
		t.Fatalf("error = %v, requests = %d; want rejection before HTTP", err, requests.Load())
	}
}

func TestNormalizeUUID(t *testing.T) {
	tests := []struct {
		input    string
		expected string
	}{
		{"550e8400-e29b-41d4-a716-446655440000", "{550e8400-e29b-41d4-a716-446655440000}"},
		{"{550e8400-e29b-41d4-a716-446655440000}", "{550e8400-e29b-41d4-a716-446655440000}"},
		{" 550e8400-e29b-41d4-a716-446655440000 ", "{550e8400-e29b-41d4-a716-446655440000}"},
		{"550E8400-E29B-41D4-A716-446655440000", "{550E8400-E29B-41D4-A716-446655440000}"},
		{"abc-123", ""},
		{"{abc-123}", ""},
		{"abc-123}", ""},
		{"{abc-123", ""},
		{"{}", ""},
		{"", ""},
	}
	for _, tt := range tests {
		t.Run(tt.input, func(t *testing.T) {
			got := NormalizeUUID(tt.input)
			if got != tt.expected {
				t.Errorf("NormalizeUUID(%q) = %q, want %q", tt.input, got, tt.expected)
			}
		})
	}
}

func TestLooksLikeUUID(t *testing.T) {
	tests := []struct {
		input string
		want  bool
	}{
		{"{550e8400-e29b-41d4-a716-446655440000}", true},
		{"550e8400-e29b-41d4-a716-446655440000", true},
		{" 550e8400-e29b-41d4-a716-446655440000 ", true}, // trimmed
		{"{abc-123}", false},                             // not canonical UUID
		{"abc-123", false},                               // not canonical UUID
		{"{550e8400-e29b-41d4-a716-446655440000", false}, // half-brace (opening only)
		{"550e8400-e29b-41d4-a716-446655440000}", false}, // half-brace (closing only)
		{"cafe", false},                                  // hex-only username
		{"dead", false},                                  // hex-only username
		{"alice", false},
		{"bob_smith", false},
		{"user.name", false},
		{"", false},
	}
	for _, tt := range tests {
		t.Run(tt.input, func(t *testing.T) {
			got := LooksLikeUUID(tt.input)
			if got != tt.want {
				t.Errorf("LooksLikeUUID(%q) = %v, want %v", tt.input, got, tt.want)
			}
		})
	}
}

func TestLooksLikeAccountID(t *testing.T) {
	tests := []struct {
		input string
		want  bool
	}{
		{"557058:12345678-1234-1234-1234-123456789abc", true},
		{" 557058:12345678-1234-1234-1234-123456789abc ", true}, // trimmed
		{"712020:abcdef01-2345-6789-abcd-ef0123456789", true},
		{"alice", false},
		{"{550e8400-e29b-41d4-a716-446655440000}", false}, // UUID, not account ID
		{"550e8400-e29b-41d4-a716-446655440000", false},   // bare UUID
		{"bob_smith", false},
		{"user.name", false},
		{"", false},
		{":", false},
		{"abc:12345678-1234-1234-1234-123456789abc", false}, // non-numeric prefix
	}
	for _, tt := range tests {
		t.Run(tt.input, func(t *testing.T) {
			got := LooksLikeAccountID(tt.input)
			if got != tt.want {
				t.Errorf("LooksLikeAccountID(%q) = %v, want %v", tt.input, got, tt.want)
			}
		})
	}
}

func newTestClient(t *testing.T, handler http.Handler) *Client {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)

	client, err := New(Options{
		BaseURL: server.URL,
		Retry:   httpx.RetryPolicy{MaxAttempts: 1},
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return client
}

func newTestClientWithBasePath(t *testing.T, basePath string, handler http.Handler) *Client {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)

	client, err := New(Options{
		BaseURL: server.URL + basePath,
		Retry:   httpx.RetryPolicy{MaxAttempts: 1},
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return client
}

func TestNewDefaultsBaseURL(t *testing.T) {
	client, err := New(Options{})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if client == nil {
		t.Fatal("expected client to be created")
	}
}

func TestListRepositoriesPaginates(t *testing.T) {
	var hits int32
	var serverURL string

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		count := atomic.AddInt32(&hits, 1)
		w.Header().Set("Content-Type", "application/json")

		switch count {
		case 1:
			_ = json.NewEncoder(w).Encode(repositoryListPage{
				Values: []Repository{{Slug: "repo1"}, {Slug: "repo2"}},
				Next:   serverURL + "/repositories/ws?pagelen=20&page=2",
			})
		case 2:
			_ = json.NewEncoder(w).Encode(repositoryListPage{
				Values: []Repository{{Slug: "repo3"}},
			})
		default:
			t.Fatalf("unexpected request %d", count)
		}
	}))
	serverURL = server.URL
	t.Cleanup(server.Close)

	client, err := New(Options{BaseURL: server.URL})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	repos, err := client.ListRepositories(context.Background(), "ws", 0)
	if err != nil {
		t.Fatalf("ListRepositories: %v", err)
	}
	if len(repos) != 3 {
		t.Fatalf("expected 3 repos, got %d", len(repos))
	}
	if hits != 2 {
		t.Fatalf("expected 2 requests, got %d", hits)
	}
}

func TestListRepositoriesPageReturnsOpaqueContinuation(t *testing.T) {
	var hits int32
	var serverURL string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		count := atomic.AddInt32(&hits, 1)
		w.Header().Set("Content-Type", "application/json")
		switch count {
		case 1:
			if r.URL.Path != "/repositories/ws" || r.URL.Query().Get("pagelen") != "2" {
				t.Fatalf("first request = %s?%s", r.URL.Path, r.URL.RawQuery)
			}
			_ = json.NewEncoder(w).Encode(repositoryListPage{
				Values: []Repository{{Slug: "repo1"}, {Slug: "repo2"}},
				Next:   serverURL + "/repositories/ws?pagelen=2&page=2",
			})
		case 2:
			if r.URL.Path != "/repositories/ws" || r.URL.Query().Get("page") != "2" {
				t.Fatalf("second request = %s?%s", r.URL.Path, r.URL.RawQuery)
			}
			_ = json.NewEncoder(w).Encode(repositoryListPage{Values: []Repository{{Slug: "repo3"}}})
		default:
			t.Fatalf("unexpected request %d", count)
		}
	}))
	serverURL = server.URL
	t.Cleanup(server.Close)

	client, err := New(Options{BaseURL: server.URL})
	if err != nil {
		t.Fatal(err)
	}
	first, err := client.ListRepositoriesPage(context.Background(), "ws", 2, "")
	if err != nil {
		t.Fatalf("first ListRepositoriesPage: %v", err)
	}
	if len(first.Values) != 2 || first.Next == "" {
		t.Fatalf("first page = %+v", first)
	}
	second, err := client.ListRepositoriesPage(context.Background(), "ws", 2, first.Next)
	if err != nil {
		t.Fatalf("second ListRepositoriesPage: %v", err)
	}
	if len(second.Values) != 1 || second.Values[0].Slug != "repo3" || second.Next != "" {
		t.Fatalf("second page = %+v", second)
	}
}

func TestListRepositoriesPageRejectsWrongEndpoint(t *testing.T) {
	client := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Fatal("unexpected request")
	}))
	if _, err := client.ListRepositoriesPage(context.Background(), "ws", 2, "/2.0/user?page=2"); err == nil || !strings.Contains(err.Error(), "does not target") {
		t.Fatalf("error = %v, want wrong-endpoint rejection", err)
	}
}

func TestListRepositoriesRespectsLimit(t *testing.T) {
	var hits int32
	var serverURL string

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&hits, 1)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(repositoryListPage{
			Values: []Repository{{Slug: "repo1"}, {Slug: "repo2"}, {Slug: "repo3"}},
			Next:   serverURL + "/repositories/ws?pagelen=20&page=2",
		})
	}))
	serverURL = server.URL
	t.Cleanup(server.Close)

	client, err := New(Options{BaseURL: server.URL})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	repos, err := client.ListRepositories(context.Background(), "ws", 2)
	if err != nil {
		t.Fatalf("ListRepositories: %v", err)
	}
	if len(repos) != 2 {
		t.Fatalf("expected 2 repos, got %d", len(repos))
	}
	if hits != 1 {
		t.Fatalf("expected 1 request, got %d", hits)
	}
}

func TestListRepositoriesRequiresWorkspace(t *testing.T) {
	client := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	_, err := client.ListRepositories(context.Background(), "", 10)
	if err == nil {
		t.Fatal("expected error for empty workspace")
	}
}

func TestGetRepository(t *testing.T) {
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.Contains(r.URL.Path, "/repositories/ws/my-repo") {
			t.Errorf("unexpected path: %s", r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(Repository{Slug: "my-repo", Name: "My Repo"})
	})

	client := newTestClient(t, handler)
	repo, err := client.GetRepository(context.Background(), "ws", "my-repo")
	if err != nil {
		t.Fatalf("GetRepository: %v", err)
	}
	if repo.Slug != "my-repo" {
		t.Fatalf("expected my-repo, got %q", repo.Slug)
	}
}

func TestGetRepositoryRequiresParams(t *testing.T) {
	client := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	_, err := client.GetRepository(context.Background(), "", "repo")
	if err == nil {
		t.Fatal("expected error for empty workspace")
	}
	_, err = client.GetRepository(context.Background(), "ws", "")
	if err == nil {
		t.Fatal("expected error for empty repo slug")
	}
}

func TestCreateRepository(t *testing.T) {
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			t.Errorf("expected POST, got %s", r.Method)
		}
		if !strings.Contains(r.URL.Path, "/repositories/ws/new-repo") {
			t.Errorf("unexpected path: %s", r.URL.Path)
		}

		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		if body["scm"] != "git" {
			t.Errorf("expected scm=git, got %v", body["scm"])
		}
		if body["is_private"] != true {
			t.Errorf("expected is_private=true, got %v", body["is_private"])
		}

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(Repository{Slug: "new-repo", Name: "New Repo"})
	})

	client := newTestClient(t, handler)
	repo, err := client.CreateRepository(context.Background(), "ws", CreateRepositoryInput{
		Slug:      "new-repo",
		IsPrivate: true,
	})
	if err != nil {
		t.Fatalf("CreateRepository: %v", err)
	}
	if repo.Slug != "new-repo" {
		t.Fatalf("expected new-repo, got %q", repo.Slug)
	}
}

func TestCreateRepositoryValidation(t *testing.T) {
	client := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	_, err := client.CreateRepository(context.Background(), "", CreateRepositoryInput{Slug: "repo"})
	if err == nil {
		t.Fatal("expected error for empty workspace")
	}
	_, err = client.CreateRepository(context.Background(), "ws", CreateRepositoryInput{})
	if err == nil {
		t.Fatal("expected error for empty slug")
	}
}

func TestTriggerPipeline(t *testing.T) {
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			t.Errorf("expected POST, got %s", r.Method)
		}

		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)

		target := body["target"].(map[string]any)
		if target["ref_name"] != "main" {
			t.Errorf("expected ref_name=main, got %v", target["ref_name"])
		}
		if _, ok := target["selector"]; ok {
			t.Errorf("expected selector to be omitted, got %v", target["selector"])
		}

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(Pipeline{UUID: "{abc-123}"})
	})

	client := newTestClient(t, handler)
	pipeline, err := client.TriggerPipeline(context.Background(), "ws", "repo", TriggerPipelineInput{
		Ref: "main",
	})
	if err != nil {
		t.Fatalf("TriggerPipeline: %v", err)
	}
	if pipeline.UUID != "{abc-123}" {
		t.Fatalf("expected UUID {abc-123}, got %q", pipeline.UUID)
	}
}

func TestTriggerPipelineWithSelector(t *testing.T) {
	tests := []struct {
		name        string
		selector    PipelineSelector
		wantPattern string
		hasPattern  bool
	}{
		{
			name:        "custom pipeline",
			selector:    PipelineSelector{Type: "custom", Pattern: "deploy-to-production"},
			wantPattern: "deploy-to-production",
			hasPattern:  true,
		},
		{
			name:        "branch pattern",
			selector:    PipelineSelector{Type: "branches", Pattern: "feature/*"},
			wantPattern: "feature/*",
			hasPattern:  true,
		},
		{
			name:        "pull request pattern",
			selector:    PipelineSelector{Type: "pull-requests", Pattern: "**"},
			wantPattern: "**",
			hasPattern:  true,
		},
		{
			name:        "custom name preserves spaces",
			selector:    PipelineSelector{Type: "custom", Pattern: " Deploy to production "},
			wantPattern: " Deploy to production ",
			hasPattern:  true,
		},
		{
			name:       "default pipeline",
			selector:   PipelineSelector{Type: "default"},
			hasPattern: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var body struct {
				Target struct {
					Type     string            `json:"type"`
					RefType  string            `json:"ref_type"`
					RefName  string            `json:"ref_name"`
					Selector map[string]string `json:"selector"`
				} `json:"target"`
			}
			handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodPost {
					t.Errorf("method = %s, want POST", r.Method)
				}
				if r.URL.Path != "/repositories/ws/repo/pipelines/" {
					t.Errorf("path = %q, want pipeline endpoint", r.URL.Path)
				}
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Errorf("decode request: %v", err)
				}
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(Pipeline{UUID: "{abc}"})
			})

			client := newTestClient(t, handler)
			_, err := client.TriggerPipeline(context.Background(), "ws", "repo", TriggerPipelineInput{
				Ref:      "master",
				Selector: &tt.selector,
			})
			if err != nil {
				t.Fatalf("TriggerPipeline: %v", err)
			}
			if body.Target.Type != "pipeline_ref_target" || body.Target.RefType != "branch" || body.Target.RefName != "master" {
				t.Errorf("unexpected target: %+v", body.Target)
			}
			if got := body.Target.Selector["type"]; got != tt.selector.Type {
				t.Errorf("selector type = %q, want %q", got, tt.selector.Type)
			}
			gotPattern, hasPattern := body.Target.Selector["pattern"]
			if hasPattern != tt.hasPattern {
				t.Errorf("selector pattern presence = %v, want %v", hasPattern, tt.hasPattern)
			}
			if gotPattern != tt.wantPattern {
				t.Errorf("selector pattern = %q, want %q", gotPattern, tt.wantPattern)
			}
		})
	}
}

func TestTriggerPipelineWithSelectorAndVariables(t *testing.T) {
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)

		vars, ok := body["variables"].([]any)
		if !ok || len(vars) == 0 {
			t.Fatal("expected variables in body")
		}
		target := body["target"].(map[string]any)
		selector := target["selector"].(map[string]any)
		if selector["type"] != "custom" || selector["pattern"] != "deploy" {
			t.Errorf("unexpected selector: %v", selector)
		}

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(Pipeline{UUID: "{abc}"})
	})

	client := newTestClient(t, handler)
	_, err := client.TriggerPipeline(context.Background(), "ws", "repo", TriggerPipelineInput{
		Ref:       "main",
		Selector:  &PipelineSelector{Type: "custom", Pattern: "deploy"},
		Variables: map[string]string{"ENV": "prod"},
	})
	if err != nil {
		t.Fatalf("TriggerPipeline: %v", err)
	}
}

func TestTriggerPipelineValidation(t *testing.T) {
	client := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	_, err := client.TriggerPipeline(context.Background(), "", "repo", TriggerPipelineInput{Ref: "main"})
	if err == nil {
		t.Fatal("expected error for empty workspace")
	}
	_, err = client.TriggerPipeline(context.Background(), "ws", "repo", TriggerPipelineInput{})
	if err == nil {
		t.Fatal("expected error for empty ref")
	}
}

func TestTriggerPipelineSelectorValidation(t *testing.T) {
	tests := []struct {
		name     string
		selector PipelineSelector
		wantErr  string
	}{
		{"empty type", PipelineSelector{Pattern: "deploy"}, "pipeline selector type is required"},
		{"blank type", PipelineSelector{Type: "  ", Pattern: "deploy"}, "pipeline selector type is required"},
		{"missing pattern", PipelineSelector{Type: "custom"}, `pipeline selector pattern is required for type "custom"`},
		{"blank pattern", PipelineSelector{Type: "custom", Pattern: "  "}, `pipeline selector pattern is required for type "custom"`},
		{"default with pattern", PipelineSelector{Type: "default", Pattern: "main"}, "pipeline selector pattern must be omitted for type default"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			called := false
			client := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				called = true
			}))
			_, err := client.TriggerPipeline(context.Background(), "ws", "repo", TriggerPipelineInput{
				Ref:      "main",
				Selector: &tt.selector,
			})
			if err == nil || err.Error() != tt.wantErr {
				t.Fatalf("TriggerPipeline error = %v, want %q", err, tt.wantErr)
			}
			if called {
				t.Fatal("request was sent for invalid selector")
			}
		})
	}
}

func TestGetPipelineNormalizesUUID(t *testing.T) {
	const pipelineUUID = "{550e8400-e29b-41d4-a716-446655440000}"

	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.Contains(r.URL.Path, pipelineUUID) {
			t.Errorf("expected normalized UUID in path, got: %s", r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(Pipeline{UUID: pipelineUUID})
	})

	client := newTestClient(t, handler)
	pipeline, err := client.GetPipeline(context.Background(), "ws", "repo", "550e8400-e29b-41d4-a716-446655440000")
	if err != nil {
		t.Fatalf("GetPipeline: %v", err)
	}
	if pipeline.UUID != pipelineUUID {
		t.Fatalf("expected UUID preserved in response, got %q", pipeline.UUID)
	}
}

func TestListPipelineStepsNormalizesUUID(t *testing.T) {
	const pipelineUUID = "{550e8400-e29b-41d4-a716-446655440000}"

	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.Contains(r.URL.Path, pipelineUUID) {
			t.Errorf("expected normalized UUID in path, got: %s", r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"values": []map[string]any{
				{"uuid": "{123e4567-e89b-12d3-a456-426614174000}", "name": "Build"},
			},
		})
	})

	client := newTestClient(t, handler)
	steps, err := client.ListPipelineSteps(context.Background(), "ws", "repo", "550e8400-e29b-41d4-a716-446655440000")
	if err != nil {
		t.Fatalf("ListPipelineSteps: %v", err)
	}
	if len(steps) != 1 || steps[0].Name != "Build" {
		t.Fatalf("unexpected steps: %+v", steps)
	}
}

func TestListPipelineStepsPaginates(t *testing.T) {
	const pipelineUUID = "{550e8400-e29b-41d4-a716-446655440000}"
	var hits int32
	var serverURL string

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		count := atomic.AddInt32(&hits, 1)
		if !strings.Contains(r.URL.Path, pipelineUUID) {
			t.Fatalf("expected normalized pipeline UUID in path, got %s", r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")

		switch count {
		case 1:
			if r.URL.Query().Get("pagelen") != "100" {
				t.Fatalf("expected pagelen=100 on first request, got %q", r.URL.Query().Get("pagelen"))
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"values": []map[string]any{
					{"uuid": "{11111111-1111-4111-8111-111111111111}", "name": "Build"},
				},
				"next": serverURL + "/repositories/work/repo/pipelines/%7B550e8400-e29b-41d4-a716-446655440000%7D/steps/?pagelen=100&page=2",
			})
		case 2:
			if r.URL.Query().Get("page") != "2" {
				t.Fatalf("expected page=2 on second request, got %q", r.URL.Query().Get("page"))
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"values": []map[string]any{
					{"uuid": "{22222222-2222-4222-8222-222222222222}", "name": "Deploy"},
				},
			})
		default:
			t.Fatalf("unexpected extra request %d", count)
		}
	}))
	serverURL = server.URL
	t.Cleanup(server.Close)

	client, err := New(Options{BaseURL: server.URL})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	steps, err := client.ListPipelineSteps(context.Background(), "work", "repo", pipelineUUID)
	if err != nil {
		t.Fatalf("ListPipelineSteps: %v", err)
	}
	if len(steps) != 2 {
		t.Fatalf("expected 2 steps, got %d", len(steps))
	}
	if steps[0].Name != "Build" || steps[1].Name != "Deploy" {
		t.Fatalf("unexpected steps: %+v", steps)
	}
	if hits != 2 {
		t.Fatalf("expected 2 requests, got %d", hits)
	}
}

func TestListPipelineStepsRejectsInvalidNextURL(t *testing.T) {
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"values": []map[string]any{
				{"uuid": "{11111111-1111-4111-8111-111111111111}", "name": "Build"},
			},
			"next": "%",
		})
	})

	client := newTestClient(t, handler)
	_, err := client.ListPipelineSteps(context.Background(), "work", "repo", "{550e8400-e29b-41d4-a716-446655440000}")
	if err == nil {
		t.Fatal("expected invalid next URL error")
	}
	if !strings.Contains(err.Error(), "parse pipeline steps next URL") {
		t.Fatalf("error = %q, want pipeline steps next URL context", err)
	}
}

func TestGetPipelineLogsNormalizesUUIDs(t *testing.T) {
	const pipelineUUID = "{550e8400-e29b-41d4-a716-446655440000}"
	const stepUUID = "{123e4567-e89b-12d3-a456-426614174000}"

	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.Contains(r.URL.Path, pipelineUUID) {
			t.Errorf("expected normalized pipeline UUID in path, got: %s", r.URL.Path)
		}
		if !strings.Contains(r.URL.Path, stepUUID) {
			t.Errorf("expected normalized step UUID in path, got: %s", r.URL.Path)
		}
		w.Header().Set("Content-Type", "text/plain")
		_, _ = w.Write([]byte("build output here"))
	})

	client := newTestClient(t, handler)
	logs, err := client.GetPipelineLogs(context.Background(), "ws", "repo", "550e8400-e29b-41d4-a716-446655440000", "123e4567-e89b-12d3-a456-426614174000")
	if err != nil {
		t.Fatalf("GetPipelineLogs: %v", err)
	}
	if string(logs) != "build output here" {
		t.Fatalf("expected log content, got %q", string(logs))
	}
}

func TestPipelineEndpointsRejectInvalidUUIDs(t *testing.T) {
	client := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Fatalf("unexpected HTTP request to %s", r.URL.Path)
	}))

	tests := []struct {
		name string
		call func() error
		want string
	}{
		{
			name: "get pipeline",
			call: func() error {
				_, err := client.GetPipeline(context.Background(), "ws", "repo", "not-a-uuid")
				return err
			},
			want: "pipeline UUID must be a canonical UUID",
		},
		{
			name: "list pipeline steps",
			call: func() error {
				_, err := client.ListPipelineSteps(context.Background(), "ws", "repo", "not-a-uuid")
				return err
			},
			want: "pipeline UUID must be a canonical UUID",
		},
		{
			name: "get pipeline logs rejects pipeline UUID",
			call: func() error {
				_, err := client.GetPipelineLogs(context.Background(), "ws", "repo", "not-a-uuid", "123e4567-e89b-12d3-a456-426614174000")
				return err
			},
			want: "pipeline UUID must be a canonical UUID",
		},
		{
			name: "get pipeline logs rejects step UUID",
			call: func() error {
				_, err := client.GetPipelineLogs(context.Background(), "ws", "repo", "550e8400-e29b-41d4-a716-446655440000", "not-a-uuid")
				return err
			},
			want: "step UUID must be a canonical UUID",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.call()
			if err == nil {
				t.Fatal("expected error")
			}
			if !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("error = %q, want substring %q", err, tt.want)
			}
		})
	}
}

func TestCurrentUser(t *testing.T) {
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/user" {
			t.Errorf("unexpected path: %s", r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(User{Username: "admin", Display: "Admin User"})
	})

	client := newTestClient(t, handler)
	user, err := client.CurrentUser(context.Background())
	if err != nil {
		t.Fatalf("CurrentUser: %v", err)
	}
	if user.Username != "admin" {
		t.Fatalf("expected admin, got %q", user.Username)
	}
}

func TestCurrentUserPreservesVersionedBasePath(t *testing.T) {
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/2.0/user" {
			t.Errorf("unexpected path: %s", r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(User{Username: "admin", Display: "Admin User"})
	})

	client := newTestClientWithBasePath(t, "/2.0", handler)
	user, err := client.CurrentUser(context.Background())
	if err != nil {
		t.Fatalf("CurrentUser: %v", err)
	}
	if user.Username != "admin" {
		t.Fatalf("expected admin, got %q", user.Username)
	}
}

func TestPingPreservesVersionedBasePath(t *testing.T) {
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/2.0/user" {
			t.Errorf("unexpected path: %s", r.URL.Path)
		}
		w.WriteHeader(http.StatusOK)
	})

	client := newTestClientWithBasePath(t, "/2.0", handler)
	if err := client.Ping(context.Background()); err != nil {
		t.Fatalf("Ping: %v", err)
	}
}

func TestNewWithExplicitAuthMethod(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth := r.Header.Get("Authorization")
		if !strings.HasPrefix(auth, "Bearer ") {
			t.Errorf("Authorization = %q, want Bearer prefix", auth)
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	client, err := New(Options{
		BaseURL:    server.URL,
		Token:      "my-token",
		AuthMethod: "bearer",
		Retry:      httpx.RetryPolicy{MaxAttempts: 1},
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	req, _ := client.HTTP().NewRequest(context.Background(), "GET", "/test", nil)
	_ = client.HTTP().Do(req, nil)
}

func TestNewWithTokenRefresherImpliesBearer(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth := r.Header.Get("Authorization")
		if !strings.HasPrefix(auth, "Bearer ") {
			t.Errorf("Authorization = %q, want Bearer prefix", auth)
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	client, err := New(Options{
		BaseURL: server.URL,
		Token:   "oauth-token",
		Retry:   httpx.RetryPolicy{MaxAttempts: 1},
		TokenRefresher: func(ctx context.Context) (string, error) {
			return "refreshed", nil
		},
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	req, _ := client.HTTP().NewRequest(context.Background(), "GET", "/test", nil)
	_ = client.HTTP().Do(req, nil)
}

func TestNewExplicitAuthMethodOverridesRefresherDefault(t *testing.T) {
	// When AuthMethod is explicitly set, it should be used even if TokenRefresher is set.
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth := r.Header.Get("Authorization")
		if !strings.HasPrefix(auth, "Bearer ") {
			t.Errorf("Authorization = %q, want Bearer prefix", auth)
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	client, err := New(Options{
		BaseURL:    server.URL,
		Token:      "tok",
		AuthMethod: "bearer",
		Retry:      httpx.RetryPolicy{MaxAttempts: 1},
		TokenRefresher: func(ctx context.Context) (string, error) {
			return "refreshed", nil
		},
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	req, _ := client.HTTP().NewRequest(context.Background(), "GET", "/test", nil)
	_ = client.HTTP().Do(req, nil)
}

func TestNewWithoutAuthMethodDefaultsToBasic(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, pass, ok := r.BasicAuth()
		if !ok {
			t.Error("expected basic auth")
		}
		if user != "user@example.com" || pass != "app-password" {
			t.Errorf("basic auth = (%q, %q)", user, pass)
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	client, err := New(Options{
		BaseURL:  server.URL,
		Username: "user@example.com",
		Token:    "app-password",
		Retry:    httpx.RetryPolicy{MaxAttempts: 1},
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	req, _ := client.HTTP().NewRequest(context.Background(), "GET", "/test", nil)
	_ = client.HTTP().Do(req, nil)
}

func TestListPipelinesRequiresParams(t *testing.T) {
	client := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	_, err := client.ListPipelines(context.Background(), "", "repo", 0)
	if err == nil {
		t.Fatal("expected error for empty workspace")
	}
	_, err = client.ListPipelines(context.Background(), "ws", "", 0)
	if err == nil {
		t.Fatal("expected error for empty repo slug")
	}
}

// A limit of 0 or above the page maximum used to select pages of 20 or 30, so
// asking for more items took more requests per item.
func TestListsRequestTheLargestPageForLargeLimits(t *testing.T) {
	const total = 250
	ctx := context.Background()
	repos := func(c *Client, limit int) (int, error) {
		got, err := c.ListRepositories(ctx, "ws", limit)
		return len(got), err
	}
	pipelines := func(c *Client, limit int) (int, error) {
		got, err := c.ListPipelines(ctx, "ws", "repo", limit)
		return len(got), err
	}
	branches := func(c *Client, limit int) (int, error) {
		got, err := c.ListBranches(ctx, "ws", "repo", BranchListOptions{Limit: limit})
		return len(got), err
	}
	issues := func(c *Client, limit int) (int, error) {
		got, err := c.ListIssues(ctx, "ws", "repo", IssueListOptions{Limit: limit})
		return len(got), err
	}
	issueComments := func(c *Client, limit int) (int, error) {
		got, err := c.ListIssueComments(ctx, "ws", "repo", 1, limit)
		return len(got), err
	}
	repoPRs := func(c *Client, limit int) (int, error) {
		got, err := c.ListPullRequests(ctx, "ws", "repo", PullRequestListOptions{Limit: limit})
		return len(got), err
	}
	workspacePRs := func(c *Client, limit int) (int, error) {
		got, err := c.ListWorkspacePullRequests(ctx, "ws", "alice", WorkspacePullRequestsOptions{Limit: limit})
		return len(got), err
	}
	statuses := func(c *Client, _ int) (int, error) {
		got, err := c.CommitStatuses(ctx, "ws", "repo", "abc")
		return len(got), err
	}

	tests := []struct {
		name         string
		list         func(*Client, int) (int, error)
		limit        int
		wantItems    int
		wantRequests int
	}{
		{"repositories all", repos, 0, total, 3},
		{"repositories 101", repos, 101, 101, 2},
		{"pipelines all", pipelines, 0, total, 3},
		{"pipelines 101", pipelines, 101, 101, 2},
		{"branches all", branches, 0, total, 3},
		{"branches 101", branches, 101, 101, 2},
		{"issues all", issues, 0, total, 3},
		{"issues 101", issues, 101, 101, 2},
		{"issue comments all", issueComments, 0, total, 3},
		{"issue comments 101", issueComments, 101, 101, 2},
		{"commit statuses", statuses, 0, total, 3},
		// Pull request lists never ask for more than 50 per page.
		{"pull requests all", repoPRs, 0, total, 5},
		{"pull requests 100", repoPRs, 100, 100, 2},
		{"workspace pull requests all", workspacePRs, 0, total, 5},
		{"workspace pull requests 100", workspacePRs, 100, 100, 2},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			requests := 0
			client := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests++
				query := r.URL.Query()
				pageLen, page := 10, 1
				if raw := query.Get("pagelen"); raw != "" {
					pageLen, _ = strconv.Atoi(raw)
				}
				if raw := query.Get("page"); raw != "" {
					page, _ = strconv.Atoi(raw)
				}
				count := min(pageLen, total-(page-1)*pageLen)
				body := map[string]any{"values": make([]struct{}, count)}
				if page*pageLen < total {
					query.Set("page", strconv.Itoa(page+1))
					body["next"] = "http://" + r.Host + r.URL.Path + "?" + query.Encode()
				}
				_ = json.NewEncoder(w).Encode(body)
			}))

			items, err := tt.list(client, tt.limit)
			if err != nil {
				t.Fatal(err)
			}
			if items != tt.wantItems || requests != tt.wantRequests {
				t.Fatalf("limit %d: %d items in %d requests, want %d items in %d requests", tt.limit, items, requests, tt.wantItems, tt.wantRequests)
			}
		})
	}
}
