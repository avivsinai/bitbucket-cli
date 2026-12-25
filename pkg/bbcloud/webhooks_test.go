package bbcloud

import (
	"io"
	"net/http"
	"slices"
	"testing"
)

// Without pagelen the server sends 10 webhooks per page.
func TestListWebhooksFollowsNextLinks(t *testing.T) {
	var got []string
	client := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = append(got, r.URL.RequestURI())
		body := `{"values":[{"uuid":"{b}"}]}`
		if r.URL.Query().Get("page") == "" {
			body = `{"values":[{"uuid":"{a}"}],"next":"http://` + r.Host + r.URL.Path + `?page=2"}`
		}
		_, _ = io.WriteString(w, body)
	}))

	hooks, err := client.ListWebhooks(t.Context(), "ws", "repo")
	if err != nil {
		t.Fatalf("ListWebhooks: %v", err)
	}
	if len(hooks) != 2 || hooks[0].UUID != "{a}" || hooks[1].UUID != "{b}" {
		t.Errorf("hooks = %+v, want {a} and {b}", hooks)
	}
	if want := []string{"/repositories/ws/repo/hooks?pagelen=100", "/repositories/ws/repo/hooks?page=2"}; !slices.Equal(got, want) {
		t.Errorf("requests = %q, want %q", got, want)
	}
}
