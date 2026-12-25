package perms_test

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/avivsinai/bitbucket-cli/internal/config"
	"github.com/avivsinai/bitbucket-cli/pkg/cmd/perms"
	"github.com/avivsinai/bitbucket-cli/pkg/cmdutil"
	"github.com/avivsinai/bitbucket-cli/pkg/iostreams"
)

func TestGrantAndRevokeRequests(t *testing.T) {
	tests := []struct {
		name string
		args []string
		want string
	}{
		{
			"project grant",
			[]string{"project", "grant", "--project", "PROJ", "--user", "j doe", "--perm", "project_write"},
			"PUT /rest/api/1.0/projects/PROJ/permissions/users?name=j+doe&permission=PROJECT_WRITE",
		},
		{
			"project revoke",
			[]string{"project", "revoke", "--project", "PROJ", "--user", "j doe"},
			"DELETE /rest/api/1.0/projects/PROJ/permissions/users?name=j+doe",
		},
		{
			"repo grant",
			[]string{"repo", "grant", "--project", "PROJ", "--repo", "svc", "--user", "j doe", "--perm", "repo_admin"},
			"PUT /rest/api/1.0/projects/PROJ/repos/svc/permissions/users?name=j+doe&permission=REPO_ADMIN",
		},
		{
			"repo revoke",
			[]string{"repo", "revoke", "--project", "PROJ", "--repo", "svc", "--user", "j doe"},
			"DELETE /rest/api/1.0/projects/PROJ/repos/svc/permissions/users?name=j+doe",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var got []string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				got = append(got, r.Method+" "+r.URL.RequestURI())
				w.WriteHeader(http.StatusNoContent)
			}))
			t.Cleanup(srv.Close)
			cmd := perms.NewCommand(&cmdutil.Factory{
				IOStreams: &iostreams.IOStreams{Out: &bytes.Buffer{}, ErrOut: &bytes.Buffer{}},
				Config: func() (*config.Config, error) {
					return &config.Config{
						ActiveContext: "test",
						Contexts:      map[string]*config.Context{"test": {Host: "mock"}},
						Hosts:         map[string]*config.Host{"mock": {Kind: "dc", BaseURL: srv.URL, Username: "admin", Token: "token"}},
					}, nil
				},
			})
			cmd.SilenceErrors = true
			cmd.SilenceUsage = true
			cmd.SetArgs(tt.args)

			if err := cmd.ExecuteContext(context.Background()); err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(got, []string{tt.want}) {
				t.Fatalf("requests = %q, want %q", got, tt.want)
			}
		})
	}
}
