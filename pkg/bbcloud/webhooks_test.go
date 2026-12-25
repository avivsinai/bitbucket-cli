package bbcloud

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

// Without pagelen the server sends 10 webhooks per page.
func TestListWebhooksAsksForLargestPage(t *testing.T) {
	var pageLen string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		pageLen = r.URL.Query().Get("pagelen")
		_, _ = io.WriteString(w, `{"values":[]}`)
	}))
	t.Cleanup(server.Close)

	client, err := New(Options{BaseURL: server.URL})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if _, err := client.ListWebhooks(context.Background(), "ws", "repo"); err != nil {
		t.Fatalf("ListWebhooks: %v", err)
	}
	if pageLen != "100" {
		t.Fatalf("pagelen = %q, want 100", pageLen)
	}
}
