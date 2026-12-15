package variable_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/avivsinai/bitbucket-cli/internal/config"
	"github.com/avivsinai/bitbucket-cli/pkg/cmd/root"
	"github.com/avivsinai/bitbucket-cli/pkg/cmdutil"
	"github.com/avivsinai/bitbucket-cli/pkg/iostreams"
)

func TestSecuredVariableJSONIsMasked(t *testing.T) {
	value := "synthetic-" + "secret"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"values": []map[string]any{{"uuid": "{test}", "key": "SECRET", "value": value, "secured": true}},
		})
	}))
	t.Cleanup(srv.Close)

	for _, args := range [][]string{{"variable", "list", "--json"}, {"variable", "get", "SECRET", "--json"}} {
		stdout := &bytes.Buffer{}
		cfg := &config.Config{
			ActiveContext: "test",
			Contexts:      map[string]*config.Context{"test": {Host: "test", Workspace: "workspace", DefaultRepo: "repo"}},
			Hosts:         map[string]*config.Host{"test": {Kind: "cloud", BaseURL: srv.URL, Token: "synthetic-" + "credential"}},
		}
		f := &cmdutil.Factory{
			ExecutableName: "bkt",
			IOStreams: &iostreams.IOStreams{
				In: io.NopCloser(bytes.NewReader(nil)), Out: stdout, ErrOut: io.Discard,
			},
			Config: func() (*config.Config, error) { return cfg, nil },
		}
		cmd, err := root.NewCmdRoot(f)
		if err != nil {
			t.Fatal(err)
		}
		cmd.SetArgs(args)
		t.Setenv("BKT_NO_UPDATE_CHECK", "1")
		if err := cmd.ExecuteContext(context.Background()); err != nil {
			t.Fatalf("%v: %v", args, err)
		}
		var payload struct {
			Value     string `json:"value"`
			Secured   bool   `json:"secured"`
			Variables []struct {
				Value   string `json:"value"`
				Secured bool   `json:"secured"`
			} `json:"variables"`
		}
		if err := json.Unmarshal(stdout.Bytes(), &payload); err != nil {
			t.Fatalf("%v: invalid JSON: %v", args, err)
		}
		if len(payload.Variables) > 0 {
			payload.Value, payload.Secured = payload.Variables[0].Value, payload.Variables[0].Secured
		}
		if !payload.Secured || payload.Value != "********" {
			t.Errorf("%v: secured variable JSON must mask its value: got value %q, secured %v", args, payload.Value, payload.Secured)
		}
	}
}
