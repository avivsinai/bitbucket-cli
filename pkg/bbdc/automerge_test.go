package bbdc_test

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/avivsinai/bitbucket-cli/pkg/bbdc"
)

func TestGetAutoMergeReadsDataCenterRequest(t *testing.T) {
	client := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"autoSubject":false,"createdDate":1797005443922,"fromHash":"7792798124a1","message":"Pull request #88: feat","strategyId":"squash","toRefId":"refs/heads/master"}`))
	}))

	got, err := client.GetAutoMerge(context.Background(), "PROJ", "repo", 88)
	if err != nil {
		t.Fatalf("GetAutoMerge: %v", err)
	}
	if !got.Enabled || got.StrategyID != "squash" || got.CommitMessage != "Pull request #88: feat" {
		t.Fatalf("got %+v, want enabled with strategy and message", got)
	}
	out, err := json.Marshal(got)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if strings.Contains(string(out), "closeSourceBranch") {
		t.Fatalf("json = %s, want no closeSourceBranch", out)
	}
}

func TestGetAutoMergeNotRequested(t *testing.T) {
	client := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/auto-merge") {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":87,"state":"OPEN"}`))
	}))

	got, err := client.GetAutoMerge(context.Background(), "PROJ", "repo", 87)
	if err != nil {
		t.Fatalf("GetAutoMerge: %v", err)
	}
	if got.Enabled {
		t.Fatalf("got %+v, want disabled", got)
	}
}

func TestGetAutoMergeMissingPullRequest(t *testing.T) {
	client := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"errors":[{"message":"Pull request 999 does not exist in PROJ/repo."}]}`))
	}))

	if _, err := client.GetAutoMerge(context.Background(), "PROJ", "repo", 999); err == nil {
		t.Fatal("GetAutoMerge: want error for a missing pull request")
	}
}

func TestEnableAutoMergePostsMergeWithAutoMerge(t *testing.T) {
	var body map[string]any
	client := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/pull-requests/99"):
			_, _ = w.Write([]byte(`{"id":99,"version":3,"state":"OPEN"}`))
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/pull-requests/99/merge"):
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Errorf("decode body: %v", err)
			}
			_, _ = w.Write([]byte(`{"id":99,"version":3,"state":"OPEN"}`))
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusInternalServerError)
		}
	}))

	pr, err := client.EnableAutoMerge(context.Background(), "PROJ", "repo", 99, bbdc.AutoMergeSettings{StrategyID: "squash"})
	if err != nil {
		t.Fatalf("EnableAutoMerge: %v", err)
	}
	if body["autoMerge"] != true || body["version"] != float64(3) || body["strategyId"] != "squash" {
		t.Fatalf("body = %v, want autoMerge, version 3 and strategyId", body)
	}
	if _, ok := body["message"]; ok {
		t.Fatalf("body = %v, want no message when none is set", body)
	}
	if pr.State != "OPEN" {
		t.Fatalf("state = %q, want OPEN", pr.State)
	}
}
