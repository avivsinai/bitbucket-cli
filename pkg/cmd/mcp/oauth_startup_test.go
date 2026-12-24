package mcp

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/avivsinai/bitbucket-cli/internal/config"
	"github.com/avivsinai/bitbucket-cli/internal/secret"
	"github.com/avivsinai/bitbucket-cli/pkg/cmdutil"
	"github.com/avivsinai/bitbucket-cli/pkg/iostreams"
	"github.com/avivsinai/bitbucket-cli/pkg/oauth"
)

type roundTripper func(*http.Request) (*http.Response, error)

func (f roundTripper) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// The documented recovery from an expired Cloud OAuth token is a server
// restart, but a restart used to load the same expired token from the keyring.
func TestServeCommandRefreshesExpiredCloudOAuthTokenAtStartup(t *testing.T) {
	t.Setenv(secret.EnvToken, "")
	t.Setenv(secret.EnvHost, "")
	t.Setenv("BKT_CONFIG_DIR", t.TempDir())
	t.Setenv("KEYRING_BACKEND", "file")
	t.Setenv("KEYRING_FILE_DIR", t.TempDir())
	t.Setenv("BKT_ALLOW_INSECURE_STORE", "1")
	t.Setenv("BKT_KEYRING_PASSPHRASE", "test-pass")
	t.Setenv("BKT_OAUTH_CLIENT_ID", "fixture-consumer")
	t.Setenv("BKT_OAUTH_CLIENT_SECRET", "fixture-secret") // gitleaks:allow

	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer fresh-access" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_, _ = fmt.Fprint(w, `{"values":[]}`)
	}))
	t.Cleanup(api.Close)

	store, err := secret.Open(secret.WithAllowFileFallback(true))
	if err != nil {
		t.Fatal(err)
	}
	expired := oauth.FromResponse("expired-access", "stored-refresh", -60)
	expired.ClientID = "fixture-consumer"
	blob, err := expired.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Set(secret.TokenKey("cloud"), blob); err != nil {
		t.Fatal(err)
	}

	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	cfg.SetHost("cloud", &config.Host{Kind: "cloud", BaseURL: api.URL, AuthMethod: "oauth", AllowInsecureStore: true})
	cfg.SetContext("team", &config.Context{Host: "cloud", Workspace: "team"})
	if err := cfg.SetActiveContext("team"); err != nil {
		t.Fatal(err)
	}

	// The token exchange is faked; any other destination than the local API fails.
	var refreshes atomic.Int32
	transport := http.DefaultTransport
	http.DefaultTransport = roundTripper(func(r *http.Request) (*http.Response, error) {
		if r.URL.String() == oauth.CloudTokenURL {
			refreshes.Add(1)
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     make(http.Header),
				Body:       io.NopCloser(strings.NewReader(`{"access_token":"fresh-access","refresh_token":"fresh-refresh","expires_in":7200}`)),
				Request:    r,
			}, nil
		}
		if "http://"+r.URL.Host != api.URL {
			return nil, fmt.Errorf("unexpected outbound request to %s", r.URL.Host)
		}
		return transport.RoundTrip(r)
	})
	t.Cleanup(func() { http.DefaultTransport = transport })

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	serverTransport, clientTransport := sdk.NewInMemoryTransports()
	cmd := newServeCmdWithTransport(&cmdutil.Factory{
		AppVersion:     "test",
		ExecutableName: "bkt",
		IOStreams:      &iostreams.IOStreams{Out: &failIfWritten{t: t}, ErrOut: io.Discard},
		Config:         func() (*config.Config, error) { return cfg, nil },
	}, serverTransport)
	cmd.SilenceErrors = true
	cmd.SilenceUsage = true
	cmd.SetArgs([]string{})
	runDone := make(chan error, 1)
	go func() {
		err := cmd.ExecuteContext(ctx)
		cancel() // unblocks the client when startup fails
		runDone <- err
	}()

	session, err := sdk.NewClient(&sdk.Implementation{Name: "test", Version: "0"}, nil).Connect(ctx, clientTransport, nil)
	if err != nil {
		t.Fatalf("connect: %v; serve: %v", err, <-runDone)
	}
	result, err := session.CallTool(ctx, &sdk.CallToolParams{Name: "bkt_list_repositories"})
	if err != nil {
		t.Fatalf("call tool: %v", err)
	}
	if result.IsError {
		t.Errorf("tool call after a start with an expired stored token failed: %s", result.Content[0].(*sdk.TextContent).Text)
	}
	if got := refreshes.Load(); got != 1 {
		t.Errorf("token exchanges = %d, want 1", got)
	}
	_ = session.Close()
	if err := <-runDone; err != nil {
		t.Errorf("serve: %v", err)
	}
}
