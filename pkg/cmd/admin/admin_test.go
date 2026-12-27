package admin_test

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/avivsinai/bitbucket-cli/internal/config"
	"github.com/avivsinai/bitbucket-cli/pkg/cmd/admin"
	"github.com/avivsinai/bitbucket-cli/pkg/cmdutil"
	"github.com/avivsinai/bitbucket-cli/pkg/iostreams"
)

func runAdmin(t *testing.T, url string, args ...string) (string, error) {
	t.Helper()
	stdout := &bytes.Buffer{}
	cmd := admin.NewCmdAdmin(&cmdutil.Factory{
		IOStreams: &iostreams.IOStreams{Out: stdout, ErrOut: &bytes.Buffer{}},
		Config: func() (*config.Config, error) {
			return &config.Config{
				ActiveContext: "test",
				Contexts:      map[string]*config.Context{"test": {Host: "mock"}},
				Hosts:         map[string]*config.Host{"mock": {Kind: "dc", BaseURL: url, Username: "admin", Token: "token"}},
			}, nil
		},
	})
	cmd.SilenceErrors = true
	cmd.SilenceUsage = true
	cmd.SetArgs(args)
	err := cmd.ExecuteContext(context.Background())
	return stdout.String(), err
}

func TestLoggingGetReadsTheRootLogger(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/rest/api/1.0/logs/rootLogger" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"logLevel":"WARN"}`))
	}))
	t.Cleanup(srv.Close)

	out, err := runAdmin(t, srv.URL, "logging", "get")
	if err != nil || out != "Level: WARN\n" {
		t.Fatalf("out = %q, err = %v, want level WARN", out, err)
	}
}

func TestLoggingSetChangesTheRootLogger(t *testing.T) {
	tests := []struct {
		name    string
		args    []string
		want    string // request; empty = the command must fail without a request
		wantErr string
	}{
		{"level", []string{"--level", "warn"}, "PUT /rest/api/1.0/logs/rootLogger/WARN", ""},
		{"async", []string{"--level", "WARN", "--async"}, "", "--async is not supported"},
		{"nothing", nil, "", "--level is required"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var got string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				got = r.Method + " " + r.URL.Path
				w.WriteHeader(http.StatusNoContent)
			}))
			t.Cleanup(srv.Close)

			_, err := runAdmin(t, srv.URL, append([]string{"logging", "set"}, tt.args...)...)
			if got != tt.want {
				t.Errorf("request = %q, want %q", got, tt.want)
			}
			if tt.wantErr == "" && err != nil || tt.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tt.wantErr)) {
				t.Errorf("err = %v, want %q", err, tt.wantErr)
			}
		})
	}
}
