package bbdc

import (
	"io"
	"net/http"
	"testing"
)

func TestListBranchRestrictionsReadsAllPages(t *testing.T) {
	client := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body := `{"values":[{"id":1,"type":"read-only"}],"isLastPage":false,"nextPageStart":100}`
		if r.URL.Query().Get("start") == "100" {
			body = `{"values":[{"id":2,"type":"no-deletes"}],"isLastPage":true}`
		}
		_, _ = io.WriteString(w, body)
	}))

	got, err := client.ListBranchRestrictions(t.Context(), "PROJ", "repo")
	if err != nil {
		t.Fatalf("ListBranchRestrictions: %v", err)
	}
	if len(got) != 2 || got[0].ID != 1 || got[1].ID != 2 {
		t.Errorf("restrictions = %+v, want 1 and 2", got)
	}
}
