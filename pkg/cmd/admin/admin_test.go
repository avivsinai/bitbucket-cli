package admin_test

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/avivsinai/bitbucket-cli/internal/config"
	"github.com/avivsinai/bitbucket-cli/pkg/cmd/admin"
	"github.com/avivsinai/bitbucket-cli/pkg/cmdutil"
	"github.com/avivsinai/bitbucket-cli/pkg/iostreams"
)

// Setting one field used to overwrite the other one with its zero value.
func TestLoggingSetSendsOnlyTheGivenFields(t *testing.T) {
	tests := []struct {
		name string
		args []string
		want string // PUT body; empty = the command must fail without a request
	}{
		{"level only", []string{"--level", "warn"}, `{"level":"WARN"}`},
		{"async only", []string{"--async"}, `{"async":true}`},
		{"async off", []string{"--async=false"}, `{"async":false}`},
		{"both", []string{"--level", "DEBUG", "--async"}, `{"level":"DEBUG","async":true}`},
		{"nothing", nil, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var got string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body, _ := io.ReadAll(r.Body)
				got = string(bytes.TrimSpace(body))
			}))
			t.Cleanup(srv.Close)
			cmd := admin.NewCmdAdmin(&cmdutil.Factory{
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
			cmd.SetArgs(append([]string{"logging", "set"}, tt.args...))

			err := cmd.ExecuteContext(context.Background())
			if got != tt.want {
				t.Fatalf("PUT body = %s, want %s", got, tt.want)
			}
			if (err != nil) != (tt.want == "") {
				t.Fatalf("err = %v", err)
			}
		})
	}
}
