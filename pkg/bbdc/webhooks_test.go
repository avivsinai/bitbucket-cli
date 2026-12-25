package bbdc

import (
	"io"
	"net/http"
	"slices"
	"testing"
)

func TestListWebhooksReadsPagesOfOneHundred(t *testing.T) {
	var got []string
	client := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = append(got, r.URL.RawQuery)
		body := `{"values":[{"id":2}],"isLastPage":true}`
		if r.URL.Query().Get("start") == "0" {
			body = `{"values":[{"id":1}],"isLastPage":false,"nextPageStart":100}`
		}
		_, _ = io.WriteString(w, body)
	}))

	hooks, err := client.ListWebhooks(t.Context(), "PROJ", "repo")
	if err != nil {
		t.Fatalf("ListWebhooks: %v", err)
	}
	if len(hooks) != 2 || hooks[0].ID != 1 || hooks[1].ID != 2 {
		t.Errorf("hooks = %+v, want 1 and 2", hooks)
	}
	if want := []string{"limit=100&start=0", "limit=100&start=100"}; !slices.Equal(got, want) {
		t.Errorf("queries = %q, want %q", got, want)
	}
}
