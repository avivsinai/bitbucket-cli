package pr_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestCommentLineRangeDC(t *testing.T) {
	marker := map[string]any{"startLine": 50, "startLineType": "ADDED"}
	span := map[string]any{"srcSpanStart": 48, "srcSpanEnd": 52, "dstSpanStart": 50, "dstSpanEnd": 55}
	anchor := map[string]any{"path": "src/main.go", "line": 55, "lineType": "ADDED", "fileType": "TO", "multilineMarker": marker, "multilineSpan": span}
	var posted map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/rest/api/1.0/application-properties":
			_ = json.NewEncoder(w).Encode(map[string]any{"version": "9.2.1"})
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/pull-requests/42/comments"):
			_ = json.NewDecoder(r.Body).Decode(&posted)
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(map[string]any{"id": 10, "text": "extract this", "anchor": anchor})
		case strings.Contains(r.URL.Path, "/pull-requests/42/activities"):
			_ = json.NewEncoder(w).Encode(map[string]any{
				"isLastPage": true,
				"values": []map[string]any{{
					"action":        "COMMENTED",
					"comment":       map[string]any{"id": 10, "text": "extract this"},
					"commentAnchor": anchor,
				}},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)

	if _, stderr, err := runCLI(t, dcConfig(srv.URL), "pr", "comment", "42", "--text", "extract this",
		"--file", "src/main.go", "--start-line", "50", "--to-line", "55"); err != nil {
		t.Fatalf("comment: %v (stderr=%s)", err, stderr)
	}
	sent, _ := posted["anchor"].(map[string]any)
	sentMarker, _ := sent["multilineMarker"].(map[string]any)
	if sent["line"] != float64(55) || sentMarker["startLine"] != float64(50) || sentMarker["startLineType"] != "ADDED" {
		t.Fatalf("posted anchor = %#v", posted["anchor"])
	}

	stdout, stderr, err := runCLI(t, dcConfig(srv.URL), "pr", "comments", "42", "--details")
	if err != nil {
		t.Fatalf("details: %v (stderr=%s)", err, stderr)
	}
	if !strings.Contains(stdout, "File: src/main.go:50-55") {
		t.Fatalf("missing range in --details output: %s", stdout)
	}

	stdout, stderr, err = runCLI(t, dcConfig(srv.URL), "pr", "comments", "42", "--json")
	if err != nil {
		t.Fatalf("json: %v (stderr=%s)", err, stderr)
	}
	var payload struct {
		Comments []struct {
			Anchor struct {
				Line            int `json:"line"`
				MultilineMarker struct {
					StartLine int `json:"startLine"`
				} `json:"multilineMarker"`
				MultilineSpan struct {
					DstSpanStart int `json:"dstSpanStart"`
				} `json:"multilineSpan"`
			} `json:"anchor"`
		} `json:"comments"`
	}
	if err := json.Unmarshal([]byte(stdout), &payload); err != nil {
		t.Fatalf("decode JSON: %v", err)
	}
	if len(payload.Comments) != 1 || payload.Comments[0].Anchor.MultilineMarker.StartLine != 50 || payload.Comments[0].Anchor.Line != 55 ||
		payload.Comments[0].Anchor.MultilineSpan.DstSpanStart != 50 {
		t.Fatalf("comments = %+v", payload.Comments)
	}
}

func TestCommentLineRangeDCBefore92(t *testing.T) {
	posted := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/rest/api/1.0/application-properties" {
			_ = json.NewEncoder(w).Encode(map[string]any{"version": "8.19.18"})
			return
		}
		posted = posted || r.Method == http.MethodPost
		http.NotFound(w, r)
	}))
	t.Cleanup(srv.Close)

	_, _, err := runCLI(t, dcConfig(srv.URL), "pr", "comment", "42", "--text", "extract this",
		"--file", "src/main.go", "--start-line", "50", "--to-line", "55")
	if err == nil || !strings.Contains(err.Error(), "9.2 or later") || !strings.Contains(err.Error(), "8.19.18") {
		t.Fatalf("err = %v, want Data Center 9.2 version error", err)
	}
	if posted {
		t.Fatal("comment was posted to a server without multi-line support")
	}
}

func TestCommentLineRangeCloud(t *testing.T) {
	inline := map[string]any{"path": "src/main.go", "from": nil, "to": 55, "start_from": nil, "start_to": 50}
	var posted map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if !strings.HasSuffix(r.URL.Path, "/pullrequests/42/comments") {
			http.NotFound(w, r)
			return
		}
		if r.Method == http.MethodPost {
			_ = json.NewDecoder(r.Body).Decode(&posted)
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(map[string]any{"id": 10, "inline": inline})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"values": []map[string]any{{
			"id": 10, "content": map[string]any{"raw": "extract this"}, "inline": inline,
		}}})
	}))
	t.Cleanup(srv.Close)

	if _, stderr, err := runCLI(t, cloudConfig(srv.URL), "pr", "comment", "42", "--text", "extract this",
		"--file", "src/main.go", "--start-line", "50", "--to-line", "55"); err != nil {
		t.Fatalf("comment: %v (stderr=%s)", err, stderr)
	}
	sent, _ := posted["inline"].(map[string]any)
	if sent["to"] != float64(55) || sent["start_to"] != float64(50) {
		t.Fatalf("posted inline = %#v", posted["inline"])
	}
	if _, ok := sent["start_from"]; ok {
		t.Fatalf("posted inline has start_from for a destination-side range: %#v", sent)
	}

	stdout, stderr, err := runCLI(t, cloudConfig(srv.URL), "pr", "comments", "42", "--details")
	if err != nil {
		t.Fatalf("details: %v (stderr=%s)", err, stderr)
	}
	if !strings.Contains(stdout, "File: src/main.go:50-55") {
		t.Fatalf("missing range in --details output: %s", stdout)
	}
}

func TestTaskCreateLineRangeDC(t *testing.T) {
	var posted map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/rest/api/1.0/application-properties":
			_ = json.NewEncoder(w).Encode(map[string]any{"version": "10.0.0"})
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/pull-requests/42/blocker-comments"):
			_ = json.NewDecoder(r.Body).Decode(&posted)
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(map[string]any{"id": 77, "text": "split this", "state": "OPEN", "anchor": posted["anchor"]})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)

	if _, stderr, err := runCLI(t, dcConfig(srv.URL), "pr", "task", "create", "42", "--text", "split this",
		"--file", "src/main.go", "--start-line", "10", "--from-line", "12"); err != nil {
		t.Fatalf("task create: %v (stderr=%s)", err, stderr)
	}
	sent, _ := posted["anchor"].(map[string]any)
	marker, _ := sent["multilineMarker"].(map[string]any)
	if sent["line"] != float64(12) || sent["fileType"] != "FROM" || marker["startLine"] != float64(10) || marker["startLineType"] != "REMOVED" {
		t.Fatalf("posted anchor = %#v", posted["anchor"])
	}
}
