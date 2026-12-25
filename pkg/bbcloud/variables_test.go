package bbcloud

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
)

const (
	testEnvironmentUUID = "{550e8400-e29b-41d4-a716-446655440000}"
	testVariableUUID    = "{123e4567-e89b-12d3-a456-426614174000}"
)

func repositoryScope(t *testing.T) VariableScope {
	t.Helper()
	scope, err := RepositoryVariables("ws", "repo")
	if err != nil {
		t.Fatalf("RepositoryVariables: %v", err)
	}
	return scope
}

func TestVariableScopeValidation(t *testing.T) {
	scope := func(_ VariableScope, err error) error { return err }
	tests := []struct {
		name string
		err  error
		want string
	}{
		{"repository without workspace", scope(RepositoryVariables("", "repo")), "workspace and repository slug are required"},
		{"repository without slug", scope(RepositoryVariables("ws", "")), "workspace and repository slug are required"},
		{"workspace without name", scope(WorkspaceVariables("")), "workspace is required"},
		{"deployment without workspace", scope(DeploymentVariables("", "repo", testEnvironmentUUID)), "workspace and repository slug are required"},
		{"deployment without environment", scope(DeploymentVariables("ws", "repo", "")), "environment UUID is required"},
		{"deployment with malformed environment", scope(DeploymentVariables("ws", "repo", "not-a-uuid")), "environment UUID must be a canonical UUID"},
	}
	for _, tt := range tests {
		if tt.err == nil || !strings.Contains(tt.err.Error(), tt.want) {
			t.Errorf("%s: error = %v, want %q", tt.name, tt.err, tt.want)
		}
	}
}

func TestVariableRequestsUseScopePath(t *testing.T) {
	var requests []string
	client := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests = append(requests, r.Method+" "+r.URL.Path+"?"+r.URL.RawQuery)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte("{}"))
	}))
	workspace, err := WorkspaceVariables("ws")
	if err != nil {
		t.Fatal(err)
	}
	deployment, err := DeploymentVariables("ws", "repo", testEnvironmentUUID)
	if err != nil {
		t.Fatal(err)
	}

	ctx := context.Background()
	for collection, scope := range map[string]VariableScope{
		"/repositories/ws/repo/pipelines_config/variables":                                            repositoryScope(t),
		"/workspaces/ws/pipelines-config/variables":                                                   workspace,
		"/repositories/ws/repo/deployments_config/environments/" + testEnvironmentUUID + "/variables": deployment,
	} {
		requests = nil
		_, listErr := client.ListVariables(ctx, scope, VariableListOptions{Limit: 30})
		_, createErr := client.CreateVariable(ctx, scope, VariableInput{Key: "VAR"})
		_, updateErr := client.UpdateVariable(ctx, scope, testVariableUUID, VariableInput{Key: "VAR"})
		deleteErr := client.DeleteVariable(ctx, scope, testVariableUUID)
		if err := errors.Join(listErr, createErr, updateErr, deleteErr); err != nil {
			t.Fatalf("%s: %v", collection, err)
		}
		want := []string{
			"GET " + collection + "?pagelen=30",
			"POST " + collection + "?",
			"PUT " + collection + "/" + testVariableUUID + "?",
			"DELETE " + collection + "/" + testVariableUUID + "?",
		}
		if !slices.Equal(requests, want) {
			t.Errorf("requests = %q, want %q", requests, want)
		}
	}
}

func TestVariableValidationMakesNoRequest(t *testing.T) {
	client := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
	}))
	ctx := context.Background()
	scope := repositoryScope(t)
	update := func(uuid, key string) error {
		_, err := client.UpdateVariable(ctx, scope, uuid, VariableInput{Key: key})
		return err
	}
	_, createErr := client.CreateVariable(ctx, scope, VariableInput{Value: "value"})
	tests := []struct {
		name string
		err  error
		want string
	}{
		{"create without key", createErr, "variable key is required"},
		{"update without key", update(testVariableUUID, ""), "variable key is required"},
		{"update without UUID", update("", "VAR"), "variable UUID is required"},
		{"update with malformed UUID", update("not-a-uuid", "VAR"), "variable UUID must be a canonical UUID"},
		{"delete without UUID", client.DeleteVariable(ctx, scope, ""), "variable UUID is required"},
		{"delete with malformed UUID", client.DeleteVariable(ctx, scope, "not-a-uuid"), "variable UUID must be a canonical UUID"},
	}
	for _, tt := range tests {
		if tt.err == nil || !strings.Contains(tt.err.Error(), tt.want) {
			t.Errorf("%s: error = %v, want %q", tt.name, tt.err, tt.want)
		}
	}
}

func TestListVariablesPagination(t *testing.T) {
	var requestCount int
	var serverURL string

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requestCount++
		w.Header().Set("Content-Type", "application/json")

		switch requestCount {
		case 1:
			resp := listPage[PipelineVariable]{
				Values: []PipelineVariable{
					{UUID: "{uuid-1}", Key: "VAR1", Value: "value1"},
					{UUID: "{uuid-2}", Key: "VAR2", Value: "value2"},
				},
				Next: serverURL + "/repositories/ws/repo/pipelines_config/variables?page=2",
			}
			_ = json.NewEncoder(w).Encode(resp)
		case 2:
			resp := listPage[PipelineVariable]{
				Values: []PipelineVariable{
					{UUID: "{uuid-3}", Key: "VAR3", Value: "value3"},
				},
			}
			_ = json.NewEncoder(w).Encode(resp)
		default:
			t.Fatalf("unexpected request %d", requestCount)
		}
	}))
	serverURL = server.URL
	t.Cleanup(server.Close)

	client, err := New(Options{BaseURL: server.URL})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	ctx := context.Background()
	variables, err := client.ListVariables(ctx, repositoryScope(t), VariableListOptions{})
	if err != nil {
		t.Fatalf("ListVariables: %v", err)
	}

	if len(variables) != 3 {
		t.Errorf("expected 3 variables, got %d", len(variables))
	}
	if requestCount != 2 {
		t.Errorf("expected 2 requests for pagination, got %d", requestCount)
	}
}

func TestListVariablesRespectsLimit(t *testing.T) {
	var requestCount int
	var serverURL string

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requestCount++
		w.Header().Set("Content-Type", "application/json")

		resp := listPage[PipelineVariable]{
			Values: []PipelineVariable{
				{UUID: "{uuid-1}", Key: "VAR1"},
				{UUID: "{uuid-2}", Key: "VAR2"},
				{UUID: "{uuid-3}", Key: "VAR3"},
			},
			Next: serverURL + "/repositories/ws/repo/pipelines_config/variables?page=2",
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
	variables, err := client.ListVariables(ctx, repositoryScope(t), VariableListOptions{Limit: 2})
	if err != nil {
		t.Fatalf("ListVariables: %v", err)
	}

	if len(variables) != 2 {
		t.Errorf("expected 2 variables (limit), got %d", len(variables))
	}
	if requestCount != 1 {
		t.Errorf("expected 1 request (limit satisfied), got %d", requestCount)
	}
}

func TestCreateVariable(t *testing.T) {
	var capturedBody map[string]any

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" {
			t.Errorf("expected POST, got %s", r.Method)
		}

		_ = json.NewDecoder(r.Body).Decode(&capturedBody)

		w.Header().Set("Content-Type", "application/json")
		resp := PipelineVariable{
			UUID:    "{new-uuid}",
			Key:     capturedBody["key"].(string),
			Secured: capturedBody["secured"].(bool),
		}
		_ = json.NewEncoder(w).Encode(resp)
	}))
	t.Cleanup(server.Close)

	client, err := New(Options{BaseURL: server.URL})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	ctx := context.Background()
	variable, err := client.CreateVariable(ctx, repositoryScope(t), VariableInput{
		Key:     "MY_VAR",
		Value:   "secret",
		Secured: true,
	})
	if err != nil {
		t.Fatalf("CreateVariable: %v", err)
	}

	if variable.Key != "MY_VAR" {
		t.Errorf("expected key MY_VAR, got %s", variable.Key)
	}
	if !variable.Secured {
		t.Error("expected variable to be secured")
	}

	if capturedBody["key"] != "MY_VAR" {
		t.Errorf("expected request body key=MY_VAR, got %v", capturedBody["key"])
	}
	if capturedBody["value"] != "secret" {
		t.Errorf("expected request body value=secret, got %v", capturedBody["value"])
	}
	if capturedBody["secured"] != true {
		t.Errorf("expected request body secured=true, got %v", capturedBody["secured"])
	}
}

func TestListDeploymentEnvironments(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.Contains(r.URL.Path, "/environments") {
			t.Errorf("expected path to contain /environments, got %s", r.URL.Path)
		}

		w.Header().Set("Content-Type", "application/json")
		resp := listPage[DeploymentEnvironment]{
			Values: []DeploymentEnvironment{
				{UUID: "{env-1}", Name: "production", Slug: "production"},
				{UUID: "{env-2}", Name: "staging", Slug: "staging"},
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
	environments, err := client.ListDeploymentEnvironments(ctx, "ws", "repo")
	if err != nil {
		t.Fatalf("ListDeploymentEnvironments: %v", err)
	}

	if len(environments) != 2 {
		t.Errorf("expected 2 environments, got %d", len(environments))
	}
	if environments[0].Name != "production" {
		t.Errorf("expected first environment to be production, got %s", environments[0].Name)
	}
}
