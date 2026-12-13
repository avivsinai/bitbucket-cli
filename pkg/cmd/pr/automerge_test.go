package pr_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestAutoMergeEnableDataCenter(t *testing.T) {
	tests := []struct {
		name  string
		state string
		want  string
	}{
		{"queued", "OPEN", "✓ Auto-merge enabled for pull request #42"},
		{"merged at once", "MERGED", "✓ Pull request #42 merged at once: its checks already pass"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var body map[string]any
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				switch {
				case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/pull-requests/42"):
					_, _ = w.Write([]byte(`{"id":42,"version":3,"state":"OPEN"}`))
				case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/pull-requests/42/merge"):
					_ = json.NewDecoder(r.Body).Decode(&body)
					_, _ = w.Write([]byte(`{"id":42,"version":4,"state":"` + tt.state + `"}`))
				default:
					http.NotFound(w, r)
				}
			}))
			t.Cleanup(srv.Close)

			stdout, stderr, err := runCLI(t, dcConfig(srv.URL), "pr", "auto-merge", "enable", "42", "--message", "Ship it")
			if err != nil {
				t.Fatalf("auto-merge enable: %v (stderr=%s)", err, stderr)
			}
			if body["autoMerge"] != true || body["message"] != "Ship it" {
				t.Fatalf("body = %v, want autoMerge and message", body)
			}
			if !strings.Contains(stdout, tt.want) {
				t.Fatalf("stdout = %q, want %q", stdout, tt.want)
			}
		})
	}
}
